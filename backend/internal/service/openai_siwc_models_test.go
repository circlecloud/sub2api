package service

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	catalogs  int
	beforeGet func()
}

func (r *siwcModelRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	if r.beforeGet != nil {
		r.beforeGet()
	}
	return r.siwcTestAccountRepo.GetByID(ctx, id)
}

func (r *siwcModelRepo) BeginOpenAISiwcModelCatalogRefresh(_ context.Context, id int64, epoch string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	account := r.accounts[id]
	if ValidateOpenAISiwcInferenceAccount(account) != nil || OpenAISiwcCredentialEpoch(account) != epoch {
		return 0, nil
	}
	var revision int64
	body, _ := json.Marshal(account.Extra[OpenAISiwcModelCatalogRevisionExtraKey])
	_ = json.Unmarshal(body, &revision)
	revision++
	extra := maps.Clone(account.Extra)
	if extra == nil {
		extra = make(map[string]any)
	}
	extra[OpenAISiwcModelCatalogRevisionExtraKey] = revision
	account.Extra = extra
	return revision, nil
}
func (r *siwcModelRepo) UpdateOpenAISiwcModelCatalogIfUnchanged(_ context.Context, id int64, epoch string, snapshot OpenAISiwcModelCatalogSnapshot) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	account := r.accounts[id]
	if ValidateOpenAISiwcInferenceAccount(account) != nil || OpenAISiwcCredentialEpoch(account) != epoch {
		return false, nil
	}
	if account.Extra[OpenAISiwcModelCatalogRevisionExtraKey] != snapshot.RefreshRevision {
		return false, nil
	}
	extra := maps.Clone(account.Extra)
	if extra == nil {
		extra = make(map[string]any)
	}
	extra[OpenAISiwcModelCatalogExtraKey] = snapshot
	account.Extra = extra
	r.catalogs++
	return true, nil
}

func newSIWCModelGateway(t *testing.T, accounts ...*Account) (*OpenAIGatewayService, *siwcModelRepo, *siwcModelHTTP) {
	t.Helper()
	repo := &siwcModelRepo{siwcTestAccountRepo: &siwcTestAccountRepo{accounts: make(map[int64]*Account)}}
	for _, account := range accounts {
		repo.accounts[account.ID] = account
	}
	httpClient := &siwcModelHTTP{}
	gateway := &OpenAIGatewayService{accountRepo: repo, httpUpstream: httpClient, openAITokenProvider: NewOpenAITokenProvider(repo, nil, nil)}
	return gateway, repo, httpClient
}
func siwcModelsResponse(body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestSIWCModelsUseVisibleSlugDisplayNameOrderAndExplicitCapabilities(t *testing.T) {
	catalog, body, err := parseOpenAISiwcModelCatalog([]byte(`{"models":[{"id":"ignored-id","slug":"z-visible","display_name":"Z Display","visibility":"list","capabilities":{"reasoning":true,"vision":"yes","web_search":null,"private":true}},{"slug":"hidden","visibility":"hide"},{"slug":"a-visible","display_name":"A Display","visibility":"list"}]}`))
	require.NoError(t, err)
	require.Equal(t, []string{"z-visible", "a-visible"}, catalog.Models)
	require.Equal(t, "Z Display", catalog.Metadata["z-visible"].DisplayName)
	require.Equal(t, map[string]bool{"reasoning": true}, catalog.Metadata["z-visible"].Capabilities)
	require.Nil(t, catalog.Metadata["a-visible"].Reasoning, "model names never imply capability")
	_, entries, err := modelCatalogEntries(body, "data")
	require.NoError(t, err)
	require.Contains(t, string(entries[0]), `"id":"z-visible"`)
	require.NotContains(t, string(body), "ignored-id")
	require.NotContains(t, string(body), "hidden")
	for _, malformed := range []string{`{}`, `{"models":null}`, `{"data":[]}`, `{"models":{}}`, `{"models":[{"slug":"*","visibility":"list"}]}`, `{"models":[3]}`} {
		_, _, err := parseOpenAISiwcModelCatalog([]byte(malformed))
		require.Error(t, err)
	}
	empty, body, err := parseOpenAISiwcModelCatalog([]byte(`{"models":[]}`))
	require.NoError(t, err)
	require.Empty(t, empty.Models)
	require.JSONEq(t, `{"object":"list","data":[]}`, string(body))
}

func TestSIWCModelCatalogFixedPublicURLAndAccountCredentialIsolation(t *testing.T) {
	one, two := siwcInferenceAccount(1), siwcInferenceAccount(2)
	one.Credentials["base_url"] = "https://forbidden.invalid/private"
	one.Credentials["chatgpt_account_id"] = "must-not-be-forwarded"
	gateway, repo, httpClient := newSIWCModelGateway(t, one, two)
	var calls atomic.Int32
	httpClient.do = func(req *http.Request, proxy string, id int64, _ int) (*http.Response, error) {
		calls.Add(1)
		require.Equal(t, http.MethodGet, req.Method)
		require.Equal(t, OpenAISiwcModelsURL, req.URL.String())
		require.True(t, HTTPUpstreamRedirectsDisabled(req.Context()))
		require.Equal(t, "", proxy)
		require.Len(t, req.Header, 2)
		require.Equal(t, "application/json", req.Header.Get("Accept"))
		require.Equal(t, repo.accounts[id].GetCredential("access_token"), strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer "))
		if id == 1 {
			return siwcModelsResponse(`{"models":[{"slug":"one-only","visibility":"list"}]}`), nil
		}
		return siwcModelsResponse(`{"models":[{"slug":"two-only","visibility":"list"}]}`), nil
	}
	first, err := gateway.FetchOpenAIModelsList(context.Background(), one)
	require.NoError(t, err)
	_, err = gateway.FetchOpenAIModelsList(context.Background(), two)
	require.NoError(t, err)
	_, err = gateway.FetchOpenAIModelsList(context.Background(), one)
	require.NoError(t, err)
	require.Equal(t, int32(2), calls.Load())
	require.Contains(t, string(first.Body), "one-only")
	require.NotContains(t, string(first.Body), "two-only")
	one.Credentials["access_token"], one.Credentials["_token_version"] = "synthetic-rotated", int64(2)
	_, err = gateway.FetchOpenAIModelsList(context.Background(), one)
	require.NoError(t, err)
	require.Equal(t, int32(3), calls.Load(), "rotation cannot reuse the previous epoch's catalog")
}

func TestSIWCModelMappingOnlyNarrowsAccountDirectory(t *testing.T) {
	account := siwcInferenceAccount(1)
	account.Credentials["model_mapping"] = map[string]any{"public-alias": "visible", "forged-alias": "absent"}
	gateway, repo, httpClient := newSIWCModelGateway(t, account)
	httpClient.do = func(*http.Request, string, int64, int) (*http.Response, error) {
		return siwcModelsResponse(`{"models":[{"slug":"visible","display_name":"Visible Name","visibility":"list"}]}`), nil
	}
	target, err := gateway.ValidateSIWCModel(context.Background(), account, "public-alias")
	require.NoError(t, err)
	require.Equal(t, "visible", target)
	for _, model := range []string{"forged-alias", "absent", "visible"} {
		_, err = gateway.ValidateSIWCModel(context.Background(), account, model)
		require.Equal(t, "OPENAI_SIWC_MODEL_NOT_AVAILABLE", infraerrors.Reason(err))
	}
	fresh, err := repo.GetByID(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, []string{"public-alias"}, AccountAvailableModelIDs(context.Background(), nil, fresh))
	require.True(t, fresh.IsModelSupported("public-alias"))
	require.False(t, fresh.IsModelSupported("forged-alias"))
	response, err := gateway.FetchOpenAIModelsList(context.Background(), fresh)
	require.NoError(t, err)
	projected, err := projectAccountModelsBody(response.Body, fresh, nil, false)
	require.NoError(t, err)
	require.Contains(t, string(projected), "public-alias")
	require.NotContains(t, string(projected), "forged-alias")
	group := &Group{ModelAllowlist: GroupModelAllowlist{Enabled: true, Models: []string{"forged-alias"}}}
	require.Empty(t, group.ModelAllowlist.FilterForListing(OpenAISiwcConfiguredModelIDs(fresh)))
}

func TestSIWCUnknownAndExpiredCatalogNeverUsesGlobalOrStaticDefaults(t *testing.T) {
	account := siwcInferenceAccount(1)
	require.Empty(t, AccountAvailableModelIDs(context.Background(), nil, account))
	require.Empty(t, (*SettingService)(nil).OpenAIModelIDsForAccount(context.Background(), account))
	require.False(t, IsOpenAIModelListAccount(account))
	require.False(t, account.IsModelSupported("gpt-6-luna"))
	require.Equal(t, []string{"only-visible"}, supplementUnmappedOpenAIModels([]Account{*account}, []string{"only-visible"}))
	account.Extra = map[string]any{OpenAISiwcModelCatalogExtraKey: OpenAISiwcModelCatalogSnapshot{Version: 1, CredentialEpoch: OpenAISiwcCredentialEpoch(account), SyncedAt: time.Now().UTC().Format(time.RFC3339), Models: []string{"z-visible", "a-visible"}}}
	require.Equal(t, []string{"z-visible", "a-visible"}, AccountAvailableModelIDs(context.Background(), nil, account))
	require.Equal(t, []string{"z-visible", "a-visible"}, (*SettingService)(nil).OpenAIModelIDsForAccount(context.Background(), account))
	snapshot := account.Extra[OpenAISiwcModelCatalogExtraKey].(OpenAISiwcModelCatalogSnapshot)
	snapshot.SyncedAt = time.Now().Add(-openAISiwcModelCatalogTTL - time.Minute).UTC().Format(time.RFC3339)
	account.Extra[OpenAISiwcModelCatalogExtraKey] = snapshot
	require.Empty(t, OpenAISiwcConfiguredModelIDs(account))
	snapshot.SyncedAt = time.Now().UTC().Format(time.RFC3339)
	account.Extra[OpenAISiwcModelCatalogExtraKey] = snapshot
	account.Credentials["siwc_authorization_status"] = "revoked"
	require.Empty(t, OpenAISiwcConfiguredModelIDs(account))
}

func TestSIWCCatalogFailurePreservesSavedConfigurationAndEmptyIsAuthoritative(t *testing.T) {
	account := siwcInferenceAccount(1)
	account.Schedulable = false
	account.Credentials["model_mapping"] = map[string]any{"alias": "visible"}
	gateway, repo, httpClient := newSIWCModelGateway(t, account)
	httpClient.do = func(*http.Request, string, int64, int) (*http.Response, error) {
		return siwcModelsResponse(`{"models":[{"slug":"visible","visibility":"list"}]}`), nil
	}
	tester := &AccountTestService{openaiGatewayService: gateway}
	_, err := tester.SyncUpstreamModelCatalog(context.Background(), account)
	require.NoError(t, err)
	before, _ := json.Marshal(account.Extra[OpenAISiwcModelCatalogExtraKey])
	for _, failure := range []string{"malformed", "temporary"} {
		httpClient.do = func(*http.Request, string, int64, int) (*http.Response, error) {
			if failure == "temporary" {
				response := siwcModelsResponse(`{"detail":"temporarily unavailable"}`)
				response.StatusCode = 503
				return response, nil
			}
			return siwcModelsResponse(`{"data":[]}`), nil
		}
		_, err := tester.SyncUpstreamModelCatalog(context.Background(), account)
		require.Error(t, err)
		after, _ := json.Marshal(account.Extra[OpenAISiwcModelCatalogExtraKey])
		require.Equal(t, string(before), string(after))
		require.Equal(t, map[string]string{"alias": "visible"}, account.GetModelMapping())
		require.False(t, account.Schedulable)
	}
	httpClient.do = func(*http.Request, string, int64, int) (*http.Response, error) {
		return siwcModelsResponse(`{"models":[]}`), nil
	}
	catalog, err := tester.SyncUpstreamModelCatalog(context.Background(), account)
	require.NoError(t, err)
	require.Empty(t, catalog.Models)
	fresh, err := repo.GetByID(context.Background(), 1)
	require.NoError(t, err)
	require.NotNil(t, openAISiwcModelCatalogSnapshot(fresh))
	require.Empty(t, OpenAISiwcConfiguredModelIDs(fresh))
	require.Equal(t, map[string]string{"alias": "visible"}, fresh.GetModelMapping())
}

func TestSIWCCatalogRejectsLateRevokedCredentialResults(t *testing.T) {
	account := siwcInferenceAccount(1)
	gateway, repo, httpClient := newSIWCModelGateway(t, account)
	httpClient.do = func(*http.Request, string, int64, int) (*http.Response, error) {
		repo.mu.Lock()
		account.Credentials = siwcCredentialsAfterRevocation(account, "revoked")
		repo.mu.Unlock()
		return siwcModelsResponse(`{"models":[{"slug":"late-model","visibility":"list"}]}`), nil
	}
	_, err := gateway.FetchOpenAIModelsList(context.Background(), account)
	require.Equal(t, "OPENAI_SIWC_REVOKED", infraerrors.Reason(err))
	require.Zero(t, repo.catalogs)
	require.NotContains(t, account.Extra, OpenAISiwcModelCatalogExtraKey)
}

func TestSIWCCatalogCredentialUpdateCallbackDoesNotRecursivelyRefresh(t *testing.T) {
	s, baseRepo, client, cache := siwcTestService(t)
	_, input := siwcTestStart(t, s, 10)
	_, err := s.CompleteSIWCAuthorization(context.Background(), input)
	require.NoError(t, err)
	repo := &siwcModelRepo{siwcTestAccountRepo: baseRepo}
	provider := NewOpenAITokenProvider(repo, cache, s)
	provider.SetRefreshAPI(s.siwcRefreshAPI, NewOpenAITokenRefresher(s, repo))
	calls := 0
	gateway := &OpenAIGatewayService{accountRepo: repo, openAITokenProvider: provider, httpUpstream: &siwcModelHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		calls++
		return siwcModelsResponse(`{"models":[{"slug":"visible","visibility":"list"}]}`), nil
	}}}
	s.siwcRefreshAPI.SetSIWCModelCatalogRefresher(gateway.RefreshSIWCModelCatalogAfterCredentialUpdate)
	client.token.ExpiresIn = 60 // Inside the normal refresh skew, still a valid AT.
	_, err = s.RefreshSIWCAccount(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, int32(1), client.refreshCalls.Load())
	require.Equal(t, 1, calls)
	require.Equal(t, 1, repo.catalogs)
}
