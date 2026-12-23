package fetch

import (
	"testing"
)

func TestExtractDownloadCandidatesUnescapesHTMLEntities(t *testing.T) {
	// YzYY 种子详情页里的下载链接形如 download.php?...&amp;passkey=...&amp;confirm=1
	html := `<a href="https://www.yzyy.org/download.php?info_hash=0c0aa0d0792b9a502eedbbd0cec1137bf4c76974&amp;passkey=abcdef&amp;confirm=1">下载种子</a>`
	candidates := extractDownloadCandidatesFromDetail(html, "https://www.yzyy.org", "yzyy", "https://www.yzyy.org/forum.php?mod=viewthread&tid=6954")
	want := "https://www.yzyy.org/download.php?info_hash=0c0aa0d0792b9a502eedbbd0cec1137bf4c76974&passkey=abcdef&confirm=1"
	if len(candidates) == 0 || candidates[0] != want {
		t.Fatalf("下载候选应解码 HTML 实体，got=%v want=%q", candidates, want)
	}
}
