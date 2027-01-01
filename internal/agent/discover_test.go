package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type discoverFakeProc struct {
	c2sR *io.PipeReader
	c2sW *io.PipeWriter
	s2cR *io.PipeReader
	s2cW *io.PipeWriter
	errR *io.PipeReader
	errW *io.PipeWriter

	writeMu sync.Mutex
	stopped chan struct{}
	done    chan struct{}
	once    sync.Once

	killed atomic.Bool

	opts discoverFakeOpts

	mu               sync.Mutex
	initParams       map[string]any
	listParams       map[string]any
	loadParams       map[string]any
	seenList         bool
	seenLoad         bool
	onListInvoked    func()
	waitBeforeReturn chan struct{}
}

type discoverFakeOpts struct {
	nativeID      string
	sessions      []map[string]any
	listErrCode   int
	listErrMsg    string
	stderrMsg     string
	initErrMsg    string
	onListInvoked func()
	blockList     chan struct{}
}

func newDiscoverFakeProc(opts discoverFakeOpts) *discoverFakeProc {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	errR, errW := io.Pipe()
	if opts.nativeID == "" {
		opts.nativeID = "nat-default"
	}
	p := &discoverFakeProc{
		c2sR:             c2sR,
		c2sW:             c2sW,
		s2cR:             s2cR,
		s2cW:             s2cW,
		errR:             errR,
		errW:             errW,
		stopped:          make(chan struct{}),
		done:             make(chan struct{}),
		opts:             opts,
		onListInvoked:    opts.onListInvoked,
		waitBeforeReturn: opts.blockList,
	}
	go p.serve()
	return p
}

func (p *discoverFakeProc) Stdin() io.WriteCloser { return p.c2sW }
func (p *discoverFakeProc) Stdout() io.Reader     { return p.s2cR }
func (p *discoverFakeProc) Stderr() io.Reader     { return p.errR }
func (p *discoverFakeProc) Wait() error {
	<-p.done
	return nil
}

func (p *discoverFakeProc) Kill() error {
	p.once.Do(func() {
		p.killed.Store(true)
		close(p.stopped)
		_ = p.c2sW.Close()
		_ = p.c2sR.Close()
		_ = p.s2cW.Close()
		_ = p.errW.Close()
	})
	return nil
}

func (p *discoverFakeProc) send(v any) {
	b, _ := json.Marshal(v)
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_, _ = p.s2cW.Write(append(b, '\n'))
}

func (p *discoverFakeProc) serve() {
	defer close(p.done)
	defer p.s2cW.Close()
	defer p.errW.Close()

	scanner := bufio.NewScanner(p.c2sR)
	scanner.Buffer(make([]byte, 64*1024), MaxScannerBufferBytes)
	for scanner.Scan() {
		var msg map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			continue
		}
		method, _ := msg["method"].(string)
		params := asMap(msg["params"])
		switch method {
		case "initialize":
			p.mu.Lock()
			p.initParams = params
			p.mu.Unlock()
			if p.opts.initErrMsg != "" {
				if p.opts.stderrMsg != "" {
					_, _ = p.errW.Write([]byte(p.opts.stderrMsg + "\n"))
				}
				p.send(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg["id"],
					"error": map[string]any{
						"code":    -32000,
						"message": p.opts.initErrMsg,
					},
				})
				continue
			}
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result": map[string]any{
					"protocolVersion":   1,
					"agentCapabilities": map[string]any{"loadSession": true},
				},
			})

		case "session/list":
			p.mu.Lock()
			p.seenList = true
			p.listParams = params
			p.mu.Unlock()
			if p.onListInvoked != nil {
				p.onListInvoked()
			}
			if p.waitBeforeReturn != nil {
				select {
				case <-p.waitBeforeReturn:
				case <-p.stopped:
					return
				case <-p.done:
					return
				}
			}
			if p.opts.listErrMsg != "" {
				if p.opts.stderrMsg != "" {
					_, _ = p.errW.Write([]byte(p.opts.stderrMsg + "\n"))
				}
				code := p.opts.listErrCode
				if code == 0 {
					code = -32000
				}
				p.send(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg["id"],
					"error": map[string]any{
						"code":    code,
						"message": p.opts.listErrMsg,
					},
				})
				continue
			}
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result": map[string]any{
					"sessions": p.opts.sessions,
				},
			})

		case "session/new":
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result": map[string]any{
					"sessionId": p.opts.nativeID,
				},
			})

		case "session/load":
			p.mu.Lock()
			p.seenLoad = true
			p.loadParams = params
			p.mu.Unlock()
			sid := firstString(params, "sessionId")
			if sid == "" {
				sid = p.opts.nativeID
			}
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result": map[string]any{
					"sessionId": sid,
				},
			})
		}
	}
}

type discoverFakeSpawner struct {
	mu      sync.Mutex
	spawnFn func(workspace, workdir string, argv []string) (*discoverFakeProc, error)
	records []discoverSpawnRecord
}

type discoverSpawnRecord struct {
	workspace string
	workdir   string
	argv      []string
	proc      *discoverFakeProc
}

func (s *discoverFakeSpawner) Spawn(_ context.Context, workspace, workdir string, argv []string) (Process, error) {
	proc, err := s.spawnFn(workspace, workdir, argv)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.records = append(s.records, discoverSpawnRecord{
		workspace: workspace,
		workdir:   workdir,
		argv:      append([]string(nil), argv...),
		proc:      proc,
	})
	s.mu.Unlock()
	return proc, nil
}

func (s *discoverFakeSpawner) snapshot() []discoverSpawnRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]discoverSpawnRecord, len(s.records))
	copy(cp, s.records)
	return cp
}

func TestDiscoverSessionsConcurrentMultiAgentAndPartialFailure(t *testing.T) {
	t.Parallel()

	// Barrier proves opencode and agy execute concurrently: both must reach session/list
	// before either is allowed to reply.
	var arrived atomic.Int32
	release := make(chan struct{})
	onArrive := func() {
		if arrived.Add(1) == 2 {
			close(release)
		}
	}

	spawner := &discoverFakeSpawner{
		spawnFn: func(workspace, workdir string, argv []string) (*discoverFakeProc, error) {
			if len(argv) == 0 {
				return nil, errors.New("empty argv")
			}
			switch argv[0] {
			case "opencode":
				return newDiscoverFakeProc(discoverFakeOpts{
					nativeID:      "oc-tracked",
					onListInvoked: onArrive,
					blockList:     release,
					sessions: []map[string]any{
						{
							"sessionId": "oc-tracked",
							"cwd":       "/workspace/projects/app",
							"title":     "OpenCode Active",
							"updatedAt": "2027-01-01T19:34:34.500Z",
						},
						{
							"sessionId": "oc-tie",
							"cwd":       "/workspace",
							"title":     "Tie Break OpenCode",
							"updatedAt": "2027-01-01T19:00:00Z",
						},
						{
							"sessionId": "oc-fallback",
							"cwd":       "",
							"title":     "",
							"updatedAt": "",
						},
					},
				}), nil
			case "agy":
				return newDiscoverFakeProc(discoverFakeOpts{
					nativeID:      "agy-archived",
					onListInvoked: onArrive,
					blockList:     release,
					sessions: []map[string]any{
						{
							"sessionId": "agy-archived",
							"cwd":       "/workspace/projects/web",
							"title":     "Agy Archived Only",
							"updatedAt": "2027-01-01T20:00:00Z",
						},
						{
							"sessionId": "agy-tie",
							"cwd":       "/workspace",
							"title":     "Tie Break Agy",
							"updatedAt": "2027-01-01T19:00:00Z",
						},
					},
				}), nil
			case "copilot":
				return newDiscoverFakeProc(discoverFakeOpts{
					listErrCode: 401,
					listErrMsg:  "not logged in",
					stderrMsg:   "please sign in with copilot auth",
				}), nil
			default:
				return nil, errors.New("unexpected agent command")
			}
		},
	}

	mgr, err := NewManager(ManagerOptions{
		BaseDir:     t.TempDir(),
		Spawner:     spawner,
		IdleTimeout: -1,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(mgr.CloseAll)

	// Seed tracked sessions:
	// 1. opencode "oc-tracked": create one, archive it, then create an active one -> active must win TrackedID!
	archivedOC, err := mgr.LaunchSession(context.Background(), "demo", LaunchRequest{
		Agent:          "opencode",
		ResumeNativeID: "oc-tracked",
		Title:          "Old Archived OC",
	})
	if err != nil {
		t.Fatalf("LaunchSession archivedOC: %v", err)
	}
	if err := mgr.ArchiveSession(context.Background(), "demo", archivedOC.ID, false); err != nil {
		t.Fatalf("ArchiveSession archivedOC: %v", err)
	}
	activeOC, err := mgr.LaunchSession(context.Background(), "demo", LaunchRequest{
		Agent:          "opencode",
		ResumeNativeID: "oc-tracked",
		Title:          "Active OC",
	})
	if err != nil {
		t.Fatalf("LaunchSession activeOC: %v", err)
	}

	// 2. agy "agy-archived": only an archived tracked session -> should fallback to archived TrackedID!
	archivedAgy, err := mgr.LaunchSession(context.Background(), "demo", LaunchRequest{
		Agent:          "agy",
		ResumeNativeID: "agy-archived",
		Title:          "Archived Agy",
	})
	if err != nil {
		t.Fatalf("LaunchSession archivedAgy: %v", err)
	}
	if err := mgr.ArchiveSession(context.Background(), "demo", archivedAgy.ID, false); err != nil {
		t.Fatalf("ArchiveSession archivedAgy: %v", err)
	}

	spawnsBefore := len(spawner.snapshot())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := mgr.DiscoverSessions(ctx, "demo", "")
	if err != nil {
		t.Fatalf("DiscoverSessions: %v", err)
	}

	// Copilot failed partially without failing the whole discovery call.
	if len(res.Errors) != 1 || res.Errors["copilot"] == "" {
		t.Fatalf("expected partial error for copilot only, got %+v", res.Errors)
	}

	// Expect 5 sessions total, sorted newest-first, tie-broken by Agent then NativeSessionID, zero-time last.
	if len(res.Sessions) != 5 {
		t.Fatalf("expected 5 discovered sessions, got %d: %+v", len(res.Sessions), res.Sessions)
	}

	wantOrder := []struct {
		agent     AgentKind
		nativeID  string
		title     string
		workdir   string
		trackedID string
		zeroTime  bool
	}{
		{AgentAgy, "agy-archived", "Agy Archived Only", "/workspace/projects/web", archivedAgy.ID, false},
		{AgentOpenCode, "oc-tracked", "OpenCode Active", "/workspace/projects/app", activeOC.ID, false},
		{AgentAgy, "agy-tie", "Tie Break Agy", "/workspace", "", false},
		{AgentOpenCode, "oc-tie", "Tie Break OpenCode", "/workspace", "", false},
		{AgentOpenCode, "oc-fallback", "oc-fallback", "/workspace", "", true},
	}

	for i, want := range wantOrder {
		got := res.Sessions[i]
		if got.Workspace != "demo" || got.Agent != want.agent || got.NativeSessionID != want.nativeID ||
			got.Title != want.title || got.Workdir != want.workdir || got.TrackedID != want.trackedID {
			t.Fatalf("session[%d] mismatch:\n got=%+v\nwant=%+v", i, got, want)
		}
		if want.zeroTime != got.UpdatedAt.IsZero() {
			t.Fatalf("session[%d] UpdatedAt.IsZero() = %v, want %v (ts=%v)", i, got.UpdatedAt.IsZero(), want.zeroTime, got.UpdatedAt)
		}
	}

	// Verify discovery spawns used /workspace, sent empty params {} to session/list (no cwd filter),
	// and closed/killed all temporary processes on exit.
	discoverRecords := spawner.snapshot()[spawnsBefore:]
	if len(discoverRecords) != 3 {
		t.Fatalf("expected 3 discovery spawns, got %d", len(discoverRecords))
	}
	for _, rec := range discoverRecords {
		if rec.workdir != "/workspace" {
			t.Fatalf("expected discovery spawn workdir=/workspace, got %q", rec.workdir)
		}
		if !rec.proc.killed.Load() {
			t.Fatalf("expected discovery process for %v to be closed/killed", rec.argv)
		}
		rec.proc.mu.Lock()
		seenList := rec.proc.seenList
		listParams := rec.proc.listParams
		rec.proc.mu.Unlock()
		if !seenList {
			t.Fatalf("expected session/list to be called for %v", rec.argv)
		}
		if len(listParams) != 0 {
			t.Fatalf("expected empty params {} for session/list on %v, got %+v", rec.argv, listParams)
		}
	}
}

func TestDiscoverSessionsFilterAndValidation(t *testing.T) {
	t.Parallel()

	spawner := &discoverFakeSpawner{
		spawnFn: func(workspace, workdir string, argv []string) (*discoverFakeProc, error) {
			return newDiscoverFakeProc(discoverFakeOpts{
				sessions: []map[string]any{},
			}), nil
		},
	}

	mgr, err := NewManager(ManagerOptions{
		BaseDir:     t.TempDir(),
		Spawner:     spawner,
		IdleTimeout: -1,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(mgr.CloseAll)

	if _, err := mgr.DiscoverSessions(context.Background(), "../bad", ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid workspace, got %v", err)
	}
	if _, err := mgr.DiscoverSessions(context.Background(), "demo", "invalid-agent"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid agent filter, got %v", err)
	}

	res, err := mgr.DiscoverSessions(context.Background(), "demo", AgentAgy)
	if err != nil {
		t.Fatalf("DiscoverSessions filtered: %v", err)
	}
	if res.Sessions == nil || len(res.Sessions) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", res.Sessions)
	}
	if res.Errors != nil {
		t.Fatalf("expected nil Errors map when all succeed, got %+v", res.Errors)
	}
	recs := spawner.snapshot()
	if len(recs) != 1 || recs[0].argv[0] != "agy" {
		t.Fatalf("expected only agy to be spawned for filterAgent=agy, got %d spawns", len(recs))
	}
}

func TestLaunchSessionResumeDeduplicationAndLoadParams(t *testing.T) {
	t.Parallel()

	spawner := &discoverFakeSpawner{
		spawnFn: func(workspace, workdir string, argv []string) (*discoverFakeProc, error) {
			return newDiscoverFakeProc(discoverFakeOpts{
				nativeID: "nat-resume-1",
			}), nil
		},
	}

	mgr, err := NewManager(ManagerOptions{
		BaseDir:         t.TempDir(),
		Spawner:         spawner,
		MaxPerWorkspace: 1, // Even at max=1, deduplicated resume must succeed without spawning!
		IdleTimeout:     -1,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(mgr.CloseAll)

	first, err := mgr.LaunchSession(context.Background(), "demo", LaunchRequest{
		Agent:          "opencode",
		Title:          "Custom Resume Title",
		Workdir:        "/workspace/projects/app",
		ResumeNativeID: "nat-resume-1",
	})
	if err != nil {
		t.Fatalf("first resume LaunchSession: %v", err)
	}
	if first.Title != "Custom Resume Title" {
		t.Fatalf("expected Title preserved, got %q", first.Title)
	}
	if first.NativeSessionID != "nat-resume-1" {
		t.Fatalf("expected NativeSessionID=nat-resume-1, got %q", first.NativeSessionID)
	}

	recs := spawner.snapshot()
	if len(recs) != 1 {
		t.Fatalf("expected 1 spawn after first resume, got %d", len(recs))
	}
	recs[0].proc.mu.Lock()
	seenLoad := recs[0].proc.seenLoad
	loadParams := recs[0].proc.loadParams
	recs[0].proc.mu.Unlock()
	if !seenLoad {
		t.Fatal("expected session/load to be called")
	}
	if loadParams["sessionId"] != "nat-resume-1" {
		t.Fatalf("expected session/load sessionId=nat-resume-1, got %v", loadParams["sessionId"])
	}
	if loadParams["cwd"] != "/workspace/projects/app" {
		t.Fatalf("expected session/load cwd=/workspace/projects/app, got %v", loadParams["cwd"])
	}
	mcpServers, ok := loadParams["mcpServers"].([]any)
	if !ok || len(mcpServers) != 0 {
		t.Fatalf("expected session/load mcpServers=[], got %#v", loadParams["mcpServers"])
	}

	// Second resume of the same (workspace, agent, nativeSessionId) must deduplicate!
	second, err := mgr.LaunchSession(context.Background(), "demo", LaunchRequest{
		Agent:          "opencode",
		Title:          "Ignored Duplicate Title",
		Workdir:        "/workspace/projects/app",
		ResumeNativeID: "nat-resume-1",
	})
	if err != nil {
		t.Fatalf("second resume LaunchSession: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("expected deduplicated resume to return existing ID %q, got %q", first.ID, second.ID)
	}
	if len(spawner.snapshot()) != 1 {
		t.Fatalf("expected no additional spawn on deduplicated resume, got %d spawns", len(spawner.snapshot()))
	}
	all, _, err := mgr.ListSessions(ListSessionsFilter{Workspace: "demo", IncludeArchived: true})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("expected 1 tracked session after deduplicated resume, got %d", len(all))
	}

	// After archiving the tracked session, resuming the same native ID creates a fresh session.
	if err := mgr.ArchiveSession(context.Background(), "demo", first.ID, false); err != nil {
		t.Fatalf("ArchiveSession: %v", err)
	}
	third, err := mgr.LaunchSession(context.Background(), "demo", LaunchRequest{
		Agent:          "opencode",
		Title:          "Re-opened After Archive",
		Workdir:        "/workspace/projects/app",
		ResumeNativeID: "nat-resume-1",
	})
	if err != nil {
		t.Fatalf("third resume after archive: %v", err)
	}
	if third.ID == first.ID {
		t.Fatalf("expected new session ID after archiving previous session, got same %q", third.ID)
	}
	if third.Title != "Re-opened After Archive" {
		t.Fatalf("expected new title preserved, got %q", third.Title)
	}
	if len(spawner.snapshot()) != 2 {
		t.Fatalf("expected 2 total spawns after archive+reopen, got %d", len(spawner.snapshot()))
	}
}

func TestDiscoverSessionsRespectsCapacityLimits(t *testing.T) {
	t.Parallel()

	t.Run("WorkspaceCapFull", func(t *testing.T) {
		t.Parallel()
		spawner := &discoverFakeSpawner{
			spawnFn: func(workspace, workdir string, argv []string) (*discoverFakeProc, error) {
				return newDiscoverFakeProc(discoverFakeOpts{
					nativeID: "nat-cap-ws",
					sessions: []map[string]any{{"sessionId": "s1"}},
				}), nil
			},
		}
		mgr, err := NewManager(ManagerOptions{
			BaseDir:         t.TempDir(),
			Spawner:         spawner,
			MaxPerWorkspace: 1,
			MaxGlobal:       4,
			IdleTimeout:     -1,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		t.Cleanup(mgr.CloseAll)

		// Fill the workspace cap with 1 live session.
		if _, err := mgr.LaunchSession(context.Background(), "demo", LaunchRequest{Agent: "opencode"}); err != nil {
			t.Fatalf("LaunchSession: %v", err)
		}
		spawnsBefore := len(spawner.snapshot())

		res, err := mgr.DiscoverSessions(context.Background(), "demo", "")
		if err != nil {
			t.Fatalf("DiscoverSessions: %v", err)
		}
		if len(res.Sessions) != 0 {
			t.Fatalf("expected 0 discovered sessions when workspace cap full, got %d", len(res.Sessions))
		}
		if got := len(spawner.snapshot()) - spawnsBefore; got != 0 {
			t.Fatalf("expected 0 discovery spawns when workspace cap full, got %d", got)
		}
		for _, kind := range AllAgentKinds() {
			msg := res.Errors[string(kind)]
			if !strings.Contains(msg, ErrLimitReached.Error()) {
				t.Fatalf("expected limit reached error for %s, got %q", kind, msg)
			}
		}
	})

	t.Run("GlobalCapFull", func(t *testing.T) {
		t.Parallel()
		spawner := &discoverFakeSpawner{
			spawnFn: func(workspace, workdir string, argv []string) (*discoverFakeProc, error) {
				return newDiscoverFakeProc(discoverFakeOpts{
					nativeID: "nat-cap-global",
					sessions: []map[string]any{{"sessionId": "s1"}},
				}), nil
			},
		}
		mgr, err := NewManager(ManagerOptions{
			BaseDir:         t.TempDir(),
			Spawner:         spawner,
			MaxPerWorkspace: 4,
			MaxGlobal:       1,
			IdleTimeout:     -1,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		t.Cleanup(mgr.CloseAll)

		// Fill global cap from another workspace.
		if _, err := mgr.LaunchSession(context.Background(), "other", LaunchRequest{Agent: "opencode"}); err != nil {
			t.Fatalf("LaunchSession other: %v", err)
		}
		spawnsBefore := len(spawner.snapshot())

		res, err := mgr.DiscoverSessions(context.Background(), "demo", "")
		if err != nil {
			t.Fatalf("DiscoverSessions: %v", err)
		}
		if got := len(spawner.snapshot()) - spawnsBefore; got != 0 {
			t.Fatalf("expected 0 discovery spawns when global cap full, got %d", got)
		}
		for _, kind := range AllAgentKinds() {
			msg := res.Errors[string(kind)]
			if !strings.Contains(msg, ErrLimitReached.Error()) {
				t.Fatalf("expected global limit reached error for %s, got %q", kind, msg)
			}
		}
	})

	t.Run("PartialCapEnforcedAndSlotsReleased", func(t *testing.T) {
		t.Parallel()
		var arrived atomic.Int32
		twoArrived := make(chan struct{})
		release := make(chan struct{})

		spawner := &discoverFakeSpawner{
			spawnFn: func(workspace, workdir string, argv []string) (*discoverFakeProc, error) {
				return newDiscoverFakeProc(discoverFakeOpts{
					nativeID: "nat-partial",
					sessions: []map[string]any{{"sessionId": "s-" + argv[0]}},
					onListInvoked: func() {
						if arrived.Add(1) == 2 {
							close(twoArrived)
						}
					},
					blockList: release,
				}), nil
			},
		}
		mgr, err := NewManager(ManagerOptions{
			BaseDir:         t.TempDir(),
			Spawner:         spawner,
			MaxPerWorkspace: 2,
			MaxGlobal:       4,
			IdleTimeout:     -1,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		t.Cleanup(mgr.CloseAll)

		type discoverOut struct {
			res DiscoverResult
			err error
		}
		outCh := make(chan discoverOut, 1)
		go func() {
			res, err := mgr.DiscoverSessions(context.Background(), "demo", "")
			outCh <- discoverOut{res: res, err: err}
		}()

		select {
		case <-twoArrived:
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatal("timed out waiting for 2 discovery processes to reach session/list")
		}

		// Give the 3rd goroutine time to attempt slot reservation while 2 slots are held.
		time.Sleep(30 * time.Millisecond)
		if got := len(spawner.snapshot()); got != 2 {
			close(release)
			t.Fatalf("expected at most 2 concurrent discovery spawns under cap=2, got %d", got)
		}

		close(release)
		out := <-outCh
		if out.err != nil {
			t.Fatalf("DiscoverSessions: %v", out.err)
		}
		if len(out.res.Sessions) != 2 || len(out.res.Errors) != 1 {
			t.Fatalf("expected 2 succeeded and 1 capacity error, got sessions=%d errors=%+v", len(out.res.Sessions), out.res.Errors)
		}
		for _, msg := range out.res.Errors {
			if !strings.Contains(msg, ErrLimitReached.Error()) {
				t.Fatalf("expected capacity error, got %q", msg)
			}
		}

		// Verify all discovery slots were released after reaping so launching 2 live sessions succeeds.
		if _, err := mgr.LaunchSession(context.Background(), "demo", LaunchRequest{Agent: "opencode"}); err != nil {
			t.Fatalf("LaunchSession 1 after discovery: %v", err)
		}
		if _, err := mgr.LaunchSession(context.Background(), "demo", LaunchRequest{Agent: "agy"}); err != nil {
			t.Fatalf("LaunchSession 2 after discovery: %v", err)
		}
	})
}

func TestDiscoverSessionsCancelledByCloseWorkspaceAndCloseAll(t *testing.T) {
	t.Parallel()

	t.Run("CloseWorkspace", func(t *testing.T) {
		t.Parallel()
		listStarted := make(chan struct{})
		neverRelease := make(chan struct{})
		var listOnce sync.Once

		spawner := &discoverFakeSpawner{
			spawnFn: func(workspace, workdir string, argv []string) (*discoverFakeProc, error) {
				return newDiscoverFakeProc(discoverFakeOpts{
					sessions: []map[string]any{{"sessionId": "s1"}},
					onListInvoked: func() {
						listOnce.Do(func() { close(listStarted) })
					},
					blockList: neverRelease,
				}), nil
			},
		}
		mgr, err := NewManager(ManagerOptions{
			BaseDir:         t.TempDir(),
			Spawner:         spawner,
			MaxPerWorkspace: 1,
			IdleTimeout:     -1,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		t.Cleanup(mgr.CloseAll)

		type discoverOut struct {
			res DiscoverResult
			err error
		}
		outCh := make(chan discoverOut, 1)
		go func() {
			res, err := mgr.DiscoverSessions(context.Background(), "demo", AgentOpenCode)
			outCh <- discoverOut{res: res, err: err}
		}()

		select {
		case <-listStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for slow discovery to start")
		}

		mgr.CloseWorkspace("demo")

		select {
		case out := <-outCh:
			if out.err != nil {
				t.Fatalf("DiscoverSessions unexpected top-level err: %v", out.err)
			}
			if out.res.Errors["opencode"] == "" {
				t.Fatalf("expected opencode discovery error after CloseWorkspace, got %+v", out.res)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("DiscoverSessions did not abort promptly on CloseWorkspace")
		}

		recs := spawner.snapshot()
		if len(recs) != 1 || !recs[0].proc.killed.Load() {
			t.Fatalf("expected slow discovery process to be killed on CloseWorkspace, got %+v", recs)
		}

		// Capacity slot must be released so another launch in "demo" succeeds immediately.
		if _, err := mgr.LaunchSession(context.Background(), "demo", LaunchRequest{Agent: "opencode"}); err != nil {
			t.Fatalf("expected capacity slot released after cancelled discovery, got %v", err)
		}
	})

	t.Run("CloseAll", func(t *testing.T) {
		t.Parallel()
		listStarted := make(chan struct{})
		neverRelease := make(chan struct{})
		var listOnce sync.Once

		spawner := &discoverFakeSpawner{
			spawnFn: func(workspace, workdir string, argv []string) (*discoverFakeProc, error) {
				return newDiscoverFakeProc(discoverFakeOpts{
					sessions: []map[string]any{{"sessionId": "s1"}},
					onListInvoked: func() {
						listOnce.Do(func() { close(listStarted) })
					},
					blockList: neverRelease,
				}), nil
			},
		}
		mgr, err := NewManager(ManagerOptions{
			BaseDir:     t.TempDir(),
			Spawner:     spawner,
			IdleTimeout: -1,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}

		type discoverOut struct {
			res DiscoverResult
			err error
		}
		outCh := make(chan discoverOut, 1)
		go func() {
			res, err := mgr.DiscoverSessions(context.Background(), "demo", AgentAgy)
			outCh <- discoverOut{res: res, err: err}
		}()

		select {
		case <-listStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for slow discovery to start")
		}

		mgr.CloseAll()

		select {
		case out := <-outCh:
			if out.err != nil {
				t.Fatalf("DiscoverSessions unexpected top-level err: %v", out.err)
			}
			if out.res.Errors["agy"] == "" {
				t.Fatalf("expected agy discovery error after CloseAll, got %+v", out.res)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("DiscoverSessions did not abort promptly on CloseAll")
		}

		recs := spawner.snapshot()
		if len(recs) != 1 || !recs[0].proc.killed.Load() {
			t.Fatalf("expected slow discovery process to be killed on CloseAll")
		}

		// Discovery after CloseAll must fail without spawning.
		resAfter, err := mgr.DiscoverSessions(context.Background(), "demo", AgentAgy)
		if err != nil {
			t.Fatalf("DiscoverSessions after CloseAll top-level err: %v", err)
		}
		if !strings.Contains(resAfter.Errors["agy"], "closed") {
			t.Fatalf("expected manager closed error after CloseAll, got %+v", resAfter.Errors)
		}
		if len(spawner.snapshot()) != 1 {
			t.Fatalf("expected no spawn after CloseAll, got %d spawns", len(spawner.snapshot()))
		}
	})
}
