package search

import (
	"strings"

	"github.com/rsdenck/rdkrawler/internal/urlx"
)

// HybridRank merges local index hits with web search results into a single
// ranked list. Local hits are boosted (placed first) because they carry the
// local BM25 relevance signal; web results that are not already covered by a
// local hit follow, preserving provider order. Results are deduplicated by
// normalized URL and re-ranked from 1. When a URL appears in both lists the
// local hit wins.
func HybridRank(local, web []Result) []Result {
	seen := make(map[string]bool, len(local)+len(web))
	out := make([]Result, 0, len(local)+len(web))
	add := func(r Result) {
		key := strings.TrimSpace(r.URL)
		if normalized, err := urlx.Normalize(key); err == nil {
			key = normalized
		}
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, r)
	}
	for _, r := range local {
		r.Provider = "local"
		add(r)
	}
	for _, r := range web {
		add(r)
	}
	Renumber(out)
	return out
}
