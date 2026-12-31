package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"dotdev/internal/config"
	"dotdev/internal/openshell"
)

func newGHCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "gh",
		Short: "Configure GitHub commit identity and SSH commit signing",
		Long: `Manages GitHub commit identity (username, email) and dedicated SSH commit-signing
keys (global by default, or per-workspace with -w/--workspace). Synced into workspaces
automatically on start/rebuild with commit.gpgsign = true.`,
	}
	cmd.AddCommand(
		newGHConfigCmd(),
		newGHSignCmd(),
	)
	return cmd
}

func newGHConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect or update global GitHub commit identity defaults",
	}
	cmd.AddCommand(
		newGHConfigShowCmd(),
		newGHConfigGetCmd(),
		newGHConfigSetCmd(),
	)
	return cmd
}

func newGHConfigShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Show global GitHub commit identity",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := openshell.GHConfigDir("")
			if err != nil {
				return err
			}
			cfg, err := openshell.LoadGHConfig(dir)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "username: %s\n", emptyDash(cfg.Username))
			fmt.Fprintf(out, "email:    %s\n", emptyDash(cfg.Email))
			fmt.Fprintf(out, "key:      %s\n", emptyDash(cfg.Alias))
			return nil
		},
	}
}

func newGHConfigGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <username|email>",
		Short: "Get a global GitHub commit identity value",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := openshell.GHConfigDir("")
			if err != nil {
				return err
			}
			cfg, err := openshell.LoadGHConfig(dir)
			if err != nil {
				return err
			}
			switch strings.ToLower(strings.TrimSpace(args[0])) {
			case "username":
				fmt.Fprintln(cmd.OutOrStdout(), cfg.Username)
			case "email":
				fmt.Fprintln(cmd.OutOrStdout(), cfg.Email)
			default:
				return fmt.Errorf("unknown gh config key %q (valid keys: username, email)", args[0])
			}
			return nil
		},
	}
}

func newGHConfigSetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "set <username|email> <value>",
		Short: "Set a global GitHub commit identity value",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := strings.ToLower(strings.TrimSpace(args[0]))
			val := strings.TrimSpace(args[1])
			if val == "" || strings.ContainsAny(val, "\r\n") {
				return fmt.Errorf("value for %q must be non-empty and single-line", key)
			}
			dir, err := openshell.GHConfigDir("")
			if err != nil {
				return err
			}
			cfg, err := openshell.LoadGHConfig(dir)
			if err != nil {
				return err
			}
			switch key {
			case "username":
				cfg.Username = val
			case "email":
				cfg.Email = val
			default:
				return fmt.Errorf("unknown gh config key %q (valid keys: username, email)", args[0])
			}
			if err := openshell.SaveGHConfig(dir, cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Updated global gh %s = %s\n", key, val)
			return nil
		},
	}
}

func newGHSignCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sign",
		Short: "Manage SSH commit-signing keys (global by default, or per-workspace)",
	}
	cmd.AddCommand(
		newGHSignCreateCmd(),
		newGHSignImportCmd(),
		newGHSignShowCmd(),
		newGHSignRemoveCmd(),
	)
	return cmd
}

func resolveGHScope(cmd *cobra.Command, globalFlag bool, nameFlag string) (string, error) {
	ws := strings.TrimSpace(nameFlag)
	if cmd.Flags().Changed("global") && globalFlag && ws != "" {
		return "", fmt.Errorf("specify only one of --global or --workspace")
	}
	if ws != "" {
		return config.SanitizeName(ws), nil
	}
	return "", nil
}

func promptIfMissing(in io.Reader, out io.Writer, label, current string) (string, error) {
	if strings.TrimSpace(current) != "" {
		return strings.TrimSpace(current), nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("%s is required (pass --%s or run `dotdev gh config set %s <value>`)", label, label, label)
	}
	fmt.Fprintf(out, "Enter GitHub commit %s: ", label)
	r := bufio.NewReader(in)
	line, err := r.ReadString('\n')
	if err != nil && len(strings.TrimSpace(line)) == 0 {
		return "", fmt.Errorf("read %s: %w", label, err)
	}
	val := strings.TrimSpace(line)
	if val == "" || strings.ContainsAny(val, "\r\n") {
		return "", fmt.Errorf("%s cannot be empty", label)
	}
	return val, nil
}

func printSigningSummary(out io.Writer, scope string, cfg *openshell.GHConfig) {
	label := "global"
	if scope != "" {
		label = "workspace " + scope
	}
	fmt.Fprintf(out, "Configured SSH commit signing (%s):\n", label)
	fmt.Fprintf(out, "  Username:   %s\n", cfg.Username)
	fmt.Fprintf(out, "  Email:      %s\n", cfg.Email)
	fmt.Fprintf(out, "  Key:        %s\n", cfg.Alias)
	fmt.Fprintf(out, "  Public key:\n%s\n", cfg.PubKey)
	fmt.Fprintln(out, "Register this public key on GitHub as Key type: Signing Key (not Authentication Key):")
	fmt.Fprintln(out, "  https://github.com/settings/ssh/new")
}

func trySyncRunningWorkspace(cmd *cobra.Command, scope string) {
	ws, err := resolveWorkspace(scope)
	if err != nil {
		return
	}
	st, err := ws.Client.InspectSandbox(cmd.Context(), ws.WSCfg.SandboxName)
	if err != nil || !st.Exists || !isSandboxRunning(st.Status) {
		return
	}
	if err := ws.Client.SyncGHSigning(cmd.Context()); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not sync signing config to running workspace %q: %v\n", ws.Name, err)
		return
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Synced signing config into running workspace %q.\n", ws.Name)
}

func newGHSignCreateCmd() *cobra.Command {
	var (
		alias      string
		username   string
		email      string
		globalFlag bool
		nameFlag   string
	)
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Generate a new dedicated ed25519 SSH signing key",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			scope, err := resolveGHScope(cmd, globalFlag, nameFlag)
			if err != nil {
				return err
			}
			dir, err := openshell.GHConfigDir(scope)
			if err != nil {
				return err
			}
			saved, err := openshell.LoadGHConfig(dir)
			if err != nil {
				return err
			}
			u, e := openshell.ResolveGitIdentity(cmd.Context(), username, email, saved)
			u, err = promptIfMissing(cmd.InOrStdin(), cmd.ErrOrStderr(), "username", u)
			if err != nil {
				return err
			}
			e, err = promptIfMissing(cmd.InOrStdin(), cmd.ErrOrStderr(), "email", e)
			if err != nil {
				return err
			}
			cfg, err := openshell.CreateSigningKey(cmd.Context(), dir, alias, u, e)
			if err != nil {
				return err
			}
			printSigningSummary(cmd.OutOrStdout(), scope, cfg)
			trySyncRunningWorkspace(cmd, scope)
			return nil
		},
	}
	cmd.Flags().StringVar(&alias, "key", openshell.DefaultSigningAlias, "Signing key name/filename")
	cmd.Flags().StringVar(&username, "username", "", "Git commit user.name (defaults to saved config or host git config)")
	cmd.Flags().StringVar(&email, "email", "", "Git commit user.email (must be verified on GitHub)")
	cmd.Flags().BoolVar(&globalFlag, "global", true, "Store as global signing configuration")
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name (store per-workspace override)")
	return cmd
}

func newGHSignImportCmd() *cobra.Command {
	var (
		srcPath    string
		alias      string
		username   string
		email      string
		globalFlag bool
		nameFlag   string
	)
	cmd := &cobra.Command{
		Use:   "import",
		Short: "Import an existing SSH signing private key file",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(srcPath) == "" {
				return fmt.Errorf("--path is required")
			}
			scope, err := resolveGHScope(cmd, globalFlag, nameFlag)
			if err != nil {
				return err
			}
			if openshell.IsDefaultHostAuthKey(srcPath) {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s looks like a default host SSH authentication key. Use a dedicated Signing-only key instead.\n", srcPath)
			}
			dir, err := openshell.GHConfigDir(scope)
			if err != nil {
				return err
			}
			saved, err := openshell.LoadGHConfig(dir)
			if err != nil {
				return err
			}
			u, e := openshell.ResolveGitIdentity(cmd.Context(), username, email, saved)
			u, err = promptIfMissing(cmd.InOrStdin(), cmd.ErrOrStderr(), "username", u)
			if err != nil {
				return err
			}
			e, err = promptIfMissing(cmd.InOrStdin(), cmd.ErrOrStderr(), "email", e)
			if err != nil {
				return err
			}
			cfg, err := openshell.ImportSigningKey(cmd.Context(), dir, srcPath, alias, u, e)
			if err != nil {
				return err
			}
			printSigningSummary(cmd.OutOrStdout(), scope, cfg)
			trySyncRunningWorkspace(cmd, scope)
			return nil
		},
	}
	cmd.Flags().StringVar(&srcPath, "path", "", "Path to the private SSH signing key file to import")
	cmd.Flags().StringVar(&alias, "key", openshell.DefaultSigningAlias, "Signing key name/filename")
	cmd.Flags().StringVar(&username, "username", "", "Git commit user.name (defaults to saved config or host git config)")
	cmd.Flags().StringVar(&email, "email", "", "Git commit user.email (must be verified on GitHub)")
	cmd.Flags().BoolVar(&globalFlag, "global", true, "Store as global signing configuration")
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name (store per-workspace override)")
	return cmd
}

func newGHSignShowCmd() *cobra.Command {
	var (
		globalFlag bool
		nameFlag   string
	)
	cmd := &cobra.Command{
		Use:   "show",
		Short: "Show configured SSH commit-signing identity and public key",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			scope, err := resolveGHScope(cmd, globalFlag, nameFlag)
			if err != nil {
				return err
			}
			cfg, _, err := openshell.ResolveEffectiveGHConfig(scope)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if !cfg.HasSigningKey() {
				fmt.Fprintln(out, "Signing: (not configured)")
				return nil
			}
			printSigningSummary(out, scope, cfg)
			return nil
		},
	}
	cmd.Flags().BoolVar(&globalFlag, "global", true, "Show global signing configuration")
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	return cmd
}

func newGHSignRemoveCmd() *cobra.Command {
	var (
		globalFlag bool
		nameFlag   string
	)
	cmd := &cobra.Command{
		Use:   "remove",
		Short: "Remove stored SSH commit-signing key",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			scope, err := resolveGHScope(cmd, globalFlag, nameFlag)
			if err != nil {
				return err
			}
			dir, err := openshell.GHConfigDir(scope)
			if err != nil {
				return err
			}
			saved, err := openshell.LoadGHConfig(dir)
			if err != nil {
				return err
			}
			if err := openshell.RemoveSigningKey(dir); err != nil {
				return err
			}
			if ws, wsErr := resolveWorkspace(scope); wsErr == nil {
				if st, inspErr := ws.Client.InspectSandbox(cmd.Context(), ws.WSCfg.SandboxName); inspErr == nil && st.Exists && isSandboxRunning(st.Status) {
					_ = ws.Client.ClearSandboxGHSigning(cmd.Context(), saved.Alias)
				}
			}
			label := "global"
			if scope != "" {
				label = "workspace " + scope
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed SSH commit-signing key (%s).\n", label)
			return nil
		},
	}
	cmd.Flags().BoolVar(&globalFlag, "global", true, "Remove global signing key")
	cmd.Flags().StringVarP(&nameFlag, "workspace", "w", "", "Workspace name")
	return cmd
}

func emptyDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}
