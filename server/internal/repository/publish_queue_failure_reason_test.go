package repository

import (
	"strings"
	"testing"
)

func TestDeriveQueueFailureReason(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "站点拒绝（新流程写入的短原因）",
			in:   "站点拒绝上传: 上传被拒: 你没有发布种子的权限。如果你是普通会员，请到候选区提交你的发布请求",
			want: "你没有发布种子的权限。如果你是普通会员，请到候选区提交你的发布请求",
		},
		{
			name: "重试耗尽 + 站点错误提示",
			in: "超过最大重试次数(3): --- [步骤2] 开始发布种子到 烧包 ---\n" +
				"发布字段摘要: site=ptsbao category=type:401\n" +
				"站点错误提示: 上传被拒: 你没有发布种子的权限。",
			want: "你没有发布种子的权限。",
		},
		{
			name: "老记录里整段 HTML 摘要需剥标签",
			in: "超过最大重试次数(3): --- [步骤2] ---\n站点响应摘要: 返回 HTML 页面 (title=烧包 :: 上传失败！) <html><body><p>你没有发布种子的权限。</p></body></html>",
			want: "返回 HTML 页面 (title=烧包 :: 上传失败！) 你没有发布种子的权限。",
		},
		{
			name: "纯文本错误首行",
			in:   "读取种子文件失败: open /app/data/a.torrent: no such file or directory\n第二行忽略",
			want: "读取种子文件失败: open /app/data/a.torrent: no such file or directory",
		},
		{
			name: "空字符串",
			in:   "",
			want: "",
		},
		{
			name: "只有换行",
			in:   "   \n  \n",
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := deriveQueueFailureReason(tc.in); got != tc.want {
				t.Fatalf("deriveQueueFailureReason 结果不符\nwant: %q\ngot:  %q", tc.want, got)
			}
		})
	}
}

func TestDeriveQueueFailureReasonTruncatesLongText(t *testing.T) {
	long := strings.Repeat("权限不足", 200)
	got := deriveQueueFailureReason(long)
	runes := []rune(got)
	if len(runes) > queueFailureReasonLimit+1 {
		t.Fatalf("超长原因应截断到 %d 字符，实际 %d", queueFailureReasonLimit, len(runes))
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("截断后应以省略号结尾，实际：%q", got)
	}
}
