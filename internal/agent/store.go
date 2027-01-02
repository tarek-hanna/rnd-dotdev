package agent

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"dotdev/internal/openshell"
)

const (
	// MaxEventPayloadBytes caps individual string values inside NormalizedEvent.Data
	// to 256 KiB before persisting to host journals or broadcasting over SSE.
	MaxEventPayloadBytes = 256 * 1024
)

type sessionsFile struct {
	Version  int              `json:"version"`
	Sessions []SessionSummary `json:"sessions"`
}

type metricsFile struct {
	Version int                    `json:"version"`
	Turns   map[string]TurnMetrics `json:"turns"`
}

// Store handles atomic 0600 host-side persistence for agent session indexes,
// event journals, and idempotent per-turn metrics.
type Store struct {
	baseDir string
	mu      sync.Mutex
	now     func() time.Time
}

// NewStore creates a Store rooted at baseDir (or openshell.ConfigDir() if empty).
func NewStore(baseDir string) (*Store, error) {
	dir := strings.TrimSpace(baseDir)
	if dir == "" {
		var err error
		dir, err = openshell.ConfigDir()
		if err != nil {
			return nil, fmt.Errorf("resolve agent store base dir: %w", err)
		}
	}
	return &Store{
		baseDir: dir,
		now:     func() time.Time { return time.Now().UTC() },
	}, nil
}

// BaseDir returns the root directory used by this store.
func (s *Store) BaseDir() string {
	return s.baseDir
}

func (s *Store) workspaceDir(workspace string) (string, error) {
	if err := ValidateWorkspace(workspace); err != nil {
		return "", err
	}
	return filepath.Join(s.baseDir, "workspaces", workspace), nil
}

func (s *Store) sessionsPath(workspace string) (string, error) {
	dir, err := s.workspaceDir(workspace)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "agent-sessions.json"), nil
}

func (s *Store) journalPath(workspace, sessionID string) (string, error) {
	if err := ValidateSessionID(sessionID); err != nil {
		return "", err
	}
	dir, err := s.workspaceDir(workspace)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "agent-journals", sessionID+".jsonl"), nil
}

func (s *Store) configOptionsPath(workspace, sessionID string) (string, error) {
	if err := ValidateSessionID(sessionID); err != nil {
		return "", err
	}
	dir, err := s.workspaceDir(workspace)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "agent-journals", sessionID+".config.json"), nil
}

func (s *Store) metricsPath() string {
	return filepath.Join(s.baseDir, "agent-metrics.json")
}

// LoadWorkspaceSessions reads persisted SessionSummary entries for workspace.
func (s *Store) LoadWorkspaceSessions(workspace string) ([]SessionSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadWorkspaceSessionsLocked(workspace)
}

func (s *Store) loadWorkspaceSessionsLocked(workspace string) ([]SessionSummary, error) {
	p, err := s.sessionsPath(workspace)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []SessionSummary{}, nil
		}
		return nil, fmt.Errorf("read agent sessions %s: %w", p, err)
	}
	var sf sessionsFile
	if err := json.Unmarshal(data, &sf); err != nil {
		return nil, fmt.Errorf("parse agent sessions %s: %w", p, err)
	}
	if sf.Sessions == nil {
		return []SessionSummary{}, nil
	}
	return sf.Sessions, nil
}

// SaveWorkspaceSessions atomically writes all SessionSummary entries for workspace (0600).
func (s *Store) SaveWorkspaceSessions(workspace string, sessions []SessionSummary) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveWorkspaceSessionsLocked(workspace, sessions)
}

func (s *Store) saveWorkspaceSessionsLocked(workspace string, sessions []SessionSummary) error {
	p, err := s.sessionsPath(workspace)
	if err != nil {
		return err
	}
	if sessions == nil {
		sessions = []SessionSummary{}
	}
	sorted := make([]SessionSummary, len(sessions))
	copy(sorted, sessions)
	sort.Slice(sorted, func(i, j int) bool {
		if !sorted[i].UpdatedAt.Equal(sorted[j].UpdatedAt) {
			return sorted[i].UpdatedAt.After(sorted[j].UpdatedAt)
		}
		return sorted[i].ID < sorted[j].ID
	})
	payload := sessionsFile{
		Version:  1,
		Sessions: sorted,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal agent sessions: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic(p, data, 0o600)
}

// UpsertSession inserts or updates a single SessionSummary in its workspace index.
func (s *Store) UpsertSession(summary SessionSummary) error {
	if err := ValidateWorkspace(summary.Workspace); err != nil {
		return err
	}
	if err := ValidateSessionID(summary.ID); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	sessions, err := s.loadWorkspaceSessionsLocked(summary.Workspace)
	if err != nil {
		return err
	}
	found := false
	for i := range sessions {
		if sessions[i].ID == summary.ID {
			sessions[i] = summary
			found = true
			break
		}
	}
	if !found {
		sessions = append(sessions, summary)
	}
	return s.saveWorkspaceSessionsLocked(summary.Workspace, sessions)
}

// DeleteSession removes the session from agent-sessions.json and deletes its journal file.
func (s *Store) DeleteSession(workspace, sessionID string) error {
	if err := ValidateWorkspace(workspace); err != nil {
		return err
	}
	if err := ValidateSessionID(sessionID); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	sessions, err := s.loadWorkspaceSessionsLocked(workspace)
	if err != nil {
		return err
	}
	filtered := make([]SessionSummary, 0, len(sessions))
	for _, sess := range sessions {
		if sess.ID != sessionID {
			filtered = append(filtered, sess)
		}
	}
	if err := s.saveWorkspaceSessionsLocked(workspace, filtered); err != nil {
		return err
	}
	jp, err := s.journalPath(workspace, sessionID)
	if err != nil {
		return err
	}
	if err := os.Remove(jp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove session journal %s: %w", jp, err)
	}
	cp, err := s.configOptionsPath(workspace, sessionID)
	if err != nil {
		return err
	}
	if err := os.Remove(cp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove session config options %s: %w", cp, err)
	}
	return nil
}

// SaveConfigOptions atomically persists per-session ACP config options (0600).
func (s *Store) SaveConfigOptions(workspace, sessionID string, opts []ConfigOption) error {
	p, err := s.configOptionsPath(workspace, sessionID)
	if err != nil {
		return err
	}
	if opts == nil {
		opts = []ConfigOption{}
	}
	data, err := json.MarshalIndent(opts, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal session config options: %w", err)
	}
	data = append(data, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()
	return writeFileAtomic(p, data, 0o600)
}

// LoadConfigOptions reads persisted per-session ACP config options, returning nil, nil if absent.
func (s *Store) LoadConfigOptions(workspace, sessionID string) ([]ConfigOption, error) {
	p, err := s.configOptionsPath(workspace, sessionID)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read session config options %s: %w", p, err)
	}
	var opts []ConfigOption
	if err := json.Unmarshal(data, &opts); err != nil {
		return nil, fmt.Errorf("parse session config options %s: %w", p, err)
	}
	return opts, nil
}

// ListAllSessions loads all persisted SessionSummary records across every workspace.
func (s *Store) ListAllSessions() ([]SessionSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	wsRoot := filepath.Join(s.baseDir, "workspaces")
	entries, err := os.ReadDir(wsRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []SessionSummary{}, nil
		}
		return nil, fmt.Errorf("list workspace dirs %s: %w", wsRoot, err)
	}

	var all []SessionSummary
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		ws := ent.Name()
		if err := ValidateWorkspace(ws); err != nil {
			continue
		}
		sessions, err := s.loadWorkspaceSessionsLocked(ws)
		if err != nil {
			return nil, err
		}
		all = append(all, sessions...)
	}
	if all == nil {
		all = []SessionSummary{}
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].UpdatedAt.Equal(all[j].UpdatedAt) {
			return all[i].UpdatedAt.After(all[j].UpdatedAt)
		}
		return all[i].ID < all[j].ID
	})
	return all, nil
}

// AppendEvent appends a NormalizedEvent to the session's host-side JSONL journal (0600),
// capping individual string payload fields at MaxEventPayloadBytes (256 KiB).
func (s *Store) AppendEvent(workspace, sessionID string, ev NormalizedEvent) error {
	jp, err := s.journalPath(workspace, sessionID)
	if err != nil {
		return err
	}
	capped := capEventPayload(ev, MaxEventPayloadBytes)
	line, err := json.Marshal(capped)
	if err != nil {
		return fmt.Errorf("marshal normalized event: %w", err)
	}
	line = append(line, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()

	dir := filepath.Dir(jp)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create journal dir %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("chmod journal dir %s: %w", dir, err)
	}
	f, err := os.OpenFile(jp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open journal %s: %w", jp, err)
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return fmt.Errorf("chmod journal %s: %w", jp, err)
	}
	if _, err := f.Write(line); err != nil {
		return fmt.Errorf("append journal %s: %w", jp, err)
	}
	return nil
}

// ReadEvents reads all journal events for a session with Seq > afterSeq.
func (s *Store) ReadEvents(workspace, sessionID string, afterSeq int64) ([]NormalizedEvent, error) {
	jp, err := s.journalPath(workspace, sessionID)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	f, err := os.Open(jp)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []NormalizedEvent{}, nil
		}
		return nil, fmt.Errorf("open journal %s: %w", jp, err)
	}
	defer f.Close()

	out := []NormalizedEvent{}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), MaxScannerBufferBytes)
	for scanner.Scan() {
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var ev NormalizedEvent
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			continue
		}
		if ev.Seq > afterSeq {
			out = append(out, ev)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan journal %s: %w", jp, err)
	}
	return out, nil
}

// LastSeq returns the highest persisted event sequence number for a session (0 if none).
func (s *Store) LastSeq(workspace, sessionID string) (int64, error) {
	events, err := s.ReadEvents(workspace, sessionID, 0)
	if err != nil {
		return 0, err
	}
	var maxSeq int64
	for _, ev := range events {
		if ev.Seq > maxSeq {
			maxSeq = ev.Seq
		}
	}
	return maxSeq, nil
}

// RecordTurnMetrics idempotently upserts a TurnMetrics record keyed by <sessionId>:<turnId>.
func (s *Store) RecordTurnMetrics(m TurnMetrics) error {
	if err := ValidateSessionID(m.SessionID); err != nil {
		return err
	}
	if strings.TrimSpace(m.TurnID) == "" {
		return fmt.Errorf("%w: turnId cannot be empty", ErrInvalidInput)
	}
	if err := ValidateWorkspace(m.Workspace); err != nil {
		return err
	}
	if _, err := ValidateAgentKind(string(m.Agent)); err != nil {
		return err
	}
	if m.Timestamp.IsZero() {
		m.Timestamp = s.now()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	mf, err := s.loadMetricsLocked()
	if err != nil {
		return err
	}
	key := m.SessionID + ":" + m.TurnID
	mf.Turns[key] = m
	return s.saveMetricsLocked(mf)
}

// LoadTurnMetrics returns a copy of all persisted per-turn metrics keyed by <sessionId>:<turnId>.
func (s *Store) LoadTurnMetrics() (map[string]TurnMetrics, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mf, err := s.loadMetricsLocked()
	if err != nil {
		return nil, err
	}
	out := make(map[string]TurnMetrics, len(mf.Turns))
	for k, v := range mf.Turns {
		out[k] = v
	}
	return out, nil
}

// SessionTurnMetrics returns all persisted turns belonging to sessionID.
func (s *Store) SessionTurnMetrics(sessionID string) ([]TurnMetrics, error) {
	if err := ValidateSessionID(sessionID); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	mf, err := s.loadMetricsLocked()
	if err != nil {
		return nil, err
	}
	var out []TurnMetrics
	prefix := sessionID + ":"
	for k, v := range mf.Turns {
		if strings.HasPrefix(k, prefix) || v.SessionID == sessionID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Timestamp.Equal(out[j].Timestamp) {
			return out[i].Timestamp.Before(out[j].Timestamp)
		}
		return out[i].TurnID < out[j].TurnID
	})
	return out, nil
}

// QueryMetrics aggregates persisted per-turn metrics filtered by optional workspace,
// optional agent kind, and rolling days window (days <= 0 means all time).
func (s *Store) QueryMetrics(workspace string, agent AgentKind, days int) (MetricsSummary, error) {
	ws := strings.TrimSpace(workspace)
	if ws != "" {
		if err := ValidateWorkspace(ws); err != nil {
			return MetricsSummary{}, err
		}
	}
	var filterAgent AgentKind
	if strings.TrimSpace(string(agent)) != "" {
		validated, err := ValidateAgentKind(string(agent))
		if err != nil {
			return MetricsSummary{}, err
		}
		filterAgent = validated
	}
	if days < 0 {
		days = 0
	}

	s.mu.Lock()
	mf, err := s.loadMetricsLocked()
	now := s.now()
	s.mu.Unlock()
	if err != nil {
		return MetricsSummary{}, err
	}

	var cutoff time.Time
	if days > 0 {
		cutoff = now.Add(-time.Duration(days) * 24 * time.Hour)
	}

	summary := MetricsSummary{
		Days:        days,
		ByAgent:     make(map[AgentKind]MetricsBucket),
		ByWorkspace: make(map[string]MetricsBucket),
	}

	totalSessions := make(map[string]struct{})
	agentSessions := make(map[AgentKind]map[string]struct{})
	wsSessions := make(map[string]map[string]struct{})

	for _, t := range mf.Turns {
		if ws != "" && t.Workspace != ws {
			continue
		}
		if filterAgent != "" && t.Agent != filterAgent {
			continue
		}
		if days > 0 && t.Timestamp.Before(cutoff) {
			continue
		}

		totalSessions[t.SessionID] = struct{}{}
		summary.TotalTurns++
		summary.InputTokens += t.InputTokens
		summary.OutputTokens += t.OutputTokens
		summary.CachedReadTokens += t.CachedReadTokens
		summary.ReasoningTokens += t.ReasoningTokens
		summary.DurationMS += t.DurationMS
		summary.ToolCalls += t.ToolCalls
		summary.ToolErrors += t.ToolErrors
		if t.CostReported {
			summary.CostUSD += t.CostUSD
			summary.CostReported = true
		}

		// ByAgent bucket.
		ab := summary.ByAgent[t.Agent]
		if agentSessions[t.Agent] == nil {
			agentSessions[t.Agent] = make(map[string]struct{})
		}
		agentSessions[t.Agent][t.SessionID] = struct{}{}
		ab.Turns++
		ab.InputTokens += t.InputTokens
		ab.OutputTokens += t.OutputTokens
		ab.CachedReadTokens += t.CachedReadTokens
		ab.ReasoningTokens += t.ReasoningTokens
		ab.DurationMS += t.DurationMS
		ab.ToolCalls += t.ToolCalls
		ab.ToolErrors += t.ToolErrors
		ab.FilesChanged += t.FilesChanged
		ab.LinesAdded += t.LinesAdded
		ab.LinesRemoved += t.LinesRemoved
		if t.CostReported {
			ab.CostUSD += t.CostUSD
			ab.CostReported = true
		}
		summary.ByAgent[t.Agent] = ab

		// ByWorkspace bucket.
		wb := summary.ByWorkspace[t.Workspace]
		if wsSessions[t.Workspace] == nil {
			wsSessions[t.Workspace] = make(map[string]struct{})
		}
		wsSessions[t.Workspace][t.SessionID] = struct{}{}
		wb.Turns++
		wb.InputTokens += t.InputTokens
		wb.OutputTokens += t.OutputTokens
		wb.CachedReadTokens += t.CachedReadTokens
		wb.ReasoningTokens += t.ReasoningTokens
		wb.DurationMS += t.DurationMS
		wb.ToolCalls += t.ToolCalls
		wb.ToolErrors += t.ToolErrors
		wb.FilesChanged += t.FilesChanged
		wb.LinesAdded += t.LinesAdded
		wb.LinesRemoved += t.LinesRemoved
		if t.CostReported {
			wb.CostUSD += t.CostUSD
			wb.CostReported = true
		}
		summary.ByWorkspace[t.Workspace] = wb
	}

	summary.TotalSessions = len(totalSessions)
	for ak, set := range agentSessions {
		b := summary.ByAgent[ak]
		b.Sessions = len(set)
		summary.ByAgent[ak] = b
	}
	for w, set := range wsSessions {
		b := summary.ByWorkspace[w]
		b.Sessions = len(set)
		summary.ByWorkspace[w] = b
	}

	return summary, nil
}

func (s *Store) loadMetricsLocked() (*metricsFile, error) {
	p := s.metricsPath()
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &metricsFile{
				Version: 1,
				Turns:   map[string]TurnMetrics{},
			}, nil
		}
		return nil, fmt.Errorf("read agent metrics %s: %w", p, err)
	}
	var mf metricsFile
	if err := json.Unmarshal(data, &mf); err != nil {
		return nil, fmt.Errorf("parse agent metrics %s: %w", p, err)
	}
	if mf.Version == 0 {
		mf.Version = 1
	}
	if mf.Turns == nil {
		mf.Turns = map[string]TurnMetrics{}
	}
	return &mf, nil
}

func (s *Store) saveMetricsLocked(mf *metricsFile) error {
	if mf.Version == 0 {
		mf.Version = 1
	}
	if mf.Turns == nil {
		mf.Turns = map[string]TurnMetrics{}
	}
	data, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal agent metrics: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic(s.metricsPath(), data, 0o600)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("chmod directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".agent-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file %s: %w", tmpName, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename temp file to %s: %w", path, err)
	}
	tmpName = ""
	return nil
}

func capEventPayload(ev NormalizedEvent, maxBytes int) NormalizedEvent {
	out := ev
	if len(ev.Data) == 0 {
		return out
	}
	out.Data = capMap(ev.Data, maxBytes)
	return out
}

func capMap(m map[string]any, maxBytes int) map[string]any {
	res := make(map[string]any, len(m))
	for k, v := range m {
		res[k] = capValue(v, maxBytes)
	}
	return res
}

func capValue(v any, maxBytes int) any {
	switch tv := v.(type) {
	case string:
		if len(tv) > maxBytes {
			return tv[:maxBytes] + "\n...[truncated]"
		}
		return tv
	case map[string]any:
		return capMap(tv, maxBytes)
	case []any:
		cp := make([]any, len(tv))
		for i, item := range tv {
			cp[i] = capValue(item, maxBytes)
		}
		return cp
	default:
		return v
	}
}
