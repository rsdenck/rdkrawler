package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

// Build information, overridden at link time via -ldflags.
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "rdkrawler %s (commit %s, built %s)\n", Version, Commit, Date)
			return err
		},
	}
}
