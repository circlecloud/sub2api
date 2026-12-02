//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestAPIKeyServiceCreateModelAllowlist(t *testing.T) {
	for _, config := range []*APIKeyModelAllowlist{nil, {}, {Enabled: true, Models: []string{" models/gemini-pro ", "models/gemini-pro"}}} {
		gid := int64(1)
		repo := &apiKeyRepoStubForGroupRoute{}
		groups := &groupRepoStubForGroupRoute{groups: map[int64]*Group{1: {ID: 1, Status: StatusActive}}}
		svc := testAPIKeyGroupRouteService(repo, groups, &groupRouteRepoStub{})
		key, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{Name: "models", GroupID: &gid, ModelAllowlist: config})
		require.NoError(t, err)
		require.NotNil(t, key.ModelAllowlist)
		require.Equal(t, key.ModelAllowlist, repo.created.ModelAllowlist)
		if config != nil && config.Enabled {
			require.Equal(t, []string{"models/gemini-pro"}, key.ModelAllowlist.Models)
			key.ModelAllowlist.Models[0] = "changed"
			require.Equal(t, " models/gemini-pro ", config.Models[0])
		} else {
			require.False(t, key.ModelAllowlist.Enabled)
			require.Empty(t, key.ModelAllowlist.Models)
		}
	}
}

func TestAPIKeyServiceRejectsInvalidModelAllowlistBeforePersistence(t *testing.T) {
	svc := &APIKeyService{}
	for _, config := range []*APIKeyModelAllowlist{{Enabled: true}, {Enabled: true, Models: []string{"*"}}, {Models: []string{"gpt-*"}}} {
		_, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{ModelAllowlist: config})
		require.Error(t, err)
		_, err = svc.Update(context.Background(), 1, 7, UpdateAPIKeyRequest{ModelAllowlist: config})
		require.Error(t, err)
	}
}

func TestAPIKeyServiceUpdateModelAllowlistMaskAndOmission(t *testing.T) {
	initial := &APIKeyModelAllowlist{Enabled: true, Models: []string{"gpt-x"}}
	svc, repo := newUpdateFieldsAPIKeyService(&APIKey{ID: 1, UserID: 7, Key: "sk-models", ModelAllowlist: initial})
	name := "renamed"
	key, err := svc.Update(context.Background(), 1, 7, UpdateAPIKeyRequest{Name: &name})
	require.NoError(t, err)
	require.Equal(t, initial, key.ModelAllowlist)
	require.Equal(t, APIKeyUpdateFields{Name: true}, repo.updateFields[0])
	config := &APIKeyModelAllowlist{Enabled: true, Models: []string{" models/gemini-pro ", "models/gemini-pro"}}
	key, err = svc.Update(context.Background(), 1, 7, UpdateAPIKeyRequest{ModelAllowlist: config})
	require.NoError(t, err)
	require.Equal(t, APIKeyUpdateFields{ModelAllowlist: true}, repo.updateFields[1])
	require.Equal(t, []string{"models/gemini-pro"}, key.ModelAllowlist.Models)
	key.ModelAllowlist.Models[0] = "changed"
	require.Equal(t, " models/gemini-pro ", config.Models[0])
	require.Equal(t, "gpt-x", initial.Models[0])
	key, err = svc.Update(context.Background(), 1, 7, UpdateAPIKeyRequest{ModelAllowlist: &APIKeyModelAllowlist{}})
	require.NoError(t, err)
	require.False(t, key.ModelAllowlist.Enabled)
	require.Equal(t, APIKeyUpdateFields{ModelAllowlist: true}, repo.updateFields[2])
}

type modelAllowlistAuthRepo struct {
	APIKeyRepository
	key       *APIKey
	lookups   int
	updateErr error
	callbacks []func(context.Context)
}

type modelAllowlistOuterTx struct{}

func (r *modelAllowlistAuthRepo) GetByID(context.Context, int64) (*APIKey, error) {
	key := *r.key
	key.ModelAllowlist = r.key.ModelAllowlist.Normalize()
	return &key, nil
}
func (r *modelAllowlistAuthRepo) GetByKeyForAuth(ctx context.Context, _ string) (*APIKey, error) {
	r.lookups++
	return r.GetByID(ctx, r.key.ID)
}
func (r *modelAllowlistAuthRepo) Update(_ context.Context, key *APIKey, _ APIKeyUpdateFields) error {
	if r.updateErr != nil {
		return r.updateErr
	}
	copy := *key
	copy.ModelAllowlist = key.ModelAllowlist.Normalize()
	r.key = &copy
	return nil
}
func (r *modelAllowlistAuthRepo) AfterCommit(ctx context.Context, fn func(context.Context)) {
	if ctx.Value(modelAllowlistOuterTx{}) == true {
		r.callbacks = append(r.callbacks, fn)
		return
	}
	fn(ctx)
}

type modelAllowlistAuthCache struct {
	authCacheStub
	entry *APIKeyAuthCacheEntry
}

func (c *modelAllowlistAuthCache) GetAuthCache(context.Context, string) (*APIKeyAuthCacheEntry, error) {
	if c.entry == nil {
		return nil, redis.Nil
	}
	return c.entry, nil
}
func (c *modelAllowlistAuthCache) SetAuthCache(ctx context.Context, key string, entry *APIKeyAuthCacheEntry, ttl time.Duration) error {
	c.entry = entry
	return c.authCacheStub.SetAuthCache(ctx, key, entry, ttl)
}
func (c *modelAllowlistAuthCache) DeleteAuthCache(ctx context.Context, key string) error {
	c.entry = nil
	return c.authCacheStub.DeleteAuthCache(ctx, key)
}

func TestAPIKeyServiceModelAllowlistCacheInvalidatesAfterWriteAndRebuilds(t *testing.T) {
	ctx := context.Background()
	repo := &modelAllowlistAuthRepo{key: &APIKey{
		ID: 1, UserID: 7, Key: "sk-models", User: &User{ID: 7},
		ModelAllowlist: &APIKeyModelAllowlist{Enabled: true, Models: []string{"gpt-x"}},
	}}
	cache := &modelAllowlistAuthCache{}
	svc := NewAPIKeyService(repo, nil, nil, nil, nil, cache, &config.Config{APIKeyAuth: config.APIKeyAuthCacheConfig{L2TTLSeconds: 60}})
	for range 2 {
		key, err := svc.GetByKey(ctx, "sk-models")
		require.NoError(t, err)
		require.True(t, key.ModelAllowlist.Allows("gpt-x"))
	}
	require.Equal(t, 1, repo.lookups, "cache hits must not query the repository")
	_, err := svc.Update(ctx, 1, 7, UpdateAPIKeyRequest{ModelAllowlist: &APIKeyModelAllowlist{Enabled: true, Models: []string{"gemini-pro"}}})
	require.NoError(t, err)
	require.Len(t, cache.deleteAuthKeys, 1)
	require.Nil(t, cache.entry)
	for range 2 {
		key, err := svc.GetByKey(ctx, "sk-models")
		require.NoError(t, err)
		require.True(t, key.ModelAllowlist.Allows("gemini-pro"))
		require.False(t, key.ModelAllowlist.Allows("gpt-x"))
	}
	require.Equal(t, 2, repo.lookups)
	repo.updateErr = errors.New("write failed")
	_, err = svc.Update(ctx, 1, 7, UpdateAPIKeyRequest{ModelAllowlist: &APIKeyModelAllowlist{}})
	require.Error(t, err)
	require.Len(t, cache.deleteAuthKeys, 1)
	require.NotNil(t, cache.entry)
	repo.updateErr = nil

	outer := context.WithValue(ctx, modelAllowlistOuterTx{}, true)
	_, err = svc.Update(outer, 1, 7, UpdateAPIKeyRequest{ModelAllowlist: &APIKeyModelAllowlist{}})
	require.NoError(t, err)
	require.Len(t, cache.deleteAuthKeys, 1, "outer transaction defers invalidation to commit")
	require.Len(t, repo.callbacks, 1)
	repo.callbacks[0](ctx)
	require.Len(t, cache.deleteAuthKeys, 2)
	key, err := svc.GetByKey(ctx, "sk-models")
	require.NoError(t, err)
	require.False(t, key.ModelAllowlist.Enabled)
	require.Equal(t, 3, repo.lookups)
}
