package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"dotdev/internal/agent"
)

func (s *Server) handleListWorkspaces(w http.ResponseWriter, r *http.Request) {
	items, err := s.svc.ListWorkspaces(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if items == nil {
		items = []WorkspaceSummary{}
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleGetWorkspace(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := ValidateWorkspaceName(name); err != nil {
		writeServiceError(w, err)
		return
	}
	detail, err := s.svc.GetWorkspace(r.Context(), name)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) closeWorkspaceAgents(name string) {
	if s.agents != nil {
		s.agents.CloseWorkspace(name)
	}
}

func (s *Server) closeAllWorkspaceAgents() {
	if s.agents == nil {
		return
	}
	sessions, _, err := s.agents.ListSessions(agent.ListSessionsFilter{IncludeArchived: true})
	if err != nil {
		return
	}
	seen := make(map[string]struct{}, len(sessions))
	for _, sess := range sessions {
		if _, ok := seen[sess.Workspace]; ok {
			continue
		}
		seen[sess.Workspace] = struct{}{}
		s.agents.CloseWorkspace(sess.Workspace)
	}
}

func (s *Server) handleStopAllWorkspaces(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.StopAllWorkspaces(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if !s.hasLifecycleHook {
		s.closeAllWorkspaceAgents()
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleStartWorkspace(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := ValidateWorkspaceName(name); err != nil {
		writeServiceError(w, err)
		return
	}
	s.runStreamableAction(w, r, func(ctx context.Context, out io.Writer) error {
		return s.svc.StartWorkspace(ctx, name, out)
	})
}

func (s *Server) handleStopWorkspace(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := ValidateWorkspaceName(name); err != nil {
		writeServiceError(w, err)
		return
	}
	if err := s.svc.StopWorkspace(r.Context(), name); err != nil {
		writeServiceError(w, err)
		return
	}
	if !s.hasLifecycleHook {
		s.closeWorkspaceAgents(name)
	}
	writeJSON(w, http.StatusOK, ActionResult{
		Status:  "ok",
		Message: fmt.Sprintf("workspace %q stopped", name),
	})
}

func (s *Server) handleRestartWorkspace(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := ValidateWorkspaceName(name); err != nil {
		writeServiceError(w, err)
		return
	}
	if err := s.svc.RestartWorkspace(r.Context(), name); err != nil {
		writeServiceError(w, err)
		return
	}
	if !s.hasLifecycleHook {
		s.closeWorkspaceAgents(name)
	}
	writeJSON(w, http.StatusOK, ActionResult{
		Status:  "ok",
		Message: fmt.Sprintf("workspace %q restarted", name),
	})
}

func (s *Server) handleRebuildWorkspace(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := ValidateWorkspaceName(name); err != nil {
		writeServiceError(w, err)
		return
	}
	s.runStreamableAction(w, r, func(ctx context.Context, out io.Writer) error {
		err := s.svc.RebuildWorkspace(ctx, name, out)
		if err == nil && !s.hasLifecycleHook {
			s.closeWorkspaceAgents(name)
		}
		return err
	})
}

func (s *Server) handleOpenEditor(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := ValidateWorkspaceName(name); err != nil {
		writeServiceError(w, err)
		return
	}
	target := r.PathValue("target")
	if err := ValidateEditorTarget(target); err != nil {
		writeServiceError(w, err)
		return
	}
	if err := s.svc.OpenEditor(r.Context(), name, target); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ActionResult{
		Status:  "ok",
		Message: fmt.Sprintf("opened %s for workspace %q", target, name),
	})
}

func acceptsEventStream(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream")
}

func (s *Server) runStreamableAction(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, out io.Writer) error) {
	actionCtx := s.baseCtx
	if actionCtx == nil {
		actionCtx = context.Background()
	}

	if !acceptsEventStream(r) {
		type actionOutcome struct {
			output string
			err    error
		}
		resCh := make(chan actionOutcome, 1)
		go func() {
			var buf bytes.Buffer
			err := fn(actionCtx, &buf)
			resCh <- actionOutcome{output: buf.String(), err: err}
		}()

		select {
		case <-r.Context().Done():
			return
		case res := <-resCh:
			if res.err != nil {
				writeServiceError(w, res.err)
				return
			}
			writeJSON(w, http.StatusOK, ActionResult{
				Status: "ok",
				Output: res.output,
			})
			return
		}
	}

	var (
		revCh     <-chan struct{}
		sessRevCh <-chan struct{}
		expiryCh  <-chan time.Time
	)
	claims := sessionClaimsFromContext(r.Context())
	if s.auth != nil {
		// Subscribe to both global and per-session revocation notifications before
		// re-verifying the session so a concurrent revocation cannot slip between
		// auth middleware and streaming.
		revCh = s.auth.RevocationNotify()
		if claims != nil && claims.SessionID != "" {
			sessRevCh = s.auth.SessionRevocationNotify(claims.SessionID)
		}
		verifiedClaims, ok := s.auth.VerifySession(r)
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if claims == nil {
			claims = verifiedClaims
			if claims.SessionID != "" {
				sessRevCh = s.auth.SessionRevocationNotify(claims.SessionID)
			}
		}
	}
	if claims != nil && claims.ExpiresAt > 0 {
		remaining := time.Until(time.Unix(claims.ExpiresAt, 0))
		if remaining <= 0 {
			writeJSONError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		timer := time.NewTimer(remaining)
		defer timer.Stop()
		expiryCh = timer.C
	}

	sse := newSSEWriter(w)
	sse.startHeaders()

	lw := newDetachableLineWriter()
	errCh := make(chan error, 1)
	go func() {
		err := fn(actionCtx, lw)
		lw.FlushAndClose()
		errCh <- err
	}()

	ticker := time.NewTicker(s.sseKeepalive)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			lw.Detach()
			return
		case <-revCh:
			lw.Detach()
			return
		case <-sessRevCh:
			lw.Detach()
			return
		case <-expiryCh:
			lw.Detach()
			return
		case line, ok := <-lw.ch:
			if !ok {
				err := <-errCh
				if err != nil {
					sse.writeEvent("error", map[string]string{"error": err.Error()})
					return
				}
				sse.writeEvent("done", map[string]string{"status": "ok"})
				return
			}
			sse.writeEvent("log", map[string]string{
				"stream": "stdout",
				"line":   line,
			})
		case <-ticker.C:
			sse.writePing()
		}
	}
}

type detachableLineWriter struct {
	mu       sync.Mutex
	closed   bool
	detached bool
	detachCh chan struct{}
	ch       chan string
	buf      bytes.Buffer
}

func newDetachableLineWriter() *detachableLineWriter {
	return &detachableLineWriter{
		detachCh: make(chan struct{}),
		ch:       make(chan string, 128),
	}
}

func (dw *detachableLineWriter) Write(p []byte) (int, error) {
	var lines []string
	dw.mu.Lock()
	if dw.detached || dw.closed {
		dw.mu.Unlock()
		return len(p), nil
	}
	dw.buf.Write(p)
	for {
		data := dw.buf.Bytes()
		idx := bytes.IndexByte(data, '\n')
		if idx < 0 {
			break
		}
		lines = append(lines, strings.TrimRight(string(data[:idx]), "\r"))
		dw.buf.Next(idx + 1)
	}
	dw.mu.Unlock()

	for _, line := range lines {
		select {
		case dw.ch <- line:
		case <-dw.detachCh:
			return len(p), nil
		}
	}
	return len(p), nil
}

func (dw *detachableLineWriter) FlushAndClose() {
	var rem string
	dw.mu.Lock()
	if dw.closed {
		dw.mu.Unlock()
		return
	}
	if !dw.detached && dw.buf.Len() > 0 {
		rem = strings.TrimRight(dw.buf.String(), "\r")
		dw.buf.Reset()
	}
	dw.closed = true
	dw.mu.Unlock()

	if rem != "" {
		select {
		case dw.ch <- rem:
		case <-dw.detachCh:
		}
	}
	close(dw.ch)
}

func (dw *detachableLineWriter) Detach() {
	dw.mu.Lock()
	if !dw.detached {
		dw.detached = true
		dw.buf.Reset()
		close(dw.detachCh)
	}
	dw.mu.Unlock()
}

type sseWriter struct {
	mu      sync.Mutex
	w       http.ResponseWriter
	flusher http.Flusher
}

func newSSEWriter(w http.ResponseWriter) *sseWriter {
	flusher, _ := w.(http.Flusher)
	return &sseWriter{
		w:       w,
		flusher: flusher,
	}
}

func (sw *sseWriter) startHeaders() {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	h := sw.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	sw.w.WriteHeader(http.StatusOK)
	if sw.flusher != nil {
		sw.flusher.Flush()
	}
}

func (sw *sseWriter) writeEvent(event string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	sw.mu.Lock()
	defer sw.mu.Unlock()
	_, _ = fmt.Fprintf(sw.w, "event: %s\ndata: %s\n\n", event, data)
	if sw.flusher != nil {
		sw.flusher.Flush()
	}
}

func (sw *sseWriter) writePing() {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	_, _ = io.WriteString(sw.w, ": ping\n\n")
	if sw.flusher != nil {
		sw.flusher.Flush()
	}
}

type sseLineWriter struct {
	mu     sync.Mutex
	sse    *sseWriter
	stream string
	buf    bytes.Buffer
}

func newSSELineWriter(sse *sseWriter, stream string) *sseLineWriter {
	return &sseLineWriter{
		sse:    sse,
		stream: stream,
	}
}

func (lw *sseLineWriter) Write(p []byte) (int, error) {
	lw.mu.Lock()
	defer lw.mu.Unlock()

	lw.buf.Write(p)
	for {
		data := lw.buf.Bytes()
		idx := bytes.IndexByte(data, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimRight(string(data[:idx]), "\r")
		lw.buf.Next(idx + 1)
		lw.sse.writeEvent("log", map[string]string{
			"stream": lw.stream,
			"line":   line,
		})
	}
	return len(p), nil
}

func (lw *sseLineWriter) Flush() {
	lw.mu.Lock()
	defer lw.mu.Unlock()

	if lw.buf.Len() == 0 {
		return
	}
	line := strings.TrimRight(lw.buf.String(), "\r")
	lw.buf.Reset()
	lw.sse.writeEvent("log", map[string]string{
		"stream": lw.stream,
		"line":   line,
	})
}
