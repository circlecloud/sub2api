package service

import "context"

type APIKeyGroupRouteRepository interface {
	EnableByAPIKeyID(ctx context.Context, apiKeyID int64, groupIDs []int64) error
	DisableByAPIKeyID(ctx context.Context, apiKeyID int64, fallbackGroupID int64) error
	UnbindByAPIKeyID(ctx context.Context, apiKeyID int64) error
	GetByAPIKeyID(ctx context.Context, apiKeyID int64) (*APIKeyGroupRoute, error)
	GetByAPIKeyIDs(ctx context.Context, apiKeyIDs []int64) (map[int64]*APIKeyGroupRoute, error)
	ListAPIKeyIDsByGroupID(ctx context.Context, groupID int64) ([]int64, error)
}
