package jsonl

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/rsdenck/rdkrawler/internal/model"
	"github.com/rsdenck/rdkrawler/internal/search"
)

func TestSearchStoreRoundTrip(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	store, err := NewSearch(dir)
	if err != nil {
		t.Fatalf("NewSearch() error: %v", err)
	}

	results := []search.Result{
		{Query: "golang", Provider: "duckduckgo", Rank: 1, URL: "https://example.com/a", Title: "A"},
		{Query: "golang", Provider: "duckduckgo", Rank: 2, URL: "https://example.com/b", Title: "B"},
		{Query: "golang", Provider: "duckduckgo", Rank: 3, URL: "https://example.com/a", Title: "A duplicate"},
		{Query: "golang", Provider: "duckduckgo", Rank: 4, URL: "https://example.com/b?utm_source=x", Title: "B tracking duplicate"},
		{Query: "rust", Provider: "duckduckgo", Rank: 1, URL: "https://example.com/a", Title: "A other query"},
	}
	for _, result := range results {
		if err := store.Save(result); err != nil {
			t.Fatalf("Save(%s) error: %v", result.URL, err)
		}
	}

	count, err := store.Count()
	if err != nil {
		t.Fatalf("Count() error: %v", err)
	}
	if count != 3 {
		t.Fatalf("Count() = %d, want 3 (same query/url deduped)", count)
	}

	filtered, err := store.Query(model.SearchQuery{Query: "golang"})
	if err != nil {
		t.Fatalf("Query() error: %v", err)
	}
	if len(filtered) != 2 {
		t.Fatalf("Query(golang) = %d results, want 2", len(filtered))
	}

	if err := store.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}

	reopened, err := NewSearch(dir)
	if err != nil {
		t.Fatalf("NewSearch() after close error: %v", err)
	}
	defer func() { _ = reopened.Close() }()

	reopenedCount, err := reopened.Count()
	if err != nil {
		t.Fatalf("Count() error: %v", err)
	}
	if reopenedCount != 3 {
		t.Fatalf("Count() after reopen = %d, want 3", reopenedCount)
	}

	byProvider, err := reopened.Query(model.SearchQuery{Provider: "duckduckgo", Limit: 1})
	if err != nil {
		t.Fatalf("Query(provider) error: %v", err)
	}
	if len(byProvider) != 1 || byProvider[0].Title != "A" {
		t.Fatalf("Query(provider, limit) = %+v", byProvider)
	}
}

func TestSearchStoreToleratesCorruptTail(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, searchFileName)
	content := `{"query":"golang","provider":"duckduckgo","url":"https://example.com/a"}` + "\n" + `{"broken":`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	store, err := NewSearch(dir)
	if err != nil {
		t.Fatalf("NewSearch() error: %v", err)
	}
	defer func() { _ = store.Close() }()

	count, err := store.Count()
	if err != nil {
		t.Fatalf("Count() error: %v", err)
	}
	if count != 1 {
		t.Fatalf("Count() = %d, want 1", count)
	}
}

func TestSearchStoreRejectsEmptyURL(t *testing.T) {
	t.Parallel()

	store, err := NewSearch(t.TempDir())
	if err != nil {
		t.Fatalf("NewSearch() error: %v", err)
	}
	defer func() { _ = store.Close() }()

	if err := store.Save(search.Result{Query: "x"}); err == nil {
		t.Fatal("expected an error for an empty url")
	}
}

func TestSearchStoreRejectsEmptyPath(t *testing.T) {
	t.Parallel()

	if _, err := NewSearch("  "); err == nil {
		t.Fatal("expected an error for an empty path")
	}
}

func TestSearchStoreFilePermissions(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	store, err := NewSearch(dir)
	if err != nil {
		t.Fatalf("NewSearch() error: %v", err)
	}
	if err := store.Save(search.Result{Query: "q", Provider: "p", URL: "https://example.com/a"}); err != nil {
		t.Fatalf("Save() error: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}

	info, err := os.Stat(filepath.Join(dir, searchFileName))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if runtime.GOOS != "windows" {
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("file mode = %o, want 600", mode)
		}
	}

	body, err := os.ReadFile(filepath.Join(dir, searchFileName))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Contains(body, []byte(`"provider":"p"`)) {
		t.Errorf("stored line = %q", body)
	}
}
