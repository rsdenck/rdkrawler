package fetcher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testConfig() Config {
	return Config{
		UserAgent:       "rdkrawler-test/0.1",
		Timeout:         5 * time.Second,
		MaxRedirects:    5,
		MaxBodyBytes:    1 << 20,
		RateLimitRPS:    1000,
		Burst:           100,
		Retries:         0,
		RetryBackoff:    time.Millisecond,
		ObeyRobots:      false,
		AllowPrivateIPs: true,
		Logger:          slog.New(slog.DiscardHandler),
	}
}

func TestFetchSuccess(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, "<html><title>Hi</title></html>")
	}))
	defer server.Close()

	response, err := New(testConfig()).Fetch(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("Fetch() error: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		t.Errorf("StatusCode = %d, want 200", response.StatusCode)
	}
	if response.ContentType != "text/html" {
		t.Errorf("ContentType = %q, want text/html", response.ContentType)
	}
	if !strings.Contains(string(response.Body), "Hi") {
		t.Errorf("Body = %q, want it to contain the page", response.Body)
	}
	if response.FinalURL != server.URL+"/" {
		t.Errorf("FinalURL = %q, want %q", response.FinalURL, server.URL+"/")
	}
}

func TestFetchRetriesUntilSuccess(t *testing.T) {
	t.Parallel()

	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if atomic.AddInt32(&hits, 1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = fmt.Fprint(w, "ok")
	}))
	defer server.Close()

	cfg := testConfig()
	cfg.Retries = 2
	cfg.RetryBackoff = time.Millisecond

	response, err := New(cfg).Fetch(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("Fetch() error: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		t.Errorf("StatusCode = %d, want 200", response.StatusCode)
	}
	if got := atomic.LoadInt32(&hits); got != 3 {
		t.Errorf("hits = %d, want 3", got)
	}
}

func TestFetchReturnsLastResponseWhenRetriesExhausted(t *testing.T) {
	t.Parallel()

	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()

	cfg := testConfig()
	cfg.Retries = 1
	cfg.RetryBackoff = time.Millisecond

	response, err := New(cfg).Fetch(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("Fetch() error: %v", err)
	}
	if response.StatusCode != http.StatusBadGateway {
		t.Errorf("StatusCode = %d, want 502", response.StatusCode)
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Errorf("hits = %d, want 2", got)
	}
}

func TestFetchRespectsRobots(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			_, _ = fmt.Fprint(w, "User-agent: *\nDisallow: /private\n")
		case "/private":
			_, _ = fmt.Fprint(w, "secret")
		default:
			_, _ = fmt.Fprint(w, "public")
		}
	}))
	defer server.Close()

	cfg := testConfig()
	cfg.ObeyRobots = true
	fetcher := New(cfg)

	if _, err := fetcher.Fetch(context.Background(), server.URL+"/private"); !errors.Is(err, ErrRobotsDisallowed) {
		t.Fatalf("Fetch(/private) error = %v, want ErrRobotsDisallowed", err)
	}
	response, err := fetcher.Fetch(context.Background(), server.URL+"/public")
	if err != nil {
		t.Fatalf("Fetch(/public) error: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		t.Errorf("StatusCode = %d, want 200", response.StatusCode)
	}
}

func TestFetchBlocksPrivateAddresses(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "should not be reachable")
	}))
	defer server.Close()

	cfg := testConfig()
	cfg.AllowPrivateIPs = false

	if _, err := New(cfg).Fetch(context.Background(), server.URL); err == nil {
		t.Fatal("expected a private address error")
	} else if !strings.Contains(err.Error(), "private address") {
		t.Fatalf("error = %v, want a private address error", err)
	}
}

func TestFetchTruncatesLargeBodies(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = fmt.Fprint(w, strings.Repeat("a", 100))
	}))
	defer server.Close()

	cfg := testConfig()
	cfg.MaxBodyBytes = 10

	response, err := New(cfg).Fetch(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("Fetch() error: %v", err)
	}
	if len(response.Body) != 10 {
		t.Errorf("len(Body) = %d, want 10", len(response.Body))
	}
	if !response.Truncated {
		t.Error("Truncated = false, want true")
	}
}

func TestFetchRejectsNonHTTP(t *testing.T) {
	t.Parallel()

	if _, err := New(testConfig()).Fetch(context.Background(), "ftp://example.com/x"); err == nil {
		t.Fatal("expected an error for a non-http url")
	}
}
