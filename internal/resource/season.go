package resource

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// 季号识别与季内搜索。
//
// 为什么需要单独一套：搜索结果过去只按片名排，一部有两季的剧（《最后生还者》）
// 搜出来是 S1 的整季包和 S2 的新集混在一起，越新的排越前，用户想补第 1 季
// 得自己在一屏标题里找 S01。这里做两件事：
//   - SeasonsOf：从标题里认出这一条属于哪几季，前端据此按季筛选；
//   - seasonQuery：把季号拼进搜索词，源头就能少返回一半无关条目。
//
// 认不出来（合集、只写「全集」、标题被截断）一律返回 nil，表示「不确定」。
// 筛选时这类条目要保留：宁可在某一季里多看到一条合集，也不能把用户要的
// 整季包藏起来 —— 这和体积筛选中「没有体积信息的条目保留」是同一条取舍。

var (
	// S02E01 / S02.E01 / S02 E01：季集都有，最可靠
	seasonEpRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])s(\d{1,2})\s*[._-]?\s*e\d{1,4}`)
	// S01-S03 / S01~S03 / S01-03：季区间，展开成每一季
	seasonRangeRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])s(\d{1,2})\s*[-~—–]\s*s?(\d{1,2})(?:[^0-9a-z]|$)`)
	// 单独出现的 S02（标题里没有集号，或者后面跟的是画质/语言）
	seasonOnlyRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])s(\d{1,2})(?:[^0-9a-z]|$)`)
	// Season 2 / SEASON.2
	seasonEnRe = regexp.MustCompile(`(?i)season[\s._-]*(\d{1,2})`)
	// 第2季 / 第十二季
	seasonCnRe = regexp.MustCompile(`第\s*([0-9]{1,2}|[一二三四五六七八九十]{1,3})\s*季`)
	// 第1-3季 / 第一至三季
	seasonCnRangeRe = regexp.MustCompile(`第\s*([0-9]{1,2}|[一二三四五六七八九十]{1,3})\s*[-~—–至到]\s*第?\s*([0-9]{1,2}|[一二三四五六七八九十]{1,3})\s*季`)
	// 全3季 / 共3季：整包合集，展开成 1..3
	seasonTotalRe = regexp.MustCompile(`[全共]\s*([0-9]{1,2}|[一二三四五六七八九十]{1,3})\s*季`)
)

// SeasonsOf 从资源标题里认出它覆盖的季号，升序去重；认不出返回 nil。
//
// 只认「明确的季标记」，不猜：「最后生还者 更新至04集」没有季号就是 nil，
// 由前端决定这类条目在每一季视图里都显示。
func SeasonsOf(title string) []int {
	if title == "" {
		return nil
	}
	set := map[int]bool{}
	add := func(n int) {
		if n > 0 && n <= 99 {
			set[n] = true
		}
	}
	addRange := func(a, b int) {
		if a > b {
			a, b = b, a
		}
		// 区间上限兜一下：标题里出现 S01-S99 这种明显是数字巧合，
		// 真合集最多几十季，超过 30 段一律不当区间。
		if b-a > 30 {
			return
		}
		for i := a; i <= b; i++ {
			add(i)
		}
	}

	// 区间先扫：命中之后仍然继续扫单季，标题里可能同时有「S01-S03」和「S03E05」。
	for _, m := range seasonRangeRe.FindAllStringSubmatch(title, -1) {
		a, ea := strconv.Atoi(m[1])
		b, eb := strconv.Atoi(m[2])
		if ea == nil && eb == nil {
			addRange(a, b)
		}
	}
	for _, m := range seasonCnRangeRe.FindAllStringSubmatch(title, -1) {
		a, ea := cnSeasonNum(m[1])
		b, eb := cnSeasonNum(m[2])
		if ea == nil && eb == nil {
			addRange(a, b)
		}
	}
	for _, m := range seasonTotalRe.FindAllStringSubmatch(title, -1) {
		if n, err := cnSeasonNum(m[1]); err == nil {
			addRange(1, n)
		}
	}
	for _, m := range seasonEpRe.FindAllStringSubmatch(title, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil {
			add(n)
		}
	}
	for _, m := range seasonEnRe.FindAllStringSubmatch(title, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil {
			add(n)
		}
	}
	for _, m := range seasonCnRe.FindAllStringSubmatch(title, -1) {
		if n, err := cnSeasonNum(m[1]); err == nil {
			add(n)
		}
	}
	// 单独 S02 放最后：上面几条更明确的先认，最后兜一遍纯 Sxx 命名。
	for _, m := range seasonOnlyRe.FindAllStringSubmatch(title, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil {
			add(n)
		}
	}

	if len(set) == 0 {
		return nil
	}
	out := make([]int, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

// cnSeasonNum 把「2」「十二」这类季号写法转成数字。
func cnSeasonNum(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("空季号")
	}
	if n, err := strconv.Atoi(s); err == nil {
		return n, nil
	}
	digits := map[rune]int{'一': 1, '二': 2, '两': 2, '三': 3, '四': 4,
		'五': 5, '六': 6, '七': 7, '八': 8, '九': 9}
	rs := []rune(s)
	if len(rs) == 1 && rs[0] == '十' {
		return 10, nil
	}
	if len(rs) == 1 {
		if n, ok := digits[rs[0]]; ok {
			return n, nil
		}
		return 0, fmt.Errorf("认不出季号 %q", s)
	}
	// 十二 / 二十 / 二十三
	if n, ok := digits[rs[0]]; ok {
		if rs[1] == '十' {
			if len(rs) == 2 {
				return n * 10, nil
			}
			if m, ok2 := digits[rs[2]]; ok2 {
				return n*10 + m, nil
			}
		}
	}
	if rs[0] == '十' && len(rs) == 2 {
		if m, ok := digits[rs[1]]; ok {
			return 10 + m, nil
		}
	}
	return 0, fmt.Errorf("认不出季号 %q", s)
}

// seasonSentence 是拼进搜索词的季标记。中文源用「第2季」，英文源用「S02」：
// 种子站的标题里是 S02E01 这种写法，TG 中文频道多数写成「第二季」。
func seasonSentence(season int) (en, cn string) {
	en = fmt.Sprintf("S%02d", season)
	cn = "第" + cnNumText(season) + "季"
	return en, cn
}

// cnNumText 把 1..99 写成中文数字：1→一、10→十、12→十二、20→二十。
// 超过 99 直接退回阿拉伯数字 —— 那种季数本来也不存在。
func cnNumText(n int) string {
	if n <= 0 || n > 99 {
		return strconv.Itoa(n)
	}
	digits := []string{"", "一", "二", "三", "四", "五", "六", "七", "八", "九"}
	if n < 10 {
		return digits[n]
	}
	if n == 10 {
		return "十"
	}
	if n < 20 {
		return "十" + digits[n%10]
	}
	out := digits[n/10] + "十"
	if n%10 > 0 {
		out += digits[n%10]
	}
	return out
}

// stripYearTip 去掉英文名末尾的年份：种子站按「片名 + 季号」搜时，
// 带上年份（The Last of Us 2023 S02）几乎一条都命中不了 —— 季度包的标题里
// 通常不写年份。
func stripYearTip(s string) string {
	s = strings.TrimSpace(s)
	if len(s) < 6 {
		return s
	}
	tail := s[len(s)-4:]
	if (strings.HasPrefix(tail, "19") || strings.HasPrefix(tail, "20")) && isAllDigits(tail) &&
		s[len(s)-5] == ' ' {
		return strings.TrimSpace(s[:len(s)-4])
	}
	return s
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// withSeason 把季标记拼到查询词后面，顺便去掉会打死命中的年份。
func withSeason(q string, season int) string {
	en, _ := seasonSentence(season)
	q = strings.TrimSpace(q)
	if q == "" {
		return en
	}
	return stripYearTip(q) + " " + en
}

// withSeasonCN 是中文频道那一版：片名 + 「第2季」。
func withSeasonCN(q string, season int) string {
	_, cn := seasonSentence(season)
	q = strings.TrimSpace(q)
	if q == "" {
		return cn
	}
	return stripYearTip(q) + " " + cn
}
