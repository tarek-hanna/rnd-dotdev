package openshell

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestIsRemoteImage(t *testing.T) {
	cases := []struct {
		image string
		want  bool
	}{
		{"ghcr.io/tarek-hanna/rnd-dotdev/openshell-agent:0.1.1", true},
		{"ghcr.io/tarek-hanna/rnd-dotdev/openshell-agent:latest", true},
		{"docker.io/library/ubuntu:26.04", true},
		{"localhost:5000/openshell-agent:dev", true},
		{"localhost/openshell-agent:dev", true},
		{"dotdev/openshell-agent:latest", false},
		{"openshell-agent:latest", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsRemoteImage(tc.image); got != tc.want {
			t.Errorf("IsRemoteImage(%q) = %v, want %v", tc.image, got, tc.want)
		}
	}
}

func TestProviderNameFor(t *testing.T) {
	cases := []struct {
		key      string
		ws       string
		wantName string
		wantType string
	}{
		{"OPENROUTER_API_KEY", "", "openrouter", "openrouter"},
		{"GH_TOKEN", "", "github", "github"},
		{"GITHUB_TOKEN", "", "github", "github"},
		{"MY_API_KEY", "", "my-api-key", "my-api-key"},
	}
	for _, tc := range cases {
		gotName, gotType := ProviderNameFor(tc.key, tc.ws)
		if gotName != tc.wantName || gotType != tc.wantType {
			t.Errorf("ProviderNameFor(%q, %q) = (%q, %q), want (%q, %q)",
				tc.key, tc.ws, gotName, gotType, tc.wantName, tc.wantType)
		}
	}

	// Verify workspace+key pairs never collide (e.g. a + B_C vs a-b + C).
	n1, t1 := ProviderNameFor("B_C", "a")
	n2, t2 := ProviderNameFor("C", "a-b")
	if n1 == n2 {
		t.Fatalf("provider ID collision: %q == %q", n1, n2)
	}
	if n1 != t1 || n2 != t2 {
		t.Fatalf("expected profile ID to equal provider type: (%q,%q), (%q,%q)", n1, t1, n2, t2)
	}
}

func TestBuildProfileYAML(t *testing.T) {
	raw := buildProfileYAML(
		"test-id",
		"Name: \"quoted\"\ninjected: true",
		"desc\ninjected: true",
		"inference",
		true,
		"token",
		[]string{"MY_TOKEN"},
		[]string{"api.example.com"},
	)
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("buildProfileYAML produced invalid YAML: %v\n%s", err, raw)
	}
	if _, injected := doc["injected"]; injected {
		t.Fatalf("YAML injection occurred:\n%s", raw)
	}
	if doc["inference_capable"] != true {
		t.Fatalf("expected inference_capable=true, got %v", doc["inference_capable"])
	}

	rawNoInf := buildProfileYAML("id2", "disp", "desc", "source_control", false, "token", []string{"GH_TOKEN"}, []string{"api.github.com"})
	var doc2 map[string]any
	if err := yaml.Unmarshal([]byte(rawNoInf), &doc2); err != nil {
		t.Fatalf("invalid YAML: %v", err)
	}
	if _, ok := doc2["inference_capable"]; ok {
		t.Fatalf("expected inference_capable to be omitted when false:\n%s", rawNoInf)
	}
}

func TestDockerDriverExpectedSHA256(t *testing.T) {
	known := []string{
		"aarch64-apple-darwin",
		"aarch64-unknown-linux-gnu",
		"x86_64-unknown-linux-gnu",
	}
	for _, triple := range known {
		sum, err := dockerDriverExpectedSHA256(triple)
		if err != nil {
			t.Fatalf("dockerDriverExpectedSHA256(%q) unexpected error: %v", triple, err)
		}
		if len(sum) != 64 {
			t.Fatalf("dockerDriverExpectedSHA256(%q) = %q (len %d), want 64 hex chars", triple, sum, len(sum))
		}
		if _, err := hex.DecodeString(sum); err != nil {
			t.Fatalf("dockerDriverExpectedSHA256(%q) = %q is not valid hex: %v", triple, sum, err)
		}
	}

	if _, err := dockerDriverExpectedSHA256("unknown-triple"); err == nil {
		t.Fatal("expected error for unknown triple, got nil")
	}
}

func TestVerifyFileSHA256(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.bin")
	content := []byte("openshell-driver-docker test payload")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write sample file: %v", err)
	}
	sum := sha256.Sum256(content)
	hexSum := hex.EncodeToString(sum[:])

	if err := verifyFileSHA256(path, hexSum); err != nil {
		t.Fatalf("verifyFileSHA256 exact match failed: %v", err)
	}
	if err := verifyFileSHA256(path, strings.ToUpper(hexSum)); err != nil {
		t.Fatalf("verifyFileSHA256 uppercase match failed: %v", err)
	}

	badSum := strings.Repeat("0", 64)
	err := verifyFileSHA256(path, badSum)
	if err == nil {
		t.Fatal("expected error for mismatched digest, got nil")
	}
	if !strings.Contains(err.Error(), "SHA-256 mismatch") || !strings.Contains(err.Error(), hexSum) || !strings.Contains(err.Error(), badSum) {
		t.Fatalf("unexpected mismatch error message: %v", err)
	}
}

func TestRedactSecret(t *testing.T) {
	if got := redactSecret("failed with token s3cr3t-val and s3cr3t-val", "s3cr3t-val"); got != "failed with token [REDACTED] and [REDACTED]" {
		t.Fatalf("redactSecret = %q", got)
	}
	if got := redactSecret("plain error", ""); got != "plain error" {
		t.Fatalf("redactSecret empty secret = %q", got)
	}
	if got := redactSecret("", "s3cr3t-val"); got != "" {
		t.Fatalf("redactSecret empty text = %q", got)
	}
}

func TestShellStartupCmd(t *testing.T) {
	cmd := shellStartupCmd("rnd-dotdev")
	if len(cmd) != 6 || cmd[0] != "bash" || cmd[1] != "-c" || cmd[3] != "--" {
		t.Fatalf("unexpected shellStartupCmd structure: %#v", cmd)
	}
	if cmd[4] != "/workspace/projects/rnd-dotdev" || cmd[5] != "/workspace/projects" {
		t.Fatalf("unexpected targets: got %q and %q", cmd[4], cmd[5])
	}

	// Empty or unsafe workspace names fall back to /workspace/projects.
	for _, ws := range []string{"", "  ", "../escape", "a/b"} {
		got := shellStartupCmd(ws)
		if got[4] != "/workspace/projects" {
			t.Fatalf("shellStartupCmd(%q)[4] = %q, want /workspace/projects", ws, got[4])
		}
	}
}

func TestFormatStartSandboxErrorHint(t *testing.T) {
	baseErr := os.ErrInvalid
	mismatchOut := "Error: supervisor authentication bundle does not match runtime session"

	err := formatStartSandboxError("dotdev-rnd-dotdev", "rnd-dotdev", baseErr, mismatchOut)
	if !strings.Contains(err.Error(), "dotdev rebuild -w rnd-dotdev") {
		t.Fatalf("expected workspace rebuild hint, got: %v", err)
	}

	errNoWS := formatStartSandboxError("dotdev-openshell", "", baseErr, "supervisor authentication bundle does not match runtime generation")
	if !strings.Contains(errNoWS.Error(), "`dotdev rebuild`") {
		t.Fatalf("expected generic rebuild hint, got: %v", errNoWS)
	}

	plainErr := formatStartSandboxError("dotdev-rnd-dotdev", "rnd-dotdev", baseErr, "some other error")
	if strings.Contains(plainErr.Error(), "Hint:") {
		t.Fatalf("unexpected hint on unrelated error: %v", plainErr)
	}
}

func TestGatewayTOMLPathsForOS(t *testing.T) {
	home := "/home/dev"
	customXDG := "/tmp/xdg-config"

	cases := []struct {
		name         string
		goos         string
		appleSilicon bool
		xdg          string
		home         string
		want         []string
	}{
		{
			name:         "darwin apple silicon without xdg",
			goos:         "darwin",
			appleSilicon: true,
			xdg:          "",
			home:         home,
			want: []string{
				"/opt/homebrew/var/openshell/gateway.toml",
				"/usr/local/var/openshell/gateway.toml",
				filepath.Join(home, ".config", "openshell", "gateway.toml"),
			},
		},
		{
			name:         "darwin apple silicon with xdg",
			goos:         "darwin",
			appleSilicon: true,
			xdg:          customXDG,
			home:         home,
			want: []string{
				"/opt/homebrew/var/openshell/gateway.toml",
				"/usr/local/var/openshell/gateway.toml",
				filepath.Join(customXDG, "openshell", "gateway.toml"),
				filepath.Join(home, ".config", "openshell", "gateway.toml"),
			},
		},
		{
			name:         "darwin intel",
			goos:         "darwin",
			appleSilicon: false,
			xdg:          "",
			home:         home,
			want: []string{
				"/usr/local/var/openshell/gateway.toml",
				"/opt/homebrew/var/openshell/gateway.toml",
				filepath.Join(home, ".config", "openshell", "gateway.toml"),
			},
		},
		{
			name:         "linux without xdg",
			goos:         "linux",
			appleSilicon: false,
			xdg:          "",
			home:         home,
			want: []string{
				filepath.Join(home, ".config", "openshell", "gateway.toml"),
				"/etc/openshell/gateway.toml",
				"/var/lib/openshell/gateway.toml",
			},
		},
		{
			name:         "linux with xdg",
			goos:         "linux",
			appleSilicon: false,
			xdg:          customXDG,
			home:         home,
			want: []string{
				filepath.Join(customXDG, "openshell", "gateway.toml"),
				filepath.Join(home, ".config", "openshell", "gateway.toml"),
				"/etc/openshell/gateway.toml",
				"/var/lib/openshell/gateway.toml",
			},
		},
		{
			name:         "linux deduplicates xdg equal to ~/.config",
			goos:         "linux",
			appleSilicon: false,
			xdg:          filepath.Join(home, ".config"),
			home:         home,
			want: []string{
				filepath.Join(home, ".config", "openshell", "gateway.toml"),
				"/etc/openshell/gateway.toml",
				"/var/lib/openshell/gateway.toml",
			},
		},
		{
			name:         "default os",
			goos:         "freebsd",
			appleSilicon: false,
			xdg:          customXDG,
			home:         home,
			want: []string{
				filepath.Join(customXDG, "openshell", "gateway.toml"),
				filepath.Join(home, ".config", "openshell", "gateway.toml"),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := gatewayTOMLPathsForOS(tc.goos, tc.appleSilicon, tc.xdg, tc.home)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("gatewayTOMLPathsForOS(%q, %v, %q, %q) =\n  %v\nwant:\n  %v",
					tc.goos, tc.appleSilicon, tc.xdg, tc.home, got, tc.want)
			}
		})
	}
}

func TestCheckAllowDriverConfig(t *testing.T) {
	t.Run("base gateway.toml enabled", func(t *testing.T) {
		dir := t.TempDir()
		gwPath := filepath.Join(dir, "gateway.toml")
		content := "[openshell.drivers.docker]\nallow_driver_config = true\n"
		if err := os.WriteFile(gwPath, []byte(content), 0o600); err != nil {
			t.Fatalf("write gateway.toml: %v", err)
		}
		found, matched, unreadable := checkAllowDriverConfig(gwPath)
		if !found || matched != gwPath || unreadable {
			t.Fatalf("got (%v, %q, %v), want (true, %q, false)", found, matched, unreadable, gwPath)
		}
	})

	t.Run("drop-in gateway.d/*.toml enabled", func(t *testing.T) {
		dir := t.TempDir()
		gwPath := filepath.Join(dir, "gateway.toml")
		if err := os.WriteFile(gwPath, []byte("[openshell]\nlog_level = \"info\"\n"), 0o600); err != nil {
			t.Fatalf("write gateway.toml: %v", err)
		}
		dropDir := filepath.Join(dir, "gateway.d")
		if err := os.MkdirAll(dropDir, 0o755); err != nil {
			t.Fatalf("mkdir gateway.d: %v", err)
		}
		dropPath := filepath.Join(dropDir, "10-dotdev.toml")
		if err := os.WriteFile(dropPath, []byte("[openshell.drivers.docker]\nallow_driver_config = true\n"), 0o600); err != nil {
			t.Fatalf("write drop-in: %v", err)
		}
		found, matched, unreadable := checkAllowDriverConfig(gwPath)
		if !found || matched != dropPath || unreadable {
			t.Fatalf("got (%v, %q, %v), want (true, %q, false)", found, matched, unreadable, dropPath)
		}
	})

	t.Run("drop-in only without base file", func(t *testing.T) {
		dir := t.TempDir()
		gwPath := filepath.Join(dir, "gateway.toml")
		dropDir := filepath.Join(dir, "gateway.d")
		if err := os.MkdirAll(dropDir, 0o755); err != nil {
			t.Fatalf("mkdir gateway.d: %v", err)
		}
		dropPath := filepath.Join(dropDir, "99-docker.toml")
		if err := os.WriteFile(dropPath, []byte("[openshell.drivers.docker]\nallow_driver_config=true\n"), 0o600); err != nil {
			t.Fatalf("write drop-in: %v", err)
		}
		found, matched, unreadable := checkAllowDriverConfig(gwPath)
		if !found || matched != dropPath || unreadable {
			t.Fatalf("got (%v, %q, %v), want (true, %q, false)", found, matched, unreadable, dropPath)
		}
	})

	t.Run("root-only drop-in does not inherit base docker table", func(t *testing.T) {
		dir := t.TempDir()
		gwPath := filepath.Join(dir, "gateway.toml")
		if err := os.WriteFile(gwPath, []byte("[openshell.drivers.docker]\n"), 0o600); err != nil {
			t.Fatalf("write gateway.toml: %v", err)
		}
		dropDir := filepath.Join(dir, "gateway.d")
		if err := os.MkdirAll(dropDir, 0o755); err != nil {
			t.Fatalf("mkdir gateway.d: %v", err)
		}
		dropPath := filepath.Join(dropDir, "10-allow.toml")
		if err := os.WriteFile(dropPath, []byte("allow_driver_config = true\n"), 0o600); err != nil {
			t.Fatalf("write drop-in: %v", err)
		}
		found, matched, unreadable := checkAllowDriverConfig(gwPath)
		if found || matched != gwPath || unreadable {
			t.Fatalf("got (%v, %q, %v), want (false, %q, false)", found, matched, unreadable, gwPath)
		}
	})

	t.Run("later drop-in disabling overrides earlier true", func(t *testing.T) {
		dir := t.TempDir()
		gwPath := filepath.Join(dir, "gateway.toml")
		if err := os.WriteFile(gwPath, []byte("[openshell.drivers.docker]\nallow_driver_config = true\n"), 0o600); err != nil {
			t.Fatalf("write gateway.toml: %v", err)
		}
		dropDir := filepath.Join(dir, "gateway.d")
		if err := os.MkdirAll(dropDir, 0o755); err != nil {
			t.Fatalf("mkdir gateway.d: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dropDir, "20-disable.toml"), []byte("[openshell.drivers.docker]\nallow_driver_config = false\n"), 0o600); err != nil {
			t.Fatalf("write drop-in: %v", err)
		}
		found, matched, unreadable := checkAllowDriverConfig(gwPath)
		if found || matched != gwPath || unreadable {
			t.Fatalf("got (%v, %q, %v), want (false, %q, false)", found, matched, unreadable, gwPath)
		}
	})

	t.Run("other driver table true does not enable docker", func(t *testing.T) {
		dir := t.TempDir()
		gwPath := filepath.Join(dir, "gateway.toml")
		content := "[openshell.drivers.docker]\nallow_driver_config = false\n\n[openshell.drivers.podman]\nallow_driver_config = true\n"
		if err := os.WriteFile(gwPath, []byte(content), 0o600); err != nil {
			t.Fatalf("write gateway.toml: %v", err)
		}
		found, matched, unreadable := checkAllowDriverConfig(gwPath)
		if found || matched != gwPath || unreadable {
			t.Fatalf("got (%v, %q, %v), want (false, %q, false)", found, matched, unreadable, gwPath)
		}
	})

	t.Run("hidden drop-in files are ignored", func(t *testing.T) {
		dir := t.TempDir()
		gwPath := filepath.Join(dir, "gateway.toml")
		dropDir := filepath.Join(dir, "gateway.d")
		if err := os.MkdirAll(dropDir, 0o755); err != nil {
			t.Fatalf("mkdir gateway.d: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dropDir, ".10-docker.toml"), []byte("[openshell.drivers.docker]\nallow_driver_config = true\n"), 0o600); err != nil {
			t.Fatalf("write hidden drop-in: %v", err)
		}
		found, matched, unreadable := checkAllowDriverConfig(gwPath)
		if found || matched != gwPath || !unreadable {
			t.Fatalf("got (%v, %q, %v), want (false, %q, true)", found, matched, unreadable, gwPath)
		}
	})

	t.Run("higher-priority drop-in beats lower-priority base file", func(t *testing.T) {
		userDir := filepath.Join(t.TempDir(), "user")
		sysDir := filepath.Join(t.TempDir(), "etc")
		if err := os.MkdirAll(filepath.Join(userDir, "gateway.d"), 0o755); err != nil {
			t.Fatalf("mkdir user gateway.d: %v", err)
		}
		if err := os.MkdirAll(sysDir, 0o755); err != nil {
			t.Fatalf("mkdir sys dir: %v", err)
		}
		userGW := filepath.Join(userDir, "gateway.toml")
		sysGW := filepath.Join(sysDir, "gateway.toml")
		if err := os.WriteFile(filepath.Join(userDir, "gateway.d", "10-docker.toml"), []byte("[openshell.drivers.docker]\nallow_driver_config = true\n"), 0o600); err != nil {
			t.Fatalf("write user drop-in: %v", err)
		}
		if err := os.WriteFile(sysGW, []byte("[openshell]\nversion = 2\n"), 0o600); err != nil {
			t.Fatalf("write sys gateway.toml: %v", err)
		}
		got := resolveGatewayTOMLPath([]string{userGW, sysGW})
		if got != userGW {
			t.Fatalf("resolveGatewayTOMLPath = %q, want %q", got, userGW)
		}
	})

	t.Run("missing allow_driver_config or commented out", func(t *testing.T) {
		dir := t.TempDir()
		gwPath := filepath.Join(dir, "gateway.toml")
		content := "[openshell.drivers.docker]\n# allow_driver_config = true\nallow_driver_config = false\n"
		if err := os.WriteFile(gwPath, []byte(content), 0o600); err != nil {
			t.Fatalf("write gateway.toml: %v", err)
		}
		found, matched, unreadable := checkAllowDriverConfig(gwPath)
		if found || matched != gwPath || unreadable {
			t.Fatalf("got (%v, %q, %v), want (false, %q, false)", found, matched, unreadable, gwPath)
		}
	})

	t.Run("missing file and no drop-ins", func(t *testing.T) {
		dir := t.TempDir()
		gwPath := filepath.Join(dir, "gateway.toml")
		found, matched, unreadable := checkAllowDriverConfig(gwPath)
		if found || matched != gwPath || !unreadable {
			t.Fatalf("got (%v, %q, %v), want (false, %q, true)", found, matched, unreadable, gwPath)
		}
	})
}

func TestDoctorHelpersForOS(t *testing.T) {
	if got := dockerCheckNameForOS("darwin"); got != "Docker Desktop" {
		t.Fatalf("dockerCheckNameForOS(darwin) = %q, want Docker Desktop", got)
	}
	if got := dockerCheckNameForOS("linux"); got != "Docker Engine" {
		t.Fatalf("dockerCheckNameForOS(linux) = %q, want Docker Engine", got)
	}
	if got := dockerCheckNameForOS("windows"); got != "Docker" {
		t.Fatalf("dockerCheckNameForOS(windows) = %q, want Docker", got)
	}

	// formatDockerErrorForOS
	permErr := formatDockerErrorForOS("linux", "permission denied while trying to connect to the Docker daemon socket at unix:///var/run/docker.sock")
	if !strings.Contains(permErr, "sudo usermod -aG docker $USER") {
		t.Fatalf("linux permission denied hint = %q, want usermod -aG docker hint", permErr)
	}

	stoppedErr := formatDockerErrorForOS("linux", "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?")
	if !strings.Contains(stoppedErr, "sudo systemctl enable --now docker") {
		t.Fatalf("linux daemon stopped hint = %q, want systemctl enable --now docker hint", stoppedErr)
	}

	connRefusedErr := formatDockerErrorForOS("linux", "dial unix /var/run/docker.sock: connect: connection refused")
	if !strings.Contains(connRefusedErr, "sudo systemctl enable --now docker") {
		t.Fatalf("linux connection refused hint = %q, want systemctl enable --now docker hint", connRefusedErr)
	}

	noSuchFileErr := formatDockerErrorForOS("linux", "dial unix /var/run/docker.sock: connect: no such file or directory")
	if !strings.Contains(noSuchFileErr, "sudo systemctl enable --now docker") {
		t.Fatalf("linux no such file hint = %q, want systemctl enable --now docker hint", noSuchFileErr)
	}

	genericLinuxErr := formatDockerErrorForOS("linux", "unexpected daemon error\nsecond line")
	if !strings.Contains(genericLinuxErr, "daemon not reachable") || !strings.Contains(genericLinuxErr, "unexpected daemon error") || strings.Contains(genericLinuxErr, "second line") {
		t.Fatalf("linux generic error = %q", genericLinuxErr)
	}

	macErr := formatDockerErrorForOS("darwin", "Cannot connect to the Docker daemon")
	if !strings.Contains(macErr, "Docker Desktop") {
		t.Fatalf("darwin docker error = %q, want Docker Desktop hint", macErr)
	}

	otherErr := formatDockerErrorForOS("freebsd", "some error")
	if otherErr != "daemon not reachable" {
		t.Fatalf("other docker error = %q, want daemon not reachable", otherErr)
	}

	// gatewayUnreachableHintForOS
	if got := gatewayUnreachableHintForOS("darwin"); !strings.Contains(got, "Docker Desktop") || !strings.Contains(got, "brew services restart openshell") {
		t.Fatalf("gatewayUnreachableHintForOS(darwin) = %q", got)
	}
	if got := gatewayUnreachableHintForOS("linux"); !strings.Contains(got, "systemctl --user enable --now openshell-gateway") || !strings.Contains(got, "journalctl --user -u openshell-gateway -n 50") {
		t.Fatalf("gatewayUnreachableHintForOS(linux) = %q", got)
	}
	if got := gatewayUnreachableHintForOS("freebsd"); !strings.Contains(got, "openshell status") {
		t.Fatalf("gatewayUnreachableHintForOS(freebsd) = %q", got)
	}

	// gatewayRestartHintForOS
	if got := gatewayRestartHintForOS("darwin"); got != "`brew services restart openshell`" {
		t.Fatalf("gatewayRestartHintForOS(darwin) = %q", got)
	}
	if got := gatewayRestartHintForOS("linux"); got != "`systemctl --user restart openshell-gateway`" {
		t.Fatalf("gatewayRestartHintForOS(linux) = %q", got)
	}
	if got := gatewayRestartHintForOS("freebsd"); got != "restart openshell-gateway" {
		t.Fatalf("gatewayRestartHintForOS(freebsd) = %q", got)
	}
}
