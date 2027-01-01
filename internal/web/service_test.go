package web

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"dotdev/internal/openshell"
	"dotdev/internal/state"
)

func TestValidators(t *testing.T) {
	t.Parallel()

	for _, valid := range []string{"demo", "my-app", "app_1"} {
		if err := ValidateWorkspaceName(valid); err != nil {
			t.Errorf("ValidateWorkspaceName(%q) unexpected error: %v", valid, err)
		}
	}
	for _, invalid := range []string{"", " ", "../etc", "a/b", "-flag", "UPPER"} {
		if err := ValidateWorkspaceName(invalid); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("ValidateWorkspaceName(%q) = %v, want ErrInvalidInput", invalid, err)
		}
	}

	for _, valid := range []string{"vscode", "zed", "VSCode"} {
		if err := ValidateEditorTarget(valid); err != nil {
			t.Errorf("ValidateEditorTarget(%q) unexpected error: %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "vim", "cursor", "sh"} {
		if err := ValidateEditorTarget(invalid); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("ValidateEditorTarget(%q) = %v, want ErrInvalidInput", invalid, err)
		}
	}

	if err := ValidateLogsOptions(LogsStreamOptions{Workspace: "demo", Source: "gateway", Level: "warn", Lines: 100, Since: "5m"}); err != nil {
		t.Errorf("ValidateLogsOptions valid failed: %v", err)
	}
	if err := ValidateLogsOptions(LogsStreamOptions{Workspace: "demo", Lines: -1}); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("ValidateLogsOptions negative lines = %v, want ErrInvalidInput", err)
	}
	if err := ValidateLogsOptions(LogsStreamOptions{Workspace: "demo", Source: "invalid"}); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("ValidateLogsOptions bad source = %v, want ErrInvalidInput", err)
	}
	if err := ValidateLogsOptions(LogsStreamOptions{Workspace: "demo", Level: "verbose"}); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("ValidateLogsOptions bad level = %v, want ErrInvalidInput", err)
	}
	if err := ValidateLogsOptions(LogsStreamOptions{Workspace: "demo", Since: "bad"}); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("ValidateLogsOptions bad since = %v, want ErrInvalidInput", err)
	}
}

func TestDefaultServiceWithTempHome(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	svc := NewDefaultService()
	ctx := context.Background()

	// Seed a workspace directory with .dotdev.yml and state registry entry.
	wsDir := filepath.Join(tmpHome, "proj-demo")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatalf("mkdir wsDir: %v", err)
	}
	dotdevYML := `name: demo
packages:
  - jq
network:
  allow_registries: true
  allow_hosts:
    - api.example.com
  binaries:
    - /home/agent/.bun/bin/bun
  ports:
    - "5173"
`
	if err := os.WriteFile(filepath.Join(wsDir, ".dotdev.yml"), []byte(dotdevYML), 0o644); err != nil {
		t.Fatalf("write .dotdev.yml: %v", err)
	}

	reg, err := state.Load()
	if err != nil {
		t.Fatalf("state.Load: %v", err)
	}
	if err := reg.Upsert(state.Entry{
		Name:   "demo",
		Path:   wsDir,
		Status: state.StatusStopped,
		Image:  "dotdev/demo:latest",
	}); err != nil {
		t.Fatalf("reg.Upsert: %v", err)
	}
	if err := reg.Save(); err != nil {
		t.Fatalf("reg.Save: %v", err)
	}

	// Seed global config with one forward and one cred (non-secret metadata).
	globCfg := openshell.DefaultConfig()
	globCfg.Creds["GH_TOKEN"] = openshell.CredMeta{
		Name:       "GH_TOKEN",
		AllowHosts: []string{"api.github.com"},
	}
	globCfg.Forwards = map[string]openshell.ForwardEntry{
		"demo:5173": {HostPort: 5173, SandboxPort: 5173, Source: "config"},
	}
	if err := globCfg.Save(); err != nil {
		t.Fatalf("globCfg.Save: %v", err)
	}

	// ListWorkspaces & GetWorkspace.
	list, err := svc.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("ListWorkspaces: %v", err)
	}
	if len(list) != 1 || list[0].Name != "demo" || len(list[0].Ports) != 1 {
		t.Fatalf("unexpected ListWorkspaces: %+v", list)
	}

	detail, err := svc.GetWorkspace(ctx, "demo")
	if err != nil {
		t.Fatalf("GetWorkspace: %v", err)
	}
	if detail.Name != "demo" || !detail.AllowRegistries || len(detail.Packages) != 1 || len(detail.Creds) != 1 {
		t.Fatalf("unexpected GetWorkspace: %+v", detail)
	}
	if _, err := svc.GetWorkspace(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetWorkspace(missing) = %v, want ErrNotFound", err)
	}

	// ListPorts.
	ports, err := svc.ListPorts(ctx, "demo")
	if err != nil || len(ports) != 1 || ports[0].HostPort != 5173 {
		t.Fatalf("ListPorts = (%+v, %v)", ports, err)
	}

	// Profile get + update git identity.
	prof, err := svc.UpdateGitIdentity(ctx, "Test User", "test@example.com")
	if err != nil {
		t.Fatalf("UpdateGitIdentity: %v", err)
	}
	if prof.Username != "Test User" || prof.Email != "test@example.com" || prof.HasSigningKey {
		t.Fatalf("unexpected profile: %+v", prof)
	}
	if len(prof.Warnings) == 0 {
		t.Fatal("expected per-workspace warning when openshell is unavailable during git identity sync")
	}
	if _, err := svc.UpdateGitIdentity(ctx, "", ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty UpdateGitIdentity = %v, want ErrInvalidInput", err)
	}

	// Settings get + update + add/remove allow-host.
	settings, err := svc.GetSettings(ctx)
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if settings.AllowRegistries || len(settings.AllowHosts) == 0 {
		t.Fatalf("unexpected GetSettings: %+v", settings)
	}

	allowReg := true
	settings, err = svc.UpdateSettings(ctx, UpdateSettingsRequest{AllowRegistries: &allowReg})
	if err != nil || !settings.AllowRegistries {
		t.Fatalf("UpdateSettings = (%+v, %v)", settings, err)
	}
	if len(settings.Warnings) == 0 {
		t.Fatal("expected per-workspace live policy sync warning when openshell is unavailable")
	}

	settings, err = svc.AddAllowHost(ctx, "api.nuget.org")
	if err != nil {
		t.Fatalf("AddAllowHost: %v", err)
	}
	foundCustom := false
	for _, h := range settings.AllowHosts {
		if h.Host == "api.nuget.org" && !h.IsDefault {
			foundCustom = true
		}
	}
	if !foundCustom {
		t.Fatalf("expected custom api.nuget.org in allowHosts: %+v", settings.AllowHosts)
	}

	// Built-in default host cannot be removed (ErrInvalidInput -> HTTP 400).
	if _, err := svc.RemoveAllowHost(ctx, "github.com"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RemoveAllowHost(github.com) = %v, want ErrInvalidInput", err)
	}

	// Custom host can be removed.
	settings, err = svc.RemoveAllowHost(ctx, "api.nuget.org")
	if err != nil {
		t.Fatalf("RemoveAllowHost(api.nuget.org): %v", err)
	}
	for _, h := range settings.AllowHosts {
		if h.Host == "api.nuget.org" {
			t.Fatal("expected api.nuget.org to be removed")
		}
	}
}

func TestDefaultServiceConcurrentMutations(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	svc := NewDefaultService()
	ctx := context.Background()

	const workers = 6
	var wg sync.WaitGroup
	errCh := make(chan error, workers*2)

	for i := 0; i < workers; i++ {
		idx := i
		wg.Add(2)
		go func() {
			defer wg.Done()
			host := fmt.Sprintf("host-%d.example.com", idx)
			if _, err := svc.AddAllowHost(ctx, host); err != nil {
				errCh <- err
			}
		}()
		go func() {
			defer wg.Done()
			wsName := fmt.Sprintf("ws-%d", idx)
			if err := svc.mutateState(func(reg *state.Registry) error {
				return reg.Upsert(state.Entry{
					Name:   wsName,
					Path:   filepath.Join(tmpHome, wsName),
					Status: state.StatusRunning,
				})
			}); err != nil {
				errCh <- err
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent mutation error: %v", err)
	}

	cfg, err := openshell.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	hostSet := make(map[string]bool, len(cfg.AllowHosts))
	for _, h := range cfg.AllowHosts {
		hostSet[h] = true
	}
	for i := 0; i < workers; i++ {
		want := fmt.Sprintf("host-%d.example.com", i)
		if !hostSet[want] {
			t.Fatalf("lost concurrent allow_host update %q in %v", want, cfg.AllowHosts)
		}
	}

	reg, err := state.Load()
	if err != nil {
		t.Fatalf("state.Load: %v", err)
	}
	for i := 0; i < workers; i++ {
		want := fmt.Sprintf("ws-%d", i)
		if _, ok := reg.Get(want); !ok {
			t.Fatalf("lost concurrent state update %q", want)
		}
	}
}
