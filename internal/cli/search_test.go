package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rsdenck/rdkrawler/internal/config"
	"github.com/rsdenck/rdkrawler/internal/index"
	"github.com/rsdenck/rdkrawler/internal/search"
)

type stubProvider struct {
	name    string
	results []search.Result
	err     error
	seen    []search.Query
}

func (s *stubProvider) Name() string { return s.name }

func (s *stubProvider) Search(_ context.Context, query search.Query) ([]search.Result, error) {
	s.seen = append(s.seen, query)
	return s.results, s.err
}

func newTestApp(t *testing.T, provider search.Provider) (*app, *bytes.Buffer) {
	t.Helper()
	a := &app{
		newProvider: func(_ string, _ *config.Config, _ *slog.Logger) (search.Provider, error) {
			return provider, nil
		},
	}
	return a, &bytes.Buffer{}
}

func writeSearchConfig(t *testing.T, dataDir, extra string) string {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	body := fmt.Sprintf(`crawl:
  allow_private_ips: true
  obey_robots: false
  rate_limit_rps: 1000
  burst: 100
storage:
  type: jsonl
  path: %s
logging:
  level: error
  format: text
%s`, dataDir, extra)
	if err := os.WriteFile(configPath, []byte(body), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return configPath
}

func stubResults() []search.Result {
	now := time.Now().UTC()
	return []search.Result{
		{Provider: "stub", Query: "golang testing", Rank: 1, Title: "A", URL: "https://example.com/a?utm_source=x", FetchedAt: now},
		{Provider: "stub", Query: "golang testing", Rank: 2, Title: "B", URL: "https://example.com/b", FetchedAt: now},
		{Provider: "stub", Query: "golang testing", Rank: 3, Title: "A dup", URL: "https://example.com/a", FetchedAt: now},
	}
}

func TestSearchCommandEndToEnd(t *testing.T) {
	dataDir := t.TempDir()
	configPath := writeSearchConfig(t, dataDir, "")

	provider := &stubProvider{name: "stub", results: stubResults()}
	a, out := newTestApp(t, provider)
	root := newRootCmdWith(a)
	root.SetOut(out)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"search", "golang", "testing", "--config", configPath, "--format", "json"})

	if err := root.Execute(); err != nil {
		t.Fatalf("search command error: %v", err)
	}

	var results []search.Result
	if err := json.Unmarshal(out.Bytes(), &results); err != nil {
		t.Fatalf("decode output: %v\n%s", err, out.String())
	}
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2: %+v", len(results), results)
	}
	if results[0].Rank != 1 || results[1].Rank != 2 {
		t.Errorf("ranks = %d,%d, want 1,2", results[0].Rank, results[1].Rank)
	}
	if results[0].Title != "A" {
		t.Errorf("results[0].Title = %q, want A (first occurrence kept)", results[0].Title)
	}

	storePath := filepath.Join(dataDir, "search.jsonl")
	stored, err := readSearchJSONL(storePath)
	if err != nil {
		t.Fatalf("read search store: %v", err)
	}
	if len(stored) != 2 {
		t.Fatalf("stored %d results, want 2", len(stored))
	}

	if len(provider.seen) != 1 {
		t.Fatalf("provider called %d times, want 1", len(provider.seen))
	}
	if got := provider.seen[0]; got.Terms != "golang testing" || got.Limit != 10 || !got.SafeSearch {
		t.Errorf("query = %+v, want terms with default limit and safe search", got)
	}

	// Re-running the same query must not duplicate stored results.
	a2, _ := newTestApp(t, &stubProvider{name: "stub", results: stubResults()})
	root2 := newRootCmdWith(a2)
	root2.SetOut(io.Discard)
	root2.SetErr(io.Discard)
	root2.SetArgs([]string{"search", "golang", "testing", "--config", configPath, "--format", "json"})
	if err := root2.Execute(); err != nil {
		t.Fatalf("second search command error: %v", err)
	}
	reloaded, err := readSearchJSONL(storePath)
	if err != nil {
		t.Fatalf("reload search store: %v", err)
	}
	if len(reloaded) != 2 {
		t.Fatalf("stored %d results after rerun, want 2", len(reloaded))
	}
}

func TestSearchCommandMergesProviders(t *testing.T) {
	dataDir := t.TempDir()
	configPath := writeSearchConfig(t, dataDir, `search:
  providers: [one, two]
  max_results: 10
`)

	providerByURL := map[string][]search.Result{
		"one": {
			{Provider: "one", Query: "q", Rank: 1, Title: "A", URL: "https://example.com/a", FetchedAt: time.Now().UTC()},
			{Provider: "one", Query: "q", Rank: 2, Title: "B", URL: "https://example.com/b", FetchedAt: time.Now().UTC()},
		},
		"two": {
			{Provider: "two", Query: "q", Rank: 1, Title: "B duplicate", URL: "https://example.com/b", FetchedAt: time.Now().UTC()},
			{Provider: "two", Query: "q", Rank: 2, Title: "C", URL: "https://example.com/c", FetchedAt: time.Now().UTC()},
		},
	}
	a := &app{
		newProvider: func(name string, _ *config.Config, _ *slog.Logger) (search.Provider, error) {
			return &stubProvider{name: name, results: providerByURL[name]}, nil
		},
	}
	out := &bytes.Buffer{}
	root := newRootCmdWith(a)
	root.SetOut(out)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"search", "q", "--config", configPath, "--format", "json", "--no-store"})

	if err := root.Execute(); err != nil {
		t.Fatalf("search command error: %v", err)
	}

	var results []search.Result
	if err := json.Unmarshal(out.Bytes(), &results); err != nil {
		t.Fatalf("decode output: %v\n%s", err, out.String())
	}
	if len(results) != 3 {
		t.Fatalf("got %d results, want 3 after cross-provider dedupe: %+v", len(results), results)
	}
	if results[0].Title != "A" || results[1].Title != "B" || results[2].Title != "C" {
		t.Errorf("titles = %q,%q,%q, want A,B,C", results[0].Title, results[1].Title, results[2].Title)
	}
	for i, result := range results {
		if result.Rank != i+1 {
			t.Errorf("results[%d].Rank = %d, want %d", i, result.Rank, i+1)
		}
	}
}

func TestSearchCommandNoStore(t *testing.T) {
	dataDir := t.TempDir()
	configPath := writeSearchConfig(t, dataDir, "")

	provider := &stubProvider{name: "stub", results: stubResults()}
	a, out := newTestApp(t, provider)
	root := newRootCmdWith(a)
	root.SetOut(out)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"search", "golang", "--config", configPath, "--no-store"})

	if err := root.Execute(); err != nil {
		t.Fatalf("search command error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "search.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("search store exists after --no-store (err=%v)", err)
	}
}

func TestSearchCommandHandlesProviderErrors(t *testing.T) {
	dataDir := t.TempDir()
	configPath := writeSearchConfig(t, dataDir, "")

	a, out := newTestApp(t, &stubProvider{name: "stub", err: search.ErrBlocked})
	root := newRootCmdWith(a)
	root.SetOut(out)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"search", "golang", "--config", configPath, "--format", "json", "--no-store"})

	err := root.Execute()
	if !errors.Is(err, search.ErrBlocked) {
		t.Fatalf("error = %v, want search.ErrBlocked", err)
	}
	if strings.TrimSpace(out.String()) != "" {
		t.Errorf("output = %q, want no output when every provider is blocked", out.String())
	}
}

func TestSearchCommandCrawlsResults(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><head><title>Search Seed</title></head><body>hello</body></html>`)
	}))
	defer server.Close()

	dataDir := t.TempDir()
	configPath := writeSearchConfig(t, dataDir, "")

	provider := &stubProvider{name: "stub", results: []search.Result{
		{Provider: "stub", Query: "seed", Rank: 1, Title: "Seed", URL: server.URL, FetchedAt: time.Now().UTC()},
	}}
	a, out := newTestApp(t, provider)
	root := newRootCmdWith(a)
	root.SetOut(out)
	root.SetErr(io.Discard)
	root.SetArgs([]string{
		"search", "seed",
		"--config", configPath,
		"--no-store",
		"--crawl",
		"--crawl-depth", "0",
		"--crawl-max-pages", "1",
	})

	if err := root.Execute(); err != nil {
		t.Fatalf("search --crawl error: %v", err)
	}

	records, err := readJSONL(filepath.Join(dataDir, "crawl.jsonl"))
	if err != nil {
		t.Fatalf("read crawl store: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("got %d crawl records, want 1", len(records))
	}
	if records[0].Title != "Search Seed" {
		t.Errorf("Title = %q, want Search Seed", records[0].Title)
	}

	findOut, err := runCLI(t, &app{}, "find", "hello", "--config", configPath, "--format", "json")
	if err != nil {
		t.Fatalf("find after search --crawl error: %v", err)
	}
	var hits []index.Hit
	if err := json.Unmarshal([]byte(findOut), &hits); err != nil {
		t.Fatalf("decode find output: %v\n%s", err, findOut)
	}
	if len(hits) != 1 {
		t.Fatalf("got %d indexed hits, want 1: %+v", len(hits), hits)
	}
}

func TestExportSearchResults(t *testing.T) {
	dataDir := t.TempDir()
	configPath := writeSearchConfig(t, dataDir, "")

	a, out := newTestApp(t, &stubProvider{name: "stub", results: stubResults()})
	root := newRootCmdWith(a)
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"search", "golang", "testing", "--config", configPath})
	if err := root.Execute(); err != nil {
		t.Fatalf("search command error: %v", err)
	}

	exportApp := &app{}
	exportRoot := newRootCmdWith(exportApp)
	exportRoot.SetOut(out)
	exportRoot.SetErr(io.Discard)
	exportRoot.SetArgs([]string{"export", "--type", "search", "--config", configPath, "--format", "json"})
	if err := exportRoot.Execute(); err != nil {
		t.Fatalf("export command error: %v", err)
	}

	var results []search.Result
	if err := json.Unmarshal(out.Bytes(), &results); err != nil {
		t.Fatalf("decode export: %v\n%s", err, out.String())
	}
	if len(results) != 2 {
		t.Fatalf("exported %d results, want 2", len(results))
	}
}

func TestExportRejectsUnknownType(t *testing.T) {
	dataDir := t.TempDir()
	configPath := writeSearchConfig(t, dataDir, "")

	a, out := newTestApp(t, &stubProvider{name: "stub"})
	root := newRootCmdWith(a)
	root.SetOut(out)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"export", "--type", "bogus", "--config", configPath})
	if err := root.Execute(); err == nil {
		t.Fatal("expected an error for an unknown export type")
	}
}

func TestDefaultProviderRejectsUnknown(t *testing.T) {
	t.Parallel()

	if _, err := defaultProvider("bogus", &config.Config{}, slog.Default()); err == nil {
		t.Fatal("expected an error for an unknown provider")
	}
	if _, err := defaultProvider("ddg", &config.Config{}, slog.Default()); err != nil {
		t.Fatalf("ddg alias error: %v", err)
	}
}
