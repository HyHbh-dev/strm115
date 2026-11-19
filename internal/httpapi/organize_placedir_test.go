package httpapi

import (
	"context"
	"log/slog"
	"testing"

	"strm115/internal/organize"
	"strm115/internal/pan"
)

func placeServer() *Server { return &Server{log: slog.Default()} }

// 单集目录（只装一集的目录）必须拆成「剧名/Season N/文件」，外壳删掉。
//
// 真实事故：网盘里 `… Episode 199 …`、`… Episode 200 …` 各是一个目录，
// 整理把两个都当「整部剧」搬到库根并改名成同一个剧名，115 只能把第二个
// 改成「剧名(1)」——Emby 里一部剧变成两个条目。
func TestPlaceDirFlattensEpisodeFolder(t *testing.T) {
	f := newFakeDirs()
	src := f.add("root", "某剧 (2023) S02E01 1080p WEB-DL", true)
	vid := f.add(src, "某剧.S02E01.mkv", false)
	sub := f.add(src, "某剧.S02E01.zh.srt", false)
	s := placeServer()
	cache := newDirCache(f)

	cid, err := s.placeDir(context.Background(), f, cache, "root",
		pan.Entry{ID: src, Name: "某剧 (2023) S02E01 1080p WEB-DL", IsDir: true},
		organize.Item{Kind: organize.KindSeries, Season: 2, ShowDir: "某剧 (2023)"})
	if err != nil {
		t.Fatalf("placeDir 出错: %v", err)
	}

	show, ok := f.child("root", "某剧 (2023)")
	if !ok {
		t.Fatalf("库里应出现剧目录，实际根下: %v", f.names("root"))
	}
	season, ok := f.child(show.ID, "Season 2")
	if !ok {
		t.Fatalf("剧目录下应有 Season 2，实际: %v", f.names(show.ID))
	}
	if cid != season.ID {
		t.Fatalf("返回值应是 Season 2 的 cid，实际 %q", cid)
	}
	for _, id := range []string{vid, sub} {
		found := false
		for _, e := range f.tree[season.ID] {
			if e.ID == id {
				found = true
			}
		}
		if !found {
			t.Fatalf("文件 %s 应被搬进 Season 2，实际: %v", id, f.names(season.ID))
		}
	}
	if _, ok := f.child("root", "某剧 (2023) S02E01 1080p WEB-DL"); ok {
		t.Fatal("搬空的外壳目录应被删掉")
	}
}

// 已经是「整部剧目录」（里面有子目录）时，若库里已有同名剧目录，要并进去，
// 不能靠网盘改名 —— 那样会多出一个「剧名(1)」。
func TestPlaceDirMergesIntoExistingShow(t *testing.T) {
	f := newFakeDirs()
	show := f.add("root", "某剧 (2023)", true)
	season2 := f.add(show, "Season 2", true)
	f.add(season2, "某剧.S02E01.mkv", false)

	src := f.add("root", "某剧 (2023) S02 (1080p BluRay)", true)
	inSeason := f.add(src, "Season 2", true)
	newFile := f.add(inSeason, "某剧.S02E02.mkv", false)

	s := placeServer()
	cache := newDirCache(f)
	if _, err := s.placeDir(context.Background(), f, cache, "root",
		pan.Entry{ID: src, Name: "某剧 (2023) S02 (1080p BluRay)", IsDir: true},
		organize.Item{Kind: organize.KindSeries, Season: 2, ShowDir: "某剧 (2023)"}); err != nil {
		t.Fatalf("placeDir 出错: %v", err)
	}

	if got := f.names("root"); len(got) != 1 || got[0] != "某剧 (2023)" {
		t.Fatalf("根下不该多出目录，实际: %v", got)
	}
	if got := f.names(show); len(got) != 1 || got[0] != "Season 2" {
		t.Fatalf("不该出现 Season 2(1)，实际: %v", got)
	}
	if len(f.tree[season2]) != 2 {
		t.Fatalf("第二集应并进已有的 Season 2，实际: %v", f.names(season2))
	}
	_ = newFile
}

// 剧名只差大小写时也认作同一部：`The Last Of Us (2023)` 与 `The Last of Us (2023)`
// 是同一部剧的两个写法，各建一个目录就是 Emby 里的两部剧。
func TestPlaceDirMatchesShowNameCaseInsensitive(t *testing.T) {
	f := newFakeDirs()
	show := f.add("root", "The Last Of Us (2023)", true)
	f.add(show, "Season 2", true)

	src := f.add("root", "The Last of Us (2023) S02 (1080p BluRay)", true)
	season := f.add(src, "Season 2", true)
	f.add(season, "The.Last.of.Us.S02E01.mkv", false)

	s := placeServer()
	if _, err := s.placeDir(context.Background(), f, newDirCache(f), "root",
		pan.Entry{ID: src, Name: "The Last of Us (2023) S02 (1080p BluRay)", IsDir: true},
		organize.Item{Kind: organize.KindSeries, Season: 2, ShowDir: "The Last of Us (2023)"}); err != nil {
		t.Fatalf("placeDir 出错: %v", err)
	}
	if got := f.names("root"); len(got) != 1 {
		t.Fatalf("大小写不同不该另建目录，实际根下: %v", got)
	}
	if got := f.names(show); len(got) != 1 {
		t.Fatalf("不该出现 Season 2(1)，实际: %v", got)
	}
}

// 库里还没有这部剧时，整部剧目录照旧搬到库根再改名成「剧名 (年份)」。
func TestPlaceDirMovesWholeShow(t *testing.T) {
	f := newFakeDirs()
	src := f.add("root", "某剧 S01 全9集 1080p", true)
	f.add(src, "某剧.S01E01.mkv", false)

	s := placeServer()
	cid, err := s.placeDir(context.Background(), f, newDirCache(f), "root",
		pan.Entry{ID: src, Name: "某剧 S01 全9集 1080p", IsDir: true},
		organize.Item{Kind: organize.KindSeries, Season: 0, ShowDir: "某剧 (2023)"})
	if err != nil {
		t.Fatalf("placeDir 出错: %v", err)
	}
	if cid != "root" {
		t.Fatalf("整部剧目录应落在库根，实际 %q", cid)
	}
	if _, ok := f.child("root", "某剧 (2023)"); !ok {
		t.Fatalf("目录应被改名成剧名，实际根下: %v", f.names("root"))
	}
}
