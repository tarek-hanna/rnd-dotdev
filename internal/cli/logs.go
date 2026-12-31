package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"dotdev/internal/openshell"
)

func newLogsCmd() *cobra.Command {
	var (
		workspaceFlag string
		linesFlag     int
		tailFlag      bool
		sinceFlag     string
		sourceFlag    string
		levelFlag     string
	)
	cmd := &cobra.Command{
		Use:   "logs",
		Short: "View OpenShell gateway and sandbox logs for a workspace",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if linesFlag < 0 {
				return &exitError{code: 2, err: fmt.Errorf("--lines must be >= 0")}
			}
			ws, err := resolveWorkspace(workspaceFlag)
			if err != nil {
				return err
			}
			if _, err := ensureOpenshellBinary(cmd.ErrOrStderr()); err != nil {
				return err
			}
			opts := openshell.LogsOptions{
				Lines:  linesFlag,
				Tail:   tailFlag,
				Since:  sinceFlag,
				Source: sourceFlag,
				Level:  levelFlag,
			}
			return ws.Client.Logs(cmd.Context(), opts, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	cmd.Flags().StringVarP(&workspaceFlag, "workspace", "w", "", "Workspace name")
	cmd.Flags().IntVar(&linesFlag, "lines", 200, "Number of log lines to return")
	cmd.Flags().BoolVar(&tailFlag, "tail", false, "Stream live logs")
	cmd.Flags().StringVar(&sinceFlag, "since", "", "Only show logs from this duration ago (e.g. 5m, 1h, 30s)")
	cmd.Flags().StringVar(&sourceFlag, "source", "all", "Filter by log source: gateway, sandbox, or all")
	cmd.Flags().StringVar(&levelFlag, "level", "", "Minimum log level: error, warn, info, debug, or trace")
	return cmd
}
