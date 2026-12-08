package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/rsdenck/rdkrawler/internal/sidecar"
)

const defaultSidecarPort = 8765

func (a *app) newSidecarCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sidecar",
		Short: "Manage the optional Python extraction sidecar",
	}
	cmd.AddCommand(a.newSidecarStartCmd(), a.newSidecarStatusCmd())
	return cmd
}

func (a *app) newSidecarStartCmd() *cobra.Command {
	var (
		host string
		port int
	)

	cmd := &cobra.Command{
		Use:   "start",
		Short: "Run the Python extraction sidecar in the foreground",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.load()
			if err != nil {
				return err
			}
			logger, err := a.log()
			if err != nil {
				return err
			}

			python, err := exec.LookPath("python3")
			if err != nil {
				return errors.New("python3 not found in PATH")
			}
			appPath, err := findSidecarApp()
			if err != nil {
				return err
			}

			if port == 0 {
				port = portFromURL(cfg.Sidecar.URL)
			}

			args := []string{appPath, "--host", host, "--port", strconv.Itoa(port)}
			child := exec.CommandContext(cmd.Context(), python, args...) // #nosec G204 -- python3 and appPath are resolved from trusted local paths.
			child.Stdin = os.Stdin
			child.Stdout = os.Stdout
			child.Stderr = os.Stderr

			logger.Info("starting sidecar", "app", appPath, "host", host, "port", port)
			if err := child.Run(); err != nil {
				if errors.Is(cmd.Context().Err(), context.Canceled) {
					return nil
				}
				return fmt.Errorf("sidecar exited: %w", err)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&host, "host", "127.0.0.1", "bind address for the sidecar")
	cmd.Flags().IntVar(&port, "port", 0, "bind port (defaults to the port in sidecar.url)")

	return cmd
}

func (a *app) newSidecarStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Check whether the sidecar is reachable",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.load()
			if err != nil {
				return err
			}
			logger, err := a.log()
			if err != nil {
				return err
			}

			client := sidecar.New(cfg.Sidecar.URL, true, logger)
			ctx, cancel := context.WithTimeout(cmd.Context(), 3*time.Second)
			defer cancel()

			if err := client.Health(ctx); err != nil {
				return fmt.Errorf("sidecar at %s is not healthy: %w", cfg.Sidecar.URL, err)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "sidecar at %s is healthy\n", cfg.Sidecar.URL)
			return err
		},
	}
}

func portFromURL(raw string) int {
	parsed, err := url.Parse(raw)
	if err != nil {
		return defaultSidecarPort
	}
	if port, err := strconv.Atoi(parsed.Port()); err == nil && port > 0 {
		return port
	}
	return defaultSidecarPort
}

func findSidecarApp() (string, error) {
	if fromEnv := os.Getenv("RDK_SIDECAR_APP"); fromEnv != "" {
		if info, err := os.Stat(fromEnv); err == nil && !info.IsDir() { // #nosec G703 -- explicit user override by design.
			return filepath.Abs(fromEnv)
		}
	}

	candidates := []string{filepath.Join("sidecar", "rdk_sidecar", "app.py")}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "sidecar", "rdk_sidecar", "app.py"),
			filepath.Join(dir, "..", "sidecar", "rdk_sidecar", "app.py"),
		)
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return filepath.Abs(candidate)
		}
	}
	return "", errors.New("sidecar app not found; set RDK_SIDECAR_APP or run from the repository root")
}
