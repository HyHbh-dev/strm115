package tgbot

import (
	"context"
	"strings"
)

// doLoginQR 现申请一张登录二维码，直接把图片回在当前会话里。
//
// 为什么要一条命令而不是只靠推送：二维码只有 3 分钟有效。
// 推送发出时人可能在开车、在开会，等拿起手机早过期了；能自己再要一张，
// 「账号失效」这件事才真的能在手机上处理完，不用回电脑前开网页。
func (b *Bot) doLoginQR(ctx context.Context, a *api, chat int64, arg string) {
	if b.deps.LoginQR == nil {
		b.reply(ctx, a, chat, "这个部署没接上扫码登录，请到网页「账号」页手动登录。")
		return
	}
	shots, err := b.deps.LoginQR(ctx, strings.TrimSpace(arg))
	if err != nil {
		b.reply(ctx, a, chat, "取二维码失败："+escape(err.Error()))
		return
	}
	if len(shots) == 0 {
		b.reply(ctx, a, chat,
			"没有找到可登录的账号。\n用法：<code>/login</code>（全部）或 <code>/login 115</code> / <code>/login 夸克</code>")
		return
	}
	for _, s := range shots {
		if err := a.sendPhoto(ctx, chat, s.File, s.Caption); err != nil {
			b.log.Warn("发送登录二维码失败", "chat", chat, "account", s.Account, "err", err)
			// 图片没发出去必须说一声：用户盯着一片静默，会以为命令没生效。
			b.reply(ctx, a, chat, "二维码图片没发出去（"+escape(err.Error())+"），请到网页「账号」页手动登录。")
		}
	}
}
