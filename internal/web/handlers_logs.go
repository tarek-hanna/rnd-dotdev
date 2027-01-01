package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

func (s *Server) handleLogsStream(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	lines := 100
	if rawLines := strings.TrimSpace(q.Get("lines")); rawLines != "" {
		parsed, err := strconv.Atoi(rawLines)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "lines must be an integer")
			return
		}
		lines = parsed
	}

	source := strings.TrimSpace(q.Get("source"))
	if source == "" {
		source = "all"
	}

	opts := LogsStreamOptions{
		Workspace: strings.TrimSpace(q.Get("workspace")),
		Source:    source,
		Level:     strings.TrimSpace(q.Get("level")),
		Lines:     lines,
		Since:     strings.TrimSpace(q.Get("since")),
	}
	if err := ValidateLogsOptions(opts); err != nil {
		writeServiceError(w, err)
		return
	}

	claims := sessionClaimsFromContext(r.Context())

	// Subscribe to both global and per-session revocation notifications before
	// re-verifying the session so a concurrent RevokeAll or RevokeSession cannot
	// slip between auth middleware and streaming.
	revCh := s.auth.RevocationNotify()
	var sessRevCh <-chan struct{}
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

	var (
		streamCtx    context.Context
		cancelStream context.CancelFunc
	)
	if claims != nil && claims.ExpiresAt > 0 {
		streamCtx, cancelStream = context.WithDeadline(r.Context(), time.Unix(claims.ExpiresAt, 0))
	} else {
		streamCtx, cancelStream = context.WithCancel(r.Context())
	}
	defer cancelStream()

	sse := newSSEWriter(w)
	sse.startHeaders()

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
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
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(s.sseKeepalive)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-streamCtx.Done():
				return
			case <-ticker.C:
				sse.writePing()
			}
		}
	}()

	stdoutW := newSSELineWriter(sse, "stdout")
	stderrW := newSSELineWriter(sse, "stderr")

	err := s.svc.StreamLogs(streamCtx, opts, stdoutW, stderrW)
	stdoutW.Flush()
	stderrW.Flush()

	close(done)
	wg.Wait()

	if err != nil && streamCtx.Err() == nil {
		sse.writeEvent("error", map[string]string{"error": err.Error()})
		return
	}
	if streamCtx.Err() == nil {
		sse.writeEvent("done", map[string]string{"status": "ok"})
	}
}
