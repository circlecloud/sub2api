package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestKiroFreePreference_ConfiguredCatalogModel(t *testing.T) {
	ctx := context.Background()
	settings := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, settings.UpdateKiroSettings(ctx, &KiroSystemSettings{
		CreditUSDRate: 0.04, DefaultRegion: "us-east-1", FreeModelIDs: []string{"claude-sonnet-5.5"}, PaidModelIDs: []string{"paid-model"},
	}))
	free := Account{ID: 1, Platform: PlatformKiro, Status: StatusActive, Schedulable: true, Extra: map[string]any{"kiro_subscription_title": "KIRO FREE"}}
	paid := Account{ID: 2, Platform: PlatformKiro, Status: StatusActive, Schedulable: true}
	ordered := prioritizeKiroFreeAccountsWhenAvailable(ctx, settings, []Account{paid, free}, "claude-sonnet-5.5")
	require.Equal(t, free.ID, ordered[0].ID)
	require.True(t, kiroFreeAccountCanServeModel(ctx, settings, &free, "claude-sonnet-5.5"))
	free.Credentials = map[string]any{"model_mapping": map[string]any{"alias": "claude-sonnet-5.5"}}
	require.False(t, kiroFreeAccountCanServeModel(ctx, settings, &free, "claude-sonnet-5.5"))
	require.True(t, kiroFreeAccountCanServeModel(ctx, settings, &free, "alias"))
}

func TestPrioritizeKiroFreeAccountsWhenAvailable_PutsFreeFirstAndKeepsPaidFallback(t *testing.T) {
	ctx := context.Background()
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, svc.UpdateKiroSettings(ctx, &KiroSystemSettings{
		CreditUSDRate: 0.08,
		DefaultRegion: "us-east-1",
		FreeModelIDs:  []string{"claude-sonnet-4"},
		PaidModelIDs:  []string{"claude-opus-4.7"},
	}))
	free := Account{
		ID:          1,
		Platform:    PlatformKiro,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Extra: map[string]any{
			"kiro_subscription_title": "KIRO FREE",
			"kiro_credit_remaining":   1.0,
		},
	}
	paid := Account{
		ID:          2,
		Platform:    PlatformKiro,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Extra: map[string]any{
			"kiro_subscription_title": "KIRO POWER",
		},
	}

	prioritized := prioritizeKiroFreeAccountsWhenAvailable(ctx, svc, []Account{paid, free}, "claude-sonnet-4")

	require.Len(t, prioritized, 2)
	require.Equal(t, int64(1), prioritized[0].ID)
	require.Equal(t, int64(2), prioritized[1].ID)
}

func TestPrioritizeKiroFreeAccountsWhenAvailable_UsesFreeAccountEvenWhenCreditSnapshotExhausted(t *testing.T) {
	ctx := context.Background()
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, svc.UpdateKiroSettings(ctx, &KiroSystemSettings{
		CreditUSDRate: 0.08,
		DefaultRegion: "us-east-1",
		FreeModelIDs:  []string{"claude-sonnet-4"},
		PaidModelIDs:  []string{"claude-opus-4.7"},
	}))
	resetAt := time.Now().Add(time.Hour).Format(time.RFC3339)
	freeExhausted := Account{
		ID:          1,
		Platform:    PlatformKiro,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Extra: map[string]any{
			"kiro_subscription_title": "KIRO FREE",
			"kiro_credit_remaining":   0.0,
			"kiro_credit_resets_at":   resetAt,
		},
	}
	paid := Account{
		ID:          2,
		Platform:    PlatformKiro,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Extra: map[string]any{
			"kiro_subscription_title": "KIRO POWER",
		},
	}

	prioritized := prioritizeKiroFreeAccountsWhenAvailable(ctx, svc, []Account{paid, freeExhausted}, "claude-sonnet-4")

	require.Len(t, prioritized, 2)
	require.Equal(t, int64(1), prioritized[0].ID)
	require.Equal(t, int64(2), prioritized[1].ID)
}

func TestPrioritizeKiroFreeAccountsWhenAvailable_LeavesNonKiroOrderUntouched(t *testing.T) {
	ctx := context.Background()
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	accounts := []Account{
		{ID: 10, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, Concurrency: 1},
		{ID: 11, Platform: PlatformAnthropic, Status: StatusActive, Schedulable: true, Concurrency: 1},
	}

	prioritized := prioritizeKiroFreeAccountsWhenAvailable(ctx, svc, accounts, "claude-sonnet-4")

	require.Len(t, prioritized, 2)
	require.Equal(t, int64(10), prioritized[0].ID)
	require.Equal(t, int64(11), prioritized[1].ID)
}

func TestPrioritizeKiroFreeAccountsWhenAvailable_KeepsOriginalOrderForPaidOnlyModel(t *testing.T) {
	ctx := context.Background()
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, svc.UpdateKiroSettings(ctx, &KiroSystemSettings{
		CreditUSDRate: 0.08,
		DefaultRegion: "us-east-1",
		FreeModelIDs:  []string{"claude-sonnet-4"},
		PaidModelIDs:  []string{"claude-opus-4.7"},
	}))
	free := Account{
		ID:          1,
		Platform:    PlatformKiro,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Extra: map[string]any{
			"kiro_subscription_title": "KIRO FREE",
			"kiro_credit_remaining":   1.0,
		},
	}
	paid := Account{
		ID:          2,
		Platform:    PlatformKiro,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Extra: map[string]any{
			"kiro_subscription_title": "KIRO POWER",
		},
	}

	prioritized := prioritizeKiroFreeAccountsWhenAvailable(ctx, svc, []Account{paid, free}, "claude-opus-4.7")

	require.Len(t, prioritized, 2)
	require.Equal(t, int64(2), prioritized[0].ID)
	require.Equal(t, int64(1), prioritized[1].ID)
}
