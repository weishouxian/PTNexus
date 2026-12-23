package media

import "testing"

func TestNormalizeBitDepthToken(t *testing.T) {
	cases := []struct{ input, want string }{
		{"Out of Order 2024 1080p WEB-DL 10bits HEVC AAC5.1-ZmWeb", "Out of Order 2024 1080p WEB-DL 10bit HEVC AAC5.1-ZmWeb"},
		{"Movie 2024 1080p 10 bits HEVC-GROUP", "Movie 2024 1080p 10bit HEVC-GROUP"},
		{"Movie 2024 1080p 10bit HEVC-GROUP", "Movie 2024 1080p 10bit HEVC-GROUP"},
		{"Movie 2024 1080p Hi10P HEVC-GROUP", "Movie 2024 1080p Hi10P HEVC-GROUP"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := NormalizeBitDepthToken(tc.input); got != tc.want {
			t.Errorf("NormalizeBitDepthToken(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}
