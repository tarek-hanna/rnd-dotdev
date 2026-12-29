package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"dotdev/internal/openshell"
)

func newOpenshellCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "openshell",
		Short: "Manage the NVIDIA OpenShell sandbox and gateway",
		Long: `Manage the shared policy-locked OpenShell sandbox and OpenShell gateway
running on top of your existing Docker Desktop instance.`,
	}

	cmd.AddCommand(
		newOpenshellInitCmd(),
		newOpenshellStatusCmd(),
		newOpenshellShellCmd(),
		newOpenshellExecCmd(),
		newOpenshellCredsCmd(),
		newOpenshellConfigCmd(),
		newOpenshellRemoteCmd(),
		newOpenshellAgentCmd(),
		newOpenshellStopCmd(),
		newOpenshellDownCmd(),
		newOpenshellRebuildCmd(),
	)

	return cmd
}

func loadOpenshellConfig() (*openshell.Config, error) {
	if openshell.Exists() {
		return openshell.LoadConfig()
	}
	return openshell.DefaultConfig(), nil
}

func ensureOpenshellBinary(errOut io.Writer) (string, error) {
	bin, err := openshell.LookPath()
	if err != nil {
		fmt.Fprintf(errOut, "The `openshell` CLI was not found in PATH.\n")
		fmt.Fprintf(errOut, "Install instructions: %s\n", openshell.InstallDocsURL)
		return "", &exitError{code: 1, err: fmt.Errorf("openshell CLI not found: %w", err)}
	}
	return bin, nil
}

func ensureSandboxRunning(ctx context.Context, oscli *openshell.Client, name string) error {
	st, err := oscli.InspectSandbox(ctx, name)
	if err != nil {
		return fmt.Errorf("inspect sandbox %q: %w", name, err)
	}
	if !st.Exists || st.Status == "missing" {
		return fmt.Errorf("sandbox %q does not exist.\nRun `dotdev openshell init` first", name)
	}
	if st.Status != "running" {
		if err := oscli.StartSandbox(ctx); err != nil {
			return fmt.Errorf("start sandbox %q: %w", name, err)
		}
	}
	return nil
}

func checkAgentImage(ctx context.Context, image string, errOut io.Writer) error {
	ok, err := openshell.CheckDockerImage(ctx, image)
	if err != nil {
		return fmt.Errorf("check local agent image %q: %w", image, err)
	}
	if !ok {
		if openshell.IsRemoteImage(image) {
			fmt.Fprintf(errOut, "Pulling agent image %s...\n", image)
			if err := openshell.PullDockerImage(ctx, image, errOut); err != nil {
				return fmt.Errorf("pull agent image %q: %w", image, err)
			}
			return nil
		}
		fmt.Fprintf(errOut, "Local agent image %q was not found.\n", image)
		fmt.Fprintf(errOut, "Build it locally by running:\n  just openshell-build-image\n")
		return &exitError{code: 1, err: fmt.Errorf("agent image %q not found locally", image)}
	}
	return nil
}

func newOpenshellInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Initialize the OpenShell gateway and OpenShell sandbox",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			dcli, err := connectAndPing(ctx)
			if err != nil {
				return err
			}
			defer dcli.Close()

			cfg, err := loadOpenshellConfig()
			if err != nil {
				return fmt.Errorf("load OpenShell config: %w", err)
			}
			oscli := openshell.NewClient(cfg)

			// Install the prebuilt Docker compute driver BEFORE running OpenShell's installer,
			// so the Homebrew launchd service finds it immediately on first boot.
			if _, drvErr := openshell.LookPathDockerDriver(); drvErr != nil {
				fmt.Fprintln(cmd.OutOrStdout(), "openshell-driver-docker plugin not found; downloading prebuilt binary...")
				if installErr := openshell.InstallDockerDriver(ctx, cmd.OutOrStdout()); installErr != nil {
					return fmt.Errorf("%w\nRun `just openshell-clean` to remove leftovers if needed. Docs: %s", installErr, openshell.InstallDocsURL)
				}
			}
			if _, cliErr := openshell.LookPath(); cliErr != nil {
				fmt.Fprintln(cmd.OutOrStdout(), "openshell CLI not found; installing via official installer...")
				if installErr := openshell.InstallCLI(ctx, cmd.OutOrStdout()); installErr != nil {
					return installErr
				}
				if _, err := openshell.LookPath(); err != nil {
					return fmt.Errorf("openshell CLI was installed but is not yet in PATH; restart your shell or update PATH, then re-run `dotdev openshell init` (%s)", openshell.InstallDocsURL)
				}
			}

			if err := checkAgentImage(ctx, cfg.Image, cmd.ErrOrStderr()); err != nil {
				return err
			}

			gwStatus, gwErr := oscli.GatewayStatus(ctx)
			if gwErr != nil {
				if err := openshell.CheckPortFree(cfg.GatewayPort); err != nil {
					return fmt.Errorf("gateway port %d is unavailable: %w\nHint: run `dotdev openshell config set gateway_port <port>`", cfg.GatewayPort, err)
				}
			}

			if err := openshell.WriteBootstrapFiles(cfg); err != nil {
				return fmt.Errorf("write bootstrap files: %w", err)
			}

			if gwErr != nil {
				if err := oscli.GatewayUp(ctx); err != nil {
					return fmt.Errorf("start OpenShell gateway: %w", err)
				}
				gwStatus, err = oscli.GatewayStatus(ctx)
				if err != nil {
					return fmt.Errorf("verify OpenShell gateway status: %w", err)
				}
			}

			st, inspectErr := oscli.InspectSandbox(ctx, cfg.SandboxName)
			if inspectErr != nil {
				return fmt.Errorf("inspect sandbox %q: %w", cfg.SandboxName, inspectErr)
			}
			if st.Exists {
				if st.Status != "running" {
					if err := oscli.StartSandbox(ctx); err != nil {
						return fmt.Errorf("start existing sandbox %q: %w", cfg.SandboxName, err)
					}
				}
			} else {
				if err := oscli.CreateSandbox(ctx); err != nil {
					return fmt.Errorf("create sandbox %q: %w", cfg.SandboxName, err)
				}
			}

			cfgDir, _ := openshell.ConfigDir()
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "OpenShell initialized.\n")
			fmt.Fprintf(out, "  Sandbox:  %s\n", cfg.SandboxName)
			fmt.Fprintf(out, "  Image:    %s\n", cfg.Image)
			fmt.Fprintf(out, "  Gateway:  http://127.0.0.1:%d (%s)\n", cfg.GatewayPort, gwStatus)
			fmt.Fprintf(out, "  Volumes:  %s (%s), %s (%s)\n", cfg.ProjectsVolume, openshell.DefaultProjectsDir, cfg.ConfigVolume, openshell.DefaultConfigDir)
			fmt.Fprintf(out, "  Config:   %s\n", cfgDir)
			return nil
		},
	}
}

func newOpenshellStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show health and status of the OpenShell gateway and OpenShell sandbox",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			cfg, err := loadOpenshellConfig()
			if err != nil {
				return fmt.Errorf("load OpenShell config: %w", err)
			}
			oscli := openshell.NewClient(cfg)
			out := cmd.OutOrStdout()

			binStr := "missing"
			binOK := false
			if bin, err := openshell.LookPath(); err == nil {
				binStr = bin
				binOK = true
			}

			gwStr := "unreachable"
			if binOK {
				if st, err := oscli.GatewayStatus(ctx); err == nil {
					gwStr = st
				} else {
					gwStr = fmt.Sprintf("unreachable (%v)", err)
				}
			}

			sandboxStr := "unknown"
			if binOK {
				st, err := oscli.InspectSandbox(ctx, cfg.SandboxName)
				if err != nil {
					sandboxStr = fmt.Sprintf("error (%v)", err)
				} else if !st.Exists {
					sandboxStr = "missing"
				} else if st.Status != "" {
					sandboxStr = st.Status
				} else {
					sandboxStr = "stopped"
				}
			}

			imageStr := "missing"
			if ok, err := openshell.CheckDockerImage(ctx, cfg.Image); err == nil && ok {
				imageStr = "present"
			} else if err != nil {
				imageStr = fmt.Sprintf("unknown (%v)", err)
			}

			fmt.Fprintf(out, "openshell CLI: %s\n", binStr)
			fmt.Fprintf(out, "Gateway:       http://127.0.0.1:%d (%s)\n", cfg.GatewayPort, gwStr)
			fmt.Fprintf(out, "Sandbox:       %s (%s)\n", cfg.SandboxName, sandboxStr)
			fmt.Fprintf(out, "Agent Image:   %s (%s)\n", cfg.Image, imageStr)

			credNames := sortedCredNames(cfg.Creds)
			if len(credNames) == 0 {
				fmt.Fprintf(out, "Credentials:   none\n")
			} else {
				fmt.Fprintf(out, "Credentials:   %s\n", strings.Join(credNames, ", "))
			}
			return nil
		},
	}
}

func newOpenshellShellCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "shell",
		Short: "Attach an interactive shell into the OpenShell sandbox",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			cfg, err := loadOpenshellConfig()
			if err != nil {
				return fmt.Errorf("load OpenShell config: %w", err)
			}
			oscli := openshell.NewClient(cfg)

			if _, err := ensureOpenshellBinary(cmd.ErrOrStderr()); err != nil {
				return err
			}
			if err := ensureSandboxRunning(ctx, oscli, cfg.SandboxName); err != nil {
				return err
			}

			exitCode, err := oscli.Shell(ctx)
			if err != nil {
				return err
			}
			if exitCode != 0 {
				return &exitError{code: exitCode}
			}
			return nil
		},
	}
}

func newOpenshellExecCmd() *cobra.Command {
	var (
		workdir string
		noTTY   bool
	)

	cmd := &cobra.Command{
		Use:   "exec [flags] [--] <cmd> [args...]",
		Short: "Run a command inside the OpenShell sandbox",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			cfg, err := loadOpenshellConfig()
			if err != nil {
				return fmt.Errorf("load OpenShell config: %w", err)
			}
			oscli := openshell.NewClient(cfg)

			if _, err := ensureOpenshellBinary(cmd.ErrOrStderr()); err != nil {
				return err
			}
			if err := ensureSandboxRunning(ctx, oscli, cfg.SandboxName); err != nil {
				return err
			}

			isTTY := !noTTY && term.IsTerminal(int(os.Stdin.Fd()))
			exitCode, err := oscli.Exec(ctx, openshell.ExecOptions{
				Cmd:         args,
				Workdir:     workdir,
				Interactive: true,
				TTY:         isTTY,
			})
			if err != nil {
				return err
			}
			if exitCode != 0 {
				return &exitError{code: exitCode}
			}
			return nil
		},
	}

	cmd.Flags().SetInterspersed(false)
	cmd.Flags().StringVarP(&workdir, "workdir", "w", openshell.DefaultWorkspaceDir, "Working directory inside the sandbox")
	cmd.Flags().BoolVar(&noTTY, "no-tty", false, "Disable TTY allocation")
	return cmd
}

func newOpenshellCredsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "creds",
		Short: "Manage OpenShell provider credentials",
	}

	cmd.AddCommand(
		newOpenshellCredsSetCmd(),
		newOpenshellCredsListCmd(),
		newOpenshellCredsRemoveCmd(),
	)

	return cmd
}

func newOpenshellCredsSetCmd() *cobra.Command {
	var (
		fromEnv    bool
		fromStdin  bool
		allowHosts []string
	)

	cmd := &cobra.Command{
		Use:   "set <KEY>",
		Short: "Register or update a credential without leaking its value on the command line",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := args[0]
			if fromEnv && fromStdin {
				return fmt.Errorf("cannot specify both --from-env and --stdin")
			}
			if err := openshell.ValidateCredKey(key); err != nil {
				return err
			}

			seenHosts := make(map[string]struct{}, len(allowHosts))
			normalizedHosts := make([]string, 0, len(allowHosts))
			for _, h := range allowHosts {
				norm, err := openshell.NormalizeHost(h)
				if err != nil {
					return fmt.Errorf("invalid --allow-host %q: %w", h, err)
				}
				if _, dup := seenHosts[norm]; dup {
					continue
				}
				seenHosts[norm] = struct{}{}
				normalizedHosts = append(normalizedHosts, norm)
			}

			cfg, err := loadOpenshellConfig()
			if err != nil {
				return fmt.Errorf("load OpenShell config: %w", err)
			}
			oscli := openshell.NewClient(cfg)
			if _, err := ensureOpenshellBinary(cmd.ErrOrStderr()); err != nil {
				return err
			}

			var secret string
			switch {
			case fromEnv:
				secret, err = openshell.ReadSecretFromEnv(key)
			case fromStdin:
				secret, err = openshell.ReadSecretFromStdin(cmd.InOrStdin())
			default:
				secret, err = openshell.ReadSecretInteractive(key, cmd.ErrOrStderr())
			}
			if err != nil {
				return err
			}

			if err := oscli.SetCredential(cmd.Context(), key, secret, normalizedHosts); err != nil {
				return fmt.Errorf("store credential %q: %w", key, err)
			}

			if cfg.Creds == nil {
				cfg.Creds = make(map[string]openshell.CredMeta)
			}
			cfg.Creds[key] = openshell.CredMeta{
				Name:       key,
				AllowHosts: normalizedHosts,
				UpdatedAt:  time.Now().UTC(),
			}
			if err := openshell.WriteBootstrapFiles(cfg); err != nil {
				return fmt.Errorf("update OpenShell config and policy: %w", err)
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Stored credential %s (policy.yaml updated; run `dotdev openshell rebuild` to apply to the running sandbox).\n", key)
			return nil
		},
	}

	cmd.Flags().BoolVar(&fromEnv, "from-env", false, "Read credential value from the host environment variable <KEY>")
	cmd.Flags().BoolVar(&fromStdin, "stdin", false, "Read credential value from standard input")
	cmd.Flags().StringArrayVar(&allowHosts, "allow-host", nil, "Bind credential to an allowed outbound domain (repeatable)")
	return cmd
}

func newOpenshellCredsListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List registered OpenShell credential names and allowed hosts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadOpenshellConfig()
			if err != nil {
				return fmt.Errorf("load OpenShell config: %w", err)
			}

			names := sortedCredNames(cfg.Creds)
			if len(names) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No OpenShell credentials registered.")
				return nil
			}

			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tALLOW HOSTS\tUPDATED")
			for _, name := range names {
				meta := cfg.Creds[name]
				hosts := "-"
				if len(meta.AllowHosts) > 0 {
					hosts = strings.Join(meta.AllowHosts, ",")
				}
				updated := "-"
				if !meta.UpdatedAt.IsZero() {
					updated = meta.UpdatedAt.UTC().Format(time.RFC3339)
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\n", meta.Name, hosts, updated)
			}
			return tw.Flush()
		},
	}
}

func newOpenshellCredsRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <KEY>",
		Short: "Remove a registered OpenShell credential",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := args[0]
			if err := openshell.ValidateCredKey(key); err != nil {
				return err
			}

			cfg, err := loadOpenshellConfig()
			if err != nil {
				return fmt.Errorf("load OpenShell config: %w", err)
			}
			oscli := openshell.NewClient(cfg)
			if _, err := ensureOpenshellBinary(cmd.ErrOrStderr()); err != nil {
				return err
			}

			if err := oscli.RemoveCredential(cmd.Context(), key); err != nil {
				return fmt.Errorf("remove credential %q: %w", key, err)
			}

			if cfg.Creds != nil {
				delete(cfg.Creds, key)
			}
			if err := openshell.WriteBootstrapFiles(cfg); err != nil {
				return fmt.Errorf("update OpenShell config and policy: %w", err)
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Removed credential %s.\n", key)
			return nil
		},
	}
}

func newOpenshellConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Read or update OpenShell configuration",
	}

	cmd.AddCommand(
		newOpenshellConfigShowCmd(),
		newOpenshellConfigGetCmd(),
		newOpenshellConfigSetCmd(),
	)

	return cmd
}

func newOpenshellConfigShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Show all OpenShell configuration keys and current values",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadOpenshellConfig()
			if err != nil {
				return fmt.Errorf("load OpenShell config: %w", err)
			}
			keys := []string{
				"sandbox_name",
				"image",
				"gateway_port",
				"workspace_volume",
				"allow_registries",
				"allow_hosts",
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "KEY\tVALUE")
			for _, k := range keys {
				val, err := cfg.GetValue(k)
				if err != nil {
					return err
				}
				if val == "" {
					val = "-"
				}
				fmt.Fprintf(tw, "%s\t%s\n", k, val)
			}
			return tw.Flush()
		},
	}
}

func newOpenshellConfigGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <key>",
		Short: "Print an OpenShell configuration value",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadOpenshellConfig()
			if err != nil {
				return fmt.Errorf("load OpenShell config: %w", err)
			}
			val, err := cfg.GetValue(args[0])
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), val)
			return nil
		},
	}
}

func newOpenshellConfigSetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "set <key> <val>",
		Short: "Update an OpenShell configuration value and regenerate bootstrap files",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			key, val := args[0], args[1]
			cfg, err := loadOpenshellConfig()
			if err != nil {
				return fmt.Errorf("load OpenShell config: %w", err)
			}
			if err := cfg.SetValue(key, val); err != nil {
				return err
			}
			if err := openshell.WriteBootstrapFiles(cfg); err != nil {
				return fmt.Errorf("write bootstrap files: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Updated %s = %s (policy.yaml regenerated)\n", key, val)

			if key == "allow_hosts" || key == "allow_registries" {
				if _, err := openshell.LookPath(); err == nil {
					oscli := openshell.NewClient(cfg)
					st, inspectErr := oscli.InspectSandbox(cmd.Context(), cfg.SandboxName)
					if inspectErr == nil && st.Exists && st.Status == "running" {
						if err := oscli.ApplyPolicy(cmd.Context()); err != nil {
							return err
						}
						fmt.Fprintf(cmd.OutOrStdout(), "Applied updated network policy live to sandbox %q.\n", cfg.SandboxName)
					}
				}
			}
			return nil
		},
	}
}

func newOpenshellStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "Stop the OpenShell sandbox (gateway stays up)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadOpenshellConfig()
			if err != nil {
				return fmt.Errorf("load OpenShell config: %w", err)
			}
			oscli := openshell.NewClient(cfg)
			if _, err := ensureOpenshellBinary(cmd.ErrOrStderr()); err != nil {
				return err
			}

			if err := oscli.StopSandbox(cmd.Context()); err != nil {
				return fmt.Errorf("stop sandbox %q: %w", cfg.SandboxName, err)
			}
			if len(cfg.Remotes) > 0 {
				stopAllRemotes(cmd.Context(), cfg, cmd.OutOrStdout())
				_ = cfg.Save()
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Stopped sandbox %s (gateway remains running).\n", cfg.SandboxName)
			return nil
		},
	}
}

func newOpenshellDownCmd() *cobra.Command {
	var removeVolumes bool

	cmd := &cobra.Command{
		Use:   "down",
		Short: "Remove the OpenShell sandbox and stop the OpenShell gateway",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			cfg, err := loadOpenshellConfig()
			if err != nil {
				return fmt.Errorf("load OpenShell config: %w", err)
			}
			oscli := openshell.NewClient(cfg)
			if _, err := ensureOpenshellBinary(cmd.ErrOrStderr()); err != nil {
				return err
			}

			st, inspectErr := oscli.InspectSandbox(ctx, cfg.SandboxName)
			if inspectErr != nil {
				return fmt.Errorf("inspect sandbox %q: %w", cfg.SandboxName, inspectErr)
			}
			if st.Exists {
				if err := oscli.DeleteSandbox(ctx, removeVolumes); err != nil {
					return fmt.Errorf("delete sandbox %q: %w", cfg.SandboxName, err)
				}
			}

			if len(cfg.Remotes) > 0 {
				stopAllRemotes(ctx, cfg, cmd.OutOrStdout())
				_ = cfg.Save()
			}

			if err := oscli.GatewayDown(ctx); err != nil {
				return fmt.Errorf("stop OpenShell gateway: %w", err)
			}

			if removeVolumes {
				fmt.Fprintf(cmd.OutOrStdout(), "Removed sandbox %s, volumes (%s, %s), and stopped gateway.\n", cfg.SandboxName, cfg.ProjectsVolume, cfg.ConfigVolume)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "Removed sandbox %s and stopped gateway (volumes %s, %s preserved).\n", cfg.SandboxName, cfg.ProjectsVolume, cfg.ConfigVolume)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&removeVolumes, "volumes", false, "Also remove the persistent projects and config Docker volumes")
	return cmd
}

func newOpenshellRebuildCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rebuild",
		Short: "Recreate the OpenShell sandbox from the latest local agent image",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			cfg, err := loadOpenshellConfig()
			if err != nil {
				return fmt.Errorf("load OpenShell config: %w", err)
			}
			oscli := openshell.NewClient(cfg)
			if _, err := ensureOpenshellBinary(cmd.ErrOrStderr()); err != nil {
				return err
			}

			if err := checkAgentImage(ctx, cfg.Image, cmd.ErrOrStderr()); err != nil {
				return err
			}

			st, inspectErr := oscli.InspectSandbox(ctx, cfg.SandboxName)
			if inspectErr != nil {
				return fmt.Errorf("inspect sandbox %q: %w", cfg.SandboxName, inspectErr)
			}
			if st.Exists {
				if err := oscli.DeleteSandbox(ctx, false); err != nil {
					return fmt.Errorf("delete sandbox %q: %w", cfg.SandboxName, err)
				}
			}

			if err := openshell.WriteBootstrapFiles(cfg); err != nil {
				return fmt.Errorf("write bootstrap files: %w", err)
			}

			if err := oscli.CreateSandbox(ctx); err != nil {
				return fmt.Errorf("recreate sandbox %q: %w", cfg.SandboxName, err)
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Rebuilt sandbox %s from %s (volumes %s, %s and credentials preserved).\n",
				cfg.SandboxName, cfg.Image, cfg.ProjectsVolume, cfg.ConfigVolume)
			return nil
		},
	}
}

func sortedCredNames(creds map[string]openshell.CredMeta) []string {
	if len(creds) == 0 {
		return nil
	}
	names := make([]string, 0, len(creds))
	for k := range creds {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}
