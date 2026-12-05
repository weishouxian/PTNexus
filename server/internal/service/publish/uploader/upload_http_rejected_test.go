package uploader

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ptsbaoNoPermissionPage 简化自烧包（ptsbao）实际返回的上传失败页：
// 标题只有「对不起...」，原因写在 td.text 里，既没有 <h1> 失败标题，也没有 id='stdmsg' 提示块，
// 因此只能靠「权限句式」兜底识别（2026-12-03 实测）。
const ptsbaoNoPermissionPage = `<!DOCTYPE html>
<html><head><title>烧包 :: 上传失败！ - Powered by NexusPHP</title></head>
<body>
<div id="ad"><p>站点公告：带限转标签的种子在发布后七日之内未经同意禁止转载。</p></div>
<h2>对不起...</h2>
<table><tr><td class="text">你没有发布种子的权限。如果你是普通会员，请到候选区提交你的发布请求（请查看常见问题中的「发布」）部分</td></tr></table>
</body></html>`

func TestExtractUploadNoticeFromNoPermissionPage(t *testing.T) {
	notice := extractUploadNotice(ptsbaoNoPermissionPage)
	if !strings.Contains(notice, "没有发布种子的权限") {
		t.Fatalf("应提取出无发种权限提示，实际：%q", notice)
	}
}

func TestExtractUploadNoticeIgnoresAnnouncementParagraph(t *testing.T) {
	// 公告段落虽然也含「禁止转载」，但不属于本次上传的拒绝原因，不能被当成提示返回。
	notice := extractUploadNotice(ptsbaoNoPermissionPage)
	if strings.Contains(notice, "限转标签") {
		t.Fatalf("不应把站点公告当成失败原因，实际：%q", notice)
	}
}

func TestExtractUploadNoticeFromEnglishPermissionDenial(t *testing.T) {
	// 英文站同样会有「无上传权限」的提示页，避免只认中文句式导致漏判。
	page := `<html><head><title>Upload failed</title></head><body>` +
		`<p>Sorry, you do not have permission to upload torrents.</p></body></html>`
	notice := extractUploadNotice(page)
	if !strings.Contains(notice, "permission") {
		t.Fatalf("应提取英文无权限提示，实际：%q", notice)
	}
}

func TestTryUploadTorrentMarksPermissionDenialAsRejected(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(ptsbaoNoPermissionPage))
	}))
	defer server.Close()

	_, _, detail, err := TryUploadTorrent(
		server.URL+"/takeupload.php",
		server.URL,
		"c=1",
		"file",
		[]byte("d8:announce3:url4:infod4:name1:aee"),
		"sample.torrent",
		map[string]string{},
	)
	if err == nil {
		t.Fatalf("站点拒绝时不应返回成功，detail：\n%s", detail)
	}

	reason, isRejected := AsRejectedError(err)
	if !isRejected {
		t.Fatalf("应识别为确定性拒绝（RejectedError），实际错误：%v\ndetail：\n%s", err, detail)
	}
	if !strings.Contains(reason, "没有发布种子的权限") {
		t.Fatalf("拒绝原因应保留站点原话，实际：%q", reason)
	}
}
