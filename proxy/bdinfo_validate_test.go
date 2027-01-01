package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTestBlurayDisc 构造一个最小可用的蓝光根目录（BDMV/index.bdmv）。
func writeTestBlurayDisc(t *testing.T, root string) {
	t.Helper()
	bdmv := filepath.Join(root, "BDMV")
	if err := os.MkdirAll(bdmv, 0o755); err != nil {
		t.Fatalf("mkdir bdmv: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bdmv, "index.bdmv"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write index.bdmv: %v", err)
	}
}

func TestNormalizePathPreservesTrailingSpace(t *testing.T) {
	raw := "/downloads/Movie Name -LuckWeb "
	got := normalizePath(raw)
	if !strings.HasSuffix(got, " ") {
		t.Fatalf("normalizePath() = %q, trailing space must be preserved", got)
	}
	if want := filepath.Clean(raw); got != want {
		t.Fatalf("normalizePath() = %q, want %q", got, want)
	}
	if blank := normalizePath("   "); blank != "" {
		t.Fatalf("normalizePath(blank) = %q, want empty", blank)
	}
}

func TestValidateBDInfoRemotePathRejectsSharedDownloadRoot(t *testing.T) {
	root := t.TempDir()
	// 模拟共享下载根：直接放了多个 ISO。
	if err := os.WriteFile(filepath.Join(root, "a.iso"), []byte("a"), 0o644); err != nil {
		t.Fatalf("write a.iso: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "b.iso"), []byte("b"), 0o644); err != nil {
		t.Fatalf("write b.iso: %v", err)
	}
	if _, err := validateBDInfoRemotePath(root); err == nil {
		t.Fatalf("共享下载根（多个 ISO）必须被拒绝")
	}
}

func TestValidateBDInfoRemotePathRejectsNonISOMediaFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "movie.mkv")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatalf("write mkv: %v", err)
	}
	if _, err := validateBDInfoRemotePath(file); err == nil {
		t.Fatalf("mkv 文件必须被拒绝")
	}
}

func TestValidateBDInfoRemotePathAcceptsSingleISODirectory(t *testing.T) {
	root := t.TempDir()
	iso := filepath.Join(root, "movie.iso")
	if err := os.WriteFile(iso, []byte("x"), 0o644); err != nil {
		t.Fatalf("write iso: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "readme.nfo"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write nfo: %v", err)
	}
	resolved, err := validateBDInfoRemotePath(root)
	if err != nil {
		t.Fatalf("单 ISO 目录应被接受: %v", err)
	}
	if resolved != iso {
		t.Fatalf("resolved = %q, want %q", resolved, iso)
	}
}

func TestValidateBDInfoRemotePathAcceptsBlurayDisc(t *testing.T) {
	root := t.TempDir()
	writeTestBlurayDisc(t, root)
	resolved, err := validateBDInfoRemotePath(root)
	if err != nil {
		t.Fatalf("蓝光原盘目录应被接受: %v", err)
	}
	if resolved != root {
		t.Fatalf("resolved = %q, want %q", resolved, root)
	}
}

func TestValidateBDInfoRemotePathRejectsPlainDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "movie.mkv"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write mkv: %v", err)
	}
	if _, err := validateBDInfoRemotePath(root); err == nil {
		t.Fatalf("只有 mkv 的目录必须被拒绝")
	}
}

func TestValidateBDInfoRemotePathAcceptsMultiDiscRoot(t *testing.T) {
	root := t.TempDir()
	writeTestBlurayDisc(t, filepath.Join(root, "Disc1"))
	writeTestBlurayDisc(t, filepath.Join(root, "Disc2"))
	resolved, err := validateBDInfoRemotePath(root)
	if err != nil {
		t.Fatalf("多盘目录应被接受: %v", err)
	}
	if resolved != root {
		t.Fatalf("resolved = %q, want %q", resolved, root)
	}
}

func TestValidateBDInfoRemotePathRejectsMissingPath(t *testing.T) {
	if _, err := validateBDInfoRemotePath(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatalf("不存在的路径必须被拒绝")
	}
}
