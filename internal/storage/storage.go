// Package storage defines the result storage interface and its factory.
package storage

import (
	"fmt"
	"strings"

	"github.com/rsdenck/rdkrawler/internal/model"
	"github.com/rsdenck/rdkrawler/internal/search"
	"github.com/rsdenck/rdkrawler/internal/storage/jsonl"
)

// Query filters stored records.
type Query = model.Query

// Storage persists crawl records.
type Storage interface {
	Save(record model.Record) error
	Query(query Query) ([]model.Record, error)
	Count() (int, error)
	Close() error
}

// SearchStorage persists search results.
type SearchStorage interface {
	Save(result search.Result) error
	Query(query model.SearchQuery) ([]search.Result, error)
	Count() (int, error)
	Close() error
}

// New opens a storage backend. kind defaults to "jsonl"; path is the target
// directory.
func New(kind, path string) (Storage, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "", "jsonl":
		return jsonl.New(path)
	default:
		return nil, fmt.Errorf("unsupported storage type %q (supported: jsonl)", kind)
	}
}

// NewSearch opens the search result storage backend.
func NewSearch(kind, path string) (SearchStorage, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "", "jsonl":
		return jsonl.NewSearch(path)
	default:
		return nil, fmt.Errorf("unsupported storage type %q (supported: jsonl)", kind)
	}
}
