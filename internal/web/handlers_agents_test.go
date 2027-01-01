package web

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"dotdev/internal/agent"
	"dotdev/internal/openshell"
	"dotdev/internal/state"
)

type webFakeACPProcess struct {
	c2sR *io.PipeReader
	c2sW *io.PipeWriter
	s2cR *io.PipeReader
	s2cW *io.PipeWriter
	errR *io.PipeReader
	errW *io.PipeWriter

	writeMu sync.Mutex
	done    chan struct{}
	once    sync.Once

	opts webFakeACPOpts

	mu             sync.Mutex
	promptCount    int
	steeredTexts   []string
	killed         bool
	cancelReceived chan struct{}
	permReplyCh    chan map[string]any
	elicitReplyCh  chan map[string]any
}

type webFakeACPOpts struct {
	nativeID         string
	supportsSteering bool
	requirePerm      bool
	requireElicit    bool
	blockUntilCancel bool
	listSessions     []map[string]any
	listErrMsg       string
	onKill           func()
}

func newWebFakeACPProcess(opts webFakeACPOpts) *webFakeACPProcess {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	errR, errW := io.Pipe()
	if opts.nativeID == "" {
		opts.nativeID = "native-web-001"
	}
	p := &webFakeACPProcess{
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

func (p *webFakeACPProcess) Stdin() io.WriteCloser { return p.c2sW }
func (p *webFakeACPProcess) Stdout() io.Reader     { return p.s2cR }
func (p *webFakeACPProcess) Stderr() io.Reader     { return p.errR }
func (p *webFakeACPProcess) Wait() error {
	<-p.done
	return nil
}

func (p *webFakeACPProcess) Kill() error {
	p.once.Do(func() {
		p.mu.Lock()
		p.killed = true
		p.mu.Unlock()
		if p.opts.onKill != nil {
			p.opts.onKill()
		}
		_ = p.c2sW.Close()
		_ = p.c2sR.Close()
		_ = p.s2cW.Close()
		_ = p.errW.Close()
	})
	return nil
}

func (p *webFakeACPProcess) wasKilled() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.killed
}

func (p *webFakeACPProcess) send(v any) {
	b, _ := json.Marshal(v)
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_, _ = p.s2cW.Write(append(b, '\n'))
}

func (p *webFakeACPProcess) serve() {
	defer close(p.done)
	defer p.s2cW.Close()
	defer p.errW.Close()

	var wg sync.WaitGroup
	defer wg.Wait()

	scanner := bufio.NewScanner(p.c2sR)
	scanner.Buffer(make([]byte, 64*1024), agent.MaxScannerBufferBytes)
	for scanner.Scan() {
		var msg map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			continue
		}
		method, _ := msg["method"].(string)
		if method == "" {
			if idStr, _ := msg["id"].(string); strings.HasPrefix(idStr, "perm-") {
				p.permReplyCh <- msg
			} else if idStr, _ := msg["id"].(string); strings.HasPrefix(idStr, "elicit-") {
				p.elicitReplyCh <- msg
			}
			continue
		}

		switch method {
		case "initialize":
			caps := map[string]any{"loadSession": true}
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

		case "session/list":
			if p.opts.listErrMsg != "" {
				p.send(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg["id"],
					"error": map[string]any{
						"code":    -32000,
						"message": p.opts.listErrMsg,
					},
				})
				continue
			}
			sessions := p.opts.listSessions
			if sessions == nil {
				sessions = []map[string]any{}
			}
			p.send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg["id"],
				"result": map[string]any{
					"sessions": sessions,
				},
			})

		case "session/new", "session/load":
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

		case "session/set_config_option":
			params, _ := msg["params"].(map[string]any)
			val, _ := params["value"].(string)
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
			if params, ok := msg["params"].(map[string]any); ok {
				if arr, ok := params["prompt"].([]any); ok && len(arr) > 0 {
					if first, ok := arr[0].(map[string]any); ok {
						if txt, ok := first["text"].(string); ok {
							p.mu.Lock()
							p.steeredTexts = append(p.steeredTexts, txt)
							p.mu.Unlock()
						}
					}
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

func (p *webFakeACPProcess) handlePrompt(reqID any) {
	p.mu.Lock()
	p.promptCount++
	turnNum := p.promptCount
	p.mu.Unlock()

	p.send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": p.opts.nativeID,
			"update": map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    fmt.Sprintf("tc-%d", turnNum),
				"kind":          "execute",
				"title":         "Run tests",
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
					{"optionId": "opt-allow-once", "name": "Allow once", "kind": "allow_once"},
					{"optionId": "opt-deny", "name": "Deny", "kind": "reject_once"},
				},
			},
		})
		select {
		case <-p.permReplyCh:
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
				"sessionId": p.opts.nativeID,
				"message":   "Choose target environment",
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
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": fmt.Sprintf("Done turn %d", turnNum)},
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
				"toolCallId":    fmt.Sprintf("tc-%d", turnNum),
				"status":        "completed",
				"exitCode":      0,
				"rawOutput":     "PASS",
			},
		},
	})
	p.send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": p.opts.nativeID,
			"update": map[string]any{
				"sessionUpdate": "usage_update",
				"used":          2048,
				"size":          128000,
				"usage": map[string]any{
					"inputTokens":  120 * turnNum,
					"outputTokens": 45 * turnNum,
				},
				"cost": map[string]any{
					"amount":   0.02 * float64(turnNum),
					"currency": "USD",
				},
			},
		},
	})
	p.send(map[string]any{
		"jsonrpc": "2.0",
		"id":      reqID,
		"result":  map[string]any{"stopReason": "end_turn"},
	})
}

type webFakeSpawner struct {
	mu      sync.Mutex
	optsFn  func(workspace string, argv []string) webFakeACPOpts
	spawned map[string][]*webFakeACPProcess
}

func newWebFakeSpawner(optsFn func(workspace string, argv []string) webFakeACPOpts) *webFakeSpawner {
	return &webFakeSpawner{
		optsFn:  optsFn,
		spawned: make(map[string][]*webFakeACPProcess),
	}
}

func (s *webFakeSpawner) Spawn(_ context.Context, workspace, _ string, argv []string) (agent.Process, error) {
	var opts webFakeACPOpts
	if s.optsFn != nil {
		opts = s.optsFn(workspace, argv)
	}
	p := newWebFakeACPProcess(opts)
	s.mu.Lock()
	s.spawned[workspace] = append(s.spawned[workspace], p)
	s.mu.Unlock()
	return p, nil
}

func (s *webFakeSpawner) processesFor(workspace string) []*webFakeACPProcess {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]*webFakeACPProcess, len(s.spawned[workspace]))
	copy(cp, s.spawned[workspace])
	return cp
}

type testSSEFrame struct {
	ID    string
	Event string
	Data  string
	Ping  bool
}

func readSSEFrames(r io.Reader) <-chan testSSEFrame {
	ch := make(chan testSSEFrame, 64)
	go func() {
		defer close(ch)
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 64*1024), 512*1024)
		var cur testSSEFrame
		var dataLines []string
		flush := func() {
			if len(dataLines) > 0 {
				cur.Data = strings.Join(dataLines, "\n")
				ch <- cur
			}
			cur = testSSEFrame{}
			dataLines = nil
		}
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				flush()
				continue
			}
			if strings.HasPrefix(line, ":") {
				if strings.Contains(line, "ping") {
					ch <- testSSEFrame{Ping: true}
				}
				continue
			}
			if strings.HasPrefix(line, "id:") {
				cur.ID = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
			} else if strings.HasPrefix(line, "event:") {
				cur.Event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				val := strings.TrimPrefix(line, "data:")
				val = strings.TrimPrefix(val, " ")
				dataLines = append(dataLines, val)
			}
		}
		flush()
	}()
	return ch
}

func newAgentTestServer(t *testing.T, spawner agent.ProcessSpawner, mgrMut func(*agent.ManagerOptions), srvMut func(*Options)) (*Server, *agent.Manager, *http.Cookie) {
	t.Helper()

	mgrOpts := agent.ManagerOptions{
		BaseDir: t.TempDir(),
		Spawner: spawner,
		DiffRunner: func(_ context.Context, workspace, workdir string) (*agent.DiffResponse, error) {
			return &agent.DiffResponse{
				Workdir:      workdir,
				Status:       " M main.go\n",
				Diff:         "diff --git a/main.go b/main.go\n+fmt.Println(\"ok\")\n",
				Truncated:    false,
				FilesChanged: 1,
				LinesAdded:   1,
				LinesRemoved: 0,
			}, nil
		},
		IdleTimeout: -1,
	}
	if mgrMut != nil {
		mgrMut(&mgrOpts)
	}
	mgr, err := agent.NewManager(mgrOpts)
	if err != nil {
		t.Fatalf("agent.NewManager: %v", err)
	}

	editors := true
	opts := Options{
		Service:          &mockService{},
		AgentManager:     mgr,
		LocalURL:         "http://localhost:7777",
		EditorsAvailable: &editors,
		SSEKeepalive:     25 * time.Millisecond,
		StaticFS: fstest.MapFS{
			"index.html": {Data: []byte("<!doctype html><html><body>SPA</body></html>")},
		},
	}
	if srvMut != nil {
		srvMut(&opts)
	}
	srv, err := NewServer(opts)
	if err != nil {
		mgr.CloseAll()
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(srv.Close)

	cookie, _, err := srv.Auth().IssueSessionCookie("local", "macOS · Chrome", "")
	if err != nil {
		t.Fatalf("IssueSessionCookie: %v", err)
	}
	return srv, mgr, cookie
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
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

func TestAgentRESTLifecyclePermissionsElicitationsConfigDiffAndMetrics(t *testing.T) {
	t.Parallel()

	spawner := newWebFakeSpawner(func(_ string, _ []string) webFakeACPOpts {
		return webFakeACPOpts{
			nativeID:         "native-e2e-1",
			supportsSteering: true,
			requirePerm:      true,
			requireElicit:    true,
		}
	})
	srv, _, cookie := newAgentTestServer(t, spawner, nil, nil)
	csrf := map[string]string{"X-Dotdev-CSRF": "1"}

	// Empty session list returns [] (never null) and pendingAttentionCount: 0.
	rec := doReq(srv, http.MethodGet, "/api/agents/sessions", "", cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/agents/sessions = %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"sessions":[]`) {
		t.Fatalf("expected non-null empty sessions array, got %s", rec.Body.String())
	}

	// Launch session -> 201 Created.
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/agents/sessions",
		`{"agent":"opencode","title":"Fix bug","workdir":"/workspace/projects/app"}`, cookie, csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST launch = %d body=%s", rec.Code, rec.Body.String())
	}
	var launched agent.SessionDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &launched); err != nil {
		t.Fatalf("unmarshal launched: %v", err)
	}
	if launched.ID == "" || launched.Workspace != "demo" || launched.Agent != agent.AgentOpenCode || launched.Status != agent.StatusIdle {
		t.Fatalf("unexpected launched session: %+v", launched)
	}
	if !launched.SupportsSteering {
		t.Fatalf("expected supportsSteering=true")
	}

	// Update config option -> 200 OK with updated SessionDetail.
	rec = doReq(srv, http.MethodPatch, "/api/workspaces/demo/agents/sessions/"+launched.ID+"/config",
		`{"configId":"model","value":"claude-sonnet"}`, cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH config = %d body=%s", rec.Code, rec.Body.String())
	}
	var configured agent.SessionDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &configured); err != nil {
		t.Fatalf("unmarshal configured: %v", err)
	}
	if configured.Model != "claude-sonnet" {
		t.Fatalf("expected model=claude-sonnet, got %q", configured.Model)
	}

	// Send prompt -> 200 OK with status="ok" and turnId.
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/agents/sessions/"+launched.ID+"/prompt",
		`{"prompt":"Run the test suite"}`, cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST prompt = %d body=%s", rec.Code, rec.Body.String())
	}
	var promptResp AgentPromptResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &promptResp); err != nil {
		t.Fatalf("unmarshal promptResp: %v", err)
	}
	if promptResp.Status != "ok" || promptResp.TurnID != "turn-0001" {
		t.Fatalf("unexpected promptResp: %+v", promptResp)
	}

	// Send mid-turn steer message while turn is active.
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/agents/sessions/"+launched.ID+"/prompt",
		`{"prompt":"Also check race detector","steer":true}`, cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST steer prompt = %d body=%s", rec.Code, rec.Body.String())
	}

	// Wait for pending permission request.
	var permReqID string
	waitForCondition(t, 3*time.Second, "pending permission", func() bool {
		r := doReq(srv, http.MethodGet, "/api/workspaces/demo/agents/sessions/"+launched.ID, "", cookie, nil)
		if r.Code != http.StatusOK {
			return false
		}
		var d agent.SessionDetail
		if json.Unmarshal(r.Body.Bytes(), &d) != nil {
			return false
		}
		if d.Status == agent.StatusWaitingApproval && len(d.PendingPermissions) == 1 {
			permReqID = d.PendingPermissions[0].RequestID
			return true
		}
		return false
	})

	// List sessions shows pendingAttentionCount == 1.
	rec = doReq(srv, http.MethodGet, "/api/agents/sessions?workspace=demo&agent=opencode&status=waiting_approval", "", cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET filtered sessions = %d body=%s", rec.Code, rec.Body.String())
	}
	var listResp AgentSessionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal listResp: %v", err)
	}
	if len(listResp.Sessions) != 1 || listResp.PendingAttentionCount != 1 {
		t.Fatalf("expected 1 waiting session and pendingAttentionCount=1, got %+v", listResp)
	}

	// Resolve permission.
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/agents/sessions/"+launched.ID+"/permissions/"+permReqID,
		`{"decision":"allow_once"}`, cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST resolve permission = %d body=%s", rec.Code, rec.Body.String())
	}

	// Wait for pending elicitation request.
	var elicitReqID string
	waitForCondition(t, 3*time.Second, "pending elicitation", func() bool {
		r := doReq(srv, http.MethodGet, "/api/workspaces/demo/agents/sessions/"+launched.ID, "", cookie, nil)
		if r.Code != http.StatusOK {
			return false
		}
		var d agent.SessionDetail
		if json.Unmarshal(r.Body.Bytes(), &d) != nil {
			return false
		}
		if d.Status == agent.StatusWaitingInput && len(d.PendingElicitationList) == 1 {
			elicitReqID = d.PendingElicitationList[0].RequestID
			return true
		}
		return false
	})

	// Resolve elicitation.
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/agents/sessions/"+launched.ID+"/elicitations/"+elicitReqID,
		`{"action":"accept","content":{"env":"staging"}}`, cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST resolve elicitation = %d body=%s", rec.Code, rec.Body.String())
	}

	// Wait for turn to finish (idle) with recorded metrics.
	var completed agent.SessionDetail
	waitForCondition(t, 3*time.Second, "session idle with metrics", func() bool {
		r := doReq(srv, http.MethodGet, "/api/workspaces/demo/agents/sessions/"+launched.ID, "", cookie, nil)
		if r.Code != http.StatusOK {
			return false
		}
		if json.Unmarshal(r.Body.Bytes(), &completed) != nil {
			return false
		}
		return completed.Status == agent.StatusIdle && completed.Metrics.Turns == 1
	})

	// GET session with ?afterSeq filters earlier events.
	if len(completed.Events) < 3 {
		t.Fatalf("expected >= 3 events, got %d", len(completed.Events))
	}
	cutoff := completed.Events[len(completed.Events)-2].Seq
	rec = doReq(srv, http.MethodGet, fmt.Sprintf("/api/workspaces/demo/agents/sessions/%s?afterSeq=%d", launched.ID, cutoff), "", cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET session afterSeq = %d body=%s", rec.Code, rec.Body.String())
	}
	var tail agent.SessionDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &tail); err != nil {
		t.Fatalf("unmarshal tail: %v", err)
	}
	if len(tail.Events) != 1 || tail.Events[0].Seq <= cutoff {
		t.Fatalf("expected 1 event with seq > %d, got %+v", cutoff, tail.Events)
	}

	// GET diff.
	rec = doReq(srv, http.MethodGet, "/api/workspaces/demo/agents/sessions/"+launched.ID+"/diff", "", cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET diff = %d body=%s", rec.Code, rec.Body.String())
	}
	var diffResp agent.DiffResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &diffResp); err != nil {
		t.Fatalf("unmarshal diffResp: %v", err)
	}
	if diffResp.FilesChanged != 1 || diffResp.LinesAdded != 1 || !strings.Contains(diffResp.Diff, "main.go") {
		t.Fatalf("unexpected diffResp: %+v", diffResp)
	}

	// GET metrics (days=7, days=all, workspace/agent filter).
	for _, query := range []string{"?days=7", "?days=30", "?days=0", "?days=all", "?workspace=demo&agent=opencode&days=7"} {
		rec = doReq(srv, http.MethodGet, "/api/agents/metrics"+query, "", cookie, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/agents/metrics%s = %d body=%s", query, rec.Code, rec.Body.String())
		}
		var m agent.MetricsSummary
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("unmarshal metrics: %v", err)
		}
		if m.TotalSessions != 1 || m.TotalTurns != 1 || m.InputTokens != 120 || m.OutputTokens != 45 || !m.CostReported {
			t.Fatalf("unexpected metrics for %s: %+v", query, m)
		}
	}

	// Archive session (DELETE ?purge=false).
	rec = doReq(srv, http.MethodDelete, "/api/workspaces/demo/agents/sessions/"+launched.ID, "", cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE archive = %d body=%s", rec.Code, rec.Body.String())
	}

	// Fleet list hides archived by default, shows when archived=true.
	rec = doReq(srv, http.MethodGet, "/api/agents/sessions", "", cookie, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal listResp: %v", err)
	}
	if len(listResp.Sessions) != 0 {
		t.Fatalf("expected 0 active sessions after archive, got %d", len(listResp.Sessions))
	}
	rec = doReq(srv, http.MethodGet, "/api/agents/sessions?archived=true", "", cookie, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal archived listResp: %v", err)
	}
	if len(listResp.Sessions) != 1 || listResp.Sessions[0].Status != agent.StatusArchived {
		t.Fatalf("expected 1 archived session, got %+v", listResp)
	}

	// Per-workspace list includes archived sessions by default (active + history view).
	rec = doReq(srv, http.MethodGet, "/api/workspaces/demo/agents/sessions", "", cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET workspace sessions = %d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal workspace sessions: %v", err)
	}
	if len(listResp.Sessions) != 1 {
		t.Fatalf("expected workspace sessions to include archived history, got %d", len(listResp.Sessions))
	}

	// Prompting an archived session returns 409 Conflict.
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/agents/sessions/"+launched.ID+"/prompt",
		`{"prompt":"hello"}`, cookie, csrf)
	if rec.Code != http.StatusConflict {
		t.Fatalf("POST prompt archived = %d, want 409 body=%s", rec.Code, rec.Body.String())
	}

	// Purge session (DELETE ?purge=true) removes it completely -> subsequent GET is 404.
	rec = doReq(srv, http.MethodDelete, "/api/workspaces/demo/agents/sessions/"+launched.ID+"?purge=true", "", cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE purge = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, http.MethodGet, "/api/workspaces/demo/agents/sessions/"+launched.ID, "", cookie, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET purged session = %d, want 404 body=%s", rec.Code, rec.Body.String())
	}
}

func TestAgentCancelTurnAndBaseCtxSurvival(t *testing.T) {
	t.Parallel()

	spawner := newWebFakeSpawner(func(_ string, _ []string) webFakeACPOpts {
		return webFakeACPOpts{
			nativeID:         "native-cancel-1",
			blockUntilCancel: true,
		}
	})
	srv, _, cookie := newAgentTestServer(t, spawner, nil, nil)
	csrf := map[string]string{"X-Dotdev-CSRF": "1"}

	// Launch with a request context that we cancel immediately after response;
	// because LaunchSession uses s.baseCtx, the agent process must stay alive!
	reqCtx, cancelReq := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/api/workspaces/demo/agents/sessions",
		strings.NewReader(`{"agent":"agy","title":"Long turn"}`)).WithContext(reqCtx)
	req.Host = "localhost:7777"
	req.AddCookie(cookie)
	req.Header.Set("X-Dotdev-CSRF", "1")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	cancelReq()

	if rec.Code != http.StatusCreated {
		t.Fatalf("POST launch = %d body=%s", rec.Code, rec.Body.String())
	}
	var launched agent.SessionDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &launched); err != nil {
		t.Fatalf("unmarshal launched: %v", err)
	}

	// Start a blocking turn.
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/agents/sessions/"+launched.ID+"/prompt",
		`{"prompt":"do long work"}`, cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST prompt = %d body=%s", rec.Code, rec.Body.String())
	}

	waitForCondition(t, 2*time.Second, "session working", func() bool {
		r := doReq(srv, http.MethodGet, "/api/workspaces/demo/agents/sessions/"+launched.ID, "", cookie, nil)
		var d agent.SessionDetail
		return r.Code == http.StatusOK && json.Unmarshal(r.Body.Bytes(), &d) == nil && d.Status == agent.StatusWorking
	})

	// Cancel turn via POST /cancel.
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/agents/sessions/"+launched.ID+"/cancel", "", cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST cancel = %d body=%s", rec.Code, rec.Body.String())
	}

	waitForCondition(t, 2*time.Second, "session idle after cancel", func() bool {
		r := doReq(srv, http.MethodGet, "/api/workspaces/demo/agents/sessions/"+launched.ID, "", cookie, nil)
		var d agent.SessionDetail
		return r.Code == http.StatusOK && json.Unmarshal(r.Body.Bytes(), &d) == nil && d.Status == agent.StatusIdle
	})

	procs := spawner.processesFor("demo")
	if len(procs) != 1 || procs[0].wasKilled() {
		t.Fatalf("expected spawned process to remain alive across HTTP request cancellation and turn cancel")
	}
}

func TestAgentSecurityAuthCSRFReadOnlyAndErrorMapping(t *testing.T) {
	t.Parallel()

	spawner := newWebFakeSpawner(nil)
	srv, mgr, cookie := newAgentTestServer(t, spawner, func(o *agent.ManagerOptions) {
		o.MaxPerWorkspace = 1
		o.MaxGlobal = 2
	}, nil)
	csrf := map[string]string{"X-Dotdev-CSRF": "1"}

	// Create one live session via manager so we have a valid session ID.
	sess, err := mgr.LaunchSession(context.Background(), "demo", agent.LaunchRequest{Agent: "copilot"})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}

	// 1. Unauthenticated requests -> 401.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/agents/sessions", ""},
		{http.MethodGet, "/api/agents/metrics", ""},
		{http.MethodGet, "/api/agents/stream", ""},
		{http.MethodGet, "/api/workspaces/demo/agents/discover", ""},
		{http.MethodGet, "/api/workspaces/demo/agents/sessions", ""},
		{http.MethodGet, "/api/workspaces/demo/agents/sessions/" + sess.ID, ""},
		{http.MethodGet, "/api/workspaces/demo/agents/sessions/" + sess.ID + "/stream", ""},
		{http.MethodGet, "/api/workspaces/demo/agents/sessions/" + sess.ID + "/diff", ""},
		{http.MethodPost, "/api/workspaces/demo/agents/sessions", `{"agent":"opencode"}`},
		{http.MethodPost, "/api/workspaces/demo/agents/sessions/" + sess.ID + "/prompt", `{"prompt":"hi"}`},
		{http.MethodPatch, "/api/workspaces/demo/agents/sessions/" + sess.ID + "/config", `{"configId":"model","value":"gpt-5"}`},
		{http.MethodDelete, "/api/workspaces/demo/agents/sessions/" + sess.ID, ""},
	} {
		hdrs := map[string]string{}
		if tc.method != http.MethodGet {
			hdrs["X-Dotdev-CSRF"] = "1"
		}
		rec := doReq(srv, tc.method, tc.path, tc.body, nil, hdrs)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}

	// 2. Missing CSRF on mutating routes -> 403.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/workspaces/demo/agents/sessions", `{"agent":"opencode"}`},
		{http.MethodPost, "/api/workspaces/demo/agents/sessions/" + sess.ID + "/prompt", `{"prompt":"hi"}`},
		{http.MethodPost, "/api/workspaces/demo/agents/sessions/" + sess.ID + "/permissions/req1", `{"decision":"allow_once"}`},
		{http.MethodPost, "/api/workspaces/demo/agents/sessions/" + sess.ID + "/elicitations/req1", `{"action":"accept"}`},
		{http.MethodPost, "/api/workspaces/demo/agents/sessions/" + sess.ID + "/cancel", ""},
		{http.MethodPatch, "/api/workspaces/demo/agents/sessions/" + sess.ID + "/config", `{"configId":"model","value":"gpt-5"}`},
		{http.MethodDelete, "/api/workspaces/demo/agents/sessions/" + sess.ID, ""},
	} {
		rec := doReq(srv, tc.method, tc.path, tc.body, cookie, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("missing CSRF %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}

	// 3. Error mapping: 400 Bad Request, 404 Not Found, 429 Too Many Requests.
	badRequests := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/workspaces/demo/agents/sessions", `{"agent":"unknown"}`},
		{http.MethodPost, "/api/workspaces/demo/agents/sessions", `{"agent":"opencode","workdir":"/workspace/../etc"}`},
		{http.MethodPost, "/api/workspaces/demo/agents/sessions", `{not-json`},
		{http.MethodGet, "/api/agents/sessions?agent=bad", ""},
		{http.MethodGet, "/api/agents/sessions?status=bogus", ""},
		{http.MethodGet, "/api/agents/sessions?archived=maybe", ""},
		{http.MethodGet, "/api/agents/metrics?days=-5", ""},
		{http.MethodGet, "/api/agents/metrics?days=abc", ""},
		{http.MethodGet, "/api/workspaces/demo/agents/sessions/nothex", ""},
		{http.MethodGet, "/api/workspaces/demo/agents/sessions/" + sess.ID + "?afterSeq=-1", ""},
		{http.MethodGet, "/api/workspaces/demo/agents/sessions/" + sess.ID + "/stream?afterSeq=bad", ""},
		{http.MethodDelete, "/api/workspaces/demo/agents/sessions/" + sess.ID + "?purge=nope", ""},
	}
	for _, tc := range badRequests {
		rec := doReq(srv, tc.method, tc.path, tc.body, cookie, csrf)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("bad request %s %s = %d, want 400 body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 404 Not Found on missing session and missing permission/elicitation IDs.
	missingID := "0123456789abcdef"
	notFoundReqs := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/workspaces/demo/agents/sessions/" + missingID, ""},
		{http.MethodGet, "/api/workspaces/demo/agents/sessions/" + missingID + "/stream", ""},
		{http.MethodGet, "/api/workspaces/demo/agents/sessions/" + missingID + "/diff", ""},
		{http.MethodPost, "/api/workspaces/demo/agents/sessions/" + sess.ID + "/permissions/missing-req", `{"decision":"allow_once"}`},
		{http.MethodPost, "/api/workspaces/demo/agents/sessions/" + sess.ID + "/elicitations/missing-req", `{"action":"decline"}`},
	}
	for _, tc := range notFoundReqs {
		rec := doReq(srv, tc.method, tc.path, tc.body, cookie, csrf)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("not found %s %s = %d, want 404 body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 429 Too Many Requests when MaxPerWorkspace (1) is exceeded.
	rec := doReq(srv, http.MethodPost, "/api/workspaces/demo/agents/sessions", `{"agent":"opencode"}`, cookie, csrf)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("exceeding MaxPerWorkspace = %d, want 429 body=%s", rec.Code, rec.Body.String())
	}

	// 4. --read-only blocks ALL mutating routes with 403, while GET + SSE succeed!
	roSrv, roMgr, roCookie := newAgentTestServer(t, newWebFakeSpawner(nil), nil, func(o *Options) {
		o.ReadOnly = true
		o.LocalURL = ""
	})
	roSess, err := roMgr.LaunchSession(context.Background(), "demo", agent.LaunchRequest{Agent: "opencode"})
	if err != nil {
		t.Fatalf("ro LaunchSession: %v", err)
	}

	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/workspaces/demo/agents/sessions", `{"agent":"opencode"}`},
		{http.MethodPost, "/api/workspaces/demo/agents/sessions/" + roSess.ID + "/prompt", `{"prompt":"hi"}`},
		{http.MethodPost, "/api/workspaces/demo/agents/sessions/" + roSess.ID + "/permissions/req1", `{"decision":"allow_once"}`},
		{http.MethodPost, "/api/workspaces/demo/agents/sessions/" + roSess.ID + "/elicitations/req1", `{"action":"accept"}`},
		{http.MethodPost, "/api/workspaces/demo/agents/sessions/" + roSess.ID + "/cancel", ""},
		{http.MethodPatch, "/api/workspaces/demo/agents/sessions/" + roSess.ID + "/config", `{"configId":"model","value":"gpt-5"}`},
		{http.MethodDelete, "/api/workspaces/demo/agents/sessions/" + roSess.ID, ""},
	} {
		rec := doReq(roSrv, tc.method, tc.path, tc.body, roCookie, csrf)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("--read-only %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}

	for _, path := range []string{
		"/api/agents/sessions",
		"/api/agents/metrics",
		"/api/workspaces/demo/agents/discover",
		"/api/workspaces/demo/agents/sessions",
		"/api/workspaces/demo/agents/sessions/" + roSess.ID,
		"/api/workspaces/demo/agents/sessions/" + roSess.ID + "/diff",
	} {
		rec := doReq(roSrv, http.MethodGet, path, "", roCookie, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("--read-only GET %s = %d, want 200 body=%s", path, rec.Code, rec.Body.String())
		}
	}

	// Verify both SSE endpoints work under --read-only over a real HTTP server.
	ts := httptest.NewServer(roSrv.Handler())
	defer ts.Close()

	for _, streamPath := range []string{
		"/api/agents/stream",
		"/api/workspaces/demo/agents/sessions/" + roSess.ID + "/stream",
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+streamPath, nil)
		if err != nil {
			cancel()
			t.Fatalf("NewRequest %s: %v", streamPath, err)
		}
		req.AddCookie(roCookie)
		resp, err := ts.Client().Do(req)
		if err != nil {
			cancel()
			t.Fatalf("GET %s: %v", streamPath, err)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			cancel()
			t.Fatalf("--read-only SSE %s = %d, want 200", streamPath, resp.StatusCode)
		}
		if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
			resp.Body.Close()
			cancel()
			t.Fatalf("--read-only SSE %s Content-Type = %q", streamPath, resp.Header.Get("Content-Type"))
		}
		frames := readSSEFrames(resp.Body)
		select {
		case <-frames:
		case <-time.After(1 * time.Second):
			resp.Body.Close()
			cancel()
			t.Fatalf("timed out waiting for first frame/ping on %s", streamPath)
		}
		cancel()
		resp.Body.Close()
	}
}

func TestAgentSSELastEventIDCatchUpAndRevocationCancellation(t *testing.T) {
	t.Parallel()

	spawner := newWebFakeSpawner(func(_ string, _ []string) webFakeACPOpts {
		return webFakeACPOpts{
			nativeID:    "native-sse-1",
			requirePerm: true,
		}
	})
	srv, mgr, adminCookie := newAgentTestServer(t, spawner, nil, func(o *Options) {
		o.LocalURL = ""
	})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Issue two separate sessions so we can verify per-session revocation isolation.
	victimCookie, victimRec, err := srv.Auth().IssueSessionCookie("remote", "iPhone · Safari", "alice@example.com")
	if err != nil {
		t.Fatalf("IssueSessionCookie victim: %v", err)
	}

	sess, err := mgr.LaunchSession(context.Background(), "demo", agent.LaunchRequest{
		Agent: "opencode",
		Title: "SSE Test",
	})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	if err := mgr.SendPrompt(context.Background(), "demo", sess.ID, agent.PromptRequest{Prompt: "Check SSE"}); err != nil {
		t.Fatalf("SendPrompt: %v", err)
	}

	// Wait until the permission request has been recorded so we have multiple seq-numbered events.
	var detail *agent.SessionDetail
	waitForCondition(t, 3*time.Second, "permission event recorded", func() bool {
		d, err := mgr.GetSession("demo", sess.ID, 0)
		if err != nil {
			return false
		}
		if d.Status == agent.StatusWaitingApproval && len(d.Events) >= 4 {
			detail = d
			return true
		}
		return false
	})

	// 1. Test Last-Event-ID catch-up (overrides ?afterSeq=0!).
	cutoffSeq := detail.Events[1].Seq
	ctxCatchup, cancelCatchup := context.WithCancel(context.Background())
	reqCatchup, err := http.NewRequestWithContext(ctxCatchup, http.MethodGet,
		fmt.Sprintf("%s/api/workspaces/demo/agents/sessions/%s/stream?afterSeq=0", ts.URL, sess.ID), nil)
	if err != nil {
		t.Fatalf("NewRequest catchup: %v", err)
	}
	reqCatchup.AddCookie(adminCookie)
	reqCatchup.Header.Set("Last-Event-ID", fmt.Sprintf("%d", cutoffSeq))
	respCatchup, err := ts.Client().Do(reqCatchup)
	if err != nil {
		t.Fatalf("GET session stream catchup: %v", err)
	}
	if respCatchup.StatusCode != http.StatusOK {
		t.Fatalf("session stream status = %d", respCatchup.StatusCode)
	}
	frames := readSSEFrames(respCatchup.Body)
	expectedCount := len(detail.Events) - 2
	seenSeqs := make([]int64, 0, expectedCount)
	deadline := time.After(2 * time.Second)
	for len(seenSeqs) < expectedCount {
		select {
		case f, ok := <-frames:
			if !ok {
				t.Fatalf("stream closed prematurely after %d events", len(seenSeqs))
			}
			if f.Ping {
				continue
			}
			if f.Event != "event" {
				t.Fatalf("expected SSE event name 'event', got %q", f.Event)
			}
			var ev agent.NormalizedEvent
			if err := json.Unmarshal([]byte(f.Data), &ev); err != nil {
				t.Fatalf("unmarshal SSE event: %v", err)
			}
			if f.ID != fmt.Sprintf("%d", ev.Seq) {
				t.Fatalf("SSE id=%q does not match event.seq=%d", f.ID, ev.Seq)
			}
			if ev.Seq <= cutoffSeq {
				t.Fatalf("received replayed seq %d <= Last-Event-ID %d", ev.Seq, cutoffSeq)
			}
			seenSeqs = append(seenSeqs, ev.Seq)
		case <-deadline:
			t.Fatalf("timed out waiting for catch-up events (got %d/%d)", len(seenSeqs), expectedCount)
		}
	}
	cancelCatchup()
	respCatchup.Body.Close()

	// 2. Test Fleet SSE receives live updates with pendingAttentionCount AND closes on RevokeSession.
	fleetReq, err := http.NewRequest(http.MethodGet, ts.URL+"/api/agents/stream", nil)
	if err != nil {
		t.Fatalf("NewRequest fleet: %v", err)
	}
	fleetReq.AddCookie(victimCookie)
	fleetResp, err := ts.Client().Do(fleetReq)
	if err != nil {
		t.Fatalf("GET fleet stream: %v", err)
	}
	defer fleetResp.Body.Close()
	if fleetResp.StatusCode != http.StatusOK {
		t.Fatalf("fleet stream status = %d", fleetResp.StatusCode)
	}
	fleetFrames := readSSEFrames(fleetResp.Body)

	// Open a session SSE stream on the victim cookie AND one on the admin cookie.
	victimSessReq, err := http.NewRequest(http.MethodGet,
		fmt.Sprintf("%s/api/workspaces/demo/agents/sessions/%s/stream?afterSeq=9999", ts.URL, sess.ID), nil)
	if err != nil {
		t.Fatalf("NewRequest victim session stream: %v", err)
	}
	victimSessReq.AddCookie(victimCookie)
	victimSessResp, err := ts.Client().Do(victimSessReq)
	if err != nil {
		t.Fatalf("GET victim session stream: %v", err)
	}
	defer victimSessResp.Body.Close()
	victimSessFrames := readSSEFrames(victimSessResp.Body)

	adminSessCtx, cancelAdminSess := context.WithCancel(context.Background())
	defer cancelAdminSess()
	adminSessReq, err := http.NewRequestWithContext(adminSessCtx, http.MethodGet,
		fmt.Sprintf("%s/api/workspaces/demo/agents/sessions/%s/stream?afterSeq=9999", ts.URL, sess.ID), nil)
	if err != nil {
		t.Fatalf("NewRequest admin session stream: %v", err)
	}
	adminSessReq.AddCookie(adminCookie)
	adminSessResp, err := ts.Client().Do(adminSessReq)
	if err != nil {
		t.Fatalf("GET admin session stream: %v", err)
	}
	defer adminSessResp.Body.Close()
	adminSessFrames := readSSEFrames(adminSessResp.Body)

	// Resolve permission so a live fleet event is broadcast with pendingAttentionCount == 0.
	if err := mgr.ResolvePermission(context.Background(), "demo", sess.ID, detail.PendingPermissions[0].RequestID, agent.PermissionDecision{
		Decision: "allow_once",
	}); err != nil {
		t.Fatalf("ResolvePermission: %v", err)
	}

	gotFleetUpdate := false
	fleetDeadline := time.After(2 * time.Second)
	for !gotFleetUpdate {
		select {
		case f, ok := <-fleetFrames:
			if !ok {
				t.Fatal("fleet stream closed unexpectedly before update")
			}
			if f.Ping {
				continue
			}
			if f.Event != "fleet" {
				t.Fatalf("expected fleet event name 'fleet', got %q", f.Event)
			}
			var fe agent.FleetEvent
			if err := json.Unmarshal([]byte(f.Data), &fe); err != nil {
				t.Fatalf("unmarshal fleet event: %v", err)
			}
			if fe.SessionID == sess.ID && fe.PendingAttentionCount == 0 {
				gotFleetUpdate = true
			}
		case <-fleetDeadline:
			t.Fatal("timed out waiting for fleet event with pendingAttentionCount=0")
		}
	}

	// Revoke ONLY victim's session via RevokeSession -> both victim SSE streams close promptly!
	if _, err := srv.Auth().RevokeSession(victimRec.ID); err != nil {
		t.Fatalf("RevokeSession: %v", err)
	}

	waitClosed := func(name string, ch <-chan testSSEFrame) {
		t.Helper()
		timeout := time.After(2 * time.Second)
		for {
			select {
			case _, ok := <-ch:
				if !ok {
					return
				}
			case <-timeout:
				t.Fatalf("expected %s stream to close promptly after revocation", name)
			}
		}
	}
	waitClosed("victim fleet", fleetFrames)
	waitClosed("victim session", victimSessFrames)

	// Admin's session stream must STILL be alive (receives keepalive ping)!
	gotAdminPing := false
	pingDeadline := time.After(1 * time.Second)
	for !gotAdminPing {
		select {
		case f, ok := <-adminSessFrames:
			if !ok {
				t.Fatal("revoking victim session must NOT close admin session SSE stream")
			}
			if f.Ping {
				gotAdminPing = true
			}
		case <-pingDeadline:
			t.Fatal("timed out waiting for keepalive ping on surviving admin SSE stream")
		}
	}

	// Now call RevokeAll -> admin's SSE stream must close immediately!
	if err := srv.Auth().RevokeAll(); err != nil {
		t.Fatalf("RevokeAll: %v", err)
	}
	waitClosed("admin session after RevokeAll", adminSessFrames)
}

func TestWorkspaceLifecycleActionsCloseAgentSubprocesses(t *testing.T) {
	t.Parallel()

	spawner := newWebFakeSpawner(nil)
	srv, _, cookie := newAgentTestServer(t, spawner, nil, nil)
	csrf := map[string]string{"X-Dotdev-CSRF": "1"}

	launch := func(ws string) string {
		rec := doReq(srv, http.MethodPost, "/api/workspaces/"+ws+"/agents/sessions",
			`{"agent":"opencode"}`, cookie, csrf)
		if rec.Code != http.StatusCreated {
			t.Fatalf("launch %s = %d body=%s", ws, rec.Code, rec.Body.String())
		}
		var d agent.SessionDetail
		if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
			t.Fatalf("unmarshal %s: %v", ws, err)
		}
		return d.ID
	}

	// Stop workspace closes only that workspace's ACP processes.
	launch("alpha")
	launch("beta")
	rec := doReq(srv, http.MethodPost, "/api/workspaces/alpha/stop", "", cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("stop alpha = %d body=%s", rec.Code, rec.Body.String())
	}
	if !spawner.processesFor("alpha")[0].wasKilled() {
		t.Fatal("expected stop alpha to close alpha's ACP process")
	}
	if spawner.processesFor("beta")[0].wasKilled() {
		t.Fatal("stop alpha must NOT close beta's ACP process")
	}

	// Restart workspace closes that workspace's ACP processes.
	rec = doReq(srv, http.MethodPost, "/api/workspaces/beta/restart", "", cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("restart beta = %d body=%s", rec.Code, rec.Body.String())
	}
	if !spawner.processesFor("beta")[0].wasKilled() {
		t.Fatal("expected restart beta to close beta's ACP process")
	}

	// Rebuild workspace closes that workspace's ACP processes.
	launch("gamma")
	rec = doReq(srv, http.MethodPost, "/api/workspaces/gamma/rebuild", "", cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("rebuild gamma = %d body=%s", rec.Code, rec.Body.String())
	}
	if !spawner.processesFor("gamma")[0].wasKilled() {
		t.Fatal("expected rebuild gamma to close gamma's ACP process")
	}

	// Stop-all closes live ACP processes across all workspaces while keeping AgentManager usable.
	launch("alpha")
	launch("beta")
	rec = doReq(srv, http.MethodPost, "/api/workspaces/stop-all", "", cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("stop-all = %d body=%s", rec.Code, rec.Body.String())
	}
	if !spawner.processesFor("alpha")[1].wasKilled() || !spawner.processesFor("beta")[1].wasKilled() {
		t.Fatal("expected stop-all to close all workspace ACP processes")
	}

	// AgentManager remains operational after stop-all (can launch a fresh session).
	launch("alpha")
	if spawner.processesFor("alpha")[2].wasKilled() {
		t.Fatal("expected newly launched session after stop-all to stay alive")
	}

	// srv.Close() terminates all remaining live ACP processes.
	srv.Close()
	if !spawner.processesFor("alpha")[2].wasKilled() {
		t.Fatal("expected srv.Close() to terminate remaining ACP processes")
	}
}

func TestRebuildWorkspaceClosesAgentsOnlyAfterPreflight(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	binDir := t.TempDir()
	eventLogPath := filepath.Join(t.TempDir(), "events.log")
	failBuildFlag := filepath.Join(t.TempDir(), "fail-build")
	failLintFlag := filepath.Join(t.TempDir(), "fail-lint")

	appendEvent := func(ev string) {
		f, err := os.OpenFile(eventLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintln(f, ev)
		_ = f.Close()
	}

	fakeDocker := filepath.Join(binDir, "docker")
	dockerScript := `#!/bin/sh
if [ "$1" = "image" ] && [ "$2" = "inspect" ]; then
  exit 0
fi
if [ "$1" = "build" ]; then
  echo "docker-build" >> "` + eventLogPath + `"
  if [ -f "` + failBuildFlag + `" ]; then
    echo "simulated image build failure" >&2
    exit 1
  fi
  exit 0
fi
exit 0
`
	if err := os.WriteFile(fakeDocker, []byte(dockerScript), 0o755); err != nil {
		t.Fatalf("write fake docker: %v", err)
	}

	fakeOpenshell := filepath.Join(binDir, "openshell")
	openshellScript := `#!/bin/sh
if [ "$1" = "status" ]; then
  echo "connected"
  exit 0
fi
if [ "$1" = "policy" ] && [ "$2" = "lint" ]; then
  echo "policy-lint" >> "` + eventLogPath + `"
  if [ -f "` + failLintFlag + `" ]; then
    echo "simulated policy lint failure" >&2
    exit 1
  fi
  exit 0
fi
if [ "$1" = "sandbox" ] && [ "$2" = "get" ]; then
  echo "sandbox-get" >> "` + eventLogPath + `"
  echo "Name: $3"
  echo "Status: running"
  exit 0
fi
if [ "$1" = "sandbox" ] && [ "$2" = "delete" ]; then
  echo "sandbox-delete" >> "` + eventLogPath + `"
  exit 0
fi
if [ "$1" = "sandbox" ] && [ "$2" = "create" ]; then
  echo "sandbox-create" >> "` + eventLogPath + `"
  exit 0
fi
exit 0
`
	if err := os.WriteFile(fakeOpenshell, []byte(openshellScript), 0o755); err != nil {
		t.Fatalf("write fake openshell: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Seed global config and workspace state entry.
	globCfg := openshell.DefaultConfig()
	if err := globCfg.Save(); err != nil {
		t.Fatalf("globCfg.Save: %v", err)
	}
	wsDir := filepath.Join(tmpHome, "proj-demo")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatalf("mkdir wsDir: %v", err)
	}
	reg, err := state.Load()
	if err != nil {
		t.Fatalf("state.Load: %v", err)
	}
	if err := reg.Upsert(state.Entry{
		Name:   "demo",
		Path:   wsDir,
		Status: state.StatusRunning,
		Image:  "dotdev/demo:latest",
	}); err != nil {
		t.Fatalf("reg.Upsert: %v", err)
	}
	if err := reg.Save(); err != nil {
		t.Fatalf("reg.Save: %v", err)
	}

	var eventMu sync.Mutex
	spawner := newWebFakeSpawner(func(_ string, _ []string) webFakeACPOpts {
		return webFakeACPOpts{
			onKill: func() {
				eventMu.Lock()
				appendEvent("agent-killed")
				eventMu.Unlock()
			},
		}
	})
	srv, _, cookie := newAgentTestServer(t, spawner, nil, func(o *Options) {
		o.Service = NewDefaultService()
	})
	csrf := map[string]string{"X-Dotdev-CSRF": "1"}

	// Launch a running agent session in workspace "demo".
	rec := doReq(srv, http.MethodPost, "/api/workspaces/demo/agents/sessions",
		`{"agent":"opencode"}`, cookie, csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("launch agent = %d body=%s", rec.Code, rec.Body.String())
	}
	proc := spawner.processesFor("demo")[0]

	// 1. Invalid .dotdev.yml must fail preflight without closing running agents.
	if err := os.WriteFile(filepath.Join(wsDir, ".dotdev.yml"), []byte(":\n\tinvalid: [yaml"), 0o644); err != nil {
		t.Fatalf("write invalid .dotdev.yml: %v", err)
	}
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/rebuild", "", cookie, csrf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("rebuild with invalid .dotdev.yml = %d, want 400 body=%s", rec.Code, rec.Body.String())
	}
	if proc.wasKilled() {
		t.Fatal("invalid .dotdev.yml must NOT close running agent sessions")
	}

	// Write a valid .dotdev.yml with a package so docker build runs during rebuild.
	validYML := "name: demo\npackages:\n  - jq\n"
	if err := os.WriteFile(filepath.Join(wsDir, ".dotdev.yml"), []byte(validYML), 0o644); err != nil {
		t.Fatalf("write valid .dotdev.yml: %v", err)
	}

	// 2. Failed image build must fail preflight without closing running agents.
	if err := os.WriteFile(failBuildFlag, []byte("1"), 0o644); err != nil {
		t.Fatalf("write failBuildFlag: %v", err)
	}
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/rebuild", "", cookie, csrf)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("rebuild with failed image build = %d, want 500 body=%s", rec.Code, rec.Body.String())
	}
	if proc.wasKilled() {
		t.Fatal("failed image build must NOT close running agent sessions")
	}
	_ = os.Remove(failBuildFlag)

	// 3. Failed policy lint must fail preflight without closing running agents.
	if err := os.WriteFile(failLintFlag, []byte("1"), 0o644); err != nil {
		t.Fatalf("write failLintFlag: %v", err)
	}
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/rebuild", "", cookie, csrf)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("rebuild with failed policy lint = %d, want 500 body=%s", rec.Code, rec.Body.String())
	}
	if proc.wasKilled() {
		t.Fatal("failed policy lint must NOT close running agent sessions")
	}
	_ = os.Remove(failLintFlag)

	// Reset event log before the successful rebuild so we can assert exact ordering.
	if err := os.WriteFile(eventLogPath, nil, 0o644); err != nil {
		t.Fatalf("reset eventLogPath: %v", err)
	}

	// 4. Successful preflight closes agents immediately before recreating the sandbox.
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/rebuild", "", cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("successful rebuild = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}
	if !proc.wasKilled() {
		t.Fatal("expected successful rebuild to close running agent sessions")
	}

	rawEvents, err := os.ReadFile(eventLogPath)
	if err != nil {
		t.Fatalf("read eventLogPath: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(rawEvents)), "\n")
	wantOrder := []string{"docker-build", "policy-lint", "sandbox-get", "agent-killed", "sandbox-delete", "sandbox-create"}
	if len(lines) != len(wantOrder) {
		t.Fatalf("unexpected rebuild event sequence: got %v, want %v", lines, wantOrder)
	}
	for i := range wantOrder {
		if lines[i] != wantOrder[i] {
			t.Fatalf("rebuild event[%d] = %q, want %q (full sequence: %v)", i, lines[i], wantOrder[i], lines)
		}
	}

	// Also verify fallback behavior for a Service without sandboxLifecycleHooker:
	// a failed RebuildWorkspace must not close running agents.
	mockSpawner := newWebFakeSpawner(nil)
	mockSrv, _, mockCookie := newAgentTestServer(t, mockSpawner, nil, func(o *Options) {
		o.Service = &mockService{
			rebuildFn: func(context.Context, string, io.Writer) error {
				return errors.New("preflight failed")
			},
		}
	})
	rec = doReq(mockSrv, http.MethodPost, "/api/workspaces/demo/agents/sessions",
		`{"agent":"opencode"}`, mockCookie, csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("mock launch agent = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doReq(mockSrv, http.MethodPost, "/api/workspaces/demo/rebuild", "", mockCookie, csrf)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("mock failed rebuild = %d, want 500 body=%s", rec.Code, rec.Body.String())
	}
	if mockSpawner.processesFor("demo")[0].wasKilled() {
		t.Fatal("failed mock rebuild must NOT close running agent sessions")
	}
}

func TestAgentDiscoverEndpointAndDeduplicatedResume(t *testing.T) {
	t.Parallel()

	spawner := newWebFakeSpawner(func(_ string, argv []string) webFakeACPOpts {
		if len(argv) == 0 {
			return webFakeACPOpts{}
		}
		switch argv[0] {
		case "opencode":
			return webFakeACPOpts{
				nativeID: "oc-web-1",
				listSessions: []map[string]any{
					{
						"sessionId": "oc-web-1",
						"cwd":       "/workspace/projects/app",
						"title":     "OpenCode Web Session",
						"updatedAt": "2027-01-01T19:34:34Z",
					},
				},
			}
		case "agy":
			return webFakeACPOpts{
				nativeID: "agy-web-1",
				listSessions: []map[string]any{
					{
						"sessionId": "agy-web-1",
						"cwd":       "/workspace",
						"title":     "Agy Web Session",
						"updatedAt": "2027-01-01T19:40:00Z",
					},
				},
			}
		case "copilot":
			return webFakeACPOpts{
				listErrMsg: "not logged in",
			}
		default:
			return webFakeACPOpts{}
		}
	})

	srv, _, cookie := newAgentTestServer(t, spawner, nil, nil)
	csrf := map[string]string{"X-Dotdev-CSRF": "1"}

	// Resume oc-web-1 via HTTP POST, then verify second POST deduplicates to the same session.
	rec := doReq(srv, http.MethodPost, "/api/workspaces/demo/agents/sessions",
		`{"agent":"opencode","title":"OpenCode Web Session","workdir":"/workspace/projects/app","resumeNativeId":"oc-web-1"}`, cookie, csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST first resume = %d body=%s", rec.Code, rec.Body.String())
	}
	var resumed1 agent.SessionDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &resumed1); err != nil {
		t.Fatalf("unmarshal resumed1: %v", err)
	}

	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/agents/sessions",
		`{"agent":"opencode","title":"Duplicate Attempt","workdir":"/workspace/projects/app","resumeNativeId":"oc-web-1"}`, cookie, csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST second resume = %d body=%s", rec.Code, rec.Body.String())
	}
	var resumed2 agent.SessionDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &resumed2); err != nil {
		t.Fatalf("unmarshal resumed2: %v", err)
	}
	if resumed2.ID != resumed1.ID {
		t.Fatalf("expected deduplicated resume ID %q, got %q", resumed1.ID, resumed2.ID)
	}

	// Discover across all agents: newest-first (agy then opencode), TrackedID populated for oc-web-1,
	// and partial error recorded for copilot.
	rec = doReq(srv, http.MethodGet, "/api/workspaces/demo/agents/discover", "", cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET discover = %d body=%s", rec.Code, rec.Body.String())
	}
	var disc agent.DiscoverResult
	if err := json.Unmarshal(rec.Body.Bytes(), &disc); err != nil {
		t.Fatalf("unmarshal discover: %v", err)
	}
	if len(disc.Sessions) != 2 {
		t.Fatalf("expected 2 discovered sessions, got %+v", disc.Sessions)
	}
	if disc.Sessions[0].Agent != agent.AgentAgy || disc.Sessions[0].NativeSessionID != "agy-web-1" || disc.Sessions[0].TrackedID != "" {
		t.Fatalf("unexpected first discovered session: %+v", disc.Sessions[0])
	}
	if disc.Sessions[1].Agent != agent.AgentOpenCode || disc.Sessions[1].NativeSessionID != "oc-web-1" || disc.Sessions[1].TrackedID != resumed1.ID {
		t.Fatalf("unexpected second discovered session (want trackedId=%s): %+v", resumed1.ID, disc.Sessions[1])
	}
	if disc.Errors["copilot"] == "" {
		t.Fatalf("expected copilot error in discover result, got %+v", disc.Errors)
	}

	// Discover with ?agent=opencode filter returns only opencode and no copilot error.
	rec = doReq(srv, http.MethodGet, "/api/workspaces/demo/agents/discover?agent=opencode", "", cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET discover?agent=opencode = %d body=%s", rec.Code, rec.Body.String())
	}
	var filtered agent.DiscoverResult
	if err := json.Unmarshal(rec.Body.Bytes(), &filtered); err != nil {
		t.Fatalf("unmarshal filtered discover: %v", err)
	}
	if len(filtered.Sessions) != 1 || filtered.Sessions[0].Agent != agent.AgentOpenCode || filtered.Sessions[0].TrackedID != resumed1.ID {
		t.Fatalf("unexpected filtered discover sessions: %+v", filtered.Sessions)
	}
	if len(filtered.Errors) != 0 {
		t.Fatalf("expected no errors for filtered opencode discover, got %+v", filtered.Errors)
	}

	// Invalid agent query param -> 400 Bad Request.
	rec = doReq(srv, http.MethodGet, "/api/workspaces/demo/agents/discover?agent=bogus", "", cookie, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET discover?agent=bogus = %d, want 400 body=%s", rec.Code, rec.Body.String())
	}

	// Read-only mode permits GET /api/workspaces/{name}/agents/discover.
	roSrv, _, roCookie := newAgentTestServer(t, spawner, nil, func(o *Options) {
		o.ReadOnly = true
		o.LocalURL = ""
	})
	rec = doReq(roSrv, http.MethodGet, "/api/workspaces/demo/agents/discover?agent=agy", "", roCookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("--read-only GET discover?agent=agy = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}
	var roDisc agent.DiscoverResult
	if err := json.Unmarshal(rec.Body.Bytes(), &roDisc); err != nil {
		t.Fatalf("unmarshal roDisc: %v", err)
	}
	if len(roDisc.Sessions) != 1 || roDisc.Sessions[0].Agent != agent.AgentAgy {
		t.Fatalf("unexpected --read-only discover result: %+v", roDisc)
	}
}
