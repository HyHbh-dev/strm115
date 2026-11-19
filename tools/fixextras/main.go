// 一次性维护工具：把同一部剧里的 Featurettes 花絮并进 Specials。
//
// 为什么需要它：Emby 把剧集根目录下每个「花絮目录」都当成第 0 季，Specials 和
// Featurettes 并存时，客户端里就出现两个「特别篇」。合并之后只剩一个。
//
// 用法（在仓库根目录）：
//
//	go run ./tools/fixextras -cred .local-tmp/cred.json -root <剧集库 cid> \
//	    -show "The Last of Us (2023)"            # 先看计划
//	go run ./tools/fixextras ... -dry=false      # 真改（改名 + 移动）
//
// 只改名 + 移动，不删任何文件。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	driver "github.com/SheltonZhu/115driver/pkg/driver"
)

const ua = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"

var reEp = regexp.MustCompile(`(?i)S(\d{1,2})[\s._-]*E(\d{1,4})`)

func main() {
	credPath := flag.String("cred", "", "115 凭证 JSON（UID/CID/SEID/KID）")
	rootCID := flag.String("root", "", "剧集库根目录 cid")
	showName := flag.String("show", "", "剧名目录名")
	dry := flag.Bool("dry", true, "只打印计划，不真的改")
	ls := flag.String("ls", "", "只列某个 cid 下的条目")
	rm := flag.String("rm", "", "删除这个 cid（只用于空目录）")
	flag.Parse()

	if *rm != "" {
		raw, err := os.ReadFile(*credPath)
		check(err, "读凭证")
		var cr driver.Credential
		check(json.Unmarshal(raw, &cr), "解析凭证")
		c := driver.New(driver.UA(ua))
		c.ImportCredential(&cr)
		// 只允许删空目录：非空就退出，避免误删还在用的片子
		if kids := listAll(context.Background(), c, *rm); len(kids) > 0 {
			fmt.Fprintf(os.Stderr, "目录非空（%d 项），不删\n", len(kids))
			os.Exit(1)
		}
		check(c.Delete(*rm), "删除空目录")
		fmt.Println("已删除空目录", *rm)
		return
	}

	if *ls != "" {
		raw, err := os.ReadFile(*credPath)
		check(err, "读凭证")
		var cr driver.Credential
		check(json.Unmarshal(raw, &cr), "解析凭证")
		c := driver.New(driver.UA(ua))
		c.ImportCredential(&cr)
		for _, f := range listAll(context.Background(), c, *ls) {
			kind := "file"
			if f.IsDirectory {
				kind = "dir"
			}
			fmt.Printf("%-5s %-20s %s\n", kind, f.FileID, f.Name)
		}
		return
	}

	if *credPath == "" || *rootCID == "" || *showName == "" {
		fmt.Fprintln(os.Stderr, "需要 -cred / -root / -show")
		os.Exit(2)
	}
	raw, err := os.ReadFile(*credPath)
	check(err, "读凭证")
	var cr driver.Credential
	check(json.Unmarshal(raw, &cr), "解析凭证")

	c := driver.New(driver.UA(ua))
	c.ImportCredential(&cr)
	defer c.Client.GetClient().CloseIdleConnections()

	ctx := context.Background()

	find := func(cid, name string) driver.File {
		// 只认大小写完全一致的目录名：115 上曾经因为整理出过
		// 「The Last Of Us (2023)」这种只差一个字母的兄弟目录，模糊匹配会挑错。
		for _, f := range listAll(ctx, c, cid) {
			if f.IsDirectory && strings.TrimSpace(f.Name) == name {
				return f
			}
		}
		check(fmt.Errorf("在 %s 下找不到目录 %q", cid, name), "定位目录")
		return driver.File{}
	}

	show := find(*rootCID, *showName)
	specials := find(show.FileID, "Specials")
	featurettes := find(show.FileID, "Featurettes")
	fmt.Printf("剧集 cid=%s  特别篇 cid=%s  花絮 cid=%s\n", show.FileID, specials.FileID, featurettes.FileID)

	// 现有特别篇最大集号：新条目从它后面接着编号，避免和 S00E06 这种撞车。
	maxEp := 0
	for _, f := range listAll(ctx, c, specials.FileID) {
		if f.IsDirectory {
			continue
		}
		if m := reEp.FindStringSubmatch(f.Name); m != nil {
			if n, err := strconv.Atoi(m[2]); err == nil && n > maxEp {
				maxEp = n
			}
		}
	}
	fmt.Printf("现有特别篇最大集号 E%02d\n", maxEp)

	var vids []driver.File
	for _, f := range listAll(ctx, c, featurettes.FileID) {
		if f.IsDirectory {
			continue
		}
		if isVideo(f.Name) {
			vids = append(vids, f)
		}
	}
	sort.Slice(vids, func(i, j int) bool { return vids[i].Name < vids[j].Name })

	type plan struct {
		FID  string `json:"fid"`
		Old  string `json:"old"`
		New  string `json:"new"`
		Size int64  `json:"size"`
	}
	var plans []plan
	// 上一轮的计划（如果跑过一次但中途失败）：按旧名沿用已分配的集号，
	// 重跑时不会从新的 maxEp 重新编号，避免和已经改好的条目撞号。
	prev := map[string]string{}
	if b, err := os.ReadFile(".local-tmp/extras-plan.json"); err == nil {
		var pp []plan
		if json.Unmarshal(b, &pp) == nil {
			for _, p := range pp {
				prev[p.Old] = p.New
			}
		}
	}
	for i, f := range vids {
		newName := prev[f.Name]
		if newName == "" {
			newName = fmt.Sprintf("S00E%02d - %s%s", maxEp+1+i, cleanStem(f.Name), extOf(f.Name))
		}
		plans = append(plans, plan{FID: f.FileID, Old: f.Name, New: newName, Size: f.Size})
	}
	b, _ := json.MarshalIndent(plans, "", "  ")
	check(os.WriteFile(".local-tmp/extras-plan.json", b, 0o644), "写计划文件")
	fmt.Printf("计划合并 %d 个文件（明细见 .local-tmp/extras-plan.json）\n", len(plans))
	for _, p := range plans {
		fmt.Printf("  %-70s → %s\n", p.Old, p.New)
	}

	if *dry {
		fmt.Println("dry-run，未改动 115。确认无误后加 -dry=false 执行。")
		return
	}

	for i, p := range plans {
		// 先移动再改名：中途失败时文件还叫旧名躺在 Featurettes 里，
		// 重跑能靠旧名查到已分配的集号，不会重新编号撞车。
		if err := c.Move(specials.FileID, p.FID); err != nil {
			fmt.Fprintf(os.Stderr, "移动失败 %s: %v\n", p.Old, err)
			os.Exit(1)
		}
		if err := c.Rename(p.FID, p.New); err != nil {
			fmt.Fprintf(os.Stderr, "改名失败 %s: %v\n", p.New, err)
			os.Exit(1)
		}
		fmt.Printf("[%d/%d] %s\n", i+1, len(plans), p.New)
		time.Sleep(300 * time.Millisecond) // 115 对小步快速写很敏感，慢一点
	}

	// 花絮目录应该空了；不空就留着，让人看一眼，别顺手删掉还在的东西。
	if left := listAll(ctx, c, featurettes.FileID); len(left) > 0 {
		fmt.Printf("注意：Featurettes 还剩 %d 个条目，未删除目录\n", len(left))
		for _, f := range left {
			fmt.Println("  剩余:", f.Name)
		}
	} else {
		if err := c.Delete(featurettes.FileID); err != nil {
			fmt.Fprintf(os.Stderr, "删空目录失败（不影响合并）: %v\n", err)
		} else {
			fmt.Println("已删除空的 Featurettes 目录")
		}
	}
}

func listAll(ctx context.Context, c *driver.Pan115Client, cid string) []driver.File {
	var out []driver.File
	offset := int64(0)
	for {
		page, err := c.ListPage(cid, offset, 200)
		check(err, "列目录 "+cid)
		if page == nil || len(*page) == 0 {
			break
		}
		out = append(out, *page...)
		if len(*page) < 200 {
			break
		}
		offset += int64(len(*page))
		time.Sleep(200 * time.Millisecond)
	}
	return out
}

func isVideo(name string) bool {
	n := strings.ToLower(name)
	for _, ext := range []string{".mkv", ".mp4", ".ts", ".m2ts", ".avi", ".mov", ".wmv", ".flv", ".rmvb"} {
		if strings.HasSuffix(n, ext) {
			return true
		}
	}
	return false
}

// cleanStem 去掉扩展名和开头的 S01/S02 前缀：「S01 - Beyond the Game.mkv」→「Beyond the Game」。
func cleanStem(name string) string {
	base := name
	if i := strings.LastIndex(base, "."); i > 0 {
		base = base[:i]
	}
	base = strings.TrimSpace(base)
	if m := regexp.MustCompile(`(?i)^S\d{1,2}\s*[-–—]\s*`).FindString(base); m != "" {
		base = strings.TrimSpace(base[len(m):])
	}
	return base
}

// extOf 返回文件的扩展名（含点），没有就返回空。
func extOf(name string) string {
	if i := strings.LastIndex(name, "."); i > 0 {
		return name[i:]
	}
	return ""
}

func check(err error, what string) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s失败: %v\n", what, err)
		os.Exit(1)
	}
}
