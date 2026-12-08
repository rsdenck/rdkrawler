package index

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rsdenck/rdkrawler/internal/model"
)

func openTestIndex(t *testing.T) *SQLiteIndex {
	t.Helper()
	path := filepath.Join(t.TempDir(), "index.db")
	idx, err := Open(path)
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	t.Cleanup(func() {
		if err := idx.Close(); err != nil {
			t.Errorf("Close() error: %v", err)
		}
	})
	sqliteIdx, ok := idx.(*SQLiteIndex)
	if !ok {
		t.Fatalf("Open() returned %T, want *SQLiteIndex", idx)
	}
	return sqliteIdx
}

func testDocs() []Document {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return []Document{
		{
			URL:         "https://example.com/go",
			Title:       "Golang Web Crawler",
			Description: "Build fast crawlers",
			Content:     "golang concurrency http client",
			Lang:        "en",
			StatusCode:  200,
			Depth:       0,
			FetchedAt:   now,
			Fingerprint: "abc",
		},
		{
			URL:         "https://example.com/python",
			Title:       "Python Crawler",
			Description: "Scraping with Python",
			Content:     "python requests scraping golang examples",
			StatusCode:  200,
		},
		{
			URL:     "https://example.com/recipes",
			Title:   "Cooking",
			Content: "bread recipes and ovens",
		},
	}
}

func TestSearchRanksAndSnippets(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	idx := openTestIndex(t)
	if err := idx.AddBatch(ctx, testDocs()); err != nil {
		t.Fatalf("AddBatch() error: %v", err)
	}

	count, err := idx.Count(ctx)
	if err != nil {
		t.Fatalf("Count() error: %v", err)
	}
	if count != 3 {
		t.Fatalf("Count() = %d, want 3", count)
	}

	hits, err := idx.Search(ctx, Query{Terms: "golang"})
	if err != nil {
		t.Fatalf("Search() error: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("got %d hits, want 2: %+v", len(hits), hits)
	}
	if hits[0].URL != "https://example.com/go" {
		t.Errorf("first hit = %q, want the title match first", hits[0].URL)
	}
	if hits[0].Rank != 1 || hits[1].Rank != 2 {
		t.Errorf("ranks = %d,%d, want 1,2", hits[0].Rank, hits[1].Rank)
	}
	scored, err := idx.Search(ctx, Query{Terms: "concurrency"})
	if err != nil {
		t.Fatalf("Search(concurrency) error: %v", err)
	}
	if len(scored) != 1 || scored[0].Score <= 0 {
		t.Fatalf("Search(concurrency) = %+v, want one hit with a positive score", scored)
	}
	if !strings.Contains(hits[0].Snippet, "[golang]") {
		t.Errorf("snippet = %q, want highlighted term", hits[0].Snippet)
	}
	if hits[0].Lang != "en" || hits[0].FetchedAt.IsZero() {
		t.Errorf("metadata = %+v", hits[0])
	}

	limited, err := idx.Search(ctx, Query{Terms: "golang", Limit: 1, Offset: 1})
	if err != nil {
		t.Fatalf("Search(limit) error: %v", err)
	}
	if len(limited) != 1 || limited[0].URL != "https://example.com/python" {
		t.Fatalf("Search(limit, offset) = %+v, want the second hit", limited)
	}
	if limited[0].Rank != 2 {
		t.Errorf("Rank = %d, want 2", limited[0].Rank)
	}
}

func TestSearchUpsertDeleteAndPersist(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "index.db")

	idx, err := Open(path)
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	if err := idx.AddBatch(ctx, testDocs()); err != nil {
		t.Fatalf("AddBatch() error: %v", err)
	}

	// Re-adding the same URL must replace the previous document.
	replacement := Document{URL: "https://example.com/python", Title: "Rust Crawler", Content: "rust async"}
	if err := idx.Add(ctx, replacement); err != nil {
		t.Fatalf("Add(replacement) error: %v", err)
	}
	count, err := idx.Count(ctx)
	if err != nil {
		t.Fatalf("Count() error: %v", err)
	}
	if count != 3 {
		t.Fatalf("Count() after upsert = %d, want 3", count)
	}
	hits, err := idx.Search(ctx, Query{Terms: "golang"})
	if err != nil {
		t.Fatalf("Search() error: %v", err)
	}
	if len(hits) != 1 || hits[0].URL != "https://example.com/go" {
		t.Fatalf("Search(golang) = %+v, want only the Go page", hits)
	}

	if err := idx.Delete(ctx, "https://example.com/go"); err != nil {
		t.Fatalf("Delete() error: %v", err)
	}
	if err := idx.Delete(ctx, "https://example.com/go"); err != nil {
		t.Fatalf("Delete(missing) error: %v", err)
	}
	count, err = idx.Count(ctx)
	if err != nil {
		t.Fatalf("Count() error: %v", err)
	}
	if count != 2 {
		t.Fatalf("Count() after delete = %d, want 2", count)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat index: %v", err)
	}
	if runtime.GOOS != "windows" {
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("index mode = %o, want 600", mode)
		}
	}

	if err := idx.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("Open() after close error: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	reopenedCount, err := reopened.Count(ctx)
	if err != nil {
		t.Fatalf("Count() error: %v", err)
	}
	if reopenedCount != 2 {
		t.Fatalf("Count() after reopen = %d, want 2", reopenedCount)
	}
}

func TestSearchRejectsEmptyAndHandlesOperators(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	idx := openTestIndex(t)
	if err := idx.AddBatch(ctx, testDocs()); err != nil {
		t.Fatalf("AddBatch() error: %v", err)
	}

	if _, err := idx.Search(ctx, Query{Terms: "   "}); !errors.Is(err, ErrEmptyQuery) {
		t.Fatalf("Search(empty) error = %v, want ErrEmptyQuery", err)
	}

	// FTS5 operators must be treated as literal text, never as syntax.
	for _, terms := range []string{`"golang" OR *`, `NEAR(golang`, `-golang`, `!!!`} {
		if _, err := idx.Search(ctx, Query{Terms: terms}); err != nil {
			t.Errorf("Search(%q) error: %v", terms, err)
		}
	}
}

func TestAddBatchValidation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	idx := openTestIndex(t)

	if err := idx.AddBatch(ctx, nil); err != nil {
		t.Errorf("AddBatch(nil) error: %v", err)
	}
	if err := idx.Add(ctx, Document{Title: "no url"}); err == nil {
		t.Error("expected an error for an empty url")
	}
	if err := idx.AddBatch(ctx, []Document{{URL: "https://example.com/a"}, {URL: " "}}); err == nil {
		t.Error("expected an error for a batch with an empty url")
	}
	count, err := idx.Count(ctx)
	if err != nil {
		t.Fatalf("Count() error: %v", err)
	}
	if count != 0 {
		t.Fatalf("Count() = %d, want 0 (invalid batch rolled back)", count)
	}
	if err := idx.Delete(ctx, " "); err == nil {
		t.Error("expected an error for an empty delete url")
	}
}

func TestBuildMatch(t *testing.T) {
	t.Parallel()

	if _, err := buildMatch("  "); !errors.Is(err, ErrEmptyQuery) {
		t.Fatalf("buildMatch(empty) error = %v", err)
	}

	match, err := buildMatch(`golang "web crawler" a"b`)
	if err != nil {
		t.Fatalf("buildMatch() error: %v", err)
	}
	want := `"golang" "web" "crawler" "a""b"`
	if match != want {
		t.Errorf("buildMatch() = %q, want %q", match, want)
	}

	many := strings.TrimSpace(strings.Repeat("term ", maxQueryTerms+10))
	truncated, err := buildMatch(many)
	if err != nil {
		t.Fatalf("buildMatch(many) error: %v", err)
	}
	if got := strings.Count(truncated, `"`); got != maxQueryTerms*2 {
		t.Errorf("quoted terms = %d, want %d", got/2, maxQueryTerms)
	}
}

func TestOpenRejectsEmptyPath(t *testing.T) {
	t.Parallel()

	if _, err := Open("  "); err == nil {
		t.Fatal("expected an error for an empty path")
	}
}

func TestResolvePath(t *testing.T) {
	t.Parallel()

	if got := ResolvePath("/tmp/custom.db", "/tmp/data"); got != "/tmp/custom.db" {
		t.Errorf("ResolvePath(custom) = %q", got)
	}
	if got := ResolvePath("", "/tmp/data"); got != filepath.Join("/tmp/data", "index.db") {
		t.Errorf("ResolvePath(default) = %q", got)
	}
}

func TestDocumentMapping(t *testing.T) {
	t.Parallel()

	record := model.Record{
		URL:         "https://example.com/a",
		Title:       "Title",
		Description: "Desc",
		Text:        "Body",
		Lang:        "pt",
		StatusCode:  200,
		Depth:       2,
		FetchedAt:   time.Now().UTC(),
		Fingerprint: "fp",
	}
	if !Indexable(record) {
		t.Error("Indexable(valid) = false")
	}
	doc := DocumentFromRecord(record)
	if doc.URL != record.URL || doc.Content != record.Text || doc.Lang != record.Lang || doc.Fingerprint != record.Fingerprint {
		t.Errorf("DocumentFromRecord() = %+v", doc)
	}

	if Indexable(model.Record{URL: "https://example.com/a", Error: "boom", Title: "x"}) {
		t.Error("Indexable(error record) = true")
	}
	if Indexable(model.Record{URL: "https://example.com/a"}) {
		t.Error("Indexable(empty record) = true")
	}
}
