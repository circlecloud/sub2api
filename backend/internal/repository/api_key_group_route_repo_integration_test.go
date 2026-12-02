//go:build integration

package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAPIKeyGroupRouteRepository_EnableSavesOrderedGroupIDsAndSingleRoute(t *testing.T) {
	ctx := context.Background()
	client, repo, tx := newTestAPIKeyGroupRouteRepository(t)

	user := mustCreateUser(t, client, &service.User{Email: uniqueAPIKeyGroupRouteEmail("enable")})
	first := mustCreateGroup(t, client, &service.Group{Name: uniqueAPIKeyGroupRouteName("first")})
	second := mustCreateGroup(t, client, &service.Group{Name: uniqueAPIKeyGroupRouteName("second")})
	third := mustCreateGroup(t, client, &service.Group{Name: uniqueAPIKeyGroupRouteName("third")})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: uniqueAPIKeyGroupRouteKey("enable"), GroupID: &third.ID})

	require.NoError(t, repo.EnableByAPIKeyID(ctx, key.ID, []int64{second.ID, first.ID, second.ID, third.ID}))
	duplicateRoute, err := repo.GetByAPIKeyID(ctx, key.ID)
	require.NoError(t, err)
	require.Equal(t, []int64{second.ID, first.ID, third.ID}, duplicateRoute.GroupIDs)
	require.Len(t, duplicateRoute.Groups, 3)
	require.Equal(t, second.ID, apiKeyGroupID(t, ctx, tx, key.ID))

	require.NoError(t, repo.EnableByAPIKeyID(ctx, key.ID, []int64{third.ID, first.ID}))

	route, err := repo.GetByAPIKeyID(ctx, key.ID)
	require.NoError(t, err)
	require.NotNil(t, route)
	require.Equal(t, key.ID, route.APIKeyID)
	require.Equal(t, []int64{third.ID, first.ID}, route.GroupIDs)
	require.Len(t, route.Groups, 2)
	require.Equal(t, third.ID, route.Groups[0].ID)
	require.Equal(t, first.ID, route.Groups[1].ID)
	require.False(t, route.CreatedAt.IsZero())
	require.False(t, route.UpdatedAt.IsZero())

	var routeCount int
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM api_key_group_routes WHERE api_key_id = $1", key.ID).Scan(&routeCount))
	require.Equal(t, 1, routeCount)
	require.Equal(t, third.ID, apiKeyGroupID(t, ctx, tx, key.ID))
}

func TestAPIKeyGroupRouteRepository_DisableDeletesRouteAndSyncsFallback(t *testing.T) {
	ctx := context.Background()
	client, repo, tx := newTestAPIKeyGroupRouteRepository(t)

	user := mustCreateUser(t, client, &service.User{Email: uniqueAPIKeyGroupRouteEmail("disable")})
	first := mustCreateGroup(t, client, &service.Group{Name: uniqueAPIKeyGroupRouteName("disable-first")})
	fallback := mustCreateGroup(t, client, &service.Group{Name: uniqueAPIKeyGroupRouteName("disable-fallback")})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: uniqueAPIKeyGroupRouteKey("disable"), GroupID: &first.ID})

	require.NoError(t, repo.EnableByAPIKeyID(ctx, key.ID, []int64{first.ID, fallback.ID}))
	require.NoError(t, repo.DisableByAPIKeyID(ctx, key.ID, fallback.ID))

	route, err := repo.GetByAPIKeyID(ctx, key.ID)
	require.NoError(t, err)
	require.Nil(t, route)
	require.Equal(t, fallback.ID, apiKeyGroupID(t, ctx, tx, key.ID))
}

func TestAPIKeyGroupRouteRepository_UnbindDeletesRouteAndClearsGroupID(t *testing.T) {
	ctx := context.Background()
	client, repo, _ := newTestAPIKeyGroupRouteRepository(t)

	user := mustCreateUser(t, client, &service.User{Email: uniqueAPIKeyGroupRouteEmail("unbind")})
	first := mustCreateGroup(t, client, &service.Group{Name: uniqueAPIKeyGroupRouteName("unbind-first")})
	second := mustCreateGroup(t, client, &service.Group{Name: uniqueAPIKeyGroupRouteName("unbind-second")})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: uniqueAPIKeyGroupRouteKey("unbind"), GroupID: &first.ID})

	require.NoError(t, repo.EnableByAPIKeyID(ctx, key.ID, []int64{first.ID, second.ID}))
	require.NoError(t, repo.UnbindByAPIKeyID(ctx, key.ID))

	route, err := repo.GetByAPIKeyID(ctx, key.ID)
	require.NoError(t, err)
	require.Nil(t, route)
	var groupID *int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT group_id FROM api_keys WHERE id = $1", key.ID).Scan(&groupID))
	require.Nil(t, groupID)
}

func TestAPIKeyGroupRouteRepository_UsesExistingEntTransaction(t *testing.T) {
	ctx := context.Background()
	client, repo, _ := newTestAPIKeyGroupRouteRepository(t)

	user := mustCreateUser(t, client, &service.User{Email: uniqueAPIKeyGroupRouteEmail("outer-tx")})
	first := mustCreateGroup(t, client, &service.Group{Name: uniqueAPIKeyGroupRouteName("outer-tx-first")})
	second := mustCreateGroup(t, client, &service.Group{Name: uniqueAPIKeyGroupRouteName("outer-tx-second")})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: uniqueAPIKeyGroupRouteKey("outer-tx"), GroupID: &first.ID})

	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	txCtx := dbent.NewTxContext(ctx, tx)
	require.NoError(t, repo.EnableByAPIKeyID(txCtx, key.ID, []int64{second.ID, first.ID}))
	require.NoError(t, tx.Rollback())

	route, err := repo.GetByAPIKeyID(ctx, key.ID)
	require.NoError(t, err)
	require.Nil(t, route, "outer transaction rollback must remove the route write")
	require.Equal(t, first.ID, apiKeyGroupID(t, ctx, nil, key.ID))
}

func TestAPIKeyRepository_AfterCommitRunsOnlyWhenOuterTransactionCommits(t *testing.T) {
	ctx := context.Background()
	client, _, _ := newTestAPIKeyGroupRouteRepository(t)
	repo := newAPIKeyRepositoryWithSQL(client, integrationDB)

	t.Run("commit", func(t *testing.T) {
		tx, err := client.Tx(ctx)
		require.NoError(t, err)
		txCtx := dbent.NewTxContext(ctx, tx)
		calls := 0
		repo.AfterCommit(txCtx, func(callbackCtx context.Context) {
			require.Nil(t, dbent.TxFromContext(callbackCtx))
			calls++
		})

		require.Zero(t, calls)
		require.NoError(t, tx.Commit())
		require.Equal(t, 1, calls)
	})

	t.Run("rollback", func(t *testing.T) {
		tx, err := client.Tx(ctx)
		require.NoError(t, err)
		txCtx := dbent.NewTxContext(ctx, tx)
		calls := 0
		repo.AfterCommit(txCtx, func(context.Context) {
			calls++
		})

		require.Zero(t, calls)
		require.NoError(t, tx.Rollback())
		require.Zero(t, calls)
	})
}

func TestAPIKeyRepository_WithTxRollsBackCreateWhenGroupRouteWriteFails(t *testing.T) {
	ctx := context.Background()
	client, routeRepo, _ := newTestAPIKeyGroupRouteRepository(t)
	apiKeyRepo := newAPIKeyRepositoryWithSQL(client, integrationDB)

	user := mustCreateUser(t, client, &service.User{Email: uniqueAPIKeyGroupRouteEmail("create-rollback")})
	group := mustCreateGroup(t, client, &service.Group{Name: uniqueAPIKeyGroupRouteName("create-rollback")})
	key := &service.APIKey{
		UserID:  user.ID,
		Key:     uniqueAPIKeyGroupRouteKey("create-rollback"),
		Name:    "create-before-route-failure",
		GroupID: &group.ID,
		Status:  service.StatusActive,
	}

	err := apiKeyRepo.WithTx(ctx, func(txCtx context.Context) error {
		require.NotNil(t, dbent.TxFromContext(txCtx))
		require.NoError(t, apiKeyRepo.Create(txCtx, key))
		return routeRepo.EnableByAPIKeyID(txCtx, key.ID, []int64{1 << 62})
	})
	require.Error(t, err)

	exists, err := apiKeyRepo.ExistsByKey(ctx, key.Key)
	require.NoError(t, err)
	require.False(t, exists, "route failure must roll back the created API key")
	route, err := routeRepo.GetByAPIKeyID(ctx, key.ID)
	require.NoError(t, err)
	require.Nil(t, route)
}

func TestAPIKeyRepository_WithTxRollsBackMainAndRouteUpdatesWhenGroupRouteWriteFails(t *testing.T) {
	ctx := context.Background()
	client, routeRepo, _ := newTestAPIKeyGroupRouteRepository(t)
	apiKeyRepo := newAPIKeyRepositoryWithSQL(client, integrationDB)

	user := mustCreateUser(t, client, &service.User{Email: uniqueAPIKeyGroupRouteEmail("update-rollback")})
	first := mustCreateGroup(t, client, &service.Group{Name: uniqueAPIKeyGroupRouteName("update-rollback-first")})
	second := mustCreateGroup(t, client, &service.Group{Name: uniqueAPIKeyGroupRouteName("update-rollback-second")})
	key := mustCreateApiKey(t, client, &service.APIKey{
		UserID:  user.ID,
		Key:     uniqueAPIKeyGroupRouteKey("update-rollback"),
		Name:    "before-route-failure",
		GroupID: &first.ID,
		Status:  service.StatusActive,
	})
	require.NoError(t, routeRepo.EnableByAPIKeyID(ctx, key.ID, []int64{first.ID, second.ID}))

	key.Name = "after-route-failure"
	err := apiKeyRepo.WithTx(ctx, func(txCtx context.Context) error {
		require.NotNil(t, dbent.TxFromContext(txCtx))
		require.NoError(t, apiKeyRepo.Update(txCtx, key, service.APIKeyUpdateFields{Name: true}))
		return routeRepo.EnableByAPIKeyID(txCtx, key.ID, []int64{1 << 62})
	})
	require.Error(t, err)

	persisted, err := apiKeyRepo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.Equal(t, "before-route-failure", persisted.Name, "route failure must roll back the main-record update")
	persistedRoute, err := routeRepo.GetByAPIKeyID(ctx, key.ID)
	require.NoError(t, err)
	require.NotNil(t, persistedRoute)
	require.Equal(t, []int64{first.ID, second.ID}, persistedRoute.GroupIDs, "route upsert must roll back with the main record")
}

func TestAPIKeyGroupRouteRepository_EnableEmptyGroupIDsReturnsError(t *testing.T) {
	ctx := context.Background()
	client, repo, _ := newTestAPIKeyGroupRouteRepository(t)

	user := mustCreateUser(t, client, &service.User{Email: uniqueAPIKeyGroupRouteEmail("empty")})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: uniqueAPIKeyGroupRouteKey("empty")})

	require.Error(t, repo.EnableByAPIKeyID(ctx, key.ID, nil))
	require.Error(t, repo.EnableByAPIKeyID(ctx, key.ID, []int64{0, -1}))
}

func TestAPIKeyGroupRouteRepository_GetByAPIKeyIDNoRowsReturnsNil(t *testing.T) {
	ctx := context.Background()
	client, repo, _ := newTestAPIKeyGroupRouteRepository(t)

	user := mustCreateUser(t, client, &service.User{Email: uniqueAPIKeyGroupRouteEmail("missing")})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: uniqueAPIKeyGroupRouteKey("missing")})

	route, err := repo.GetByAPIKeyID(ctx, key.ID)
	require.NoError(t, err)
	require.Nil(t, route)
}

func TestAPIKeyGroupRouteRepository_GetByAPIKeyIDsReturnsOnlyRoutes(t *testing.T) {
	ctx := context.Background()
	client, repo, _ := newTestAPIKeyGroupRouteRepository(t)

	user := mustCreateUser(t, client, &service.User{Email: uniqueAPIKeyGroupRouteEmail("batch")})
	first := mustCreateGroup(t, client, &service.Group{Name: uniqueAPIKeyGroupRouteName("batch-first")})
	second := mustCreateGroup(t, client, &service.Group{Name: uniqueAPIKeyGroupRouteName("batch-second")})
	withRoute := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: uniqueAPIKeyGroupRouteKey("batch-with")})
	withoutRoute := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: uniqueAPIKeyGroupRouteKey("batch-without")})

	require.NoError(t, repo.EnableByAPIKeyID(ctx, withRoute.ID, []int64{second.ID, first.ID}))

	routes, err := repo.GetByAPIKeyIDs(ctx, []int64{withRoute.ID, withoutRoute.ID})
	require.NoError(t, err)
	require.Len(t, routes, 1)
	require.Equal(t, []int64{second.ID, first.ID}, routes[withRoute.ID].GroupIDs)
	require.Len(t, routes[withRoute.ID].Groups, 2)
	require.Equal(t, second.ID, routes[withRoute.ID].Groups[0].ID)
}

func TestAPIKeyGroupRouteRepository_ListAPIKeyIDsByGroupID(t *testing.T) {
	ctx := context.Background()
	client, repo, _ := newTestAPIKeyGroupRouteRepository(t)

	user := mustCreateUser(t, client, &service.User{Email: uniqueAPIKeyGroupRouteEmail("list")})
	shared := mustCreateGroup(t, client, &service.Group{Name: uniqueAPIKeyGroupRouteName("list-shared")})
	other := mustCreateGroup(t, client, &service.Group{Name: uniqueAPIKeyGroupRouteName("list-other")})
	firstKey := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: uniqueAPIKeyGroupRouteKey("list-first")})
	secondKey := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: uniqueAPIKeyGroupRouteKey("list-second")})
	otherKey := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: uniqueAPIKeyGroupRouteKey("list-other")})

	require.NoError(t, repo.EnableByAPIKeyID(ctx, firstKey.ID, []int64{shared.ID, other.ID}))
	require.NoError(t, repo.EnableByAPIKeyID(ctx, secondKey.ID, []int64{other.ID, shared.ID}))
	require.NoError(t, repo.EnableByAPIKeyID(ctx, otherKey.ID, []int64{other.ID}))

	ids, err := repo.ListAPIKeyIDsByGroupID(ctx, shared.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{firstKey.ID, secondKey.ID}, ids)
}

func newTestAPIKeyGroupRouteRepository(t *testing.T) (*dbent.Client, service.APIKeyGroupRouteRepository, *dbent.Tx) {
	t.Helper()
	cleanupAPIKeyGroupRouteTestData(t)
	client := testEntClient(t)
	groupRepo := NewGroupRepository(client, integrationDB)
	repo := NewAPIKeyGroupRouteRepository(integrationDB, groupRepo)
	return client, repo, nil
}

func uniqueAPIKeyGroupRouteEmail(prefix string) string {
	return fmt.Sprintf("api-key-group-route-%s-%d@example.com", prefix, time.Now().UnixNano())
}

func uniqueAPIKeyGroupRouteName(prefix string) string {
	return fmt.Sprintf("api-key-group-route-%s-%d", prefix, time.Now().UnixNano())
}

func uniqueAPIKeyGroupRouteKey(prefix string) string {
	return fmt.Sprintf("sk-api-key-group-route-%s-%d", prefix, time.Now().UnixNano())
}

func apiKeyGroupID(t *testing.T, ctx context.Context, _ *dbent.Tx, apiKeyID int64) int64 {
	t.Helper()
	var groupID int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT group_id FROM api_keys WHERE id = $1", apiKeyID).Scan(&groupID))
	return groupID
}

func cleanupAPIKeyGroupRouteTestData(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(ctx, "DELETE FROM api_key_group_routes WHERE api_key_id IN (SELECT id FROM api_keys WHERE key LIKE 'sk-api-key-group-route-%')")
		_, _ = integrationDB.ExecContext(ctx, "DELETE FROM api_keys WHERE key LIKE 'sk-api-key-group-route-%'")
		_, _ = integrationDB.ExecContext(ctx, "DELETE FROM user_subscriptions WHERE user_id IN (SELECT id FROM users WHERE email LIKE 'api-key-group-route-%')")
		_, _ = integrationDB.ExecContext(ctx, "DELETE FROM users WHERE email LIKE 'api-key-group-route-%'")
		_, _ = integrationDB.ExecContext(ctx, "DELETE FROM groups WHERE name LIKE 'api-key-group-route-%'")
	})
}
