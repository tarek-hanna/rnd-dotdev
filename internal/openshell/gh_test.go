package openshell

import (
	"context"
	"os"
	"os/exec"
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

func TestGenerateIdentityGitconfig(t *testing.T) {
	got := GenerateIdentityGitconfig("agent-bot", "bot@example.com")
	for _, want := range []string{
		"[user]",
		`name = "agent-bot"`,
		`email = "bot@example.com"`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("identity gitconfig missing %q:\n%s", want, got)
		}
	}
	for _, forbidden := range []string{"signingkey", "[gpg]", "[commit]", "gpgsign"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("identity gitconfig must not contain %q:\n%s", forbidden, got)
		}
	}
}

func TestGenerateGitconfig(t *testing.T) {
	got := GenerateGitconfig("agent-bot", "bot@example.com", "signing_ed25519")
	for _, want := range []string{
		`name = "agent-bot"`,
		`email = "bot@example.com"`,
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

func TestQuoteGitConfigValueAndSpecialChars(t *testing.T) {
	cases := []struct {
		in      string
		wantRaw string
		wantGit string
	}{
		{
			in:      "Jane #1",
			wantRaw: `"Jane #1"`,
			wantGit: "Jane #1",
		},
		{
			in:      `Jane "The Dev" \ #1`,
			wantRaw: `"Jane \"The Dev\" \\ #1"`,
			wantGit: `Jane "The Dev" \ #1`,
		},
		{
			in:      "  Alice\r\n[core]\n\tsshCommand = evil  ",
			wantRaw: `"Alice[core]	sshCommand = evil"`,
			wantGit: "Alice[core]\tsshCommand = evil",
		},
	}

	gitBin, hasGit := exec.LookPath("git")
	for _, tc := range cases {
		if got := quoteGitConfigValue(tc.in); got != tc.wantRaw {
			t.Errorf("quoteGitConfigValue(%q) = %s, want %s", tc.in, got, tc.wantRaw)
		}

		for _, rendered := range []string{
			GenerateIdentityGitconfig(tc.in, `dev+"#1"\x@example.com`),
			GenerateGitconfig(tc.in, `dev+"#1"\x@example.com`, "signing_ed25519"),
		} {
			if strings.Contains(rendered, "\n[core]") {
				t.Fatalf("gitconfig allowed newline section injection:\n%s", rendered)
			}
			if !strings.Contains(rendered, "\tname = "+tc.wantRaw+"\n") {
				t.Fatalf("gitconfig missing quoted name %s:\n%s", tc.wantRaw, rendered)
			}
			if !strings.Contains(rendered, "\temail = "+quoteGitConfigValue(`dev+"#1"\x@example.com`)+"\n") {
				t.Fatalf("gitconfig missing quoted email:\n%s", rendered)
			}
			if hasGit == nil {
				p := filepath.Join(t.TempDir(), "gitconfig")
				if err := os.WriteFile(p, []byte(rendered), 0o600); err != nil {
					t.Fatalf("write temp gitconfig: %v", err)
				}
				outName, err := exec.Command(gitBin, "config", "--file", p, "--get", "user.name").Output()
				if err != nil {
					t.Fatalf("git config --get user.name failed: %v\ncontent:\n%s", err, rendered)
				}
				if gotName := strings.TrimSuffix(string(outName), "\n"); gotName != tc.wantGit {
					t.Errorf("git parsed user.name = %q, want %q", gotName, tc.wantGit)
				}
				outEmail, err := exec.Command(gitBin, "config", "--file", p, "--get", "user.email").Output()
				if err != nil {
					t.Fatalf("git config --get user.email failed: %v\ncontent:\n%s", err, rendered)
				}
				if gotEmail := strings.TrimSuffix(string(outEmail), "\n"); gotEmail != `dev+"#1"\x@example.com` {
					t.Errorf("git parsed user.email = %q, want %q", gotEmail, `dev+"#1"\x@example.com`)
				}
			}
		}
	}
}

func TestSyncGHConfigIdentityOnlyAndSigning(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	binDir := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "openshell.log")
	fakeOpenshell := filepath.Join(binDir, "openshell")
	script := `#!/bin/sh
echo "ARGS:$*" >> "` + logFile + `"
cat >> "` + logFile + `"
echo "---END---" >> "` + logFile + `"
`
	if err := os.WriteFile(fakeOpenshell, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake openshell: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	ghDir, err := GHConfigDir("")
	if err != nil {
		t.Fatalf("GHConfigDir: %v", err)
	}
	// Case 1: identity-only (no signing key).
	if err := SaveGHConfig(ghDir, &GHConfig{
		Username: "Identity User",
		Email:    "id@example.com",
	}); err != nil {
		t.Fatalf("SaveGHConfig identity-only: %v", err)
	}

	wsCfg := DefaultConfig().ForWorkspace("demo", "", nil, false, nil)
	client := NewClient(wsCfg)
	if err := client.SyncGHConfig(context.Background()); err != nil {
		t.Fatalf("SyncGHConfig identity-only failed: %v", err)
	}

	rawLog, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read openshell log: %v", err)
	}
	logStr := string(rawLog)
	for _, want := range []string{
		SandboxGitconfigPath,
		`name = "Identity User"`,
		`email = "id@example.com"`,
		"ln -sfn \"/workspace/config/gitconfig\" /workspace/.gitconfig",
		"ln -sfn \"/workspace/config/gitconfig\" /home/agent/.gitconfig",
	} {
		if !strings.Contains(logStr, want) {
			t.Fatalf("identity-only sync log missing %q:\n%s", want, logStr)
		}
	}
	if strings.Contains(logStr, "gpgsign = true") || strings.Contains(logStr, SandboxAllowedSignersPath) {
		t.Fatalf("identity-only sync should not emit signing config:\n%s", logStr)
	}

	// Case 2: with signing key configured.
	if err := os.WriteFile(logFile, nil, 0o644); err != nil {
		t.Fatalf("truncate log: %v", err)
	}
	if _, err := CreateSigningKey(context.Background(), ghDir, "signing_ed25519", "Signer User", "signer@example.com"); err != nil {
		t.Fatalf("CreateSigningKey: %v", err)
	}
	if err := client.SyncGHConfig(context.Background()); err != nil {
		t.Fatalf("SyncGHConfig signing failed: %v", err)
	}
	rawLog, err = os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read openshell signing log: %v", err)
	}
	logStr = string(rawLog)
	for _, want := range []string{
		SandboxSSHDir + "/signing_ed25519",
		SandboxAllowedSignersPath,
		`name = "Signer User"`,
		`email = "signer@example.com"`,
		"gpgsign = true",
		"ln -sfn \"/workspace/config/gitconfig\" /workspace/.gitconfig",
	} {
		if !strings.Contains(logStr, want) {
			t.Fatalf("signing sync log missing %q:\n%s", want, logStr)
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
