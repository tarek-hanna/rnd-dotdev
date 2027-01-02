package agent

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// AgentKind identifies one of the supported ACP-capable agent CLIs.
type AgentKind string

const (
	AgentOpenCode AgentKind = "opencode"
	AgentAgy      AgentKind = "agy"
	AgentCopilot  AgentKind = "copilot"
)

// SessionStatus represents the normalized lifecycle state of an agent session.
type SessionStatus string

const (
	StatusStarting        SessionStatus = "starting"
	StatusIdle            SessionStatus = "idle"
	StatusWorking         SessionStatus = "working"
	StatusWaitingApproval SessionStatus = "waiting_approval"
	StatusWaitingInput    SessionStatus = "waiting_input"
	StatusFailed          SessionStatus = "failed"
	StatusArchived        SessionStatus = "archived"
)

// Normalized event type names emitted to journals and SSE subscribers.
const (
	EventSessionStatus       = "session.status"
	EventMessageDelta        = "message.delta"
	EventMessageComplete     = "message.complete"
	EventToolStart           = "tool.start"
	EventToolUpdate          = "tool.update"
	EventToolDone            = "tool.done"
	EventPermissionRequest   = "permission.request"
	EventPermissionResolved  = "permission.resolved"
	EventElicitationRequest  = "elicitation.request"
	EventElicitationResolved = "elicitation.resolved"
	EventMetricsTurn         = "metrics.turn"
	EventConfigUpdated       = "config.updated"
	EventError               = "error"
)

// Usage normalization modes returned by Driver.ParseUsage.
const (
	UsageModeDelta      = "delta"
	UsageModeCumulative = "cumulative"
)

// Sentinel errors returned by the agent control plane.
var (
	ErrInvalidInput = errors.New("invalid input")
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("conflict")
	ErrLimitReached = errors.New("limit reached")
)

var (
	validSessionIDRe = regexp.MustCompile(`^[a-f0-9]{16}$`)
	validWorkspaceRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
)

// AllAgentKinds returns the canonical ordered list of supported agent kinds.
func AllAgentKinds() []AgentKind {
	return []AgentKind{AgentOpenCode, AgentAgy, AgentCopilot}
}

// ValidateAgentKind parses and validates an agent identifier against the strict allowlist.
func ValidateAgentKind(raw string) (AgentKind, error) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	switch AgentKind(norm) {
	case AgentOpenCode, AgentAgy, AgentCopilot:
		return AgentKind(norm), nil
	default:
		return "", fmt.Errorf("%w: unsupported agent %q (supported: opencode, agy, copilot)", ErrInvalidInput, raw)
	}
}

// ValidateSessionID verifies that id matches the 16-char lowercase hex format.
func ValidateSessionID(id string) error {
	if !validSessionIDRe.MatchString(id) {
		return fmt.Errorf("%w: invalid session id %q", ErrInvalidInput, id)
	}
	return nil
}

// ValidateWorkspace verifies that workspace is a safe dotdev workspace identifier.
func ValidateWorkspace(workspace string) error {
	if workspace == "" || strings.Contains(workspace, "..") || strings.ContainsAny(workspace, `/\`) || !validWorkspaceRe.MatchString(workspace) {
		return fmt.Errorf("%w: invalid workspace name %q", ErrInvalidInput, workspace)
	}
	return nil
}

// ValidateWorkdir cleans and verifies that workdir resolves to /workspace or a descendant,
// rejecting traversal segments, backslashes, control characters, and whitespace injection.
func ValidateWorkdir(workdir string) (string, error) {
	if workdir == "" {
		return "/workspace", nil
	}
	if strings.TrimSpace(workdir) != workdir {
		return "", fmt.Errorf("%w: workdir cannot have leading or trailing whitespace", ErrInvalidInput)
	}
	for _, r := range workdir {
		if unicode.IsControl(r) || r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f' || r == 0 {
			return "", fmt.Errorf("%w: workdir contains invalid control or whitespace character", ErrInvalidInput)
		}
	}
	if strings.ContainsRune(workdir, '\\') {
		return "", fmt.Errorf("%w: workdir cannot contain backslashes", ErrInvalidInput)
	}
	if !strings.HasPrefix(workdir, "/") {
		return "", fmt.Errorf("%w: workdir must be an absolute path under /workspace", ErrInvalidInput)
	}
	for _, seg := range strings.Split(workdir, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: workdir cannot contain '..' traversal segments", ErrInvalidInput)
		}
	}
	cleaned := path.Clean(workdir)
	if cleaned != "/workspace" && !strings.HasPrefix(cleaned, "/workspace/") {
		return "", fmt.Errorf("%w: workdir %q must be /workspace or a descendant", ErrInvalidInput, workdir)
	}
	return cleaned, nil
}

// NeedsAttention reports whether the session is blocked waiting on human interaction.
func (s SessionStatus) NeedsAttention() bool {
	return s == StatusWaitingApproval || s == StatusWaitingInput
}

// NormalizedEvent is a single host-persisted, seq-numbered event in a session journal/stream.
type NormalizedEvent struct {
	Seq       int64          `json:"seq"`
	Type      string         `json:"type"`
	Timestamp time.Time      `json:"timestamp"`
	TurnID    string         `json:"turnId,omitempty"`
	Data      map[string]any `json:"data,omitempty"`
}

// PermissionOption describes a single selectable choice on an ACP permission request.
type PermissionOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"`
}

// PendingPermission describes an in-flight ACP session/request_permission prompt.
type PendingPermission struct {
	RequestID  string             `json:"requestId"`
	TurnID     string             `json:"turnId,omitempty"`
	ToolCallID string             `json:"toolCallId,omitempty"`
	Kind       string             `json:"kind"`
	ReadOnly   bool               `json:"readOnly,omitempty"`
	Summary    string             `json:"summary"`
	Command    string             `json:"command,omitempty"`
	Diff       string             `json:"diff,omitempty"`
	Options    []PermissionOption `json:"options"`
	CreatedAt  time.Time          `json:"createdAt"`
}

// PendingElicitation describes an in-flight ACP elicitation/create request.
type PendingElicitation struct {
	RequestID string         `json:"requestId"`
	TurnID    string         `json:"turnId,omitempty"`
	Message   string         `json:"message"`
	Schema    map[string]any `json:"schema,omitempty"`
	CreatedAt time.Time      `json:"createdAt"`
}

// ConfigChoice represents a selectable value for an ACP session config option.
type ConfigChoice struct {
	Value       string `json:"value"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// ConfigOption represents an ACP-advertised session configuration option (model, mode, tier, etc.).
type ConfigOption struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Category string         `json:"category,omitempty"`
	Value    string         `json:"value"`
	Options  []ConfigChoice `json:"options,omitempty"`
}

// TurnMetrics stores normalized numeric usage & activity metrics for a single (sessionId, turnId).
type TurnMetrics struct {
	SessionID        string    `json:"sessionId"`
	TurnID           string    `json:"turnId"`
	Workspace        string    `json:"workspace"`
	Agent            AgentKind `json:"agent"`
	Model            string    `json:"model,omitempty"`
	Timestamp        time.Time `json:"timestamp"`
	InputTokens      int64     `json:"inputTokens"`
	OutputTokens     int64     `json:"outputTokens"`
	CachedReadTokens int64     `json:"cachedReadTokens"`
	ReasoningTokens  int64     `json:"reasoningTokens"`
	ContextUsed      int64     `json:"contextUsed"`
	ContextLimit     int64     `json:"contextLimit"`
	CostUSD          float64   `json:"costUsd"`
	CostReported     bool      `json:"costReported"`
	DurationMS       int64     `json:"durationMs"`
	ToolCalls        int       `json:"toolCalls"`
	ToolErrors       int       `json:"toolErrors"`
	FilesChanged     int       `json:"filesChanged"`
	LinesAdded       int       `json:"linesAdded"`
	LinesRemoved     int       `json:"linesRemoved"`
}

// SessionMetrics aggregates usage & activity totals across all turns of a session.
type SessionMetrics struct {
	Turns            int            `json:"turns"`
	InputTokens      int64          `json:"inputTokens"`
	OutputTokens     int64          `json:"outputTokens"`
	CachedReadTokens int64          `json:"cachedReadTokens"`
	ReasoningTokens  int64          `json:"reasoningTokens"`
	ContextUsed      int64          `json:"contextUsed"`
	ContextLimit     int64          `json:"contextLimit"`
	CostUSD          float64        `json:"costUsd"`
	CostReported     bool           `json:"costReported"`
	DurationMS       int64          `json:"durationMs"`
	ToolCalls        int            `json:"toolCalls"`
	ToolErrors       int            `json:"toolErrors"`
	ToolCounts       map[string]int `json:"toolCounts,omitempty"`
}

// ModeBypassPermissions is the host-managed mode value that auto-approves all
// tool permission requests for the session (and launches agy with
// --dangerously-skip-permissions).
const ModeBypassPermissions = "dangerously-skip-permissions"

// SessionSummary is the host-persisted summary returned in list endpoints and fleet events.
type SessionSummary struct {
	ID                  string         `json:"id"`
	Workspace           string         `json:"workspace"`
	Agent               AgentKind      `json:"agent"`
	NativeSessionID     string         `json:"nativeSessionId,omitempty"`
	Title               string         `json:"title"`
	Workdir             string         `json:"workdir"`
	Model               string         `json:"model,omitempty"`
	Mode                string         `json:"mode,omitempty"`
	AutoApprove         bool           `json:"autoApprove,omitempty"`
	Status              SessionStatus  `json:"status"`
	SupportsSteering    bool           `json:"supportsSteering"`
	PendingApprovals    int            `json:"pendingApprovals"`
	PendingElicitations int            `json:"pendingElicitations"`
	Metrics             SessionMetrics `json:"metrics"`
	CreatedAt           time.Time      `json:"createdAt"`
	UpdatedAt           time.Time      `json:"updatedAt"`
	ArchivedAt          *time.Time     `json:"archivedAt,omitempty"`
	LastError           string         `json:"lastError,omitempty"`
	NeedsLogin          bool           `json:"needsLogin,omitempty"`
	LoginCommand        string         `json:"loginCommand,omitempty"`
}

// SessionDetail extends SessionSummary with full event journal, pending prompts, and config options.
type SessionDetail struct {
	SessionSummary
	Events                 []NormalizedEvent    `json:"events"`
	PendingPermissions     []PendingPermission  `json:"pendingPermissions"`
	PendingElicitationList []PendingElicitation `json:"pendingElicitations"`
	ConfigOptions          []ConfigOption       `json:"configOptions"`
	ResumeCommand          string               `json:"resumeCommand,omitempty"`
}

// MetricsBucket aggregates metrics for a single agent kind or workspace.
type MetricsBucket struct {
	Sessions         int     `json:"sessions"`
	Turns            int     `json:"turns"`
	InputTokens      int64   `json:"inputTokens"`
	OutputTokens     int64   `json:"outputTokens"`
	CachedReadTokens int64   `json:"cachedReadTokens"`
	ReasoningTokens  int64   `json:"reasoningTokens"`
	CostUSD          float64 `json:"costUsd"`
	CostReported     bool    `json:"costReported"`
	DurationMS       int64   `json:"durationMs"`
	ToolCalls        int     `json:"toolCalls"`
	ToolErrors       int     `json:"toolErrors"`
	FilesChanged     int     `json:"filesChanged"`
	LinesAdded       int     `json:"linesAdded"`
	LinesRemoved     int     `json:"linesRemoved"`
}

// MetricsSummary is returned by GET /api/agents/metrics.
type MetricsSummary struct {
	Days             int                         `json:"days"`
	TotalSessions    int                         `json:"totalSessions"`
	TotalTurns       int                         `json:"totalTurns"`
	InputTokens      int64                       `json:"inputTokens"`
	OutputTokens     int64                       `json:"outputTokens"`
	CachedReadTokens int64                       `json:"cachedReadTokens"`
	ReasoningTokens  int64                       `json:"reasoningTokens"`
	CostUSD          float64                     `json:"costUsd"`
	CostReported     bool                        `json:"costReported"`
	DurationMS       int64                       `json:"durationMs"`
	ToolCalls        int                         `json:"toolCalls"`
	ToolErrors       int                         `json:"toolErrors"`
	ByAgent          map[AgentKind]MetricsBucket `json:"byAgent"`
	ByWorkspace      map[string]MetricsBucket    `json:"byWorkspace"`
}

// DiffResponse is returned by GET /api/workspaces/{name}/agents/sessions/{id}/diff.
type DiffResponse struct {
	Workdir      string `json:"workdir"`
	Status       string `json:"status"`
	Diff         string `json:"diff"`
	Truncated    bool   `json:"truncated"`
	FilesChanged int    `json:"filesChanged"`
	LinesAdded   int    `json:"linesAdded"`
	LinesRemoved int    `json:"linesRemoved"`
}

// LaunchRequest is the request payload for launching or resuming an ACP session.
type LaunchRequest struct {
	Agent          string `json:"agent"`
	Title          string `json:"title,omitempty"`
	Workdir        string `json:"workdir,omitempty"`
	Model          string `json:"model,omitempty"`
	Prompt         string `json:"prompt,omitempty"`
	ResumeNativeID string `json:"resumeNativeId,omitempty"`
	AutoApprove    bool   `json:"autoApprove,omitempty"`
}

// PromptRequest is the request payload for sending a prompt or steering message.
type PromptRequest struct {
	Prompt string `json:"prompt"`
	Steer  bool   `json:"steer,omitempty"`
}

// PermissionDecision is the request payload for resolving a pending permission request.
type PermissionDecision struct {
	OptionID string `json:"optionId,omitempty"`
	Decision string `json:"decision,omitempty"`
}

// ElicitationResponse is the request payload for resolving a pending elicitation request.
type ElicitationResponse struct {
	Action  string         `json:"action"`
	Content map[string]any `json:"content,omitempty"`
}

// ConfigUpdateRequest is the request payload for updating an ACP config option.
type ConfigUpdateRequest struct {
	ConfigID string `json:"configId"`
	Value    string `json:"value"`
}

// ListSessionsFilter filters sessions returned by Manager.ListSessions.
type ListSessionsFilter struct {
	Workspace       string
	Agent           AgentKind
	Status          SessionStatus
	IncludeArchived bool
}

// FleetEvent is emitted on the fleet-wide SSE stream when session state or metrics change.
type FleetEvent struct {
	Type                  string          `json:"type"`
	Timestamp             time.Time       `json:"timestamp"`
	Workspace             string          `json:"workspace,omitempty"`
	SessionID             string          `json:"sessionId,omitempty"`
	Session               *SessionSummary `json:"session,omitempty"`
	PendingAttentionCount int             `json:"pendingAttentionCount"`
}

// DiscoveredSession describes a native CLI session returned by ACP `session/list`.
type DiscoveredSession struct {
	Workspace       string    `json:"workspace"`
	Agent           AgentKind `json:"agent"`
	NativeSessionID string    `json:"nativeSessionId"`
	Title           string    `json:"title"`
	Workdir         string    `json:"workdir"`
	UpdatedAt       time.Time `json:"updatedAt"`
	TrackedID       string    `json:"trackedId,omitempty"`
}

// DiscoverResult is returned by Manager.DiscoverSessions and GET /api/workspaces/{name}/agents/discover.
type DiscoverResult struct {
	Sessions []DiscoveredSession `json:"sessions"`
	Errors   map[string]string   `json:"errors,omitempty"`
}
