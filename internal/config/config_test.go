package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadConfigMissingReturnsDefault(t *testing.T) {
	cfg, err := LoadConfig(t.TempDir())
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if cfg.Name != "" || len(cfg.Packages) != 0 || cfg.Network.AllowRegistries {
		t.Fatalf("unexpected non-empty defaults: %+v", cfg)
	}
}

func TestLoadConfigParsesWorkspace(t *testing.T) {
	dir := t.TempDir()
	raw := `name: work-product-a
base_image: ghcr.io/example/base:1.0.0
packages:
  - build-essential
network:
  allow_registries: true
  allow_hosts:
    - api.nuget.org
  binaries:
    - /home/agent/.local/go/bin/go
  ports:
    - "4200"
    - "6060:6060"
creds:
  global:
    - OPENROUTER_API_KEY
  workspace:
    - GH_TOKEN_A
`
	if err := os.WriteFile(filepath.Join(dir, ConfigFileName), []byte(raw), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if cfg.Name != "work-product-a" {
		t.Fatalf("Name = %q, want work-product-a", cfg.Name)
	}
	if cfg.BaseImage != "ghcr.io/example/base:1.0.0" {
		t.Fatalf("BaseImage = %q", cfg.BaseImage)
	}
	if !cfg.Network.AllowRegistries || len(cfg.Network.AllowHosts) != 1 || len(cfg.Network.Binaries) != 1 || len(cfg.Network.Ports) != 2 {
		t.Fatalf("unexpected Network: %+v", cfg.Network)
	}
	if len(cfg.Creds.Global) != 1 || len(cfg.Creds.Workspace) != 1 {
		t.Fatalf("unexpected Creds: %+v", cfg.Creds)
	}
}

func TestLoadConfigValidation(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"base_image leading dash", "base_image: \"--bad\"\n"},
		{"base_image whitespace", "base_image: \"ubuntu 26.04\"\n"},
		{"binary relative path", "network:\n  binaries:\n    - bin/node\n"},
		{"binary whitespace", "network:\n  binaries:\n    - \"/usr/bin/my tool\"\n"},
		{"port empty", "network:\n  ports:\n    - \"\"\n"},
		{"port non-numeric", "network:\n  ports:\n    - \"vite\"\n"},
		{"port out of range", "network:\n  ports:\n    - \"70000\"\n"},
		{"port non-loopback prefix", "network:\n  ports:\n    - \"0.0.0.0:4200:4200\"\n"},
		{"port unequal remapping", "network:\n  ports:\n    - \"6060:3000\"\n"},
		{"port duplicate host", "network:\n  ports:\n    - \"4200\"\n    - \"4200:4200\"\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, ConfigFileName), []byte(tc.raw), 0o644); err != nil {
				t.Fatalf("write config: %v", err)
			}
			if _, err := LoadConfig(dir); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestWriteStarterFilesNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	created, err := WriteStarterFiles(dir)
	if err != nil {
		t.Fatalf("WriteStarterFiles failed: %v", err)
	}
	if !created {
		t.Fatal("expected starter config to be created")
	}
	data, err := os.ReadFile(filepath.Join(dir, ConfigFileName))
	if err != nil {
		t.Fatalf("read starter: %v", err)
	}
	for _, want := range []string{"# - /home/agent/.local/go/bin/go", "# - /home/agent/.bun/bin/bun", "# - /home/agent/.local/bin/uv", "ports: []"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("starter config missing %q", want)
		}
	}
	created2, err := WriteStarterFiles(dir)
	if err != nil {
		t.Fatalf("second WriteStarterFiles failed: %v", err)
	}
	if created2 {
		t.Fatal("expected existing config not to be overwritten")
	}
}

func TestSanitizeName(t *testing.T) {
	cases := map[string]string{
		"My_Project":     "my-project",
		"  hello.world ": "hello-world",
		"---":            "workspace",
		"":               "workspace",
		"Work--A":        "work-a",
	}
	for in, want := range cases {
		if got := SanitizeName(in); got != want {
			t.Errorf("SanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
}
