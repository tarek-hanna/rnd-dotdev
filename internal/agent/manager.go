package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dotdev/internal/openshell"
)

const (
	// DefaultMaxPerWorkspace is the maximum number of live ACP child processes per workspace.
	DefaultMaxPerWorkspace = 4
	// DefaultMaxGlobal is the maximum number of live ACP child processes across all workspaces.
	DefaultMaxGlobal = 12
	// DefaultIdleTimeout is the inactivity duration after which an idle ACP child may be stopped.
	DefaultIdleTimeout = 30 * time.Minute
	// DefaultInitTimeout is the timeout for ACP initialize + session/new|load handshakes.
	DefaultInitTimeout = 30 * time.Second
	// MaxDiffBytes caps live `git diff` output returned by GetDiff (256 KiB).
	MaxDiffBytes = 256 * 1024
)

// Process abstracts a running stdio ACP child process so tests can run in-process fake servers.
type Process interface {
	Stdin() io.WriteCloser
	Stdout() io.Reader
	Stderr() io.Reader
	Wait() error
	Kill() error
}

// ProcessSpawner launches an ACP agent child process inside a workspace sandbox.
type ProcessSpawner interface {
	Spawn(ctx context.Context, workspace, workdir string, argv []string) (Process, error)
}

// DiffRunner executes read-only Git status/diff inspection inside a workspace workdir.
type DiffRunner func(ctx context.Context, workspace, workdir string) (*DiffResponse, error)

// ManagerOptions configures a Manager instance.
type ManagerOptions struct {
	BaseDir         string
	Store           *Store
	Spawner         ProcessSpawner
	DiffRunner      DiffRunner
	MaxPerWorkspace int
	MaxGlobal       int
	IdleTimeout     time.Duration
	InitTimeout     time.Duration
}

type osExecProcess struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr io.ReadCloser
}

func (p *osExecProcess) Stdin() io.WriteCloser { return p.stdin }
func (p *osExecProcess) Stdout() io.Reader     { return p.stdout }
func (p *osExecProcess) Stderr() io.Reader     { return p.stderr }
func (p *osExecProcess) Wait() error           { return p.cmd.Wait() }
func (p *osExecProcess) Kill() error {
	if p.cmd != nil && p.cmd.Process != nil {
		return p.cmd.Process.Kill()
	}
	return nil
}

type openshellSpawner struct{}

func (openshellSpawner) Spawn(ctx context.Context, workspace, workdir string, argv []string) (Process, error) {
	if err := ValidateWorkspace(workspace); err != nil {
		return nil, err
	}
	cleanDir, err := ValidateWorkdir(workdir)
	if err != nil {
		return nil, err
	}
	if len(argv) == 0 {
		return nil, fmt.Errorf("%w: agent command argv cannot be empty", ErrInvalidInput)
	}
	bin, err := openshell.LookPath()
	if err != nil {
		return nil, err
	}
	sbName := openshell.SandboxNameFor(workspace)
	cmdArgs := []string{"sandbox", "exec", "--name", sbName, "--workdir", cleanDir, "--no-tty", "--"}
	cmdArgs = append(cmdArgs, argv...)

	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, bin, cmdArgs...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("create stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("create stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("create stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, fmt.Errorf("start openshell acp process for %s: %w", workspace, err)
	}
	return &osExecProcess{
		cmd:    cmd,
		stdin:  stdin,
		stdout: stdout,
		stderr: stderr,
	}, nil
}

const gitEmptyTreeHash = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

type limitedExecFn func(ctx context.Context, workdir string, maxBytes int, args ...string) (string, bool, error)

// DefaultDiffRunner runs read-only git status, shortstat, and capped diff inside the sandbox.
func DefaultDiffRunner(ctx context.Context, workspace, workdir string) (*DiffResponse, error) {
	if err := ValidateWorkspace(workspace); err != nil {
		return nil, err
	}
	cleanDir, err := ValidateWorkdir(workdir)
	if err != nil {
		return nil, err
	}
	wsCfg := openshell.DefaultConfig().ForWorkspace(workspace, "", nil, false, nil)
	client := openshell.NewClient(wsCfg)
	return runGitDiff(ctx, cleanDir, client.ExecCaptureLimited)
}

func runGitDiff(ctx context.Context, cleanDir string, execLimited limitedExecFn) (*DiffResponse, error) {
	statusOut, _, statusErr := execLimited(ctx, cleanDir, MaxDiffBytes, "git", "status", "--porcelain")
	if statusErr != nil {
		return nil, fmt.Errorf("git status in %s: %w (%s)", cleanDir, statusErr, statusOut)
	}

	baseRef := "HEAD"
	if _, _, headErr := execLimited(ctx, cleanDir, 4096, "git", "rev-parse", "--verify", "HEAD"); headErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		baseRef = gitEmptyTreeHash
	}

	shortstatOut, _, _ := execLimited(ctx, cleanDir, MaxDiffBytes, "git", "diff", "--shortstat", baseRef)
	files, added, removed := ParseGitShortstat(shortstatOut)

	diffOut, truncated, diffErr := execLimited(ctx, cleanDir, MaxDiffBytes, "git", "diff", baseRef)
	if diffErr != nil && diffOut == "" {
		return nil, fmt.Errorf("git diff in %s: %w", cleanDir, diffErr)
	}

	return &DiffResponse{
		Workdir:      cleanDir,
		Status:       statusOut,
		Diff:         diffOut,
		Truncated:    truncated,
		FilesChanged: files,
		LinesAdded:   added,
		LinesRemoved: removed,
	}, nil
}

var (
	shortstatFilesRe = regexp.MustCompile(`(\d+)\s+files?\s+changed`)
	shortstatInsRe   = regexp.MustCompile(`(\d+)\s+insertions?\(\+\)`)
	shortstatDelRe   = regexp.MustCompile(`(\d+)\s+deletions?\(-\)`)
)

// ParseGitShortstat parses `git diff --shortstat` output into files changed, insertions, and deletions.
func ParseGitShortstat(s string) (files, added, removed int) {
	if m := shortstatFilesRe.FindStringSubmatch(s); len(m) == 2 {
		files, _ = strconv.Atoi(m[1])
	}
	if m := shortstatInsRe.FindStringSubmatch(s); len(m) == 2 {
		added, _ = strconv.Atoi(m[1])
	}
	if m := shortstatDelRe.FindStringSubmatch(s); len(m) == 2 {
		removed, _ = strconv.Atoi(m[1])
	}
	return files, added, removed
}

type pendingPermEntry struct {
	rpcID   json.RawMessage
	pending PendingPermission
}

type pendingElicitEntry struct {
	rpcID   json.RawMessage
	pending PendingElicitation
}

type sessionSub struct {
	ch   chan NormalizedEvent
	once sync.Once
}

type fleetSub struct {
	ch   chan FleetEvent
	once sync.Once
}

type discoverCancelEntry struct {
	workspace string
	cancel    context.CancelFunc
}

type turnAccumulator struct {
	turnID           string
	startedAt        time.Time
	hasDeltaUsage    bool
	metrics          TurnMetrics
	seenToolCalls    map[string]string // toolCallId -> kind
	seenToolErrors   map[string]struct{}
	cumInputSnapshot int64
	cumOutSnapshot   int64
	cumCacheSnapshot int64
	cumReasSnapshot  int64
	cumCostSnapshot  float64
}

type sessionRuntime struct {
	mu sync.Mutex

	summary       SessionSummary
	driver        Driver
	autoApprove   bool
	configOptions []ConfigOption

	proc       Process
	client     *ACPClient
	procCtx    context.Context
	procCancel context.CancelFunc
	procDone   chan struct{}
	stopping   bool
	attaching  bool
	attachDone chan struct{}

	seq            int64
	nextTurnNum    int
	activeTurn     *turnAccumulator
	turnsByID      map[string]TurnMetrics
	toolCounts     map[string]int
	replaying      bool
	suppressReplay bool
	lastActivity   time.Time

	// Cumulative baselines captured at the end of completed turns so cumulative
	// usage payloads across multiple turns never double count.
	baseCumInput     int64
	baseCumOutput    int64
	baseCumCached    int64
	baseCumReasoning int64
	baseCumCost      float64

	pendingPerms   map[string]*pendingPermEntry
	pendingElicits map[string]*pendingElicitEntry

	subs map[uint64]*sessionSub
	wg   sync.WaitGroup
}

// Manager coordinates ACP agent lifecycles, persistence, concurrency caps,
// usage metrics, and SSE fan-out across workspaces.
type Manager struct {
	store           *Store
	spawner         ProcessSpawner
	diffRunner      DiffRunner
	maxPerWorkspace int
	maxGlobal       int
	idleTimeout     time.Duration
	initTimeout     time.Duration

	mu                  sync.RWMutex
	sessions            map[string]*sessionRuntime // key: workspace + "/" + id
	startingTotal       int
	startingByWorkspace map[string]int
	discoverCancels     map[uint64]discoverCancelEntry
	fleetSubs           map[uint64]*fleetSub
	nextSubID           atomic.Uint64
	closed              bool
	reaperStop          chan struct{}
	reaperDone          chan struct{}
	closeOnce           sync.Once
}

// NewManager creates a Manager and loads previously persisted session metadata from disk.
func NewManager(opts ManagerOptions) (*Manager, error) {
	store := opts.Store
	if store == nil {
		var err error
		store, err = NewStore(opts.BaseDir)
		if err != nil {
			return nil, err
		}
	}
	spawner := opts.Spawner
	if spawner == nil {
		spawner = openshellSpawner{}
	}
	diffRunner := opts.DiffRunner
	if diffRunner == nil {
		diffRunner = DefaultDiffRunner
	}
	maxPerWS := opts.MaxPerWorkspace
	if maxPerWS <= 0 {
		maxPerWS = DefaultMaxPerWorkspace
	}
	maxGlobal := opts.MaxGlobal
	if maxGlobal <= 0 {
		maxGlobal = DefaultMaxGlobal
	}
	idleTimeout := opts.IdleTimeout
	if idleTimeout == 0 {
		idleTimeout = DefaultIdleTimeout
	}
	initTimeout := opts.InitTimeout
	if initTimeout <= 0 {
		initTimeout = DefaultInitTimeout
	}

	m := &Manager{
		store:               store,
		spawner:             spawner,
		diffRunner:          diffRunner,
		maxPerWorkspace:     maxPerWS,
		maxGlobal:           maxGlobal,
		idleTimeout:         idleTimeout,
		initTimeout:         initTimeout,
		sessions:            make(map[string]*sessionRuntime),
		startingByWorkspace: make(map[string]int),
		discoverCancels:     make(map[uint64]discoverCancelEntry),
		fleetSubs:           make(map[uint64]*fleetSub),
		reaperStop:          make(chan struct{}),
		reaperDone:          make(chan struct{}),
	}

	if err := m.loadPersistedSessions(); err != nil {
		return nil, err
	}

	go m.idleReaperLoop()
	return m, nil
}

func sessionKey(workspace, id string) string {
	return workspace + "/" + id
}

func (m *Manager) loadPersistedSessions() error {
	summaries, err := m.store.ListAllSessions()
	if err != nil {
		return err
	}
	for _, sum := range summaries {
		drv, err := DriverFor(sum.Agent)
		if err != nil {
			continue
		}
		// Previously live sessions no longer have an attached child process after restart.
		needsSave := false
		if sum.Status != StatusArchived && sum.Status != StatusFailed && sum.Status != StatusIdle {
			sum.Status = StatusIdle
			needsSave = true
		}
		if sum.PendingApprovals != 0 || sum.PendingElicitations != 0 {
			sum.PendingApprovals = 0
			sum.PendingElicitations = 0
			needsSave = true
		}
		lastSeq, _ := m.store.LastSeq(sum.Workspace, sum.ID)
		turns, _ := m.store.SessionTurnMetrics(sum.ID)
		turnsMap := make(map[string]TurnMetrics, len(turns))
		var (
			baseCumInput     int64
			baseCumOutput    int64
			baseCumCached    int64
			baseCumReasoning int64
			baseCumCost      float64
		)
		for _, t := range turns {
			turnsMap[t.TurnID] = t
			baseCumInput += t.InputTokens
			baseCumOutput += t.OutputTokens
			baseCumCached += t.CachedReadTokens
			baseCumReasoning += t.ReasoningTokens
			if t.CostReported {
				baseCumCost += t.CostUSD
			}
		}
		if sum.Metrics.InputTokens > baseCumInput {
			baseCumInput = sum.Metrics.InputTokens
		}
		if sum.Metrics.OutputTokens > baseCumOutput {
			baseCumOutput = sum.Metrics.OutputTokens
		}
		if sum.Metrics.CachedReadTokens > baseCumCached {
			baseCumCached = sum.Metrics.CachedReadTokens
		}
		if sum.Metrics.ReasoningTokens > baseCumReasoning {
			baseCumReasoning = sum.Metrics.ReasoningTokens
		}
		if sum.Metrics.CostReported && sum.Metrics.CostUSD > baseCumCost {
			baseCumCost = sum.Metrics.CostUSD
		}
		toolCounts := make(map[string]int, len(sum.Metrics.ToolCounts))
		for k, v := range sum.Metrics.ToolCounts {
			toolCounts[k] = v
		}
		cfgOpts, _ := m.store.LoadConfigOptions(sum.Workspace, sum.ID)
		rt := &sessionRuntime{
			summary:          sum,
			driver:           drv,
			autoApprove:      sum.AutoApprove,
			configOptions:    cfgOpts,
			seq:              lastSeq,
			nextTurnNum:      max(sum.Metrics.Turns, len(turns)),
			turnsByID:        turnsMap,
			toolCounts:       toolCounts,
			lastActivity:     sum.UpdatedAt,
			baseCumInput:     baseCumInput,
			baseCumOutput:    baseCumOutput,
			baseCumCached:    baseCumCached,
			baseCumReasoning: baseCumReasoning,
			baseCumCost:      baseCumCost,
			pendingPerms:     make(map[string]*pendingPermEntry),
			pendingElicits:   make(map[string]*pendingElicitEntry),
			subs:             make(map[uint64]*sessionSub),
		}
		m.sessions[sessionKey(sum.Workspace, sum.ID)] = rt
		if needsSave {
			_ = m.store.UpsertSession(sum)
		}
	}
	return nil
}

// LaunchSession validates inputs, enforces concurrency limits, spawns an ACP agent child,
// runs initialize + session/new (or session/load), persists state, and optionally sends an initial prompt.
func (m *Manager) LaunchSession(ctx context.Context, workspace string, req LaunchRequest) (*SessionDetail, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ValidateWorkspace(workspace); err != nil {
		return nil, err
	}
	agentKind, err := ValidateAgentKind(req.Agent)
	if err != nil {
		return nil, err
	}
	workdir, err := ValidateWorkdir(req.Workdir)
	if err != nil {
		return nil, err
	}
	drv, err := DriverFor(agentKind)
	if err != nil {
		return nil, err
	}

	resumeNativeID := strings.TrimSpace(req.ResumeNativeID)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: agent manager is closed", ErrConflict)
	}
	if existingID := m.findActiveTrackedByNativeLocked(workspace, agentKind, resumeNativeID); existingID != "" {
		m.mu.Unlock()
		if err := m.applyLaunchModel(ctx, workspace, existingID, req.Model); err != nil {
			return nil, err
		}
		if strings.TrimSpace(req.Prompt) != "" {
			if err := m.SendPrompt(ctx, workspace, existingID, PromptRequest{Prompt: req.Prompt}); err != nil {
				return nil, err
			}
		}
		return m.GetSession(workspace, existingID, 0)
	}
	if err := m.reserveSpawnSlotLocked(workspace); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	m.mu.Unlock()

	slotReserved := true
	releaseSlot := func() {
		if slotReserved {
			slotReserved = false
			m.releaseSpawnSlot(workspace)
		}
	}
	defer releaseSlot()

	id, err := generateSessionID()
	if err != nil {
		return nil, fmt.Errorf("generate session id: %w", err)
	}
	now := time.Now().UTC()
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = deriveTitle(agentKind, req.Prompt)
	}

	rt := &sessionRuntime{
		summary: SessionSummary{
			ID:              id,
			Workspace:       workspace,
			Agent:           agentKind,
			NativeSessionID: resumeNativeID,
			Title:           title,
			Workdir:         workdir,
			AutoApprove:     req.AutoApprove,
			Status:          StatusStarting,
			CreatedAt:       now,
			UpdatedAt:       now,
			Metrics: SessionMetrics{
				ToolCounts: map[string]int{},
			},
		},
		driver:         drv,
		autoApprove:    req.AutoApprove,
		turnsByID:      make(map[string]TurnMetrics),
		toolCounts:     make(map[string]int),
		lastActivity:   now,
		pendingPerms:   make(map[string]*pendingPermEntry),
		pendingElicits: make(map[string]*pendingElicitEntry),
		subs:           make(map[uint64]*sessionSub),
	}

	if err := m.attachProcess(ctx, rt, resumeNativeID); err != nil {
		return nil, err
	}

	if err := m.applyLaunchModelOnRuntime(ctx, rt, req.Model); err != nil {
		m.stopRuntime(rt)
		return nil, err
	}

	m.mu.Lock()
	if m.closed {
		m.releaseSpawnSlotLocked(workspace)
		slotReserved = false
		m.mu.Unlock()
		m.stopRuntime(rt)
		return nil, fmt.Errorf("%w: agent manager is closed", ErrConflict)
	}
	if existingID := m.findActiveTrackedByNativeLocked(workspace, agentKind, resumeNativeID); existingID != "" {
		m.releaseSpawnSlotLocked(workspace)
		slotReserved = false
		m.mu.Unlock()
		m.stopRuntime(rt)
		if err := m.applyLaunchModel(ctx, workspace, existingID, req.Model); err != nil {
			return nil, err
		}
		if strings.TrimSpace(req.Prompt) != "" {
			if err := m.SendPrompt(ctx, workspace, existingID, PromptRequest{Prompt: req.Prompt}); err != nil {
				return nil, err
			}
		}
		return m.GetSession(workspace, existingID, 0)
	}
	m.sessions[sessionKey(workspace, id)] = rt
	m.releaseSpawnSlotLocked(workspace)
	slotReserved = false
	m.mu.Unlock()

	rt.mu.Lock()
	rt.summary.Status = StatusIdle
	rt.summary.UpdatedAt = time.Now().UTC()
	rt.lastActivity = rt.summary.UpdatedAt
	m.emitEventLocked(rt, EventSessionStatus, "", map[string]any{
		"status": string(StatusIdle),
	})
	if len(rt.configOptions) > 0 {
		_ = m.store.SaveConfigOptions(workspace, id, cloneConfigOptions(rt.configOptions))
	}
	_ = m.store.UpsertSession(cloneSummary(rt.summary))
	sumCopy := cloneSummary(rt.summary)
	rt.mu.Unlock()

	m.broadcastFleet("session.created", &sumCopy)

	if strings.TrimSpace(req.Prompt) != "" {
		if err := m.SendPrompt(ctx, workspace, id, PromptRequest{Prompt: req.Prompt}); err != nil {
			return nil, err
		}
	}

	return m.GetSession(workspace, id, 0)
}

func (m *Manager) applyLaunchModelOnRuntime(ctx context.Context, rt *sessionRuntime, rawModel string) error {
	model := strings.TrimSpace(rawModel)
	if model == "" {
		return nil
	}
	rt.mu.Lock()
	client := rt.client
	nativeID := rt.summary.NativeSessionID
	modelConfigID := "model"
	for _, opt := range rt.configOptions {
		if strings.EqualFold(opt.Category, "model") && opt.ID != "" {
			modelConfigID = opt.ID
			break
		}
	}
	rt.mu.Unlock()

	if client == nil {
		return fmt.Errorf("%w: session has no active transport", ErrConflict)
	}

	resRaw, err := client.Call(ctx, "session/set_config_option", map[string]any{
		"sessionId": nativeID,
		"configId":  modelConfigID,
		"value":     model,
	})
	if err != nil && ctx.Err() == nil {
		setCfgErr := err
		var fallbackErr error
		resRaw, fallbackErr = client.Call(ctx, "session/set_model", map[string]any{
			"sessionId": nativeID,
			"modelId":   model,
		})
		if fallbackErr != nil {
			return fmt.Errorf("acp session/set_config_option failed (%w); fallback session/set_model failed: %v", setCfgErr, fallbackErr)
		}
		err = nil
	}
	if err != nil {
		return fmt.Errorf("acp session/set_config_option failed: %w", err)
	}

	var resMap map[string]any
	if len(resRaw) > 0 {
		_ = json.Unmarshal(resRaw, &resMap)
	}
	opts, parsedModel, parsedMode := parseSessionConfig(resMap)
	if parsedModel == "" {
		parsedModel = model
	}

	rt.mu.Lock()
	if len(opts) > 0 {
		rt.configOptions = mergeConfigOptions(rt.configOptions, opts, parsedModel, parsedMode)
	} else {
		for i := range rt.configOptions {
			if rt.configOptions[i].ID == modelConfigID || strings.EqualFold(rt.configOptions[i].Category, "model") {
				rt.configOptions[i].Value = parsedModel
				break
			}
		}
	}
	rt.summary.Model = parsedModel
	if !rt.autoApprove && parsedMode != "" {
		rt.summary.Mode = parsedMode
	}
	rt.mu.Unlock()
	return nil
}

func (m *Manager) applyLaunchModel(ctx context.Context, workspace, sessionID, rawModel string) error {
	model := strings.TrimSpace(rawModel)
	if model == "" {
		return nil
	}
	modelConfigID := "model"
	if rt, err := m.lookupSession(workspace, sessionID); err == nil {
		rt.mu.Lock()
		for _, opt := range rt.configOptions {
			if strings.EqualFold(opt.Category, "model") && opt.ID != "" {
				modelConfigID = opt.ID
				break
			}
		}
		rt.mu.Unlock()
	}
	_, err := m.SetConfigOption(ctx, workspace, sessionID, ConfigUpdateRequest{
		ConfigID: modelConfigID,
		Value:    model,
	})
	return err
}

func (m *Manager) attachProcess(ctx context.Context, rt *sessionRuntime, resumeNativeID string) error {
	initCtx, cancelInit := context.WithTimeout(ctx, m.initTimeout)
	defer cancelInit()

	procCtx, procCancel := context.WithCancel(context.Background())
	argv := rt.driver.Command(rt.autoApprove)

	proc, err := m.spawner.Spawn(procCtx, rt.summary.Workspace, rt.summary.Workdir, argv)
	if err != nil {
		procCancel()
		return fmt.Errorf("spawn %s process: %w", rt.summary.Agent, err)
	}

	procDone := make(chan struct{})
	client := NewACPClient(proc.Stdin(), proc.Stdout(), proc.Stderr(), ClientHandlers{
		OnNotification: func(method string, params json.RawMessage) {
			m.handleNotification(rt, method, params)
		},
		OnRequest: func(id json.RawMessage, method string, params json.RawMessage) {
			m.handleServerRequest(rt, id, method, params)
		},
		OnClose: func(readErr error) {
			m.handleTransportClose(rt, readErr)
		},
	})

	rt.mu.Lock()
	rt.proc = proc
	rt.client = client
	rt.procCtx = procCtx
	rt.procCancel = procCancel
	rt.procDone = procDone
	rt.stopping = false
	rt.mu.Unlock()

	go func() {
		_ = proc.Wait()
		close(procDone)
	}()

	cleanupOnErr := func(origErr error) error {
		stderrStr := client.Stderr()
		needsLogin, loginCmd := rt.driver.ClassifyAuthError(stderrStr, origErr.Error())
		m.stopRuntime(rt)
		if needsLogin {
			hint := rt.driver.LoginCommand(rt.summary.Workspace)
			if hint == "" {
				hint = loginCmd
			}
			return fmt.Errorf("%s authentication required (run `%s`): %w", rt.summary.Agent, hint, origErr)
		}
		if stderrStr != "" {
			return fmt.Errorf("%w (stderr: %s)", origErr, truncateString(stderrStr, 512))
		}
		return origErr
	}

	// Step 1: ACP initialize handshake.
	initParams := map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": rt.driver.ClientCapabilities(rt.autoApprove),
		"clientInfo": map[string]any{
			"name":    "dotdev",
			"version": "1.0.0",
		},
	}
	initRaw, err := client.Call(initCtx, "initialize", initParams)
	if err != nil {
		return cleanupOnErr(fmt.Errorf("acp initialize failed: %w", err))
	}

	var initRes map[string]any
	if len(initRaw) > 0 {
		_ = json.Unmarshal(initRaw, &initRes)
	}
	supportsSteering := detectSteeringCapability(initRes)

	// Step 2: session/load (when resuming) or session/new.
	var sessRaw json.RawMessage
	if resumeNativeID != "" {
		rt.mu.Lock()
		rt.replaying = true
		rt.suppressReplay = rt.seq > 0
		rt.mu.Unlock()

		loadParams := map[string]any{
			"sessionId":  resumeNativeID,
			"cwd":        rt.summary.Workdir,
			"mcpServers": []any{},
		}
		sessRaw, err = client.Call(initCtx, "session/load", loadParams)

		rt.mu.Lock()
		rt.replaying = false
		rt.suppressReplay = false
		rt.mu.Unlock()

		if err != nil {
			return cleanupOnErr(fmt.Errorf("acp session/load failed: %w", err))
		}
	} else {
		newParams := map[string]any{
			"cwd":        rt.summary.Workdir,
			"mcpServers": []any{},
		}
		sessRaw, err = client.Call(initCtx, "session/new", newParams)
		if err != nil {
			return cleanupOnErr(fmt.Errorf("acp session/new failed: %w", err))
		}
	}

	var sessRes map[string]any
	if len(sessRaw) > 0 {
		_ = json.Unmarshal(sessRaw, &sessRes)
	}
	nativeID := firstString(sessRes, "sessionId", "session_id")
	if nativeID == "" {
		nativeID = resumeNativeID
	}

	cfgOpts, model, mode := parseSessionConfig(sessRes)

	rt.mu.Lock()
	rt.summary.SupportsSteering = supportsSteering
	if nativeID != "" {
		rt.summary.NativeSessionID = nativeID
	}
	if len(cfgOpts) > 0 || model != "" || mode != "" {
		rt.configOptions = mergeConfigOptions(rt.configOptions, cfgOpts, model, mode)
	}
	if model != "" {
		rt.summary.Model = model
	}
	if rt.autoApprove {
		rt.summary.Mode = ModeBypassPermissions
	} else if mode != "" {
		rt.summary.Mode = mode
	}
	rt.mu.Unlock()

	return nil
}

// ListSessions returns matching session summaries plus the total count of sessions
// requiring user attention (waiting_approval or waiting_input).
func (m *Manager) ListSessions(filter ListSessionsFilter) ([]SessionSummary, int, error) {
	if filter.Workspace != "" {
		if err := ValidateWorkspace(filter.Workspace); err != nil {
			return nil, 0, err
		}
	}
	if filter.Agent != "" {
		if _, err := ValidateAgentKind(string(filter.Agent)); err != nil {
			return nil, 0, err
		}
	}

	m.mu.RLock()
	runtimes := make([]*sessionRuntime, 0, len(m.sessions))
	for _, rt := range m.sessions {
		runtimes = append(runtimes, rt)
	}
	m.mu.RUnlock()

	out := make([]SessionSummary, 0, len(runtimes))
	pendingAttention := 0
	for _, rt := range runtimes {
		rt.mu.Lock()
		sum := cloneSummary(rt.summary)
		rt.mu.Unlock()

		if sum.Status.NeedsAttention() {
			pendingAttention++
		}
		if !filter.IncludeArchived && sum.Status == StatusArchived {
			continue
		}
		if filter.Workspace != "" && sum.Workspace != filter.Workspace {
			continue
		}
		if filter.Agent != "" && sum.Agent != filter.Agent {
			continue
		}
		if filter.Status != "" && sum.Status != filter.Status {
			continue
		}
		out = append(out, sum)
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, pendingAttention, nil
}

// GetSession returns full details, pending prompts, config options, and journal events > afterSeq.
func (m *Manager) GetSession(workspace, id string, afterSeq int64) (*SessionDetail, error) {
	rt, err := m.lookupSession(workspace, id)
	if err != nil {
		return nil, err
	}

	rt.mu.Lock()
	defer rt.mu.Unlock()

	events, err := m.store.ReadEvents(workspace, id, afterSeq)
	if err != nil {
		return nil, err
	}

	perms := make([]PendingPermission, 0, len(rt.pendingPerms))
	for _, p := range rt.pendingPerms {
		perms = append(perms, clonePendingPermission(p.pending))
	}
	sort.Slice(perms, func(i, j int) bool {
		return perms[i].CreatedAt.Before(perms[j].CreatedAt)
	})

	elicits := make([]PendingElicitation, 0, len(rt.pendingElicits))
	for _, e := range rt.pendingElicits {
		elicits = append(elicits, clonePendingElicitation(e.pending))
	}
	sort.Slice(elicits, func(i, j int) bool {
		return elicits[i].CreatedAt.Before(elicits[j].CreatedAt)
	})

	cfgOpts := withBypassPermissionsMode(rt.configOptions, rt.autoApprove)

	return &SessionDetail{
		SessionSummary:         cloneSummary(rt.summary),
		Events:                 events,
		PendingPermissions:     perms,
		PendingElicitationList: elicits,
		ConfigOptions:          cfgOpts,
		ResumeCommand:          rt.driver.ResumeCommand(rt.summary.Workspace, rt.summary.NativeSessionID),
	}, nil
}

func (m *Manager) ensureAttached(ctx context.Context, rt *sessionRuntime) (*ACPClient, string, error) {
	for {
		rt.mu.Lock()
		if rt.summary.Status == StatusArchived {
			rt.mu.Unlock()
			return nil, "", fmt.Errorf("%w: session is archived", ErrConflict)
		}
		if rt.client != nil && !rt.attaching {
			client := rt.client
			nativeID := rt.summary.NativeSessionID
			rt.mu.Unlock()
			return client, nativeID, nil
		}
		if rt.attaching {
			waitCh := rt.attachDone
			rt.mu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return nil, "", ctx.Err()
			}
		}

		// Claim per-session reattachment before reserving a manager spawn slot so
		// concurrent callers never spawn duplicate child processes.
		attachDone := make(chan struct{})
		rt.attaching = true
		rt.attachDone = attachDone
		workspace := rt.summary.Workspace
		sessionID := rt.summary.ID
		resumeID := rt.summary.NativeSessionID
		rt.mu.Unlock()

		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			rt.mu.Lock()
			rt.attaching = false
			rt.attachDone = nil
			close(attachDone)
			rt.mu.Unlock()
			return nil, "", fmt.Errorf("%w: agent manager is closed", ErrConflict)
		}
		if err := m.reserveSpawnSlotLocked(workspace); err != nil {
			m.mu.Unlock()
			rt.mu.Lock()
			rt.attaching = false
			rt.attachDone = nil
			close(attachDone)
			rt.mu.Unlock()
			return nil, "", err
		}
		m.mu.Unlock()

		attachErr := m.attachProcess(ctx, rt, resumeID)

		// Atomically release the spawn slot and clear rt.attaching while keeping lock
		// order strictly m.mu -> rt.mu.
		m.mu.Lock()
		closed := m.closed
		m.releaseSpawnSlotLocked(workspace)
		rt.mu.Lock()
		rt.attaching = false
		rt.attachDone = nil
		close(attachDone)
		rt.mu.Unlock()
		m.mu.Unlock()

		if attachErr != nil {
			return nil, "", attachErr
		}
		if closed {
			m.stopRuntime(rt)
			return nil, "", fmt.Errorf("%w: agent manager is closed", ErrConflict)
		}

		rt.mu.Lock()
		if len(rt.configOptions) > 0 {
			cfgCopy := cloneConfigOptions(rt.configOptions)
			_ = m.store.SaveConfigOptions(workspace, sessionID, cfgCopy)
			m.emitEventLocked(rt, EventConfigUpdated, "", map[string]any{
				"model":   rt.summary.Model,
				"mode":    rt.summary.Mode,
				"options": withBypassPermissionsMode(cfgCopy, rt.autoApprove),
			})
		}
		_ = m.store.UpsertSession(cloneSummary(rt.summary))
		client := rt.client
		nativeID := rt.summary.NativeSessionID
		rt.mu.Unlock()

		if client != nil {
			return client, nativeID, nil
		}
	}
}

// SendPrompt submits a user prompt to an idle session (reattaching if needed),
// or sends a mid-turn steering message when req.Steer is true and supported.
func (m *Manager) SendPrompt(ctx context.Context, workspace, id string, req PromptRequest) error {
	if ctx == nil {
		ctx = context.Background()
	}
	promptText := strings.TrimSpace(req.Prompt)
	if promptText == "" {
		return fmt.Errorf("%w: prompt cannot be empty", ErrInvalidInput)
	}
	rt, err := m.lookupSession(workspace, id)
	if err != nil {
		return err
	}

	for {
		rt.mu.Lock()
		if rt.summary.Status == StatusArchived {
			rt.mu.Unlock()
			return fmt.Errorf("%w: cannot prompt an archived session", ErrConflict)
		}

		// Mid-turn steering path.
		if rt.activeTurn != nil {
			if !req.Steer {
				rt.mu.Unlock()
				return fmt.Errorf("%w: session %s is already processing a turn", ErrConflict, id)
			}
			if !rt.summary.SupportsSteering {
				rt.mu.Unlock()
				return fmt.Errorf("%w: agent %s does not support mid-turn steering", ErrConflict, rt.summary.Agent)
			}
			client := rt.client
			nativeID := rt.summary.NativeSessionID
			turnID := rt.activeTurn.turnID
			if client == nil {
				rt.mu.Unlock()
				return fmt.Errorf("%w: session has no active transport", ErrConflict)
			}
			m.emitEventLocked(rt, EventMessageComplete, turnID, map[string]any{
				"turnId": turnID,
				"role":   "user",
				"text":   req.Prompt,
				"steer":  true,
			})
			rt.lastActivity = time.Now().UTC()
			rt.mu.Unlock()

			_, err := client.Call(ctx, "_session/steering", map[string]any{
				"sessionId": nativeID,
				"prompt": []map[string]any{
					{"type": "text", "text": req.Prompt},
				},
			})
			if err != nil {
				return fmt.Errorf("acp _session/steering failed: %w", err)
			}
			return nil
		}

		if rt.client != nil && !rt.attaching {
			break
		}
		rt.mu.Unlock()

		if _, _, err := m.ensureAttached(ctx, rt); err != nil {
			return err
		}
	}

	// rt.mu is held here with rt.client != nil, !rt.attaching, rt.activeTurn == nil.
	rt.nextTurnNum++
	turnID := fmt.Sprintf("turn-%04d", rt.nextTurnNum)
	now := time.Now().UTC()
	rt.activeTurn = &turnAccumulator{
		turnID:    turnID,
		startedAt: now,
		metrics: TurnMetrics{
			SessionID: rt.summary.ID,
			TurnID:    turnID,
			Workspace: rt.summary.Workspace,
			Agent:     rt.summary.Agent,
			Model:     rt.summary.Model,
			Timestamp: now,
		},
		seenToolCalls:  make(map[string]string),
		seenToolErrors: make(map[string]struct{}),
	}
	rt.summary.Status = StatusWorking
	rt.summary.LastError = ""
	rt.summary.NeedsLogin = false
	rt.summary.LoginCommand = ""
	rt.summary.UpdatedAt = now
	rt.lastActivity = now

	m.emitEventLocked(rt, EventSessionStatus, turnID, map[string]any{
		"status": string(StatusWorking),
	})
	m.emitEventLocked(rt, EventMessageComplete, turnID, map[string]any{
		"turnId": turnID,
		"role":   "user",
		"text":   req.Prompt,
	})
	_ = m.store.UpsertSession(cloneSummary(rt.summary))
	sumCopy := cloneSummary(rt.summary)

	client := rt.client
	procCtx := rt.procCtx
	nativeID := rt.summary.NativeSessionID
	rt.wg.Add(1)
	rt.mu.Unlock()

	m.broadcastFleet("session.updated", &sumCopy)

	go m.runPromptTurn(rt, client, procCtx, nativeID, turnID, req.Prompt)
	return nil
}

func (m *Manager) runPromptTurn(rt *sessionRuntime, client *ACPClient, procCtx context.Context, nativeID, turnID, prompt string) {
	defer rt.wg.Done()

	resRaw, err := client.Call(procCtx, "session/prompt", map[string]any{
		"sessionId": nativeID,
		"prompt": []map[string]any{
			{"type": "text", "text": prompt},
		},
	})

	rt.mu.Lock()
	turn := rt.activeTurn
	now := time.Now().UTC()
	rt.lastActivity = now

	if turn != nil && turn.turnID == turnID {
		turn.metrics.DurationMS = time.Since(turn.startedAt).Milliseconds()
		turn.metrics.Timestamp = now
		if turn.metrics.Model == "" {
			turn.metrics.Model = rt.summary.Model
		}
	}

	if err != nil {
		// Record partial turn metrics (duration/tool calls).
		if turn != nil && turn.turnID == turnID {
			m.finalizeTurnLocked(rt, turn)
			rt.activeTurn = nil
		}

		// If we are shutting down or archiving, don't overwrite archived state with failed.
		if rt.stopping || rt.summary.Status == StatusArchived {
			rt.mu.Unlock()
			return
		}

		stderr := client.Stderr()
		needsLogin, loginCmd := rt.driver.ClassifyAuthError(stderr, err.Error())
		errPayload := map[string]any{
			"message": err.Error(),
		}
		var rpcErr *RPCError
		if errors.As(err, &rpcErr) {
			errPayload["code"] = rpcErr.Code
		}
		if needsLogin {
			cmdHint := rt.driver.LoginCommand(rt.summary.Workspace)
			if cmdHint == "" {
				cmdHint = loginCmd
			}
			rt.summary.NeedsLogin = true
			rt.summary.LoginCommand = cmdHint
			errPayload["needsLogin"] = true
			errPayload["loginCommand"] = cmdHint
		}
		rt.summary.LastError = err.Error()
		rt.summary.UpdatedAt = now
		if needsLogin || rt.client == nil {
			rt.summary.Status = StatusFailed
		} else {
			rt.summary.Status = StatusIdle
		}
		m.emitEventLocked(rt, EventError, turnID, errPayload)
		m.emitEventLocked(rt, EventSessionStatus, turnID, map[string]any{
			"status": string(rt.summary.Status),
			"reason": err.Error(),
		})
		_ = m.store.UpsertSession(cloneSummary(rt.summary))
		sumCopy := cloneSummary(rt.summary)
		rt.mu.Unlock()

		m.broadcastFleet("session.updated", &sumCopy)
		return
	}

	// Success: parse any usage reported directly on the session/prompt result.
	if len(resRaw) > 0 {
		var resMap map[string]any
		if json.Unmarshal(resRaw, &resMap) == nil {
			if parsed, mode, ok := rt.driver.ParseUsage(resMap); ok && turn != nil && turn.turnID == turnID {
				m.applyUsageToTurnLocked(rt, turn, parsed, mode)
			}
		}
	}

	if turn != nil && turn.turnID == turnID {
		m.finalizeTurnLocked(rt, turn)
		rt.activeTurn = nil
	}

	if !rt.stopping && rt.summary.Status != StatusArchived {
		rt.summary.Status = StatusIdle
		rt.summary.UpdatedAt = now
		m.emitEventLocked(rt, EventSessionStatus, turnID, map[string]any{
			"status": string(StatusIdle),
		})
		_ = m.store.UpsertSession(cloneSummary(rt.summary))
	}
	sumCopy := cloneSummary(rt.summary)
	rt.mu.Unlock()

	m.broadcastFleet("session.updated", &sumCopy)
}

// ResolvePermission responds to a pending ACP session/request_permission RPC.
func (m *Manager) ResolvePermission(ctx context.Context, workspace, id, reqID string, decision PermissionDecision) error {
	if strings.TrimSpace(reqID) == "" {
		return fmt.Errorf("%w: request id cannot be empty", ErrInvalidInput)
	}
	rt, err := m.lookupSession(workspace, id)
	if err != nil {
		return err
	}

	rt.mu.Lock()
	entry, ok := rt.pendingPerms[reqID]
	if !ok {
		rt.mu.Unlock()
		return fmt.Errorf("%w: pending permission %q not found", ErrNotFound, reqID)
	}
	client := rt.client
	if client == nil {
		rt.mu.Unlock()
		return fmt.Errorf("%w: session has no active transport", ErrConflict)
	}

	selectedID, cancelled, err := selectPermissionOption(entry.pending.Options, decision)
	if err != nil {
		rt.mu.Unlock()
		return err
	}

	var outcome map[string]any
	resolvedDecision := decision.Decision
	if cancelled {
		outcome = map[string]any{"outcome": "cancelled"}
		if resolvedDecision == "" {
			resolvedDecision = "deny"
		}
	} else {
		outcome = map[string]any{
			"outcome":  "selected",
			"optionId": selectedID,
		}
		if resolvedDecision == "" {
			resolvedDecision = selectedID
		}
	}

	rpcID := entry.rpcID
	turnID := entry.pending.TurnID
	delete(rt.pendingPerms, reqID)
	rt.summary.PendingApprovals = len(rt.pendingPerms)
	m.recomputeWaitingStatusLocked(rt, turnID)
	m.emitEventLocked(rt, EventPermissionResolved, turnID, map[string]any{
		"requestId": reqID,
		"turnId":    turnID,
		"optionId":  selectedID,
		"decision":  resolvedDecision,
	})
	rt.summary.UpdatedAt = time.Now().UTC()
	rt.lastActivity = rt.summary.UpdatedAt
	_ = m.store.UpsertSession(cloneSummary(rt.summary))
	sumCopy := cloneSummary(rt.summary)
	rt.mu.Unlock()

	if err := client.ReplyResult(rpcID, map[string]any{"outcome": outcome}); err != nil {
		return fmt.Errorf("reply permission %s: %w", reqID, err)
	}

	m.broadcastFleet("session.updated", &sumCopy)
	return nil
}

// ResolveElicitation responds to a pending ACP elicitation/create RPC.
func (m *Manager) ResolveElicitation(ctx context.Context, workspace, id, reqID string, resp ElicitationResponse) error {
	if strings.TrimSpace(reqID) == "" {
		return fmt.Errorf("%w: request id cannot be empty", ErrInvalidInput)
	}
	action := strings.ToLower(strings.TrimSpace(resp.Action))
	switch action {
	case "accept", "decline", "cancel":
	default:
		return fmt.Errorf("%w: elicitation action must be accept, decline, or cancel", ErrInvalidInput)
	}

	rt, err := m.lookupSession(workspace, id)
	if err != nil {
		return err
	}

	rt.mu.Lock()
	entry, ok := rt.pendingElicits[reqID]
	if !ok {
		rt.mu.Unlock()
		return fmt.Errorf("%w: pending elicitation %q not found", ErrNotFound, reqID)
	}
	client := rt.client
	if client == nil {
		rt.mu.Unlock()
		return fmt.Errorf("%w: session has no active transport", ErrConflict)
	}

	rpcID := entry.rpcID
	turnID := entry.pending.TurnID
	delete(rt.pendingElicits, reqID)
	rt.summary.PendingElicitations = len(rt.pendingElicits)
	m.recomputeWaitingStatusLocked(rt, turnID)
	m.emitEventLocked(rt, EventElicitationResolved, turnID, map[string]any{
		"requestId": reqID,
		"turnId":    turnID,
		"response": map[string]any{
			"action":  action,
			"content": resp.Content,
		},
	})
	rt.summary.UpdatedAt = time.Now().UTC()
	rt.lastActivity = rt.summary.UpdatedAt
	_ = m.store.UpsertSession(cloneSummary(rt.summary))
	sumCopy := cloneSummary(rt.summary)
	rt.mu.Unlock()

	rpcPayload := map[string]any{"action": action}
	if action == "accept" && resp.Content != nil {
		rpcPayload["content"] = resp.Content
	}
	if err := client.ReplyResult(rpcID, rpcPayload); err != nil {
		return fmt.Errorf("reply elicitation %s: %w", reqID, err)
	}

	m.broadcastFleet("session.updated", &sumCopy)
	return nil
}

// CancelTurn sends an ACP session/cancel notification to stop the currently active turn.
func (m *Manager) CancelTurn(ctx context.Context, workspace, id string) error {
	rt, err := m.lookupSession(workspace, id)
	if err != nil {
		return err
	}

	rt.mu.Lock()
	client := rt.client
	nativeID := rt.summary.NativeSessionID
	if client == nil {
		rt.mu.Unlock()
		return fmt.Errorf("%w: session has no active transport", ErrConflict)
	}

	// Cancel any pending permission/elicitation prompts so the server does not block.
	permRPCs := make([]json.RawMessage, 0, len(rt.pendingPerms))
	for reqID, entry := range rt.pendingPerms {
		permRPCs = append(permRPCs, entry.rpcID)
		m.emitEventLocked(rt, EventPermissionResolved, entry.pending.TurnID, map[string]any{
			"requestId": reqID,
			"turnId":    entry.pending.TurnID,
			"decision":  "cancelled",
		})
		delete(rt.pendingPerms, reqID)
	}
	elicitRPCs := make([]json.RawMessage, 0, len(rt.pendingElicits))
	for reqID, entry := range rt.pendingElicits {
		elicitRPCs = append(elicitRPCs, entry.rpcID)
		m.emitEventLocked(rt, EventElicitationResolved, entry.pending.TurnID, map[string]any{
			"requestId": reqID,
			"turnId":    entry.pending.TurnID,
			"response":  map[string]any{"action": "cancel"},
		})
		delete(rt.pendingElicits, reqID)
	}
	rt.summary.PendingApprovals = 0
	rt.summary.PendingElicitations = 0
	rt.summary.UpdatedAt = time.Now().UTC()
	rt.lastActivity = rt.summary.UpdatedAt
	_ = m.store.UpsertSession(cloneSummary(rt.summary))
	sumCopy := cloneSummary(rt.summary)
	rt.mu.Unlock()

	for _, rpcID := range permRPCs {
		_ = client.ReplyResult(rpcID, map[string]any{
			"outcome": map[string]any{"outcome": "cancelled"},
		})
	}
	for _, rpcID := range elicitRPCs {
		_ = client.ReplyResult(rpcID, map[string]any{"action": "cancel"})
	}

	if err := client.Notify("session/cancel", map[string]any{
		"sessionId": nativeID,
	}); err != nil {
		return fmt.Errorf("acp session/cancel failed: %w", err)
	}

	m.broadcastFleet("session.updated", &sumCopy)
	return nil
}

// SetConfigOption updates an ACP session configuration option (e.g., model, mode, context tier).
func (m *Manager) SetConfigOption(ctx context.Context, workspace, id string, req ConfigUpdateRequest) (*SessionDetail, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req.ConfigID = strings.TrimSpace(req.ConfigID)
	req.Value = strings.TrimSpace(req.Value)
	if req.ConfigID == "" || req.Value == "" {
		return nil, fmt.Errorf("%w: configId and value are required", ErrInvalidInput)
	}
	rt, err := m.lookupSession(workspace, id)
	if err != nil {
		return nil, err
	}

	rt.mu.Lock()
	if rt.summary.Status == StatusArchived {
		rt.mu.Unlock()
		return nil, fmt.Errorf("%w: cannot configure an archived session", ErrConflict)
	}
	isModel := strings.EqualFold(req.ConfigID, "model")
	isMode := strings.EqualFold(req.ConfigID, "mode")
	hasNativeMode := false
	for _, opt := range rt.configOptions {
		if strings.EqualFold(opt.Category, "mode") || strings.EqualFold(opt.ID, "mode") {
			hasNativeMode = true
		}
		if opt.ID == req.ConfigID {
			if strings.EqualFold(opt.Category, "model") {
				isModel = true
			} else if strings.EqualFold(opt.Category, "mode") {
				isMode = true
			}
		}
	}
	wasAutoApprove := rt.autoApprove
	isAgy := rt.summary.Agent == AgentAgy
	hasActiveTurn := rt.activeTurn != nil
	hasLiveClient := rt.client != nil

	// Host-managed permission bypass mode ("dangerously-skip-permissions"):
	// auto-approves all tool permission requests live across all agents (and
	// spawns agy with --dangerously-skip-permissions on future attaches).
	if isMode && strings.EqualFold(req.Value, ModeBypassPermissions) {
		rt.autoApprove = true
		rt.summary.AutoApprove = true
		rt.summary.Mode = ModeBypassPermissions
		rt.summary.UpdatedAt = time.Now().UTC()
		rt.lastActivity = rt.summary.UpdatedAt

		type pendingAutoReply struct {
			rpcID    json.RawMessage
			optionID string
		}
		var autoReplies []pendingAutoReply
		liveClient := rt.client
		if liveClient != nil && len(rt.pendingPerms) > 0 {
			for reqID, entry := range rt.pendingPerms {
				optID, cancelled, selErr := selectPermissionOption(entry.pending.Options, PermissionDecision{Decision: "allow_once"})
				if selErr != nil || cancelled {
					continue
				}
				delete(rt.pendingPerms, reqID)
				autoReplies = append(autoReplies, pendingAutoReply{
					rpcID:    entry.rpcID,
					optionID: optID,
				})
				m.emitEventLocked(rt, EventPermissionResolved, entry.pending.TurnID, map[string]any{
					"requestId": reqID,
					"turnId":    entry.pending.TurnID,
					"optionId":  optID,
					"decision":  "auto_approved",
				})
			}
			rt.summary.PendingApprovals = len(rt.pendingPerms)
			if rt.summary.Status == StatusWaitingApproval && rt.summary.PendingApprovals == 0 {
				if rt.summary.PendingElicitations > 0 {
					rt.summary.Status = StatusWaitingInput
				} else if rt.activeTurn != nil {
					rt.summary.Status = StatusWorking
				} else {
					rt.summary.Status = StatusIdle
				}
				m.emitEventLocked(rt, EventSessionStatus, "", map[string]any{
					"status": string(rt.summary.Status),
				})
			}
		}

		uiOpts := withBypassPermissionsMode(rt.configOptions, true)
		m.emitEventLocked(rt, EventConfigUpdated, "", map[string]any{
			"model":   rt.summary.Model,
			"mode":    rt.summary.Mode,
			"options": uiOpts,
		})
		sumCopy := cloneSummary(rt.summary)
		_ = m.store.UpsertSession(sumCopy)
		rt.mu.Unlock()

		for _, rep := range autoReplies {
			rep := rep
			go func() {
				_ = liveClient.ReplyResult(rep.rpcID, map[string]any{
					"outcome": map[string]any{
						"outcome":  "selected",
						"optionId": rep.optionID,
					},
				})
			}()
		}

		m.broadcastFleet("session.updated", &sumCopy)
		return m.GetSession(workspace, id, 0)
	}

	if isMode && wasAutoApprove {
		rt.autoApprove = false
		rt.summary.AutoApprove = false
	}

	// If the agent has no native ACP mode options, toggling back from
	// dangerously-skip-permissions to default is purely host-managed.
	if isMode && !hasNativeMode && wasAutoApprove && strings.EqualFold(req.Value, "default") {
		rt.summary.Mode = "default"
		rt.summary.UpdatedAt = time.Now().UTC()
		rt.lastActivity = rt.summary.UpdatedAt
		uiOpts := withBypassPermissionsMode(rt.configOptions, false)
		m.emitEventLocked(rt, EventConfigUpdated, "", map[string]any{
			"model":   rt.summary.Model,
			"mode":    rt.summary.Mode,
			"options": uiOpts,
		})
		sumCopy := cloneSummary(rt.summary)
		_ = m.store.UpsertSession(sumCopy)
		rt.mu.Unlock()

		if isAgy && !hasActiveTurn && hasLiveClient {
			m.stopRuntime(rt)
		}
		m.broadcastFleet("session.updated", &sumCopy)
		return m.GetSession(workspace, id, 0)
	}
	rt.mu.Unlock()

	// If agy was launched with --dangerously-skip-permissions and the user turns
	// permission bypass off while idle, recycle the process so permission prompts
	// are enforced again.
	if isMode && wasAutoApprove && isAgy && !hasActiveTurn && hasLiveClient {
		m.stopRuntime(rt)
	}

	client, nativeID, err := m.ensureAttached(ctx, rt)
	if err != nil {
		return nil, err
	}

	rt.mu.Lock()
	for _, opt := range rt.configOptions {
		if opt.ID == req.ConfigID {
			if strings.EqualFold(opt.Category, "model") {
				isModel = true
			} else if strings.EqualFold(opt.Category, "mode") {
				isMode = true
			}
			break
		}
	}
	rt.mu.Unlock()

	resRaw, err := client.Call(ctx, "session/set_config_option", map[string]any{
		"sessionId": nativeID,
		"configId":  req.ConfigID,
		"value":     req.Value,
	})
	if err != nil && ctx.Err() == nil {
		setCfgErr := err
		if isModel {
			var fallbackErr error
			resRaw, fallbackErr = client.Call(ctx, "session/set_model", map[string]any{
				"sessionId": nativeID,
				"modelId":   req.Value,
			})
			if fallbackErr != nil {
				return nil, fmt.Errorf("acp session/set_config_option failed (%w); fallback session/set_model failed: %v", setCfgErr, fallbackErr)
			}
			err = nil
		} else if isMode {
			var fallbackErr error
			resRaw, fallbackErr = client.Call(ctx, "session/set_mode", map[string]any{
				"sessionId": nativeID,
				"modeId":    req.Value,
			})
			if fallbackErr != nil {
				return nil, fmt.Errorf("acp session/set_config_option failed (%w); fallback session/set_mode failed: %v", setCfgErr, fallbackErr)
			}
			err = nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("acp session/set_config_option failed: %w", err)
	}

	var resMap map[string]any
	if len(resRaw) > 0 {
		_ = json.Unmarshal(resRaw, &resMap)
	}
	opts, model, mode := parseSessionConfig(resMap)

	rt.mu.Lock()
	if len(opts) > 0 {
		rt.configOptions = mergeConfigOptions(rt.configOptions, opts, model, mode)
	} else {
		updated := false
		for i := range rt.configOptions {
			if rt.configOptions[i].ID == req.ConfigID {
				rt.configOptions[i].Value = req.Value
				if strings.EqualFold(rt.configOptions[i].Category, "model") {
					model = req.Value
				} else if strings.EqualFold(rt.configOptions[i].Category, "mode") {
					mode = req.Value
				}
				updated = true
				break
			}
		}
		if !updated {
			if isModel {
				model = req.Value
			} else if isMode {
				mode = req.Value
			}
		}
	}
	if model == "" && isModel {
		model = req.Value
	}
	if mode == "" && isMode {
		mode = req.Value
	}
	if model != "" {
		rt.summary.Model = model
	}
	if mode != "" {
		rt.summary.Mode = mode
	}
	clearedError := false
	if rt.summary.Status == StatusFailed {
		rt.summary.Status = StatusIdle
		rt.summary.LastError = ""
		rt.summary.NeedsLogin = false
		rt.summary.LoginCommand = ""
		clearedError = true
		m.emitEventLocked(rt, EventSessionStatus, "", map[string]any{
			"status":       string(StatusIdle),
			"lastError":    "",
			"needsLogin":   false,
			"loginCommand": "",
		})
	} else if isModel && isModelNotFoundError(rt.summary.LastError) {
		rt.summary.LastError = ""
		clearedError = true
	}
	rt.summary.UpdatedAt = time.Now().UTC()
	rt.lastActivity = rt.summary.UpdatedAt
	cfgCopy := cloneConfigOptions(rt.configOptions)
	cfgEventData := map[string]any{
		"model":   rt.summary.Model,
		"mode":    rt.summary.Mode,
		"options": withBypassPermissionsMode(cfgCopy, rt.autoApprove),
	}
	if clearedError {
		cfgEventData["lastError"] = ""
		cfgEventData["needsLogin"] = rt.summary.NeedsLogin
		cfgEventData["loginCommand"] = rt.summary.LoginCommand
	}
	m.emitEventLocked(rt, EventConfigUpdated, "", cfgEventData)
	if len(cfgCopy) > 0 {
		_ = m.store.SaveConfigOptions(workspace, id, cfgCopy)
	}
	sumCopy := cloneSummary(rt.summary)
	_ = m.store.UpsertSession(sumCopy)
	rt.mu.Unlock()

	m.broadcastFleet("session.updated", &sumCopy)
	return m.GetSession(workspace, id, 0)
}

// GetDiff returns the live read-only Git status and capped diff for the session's workdir.
func (m *Manager) GetDiff(ctx context.Context, workspace, id string) (*DiffResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rt, err := m.lookupSession(workspace, id)
	if err != nil {
		return nil, err
	}
	rt.mu.Lock()
	workdir := rt.summary.Workdir
	rt.mu.Unlock()

	if m.diffRunner == nil {
		return &DiffResponse{Workdir: workdir}, nil
	}
	return m.diffRunner(ctx, workspace, workdir)
}

// ArchiveSession stops any live ACP child process and either archives the session
// (preserving history) or purges its index & journal completely when purge is true.
func (m *Manager) ArchiveSession(ctx context.Context, workspace, id string, purge bool) error {
	rt, err := m.lookupSession(workspace, id)
	if err != nil {
		return err
	}

	m.stopRuntime(rt)

	if purge {
		m.mu.Lock()
		delete(m.sessions, sessionKey(workspace, id))
		m.mu.Unlock()

		rt.mu.Lock()
		for subID, sub := range rt.subs {
			sub.once.Do(func() { close(sub.ch) })
			delete(rt.subs, subID)
		}
		rt.mu.Unlock()

		if err := m.store.DeleteSession(workspace, id); err != nil {
			return err
		}
		m.broadcastFleetID("session.purged", workspace, id, nil)
		return nil
	}

	now := time.Now().UTC()
	rt.mu.Lock()
	rt.summary.Status = StatusArchived
	rt.summary.ArchivedAt = &now
	rt.summary.UpdatedAt = now
	rt.summary.PendingApprovals = 0
	rt.summary.PendingElicitations = 0
	clear(rt.pendingPerms)
	clear(rt.pendingElicits)
	m.emitEventLocked(rt, EventSessionStatus, "", map[string]any{
		"status": string(StatusArchived),
	})
	sumCopy := cloneSummary(rt.summary)
	rt.mu.Unlock()

	if err := m.store.UpsertSession(sumCopy); err != nil {
		return err
	}
	m.broadcastFleet("session.archived", &sumCopy)
	return nil
}

// QueryMetrics delegates to the host store for aggregated idempotent metrics.
func (m *Manager) QueryMetrics(workspace string, agent AgentKind, days int) (MetricsSummary, error) {
	return m.store.QueryMetrics(workspace, agent, days)
}

// SubscribeSession replays all journal events with Seq > afterSeq and then streams
// live normalized events without gaps or duplicates.
func (m *Manager) SubscribeSession(workspace, id string, afterSeq int64) (<-chan NormalizedEvent, func(), error) {
	rt, err := m.lookupSession(workspace, id)
	if err != nil {
		return nil, nil, err
	}

	rt.mu.Lock()
	replayed, err := m.store.ReadEvents(workspace, id, afterSeq)
	if err != nil {
		rt.mu.Unlock()
		return nil, nil, err
	}
	bufSize := len(replayed) + 256
	sub := &sessionSub{
		ch: make(chan NormalizedEvent, bufSize),
	}
	for _, ev := range replayed {
		sub.ch <- ev
	}
	subID := m.nextSubID.Add(1)
	rt.subs[subID] = sub
	rt.mu.Unlock()

	unsub := func() {
		rt.mu.Lock()
		if existing, ok := rt.subs[subID]; ok {
			delete(rt.subs, subID)
			existing.once.Do(func() { close(existing.ch) })
		}
		rt.mu.Unlock()
	}
	return sub.ch, unsub, nil
}

// SubscribeFleet subscribes to lightweight fleet-wide status, attention, and metric updates.
func (m *Manager) SubscribeFleet() (<-chan FleetEvent, func()) {
	sub := &fleetSub{
		ch: make(chan FleetEvent, 128),
	}
	subID := m.nextSubID.Add(1)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		close(sub.ch)
		return sub.ch, func() {}
	}
	pendingAttention := 0
	for _, rt := range m.sessions {
		rt.mu.Lock()
		if rt.summary.Status.NeedsAttention() {
			pendingAttention++
		}
		rt.mu.Unlock()
	}
	sub.ch <- FleetEvent{
		Type:                  "fleet.snapshot",
		Timestamp:             time.Now().UTC(),
		PendingAttentionCount: pendingAttention,
	}
	m.fleetSubs[subID] = sub
	m.mu.Unlock()

	unsub := func() {
		m.mu.Lock()
		if existing, ok := m.fleetSubs[subID]; ok {
			delete(m.fleetSubs, subID)
			existing.once.Do(func() { close(existing.ch) })
		}
		m.mu.Unlock()
	}
	return sub.ch, unsub
}

// CloseWorkspace stops and reaps all live ACP child processes belonging to workspace,
// and cancels any in-flight discovery subprocesses for workspace.
func (m *Manager) CloseWorkspace(workspace string) {
	m.mu.Lock()
	var targets []*sessionRuntime
	for _, rt := range m.sessions {
		rt.mu.Lock()
		match := rt.summary.Workspace == workspace
		rt.mu.Unlock()
		if match {
			targets = append(targets, rt)
		}
	}
	var discoverCancels []context.CancelFunc
	for id, entry := range m.discoverCancels {
		if entry.workspace == workspace {
			discoverCancels = append(discoverCancels, entry.cancel)
			delete(m.discoverCancels, id)
		}
	}
	m.mu.Unlock()

	for _, cancel := range discoverCancels {
		cancel()
	}
	for _, rt := range targets {
		m.stopRuntime(rt)
	}
}

// CloseAll cleanly cancels and reaps all running ACP child processes, cancels in-flight
// discovery subprocesses, and closes subscribers.
func (m *Manager) CloseAll() {
	m.closeOnce.Do(func() {
		close(m.reaperStop)
		<-m.reaperDone

		m.mu.Lock()
		m.closed = true
		targets := make([]*sessionRuntime, 0, len(m.sessions))
		for _, rt := range m.sessions {
			targets = append(targets, rt)
		}
		discoverCancels := make([]context.CancelFunc, 0, len(m.discoverCancels))
		for id, entry := range m.discoverCancels {
			discoverCancels = append(discoverCancels, entry.cancel)
			delete(m.discoverCancels, id)
		}
		fleetSubs := m.fleetSubs
		m.fleetSubs = make(map[uint64]*fleetSub)
		m.mu.Unlock()

		for _, cancel := range discoverCancels {
			cancel()
		}
		for _, rt := range targets {
			m.stopRuntime(rt)
			rt.mu.Lock()
			for subID, sub := range rt.subs {
				sub.once.Do(func() { close(sub.ch) })
				delete(rt.subs, subID)
			}
			rt.mu.Unlock()
		}
		for _, sub := range fleetSubs {
			sub.once.Do(func() { close(sub.ch) })
		}
	})
}

func (m *Manager) stopRuntime(rt *sessionRuntime) {
	rt.mu.Lock()
	rt.stopping = true
	ws := rt.summary.Workspace
	id := rt.summary.ID
	cancel := rt.procCancel
	client := rt.client
	proc := rt.proc
	procDone := rt.procDone
	rt.client = nil
	rt.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if client != nil {
		_ = client.Close()
	}
	if proc != nil {
		_ = proc.Kill()
	}
	if procDone != nil {
		<-procDone
	}
	if client != nil {
		client.Wait()
	}
	if proc != nil {
		rt.mu.Lock()
		if rt.proc == proc {
			rt.proc = nil
			rt.procCancel = nil
			rt.procDone = nil
		}
		rt.mu.Unlock()
	}
	rt.wg.Wait()

	m.mu.RLock()
	tracked := m.sessions[sessionKey(ws, id)] == rt
	m.mu.RUnlock()
	if !tracked {
		return
	}

	var broadcastSum *SessionSummary
	rt.mu.Lock()
	if rt.summary.Status != StatusArchived {
		changed := false
		if len(rt.pendingPerms) > 0 || len(rt.pendingElicits) > 0 ||
			rt.summary.PendingApprovals != 0 || rt.summary.PendingElicitations != 0 {
			clear(rt.pendingPerms)
			clear(rt.pendingElicits)
			rt.summary.PendingApprovals = 0
			rt.summary.PendingElicitations = 0
			changed = true
		}
		switch rt.summary.Status {
		case StatusStarting, StatusWorking, StatusWaitingApproval, StatusWaitingInput:
			rt.summary.Status = StatusIdle
			rt.summary.UpdatedAt = time.Now().UTC()
			m.emitEventLocked(rt, EventSessionStatus, "", map[string]any{
				"status": string(StatusIdle),
			})
			changed = true
		default:
			if changed {
				rt.summary.UpdatedAt = time.Now().UTC()
			}
		}
		if changed {
			sumCopy := cloneSummary(rt.summary)
			_ = m.store.UpsertSession(sumCopy)
			broadcastSum = &sumCopy
		}
	}
	rt.mu.Unlock()

	if broadcastSum != nil {
		m.broadcastFleet("session.updated", broadcastSum)
	}
}

func (m *Manager) idleReaperLoop() {
	defer close(m.reaperDone)
	if m.idleTimeout <= 0 {
		<-m.reaperStop
		return
	}
	interval := m.idleTimeout / 4
	if interval < 100*time.Millisecond {
		interval = 100 * time.Millisecond
	}
	if interval > time.Minute {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-m.reaperStop:
			return
		case now := <-ticker.C:
			m.reapIdleProcesses(now)
		}
	}
}

func (m *Manager) reapIdleProcesses(now time.Time) {
	m.mu.RLock()
	runtimes := make([]*sessionRuntime, 0, len(m.sessions))
	for _, rt := range m.sessions {
		runtimes = append(runtimes, rt)
	}
	m.mu.RUnlock()

	for _, rt := range runtimes {
		rt.mu.Lock()
		isIdleLive := rt.client != nil && !rt.attaching && rt.summary.Status == StatusIdle && rt.activeTurn == nil && now.Sub(rt.lastActivity) >= m.idleTimeout
		rt.mu.Unlock()
		if isIdleLive {
			m.stopRuntime(rt)
		}
	}
}

func (m *Manager) findActiveTrackedByNativeLocked(workspace string, agentKind AgentKind, nativeID string) string {
	if nativeID == "" {
		return ""
	}
	var (
		bestID        string
		bestUpdatedAt time.Time
	)
	for _, rt := range m.sessions {
		rt.mu.Lock()
		match := rt.summary.Workspace == workspace &&
			rt.summary.Agent == agentKind &&
			rt.summary.NativeSessionID == nativeID &&
			rt.summary.Status != StatusArchived
		id := rt.summary.ID
		updatedAt := rt.summary.UpdatedAt
		rt.mu.Unlock()
		if !match {
			continue
		}
		if bestID == "" || updatedAt.After(bestUpdatedAt) || (updatedAt.Equal(bestUpdatedAt) && id < bestID) {
			bestID = id
			bestUpdatedAt = updatedAt
		}
	}
	return bestID
}

func (m *Manager) checkLimitsLocked(workspace string) error {
	var globalLive, wsLive int
	for _, rt := range m.sessions {
		rt.mu.Lock()
		live := rt.client != nil && !rt.attaching
		ws := rt.summary.Workspace
		rt.mu.Unlock()
		if live {
			globalLive++
			if ws == workspace {
				wsLive++
			}
		}
	}
	globalTotal := globalLive + m.startingTotal
	wsTotal := wsLive + m.startingByWorkspace[workspace]
	if wsTotal >= m.maxPerWorkspace {
		return fmt.Errorf("%w: workspace %q already has %d live agent sessions (max %d)", ErrLimitReached, workspace, wsTotal, m.maxPerWorkspace)
	}
	if globalTotal >= m.maxGlobal {
		return fmt.Errorf("%w: global live agent session limit reached (%d/%d)", ErrLimitReached, globalTotal, m.maxGlobal)
	}
	return nil
}

func (m *Manager) reserveSpawnSlotLocked(workspace string) error {
	if err := m.checkLimitsLocked(workspace); err != nil {
		return err
	}
	m.startingTotal++
	m.startingByWorkspace[workspace]++
	return nil
}

func (m *Manager) releaseSpawnSlotLocked(workspace string) {
	if m.startingTotal > 0 {
		m.startingTotal--
	}
	if n := m.startingByWorkspace[workspace]; n > 1 {
		m.startingByWorkspace[workspace] = n - 1
	} else {
		delete(m.startingByWorkspace, workspace)
	}
}

func (m *Manager) releaseSpawnSlot(workspace string) {
	m.mu.Lock()
	m.releaseSpawnSlotLocked(workspace)
	m.mu.Unlock()
}

func (m *Manager) lookupSession(workspace, id string) (*sessionRuntime, error) {
	if err := ValidateWorkspace(workspace); err != nil {
		return nil, err
	}
	if err := ValidateSessionID(id); err != nil {
		return nil, err
	}
	m.mu.RLock()
	rt, ok := m.sessions[sessionKey(workspace, id)]
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: session %s/%s not found", ErrNotFound, workspace, id)
	}
	return rt, nil
}

func (m *Manager) handleNotification(rt *sessionRuntime, method string, params json.RawMessage) {
	if method != "session/update" {
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(params, &payload); err != nil {
		return
	}
	update := asMap(payload["update"])
	if update == nil {
		update = payload
	}
	kind := strings.ToLower(strings.TrimSpace(firstString(update, "sessionUpdate", "type")))

	rt.mu.Lock()
	rt.lastActivity = time.Now().UTC()
	turnID := ""
	if rt.activeTurn != nil {
		turnID = rt.activeTurn.turnID
	} else if t := firstString(update, "turnId", "turn_id"); t != "" {
		turnID = t
	}

	// Check for attached usage metadata on any notification (e.g. agy _meta.antigravity.turnUsage).
	if kind != "usage_update" {
		if parsed, mode, ok := rt.driver.ParseUsage(payload); ok {
			m.recordUsageNotificationLocked(rt, turnID, parsed, mode)
		} else if parsed, mode, ok := rt.driver.ParseUsage(update); ok {
			m.recordUsageNotificationLocked(rt, turnID, parsed, mode)
		}
	}

	var broadcastSum *SessionSummary
	switch kind {
	case "agent_message_chunk":
		if rt.replaying && rt.suppressReplay {
			break
		}
		text := extractContentText(update)
		if text != "" {
			m.emitEventLocked(rt, EventMessageDelta, turnID, map[string]any{
				"turnId": turnID,
				"role":   "assistant",
				"text":   text,
			})
		}

	case "agent_thought_chunk":
		if rt.replaying && rt.suppressReplay {
			break
		}
		text := extractContentText(update)
		if text != "" {
			m.emitEventLocked(rt, EventMessageDelta, turnID, map[string]any{
				"turnId": turnID,
				"role":   "thinking",
				"text":   text,
			})
		}

	case "user_message_chunk":
		if rt.replaying && rt.suppressReplay {
			break
		}
		text := extractContentText(update)
		if text != "" {
			m.emitEventLocked(rt, EventMessageComplete, turnID, map[string]any{
				"turnId": turnID,
				"role":   "user",
				"text":   text,
			})
		}

	case "tool_call":
		if rt.replaying && rt.suppressReplay {
			break
		}
		toolCallID := firstString(update, "toolCallId", "id")
		toolKind := normalizeToolKind(firstString(update, "kind"))
		title := firstString(update, "title", "name")
		status := firstString(update, "status")
		if status == "" {
			status = "running"
		}
		if rt.activeTurn != nil && toolCallID != "" {
			if _, seen := rt.activeTurn.seenToolCalls[toolCallID]; !seen {
				rt.activeTurn.seenToolCalls[toolCallID] = toolKind
				rt.activeTurn.metrics.ToolCalls++
				rt.toolCounts[toolKind]++
			}
		} else if rt.activeTurn != nil {
			rt.activeTurn.metrics.ToolCalls++
			rt.toolCounts[toolKind]++
		}
		data := map[string]any{
			"turnId":     turnID,
			"toolCallId": toolCallID,
			"kind":       toolKind,
			"title":      title,
			"status":     status,
		}
		if rawIn, exists := update["rawInput"]; exists && rawIn != nil {
			data["input"] = rawIn
		}
		if diff := extractDiffFromContent(update["content"]); diff != "" {
			data["diff"] = diff
		}
		m.emitEventLocked(rt, EventToolStart, turnID, data)

	case "tool_call_update":
		if rt.replaying && rt.suppressReplay {
			break
		}
		toolCallID := firstString(update, "toolCallId", "id")
		toolKind := normalizeToolKind(firstString(update, "kind"))
		if toolKind == "other" && rt.activeTurn != nil && toolCallID != "" {
			if prevKind, ok := rt.activeTurn.seenToolCalls[toolCallID]; ok {
				toolKind = prevKind
			}
		}
		title := firstString(update, "title", "name")
		status := strings.ToLower(strings.TrimSpace(firstString(update, "status")))
		data := map[string]any{
			"turnId":     turnID,
			"toolCallId": toolCallID,
			"kind":       toolKind,
			"title":      title,
			"status":     status,
		}
		if rawOut, exists := update["rawOutput"]; exists && rawOut != nil {
			data["output"] = rawOut
		} else if txt := extractContentText(update); txt != "" {
			data["output"] = txt
		}
		if diff := extractDiffFromContent(update["content"]); diff != "" {
			data["diff"] = diff
		}
		var exitCode int64
		hasExitCode := false
		if ec, ok := asInt64(update["exitCode"]); ok {
			exitCode = ec
			hasExitCode = true
			data["exitCode"] = ec
		}

		isDone := status == "completed" || status == "failed" || status == "error" || status == "cancelled"
		if isDone {
			isErr := status == "failed" || status == "error" || (hasExitCode && exitCode != 0)
			if isErr && rt.activeTurn != nil {
				key := toolCallID
				if key == "" {
					key = fmt.Sprintf("anon-%d", len(rt.activeTurn.seenToolErrors))
				}
				if _, seen := rt.activeTurn.seenToolErrors[key]; !seen {
					rt.activeTurn.seenToolErrors[key] = struct{}{}
					rt.activeTurn.metrics.ToolErrors++
				}
			}
			m.emitEventLocked(rt, EventToolDone, turnID, data)
		} else {
			m.emitEventLocked(rt, EventToolUpdate, turnID, data)
		}

	case "usage_update":
		if parsed, mode, ok := rt.driver.ParseUsage(update); ok {
			m.recordUsageNotificationLocked(rt, turnID, parsed, mode)
			sumCopy := cloneSummary(rt.summary)
			broadcastSum = &sumCopy
		}

	case "current_mode_update":
		if mode := firstString(update, "currentModeId", "modeId", "mode"); mode != "" {
			updatedCfg := false
			for i := range rt.configOptions {
				if strings.EqualFold(rt.configOptions[i].Category, "mode") || strings.EqualFold(rt.configOptions[i].ID, "mode") {
					rt.configOptions[i].Value = mode
					updatedCfg = true
					break
				}
			}
			if rt.autoApprove {
				rt.summary.Mode = ModeBypassPermissions
			} else {
				rt.summary.Mode = mode
			}
			rt.summary.UpdatedAt = time.Now().UTC()
			cfgCopy := cloneConfigOptions(rt.configOptions)
			m.emitEventLocked(rt, EventConfigUpdated, turnID, map[string]any{
				"model":   rt.summary.Model,
				"mode":    rt.summary.Mode,
				"options": withBypassPermissionsMode(cfgCopy, rt.autoApprove),
			})
			if updatedCfg {
				_ = m.store.SaveConfigOptions(rt.summary.Workspace, rt.summary.ID, cfgCopy)
			}
			_ = m.store.UpsertSession(cloneSummary(rt.summary))
			sumCopy := cloneSummary(rt.summary)
			broadcastSum = &sumCopy
		}

	case "config_option_update", "config_options_update":
		opts, model, mode := parseSessionConfig(update)
		if len(opts) > 0 || model != "" || mode != "" {
			rt.configOptions = mergeConfigOptions(rt.configOptions, opts, model, mode)
		}
		if model != "" {
			rt.summary.Model = model
		}
		if mode != "" {
			rt.summary.Mode = mode
		}
		rt.summary.UpdatedAt = time.Now().UTC()
		cfgCopy := cloneConfigOptions(rt.configOptions)
		if rt.autoApprove {
			rt.summary.Mode = ModeBypassPermissions
		}
		m.emitEventLocked(rt, EventConfigUpdated, turnID, map[string]any{
			"model":   rt.summary.Model,
			"mode":    rt.summary.Mode,
			"options": withBypassPermissionsMode(cfgCopy, rt.autoApprove),
		})
		if len(cfgCopy) > 0 {
			_ = m.store.SaveConfigOptions(rt.summary.Workspace, rt.summary.ID, cfgCopy)
		}
		_ = m.store.UpsertSession(cloneSummary(rt.summary))
		sumCopy := cloneSummary(rt.summary)
		broadcastSum = &sumCopy
	}

	rt.mu.Unlock()

	if broadcastSum != nil {
		m.broadcastFleet("session.updated", broadcastSum)
	}
}

func (m *Manager) handleServerRequest(rt *sessionRuntime, rpcID json.RawMessage, method string, params json.RawMessage) {
	switch method {
	case "session/request_permission":
		m.handlePermissionRequest(rt, rpcID, params)
	case "elicitation/create":
		m.handleElicitationRequest(rt, rpcID, params)
	default:
		rt.mu.Lock()
		client := rt.client
		rt.mu.Unlock()
		if client != nil {
			go func() {
				_ = client.ReplyError(rpcID, -32601, fmt.Sprintf("unsupported client method %q", method))
			}()
		}
	}
}

func (m *Manager) handlePermissionRequest(rt *sessionRuntime, rpcID json.RawMessage, params json.RawMessage) {
	var payload map[string]any
	_ = json.Unmarshal(params, &payload)

	toolCall := asMap(payload["toolCall"])
	toolCallID := firstString(toolCall, "toolCallId", "id")
	kind := normalizeToolKind(firstString(toolCall, "kind"))
	summary := firstString(toolCall, "title", "summary", "name")
	if summary == "" {
		summary = firstString(payload, "summary", "title", "message")
	}
	if summary == "" {
		summary = "Approve tool execution"
	}

	command := ""
	readOnly := kind == "read" || kind == "search"
	if rawIn := asMap(toolCall["rawInput"]); rawIn != nil {
		command = firstString(rawIn, "command", "cmd")
		if ro, ok := asBool(rawIn["readOnly"]); ok {
			readOnly = ro
		}
	}
	if ro, ok := asBool(payload["readOnly"]); ok {
		readOnly = ro
	}
	diff := extractDiffFromContent(toolCall["content"])

	var options []PermissionOption
	if rawOpts, ok := payload["options"].([]any); ok {
		for _, item := range rawOpts {
			om := asMap(item)
			if om == nil {
				continue
			}
			optID := firstString(om, "optionId", "id")
			label := firstString(om, "name", "label")
			optKind := firstString(om, "kind")
			if optID == "" {
				continue
			}
			if label == "" {
				label = optID
			}
			options = append(options, PermissionOption{
				ID:    optID,
				Label: label,
				Kind:  optKind,
			})
		}
	}

	reqID := makeRequestID(rpcID)
	now := time.Now().UTC()

	rt.mu.Lock()
	turnID := ""
	if rt.activeTurn != nil {
		turnID = rt.activeTurn.turnID
	}

	// If session has AutoApprove enabled, automatically pick an allow option if available.
	if rt.autoApprove && rt.client != nil {
		if optID, cancelled, err := selectPermissionOption(options, PermissionDecision{Decision: "allow_once"}); err == nil && !cancelled {
			client := rt.client
			m.emitEventLocked(rt, EventPermissionResolved, turnID, map[string]any{
				"requestId": reqID,
				"turnId":    turnID,
				"optionId":  optID,
				"decision":  "auto_approved",
			})
			rt.mu.Unlock()
			go func() {
				_ = client.ReplyResult(rpcID, map[string]any{
					"outcome": map[string]any{
						"outcome":  "selected",
						"optionId": optID,
					},
				})
			}()
			return
		}
	}

	pending := PendingPermission{
		RequestID:  reqID,
		TurnID:     turnID,
		ToolCallID: toolCallID,
		Kind:       kind,
		ReadOnly:   readOnly,
		Summary:    summary,
		Command:    command,
		Diff:       diff,
		Options:    options,
		CreatedAt:  now,
	}
	rt.pendingPerms[reqID] = &pendingPermEntry{
		rpcID:   rpcID,
		pending: pending,
	}
	rt.summary.PendingApprovals = len(rt.pendingPerms)
	rt.summary.Status = StatusWaitingApproval
	rt.summary.UpdatedAt = now
	rt.lastActivity = now

	m.emitEventLocked(rt, EventPermissionRequest, turnID, map[string]any{
		"requestId":  reqID,
		"turnId":     turnID,
		"toolCallId": toolCallID,
		"kind":       kind,
		"readOnly":   readOnly,
		"summary":    summary,
		"command":    command,
		"diff":       diff,
		"options":    options,
	})
	m.emitEventLocked(rt, EventSessionStatus, turnID, map[string]any{
		"status": string(StatusWaitingApproval),
	})
	_ = m.store.UpsertSession(cloneSummary(rt.summary))
	sumCopy := cloneSummary(rt.summary)
	rt.mu.Unlock()

	m.broadcastFleet("session.attention", &sumCopy)
}

func (m *Manager) handleElicitationRequest(rt *sessionRuntime, rpcID json.RawMessage, params json.RawMessage) {
	var payload map[string]any
	_ = json.Unmarshal(params, &payload)

	msg := firstString(payload, "message", "prompt", "title")
	if msg == "" {
		msg = "Agent requested additional input"
	}
	schema := asMap(payload["requestedSchema"])
	if schema == nil {
		schema = asMap(payload["schema"])
	}

	reqID := makeRequestID(rpcID)
	now := time.Now().UTC()

	rt.mu.Lock()
	turnID := ""
	if rt.activeTurn != nil {
		turnID = rt.activeTurn.turnID
	}
	pending := PendingElicitation{
		RequestID: reqID,
		TurnID:    turnID,
		Message:   msg,
		Schema:    schema,
		CreatedAt: now,
	}
	rt.pendingElicits[reqID] = &pendingElicitEntry{
		rpcID:   rpcID,
		pending: pending,
	}
	rt.summary.PendingElicitations = len(rt.pendingElicits)
	if rt.summary.PendingApprovals == 0 {
		rt.summary.Status = StatusWaitingInput
	}
	rt.summary.UpdatedAt = now
	rt.lastActivity = now

	m.emitEventLocked(rt, EventElicitationRequest, turnID, map[string]any{
		"requestId": reqID,
		"turnId":    turnID,
		"message":   msg,
		"schema":    schema,
	})
	m.emitEventLocked(rt, EventSessionStatus, turnID, map[string]any{
		"status": string(rt.summary.Status),
	})
	_ = m.store.UpsertSession(cloneSummary(rt.summary))
	sumCopy := cloneSummary(rt.summary)
	rt.mu.Unlock()

	m.broadcastFleet("session.attention", &sumCopy)
}

func (m *Manager) handleTransportClose(rt *sessionRuntime, readErr error) {
	rt.mu.Lock()
	if rt.stopping {
		rt.mu.Unlock()
		return
	}
	client := rt.client
	proc := rt.proc
	procCancel := rt.procCancel
	procDone := rt.procDone
	rt.client = nil

	var reap func()
	if proc != nil || procCancel != nil || procDone != nil || client != nil {
		rt.wg.Add(1)
		reap = func() {
			go func() {
				defer rt.wg.Done()
				if procCancel != nil {
					procCancel()
				}
				if client != nil {
					_ = client.Close()
				}
				if proc != nil {
					_ = proc.Kill()
				}
				if procDone != nil {
					<-procDone
				}
				if client != nil {
					client.Wait()
				}
				if proc != nil {
					rt.mu.Lock()
					if rt.proc == proc {
						rt.proc = nil
						rt.procCancel = nil
						rt.procDone = nil
					}
					rt.mu.Unlock()
				}
			}()
		}
	}

	now := time.Now().UTC()
	rt.summary.PendingApprovals = 0
	rt.summary.PendingElicitations = 0
	clear(rt.pendingPerms)
	clear(rt.pendingElicits)

	if rt.summary.Status == StatusArchived {
		rt.mu.Unlock()
		if reap != nil {
			reap()
		}
		return
	}

	if rt.activeTurn != nil {
		// runPromptTurn will observe the closed transport, finalize the turn, and emit the failure event.
		rt.mu.Unlock()
		if reap != nil {
			reap()
		}
		return
	}

	stderr := ""
	if client != nil {
		stderr = client.Stderr()
	}
	errMsg := ""
	if readErr != nil {
		errMsg = readErr.Error()
	}
	needsLogin, loginCmd := rt.driver.ClassifyAuthError(stderr, errMsg)
	if needsLogin {
		cmdHint := rt.driver.LoginCommand(rt.summary.Workspace)
		if cmdHint == "" {
			cmdHint = loginCmd
		}
		rt.summary.NeedsLogin = true
		rt.summary.LoginCommand = cmdHint
		rt.summary.LastError = firstNonEmpty(errMsg, stderr, "authentication required")
		rt.summary.Status = StatusFailed
		m.emitEventLocked(rt, EventError, "", map[string]any{
			"message":      rt.summary.LastError,
			"needsLogin":   true,
			"loginCommand": cmdHint,
		})
	} else if readErr != nil {
		rt.summary.LastError = firstNonEmpty(errMsg, stderr, "agent process exited unexpectedly")
		rt.summary.Status = StatusFailed
		m.emitEventLocked(rt, EventError, "", map[string]any{
			"message": rt.summary.LastError,
		})
	} else {
		rt.summary.Status = StatusIdle
	}
	rt.summary.UpdatedAt = now
	m.emitEventLocked(rt, EventSessionStatus, "", map[string]any{
		"status": string(rt.summary.Status),
	})
	_ = m.store.UpsertSession(cloneSummary(rt.summary))
	sumCopy := cloneSummary(rt.summary)
	rt.mu.Unlock()

	if reap != nil {
		reap()
	}

	m.broadcastFleet("session.updated", &sumCopy)
}

func (m *Manager) recordUsageNotificationLocked(rt *sessionRuntime, turnID string, parsed TurnMetrics, mode string) {
	if rt.replaying {
		if parsed.Model != "" && rt.summary.Model == "" {
			rt.summary.Model = parsed.Model
		}
		if parsed.InputTokens > rt.baseCumInput {
			rt.baseCumInput = parsed.InputTokens
		}
		if parsed.OutputTokens > rt.baseCumOutput {
			rt.baseCumOutput = parsed.OutputTokens
		}
		if parsed.CachedReadTokens > rt.baseCumCached {
			rt.baseCumCached = parsed.CachedReadTokens
		}
		if parsed.ReasoningTokens > rt.baseCumReasoning {
			rt.baseCumReasoning = parsed.ReasoningTokens
		}
		if parsed.CostReported && parsed.CostUSD > rt.baseCumCost {
			rt.baseCumCost = parsed.CostUSD
		}
		if parsed.ContextUsed > 0 {
			rt.summary.Metrics.ContextUsed = parsed.ContextUsed
		}
		if parsed.ContextLimit > 0 {
			rt.summary.Metrics.ContextLimit = parsed.ContextLimit
		}
		return
	}

	if rt.activeTurn != nil {
		m.applyUsageToTurnLocked(rt, rt.activeTurn, parsed, mode)
		rt.turnsByID[rt.activeTurn.turnID] = rt.activeTurn.metrics
		m.recomputeSessionMetricsLocked(rt)
		_ = m.store.RecordTurnMetrics(rt.activeTurn.metrics)
		_ = m.store.UpsertSession(cloneSummary(rt.summary))
		m.emitEventLocked(rt, EventMetricsTurn, rt.activeTurn.turnID, metricsEventPayload(rt.activeTurn.metrics, mode))
		return
	}

	// Usage received outside an active turn (e.g., during session/load replay).
	if turnID == "" {
		turnID = "replay"
	}
	tm := parsed
	tm.SessionID = rt.summary.ID
	tm.TurnID = turnID
	tm.Workspace = rt.summary.Workspace
	tm.Agent = rt.summary.Agent
	if tm.Model == "" {
		tm.Model = rt.summary.Model
	}
	if tm.Timestamp.IsZero() {
		tm.Timestamp = time.Now().UTC()
	}
	rt.turnsByID[turnID] = tm
	m.recomputeSessionMetricsLocked(rt)
	_ = m.store.RecordTurnMetrics(tm)
	_ = m.store.UpsertSession(cloneSummary(rt.summary))
	m.emitEventLocked(rt, EventMetricsTurn, turnID, metricsEventPayload(tm, mode))
}

func (m *Manager) applyUsageToTurnLocked(rt *sessionRuntime, turn *turnAccumulator, parsed TurnMetrics, mode string) {
	if parsed.Model != "" {
		turn.metrics.Model = parsed.Model
		rt.summary.Model = parsed.Model
	}
	if parsed.ContextUsed > 0 {
		turn.metrics.ContextUsed = parsed.ContextUsed
	}
	if parsed.ContextLimit > 0 {
		turn.metrics.ContextLimit = parsed.ContextLimit
	}

	if mode == UsageModeDelta {
		turn.hasDeltaUsage = true
		turn.metrics.InputTokens = parsed.InputTokens
		turn.metrics.OutputTokens = parsed.OutputTokens
		turn.metrics.CachedReadTokens = parsed.CachedReadTokens
		turn.metrics.ReasoningTokens = parsed.ReasoningTokens
		if parsed.CostReported {
			turn.metrics.CostUSD = parsed.CostUSD
			turn.metrics.CostReported = true
		}
		return
	}

	// Cumulative mode: compute delta relative to the baseline at the start of this turn
	// so repeated cumulative notifications during the same turn overwrite instead of adding.
	if parsed.InputTokens > turn.cumInputSnapshot {
		turn.cumInputSnapshot = parsed.InputTokens
	}
	if parsed.OutputTokens > turn.cumOutSnapshot {
		turn.cumOutSnapshot = parsed.OutputTokens
	}
	if parsed.CachedReadTokens > turn.cumCacheSnapshot {
		turn.cumCacheSnapshot = parsed.CachedReadTokens
	}
	if parsed.ReasoningTokens > turn.cumReasSnapshot {
		turn.cumReasSnapshot = parsed.ReasoningTokens
	}
	if parsed.CostReported && parsed.CostUSD > turn.cumCostSnapshot {
		turn.cumCostSnapshot = parsed.CostUSD
	}

	if !turn.hasDeltaUsage {
		if parsed.InputTokens > 0 {
			turn.metrics.InputTokens = maxInt64(0, turn.cumInputSnapshot-rt.baseCumInput)
		}
		if parsed.OutputTokens > 0 {
			turn.metrics.OutputTokens = maxInt64(0, turn.cumOutSnapshot-rt.baseCumOutput)
		}
		if parsed.CachedReadTokens > 0 {
			turn.metrics.CachedReadTokens = maxInt64(0, turn.cumCacheSnapshot-rt.baseCumCached)
		}
		if parsed.ReasoningTokens > 0 {
			turn.metrics.ReasoningTokens = maxInt64(0, turn.cumReasSnapshot-rt.baseCumReasoning)
		}
	}
	if parsed.CostReported && (!turn.hasDeltaUsage || !turn.metrics.CostReported) {
		deltaCost := turn.cumCostSnapshot - rt.baseCumCost
		if deltaCost < 0 {
			deltaCost = 0
		}
		turn.metrics.CostUSD = deltaCost
		turn.metrics.CostReported = true
	}
}

func (m *Manager) finalizeTurnLocked(rt *sessionRuntime, turn *turnAccumulator) {
	// Advance cumulative baselines for the next turn.
	if turn.cumInputSnapshot > rt.baseCumInput {
		rt.baseCumInput = turn.cumInputSnapshot
	} else if turn.hasDeltaUsage {
		rt.baseCumInput += turn.metrics.InputTokens
	}
	if turn.cumOutSnapshot > rt.baseCumOutput {
		rt.baseCumOutput = turn.cumOutSnapshot
	} else if turn.hasDeltaUsage {
		rt.baseCumOutput += turn.metrics.OutputTokens
	}
	if turn.cumCacheSnapshot > rt.baseCumCached {
		rt.baseCumCached = turn.cumCacheSnapshot
	} else if turn.hasDeltaUsage {
		rt.baseCumCached += turn.metrics.CachedReadTokens
	}
	if turn.cumReasSnapshot > rt.baseCumReasoning {
		rt.baseCumReasoning = turn.cumReasSnapshot
	} else if turn.hasDeltaUsage {
		rt.baseCumReasoning += turn.metrics.ReasoningTokens
	}
	if turn.cumCostSnapshot > rt.baseCumCost {
		rt.baseCumCost = turn.cumCostSnapshot
	} else if turn.hasDeltaUsage && turn.metrics.CostReported {
		rt.baseCumCost += turn.metrics.CostUSD
	}

	rt.turnsByID[turn.turnID] = turn.metrics
	m.recomputeSessionMetricsLocked(rt)
	_ = m.store.RecordTurnMetrics(turn.metrics)

	mode := UsageModeCumulative
	if turn.hasDeltaUsage {
		mode = UsageModeDelta
	}
	m.emitEventLocked(rt, EventMetricsTurn, turn.turnID, metricsEventPayload(turn.metrics, mode))
}

func (m *Manager) recomputeSessionMetricsLocked(rt *sessionRuntime) {
	agg := SessionMetrics{
		ToolCounts: make(map[string]int, len(rt.toolCounts)),
	}
	for k, v := range rt.toolCounts {
		agg.ToolCounts[k] = v
	}

	var latestTS time.Time
	for _, t := range rt.turnsByID {
		agg.Turns++
		agg.InputTokens += t.InputTokens
		agg.OutputTokens += t.OutputTokens
		agg.CachedReadTokens += t.CachedReadTokens
		agg.ReasoningTokens += t.ReasoningTokens
		agg.DurationMS += t.DurationMS
		agg.ToolCalls += t.ToolCalls
		agg.ToolErrors += t.ToolErrors
		if t.CostReported {
			agg.CostUSD += t.CostUSD
			agg.CostReported = true
		}
		if (t.ContextUsed > 0 || t.ContextLimit > 0) && (!t.Timestamp.Before(latestTS) || (agg.ContextUsed == 0 && agg.ContextLimit == 0)) {
			latestTS = t.Timestamp
			if t.ContextUsed > 0 {
				agg.ContextUsed = t.ContextUsed
			}
			if t.ContextLimit > 0 {
				agg.ContextLimit = t.ContextLimit
			}
		}
	}
	rt.summary.Metrics = agg
}

func (m *Manager) recomputeWaitingStatusLocked(rt *sessionRuntime, turnID string) {
	if rt.summary.Status == StatusArchived {
		return
	}
	var next SessionStatus
	switch {
	case len(rt.pendingPerms) > 0:
		next = StatusWaitingApproval
	case len(rt.pendingElicits) > 0:
		next = StatusWaitingInput
	case rt.activeTurn != nil:
		next = StatusWorking
	default:
		next = StatusIdle
	}
	if rt.summary.Status != next {
		rt.summary.Status = next
		m.emitEventLocked(rt, EventSessionStatus, turnID, map[string]any{
			"status": string(next),
		})
	}
}

func (m *Manager) emitEventLocked(rt *sessionRuntime, eventType, turnID string, data map[string]any) error {
	nextSeq := rt.seq + 1
	ev := capEventPayload(NormalizedEvent{
		Seq:       nextSeq,
		Type:      eventType,
		Timestamp: time.Now().UTC(),
		TurnID:    turnID,
		Data:      data,
	}, MaxEventPayloadBytes)

	if err := m.store.AppendEvent(rt.summary.Workspace, rt.summary.ID, ev); err != nil {
		rt.summary.LastError = fmt.Sprintf("persist journal event %s: %v", eventType, err)
		rt.summary.UpdatedAt = time.Now().UTC()
		for subID, sub := range rt.subs {
			delete(rt.subs, subID)
			sub.once.Do(func() { close(sub.ch) })
		}
		return err
	}
	rt.seq = nextSeq

	for subID, sub := range rt.subs {
		select {
		case sub.ch <- ev:
		default:
			// Slow consumer overflow: close and unregister so EventSource reconnects
			// from its last delivered sequence without permanent Last-Event-ID gaps.
			delete(rt.subs, subID)
			sub.once.Do(func() { close(sub.ch) })
		}
	}
	return nil
}

func (m *Manager) broadcastFleet(eventType string, sum *SessionSummary) {
	ws, sid := "", ""
	if sum != nil {
		ws = sum.Workspace
		sid = sum.ID
	}
	m.broadcastFleetID(eventType, ws, sid, sum)
}

func (m *Manager) broadcastFleetID(eventType, workspace, sessionID string, sum *SessionSummary) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pendingAttention := 0
	for _, rt := range m.sessions {
		rt.mu.Lock()
		if rt.summary.Status.NeedsAttention() {
			pendingAttention++
		}
		rt.mu.Unlock()
	}

	ev := FleetEvent{
		Type:                  eventType,
		Timestamp:             time.Now().UTC(),
		Workspace:             workspace,
		SessionID:             sessionID,
		PendingAttentionCount: pendingAttention,
	}
	if sum != nil {
		copied := cloneSummary(*sum)
		ev.Workspace = copied.Workspace
		ev.SessionID = copied.ID
		ev.Session = &copied
	}
	for _, sub := range m.fleetSubs {
		select {
		case sub.ch <- ev:
		default:
		}
	}
}

func metricsEventPayload(tm TurnMetrics, mode string) map[string]any {
	return map[string]any{
		"turnId":           tm.TurnID,
		"usageMode":        mode,
		"inputTokens":      tm.InputTokens,
		"outputTokens":     tm.OutputTokens,
		"cachedReadTokens": tm.CachedReadTokens,
		"reasoningTokens":  tm.ReasoningTokens,
		"contextUsed":      tm.ContextUsed,
		"contextLimit":     tm.ContextLimit,
		"costUsd":          tm.CostUSD,
		"costReported":     tm.CostReported,
		"durationMs":       tm.DurationMS,
		"toolCalls":        tm.ToolCalls,
		"toolErrors":       tm.ToolErrors,
	}
}

func selectPermissionOption(options []PermissionOption, decision PermissionDecision) (optionID string, cancelled bool, err error) {
	if optID := strings.TrimSpace(decision.OptionID); optID != "" {
		if len(options) > 0 {
			for _, o := range options {
				if o.ID == optID {
					return optID, false, nil
				}
			}
			return "", false, fmt.Errorf("%w: unknown permission optionId %q", ErrInvalidInput, optID)
		}
		return optID, false, nil
	}

	dec := strings.ToLower(strings.TrimSpace(decision.Decision))
	if dec == "" {
		return "", false, fmt.Errorf("%w: either optionId or decision is required", ErrInvalidInput)
	}

	findByKind := func(kinds ...string) (string, bool) {
		for _, want := range kinds {
			for _, o := range options {
				if strings.EqualFold(o.Kind, want) || strings.EqualFold(o.ID, want) {
					return o.ID, true
				}
			}
		}
		return "", false
	}

	switch dec {
	case "allow_once", "allow":
		if id, ok := findByKind("allow_once", "allow", "allow_always", "allow_session"); ok {
			return id, false, nil
		}
		if len(options) > 0 {
			return options[0].ID, false, nil
		}
		return "allow_once", false, nil
	case "allow_session", "allow_always":
		if id, ok := findByKind("allow_always", "allow_session", "allow_once", "allow"); ok {
			return id, false, nil
		}
		if len(options) > 0 {
			return options[0].ID, false, nil
		}
		return "allow_always", false, nil
	case "deny", "reject", "reject_once", "reject_always", "cancel":
		if id, ok := findByKind("reject_once", "reject_always", "deny", "reject"); ok {
			return id, false, nil
		}
		return "", true, nil
	default:
		return "", false, fmt.Errorf("%w: unsupported permission decision %q", ErrInvalidInput, decision.Decision)
	}
}

func detectSteeringCapability(initRes map[string]any) bool {
	if initRes == nil {
		return false
	}
	caps := asMap(initRes["agentCapabilities"])
	if caps == nil {
		caps = initRes
	}
	if b, ok := asBool(caps["steering"]); ok && b {
		return true
	}
	if meta := asMap(caps["_meta"]); meta != nil {
		if b, ok := asBool(meta["steering"]); ok && b {
			return true
		}
		if asMap(meta["steering"]) != nil {
			return true
		}
	}
	if sc := asMap(caps["sessionCapabilities"]); sc != nil {
		if b, ok := asBool(sc["steering"]); ok && b {
			return true
		}
		if asMap(sc["steering"]) != nil {
			return true
		}
	}
	return false
}

func parseSessionConfig(res map[string]any) ([]ConfigOption, string, string) {
	if res == nil {
		return nil, "", ""
	}
	var (
		opts        []ConfigOption
		model       string
		mode        string
		hasModelOpt bool
		hasModeOpt  bool
	)
	if rawOpts, ok := res["configOptions"].([]any); ok {
		for _, item := range rawOpts {
			om := asMap(item)
			if om == nil {
				continue
			}
			co := ConfigOption{
				ID:       firstString(om, "id", "configId"),
				Name:     firstString(om, "name", "label"),
				Category: firstString(om, "category"),
				Value:    firstString(om, "currentValue", "value"),
			}
			if rawChoices, ok := om["options"].([]any); ok {
				for _, ci := range rawChoices {
					cm := asMap(ci)
					if cm == nil {
						continue
					}
					val := firstString(cm, "value", "id")
					lbl := firstString(cm, "name", "label")
					if lbl == "" {
						lbl = val
					}
					co.Options = append(co.Options, ConfigChoice{
						Value:       val,
						Label:       lbl,
						Description: firstString(cm, "description"),
					})
				}
			}
			if co.ID != "" {
				opts = append(opts, co)
				if strings.EqualFold(co.Category, "model") || strings.EqualFold(co.ID, "model") {
					hasModelOpt = true
					if co.Value != "" {
						model = co.Value
					}
				}
				if strings.EqualFold(co.Category, "mode") || strings.EqualFold(co.ID, "mode") {
					hasModeOpt = true
					if co.Value != "" {
						mode = co.Value
					}
				}
			}
		}
	}
	if modelsMap := asMap(res["models"]); modelsMap != nil {
		currentModelID := firstString(modelsMap, "currentModelId", "current", "model")
		if currentModelID != "" && model == "" {
			model = currentModelID
		}
		if !hasModelOpt {
			if rawModels, ok := modelsMap["availableModels"].([]any); ok && len(rawModels) > 0 {
				choices := make([]ConfigChoice, 0, len(rawModels))
				for _, item := range rawModels {
					cm := asMap(item)
					if cm == nil {
						continue
					}
					val := firstString(cm, "modelId", "id", "value")
					if val == "" {
						continue
					}
					lbl := firstString(cm, "name", "label", "modelId", "id", "value")
					choices = append(choices, ConfigChoice{
						Value:       val,
						Label:       lbl,
						Description: firstString(cm, "description"),
					})
				}
				if len(choices) > 0 {
					opts = append(opts, ConfigOption{
						ID:       "model",
						Name:     "Model",
						Category: "model",
						Value:    currentModelID,
						Options:  choices,
					})
				}
			}
		}
	}
	if modesMap := asMap(res["modes"]); modesMap != nil {
		currentModeID := firstString(modesMap, "currentModeId", "current", "mode")
		if currentModeID != "" && mode == "" {
			mode = currentModeID
		}
		if !hasModeOpt {
			if rawModes, ok := modesMap["availableModes"].([]any); ok && len(rawModes) > 0 {
				choices := make([]ConfigChoice, 0, len(rawModes))
				for _, item := range rawModes {
					cm := asMap(item)
					if cm == nil {
						continue
					}
					val := firstString(cm, "id", "modeId", "value")
					if val == "" {
						continue
					}
					lbl := firstString(cm, "name", "label", "id", "modeId", "value")
					choices = append(choices, ConfigChoice{
						Value:       val,
						Label:       lbl,
						Description: firstString(cm, "description"),
					})
				}
				if len(choices) > 0 {
					opts = append(opts, ConfigOption{
						ID:       "mode",
						Name:     "Mode",
						Category: "mode",
						Value:    currentModeID,
						Options:  choices,
					})
				}
			}
		}
	}
	if model == "" {
		model = firstString(res, "model", "modelId")
	}
	if mode == "" {
		mode = firstString(res, "mode", "currentModeId")
	}
	return opts, model, mode
}

func extractContentText(m map[string]any) string {
	if m == nil {
		return ""
	}
	if s, ok := m["text"].(string); ok && s != "" {
		return s
	}
	if c := asMap(m["content"]); c != nil {
		if s, ok := c["text"].(string); ok {
			return s
		}
	}
	if arr, ok := m["content"].([]any); ok {
		var sb strings.Builder
		for _, item := range arr {
			if cm := asMap(item); cm != nil {
				if s, ok := cm["text"].(string); ok {
					sb.WriteString(s)
				} else if inner := asMap(cm["content"]); inner != nil {
					if s, ok := inner["text"].(string); ok {
						sb.WriteString(s)
					}
				}
			}
		}
		return sb.String()
	}
	return ""
}

func extractDiffFromContent(raw any) string {
	arr, ok := raw.([]any)
	if !ok {
		if cm := asMap(raw); cm != nil {
			if d, ok := cm["diff"].(string); ok {
				return d
			}
		}
		return ""
	}
	var parts []string
	for _, item := range arr {
		cm := asMap(item)
		if cm == nil {
			continue
		}
		if strings.EqualFold(firstString(cm, "type"), "diff") {
			if d, ok := cm["diff"].(string); ok && d != "" {
				parts = append(parts, d)
				continue
			}
			p := firstString(cm, "path")
			oldT, _ := cm["oldText"].(string)
			newT, _ := cm["newText"].(string)
			if p != "" || oldT != "" || newT != "" {
				parts = append(parts, fmt.Sprintf("--- %s\n+++ %s\n-%s\n+%s", p, p, oldT, newT))
			}
		}
	}
	return strings.Join(parts, "\n")
}

func normalizeToolKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "read", "fetch":
		return "read"
	case "edit", "write", "delete", "move":
		return "edit"
	case "execute", "shell", "bash", "terminal", "command":
		return "execute"
	case "search", "grep", "find", "glob":
		return "search"
	case "mcp":
		return "mcp"
	default:
		return "other"
	}
}

func generateSessionID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func makeRequestID(rpcID json.RawMessage) string {
	var s string
	if err := json.Unmarshal(rpcID, &s); err == nil && s != "" {
		return s
	}
	var n int64
	if err := json.Unmarshal(rpcID, &n); err == nil {
		return "req-" + strconv.FormatInt(n, 10)
	}
	if id, err := generateSessionID(); err == nil {
		return "req-" + id
	}
	return "req-0"
}

func deriveTitle(agent AgentKind, prompt string) string {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return fmt.Sprintf("%s session", agent)
	}
	if idx := strings.IndexAny(trimmed, "\r\n"); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	if len(trimmed) > 80 {
		return strings.TrimSpace(trimmed[:80]) + "..."
	}
	return trimmed
}

func cloneSummary(s SessionSummary) SessionSummary {
	out := s
	if s.ArchivedAt != nil {
		t := *s.ArchivedAt
		out.ArchivedAt = &t
	}
	if s.Metrics.ToolCounts != nil {
		tc := make(map[string]int, len(s.Metrics.ToolCounts))
		for k, v := range s.Metrics.ToolCounts {
			tc[k] = v
		}
		out.Metrics.ToolCounts = tc
	}
	return out
}

func cloneConfigOptions(opts []ConfigOption) []ConfigOption {
	out := make([]ConfigOption, len(opts))
	for i, o := range opts {
		out[i] = o
		if len(o.Options) > 0 {
			out[i].Options = make([]ConfigChoice, len(o.Options))
			copy(out[i].Options, o.Options)
		}
	}
	return out
}

func isModelNotFoundError(msg string) bool {
	lower := strings.ToLower(strings.TrimSpace(msg))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "unknown model") || strings.Contains(lower, "model not found")
}

func isSameConfigOption(a, b ConfigOption) bool {
	if a.ID != "" && b.ID != "" && a.ID == b.ID {
		return true
	}
	aIsModel := strings.EqualFold(a.Category, "model") || strings.EqualFold(a.ID, "model")
	bIsModel := strings.EqualFold(b.Category, "model") || strings.EqualFold(b.ID, "model")
	if aIsModel && bIsModel {
		return true
	}
	aIsMode := strings.EqualFold(a.Category, "mode") || strings.EqualFold(a.ID, "mode")
	bIsMode := strings.EqualFold(b.Category, "mode") || strings.EqualFold(b.ID, "mode")
	return aIsMode && bIsMode
}

// mergeConfigOptions merges incoming ACP config options into cached options,
// preserving cached choice lists for categories omitted or returned without choices.
func mergeConfigOptions(existing, incoming []ConfigOption, model, mode string) []ConfigOption {
	out := cloneConfigOptions(existing)
	matchedModel := false
	matchedMode := false

	for _, inc := range incoming {
		idx := -1
		for i := range out {
			if isSameConfigOption(out[i], inc) {
				idx = i
				break
			}
		}
		if idx >= 0 {
			if inc.ID != "" {
				out[idx].ID = inc.ID
			}
			if inc.Name != "" {
				out[idx].Name = inc.Name
			}
			if inc.Category != "" {
				out[idx].Category = inc.Category
			}
			if inc.Value != "" {
				out[idx].Value = inc.Value
			}
			if len(inc.Options) > 0 {
				choices := make([]ConfigChoice, len(inc.Options))
				copy(choices, inc.Options)
				out[idx].Options = choices
			}
		} else {
			cloned := inc
			if len(inc.Options) > 0 {
				cloned.Options = make([]ConfigChoice, len(inc.Options))
				copy(cloned.Options, inc.Options)
			}
			out = append(out, cloned)
			idx = len(out) - 1
		}
		if strings.EqualFold(out[idx].Category, "model") || strings.EqualFold(out[idx].ID, "model") {
			matchedModel = true
		}
		if strings.EqualFold(out[idx].Category, "mode") || strings.EqualFold(out[idx].ID, "mode") {
			matchedMode = true
		}
	}

	if model != "" && !matchedModel {
		for i := range out {
			if strings.EqualFold(out[i].Category, "model") || strings.EqualFold(out[i].ID, "model") {
				out[i].Value = model
				break
			}
		}
	}
	if mode != "" && !matchedMode {
		for i := range out {
			if strings.EqualFold(out[i].Category, "mode") || strings.EqualFold(out[i].ID, "mode") {
				out[i].Value = mode
				break
			}
		}
	}
	return out
}

func withBypassPermissionsMode(opts []ConfigOption, autoApprove bool) []ConfigOption {
	out := cloneConfigOptions(opts)
	bypassChoice := ConfigChoice{
		Value:       ModeBypassPermissions,
		Label:       "Skip permissions",
		Description: "Auto-approve all tool permission requests without prompting",
	}
	for i := range out {
		if strings.EqualFold(out[i].Category, "mode") || strings.EqualFold(out[i].ID, "mode") {
			hasBypass := false
			for _, c := range out[i].Options {
				if strings.EqualFold(c.Value, ModeBypassPermissions) {
					hasBypass = true
					break
				}
			}
			if !hasBypass {
				out[i].Options = append(out[i].Options, bypassChoice)
			}
			if autoApprove {
				out[i].Value = ModeBypassPermissions
			}
			return out
		}
	}
	val := "default"
	if autoApprove {
		val = ModeBypassPermissions
	}
	out = append(out, ConfigOption{
		ID:       "mode",
		Name:     "Mode",
		Category: "mode",
		Value:    val,
		Options: []ConfigChoice{
			{
				Value:       "default",
				Label:       "Default",
				Description: "Ask before edits and commands, per your permission settings.",
			},
			bypassChoice,
		},
	})
	return out
}

func clonePendingPermission(p PendingPermission) PendingPermission {
	out := p
	if p.Options != nil {
		out.Options = make([]PermissionOption, len(p.Options))
		copy(out.Options, p.Options)
	}
	return out
}

func clonePendingElicitation(e PendingElicitation) PendingElicitation {
	out := e
	if e.Schema != nil {
		out.Schema = capMap(e.Schema, MaxEventPayloadBytes)
	}
	return out
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
