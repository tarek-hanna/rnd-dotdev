package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

type mockService struct {
	mu sync.Mutex

	doctorChecks []DoctorCheckItem
	doctorOK     bool
	doctorErr    error

	workspaces []WorkspaceSummary
	detail     *WorkspaceDetail
	getErr     error

	startFn    func(ctx context.Context, name string, out io.Writer) error
	stopErr    error
	stopAll    *StopAllResult
	restartErr error
	rebuildFn  func(ctx context.Context, name string, out io.Writer) error
	editorErr  error

	ports          []PortItem
	exposeErr      error
	stopPortErr    error
	stopAllPortErr error

	logsFn func(ctx context.Context, opts LogsStreamOptions, stdout, stderr io.Writer) error

	profile    *ProfileResponse
	profileErr error

	settings    *SettingsResponse
	settingsErr error

	lastEditorTarget string
	lastStoppedPort  int
	stoppedAllPorts  bool
	lastAddedHost    string
	lastRemovedHost  string
	lastLogsOpts     LogsStreamOptions
}

func (m *mockService) Doctor(_ context.Context) ([]DoctorCheckItem, bool, error) {
	return m.doctorChecks, m.doctorOK, m.doctorErr
}

func (m *mockService) ListWorkspaces(_ context.Context) ([]WorkspaceSummary, error) {
	return m.workspaces, nil
}

func (m *mockService) GetWorkspace(_ context.Context, _ string) (*WorkspaceDetail, error) {
	if m.getErr != nil {
		return nil, m.getErr
	}
	return m.detail, nil
}

func (m *mockService) StartWorkspace(ctx context.Context, name string, out io.Writer) error {
	if m.startFn != nil {
		return m.startFn(ctx, name, out)
	}
	_, _ = fmt.Fprintf(out, "starting %s\nstarted %s\n", name, name)
	return nil
}

func (m *mockService) StopWorkspace(_ context.Context, _ string) error {
	return m.stopErr
}

func (m *mockService) StopAllWorkspaces(_ context.Context) (*StopAllResult, error) {
	if m.stopAll != nil {
		return m.stopAll, nil
	}
	return &StopAllResult{Stopped: []string{"demo"}, Skipped: []string{}}, nil
}

func (m *mockService) RestartWorkspace(_ context.Context, _ string) error {
	return m.restartErr
}

func (m *mockService) RebuildWorkspace(ctx context.Context, name string, out io.Writer) error {
	if m.rebuildFn != nil {
		return m.rebuildFn(ctx, name, out)
	}
	_, _ = fmt.Fprintf(out, "rebuilding %s\nrebuilt %s\n", name, name)
	return nil
}

func (m *mockService) OpenEditor(_ context.Context, _, target string) error {
	m.lastEditorTarget = target
	return m.editorErr
}

func (m *mockService) ListPorts(_ context.Context, _ string) ([]PortItem, error) {
	return m.ports, nil
}

func (m *mockService) ExposePorts(_ context.Context, _ string, _ []string) ([]PortItem, error) {
	if m.exposeErr != nil {
		return nil, m.exposeErr
	}
	return m.ports, nil
}

func (m *mockService) StopPort(_ context.Context, _ string, hostPort int) error {
	m.lastStoppedPort = hostPort
	return m.stopPortErr
}

func (m *mockService) StopAllPorts(_ context.Context, _ string) error {
	m.stoppedAllPorts = true
	return m.stopAllPortErr
}

func (m *mockService) StreamLogs(ctx context.Context, opts LogsStreamOptions, stdout, stderr io.Writer) error {
	m.mu.Lock()
	m.lastLogsOpts = opts
	fn := m.logsFn
	m.mu.Unlock()
	if fn != nil {
		return fn(ctx, opts, stdout, stderr)
	}
	_, _ = io.WriteString(stdout, "line 1\nline 2\n")
	_, _ = io.WriteString(stderr, "warn 1\n")
	return nil
}

func (m *mockService) GetProfile(_ context.Context) (*ProfileResponse, error) {
	if m.profileErr != nil {
		return nil, m.profileErr
	}
	cp := *m.profile
	return &cp, nil
}

func (m *mockService) UpdateGitIdentity(_ context.Context, username, email string) (*ProfileResponse, error) {
	if m.profileErr != nil {
		return nil, m.profileErr
	}
	m.profile.Username = username
	m.profile.Email = email
	cp := *m.profile
	return &cp, nil
}

func (m *mockService) GetSettings(_ context.Context) (*SettingsResponse, error) {
	if m.settingsErr != nil {
		return nil, m.settingsErr
	}
	return m.settings, nil
}

func (m *mockService) UpdateSettings(_ context.Context, req UpdateSettingsRequest) (*SettingsResponse, error) {
	if m.settingsErr != nil {
		return nil, m.settingsErr
	}
	if req.Image != nil {
		m.settings.Image = *req.Image
	}
	if req.AllowRegistries != nil {
		m.settings.AllowRegistries = *req.AllowRegistries
	}
	return m.settings, nil
}

func (m *mockService) AddAllowHost(_ context.Context, host string) (*SettingsResponse, error) {
	m.lastAddedHost = host
	if m.settingsErr != nil {
		return nil, m.settingsErr
	}
	m.settings.AllowHosts = append(m.settings.AllowHosts, AllowHostItem{Host: host, IsDefault: false})
	return m.settings, nil
}

func (m *mockService) RemoveAllowHost(_ context.Context, host string) (*SettingsResponse, error) {
	m.lastRemovedHost = host
	if m.settingsErr != nil {
		return nil, m.settingsErr
	}
	return m.settings, nil
}

func newTestServer(t *testing.T, svc Service, optsMut func(*Options)) (*Server, *http.Cookie) {
	t.Helper()

	editors := true
	opts := Options{
		Service:          svc,
		LocalURL:         "http://localhost:7777",
		EditorsAvailable: &editors,
		SSEKeepalive:     25 * time.Millisecond,
		StaticFS: fstest.MapFS{
			"index.html":         {Data: []byte("<!doctype html><html><body>SPA</body></html>")},
			"assets/app-1234.js": {Data: []byte("console.log('ok');")},
			"favicon.svg":        {Data: []byte("<svg></svg>")},
		},
	}
	if optsMut != nil {
		optsMut(&opts)
	}
	srv, err := NewServer(opts)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	cookie, _, err := srv.Auth().IssueSessionCookie("local", "macOS · Chrome", "")
	if err != nil {
		t.Fatalf("IssueSessionCookie: %v", err)
	}
	return srv, cookie
}

func doReq(srv *Server, method, target, body string, cookie *http.Cookie, headers map[string]string) *httptest.ResponseRecorder {
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, bodyReader)
	req.Host = "localhost:7777"
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestSecurityHeadersCSRFOriginAuthAndReadOnly(t *testing.T) {
	t.Parallel()

	svc := &mockService{}
	srv, cookie := newTestServer(t, svc, nil)

	// 1. Unauthenticated GET /api/auth/me succeeds and sets strict security headers.
	rec := doReq(srv, http.MethodGet, "/api/auth/me", "", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/me status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("X-Frame-Options = %q, want DENY", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("unexpected CSP: %q", rec.Header().Get("Content-Security-Policy"))
	}
	var me AuthMeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatalf("decode me: %v", err)
	}
	if me.Authenticated || !me.HostCapabilities.Editors {
		t.Fatalf("unexpected /api/auth/me response: %+v", me)
	}

	// 2. Unauthenticated protected route returns 401.
	rec = doReq(srv, http.MethodGet, "/api/workspaces", "", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/workspaces = %d, want 401", rec.Code)
	}

	// 3. Missing CSRF header on POST returns 403.
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/stop", "", cookie, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST without CSRF header = %d, want 403", rec.Code)
	}

	// 4. Mismatched Origin header returns 403 even with CSRF header.
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/stop", "", cookie, map[string]string{
		"X-Dotdev-CSRF": "1",
		"Origin":        "https://evil.example.com",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST with evil Origin = %d, want 403", rec.Code)
	}

	// 5. Matching Origin + CSRF header succeeds.
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/stop", "", cookie, map[string]string{
		"X-Dotdev-CSRF": "1",
		"Origin":        "http://localhost:7777",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST with valid CSRF + Origin = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}

	// 6. Read-only mode blocks mutations except /api/auth/pair and /api/auth/logout.
	roSrv, roCookie := newTestServer(t, svc, func(o *Options) {
		o.ReadOnly = true
	})

	rec = doReq(roSrv, http.MethodPost, "/api/workspaces/demo/stop", "", roCookie, map[string]string{
		"X-Dotdev-CSRF": "1",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read-only mutation = %d, want 403", rec.Code)
	}

	// /api/auth/pair-code and /api/auth/revoke-all are blocked in read-only mode.
	rec = doReq(roSrv, http.MethodPost, "/api/auth/revoke-all", "", roCookie, map[string]string{
		"X-Dotdev-CSRF": "1",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read-only revoke-all = %d, want 403", rec.Code)
	}

	// /api/auth/pair is allowed in read-only mode.
	pair, err := roSrv.Auth().GeneratePairing("http://localhost:7777")
	if err != nil {
		t.Fatalf("GeneratePairing: %v", err)
	}
	rec = doReq(roSrv, http.MethodPost, "/api/auth/pair", `{"code":"`+pair.ShortCode+`"}`, nil, map[string]string{
		"X-Dotdev-CSRF": "1",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("read-only pair = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}

	// /api/auth/logout is allowed in read-only mode.
	rec = doReq(roSrv, http.MethodPost, "/api/auth/logout", "", roCookie, map[string]string{
		"X-Dotdev-CSRF": "1",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("read-only logout = %d, want 200", rec.Code)
	}
}

func TestAuthEndpointsFlow(t *testing.T) {
	t.Parallel()

	svc := &mockService{}
	srv, _ := newTestServer(t, svc, func(o *Options) {
		o.RemoteURL = "https://mac.tailnet.ts.net:8445"
	})

	pair, err := srv.Auth().GeneratePairing("https://mac.tailnet.ts.net:8445")
	if err != nil {
		t.Fatalf("GeneratePairing: %v", err)
	}

	// Pair over remote Tailscale header.
	rec := doReq(srv, http.MethodPost, "/api/auth/pair", `{"code":"`+pair.Token+`"}`, nil, map[string]string{
		"X-Dotdev-CSRF":        "1",
		"Tailscale-User-Login": "alice@example.com",
		"X-Forwarded-Proto":    "https",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/pair = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != SessionCookieName || !cookies[0].Secure {
		t.Fatalf("expected secure dotdev_session cookie, got %+v", cookies)
	}
	sessionCookie := cookies[0]

	// GET /api/auth/me reflects authenticated remote session + tailscaleUser.
	rec = doReq(srv, http.MethodGet, "/api/auth/me", "", sessionCookie, map[string]string{
		"Tailscale-User-Login": "alice@example.com",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/me = %d", rec.Code)
	}
	var me AuthMeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatalf("unmarshal me: %v", err)
	}
	if !me.Authenticated || me.Via != "remote" || me.TailscaleUser != "alice@example.com" || me.RemoteURL != "https://mac.tailnet.ts.net:8445" {
		t.Fatalf("unexpected me: %+v", me)
	}

	// POST /api/auth/pair-code generates new code + SVG using RemoteURL.
	rec = doReq(srv, http.MethodPost, "/api/auth/pair-code", "", sessionCookie, map[string]string{
		"X-Dotdev-CSRF": "1",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/pair-code = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var pairCode PairCodeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &pairCode); err != nil {
		t.Fatalf("unmarshal pair-code: %v", err)
	}
	if !strings.HasPrefix(pairCode.URL, "https://mac.tailnet.ts.net:8445/login#code=") || !strings.HasPrefix(pairCode.SVG, "<svg ") {
		t.Fatalf("unexpected pair-code response: %+v", pairCode)
	}

	// POST /api/auth/revoke-all invalidates session cookie.
	rec = doReq(srv, http.MethodPost, "/api/auth/revoke-all", "", sessionCookie, map[string]string{
		"X-Dotdev-CSRF": "1",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/revoke-all = %d", rec.Code)
	}

	// Previous cookie is now rejected.
	rec = doReq(srv, http.MethodGet, "/api/workspaces", "", sessionCookie, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("after revoke-all GET /api/workspaces = %d, want 401", rec.Code)
	}
}

func TestSystemWorkspacesPortsProfileSettingsAndLogsEndpoints(t *testing.T) {
	t.Parallel()

	svc := &mockService{
		doctorChecks: []DoctorCheckItem{{Name: "Docker Desktop", OK: true, Detail: "running"}},
		doctorOK:     true,
		workspaces: []WorkspaceSummary{
			{
				Name:           "demo",
				Status:         "running",
				Sandbox:        "dotdev-demo",
				Image:          "dotdev/openshell-agent:latest",
				Path:           "/tmp/demo",
				ProjectsVolume: "dotdev-demo-projects",
				ConfigVolume:   "dotdev-demo-config",
				Ports:          []PortItem{{HostPort: 5173, SandboxPort: 5173, Source: "config", URL: "http://127.0.0.1:5173"}},
				Remotes:        []RemoteItem{},
			},
		},
		detail: &WorkspaceDetail{
			WorkspaceSummary: WorkspaceSummary{
				Name:   "demo",
				Status: "running",
			},
			Packages:            []string{"ripgrep"},
			ExtraBinaries:       []string{"/home/agent/.bun/bin/bun"},
			DeclaredPorts:       []string{"5173"},
			AllowRegistries:     true,
			WorkspaceAllowHosts: []string{"api.example.com"},
			EffectiveAllowHosts: []string{"api.example.com", "github.com"},
			EffectiveBinaries:   []string{"/usr/bin/git", "/home/agent/.bun/bin/bun"},
			Creds:               []CredItem{{Name: "GH_TOKEN", Scope: "global", AllowHosts: []string{"api.github.com"}}},
			Signing:             &SigningInfo{Username: "Alice", Email: "alice@example.com", Alias: "signing_ed25519", PubKey: "ssh-ed25519 AAAA", Configured: true},
		},
		ports: []PortItem{
			{HostPort: 4200, SandboxPort: 4200, Source: "ad-hoc", URL: "http://127.0.0.1:4200"},
		},
		profile: &ProfileResponse{
			Username:      "Alice",
			Email:         "alice@example.com",
			Alias:         "signing_ed25519",
			PubKey:        "ssh-ed25519 AAAA",
			HasSigningKey: true,
		},
		settings: &SettingsResponse{
			Image:           "dotdev/openshell-agent:latest",
			AllowRegistries: false,
			AllowHosts: []AllowHostItem{
				{Host: "github.com", IsDefault: true},
			},
		},
	}
	srv, cookie := newTestServer(t, svc, nil)
	csrf := map[string]string{"X-Dotdev-CSRF": "1"}

	// System endpoints.
	rec := doReq(srv, http.MethodGet, "/api/system/info", "", cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/system/info = %d", rec.Code)
	}
	var sysInfo SystemInfoResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &sysInfo); err != nil || !sysInfo.DoctorOK || len(sysInfo.DoctorChecks) != 1 {
		t.Fatalf("unexpected system info: %+v err=%v", sysInfo, err)
	}

	rec = doReq(srv, http.MethodGet, "/api/system/doctor", "", cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/system/doctor = %d", rec.Code)
	}

	// Workspaces list + detail.
	rec = doReq(srv, http.MethodGet, "/api/workspaces", "", cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/workspaces = %d", rec.Code)
	}
	rec = doReq(srv, http.MethodGet, "/api/workspaces/demo", "", cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/workspaces/demo = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "PRIVATE KEY") {
		t.Fatal("workspace detail leaked private key")
	}

	// Invalid workspace name returns 400.
	rec = doReq(srv, http.MethodGet, "/api/workspaces/-bad", "", cookie, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET /api/workspaces/-bad = %d, want 400", rec.Code)
	}

	// Start JSON + Start SSE.
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/start", "", cookie, csrf)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "started demo") {
		t.Fatalf("JSON start = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/start", "", cookie, map[string]string{
		"X-Dotdev-CSRF": "1",
		"Accept":        "text/event-stream",
	})
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("SSE start = %d ct=%s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "event: log") || !strings.Contains(rec.Body.String(), "event: done") {
		t.Fatalf("unexpected SSE start body:\n%s", rec.Body.String())
	}

	// Rebuild SSE with error event.
	svc.rebuildFn = func(_ context.Context, name string, out io.Writer) error {
		_, _ = fmt.Fprintf(out, "building %s\n", name)
		return errors.New("boom")
	}
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/rebuild", "", cookie, map[string]string{
		"X-Dotdev-CSRF": "1",
		"Accept":        "text/event-stream",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "event: error") {
		t.Fatalf("SSE rebuild error = %d body:\n%s", rec.Code, rec.Body.String())
	}

	// Stop, Restart, Stop-All.
	for _, path := range []string{"/api/workspaces/demo/stop", "/api/workspaces/demo/restart", "/api/workspaces/stop-all"} {
		rec = doReq(srv, http.MethodPost, path, "", cookie, csrf)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST %s = %d body=%s", path, rec.Code, rec.Body.String())
		}
	}

	// Editor valid vs invalid target.
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/editor/vscode", "", cookie, csrf)
	if rec.Code != http.StatusOK || svc.lastEditorTarget != "vscode" {
		t.Fatalf("editor vscode = %d target=%q", rec.Code, svc.lastEditorTarget)
	}
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/editor/vim", "", cookie, csrf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("editor vim = %d, want 400", rec.Code)
	}

	// Ports endpoints.
	rec = doReq(srv, http.MethodGet, "/api/workspaces/demo/ports", "", cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET ports = %d", rec.Code)
	}
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/ports", `{"ports":["4200"]}`, cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST ports = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, http.MethodDelete, "/api/workspaces/demo/ports/4200", "", cookie, csrf)
	if rec.Code != http.StatusOK || svc.lastStoppedPort != 4200 {
		t.Fatalf("DELETE port 4200 = %d stopped=%d", rec.Code, svc.lastStoppedPort)
	}
	rec = doReq(srv, http.MethodDelete, "/api/workspaces/demo/ports/all", "", cookie, csrf)
	if rec.Code != http.StatusOK || !svc.stoppedAllPorts {
		t.Fatalf("DELETE port all = %d stoppedAll=%v", rec.Code, svc.stoppedAllPorts)
	}
	rec = doReq(srv, http.MethodDelete, "/api/workspaces/demo/ports/99999", "", cookie, csrf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("DELETE invalid port = %d, want 400", rec.Code)
	}

	// Logs SSE stream + keepalive ping + query validation.
	svc.logsFn = func(_ context.Context, _ LogsStreamOptions, stdout, stderr io.Writer) error {
		_, _ = io.WriteString(stdout, "hello stdout\n")
		time.Sleep(40 * time.Millisecond) // allow at least one keepalive ping
		_, _ = io.WriteString(stderr, "hello stderr")
		return nil
	}
	rec = doReq(srv, http.MethodGet, "/api/logs/stream?workspace=demo&source=sandbox&level=info&lines=50&since=5m", "", cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/logs/stream = %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "hello stdout") || !strings.Contains(body, "hello stderr") || !strings.Contains(body, ": ping") || !strings.Contains(body, "event: done") {
		t.Fatalf("unexpected logs SSE body:\n%s", body)
	}
	if svc.lastLogsOpts.Workspace != "demo" || svc.lastLogsOpts.Lines != 50 || svc.lastLogsOpts.Source != "sandbox" {
		t.Fatalf("unexpected logs opts: %+v", svc.lastLogsOpts)
	}

	rec = doReq(srv, http.MethodGet, "/api/logs/stream?workspace=demo&lines=notanumber", "", cookie, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid lines param = %d, want 400", rec.Code)
	}
	rec = doReq(srv, http.MethodGet, "/api/logs/stream?workspace=demo&since=--evil", "", cookie, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid since param = %d, want 400", rec.Code)
	}

	// Profile endpoints.
	rec = doReq(srv, http.MethodGet, "/api/profile", "", cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/profile = %d", rec.Code)
	}
	var prof ProfileResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &prof); err != nil || prof.Session.Via != "local" || prof.Session.ExpiresAt == nil || prof.Session.SessionID == "" || prof.Session.Device != "macOS · Chrome" || len(prof.Sessions) != 1 || !prof.Sessions[0].Current {
		t.Fatalf("unexpected profile: %+v err=%v", prof, err)
	}
	rec = doReq(srv, http.MethodPut, "/api/profile/git", `{"username":"Bob","email":"bob@example.com"}`, cookie, csrf)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"username":"Bob"`) {
		t.Fatalf("PUT /api/profile/git = %d body=%s", rec.Code, rec.Body.String())
	}

	// Settings endpoints.
	rec = doReq(srv, http.MethodGet, "/api/settings", "", cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/settings = %d", rec.Code)
	}
	rec = doReq(srv, http.MethodPut, "/api/settings", `{"allowRegistries":true}`, cookie, csrf)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"allowRegistries":true`) {
		t.Fatalf("PUT /api/settings = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, http.MethodPost, "/api/settings/allow-hosts", `{"host":"api.nuget.org"}`, cookie, csrf)
	if rec.Code != http.StatusOK || svc.lastAddedHost != "api.nuget.org" {
		t.Fatalf("POST allow-hosts = %d host=%q", rec.Code, svc.lastAddedHost)
	}
	rec = doReq(srv, http.MethodDelete, "/api/settings/allow-hosts/api.nuget.org", "", cookie, csrf)
	if rec.Code != http.StatusOK || svc.lastRemovedHost != "api.nuget.org" {
		t.Fatalf("DELETE allow-hosts = %d host=%q", rec.Code, svc.lastRemovedHost)
	}

	// Built-in default host rejection maps ErrInvalidInput -> 400.
	svc.settingsErr = fmt.Errorf("%w: built-in default host cannot be removed", ErrInvalidInput)
	rec = doReq(srv, http.MethodDelete, "/api/settings/allow-hosts/github.com", "", cookie, csrf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("DELETE built-in host = %d, want 400", rec.Code)
	}
}

func TestSPAFallbackAndAPI404(t *testing.T) {
	t.Parallel()

	svc := &mockService{}
	srv, cookie := newTestServer(t, svc, nil)

	// Static hashed asset serves directly with immutable cache header.
	rec := doReq(srv, http.MethodGet, "/assets/app-1234.js", "", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "console.log") {
		t.Fatalf("static asset = %d body=%q", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("expected immutable cache-control on asset, got %q", rec.Header().Get("Cache-Control"))
	}

	// Client-side SPA route falls back to index.html.
	rec = doReq(srv, http.MethodGet, "/workspaces/demo", "", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SPA") {
		t.Fatalf("SPA fallback = %d body=%q", rec.Code, rec.Body.String())
	}

	// Unknown /api/* route returns JSON 404 (never index.html).
	rec = doReq(srv, http.MethodGet, "/api/does-not-exist", "", cookie, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown /api route = %d, want 404", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("expected application/json for unknown /api route, got %q", ct)
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("<html")) {
		t.Fatal("unknown /api route must never return HTML")
	}

	// Embedded placeholder dist/index.html compiles and serves via defaultDistFS().
	defaultSrv, err := NewServer(Options{Service: svc})
	if err != nil {
		t.Fatalf("NewServer with embedded dist: %v", err)
	}
	rec = doReq(defaultSrv, http.MethodGet, "/", "", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Mission Control") {
		t.Fatalf("embedded index.html = %d body=%q", rec.Code, rec.Body.String())
	}

	// HEAD / succeeds with empty body; POST /login returns 405.
	rec = doReq(srv, http.MethodHead, "/", "", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD / = %d len=%d", rec.Code, rec.Body.Len())
	}
	rec = doReq(srv, http.MethodPost, "/login", "", nil, nil)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /login = %d, want 405", rec.Code)
	}
}

func TestHandlerErrorPathsAndRateLimitHTTP(t *testing.T) {
	t.Parallel()

	svc := &mockService{}
	srv, cookie := newTestServer(t, svc, nil)
	csrf := map[string]string{"X-Dotdev-CSRF": "1"}

	// Invalid JSON on POST /api/auth/pair -> 400.
	rec := doReq(srv, http.MethodPost, "/api/auth/pair", `{bad json`, nil, csrf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad JSON pair = %d, want 400", rec.Code)
	}

	// 5 bad codes -> 401, 6th -> 429 Too Many Requests.
	for i := 0; i < RateLimitMaxAttempts; i++ {
		rec = doReq(srv, http.MethodPost, "/api/auth/pair", `{"code":"NOPE-0000"}`, nil, csrf)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("bad code attempt %d = %d, want 401", i+1, rec.Code)
		}
	}
	rec = doReq(srv, http.MethodPost, "/api/auth/pair", `{"code":"NOPE-0000"}`, nil, csrf)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited pair = %d, want 429", rec.Code)
	}

	// ErrNotFound -> 404, ErrConflict -> 409, generic error -> 500.
	svc.getErr = fmt.Errorf("%w: missing", ErrNotFound)
	rec = doReq(srv, http.MethodGet, "/api/workspaces/demo", "", cookie, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("ErrNotFound = %d, want 404", rec.Code)
	}

	svc.exposeErr = fmt.Errorf("%w: sandbox not started", ErrConflict)
	rec = doReq(srv, http.MethodPost, "/api/workspaces/demo/ports", `{"ports":["4200"]}`, cookie, csrf)
	if rec.Code != http.StatusConflict {
		t.Fatalf("ErrConflict = %d, want 409", rec.Code)
	}

	svc.doctorErr = errors.New("doctor crashed")
	rec = doReq(srv, http.MethodGet, "/api/system/doctor", "", cookie, nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("generic error = %d, want 500", rec.Code)
	}
	rec = doReq(srv, http.MethodGet, "/api/system/info", "", cookie, nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("system info error = %d, want 500", rec.Code)
	}

	// Malformed JSON payloads return 400.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/workspaces/demo/ports"},
		{http.MethodPut, "/api/profile/git"},
		{http.MethodPut, "/api/settings"},
		{http.MethodPost, "/api/settings/allow-hosts"},
	} {
		rec = doReq(srv, tc.method, tc.path, `{"a":1}{"extra":2}`, cookie, csrf)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s %s trailing JSON = %d, want 400", tc.method, tc.path, rec.Code)
		}
	}

	// Logs stream error emits SSE error event.
	svc.logsFn = func(_ context.Context, _ LogsStreamOptions, _, _ io.Writer) error {
		return errors.New("openshell logs failed")
	}
	rec = doReq(srv, http.MethodGet, "/api/logs/stream?workspace=demo", "", cookie, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "event: error") {
		t.Fatalf("logs error SSE = %d body:\n%s", rec.Code, rec.Body.String())
	}

	// Pair-code without RemoteURL uses LocalURL.
	rec = doReq(srv, http.MethodPost, "/api/auth/pair-code", "", cookie, csrf)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "http://localhost:7777/login#code=") {
		t.Fatalf("pair-code local = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHostIsolationRedirectAndAPIReject(t *testing.T) {
	t.Parallel()

	svc := &mockService{}
	srv, _ := newTestServer(t, svc, nil)
	pair, err := srv.Auth().GeneratePairing("http://localhost:7777")
	if err != nil {
		t.Fatalf("GeneratePairing: %v", err)
	}

	// Safe GET on 127.0.0.1:<port> redirects with 308 Permanent Redirect to localhost.
	req := httptest.NewRequest(http.MethodGet, "/workspaces/demo?tab=logs", nil)
	req.Host = "127.0.0.1:7777"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusPermanentRedirect {
		t.Fatalf("GET 127.0.0.1 status = %d, want 308", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "http://localhost:7777/workspaces/demo?tab=logs" {
		t.Fatalf("Location = %q, want http://localhost:7777/workspaces/demo?tab=logs", got)
	}

	// Safe HEAD on bare 127.0.0.1 also redirects with 308.
	req = httptest.NewRequest(http.MethodHead, "/", nil)
	req.Host = "127.0.0.1"
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != "http://localhost:7777/" {
		t.Fatalf("HEAD 127.0.0.1 = (%d, %q)", rec.Code, rec.Header().Get("Location"))
	}

	// GET API call on 127.0.0.1 is rejected with 403.
	req = httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req.Host = "127.0.0.1:7777"
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "localhost") {
		t.Fatalf("GET /api/auth/me on 127.0.0.1 = %d body=%s", rec.Code, rec.Body.String())
	}

	// POST /api/auth/pair on 127.0.0.1 is rejected with 403 and NEVER issues dotdev_session.
	req = httptest.NewRequest(http.MethodPost, "/api/auth/pair", strings.NewReader(`{"code":"`+pair.ShortCode+`"}`))
	req.Host = "127.0.0.1:7777"
	req.Header.Set("X-Dotdev-CSRF", "1")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST /api/auth/pair on 127.0.0.1 = %d, want 403", rec.Code)
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Fatalf("expected no session cookie on 127.0.0.1, got %+v", rec.Result().Cookies())
	}
}

func TestLogsStreamCancelledOnRevokeAllAndSessionExpiry(t *testing.T) {
	t.Parallel()

	t.Run("revoke-all cancels active stream", func(t *testing.T) {
		started := make(chan struct{})
		canceled := make(chan struct{})
		svc := &mockService{
			logsFn: func(ctx context.Context, _ LogsStreamOptions, stdout, _ io.Writer) error {
				_, _ = io.WriteString(stdout, "initial line\n")
				close(started)
				<-ctx.Done()
				close(canceled)
				return ctx.Err()
			},
		}
		srv, cookie := newTestServer(t, svc, nil)

		done := make(chan struct{})
		req := httptest.NewRequest(http.MethodGet, "/api/logs/stream?workspace=demo", nil)
		req.Host = "localhost:7777"
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		go func() {
			defer close(done)
			srv.Handler().ServeHTTP(rec, req)
		}()

		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for log stream to start")
		}

		if err := srv.Auth().RevokeAll(); err != nil {
			t.Fatalf("RevokeAll: %v", err)
		}

		select {
		case <-canceled:
		case <-time.After(2 * time.Second):
			t.Fatal("expected RevokeAll to cancel active /api/logs/stream")
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("expected /api/logs/stream handler to exit after RevokeAll")
		}
	})

	t.Run("session expiry cancels active stream", func(t *testing.T) {
		started := make(chan struct{})
		canceled := make(chan struct{})
		svc := &mockService{
			logsFn: func(ctx context.Context, _ LogsStreamOptions, _, _ io.Writer) error {
				close(started)
				<-ctx.Done()
				close(canceled)
				return ctx.Err()
			},
		}
		auth, err := NewAuthManager()
		if err != nil {
			t.Fatalf("NewAuthManager: %v", err)
		}
		// Issue a cookie expiring ~1s from now (ExpiresAt has 1-second Unix resolution).
		auth.now = func() time.Time { return time.Now().UTC().Truncate(time.Second).Add(-SessionTTL + 2*time.Second) }
		shortCookie, _, err := auth.IssueSessionCookie("local", "macOS · Chrome", "")
		if err != nil {
			t.Fatalf("IssueSessionCookie: %v", err)
		}
		auth.now = time.Now

		srv, _ := newTestServer(t, svc, func(o *Options) {
			o.Auth = auth
		})

		done := make(chan struct{})
		req := httptest.NewRequest(http.MethodGet, "/api/logs/stream?workspace=demo", nil)
		req.Host = "localhost:7777"
		req.AddCookie(shortCookie)
		rec := httptest.NewRecorder()
		go func() {
			defer close(done)
			srv.Handler().ServeHTTP(rec, req)
		}()

		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for expiring stream to start")
		}
		select {
		case <-canceled:
		case <-time.After(3 * time.Second):
			t.Fatal("expected session deadline to cancel active /api/logs/stream")
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("expected /api/logs/stream handler to exit on expiry")
		}
	})
}

func TestPairingRateLimitTrustedProxyMetadata(t *testing.T) {
	t.Parallel()

	// 1. With --remote enabled and loopback proxy RemoteAddr, rate-limit keys
	// isolate independent Tailscale users and X-Forwarded-For clients.
	remoteSrv, _ := newTestServer(t, &mockService{}, func(o *Options) {
		o.RemoteURL = "https://mac.tailnet.ts.net:8445"
	})
	pair, err := remoteSrv.Auth().GeneratePairing("https://mac.tailnet.ts.net:8445")
	if err != nil {
		t.Fatalf("GeneratePairing: %v", err)
	}

	sendPair := func(srv *Server, remoteAddr, code string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/pair", strings.NewReader(`{"code":"`+code+`"}`))
		req.Host = "localhost:7777"
		req.RemoteAddr = remoteAddr
		req.Header.Set("X-Dotdev-CSRF", "1")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}

	for i := 0; i < RateLimitMaxAttempts; i++ {
		rec := sendPair(remoteSrv, "127.0.0.1:40000", "BAD-CODE", map[string]string{
			"Tailscale-User-Login": "alice@example.com",
		})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("alice attempt %d = %d, want 401", i+1, rec.Code)
		}
	}
	// Alice is now rate-limited.
	if rec := sendPair(remoteSrv, "127.0.0.1:40001", pair.ShortCode, map[string]string{
		"Tailscale-User-Login": "alice@example.com",
	}); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("alice 6th attempt = %d, want 429", rec.Code)
	}
	// Bob (via same loopback proxy) is NOT rate-limited and can redeem.
	if rec := sendPair(remoteSrv, "127.0.0.1:40002", pair.ShortCode, map[string]string{
		"Tailscale-User-Login": "bob@example.com",
	}); rec.Code != http.StatusOK {
		t.Fatalf("bob attempt = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}

	// X-Forwarded-For fallback isolates independent client IPs.
	for i := 0; i < RateLimitMaxAttempts; i++ {
		rec := sendPair(remoteSrv, "[::1]:50000", "BAD-CODE", map[string]string{
			"X-Forwarded-For": "100.64.0.10, 127.0.0.1",
		})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("xff client A attempt %d = %d, want 401", i+1, rec.Code)
		}
	}
	if rec := sendPair(remoteSrv, "[::1]:50001", "BAD-CODE", map[string]string{
		"X-Forwarded-For": "100.64.0.10, 127.0.0.1",
	}); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("xff client A 6th attempt = %d, want 429", rec.Code)
	}
	if rec := sendPair(remoteSrv, "[::1]:50002", "BAD-CODE", map[string]string{
		"X-Forwarded-For": "100.64.0.11",
	}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("xff client B should not be rate-limited: got %d, want 401", rec.Code)
	}

	// 2. Without --remote, proxy headers are ignored and RemoteAddr is used.
	localSrv, _ := newTestServer(t, &mockService{}, nil)
	for i := 0; i < RateLimitMaxAttempts; i++ {
		rec := sendPair(localSrv, "127.0.0.1:60000", "BAD-CODE", map[string]string{
			"Tailscale-User-Login": fmt.Sprintf("spoof-%d@example.com", i),
			"X-Forwarded-For":      fmt.Sprintf("100.64.1.%d", i),
		})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("local spoof attempt %d = %d, want 401", i+1, rec.Code)
		}
	}
	if rec := sendPair(localSrv, "127.0.0.1:60001", "BAD-CODE", map[string]string{
		"Tailscale-User-Login": "another-spoof@example.com",
	}); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("local mode must ignore forged proxy headers and rate-limit by RemoteAddr: got %d, want 429", rec.Code)
	}
}

func TestRevokeAllGeneratesReplacementPairingAndCallsOnRevoke(t *testing.T) {
	t.Parallel()

	var gotPairing *PairingCode
	srv, cookie := newTestServer(t, &mockService{}, func(o *Options) {
		o.OnRevoke = func(p PairingCode) {
			cp := p
			gotPairing = &cp
		}
	})

	rec := doReq(srv, http.MethodPost, "/api/auth/revoke-all", "", cookie, map[string]string{
		"X-Dotdev-CSRF": "1",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/revoke-all = %d body=%s", rec.Code, rec.Body.String())
	}
	if gotPairing == nil || gotPairing.ShortCode == "" || !strings.HasPrefix(gotPairing.URL, "http://localhost:7777/login#code=") {
		t.Fatalf("expected OnRevoke to receive replacement pairing code, got %+v", gotPairing)
	}

	// Replacement pairing code can immediately be redeemed.
	rec = doReq(srv, http.MethodPost, "/api/auth/pair", `{"code":"`+gotPairing.ShortCode+`"}`, nil, map[string]string{
		"X-Dotdev-CSRF": "1",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("redeem replacement pairing code = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestStartAndRebuildDetachOnClientDisconnect(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		path   string
		accept string
	}{
		{name: "sse start", path: "/api/workspaces/demo/start", accept: "text/event-stream"},
		{name: "sse rebuild", path: "/api/workspaces/demo/rebuild", accept: "text/event-stream"},
		{name: "json start", path: "/api/workspaces/demo/start", accept: "application/json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started := make(chan struct{})
			proceed := make(chan struct{})
			actionDone := make(chan error, 1)

			actionFn := func(ctx context.Context, _ string, out io.Writer) error {
				_, _ = io.WriteString(out, "step 1\n")
				close(started)
				<-proceed
				// Verify server-owned context was NOT cancelled when the HTTP client detached.
				if ctx.Err() != nil {
					actionDone <- ctx.Err()
					return ctx.Err()
				}
				_, _ = io.WriteString(out, "step 2 after detach\n")
				actionDone <- nil
				return nil
			}

			svc := &mockService{
				startFn:   actionFn,
				rebuildFn: actionFn,
			}
			baseCtx, cancelBase := context.WithCancel(context.Background())
			defer cancelBase()

			srv, cookie := newTestServer(t, svc, func(o *Options) {
				o.BaseContext = baseCtx
			})

			reqCtx, cancelReq := context.WithCancel(context.Background())
			req := httptest.NewRequest(http.MethodPost, tc.path, nil).WithContext(reqCtx)
			req.Host = "localhost:7777"
			req.AddCookie(cookie)
			req.Header.Set("X-Dotdev-CSRF", "1")
			req.Header.Set("Accept", tc.accept)

			handlerDone := make(chan struct{})
			rec := httptest.NewRecorder()
			go func() {
				defer close(handlerDone)
				srv.Handler().ServeHTTP(rec, req)
			}()

			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for action to start")
			}

			// Simulate HTTP client disconnect ("Close & Detach").
			cancelReq()

			select {
			case <-handlerDone:
			case <-time.After(2 * time.Second):
				t.Fatal("expected HTTP handler to return promptly after client disconnect")
			}

			// Allow the detached background action to finish and assert its ctx stayed alive.
			close(proceed)
			select {
			case err := <-actionDone:
				if err != nil {
					t.Fatalf("background action should not be cancelled on client disconnect, got err=%v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for detached action to complete")
			}
		})
	}
}

func TestMultiDeviceSessionsListRevokeSSEAndLogout(t *testing.T) {
	t.Parallel()

	sessionsPath := filepath.Join(t.TempDir(), "openshell", "sessions.json")
	svc := &mockService{
		profile: &ProfileResponse{
			Username:      "Alice",
			Email:         "alice@example.com",
			Alias:         "signing_ed25519",
			PubKey:        "ssh-ed25519 AAAA",
			HasSigningKey: true,
		},
	}

	srv, err := NewServer(Options{
		Service:      svc,
		SessionsPath: sessionsPath,
		LocalURL:     "http://localhost:7777",
		RemoteURL:    "https://mac.tailnet.ts.net:8445",
		SSEKeepalive: 25 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	csrf := map[string]string{"X-Dotdev-CSRF": "1"}

	// Pair Device 1: Mac local Chrome.
	pairMac, err := srv.Auth().GeneratePairing("http://localhost:7777")
	if err != nil {
		t.Fatalf("GeneratePairing mac: %v", err)
	}
	rec := doReq(srv, http.MethodPost, "/api/auth/pair", `{"code":"`+pairMac.ShortCode+`"}`, nil, map[string]string{
		"X-Dotdev-CSRF": "1",
		"User-Agent":    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("pair mac = %d body=%s", rec.Code, rec.Body.String())
	}
	macCookie := rec.Result().Cookies()[0]

	// Small pause so iPhone has strictly newer CreatedAt.
	time.Sleep(2 * time.Millisecond)

	// Pair Device 2: iPhone remote Safari over Tailscale.
	pairPhone, err := srv.Auth().GeneratePairing("https://mac.tailnet.ts.net:8445")
	if err != nil {
		t.Fatalf("GeneratePairing iphone: %v", err)
	}
	rec = doReq(srv, http.MethodPost, "/api/auth/pair", `{"code":"`+pairPhone.Token+`"}`, nil, map[string]string{
		"X-Dotdev-CSRF":        "1",
		"User-Agent":           "Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1",
		"Tailscale-User-Login": "alice@example.com",
		"X-Forwarded-Proto":    "https",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("pair iphone = %d body=%s", rec.Code, rec.Body.String())
	}
	iphoneCookie := rec.Result().Cookies()[0]

	// Restart Server backed by the same sessions.json: both sessions survive!
	srv2, err := NewServer(Options{
		Service:      svc,
		SessionsPath: sessionsPath,
		LocalURL:     "http://localhost:7777",
		RemoteURL:    "https://mac.tailnet.ts.net:8445",
		SSEKeepalive: 25 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewServer(restart): %v", err)
	}

	// GET /api/auth/sessions from Mac sees iPhone (newest, current=false) and Mac (current=true).
	rec = doReq(srv2, http.MethodGet, "/api/auth/sessions", "", macCookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/sessions = %d body=%s", rec.Code, rec.Body.String())
	}
	var listResp SessionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal sessions: %v", err)
	}
	if len(listResp.Sessions) != 2 {
		t.Fatalf("sessions len = %d, want 2", len(listResp.Sessions))
	}
	iphoneSession := listResp.Sessions[0]
	macSession := listResp.Sessions[1]
	if iphoneSession.Device != "iPhone · Safari" || iphoneSession.Via != "remote" || iphoneSession.TailscaleUser != "alice@example.com" || iphoneSession.Current {
		t.Fatalf("unexpected iPhone session: %+v", iphoneSession)
	}
	if macSession.Device != "macOS · Chrome" || macSession.Via != "local" || !macSession.Current {
		t.Fatalf("unexpected Mac session: %+v", macSession)
	}

	// GET /api/profile also exposes sessions and current session id/device.
	rec = doReq(srv2, http.MethodGet, "/api/profile", "", iphoneCookie, map[string]string{
		"Tailscale-User-Login": "alice@example.com",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/profile (iphone) = %d", rec.Code)
	}
	var prof ProfileResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &prof); err != nil {
		t.Fatalf("unmarshal profile: %v", err)
	}
	if prof.Session.SessionID != iphoneSession.ID || prof.Session.Device != "iPhone · Safari" || len(prof.Sessions) != 2 || !prof.Sessions[0].Current || prof.Sessions[1].Current {
		t.Fatalf("unexpected profile session info: %+v", prof)
	}

	// Open concurrent SSE log streams for BOTH Mac and iPhone.
	var mu sync.Mutex
	startedByWS := map[string]chan struct{}{
		"mac-ws":    make(chan struct{}),
		"iphone-ws": make(chan struct{}),
	}
	canceledByWS := map[string]chan struct{}{
		"mac-ws":    make(chan struct{}),
		"iphone-ws": make(chan struct{}),
	}
	svc.logsFn = func(ctx context.Context, opts LogsStreamOptions, stdout, _ io.Writer) error {
		_, _ = io.WriteString(stdout, "stream "+opts.Workspace+"\n")
		mu.Lock()
		st := startedByWS[opts.Workspace]
		cn := canceledByWS[opts.Workspace]
		mu.Unlock()
		close(st)
		<-ctx.Done()
		close(cn)
		return ctx.Err()
	}

	macStreamCtx, cancelMacStream := context.WithCancel(context.Background())
	defer cancelMacStream()
	macStreamDone := make(chan struct{})
	go func() {
		defer close(macStreamDone)
		req := httptest.NewRequest(http.MethodGet, "/api/logs/stream?workspace=mac-ws", nil).WithContext(macStreamCtx)
		req.Host = "localhost:7777"
		req.AddCookie(macCookie)
		srv2.Handler().ServeHTTP(httptest.NewRecorder(), req)
	}()

	iphoneStreamDone := make(chan struct{})
	go func() {
		defer close(iphoneStreamDone)
		req := httptest.NewRequest(http.MethodGet, "/api/logs/stream?workspace=iphone-ws", nil)
		req.Host = "localhost:7777"
		req.AddCookie(iphoneCookie)
		srv2.Handler().ServeHTTP(httptest.NewRecorder(), req)
	}()

	for _, ws := range []string{"mac-ws", "iphone-ws"} {
		select {
		case <-startedByWS[ws]:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for %s stream to start", ws)
		}
	}

	// DELETE unknown session returns 404.
	rec = doReq(srv2, http.MethodDelete, "/api/auth/sessions/does-not-exist", "", macCookie, csrf)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("DELETE unknown session = %d, want 404", rec.Code)
	}

	// Mac revokes ONLY iPhone's session.
	rec = doReq(srv2, http.MethodDelete, "/api/auth/sessions/"+iphoneSession.ID, "", macCookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE iPhone session = %d body=%s", rec.Code, rec.Body.String())
	}
	var revResp RevokeSessionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &revResp); err != nil {
		t.Fatalf("unmarshal revoke response: %v", err)
	}
	if revResp.CurrentRevoked {
		t.Fatalf("expected currentRevoked=false when revoking another device, got %+v", revResp)
	}

	// iPhone's SSE stream must cancel promptly.
	select {
	case <-canceledByWS["iphone-ws"]:
	case <-time.After(2 * time.Second):
		t.Fatal("expected revoking iPhone session to cancel iPhone SSE stream")
	}
	select {
	case <-iphoneStreamDone:
	case <-time.After(2 * time.Second):
		t.Fatal("expected iPhone SSE handler to exit")
	}

	// Mac's SSE stream must NOT be cancelled!
	select {
	case <-canceledByWS["mac-ws"]:
		t.Fatal("revoking iPhone session must NOT cancel Mac SSE stream")
	case <-time.After(80 * time.Millisecond):
	}
	cancelMacStream()
	select {
	case <-macStreamDone:
	case <-time.After(2 * time.Second):
		t.Fatal("expected Mac SSE handler to exit after client cancel")
	}

	// iPhone cookie is now rejected (401), while Mac cookie remains valid (200).
	rec = doReq(srv2, http.MethodGet, "/api/workspaces", "", iphoneCookie, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked iPhone GET /api/workspaces = %d, want 401", rec.Code)
	}
	rec = doReq(srv2, http.MethodGet, "/api/workspaces", "", macCookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("active Mac GET /api/workspaces = %d, want 200", rec.Code)
	}

	// Pair a third device and test self-revocation via DELETE /api/auth/sessions/{self}.
	pairSelf, err := srv2.Auth().GeneratePairing("http://localhost:7777")
	if err != nil {
		t.Fatalf("GeneratePairing self: %v", err)
	}
	rec = doReq(srv2, http.MethodPost, "/api/auth/pair", `{"code":"`+pairSelf.ShortCode+`"}`, nil, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("pair self = %d", rec.Code)
	}
	selfCookie := rec.Result().Cookies()[0]
	rec = doReq(srv2, http.MethodGet, "/api/auth/sessions", "", selfCookie, nil)
	var selfList SessionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &selfList); err != nil {
		t.Fatalf("unmarshal selfList: %v", err)
	}
	var selfID string
	for _, s := range selfList.Sessions {
		if s.Current {
			selfID = s.ID
		}
	}
	if selfID == "" {
		t.Fatal("could not find current session ID")
	}
	rec = doReq(srv2, http.MethodDelete, "/api/auth/sessions/"+selfID, "", selfCookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("self DELETE session = %d body=%s", rec.Code, rec.Body.String())
	}
	var selfRevResp RevokeSessionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &selfRevResp); err != nil || !selfRevResp.CurrentRevoked {
		t.Fatalf("expected currentRevoked=true, got %+v err=%v", selfRevResp, err)
	}
	if cookies := rec.Result().Cookies(); len(cookies) != 1 || cookies[0].MaxAge != -1 {
		t.Fatalf("expected cleared session cookie on self revoke, got %+v", cookies)
	}
	if rec := doReq(srv2, http.MethodGet, "/api/workspaces", "", selfCookie, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("replaying self-revoked cookie = %d, want 401", rec.Code)
	}

	// POST /api/auth/logout revokes Mac's session server-side so replaying the old cookie fails!
	rec = doReq(srv2, http.MethodPost, "/api/auth/logout", "", macCookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/logout = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv2, http.MethodGet, "/api/workspaces", "", macCookie, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("replaying logged-out cookie = %d, want 401", rec.Code)
	}
}

func TestRebuildSSEDetachesOnSessionRevocationAndExpiry(t *testing.T) {
	t.Parallel()

	t.Run("revoking session detaches SSE stream while background rebuild completes", func(t *testing.T) {
		started := make(chan struct{})
		proceed := make(chan struct{})
		actionDone := make(chan error, 1)

		svc := &mockService{
			rebuildFn: func(ctx context.Context, _ string, out io.Writer) error {
				_, _ = io.WriteString(out, "rebuild step 1\n")
				close(started)
				<-proceed
				if ctx.Err() != nil {
					actionDone <- ctx.Err()
					return ctx.Err()
				}
				_, _ = io.WriteString(out, "rebuild step 2 after revoke\n")
				actionDone <- nil
				return nil
			},
		}

		baseCtx, cancelBase := context.WithCancel(context.Background())
		defer cancelBase()
		srv, adminCookie := newTestServer(t, svc, func(o *Options) {
			o.BaseContext = baseCtx
		})
		victimCookie, victimRec, err := srv.Auth().IssueSessionCookie("remote", "iPhone · Safari", "alice@example.com")
		if err != nil {
			t.Fatalf("IssueSessionCookie: %v", err)
		}

		handlerDone := make(chan struct{})
		rec := httptest.NewRecorder()
		go func() {
			defer close(handlerDone)
			req := httptest.NewRequest(http.MethodPost, "/api/workspaces/demo/rebuild", nil)
			req.Host = "localhost:7777"
			req.AddCookie(victimCookie)
			req.Header.Set("X-Dotdev-CSRF", "1")
			req.Header.Set("Accept", "text/event-stream")
			srv.Handler().ServeHTTP(rec, req)
		}()

		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for rebuild SSE stream to start")
		}

		// Revoke only the victim session via the API.
		revRec := doReq(srv, http.MethodDelete, "/api/auth/sessions/"+victimRec.ID, "", adminCookie, map[string]string{
			"X-Dotdev-CSRF": "1",
		})
		if revRec.Code != http.StatusOK {
			t.Fatalf("DELETE /api/auth/sessions/%s = %d body=%s", victimRec.ID, revRec.Code, revRec.Body.String())
		}

		// SSE handler must detach and close promptly on revocation.
		select {
		case <-handlerDone:
		case <-time.After(2 * time.Second):
			t.Fatal("expected rebuild SSE stream to close promptly after session revocation")
		}

		// Background rebuild must still complete without s.baseCtx cancellation.
		close(proceed)
		select {
		case err := <-actionDone:
			if err != nil {
				t.Fatalf("background rebuild should complete after session revocation, got err=%v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for background rebuild to finish after detach")
		}

		if strings.Contains(rec.Body.String(), "rebuild step 2 after revoke") {
			t.Fatalf("revoked SSE stream must not receive output emitted after detach:\n%s", rec.Body.String())
		}
	})

	t.Run("revoke-all detaches SSE stream while background rebuild completes", func(t *testing.T) {
		started := make(chan struct{})
		proceed := make(chan struct{})
		actionDone := make(chan error, 1)

		svc := &mockService{
			rebuildFn: func(ctx context.Context, _ string, out io.Writer) error {
				_, _ = io.WriteString(out, "rebuild step 1\n")
				close(started)
				<-proceed
				if ctx.Err() != nil {
					actionDone <- ctx.Err()
					return ctx.Err()
				}
				actionDone <- nil
				return nil
			},
		}

		srv, cookie := newTestServer(t, svc, nil)
		handlerDone := make(chan struct{})
		go func() {
			defer close(handlerDone)
			req := httptest.NewRequest(http.MethodPost, "/api/workspaces/demo/rebuild", nil)
			req.Host = "localhost:7777"
			req.AddCookie(cookie)
			req.Header.Set("X-Dotdev-CSRF", "1")
			req.Header.Set("Accept", "text/event-stream")
			srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
		}()

		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for rebuild SSE stream to start")
		}

		if err := srv.Auth().RevokeAll(); err != nil {
			t.Fatalf("RevokeAll: %v", err)
		}

		select {
		case <-handlerDone:
		case <-time.After(2 * time.Second):
			t.Fatal("expected rebuild SSE stream to detach after RevokeAll")
		}

		close(proceed)
		select {
		case err := <-actionDone:
			if err != nil {
				t.Fatalf("background rebuild should complete after RevokeAll, got err=%v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for background rebuild to complete")
		}
	})

	t.Run("session expiry detaches SSE stream while background rebuild completes", func(t *testing.T) {
		started := make(chan struct{})
		proceed := make(chan struct{})
		actionDone := make(chan error, 1)

		svc := &mockService{
			rebuildFn: func(ctx context.Context, _ string, out io.Writer) error {
				_, _ = io.WriteString(out, "rebuild step 1\n")
				close(started)
				<-proceed
				if ctx.Err() != nil {
					actionDone <- ctx.Err()
					return ctx.Err()
				}
				actionDone <- nil
				return nil
			},
		}

		auth, err := NewAuthManager()
		if err != nil {
			t.Fatalf("NewAuthManager: %v", err)
		}
		auth.now = func() time.Time { return time.Now().UTC().Truncate(time.Second).Add(-SessionTTL + 2*time.Second) }
		shortCookie, _, err := auth.IssueSessionCookie("local", "macOS · Chrome", "")
		if err != nil {
			t.Fatalf("IssueSessionCookie: %v", err)
		}
		auth.now = time.Now

		srv, _ := newTestServer(t, svc, func(o *Options) {
			o.Auth = auth
		})

		handlerDone := make(chan struct{})
		go func() {
			defer close(handlerDone)
			req := httptest.NewRequest(http.MethodPost, "/api/workspaces/demo/rebuild", nil)
			req.Host = "localhost:7777"
			req.AddCookie(shortCookie)
			req.Header.Set("X-Dotdev-CSRF", "1")
			req.Header.Set("Accept", "text/event-stream")
			srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
		}()

		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for expiring rebuild SSE stream to start")
		}

		select {
		case <-handlerDone:
		case <-time.After(3 * time.Second):
			t.Fatal("expected rebuild SSE stream to detach on session expiry")
		}

		close(proceed)
		select {
		case err := <-actionDone:
			if err != nil {
				t.Fatalf("background rebuild should complete after session expiry, got err=%v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for background rebuild to complete")
		}
	})
}
