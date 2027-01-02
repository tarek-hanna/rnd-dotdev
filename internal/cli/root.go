package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"dotdev/internal/config"
	"dotdev/internal/dockerfile"
	"dotdev/internal/lockfile"
	"dotdev/internal/openshell"
	"dotdev/internal/state"
)

// exitError carries an explicit process exit code (used to propagate remote
// command exit codes from exec and shell without extra error formatting).
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string {
	if e.err != nil {
		return e.err.Error()
	}
	return fmt.Sprintf("exit status %d", e.code)
}

func (e *exitError) Unwrap() error {
	return e.err
}

// Execute runs the root CLI command and returns the process exit code.
func Execute() int {
	cmd := newRootCmd()
	err := cmd.Execute()
	if err == nil {
		return 0
	}
	var ee *exitError
	if errors.As(err, &ee) {
		if ee.err != nil {
			fmt.Fprintf(os.Stderr, "error: %s\n", ee.err)
		}
		return ee.code
	}
	fmt.Fprintf(os.Stderr, "error: %s\n", err)
	return 1
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "dotdev",
		Short: "Manage isolated OpenShell agent workspaces on Docker (macOS & Linux)",
		Long: `dotdev manages isolated, policy-locked NVIDIA OpenShell workspaces on Docker
(Docker Desktop on macOS or Docker Engine on Linux). Each initialized workspace
gets its own sandbox, network policy, and persistent named Docker volumes
(/workspace/projects and /workspace/config).`,
		SilenceErrors: true,
		SilenceUsage:  true,
	}

	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return &exitError{code: 2, err: err}
	})
	cobra.AddTemplateFunc("cmdNameWithAliases", func(c *cobra.Command) string {
		if len(c.Aliases) == 0 {
			return c.Name()
		}
		return c.Name() + "," + strings.Join(c.Aliases, ",")
	})
	root.SetUsageTemplate(strings.Replace(
		root.UsageTemplate(),
		"{{rpad .Name .NamePadding }}",
		"{{rpad (cmdNameWithAliases .) .NamePadding }}",
		1,
	))

	root.AddCommand(
		newVersionCmd(),
		newUpdateCmd(),
		newDoctorCmd(),
		newInitCmd(),
		newStartCmd(),
		newStopCmd(),
		newRestartCmd(),
		newRebuildCmd(),
		newStatusCmd(),
		newLogsCmd(),
		newLsCmd(),
		newDeleteCmd(),
		newExecCmd(),
		newShellCmd(),
		newOpenshellAgentCmd(),
		newOpenshellRemoteCmd(),
		newExposeCmd(),
		newWebCmd(),
		newEditorCmd(),
		newCredsCmd(),
		newGHCmd(),
		newConfigCmd(),
	)

	registerWorkspaceCompletions(root)
	return root
}

// registerWorkspaceCompletions attaches dynamic workspace-name completion to
// every subcommand that defines a --workspace flag.
func registerWorkspaceCompletions(cmd *cobra.Command) {
	if cmd.Flags().Lookup("workspace") != nil {
		_ = cmd.RegisterFlagCompletionFunc("workspace", completeWorkspaceNames)
	}
	for _, sub := range cmd.Commands() {
		registerWorkspaceCompletions(sub)
	}
}

func completeWorkspaceNames(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	reg, err := state.Load()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var names []string
	for _, e := range reg.List() {
		if toComplete == "" || strings.HasPrefix(e.Name, toComplete) {
			names = append(names, e.Name)
		}
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}

type resolvedWorkspace struct {
	Name    string
	RootDir string
	ProjCfg *config.Config
	GlobCfg *openshell.Config
	WSCfg   *openshell.Config
	Client  *openshell.Client
}

func absWD() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("get working directory: %w", err)
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return "", fmt.Errorf("resolve absolute path: %w", err)
	}
	return abs, nil
}

func loadOpenshellConfig() (*openshell.Config, error) {
	return openshell.LoadConfig()
}

// resolveWorkspace locates the target workspace using --workspace / -w, .dotdev.lock,
// state.json path matching, or .dotdev.yml in cwd.
func resolveWorkspace(nameFlag string) (*resolvedWorkspace, error) {
	globCfg, err := openshell.LoadConfig()
	if err != nil {
		return nil, fmt.Errorf("load global config: %w", err)
	}
	reg, err := state.Load()
	if err != nil {
		return nil, fmt.Errorf("load state registry: %w", err)
	}

	var name, rootDir string
	if strings.TrimSpace(nameFlag) != "" {
		name = config.SanitizeName(nameFlag)
		if entry, ok := reg.Get(name); ok {
			rootDir = entry.Path
		}
	} else {
		cwd, err := absWD()
		if err != nil {
			return nil, err
		}
		rootDir = cwd
		if locked, lockErr := lockfile.Read(cwd); lockErr == nil && strings.TrimSpace(locked) != "" {
			name = config.SanitizeName(locked)
		} else if entry, ok := reg.FindByPath(cwd); ok {
			name = entry.Name
		} else {
			projCfg, cfgErr := config.LoadConfig(cwd)
			if cfgErr != nil {
				return nil, cfgErr
			}
			if projCfg.Name != "" {
				name = config.SanitizeName(projCfg.Name)
			} else {
				return nil, fmt.Errorf("no workspace found for %s and no --workspace/-w provided.\nRun `dotdev init` here, or pass --workspace <workspace>", cwd)
			}
		}
		if err := reg.CheckNameUnique(name, rootDir); err != nil {
			return nil, err
		}
	}

	projCfg := config.DefaultConfig()
	if rootDir != "" {
		if loaded, cfgErr := config.LoadConfig(rootDir); cfgErr == nil {
			projCfg = loaded
		} else {
			return nil, cfgErr
		}
	}

	normHosts := make([]string, 0, len(projCfg.Network.AllowHosts))
	for _, h := range projCfg.Network.AllowHosts {
		norm, normErr := openshell.NormalizeHost(h)
		if normErr != nil {
			return nil, fmt.Errorf("invalid host in %s network.allow_hosts: %w", config.ConfigFileName, normErr)
		}
		normHosts = append(normHosts, norm)
	}

	wsCfg := globCfg.ForWorkspace(
		name,
		effectiveImage(name, projCfg, globCfg),
		normHosts,
		projCfg.Network.AllowRegistries,
		projCfg.Network.Binaries,
	)

	// Attach only the explicitly listed providers when .dotdev.yml specifies creds;
	// otherwise attach all global providers.
	wsCreds := make(map[string]openshell.CredMeta)
	if len(projCfg.Creds.Global) > 0 || len(projCfg.Creds.Workspace) > 0 {
		for _, k := range projCfg.Creds.Global {
			if meta, ok := globCfg.Creds[k]; ok {
				wsCreds[k] = meta
			}
		}
		wsSaved, _ := openshell.LoadWorkspaceCreds(name)
		for _, k := range projCfg.Creds.Workspace {
			pName, _ := openshell.ProviderNameFor(k, name)
			if meta, ok := wsSaved[k]; ok {
				wsCreds[pName] = meta
			} else {
				wsCreds[pName] = openshell.CredMeta{Name: k}
			}
		}
	} else {
		for k, meta := range globCfg.Creds {
			wsCreds[k] = meta
		}
	}
	wsCfg.Creds = wsCreds

	return &resolvedWorkspace{
		Name:    name,
		RootDir: rootDir,
		ProjCfg: projCfg,
		GlobCfg: globCfg,
		WSCfg:   wsCfg,
		Client:  openshell.NewClient(wsCfg),
	}, nil
}

func effectiveBaseImage(projCfg *config.Config, globCfg *openshell.Config) string {
	if strings.TrimSpace(projCfg.BaseImage) != "" {
		return strings.TrimSpace(projCfg.BaseImage)
	}
	if strings.TrimSpace(globCfg.Image) != "" {
		return strings.TrimSpace(globCfg.Image)
	}
	return openshell.DefaultImageTag
}

func effectiveImage(wsName string, projCfg *config.Config, globCfg *openshell.Config) string {
	if len(projCfg.Packages) > 0 {
		return "dotdev/" + wsName + ":latest"
	}
	return effectiveBaseImage(projCfg, globCfg)
}

func ensureWorkspaceImage(ctx context.Context, ws *resolvedWorkspace, errOut io.Writer) error {
	base := effectiveBaseImage(ws.ProjCfg, ws.GlobCfg)
	if err := checkAgentImage(ctx, base, errOut); err != nil {
		return err
	}
	if len(ws.ProjCfg.Packages) == 0 {
		ws.WSCfg.Image = base
		return nil
	}
	tag := "dotdev/" + ws.Name + ":latest"
	df, err := dockerfile.GenerateWorkspaceLayer(base, ws.ProjCfg.Packages)
	if err != nil {
		return err
	}
	fmt.Fprintf(errOut, "Building workspace image %s (layering %d package(s) on %s)...\n", tag, len(ws.ProjCfg.Packages), base)
	if err := openshell.BuildLayeredImage(ctx, tag, df); err != nil {
		return err
	}
	ws.WSCfg.Image = tag
	return nil
}

func ensureOpenshellBinary(errOut io.Writer) (string, error) {
	if _, err := openshell.LookPathDockerDriver(); err != nil {
		fmt.Fprintf(errOut, "openshell-driver-docker not found. Installing prebuilt driver...\n")
		if err := openshell.InstallDockerDriver(context.Background(), errOut); err != nil {
			return "", fmt.Errorf("install openshell-driver-docker: %w", err)
		}
	}
	if bin, err := openshell.LookPath(); err == nil {
		return bin, nil
	}
	fmt.Fprintf(errOut, "OpenShell CLI not found. Installing via official installer...\n")
	if err := openshell.InstallCLI(context.Background(), errOut); err != nil {
		return "", fmt.Errorf("install openshell CLI: %w\nSee: %s", err, openshell.InstallDocsURL)
	}
	bin, err := openshell.LookPath()
	if err != nil {
		return "", fmt.Errorf("openshell CLI still not found in PATH after installation.\nSee: %s", openshell.InstallDocsURL)
	}
	return bin, nil
}

func ensureSandboxRunning(ctx context.Context, oscli *openshell.Client, name string) error {
	st, err := oscli.InspectSandbox(ctx, name)
	if err != nil {
		return fmt.Errorf("inspect sandbox %q: %w", name, err)
	}
	if !st.Exists || st.Status == "missing" {
		return fmt.Errorf("sandbox %q does not exist.\nRun `dotdev start` first", name)
	}
	if !isSandboxRunning(st.Status) {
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

func remoteKeyFor(workspace, name string) string {
	if strings.TrimSpace(workspace) == "" {
		return name
	}
	return workspace + ":" + name
}
