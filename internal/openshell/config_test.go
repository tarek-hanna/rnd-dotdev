package openshell

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"dotdev/internal/config"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.SandboxName != DefaultSandboxName {
		t.Fatalf("SandboxName = %q, want %q", cfg.SandboxName, DefaultSandboxName)
	}
	if cfg.Image != DefaultImageTag {
		t.Fatalf("Image = %q, want %q", cfg.Image, DefaultImageTag)
	}
	if cfg.GatewayPort != DefaultGatewayPort {
		t.Fatalf("GatewayPort = %d, want %d", cfg.GatewayPort, DefaultGatewayPort)
	}
	if cfg.WorkspaceVolume != DefaultWorkspaceVolume {
		t.Fatalf("WorkspaceVolume = %q, want %q", cfg.WorkspaceVolume, DefaultWorkspaceVolume)
	}
	if cfg.ProjectsVolume != DefaultProjectsVolume {
		t.Fatalf("ProjectsVolume = %q, want %q", cfg.ProjectsVolume, DefaultProjectsVolume)
	}
	if cfg.ConfigVolume != DefaultConfigVolume {
		t.Fatalf("ConfigVolume = %q, want %q", cfg.ConfigVolume, DefaultConfigVolume)
	}
	driverJSON, err := cfg.DriverConfigJSON()
	if err != nil {
		t.Fatalf("DriverConfigJSON failed: %v", err)
	}
	for _, want := range []string{
		`"type":"volume"`,
		`"source":"` + DefaultProjectsVolume + `"`,
		`"target":"` + DefaultProjectsDir + `"`,
		`"source":"` + DefaultConfigVolume + `"`,
		`"target":"` + DefaultConfigDir + `"`,
	} {
		if !strings.Contains(driverJSON, want) {
			t.Fatalf("DriverConfigJSON missing %s: %s", want, driverJSON)
		}
	}
	if cfg.AllowRegistries {
		t.Fatal("AllowRegistries should default to false")
	}
	if cfg.Creds == nil {
		t.Fatal("Creds map should be initialized")
	}

	wantHosts := []string{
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
	if !reflect.DeepEqual(cfg.AllowHosts, wantHosts) {
		t.Fatalf("AllowHosts = %v, want %v", cfg.AllowHosts, wantHosts)
	}
}

func TestLoadSaveConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()

	// Missing config.json returns DefaultConfig.
	missingCfg, err := LoadConfigFrom(dir)
	if err != nil {
		t.Fatalf("LoadConfigFrom missing dir failed: %v", err)
	}
	if missingCfg.SandboxName != DefaultSandboxName {
		t.Fatalf("expected default SandboxName, got %q", missingCfg.SandboxName)
	}

	// Save and reload.
	cfg := DefaultConfig()
	cfg.GatewayPort = 9090
	cfg.AllowRegistries = true
	cfg.Creds["OPENROUTER_API_KEY"] = CredMeta{
		Name:       "OPENROUTER_API_KEY",
		AllowHosts: []string{"openrouter.ai"},
		UpdatedAt:  time.Now().UTC().Truncate(time.Second),
	}

	subDir := filepath.Join(dir, "openshell")
	if err := cfg.SaveTo(subDir); err != nil {
		t.Fatalf("SaveTo failed: %v", err)
	}

	dirInfo, err := os.Stat(subDir)
	if err != nil {
		t.Fatalf("stat config dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("config dir perm = %o, want 0700", perm)
	}

	fileInfo, err := os.Stat(filepath.Join(subDir, "config.json"))
	if err != nil {
		t.Fatalf("stat config.json: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("config.json perm = %o, want 0600", perm)
	}

	loaded, err := LoadConfigFrom(subDir)
	if err != nil {
		t.Fatalf("LoadConfigFrom failed: %v", err)
	}
	if loaded.GatewayPort != 9090 {
		t.Fatalf("GatewayPort = %d, want 9090", loaded.GatewayPort)
	}
	if !loaded.AllowRegistries {
		t.Fatal("AllowRegistries = false, want true")
	}
	if _, ok := loaded.Creds["OPENROUTER_API_KEY"]; !ok {
		t.Fatal("expected OPENROUTER_API_KEY metadata to persist")
	}
	if loaded.UpdatedAt.IsZero() {
		t.Fatal("expected UpdatedAt to be set on save")
	}
}

func TestLoadConfigMergesDefaultAllowHosts(t *testing.T) {
	dir := t.TempDir()
	cfg := DefaultConfig()
	cfg.AllowHosts = []string{"github.com", "custom.example.com", "GITHUB.COM"}
	if err := cfg.SaveTo(dir); err != nil {
		t.Fatalf("SaveTo failed: %v", err)
	}

	loaded, err := LoadConfigFrom(dir)
	if err != nil {
		t.Fatalf("LoadConfigFrom failed: %v", err)
	}
	seen := make(map[string]bool, len(loaded.AllowHosts))
	for _, h := range loaded.AllowHosts {
		if seen[h] {
			t.Fatalf("duplicate host %q in loaded AllowHosts: %v", h, loaded.AllowHosts)
		}
		seen[h] = true
	}
	for _, want := range defaultAllowHosts {
		if !seen[want] {
			t.Fatalf("expected default host %q to be merged on load, got %v", want, loaded.AllowHosts)
		}
	}
	if !seen["custom.example.com"] {
		t.Fatalf("expected custom host to be preserved on load, got %v", loaded.AllowHosts)
	}
}

func TestEffectiveAllowHosts(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AllowHosts = []string{"github.com", "API.GITHUB.COM", "github.com"}
	cfg.Creds["CUSTOM_KEY"] = CredMeta{
		Name:       "CUSTOM_KEY",
		AllowHosts: []string{"api.example.com", "github.com"},
	}

	got := cfg.EffectiveAllowHosts()
	want := []string{"api.example.com", "api.github.com", "github.com"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("EffectiveAllowHosts (no registries) = %v, want %v", got, want)
	}

	cfg.AllowRegistries = true
	gotWithReg := cfg.EffectiveAllowHosts()
	for _, reg := range registryAllowHosts {
		found := false
		for _, h := range gotWithReg {
			if h == reg {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected registry host %q in %v", reg, gotWithReg)
		}
	}
}

func TestGenerateYAMLAndTOML(t *testing.T) {
	cfg := DefaultConfig()
	cfg.GatewayPort = 18080
	cfg.AllowRegistries = true
	cfg.Creds["OPENROUTER_API_KEY"] = CredMeta{
		Name:       "OPENROUTER_API_KEY",
		AllowHosts: []string{"openrouter.ai"},
	}

	toml := GenerateGatewayTOML(cfg)
	if !strings.Contains(toml, "[openshell]\nversion = 2") {
		t.Fatalf("gateway.toml missing [openshell] version = 2:\n%s", toml)
	}
	if !strings.Contains(toml, `[openshell.gateway]`) {
		t.Fatalf("gateway.toml missing [openshell.gateway]:\n%s", toml)
	}
	if !strings.Contains(toml, `compute_drivers = ["docker"]`) {
		t.Fatalf("gateway.toml missing docker compute_drivers:\n%s", toml)
	}
	if !strings.Contains(toml, `[openshell.drivers.docker]`) || !strings.Contains(toml, `socket_path = "unix://`) {
		t.Fatalf("gateway.toml missing [openshell.drivers.docker] socket_path:\n%s", toml)
	}
	if !strings.Contains(toml, `allow_driver_config = true`) {
		t.Fatalf("gateway.toml missing allow_driver_config = true:\n%s", toml)
	}

	cfg.ExtraBinaries = []string{"/home/agent/.local/go/bin/go", "/usr/bin/curl"}
	policy := GeneratePolicyYAML(cfg)
	var policyParsed map[string]any
	if err := yaml.Unmarshal([]byte(policy), &policyParsed); err != nil {
		t.Fatalf("policy YAML invalid: %v\n%s", err, policy)
	}
	for _, want := range []string{
		"filesystem_policy:",
		"landlock:",
		"network_policies:",
		"openrouter.ai",
		"registry.npmjs.org",
		"/home/agent/.local/go/bin/go",
		"/home/agent/.local/bin/copilot",
		"/workspace",
		"/home/agent",
		`run_as_user: "1000"`,
	} {
		if !strings.Contains(policy, want) {
			t.Fatalf("policy YAML missing %q:\n%s", want, policy)
		}
	}
	if strings.Count(policy, "/usr/bin/curl") != 1 {
		t.Fatalf("expected deduplicated /usr/bin/curl in policy YAML:\n%s", policy)
	}
}

func TestGeneratePolicyYAMLNpmjsL4Passthrough(t *testing.T) {
	cfg := DefaultConfig()
	policy := GeneratePolicyYAML(cfg)

	var parsed struct {
		NetworkPolicies map[string]struct {
			Endpoints []map[string]any `yaml:"endpoints"`
		} `yaml:"network_policies"`
	}
	if err := yaml.Unmarshal([]byte(policy), &parsed); err != nil {
		t.Fatalf("unmarshal policy YAML: %v\n%s", err, policy)
	}

	endpoints := parsed.NetworkPolicies["allow_hosts"].Endpoints
	if len(endpoints) == 0 {
		t.Fatalf("expected allow_hosts endpoints in policy YAML:\n%s", policy)
	}

	var npmEP, ghEP map[string]any
	for _, ep := range endpoints {
		switch ep["host"] {
		case "registry.npmjs.org":
			npmEP = ep
		case "api.github.com":
			ghEP = ep
		}
	}

	if npmEP == nil {
		t.Fatalf("missing registry.npmjs.org endpoint in policy YAML:\n%s", policy)
	}
	if npmEP["tls"] != "skip" || npmEP["port"] != 443 {
		t.Fatalf("registry.npmjs.org endpoint = %#v, want port=443 and tls=skip", npmEP)
	}
	for _, forbidden := range []string{"protocol", "enforcement", "access"} {
		if _, exists := npmEP[forbidden]; exists {
			t.Fatalf("registry.npmjs.org endpoint must omit %q, got %#v", forbidden, npmEP)
		}
	}

	if ghEP == nil {
		t.Fatalf("missing api.github.com endpoint in policy YAML:\n%s", policy)
	}
	if ghEP["protocol"] != "rest" || ghEP["enforcement"] != "enforce" || ghEP["access"] != "full" || ghEP["port"] != 443 {
		t.Fatalf("api.github.com endpoint = %#v, want protocol=rest, enforcement=enforce, access=full, port=443", ghEP)
	}
	if _, exists := ghEP["tls"]; exists {
		t.Fatalf("api.github.com endpoint should not set tls, got %#v", ghEP)
	}
}

func TestWriteBootstrapFilesTo(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bootstrap")
	cfg := DefaultConfig()
	if err := WriteBootstrapFilesTo(dir, cfg); err != nil {
		t.Fatalf("WriteBootstrapFilesTo failed: %v", err)
	}

	for _, name := range []string{"config.json", "gateway.toml", "policy.yaml"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("expected %s to exist: %v", name, err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("%s perm = %o, want 0600", name, perm)
		}
	}
}

func TestGetSetValue(t *testing.T) {
	cfg := DefaultConfig()

	if err := cfg.SetValue("gateway_port", "9001"); err != nil {
		t.Fatalf("SetValue gateway_port: %v", err)
	}
	if v, err := cfg.GetValue("gateway_port"); err != nil || v != "9001" {
		t.Fatalf("GetValue gateway_port = (%q, %v), want (9001, nil)", v, err)
	}

	if err := cfg.SetValue("allow_registries", "true"); err != nil {
		t.Fatalf("SetValue allow_registries: %v", err)
	}
	if v, err := cfg.GetValue("allow_registries"); err != nil || v != "true" {
		t.Fatalf("GetValue allow_registries = (%q, %v), want (true, nil)", v, err)
	}

	if err := cfg.SetValue("allow_hosts", "API.Example.COM, github.com, api.example.com"); err != nil {
		t.Fatalf("SetValue allow_hosts: %v", err)
	}
	if v, err := cfg.GetValue("allow_hosts"); err != nil || v != "api.example.com,github.com" {
		t.Fatalf("GetValue allow_hosts = (%q, %v), want (api.example.com,github.com, nil)", v, err)
	}

	if err := cfg.SetValue("image", "dotdev/custom:v2"); err != nil {
		t.Fatalf("SetValue image: %v", err)
	}
	if v, err := cfg.GetValue("image"); err != nil || v != "dotdev/custom:v2" {
		t.Fatalf("GetValue image = (%q, %v), want (dotdev/custom:v2, nil)", v, err)
	}

	if err := cfg.SetValue("workspace_volume", "custom-vol"); err != nil {
		t.Fatalf("SetValue workspace_volume: %v", err)
	}
	if err := cfg.SetValue("sandbox_name", "custom-sandbox"); err != nil {
		t.Fatalf("SetValue sandbox_name: %v", err)
	}

	invalidCases := []struct {
		key string
		val string
	}{
		{"gateway_port", "0"},
		{"gateway_port", "65536"},
		{"gateway_port", "abc"},
		{"allow_registries", "maybe"},
		{"allow_hosts", "https://example.com"},
		{"allow_hosts", "example.com/path"},
		{"image", "--bad"},
		{"image", "bad image"},
		{"image", "bad\nimage"},
		{"image", ""},
		{"workspace_volume", ""},
		{"workspace_volume", "-vol"},
		{"sandbox_name", "has space"},
		{"sandbox_name", "-sb"},
		{"unknown_key", "val"},
	}
	for _, tc := range invalidCases {
		if err := cfg.SetValue(tc.key, tc.val); err == nil {
			t.Errorf("SetValue(%q, %q) expected error, got nil", tc.key, tc.val)
		}
	}

	if _, err := cfg.GetValue("unknown_key"); err == nil {
		t.Error("GetValue(unknown_key) expected error, got nil")
	}
}

func TestWorkspaceConfigDirAndForWorkspace(t *testing.T) {
	for _, bad := range []string{"", "   ", "a/b", `a\b`, "..", "../escape"} {
		if _, err := WorkspaceConfigDir(bad); err == nil {
			t.Errorf("WorkspaceConfigDir(%q) expected error, got nil", bad)
		}
	}
	dir, err := WorkspaceConfigDir("work-a")
	if err != nil {
		t.Fatalf("WorkspaceConfigDir(work-a) failed: %v", err)
	}
	if !strings.HasSuffix(dir, filepath.Join("workspaces", "work-a")) {
		t.Fatalf("unexpected WorkspaceConfigDir = %q", dir)
	}

	glob := DefaultConfig()
	glob.AllowRegistries = false
	extraBins := []string{"/home/agent/.local/go/bin/go"}
	ws := glob.ForWorkspace("work-a", "custom/base:1", []string{"  API.NuGet.Org  ", "github.com"}, true, extraBins)
	extraBins[0] = "/mutated"

	if ws.WorkspaceName != "work-a" || ws.SandboxName != "dotdev-work-a" {
		t.Fatalf("unexpected workspace naming: %+v", ws)
	}
	if ws.ProjectsVolume != "dotdev-work-a-projects" || ws.ConfigVolume != "dotdev-work-a-config" {
		t.Fatalf("unexpected volumes: %s, %s", ws.ProjectsVolume, ws.ConfigVolume)
	}
	if ws.Image != "custom/base:1" {
		t.Fatalf("Image = %q, want custom/base:1", ws.Image)
	}
	if !ws.AllowRegistries {
		t.Fatal("expected AllowRegistries OR semantics to yield true")
	}
	if ws.ExtraBinaries[0] != "/home/agent/.local/go/bin/go" {
		t.Fatalf("ExtraBinaries was aliased: %v", ws.ExtraBinaries)
	}
	ghCount := 0
	foundNuGet := false
	for _, h := range ws.AllowHosts {
		if h == "github.com" {
			ghCount++
		}
		if h == "api.nuget.org" {
			foundNuGet = true
		}
	}
	if !foundNuGet {
		t.Fatalf("expected normalized api.nuget.org in %v", ws.AllowHosts)
	}
	if ghCount != 1 {
		t.Fatalf("expected exact deduplicated github.com once in %v (got %d)", ws.AllowHosts, ghCount)
	}
	polPath, err := ws.ActivePolicyPath()
	if err != nil || !strings.HasSuffix(polPath, filepath.Join("workspaces", "work-a", "policy.yaml")) {
		t.Fatalf("ActivePolicyPath = (%q, %v)", polPath, err)
	}
}

func TestStarterTemplateMatchesDefaultBinaries(t *testing.T) {
	tmpl := config.StarterConfigYAML("test")
	for _, bin := range DefaultBinaries() {
		if !strings.Contains(tmpl, bin) {
			t.Fatalf("StarterConfigYAML is missing default binary %q:\n%s", bin, tmpl)
		}
	}
}

func TestAddRemoveAllowHost(t *testing.T) {
	cfg := DefaultConfig()

	added, host, err := cfg.AddAllowHost("API.Example.COM")
	if err != nil {
		t.Fatalf("AddAllowHost failed: %v", err)
	}
	if !added || host != "api.example.com" {
		t.Fatalf("AddAllowHost = (%v, %q), want (true, api.example.com)", added, host)
	}

	// Duplicate add is a no-op.
	added, _, err = cfg.AddAllowHost("api.example.com")
	if err != nil || added {
		t.Fatalf("duplicate AddAllowHost = (%v, %v), want (false, nil)", added, err)
	}

	// Removing a built-in default host fails with an explicit error.
	if _, _, err := cfg.RemoveAllowHost("github.com"); err == nil {
		t.Fatal("expected error when removing built-in default host github.com")
	}

	// Removing a custom host succeeds.
	removed, host, err := cfg.RemoveAllowHost("API.Example.COM")
	if err != nil {
		t.Fatalf("RemoveAllowHost failed: %v", err)
	}
	if !removed || host != "api.example.com" {
		t.Fatalf("RemoveAllowHost = (%v, %q), want (true, api.example.com)", removed, host)
	}

	// Removing an absent custom host is a no-op.
	removed, _, err = cfg.RemoveAllowHost("api.example.com")
	if err != nil || removed {
		t.Fatalf("absent RemoveAllowHost = (%v, %v), want (false, nil)", removed, err)
	}

	// Invalid host fails.
	if _, _, err := cfg.AddAllowHost("https://example.com/path"); err == nil {
		t.Fatal("expected error for invalid host URL")
	}
}

func TestWebSessionsPath(t *testing.T) {
	got, err := WebSessionsPath()
	if err != nil {
		t.Fatalf("WebSessionsPath: %v", err)
	}
	dir, err := ConfigDir()
	if err != nil {
		t.Fatalf("ConfigDir: %v", err)
	}
	want := filepath.Join(dir, "sessions.json")
	if got != want {
		t.Fatalf("WebSessionsPath() = %q, want %q", got, want)
	}
}
