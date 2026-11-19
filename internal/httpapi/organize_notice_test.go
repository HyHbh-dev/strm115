package httpapi

import (
	"strings"
	"testing"
)

// 自动整理没搬动任何东西时不推：每 5 分钟一条「无事发生」会让人直接静音。
func TestOrganizeNoticeAutoStaysSilent(t *testing.T) {
	if _, _, ok := organizeNotice(organizeRunResult{Skipped: 3}, false); ok {
		t.Fatal("自动整理没有搬动也没失败时不该推送")
	}
}

// 网页上手动点的那一轮必须回一条，哪怕是「没东西可搬」。
// 否则用户分不清「跑了但没东西」和「根本没跑」，只能去翻日志。
func TestOrganizeNoticeManualAlwaysReplies(t *testing.T) {
	title, line, ok := organizeNotice(organizeRunResult{Skipped: 2}, true)
	if !ok {
		t.Fatal("手动整理应回一条通知")
	}
	if !strings.Contains(title, "没有需要搬") {
		t.Fatalf("标题应说明没有需要搬的条目，实际 %q", title)
	}
	if !strings.Contains(line, "跳过 2") {
		t.Fatalf("正文应带上跳过条数，实际 %q", line)
	}
}

// 待整理目录整个是空的：正文要说人话，不能只给一排 0。
func TestOrganizeNoticeEmptySource(t *testing.T) {
	_, line, ok := organizeNotice(organizeRunResult{}, true)
	if !ok {
		t.Fatal("手动整理应回一条通知")
	}
	if !strings.Contains(line, "空的") {
		t.Fatalf("空目录时正文应直说，实际 %q", line)
	}
}

// 有片名时正文带上片名（最多三部），让用户一眼看到搬了什么。
func TestOrganizeNoticeListsNames(t *testing.T) {
	res := organizeRunResult{
		Moved:  5,
		Names:  []string{"F1：狂飙飞车", "奥德赛", "坠落2", "第四部", "第五部"},
		Synced: []string{"电影"},
	}
	_, line, ok := organizeNotice(res, false)
	if !ok {
		t.Fatal("搬动了就应该推送")
	}
	for _, want := range []string{"F1：狂飙飞车", "奥德赛", "坠落2", "等 5 部", "已同步 电影"} {
		if !strings.Contains(line, want) {
			t.Fatalf("正文缺少 %q：%q", want, line)
		}
	}
	if strings.Contains(line, "第四部") {
		t.Fatalf("只应列出前三部：%q", line)
	}
}

// 失败也算「有事发生」，自动整理要推。
func TestOrganizeNoticeAutoPushesOnFailure(t *testing.T) {
	if _, _, ok := organizeNotice(organizeRunResult{Failed: 1}, false); !ok {
		t.Fatal("有失败条目时自动整理应推送")
	}
}

// 失败必须带原因：只给「失败 1」，用户既不知道是哪个账号，也不知道该做什么。
// 规则级错误（登录超时、目录没了）不进整理台账，推送正文是手机上唯一能看到原因的地方。
func TestOrganizeNoticeCarriesFailureReason(t *testing.T) {
	res := organizeRunResult{
		Failed: 1,
		Errors: []string{"规则「115 转存」：115 登录超时，请重新登录"},
	}
	_, line, ok := organizeNotice(res, false)
	if !ok {
		t.Fatal("有失败就应该推送")
	}
	if !strings.Contains(line, "登录超时") {
		t.Fatalf("正文应带上失败原因，实际 %q", line)
	}
}

// 同一个失败原因压一小时：定时巡检每 5 分钟一轮，不压就是每 5 分钟响一次、连响一天。
func TestOrganizeNoticeDedupesSameFailure(t *testing.T) {
	s := &Server{}
	res := organizeRunResult{
		Failed: 1,
		Errors: []string{"规则「115 转存」：115 登录超时，请重新登录"},
	}
	if !s.organizeNoticeAllowed(res) {
		t.Fatal("第一次失败必须推送")
	}
	if s.organizeNoticeAllowed(res) {
		t.Fatal("同一个原因的下一轮不该再推")
	}
	other := organizeRunResult{Failed: 1, Errors: []string{"规则「夸克转存」：目录不存在"}}
	if !s.organizeNoticeAllowed(other) {
		t.Fatal("换了失败原因应该重新推送")
	}
	moved := organizeRunResult{
		Moved:  1,
		Errors: []string{"规则「115 转存」：115 登录超时，请重新登录"},
	}
	if !s.organizeNoticeAllowed(moved) {
		t.Fatal("真的搬动了东西的轮次必须推送")
	}
}
