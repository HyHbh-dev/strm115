package httpapi

import (
	"context"
	"testing"

	"strm115/internal/store"
)

// 那行字要能被人一眼看懂，也要能自己认出来 —— 认不出来就会越叠越多。
func TestSizeTaglineText(t *testing.T) {
	cases := []struct {
		size int64
		eps  int
		want string
	}{
		{59 << 30, 0, "59.0 GB"},
		{29 << 30, 7, "29.0 GB · 7 集"},
		{0, 0, ""},  // 台账里没有这行：不写，并撤掉旧的
		{-1, 3, ""}, // 脏数据同「没有」
		{512, 0, "512 B"},
	}
	for _, c := range cases {
		if got := sizeTaglineText(c.size, c.eps); got != c.want {
			t.Errorf("sizeTaglineText(%d, %d) = %q，应为 %q", c.size, c.eps, got, c.want)
		}
	}
}

// 重跑一次不能再叠一行 —— 每跑一次多一行「9.1 GB」是很容易发生的事故。
func TestMergeSizeTaglineIdempotent(t *testing.T) {
	first := mergeSizeTagline(nil, "9.1 GB")
	if len(first) != 1 || first[0] != "9.1 GB" {
		t.Fatalf("首次应为一行，实际 %v", first)
	}
	second := mergeSizeTagline(first, "9.1 GB")
	if !sameStrings(first, second) {
		t.Fatalf("同样内容重跑不该变化：%v -> %v", first, second)
	}
	// 体积变了：旧的被换掉，不是叠加
	third := mergeSizeTagline(second, "10.2 GB")
	if len(third) != 1 || third[0] != "10.2 GB" {
		t.Fatalf("体积变化应替换，实际 %v", third)
	}
}

// 真正的宣传语不能被我们吃掉。
func TestMergeSizeTaglineKeepsRealTagline(t *testing.T) {
	cur := []string{"Some people just want to watch the world burn."}
	got := mergeSizeTagline(cur, "4.9 GB")
	if len(got) != 2 || got[0] != "4.9 GB" || got[1] != cur[0] {
		t.Fatalf("原有宣传语应保留在后面，实际 %v", got)
	}
	// 反过来：先有体积、后有宣传语（Emby 里被人手工补了一条）
	cur2 := []string{"4.9 GB", "A tagline"}
	got2 := mergeSizeTagline(cur2, "4.9 GB")
	if len(got2) != 2 || got2[0] != "4.9 GB" || got2[1] != "A tagline" {
		t.Fatalf("顺序应稳定，实际 %v", got2)
	}
}

// 体积算不出来时要把上次写的那行撤掉：文件换过了，旧数字比没有更误导。
func TestMergeSizeTaglineRemovesStaleWhenUnknown(t *testing.T) {
	cur := []string{"9.1 GB", "A tagline"}
	got := mergeSizeTagline(cur, "")
	if len(got) != 1 || got[0] != "A tagline" {
		t.Fatalf("应撤掉旧体积、保留宣传语，实际 %v", got)
	}
}

// 只有我们写的那一行会被认出来；宣传语里就算带数字也不该被当成体积。
func TestSizeTaglinePattern(t *testing.T) {
	yes := []string{"9.1 GB", "512 B", "1.5 TB", "29.9 GB · 26 集", "800 MB"}
	for _, s := range yes {
		if !reSizeTagline.MatchString(s) {
			t.Errorf("应认作体积行：%q", s)
		}
	}
	no := []string{"", "A tagline", "第 9.1 GB 集", "9.1 GB 未删减版", "IMAX 9.1 GB"}
	for _, s := range no {
		if reSizeTagline.MatchString(s) {
			t.Errorf("不该认作体积行：%q", s)
		}
	}
}

// 剧目录的体积必须按目录前缀累加，且第 0 季的花絮算体积、不算集数。
//
// 这条盯的是「Series 条目不能走 catalogCardSize」：那个函数喂目录进去会
// 退到上一层目录，把整个「电视剧」库的体积算到一部剧头上。
func TestDirSize(t *testing.T) {
	s, st := newServerWithStore(t)
	ctx := context.Background()
	libID, _, acct := seedCatalogLib(t, st)

	root := "某剧 (2023)"
	media := []store.Media{
		{LibraryID: libID, Kind: "series", Season: 1, Episode: 1, Title: "某剧", Status: "ok",
			RelPath: root + "/Season 1/S01E01.strm"},
		{LibraryID: libID, Kind: "series", Season: 1, Episode: 2, Title: "某剧", Status: "ok",
			RelPath: root + "/Season 1/S01E02.strm"},
		{LibraryID: libID, Kind: "series", Season: 0, Episode: 1, Title: "某剧 花絮", Status: "ok",
			RelPath: root + "/Specials/S00E01.strm"},
		// 隔壁一部剧，不能被算进来
		{LibraryID: libID, Kind: "series", Season: 1, Episode: 1, Title: "另一部", Status: "ok",
			RelPath: "另一部 (2024)/Season 1/S01E01.strm"},
	}
	for _, m := range media {
		if err := st.UpsertMedia(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	files := []store.File{
		{LibraryID: libID, FileID: "a1", RelPath: root + "/Season 1/S01E01.strm", Size: 2 << 30},
		{LibraryID: libID, FileID: "a2", RelPath: root + "/Season 1/S01E02.strm", Size: 3 << 30},
		{LibraryID: libID, FileID: "a3", RelPath: root + "/Specials/S00E01.strm", Size: 1 << 30},
		{LibraryID: libID, FileID: "b1", RelPath: "另一部 (2024)/Season 1/S01E01.strm", Size: 9 << 30},
	}
	if err := st.UpsertFiles(ctx, acct, files); err != nil {
		t.Fatal(err)
	}

	size, eps := s.dirSize(ctx, libID, root)
	if size != 6<<30 {
		t.Fatalf("体积应为 2+3+1=6G，实际 %s", sizeTaglineText(size, 0))
	}
	if eps != 2 {
		t.Fatalf("集数应只算正片 2 集（花絮不算），实际 %d", eps)
	}
}
