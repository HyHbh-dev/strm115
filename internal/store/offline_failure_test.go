package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// 离线任务名和 115 建的目录名常常只差扩展名、@发布组后缀和标点。
func TestNormalizeOfflineName(t *testing.T) {
	cases := []struct{ in, want string }{
		{
			"[4K原盘DIY中字]拯救大兵瑞恩.Saving.Private.Ryan.1998.UHD.Blu-ray.2160p.HEVC.TrueHD.Atmos.7.1-A236P5@OurBits",
			"4k原盘diy中字拯救大兵瑞恩savingprivateryan1998uhdbluray2160phevctruehdatmos71a236p5",
		},
		{"Movie.2026.2160p.mkv", "movie20262160p"},
		{"  凡人修仙传 第199集 [FSP]@字幕组  ", "凡人修仙传第199集fsp"},
		{"", ""},
	}
	for _, c := range cases {
		if got := NormalizeOfflineName(c.in); got != c.want {
			t.Errorf("NormalizeOfflineName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestMatchOfflineFailure(t *testing.T) {
	const full = "[4K原盘DIY中字]拯救大兵瑞恩.Saving.Private.Ryan.1998.UHD.Blu-ray.2160p.HEVC.TrueHD.Atmos.7.1-A236P5@OurBits"
	failures := map[string]bool{
		NormalizeOfflineName(full):                                     true,
		NormalizeOfflineName("凡人修仙传 S01E199.mkv"):                    true,
	}
	for _, name := range []string{
		full,
		"[4K原盘DIY中字]拯救大兵瑞恩.Saving.Private.Ryan.1998.UHD.Blu-ray.2160p.HEVC.TrueHD.Atmos.7.1-A236P5", // 目录名少了 @发布组
		"凡人修仙传 S01E199 [FSP DN].mkv",
	} {
		if !MatchOfflineFailure(name, failures) {
			t.Errorf("应命中失败名单: %q", name)
		}
	}
	for _, name := range []string{
		"奥德赛.The.Odyssey.2026.2160p.mkv", // 无关片子
		"碟中谍8：最终清算.2025.mkv",
		"", "F1", "广告.mkv", // 短名不该拦
	} {
		if MatchOfflineFailure(name, failures) {
			t.Errorf("误伤: %q", name)
		}
	}
	if MatchOfflineFailure("拯救大兵瑞恩 1998", map[string]bool{}) {
		t.Error("空名单不该拦任何东西")
	}
}

func TestOfflineFailureLifecycle(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	if err := st.AddOfflineFailure(ctx, 1, "拯救大兵瑞恩.1998.2160p@OurBits", "cid-1", "链接失效"); err != nil {
		t.Fatal(err)
	}
	// 同名重复登记不该产生两行。
	if err := st.AddOfflineFailure(ctx, 1, "拯救大兵瑞恩.1998.2160p@OurBits", "cid-1", "链接失效"); err != nil {
		t.Fatal(err)
	}
	if n, err := st.OfflineFailureCount(ctx); err != nil || n != 1 {
		t.Fatalf("重复登记应只留一条，实际 n=%d err=%v", n, err)
	}
	set, err := st.RecentOfflineFailures(ctx, 1, OfflineFailureTTL)
	if err != nil || !MatchOfflineFailure("拯救大兵瑞恩.1998.2160p.mkv", set) {
		t.Fatalf("应查到并按名字命中，set=%v err=%v", set, err)
	}
	// 别的账号不受影响。
	other, _ := st.RecentOfflineFailures(ctx, 2, OfflineFailureTTL)
	if MatchOfflineFailure("拯救大兵瑞恩.1998.2160p.mkv", other) {
		t.Fatal("失败名单串到别的账号了")
	}
	// 重试成功 → 解除拦截。
	if err := st.ClearOfflineFailure(ctx, 1, "拯救大兵瑞恩.1998.2160p@OurBits"); err != nil {
		t.Fatal(err)
	}
	set, _ = st.RecentOfflineFailures(ctx, 0, OfflineFailureTTL)
	if MatchOfflineFailure("拯救大兵瑞恩.1998.2160p.mkv", set) {
		t.Fatal("重试成功后仍在拦截")
	}
}

func TestOfflineFailureExpires(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if err := st.AddOfflineFailure(ctx, 1, "某部失败的老片.2020.1080p.mkv", "cid", "失败"); err != nil {
		t.Fatal(err)
	}
	// 直接把时间拨到 2 天前，模拟「过了有效期」。
	if _, err := st.db.ExecContext(ctx, `UPDATE offline_failures SET created_at=?`,
		time.Now().Add(-48*time.Hour).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	set, err := st.RecentOfflineFailures(ctx, 0, OfflineFailureTTL)
	if err != nil {
		t.Fatal(err)
	}
	if len(set) != 0 {
		t.Fatalf("超过 24 小时的记录不该继续拦截，set=%v", set)
	}
}
