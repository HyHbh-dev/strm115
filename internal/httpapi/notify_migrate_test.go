package httpapi

// 通知事件的升级迁移。
//
// 这组测试盯的是一个「不报错但用户会困惑」的场景：老用户存过订阅清单，
// 新增事件如果不动它，升级后界面上新事件全是关的，看起来像「加了但没生效」。

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"strm115/internal/store"
)

func hasEvent(raw, id string) bool {
	for _, part := range strings.Split(raw, ",") {
		if strings.TrimSpace(part) == id {
			return true
		}
	}
	return false
}

func TestMigrateNotifyEventsAddsNew(t *testing.T) {
	s, st := newServerWithStore(t)
	ctx := context.Background()

	// 上一版存下的清单：只有四个老事件
	if err := st.SetSetting(ctx, settingNotifyEvents, "sync_ok, sync_fail, offline_ok"); err != nil {
		t.Fatal(err)
	}
	s.migrateNotifyEvents(ctx)

	raw, _ := st.GetSetting(ctx, settingNotifyEvents)
	for _, id := range []string{"sync_ok", "sync_fail", "offline_ok", "ingest", "delete", "scrape_ok", "offline_add"} {
		if !hasEvent(raw, id) {
			t.Fatalf("迁移后应包含 %s: %q", id, raw)
		}
	}
	if strings.Count(raw, "sync_ok") != 1 {
		t.Fatalf("不该写出重复项: %q", raw)
	}
	if v, _ := st.GetSetting(ctx, settingNotifyEventsVersion); v != notifyEventsVersion {
		t.Fatalf("应打上版本标记，实际 %q", v)
	}
}

func TestMigrateNotifyEventsIdempotent(t *testing.T) {
	s, st := newServerWithStore(t)
	ctx := context.Background()
	_ = st.SetSetting(ctx, settingNotifyEvents, "sync_ok")
	s.migrateNotifyEvents(ctx)

	// 用户随后手动关掉 ingest：再跑迁移不该把它加回来
	_ = st.SetSetting(ctx, settingNotifyEvents, "sync_ok")
	s.migrateNotifyEvents(ctx)
	raw, _ := st.GetSetting(ctx, settingNotifyEvents)
	if hasEvent(raw, "ingest") {
		t.Fatalf("打上版本标记后不该再补事件: %q", raw)
	}
}

func TestMigrateNotifyEventsRespectsAllOff(t *testing.T) {
	s, st := newServerWithStore(t)
	ctx := context.Background()
	// 空字符串 = 用户明确全关。这个语义不能被迁移破坏。
	_ = st.SetSetting(ctx, settingNotifyEvents, "")
	s.migrateNotifyEvents(ctx)
	raw, _ := st.GetSetting(ctx, settingNotifyEvents)
	if strings.TrimSpace(raw) != "" {
		t.Fatalf("全关的配置不该被补上事件: %q", raw)
	}
}

func TestMigrateNotifyEventsNoSetting(t *testing.T) {
	s, st := newServerWithStore(t)
	ctx := context.Background()
	s.migrateNotifyEvents(ctx)
	if _, ok := st.GetSetting(ctx, settingNotifyEvents); ok {
		t.Fatal("从没配过就不该凭空写一行（那会让「全开」变成「部分开」）")
	}
}

// 从 v2 升到 v3：只补「v3 才有的事件」，不要碰用户已有的选择。
func TestMigrateNotifyEventsV2ToV3(t *testing.T) {
	s, st := newServerWithStore(t)
	ctx := context.Background()

	// v2 时代保存的清单：明确关掉了 ingest 和 delete。
	_ = st.SetSetting(ctx, settingNotifyEvents, "sync_ok,organize_ok,offline_ok")
	_ = st.SetSetting(ctx, settingNotifyEventsVersion, "2")
	s.migrateNotifyEvents(ctx)

	raw, _ := st.GetSetting(ctx, settingNotifyEvents)
	if !hasEvent(raw, "account_expired") {
		t.Fatalf("v3 新增的账号失效事件应被补上: %q", raw)
	}
	if !hasEvent(raw, "sync_ok") || !hasEvent(raw, "organize_ok") {
		t.Fatalf("原有事件不能丢: %q", raw)
	}
	if v, _ := st.GetSetting(ctx, settingNotifyEventsVersion); v != notifyEventsVersion {
		t.Fatalf("版本应升到 %s，实际 %q", notifyEventsVersion, v)
	}

	// 用户随后关掉账号失效通知：下次迁移不能再把它加回来。
	_ = st.SetSetting(ctx, settingNotifyEvents, "sync_ok")
	s.migrateNotifyEvents(ctx)
	raw, _ = st.GetSetting(ctx, settingNotifyEvents)
	if hasEvent(raw, "account_expired") {
		t.Fatalf("用户关掉后不该被迁移加回来: %q", raw)
	}
}

// 最近提醒过的账号不该被反复打扰；有一张码在等扫时也不要再发一张。
func TestLoginQRReserve(t *testing.T) {
	s := &Server{loginQRLast: map[int64]time.Time{}, loginQRActive: map[int64]string{}}
	if !s.loginQRReserve(7) {
		t.Fatal("第一次登录失效应当放行")
	}
	if s.loginQRReserve(7) {
		t.Fatal("静默窗口内不该再发第二张")
	}

	s2 := &Server{
		loginQRLast:   map[int64]time.Time{},
		loginQRActive: map[int64]string{8: "t1"},
	}
	if s2.loginQRReserve(8) {
		t.Fatal("已有一张码在等扫时不该再发，否则会把用户正要扫的那张顶掉")
	}
}

// 夸克两种失效要分开：TV token 扫码能续，网页 Cookie 扫码续不了。
func TestIsQuarkCookieError(t *testing.T) {
	cookieErr := errors.New("夸克网页 Cookie 已失效，请到「账号」与媒体库重新添加： 登录态已失效")
	if !isQuarkCookieError(cookieErr) {
		t.Fatal("网页 Cookie 失效应判为 cookie 类")
	}
	if isQuarkCookieError(errors.New("登录超时，请重新登录")) {
		t.Fatal("115 的登录超时不该被当成夸克 Cookie 问题")
	}
	if isQuarkCookieError(nil) {
		t.Fatal("nil 不该判为失效")
	}
}

// /login 的参数过滤：kind、网盘中文名、账号名都该认。
func TestLoginQRMatches(t *testing.T) {
	a115 := store.Account{ID: 1, Kind: "115", Name: "115 账号"}
	aQuark := store.Account{ID: 2, Kind: "quarktv", Name: "tb3711609_2011"}

	if !loginQRMatches(a115, "115") {
		t.Fatal("应按类型匹配 115")
	}
	if !loginQRMatches(aQuark, "夸克") {
		t.Fatal("应按中文名匹配夸克")
	}
	if !loginQRMatches(aQuark, "tb37") {
		t.Fatal("应按账号名模糊匹配")
	}
	if loginQRMatches(a115, "夸克") {
		t.Fatal("115 账号不该被 /login 夸克 命中")
	}
}
