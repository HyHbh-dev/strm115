package resource

import "testing"

// 同名游戏混进剧集结果，是这个过滤存在的原因：
// 《最后生还者》既是剧也是游戏，TMDB 换成 The Last of Us 之后两边一起被搜出来。
func TestDropNonVideoGameEntries(t *testing.T) {
	items := []Item{
		{Title: "最后生还者 第一季 全 9 集 1080p 中字", Size: 20 << 30},
		{Title: "The.Last.of.Us.Part.I-FitGirl Repack", Size: 60 << 30},
		{Title: "The Last of Us Part II [DODI Repack]", Size: 50 << 30},
		{Title: "最后生还者2 免安装中文版 PC游戏", Size: 40 << 30},
		{Title: "【游戏】最后生还者 重制版", Size: 30 << 30},
		{Title: "最后生还者 重制版 PC版 中文", Size: 55 << 30},
		{Title: "The Last of Us Part I Steam版", Size: 58 << 30},
		{Title: "The.Last.of.Us.S01E02.2160p.WEB-DL", Size: 8 << 30},
		{Title: "某软件安装包", Size: 3 << 30, Category: "软件"},
		{Title: "The Last of Us 相关下载", Size: 6 << 30, Category: "游戏"},
	}
	got, dropped := dropNonVideo(items)
	if dropped != 8 {
		t.Fatalf("应过滤 8 条非影视，实际 %d: %+v", dropped, got)
	}
	if len(got) != 2 {
		t.Fatalf("应剩 2 条剧集，实际 %d: %+v", len(got), got)
	}
	for _, it := range got {
		if it.Title != "最后生还者 第一季 全 9 集 1080p 中字" &&
			it.Title != "The.Last.of.Us.S01E02.2160p.WEB-DL" {
			t.Errorf("正常剧集被误杀: %+v", it)
		}
	}
}

// 这几条是最容易误杀的形态，必须全部留下：
//   - 影视发布名里的 REPACK 是「重新压制版」，不是游戏打包；
//   - 《鱿鱼游戏》《游戏人生》片名本身带「游戏」二字。
func TestDropNonVideoKeepsMovies(t *testing.T) {
	items := []Item{
		{Title: "The.Last.of.Us.S01E01.1080p.BluRay.x264-REPACK", Size: 8 << 30},
		{Title: "鱿鱼游戏.S01.2160p.NF.WEB-DL", Size: 40 << 30},
		{Title: "游戏人生.2017.1080p.BluRay", Size: 10 << 30},
		{Title: "最后生还者 第二季 更至 04 集 4K", Size: 12 << 30},
		{Title: "Dune.Part.Two.2024.2160p.UHD.BluRay", Size: 60 << 30},
		{Title: "The Last of Us 游戏改编剧集 幕后特辑", Size: 2 << 30},
		// 片名恰好叫 Empress 的电影：破解组名后面必须跟连字符才算，否则误杀
		{Title: "Empress.2022.1080p.WEB-DL", Size: 4 << 30},
	}
	got, dropped := dropNonVideo(items)
	if dropped != 0 {
		t.Fatalf("不该过滤任何一条，实际过滤 %d 条，剩 %+v", dropped, got)
	}
}

// 分类可能是源给的中文（海盗湾 4xx → 「游戏」），也可能是英文（自定义源），
// 大小写和空格都不该影响判断。
func TestDropNonVideoCategoryCaseInsensitive(t *testing.T) {
	items := []Item{
		{Title: "Some Release", Size: 5 << 30, Category: " Games "},
		{Title: "Another Release", Size: 5 << 30, Category: "Software"},
		{Title: "Video Release", Size: 5 << 30, Category: "视频"},
	}
	_, dropped := dropNonVideo(items)
	if dropped != 2 {
		t.Fatalf("应过滤 2 条，实际 %d", dropped)
	}
}

// 空列表不该 panic（源全挂时走的就是这条路）。
func TestDropNonVideoEmpty(t *testing.T) {
	got, dropped := dropNonVideo(nil)
	if len(got) != 0 || dropped != 0 {
		t.Fatalf("空输入应原样返回: %v %d", got, dropped)
	}
}

// 拿真实频道夹具反查误杀：这两条是 QukanMovie 里搜「流浪地球」的实际帖子。
// 词表只要有一处写得太宽，正常影视资源就会整批消失 —— 这比漏过游戏更糟。
func TestDropNonVideoKeepsRealChannelPosts(t *testing.T) {
	items := parseChannel(string(readFixture(t, "tg.html")))
	if len(items) == 0 {
		t.Skip("夹具为空")
	}
	got, dropped := dropNonVideo(items)
	if dropped != 0 || len(got) != len(items) {
		t.Fatalf("真实频道帖子被误杀 %d 条: %+v", dropped, got)
	}
	for _, it := range items {
		t.Logf("保留：%s", it.Title)
	}
}
