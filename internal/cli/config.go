package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"dotdev/internal/openshell"
	"dotdev/internal/state"
)

func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect and update global dotdev configuration",
	}
	cmd.AddCommand(
		newConfigShowCmd(),
		newConfigGetCmd(),
		newConfigSetCmd(),
		newConfigAddHostCmd(),
		newConfigRemoveHostCmd(),
	)
	return cmd
}

func newConfigShowCmd() *cobra.Command {
	var (
		sshFlag  bool
		nameFlag string
	)
	cmd := &cobra.Command{
		Use:   "show",
		Short: "Print global configuration JSON (or workspace SSH config with --ssh)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if sshFlag {
				ws, err := resolveWorkspace(nameFlag)
				if err != nil {
					return err
				}
				if _, err := ensureOpenshellBinary(cmd.ErrOrStderr()); err != nil {
					return err
				}
				block, err := ws.Client.SSHConfig(cmd.Context())
				if err != nil {
					return err
				}
				fmt.Fprint(cmd.OutOrStdout(), block)
				return nil
			}
			cfg, err := openshell.LoadConfig()
			if err != nil {
				return err
			}
			data, err := json.MarshalIndent(cfg, "", "  ")
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), string(data))
			return nil
		},
	}
	cmd.Flags().BoolVar(&sshFlag, "ssh", false, "Print OpenShell SSH config entry for the workspace")
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name (with --ssh)")
	return cmd
}

func newConfigGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <key>",
		Short: "Get a global configuration value",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := openshell.LoadConfig()
			if err != nil {
				return err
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

func newConfigSetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "set <key> <value>",
		Short: "Update a global configuration value and regenerate policy.yaml",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			key, val := args[0], args[1]
			cfg, err := openshell.LoadConfig()
			if err != nil {
				return err
			}
			if err := cfg.SetValue(key, val); err != nil {
				return err
			}
			if err := openshell.WriteBootstrapFiles(cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Updated %s = %s (policy.yaml regenerated)\n", key, val)
			if key == "allow_hosts" || key == "allow_registries" {
				if err := applyPolicyToTrackedWorkspaces(cmd.Context(), cmd.OutOrStdout()); err != nil {
					return err
				}
			}
			if strings.TrimSpace(key) == "image" {
				fmt.Fprintln(cmd.OutOrStdout(), "Run `dotdev rebuild` to recreate the workspace from the new base image.")
			}
			return nil
		},
	}
}

func newConfigAddHostCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "add-host <host>",
		Short: "Add a host to global allow_hosts and push updated policies live",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := openshell.LoadConfig()
			if err != nil {
				return err
			}
			added, host, err := cfg.AddAllowHost(args[0])
			if err != nil {
				return err
			}
			if !added {
				fmt.Fprintf(cmd.OutOrStdout(), "Host %s is already in allow_hosts; ensuring live policies are up to date.\n", host)
				return applyPolicyToTrackedWorkspaces(cmd.Context(), cmd.OutOrStdout())
			}
			if err := openshell.WriteBootstrapFiles(cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Added %s to allow_hosts (policy.yaml regenerated).\n", host)
			return applyPolicyToTrackedWorkspaces(cmd.Context(), cmd.OutOrStdout())
		},
	}
}

func newConfigRemoveHostCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove-host <host>",
		Short: "Remove a custom host from global allow_hosts and push updated policies live",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := openshell.LoadConfig()
			if err != nil {
				return err
			}
			removed, host, err := cfg.RemoveAllowHost(args[0])
			if err != nil {
				return err
			}
			if !removed {
				fmt.Fprintf(cmd.OutOrStdout(), "Host %s was not present in allow_hosts; ensuring live policies are up to date.\n", host)
				return applyPolicyToTrackedWorkspaces(cmd.Context(), cmd.OutOrStdout())
			}
			if err := openshell.WriteBootstrapFiles(cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed %s from allow_hosts (policy.yaml regenerated).\n", host)
			return applyPolicyToTrackedWorkspaces(cmd.Context(), cmd.OutOrStdout())
		},
	}
}

func applyPolicyToTrackedWorkspaces(ctx context.Context, out io.Writer) error {
	reg, regErr := state.Load()
	if regErr != nil {
		return fmt.Errorf("load workspace registry to apply live policy: %w", regErr)
	}
	var errs []error
	for _, e := range reg.List() {
		ws, wsErr := resolveWorkspace(e.Name)
		if wsErr != nil {
			fmt.Fprintf(out, "Skipped workspace %q: %v\n", e.Name, wsErr)
			errs = append(errs, fmt.Errorf("workspace %q: %w", e.Name, wsErr))
			continue
		}
		policyPath, writeErr := openshell.WriteWorkspacePolicy(ws.WSCfg)
		if writeErr != nil {
			fmt.Fprintf(out, "Skipped workspace %q: %v\n", ws.Name, writeErr)
			errs = append(errs, fmt.Errorf("write policy for %q: %w", ws.Name, writeErr))
			continue
		}
		if lintErr := ws.Client.LintPolicy(ctx, policyPath); lintErr != nil {
			fmt.Fprintf(out, "Skipped live policy update for workspace %q: %v\n", ws.Name, lintErr)
			errs = append(errs, fmt.Errorf("lint policy for %q: %w", ws.Name, lintErr))
			continue
		}
		st, inspectErr := ws.Client.InspectSandbox(ctx, ws.WSCfg.SandboxName)
		if inspectErr != nil {
			fmt.Fprintf(out, "Skipped live policy update for workspace %q: %v\n", ws.Name, inspectErr)
			errs = append(errs, fmt.Errorf("inspect sandbox for %q: %w", ws.Name, inspectErr))
			continue
		}
		if !st.Exists || !isSandboxRunning(st.Status) {
			fmt.Fprintf(out, "Skipped live policy update for workspace %q (sandbox status: %s).\n", ws.Name, st.Status)
			continue
		}
		if err := ws.Client.ApplyPolicy(ctx); err != nil {
			fmt.Fprintf(out, "Skipped live policy update for workspace %q: %v\n", ws.Name, err)
			errs = append(errs, fmt.Errorf("apply live policy to %q: %w", ws.Name, err))
			continue
		}
		fmt.Fprintf(out, "Applied updated network policy live to workspace %q.\n", ws.Name)
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}
