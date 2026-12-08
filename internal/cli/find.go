package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/rsdenck/rdkrawler/internal/index"
)

type findFlags struct {
	limit  int
	offset int
	format string
	output string
}

func (a *app) newFindCmd() *cobra.Command {
	flags := &findFlags{}

	cmd := &cobra.Command{
		Use:   "find <terms>",
		Short: "Full-text search over the local index",
		Long: "Query the SQLite FTS5 index with BM25 ranking. Every term must match\n" +
			"a document. Build the index with 'rdkrawler crawl' or 'rdkrawler index'.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runFind(cmd, args, flags)
		},
	}

	cmd.Flags().IntVarP(&flags.limit, "limit", "n", 0, "maximum number of hits (default 10)")
	cmd.Flags().IntVar(&flags.offset, "offset", 0, "skip the first N hits")
	cmd.Flags().StringVar(&flags.format, "format", "table", "output format: table, jsonl, json, csv")
	cmd.Flags().StringVarP(&flags.output, "output", "o", "", "write results to this file instead of stdout")

	return cmd
}

func (a *app) runFind(cmd *cobra.Command, args []string, flags *findFlags) error {
	cfg, err := a.load()
	if err != nil {
		return err
	}
	logger, err := a.log()
	if err != nil {
		return err
	}
	if err := validateFormat(flags.format, "table", "jsonl", "json", "csv"); err != nil {
		return err
	}
	if flags.limit < 0 {
		return fmt.Errorf("limit must be >= 0, got %d", flags.limit)
	}
	if flags.offset < 0 {
		return fmt.Errorf("offset must be >= 0, got %d", flags.offset)
	}

	path := index.ResolvePath(cfg.Index.Path, cfg.Storage.Path)
	if _, statErr := os.Stat(path); statErr != nil {
		if os.IsNotExist(statErr) {
			return fmt.Errorf("index %s does not exist; run 'rdkrawler crawl' or 'rdkrawler index' first", path)
		}
		return fmt.Errorf("stat index %s: %w", path, statErr)
	}

	idx, err := index.Open(path)
	if err != nil {
		return err
	}
	defer closeIndexReadOnly(idx, logger)

	terms := strings.TrimSpace(strings.Join(args, " "))
	hits, err := idx.Search(cmd.Context(), index.Query{
		Terms:  terms,
		Limit:  flags.limit,
		Offset: flags.offset,
	})
	if err != nil {
		return err
	}

	if err := writeFindResults(cmd.OutOrStdout(), flags.output, flags.format, hits); err != nil {
		return err
	}
	logger.Debug("find finished", "query", terms, "hits", len(hits), "index", path)
	if len(hits) == 0 {
		logger.Info("no indexed results", "query", terms)
	}
	if flags.output != "" {
		logger.Info("results written", "file", flags.output)
	}
	return nil
}
