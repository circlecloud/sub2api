//go:build unit

package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type openAIModelCatalogSettingRepo struct {
	SettingRepository
	mu     sync.Mutex
	values map[string]string
	reads  int
	err    error
}

func newOpenAIModelCatalogSettingRepo() *openAIModelCatalogSettingRepo {
	return &openAIModelCatalogSettingRepo{values: map[string]string{
		SettingKeyOpenAIFreeModelIDs: `["gpt-5.6-terra","shared-model"]`,
		SettingKeyOpenAIPaidModelIDs: `["gpt-6.1-sol","shared-model"]`,
	}}
}

func (r *openAIModelCatalogSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if value, ok := r.values[key]; ok {
		return value, nil
	}
	return "", ErrSettingNotFound
}

func (r *openAIModelCatalogSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, key := range keys {
		if key == SettingKeyOpenAIFreeModelIDs {
			r.reads++
			if r.err != nil {
				return nil, r.err
			}
			break
		}
	}
	out := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := r.values[key]; ok {
			out[key] = value
		}
	}
	return out, nil
}

func (r *openAIModelCatalogSettingRepo) SetMultiple(_ context.Context, values map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, value := range values {
		r.values[key] = value
	}
	return nil
}

func openAIModelCatalogAccount(id int64, plan string) Account {
	return Account{
		ID: id, Name: "unrelated-name", Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Status: StatusActive, Schedulable: true, Concurrency: 1,
		GroupIDs:    []int64{42001},
		Credentials: map[string]any{"plan_type": plan, "access_token": "test", "refresh_token": "test"},
	}
}

func TestOpenAIModelCatalogEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, plan, model string
		want              openAIModelListSupport
	}{
		{"free supports own", "free", "gpt-5.6-terra", openAIModelListSupported},
		{"free rejects paid", "free", "gpt-6.1-sol", openAIModelListUnsupported},
		{"paid supports own", "plus", "gpt-6.1-sol", openAIModelListSupported},
		{"paid does not inherit free", "plus", "gpt-5.6-terra", openAIModelListUnsupported},
		{"both support shared", "free", "shared-model", openAIModelListSupported},
		{"unknown plan is paid", "enterprise-ish", "gpt-6.1-sol", openAIModelListSupported},
		{"missing plan is paid", "", "gpt-5.6-terra", openAIModelListUnsupported},
		{"normalized plan", " FREE ", "gpt-6.1-sol", openAIModelListUnsupported},
		{"uncovered model", "free", "custom-model", openAIModelListUnknown},
		{"empty model", "free", " ", openAIModelListUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newOpenAIModelCatalogSettingRepo()
			svc := &SettingService{settingRepo: repo}
			account := openAIModelCatalogAccount(1, tc.plan)
			account.Name = "plus-free-ds-luna"
			ctx := withOpenAIModelListRequestSnapshot(context.Background())
			require.Equal(t, tc.want, svc.openAIModelListSupportForAccount(ctx, &account, tc.model))
		})
	}
}

func TestOpenAIModelCatalogSnapshot(t *testing.T) {
	t.Run("concurrent lazy read and independent requests", func(t *testing.T) {
		repo := newOpenAIModelCatalogSettingRepo()
		svc := &SettingService{settingRepo: repo}
		account := openAIModelCatalogAccount(1, "free")
		ctx := withOpenAIModelListRequestSnapshot(nil)
		require.Zero(t, repo.reads)
		var wg sync.WaitGroup
		for range 32 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 8 {
					if svc.openAIModelListSupportForAccount(ctx, &account, "gpt-6.1-sol") != openAIModelListUnsupported {
						t.Error("unexpected catalog evidence")
					}
					ids := svc.openAIModelIDsForAccountRequestSnapshot(ctx)(&account)
					ids[0] = "mutated-copy"
				}
			}()
		}
		wg.Wait()
		require.Equal(t, 1, repo.reads)
		require.NoError(t, svc.UpdateOpenAIModelListSettings(context.Background(), &OpenAIModelListSettings{
			FreeModelIDs: []string{"gpt-6.1-sol"}, PaidModelIDs: []string{"gpt-5.6-terra"},
		}))
		require.Equal(t, openAIModelListUnsupported, svc.openAIModelListSupportForAccount(ctx, &account, "gpt-6.1-sol"))
		require.Equal(t, openAIModelListSupported, svc.openAIModelListSupportForAccount(withOpenAIModelListRequestSnapshot(nil), &account, "gpt-6.1-sol"))
		require.Equal(t, 2, repo.reads)
	})
	t.Run("read failure remains unknown once", func(t *testing.T) {
		repo := newOpenAIModelCatalogSettingRepo()
		repo.err = errors.New("settings offline")
		svc := &SettingService{settingRepo: repo}
		account := openAIModelCatalogAccount(1, "free")
		ctx := withOpenAIModelListRequestSnapshot(nil)
		for range 3 {
			require.Equal(t, openAIModelListUnknown, svc.openAIModelListSupportForAccount(ctx, &account, "gpt-6.1-sol"))
			require.True(t, isOpenAIAccountPersistentModelCompatible(ctx, &account, "gpt-6.1-sol", false, svc))
		}
		settings, err := svc.openAIModelListSettingsForRequest(ctx)
		require.Nil(t, settings)
		require.ErrorIs(t, err, repo.err)
		require.Equal(t, 1, repo.reads)
	})
	t.Run("missing settings use defaults", func(t *testing.T) {
		repo := &openAIModelCatalogSettingRepo{values: map[string]string{}}
		account := openAIModelCatalogAccount(1, "free")
		svc := &SettingService{settingRepo: repo}
		require.Equal(t, openAIModelListUnsupported, svc.openAIModelListSupportForAccount(context.Background(), &account, "gpt-6.1-sol"))
		require.Equal(t, openAIModelListUnsupported, (*SettingService)(nil).openAIModelListSupportForAccount(nil, &account, "gpt-6.1-sol"))
	})
}

func TestOpenAIModelCatalogRequestContracts(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mutate  func(*Account)
		model   string
		forward string
		compact bool
		want    bool
	}{
		{name: "paid-only denied", model: "gpt-6.1-sol"},
		{name: "uncovered compatible", model: "custom-model", want: true},
		{name: "shared compatible", model: "shared-model", want: true},
		{name: "explicit mapping owns model", model: "gpt-6.1-sol", mutate: func(a *Account) { a.Credentials["model_mapping"] = map[string]any{"gpt-6.1-sol": "gpt-5.6-terra"} }, want: true},
		{name: "wildcard owns model", model: "gpt-6.1-sol", mutate: func(a *Account) { a.Credentials["model_mapping"] = map[string]any{"gpt-*": "gpt-5.6-terra"} }, want: true},
		{name: "mapping still rejects unowned", model: "shared-model", mutate: func(a *Account) { a.Credentials["model_mapping"] = map[string]any{"other": "gpt-5.6-terra"} }},
		{name: "passthrough retains stale mapping", model: "gpt-6.1-sol", mutate: func(a *Account) {
			a.Extra = map[string]any{"openai_passthrough": true}
			a.Credentials["model_mapping"] = map[string]any{"other": "target"}
		}, want: true},
		{name: "api key", model: "gpt-6.1-sol", mutate: func(a *Account) { a.Type = AccountTypeAPIKey }, want: true},
		{name: "setup token", model: "gpt-6.1-sol", mutate: func(a *Account) { a.Type = AccountTypeSetupToken }, want: true},
		{name: "backend web uses separate catalog", model: "gpt-6.1-sol", mutate: func(a *Account) { a.Type = AccountTypeWeb }, want: true},
		{name: "agent identity web is tiered", model: "gpt-6.1-sol", mutate: func(a *Account) { a.Type = AccountTypeWeb; a.Credentials["auth_mode"] = OpenAIAuthModeAgentIdentity }},
		{name: "responses public alias resolves paid", model: "public-alias", forward: "gpt-6.1-sol"},
		{name: "responses public paid name forwards free", model: "gpt-6.1-sol", forward: "gpt-5.6-terra", want: true},
		{name: "chat forward model", model: "gpt-6.1-sol", forward: "gpt-6.1-sol"},
		{name: "compact mapping wins", model: "gpt-6.1-sol", compact: true, mutate: func(a *Account) {
			a.Credentials["compact_model_mapping"] = map[string]any{"gpt-6.1-sol": "gpt-5.6-terra"}
		}, want: true},
		{name: "compact channel alias mapping wins", model: "public-alias", forward: "gpt-6.1-sol", compact: true, mutate: func(a *Account) {
			a.Credentials["compact_model_mapping"] = map[string]any{"gpt-6.1-sol": "gpt-5.6-terra"}
		}, want: true},
		{name: "compact mapping does not affect ordinary", model: "gpt-6.1-sol", mutate: func(a *Account) {
			a.Credentials["compact_model_mapping"] = map[string]any{"gpt-6.1-sol": "gpt-5.6-terra"}
		}},
		{name: "compact unrelated mapping does not own model", model: "gpt-6.1-sol", compact: true, mutate: func(a *Account) { a.Credentials["compact_model_mapping"] = map[string]any{"other": "gpt-5.6-terra"} }},
		{name: "supported catalog retains vendor gate", model: "deepseek-chat"},
		{name: "supported catalog retains retirement", model: "gpt-5.5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newOpenAIModelCatalogSettingRepo()
			repo.values[SettingKeyOpenAIFreeModelIDs] = `["gpt-5.6-terra","shared-model","deepseek-chat","gpt-5.5"]`
			settings := &SettingService{settingRepo: repo}
			account := openAIModelCatalogAccount(1, "free")
			if tc.mutate != nil {
				tc.mutate(&account)
			}
			ctx := withOpenAIModelListRequestSnapshot(context.Background())
			if tc.forward != "" {
				ctx = WithOpenAIForwardModel(ctx, tc.forward, tc.compact)
			}
			require.Equal(t, tc.want, isOpenAIAccountPersistentModelCompatible(ctx, &account, tc.model, tc.compact, settings))
			require.LessOrEqual(t, repo.reads, 1)
		})
	}
}

func TestOpenAIModelCatalogSpecialAccounts(t *testing.T) {
	for _, tc := range []struct {
		name    string
		account *Account
	}{
		{"setup token", &Account{Platform: PlatformOpenAI, Type: AccountTypeSetupToken}},
		{"api key", &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}},
		{"backend web", &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb}},
		{"firefly", &Account{Platform: PlatformOpenAI, Type: AccountTypeFireFly}},
		{"kiro", &Account{Platform: PlatformKiro, Type: AccountTypeOAuth}},
		{"excel", excelTestAccount()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newOpenAIModelCatalogSettingRepo()
			settings := &SettingService{settingRepo: repo}
			require.Equal(t, openAIModelListUnknown, settings.openAIModelListSupportForRequest(context.Background(), tc.account, "gpt-6.1-sol", false))
			require.Zero(t, repo.reads, "specialized paths do not read the text catalog")
		})
	}
}

func TestOpenAIModelCatalogSupportedRetainsEndpointGates(t *testing.T) {
	repo := newOpenAIModelCatalogSettingRepo()
	settings := &SettingService{settingRepo: repo}
	account := openAIModelCatalogAccount(1, "free")
	account.Extra = map[string]any{"openai_compact_mode": OpenAICompactModeForceOff}
	account.Credentials["auth_mode"] = OpenAIAuthModeAgentIdentity
	for _, capability := range []OpenAIEndpointCapability{OpenAIEndpointCapabilityEmbeddings, OpenAIEndpointCapabilityLive, OpenAIEndpointCapabilityImagesGenerations, OpenAIEndpointCapabilityResponsesCompact} {
		t.Run(string(capability), func(t *testing.T) {
			reason := openAICompatibleAccountEligibilityFailureReason(withOpenAIModelListRequestSnapshot(nil), &account, PlatformOpenAI, "gpt-5.6-terra", capability == OpenAIEndpointCapabilityResponsesCompact, capability, settings)
			require.NotEmpty(t, reason)
		})
	}
}

func TestOpenAIModelCatalogExactIDsAndKnownAliases(t *testing.T) {
	repo := newOpenAIModelCatalogSettingRepo()
	repo.values[SettingKeyOpenAIFreeModelIDs] = `["gpt-6.1-sol-high"]`
	settings := &SettingService{settingRepo: repo}
	account := openAIModelCatalogAccount(1, "free")
	for _, tc := range []struct {
		model string
		want  openAIModelListSupport
	}{
		{"gpt-6.1-sol-high", openAIModelListSupported},
		{"gpt-6.1-sol", openAIModelListUnsupported},
		{"gpt-6.1-terra", openAIModelListUnknown},
		{"gpt-6-sol", openAIModelListUnknown},
		{"openai/gpt-6.1-sol", openAIModelListUnsupported},
	} {
		t.Run(tc.model, func(t *testing.T) {
			require.Equal(t, tc.want, settings.openAIModelListSupportForRequest(withOpenAIModelListRequestSnapshot(nil), &account, tc.model, false))
		})
	}
}

func TestOpenAIModelCatalogStrictGatewayFallback(t *testing.T) {
	repo := newOpenAIModelCatalogSettingRepo()
	settings := &SettingService{settingRepo: repo}
	account := openAIModelCatalogAccount(1, "free")
	gateway := &GatewayService{settingService: settings}
	for _, tc := range []struct {
		model string
		want  bool
	}{
		{"gpt-5.6-terra", true}, {"gpt-6.1-sol", false}, {"custom-model", false},
	} {
		require.Equal(t, tc.want, gateway.isOpenAIModelListModelSupportedByAccount(context.Background(), &account, tc.model))
	}
	repo.err = errors.New("settings offline")
	require.False(t, gateway.isOpenAIModelListModelSupportedByAccount(context.Background(), &account, "gpt-6.1-sol"))
	require.False(t, gateway.isOpenAIModelListModelSupportedByAccount(context.Background(), &account, "custom-model"))
}

func TestOpenAIModelCatalogSelection(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		for _, sticky := range []bool{false, true} {
			name := "fallback"
			if advanced {
				name = "advanced"
			}
			if sticky {
				name += "/sticky"
			}
			t.Run(name, func(t *testing.T) {
				resetOpenAIAdvancedSchedulerSettingCacheForTest()
				groupID := int64(42001)
				free, paid := openAIModelCatalogAccount(1, "free"), openAIModelCatalogAccount(2, "plus")
				paid.Priority = 10
				var acquired []int64
				svc := newOpenAICompactionSchedulerTestService([]Account{free, paid}, advanced)
				repo := newOpenAIModelCatalogSettingRepo()
				svc.settingService = &SettingService{settingRepo: repo}
				svc.concurrencyService = NewConcurrencyService(schedulerTestConcurrencyCache{acquiredIDs: &acquired})
				session := ""
				if sticky {
					session = "catalog-sticky"
					require.NoError(t, svc.setStickySessionAccountID(context.Background(), &groupID, session, free.ID, time.Hour))
				}
				selection, _, err := svc.SelectAccountWithSchedulerForCapability(context.Background(), &groupID, "", session, "gpt-6.1-sol", nil, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponsesNative, false, true, false)
				require.NoError(t, err)
				require.NotNil(t, selection)
				t.Cleanup(func() { releaseOpenAIAccountSelection(selection) })
				require.Equal(t, paid.ID, selection.Account.ID)
				require.Equal(t, []int64{paid.ID}, acquired)
				require.Equal(t, 1, repo.reads, "candidate scan and fresh/DB rechecks share one read")
			})
		}
	}
}

func TestOpenAIModelCatalogLegacyLoadSelection(t *testing.T) {
	for _, batch := range []bool{false, true} {
		for _, sticky := range []bool{false, true} {
			name := "priority_lru"
			if batch {
				name = "load_batch"
			}
			if sticky {
				name += "/sticky"
			}
			t.Run(name, func(t *testing.T) {
				resetOpenAIAdvancedSchedulerSettingCacheForTest()
				free, paid := openAIModelCatalogAccount(1, "free"), openAIModelCatalogAccount(2, "plus")
				paid.Priority = 10
				svc := newOpenAICompactionSchedulerTestService([]Account{free, paid}, false)
				svc.cfg.Gateway.Scheduling.LoadBatchEnabled = batch
				repo := newOpenAIModelCatalogSettingRepo()
				svc.settingService = &SettingService{settingRepo: repo}
				var acquired []int64
				svc.concurrencyService = NewConcurrencyService(schedulerTestConcurrencyCache{acquiredIDs: &acquired})
				groupID := int64(42001)
				session := ""
				if sticky {
					session = "legacy-catalog-sticky"
					require.NoError(t, svc.setStickySessionAccountID(context.Background(), &groupID, session, free.ID, time.Hour))
				}
				selection, err := svc.SelectAccountWithLoadAwareness(context.Background(), &groupID, session, "gpt-6.1-sol", nil)
				require.NoError(t, err)
				require.NotNil(t, selection)
				require.Equal(t, paid.ID, selection.Account.ID)
				require.Equal(t, []int64{paid.ID}, acquired)
				releaseOpenAIAccountSelection(selection)
				require.Equal(t, 1, repo.reads)
			})
		}
	}
}

func TestOpenAIModelCatalogSelectionEmptyPool(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	svc := newOpenAICompactionSchedulerTestService(nil, true)
	repo := newOpenAIModelCatalogSettingRepo()
	svc.settingService = &SettingService{settingRepo: repo}
	groupID := int64(42001)
	selection, _, err := svc.SelectAccountWithScheduler(context.Background(), &groupID, "", "", "gpt-6.1-sol", nil, OpenAIUpstreamTransportAny, false)
	require.Error(t, err)
	require.Nil(t, selection)
	require.Zero(t, repo.reads)
}

func TestOpenAIModelCatalogPreviousResponse(t *testing.T) {
	for _, snapshot := range []bool{false, true} {
		for _, plan := range []string{"free", "plus"} {
			name := plan
			if snapshot {
				name += "/snapshot"
			}
			t.Run(name, func(t *testing.T) {
				account := openAIModelCatalogAccount(1, plan)
				account.Extra = map[string]any{"openai_oauth_responses_websockets_v2_enabled": true}
				svc := newOpenAICompactionSchedulerTestService([]Account{account}, true)
				svc.cfg = newSchedulerTestOpenAIWSV2Config()
				repo := newOpenAIModelCatalogSettingRepo()
				svc.settingService = &SettingService{settingRepo: repo}
				var acquired []int64
				svc.concurrencyService = NewConcurrencyService(schedulerTestConcurrencyCache{acquiredIDs: &acquired})
				if snapshot {
					svc.schedulerSnapshot = &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{accountsByID: map[int64]*Account{account.ID: &account}}}
				}
				groupID := int64(42001)
				require.NoError(t, svc.getOpenAIWSStateStore().BindResponseAccount(context.Background(), groupID, "resp_catalog", account.ID, time.Hour))
				selection, err := svc.SelectAccountByPreviousResponseID(context.Background(), &groupID, "resp_catalog", "gpt-6.1-sol", nil, false)
				require.NoError(t, err)
				if plan == "free" {
					require.Nil(t, selection)
					require.Empty(t, acquired)
				} else {
					require.NotNil(t, selection)
					require.Equal(t, []int64{account.ID}, acquired)
					releaseOpenAIAccountSelection(selection)
				}
				require.Equal(t, 1, repo.reads)
			})
		}
	}
}

type openAIModelCatalogChangingAccountRepo struct {
	schedulerTestOpenAIAccountRepo
	versions []Account
	reads    int
}

func (r *openAIModelCatalogChangingAccountRepo) GetByID(context.Context, int64) (*Account, error) {
	index := r.reads
	r.reads++
	if index >= len(r.versions) {
		index = len(r.versions) - 1
	}
	account := r.versions[index]
	return &account, nil
}

func TestOpenAIModelCatalogPreviousResponseDBRecheck(t *testing.T) {
	paid, free := openAIModelCatalogAccount(1, "plus"), openAIModelCatalogAccount(1, "free")
	paid.Extra = map[string]any{"openai_oauth_responses_websockets_v2_enabled": true}
	free.Extra = map[string]any{"openai_oauth_responses_websockets_v2_enabled": true}
	accountRepo := &openAIModelCatalogChangingAccountRepo{versions: []Account{paid, free}}
	svc := newOpenAICompactionSchedulerTestService([]Account{paid}, true)
	svc.accountRepo = accountRepo
	svc.cfg = newSchedulerTestOpenAIWSV2Config()
	svc.schedulerSnapshot = &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{accountsByID: map[int64]*Account{paid.ID: &paid}}}
	repo := newOpenAIModelCatalogSettingRepo()
	svc.settingService = &SettingService{settingRepo: repo}
	var acquired []int64
	svc.concurrencyService = NewConcurrencyService(schedulerTestConcurrencyCache{acquiredIDs: &acquired})
	groupID := int64(42001)
	require.NoError(t, svc.getOpenAIWSStateStore().BindResponseAccount(context.Background(), groupID, "resp_catalog_change", paid.ID, time.Hour))
	selection, err := svc.SelectAccountByPreviousResponseID(context.Background(), &groupID, "resp_catalog_change", "gpt-6.1-sol", nil, false)
	require.NoError(t, err)
	require.Nil(t, selection)
	require.Empty(t, acquired)
	require.Equal(t, 2, accountRepo.reads)
	require.Equal(t, 1, repo.reads)
}

func TestOpenAIModelCatalogFreshAndDBRechecks(t *testing.T) {
	account := openAIModelCatalogAccount(1, "free")
	repo := newOpenAIModelCatalogSettingRepo()
	svc := newOpenAICompactionSchedulerTestService([]Account{account}, true)
	svc.settingService = &SettingService{settingRepo: repo}
	groupID := int64(42001)
	req := OpenAIAccountScheduleRequest{GroupID: &groupID, Platform: PlatformOpenAI, RequestedModel: "gpt-6.1-sol"}
	ctx := withOpenAIModelListRequestSnapshot(nil)
	fresh, err := svc.resolveFreshSchedulableOpenAIAccountForScheduleWithError(ctx, &account, req, false)
	require.NoError(t, err)
	require.Nil(t, fresh)
	latest, err := svc.recheckSelectedOpenAIAccountFromDBForScheduleWithError(ctx, &account, req, false)
	require.NoError(t, err)
	require.Nil(t, latest)
	require.Equal(t, "model_not_supported", openAICompatibleAccountEligibilityFailureReason(ctx, &account, PlatformOpenAI, req.RequestedModel, false, OpenAIEndpointCapabilityAny, svc.settingService))
	require.Equal(t, 1, repo.reads)
}

func TestOpenAIModelCatalogUnmovablePreviousResponse(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	free, paid := openAIModelCatalogAccount(1, "free"), openAIModelCatalogAccount(2, "plus")
	svc := newOpenAICompactionSchedulerTestService([]Account{free, paid}, true)
	repo := newOpenAIModelCatalogSettingRepo()
	svc.settingService = &SettingService{settingRepo: repo}
	var acquired []int64
	svc.concurrencyService = NewConcurrencyService(schedulerTestConcurrencyCache{acquiredIDs: &acquired})
	groupID := int64(42001)
	require.NoError(t, svc.getOpenAIWSStateStore().BindResponseAccount(context.Background(), groupID, "resp_fixed", free.ID, time.Hour))
	selection, decision, err := svc.SelectAccountWithScheduler(context.Background(), &groupID, "resp_fixed", "", "gpt-6.1-sol", nil, OpenAIUpstreamTransportAny, false)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, selection)
	require.Equal(t, openAIAccountScheduleLayerPreviousResponse, decision.Layer)
	require.Equal(t, OpenAISelectionFailureReasonModelUnsupported, decision.FailureReason)
	require.Empty(t, acquired)
	require.Equal(t, 1, repo.reads)
}

func TestOpenAIModelCatalogDiagnosis(t *testing.T) {
	for _, tc := range []struct {
		name, plan, model  string
		readFailure, empty bool
		wantSupport        bool
	}{
		{name: "free permanently unsupported", plan: "free", model: "gpt-6.1-sol"},
		{name: "paid temporarily unavailable", plan: "plus", model: "gpt-6.1-sol", wantSupport: true},
		{name: "unknown model compatible", plan: "free", model: "custom-model", wantSupport: true},
		{name: "failed settings compatible", plan: "free", model: "gpt-6.1-sol", readFailure: true, wantSupport: true},
		{name: "empty pool", model: "gpt-6.1-sol", empty: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := openAIModelCatalogAccount(1, tc.plan)
			account.Schedulable = false
			accounts := []Account{account}
			if tc.empty {
				accounts = nil
			}
			repo := newOpenAIModelCatalogSettingRepo()
			if tc.readFailure {
				repo.err = errors.New("settings offline")
			}
			svc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: accounts}, settingService: &SettingService{settingRepo: repo}}
			groupID := int64(42001)
			diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), &groupID, tc.model, PlatformOpenAI)
			require.Equal(t, !tc.empty, diag.HasAccountsInPool)
			require.Equal(t, tc.wantSupport, diag.HasModelSupport)
			if tc.empty {
				require.Zero(t, repo.reads)
			} else {
				require.Equal(t, 1, repo.reads)
			}
		})
	}
}
