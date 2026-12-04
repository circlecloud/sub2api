package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

type openaiOAuthClientRefreshStub struct {
	refreshCalls int32
	refreshErr   error
	lastClientID string
	response     *openai.TokenResponse
}

func (s *openaiOAuthClientRefreshStub) ExchangeCode(ctx context.Context, code, codeVerifier, redirectURI, proxyURL, clientID string) (*openai.TokenResponse, error) {
	return nil, errors.New("not implemented")
}

func (s *openaiOAuthClientRefreshStub) RefreshToken(ctx context.Context, refreshToken, proxyURL string) (*openai.TokenResponse, error) {
	atomic.AddInt32(&s.refreshCalls, 1)
	return nil, errors.New("not implemented")
}

func (s *openaiOAuthClientRefreshStub) RefreshTokenWithClientID(ctx context.Context, refreshToken, proxyURL string, clientID string) (*openai.TokenResponse, error) {
	atomic.AddInt32(&s.refreshCalls, 1)
	s.lastClientID = clientID
	if s.refreshErr != nil {
		return nil, s.refreshErr
	}
	if s.response != nil {
		return s.response, nil
	}
	return nil, errors.New("not implemented")
}

func TestOpenAIOAuthServiceBuildAccountCredentialsPreservesBusinessPlanTypes(t *testing.T) {
	svc := NewOpenAIOAuthService(nil, nil)
	defer svc.Stop()

	for _, planType := range []string{"self_serve_business_prolite", "self_serve_business_pro"} {
		t.Run(planType, func(t *testing.T) {
			credentials := svc.BuildAccountCredentials(&OpenAITokenInfo{
				AccessToken: "access-token",
				PlanType:    planType,
			})

			require.Equal(t, planType, credentials["chatgpt_plan_type"])
			require.NotContains(t, credentials, "plan_type")
		})
	}
}

func TestRefreshTokenValidatesReturnedAccessTokenClient(t *testing.T) {
	jwt := func(clientID string) string {
		payload, err := json.Marshal(map[string]any{"client_id": clientID})
		require.NoError(t, err)
		return "e30." + base64.RawURLEncoding.EncodeToString(payload) + ".synthetic"
	}
	for _, tc := range []struct {
		name, clientID, token string
		mismatch              bool
	}{
		{"Excel matches", openai.ExcelWebOAuthClientID, jwt(openai.ExcelWebOAuthClientID), false},
		{"Platform mismatch", openai.WebOAuthClientID, jwt(openai.ExcelWebOAuthClientID), true},
		{"unknown explicit client", openai.ExcelWebOAuthClientID, jwt("synthetic-unknown-client"), true},
		{"opaque", openai.ExcelWebOAuthClientID, "opaque-token", false},
		{"missing client", openai.ExcelWebOAuthClientID, jwt(""), false},
		{"damaged", openai.ExcelWebOAuthClientID, "bad.bad.bad", false},
		{"Codex default", "", jwt(openai.ClientID), false},
		{"Codex opaque", "", "opaque-token", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &openaiOAuthClientRefreshStub{response: &openai.TokenResponse{AccessToken: tc.token, RefreshToken: "new-refresh", ExpiresIn: 3600}}
			svc := NewOpenAIOAuthService(nil, client)
			defer svc.Stop()
			info, err := svc.RefreshTokenWithClientID(context.Background(), "refresh", "", tc.clientID)
			if tc.mismatch {
				require.Nil(t, info)
				require.ErrorContains(t, err, "客户端与所选 OAuth client 不一致")
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.token, info.AccessToken)
			}
		})
	}
	client := &openaiOAuthClientRefreshStub{response: &openai.TokenResponse{AccessToken: jwt(openai.WebOAuthClientID), RefreshToken: "wrong-refresh"}}
	svc := NewOpenAIOAuthService(nil, client)
	defer svc.Stop()
	account := &Account{ID: 80, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{
		"access_token": "old-access", "refresh_token": "old-refresh", "client_id": openai.ExcelWebOAuthClientID,
	}}
	refresher := &OpenAITokenRefresher{openaiOAuthService: svc}
	credentials, err := refresher.Refresh(context.Background(), account)
	require.Error(t, err)
	require.Nil(t, credentials)
	require.Equal(t, "old-access", account.Credentials["access_token"])
	require.Equal(t, "old-refresh", account.Credentials["refresh_token"])
}

func TestWebAccountAccessOnlyRefreshRequiresReauthorization(t *testing.T) {
	client := &openaiOAuthClientRefreshStub{}
	svc := NewOpenAIOAuthService(nil, client)
	defer svc.Stop()
	account := &Account{ID: 80, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"access_token": "valid-access-token"}}
	info, err := svc.RefreshAccountToken(context.Background(), account)
	require.Nil(t, info)
	require.ErrorContains(t, err, "OPENAI_OAUTH_REAUTH_REQUIRED")
	require.ErrorContains(t, err, "has no refresh token for its OAuth client")
	require.Zero(t, atomic.LoadInt32(&client.refreshCalls))
	require.Equal(t, "valid-access-token", account.GetCredential("access_token"))
}

func TestRefreshAccountTokenExcelWebOAuthPreservesClientAndRefreshToken(t *testing.T) {
	client := &openaiOAuthClientRefreshStub{response: &openai.TokenResponse{AccessToken: "renewed-at", ExpiresIn: 3600}}
	svc := NewOpenAIOAuthService(nil, client)
	defer svc.Stop()
	account := &Account{ID: 80, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{
		"access_token": "old-at", "refresh_token": "excel-rt", "client_id": openai.ExcelWebOAuthClientID,
	}}
	info, err := svc.RefreshAccountToken(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, openai.ExcelWebOAuthClientID, client.lastClientID)
	require.Equal(t, openai.ExcelWebOAuthClientID, info.ClientID)
	account.Credentials = MergeOpenAIWebOAuthTokenCredentials(account, info)
	require.Equal(t, "renewed-at", account.GetCredential("access_token"))
	require.Equal(t, "excel-rt", OpenAIWebRefreshTokenFromAccount(account))
	require.Equal(t, openai.ExcelWebOAuthClientID, OpenAIWebClientIDFromAccount(account))

	refresher := &OpenAITokenRefresher{openaiOAuthService: svc}
	credentials, err := refresher.Refresh(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, openai.ExcelWebOAuthClientID, credentials["client_id"])
	require.Equal(t, int32(2), atomic.LoadInt32(&client.refreshCalls))
}

func TestRefreshAccountTokenRejectsChatGPTWebOAuthClient(t *testing.T) {
	client := &openaiOAuthClientRefreshStub{}
	svc := NewOpenAIOAuthService(nil, client)
	account := &Account{
		ID:       80,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"refresh_token": "chatgpt-refresh-token",
			"client_id":     openai.ChatGPTWebOAuthClientID,
		},
	}

	info, err := svc.RefreshAccountToken(context.Background(), account)

	require.Nil(t, info)
	require.Error(t, err)
	require.Contains(t, err.Error(), "OPENAI_OAUTH_REAUTH_REQUIRED")
	require.Zero(t, atomic.LoadInt32(&client.refreshCalls), "chatgpt web oauth client must not use refresh-token renewal")
}

func TestOpenAIOAuthService_RefreshAccountToken_RefreshTokenReusedRequiresReauth(t *testing.T) {
	client := &openaiOAuthClientRefreshStub{refreshErr: errors.New(`error: code=502 reason="OPENAI_OAUTH_TOKEN_REFRESH_FAILED" message="token refresh failed: status 401, body: {\n \"error\": {\n \"message\": \"Your refresh token has already been used to generate a new access token. Please try signing in again.\",\n \"type\": \"invalid_request_error\",\n \"param\": null,
 \"code\": \"refresh_token_reused\"\n }\n}" metadata=map[]`)}
	svc := NewOpenAIOAuthService(nil, client)
	account := &Account{
		ID:       78,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"refresh_token": "used-refresh-token",
			"client_id":     "client-id-2",
		},
	}

	info, err := svc.RefreshAccountToken(context.Background(), account)
	require.Nil(t, info)
	require.Error(t, err)
	require.Contains(t, err.Error(), "please sign in again")
	require.Contains(t, err.Error(), "re-authorize")
	require.Equal(t, int32(1), atomic.LoadInt32(&client.refreshCalls))
}

func TestOpenAIOAuthService_RefreshAccountToken_AccountDeactivatedRequiresReauth(t *testing.T) {
	client := &openaiOAuthClientRefreshStub{refreshErr: errors.New(`error: code=502 reason="OPENAI_OAUTH_TOKEN_REFRESH_FAILED" message="token refresh failed: status 401, body: {\n \"error\": {\n \"message\": \"account disabled by upstream\",\n \"type\": \"invalid_request_error\",\n \"param\": null,\n \"code\": \"account_deactivated\"\n }\n}" metadata=map[]`)}
	svc := NewOpenAIOAuthService(nil, client)
	account := &Account{
		ID:       79,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"refresh_token": "dead-refresh-token",
			"client_id":     "client-id-3",
		},
	}

	info, err := svc.RefreshAccountToken(context.Background(), account)
	require.Nil(t, info)
	require.Error(t, err)
	require.Contains(t, err.Error(), "OPENAI_OAUTH_REAUTH_REQUIRED")
	require.Contains(t, err.Error(), "account has been deactivated")
	require.Equal(t, int32(1), atomic.LoadInt32(&client.refreshCalls))
}

func TestOpenAIOAuthService_RefreshAccountToken_AccessOnlyRequiresReauthorization(t *testing.T) {
	client := &openaiOAuthClientRefreshStub{}
	svc := NewOpenAIOAuthService(nil, client)
	var privacyClientCalls int32
	svc.SetPrivacyClientFactory(func(proxyURL string) (*req.Client, error) {
		atomic.AddInt32(&privacyClientCalls, 1)
		return nil, errors.New("stop before request")
	})

	expiresAt := time.Now().Add(30 * time.Minute).UTC().Format(time.RFC3339)
	account := &Account{
		ID:       77,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "existing-access-token",
			"expires_at":   expiresAt,
			"client_id":    "client-id-1",
		},
	}

	info, err := svc.RefreshAccountToken(context.Background(), account)
	require.ErrorContains(t, err, "OPENAI_OAUTH_REAUTH_REQUIRED")
	require.Nil(t, info)
	require.Zero(t, atomic.LoadInt32(&client.refreshCalls))
	require.Zero(t, atomic.LoadInt32(&privacyClientCalls))
	require.Equal(t, "existing-access-token", account.GetCredential("access_token"))
}

func TestOpenAIOAuthService_RefreshAccountToken_PATIgnoresStaleRefreshToken(t *testing.T) {
	client := &openaiOAuthClientRefreshStub{}
	var whoamiCalls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&whoamiCalls, 1)
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{
			"email":"user@example.com",
			"chatgpt_user_id":"user-123",
			"chatgpt_account_id":"acct-123",
			"chatgpt_plan_type":"plus",
			"chatgpt_account_is_fedramp":false
		}`))
	}))
	defer server.Close()

	originalURL := openAICodexPATWhoamiURL
	openAICodexPATWhoamiURL = server.URL
	defer func() { openAICodexPATWhoamiURL = originalURL }()

	svc := NewOpenAIOAuthService(nil, client)
	defer svc.Stop()

	account := &Account{
		ID:       77,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token":  "at-test-token",
			"refresh_token": "stale-refresh-token",
			"expires_at":    time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
			"auth_mode":     "personal_access_token",
		},
	}

	info, err := svc.RefreshAccountToken(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, OpenAIAuthModePersonalAccessToken, info.AuthMode)
	require.Equal(t, "at-test-token", info.AccessToken)
	require.Empty(t, info.RefreshToken)
	require.Equal(t, int32(1), atomic.LoadInt32(&whoamiCalls))
	require.Zero(t, atomic.LoadInt32(&client.refreshCalls), "PAT accounts must not call OAuth refresh even if stale refresh_token remains")
}

func TestOpenAITokenRefresher_NeedsRefresh_SkipsAccountWithoutRefreshToken(t *testing.T) {
	refresher := NewOpenAITokenRefresher(nil, nil)
	expiresAt := time.Now().Add(time.Minute).UTC().Format(time.RFC3339)

	withoutRT := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "access-token",
			"expires_at":   expiresAt,
		},
	}
	require.False(t, refresher.NeedsRefresh(withoutRT, 5*time.Minute))

	withRT := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token":  "access-token",
			"refresh_token": "refresh-token",
			"expires_at":    expiresAt,
		},
	}
	require.True(t, refresher.NeedsRefresh(withRT, 5*time.Minute))

	patWithStaleRT := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token":  "at-test-token",
			"refresh_token": "stale-refresh-token",
			"expires_at":    expiresAt,
			"auth_mode":     OpenAIAuthModePersonalAccessToken,
		},
	}
	require.False(t, refresher.NeedsRefresh(patWithStaleRT, 5*time.Minute))
}

func TestOpenAITokenRefresher_Refresh_PATRemovesStaleOAuthFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{
			"email":"user@example.com",
			"chatgpt_user_id":"user-123",
			"chatgpt_account_id":"acct-123",
			"chatgpt_plan_type":"plus",
			"chatgpt_account_is_fedramp":true
		}`))
	}))
	defer server.Close()

	originalURL := openAICodexPATWhoamiURL
	openAICodexPATWhoamiURL = server.URL
	defer func() { openAICodexPATWhoamiURL = originalURL }()

	svc := NewOpenAIOAuthService(nil, nil)
	defer svc.Stop()
	refresher := NewOpenAITokenRefresher(svc, nil)

	account := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token":  "at-test-token",
			"refresh_token": "stale-refresh-token",
			"id_token":      "stale-id-token",
			"expires_at":    time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
			"expires_in":    3600,
			"client_id":     "stale-client",
			"auth_mode":     OpenAIAuthModePersonalAccessToken,
			"model_mapping": map[string]any{"gpt-5": "gpt-5-codex"},
		},
	}

	credentials, err := refresher.Refresh(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, "at-test-token", credentials["access_token"])
	require.Equal(t, OpenAIAuthModePersonalAccessToken, credentials["auth_mode"])
	require.Equal(t, "personal_access_token", credentials["openai_auth_mode"])
	require.NotContains(t, credentials, "refresh_token")
	require.NotContains(t, credentials, "id_token")
	require.NotContains(t, credentials, "expires_at")
	require.NotContains(t, credentials, "expires_in")
	require.NotContains(t, credentials, "client_id")
	require.Equal(t, map[string]any{"gpt-5": "gpt-5-codex"}, credentials["model_mapping"])
}

func TestOpenAITokenProvider_NoRefreshTokenExpiredAccessTokenReturnsError(t *testing.T) {
	provider := NewOpenAITokenProvider(nil, nil, nil)
	expiresAt := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	account := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "expired-access-token",
			"expires_at":   expiresAt,
		},
	}

	token, err := provider.GetAccessToken(context.Background(), account)
	require.Error(t, err)
	require.Empty(t, token)
	require.Contains(t, err.Error(), "refresh_token is missing")
}
