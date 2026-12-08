// Package fetcher implements the HTTP layer used by the crawler: timeouts,
// redirect limits, robots.txt compliance, per-host rate limiting, retries with
// backoff and an SSRF guard.
package fetcher

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/temoto/robotstxt"
	"golang.org/x/time/rate"

	"github.com/rsdenck/rdkrawler/internal/urlx"
)

const (
	defaultUserAgent   = "rdkrawler/0.1 (+https://github.com/rsdenck/rdkrawler)"
	robotsBodyLimit    = 512 << 10
	robotsCacheTTL     = time.Hour
	robotsNegativeTTL  = 5 * time.Minute
	maxRetryAfterDelay = 30 * time.Second
)

// Config configures a Fetcher.
type Config struct {
	UserAgent       string
	Timeout         time.Duration
	MaxRedirects    int
	MaxBodyBytes    int64
	RateLimitRPS    float64
	Burst           int
	Retries         int
	RetryBackoff    time.Duration
	ObeyRobots      bool
	AllowPrivateIPs bool
	Logger          *slog.Logger
}

// Response is the outcome of a single HTTP request.
type Response struct {
	URL         string
	FinalURL    string
	StatusCode  int
	Header      http.Header
	Body        []byte
	ContentType string
	Truncated   bool
	Elapsed     time.Duration
}

// ErrRobotsDisallowed is returned when robots.txt forbids fetching a URL.
var ErrRobotsDisallowed = errors.New("disallowed by robots.txt")

// RobotsError identifies the URL blocked by robots.txt.
type RobotsError struct {
	URL string
}

// Error implements the error interface.
func (e *RobotsError) Error() string {
	return fmt.Sprintf("%s: %s", e.URL, ErrRobotsDisallowed)
}

// Unwrap allows errors.Is(err, ErrRobotsDisallowed).
func (e *RobotsError) Unwrap() error { return ErrRobotsDisallowed }

// Fetcher performs robots-aware, rate limited HTTP requests.
type Fetcher struct {
	cfg    Config
	client *http.Client
	logger *slog.Logger

	mu       sync.Mutex
	robots   map[string]*robotsEntry
	limiters map[string]*rate.Limiter
}

type robotsEntry struct {
	data      *robotstxt.RobotsData
	expiresAt time.Time
}

type retryableStatusError struct {
	status     int
	retryAfter time.Duration
	resp       *Response
}

func (e *retryableStatusError) Error() string {
	return fmt.Sprintf("upstream status %d", e.status)
}

// New creates a Fetcher, filling in sane defaults for zero-valued options.
func New(cfg Config) *Fetcher {
	if cfg.UserAgent == "" {
		cfg.UserAgent = defaultUserAgent
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	if cfg.MaxRedirects <= 0 {
		cfg.MaxRedirects = 10
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 5 << 20
	}
	if cfg.RateLimitRPS <= 0 {
		cfg.RateLimitRPS = 2
	}
	if cfg.Burst <= 0 {
		cfg.Burst = 1
	}
	if cfg.Retries < 0 {
		cfg.Retries = 0
	}
	if cfg.RetryBackoff <= 0 {
		cfg.RetryBackoff = 500 * time.Millisecond
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}

	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}

	client := &http.Client{
		Transport: transport,
		Timeout:   cfg.Timeout,
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= cfg.MaxRedirects {
				return fmt.Errorf("stopped after %d redirects", cfg.MaxRedirects)
			}
			return nil
		},
	}

	return &Fetcher{
		cfg:      cfg,
		client:   client,
		logger:   cfg.Logger,
		robots:   make(map[string]*robotsEntry),
		limiters: make(map[string]*rate.Limiter),
	}
}

// Fetch retrieves rawURL. HTTP error statuses (4xx/5xx) are returned as a
// Response without an error; the error is reserved for network failures,
// blocked hosts and robots.txt rejections.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) (*Response, error) {
	normalized, err := urlx.Normalize(rawURL)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(normalized)
	if err != nil {
		return nil, fmt.Errorf("parse %q: %w", normalized, err)
	}

	if err := f.checkHost(ctx, u.Hostname()); err != nil {
		return nil, err
	}

	if f.cfg.ObeyRobots && !f.robotsAllowed(ctx, u) {
		return nil, &RobotsError{URL: normalized}
	}

	return f.doWithRetry(ctx, normalized)
}

func (f *Fetcher) checkHost(ctx context.Context, host string) error {
	if f.cfg.AllowPrivateIPs {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedIP(ip) {
			return fmt.Errorf("refusing to fetch private address %s", ip)
		}
		return nil
	}

	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", host, err)
	}
	for _, resolved := range ips {
		if isBlockedIP(resolved.IP) {
			return fmt.Errorf("refusing to fetch host %s resolving to private address %s", host, resolved.IP)
		}
	}
	return nil
}

func isBlockedIP(ip net.IP) bool {
	return ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified()
}

func (f *Fetcher) limiter(host string) *rate.Limiter {
	f.mu.Lock()
	defer f.mu.Unlock()
	if lim, ok := f.limiters[host]; ok {
		return lim
	}
	lim := rate.NewLimiter(rate.Limit(f.cfg.RateLimitRPS), f.cfg.Burst)
	f.limiters[host] = lim
	return lim
}

func (f *Fetcher) robotsAllowed(ctx context.Context, u *url.URL) bool {
	data := f.robotsFor(ctx, u)
	if data == nil {
		return true
	}
	return data.TestAgent(u.EscapedPath(), agentToken(f.cfg.UserAgent))
}

func (f *Fetcher) robotsFor(ctx context.Context, u *url.URL) *robotstxt.RobotsData {
	origin := u.Scheme + "://" + u.Host

	f.mu.Lock()
	entry, ok := f.robots[origin]
	f.mu.Unlock()
	if ok && time.Now().Before(entry.expiresAt) {
		return entry.data
	}

	robotsURL := origin + "/robots.txt"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, robotsURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", f.cfg.UserAgent)

	var data *robotstxt.RobotsData
	ttl := robotsCacheTTL
	resp, err := f.client.Do(req)
	if err != nil {
		f.logger.Debug("robots.txt unavailable, allowing", "origin", origin, "error", err)
		ttl = robotsNegativeTTL
	} else {
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, robotsBodyLimit))
		_ = resp.Body.Close()
		if readErr != nil {
			f.logger.Debug("robots.txt read failed, allowing", "origin", origin, "error", readErr)
			ttl = robotsNegativeTTL
		} else {
			parsed, parseErr := robotstxt.FromStatusAndString(resp.StatusCode, string(body))
			if parseErr != nil {
				f.logger.Debug("robots.txt parse failed, allowing", "origin", origin, "error", parseErr)
				ttl = robotsNegativeTTL
			} else {
				data = parsed
			}
		}
	}

	f.mu.Lock()
	f.robots[origin] = &robotsEntry{data: data, expiresAt: time.Now().Add(ttl)}
	f.mu.Unlock()
	return data
}

func (f *Fetcher) doWithRetry(ctx context.Context, rawURL string) (*Response, error) {
	attempts := f.cfg.Retries + 1
	var lastErr error

	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, err
		}

		resp, err := f.once(ctx, rawURL)
		if err == nil {
			return resp, nil
		}

		var statusErr *retryableStatusError
		if errors.As(err, &statusErr) {
			lastErr = err
			if attempt == attempts-1 {
				return statusErr.resp, nil
			}
			delay := f.backoff(attempt)
			if statusErr.retryAfter > delay {
				delay = statusErr.retryAfter
			}
			if delay > maxRetryAfterDelay {
				delay = maxRetryAfterDelay
			}
			f.logger.Debug("retrying request", "url", rawURL, "status", statusErr.status, "attempt", attempt+1, "delay", delay.String())
			if !sleep(ctx, delay) {
				return nil, ctx.Err()
			}
			continue
		}

		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		lastErr = err
		if attempt == attempts-1 {
			break
		}
		delay := f.backoff(attempt)
		f.logger.Debug("retrying request after error", "url", rawURL, "attempt", attempt+1, "delay", delay.String(), "error", err)
		if !sleep(ctx, delay) {
			return nil, ctx.Err()
		}
	}

	return nil, fmt.Errorf("fetch %s failed after %d attempt(s): %w", rawURL, attempts, lastErr)
}

func (f *Fetcher) once(ctx context.Context, rawURL string) (*Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse %q: %w", rawURL, err)
	}

	if err := f.limiter(u.Host).Wait(ctx); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", f.cfg.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.8")

	start := time.Now()
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, f.cfg.MaxBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	truncated := int64(len(body)) > f.cfg.MaxBodyBytes
	if truncated {
		body = body[:f.cfg.MaxBodyBytes]
	}

	contentType := resp.Header.Get("Content-Type")
	mediaType, _, parseErr := mime.ParseMediaType(contentType)
	if parseErr != nil || mediaType == "" {
		mediaType = http.DetectContentType(body)
	}

	finalURL := rawURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}

	result := &Response{
		URL:         rawURL,
		FinalURL:    finalURL,
		StatusCode:  resp.StatusCode,
		Header:      resp.Header,
		Body:        body,
		ContentType: mediaType,
		Truncated:   truncated,
		Elapsed:     time.Since(start),
	}

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return nil, &retryableStatusError{
			status:     resp.StatusCode,
			retryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
			resp:       result,
		}
	}

	return result, nil
}

func (f *Fetcher) backoff(attempt int) time.Duration {
	base := f.cfg.RetryBackoff
	for i := 0; i < attempt && base < 30*time.Second; i++ {
		base *= 2
	}
	return jitter(base)
}

func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	var buf [8]byte
	if _, err := cryptorand.Read(buf[:]); err != nil {
		return d
	}
	half := uint64(d / 2)
	if half == 0 {
		return d
	}
	offset := binary.LittleEndian.Uint64(buf[:]) % half
	return d/2 + time.Duration(int64(offset)) // #nosec G115 -- offset < d/2, which fits in int64.
}

func sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds < 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil {
		delay := time.Until(when)
		if delay < 0 {
			return 0
		}
		return delay
	}
	return 0
}

func agentToken(userAgent string) string {
	fields := strings.Fields(userAgent)
	if len(fields) == 0 {
		return "rdkrawler"
	}
	return strings.TrimRight(strings.ToLower(fields[0]), "/")
}
