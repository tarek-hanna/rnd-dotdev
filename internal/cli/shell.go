package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"dotdev/internal/config"
	"dotdev/internal/docker"
	"dotdev/internal/state"
)

func newShellCmd() *cobra.Command {
	var (
		nameFlag  string
		shellFlag string
	)

	cmd := &cobra.Command{
		Use:   "shell",
		Short: "Open an interactive shell inside a running dev container",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			dcli, err := connectAndPing(ctx)
			if err != nil {
				return err
			}
			defer dcli.Close()

			reg, err := state.Load()
			if err != nil {
				return fmt.Errorf("load state registry: %w", err)
			}

			t, err := resolveTarget(ctx, dcli, reg, nameFlag)
			if err != nil {
				return err
			}
			if err := requireLiveContainer(t); err != nil {
				return err
			}
			if !isRunning(t.Info) {
				return fmt.Errorf("container %q (%s) is not running.\nRun `dotdev start` first", t.Name, shortID(t.Info.ID))
			}

			shellPath := shellFlag
			if shellPath == "" && t.RootPath != "" {
				if cfg, err := config.LoadConfig(t.RootPath); err == nil && cfg.Shell != "" {
					shellPath = cfg.Shell
				}
			}
			if shellPath == "" {
				shellPath = config.DefaultShell
			}

			exitCode, err := dcli.Shell(ctx, docker.ShellOptions{
				ContainerID: t.Info.ID,
				Shell:       shellPath,
				Workdir:     docker.WorkspaceDir,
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

	cmd.Flags().StringVarP(&nameFlag, "name", "n", "", "Container name")
	cmd.Flags().StringVarP(&shellFlag, "shell", "s", "", "Shell binary to execute inside the container")
	return cmd
}
