package openshell

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	// DefaultSigningAlias is the default filename for the managed SSH commit-signing key.
	DefaultSigningAlias = "signing_ed25519"
	// SandboxSSHDir is the persistent directory inside the sandbox storing the signing key.
	SandboxSSHDir = "/workspace/config/ssh"
	// SandboxAllowedSignersPath is the persistent allowed_signers file inside the sandbox.
	SandboxAllowedSignersPath = SandboxSSHDir + "/allowed_signers"
	// SandboxGitconfigPath is the persistent gitconfig file inside the sandbox.
	SandboxGitconfigPath = "/workspace/config/gitconfig"
)

var validSigningAliasRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// GHConfig stores GitHub identity and SSH commit-signing metadata (never the raw private key).
type GHConfig struct {
	Username  string    `json:"username,omitempty"`
	Email     string    `json:"email,omitempty"`
	Alias     string    `json:"alias,omitempty"`
	PubKey    string    `json:"pub_key,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

// HasSigningKey reports whether a signing key alias and public key are configured.
func (g *GHConfig) HasSigningKey() bool {
	return g != nil && strings.TrimSpace(g.Alias) != "" && strings.TrimSpace(g.PubKey) != ""
}

// ValidateSigningAlias validates a signing key alias to prevent path traversal and flag injection.
func ValidateSigningAlias(alias string) error {
	a := strings.TrimSpace(alias)
	if a == "" || strings.Contains(a, "..") || !validSigningAliasRe.MatchString(a) {
		return fmt.Errorf("invalid signing key alias %q: must match %s", alias, validSigningAliasRe.String())
	}
	if a == "allowed_signers" {
		return fmt.Errorf("signing key alias %q is reserved for SSH signature verification", alias)
	}
	return nil
}

// GHConfigDir returns the directory storing GitHub identity/signing files.
// Empty workspace selects the global directory (~/.config/dotdev/openshell/gh).
func GHConfigDir(workspace string) (string, error) {
	ws := strings.TrimSpace(workspace)
	if ws != "" {
		base, err := WorkspaceConfigDir(ws)
		if err != nil {
			return "", err
		}
		return filepath.Join(base, "gh"), nil
	}
	base, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "gh"), nil
}

// GHKeyPath returns the host-side private key path inside dir for alias.
func GHKeyPath(dir, alias string) string {
	return filepath.Join(dir, "ssh", alias)
}

// LoadGHConfig reads config.json from dir. Missing file returns an empty GHConfig.
func LoadGHConfig(dir string) (*GHConfig, error) {
	p := filepath.Join(dir, "config.json")
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &GHConfig{}, nil
		}
		return nil, fmt.Errorf("read gh config %s: %w", p, err)
	}
	cfg := &GHConfig{}
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse gh config %s: %w", p, err)
	}
	return cfg, nil
}

// SaveGHConfig writes config.json atomically (0600) in dir (0700).
func SaveGHConfig(dir string, cfg *GHConfig) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create gh config dir %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("chmod gh config dir %s: %w", dir, err)
	}
	cfg.UpdatedAt = time.Now().UTC()
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal gh config: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic(filepath.Join(dir, "config.json"), data, 0o600)
}

// ResolveEffectiveGHConfig returns the workspace GH signing config if configured,
// otherwise the global GH signing config (and its directory).
func ResolveEffectiveGHConfig(workspace string) (*GHConfig, string, error) {
	if strings.TrimSpace(workspace) != "" {
		wsDir, err := GHConfigDir(workspace)
		if err != nil {
			return nil, "", err
		}
		wsCfg, err := LoadGHConfig(wsDir)
		if err != nil {
			return nil, "", err
		}
		if wsCfg.HasSigningKey() {
			return wsCfg, wsDir, nil
		}
	}
	globDir, err := GHConfigDir("")
	if err != nil {
		return nil, "", err
	}
	globCfg, err := LoadGHConfig(globDir)
	if err != nil {
		return nil, "", err
	}
	return globCfg, globDir, nil
}

// IsDefaultHostAuthKey reports whether path points to a conventional default host SSH auth key.
func IsDefaultHostAuthKey(path string) bool {
	abs, err := filepath.Abs(expandHome(path))
	if err != nil {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	base := filepath.Base(abs)
	if filepath.Dir(abs) != filepath.Join(home, ".ssh") {
		return false
	}
	switch base {
	case "id_ed25519", "id_rsa", "id_ecdsa", "id_dsa":
		return true
	}
	return false
}

// HostGitGlobal reads a global git config key on the host, returning "" if unset.
func HostGitGlobal(ctx context.Context, key string) string {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return ""
	}
	cmd := exec.CommandContext(ctx, gitBin, "config", "--global", "--get", key)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// ResolveGitIdentity resolves username/email from flags, saved config, then host git config.
func ResolveGitIdentity(ctx context.Context, usernameFlag, emailFlag string, saved *GHConfig) (string, string) {
	u := strings.TrimSpace(usernameFlag)
	if u == "" && saved != nil {
		u = strings.TrimSpace(saved.Username)
	}
	if u == "" {
		u = HostGitGlobal(ctx, "user.name")
	}

	e := strings.TrimSpace(emailFlag)
	if e == "" && saved != nil {
		e = strings.TrimSpace(saved.Email)
	}
	if e == "" {
		e = HostGitGlobal(ctx, "user.email")
	}
	return u, e
}

// CreateSigningKey generates a dedicated ed25519 SSH signing keypair inside dir/ssh/.
func CreateSigningKey(ctx context.Context, dir, alias, username, email string) (*GHConfig, error) {
	if err := ValidateSigningAlias(alias); err != nil {
		return nil, err
	}
	if strings.TrimSpace(username) == "" || strings.TrimSpace(email) == "" {
		return nil, fmt.Errorf("username and email are required for GitHub commit signing")
	}
	keygenBin, err := exec.LookPath("ssh-keygen")
	if err != nil {
		return nil, fmt.Errorf("ssh-keygen not found in PATH: %w", err)
	}

	sshDir := filepath.Join(dir, "ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		return nil, fmt.Errorf("create ssh dir %s: %w", sshDir, err)
	}
	if err := os.Chmod(sshDir, 0o700); err != nil {
		return nil, fmt.Errorf("chmod ssh dir %s: %w", sshDir, err)
	}

	keyPath := GHKeyPath(dir, alias)
	_ = os.Remove(keyPath)
	_ = os.Remove(keyPath + ".pub")

	cmd := exec.CommandContext(ctx, keygenBin, "-t", "ed25519", "-N", "", "-C", email, "-f", keyPath)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("generate ssh signing key: %w: %s", err, strings.TrimSpace(out.String()))
	}
	if err := os.Chmod(keyPath, 0o600); err != nil {
		return nil, fmt.Errorf("chmod private key %s: %w", keyPath, err)
	}
	pubData, err := os.ReadFile(keyPath + ".pub")
	if err != nil {
		return nil, fmt.Errorf("read generated public key: %w", err)
	}
	cfg := &GHConfig{
		Username: strings.TrimSpace(username),
		Email:    strings.TrimSpace(email),
		Alias:    alias,
		PubKey:   strings.TrimSpace(string(pubData)),
	}
	if err := SaveGHConfig(dir, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// ImportSigningKey copies an existing private signing key file into dir/ssh/ (0600)
// and reads or derives its public key.
func ImportSigningKey(ctx context.Context, dir, srcPath, alias, username, email string) (*GHConfig, error) {
	if err := ValidateSigningAlias(alias); err != nil {
		return nil, err
	}
	if strings.TrimSpace(username) == "" || strings.TrimSpace(email) == "" {
		return nil, fmt.Errorf("username and email are required for GitHub commit signing")
	}
	resolved := expandHome(srcPath)
	privData, err := os.ReadFile(resolved)
	if err != nil {
		return nil, fmt.Errorf("read private key %s: %w", srcPath, err)
	}
	if len(bytes.TrimSpace(privData)) == 0 {
		return nil, fmt.Errorf("private key %s is empty", srcPath)
	}

	sshDir := filepath.Join(dir, "ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		return nil, fmt.Errorf("create ssh dir %s: %w", sshDir, err)
	}
	if err := os.Chmod(sshDir, 0o700); err != nil {
		return nil, fmt.Errorf("chmod ssh dir %s: %w", sshDir, err)
	}

	keyPath := GHKeyPath(dir, alias)
	if err := writeFileAtomic(keyPath, privData, 0o600); err != nil {
		return nil, err
	}

	var pubStr string
	if pubData, pubErr := os.ReadFile(resolved + ".pub"); pubErr == nil && len(bytes.TrimSpace(pubData)) > 0 {
		pubStr = strings.TrimSpace(string(pubData))
	} else {
		keygenBin, err := exec.LookPath("ssh-keygen")
		if err != nil {
			_ = os.Remove(keyPath)
			return nil, fmt.Errorf("ssh-keygen not found to derive public key: %w", err)
		}
		cmd := exec.CommandContext(ctx, keygenBin, "-y", "-f", keyPath)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err != nil {
			_ = os.Remove(keyPath)
			return nil, fmt.Errorf("derive public key from %s: %w: %s", srcPath, err, strings.TrimSpace(out.String()))
		}
		pubStr = strings.TrimSpace(out.String())
	}
	if err := writeFileAtomic(keyPath+".pub", []byte(pubStr+"\n"), 0o644); err != nil {
		return nil, err
	}

	cfg := &GHConfig{
		Username: strings.TrimSpace(username),
		Email:    strings.TrimSpace(email),
		Alias:    alias,
		PubKey:   pubStr,
	}
	if err := SaveGHConfig(dir, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// RemoveSigningKey deletes the stored signing key files and clears signing fields in config.json.
func RemoveSigningKey(dir string) error {
	cfg, err := LoadGHConfig(dir)
	if err != nil {
		return err
	}
	if cfg.Alias != "" {
		if err := ValidateSigningAlias(cfg.Alias); err == nil {
			_ = os.Remove(GHKeyPath(dir, cfg.Alias))
			_ = os.Remove(GHKeyPath(dir, cfg.Alias) + ".pub")
		}
	}
	cfg.Alias = ""
	cfg.PubKey = ""
	return SaveGHConfig(dir, cfg)
}

// quoteGitConfigValue sanitizes and quotes a gitconfig value so special
// characters (such as #, ;, quotes, and backslashes) are preserved safely
// and newlines cannot inject additional gitconfig directives.
func quoteGitConfigValue(val string) string {
	cleaned := strings.NewReplacer("\r", "", "\n", "").Replace(val)
	cleaned = strings.TrimSpace(cleaned)
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(cleaned)
	return `"` + escaped + `"`
}

// GenerateIdentityGitconfig renders a gitconfig setting only [user] name and email
// without SSH commit signing directives.
func GenerateIdentityGitconfig(username, email string) string {
	var b strings.Builder
	b.WriteString("[user]\n")
	fmt.Fprintf(&b, "\tname = %s\n", quoteGitConfigValue(username))
	fmt.Fprintf(&b, "\temail = %s\n", quoteGitConfigValue(email))
	return b.String()
}

// GenerateGitconfig renders the gitconfig enforcing SSH commit signing.
func GenerateGitconfig(username, email, alias string) string {
	var b strings.Builder
	b.WriteString("[user]\n")
	fmt.Fprintf(&b, "\tname = %s\n", quoteGitConfigValue(username))
	fmt.Fprintf(&b, "\temail = %s\n", quoteGitConfigValue(email))
	fmt.Fprintf(&b, "\tsigningkey = %s/%s\n", SandboxSSHDir, alias)
	b.WriteString("[gpg]\n")
	b.WriteString("\tformat = ssh\n")
	b.WriteString("[gpg \"ssh\"]\n")
	fmt.Fprintf(&b, "\tallowedSignersFile = %s\n", SandboxAllowedSignersPath)
	b.WriteString("[commit]\n")
	b.WriteString("\tgpgsign = true\n")
	return b.String()
}

// SyncGHSigning pushes the effective GH signing key (when configured) and
// gitconfig into the sandbox over stdin (never on argv) and symlinks
// /home/agent/.gitconfig and /workspace/.gitconfig.
func (c *Client) SyncGHSigning(ctx context.Context) error {
	return c.SyncGHConfig(ctx)
}

// SyncGHConfig pushes the effective Git identity (and SSH signing key when
// configured) into the sandbox over stdin (never on argv) and symlinks
// /home/agent/.gitconfig and /workspace/.gitconfig.
func (c *Client) SyncGHConfig(ctx context.Context) error {
	ghCfg, dir, err := ResolveEffectiveGHConfig(c.cfg.WorkspaceName)
	if err != nil {
		return err
	}
	username := strings.TrimSpace(ghCfg.Username)
	email := strings.TrimSpace(ghCfg.Email)
	if username == "" || email == "" {
		return nil
	}

	bin, err := LookPath()
	if err != nil {
		return err
	}

	writeRemote := func(remotePath string, content []byte, mode string, ensureSSHDir bool) error {
		var script string
		if ensureSSHDir {
			script = fmt.Sprintf("mkdir -p %q && chmod 0700 %q && cat > %q && chmod %s %q",
				SandboxSSHDir, SandboxSSHDir, remotePath, mode, remotePath)
		} else {
			script = fmt.Sprintf("mkdir -p %q && cat > %q && chmod %s %q",
				DefaultConfigDir, remotePath, mode, remotePath)
		}
		// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
		cmd := exec.CommandContext(ctx, bin,
			"sandbox", "exec",
			"--name", c.cfg.SandboxName,
			"--workdir", DefaultWorkspaceDir,
			"--no-tty",
			"--",
			"bash", "-c", script,
		)
		cmd.Stdin = bytes.NewReader(content)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("sync %s into sandbox %s: %w: %s", remotePath, c.cfg.SandboxName, err, strings.TrimSpace(out.String()))
		}
		return nil
	}

	var gitconfig string
	if ghCfg.HasSigningKey() {
		if err := ValidateSigningAlias(ghCfg.Alias); err != nil {
			return err
		}
		keyPath := GHKeyPath(dir, ghCfg.Alias)
		privData, err := os.ReadFile(keyPath)
		if err != nil {
			return fmt.Errorf("read signing private key %s: %w", keyPath, err)
		}

		remoteKey := SandboxSSHDir + "/" + ghCfg.Alias
		if err := writeRemote(remoteKey, privData, "0600", true); err != nil {
			return err
		}
		if err := writeRemote(remoteKey+".pub", []byte(ghCfg.PubKey+"\n"), "0644", true); err != nil {
			return err
		}
		pubKey := strings.TrimSpace(ghCfg.PubKey)
		if pubData, pubErr := os.ReadFile(keyPath + ".pub"); pubErr == nil && len(bytes.TrimSpace(pubData)) > 0 {
			pubKey = strings.TrimSpace(string(pubData))
		}
		if pubKey != "" {
			allowedSigners := fmt.Sprintf("%s %s\n", email, pubKey)
			if err := writeRemote(SandboxAllowedSignersPath, []byte(allowedSigners), "0644", true); err != nil {
				return err
			}
		}
		gitconfig = GenerateGitconfig(username, email, ghCfg.Alias)
	} else {
		gitconfig = GenerateIdentityGitconfig(username, email)
	}

	if err := writeRemote(SandboxGitconfigPath, []byte(gitconfig), "0644", false); err != nil {
		return err
	}

	linkScript := fmt.Sprintf("ln -sfn %q /workspace/.gitconfig && ln -sfn %q /home/agent/.gitconfig",
		SandboxGitconfigPath, SandboxGitconfigPath)
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, bin,
		"sandbox", "exec",
		"--name", c.cfg.SandboxName,
		"--workdir", DefaultWorkspaceDir,
		"--no-tty",
		"--",
		"bash", "-c", linkScript,
	)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("link gitconfig in sandbox %s: %w: %s", c.cfg.SandboxName, err, strings.TrimSpace(out.String()))
	}
	return nil
}

// ClearSandboxGHSigning removes the managed gitconfig symlinks and signing config inside a running sandbox.
func (c *Client) ClearSandboxGHSigning(ctx context.Context, alias string) error {
	bin, err := LookPath()
	if err != nil {
		return err
	}
	parts := []string{
		fmt.Sprintf("rm -f %q %q", SandboxGitconfigPath, SandboxAllowedSignersPath),
		`if [ -L /workspace/.gitconfig ] && [ "$(readlink /workspace/.gitconfig)" = "/workspace/config/gitconfig" ]; then rm -f /workspace/.gitconfig; fi`,
		`if [ -L /home/agent/.gitconfig ] && [ "$(readlink /home/agent/.gitconfig)" = "/workspace/config/gitconfig" ]; then rm -f /home/agent/.gitconfig; fi`,
	}
	if alias != "" && ValidateSigningAlias(alias) == nil {
		parts = append(parts, fmt.Sprintf("rm -f %q %q", SandboxSSHDir+"/"+alias, SandboxSSHDir+"/"+alias+".pub"))
	}
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, bin,
		"sandbox", "exec",
		"--name", c.cfg.SandboxName,
		"--workdir", DefaultWorkspaceDir,
		"--no-tty",
		"--",
		"bash", "-c", strings.Join(parts, " && "),
	)
	_ = cmd.Run()
	return nil
}

func expandHome(path string) string {
	p := strings.TrimSpace(path)
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
