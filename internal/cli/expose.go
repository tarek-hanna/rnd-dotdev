package cli

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"dotdev/internal/openshell"
)

func forwardKeyFor(workspace string, hostPort int) string {
	return fmt.Sprintf("%s:%d", strings.TrimSpace(workspace), hostPort)
}

func workspaceForwards(globCfg *openshell.Config, wsName string) []openshell.ForwardEntry {
	if globCfg == nil || len(globCfg.Forwards) == 0 {
		return nil
	}
	prefix := strings.TrimSpace(wsName) + ":"
	out := make([]openshell.ForwardEntry, 0)
	for k, f := range globCfg.Forwards {
		if strings.HasPrefix(k, prefix) {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].HostPort < out[j].HostPort
	})
	return out
}

func formatWorkspacePorts(globCfg *openshell.Config, wsName string) string {
	fwds := workspaceForwards(globCfg, wsName)
	if len(fwds) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(fwds))
	for _, f := range fwds {
		parts = append(parts, openshell.PortMapping{
			HostPort:    f.HostPort,
			SandboxPort: f.SandboxPort,
		}.String())
	}
	return strings.Join(parts, ", ")
}

func startWorkspacePorts(ctx context.Context, ws *resolvedWorkspace) error {
	if len(ws.ProjCfg.Network.Ports) == 0 {
		return nil
	}
	mappings, err := openshell.ParsePortMappings(ws.ProjCfg.Network.Ports)
	if err != nil {
		return fmt.Errorf("invalid network.ports for workspace %q: %w", ws.Name, err)
	}
	if ws.GlobCfg.Forwards == nil {
		ws.GlobCfg.Forwards = make(map[string]openshell.ForwardEntry)
	}
	for _, m := range mappings {
		if err := ws.Client.StartForwardMapping(ctx, m); err != nil {
			return fmt.Errorf("expose port %s for workspace %q: %w", m.String(), ws.Name, err)
		}
		ws.GlobCfg.Forwards[forwardKeyFor(ws.Name, m.HostPort)] = openshell.ForwardEntry{
			HostPort:    m.HostPort,
			SandboxPort: m.SandboxPort,
			Source:      "config",
			UpdatedAt:   time.Now().UTC(),
		}
	}
	return ws.GlobCfg.Save()
}

func stopWorkspaceForwards(ctx context.Context, globCfg *openshell.Config, wsName string, out io.Writer) {
	if globCfg == nil || len(globCfg.Forwards) == 0 {
		return
	}
	fwds := workspaceForwards(globCfg, wsName)
	if len(fwds) == 0 {
		return
	}
	wsCfg := globCfg.ForWorkspace(wsName, "", nil, false, nil)
	client := openshell.NewClient(wsCfg)
	for _, f := range fwds {
		_ = client.StopForward(ctx, f.HostPort)
		delete(globCfg.Forwards, forwardKeyFor(wsName, f.HostPort))
		if out != nil {
			fmt.Fprintf(out, "Stopped port forward 127.0.0.1:%d -> %s:%d.\n", f.HostPort, wsCfg.SandboxName, f.SandboxPort)
		}
	}
}

func newExposeCmd() *cobra.Command {
	var nameFlag string
	cmd := &cobra.Command{
		Use:   "expose [port|host:sandbox...]",
		Short: "Forward sandbox port(s) to 127.0.0.1 on the host",
		Long: `Forwards one or more ports from a workspace sandbox strictly to 127.0.0.1
on your Mac via 'openshell forward'. Accepts <port> (same host and sandbox port)
or <host>:<sandbox>. Persistent ports can also be declared under network.ports in .dotdev.yml.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				_ = cmd.Help()
				return &exitError{
					code: 2,
					err:  fmt.Errorf("specify `list` or pass a port mapping (e.g. `dotdev expose 4200` or `dotdev expose 6060:3000`)"),
				}
			}
			ctx := cmd.Context()
			mappings, err := openshell.ParsePortMappings(args)
			if err != nil {
				return &exitError{code: 2, err: err}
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
			if err := ensureSandboxRunning(ctx, ws.Client, ws.WSCfg.SandboxName); err != nil {
				return err
			}
			if ws.GlobCfg.Forwards == nil {
				ws.GlobCfg.Forwards = make(map[string]openshell.ForwardEntry)
			}
			out := cmd.OutOrStdout()
			for _, m := range mappings {
				if err := ws.Client.StartForwardMapping(ctx, m); err != nil {
					return err
				}
				ws.GlobCfg.Forwards[forwardKeyFor(ws.Name, m.HostPort)] = openshell.ForwardEntry{
					HostPort:    m.HostPort,
					SandboxPort: m.SandboxPort,
					Source:      "ad-hoc",
					UpdatedAt:   time.Now().UTC(),
				}
				fmt.Fprintf(out, "Forwarded http://127.0.0.1:%d -> %s:%d\n", m.HostPort, ws.WSCfg.SandboxName, m.SandboxPort)
			}
			return ws.GlobCfg.Save()
		},
	}
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	cmd.AddCommand(
		newExposeListCmd(),
		newExposeStopCmd(),
	)
	return cmd
}

func newExposeListCmd() *cobra.Command {
	var nameFlag string
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List exposed loopback port forwards for a workspace",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws, err := resolveWorkspace(nameFlag)
			if err != nil {
				return err
			}
			fwds := workspaceForwards(ws.GlobCfg, ws.Name)
			if len(fwds) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "No exposed ports for workspace %q.\n", ws.Name)
				return nil
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "HOST\tSANDBOX\tSOURCE\tURL")
			for _, f := range fwds {
				fmt.Fprintf(tw, "127.0.0.1:%d\t%d\t%s\thttp://127.0.0.1:%d\n", f.HostPort, f.SandboxPort, f.Source, f.HostPort)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	return cmd
}

func newExposeStopCmd() *cobra.Command {
	var (
		nameFlag string
		allFlag  bool
	)
	cmd := &cobra.Command{
		Use:   "stop [port...]",
		Short: "Stop one or more exposed port forwards for a workspace",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if !allFlag && len(args) == 0 {
				return &exitError{code: 2, err: fmt.Errorf("specify one or more host ports to stop, or pass --all")}
			}
			ws, err := resolveWorkspace(nameFlag)
			if err != nil {
				return err
			}
			if allFlag {
				if len(workspaceForwards(ws.GlobCfg, ws.Name)) == 0 {
					fmt.Fprintf(cmd.OutOrStdout(), "No exposed ports for workspace %q.\n", ws.Name)
					return nil
				}
				stopWorkspaceForwards(ctx, ws.GlobCfg, ws.Name, cmd.OutOrStdout())
				return ws.GlobCfg.Save()
			}
			for _, raw := range args {
				p, err := strconv.Atoi(strings.TrimSpace(raw))
				if err != nil || p < 1 || p > 65535 {
					return &exitError{code: 2, err: fmt.Errorf("invalid host port %q (must be an integer between 1 and 65535)", raw)}
				}
				if err := ws.Client.StopForward(ctx, p); err != nil {
					return err
				}
				delete(ws.GlobCfg.Forwards, forwardKeyFor(ws.Name, p))
				fmt.Fprintf(cmd.OutOrStdout(), "Stopped port forward 127.0.0.1:%d for %s.\n", p, ws.WSCfg.SandboxName)
			}
			return ws.GlobCfg.Save()
		},
	}
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	cmd.Flags().BoolVar(&allFlag, "all", false, "Stop all exposed port forwards for the workspace")
	return cmd
}
