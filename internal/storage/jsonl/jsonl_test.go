package jsonl

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rsdenck/rdkrawler/internal/model"
)

func TestStoreRoundTrip(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	store, err := New(dir)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	records := []model.Record{
		{URL: "https://example.com/a", StatusCode: 200, Title: "A"},
		{URL: "https://example.com/b", StatusCode: 200, Title: "B"},
		{URL: "https://example.com/a", StatusCode: 500, Title: "duplicate"},
	}
	for _, record := range records {
		if err := store.Save(record); err != nil {
			t.Fatalf("Save(%s) error: %v", record.URL, err)
		}
	}

	count, err := store.Count()
	if err != nil {
		t.Fatalf("Count() error: %v", err)
	}
	if count != 2 {
		t.Fatalf("Count() = %d, want 2 (duplicates dropped)", count)
	}

	filtered, err := store.Query(model.Query{URLContains: "/b"})
	if err != nil {
		t.Fatalf("Query() error: %v", err)
	}
	if len(filtered) != 1 || filtered[0].Title != "B" {
		t.Fatalf("Query() = %+v, want the /b record", filtered)
	}

	paged, err := store.Query(model.Query{Limit: 1, Offset: 1})
	if err != nil {
		t.Fatalf("Query() error: %v", err)
	}
	if len(paged) != 1 || paged[0].URL != "https://example.com/b" {
		t.Fatalf("Query(offset) = %+v, want the second record", paged)
	}

	if err := store.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}

	reopened, err := New(dir)
	if err != nil {
		t.Fatalf("New() after close error: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	reopenedCount, err := reopened.Count()
	if err != nil {
		t.Fatalf("Count() error: %v", err)
	}
	if reopenedCount != 2 {
		t.Fatalf("Count() after reopen = %d, want 2", reopenedCount)
	}
}

func TestStoreToleratesCorruptTail(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, fileName)
	content := `{"url":"https://example.com/a","status_code":200}` + "\n" + `{"broken":`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	store, err := New(dir)
	if err != nil {
		t.Fatalf("New() error: %v", err)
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

func TestStoreRejectsEmptyURL(t *testing.T) {
	t.Parallel()

	store, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	defer func() { _ = store.Close() }()

	if err := store.Save(model.Record{}); err == nil {
		t.Fatal("expected an error for an empty url")
	}
}

func TestNewRejectsEmptyPath(t *testing.T) {
	t.Parallel()

	if _, err := New("  "); err == nil {
		t.Fatal("expected an error for an empty path")
	}
}
