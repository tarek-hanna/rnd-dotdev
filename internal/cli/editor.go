package cli

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"dotdev/internal/openshell"
)

const (
	macOSVSCodeBin = "/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code"
	macOSZedBin    = "/Applications/Zed.app/Contents/MacOS/cli"
)

func newEditorCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "editor",
		Short: "Open a host editor connected to a workspace sandbox over SSH",
	}
	cmd.AddCommand(
		newEditorVSCodeCmd(),
		newEditorZedCmd(),
	)
	return cmd
}

type preparedEditor struct {
	ws         *resolvedWorkspace
	hostAlias  string
	remotePath string
}

func isSandboxRunning(status string) bool {
	s := strings.TrimSpace(status)
	return strings.EqualFold(s, "running") || strings.EqualFold(s, "ready")
}

func prepareEditorSSH(ctx context.Context, nameFlag, pathFlag string, stderr io.Writer) (*preparedEditor, error) {
	remotePath := strings.TrimSpace(pathFlag)
	if remotePath == "" {
		remotePath = openshell.DefaultProjectsDir
	}
	if !strings.HasPrefix(remotePath, "/") {
		return nil, fmt.Errorf("remote path %q must be an absolute path (e.g. %s)", remotePath, openshell.DefaultProjectsDir)
	}

	ws, err := resolveWorkspace(nameFlag)
	if err != nil {
		return nil, err
	}
	if _, err := ensureOpenshellBinary(stderr); err != nil {
		return nil, err
	}
	if err := ws.Client.GatewayUp(ctx); err != nil {
		return nil, err
	}
	st, err := ws.Client.InspectSandbox(ctx, ws.WSCfg.SandboxName)
	if err != nil {
		return nil, fmt.Errorf("inspect sandbox %q: %w", ws.WSCfg.SandboxName, err)
	}
	if !st.Exists {
		return nil, fmt.Errorf("workspace %q sandbox %q does not exist; run `dotdev start` first", ws.Name, ws.WSCfg.SandboxName)
	}
	if !isSandboxRunning(st.Status) {
		if err := ws.Client.StartSandbox(ctx); err != nil {
			return nil, err
		}
	}

	sshBlock, err := ws.Client.SSHConfig(ctx)
	if err != nil {
		return nil, err
	}
	hostAlias, err := openshell.ParseSSHHostAlias(sshBlock)
	if err != nil {
		return nil, err
	}

	managedPath, err := openshell.ManagedSSHConfigPath()
	if err != nil {
		return nil, err
	}
	if err := openshell.UpsertSSHConfigBlock(managedPath, ws.Name, sshBlock); err != nil {
		return nil, err
	}

	userSSHPath, err := openshell.UserSSHConfigPath()
	if err != nil {
		return nil, err
	}
	includeAdded, err := openshell.EnsureSSHInclude(userSSHPath, managedPath)
	if err != nil {
		return nil, err
	}
	if includeAdded {
		fmt.Fprintf(stderr, "Added `Include %s` to the top of %s.\n", managedPath, userSSHPath)
	}

	return &preparedEditor{
		ws:         ws,
		hostAlias:  hostAlias,
		remotePath: remotePath,
	}, nil
}

func buildVSCodeRemoteURI(hostAlias, remotePath string) string {
	return (&url.URL{
		Scheme: "vscode-remote",
		Host:   "ssh-remote+" + hostAlias,
		Path:   remotePath,
	}).String()
}

func buildZedRemoteURI(hostAlias, remotePath string) string {
	return (&url.URL{
		Scheme: "ssh",
		Host:   hostAlias,
		Path:   remotePath,
	}).String()
}

func newEditorVSCodeCmd() *cobra.Command {
	var (
		nameFlag string
		pathFlag string
	)
	cmd := &cobra.Command{
		Use:   "vscode",
		Short: "Connect VS Code Remote-SSH to a workspace sandbox",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			prep, err := prepareEditorSSH(ctx, nameFlag, pathFlag, cmd.ErrOrStderr())
			if err != nil {
				return err
			}

			codeBin, err := findEditorBinary("code", `VS Code CLI (`+"`code`"+`) not found in PATH; open VS Code and run Command Palette -> "Shell Command: Install 'code' command in PATH"`)
			if err != nil {
				return err
			}

			fmt.Fprintf(cmd.ErrOrStderr(), "Tip: set \"remote.SSH.localServerDownload\": \"always\" in VS Code settings.json so the remote server downloads on your host.\n")

			uri := buildVSCodeRemoteURI(prep.hostAlias, prep.remotePath)
			// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
			launch := exec.CommandContext(ctx, codeBin, "--folder-uri", uri)
			launch.Stdout = cmd.OutOrStdout()
			launch.Stderr = cmd.ErrOrStderr()
			if err := launch.Run(); err != nil {
				return fmt.Errorf("launch VS Code (%s): %w", uri, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Opened workspace %q (%s) in VS Code at %s.\n", prep.ws.Name, prep.hostAlias, prep.remotePath)
			return nil
		},
	}
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	cmd.Flags().StringVar(&pathFlag, "path", openshell.DefaultProjectsDir, "Remote absolute path to open inside the sandbox")
	return cmd
}

func newEditorZedCmd() *cobra.Command {
	var (
		nameFlag string
		pathFlag string
	)
	cmd := &cobra.Command{
		Use:   "zed",
		Short: "Connect Zed Remote Development (SSH) to a workspace sandbox",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			prep, err := prepareEditorSSH(ctx, nameFlag, pathFlag, cmd.ErrOrStderr())
			if err != nil {
				return err
			}

			zedBin, err := findEditorBinary("zed", `Zed CLI (`+"`zed`"+`) not found in PATH; open Zed and run Command Palette -> "cli: install"`)
			if err != nil {
				return err
			}

			fmt.Fprintf(cmd.ErrOrStderr(), "Tip: in Zed settings.json, configure ssh_connections with \"upload_binary_over_ssh\": true for host-side server upload.\n")

			uri := buildZedRemoteURI(prep.hostAlias, prep.remotePath)
			// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
			launch := exec.CommandContext(ctx, zedBin, uri)
			launch.Stdout = cmd.OutOrStdout()
			launch.Stderr = cmd.ErrOrStderr()
			if err := launch.Run(); err != nil {
				return fmt.Errorf("launch Zed (%s): %w", uri, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Opened workspace %q (%s) in Zed at %s.\n", prep.ws.Name, prep.hostAlias, prep.remotePath)
			return nil
		},
	}
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	cmd.Flags().StringVar(&pathFlag, "path", openshell.DefaultProjectsDir, "Remote absolute path to open inside the sandbox")
	return cmd
}

func editorFallbackPathsForOS(goos, name, home string) []string {
	switch goos {
	case "darwin":
		switch name {
		case "code":
			return []string{macOSVSCodeBin}
		case "zed":
			return []string{macOSZedBin}
		}
	case "linux":
		switch name {
		case "code":
			return []string{"/usr/bin/code", "/snap/bin/code"}
		case "zed":
			if strings.TrimSpace(home) != "" {
				return []string{filepath.Join(home, ".local", "bin", "zed")}
			}
		}
	}
	return nil
}

func findEditorBinary(name, installHint string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	for _, candidate := range editorFallbackPathsForOS(runtime.GOOS, name, home) {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%s", installHint)
}
