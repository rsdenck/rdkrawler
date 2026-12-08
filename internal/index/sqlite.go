package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // registers the pure-Go "sqlite" driver.
)

const maxQueryTerms = 32

var schema = []string{
	`CREATE VIRTUAL TABLE IF NOT EXISTS documents USING fts5(
		url,
		title,
		description,
		content,
		lang UNINDEXED,
		status_code UNINDEXED,
		depth UNINDEXED,
		fetched_at UNINDEXED,
		fingerprint UNINDEXED,
		tokenize = 'unicode61 remove_diacritics 2'
	)`,
}

// SQLiteIndex is a full-text index backed by SQLite FTS5.
type SQLiteIndex struct {
	db   *sql.DB
	path string
	mu   sync.Mutex
}

func openSQLite(path string) (*SQLiteIndex, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("index path is empty")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, fmt.Errorf("create index dir %s: %w", dir, err)
		}
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open index %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)

	idx := &SQLiteIndex{db: db, path: path}
	if err := idx.init(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return idx, nil
}

func (s *SQLiteIndex) init() error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	for _, pragma := range []string{
		"PRAGMA journal_mode = WAL",
		"PRAGMA busy_timeout = 5000",
		"PRAGMA synchronous = NORMAL",
	} {
		if _, err := s.db.ExecContext(ctx, pragma); err != nil {
			return fmt.Errorf("configure index: %w", err)
		}
	}
	for _, stmt := range schema {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("create index schema: %w", err)
		}
	}
	if err := os.Chmod(s.path, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("secure index file %s: %w", s.path, err)
	}
	return nil
}

// Add inserts or replaces a single document.
func (s *SQLiteIndex) Add(ctx context.Context, doc Document) error {
	return s.AddBatch(ctx, []Document{doc})
}

// AddBatch inserts or replaces documents inside a single transaction.
func (s *SQLiteIndex) AddBatch(ctx context.Context, docs []Document) error {
	if len(docs) == 0 {
		return nil
	}
	for _, doc := range docs {
		if strings.TrimSpace(doc.URL) == "" {
			return errors.New("index document has an empty url")
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin index transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	deleteStmt, err := tx.PrepareContext(ctx, "DELETE FROM documents WHERE url = ?")
	if err != nil {
		return fmt.Errorf("prepare index delete: %w", err)
	}
	defer func() { _ = deleteStmt.Close() }()

	insertStmt, err := tx.PrepareContext(ctx, `INSERT INTO documents(
		url, title, description, content, lang, status_code, depth, fetched_at, fingerprint
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("prepare index insert: %w", err)
	}
	defer func() { _ = insertStmt.Close() }()

	for _, doc := range docs {
		if _, err := deleteStmt.ExecContext(ctx, doc.URL); err != nil {
			return fmt.Errorf("delete indexed document %s: %w", doc.URL, err)
		}
		if _, err := insertStmt.ExecContext(ctx,
			doc.URL,
			doc.Title,
			doc.Description,
			doc.Content,
			doc.Lang,
			doc.StatusCode,
			doc.Depth,
			doc.FetchedAt.UTC().Format(time.RFC3339Nano),
			doc.Fingerprint,
		); err != nil {
			return fmt.Errorf("insert indexed document %s: %w", doc.URL, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit index transaction: %w", err)
	}
	return nil
}

// Search runs a BM25-ranked full-text query.
func (s *SQLiteIndex) Search(ctx context.Context, query Query) ([]Hit, error) {
	match, err := buildMatch(query.Terms)
	if err != nil {
		return nil, err
	}

	limit := query.Limit
	if limit <= 0 {
		limit = DefaultLimit
	}
	if limit > MaxLimit {
		limit = MaxLimit
	}
	offset := query.Offset
	if offset < 0 {
		offset = 0
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT url, title, description, lang, fetched_at,
		       bm25(documents, 2.0, 5.0, 2.0, 1.0, 0.0, 0.0, 0.0, 0.0, 0.0) AS score,
		       snippet(documents, 3, '[', ']', '…', 24) AS excerpt
		FROM documents
		WHERE documents MATCH ?
		ORDER BY score
		LIMIT ? OFFSET ?`, match, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("search index: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var hits []Hit
	for rows.Next() {
		var (
			hit     Hit
			fetched string
			score   float64
			excerpt string
		)
		if err := rows.Scan(&hit.URL, &hit.Title, &hit.Description, &hit.Lang, &fetched, &score, &excerpt); err != nil {
			return nil, fmt.Errorf("scan index hit: %w", err)
		}
		if parsed, parseErr := time.Parse(time.RFC3339Nano, fetched); parseErr == nil {
			hit.FetchedAt = parsed
		}
		hit.Score = math.Round(-score*1000) / 1000
		hit.Snippet = strings.TrimSpace(excerpt)
		hit.Rank = offset + len(hits) + 1
		hits = append(hits, hit)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate index hits: %w", err)
	}
	return hits, nil
}

// Delete removes a document by URL. Deleting an unknown URL is a no-op.
func (s *SQLiteIndex) Delete(ctx context.Context, url string) error {
	if strings.TrimSpace(url) == "" {
		return errors.New("url must not be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := s.db.ExecContext(ctx, "DELETE FROM documents WHERE url = ?", url); err != nil {
		return fmt.Errorf("delete indexed document %s: %w", url, err)
	}
	return nil
}

// Count returns the number of indexed documents.
func (s *SQLiteIndex) Count(ctx context.Context) (int, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM documents").Scan(&count); err != nil {
		return 0, fmt.Errorf("count indexed documents: %w", err)
	}
	return count, nil
}

// Path returns the database file path.
func (s *SQLiteIndex) Path() string { return s.path }

// Close closes the database.
func (s *SQLiteIndex) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

// buildMatch converts free text into a safe FTS5 MATCH expression. Each term is
// quoted, so operators and punctuation cannot produce syntax errors.
func buildMatch(terms string) (string, error) {
	fields := strings.Fields(terms)
	if len(fields) == 0 {
		return "", ErrEmptyQuery
	}
	if len(fields) > maxQueryTerms {
		fields = fields[:maxQueryTerms]
	}

	parts := make([]string, 0, len(fields))
	for _, field := range fields {
		field = strings.Trim(field, `"`)
		if field == "" {
			continue
		}
		field = strings.ReplaceAll(field, `"`, `""`)
		parts = append(parts, `"`+field+`"`)
	}
	if len(parts) == 0 {
		return "", ErrEmptyQuery
	}
	return strings.Join(parts, " "), nil
}
