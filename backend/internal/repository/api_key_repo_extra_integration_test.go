//go:build integration

package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAPIKeyExtraPostgresJSONB(t *testing.T) {
	ctx := context.Background()
	suffix := time.Now().UnixNano()
	user := mustCreateUser(t, integrationEntClient, &service.User{Email: fmt.Sprintf("key-extra-%d@example.com", suffix), Concurrency: 5})
	repo := newAPIKeyRepositoryWithSQL(integrationEntClient, integrationDB)
	key := &service.APIKey{
		UserID: user.ID, Key: fmt.Sprintf("sk-extra-%d", suffix), Name: "original", Status: service.StatusActive,
		ModelAllowlist:   &service.APIKeyModelAllowlist{Enabled: true, Models: []string{" models/gemini-pro ", "models/gemini-pro"}},
		ConcurrencyLimit: 3, RPMLimit: 40,
	}
	t.Cleanup(func() {
		_, err := integrationDB.ExecContext(ctx, `DELETE FROM auth_cache_invalidation_outbox WHERE cache_key = encode(sha256(convert_to($1, 'UTF8')), 'hex')`, key.Key)
		require.NoError(t, err)
		_, err = integrationDB.ExecContext(ctx, `DELETE FROM api_keys WHERE user_id = $1`, user.ID)
		require.NoError(t, err)
		_, err = integrationDB.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, user.ID)
		require.NoError(t, err)
	})
	require.NoError(t, repo.Create(ctx, key))
	require.Equal(t, []string{"models/gemini-pro"}, key.ModelAllowlist.Models)
	require.True(t, key.ModelAllowlist.Allows("models/gemini-pro"))
	require.False(t, key.ModelAllowlist.Allows("gemini-pro"))
	_, err := integrationDB.ExecContext(ctx, `UPDATE api_keys SET extra = jsonb_set(extra, '{other}', '{"kept":true}'::jsonb) WHERE id = $1`, key.ID)
	require.NoError(t, err)

	key.Name = "updated"
	key.ModelAllowlist = &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"GPT-X"}}
	require.NoError(t, repo.Update(ctx, key, service.APIKeyUpdateFields{Name: true, ModelAllowlist: true}))
	var raw string
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT extra::text FROM api_keys WHERE id = $1`, key.ID).Scan(&raw))
	require.JSONEq(t, `{"other":{"kept":true},"model_allowlist":{"enabled":true,"models":["GPT-X"]},"concurrency_limit":3,"rpm_limit":40}`, raw)
	loaded, err := repo.GetByKeyForAuth(ctx, key.Key)
	require.NoError(t, err)
	require.Equal(t, key.ModelAllowlist, loaded.ModelAllowlist)
	require.True(t, loaded.RequestLimitsLoaded)
	require.Equal(t, 3, loaded.ConcurrencyLimit)
	require.Equal(t, 40, loaded.RPMLimit)
	keys, _, err := repo.ListByUserID(ctx, user.ID, pagination.PaginationParams{Page: 1, PageSize: 10}, service.APIKeyListFilters{})
	require.NoError(t, err)
	require.Len(t, keys, 1)
	require.Equal(t, key.ModelAllowlist, keys[0].ModelAllowlist)

	// Two editors with the same starting snapshot must patch only their own limit.
	stale := *loaded
	loaded.ConcurrencyLimit = 5
	require.NoError(t, repo.Update(ctx, loaded, service.APIKeyUpdateFields{ConcurrencyLimit: true}))
	stale.RPMLimit = 60
	require.NoError(t, repo.Update(ctx, &stale, service.APIKeyUpdateFields{RPMLimit: true}))
	require.Equal(t, 5, stale.ConcurrencyLimit)
	require.Equal(t, 60, stale.RPMLimit)
	stale.Name, stale.ConcurrencyLimit, stale.RPMLimit = "limit rollback", 1, -1
	require.Error(t, repo.Update(ctx, &stale, service.APIKeyUpdateFields{Name: true, ConcurrencyLimit: true, RPMLimit: true}))
	loaded, err = repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.Equal(t, "updated", loaded.Name)
	require.Equal(t, 5, loaded.ConcurrencyLimit)
	require.Equal(t, 60, loaded.RPMLimit)

	// An extra patch failure rolls back the ordinary-column write in the same transaction.
	key.Name = "must rollback"
	key.ModelAllowlist = &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"*"}}
	require.Error(t, repo.Update(ctx, key, service.APIKeyUpdateFields{Name: true, ModelAllowlist: true}))
	loaded, err = repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.Equal(t, "updated", loaded.Name)
	require.Equal(t, []string{"GPT-X"}, loaded.ModelAllowlist.Models)

	loaded.ModelAllowlist = &service.APIKeyModelAllowlist{}
	require.NoError(t, repo.Update(ctx, loaded, service.APIKeyUpdateFields{ModelAllowlist: true}))
	loaded, err = repo.GetByKeyForAuth(ctx, key.Key)
	require.NoError(t, err)
	require.Equal(t, &service.APIKeyModelAllowlist{Models: []string{}}, loaded.ModelAllowlist)
	_, err = integrationDB.ExecContext(ctx, `UPDATE api_keys SET extra = '{"model_allowlist":{"enabled":true,"models":[]}}'::jsonb WHERE id = $1`, key.ID)
	require.NoError(t, err)
	_, err = repo.GetByKeyForAuth(ctx, key.Key)
	require.Error(t, err)
}
