package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type siwcModelHTTP struct {
	HTTPUpstream
	do func(*http.Request, string, int64, int) (*http.Response, error)
}

func (h *siwcModelHTTP) Do(req *http.Request, proxy string, id int64, concurrency int) (*http.Response, error) {
	return h.do(req, proxy, id, concurrency)
}

type siwcModelRepo struct {
	*siwcTestAccountRepo
	batchReads int
}

func (r *siwcModelRepo) GetByIDs(ctx context.Context, ids []int64) ([]*Account, error) {
	r.batchReads++
	return r.siwcTestAccountRepo.GetByIDs(ctx, ids)
}

func newSIWCModelGateway(t *testing.T, accounts ...*Account) (*OpenAIGatewayService, *siwcModelRepo, *siwcModelHTTP) {
	t.Helper()
	repo := &siwcModelRepo{siwcTestAccountRepo: &siwcTestAccountRepo{accounts: siwcRuntimeTestAccounts(accounts...)}}
	httpClient := &siwcModelHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		t.Fatal("SIWC model configuration must have no upstream requests")
		return nil, nil
	}}
	gateway := &OpenAIGatewayService{accountRepo: repo, httpUpstream: httpClient, openAITokenProvider: NewOpenAITokenProvider(repo, nil, nil)}
	return gateway, repo, httpClient
}

func siwcTestModelSettings(models ...string) *SettingService {
	encoded, _ := json.Marshal(models)
	return &SettingService{settingRepo: &modelRouterBlockRepo{values: map[string]string{
		SettingKeyOpenAISIWCFreeModelIDs: string(encoded),
		SettingKeyOpenAISIWCPaidModelIDs: string(encoded),
	}}}
}

type siwcSettingsOnRead struct {
	SettingRepository
	onRead func()
}

func (r *siwcSettingsOnRead) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	if slices.Contains(keys, SettingKeyOpenAISIWCFreeModelIDs) {
		r.onRead()
	}
	return r.SettingRepository.GetMultiple(ctx, keys)
}

func siwcTestDispatchModel(ctx context.Context, gateway *OpenAIGatewayService, account *Account, requested string) (string, error) {
	body, _ := json.Marshal(map[string]string{"model": requested, "input": "synthetic text"})
	request, err := gateway.buildOpenAISiwcUpstreamRequest(ctx, nil, account, body)
	if err != nil {
		return "", err
	}
	defer request.Body.Close()
	var payload struct {
		Model string `json:"model"`
	}
	err = json.NewDecoder(request.Body).Decode(&payload)
	return payload.Model, err
}

func siwcModelsResponse(body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestSIWCModelAvailableSignatureForPlanSharesFreeAndBasicTier(t *testing.T) {
	account := siwcInferenceAccount(1)
	free := SIWCModelAvailableSignatureForPlan(account, "free")
	paid := SIWCModelAvailableSignatureForPlan(account, "plus")
	require.NotEqual(t, free, paid)
	require.Equal(t, free, SIWCModelAvailableSignatureForPlan(account, " BaSiC "))
	require.Equal(t, paid, SIWCModelAvailableSignatureForPlan(account, "unknown"))
	require.Equal(t, paid, SIWCModelAvailableSignatureForPlan(account, ""))
}

func TestSIWCModelTierUsesCurrentParentPlanAndNarrowsMapping(t *testing.T) {
	ctx := context.Background()
	account := siwcInferenceAccount(1)
	account.Credentials["plan_type"] = "plus"
	account.Credentials["model_mapping"] = map[string]any{"public-alias": "free-visible", "paid-alias": "paid-visible", "legacy": "legacy", "free-*": "missing"}
	account.Extra = map[string]any{OpenAISiwcModelCatalogExtraKey: map[string]any{"models": []string{"legacy"}}}
	gateway, repo, _ := newSIWCModelGateway(t, account)
	gateway.settingService = siwcTestModelSettings("paid-visible")
	require.NoError(t, gateway.settingService.settingRepo.SetMultiple(ctx, map[string]string{SettingKeyOpenAISIWCFreeModelIDs: `["free-visible"]`}))
	parent := repo.accounts[*account.ParentAccountID]
	parent.Credentials["plan_type"] = "basic"
	ids, err := ResolveSIWCModelIDs(ctx, repo, gateway.settingService, account)
	require.NoError(t, err)
	require.Equal(t, []string{"public-alias"}, ids)
	actual, err := siwcTestDispatchModel(ctx, gateway, account, "public-alias")
	require.NoError(t, err)
	require.Equal(t, "free-visible", actual)
	for _, model := range []string{"legacy", "free-visible", "paid-alias"} {
		_, err := siwcTestDispatchModel(ctx, gateway, account, model)
		require.Equal(t, "OPENAI_SIWC_MODEL_NOT_AVAILABLE", infraerrors.Reason(err))
	}
	parent.Credentials["plan_type"] = "business"
	ids, err = ResolveSIWCModelIDs(ctx, repo, gateway.settingService, account)
	require.NoError(t, err)
	require.Equal(t, []string{"paid-alias"}, ids)
	delete(repo.accounts, parent.ID)
	_, err = ResolveSIWCModelIDs(ctx, repo, gateway.settingService, account)
	require.Equal(t, "OPENAI_SIWC_PARENT_IDENTITY_MISMATCH", infraerrors.Reason(err))
}

func TestSIWCModelProjectionBatchesIdentityAndRejectsUnavailableSettings(t *testing.T) {
	ctx := context.Background()
	one, two := siwcInferenceAccount(1), siwcInferenceAccount(2)
	gateway, repo, _ := newSIWCModelGateway(t, one, two)
	ids := gateway.settingService.SIWCModelIDsForPlan(ctx, "paid")
	require.NotEmpty(t, ids)
	gateway.settingService = &SettingService{settingRepo: &modelRouterBlockRepo{err: errors.New("settings unavailable")}}
	accounts, err := projectSIWCModels(ctx, repo, gateway.settingService, []Account{*one, *two})
	require.NoError(t, err)
	require.Len(t, accounts, 2)
	require.Equal(t, 1, repo.batchReads)
	for i := range accounts {
		require.Empty(t, AccountAvailableModelIDs(ctx, gateway.settingService, &accounts[i]))
		require.False(t, isOpenAIAccountPersistentModelCompatible(ctx, &accounts[i], ids[0], false, gateway.settingService))
	}
	_, err = siwcTestDispatchModel(ctx, gateway, one, ids[0])
	require.Equal(t, "OPENAI_SIWC_MODEL_NOT_AVAILABLE", infraerrors.Reason(err))
}
