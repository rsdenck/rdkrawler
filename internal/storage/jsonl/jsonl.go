// Package jsonl implements the storage.Storage interface on top of an
// append-only JSON Lines file.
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
)

const fileName = "crawl.jsonl"

// Store is an append-only JSONL result store with URL-based deduplication.
type Store struct {
	path string
	file *os.File

	mu      sync.Mutex
	records []model.Record
	seen    map[string]bool
}

// New opens (creating if needed) a JSONL store inside dir.
func New(dir string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("storage path is empty")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create storage dir %s: %w", dir, err)
	}

	path := filepath.Join(dir, fileName)
	records, err := load(path)
	if err != nil {
		return nil, err
	}

	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) // #nosec G304 -- storage path is configured by the user.
	if err != nil {
		return nil, fmt.Errorf("open store %s: %w", path, err)
	}

	seen := make(map[string]bool, len(records))
	for _, rec := range records {
		seen[rec.URL] = true
	}

	return &Store{
		path:    path,
		file:    file,
		records: records,
		seen:    seen,
	}, nil
}

func load(path string) ([]model.Record, error) {
	file, err := os.Open(path) // #nosec G304 -- storage path is configured by the user.
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("open store %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()

	var records []model.Record
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var rec model.Record
		if err := json.Unmarshal(line, &rec); err != nil {
			// A malformed trailing line is expected after a crash; skip it.
			continue
		}
		if rec.URL == "" {
			continue
		}
		records = append(records, rec)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read store %s: %w", path, err)
	}
	return records, nil
}

// Save appends record unless a record with the same URL already exists.
func (s *Store) Save(record model.Record) error {
	if record.URL == "" {
		return errors.New("record has an empty url")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.seen[record.URL] {
		return nil
	}

	line, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("marshal record: %w", err)
	}
	line = append(line, '\n')
	if _, err := s.file.Write(line); err != nil {
		return fmt.Errorf("write record: %w", err)
	}

	s.records = append(s.records, record)
	s.seen[record.URL] = true
	return nil
}

// Query returns records matching the filter in insertion order.
func (s *Store) Query(query model.Query) ([]model.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var matched []model.Record
	for _, rec := range s.records {
		if query.URLContains != "" && !strings.Contains(rec.URL, query.URLContains) {
			continue
		}
		if query.Status != 0 && rec.StatusCode != query.Status {
			continue
		}
		matched = append(matched, rec)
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

// Count returns the number of stored records.
func (s *Store) Count() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.records), nil
}

// Path returns the underlying file path.
func (s *Store) Path() string { return s.path }

// Close flushes and closes the underlying file.
func (s *Store) Close() error {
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
