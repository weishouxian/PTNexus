package migrationflow

import (
	"strings"
	"testing"
)

func TestBuildBDInfoProxyCandidatesUsesContentPathFirstAndKeepsTrailingSpace(t *testing.T) {
	contentPath := "/downloads/Ghosts -LuckWeb /Ghosts -LuckWeb.mkv"
	save := "/downloads"
	name := "Ghosts -LuckWeb"

	got := buildBDInfoProxyCandidates([]string{save, save}, name, contentPath)
	if len(got) == 0 {
		t.Fatal("candidates empty")
	}
	if got[0] != contentPath {
		t.Fatalf("first candidate = %q, want raw content_path %q", got[0], contentPath)
	}
	wantJoined := "/downloads/Ghosts -LuckWeb"
	if len(got) != 2 || got[1] != wantJoined {
		t.Fatalf("candidates = %v, want [contentPath %q]", got, wantJoined)
	}
	for _, c := range got {
		if c == save {
			t.Fatalf("bare save_path 不能作为 BDInfo 候选: %v", got)
		}
	}
}

func TestBuildBDInfoProxyCandidatesFallsBackToSavePathJoin(t *testing.T) {
	got := buildBDInfoProxyCandidates([]string{"/downloads", "/mnt/downloads"}, "Movie.2024", "")
	want := []string{"/downloads/Movie.2024", "/mnt/downloads/Movie.2024"}
	if len(got) != len(want) {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("candidates[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestBuildBDInfoRemoteCandidatesKeepsContentPathRaw(t *testing.T) {
	contentPath := "/downloads/Movie /Movie.mkv"
	got := buildBDInfoRemoteCandidates("/downloads", "Movie", contentPath)
	if len(got) == 0 || got[0] != contentPath {
		t.Fatalf("local candidates = %v, want content_path 原样在前", got)
	}
	if strings.TrimSpace(got[0]) == "" {
		t.Fatal("unexpected blank content path")
	}
}

func TestIsNonDiscMediaContentPath(t *testing.T) {
	cases := map[string]bool{
		"/downloads/Ghosts -LuckWeb /Ghosts -LuckWeb.mkv": true,
		"/downloads/Movie.2024.mp4":                       true,
		"/downloads/Movie.2024.MP4":                       true,
		"/downloads/Movie.2024.iso":                       false,
		"/downloads/Movie.2024":                           false,
		"/downloads/Movie 2024/BDMV":                      false,
		"":                                                false,
	}
	for input, want := range cases {
		if got := isNonDiscMediaContentPath(input); got != want {
			t.Fatalf("isNonDiscMediaContentPath(%q) = %v, want %v", input, got, want)
		}
	}
}

func TestBuildBDInfoRemoteCandidatesDropsBareSavePath(t *testing.T) {
	got := buildBDInfoRemoteCandidates("/downloads", "Ghosts -LuckWeb", "")
	for _, c := range got {
		if c == "/downloads" {
			t.Fatalf("裸 save_path 不能进入本地候选: %v", got)
		}
	}
	if len(got) != 1 || got[0] != "/downloads/Ghosts -LuckWeb" {
		t.Fatalf("local candidates = %v", got)
	}
}
