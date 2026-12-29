package openshell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	dockerclient "github.com/docker/docker/client"
)

// Client wraps host interactions with the `openshell` CLI, Docker Compose,
// and the local Docker Engine API.
type Client struct {
	cfg *Config
}

// NewClient constructs a Client bound to cfg (or DefaultConfig if cfg is nil).
func NewClient(cfg *Config) *Client {
	if cfg == nil {
		cfg = DefaultConfig()
	}
	return &Client{cfg: cfg}
}

// SandboxState reports the live state of an OpenShell sandbox.
type SandboxState struct {
	Name   string
	Status string
	Exists bool
}

// ExecOptions configures a command execution inside the OpenShell sandbox.
type ExecOptions struct {
	Cmd         []string
	Workdir     string
	Interactive bool
	TTY         bool
}

// InstallScriptURL is the official OpenShell installer script URL.
const InstallScriptURL = "https://raw.githubusercontent.com/ai-openshell/openshell/main/install.sh"

// LookPath locates the `openshell` binary in PATH or standard macOS/local install paths.
// If missing, it returns an actionable error pointing to InstallDocsURL.
func LookPath() (string, error) {
	if path, err := exec.LookPath("openshell"); err == nil {
		return path, nil
	}
	candidates := []string{
		"/opt/homebrew/bin/openshell",
		"/usr/local/bin/openshell",
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", "openshell"))
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("openshell CLI not found in PATH; install it from %s", InstallDocsURL)
}

// LookPathDockerDriver locates the `openshell-driver-docker` plugin binary in PATH
// or conventional libexec/bin install directories.
func LookPathDockerDriver() (string, error) {
	if path, err := exec.LookPath("openshell-driver-docker"); err == nil {
		return path, nil
	}
	candidates := []string{
		"/opt/homebrew/libexec/openshell/openshell-driver-docker",
		"/opt/homebrew/libexec/openshell-driver-docker",
		"/opt/homebrew/bin/openshell-driver-docker",
		"/usr/local/libexec/openshell/openshell-driver-docker",
		"/usr/local/libexec/openshell-driver-docker",
		"/usr/libexec/openshell/openshell-driver-docker",
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append([]string{
			filepath.Join(home, ".local", "libexec", "openshell", "openshell-driver-docker"),
			filepath.Join(home, ".local", "bin", "openshell-driver-docker"),
		}, candidates...)
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("openshell-driver-docker plugin binary not found (install full OpenShell from %s)", InstallDocsURL)
}

// isAppleSiliconMac reports whether the host hardware is Apple Silicon,
// even if the current process is running under Rosetta 2 translation.
func isAppleSiliconMac() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	if runtime.GOARCH == "arm64" {
		return true
	}
	out, err := exec.Command("sysctl", "-n", "hw.optional.arm64").Output()
	return err == nil && strings.TrimSpace(string(out)) == "1"
}

// DefaultDockerDriverVersion is the latest release bundling prebuilt openshell-driver-docker binaries.
const DefaultDockerDriverVersion = "v0.1.12"

// dockerDriverArchiveURL returns the prebuilt openshell-driver-docker tarball URL for the current OS/arch.
func dockerDriverArchiveURL() (string, error) {
	var triple string
	switch runtime.GOOS {
	case "darwin":
		if isAppleSiliconMac() {
			triple = "aarch64-apple-darwin"
		} else {
			return "", fmt.Errorf("no prebuilt openshell-driver-docker archive found for Intel macOS (%s/%s)", runtime.GOOS, runtime.GOARCH)
		}
	case "linux":
		switch runtime.GOARCH {
		case "arm64":
			triple = "aarch64-unknown-linux-gnu"
		case "amd64":
			triple = "x86_64-unknown-linux-gnu"
		default:
			return "", fmt.Errorf("no prebuilt openshell-driver-docker archive for %s/%s", runtime.GOOS, runtime.GOARCH)
		}
	default:
		return "", fmt.Errorf("no prebuilt openshell-driver-docker archive for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	return fmt.Sprintf(
		"https://github.com/ai-openshell/openshell/releases/download/%s/openshell-driver-docker-%s.tar.gz",
		DefaultDockerDriverVersion, triple,
	), nil
}

// InstallDockerDriver downloads the prebuilt openshell-driver-docker binary into
// ~/.local/libexec/openshell/openshell-driver-docker (mode 0755).
func InstallDockerDriver(ctx context.Context, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	url, err := dockerDriverArchiveURL()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}
	destDir := filepath.Join(home, ".local", "libexec", "openshell")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return fmt.Errorf("create driver directory %s: %w", destDir, err)
	}
	destPath := filepath.Join(destDir, "openshell-driver-docker")

	tmpDir, err := os.MkdirTemp("", "dotdev-openshell-driver-*")
	if err != nil {
		return fmt.Errorf("create temp directory: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	fmt.Fprintf(out, "Downloading prebuilt openshell-driver-docker (%s) from %s...\n", DefaultDockerDriverVersion, url)
	tarPath := filepath.Join(tmpDir, "driver.tar.gz")
	dlCmd := exec.CommandContext(ctx, "curl", "-fsSL", "-o", tarPath, url)
	dlCmd.Stdout = out
	dlCmd.Stderr = out
	if err := dlCmd.Run(); err != nil {
		return fmt.Errorf("download openshell-driver-docker from %s: %w", url, err)
	}

	tarCmd := exec.CommandContext(ctx, "tar", "-xzf", tarPath, "-C", tmpDir)
	tarCmd.Stdout = out
	tarCmd.Stderr = out
	if err := tarCmd.Run(); err != nil {
		return fmt.Errorf("extract openshell-driver-docker archive: %w", err)
	}

	var found string
	_ = filepath.WalkDir(tmpDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		if d.Name() == "openshell-driver-docker" {
			found = path
		}
		return nil
	})
	if found == "" {
		return fmt.Errorf("openshell-driver-docker binary not found inside %s", url)
	}

	data, err := os.ReadFile(found)
	if err != nil {
		return fmt.Errorf("read extracted driver binary: %w", err)
	}
	if err := os.WriteFile(destPath, data, 0o755); err != nil {
		return fmt.Errorf("install driver binary to %s: %w", destPath, err)
	}
	fmt.Fprintf(out, "Installed openshell-driver-docker to %s\n", destPath)
	return nil
}

// InstallCLI installs the full OpenShell toolchain (CLI, gateway, and compute driver)
// using the proper method for the host OS/architecture (handling Rosetta 2 on Apple Silicon).
func InstallCLI(ctx context.Context, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}

	scriptCmd := fmt.Sprintf("curl -fsSL %s | sh", InstallScriptURL)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		if isAppleSiliconMac() {
			fmt.Fprintf(out, "Detected Apple Silicon macOS (%s); installing OpenShell under arm64 via %s...\n", runtime.GOARCH, InstallScriptURL)
			cmd = exec.CommandContext(ctx, "arch", "-arm64", "sh", "-c", scriptCmd)
		} else {
			fmt.Fprintf(out, "Detected Intel macOS (%s); installing OpenShell via %s...\n", runtime.GOARCH, InstallScriptURL)
			cmd = exec.CommandContext(ctx, "sh", "-c", scriptCmd)
		}
	case "linux":
		fmt.Fprintf(out, "Detected Linux (%s); installing OpenShell via %s...\n", runtime.GOARCH, InstallScriptURL)
		cmd = exec.CommandContext(ctx, "sh", "-c", scriptCmd)
	default:
		return fmt.Errorf("automatic openshell install is not supported on %s/%s; install manually from %s", runtime.GOOS, runtime.GOARCH, InstallDocsURL)
	}

	cmd.Stdin = os.Stdin
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("install openshell CLI on %s/%s: %w (docs: %s)", runtime.GOOS, runtime.GOARCH, err, InstallDocsURL)
	}
	return nil
}

// IsRemoteImage reports whether imageTag references a remote registry host
// (for example, "ghcr.io/owner/repo:tag" or "localhost:5000/repo:tag") rather
// than a local-only tag like "dotdev/openshell-agent:latest".
func IsRemoteImage(imageTag string) bool {
	ref := strings.TrimSpace(imageTag)
	slash := strings.IndexByte(ref, '/')
	if slash <= 0 {
		return false
	}
	host := ref[:slash]
	return host == "localhost" || strings.ContainsAny(host, ".:")
}

// PullDockerImage pulls imageTag using the Docker CLI, streaming output to out.
func PullDockerImage(ctx context.Context, imageTag string, out io.Writer) error {
	dockerBin, err := exec.LookPath("docker")
	if err != nil {
		return fmt.Errorf("docker CLI not found in PATH: %w", err)
	}
	cmd := exec.CommandContext(ctx, dockerBin, "pull", imageTag)
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker pull %s: %w", imageTag, err)
	}
	return nil
}

// CheckDockerImage checks whether imageTag exists locally in Docker.
func CheckDockerImage(ctx context.Context, imageTag string) (bool, error) {
	cli, err := dockerclient.NewClientWithOpts(dockerclient.FromEnv, dockerclient.WithAPIVersionNegotiation())
	if err != nil {
		return false, fmt.Errorf("create docker client: %w", err)
	}
	defer func() { _ = cli.Close() }()

	_, _, err = cli.ImageInspectWithRaw(ctx, imageTag)
	if err != nil {
		if dockerclient.IsErrNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("inspect docker image %s: %w", imageTag, err)
	}
	return true, nil
}

// CheckPortFree verifies that 127.0.0.1:<port> is available for binding.
func CheckPortFree(port int) error {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return fmt.Errorf("port %d is already in use on 127.0.0.1: %w", port, err)
	}
	_ = ln.Close()
	return nil
}

// LookPathGateway locates the native `openshell-gateway` binary in PATH or standard install paths.
func LookPathGateway() (string, error) {
	if path, err := exec.LookPath("openshell-gateway"); err == nil {
		return path, nil
	}
	candidates := []string{
		"/opt/homebrew/bin/openshell-gateway",
		"/usr/local/bin/openshell-gateway",
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", "openshell-gateway"))
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("openshell-gateway binary not found in PATH")
}

// GatewayUp starts the OpenShell gateway locally using the native `openshell-gateway`
// binary when installed (avoiding unavailable container images), or falls back to
// Docker Compose if the native binary is absent.
func (c *Client) GatewayUp(ctx context.Context) error {
	if gwBin, err := LookPathGateway(); err == nil {
		return c.startNativeGateway(ctx, gwBin)
	}
	composePath, err := ComposePath()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "docker", "compose", "-f", composePath, "up", "-d")
	var stderr bytes.Buffer
	cmd.Stdout = &stderr
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("start openshell gateway (%s): %w: %s", composePath, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func (c *Client) startNativeGateway(ctx context.Context, gwBin string) error {
	dir, err := ConfigDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create openshell config directory: %w", err)
	}
	logPath := filepath.Join(dir, "gateway.log")
	pidPath := filepath.Join(dir, "gateway.pid")

	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open gateway log %s: %w", logPath, err)
	}
	defer logFile.Close()

	port := c.cfg.GatewayPort
	if port <= 0 {
		port = DefaultGatewayPort
	}
	args := []string{
		"--bind-address", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"--compute-driver", "docker",
		"--disable-tls",
		"--log-level", "info",
	}
	if gwTOML, err := GatewayTOMLPath(); err == nil {
		if _, statErr := os.Stat(gwTOML); statErr == nil {
			args = append(args, "--config", gwTOML)
		}
	}
	cmd := exec.Command(gwBin, args...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start native openshell-gateway (%s): %w", gwBin, err)
	}
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		return fmt.Errorf("write gateway pid file %s: %w", pidPath, err)
	}
	_ = cmd.Process.Release()

	// Wait briefly for the gateway TCP listener to come up.
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(10 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("tcp", addr, 250*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			ready = true
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	if !ready {
		detail := tailFile(logPath, 20)
		if detail != "" {
			return fmt.Errorf("openshell-gateway did not start listening on %s within 10s (log: %s):\n%s", addr, logPath, detail)
		}
		return fmt.Errorf("openshell-gateway did not start listening on %s within 10s (check %s)", addr, logPath)
	}

	// Register the local plaintext gateway endpoint with the openshell CLI.
	if bin, err := LookPath(); err == nil {
		endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
		addCmd := exec.CommandContext(ctx, bin, "gateway", "add", endpoint, "--local", "--name", "dotdev")
		_ = addCmd.Run()
		selCmd := exec.CommandContext(ctx, bin, "gateway", "select", "dotdev")
		_ = selCmd.Run()
	}
	return nil
}

func tailFile(path string, maxLines int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// GatewayDown stops the native OpenShell gateway process (if running) or the Compose stack.
func (c *Client) GatewayDown(ctx context.Context) error {
	dir, err := ConfigDir()
	if err == nil {
		pidPath := filepath.Join(dir, "gateway.pid")
		if data, readErr := os.ReadFile(pidPath); readErr == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil && pid > 0 {
				if proc, findErr := os.FindProcess(pid); findErr == nil {
					_ = proc.Signal(syscall.SIGTERM)
				}
			}
			_ = os.Remove(pidPath)
			return nil
		}
	}
	composePath, err := ComposePath()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "docker", "compose", "-f", composePath, "down")
	var stderr bytes.Buffer
	cmd.Stdout = &stderr
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("stop openshell gateway (%s): %w: %s", composePath, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// GatewayStatus runs `openshell status` and returns its trimmed output.
func (c *Client) GatewayStatus(ctx context.Context) (string, error) {
	bin, err := LookPath()
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, bin, "status")
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// InspectSandbox queries the live status of the named sandbox via `openshell`.
// Missing or stopped sandboxes are reported in SandboxState without treating absence as an error.
func (c *Client) InspectSandbox(ctx context.Context, name string) (SandboxState, error) {
	bin, err := LookPath()
	if err != nil {
		return SandboxState{Name: name, Status: "unknown"}, err
	}
	cmd := exec.CommandContext(ctx, bin, "sandbox", "get", name)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	lower := strings.ToLower(text)

	if err != nil {
		if strings.Contains(lower, "not found") ||
			strings.Contains(lower, "no such") ||
			strings.Contains(lower, "does not exist") ||
			strings.Contains(lower, "missing") {
			return SandboxState{Name: name, Status: "missing", Exists: false}, nil
		}
		if strings.Contains(lower, "stopped") || strings.Contains(lower, "exited") {
			return SandboxState{Name: name, Status: "stopped", Exists: true}, nil
		}
		return SandboxState{Name: name, Status: "unknown", Exists: false}, fmt.Errorf("status sandbox %s: %w: %s", name, err, text)
	}

	status := "running"
	switch {
	case strings.Contains(lower, "running") || strings.Contains(lower, "phase: ready"):
		status = "running"
	case strings.Contains(lower, "stopped") || strings.Contains(lower, "exited"):
		status = "stopped"
	case strings.Contains(lower, "missing") || strings.Contains(lower, "not found"):
		return SandboxState{Name: name, Status: "missing", Exists: false}, nil
	case text != "":
		status = strings.Fields(text)[0]
	}

	return SandboxState{
		Name:   name,
		Status: status,
		Exists: true,
	}, nil
}

// EnsurePersistentVolumes creates the named Docker volumes for projects and
// agent config if they do not already exist (idempotent). Volumes are labeled
// with OpenShell's default resource-admission labels so the Docker driver
// permits attaching them to the sandbox in the default workspace scope.
func (c *Client) EnsurePersistentVolumes(ctx context.Context) error {
	dockerBin, err := exec.LookPath("docker")
	if err != nil {
		return fmt.Errorf("docker CLI not found in PATH: %w", err)
	}
	for _, vol := range []string{c.cfg.ProjectsVolume, c.cfg.ConfigVolume} {
		if vol == "" {
			continue
		}
		cmd := exec.CommandContext(ctx, dockerBin, "volume", "create",
			"--label", "openshell.ai/sandbox-attachable=true",
			"--label", "openshell.ai/sandbox-attachable-workspace=default",
			"--label", "com.dotdev.managed=true",
			vol,
		)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("ensure docker volume %s: %w: %s", vol, err, strings.TrimSpace(out.String()))
		}
	}
	return nil
}

// CreateSandbox creates the OpenShell sandbox using configured name, image, policy, and persistent volumes.
func (c *Client) CreateSandbox(ctx context.Context) error {
	if err := c.EnsurePersistentVolumes(ctx); err != nil {
		return err
	}
	bin, err := LookPath()
	if err != nil {
		return err
	}
	policyPath, err := PolicyPath()
	if err != nil {
		return err
	}
	driverCfg, err := c.cfg.DriverConfigJSON()
	if err != nil {
		return fmt.Errorf("build driver config for sandbox %s: %w", c.cfg.SandboxName, err)
	}
	args := []string{
		"sandbox", "create",
		"--name", c.cfg.SandboxName,
		"--from", c.cfg.Image,
		"--policy", policyPath,
		"--driver-config-json", driverCfg,
	}
	// Re-attach all registered credential providers exclusively to this sandbox.
	if len(c.cfg.Creds) > 0 {
		seen := make(map[string]struct{}, len(c.cfg.Creds))
		keys := make([]string, 0, len(c.cfg.Creds))
		for k := range c.cfg.Creds {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			pName, _ := providerForKey(k)
			if _, ok := seen[pName]; ok {
				continue
			}
			seen[pName] = struct{}{}
			args = append(args, "--provider", pName)
		}
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(out.String())
		if strings.Contains(msg, "allow_driver_config") {
			return fmt.Errorf("create openshell sandbox %s: %w: %s\nHint: add `[openshell.drivers.docker]` with `allow_driver_config = true` to your OpenShell gateway config (e.g. /opt/homebrew/var/openshell/gateway.toml) and restart the gateway", c.cfg.SandboxName, err, msg)
		}
		return fmt.Errorf("create openshell sandbox %s: %w: %s", c.cfg.SandboxName, err, msg)
	}
	if err := c.ProvisionAgentCLIs(ctx); err != nil {
		return err
	}
	return nil
}

// Built-in, non-user-editable post-create script that installs supported agent CLIs
// into the unprivileged agent user's home directory without sudo, staying strictly
// within OpenShell's Landlock read_write paths and network policy allowlist.
const provisionAgentCLIsScript = `set -euo pipefail
export HOME=/home/agent
export PATH="/home/agent/.opencode/bin:/home/agent/.local/bin:/usr/local/bin:${PATH}"

# Ensure persistent volume subdirectories exist and link agent session/config
# directories into /workspace/config while keeping AGENTS.md symlinked to the
# read-only image file /etc/dotdev/AGENT_CONTEXT.md.
mkdir -p \
  /workspace/projects \
  /workspace/config/opencode \
  /workspace/config/opencode-data \
  /workspace/config/gemini \
  /workspace/config/copilot \
  /workspace/config/gh \
  /workspace/.config \
  /workspace/.local/share \
  /home/agent/.config \
  /home/agent/.local/share

link_dir() {
  local src="$1"
  local dst="$2"
  if [ -L "${dst}" ]; then
    ln -sfn "${src}" "${dst}"
  elif [ -d "${dst}" ]; then
    entries="$(ls -A "${dst}" 2>/dev/null || true)"
    if [ -z "${entries}" ]; then
      rmdir "${dst}"
      ln -s "${src}" "${dst}"
    elif [ "${entries}" = "AGENTS.md" ] && [ -L "${dst}/AGENTS.md" ]; then
      rm -f "${dst}/AGENTS.md"
      rmdir "${dst}"
      ln -s "${src}" "${dst}"
    fi
  elif [ ! -e "${dst}" ]; then
    ln -s "${src}" "${dst}"
  fi
}

link_dir /workspace/config/opencode /workspace/.config/opencode
link_dir /workspace/config/opencode-data /workspace/.local/share/opencode
link_dir /workspace/config/gh /workspace/.config/gh
link_dir /workspace/config/gemini /workspace/.gemini
link_dir /workspace/config/copilot /workspace/.copilot
link_dir /workspace/config/opencode /home/agent/.config/opencode
link_dir /workspace/config/opencode-data /home/agent/.local/share/opencode
link_dir /workspace/config/gh /home/agent/.config/gh
link_dir /workspace/config/gemini /home/agent/.gemini
link_dir /workspace/config/copilot /home/agent/.copilot

if [ -f /etc/dotdev/AGENT_CONTEXT.md ]; then
  ln -sf /etc/dotdev/AGENT_CONTEXT.md /workspace/config/opencode/AGENTS.md
  ln -sf /etc/dotdev/AGENT_CONTEXT.md /workspace/config/gemini/AGENTS.md
  ln -sf /etc/dotdev/AGENT_CONTEXT.md /workspace/config/copilot/AGENTS.md
fi

if ! command -v opencode >/dev/null 2>&1; then
  # Rewrite percent-encoded %2f to / because OpenShell's L7 REST proxy drops TLS
  # connections containing %2f in npmjs URL paths (e.g., @opencode-ai%2fcli-*).
  curl -fsSL https://opencode.ai/v2/install | sed 's/%2f/\//g' | bash
fi
if ! command -v agy >/dev/null 2>&1; then
  curl -fsSL https://antigravity.google/cli/install.sh | bash
fi`

// ProvisionAgentCLIs installs supported agent CLIs inside the running sandbox
// after creation using the built-in provisioning script.
func (c *Client) ProvisionAgentCLIs(ctx context.Context) error {
	bin, err := LookPath()
	if err != nil {
		return err
	}
	args := []string{
		"sandbox", "exec",
		"--name", c.cfg.SandboxName,
		"--workdir", DefaultWorkspaceDir,
		"--no-tty",
		"--",
		"bash", "-c", provisionAgentCLIsScript,
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("provision agent CLIs in sandbox %s: %w: %s", c.cfg.SandboxName, err, strings.TrimSpace(out.String()))
	}
	return nil
}

// ApplyPolicy pushes the current policy.yaml to the live OpenShell sandbox.
func (c *Client) ApplyPolicy(ctx context.Context) error {
	bin, err := LookPath()
	if err != nil {
		return err
	}
	policyPath, err := PolicyPath()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, "policy", "set", c.cfg.SandboxName, "--policy", policyPath)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("apply policy to sandbox %s: %w: %s", c.cfg.SandboxName, err, strings.TrimSpace(out.String()))
	}
	return nil
}

// StartSandbox starts the OpenShell sandbox.
func (c *Client) StartSandbox(ctx context.Context) error {
	bin, err := LookPath()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, "sandbox", "start", c.cfg.SandboxName)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("start openshell sandbox %s: %w: %s", c.cfg.SandboxName, err, strings.TrimSpace(out.String()))
	}
	return nil
}

// StopSandbox stops the OpenShell sandbox.
func (c *Client) StopSandbox(ctx context.Context) error {
	bin, err := LookPath()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, "sandbox", "stop", c.cfg.SandboxName)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("stop openshell sandbox %s: %w: %s", c.cfg.SandboxName, err, strings.TrimSpace(out.String()))
	}
	return nil
}

// DeleteSandbox removes the OpenShell sandbox and, when removeVolume is true,
// removes the persistent projects and config named Docker volumes.
func (c *Client) DeleteSandbox(ctx context.Context, removeVolume bool) error {
	bin, err := LookPath()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, "sandbox", "delete", c.cfg.SandboxName)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("delete openshell sandbox %s: %w: %s", c.cfg.SandboxName, err, strings.TrimSpace(out.String()))
	}
	if removeVolume {
		if dockerBin, err := exec.LookPath("docker"); err == nil {
			for _, vol := range []string{c.cfg.ProjectsVolume, c.cfg.ConfigVolume} {
				if vol == "" {
					continue
				}
				rmCmd := exec.CommandContext(ctx, dockerBin, "volume", "rm", "-f", vol)
				_ = rmCmd.Run()
			}
		}
	}
	return nil
}

// Exec runs a command inside the OpenShell sandbox, defaulting Workdir to /workspace,
// connecting standard streams, and returning the command's exit code.
func (c *Client) Exec(ctx context.Context, opts ExecOptions) (int, error) {
	if len(opts.Cmd) == 0 {
		return 1, fmt.Errorf("exec command cannot be empty")
	}
	bin, err := LookPath()
	if err != nil {
		return 1, err
	}

	workdir := opts.Workdir
	if workdir == "" {
		workdir = DefaultWorkspaceDir
	}

	args := []string{"sandbox", "exec", "--name", c.cfg.SandboxName, "--workdir", workdir}
	if opts.TTY {
		args = append(args, "--tty")
	} else {
		args = append(args, "--no-tty")
	}
	args = append(args, "--")
	args = append(args, opts.Cmd...)

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	err = cmd.Run()
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return 1, fmt.Errorf("exec in openshell sandbox %s: %w", c.cfg.SandboxName, err)
}

// Shell attaches an interactive shell inside the OpenShell sandbox via `openshell sandbox connect`.
func (c *Client) Shell(ctx context.Context) (int, error) {
	bin, err := LookPath()
	if err != nil {
		return 1, err
	}
	cmd := exec.CommandContext(ctx, bin, "sandbox", "connect", c.cfg.SandboxName)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err = cmd.Run()
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return 1, fmt.Errorf("connect to openshell sandbox %s: %w", c.cfg.SandboxName, err)
}

// ensureProviderProfile imports a minimal OpenShell provider profile if not already present.
func ensureProviderProfile(ctx context.Context, bin, name, providerType, key string, allowHosts []string) error {
	// Check if profile already exists.
	chk := exec.CommandContext(ctx, bin, "profile", "describe", name)
	if err := chk.Run(); err == nil {
		return nil
	}

	var profileYAML string
	switch providerType {
	case "openrouter":
		profileYAML = buildProfileYAML(name, "OpenRouter", "OpenRouter inference API", "inference", true, "api_key", []string{"OPENROUTER_API_KEY"}, []string{"openrouter.ai"})
	case "github":
		profileYAML = buildProfileYAML(name, "GitHub", "GitHub API and CLI authentication", "source_control", false, "token", []string{"GH_TOKEN", "GITHUB_TOKEN"}, []string{"api.github.com", "github.com"})
	default:
		hosts := allowHosts
		if len(hosts) == 0 {
			return fmt.Errorf("provider profile %q not found; pass at least one --allow-host to generate it automatically", providerType)
		}
		profileYAML = buildProfileYAML(name, name, "dotdev-managed provider profile for "+key, "inference", false, "token", []string{key}, hosts)
	}

	tmp, err := os.CreateTemp("", "dotdev-profile-*.yaml")
	if err != nil {
		return fmt.Errorf("create temp profile file for %s: %w", name, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(profileYAML); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp profile file for %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp profile file for %s: %w", name, err)
	}

	imp := exec.CommandContext(ctx, bin, "profile", "import", "-f", tmpName)
	var out bytes.Buffer
	imp.Stdout = &out
	imp.Stderr = &out
	if err := imp.Run(); err != nil {
		return fmt.Errorf("import openshell provider profile %s: %w: %s", name, err, strings.TrimSpace(out.String()))
	}
	return nil
}

func buildProfileYAML(id, displayName, desc, category string, inference bool, credName string, envVars, hosts []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "id: %s\n", id)
	fmt.Fprintf(&b, "display_name: %s\n", displayName)
	fmt.Fprintf(&b, "description: %s\n", desc)
	fmt.Fprintf(&b, "category: %s\n", category)
	if inference {
		b.WriteString("inference_capable: true\n")
	}
	b.WriteString("credentials:\n")
	fmt.Fprintf(&b, "  - name: %s\n", credName)
	fmt.Fprintf(&b, "    description: %s credential\n", displayName)
	fmt.Fprintf(&b, "    env_vars: [%s]\n", strings.Join(envVars, ", "))
	b.WriteString("    required: true\n")
	b.WriteString("    auth_style: bearer\n")
	b.WriteString("    header_name: authorization\n")
	b.WriteString("discovery:\n")
	fmt.Fprintf(&b, "  credentials: [%s]\n", credName)
	b.WriteString("endpoints:\n")
	for _, h := range hosts {
		fmt.Fprintf(&b, "  - host: %s\n", h)
		b.WriteString("    port: 443\n")
		b.WriteString("    protocol: rest\n")
		b.WriteString("    access: read-write\n")
		b.WriteString("    enforcement: enforce\n")
	}
	return b.String()
}

// providerForKey maps a credential env var key to an OpenShell provider name and type.
func providerForKey(key string) (name string, providerType string) {
	switch strings.ToUpper(strings.TrimSpace(key)) {
	case "OPENROUTER_API_KEY":
		return "openrouter", "openrouter"
	case "GH_TOKEN", "GITHUB_TOKEN":
		return "github", "github"
	default:
		clean := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(key), "_", "-"))
		return clean, "generic"
	}
}

// SetCredential registers a credential in OpenShell's gateway provider store
// and attaches it strictly to this sandbox (never shared with other sandboxes).
// The secret value is passed exclusively via environment variable (`--credential <KEY>`)
// and never as a CLI flag value or written to disk.
func (c *Client) SetCredential(ctx context.Context, key, value string, allowHosts []string) error {
	if err := ValidateCredKey(key); err != nil {
		return err
	}
	if value == "" {
		return fmt.Errorf("secret value for %s cannot be empty", key)
	}
	for _, h := range allowHosts {
		if _, err := NormalizeHost(h); err != nil {
			return fmt.Errorf("invalid allow host for %s: %w", key, err)
		}
	}
	bin, err := LookPath()
	if err != nil {
		return err
	}

	pName, pType := providerForKey(key)
	if err := ensureProviderProfile(ctx, bin, pName, pType, key, allowHosts); err != nil {
		return err
	}
	env := append(os.Environ(), key+"="+value)

	runCmd := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Env = env
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err := cmd.Run()
		return strings.TrimSpace(out.String()), err
	}

	msg, err := runCmd("provider", "create", "--name", pName, "--type", pType, "--credential", key)
	if err != nil {
		lower := strings.ToLower(msg)
		if strings.Contains(lower, "already exists") || strings.Contains(lower, "conflict") {
			updMsg, updErr := runCmd("provider", "update", pName, "--credential", key)
			if updErr != nil {
				return fmt.Errorf("update openshell provider %s for %s: %w: %s", pName, key, updErr, updMsg)
			}
		} else {
			return fmt.Errorf("create openshell provider %s for %s: %w: %s", pName, key, err, msg)
		}
	}

	// Attach provider strictly to this sandbox if it exists.
	st, inspectErr := c.InspectSandbox(ctx, c.cfg.SandboxName)
	if inspectErr == nil && st.Exists {
		attachCmd := exec.CommandContext(ctx, bin, "sandbox", "provider", "attach", c.cfg.SandboxName, pName)
		var out bytes.Buffer
		attachCmd.Stdout = &out
		attachCmd.Stderr = &out
		if attachErr := attachCmd.Run(); attachErr != nil {
			attachText := strings.TrimSpace(out.String())
			if !strings.Contains(strings.ToLower(attachText), "already attached") {
				return fmt.Errorf("attach provider %s to sandbox %s: %w: %s", pName, c.cfg.SandboxName, attachErr, attachText)
			}
		}
	}
	return nil
}

// RemoveCredential detaches the credential's provider from this sandbox and deletes it from OpenShell.
func (c *Client) RemoveCredential(ctx context.Context, key string) error {
	if err := ValidateCredKey(key); err != nil {
		return err
	}
	bin, err := LookPath()
	if err != nil {
		return err
	}
	pName, _ := providerForKey(key)

	// Best-effort detach if sandbox exists.
	if st, inspectErr := c.InspectSandbox(ctx, c.cfg.SandboxName); inspectErr == nil && st.Exists {
		detachCmd := exec.CommandContext(ctx, bin, "sandbox", "provider", "detach", c.cfg.SandboxName, pName)
		_ = detachCmd.Run()
	}

	cmd := exec.CommandContext(ctx, bin, "provider", "delete", pName)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("delete openshell provider %s for %s: %w: %s", pName, key, err, strings.TrimSpace(out.String()))
	}
	return nil
}
