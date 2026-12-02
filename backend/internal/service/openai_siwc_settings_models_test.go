package service

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const siwcSettingsVisibleCatalog = `{"models":[{"slug":"upstream-visible","visibility":"list"}]}`

func TestFetchSIWCSettingsModelIDsUsesAuthoritativeChildAndFixedDirectory(t *testing.T) {
	account := siwcInferenceAccount(1)
	// The manual action is also available when inference scheduling is switched off.
	account.Schedulable = false
	account.Concurrency = 3
	account.ProxyID = siwcTestProxyID(8)
	account.Proxy = &Proxy{ID: 8, Protocol: ProxyProtocolHTTP, Host: "synthetic-proxy.invalid", Port: 8080}
	account.Credentials["base_url"] = "https://custom.invalid/models"
	account.Credentials["chatgpt_account_id"] = "synthetic-private-header"
	account.Credentials["model_mapping"] = map[string]any{"configured-alias": "unobserved"}
	account.Extra = map[string]any{OpenAISiwcModelCatalogExtraKey: "legacy-catalog"}
	other := siwcInferenceAccount(2)
	gateway, repo, upstream := newSIWCModelGateway(t, account, other)
	gateway.settingService = siwcTestModelSettings("saved-catalog")

	var directoryCalls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		directoryCalls.Add(1)
		assert.Equal(t, http.MethodGet, req.Method)
		assert.Equal(t, "api.openai.com", req.Host)
		assert.Equal(t, "/v1/models", req.URL.RequestURI())
		assert.Equal(t, "Bearer synthetic-access-1", req.Header.Get("Authorization"))
		assert.Equal(t, "application/json", req.Header.Get("Accept"))
		assert.Empty(t, req.Header.Get("ChatGPT-Account-Id"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[
			{"slug":"z-visible","id":"private-id","visibility":"list"},
			{"slug":"hidden","visibility":"hide"},
			{"slug":"a-visible","visibility":"list"},
			{"slug":"z-visible","visibility":"list"}],
			"data":[{"id":"hidden"},{"id":"generic-only"}]}`))
	}))
	t.Cleanup(server.Close)
	localURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	upstream.do = func(req *http.Request, proxyURL string, id int64, concurrency int) (*http.Response, error) {
		require.Equal(t, "https://api.openai.com/v1/models", req.URL.String())
		require.Equal(t, account.ID, id)
		require.Equal(t, account.Concurrency, concurrency)
		require.Equal(t, account.Proxy.URL(), proxyURL)
		require.True(t, HTTPUpstreamRedirectsDisabled(req.Context()))
		require.Equal(t, HTTPUpstreamProfileOpenAI, HTTPUpstreamProfileFromContext(req.Context()))
		require.Len(t, req.Header, 2)
		deadline, ok := req.Context().Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(deadline), siwcSettingsModelsRequestTimeout)
		localReq := req.Clone(req.Context())
		localReq.URL.Host = localURL.Host
		return client.Do(localReq)
	}

	ids, err := gateway.FetchSIWCSettingsModelIDs(t.Context(), account)
	require.NoError(t, err)
	require.Equal(t, []string{"z-visible", "a-visible"}, ids)
	require.EqualValues(t, 1, directoryCalls.Load())
	require.Zero(t, repo.saves)
	require.Equal(t, "legacy-catalog", account.Extra[OpenAISiwcModelCatalogExtraKey])
	require.Equal(t, []string{"saved-catalog"}, gateway.settingService.SIWCModelIDsForPlan(t.Context(), "free"))
}

func TestFetchSIWCSettingsModelIDsRejectsUnavailableAccountBeforeDispatch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Account, *Account, *siwcModelRepo)
		reason string
	}{
		{"ordinary account", func(_ *Account, selected *Account, _ *siwcModelRepo) { selected.ParentAccountID = nil }, "OPENAI_SIWC_ACCOUNT_MISMATCH"},
		{"inactive child", func(account, _ *Account, _ *siwcModelRepo) { account.Status = StatusError }, "OPENAI_SIWC_ACCOUNT_UNAVAILABLE"},
		{"revoked grant", func(account, _ *Account, _ *siwcModelRepo) {
			account.Credentials["siwc_authorization_status"] = "revoked"
		}, "OPENAI_SIWC_REVOKED"},
		{"insufficient scope", func(account, _ *Account, _ *siwcModelRepo) { account.Credentials["scope"] = "openid" }, "OPENAI_SIWC_SCOPE_INSUFFICIENT"},
		{"missing refresh token", func(account, _ *Account, _ *siwcModelRepo) { delete(account.Credentials, "refresh_token") }, "OPENAI_SIWC_REFRESH_TOKEN_REQUIRED"},
		{"stale selected credential", func(account, selected *Account, _ *siwcModelRepo) {
			selected.Credentials = maps.Clone(account.Credentials)
			selected.Credentials["access_token"] = "synthetic-access-2"
		}, "OPENAI_SIWC_CREDENTIAL_CHANGED"},
		{"stale parent binding", func(_ *Account, selected *Account, _ *siwcModelRepo) { selected.ParentAccountID = siwcTestProxyID(5) }, "OPENAI_SIWC_PARENT_IDENTITY_MISMATCH"},
		{"missing parent", func(account, _ *Account, repo *siwcModelRepo) { delete(repo.accounts, *account.ParentAccountID) }, "OPENAI_SIWC_PARENT_IDENTITY_MISMATCH"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := siwcInferenceAccount(1)
			selected := *account
			gateway, repo, _ := newSIWCModelGateway(t, account)
			tc.change(account, &selected, repo)
			ids, err := gateway.FetchSIWCSettingsModelIDs(t.Context(), &selected)
			require.Nil(t, ids)
			require.Equal(t, tc.reason, infraerrors.Reason(err))
		})
	}
}

func TestFetchSIWCSettingsModelIDsUsesControlledTokenRefresh(t *testing.T) {
	oauth, gateway, account, cache, _ := siwcProxyFixture(t, "pool")
	account.Credentials["expires_at"] = time.Now().Add(-time.Minute).Format(time.RFC3339)
	client := oauth.siwcClient.(*siwcTestOAuthClient)
	calls := 0
	gateway.httpUpstream = &siwcModelHTTP{do: func(req *http.Request, proxyURL string, id int64, _ int) (*http.Response, error) {
		calls++
		require.Equal(t, account.ID, id)
		require.Equal(t, "Bearer synthetic-rotated-at", req.Header.Get("Authorization"))
		require.Contains(t, proxyURL, "synthetic-pool-")
		require.Equal(t, client.refreshProxy, proxyURL)
		return siwcModelsResponse(siwcSettingsVisibleCatalog), nil
	}}
	ids, err := gateway.FetchSIWCSettingsModelIDs(t.Context(), account)
	require.NoError(t, err)
	require.Equal(t, []string{"upstream-visible"}, ids)
	require.Equal(t, 1, calls)
	require.EqualValues(t, 1, client.refreshCalls.Load())
	require.Zero(t, siwcProxyActive(cache))
	require.EqualValues(t, 1, cache.releases.Load())
}

func TestFetchSIWCSettingsModelIDsRejectsUnusableResponse(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		body      string
		limit     int64
		transport error
		message   string
	}{
		{name: "transport", transport: errors.New("offline transport error"), message: "Failed to fetch SIWC model catalog"},
		{name: "redirect", status: http.StatusTemporaryRedirect, body: siwcSettingsVisibleCatalog, message: "HTTP 307"},
		{name: "unauthorized", status: http.StatusUnauthorized, body: siwcSettingsVisibleCatalog, message: "HTTP 401"},
		{name: "too many requests", status: http.StatusTooManyRequests, body: siwcSettingsVisibleCatalog, message: "HTTP 429"},
		{name: "server failure", status: http.StatusBadGateway, body: siwcSettingsVisibleCatalog, message: "HTTP 502"},
		{name: "oversized", body: siwcSettingsVisibleCatalog, limit: 16, message: "exceeds the response limit"},
		{name: "empty", body: `{"models":[]}`, message: "contains no visible models"},
		{name: "generic model list", body: `{"object":"list","data":[{"id":"generic-only","object":"model"}]}`, message: "Invalid SIWC model catalog"},
		{name: "mixed with hidden", body: `{"models":[{"slug":"hidden","visibility":"hide"}],"data":[{"id":"hidden"}]}`, message: "contains no visible models"},
		{name: "mixed with null models", body: `{"models":null,"data":[{"id":"generic-only"}]}`, message: "Invalid SIWC model catalog"},
		{name: "missing visibility", body: `{"models":[{"slug":"no-visibility"}]}`, message: "Invalid SIWC model catalog"},
		{name: "malformed model after valid model", body: `{"models":[{"slug":"valid","visibility":"list"},{"slug":"invalid*","visibility":"list"}]}`, message: "Invalid SIWC model catalog"},
		{name: "trailing malformed JSON", body: siwcSettingsVisibleCatalog + ` {}`, message: "Invalid SIWC model catalog"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := siwcInferenceAccount(1)
			gateway, _, upstream := newSIWCModelGateway(t, account)
			gateway.cfg = &config.Config{}
			gateway.cfg.Gateway.ModelsListReadMaxBytes = tc.limit
			calls := 0
			upstream.do = func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				calls++
				require.True(t, HTTPUpstreamRedirectsDisabled(req.Context()))
				if tc.transport != nil {
					return nil, tc.transport
				}
				response := siwcModelsResponse(tc.body)
				response.Header.Set("Location", "https://redirect.invalid/models")
				if tc.status != 0 {
					response.StatusCode = tc.status
				}
				return response, nil
			}
			ids, err := gateway.FetchSIWCSettingsModelIDs(t.Context(), account)
			require.Nil(t, ids)
			var syncErr *UpstreamModelSyncError
			require.ErrorAs(t, err, &syncErr)
			require.Equal(t, UpstreamModelSyncErrorUpstream, syncErr.Kind)
			require.Equal(t, tc.status, syncErr.StatusCode)
			require.Contains(t, syncErr.SafeMessage(), tc.message)
			require.Equal(t, 1, calls)
		})
	}
}

type siwcSettingsDirectoryRepo struct {
	AccountRepository
	beforeRead func(int64)
}

func (r *siwcSettingsDirectoryRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	r.beforeRead(id)
	return r.AccountRepository.GetByID(ctx, id)
}

func TestFetchSIWCSettingsModelIDsRevalidatesBeforeDispatch(t *testing.T) {
	account := siwcInferenceAccount(1)
	gateway, repo, _ := newSIWCModelGateway(t, account)
	parentReads := 0
	gateway.openAITokenProvider.accountRepo = &siwcSettingsDirectoryRepo{
		AccountRepository: repo,
		beforeRead: func(id int64) {
			if id != *account.ParentAccountID {
				return
			}
			parentReads++
			if parentReads == 2 {
				// Rotate while the initial authentication snapshot verifies the parent.
				account.Credentials["access_token"] = "synthetic-rotated-before-dispatch"
			}
		},
	}
	ids, err := gateway.FetchSIWCSettingsModelIDs(t.Context(), account)
	require.Nil(t, ids)
	require.Equal(t, "OPENAI_SIWC_CREDENTIAL_CHANGED", infraerrors.Reason(err))
	require.Equal(t, 2, parentReads)
}

func TestFetchSIWCSettingsModelIDsRevalidatesAfterResponse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(account, parent *Account)
		reason string
	}{
		{"child credentials rotated", func(account, _ *Account) { account.Credentials["access_token"] = "synthetic-rotated" }, "OPENAI_SIWC_CREDENTIAL_CHANGED"},
		{"child grant revoked", func(account, _ *Account) { account.Credentials["siwc_authorization_status"] = "revoked" }, "OPENAI_SIWC_REVOKED"},
		{"child deactivated", func(account, _ *Account) { account.Status = StatusError }, "OPENAI_SIWC_ACCOUNT_UNAVAILABLE"},
		{"parent identity changed", func(_, parent *Account) { delete(parent.Credentials, OpenAIAuthorizedIdentityCredentialKey) }, "OPENAI_SIWC_PARENT_IDENTITY_MISMATCH"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := siwcInferenceAccount(1)
			gateway, repo, upstream := newSIWCModelGateway(t, account)
			calls := 0
			upstream.do = func(*http.Request, string, int64, int) (*http.Response, error) {
				calls++
				tc.change(account, repo.accounts[*account.ParentAccountID])
				return siwcModelsResponse(siwcSettingsVisibleCatalog), nil
			}
			ids, err := gateway.FetchSIWCSettingsModelIDs(t.Context(), account)
			require.Nil(t, ids)
			require.Equal(t, tc.reason, infraerrors.Reason(err))
			require.Equal(t, 1, calls)
		})
	}
}
