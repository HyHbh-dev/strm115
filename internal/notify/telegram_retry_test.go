package notify

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// flakyDoer 前 failN 次返回传输层错误，之后正常返回。
type flakyDoer struct {
	failN  int32
	calls  int32
	status int
	body   string
}

func (d *flakyDoer) Do(req *http.Request) (*http.Response, error) {
	n := atomic.AddInt32(&d.calls, 1)
	if n <= d.failN {
		return nil, errors.New("TLS handshake timeout")
	}
	status := d.status
	if status == 0 {
		status = http.StatusOK
	}
	body := d.body
	if body == "" {
		body = `{"ok":true}`
	}
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     http.Header{},
	}, nil
}

// 出口节点抖动导致握手超时：不该让「下载完成」这条消息直接丢掉，
// 而是退避后重试，最终成功。
func TestTelegramSendRetriesHandshakeTimeout(t *testing.T) {
	old := tgBackoff
	tgBackoff = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { tgBackoff = old }()

	do := &flakyDoer{failN: 2}
	cfg := &Config{}
	cfg.TG.Enabled = true
	cfg.TG.Token = "T"
	cfg.TG.ChatID = "1"

	if err := (telegramChannel{}).Send(context.Background(), cfg, do, Message{Content: "hi"}); err != nil {
		t.Fatalf("第三次应该成功，实际: %v", err)
	}
	if got := atomic.LoadInt32(&do.calls); got != 3 {
		t.Fatalf("应该请求 3 次，实际 %d 次", got)
	}
}

// 重试也不能无限下去：三次都失败要如实报错，让上层写日志。
func TestTelegramSendGivesUpAfterAttempts(t *testing.T) {
	old := tgBackoff
	tgBackoff = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { tgBackoff = old }()

	do := &flakyDoer{failN: 99}
	cfg := &Config{}
	cfg.TG.Enabled = true
	cfg.TG.Token = "T"
	cfg.TG.ChatID = "1"

	err := (telegramChannel{}).Send(context.Background(), cfg, do, Message{Content: "hi"})
	if err == nil {
		t.Fatal("三次都失败时应该返回错误")
	}
	if !strings.Contains(err.Error(), "telegram") {
		t.Fatalf("错误信息应带渠道前缀，实际: %v", err)
	}
	if got := atomic.LoadInt32(&do.calls); got != 3 {
		t.Fatalf("应该最多请求 3 次，实际 %d 次", got)
	}
}

// 4xx 是配置问题（token 错、chat 不存在），重试没有意义，只该打一次。
func TestTelegramSendDoesNotRetry4xx(t *testing.T) {
	do := &flakyDoer{status: http.StatusBadRequest, body: `{"ok":false,"description":"chat not found"}`}
	cfg := &Config{}
	cfg.TG.Enabled = true
	cfg.TG.Token = "T"
	cfg.TG.ChatID = "1"

	if err := (telegramChannel{}).Send(context.Background(), cfg, do, Message{Content: "hi"}); err == nil {
		t.Fatal("4xx 应该返回错误")
	}
	if got := atomic.LoadInt32(&do.calls); got != 1 {
		t.Fatalf("4xx 不该重试，实际请求 %d 次", got)
	}
}

// 网关 502 说明出口/代理暂时不可用，属于可重试的临时故障。
func TestTelegramSendRetriesBadGateway(t *testing.T) {
	old := tgBackoff
	tgBackoff = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { tgBackoff = old }()

	// 第一次 502，第二次成功：用 resp 回调模拟两种状态。
	calls := 0
	do := doerFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		status, body := http.StatusBadGateway, "Bad Gateway"
		if calls > 1 {
			status, body = http.StatusOK, `{"ok":true}`
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})
	cfg := &Config{}
	cfg.TG.Enabled = true
	cfg.TG.Token = "T"
	cfg.TG.ChatID = "1"

	if err := (telegramChannel{}).Send(context.Background(), cfg, do, Message{Content: "hi"}); err != nil {
		t.Fatalf("502 后重试应成功，实际: %v", err)
	}
	if calls != 2 {
		t.Fatalf("应该请求 2 次，实际 %d 次", calls)
	}
}

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(req *http.Request) (*http.Response, error) { return f(req) }
