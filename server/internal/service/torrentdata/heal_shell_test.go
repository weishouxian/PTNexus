package torrentdata

import (
	"testing"

	"github.com/pt-nexus/server/internal/service/downloaderclient"
)

func TestIsBrokenShell(t *testing.T) {
	cases := []struct {
		name     string
		snapshot downloaderclient.TorrentSnapshot
		want     bool
	}{
		{
			name:     "元数据丢失的空壳",
			snapshot: downloaderclient.TorrentSnapshot{Hash: "a", Size: 0, Progress: 0, Uploaded: 21 << 30, RawState: "metaDL"},
			want:     true,
		},
		{
			name:     "刚添加还在取元数据的磁力任务",
			snapshot: downloaderclient.TorrentSnapshot{Hash: "b", Size: 0, Progress: 0, Uploaded: 0, RawState: "metaDL"},
			want:     false,
		},
		{
			name:     "正常做种",
			snapshot: downloaderclient.TorrentSnapshot{Hash: "c", Size: 20787235951, Progress: 100, Uploaded: 36 << 30, RawState: "stalledUP"},
			want:     false,
		},
		{
			name:     "正常下载中",
			snapshot: downloaderclient.TorrentSnapshot{Hash: "d", Size: 1000, Progress: 12, Uploaded: 1 << 20, RawState: "downloading"},
			want:     false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isBrokenShell(tc.snapshot); got != tc.want {
				t.Fatalf("isBrokenShell 结果不符 got=%t want=%t", got, tc.want)
			}
		})
	}
}

func TestCollectShellCandidates(t *testing.T) {
	downloader := downloaderclient.Downloader{ID: "qb-1", Name: "主下载器"}
	snapshots := []downloaderclient.TorrentSnapshot{
		{Hash: "a", Size: 0, Progress: 0, Uploaded: 1 << 30},
		{Hash: "b", Size: 0, Progress: 0, Uploaded: 0},
		{Hash: "c", Size: 100, Progress: 100, Uploaded: 1 << 30},
	}
	got := collectShellCandidates(downloader, snapshots)
	if len(got) != 1 || got[0].snapshot.Hash != "a" {
		t.Fatalf("候选筛选不符 got=%d", len(got))
	}
	if got[0].downloader.ID != "qb-1" {
		t.Fatalf("候选未带上所属下载器 got=%s", got[0].downloader.ID)
	}
}
