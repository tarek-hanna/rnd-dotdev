package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"dotdev/internal/config"
	"dotdev/internal/openshell"
	"dotdev/internal/state"
)

func newCredsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "creds",
		Short: "Manage global and per-workspace OpenShell credential providers",
		Long: `Registers API keys and tokens in OpenShell's gateway provider store.
Raw secret values are never stored in .dotdev.yml, config.json, policy.yaml,
or passed on CLI arguments.`,
	}
	cmd.AddCommand(
		newCredsSetCmd(),
		newCredsListCmd(),
		newCredsRemoveCmd(),
	)
	return cmd
}

func newCredsSetCmd() *cobra.Command {
	var (
		allowHosts []string
		fromEnv    string
		useStdin   bool
		globalFlag bool
		workspace  string
	)
	cmd := &cobra.Command{
		Use:   "set <KEY>",
		Short: "Store a credential via hidden prompt, --from-env, or --stdin",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := args[0]
			if err := openshell.ValidateCredKey(key); err != nil {
				return err
			}
			if len(allowHosts) == 0 {
				return fmt.Errorf("at least one --allow-host is required")
			}
			if fromEnv != "" && useStdin {
				return fmt.Errorf("specify only one of --from-env or --stdin")
			}
			var secret string
			var err error
			switch {
			case fromEnv != "":
				secret, err = openshell.ReadSecretFromEnv(fromEnv)
			case useStdin:
				secret, err = openshell.ReadSecretFromStdin(cmd.InOrStdin())
			default:
				secret, err = openshell.ReadSecretInteractive(key, cmd.ErrOrStderr())
			}
			if err != nil {
				return err
			}
			globCfg, err := openshell.LoadConfig()
			if err != nil {
				return err
			}
			oscli := openshell.NewClient(globCfg)
			ws := strings.TrimSpace(workspace)
			if cmd.Flags().Changed("global") && globalFlag && ws != "" {
				return fmt.Errorf("specify only one of --global or --workspace")
			}
			if ws != "" {
				ws = config.SanitizeName(ws)
				wsCfg := globCfg.ForWorkspace(ws, "", nil, false, nil)
				if err := openshell.NewClient(wsCfg).SetWorkspaceCredential(cmd.Context(), ws, key, secret, allowHosts); err != nil {
					return err
				}
				wsCreds, err := openshell.LoadWorkspaceCreds(ws)
				if err != nil {
					return err
				}
				wsCreds[key] = openshell.CredMeta{
					Name:       key,
					AllowHosts: allowHosts,
				}
				if err := openshell.SaveWorkspaceCreds(ws, wsCreds); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Stored workspace credential %s for %q (run `dotdev rebuild -w %s` to attach).\n", key, ws, ws)
				return nil
			}
			if err := oscli.SetCredential(cmd.Context(), key, secret, allowHosts); err != nil {
				return err
			}
			globCfg.Creds[key] = openshell.CredMeta{
				Name:       key,
				AllowHosts: allowHosts,
			}
			if err := openshell.WriteBootstrapFiles(globCfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Stored global credential %s (run `dotdev rebuild` to attach to running workspaces).\n", key)
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&allowHosts, "allow-host", nil, "HTTPS host allowed for this credential (repeatable)")
	cmd.Flags().StringVar(&fromEnv, "from-env", "", "Read secret value from the named host environment variable")
	cmd.Flags().BoolVar(&useStdin, "stdin", false, "Read secret value from stdin")
	cmd.Flags().BoolVar(&globalFlag, "global", true, "Store as a global reusable credential provider")
	cmd.Flags().StringVarP(&workspace, "workspace", "w", "", "Store as a workspace-namespaced credential provider")
	return cmd
}

func newCredsListCmd() *cobra.Command {
	var workspace string
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List stored global or workspace credential metadata (never secret values)",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws := strings.TrimSpace(workspace)
			if ws != "" {
				ws = config.SanitizeName(ws)
				wsCreds, err := openshell.LoadWorkspaceCreds(ws)
				if err != nil {
					return err
				}
				names := sortedCredNames(wsCreds)
				if len(names) == 0 {
					fmt.Fprintf(cmd.OutOrStdout(), "No workspace credentials stored for %q.\n", ws)
					return nil
				}
				tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
				fmt.Fprintln(tw, "KEY\tSCOPE\tALLOW HOSTS")
				for _, k := range names {
					fmt.Fprintf(tw, "%s\tworkspace:%s\t%s\n", k, ws, strings.Join(wsCreds[k].AllowHosts, ", "))
				}
				return tw.Flush()
			}
			cfg, err := openshell.LoadConfig()
			if err != nil {
				return err
			}
			names := sortedCredNames(cfg.Creds)
			if len(names) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No global credentials stored.")
				return nil
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "KEY\tSCOPE\tALLOW HOSTS")
			for _, k := range names {
				fmt.Fprintf(tw, "%s\tglobal\t%s\n", k, strings.Join(cfg.Creds[k].AllowHosts, ", "))
			}
			return tw.Flush()
		},
	}
	cmd.Flags().StringVarP(&workspace, "workspace", "w", "", "List credentials for a specific workspace")
	return cmd
}

func newCredsRemoveCmd() *cobra.Command {
	var (
		workspace string
		force     bool
	)
	cmd := &cobra.Command{
		Use:   "remove <KEY>",
		Short: "Remove a stored credential provider",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := args[0]
			globCfg, err := openshell.LoadConfig()
			if err != nil {
				return err
			}
			oscli := openshell.NewClient(globCfg)
			ws := strings.TrimSpace(workspace)
			if ws != "" {
				ws = config.SanitizeName(ws)
				wsCfg := globCfg.ForWorkspace(ws, "", nil, false, nil)
				if err := openshell.NewClient(wsCfg).RemoveWorkspaceCredential(cmd.Context(), ws, key); err != nil {
					return err
				}
				if wsCreds, err := openshell.LoadWorkspaceCreds(ws); err == nil {
					delete(wsCreds, key)
					_ = openshell.SaveWorkspaceCreds(ws, wsCreds)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Removed workspace credential %s for %q.\n", key, ws)
				return nil
			}
			if !force {
				reg, err := state.Load()
				if err != nil {
					return fmt.Errorf("load state registry to check credential usage: %w (pass --force to override)", err)
				}
				var refs []string
				for _, e := range reg.List() {
					if e.Path == "" {
						continue
					}
					projCfg, cfgErr := config.LoadConfig(e.Path)
					if cfgErr != nil {
						return fmt.Errorf("load %s for workspace %q to check credential usage: %w (pass --force to override)", config.ConfigFileName, e.Name, cfgErr)
					}
					if len(projCfg.Creds.Global) == 0 && len(projCfg.Creds.Workspace) == 0 {
						refs = append(refs, e.Name)
						continue
					}
					for _, k := range projCfg.Creds.Global {
						if k == key {
							refs = append(refs, e.Name)
							break
						}
					}
				}
				if len(refs) > 0 {
					return fmt.Errorf("global credential %s is referenced by workspace(s) [%s]; pass --force to remove", key, strings.Join(refs, ", "))
				}
			}
			if err := oscli.RemoveCredential(cmd.Context(), key); err != nil {
				return err
			}
			delete(globCfg.Creds, key)
			if err := openshell.WriteBootstrapFiles(globCfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed global credential %s.\n", key)
			return nil
		},
	}
	cmd.Flags().StringVarP(&workspace, "workspace", "w", "", "Remove a workspace-namespaced credential provider")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Remove a global credential even if workspaces are tracked")
	return cmd
}
