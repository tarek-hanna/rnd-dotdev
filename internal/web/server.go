package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"dotdev/internal/agent"
)

const (
	csrfHeaderName      = "X-Dotdev-CSRF"
	csrfHeaderValue     = "1"
	maxJSONBodyBytes    = 1 << 20 // 1 MiB
	defaultSSEKeepalive = 15 * time.Second
	cspHeaderValue      = "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'"
)

type sessionContextKey struct{}

// Options configures a Mission Control HTTP Server instance.
type Options struct {
	Service          Service
	AgentManager     *agent.Manager
	Auth             *AuthManager
	SessionsPath     string
	ReadOnly         bool
	RemoteURL        string
	LocalURL         string
	EditorsAvailable *bool
	StaticFS         fs.FS
	SSEKeepalive     time.Duration
	BaseContext      context.Context
	OnRevoke         func(PairingCode)
}

// Server implements the Mission Control REST + SSE + SPA HTTP server.
type Server struct {
	svc              Service
	agents           *agent.Manager
	auth             *AuthManager
	readOnly         bool
	remoteURL        string
	localURL         string
	localHostURL     *url.URL
	editorsAvailable bool
	sseKeepalive     time.Duration
	baseCtx          context.Context
	onRevoke         func(PairingCode)
	hasLifecycleHook bool
	handler          http.Handler
}

// NewServer creates a fully wired Server with security middleware, auth,
// REST/SSE API handlers, and embedded SPA static serving.
func NewServer(opts Options) (*Server, error) {
	svc := opts.Service
	if svc == nil {
		svc = NewDefaultService()
	}
	agents := opts.AgentManager
	if agents == nil {
		if mgr, err := agent.NewManager(agent.ManagerOptions{}); err == nil {
			agents = mgr
		}
	}
	auth := opts.Auth
	if auth == nil {
		var err error
		if strings.TrimSpace(opts.SessionsPath) != "" {
			auth, err = NewAuthManagerWithStore(opts.SessionsPath)
		} else {
			auth, err = NewAuthManager()
		}
		if err != nil {
			return nil, err
		}
	}
	editors := detectHostEditors()
	if opts.EditorsAvailable != nil {
		editors = *opts.EditorsAvailable
	}
	staticFS := opts.StaticFS
	if staticFS == nil {
		staticFS = defaultDistFS()
	}
	keepalive := opts.SSEKeepalive
	if keepalive <= 0 {
		keepalive = defaultSSEKeepalive
	}
	baseCtx := opts.BaseContext
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	localURL := strings.TrimRight(strings.TrimSpace(opts.LocalURL), "/")
	var localHostURL *url.URL
	if localURL != "" {
		if u, err := url.Parse(localURL); err == nil && strings.EqualFold(u.Hostname(), "localhost") && u.Host != "" {
			localHostURL = u
		}
	}

	s := &Server{
		svc:              svc,
		agents:           agents,
		auth:             auth,
		readOnly:         opts.ReadOnly,
		remoteURL:        strings.TrimRight(strings.TrimSpace(opts.RemoteURL), "/"),
		localURL:         localURL,
		localHostURL:     localHostURL,
		editorsAvailable: editors,
		sseKeepalive:     keepalive,
		baseCtx:          baseCtx,
		onRevoke:         opts.OnRevoke,
	}
	if hooker, ok := svc.(sandboxLifecycleHooker); ok {
		hooker.SetBeforeSandboxReplace(s.closeWorkspaceAgents)
		s.hasLifecycleHook = true
	}

	mux := http.NewServeMux()

	// Auth routes.
	mux.HandleFunc("GET /api/auth/me", s.handleAuthMe)
	mux.HandleFunc("POST /api/auth/pair", s.handleAuthPair)
	mux.HandleFunc("POST /api/auth/logout", s.handleAuthLogout)
	mux.HandleFunc("POST /api/auth/pair-code", s.handleAuthPairCode)
	mux.HandleFunc("POST /api/auth/revoke-all", s.handleAuthRevokeAll)
	mux.HandleFunc("GET /api/auth/sessions", s.handleAuthSessions)
	mux.HandleFunc("DELETE /api/auth/sessions/{id}", s.handleAuthRevokeSession)

	// System routes.
	mux.HandleFunc("GET /api/system/info", s.handleSystemInfo)
	mux.HandleFunc("GET /api/system/doctor", s.handleSystemDoctor)

	// Workspace fleet & lifecycle routes.
	mux.HandleFunc("GET /api/workspaces", s.handleListWorkspaces)
	mux.HandleFunc("POST /api/workspaces/stop-all", s.handleStopAllWorkspaces)
	mux.HandleFunc("GET /api/workspaces/{name}", s.handleGetWorkspace)
	mux.HandleFunc("POST /api/workspaces/{name}/start", s.handleStartWorkspace)
	mux.HandleFunc("POST /api/workspaces/{name}/stop", s.handleStopWorkspace)
	mux.HandleFunc("POST /api/workspaces/{name}/restart", s.handleRestartWorkspace)
	mux.HandleFunc("POST /api/workspaces/{name}/rebuild", s.handleRebuildWorkspace)
	mux.HandleFunc("POST /api/workspaces/{name}/editor/{target}", s.handleOpenEditor)

	// Workspace ports routes.
	mux.HandleFunc("GET /api/workspaces/{name}/ports", s.handleListPorts)
	mux.HandleFunc("POST /api/workspaces/{name}/ports", s.handleExposePorts)
	mux.HandleFunc("DELETE /api/workspaces/{name}/ports/{port}", s.handleStopPort)

	// Logs SSE route.
	mux.HandleFunc("GET /api/logs/stream", s.handleLogsStream)

	// ACP Agent control plane routes.
	mux.HandleFunc("GET /api/agents/sessions", s.handleListAgentSessions)
	mux.HandleFunc("GET /api/agents/metrics", s.handleGetAgentMetrics)
	mux.HandleFunc("GET /api/agents/stream", s.handleAgentFleetStream)
	mux.HandleFunc("GET /api/workspaces/{name}/agents/discover", s.handleDiscoverAgentSessions)
	mux.HandleFunc("GET /api/workspaces/{name}/agents/sessions", s.handleListWorkspaceAgentSessions)
	mux.HandleFunc("POST /api/workspaces/{name}/agents/sessions", s.handleLaunchAgentSession)
	mux.HandleFunc("GET /api/workspaces/{name}/agents/sessions/{id}", s.handleGetAgentSession)
	mux.HandleFunc("GET /api/workspaces/{name}/agents/sessions/{id}/stream", s.handleAgentSessionStream)
	mux.HandleFunc("POST /api/workspaces/{name}/agents/sessions/{id}/prompt", s.handlePromptAgentSession)
	mux.HandleFunc("POST /api/workspaces/{name}/agents/sessions/{id}/permissions/{reqId}", s.handleResolveAgentPermission)
	mux.HandleFunc("POST /api/workspaces/{name}/agents/sessions/{id}/elicitations/{reqId}", s.handleResolveAgentElicitation)
	mux.HandleFunc("POST /api/workspaces/{name}/agents/sessions/{id}/cancel", s.handleCancelAgentTurn)
	mux.HandleFunc("PATCH /api/workspaces/{name}/agents/sessions/{id}/config", s.handleUpdateAgentConfig)
	mux.HandleFunc("GET /api/workspaces/{name}/agents/sessions/{id}/diff", s.handleGetAgentDiff)
	mux.HandleFunc("DELETE /api/workspaces/{name}/agents/sessions/{id}", s.handleDeleteAgentSession)

	// Profile routes.
	mux.HandleFunc("GET /api/profile", s.handleGetProfile)
	mux.HandleFunc("PUT /api/profile/git", s.handleUpdateGitIdentity)

	// Settings routes.
	mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	mux.HandleFunc("PUT /api/settings", s.handleUpdateSettings)
	mux.HandleFunc("POST /api/settings/allow-hosts", s.handleAddAllowHost)
	mux.HandleFunc("DELETE /api/settings/allow-hosts/{host}", s.handleRemoveAllowHost)

	// Unknown /api/* routes always return JSON 404 (never SPA index.html).
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSONError(w, http.StatusNotFound, "not found")
	})

	// Embedded SPA static files and client-side route fallback.
	mux.Handle("/", newSPAHandler(staticFS))

	s.handler = s.withMiddleware(mux)
	return s, nil
}

// Handler returns the root http.Handler for serving requests.
func (s *Server) Handler() http.Handler {
	return s.handler
}

// Auth returns the server's AuthManager (used by CLI startup to generate the
// initial terminal pairing QR and short code).
func (s *Server) Auth() *AuthManager {
	return s.auth
}

// Close cleanly terminates all live ACP agent subprocesses managed by the server.
func (s *Server) Close() {
	if s != nil && s.agents != nil {
		s.agents.CloseAll()
	}
}

func (s *Server) withMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Security headers on every response (static and API).
		h := w.Header()
		h.Set("Content-Security-Policy", cspHeaderValue)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")

		isAPI := r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/")

		// Isolate dashboard origin from 127.0.0.1:<port> sandbox forwards when
		// LocalURL uses localhost so dotdev_session is never issued for 127.0.0.1.
		if s.localHostURL != nil && isLoopbackIPv4Host(r.Host) {
			if !isAPI && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
				safePath := "/" + strings.TrimLeft(r.URL.Path, "/")
				target := &url.URL{
					Scheme:   s.localHostURL.Scheme,
					Host:     s.localHostURL.Host,
					Path:     safePath,
					RawQuery: r.URL.RawQuery,
				}
				// Redirects strictly to the server-configured localhost origin with a normalized root-relative path.
				// nosemgrep: go.lang.security.injection.open-redirect.open-redirect
				http.Redirect(w, r, target.String(), http.StatusPermanentRedirect)
				return
			}
			h.Set("Cache-Control", "no-store")
			writeJSONError(w, http.StatusForbidden, fmt.Sprintf("Mission Control must be accessed via %s instead of 127.0.0.1", s.localURL))
			return
		}

		if !isAPI {
			next.ServeHTTP(w, r)
			return
		}

		// Prevent caching of authenticated/API responses.
		h.Set("Cache-Control", "no-store")

		// Enforce strict CSRF header and Origin host match on mutating API calls.
		if isMutatingMethod(r.Method) {
			if r.Header.Get(csrfHeaderName) != csrfHeaderValue {
				writeJSONError(w, http.StatusForbidden, "missing or invalid X-Dotdev-CSRF header")
				return
			}
			if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
				if !originMatchesHost(origin, r.Host) {
					writeJSONError(w, http.StatusForbidden, "origin mismatch")
					return
				}
			}
		}

		// Enforce stateless cookie auth on all /api/* routes except
		// GET /api/auth/me and POST /api/auth/pair.
		if !isPublicAPIRoute(r.Method, r.URL.Path) {
			claims, ok := s.auth.VerifySession(r)
			if !ok {
				writeJSONError(w, http.StatusUnauthorized, "authentication required")
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), sessionContextKey{}, claims))
		}

		// Enforce --read-only on all mutating routes except /api/auth/pair and /api/auth/logout.
		if s.readOnly && isMutatingMethod(r.Method) && !isReadOnlyAllowedMutation(r.URL.Path) {
			writeJSONError(w, http.StatusForbidden, "server is running in read-only mode")
			return
		}

		next.ServeHTTP(w, r)
	})
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func isPublicAPIRoute(method, reqPath string) bool {
	if method == http.MethodGet && reqPath == "/api/auth/me" {
		return true
	}
	if method == http.MethodPost && reqPath == "/api/auth/pair" {
		return true
	}
	return false
}

func isReadOnlyAllowedMutation(reqPath string) bool {
	return reqPath == "/api/auth/pair" || reqPath == "/api/auth/logout"
}

func originMatchesHost(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.Host == "" || host == "" {
		return false
	}
	return strings.EqualFold(u.Host, host)
}

func sessionClaimsFromContext(ctx context.Context) *SessionClaims {
	if ctx == nil {
		return nil
	}
	claims, _ := ctx.Value(sessionContextKey{}).(*SessionClaims)
	return claims
}

func isLoopbackIPv4Host(rawHost string) bool {
	h := strings.TrimSpace(rawHost)
	if h == "" {
		return false
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	return h == "127.0.0.1"
}

func (s *Server) detectRequestVia(r *http.Request) string {
	if r == nil {
		return "local"
	}
	if strings.TrimSpace(r.Header.Get("Tailscale-User-Login")) != "" {
		return "remote"
	}
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return "remote"
	}
	if s.remoteURL != "" {
		if u, err := url.Parse(s.remoteURL); err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host) {
			return "remote"
		}
	}
	return "local"
}

func (s *Server) tailscaleUserFromRequest(r *http.Request, via string) string {
	if r == nil {
		return ""
	}
	if via != "remote" && s.remoteURL == "" {
		return ""
	}
	return strings.TrimSpace(r.Header.Get("Tailscale-User-Login"))
}

func (s *Server) pairBaseURL(r *http.Request) string {
	if s.remoteURL != "" {
		return s.remoteURL
	}
	if s.localURL != "" {
		return s.localURL
	}
	scheme := "http"
	if r != nil && (r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")) {
		scheme = "https"
	}
	host := "localhost:7777"
	if r != nil && strings.TrimSpace(r.Host) != "" {
		host = r.Host
	}
	return fmt.Sprintf("%s://%s", scheme, host)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, ErrorResponse{Error: msg})
}

func writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidInput), errors.Is(err, agent.ErrInvalidInput):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrNotFound), errors.Is(err, agent.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrConflict), errors.Is(err, agent.ErrConflict):
		writeJSONError(w, http.StatusConflict, err.Error())
	case errors.Is(err, agent.ErrLimitReached):
		writeJSONError(w, http.StatusTooManyRequests, err.Error())
	default:
		writeJSONError(w, http.StatusInternalServerError, err.Error())
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON request body: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("unexpected trailing data in JSON request body")
	}
	return nil
}
