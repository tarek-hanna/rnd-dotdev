package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"dotdev/internal/config"
	"dotdev/internal/lockfile"
	"dotdev/internal/state"
)

func newInitCmd() *cobra.Command {
	var nameFlag string

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Initialize the current directory for dotdev",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			dcli, err := connectAndPing(ctx)
			if err != nil {
				return err
			}
			defer dcli.Close()

			cwd, err := absWD()
			if err != nil {
				return err
			}

			name := config.DeriveName(cwd)
			if nameFlag != "" {
				name = config.SanitizeName(nameFlag)
			}
			if name == "" {
				return fmt.Errorf("could not derive a valid container name from %q; pass --name <name>", cwd)
			}

			reg, err := state.Load()
			if err != nil {
				return fmt.Errorf("load state registry: %w", err)
			}
			if err := reg.CheckNameUnique(name, cwd); err != nil {
				return err
			}

			if err := lockfile.CreateEmpty(cwd); err != nil {
				return fmt.Errorf("create %s: %w", lockfile.FileName, err)
			}
			if err := lockfile.EnsureGitignore(cwd, lockfile.FileName, config.EnvFileName); err != nil {
				return fmt.Errorf("update .gitignore: %w", err)
			}
			createdEnv, createdConfig, err := config.WriteStarterFiles(cwd)
			if err != nil {
				return fmt.Errorf("write starter files: %w", err)
			}

			now := time.Now().UTC()
			entry := state.Entry{
				Name:      name,
				Path:      cwd,
				Status:    state.StatusInitialized,
				CreatedAt: now,
				UpdatedAt: now,
			}
			if existing, ok := reg.Get(name); ok && existing.Path == cwd {
				entry.ContainerID = existing.ContainerID
				entry.Image = existing.Image
				entry.Network = existing.Network
				entry.Ports = existing.Ports
				if existing.Status != "" {
					entry.Status = existing.Status
				}
				if !existing.CreatedAt.IsZero() {
					entry.CreatedAt = existing.CreatedAt
				}
			}
			if err := reg.Upsert(entry); err != nil {
				return fmt.Errorf("update state registry: %w", err)
			}
			if err := reg.Save(); err != nil {
				return fmt.Errorf("save state registry: %w", err)
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Initialized dotdev environment %q in %s\n", name, cwd)
			fmt.Fprintf(out, "  Lockfile:   %s\n", lockfile.FileName)
			fmt.Fprintf(out, "  .gitignore: ensured %s and %s\n", lockfile.FileName, config.EnvFileName)
			if createdEnv {
				fmt.Fprintf(out, "  Created:    %s\n", config.EnvFileName)
			} else {
				fmt.Fprintf(out, "  Kept:       %s (already exists)\n", config.EnvFileName)
			}
			if createdConfig {
				fmt.Fprintf(out, "  Created:    %s\n", config.ConfigFileName)
			} else {
				fmt.Fprintf(out, "  Kept:       %s (already exists)\n", config.ConfigFileName)
			}
			fmt.Fprintf(out, "Next step: run `dotdev start`.\n")
			return nil
		},
	}

	cmd.Flags().StringVarP(&nameFlag, "name", "n", "", "Container name (default: directory basename)")
	return cmd
}
