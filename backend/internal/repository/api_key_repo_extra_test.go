package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestDecodeAPIKeyRequestLimits(t *testing.T) {
	for _, raw := range []string{`{}`, `{"other":1}`, `{"concurrency_limit":0,"rpm_limit":0}`} {
		concurrency, rpm, err := decodeAPIKeyRequestLimits([]byte(raw))
		require.NoError(t, err, raw)
		require.Zero(t, concurrency)
		require.Zero(t, rpm)
	}
	concurrency, rpm, err := decodeAPIKeyRequestLimits([]byte(`{"concurrency_limit":2147483647,"rpm_limit":123}`))
	require.NoError(t, err)
	require.Equal(t, service.MaxAPIKeyRequestLimit, concurrency)
	require.Equal(t, 123, rpm)
	for _, field := range []string{"concurrency_limit", "rpm_limit"} {
		for _, value := range []string{`null`, `"1"`, `true`, `[]`, `{}`, `1.5`, `1.0`, `1e0`, `-1`, `2147483648`, `9999999999999999999999999999999999999`} {
			raw := fmt.Sprintf(`{"%s":%s}`, field, value)
			_, _, err := decodeAPIKeyRequestLimits([]byte(raw))
			require.Error(t, err, raw)
		}
	}
	for _, raw := range []string{``, `null`, `[]`, `1`} {
		_, _, err := decodeAPIKeyRequestLimits([]byte(raw))
		require.Error(t, err, raw)
	}
}

func TestAPIKeyRequestLimitIndependentPatchesPreserveUsage(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "request-limits-patch@test.com")
	key := &service.APIKey{UserID: user.ID, Key: "sk-request-limits-patch", Name: "before", Status: service.StatusActive,
		ConcurrencyLimit: 3, RPMLimit: 40, QuotaUsed: 12,
		ModelAllowlist: &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"gpt-x"}},
	}
	require.NoError(t, repo.Create(ctx, key))
	require.True(t, key.RequestLimitsLoaded)
	require.Equal(t, 3, key.ConcurrencyLimit, "create must persist before hydrating extra defaults")
	require.Equal(t, 40, key.RPMLimit)
	first, err := repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	second, err := repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	_, err = repo.sql.ExecContext(ctx, `UPDATE api_keys SET quota_used = 99, usage_5h = 5, usage_1d = 6, usage_7d = 7, extra = json_set(extra, '$.other', 17) WHERE id = $1`, key.ID)
	require.NoError(t, err)
	first.ConcurrencyLimit = 8
	require.NoError(t, repo.Update(ctx, first, service.APIKeyUpdateFields{ConcurrencyLimit: true}))
	second.RPMLimit = 100
	require.NoError(t, repo.Update(ctx, second, service.APIKeyUpdateFields{RPMLimit: true}))
	require.Equal(t, 8, second.ConcurrencyLimit, "RPM patch must not restore another limit's stale snapshot")
	first.ConcurrencyLimit = 0
	require.NoError(t, repo.Update(ctx, first, service.APIKeyUpdateFields{ConcurrencyLimit: true}))
	require.Equal(t, 100, first.RPMLimit)
	second.ConcurrencyLimit, second.RPMLimit, second.QuotaUsed, second.Usage5h = 1, 1, 0, 0
	second.ModelAllowlist = nil
	second.Name = "renamed"
	require.NoError(t, repo.Update(ctx, second, service.APIKeyUpdateFields{Name: true}))
	loaded, err := repo.GetByKeyForAuth(ctx, key.Key)
	require.NoError(t, err)
	require.Equal(t, 0, loaded.ConcurrencyLimit)
	require.Equal(t, 100, loaded.RPMLimit)
	require.Equal(t, float64(99), loaded.QuotaUsed)
	full, err := repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.Equal(t, float64(5), full.Usage5h)
	require.Equal(t, float64(6), full.Usage1d)
	require.Equal(t, float64(7), full.Usage7d)
	rows, err := repo.sql.QueryContext(ctx, `SELECT extra FROM api_keys WHERE id = $1`, key.ID)
	require.NoError(t, err)
	require.True(t, rows.Next())
	var raw string
	require.NoError(t, rows.Scan(&raw))
	require.NoError(t, rows.Close())
	require.JSONEq(t, `{"concurrency_limit":0,"rpm_limit":100,"other":17,"model_allowlist":{"enabled":true,"models":["gpt-x"]}}`, raw)

	// Invalid independent patches roll back ordinary fields and any earlier extra patch.
	full.Name, full.ConcurrencyLimit, full.RPMLimit = "rollback", 5, -1
	require.Error(t, repo.Update(ctx, full, service.APIKeyUpdateFields{Name: true, ConcurrencyLimit: true, RPMLimit: true}))
	full, err = repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.Equal(t, "renamed", full.Name)
	require.Zero(t, full.ConcurrencyLimit)
	require.Equal(t, 100, full.RPMLimit)
	full.RPMLimit = 0
	require.NoError(t, repo.Update(ctx, full, service.APIKeyUpdateFields{RPMLimit: true}))
	require.Zero(t, full.RPMLimit)

	before, err := repo.CountByUserID(ctx, user.ID)
	require.NoError(t, err)
	bad := &service.APIKey{UserID: user.ID, Key: "sk-request-limit-invalid", Name: "invalid", Status: service.StatusActive, RPMLimit: -1}
	require.Error(t, repo.Create(ctx, bad))
	after, err := repo.CountByUserID(ctx, user.ID)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestAPIKeyRequestLimitCorruptionRejectsManagementAndAuth(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "request-limits-corrupt@test.com")
	key := &service.APIKey{UserID: user.ID, Key: "sk-request-limits-corrupt", Name: "corrupt", Status: service.StatusActive}
	require.NoError(t, repo.Create(ctx, key))
	for _, field := range []string{"concurrency_limit", "rpm_limit"} {
		for _, value := range []string{`null`, `"1"`, `1.5`, `-1`, `2147483648`} {
			_, err := repo.sql.ExecContext(ctx, `UPDATE api_keys SET extra = $1 WHERE id = $2`, fmt.Sprintf(`{"%s":%s}`, field, value), key.ID)
			require.NoError(t, err)
			for _, load := range []func() (*service.APIKey, error){
				func() (*service.APIKey, error) { return repo.GetByID(ctx, key.ID) },
				func() (*service.APIKey, error) { return repo.GetByKey(ctx, key.Key) },
				func() (*service.APIKey, error) { return repo.GetByKeyForAuth(ctx, key.Key) },
			} {
				loaded, err := load()
				require.Error(t, err, "%s=%s", field, value)
				require.Nil(t, loaded)
			}
			_, _, err = repo.ListByUserID(ctx, user.ID, pagination.PaginationParams{Page: 1, PageSize: 10}, service.APIKeyListFilters{})
			require.Error(t, err)
		}
	}
	_, err := repo.sql.ExecContext(ctx, `UPDATE api_keys SET extra = '{}' WHERE id = $1`, key.ID)
	require.NoError(t, err)
	loaded, err := repo.GetByKeyForAuth(ctx, key.Key)
	require.NoError(t, err)
	require.True(t, loaded.RequestLimitsLoaded)
	require.Zero(t, loaded.ConcurrencyLimit)
	require.Zero(t, loaded.RPMLimit)
}

func TestDecodeAPIKeyModelAllowlist(t *testing.T) {
	for _, raw := range []string{`{}`, `{"other":1}`, `{"model_allowlist":{"enabled":false,"models":[]}}`} {
		got, err := decodeAPIKeyModelAllowlist([]byte(raw))
		require.NoError(t, err, raw)
		require.Equal(t, &service.APIKeyModelAllowlist{Models: []string{}}, got)
	}
	got, err := decodeAPIKeyModelAllowlist([]byte(`{"model_allowlist":{"enabled":true,"models":[" models/gemini-pro ","gemini-pro","GPT-X"]}}`))
	require.NoError(t, err)
	require.Equal(t, []string{"models/gemini-pro", "gemini-pro", "GPT-X"}, got.Models)
	for _, raw := range []string{
		``, `null`, `[]`, `{"model_allowlist":null}`, `{"model_allowlist":[]}`,
		`{"model_allowlist":{}}`, `{"model_allowlist":{"models":["allowed"]}}`,
		`{"model_allowlist":{"enabled":false}}`, `{"model_allowlist":{"enabled":true}}`,
		`{"model_allowlist":{"enabled":"true","models":["allowed"]}}`,
		`{"model_allowlist":{"enabled":false,"models":"allowed"}}`,
		`{"model_allowlist":{"enabled":null,"models":[]}}`, `{"model_allowlist":{"enabled":false,"models":null}}`,
		`{"model_allowlist":{"enabled":true,"models":["*"]}}`,
		`{"model_allowlist":{"enabled":false,"models":["gpt-*"]}}`,
		`{"model_allowlist":{"enabled":true,"models":[""]}}`,
		`{"model_allowlist":{"enabled":true,"models":[null]}}`,
	} {
		_, err := decodeAPIKeyModelAllowlist([]byte(raw))
		require.Error(t, err, raw)
	}
}

func TestAPIKeyExtraRoundTripAndPatch(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "key-extra-roundtrip@test.com")
	key := &service.APIKey{
		UserID: user.ID, Key: "sk-extra-roundtrip", Name: "original", Status: service.StatusActive,
		QuotaUsed:        12,
		ConcurrencyLimit: 3, RPMLimit: 120,
		ModelAllowlist: &service.APIKeyModelAllowlist{Enabled: true, Models: []string{" models/gemini-pro ", "models/gemini-pro"}},
	}
	require.NoError(t, repo.Create(ctx, key))
	require.Equal(t, []string{"models/gemini-pro"}, key.ModelAllowlist.Models)
	_, err := repo.sql.ExecContext(ctx, `UPDATE api_keys SET extra = json_set(extra, '$.other', json('{"preserved":true}')) WHERE id = $1`, key.ID)
	require.NoError(t, err)
	for _, load := range []func() (*service.APIKey, error){
		func() (*service.APIKey, error) { return repo.GetByID(ctx, key.ID) },
		func() (*service.APIKey, error) { return repo.GetByKey(ctx, key.Key) },
		func() (*service.APIKey, error) { return repo.GetByKeyForAuth(ctx, key.Key) },
	} {
		loaded, err := load()
		require.NoError(t, err)
		require.Equal(t, key.ModelAllowlist, loaded.ModelAllowlist)
		require.True(t, loaded.RequestLimitsLoaded)
		require.Equal(t, 3, loaded.ConcurrencyLimit)
		require.Equal(t, 120, loaded.RPMLimit)
		require.True(t, loaded.ModelAllowlist.Allows("models/gemini-pro"))
		require.False(t, loaded.ModelAllowlist.Allows("gemini-pro"))
	}
	key.Name = "renamed"
	key.ModelAllowlist = &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"GPT-X"}}
	require.NoError(t, repo.Update(ctx, key, service.APIKeyUpdateFields{Name: true, ModelAllowlist: true}))
	rows, err := repo.sql.QueryContext(ctx, `SELECT extra FROM api_keys WHERE id = $1`, key.ID)
	require.NoError(t, err)
	require.True(t, rows.Next())
	var raw string
	require.NoError(t, rows.Scan(&raw))
	require.NoError(t, rows.Close())
	require.JSONEq(t, `{"other":{"preserved":true},"model_allowlist":{"enabled":true,"models":["GPT-X"]},"concurrency_limit":3,"rpm_limit":120}`, raw)

	// Editing ordinary fields does not write a stale model configuration or usage.
	key.ModelAllowlist = nil
	key.QuotaUsed = 0
	key.Name = "name only"
	require.NoError(t, repo.Update(ctx, key, service.APIKeyUpdateFields{Name: true}))
	loaded, err := repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.Equal(t, []string{"GPT-X"}, loaded.ModelAllowlist.Models)
	require.Equal(t, float64(12), loaded.QuotaUsed)
	loaded.ModelAllowlist = &service.APIKeyModelAllowlist{}
	require.NoError(t, repo.Update(ctx, loaded, service.APIKeyUpdateFields{ModelAllowlist: true}))
	require.False(t, loaded.ModelAllowlist.Enabled)
	require.Empty(t, loaded.ModelAllowlist.Models)
}

type apiKeyExtraCountingExecutor struct {
	sqlExecutor
	reads int
}

func (e *apiKeyExtraCountingExecutor) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "SELECT id, extra FROM api_keys") {
		e.reads++
	}
	return e.sqlExecutor.QueryContext(ctx, query, args...)
}

func TestAPIKeyExtraManagementListsBatchLoad(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "key-extra-list@test.com")
	group, err := client.Group.Create().SetName("key-extra-list").Save(ctx)
	require.NoError(t, err)
	for _, name := range []string{"one", "two", "three"} {
		require.NoError(t, repo.Create(ctx, &service.APIKey{
			UserID: user.ID, Key: "sk-extra-list-" + name, Name: name, GroupID: &group.ID, Status: service.StatusActive,
			ConcurrencyLimit: 4, RPMLimit: 25,
		}))
	}
	counter := &apiKeyExtraCountingExecutor{sqlExecutor: repo.sql}
	repo.sql = counter
	params := pagination.PaginationParams{Page: 1, PageSize: 2}
	for _, load := range []func() ([]service.APIKey, error){
		func() ([]service.APIKey, error) {
			keys, _, err := repo.ListByUserID(ctx, user.ID, params, service.APIKeyListFilters{})
			return keys, err
		},
		func() ([]service.APIKey, error) {
			return repo.ListAllByUserID(ctx, user.ID, service.APIKeyListFilters{})
		},
		func() ([]service.APIKey, error) {
			keys, _, err := repo.ListByGroupID(ctx, group.ID, params)
			return keys, err
		},
		func() ([]service.APIKey, error) { return repo.SearchAPIKeys(ctx, user.ID, "", 2) },
	} {
		before := counter.reads
		keys, err := load()
		require.NoError(t, err)
		require.NotEmpty(t, keys)
		require.Equal(t, 1, counter.reads-before)
		for _, key := range keys {
			require.Equal(t, &service.APIKeyModelAllowlist{Models: []string{}}, key.ModelAllowlist)
			require.True(t, key.RequestLimitsLoaded)
			require.Equal(t, 4, key.ConcurrencyLimit)
			require.Equal(t, 25, key.RPMLimit)
		}
	}
}

func TestAPIKeyExtraFailuresDoNotAllowAuthentication(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "key-extra-errors@test.com")
	key := &service.APIKey{UserID: user.ID, Key: "sk-extra-errors", Name: "errors", Status: service.StatusActive}
	require.NoError(t, repo.Create(ctx, key))
	for _, raw := range []string{
		`{"model_allowlist":{"enabled":true,"models":[]}}`,
		`{"model_allowlist":{"models":["allowed"]}}`,
		`{"model_allowlist":{"enabled":false}}`,
		`{"model_allowlist":{}}`,
		`{"model_allowlist":{"enabled":"false","models":[]}}`,
		`{"model_allowlist":{"enabled":false,"models":"allowed"}}`,
	} {
		_, err := repo.sql.ExecContext(ctx, `UPDATE api_keys SET extra = $1 WHERE id = $2`, raw, key.ID)
		require.NoError(t, err)
		loaded, err := repo.GetByKeyForAuth(ctx, key.Key)
		require.Error(t, err, raw)
		require.Nil(t, loaded)
	}
	require.Error(t, hydrateAPIKeyExtras(ctx, nil, key))
	require.ErrorIs(t, hydrateAPIKeyExtras(ctx, repo.sql, &service.APIKey{ID: key.ID + 1000}), service.ErrAPIKeyNotFound)
	require.NoError(t, repo.Delete(ctx, key.ID))
	require.ErrorIs(t, hydrateAPIKeyExtras(ctx, repo.sql, key), service.ErrAPIKeyNotFound)
	_, err := repo.sql.ExecContext(ctx, `ALTER TABLE api_keys DROP COLUMN extra`)
	require.NoError(t, err)
	require.Error(t, hydrateAPIKeyExtras(ctx, repo.sql, key))
}

func TestAPIKeyExtraJointWritesRollback(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "key-extra-rollback@test.com")
	key := &service.APIKey{UserID: user.ID, Key: "sk-extra-rollback", Name: "before", Status: service.StatusActive}
	require.NoError(t, repo.Create(ctx, key))
	_, err := repo.sql.ExecContext(ctx, `CREATE TRIGGER reject_key_extra BEFORE UPDATE OF extra ON api_keys BEGIN SELECT RAISE(ABORT, 'extra rejected'); END`)
	require.NoError(t, err)
	key.Name = "after"
	key.ModelAllowlist = &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"gpt-x"}}
	require.Error(t, repo.Update(ctx, key, service.APIKeyUpdateFields{Name: true, ModelAllowlist: true}))
	loaded, err := repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.Equal(t, "before", loaded.Name)
	require.False(t, loaded.ModelAllowlist.Enabled)
	before, err := repo.CountByUserID(ctx, user.ID)
	require.NoError(t, err)
	key.ID = 0
	key.Key = "sk-extra-create-rollback"
	require.Error(t, repo.Create(ctx, key))
	after, err := repo.CountByUserID(ctx, user.ID)
	require.NoError(t, err)
	require.Equal(t, before, after)
}
