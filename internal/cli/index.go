package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/rsdenck/rdkrawler/internal/config"
	"github.com/rsdenck/rdkrawler/internal/index"
	"github.com/rsdenck/rdkrawler/internal/model"
)

type indexFlags struct {
	source  string
	rebuild bool
	batch   int
}

func (a *app) newIndexCmd() *cobra.Command {
	flags := &indexFlags{}

	cmd := &cobra.Command{
		Use:   "index",
		Short: "Build or update the full-text index from stored crawl results",
		Long: "Read crawl records from the JSONL store and upsert them into the\n" +
			"SQLite FTS5 full-text index. Use --rebuild to drop the previous index.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runIndex(cmd, flags)
		},
	}

	cmd.Flags().StringVarP(&flags.source, "source", "s", "", "JSONL source file (defaults to <storage.path>/crawl.jsonl)")
	cmd.Flags().BoolVar(&flags.rebuild, "rebuild", false, "delete the existing index before indexing")
	cmd.Flags().IntVar(&flags.batch, "batch", 100, "documents per index transaction")

	return cmd
}

func (a *app) runIndex(cmd *cobra.Command, flags *indexFlags) error {
	cfg, err := a.load()
	if err != nil {
		return err
	}
	logger, err := a.log()
	if err != nil {
		return err
	}
	if flags.batch <= 0 || flags.batch > 5000 {
		return fmt.Errorf("batch must be between 1 and 5000, got %d", flags.batch)
	}

	source := flags.source
	if source == "" {
		source = defaultStoreFile(cfg.Storage.Path)
	}
	records, err := readJSONL(source)
	if err != nil {
		return err
	}

	indexPath := index.ResolvePath(cfg.Index.Path, cfg.Storage.Path)
	if flags.rebuild {
		if err := removeIndexFiles(indexPath); err != nil {
			return err
		}
	}

	idx, err := index.Open(indexPath)
	if err != nil {
		return err
	}
	defer closeIndex(idx, logger)

	docs := make([]index.Document, 0, len(records))
	for _, record := range records {
		if index.Indexable(record) {
			docs = append(docs, index.DocumentFromRecord(record))
		}
	}

	for start := 0; start < len(docs); start += flags.batch {
		end := start + flags.batch
		if end > len(docs) {
			end = len(docs)
		}
		if err := idx.AddBatch(cmd.Context(), docs[start:end]); err != nil {
			return err
		}
	}

	count, err := idx.Count(cmd.Context())
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(cmd.OutOrStdout(), "indexed %d document(s) into %s (%d total)\n", len(docs), indexPath, count); err != nil {
		return err
	}
	logger.Info("index build finished",
		"source", source,
		"records", len(records),
		"indexed", len(docs),
		"documents", count,
	)
	return nil
}

// openConfiguredIndex opens the full-text index when enabled. A nil index is
// returned when indexing is disabled.
func openConfiguredIndex(cfg *config.Config, logger *slog.Logger) (index.Index, error) {
	if !cfg.Index.Enabled {
		return nil, nil
	}
	idx, err := index.Open(index.ResolvePath(cfg.Index.Path, cfg.Storage.Path))
	if err != nil {
		return nil, err
	}
	logger.Debug("full-text index enabled", "path", idx.Path())
	return idx, nil
}

// indexRecord adds a crawl record to idx, logging (rather than failing the
// crawl) on index errors.
func indexRecord(ctx context.Context, idx index.Index, logger *slog.Logger, record model.Record) {
	if idx == nil || !index.Indexable(record) {
		return
	}
	if err := idx.Add(ctx, index.DocumentFromRecord(record)); err != nil {
		logger.Warn("index record", "url", record.URL, "error", err)
	}
}

func closeIndex(idx index.Index, logger *slog.Logger) {
	if idx == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if count, err := idx.Count(ctx); err == nil {
		logger.Info("index updated", "path", idx.Path(), "documents", count)
	}
	if err := idx.Close(); err != nil {
		logger.Warn("close index", "error", err)
	}
}

// closeIndexReadOnly closes an index opened for queries, without reporting an
// update.
func closeIndexReadOnly(idx index.Index, logger *slog.Logger) {
	if idx == nil {
		return
	}
	if err := idx.Close(); err != nil {
		logger.Warn("close index", "error", err)
	}
}

func removeIndexFiles(path string) error {
	for _, candidate := range []string{path, path + "-wal", path + "-shm", path + "-journal"} {
		if err := os.Remove(candidate); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove index file %s: %w", candidate, err)
		}
	}
	return nil
}
