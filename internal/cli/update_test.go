package cli

import "testing"

func TestReleaseAssetNameForPlatform(t *testing.T) {
	cases := []struct {
		goos   string
		goarch string
		want   string
	}{
		{"darwin", "arm64", "dotdev-darwin-arm64"},
		{"darwin", "amd64", "dotdev-darwin-amd64"},
		{"linux", "amd64", "dotdev-linux-amd64"},
		{"linux", "arm64", "dotdev-linux-arm64"},
		{"linux", "386", ""},
		{"windows", "amd64", ""},
	}
	for _, tc := range cases {
		if got := releaseAssetNameForPlatform(tc.goos, tc.goarch); got != tc.want {
			t.Errorf("releaseAssetNameForPlatform(%q, %q) = %q, want %q", tc.goos, tc.goarch, got, tc.want)
		}
	}
}
