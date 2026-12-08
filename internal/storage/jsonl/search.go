package jsonl

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/rsdenck/rdkrawler/internal/model"
	"github.com/rsdenck/rdkrawler/internal/search"
	"github.com/rsdenck/rdkrawler/internal/urlx"
)

const searchFileName = "search.jsonl"

// SearchStore is an append-only JSONL store for search results, deduplicated by
// query, provider and URL.
type SearchStore struct {
	path string
	file *os.File

	mu      sync.Mutex
	results []search.Result
	seen    map[string]bool
}

// NewSearch opens (creating if needed) a search result store inside dir.
func NewSearch(dir string) (*SearchStore, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("storage path is empty")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create storage dir %s: %w", dir, err)
	}

	path := filepath.Join(dir, searchFileName)
	results, err := loadSearch(path)
	if err != nil {
		return nil, err
	}

	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) // #nosec G304 -- storage path is configured by the user.
	if err != nil {
		return nil, fmt.Errorf("open search store %s: %w", path, err)
	}

	seen := make(map[string]bool, len(results))
	for _, result := range results {
		seen[searchKey(result)] = true
	}

	return &SearchStore{
		path:    path,
		file:    file,
		results: results,
		seen:    seen,
	}, nil
}

func loadSearch(path string) ([]search.Result, error) {
	file, err := os.Open(path) // #nosec G304 -- storage path is configured by the user.
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("open search store %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()

	var results []search.Result
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var result search.Result
		if err := json.Unmarshal(line, &result); err != nil {
			continue
		}
		if result.URL == "" {
			continue
		}
		results = append(results, result)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read search store %s: %w", path, err)
	}
	return results, nil
}

func searchKey(result search.Result) string {
	url := result.URL
	if normalized, err := urlx.Normalize(url); err == nil {
		url = normalized
	}
	return strings.ToLower(strings.TrimSpace(result.Query)) + "\x00" + strings.ToLower(result.Provider) + "\x00" + url
}

// Save appends result unless the same query/provider/url combination exists.
func (s *SearchStore) Save(result search.Result) error {
	if result.URL == "" {
		return errors.New("search result has an empty url")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	key := searchKey(result)
	if s.seen[key] {
		return nil
	}

	line, err := json.Marshal(result)
	if err != nil {
		return fmt.Errorf("marshal search result: %w", err)
	}
	line = append(line, '\n')
	if _, err := s.file.Write(line); err != nil {
		return fmt.Errorf("write search result: %w", err)
	}

	s.results = append(s.results, result)
	s.seen[key] = true
	return nil
}

// Query returns results matching the filter in insertion order.
func (s *SearchStore) Query(query model.SearchQuery) ([]search.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	needle := strings.ToLower(strings.TrimSpace(query.Query))
	var matched []search.Result
	for _, result := range s.results {
		if needle != "" && !strings.Contains(strings.ToLower(result.Query), needle) {
			continue
		}
		if query.Provider != "" && !strings.EqualFold(result.Provider, query.Provider) {
			continue
		}
		matched = append(matched, result)
	}

	if query.Offset > 0 {
		if query.Offset >= len(matched) {
			return nil, nil
		}
		matched = matched[query.Offset:]
	}
	if query.Limit > 0 && len(matched) > query.Limit {
		matched = matched[:query.Limit]
	}
	return matched, nil
}

// Count returns the number of stored search results.
func (s *SearchStore) Count() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.results), nil
}

// Path returns the underlying file path.
func (s *SearchStore) Path() string { return s.path }

// Close flushes and closes the underlying file.
func (s *SearchStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return nil
	}
	err := s.file.Sync()
	if closeErr := s.file.Close(); err == nil {
		err = closeErr
	}
	s.file = nil
	return err
}
