package autoseed

import (
	"testing"
)

// TestAutoSeedScreenshotRefreshModeFromSeedRow 校验「发布前是否重截」的三态判定。
// 参数/返回：无。
// 失败场景：源站自带图床截图未触发升级重截、或自有图床截图被多余重截时 t.Fatalf。
// 副作用：无（纯函数）。
func TestAutoSeedScreenshotRefreshModeFromSeedRow(t *testing.T) {
	skyScreenshots := "[img]https://img.hdsky.me/images/2022/05/27/j60gH.png[/img]\n" +
		"[img]https://img.hdsky.me/images/2026/12/08/TUFepq.jpg[/img]"
	ownScreenshots := "[img]https://img3.pixhost.to/images/7812/824309202_s1_00h01m35s.png[/img]\n" +
		"[img]https://img2.pixhost.cc/images/7812/a.jpg[/img]"

	cases := []struct {
		name    string
		site    string
		row     map[string]any
		want    autoSeedScreenshotRefreshMode
		comment string
	}{
		{
			name:    "天空源站自带图床截图-升级重截",
			site:    "天空",
			row:     map[string]any{"screenshots": skyScreenshots, "screenshot_review_status": "none"},
			want:    autoSeedScreenshotUpgrade,
			comment: "源站图床的图发到目标站易裂图，应换成自截截图，失败可回退",
		},
		{
			name:    "自有图床截图-直接复用",
			site:    "天空",
			row:     map[string]any{"screenshots": ownScreenshots, "screenshot_review_status": "none"},
			want:    autoSeedScreenshotSkip,
			comment: "已经是自己上传的截图，不需要每次发布都重截一遍",
		},
		{
			name:    "部分自有部分源站-升级重截",
			site:    "天空",
			row:     map[string]any{"screenshots": ownScreenshots + "\n[img]https://img.hdsky.me/images/2026/12/08/TUFepq.jpg[/img]", "screenshot_review_status": "none"},
			want:    autoSeedScreenshotUpgrade,
			comment: "混入源站图就整体重做，避免目标站出现裂图",
		},
		{
			name:    "库里没有截图-必须重截",
			site:    "天空",
			row:     map[string]any{"screenshots": ""},
			want:    autoSeedScreenshotRequired,
			comment: "没有截图就没有可回退的数据",
		},
		{
			name:    "待人工确认-升级重截",
			site:    "天空",
			row:     map[string]any{"screenshots": skyScreenshots, "screenshot_review_status": "pending"},
			want:    autoSeedScreenshotUpgrade,
			comment: "待人工确认说明现有截图质量存疑，重截但不阻断发布",
		},
		{
			name:    "恒刷源站NovaHD-必须重截",
			site:    "NovaHD",
			row:     map[string]any{"screenshots": ownScreenshots, "screenshot_review_status": "none"},
			want:    autoSeedScreenshotRequired,
			comment: "NovaHD 源站截图口径不可信，一贯强制重截",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got := autoSeedScreenshotRefreshModeFromSeedRow(tt.site, tt.row, nil)
			if got != tt.want {
				t.Fatalf("autoSeedScreenshotRefreshModeFromSeedRow() = %v, want %v（%s）", got, tt.want, tt.comment)
			}
		})
	}
}

// TestShouldRefreshAutoSeedScreenshotsUpgradeSource 校验升级重截在布尔判定上也放行。
// 参数/返回：无。
// 失败场景：源站图床截图没有触发刷新时 t.Fatalf。
// 副作用：无（使用内存中的假仓储）。
func TestShouldRefreshAutoSeedScreenshotsUpgradeSource(t *testing.T) {
	row := map[string]any{
		"screenshots":              "[img]https://img.hdsky.me/images/2026/12/08/TUFepq.jpg[/img]",
		"screenshot_review_status": "none",
	}
	mode := autoSeedScreenshotRefreshModeFromSeedRow("天空", row, nil)
	if mode == autoSeedScreenshotSkip {
		t.Fatalf("源站自带图床截图不应被判为跳过")
	}
	if mode != autoSeedScreenshotUpgrade {
		t.Fatalf("应判为升级重截，实际 %v", mode)
	}
}
