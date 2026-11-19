package httpapi

// 账号登录失效 → 直接把「能扫的二维码」推到 TG。
//
// 为什么值得单独做一条链路：115 的 Cookie、夸克的 token 都会在几周内无声失效，
// 失效之后对外可见的症状全是「整理一直失败」「同步没动静」「播不出 302」——
// 真正的病因（要去重新登录）藏在日志第一行。用户得先打开网页、进账号页、
// 点扫码，才能把这件事修好。
//
// 这条链路把它压成「手机收到一张图，扫一下就完事」：pan 层一报 ErrAuth 就
// 生成二维码推出去，扫码成功后**把新凭证写回原来那个账号**（不是新建一个，
// 否则每扫一次就多一个账号，规则和媒体库还指着老的那个）。
//
// 三个刻意的取舍：
//
//  1. **只提醒一次，不刷屏**。同一个账号 30 分钟内只发一张；二维码 3 分钟过期后
//     自动补发一张，再没扫就停手，让用户自己发 /login —— 无限重发比失效本身更烦。
//  2. **夸克分两种失效**。TV token 扫码能续；网页 Cookie 续不了（扫码不给 Cookie），
//     这时发码等于骗人，改发一句「去网页重贴 Cookie」。
//  3. **凭证原地更新**。扫完必须复用 accounts.id，不然整理规则、媒体库、
//     library_sources 全都指向一个已经作废的账号。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"
	"strm115/internal/notify"
	"strm115/internal/pan/driver115"
	"strm115/internal/pan/driverquarktv"
	"strm115/internal/quark"
	"strm115/internal/store"
	"strm115/internal/tgbot"
)

const (
	// LoginQRTTL 是一张二维码的有效期。115 官方给 3 分钟，夸克也差不多。
	// 留一点余量的意义不大：过期后我们是整个换一张新码，不是原地续期。
	LoginQRTTL = 3 * time.Minute
	// loginQRRepeat 是一张过期后自动补发的次数。
	// 1 次：给「看到推送、找手机、解锁、打开 TG」留出 6 分钟；
	// 再多就变成另一种刷屏了 —— 而且用户真的不在时，发十张也一样。
	loginQRRepeat = 1
	// loginQRQuiet 是同一账号两次主动打扰之间的最小间隔。
	loginQRQuiet = 30 * time.Minute
	// loginQRPollGap 是后台查扫码状态的间隔。
	// 2 秒：手机上「确认登录」和这里的时间差肉眼几乎看不出来，
	// 也不至于把 115 的状态接口打出频率。
	loginQRPollGap = 2 * time.Second
	// loginQRMaxShots 是 /login 一次最多发几张（账号多了会刷屏）。
	loginQRMaxShots = 3
)

// loginQRState 是后台轮询的三种结果。
type loginQRState int

const (
	loginQRWait loginQRState = iota
	loginQRDone
	loginQRExpired
)

// qrMode 决定这张码换回来的是哪种凭证。
//
// 夸克有两套凭证，失效方式不同、续法也不同：
//   - TV token（播放 / 列目录）→ 扫 TV 码；
//   - 网页 Cookie（转存别人的分享）→ 扫「夸克网页」的码，或者在聊天里直接贴 Cookie。
//
// 以前只知道「扫码能续 token」，于是 Cookie 一失效就让人回网页 —— 其实
// 夸克网页自己那套 CAS 扫码也能拿到 Cookie，手机上扫一下就行。
type qrMode int

const (
	qrAuto        qrMode = iota // 按账号类型走默认（115 / 夸克TV）
	qrQuarkCookie               // 夸克网页 Cookie
)

// loginTicket 是一张「给手机扫」的二维码，以及它的后台观察者。
type loginTicket struct {
	id     string
	acct   store.Account
	kind   string // 115 / 夸克 / 夸克网页 Cookie，给文案用
	born   time.Time
	ttl    time.Duration
	file   string
	tries  int
	pushed bool // true = 这张码是程序主动推的（过期要补发）；false = 用户在 /login 里自己要不要打扰
	// webCookie 为 true 表示这张码换回来的是网页 Cookie（走 saveQuarkCookie），
	// 而不是账号的整份凭证。
	webCookie bool
	q115      *driver115.QRLogin
	qQuark    *driverquarktv.QRLogin
	qWeb      *quark.QRLogin
}

// ==================== 失效检测入口 ====================

// onPanAuthError 是 pan 层的「登录失效」回调（Server 构造时装进 pool）。
//
// 一定要快速返回：它是在网盘请求的 goroutine 里同步调的。所以这里只做
// 「查账号 + 占位去重」，真正的申请二维码和轮询丢给后台 goroutine。
func (s *Server) onPanAuthError(accountID int64, cause error) {
	if cause == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	acct, err := s.st.GetAccount(ctx, accountID)
	if err != nil {
		return
	}

	// 夸克网页 Cookie 失效：扫码并不可耻，网页那套 CAS 扫码同样能拿到 Cookie。
	// 只有拿不到码（上游挂了）时才退回到「贴 Cookie」的提示。
	if isQuarkCookieError(cause) {
		if !s.loginQRReserve(accountID) {
			return
		}
		s.log.Warn("夸克网页 Cookie 失效，推送网页登录二维码", "account", acct.Name, "err", cause)
		go s.deliverLoginQR(acct, 1, qrQuarkCookie)
		return
	}

	if !s.loginQRReserve(accountID) {
		s.log.Debug("登录失效刚提醒过，这一轮不再发码", "account", acct.Name)
		return
	}
	s.log.Warn("账号登录失效，正在推送登录二维码", "account", acct.Name, "kind", acct.Kind, "err", cause)
	go s.deliverLoginQR(acct, 1, qrAuto)
}

// isQuarkCookieError 判断这条错误是不是「网页 Cookie 坏了」。
//
// 只看文案：驱动把这两种失效刻意写成了不同的话（31001/31002 → 网页 Cookie
// 已失效；缺 Cookie → 提示去重新添加），归类和文案都在这一个仓库里维护，
// 比在错误里挂一个只有扫码链路看得懂的码更省事。
func isQuarkCookieError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "网页 Cookie") ||
		strings.Contains(msg, "31001") || strings.Contains(msg, "31002")
}

// loginQRReserve 做「同一账号别反复打扰」的判定并占位。
//
// 三种情况返回 false：
//   - 已经有一张码在等扫（用户可能正要扫，别用新码把它顶掉）；
//   - 30 分钟内已经发过（发太多只会被静音）；
//   - 刚发出的一张还没走完流程。
func (s *Server) loginQRReserve(accountID int64) bool {
	now := time.Now()
	s.loginQRMu.Lock()
	defer s.loginQRMu.Unlock()
	if _, active := s.loginQRActive[accountID]; active {
		return false
	}
	if last, ok := s.loginQRLast[accountID]; ok && now.Sub(last) < loginQRQuiet {
		return false
	}
	s.loginQRLast[accountID] = now
	return true
}

// ==================== 推码 / 观察 ====================

// deliverLoginQR 申请一张码推出去，然后盯着它。
func (s *Server) deliverLoginQR(acct store.Account, tries int, mode qrMode) {
	t, err := s.startLoginQR(acct, tries, true, mode)
	if err != nil {
		s.log.Warn("申请登录二维码失败", "account", acct.Name, "kind", acct.Kind, "err", err)
		hint := "请到网页「账号」页手动登录。"
		if mode == qrQuarkCookie {
			hint = "可以在 TG 里把 Cookie 直接发给我：<code>/cookie __pus=…</code>，或到网页「账号」页重贴。"
		}
		s.pushEvent("account_expired", notify.KindSystem,
			"🔐 "+loginKindName(acct.Kind, mode)+" 登录失效",
			fmt.Sprintf("账号「%s」需要重新登录，但二维码没申请下来：%s\n%s",
				acct.Name, err.Error(), hint))
		return
	}
	s.watchLoginQR(t)
}

// loginKindName 是文案里对「这次登录」的称呼。
func loginKindName(kind string, mode qrMode) string {
	if mode == qrQuarkCookie {
		return "夸克网页 Cookie"
	}
	return accountKindName(kind)
}

// startLoginQR 生成二维码、落成临时文件、（可选）推送图片，并登记为本账号当前有效的码。
//
// push=false 是给机器人 /login 用的：图由它自己发在聊天里，这条链路只负责
// 「生成 + 盯着扫」，两种入口的码和观察者行为必须完全一致。
func (s *Server) startLoginQR(acct store.Account, tries int, push bool, mode qrMode) (*loginTicket, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	t := &loginTicket{
		id: randToken(), acct: acct, born: time.Now(), tries: tries,
		pushed: push, ttl: LoginQRTTL,
	}
	var img []byte
	var ext string
	if mode == qrQuarkCookie {
		if !strings.EqualFold(acct.Kind, quarkKind) {
			return nil, fmt.Errorf("网页 Cookie 只对夸克账号有意义（%s）", acct.Kind)
		}
		q := quark.NewQRLogin()
		qrURL, err := q.Start(ctx)
		if err != nil {
			return nil, err
		}
		png, err := qrcode.Encode(qrURL, qrcode.Medium, 320)
		if err != nil {
			return nil, fmt.Errorf("生成二维码图片失败：%w", err)
		}
		t.qWeb = q
		t.webCookie = true
		// 夸克服务端约 110 秒作废这张码，比 115 短，按它自己的时限算。
		t.ttl = quark.QRTokenTTL
		img, ext = png, ".png"
	} else {
		switch acct.Kind {
		case "115":
			login, err := driver115.StartQRLogin()
			if err != nil {
				return nil, err
			}
			t.q115 = login
			img, ext = login.PNG, ".png"
		case quarkKind:
			q := driverquarktv.NewQRLogin("", "")
			b64, err := q.Authorize(ctx)
			if err != nil {
				return nil, err
			}
			raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
			if err != nil {
				return nil, fmt.Errorf("二维码解码失败：%w", err)
			}
			t.qQuark = q
			img, ext = raw, ".jpg"
		default:
			return nil, fmt.Errorf("这个网盘不支持扫码登录（%s）", acct.Kind)
		}
	}
	if len(img) == 0 {
		return nil, errors.New("网盘返回了空二维码")
	}
	t.kind = loginKindName(acct.Kind, mode)

	f := filepath.Join(os.TempDir(), "strm115-login-"+t.id+ext)
	if err := os.WriteFile(f, img, 0o600); err != nil {
		return nil, fmt.Errorf("写入二维码图片失败：%w", err)
	}
	t.file = f

	// 手动要的码覆盖自动发的码：同一个账号只留一个观察者，
	// 否则两张码都在轮询，先扫的那张成功、后一张又改一次凭证。
	s.loginQRMu.Lock()
	s.loginQRActive[acct.ID] = t.id
	s.loginQRMu.Unlock()

	title := "🔐 " + t.kind + " 登录失效"
	if tries > 1 {
		title = "🔐 " + t.kind + " 登录失效（再发一张）"
	}
	var content string
	if t.webCookie {
		content = fmt.Sprintf("账号「%s」的网页 Cookie 过期了（转存别人的分享要用它）。\n"+
			"用夸克 App 扫这张码，扫完自动把 Cookie 写回账号：\n"+
			"• %d 秒内有效\n"+
			"• 不方便扫码也可以直接在聊天里发 <code>/cookie __pus=…</code>，把 Cookie 贴给我",
			acct.Name, int(t.ttl.Seconds()))
	} else {
		content = fmt.Sprintf("账号「%s」的登录态已过期，扫这张二维码重新登录：\n"+
			"• %d 分钟内有效，扫完把新凭证写回这个账号（不会新建账号）\n"+
			"• 过期没扫我会再发一张；也可以随时发 /login 要新的",
			acct.Name, int(t.ttl.Minutes()))
	}
	if push {
		s.pushEventImage("account_expired", notify.KindSystem, title, content, f)
	}
	return t, nil
}

// watchLoginQR 后台盯着扫码状态：扫了就写凭证，过期就补一张，被顶掉就安静退出。
func (s *Server) watchLoginQR(t *loginTicket) {
	defer func() {
		if t.file != "" {
			_ = os.Remove(t.file)
		}
		s.loginQRMu.Lock()
		if s.loginQRActive[t.acct.ID] == t.id {
			delete(s.loginQRActive, t.acct.ID)
		}
		s.loginQRMu.Unlock()
	}()

	deadline := t.born.Add(t.ttl)
poll:
	for time.Now().Before(deadline) {
		time.Sleep(loginQRPollGap)
		if !s.loginQROwner(t) {
			return // 被 /login 新要的码顶掉了，别动凭证
		}

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		cred, state, err := s.pollLoginQR(ctx, t)
		cancel()
		if err != nil {
			// 网络抖动不该把整张码废掉：继续轮询到过期为止。
			s.log.Debug("查询扫码状态失败", "account", t.acct.Name, "err", err)
			continue
		}
		switch state {
		case loginQRDone:
			s.finishLoginQR(t, cred)
			return
		case loginQRExpired:
			break poll
		}
	}

	// 用户自己 /login 要的码过期了不补发、也不推「过期了」——
	// 他本来就在聊天窗口前，再按一次 /login 比收一条系统通知更快。
	if !t.pushed {
		return
	}
	if t.tries <= loginQRRepeat {
		s.pushEvent("account_expired", notify.KindSystem,
			"⌛ "+t.kind+" 二维码过期了，再发一张",
			fmt.Sprintf("账号「%s」的二维码没人扫（%s内有效）。刚才那张已经作废，这是新的。",
				t.acct.Name, qrTTLText(t.ttl)))
		s.deliverLoginQR(t.acct, t.tries+1, modeOfTicket(t))
		return
	}
	retry := "/login"
	if t.webCookie {
		retry = "/cookie"
	}
	s.pushEvent("account_expired", notify.KindSystem,
		"🔐 "+t.kind+" 还没登录上",
		fmt.Sprintf("账号「%s」的二维码两次都没扫。\n"+
			"方便时发 %s 再要一张，或到网页「账号」页手动登录。", t.acct.Name, retry))
}

// loginQROwner 判断这张码是不是该账号当前有效的那张。
func (s *Server) loginQROwner(t *loginTicket) bool {
	s.loginQRMu.Lock()
	defer s.loginQRMu.Unlock()
	return s.loginQRActive[t.acct.ID] == t.id
}

// pollLoginQR 查一次扫码状态，拿到凭证时返回凭证 JSON（网页 Cookie 时就是 Cookie 原文）。
func (s *Server) pollLoginQR(ctx context.Context, t *loginTicket) (cred string, state loginQRState, err error) {
	if t.qWeb != nil {
		cookie, done, err := t.qWeb.Poll(ctx)
		if err != nil {
			// 上游明确说这张码作废了：不是网络抖动，别再轮询到死。
			if errors.Is(err, quark.ErrQRExpired) {
				return "", loginQRExpired, nil
			}
			return "", loginQRWait, err
		}
		if !done {
			return "", loginQRWait, nil
		}
		return cookie, loginQRDone, nil
	}
	if t.q115 != nil {
		st, _, js, err := t.q115.Poll(ctx)
		if err != nil {
			return "", loginQRWait, err
		}
		switch st {
		case driver115.QRAllowed:
			return js, loginQRDone, nil
		case driver115.QRExpired, driver115.QRCanceled:
			return "", loginQRExpired, nil
		}
		return "", loginQRWait, nil
	}
	if t.qQuark != nil {
		cr, done, err := t.qQuark.Poll(ctx)
		if err != nil {
			return "", loginQRWait, err
		}
		if !done {
			return "", loginQRWait, nil
		}
		raw, jerr := json.Marshal(cr)
		if jerr != nil {
			return "", loginQRWait, jerr
		}
		return string(raw), loginQRDone, nil
	}
	return "", loginQRExpired, errors.New("二维码会话已失效")
}

// finishLoginQR 把扫到的新凭证写回原账号。
//
// 三个动作缺一不可：落库（重启后还在）、Evict（丢掉内存里那个失效的客户端，
// 否则新凭证要等重启才生效）、清掉静默窗口（下次真失效要能马上提醒）。
func (s *Server) finishLoginQR(t *loginTicket, cred string) {
	if strings.TrimSpace(cred) == "" {
		s.log.Warn("扫码返回了空凭证", "account", t.acct.Name)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	// 网页 Cookie 是「账号凭证里的一段」，不是整份凭证：走 saveQuarkCookie
	// 才会先 Ping 一次验证、再合并进 credential JSON（TV token 那份不能被冲掉）。
	if t.webCookie {
		if err := s.saveQuarkCookie(ctx, t.acct.ID, cred); err != nil {
			s.log.Warn("写回夸克网页 Cookie 失败", "account", t.acct.Name, "err", err)
			s.pushEvent("account_expired", notify.KindSystem,
				"🔐 "+t.kind+" 已扫码，但写入失败",
				fmt.Sprintf("账号「%s」扫码成功，但 Cookie 校验没通过：%s\n可以在聊天里直接发 /cookie __pus=… 再试一次。",
					t.acct.Name, err.Error()))
			return
		}
	} else if err := s.st.UpdateAccountCredential(ctx, t.acct.ID, cred); err != nil {
		s.log.Warn("写回登录凭证失败", "account", t.acct.Name, "err", err)
		s.pushEvent("account_expired", notify.KindSystem,
			"🔐 "+t.kind+" 已扫码，但写入失败",
			fmt.Sprintf("账号「%s」扫码成功，但凭证没写进库：%s\n请到网页「账号」页重新登录一次。",
				t.acct.Name, err.Error()))
		return
	}
	s.pool.Evict(t.acct.ID)
	s.loginQRMu.Lock()
	delete(s.loginQRLast, t.acct.ID)
	s.loginQRMu.Unlock()

	s.log.Info("账号已通过二维码重新登录", "account", t.acct.Name, "kind", t.kind, "web_cookie", t.webCookie)
	if t.webCookie {
		s.pushEvent("account_expired", notify.KindSystem,
			"✅ 夸克网页 Cookie 已更新",
			fmt.Sprintf("账号「%s」的网页 Cookie 已写回，转存分享可以用了（播放那条链路本来就不受影响）。", t.acct.Name))
		return
	}
	s.pushEvent("account_expired", notify.KindSystem,
		"✅ "+t.kind+" 已重新登录",
		fmt.Sprintf("账号「%s」的新凭证已写回，整理 / 同步 / 播放会自行恢复，不用再操作。", t.acct.Name))
}

// qrTTLText 把有效期写成人话：110 秒写成「110 秒」，180 秒写成「3 分钟」。
func qrTTLText(d time.Duration) string {
	if d < 3*time.Minute {
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	}
	return fmt.Sprintf("%d 分钟", int(d.Minutes()))
}

// modeOfTicket 让「过期补发」知道该补哪种码。
func modeOfTicket(t *loginTicket) qrMode {
	if t.webCookie {
		return qrQuarkCookie
	}
	return qrAuto
}

// ==================== /login 命令 ====================

// loginQRShots 给机器人 /login 用：现申请二维码，返回可直接发送的图片。
//
// 和自动推码走同一条 startLoginQR / watchLoginQR：扫完一样是原地更新凭证。
// 区别只有两点：不经过通知渠道（图直接回在聊天里），且跳过去重（用户主动要的）。
func (s *Server) loginQRShots(ctx context.Context, arg string) ([]tgbot.LoginQRShot, error) {
	return s.loginShots(ctx, arg, qrAuto)
}

// loginCookieShots 给 /cookie 用：夸克网页 Cookie 的扫码入口。
//
// 和 /login 分开，是因为这两张码换回来的是两套东西：TV 码给的是 token（播放、
// 列目录），网页码给的是 Cookie（转存别人的分享）。混在一起发，用户会扫错。
func (s *Server) loginCookieShots(ctx context.Context, arg string) ([]tgbot.LoginQRShot, error) {
	return s.loginShots(ctx, arg, qrQuarkCookie)
}

// loginShots 是所有「主动要码」入口的公共实现。
func (s *Server) loginShots(ctx context.Context, arg string, mode qrMode) ([]tgbot.LoginQRShot, error) {
	accts, err := s.st.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	arg = strings.TrimSpace(arg)
	want := make([]store.Account, 0, len(accts))
	for _, a := range accts {
		// 网页 Cookie 只有夸克有，别给 115 发一张「网页码」。
		if mode == qrQuarkCookie && !strings.EqualFold(a.Kind, quarkKind) {
			continue
		}
		if arg != "" && !loginQRMatches(a, arg) {
			continue
		}
		want = append(want, a)
	}
	if len(want) == 0 {
		return nil, nil
	}
	if len(want) > loginQRMaxShots {
		want = want[:loginQRMaxShots]
	}

	now := time.Now()
	out := make([]tgbot.LoginQRShot, 0, len(want))
	for _, a := range want {
		// 记一次「刚发过」：这样自动推码不会紧接着又来一张。
		s.loginQRMu.Lock()
		s.loginQRLast[a.ID] = now
		s.loginQRMu.Unlock()

		t, err := s.startLoginQR(a, 1, false, mode)
		if err != nil {
			s.log.Warn("申请登录二维码失败", "account", a.Name, "err", err)
			continue
		}
		go s.watchLoginQR(t)
		how := "扫完把新凭证写回这个账号"
		if t.webCookie {
			how = "扫完把 Cookie 写回这个账号（转存就恢复了）"
		}
		out = append(out, tgbot.LoginQRShot{
			Account: a.Name,
			Kind:    t.kind,
			File:    t.file,
			Caption: fmt.Sprintf("<b>%s 登录</b>\n账号「%s」· %s内有效\n%s，成功后我会回一句。",
				t.kind, escapeHTML(a.Name), qrTTLText(t.ttl), how),
		})
	}
	return out, nil
}

// setQuarkCookieFromBot 处理「在聊天里直接贴 Cookie」。
//
// 为什么要留这条路：扫码偶尔扫不动（公司网络拦 CAS、夸克抽风），
// 而 Cookie 是用户手里现成的东西 —— 会复制粘贴就不该被逼回电脑前。
func (s *Server) setQuarkCookieFromBot(ctx context.Context, raw string) (string, error) {
	cookie := strings.TrimSpace(raw)
	if cookie == "" {
		return "", errors.New("Cookie 是空的")
	}
	acctID, _, err := s.pickQuarkAccount(ctx, 0)
	if err != nil {
		return "", err
	}
	// 校验一次再落库：贴错的 Cookie 存进去只会让下一次转存再报一次同样的错。
	if err := s.saveQuarkCookie(ctx, acctID, cookie); err != nil {
		return "", fmt.Errorf("Cookie 校验没通过：%w", err)
	}
	acct, err := s.st.GetAccount(ctx, acctID)
	if err != nil {
		return "", err
	}
	s.pool.Evict(acctID)
	s.log.Info("夸克网页 Cookie 已通过 TG 更新", "account", acct.Name)

	// 历史里那条消息带着凭证，能删就删（删不掉也不影响功能）。
	s.pushEvent("account_expired", notify.KindSystem,
		"✅ 夸克网页 Cookie 已更新",
		fmt.Sprintf("账号「%s」的网页 Cookie 已经通过 TG 更新，转存分享可以用了。", acct.Name))
	return fmt.Sprintf("✅ 已更新账号「%s」的网页 Cookie（…%s），转存可以用了。", acct.Name, cookieTail(cookie)), nil
}

// cookieTail 取 Cookie 末尾几位，用于回执里「确认是哪一条」而不泄露整串。
func cookieTail(cookie string) string {
	r := []rune(cookie)
	if len(r) <= 6 {
		return string(r)
	}
	return string(r[len(r)-6:])
}

func loginQRMatches(a store.Account, arg string) bool {
	kind := accountKindName(a.Kind)
	if strings.EqualFold(arg, a.Kind) || strings.Contains(kind, arg) {
		return true
	}
	if strings.Contains(strings.ToLower(a.Name), strings.ToLower(arg)) {
		return true
	}
	return false
}

// accountKindName 把账号类型翻成人话（115 / 夸克 / 其它原样）。
func accountKindName(kind string) string {
	switch kind {
	case "115":
		return "115"
	case quarkKind:
		return "夸克"
	default:
		return kind
	}
}

// escapeHTML 给机器人那边的 caption 用（tgbot.escape 是包内的，这里要用一份）。
func escapeHTML(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}
