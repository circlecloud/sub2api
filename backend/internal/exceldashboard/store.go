package exceldashboard

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS requests (
    id TEXT PRIMARY KEY,
    request_id TEXT NOT NULL,
    method TEXT NOT NULL,
    path TEXT NOT NULL,
    account_id INTEGER NOT NULL,
    account_name TEXT NOT NULL,
    attribution TEXT NOT NULL,
    started_at INTEGER NOT NULL,
    finished_at INTEGER NOT NULL,
    status INTEGER NOT NULL,
    has_error INTEGER NOT NULL,
    error_count INTEGER NOT NULL,
    attempt_count INTEGER NOT NULL,
    evidence BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS requests_finished ON requests (finished_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS requests_error_finished ON requests (finished_at DESC, id DESC) WHERE has_error = 1;
CREATE TABLE IF NOT EXISTS pending_deletions (id TEXT PRIMARY KEY);
`

// ErrNotFound means the requested record or body is no longer available.
var ErrNotFound = errors.New("Excel dashboard record or body not found")

// Store owns the SQLite index and the directory of body files for one instance.
type Store struct {
	root string
	db   *sql.DB
	mu   sync.RWMutex
	live liveRegistry

	lifecycle  sync.Mutex
	closing    bool
	active     sync.WaitGroup
	closeOnce  sync.Once
	closed     chan struct{}
	closeErr   error
	bodyMemory *httputil.BodyMemoryBudget
}

// Open opens the dashboard in the application's data directory and completes cleanup from a previous run.
func Open(dataDir string) (*Store, error) {
	root, err := filepath.Abs(filepath.Join(dataDir, "excel-dashboard"))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(root, "bodies"), 0o700); err != nil {
		return nil, fmt.Errorf("create Excel dashboard directory: %w", err)
	}
	index := &url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(root, "index.sqlite"))}
	if index.Path[0] != '/' {
		index.Path = "/" + index.Path
	}
	db, err := sql.Open("sqlite", index.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	store := &Store{root: root, db: db, closed: make(chan struct{}), bodyMemory: httputil.NewBodyMemoryBudget(64 << 20)}
	// A second writer must not treat the live writer's uncommitted body directories as orphans.
	if err := store.initialize(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open Excel dashboard index: %w", err)
	}
	if err := os.Chmod(filepath.Join(root, "index.sqlite"), 0o600); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("set Excel dashboard index permissions: %w", err)
	}
	if err := store.migrateErrorMetadata(context.Background()); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate Excel dashboard error metadata: %w", err)
	}
	if err := store.recover(context.Background()); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("recover Excel dashboard storage: %w", err)
	}
	return store, nil
}

func (s *Store) initialize() error {
	if _, err := s.db.Exec(`PRAGMA busy_timeout = 500; PRAGMA locking_mode = EXCLUSIVE;`); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schema); err != nil {
		return err
	}
	rows, err := tx.Query(`PRAGMA table_info(requests)`)
	if err != nil {
		return err
	}
	existing := make(map[string]bool)
	for rows.Next() {
		var id, required, primary int
		var name, kind string
		var defaultValue sql.NullString
		if err := rows.Scan(&id, &name, &kind, &required, &defaultValue, &primary); err != nil {
			rows.Close()
			return err
		}
		existing[name] = true
	}
	err = errors.Join(rows.Err(), rows.Close())
	if err != nil {
		return err
	}
	// Close PRAGMA rows before ALTER: the index deliberately uses one connection.
	for _, column := range []struct{ name, kind string }{
		{"model", "TEXT"}, {"stream", "INTEGER"}, {"upstream_status", "INTEGER"},
		{"client_request_size", "INTEGER"}, {"upstream_request_size", "INTEGER"},
		{"upstream_response_size", "INTEGER"}, {"client_response_size", "INTEGER"},
		{"capture_state", "TEXT"}, {"diagnostic_stages", "BLOB"}, {"error_summary", "BLOB"}, {"capture_kind", "INTEGER"},
	} {
		if !existing[column.name] {
			if _, err := tx.Exec(`ALTER TABLE requests ADD COLUMN ` + column.name + ` ` + column.kind); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *Store) migrateErrorMetadata(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS migrations (name TEXT PRIMARY KEY)`); err != nil {
		return err
	}
	const categoriesMigration = "business_error_categories_v1"
	const summaryMigration = "business_error_summary_v1"
	var reclassify, backfill bool
	if err := tx.QueryRowContext(ctx, `SELECT
		NOT EXISTS (SELECT 1 FROM migrations WHERE name = ?),
		NOT EXISTS (SELECT 1 FROM migrations WHERE name = ?)`, categoriesMigration, summaryMigration).Scan(&reclassify, &backfill); err != nil {
		return err
	}
	if !reclassify && !backfill {
		return tx.Commit()
	}

	// Close each batch before writing on the same SQLite connection. Usual
	// upgrades keep only the small projected fields while walking the evidence.
	batchSize := 16
	if reclassify {
		batchSize = 1 // Reclassifying a pre-category database rewrites the evidence BLOB.
	}
	var after int64
	for {
		batch, err := readErrorMetadataBatch(ctx, tx, after, batchSize, reclassify)
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			break
		}
		for _, item := range batch {
			if reclassify {
				_, err = tx.ExecContext(ctx, `UPDATE requests SET evidence = ?, has_error = ?, error_count = ?, error_summary = ? WHERE rowid = ?`,
					item.evidence, item.hasError, item.errorCount, item.summary, item.rowID)
			} else if item.summary != nil {
				_, err = tx.ExecContext(ctx, `UPDATE requests SET error_summary = ? WHERE rowid = ?`, item.summary, item.rowID)
			}
			if err != nil {
				return err
			}
		}
		after = batch[len(batch)-1].rowID
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO migrations (name) VALUES (?), (?)`, categoriesMigration, summaryMigration); err != nil {
		return err
	}
	return tx.Commit()
}

type errorMetadataUpdate struct {
	rowID      int64
	evidence   []byte
	hasError   bool
	errorCount int
	summary    []byte
}

func readErrorMetadataBatch(ctx context.Context, tx *sql.Tx, after int64, limit int, reclassify bool) ([]errorMetadataUpdate, error) {
	rows, err := tx.QueryContext(ctx, `SELECT rowid, evidence FROM requests WHERE rowid > ? ORDER BY rowid LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var batch []errorMetadataUpdate
	for rows.Next() {
		var item errorMetadataUpdate
		var data []byte
		if err := rows.Scan(&item.rowID, &data); err != nil {
			return nil, err
		}
		var summary []ErrorBrief
		if reclassify {
			var entry record
			if err := json.Unmarshal(data, &entry); err != nil {
				return nil, err
			}
			for i := range entry.Errors {
				if entry.Errors[i].Category == ErrorCategoryUnknown {
					entry.Errors[i].Category = legacyErrorCategory(entry.Errors[i])
				}
			}
			entry.ErrorCount = businessErrorCount(entry.Errors)
			entry.HasError = hasBusinessError(entry.Detail)
			item.errorCount, item.hasError = entry.ErrorCount, entry.HasError
			item.evidence, err = json.Marshal(entry)
			summary = summarizeErrors(entry.Attempts, entry.Errors)
		} else {
			summary, err = indexedErrorSummary(data)
		}
		if err != nil {
			return nil, err
		}
		item.summary, err = encodeErrorSummary(summary)
		if err != nil {
			return nil, err
		}
		batch = append(batch, item)
	}
	return batch, rows.Err()
}

func (s *Store) Close() error { return s.CloseContext(context.Background()) }

// CloseContext begins shutdown and waits for active recordings up to the given deadline.
// If the caller stops waiting, the index still stays open until the live recordings finish.
func (s *Store) CloseContext(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.lifecycle.Lock()
		s.closing = true
		s.live.close()
		s.lifecycle.Unlock()
		go func() {
			s.active.Wait()
			s.mu.Lock()
			s.closeErr = s.db.Close()
			s.mu.Unlock()
			close(s.closed)
		}()
	})
	select {
	case <-s.closed:
		return s.closeErr
	default:
	}
	select {
	case <-s.closed:
		return s.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Store) beginCapture() bool {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.closing {
		return false
	}
	s.active.Add(1)
	return true
}

func (s *Store) save(entry record) error {
	// The request may have disconnected. Saving evidence must be independent of its context.
	ctx := context.Background()
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	summary, err := encodeErrorSummary(summarizeErrors(entry.Attempts, entry.Errors))
	if err != nil {
		return err
	}
	var stages any
	if entry.DiagnosticStages != nil {
		encoded, err := json.Marshal(entry.DiagnosticStages)
		if err != nil {
			return err
		}
		stages = encoded
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO requests (
		id, request_id, method, path, account_id, account_name, attribution, started_at, finished_at,
		status, has_error, error_count, attempt_count, evidence, model, stream, upstream_status,
		client_request_size, upstream_request_size, upstream_response_size, client_response_size, capture_state, diagnostic_stages, error_summary, capture_kind
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.ID, entry.RequestID, entry.Method, entry.Path, entry.AccountID, entry.AccountName,
		entry.Attribution, entry.StartedAt.UnixNano(), entry.FinishedAt.UnixNano(), entry.Status,
		entry.HasError, entry.ErrorCount, entry.AttemptCount, data, entry.Model, entry.Stream, entry.UpstreamStatus,
		entry.ClientRequestSize, entry.UpstreamRequestSize, entry.UpstreamResponseSize, entry.ClientResponseSize,
		entry.CaptureState, stages, summary, entry.kind)
	if err != nil {
		return err
	}
	if err := enforceRetention(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.cleanPending(ctx)
}

func enforceRetention(ctx context.Context, tx *sql.Tx) error {
	// Only look at records past the all window. An error is evicted only if it also
	// sorts strictly after the final retained error. A missing cutoff keeps all errors.
	const evicted = `SELECT id FROM (
		SELECT id, has_error, finished_at FROM requests ORDER BY finished_at DESC, id DESC LIMIT -1 OFFSET ?
	)
	WHERE has_error = 0 OR (finished_at, id) < (
		SELECT finished_at, id FROM requests WHERE has_error = 1 ORDER BY finished_at DESC, id DESC LIMIT 1 OFFSET ?
	)`
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO pending_deletions `+evicted, allLimit, errorLimit-1); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM requests WHERE id IN (SELECT id FROM pending_deletions)`)
	return err
}

func (s *Store) recover(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := enforceRetention(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := s.cleanPending(ctx); err != nil {
		return err
	}
	ids, err := s.ids(ctx, `SELECT id FROM requests`)
	if err != nil {
		return err
	}
	retained := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		retained[id] = struct{}{}
	}
	entries, err := os.ReadDir(filepath.Join(s.root, "bodies"))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if _, keep := retained[entry.Name()]; !keep {
			if err := os.RemoveAll(filepath.Join(s.root, "bodies", entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) cleanPending(ctx context.Context) error {
	ids, err := s.ids(ctx, `SELECT id FROM pending_deletions`)
	if err != nil {
		return err
	}
	var cleanupErr error
	for _, id := range ids {
		if err := os.RemoveAll(filepath.Join(s.root, "bodies", id)); err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			continue
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM pending_deletions WHERE id = ?`, id); err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
		}
	}
	return cleanupErr
}

func (s *Store) ids(ctx context.Context, query string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

const summaryFields = `id, request_id, method, path, account_id, account_name, attribution, started_at,
	finished_at, status, has_error, error_count, attempt_count, model, stream, upstream_status,
	client_request_size, upstream_request_size, upstream_response_size, client_response_size, capture_state, diagnostic_stages, error_summary`

func (s *Store) List(ctx context.Context, onlyErrors bool, requestID string, page, pageSize int) (Page, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	result := Page{Items: []Summary{}, Page: page, PageSize: pageSize}
	// Only image captures created under the opt-in setting enter the list. Old
	// image rows keep their existing visibility and remain on disk.
	filter := ` WHERE (capture_kind = ? OR (path NOT GLOB '/images/*' AND path NOT GLOB '/v1/images/*'))`
	limit := allLimit
	if onlyErrors {
		filter += ` AND has_error = 1`
		limit = errorLimit
	}
	query := `WITH recent AS (SELECT ` + summaryFields + ` FROM requests` + filter + ` ORDER BY finished_at DESC, id DESC LIMIT ?)`
	where := ""
	args := []any{CaptureImage, limit}
	if requestID != "" {
		where = ` WHERE id = ? OR request_id = ?`
		args = append(args, requestID, requestID)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.db.QueryRowContext(ctx, query+` SELECT COUNT(*) FROM recent`+where, args...).Scan(&result.Total); err != nil {
		return Page{}, err
	}
	result.TotalPages = (result.Total + pageSize - 1) / pageSize
	if page > result.TotalPages {
		return result, nil
	}
	rows, err := s.db.QueryContext(ctx, query+` SELECT `+summaryFields+` FROM recent`+where+` ORDER BY finished_at DESC, id DESC LIMIT ? OFFSET ?`,
		append(args, pageSize, (page-1)*pageSize)...)
	if err != nil {
		return Page{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var summary Summary
		var started, finished int64
		var stages, errorSummary []byte
		if err := rows.Scan(&summary.ID, &summary.RequestID, &summary.Method, &summary.Path, &summary.AccountID,
			&summary.AccountName, &summary.Attribution, &started, &finished, &summary.Status, &summary.HasError,
			&summary.ErrorCount, &summary.AttemptCount, &summary.Model, &summary.Stream, &summary.UpstreamStatus,
			&summary.ClientRequestSize, &summary.UpstreamRequestSize, &summary.UpstreamResponseSize, &summary.ClientResponseSize,
			&summary.CaptureState, &stages, &errorSummary); err != nil {
			return Page{}, err
		}
		if stages != nil {
			if err := json.Unmarshal(stages, &summary.DiagnosticStages); err != nil {
				return Page{}, err
			}
		}
		if errorSummary != nil {
			if err := json.Unmarshal(errorSummary, &summary.ErrorSummary); err != nil {
				return Page{}, err
			}
		}
		summary.StartedAt = time.Unix(0, started).UTC()
		summary.FinishedAt = time.Unix(0, finished).UTC()
		result.Items = append(result.Items, summary)
	}
	return result, rows.Err()
}

func (s *Store) Detail(ctx context.Context, id string) (Detail, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry, err := s.load(ctx, id)
	return entry.Detail, err
}

func (s *Store) load(ctx context.Context, id string) (record, error) {
	var data, errorSummary []byte
	if err := s.db.QueryRowContext(ctx, `SELECT evidence, error_summary FROM requests WHERE id = ?`, id).Scan(&data, &errorSummary); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return record{}, ErrNotFound
		}
		return record{}, err
	}
	var entry record
	if err := json.Unmarshal(data, &entry); err != nil {
		return record{}, err
	}
	entry.ErrorSummary = nil
	if errorSummary != nil {
		if err := json.Unmarshal(errorSummary, &entry.ErrorSummary); err != nil {
			return record{}, err
		}
	}
	return entry, nil
}

// OpenBody opens a saved body for streaming. The caller owns the returned reader.
func (s *Store) OpenBody(ctx context.Context, id, kind string, attempt int) (Body, io.ReadCloser, error) {
	name := bodyName(kind, attempt)
	if name == "" {
		return Body{}, nil, ErrNotFound
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry, err := s.load(ctx, id)
	if err != nil {
		return Body{}, nil, err
	}
	path := filepath.Join("bodies", entry.ID, name)
	if entry.Files[name] != path {
		return Body{}, nil, ErrNotFound
	}
	var meta Body
	switch kind {
	case ClientRequest:
		meta = entry.ClientRequest
	case ClientResponse:
		meta = entry.ClientResponse
	case UpstreamRequest, UpstreamResponse:
		if attempt > len(entry.Attempts) {
			return Body{}, nil, ErrNotFound
		}
		meta = entry.Attempts[attempt-1].Request
		if kind == UpstreamResponse {
			meta = entry.Attempts[attempt-1].Response
		}
	}
	file, err := os.Open(filepath.Join(s.root, path))
	if errors.Is(err, os.ErrNotExist) {
		return Body{}, nil, ErrNotFound
	}
	if err != nil {
		return Body{}, nil, err
	}
	return meta, file, nil
}

func bodyName(kind string, attempt int) string {
	switch kind {
	case ClientRequest, ClientResponse:
		if attempt == 0 {
			return kind + ".body"
		}
	case UpstreamRequest, UpstreamResponse:
		if attempt > 0 {
			return fmt.Sprintf("%s-%d.body", kind, attempt)
		}
	}
	return ""
}
