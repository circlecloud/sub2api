package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func newOpenAIWebEligibilityTestAccount(id int64, typ string, enabled bool) Account {
	acc := Account{
		ID:          id,
		Platform:    PlatformOpenAI,
		Type:        typ,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
	}
	if enabled {
		acc.Extra = map[string]any{openAIOAuthWebBackendEnabledExtraKey: true}
	}
	return acc
}

func TestAccount_IsOpenAIWebBackendEnabled(t *testing.T) {
	tests := []struct {
		name    string
		account Account
		want    bool
	}{
		{
			name:    "web account is always enabled",
			account: newOpenAIWebEligibilityTestAccount(1, AccountTypeWeb, false),
			want:    true,
		},
		{
			name:    "oauth account requires explicit flag",
			account: newOpenAIWebEligibilityTestAccount(2, AccountTypeOAuth, true),
			want:    true,
		},
		{
			name:    "oauth account without flag is disabled",
			account: newOpenAIWebEligibilityTestAccount(3, AccountTypeOAuth, false),
			want:    false,
		},
		{
			name: "oauth account falls back to legacy images backend flag",
			account: Account{
				ID:          31,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeOAuth,
				Status:      StatusActive,
				Schedulable: true,
				Extra:       map[string]any{openAIOAuthImagesBackendEnabledExtraKey: true},
			},
			want: true,
		},
		{
			name: "oauth account web backend false overrides legacy images backend flag",
			account: Account{
				ID:          32,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeOAuth,
				Status:      StatusActive,
				Schedulable: true,
				Extra: map[string]any{
					openAIOAuthWebBackendEnabledExtraKey:    false,
					openAIOAuthImagesBackendEnabledExtraKey: true,
				},
			},
			want: false,
		},
		{
			name:    "api key account is disabled",
			account: newOpenAIWebEligibilityTestAccount(4, AccountTypeAPIKey, true),
			want:    false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tc.account.IsOpenAIWebBackendEnabled())
		})
	}
}

func TestOpenAIWebBackendEligibilityAccounts(t *testing.T) {
	now := time.Date(2026, 6, 17, 12, 0, 0, 0, time.UTC)
	future := now.Add(time.Hour)

	login := newOpenAIWebEligibilityTestAccount(11, AccountTypeWeb, false)
	require.True(t, isOpenAIWebBackendAccountEligible(&login, now))

	oauthEnabled := newOpenAIWebEligibilityTestAccount(12, AccountTypeOAuth, true)
	require.True(t, isOpenAIWebBackendAccountEligible(&oauthEnabled, now))

	oauthDisabled := newOpenAIWebEligibilityTestAccount(13, AccountTypeOAuth, false)
	require.False(t, isOpenAIWebBackendAccountEligible(&oauthDisabled, now))

	apiKey := newOpenAIWebEligibilityTestAccount(14, AccountTypeAPIKey, true)
	require.False(t, isOpenAIWebBackendAccountEligible(&apiKey, now))

	blocked := newOpenAIWebEligibilityTestAccount(15, AccountTypeWeb, false)
	blocked.TempUnschedulableUntil = &future
	require.False(t, isOpenAIWebBackendAccountEligible(&blocked, now))
}

func TestAccountInterfaceCompat_OpenAIWebBackendCapability(t *testing.T) {
	require.Equal(t, []string{PlatformOpenAI}, AccountCandidatePlatformsForInterface(PlatformOpenAI, AccountInterfaceCapabilityOpenAIWebBackend, false))

	web := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: StatusActive, Schedulable: true}
	require.True(t, AccountCanServeInterface(web, PlatformOpenAI, AccountInterfaceCapabilityOpenAIWebBackend, false))

	oauth := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true}
	require.False(t, AccountCanServeInterface(oauth, PlatformOpenAI, AccountInterfaceCapabilityOpenAIWebBackend, false))
	oauth.Extra = map[string]any{openAIOAuthWebBackendEnabledExtraKey: true}
	require.True(t, AccountCanServeInterface(oauth, PlatformOpenAI, AccountInterfaceCapabilityOpenAIWebBackend, false))

	apiKey := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true}
	require.False(t, AccountCanServeInterface(apiKey, PlatformOpenAI, AccountInterfaceCapabilityOpenAIWebBackend, false))
}

func TestAccountCanServeInterface_OpenAIWebAccountsDoNotServeText(t *testing.T) {
	for _, accountType := range []string{AccountTypeWeb} {
		account := &Account{Platform: PlatformOpenAI, Type: accountType, Status: StatusActive, Schedulable: true}
		require.False(t, AccountCanServeInterface(account, PlatformOpenAI, AccountInterfaceCapabilityText, false), accountType)
		require.False(t, AccountCanServeInterface(account, PlatformOpenAI, AccountInterfaceCapabilityOpenAIChat, false), accountType)
		require.False(t, AccountCanServeInterface(account, PlatformOpenAI, AccountInterfaceCapabilityOpenAIResponses, false), accountType)
		require.True(t, AccountCanServeInterface(account, PlatformOpenAI, AccountInterfaceCapabilityOpenAIWebBackend, false), accountType)
		require.True(t, AccountCanServeInterface(account, PlatformOpenAI, AccountInterfaceCapabilityOpenAIImages, false), accountType)
	}
}

func TestOpenAIBackendOnlyWebWhamSchedulingIsolation(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	resetAt, globalReset := now.Add(time.Hour), now.Add(6*time.Hour)
	for _, tc := range []struct {
		name          string
		accountType   string
		agentIdentity bool
		codex         bool
	}{
		{name: "web", accountType: AccountTypeWeb},
		{name: "agent identity", accountType: AccountTypeWeb, agentIdentity: true, codex: true},
		{name: "codex oauth", accountType: AccountTypeOAuth, codex: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{ID: 6101, Platform: PlatformOpenAI, Type: tc.accountType, Status: StatusActive, Schedulable: true, Extra: map[string]any{
				"codex_usage_updated_at": now.Format(time.RFC3339),
				"codex_5h_used_percent":  100.0, "codex_5h_reset_at": resetAt.Format(time.RFC3339),
				"auto_pause_5h_threshold": 0.9,
			}}
			if tc.agentIdentity {
				account.Credentials = map[string]any{openAIAuthModeCredentialKey: OpenAIAuthModeAgentIdentity}
			}
			require.Equal(t, !tc.codex, isOpenAIBackendOnlyWebAccount(account))
			require.Equal(t, tc.codex, AccountCanServeInterface(account, PlatformOpenAI, AccountInterfaceCapabilityText, false))
			paused, _ := shouldAutoPauseOpenAIAccountByQuota(context.Background(), account)
			require.Equal(t, tc.codex, paused)
			decision := EvaluateAccountSchedulingThreshold(account, map[string]int{PlatformOpenAI: 90}, now)
			require.Equal(t, tc.codex, decision.ShouldPause)
			if !tc.codex {
				account.RateLimitResetAt = &globalReset
			}
			repo := newCodexQuotaStateRepo(account)
			require.NoError(t, projectOpenAICodexRateLimit(context.Background(), repo, account, &resetAt, false))
			fresh, err := repo.GetByID(context.Background(), account.ID)
			require.NoError(t, err)
			if tc.codex {
				require.Equal(t, &resetAt, fresh.RateLimitResetAt)
			} else {
				require.Equal(t, &globalReset, fresh.RateLimitResetAt)
			}
		})
	}
}

func TestOpenAIGatewayService_ListOpenAIWebBackendPolicyAccountsPrefersWebAccounts(t *testing.T) {
	ctx := context.Background()
	groupID := int64(901)
	web := Account{ID: 1001, Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: StatusActive, Schedulable: true, GroupIDs: []int64{groupID}}
	oauth := Account{ID: 1003, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, GroupIDs: []int64{groupID}, Extra: map[string]any{openAIOAuthWebBackendEnabledExtraKey: true}}
	apiKey := Account{ID: 1004, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, GroupIDs: []int64{groupID}, Extra: map[string]any{openAIOAuthWebBackendEnabledExtraKey: true}}
	svc := &OpenAIGatewayService{
		accountRepo: stubOpenAIAccountRepo{accounts: []Account{web, oauth, apiKey}},
		cfg:         &config.Config{},
	}

	accounts, err := svc.listOpenAIAccountsForSchedule(ctx, OpenAIAccountScheduleRequest{GroupID: &groupID, RequireOpenAIWebBackendEnabled: true})
	require.NoError(t, err)
	require.Len(t, accounts, 2)
	require.Equal(t, []int64{web.ID, oauth.ID}, []int64{accounts[0].ID, accounts[1].ID})
}

func TestOpenAIWebBackendScheduleRequestMapsToWebCapability(t *testing.T) {
	req := OpenAIAccountScheduleRequest{RequireOpenAIWebBackendEnabled: true}
	require.Equal(t, AccountInterfaceCapabilityOpenAIWebBackend, accountInterfaceCapabilityFromOpenAIRequest(req))
}

func TestOpenAIWebBackendScheduleRequestDoesNotUseImagesBranch(t *testing.T) {
	ctx := context.Background()
	groupID := int64(903)
	req := OpenAIAccountScheduleRequest{GroupID: &groupID, RequireOpenAIWebBackendEnabled: true, RequireOpenAIImagesBackendEnabled: true}
	require.Equal(t, AccountInterfaceCapabilityOpenAIWebBackend, accountInterfaceCapabilityFromOpenAIRequest(req))
	require.False(t, isOpenAIBackendImageScheduleRequest(req))

	web := Account{ID: 3001, Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: StatusActive, Schedulable: true, GroupIDs: []int64{groupID}}
	repo := &openAIImageBackendPolicyEmptyRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{web}}}
	svc := &OpenAIGatewayService{accountRepo: repo, cfg: &config.Config{}}
	accounts, err := svc.listOpenAIAccountsForSchedule(ctx, req)
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	require.Equal(t, web.ID, accounts[0].ID)
	require.Zero(t, repo.listWithFiltersCalls)

	paidOAuth := newOpenAIWebEligibilityTestAccount(3002, AccountTypeOAuth, true)
	paidOAuth.GroupIDs = []int64{groupID}
	paidOAuth.Credentials = map[string]any{"plan_type": "plus"}
	schedulerSvc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{paidOAuth}}, cfg: &config.Config{}}
	selection, _, err := newDefaultOpenAIAccountScheduler(schedulerSvc, newOpenAIAccountRuntimeStats()).Select(ctx, req)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, paidOAuth.ID, selection.Account.ID)
}

func TestOpenAIWebBackendFileUploadRequirementFiltersExhaustedFreeAccounts(t *testing.T) {
	ctx := context.Background()
	groupID := int64(902)
	resetAt := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	exhausted := newOpenAIWebEligibilityTestAccount(2001, AccountTypeWeb, false)
	exhausted.GroupIDs = []int64{groupID}
	exhausted.Extra = map[string]any{
		"chatgpt_limits_file_upload_remaining": 0.0,
		"chatgpt_limits_file_upload_reset_at":  resetAt,
	}
	available := newOpenAIWebEligibilityTestAccount(2002, AccountTypeWeb, false)
	available.GroupIDs = []int64{groupID}
	svc := &OpenAIGatewayService{
		accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{exhausted, available}},
		cfg:         &config.Config{},
	}

	scheduler := newDefaultOpenAIAccountScheduler(svc, newOpenAIAccountRuntimeStats())
	selection, _, err := scheduler.Select(ctx, OpenAIAccountScheduleRequest{
		GroupID:                             &groupID,
		RequireOpenAIWebBackendEnabled:      true,
		RequireOpenAIWebFileUploadAvailable: true,
	})
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, available.ID, selection.Account.ID)

	accounts, err := svc.listOpenAIAccountsForSchedule(ctx, OpenAIAccountScheduleRequest{GroupID: &groupID, RequireOpenAIWebBackendEnabled: true})
	require.NoError(t, err)
	require.Len(t, accounts, 2)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForWebBackend_WarmPoolEnabledBypassesForWebAccount(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(904)
	web := Account{
		ID:          9041,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
	}
	warmOAuth := Account{
		ID:          9042,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    100,
		GroupIDs:    []int64{groupID},
		Extra:       map[string]any{openAIOAuthWebBackendEnabledExtraKey: true},
		Credentials: map[string]any{
			"access_token":  "warm-access-token",
			"refresh_token": "warm-refresh-token",
			"model_mapping": map[string]any{"gpt-5.1": "gpt-5.1"},
		},
	}
	accounts := []Account{web, warmOAuth}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.OpenAIWS.LBTopK = 1
	cfg.Gateway.OpenAIWS.AccountWarmPool.BucketSyncFillMin = 0
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.cache = &schedulerTestGatewayCache{}
	svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	waitForStartupBootstrapToSettle(t, pool)
	clearWarmPoolReadyStates(pool, accounts)
	now := time.Now()
	pool.accountState(warmOAuth.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
	require.True(t, pool.bucketState(groupID).promote(warmOAuth.ID, now, pool.config().BucketEntryTTL))

	selection, decision, err := svc.SelectAccountWithSchedulerForWebBackend(ctx, &groupID, "", "gpt-5.1", nil)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, web.ID, selection.Account.ID)
	require.False(t, decision.WarmPoolTried)
	require.Zero(t, decision.WarmPoolCandidateCount)
}
