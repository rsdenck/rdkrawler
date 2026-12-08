package duckduckgo

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rsdenck/rdkrawler/internal/search"
)

const htmlFixture = `<html><body>
<div class="result results_links results_links_deep web-result">
  <h2 class="result__title"><a rel="nofollow" class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com%2Fa%3Futm_source%3Dnews">Title A</a></h2>
  <a class="result__snippet" href="https://example.com/a">Snippet <b>A</b></a>
</div>
<div class="result results_links web-result result--ad">
  <a class="result__a" href="https://ads.example.com/promo">Sponsored</a>
</div>
<div class="result results_links web-result">
  <a class="result__a" href="https://example.com/b">Title B</a>
  <div class="result__snippet">Snippet B</div>
</div>
<div class="result results_links web-result">
  <a class="result__a" href="https://example.com/a">Duplicate A</a>
</div>
</body></html>`

const liteFixture = `<html><body><table>
<tr class="result-link"><td>1.</td><td><a rel="nofollow" href="https://example.com/lite1">Lite One</a></td></tr>
<tr><td></td><td class="result-snippet">Lite snippet one</td></tr>
<tr class="result-link"><td>2.</td><td><a rel="nofollow" href="https://example.com/lite2">Lite Two</a></td></tr>
<tr><td></td><td class="result-snippet">Lite snippet two</td></tr>
</table></body></html>`

func TestSearchParsesRanksAndDedupes(t *testing.T) {
	t.Parallel()

	var gotQuery, gotSafeSearch, gotMethod string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		if err := r.ParseForm(); err != nil {
			t.Errorf("ParseForm() error: %v", err)
		}
		gotQuery = r.PostForm.Get("q")
		gotSafeSearch = r.PostForm.Get("kp")
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, htmlFixture)
	}))
	defer server.Close()

	provider := New(Config{
		Endpoint:     server.URL,
		LiteEndpoint: server.URL,
		Timeout:      time.Second,
		Retries:      0,
		RateLimitRPS: 1000,
	})

	results, err := provider.Search(context.Background(), search.Query{Terms: "golang testing", Limit: 10, SafeSearch: true})
	if err != nil {
		t.Fatalf("Search() error: %v", err)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("method = %q, want POST", gotMethod)
	}
	if gotQuery != "golang testing" {
		t.Errorf("q = %q, want %q", gotQuery, "golang testing")
	}
	if gotSafeSearch != "1" {
		t.Errorf("kp = %q, want 1", gotSafeSearch)
	}

	if len(results) != 2 {
		t.Fatalf("got %d results, want 2 (ads and duplicates removed): %+v", len(results), results)
	}
	if results[0].Title != "Title A" || results[0].URL != "https://example.com/a" {
		t.Errorf("result[0] = %+v", results[0])
	}
	if results[0].Snippet != "Snippet A" {
		t.Errorf("snippet = %q, want %q", results[0].Snippet, "Snippet A")
	}
	if results[1].Rank != 2 || results[0].Rank != 1 {
		t.Errorf("ranks = %d,%d, want 1,2", results[0].Rank, results[1].Rank)
	}
	if results[0].Provider != "duckduckgo" || results[0].Query != "golang testing" {
		t.Errorf("result metadata = %+v", results[0])
	}
	if results[0].FetchedAt.IsZero() {
		t.Error("FetchedAt is zero")
	}
}

func TestSearchHonorsLimit(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, htmlFixture)
	}))
	defer server.Close()

	provider := New(Config{Endpoint: server.URL, LiteEndpoint: server.URL, Retries: 0, RateLimitRPS: 1000, Timeout: time.Second})
	results, err := provider.Search(context.Background(), search.Query{Terms: "x", Limit: 1})
	if err != nil {
		t.Fatalf("Search() error: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("got %d results, want 1", len(results))
	}
}

func TestSearchRejectsEmptyTerms(t *testing.T) {
	t.Parallel()

	provider := New(Config{Retries: 0, RateLimitRPS: 1000})
	if _, err := provider.Search(context.Background(), search.Query{Terms: "   "}); err == nil {
		t.Fatal("expected an error for empty terms")
	}
}

func TestSearchDetectsBlockedPage(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `<html><body>Unfortunately, bots use DuckDuckGo too. Please retry.</body></html>`)
	}))
	defer server.Close()

	provider := New(Config{Endpoint: server.URL, LiteEndpoint: server.URL, Retries: 0, RateLimitRPS: 1000, Timeout: time.Second})
	_, err := provider.Search(context.Background(), search.Query{Terms: "x"})
	if !errors.Is(err, search.ErrBlocked) {
		t.Fatalf("error = %v, want search.ErrBlocked", err)
	}
}

func TestSearchRetriesTransientFailures(t *testing.T) {
	t.Parallel()

	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, htmlFixture)
	}))
	defer server.Close()

	provider := New(Config{
		Endpoint:     server.URL,
		LiteEndpoint: server.URL,
		Retries:      1,
		RetryBackoff: time.Millisecond,
		RateLimitRPS: 1000,
		Timeout:      time.Second,
	})
	results, err := provider.Search(context.Background(), search.Query{Terms: "x"})
	if err != nil {
		t.Fatalf("Search() error: %v", err)
	}
	if len(results) == 0 {
		t.Fatal("expected results after retry")
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Errorf("calls = %d, want 2", got)
	}
}

func TestSearchFallsBackToLite(t *testing.T) {
	t.Parallel()

	var methods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/lite"):
			methods = append(methods, "lite:"+r.Method)
			_, _ = io.WriteString(w, liteFixture)
		default:
			methods = append(methods, "html:"+r.Method)
			_, _ = io.WriteString(w, `<html><body><p>no results here</p></body></html>`)
		}
	}))
	defer server.Close()

	provider := New(Config{
		Endpoint:     server.URL + "/html/",
		LiteEndpoint: server.URL + "/lite/",
		Retries:      0,
		RateLimitRPS: 1000,
		Timeout:      time.Second,
	})
	results, err := provider.Search(context.Background(), search.Query{Terms: "x"})
	if err != nil {
		t.Fatalf("Search() error: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2: %+v", len(results), results)
	}
	if results[0].Title != "Lite One" || results[0].Snippet != "Lite snippet one" {
		t.Errorf("result[0] = %+v", results[0])
	}
	if results[1].Title != "Lite Two" {
		t.Errorf("result[1] = %+v", results[1])
	}
	if len(methods) != 2 || methods[1] != "lite:GET" {
		t.Errorf("methods = %v, want html POST followed by lite GET", methods)
	}
}

func TestDecodeLink(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com%2Fx%3Fa%3D1": "https://example.com/x?a=1",
		"https://example.com/direct":                                     "https://example.com/direct",
		"https://duckduckgo.com/y.js?ad_domain=example.com":              "",
		"": "",
	}
	for input, want := range cases {
		if got := decodeLink(input); got != want {
			t.Errorf("decodeLink(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestParseSkipsResultsWithoutValidLink(t *testing.T) {
	t.Parallel()

	fixture := `<html><body>
<div class="result"><a class="result__a" href="javascript:void(0)">bad</a></div>
<div class="result"><a class="result__a" href="https://example.com/ok">ok</a></div>
</body></html>`
	results := parse([]byte(fixture), false)
	if len(results) != 1 || results[0].URL != "https://example.com/ok" {
		t.Fatalf("parse() = %+v, want only the valid result", results)
	}
}
