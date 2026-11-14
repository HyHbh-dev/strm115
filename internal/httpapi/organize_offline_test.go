package httpapi

// 离线下载失败 → 残留目录不许被整理进媒体库的整条链路。
//
// 线上实证：15:25:42 报「✕ 离线下载失败」，15:26:02 整理器就把同一个
// 「拯救大兵瑞恩」搬进了电影库，15:26:35 同步写了 22 个 .strm —— 115
// 失败时目录骨架和 BDMV 分片已经建好了，整理器只看名字和体积，认不出来。

import (
	"context"
	"testing"

	"strm115/internal/offline"
	"strm115/internal/pan"
	"strm115/internal/store"
)

func failedEvent(name, label string) offline.Event {
	return offline.Event{
		AccountID: 1,
		DirID:     "cid-1",
		Label:     label,
		Task: pan.OfflineTask{
			Hash: "abc123", Name: name, Status: pan.OfflineFailed,
		},
	}
}

func doneEvent(name string) offline.Event {
	return offline.Event{
		AccountID: 1,
		DirID:     "cid-1",
		Task: pan.OfflineTask{
			Hash: "abc123", Name: name, Status: pan.OfflineDone, Size: 1 << 30,
		},
	}
}

// 失败回调必须把任务名记进隔离名单，整理扫描才会跳过残留目录。
func TestOfflineFailedRegistersIsolation(t *testing.T) {
	s, st := newServerWithStore(t)
	ctx := context.Background()
	const name = "[4K原盘DIY中字]拯救大兵瑞恩.Saving.Private.Ryan.1998.2160p-A236P5@OurBits"

	s.onOfflineDone(failedEvent(name, ""))

	set, err := st.RecentOfflineFailures(ctx, 1, store.OfflineFailureTTL)
	if err != nil {
		t.Fatal(err)
	}
	if reason := offlineFailureSkipReason(name, set); reason == "" {
		t.Fatalf("失败任务名没进隔离名单，set=%v", set)
	}
	// 目录名少了 @发布组也要能命中（115 建目录时常常这么干）。
	if reason := offlineFailureSkipReason(
		"[4K原盘DIY中字]拯救大兵瑞恩.Saving.Private.Ryan.1998.2160p-A236P5", set); reason == "" {
		t.Fatal("归一化后应该命中少后缀的目录名")
	}
	if reason := offlineFailureSkipReason("奥德赛.The.Odyssey.2026.2160p.mkv", set); reason != "" {
		t.Fatalf("无关的片子被误拦: %s", reason)
	}
}

// 订阅用的 label 与任务名不同时，两个名字都要能拦住。
func TestOfflineFailedRegistersLabelToo(t *testing.T) {
	s, st := newServerWithStore(t)
	ctx := context.Background()
	s.onOfflineDone(failedEvent("magnet-task-name-001", "凡人修仙传 S01E199"))
	set, _ := st.RecentOfflineFailures(ctx, 1, store.OfflineFailureTTL)
	for _, name := range []string{"magnet-task-name-001", "凡人修仙传 S01E199 [FSP].mkv"} {
		if offlineFailureSkipReason(name, set) == "" {
			t.Errorf("未登记名字 %q", name)
		}
	}
}

// 重试成功要解除拦截，否则一次失败会把这部片永久挡在库外。
func TestOfflineDoneClearsIsolation(t *testing.T) {
	s, st := newServerWithStore(t)
	ctx := context.Background()
	const name = "拯救大兵瑞恩.Saving.Private.Ryan.1998.2160p.mkv"
	s.onOfflineDone(failedEvent(name, ""))
	set, _ := st.RecentOfflineFailures(ctx, 1, store.OfflineFailureTTL)
	if offlineFailureSkipReason(name, set) == "" {
		t.Fatal("前置条件：失败后应处于拦截状态")
	}

	s.onOfflineDone(doneEvent(name))

	set, _ = st.RecentOfflineFailures(ctx, 1, store.OfflineFailureTTL)
	if reason := offlineFailureSkipReason(name, set); reason != "" {
		t.Fatalf("重试成功后仍在拦截: %s", reason)
	}
}

// 名单为空时整理行为必须完全不变。
func TestOfflineFailureSkipReasonEmptySet(t *testing.T) {
	for _, name := range []string{"任何片子.2026.mkv", "", "F1"} {
		if r := offlineFailureSkipReason(name, nil); r != "" {
			t.Errorf("空名单不该拦 %q: %s", name, r)
		}
	}
}
