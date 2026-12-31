package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"dotdev/internal/openshell"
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
	cmd.Flags().StringVarP(&nameFlag, "name", "n", "", "Workspace name (with --ssh)")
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
				if ws, wsErr := resolveWorkspace(""); wsErr == nil {
					if st, inspectErr := ws.Client.InspectSandbox(cmd.Context(), ws.WSCfg.SandboxName); inspectErr == nil && st.Exists {
						if _, writeErr := openshell.WriteWorkspacePolicy(ws.WSCfg); writeErr == nil {
							if err := ws.Client.ApplyPolicy(cmd.Context()); err != nil {
								return fmt.Errorf("apply live policy to %q: %w", ws.Name, err)
							}
							fmt.Fprintf(cmd.OutOrStdout(), "Applied updated network policy live to workspace %q.\n", ws.Name)
						}
					}
				}
			}
			if strings.TrimSpace(key) == "image" {
				fmt.Fprintln(cmd.OutOrStdout(), "Run `dotdev rebuild` to recreate the workspace from the new base image.")
			}
			return nil
		},
	}
}
