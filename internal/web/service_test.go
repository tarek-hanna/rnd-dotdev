package web

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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

func TestDefaultServiceWorkspaceOperationGuard(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	// Fake openshell CLI that blocks when stopping dotdev-ws-a until releaseFile exists,
	// while allowing dotdev-ws-b to complete immediately.
	binDir := t.TempDir()
	startedFile := filepath.Join(t.TempDir(), "ws-a-started")
	releaseFile := filepath.Join(t.TempDir(), "ws-a-release")
	fakeOpenshell := filepath.Join(binDir, "openshell")
	script := `#!/bin/sh
cmd="$1"
sub="$2"
if [ "$cmd" = "sandbox" ] && [ "$sub" = "get" ]; then
  echo "Name: $3"
  echo "Status: running"
  exit 0
fi
if [ "$cmd" = "sandbox" ] && [ "$sub" = "stop" ]; then
  if [ "$3" = "dotdev-ws-a" ]; then
    touch "` + startedFile + `"
    while [ ! -f "` + releaseFile + `" ]; do
      sleep 0.02
    done
  fi
  exit 0
fi
exit 0
`
	if err := os.WriteFile(fakeOpenshell, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake openshell: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	reg, err := state.Load()
	if err != nil {
		t.Fatalf("state.Load: %v", err)
	}
	for _, name := range []string{"ws-a", "ws-b"} {
		dir := filepath.Join(tmpHome, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
		if err := reg.Upsert(state.Entry{
			Name:   name,
			Path:   dir,
			Status: state.StatusRunning,
			Image:  "dotdev/openshell-agent:latest",
		}); err != nil {
			t.Fatalf("reg.Upsert %s: %v", name, err)
		}
	}
	if err := reg.Save(); err != nil {
		t.Fatalf("reg.Save: %v", err)
	}

	svc := NewDefaultService()
	ctx := context.Background()

	wsADone := make(chan error, 1)
	go func() {
		wsADone <- svc.StopWorkspace(ctx, "ws-a")
	}()

	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(startedFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for ws-a StopWorkspace to enter fake openshell")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Overlapping operations on ws-a must fail fast with ErrConflict.
	if err := svc.StartWorkspace(ctx, "ws-a", nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("overlapping StartWorkspace(ws-a) = %v, want ErrConflict", err)
	}
	if err := svc.StopWorkspace(ctx, "ws-a"); !errors.Is(err, ErrConflict) {
		t.Fatalf("overlapping StopWorkspace(ws-a) = %v, want ErrConflict", err)
	}
	if err := svc.RestartWorkspace(ctx, "ws-a"); !errors.Is(err, ErrConflict) {
		t.Fatalf("overlapping RestartWorkspace(ws-a) = %v, want ErrConflict", err)
	}
	if err := svc.RebuildWorkspace(ctx, "ws-a", nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("overlapping RebuildWorkspace(ws-a) = %v, want ErrConflict", err)
	}

	// A different workspace (ws-b) can run concurrently without conflict.
	if err := svc.StopWorkspace(ctx, "ws-b"); err != nil {
		t.Fatalf("concurrent StopWorkspace(ws-b) failed: %v", err)
	}

	// StopAllWorkspaces skips busy ws-a cleanly with "operation in progress" while proceeding on ws-b.
	stopAllRes, err := svc.StopAllWorkspaces(ctx)
	if err != nil {
		t.Fatalf("StopAllWorkspaces failed: %v", err)
	}
	foundSkippedA := false
	for _, s := range stopAllRes.Skipped {
		if s == "ws-a" {
			foundSkippedA = true
		}
	}
	if !foundSkippedA {
		t.Fatalf("expected ws-a in StopAllWorkspaces.Skipped, got %+v", stopAllRes)
	}
	foundBusyReason := false
	for _, msg := range stopAllRes.Errors {
		if strings.Contains(msg, "ws-a") && strings.Contains(msg, "operation in progress") {
			foundBusyReason = true
		}
	}
	if !foundBusyReason {
		t.Fatalf("expected operation in progress reason for ws-a in StopAllWorkspaces.Errors, got %+v", stopAllRes)
	}
	foundStoppedB := false
	for _, s := range stopAllRes.Stopped {
		if s == "ws-b" {
			foundStoppedB = true
		}
	}
	if !foundStoppedB {
		t.Fatalf("expected ws-b in StopAllWorkspaces.Stopped, got %+v", stopAllRes)
	}

	// Release ws-a and verify lock is freed for subsequent operations.
	if err := os.WriteFile(releaseFile, []byte("go"), 0o644); err != nil {
		t.Fatalf("write releaseFile: %v", err)
	}
	select {
	case err := <-wsADone:
		if err != nil {
			t.Fatalf("ws-a StopWorkspace failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ws-a StopWorkspace to complete")
	}

	if err := svc.StopWorkspace(ctx, "ws-a"); err != nil {
		t.Fatalf("subsequent StopWorkspace(ws-a) after completion failed: %v", err)
	}
}

func TestDefaultServiceConcurrentUpdateGitIdentity(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	svc := NewDefaultService()
	ctx := context.Background()

	// Seed initial config so partial updates merge cleanly.
	if _, err := svc.UpdateGitIdentity(ctx, "Initial User", "initial@example.com"); err != nil {
		t.Fatalf("initial UpdateGitIdentity: %v", err)
	}

	const iterations = 15
	for i := 0; i < iterations; i++ {
		wantUser := fmt.Sprintf("User %d", i)
		wantEmail := fmt.Sprintf("user-%d@example.com", i)

		var wg sync.WaitGroup
		errCh := make(chan error, 2)
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := svc.UpdateGitIdentity(ctx, wantUser, ""); err != nil {
				errCh <- err
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := svc.UpdateGitIdentity(ctx, "", wantEmail); err != nil {
				errCh <- err
			}
		}()
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("iteration %d UpdateGitIdentity error: %v", i, err)
		}

		ghDir, err := openshell.GHConfigDir("")
		if err != nil {
			t.Fatalf("GHConfigDir: %v", err)
		}
		saved, err := openshell.LoadGHConfig(ghDir)
		if err != nil {
			t.Fatalf("LoadGHConfig: %v", err)
		}
		if saved.Username != wantUser || saved.Email != wantEmail {
			t.Fatalf("iteration %d lost partial update: got (%q, %q), want (%q, %q)",
				i, saved.Username, saved.Email, wantUser, wantEmail)
		}
	}
}

func TestDefaultServiceSerializedPolicyApplication(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	// Fake openshell CLI that copies the policy YAML on `policy set` so we can
	// verify the last applied policy matches the final config state.
	binDir := t.TempDir()
	appliedPolicyPath := filepath.Join(t.TempDir(), "last-applied-policy.yaml")
	fakeOpenshell := filepath.Join(binDir, "openshell")
	script := `#!/bin/sh
if [ "$1" = "sandbox" ] && [ "$2" = "get" ]; then
  echo "Name: $3"
  echo "Status: running"
  exit 0
fi
if [ "$1" = "policy" ] && [ "$2" = "set" ]; then
  shift 2
  while [ $# -gt 0 ]; do
    if [ "$1" = "--policy" ]; then
      cp "$2" "` + appliedPolicyPath + `"
      break
    fi
    shift
  done
  exit 0
fi
exit 0
`
	if err := os.WriteFile(fakeOpenshell, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake openshell: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	wsDir := filepath.Join(tmpHome, "ws-policy")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatalf("mkdir wsDir: %v", err)
	}
	reg, err := state.Load()
	if err != nil {
		t.Fatalf("state.Load: %v", err)
	}
	if err := reg.Upsert(state.Entry{
		Name:   "ws-policy",
		Path:   wsDir,
		Status: state.StatusRunning,
		Image:  "dotdev/openshell-agent:latest",
	}); err != nil {
		t.Fatalf("reg.Upsert: %v", err)
	}
	if err := reg.Save(); err != nil {
		t.Fatalf("reg.Save: %v", err)
	}

	svc := NewDefaultService()
	ctx := context.Background()

	const workers = 6
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.AddAllowHost(ctx, fmt.Sprintf("policy-%d.example.com", idx)); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("AddAllowHost failed: %v", err)
	}

	appliedBytes, err := os.ReadFile(appliedPolicyPath)
	if err != nil {
		t.Fatalf("read applied policy: %v", err)
	}
	applied := string(appliedBytes)
	for i := 0; i < workers; i++ {
		want := fmt.Sprintf("policy-%d.example.com", i)
		if !strings.Contains(applied, want) {
			t.Fatalf("last applied policy missing %q (stale snapshot applied out of order?):\n%s", want, applied)
		}
	}
}

func TestEditorFallbackPathsForOS(t *testing.T) {
	t.Parallel()

	home := "/home/tester"
	if got := editorFallbackPathsForOS("darwin", "code", home); len(got) != 1 || got[0] != macOSVSCodeBin {
		t.Fatalf("darwin code fallbacks = %v, want [%s]", got, macOSVSCodeBin)
	}
	if got := editorFallbackPathsForOS("darwin", "zed", home); len(got) != 1 || got[0] != macOSZedBin {
		t.Fatalf("darwin zed fallbacks = %v, want [%s]", got, macOSZedBin)
	}
	linuxCode := editorFallbackPathsForOS("linux", "code", home)
	if len(linuxCode) != 2 || linuxCode[0] != "/usr/bin/code" || linuxCode[1] != "/snap/bin/code" {
		t.Fatalf("linux code fallbacks = %v", linuxCode)
	}
	linuxZed := editorFallbackPathsForOS("linux", "zed", home)
	wantZed := filepath.Join(home, ".local", "bin", "zed")
	if len(linuxZed) != 1 || linuxZed[0] != wantZed {
		t.Fatalf("linux zed fallbacks = %v, want [%s]", linuxZed, wantZed)
	}
	if got := editorFallbackPathsForOS("windows", "code", home); len(got) != 0 {
		t.Fatalf("windows code fallbacks = %v, want empty", got)
	}
}
