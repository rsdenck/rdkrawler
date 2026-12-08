// Package model holds the shared data types used across rdkrawler.
package model

import "time"

// Query filters stored records.
type Query struct {
	URLContains string
	Status      int
	Limit       int
	Offset      int
}

// SearchQuery filters stored search results.
type SearchQuery struct {
	Query    string
	Provider string
	Limit    int
	Offset   int
}

// Record is the result of fetching and parsing a single URL.
type Record struct {
	URL         string            `json:"url"`
	FinalURL    string            `json:"final_url,omitempty"`
	StatusCode  int               `json:"status_code,omitempty"`
	Depth       int               `json:"depth"`
	ContentType string            `json:"content_type,omitempty"`
	FetchedAt   time.Time         `json:"fetched_at"`
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description,omitempty"`
	Canonical   string            `json:"canonical,omitempty"`
	Lang        string            `json:"lang,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	Text        string            `json:"text,omitempty"`
	Links       []string          `json:"links,omitempty"`
	Fingerprint string            `json:"fingerprint,omitempty"`
	DurationMS  int64             `json:"duration_ms"`
	Error       string            `json:"error,omitempty"`
}
