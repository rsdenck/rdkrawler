// Package api exposes the rdkrawler HTTP API: web search, local full-text
// search, stored result retrieval and asynchronous crawl jobs.
package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rsdenck/rdkrawler/internal/config"
	"github.com/rsdenck/rdkrawler/internal/crawl"
	"github.com/rsdenck/rdkrawler/internal/index"
	"github.com/rsdenck/rdkrawler/internal/search"
	"github.com/rsdenck/rdkrawler/internal/search/duckduckgo"
	"github.com/rsdenck/rdkrawler/internal/storage"
)

const (
	maxBodyBytes = 64 << 10
	maxProviders = 10
)

// ProviderFactory builds a search provider by name. It is injectable so tests
// can avoid network access.
type ProviderFactory func(name string, cfg *config.Config, logger *slog.Logger) (search.Provider, error)

// Deps are the dependencies required by the API server.
type Deps struct {
	Config          *config.Config
	Logger          *slog.Logger
	Store           storage.Storage
	SearchStore     storage.SearchStorage
	Index           index.Index // optional; nil disables /api/v1/find
	ProviderFactory ProviderFactory
	// Enricher, when set, is used by crawl jobs instead of the default sidecar
	// client. The CLI composes sidecar + plugin extractors into it.
	Enricher crawl.Enricher
	Version  string
}

// Server serves the HTTP API.
type Server struct {
	cfg         *config.Config
	logger      *slog.Logger
	store       storage.Storage
	searchStore storage.SearchStorage
	index       index.Index
	factory     ProviderFactory
	enricher    crawl.Enricher
	version     string
	token       string

	providersMu sync.Mutex
	providers   map[string]search.Provider

	ctx    context.Context
	cancel context.CancelFunc
	jobs   *jobManager

	handler http.Handler
}

// New creates an API server. The parent context bounds all jobs and requests.
func New(parent context.Context, deps Deps) (*Server, error) {
	if deps.Config == nil {
		return nil, errors.New("api: config is required")
	}
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	if deps.Store == nil {
		return nil, errors.New("api: crawl store is required")
	}
	if deps.SearchStore == nil {
		return nil, errors.New("api: search store is required")
	}
	if parent == nil {
		parent = context.Background()
	}
	if deps.ProviderFactory == nil {
		deps.ProviderFactory = defaultProvider
	}

	ctx, cancel := context.WithCancel(parent)
	s := &Server{
		cfg:         deps.Config,
		logger:      deps.Logger,
		store:       deps.Store,
		searchStore: deps.SearchStore,
		index:       deps.Index,
		factory:     deps.ProviderFactory,
		enricher:    deps.Enricher,
		version:     deps.Version,
		token:       deps.Config.API.Token,
		providers:   make(map[string]search.Provider),
		ctx:         ctx,
		cancel:      cancel,
	}
	s.jobs = newJobManager(ctx, s, deps.Config.API.MaxJobs, deps.Config.API.MaxConcurrentJobs)
	s.handler = s.routes()
	return s, nil
}

// Handler returns the HTTP handler, including logging, panic recovery and
// optional bearer token authentication.
func (s *Server) Handler() http.Handler { return s.handler }

// Close cancels in-flight jobs and waits for them to stop or for ctx to be
// done.
func (s *Server) Close(ctx context.Context) error {
	s.cancel()
	return s.jobs.close(ctx)
}

func (s *Server) routes() http.Handler {
	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", s.handleHealth)

	api := http.NewServeMux()
	api.HandleFunc("GET /api/v1/search", s.handleSearch)
	api.HandleFunc("GET /api/v1/providers", s.handleProviders)
	api.HandleFunc("GET /api/v1/find", s.handleFind)
	api.HandleFunc("GET /api/v1/pages", s.handlePages)
	api.HandleFunc("GET /api/v1/search-results", s.handleSearchResults)
	api.HandleFunc("GET /api/v1/jobs", s.handleJobsList)
	api.HandleFunc("POST /api/v1/jobs", s.handleJobsCreate)
	api.HandleFunc("GET /api/v1/jobs/{id}", s.handleJobGet)
	api.HandleFunc("DELETE /api/v1/jobs/{id}", s.handleJobCancel)

	root.Handle("/api/v1/", s.requireAuth(api))
	return s.logRequests(s.recoverPanics(root))
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "ok",
		"version": s.version,
	})
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	if s.token == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.validToken(r) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="rdkrawler"`)
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) validToken(r *http.Request) bool {
	header := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return false
	}
	given := strings.TrimSpace(header[len(prefix):])
	return subtle.ConstantTimeCompare([]byte(given), []byte(s.token)) == 1
}

func (s *Server) provider(name string) (search.Provider, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return nil, errors.New("provider name must not be empty")
	}

	s.providersMu.Lock()
	defer s.providersMu.Unlock()
	if provider, ok := s.providers[key]; ok {
		return provider, nil
	}
	provider, err := s.factory(key, s.cfg, s.logger)
	if err != nil {
		return nil, err
	}
	s.providers[key] = provider
	return provider, nil
}

func defaultProvider(name string, cfg *config.Config, logger *slog.Logger) (search.Provider, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "duckduckgo", "ddg":
		userAgent := cfg.Search.UserAgent
		if userAgent == "" {
			userAgent = cfg.Crawl.UserAgent
		}
		return duckduckgo.New(duckduckgo.Config{
			Timeout:      cfg.Search.Timeout.Duration,
			UserAgent:    userAgent,
			Retries:      cfg.Search.Retries,
			RateLimitRPS: cfg.Search.RateLimitRPS,
			Logger:       logger,
		}), nil
	default:
		return nil, fmt.Errorf("unsupported search provider %q (supported: duckduckgo)", name)
	}
}

func (s *Server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				s.logger.Error("api panic", "path", r.URL.Path, "error", recovered)
				writeError(w, http.StatusInternalServerError, "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(body)
	w.bytes += n
	return n, err
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		requestID := newRequestID()
		w.Header().Set("X-Request-Id", requestID)
		w.Header().Set("X-Content-Type-Options", "nosniff")

		recorder := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(recorder, r)
		if recorder.status == 0 {
			recorder.status = http.StatusOK
		}

		level := slog.LevelInfo
		if r.URL.Path == "/healthz" {
			level = slog.LevelDebug
		}
		s.logger.Log(r.Context(), level, "api request",
			"id", requestID,
			"method", r.Method,
			"path", r.URL.Path,
			"status", recorder.status,
			"bytes", recorder.bytes,
			"duration", time.Since(started).Round(time.Millisecond).String(),
			"remote", r.RemoteAddr,
		)
	})
}

func newRequestID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf[:])
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("request body must contain a single JSON object")
	}
	return nil
}

func intParam(r *http.Request, name string, fallback, minValue, maxValue int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer", name)
	}
	if value < minValue || value > maxValue {
		return 0, fmt.Errorf("%s must be between %d and %d", name, minValue, maxValue)
	}
	return value, nil
}

func boolParam(r *http.Request, name string, fallback bool) (bool, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be a boolean", name)
	}
	return value, nil
}

func splitList(value string) []string {
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func paginate[T any](items []T, offset, limit int) []T {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(items) {
		return []T{}
	}
	items = items[offset:]
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items
}
