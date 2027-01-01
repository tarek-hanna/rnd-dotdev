package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"dotdev/internal/agent"
)

// AgentSessionsResponse is returned by GET /api/agents/sessions and
// GET /api/workspaces/{name}/agents/sessions.
type AgentSessionsResponse struct {
	Sessions              []agent.SessionSummary `json:"sessions"`
	PendingAttentionCount int                    `json:"pendingAttentionCount"`
}

// AgentPromptResponse is returned by POST /api/workspaces/{name}/agents/sessions/{id}/prompt.
type AgentPromptResponse struct {
	Status string `json:"status"`
	TurnID string `json:"turnId,omitempty"`
}

func (s *Server) requireAgents(w http.ResponseWriter) bool {
	if s.agents == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "agent manager unavailable")
		return false
	}
	return true
}

func (s *Server) handleListAgentSessions(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	filter, err := parseListSessionsFilter(r, "", false)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	sessions, pendingCount, err := s.agents.ListSessions(filter)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if sessions == nil {
		sessions = []agent.SessionSummary{}
	}
	writeJSON(w, http.StatusOK, AgentSessionsResponse{
		Sessions:              sessions,
		PendingAttentionCount: pendingCount,
	})
}

func (s *Server) handleListWorkspaceAgentSessions(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	name := r.PathValue("name")
	if err := agent.ValidateWorkspace(name); err != nil {
		writeServiceError(w, err)
		return
	}
	filter, err := parseListSessionsFilter(r, name, true)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	sessions, pendingCount, err := s.agents.ListSessions(filter)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if sessions == nil {
		sessions = []agent.SessionSummary{}
	}
	writeJSON(w, http.StatusOK, AgentSessionsResponse{
		Sessions:              sessions,
		PendingAttentionCount: pendingCount,
	})
}

func (s *Server) handleDiscoverAgentSessions(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	name := r.PathValue("name")
	if err := agent.ValidateWorkspace(name); err != nil {
		writeServiceError(w, err)
		return
	}
	var filterAgent agent.AgentKind
	if rawAgent := strings.TrimSpace(r.URL.Query().Get("agent")); rawAgent != "" {
		validated, err := agent.ValidateAgentKind(rawAgent)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		filterAgent = validated
	}
	res, err := s.agents.DiscoverSessions(r.Context(), name, filterAgent)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if res.Sessions == nil {
		res.Sessions = []agent.DiscoveredSession{}
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetAgentMetrics(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	q := r.URL.Query()
	workspace := strings.TrimSpace(q.Get("workspace"))
	rawAgent := strings.TrimSpace(q.Get("agent"))
	var agentKind agent.AgentKind
	if rawAgent != "" {
		validated, err := agent.ValidateAgentKind(rawAgent)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		agentKind = validated
	}

	days := 0
	if rawDays := strings.TrimSpace(q.Get("days")); rawDays != "" && !strings.EqualFold(rawDays, "all") {
		parsed, err := strconv.Atoi(rawDays)
		if err != nil || parsed < 0 {
			writeJSONError(w, http.StatusBadRequest, "days must be a non-negative integer or 'all'")
			return
		}
		days = parsed
	}

	summary, err := s.agents.QueryMetrics(workspace, agentKind, days)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, normalizeMetricsSummary(summary))
}

func (s *Server) handleLaunchAgentSession(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	name := r.PathValue("name")
	if err := agent.ValidateWorkspace(name); err != nil {
		writeServiceError(w, err)
		return
	}
	var req agent.LaunchRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	detail, err := s.agents.LaunchSession(s.baseCtx, name, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, normalizeSessionDetail(detail))
}

func (s *Server) handleGetAgentSession(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	name := r.PathValue("name")
	id := r.PathValue("id")
	afterSeq, err := parseAfterSeq(strings.TrimSpace(r.URL.Query().Get("afterSeq")), "afterSeq")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	detail, err := s.agents.GetSession(name, id, afterSeq)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, normalizeSessionDetail(detail))
}

func (s *Server) handlePromptAgentSession(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	name := r.PathValue("name")
	id := r.PathValue("id")
	var req agent.PromptRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.agents.SendPrompt(s.baseCtx, name, id, req); err != nil {
		writeServiceError(w, err)
		return
	}

	var turnID string
	if detail, err := s.agents.GetSession(name, id, 0); err == nil && detail != nil {
		for i := len(detail.Events) - 1; i >= 0; i-- {
			if detail.Events[i].TurnID != "" {
				turnID = detail.Events[i].TurnID
				break
			}
		}
	}

	writeJSON(w, http.StatusOK, AgentPromptResponse{
		Status: "ok",
		TurnID: turnID,
	})
}

func (s *Server) handleResolveAgentPermission(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	name := r.PathValue("name")
	id := r.PathValue("id")
	reqID := r.PathValue("reqId")
	var req agent.PermissionDecision
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.agents.ResolvePermission(r.Context(), name, id, reqID, req); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ActionResult{Status: "ok"})
}

func (s *Server) handleResolveAgentElicitation(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	name := r.PathValue("name")
	id := r.PathValue("id")
	reqID := r.PathValue("reqId")
	var req agent.ElicitationResponse
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.agents.ResolveElicitation(r.Context(), name, id, reqID, req); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ActionResult{Status: "ok"})
}

func (s *Server) handleCancelAgentTurn(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	name := r.PathValue("name")
	id := r.PathValue("id")
	if err := s.agents.CancelTurn(r.Context(), name, id); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ActionResult{Status: "ok"})
}

func (s *Server) handleUpdateAgentConfig(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	name := r.PathValue("name")
	id := r.PathValue("id")
	var req agent.ConfigUpdateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	detail, err := s.agents.SetConfigOption(r.Context(), name, id, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, normalizeSessionDetail(detail))
}

func (s *Server) handleGetAgentDiff(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	name := r.PathValue("name")
	id := r.PathValue("id")
	diff, err := s.agents.GetDiff(r.Context(), name, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, diff)
}

func (s *Server) handleDeleteAgentSession(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	name := r.PathValue("name")
	id := r.PathValue("id")
	purge := false
	if rawPurge := strings.TrimSpace(r.URL.Query().Get("purge")); rawPurge != "" {
		parsed, err := parseStrictBool(rawPurge)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "purge must be 'true' or 'false'")
			return
		}
		purge = parsed
	}
	if err := s.agents.ArchiveSession(r.Context(), name, id, purge); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ActionResult{Status: "ok"})
}

func (s *Server) handleAgentSessionStream(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	name := r.PathValue("name")
	id := r.PathValue("id")

	var (
		afterSeq int64
		err      error
	)
	if rawID := strings.TrimSpace(r.Header.Get("Last-Event-ID")); rawID != "" {
		afterSeq, err = parseAfterSeq(rawID, "Last-Event-ID")
	} else {
		afterSeq, err = parseAfterSeq(strings.TrimSpace(r.URL.Query().Get("afterSeq")), "afterSeq")
	}
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	streamCtx, cancelStream, ok := s.prepareAuthorizedSSEStream(w, r)
	if !ok {
		return
	}
	defer cancelStream()

	evCh, unsub, err := s.agents.SubscribeSession(name, id, afterSeq)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	defer unsub()

	sse := newSSEWriter(w)
	sse.startHeaders()

	ticker := time.NewTicker(s.sseKeepalive)
	defer ticker.Stop()

	for {
		select {
		case <-streamCtx.Done():
			return
		case ev, open := <-evCh:
			if !open || streamCtx.Err() != nil {
				return
			}
			sse.writeEventWithID(strconv.FormatInt(ev.Seq, 10), "event", ev)
		case <-ticker.C:
			if streamCtx.Err() != nil {
				return
			}
			sse.writePing()
		}
	}
}

func (s *Server) handleAgentFleetStream(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}

	streamCtx, cancelStream, ok := s.prepareAuthorizedSSEStream(w, r)
	if !ok {
		return
	}
	defer cancelStream()

	fleetCh, unsub := s.agents.SubscribeFleet()
	defer unsub()

	sse := newSSEWriter(w)
	sse.startHeaders()

	ticker := time.NewTicker(s.sseKeepalive)
	defer ticker.Stop()

	for {
		select {
		case <-streamCtx.Done():
			return
		case ev, open := <-fleetCh:
			if !open || streamCtx.Err() != nil {
				return
			}
			if _, pendingCount, err := s.agents.ListSessions(agent.ListSessionsFilter{}); err == nil {
				ev.PendingAttentionCount = pendingCount
			}
			sse.writeEvent("fleet", ev)
		case <-ticker.C:
			if streamCtx.Err() != nil {
				return
			}
			sse.writePing()
		}
	}
}

// prepareAuthorizedSSEStream follows the subscribe-before-reverify pattern from
// handleLogsStream so concurrent RevokeAll or RevokeSession calls cannot slip
// between auth middleware and SSE streaming, and cancels streamCtx immediately
// upon revocation or session expiry.
func (s *Server) prepareAuthorizedSSEStream(w http.ResponseWriter, r *http.Request) (context.Context, func(), bool) {
	claims := sessionClaimsFromContext(r.Context())

	revCh := s.auth.RevocationNotify()
	var sessRevCh <-chan struct{}
	if claims != nil && claims.SessionID != "" {
		sessRevCh = s.auth.SessionRevocationNotify(claims.SessionID)
	}
	verifiedClaims, ok := s.auth.VerifySession(r)
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "authentication required")
		return nil, nil, false
	}
	if claims == nil {
		claims = verifiedClaims
		if claims != nil && claims.SessionID != "" {
			sessRevCh = s.auth.SessionRevocationNotify(claims.SessionID)
			if _, stillOK := s.auth.VerifySession(r); !stillOK {
				writeJSONError(w, http.StatusUnauthorized, "authentication required")
				return nil, nil, false
			}
		}
	}

	var (
		streamCtx    context.Context
		cancelStream context.CancelFunc
	)
	if claims != nil && claims.ExpiresAt > 0 {
		deadline := time.Unix(claims.ExpiresAt, 0)
		if !deadline.After(time.Now()) {
			writeJSONError(w, http.StatusUnauthorized, "authentication required")
			return nil, nil, false
		}
		streamCtx, cancelStream = context.WithDeadline(r.Context(), deadline)
	} else {
		streamCtx, cancelStream = context.WithCancel(r.Context())
	}

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		select {
		case <-revCh:
			cancelStream()
		case <-sessRevCh:
			cancelStream()
		case <-streamCtx.Done():
		case <-done:
		}
	}()

	cleanup := func() {
		close(done)
		cancelStream()
		wg.Wait()
	}
	return streamCtx, cleanup, true
}

func (sw *sseWriter) writeEventWithID(id, event string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if id != "" {
		_, _ = fmt.Fprintf(sw.w, "id: %s\nevent: %s\ndata: %s\n\n", id, event, data)
	} else {
		_, _ = fmt.Fprintf(sw.w, "event: %s\ndata: %s\n\n", event, data)
	}
	if sw.flusher != nil {
		sw.flusher.Flush()
	}
}

func parseListSessionsFilter(r *http.Request, forcedWorkspace string, defaultIncludeArchived bool) (agent.ListSessionsFilter, error) {
	q := r.URL.Query()
	filter := agent.ListSessionsFilter{
		Workspace:       forcedWorkspace,
		IncludeArchived: defaultIncludeArchived,
	}
	if filter.Workspace == "" {
		filter.Workspace = strings.TrimSpace(q.Get("workspace"))
	}
	if rawAgent := strings.TrimSpace(q.Get("agent")); rawAgent != "" {
		validated, err := agent.ValidateAgentKind(rawAgent)
		if err != nil {
			return agent.ListSessionsFilter{}, err
		}
		filter.Agent = validated
	}
	if rawStatus := strings.TrimSpace(q.Get("status")); rawStatus != "" {
		status, err := validateAgentSessionStatus(rawStatus)
		if err != nil {
			return agent.ListSessionsFilter{}, err
		}
		filter.Status = status
		if status == agent.StatusArchived {
			filter.IncludeArchived = true
		}
	}
	if rawArchived := strings.TrimSpace(q.Get("archived")); rawArchived != "" {
		inc, err := parseStrictBool(rawArchived)
		if err != nil {
			return agent.ListSessionsFilter{}, fmt.Errorf("%w: archived must be 'true' or 'false'", agent.ErrInvalidInput)
		}
		filter.IncludeArchived = inc
	}
	return filter, nil
}

func validateAgentSessionStatus(raw string) (agent.SessionStatus, error) {
	norm := agent.SessionStatus(strings.ToLower(strings.TrimSpace(raw)))
	switch norm {
	case agent.StatusStarting,
		agent.StatusIdle,
		agent.StatusWorking,
		agent.StatusWaitingApproval,
		agent.StatusWaitingInput,
		agent.StatusFailed,
		agent.StatusArchived:
		return norm, nil
	default:
		return "", fmt.Errorf("%w: unsupported session status %q", agent.ErrInvalidInput, raw)
	}
}

func parseAfterSeq(raw, field string) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	parsed, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || parsed < 0 {
		return 0, fmt.Errorf("%s must be a non-negative integer", field)
	}
	return parsed, nil
}

func parseStrictBool(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean %q", raw)
	}
}

func normalizeSessionDetail(detail *agent.SessionDetail) *agent.SessionDetail {
	if detail == nil {
		return nil
	}
	if detail.Events == nil {
		detail.Events = []agent.NormalizedEvent{}
	}
	if detail.PendingPermissions == nil {
		detail.PendingPermissions = []agent.PendingPermission{}
	}
	if detail.PendingElicitationList == nil {
		detail.PendingElicitationList = []agent.PendingElicitation{}
	}
	if detail.ConfigOptions == nil {
		detail.ConfigOptions = []agent.ConfigOption{}
	}
	return detail
}

func normalizeMetricsSummary(sum agent.MetricsSummary) agent.MetricsSummary {
	if sum.ByAgent == nil {
		sum.ByAgent = map[agent.AgentKind]agent.MetricsBucket{}
	}
	if sum.ByWorkspace == nil {
		sum.ByWorkspace = map[string]agent.MetricsBucket{}
	}
	return sum
}
