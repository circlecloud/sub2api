package service

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func siwcCountTokensFixture(t *testing.T) (*OpenAIGatewayService, *siwcHTTPFixtureRepo, *httpUpstreamRecorder) {
	t.Helper()
	account := siwcHTTPAccountFixture()
	account.Extra = map[string]any{
		OpenAISiwcModelCatalogRevisionExtraKey: int64(1),
		OpenAISiwcModelCatalogExtraKey: OpenAISiwcModelCatalogSnapshot{
			Version: 1, CredentialEpoch: OpenAISiwcCredentialEpoch(account),
			SyncedAt: time.Now().UTC().Format(time.RFC3339), RefreshRevision: 1,
			Models: []string{"visible"},
		},
	}
	repo := &siwcHTTPFixtureRepo{account: account}
	upstream := &httpUpstreamRecorder{err: errors.New("SIWC token counting must not call an upstream endpoint")}
	gateway := &OpenAIGatewayService{accountRepo: repo, openAITokenProvider: NewOpenAITokenProvider(repo, nil, nil), httpUpstream: upstream}
	// Prove these fixtures can authenticate; a nil or broken provider must not
	// accidentally protect the unsupported public input_tokens endpoint.
	token, mode, err := gateway.GetAccessToken(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, "synthetic_access", token)
	require.Equal(t, "siwc", mode)
	require.Empty(t, upstream.requests)
	require.NotNil(t, openAISiwcModelCatalogSnapshot(account))
	return gateway, repo, upstream
}

func TestOpenAISiwcCountTokensBothProtocolsUseLocalEstimateWithoutUpstream(t *testing.T) {
	for _, anthropic := range []bool{false, true} {
		name := "responses"
		body := []byte(`{"model":"alias","instructions":"Be brief.","input":[{"role":"user","content":"Count this synthetic text."}],"tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}]}`)
		if anthropic {
			name = "messages"
			body = []byte(`{"model":"alias","system":"Be brief.","messages":[{"role":"user","content":"Count this synthetic text."}],"tools":[{"name":"lookup","input_schema":{"type":"object"}}]}`)
		}
		t.Run(name, func(t *testing.T) {
			gateway, repo, upstream := siwcCountTokensFixture(t)
			c, recorder := siwcHTTPContext(body, "/v1/"+name+"/count_tokens")
			var prepared *openAIInputTokensCountPrepared
			var err error
			if anthropic {
				prepared, err = prepareOpenAIInputTokensCountRequest(body, repo.account, "")
			} else {
				prepared, err = prepareNativeOpenAIInputTokensCountRequest(body, repo.account)
			}
			require.NoError(t, err)
			prepared.Request.Model = "visible"
			expected, err := estimateOpenAIInputTokens(prepared.Request)
			require.NoError(t, err)
			if expected < openAIInputTokensFallbackMinimum {
				expected = openAIInputTokensFallbackMinimum
			}
			if anthropic {
				err = gateway.ForwardCountTokensAsAnthropic(context.Background(), c, repo.account, body, "unlisted-default")
			} else {
				err = gateway.ForwardResponsesInputTokens(context.Background(), c, repo.account, body)
			}
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, recorder.Code)
			require.Equal(t, int64(expected), gjson.GetBytes(recorder.Body.Bytes(), "input_tokens").Int())
			require.Equal(t, "local-estimate", recorder.Header().Get("X-Sub2api-Token-Count-Source"))
			if !anthropic {
				require.Equal(t, "response.input_tokens", gjson.GetBytes(recorder.Body.Bytes(), "object").String())
			}
			require.True(t, shouldEstimateOpenAIInputTokensLocally(repo.account))
			require.Empty(t, upstream.requests, "no model discovery, token counting, or inference HTTP request")
			require.Zero(t, repo.pauseCalls)
			require.Equal(t, "authorized", repo.account.GetCredential("siwc_authorization_status"))
		})
	}
}

func TestOpenAISiwcCountTokensPreservesAuthoritativeAdmissionAndModelGate(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Account)
		status int
		code   string
	}{
		{"revoked", func(a *Account) { a.Credentials["siwc_authorization_status"] = "revoked" }, 400, "OPENAI_SIWC_REVOKED"},
		{"scope", func(a *Account) { a.Credentials["scope"] = "openid" }, 400, "OPENAI_SIWC_SCOPE_INSUFFICIENT"},
		{"rotated credentials", func(a *Account) { a.Credentials["access_token"] = "synthetic_rotated" }, 409, "OPENAI_SIWC_CREDENTIAL_CHANGED"},
		{"admin disabled", func(a *Account) { a.Schedulable = false }, 403, "OPENAI_SIWC_SCHEDULING_DISABLED"},
		{"rate limited", func(a *Account) { until := time.Now().Add(time.Minute); a.RateLimitResetAt = &until }, 429, "OPENAI_SIWC_ACCOUNT_RATE_LIMITED"},
		{"cooldown", func(a *Account) {
			until := time.Now().Add(time.Minute)
			a.TempUnschedulableUntil = &until
			a.TempUnschedulableReason = "siwc_local_usage_retry_pause"
		}, 503, "OPENAI_SIWC_ACCOUNT_COOLDOWN"},
		{"unknown catalog", func(a *Account) { delete(a.Extra, OpenAISiwcModelCatalogExtraKey) }, 400, "OPENAI_SIWC_MODEL_NOT_AVAILABLE"},
		{"stale catalog", func(a *Account) {
			snapshot := a.Extra[OpenAISiwcModelCatalogExtraKey].(OpenAISiwcModelCatalogSnapshot)
			snapshot.SyncedAt = time.Now().Add(-7 * time.Hour).Format(time.RFC3339)
			a.Extra[OpenAISiwcModelCatalogExtraKey] = snapshot
		}, 400, "OPENAI_SIWC_MODEL_NOT_AVAILABLE"},
		{"mapping outside catalog", func(a *Account) { a.Credentials["model_mapping"] = map[string]any{"alias": "not-visible"} }, 400, "OPENAI_SIWC_MODEL_NOT_AVAILABLE"},
	}
	for _, anthropic := range []bool{false, true} {
		for _, test := range cases {
			name := "responses/" + test.name
			body := []byte(`{"model":"alias","input":"hello"}`)
			if anthropic {
				name = "messages/" + test.name
				body = []byte(`{"model":"alias","messages":[{"role":"user","content":"hello"}]}`)
			}
			t.Run(name, func(t *testing.T) {
				gateway, repo, upstream := siwcCountTokensFixture(t)
				accepted := *repo.account
				accepted.Credentials = maps.Clone(repo.account.Credentials)
				accepted.Extra = maps.Clone(repo.account.Extra)
				test.mutate(repo.account)
				c, recorder := siwcHTTPContext(body, "/v1/count")
				var err error
				if anthropic {
					err = gateway.ForwardCountTokensAsAnthropic(context.Background(), c, &accepted, body, "")
				} else {
					err = gateway.ForwardResponsesInputTokens(context.Background(), c, &accepted, body)
				}
				require.Error(t, err)
				require.Equal(t, test.status, recorder.Code)
				require.Equal(t, test.code, gjson.GetBytes(recorder.Body.Bytes(), "error.code").String())
				require.Empty(t, recorder.Header().Get("X-Sub2api-Token-Count-Source"))
				require.Empty(t, upstream.requests)
				require.Zero(t, repo.pauseCalls)
			})
		}
	}
}

func TestOpenAISiwcInputTokensBuilderExplicitlyRejectsBearer(t *testing.T) {
	gateway, repo, upstream := siwcCountTokensFixture(t)
	body := []byte(`{"model":"alias","input":"hello"}`)
	c, _ := siwcHTTPContext(body, "/v1/responses/input_tokens")
	request, err := gateway.buildInputTokensUpstreamRequest(context.Background(), c, repo.account, body, "synthetic_access")
	require.Nil(t, request)
	var unsupported *OpenAISiwcProtocolError
	require.ErrorAs(t, err, &unsupported)
	require.Equal(t, "endpoint", unsupported.Param)
	require.Empty(t, upstream.requests)
}

func TestOpenAISiwcLocalCountPolicyPreservesOtherUpstreams(t *testing.T) {
	require.True(t, shouldEstimateOpenAIInputTokensLocally(&Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"oauth_flow": "siwc"}}))
	require.False(t, shouldEstimateOpenAIInputTokensLocally(&Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}))
	require.False(t, shouldEstimateOpenAIInputTokensLocally(&Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://api.openai.com/v1"}}))
	require.True(t, shouldEstimateOpenAIInputTokensLocally(&Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://relay.example.invalid/v1"}}))
}
