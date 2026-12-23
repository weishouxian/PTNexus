package uploader

import (
	"strings"
	"testing"
)

func TestTrimDescriptionAtMovieParams(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "含完整标记及之后内容",
			in:   "影片介绍文字\n\n[color=blue][b]【影片参数】[/b][/color]\nGeneral\nVideo: 12345",
			want: "影片介绍文字",
		},
		{
			name: "标记在开头",
			in:   "[color=blue][b]【影片参数】[/b][/color]\nGeneral\nVideo: 12345",
			want: "",
		},
		{
			name: "标记在中间保留前段",
			in:   "译名 xxx\n年代 2024\n[color=blue][b]【影片参数】[/b][/color]\nVideo: x",
			want: "译名 xxx\n年代 2024",
		},
		{
			name: "不含标记原样返回",
			in:   "普通简介无参数段",
			want: "普通简介无参数段",
		},
		{
			name: "回退：仅中文标题无bbcode",
			in:   "前面介绍\n【影片参数】\n后面 mediainfo",
			want: "前面介绍",
		},
		{
			name: "空串",
			in:   "",
			want: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := TrimDescriptionAtMovieParams(c.in)
			if got != c.want {
				t.Errorf("TrimDescriptionAtMovieParams(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// TestBuildUploadDescriptionKeepsMediaInfoAndScreenshots 回归：正文自带 Quote:/【影片参数】段时，
// 截断必须只作用在正文上，不能把其后拼接的 MediaInfo 块与截图一起删掉。
// 背景：TTG 等站的 body 里带「Quote: + 裸 MediaInfo」，旧实现最后对整体拼接结果做截断，
// 导致发到目标站的简介只剩声明/海报/豆瓣简介（真实事故：zmpt 详情页无 MediaInfo 与截图）。
func TestBuildUploadDescriptionKeepsMediaInfoAndScreenshots(t *testing.T) {
	uploadData := map[string]any{
		"statement":   "[quote]官组作品[/quote]",
		"poster":      "[img]https://img.example/poster.jpg[/img]",
		"body":        "◎简　　介\n剧情介绍正文\nQuote:/nGeneral/nVideo: H.264",
		"mediainfo":   "General\nUnique ID : 123\nVideo: H.264",
		"screenshots": "[img]https://img3.pixhost.to/images/1_s1.png[/img]\n[img]https://img3.pixhost.to/images/1_s2.png[/img]",
	}

	desc := BuildUploadDescription("zmpt", uploadData)

	if !strings.Contains(desc, "剧情介绍正文") {
		t.Error("正文被整体删除了，应保留 Quote: 之前的内容")
	}
	if strings.Contains(desc, "Quote:") {
		t.Error("正文里的 Quote: 段未被截断")
	}
	if !strings.Contains(desc, "[quote]General\nUnique ID : 123") {
		t.Error("MediaInfo 块丢失：截断误伤了拼接在其后的内容")
	}
	if got := strings.Count(desc, "pixhost"); got != 2 {
		t.Errorf("截图数量 = %d，期望 2（截图被截断误删）", got)
	}
	if got := strings.Count(desc, "[img]"); got != 3 {
		t.Errorf("[img] 数量 = %d，期望 3（1 海报 + 2 截图）", got)
	}
	if got := strings.Count(desc, "General"); got != 1 {
		t.Errorf("General 出现 %d 次，期望 1（正文裸 MediaInfo 应被截断，只保留 [quote] 块）", got)
	}
}

// TestBuildUploadDescriptionPTHiveInlinesMediaInfo 回归：PT Hive 简介(descr) 需包含 MediaInfo
// （站点规则要求简介里给出格式/时长/编码等文件细节），且顺序为 正文 -> MediaInfo -> 截图。
func TestBuildUploadDescriptionPTHiveInlinesMediaInfo(t *testing.T) {
	uploadData := map[string]any{
		"statement":   "[quote]官组作品[/quote]",
		"body":        "影片介绍正文",
		"mediainfo":   "General\nDuration : 2 h 5 min",
		"screenshots": "[img]https://img3.pixhost.to/images/1_s1.png[/img]",
	}

	desc := BuildUploadDescription("pthive", uploadData)

	bodyIdx := strings.Index(desc, "影片介绍正文")
	miIdx := strings.Index(desc, "[quote]General\nDuration : 2 h 5 min[/quote]")
	shotIdx := strings.Index(desc, "1_s1.png")
	if miIdx < 0 {
		t.Fatalf("pthive 简介缺少 [quote] 包裹的 MediaInfo: %q", desc)
	}
	if !(bodyIdx < miIdx && miIdx < shotIdx) {
		t.Errorf("顺序错误: body=%d mediainfo=%d screenshot=%d", bodyIdx, miIdx, shotIdx)
	}
}

// TestBuildUploadDescriptionSBPTInlinesMediaInfo 回归：SBPT 无 technical_info 字段且简介要求给出
// 格式/时长/编码等文件细节，MediaInfo 需用 [quote] 内联，顺序为 正文 -> MediaInfo -> 截图。
func TestBuildUploadDescriptionSBPTInlinesMediaInfo(t *testing.T) {
	uploadData := map[string]any{
		"statement":   "[quote]官组作品[/quote]",
		"body":        "影片介绍正文",
		"mediainfo":   "General\nDuration : 1 h 52 min",
		"screenshots": "[img]https://img3.pixhost.to/images/1_s1.png[/img]",
	}

	desc := BuildUploadDescription("sbpt", uploadData)

	bodyIdx := strings.Index(desc, "影片介绍正文")
	miIdx := strings.Index(desc, "[quote]General\nDuration : 1 h 52 min[/quote]")
	shotIdx := strings.Index(desc, "1_s1.png")
	if miIdx < 0 {
		t.Fatalf("sbpt 简介缺少 [quote] 包裹的 MediaInfo: %q", desc)
	}
	if !(bodyIdx < miIdx && miIdx < shotIdx) {
		t.Errorf("顺序错误: body=%d mediainfo=%d screenshot=%d", bodyIdx, miIdx, shotIdx)
	}
}

// TestBuildUploadDescriptionItzMXInlinesMediaInfo 回归：itzmx 无 technical_info 字段且简介要求
// 写出格式/时长/编码等文件细节，MediaInfo 需用 [quote] 内联，顺序为 正文 -> MediaInfo -> 截图。
func TestBuildUploadDescriptionItzMXInlinesMediaInfo(t *testing.T) {
	uploadData := map[string]any{
		"statement":   "[quote]官组作品[/quote]",
		"body":        "影片介绍正文",
		"mediainfo":   "General\nDuration : 1 h 45 min",
		"screenshots": "[img]https://img3.pixhost.to/images/1_s1.png[/img]",
	}

	desc := BuildUploadDescription("itzmx", uploadData)

	bodyIdx := strings.Index(desc, "影片介绍正文")
	miIdx := strings.Index(desc, "[quote]General\nDuration : 1 h 45 min[/quote]")
	shotIdx := strings.Index(desc, "1_s1.png")
	if miIdx < 0 {
		t.Fatalf("itzmx 简介缺少 [quote] 包裹的 MediaInfo: %q", desc)
	}
	if !(bodyIdx < miIdx && miIdx < shotIdx) {
		t.Errorf("顺序错误: body=%d mediainfo=%d screenshot=%d", bodyIdx, miIdx, shotIdx)
	}
}

// TestBuildUploadDescriptionPTerClubKeepsMediaInfo 同口径覆盖 pterclub 分支（mediainfo/bdinfo 用 [hide] 包裹）。
func TestBuildUploadDescriptionPTerClubKeepsMediaInfo(t *testing.T) {
	uploadData := map[string]any{
		"statement":   "[quote]官组作品[/quote]",
		"body":        "◎简　　介\n剧情介绍正文\nQuote:/nGeneral/nVideo: H.264",
		"mediainfo":   "General\nUnique ID : 123",
		"screenshots": "[img]https://img3.pixhost.to/images/1_s1.png[/img]",
	}

	desc := BuildUploadDescription("pterclub", uploadData)

	if !strings.Contains(desc, "[hide=mediainfo]General") {
		t.Error("pterclub MediaInfo 块丢失")
	}
	if !strings.Contains(desc, "pixhost") {
		t.Error("pterclub 截图丢失")
	}
}

// TestBuildUploadDescriptionDropsOldScreenshotsKeepsNew 正文自带旧「更多视频截图」段时，
// 旧图应被截掉，而补在图床上的新截图必须保留（两者都命中同一个截断标记）。
func TestBuildUploadDescriptionDropsOldScreenshotsKeepsNew(t *testing.T) {
	uploadData := map[string]any{
		"body":        "◎简　　介\n正文\n[quote][b]★★★★★ 更多视频截图 ★★★★★[/b][/quote]\n[img]https://old.example/old1.jpg[/img]",
		"mediainfo":   "General\nUnique ID : 9",
		"screenshots": "[img]https://img3.pixhost.to/images/new1.png[/img]",
	}

	desc := BuildUploadDescription("zmpt", uploadData)

	if strings.Contains(desc, "old.example") {
		t.Error("正文里的旧截图段未被截断")
	}
	if !strings.Contains(desc, "img3.pixhost.to") {
		t.Error("新截图被截断误删")
	}
	if !strings.Contains(desc, "Unique ID : 9") {
		t.Error("MediaInfo 被截断误删")
	}
}

// audiences 等站点只回文本「该种子已存在！752873」，没有 <a href> 可抓；必须按 ID 兜底拼详情页，
// 否则上层拿到空 url，自动加下载器会退化成「缺少必要参数 (url, downloaderId)」。
func TestExtractExistingDetailURL(t *testing.T) {
	cases := []struct {
		name    string
		baseURL string
		text    string
		want    string
	}{
		{
			name:    "人人：错误页 h1+p 形态",
			baseURL: "https://audiences.me",
			text:    `<h1>上传失败！</h1><p>该种子已存在！752873</p>`,
			want:    "https://audiences.me/details.php?id=752873",
		},
		{
			name:    "ID 被标签包裹",
			baseURL: "https://audiences.me/",
			text:    `<td id='stdmsg'>该种子已存在！<b>123456</b></td>`,
			want:    "https://audiences.me/details.php?id=123456",
		},
		{
			name:    "英文提示",
			baseURL: "https://example.org",
			text:    `<div>Torrent already exists! 98765</div>`,
			want:    "https://example.org/details.php?id=98765",
		},
		{
			name:    "青蛙：已存在提示后跟着页脚年份，不能误取页脚 2024",
			baseURL: "https://www.qingwapt.com",
			text:    `<h1>上传失败！</h1><p>该种子已存在！</p><div align="center">(c)  <a href="https://www.qingwapt.com">青蛙</a> 2024-2026 Powered by NexusPHP</div>`,
			want:    "",
		},
		{
			name:    "已存在但无 ID",
			baseURL: "https://audiences.me",
			text:    `<h1>上传失败！</h1><p>该种子已存在，请返回检查。</p>`,
			want:    "",
		},
		{
			name:    "普通校验失败页不误判",
			baseURL: "https://audiences.me",
			text:    `<h1>上传失败！</h1><p>非完结剧集需在主标题内标明集数 SxxExx 。</p>`,
			want:    "",
		},
		{
			name:    "空 baseURL",
			baseURL: "",
			text:    `<p>该种子已存在！752873</p>`,
			want:    "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ExtractExistingDetailURL(tc.baseURL, tc.text); got != tc.want {
				t.Fatalf("ExtractExistingDetailURL() = %q, want %q", got, tc.want)
			}
		})
	}
}
