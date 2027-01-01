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

func (s *Server) handleStopAllWorkspaces(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.StopAllWorkspaces(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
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
		return s.svc.RebuildWorkspace(ctx, name, out)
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
	if !acceptsEventStream(r) {
		var buf bytes.Buffer
		if err := fn(r.Context(), &buf); err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, ActionResult{
			Status: "ok",
			Output: buf.String(),
		})
		return
	}

	sse := newSSEWriter(w)
	sse.startHeaders()

	lw := newSSELineWriter(sse, "stdout")
	err := fn(r.Context(), lw)
	lw.Flush()

	if err != nil {
		sse.writeEvent("error", map[string]string{"error": err.Error()})
		return
	}
	sse.writeEvent("done", map[string]string{"status": "ok"})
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
