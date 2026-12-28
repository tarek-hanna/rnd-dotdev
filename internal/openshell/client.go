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

// CreateSandbox creates the OpenShell sandbox using configured name, image, policy, and workspace volume.
func (c *Client) CreateSandbox(ctx context.Context) error {
	bin, err := LookPath()
	if err != nil {
		return err
	}
	policyPath, err := PolicyPath()
	if err != nil {
		return err
	}
	args := []string{
		"sandbox", "create",
		"--name", c.cfg.SandboxName,
		"--from", c.cfg.Image,
		"--policy", policyPath,
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("create openshell sandbox %s: %w: %s", c.cfg.SandboxName, err, strings.TrimSpace(out.String()))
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

// DeleteSandbox removes the OpenShell sandbox and optionally its workspace volume.
func (c *Client) DeleteSandbox(ctx context.Context, removeVolume bool) error {
	bin, err := LookPath()
	if err != nil {
		return err
	}
	args := []string{"sandbox", "delete", c.cfg.SandboxName}
	if removeVolume {
		args = append(args, "--volumes")
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("delete openshell sandbox %s: %w: %s", c.cfg.SandboxName, err, strings.TrimSpace(out.String()))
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

// SetCredential registers a credential in OpenShell's credential store.
// The secret value is passed exclusively via stdin (never as a CLI flag or argument).
func (c *Client) SetCredential(ctx context.Context, key, value string, allowHosts []string) error {
	if err := ValidateCredKey(key); err != nil {
		return err
	}
	if value == "" {
		return fmt.Errorf("secret value for %s cannot be empty", key)
	}
	bin, err := LookPath()
	if err != nil {
		return err
	}

	args := []string{"creds", "set", key, "--stdin"}
	for _, h := range allowHosts {
		norm, err := NormalizeHost(h)
		if err != nil {
			return fmt.Errorf("invalid allow host for %s: %w", key, err)
		}
		args = append(args, "--allow-host", norm)
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = strings.NewReader(value)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("set credential %s in openshell: %w: %s", key, err, strings.TrimSpace(out.String()))
	}
	return nil
}

// RemoveCredential deletes a credential from OpenShell's credential store.
func (c *Client) RemoveCredential(ctx context.Context, key string) error {
	if err := ValidateCredKey(key); err != nil {
		return err
	}
	bin, err := LookPath()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, "creds", "remove", key)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("remove credential %s from openshell: %w: %s", key, err, strings.TrimSpace(out.String()))
	}
	return nil
}
