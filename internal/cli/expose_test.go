package cli

import (
	"bytes"
	"strings"
	"testing"

	"dotdev/internal/openshell"
)

func TestFormatWorkspacePorts(t *testing.T) {
	if got := formatWorkspacePorts(nil, "app"); got != "-" {
		t.Fatalf("got %q, want -", got)
	}
	cfg := &openshell.Config{
		Forwards: map[string]openshell.ForwardEntry{
			"app:6060":   {HostPort: 6060, SandboxPort: 3000, Source: "config"},
			"app:4200":   {HostPort: 4200, SandboxPort: 4200, Source: "ad-hoc"},
			"other:5173": {HostPort: 5173, SandboxPort: 5173, Source: "config"},
		},
	}
	got := formatWorkspacePorts(cfg, "app")
	want := "127.0.0.1:4200->4200, 127.0.0.1:6060->3000"
	if got != want {
		t.Fatalf("formatWorkspacePorts = %q, want %q", got, want)
	}
}

func TestExposeNoArgsShowsHelpAndUsageError(t *testing.T) {
	cmd := newExposeCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(nil)

	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected usage error when called without args")
	}
	if !strings.Contains(err.Error(), "list") {
		t.Fatalf("expected error to mention `list`, got: %v", err)
	}
	if !strings.Contains(buf.String(), "Usage:") {
		t.Fatalf("expected help output, got: %q", buf.String())
	}
}
