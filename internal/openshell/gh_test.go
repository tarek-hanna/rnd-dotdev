package openshell

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateSigningAlias(t *testing.T) {
	for _, ok := range []string{"signing_ed25519", "bot-key.1", "myKey"} {
		if err := ValidateSigningAlias(ok); err != nil {
			t.Errorf("ValidateSigningAlias(%q) unexpected error: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "   ", "-flag", "../escape", "a/b", `a\b`, "key name", "a..b", "allowed_signers"} {
		if err := ValidateSigningAlias(bad); err == nil {
			t.Errorf("ValidateSigningAlias(%q) expected error, got nil", bad)
		}
	}
}

func TestIsDefaultHostAuthKey(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("cannot resolve home dir")
	}
	for _, name := range []string{"id_ed25519", "id_rsa", "id_ecdsa", "id_dsa"} {
		if !IsDefaultHostAuthKey(filepath.Join(home, ".ssh", name)) {
			t.Errorf("expected %s to be flagged as default host auth key", name)
		}
	}
	if IsDefaultHostAuthKey(filepath.Join(home, ".ssh", "gh_signing_ed25519")) {
		t.Error("dedicated signing key should not be flagged as default host auth key")
	}
}

func TestGenerateGitconfig(t *testing.T) {
	got := GenerateGitconfig("agent-bot", "bot@example.com", "signing_ed25519")
	for _, want := range []string{
		"name = agent-bot",
		"email = bot@example.com",
		"signingkey = /workspace/config/ssh/signing_ed25519",
		"format = ssh",
		`[gpg "ssh"]`,
		"allowedSignersFile = /workspace/config/ssh/allowed_signers",
		"gpgsign = true",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("gitconfig missing %q:\n%s", want, got)
		}
	}
}

func TestCreateAndRemoveSigningKey(t *testing.T) {
	dir := t.TempDir()
	cfg, err := CreateSigningKey(context.Background(), dir, "test_signing", "agent-bot", "bot@example.com")
	if err != nil {
		t.Fatalf("CreateSigningKey failed: %v", err)
	}
	if !cfg.HasSigningKey() || !strings.HasPrefix(cfg.PubKey, "ssh-ed25519 ") {
		t.Fatalf("unexpected GHConfig: %+v", cfg)
	}
	info, err := os.Stat(GHKeyPath(dir, "test_signing"))
	if err != nil {
		t.Fatalf("stat private key: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("private key perm = %o, want 0600", perm)
	}
	if err := RemoveSigningKey(dir); err != nil {
		t.Fatalf("RemoveSigningKey failed: %v", err)
	}
	if _, err := os.Stat(GHKeyPath(dir, "test_signing")); !os.IsNotExist(err) {
		t.Fatalf("expected private key to be removed, err=%v", err)
	}
	loaded, err := LoadGHConfig(dir)
	if err != nil {
		t.Fatalf("LoadGHConfig after remove failed: %v", err)
	}
	if loaded.HasSigningKey() {
		t.Fatalf("expected signing key metadata cleared, got %+v", loaded)
	}
	if loaded.Username != "agent-bot" || loaded.Email != "bot@example.com" {
		t.Fatalf("expected username/email preserved after key removal, got %+v", loaded)
	}
}
