package resource

import (
	"reflect"
	"testing"
)

func TestSeasonsOf(t *testing.T) {
	cases := []struct {
		title string
		want  []int
	}{
		{"The.Last.of.Us.S02E01.1080p.WEB-DL", []int{2}},
		{"The Last of Us S01 1080p BluRay x265", []int{1}},
		{"最后生还者 第二季 更新至04集", []int{2}},
		{"最后生还者 第1季 全9集", []int{1}},
		{"The Last of Us Season 2 Complete 1080p", []int{2}},
		{"The Last of Us S01-S02 合集", []int{1, 2}},
		{"最后生还者 第1-2季 合集", []int{1, 2}},
		{"某剧 全三季 打包", []int{1, 2, 3}},
		// 只是「更新至 N 集」，没有季标记 —— 不确定，交给前端每季都显示
		{"最后生还者 更新至04集", nil},
		{"繁花 4K 国语中字", nil},
		// 画质里的数字不能被当成季号
		{"Dune.Part.Two.2024.2160p.WEB-DL", nil},
		// 画质里的数字不能被当成季号；这里的 S02 本身是真的季标记，4K 是画质
		{"S02-4K 修复版", []int{2}},
	}
	for _, c := range cases {
		if got := SeasonsOf(c.title); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s\n  期望 %v 实际 %v", c.title, c.want, got)
		}
	}
}

func TestWithSeason(t *testing.T) {
	// 年份必须去掉：种子站按「片名 + 年份 + 季号」搜一条都命中不了
	if got := withSeason("The Last of Us 2023", 2); got != "The Last of Us S02" {
		t.Errorf("英文季号拼装错: %q", got)
	}
	if got := withSeasonCN("最后生还者", 2); got != "最后生还者 第二季" {
		t.Errorf("中文季号拼装错: %q", got)
	}
	if got := withSeasonCN("最后生还者", 12); got != "最后生还者 第十二季" {
		t.Errorf("两位数季号拼装错: %q", got)
	}
}

func TestCNNumText(t *testing.T) {
	cases := map[int]string{1: "一", 9: "九", 10: "十", 11: "十一", 12: "十二", 20: "二十", 23: "二十三"}
	for n, want := range cases {
		if got := cnNumText(n); got != want {
			t.Errorf("%d → %q，期望 %q", n, got, want)
		}
	}
}

func TestCnSeasonNum(t *testing.T) {
	cases := map[string]int{"3": 3, "一": 1, "十": 10, "十二": 12, "二十": 20, "二十三": 23}
	for s, want := range cases {
		got, err := cnSeasonNum(s)
		if err != nil || got != want {
			t.Errorf("%q → %d, %v；期望 %d", s, got, err, want)
		}
	}
}
