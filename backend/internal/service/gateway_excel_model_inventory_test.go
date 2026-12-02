//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/require"
)

type excelInventoryRepo struct {
	modelsListAccountRepoStub
	parent      *Account
	parentCalls int
	parentErr   error
}

func (r *excelInventoryRepo) GetByID(context.Context, int64) (*Account, error) {
	r.parentCalls++
	return r.parent, r.parentErr
}

func (r *excelInventoryRepo) ListModelAvailabilityCandidates(context.Context, *int64, []string, bool) ([]Account, error) {
	return r.all, nil
}

func TestExcelModelInventoryDiagnosisParentFailures(t *testing.T) {
	id := int64(1)
	shadow := Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &id, UpstreamProtocol: UpstreamProtocolExcel}
	repo := &excelInventoryRepo{modelsListAccountRepoStub: modelsListAccountRepoStub{all: []Account{shadow}}}
	svc := &GatewayService{accountRepo: repo}
	for _, tc := range []struct {
		name    string
		err     error
		support bool
	}{{"missing", ErrAccountNotFound, false}, {"internal", errors.New("database unavailable"), true}} {
		t.Run(tc.name, func(t *testing.T) {
			repo.parentErr = tc.err
			diagnosis := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "custom", PlatformOpenAI)
			require.True(t, diagnosis.HasAccountsInPool)
			require.Equal(t, tc.support, diagnosis.HasModelSupport)
		})
	}
}

func TestExcelModelInventoryParentTierAndEmpty(t *testing.T) {
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
	ctx := context.Background()
	parentID := int64(10)
	parent := &Account{ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "free"}}
	shadow := Account{ID: 11, Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &parentID, UpstreamProtocol: UpstreamProtocolExcel}
	repo := &excelInventoryRepo{modelsListAccountRepoStub: modelsListAccountRepoStub{all: []Account{shadow, shadow}}, parent: parent}
	settingsRepo := &gatewayModelsSettingRepoStub{values: map[string]string{SettingKeyOpenAIExcelFreeModels: `["free-custom"]`, SettingKeyOpenAIExcelPaidModels: `["paid-custom"]`}}
	settings := &SettingService{settingRepo: settingsRepo}
	svc := &GatewayService{accountRepo: repo, settingService: settings, modelsListCache: cache.New(time.Minute, time.Minute), modelsListCacheTTL: time.Minute}
	require.Equal(t, []string{"free-custom"}, svc.GetAvailableModels(ctx, nil, PlatformOpenAI))
	require.Equal(t, 1, repo.parentCalls)
	require.True(t, svc.DiagnoseModelAvailabilityForPlatform(ctx, nil, "free-custom", PlatformOpenAI).HasModelSupport)
	require.False(t, svc.DiagnoseModelAvailabilityForPlatform(ctx, nil, "gpt-5", PlatformOpenAI).HasModelSupport)
	repo.parentCalls = 1
	require.Nil(t, shadow.Credentials)
	parent.Credentials["plan_type"] = "plus"
	require.Equal(t, []string{"paid-custom"}, svc.GetAvailableModels(ctx, nil, PlatformOpenAI))
	require.Equal(t, 2, repo.parentCalls)
	repo.parent = nil
	models := svc.GetAvailableModels(ctx, nil, PlatformOpenAI)
	require.NotNil(t, models)
	require.Empty(t, models)
	require.NotNil(t, cloneStringSlice(models))
	repo.parent = parent
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	svc.settingService = &SettingService{settingRepo: &gatewayModelsSettingRepoStub{values: map[string]string{SettingKeyOpenAIExcelFreeModels: `[]`, SettingKeyOpenAIExcelPaidModels: `[]`}}}
	require.NotNil(t, svc.GetAvailableModels(ctx, nil, PlatformOpenAI))
	require.Empty(t, svc.GetAvailableModels(ctx, nil, PlatformOpenAI))
	repo.all = append(repo.all, Account{ID: 20, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"model_mapping": map[string]any{"normal-model": "normal-model"}}})
	require.Equal(t, []string{"normal-model"}, svc.GetAvailableModels(ctx, nil, PlatformOpenAI))
}

func TestExcelModelInventoryBypassesExistingOrdinaryCache(t *testing.T) {
	id := int64(1)
	repo := &excelInventoryRepo{modelsListAccountRepoStub: modelsListAccountRepoStub{all: []Account{{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"model_mapping": map[string]any{"normal": "normal"}}}}}}
	svc := &GatewayService{accountRepo: repo, modelsListCache: cache.New(time.Minute, time.Minute), modelsListCacheTTL: time.Minute}
	require.Equal(t, []string{"normal"}, svc.GetAvailableModels(context.Background(), nil, PlatformOpenAI))
	repo.all = []Account{{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &id, UpstreamProtocol: UpstreamProtocolExcel}}
	models := svc.GetAvailableModels(context.Background(), nil, PlatformOpenAI)
	require.NotNil(t, models)
	require.Empty(t, models)
}

func TestExcelModelInventoryGroupCandidatesPreserveDefaults(t *testing.T) {
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
	id := int64(1)
	repo := &excelInventoryRepo{modelsListAccountRepoStub: modelsListAccountRepoStub{byGroup: map[int64][]Account{9: {{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &id, UpstreamProtocol: UpstreamProtocolExcel}}}}, parent: &Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "free"}}}
	svc := &adminServiceImpl{accountRepo: repo, groupRepo: &groupModelsCandidatesGroupRepoStub{groups: map[int64]*Group{9: {ID: 9, Platform: PlatformOpenAI}}}, settingService: &SettingService{settingRepo: &gatewayModelsSettingRepoStub{values: map[string]string{SettingKeyOpenAIExcelFreeModels: `["excel-custom"]`}}}}
	models, err := svc.GetGroupModelsListCandidates(context.Background(), 9, PlatformOpenAI)
	require.NoError(t, err)
	require.Contains(t, models, "excel-custom")
	for _, model := range defaultModelsListCandidateIDs(PlatformOpenAI) {
		require.Contains(t, models, model)
	}
}

func TestExcelModelInventoryInvalidParentClosesExplicitMapping(t *testing.T) {
	id := int64(1)
	account := &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &id, UpstreamProtocol: UpstreamProtocolExcel, Credentials: map[string]any{"model_mapping": map[string]any{"explicit": "explicit"}}}
	projected := ProjectAccountsForModelInventory(context.Background(), nil, []*Account{account}, func(context.Context, int64) (*Account, error) {
		return &Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, nil
	})
	require.Empty(t, AccountAvailableModelIDs(context.Background(), nil, projected[0]))
	require.Contains(t, account.GetModelMapping(), "explicit")
}

func TestOpenAIExcelModelAvailabilityIgnoresImageAdmission(t *testing.T) {
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
	parentID := int64(30)
	parent := &Account{ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "plus"}}
	shadow := Account{ID: 31, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, ParentAccountID: &parentID, UpstreamProtocol: UpstreamProtocolExcel}
	repo := &excelInventoryRepo{modelsListAccountRepoStub: modelsListAccountRepoStub{all: []Account{shadow}}, parent: parent}
	settings := &SettingService{settingRepo: &gatewayModelsSettingRepoStub{values: map[string]string{SettingKeyOpenAIExcelPaidModels: `["paid-custom"]`}}}
	svc := &OpenAIGatewayService{accountRepo: repo, settingService: settings}
	forced := WithOpenAIImageGenerationToolMode(WithOpenAIImageGenerationIntent(context.Background()), OpenAIImageGenerationToolForced)
	for _, tc := range []struct {
		name      string
		ctx       context.Context
		model     string
		parentErr error
		support   bool
	}{
		{"text", context.Background(), "paid-custom", nil, true},
		{"image_intent", WithOpenAIImageGenerationIntent(context.Background()), "paid-custom", nil, true},
		{"forced_tool", forced, "paid-custom", nil, true},
		{"unlisted_model", forced, "gpt-5", nil, false},
		{"parent_missing", context.Background(), "paid-custom", ErrAccountNotFound, false},
		{"parent_read_failed", context.Background(), "gpt-5", errors.New("database unavailable"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo.parentErr = tc.parentErr
			diagnosis := svc.DiagnoseModelAvailabilityForPlatform(tc.ctx, nil, tc.model, PlatformOpenAI)
			require.True(t, diagnosis.HasAccountsInPool)
			require.Equal(t, tc.support, diagnosis.HasModelSupport)
		})
	}
}
