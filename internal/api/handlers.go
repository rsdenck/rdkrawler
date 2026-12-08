package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/rsdenck/rdkrawler/internal/index"
	"github.com/rsdenck/rdkrawler/internal/model"
	"github.com/rsdenck/rdkrawler/internal/search"
)

const (
	defaultPageLimit = 20
	maxPageLimit     = 200
	defaultFindLimit = 10
	maxFindLimit     = index.MaxLimit
	maxSearchResults = 100
)

type searchResponse struct {
	Query   string          `json:"query"`
	Count   int             `json:"count"`
	Results []search.Result `json:"results"`
	Errors  []string        `json:"errors,omitempty"`
}

type findResponse struct {
	Query   string      `json:"query"`
	Count   int         `json:"count"`
	Results []index.Hit `json:"results"`
}

type pagesResponse struct {
	Count   int            `json:"count"`
	Total   int            `json:"total"`
	Records []model.Record `json:"records"`
}

type storedSearchResponse struct {
	Count   int             `json:"count"`
	Total   int             `json:"total"`
	Results []search.Result `json:"results"`
}

type providersResponse struct {
	Count     int      `json:"count"`
	Providers []string `json:"providers"`
}

func (s *Server) handleProviders(w http.ResponseWriter, _ *http.Request) {
	names := uniqueStrings(s.cfg.Search.Providers)
	if names == nil {
		names = []string{}
	}
	writeJSON(w, http.StatusOK, providersResponse{Count: len(names), Providers: names})
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		writeError(w, http.StatusBadRequest, "query parameter q is required")
		return
	}

	limit, err := intParam(r, "limit", s.cfg.Search.MaxResults, 1, maxSearchResults)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	safeSearch, err := boolParam(r, "safe_search", s.cfg.Search.SafeSearch)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	hybrid, err := boolParam(r, "hybrid", false)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	region := s.cfg.Search.Region
	if raw := strings.TrimSpace(r.URL.Query().Get("region")); raw != "" {
		region = raw
	}

	names := s.cfg.Search.Providers
	explicitProviders := false
	if raw := strings.TrimSpace(r.URL.Query().Get("provider")); raw != "" && !strings.EqualFold(raw, "all") {
		names = splitList(raw)
		explicitProviders = true
	}
	names = uniqueStrings(names)
	if len(names) == 0 {
		writeError(w, http.StatusBadRequest, "no search providers configured")
		return
	}
	if len(names) > maxProviders {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("at most %d providers can be queried at once", maxProviders))
		return
	}

	request := search.Query{Terms: query, Limit: limit, Region: region, SafeSearch: safeSearch}
	var (
		combined []search.Result
		failures []string
		blocked  int
		success  int
	)
	for _, name := range names {
		provider, providerErr := s.provider(name)
		if providerErr != nil {
			if explicitProviders {
				writeError(w, http.StatusBadRequest, providerErr.Error())
				return
			}
			failures = append(failures, fmt.Sprintf("%s: %v", name, providerErr))
			s.logger.Warn("search provider unavailable", "provider", name, "error", providerErr)
			continue
		}

		results, searchErr := provider.Search(r.Context(), request)
		if searchErr != nil {
			if errors.Is(searchErr, search.ErrBlocked) {
				blocked++
				failures = append(failures, fmt.Sprintf("%s: blocked by provider", provider.Name()))
				s.logger.Warn("search provider blocked the request", "provider", provider.Name())
				continue
			}
			failures = append(failures, fmt.Sprintf("%s: %v", provider.Name(), searchErr))
			s.logger.Warn("search provider failed", "provider", provider.Name(), "error", searchErr)
			continue
		}
		success++
		combined = append(combined, results...)
	}

	if success == 0 {
		if blocked > 0 && blocked == len(names) {
			writeError(w, http.StatusServiceUnavailable, "all search providers blocked the request; retry later")
			return
		}
		writeError(w, http.StatusBadGateway, "all search providers failed")
		return
	}

	combined = search.Dedupe(combined)
	if hybrid && s.index != nil {
		local, err := s.localResults(r, query, limit)
		if err != nil {
			s.logger.Warn("hybrid local search failed", "error", err)
		} else if len(local) > 0 {
			combined = search.HybridRank(local, combined)
		}
	}
	if len(combined) > limit {
		combined = combined[:limit]
	}
	search.Renumber(combined)
	if combined == nil {
		combined = []search.Result{}
	}

	writeJSON(w, http.StatusOK, searchResponse{
		Query:   query,
		Count:   len(combined),
		Results: combined,
		Errors:  failures,
	})
}

// localResults converts full-text index hits into search results tagged with
// the "local" provider, used by hybrid ranking.
func (s *Server) localResults(r *http.Request, query string, limit int) ([]search.Result, error) {
	hits, err := s.index.Search(r.Context(), index.Query{Terms: query, Limit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]search.Result, 0, len(hits))
	for _, hit := range hits {
		out = append(out, search.Result{
			Provider:  "local",
			Query:     query,
			Rank:      hit.Rank,
			Title:     hit.Title,
			URL:       hit.URL,
			Snippet:   hit.Snippet,
			FetchedAt: hit.FetchedAt,
		})
	}
	return out, nil
}

func (s *Server) handleFind(w http.ResponseWriter, r *http.Request) {
	if s.index == nil {
		writeError(w, http.StatusServiceUnavailable, "full-text index is disabled")
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		writeError(w, http.StatusBadRequest, "query parameter q is required")
		return
	}
	limit, err := intParam(r, "limit", defaultFindLimit, 1, maxFindLimit)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	offset, err := intParam(r, "offset", 0, 0, 1_000_000)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	hits, err := s.index.Search(r.Context(), index.Query{Terms: query, Limit: limit, Offset: offset})
	if err != nil {
		if errors.Is(err, index.ErrEmptyQuery) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.logger.Error("find failed", "error", err)
		writeError(w, http.StatusInternalServerError, "full-text search failed")
		return
	}
	if hits == nil {
		hits = []index.Hit{}
	}

	writeJSON(w, http.StatusOK, findResponse{Query: query, Count: len(hits), Results: hits})
}

func (s *Server) handlePages(w http.ResponseWriter, r *http.Request) {
	limit, err := intParam(r, "limit", defaultPageLimit, 1, maxPageLimit)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	offset, err := intParam(r, "offset", 0, 0, 1_000_000)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	status := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("status")); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed < 0 || parsed > 599 {
			writeError(w, http.StatusBadRequest, "status must be an HTTP status code between 0 and 599")
			return
		}
		status = parsed
	}

	records, err := s.store.Query(model.Query{
		URLContains: strings.TrimSpace(r.URL.Query().Get("url")),
		Status:      status,
	})
	if err != nil {
		s.logger.Error("query pages failed", "error", err)
		writeError(w, http.StatusInternalServerError, "query pages failed")
		return
	}

	total := len(records)
	records = paginate(records, offset, limit)
	if records == nil {
		records = []model.Record{}
	}
	writeJSON(w, http.StatusOK, pagesResponse{Count: len(records), Total: total, Records: records})
}

func (s *Server) handleSearchResults(w http.ResponseWriter, r *http.Request) {
	limit, err := intParam(r, "limit", defaultPageLimit, 1, maxPageLimit)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	offset, err := intParam(r, "offset", 0, 0, 1_000_000)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	filter := model.SearchQuery{
		Query:    strings.TrimSpace(r.URL.Query().Get("q")),
		Provider: strings.TrimSpace(r.URL.Query().Get("provider")),
		Limit:    limit,
		Offset:   offset,
	}
	results, err := s.searchStore.Query(filter)
	if err != nil {
		s.logger.Error("query search results failed", "error", err)
		writeError(w, http.StatusInternalServerError, "query search results failed")
		return
	}

	all, err := s.searchStore.Query(model.SearchQuery{Query: filter.Query, Provider: filter.Provider})
	if err != nil {
		s.logger.Error("count search results failed", "error", err)
		writeError(w, http.StatusInternalServerError, "query search results failed")
		return
	}
	if results == nil {
		results = []search.Result{}
	}
	writeJSON(w, http.StatusOK, storedSearchResponse{Count: len(results), Total: len(all), Results: results})
}
