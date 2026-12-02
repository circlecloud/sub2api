//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAntigravityModelListTier_RequiresExplicitSavedPlan(t *testing.T) {
	for _, tc := range []struct {
		plan any
		want string
	}{
		{" Free ", "free"}, {"Pro", "paid"}, {"ULTRA", "paid"},
		{"free-tier", "free"}, {"g1-pro-tier", "paid"}, {"g1-ultra-tier", "paid"},
		{" G1-ULTRA-LITE-TIER ", "paid"}, {"g1-pro-plus-tier", "paid"},
		{"", ""}, {" ", ""}, {"Unknown", ""}, {"enterprise-tier", ""}, {"Abnormal", ""}, {nil, ""}, {42, ""},
	} {
		t.Run(fmt.Sprint(tc.plan), func(t *testing.T) {
			a := googleModelListTestAccount(1, "Free")
			a.Credentials["plan_type"] = tc.plan
			require.Equal(t, tc.want, antigravityModelListTier(&a))
		})
	}
	require.Empty(t, antigravityModelListTier(nil))
	a := googleModelListTestAccount(1, "Pro")
	a.Extra = map[string]any{"subscription_status": "abnormal"}
	require.Empty(t, antigravityModelListTier(&a))
}

func TestGoogleModelListService_FetchErrorsOmitSensitiveUpstreamCauses(t *testing.T) {
	var logs bytes.Buffer
	previousWriter := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previousWriter) })
	secret := errors.New("secret-token private upstream body")
	for _, upstreamErr := range []error{secret, newUpstreamModelSyncUpstreamError("safe message", secret), newUpstreamModelSyncConfigError("safe config message", secret)} {
		err := googleModelListFetchError(7, upstreamErr)
		require.NotContains(t, err.Error(), "secret-token")
		require.NotContains(t, err.Error(), "private upstream body")
		require.NotErrorIs(t, err, secret)
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/admin/settings/google/model-lists/sync", nil)
		require.True(t, response.ErrorFrom(ctx, err))
		require.NotContains(t, recorder.Body.String(), "secret-token")
	}
	require.NotContains(t, logs.String(), "secret-token")
	require.NotContains(t, logs.String(), "private upstream body")
}

func TestGoogleModelListService_UpstreamTierRequiresKnownTierIDs(t *testing.T) {
	for _, tc := range []struct{ payload, tier string }{
		{`{"currentTier":{"id":"free-tier"}}`, "free"},
		{`{"currentTier":{"id":"free-tier"},"paidTier":{"id":"g1-ultra-lite-tier"}}`, "paid"},
		{`{"currentTier":{"id":"free-tier"},"paidTier":{"id":"  "}}`, "free"},
		{`{"currentTier":{"id":"Free"}}`, ""},
		{`{"currentTier":{"id":"g1-pro-tier"},"paidTier":{"id":"unknown"}}`, ""},
	} {
		t.Run(tc.payload, func(t *testing.T) {
			var resp antigravity.LoadCodeAssistResponse
			require.NoError(t, json.Unmarshal([]byte(tc.payload), &resp))
			require.Equal(t, tc.tier, googleModelListUpstreamTier(&resp))
		})
	}
}

func TestGoogleModelListService_SearchCandidatesFiltersAndLimits(t *testing.T) {
	admin := &openAIModelListAdminStub{paginate: true}
	for i := int64(1); i <= 52; i++ {
		a := googleModelListTestAccount(i, "Unknown")
		a.Name = fmt.Sprintf("SOURCE unknown %d", i)
		admin.accounts = append(admin.accounts, a)
	}
	for i := int64(53); i <= 59; i++ {
		a := googleModelListTestAccount(i, "Pro")
		a.Name = fmt.Sprintf("SOURCE %d", i)
		admin.accounts = append(admin.accounts, a)
	}
	free := googleModelListTestAccount(60, "Free")
	free.Credentials["email"] = "source-free@example.com"
	admin.accounts = append(admin.accounts, free)
	svc := NewGoogleModelListService(admin, nil, nil, nil, nil)
	items, err := svc.SearchCandidates(nil, " PAID ", "source")
	require.NoError(t, err)
	require.Len(t, items, 5)
	require.Equal(t, int64(53), items[0].ID)
	require.Equal(t, 2, admin.listCalls)
	items, err = svc.SearchCandidates(nil, "", "source-free")
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, int64(60), items[0].ID)
	require.Equal(t, "source-free@example.com", items[0].Email)
	items, err = svc.SearchCandidates(nil, "paid", "source-free")
	require.NoError(t, err)
	require.NotNil(t, items)
	require.Empty(t, items, "text search cannot bypass the requested tier")
	admin.listCalls = 0
	items, err = svc.SearchCandidates(nil, "", "source")
	require.NoError(t, err)
	require.Len(t, items, 5)
	require.Equal(t, int64(1), items[0].ID)
	require.Equal(t, "Unknown", items[0].PlanType)
	require.Equal(t, 1, admin.listCalls, "unranked search stops after five candidates")
	_, err = svc.SearchCandidates(nil, "ultra", "")
	require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
}

func TestGoogleModelListService_SearchCandidatesFiltersSavedTiersAndKeepsUntieredQuotaSources(t *testing.T) {
	accounts := []Account{
		googleModelListTestAccount(1, "Free"), googleModelListTestAccount(2, "Unknown"),
		googleModelListTestAccount(3, "Pro"), googleModelListTestAccount(4, "g1-ultra-tier"),
		googleModelListTestAccount(5, "Pro"), googleModelListTestAccount(6, "Pro"),
		googleModelListTestAccount(7, "Pro"), googleModelListTestAccount(8, "Pro"),
		googleModelListTestAccount(10, "Pro"), googleModelListTestAccount(9, "Pro"),
	}
	accounts[4].Credentials = nil
	accounts[5].Type = AccountTypeAPIKey
	accounts[6].Platform = PlatformOpenAI
	accounts[7].Status = StatusDisabled
	delete(accounts[8].Credentials, "access_token")
	accounts[9].Extra = map[string]any{"subscription_status": "abnormal"}
	svc := NewGoogleModelListService(&openAIModelListAdminStub{accounts: accounts}, nil, nil, nil, nil)
	for _, tc := range []struct {
		tier string
		ids  []int64
	}{
		{"paid", []int64{3, 4}},
		{"free", []int64{1}},
		{"", []int64{1, 2, 3, 4, 9}},
	} {
		items, err := svc.SearchCandidates(nil, tc.tier, "")
		require.NoError(t, err)
		ids := make([]int64, 0, len(items))
		for _, item := range items {
			ids = append(ids, item.ID)
		}
		require.Equal(t, tc.ids, ids)
	}
}

func TestGoogleModelListService_SyncUsesLivePaidTierAndOnlyPatchesRequestedCatalog(t *testing.T) {
	svc, repo, fetcher, tokens := googleModelListTestService(t)
	// Saved Free is stale. The authoritative paidTier must win over currentTier.
	var upstream antigravity.LoadCodeAssistResponse
	require.NoError(t, json.Unmarshal([]byte(`{"currentTier":{"id":"free-tier"},"paidTier":{"id":"g1-pro-tier"}}`), &upstream))
	account := &svc.adminService.(*openAIModelListAdminStub).accounts[0]
	account.Credentials["model_mapping"] = map[string]any{"private-only": "private-only"}
	proxyID := int64(9)
	account.ProxyID = &proxyID
	account.Proxy = &Proxy{ID: proxyID, Protocol: "http", Host: "127.0.0.1", Port: 7777}
	beforeCredentials := mustGoogleSettingsJSON(t, account.Credentials)
	svc.loadCodeAssist = func(_ context.Context, token, proxyURL string) (*antigravity.LoadCodeAssistResponse, error) {
		require.Equal(t, "fresh-token", token)
		require.Equal(t, "http://127.0.0.1:7777", proxyURL)
		return &upstream, nil
	}
	fetcher.models = []string{" hydrogen-new ", "hydrogen-new", "gemini-other"}
	svc.modelFetcher = googleModelListFetchFunc(func(ctx context.Context, source *Account) ([]string, error) {
		require.NotSame(t, account, source)
		require.Equal(t, "Pro", source.GetCredential("plan_type"))
		require.Equal(t, account.Credentials["model_mapping"], source.Credentials["model_mapping"])
		return fetcher.FetchUpstreamSupportedModels(ctx, source)
	})
	calls := 0
	svc.settingService.SetOnUpdateCallback(func() { calls++ })
	candidates, err := svc.SearchCandidates(context.Background(), "paid", "account 1")
	require.NoError(t, err)
	require.Empty(t, candidates, "saved Free accounts are absent from Paid candidates")
	settings, err := svc.Sync(context.Background(), "paid", 1)
	require.NoError(t, err)
	require.Equal(t, []string{"hydrogen-new", "gemini-other"}, *settings.AntigravityPaidModelIDs)
	require.Equal(t, []string{"free-existing"}, *settings.AntigravityFreeModelIDs)
	require.Equal(t, []string{"public-existing"}, settings.AntigravityModelIDs)
	require.Equal(t, []AntigravityHiddenQuotaWindow{{GroupKey: "argon", Window: "weekly"}}, settings.AntigravityHiddenQuotaWindows)
	require.Len(t, repo.writes, 1)
	require.Equal(t, `["hydrogen-new","gemini-other"]`, repo.writes[0][SettingKeyAntigravityPaidModelIDs])
	require.Len(t, repo.writes[0], 2)
	require.Equal(t, "recommended", *settings.AntigravityPaidModelCatalog.Source)
	require.Equal(t, 1, calls)
	require.Equal(t, 1, tokens.calls)
	require.True(t, fetcher.called)
	require.JSONEq(t, string(beforeCredentials), string(mustGoogleSettingsJSON(t, account.Credentials)))
}

func TestGoogleModelListService_SyncFailuresPreserveEveryCatalog(t *testing.T) {
	for _, failure := range []string{"nil subscription", "missing tier", "unknown", "abnormal", "mismatch", "load error", "token error", "empty token", "fetch error", "empty models", "invalid models", "inactive", "wrong platform", "wrong type", "missing credentials", "read error"} {
		t.Run(failure, func(t *testing.T) {
			svc, repo, fetcher, tokens := googleModelListTestService(t)
			before := mustGoogleSettingsJSON(t, repo.data)
			upstream := &antigravity.LoadCodeAssistResponse{CurrentTier: &antigravity.TierInfo{ID: "free-tier"}}
			var loadErr error
			account := &svc.adminService.(*openAIModelListAdminStub).accounts[0]
			switch failure {
			case "nil subscription":
				upstream = nil
			case "missing tier":
				upstream = &antigravity.LoadCodeAssistResponse{}
			case "unknown":
				upstream.PaidTier = &antigravity.PaidTierInfo{ID: "enterprise-tier"}
			case "abnormal":
				upstream.IneligibleTiers = []*antigravity.IneligibleTier{{ReasonMessage: "ineligible"}}
			case "mismatch":
				upstream.PaidTier = &antigravity.PaidTierInfo{ID: "g1-pro-tier"}
			case "load error":
				loadErr = errors.New("subscription unavailable")
			case "token error":
				tokens.err = errors.New("refresh failed")
			case "empty token":
				tokens.token = " "
			case "fetch error":
				fetcher.err = errors.New("upstream unavailable")
			case "empty models":
				fetcher.models = nil
			case "invalid models":
				fetcher.models = []string{"good", "bad*"}
			case "inactive":
				account.Status = StatusDisabled
			case "wrong platform":
				account.Platform = PlatformGemini
			case "wrong type":
				account.Type = AccountTypeAPIKey
			case "missing credentials":
				account.Credentials = nil
			case "read error":
				repo.getMultipleErr = errors.New("repository unavailable")
			}
			svc.loadCodeAssist = func(context.Context, string, string) (*antigravity.LoadCodeAssistResponse, error) {
				return upstream, loadErr
			}
			calls := 0
			svc.settingService.SetOnUpdateCallback(func() { calls++ })
			settings, err := svc.Sync(context.Background(), "free", 1)
			require.Error(t, err)
			require.Nil(t, settings)
			require.Empty(t, repo.writes)
			require.Zero(t, calls)
			require.JSONEq(t, string(before), string(mustGoogleSettingsJSON(t, repo.data)))
			if failure != "fetch error" && failure != "empty models" && failure != "invalid models" {
				require.False(t, fetcher.called)
			}
		})
	}
}

func TestGoogleModelListService_SaveFailurePreservesCatalogsAndDoesNotNotify(t *testing.T) {
	svc, repo, _, _ := googleModelListTestService(t)
	before := mustGoogleSettingsJSON(t, repo.data)
	unavailable := errors.New("save unavailable")
	repo.setErr = unavailable
	calls := 0
	svc.settingService.SetOnUpdateCallback(func() { calls++ })
	settings, err := svc.Sync(context.Background(), "free", 1)
	require.ErrorIs(t, err, unavailable)
	require.Nil(t, settings)
	require.Zero(t, calls)
	require.JSONEq(t, string(before), string(mustGoogleSettingsJSON(t, repo.data)))
}

func TestGoogleModelListService_SyncRetainsCommittedReadFailure(t *testing.T) {
	svc, repo, _, _ := googleModelListTestService(t)
	repo.afterWrite = func(map[string]string) { repo.getMultipleErr = errors.New("read failed after save") }
	settings, err := svc.Sync(context.Background(), "free", 1)
	require.Nil(t, settings)
	require.Equal(t, "GOOGLE_SETTINGS_COMMITTED_READ_FAILED", infraerrors.Reason(err))
	require.Equal(t, `["new-model"]`, repo.data[SettingKeyAntigravityFreeModelIDs])
	require.Len(t, repo.writes, 1)
}

func TestGoogleModelListService_DualCatalogDefaultsToRecommendations(t *testing.T) {
	t.Setenv(antigravityForwardBaseURLEnv, "prod")
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		_, _ = fmt.Fprint(w, `{"models":{"model-a":{},"model-b":{},"model-c":{}},"agentModelSorts":[{"name":"Localized menu","groups":[{"modelIds":["model-b","missing","bad model"]},{"modelIds":["model-a","model-b"]}]}],"commandModelIds":["aux-only"]}`)
	}))
	defer server.Close()
	withAntigravityModelSyncEndpoints(t, server.URL, server.URL)
	svc, repo, _, _ := googleModelListTestService(t)
	account := antigravityModelSyncAccount("Free")
	account.ID, account.Status = 1, StatusActive
	svc.adminService = &openAIModelListAdminStub{accounts: []Account{*account}}
	svc.modelFetcher = antigravityModelSyncService()
	settings, err := svc.Sync(context.Background(), "free", 1)
	require.NoError(t, err)
	require.Equal(t, 1, requests, "both catalogs must come from one model request")
	require.Equal(t, []string{"model-b", "model-a"}, *settings.AntigravityFreeModelIDs)
	require.Equal(t, []string{"model-a", "model-b", "model-c"}, settings.AntigravityFreeModelCatalog.All)
	require.Equal(t, "recommended", *settings.AntigravityFreeModelCatalog.Source)
	require.Equal(t, []GoogleModelSyncWarning{{Code: "invalid_recommended_models", Count: 2}}, settings.ModelSyncWarnings)
	require.NotContains(t, repo.data[SettingKeyAntigravityFreeModelCatalog], "aux-only")
	var patch GoogleSettingsPatch
	require.NoError(t, json.Unmarshal([]byte(`{"antigravity_free_model_source":"all"}`), &patch))
	settings, err = svc.settingService.UpdateGoogleSettings(context.Background(), &patch)
	require.NoError(t, err)
	require.Equal(t, settings.AntigravityFreeModelCatalog.All, *settings.AntigravityFreeModelIDs)
	settings, err = svc.Sync(context.Background(), "free", 1)
	require.NoError(t, err)
	require.Equal(t, "all", *settings.AntigravityFreeModelCatalog.Source)
	require.Equal(t, settings.AntigravityFreeModelCatalog.All, *settings.AntigravityFreeModelIDs)
	require.NoError(t, json.Unmarshal([]byte(`{"antigravity_free_model_ids":["manual-only"]}`), &patch))
	settings, err = svc.settingService.UpdateGoogleSettings(context.Background(), &patch)
	require.NoError(t, err)
	require.Nil(t, settings.AntigravityFreeModelCatalog.Source)
	require.Len(t, settings.AntigravityFreeModelCatalog.All, 3)
	require.NoError(t, json.Unmarshal([]byte(`{"antigravity_free_model_ids":null}`), &patch))
	settings, err = svc.settingService.UpdateGoogleSettings(context.Background(), &patch)
	require.NoError(t, err)
	require.Nil(t, settings.AntigravityFreeModelIDs)
	require.Len(t, settings.AntigravityFreeModelCatalog.All, 3)
	ids := []string{"ambiguous"}
	source := "all"
	pointer := &ids
	_, err = svc.settingService.UpdateGoogleSettings(context.Background(), &GoogleSettingsPatch{AntigravityFreeModelIDs: &pointer, AntigravityFreeModelSource: &source})
	require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
}

func TestGoogleModelListService_MissingRecommendationsPreserveEffectiveCatalog(t *testing.T) {
	svc, repo, _, _ := googleModelListTestService(t)
	fetched, err := parseGoogleUpstreamModelCatalog(&antigravity.FetchAvailableModelsResponse{Models: map[string]antigravity.ModelInfo{"complete-only": {}}})
	require.NoError(t, err)
	svc.modelFetcher = googleModelCatalogFetchFunc(func(context.Context, *Account) (*GoogleUpstreamModelCatalog, error) { return fetched, nil })
	settings, err := svc.Sync(context.Background(), "free", 1)
	require.NoError(t, err)
	require.Equal(t, []string{"free-existing"}, *settings.AntigravityFreeModelIDs)
	require.Nil(t, settings.AntigravityFreeModelCatalog.Recommended)
	require.Nil(t, settings.AntigravityFreeModelCatalog.Source)
	require.Equal(t, []GoogleModelSyncWarning{{Code: "recommended_unavailable"}}, settings.ModelSyncWarnings)
	require.NotContains(t, repo.writes[0], SettingKeyAntigravityFreeModelIDs)
	all := "all"
	_, err = svc.settingService.UpdateGoogleSettings(context.Background(), &GoogleSettingsPatch{AntigravityFreeModelSource: &all})
	require.NoError(t, err)
	fetched.All = []string{"new-complete-only"}
	settings, err = svc.Sync(context.Background(), "free", 1)
	require.NoError(t, err)
	require.Equal(t, []string{"new-complete-only"}, *settings.AntigravityFreeModelIDs)
	require.Equal(t, "all", *settings.AntigravityFreeModelCatalog.Source)
	again, err := svc.settingService.GetGoogleSettings(context.Background())
	require.NoError(t, err)
	require.Empty(t, again.ModelSyncWarnings)
}

type googleModelCatalogFetchFunc func(context.Context, *Account) (*GoogleUpstreamModelCatalog, error)

func (f googleModelCatalogFetchFunc) FetchAntigravityModelCatalog(ctx context.Context, account *Account) (*GoogleUpstreamModelCatalog, error) {
	return f(ctx, account)
}

func googleModelListTestAccount(id int64, plan string) Account {
	return Account{ID: id, Name: fmt.Sprintf("account %d", id), Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusActive,
		Credentials: map[string]any{"access_token": "saved-token", "plan_type": plan}}
}

func googleModelListTestService(t *testing.T) (*GoogleModelListService, *googleSettingsTestRepo, *openAIModelListFetcherServiceStub, *googleModelListTokenStub) {
	t.Helper()
	repo := &googleSettingsTestRepo{kiroTestSettingRepo: newKiroTestSettingRepo()}
	repo.data[SettingKeyAntigravityModelIDs] = `["public-existing"]`
	repo.data[SettingKeyAntigravityFreeModelIDs] = `["free-existing"]`
	repo.data[SettingKeyAntigravityPaidModelIDs] = `["paid-existing"]`
	repo.data[SettingKeyAntigravityHiddenQuotaWindows] = `[{"group_key":"argon","window":"weekly"}]`
	fetcher := &openAIModelListFetcherServiceStub{models: []string{"new-model"}}
	tokens := &googleModelListTokenStub{token: "fresh-token"}
	svc := NewGoogleModelListService(&openAIModelListAdminStub{accounts: []Account{googleModelListTestAccount(1, "Free")}}, &SettingService{settingRepo: repo}, fetcher, tokens, nil)
	svc.loadCodeAssist = func(context.Context, string, string) (*antigravity.LoadCodeAssistResponse, error) {
		return &antigravity.LoadCodeAssistResponse{CurrentTier: &antigravity.TierInfo{ID: "free-tier"}}, nil
	}
	return svc, repo, fetcher, tokens
}

type googleModelListFetchFunc func(context.Context, *Account) ([]string, error)

func (f googleModelListFetchFunc) FetchAntigravityModelCatalog(ctx context.Context, account *Account) (*GoogleUpstreamModelCatalog, error) {
	ids, err := f(ctx, account)
	recommended, _ := normalizeAntigravityModelIDs(ids)
	return &GoogleUpstreamModelCatalog{All: ids, Recommended: recommended}, err
}

func (s *openAIModelListFetcherServiceStub) FetchAntigravityModelCatalog(ctx context.Context, account *Account) (*GoogleUpstreamModelCatalog, error) {
	ids, err := s.FetchUpstreamSupportedModels(ctx, account)
	recommended, _ := normalizeAntigravityModelIDs(ids)
	return &GoogleUpstreamModelCatalog{All: ids, Recommended: recommended}, err
}

type googleModelListTokenStub struct {
	token string
	err   error
	calls int
}

func (s *googleModelListTokenStub) GetAccessToken(context.Context, *Account) (string, error) {
	s.calls++
	return s.token, s.err
}
