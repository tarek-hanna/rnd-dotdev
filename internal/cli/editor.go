package cli

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"dotdev/internal/openshell"
)

const macOSVSCodeBin = "/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code"

func newEditorCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "editor",
		Short: "Open a host editor connected to a workspace sandbox over SSH",
	}
	cmd.AddCommand(newEditorVSCodeCmd())
	return cmd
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
			remotePath := strings.TrimSpace(pathFlag)
			if remotePath == "" {
				remotePath = openshell.DefaultProjectsDir
			}
			if !strings.HasPrefix(remotePath, "/") {
				return fmt.Errorf("remote path %q must be an absolute path (e.g. %s)", remotePath, openshell.DefaultProjectsDir)
			}

			ws, err := resolveWorkspace(nameFlag)
			if err != nil {
				return err
			}
			if _, err := ensureOpenshellBinary(cmd.ErrOrStderr()); err != nil {
				return err
			}
			if err := ws.Client.GatewayUp(ctx); err != nil {
				return err
			}
			st, err := ws.Client.InspectSandbox(ctx, ws.WSCfg.SandboxName)
			if err != nil {
				return fmt.Errorf("inspect sandbox %q: %w", ws.WSCfg.SandboxName, err)
			}
			if !st.Exists {
				return fmt.Errorf("workspace %q sandbox %q does not exist; run `dotdev start` first", ws.Name, ws.WSCfg.SandboxName)
			}
			if !strings.EqualFold(st.Status, "running") && !strings.EqualFold(st.Status, "ready") {
				if err := ws.Client.StartSandbox(ctx); err != nil {
					return err
				}
			}

			sshBlock, err := ws.Client.SSHConfig(ctx)
			if err != nil {
				return err
			}
			hostAlias, err := openshell.ParseSSHHostAlias(sshBlock)
			if err != nil {
				return err
			}

			managedPath, err := openshell.ManagedSSHConfigPath()
			if err != nil {
				return err
			}
			if err := openshell.UpsertSSHConfigBlock(managedPath, ws.Name, sshBlock); err != nil {
				return err
			}

			userSSHPath, err := openshell.UserSSHConfigPath()
			if err != nil {
				return err
			}
			includeAdded, err := openshell.EnsureSSHInclude(userSSHPath, managedPath)
			if err != nil {
				return err
			}
			if includeAdded {
				fmt.Fprintf(cmd.ErrOrStderr(), "Added `Include %s` to the top of %s.\n", managedPath, userSSHPath)
			}

			codeBin, err := findVSCodeBinary()
			if err != nil {
				return err
			}

			fmt.Fprintf(cmd.ErrOrStderr(), "Tip: set \"remote.SSH.localServerDownload\": \"always\" in VS Code settings.json so the remote server downloads on your host.\n")

			uri := (&url.URL{
				Scheme: "vscode-remote",
				Host:   "ssh-remote+" + hostAlias,
				Path:   remotePath,
			}).String()
			// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
			launch := exec.CommandContext(ctx, codeBin, "--folder-uri", uri)
			launch.Stdout = cmd.OutOrStdout()
			launch.Stderr = cmd.ErrOrStderr()
			if err := launch.Run(); err != nil {
				return fmt.Errorf("launch VS Code (%s): %w", uri, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Opened workspace %q (%s) in VS Code at %s.\n", ws.Name, hostAlias, remotePath)
			return nil
		},
	}
	cmd.Flags().StringVarP(&nameFlag, "name", "n", "", "Workspace name")
	cmd.Flags().StringVar(&pathFlag, "path", openshell.DefaultProjectsDir, "Remote absolute path to open inside the sandbox")
	return cmd
}

func findVSCodeBinary() (string, error) {
	if p, err := exec.LookPath("code"); err == nil {
		return p, nil
	}
	if info, err := os.Stat(macOSVSCodeBin); err == nil && !info.IsDir() {
		return macOSVSCodeBin, nil
	}
	return "", fmt.Errorf("VS Code CLI (`code`) not found in PATH; open VS Code and run Command Palette -> \"Shell Command: Install 'code' command in PATH\"")
}
