package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// DefaultDiscoverTimeout is the per-agent bounded timeout used during ACP session discovery.
const DefaultDiscoverTimeout = 12 * time.Second

type acpListSessionItem struct {
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updatedAt"`
}

type acpSessionListResult struct {
	Sessions []acpListSessionItem `json:"sessions"`
}

// DiscoverSessions queries the sandbox ACP CLIs concurrently using `session/list`,
// cross-references tracked Mission Control sessions, and returns sessions sorted newest-first.
// Partial failures on individual agents are captured in DiscoverResult.Errors without failing
// the overall discovery call.
func (m *Manager) DiscoverSessions(ctx context.Context, workspace string, filterAgent AgentKind) (DiscoverResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ValidateWorkspace(workspace); err != nil {
		return DiscoverResult{}, err
	}

	var agents []AgentKind
	if filterAgent != "" {
		validated, err := ValidateAgentKind(string(filterAgent))
		if err != nil {
			return DiscoverResult{}, err
		}
		agents = []AgentKind{validated}
	} else {
		agents = AllAgentKinds()
	}

	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		sessions = make([]DiscoveredSession, 0)
		errs     = make(map[string]string)
	)

	for _, kind := range agents {
		kind := kind
		wg.Add(1)
		go func() {
			defer wg.Done()
			found, err := m.discoverAgentSessions(ctx, workspace, kind)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[string(kind)] = err.Error()
				return
			}
			sessions = append(sessions, found...)
		}()
	}
	wg.Wait()

	// Cross-reference tracked sessions in Mission Control, preferring active/non-archived
	// matches first and falling back to the latest archived match.
	tracked, _, err := m.ListSessions(ListSessionsFilter{
		Workspace:       workspace,
		IncludeArchived: true,
	})
	if err == nil && len(tracked) > 0 {
		type trackedKey struct {
			agent    AgentKind
			nativeID string
		}
		activeTracked := make(map[trackedKey]string)
		archivedTracked := make(map[trackedKey]string)
		for _, s := range tracked {
			nid := strings.TrimSpace(s.NativeSessionID)
			if nid == "" {
				continue
			}
			k := trackedKey{agent: s.Agent, nativeID: nid}
			if s.Status != StatusArchived {
				if _, exists := activeTracked[k]; !exists {
					activeTracked[k] = s.ID
				}
			} else {
				if _, exists := archivedTracked[k]; !exists {
					archivedTracked[k] = s.ID
				}
			}
		}
		for i := range sessions {
			k := trackedKey{agent: sessions[i].Agent, nativeID: sessions[i].NativeSessionID}
			if id, ok := activeTracked[k]; ok {
				sessions[i].TrackedID = id
			} else if id, ok := archivedTracked[k]; ok {
				sessions[i].TrackedID = id
			}
		}
	}

	sort.Slice(sessions, func(i, j int) bool {
		if !sessions[i].UpdatedAt.Equal(sessions[j].UpdatedAt) {
			return sessions[i].UpdatedAt.After(sessions[j].UpdatedAt)
		}
		if sessions[i].Agent != sessions[j].Agent {
			return sessions[i].Agent < sessions[j].Agent
		}
		return sessions[i].NativeSessionID < sessions[j].NativeSessionID
	})

	res := DiscoverResult{
		Sessions: sessions,
	}
	if len(errs) > 0 {
		res.Errors = errs
	}
	return res, nil
}

func (m *Manager) discoverAgentSessions(ctx context.Context, workspace string, kind AgentKind) ([]DiscoveredSession, error) {
	drv, err := DriverFor(kind)
	if err != nil {
		return nil, err
	}

	agentCtx, cancel := context.WithTimeout(ctx, DefaultDiscoverTimeout)
	defer cancel()

	discoverID := m.nextSubID.Add(1)
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: agent manager is closed", ErrConflict)
	}
	if err := m.reserveSpawnSlotLocked(workspace); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	m.discoverCancels[discoverID] = discoverCancelEntry{
		workspace: workspace,
		cancel:    cancel,
	}
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		delete(m.discoverCancels, discoverID)
		m.releaseSpawnSlotLocked(workspace)
		m.mu.Unlock()
	}()

	proc, err := m.spawner.Spawn(agentCtx, workspace, "/workspace", drv.Command(false))
	if err != nil {
		return nil, fmt.Errorf("spawn %s: %w", kind, err)
	}

	procDone := make(chan struct{})
	client := NewACPClient(proc.Stdin(), proc.Stdout(), proc.Stderr(), ClientHandlers{})
	go func() {
		_ = proc.Wait()
		close(procDone)
	}()

	var cleanupOnce sync.Once
	cleanup := func() {
		cleanupOnce.Do(func() {
			cancel()
			_ = client.Close()
			_ = proc.Kill()
			<-procDone
			client.Wait()
		})
	}
	defer cleanup()

	formatErr := func(stage string, callErr error) error {
		cleanup()
		stderrStr := client.Stderr()
		needsLogin, loginCmd := drv.ClassifyAuthError(stderrStr, callErr.Error())
		if needsLogin {
			hint := drv.LoginCommand(workspace)
			if hint == "" {
				hint = loginCmd
			}
			return fmt.Errorf("authentication required (run `%s`)", hint)
		}
		if errors.Is(callErr, context.DeadlineExceeded) {
			return fmt.Errorf("timed out during %s", stage)
		}
		if stderrStr != "" {
			return fmt.Errorf("%s failed: %v (stderr: %s)", stage, callErr, truncateString(stderrStr, 256))
		}
		return fmt.Errorf("%s failed: %v", stage, callErr)
	}

	initParams := map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": drv.ClientCapabilities(false),
		"clientInfo": map[string]any{
			"name":    "dotdev",
			"version": "1.0",
		},
	}
	if _, err := client.Call(agentCtx, "initialize", initParams); err != nil {
		return nil, formatErr("initialize", err)
	}

	listRaw, err := client.Call(agentCtx, "session/list", map[string]any{})
	if err != nil {
		return nil, formatErr("session/list", err)
	}

	return parseDiscoveredSessions(workspace, kind, listRaw)
}

func parseDiscoveredSessions(workspace string, kind AgentKind, raw json.RawMessage) ([]DiscoveredSession, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}
	var parsed acpSessionListResult
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		return nil, fmt.Errorf("parse session/list response: %w", err)
	}
	out := make([]DiscoveredSession, 0, len(parsed.Sessions))
	for _, item := range parsed.Sessions {
		sid := strings.TrimSpace(item.SessionID)
		if sid == "" {
			continue
		}
		workdir := strings.TrimSpace(item.Cwd)
		if workdir == "" {
			workdir = "/workspace"
		}
		title := strings.TrimSpace(item.Title)
		if title == "" {
			title = sid
		}
		out = append(out, DiscoveredSession{
			Workspace:       workspace,
			Agent:           kind,
			NativeSessionID: sid,
			Title:           title,
			Workdir:         workdir,
			UpdatedAt:       parseDiscoveredTime(item.UpdatedAt),
		})
	}
	return out, nil
}

func parseDiscoveredTime(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return ts.UTC()
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return ts.UTC()
	}
	return time.Time{}
}
