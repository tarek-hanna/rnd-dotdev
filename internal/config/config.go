package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	ConfigFileName = ".dotdev.yml"
)

// NetworkConfig holds additive per-workspace outbound policy settings and
// loopback-only host-to-sandbox port forwards.
type NetworkConfig struct {
	AllowRegistries bool     `yaml:"allow_registries,omitempty"`
	AllowHosts      []string `yaml:"allow_hosts,omitempty"`
	Binaries        []string `yaml:"binaries,omitempty"`
	Ports           []string `yaml:"ports,omitempty"`
}

// CredsConfig references OpenShell provider NAMES (never raw secret values).
type CredsConfig struct {
	Global    []string `yaml:"global,omitempty"`
	Workspace []string `yaml:"workspace,omitempty"`
}

// Config holds declarative workspace settings from .dotdev.yml.
type Config struct {
	Name      string        `yaml:"name,omitempty"`
	BaseImage string        `yaml:"base_image,omitempty"`
	Packages  []string      `yaml:"packages,omitempty"`
	Network   NetworkConfig `yaml:"network,omitempty"`
	Creds     CredsConfig   `yaml:"creds,omitempty"`
}

// DefaultConfig returns an empty Config with defaults left unset so callers
// inherit the global dotdev defaults.
func DefaultConfig() *Config {
	return &Config{}
}

// LoadConfig loads <rootDir>/.dotdev.yml if present.
// If the file does not exist, DefaultConfig() is returned with no error.
func LoadConfig(rootDir string) (*Config, error) {
	path := filepath.Join(rootDir, ConfigFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DefaultConfig(), nil
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	cfg := DefaultConfig()
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}

	cfg.Name = strings.TrimSpace(cfg.Name)
	cfg.BaseImage = strings.TrimSpace(cfg.BaseImage)
	if strings.HasPrefix(cfg.BaseImage, "-") || strings.ContainsAny(cfg.BaseImage, " \t\r\n") {
		return nil, fmt.Errorf("%s: invalid base_image %q", path, cfg.BaseImage)
	}
	for _, b := range cfg.Network.Binaries {
		p := strings.TrimSpace(b)
		if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, " \t\r\n") {
			return nil, fmt.Errorf("%s: invalid network.binaries entry %q (must be an absolute path without whitespace)", path, b)
		}
	}
	if err := validatePortSpecs(cfg.Network.Ports); err != nil {
		return nil, fmt.Errorf("%s: invalid network.ports: %w", path, err)
	}

	return cfg, nil
}

func validatePortSpecs(specs []string) error {
	seen := make(map[int]string, len(specs))
	for _, raw := range specs {
		s := strings.TrimSpace(raw)
		if s == "" {
			return fmt.Errorf("port mapping cannot be empty (expected <port>)")
		}
		parts := strings.Split(s, ":")
		if len(parts) > 2 {
			return fmt.Errorf("invalid port mapping %q: expected <port> (bound strictly to 127.0.0.1)", raw)
		}
		hostPort, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		if err != nil || hostPort < 1 || hostPort > 65535 {
			return fmt.Errorf("invalid host port in %q: must be an integer between 1 and 65535", raw)
		}
		if len(parts) == 2 {
			sandboxPort, err := strconv.Atoi(strings.TrimSpace(parts[1]))
			if err != nil || sandboxPort < 1 || sandboxPort > 65535 {
				return fmt.Errorf("invalid sandbox port in %q: must be an integer between 1 and 65535", raw)
			}
			if hostPort != sandboxPort {
				return fmt.Errorf("unsupported port remapping %q: OpenShell `forward` only supports matching host and sandbox ports (127.0.0.1:<port>)", raw)
			}
		}
		if prev, exists := seen[hostPort]; exists {
			return fmt.Errorf("duplicate host port %d (%q and %q)", hostPort, prev, raw)
		}
		seen[hostPort] = s
	}
	return nil
}

// StarterConfigYAML returns a ready-to-use v2 .dotdev.yml template with commented instructions.
func StarterConfigYAML(name string) string {
	wsName := SanitizeName(name)
	return fmt.Sprintf(`# dotdev v2 workspace configuration.
# Uncomment and customize the options you need, then run `+"`dotdev rebuild`"+`.

name: %s
# base_image: ghcr.io/tarek-hanna/rnd-dotdev/openshell-agent:latest

# System packages installed at image build time (USER root -> apt-get -> USER agent).
# Leave empty to use the base image directly with no local Docker build.
packages: []
  # - build-essential
  # - libsqlite3-dev

network:
  allow_registries: false
  # Extra outbound HTTPS (443) hosts merged with the global baseline.
  allow_hosts: []
    # - api.nuget.org
  # Extra executables allowed to make outbound HTTPS calls (strict by default).
  # Defaults: /usr/bin/curl, /usr/bin/git, /usr/bin/gh,
  #           /home/agent/.opencode/bin/opencode, /home/agent/.local/bin/agy,
  #           /home/agent/.local/bin/copilot
  binaries: []
    # - /home/agent/.local/share/fnm/node-versions/current/installation/bin/node
    # - /home/agent/.local/share/fnm/node-versions/current/installation/bin/npm
    # - /home/agent/.bun/bin/bun
    # - /home/agent/.local/bin/uv
    # - /home/agent/.local/go/bin/go
    # - /home/agent/.dotnet/dotnet
  # Loopback-only host-to-sandbox port forwards (127.0.0.1:<port>).
  # Started automatically on `+"`dotdev start`"+` / `+"`dotdev rebuild`"+` and stopped on `+"`stop`"+` / `+"`delete`"+`.
  ports: []
    # - "4200"
    # - "6060"

# OpenShell provider NAMES only (never raw secret values).
# Omit or leave empty to attach all registered --global providers.
creds:
  global: []
    # - OPENROUTER_API_KEY
    # - GH_TOKEN
  workspace: []
    # - MY_WORKSPACE_TOKEN
`, wsName)
}

// WriteStarterFiles creates .dotdev.yml in rootDir only if it does not already exist.
func WriteStarterFiles(rootDir string) (createdConfig bool, err error) {
	return writeFileIfMissing(filepath.Join(rootDir, ConfigFileName), []byte(StarterConfigYAML(DeriveName(rootDir))))
}

func writeFileIfMissing(path string, content []byte) (bool, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, fmt.Errorf("create %s: %w", path, err)
	}

	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return false, fmt.Errorf("close %s: %w", path, err)
	}
	return true, nil
}

// SanitizeName converts raw into a valid, lowercase Docker/OpenShell workspace name.
func SanitizeName(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if isAlphaNum || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('-')
		}
	}

	out := strings.Trim(b.String(), "-")
	for strings.Contains(out, "--") {
		out = strings.ReplaceAll(out, "--", "-")
	}
	if out == "" {
		return "workspace"
	}
	return out
}

// DeriveName returns a sanitized workspace name derived from the basename of rootDir.
func DeriveName(rootDir string) string {
	return SanitizeName(filepath.Base(rootDir))
}
