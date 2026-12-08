package cli

import (
	"context"
	"fmt"
	"log/slog"
	"sort"

	"github.com/spf13/cobra"

	"github.com/rsdenck/rdkrawler/internal/config"
	"github.com/rsdenck/rdkrawler/internal/crawl"
	"github.com/rsdenck/rdkrawler/internal/plugin"
	"github.com/rsdenck/rdkrawler/internal/search"
	"github.com/rsdenck/rdkrawler/internal/sidecar"
)

// pluginManager lazily loads configured plugins once per process. Load
// failures for individual plugins are logged and skipped so a single broken
// plugin does not take down the whole command.
func (a *app) pluginManager(ctx context.Context) (*plugin.Manager, error) {
	a.pluginsOnce.Do(func() {
		cfg, err := a.load()
		if err != nil {
			a.pluginsErr = err
			return
		}
		logger, err := a.log()
		if err != nil {
			a.pluginsErr = err
			return
		}
		manager := plugin.New(logger)
		for _, spec := range cfg.Plugins {
			loadErr := manager.Load(ctx, plugin.Spec{
				Name:    spec.Name,
				Command: spec.Command,
				Args:    spec.Args,
				Kind:    spec.Kind,
				Env:     spec.Env,
			})
			if loadErr != nil {
				logger.Warn("failed to load plugin", "plugin", spec.Name, "error", loadErr)
			}
		}
		a.plugins = manager
	})
	return a.plugins, a.pluginsErr
}

// providerFactoryWithPlugins wraps base so plugin-provided search providers
// are resolved by name before falling back to the built-in factory.
func (a *app) providerFactoryWithPlugins(ctx context.Context, base providerFactory) providerFactory {
	manager, err := a.pluginManager(ctx)
	if err != nil || manager == nil {
		return base
	}
	pluginProviders := manager.Providers()
	if len(pluginProviders) == 0 {
		return base
	}
	return func(name string, cfg *config.Config, logger *slog.Logger) (search.Provider, error) {
		if p, ok := pluginProviders[name]; ok {
			return p, nil
		}
		return base(name, cfg, logger)
	}
}

// composeEnricher builds the crawl enricher from the sidecar client plus any
// extractor plugins. The sidecar takes precedence when enabled.
func (a *app) composeEnricher(ctx context.Context, cfg *config.Config, logger *slog.Logger) crawl.Enricher {
	sc := sidecar.New(cfg.Sidecar.URL, cfg.Sidecar.Enabled, logger)
	manager, err := a.pluginManager(ctx)
	if err != nil || manager == nil {
		return sc
	}
	if len(manager.Extractors()) == 0 {
		return sc
	}
	return plugin.NewChainEnricher(sc, manager.Enricher())
}

func (a *app) newPluginCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "plugin",
		Short: "Inspect configured plugins",
	}

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List loaded provider and extractor plugins",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			manager, err := a.pluginManager(cmd.Context())
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()

			providers := manager.Providers()
			names := make([]string, 0, len(providers))
			for name := range providers {
				names = append(names, name)
			}
			sort.Strings(names)

			if _, err := fmt.Fprintln(out, "provider plugins:"); err != nil {
				return err
			}
			for _, name := range names {
				if _, err := fmt.Fprintf(out, "  %s\n", name); err != nil {
					return err
				}
			}
			_, err = fmt.Fprintf(out, "extractor plugins: %d\n", len(manager.Extractors()))
			return err
		},
	}
	cmd.AddCommand(listCmd)
	return cmd
}
