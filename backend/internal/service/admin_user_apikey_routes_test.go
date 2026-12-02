//go:build unit

package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type adminUserKeysRepoStub struct {
	APIKeyRepository
	keys   []APIKey
	err    error
	params pagination.PaginationParams
	userID int64
}

func (s *adminUserKeysRepoStub) ListByUserID(_ context.Context, userID int64, params pagination.PaginationParams, _ APIKeyListFilters) ([]APIKey, *pagination.PaginationResult, error) {
	s.userID, s.params = userID, params
	return s.keys, &pagination.PaginationResult{Total: 43}, s.err
}

type adminUserRoutesRepoStub struct {
	APIKeyGroupRouteRepository
	routes map[int64]*APIKeyGroupRoute
	err    error
	calls  int
	ids    []int64
}

func (s *adminUserRoutesRepoStub) GetByAPIKeyIDs(_ context.Context, ids []int64) (map[int64]*APIKeyGroupRoute, error) {
	s.calls++
	s.ids = append([]int64(nil), ids...)
	return s.routes, s.err
}

func TestAdminGetUserAPIKeysHydratesRoutes(t *testing.T) {
	route := &APIKeyGroupRoute{GroupIDs: []int64{8, 3}}
	for _, tc := range []struct {
		name     string
		keys     []APIKey
		routes   map[int64]*APIKeyGroupRoute
		noRepo   bool
		listErr  error
		routeErr error
	}{
		{name: "batch preserves pagination and order", keys: []APIKey{{ID: 20}, {ID: 10}, {ID: 30}}, routes: map[int64]*APIKeyGroupRoute{10: route, 20: {GroupIDs: []int64{3, 8}}}},
		{name: "empty list", keys: []APIKey{}},
		{name: "missing routes", keys: []APIKey{{ID: 10}}},
		{name: "repository optional", keys: []APIKey{{ID: 10}}, noRepo: true},
		{name: "route error", keys: []APIKey{{ID: 10}}, routeErr: errors.New("route lookup failed")},
		{name: "list error", listErr: errors.New("list failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyRepo := &adminUserKeysRepoStub{keys: tc.keys, err: tc.listErr}
			routeRepo := &adminUserRoutesRepoStub{routes: tc.routes, err: tc.routeErr}
			svc := &adminServiceImpl{apiKeyRepo: keyRepo}
			if !tc.noRepo {
				svc.groupRouteRepo = routeRepo
			}
			keys, total, err := svc.GetUserAPIKeys(context.Background(), 7, 3, 2, "name", "asc", APIKeyListFilters{})
			require.Equal(t, int64(7), keyRepo.userID)
			require.Equal(t, pagination.PaginationParams{Page: 3, PageSize: 2, SortBy: "name", SortOrder: "asc"}, keyRepo.params)
			if tc.listErr != nil || tc.routeErr != nil {
				expected := tc.listErr
				if expected == nil {
					expected = tc.routeErr
				}
				require.ErrorIs(t, err, expected)
				require.Nil(t, keys)
				require.Zero(t, total)
			} else {
				require.NoError(t, err)
				require.Equal(t, int64(43), total)
				require.Len(t, keys, len(tc.keys))
				for i := range keys {
					require.Equal(t, tc.keys[i].ID, keys[i].ID)
					require.Equal(t, tc.routes[keys[i].ID], keys[i].GroupRoute)
				}
			}
			if len(tc.keys) > 0 && !tc.noRepo && tc.listErr == nil {
				require.Equal(t, 1, routeRepo.calls)
				ids := make([]int64, len(tc.keys))
				for i := range tc.keys {
					ids[i] = tc.keys[i].ID
				}
				require.Equal(t, ids, routeRepo.ids)
			} else {
				require.Zero(t, routeRepo.calls)
			}
		})
	}
}
