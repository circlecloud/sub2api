package service

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"
)

type modelRouterSchedulingKey struct{}
type modelRouterSchedulingScope struct {
	accountID int64
	model     string
}

// Retain the scheduler's account-mapped key before protocol normalization or
// image-driver model substitution. Nested compatibility forwarders retain it.
func withModelRouterSchedulingModel(ctx context.Context, account *Account, requestedModel string) context.Context {
	if account == nil || account.Platform != PlatformOpenAI || requestedModel == "" {
		return ctx
	}
	if scope, ok := ctx.Value(modelRouterSchedulingKey{}).(modelRouterSchedulingScope); ok && scope.accountID == account.ID {
		return ctx
	}
	return context.WithValue(ctx, modelRouterSchedulingKey{}, modelRouterSchedulingScope{accountID: account.ID, model: account.GetMappedModel(requestedModel)})
}

// newModelRouterBlockCooldown owns one attempt/turn. Only confirmed transport
// blocks call it; pure rule checks and State observers never persist cooldowns.
// modelKey is already mapped for this attempt: do not map it a second time.
func (s *OpenAIGatewayService) newModelRouterBlockCooldown(ctx context.Context, account *Account, snapshot *ModelRouterBlockSnapshot, modelKey string) func(error) {
	if ctx != nil && account != nil {
		if scope, ok := ctx.Value(modelRouterSchedulingKey{}).(modelRouterSchedulingScope); ok && scope.accountID == account.ID {
			modelKey = scope.model
		}
	}
	var once sync.Once
	return func(err error) {
		var blocked *ModelRouterBlockedError
		if !errors.As(err, &blocked) || s == nil || s.accountRepo == nil || account == nil || account.Platform != PlatformOpenAI || snapshot == nil || blocked.cooldown <= 0 || strings.TrimSpace(modelKey) == "" {
			return
		}
		once.Do(func() {
			if ctx == nil {
				ctx = context.Background()
			}
			dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			resetAt := time.Now().Add(blocked.cooldown)
			// The repository additionally preserves a longer deadline atomically,
			// including updates that happened after this account snapshot was read.
			if existing := account.modelRateLimitResetAt(modelKey); existing != nil && existing.After(resetAt) {
				resetAt = *existing
			}
			if writeErr := s.accountRepo.SetModelRateLimit(dbCtx, account.ID, modelKey, resetAt, OpenAIModelRouterBlockCooldownReason); writeErr != nil {
				slog.Warn("OpenAI model router cooldown write failed", "account_id", account.ID, "model", modelKey, "error", writeErr)
			}
		})
	}
}
