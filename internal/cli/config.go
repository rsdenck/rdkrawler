package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/rsdenck/rdkrawler/internal/config"
)

func (a *app) newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect and create configuration files",
	}

	var (
		initPath  string
		initForce bool
	)

	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Write a default configuration file",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			target := initPath
			if target == "" {
				resolved, err := config.ResolvePath(a.configPath)
				if err != nil {
					return err
				}
				target = resolved
			}
			if err := config.WriteDefault(target, initForce); err != nil {
				return err
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "wrote default configuration to %s\n", target)
			return err
		},
	}
	initCmd.Flags().StringVar(&initPath, "path", "", "destination path (defaults to the resolved config path)")
	initCmd.Flags().BoolVar(&initForce, "force", false, "overwrite an existing file")

	showCmd := &cobra.Command{
		Use:   "show",
		Short: "Print the effective configuration",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.load()
			if err != nil {
				return err
			}
			out, err := yaml.Marshal(cfg.Redacted())
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(out)
			return err
		},
	}

	pathCmd := &cobra.Command{
		Use:   "path",
		Short: "Print the configuration file path in use",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved, err := config.ResolvePath(a.configPath)
			if err != nil {
				return err
			}
			if _, err := os.Stat(resolved); err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "note: %s does not exist yet (run 'rdkrawler config init')\n", resolved)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), resolved)
			return err
		},
	}

	cmd.AddCommand(initCmd, showCmd, pathCmd)
	return cmd
}
