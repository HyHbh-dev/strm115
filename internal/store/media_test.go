package store

import (
	"context"
	"strings"
	"testing"
)

func seedTvLib(t *testing.T, s *Store) int64 {
	t.Helper()
	ctx := context.Background()
	acct, err := s.CreateAccount(ctx, "115", "主号", `{"UID":"1"}`)
	if err != nil {
		t.Fatal(err)
	}
	libID, err := s.CreateLibrary(ctx, Library{
		AccountID: acct, Name: "电视剧", RemoteCID: "0", RemotePath: "电视剧",
		LocalPath: "/media/电视剧", CollectionType: "tvshows",
	})
	if err != nil {
		t.Fatal(err)
	}
	return libID
}

// 花絮目录不能进补字幕队列。
//
// 2026-11-19 的真实事故：《最后生还者》的 13 条 Featurettes 被刮成「制作特辑」
// 这类独立电影，拿到字幕站去搜会命中一堆同名候选、逐条下载校验，把整批任务
// 卡在那里 5 分钟没推进 —— 排在后面的 39 条正片（含 BluRay 版那 7 集）一条都
// 没轮到，用户看到的就是「这套没有中文字幕」。
func TestListMediaForSubtitleSkipsExtras(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	libID := seedTvLib(t, s)

	seed := []Media{
		// 正片：必须留在队列里
		{LibraryID: libID, Kind: "series", Season: 2, Episode: 1, IMDbID: "tt3581920", Status: "ok",
			RelPath: "The Last of Us (2023)/The Last of Us (2023) - S02E01 - Future Days (1080p BluRay x265 Ghost).strm"},
		// 花絮：制作特辑被刮成电影
		{LibraryID: libID, Kind: "movie", IMDbID: "tt3581920", Status: "ok",
			RelPath: "The Last of Us (2023)/Featurettes/S02 - Making Of.strm"},
		// 花絮：特别篇被刮成 S01E40
		{LibraryID: libID, Kind: "series", Season: 1, Episode: 40, IMDbID: "tt3581920", Status: "ok",
			RelPath: "The Last of Us (2023)/Specials/S00E40 - Joel's Journey to Season 2.strm"},
		// 别的花絮目录写法
		{LibraryID: libID, Kind: "movie", IMDbID: "tt3581920", Status: "ok",
			RelPath: "Some Movie (2020)/Extras/Behind the scenes.strm"},
	}
	for _, m := range seed {
		if err := s.UpsertMedia(ctx, m); err != nil {
			t.Fatal(err)
		}
	}

	for _, redo := range []bool{false, true} {
		got, err := s.ListMediaForSubtitle(ctx, libID, redo)
		if err != nil {
			t.Fatalf("redo=%v: %v", redo, err)
		}
		if len(got) != 1 {
			t.Fatalf("redo=%v 应只剩 1 条正片，实际 %d 条: %+v", redo, len(got), got)
		}
		if !strings.Contains(got[0].RelPath, "S02E01") {
			t.Fatalf("redo=%v 留下的是花絮而不是正片: %s", redo, got[0].RelPath)
		}
	}
}

// 路径里只是含这些字、但不在目录层级上的不该被误排除。
func TestListMediaForSubtitleKeepsRegularPaths(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	libID := seedTvLib(t, s)

	// 电影名本身就叫 Featurettes 的极端情况：目录层级不匹配，必须保留
	m := Media{LibraryID: libID, Kind: "movie", IMDbID: "tt1234567", Status: "ok",
		RelPath: "Featurettes (2024)/Featurettes.2024.1080p.strm"}
	if err := s.UpsertMedia(ctx, m); err != nil {
		t.Fatal(err)
	}

	got, err := s.ListMediaForSubtitle(ctx, libID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("正常影片被误排除，剩 %d 条", len(got))
	}
}

// 兜底：空库不该报错，也不该凭空给出条目。
func TestListMediaForSubtitleEmpty(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	libID := seedTvLib(t, s)

	got, err := s.ListMediaForSubtitle(ctx, libID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("空库不该有条目: %+v", got)
	}
}

// 只差大小写的两个目录是两部不同的剧，前缀查询必须分开。
//
// 真实坏样本：`The Last Of Us (2023)`（Vyndros）与 `The Last of Us (2023)`（Ghost）
// 被 LIKE 当成同一个前缀 —— 海报墙两张卡都显示两套加起来的 39 GB、46 集，
// 而且删其中一部会把另一部的台账一起删掉。
func TestPrefixQueriesAreCaseSensitive(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	libID := seedTvLib(t, s)

	upper := "The Last Of Us (2023)"
	lower := "The Last of Us (2023)"
	for _, m := range []Media{
		{LibraryID: libID, Kind: "series", Season: 2, Episode: 1, IMDbID: "tt3581920", Status: "ok",
			RelPath: upper + "/S02E01 - Upper.strm"},
		{LibraryID: libID, Kind: "series", Season: 2, Episode: 1, IMDbID: "tt3581920", Status: "ok",
			RelPath: lower + "/S02E01 - Lower.strm"},
	} {
		if err := s.UpsertMedia(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpsertFiles(ctx, 0, []File{
		{LibraryID: libID, FileID: "u1", RelPath: upper + "/S02E01 - Upper.strm", Size: 7 << 30},
		{LibraryID: libID, FileID: "l1", RelPath: lower + "/S02E01 - Lower.strm", Size: 8 << 30},
	}); err != nil {
		t.Fatal(err)
	}

	fs, err := s.ListFilesByPrefix(ctx, libID, upper)
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 || fs[0].Size != 7<<30 {
		t.Fatalf("大写目录应只匹配自己的 1 个文件（7G），实际 %d 个: %+v", len(fs), fs)
	}

	ms, err := s.ListMediaByPrefix(ctx, libID, upper)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 {
		t.Fatalf("大写目录应只匹配 1 条刮削记录，实际 %d 条", len(ms))
	}

	// 删掉大写那部，小写那部必须原样还在
	if err := s.DeleteMediaByPrefix(ctx, libID, upper); err != nil {
		t.Fatal(err)
	}
	left, err := s.ListMediaByPrefix(ctx, libID, lower)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 {
		t.Fatalf("删一部连带删掉了另一部（剩 %d 条）", len(left))
	}
}

// 中文目录：length() 对 TEXT 按字符计数，Go 的 len() 按字节。
// 用错单位会把前缀切歪，中文路径就再也匹配不上（或匹配到隔壁）。
func TestPrefixQueriesHandleChinesePaths(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	libID := seedTvLib(t, s)

	root := "凡人修仙传：风起"
	for _, m := range []Media{
		{LibraryID: libID, Kind: "series", Season: 1, Episode: 1, IMDbID: "tt28797982", Status: "ok",
			RelPath: root + "/Season 1/E01.strm"},
		{LibraryID: libID, Kind: "series", Season: 1, Episode: 1, IMDbID: "tt28797982", Status: "ok",
			RelPath: root + "外传/Season 1/E01.strm"},
	} {
		if err := s.UpsertMedia(ctx, m); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.ListMediaByPrefix(ctx, libID, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("中文前缀应只匹配正片 1 条，实际 %d 条", len(got))
	}
	if !strings.HasSuffix(got[0].RelPath, "/Season 1/E01.strm") || strings.Contains(got[0].RelPath, "外传") {
		t.Fatalf("匹配到了外传: %s", got[0].RelPath)
	}
}
