package autoseed

import (
	"testing"
	"time"

	"github.com/pt-nexus/server/internal/repository"
	"github.com/pt-nexus/server/internal/service/downloaderclient"
)

// 保种到期删种时必须把「同名同大小、另一 infohash」的转种/辅种副本一起带走，
// 否则下载器里会留下「数据已删、任务还在」的空壳（真实现场：反诈对决 2.88GB / 3.11GB）。
func TestMatchSameContentSnapshotsPicksCopies(t *testing.T) {
	const name = "某剧 S01 2026 2160p WEB-DL"
	snapshots := []downloaderclient.TorrentSnapshot{
		{Hash: "aaa", Name: name, Size: 3090319576},               // 自身（自动发种源种）
		{Hash: "bbb", Name: name, Size: 3090319576},               // 转种到另一站的副本
		{Hash: "ccc", Name: name, Size: 3090319576},               // 辅种副本
		{Hash: "ddd", Name: name, Size: 3339614037},               // 同一部剧的另一集（体积不同）
		{Hash: "eee", Name: name + " EXTENDED", Size: 3090319576}, // 名字不同
		{Hash: "FFF", Name: "别的资源", Size: 3090319576},             // 只是体积撞了
	}
	got := matchSameContentSnapshots(snapshots, "AAA")
	if len(got) != 2 || got[0] != "bbb" || got[1] != "ccc" {
		t.Fatalf("期望只捞到 bbb/ccc 两个同内容副本，实际 %v", got)
	}
}

// 自身 hash 不在快照里（刚被别的流程删掉）或体积异常时，不做副本匹配，避免误删同名的其它集。
func TestMatchSameContentSnapshotsFallsBackWhenTargetMissing(t *testing.T) {
	const name = "某剧 S01 2026 2160p WEB-DL"
	snapshots := []downloaderclient.TorrentSnapshot{
		{Hash: "bbb", Name: name, Size: 3090319576},
		{Hash: "ccc", Name: name, Size: 0},
	}
	if got := matchSameContentSnapshots(snapshots, "aaa"); len(got) != 0 {
		t.Fatalf("目标不在快照里时不应匹配副本，实际 %v", got)
	}
	if got := matchSameContentSnapshots(snapshots, ""); len(got) != 0 {
		t.Fatalf("空 hash 不应匹配副本，实际 %v", got)
	}
}

// 保种计时只认本条记录自己的发布时刻：取「发布日志完成时刻 / 发布结果时间 / published_at」里最新的一个。
func TestLatestAutoSeedPublishTimeUsesOwnPublishHistory(t *testing.T) {
	publishedAt := "2026-12-11 13:10:03"
	item := repository.AutoSeedItem{
		TorrentID:          "231117",
		PublishedAt:        &publishedAt,
		PublishResultsJSON: `[{"target_site":"自由农场","status":"success","updated_at":"2026-12-11T17:26:19+08:00"}]`,
	}
	// 同 torrent_id 的发布日志时间更晚时以它为准（多站发布的最后一次完成时刻）。
	byTorrent := map[string]time.Time{
		"231117": time.Date(2026, 12, 12, 16, 23, 18, 0, repository.DatabaseTimeZone),
		"999999": time.Date(2026, 12, 13, 0, 0, 0, 0, repository.DatabaseTimeZone),
	}
	got, ok := latestAutoSeedPublishTime(item, byTorrent)
	if !ok {
		t.Fatal("期望算出发布时间")
	}
	want := time.Date(2026, 12, 12, 16, 23, 18, 0, repository.DatabaseTimeZone)
	if !got.Equal(want) {
		t.Fatalf("期望 %v，实际 %v（别的 torrent 的时间不能串进来）", want, got)
	}

	// 没有任何发布时间来源时必须返回 false，由调用方写「算不出到期时间」而不是当成刚到点。
	if _, ok := latestAutoSeedPublishTime(repository.AutoSeedItem{TorrentID: "x"}, nil); ok {
		t.Fatal("没有发布记录时不应算出时间")
	}
}
