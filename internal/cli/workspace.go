package cli

import (
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"dotdev/internal/config"
	"dotdev/internal/lockfile"
	"dotdev/internal/openshell"
	"dotdev/internal/state"
)

func newDoctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check host prerequisites for dotdev and OpenShell",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := openshell.LoadConfig()
			if err != nil {
				return err
			}
			checks := openshell.NewClient(cfg).RunDoctorChecks(cmd.Context())
			out := cmd.OutOrStdout()
			failed := false
			for _, ch := range checks {
				mark := "OK  "
				if !ch.OK {
					mark = "FAIL"
					failed = true
				}
				fmt.Fprintf(out, "%s  %-26s %s\n", mark, ch.Name, ch.Detail)
			}
			if failed {
				return &exitError{code: 1}
			}
			return nil
		},
	}
}

func newInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Initialize a dotdev workspace in the current directory",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cwd, err := absWD()
			if err != nil {
				return err
			}
			if _, err := ensureOpenshellBinary(cmd.ErrOrStderr()); err != nil {
				return err
			}
			globCfg, err := openshell.LoadConfig()
			if err != nil {
				return err
			}
			if err := openshell.WriteBootstrapFiles(globCfg); err != nil {
				return err
			}
			created, err := config.WriteStarterFiles(cwd)
			if err != nil {
				return err
			}
			projCfg, err := config.LoadConfig(cwd)
			if err != nil {
				return err
			}
			name := config.DeriveName(cwd)
			if projCfg.Name != "" {
				name = config.SanitizeName(projCfg.Name)
			}
			reg, err := state.Load()
			if err != nil {
				return err
			}
			if err := reg.Upsert(state.Entry{
				Name:   name,
				Path:   cwd,
				Status: state.StatusInitialized,
				Image:  effectiveImage(name, projCfg, globCfg),
			}); err != nil {
				return err
			}
			if err := reg.Save(); err != nil {
				return err
			}
			if err := lockfile.Write(cwd, name); err != nil {
				return err
			}
			if err := lockfile.EnsureGitignore(cwd, lockfile.FileName); err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Initialized dotdev workspace %q in %s\n", name, cwd)
			if created {
				fmt.Fprintf(out, "  Created %s\n", config.ConfigFileName)
			}
			fmt.Fprintf(out, "  Next: run `dotdev start` (or edit %s first).\n", config.ConfigFileName)
			return nil
		},
	}
}

func newStartCmd() *cobra.Command {
	var nameFlag string
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start (or create) the OpenShell sandbox for this workspace",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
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
			policyPath, err := openshell.WriteWorkspacePolicy(ws.WSCfg)
			if err != nil {
				return err
			}
			if err := ws.Client.LintPolicy(ctx, policyPath); err != nil {
				return err
			}
			st, err := ws.Client.InspectSandbox(ctx, ws.WSCfg.SandboxName)
			if err != nil {
				return fmt.Errorf("inspect sandbox %q: %w", ws.WSCfg.SandboxName, err)
			}
			if st.Exists {
				if !isSandboxRunning(st.Status) {
					if err := ws.Client.StartSandbox(ctx); err != nil {
						return err
					}
				}
			} else {
				if err := ensureWorkspaceImage(ctx, ws, cmd.ErrOrStderr()); err != nil {
					return err
				}
				if err := ws.Client.CreateSandbox(ctx); err != nil {
					return err
				}
			}

			if reg, err := state.Load(); err == nil {
				_ = reg.Upsert(state.Entry{
					Name:        ws.Name,
					ContainerID: ws.WSCfg.SandboxName,
					Path:        ws.RootDir,
					Status:      state.StatusRunning,
					Image:       ws.WSCfg.Image,
				})
				_ = reg.Save()
			}
			if ws.RootDir != "" {
				_ = lockfile.Write(ws.RootDir, ws.Name)
			}
			if err := startWorkspacePorts(ctx, ws); err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Workspace %q is running.\n", ws.Name)
			fmt.Fprintf(out, "  Sandbox:  %s\n", ws.WSCfg.SandboxName)
			fmt.Fprintf(out, "  Image:    %s\n", ws.WSCfg.Image)
			fmt.Fprintf(out, "  Volumes:  %s (%s), %s (%s)\n", ws.WSCfg.ProjectsVolume, openshell.DefaultProjectsDir, ws.WSCfg.ConfigVolume, openshell.DefaultConfigDir)
			if ports := formatWorkspacePorts(ws.GlobCfg, ws.Name); ports != "-" {
				fmt.Fprintf(out, "  Ports:    %s\n", ports)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	return cmd
}

func newStopCmd() *cobra.Command {
	var (
		nameFlag string
		allFlag  bool
	)
	cmd := &cobra.Command{
		Use:   "stop",
		Short: "Stop the workspace OpenShell sandbox (or all running workspaces with --all)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if allFlag {
				if cmd.Flags().Changed("workspace") {
					return &exitError{code: 2, err: fmt.Errorf("cannot combine --all with --workspace")}
				}
				globCfg, err := openshell.LoadConfig()
				if err != nil {
					return fmt.Errorf("load global config: %w", err)
				}
				reg, err := state.Load()
				if err != nil {
					return fmt.Errorf("load workspace registry: %w", err)
				}
				entries := reg.List()
				if len(entries) == 0 {
					fmt.Fprintln(cmd.OutOrStdout(), "No dotdev workspaces tracked.")
					return nil
				}
				var errs []error
				for _, e := range entries {
					wsCfg := globCfg.ForWorkspace(e.Name, e.Image, nil, false, nil)
					client := openshell.NewClient(wsCfg)
					st, inspectErr := client.InspectSandbox(ctx, wsCfg.SandboxName)
					if inspectErr != nil {
						fmt.Fprintf(cmd.OutOrStdout(), "Skipped workspace %q: %v\n", e.Name, inspectErr)
						errs = append(errs, fmt.Errorf("inspect workspace %q: %w", e.Name, inspectErr))
						continue
					}
					if !st.Exists || !isSandboxRunning(st.Status) {
						fmt.Fprintf(cmd.OutOrStdout(), "Skipped workspace %q (sandbox status: %s).\n", e.Name, st.Status)
						continue
					}
					if err := client.StopSandbox(ctx); err != nil {
						errs = append(errs, fmt.Errorf("stop workspace %q: %w", e.Name, err))
						continue
					}
					if fwdErr := stopWorkspaceForwards(ctx, globCfg, e.Name, cmd.OutOrStdout()); fwdErr != nil {
						errs = append(errs, fmt.Errorf("stop forwards for workspace %q: %w", e.Name, fwdErr))
					}
					if entry, ok := reg.Get(e.Name); ok {
						entry.Status = state.StatusStopped
						_ = reg.Upsert(*entry)
					}
					fmt.Fprintf(cmd.OutOrStdout(), "Stopped workspace %q (%s).\n", e.Name, wsCfg.SandboxName)
				}
				_ = globCfg.Save()
				_ = reg.Save()
				if len(errs) > 0 {
					return errors.Join(errs...)
				}
				return nil
			}
			ws, err := resolveWorkspace(nameFlag)
			if err != nil {
				return err
			}
			if err := ws.Client.StopSandbox(ctx); err != nil {
				return err
			}
			if fwdErr := stopWorkspaceForwards(ctx, ws.GlobCfg, ws.Name, cmd.OutOrStdout()); fwdErr != nil {
				return fwdErr
			}
			_ = ws.GlobCfg.Save()
			if reg, err := state.Load(); err == nil {
				if e, ok := reg.Get(ws.Name); ok {
					e.Status = state.StatusStopped
					_ = reg.Upsert(*e)
					_ = reg.Save()
				}
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Stopped workspace %q (%s).\n", ws.Name, ws.WSCfg.SandboxName)
			return nil
		},
	}
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	cmd.Flags().BoolVar(&allFlag, "all", false, "Stop all running tracked workspaces")
	return cmd
}

func newRestartCmd() *cobra.Command {
	var nameFlag string
	cmd := &cobra.Command{
		Use:   "restart",
		Short: "Restart the workspace sandbox without reloading .dotdev.yml",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			ws, err := resolveWorkspace(nameFlag)
			if err != nil {
				return err
			}
			if err := ws.Client.StopSandbox(ctx); err != nil {
				lower := strings.ToLower(err.Error())
				if !strings.Contains(lower, "stopped") && !strings.Contains(lower, "not found") && !strings.Contains(lower, "does not exist") {
					return err
				}
			}
			if err := ws.Client.StartSandbox(ctx); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Restarted workspace %q (%s).\n", ws.Name, ws.WSCfg.SandboxName)
			return nil
		},
	}
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	return cmd
}

func newRebuildCmd() *cobra.Command {
	var nameFlag string
	cmd := &cobra.Command{
		Use:   "rebuild",
		Short: "Recreate the workspace sandbox from .dotdev.yml (volumes and creds preserved)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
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
			if err := ensureWorkspaceImage(ctx, ws, cmd.ErrOrStderr()); err != nil {
				return err
			}
			policyPath, err := openshell.WriteWorkspacePolicy(ws.WSCfg)
			if err != nil {
				return err
			}
			if err := ws.Client.LintPolicy(ctx, policyPath); err != nil {
				return err
			}
			st, err := ws.Client.InspectSandbox(ctx, ws.WSCfg.SandboxName)
			if err != nil {
				return fmt.Errorf("inspect sandbox %q: %w", ws.WSCfg.SandboxName, err)
			}
			if st.Exists {
				if err := ws.Client.DeleteSandbox(ctx, false); err != nil {
					return err
				}
			}
			if err := ws.Client.CreateSandbox(ctx); err != nil {
				return err
			}
			if reg, err := state.Load(); err == nil {
				_ = reg.Upsert(state.Entry{
					Name:        ws.Name,
					ContainerID: ws.WSCfg.SandboxName,
					Path:        ws.RootDir,
					Status:      state.StatusRunning,
					Image:       ws.WSCfg.Image,
				})
				_ = reg.Save()
			}
			if err := startWorkspacePorts(ctx, ws); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Rebuilt workspace %q (%s) from %s (volumes %s, %s and credentials preserved).\n",
				ws.Name, ws.WSCfg.SandboxName, ws.WSCfg.Image, ws.WSCfg.ProjectsVolume, ws.WSCfg.ConfigVolume)
			return nil
		},
	}
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	return cmd
}

func newStatusCmd() *cobra.Command {
	var nameFlag string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show gateway, sandbox, volume, and credential status for a workspace",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			ws, err := resolveWorkspace(nameFlag)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			gwState := "unreachable"
			if _, err := ws.Client.GatewayStatus(ctx); err == nil {
				gwState = "healthy"
			}
			sbState := "unknown"
			if st, err := ws.Client.InspectSandbox(ctx, ws.WSCfg.SandboxName); err == nil {
				sbState = st.Status
			}
			fmt.Fprintf(out, "Workspace: %s\n", ws.Name)
			fmt.Fprintf(out, "Gateway:   %s\n", gwState)
			fmt.Fprintf(out, "Sandbox:   %s (%s)\n", ws.WSCfg.SandboxName, sbState)
			fmt.Fprintf(out, "Image:     %s\n", ws.WSCfg.Image)
			writeStatusSection(out, "Volumes:", []string{
				fmt.Sprintf("%s -> %s", ws.WSCfg.ProjectsVolume, openshell.DefaultProjectsDir),
				fmt.Sprintf("%s -> %s", ws.WSCfg.ConfigVolume, openshell.DefaultConfigDir),
			})
			if creds := sortedCredNames(ws.WSCfg.Creds); len(creds) > 0 {
				writeStatusSection(out, "Creds:", creds)
			} else {
				fmt.Fprintf(out, "Creds:     (none)\n")
			}
			if ghCfg, _, ghErr := openshell.ResolveEffectiveGHConfig(ws.Name); ghErr == nil && ghCfg.HasSigningKey() {
				fmt.Fprintf(out, "Signing:   %s <%s> (%s)\n", ghCfg.Username, ghCfg.Email, ghCfg.Alias)
			} else {
				fmt.Fprintf(out, "Signing:   (not configured)\n")
			}
			if remotes := workspaceRemoteLines(ws.GlobCfg, ws.Name); len(remotes) > 0 {
				writeStatusSection(out, "Remotes:", remotes)
			}
			if fwds := workspaceForwards(ws.GlobCfg, ws.Name); len(fwds) > 0 {
				portLines := make([]string, 0, len(fwds))
				for _, f := range fwds {
					portLines = append(portLines, fmt.Sprintf("127.0.0.1:%d -> %d (%s)", f.HostPort, f.SandboxPort, f.Source))
				}
				writeStatusSection(out, "Ports:", portLines)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	return cmd
}

func writeStatusSection(out interface{ Write([]byte) (int, error) }, header string, items []string) {
	fmt.Fprintln(out, header)
	for _, item := range items {
		fmt.Fprintf(out, "  - %s\n", item)
	}
}

func workspaceRemoteLines(globCfg *openshell.Config, wsName string) []string {
	if globCfg == nil || len(globCfg.Remotes) == 0 {
		return nil
	}
	prefix := wsName + ":"
	keys := make([]string, 0)
	for k := range globCfg.Remotes {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	// Keep ordering deterministic.
	for i := 0; i < len(keys); i++ {
		for j := i + 1; j < len(keys); j++ {
			if keys[j] < keys[i] {
				keys[i], keys[j] = keys[j], keys[i]
			}
		}
	}
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		r := globCfg.Remotes[k]
		lines = append(lines, fmt.Sprintf("%s -> %s (127.0.0.1:%d)", r.Name, r.URL, r.Port))
	}
	return lines
}

func newLsCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List all tracked dotdev workspaces",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			reg, err := state.Load()
			if err != nil {
				return err
			}
			entries := reg.List()
			if len(entries) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No dotdev workspaces tracked.")
				return nil
			}
			globCfg, _ := openshell.LoadConfig()
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tSTATUS\tSANDBOX\tPORTS\tIMAGE\tPATH")
			for _, e := range entries {
				status := e.Status
				sbName := openshell.SandboxNameFor(e.Name)
				if globCfg != nil {
					if st, err := openshell.NewClient(globCfg).InspectSandbox(cmd.Context(), sbName); err == nil {
						status = st.Status
					}
				}
				ports := formatWorkspacePorts(globCfg, e.Name)
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", e.Name, status, sbName, ports, e.Image, e.Path)
			}
			return tw.Flush()
		},
	}
}

func newDeleteCmd() *cobra.Command {
	var (
		nameFlag      string
		removeVolumes bool
		force         bool
	)
	cmd := &cobra.Command{
		Use:   "delete",
		Short: "Delete a workspace sandbox (volumes preserved unless --volumes)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			ws, err := resolveWorkspace(nameFlag)
			if err != nil {
				return err
			}
			if removeVolumes && !force {
				return fmt.Errorf("deleting persistent volumes (%s, %s) is destructive; re-run with --force to confirm", ws.WSCfg.ProjectsVolume, ws.WSCfg.ConfigVolume)
			}
			st, err := ws.Client.InspectSandbox(ctx, ws.WSCfg.SandboxName)
			if err != nil {
				return fmt.Errorf("inspect sandbox %q: %w", ws.WSCfg.SandboxName, err)
			}
			if st.Exists {
				if err := ws.Client.DeleteSandbox(ctx, false); err != nil {
					return err
				}
			}
			if removeVolumes {
				if err := ws.Client.RemovePersistentVolumes(ctx); err != nil {
					return err
				}
			}
			if len(ws.GlobCfg.Remotes) > 0 || len(ws.GlobCfg.Forwards) > 0 {
				stopWorkspaceRemotes(ctx, ws.GlobCfg, ws.Name, cmd.OutOrStdout())
				if fwdErr := stopWorkspaceForwards(ctx, ws.GlobCfg, ws.Name, cmd.OutOrStdout()); fwdErr != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %v\n", fwdErr)
				}
				_ = ws.GlobCfg.Save()
			}
			if managedSSH, err := openshell.ManagedSSHConfigPath(); err == nil {
				_ = openshell.RemoveSSHConfigBlock(managedSSH, ws.Name)
			}
			if reg, err := state.Load(); err == nil {
				reg.Remove(ws.Name)
				_ = reg.Save()
			}
			if ws.RootDir != "" {
				_ = lockfile.Remove(ws.RootDir)
			}
			if removeVolumes {
				fmt.Fprintf(cmd.OutOrStdout(), "Removed workspace %q and volumes (%s, %s).\n", ws.Name, ws.WSCfg.ProjectsVolume, ws.WSCfg.ConfigVolume)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "Removed workspace %q (volumes %s, %s preserved).\n", ws.Name, ws.WSCfg.ProjectsVolume, ws.WSCfg.ConfigVolume)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	cmd.Flags().BoolVar(&removeVolumes, "volumes", false, "Also remove persistent projects and config Docker volumes")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Force removal without prompting")
	return cmd
}

func newExecCmd() *cobra.Command {
	var (
		nameFlag string
		workdir  string
	)
	cmd := &cobra.Command{
		Use:   "exec <command> [args...]",
		Short: "Execute a command inside the workspace sandbox",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ws, err := resolveWorkspace(nameFlag)
			if err != nil {
				return err
			}
			if err := ensureSandboxRunning(cmd.Context(), ws.Client, ws.WSCfg.SandboxName); err != nil {
				return err
			}
			code, err := ws.Client.Exec(cmd.Context(), openshell.ExecOptions{
				Workdir: workdir,
				Cmd:     args,
			})
			if err != nil {
				return err
			}
			if code != 0 {
				return &exitError{code: code}
			}
			return nil
		},
	}
	cmd.Flags().SetInterspersed(false)
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	cmd.Flags().StringVar(&workdir, "workdir", openshell.DefaultWorkspaceDir, "Working directory inside the sandbox")
	return cmd
}

func newShellCmd() *cobra.Command {
	var nameFlag string
	cmd := &cobra.Command{
		Use:   "shell",
		Short: "Open an interactive shell inside the workspace sandbox",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws, err := resolveWorkspace(nameFlag)
			if err != nil {
				return err
			}
			if err := ensureSandboxRunning(cmd.Context(), ws.Client, ws.WSCfg.SandboxName); err != nil {
				return err
			}
			code, err := ws.Client.Shell(cmd.Context())
			if err != nil {
				return err
			}
			if code != 0 {
				return &exitError{code: code}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	return cmd
}
