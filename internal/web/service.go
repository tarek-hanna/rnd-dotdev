package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"dotdev/internal/config"
	"dotdev/internal/dockerfile"
	"dotdev/internal/lockfile"
	"dotdev/internal/openshell"
	"dotdev/internal/state"
)

var (
	// ErrNotFound indicates the requested workspace or resource does not exist.
	ErrNotFound = errors.New("not found")
	// ErrInvalidInput indicates a client-supplied parameter failed validation.
	ErrInvalidInput = errors.New("invalid input")
	// ErrConflict indicates a state conflict preventing the requested operation.
	ErrConflict = errors.New("conflict")

	validWorkspaceNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	validLogSinceRe      = regexp.MustCompile(`^[0-9]+(s|m|h|d)$`)
)

const (
	macOSVSCodeBin = "/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code"
	macOSZedBin    = "/Applications/Zed.app/Contents/MacOS/cli"
)

// Service abstracts all dotdev host operations behind an interface for testing.
type Service interface {
	Doctor(ctx context.Context) ([]DoctorCheckItem, bool, error)
	ListWorkspaces(ctx context.Context) ([]WorkspaceSummary, error)
	GetWorkspace(ctx context.Context, name string) (*WorkspaceDetail, error)
	StartWorkspace(ctx context.Context, name string, logOut io.Writer) error
	StopWorkspace(ctx context.Context, name string) error
	StopAllWorkspaces(ctx context.Context) (*StopAllResult, error)
	RestartWorkspace(ctx context.Context, name string) error
	RebuildWorkspace(ctx context.Context, name string, logOut io.Writer) error
	OpenEditor(ctx context.Context, name, target string) error
	ListPorts(ctx context.Context, name string) ([]PortItem, error)
	ExposePorts(ctx context.Context, name string, ports []string) ([]PortItem, error)
	StopPort(ctx context.Context, name string, hostPort int) error
	StopAllPorts(ctx context.Context, name string) error
	StreamLogs(ctx context.Context, opts LogsStreamOptions, stdout, stderr io.Writer) error
	GetProfile(ctx context.Context) (*ProfileResponse, error)
	UpdateGitIdentity(ctx context.Context, username, email string) (*ProfileResponse, error)
	GetSettings(ctx context.Context) (*SettingsResponse, error)
	UpdateSettings(ctx context.Context, req UpdateSettingsRequest) (*SettingsResponse, error)
	AddAllowHost(ctx context.Context, host string) (*SettingsResponse, error)
	RemoveAllowHost(ctx context.Context, host string) (*SettingsResponse, error)
}

// ValidateWorkspaceName checks that name is a safe, valid dotdev workspace identifier.
func ValidateWorkspaceName(name string) error {
	s := strings.TrimSpace(name)
	if s == "" || strings.Contains(s, "..") || strings.ContainsAny(s, `/\`) || !validWorkspaceNameRe.MatchString(s) {
		return fmt.Errorf("%w: invalid workspace name %q", ErrInvalidInput, name)
	}
	return nil
}

// ValidateEditorTarget restricts host editor launches to supported targets only.
func ValidateEditorTarget(target string) error {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "vscode", "zed":
		return nil
	default:
		return fmt.Errorf("%w: unsupported editor target %q (supported: vscode, zed)", ErrInvalidInput, target)
	}
}

// ValidateLogsOptions validates user-supplied log stream query parameters.
func ValidateLogsOptions(opts LogsStreamOptions) error {
	if err := ValidateWorkspaceName(opts.Workspace); err != nil {
		return err
	}
	if opts.Lines < 0 || opts.Lines > 10000 {
		return fmt.Errorf("%w: lines must be between 0 and 10000", ErrInvalidInput)
	}
	switch strings.ToLower(strings.TrimSpace(opts.Source)) {
	case "", "all", "gateway", "sandbox":
	default:
		return fmt.Errorf("%w: invalid source %q (expected gateway, sandbox, or all)", ErrInvalidInput, opts.Source)
	}
	switch strings.ToLower(strings.TrimSpace(opts.Level)) {
	case "", "error", "warn", "info", "debug", "trace":
	default:
		return fmt.Errorf("%w: invalid level %q (expected error, warn, info, debug, or trace)", ErrInvalidInput, opts.Level)
	}
	if s := strings.TrimSpace(opts.Since); s != "" && !validLogSinceRe.MatchString(s) {
		return fmt.Errorf("%w: invalid since duration %q (expected e.g. 30s, 5m, 1h)", ErrInvalidInput, opts.Since)
	}
	return nil
}

func detectHostEditors() bool {
	if _, err := findEditorBinary("code", ""); err == nil {
		return true
	}
	if _, err := findEditorBinary("zed", ""); err == nil {
		return true
	}
	return false
}

// sandboxLifecycleHooker is optionally implemented by Service instances (such as
// DefaultService) so the HTTP server can close live workspace agent sessions
// only after preflight checks succeed and immediately before the sandbox is
// stopped, deleted, or recreated.
type sandboxLifecycleHooker interface {
	SetBeforeSandboxReplace(fn func(workspace string))
}

// DefaultService implements Service by delegating to internal/openshell,
// internal/config, internal/state, internal/dockerfile, and internal/lockfile.
type DefaultService struct {
	mu                   sync.Mutex
	policyMu             sync.Mutex
	wsOpsMu              sync.Mutex
	wsOps                map[string]struct{}
	beforeSandboxReplace func(workspace string)
}

// NewDefaultService constructs a DefaultService backed by the local host state.
func NewDefaultService() *DefaultService {
	return &DefaultService{
		wsOps: make(map[string]struct{}),
	}
}

// SetBeforeSandboxReplace registers a callback invoked immediately before a
// workspace sandbox is stopped, deleted, or recreated, after preflight checks
// succeed.
func (s *DefaultService) SetBeforeSandboxReplace(fn func(workspace string)) {
	s.mu.Lock()
	s.beforeSandboxReplace = fn
	s.mu.Unlock()
}

func (s *DefaultService) notifyBeforeSandboxReplace(workspace string) {
	s.mu.Lock()
	fn := s.beforeSandboxReplace
	s.mu.Unlock()
	if fn != nil {
		fn(workspace)
	}
}

func (s *DefaultService) acquireWorkspaceOp(name string) (func(), error) {
	key := strings.TrimSpace(name)
	s.wsOpsMu.Lock()
	defer s.wsOpsMu.Unlock()

	if s.wsOps == nil {
		s.wsOps = make(map[string]struct{})
	}
	if _, busy := s.wsOps[key]; busy {
		return nil, fmt.Errorf("%w: operation already in progress for workspace %q", ErrConflict, key)
	}
	s.wsOps[key] = struct{}{}

	var once sync.Once
	release := func() {
		once.Do(func() {
			s.wsOpsMu.Lock()
			delete(s.wsOps, key)
			s.wsOpsMu.Unlock()
		})
	}
	return release, nil
}

// mutateGlobalConfig serializes read-modify-write updates against global
// openshell config.json so concurrent or long-running operations never clobber
// intervening edits.
func (s *DefaultService) mutateGlobalConfig(fn func(*openshell.Config) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	cfg, err := openshell.LoadConfig()
	if err != nil {
		return fmt.Errorf("load global config: %w", err)
	}
	if err := fn(cfg); err != nil {
		return err
	}
	return cfg.Save()
}

// mutateState serializes read-modify-write updates against ~/.config/dotdev/state.json.
func (s *DefaultService) mutateState(fn func(*state.Registry) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	reg, err := state.Load()
	if err != nil {
		return fmt.Errorf("load workspace registry: %w", err)
	}
	if err := fn(reg); err != nil {
		return err
	}
	return reg.Save()
}

type resolvedWS struct {
	name    string
	rootDir string
	entry   *state.Entry
	projCfg *config.Config
	globCfg *openshell.Config
	wsCfg   *openshell.Config
	client  *openshell.Client
}

func (s *DefaultService) resolveWorkspace(name string) (*resolvedWS, error) {
	if err := ValidateWorkspaceName(name); err != nil {
		return nil, err
	}
	globCfg, err := openshell.LoadConfig()
	if err != nil {
		return nil, fmt.Errorf("load global config: %w", err)
	}
	reg, err := state.Load()
	if err != nil {
		return nil, fmt.Errorf("load state registry: %w", err)
	}
	entry, ok := reg.Get(name)
	if !ok {
		return nil, fmt.Errorf("%w: workspace %q", ErrNotFound, name)
	}

	projCfg := config.DefaultConfig()
	if entry.Path != "" {
		loaded, cfgErr := config.LoadConfig(entry.Path)
		if cfgErr != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidInput, cfgErr)
		}
		projCfg = loaded
	}

	normHosts := make([]string, 0, len(projCfg.Network.AllowHosts))
	for _, h := range projCfg.Network.AllowHosts {
		norm, normErr := openshell.NormalizeHost(h)
		if normErr != nil {
			return nil, fmt.Errorf("%w: invalid host in %s network.allow_hosts: %v", ErrInvalidInput, config.ConfigFileName, normErr)
		}
		normHosts = append(normHosts, norm)
	}

	wsCfg := globCfg.ForWorkspace(
		name,
		effectiveImage(name, projCfg, globCfg),
		normHosts,
		projCfg.Network.AllowRegistries,
		projCfg.Network.Binaries,
	)

	wsCreds := make(map[string]openshell.CredMeta)
	if len(projCfg.Creds.Global) > 0 || len(projCfg.Creds.Workspace) > 0 {
		for _, k := range projCfg.Creds.Global {
			if meta, exists := globCfg.Creds[k]; exists {
				wsCreds[k] = meta
			}
		}
		wsSaved, _ := openshell.LoadWorkspaceCreds(name)
		for _, k := range projCfg.Creds.Workspace {
			pName, _ := openshell.ProviderNameFor(k, name)
			if meta, exists := wsSaved[k]; exists {
				wsCreds[pName] = meta
			} else {
				wsCreds[pName] = openshell.CredMeta{Name: k}
			}
		}
	} else {
		for k, meta := range globCfg.Creds {
			wsCreds[k] = meta
		}
	}
	wsCfg.Creds = wsCreds

	return &resolvedWS{
		name:    name,
		rootDir: entry.Path,
		entry:   entry,
		projCfg: projCfg,
		globCfg: globCfg,
		wsCfg:   wsCfg,
		client:  openshell.NewClient(wsCfg),
	}, nil
}

func (s *DefaultService) Doctor(ctx context.Context) ([]DoctorCheckItem, bool, error) {
	cfg, err := openshell.LoadConfig()
	if err != nil {
		return nil, false, err
	}
	raw := openshell.NewClient(cfg).RunDoctorChecks(ctx)
	items := make([]DoctorCheckItem, 0, len(raw))
	allOK := true
	for _, ch := range raw {
		if !ch.OK {
			allOK = false
		}
		items = append(items, DoctorCheckItem{
			Name:   ch.Name,
			OK:     ch.OK,
			Detail: ch.Detail,
		})
	}
	return items, allOK, nil
}

func (s *DefaultService) ListWorkspaces(ctx context.Context) ([]WorkspaceSummary, error) {
	reg, err := state.Load()
	if err != nil {
		return nil, err
	}
	globCfg, err := openshell.LoadConfig()
	if err != nil {
		return nil, err
	}
	client := openshell.NewClient(globCfg)
	entries := reg.List()
	out := make([]WorkspaceSummary, 0, len(entries))
	for _, e := range entries {
		sbName := openshell.SandboxNameFor(e.Name)
		status := e.Status
		if st, inspectErr := client.InspectSandbox(ctx, sbName); inspectErr == nil {
			status = st.Status
		}
		out = append(out, WorkspaceSummary{
			Name:           e.Name,
			Status:         status,
			Sandbox:        sbName,
			Image:          e.Image,
			Path:           e.Path,
			ProjectsVolume: openshell.ProjectsVolumeFor(e.Name),
			ConfigVolume:   openshell.ConfigVolumeFor(e.Name),
			Ports:          workspacePortItems(globCfg, e.Name),
			Remotes:        workspaceRemoteItems(globCfg, e.Name),
		})
	}
	return out, nil
}

func (s *DefaultService) GetWorkspace(ctx context.Context, name string) (*WorkspaceDetail, error) {
	ws, err := s.resolveWorkspace(name)
	if err != nil {
		return nil, err
	}

	status := ws.entry.Status
	if st, inspectErr := ws.client.InspectSandbox(ctx, ws.wsCfg.SandboxName); inspectErr == nil {
		status = st.Status
	}

	detail := &WorkspaceDetail{
		WorkspaceSummary: WorkspaceSummary{
			Name:           ws.name,
			Status:         status,
			Sandbox:        ws.wsCfg.SandboxName,
			Image:          ws.wsCfg.Image,
			Path:           ws.rootDir,
			ProjectsVolume: ws.wsCfg.ProjectsVolume,
			ConfigVolume:   ws.wsCfg.ConfigVolume,
			Ports:          workspacePortItems(ws.globCfg, ws.name),
			Remotes:        workspaceRemoteItems(ws.globCfg, ws.name),
		},
		Packages:            nonNilStrings(ws.projCfg.Packages),
		ExtraBinaries:       nonNilStrings(ws.projCfg.Network.Binaries),
		DeclaredPorts:       nonNilStrings(ws.projCfg.Network.Ports),
		AllowRegistries:     ws.wsCfg.AllowRegistries,
		WorkspaceAllowHosts: nonNilStrings(ws.projCfg.Network.AllowHosts),
		EffectiveAllowHosts: nonNilStrings(ws.wsCfg.EffectiveAllowHosts()),
		EffectiveBinaries:   effectiveBinaries(ws.projCfg.Network.Binaries),
		Creds:               collectWorkspaceCredItems(ws),
		Signing:             &SigningInfo{},
	}

	if ghCfg, _, ghErr := openshell.ResolveEffectiveGHConfig(ws.name); ghErr == nil && ghCfg != nil {
		detail.Signing = &SigningInfo{
			Username:   ghCfg.Username,
			Email:      ghCfg.Email,
			Alias:      ghCfg.Alias,
			PubKey:     ghCfg.PubKey,
			Configured: ghCfg.HasSigningKey(),
		}
	}

	return detail, nil
}

func (s *DefaultService) StartWorkspace(ctx context.Context, name string, logOut io.Writer) error {
	if logOut == nil {
		logOut = io.Discard
	}
	if err := ValidateWorkspaceName(name); err != nil {
		return err
	}
	release, err := s.acquireWorkspaceOp(name)
	if err != nil {
		return err
	}
	defer release()

	ws, err := s.resolveWorkspace(name)
	if err != nil {
		return err
	}
	fmt.Fprintf(logOut, "Ensuring OpenShell gateway is running...\n")
	if err := ws.client.GatewayUp(ctx); err != nil {
		return err
	}
	fmt.Fprintf(logOut, "Generating and linting network policy for %s...\n", ws.name)
	policyPath, err := openshell.WriteWorkspacePolicy(ws.wsCfg)
	if err != nil {
		return err
	}
	if err := ws.client.LintPolicy(ctx, policyPath); err != nil {
		return err
	}
	st, err := ws.client.InspectSandbox(ctx, ws.wsCfg.SandboxName)
	if err != nil {
		return fmt.Errorf("inspect sandbox %q: %w", ws.wsCfg.SandboxName, err)
	}
	if st.Exists {
		if !isSandboxRunning(st.Status) {
			fmt.Fprintf(logOut, "Starting existing sandbox %s...\n", ws.wsCfg.SandboxName)
			if err := ws.client.StartSandbox(ctx); err != nil {
				return err
			}
		} else {
			fmt.Fprintf(logOut, "Sandbox %s is already running.\n", ws.wsCfg.SandboxName)
		}
	} else {
		if err := ensureWorkspaceImage(ctx, ws, logOut); err != nil {
			return err
		}
		fmt.Fprintf(logOut, "Creating sandbox %s from %s...\n", ws.wsCfg.SandboxName, ws.wsCfg.Image)
		if err := ws.client.CreateSandbox(ctx); err != nil {
			return err
		}
	}

	_ = s.mutateState(func(reg *state.Registry) error {
		return reg.Upsert(state.Entry{
			Name:        ws.name,
			ContainerID: ws.wsCfg.SandboxName,
			Path:        ws.rootDir,
			Status:      state.StatusRunning,
			Image:       ws.wsCfg.Image,
		})
	})
	if ws.rootDir != "" {
		_ = lockfile.Write(ws.rootDir, ws.name)
	}
	if err := s.startDeclaredPorts(ctx, ws, logOut); err != nil {
		return err
	}
	fmt.Fprintf(logOut, "Workspace %q is running.\n", ws.name)
	return nil
}

func (s *DefaultService) StopWorkspace(ctx context.Context, name string) error {
	if err := ValidateWorkspaceName(name); err != nil {
		return err
	}
	release, err := s.acquireWorkspaceOp(name)
	if err != nil {
		return err
	}
	defer release()

	ws, err := s.resolveWorkspace(name)
	if err != nil {
		return err
	}
	s.notifyBeforeSandboxReplace(ws.name)
	if err := ws.client.StopSandbox(ctx); err != nil {
		return err
	}
	if err := s.stopAllWorkspaceForwards(ctx, ws.name); err != nil {
		return err
	}
	_ = s.mutateState(func(reg *state.Registry) error {
		if e, ok := reg.Get(ws.name); ok {
			e.Status = state.StatusStopped
			return reg.Upsert(*e)
		}
		return nil
	})
	return nil
}

func (s *DefaultService) StopAllWorkspaces(ctx context.Context) (*StopAllResult, error) {
	globCfg, err := openshell.LoadConfig()
	if err != nil {
		return nil, fmt.Errorf("load global config: %w", err)
	}
	reg, err := state.Load()
	if err != nil {
		return nil, fmt.Errorf("load workspace registry: %w", err)
	}

	res := &StopAllResult{
		Stopped: []string{},
		Skipped: []string{},
	}

	for _, e := range reg.List() {
		release, busyErr := s.acquireWorkspaceOp(e.Name)
		if busyErr != nil {
			res.Skipped = append(res.Skipped, e.Name)
			res.Errors = append(res.Errors, fmt.Sprintf("skip %s: operation in progress", e.Name))
			continue
		}
		func() {
			defer release()
			wsCfg := globCfg.ForWorkspace(e.Name, e.Image, nil, false, nil)
			client := openshell.NewClient(wsCfg)
			st, inspectErr := client.InspectSandbox(ctx, wsCfg.SandboxName)
			if inspectErr != nil {
				res.Skipped = append(res.Skipped, e.Name)
				res.Errors = append(res.Errors, fmt.Sprintf("inspect %s: %v", e.Name, inspectErr))
				return
			}
			if !st.Exists || !isSandboxRunning(st.Status) {
				res.Skipped = append(res.Skipped, e.Name)
				return
			}
			s.notifyBeforeSandboxReplace(e.Name)
			if stopErr := client.StopSandbox(ctx); stopErr != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("stop %s: %v", e.Name, stopErr))
				return
			}
			if fwdErr := s.stopAllWorkspaceForwards(ctx, e.Name); fwdErr != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("stop forwards %s: %v", e.Name, fwdErr))
			}
			wsName := e.Name
			if stateErr := s.mutateState(func(freshReg *state.Registry) error {
				if entry, ok := freshReg.Get(wsName); ok {
					entry.Status = state.StatusStopped
					return freshReg.Upsert(*entry)
				}
				return nil
			}); stateErr != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("update state %s: %v", e.Name, stateErr))
			}
			res.Stopped = append(res.Stopped, e.Name)
		}()
	}

	return res, nil
}

func (s *DefaultService) RestartWorkspace(ctx context.Context, name string) error {
	if err := ValidateWorkspaceName(name); err != nil {
		return err
	}
	release, err := s.acquireWorkspaceOp(name)
	if err != nil {
		return err
	}
	defer release()

	ws, err := s.resolveWorkspace(name)
	if err != nil {
		return err
	}
	s.notifyBeforeSandboxReplace(ws.name)
	if err := ws.client.StopSandbox(ctx); err != nil {
		lower := strings.ToLower(err.Error())
		if !strings.Contains(lower, "stopped") && !strings.Contains(lower, "not found") && !strings.Contains(lower, "does not exist") {
			return err
		}
	}
	if err := ws.client.StartSandbox(ctx); err != nil {
		return err
	}
	_ = s.mutateState(func(reg *state.Registry) error {
		if e, ok := reg.Get(ws.name); ok {
			e.Status = state.StatusRunning
			return reg.Upsert(*e)
		}
		return nil
	})
	return nil
}

func (s *DefaultService) RebuildWorkspace(ctx context.Context, name string, logOut io.Writer) error {
	if logOut == nil {
		logOut = io.Discard
	}
	if err := ValidateWorkspaceName(name); err != nil {
		return err
	}
	release, err := s.acquireWorkspaceOp(name)
	if err != nil {
		return err
	}
	defer release()

	ws, err := s.resolveWorkspace(name)
	if err != nil {
		return err
	}
	fmt.Fprintf(logOut, "Ensuring OpenShell gateway is running...\n")
	if err := ws.client.GatewayUp(ctx); err != nil {
		return err
	}
	if err := ensureWorkspaceImage(ctx, ws, logOut); err != nil {
		return err
	}
	fmt.Fprintf(logOut, "Generating and linting network policy for %s...\n", ws.name)
	policyPath, err := openshell.WriteWorkspacePolicy(ws.wsCfg)
	if err != nil {
		return err
	}
	if err := ws.client.LintPolicy(ctx, policyPath); err != nil {
		return err
	}
	st, err := ws.client.InspectSandbox(ctx, ws.wsCfg.SandboxName)
	if err != nil {
		return fmt.Errorf("inspect sandbox %q: %w", ws.wsCfg.SandboxName, err)
	}
	s.notifyBeforeSandboxReplace(ws.name)
	if st.Exists {
		fmt.Fprintf(logOut, "Recreating sandbox %s (preserving persistent volumes)...\n", ws.wsCfg.SandboxName)
		if err := ws.client.DeleteSandbox(ctx, false); err != nil {
			return err
		}
	}
	fmt.Fprintf(logOut, "Creating sandbox %s from %s...\n", ws.wsCfg.SandboxName, ws.wsCfg.Image)
	if err := ws.client.CreateSandbox(ctx); err != nil {
		return err
	}
	_ = s.mutateState(func(reg *state.Registry) error {
		return reg.Upsert(state.Entry{
			Name:        ws.name,
			ContainerID: ws.wsCfg.SandboxName,
			Path:        ws.rootDir,
			Status:      state.StatusRunning,
			Image:       ws.wsCfg.Image,
		})
	})
	if err := s.startDeclaredPorts(ctx, ws, logOut); err != nil {
		return err
	}
	fmt.Fprintf(logOut, "Rebuilt workspace %q (%s) successfully.\n", ws.name, ws.wsCfg.SandboxName)
	return nil
}

func (s *DefaultService) OpenEditor(ctx context.Context, name, target string) error {
	if err := ValidateEditorTarget(target); err != nil {
		return err
	}
	ws, err := s.resolveWorkspace(name)
	if err != nil {
		return err
	}
	if err := ws.client.GatewayUp(ctx); err != nil {
		return err
	}
	st, err := ws.client.InspectSandbox(ctx, ws.wsCfg.SandboxName)
	if err != nil {
		return fmt.Errorf("inspect sandbox %q: %w", ws.wsCfg.SandboxName, err)
	}
	if !st.Exists {
		return fmt.Errorf("%w: workspace %q sandbox %q does not exist; start it first", ErrConflict, ws.name, ws.wsCfg.SandboxName)
	}
	if !isSandboxRunning(st.Status) {
		if err := ws.client.StartSandbox(ctx); err != nil {
			return err
		}
	}

	sshBlock, err := ws.client.SSHConfig(ctx)
	if err != nil {
		return err
	}
	hostAlias, err := openshell.ParseSSHHostAlias(sshBlock)
	if err != nil {
		return err
	}
	managedPath, err := openshell.ManagedSSHConfigPath()
	if err != nil {
		return err
	}
	if err := openshell.UpsertSSHConfigBlock(managedPath, ws.name, sshBlock); err != nil {
		return err
	}
	userSSHPath, err := openshell.UserSSHConfigPath()
	if err != nil {
		return err
	}
	if _, err := openshell.EnsureSSHInclude(userSSHPath, managedPath); err != nil {
		return err
	}

	remotePath := openshell.DefaultProjectsDir
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "vscode":
		codeBin, err := findEditorBinary("code", "VS Code CLI (`code`) not found on host")
		if err != nil {
			return err
		}
		uri := (&url.URL{
			Scheme: "vscode-remote",
			Host:   "ssh-remote+" + hostAlias,
			Path:   remotePath,
		}).String()
		// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
		cmd := exec.CommandContext(ctx, codeBin, "--folder-uri", uri)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("launch VS Code: %w: %s", err, strings.TrimSpace(string(out)))
		}
	case "zed":
		zedBin, err := findEditorBinary("zed", "Zed CLI (`zed`) not found on host")
		if err != nil {
			return err
		}
		uri := (&url.URL{
			Scheme: "ssh",
			Host:   hostAlias,
			Path:   remotePath,
		}).String()
		// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
		cmd := exec.CommandContext(ctx, zedBin, uri)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("launch Zed: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func (s *DefaultService) ListPorts(_ context.Context, name string) ([]PortItem, error) {
	ws, err := s.resolveWorkspace(name)
	if err != nil {
		return nil, err
	}
	return workspacePortItems(ws.globCfg, ws.name), nil
}

func (s *DefaultService) ExposePorts(ctx context.Context, name string, ports []string) ([]PortItem, error) {
	if len(ports) == 0 {
		return nil, fmt.Errorf("%w: at least one port is required", ErrInvalidInput)
	}
	mappings, err := openshell.ParsePortMappings(ports)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	ws, err := s.resolveWorkspace(name)
	if err != nil {
		return nil, err
	}
	if err := ws.client.GatewayUp(ctx); err != nil {
		return nil, err
	}
	st, err := ws.client.InspectSandbox(ctx, ws.wsCfg.SandboxName)
	if err != nil {
		return nil, fmt.Errorf("inspect sandbox %q: %w", ws.wsCfg.SandboxName, err)
	}
	if !st.Exists || st.Status == "missing" {
		return nil, fmt.Errorf("%w: sandbox %q does not exist; start workspace first", ErrConflict, ws.wsCfg.SandboxName)
	}
	if !isSandboxRunning(st.Status) {
		if err := ws.client.StartSandbox(ctx); err != nil {
			return nil, err
		}
	}
	var latest []PortItem
	for _, m := range mappings {
		if err := ws.client.StartForwardMapping(ctx, m); err != nil {
			return nil, err
		}
		mapping := m
		if err := s.mutateGlobalConfig(func(cfg *openshell.Config) error {
			if cfg.Forwards == nil {
				cfg.Forwards = make(map[string]openshell.ForwardEntry)
			}
			cfg.Forwards[forwardKeyFor(ws.name, mapping.HostPort)] = openshell.ForwardEntry{
				HostPort:    mapping.HostPort,
				SandboxPort: mapping.SandboxPort,
				Source:      "ad-hoc",
				UpdatedAt:   time.Now().UTC(),
			}
			latest = workspacePortItems(cfg, ws.name)
			return nil
		}); err != nil {
			return nil, fmt.Errorf("save port forward %s: %w", m.String(), err)
		}
	}
	return latest, nil
}

func (s *DefaultService) StopPort(ctx context.Context, name string, hostPort int) error {
	if hostPort < 1 || hostPort > 65535 {
		return fmt.Errorf("%w: invalid port %d", ErrInvalidInput, hostPort)
	}
	ws, err := s.resolveWorkspace(name)
	if err != nil {
		return err
	}
	if err := ws.client.StopForward(ctx, hostPort); err != nil {
		return err
	}
	if err := s.mutateGlobalConfig(func(cfg *openshell.Config) error {
		if cfg.Forwards != nil {
			delete(cfg.Forwards, forwardKeyFor(ws.name, hostPort))
		}
		return nil
	}); err != nil {
		return fmt.Errorf("save config after stopping port %d: %w", hostPort, err)
	}
	return nil
}

func (s *DefaultService) StopAllPorts(ctx context.Context, name string) error {
	ws, err := s.resolveWorkspace(name)
	if err != nil {
		return err
	}
	return s.stopAllWorkspaceForwards(ctx, ws.name)
}

func (s *DefaultService) StreamLogs(ctx context.Context, opts LogsStreamOptions, stdout, stderr io.Writer) error {
	if err := ValidateLogsOptions(opts); err != nil {
		return err
	}
	ws, err := s.resolveWorkspace(opts.Workspace)
	if err != nil {
		return err
	}
	return ws.client.Logs(ctx, openshell.LogsOptions{
		Lines:  opts.Lines,
		Tail:   true,
		Since:  opts.Since,
		Source: opts.Source,
		Level:  opts.Level,
	}, stdout, stderr)
}

func (s *DefaultService) GetProfile(ctx context.Context) (*ProfileResponse, error) {
	dir, err := openshell.GHConfigDir("")
	if err != nil {
		return nil, err
	}
	cfg, err := openshell.LoadGHConfig(dir)
	if err != nil {
		return nil, err
	}
	username, email := openshell.ResolveGitIdentity(ctx, "", "", cfg)
	return &ProfileResponse{
		Username:      username,
		Email:         email,
		Alias:         cfg.Alias,
		PubKey:        cfg.PubKey,
		HasSigningKey: cfg.HasSigningKey(),
	}, nil
}

func (s *DefaultService) UpdateGitIdentity(ctx context.Context, username, email string) (*ProfileResponse, error) {
	u := strings.TrimSpace(username)
	e := strings.TrimSpace(email)
	if u == "" && e == "" {
		return nil, fmt.Errorf("%w: username or email is required", ErrInvalidInput)
	}
	if strings.ContainsAny(u, "\r\n") || strings.ContainsAny(e, "\r\n") {
		return nil, fmt.Errorf("%w: username and email must be single-line values", ErrInvalidInput)
	}

	dir, err := openshell.GHConfigDir("")
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	cfg, err := openshell.LoadGHConfig(dir)
	if err == nil {
		if u != "" {
			cfg.Username = u
		}
		if e != "" {
			cfg.Email = e
		}
		err = openshell.SaveGHConfig(dir, cfg)
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}

	// Best-effort sync to running tracked workspaces, recording per-workspace warnings.
	var warnings []string
	if reg, regErr := state.Load(); regErr != nil {
		warnings = append(warnings, fmt.Sprintf("load workspace registry for git config sync: %v", regErr))
	} else {
		for _, entry := range reg.List() {
			ws, wsErr := s.resolveWorkspace(entry.Name)
			if wsErr != nil {
				warnings = append(warnings, fmt.Sprintf("workspace %s: %v", entry.Name, wsErr))
				continue
			}
			st, inspectErr := ws.client.InspectSandbox(ctx, ws.wsCfg.SandboxName)
			if inspectErr != nil {
				warnings = append(warnings, fmt.Sprintf("workspace %s: inspect sandbox: %v", entry.Name, inspectErr))
				continue
			}
			if !st.Exists || !isSandboxRunning(st.Status) {
				continue
			}
			if syncErr := ws.client.SyncGHConfig(ctx); syncErr != nil {
				warnings = append(warnings, fmt.Sprintf("workspace %s: sync git config: %v", entry.Name, syncErr))
			}
		}
	}

	prof, err := s.GetProfile(ctx)
	if err != nil {
		return nil, err
	}
	prof.Warnings = warnings
	return prof, nil
}

func (s *DefaultService) GetSettings(_ context.Context) (*SettingsResponse, error) {
	cfg, err := openshell.LoadConfig()
	if err != nil {
		return nil, err
	}
	return buildSettingsResponse(cfg), nil
}

func (s *DefaultService) UpdateSettings(ctx context.Context, req UpdateSettingsRequest) (*SettingsResponse, error) {
	if req.Image == nil && req.AllowRegistries == nil {
		return nil, fmt.Errorf("%w: image or allowRegistries must be provided", ErrInvalidInput)
	}
	s.policyMu.Lock()
	defer s.policyMu.Unlock()

	var (
		policyChanged bool
		resp          *SettingsResponse
	)
	if err := s.mutateGlobalConfig(func(cfg *openshell.Config) error {
		if req.Image != nil {
			if err := cfg.SetValue("image", *req.Image); err != nil {
				return fmt.Errorf("%w: %v", ErrInvalidInput, err)
			}
		}
		if req.AllowRegistries != nil {
			if cfg.AllowRegistries != *req.AllowRegistries {
				policyChanged = true
			}
			cfg.AllowRegistries = *req.AllowRegistries
		}
		if err := openshell.WriteBootstrapFiles(cfg); err != nil {
			return err
		}
		resp = buildSettingsResponse(cfg)
		return nil
	}); err != nil {
		return nil, err
	}
	if policyChanged {
		resp.Warnings = s.applyPolicyLiveBestEffort(ctx)
	}
	return resp, nil
}

func (s *DefaultService) AddAllowHost(ctx context.Context, host string) (*SettingsResponse, error) {
	s.policyMu.Lock()
	defer s.policyMu.Unlock()

	var resp *SettingsResponse
	if err := s.mutateGlobalConfig(func(cfg *openshell.Config) error {
		added, _, err := cfg.AddAllowHost(host)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		if added {
			if err := openshell.WriteBootstrapFiles(cfg); err != nil {
				return err
			}
		}
		resp = buildSettingsResponse(cfg)
		return nil
	}); err != nil {
		return nil, err
	}
	resp.Warnings = s.applyPolicyLiveBestEffort(ctx)
	return resp, nil
}

func (s *DefaultService) RemoveAllowHost(ctx context.Context, host string) (*SettingsResponse, error) {
	s.policyMu.Lock()
	defer s.policyMu.Unlock()

	var resp *SettingsResponse
	if err := s.mutateGlobalConfig(func(cfg *openshell.Config) error {
		removed, _, err := cfg.RemoveAllowHost(host)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		if removed {
			if err := openshell.WriteBootstrapFiles(cfg); err != nil {
				return err
			}
		}
		resp = buildSettingsResponse(cfg)
		return nil
	}); err != nil {
		return nil, err
	}
	resp.Warnings = s.applyPolicyLiveBestEffort(ctx)
	return resp, nil
}

func (s *DefaultService) applyPolicyLiveBestEffort(ctx context.Context) []string {
	reg, err := state.Load()
	if err != nil {
		return []string{fmt.Sprintf("load workspace registry: %v", err)}
	}
	var warnings []string
	for _, entry := range reg.List() {
		ws, wsErr := s.resolveWorkspace(entry.Name)
		if wsErr != nil {
			warnings = append(warnings, fmt.Sprintf("workspace %s: %v", entry.Name, wsErr))
			continue
		}
		policyPath, writeErr := openshell.WriteWorkspacePolicy(ws.wsCfg)
		if writeErr != nil {
			warnings = append(warnings, fmt.Sprintf("workspace %s: write policy: %v", entry.Name, writeErr))
			continue
		}
		if lintErr := ws.client.LintPolicy(ctx, policyPath); lintErr != nil {
			warnings = append(warnings, fmt.Sprintf("workspace %s: lint policy: %v", entry.Name, lintErr))
			continue
		}
		st, inspectErr := ws.client.InspectSandbox(ctx, ws.wsCfg.SandboxName)
		if inspectErr != nil {
			warnings = append(warnings, fmt.Sprintf("workspace %s: inspect sandbox: %v", entry.Name, inspectErr))
			continue
		}
		if !st.Exists || !isSandboxRunning(st.Status) {
			continue
		}
		if applyErr := ws.client.ApplyPolicy(ctx); applyErr != nil {
			warnings = append(warnings, fmt.Sprintf("workspace %s: apply policy: %v", entry.Name, applyErr))
		}
	}
	return warnings
}

func buildSettingsResponse(cfg *openshell.Config) *SettingsResponse {
	items := make([]AllowHostItem, 0, len(cfg.AllowHosts))
	for _, h := range cfg.AllowHosts {
		items = append(items, AllowHostItem{
			Host:      h,
			IsDefault: openshell.IsDefaultAllowHost(h),
		})
	}
	return &SettingsResponse{
		Image:           cfg.Image,
		AllowRegistries: cfg.AllowRegistries,
		AllowHosts:      items,
	}
}

func forwardKeyFor(workspace string, hostPort int) string {
	return fmt.Sprintf("%s:%d", strings.TrimSpace(workspace), hostPort)
}

func workspacePortItems(globCfg *openshell.Config, wsName string) []PortItem {
	items := []PortItem{}
	if globCfg == nil || len(globCfg.Forwards) == 0 {
		return items
	}
	prefix := strings.TrimSpace(wsName) + ":"
	for k, f := range globCfg.Forwards {
		if strings.HasPrefix(k, prefix) {
			items = append(items, PortItem{
				HostPort:    f.HostPort,
				SandboxPort: f.SandboxPort,
				Source:      f.Source,
				URL:         fmt.Sprintf("http://127.0.0.1:%d", f.HostPort),
			})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].HostPort < items[j].HostPort
	})
	return items
}

func workspaceRemoteItems(globCfg *openshell.Config, wsName string) []RemoteItem {
	items := []RemoteItem{}
	if globCfg == nil || len(globCfg.Remotes) == 0 {
		return items
	}
	prefix := strings.TrimSpace(wsName) + ":"
	for k, r := range globCfg.Remotes {
		if strings.HasPrefix(k, prefix) {
			items = append(items, RemoteItem{
				Name:      r.Name,
				Port:      r.Port,
				HTTPSPort: r.HTTPSPort,
				URL:       r.URL,
			})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Name < items[j].Name
	})
	return items
}

func collectWorkspaceCredItems(ws *resolvedWS) []CredItem {
	items := []CredItem{}
	if len(ws.projCfg.Creds.Global) > 0 || len(ws.projCfg.Creds.Workspace) > 0 {
		for _, k := range ws.projCfg.Creds.Global {
			if meta, ok := ws.globCfg.Creds[k]; ok {
				items = append(items, CredItem{
					Name:       k,
					Scope:      "global",
					AllowHosts: nonNilStrings(meta.AllowHosts),
				})
			}
		}
		wsSaved, _ := openshell.LoadWorkspaceCreds(ws.name)
		for _, k := range ws.projCfg.Creds.Workspace {
			var hosts []string
			if meta, ok := wsSaved[k]; ok {
				hosts = meta.AllowHosts
			}
			items = append(items, CredItem{
				Name:       k,
				Scope:      "workspace",
				AllowHosts: nonNilStrings(hosts),
			})
		}
	} else {
		keys := make([]string, 0, len(ws.globCfg.Creds))
		for k := range ws.globCfg.Creds {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			meta := ws.globCfg.Creds[k]
			items = append(items, CredItem{
				Name:       k,
				Scope:      "global",
				AllowHosts: nonNilStrings(meta.AllowHosts),
			})
		}
	}
	return items
}

func effectiveBaseImage(projCfg *config.Config, globCfg *openshell.Config) string {
	if strings.TrimSpace(projCfg.BaseImage) != "" {
		return strings.TrimSpace(projCfg.BaseImage)
	}
	if strings.TrimSpace(globCfg.Image) != "" {
		return strings.TrimSpace(globCfg.Image)
	}
	return openshell.DefaultImageTag
}

func effectiveImage(wsName string, projCfg *config.Config, globCfg *openshell.Config) string {
	if len(projCfg.Packages) > 0 {
		return "dotdev/" + wsName + ":latest"
	}
	return effectiveBaseImage(projCfg, globCfg)
}

func effectiveBinaries(extra []string) []string {
	defaults := openshell.DefaultBinaries()
	seen := make(map[string]struct{}, len(defaults)+len(extra))
	out := make([]string, 0, len(defaults)+len(extra))
	for _, b := range defaults {
		seen[b] = struct{}{}
		out = append(out, b)
	}
	for _, raw := range extra {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

func ensureWorkspaceImage(ctx context.Context, ws *resolvedWS, logOut io.Writer) error {
	base := effectiveBaseImage(ws.projCfg, ws.globCfg)
	ok, err := openshell.CheckDockerImage(ctx, base)
	if err != nil {
		return fmt.Errorf("check local agent image %q: %w", base, err)
	}
	if !ok {
		if openshell.IsRemoteImage(base) {
			fmt.Fprintf(logOut, "Pulling agent image %s...\n", base)
			if err := openshell.PullDockerImage(ctx, base, logOut); err != nil {
				return fmt.Errorf("pull agent image %q: %w", base, err)
			}
		} else {
			return fmt.Errorf("local agent image %q was not found; build it with `just openshell-build-image`", base)
		}
	}
	if len(ws.projCfg.Packages) == 0 {
		ws.wsCfg.Image = base
		return nil
	}
	tag := "dotdev/" + ws.name + ":latest"
	df, err := dockerfile.GenerateWorkspaceLayer(base, ws.projCfg.Packages)
	if err != nil {
		return err
	}
	fmt.Fprintf(logOut, "Building workspace image %s (layering %d package(s) on %s)...\n", tag, len(ws.projCfg.Packages), base)
	if err := openshell.BuildLayeredImage(ctx, tag, df); err != nil {
		return err
	}
	ws.wsCfg.Image = tag
	return nil
}

func (s *DefaultService) startDeclaredPorts(ctx context.Context, ws *resolvedWS, logOut io.Writer) error {
	if len(ws.projCfg.Network.Ports) == 0 {
		return nil
	}
	mappings, err := openshell.ParsePortMappings(ws.projCfg.Network.Ports)
	if err != nil {
		return fmt.Errorf("%w: invalid network.ports for workspace %q: %v", ErrInvalidInput, ws.name, err)
	}
	for _, m := range mappings {
		fmt.Fprintf(logOut, "Starting loopback forward 127.0.0.1:%d -> %d...\n", m.HostPort, m.SandboxPort)
		if err := ws.client.StartForwardMapping(ctx, m); err != nil {
			return fmt.Errorf("expose port %s for workspace %q: %w", m.String(), ws.name, err)
		}
		mapping := m
		if err := s.mutateGlobalConfig(func(cfg *openshell.Config) error {
			if cfg.Forwards == nil {
				cfg.Forwards = make(map[string]openshell.ForwardEntry)
			}
			cfg.Forwards[forwardKeyFor(ws.name, mapping.HostPort)] = openshell.ForwardEntry{
				HostPort:    mapping.HostPort,
				SandboxPort: mapping.SandboxPort,
				Source:      "config",
				UpdatedAt:   time.Now().UTC(),
			}
			return nil
		}); err != nil {
			return fmt.Errorf("save port forward %s: %w", m.String(), err)
		}
	}
	return nil
}

func (s *DefaultService) stopAllWorkspaceForwards(ctx context.Context, wsName string) error {
	s.mu.Lock()
	globCfg, err := openshell.LoadConfig()
	s.mu.Unlock()
	if err != nil {
		return fmt.Errorf("load global config: %w", err)
	}
	items := workspacePortItems(globCfg, wsName)
	if len(items) == 0 {
		return nil
	}
	wsCfg := globCfg.ForWorkspace(wsName, "", nil, false, nil)
	client := openshell.NewClient(wsCfg)
	var errs []error
	for _, p := range items {
		if err := client.StopForward(ctx, p.HostPort); err != nil {
			errs = append(errs, fmt.Errorf("stop port forward 127.0.0.1:%d: %w", p.HostPort, err))
			continue
		}
		port := p.HostPort
		if saveErr := s.mutateGlobalConfig(func(cfg *openshell.Config) error {
			if cfg.Forwards != nil {
				delete(cfg.Forwards, forwardKeyFor(wsName, port))
			}
			return nil
		}); saveErr != nil {
			errs = append(errs, fmt.Errorf("save after stopping port %d: %w", p.HostPort, saveErr))
		}
	}
	return errors.Join(errs...)
}

func editorFallbackPathsForOS(goos, name, home string) []string {
	switch goos {
	case "darwin":
		switch name {
		case "code":
			return []string{macOSVSCodeBin}
		case "zed":
			return []string{macOSZedBin}
		}
	case "linux":
		switch name {
		case "code":
			return []string{"/usr/bin/code", "/snap/bin/code"}
		case "zed":
			if strings.TrimSpace(home) != "" {
				return []string{filepath.Join(home, ".local", "bin", "zed")}
			}
		}
	}
	return nil
}

func findEditorBinary(name, installHint string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	for _, candidate := range editorFallbackPathsForOS(runtime.GOOS, name, home) {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%s", installHint)
}

func isSandboxRunning(status string) bool {
	s := strings.TrimSpace(status)
	return strings.EqualFold(s, "running") || strings.EqualFold(s, "ready")
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}
