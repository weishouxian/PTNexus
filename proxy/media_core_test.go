package main

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestBuildRandomScreenshotPointsForDuration(t *testing.T) {
	points := buildRandomScreenshotPointsForDuration(180, 3)
	if len(points) != 3 {
		t.Fatalf("expected 3 points, got %d: %v", len(points), points)
	}
	for i, point := range points {
		if point <= 0 || point >= 180 {
			t.Fatalf("point out of range at %d: %v", i, points)
		}
		if i > 0 && points[i] < points[i-1] {
			t.Fatalf("points are not sorted: %v", points)
		}
	}
}

func TestBuildRandomScreenshotPointsForDurationClampsCount(t *testing.T) {
	points := buildRandomScreenshotPointsForDuration(180, 99)
	if len(points) != 10 {
		t.Fatalf("expected count to be clamped to 10, got %d", len(points))
	}
}

func TestPixhostUploadConfigUsesConfiguredDomain(t *testing.T) {
	cfg := newPixhostUploadConfig("https://img99.pixhost.to/path")
	if cfg.DirectHost != "img99.pixhost.to" {
		t.Fatalf("DirectHost = %q, want img99.pixhost.to", cfg.DirectHost)
	}
	if cfg.UploadAPIURL != "https://api.pixhost.to/images" {
		t.Fatalf("UploadAPIURL = %q, want https://api.pixhost.to/images", cfg.UploadAPIURL)
	}
}

func TestNormalizePixhostShowURLUsesConfiguredDomain(t *testing.T) {
	cfg := newPixhostUploadConfig("img99.pixhost.to")
	got := normalizePixhostShowURL("https://pixhost.to/show/123/example.jpg", cfg)
	want := "https://img99.pixhost.to/images/123/example.jpg"
	if got != want {
		t.Fatalf("normalizePixhostShowURL() = %q, want %q", got, want)
	}
}

func TestLooksLikeBrokenToneMapRejectsUniformGreen(t *testing.T) {
	path := writeTestPNG(t, image.NewRGBA(image.Rect(0, 0, 64, 64)), func(x, y int) (uint8, uint8, uint8) {
		return 0, 200, 20
	})
	if !looksLikeBrokenToneMap(path) {
		t.Fatalf("uniform green frame should be reported as broken")
	}
}

func TestLooksLikeBrokenToneMapRejectsBlankFrame(t *testing.T) {
	path := writeTestPNG(t, image.NewRGBA(image.Rect(0, 0, 64, 64)), func(x, y int) (uint8, uint8, uint8) {
		return 0, 0, 0
	})
	if !looksLikeBrokenToneMap(path) {
		t.Fatalf("uniform black frame should be reported as broken")
	}
}

func TestLooksLikeBrokenToneMapAcceptsNormalFrame(t *testing.T) {
	path := writeTestPNG(t, image.NewRGBA(image.Rect(0, 0, 64, 64)), func(x, y int) (uint8, uint8, uint8) {
		return uint8(40 + x*3), uint8(60 + y*2), uint8(120 + x)
	})
	if looksLikeBrokenToneMap(path) {
		t.Fatalf("normal photo-like frame should not be reported as broken")
	}
}

func TestLooksLikeBrokenToneMapToleratesMissingFile(t *testing.T) {
	if looksLikeBrokenToneMap(filepath.Join(t.TempDir(), "missing.png")) {
		t.Fatalf("missing file must not be reported as broken")
	}
}

// writeTestPNG 生成一张测试 PNG，按给定着色函数填充像素。
func writeTestPNG(t *testing.T, img *image.RGBA, shade func(x, y int) (uint8, uint8, uint8)) string {
	t.Helper()
	bounds := img.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b := shade(x, y)
			img.Set(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	path := filepath.Join(t.TempDir(), "frame.png")
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("create png: %v", err)
	}
	defer file.Close()
	if err := png.Encode(file, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return path
}
