// Package index provides full-text search over crawled documents.
package index

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/rsdenck/rdkrawler/internal/model"
)

// ErrEmptyQuery is returned when a search has no usable terms.
var ErrEmptyQuery = errors.New("search terms must not be empty")

const (
	// DefaultLimit is used when a query does not specify a limit.
	DefaultLimit = 10
	// MaxLimit caps the number of hits returned by a single query.
	MaxLimit = 200
)

// Document is the indexable representation of a crawled page.
type Document struct {
	URL         string
	Title       string
	Description string
	Content     string
	Lang        string
	StatusCode  int
	Depth       int
	FetchedAt   time.Time
	Fingerprint string
}

// DocumentFromRecord maps a crawl record to an index document.
func DocumentFromRecord(record model.Record) Document {
	return Document{
		URL:         record.URL,
		Title:       record.Title,
		Description: record.Description,
		Content:     record.Text,
		Lang:        record.Lang,
		StatusCode:  record.StatusCode,
		Depth:       record.Depth,
		FetchedAt:   record.FetchedAt,
		Fingerprint: record.Fingerprint,
	}
}

// Indexable reports whether record has enough content to be worth indexing.
func Indexable(record model.Record) bool {
	if record.Error != "" || strings.TrimSpace(record.URL) == "" {
		return false
	}
	return strings.TrimSpace(record.Title) != "" ||
		strings.TrimSpace(record.Description) != "" ||
		strings.TrimSpace(record.Text) != ""
}

// Query describes a full-text search.
type Query struct {
	Terms  string
	Limit  int
	Offset int
}

// Hit is a single search result.
type Hit struct {
	Rank        int       `json:"rank"`
	Score       float64   `json:"score"`
	URL         string    `json:"url"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	Lang        string    `json:"lang,omitempty"`
	FetchedAt   time.Time `json:"fetched_at,omitempty"`
	Snippet     string    `json:"snippet,omitempty"`
}

// Index stores documents and answers full-text queries.
type Index interface {
	Add(ctx context.Context, doc Document) error
	AddBatch(ctx context.Context, docs []Document) error
	Search(ctx context.Context, query Query) ([]Hit, error)
	Delete(ctx context.Context, url string) error
	Count(ctx context.Context) (int, error)
	Path() string
	Close() error
}

// ResolvePath returns the configured index path, defaulting to a file inside
// the storage directory.
func ResolvePath(configured, storagePath string) string {
	if trimmed := strings.TrimSpace(configured); trimmed != "" {
		return trimmed
	}
	return filepath.Join(storagePath, "index.db")
}

// Open opens the default full-text index implementation.
func Open(path string) (Index, error) {
	return openSQLite(path)
}
