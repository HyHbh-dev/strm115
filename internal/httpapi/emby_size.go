package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"strm115/internal/mediaserver"
	"strm115/internal/store"
)

// 把「每部 / 每集多大」写到媒体服务器上。
//
// 为什么写 tagline 而不是「媒体信息」：Emby 4.10 的界面根本没有文件大小这个
// 位置 —— zh-CN / en-US 两份语言包 619 条文案里没有任何与体积相关的项，接口
// 里的 MediaSources.Size 它自己知道却无处渲染。tagline 是详情页标题下方那行
// 文字，接口能改，网页 / 手机 / TV 客户端都会显示，是唯一合适的落点。
//
// 代价讲清楚：tagline 原本是宣传语。我们的那行插在最前面，原有内容原样留在
// 后面，不丢；但如果一部片本来没有宣传语，那一行就只有体积。

// reSizeTagline 认「我们自己写的那一行」，用来在重写时摘掉上次写的。
//
// 没有它每跑一次就往后叠一行「9.1 GB」，一部片看几次就成一串数字。
var reSizeTagline = regexp.MustCompile(`^\d+(?:\.\d+)? ?(?:B|KB|MB|GB|TB)(?: · \d+ 集)?$`)

// sizeTaglineText 拼这一行。体积未知时返回空串，表示「把我们上次写的撤掉」——
// 留着上一个数字比不写更糟：文件已经换过，数字还是旧的。
func sizeTaglineText(size int64, episodes int) string {
	if size <= 0 {
		return ""
	}
	line := humanSize(size)
	if episodes > 0 {
		line = fmt.Sprintf("%s · %d 集", line, episodes)
	}
	return line
}

// mergeSizeTagline 把体积那行放在最前面，并摘掉上一次写的。
func mergeSizeTagline(cur []string, line string) []string {
	out := make([]string, 0, len(cur)+1)
	if line != "" {
		out = append(out, line)
	}
	for _, t := range cur {
		t = strings.TrimSpace(t)
		if t == "" || reSizeTagline.MatchString(t) {
			continue
		}
		out = append(out, t)
	}
	return out
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// dirSize 统计一个剧目录的体积与正片集数（第 0 季的花絮不算集数，但算体积）。
func (s *Server) dirSize(ctx context.Context, libID int64, rel string) (int64, int) {
	fs, err := s.st.ListFilesByPrefix(ctx, libID, rel)
	if err != nil {
		return 0, 0
	}
	var sum int64
	for _, f := range fs {
		sum += f.Size
	}
	ms, err := s.st.ListMediaByPrefix(ctx, libID, rel)
	if err != nil {
		return sum, 0
	}
	return sum, countRealEpisodes(ms)
}

// syncSizesToEmby 把体积同步到媒体服务器。only 为空表示所有媒体库。
//
// 返回实际改写的条目数。没配媒体服务器时返回 (0, ErrDisabled)，调用方按
// 「没配」处理而不是当失败。
func (s *Server) syncSizesToEmby(ctx context.Context, only *store.Library) (int, error) {
	srv, cat, err := s.catalogServer(ctx)
	if err != nil {
		return 0, err
	}
	// Jellyfin 等其它实现还没写这个能力，断言失败就安静跳过。
	tw, ok := srv.(mediaserver.TaglineWriter)
	if !ok {
		return 0, nil
	}

	all, err := s.st.ListLibraries(ctx)
	if err != nil {
		return 0, err
	}
	targets := all
	if only != nil {
		targets = []store.Library{*only}
	}

	changed := 0
	for _, lib := range targets {
		if strings.TrimSpace(lib.ServerLibID) == "" {
			id, ok := s.matchServerLib(ctx, srv, lib)
			if !ok {
				continue
			}
			lib.ServerLibID = id
			// 记住绑定关系，下次不用再按路径认一遍。
			_ = s.st.SetLibraryServer(ctx, lib.ID, srv.Name(), id)
		}

		pg, err := cat.Items(ctx, mediaserver.CatalogQuery{
			ParentID: lib.ServerLibID,
			Types:    []string{"Movie", "Series", "Episode"},
			Limit:    5000,
		})
		if err != nil {
			s.log.Warn("读取媒体服务器条目失败", "lib", lib.Name, "err", err)
			continue
		}

		for _, it := range pg.Items {
			// 用全部库来定位：条目可能属于另一个库（多库共用一台服务器）。
			owner, rel, ok := s.catalogLocate(ctx, all, it.Path)
			if !ok || strings.TrimSpace(rel) == "" {
				continue
			}
			var size int64
			var eps int
			if it.Type == "Series" {
				// Series 的 Path 是剧目录本身，不能走 catalogCardSize ——
				// 那个函数是按「某一集的路径」倒推剧根的，喂目录进去会
				// 退到上一层（整个「电视剧」库），算出来是整库体积。
				size, eps = s.dirSize(ctx, owner.ID, rel)
			} else {
				size = s.catalogCardSize(ctx, owner.ID, rel, false)
			}

			want := mergeSizeTagline(it.Taglines, sizeTaglineText(size, eps))
			if sameStrings(want, it.Taglines) {
				continue
			}
			if err := tw.SetTaglines(ctx, it.ID, want); err != nil {
				s.log.Warn("写体积失败", "item", it.Name, "type", it.Type, "err", err)
				continue
			}
			changed++
		}
	}
	return changed, nil
}

// syncSizesToEmbyInBackground 给「没人等结果」的调用点用。
func (s *Server) syncSizesToEmbyInBackground(lib *store.Library) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		n, err := s.syncSizesToEmby(ctx, lib)
		if err != nil {
			s.log.Debug("体积同步跳过", "err", err)
			return
		}
		if n > 0 {
			name := "全部媒体库"
			if lib != nil {
				name = lib.Name
			}
			s.log.Info("已把体积写到媒体服务器", "lib", name, "条目", n)
		}
	}()
}

// handleSyncSizesToEmby 手动触发一次（网页上的按钮走这里）。
func (s *Server) handleSyncSizesToEmby(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LibraryID int64 `json:"library_id"`
	}
	_ = readJSON(r, &req)
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()

	var only *store.Library
	if req.LibraryID > 0 {
		lib, err := s.st.GetLibrary(ctx, req.LibraryID)
		if err != nil {
			writeErr(w, http.StatusNotFound, fmt.Errorf("媒体库不存在"))
			return
		}
		only = &lib
	}
	n, err := s.syncSizesToEmby(ctx, only)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"updated": n})
}
