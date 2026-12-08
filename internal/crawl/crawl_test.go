package crawl

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rsdenck/rdkrawler/internal/fetcher"
	"github.com/rsdenck/rdkrawler/internal/model"
)

func page(title string, links ...string) string {
	var b strings.Builder
	b.WriteString("<!doctype html><html><head><title>")
	b.WriteString(title)
	b.WriteString("</title></head><body>")
	for _, link := range links {
		b.WriteString(`<a href="`)
		b.WriteString(link)
		b.WriteString(`">next</a>`)
	}
	b.WriteString("</body></html>")
	return b.String()
}

func newFixtureServer(t *testing.T) *httptest.Server {
	t.Helper()

	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, body string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, body)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		write(w, page("Home", "/a", "/b", "/a?utm_source=feed", "https://other.example/out"))
	})
	mux.HandleFunc("/a", func(w http.ResponseWriter, _ *http.Request) { write(w, page("A", "/c")) })
	mux.HandleFunc("/b", func(w http.ResponseWriter, _ *http.Request) { write(w, page("B")) })
	mux.HandleFunc("/c", func(w http.ResponseWriter, _ *http.Request) { write(w, page("C")) })

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func newTestCrawler(t *testing.T, cfg Config, onRecord func(model.Record)) *Crawler {
	t.Helper()

	f := fetcher.New(fetcher.Config{
		UserAgent:       "rdkrawler-test/0.1",
		Timeout:         5 * time.Second,
		MaxBodyBytes:    1 << 20,
		RateLimitRPS:    1000,
		Burst:           100,
		Retries:         0,
		ObeyRobots:      false,
		AllowPrivateIPs: true,
		Logger:          slog.New(slog.DiscardHandler),
	})
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	cfg.OnRecord = onRecord
	return New(f, cfg)
}

func TestCrawlerRespectsDepthAndDeduplicates(t *testing.T) {
	t.Parallel()

	server := newFixtureServer(t)
	var observed []model.Record

	crawler := newTestCrawler(t, Config{
		MaxDepth:    1,
		MaxPages:    10,
		Concurrency: 2,
	}, func(record model.Record) {
		observed = append(observed, record)
	})

	records, err := crawler.Run(context.Background(), []string{server.URL + "/#fragment"})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("got %d records (%v), want 3", len(records), urls(records))
	}
	if got := urls(records); !equalStringSets(got, []string{server.URL + "/", server.URL + "/a", server.URL + "/b"}) {
		t.Fatalf("urls = %v, want seed plus /a and /b", got)
	}
	if len(observed) != len(records) {
		t.Errorf("OnRecord called %d times, want %d", len(observed), len(records))
	}

	titles := map[string]string{}
	for _, record := range records {
		titles[record.URL] = record.Title
		if record.StatusCode != http.StatusOK {
			t.Errorf("%s status = %d, want 200", record.URL, record.StatusCode)
		}
	}
	if titles[server.URL+"/"] != "Home" || titles[server.URL+"/a"] != "A" || titles[server.URL+"/b"] != "B" {
		t.Errorf("titles = %v, want Home/A/B", titles)
	}
	for _, record := range records {
		if strings.Contains(record.URL, "other.example") {
			t.Errorf("crawler left the crawl scope: %s", record.URL)
		}
	}
}

func TestCrawlerTwoLevels(t *testing.T) {
	t.Parallel()

	server := newFixtureServer(t)
	crawler := newTestCrawler(t, Config{MaxDepth: 2, MaxPages: 10, Concurrency: 4}, nil)

	records, err := crawler.Run(context.Background(), []string{server.URL})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if len(records) != 4 {
		t.Fatalf("got %d records (%v), want 4", len(records), urls(records))
	}
	if got := urls(records); !contains(got, server.URL+"/c") {
		t.Errorf("urls = %v, want /c at depth 2", got)
	}
}

func TestCrawlerHonorsMaxPages(t *testing.T) {
	t.Parallel()

	server := newFixtureServer(t)
	crawler := newTestCrawler(t, Config{MaxDepth: 2, MaxPages: 2, Concurrency: 4}, nil)

	records, err := crawler.Run(context.Background(), []string{server.URL})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("got %d records (%v), want 2", len(records), urls(records))
	}
}

func TestCrawlerRejectsOutOfScopeSeeds(t *testing.T) {
	t.Parallel()

	crawler := newTestCrawler(t, Config{MaxDepth: 0, MaxPages: 1, Concurrency: 1}, nil)
	if _, err := crawler.Run(context.Background(), nil); err == nil {
		t.Fatal("expected an error for empty seeds")
	}
}

func urls(records []model.Record) []string {
	out := make([]string, 0, len(records))
	for _, record := range records {
		out = append(out, record.URL)
	}
	return out
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func equalStringSets(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, value := range b {
		if !contains(a, value) {
			return false
		}
	}
	return true
}
