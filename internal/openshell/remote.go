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
	bin, err := LookPath()
	if err != nil {
		return err
	}
	spec := fmt.Sprintf("127.0.0.1:%d", port)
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
		_ = c.StopForward(ctx, port)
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
