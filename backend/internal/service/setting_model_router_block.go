package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"
)

const modelRouterBlockCacheTTL = 60 * time.Second
const modelRouterBlockErrorTTL = 5 * time.Second

type cachedModelRouterBlock struct {
	snapshot  *ModelRouterBlockSnapshot
	expiresAt time.Time
}

// GetOpenAIModelRouterBlockSnapshot is called once per upstream attempt/WS turn.
// Each returned snapshot remains immutable across subsequent configuration saves.
func (s *SettingService) GetOpenAIModelRouterBlockSnapshot(ctx context.Context) *ModelRouterBlockSnapshot {
	if s == nil || s.settingRepo == nil {
		return &ModelRouterBlockSnapshot{}
	}
	if cached := s.modelRouterBlockCache.Load(); cached != nil && time.Now().Before(cached.expiresAt) {
		return cached.snapshot
	}
	value, _, _ := s.modelRouterBlockSF.Do(SettingKeyOpenAIModelRouterBlock, func() (any, error) {
		previous := s.modelRouterBlockCache.Load()
		if previous != nil && time.Now().Before(previous.expiresAt) {
			return previous.snapshot, nil
		}
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		raw, err := s.settingRepo.GetValue(dbCtx, SettingKeyOpenAIModelRouterBlock)
		config := OpenAIModelRouterBlockConfig{}
		if errors.Is(err, ErrSettingNotFound) {
			err = nil
		} else if err == nil {
			err = json.Unmarshal([]byte(raw), &config)
		}
		var snapshot *ModelRouterBlockSnapshot
		if err == nil {
			snapshot, err = CompileOpenAIModelRouterBlock(config)
		}
		ttl := modelRouterBlockCacheTTL
		if err != nil {
			slog.Error("[Setting] openai_model_router_block refresh failed; retaining last valid snapshot", "error", err)
			ttl = modelRouterBlockErrorTTL
			snapshot = &ModelRouterBlockSnapshot{}
			if previous != nil {
				snapshot = previous.snapshot
			}
		}
		next := &cachedModelRouterBlock{snapshot: snapshot, expiresAt: time.Now().Add(ttl)}
		// A save that completed while the DB read was in flight takes precedence.
		if !s.modelRouterBlockCache.CompareAndSwap(previous, next) {
			return s.modelRouterBlockCache.Load().snapshot, nil
		}
		return snapshot, nil
	})
	return value.(*ModelRouterBlockSnapshot)
}

func (s *SettingService) refreshModelRouterBlockCache(config OpenAIModelRouterBlockConfig) {
	snapshot, err := CompileOpenAIModelRouterBlock(config)
	if err != nil {
		slog.Error("[Setting] openai_model_router_block cache update rejected", "error", err)
		return
	}
	s.modelRouterBlockCache.Store(&cachedModelRouterBlock{snapshot: snapshot, expiresAt: time.Now().Add(modelRouterBlockCacheTTL)})
}
