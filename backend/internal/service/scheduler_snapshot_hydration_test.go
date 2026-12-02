//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

type snapshotHydrationCache struct {
	snapshot      []*Account
	accounts      map[int64]*Account
	getAccountErr error
}

func (c *snapshotHydrationCache) GetSnapshot(ctx context.Context, bucket SchedulerBucket) ([]*Account, bool, error) {
	return c.snapshot, true, nil
}

func (c *snapshotHydrationCache) CaptureBucketWriteToken(ctx context.Context, bucket SchedulerBucket) (SchedulerBucketWriteToken, error) {
	return SchedulerBucketWriteToken{Bucket: bucket, Epoch: 1}, nil
}

func (c *snapshotHydrationCache) SetSnapshot(ctx context.Context, bucket SchedulerBucket, token SchedulerBucketWriteToken, accounts []Account) error {
	return nil
}

func (c *snapshotHydrationCache) RetireBucket(ctx context.Context, bucket SchedulerBucket) error {
	return nil
}

func (c *snapshotHydrationCache) ReopenBucket(ctx context.Context, bucket SchedulerBucket) (SchedulerBucketWriteToken, error) {
	return SchedulerBucketWriteToken{Bucket: bucket, Epoch: 1}, nil
}

func (c *snapshotHydrationCache) TryAcquireGroupLifecycleLease(context.Context, int64, time.Duration) (SchedulerGroupLifecycleLease, bool, error) {
	return SchedulerGroupLifecycleLease{}, false, nil
}

func (c *snapshotHydrationCache) ReleaseGroupLifecycleLease(context.Context, SchedulerGroupLifecycleLease) error {
	return nil
}

func (c *snapshotHydrationCache) GetAccount(ctx context.Context, accountID int64) (*Account, error) {
	if c.getAccountErr != nil {
		return nil, c.getAccountErr
	}
	if c.accounts == nil {
		return nil, nil
	}
	return c.accounts[accountID], nil
}

func (c *snapshotHydrationCache) SetAccount(ctx context.Context, account *Account) error {
	return nil
}

func (c *snapshotHydrationCache) DeleteAccount(ctx context.Context, accountID int64) error {
	return nil
}

func (c *snapshotHydrationCache) DeleteAccounts(ctx context.Context, accountIDs []int64) error {
	return nil
}

func (c *snapshotHydrationCache) UpdateLastUsed(ctx context.Context, updates map[int64]time.Time) error {
	return nil
}

func (c *snapshotHydrationCache) TryLockBucket(ctx context.Context, bucket SchedulerBucket, ttl time.Duration) (bool, error) {
	return true, nil
}

func (c *snapshotHydrationCache) UnlockBucket(ctx context.Context, bucket SchedulerBucket) error {
	return nil
}

func (c *snapshotHydrationCache) ListBuckets(ctx context.Context) ([]SchedulerBucket, error) {
	return nil, nil
}

func (c *snapshotHydrationCache) GetOutboxWatermark(ctx context.Context) (int64, error) {
	return 0, nil
}

func (c *snapshotHydrationCache) SetOutboxWatermark(ctx context.Context, id int64) error {
	return nil
}

func TestOpenAISelectAccountWithLoadAwareness_HydratesSelectedAccountFromSchedulerSnapshot(t *testing.T) {
	groupID := int64(2)
	cache := &snapshotHydrationCache{
		snapshot: []*Account{
			{
				ID:          1,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Schedulable: true,
				Concurrency: 1,
				Priority:    1,
				Credentials: map[string]any{
					"model_mapping": map[string]any{
						"gpt-4": "gpt-4",
					},
				},
			},
		},
		accounts: map[int64]*Account{
			1: {
				ID:          1,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Schedulable: true,
				Concurrency: 1,
				Priority:    1,
				GroupIDs:    []int64{groupID},
				Credentials: map[string]any{
					"api_key":       "sk-live",
					"model_mapping": map[string]any{"gpt-4": "gpt-4"},
				},
			},
		},
	}

	schedulerSnapshot := NewSchedulerSnapshotService(cache, nil, nil, nil, nil)
	svc := &OpenAIGatewayService{
		schedulerSnapshot: schedulerSnapshot,
		cache:             &stubGatewayCache{},
	}

	selection, err := svc.SelectAccountWithLoadAwareness(context.Background(), &groupID, "", "gpt-4", nil)
	if err != nil {
		t.Fatalf("SelectAccountWithLoadAwareness error: %v", err)
	}
	if selection == nil || selection.Account == nil {
		t.Fatalf("expected selected account")
	}
	if got := selection.Account.GetOpenAIApiKey(); got != "sk-live" {
		t.Fatalf("expected hydrated api key, got %q", got)
	}
}

func TestResolveFreshSchedulableOpenAIAccount_FailsClosedOnAuthoritativeReadFailure(t *testing.T) {
	account := &Account{ID: 1002, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true}
	for _, tt := range []struct {
		name  string
		cache *snapshotHydrationCache
	}{
		{name: "read error", cache: &snapshotHydrationCache{getAccountErr: errors.New("cache unavailable")}},
		{name: "nil account", cache: &snapshotHydrationCache{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc := &OpenAIGatewayService{schedulerSnapshot: NewSchedulerSnapshotService(tt.cache, nil, nil, nil, nil)}
			resolved := svc.resolveFreshSchedulableOpenAIAccount(context.Background(), account, PlatformOpenAI, "gpt-5.1", false, OpenAIEndpointCapabilityResponses)
			if resolved != nil {
				t.Fatalf("expected fail-closed nil account, got %+v", resolved)
			}
		})
	}
}

func TestResolveFreshSchedulableOpenAIAccount_ChecksRequestedModelRuntimeBlock(t *testing.T) {
	account := &Account{ID: 1003, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true}
	cache := &snapshotHydrationCache{accounts: map[int64]*Account{account.ID: account}}
	svc := &OpenAIGatewayService{schedulerSnapshot: NewSchedulerSnapshotService(cache, nil, nil, nil, nil)}
	svc.recordOpenAIAccountModelTransientFailure(account, "gpt-5.1", time.Now())
	svc.recordOpenAIAccountModelTransientFailure(account, "gpt-5.1", time.Now())

	if resolved := svc.resolveFreshSchedulableOpenAIAccount(context.Background(), account, PlatformOpenAI, "gpt-5.1", false, OpenAIEndpointCapabilityResponses); resolved != nil {
		t.Fatalf("expected requested-model runtime block to reject account")
	}
	if resolved := svc.resolveFreshSchedulableOpenAIAccount(context.Background(), account, PlatformOpenAI, "gpt-5.2", false, OpenAIEndpointCapabilityResponses); resolved == nil {
		t.Fatalf("model-scoped runtime block must not reject a different requested model")
	}
}

func TestOpenAINewAcquiredSelectionResult_KeepsFreshAccountWithoutSnapshotHydration(t *testing.T) {
	fresh := &Account{
		ID:          1001,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Concurrency: 7,
		Credentials: map[string]any{"api_key": "db-fresh"},
	}
	cache := &snapshotHydrationCache{
		accounts: map[int64]*Account{
			fresh.ID: {
				ID:          fresh.ID,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Concurrency: 1,
				Credentials: map[string]any{"api_key": "snapshot-stale"},
			},
		},
	}
	svc := &OpenAIGatewayService{
		schedulerSnapshot: NewSchedulerSnapshotService(cache, nil, stubOpenAIAccountRepo{}, nil, nil),
	}
	releaseCalls := 0

	selection, err := svc.newAcquiredSelectionResult(context.Background(), fresh, func() {
		releaseCalls++
	})

	if err != nil {
		t.Fatalf("newAcquiredSelectionResult error: %v", err)
	}
	if selection == nil || selection.Account != fresh {
		t.Fatalf("expected fresh account pointer to be preserved")
	}
	if got := selection.Account.GetOpenAIApiKey(); got != "db-fresh" {
		t.Fatalf("expected fresh api key, got %q", got)
	}
	if selection.Account.Concurrency != 7 {
		t.Fatalf("expected fresh concurrency 7, got %d", selection.Account.Concurrency)
	}
	if releaseCalls != 0 {
		t.Fatalf("release must not run for a valid fresh account, got %d calls", releaseCalls)
	}
}

func TestGatewaySelectAccountWithLoadAwareness_HydratesSelectedAccountFromSchedulerSnapshot(t *testing.T) {
	cache := &snapshotHydrationCache{
		snapshot: []*Account{
			{
				ID:          9,
				Platform:    PlatformAnthropic,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Schedulable: true,
				Concurrency: 1,
				Priority:    1,
			},
		},
		accounts: map[int64]*Account{
			9: {
				ID:          9,
				Platform:    PlatformAnthropic,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Schedulable: true,
				Concurrency: 1,
				Priority:    1,
				Credentials: map[string]any{
					"api_key": "anthropic-live-key",
				},
			},
		},
	}

	schedulerSnapshot := NewSchedulerSnapshotService(cache, nil, nil, nil, nil)
	svc := &GatewayService{
		schedulerSnapshot: schedulerSnapshot,
		cache:             &mockGatewayCacheForPlatform{},
		cfg:               testConfig(),
	}

	result, err := svc.SelectAccountWithLoadAwareness(context.Background(), nil, "", "claude-3-5-sonnet-20241022", nil, "", 0)
	if err != nil {
		t.Fatalf("SelectAccountWithLoadAwareness error: %v", err)
	}
	if result == nil || result.Account == nil {
		t.Fatalf("expected selected account")
	}
	if got := result.Account.GetCredential("api_key"); got != "anthropic-live-key" {
		t.Fatalf("expected hydrated api key, got %q", got)
	}
}

func TestGatewayNewSelectionResult_ReleasesAcquiredSlotWhenHydrationAccountMissing(t *testing.T) {
	svc := &GatewayService{
		schedulerSnapshot: NewSchedulerSnapshotService(&snapshotHydrationCache{}, nil, nil, nil, nil),
	}
	releaseCalls := 0

	selection, err := svc.newSelectionResult(context.Background(), &Account{ID: 99}, true, func() {
		releaseCalls++
	}, nil)

	if err == nil {
		t.Fatalf("expected hydration error for missing account")
	}
	if selection != nil {
		t.Fatalf("expected nil selection on hydration failure, got %+v", selection)
	}
	if releaseCalls != 1 {
		t.Fatalf("expected acquired slot to be released exactly once, got %d calls", releaseCalls)
	}
}

func TestGatewaySelectAccountWithLoadAwareness_SkipsAntigravityGeminiFamilyRateLimitedSnapshot(t *testing.T) {
	resetAt := time.Now().Add(10 * time.Minute).Format(time.RFC3339)
	cache := &snapshotHydrationCache{
		snapshot: []*Account{
			{
				ID:          1,
				Platform:    PlatformAntigravity,
				Type:        AccountTypeOAuth,
				Status:      StatusActive,
				Schedulable: true,
				Concurrency: 1,
				Priority:    1,
				AccountGroups: []AccountGroup{
					{AccountID: 1, GroupID: 22},
				},
				GroupIDs: []int64{22},
				Extra: map[string]any{
					"mixed_scheduling": true,
					modelRateLimitsKey: map[string]any{
						antigravityGeminiModelRateLimitKey: map[string]any{
							"rate_limit_reset_at": resetAt,
						},
					},
				},
			},
			{
				ID:          2,
				Platform:    PlatformAntigravity,
				Type:        AccountTypeOAuth,
				Status:      StatusActive,
				Schedulable: true,
				Concurrency: 1,
				Priority:    2,
				AccountGroups: []AccountGroup{
					{AccountID: 2, GroupID: 22},
				},
				GroupIDs: []int64{22},
				Extra: map[string]any{
					"mixed_scheduling": true,
				},
			},
		},
		accounts: map[int64]*Account{
			1: {
				ID: 1, Platform: PlatformAntigravity, Type: AccountTypeOAuth,
				Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 1,
				AccountGroups: []AccountGroup{{AccountID: 1, GroupID: 22}},
				GroupIDs:      []int64{22},
				Extra: map[string]any{
					"mixed_scheduling": true,
					modelRateLimitsKey: map[string]any{
						antigravityGeminiModelRateLimitKey: map[string]any{"rate_limit_reset_at": resetAt},
					},
				},
			},
			2: {
				ID: 2, Platform: PlatformAntigravity, Type: AccountTypeOAuth,
				Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 2,
				AccountGroups: []AccountGroup{{AccountID: 2, GroupID: 22}},
				GroupIDs:      []int64{22},
				Extra:         map[string]any{"mixed_scheduling": true},
			},
		},
	}
	groupID := int64(22)
	svc := &GatewayService{
		schedulerSnapshot: NewSchedulerSnapshotService(cache, nil, nil, nil, nil),
		groupRepo: &mockGroupRepoForGateway{
			groups: map[int64]*Group{
				groupID: {
					ID:       groupID,
					Platform: PlatformGemini,
					Status:   StatusActive,
					Hydrated: true,
				},
			},
		},
		concurrencyService: NewConcurrencyService(&mockConcurrencyCache{}),
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				Scheduling: config.GatewaySchedulingConfig{
					LoadBatchEnabled:         true,
					StickySessionMaxWaiting:  3,
					StickySessionWaitTimeout: time.Second,
					FallbackWaitTimeout:      time.Second,
					FallbackMaxWaiting:       10,
				},
			},
		},
	}

	result, err := svc.SelectAccountWithLoadAwareness(context.Background(), &groupID, "", "gemini-3-flash-preview", nil, "", 0)
	if err != nil {
		t.Fatalf("SelectAccountWithLoadAwareness error: %v", err)
	}
	if result == nil || result.Account == nil {
		t.Fatalf("expected selected account")
	}
	if result.Account.ID != 2 {
		t.Fatalf("expected scheduler to skip Gemini-family limited antigravity account 1, got %d", result.Account.ID)
	}
}
