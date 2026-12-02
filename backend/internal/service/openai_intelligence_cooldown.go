package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const intelligenceCooldownPrefix = intelligenceNamespace
const IntelligenceDegradedCooldownReason = "intelligence_degraded"

// IsIntelligenceCooldownScope identifies internal source-specific model entries.
// Admin clients consume IntelligenceModel.Blocked/CooldownUntil instead.
func IsIntelligenceCooldownScope(scope string) bool {
	// Retired scopes stay opaque: they neither enter LM policy nor become
	// ordinary model limits when old persisted account rows are encountered.
	return strings.HasPrefix(scope, intelligenceCooldownPrefix) || strings.HasPrefix(scope, "openai:intelligence:")
}

// IntelligenceCooldownScopePatterns keeps detection-owned state out of generic clears.
func IntelligenceCooldownScopePatterns() []string {
	return []string{intelligenceNamespace + "%", "openai:intelligence:%"}
}

// The existing in-process concurrency budget is complemented by a shared route
// lease. Its TTL includes the parent deadline and a release/persistence margin.
const intelligenceRouteLeaseTTL = IntelligenceManualTimeout + 30*time.Second

type intelligenceRouteLeaseContextKey struct{}
type intelligenceRouteLease struct{ key, owner string }

var (
	errIntelligenceRouteLeaseLost  = errors.New("intelligence route lease lost")
	errIntelligenceRouteLeaseCheck = errors.New("intelligence route lease check failed")
)

func (s *OpenAIIntelligenceService) checkIntelligenceRoute(ctx context.Context) error {
	if err := s.checkIntelligenceLease(ctx, intelligenceRouteLeaseContextKey{}); err != nil {
		return err
	}
	if ctx.Value(intelligenceConditionAccountLeaseKey{}) != nil {
		return s.checkIntelligenceLease(ctx, intelligenceConditionAccountLeaseKey{})
	}
	return nil
}

func (s *OpenAIIntelligenceService) checkIntelligenceLease(ctx context.Context, key any) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	lease, ok := ctx.Value(key).(intelligenceRouteLease)
	if !ok || lease.key == "" || lease.owner == "" || s == nil || s.store == nil || s.store.client == nil {
		return errIntelligenceRouteLeaseCheck
	}
	checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	owner, err := s.store.client.Get(checkCtx, lease.key).Result()
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if errors.Is(err, redis.Nil) || (err == nil && owner != lease.owner) {
		return errIntelligenceRouteLeaseLost
	}
	if err != nil {
		return errIntelligenceRouteLeaseCheck
	}
	return nil
}

func (s *OpenAIIntelligenceService) ownsIntelligenceRoute(ctx context.Context) bool {
	return s.checkIntelligenceRoute(ctx) == nil
}

func intelligenceRouteLeaseKey(t IntelligenceTarget) string {
	return fmt.Sprintf("%slease:%d:%s", intelligencePrefix(t.Engine), t.AccountID, intelligenceHash([]byte(t.Model)))
}

// Aliases of the same upstream route share occupancy, but configuration and
// account/bank identity changes must not inherit a stale run.
func sameIntelligenceRunningRoute(a, b IntelligenceTarget) bool {
	if a.LinkedGroupID != "" || b.LinkedGroupID != "" {
		return a == b
	}
	a.RequestModel, b.RequestModel = "", ""
	a.RuleDigest, b.RuleDigest = "", ""
	return a == b
}

type intelligenceRouteLeaseValue struct {
	TaskID    string             `json:"task_id,omitempty"`
	Source    string             `json:"source,omitempty"`
	Owner     string             `json:"owner"`
	Target    IntelligenceTarget `json:"target"`
	ExpiresAt time.Time          `json:"expires_at"`
}

func (s *OpenAIIntelligenceService) acquireIntelligenceRoute(ctx context.Context, t IntelligenceTarget) (context.Context, func(), bool) {
	ctx, release, ok, _ := s.tryAcquireIntelligenceRoute(ctx, t)
	return ctx, release, ok
}

func (s *OpenAIIntelligenceService) tryAcquireIntelligenceRoute(ctx context.Context, t IntelligenceTarget) (context.Context, func(), bool, error) {
	return s.tryAcquireIntelligenceLease(ctx, t, intelligenceRouteLeaseKey(t), intelligenceRouteLeaseContextKey{})
}

func (s *OpenAIIntelligenceService) tryAcquireIntelligenceLease(ctx context.Context, t IntelligenceTarget, key string, contextKey any) (context.Context, func(), bool, error) {
	if s.store == nil || s.store.client == nil {
		return ctx, nil, false, fmt.Errorf("intelligence Redis unavailable")
	}
	leaseValue := intelligenceRouteLeaseValue{Owner: uuid.NewString(), Target: t, ExpiresAt: time.Now().Add(intelligenceRouteLeaseTTL)}
	if task, _ := ctx.Value(intelligenceTaskKey{}).(*intelligenceTask); task != nil {
		leaseValue.TaskID, leaseValue.Source = task.snapshot.TaskID, task.snapshot.Source
	}
	value, err := json.Marshal(leaseValue)
	if err != nil {
		return ctx, nil, false, err
	}
	owner := string(value)
	lockCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ok, err := s.store.client.SetNX(lockCtx, key, owner, intelligenceRouteLeaseTTL).Result()
	if err != nil || !ok {
		return ctx, nil, false, err
	}
	ctx = context.WithValue(ctx, contextKey, intelligenceRouteLease{key, owner})
	var once sync.Once
	return ctx, func() {
		once.Do(func() {
			releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.store.client.Eval(releaseCtx, `if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end return 0`, []string{key}, owner).Err()
		})
	}, true, nil
}
