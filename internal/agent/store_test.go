package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStorePersistencePermissionsAndTruncation(t *testing.T) {
	tmp := t.TempDir()
	store, err := NewStore(tmp)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	s1 := SessionSummary{
		ID:        "aaaaaaaaaaaaaaaa",
		Workspace: "alpha",
		Agent:     AgentOpenCode,
		Title:     "Fix tests",
		Workdir:   "/workspace/projects/app",
		Status:    StatusIdle,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := store.UpsertSession(s1); err != nil {
		t.Fatalf("UpsertSession: %v", err)
	}

	// Verify 0700 dir and 0600 file permissions.
	wsDir := filepath.Join(tmp, "workspaces", "alpha")
	if fi, err := os.Stat(wsDir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("workspace dir mode = %v (err=%v), want 0700", fi.Mode().Perm(), err)
	}
	sessFile := filepath.Join(wsDir, "agent-sessions.json")
	if fi, err := os.Stat(sessFile); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("agent-sessions.json mode = %v (err=%v), want 0600", fi.Mode().Perm(), err)
	}

	loaded, err := store.LoadWorkspaceSessions("alpha")
	if err != nil || len(loaded) != 1 || loaded[0].ID != s1.ID {
		t.Fatalf("LoadWorkspaceSessions = (%+v, %v)", loaded, err)
	}

	// Journal append + 256 KiB truncation + afterSeq filtering.
	huge := strings.Repeat("A", MaxEventPayloadBytes+1024)
	ev1 := NormalizedEvent{
		Seq:       1,
		Type:      EventToolDone,
		Timestamp: now,
		TurnID:    "turn-0001",
		Data:      map[string]any{"output": huge},
	}
	ev2 := NormalizedEvent{
		Seq:       2,
		Type:      EventSessionStatus,
		Timestamp: now.Add(time.Second),
		Data:      map[string]any{"status": "idle"},
	}
	if err := store.AppendEvent("alpha", s1.ID, ev1); err != nil {
		t.Fatalf("AppendEvent 1: %v", err)
	}
	if err := store.AppendEvent("alpha", s1.ID, ev2); err != nil {
		t.Fatalf("AppendEvent 2: %v", err)
	}

	journalFile := filepath.Join(wsDir, "agent-journals", s1.ID+".jsonl")
	if fi, err := os.Stat(journalFile); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("journal file mode = %v (err=%v), want 0600", fi.Mode().Perm(), err)
	}

	allEvs, err := store.ReadEvents("alpha", s1.ID, 0)
	if err != nil || len(allEvs) != 2 {
		t.Fatalf("ReadEvents(0) = (%d, %v), want 2", len(allEvs), err)
	}
	outStr, _ := allEvs[0].Data["output"].(string)
	if len(outStr) >= len(huge) || !strings.HasSuffix(outStr, "\n...[truncated]") {
		t.Fatalf("expected truncated output <= 256KiB+suffix, got len=%d", len(outStr))
	}

	afterOne, err := store.ReadEvents("alpha", s1.ID, 1)
	if err != nil || len(afterOne) != 1 || afterOne[0].Seq != 2 {
		t.Fatalf("ReadEvents(1) = (%+v, %v), want [seq=2]", afterOne, err)
	}

	// DeleteSession removes index entry and journal file.
	if err := store.DeleteSession("alpha", s1.ID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	remaining, err := store.LoadWorkspaceSessions("alpha")
	if err != nil || len(remaining) != 0 {
		t.Fatalf("expected 0 sessions after delete, got %d (%v)", len(remaining), err)
	}
	if _, err := os.Stat(journalFile); !os.IsNotExist(err) {
		t.Fatalf("expected journal file to be deleted, stat err=%v", err)
	}
}

func TestStoreMetricsIdempotencyAndQueryFilters(t *testing.T) {
	tmp := t.TempDir()
	store, err := NewStore(tmp)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	baseNow := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return baseNow }

	// Record Turn 1 (2 days ago, alpha/opencode, cost reported).
	t1 := TurnMetrics{
		SessionID:        "1111111111111111",
		TurnID:           "turn-0001",
		Workspace:        "alpha",
		Agent:            AgentOpenCode,
		Timestamp:        baseNow.Add(-2 * 24 * time.Hour),
		InputTokens:      1000,
		OutputTokens:     250,
		CachedReadTokens: 100,
		CostUSD:          0.02,
		CostReported:     true,
		DurationMS:       1500,
		ToolCalls:        2,
		ToolErrors:       0,
	}
	if err := store.RecordTurnMetrics(t1); err != nil {
		t.Fatalf("RecordTurnMetrics t1: %v", err)
	}
	// Replay the exact same (sessionId, turnId) with updated count -> must overwrite, NOT double count!
	t1Replay := t1
	t1Replay.OutputTokens = 300
	if err := store.RecordTurnMetrics(t1Replay); err != nil {
		t.Fatalf("RecordTurnMetrics t1 replay: %v", err)
	}

	// Record Turn 2 (10 days ago, alpha/agy, cost NOT reported).
	t2 := TurnMetrics{
		SessionID:       "2222222222222222",
		TurnID:          "turn-0001",
		Workspace:       "alpha",
		Agent:           AgentAgy,
		Timestamp:       baseNow.Add(-10 * 24 * time.Hour),
		InputTokens:     2000,
		OutputTokens:    500,
		ReasoningTokens: 150,
		CostReported:    false,
		DurationMS:      3000,
		ToolCalls:       1,
		ToolErrors:      1,
	}
	if err := store.RecordTurnMetrics(t2); err != nil {
		t.Fatalf("RecordTurnMetrics t2: %v", err)
	}

	// Record Turn 3 (45 days ago, beta/copilot, cost reported).
	t3 := TurnMetrics{
		SessionID:    "3333333333333333",
		TurnID:       "turn-0001",
		Workspace:    "beta",
		Agent:        AgentCopilot,
		Timestamp:    baseNow.Add(-45 * 24 * time.Hour),
		InputTokens:  5000,
		OutputTokens: 1000,
		CostUSD:      0.10,
		CostReported: true,
		DurationMS:   4000,
		ToolCalls:    4,
	}
	if err := store.RecordTurnMetrics(t3); err != nil {
		t.Fatalf("RecordTurnMetrics t3: %v", err)
	}

	// Verify 0600 permissions on agent-metrics.json.
	if fi, err := os.Stat(filepath.Join(tmp, "agent-metrics.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("agent-metrics.json mode = %v (err=%v), want 0600", fi.Mode().Perm(), err)
	}

	// Query 7 days -> only t1 (with replayed OutputTokens=300, NOT 550!).
	m7, err := store.QueryMetrics("", "", 7)
	if err != nil {
		t.Fatalf("QueryMetrics(7): %v", err)
	}
	if m7.TotalSessions != 1 || m7.TotalTurns != 1 || m7.InputTokens != 1000 || m7.OutputTokens != 300 || !m7.CostReported || m7.CostUSD != 0.02 {
		t.Fatalf("unexpected 7d metrics: %+v", m7)
	}

	// Query 30 days -> t1 + t2.
	m30, err := store.QueryMetrics("", "", 30)
	if err != nil {
		t.Fatalf("QueryMetrics(30): %v", err)
	}
	if m30.TotalSessions != 2 || m30.TotalTurns != 2 || m30.InputTokens != 3000 || m30.OutputTokens != 800 || m30.ToolErrors != 1 {
		t.Fatalf("unexpected 30d metrics: %+v", m30)
	}
	if m30.ByAgent[AgentAgy].CostReported {
		t.Fatalf("expected agy bucket CostReported=false, got true")
	}
	if !m30.ByAgent[AgentOpenCode].CostReported || m30.ByAgent[AgentOpenCode].Sessions != 1 {
		t.Fatalf("unexpected opencode bucket: %+v", m30.ByAgent[AgentOpenCode])
	}

	// Query all time (days=0) -> t1 + t2 + t3.
	mAll, err := store.QueryMetrics("", "", 0)
	if err != nil {
		t.Fatalf("QueryMetrics(0): %v", err)
	}
	if mAll.TotalSessions != 3 || mAll.TotalTurns != 3 || mAll.InputTokens != 8000 || mAll.OutputTokens != 1800 {
		t.Fatalf("unexpected all-time metrics: %+v", mAll)
	}
	if len(mAll.ByWorkspace) != 2 || mAll.ByWorkspace["beta"].Sessions != 1 || mAll.ByWorkspace["alpha"].Sessions != 2 {
		t.Fatalf("unexpected ByWorkspace: %+v", mAll.ByWorkspace)
	}

	// Filter by workspace & agent.
	mFiltered, err := store.QueryMetrics("alpha", AgentAgy, 0)
	if err != nil {
		t.Fatalf("QueryMetrics(alpha, agy, 0): %v", err)
	}
	if mFiltered.TotalTurns != 1 || mFiltered.InputTokens != 2000 || mFiltered.CostReported {
		t.Fatalf("unexpected filtered metrics: %+v", mFiltered)
	}
}
