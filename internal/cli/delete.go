package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"dotdev/internal/lockfile"
	"dotdev/internal/state"
)

func newDeleteCmd() *cobra.Command {
	var (
		nameFlag string
		force    bool
	)

	cmd := &cobra.Command{
		Use:   "delete",
		Short: "Delete a dev container and all Docker-managed resources",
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

			out := cmd.OutOrStdout()
			deletedID := t.ContainerID

			if t.Info != nil {
				if isRunning(t.Info) && !force {
					return fmt.Errorf("container %q (%s) is running.\nRun `dotdev stop` first or pass --force", t.Name, shortID(t.Info.ID))
				}
				res, err := dcli.DeleteContainerAndResources(ctx, t.Info.ID, force)
				if err != nil {
					return fmt.Errorf("delete container %q: %w", t.Name, err)
				}
				deletedID = t.Info.ID
				fmt.Fprintf(out, "Deleted container %q (%s)\n", t.Name, shortID(deletedID))
				if len(res.Volumes) > 0 {
					fmt.Fprintf(out, "  Volumes removed: %s\n", strings.Join(res.Volumes, ", "))
				}
				if res.Network != "" {
					fmt.Fprintf(out, "  Network removed: %s\n", res.Network)
				}
				if res.Image != "" {
					fmt.Fprintf(out, "  Image removed:   %s\n", res.Image)
				}
			} else {
				fmt.Fprintf(out, "No live Docker container found for %q; cleaning up managed resources and metadata.\n", t.Name)
				res := dcli.CleanupManagedResources(ctx, t.Name, force)
				if len(res.Volumes) > 0 {
					fmt.Fprintf(out, "  Volumes removed: %s\n", strings.Join(res.Volumes, ", "))
				}
				if res.Network != "" {
					fmt.Fprintf(out, "  Network removed: %s\n", res.Network)
				}
				if res.Image != "" {
					fmt.Fprintf(out, "  Image removed:   %s\n", res.Image)
				}
			}

			lockRemoved := false
			if t.RootPath != "" && lockfile.Exists(t.RootPath) {
				lockID, err := lockfile.Read(t.RootPath)
				if err == nil && (lockID == "" || lockID == deletedID || lockID == t.ContainerID) {
					if err := lockfile.Remove(t.RootPath); err != nil {
						return fmt.Errorf("remove %s: %w", lockfile.FileName, err)
					}
					lockRemoved = true
				}
			}
			if lockRemoved {
				fmt.Fprintf(out, "  Lockfile removed: %s\n", lockfile.FilePath(t.RootPath))
			}

			if t.Entry != nil {
				reg.Remove(t.Entry.Name)
				if err := reg.Save(); err != nil {
					return fmt.Errorf("save state registry: %w", err)
				}
				fmt.Fprintf(out, "  State removed:    %s\n", t.Entry.Name)
			} else if _, ok := reg.Get(t.Name); ok {
				reg.Remove(t.Name)
				if err := reg.Save(); err != nil {
					return fmt.Errorf("save state registry: %w", err)
				}
				fmt.Fprintf(out, "  State removed:    %s\n", t.Name)
			}

			return nil
		},
	}

	cmd.Flags().StringVarP(&nameFlag, "name", "n", "", "Container name")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Force removal of a running container")
	return cmd
}
