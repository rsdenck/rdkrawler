// Package sidecar is a client for the optional Python extraction sidecar.
package sidecar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ErrUnavailable is returned when the sidecar is disabled or unreachable.
var ErrUnavailable = errors.New("sidecar unavailable")

// Client talks to the Python sidecar over HTTP.
type Client struct {
	baseURL string
	enabled bool
	http    *http.Client
	logger  *slog.Logger

	mu        sync.Mutex
	checkedAt time.Time
	available bool
}

// New returns a sidecar client. When enabled is false the client is inert.
func New(baseURL string, enabled bool, logger *slog.Logger) *Client {
	if logger == nil {
		logger = slog.Default()
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		enabled: enabled,
		logger:  logger,
		http: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

// Enabled reports whether enrichment should be attempted.
func (c *Client) Enabled() bool {
	return c != nil && c.enabled
}

// Health checks the sidecar /health endpoint.
func (c *Client) Health(ctx context.Context) error {
	if c == nil {
		return ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("sidecar health: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("sidecar health: unexpected status %d", resp.StatusCode)
	}
	return nil
}

type extractRequest struct {
	URL  string `json:"url"`
	HTML string `json:"html"`
}

type extractResponse struct {
	Text     string            `json:"text"`
	Metadata map[string]string `json:"metadata"`
}

// Extract sends an HTML document to the sidecar and returns its extracted text.
func (c *Client) Extract(ctx context.Context, pageURL, html string) (string, error) {
	if !c.Enabled() {
		return "", ErrUnavailable
	}
	if !c.isAvailable(ctx) {
		return "", ErrUnavailable
	}

	payload, err := json.Marshal(extractRequest{URL: pageURL, HTML: html})
	if err != nil {
		return "", fmt.Errorf("encode sidecar request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/extract", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		c.setAvailable(false)
		return "", fmt.Errorf("sidecar extract: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return "", fmt.Errorf("read sidecar response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("sidecar extract: status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed extractResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("decode sidecar response: %w", err)
	}
	return parsed.Text, nil
}

func (c *Client) isAvailable(ctx context.Context) bool {
	c.mu.Lock()
	if time.Since(c.checkedAt) < 30*time.Second {
		available := c.available
		c.mu.Unlock()
		return available
	}
	c.mu.Unlock()

	checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	err := c.Health(checkCtx)
	available := err == nil
	if err != nil {
		c.logger.Debug("sidecar not available", "url", c.baseURL, "error", err)
	}

	c.mu.Lock()
	c.available = available
	c.checkedAt = time.Now()
	c.mu.Unlock()
	return available
}

func (c *Client) setAvailable(available bool) {
	c.mu.Lock()
	c.available = available
	c.checkedAt = time.Now()
	c.mu.Unlock()
}
