package torrentcache

import (
	"os"
	"path/filepath"
	"testing"
)

// minimalTorrent 是一份结构完整的最小 torrent（单文件 + announce + info 字典）。
// 期望 infohash 由 info 字典原始字节的 SHA1 计算得出，用于校验解析只取 info 区间。
var minimalTorrent = []byte("d8:announce22:http://example.com/ann4:infod6:lengthi12345e4:name4:test12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaaee")

func TestInfoHash(t *testing.T) {
	hash, err := InfoHash(minimalTorrent)
	if err != nil {
		t.Fatalf("InfoHash 返回错误: %v", err)
	}
	const want = "b6d0287d03e39d0412a6c350f6bca8347b263f7f"
	if hash != want {
		t.Fatalf("infohash 不匹配 got=%s want=%s", hash, want)
	}
}

func TestInfoHashRejectsInvalid(t *testing.T) {
	if _, err := InfoHash(nil); err == nil {
		t.Fatal("空内容应当返回错误")
	}
	if _, err := InfoHash([]byte("not-a-torrent")); err == nil {
		t.Fatal("非法 bencode 应当返回错误")
	}
	if _, err := InfoHash([]byte("d8:announce3:abce")); err == nil {
		t.Fatal("缺少 info 字典应当返回错误")
	}
}

func TestNormalizeHash(t *testing.T) {
	if got := NormalizeHash("  B6D0287D03E39D0412A6C350F6BCA8347B263F7F "); got != "b6d0287d03e39d0412a6c350f6bca8347b263f7f" {
		t.Fatalf("大写与空白未正确规范化 got=%s", got)
	}
	if got := NormalizeHash("xyz"); got != "" {
		t.Fatalf("非法 hash 应返回空串 got=%s", got)
	}
	if got := NormalizeHash("b6d0287d03e39d0412a6c350f6bca8347b263f7f00"); got != "" {
		t.Fatalf("超长 hash 应返回空串 got=%s", got)
	}
}

func TestSaveReadExists(t *testing.T) {
	t.Setenv(DirEnv, t.TempDir())
	// 重置目录缓存，让 DirEnv 生效。
	dirOnce.Do(func() {})
	dirPath = os.Getenv(DirEnv)

	hash, err := Save(minimalTorrent)
	if err != nil {
		t.Fatalf("Save 返回错误: %v", err)
	}
	if !Exists(hash) {
		t.Fatal("保存后 Exists 应为 true")
	}
	content, err := Read(hash)
	if err != nil {
		t.Fatalf("Read 返回错误: %v", err)
	}
	if string(content) != string(minimalTorrent) {
		t.Fatal("读回内容与写入不一致")
	}
	if _, err := os.Stat(filepath.Join(Dir(), hash+".torrent")); err != nil {
		t.Fatalf("缓存文件未落盘: %v", err)
	}
	// 幂等：重复保存不应报错。
	if _, err := Save(minimalTorrent); err != nil {
		t.Fatalf("重复 Save 返回错误: %v", err)
	}
	if _, err := Read("0000000000000000000000000000000000000000"); err == nil {
		t.Fatal("读取不存在的缓存应当返回错误")
	}
}
