package openshell

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const macOSTailscaleAppCLI = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"

// RemoteEntry tracks an active host-only Tailscale serve mapping for an agent port.
// No secrets are stored here.
type RemoteEntry struct {
	Name      string    `json:"name"`
	Port      int       `json:"port"`
	HTTPSPort int       `json:"https_port"`
	URL       string    `json:"url,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// PortMapping represents a loopback-only host-to-sandbox port forward
// (`127.0.0.1:<HostPort>:<SandboxPort>`).
type PortMapping struct {
	HostPort    int `json:"host_port"`
	SandboxPort int `json:"sandbox_port"`
}

// String returns the human-readable loopback port mapping.
func (m PortMapping) String() string {
	return fmt.Sprintf("127.0.0.1:%d->%d", m.HostPort, m.SandboxPort)
}

// ForwardEntry tracks an active loopback-only port forward for a workspace.
type ForwardEntry struct {
	HostPort    int       `json:"host_port"`
	SandboxPort int       `json:"sandbox_port"`
	Source      string    `json:"source"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ParsePortMapping parses a port spec (`<port>` or `<port>:<port>`)
// into a validated loopback-only PortMapping. Non-loopback host prefixes and
// unequal host:sandbox remappings are rejected because OpenShell's `forward`
// currently binds the same port on both host (127.0.0.1) and sandbox.
func ParsePortMapping(raw string) (PortMapping, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return PortMapping{}, fmt.Errorf("port mapping cannot be empty (expected <port>)")
	}
	parts := strings.Split(s, ":")
	switch len(parts) {
	case 1:
		p, err := parsePortNumber(parts[0])
		if err != nil {
			return PortMapping{}, fmt.Errorf("invalid port %q: %w", raw, err)
		}
		return PortMapping{HostPort: p, SandboxPort: p}, nil
	case 2:
		hp, err := parsePortNumber(parts[0])
		if err != nil {
			return PortMapping{}, fmt.Errorf("invalid host port in %q: %w", raw, err)
		}
		sp, err := parsePortNumber(parts[1])
		if err != nil {
			return PortMapping{}, fmt.Errorf("invalid sandbox port in %q: %w", raw, err)
		}
		if hp != sp {
			return PortMapping{}, fmt.Errorf("unsupported port remapping %q: OpenShell `forward` only supports matching host and sandbox ports (127.0.0.1:<port>)", raw)
		}
		return PortMapping{HostPort: hp, SandboxPort: sp}, nil
	default:
		return PortMapping{}, fmt.Errorf("invalid port mapping %q: expected <port> (bound strictly to 127.0.0.1)", raw)
	}
}

// ParsePortMappings parses multiple port specs and rejects duplicate host ports.
func ParsePortMappings(raws []string) ([]PortMapping, error) {
	out := make([]PortMapping, 0, len(raws))
	seen := make(map[int]string, len(raws))
	for _, raw := range raws {
		m, err := ParsePortMapping(raw)
		if err != nil {
			return nil, err
		}
		if prev, exists := seen[m.HostPort]; exists {
			return nil, fmt.Errorf("duplicate host port %d in port mappings (%q and %q)", m.HostPort, prev, raw)
		}
		seen[m.HostPort] = strings.TrimSpace(raw)
		out = append(out, m)
	}
	return out, nil
}

func parsePortNumber(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	p, err := strconv.Atoi(s)
	if err != nil || p < 1 || p > 65535 {
		return 0, fmt.Errorf("must be an integer between 1 and 65535")
	}
	return p, nil
}

// RemotePreset defines the default sandbox/loopback port and Tailscale HTTPS port for a known agent.
type RemotePreset struct {
	Port      int
	HTTPSPort int
}

var defaultRemotePresets = map[string]RemotePreset{
	"opencode": {Port: 4096, HTTPSPort: 8443},
}

// LookPathTailscale locates the `tailscale` CLI in PATH or inside the macOS Tailscale.app bundle.
func LookPathTailscale() (string, error) {
	if path, err := exec.LookPath("tailscale"); err == nil {
		return path, nil
	}
	if info, err := os.Stat(macOSTailscaleAppCLI); err == nil && !info.IsDir() {
		return macOSTailscaleAppCLI, nil
	}
	return "", fmt.Errorf("tailscale CLI not found in PATH or %s; install Tailscale on macOS from https://tailscale.com/download", macOSTailscaleAppCLI)
}

// ResolveRemoteTarget maps the `opencode` preset or a numeric port to a RemoteEntry.
// Optional portOverride and httpsPortOverride replace defaults when > 0.
func ResolveRemoteTarget(arg string, portOverride, httpsPortOverride int) (RemoteEntry, error) {
	key := strings.ToLower(strings.TrimSpace(arg))
	if key == "" {
		return RemoteEntry{}, fmt.Errorf("remote target cannot be empty (use opencode or a port number)")
	}

	var entry RemoteEntry
	if preset, ok := defaultRemotePresets[key]; ok {
		entry = RemoteEntry{
			Name:      key,
			Port:      preset.Port,
			HTTPSPort: preset.HTTPSPort,
		}
	} else {
		p, err := strconv.Atoi(key)
		if err != nil || p < 1 || p > 65535 {
			return RemoteEntry{}, fmt.Errorf("unknown remote target %q (use opencode or a port number between 1 and 65535)", arg)
		}
		entry = RemoteEntry{
			Name:      fmt.Sprintf("port-%d", p),
			Port:      p,
			HTTPSPort: defaultHTTPSPort(p),
		}
	}

	if portOverride > 0 {
		if portOverride > 65535 {
			return RemoteEntry{}, fmt.Errorf("invalid --port %d (must be between 1 and 65535)", portOverride)
		}
		entry.Port = portOverride
	}
	if httpsPortOverride > 0 {
		if httpsPortOverride > 65535 {
			return RemoteEntry{}, fmt.Errorf("invalid --https-port %d (must be between 1 and 65535)", httpsPortOverride)
		}
		entry.HTTPSPort = httpsPortOverride
	}
	return entry, nil
}

func defaultHTTPSPort(port int) int {
	if port == 4096 {
		return 8443
	}
	if port == 4400 {
		return 8444
	}
	if port >= 1024 && port <= 65535 {
		return port
	}
	return 8443
}

// TailscaleDNSName returns the local host's MagicDNS hostname (without trailing dot) via `tailscale status --json`.
func TailscaleDNSName(ctx context.Context, tsBin string) (string, error) {
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, tsBin, "status", "--json")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("query tailscale status: %w (is Tailscale connected?)", err)
	}
	var parsed struct {
		BackendState string `json:"BackendState"`
		Self         struct {
			DNSName string `json:"DNSName"`
		} `json:"Self"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return "", fmt.Errorf("parse tailscale status JSON: %w", err)
	}
	if parsed.BackendState != "" && parsed.BackendState != "Running" {
		return "", fmt.Errorf("tailscale is not connected (state: %s)", parsed.BackendState)
	}
	dns := strings.TrimSuffix(strings.TrimSpace(parsed.Self.DNSName), ".")
	if dns == "" {
		return "", fmt.Errorf("tailscale MagicDNS name is empty; enable MagicDNS in your Tailscale admin console")
	}
	return dns, nil
}

// StartForward starts a background loopback-only forward (`127.0.0.1:<port>`) to the sandbox.
// If a stale forward already occupies the port, it stops the stale forward and retries once.
func (c *Client) StartForward(ctx context.Context, port int) error {
	return c.StartForwardMapping(ctx, PortMapping{HostPort: port, SandboxPort: port})
}

// StartForwardMapping starts a background loopback-only forward (`127.0.0.1:<port>`)
// to the sandbox. If a stale forward already occupies the host port, it stops the stale forward and retries once.
func (c *Client) StartForwardMapping(ctx context.Context, m PortMapping) error {
	if m.HostPort != m.SandboxPort {
		return fmt.Errorf("unsupported port remapping %s: OpenShell `forward` only supports matching host and sandbox ports (127.0.0.1:<port>)", m.String())
	}
	bin, err := LookPath()
	if err != nil {
		return err
	}
	spec := fmt.Sprintf("127.0.0.1:%d", m.HostPort)
	// Redirect output to a temp file instead of a bytes.Buffer pipe because
	// `openshell forward start -d` spawns a background daemon that may inherit
	// stdout/stderr FDs, which would cause exec.Cmd.Run() to block forever on pipe EOF.
	runStart := func() (string, error) {
		tmp, err := os.CreateTemp("", "dotdev-fwd-*.log")
		if err != nil {
			return "", err
		}
		tmpName := tmp.Name()
		defer os.Remove(tmpName)

		// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
		cmd := exec.CommandContext(ctx, bin, "forward", "start", "-d", spec, c.cfg.SandboxName)
		cmd.Stdout = tmp
		cmd.Stderr = tmp
		runErr := cmd.Run()
		_ = tmp.Close()
		data, _ := os.ReadFile(tmpName)
		return strings.TrimSpace(string(data)), runErr
	}

	msg, err := runStart()
	if err == nil {
		return nil
	}
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "already") || strings.Contains(lower, "in use") {
		_ = c.StopForward(ctx, m.HostPort)
		if retryMsg, retryErr := runStart(); retryErr == nil {
			return nil
		} else {
			return fmt.Errorf("start openshell forward %s -> %s: %w: %s", spec, c.cfg.SandboxName, retryErr, retryMsg)
		}
	}
	return fmt.Errorf("start openshell forward %s -> %s: %w: %s", spec, c.cfg.SandboxName, err, msg)
}

// StopForward stops a background port forward for the sandbox.
func (c *Client) StopForward(ctx context.Context, port int) error {
	bin, err := LookPath()
	if err != nil {
		return err
	}
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, bin, "forward", "stop", strconv.Itoa(port), c.cfg.SandboxName)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("stop openshell forward %d -> %s: %w: %s", port, c.cfg.SandboxName, err, strings.TrimSpace(out.String()))
	}
	return nil
}

// TailscaleServeStart configures `tailscale serve` (private tailnet HTTPS only, never funnel)
// proxying httpsPort to http://127.0.0.1:<localPort>.
// Output is streamed directly so any first-time Tailscale Serve/HTTPS approval URL is visible.
func TailscaleServeStart(ctx context.Context, tsBin string, httpsPort, localPort int) error {
	target := fmt.Sprintf("http://127.0.0.1:%d", localPort)
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, tsBin, "serve", "--bg", fmt.Sprintf("--https=%d", httpsPort), target)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("start tailscale serve on :%d -> %s: %w", httpsPort, target, err)
	}
	return nil
}

// ExecCapture runs a non-interactive command inside the OpenShell sandbox and returns its trimmed output.
func (c *Client) ExecCapture(ctx context.Context, workdir string, args ...string) (string, error) {
	if len(args) == 0 {
		return "", fmt.Errorf("exec command cannot be empty")
	}
	bin, err := LookPath()
	if err != nil {
		return "", err
	}
	if workdir == "" {
		workdir = DefaultWorkspaceDir
	}
	cmdArgs := []string{"sandbox", "exec", "--name", c.cfg.SandboxName, "--workdir", workdir, "--no-tty", "--"}
	cmdArgs = append(cmdArgs, args...)
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, bin, cmdArgs...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

type limitedCaptureWriter struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	maxBytes  int
	truncated bool
	onLimit   func()
}

func (w *limitedCaptureWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	if w.truncated {
		w.mu.Unlock()
		return len(p), nil
	}
	remaining := w.maxBytes - w.buf.Len()
	if len(p) <= remaining {
		_, _ = w.buf.Write(p)
		w.mu.Unlock()
		return len(p), nil
	}
	if remaining > 0 {
		_, _ = w.buf.Write(p[:remaining])
	}
	w.truncated = true
	onLimit := w.onLimit
	w.onLimit = nil
	w.mu.Unlock()
	if onLimit != nil {
		onLimit()
	}
	return len(p), nil
}

func (w *limitedCaptureWriter) result() (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String(), w.truncated
}

func execCommandCaptureLimited(ctx context.Context, maxBytes int, bin string, args ...string) (string, bool, error) {
	if maxBytes <= 0 {
		return "", false, fmt.Errorf("maxBytes must be positive")
	}
	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	lw := &limitedCaptureWriter{
		maxBytes: maxBytes,
		onLimit:  cancel,
	}

	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(cmdCtx, bin, args...)
	cmd.Stdout = lw
	cmd.Stderr = lw
	cmd.WaitDelay = 2 * time.Second

	err := cmd.Run()
	out, truncated := lw.result()
	if truncated && err != nil && ctx.Err() == nil && cmdCtx.Err() != nil {
		return strings.TrimSpace(out), true, nil
	}
	return strings.TrimSpace(out), truncated, err
}

// ExecCaptureLimited runs a non-interactive command inside the OpenShell sandbox and
// captures at most maxBytes of combined output, terminating the child cleanly if output
// exceeds the limit.
func (c *Client) ExecCaptureLimited(ctx context.Context, workdir string, maxBytes int, args ...string) (string, bool, error) {
	if len(args) == 0 {
		return "", false, fmt.Errorf("exec command cannot be empty")
	}
	bin, err := LookPath()
	if err != nil {
		return "", false, err
	}
	if workdir == "" {
		workdir = DefaultWorkspaceDir
	}
	cmdArgs := []string{"sandbox", "exec", "--name", c.cfg.SandboxName, "--workdir", workdir, "--no-tty", "--"}
	cmdArgs = append(cmdArgs, args...)
	return execCommandCaptureLimited(ctx, maxBytes, bin, cmdArgs...)
}

// TailscaleServeStop removes the `tailscale serve` mapping for httpsPort.
func TailscaleServeStop(ctx context.Context, tsBin string, httpsPort int) error {
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, tsBin, "serve", fmt.Sprintf("--https=%d", httpsPort), "off")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("stop tailscale serve on :%d: %w: %s", httpsPort, err, strings.TrimSpace(out.String()))
	}
	return nil
}
