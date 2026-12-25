package config

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	DefaultImage   = "ubuntu:26.04"
	DefaultShell   = "/bin/bash"
	ConfigFileName = ".dotdev.yml"
	EnvFileName    = ".env"
)

// Config holds declarative settings from .dotdev.yml.
type Config struct {
	Image    string            `yaml:"image"`
	Shell    string            `yaml:"shell"`
	Packages []string          `yaml:"packages"`
	Env      map[string]string `yaml:"env"`
	Ports    []string          `yaml:"ports"`
	Volumes  []string          `yaml:"volumes"`
}

// DefaultConfig returns a Config populated with default values.
func DefaultConfig() *Config {
	return &Config{
		Image: DefaultImage,
		Shell: DefaultShell,
		Env:   map[string]string{},
	}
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

	if cfg.Image == "" {
		cfg.Image = DefaultImage
	}
	if cfg.Shell == "" {
		cfg.Shell = DefaultShell
	}
	if cfg.Env == nil {
		cfg.Env = map[string]string{}
	}

	return cfg, nil
}

// StarterConfigYAML returns a ready-to-use .dotdev.yml template with commented instructions.
func StarterConfigYAML() string {
	return `# dotdev configuration for this directory.
# Uncomment and customize the options you need, then run ` + "`dotdev start --rebuild`" + `.

# Base image (defaults to ubuntu:26.04)
# image: ubuntu:26.04

# Default shell for ` + "`dotdev shell`" + ` (defaults to /bin/bash)
# shell: /bin/bash

# Extra apt packages installed on build (curl and ca-certificates are always installed)
# packages:
#   - git
#   - vim
#   - build-essential

# Extra environment variables (merged with .env; .env takes precedence unless overridden by CLI flags)
# env:
#   DEV_MODE: "1"

# Port mappings (bound to 127.0.0.1 by default; use 0.0.0.0:host:container to expose externally)
# ports:
#   - "3000:3000"
#   - "8080:80"

# Extra volumes / storage (the project root directory is always mounted to /workspace)
# volumes:
#   - "dotdev-apt-cache:/var/cache/apt"
#   - "~/.ssh:/root/.ssh:ro"
`
}

// StarterEnv returns a commented starter .env template.
func StarterEnv() string {
	return `# Environment variables for dotdev.
# Values here are parsed literally as KEY=VALUE (no shell expansion) and are gitignored.
# Example:
# APP_ENV=development
`
}

// WriteStarterFiles creates .env and .dotdev.yml in rootDir only if they do not already exist.
func WriteStarterFiles(rootDir string) (createdEnv bool, createdConfig bool, err error) {
	createdEnv, err = writeFileIfMissing(filepath.Join(rootDir, EnvFileName), []byte(StarterEnv()))
	if err != nil {
		return false, false, err
	}

	createdConfig, err = writeFileIfMissing(filepath.Join(rootDir, ConfigFileName), []byte(StarterConfigYAML()))
	if err != nil {
		return createdEnv, false, err
	}

	return createdEnv, createdConfig, nil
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

// LoadDotEnv reads <rootDir>/.env if present and parses literal KEY=VALUE lines.
// Shell commands are never expanded. Returns an empty map if the file is missing.
func LoadDotEnv(rootDir string) (map[string]string, error) {
	path := filepath.Join(rootDir, EnvFileName)
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]string{}, nil
		}
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()

	env := make(map[string]string)
	scanner := bufio.NewScanner(f)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}

		idx := strings.IndexByte(line, '=')
		if idx < 0 {
			return nil, fmt.Errorf("%s:%d: invalid line (expected KEY=VALUE)", path, lineNum)
		}

		key := strings.TrimSpace(line[:idx])
		if key == "" {
			return nil, fmt.Errorf("%s:%d: empty variable name", path, lineNum)
		}

		val := strings.TrimSpace(line[idx+1:])
		if len(val) >= 2 {
			if (val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'') {
				val = val[1 : len(val)-1]
			}
		}

		env[key] = val
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	return env, nil
}

// MergeEnv merges environment variables in precedence order:
// cfgEnv < dotEnv < cliEnv (each element formatted as KEY=VALUE).
// Returns a sorted slice of "KEY=VALUE" strings.
func MergeEnv(cfgEnv, dotEnv map[string]string, cliEnv []string) ([]string, error) {
	merged := make(map[string]string, len(cfgEnv)+len(dotEnv)+len(cliEnv))
	for k, v := range cfgEnv {
		merged[k] = v
	}
	for k, v := range dotEnv {
		merged[k] = v
	}
	for _, item := range cliEnv {
		idx := strings.IndexByte(item, '=')
		if idx <= 0 {
			return nil, fmt.Errorf("invalid env flag %q (expected KEY=VALUE)", item)
		}
		key := item[:idx]
		val := item[idx+1:]
		merged[key] = val
	}

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	result := make([]string, 0, len(keys))
	for _, k := range keys {
		result = append(result, k+"="+merged[k])
	}
	return result, nil
}

// SanitizeName converts raw into a valid, lowercase Docker container name.
// Invalid characters are replaced with '-', leading/trailing '-', '_', '.' are trimmed,
// the result is guaranteed to start with an alphanumeric character, and empty inputs fall back to "dotdev".
func SanitizeName(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		isAllowedPunct := c == '-' || c == '_' || c == '.'
		if isAlphaNum || isAllowedPunct {
			b.WriteByte(c)
		} else {
			b.WriteByte('-')
		}
	}

	out := strings.Trim(b.String(), "-_.")
	if out == "" {
		return "dotdev"
	}
	return out
}

// DeriveName returns a sanitized container name derived from the basename of rootDir.
func DeriveName(rootDir string) string {
	return SanitizeName(filepath.Base(rootDir))
}

// PortSpec represents a parsed port mapping specification.
type PortSpec struct {
	HostIP        string
	HostPort      string
	ContainerPort string
	Protocol      string
}

// ParsePortSpec parses port specifications such as "3000:3000", "127.0.0.1:3000:3000",
// "0.0.0.0:3000:3000/tcp", and "8080:80/udp".
// Default HostIP is "127.0.0.1" and default Protocol is "tcp".
func ParsePortSpec(raw string) (PortSpec, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return PortSpec{}, fmt.Errorf("empty port specification")
	}

	proto := "tcp"
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		proto = strings.ToLower(strings.TrimSpace(s[idx+1:]))
		s = strings.TrimSpace(s[:idx])
		if proto != "tcp" && proto != "udp" {
			return PortSpec{}, fmt.Errorf("invalid port protocol %q in %q (expected tcp or udp)", proto, raw)
		}
	}

	parts := strings.Split(s, ":")
	var spec PortSpec
	spec.Protocol = proto

	switch len(parts) {
	case 2:
		spec.HostIP = "127.0.0.1"
		spec.HostPort = strings.TrimSpace(parts[0])
		spec.ContainerPort = strings.TrimSpace(parts[1])
	case 3:
		spec.HostIP = strings.TrimSpace(parts[0])
		if spec.HostIP == "" {
			spec.HostIP = "127.0.0.1"
		}
		spec.HostPort = strings.TrimSpace(parts[1])
		spec.ContainerPort = strings.TrimSpace(parts[2])
	default:
		return PortSpec{}, fmt.Errorf("invalid port specification %q (expected [hostIP:]hostPort:containerPort[/proto])", raw)
	}

	if net.ParseIP(spec.HostIP) == nil {
		return PortSpec{}, fmt.Errorf("invalid host IP %q in port specification %q", spec.HostIP, raw)
	}
	if err := validatePort(spec.HostPort); err != nil {
		return PortSpec{}, fmt.Errorf("invalid host port in %q: %w", raw, err)
	}
	if err := validatePort(spec.ContainerPort); err != nil {
		return PortSpec{}, fmt.Errorf("invalid container port in %q: %w", raw, err)
	}

	return spec, nil
}

func validatePort(port string) error {
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("%q (must be 1-65535)", port)
	}
	return nil
}

// String formats the PortSpec, appending "/<protocol>" when Protocol is not "tcp".
func (p PortSpec) String() string {
	hostIP := p.HostIP
	if hostIP == "" {
		hostIP = "127.0.0.1"
	}
	out := fmt.Sprintf("%s:%s:%s", hostIP, p.HostPort, p.ContainerPort)
	if p.Protocol != "" && p.Protocol != "tcp" {
		out += "/" + p.Protocol
	}
	return out
}

// VolumeSpec represents a parsed volume or bind mount specification.
type VolumeSpec struct {
	Source string
	Target string
	Mode   string
	IsBind bool
}

// ParseVolumeSpec parses volume specs such as "name:/path", "name:/path:ro",
// "/host/path:/path", "/host/path:/path:rw", and "~/host:/path".
// A leading "~/" in Source is expanded to $HOME.
func ParseVolumeSpec(raw string) (VolumeSpec, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return VolumeSpec{}, fmt.Errorf("empty volume specification")
	}

	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return VolumeSpec{}, fmt.Errorf("invalid volume specification %q (expected source:target[:ro|rw])", raw)
	}

	src := strings.TrimSpace(parts[0])
	target := strings.TrimSpace(parts[1])
	var mode string
	if len(parts) == 3 {
		mode = strings.TrimSpace(parts[2])
		if mode != "ro" && mode != "rw" {
			return VolumeSpec{}, fmt.Errorf("invalid volume mode %q in %q (expected ro or rw)", mode, raw)
		}
	}

	if src == "" {
		return VolumeSpec{}, fmt.Errorf("empty volume source in %q", raw)
	}
	if target == "" || !strings.HasPrefix(target, "/") {
		return VolumeSpec{}, fmt.Errorf("volume target %q must be an absolute container path", target)
	}

	if strings.HasPrefix(src, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return VolumeSpec{}, fmt.Errorf("expand home directory in %q: %w", raw, err)
		}
		src = filepath.Join(home, src[2:])
	}

	isBind := strings.HasPrefix(src, "/") || strings.HasPrefix(src, ".")
	return VolumeSpec{
		Source: src,
		Target: target,
		Mode:   mode,
		IsBind: isBind,
	}, nil
}
