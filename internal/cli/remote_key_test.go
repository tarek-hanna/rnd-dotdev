package cli

import (
	"testing"

	"dotdev/internal/openshell"
)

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

func TestNextFreeHTTPSPort(t *testing.T) {
	cfg := openshell.DefaultConfig()
	if got := nextFreeHTTPSPort(cfg, "work-a:opencode", 8443); got != 8443 {
		t.Fatalf("empty remotes: got %d, want 8443", got)
	}

	cfg.Remotes = map[string]openshell.RemoteEntry{
		"work-a:opencode": {HTTPSPort: 8443},
		"work-b:opencode": {HTTPSPort: 8444},
	}
	// Self entry reuses its own port.
	if got := nextFreeHTTPSPort(cfg, "work-a:opencode", 8443); got != 8443 {
		t.Fatalf("self reuse: got %d, want 8443", got)
	}
	// Third workspace skips 8443 and 8444.
	if got := nextFreeHTTPSPort(cfg, "work-c:opencode", 8443); got != 8445 {
		t.Fatalf("next free: got %d, want 8445", got)
	}
}
