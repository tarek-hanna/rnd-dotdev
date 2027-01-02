package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
	stopped chan struct{}
	done    chan struct{}
	once    sync.Once

	opts fakeServerOpts

	mu             sync.Mutex
	promptCount    int
	steeredTexts   []string
	calledMethods  []string
	setModelCalls  []string
	setModeCalls   []string
	setConfigCalls []map[string]any
	cancelReceived chan struct{}
	permReplyCh    chan map[string]any
	elicitReplyCh  chan map[string]any
}

type fakeServerOpts struct {
	nativeID              string
	supportsSteering      bool
	requirePerm           bool
	requireElicit         bool
	useDeltaUsage         bool
	blockUntilCancel      bool
	failAuthOnPrompt      bool
	replayOnLoad          bool
	replayNoTurnID        bool
	replayHistoryOnLoad   bool
	rejectSetConfigOption bool
	rejectSetModel        bool
	sessionNewResult      map[string]any
	sessionLoadResult     map[string]any
	initGate              <-chan struct{}
	onInitArrived         func()
	loadGate              <-chan struct{}
	onLoadArrived         func()
	cumInputOffset        int64
	cumOutputOffset       int64
	cumCostOffset         float64
	cumInputSeq           []int64
	cumOutputSeq          []int64
	cumCostSeq            []float64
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
		stopped:        make(chan struct{}),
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
		close(p.stopped)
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
			if p.opts.onInitArrived != nil {
				p.opts.onInitArrived()
			}
			if p.opts.initGate != nil {
				select {
				case <-p.opts.initGate:
				case <-p.done:
					return
				}
			}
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
			res := p.opts.sessionNewResult
			if res == nil {
				res = map[string]any{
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
				}
			}
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result":  res,
			})

		case "session/load":
			if p.opts.onLoadArrived != nil {
				p.opts.onLoadArrived()
			}
			if p.opts.loadGate != nil {
				select {
				case <-p.opts.loadGate:
				case <-p.done:
					return
				}
			}
			if p.opts.replayHistoryOnLoad {
				p.send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": p.opts.nativeID,
						"update": map[string]any{
							"sessionUpdate": "user_message_chunk",
							"content":       map[string]any{"type": "text", "text": "Replayed user message"},
						},
					},
				})
				p.send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": p.opts.nativeID,
						"update": map[string]any{
							"sessionUpdate": "agent_thought_chunk",
							"content":       map[string]any{"type": "text", "text": "Replayed thought"},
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
							"toolCallId":    "tc-replay-1",
							"kind":          "execute",
							"title":         "Replayed tool",
						},
					},
				})
				p.send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": p.opts.nativeID,
						"update": map[string]any{
							"sessionUpdate": "tool_call_update",
							"toolCallId":    "tc-replay-1",
							"status":        "completed",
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
							"content":       map[string]any{"type": "text", "text": "Replayed assistant reply"},
						},
					},
				})
			}
			if p.opts.replayOnLoad {
				// Replay Turn 1 usage to verify baseline establishment without overwriting turns.
				usageUpdate := map[string]any{
					"sessionUpdate": "usage_update",
					"used":          1200,
					"size":          128000,
					"usage": map[string]any{
						"inputTokens":  500,
						"outputTokens": 120,
					},
					"cost": map[string]any{"amount": 0.01, "currency": "USD"},
				}
				if !p.opts.replayNoTurnID {
					usageUpdate["turnId"] = "turn-0001"
				}
				p.send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": p.opts.nativeID,
						"update":    usageUpdate,
					},
				})
			}
			loadRes := p.opts.sessionLoadResult
			if loadRes == nil {
				loadRes = map[string]any{
					"sessionId": p.opts.nativeID,
					"models":    map[string]any{"currentModelId": "gpt-5"},
				}
			}
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result":  loadRes,
			})

		case "session/set_config_option":
			params := asMap(msg["params"])
			p.mu.Lock()
			p.calledMethods = append(p.calledMethods, method)
			p.setConfigCalls = append(p.setConfigCalls, params)
			p.mu.Unlock()
			if p.opts.rejectSetConfigOption {
				p.send(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg["id"],
					"error": map[string]any{
						"code":    -32601,
						"message": "method not found",
					},
				})
				continue
			}
			cfgID := firstString(params, "configId")
			if cfgID == "" {
				cfgID = "model"
			}
			val := firstString(params, "value")
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result": map[string]any{
					"configOptions": []map[string]any{
						{
							"id":           cfgID,
							"name":         "Model",
							"category":     "model",
							"currentValue": val,
						},
					},
				},
			})

		case "session/set_model":
			params := asMap(msg["params"])
			modelID := firstString(params, "modelId")
			p.mu.Lock()
			p.calledMethods = append(p.calledMethods, method)
			p.setModelCalls = append(p.setModelCalls, modelID)
			p.mu.Unlock()
			if p.opts.rejectSetModel {
				p.send(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg["id"],
					"error": map[string]any{
						"code":    -32602,
						"message": "unknown model",
					},
				})
				continue
			}
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result":  map[string]any{},
			})

		case "session/set_mode":
			params := asMap(msg["params"])
			modeID := firstString(params, "modeId")
			p.mu.Lock()
			p.calledMethods = append(p.calledMethods, method)
			p.setModeCalls = append(p.setModeCalls, modeID)
			p.mu.Unlock()
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result":  map[string]any{},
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
			p.mu.Lock()
			p.calledMethods = append(p.calledMethods, method)
			p.mu.Unlock()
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
		case <-p.stopped:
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
		case <-p.stopped:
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
		case <-p.stopped:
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
	cumIn := int64(500) + p.opts.cumInputOffset
	cumOut := int64(120) + p.opts.cumOutputOffset
	cumCost := 0.01 + p.opts.cumCostOffset
	if turnNum >= 2 {
		cumIn = int64(1200) + p.opts.cumInputOffset
		cumOut = int64(320) + p.opts.cumOutputOffset
		cumCost = 0.03 + p.opts.cumCostOffset
	}
	if idx := turnNum - 1; idx < len(p.opts.cumInputSeq) {
		cumIn = p.opts.cumInputSeq[idx]
	}
	if idx := turnNum - 1; idx < len(p.opts.cumOutputSeq) {
		cumOut = p.opts.cumOutputSeq[idx]
	}
	if idx := turnNum - 1; idx < len(p.opts.cumCostSeq) {
		cumCost = p.opts.cumCostSeq[idx]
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
	if !strings.Contains(detail.ResumeCommand, "dotdev agent -w demo opencode -s 'native-123'") {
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
		if fe.Type != "fleet.snapshot" || fe.PendingAttentionCount != 0 {
			t.Fatalf("expected initial fleet.snapshot with 0 pending attention, got %+v", fe)
		}
	default:
		t.Fatalf("expected initial fleet.snapshot event")
	}
	select {
	case fe := <-fleetCh:
		if fe.Workspace != "demo" {
			t.Fatalf("unexpected fleet event: %+v", fe)
		}
	default:
		t.Fatalf("expected at least one workspace fleet event")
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
	// The resumed ACP server reports cumulative totals continuing from 1200/320/$0.03 -> 1700/440/$0.04.
	spawner.mu.Lock()
	spawner.factory = func(workspace, workdir string, argv []string) *fakeACPProcess {
		return newFakeACPProcess(fakeServerOpts{
			nativeID:        "native-123",
			requirePerm:     false,
			replayOnLoad:    true,
			cumInputOffset:  1200,
			cumOutputOffset: 320,
			cumCostOffset:   0.03,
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
	// turn-0001 (500 in) + turn-0002 (700 in) + turn-0003 (1700-1200=500 in) = 1700 in (not 2900).
	if afterReloadMetrics.TotalTurns != 3 || afterReloadMetrics.InputTokens != 1700 {
		t.Fatalf("metrics double-counted after session/load replay: %+v", afterReloadMetrics)
	}
	// Verify dirty-tree shortstat from diffRunner was NOT stamped/summed onto turn metrics.
	if b := afterReloadMetrics.ByWorkspace["demo"]; b.FilesChanged != 0 || b.LinesAdded != 0 || b.LinesRemoved != 0 {
		t.Fatalf("expected turn metrics not to sum live dirty-tree diff stats, got %+v", b)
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
		if !strings.Contains(got.LoginCommand, "dotdev agent -w ws1 copilot") {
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

func TestRunGitDiffStagedUnstagedAndUnborn(t *testing.T) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}

	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command(gitBin, args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	execLocalLimited := func(ctx context.Context, workdir string, maxBytes int, args ...string) (string, bool, error) {
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Dir = workdir
		var buf bytes.Buffer
		cmd.Stdout = &buf
		cmd.Stderr = &buf
		err := cmd.Run()
		out := buf.String()
		truncated := false
		if len(out) > maxBytes {
			out = out[:maxBytes]
			truncated = true
		}
		return strings.TrimSpace(out), truncated, err
	}

	runGit("init")

	// 1. Unborn repo with a staged file (no HEAD commit yet).
	if err := os.WriteFile(filepath.Join(repo, "hello.txt"), []byte("line1\nline2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "hello.txt")

	unbornDiff, err := runGitDiff(context.Background(), repo, execLocalLimited)
	if err != nil {
		t.Fatalf("runGitDiff unborn: %v", err)
	}
	if unbornDiff.FilesChanged != 1 || unbornDiff.LinesAdded != 2 || unbornDiff.LinesRemoved != 0 {
		t.Fatalf("unborn diff stats = (%d,%d,%d), want (1,2,0)", unbornDiff.FilesChanged, unbornDiff.LinesAdded, unbornDiff.LinesRemoved)
	}
	if !strings.Contains(unbornDiff.Diff, "+line1") {
		t.Fatalf("expected staged unborn file in diff, got %q", unbornDiff.Diff)
	}

	// 2. Commit initial file, then make one staged edit and one unstaged edit.
	runGit("commit", "-m", "initial")
	if err := os.WriteFile(filepath.Join(repo, "staged.txt"), []byte("staged-a\nstaged-b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "staged.txt")
	if err := os.WriteFile(filepath.Join(repo, "hello.txt"), []byte("line1\nline2-edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	bothDiff, err := runGitDiff(context.Background(), repo, execLocalLimited)
	if err != nil {
		t.Fatalf("runGitDiff committed: %v", err)
	}
	if bothDiff.FilesChanged != 2 || bothDiff.LinesAdded != 3 || bothDiff.LinesRemoved != 1 {
		t.Fatalf("staged+unstaged diff stats = (%d,%d,%d), want (2,3,1)", bothDiff.FilesChanged, bothDiff.LinesAdded, bothDiff.LinesRemoved)
	}
	if !strings.Contains(bothDiff.Diff, "+staged-a") || !strings.Contains(bothDiff.Diff, "+line2-edited") {
		t.Fatalf("expected both staged and unstaged changes in diff, got %q", bothDiff.Diff)
	}
}

func TestManagerConcurrentLaunchRespectsSlotReservation(t *testing.T) {
	gate := make(chan struct{})
	var spawned atomic.Int32
	var arrived atomic.Int32
	allAllowedArrived := make(chan struct{})

	spawner := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			n := spawned.Add(1)
			return newFakeACPProcess(fakeServerOpts{
				nativeID: fmt.Sprintf("nat-conc-%d", n),
				initGate: gate,
				onInitArrived: func() {
					if arrived.Add(1) == 2 {
						close(allAllowedArrived)
					}
				},
			})
		},
	}

	mgr, err := NewManager(ManagerOptions{
		BaseDir:         t.TempDir(),
		Spawner:         spawner,
		MaxPerWorkspace: 2,
		MaxGlobal:       3,
		IdleTimeout:     -1,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	const callers = 5
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, err := mgr.LaunchSession(context.Background(), "ws1", LaunchRequest{
				Agent: "opencode",
				Title: fmt.Sprintf("sess-%d", idx),
			})
			errs <- err
		}(i)
	}

	// Wait until the 2 allowed handshakes are in-flight before releasing the gate.
	select {
	case <-allAllowedArrived:
	case <-time.After(3 * time.Second):
		close(gate)
		t.Fatal("timed out waiting for 2 allowed launches to reach initialize")
	}

	// Verify only 2 processes were spawned while handshakes are still blocked!
	if got := spawned.Load(); got != 2 {
		close(gate)
		t.Fatalf("expected at most 2 spawned children while handshakes in-flight, got %d", got)
	}

	close(gate)
	wg.Wait()
	close(errs)

	var okCount, limitCount int
	for err := range errs {
		if err == nil {
			okCount++
		} else if errors.Is(err, ErrLimitReached) {
			limitCount++
		} else {
			t.Fatalf("unexpected launch error: %v", err)
		}
	}
	if okCount != 2 || limitCount != 3 {
		t.Fatalf("got ok=%d limit=%d, want ok=2 limit=3", okCount, limitCount)
	}
	if got := spawned.Load(); got != 2 {
		t.Fatalf("total spawned children = %d, want 2", got)
	}
}

func TestManagerConcurrentSendPromptReattachSpawnsOnce(t *testing.T) {
	var loadGate chan struct{}
	var loadArrived chan struct{}
	var spawnCount atomic.Int32

	spawner := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			n := spawnCount.Add(1)
			opts := fakeServerOpts{
				nativeID:         "nat-reattach-1",
				blockUntilCancel: n >= 2,
			}
			if n >= 2 && loadGate != nil {
				opts.loadGate = loadGate
				opts.onLoadArrived = func() {
					select {
					case loadArrived <- struct{}{}:
					default:
					}
				}
			}
			return newFakeACPProcess(opts)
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
	defer mgr.CloseAll()

	ctx := context.Background()
	sess, err := mgr.LaunchSession(ctx, "demo", LaunchRequest{Agent: "opencode"})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}

	// Simulate reaped idle process (client == nil).
	mgr.CloseWorkspace("demo")
	if spawnCount.Load() != 1 {
		t.Fatalf("expected 1 initial spawn, got %d", spawnCount.Load())
	}

	loadGate = make(chan struct{})
	loadArrived = make(chan struct{}, 4)

	errCh := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errCh <- mgr.SendPrompt(ctx, "demo", sess.ID, PromptRequest{Prompt: fmt.Sprintf("prompt-%d", idx)})
		}(i)
	}

	select {
	case <-loadArrived:
	case <-time.After(3 * time.Second):
		close(loadGate)
		t.Fatal("timed out waiting for reattach session/load")
	}

	// Give the second goroutine a brief moment to contend on rt.attaching.
	time.Sleep(30 * time.Millisecond)
	close(loadGate)
	wg.Wait()
	close(errCh)

	var okCount, conflictCount int
	for err := range errCh {
		if err == nil {
			okCount++
		} else if errors.Is(err, ErrConflict) {
			conflictCount++
		} else {
			t.Fatalf("unexpected SendPrompt error: %v", err)
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("got ok=%d conflict=%d, want ok=1 conflict=1", okCount, conflictCount)
	}
	if got := spawnCount.Load(); got != 2 {
		t.Fatalf("expected exactly 1 reattach spawn (2 total), got %d", got)
	}
}

func TestManagerBroadcastFleetUnsubscribeNoPanic(t *testing.T) {
	mgr, err := NewManager(ManagerOptions{
		BaseDir:     t.TempDir(),
		IdleTimeout: -1,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_, unsub := mgr.SubscribeFleet()
				unsub()
			}
		}()
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sum := SessionSummary{ID: "0123456789abcdef", Workspace: "demo"}
			for j := 0; j < 200; j++ {
				mgr.broadcastFleet("session.updated", &sum)
			}
		}()
	}
	wg.Wait()
}

func TestManagerOverflowingSessionSubscriberClosedAndRemoved(t *testing.T) {
	spawner := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{nativeID: "nat-overflow"})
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
	defer mgr.CloseAll()

	sess, err := mgr.LaunchSession(context.Background(), "demo", LaunchRequest{Agent: "opencode"})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}

	// Subscribe after current events; buffer capacity is 256. Do NOT drain yet.
	evCh, unsub, err := mgr.SubscribeSession("demo", sess.ID, 100)
	if err != nil {
		t.Fatalf("SubscribeSession: %v", err)
	}
	defer unsub()

	rt, err := mgr.lookupSession("demo", sess.ID)
	if err != nil {
		t.Fatalf("lookupSession: %v", err)
	}

	rt.mu.Lock()
	for i := 0; i < 270; i++ {
		mgr.emitEventLocked(rt, EventMessageDelta, "turn-0001", map[string]any{"text": "x"})
	}
	remainingSubs := len(rt.subs)
	rt.mu.Unlock()

	if remainingSubs != 0 {
		t.Fatalf("expected overflowing subscriber to be removed, got %d subs", remainingSubs)
	}

	// Drain all buffered events and verify the channel is closed.
	drained := 0
	for range evCh {
		drained++
	}
	if drained != 256 {
		t.Fatalf("expected 256 buffered events before close, got %d", drained)
	}
}

func TestManagerReloadRestoresCumulativeBaselines(t *testing.T) {
	baseDir := t.TempDir()
	spawner1 := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{
				nativeID:     "nat-cum-reload",
				cumInputSeq:  []int64{500},
				cumOutputSeq: []int64{100},
				cumCostSeq:   []float64{0.01},
			})
		},
	}

	mgr1, err := NewManager(ManagerOptions{BaseDir: baseDir, Spawner: spawner1, IdleTimeout: -1})
	if err != nil {
		t.Fatalf("NewManager 1: %v", err)
	}
	ctx := context.Background()
	sess, err := mgr1.LaunchSession(ctx, "demo", LaunchRequest{Agent: "opencode", Prompt: "Turn 1"})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	waitUntil(t, 3*time.Second, "turn 1 done", func() bool {
		d, _ := mgr1.GetSession("demo", sess.ID, 0)
		return d != nil && d.Status == StatusIdle && d.Metrics.Turns == 1
	})
	mgr1.CloseAll()

	// Reload in a fresh manager; resumed ACP process emits cumulative 1200 input / 300 output / $0.03.
	spawner2 := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{
				nativeID:     "nat-cum-reload",
				cumInputSeq:  []int64{1200},
				cumOutputSeq: []int64{300},
				cumCostSeq:   []float64{0.03},
			})
		},
	}
	mgr2, err := NewManager(ManagerOptions{BaseDir: baseDir, Spawner: spawner2, IdleTimeout: -1})
	if err != nil {
		t.Fatalf("NewManager 2: %v", err)
	}
	defer mgr2.CloseAll()

	if err := mgr2.SendPrompt(ctx, "demo", sess.ID, PromptRequest{Prompt: "Turn 2"}); err != nil {
		t.Fatalf("SendPrompt turn 2: %v", err)
	}
	waitUntil(t, 3*time.Second, "turn 2 done", func() bool {
		d, _ := mgr2.GetSession("demo", sess.ID, 0)
		return d != nil && d.Status == StatusIdle && d.Metrics.Turns == 2
	})

	d, err := mgr2.GetSession("demo", sess.ID, 0)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	// Total must be 1200 input / 300 output (NOT 1700 / 400).
	if d.Metrics.InputTokens != 1200 || d.Metrics.OutputTokens != 300 {
		t.Fatalf("expected cumulative total (1200, 300) after reload, got (%d, %d)", d.Metrics.InputTokens, d.Metrics.OutputTokens)
	}
}

func TestManagerSuppressReplayOnReattachAndAllowInitialImport(t *testing.T) {
	baseDir := t.TempDir()
	spawner := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{
				nativeID:            "nat-replay-hist",
				replayHistoryOnLoad: true,
			})
		},
	}
	mgr, err := NewManager(ManagerOptions{BaseDir: baseDir, Spawner: spawner, IdleTimeout: -1})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	ctx := context.Background()
	// 1. Initial CLI history import (rt.seq == 0): replay events SHOULD be imported.
	imported, err := mgr.LaunchSession(ctx, "demo", LaunchRequest{
		Agent:          "opencode",
		ResumeNativeID: "nat-replay-hist",
	})
	if err != nil {
		t.Fatalf("LaunchSession import: %v", err)
	}
	var importedReplayCount, importedUserCount int
	for _, ev := range imported.Events {
		if ev.Type == EventMessageDelta || ev.Type == EventMessageComplete || ev.Type == EventToolStart || ev.Type == EventToolDone {
			importedReplayCount++
		}
		if ev.Type == EventMessageComplete && ev.Data["role"] == "user" && ev.Data["text"] == "Replayed user message" {
			importedUserCount++
		}
	}
	if importedReplayCount != 5 {
		t.Fatalf("expected 5 imported replay events on initial load (seq==0), got %d: %+v", importedReplayCount, imported.Events)
	}
	if importedUserCount != 1 {
		t.Fatalf("expected initial CLI session import to preserve replayed user_message_chunk, got %d", importedUserCount)
	}

	// 2. Reattach to the existing session (rt.seq > 0): replay events MUST be suppressed!
	mgr.CloseWorkspace("demo")
	if err := mgr.SendPrompt(ctx, "demo", imported.ID, PromptRequest{Prompt: "New turn after reattach"}); err != nil {
		t.Fatalf("SendPrompt reattach: %v", err)
	}
	waitUntil(t, 3*time.Second, "turn done after reattach", func() bool {
		d, _ := mgr.GetSession("demo", imported.ID, 0)
		return d != nil && d.Status == StatusIdle && d.Metrics.Turns == 1
	})

	after, err := mgr.GetSession("demo", imported.ID, 0)
	if err != nil {
		t.Fatalf("GetSession after reattach: %v", err)
	}
	var replayedToolStarts, replayedAssistant, replayedUser int
	for _, ev := range after.Events {
		if ev.Type == EventToolStart && ev.Data["toolCallId"] == "tc-replay-1" {
			replayedToolStarts++
		}
		if ev.Type == EventMessageDelta && ev.Data["text"] == "Replayed assistant reply" {
			replayedAssistant++
		}
		if ev.Type == EventMessageComplete && ev.Data["role"] == "user" && ev.Data["text"] == "Replayed user message" {
			replayedUser++
		}
	}
	if replayedToolStarts != 1 || replayedAssistant != 1 || replayedUser != 1 {
		t.Fatalf("duplicate replay events recorded on reattach: toolStarts=%d assistant=%d user=%d", replayedToolStarts, replayedAssistant, replayedUser)
	}
}

func TestManagerReplayUsageEstablishesBaselinesWithoutFakeReplayTurnOrOverwrite(t *testing.T) {
	baseDir := t.TempDir()
	ctx := context.Background()

	// Case A: Initial import with replay usage (no turnId) establishes baseCum* without creating a "replay" turn.
	spawnerA := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{
				nativeID:       "nat-replay-usage-a",
				replayOnLoad:   true,
				replayNoTurnID: true,
				cumInputSeq:    []int64{1200},
				cumOutputSeq:   []int64{320},
				cumCostSeq:     []float64{0.03},
			})
		},
	}
	mgrA, err := NewManager(ManagerOptions{BaseDir: baseDir, Spawner: spawnerA, IdleTimeout: -1})
	if err != nil {
		t.Fatalf("NewManager A: %v", err)
	}
	defer mgrA.CloseAll()

	sessA, err := mgrA.LaunchSession(ctx, "demo", LaunchRequest{
		Agent:          "opencode",
		ResumeNativeID: "nat-replay-usage-a",
	})
	if err != nil {
		t.Fatalf("LaunchSession A: %v", err)
	}
	if sessA.Metrics.Turns != 0 {
		t.Fatalf("expected 0 recorded turns after replay usage (no fake 'replay' turn), got %d", sessA.Metrics.Turns)
	}
	if sessA.Metrics.ContextUsed != 1200 || sessA.Metrics.ContextLimit != 128000 {
		t.Fatalf("expected context window updated from replay (1200/128000), got %d/%d", sessA.Metrics.ContextUsed, sessA.Metrics.ContextLimit)
	}
	turnsA, _ := mgrA.store.SessionTurnMetrics(sessA.ID)
	if len(turnsA) != 0 {
		t.Fatalf("expected no persisted turns after replay, got %+v", turnsA)
	}

	// Next live turn reports cumulative 1200/320; baseline 500/120 from replay yields delta 700/200!
	if err := mgrA.SendPrompt(ctx, "demo", sessA.ID, PromptRequest{Prompt: "Continue"}); err != nil {
		t.Fatalf("SendPrompt A: %v", err)
	}
	waitUntil(t, 3*time.Second, "turn 1 A idle", func() bool {
		d, _ := mgrA.GetSession("demo", sessA.ID, 0)
		return d != nil && d.Status == StatusIdle && d.Metrics.Turns == 1
	})
	dA, _ := mgrA.GetSession("demo", sessA.ID, 0)
	if dA.Metrics.InputTokens != 700 || dA.Metrics.OutputTokens != 200 {
		t.Fatalf("expected replay baseline subtraction (700, 200), got (%d, %d)", dA.Metrics.InputTokens, dA.Metrics.OutputTokens)
	}

	// Case B: Existing turn-0001 with DurationMS & ToolCalls must NOT be overwritten by replay usage.
	origTS := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	rtA, _ := mgrA.lookupSession("demo", sessA.ID)
	rtA.mu.Lock()
	origTurn := rtA.turnsByID["turn-0001"]
	origTurn.DurationMS = 4321
	origTurn.ToolCalls = 7
	origTurn.Timestamp = origTS
	rtA.turnsByID["turn-0001"] = origTurn
	_ = mgrA.store.RecordTurnMetrics(origTurn)
	rtA.mu.Unlock()

	mgrA.CloseWorkspace("demo")
	// Reattach with replayOnLoad (replays turnId="turn-0001" with DurationMS=0, ToolCalls=0).
	spawnerA.mu.Lock()
	spawnerA.factory = func(workspace, workdir string, argv []string) *fakeACPProcess {
		return newFakeACPProcess(fakeServerOpts{
			nativeID:     "nat-replay-usage-a",
			replayOnLoad: true,
			cumInputSeq:  []int64{1500},
			cumOutputSeq: []int64{400},
			cumCostSeq:   []float64{0.04},
		})
	}
	spawnerA.mu.Unlock()

	if err := mgrA.SendPrompt(ctx, "demo", sessA.ID, PromptRequest{Prompt: "Turn 2"}); err != nil {
		t.Fatalf("SendPrompt B: %v", err)
	}
	waitUntil(t, 3*time.Second, "turn 2 idle", func() bool {
		d, _ := mgrA.GetSession("demo", sessA.ID, 0)
		return d != nil && d.Status == StatusIdle && d.Metrics.Turns == 2
	})

	turnsAfter, err := mgrA.store.SessionTurnMetrics(sessA.ID)
	if err != nil {
		t.Fatalf("SessionTurnMetrics: %v", err)
	}
	var foundTurn1 *TurnMetrics
	for i := range turnsAfter {
		if turnsAfter[i].TurnID == "replay" {
			t.Fatalf("unexpected fake 'replay' turn persisted: %+v", turnsAfter[i])
		}
		if turnsAfter[i].TurnID == "turn-0001" {
			foundTurn1 = &turnsAfter[i]
		}
	}
	if foundTurn1 == nil {
		t.Fatal("turn-0001 missing")
	}
	if foundTurn1.DurationMS != 4321 || foundTurn1.ToolCalls != 7 || !foundTurn1.Timestamp.Equal(origTS) {
		t.Fatalf("replay overwrote existing turn-0001 metadata: %+v", *foundTurn1)
	}
}

func TestManagerCloseWorkspaceClearsPendingAndResetsToIdle(t *testing.T) {
	baseDir := t.TempDir()
	var nSpawn atomic.Int32
	spawner := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			if nSpawn.Add(1) == 1 {
				return newFakeACPProcess(fakeServerOpts{
					nativeID:    "nat-perm-stop",
					requirePerm: true,
				})
			}
			return newFakeACPProcess(fakeServerOpts{
				nativeID:         "nat-work-stop",
				blockUntilCancel: true,
			})
		},
	}

	mgr, err := NewManager(ManagerOptions{BaseDir: baseDir, Spawner: spawner, IdleTimeout: -1})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	fleetCh, unsubFleet := mgr.SubscribeFleet()
	defer unsubFleet()

	ctx := context.Background()
	sPerm, err := mgr.LaunchSession(ctx, "demo", LaunchRequest{Agent: "opencode", Prompt: "Needs approval"})
	if err != nil {
		t.Fatalf("LaunchSession perm: %v", err)
	}
	sWork, err := mgr.LaunchSession(ctx, "demo", LaunchRequest{Agent: "copilot", Prompt: "Working task"})
	if err != nil {
		t.Fatalf("LaunchSession work: %v", err)
	}

	waitUntil(t, 3*time.Second, "sPerm waiting_approval", func() bool {
		d, _ := mgr.GetSession("demo", sPerm.ID, 0)
		return d != nil && d.Status == StatusWaitingApproval && d.PendingApprovals == 1 && len(d.PendingPermissions) == 1
	})
	waitUntil(t, 3*time.Second, "sWork working", func() bool {
		d, _ := mgr.GetSession("demo", sWork.ID, 0)
		return d != nil && d.Status == StatusWorking
	})

	// Drain prior fleet events before stopping workspace.
	for draining := true; draining; {
		select {
		case <-fleetCh:
		default:
			draining = false
		}
	}

	mgr.CloseWorkspace("demo")

	dPerm, err := mgr.GetSession("demo", sPerm.ID, 0)
	if err != nil {
		t.Fatalf("GetSession sPerm: %v", err)
	}
	if dPerm.Status != StatusIdle || dPerm.PendingApprovals != 0 || len(dPerm.PendingPermissions) != 0 {
		t.Fatalf("expected sPerm idle with 0 pending perms, got status=%s pending=%d list=%d", dPerm.Status, dPerm.PendingApprovals, len(dPerm.PendingPermissions))
	}

	dWork, err := mgr.GetSession("demo", sWork.ID, 0)
	if err != nil {
		t.Fatalf("GetSession sWork: %v", err)
	}
	if dWork.Status != StatusIdle {
		t.Fatalf("expected sWork idle after CloseWorkspace, got status=%s", dWork.Status)
	}

	// Verify fleet received session.updated transitions to idle and pendingAttentionCount dropped to 0.
	seenIdle := map[string]bool{}
	var lastAttn int = -1
	for draining := true; draining; {
		select {
		case fe := <-fleetCh:
			if fe.Type == "session.updated" && fe.Session != nil && fe.Session.Status == StatusIdle {
				seenIdle[fe.SessionID] = true
				lastAttn = fe.PendingAttentionCount
			}
		default:
			draining = false
		}
	}
	if !seenIdle[sPerm.ID] || !seenIdle[sWork.ID] {
		t.Fatalf("expected fleet session.updated idle events for both sessions, got %+v", seenIdle)
	}
	if lastAttn != 0 {
		t.Fatalf("expected final PendingAttentionCount=0, got %d", lastAttn)
	}

	// Verify persisted state on disk reflects idle & 0 pending approvals.
	persisted, err := mgr.store.LoadWorkspaceSessions("demo")
	if err != nil {
		t.Fatalf("LoadWorkspaceSessions: %v", err)
	}
	for _, p := range persisted {
		if p.Status != StatusIdle || p.PendingApprovals != 0 || p.PendingElicitations != 0 {
			t.Fatalf("persisted session %s not reset to idle: %+v", p.ID, p)
		}
	}
}

// stubbornACPProcess is a fake Process that completes ACP initialize + session/new,
// then triggers either an oversized stdout frame or early stdout EOF while refusing
// to exit until Kill() is explicitly called.
type stubbornACPProcess struct {
	c2sR *io.PipeReader
	c2sW *io.PipeWriter
	s2cR *io.PipeReader
	s2cW *io.PipeWriter
	errR *io.PipeReader
	errW *io.PipeWriter

	killed  atomic.Bool
	stopped chan struct{}
	done    chan struct{}
	once    sync.Once

	trigger chan struct{}
	mode    string // "oversized" or "eof"
}

func newStubbornACPProcess(mode string) *stubbornACPProcess {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	errR, errW := io.Pipe()
	p := &stubbornACPProcess{
		c2sR:    c2sR,
		c2sW:    c2sW,
		s2cR:    s2cR,
		s2cW:    s2cW,
		errR:    errR,
		errW:    errW,
		stopped: make(chan struct{}),
		done:    make(chan struct{}),
		trigger: make(chan struct{}),
		mode:    mode,
	}
	go p.serve()
	return p
}

func (p *stubbornACPProcess) Stdin() io.WriteCloser { return p.c2sW }
func (p *stubbornACPProcess) Stdout() io.Reader     { return p.s2cR }
func (p *stubbornACPProcess) Stderr() io.Reader     { return p.errR }
func (p *stubbornACPProcess) Wait() error {
	<-p.done
	return nil
}
func (p *stubbornACPProcess) Kill() error {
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

func (p *stubbornACPProcess) serve() {
	defer close(p.done)
	defer p.s2cW.Close()
	defer p.errW.Close()

	writeJSON := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = p.s2cW.Write(append(b, '\n'))
	}

	scanner := bufio.NewScanner(p.c2sR)
	scanner.Buffer(make([]byte, 64*1024), MaxScannerBufferBytes)
	for scanner.Scan() {
		var msg map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			continue
		}
		method, _ := msg["method"].(string)
		switch method {
		case "initialize":
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result": map[string]any{
					"protocolVersion":   1,
					"agentCapabilities": map[string]any{"loadSession": true},
				},
			})
		case "session/new":
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result": map[string]any{
					"sessionId": "nat-stubborn",
				},
			})
			go func() {
				select {
				case <-p.trigger:
				case <-p.stopped:
					return
				}
				switch p.mode {
				case "oversized":
					// Exceed MaxScannerBufferBytes so ACPClient.readLoop exits with bufio.ErrTooLong.
					oversized := make([]byte, MaxScannerBufferBytes+1024)
					for i := range oversized {
						oversized[i] = 'a'
					}
					oversized[len(oversized)-1] = '\n'
					_, _ = p.s2cW.Write(oversized)
				case "eof":
					// Close stdout early while keeping the process alive until Kill().
					_ = p.s2cW.Close()
				}
			}()
		}
	}

	// Stay alive until explicitly killed!
	<-p.stopped
}

type stubbornSpawner struct {
	mu      sync.Mutex
	mode    string
	spawned []*stubbornACPProcess
}

func (s *stubbornSpawner) Spawn(_ context.Context, _, _ string, _ []string) (Process, error) {
	p := newStubbornACPProcess(s.mode)
	s.mu.Lock()
	s.spawned = append(s.spawned, p)
	s.mu.Unlock()
	return p, nil
}

func TestManagerReapsProcessOnOversizedFrameAndEarlyStdoutEOF(t *testing.T) {
	for _, tc := range []struct {
		name       string
		mode       string
		wantStatus SessionStatus
	}{
		{name: "OversizedFrame", mode: "oversized", wantStatus: StatusFailed},
		{name: "EarlyStdoutEOF", mode: "eof", wantStatus: StatusIdle},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			spawner := &stubbornSpawner{mode: tc.mode}
			mgr, err := NewManager(ManagerOptions{
				BaseDir:     t.TempDir(),
				Spawner:     spawner,
				IdleTimeout: -1,
			})
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			defer mgr.CloseAll()

			ctx := context.Background()
			sess, err := mgr.LaunchSession(ctx, "demo", LaunchRequest{Agent: "opencode"})
			if err != nil {
				t.Fatalf("LaunchSession: %v", err)
			}

			spawner.mu.Lock()
			proc := spawner.spawned[0]
			spawner.mu.Unlock()

			// Trigger oversized stdout frame / early stdout EOF while process stays alive until Kill().
			close(proc.trigger)

			// Background reaper launched by handleTransportClose must kill and reap proc promptly.
			select {
			case <-proc.done:
			case <-time.After(3 * time.Second):
				t.Fatalf("timed out waiting for stubborn process (%s) to be killed and reaped", tc.mode)
			}
			if !proc.killed.Load() {
				t.Fatalf("expected stubborn process (%s) to be killed", tc.mode)
			}

			rt, err := mgr.lookupSession("demo", sess.ID)
			if err != nil {
				t.Fatalf("lookupSession: %v", err)
			}
			waitUntil(t, 3*time.Second, "runtime proc cleared and expected status", func() bool {
				rt.mu.Lock()
				defer rt.mu.Unlock()
				return rt.client == nil && rt.proc == nil && rt.summary.Status == tc.wantStatus
			})

			// CloseWorkspace and ArchiveSession must complete promptly without hanging.
			done := make(chan struct{})
			go func() {
				mgr.CloseWorkspace("demo")
				_ = mgr.ArchiveSession(ctx, "demo", sess.ID, false)
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatalf("CloseWorkspace/ArchiveSession hung after %s", tc.mode)
			}
		})
	}
}

func TestManagerSubscribeFleetInitialSnapshot(t *testing.T) {
	spawner := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{
				nativeID:    "nat-fleet-snap",
				requirePerm: true,
			})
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
	defer mgr.CloseAll()

	// Initial subscription before any pending approvals receives snapshot with count 0.
	ch0, unsub0 := mgr.SubscribeFleet()
	defer unsub0()
	select {
	case ev := <-ch0:
		if ev.Type != "fleet.snapshot" || ev.PendingAttentionCount != 0 {
			t.Fatalf("expected initial fleet.snapshot count=0, got %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for initial fleet.snapshot (0)")
	}

	// Launch a session and trigger waiting_approval.
	sess, err := mgr.LaunchSession(context.Background(), "demo", LaunchRequest{
		Agent:  "opencode",
		Prompt: "Need approval",
	})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	waitUntil(t, 3*time.Second, "waiting_approval", func() bool {
		d, _ := mgr.GetSession("demo", sess.ID, 0)
		return d != nil && d.Status == StatusWaitingApproval
	})

	// A fresh fleet subscriber (e.g., after SSE reconnect) must immediately receive
	// fleet.snapshot with PendingAttentionCount == 1 without waiting for a new event.
	ch1, unsub1 := mgr.SubscribeFleet()
	defer unsub1()
	select {
	case ev := <-ch1:
		if ev.Type != "fleet.snapshot" || ev.PendingAttentionCount != 1 {
			t.Fatalf("expected reconnect fleet.snapshot count=1, got %+v", ev)
		}
		if ev.Timestamp.IsZero() {
			t.Fatalf("expected non-zero snapshot timestamp")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for reconnect fleet.snapshot (1)")
	}
}

func TestManagerEmitEventJournalPersistenceFailure(t *testing.T) {
	spawner := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{nativeID: "nat-journal-fail"})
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
	defer mgr.CloseAll()

	sess, err := mgr.LaunchSession(context.Background(), "demo", LaunchRequest{Agent: "opencode"})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}

	rt, err := mgr.lookupSession("demo", sess.ID)
	if err != nil {
		t.Fatalf("lookupSession: %v", err)
	}

	rt.mu.Lock()
	seqBefore := rt.seq
	rt.mu.Unlock()

	evCh, unsub, err := mgr.SubscribeSession("demo", sess.ID, seqBefore)
	if err != nil {
		t.Fatalf("SubscribeSession: %v", err)
	}
	defer unsub()

	// Replace the journal file with a directory so AppendEvent deterministically fails.
	jp, err := mgr.store.journalPath("demo", sess.ID)
	if err != nil {
		t.Fatalf("journalPath: %v", err)
	}
	if err := os.Remove(jp); err != nil {
		t.Fatalf("remove journal file: %v", err)
	}
	if err := os.Mkdir(jp, 0o700); err != nil {
		t.Fatalf("mkdir at journal path: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(jp) })

	rt.mu.Lock()
	emitErr := mgr.emitEventLocked(rt, EventMessageDelta, "turn-0001", map[string]any{
		"role": "assistant",
		"text": "unpersisted delta",
	})
	seqAfter := rt.seq
	lastErr := rt.summary.LastError
	remainingSubs := len(rt.subs)
	rt.mu.Unlock()

	if emitErr == nil {
		t.Fatal("expected emitEventLocked to return persistence error")
	}
	if seqAfter != seqBefore {
		t.Fatalf("expected rt.seq to stay %d on journal failure, got %d", seqBefore, seqAfter)
	}
	if !strings.Contains(lastErr, "persist journal event "+EventMessageDelta) {
		t.Fatalf("expected LastError to record journal failure, got %q", lastErr)
	}
	if remainingSubs != 0 {
		t.Fatalf("expected all subscribers to be closed and removed on journal failure, got %d", remainingSubs)
	}

	// Subscriber channel must be closed without receiving any unpersisted event.
	select {
	case ev, ok := <-evCh:
		if ok {
			t.Fatalf("expected no unpersisted event on subscriber channel, got %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for subscriber channel close on journal failure")
	}
}

func TestParseSessionConfigSynthesizesModelsAndModes(t *testing.T) {
	t.Run("SynthesizeFromModelsAndModesWhenConfigOptionsOmitted", func(t *testing.T) {
		res := map[string]any{
			"models": map[string]any{
				"currentModelId": "openrouter/claude-3.7",
				"availableModels": []any{
					map[string]any{
						"modelId":     "openrouter/claude-3.7",
						"name":        "Claude 3.7 Sonnet",
						"description": "Fast reasoning model",
					},
					map[string]any{
						"id": "openrouter/gpt-5",
					},
				},
			},
			"modes": map[string]any{
				"currentModeId": "code",
				"availableModes": []any{
					map[string]any{
						"id":          "code",
						"name":        "Code",
						"description": "Edit files and run commands",
					},
					map[string]any{
						"id":   "plan",
						"name": "Plan",
					},
				},
			},
		}

		opts, model, mode := parseSessionConfig(res)
		if model != "openrouter/claude-3.7" || mode != "code" {
			t.Fatalf("got model=%q mode=%q, want openrouter/claude-3.7 / code", model, mode)
		}
		if len(opts) != 2 {
			t.Fatalf("expected 2 synthesized options, got %+v", opts)
		}

		modelOpt := opts[0]
		if modelOpt.ID != "model" || modelOpt.Name != "Model" || modelOpt.Category != "model" || modelOpt.Value != "openrouter/claude-3.7" {
			t.Fatalf("unexpected model option: %+v", modelOpt)
		}
		if len(modelOpt.Options) != 2 ||
			modelOpt.Options[0].Value != "openrouter/claude-3.7" ||
			modelOpt.Options[0].Label != "Claude 3.7 Sonnet" ||
			modelOpt.Options[0].Description != "Fast reasoning model" ||
			modelOpt.Options[1].Value != "openrouter/gpt-5" ||
			modelOpt.Options[1].Label != "openrouter/gpt-5" {
			t.Fatalf("unexpected synthesized model choices: %+v", modelOpt.Options)
		}

		modeOpt := opts[1]
		if modeOpt.ID != "mode" || modeOpt.Name != "Mode" || modeOpt.Category != "mode" || modeOpt.Value != "code" {
			t.Fatalf("unexpected mode option: %+v", modeOpt)
		}
		if len(modeOpt.Options) != 2 || modeOpt.Options[0].Value != "code" || modeOpt.Options[1].Value != "plan" {
			t.Fatalf("unexpected synthesized mode choices: %+v", modeOpt.Options)
		}
	})

	t.Run("PreserveExistingConfigOptionsWithoutDuplicatingModel", func(t *testing.T) {
		res := map[string]any{
			"configOptions": []any{
				map[string]any{
					"id":           "model",
					"name":         "Model",
					"category":     "model",
					"currentValue": "gemini-4-neon",
					"options": []any{
						map[string]any{"value": "gemini-4-neon", "name": "Gemini 4 Neon"},
						map[string]any{"value": "gemini-4-carbon", "name": "Gemini 4 Carbon"},
					},
				},
			},
			"models": map[string]any{
				"currentModelId": "gemini-4-neon-high",
				"availableModels": []any{
					map[string]any{"modelId": "gemini-4-neon-high", "name": "Gemini 4 Neon High"},
				},
			},
			"modes": map[string]any{
				"currentModeId": "auto",
				"availableModes": []any{
					map[string]any{"id": "auto", "name": "Auto"},
					map[string]any{"id": "plan", "name": "Plan"},
				},
			},
		}

		opts, model, mode := parseSessionConfig(res)
		if model != "gemini-4-neon" || mode != "auto" {
			t.Fatalf("got model=%q mode=%q, want gemini-4-neon / auto", model, mode)
		}
		if len(opts) != 2 {
			t.Fatalf("expected 2 options (existing model + synthesized mode), got %+v", opts)
		}
		if opts[0].ID != "model" || opts[0].Value != "gemini-4-neon" || len(opts[0].Options) != 2 {
			t.Fatalf("existing model configOption was not preserved: %+v", opts[0])
		}
		if opts[1].ID != "mode" || opts[1].Value != "auto" || len(opts[1].Options) != 2 {
			t.Fatalf("expected synthesized mode option, got %+v", opts[1])
		}
	})
}

func TestManagerConfigOptionsPersistenceReattachAndPurge(t *testing.T) {
	baseDir := t.TempDir()
	newResult := map[string]any{
		"sessionId": "nat-cfg-persist",
		"models": map[string]any{
			"currentModelId": "gpt-5",
			"availableModels": []any{
				map[string]any{"modelId": "gpt-5", "name": "GPT-5"},
				map[string]any{"modelId": "claude-sonnet", "name": "Claude Sonnet"},
			},
		},
	}

	spawner1 := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{
				nativeID:         "nat-cfg-persist",
				sessionNewResult: newResult,
			})
		},
	}

	mgr1, err := NewManager(ManagerOptions{BaseDir: baseDir, Spawner: spawner1, IdleTimeout: -1})
	if err != nil {
		t.Fatalf("NewManager 1: %v", err)
	}

	ctx := context.Background()
	sess, err := mgr1.LaunchSession(ctx, "demo", LaunchRequest{Agent: "opencode"})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	if len(sess.ConfigOptions) != 2 || sess.ConfigOptions[0].ID != "model" || len(sess.ConfigOptions[0].Options) != 2 || sess.ConfigOptions[1].ID != "mode" {
		t.Fatalf("expected synthesized model + mode options on launch, got %+v", sess.ConfigOptions)
	}

	cfgPath, err := mgr1.store.configOptionsPath("demo", sess.ID)
	if err != nil {
		t.Fatalf("configOptionsPath: %v", err)
	}
	fi, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("expected config options file %s to exist: %v", cfgPath, err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("config options file perm = %v, want 0600", fi.Mode().Perm())
	}

	// Shut down mgr1 and reload into mgr2 (simulating web server restart / idle reap).
	mgr1.CloseAll()

	spawner2 := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{
				nativeID: "nat-cfg-persist",
				sessionLoadResult: map[string]any{
					"sessionId": "nat-cfg-persist",
					"models":    map[string]any{"currentModelId": "gpt-5"},
				},
			})
		},
	}
	mgr2, err := NewManager(ManagerOptions{BaseDir: baseDir, Spawner: spawner2, IdleTimeout: -1})
	if err != nil {
		t.Fatalf("NewManager 2: %v", err)
	}

	reloaded, err := mgr2.GetSession("demo", sess.ID, 0)
	if err != nil {
		t.Fatalf("GetSession after reload: %v", err)
	}
	if len(reloaded.ConfigOptions) != 2 || reloaded.ConfigOptions[0].ID != "model" || len(reloaded.ConfigOptions[0].Options) != 2 || reloaded.ConfigOptions[0].Value != "gpt-5" {
		t.Fatalf("expected persisted ConfigOptions immediately after reload, got %+v", reloaded.ConfigOptions)
	}
	spawner2.mu.Lock()
	spawnCountBefore := len(spawner2.spawned)
	spawner2.mu.Unlock()
	if spawnCountBefore != 0 {
		t.Fatalf("expected 0 spawns on GetSession after reload, got %d", spawnCountBefore)
	}

	// SetConfigOption on detached/reloaded session must auto-reattach and switch model.
	updated, err := mgr2.SetConfigOption(ctx, "demo", sess.ID, ConfigUpdateRequest{
		ConfigID: "model",
		Value:    "claude-sonnet",
	})
	if err != nil {
		t.Fatalf("SetConfigOption on reloaded session: %v", err)
	}
	if updated.Model != "claude-sonnet" {
		t.Fatalf("expected updated model claude-sonnet, got %q", updated.Model)
	}
	spawner2.mu.Lock()
	spawnCountAfter := len(spawner2.spawned)
	spawner2.mu.Unlock()
	if spawnCountAfter != 1 {
		t.Fatalf("expected SetConfigOption to auto-reattach once, got %d spawns", spawnCountAfter)
	}

	// Reload a third time to verify updated configOptions were persisted.
	mgr2.CloseAll()

	mgr3, err := NewManager(ManagerOptions{BaseDir: baseDir, Spawner: spawner2, IdleTimeout: -1})
	if err != nil {
		t.Fatalf("NewManager 3: %v", err)
	}
	defer mgr3.CloseAll()

	reloaded2, err := mgr3.GetSession("demo", sess.ID, 0)
	if err != nil {
		t.Fatalf("GetSession 3: %v", err)
	}
	if reloaded2.Model != "claude-sonnet" || len(reloaded2.ConfigOptions) != 2 || reloaded2.ConfigOptions[0].ID != "model" || reloaded2.ConfigOptions[0].Value != "claude-sonnet" {
		t.Fatalf("expected persisted updated model claude-sonnet, got model=%q opts=%+v", reloaded2.Model, reloaded2.ConfigOptions)
	}

	// Purging the session must delete the .config.json file as well.
	if err := mgr3.ArchiveSession(ctx, "demo", sess.ID, true); err != nil {
		t.Fatalf("ArchiveSession purge: %v", err)
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("expected config options file %s to be deleted on purge, stat err=%v", cfgPath, err)
	}
}

func TestManagerSetConfigOptionFallbackToSetModelAndSetMode(t *testing.T) {
	spawner := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{
				nativeID:              "nat-fallback-cfg",
				rejectSetConfigOption: true,
				sessionNewResult: map[string]any{
					"sessionId": "nat-fallback-cfg",
					"models": map[string]any{
						"currentModelId": "openrouter/gpt-5",
						"availableModels": []any{
							map[string]any{"modelId": "openrouter/gpt-5", "name": "GPT-5"},
							map[string]any{"modelId": "openrouter/claude-3.7", "name": "Claude 3.7"},
						},
					},
					"modes": map[string]any{
						"currentModeId": "code",
						"availableModes": []any{
							map[string]any{"id": "code", "name": "Code"},
							map[string]any{"id": "plan", "name": "Plan"},
						},
					},
				},
			})
		},
	}

	mgr, err := NewManager(ManagerOptions{BaseDir: t.TempDir(), Spawner: spawner, IdleTimeout: -1})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	ctx := context.Background()
	sess, err := mgr.LaunchSession(ctx, "demo", LaunchRequest{Agent: "opencode"})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}

	updatedModel, err := mgr.SetConfigOption(ctx, "demo", sess.ID, ConfigUpdateRequest{
		ConfigID: "model",
		Value:    "openrouter/claude-3.7",
	})
	if err != nil {
		t.Fatalf("SetConfigOption model fallback: %v", err)
	}
	if updatedModel.Model != "openrouter/claude-3.7" {
		t.Fatalf("expected model openrouter/claude-3.7, got %q", updatedModel.Model)
	}
	if len(updatedModel.ConfigOptions) != 2 || updatedModel.ConfigOptions[0].Value != "openrouter/claude-3.7" || len(updatedModel.ConfigOptions[0].Options) != 2 {
		t.Fatalf("expected in-place model ConfigOption update preserving choices, got %+v", updatedModel.ConfigOptions)
	}

	updatedMode, err := mgr.SetConfigOption(ctx, "demo", sess.ID, ConfigUpdateRequest{
		ConfigID: "mode",
		Value:    "plan",
	})
	if err != nil {
		t.Fatalf("SetConfigOption mode fallback: %v", err)
	}
	if updatedMode.Mode != "plan" {
		t.Fatalf("expected mode plan, got %q", updatedMode.Mode)
	}
	if len(updatedMode.ConfigOptions) != 2 || updatedMode.ConfigOptions[1].Value != "plan" || len(updatedMode.ConfigOptions[1].Options) != 3 {
		t.Fatalf("expected in-place mode ConfigOption update preserving native + bypass choices, got %+v", updatedMode.ConfigOptions)
	}

	spawner.mu.Lock()
	proc := spawner.spawned[0]
	spawner.mu.Unlock()

	proc.mu.Lock()
	defer proc.mu.Unlock()
	if len(proc.setModelCalls) != 1 || proc.setModelCalls[0] != "openrouter/claude-3.7" {
		t.Fatalf("expected session/set_model fallback call, got %+v", proc.setModelCalls)
	}
	if len(proc.setModeCalls) != 1 || proc.setModeCalls[0] != "plan" {
		t.Fatalf("expected session/set_mode fallback call, got %+v", proc.setModeCalls)
	}
}

func TestManagerLaunchSessionAppliesModelBeforePrompt(t *testing.T) {
	spawner := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{
				nativeID: "nat-launch-model",
				sessionNewResult: map[string]any{
					"sessionId": "nat-launch-model",
					"configOptions": []map[string]any{
						{
							"id":           "llm_model",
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
		},
	}

	mgr, err := NewManager(ManagerOptions{BaseDir: t.TempDir(), Spawner: spawner, IdleTimeout: -1})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	ctx := context.Background()
	sess, err := mgr.LaunchSession(ctx, "demo", LaunchRequest{
		Agent:  "opencode",
		Model:  "claude-sonnet",
		Prompt: "Explain main.go",
	})
	if err != nil {
		t.Fatalf("LaunchSession with Model+Prompt: %v", err)
	}
	if sess.Model != "claude-sonnet" {
		t.Fatalf("expected launched session model claude-sonnet, got %q", sess.Model)
	}

	waitUntil(t, 3*time.Second, "turn complete", func() bool {
		d, _ := mgr.GetSession("demo", sess.ID, 0)
		return d != nil && d.Status == StatusIdle && d.Metrics.Turns == 1
	})

	spawner.mu.Lock()
	proc := spawner.spawned[0]
	spawner.mu.Unlock()

	proc.mu.Lock()
	methods := append([]string(nil), proc.calledMethods...)
	setCfgCalls := append([]map[string]any(nil), proc.setConfigCalls...)
	proc.mu.Unlock()

	if len(methods) < 2 || methods[0] != "session/set_config_option" || methods[1] != "session/prompt" {
		t.Fatalf("expected session/set_config_option before session/prompt, got %+v", methods)
	}
	if len(setCfgCalls) != 1 || firstString(setCfgCalls[0], "configId") != "llm_model" || firstString(setCfgCalls[0], "value") != "claude-sonnet" {
		t.Fatalf("expected configId=llm_model value=claude-sonnet, got %+v", setCfgCalls)
	}

	turns, err := mgr.store.SessionTurnMetrics(sess.ID)
	if err != nil || len(turns) != 1 || turns[0].Model != "claude-sonnet" {
		t.Fatalf("expected turn metrics to record claude-sonnet, got %+v (err=%v)", turns, err)
	}
}

func TestManagerBypassPermissionsModeToggleAndPersistence(t *testing.T) {
	baseDir := t.TempDir()
	modeRes := map[string]any{
		"sessionId": "nat-agy-bypass",
		"configOptions": []map[string]any{
			{
				"id":           "mode",
				"name":         "Mode",
				"category":     "mode",
				"currentValue": "default",
				"options": []map[string]any{
					{"value": "default", "name": "Default"},
					{"value": "accept-edits", "name": "Accept edits"},
					{"value": "plan", "name": "Plan"},
				},
			},
		},
	}

	spawner := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{
				nativeID:         "nat-agy-bypass",
				requirePerm:      true,
				sessionNewResult: modeRes,
			})
		},
	}

	mgr, err := NewManager(ManagerOptions{BaseDir: baseDir, Spawner: spawner, IdleTimeout: -1})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	sess, err := mgr.LaunchSession(context.Background(), "demo", LaunchRequest{
		Agent: "agy",
	})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}

	// Verify Mode config option exposes Skip permissions alongside native modes.
	var modeOpt *ConfigOption
	for i := range sess.ConfigOptions {
		if sess.ConfigOptions[i].ID == "mode" {
			modeOpt = &sess.ConfigOptions[i]
			break
		}
	}
	if modeOpt == nil {
		t.Fatalf("expected mode ConfigOption in %+v", sess.ConfigOptions)
	}
	foundBypass := false
	for _, ch := range modeOpt.Options {
		if ch.Value == ModeBypassPermissions {
			foundBypass = true
			break
		}
	}
	if !foundBypass {
		t.Fatalf("expected %q choice in mode options: %+v", ModeBypassPermissions, modeOpt.Options)
	}

	// Start a prompt that pauses on a permission request, then switch mode to
	// dangerously-skip-permissions and confirm it unblocks automatically without
	// sending an invalid ACP mode value.
	if err := mgr.SendPrompt(context.Background(), "demo", sess.ID, PromptRequest{Prompt: "edit file"}); err != nil {
		t.Fatalf("SendPrompt: %v", err)
	}
	waitUntil(t, 3*time.Second, "waiting_approval", func() bool {
		d, _ := mgr.GetSession("demo", sess.ID, 0)
		return d != nil && d.Status == StatusWaitingApproval && len(d.PendingPermissions) == 1
	})

	updated, err := mgr.SetConfigOption(context.Background(), "demo", sess.ID, ConfigUpdateRequest{
		ConfigID: "mode",
		Value:    ModeBypassPermissions,
	})
	if err != nil {
		t.Fatalf("SetConfigOption bypass: %v", err)
	}
	if !updated.AutoApprove || updated.Mode != ModeBypassPermissions {
		t.Fatalf("expected AutoApprove=true and Mode=%q, got autoApprove=%v mode=%q", ModeBypassPermissions, updated.AutoApprove, updated.Mode)
	}

	waitUntil(t, 3*time.Second, "turn finishes after auto-approve", func() bool {
		d, _ := mgr.GetSession("demo", sess.ID, 0)
		return d != nil && d.Status == StatusIdle && d.Metrics.Turns == 1
	})

	spawner.mu.Lock()
	firstProc := spawner.spawned[0]
	spawner.mu.Unlock()
	firstProc.mu.Lock()
	for _, call := range firstProc.setConfigCalls {
		if firstString(call, "value") == ModeBypassPermissions {
			firstProc.mu.Unlock()
			t.Fatalf("must not forward host-managed %q to ACP set_config_option", ModeBypassPermissions)
		}
	}
	firstProc.mu.Unlock()

	// Reload manager and verify AutoApprove + Mode persist, and switching back to
	// default disables AutoApprove and spawns agy without --dangerously-skip-permissions.
	mgr.CloseAll()

	var (
		argsMu    sync.Mutex
		spawnArgs [][]string
	)
	spawner2 := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			argsMu.Lock()
			spawnArgs = append(spawnArgs, append([]string(nil), argv...))
			argsMu.Unlock()
			return newFakeACPProcess(fakeServerOpts{
				nativeID:         "nat-agy-bypass",
				sessionNewResult: modeRes,
			})
		},
	}
	mgr2, err := NewManager(ManagerOptions{BaseDir: baseDir, Spawner: spawner2, IdleTimeout: -1})
	if err != nil {
		t.Fatalf("NewManager reload: %v", err)
	}
	defer mgr2.CloseAll()

	reloaded, err := mgr2.GetSession("demo", sess.ID, 0)
	if err != nil {
		t.Fatalf("GetSession reloaded: %v", err)
	}
	if !reloaded.AutoApprove || reloaded.Mode != ModeBypassPermissions {
		t.Fatalf("expected persisted AutoApprove=true Mode=%q, got autoApprove=%v mode=%q", ModeBypassPermissions, reloaded.AutoApprove, reloaded.Mode)
	}

	restored, err := mgr2.SetConfigOption(context.Background(), "demo", sess.ID, ConfigUpdateRequest{
		ConfigID: "mode",
		Value:    "default",
	})
	if err != nil {
		t.Fatalf("SetConfigOption default: %v", err)
	}
	if restored.AutoApprove || restored.Mode != "default" {
		t.Fatalf("expected AutoApprove=false Mode=default, got autoApprove=%v mode=%q", restored.AutoApprove, restored.Mode)
	}
	argsMu.Lock()
	defer argsMu.Unlock()
	if len(spawnArgs) != 1 {
		t.Fatalf("expected 1 spawn on reload reattach, got %d", len(spawnArgs))
	}
	for _, arg := range spawnArgs[0] {
		if arg == "--dangerously-skip-permissions" {
			t.Fatalf("expected agy spawn without --dangerously-skip-permissions after disabling bypass, got %v", spawnArgs[0])
		}
	}
}

func TestManagerLaunchSessionCleansUpOnModelRejection(t *testing.T) {
	baseDir := t.TempDir()
	spawner := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{
				nativeID:              "nat-reject-model",
				rejectSetConfigOption: true,
				rejectSetModel:        true,
			})
		},
	}

	mgr, err := NewManager(ManagerOptions{
		BaseDir:         baseDir,
		Spawner:         spawner,
		MaxPerWorkspace: 1,
		MaxGlobal:       1,
		IdleTimeout:     -1,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	_, err = mgr.LaunchSession(context.Background(), "demo", LaunchRequest{
		Agent: "opencode",
		Model: "bad-model-id",
	})
	if err == nil {
		t.Fatalf("expected LaunchSession to fail when model is rejected")
	}

	// Verify no leaked session in memory or on disk, and spawn slot was released.
	sessions, _, err := mgr.ListSessions(ListSessionsFilter{Workspace: "demo", IncludeArchived: true})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 0 {
		t.Fatalf("expected 0 registered sessions after rejected launch model, got %d", len(sessions))
	}
	persisted, err := mgr.store.ListAllSessions()
	if err != nil {
		t.Fatalf("store.ListAllSessions: %v", err)
	}
	if len(persisted) != 0 {
		t.Fatalf("expected 0 persisted sessions after rejected launch model, got %d", len(persisted))
	}
	spawner.mu.Lock()
	proc := spawner.spawned[0]
	spawner.mu.Unlock()
	select {
	case <-proc.done:
	case <-time.After(2 * time.Second):
		t.Fatalf("expected spawned child process to be stopped on launch model failure")
	}

	// Subsequent launch without bad model must succeed (proving capacity slot was freed).
	okSpawner := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{nativeID: "nat-ok"})
		},
	}
	mgr.spawner = okSpawner
	if _, err := mgr.LaunchSession(context.Background(), "demo", LaunchRequest{Agent: "opencode"}); err != nil {
		t.Fatalf("expected retry LaunchSession to succeed after cleanup, got %v", err)
	}
}

func TestManagerPartialReattachPreservesCachedModelChoicesAndClearsIdleModelError(t *testing.T) {
	baseDir := t.TempDir()
	spawner1 := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{
				nativeID: "nat-partial-reattach",
				sessionNewResult: map[string]any{
					"sessionId": "nat-partial-reattach",
					"models": map[string]any{
						"currentModelId": "MODEL_PLACEHOLDER_M532",
						"availableModels": []map[string]any{
							{"modelId": "gemini-4-neon", "name": "Gemini Neon"},
							{"modelId": "gemini-4-carbon", "name": "Gemini Carbon"},
						},
					},
					"modes": map[string]any{
						"currentModeId": "default",
						"availableModes": []map[string]any{
							{"id": "default", "name": "Default"},
							{"id": "plan", "name": "Plan"},
						},
					},
				},
			})
		},
	}

	mgr1, err := NewManager(ManagerOptions{BaseDir: baseDir, Spawner: spawner1, IdleTimeout: -1})
	if err != nil {
		t.Fatalf("NewManager 1: %v", err)
	}

	ctx := context.Background()
	sess, err := mgr1.LaunchSession(ctx, "demo", LaunchRequest{Agent: "agy"})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}

	// Simulate an idle session carrying an unknown-model prompt error + reload into mgr2
	// whose session/load only returns modes.availableModes + models.currentModelId (no availableModels).
	rt, err := mgr1.lookupSession("demo", sess.ID)
	if err != nil {
		t.Fatalf("lookupSession: %v", err)
	}
	rt.mu.Lock()
	rt.summary.Status = StatusIdle
	rt.summary.LastError = "failed to construct executor: unknown model key MODEL_PLACEHOLDER_M532: model not found"
	_ = mgr1.store.UpsertSession(cloneSummary(rt.summary))
	rt.mu.Unlock()
	mgr1.CloseAll()

	spawner2 := &fakeSpawner{
		factory: func(workspace, workdir string, argv []string) *fakeACPProcess {
			return newFakeACPProcess(fakeServerOpts{
				nativeID: "nat-partial-reattach",
				sessionLoadResult: map[string]any{
					"sessionId": "nat-partial-reattach",
					"models": map[string]any{
						"currentModelId": "MODEL_PLACEHOLDER_M532",
					},
					"modes": map[string]any{
						"currentModeId": "default",
						"availableModes": []map[string]any{
							{"id": "default", "name": "Default"},
							{"id": "plan", "name": "Plan"},
						},
					},
				},
			})
		},
	}

	mgr2, err := NewManager(ManagerOptions{BaseDir: baseDir, Spawner: spawner2, IdleTimeout: -1})
	if err != nil {
		t.Fatalf("NewManager 2: %v", err)
	}
	defer mgr2.CloseAll()

	evCh, unsub, err := mgr2.SubscribeSession("demo", sess.ID, 0)
	if err != nil {
		t.Fatalf("SubscribeSession: %v", err)
	}
	defer unsub()

	updated, err := mgr2.SetConfigOption(ctx, "demo", sess.ID, ConfigUpdateRequest{
		ConfigID: "model",
		Value:    "gemini-4-neon",
	})
	if err != nil {
		t.Fatalf("SetConfigOption: %v", err)
	}

	// Cached model choices must survive the mode-only session/load reattach.
	var modelOpt *ConfigOption
	for i := range updated.ConfigOptions {
		if updated.ConfigOptions[i].ID == "model" {
			modelOpt = &updated.ConfigOptions[i]
			break
		}
	}
	if modelOpt == nil || len(modelOpt.Options) != 2 {
		t.Fatalf("expected cached model choices to survive partial reattach, got %+v", updated.ConfigOptions)
	}
	// Unknown-model LastError on idle session must be cleared AND emitted in config.updated for paired clients.
	if updated.LastError != "" {
		t.Fatalf("expected unknown-model LastError to be cleared on idle session, got %q", updated.LastError)
	}
	sawClearEvent := false
	drainDeadline := time.After(500 * time.Millisecond)
drainLoop:
	for {
		select {
		case ev := <-evCh:
			if ev.Type == EventConfigUpdated {
				if val, exists := ev.Data["lastError"]; exists && val == "" {
					sawClearEvent = true
					break drainLoop
				}
			}
		case <-drainDeadline:
			break drainLoop
		}
	}
	if !sawClearEvent {
		t.Fatalf("expected config.updated SSE event to include explicit lastError reset for paired clients")
	}

	// Emit current_mode_update and verify config.updated includes updated options for live selector sync.
	spawner2.mu.Lock()
	proc2 := spawner2.spawned[0]
	spawner2.mu.Unlock()
	proc2.send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": "nat-partial-reattach",
			"update": map[string]any{
				"sessionUpdate": "current_mode_update",
				"currentModeId": "plan",
			},
		},
	})

	sawModeOptions := false
	modeDeadline := time.After(2 * time.Second)
modeLoop:
	for {
		select {
		case ev := <-evCh:
			if ev.Type == EventConfigUpdated && ev.Data["mode"] == "plan" {
				if optsRaw, ok := ev.Data["options"]; ok && optsRaw != nil {
					sawModeOptions = true
					break modeLoop
				}
			}
		case <-modeDeadline:
			break modeLoop
		}
	}
	if !sawModeOptions {
		t.Fatalf("expected current_mode_update config.updated event to include options slice")
	}
}
