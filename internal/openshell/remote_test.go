package openshell

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestResolveRemoteTarget(t *testing.T) {
	cases := []struct {
		name      string
		arg       string
		portOvr   int
		httpsOvr  int
		wantName  string
		wantPort  int
		wantHTTPS int
		wantErr   bool
	}{
		{name: "opencode preset", arg: "opencode", wantName: "opencode", wantPort: 4096, wantHTTPS: 8443},
		{name: "opencode preset uppercase", arg: "OPENCODE", wantName: "opencode", wantPort: 4096, wantHTTPS: 8443},
		{name: "preset with overrides", arg: "opencode", portOvr: 5000, httpsOvr: 9443, wantName: "opencode", wantPort: 5000, wantHTTPS: 9443},
		{name: "numeric port", arg: "3000", wantName: "port-3000", wantPort: 3000, wantHTTPS: 3000},
		{name: "agy not a port preset", arg: "agy", wantErr: true},
		{name: "invalid name", arg: "unknown-agent", wantErr: true},
		{name: "port out of range", arg: "70000", wantErr: true},
		{name: "empty arg", arg: "  ", wantErr: true},
		{name: "override out of range", arg: "opencode", httpsOvr: 99999, wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveRemoteTarget(tc.arg, tc.portOvr, tc.httpsOvr)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Name != tc.wantName || got.Port != tc.wantPort || got.HTTPSPort != tc.wantHTTPS {
				t.Fatalf("got %+v, want name=%q port=%d https=%d", got, tc.wantName, tc.wantPort, tc.wantHTTPS)
			}
		})
	}
}

func TestParsePortMapping(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    PortMapping
		wantErr bool
	}{
		{name: "single port", raw: "4200", want: PortMapping{HostPort: 4200, SandboxPort: 4200}},
		{name: "with whitespace", raw: " 6060 ", want: PortMapping{HostPort: 6060, SandboxPort: 6060}},
		{name: "matching host and sandbox", raw: "4200:4200", want: PortMapping{HostPort: 4200, SandboxPort: 4200}},
		{name: "unequal remapping rejected", raw: "6060:3000", wantErr: true},
		{name: "empty", raw: "   ", wantErr: true},
		{name: "non-numeric", raw: "abc", wantErr: true},
		{name: "zero port", raw: "0", wantErr: true},
		{name: "out of range", raw: "65536", wantErr: true},
		{name: "sandbox out of range", raw: "4200:70000", wantErr: true},
		{name: "non-loopback prefix rejected", raw: "0.0.0.0:4200:4200", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParsePortMapping(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got %+v", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestParsePortMappingsRejectsDuplicates(t *testing.T) {
	got, err := ParsePortMappings([]string{"4200", "6060"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 2 || got[0].String() != "127.0.0.1:4200->4200" || got[1].String() != "127.0.0.1:6060->6060" {
		t.Fatalf("unexpected mappings: %+v", got)
	}

	if _, err := ParsePortMappings([]string{"4200", "4200:4200"}); err == nil {
		t.Fatal("expected error for duplicate host port 4200")
	}
}

func TestExecCommandCaptureLimited(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	t.Run("under limit", func(t *testing.T) {
		out, truncated, err := execCommandCaptureLimited(ctx, 1024, "sh", "-c", "printf 'hello world\\n'")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if truncated {
			t.Fatal("expected truncated=false")
		}
		if out != "hello world" {
			t.Fatalf("got %q, want %q", out, "hello world")
		}
	})

	t.Run("truncates and terminates large stream cleanly", func(t *testing.T) {
		// Stream far more than maxBytes; execCommandCaptureLimited must cap at 128 bytes
		// and terminate the child cleanly with truncated=true and err=nil.
		out, truncated, err := execCommandCaptureLimited(ctx, 128, "sh", "-c", "while :; do printf 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx'; done")
		if err != nil {
			t.Fatalf("unexpected error on truncation: %v", err)
		}
		if !truncated {
			t.Fatal("expected truncated=true")
		}
		if len(out) != 128 || out != strings.Repeat("x", 128) {
			t.Fatalf("got len=%d (%q), want 128 'x' chars", len(out), out)
		}
	})

	t.Run("propagates non-zero exit before limit", func(t *testing.T) {
		out, truncated, err := execCommandCaptureLimited(ctx, 1024, "sh", "-c", "echo boom >&2; exit 2")
		if err == nil {
			t.Fatal("expected non-nil error")
		}
		if truncated {
			t.Fatal("expected truncated=false")
		}
		if out != "boom" {
			t.Fatalf("got %q, want %q", out, "boom")
		}
	})

	t.Run("rejects non-positive maxBytes", func(t *testing.T) {
		if _, _, err := execCommandCaptureLimited(ctx, 0, "true"); err == nil {
			t.Fatal("expected error for maxBytes=0")
		}
	})
}
