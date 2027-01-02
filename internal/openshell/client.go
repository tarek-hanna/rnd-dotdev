package openshell

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

	"golang.org/x/term"
	"gopkg.in/yaml.v3"
)

// Client wraps host interactions with the `openshell` CLI and Docker CLI.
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

// LookPath locates the `openshell` binary in PATH or standard macOS/Linux/local install paths.
// If missing, it returns an actionable error pointing to InstallDocsURL.
func LookPath() (string, error) {
	if path, err := exec.LookPath("openshell"); err == nil {
		return path, nil
	}
	candidates := []string{
		"/opt/homebrew/bin/openshell",
		"/usr/local/bin/openshell",
		"/usr/bin/openshell",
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
// or conventional libexec/lib/bin install directories.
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
		"/usr/lib/openshell/openshell-driver-docker",
		"/usr/bin/openshell-driver-docker",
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

// dockerDriverSHA256 maps release target triples to pinned SHA-256 digests
// for DefaultDockerDriverVersion (v0.1.12).
var dockerDriverSHA256 = map[string]string{
	"aarch64-apple-darwin":      "30d916b71fd0aac722815693044cd97f6a4ed624d4dd8e75bc9c26d401ea5ca7",
	"aarch64-unknown-linux-gnu": "4e9e7d5cf543296038d632f5d9b785417246a631b7d93c766fc61215632632de",
	"x86_64-unknown-linux-gnu":  "ac78851c1913aebde0fa952266f8cdd77515b67941ed3abaa165e81fd4733efc",
}

// dockerDriverExpectedSHA256 returns the pinned SHA-256 digest for the given release triple.
func dockerDriverExpectedSHA256(triple string) (string, error) {
	sum, ok := dockerDriverSHA256[triple]
	if !ok || sum == "" {
		return "", fmt.Errorf("no pinned SHA-256 checksum for openshell-driver-docker %s (%s)", DefaultDockerDriverVersion, triple)
	}
	return sum, nil
}

// dockerDriverArchiveURL returns the prebuilt openshell-driver-docker tarball URL
// and target triple for the current OS/arch.
func dockerDriverArchiveURL() (url, triple string, err error) {
	switch runtime.GOOS {
	case "darwin":
		if isAppleSiliconMac() {
			triple = "aarch64-apple-darwin"
		} else {
			return "", "", fmt.Errorf("no prebuilt openshell-driver-docker archive found for Intel macOS (%s/%s)", runtime.GOOS, runtime.GOARCH)
		}
	case "linux":
		switch runtime.GOARCH {
		case "arm64":
			triple = "aarch64-unknown-linux-gnu"
		case "amd64":
			triple = "x86_64-unknown-linux-gnu"
		default:
			return "", "", fmt.Errorf("no prebuilt openshell-driver-docker archive for %s/%s", runtime.GOOS, runtime.GOARCH)
		}
	default:
		return "", "", fmt.Errorf("no prebuilt openshell-driver-docker archive for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	return fmt.Sprintf(
		"https://github.com/ai-openshell/openshell/releases/download/%s/openshell-driver-docker-%s.tar.gz",
		DefaultDockerDriverVersion, triple,
	), triple, nil
}

// verifyFileSHA256 computes the SHA-256 digest of path and compares it against expectedHex.
func verifyFileSHA256(path, expectedHex string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open %s for checksum verification: %w", path, err)
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("hash %s: %w", path, err)
	}
	actual := hex.EncodeToString(h.Sum(nil))
	expected := strings.ToLower(strings.TrimSpace(expectedHex))
	if actual != expected {
		return fmt.Errorf("SHA-256 mismatch for %s: got %s, want %s", path, actual, expected)
	}
	return nil
}

// InstallDockerDriver downloads the prebuilt openshell-driver-docker binary into
// ~/.local/libexec/openshell/openshell-driver-docker (mode 0755).
func InstallDockerDriver(ctx context.Context, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	url, triple, err := dockerDriverArchiveURL()
	if err != nil {
		return err
	}
	expectedSHA, err := dockerDriverExpectedSHA256(triple)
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

	if err := verifyFileSHA256(tarPath, expectedSHA); err != nil {
		return fmt.Errorf("verify openshell-driver-docker download: %w", err)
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
	if err := writeFileAtomic(destPath, data, 0o755); err != nil {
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
			// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
			cmd = exec.CommandContext(ctx, "sh", "-c", scriptCmd)
		}
	case "linux":
		fmt.Fprintf(out, "Detected Linux (%s); installing OpenShell via %s...\n", runtime.GOARCH, InstallScriptURL)
		// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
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

// CheckDockerImage checks whether imageTag exists locally in Docker using the Docker CLI.
func CheckDockerImage(ctx context.Context, imageTag string) (bool, error) {
	dockerBin, err := exec.LookPath("docker")
	if err != nil {
		return false, fmt.Errorf("docker CLI not found in PATH: %w", err)
	}
	cmd := exec.CommandContext(ctx, dockerBin, "image", "inspect", imageTag)
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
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
		"/usr/bin/openshell-gateway",
		"/usr/libexec/openshell/openshell-gateway",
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

// GatewayUp ensures the host's mTLS OpenShell gateway service is started.
func (c *Client) GatewayUp(ctx context.Context) error {
	if _, err := c.GatewayStatus(ctx); err == nil {
		return nil
	}
	switch runtime.GOOS {
	case "darwin":
		brewBin, err := exec.LookPath("brew")
		if err != nil {
			return fmt.Errorf("OpenShell gateway is not reachable and Homebrew was not found to start `sh.brew.openshell`")
		}
		var cmd *exec.Cmd
		if isAppleSiliconMac() && runtime.GOARCH == "amd64" {
			if _, err := os.Stat("/opt/homebrew/bin/brew"); err == nil {
				cmd = exec.CommandContext(ctx, "arch", "-arm64", "/opt/homebrew/bin/brew", "services", "start", "openshell")
			}
		}
		if cmd == nil {
			// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
			cmd = exec.CommandContext(ctx, brewBin, "services", "start", "openshell")
		}
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("start Homebrew openshell gateway: %w: %s", err, strings.TrimSpace(out.String()))
		}
		return nil

	case "linux":
		systemctlBin, err := exec.LookPath("systemctl")
		if err != nil {
			return fmt.Errorf("OpenShell gateway is not reachable and `systemctl` was not found in PATH; start `openshell-gateway` manually or install the systemd unit and run `systemctl --user enable --now openshell-gateway` (or `sudo systemctl enable --now openshell-gateway` if installed system-wide)")
		}
		// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
		cmd := exec.CommandContext(ctx, systemctlBin, "--user", "start", "openshell-gateway")
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err == nil {
			return nil
		} else {
			stderrMsg := strings.TrimSpace(out.String())
			// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
			sysChk := exec.CommandContext(ctx, systemctlBin, "list-unit-files", "openshell-gateway.service")
			sysOut, sysErr := sysChk.CombinedOutput()
			if sysErr == nil && strings.Contains(string(sysOut), "openshell-gateway.service") {
				return fmt.Errorf("OpenShell gateway is not reachable; failed to start systemd user service (`systemctl --user start openshell-gateway`: %w: %s). A system-wide openshell-gateway.service unit is installed; run `sudo systemctl enable --now openshell-gateway` (or `systemctl --user enable --now openshell-gateway` for a user service)", err, stderrMsg)
			}
			return fmt.Errorf("OpenShell gateway is not reachable; failed to start systemd user service (`systemctl --user start openshell-gateway`: %w: %s). Run `systemctl --user enable --now openshell-gateway` (or `sudo systemctl enable --now openshell-gateway` if installed system-wide)", err, stderrMsg)
		}

	default:
		return fmt.Errorf("OpenShell gateway is not reachable; automatic gateway startup is not supported on %s/%s — start `openshell-gateway` manually", runtime.GOOS, runtime.GOARCH)
	}
}

// GatewayDown stops the host's managed OpenShell gateway service.
func (c *Client) GatewayDown(ctx context.Context) error {
	switch runtime.GOOS {
	case "darwin":
		brewBin, err := exec.LookPath("brew")
		if err != nil {
			return nil
		}
		var cmd *exec.Cmd
		if isAppleSiliconMac() && runtime.GOARCH == "amd64" {
			if _, err := os.Stat("/opt/homebrew/bin/brew"); err == nil {
				cmd = exec.CommandContext(ctx, "arch", "-arm64", "/opt/homebrew/bin/brew", "services", "stop", "openshell")
			}
		}
		if cmd == nil {
			// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
			cmd = exec.CommandContext(ctx, brewBin, "services", "stop", "openshell")
		}
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("stop Homebrew openshell gateway: %w: %s", err, strings.TrimSpace(out.String()))
		}
		return nil

	case "linux":
		systemctlBin, err := exec.LookPath("systemctl")
		if err != nil {
			return nil
		}
		// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
		cmd := exec.CommandContext(ctx, systemctlBin, "--user", "stop", "openshell-gateway")
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(out.String())
			lower := strings.ToLower(msg)
			if strings.Contains(lower, "not loaded") ||
				strings.Contains(lower, "could not be found") ||
				strings.Contains(lower, "not-found") ||
				strings.Contains(lower, "no such file") {
				return nil
			}
			return fmt.Errorf("stop systemd openshell-gateway user service: %w: %s", err, msg)
		}
		return nil

	default:
		return nil
	}
}

// DoctorCheck represents a single prerequisite verification result.
type DoctorCheck struct {
	Name   string
	OK     bool
	Detail string
}

func dockerCheckNameForOS(goos string) string {
	switch goos {
	case "darwin":
		return "Docker Desktop"
	case "linux":
		return "Docker Engine"
	default:
		return "Docker"
	}
}

func formatDockerErrorForOS(goos, output string) string {
	trimmed := strings.TrimSpace(output)
	lower := strings.ToLower(trimmed)
	switch goos {
	case "linux":
		if strings.Contains(lower, "permission denied") {
			return "daemon socket permission denied (run `sudo usermod -aG docker $USER` and log out/in)"
		}
		if strings.Contains(lower, "cannot connect") ||
			strings.Contains(lower, "no such file") ||
			strings.Contains(lower, "connection refused") {
			return "daemon not reachable (run `sudo systemctl enable --now docker`)"
		}
		if trimmed != "" {
			firstLine := strings.TrimSpace(strings.Split(trimmed, "\n")[0])
			if firstLine != "" {
				return "daemon not reachable (" + firstLine + ")"
			}
		}
		return "daemon not reachable"
	case "darwin":
		return "daemon not reachable (start Docker Desktop)"
	default:
		return "daemon not reachable"
	}
}

func gatewayUnreachableHintForOS(goos string) string {
	switch goos {
	case "darwin":
		return "unreachable (ensure Docker Desktop host networking is enabled and run `brew services restart openshell`)"
	case "linux":
		return "unreachable (run `systemctl --user enable --now openshell-gateway` and inspect `journalctl --user -u openshell-gateway -n 50`)"
	default:
		return "unreachable (ensure openshell-gateway is running and check `openshell status`)"
	}
}

func gatewayRestartHintForOS(goos string) string {
	switch goos {
	case "darwin":
		return "`brew services restart openshell`"
	case "linux":
		return "`systemctl --user restart openshell-gateway`"
	default:
		return "restart openshell-gateway"
	}
}

func formatRestartAction(restartHint string) string {
	if strings.HasPrefix(restartHint, "`") {
		return "and run " + restartHint
	}
	return "and " + restartHint
}

// RunDoctorChecks verifies the host prerequisites for dotdev v2.
func (c *Client) RunDoctorChecks(ctx context.Context) []DoctorCheck {
	checks := make([]DoctorCheck, 0, 5)
	dockerName := dockerCheckNameForOS(runtime.GOOS)

	if dockerBin, err := exec.LookPath("docker"); err != nil {
		checks = append(checks, DoctorCheck{Name: "docker CLI", OK: false, Detail: "not found in PATH"})
	} else {
		cmd := exec.CommandContext(ctx, dockerBin, "info", "--format", "{{.ServerVersion}}")
		out, err := cmd.CombinedOutput()
		if err != nil {
			checks = append(checks, DoctorCheck{Name: dockerName, OK: false, Detail: formatDockerErrorForOS(runtime.GOOS, string(out))})
		} else {
			checks = append(checks, DoctorCheck{Name: dockerName, OK: true, Detail: "running (v" + strings.TrimSpace(string(out)) + ")"})
		}
	}

	if bin, err := LookPath(); err != nil {
		checks = append(checks, DoctorCheck{Name: "openshell CLI", OK: false, Detail: "not installed (run `dotdev init`)"})
	} else {
		checks = append(checks, DoctorCheck{Name: "openshell CLI", OK: true, Detail: bin})
	}

	if driverPath, err := LookPathDockerDriver(); err != nil {
		checks = append(checks, DoctorCheck{Name: "openshell-driver-docker", OK: false, Detail: "missing (run `dotdev init`)"})
	} else {
		checks = append(checks, DoctorCheck{Name: "openshell-driver-docker", OK: true, Detail: driverPath})
	}

	if _, err := c.GatewayStatus(ctx); err != nil {
		checks = append(checks, DoctorCheck{Name: "OpenShell gateway (mTLS)", OK: false, Detail: gatewayUnreachableHintForOS(runtime.GOOS)})
	} else {
		checks = append(checks, DoctorCheck{Name: "OpenShell gateway (mTLS)", OK: true, Detail: "reachable"})
	}

	gwCfgPath := gatewayTOMLPath()
	restartAction := formatRestartAction(gatewayRestartHintForOS(runtime.GOOS))
	found, matchedPath, unreadable := checkAllowDriverConfig(gwCfgPath)
	switch {
	case found:
		checks = append(checks, DoctorCheck{Name: "allow_driver_config", OK: true, Detail: matchedPath})
	case unreadable:
		checks = append(checks, DoctorCheck{
			Name:   "allow_driver_config",
			OK:     false,
			Detail: fmt.Sprintf("not found at %s (create it with `[openshell.drivers.docker]` + `allow_driver_config = true` %s)", gwCfgPath, restartAction),
		})
	default:
		checks = append(checks, DoctorCheck{
			Name:   "allow_driver_config",
			OK:     false,
			Detail: fmt.Sprintf("add `[openshell.drivers.docker]` + `allow_driver_config = true` to %s %s", gwCfgPath, restartAction),
		})
	}

	return checks
}

func appendUniquePath(dst []string, p string) []string {
	p = strings.TrimSpace(p)
	if p == "" {
		return dst
	}
	for _, existing := range dst {
		if existing == p {
			return dst
		}
	}
	return append(dst, p)
}

func gatewayTOMLPathsForOS(goos string, appleSilicon bool, xdgConfigHome, home string) []string {
	var paths []string
	appendUserPaths := func() {
		if xdg := strings.TrimSpace(xdgConfigHome); xdg != "" {
			paths = appendUniquePath(paths, filepath.Join(xdg, "openshell", "gateway.toml"))
		}
		if h := strings.TrimSpace(home); h != "" {
			paths = appendUniquePath(paths, filepath.Join(h, ".config", "openshell", "gateway.toml"))
		}
	}

	switch goos {
	case "darwin":
		if appleSilicon {
			paths = appendUniquePath(paths, "/opt/homebrew/var/openshell/gateway.toml")
			paths = appendUniquePath(paths, "/usr/local/var/openshell/gateway.toml")
		} else {
			paths = appendUniquePath(paths, "/usr/local/var/openshell/gateway.toml")
			paths = appendUniquePath(paths, "/opt/homebrew/var/openshell/gateway.toml")
		}
		appendUserPaths()
	case "linux":
		appendUserPaths()
		paths = appendUniquePath(paths, "/etc/openshell/gateway.toml")
		paths = appendUniquePath(paths, "/var/lib/openshell/gateway.toml")
	default:
		appendUserPaths()
	}

	return paths
}

func gatewayDropInFiles(gwCfgPath string) []string {
	dropInDir := filepath.Join(filepath.Dir(gwCfgPath), "gateway.d")
	entries, err := os.ReadDir(dropInDir)
	if err != nil {
		return nil
	}
	var files []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".toml") {
			continue
		}
		files = append(files, filepath.Join(dropInDir, name))
	}
	sort.Strings(files)
	return files
}

func resolveGatewayTOMLPath(candidates []string) string {
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
		if len(gatewayDropInFiles(p)) > 0 {
			return p
		}
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return "/etc/openshell/gateway.toml"
}

func gatewayTOMLPath() string {
	home, _ := os.UserHomeDir()
	candidates := gatewayTOMLPathsForOS(runtime.GOOS, isAppleSiliconMac(), os.Getenv("XDG_CONFIG_HOME"), home)
	return resolveGatewayTOMLPath(candidates)
}

// parseDockerAllowDriverConfig parses a single TOML file independently and returns
// the effective boolean value of `allow_driver_config` within `[openshell.drivers.docker]`
// (or dotted `openshell.drivers.docker.allow_driver_config`), plus whether it was set.
func parseDockerAllowDriverConfig(text string) (val bool, set bool) {
	currentTable := ""
	for _, rawLine := range strings.Split(text, "\n") {
		line := rawLine
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[[") && strings.HasSuffix(line, "]]") {
			currentTable = strings.TrimSpace(line[2 : len(line)-2])
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			currentTable = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		key, rawVal, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		rawVal = strings.TrimSpace(rawVal)

		isDockerAllowKey := (currentTable == "openshell.drivers.docker" && key == "allow_driver_config") ||
			(currentTable == "" && key == "openshell.drivers.docker.allow_driver_config") ||
			(currentTable == "openshell.drivers" && key == "docker.allow_driver_config") ||
			(currentTable == "openshell" && key == "drivers.docker.allow_driver_config")
		if !isDockerAllowKey {
			continue
		}
		switch rawVal {
		case "true":
			val = true
			set = true
		case "false":
			val = false
			set = true
		}
	}
	return val, set
}

func checkAllowDriverConfig(gwCfgPath string) (found bool, matchedPath string, unreadable bool) {
	files := make([]string, 0, 4)
	files = append(files, gwCfgPath)
	files = append(files, gatewayDropInFiles(gwCfgPath)...)

	anyReadable := false
	effectiveVal := false
	effectivePath := gwCfgPath

	for _, p := range files {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		anyReadable = true
		if val, set := parseDockerAllowDriverConfig(string(data)); set {
			effectiveVal = val
			effectivePath = p
		}
	}

	if !anyReadable {
		return false, gwCfgPath, true
	}
	if effectiveVal {
		return true, effectivePath, false
	}
	return false, gwCfgPath, false
}

// GatewayStatus runs `openshell status` and returns its trimmed output.
func (c *Client) GatewayStatus(ctx context.Context) (string, error) {
	bin, err := LookPath()
	if err != nil {
		return "", err
	}
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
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
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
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
		args := []string{
			"volume", "create",
			"--label", "openshell.ai/sandbox-attachable=true",
			"--label", "openshell.ai/sandbox-attachable-workspace=default",
			"--label", "com.dotdev.managed=true",
		}
		if ws := strings.TrimSpace(c.cfg.WorkspaceName); ws != "" {
			args = append(args, "--label", "com.dotdev.workspace="+ws)
		}
		args = append(args, vol)
		cmd := exec.CommandContext(ctx, dockerBin, args...)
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
	policyPath, err := c.cfg.ActivePolicyPath()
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
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, bin, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(out.String())
		if strings.Contains(msg, "allow_driver_config") {
			gwCfgPath := gatewayTOMLPath()
			restartAction := formatRestartAction(gatewayRestartHintForOS(runtime.GOOS))
			return fmt.Errorf("create openshell sandbox %s: %w: %s\nHint: add `[openshell.drivers.docker]` with `allow_driver_config = true` to your OpenShell gateway config (e.g. %s) %s", c.cfg.SandboxName, err, msg, gwCfgPath, restartAction)
		}
		return fmt.Errorf("create openshell sandbox %s: %w: %s", c.cfg.SandboxName, err, msg)
	}
	if err := c.ProvisionAgentCLIs(ctx); err != nil {
		return err
	}
	if err := c.SyncGHSigning(ctx); err != nil {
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
  /workspace/config/antigravity \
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
    elif [ "${entries}" = "AGENTS.md" ] && [ -L "${dst}/AGENTS.md" ] && [ "$(readlink "${dst}/AGENTS.md")" = "/etc/dotdev/AGENT_CONTEXT.md" ]; then
      rm -f "${dst}/AGENTS.md"
      rmdir "${dst}"
      ln -s "${src}" "${dst}"
    else
      echo "ERROR: ${dst} is non-empty and cannot be linked to persistent path ${src}." >&2
      exit 1
    fi
  elif [ ! -e "${dst}" ]; then
    ln -s "${src}" "${dst}"
  fi
}

link_dir /workspace/config/opencode /workspace/.config/opencode
link_dir /workspace/config/opencode-data /workspace/.local/share/opencode
link_dir /workspace/config/gh /workspace/.config/gh
link_dir /workspace/config/antigravity /workspace/.config/antigravity
link_dir /workspace/config/gemini /workspace/.gemini
link_dir /workspace/config/copilot /workspace/.copilot
link_dir /workspace/config/opencode /home/agent/.config/opencode
link_dir /workspace/config/opencode-data /home/agent/.local/share/opencode
link_dir /workspace/config/gh /home/agent/.config/gh
link_dir /workspace/config/antigravity /home/agent/.config/antigravity
link_dir /workspace/config/gemini /home/agent/.gemini
link_dir /workspace/config/copilot /home/agent/.copilot

if [ -f /etc/dotdev/AGENT_CONTEXT.md ]; then
  for target in \
    /workspace/config/opencode/AGENTS.md \
    /workspace/config/gemini/AGENTS.md \
    /workspace/config/copilot/AGENTS.md; do
    if [ ! -e "${target}" ] && [ ! -L "${target}" ]; then
      ln -s /etc/dotdev/AGENT_CONTEXT.md "${target}"
    elif [ -L "${target}" ] && [ "$(readlink "${target}")" = "/etc/dotdev/AGENT_CONTEXT.md" ]; then
      ln -sfn /etc/dotdev/AGENT_CONTEXT.md "${target}"
    fi
  done
fi

if [ -f /workspace/config/gitconfig ]; then
  ln -sfn /workspace/config/gitconfig /workspace/.gitconfig
  ln -sfn /workspace/config/gitconfig /home/agent/.gitconfig
fi

if ! command -v opencode >/dev/null 2>&1; then
  # Rewrite percent-encoded %2f to / because OpenShell's L7 REST proxy drops TLS
  # connections containing %2f in npmjs URL paths (e.g., @opencode-ai%2fcli-*).
  curl -fsSL https://opencode.ai/v2/install | sed 's/%2f/\//g' | bash
fi
if ! command -v agy >/dev/null 2>&1; then
  curl -fsSL https://antigravity.google/cli/install.sh | bash
fi
if ! command -v copilot >/dev/null 2>&1; then
  PREFIX=/home/agent/.local bash -euo pipefail -c 'curl -fsSL https://raw.githubusercontent.com/github/copilot-cli/refs/heads/main/install.sh | bash'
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
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, bin, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("provision agent CLIs in sandbox %s: %w: %s", c.cfg.SandboxName, err, strings.TrimSpace(out.String()))
	}
	return nil
}

// LintPolicy validates policyPath offline using `openshell policy lint`.
func (c *Client) LintPolicy(ctx context.Context, policyPath string) error {
	bin, err := LookPath()
	if err != nil {
		return err
	}
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, bin, "policy", "lint", policyPath)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("lint policy %s: %w: %s", policyPath, err, strings.TrimSpace(out.String()))
	}
	return nil
}

// ApplyPolicy pushes the current policy.yaml to the live OpenShell sandbox.
func (c *Client) ApplyPolicy(ctx context.Context) error {
	bin, err := LookPath()
	if err != nil {
		return err
	}
	policyPath, err := c.cfg.ActivePolicyPath()
	if err != nil {
		return err
	}
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, bin, "policy", "set", c.cfg.SandboxName, "--policy", policyPath)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("apply policy to sandbox %s: %w: %s", c.cfg.SandboxName, err, strings.TrimSpace(out.String()))
	}
	return nil
}

// SSHConfig returns the OpenSSH Host configuration block generated by OpenShell
// for this sandbox via `openshell sandbox ssh-config <sandbox>`.
func (c *Client) SSHConfig(ctx context.Context) (string, error) {
	bin, err := LookPath()
	if err != nil {
		return "", err
	}
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, bin, "sandbox", "ssh-config", c.cfg.SandboxName)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("get ssh config for sandbox %s: %w: %s", c.cfg.SandboxName, err, strings.TrimSpace(stderr.String()))
	}
	out := strings.TrimSpace(stdout.String())
	if out == "" {
		return "", fmt.Errorf("empty ssh config returned for sandbox %s", c.cfg.SandboxName)
	}
	return out + "\n", nil
}

// StartSandbox starts the OpenShell sandbox.
func (c *Client) StartSandbox(ctx context.Context) error {
	bin, err := LookPath()
	if err != nil {
		return err
	}
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, bin, "sandbox", "start", c.cfg.SandboxName)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return formatStartSandboxError(c.cfg.SandboxName, c.cfg.WorkspaceName, err, out.String())
	}
	return nil
}

func formatStartSandboxError(sandboxName, workspaceName string, err error, rawOut string) error {
	msg := strings.TrimSpace(rawOut)
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "supervisor authentication bundle does not match runtime session") ||
		strings.Contains(lower, "supervisor authentication bundle does not match runtime generation") {
		rebuildCmd := "dotdev rebuild"
		if ws := strings.TrimSpace(workspaceName); ws != "" {
			rebuildCmd = fmt.Sprintf("dotdev rebuild -w %s", ws)
		}
		return fmt.Errorf(
			"start openshell sandbox %s: %w: %s\nHint: OpenShell's Docker driver hit a stale runtime session mismatch (upstream issue #6614). Run `%s` to recreate the sandbox (persistent projects/config volumes and credentials are preserved).",
			sandboxName, err, msg, rebuildCmd,
		)
	}
	return fmt.Errorf("start openshell sandbox %s: %w: %s", sandboxName, err, msg)
}

// StopSandbox stops the OpenShell sandbox.
func (c *Client) StopSandbox(ctx context.Context) error {
	bin, err := LookPath()
	if err != nil {
		return err
	}
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, bin, "sandbox", "stop", c.cfg.SandboxName)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("stop openshell sandbox %s: %w: %s", c.cfg.SandboxName, err, strings.TrimSpace(out.String()))
	}
	return nil
}

// RemovePersistentVolumes removes the workspace's named Docker volumes idempotently.
func (c *Client) RemovePersistentVolumes(ctx context.Context) error {
	dockerBin, err := exec.LookPath("docker")
	if err != nil {
		return fmt.Errorf("docker CLI not found in PATH to remove volumes: %w", err)
	}
	for _, vol := range []string{c.cfg.ProjectsVolume, c.cfg.ConfigVolume} {
		if vol == "" {
			continue
		}
		rmCmd := exec.CommandContext(ctx, dockerBin, "volume", "rm", "-f", vol)
		var rmOut bytes.Buffer
		rmCmd.Stdout = &rmOut
		rmCmd.Stderr = &rmOut
		if err := rmCmd.Run(); err != nil {
			msg := strings.TrimSpace(rmOut.String())
			if strings.Contains(strings.ToLower(msg), "no such volume") {
				continue
			}
			return fmt.Errorf("remove docker volume %s: %w: %s", vol, err, msg)
		}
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
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, bin, "sandbox", "delete", c.cfg.SandboxName)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("delete openshell sandbox %s: %w: %s", c.cfg.SandboxName, err, strings.TrimSpace(out.String()))
	}
	if removeVolume {
		return c.RemovePersistentVolumes(ctx)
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

	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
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

func shellStartupCmd(workspace string) []string {
	target := DefaultProjectsDir
	ws := strings.TrimSpace(workspace)
	if ws != "" && !strings.ContainsAny(ws, `/\`) && !strings.Contains(ws, "..") {
		target = DefaultProjectsDir + "/" + ws
	}
	return []string{
		"bash", "-c",
		`if [ -d "$1" ]; then cd "$1"; elif [ -d "$2" ]; then cd "$2"; fi; exec bash -l`,
		"--",
		target,
		DefaultProjectsDir,
	}
}

// Shell opens an interactive login shell inside the OpenShell sandbox, starting
// in /workspace/projects/<workspace> when present (falling back to
// /workspace/projects, then /workspace).
func (c *Client) Shell(ctx context.Context) (int, error) {
	return c.Exec(ctx, ExecOptions{
		Cmd:         shellStartupCmd(c.cfg.WorkspaceName),
		Workdir:     DefaultWorkspaceDir,
		Interactive: true,
		TTY:         term.IsTerminal(int(os.Stdin.Fd())),
	})
}

// ensureProviderProfile imports a minimal OpenShell provider profile if not already present.
func ensureProviderProfile(ctx context.Context, bin, name, providerType, key string, allowHosts []string) error {
	// Check if profile already exists.
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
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

	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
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
	endpoints := make([]map[string]any, 0, len(hosts))
	for _, h := range hosts {
		endpoints = append(endpoints, map[string]any{
			"host":        h,
			"port":        443,
			"protocol":    "rest",
			"access":      "read-write",
			"enforcement": "enforce",
		})
	}
	doc := map[string]any{
		"id":           id,
		"display_name": displayName,
		"description":  desc,
		"category":     category,
		"credentials": []map[string]any{
			{
				"name":        credName,
				"description": displayName + " credential",
				"env_vars":    envVars,
				"required":    true,
				"auth_style":  "bearer",
				"header_name": "authorization",
			},
		},
		"discovery": map[string]any{
			"credentials": []string{credName},
		},
		"endpoints": endpoints,
	}
	if inference {
		doc["inference_capable"] = true
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return ""
	}
	return string(out)
}

// ProviderNameFor maps a credential env var key and optional workspace name
// to a collision-free OpenShell provider name and profile type ID.
// Empty workspace means --global.
func ProviderNameFor(key, workspace string) (name string, providerType string) {
	ws := strings.TrimSpace(workspace)
	upper := strings.ToUpper(strings.TrimSpace(key))
	if ws != "" {
		sum := sha256.Sum256([]byte(ws + "\x00" + upper))
		shortHash := hex.EncodeToString(sum[:])[:8]
		cleanKey := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(key), "_", "-"))
		id := "dotdev-ws-" + shortHash + "-" + cleanKey
		return id, id
	}
	switch upper {
	case "OPENROUTER_API_KEY":
		return "openrouter", "openrouter"
	case "GH_TOKEN", "GITHUB_TOKEN":
		return "github", "github"
	default:
		clean := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(key), "_", "-"))
		return clean, clean
	}
}

// providerForKey maps a credential env var key to a global OpenShell provider name and type.
func providerForKey(key string) (name string, providerType string) {
	return ProviderNameFor(key, "")
}

// BuildLayeredImage builds a workspace-specific image tag by layering apt packages
// on top of baseImage using the Docker CLI (no Docker SDK dependency).
func BuildLayeredImage(ctx context.Context, tag, dockerfileContent string) error {
	dockerBin, err := exec.LookPath("docker")
	if err != nil {
		return fmt.Errorf("docker CLI not found in PATH: %w", err)
	}
	cmd := exec.CommandContext(ctx, dockerBin, "build", "-t", tag, "-")
	cmd.Stdin = strings.NewReader(dockerfileContent)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker build %s: %w: %s", tag, err, strings.TrimSpace(out.String()))
	}
	return nil
}

// redactSecret replaces any non-empty occurrence of secret in text with [REDACTED].
func redactSecret(text, secret string) string {
	if secret == "" || text == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "[REDACTED]")
}

// LogsOptions configures `openshell logs`.
type LogsOptions struct {
	Lines  int
	Tail   bool
	Since  string
	Source string
	Level  string
}

// Logs streams or prints OpenShell logs for this sandbox to stdout/stderr.
func (c *Client) Logs(ctx context.Context, opts LogsOptions, stdout, stderr io.Writer) error {
	bin, err := LookPath()
	if err != nil {
		return err
	}
	args := []string{"logs"}
	if opts.Lines >= 0 {
		args = append(args, "-n", strconv.Itoa(opts.Lines))
	}
	if opts.Tail {
		args = append(args, "--tail")
	}
	if s := strings.TrimSpace(opts.Since); s != "" {
		args = append(args, "--since", s)
	}
	if s := strings.TrimSpace(opts.Source); s != "" {
		args = append(args, "--source", s)
	}
	if s := strings.TrimSpace(opts.Level); s != "" {
		args = append(args, "--level", s)
	}
	args = append(args, c.cfg.SandboxName)
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("read logs for sandbox %s: %w", c.cfg.SandboxName, err)
	}
	return nil
}

// SetCredential registers a global credential in OpenShell's gateway provider store
// and attaches it to this sandbox (never shared with other sandboxes unless they attach it).
func (c *Client) SetCredential(ctx context.Context, key, value string, allowHosts []string) error {
	return c.setCredentialScoped(ctx, key, value, "", allowHosts)
}

// SetWorkspaceCredential registers a workspace-namespaced credential provider
// (`dotdev-ws-<workspace>-<key>`) so multiple workspaces never collide.
func (c *Client) SetWorkspaceCredential(ctx context.Context, workspace, key, value string, allowHosts []string) error {
	return c.setCredentialScoped(ctx, key, value, workspace, allowHosts)
}

func (c *Client) setCredentialScoped(ctx context.Context, key, value, workspace string, allowHosts []string) error {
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

	pName, pType := ProviderNameFor(key, workspace)
	if err := ensureProviderProfile(ctx, bin, pName, pType, key, allowHosts); err != nil {
		return err
	}
	env := append(os.Environ(), key+"="+value)

	runCmd := func(args ...string) (string, error) {
		// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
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
				return fmt.Errorf("update openshell provider %s for %s: %w: %s", pName, key, updErr, redactSecret(updMsg, value))
			}
		} else {
			return fmt.Errorf("create openshell provider %s for %s: %w: %s", pName, key, err, redactSecret(msg, value))
		}
	}

	// Attach provider strictly to this sandbox if it exists.
	st, inspectErr := c.InspectSandbox(ctx, c.cfg.SandboxName)
	if inspectErr == nil && st.Exists {
		// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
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

// RemoveCredential detaches the global credential's provider from this sandbox and deletes it from OpenShell.
func (c *Client) RemoveCredential(ctx context.Context, key string) error {
	return c.removeCredentialScoped(ctx, key, "")
}

// RemoveWorkspaceCredential detaches and deletes a workspace-namespaced credential provider.
func (c *Client) RemoveWorkspaceCredential(ctx context.Context, workspace, key string) error {
	return c.removeCredentialScoped(ctx, key, workspace)
}

func (c *Client) removeCredentialScoped(ctx context.Context, key, workspace string) error {
	if err := ValidateCredKey(key); err != nil {
		return err
	}
	bin, err := LookPath()
	if err != nil {
		return err
	}
	pName, _ := ProviderNameFor(key, workspace)

	// Best-effort detach if sandbox exists.
	if st, inspectErr := c.InspectSandbox(ctx, c.cfg.SandboxName); inspectErr == nil && st.Exists {
		// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
		detachCmd := exec.CommandContext(ctx, bin, "sandbox", "provider", "detach", c.cfg.SandboxName, pName)
		_ = detachCmd.Run()
	}

	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, bin, "provider", "delete", pName)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("delete openshell provider %s for %s: %w: %s", pName, key, err, strings.TrimSpace(out.String()))
	}
	return nil
}
