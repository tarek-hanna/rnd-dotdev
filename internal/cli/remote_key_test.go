package cli

import "testing"

func TestRemoteKeyFor(t *testing.T) {
	cases := []struct {
		ws   string
		name string
		want string
	}{
		{"", "opencode", "opencode"},
		{"   ", "opencode", "opencode"},
		{"work-a", "opencode", "work-a:opencode"},
		{"personal", "5173", "personal:5173"},
	}
	for _, tc := range cases {
		if got := remoteKeyFor(tc.ws, tc.name); got != tc.want {
			t.Errorf("remoteKeyFor(%q, %q) = %q, want %q", tc.ws, tc.name, got, tc.want)
		}
	}
}
