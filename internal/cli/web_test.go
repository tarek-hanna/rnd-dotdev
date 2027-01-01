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
	if got := pickWebHTTPSPort(nil); got != 8443 {
		t.Fatalf("got %d, want 8443", got)
	}
	cfg := &openshell.Config{
		Remotes: map[string]openshell.RemoteEntry{
			"ws:opencode":  {HTTPSPort: 8443},
			"ws:port-3000": {HTTPSPort: 8444},
		},
	}
	if got := pickWebHTTPSPort(cfg); got != 8445 {
		t.Fatalf("got %d, want 8445", got)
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
