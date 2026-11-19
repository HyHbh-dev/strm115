package httpapi

import (
	"context"
	"testing"

	"strm115/internal/store"
)

// 海报墙上的体积：电影取那一条文件的字节数，剧集按剧根前缀把各集加起来。
func TestCatalogCardSize(t *testing.T) {
	s, st := newServerWithStore(t)
	ctx := context.Background()
	libID, _, acct := seedCatalogLib(t, st)

	err := st.UpsertFiles(ctx, acct, []store.File{
		{LibraryID: libID, FileID: "f-movie", RelPath: "电影/空枪.2026/空枪.strm", Name: "空枪.mkv", Size: 18 << 30},
		{LibraryID: libID, FileID: "f-s1e1", RelPath: "剧/边缘行者/Season 1/E01.strm", Name: "E01.mkv", Size: 2 << 30},
		{LibraryID: libID, FileID: "f-s1e2", RelPath: "剧/边缘行者/Season 1/E02.strm", Name: "E02.mkv", Size: 3 << 30},
		{LibraryID: libID, FileID: "f-s2e1", RelPath: "剧/边缘行者/Season 2/E01.strm", Name: "E03.mkv", Size: 4 << 30},
		// 名字相近的另一部剧：绝不能因为前缀相同被并进来
		{LibraryID: libID, FileID: "f-other", RelPath: "剧/边缘行者 第二季/Season 1/E01.strm", Name: "X.mkv", Size: 5 << 30},
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := s.catalogCardSize(ctx, libID, "电影/空枪.2026/空枪.strm", false); got != 18<<30 {
		t.Fatalf("电影体积应为 18G，实际 %d", got)
	}
	// 两季（2+3+4）合起来，含「第二季」那条的 5G 就是张冠李戴
	if got := s.catalogCardSize(ctx, libID, "剧/边缘行者/Season 1/E01.strm", true); got != 9<<30 {
		t.Fatalf("剧集体积应为 9G（不含同名前缀的另一部剧），实际 %d", got)
	}
}

// 查不到就返回 0：前端据此不显示这一项，而不是写个「0 B」。
func TestCatalogCardSizeMissing(t *testing.T) {
	s, st := newServerWithStore(t)
	ctx := context.Background()
	libID, _, _ := seedCatalogLib(t, st)

	cases := []struct {
		name   string
		libID  int64
		rel    string
		series bool
	}{
		{"空路径", libID, "", false},
		{"没有库", 0, "电影/x.strm", false},
		{"台账里没有", libID, "电影/不存在.strm", false},
	}
	for _, c := range cases {
		if got := s.catalogCardSize(ctx, c.libID, c.rel, c.series); got != 0 {
			t.Errorf("%s 应返回 0，实际 %d", c.name, got)
		}
	}
}

// 剧集在库根（没有剧名目录、只有 Season）时不该 panic，也不该把整个库算进来。
func TestCatalogCardSizeSeriesAtRoot(t *testing.T) {
	s, st := newServerWithStore(t)
	ctx := context.Background()
	libID, _, acct := seedCatalogLib(t, st)

	err := st.UpsertFiles(ctx, acct, []store.File{
		{LibraryID: libID, FileID: "r1", RelPath: "Season 1/E01.strm", Size: 1 << 30},
		{LibraryID: libID, FileID: "r2", RelPath: "Season 1/E02.strm", Size: 2 << 30},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := s.catalogCardSize(ctx, libID, "Season 1/E01.strm", true)
	if got != 3<<30 {
		t.Fatalf("库根布局的剧集应累加两集，实际 %d", got)
	}
}

// 光有 catalogCardSize 不够：卡片构造完还要真的把它填上去。
// 这条走 catalogFromLocal 的完整链路（含分页后的补算）。
func TestCatalogLocalCardsCarrySize(t *testing.T) {
	s, st := newServerWithStore(t)
	ctx := context.Background()
	libID, _, acct := seedCatalogLib(t, st)

	if err := st.UpsertMedia(ctx, store.Media{
		LibraryID: libID, RelPath: "电影/空枪.2026/空枪.strm", Kind: "movie",
		Title: "空枪", MetaTitle: "空枪", Year: "2026", Status: "ok",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertFiles(ctx, acct, []store.File{{
		LibraryID: libID, FileID: "fm", RelPath: "电影/空枪.2026/空枪.strm", Name: "空枪.mkv", Size: 20 << 30,
	}}); err != nil {
		t.Fatal(err)
	}
	libs, err := st.ListLibraries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cards, total := s.catalogFromLocal(ctx, libs, libID, "all", "", "", "", 1, 30)
	if total == 0 || len(cards) == 0 {
		t.Fatal("应至少有一张卡片")
	}
	if cards[0].Size != 20<<30 {
		t.Fatalf("卡片体积应为 20G，实际 %d", cards[0].Size)
	}
}

// 只差一个大小写的两个剧目录，在海报墙上是两张卡，体积和集数必须各算各的。
//
// 线上真实事故：The Last Of Us (2023) 与 The Last of Us (2023) 被 SQL LIKE
// 当成同一个前缀，两张卡都显示 39.0 GB / 46 集 —— 用户看到的就是
// 「两个一样大小的最后生还者」，还以为是重复下载而已。
func TestCatalogCardsSeparateCaseTwin(t *testing.T) {
	s, st := newServerWithStore(t)
	ctx := context.Background()
	libID, _, acct := seedCatalogLib(t, st)

	upper := "The Last Of Us (2023)"
	lower := "The Last of Us (2023)"
	// 每部：1 集正片 + 1 条特别篇（第 0 季，不该算进集数）
	seed := []store.Media{
		{LibraryID: libID, Kind: "series", Season: 2, Episode: 1, Title: "The Last Of Us", Status: "ok",
			RelPath: upper + "/S02E01.strm"},
		{LibraryID: libID, Kind: "series", Season: 0, Episode: 40, Title: "The Last Of Us", Status: "ok",
			RelPath: upper + "/Specials/S00E40.strm"},
		{LibraryID: libID, Kind: "series", Season: 2, Episode: 1, Title: "The Last of Us", Status: "ok",
			RelPath: lower + "/S02E01.strm"},
	}
	for _, m := range seed {
		if err := st.UpsertMedia(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.UpsertFiles(ctx, acct, []store.File{
		{LibraryID: libID, FileID: "u1", RelPath: upper + "/S02E01.strm", Size: 7 << 30},
		{LibraryID: libID, FileID: "u2", RelPath: upper + "/Specials/S00E40.strm", Size: 1 << 30},
		{LibraryID: libID, FileID: "l1", RelPath: lower + "/S02E01.strm", Size: 9 << 30},
	}); err != nil {
		t.Fatal(err)
	}

	libs, err := st.ListLibraries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cards, total := s.catalogFromLocal(ctx, libs, libID, "all", "", "", "", 1, 30)
	if total != 2 || len(cards) != 2 {
		t.Fatalf("应有两张卡，实际 total=%d len=%d", total, len(cards))
	}
	byName := map[string]catalogCard{}
	for _, c := range cards {
		byName[c.RelPath] = c
	}
	uc, ok := byName[upper+"/S02E01.strm"]
	if !ok {
		t.Fatalf("找不到大写那部的卡片: %+v", byName)
	}
	lc, ok := byName[lower+"/S02E01.strm"]
	if !ok {
		t.Fatalf("找不到小写那部的卡片: %+v", byName)
	}
	if uc.Size != 8<<30 {
		t.Errorf("大写那部体积应为 7G+1G=8G，实际 %.1fG", float64(uc.Size)/(1<<30))
	}
	if lc.Size != 9<<30 {
		t.Errorf("小写那部体积应为 9G，实际 %.1fG", float64(lc.Size)/(1<<30))
	}
	if uc.Episodes != 1 || lc.Episodes != 1 {
		t.Errorf("特别篇不该算进集数：大写 %d 集、小写 %d 集", uc.Episodes, lc.Episodes)
	}
}
