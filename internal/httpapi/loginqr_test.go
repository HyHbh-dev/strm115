package httpapi

import (
	"context"
	"strings"
	"testing"
	"time"
)

// 有效期文案：110 秒要写「秒」，3 分钟才能写「分钟」——写错会让人以为
// 二维码能活三分钟，实际一分多钟就废了。
func TestQrTTLText(t *testing.T) {
	if got := qrTTLText(110 * time.Second); !strings.Contains(got, "秒") {
		t.Fatalf("110 秒应写成秒，实际 %q", got)
	}
	if got := qrTTLText(3 * time.Minute); !strings.Contains(got, "分钟") {
		t.Fatalf("3 分钟应写成分钟，实际 %q", got)
	}
}

// 夸克有两套凭证，文案上必须分得开，否则用户扫错码还以为修好了。
func TestLoginKindName(t *testing.T) {
	if got := loginKindName("115", qrAuto); got != "115" {
		t.Fatalf("115 的称呼不对：%q", got)
	}
	if got := loginKindName(quarkKind, qrAuto); got != "夸克" {
		t.Fatalf("夸克 TV 码的称呼不对：%q", got)
	}
	if got := loginKindName(quarkKind, qrQuarkCookie); !strings.Contains(got, "Cookie") {
		t.Fatalf("网页 Cookie 的称呼要说明是 Cookie：%q", got)
	}
}

func TestModeOfTicket(t *testing.T) {
	if modeOfTicket(&loginTicket{}) != qrAuto {
		t.Fatal("普通票应是 qrAuto")
	}
	if modeOfTicket(&loginTicket{webCookie: true}) != qrQuarkCookie {
		t.Fatal("网页 Cookie 票过期后应补发网页码")
	}
}

// 空 Cookie 必须在碰网络之前就被挡下来：否则会拿空串去 Ping，报一句
// 看不懂的上游错误，用户不知道是自己没贴东西。
func TestSetQuarkCookieRejectsEmpty(t *testing.T) {
	s, _ := newServerWithStore(t)
	_, err := s.setQuarkCookieFromBot(context.Background(), "   ")
	if err == nil || !strings.Contains(err.Error(), "空") {
		t.Fatalf("空 Cookie 应直接报错，实际 %v", err)
	}
}

// 115 没有「网页 Cookie」，/cookie 不该给它发码。
func TestLoginShotsSkipsNonQuarkForCookieMode(t *testing.T) {
	s, st := newServerWithStore(t)
	ctx := context.Background()
	if _, err := s.st.CreateAccount(ctx, "115", "115 账号", `{"UID":"u","CID":"c","SEID":"s","KID":"k"}`); err != nil {
		t.Fatal(err)
	}
	_ = st
	shots, err := s.loginCookieShots(ctx, "")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(shots) != 0 {
		t.Fatalf("只有 115 账号时不该有网页 Cookie 码，实际 %d 张", len(shots))
	}
}
