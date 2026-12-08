// Package cli wires the rdkrawler command line interface.
package cli

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/rsdenck/rdkrawler/internal/config"
	"github.com/rsdenck/rdkrawler/internal/logging"
	"github.com/rsdenck/rdkrawler/internal/plugin"
	"github.com/rsdenck/rdkrawler/internal/search"
)

// providerFactory builds a search provider by name. It is a field on app so
// tests can inject a stub provider.
type providerFactory func(name string, cfg *config.Config, logger *slog.Logger) (search.Provider, error)

// app carries global flags and lazily loaded configuration between commands.
type app struct {
	configPath string
	logLevel   string
	logFormat  string

	cfg         *config.Config
	logger      *slog.Logger
	newProvider providerFactory

	plugins     *plugin.Manager
	pluginsErr  error
	pluginsOnce sync.Once
}

// Execute runs the CLI and returns the process exit code.
func Execute() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := newRootCmd().ExecuteContext(ctx); err != nil {
		return 1
	}
	return 0
}

func newRootCmd() *cobra.Command {
	return newRootCmdWith(&app{})
}

func newRootCmdWith(a *app) *cobra.Command {
	root := &cobra.Command{
		Use:           "rdkrawler",
		Short:         "RDKrawler - web crawling and search aggregation engine",
		Long:          "RDKrawler crawls websites, extracts content and stores the results.\nCrawl anything. Discover everything.",
		Version:       fmt.Sprintf("%s (commit %s, built %s)", Version, Commit, Date),
		SilenceUsage:  true,
		SilenceErrors: false,
	}

	root.PersistentFlags().StringVar(&a.configPath, "config", "", "path to the configuration file")
	root.PersistentFlags().StringVar(&a.logLevel, "log-level", "", "log level: debug, info, warn, error (overrides config)")
	root.PersistentFlags().StringVar(&a.logFormat, "log-format", "", "log format: text or json (overrides config)")

	root.AddCommand(
		newVersionCmd(),
		a.newConfigCmd(),
		a.newSearchCmd(),
		a.newFindCmd(),
		a.newCrawlCmd(),
		a.newIndexCmd(),
		a.newServeCmd(),
		a.newExportCmd(),
		a.newSidecarCmd(),
		a.newPluginCmd(),
	)
	return root
}

// load returns the effective configuration, reading it once per process.
func (a *app) load() (*config.Config, error) {
	if a.cfg != nil {
		return a.cfg, nil
	}
	cfg, err := config.Load(a.configPath)
	if err != nil {
		return nil, err
	}
	a.cfg = cfg
	return cfg, nil
}

// log returns the configured logger writing to stderr.
func (a *app) log() (*slog.Logger, error) {
	if a.logger != nil {
		return a.logger, nil
	}
	cfg, err := a.load()
	if err != nil {
		return nil, err
	}

	level := a.logLevel
	if level == "" {
		level = cfg.Logging.Level
	}
	format := a.logFormat
	if format == "" {
		format = cfg.Logging.Format
	}

	logger, err := logging.New(level, format, os.Stderr)
	if err != nil {
		return nil, err
	}
	a.logger = logger
	return logger, nil
}
