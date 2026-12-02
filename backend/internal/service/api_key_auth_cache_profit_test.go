package service

// 投影漏列回归（service 半程）：认证快照 build → L2 JSON 序列化
// → 反序列化 → 还原 apiKey.Group → 请求 ctx → 利润门解析，全链路保真。
// repository 半程（真实 GetByKeyForAuth 投影）见
// internal/repository/api_key_repo_profit_projection_integration_test.go。

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func profitAuthTestAPIKey() *APIKey {
	groupID := int64(50)
	expiresAt := time.Date(2030, time.January, 2, 3, 4, 5, 0, time.UTC)
	dailyLimit := 12.5
	weeklyLimit := 50.0
	monthlyLimit := 150.0
	subscriptionConcurrency := 7
	subscriptionActualCostMultiplier := 0.4
	return &APIKey{
		ID:                  82,
		RequestLimitsLoaded: true,
		UserID:              40,
		Key:                 "sk-profit-auth-roundtrip",
		GroupID:             &groupID,
		Name:                "profit-auth-roundtrip",
		Status:              StatusActive,
		Quota:               120,
		QuotaUsed:           35.5,
		ExpiresAt:           &expiresAt,
		RateLimit5h:         8,
		RateLimit1d:         20,
		RateLimit7d:         80,
		User: &User{
			ID:          40,
			Email:       "profit@test.local",
			Status:      StatusActive,
			Concurrency: 5,
		},
		Group: &Group{
			ID:               groupID,
			Name:             "VIP-roundtrip",
			Platform:         PlatformOpenAI,
			Status:           StatusActive,
			Hydrated:         true,
			RateMultiplier:   0.06,
			SubscriptionType: SubscriptionTypeSubscription,
			Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{
				ResetType:            domain.SubscriptionResetTypeCalendar,
				Concurrency:          &subscriptionConcurrency,
				ActualCostMultiplier: &subscriptionActualCostMultiplier,
			}},
			SubscriptionConcurrency:     7,
			DailyLimitUSD:               &dailyLimit,
			WeeklyLimitUSD:              &weeklyLimit,
			MonthlyLimitUSD:             &monthlyLimit,
			ForceOpenAIFast:             true,
			FreeOpenAIFast:              true,
			MaxReasoningEffort:          "high",
			MaxReasoningEffortOverLimit: "deny",
			ReasoningEffortMappings:     []ReasoningEffortMapping{{From: "xhigh", To: "high", MatchType: "prefix", Model: "gpt-5"}},
			PeakRateEnabled:             false,
			ProfitControlEnabled:        true,
			ProfitMinMargin:             0.2,
			ProfitSafetyBuffer:          0.05,
		},
	}
}

// 快照构建 → L2 JSON 往返 → 还原 → 装门：利润字段必须全程保真，阈值与
// 计费同源（0.06 × (1−0.25) = 0.045）。
func TestAPIKeyAuthSnapshotProfitControlRoundtrip(t *testing.T) {
	svc := &APIKeyService{}
	apiKey := profitAuthTestAPIKey()

	snapshot := svc.snapshotFromAPIKey(context.Background(), apiKey)
	require.NotNil(t, snapshot)
	require.Equal(t, apiKeyAuthSnapshotVersion, snapshot.Version)
	require.GreaterOrEqual(t, snapshot.Version, 20, "v20 起认证快照携带分组长上下文、利润控制与 search/audio/video_model_prices 模型定价字段")
	require.GreaterOrEqual(t, snapshot.Version, 21, "v21 起认证快照携带订阅重置方式")
	require.GreaterOrEqual(t, snapshot.Version, 22, "v22 起认证快照携带分组免费 Fast 开关")
	require.GreaterOrEqual(t, snapshot.Version, 26, "v26 起认证快照携带订阅实际成本倍率")
	require.InDelta(t, 120, snapshot.Quota, 1e-12)
	require.InDelta(t, 35.5, snapshot.QuotaUsed, 1e-12)
	require.NotNil(t, snapshot.ExpiresAt)
	require.Equal(t, apiKey.ExpiresAt.UTC(), snapshot.ExpiresAt.UTC())
	require.InDelta(t, 8, snapshot.RateLimit5h, 1e-12)
	require.InDelta(t, 20, snapshot.RateLimit1d, 1e-12)
	require.InDelta(t, 80, snapshot.RateLimit7d, 1e-12)
	require.NotNil(t, snapshot.Group)
	require.Equal(t, SubscriptionTypeSubscription, snapshot.Group.SubscriptionType)
	require.Equal(t, domain.SubscriptionResetTypeCalendar, snapshot.Group.SubscriptionResetType)
	require.Equal(t, 7, snapshot.Group.SubscriptionConcurrency)
	require.NotNil(t, snapshot.Group.DailyLimitUSD)
	require.InDelta(t, 12.5, *snapshot.Group.DailyLimitUSD, 1e-12)
	require.NotNil(t, snapshot.Group.WeeklyLimitUSD)
	require.InDelta(t, 50, *snapshot.Group.WeeklyLimitUSD, 1e-12)
	require.NotNil(t, snapshot.Group.MonthlyLimitUSD)
	require.InDelta(t, 150, *snapshot.Group.MonthlyLimitUSD, 1e-12)
	require.True(t, snapshot.Group.ForceOpenAIFast)
	require.True(t, snapshot.Group.FreeOpenAIFast)
	require.Equal(t, "high", snapshot.Group.MaxReasoningEffort)
	require.Equal(t, "deny", snapshot.Group.MaxReasoningEffortOverLimit)
	require.Equal(t, []ReasoningEffortMapping{{From: "xhigh", To: "high", MatchType: "prefix", Model: "gpt-5"}}, snapshot.Group.ReasoningEffortMappings)
	require.NotNil(t, snapshot.Group.SubscriptionActualCostMultiplier)
	require.InDelta(t, 0.4, *snapshot.Group.SubscriptionActualCostMultiplier, 1e-12)

	// 模拟 L2 缓存的完整 JSON 往返（与 apiKeyCache.SetAuthCache/GetAuthCache 同构）。
	payload, err := json.Marshal(&APIKeyAuthCacheEntry{Snapshot: snapshot})
	require.NoError(t, err)
	var restored APIKeyAuthCacheEntry
	require.NoError(t, json.Unmarshal(payload, &restored))
	require.NotNil(t, restored.Snapshot)
	require.InDelta(t, 120, restored.Snapshot.Quota, 1e-12)
	require.InDelta(t, 35.5, restored.Snapshot.QuotaUsed, 1e-12)
	require.NotNil(t, restored.Snapshot.ExpiresAt)
	require.Equal(t, apiKey.ExpiresAt.UTC(), restored.Snapshot.ExpiresAt.UTC())
	require.InDelta(t, 8, restored.Snapshot.RateLimit5h, 1e-12)
	require.InDelta(t, 20, restored.Snapshot.RateLimit1d, 1e-12)
	require.InDelta(t, 80, restored.Snapshot.RateLimit7d, 1e-12)
	require.NotNil(t, restored.Snapshot.Group)
	require.Equal(t, SubscriptionTypeSubscription, restored.Snapshot.Group.SubscriptionType)
	require.Equal(t, domain.SubscriptionResetTypeCalendar, restored.Snapshot.Group.SubscriptionResetType)
	require.Equal(t, 7, restored.Snapshot.Group.SubscriptionConcurrency)
	require.NotNil(t, restored.Snapshot.Group.DailyLimitUSD)
	require.InDelta(t, 12.5, *restored.Snapshot.Group.DailyLimitUSD, 1e-12)
	require.NotNil(t, restored.Snapshot.Group.WeeklyLimitUSD)
	require.InDelta(t, 50, *restored.Snapshot.Group.WeeklyLimitUSD, 1e-12)
	require.NotNil(t, restored.Snapshot.Group.MonthlyLimitUSD)
	require.InDelta(t, 150, *restored.Snapshot.Group.MonthlyLimitUSD, 1e-12)
	require.True(t, restored.Snapshot.Group.ForceOpenAIFast)
	require.True(t, restored.Snapshot.Group.FreeOpenAIFast)
	require.Equal(t, "high", restored.Snapshot.Group.MaxReasoningEffort)
	require.Equal(t, "deny", restored.Snapshot.Group.MaxReasoningEffortOverLimit)
	require.Equal(t, []ReasoningEffortMapping{{From: "xhigh", To: "high", MatchType: "prefix", Model: "gpt-5"}}, restored.Snapshot.Group.ReasoningEffortMappings)
	require.NotNil(t, restored.Snapshot.Group.SubscriptionActualCostMultiplier)
	require.InDelta(t, 0.4, *restored.Snapshot.Group.SubscriptionActualCostMultiplier, 1e-12)

	materialized, used, err := svc.applyAuthCacheEntry(apiKey.Key, &restored)
	require.NoError(t, err)
	require.True(t, used)
	require.NotNil(t, materialized)
	require.InDelta(t, 120, materialized.Quota, 1e-12)
	require.InDelta(t, 35.5, materialized.QuotaUsed, 1e-12)
	require.NotNil(t, materialized.ExpiresAt)
	require.Equal(t, apiKey.ExpiresAt.UTC(), materialized.ExpiresAt.UTC())
	require.InDelta(t, 8, materialized.RateLimit5h, 1e-12)
	require.InDelta(t, 20, materialized.RateLimit1d, 1e-12)
	require.InDelta(t, 80, materialized.RateLimit7d, 1e-12)
	require.NotNil(t, materialized.Group)
	require.True(t, materialized.Group.Hydrated)
	require.Equal(t, SubscriptionTypeSubscription, materialized.Group.SubscriptionType)
	require.Equal(t, domain.SubscriptionResetTypeCalendar, materialized.Group.SubscriptionResetType())
	require.NotNil(t, materialized.Group.Extra.Subscription)
	require.Equal(t, domain.SubscriptionResetTypeCalendar, materialized.Group.Extra.Subscription.ResetType)
	require.Equal(t, 7, materialized.Group.SubscriptionConcurrency)
	require.Equal(t, 7, materialized.Group.SubscriptionConcurrencyValue())
	require.NotNil(t, materialized.Group.Extra.Subscription.Concurrency)
	require.Equal(t, 7, *materialized.Group.Extra.Subscription.Concurrency)
	require.NotNil(t, materialized.Group.SubscriptionActualCostMultiplier())
	require.InDelta(t, 0.4, *materialized.Group.SubscriptionActualCostMultiplier(), 1e-12)
	require.NotNil(t, materialized.Group.Extra.Subscription.ActualCostMultiplier)
	require.InDelta(t, 0.4, *materialized.Group.Extra.Subscription.ActualCostMultiplier, 1e-12)
	require.NotNil(t, materialized.Group.DailyLimitUSD)
	require.InDelta(t, 12.5, *materialized.Group.DailyLimitUSD, 1e-12)
	require.NotNil(t, materialized.Group.WeeklyLimitUSD)
	require.InDelta(t, 50, *materialized.Group.WeeklyLimitUSD, 1e-12)
	require.NotNil(t, materialized.Group.MonthlyLimitUSD)
	require.InDelta(t, 150, *materialized.Group.MonthlyLimitUSD, 1e-12)
	require.True(t, materialized.Group.ForceOpenAIFast)
	require.True(t, materialized.Group.FreeOpenAIFast)
	require.Equal(t, "high", materialized.Group.MaxReasoningEffort)
	require.Equal(t, "deny", materialized.Group.MaxReasoningEffortOverLimit)
	require.Equal(t, []ReasoningEffortMapping{{From: "xhigh", To: "high", MatchType: "prefix", Model: "gpt-5"}}, materialized.Group.ReasoningEffortMappings)
	require.True(t, materialized.Group.ProfitControlEnabled)
	require.InDelta(t, 0.2, materialized.Group.ProfitMinMargin, 1e-12)
	require.InDelta(t, 0.05, materialized.Group.ProfitSafetyBuffer, 1e-12)
	require.InDelta(t, 0.06, materialized.Group.RateMultiplier, 1e-12)

	// 中间件语义：materialized.Group 进请求 ctx → 门必须按快照配置装上。
	ctx := context.WithValue(context.Background(), ctxkey.Group, materialized.Group)
	gwSvc := &OpenAIGatewayService{}
	gate := gwSvc.resolveOpenAIProfitControlGate(ctx, materialized.GroupID)
	require.NotNil(t, gate, "还原后的认证分组必须能装门（投影漏列时本断言最先失败）")
	require.InDelta(t, 0.06*(1-0.25), gate.threshold, 1e-12)
}

// 旧版本快照（v16 及更早，无利润字段保真保证）必须被淘汰回源，不得复用。
func TestAPIKeyAuthSnapshotOldVersionEvicted(t *testing.T) {
	svc := &APIKeyService{}
	snapshot := svc.snapshotFromAPIKey(context.Background(), profitAuthTestAPIKey())
	require.NotNil(t, snapshot)
	snapshot.Version = 16

	materialized, used, err := svc.applyAuthCacheEntry("sk-old", &APIKeyAuthCacheEntry{Snapshot: snapshot})
	require.NoError(t, err)
	require.False(t, used, "版本不匹配的缓存条目必须淘汰并回源重建")
	require.Nil(t, materialized)
}
