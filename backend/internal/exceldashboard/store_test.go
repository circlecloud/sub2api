package exceldashboard

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store, dir
}

func TestLegacyIndexMigrationIsNullableIdempotentAndIndexOnly(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "excel-dashboard")
	require.NoError(t, os.MkdirAll(root, 0o700))
	db, err := sql.Open("sqlite", filepath.Join(root, "index.sqlite"))
	require.NoError(t, err)
	_, err = db.Exec(schema)
	require.NoError(t, err)
	// Begin with valid legacy metadata for the classification migration. Corrupt
	// it after Open below to prove List never opens or decodes detail data.
	_, err = db.Exec(`INSERT INTO requests (id, request_id, method, path, account_id, account_name, attribution,
		started_at, finished_at, status, has_error, error_count, attempt_count, evidence)
		VALUES ('legacy', 'request-legacy', 'POST', '/responses', 1, 'excel', 'excel', 1, 2, 200, 0, 0, 0, '{}')`)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	bodyPath := filepath.Join(root, "bodies", "legacy", bodyName(ClientRequest, 0))
	require.NoError(t, os.MkdirAll(filepath.Dir(bodyPath), 0o700))
	const originalBody = "legacy body is opaque to the index migration"
	require.NoError(t, os.WriteFile(bodyPath, []byte(originalBody), 0o600))
	originalTime := time.Unix(1, 0)
	require.NoError(t, os.Chtimes(bodyPath, originalTime, originalTime))
	originalFile, err := os.Stat(bodyPath)
	require.NoError(t, err)
	for i := 0; i < 2; i++ {
		store, err := Open(dir)
		require.NoError(t, err)
		var kind sql.NullInt64
		require.NoError(t, store.db.QueryRow(`SELECT capture_kind FROM requests WHERE id = 'legacy'`).Scan(&kind))
		require.False(t, kind.Valid)
		file, err := os.Stat(bodyPath)
		require.NoError(t, err)
		require.True(t, os.SameFile(originalFile, file))
		require.Equal(t, originalTime, file.ModTime())
		body, err := os.ReadFile(bodyPath)
		require.NoError(t, err)
		require.Equal(t, originalBody, string(body))
		_, err = store.db.Exec(`UPDATE requests SET evidence = 'invalid evidence' WHERE id = 'legacy'`)
		require.NoError(t, err)
		page, err := store.List(t.Context(), false, "", 1, 20)
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		legacy := page.Items[0]
		require.Nil(t, legacy.Model)
		require.Nil(t, legacy.Stream)
		require.Nil(t, legacy.UpstreamStatus)
		require.Nil(t, legacy.ClientRequestSize)
		require.Nil(t, legacy.UpstreamRequestSize)
		require.Nil(t, legacy.UpstreamResponseSize)
		require.Nil(t, legacy.ClientResponseSize)
		require.Nil(t, legacy.CaptureState)
		require.Nil(t, legacy.DiagnosticStages)
		require.Nil(t, legacy.ErrorSummary)
		encoded, err := json.Marshal(legacy)
		require.NoError(t, err)
		require.Contains(t, string(encoded), `"stream":null`)
		require.Contains(t, string(encoded), `"client_request_size":null`)
		require.NotContains(t, string(encoded), `"error_summary"`)
		var columns int
		require.NoError(t, store.db.QueryRow(`SELECT count(*) FROM pragma_table_info('requests')`).Scan(&columns))
		require.Equal(t, 25, columns)
		require.NoError(t, store.Close())
	}
}

func TestLegacyErrorClassificationMigratesMetadataOnce(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "excel-dashboard")
	require.NoError(t, os.MkdirAll(root, 0o700))
	db, err := sql.Open("sqlite", filepath.Join(root, "index.sqlite"))
	require.NoError(t, err)
	_, err = db.Exec(schema)
	require.NoError(t, err)
	fixtures := []struct {
		id             string
		status         int
		stage          string
		input          json.RawMessage
		category       ErrorCategory
		upstreamStatus int
		body           Body
		wantError      bool
		wantCount      int
	}{
		{id: "capture storage", body: Body{State: StateUnavailable, Error: "disk unavailable"}},
		{id: "client cancel", body: Body{State: StateInterrupted, Error: "context canceled"}},
		{id: "client HTTP400", status: 400, body: Body{State: StateComplete}},
		{id: "unknown upstream read", stage: "upstream_response_read", body: Body{State: StateInterrupted, Error: "unexpected EOF"}},
		{id: "upstream HTTP400", upstreamStatus: 400, body: Body{State: StateComplete}, wantError: true},
		{id: "upstream failed", stage: "stream_upstream_terminal", body: Body{State: StateComplete}, wantError: true, wantCount: 1},
		{id: "response tool JSON", stage: "stream_inner_json", body: Body{State: StateComplete}, wantError: true, wantCount: 1},
		{id: "ambiguous schema", stage: "schema_validate", body: Body{State: StateComplete}},
		{id: "request schema", stage: "schema_declaration", body: Body{State: StateComplete}},
		{id: "ambiguous tool choice", stage: "tool_choice", body: Body{State: StateComplete}},
		{id: "tool diagnostic storage", stage: "record_tool_diagnostic", body: Body{State: StateComplete}},
		{id: "response retry error event", stage: "stream_retry", input: json.RawMessage(`{"type":"response.incomplete"}`), body: Body{State: StateComplete}, wantError: true, wantCount: 1},
		{id: "response retry string event", stage: "stream_retry", input: json.RawMessage(`"{\"type\":\"response.failed\"}"`), body: Body{State: StateComplete}, wantError: true, wantCount: 1},
		{id: "retry unknown event", stage: "stream_retry", input: json.RawMessage(`{"type":"response.retryable"}`), body: Body{State: StateComplete}},
		{id: "business and storage", stage: "stream_outer_json", body: Body{State: StateUnavailable, Error: "read failed\ndisk unavailable"}, wantError: true, wantCount: 1},
		{id: "explicit future stage", stage: "specific-response-source", category: ErrorCategoryResponseParse, body: Body{State: StateComplete}, wantError: true, wantCount: 1},
	}
	for _, fixture := range fixtures {
		status := fixture.status
		if status == 0 {
			status = 200
		}
		entry := record{Detail: Detail{Summary: Summary{ID: fixture.id, RequestID: fixture.id, Status: status, HasError: true, ErrorCount: 9}, ClientRequest: Body{State: StateComplete}, ClientResponse: fixture.body}, Files: map[string]string{}}
		if fixture.stage != "" {
			entry.Errors = []Diagnostic{{Stage: fixture.stage, Category: fixture.category, Message: "original source error", Chain: []string{"outer", "cause"}, Input: fixture.input}}
		}
		if fixture.upstreamStatus != 0 {
			entry.Attempts = []Attempt{{Number: 1, Status: fixture.upstreamStatus}}
		}
		data, err := json.Marshal(entry)
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO requests (id, request_id, method, path, account_id, account_name, attribution,
			started_at, finished_at, status, has_error, error_count, attempt_count, evidence)
			VALUES (?, ?, 'POST', '/responses', 1, 'excel', 'excel', 1, 2, ?, 1, 9, ?, ?)`, fixture.id, fixture.id, status, len(entry.Attempts), data)
		require.NoError(t, err)
	}
	require.NoError(t, db.Close())
	var migrated map[string]string
	for opening := range 2 {
		store, err := Open(dir)
		require.NoError(t, err)
		current := make(map[string]string)
		for _, fixture := range fixtures {
			detail, err := store.Detail(t.Context(), fixture.id)
			require.NoError(t, err)
			require.Equal(t, fixture.wantError, detail.HasError, fixture.id)
			require.Equal(t, fixture.wantCount, detail.ErrorCount, fixture.id)
			require.Equal(t, fixture.body, detail.ClientResponse, "body state and original errors remain intact")
			if fixture.stage != "" {
				require.Len(t, detail.Errors, 1)
				require.Equal(t, "original source error", detail.Errors[0].Message)
				require.Equal(t, []string{"outer", "cause"}, detail.Errors[0].Chain)
				require.Equal(t, fixture.input, detail.Errors[0].Input)
			}
			page, err := store.List(t.Context(), false, fixture.id, 1, 20)
			require.NoError(t, err)
			require.Len(t, page.Items, 1)
			require.Equal(t, detail.HasError, page.Items[0].HasError)
			require.Equal(t, detail.ErrorCount, page.Items[0].ErrorCount)
			require.Equal(t, detail.ErrorSummary, page.Items[0].ErrorSummary)
			if fixture.wantError {
				require.Len(t, detail.ErrorSummary, 1, fixture.id)
				if fixture.upstreamStatus >= 400 {
					require.Equal(t, ErrorBrief{Source: "upstream", Message: "HTTP 400"}, detail.ErrorSummary[0])
				} else {
					require.Equal(t, "original source error", detail.ErrorSummary[0].Message)
				}
			} else {
				require.Nil(t, detail.ErrorSummary, fixture.id)
			}
			errorsPage, err := store.List(t.Context(), true, fixture.id, 1, 20)
			require.NoError(t, err)
			require.Equal(t, fixture.wantError, len(errorsPage.Items) == 1)
			var evidence []byte
			require.NoError(t, store.db.QueryRow(`SELECT evidence FROM requests WHERE id = ?`, fixture.id).Scan(&evidence))
			current[fixture.id] = string(evidence)
		}
		if opening == 0 {
			migrated = current
		} else {
			require.Equal(t, migrated, current, "reopening cannot rewrite evidence a second time")
		}
		var migrations int
		require.NoError(t, store.db.QueryRow(`SELECT count(*) FROM migrations WHERE name = 'business_error_categories_v1'`).Scan(&migrations))
		require.Equal(t, 1, migrations)
		require.NoError(t, store.Close())
	}
}

func TestErrorSummaryBackfillsClassifiedRecords(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "excel-dashboard")
	require.NoError(t, os.MkdirAll(root, 0o700))
	db, err := sql.Open("sqlite", filepath.Join(root, "index.sqlite"))
	require.NoError(t, err)
	_, err = db.Exec(schema + `
		ALTER TABLE requests ADD COLUMN capture_state TEXT;
		CREATE TABLE migrations (name TEXT PRIMARY KEY);
		INSERT INTO migrations (name) VALUES ('business_error_categories_v1');`)
	require.NoError(t, err)
	insert := func(id string, entry record) []byte {
		t.Helper()
		data, err := json.Marshal(entry)
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO requests (id, request_id, method, path, account_id, account_name, attribution,
			started_at, finished_at, status, has_error, error_count, attempt_count, evidence, capture_state)
			VALUES (?, ?, 'POST', '/responses', 1, 'excel', 'excel', 1, 2, 200, ?, ?, ?, ?, ?)`,
			id, id, entry.HasError, entry.ErrorCount, len(entry.Attempts), data, entry.CaptureState)
		require.NoError(t, err)
		return data
	}
	for i := range 16 {
		insert(fmt.Sprintf("older-%02d", i), record{})
	}
	state := "incomplete"
	captured := record{Detail: Detail{
		Summary:  Summary{Status: 200, HasError: true, ErrorCount: 7, CaptureState: &state},
		Attempts: []Attempt{{Number: 1, Status: 200, Response: Body{State: StateInterrupted, Error: "body closed before reaching EOF"}}},
		Errors: []Diagnostic{
			{Stage: "excel_forward", Message: "unexpected EOF"},
			{Stage: "tool_schema", Category: ErrorCategoryResponseParse, Message: "missing required field", Input: json.RawMessage(`{"private":"not for listing"}`)},
		},
	}, Files: map[string]string{bodyName(ClientResponse, 0): "absent-body-file"}}
	parseEvidence := insert("existing-parse", captured)
	captureOnly := captured
	captureOnly.HasError, captureOnly.ErrorCount = false, 0
	captureOnly.Errors = captured.Errors[:1]
	captureEvidence := insert("existing-capture", captureOnly)
	require.NoError(t, db.Close())

	for opening := range 2 {
		store, err := Open(dir)
		require.NoError(t, err)
		for _, tc := range []struct {
			id       string
			evidence []byte
			count    int
			want     []ErrorBrief
		}{
			{id: "existing-parse", evidence: parseEvidence, count: 7, want: []ErrorBrief{{Source: "local", Message: "missing required field"}}},
			{id: "existing-capture", evidence: captureEvidence},
		} {
			page, err := store.List(t.Context(), false, tc.id, 1, 20)
			require.NoError(t, err)
			require.Len(t, page.Items, 1)
			require.Equal(t, tc.want, page.Items[0].ErrorSummary)
			require.Equal(t, tc.count, page.Items[0].ErrorCount)
			require.Equal(t, tc.count > 0, page.Items[0].HasError)
			require.Equal(t, state, *page.Items[0].CaptureState)
			if opening == 0 {
				detail, err := store.Detail(t.Context(), tc.id)
				require.NoError(t, err)
				require.Equal(t, tc.want, detail.ErrorSummary)
				var evidence []byte
				require.NoError(t, store.db.QueryRow(`SELECT evidence FROM requests WHERE id = ?`, tc.id).Scan(&evidence))
				require.Equal(t, tc.evidence, evidence)
				_, err = store.db.Exec(`UPDATE requests SET evidence = 'invalid evidence' WHERE id = ?`, tc.id)
				require.NoError(t, err)
			}
		}
		require.NoError(t, store.Close())
	}
}

func TestLegacyErrorMigrationRunsBeforeRetention(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "excel-dashboard")
	require.NoError(t, os.MkdirAll(root, 0o700))
	db, err := sql.Open("sqlite", filepath.Join(root, "index.sqlite"))
	require.NoError(t, err)
	_, err = db.Exec(schema)
	require.NoError(t, err)
	tx, err := db.Begin()
	require.NoError(t, err)
	for i := 0; i <= allLimit; i++ {
		id := fmt.Sprintf("migration-retention-%04d", i)
		entry := record{Detail: Detail{Summary: Summary{ID: id, RequestID: id, Status: 200}}, Files: map[string]string{}}
		if i == 0 {
			// This old index incorrectly omitted a real upstream failure. It is
			// beyond the all window, so migrating after recovery would delete it.
			entry.Attempts = []Attempt{{Number: 1, Status: 400}}
		}
		data, err := json.Marshal(entry)
		require.NoError(t, err)
		_, err = tx.Exec(`INSERT INTO requests (id, request_id, method, path, account_id, account_name, attribution,
			started_at, finished_at, status, has_error, error_count, attempt_count, evidence)
			VALUES (?, ?, 'POST', '/responses', 1, 'excel', 'excel', ?, ?, 200, 0, 0, ?, ?)`, id, id, i, i, len(entry.Attempts), data)
		require.NoError(t, err)
	}
	require.NoError(t, tx.Commit())
	require.NoError(t, db.Close())
	store, err := Open(dir)
	require.NoError(t, err)
	defer store.Close()
	page, err := store.List(t.Context(), true, "migration-retention-0000", 1, 20)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	detail, err := store.Detail(t.Context(), page.Items[0].ID)
	require.NoError(t, err)
	require.True(t, detail.HasError)
}

func TestRetentionWindowsAndRecovery(t *testing.T) {
	ctx := context.Background()
	store, dir := openTestStore(t)
	save := func(i int, failed bool, payload string) string {
		t.Helper()
		id := fmt.Sprintf("id-%04d", i)
		now := time.Unix(int64(i), 0).UTC()
		entry := record{Detail: Detail{Summary: Summary{
			ID: id, RequestID: "request-" + id, StartedAt: now.Add(-time.Second), FinishedAt: now,
			Status: 200, HasError: failed, Attribution: attributionExcel,
		}}, Files: map[string]string{}}
		if payload != "" {
			name := bodyName(ClientRequest, 0)
			path := filepath.Join("bodies", id, name)
			if err := os.Mkdir(filepath.Join(store.root, "bodies", id), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(store.root, path), []byte(payload), 0o600); err != nil {
				t.Fatal(err)
			}
			entry.Files[name] = path
			entry.ClientRequest = Body{State: StateComplete, Size: int64(len(payload)), StoredSize: int64(len(payload))}
		}
		if err := store.save(entry); err != nil {
			t.Fatal(err)
		}
		return id
	}
	for i := 1; i <= 1100; i++ {
		save(i, i <= 350, fmt.Sprintf("body-%d", i))
	}
	all, err := store.List(ctx, false, "", 2, 100)
	if err != nil || all.Total != 1000 || all.TotalPages != 10 || len(all.Items) != 100 || all.Items[0].ID != "id-1000" {
		t.Fatalf("bad all window: total=%d pages=%d len=%d err=%v", all.Total, all.TotalPages, len(all.Items), err)
	}
	failures, err := store.List(ctx, true, "", 3, 100)
	if err != nil || failures.Total != 300 || len(failures.Items) != 100 || failures.Items[99].ID != "id-0051" {
		t.Fatalf("bad error window: total=%d len=%d err=%v", failures.Total, len(failures.Items), err)
	}
	bodyDir := filepath.Join(store.root, "bodies")
	if dirs, err := os.ReadDir(bodyDir); err != nil || len(dirs) != 1050 {
		t.Fatalf("expected one folder per retained record, got %d: %v", len(dirs), err)
	}
	for i := 1101; i <= 2100; i++ {
		save(i, false, "")
	}
	all, err = store.List(ctx, false, "request-id-0051", 1, 20)
	if err != nil || all.Total != 0 {
		t.Fatalf("old failure appeared in all: %+v, %v", all, err)
	}
	failures, err = store.List(ctx, true, "request-id-0051", 1, 20)
	if err != nil || failures.Total != 1 || failures.Items[0].ID != "id-0051" {
		t.Fatalf("old failure missing: %+v, %v", failures, err)
	}
	if _, err := store.Detail(ctx, "id-0050"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("evicted record is present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(bodyDir, "id-0050")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("evicted body directory is present: %v", err)
	}
	if _, err := store.db.Exec(`INSERT INTO pending_deletions VALUES ('eviction-recovery')`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"eviction-recovery", "interrupted-capture"} {
		if err := os.Mkdir(filepath.Join(bodyDir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, name := range []string{"eviction-recovery", "interrupted-capture"} {
		if _, err := os.Stat(filepath.Join(bodyDir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("restart did not clean %s: %v", name, err)
		}
	}
	assertBody(t, store, "id-0051", ClientRequest, 0, "body-51")
}

func TestListFiltersLegacyImagePathsBeforeWindowsAndRequestID(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := t.Context()
	const insert = `INSERT INTO requests (id, request_id, method, path, account_id, account_name, attribution,
		started_at, finished_at, status, has_error, error_count, attempt_count, evidence)
		VALUES (?, ?, 'POST', ?, 1, 'excel', 'excel', 0, ?, 200, ?, 0, 0, '{}')`
	tx, err := store.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback()
	insertRecord := func(id, path string, order int, failed bool) {
		t.Helper()
		_, err := tx.ExecContext(ctx, insert, id, "request-"+id, path, order, failed)
		require.NoError(t, err)
	}
	textID := func(order int) string { return fmt.Sprintf("text-%04d", order) }
	textPaths := []string{"/responses", "/backend-api/codex/responses/compact", "/responses/images/input", "/v1/chat/completions", "/v1/messages/count_tokens"}
	for i := 0; i <= allLimit+1; i++ {
		insertRecord(textID(i), textPaths[i%len(textPaths)], i, i > allLimit-errorLimit)
	}
	imagePaths := []string{
		"/images/generations", "/v1/images/generations", "/images/edits", "/v1/images/edits",
		"/images/generations/async", "/v1/images/generations/async", "/images/edits/async", "/v1/images/edits/async",
		"/images/preuploads", "/v1/images/preuploads", "/images/tasks/old", "/v1/images/tasks/old", "/v1/images/batches/old/items",
	}
	for i, path := range imagePaths {
		insertRecord(fmt.Sprintf("image-%d", i), path, allLimit+2+i, true)
	}
	require.NoError(t, tx.Commit())

	for _, view := range []struct {
		name       string
		onlyErrors bool
		limit      int
	}{
		{"all", false, allLimit},
		{"errors", true, errorLimit},
	} {
		t.Run(view.name, func(t *testing.T) {
			const pageSize = 100
			lastPage := view.limit / pageSize
			oldestText := allLimit + 2 - view.limit
			page, err := store.List(ctx, view.onlyErrors, "", lastPage, pageSize)
			require.NoError(t, err)
			require.Equal(t, view.limit, page.Total)
			require.Equal(t, lastPage, page.TotalPages)
			require.Len(t, page.Items, pageSize)
			require.Equal(t, textID(oldestText), page.Items[pageSize-1].ID)

			page, err = store.List(ctx, view.onlyErrors, "request-"+textID(oldestText), 1, pageSize)
			require.NoError(t, err)
			require.Equal(t, 1, page.Total)
			require.Len(t, page.Items, 1)
			require.Equal(t, textPaths[oldestText%len(textPaths)], page.Items[0].Path)

			for _, id := range []string{"request-" + textID(oldestText-1), "image-0", "request-image-1"} {
				page, err = store.List(ctx, view.onlyErrors, id, 1, pageSize)
				require.NoError(t, err)
				require.Zero(t, page.Total, id)
				require.Empty(t, page.Items, id)
			}
		})
	}
	var storedImages int
	require.NoError(t, store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM requests WHERE id GLOB 'image-*'`).Scan(&storedImages))
	require.Equal(t, len(imagePaths), storedImages)
}

func TestStoreDoesNotCleanBodiesOfLiveWriter(t *testing.T) {
	store, dir := openTestStore(t)
	active := filepath.Join(store.root, "bodies", "in-flight")
	if err := os.Mkdir(active, 0o700); err != nil {
		t.Fatal(err)
	}
	second, err := Open(dir)
	if err == nil {
		second.Close()
		t.Fatal("a second writer opened the same index")
	}
	if _, err := os.Stat(active); err != nil {
		t.Fatalf("opening a competing writer removed the active directory: %v", err)
	}
}

func TestCloseContextStopsWaitingButKeepsActiveCapture(t *testing.T) {
	store, _ := openTestStore(t)
	if !store.beginCapture() {
		t.Fatal("could not start a capture")
	}
	finish := sync.OnceFunc(store.active.Done)
	defer finish()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := store.CloseContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("close should return the context error while a capture is active: %v", err)
	}
	if store.beginCapture() {
		store.active.Done()
		t.Fatal("closing store accepted a new capture")
	}
	if err := store.db.Ping(); err != nil {
		t.Fatalf("the active capture still needs the index: %v", err)
	}
	finish()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Ping(); err == nil {
		t.Fatal("index remained open after capture completed")
	}
}

func assertBody(t *testing.T, store *Store, id, kind string, attempt int, want string) Body {
	t.Helper()
	meta, reader, err := store.OpenBody(context.Background(), id, kind, attempt)
	if err != nil {
		t.Fatalf("open %s/%d: %v", kind, attempt, err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil || string(data) != want {
		t.Fatalf("read %s/%d: size=%d expected=%d err=%v", kind, attempt, len(data), len(want), err)
	}
	if meta.StoredSize != int64(len(want)) {
		t.Fatalf("stored size %d, want %d", meta.StoredSize, len(want))
	}
	return meta
}

func lastDetail(t *testing.T, store *Store) Detail {
	t.Helper()
	page, err := store.List(context.Background(), false, "", 1, 20)
	if err != nil || len(page.Items) == 0 {
		t.Fatalf("list has %d rows: %v", len(page.Items), err)
	}
	data, err := store.Detail(context.Background(), page.Items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestBodyNames(t *testing.T) {
	for _, test := range []struct {
		kind    string
		attempt int
		want    string
	}{
		{ClientRequest, 0, "client_request.body"},
		{ClientResponse, 1, ""},
		{UpstreamResponse, 2, "upstream_response-2.body"},
		{UpstreamResponse, 0, ""},
		{"../client_request", 0, ""},
	} {
		if got := bodyName(test.kind, test.attempt); got != test.want || strings.ContainsAny(got, "\\/") {
			t.Fatalf("bodyName(%q,%d)=%q, want %q", test.kind, test.attempt, got, test.want)
		}
	}
}
