package openshell

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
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
