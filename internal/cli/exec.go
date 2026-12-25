package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"dotdev/internal/docker"
	"dotdev/internal/state"
)

func newExecCmd() *cobra.Command {
	var (
		nameFlag    string
		workdir     string
		envVars     []string
		interactive bool
		tty         bool
	)

	cmd := &cobra.Command{
		Use:   "exec [flags] [--] <cmd> [args...]",
		Short: "Execute a command inside a running dev container",
		Args:  cobra.MinimumNArgs(1),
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

			exitCode, err := dcli.Exec(ctx, docker.ExecOptions{
				ContainerID: t.Info.ID,
				Cmd:         args,
				Workdir:     workdir,
				Env:         envVars,
				Stdin:       interactive,
				TTY:         tty,
				In:          os.Stdin,
				Out:         cmd.OutOrStdout(),
				Err:         cmd.ErrOrStderr(),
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
	cmd.Flags().StringVarP(&nameFlag, "name", "n", "", "Container name")
	cmd.Flags().StringVarP(&workdir, "workdir", "w", docker.WorkspaceDir, "Working directory inside the container")
	cmd.Flags().StringArrayVarP(&envVars, "env", "e", nil, "Set environment variable (KEY=VAL)")
	cmd.Flags().BoolVarP(&interactive, "interactive", "i", false, "Keep STDIN open")
	cmd.Flags().BoolVarP(&tty, "tty", "t", false, "Allocate a pseudo-TTY")
	return cmd
}
