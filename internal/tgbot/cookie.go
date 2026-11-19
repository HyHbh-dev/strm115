package tgbot

import (
	"context"
	"strings"
)

// doCookie 处理夸克网页 Cookie：能扫码就发码，直接贴了一串就收下。
//
// 为什么值得单独一条命令：网页 Cookie 大约三小时过期一次，而它只影响
// 「转存别人的分享」—— 播放不受影响，所以用户往往察觉不到，直到某天转存失败。
// 以前唯一的修补入口在网页端（F12 复制 Cookie），现在手机上两条路都通：
//
//	/cookie            → 发一张夸克网页登录码，扫完自动写回
//	/cookie __pus=…    → 直接校验并保存（不想扫码 / 扫码扫不动时）
func (b *Bot) doCookie(ctx context.Context, a *api, chat, msgID int64, arg string) {
	arg = strings.TrimSpace(arg)

	if looksLikeCookie(arg) {
		if b.deps.SetQuarkCookie == nil {
			b.reply(ctx, a, chat, "这个部署没接上 Cookie 管理，请到网页「账号」页重贴。")
			return
		}
		msg, err := b.deps.SetQuarkCookie(ctx, arg)
		if err != nil {
			b.reply(ctx, a, chat, "Cookie 没保存："+escape(err.Error()))
			return
		}
		b.reply(ctx, a, chat, escape(msg))
		// 这条消息里是账号凭证，能删就删；删不掉也提醒一句，别让它一直躺在记录里。
		if err := a.deleteMessage(ctx, chat, msgID); err != nil {
			b.reply(ctx, a, chat, "（这条消息里有 Cookie，建议你手动撤回）")
		}
		return
	}

	if b.deps.LoginCookieQR == nil {
		b.reply(ctx, a, chat, "这个部署没接上扫码登录，请到网页「账号」页重贴 Cookie。")
		return
	}
	shots, err := b.deps.LoginCookieQR(ctx, arg)
	if err != nil {
		b.reply(ctx, a, chat, "取二维码失败："+escape(err.Error()))
		return
	}
	if len(shots) == 0 {
		b.reply(ctx, a, chat,
			"没有夸克账号可以取这一张码。\n"+
				"用法：<code>/cookie</code> 扫码，或 <code>/cookie __pus=…</code> 直接贴 Cookie。")
		return
	}
	for _, s := range shots {
		if err := a.sendPhoto(ctx, chat, s.File, s.Caption); err != nil {
			b.log.Warn("发送 Cookie 二维码失败", "chat", chat, "account", s.Account, "err", err)
			b.reply(ctx, a, chat, "二维码图片没发出去（"+escape(err.Error())+"），也可以直接把 Cookie 贴给我。")
		}
	}
}

// looksLikeCookie 判断用户贴的是不是一串 Cookie。
//
// 判据刻意宽松：夸克网页 Cookie 一定有 "="，通常几十上百字符、带分号。
// 判得太严会把「只粘了 __puus 一段」的输入当成账号名，用户会以为命令没生效。
func looksLikeCookie(s string) bool {
	if len(s) < 20 || !strings.Contains(s, "=") {
		return false
	}
	return strings.Contains(s, ";") || strings.Contains(s, "__") || len(s) > 60
}
