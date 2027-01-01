package web

import (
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

	sse := newSSEWriter(w)
	sse.startHeaders()

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(s.sseKeepalive)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-r.Context().Done():
				return
			case <-ticker.C:
				sse.writePing()
			}
		}
	}()

	stdoutW := newSSELineWriter(sse, "stdout")
	stderrW := newSSELineWriter(sse, "stderr")

	err := s.svc.StreamLogs(r.Context(), opts, stdoutW, stderrW)
	stdoutW.Flush()
	stderrW.Flush()

	close(done)
	wg.Wait()

	if err != nil && r.Context().Err() == nil {
		sse.writeEvent("error", map[string]string{"error": err.Error()})
		return
	}
	if r.Context().Err() == nil {
		sse.writeEvent("done", map[string]string{"status": "ok"})
	}
}
