package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"dotdev/internal/docker"
	"dotdev/internal/openshell"
	"dotdev/internal/state"
)

func newLsCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List all tracked dotdev containers",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			reg, err := state.Load()
			if err != nil {
				return fmt.Errorf("load state registry: %w", err)
			}

			entries := reg.List()
			if len(entries) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No dotdev containers found. Run `dotdev init` in a directory to get started.")
				printOpenshellFooter(cmd.OutOrStdout())
				return nil
			}

			ctx := cmd.Context()
			dcli, err := docker.NewClient()
			dockerOK := false
			if err == nil {
				pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				if pingErr := dcli.Ping(pingCtx); pingErr == nil {
					dockerOK = true
				}
				cancel()
			}
			if dockerOK {
				defer dcli.Close()
				dirty := false
				now := time.Now().UTC()
				for _, e := range entries {
					if e.ContainerID == "" {
						continue
					}
					info, inspectErr := dcli.InspectContainer(ctx, e.ContainerID)
					newStatus := e.Status
					if inspectErr == nil {
						if info.State != nil && info.State.Running {
							newStatus = state.StatusRunning
						} else {
							newStatus = state.StatusStopped
						}
					} else if docker.IsNotFound(inspectErr) {
						newStatus = state.StatusMissing
					}
					if newStatus != e.Status {
						updated := *e
						updated.Status = newStatus
						updated.UpdatedAt = now
						_ = reg.Upsert(updated)
						e.Status = newStatus
						dirty = true
					}
				}
				if dirty {
					_ = reg.Save()
				}
			} else {
				if dcli != nil {
					_ = dcli.Close()
				}
				fmt.Fprintln(os.Stderr, "warning: Docker daemon is unreachable; showing cached state.")
			}

			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tID\tSTATUS\tIMAGE\tPORTS\tPATH")
			for _, e := range entries {
				id := shortID(e.ContainerID)
				status := e.Status
				if status == "" {
					status = "-"
				}
				image := e.Image
				if image == "" {
					image = "-"
				}
				ports := "-"
				if len(e.Ports) > 0 {
					ports = strings.Join(e.Ports, ",")
				}
				path := e.Path
				if path == "" {
					path = "-"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", e.Name, id, status, image, ports, path)
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			printOpenshellFooter(cmd.OutOrStdout())
			return nil
		},
	}
}

func printOpenshellFooter(w io.Writer) {
	if !openshell.Exists() {
		return
	}
	cfg, err := openshell.LoadConfig()
	if err != nil {
		return
	}
	cfgPath, _ := openshell.ConfigPath()
	fmt.Fprintf(w, "\nOpenShell singleton: %s (image: %s, config: %s) — run `dotdev openshell status` for live health.\n",
		cfg.SandboxName, cfg.Image, cfgPath)
}
