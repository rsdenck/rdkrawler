package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rsdenck/rdkrawler/internal/config"
	"github.com/rsdenck/rdkrawler/internal/index"
	"github.com/rsdenck/rdkrawler/internal/model"
	"github.com/rsdenck/rdkrawler/internal/search"
	"github.com/rsdenck/rdkrawler/internal/storage"
)

type testOptions struct {
	mutate    func(*config.Config)
	factory   ProviderFactory
	withIndex bool
}

type testEnv struct {
	t           *testing.T
	cfg         *config.Config
	server      *Server
	http        *httptest.Server
	store       storage.Storage
	searchStore storage.SearchStorage
	index       index.Index
}

func newTestEnv(t *testing.T, opts testOptions) *testEnv {
	t.Helper()

	cfg := config.Default()
	cfg.Storage.Path = t.TempDir()
	cfg.Crawl.AllowPrivateIPs = true
	cfg.Crawl.ObeyRobots = false
	cfg.Crawl.RateLimitRPS = 1000
	cfg.Crawl.Burst = 100
	cfg.Crawl.MaxPages = 10
	cfg.Crawl.Timeout = config.Duration{Duration: 5 * time.Second}
	cfg.Search.Providers = []string{"stub"}
	cfg.API.Token = ""
	cfg.Logging.Level = "error"
	if opts.mutate != nil {
		opts.mutate(cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("invalid test config: %v", err)
	}
	if opts.factory == nil {
		opts.factory = func(name string, _ *config.Config, _ *slog.Logger) (search.Provider, error) {
			return nil, fmt.Errorf("unsupported provider %q", name)
		}
	}

	store, err := storage.New(cfg.Storage.Type, cfg.Storage.Path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	searchStore, err := storage.NewSearch(cfg.Storage.Type, cfg.Storage.Path)
	if err != nil {
		t.Fatalf("open search store: %v", err)
	}
	t.Cleanup(func() { _ = searchStore.Close() })

	var idx index.Index
	if opts.withIndex {
		idx, err = index.Open(index.ResolvePath(cfg.Index.Path, cfg.Storage.Path))
		if err != nil {
			t.Fatalf("open index: %v", err)
		}
		t.Cleanup(func() { _ = idx.Close() })
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	server, err := New(context.Background(), Deps{
		Config:          cfg,
		Logger:          logger,
		Store:           store,
		SearchStore:     searchStore,
		Index:           idx,
		ProviderFactory: opts.factory,
		Version:         "test-version",
	})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Close(ctx)
	})

	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)

	return &testEnv{
		t:           t,
		cfg:         cfg,
		server:      server,
		http:        httpServer,
		store:       store,
		searchStore: searchStore,
		index:       idx,
	}
}

func (e *testEnv) request(method, path string, body any, headers map[string]string) (*http.Response, []byte) {
	e.t.Helper()

	var reader io.Reader
	if body != nil {
		switch value := body.(type) {
		case []byte:
			reader = bytes.NewReader(value)
		case string:
			reader = strings.NewReader(value)
		default:
			encoded, err := json.Marshal(value)
			if err != nil {
				e.t.Fatalf("marshal request body: %v", err)
			}
			reader = bytes.NewReader(encoded)
		}
	}

	req, err := http.NewRequest(method, e.http.URL+path, reader)
	if err != nil {
		e.t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	client := e.http.Client()
	client.Timeout = 5 * time.Second
	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatalf("request %s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("read response: %v", err)
	}
	return resp, data
}

func decodeBody[T any](t *testing.T, body []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatalf("decode response: %v\n%s", err, body)
	}
	return value
}

type stubProvider struct {
	name    string
	results []search.Result
	err     error

	mu    sync.Mutex
	calls int
}

func (p *stubProvider) Name() string { return p.name }

func (p *stubProvider) Search(_ context.Context, query search.Query) ([]search.Result, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	if p.err != nil {
		return nil, p.err
	}
	results := make([]search.Result, len(p.results))
	copy(results, p.results)
	for idx := range results {
		results[idx].Provider = p.name
		results[idx].Query = query.Terms
		if results[idx].FetchedAt.IsZero() {
			results[idx].FetchedAt = time.Now().UTC()
		}
	}
	return results, nil
}

func (p *stubProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func stubFactory(providers map[string]*stubProvider) ProviderFactory {
	return func(name string, _ *config.Config, _ *slog.Logger) (search.Provider, error) {
		provider, ok := providers[name]
		if !ok {
			return nil, fmt.Errorf("unsupported provider %q", name)
		}
		return provider, nil
	}
}

func TestHealthAndAuth(t *testing.T) {
	env := newTestEnv(t, testOptions{
		mutate: func(cfg *config.Config) { cfg.API.Token = "s3cret" },
	})

	resp, body := env.request(http.MethodGet, "/healthz", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d: %s", resp.StatusCode, body)
	}
	health := decodeBody[map[string]string](t, body)
	if health["status"] != "ok" || health["version"] != "test-version" {
		t.Errorf("health = %+v", health)
	}

	resp, _ = env.request(http.MethodGet, "/api/v1/pages", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", resp.StatusCode)
	}
	if got := resp.Header.Get("WWW-Authenticate"); !strings.Contains(got, "Bearer") {
		t.Errorf("WWW-Authenticate = %q", got)
	}

	resp, _ = env.request(http.MethodGet, "/api/v1/pages", nil, map[string]string{
		"Authorization": "Bearer wrong",
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", resp.StatusCode)
	}

	resp, body = env.request(http.MethodGet, "/api/v1/pages", nil, map[string]string{
		"Authorization": "Bearer s3cret",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated status = %d: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if resp.Header.Get("X-Request-Id") == "" {
		t.Error("missing X-Request-Id header")
	}
}

func TestSearchEndpoint(t *testing.T) {
	alpha := &stubProvider{name: "alpha", results: []search.Result{
		{URL: "https://example.com/a", Title: "A"},
		{URL: "https://example.com/b", Title: "B"},
	}}
	beta := &stubProvider{name: "beta", results: []search.Result{
		{URL: "https://example.com/a?utm_source=feed", Title: "A duplicate"},
		{URL: "https://example.com/c", Title: "C"},
	}}
	factoryCalls := 0
	factory := stubFactory(map[string]*stubProvider{"alpha": alpha, "beta": beta})
	env := newTestEnv(t, testOptions{
		mutate: func(cfg *config.Config) {
			cfg.Search.Providers = []string{"alpha", "beta"}
		},
		factory: func(name string, cfg *config.Config, logger *slog.Logger) (search.Provider, error) {
			factoryCalls++
			return factory(name, cfg, logger)
		},
	})

	resp, body := env.request(http.MethodGet, "/api/v1/search?q=golang&limit=10", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search status = %d: %s", resp.StatusCode, body)
	}
	payload := decodeBody[searchResponse](t, body)
	if payload.Count != 3 || len(payload.Results) != 3 {
		t.Fatalf("search payload = %+v, want 3 deduped results", payload)
	}
	wantURLs := []string{"https://example.com/a", "https://example.com/b", "https://example.com/c"}
	for idx, want := range wantURLs {
		if payload.Results[idx].URL != want {
			t.Errorf("result[%d].URL = %q, want %q", idx, payload.Results[idx].URL, want)
		}
		if payload.Results[idx].Rank != idx+1 {
			t.Errorf("result[%d].Rank = %d, want %d", idx, payload.Results[idx].Rank, idx+1)
		}
		if payload.Results[idx].Query != "golang" {
			t.Errorf("result[%d].Query = %q", idx, payload.Results[idx].Query)
		}
	}
	if len(payload.Errors) != 0 {
		t.Errorf("errors = %v, want none", payload.Errors)
	}
	if factoryCalls != 2 {
		t.Errorf("factory calls = %d, want 2 (providers are cached)", factoryCalls)
	}
	if alpha.callCount() != 1 || beta.callCount() != 1 {
		t.Errorf("provider calls = %d/%d, want 1/1", alpha.callCount(), beta.callCount())
	}

	_, body = env.request(http.MethodGet, "/api/v1/providers", nil, nil)
	providers := decodeBody[providersResponse](t, body)
	if providers.Count != 2 || providers.Providers[0] != "alpha" || providers.Providers[1] != "beta" {
		t.Errorf("providers = %+v", providers)
	}

	_, body = env.request(http.MethodGet, "/api/v1/search?q=golang&limit=2", nil, nil)
	limited := decodeBody[searchResponse](t, body)
	if limited.Count != 2 {
		t.Errorf("limited count = %d, want 2", limited.Count)
	}

	_, body = env.request(http.MethodGet, "/api/v1/search?q=golang&provider=alpha", nil, nil)
	onlyAlpha := decodeBody[searchResponse](t, body)
	if onlyAlpha.Count != 2 {
		t.Errorf("provider=alpha count = %d, want 2", onlyAlpha.Count)
	}

	for _, path := range []string{
		"/api/v1/search",
		"/api/v1/search?q=golang&limit=0",
		"/api/v1/search?q=golang&safe_search=maybe",
		"/api/v1/search?q=golang&provider=unknown",
	} {
		resp, _ = env.request(http.MethodGet, path, nil, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", path, resp.StatusCode)
		}
	}

	// The provider cache means explicit unknown providers reuse the factory
	// error without panicking.
	resp, _ = env.request(http.MethodGet, "/api/v1/search?q=golang&provider=unknown", nil, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown provider status = %d, want 400", resp.StatusCode)
	}
}

func TestSearchProviderBlockedAndPartialFailure(t *testing.T) {
	blocked := &stubProvider{name: "blocked", err: search.ErrBlocked}
	env := newTestEnv(t, testOptions{
		mutate:  func(cfg *config.Config) { cfg.Search.Providers = []string{"blocked"} },
		factory: stubFactory(map[string]*stubProvider{"blocked": blocked}),
	})
	resp, body := env.request(http.MethodGet, "/api/v1/search?q=x", nil, nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("blocked status = %d, want 503: %s", resp.StatusCode, body)
	}

	failing := &stubProvider{name: "failing", err: fmt.Errorf("upstream exploded")}
	ok := &stubProvider{name: "ok", results: []search.Result{{URL: "https://example.com/ok", Title: "OK"}}}
	partial := newTestEnv(t, testOptions{
		mutate:  func(cfg *config.Config) { cfg.Search.Providers = []string{"ok", "failing"} },
		factory: stubFactory(map[string]*stubProvider{"ok": ok, "failing": failing}),
	})
	resp, body = partial.request(http.MethodGet, "/api/v1/search?q=x", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("partial status = %d, want 200: %s", resp.StatusCode, body)
	}
	payload := decodeBody[searchResponse](t, body)
	if payload.Count != 1 || len(payload.Errors) != 1 {
		t.Fatalf("partial payload = %+v, want 1 result and 1 error", payload)
	}

	allFail := newTestEnv(t, testOptions{
		mutate:  func(cfg *config.Config) { cfg.Search.Providers = []string{"failing"} },
		factory: stubFactory(map[string]*stubProvider{"failing": failing}),
	})
	resp, body = allFail.request(http.MethodGet, "/api/v1/search?q=x", nil, nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("all-fail status = %d, want 502: %s", resp.StatusCode, body)
	}
}

func TestFindEndpoint(t *testing.T) {
	env := newTestEnv(t, testOptions{withIndex: true})
	ctx := context.Background()
	docs := []index.Document{
		{URL: "https://example.com/go", Title: "Golang Crawler", Content: "concurrency and http", Lang: "en"},
		{URL: "https://example.com/py", Title: "Python Crawler", Content: "golang inspired scraping", Lang: "en"},
	}
	if err := env.index.AddBatch(ctx, docs); err != nil {
		t.Fatalf("seed index: %v", err)
	}

	resp, body := env.request(http.MethodGet, "/api/v1/find?q=golang", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("find status = %d: %s", resp.StatusCode, body)
	}
	payload := decodeBody[findResponse](t, body)
	if payload.Count != 2 || payload.Results[0].URL != "https://example.com/go" {
		t.Fatalf("find payload = %+v", payload)
	}

	_, body = env.request(http.MethodGet, "/api/v1/find?q=golang&limit=1&offset=1", nil, nil)
	paged := decodeBody[findResponse](t, body)
	if paged.Count != 1 || paged.Results[0].Rank != 2 {
		t.Errorf("paged find = %+v", paged)
	}

	resp, _ = env.request(http.MethodGet, "/api/v1/find", nil, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("missing q status = %d, want 400", resp.StatusCode)
	}
	resp, _ = env.request(http.MethodGet, "/api/v1/find?q=golang&limit=0", nil, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad limit status = %d, want 400", resp.StatusCode)
	}

	disabled := newTestEnv(t, testOptions{})
	resp, _ = disabled.request(http.MethodGet, "/api/v1/find?q=golang", nil, nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("disabled index status = %d, want 503", resp.StatusCode)
	}
}

func TestSearchHybrid(t *testing.T) {
	stub := &stubProvider{name: "stub", results: []search.Result{
		{URL: "https://example.com/web", Title: "Golang Web"},
	}}
	env := newTestEnv(t, testOptions{
		withIndex: true,
		factory:   stubFactory(map[string]*stubProvider{"stub": stub}),
	})
	if err := env.index.AddBatch(context.Background(), []index.Document{
		{URL: "https://example.com/local", Title: "Golang Local", Content: "golang local content", Lang: "en"},
	}); err != nil {
		t.Fatalf("seed index: %v", err)
	}

	// Without hybrid only the web result is returned.
	_, body := env.request(http.MethodGet, "/api/v1/search?q=golang", nil, nil)
	plain := decodeBody[searchResponse](t, body)
	if plain.Count != 1 || plain.Results[0].Provider != "stub" {
		t.Fatalf("plain search = %+v", plain)
	}

	// With hybrid the local hit is boosted ahead of the web result.
	resp, body := env.request(http.MethodGet, "/api/v1/search?q=golang&hybrid=1", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hybrid status = %d: %s", resp.StatusCode, body)
	}
	hybrid := decodeBody[searchResponse](t, body)
	if hybrid.Count != 2 {
		t.Fatalf("hybrid count = %d, want 2: %+v", hybrid.Count, hybrid)
	}
	if hybrid.Results[0].Provider != "local" || hybrid.Results[0].URL != "https://example.com/local" {
		t.Errorf("first result should be the boosted local hit: %+v", hybrid.Results[0])
	}
	if hybrid.Results[1].Provider != "stub" || hybrid.Results[1].URL != "https://example.com/web" {
		t.Errorf("second result should be the web hit: %+v", hybrid.Results[1])
	}
}

func TestPagesAndSearchResults(t *testing.T) {
	env := newTestEnv(t, testOptions{})
	now := time.Now().UTC()
	records := []model.Record{
		{URL: "https://example.com/a", Title: "A", StatusCode: 200, FetchedAt: now},
		{URL: "https://example.com/b", Title: "B", StatusCode: 404, FetchedAt: now},
	}
	for _, record := range records {
		if err := env.store.Save(record); err != nil {
			t.Fatalf("save record: %v", err)
		}
	}
	searchResults := []search.Result{
		{Provider: "stub", Query: "go crawler", Rank: 1, Title: "Go", URL: "https://example.com/go", FetchedAt: now},
		{Provider: "other", Query: "rust crawler", Rank: 1, Title: "Rust", URL: "https://example.com/rust", FetchedAt: now},
	}
	for _, result := range searchResults {
		if err := env.searchStore.Save(result); err != nil {
			t.Fatalf("save search result: %v", err)
		}
	}

	resp, body := env.request(http.MethodGet, "/api/v1/pages", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pages status = %d: %s", resp.StatusCode, body)
	}
	all := decodeBody[pagesResponse](t, body)
	if all.Count != 2 || all.Total != 2 {
		t.Errorf("pages = %+v", all)
	}

	_, body = env.request(http.MethodGet, "/api/v1/pages?status=404", nil, nil)
	filtered := decodeBody[pagesResponse](t, body)
	if filtered.Total != 1 || filtered.Records[0].Title != "B" {
		t.Errorf("status filter = %+v", filtered)
	}

	_, body = env.request(http.MethodGet, "/api/v1/pages?limit=1&offset=1", nil, nil)
	paged := decodeBody[pagesResponse](t, body)
	if paged.Count != 1 || paged.Total != 2 || paged.Records[0].Title != "B" {
		t.Errorf("paged pages = %+v", paged)
	}

	resp, _ = env.request(http.MethodGet, "/api/v1/pages?status=abc", nil, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad status filter = %d, want 400", resp.StatusCode)
	}

	_, body = env.request(http.MethodGet, "/api/v1/search-results?q=crawler", nil, nil)
	stored := decodeBody[storedSearchResponse](t, body)
	if stored.Count != 2 || stored.Total != 2 {
		t.Errorf("stored search = %+v", stored)
	}

	_, body = env.request(http.MethodGet, "/api/v1/search-results?provider=other", nil, nil)
	other := decodeBody[storedSearchResponse](t, body)
	if other.Count != 1 || other.Results[0].URL != "https://example.com/rust" {
		t.Errorf("provider filter = %+v", other)
	}

	resp, _ = env.request(http.MethodGet, "/api/v1/search-results?limit=bogus", nil, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad limit = %d, want 400", resp.StatusCode)
	}
}

func newJobSite(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><head><title>Job Page</title></head><body><p>searchable jobpage content</p><a href="/next">next</a></body></html>`)
	})
	mux.HandleFunc("/next", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><head><title>Next Page</title></head><body><p>second page</p></body></html>`)
	})
	site := httptest.NewServer(mux)
	t.Cleanup(site.Close)
	return site
}

func (e *testEnv) waitJob(id string) Job {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, body := e.request(http.MethodGet, "/api/v1/jobs/"+id, nil, nil)
		if resp.StatusCode != http.StatusOK {
			e.t.Fatalf("job status request = %d: %s", resp.StatusCode, body)
		}
		job := decodeBody[Job](e.t, body)
		switch job.Status {
		case JobSucceeded, JobFailed, JobCanceled:
			return job
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("job %s did not finish: %+v", id, job)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestJobsLifecycle(t *testing.T) {
	site := newJobSite(t)
	env := newTestEnv(t, testOptions{withIndex: true})

	resp, body := env.request(http.MethodPost, "/api/v1/jobs", map[string]any{
		"urls":      []string{site.URL},
		"depth":     0,
		"max_pages": 1,
	}, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("create job = %d: %s", resp.StatusCode, body)
	}
	created := decodeBody[Job](t, body)
	if created.ID == "" || created.Status != JobQueued {
		t.Fatalf("created job = %+v", created)
	}
	if got := resp.Header.Get("Location"); got != "/api/v1/jobs/"+created.ID {
		t.Errorf("Location = %q", got)
	}

	job := env.waitJob(created.ID)
	if job.Status != JobSucceeded {
		t.Fatalf("job = %+v, want succeeded", job)
	}
	if job.Pages != 1 {
		t.Errorf("pages = %d, want 1", job.Pages)
	}
	if job.StartedAt == nil || job.FinishedAt == nil {
		t.Errorf("timestamps missing: %+v", job)
	}

	_, body = env.request(http.MethodGet, "/api/v1/pages?url="+site.URL, nil, nil)
	pages := decodeBody[pagesResponse](t, body)
	if pages.Total != 1 || pages.Records[0].Title != "Job Page" {
		t.Fatalf("pages after job = %+v", pages)
	}

	_, body = env.request(http.MethodGet, "/api/v1/find?q=jobpage", nil, nil)
	found := decodeBody[findResponse](t, body)
	if found.Count != 1 {
		t.Errorf("find after job = %+v", found)
	}

	_, body = env.request(http.MethodGet, "/api/v1/jobs", nil, nil)
	list := decodeBody[jobsResponse](t, body)
	if list.Count != 1 || list.Jobs[0].ID != created.ID {
		t.Errorf("jobs list = %+v", list)
	}

	resp, body = env.request(http.MethodDelete, "/api/v1/jobs/"+created.ID, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cancel finished job = %d: %s", resp.StatusCode, body)
	}

	resp, _ = env.request(http.MethodGet, "/api/v1/jobs/unknown", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown job status = %d, want 404", resp.StatusCode)
	}
}

func TestJobValidation(t *testing.T) {
	env := newTestEnv(t, testOptions{})

	cases := []string{
		`{}`,
		`{"urls":[]}`,
		`{"urls":["ftp://example.com/file"]}`,
		`{"urls":["https://example.com"],"depth":11}`,
		`{"urls":["https://example.com"],"max_pages":0}`,
		`{"urls":["https://example.com"],"unknown":true}`,
		`{`,
	}
	for _, body := range cases {
		resp, response := env.request(http.MethodPost, "/api/v1/jobs", body, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("body %s status = %d, want 400: %s", body, resp.StatusCode, response)
		}
	}

	many := make([]string, maxJobSeeds+1)
	for idx := range many {
		many[idx] = fmt.Sprintf("https://example.com/%d", idx)
	}
	resp, _ := env.request(http.MethodPost, "/api/v1/jobs", map[string]any{"urls": many}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("too many seeds status = %d, want 400", resp.StatusCode)
	}

	resp, _ = env.request(http.MethodPut, "/api/v1/jobs", nil, nil)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("PUT jobs status = %d, want 405", resp.StatusCode)
	}
}

func TestJobCancelAndLimit(t *testing.T) {
	blocked := make(chan struct{}, 1)
	site := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case blocked <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	t.Cleanup(site.Close)

	env := newTestEnv(t, testOptions{
		mutate: func(cfg *config.Config) {
			cfg.API.MaxJobs = 1
			cfg.API.MaxConcurrentJobs = 1
		},
	})

	resp, body := env.request(http.MethodPost, "/api/v1/jobs", map[string]any{
		"urls":      []string{site.URL},
		"depth":     0,
		"max_pages": 1,
	}, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("create job = %d: %s", resp.StatusCode, body)
	}
	first := decodeBody[Job](t, body)

	deadline := time.Now().Add(5 * time.Second)
	for {
		_, body = env.request(http.MethodGet, "/api/v1/jobs/"+first.ID, nil, nil)
		current := decodeBody[Job](t, body)
		if current.Status == JobRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job never started: %+v", current)
		}
		time.Sleep(10 * time.Millisecond)
	}

	resp, body = env.request(http.MethodPost, "/api/v1/jobs", map[string]any{
		"urls":      []string{"https://example.com/other"},
		"depth":     0,
		"max_pages": 1,
	}, nil)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("job limit status = %d, want 429: %s", resp.StatusCode, body)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Error("missing Retry-After header")
	}

	resp, body = env.request(http.MethodDelete, "/api/v1/jobs/"+first.ID, nil, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("cancel status = %d: %s", resp.StatusCode, body)
	}
	canceled := env.waitJob(first.ID)
	if canceled.Status != JobCanceled {
		t.Fatalf("canceled job = %+v", canceled)
	}
}
