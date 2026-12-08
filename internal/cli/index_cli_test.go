package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rsdenck/rdkrawler/internal/index"
	"github.com/rsdenck/rdkrawler/internal/model"
)

func writeCrawlJSONL(t *testing.T, path string, records []model.Record) {
	t.Helper()
	var builder strings.Builder
	for _, record := range records {
		line, err := json.Marshal(record)
		if err != nil {
			t.Fatalf("marshal record: %v", err)
		}
		builder.Write(line)
		builder.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(builder.String()), 0o600); err != nil {
		t.Fatalf("write crawl source: %v", err)
	}
}

func runCLI(t *testing.T, a *app, args ...string) (string, error) {
	t.Helper()
	out := &bytes.Buffer{}
	root := newRootCmdWith(a)
	root.SetOut(out)
	root.SetErr(io.Discard)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func indexTestRecords() []model.Record {
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	return []model.Record{
		{
			URL:         "https://example.com/golang",
			StatusCode:  200,
			Title:       "Golang Crawler Guide",
			Description: "How to write a crawler",
			Text:        "Golang concurrency and HTTP clients for crawlers.",
			Lang:        "en",
			FetchedAt:   now,
		},
		{
			URL:        "https://example.com/python",
			StatusCode: 200,
			Title:      "Python Crawler Guide",
			Text:       "Use golang inspired patterns in Python.",
			Lang:       "en",
			FetchedAt:  now,
		},
		{
			URL:   "https://example.com/error",
			Error: "boom",
			Title: "Broken",
			Text:  "golang must not index failed records",
		},
		{
			URL: "https://example.com/empty",
		},
	}
}

func TestIndexAndFindCommands(t *testing.T) {
	dataDir := t.TempDir()
	configPath := writeSearchConfig(t, dataDir, "index:\n  enabled: true\n")
	source := filepath.Join(dataDir, "crawl.jsonl")
	writeCrawlJSONL(t, source, indexTestRecords())

	out, err := runCLI(t, &app{}, "index", "--config", configPath, "--source", source, "--rebuild")
	if err != nil {
		t.Fatalf("index command error: %v", err)
	}
	if !strings.Contains(out, "indexed 2 document(s)") {
		t.Errorf("index output = %q, want 2 indexed documents", out)
	}

	out, err = runCLI(t, &app{}, "find", "golang", "--config", configPath, "--format", "json")
	if err != nil {
		t.Fatalf("find command error: %v", err)
	}
	var hits []index.Hit
	if err := json.Unmarshal([]byte(out), &hits); err != nil {
		t.Fatalf("decode find output: %v\n%s", err, out)
	}
	if len(hits) != 2 {
		t.Fatalf("got %d hits, want 2: %+v", len(hits), hits)
	}
	if hits[0].URL != "https://example.com/golang" {
		t.Errorf("first hit = %q, want the title match", hits[0].URL)
	}
	if hits[0].Rank != 1 || hits[1].Rank != 2 {
		t.Errorf("ranks = %d,%d, want 1,2", hits[0].Rank, hits[1].Rank)
	}
	if !strings.Contains(hits[0].Snippet, "[Golang]") {
		t.Errorf("snippet = %q, want highlighted term", hits[0].Snippet)
	}
	if hits[0].Lang != "en" || hits[0].FetchedAt.IsZero() {
		t.Errorf("hit metadata = %+v", hits[0])
	}

	out, err = runCLI(t, &app{}, "find", "golang", "--config", configPath, "--limit", "1", "--offset", "1", "--format", "json")
	if err != nil {
		t.Fatalf("find(page) error: %v", err)
	}
	var page []index.Hit
	if err := json.Unmarshal([]byte(out), &page); err != nil {
		t.Fatalf("decode paged find: %v", err)
	}
	if len(page) != 1 || page[0].URL != "https://example.com/python" || page[0].Rank != 2 {
		t.Fatalf("paged hits = %+v", page)
	}

	out, err = runCLI(t, &app{}, "find", "concurrency", "--config", configPath)
	if err != nil {
		t.Fatalf("find(table) error: %v", err)
	}
	if !strings.Contains(out, "SCORE") || !strings.Contains(out, "Golang Crawler Guide") {
		t.Errorf("table output = %q", out)
	}

	out, err = runCLI(t, &app{}, "find", "concurrency", "--config", configPath, "--format", "csv")
	if err != nil {
		t.Fatalf("find(csv) error: %v", err)
	}
	if !strings.HasPrefix(out, "rank,score,url,title") {
		t.Errorf("csv output = %q", out)
	}

	if _, err := runCLI(t, &app{}, "find", "   ", "--config", configPath); err == nil {
		t.Error("expected an error for empty search terms")
	}
}

func TestIndexRebuildDropsStaleDocuments(t *testing.T) {
	dataDir := t.TempDir()
	configPath := writeSearchConfig(t, dataDir, "")
	source := filepath.Join(dataDir, "crawl.jsonl")
	writeCrawlJSONL(t, source, indexTestRecords())

	if _, err := runCLI(t, &app{}, "index", "--config", configPath, "--source", source); err != nil {
		t.Fatalf("index command error: %v", err)
	}

	writeCrawlJSONL(t, source, []model.Record{{
		URL:   "https://example.com/only",
		Title: "Only Rust",
		Text:  "rust programming",
	}})
	out, err := runCLI(t, &app{}, "index", "--config", configPath, "--source", source, "--rebuild")
	if err != nil {
		t.Fatalf("index --rebuild error: %v", err)
	}
	if !strings.Contains(out, "(1 total)") {
		t.Errorf("rebuild output = %q, want 1 total document", out)
	}

	out, err = runCLI(t, &app{}, "find", "golang", "--config", configPath, "--format", "json")
	if err != nil {
		t.Fatalf("find after rebuild error: %v", err)
	}
	if strings.TrimSpace(out) != "[]" {
		t.Errorf("find after rebuild = %q, want no hits", out)
	}
}

func TestFindWithoutIndexFails(t *testing.T) {
	dataDir := t.TempDir()
	configPath := writeSearchConfig(t, dataDir, "")

	_, err := runCLI(t, &app{}, "find", "anything", "--config", configPath)
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("error = %v, want a helpful missing-index error", err)
	}
}

func TestCrawlIndexesAutomatically(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><head><title>Indexable Page</title></head><body><p>Full text searchable content about llamas.</p></body></html>`)
	}))
	defer server.Close()

	dataDir := t.TempDir()
	configPath := writeSearchConfig(t, dataDir, "")

	if _, err := runCLI(t, &app{}, "crawl", server.URL, "--config", configPath, "--depth", "0", "--max-pages", "1", "--format", "json"); err != nil {
		t.Fatalf("crawl command error: %v", err)
	}

	out, err := runCLI(t, &app{}, "find", "llamas", "--config", configPath, "--format", "json")
	if err != nil {
		t.Fatalf("find after crawl error: %v", err)
	}
	var hits []index.Hit
	if err := json.Unmarshal([]byte(out), &hits); err != nil {
		t.Fatalf("decode find output: %v\n%s", err, out)
	}
	if len(hits) != 1 {
		t.Fatalf("got %d hits, want 1: %+v", len(hits), hits)
	}
	if strings.TrimSuffix(hits[0].URL, "/") != strings.TrimSuffix(server.URL, "/") || hits[0].Title != "Indexable Page" {
		t.Errorf("hit = %+v", hits[0])
	}
}

func TestCrawlNoIndexSkipsIndexing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><head><title>No Index</title></head><body>content</body></html>`)
	}))
	defer server.Close()

	dataDir := t.TempDir()
	configPath := writeSearchConfig(t, dataDir, "")

	if _, err := runCLI(t, &app{}, "crawl", server.URL, "--config", configPath, "--depth", "0", "--max-pages", "1", "--no-index", "--format", "json"); err != nil {
		t.Fatalf("crawl command error: %v", err)
	}

	if _, err := os.Stat(filepath.Join(dataDir, "index.db")); !os.IsNotExist(err) {
		t.Fatalf("index.db exists after --no-index (err=%v)", err)
	}
}
