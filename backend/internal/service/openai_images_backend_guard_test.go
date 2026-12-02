package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIWebBackendGuardRejectsDisabledAccount(t *testing.T) {
	account := testOpenAIImagesBackendGuardAccount(false)

	err := ensureOpenAIWebBackendEnabled(account)

	require.ErrorContains(t, err, "openai web backend route disabled for account")
	require.NotContains(t, err.Error(), account.GetOpenAIAccessToken())
}

func TestOpenAIImagesBackendGuardLegacyWrapper(t *testing.T) {
	account := testOpenAIImagesBackendGuardAccount(true)

	require.NoError(t, ensureOpenAIImagesBackendEnabled(account))
	require.Equal(t, OpenAIWebBackendRoute, OpenAIImagesOAuthRouteBackend)
	require.Equal(t, account.ResolveOpenAIWebBackendRoute(), account.ResolveOpenAIImagesOAuthRoute())

	t.Run("OAuth account wrapper delegates to web backend guard", func(t *testing.T) {
		tests := []struct {
			name    string
			account *Account
		}{
			{name: "nil account", account: nil},
			{name: "enabled OAuth backend account", account: testOpenAIImagesBackendGuardAccount(true)},
			{name: "disabled OAuth backend account", account: testOpenAIImagesBackendGuardAccount(false)},
			{
				name: "non-backend account",
				account: &Account{
					Platform:    PlatformOpenAI,
					Type:        AccountTypeAPIKey,
					Status:      StatusActive,
					Schedulable: true,
				},
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				legacyErr := ensureOpenAIImagesBackendEnabledForOAuthAccount(tc.account)
				webErr := ensureOpenAIWebBackendEnabledForOAuthAccount(tc.account)

				if webErr == nil {
					require.NoError(t, legacyErr)
					return
				}
				require.EqualError(t, legacyErr, webErr.Error())
			})
		}
	})
}

func TestOpenAIWebBackendGuardAllowsOpenAILoginAndRejectsNonBackendAccounts(t *testing.T) {
	login := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: StatusActive, Schedulable: true}
	require.NoError(t, ensureOpenAIWebBackendEnabled(login))

	apiKey := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true}
	require.ErrorContains(t, ensureOpenAIWebBackendEnabled(apiKey), "openai web backend route disabled for account")

	paidOAuthResponses := &Account{
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"plan_type": "plus"},
		Extra:       map[string]any{openAIOAuthWebBackendEnabledExtraKey: true},
	}
	require.Equal(t, OpenAIImagesOAuthRouteResponses, paidOAuthResponses.ResolveOpenAIWebBackendRoute())
	require.ErrorContains(t, ensureOpenAIWebBackendEnabled(paidOAuthResponses), "openai web backend route disabled for account")
}

func TestPlanOpenAIImageRouteOAuthBackendEnabledSwitch(t *testing.T) {
	tests := []struct {
		name         string
		input        func(account *Account) OpenAIImageRoutePlanInput
		wantUpstream OpenAIImageProtocol
	}{
		{
			name: "images oauth backend route",
			input: func(account *Account) OpenAIImageRoutePlanInput {
				return OpenAIImageRoutePlanInput{
					Task:    testOpenAIImagesBackendGuardTask(OpenAIImageProtocolImages),
					Account: account,
				}
			},
			wantUpstream: OpenAIImageProtocolBackend,
		},
		{
			name: "chat completions oauth backend route",
			input: func(account *Account) OpenAIImageRoutePlanInput {
				return OpenAIImageRoutePlanInput{
					Task:    testOpenAIImagesBackendGuardTask(OpenAIImageProtocolChatCompletions),
					Account: account,
				}
			},
			wantUpstream: OpenAIImageProtocolBackend,
		},
		{
			name: "responses force backend route",
			input: func(account *Account) OpenAIImageRoutePlanInput {
				return OpenAIImageRoutePlanInput{
					Task:         testOpenAIImagesBackendGuardTask(OpenAIImageProtocolResponses),
					ForceBackend: true,
					Account:      account,
				}
			},
			wantUpstream: OpenAIImageProtocolBackend,
		},
		{
			name: "backend downstream route",
			input: func(account *Account) OpenAIImageRoutePlanInput {
				return OpenAIImageRoutePlanInput{
					Task:    testOpenAIImagesBackendGuardTask(OpenAIImageProtocolBackend),
					Account: account,
				}
			},
			wantUpstream: OpenAIImageProtocolBackend,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name+" disabled", func(t *testing.T) {
			_, err := PlanOpenAIImageRoute(tc.input(testOpenAIImagesBackendGuardAccount(false)))
			require.ErrorContains(t, err, "openai web backend route disabled for account")
		})

		t.Run(tc.name+" enabled", func(t *testing.T) {
			plan, err := PlanOpenAIImageRoute(tc.input(testOpenAIImagesBackendGuardAccount(true)))
			require.NoError(t, err)
			require.Equal(t, tc.wantUpstream, plan.Upstream)
		})
	}
}

func TestForwardOpenAIImageToBackendRequiresBackendEnabled(t *testing.T) {
	var factoryCalls int
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		factoryCalls++
		return nil, fmt.Errorf("backend upstream should not be reached")
	})

	svc := &OpenAIGatewayService{}
	result, err := svc.ForwardOpenAIImageToBackend(
		context.Background(),
		testOpenAIImagesBackendGuardAccount(false),
		testOpenAIImagesBackendGuardTask(OpenAIImageProtocolResponses),
		"",
	)

	require.Nil(t, result)
	require.ErrorContains(t, err, "openai web backend route disabled for account")
	require.NotContains(t, err.Error(), "guard-secret-token")
	require.Zero(t, factoryCalls)
}

func TestForwardOpenAIImageToBackendBackendEnabledAllowsUpstream(t *testing.T) {
	client, backendCalls := newOpenAIImageBackendSuccessClient(t, openAIImageBackendTestConversationSSE(false, "conv_backend"))
	var webFactoryCalls int
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		webFactoryCalls++
		return client, nil
	})

	svc := &OpenAIGatewayService{}
	result, err := svc.ForwardOpenAIImageToBackend(
		context.Background(),
		testOpenAIImagesBackendGuardAccount(true),
		testOpenAIImagesBackendGuardTask(OpenAIImageProtocolResponses),
		"",
	)

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, OpenAIImageProtocolBackend, result.UpstreamProtocol)
	require.GreaterOrEqual(t, backendCalls.Load(), int32(1))
	require.GreaterOrEqual(t, webFactoryCalls, 1)
}

func TestForwardResponsesImageBackendRouteRequiresBackendEnabled(t *testing.T) {
	var factoryCalls int
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		factoryCalls++
		return nil, fmt.Errorf("backend upstream should not be reached")
	})

	svc := &OpenAIGatewayService{}
	result, err := svc.ForwardResponsesImageBackendRoute(
		context.Background(),
		nil,
		testOpenAIImagesBackendGuardAccount(false),
		testOpenAIImagesBackendGuardRequest(),
		"",
	)

	require.Nil(t, result)
	require.ErrorContains(t, err, "openai web backend route disabled for account")
	require.NotContains(t, err.Error(), "guard-secret-token")
	require.Zero(t, factoryCalls)
}

func TestForwardResponsesImageBackendRouteBackendEnabledAllowsUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client, backendCalls := newOpenAIImageBackendSuccessClient(t, openAIImageBackendTestConversationSSE(false, "conv_backend"))
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return client, nil
	})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	svc := &OpenAIGatewayService{}
	result, err := svc.ForwardResponsesImageBackendRoute(
		context.Background(),
		c,
		testOpenAIImagesBackendGuardAccount(true),
		testOpenAIImagesBackendGuardRequest(),
		"",
	)

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "response", gjson.Get(rec.Body.String(), "object").String())
	require.GreaterOrEqual(t, backendCalls.Load(), int32(1))
}

func TestOpenAIImagesBackendEnabled429StillUsesRateLimitService(t *testing.T) {
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case openAIChatGPTStartURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
		case openAIChatGPTChatRequirementsURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusTooManyRequests, nil, []byte(`{"detail":"account rate limited"}`)), nil
		default:
			t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return client, nil
	})

	repo := &openAIImagesBackendGuardRateLimitRepo{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	result, err := svc.ForwardOpenAIImageToBackend(
		context.Background(),
		testOpenAIImagesBackendGuardAccount(true),
		testOpenAIImagesBackendGuardTask(OpenAIImageProtocolResponses),
		"",
	)

	require.Nil(t, result)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
	require.Equal(t, int64(120), repo.rateLimitedID)
	require.Equal(t, 1, repo.rateLimitedCalls)
	require.True(t, repo.rateLimitedResetAt.After(time.Now()))
}

func testOpenAIImagesBackendGuardAccount(enabled bool) *Account {
	return &Account{
		ID:          120,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"access_token": "guard-secret-token",
			"plan_type":    "free",
		},
		Extra: map[string]any{
			openAIOAuthWebBackendEnabledExtraKey: enabled,
			"openai_device_id":                   "device-guard",
			"openai_session_id":                  "session-guard",
		},
	}
}

func testOpenAIImagesBackendGuardTask(downstream OpenAIImageProtocol) *OpenAIImageTask {
	return &OpenAIImageTask{
		Downstream:     downstream,
		Model:          "gpt-image-2",
		Prompt:         "draw a cat",
		Endpoint:       openAIImagesGenerationsEndpoint,
		ResponseFormat: "b64_json",
		N:              1,
	}
}

func testOpenAIImagesBackendGuardRequest() *OpenAIImagesRequest {
	return &OpenAIImagesRequest{
		Endpoint:           openAIImagesGenerationsEndpoint,
		Model:              "gpt-image-2",
		Prompt:             "draw a cat",
		N:                  1,
		SizeTier:           "2K",
		ResponseFormat:     "b64_json",
		RequiredCapability: OpenAIImagesCapabilityBasic,
	}
}

type openAIImagesBackendGuardRateLimitRepo struct {
	AccountRepository
	rateLimitedCalls   int
	rateLimitedID      int64
	rateLimitedResetAt time.Time
}

func (r *openAIImagesBackendGuardRateLimitRepo) SetRateLimited(_ context.Context, id int64, resetAt time.Time) error {
	r.rateLimitedCalls++
	r.rateLimitedID = id
	r.rateLimitedResetAt = resetAt
	return nil
}
