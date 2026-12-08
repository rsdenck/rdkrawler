// Package duckduckgo implements the search.Provider interface using
// DuckDuckGo's HTML endpoints, which require no API key.
package duckduckgo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/time/rate"

	"github.com/rsdenck/rdkrawler/internal/search"
	"github.com/rsdenck/rdkrawler/internal/urlx"
)

const (
	defaultEndpoint     = "https://html.duckduckgo.com/html/"
	defaultLiteEndpoint = "https://lite.duckduckgo.com/lite/"
	defaultUserAgent    = "rdkrawler/0.1 (+https://github.com/rsdenck/rdkrawler)"
	maxBodyBytes        = 4 << 20
	maxResultsPerQuery  = 50
)

// Config configures the DuckDuckGo provider.
type Config struct {
	Endpoint     string
	LiteEndpoint string
	Timeout      time.Duration
	UserAgent    string
	Retries      int
	RetryBackoff time.Duration
	RateLimitRPS float64
	Logger       *slog.Logger
	HTTPClient   *http.Client
}

// Provider performs DuckDuckGo searches over the HTML endpoint, falling back to
// the lite endpoint when the main page yields no results.
type Provider struct {
	cfg     Config
	client  *http.Client
	limiter *rate.Limiter
}

// New creates a DuckDuckGo provider, filling in defaults for zero values.
func New(cfg Config) *Provider {
	if cfg.Endpoint == "" {
		cfg.Endpoint = defaultEndpoint
	}
	if cfg.LiteEndpoint == "" {
		cfg.LiteEndpoint = defaultLiteEndpoint
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = defaultUserAgent
	}
	if cfg.Retries < 0 {
		cfg.Retries = 0
	}
	if cfg.RetryBackoff <= 0 {
		cfg.RetryBackoff = 500 * time.Millisecond
	}
	if cfg.RateLimitRPS <= 0 {
		cfg.RateLimitRPS = 1
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: cfg.Timeout}
	}

	return &Provider{
		cfg:     cfg,
		client:  cfg.HTTPClient,
		limiter: rate.NewLimiter(rate.Limit(cfg.RateLimitRPS), 1),
	}
}

// Name implements search.Provider.
func (p *Provider) Name() string { return "duckduckgo" }

// Search implements search.Provider.
func (p *Provider) Search(ctx context.Context, query search.Query) ([]search.Result, error) {
	terms := strings.TrimSpace(query.Terms)
	if terms == "" {
		return nil, errors.New("search terms must not be empty")
	}

	limit := query.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > maxResultsPerQuery {
		limit = maxResultsPerQuery
	}

	results, blocked, err := p.fetch(ctx, p.cfg.Endpoint, terms, query, false)
	if err != nil {
		return nil, err
	}
	if len(results) == 0 && !blocked {
		liteResults, liteBlocked, liteErr := p.fetch(ctx, p.cfg.LiteEndpoint, terms, query, true)
		switch {
		case liteErr != nil:
			p.cfg.Logger.Debug("duckduckgo lite fallback failed", "error", liteErr)
		default:
			results, blocked = liteResults, liteBlocked
		}
	}
	if blocked {
		return nil, fmt.Errorf("%w: DuckDuckGo refused the request (bot challenge or rate limit)", search.ErrBlocked)
	}

	results = search.Dedupe(results)
	if len(results) > limit {
		results = results[:limit]
	}

	now := time.Now().UTC()
	for i := range results {
		results[i].Provider = p.Name()
		results[i].Query = terms
		results[i].Rank = i + 1
		results[i].FetchedAt = now
	}
	return results, nil
}

func (p *Provider) fetch(ctx context.Context, endpoint, terms string, query search.Query, lite bool) ([]search.Result, bool, error) {
	form := url.Values{}
	form.Set("q", terms)
	if query.Region != "" {
		form.Set("kl", query.Region)
	}
	if query.SafeSearch {
		form.Set("kp", "1")
	} else {
		form.Set("kp", "-2")
	}

	attempts := p.cfg.Retries + 1
	blocked := false
	var lastErr error

	for attempt := 0; attempt < attempts; attempt++ {
		if err := p.limiter.Wait(ctx); err != nil {
			return nil, blocked, err
		}

		req, err := p.request(ctx, endpoint, form, lite)
		if err != nil {
			return nil, blocked, err
		}

		resp, err := p.client.Do(req)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return nil, blocked, ctx.Err()
			}
		} else {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
			status := resp.StatusCode
			_ = resp.Body.Close()

			switch {
			case readErr != nil:
				lastErr = readErr
			case status == http.StatusOK:
				if isBlockedBody(body) {
					return nil, true, nil
				}
				return parse(body, lite), false, nil
			case status == http.StatusAccepted:
				blocked = true
				lastErr = fmt.Errorf("unexpected status %d", status)
			case status == http.StatusTooManyRequests || status >= 500:
				lastErr = fmt.Errorf("unexpected status %d", status)
			default:
				return nil, blocked, fmt.Errorf("duckduckgo returned status %d", status)
			}
		}

		if attempt == attempts-1 {
			break
		}
		if !sleep(ctx, p.backoff(attempt)) {
			return nil, blocked, ctx.Err()
		}
	}

	if blocked {
		return nil, true, nil
	}
	if lastErr == nil {
		lastErr = errors.New("no response")
	}
	return nil, false, fmt.Errorf("duckduckgo request failed after %d attempt(s): %w", attempts, lastErr)
}

func (p *Provider) request(ctx context.Context, endpoint string, form url.Values, lite bool) (*http.Request, error) {
	var (
		req *http.Request
		err error
	)
	if lite {
		parsed, parseErr := url.Parse(endpoint)
		if parseErr != nil {
			return nil, fmt.Errorf("parse lite endpoint: %w", parseErr)
		}
		parsed.RawQuery = form.Encode()
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	} else {
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	if err != nil {
		return nil, err
	}

	req.Header.Set("User-Agent", p.cfg.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Referer", "https://duckduckgo.com/")
	return req, nil
}

func (p *Provider) backoff(attempt int) time.Duration {
	delay := p.cfg.RetryBackoff
	for i := 0; i < attempt && delay < 10*time.Second; i++ {
		delay *= 2
	}
	return delay
}

func sleep(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func parse(body []byte, lite bool) []search.Result {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil
	}
	if lite {
		return parseLite(doc)
	}
	return parseHTML(doc)
}

func parseHTML(doc *html.Node) []search.Result {
	var results []search.Result

	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode && node.Data == "div" && hasClass(node, "result") {
			if hasClass(node, "result--ad") {
				return
			}
			if result, ok := parseResult(node); ok {
				results = append(results, result)
			}
			return
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)

	return results
}

func parseResult(node *html.Node) (search.Result, bool) {
	link := findElement(node, "a", "result__a")
	if link == nil {
		return search.Result{}, false
	}
	target := decodeLink(attrValue(link, "href"))
	normalized, err := urlx.Normalize(target)
	if err != nil {
		return search.Result{}, false
	}

	result := search.Result{
		Title: textContent(link),
		URL:   normalized,
	}
	if snippet := findElement(node, "", "result__snippet"); snippet != nil {
		result.Snippet = textContent(snippet)
	}
	return result, true
}

func parseLite(doc *html.Node) []search.Result {
	var links []*html.Node
	var snippets []*html.Node

	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode {
			switch {
			case node.Data == "a" && (hasClass(node, "result-link") || hasAncestorClass(node, "result-link")):
				links = append(links, node)
			case hasClass(node, "result-snippet"):
				snippets = append(snippets, node)
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)

	results := make([]search.Result, 0, len(links))
	for i, link := range links {
		target := decodeLink(attrValue(link, "href"))
		normalized, err := urlx.Normalize(target)
		if err != nil {
			continue
		}
		result := search.Result{Title: textContent(link), URL: normalized}
		if i < len(snippets) {
			result.Snippet = textContent(snippets[i])
		}
		results = append(results, result)
	}
	return results
}

func decodeLink(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "duckduckgo.com" || strings.HasSuffix(host, ".duckduckgo.com") {
		if target := parsed.Query().Get("uddg"); target != "" {
			return target
		}
		// Internal links (ads, settings, pagination) are not organic results.
		return ""
	}
	return raw
}

func isBlockedBody(body []byte) bool {
	lower := strings.ToLower(string(body))
	for _, marker := range []string{
		"bots use duckduckgo too",
		"unusual traffic",
		"anomaly-modal",
		"challenge-form",
		"if this error persists",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func hasClass(node *html.Node, class string) bool {
	for _, attr := range node.Attr {
		if !strings.EqualFold(attr.Key, "class") {
			continue
		}
		for _, token := range strings.Fields(attr.Val) {
			if strings.EqualFold(token, class) {
				return true
			}
		}
	}
	return false
}

func attrValue(node *html.Node, key string) string {
	for _, attr := range node.Attr {
		if strings.EqualFold(attr.Key, key) {
			return attr.Val
		}
	}
	return ""
}

func hasAncestorClass(node *html.Node, class string) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Type == html.ElementNode && hasClass(parent, class) {
			return true
		}
	}
	return false
}

func findElement(node *html.Node, tag, class string) *html.Node {
	if node.Type == html.ElementNode && (tag == "" || node.Data == tag) && hasClass(node, class) {
		return node
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if found := findElement(child, tag, class); found != nil {
			return found
		}
	}
	return nil
}

func textContent(node *html.Node) string {
	var builder strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			builder.WriteString(n.Data)
			builder.WriteByte(' ')
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return strings.Join(strings.Fields(builder.String()), " ")
}
