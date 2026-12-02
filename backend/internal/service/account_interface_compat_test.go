package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

func TestOpenAIForwardResultFromGatewayForwardResult_PreservesInputMediaCounts(t *testing.T) {
	streamFirstEventMs := 17
	converted := OpenAIForwardResultFromGatewayForwardResult(&ForwardResult{
		RequestID:          "gateway_input_media_counts",
		Model:              "gpt-image-2",
		ImageCount:         1,
		ImageInputCount:    2,
		FileInputCount:     3,
		StreamFirstEventMs: &streamFirstEventMs,
	})

	require.NotNil(t, converted)
	require.Equal(t, 2, converted.ImageInputCount)
	require.Equal(t, 3, converted.FileInputCount)
	require.NotNil(t, converted.StreamFirstEventMs)
	require.Equal(t, 17, *converted.StreamFirstEventMs)
}

func TestOpenAIForwardResultFromGatewayForwardResult_UsesOpenAITotalInputSemantics(t *testing.T) {
	cases := []struct {
		name      string
		usage     ClaudeUsage
		wantInput int
	}{
		{name: "uncached input only", usage: ClaudeUsage{InputTokens: 100, OutputTokens: 7}, wantInput: 100},
		{name: "cache read", usage: ClaudeUsage{InputTokens: 40, CacheReadInputTokens: 60, OutputTokens: 7}, wantInput: 100},
		{name: "cache read and creation", usage: ClaudeUsage{InputTokens: 40, CacheReadInputTokens: 50, CacheCreationInputTokens: 10, OutputTokens: 7}, wantInput: 100},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			converted := OpenAIForwardResultFromGatewayForwardResult(&ForwardResult{Usage: tc.usage})
			require.NotNil(t, converted)
			require.Equal(t, tc.wantInput, converted.Usage.InputTokens)
			require.Equal(t, tc.wantInput, converted.Usage.TextInputTokens)
			require.Equal(t, tc.usage.CacheReadInputTokens, converted.Usage.CacheReadInputTokens)
			require.Equal(t, tc.usage.CacheCreationInputTokens, converted.Usage.CacheCreationInputTokens)
			require.Equal(t, tc.usage.OutputTokens, converted.Usage.OutputTokens)
			// OpenAI 记账从总输入扣除缓存分项，结果恰为非缓存输入。
			require.Equal(t, tc.usage.InputTokens, converted.Usage.InputTokens-converted.Usage.CacheReadInputTokens-converted.Usage.CacheCreationInputTokens)
		})
	}
}

func TestAccountInterfaceCompat_KiroMatrix(t *testing.T) {
	kiroAccount := &Account{Platform: PlatformKiro, Status: StatusActive, Schedulable: true}

	require.Equal(t, []string{PlatformOpenAI}, AccountCandidatePlatformsForInterface(PlatformOpenAI, AccountInterfaceCapabilityOpenAIChat, false))
	require.Equal(t, []string{PlatformOpenAI}, AccountCandidatePlatformsForInterface(PlatformOpenAI, AccountInterfaceCapabilityOpenAIImages, false))
	require.Equal(t, []string{PlatformOpenAI}, AccountCandidatePlatformsForInterface(PlatformOpenAI, AccountInterfaceCapabilityOpenAIWebSocket, false))
	require.Equal(t, []string{PlatformAnthropic, PlatformAntigravity}, AccountCandidatePlatformsForInterface(PlatformAnthropic, AccountInterfaceCapabilityAnthropicMessages, false))
	require.Equal(t, []string{PlatformAnthropic, PlatformAntigravity}, AccountCandidatePlatformsForInterface(PlatformAnthropic, AccountInterfaceCapabilityAnthropicCountTokens, false))

	require.False(t, AccountCanServeInterface(kiroAccount, PlatformOpenAI, AccountInterfaceCapabilityOpenAIChat, false))
	require.False(t, AccountCanServeInterface(kiroAccount, PlatformOpenAI, AccountInterfaceCapabilityOpenAIResponses, false))
	require.False(t, AccountCanServeInterface(kiroAccount, PlatformOpenAI, AccountInterfaceCapabilityOpenAIImages, false))
	require.False(t, AccountCanServeInterface(kiroAccount, PlatformOpenAI, AccountInterfaceCapabilityOpenAICompact, false))
	require.False(t, AccountCanServeInterface(kiroAccount, PlatformOpenAI, AccountInterfaceCapabilityOpenAIWebSocket, false))
	require.False(t, AccountCanServeInterface(kiroAccount, PlatformAnthropic, AccountInterfaceCapabilityAnthropicMessages, false))
	require.True(t, AccountCanServeInterface(kiroAccount, PlatformKiro, AccountInterfaceCapabilityAnthropicMessages, false))
	require.True(t, AccountCanServeInterface(kiroAccount, PlatformKiro, AccountInterfaceCapabilityOpenAIChat, false))
	require.True(t, AccountCanServeInterface(kiroAccount, PlatformKiro, AccountInterfaceCapabilityOpenAIResponses, false))
	require.False(t, AccountCanServeInterface(kiroAccount, PlatformAnthropic, AccountInterfaceCapabilityAnthropicCountTokens, false))
}

func TestAccountInterfaceCompat_FireFlyOnlyServesOpenAIImages(t *testing.T) {
	fireFly := &Account{Platform: PlatformOpenAI, Type: AccountTypeFireFly}
	for _, capability := range []AccountInterfaceCapability{
		AccountInterfaceCapabilityText,
		AccountInterfaceCapabilityOpenAIChat,
		AccountInterfaceCapabilityOpenAIResponses,
		AccountInterfaceCapabilityOpenAICompact,
		AccountInterfaceCapabilityOpenAIWebSocket,
		AccountInterfaceCapabilityOpenAIPrevious,
		AccountInterfaceCapabilityOpenAIWebBackend,
	} {
		require.False(t, AccountCanServeInterface(fireFly, PlatformOpenAI, capability, false), "capability=%s", capability)
	}
	require.True(t, AccountCanServeInterface(fireFly, PlatformOpenAI, AccountInterfaceCapabilityOpenAIImages, false))

	for _, account := range []*Account{
		{Platform: PlatformOpenAI, Type: AccountTypeOAuth},
		{Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
	} {
		require.False(t, account.IsOpenAIFireFly())
		require.True(t, AccountCanServeInterface(account, PlatformOpenAI, AccountInterfaceCapabilityText, false))
		require.True(t, AccountCanServeInterface(account, PlatformOpenAI, AccountInterfaceCapabilityOpenAIChat, false))
		require.True(t, AccountCanServeInterface(account, PlatformOpenAI, AccountInterfaceCapabilityOpenAIResponses, false))
		require.True(t, AccountCanServeInterface(account, PlatformOpenAI, AccountInterfaceCapabilityOpenAICompact, false))
	}
}

func TestIsOpenAIChatGPTCodexAccountClassification(t *testing.T) {
	tests := []struct {
		name    string
		account *Account
		want    bool
	}{
		{name: "openai oauth", account: &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}, want: true},
		{name: "legacy oauth without platform", account: &Account{Type: AccountTypeOAuth}, want: true},
		{name: "grok oauth", account: &Account{Platform: PlatformGrok, Type: AccountTypeOAuth}, want: false},
		{name: "openai api key", account: &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, want: false},
		{name: "web session", account: &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb}, want: false},
		{name: "web personal access token", account: &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"auth_mode": OpenAIAuthModePersonalAccessToken}}, want: false},
		{name: "web agent identity", account: &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"auth_mode": OpenAIAuthModeAgentIdentity}}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, IsOpenAIChatGPTCodexAccount(tt.account))
		})
	}
}

func TestAccountInterfaceCompat_OpenAIWebAgentIdentityUsesCodexCapabilities(t *testing.T) {
	for _, accountType := range []string{AccountTypeWeb} {
		t.Run(accountType, func(t *testing.T) {
			agentIdentity := &Account{
				Platform: PlatformOpenAI,
				Type:     accountType,
				Credentials: map[string]any{
					"auth_mode": OpenAIAuthModeAgentIdentity,
				},
			}
			for _, capability := range []AccountInterfaceCapability{
				AccountInterfaceCapabilityText,
				AccountInterfaceCapabilityOpenAIChat,
				AccountInterfaceCapabilityOpenAIResponses,
				AccountInterfaceCapabilityOpenAIWebSocket,
			} {
				require.True(t, AccountCanServeInterface(agentIdentity, PlatformOpenAI, capability, false), "capability=%s", capability)
			}
			for _, capability := range []OpenAIEndpointCapability{
				OpenAIEndpointCapabilityChatCompletions,
				OpenAIEndpointCapabilityResponses,
				OpenAIEndpointCapabilityResponsesNative,
				OpenAIEndpointCapabilityMessages,
				OpenAIEndpointCapabilityResponsesWebSocket,
			} {
				require.True(t, agentIdentity.SupportsOpenAIEndpointCapability(capability), "endpoint capability=%s", capability)
			}
		})
	}

	for _, accountType := range []string{AccountTypeWeb} {
		for _, credentials := range []map[string]any{
			nil,
			{"auth_mode": OpenAIAuthModePersonalAccessToken},
		} {
			plainWeb := &Account{Platform: PlatformOpenAI, Type: accountType, Credentials: credentials}
			require.False(t, IsOpenAIChatGPTCodexAccount(plainWeb))
			for _, capability := range []AccountInterfaceCapability{
				AccountInterfaceCapabilityText,
				AccountInterfaceCapabilityOpenAIChat,
				AccountInterfaceCapabilityOpenAIResponses,
				AccountInterfaceCapabilityOpenAIWebSocket,
			} {
				require.False(t, AccountCanServeInterface(plainWeb, PlatformOpenAI, capability, false), "type=%s capability=%s", accountType, capability)
			}
			require.True(t, AccountCanServeInterface(plainWeb, PlatformOpenAI, AccountInterfaceCapabilityOpenAIWebBackend, false))
			require.True(t, AccountCanServeInterface(plainWeb, PlatformOpenAI, AccountInterfaceCapabilityOpenAIImages, false))
		}
	}
}

func TestOpenAIGatewayService_SchedulesWebAgentIdentityForResponses(t *testing.T) {
	for index, accountType := range []string{AccountTypeWeb} {
		t.Run(accountType, func(t *testing.T) {
			groupID := int64(92100 + index)
			account := Account{
				ID:          groupID*10 + 1,
				Platform:    PlatformOpenAI,
				Type:        accountType,
				Status:      StatusActive,
				Schedulable: true,
				Concurrency: 1,
				GroupIDs:    []int64{groupID},
				Credentials: map[string]any{"auth_mode": OpenAIAuthModeAgentIdentity},
			}
			svc := newOpenAIInterfaceCompatTestService([]Account{account})

			selection, _, err := svc.SelectAccountWithSchedulerForEndpoint(
				context.Background(), &groupID, "", "", "", nil,
				OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses,
			)
			require.NoError(t, err)
			require.NotNil(t, selection)
			require.Equal(t, account.ID, selection.Account.ID)
		})
	}
}

func TestGatewayService_SelectAccountForKiroMessages_UsesResolvedTargetAndFlow(t *testing.T) {
	ctx := WithResolvedTargetPlatform(WithAccountInterfaceCapability(context.Background(), AccountInterfaceCapabilityAnthropicMessages), PlatformKiro)
	groupID := int64(92001)
	account := Account{
		ID:            920011,
		Platform:      PlatformKiro,
		AccountGroups: []AccountGroup{{GroupID: groupID}},
		Status:        StatusActive,
		Schedulable:   true,
		Concurrency:   1,
		Priority:      1,
		GroupIDs:      []int64{groupID},
		Credentials:   map[string]any{"model_mapping": map[string]any{"claude-sonnet-4.6": "claude-sonnet-4.6"}},
	}
	account.Credentials["access_token"] = "fresh-token"
	group := &Group{ID: groupID, Platform: PlatformComposite, Status: StatusActive, Hydrated: true}
	svc := newGatewayInterfaceCompatTestService([]Account{account}, group)
	ctx = svc.withGroupContext(ctx, group)

	selected, err := svc.SelectAccountForModelWithExclusions(ctx, &groupID, "", "claude-sonnet-4.6", nil)

	require.NoError(t, err)
	require.NotNil(t, selected)
	require.Equal(t, account.ID, selected.ID)
	require.Equal(t, PlatformKiro, selected.Platform)
	acquired, released := 0, 0
	var acquiredLimits []int
	concurrency := NewConcurrencyService(stubConcurrencyCache{
		acquireAccountSlotFn: func(_ context.Context, _ int64, maxConcurrency int, _ string) (bool, error) {
			acquired++
			acquiredLimits = append(acquiredLimits, maxConcurrency)
			return true, nil
		},
		releaseAccountSlotFn: func(context.Context, int64, string) error { released++; return nil },
	})
	svc.concurrencyService = concurrency
	svc.kiroAccountFlowLimiter = testKiroFlowLimiter(newFakeKiroAccountFlowStore(), concurrency, defaultFlowOptions())
	cached := account
	cached.Credentials = map[string]any{"access_token": "cached-token", "model_mapping": map[string]any{"claude-sonnet-4.6": "claude-sonnet-4.6"}}
	svc.schedulerSnapshot = &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{
		snapshotAccounts: []*Account{&cached}, accountsByID: map[int64]*Account{cached.ID: &cached},
	}}
	selection, err := svc.SelectAccountWithLoadAwareness(ctx, &groupID, "", "claude-sonnet-4.6", nil, "", 0)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, account.ID, selection.Account.ID)
	require.Equal(t, "fresh-token", selection.Account.GetCredential("access_token"))
	require.True(t, selection.Acquired)
	require.Nil(t, selection.WaitPlan)
	require.Equal(t, 1, acquired)
	selection.ReleaseFunc()
	selection.ReleaseFunc()
	require.Equal(t, 1, released)

	cached.Concurrency = 5
	svc.kiroAccountFlowLimiter = testKiroFlowLimiter(newFakeKiroAccountFlowStore(), concurrency, defaultFlowOptions())
	selection, err = svc.SelectAccountWithLoadAwareness(ctx, &groupID, "", "claude-sonnet-4.6", nil, "", 0)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.ErrorContains(t, err, "kiro_concurrency_decreased")
	require.Nil(t, selection)
	require.Equal(t, []int{1, 5}, acquiredLimits)
	require.Equal(t, 2, acquired)
	require.Equal(t, 2, released, "a slot acquired under the old limit must be released")
}

func TestGatewayService_CountTokensCapabilityRejectsKiroOnlyAnthropicGroup(t *testing.T) {
	ctx := WithAccountInterfaceCapability(context.Background(), AccountInterfaceCapabilityAnthropicCountTokens)
	groupID := int64(92002)
	account := Account{
		ID:          920021,
		Platform:    PlatformKiro,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"model_mapping": map[string]any{"claude-sonnet-4.6": "claude-sonnet-4.6"}},
	}
	svc := newGatewayInterfaceCompatTestService([]Account{account}, &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive})

	selected, err := svc.SelectAccountForModelWithExclusions(ctx, &groupID, "", "claude-sonnet-4.6", nil)

	require.Error(t, err)
	require.Nil(t, selected)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
}

func TestGatewayService_GetAvailableModelsOpenAIGroupUsesOpenAIInventory(t *testing.T) {
	groupID := int64(92011)
	svc := newGatewayInterfaceCompatTestService([]Account{
		{
			ID:          920111,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{groupID},
		},
		{
			ID:          920112,
			Platform:    PlatformKiro,
			Status:      StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{groupID},
		},
	}, &Group{ID: groupID, Platform: PlatformOpenAI, Status: StatusActive})

	models := svc.GetAvailableModels(context.Background(), &groupID, PlatformOpenAI)

	// OAuth accounts without a plan use the default paid catalog.
	openAIModels := defaultOpenAIModelListSettings().PaidModelIDs
	require.NotEmpty(t, openAIModels)
	require.Subset(t, models, openAIModels)
	require.Contains(t, models, "gpt-image-2")
	require.NotContains(t, models, "claude-sonnet-4.6")
}

func TestGatewayService_GetAvailableModelsAnthropicGroupUsesAnthropicInventory(t *testing.T) {
	groupID := int64(92012)
	svc := newGatewayInterfaceCompatTestService([]Account{
		{
			ID:          920121,
			Platform:    PlatformAnthropic,
			Status:      StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"model_mapping": map[string]any{"claude-opus-4-6": "claude-opus-4.6"}},
		},
		{
			ID:          920122,
			Platform:    PlatformKiro,
			Status:      StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"model_mapping": map[string]any{"claude-sonnet-4.6": "claude-sonnet-4.6"}},
		},
	}, &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive})

	models := svc.GetAvailableModels(context.Background(), &groupID, PlatformAnthropic)

	require.Equal(t, []string{"claude-opus-4-6"}, models)
}

func TestGatewayService_ListSchedulableAccountsCapabilityUsesSnapshotBucket(t *testing.T) {
	groupID := int64(92004)
	textAccount := &Account{ID: 920041, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, GroupIDs: []int64{groupID}}
	fireFlyAccount := &Account{ID: 920042, Platform: PlatformOpenAI, Type: AccountTypeFireFly, Status: StatusActive, Schedulable: true, GroupIDs: []int64{groupID}}
	cache := &gatewayCapabilitySnapshotCache{
		snapshots: map[AccountInterfaceCapability][]*Account{
			AccountInterfaceCapabilityText:         {textAccount},
			AccountInterfaceCapabilityOpenAIImages: {fireFlyAccount},
		},
	}
	svc := &GatewayService{
		schedulerSnapshot: &SchedulerSnapshotService{cache: cache, cfg: &config.Config{RunMode: config.RunModeStandard}},
		cfg:               &config.Config{RunMode: config.RunModeStandard},
	}
	ctx := WithAccountInterfaceCapability(context.Background(), AccountInterfaceCapabilityOpenAIImages)

	accounts, useMixed, err := svc.listSchedulableAccounts(ctx, &groupID, PlatformOpenAI, false)

	require.NoError(t, err)
	require.False(t, useMixed)
	require.Equal(t, []int64{fireFlyAccount.ID}, accountIDsForInterfaceCompatTest(accounts))
	require.Equal(t, []AccountInterfaceCapability{AccountInterfaceCapabilityOpenAIImages}, cache.observedCapabilities())
}

func TestGatewayService_ListSchedulableAccountsTextDoesNotUseImagesSnapshotBucket(t *testing.T) {
	groupID := int64(92005)
	textAccount := &Account{ID: 920051, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, GroupIDs: []int64{groupID}}
	fireFlyAccount := &Account{ID: 920052, Platform: PlatformOpenAI, Type: AccountTypeFireFly, Status: StatusActive, Schedulable: true, GroupIDs: []int64{groupID}}
	cache := &gatewayCapabilitySnapshotCache{
		snapshots: map[AccountInterfaceCapability][]*Account{
			AccountInterfaceCapabilityText:         {textAccount},
			AccountInterfaceCapabilityOpenAIImages: {fireFlyAccount},
		},
	}
	svc := &GatewayService{
		schedulerSnapshot: &SchedulerSnapshotService{cache: cache, cfg: &config.Config{RunMode: config.RunModeStandard}},
		cfg:               &config.Config{RunMode: config.RunModeStandard},
	}
	ctx := WithAccountInterfaceCapability(context.Background(), AccountInterfaceCapabilityText)

	accounts, useMixed, err := svc.listSchedulableAccounts(ctx, &groupID, PlatformOpenAI, false)

	require.NoError(t, err)
	require.False(t, useMixed)
	require.Equal(t, []int64{textAccount.ID}, accountIDsForInterfaceCompatTest(accounts))
	require.Equal(t, []AccountInterfaceCapability{AccountInterfaceCapabilityText}, cache.observedCapabilities())
}

func TestOpenAIGatewayService_TextSchedulingAllowsKiroButImagesAndCompactReject(t *testing.T) {
	groupID := int64(92003)
	account := Account{
		ID:          920031,
		Platform:    PlatformKiro,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"model_mapping": map[string]any{"claude-sonnet-4.6": "claude-sonnet-4.6"}},
	}
	svc := newOpenAIInterfaceCompatTestService([]Account{account})
	svc.concurrencyService = NewConcurrencyService(schedulerTestConcurrencyCache{})
	svc.kiroAccountFlowLimiter = testKiroFlowLimiter(newFakeKiroAccountFlowStore(), svc.concurrencyService, defaultFlowOptions())

	chatSelection, chatDecision, chatErr := svc.SelectAccountWithSchedulerForEndpointOnPlatform(context.Background(), &groupID, "", "", "claude-sonnet-4.6", nil, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses, PlatformKiro)
	require.NoError(t, chatErr, "decision=%+v", chatDecision)
	require.NotNil(t, chatSelection)
	require.Equal(t, account.ID, chatSelection.Account.ID)

	compactSelection, _, compactErr := svc.SelectAccountWithSchedulerForEndpoint(context.Background(), &groupID, "", "", "claude-sonnet-4.6", nil, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponsesCompact)
	require.Error(t, compactErr)
	require.Nil(t, compactSelection)

	imageSelection, _, imageErr := svc.SelectAccountWithSchedulerForImages(context.Background(), &groupID, "", "claude-sonnet-4.6", nil, OpenAIImagesCapabilityBasic)
	require.Error(t, imageErr)
	require.Nil(t, imageSelection)

	wsSelection, _, wsErr := svc.SelectAccountWithSchedulerForEndpoint(context.Background(), &groupID, "", "", "claude-sonnet-4.6", nil, OpenAIUpstreamTransportResponsesWebsocketV2, OpenAIEndpointCapabilityResponsesWebSocket)
	require.Error(t, wsErr)
	require.Nil(t, wsSelection)
}

type gatewayCapabilitySnapshotCache struct {
	SchedulerCache
	snapshots map[AccountInterfaceCapability][]*Account
	seen      []AccountInterfaceCapability
}

func (c *gatewayCapabilitySnapshotCache) GetSnapshot(_ context.Context, bucket SchedulerBucket) ([]*Account, bool, error) {
	c.seen = append(c.seen, bucket.Capability)
	accounts, ok := c.snapshots[bucket.Capability]
	if !ok {
		return nil, false, nil
	}
	out := make([]*Account, 0, len(accounts))
	for _, account := range accounts {
		if account == nil {
			continue
		}
		cloned := *account
		out = append(out, &cloned)
	}
	return out, true, nil
}

func (c *gatewayCapabilitySnapshotCache) observedCapabilities() []AccountInterfaceCapability {
	return append([]AccountInterfaceCapability(nil), c.seen...)
}

func accountIDsForInterfaceCompatTest(accounts []Account) []int64 {
	ids := make([]int64, 0, len(accounts))
	for _, account := range accounts {
		ids = append(ids, account.ID)
	}
	return ids
}

type gatewayInterfaceCompatGroupRepo struct {
	GroupRepository
	group *Group
}

func (r gatewayInterfaceCompatGroupRepo) GetByID(_ context.Context, id int64) (*Group, error) {
	if r.group != nil && r.group.ID == id {
		return r.group, nil
	}
	return nil, ErrGroupNotFound
}

func (r gatewayInterfaceCompatGroupRepo) GetByIDLite(_ context.Context, id int64) (*Group, error) {
	return r.GetByID(context.Background(), id)
}

func newGatewayInterfaceCompatTestService(accounts []Account, group *Group) *GatewayService {
	repo := stubOpenAIAccountRepo{accounts: accounts}
	return NewGatewayService(
		repo,
		gatewayInterfaceCompatGroupRepo{group: group},
		nil, nil, nil, nil, nil, nil,
		&config.Config{RunMode: config.RunModeStandard},
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
	)
}

func newOpenAIInterfaceCompatTestService(accounts []Account) *OpenAIGatewayService {
	return &OpenAIGatewayService{
		accountRepo: stubOpenAIAccountRepo{accounts: accounts},
		cfg:         &config.Config{RunMode: config.RunModeStandard},
	}
}

func (r stubOpenAIAccountRepo) ListSchedulableByPlatforms(ctx context.Context, platforms []string) ([]Account, error) {
	platformSet := make(map[string]struct{}, len(platforms))
	for _, platform := range platforms {
		platformSet[platform] = struct{}{}
	}
	result := make([]Account, 0)
	for _, acc := range r.accounts {
		if !acc.IsSchedulable() {
			continue
		}
		if _, ok := platformSet[acc.Platform]; ok {
			result = append(result, acc)
		}
	}
	return result, nil
}

func (r stubOpenAIAccountRepo) ListSchedulableByGroupIDAndPlatforms(ctx context.Context, groupID int64, platforms []string) ([]Account, error) {
	platformSet := make(map[string]struct{}, len(platforms))
	for _, platform := range platforms {
		platformSet[platform] = struct{}{}
	}
	result := make([]Account, 0)
	synthesized := r.hydrateQueriedGroupWhenUnspecified(groupID)
	for _, acc := range r.accounts {
		if !acc.IsSchedulable() {
			continue
		}
		if _, ok := platformSet[acc.Platform]; !ok {
			continue
		}
		if synthesized {
			result = append(result, acc)
			continue
		}
		if hydrated, ok := r.accountForGroupQuery(acc, groupID); ok {
			result = append(result, hydrated)
		}
	}
	return result, nil
}

func (r stubOpenAIAccountRepo) ListSchedulableUngroupedByPlatforms(ctx context.Context, platforms []string) ([]Account, error) {
	return r.ListSchedulableByPlatforms(ctx, platforms)
}

func (r stubOpenAIAccountRepo) ExistsByID(ctx context.Context, id int64) (bool, error) {
	_, err := r.GetByID(ctx, id)
	if err != nil {
		return false, nil
	}
	return true, nil
}

func (r stubOpenAIAccountRepo) List(ctx context.Context, params pagination.PaginationParams) ([]Account, *pagination.PaginationResult, error) {
	return r.accounts, &pagination.PaginationResult{Total: int64(len(r.accounts)), Page: params.Page, PageSize: params.Limit()}, nil
}

func (r stubOpenAIAccountRepo) ListByGroup(ctx context.Context, groupID int64) ([]Account, error) {
	result := make([]Account, 0)
	for _, acc := range r.accounts {
		if r.matchesGroup(groupID, acc) {
			result = append(result, acc)
		}
	}
	return result, nil
}

func (r stubOpenAIAccountRepo) UpdateLastUsed(ctx context.Context, id int64) error { return nil }
func (r stubOpenAIAccountRepo) SetError(ctx context.Context, id int64, errorMsg string) error {
	return nil
}
func (r stubOpenAIAccountRepo) ClearError(ctx context.Context, id int64) error { return nil }
func (r stubOpenAIAccountRepo) SetSchedulable(ctx context.Context, id int64, schedulable bool) error {
	return nil
}
func (r stubOpenAIAccountRepo) BindGroups(ctx context.Context, accountID int64, groupIDs []int64) error {
	return nil
}
func (r stubOpenAIAccountRepo) Delete(ctx context.Context, id int64) error         { return nil }
func (r stubOpenAIAccountRepo) Update(ctx context.Context, account *Account) error { return nil }
func (r stubOpenAIAccountRepo) ClearRateLimit(ctx context.Context, id int64) error { return nil }
func (r stubOpenAIAccountRepo) ClearTempUnschedulable(ctx context.Context, id int64) error {
	return nil
}
func (r stubOpenAIAccountRepo) ClearModelRateLimits(ctx context.Context, id int64) error { return nil }
func (r stubOpenAIAccountRepo) AutoPauseExpiredAccounts(ctx context.Context, now time.Time) (int64, error) {
	return 0, nil
}
func (r stubOpenAIAccountRepo) FindByExtraField(ctx context.Context, key string, value any) ([]Account, error) {
	return nil, nil
}
func (r stubOpenAIAccountRepo) GetByPlatformIdentifier(ctx context.Context, platform string, identifier string) (*Account, error) {
	return nil, errors.New("not found")
}
