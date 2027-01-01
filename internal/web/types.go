package web

import "time"

// ErrorResponse is the standard JSON error payload returned by all /api/* routes.
type ErrorResponse struct {
	Error string `json:"error"`
}

// HostCapabilities reports host-side actions available from this dotdev server.
type HostCapabilities struct {
	Editors bool `json:"editors"`
}

// AuthMeResponse is returned by GET /api/auth/me.
type AuthMeResponse struct {
	Authenticated    bool             `json:"authenticated"`
	ReadOnly         bool             `json:"readOnly"`
	Via              string           `json:"via,omitempty"`
	ExpiresAt        *time.Time       `json:"expiresAt,omitempty"`
	TailscaleUser    string           `json:"tailscaleUser,omitempty"`
	RemoteURL        string           `json:"remoteUrl,omitempty"`
	HostCapabilities HostCapabilities `json:"hostCapabilities"`
}

// PairRequest is the request body for POST /api/auth/pair.
type PairRequest struct {
	Code string `json:"code"`
}

// PairResponse is returned by POST /api/auth/pair on successful pairing.
type PairResponse struct {
	Authenticated bool      `json:"authenticated"`
	Via           string    `json:"via"`
	ExpiresAt     time.Time `json:"expiresAt"`
}

// PairCodeResponse is returned by POST /api/auth/pair-code.
type PairCodeResponse struct {
	Code      string    `json:"code"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expiresAt"`
	SVG       string    `json:"svg"`
}

// SessionsResponse is returned by GET /api/auth/sessions.
type SessionsResponse struct {
	Sessions []ActiveSession `json:"sessions"`
}

// RevokeSessionResponse is returned by DELETE /api/auth/sessions/{id}.
type RevokeSessionResponse struct {
	Status         string `json:"status"`
	Message        string `json:"message,omitempty"`
	CurrentRevoked bool   `json:"currentRevoked"`
}

// DoctorCheckItem represents one host prerequisite check result.
type DoctorCheckItem struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// DoctorResponse is returned by GET /api/system/doctor.
type DoctorResponse struct {
	OK     bool              `json:"ok"`
	Checks []DoctorCheckItem `json:"checks"`
}

// SystemInfoResponse is returned by GET /api/system/info.
type SystemInfoResponse struct {
	Version      string            `json:"version"`
	Commit       string            `json:"commit"`
	BuildDate    string            `json:"buildDate"`
	ReadOnly     bool              `json:"readOnly"`
	RemoteURL    string            `json:"remoteUrl,omitempty"`
	DoctorOK     bool              `json:"doctorOk"`
	DoctorChecks []DoctorCheckItem `json:"doctorChecks"`
}

// PortItem represents an active loopback port forward for a workspace.
type PortItem struct {
	HostPort    int    `json:"hostPort"`
	SandboxPort int    `json:"sandboxPort"`
	Source      string `json:"source"`
	URL         string `json:"url"`
}

// RemoteItem represents an active Tailscale Serve remote mapping for a workspace.
type RemoteItem struct {
	Name      string `json:"name"`
	Port      int    `json:"port"`
	HTTPSPort int    `json:"httpsPort"`
	URL       string `json:"url"`
}

// CredItem exposes non-secret credential metadata only (never raw secret values).
type CredItem struct {
	Name       string   `json:"name"`
	Scope      string   `json:"scope"`
	AllowHosts []string `json:"allowHosts"`
}

// SigningInfo exposes Git commit signing metadata and public key only (never private key).
type SigningInfo struct {
	Username   string `json:"username"`
	Email      string `json:"email"`
	Alias      string `json:"alias"`
	PubKey     string `json:"pubKey"`
	Configured bool   `json:"configured"`
}

// WorkspaceSummary is returned in GET /api/workspaces list responses.
type WorkspaceSummary struct {
	Name           string       `json:"name"`
	Status         string       `json:"status"`
	Sandbox        string       `json:"sandbox"`
	Image          string       `json:"image"`
	Path           string       `json:"path"`
	ProjectsVolume string       `json:"projectsVolume"`
	ConfigVolume   string       `json:"configVolume"`
	Ports          []PortItem   `json:"ports"`
	Remotes        []RemoteItem `json:"remotes"`
}

// WorkspaceDetail is returned by GET /api/workspaces/{name}.
type WorkspaceDetail struct {
	WorkspaceSummary
	Packages            []string     `json:"packages"`
	ExtraBinaries       []string     `json:"extraBinaries"`
	DeclaredPorts       []string     `json:"declaredPorts"`
	AllowRegistries     bool         `json:"allowRegistries"`
	WorkspaceAllowHosts []string     `json:"workspaceAllowHosts"`
	EffectiveAllowHosts []string     `json:"effectiveAllowHosts"`
	EffectiveBinaries   []string     `json:"effectiveBinaries"`
	Creds               []CredItem   `json:"creds"`
	Signing             *SigningInfo `json:"signing"`
}

// StopAllResult is returned by POST /api/workspaces/stop-all.
type StopAllResult struct {
	Stopped []string `json:"stopped"`
	Skipped []string `json:"skipped"`
	Errors  []string `json:"errors,omitempty"`
}

// ActionResult is returned by non-streaming workspace/action endpoints.
type ActionResult struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	Output  string `json:"output,omitempty"`
}

// ExposePortsRequest is the request body for POST /api/workspaces/{name}/ports.
type ExposePortsRequest struct {
	Ports []string `json:"ports"`
}

// SessionInfo describes the active authenticated web session.
type SessionInfo struct {
	SessionID     string     `json:"id,omitempty"`
	Device        string     `json:"device,omitempty"`
	Via           string     `json:"via"`
	ExpiresAt     *time.Time `json:"expiresAt,omitempty"`
	TailscaleUser string     `json:"tailscaleUser,omitempty"`
}

// ProfileResponse is returned by GET /api/profile and PUT /api/profile/git.
type ProfileResponse struct {
	Username      string          `json:"username"`
	Email         string          `json:"email"`
	Alias         string          `json:"alias"`
	PubKey        string          `json:"pubKey"`
	HasSigningKey bool            `json:"hasSigningKey"`
	Session       SessionInfo     `json:"session"`
	Sessions      []ActiveSession `json:"sessions"`
	Warnings      []string        `json:"warnings,omitempty"`
}

// UpdateGitIdentityRequest is the request body for PUT /api/profile/git.
type UpdateGitIdentityRequest struct {
	Username string `json:"username"`
	Email    string `json:"email"`
}

// AllowHostItem partitions global allow_hosts into built-in defaults vs custom entries.
type AllowHostItem struct {
	Host      string `json:"host"`
	IsDefault bool   `json:"isDefault"`
}

// SettingsResponse is returned by GET/PUT /api/settings and allow-host mutations.
type SettingsResponse struct {
	Image           string          `json:"image"`
	AllowRegistries bool            `json:"allowRegistries"`
	AllowHosts      []AllowHostItem `json:"allowHosts"`
	Warnings        []string        `json:"warnings,omitempty"`
}

// UpdateSettingsRequest is the request body for PUT /api/settings.
type UpdateSettingsRequest struct {
	Image           *string `json:"image,omitempty"`
	AllowRegistries *bool   `json:"allowRegistries,omitempty"`
}

// AddAllowHostRequest is the request body for POST /api/settings/allow-hosts.
type AddAllowHostRequest struct {
	Host string `json:"host"`
}

// LogsStreamOptions configures log streaming for GET /api/logs/stream.
type LogsStreamOptions struct {
	Workspace string
	Source    string
	Level     string
	Lines     int
	Since     string
}
