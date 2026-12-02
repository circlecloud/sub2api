package repository

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestOpenAIImagePreuploadStore(t *testing.T) {
	ctx := context.Background()
	rdb := newOpenAIImagePreuploadStoreTestRedis(t)
	store := NewOpenAIImagePreuploadStore(rdb)

	t.Run("uploading writes session and ref json with ttl", func(t *testing.T) {
		require.NoError(t, rdb.FlushDB(ctx).Err())

		ttl := 5 * time.Second
		session := service.OpenAIImagePreuploadSession{
			ID:      "ipu_uploading",
			Owner:   "user:42",
			Account: "openai-account:7",
		}
		files := []service.OpenAIImagePreuploadFile{
			{
				RefID: "imgref_uploading_1",
				Metadata: map[string]any{
					"filename":     "cat.png",
					"image_base64": "should-not-persist",
					"image_bytes":  []byte("raw"),
				},
			},
			{RefID: "imgref_uploading_2", Metadata: map[string]any{"filename": "dog.png"}},
		}

		require.NoError(t, store.StoreUploading(ctx, session, files, ttl))

		sessionKey := "openai:image_preupload:session:ipu_uploading"
		refKey := "openai:image_preupload:ref:imgref_uploading_1"
		assertOpenAIImagePreuploadTTL(t, rdb, sessionKey, ttl)
		assertOpenAIImagePreuploadTTL(t, rdb, refKey, ttl)

		sessionJSON := readOpenAIImagePreuploadJSON(t, rdb, sessionKey)
		require.Equal(t, "user:42", sessionJSON["owner"])
		require.Equal(t, "openai-account:7", sessionJSON["account"])
		require.Equal(t, service.OpenAIImagePreuploadStatusUploading, sessionJSON["status"])
		require.ElementsMatch(t, []any{"imgref_uploading_1", "imgref_uploading_2"}, sessionJSON["ref_ids"])
		require.NotContains(t, sessionJSON, "image_bytes")
		require.NotContains(t, sessionJSON, "image_base64")

		refJSON := readOpenAIImagePreuploadJSON(t, rdb, refKey)
		require.Equal(t, map[string]any{
			"owner":            "user:42",
			"account":          "openai-account:7",
			"upstream_file_id": "",
			"metadata":         map[string]any{"filename": "cat.png"},
			"status":           service.OpenAIImagePreuploadStatusUploading,
			"expires":          refJSON["expires"],
		}, refJSON)
		require.NotContains(t, refJSON, "ref_id")
		require.NotContains(t, refJSON, "image_bytes")
		require.NotContains(t, refJSON, "image_base64")
	})

	t.Run("ready refreshes session and refs then reads by ref ids", func(t *testing.T) {
		require.NoError(t, rdb.FlushDB(ctx).Err())

		require.NoError(t, store.StoreUploading(ctx,
			service.OpenAIImagePreuploadSession{ID: "ipu_ready", Owner: "user:99", Account: "openai-account:3"},
			[]service.OpenAIImagePreuploadFile{
				{RefID: "imgref_ready_2", Metadata: map[string]any{"filename": "two.png"}},
				{RefID: "imgref_ready_1", Metadata: map[string]any{"filename": "one.png"}},
			},
			5*time.Second,
		))

		readyTTL := 7 * time.Second
		uploaded := []service.OpenAIImagePreuploadUploadedFile{
			{RefID: "imgref_ready_1", UpstreamFileID: "file-upstream-1", Metadata: map[string]any{"width": float64(1024)}},
			{RefID: "imgref_ready_2", UpstreamFileID: "file-upstream-2", Metadata: map[string]any{"width": float64(2048)}},
		}
		require.NoError(t, store.StoreReady(ctx, "ipu_ready", uploaded, readyTTL))

		sessionJSON := readOpenAIImagePreuploadJSON(t, rdb, "openai:image_preupload:session:ipu_ready")
		require.Equal(t, service.OpenAIImagePreuploadStatusReady, sessionJSON["status"])
		assertOpenAIImagePreuploadTTL(t, rdb, "openai:image_preupload:session:ipu_ready", readyTTL)

		files, err := store.GetFilesByRefIDs(ctx, []string{"imgref_ready_2", "imgref_ready_1"})
		require.NoError(t, err)
		require.Len(t, files, 2)
		require.Equal(t, "imgref_ready_2", files[0].RefID)
		require.Equal(t, "file-upstream-2", files[0].UpstreamFileID)
		require.Equal(t, service.OpenAIImagePreuploadStatusReady, files[0].Status)
		require.Equal(t, map[string]any{"width": float64(2048)}, files[0].Metadata)
		require.Equal(t, "imgref_ready_1", files[1].RefID)
		require.Equal(t, "file-upstream-1", files[1].UpstreamFileID)
		require.Equal(t, service.OpenAIImagePreuploadStatusReady, files[1].Status)
		assertOpenAIImagePreuploadTTL(t, rdb, "openai:image_preupload:ref:imgref_ready_1", readyTTL)
		assertOpenAIImagePreuploadTTL(t, rdb, "openai:image_preupload:ref:imgref_ready_2", readyTTL)
	})

	t.Run("failed refreshes session and all refs with error message", func(t *testing.T) {
		require.NoError(t, rdb.FlushDB(ctx).Err())

		require.NoError(t, store.StoreUploading(ctx,
			service.OpenAIImagePreuploadSession{ID: "ipu_failed", Owner: "user:77", Account: "openai-account:5"},
			[]service.OpenAIImagePreuploadFile{
				{RefID: "imgref_failed_1", Metadata: map[string]any{"filename": "bad.png"}},
				{RefID: "imgref_failed_2", Metadata: map[string]any{"filename": "worse.png"}},
			},
			5*time.Second,
		))

		failedTTL := 9 * time.Second
		require.NoError(t, store.StoreFailed(ctx, "ipu_failed", "upstream rejected image", failedTTL))

		sessionJSON := readOpenAIImagePreuploadJSON(t, rdb, "openai:image_preupload:session:ipu_failed")
		require.Equal(t, service.OpenAIImagePreuploadStatusFailed, sessionJSON["status"])
		require.Equal(t, "upstream rejected image", sessionJSON["error_message"])
		assertOpenAIImagePreuploadTTL(t, rdb, "openai:image_preupload:session:ipu_failed", failedTTL)

		for _, refID := range []string{"imgref_failed_1", "imgref_failed_2"} {
			refJSON := readOpenAIImagePreuploadJSON(t, rdb, "openai:image_preupload:ref:"+refID)
			require.Equal(t, service.OpenAIImagePreuploadStatusFailed, refJSON["status"])
			require.Equal(t, "upstream rejected image", refJSON["error_message"])
			assertOpenAIImagePreuploadTTL(t, rdb, "openai:image_preupload:ref:"+refID, failedTTL)
		}
	})

	t.Run("missing ref returns explicit not found and invalid ttl is rejected", func(t *testing.T) {
		require.NoError(t, rdb.FlushDB(ctx).Err())

		err := store.StoreUploading(ctx,
			service.OpenAIImagePreuploadSession{ID: "ipu_bad_ttl", Owner: "user:1", Account: "openai-account:1"},
			[]service.OpenAIImagePreuploadFile{{RefID: "imgref_bad_ttl"}},
			0,
		)
		require.Error(t, err)
		exists, existsErr := rdb.Exists(ctx, "openai:image_preupload:session:ipu_bad_ttl", "openai:image_preupload:ref:imgref_bad_ttl").Result()
		require.NoError(t, existsErr)
		require.Zero(t, exists)

		_, err = store.GetFilesByRefIDs(ctx, []string{"imgref_missing"})
		require.ErrorIs(t, err, service.ErrOpenAIImagePreuploadNotFound)
		require.True(t, errors.Is(err, service.ErrOpenAIImagePreuploadNotFound))
		require.Contains(t, err.Error(), "imgref_missing")
	})
}

func newOpenAIImagePreuploadStoreTestRedis(t *testing.T) *redis.Client {
	t.Helper()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	require.NoError(t, rdb.Ping(context.Background()).Err())
	t.Cleanup(func() {
		_ = rdb.Close()
	})
	return rdb
}

func readOpenAIImagePreuploadJSON(t *testing.T, rdb *redis.Client, key string) map[string]any {
	t.Helper()

	raw, err := rdb.Get(context.Background(), key).Result()
	require.NoError(t, err)

	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &out))
	return out
}

func assertOpenAIImagePreuploadTTL(t *testing.T, rdb *redis.Client, key string, max time.Duration) {
	t.Helper()

	ttl, err := rdb.PTTL(context.Background(), key).Result()
	require.NoError(t, err)
	require.Greater(t, ttl, 0*time.Millisecond, "key %s must have a positive ttl", key)
	require.LessOrEqual(t, ttl, max, "key %s ttl should not exceed caller-provided ttl", key)
}
