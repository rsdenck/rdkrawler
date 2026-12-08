// Package search defines the provider-independent search interface and the
// shared result model used by all search providers.
package search

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/rsdenck/rdkrawler/internal/urlx"
)

// ErrBlocked is returned when a provider rejects a request as automated
// traffic. Callers should back off or use another provider.
var ErrBlocked = errors.New("search provider blocked the request")

// Query is a provider-independent search request.
type Query struct {
	Terms      string
	Limit      int
	Region     string
	SafeSearch bool
}

// Result is a single search hit.
type Result struct {
	Provider  string    `json:"provider"`
	Query     string    `json:"query"`
	Rank      int       `json:"rank"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Snippet   string    `json:"snippet,omitempty"`
	FetchedAt time.Time `json:"fetched_at"`
}

// Provider is a search backend such as DuckDuckGo or a REST search API.
type Provider interface {
	// Name returns the stable provider identifier used in results and config.
	Name() string
	// Search executes query and returns ranked results.
	Search(ctx context.Context, query Query) ([]Result, error)
}

// Dedupe removes results whose normalized URL was already seen, preserving
// the first occurrence (and therefore the best rank).
func Dedupe(results []Result) []Result {
	seen := make(map[string]bool, len(results))
	out := make([]Result, 0, len(results))
	for _, result := range results {
		key := strings.TrimSpace(result.URL)
		if normalized, err := urlx.Normalize(key); err == nil {
			key = normalized
		}
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, result)
	}
	return out
}

// Renumber assigns sequential ranks starting at 1.
func Renumber(results []Result) {
	for i := range results {
		results[i].Rank = i + 1
	}
}
