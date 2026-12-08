// Package crawl implements the breadth-first crawling engine: it schedules
// fetches level by level with a bounded worker pool and turns responses into
// model records.
package crawl

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/rsdenck/rdkrawler/internal/extract"
	"github.com/rsdenck/rdkrawler/internal/fetcher"
	"github.com/rsdenck/rdkrawler/internal/model"
	"github.com/rsdenck/rdkrawler/internal/urlx"
)

// Fetcher is the subset of fetcher.Fetcher used by the crawler.
type Fetcher interface {
	Fetch(ctx context.Context, url string) (*fetcher.Response, error)
}

// Enricher optionally augments extracted text (for example through the Python
// sidecar). Implementations must be safe for concurrent use.
type Enricher interface {
	Enabled() bool
	Extract(ctx context.Context, pageURL, html string) (string, error)
}

// FullEnricher optionally returns a complete extraction result, letting the
// crawler merge title, description and text beyond plain-text enrichment. It
// is implemented by the sidecar client and by extractor plugins.
type FullEnricher interface {
	ExtractFull(ctx context.Context, pageURL, html string) (*extract.Result, error)
}

// Config configures a Crawler.
type Config struct {
	MaxDepth          int
	MaxPages          int
	Concurrency       int
	IncludeSubdomains bool
	ScopeRoot         string
	Logger            *slog.Logger
	OnRecord          func(model.Record)
	OnError           func(url string, err error)
	Enricher          Enricher
}

// Crawler walks a site breadth-first within the configured limits.
type Crawler struct {
	cfg     Config
	fetcher Fetcher
	logger  *slog.Logger
}

type task struct {
	url   string
	depth int
}

// New creates a Crawler using f to retrieve pages.
func New(f Fetcher, cfg Config) *Crawler {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 1
	}
	if cfg.MaxPages <= 0 {
		cfg.MaxPages = 1
	}
	return &Crawler{cfg: cfg, fetcher: f, logger: cfg.Logger}
}

// Run crawls the given seeds and returns every visited record in discovery
// order. A context cancellation stops scheduling new work and is returned as
// context.Canceled after partial results are collected.
func (c *Crawler) Run(ctx context.Context, seeds []string) ([]model.Record, error) {
	roots := c.scopeRoots(seeds)
	if len(roots) == 0 {
		return nil, errors.New("no crawlable seed urls")
	}
	inScope := func(candidate string) bool {
		for _, root := range roots {
			if urlx.InScope(candidate, root, c.cfg.IncludeSubdomains) {
				return true
			}
		}
		return false
	}

	visited := make(map[string]bool)
	var current []task
	for _, seed := range seeds {
		normalized, err := urlx.Normalize(seed)
		if err != nil {
			c.reportError(seed, err)
			continue
		}
		if !inScope(normalized) {
			c.reportError(seed, fmt.Errorf("seed %s is outside the crawl scope", normalized))
			continue
		}
		if visited[normalized] {
			continue
		}
		visited[normalized] = true
		current = append(current, task{url: normalized, depth: 0})
	}
	if len(current) == 0 {
		return nil, errors.New("no crawlable seed urls in scope")
	}
	if len(current) > c.cfg.MaxPages {
		current = current[:c.cfg.MaxPages]
	}

	maxFrontier := max(1000, c.cfg.MaxPages*10)
	var records []model.Record

	for depth := 0; depth <= c.cfg.MaxDepth && len(current) > 0; depth++ {
		if ctx.Err() != nil {
			break
		}
		if len(records) >= c.cfg.MaxPages {
			break
		}
		if remaining := c.cfg.MaxPages - len(records); len(current) > remaining {
			current = current[:remaining]
		}

		level := make([]model.Record, len(current))
		sem := make(chan struct{}, c.cfg.Concurrency)
		var wg sync.WaitGroup
		for i, item := range current {
			wg.Add(1)
			go func(idx int, t task) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					return
				}
				defer func() { <-sem }()
				level[idx] = c.visit(ctx, t)
			}(i, item)
		}
		wg.Wait()

		var next []task
		for _, rec := range level {
			if rec.URL == "" {
				continue
			}
			records = append(records, rec)
			if c.cfg.OnRecord != nil {
				c.cfg.OnRecord(rec)
			}
			if depth >= c.cfg.MaxDepth {
				continue
			}
			for _, link := range rec.Links {
				if visited[link] || !inScope(link) {
					continue
				}
				visited[link] = true
				next = append(next, task{url: link, depth: depth + 1})
				if len(next) >= maxFrontier {
					break
				}
			}
			if len(next) >= maxFrontier {
				break
			}
		}
		current = next
	}

	return records, ctx.Err()
}

func (c *Crawler) scopeRoots(seeds []string) []string {
	if c.cfg.ScopeRoot != "" {
		if host := urlx.Host(c.cfg.ScopeRoot); host != "" {
			return []string{host}
		}
		return []string{c.cfg.ScopeRoot}
	}

	var roots []string
	seen := make(map[string]bool)
	for _, seed := range seeds {
		host := urlx.Host(seed)
		if host == "" || seen[host] {
			continue
		}
		seen[host] = true
		roots = append(roots, host)
	}
	return roots
}

func (c *Crawler) visit(ctx context.Context, t task) model.Record {
	start := time.Now()
	rec := model.Record{
		URL:       t.url,
		Depth:     t.depth,
		FetchedAt: time.Now().UTC(),
	}

	resp, err := c.fetcher.Fetch(ctx, t.url)
	if err != nil {
		rec.Error = err.Error()
		rec.DurationMS = time.Since(start).Milliseconds()
		c.reportError(t.url, err)
		return rec
	}

	rec.FinalURL = resp.FinalURL
	rec.StatusCode = resp.StatusCode
	rec.ContentType = resp.ContentType
	rec.DurationMS = resp.Elapsed.Milliseconds()

	if resp.StatusCode >= 400 {
		rec.Error = fmt.Sprintf("http status %d", resp.StatusCode)
		return rec
	}

	if resp.ContentType != "text/html" && resp.ContentType != "application/xhtml+xml" {
		return rec
	}

	base := resp.FinalURL
	if base == "" {
		base = t.url
	}
	parsed, err := extract.HTML(base, resp.Body)
	if err != nil {
		rec.Error = err.Error()
		c.reportError(t.url, err)
		return rec
	}

	rec.Title = parsed.Title
	rec.Description = parsed.Description
	rec.Canonical = parsed.Canonical
	rec.Lang = parsed.Lang
	rec.Metadata = parsed.Metadata
	rec.Text = parsed.Text
	rec.Links = parsed.Links
	rec.Fingerprint = parsed.Fingerprint

	if c.cfg.Enricher != nil && c.cfg.Enricher.Enabled() {
		if fullEnricher, ok := c.cfg.Enricher.(FullEnricher); ok {
			full, err := fullEnricher.ExtractFull(ctx, t.url, string(resp.Body))
			if err != nil {
				c.logger.Debug("enricher full extraction failed", "url", t.url, "error", err)
			} else if full != nil {
				if rec.Title == "" {
					rec.Title = full.Title
				}
				if rec.Description == "" {
					rec.Description = full.Description
				}
				if full.Text != "" {
					rec.Text = full.Text
					rec.Fingerprint = extract.Fingerprint(full.Text)
				}
			}
		} else {
			enriched, enrichErr := c.cfg.Enricher.Extract(ctx, t.url, string(resp.Body))
			if enrichErr != nil {
				c.logger.Debug("sidecar extraction failed", "url", t.url, "error", enrichErr)
			} else if enriched != "" {
				rec.Text = enriched
				rec.Fingerprint = extract.Fingerprint(enriched)
			}
		}
	}

	return rec
}

func (c *Crawler) reportError(rawURL string, err error) {
	if c.cfg.OnError != nil {
		c.cfg.OnError(rawURL, err)
		return
	}
	c.logger.Warn("crawl error", "url", rawURL, "error", err)
}
