package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/rsdenck/rdkrawler/internal/config"
	"github.com/rsdenck/rdkrawler/internal/crawl"
	"github.com/rsdenck/rdkrawler/internal/fetcher"
	"github.com/rsdenck/rdkrawler/internal/index"
	"github.com/rsdenck/rdkrawler/internal/model"
	"github.com/rsdenck/rdkrawler/internal/search"
	"github.com/rsdenck/rdkrawler/internal/search/duckduckgo"
	"github.com/rsdenck/rdkrawler/internal/storage"
)

type searchFlags struct {
	provider      string
	limit         int
	region        string
	safeSearch    bool
	timeout       time.Duration
	format        string
	output        string
	noStore       bool
	crawlResults  bool
	crawlDepth    int
	crawlMaxPages int
	noIndex       bool
	hybrid        bool
}

func (a *app) newSearchCmd() *cobra.Command {
	flags := &searchFlags{}

	cmd := &cobra.Command{
		Use:   "search <terms>",
		Short: "Run a web search through the configured providers",
		Long: "Search the web through one or more providers, merge and deduplicate\n" +
			"the results, store them and print them. Optionally crawl every result.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runSearch(cmd, args, flags)
		},
	}

	cmd.Flags().StringVarP(&flags.provider, "provider", "p", "", "provider name or comma separated list (defaults to search.providers)")
	cmd.Flags().IntVarP(&flags.limit, "limit", "n", 0, "maximum number of results (overrides search.max_results)")
	cmd.Flags().StringVar(&flags.region, "region", "", "provider region hint, e.g. br-pt (overrides search.region)")
	cmd.Flags().BoolVar(&flags.safeSearch, "safe-search", true, "enable safe search (overrides search.safe_search)")
	cmd.Flags().DurationVar(&flags.timeout, "timeout", 0, "per-request timeout (overrides search.timeout)")
	cmd.Flags().StringVar(&flags.format, "format", "table", "output format: table, jsonl, json")
	cmd.Flags().StringVarP(&flags.output, "output", "o", "", "write results to this file instead of stdout")
	cmd.Flags().BoolVar(&flags.noStore, "no-store", false, "do not persist results in the search store")
	cmd.Flags().BoolVar(&flags.crawlResults, "crawl", false, "crawl every result URL after searching")
	cmd.Flags().IntVar(&flags.crawlDepth, "crawl-depth", -1, "crawl depth for --crawl (overrides crawl.max_depth)")
	cmd.Flags().IntVar(&flags.crawlMaxPages, "crawl-max-pages", 0, "page budget for --crawl (overrides crawl.max_pages)")
	cmd.Flags().BoolVar(&flags.noIndex, "no-index", false, "do not update the full-text index during --crawl")
	cmd.Flags().BoolVar(&flags.hybrid, "hybrid", false, "merge local full-text index hits with web results (boosts local)")

	return cmd
}

func (a *app) runSearch(cmd *cobra.Command, args []string, flags *searchFlags) error {
	cfg, err := a.load()
	if err != nil {
		return err
	}
	logger, err := a.log()
	if err != nil {
		return err
	}
	if err := validateFormat(flags.format, "table", "jsonl", "json"); err != nil {
		return err
	}

	terms := strings.TrimSpace(strings.Join(args, " "))
	if terms == "" {
		return errors.New("search terms must not be empty")
	}

	limit := cfg.Search.MaxResults
	if flags.limit > 0 {
		limit = flags.limit
	}
	region := cfg.Search.Region
	if flags.region != "" {
		region = flags.region
	}
	timeout := cfg.Search.Timeout.Duration
	if flags.timeout > 0 {
		timeout = flags.timeout
	}
	safeSearch := cfg.Search.SafeSearch
	if cmd.Flags().Changed("safe-search") {
		safeSearch = flags.safeSearch
	}

	names := cfg.Search.Providers
	if flags.provider != "" && !strings.EqualFold(flags.provider, "all") {
		names = splitProviderList(flags.provider)
	}
	if len(names) == 0 {
		return errors.New("no search providers configured")
	}

	factory := a.newProvider
	if factory == nil {
		factory = defaultProvider
	}
	factory = a.providerFactoryWithPlugins(cmd.Context(), factory)

	// Apply flag overrides that affect provider construction without mutating
	// the cached configuration.
	effective := *cfg
	effective.Search.Timeout = config.Duration{Duration: timeout}

	// Providers share the requested result budget; after merging and dedupe the
	// combined list is truncated back to limit.
	query := search.Query{Terms: terms, Limit: limit, Region: region, SafeSearch: safeSearch}

	var combined []search.Result
	blockedProviders := 0
	for _, name := range names {
		provider, providerErr := factory(name, &effective, logger)
		if providerErr != nil {
			return providerErr
		}
		started := time.Now()
		results, searchErr := provider.Search(cmd.Context(), query)
		if searchErr != nil {
			if errors.Is(searchErr, search.ErrBlocked) {
				blockedProviders++
				logger.Warn("search provider blocked the request", "provider", provider.Name(), "error", searchErr)
				continue
			}
			if errors.Is(searchErr, context.Canceled) {
				return nil
			}
			return fmt.Errorf("%s: %w", provider.Name(), searchErr)
		}
		logger.Info("search provider finished",
			"provider", provider.Name(),
			"results", len(results),
			"elapsed", time.Since(started).Round(time.Millisecond).String(),
		)
		combined = append(combined, results...)
	}

	if len(combined) == 0 && blockedProviders > 0 && blockedProviders == len(names) {
		return fmt.Errorf("%w: all %d configured provider(s) refused the request; wait and retry or configure another provider", search.ErrBlocked, blockedProviders)
	}

	combined = search.Dedupe(combined)
	if flags.hybrid {
		if local := a.hybridLocalResults(cmd, cfg, logger, terms, limit); len(local) > 0 {
			combined = search.HybridRank(local, combined)
		}
	}
	if len(combined) > limit {
		combined = combined[:limit]
	}
	search.Renumber(combined)

	if !flags.noStore {
		if storeErr := a.storeSearchResults(cfg, logger, combined); storeErr != nil {
			return storeErr
		}
	}

	if len(combined) == 0 {
		logger.Warn("no search results", "query", terms)
	}

	if err := writeSearchResults(cmd.OutOrStdout(), flags.output, flags.format, combined); err != nil {
		return err
	}
	if flags.output != "" {
		logger.Info("results written", "file", flags.output)
	}

	if flags.crawlResults && len(combined) > 0 {
		if err := a.crawlSearchResults(cmd, cfg, logger, combined, flags); err != nil {
			return err
		}
	}

	return nil
}

// hybridLocalResults returns local full-text index hits converted to search
// results, or nil when the index is disabled/unavailable. Used by --hybrid.
func (a *app) hybridLocalResults(cmd *cobra.Command, cfg *config.Config, logger *slog.Logger, terms string, limit int) []search.Result {
	idx, err := openConfiguredIndex(cfg, logger)
	if err != nil {
		logger.Warn("hybrid: open index", "error", err)
		return nil
	}
	if idx == nil {
		return nil
	}
	defer closeIndex(idx, logger)

	hits, err := idx.Search(cmd.Context(), index.Query{Terms: terms, Limit: limit})
	if err != nil {
		logger.Warn("hybrid: local search", "error", err)
		return nil
	}
	out := make([]search.Result, 0, len(hits))
	for _, hit := range hits {
		out = append(out, search.Result{
			Provider:  "local",
			Query:     terms,
			Rank:      hit.Rank,
			Title:     hit.Title,
			URL:       hit.URL,
			Snippet:   hit.Snippet,
			FetchedAt: hit.FetchedAt,
		})
	}
	return out
}

func (a *app) storeSearchResults(cfg *config.Config, logger *slog.Logger, results []search.Result) error {
	store, err := storage.NewSearch(cfg.Storage.Type, cfg.Storage.Path)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := store.Close(); closeErr != nil {
			logger.Warn("close search store", "error", closeErr)
		}
	}()

	for _, result := range results {
		if saveErr := store.Save(result); saveErr != nil {
			logger.Warn("store search result", "url", result.URL, "error", saveErr)
		}
	}
	if count, countErr := store.Count(); countErr == nil {
		logger.Info("search results stored", "path", cfg.Storage.Path, "records", count)
	}
	return nil
}

func (a *app) crawlSearchResults(cmd *cobra.Command, cfg *config.Config, logger *slog.Logger, results []search.Result, flags *searchFlags) error {
	crawlCfg := cfg.Crawl
	if flags.crawlDepth >= 0 {
		crawlCfg.MaxDepth = flags.crawlDepth
	}
	if flags.crawlMaxPages > 0 {
		crawlCfg.MaxPages = flags.crawlMaxPages
	}

	seeds := make([]string, 0, len(results))
	for _, result := range results {
		seeds = append(seeds, result.URL)
	}

	store, err := storage.New(cfg.Storage.Type, cfg.Storage.Path)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := store.Close(); closeErr != nil {
			logger.Warn("close store", "error", closeErr)
		}
	}()

	var indexer index.Index
	if !flags.noIndex {
		indexer, err = openConfiguredIndex(cfg, logger)
		if err != nil {
			return err
		}
		defer closeIndex(indexer, logger)
	}

	httpClient := fetcher.New(fetcher.Config{
		UserAgent:       crawlCfg.UserAgent,
		Timeout:         crawlCfg.Timeout.Duration,
		MaxBodyBytes:    crawlCfg.MaxBodyBytes,
		RateLimitRPS:    crawlCfg.RateLimitRPS,
		Burst:           crawlCfg.Burst,
		Retries:         crawlCfg.Retries,
		RetryBackoff:    crawlCfg.RetryBackoff.Duration,
		ObeyRobots:      crawlCfg.ObeyRobots,
		AllowPrivateIPs: crawlCfg.AllowPrivateIPs,
		Logger:          logger,
	})

	crawler := crawl.New(httpClient, crawl.Config{
		MaxDepth:          crawlCfg.MaxDepth,
		MaxPages:          crawlCfg.MaxPages,
		Concurrency:       crawlCfg.Concurrency,
		IncludeSubdomains: crawlCfg.IncludeSubdomains,
		Logger:            logger,
		Enricher:          a.composeEnricher(cmd.Context(), cfg, logger),
		OnRecord: func(record model.Record) {
			if saveErr := store.Save(record); saveErr != nil {
				logger.Warn("store record", "url", record.URL, "error", saveErr)
			}
			indexRecord(cmd.Context(), indexer, logger, record)
		},
		OnError: func(url string, crawlErr error) {
			if errors.Is(crawlErr, fetcher.ErrRobotsDisallowed) {
				logger.Info("robots.txt disallowed", "url", url)
				return
			}
			logger.Warn("crawl error", "url", url, "error", crawlErr)
		},
	})

	started := time.Now()
	records, runErr := crawler.Run(cmd.Context(), seeds)
	if runErr != nil && !errors.Is(runErr, context.Canceled) {
		return runErr
	}
	if errors.Is(runErr, context.Canceled) {
		logger.Info("search crawl interrupted, partial results kept")
	}

	logger.Info("search crawl finished",
		"seeds", len(seeds),
		"pages", len(records),
		"elapsed", time.Since(started).Round(time.Millisecond).String(),
	)
	return nil
}

func defaultProvider(name string, cfg *config.Config, logger *slog.Logger) (search.Provider, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "duckduckgo", "ddg":
		userAgent := cfg.Search.UserAgent
		if userAgent == "" {
			userAgent = cfg.Crawl.UserAgent
		}
		return duckduckgo.New(duckduckgo.Config{
			Timeout:      cfg.Search.Timeout.Duration,
			UserAgent:    userAgent,
			Retries:      cfg.Search.Retries,
			RateLimitRPS: cfg.Search.RateLimitRPS,
			Logger:       logger,
		}), nil
	default:
		return nil, fmt.Errorf("unsupported search provider %q (supported: duckduckgo)", name)
	}
}

func splitProviderList(value string) []string {
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
