package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeACPProcess is an in-process pipe-backed ACP server implementing initialize,
// session/new, session/load, session/prompt, _session/steering, session/cancel,
// session/set_config_option, and bidirectional permission/elicitation requests.
type fakeACPProcess struct {
	c2sR *io.PipeReader
	c2sW *io.PipeWriter
	s2cR *io.PipeReader
	s2cW *io.PipeWriter
	errR *io.PipeReader
	errW *io.PipeWriter

	writeMu sync.Mutex
	done    chan struct{}
	once    sync.Once

	opts fakeServerOpts

	mu             sync.Mutex
	promptCount    int
	steeredTexts   []string
	cancelReceived chan struct{}
	permReplyCh    chan map[string]any
	elicitReplyCh  chan map[string]any
}

type fakeServerOpts struct {
	nativeID         string
	supportsSteering bool
	requirePerm      bool
	requireElicit    bool
	useDeltaUsage    bool
	blockUntilCancel bool
	failAuthOnPrompt bool
	replayOnLoad     bool
}

func newFakeACPProcess(opts fakeServerOpts) *fakeACPProcess {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	errR, errW := io.Pipe()
	if opts.nativeID == "" {
		opts.nativeID = "native-sess-001"
	}
	p := &fakeACPProcess{
		c2sR:           c2sR,
		c2sW:           c2sW,
		s2cR:           s2cR,
		s2cW:           s2cW,
		errR:           errR,
		errW:           errW,
		done:           make(chan struct{}),
		opts:           opts,
		cancelReceived: make(chan struct{}, 4),
		permReplyCh:    make(chan map[string]any, 4),
		elicitReplyCh:  make(chan map[string]any, 4),
	}
	go p.serve()
	return p
}

func (p *fakeACPProcess) Stdin() io.WriteCloser { return p.c2sW }
func (p *fakeACPProcess) Stdout() io.Reader     { return p.s2cR }
func (p *fakeACPProcess) Stderr() io.Reader     { return p.errR }
func (p *fakeACPProcess) Wait() error {
	<-p.done
	return nil
}
func (p *fakeACPProcess) Kill() error {
	p.once.Do(func() {
		_ = p.c2sW.Close()
		_ = p.c2sR.Close()
		_ = p.s2cW.Close()
		_ = p.errW.Close()
	})
	return nil
}

func (p *fakeACPProcess) send(v any) {
	b, _ := json.Marshal(v)
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_, _ = p.s2cW.Write(append(b, '\n'))
}

func (p *fakeACPProcess) serve() {
	defer close(p.done)
	defer p.s2cW.Close()
	defer p.errW.Close()

	var wg sync.WaitGroup
	defer wg.Wait()

	scanner := bufio.NewScanner(p.c2sR)
	scanner.Buffer(make([]byte, 64*1024), MaxScannerBufferBytes)
	for scanner.Scan() {
		var msg map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			continue
		}
		method, _ := msg["method"].(string)
		if method == "" {
			// Reply from client to our server->client request.
			if idStr, _ := msg["id"].(string); strings.HasPrefix(idStr, "perm-") {
				p.permReplyCh <- msg
			} else if idStr, _ := msg["id"].(string); strings.HasPrefix(idStr, "elicit-") {
				p.elicitReplyCh <- msg
			}
			continue
		}

		switch method {
		case "initialize":
			caps := map[string]any{
				"loadSession": true,
			}
			if p.opts.supportsSteering {
				caps["_meta"] = map[string]any{"steering": true}
			}
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result": map[string]any{
					"protocolVersion":   1,
					"agentCapabilities": caps,
				},
			})

		case "session/new":
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result": map[string]any{
					"sessionId": p.opts.nativeID,
					"configOptions": []map[string]any{
						{
							"id":           "model",
							"name":         "Model",
							"category":     "model",
							"currentValue": "gpt-5",
							"options": []map[string]any{
								{"value": "gpt-5", "name": "GPT-5"},
								{"value": "claude-sonnet", "name": "Claude Sonnet"},
							},
						},
					},
				},
			})

		case "session/load":
			if p.opts.replayOnLoad {
				// Replay Turn 1 usage to verify idempotent overwrite!
				p.send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": p.opts.nativeID,
						"update": map[string]any{
							"sessionUpdate": "usage_update",
							"turnId":        "turn-0001",
							"used":          1200,
							"size":          128000,
							"usage": map[string]any{
								"inputTokens":  500,
								"outputTokens": 120,
							},
							"cost": map[string]any{"amount": 0.01, "currency": "USD"},
						},
					},
				})
			}
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result": map[string]any{
					"sessionId": p.opts.nativeID,
					"models":    map[string]any{"currentModelId": "gpt-5"},
				},
			})

		case "session/set_config_option":
			params := asMap(msg["params"])
			val := firstString(params, "value")
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result": map[string]any{
					"configOptions": []map[string]any{
						{
							"id":           "model",
							"name":         "Model",
							"category":     "model",
							"currentValue": val,
						},
					},
				},
			})

		case "_session/steering":
			params := asMap(msg["params"])
			if arr, ok := params["prompt"].([]any); ok && len(arr) > 0 {
				if first := asMap(arr[0]); first != nil {
					p.mu.Lock()
					p.steeredTexts = append(p.steeredTexts, firstString(first, "text"))
					p.mu.Unlock()
				}
			}
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result":  map[string]any{"accepted": true},
			})

		case "session/cancel":
			select {
			case p.cancelReceived <- struct{}{}:
			default:
			}

		case "session/prompt":
			reqID := msg["id"]
			wg.Add(1)
			go func() {
				defer wg.Done()
				p.handlePrompt(reqID)
			}()
		}
	}
}

func (p *fakeACPProcess) handlePrompt(reqID any) {
	p.mu.Lock()
	p.promptCount++
	turnNum := p.promptCount
	p.mu.Unlock()

	if p.opts.failAuthOnPrompt {
		_, _ = p.errW.Write([]byte("401 Unauthorized: please sign in\n"))
		p.send(map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"error": map[string]any{
				"code":    401,
				"message": "authentication required",
			},
		})
		return
	}

	// Emit thinking + message chunk + tool start.
	p.send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": p.opts.nativeID,
			"update": map[string]any{
				"sessionUpdate": "agent_thought_chunk",
				"content":       map[string]any{"type": "text", "text": "Planning..."},
			},
		},
	})
	p.send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": p.opts.nativeID,
			"update": map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    fmt.Sprintf("tc-%d", turnNum),
				"kind":          "execute",
				"title":         "Run go test",
				"rawInput":      map[string]any{"command": "go test ./..."},
			},
		},
	})

	if p.opts.requirePerm {
		p.send(map[string]any{
			"jsonrpc": "2.0",
			"id":      fmt.Sprintf("perm-%d", turnNum),
			"method":  "session/request_permission",
			"params": map[string]any{
				"sessionId": p.opts.nativeID,
				"toolCall": map[string]any{
					"toolCallId": fmt.Sprintf("tc-%d", turnNum),
					"title":      "Run go test",
					"kind":       "execute",
					"rawInput":   map[string]any{"command": "go test ./..."},
				},
				"options": []map[string]any{
					{"optionId": "allow_once", "name": "Allow Once", "kind": "allow_once"},
					{"optionId": "reject_once", "name": "Deny", "kind": "reject_once"},
				},
			},
		})
		select {
		case <-p.permReplyCh:
		case <-p.cancelReceived:
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      reqID,
				"result":  map[string]any{"stopReason": "cancelled"},
			})
			return
		case <-p.done:
			return
		}
	}

	if p.opts.requireElicit {
		p.send(map[string]any{
			"jsonrpc": "2.0",
			"id":      fmt.Sprintf("elicit-%d", turnNum),
			"method":  "elicitation/create",
			"params": map[string]any{
				"message": "Select deployment environment",
				"requestedSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"env": map[string]any{"type": "string"},
					},
				},
			},
		})
		select {
		case <-p.elicitReplyCh:
		case <-p.cancelReceived:
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      reqID,
				"result":  map[string]any{"stopReason": "cancelled"},
			})
			return
		case <-p.done:
			return
		}
	}

	if p.opts.blockUntilCancel {
		select {
		case <-p.cancelReceived:
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      reqID,
				"result":  map[string]any{"stopReason": "cancelled"},
			})
			return
		case <-p.done:
			return
		}
	}

	p.send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": p.opts.nativeID,
			"update": map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    fmt.Sprintf("tc-%d", turnNum),
				"status":        "completed",
				"exitCode":      0,
				"rawOutput":     "ok",
			},
		},
	})
	p.send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": p.opts.nativeID,
			"update": map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": fmt.Sprintf("Turn %d complete.", turnNum)},
			},
		},
	})

	if p.opts.useDeltaUsage {
		// Emit delta turnUsage in session/prompt result AND a cumulative usage_update with context only.
		p.send(map[string]any{
			"jsonrpc": "2.0",
			"method":  "session/update",
			"params": map[string]any{
				"sessionId": p.opts.nativeID,
				"update": map[string]any{
					"sessionUpdate": "usage_update",
					"used":          int64(turnNum * 1500),
					"size":          int64(200000),
				},
			},
		})
		p.send(map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"result": map[string]any{
				"stopReason": "end_turn",
				"_meta": map[string]any{
					"antigravity": map[string]any{
						"turnUsage": map[string]any{
							"inputTokens":  500,
							"outputTokens": 120,
							"costUsd":      0.01,
						},
					},
				},
			},
		})
		return
	}

	// Cumulative usage: emit mid-turn usage_update AND same cumulative total in prompt response.
	// Turn 1 cumulative: 500 in, 120 out, $0.01. Turn 2 cumulative: 1200 in, 320 out, $0.03 (delta: 700 in, 200 out, $0.02).
	cumIn := int64(500)
	cumOut := int64(120)
	cumCost := 0.01
	if turnNum >= 2 {
		cumIn = 1200
		cumOut = 320
		cumCost = 0.03
	}
	p.send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": p.opts.nativeID,
			"update": map[string]any{
				"sessionUpdate": "usage_update",
				"used":          cumIn + cumOut,
				"size":          128000,
				"usage": map[string]any{
					"inputTokens":  cumIn,
					"outputTokens": cumOut,
				},
				"cost": map[string]any{"amount": cumCost, "currency": "USD"},
			},
		},
	})
	p.send(map[string]any{
		"jsonrpc": "2.0",
		"id":      reqID,
		"result": map[string]any{
			"stopReason": "end_turn",
			"usage": map[string]any{
				"inputTokens":  cumIn,
				"outputTokens": cumOut,
			},
			"cost": map[string]any{"amount": cumCost, "currency": "USD"},
		},
	})
}

type fakeSpawner struct {
	mu      sync.Mutex
	factory func(workspace, workdir string, argv []string) *fakeACPProcess
	spawned []*fakeACPProcess
}

func (s *fakeSpawner) Spawn(ctx context.Context, workspace, workdir string, argv []string) (Process, error) {
	p := s.factory(workspace, workdir, argv)
	s.mu.Lock()
	s.spawned = append(s.spawned, p)
	s.mu.Unlock()
	return p, nil
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestManagerFullLifecycleReloadAndMetrics(t *testing.T) {
	baseDir := t.TempDir()
	spawner := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{
				nativeID:         "native-123",
				supportsSteering: true,
				requirePerm:      true,
				requireElicit:    true,
				replayOnLoad:     true,
			})
		},
	}
	diffRunner := func(ctx context.Context, workspace, workdir string) (*DiffResponse, error) {
		return &DiffResponse{
			Workdir:      workdir,
			Status:       " M main.go",
			Diff:         "diff --git a/main.go b/main.go\n+hello",
			FilesChanged: 1,
			LinesAdded:   5,
			LinesRemoved: 2,
		}, nil
	}

	mgr, err := NewManager(ManagerOptions{
		BaseDir:    baseDir,
		Spawner:    spawner,
		DiffRunner: diffRunner,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	fleetCh, unsubFleet := mgr.SubscribeFleet()
	defer unsubFleet()

	ctx := context.Background()
	detail, err := mgr.LaunchSession(ctx, "demo", LaunchRequest{
		Agent:   "opencode",
		Title:   "Refactor engine",
		Workdir: "/workspace/projects/app",
	})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	if detail.Status != StatusIdle || !detail.SupportsSteering || detail.Model != "gpt-5" {
		t.Fatalf("unexpected launched detail: %+v", detail)
	}
	if !strings.Contains(detail.ResumeCommand, "dotdev agent opencode -w demo -- -s native-123") {
		t.Fatalf("unexpected resume command: %q", detail.ResumeCommand)
	}

	// Subscribe to session stream with afterSeq=0 to catch replay + live events.
	evCh, unsubSess, err := mgr.SubscribeSession("demo", detail.ID, 0)
	if err != nil {
		t.Fatalf("SubscribeSession: %v", err)
	}
	defer unsubSess()

	// Start Turn 1.
	if err := mgr.SendPrompt(ctx, "demo", detail.ID, PromptRequest{Prompt: "Run tests"}); err != nil {
		t.Fatalf("SendPrompt 1: %v", err)
	}

	// Wait for permission request.
	var permReqID string
	waitUntil(t, 3*time.Second, "waiting_approval", func() bool {
		d, err := mgr.GetSession("demo", detail.ID, 0)
		if err == nil && d.Status == StatusWaitingApproval && len(d.PendingPermissions) == 1 {
			permReqID = d.PendingPermissions[0].RequestID
			return true
		}
		return false
	})

	// Check ListSessions reports pendingAttentionCount == 1.
	list, attn, err := mgr.ListSessions(ListSessionsFilter{Workspace: "demo"})
	if err != nil || len(list) != 1 || attn != 1 {
		t.Fatalf("ListSessions = (len=%d, attn=%d, err=%v), want (1, 1, nil)", len(list), attn, err)
	}

	// Mid-turn steering while waiting/working.
	if err := mgr.SendPrompt(ctx, "demo", detail.ID, PromptRequest{Prompt: "Focus on unit tests", Steer: true}); err != nil {
		t.Fatalf("SendPrompt steer: %v", err)
	}

	// Approve permission.
	if err := mgr.ResolvePermission(ctx, "demo", detail.ID, permReqID, PermissionDecision{Decision: "allow_once"}); err != nil {
		t.Fatalf("ResolvePermission: %v", err)
	}

	// Wait for elicitation request.
	var elicitReqID string
	waitUntil(t, 3*time.Second, "waiting_input", func() bool {
		d, err := mgr.GetSession("demo", detail.ID, 0)
		if err == nil && d.Status == StatusWaitingInput && len(d.PendingElicitationList) == 1 {
			elicitReqID = d.PendingElicitationList[0].RequestID
			return true
		}
		return false
	})

	// Resolve elicitation.
	if err := mgr.ResolveElicitation(ctx, "demo", detail.ID, elicitReqID, ElicitationResponse{
		Action:  "accept",
		Content: map[string]any{"env": "staging"},
	}); err != nil {
		t.Fatalf("ResolveElicitation: %v", err)
	}

	// Wait for Turn 1 completion (back to Idle).
	waitUntil(t, 3*time.Second, "turn 1 idle", func() bool {
		d, err := mgr.GetSession("demo", detail.ID, 0)
		return err == nil && d.Status == StatusIdle && d.Metrics.Turns == 1
	})

	// Verify Turn 1 cumulative usage was NOT double-counted despite usage_update + prompt result!
	d1, err := mgr.GetSession("demo", detail.ID, 0)
	if err != nil {
		t.Fatalf("GetSession after turn 1: %v", err)
	}
	if d1.Metrics.InputTokens != 500 || d1.Metrics.OutputTokens != 120 || !d1.Metrics.CostReported || d1.Metrics.CostUSD != 0.01 || d1.Metrics.ToolCalls != 1 {
		t.Fatalf("unexpected Turn 1 metrics: %+v", d1.Metrics)
	}

	// Run Turn 2 and approve/elicit to verify cumulative baseline subtraction!
	if err := mgr.SendPrompt(ctx, "demo", detail.ID, PromptRequest{Prompt: "Second turn"}); err != nil {
		t.Fatalf("SendPrompt 2: %v", err)
	}
	waitUntil(t, 3*time.Second, "turn 2 perm", func() bool {
		d, _ := mgr.GetSession("demo", detail.ID, 0)
		if d != nil && len(d.PendingPermissions) == 1 {
			permReqID = d.PendingPermissions[0].RequestID
			return true
		}
		return false
	})
	_ = mgr.ResolvePermission(ctx, "demo", detail.ID, permReqID, PermissionDecision{OptionID: "allow_once"})
	waitUntil(t, 3*time.Second, "turn 2 elicit", func() bool {
		d, _ := mgr.GetSession("demo", detail.ID, 0)
		if d != nil && len(d.PendingElicitationList) == 1 {
			elicitReqID = d.PendingElicitationList[0].RequestID
			return true
		}
		return false
	})
	_ = mgr.ResolveElicitation(ctx, "demo", detail.ID, elicitReqID, ElicitationResponse{Action: "decline"})

	waitUntil(t, 3*time.Second, "turn 2 idle", func() bool {
		d, _ := mgr.GetSession("demo", detail.ID, 0)
		return d != nil && d.Status == StatusIdle && d.Metrics.Turns == 2
	})

	d2, _ := mgr.GetSession("demo", detail.ID, 0)
	// Total across Turn 1 (500/120/$0.01) + Turn 2 delta (700/200/$0.02) = 1200/320/$0.03!
	if d2.Metrics.InputTokens != 1200 || d2.Metrics.OutputTokens != 320 || d2.Metrics.ToolCalls != 2 {
		t.Fatalf("cumulative baseline subtraction failed: %+v", d2.Metrics)
	}

	// Verify SetConfigOption.
	updated, err := mgr.SetConfigOption(ctx, "demo", detail.ID, ConfigUpdateRequest{ConfigID: "model", Value: "claude-sonnet"})
	if err != nil {
		t.Fatalf("SetConfigOption: %v", err)
	}
	if updated.Model != "claude-sonnet" {
		t.Fatalf("expected updated model claude-sonnet, got %q", updated.Model)
	}

	// Verify GetDiff.
	diff, err := mgr.GetDiff(ctx, "demo", detail.ID)
	if err != nil || diff.FilesChanged != 1 || diff.LinesAdded != 5 {
		t.Fatalf("GetDiff = (%+v, %v)", diff, err)
	}

	// Ensure SSE subscriber received monotonic events and fleet received updates.
	var seenEvs int
	var lastSeq int64
	drain := true
	for drain {
		select {
		case ev := <-evCh:
			if ev.Seq <= lastSeq {
				t.Fatalf("non-monotonic event seq: %d <= %d", ev.Seq, lastSeq)
			}
			lastSeq = ev.Seq
			seenEvs++
		default:
			drain = false
		}
	}
	if seenEvs < 5 {
		t.Fatalf("expected >=5 streamed session events, got %d", seenEvs)
	}
	select {
	case fe := <-fleetCh:
		if fe.Workspace != "demo" {
			t.Fatalf("unexpected fleet event: %+v", fe)
		}
	default:
		t.Fatalf("expected at least one fleet event")
	}

	// Close first manager and reload from disk in a fresh Manager!
	mgr.CloseAll()

	mgr2, err := NewManager(ManagerOptions{
		BaseDir:    baseDir,
		Spawner:    spawner,
		DiffRunner: diffRunner,
	})
	if err != nil {
		t.Fatalf("NewManager reload: %v", err)
	}
	defer mgr2.CloseAll()

	reloaded, err := mgr2.GetSession("demo", detail.ID, 0)
	if err != nil {
		t.Fatalf("GetSession after reload: %v", err)
	}
	if reloaded.Status != StatusIdle || reloaded.Metrics.Turns != 2 || len(reloaded.Events) == 0 {
		t.Fatalf("unexpected reloaded session: %+v", reloaded)
	}

	// QueryMetrics before & after re-attaching (which triggers session/load replay of turn-0001).
	beforeMetrics, err := mgr2.QueryMetrics("demo", AgentOpenCode, 0)
	if err != nil || beforeMetrics.TotalTurns != 2 || beforeMetrics.InputTokens != 1200 {
		t.Fatalf("unexpected metrics before replay: %+v (err=%v)", beforeMetrics, err)
	}

	// Re-attaching the original reloaded session via SendPrompt triggers session/load replay
	// of turn-0001 without double-counting turn-0001's metrics!
	spawner.mu.Lock()
	spawner.factory = func(workspace, workdir string, argv []string) *fakeACPProcess {
		return newFakeACPProcess(fakeServerOpts{
			nativeID:     "native-123",
			requirePerm:  false,
			replayOnLoad: true,
		})
	}
	spawner.mu.Unlock()
	if err := mgr2.SendPrompt(ctx, "demo", detail.ID, PromptRequest{Prompt: "Turn 3 after reload"}); err != nil {
		t.Fatalf("SendPrompt after reload: %v", err)
	}
	waitUntil(t, 3*time.Second, "turn 3 after reload idle", func() bool {
		d, _ := mgr2.GetSession("demo", detail.ID, 0)
		return d != nil && d.Status == StatusIdle && d.Metrics.Turns == 3
	})
	afterReloadMetrics, err := mgr2.QueryMetrics("demo", AgentOpenCode, 0)
	if err != nil {
		t.Fatalf("QueryMetrics after reload: %v", err)
	}
	// turn-0001 (500 in, replayed idempotently) + turn-0002 (700 in) + turn-0003 (500 in) = 1700 in.
	if afterReloadMetrics.TotalTurns != 3 || afterReloadMetrics.InputTokens != 1700 {
		t.Fatalf("metrics double-counted after session/load replay: %+v", afterReloadMetrics)
	}

	// Archive then purge.
	if err := mgr2.ArchiveSession(ctx, "demo", detail.ID, false); err != nil {
		t.Fatalf("ArchiveSession(archive): %v", err)
	}
	archived, err := mgr2.GetSession("demo", detail.ID, 0)
	if err != nil || archived.Status != StatusArchived || archived.ArchivedAt == nil {
		t.Fatalf("expected archived session, got %+v (%v)", archived, err)
	}
	// Archived sessions are excluded unless IncludeArchived is true.
	activeList, _, _ := mgr2.ListSessions(ListSessionsFilter{Workspace: "demo", IncludeArchived: false})
	if len(activeList) != 0 {
		t.Fatalf("expected 0 active sessions after archive, got %d", len(activeList))
	}
	allList, _, _ := mgr2.ListSessions(ListSessionsFilter{Workspace: "demo", IncludeArchived: true})
	if len(allList) != 1 {
		t.Fatalf("expected 1 total session with IncludeArchived=true, got %d", len(allList))
	}

	if err := mgr2.ArchiveSession(ctx, "demo", detail.ID, true); err != nil {
		t.Fatalf("ArchiveSession(purge): %v", err)
	}
	if _, err := mgr2.GetSession("demo", detail.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after purge, got %v", err)
	}
}

func TestManagerDeltaUsageCancelAuthErrorAndLimits(t *testing.T) {
	t.Run("DeltaUsageAndCancel", func(t *testing.T) {
		spawner := &fakeSpawner{
			factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
				return newFakeACPProcess(fakeServerOpts{
					useDeltaUsage:    true,
					blockUntilCancel: false,
				})
			},
		}
		mgr, err := NewManager(ManagerOptions{BaseDir: t.TempDir(), Spawner: spawner})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer mgr.CloseAll()

		ctx := context.Background()
		d, err := mgr.LaunchSession(ctx, "ws1", LaunchRequest{Agent: "agy", Prompt: "Hello"})
		if err != nil {
			t.Fatalf("LaunchSession: %v", err)
		}
		waitUntil(t, 3*time.Second, "agy turn 1 done", func() bool {
			got, _ := mgr.GetSession("ws1", d.ID, 0)
			return got != nil && got.Status == StatusIdle && got.Metrics.Turns == 1
		})
		got, _ := mgr.GetSession("ws1", d.ID, 0)
		if got.Metrics.InputTokens != 500 || got.Metrics.OutputTokens != 120 || got.Metrics.ContextUsed != 1500 || got.Metrics.ContextLimit != 200000 {
			t.Fatalf("unexpected delta metrics: %+v", got.Metrics)
		}

		// Now test session/cancel on a blocking turn.
		spawner2 := &fakeSpawner{
			factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
				return newFakeACPProcess(fakeServerOpts{blockUntilCancel: true})
			},
		}
		mgrCancel, _ := NewManager(ManagerOptions{BaseDir: t.TempDir(), Spawner: spawner2})
		defer mgrCancel.CloseAll()

		dc, err := mgrCancel.LaunchSession(ctx, "ws1", LaunchRequest{Agent: "copilot", Prompt: "Long task"})
		if err != nil {
			t.Fatalf("LaunchSession cancel test: %v", err)
		}
		waitUntil(t, 2*time.Second, "working status", func() bool {
			s, _ := mgrCancel.GetSession("ws1", dc.ID, 0)
			return s != nil && s.Status == StatusWorking
		})
		if err := mgrCancel.CancelTurn(ctx, "ws1", dc.ID); err != nil {
			t.Fatalf("CancelTurn: %v", err)
		}
		waitUntil(t, 3*time.Second, "idle after cancel", func() bool {
			s, _ := mgrCancel.GetSession("ws1", dc.ID, 0)
			return s != nil && s.Status == StatusIdle
		})
	})

	t.Run("AuthErrorAndConcurrencyCaps", func(t *testing.T) {
		spawner := &fakeSpawner{
			factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
				return newFakeACPProcess(fakeServerOpts{failAuthOnPrompt: true})
			},
		}
		mgr, err := NewManager(ManagerOptions{
			BaseDir:         t.TempDir(),
			Spawner:         spawner,
			MaxPerWorkspace: 2,
			MaxGlobal:       3,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer mgr.CloseAll()

		ctx := context.Background()
		s1, err := mgr.LaunchSession(ctx, "ws1", LaunchRequest{Agent: "copilot", Prompt: "hi"})
		if err != nil {
			t.Fatalf("LaunchSession s1: %v", err)
		}
		waitUntil(t, 3*time.Second, "auth failure status", func() bool {
			got, _ := mgr.GetSession("ws1", s1.ID, 0)
			return got != nil && got.Status == StatusFailed && got.NeedsLogin
		})
		got, _ := mgr.GetSession("ws1", s1.ID, 0)
		if !strings.Contains(got.LoginCommand, "dotdev agent copilot -w ws1") {
			t.Fatalf("unexpected LoginCommand: %q", got.LoginCommand)
		}

		// Launch 2nd session in ws1 -> ok; 3rd in ws1 -> ErrLimitReached (maxPerWorkspace=2).
		if _, err := mgr.LaunchSession(ctx, "ws1", LaunchRequest{Agent: "opencode"}); err != nil {
			t.Fatalf("LaunchSession s2: %v", err)
		}
		if _, err := mgr.LaunchSession(ctx, "ws1", LaunchRequest{Agent: "agy"}); !errors.Is(err, ErrLimitReached) {
			t.Fatalf("expected ErrLimitReached for workspace cap, got %v", err)
		}

		// Launch 1st in ws2 (global=3) -> ok; 2nd in ws2 -> ErrLimitReached (maxGlobal=3).
		if _, err := mgr.LaunchSession(ctx, "ws2", LaunchRequest{Agent: "agy"}); err != nil {
			t.Fatalf("LaunchSession ws2 s1: %v", err)
		}
		if _, err := mgr.LaunchSession(ctx, "ws2", LaunchRequest{Agent: "opencode"}); !errors.Is(err, ErrLimitReached) {
			t.Fatalf("expected ErrLimitReached for global cap, got %v", err)
		}

		// CloseWorkspace frees ws1 slots.
		mgr.CloseWorkspace("ws1")
		if _, err := mgr.LaunchSession(ctx, "ws1", LaunchRequest{Agent: "agy"}); err != nil {
			t.Fatalf("expected launch to succeed after CloseWorkspace, got %v", err)
		}
	})

	t.Run("AutoApproveAndValidationErrors", func(t *testing.T) {
		spawner := &fakeSpawner{
			factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
				return newFakeACPProcess(fakeServerOpts{requirePerm: true})
			},
		}
		mgr, err := NewManager(ManagerOptions{BaseDir: t.TempDir(), Spawner: spawner})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer mgr.CloseAll()

		ctx := context.Background()
		d, err := mgr.LaunchSession(ctx, "ws-auto", LaunchRequest{
			Agent:       "opencode",
			Prompt:      "Auto approve me",
			AutoApprove: true,
		})
		if err != nil {
			t.Fatalf("LaunchSession autoApprove: %v", err)
		}
		waitUntil(t, 3*time.Second, "auto-approved turn idle", func() bool {
			got, _ := mgr.GetSession("ws-auto", d.ID, 0)
			return got != nil && got.Status == StatusIdle && got.Metrics.Turns == 1
		})

		// Error cases.
		if _, err := mgr.GetSession("ws-auto", "0000000000000000", 0); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
		if err := mgr.SendPrompt(ctx, "ws-auto", d.ID, PromptRequest{Prompt: "   "}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for blank prompt, got %v", err)
		}
		if err := mgr.ResolvePermission(ctx, "ws-auto", d.ID, "missing", PermissionDecision{Decision: "allow_once"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound for missing perm, got %v", err)
		}
		if err := mgr.ResolveElicitation(ctx, "ws-auto", d.ID, "missing", ElicitationResponse{Action: "invalid"}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for invalid elicitation action, got %v", err)
		}
		if _, err := mgr.SetConfigOption(ctx, "ws-auto", d.ID, ConfigUpdateRequest{}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for empty config update, got %v", err)
		}
	})
}

func TestParseGitShortstat(t *testing.T) {
	cases := []struct {
		in             string
		files, inL, dL int
	}{
		{" 3 files changed, 42 insertions(+), 10 deletions(-)", 3, 42, 10},
		{" 1 file changed, 5 insertions(+)", 1, 5, 0},
		{" 2 files changed, 7 deletions(-)", 2, 0, 7},
		{"", 0, 0, 0},
	}
	for _, tc := range cases {
		f, a, r := ParseGitShortstat(tc.in)
		if f != tc.files || a != tc.inL || r != tc.dL {
			t.Fatalf("ParseGitShortstat(%q) = (%d,%d,%d), want (%d,%d,%d)", tc.in, f, a, r, tc.files, tc.inL, tc.dL)
		}
	}
}
