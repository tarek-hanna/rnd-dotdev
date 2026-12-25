package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"dotdev/internal/state"
)

func newStopCmd() *cobra.Command {
	var (
		nameFlag string
		timeout  int
	)

	cmd := &cobra.Command{
		Use:   "stop",
		Short: "Stop a running dev container",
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

			now := time.Now().UTC()
			out := cmd.OutOrStdout()

			if !isRunning(t.Info) {
				syncEntryFromInspect(reg, t, state.StatusStopped, now)
				if err := reg.Save(); err != nil {
					return fmt.Errorf("save state registry: %w", err)
				}
				fmt.Fprintf(out, "Container %q (%s) is already stopped.\n", t.Name, shortID(t.Info.ID))
				return nil
			}

			if err := dcli.StopContainer(ctx, t.Info.ID, timeout); err != nil {
				return fmt.Errorf("stop container %q: %w", t.Name, err)
			}

			syncEntryFromInspect(reg, t, state.StatusStopped, now)
			if err := reg.Save(); err != nil {
				return fmt.Errorf("save state registry: %w", err)
			}

			fmt.Fprintf(out, "Stopped container %q (%s).\n", t.Name, shortID(t.Info.ID))
			return nil
		},
	}

	cmd.Flags().StringVarP(&nameFlag, "name", "n", "", "Container name")
	cmd.Flags().IntVarP(&timeout, "timeout", "t", 10, "Seconds to wait before killing the container")
	return cmd
}
