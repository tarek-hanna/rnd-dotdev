package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"dotdev/internal/state"
)

func newRestartCmd() *cobra.Command {
	var (
		nameFlag string
		timeout  int
	)

	cmd := &cobra.Command{
		Use:   "restart",
		Short: "Restart a dev container",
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

			if err := dcli.RestartContainer(ctx, t.Info.ID, timeout); err != nil {
				return fmt.Errorf("restart container %q: %w", t.Name, err)
			}

			syncEntryFromInspect(reg, t, state.StatusRunning, time.Now().UTC())
			if err := reg.Save(); err != nil {
				return fmt.Errorf("save state registry: %w", err)
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Restarted container %q (%s).\n", t.Name, shortID(t.Info.ID))
			return nil
		},
	}

	cmd.Flags().StringVarP(&nameFlag, "name", "n", "", "Container name")
	cmd.Flags().IntVarP(&timeout, "timeout", "t", 10, "Seconds to wait before killing the container")
	return cmd
}
