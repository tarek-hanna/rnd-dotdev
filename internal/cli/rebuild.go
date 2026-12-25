package cli

import "github.com/spf13/cobra"

func newRebuildCmd() *cobra.Command {
	opts := startOptions{rebuild: true}

	cmd := &cobra.Command{
		Use:   "rebuild",
		Short: "Reload config, rebuild image, and recreate the dev container",
		Long: `Validates .dotdev.yml and .env, removes the existing container and its
dotdev-managed resources (whether running or stopped), rebuilds the image,
and starts a fresh container mounted at /workspace. Host files are untouched.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStart(cmd, opts)
		},
	}

	cmd.Flags().StringVarP(&opts.nameFlag, "name", "n", "", "Container name")
	cmd.Flags().StringArrayVarP(&opts.ports, "publish", "p", nil, "Publish a container port to the host (e.g. 3000:3000)")
	cmd.Flags().StringArrayVarP(&opts.volumes, "volume", "v", nil, "Mount an extra volume or bind mount")
	cmd.Flags().StringArrayVarP(&opts.envVars, "env", "e", nil, "Set environment variable (KEY=VAL)")
	cmd.Flags().BoolVar(&opts.verbose, "verbose", false, "Stream full Docker build output")
	return cmd
}
