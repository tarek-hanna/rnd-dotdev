package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoadConfigMissingReturnsDefault(t *testing.T) {
	dir := t.TempDir()
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if cfg.Image != DefaultImage {
		t.Errorf("Image = %q, want %q", cfg.Image, DefaultImage)
	}
	if cfg.Shell != DefaultShell {
		t.Errorf("Shell = %q, want %q", cfg.Shell, DefaultShell)
	}
	if cfg.Env == nil {
		t.Errorf("Env should be non-nil empty map")
	}
}

func TestLoadConfigParsesAndFillsDefaults(t *testing.T) {
	dir := t.TempDir()
	content := `
packages:
  - git
  - jq
env:
  FOO: bar
ports:
  - "3000:3000"
volumes:
  - "cache:/var/cache/apt"
`
	if err := os.WriteFile(filepath.Join(dir, ConfigFileName), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if cfg.Image != DefaultImage || cfg.Shell != DefaultShell {
		t.Errorf("defaults not applied: image=%q shell=%q", cfg.Image, cfg.Shell)
	}
	if !reflect.DeepEqual(cfg.Packages, []string{"git", "jq"}) {
		t.Errorf("Packages = %v, want [git jq]", cfg.Packages)
	}
	if cfg.Env["FOO"] != "bar" {
		t.Errorf("Env[FOO] = %q, want bar", cfg.Env["FOO"])
	}
}

func TestWriteStarterFilesNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, EnvFileName)
	customEnv := "CUSTOM=1\n"
	if err := os.WriteFile(envPath, []byte(customEnv), 0o644); err != nil {
		t.Fatal(err)
	}

	createdEnv, createdCfg, err := WriteStarterFiles(dir)
	if err != nil {
		t.Fatalf("WriteStarterFiles() error = %v", err)
	}
	if createdEnv {
		t.Errorf("createdEnv = true, want false")
	}
	if !createdCfg {
		t.Errorf("createdCfg = false, want true")
	}

	gotEnv, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotEnv) != customEnv {
		t.Errorf("existing .env overwritten: got %q, want %q", string(gotEnv), customEnv)
	}

	// Second call creates neither.
	createdEnv, createdCfg, err = WriteStarterFiles(dir)
	if err != nil {
		t.Fatalf("second WriteStarterFiles() error = %v", err)
	}
	if createdEnv || createdCfg {
		t.Errorf("expected no files created on second call, got env=%v cfg=%v", createdEnv, createdCfg)
	}
}

func TestLoadDotEnv(t *testing.T) {
	dir := t.TempDir()
	// Missing file returns empty map without error.
	m, err := LoadDotEnv(dir)
	if err != nil || len(m) != 0 {
		t.Fatalf("missing .env: got map=%v err=%v", m, err)
	}

	content := `
# comment line
PLAIN=value
export EXPORTED=hello
DOUBLE="quoted $(not_expanded)"
SINGLE='single value'
EMPTY=
`
	if err := os.WriteFile(filepath.Join(dir, EnvFileName), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	m, err = LoadDotEnv(dir)
	if err != nil {
		t.Fatalf("LoadDotEnv() error = %v", err)
	}
	want := map[string]string{
		"PLAIN":    "value",
		"EXPORTED": "hello",
		"DOUBLE":   "quoted $(not_expanded)",
		"SINGLE":   "single value",
		"EMPTY":    "",
	}
	if !reflect.DeepEqual(m, want) {
		t.Errorf("LoadDotEnv() = %#v, want %#v", m, want)
	}
}

func TestMergeEnvPrecedence(t *testing.T) {
	cfgEnv := map[string]string{"A": "cfg", "B": "cfg", "C": "cfg"}
	dotEnv := map[string]string{"B": "dotenv", "C": "dotenv"}
	cliEnv := []string{"C=cli", "D=cli"}

	got, err := MergeEnv(cfgEnv, dotEnv, cliEnv)
	if err != nil {
		t.Fatalf("MergeEnv() error = %v", err)
	}
	want := []string{"A=cfg", "B=dotenv", "C=cli", "D=cli"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MergeEnv() = %v, want %v", got, want)
	}

	if _, err := MergeEnv(nil, nil, []string{"NOEQUALS"}); err == nil {
		t.Errorf("expected error for invalid cliEnv item")
	}
}

func TestSanitizeNameAndDeriveName(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"My App!", "my-app"},
		{"---foo_bar.1---", "foo_bar.1"},
		{"...", "dotdev"},
		{"", "dotdev"},
		{"  RND-DotDev  ", "rnd-dotdev"},
	}
	for _, tc := range tests {
		if got := SanitizeName(tc.in); got != tc.want {
			t.Errorf("SanitizeName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := DeriveName("/Users/tarek/work/My Project"); got != "my-project" {
		t.Errorf("DeriveName() = %q, want my-project", got)
	}
}

func TestParsePortSpec(t *testing.T) {
	tests := []struct {
		raw     string
		want    PortSpec
		wantStr string
	}{
		{
			raw:     "3000:3000",
			want:    PortSpec{HostIP: "127.0.0.1", HostPort: "3000", ContainerPort: "3000", Protocol: "tcp"},
			wantStr: "127.0.0.1:3000:3000",
		},
		{
			raw:     "127.0.0.1:3000:3000",
			want:    PortSpec{HostIP: "127.0.0.1", HostPort: "3000", ContainerPort: "3000", Protocol: "tcp"},
			wantStr: "127.0.0.1:3000:3000",
		},
		{
			raw:     "0.0.0.0:3000:3000/tcp",
			want:    PortSpec{HostIP: "0.0.0.0", HostPort: "3000", ContainerPort: "3000", Protocol: "tcp"},
			wantStr: "0.0.0.0:3000:3000",
		},
		{
			raw:     "8080:80/udp",
			want:    PortSpec{HostIP: "127.0.0.1", HostPort: "8080", ContainerPort: "80", Protocol: "udp"},
			wantStr: "127.0.0.1:8080:80/udp",
		},
	}

	for _, tc := range tests {
		got, err := ParsePortSpec(tc.raw)
		if err != nil {
			t.Errorf("ParsePortSpec(%q) error = %v", tc.raw, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParsePortSpec(%q) = %+v, want %+v", tc.raw, got, tc.want)
		}
		if got.String() != tc.wantStr {
			t.Errorf("(%+v).String() = %q, want %q", got, got.String(), tc.wantStr)
		}
	}

	for _, bad := range []string{"", "3000", "99999:80", "127.0.0.1:80:80/sctp", "badip:80:80"} {
		if _, err := ParsePortSpec(bad); err == nil {
			t.Errorf("expected error for invalid port spec %q", bad)
		}
	}
}

func TestParseVolumeSpec(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		raw  string
		want VolumeSpec
	}{
		{"cache:/var/cache/apt", VolumeSpec{Source: "cache", Target: "/var/cache/apt", IsBind: false}},
		{"cache:/var/cache/apt:ro", VolumeSpec{Source: "cache", Target: "/var/cache/apt", Mode: "ro", IsBind: false}},
		{"/host/path:/path", VolumeSpec{Source: "/host/path", Target: "/path", IsBind: true}},
		{"/host/path:/path:rw", VolumeSpec{Source: "/host/path", Target: "/path", Mode: "rw", IsBind: true}},
		{"./rel:/path", VolumeSpec{Source: "./rel", Target: "/path", IsBind: true}},
		{"~/host:/path", VolumeSpec{Source: filepath.Join(home, "host"), Target: "/path", IsBind: true}},
	}

	for _, tc := range tests {
		got, err := ParseVolumeSpec(tc.raw)
		if err != nil {
			t.Errorf("ParseVolumeSpec(%q) error = %v", tc.raw, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseVolumeSpec(%q) = %+v, want %+v", tc.raw, got, tc.want)
		}
	}

	for _, bad := range []string{"", "onlyone", "a:b:c:d", "src:relative", "src:/dst:invalid"} {
		if _, err := ParseVolumeSpec(bad); err == nil {
			t.Errorf("expected error for invalid volume spec %q", bad)
		}
	}
}
