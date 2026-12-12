package autoseed

import (
	"testing"

	"github.com/pt-nexus/server/internal/repository"
)

// TestShouldExtractItemMediainfo 校验「是否从下载器文件提取 MediaInfo」的判定口径。
// 参数/返回：无。
// 失败场景：强制刷新未生效或空值判定错误时 t.Fatalf。
// 副作用：无（纯函数）。
func TestShouldExtractItemMediainfo(t *testing.T) {
	cases := []struct {
		name     string
		existing string
		force    bool
		want     bool
	}{
		{name: "库里没有-普通模式-需要提取", existing: "", force: false, want: true},
		{name: "库里只有空格-普通模式-需要提取", existing: "   ", force: false, want: true},
		{name: "库里已有-普通模式-跳过", existing: "General Information:\nFile Name: a.mkv", force: false, want: false},
		{name: "库里已有-强制模式-重新提取", existing: "General Information:\nFile Name: a.mkv", force: true, want: true},
		{name: "库里没有-强制模式-仍然提取", existing: "", force: true, want: true},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldExtractItemMediainfo(tt.existing, tt.force); got != tt.want {
				t.Fatalf("shouldExtractItemMediainfo() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestShouldRefreshAutoSeedScreenshotsForce 校验规则级强制刷新对截图门禁的影响。
// 参数/返回：无。
// 失败场景：强制刷新未放行、或「本轮已刷过」未拦住重复生成时 t.Fatalf。
// 副作用：无（未初始化仓储，走的是不依赖库的判定分支）。
func TestShouldRefreshAutoSeedScreenshotsForce(t *testing.T) {
	svc := &Service{}

	cases := []struct {
		name      string
		refreshed bool
		force     bool
		want      bool
		comment   string
	}{
		{
			name:      "强制刷新-未刷过-放行",
			refreshed: false,
			force:     true,
			want:      true,
			comment:   "规则开启强制刷新时，不看源站名单与库里截图",
		},
		{
			name:      "强制刷新-本轮已刷过-跳过",
			refreshed: true,
			force:     true,
			want:      false,
			comment:   "防止发布失败重试时无限生成并上传截图",
		},
		{
			name:      "普通模式-未刷过-无仓储-不放行",
			refreshed: false,
			force:     false,
			want:      false,
			comment:   "普通模式依赖 seed_parameters 判定，仓储缺失时保守跳过",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			item := repository.AutoSeedItem{ID: 1, ScreenshotsRefreshed: tt.refreshed}
			if got := svc.shouldRefreshAutoSeedScreenshots(item, "天空", tt.force); got != tt.want {
				t.Fatalf("shouldRefreshAutoSeedScreenshots() = %v, want %v（%s）", got, tt.want, tt.comment)
			}
		})
	}
}
