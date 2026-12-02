package repository

import (
	"context"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (c *gatewayCache) openAIImagePreuploadStore() (service.OpenAIImagePreuploadStore, error) {
	if c == nil || c.rdb == nil {
		return nil, errors.New("redis client is nil")
	}
	return NewOpenAIImagePreuploadStore(c.rdb), nil
}

func (c *gatewayCache) StoreUploading(ctx context.Context, session service.OpenAIImagePreuploadSession, files []service.OpenAIImagePreuploadFile, ttl time.Duration) error {
	store, err := c.openAIImagePreuploadStore()
	if err != nil {
		return service.NewOpenAIImagePreuploadStoreUnavailableError(session.ID, err)
	}
	return store.StoreUploading(ctx, session, files, ttl)
}

func (c *gatewayCache) StoreReady(ctx context.Context, sessionID string, uploaded []service.OpenAIImagePreuploadUploadedFile, ttl time.Duration) error {
	store, err := c.openAIImagePreuploadStore()
	if err != nil {
		return service.NewOpenAIImagePreuploadStoreUnavailableError(sessionID, err)
	}
	return store.StoreReady(ctx, sessionID, uploaded, ttl)
}

func (c *gatewayCache) StoreFailed(ctx context.Context, sessionID string, message string, ttl time.Duration) error {
	store, err := c.openAIImagePreuploadStore()
	if err != nil {
		return service.NewOpenAIImagePreuploadStoreUnavailableError(sessionID, err)
	}
	return store.StoreFailed(ctx, sessionID, message, ttl)
}

func (c *gatewayCache) GetFilesByRefIDs(ctx context.Context, refIDs []string) ([]service.OpenAIImagePreuploadFile, error) {
	store, err := c.openAIImagePreuploadStore()
	if err != nil {
		return nil, service.NewOpenAIImagePreuploadStoreUnavailableError("", err)
	}
	return store.GetFilesByRefIDs(ctx, refIDs)
}
