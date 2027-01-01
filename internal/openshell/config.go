package openshell

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	DefaultSandboxName     = "dotdev-openshell"
	DefaultGatewayPort     = 8080
	DefaultWorkspaceVolume = "dotdev-openshell-workspace"
	DefaultProjectsVolume  = "dotdev-openshell-projects"
	DefaultConfigVolume    = "dotdev-openshell-config"
	DefaultWorkspaceDir    = "/workspace"
	DefaultProjectsDir     = "/workspace/projects"
	DefaultConfigDir       = "/workspace/config"
	DefaultAgentUser       = "agent"
	InstallDocsURL         = "https://github.com/ai-openshell/openshell"
)

// DefaultImageTag is the default OpenShell agent sandbox image.
// Local builds default to the locally built image; release builds override this
// via -ldflags to point at the matching GHCR release tag.
var DefaultImageTag = "dotdev/openshell-agent:latest"

var defaultAllowHosts = []string{
	"github.com",
	"api.github.com",
	"raw.githubusercontent.com",
	"release-assets.githubusercontent.com",
	"api.githubcopilot.com",
	"copilot-proxy.githubusercontent.com",
	"openrouter.ai",
	"opencode.ai",
	"models.opencode.ai",
	"registry.npmjs.org",
	"antigravity.google",
	"antigravity-cli-auto-updater-974169037036.us-central1.run.app",
	"storage.googleapis.com",
	"generativelanguage.googleapis.com",
	"oauth2.googleapis.com",
	"play.googleapis.com",
	"daily-cloudcode-pa.googleapis.com",
	"cloudcode-pa.googleapis.com",
	"www.googleapis.com",
	"aicode.googleapis.com",
}

var registryAllowHosts = []string{
	"registry.npmjs.org",
	"pypi.org",
	"files.pythonhosted.org",
	"proxy.golang.org",
	"sum.golang.org",
}

// CredMeta stores non-secret metadata for a credential registered with OpenShell.
// Raw secret values are never stored here.
type CredMeta struct {
	Name       string    `json:"name"`
	AllowHosts []string  `json:"allow_hosts,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Config holds non-secret configuration for a dotdev OpenShell workspace (or global defaults).
type Config struct {
	WorkspaceName   string                  `json:"workspace_name,omitempty"`
	SandboxName     string                  `json:"sandbox_name"`
	Image           string                  `json:"image"`
	GatewayPort     int                     `json:"gateway_port"`
	WorkspaceVolume string                  `json:"workspace_volume,omitempty"`
	ProjectsVolume  string                  `json:"projects_volume,omitempty"`
	ConfigVolume    string                  `json:"config_volume,omitempty"`
	AllowHosts      []string                `json:"allow_hosts"`
	AllowRegistries bool                    `json:"allow_registries"`
	ExtraBinaries   []string                `json:"extra_binaries,omitempty"`
	Creds           map[string]CredMeta     `json:"creds,omitempty"`
	Remotes         map[string]RemoteEntry  `json:"remotes,omitempty"`
	Forwards        map[string]ForwardEntry `json:"forwards,omitempty"`
	UpdatedAt       time.Time               `json:"updated_at"`
}

// SandboxNameFor returns the OpenShell sandbox name for a workspace.
func SandboxNameFor(workspace string) string {
	ws := strings.TrimSpace(workspace)
	if ws == "" {
		return DefaultSandboxName
	}
	return "dotdev-" + ws
}

// ProjectsVolumeFor returns the named Docker volume for a workspace's /workspace/projects.
func ProjectsVolumeFor(workspace string) string {
	ws := strings.TrimSpace(workspace)
	if ws == "" {
		return DefaultProjectsVolume
	}
	return "dotdev-" + ws + "-projects"
}

// ConfigVolumeFor returns the named Docker volume for a workspace's /workspace/config.
func ConfigVolumeFor(workspace string) string {
	ws := strings.TrimSpace(workspace)
	if ws == "" {
		return DefaultConfigVolume
	}
	return "dotdev-" + ws + "-config"
}

// WorkspaceConfigDir returns ~/.config/dotdev/openshell/workspaces/<name>.
func WorkspaceConfigDir(workspace string) (string, error) {
	if strings.TrimSpace(workspace) == "" || strings.ContainsAny(workspace, `/\`) || strings.Contains(workspace, "..") {
		return "", fmt.Errorf("invalid workspace name %q", workspace)
	}
	dir, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "workspaces", workspace), nil
}

// WorkspacePolicyPath returns ~/.config/dotdev/openshell/workspaces/<name>/policy.yaml.
func WorkspacePolicyPath(workspace string) (string, error) {
	dir, err := WorkspaceConfigDir(workspace)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "policy.yaml"), nil
}

// WorkspaceCredsPath returns ~/.config/dotdev/openshell/workspaces/<name>/creds.json.
func WorkspaceCredsPath(workspace string) (string, error) {
	dir, err := WorkspaceConfigDir(workspace)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "creds.json"), nil
}

// LoadWorkspaceCreds reads non-secret workspace credential metadata from creds.json.
func LoadWorkspaceCreds(workspace string) (map[string]CredMeta, error) {
	p, err := WorkspaceCredsPath(workspace)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]CredMeta{}, nil
		}
		return nil, fmt.Errorf("read workspace creds %s: %w", p, err)
	}
	out := map[string]CredMeta{}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("parse workspace creds %s: %w", p, err)
	}
	return out, nil
}

// SaveWorkspaceCreds writes non-secret workspace credential metadata atomically (0600).
func SaveWorkspaceCreds(workspace string, creds map[string]CredMeta) error {
	dir, err := WorkspaceConfigDir(workspace)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create workspace config directory %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("chmod workspace config directory %s: %w", dir, err)
	}
	if creds == nil {
		creds = map[string]CredMeta{}
	}
	data, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal workspace creds: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic(filepath.Join(dir, "creds.json"), data, 0o600)
}

// ForWorkspace returns a workspace-scoped Config derived from the global config c.
func (c *Config) ForWorkspace(workspace, image string, allowHosts []string, allowRegistries bool, extraBinaries []string) *Config {
	ws := strings.TrimSpace(workspace)
	out := *c
	out.WorkspaceName = ws
	out.SandboxName = SandboxNameFor(ws)
	out.ProjectsVolume = ProjectsVolumeFor(ws)
	out.ConfigVolume = ConfigVolumeFor(ws)
	if strings.TrimSpace(image) != "" {
		out.Image = strings.TrimSpace(image)
	}
	if out.Image == "" {
		out.Image = DefaultImageTag
	}
	seen := make(map[string]struct{}, len(c.AllowHosts)+len(allowHosts))
	merged := make([]string, 0, len(c.AllowHosts)+len(allowHosts))
	for _, h := range append(append([]string{}, c.AllowHosts...), allowHosts...) {
		norm := strings.ToLower(strings.TrimSpace(h))
		if norm == "" {
			continue
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		merged = append(merged, norm)
	}
	out.AllowHosts = merged
	out.AllowRegistries = c.AllowRegistries || allowRegistries
	out.ExtraBinaries = append([]string{}, extraBinaries...)
	if out.Creds == nil {
		out.Creds = map[string]CredMeta{}
	}
	return &out
}

// DefaultConfig returns a Config initialized with the specification defaults.
func DefaultConfig() *Config {
	hosts := make([]string, len(defaultAllowHosts))
	copy(hosts, defaultAllowHosts)
	return &Config{
		SandboxName:     DefaultSandboxName,
		Image:           DefaultImageTag,
		GatewayPort:     DefaultGatewayPort,
		WorkspaceVolume: DefaultWorkspaceVolume,
		ProjectsVolume:  DefaultProjectsVolume,
		ConfigVolume:    DefaultConfigVolume,
		AllowHosts:      hosts,
		AllowRegistries: false,
		Creds:           map[string]CredMeta{},
	}
}

// ConfigDir returns $HOME/.config/dotdev/openshell.
func ConfigDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "dotdev", "openshell"), nil
}

// ConfigPath returns <ConfigDir>/config.json.
func ConfigPath() (string, error) {
	dir, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

// GatewayTOMLPath returns <ConfigDir>/gateway.toml.
func GatewayTOMLPath() (string, error) {
	dir, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "gateway.toml"), nil
}

// PolicyPath returns <ConfigDir>/policy.yaml.
func PolicyPath() (string, error) {
	dir, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "policy.yaml"), nil
}

// WebSessionsPath returns <ConfigDir>/sessions.json.
func WebSessionsPath() (string, error) {
	dir, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "sessions.json"), nil
}

// ActivePolicyPath returns the policy path for c (per-workspace if WorkspaceName is set).
func (c *Config) ActivePolicyPath() (string, error) {
	if strings.TrimSpace(c.WorkspaceName) != "" {
		return WorkspacePolicyPath(c.WorkspaceName)
	}
	return PolicyPath()
}

// Exists reports whether config.json exists in the default OpenShell config directory.
func Exists() bool {
	p, err := ConfigPath()
	if err != nil {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// LoadConfig reads config.json from the default OpenShell config directory.
// If missing, it returns DefaultConfig().
func LoadConfig() (*Config, error) {
	dir, err := ConfigDir()
	if err != nil {
		return nil, err
	}
	return LoadConfigFrom(dir)
}

// LoadConfigFrom reads config.json from dir, merging any missing defaultAllowHosts
// so existing installations stay aligned with built-in base image tools.
// If missing, it returns DefaultConfig().
func LoadConfigFrom(dir string) (*Config, error) {
	p := filepath.Join(dir, "config.json")
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DefaultConfig(), nil
		}
		return nil, fmt.Errorf("read openshell config %s: %w", p, err)
	}

	cfg := DefaultConfig()
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse openshell config %s: %w", p, err)
	}
	cfg.AllowHosts = mergeDefaultAllowHosts(cfg.AllowHosts)
	if cfg.SandboxName == "" {
		cfg.SandboxName = DefaultSandboxName
	}
	if cfg.Image == "" {
		cfg.Image = DefaultImageTag
	}
	if cfg.GatewayPort == 0 {
		cfg.GatewayPort = DefaultGatewayPort
	}
	if cfg.WorkspaceVolume == "" {
		cfg.WorkspaceVolume = DefaultWorkspaceVolume
	}
	if cfg.ProjectsVolume == "" {
		cfg.ProjectsVolume = DefaultProjectsVolume
	}
	if cfg.ConfigVolume == "" {
		cfg.ConfigVolume = DefaultConfigVolume
	}
	if cfg.Creds == nil {
		cfg.Creds = map[string]CredMeta{}
	}
	return cfg, nil
}

// mergeDefaultAllowHosts returns a deduplicated, lowercase slice containing
// all defaultAllowHosts followed by any additional hosts present in existing.
func mergeDefaultAllowHosts(existing []string) []string {
	seen := make(map[string]struct{}, len(defaultAllowHosts)+len(existing))
	merged := make([]string, 0, len(defaultAllowHosts)+len(existing))
	for _, h := range defaultAllowHosts {
		norm := strings.ToLower(strings.TrimSpace(h))
		if norm == "" {
			continue
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		merged = append(merged, norm)
	}
	for _, h := range existing {
		norm := strings.ToLower(strings.TrimSpace(h))
		if norm == "" {
			continue
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		merged = append(merged, norm)
	}
	return merged
}

// IsDefaultAllowHost reports whether host is one of dotdev's built-in default allowlisted hosts.
func IsDefaultAllowHost(host string) bool {
	norm := strings.ToLower(strings.TrimSpace(host))
	for _, h := range defaultAllowHosts {
		if strings.ToLower(strings.TrimSpace(h)) == norm {
			return true
		}
	}
	return false
}

func isDefaultAllowHost(host string) bool {
	return IsDefaultAllowHost(host)
}

// AddAllowHost normalizes and adds raw to c.AllowHosts if not already present.
// It returns added=false when the host was already allowlisted.
func (c *Config) AddAllowHost(raw string) (added bool, host string, err error) {
	norm, err := NormalizeHost(raw)
	if err != nil {
		return false, "", err
	}
	for _, h := range c.AllowHosts {
		if strings.EqualFold(strings.TrimSpace(h), norm) {
			return false, norm, nil
		}
	}
	c.AllowHosts = append(c.AllowHosts, norm)
	return true, norm, nil
}

// RemoveAllowHost normalizes and removes a custom host from c.AllowHosts.
// Built-in defaultAllowHosts cannot be removed because LoadConfigFrom retains
// them for base image tools and agent CLIs.
func (c *Config) RemoveAllowHost(raw string) (removed bool, host string, err error) {
	norm, err := NormalizeHost(raw)
	if err != nil {
		return false, "", err
	}
	if isDefaultAllowHost(norm) {
		return false, norm, fmt.Errorf("%q is a built-in default host required by base image tools and cannot be removed", norm)
	}
	filtered := make([]string, 0, len(c.AllowHosts))
	for _, h := range c.AllowHosts {
		if strings.EqualFold(strings.TrimSpace(h), norm) {
			removed = true
			continue
		}
		filtered = append(filtered, h)
	}
	c.AllowHosts = filtered
	return removed, norm, nil
}

// Save writes config.json atomically to the default OpenShell config directory.
func (c *Config) Save() error {
	dir, err := ConfigDir()
	if err != nil {
		return err
	}
	return c.SaveTo(dir)
}

// SaveTo creates dir (0700) and writes config.json atomically (0600).
func (c *Config) SaveTo(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create openshell config directory %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("chmod openshell config directory %s: %w", dir, err)
	}
	if c.Creds == nil {
		c.Creds = map[string]CredMeta{}
	}
	c.UpdatedAt = time.Now().UTC()

	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal openshell config: %w", err)
	}
	data = append(data, '\n')

	return writeFileAtomic(filepath.Join(dir, "config.json"), data, 0o600)
}

// EffectiveAllowHosts returns the sorted, deduplicated union of c.AllowHosts,
// each credential's AllowHosts, and (when c.AllowRegistries is true) standard
// package registry domains.
func (c *Config) EffectiveAllowHosts() []string {
	seen := make(map[string]struct{})
	add := func(host string) {
		h := strings.ToLower(strings.TrimSpace(host))
		if h == "" {
			return
		}
		seen[h] = struct{}{}
	}

	for _, h := range c.AllowHosts {
		add(h)
	}
	for _, cred := range c.Creds {
		for _, h := range cred.AllowHosts {
			add(h)
		}
	}
	if c.AllowRegistries {
		for _, h := range registryAllowHosts {
			add(h)
		}
	}

	out := make([]string, 0, len(seen))
	for h := range seen {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}

// GenerateGatewayTOML returns the OpenShell gateway TOML configuration
// matching OpenShell's [openshell.gateway] / [openshell.drivers.docker] schema.
func GenerateGatewayTOML(c *Config) string {
	_ = c
	socketPath := "unix:///var/run/docker.sock"
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		macSock := filepath.Join(home, ".docker", "run", "docker.sock")
		if _, err := os.Stat(macSock); err == nil {
			socketPath = "unix://" + macSock
		}
	}
	return strings.Join([]string{
		"# Generated by dotdev. Do not store secrets here.",
		"[openshell]",
		"version = 2",
		"",
		"[openshell.gateway]",
		`compute_drivers = ["docker"]`,
		"",
		"[openshell.drivers.docker]",
		fmt.Sprintf(`socket_path = %q`, socketPath),
		"allow_driver_config = true",
		"",
	}, "\n")
}

// DriverConfigJSON returns the OpenShell --driver-config-json payload mounting
// the persistent projects and config named Docker volumes inside /workspace.
func (c *Config) DriverConfigJSON() (string, error) {
	projectsVol := c.ProjectsVolume
	if projectsVol == "" {
		projectsVol = DefaultProjectsVolume
	}
	configVol := c.ConfigVolume
	if configVol == "" {
		configVol = DefaultConfigVolume
	}
	payload := map[string]any{
		"docker": map[string]any{
			"mounts": []map[string]any{
				{
					"type":      "volume",
					"source":    projectsVol,
					"target":    DefaultProjectsDir,
					"read_only": false,
				},
				{
					"type":      "volume",
					"source":    configVol,
					"target":    DefaultConfigDir,
					"read_only": false,
				},
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// DefaultBinaries returns the strict list of executables permitted to make
// outbound HTTPS calls in the default OpenShell policy.
func DefaultBinaries() []string {
	homeDir := "/home/" + DefaultAgentUser
	return []string{
		"/usr/bin/curl",
		"/usr/bin/git",
		"/usr/bin/gh",
		homeDir + "/.opencode/bin/opencode",
		homeDir + "/.local/bin/agy",
		homeDir + "/.local/bin/copilot",
	}
}

// GeneratePolicyYAML returns the declarative OpenShell sandbox policy YAML
// matching OpenShell v0.1.x's authored policy schema (`filesystem_policy`,
// `landlock`, `process`, `network_policies`). Never contains raw secrets.
func GeneratePolicyYAML(c *Config) string {
	homeDir := "/home/" + DefaultAgentUser

	hosts := c.EffectiveAllowHosts()
	endpoints := make([]map[string]any, 0, len(hosts))
	for _, h := range hosts {
		if h == "registry.npmjs.org" {
			endpoints = append(endpoints, map[string]any{
				"host": h,
				"port": 443,
				"tls":  "skip",
			})
			continue
		}
		endpoints = append(endpoints, map[string]any{
			"host":        h,
			"port":        443,
			"protocol":    "rest",
			"enforcement": "enforce",
			"access":      "full",
		})
	}

	netPolicies := map[string]any{}
	if len(endpoints) > 0 {
		defaults := DefaultBinaries()
		bins := make([]map[string]string, 0, len(defaults)+len(c.ExtraBinaries))
		seenBins := make(map[string]struct{}, len(defaults)+len(c.ExtraBinaries))
		for _, p := range defaults {
			bins = append(bins, map[string]string{"path": p})
			seenBins[p] = struct{}{}
		}
		for _, raw := range c.ExtraBinaries {
			p := strings.TrimSpace(raw)
			if p == "" {
				continue
			}
			if _, ok := seenBins[p]; ok {
				continue
			}
			seenBins[p] = struct{}{}
			bins = append(bins, map[string]string{"path": p})
		}
		netPolicies["allow_hosts"] = map[string]any{
			"name":      "dotdev-allow-hosts",
			"endpoints": endpoints,
			"binaries":  bins,
		}
	}

	doc := map[string]any{
		"version": 1,
		"filesystem_policy": map[string]any{
			"include_workdir": true,
			"read_only": []string{
				"/usr",
				"/lib",
				"/proc",
				"/dev/urandom",
				"/etc",
				"/bin",
				"/sbin",
				"/var/log",
			},
			"read_write": []string{
				DefaultWorkspaceDir,
				"/tmp",
				"/dev/null",
				"/dev/ptmx",
				"/dev/pts",
				homeDir,
			},
		},
		"landlock": map[string]any{
			"compatibility": "best_effort",
		},
		"process": map[string]any{
			"run_as_user":  "1000",
			"run_as_group": "1000",
		},
		"network_policies": netPolicies,
	}

	out, err := yaml.Marshal(doc)
	if err != nil {
		return ""
	}
	return "# Generated by dotdev. Contains policy metadata only; never raw secrets.\n" + string(out)
}

// WriteBootstrapFiles writes config.json, gateway.toml, and policy.yaml
// to the default OpenShell config directory.
func WriteBootstrapFiles(c *Config) error {
	dir, err := ConfigDir()
	if err != nil {
		return err
	}
	return WriteBootstrapFilesTo(dir, c)
}

// WriteBootstrapFilesTo creates dir (0700) and atomically writes config.json,
// gateway.toml, and policy.yaml with mode 0600.
func WriteBootstrapFilesTo(dir string, c *Config) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create openshell config directory %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("chmod openshell config directory %s: %w", dir, err)
	}
	if err := c.SaveTo(dir); err != nil {
		return err
	}
	files := []struct {
		name    string
		content string
	}{
		{"gateway.toml", GenerateGatewayTOML(c)},
		{"policy.yaml", GeneratePolicyYAML(c)},
	}
	for _, f := range files {
		if err := writeFileAtomic(filepath.Join(dir, f.name), []byte(f.content), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// WriteWorkspacePolicy writes policy.yaml atomically for a named workspace.
func WriteWorkspacePolicy(c *Config) (string, error) {
	dir, err := WorkspaceConfigDir(c.WorkspaceName)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create workspace config directory %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("chmod workspace config directory %s: %w", dir, err)
	}
	policyPath := filepath.Join(dir, "policy.yaml")
	if err := writeFileAtomic(policyPath, []byte(GeneratePolicyYAML(c)), 0o600); err != nil {
		return "", err
	}
	return policyPath, nil
}

// GetValue returns the string representation of a supported configuration key.
func (c *Config) GetValue(key string) (string, error) {
	switch strings.TrimSpace(key) {
	case "image":
		return c.Image, nil
	case "gateway_port":
		return strconv.Itoa(c.GatewayPort), nil
	case "allow_hosts":
		return strings.Join(c.AllowHosts, ","), nil
	case "allow_registries":
		return strconv.FormatBool(c.AllowRegistries), nil
	case "workspace_volume":
		return c.WorkspaceVolume, nil
	case "sandbox_name":
		return c.SandboxName, nil
	default:
		return "", fmt.Errorf("unknown openshell config key %q (valid keys: image, gateway_port, allow_hosts, allow_registries, workspace_volume, sandbox_name)", key)
	}
}

// SetValue validates and updates a supported configuration key.
func (c *Config) SetValue(key, val string) error {
	switch strings.TrimSpace(key) {
	case "image":
		if strings.TrimSpace(val) == "" {
			return fmt.Errorf("image cannot be empty")
		}
		if strings.HasPrefix(strings.TrimSpace(val), "-") || strings.ContainsAny(val, " \t\r\n") {
			return fmt.Errorf("image %q must not start with '-' or contain whitespace or newlines", val)
		}
		c.Image = val
		return nil

	case "gateway_port":
		port, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil || port < 1 || port > 65535 {
			return fmt.Errorf("gateway_port %q must be an integer between 1 and 65535", val)
		}
		c.GatewayPort = port
		return nil

	case "allow_hosts":
		raw := strings.TrimSpace(val)
		if raw == "" {
			c.AllowHosts = []string{}
			return nil
		}
		parts := strings.Split(raw, ",")
		seen := make(map[string]struct{}, len(parts))
		hosts := make([]string, 0, len(parts))
		for _, p := range parts {
			norm, err := NormalizeHost(p)
			if err != nil {
				return fmt.Errorf("invalid host in allow_hosts: %w", err)
			}
			if _, ok := seen[norm]; ok {
				continue
			}
			seen[norm] = struct{}{}
			hosts = append(hosts, norm)
		}
		c.AllowHosts = hosts
		return nil

	case "allow_registries":
		b, err := strconv.ParseBool(strings.TrimSpace(val))
		if err != nil {
			return fmt.Errorf("allow_registries %q must be a boolean (true or false)", val)
		}
		c.AllowRegistries = b
		return nil

	case "workspace_volume":
		if strings.TrimSpace(val) == "" {
			return fmt.Errorf("workspace_volume cannot be empty")
		}
		if strings.HasPrefix(strings.TrimSpace(val), "-") || strings.ContainsAny(val, " \t\r\n") {
			return fmt.Errorf("workspace_volume %q must not start with '-' or contain whitespace or newlines", val)
		}
		c.WorkspaceVolume = val
		return nil

	case "sandbox_name":
		if strings.TrimSpace(val) == "" {
			return fmt.Errorf("sandbox_name cannot be empty")
		}
		if strings.HasPrefix(strings.TrimSpace(val), "-") || strings.ContainsAny(val, " \t\r\n") {
			return fmt.Errorf("sandbox_name %q must not start with '-' or contain whitespace or newlines", val)
		}
		c.SandboxName = val
		return nil

	default:
		return fmt.Errorf("unknown openshell config key %q (valid keys: image, gateway_port, allow_hosts, allow_registries, workspace_volume, sandbox_name)", key)
	}
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file for %s: %w", path, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file for %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file for %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename temp file to %s: %w", path, err)
	}
	tmpName = ""
	return nil
}
