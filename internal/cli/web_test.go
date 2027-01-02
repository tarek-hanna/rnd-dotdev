package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"dotdev/internal/openshell"
	"dotdev/internal/web"
)

func TestWebFlagValidation(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "https-port without remote", args: []string{"--https-port", "8445"}},
		{name: "invalid port too high", args: []string{"--port", "70000"}},
		{name: "invalid https-port too high", args: []string{"--remote", "--https-port", "70000"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newWebCmd()
			cmd.SetArgs(tc.args)
			if err := cmd.Execute(); err == nil {
				t.Fatalf("expected error for args %v, got nil", tc.args)
			}
		})
	}
}

func TestPickWebHTTPSPort(t *testing.T) {
	got, err := pickWebHTTPSPort(nil, nil)
	if err != nil || got != 8443 {
		t.Fatalf("pickWebHTTPSPort(nil, nil) = (%d, %v), want (8443, nil)", got, err)
	}

	cfg := &openshell.Config{
		Remotes: map[string]openshell.RemoteEntry{
			"ws:opencode":  {HTTPSPort: 8443},
			"ws:port-3000": {HTTPSPort: 8444},
		},
	}
	got, err = pickWebHTTPSPort(cfg, nil)
	if err != nil || got != 8445 {
		t.Fatalf("pickWebHTTPSPort(cfg, nil) = (%d, %v), want (8445, nil)", got, err)
	}

	// Avoid ports currently served by Tailscale Serve even if untracked in globCfg.
	activeServe := map[int]struct{}{
		8445: {},
		8446: {},
	}
	got, err = pickWebHTTPSPort(cfg, activeServe)
	if err != nil || got != 8447 {
		t.Fatalf("pickWebHTTPSPort(cfg, activeServe) = (%d, %v), want (8447, nil)", got, err)
	}

	// Exhausting 8443..8543 returns an error.
	allUsed := make(map[int]struct{})
	for p := 8443; p <= 8543; p++ {
		allUsed[p] = struct{}{}
	}
	if _, err := pickWebHTTPSPort(nil, allUsed); err == nil {
		t.Fatal("expected error when all ports 8443..8543 are occupied")
	}
}

func TestParseTailscaleServeHTTPSPorts(t *testing.T) {
	raw := []byte(`{
  "TCP": {
    "443": {"HTTPS": true},
    "8443": {"HTTPS": true}
  },
  "Web": {
    "mac.tail1234.ts.net:8444": {"Handlers": {"/": {"Proxy": "http://127.0.0.1:7777"}}},
    "[fd7a:115c:a1e0::1]:8445": {"Handlers": {"/": {"Proxy": "http://127.0.0.1:7778"}}}
  }
}`)
	got := parseTailscaleServeHTTPSPorts(raw)
	for _, want := range []int{443, 8443, 8444, 8445} {
		if _, ok := got[want]; !ok {
			t.Fatalf("expected port %d in parsed ports, got %v", want, got)
		}
	}
	if len(got) != 4 {
		t.Fatalf("expected 4 parsed ports, got %v", got)
	}

	// Empty or malformed JSON returns an empty map without error.
	if empty := parseTailscaleServeHTTPSPorts(nil); len(empty) != 0 {
		t.Fatalf("expected empty map for nil input, got %v", empty)
	}
	if bad := parseTailscaleServeHTTPSPorts([]byte(`not json`)); len(bad) != 0 {
		t.Fatalf("expected empty map for bad JSON, got %v", bad)
	}
}

func TestCheckWebHTTPSPortConflictAndRemoteRegistryLifecycle(t *testing.T) {
	cfg := &openshell.Config{
		Remotes: map[string]openshell.RemoteEntry{
			"ws:opencode": {HTTPSPort: 8443},
			"web:7777":    {HTTPSPort: 8444},
		},
	}
	activeServe := map[int]struct{}{
		8444: {},
		8445: {},
	}

	// Colliding with another tracked remote fails.
	if err := checkWebHTTPSPortConflict(cfg, "web:7778", 8443, activeServe); err == nil {
		t.Fatal("expected conflict with ws:opencode on 8443")
	}
	// Colliding with another active web remote fails.
	if err := checkWebHTTPSPortConflict(cfg, "web:7778", 8444, activeServe); err == nil {
		t.Fatal("expected conflict with web:7777 on 8444")
	}
	// Colliding with an untracked active tailscale serve port fails.
	if err := checkWebHTTPSPortConflict(cfg, "web:7778", 8445, activeServe); err == nil {
		t.Fatal("expected conflict with active tailscale serve on 8445")
	}
	// Reclaiming selfKey's own port succeeds.
	if err := checkWebHTTPSPortConflict(cfg, "web:7777", 8444, activeServe); err != nil {
		t.Fatalf("expected selfKey reclaim to succeed, got %v", err)
	}
	// Unused port succeeds.
	if err := checkWebHTTPSPortConflict(cfg, "web:7778", 8446, activeServe); err != nil {
		t.Fatalf("expected unused port 8446 to succeed, got %v", err)
	}

	// Verify registerWebRemote / unregisterWebRemote persist and clean up cleanly
	// without clobbering concurrent edits to globCfg.Remotes.
	t.Setenv("HOME", t.TempDir())
	if err := registerWebRemote(7777, 8443, "https://mac.ts.net:8443"); err != nil {
		t.Fatalf("registerWebRemote(7777): %v", err)
	}

	loaded, err := openshell.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	entry, ok := loaded.Remotes["web:7777"]
	if !ok || entry.Name != "web-7777" || entry.Port != 7777 || entry.HTTPSPort != 8443 || entry.URL != "https://mac.ts.net:8443" {
		t.Fatalf("unexpected persisted web:7777 remote: %+v (ok=%v)", entry, ok)
	}

	// Second concurrent instance picks 8444 because web:7777 is persisted.
	nextPort, err := pickWebHTTPSPort(loaded, nil)
	if err != nil || nextPort != 8444 {
		t.Fatalf("second instance pickWebHTTPSPort = (%d, %v), want (8444, nil)", nextPort, err)
	}
	if err := registerWebRemote(7778, nextPort, "https://mac.ts.net:8444"); err != nil {
		t.Fatalf("registerWebRemote(7778): %v", err)
	}

	// Unregistering web:7777 reloads fresh config and preserves web:7778.
	if err := unregisterWebRemote(7777); err != nil {
		t.Fatalf("unregisterWebRemote(7777): %v", err)
	}
	after, err := openshell.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig after unregister: %v", err)
	}
	if _, exists := after.Remotes["web:7777"]; exists {
		t.Fatalf("expected web:7777 to be removed, got %+v", after.Remotes)
	}
	if _, exists := after.Remotes["web:7778"]; !exists {
		t.Fatalf("expected concurrent web:7778 remote to be preserved, got %+v", after.Remotes)
	}
}

func TestListenLoopbackWebAndBanner(t *testing.T) {
	ln, port, err := listenLoopbackWeb(0)
	if err != nil {
		t.Fatalf("listenLoopbackWeb(0) failed: %v", err)
	}
	defer ln.Close()
	if port < defaultWebPortStart || port > defaultWebPortEnd {
		t.Fatalf("unexpected bound port %d", port)
	}

	var buf bytes.Buffer
	printWebBanner(&buf, "http://localhost:7777", "https://mac.ts.net:8443", true, web.PairingCode{
		ShortCode: "ABCD-EFGH",
		ExpiresAt: time.Now().Add(5 * time.Minute),
	}, "QR\n")
	out := buf.String()
	for _, want := range []string{"http://localhost:7777", "https://mac.ts.net:8443", "read-only", "ABCD-EFGH", "QR"} {
		if !strings.Contains(out, want) {
			t.Fatalf("banner missing %q:\n%s", want, out)
		}
	}

	var revokeBuf bytes.Buffer
	printRevokePairing(&revokeBuf, web.PairingCode{
		ShortCode: "WXYZ-1234",
		URL:       "http://localhost:7777/login#code=testtoken",
		ExpiresAt: time.Now().Add(5 * time.Minute),
	})
	revokeOut := revokeBuf.String()
	for _, want := range []string{"All sessions were revoked", "WXYZ-1234", "Scan QR code"} {
		if !strings.Contains(revokeOut, want) {
			t.Fatalf("revoke pairing output missing %q:\n%s", want, revokeOut)
		}
	}
}

func TestBrowserOpenerForOS(t *testing.T) {
	cases := []struct {
		name           string
		goos           string
		display        string
		waylandDisplay string
		want           string
	}{
		{"darwin", "darwin", "", "", "open"},
		{"linux headless", "linux", "", "", ""},
		{"linux x11", "linux", ":0", "", "xdg-open"},
		{"linux wayland", "linux", "", "wayland-0", "xdg-open"},
		{"linux both", "linux", ":0", "wayland-0", "xdg-open"},
		{"unsupported", "freebsd", ":0", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := browserOpenerForOS(tc.goos, tc.display, tc.waylandDisplay); got != tc.want {
				t.Fatalf("browserOpenerForOS(%q, %q, %q) = %q, want %q", tc.goos, tc.display, tc.waylandDisplay, got, tc.want)
			}
		})
	}
}
