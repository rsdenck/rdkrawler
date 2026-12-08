package cli

import (
	"context"
	"errors"
	"time"

	"github.com/spf13/cobra"

	"github.com/rsdenck/rdkrawler/internal/config"
	"github.com/rsdenck/rdkrawler/internal/crawl"
	"github.com/rsdenck/rdkrawler/internal/fetcher"
	"github.com/rsdenck/rdkrawler/internal/index"
	"github.com/rsdenck/rdkrawler/internal/model"
	"github.com/rsdenck/rdkrawler/internal/sidecar"
	"github.com/rsdenck/rdkrawler/internal/storage"
)

type crawlFlags struct {
	depth             int
	maxPages          int
	concurrency       int
	timeout           time.Duration
	includeSubdomains bool
	noRobots          bool
	noStore           bool
	noIndex           bool
	output            string
	format            string
}

func (a *app) newCrawlCmd() *cobra.Command {
	flags := &crawlFlags{}

	cmd := &cobra.Command{
		Use:   "crawl <url> [url...]",
		Short: "Crawl URLs and store extracted records",
		Long: "Crawl one or more seed URLs breadth-first, respecting robots.txt,\n" +
			"rate limits and the configured depth/page limits. Results are written\n" +
			"to the JSONL store and printed to stdout.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runCrawl(cmd, args, flags)
		},
	}

	cmd.Flags().IntVar(&flags.depth, "depth", -1, "maximum crawl depth (overrides config)")
	cmd.Flags().IntVar(&flags.maxPages, "max-pages", 0, "maximum number of pages to fetch (overrides config)")
	cmd.Flags().IntVar(&flags.concurrency, "concurrency", 0, "number of concurrent workers (overrides config)")
	cmd.Flags().DurationVar(&flags.timeout, "timeout", 0, "per-request timeout (overrides config)")
	cmd.Flags().BoolVar(&flags.includeSubdomains, "include-subdomains", false, "allow the whole registrable domain, including subdomains")
	cmd.Flags().BoolVar(&flags.noRobots, "no-robots", false, "ignore robots.txt (not recommended)")
	cmd.Flags().BoolVar(&flags.noStore, "no-store", false, "do not persist results in the JSONL store")
	cmd.Flags().BoolVar(&flags.noIndex, "no-index", false, "do not update the full-text index")
	cmd.Flags().StringVarP(&flags.output, "output", "o", "", "write results to this file instead of stdout")
	cmd.Flags().StringVar(&flags.format, "format", "jsonl", "output format: jsonl, json, table")

	return cmd
}

func (a *app) runCrawl(cmd *cobra.Command, args []string, flags *crawlFlags) error {
	cfg, err := a.load()
	if err != nil {
		return err
	}
	logger, err := a.log()
	if err != nil {
		return err
	}
	if err := validateFormat(flags.format, "jsonl", "json", "table"); err != nil {
		return err
	}

	crawlCfg := cfg.Crawl
	if flags.depth >= 0 {
		crawlCfg.MaxDepth = flags.depth
	}
	if flags.maxPages > 0 {
		crawlCfg.MaxPages = flags.maxPages
	}
	if flags.concurrency > 0 {
		crawlCfg.Concurrency = flags.concurrency
	}
	if flags.timeout > 0 {
		crawlCfg.Timeout = config.Duration{Duration: flags.timeout}
	}
	if flags.noRobots {
		crawlCfg.ObeyRobots = false
	}

	var store storage.Storage
	if !flags.noStore {
		store, err = storage.New(cfg.Storage.Type, cfg.Storage.Path)
		if err != nil {
			return err
		}
		defer func() {
			if closeErr := store.Close(); closeErr != nil {
				logger.Warn("close store", "error", closeErr)
			}
		}()
	}

	var idx index.Index
	if !flags.noIndex {
		idx, err = openConfiguredIndex(cfg, logger)
		if err != nil {
			return err
		}
		defer closeIndex(idx, logger)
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

	enricher := sidecar.New(cfg.Sidecar.URL, cfg.Sidecar.Enabled, logger)
	if cfg.Sidecar.Enabled {
		logger.Debug("sidecar enrichment enabled", "url", cfg.Sidecar.URL)
	}

	crawler := crawl.New(httpClient, crawl.Config{
		MaxDepth:          crawlCfg.MaxDepth,
		MaxPages:          crawlCfg.MaxPages,
		Concurrency:       crawlCfg.Concurrency,
		IncludeSubdomains: flags.includeSubdomains || crawlCfg.IncludeSubdomains,
		Logger:            logger,
		Enricher:          enricher,
		OnRecord: func(record model.Record) {
			if store != nil {
				if saveErr := store.Save(record); saveErr != nil {
					logger.Warn("store record", "url", record.URL, "error", saveErr)
				}
			}
			indexRecord(cmd.Context(), idx, logger, record)
		},
		OnError: func(url string, fetchErr error) {
			if errors.Is(fetchErr, fetcher.ErrRobotsDisallowed) {
				logger.Info("robots.txt disallowed", "url", url)
				return
			}
			logger.Warn("crawl error", "url", url, "error", fetchErr)
		},
	})

	logger.Debug("starting crawl",
		"seeds", args,
		"max_depth", crawlCfg.MaxDepth,
		"max_pages", crawlCfg.MaxPages,
		"concurrency", crawlCfg.Concurrency,
		"robots", crawlCfg.ObeyRobots,
		"rate_limit_rps", crawlCfg.RateLimitRPS,
	)

	started := time.Now()
	records, runErr := crawler.Run(cmd.Context(), args)
	if runErr != nil && !errors.Is(runErr, context.Canceled) {
		return runErr
	}
	if errors.Is(runErr, context.Canceled) {
		logger.Info("crawl interrupted, partial results kept")
	}

	if writeErr := writeRecords(cmd.OutOrStdout(), flags.output, flags.format, records); writeErr != nil {
		return writeErr
	}

	failed := 0
	for _, record := range records {
		if record.Error != "" {
			failed++
		}
	}

	logger.Info("crawl finished",
		"pages", len(records),
		"failed", failed,
		"elapsed", time.Since(started).Round(time.Millisecond).String(),
	)
	if store != nil {
		if count, countErr := store.Count(); countErr == nil {
			logger.Info("results stored", "path", cfg.Storage.Path, "records", count)
		}
	}
	if flags.output != "" {
		logger.Info("results written", "file", flags.output)
	}

	return nil
}
