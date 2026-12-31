package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"dotdev/internal/openshell"
)

func newOpenshellRemoteCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remote",
		Short: "Expose agent web UIs privately over host-only Tailscale HTTPS",
		Long: `Forwards agent web ports from the OpenShell sandbox strictly to 127.0.0.1 on your
Mac via 'openshell forward' and exposes them privately inside your tailnet
using 'tailscale serve' (never 'tailscale funnel').`,
	}

	cmd.AddCommand(
		newOpenshellRemoteStartCmd(),
		newOpenshellRemoteStopCmd(),
		newOpenshellRemoteStatusCmd(),
	)

	return cmd
}

func newOpenshellRemoteStartCmd() *cobra.Command {
	var (
		nameFlag          string
		portOverride      int
		httpsPortOverride int
	)

	cmd := &cobra.Command{
		Use:   "start <opencode|port>",
		Short: "Forward an agent port to 127.0.0.1 and expose it via tailscale serve",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			entry, err := openshell.ResolveRemoteTarget(args[0], portOverride, httpsPortOverride)
			if err != nil {
				return err
			}

			ws, err := resolveWorkspace(nameFlag)
			if err != nil {
				return err
			}
			cfg := ws.GlobCfg
			oscli := ws.Client
			if _, err := ensureOpenshellBinary(cmd.ErrOrStderr()); err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Checking Tailscale...\n")
			tsBin, err := openshell.LookPathTailscale()
			if err != nil {
				return err
			}
			dnsName, err := openshell.TailscaleDNSName(ctx, tsBin)
			if err != nil {
				return err
			}

			fmt.Fprintf(out, "Checking sandbox %s...\n", ws.WSCfg.SandboxName)
			if err := ensureSandboxRunning(ctx, oscli, ws.WSCfg.SandboxName); err != nil {
				return err
			}

			wsKey := remoteKeyFor(ws.Name, entry.Name)
			if httpsPortOverride == 0 {
				if chosen := nextFreeHTTPSPort(cfg, wsKey, entry.HTTPSPort); chosen != entry.HTTPSPort {
					fmt.Fprintf(out, "Tailscale HTTPS port %d is in use by another workspace; using %d.\n", entry.HTTPSPort, chosen)
					entry.HTTPSPort = chosen
				}
			}
			if err := checkRemotePortConflict(cfg, wsKey, entry.Port, entry.HTTPSPort); err != nil {
				return err
			}

			fmt.Fprintf(out, "Starting loopback forward 127.0.0.1:%d -> %s:%d...\n", entry.Port, ws.WSCfg.SandboxName, entry.Port)
			if err := oscli.StartForward(ctx, entry.Port); err != nil {
				return err
			}
			fmt.Fprintf(out, "Configuring tailscale serve on :%d -> http://127.0.0.1:%d...\n", entry.HTTPSPort, entry.Port)
			if err := openshell.TailscaleServeStart(ctx, tsBin, entry.HTTPSPort, entry.Port); err != nil {
				_ = oscli.StopForward(ctx, entry.Port)
				return err
			}

			entry.URL = fmt.Sprintf("https://%s:%d", dnsName, entry.HTTPSPort)
			entry.UpdatedAt = time.Now().UTC()
			if cfg.Remotes == nil {
				cfg.Remotes = make(map[string]openshell.RemoteEntry)
			}
			cfg.Remotes[remoteKeyFor(ws.Name, entry.Name)] = entry
			if err := cfg.Save(); err != nil {
				return fmt.Errorf("save config: %w", err)
			}

			fmt.Fprintf(out, "Remote access enabled for %s (workspace %q, tailnet-only HTTPS):\n", entry.Name, ws.Name)
			fmt.Fprintf(out, "  URL:      %s\n", entry.URL)
			fmt.Fprintf(out, "  Loopback: http://127.0.0.1:%d -> %s:%d\n", entry.Port, ws.WSCfg.SandboxName, entry.Port)
			fmt.Fprintln(out, "  Note:     keep your Mac awake (e.g. `caffeinate -d`) while using it from your phone.")
			return nil
		},
	}

	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	cmd.Flags().IntVar(&portOverride, "port", 0, "Override sandbox/loopback port")
	cmd.Flags().IntVar(&httpsPortOverride, "https-port", 0, "Override Tailscale HTTPS port")
	return cmd
}

func newOpenshellRemoteStopCmd() *cobra.Command {
	var nameFlag string
	cmd := &cobra.Command{
		Use:   "stop [opencode|port|all]",
		Short: "Stop remote access forward(s) and tailscale serve mapping(s)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stopSig := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stopSig()

			ws, err := resolveWorkspace(nameFlag)
			if err != nil {
				return err
			}
			cfg := ws.GlobCfg
			if len(cfg.Remotes) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No active remote mappings configured.")
				return nil
			}

			target := "all"
			if len(args) == 1 {
				target = args[0]
			}
			if target == "all" {
				stopWorkspaceRemotes(ctx, cfg, ws.Name, cmd.OutOrStdout())
				if err := cfg.Save(); err != nil {
					return fmt.Errorf("save config: %w", err)
				}
				return nil
			}

			key := remoteKeyFor(ws.Name, target)
			entry, ok := cfg.Remotes[key]
			if !ok {
				resolved, err := openshell.ResolveRemoteTarget(target, 0, 0)
				if err != nil {
					return err
				}
				key = remoteKeyFor(ws.Name, resolved.Name)
				entry, ok = cfg.Remotes[key]
				if !ok {
					return fmt.Errorf("no active remote mapping for %q in workspace %q", target, ws.Name)
				}
			}

			stopOneRemote(ctx, ws.WSCfg, entry, cmd.OutOrStdout())
			delete(cfg.Remotes, key)
			if err := cfg.Save(); err != nil {
				return fmt.Errorf("save config: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	return cmd
}

func newOpenshellRemoteStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "List active remote access mappings and private tailnet URLs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadOpenshellConfig()
			if err != nil {
				return fmt.Errorf("load config: %w", err)
			}
			if len(cfg.Remotes) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No active remote mappings. Run `dotdev remote start opencode` (or a port).")
				return nil
			}

			names := make([]string, 0, len(cfg.Remotes))
			for name := range cfg.Remotes {
				names = append(names, name)
			}
			sort.Strings(names)

			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "WORKSPACE:NAME\tLOOPBACK\tHTTPS PORT\tTAILNET URL")
			for _, name := range names {
				r := cfg.Remotes[name]
				url := r.URL
				if url == "" {
					url = "-"
				}
				fmt.Fprintf(tw, "%s\t127.0.0.1:%d\t%d\t%s\n", name, r.Port, r.HTTPSPort, url)
			}
			return tw.Flush()
		},
	}
}

func nextFreeHTTPSPort(cfg *openshell.Config, selfKey string, start int) int {
	used := make(map[int]struct{}, len(cfg.Remotes))
	for key, r := range cfg.Remotes {
		if key == selfKey {
			continue
		}
		used[r.HTTPSPort] = struct{}{}
	}
	for p := start; p <= 65535; p++ {
		if _, taken := used[p]; !taken {
			return p
		}
	}
	return start
}

func checkRemotePortConflict(cfg *openshell.Config, selfKey string, port, httpsPort int) error {
	for key, r := range cfg.Remotes {
		if key == selfKey {
			continue
		}
		if r.Port == port {
			return fmt.Errorf("loopback port %d is already in use by remote %q", port, key)
		}
		if r.HTTPSPort == httpsPort {
			return fmt.Errorf("Tailscale HTTPS port %d is already in use by remote %q (pass --https-port <other>)", httpsPort, key)
		}
	}
	return nil
}

func stopWorkspaceRemotes(ctx context.Context, cfg *openshell.Config, workspace string, out io.Writer) {
	prefix := workspace + ":"
	names := make([]string, 0, len(cfg.Remotes))
	for key := range cfg.Remotes {
		if strings.HasPrefix(key, prefix) || key == workspace {
			names = append(names, key)
		}
	}
	sort.Strings(names)
	wsCfg := *cfg
	wsCfg.WorkspaceName = workspace
	wsCfg.SandboxName = openshell.SandboxNameFor(workspace)
	for _, key := range names {
		stopOneRemote(ctx, &wsCfg, cfg.Remotes[key], out)
		delete(cfg.Remotes, key)
	}
}

func stopOneRemote(ctx context.Context, cfg *openshell.Config, entry openshell.RemoteEntry, out io.Writer) {
	if tsBin, err := openshell.LookPathTailscale(); err == nil {
		_ = openshell.TailscaleServeStop(ctx, tsBin, entry.HTTPSPort)
	}
	oscli := openshell.NewClient(cfg)
	_ = oscli.StopForward(ctx, entry.Port)
	if out != nil {
		fmt.Fprintf(out, "Stopped remote access for %s (port %d, https %d).\n", entry.Name, entry.Port, entry.HTTPSPort)
	}
}

func detectOpencodeServicePort(ctx context.Context, oscli *openshell.Client, workdir string) (int, error) {
	out, err := oscli.ExecCapture(ctx, workdir, "opencode", "service", "status")
	if err != nil {
		return 0, err
	}
	// Expected format: http://127.0.0.1:49374
	idx := len(out)
	for i := len(out) - 1; i >= 0; i-- {
		if out[i] == ':' {
			idx = i + 1
			break
		}
	}
	if idx >= len(out) {
		return 0, fmt.Errorf("could not parse port from opencode service status: %q", out)
	}
	portStr := ""
	for i := idx; i < len(out) && out[i] >= '0' && out[i] <= '9'; i++ {
		portStr += string(out[i])
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("invalid port %q from opencode service status: %q", portStr, out)
	}
	return port, nil
}

func newOpenshellAgentCmd() *cobra.Command {
	var (
		nameFlag          string
		remote            bool
		portOverride      int
		httpsPortOverride int
		workdir           string
		noRemote          bool
	)

	cmd := &cobra.Command{
		Use:   "agent [flags] <opencode|agy|copilot> [-- extra-args...]",
		Short: "Run an agent CLI (or start remote access with --remote) inside the workspace sandbox",
		Long: `Runs an agent CLI interactively in /workspace by default:
  dotdev agent opencode
  dotdev agent agy
  dotdev agent copilot

With --remote (placed before the agent name; supported for opencode only):
  dotdev agent --remote opencode   # opencode background service + Tailscale HTTPS (:8443) + native pair QR`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := args[0]
			extraArgs := args[1:]
			switch target {
			case "opencode", "agy", "copilot":
			default:
				return fmt.Errorf("unsupported agent target %q (supported: opencode, agy, copilot)", target)
			}

			ctx, stopSig := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stopSig()

			ws, err := resolveWorkspace(nameFlag)
			if err != nil {
				return err
			}
			cfg := ws.GlobCfg
			oscli := ws.Client
			if _, err := ensureOpenshellBinary(cmd.ErrOrStderr()); err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			if err := ensureSandboxRunning(ctx, oscli, ws.WSCfg.SandboxName); err != nil {
				return err
			}

			if !remote {
				agentCmd := append([]string{target}, extraArgs...)
				exitCode, err := oscli.Exec(ctx, openshell.ExecOptions{
					Cmd:         agentCmd,
					Workdir:     workdir,
					Interactive: true,
					TTY:         term.IsTerminal(int(os.Stdin.Fd())),
				})
				if err != nil {
					return err
				}
				if exitCode != 0 {
					return &exitError{code: exitCode}
				}
				return nil
			}

			if target != "opencode" {
				return fmt.Errorf("--remote is only supported for opencode; run `dotdev agent %s` for the CLI or `dotdev remote start <port>` for a custom web port", target)
			}

			entry, err := openshell.ResolveRemoteTarget(target, portOverride, httpsPortOverride)
			if err != nil {
				return err
			}

			// Ensure OpenCode's background service is running and discover its actual port
			// so `opencode pair --url ...` and `openshell forward` target the exact same server.
			servicePort := entry.Port
			if _, err := oscli.Exec(ctx, openshell.ExecOptions{
				Cmd:         []string{"opencode", "service", "start"},
				Workdir:     workdir,
				Interactive: false,
				TTY:         false,
			}); err != nil {
				return fmt.Errorf("start opencode background service: %w", err)
			}
			if detectedPort, detErr := detectOpencodeServicePort(ctx, oscli, workdir); detErr == nil && detectedPort > 0 && portOverride == 0 {
				servicePort = detectedPort
				entry.Port = detectedPort
			}

			if !noRemote {
				wsKey := remoteKeyFor(ws.Name, entry.Name)
				if httpsPortOverride == 0 {
					if chosen := nextFreeHTTPSPort(cfg, wsKey, entry.HTTPSPort); chosen != entry.HTTPSPort {
						fmt.Fprintf(out, "Tailscale HTTPS port %d is in use by another workspace; using %d.\n", entry.HTTPSPort, chosen)
						entry.HTTPSPort = chosen
					}
				}
				if err := checkRemotePortConflict(cfg, wsKey, servicePort, entry.HTTPSPort); err != nil {
					return err
				}
				tsBin, err := openshell.LookPathTailscale()
				if err != nil {
					return err
				}
				dnsName, err := openshell.TailscaleDNSName(ctx, tsBin)
				if err != nil {
					return err
				}
				fmt.Fprintf(out, "Starting loopback forward 127.0.0.1:%d -> %s:%d...\n", servicePort, ws.WSCfg.SandboxName, servicePort)
				if err := oscli.StartForward(ctx, servicePort); err != nil {
					return err
				}
				fmt.Fprintf(out, "Configuring tailscale serve on :%d -> http://127.0.0.1:%d...\n", entry.HTTPSPort, servicePort)
				if err := openshell.TailscaleServeStart(ctx, tsBin, entry.HTTPSPort, servicePort); err != nil {
					_ = oscli.StopForward(ctx, servicePort)
					return err
				}
				entry.URL = fmt.Sprintf("https://%s:%d", dnsName, entry.HTTPSPort)
				entry.UpdatedAt = time.Now().UTC()
				if cfg.Remotes == nil {
					cfg.Remotes = make(map[string]openshell.RemoteEntry)
				}
				cfg.Remotes[remoteKeyFor(ws.Name, entry.Name)] = entry
				if err := cfg.Save(); err != nil {
					_ = openshell.TailscaleServeStop(ctx, tsBin, entry.HTTPSPort)
					_ = oscli.StopForward(ctx, servicePort)
					return fmt.Errorf("save config: %w", err)
				}

				fmt.Fprintf(out, "\n  Tailnet URL: %s\n", entry.URL)
				fmt.Fprintf(out, "  Service:     http://127.0.0.1:%d (background)\n\n", servicePort)
				fmt.Fprintln(out, "Generating one-time OpenCode pairing link...")

				pairCode, err := oscli.Exec(ctx, openshell.ExecOptions{
					Cmd:         []string{"opencode", "pair", "--url", entry.URL},
					Workdir:     workdir,
					Interactive: true,
					TTY:         term.IsTerminal(int(os.Stdin.Fd())),
				})
				if err != nil {
					return err
				}
				if pairCode != 0 {
					return &exitError{code: pairCode}
				}
				fmt.Fprintf(out, "\nTo stop later: dotdev remote stop -w %s %s\n", ws.Name, entry.Name)
				return nil
			}

			fmt.Fprintf(out, "OpenCode background service is running at http://127.0.0.1:%d inside %s.\n", servicePort, ws.WSCfg.SandboxName)
			return nil
		},
	}

	cmd.Flags().SetInterspersed(false)
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	cmd.Flags().BoolVar(&remote, "remote", false, "Start remote web/mobile access (opencode via Tailscale)")
	cmd.Flags().IntVar(&portOverride, "port", 0, "Override sandbox/loopback port with --remote opencode (default: 4096)")
	cmd.Flags().IntVar(&httpsPortOverride, "https-port", 0, "Override Tailscale HTTPS port with --remote opencode (default: 8443)")
	cmd.Flags().StringVar(&workdir, "workdir", openshell.DefaultWorkspaceDir, "Working directory inside the sandbox")
	cmd.Flags().BoolVar(&noRemote, "no-tailscale", false, "With --remote opencode, skip configuring Tailscale/forward")
	return cmd
}
