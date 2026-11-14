package store

// 离线下载失败后，115 往往**不会把已经建好的目录收干净**：磁力/种子型任务会先
// 在目标目录里建出目录骨架和一堆残缺分片（BDMV/STREAM 下几 KB 的 m2ts 尤其
// 常见），任务最后报 -1「链接失效或没有可用节点」，但这些垃圾还留在网盘里。
//
// 定时巡检和「另一条离线任务成功」触发的整理都不看离线任务状态，只看目录里
// 有没有像片名的东西。于是失败任务留下的残缺目录被认成正片搬进媒体库，同步
// 再给每个碎片写一条 .strm —— 用户看到的就是「下载失败也会入库」。
//
// 这张表把失败任务名记下来（带时间），整理扫描时命中就跳过。黑名单只在一段
// 时间内有效：用户重试同一个资源成功后会主动清除，超时后也不再拦，避免
// 「一次失败、永远不许入库」。

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// OfflineFailureTTL 是失败记录的有效期。离线下载最长也就几小时，24 小时足够
// 覆盖「失败 → 巡检晚一点跑」的所有时序；再久就该让用户重试的机会回来了。
const OfflineFailureTTL = 24 * time.Hour

// offlineFailureKeep 是留在表里的最大时长，写入时顺手清掉更早的记录。
// 不做成定时任务：只有写入才可能产生垃圾，写入时清理最省事。
const offlineFailureKeep = 7 * 24 * time.Hour

// NormalizeOfflineName 把离线任务名和网盘条目名压成可比对的形式。
//
// 115 用种子名建目录，两边通常只差大小写、扩展名、括号内容和 @发布组后缀。
// 例如任务名 `[4K原盘DIY中字]拯救大兵瑞恩...-A236P5@OurBits` 与网盘目录名
// `[4K原盘DIY中字]拯救大兵瑞恩...-A236P5@OurBits` 归一化后完全一致。
func NormalizeOfflineName(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	// @发布组 以及之后的内容（OurBits / 字幕组署名）不参与比对。
	if i := strings.LastIndexByte(s, '@'); i >= 0 {
		s = s[:i]
	}
	// 去掉末尾的已知扩展名：任务名常带 .torrent / .mkv，目录名不带。
	// 不能用 path.Ext —— `...Atmos.7.1-A236P5` 会把 `.1-A236P5` 当成扩展名
	// 吃掉，剩下的前缀区分度太低，容易把两部不同的片认成同一个。
	for _, ext := range []string{
		".torrent", ".mkv", ".mp4", ".avi", ".iso", ".m2ts", ".ts",
		".mov", ".rmvb", ".wmv", ".strm", ".flv", ".webm", ".m4v",
	} {
		if strings.HasSuffix(s, ext) {
			s = strings.TrimSuffix(s, ext)
			break
		}
	}
	var b strings.Builder
	for _, r := range s {
		// 只保留字母和数字（含中文），标点/括号/空格/点号全部丢弃。
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// AddOfflineFailure 登记一条下载失败的任务。重复登记同名任务只刷新时间。
func (s *Store) AddOfflineFailure(ctx context.Context, accountID int64, name, dirID, reason string) error {
	norm := NormalizeOfflineName(name)
	if norm == "" {
		return nil // 没有可比对的名字，记了也没用
	}
	now := time.Now()
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM offline_failures WHERE account_id=? AND norm_name=?`,
		accountID, norm); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO offline_failures(account_id, name, norm_name, dir_id, reason, created_at)
		 VALUES(?,?,?,?,?,?)`,
		accountID, name, norm, dirID, reason, now.Format(time.RFC3339)); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM offline_failures WHERE created_at < ?`,
		now.Add(-offlineFailureKeep).Format(time.RFC3339))
	return err
}

// ClearOfflineFailure 用户重试成功（或手动删了残留）后解除拦截。
func (s *Store) ClearOfflineFailure(ctx context.Context, accountID int64, name string) error {
	norm := NormalizeOfflineName(name)
	if norm == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM offline_failures WHERE account_id=? AND norm_name=?`, accountID, norm)
	return err
}

// RecentOfflineFailures 返回某账号（accountID=0 表示全部）近期失败任务的
// 归一化名字集合。调用方每条规则只取一次，扫描时在内存里比对。
func (s *Store) RecentOfflineFailures(ctx context.Context, accountID int64, within time.Duration) (map[string]bool, error) {
	if within <= 0 {
		within = OfflineFailureTTL
	}
	q := `SELECT norm_name FROM offline_failures WHERE created_at >= ?`
	args := []any{time.Now().Add(-within).Format(time.RFC3339)}
	if accountID != 0 {
		q += ` AND account_id = ?`
		args = append(args, accountID)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out[n] = true
	}
	return out, rows.Err()
}

// MatchOfflineFailure 判断一个网盘条目是不是失败任务的残留。
//
// 用双向包含而不是相等：115 偶尔会在目录名后面追加 `[xxx]` 之类的状态标记，
// 反过来任务名也可能比目录名多一截发布组前缀。两边都要求至少 6 个字符，
// 免得 `f1` 这种短名把整库都拦下来。
func MatchOfflineFailure(name string, failures map[string]bool) bool {
	if len(failures) == 0 {
		return false
	}
	n := NormalizeOfflineName(name)
	if len([]rune(n)) < 6 {
		return false
	}
	for k := range failures {
		if len([]rune(k)) < 6 {
			continue
		}
		if strings.Contains(n, k) || strings.Contains(k, n) {
			return true
		}
	}
	return false
}

// OfflineFailureCount 给诊断/日志用。
func (s *Store) OfflineFailureCount(ctx context.Context) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM offline_failures`).Scan(&n); err != nil {
		return 0, fmt.Errorf("统计失败记录: %w", err)
	}
	return n, nil
}
