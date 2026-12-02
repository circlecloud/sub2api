package repository

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"

	"entgo.io/ent/dialect"
)

// API key extras deliberately stay outside the generated Ent schema. Every
// management/authentication read must load them, while shallow log projections do not.
func hydrateAPIKeyExtras(ctx context.Context, executor sqlExecutor, keys ...*service.APIKey) error {
	ids := make([]int64, 0, len(keys))
	byID := make(map[int64][]*service.APIKey, len(keys))
	for _, key := range keys {
		if key == nil {
			continue
		}
		if _, exists := byID[key.ID]; !exists {
			ids = append(ids, key.ID)
		}
		byID[key.ID] = append(byID[key.ID], key)
	}
	if len(ids) == 0 {
		return nil
	}
	if executor == nil {
		return fmt.Errorf("load api key extra: SQL executor is unavailable")
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args[i] = id
	}
	rows, err := executor.QueryContext(ctx, `SELECT id, extra FROM api_keys WHERE deleted_at IS NULL AND id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return fmt.Errorf("load api key extra: %w", err)
	}
	defer func() { _ = rows.Close() }()
	type loadedExtra struct {
		allowlist        *service.APIKeyModelAllowlist
		concurrencyLimit int
		rpmLimit         int
	}
	loaded := make(map[int64]loadedExtra, len(ids))
	for rows.Next() {
		var id int64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return fmt.Errorf("scan api key extra: %w", err)
		}
		allowlist, err := decodeAPIKeyModelAllowlist(raw)
		if err != nil {
			return fmt.Errorf("decode api key %d extra: %w", id, err)
		}
		concurrencyLimit, rpmLimit, err := decodeAPIKeyRequestLimits(raw)
		if err != nil {
			return fmt.Errorf("decode api key %d extra: %w", id, err)
		}
		loaded[id] = loadedExtra{allowlist: allowlist, concurrencyLimit: concurrencyLimit, rpmLimit: rpmLimit}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate api key extra: %w", err)
	}
	for _, id := range ids {
		if _, exists := loaded[id]; !exists {
			return service.ErrAPIKeyNotFound
		}
	}
	for id, items := range byID {
		for _, item := range items {
			extra := loaded[id]
			item.ModelAllowlist = extra.allowlist.Normalize()
			item.ConcurrencyLimit = extra.concurrencyLimit
			item.RPMLimit = extra.rpmLimit
			item.RequestLimitsLoaded = true
		}
	}
	return nil
}

func decodeAPIKeyModelAllowlist(raw []byte) (*service.APIKeyModelAllowlist, error) {
	var extra map[string]json.RawMessage
	if err := json.Unmarshal(raw, &extra); err != nil {
		return nil, err
	}
	if extra == nil {
		return nil, fmt.Errorf("api key extra must be an object")
	}
	config := &service.APIKeyModelAllowlist{Models: []string{}}
	if value, exists := extra["model_allowlist"]; exists {
		// Stored configurations must explicitly include both required fields.
		// Missing, null or incorrectly typed values are corrupt data, not a
		// request to silently disable access restrictions.
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(value, &fields); err != nil {
			return nil, err
		}
		if fields == nil {
			return nil, fmt.Errorf("model allowlist must be an object")
		}
		for _, field := range []string{"enabled", "models"} {
			rawField, exists := fields[field]
			if !exists || bytes.Equal(bytes.TrimSpace(rawField), []byte("null")) {
				return nil, fmt.Errorf("model allowlist %s is required and must not be null", field)
			}
		}
		if err := json.Unmarshal(value, config); err != nil {
			return nil, err
		}
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return config.Normalize(), nil
}

func decodeAPIKeyRequestLimits(raw []byte) (int, int, error) {
	var extra map[string]json.RawMessage
	if err := json.Unmarshal(raw, &extra); err != nil {
		return 0, 0, err
	}
	if extra == nil {
		return 0, 0, fmt.Errorf("api key extra must be an object")
	}
	var concurrencyLimit, rpmLimit int
	for field, target := range map[string]*int{"concurrency_limit": &concurrencyLimit, "rpm_limit": &rpmLimit} {
		value, exists := extra[field]
		if !exists {
			continue // Existing records without the optional setting are unlimited.
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return 0, 0, fmt.Errorf("%s must not be null", field)
		}
		if err := json.Unmarshal(value, target); err != nil {
			return 0, 0, fmt.Errorf("%s must be an integer: %w", field, err)
		}
		if err := service.ValidateAPIKeyRequestLimit(*target); err != nil {
			return 0, 0, fmt.Errorf("invalid %s: %w", field, err)
		}
	}
	return concurrencyLimit, rpmLimit, nil
}

// Each patch reads the current JSON document in SQL, never another limit's stale snapshot.
func (r *apiKeyRepository) patchRequestLimit(ctx context.Context, keyID int64, field string, value int) error {
	if field != "concurrency_limit" && field != "rpm_limit" {
		return fmt.Errorf("unsupported api key request limit: %s", field)
	}
	if err := service.ValidateAPIKeyRequestLimit(value); err != nil {
		return err
	}
	query := `UPDATE api_keys SET extra = jsonb_set(extra, '{` + field + `}', $1::jsonb, true) WHERE id = $2 AND deleted_at IS NULL`
	if r.client.Driver().Dialect() == dialect.SQLite {
		query = `UPDATE api_keys SET extra = json_set(extra, '$.` + field + `', json($1)) WHERE id = $2 AND deleted_at IS NULL`
	}
	result, err := sqlExecutorFromContext(ctx, r.sql).ExecContext(ctx, query, fmt.Sprint(value), keyID)
	if err != nil {
		return fmt.Errorf("write api key %s: %w", field, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAPIKeyNotFound
	}
	return nil
}

func (r *apiKeyRepository) patchModelAllowlist(ctx context.Context, key *service.APIKey) error {
	if key.ModelAllowlist == nil {
		return fmt.Errorf("write api key extra: model allowlist was not loaded")
	}
	if err := key.ModelAllowlist.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(key.ModelAllowlist.Normalize())
	if err != nil {
		return err
	}
	query := `UPDATE api_keys SET extra = jsonb_set(extra, '{model_allowlist}', $1::jsonb, true) WHERE id = $2 AND deleted_at IS NULL`
	if r.client.Driver().Dialect() == dialect.SQLite {
		query = `UPDATE api_keys SET extra = json_set(extra, '$.model_allowlist', json($1)) WHERE id = $2 AND deleted_at IS NULL`
	}
	result, err := sqlExecutorFromContext(ctx, r.sql).ExecContext(ctx, query, string(raw), key.ID)
	if err != nil {
		return fmt.Errorf("write api key model allowlist: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAPIKeyNotFound
	}
	return nil
}
