package service

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

type openaiOAuthClientAuthURLStub struct{}

func (s *openaiOAuthClientAuthURLStub) ExchangeCode(ctx context.Context, code, codeVerifier, redirectURI, proxyURL, clientID string) (*openai.TokenResponse, error) {
	return nil, errors.New("not implemented")
}

func (s *openaiOAuthClientAuthURLStub) RefreshToken(ctx context.Context, refreshToken, proxyURL string) (*openai.TokenResponse, error) {
	return nil, errors.New("not implemented")
}

func (s *openaiOAuthClientAuthURLStub) RefreshTokenWithClientID(ctx context.Context, refreshToken, proxyURL string, clientID string) (*openai.TokenResponse, error) {
	return nil, errors.New("not implemented")
}

func TestOpenAIOAuthService_GenerateAuthURL_OpenAIKeepsCodexFlow(t *testing.T) {
	svc := NewOpenAIOAuthService(nil, &openaiOAuthClientAuthURLStub{})
	defer svc.Stop()

	result, err := svc.GenerateAuthURL(context.Background(), nil, "", PlatformOpenAI)
	require.NoError(t, err)
	require.NotEmpty(t, result.AuthURL)
	require.NotEmpty(t, result.SessionID)

	parsed, err := url.Parse(result.AuthURL)
	require.NoError(t, err)
	q := parsed.Query()
	require.Equal(t, openai.ClientID, q.Get("client_id"))
	require.Equal(t, "true", q.Get("codex_cli_simplified_flow"))

	session, ok := svc.sessionStore.Get(result.SessionID)
	require.True(t, ok)
	require.Equal(t, openai.ClientID, session.ClientID)
}

func TestOpenAIOAuthService_ExchangeCodeBindsRedirectURI(t *testing.T) {
	for _, clientID := range []string{openai.ExcelWebOAuthClientID, openai.WebOAuthClientID, openai.ChatGPTWebOAuthClientID, openai.ClientID} {
		for _, callback := range []string{"", "http://localhost:1456/auth/callback"} {
			t.Run(clientID+callback, func(t *testing.T) {
				client := &openaiOAuthClientStateStub{}
				svc := NewOpenAIOAuthService(nil, client)
				defer svc.Stop()
				accountType := AccountTypeWeb
				if clientID == openai.ClientID {
					accountType = AccountTypeOAuth
				}
				result, err := svc.GenerateAuthURLForContext(context.Background(), OpenAIAuthURLInput{
					Platform: PlatformOpenAI, AccountType: accountType, Mode: "oauth", ClientID: clientID, RedirectURI: callback,
				})
				require.NoError(t, err)
				session, ok := svc.sessionStore.Get(result.SessionID)
				require.True(t, ok)
				input := &OpenAIExchangeCodeInput{SessionID: result.SessionID, Code: "code", State: session.State, RedirectURI: "https://other.example/callback"}
				_, err = svc.ExchangeCode(context.Background(), input)
				require.ErrorContains(t, err, "redirect_uri does not match")
				require.Zero(t, client.exchangeCalled)
				_, ok = svc.sessionStore.Get(result.SessionID)
				require.True(t, ok)
				input.RedirectURI = session.RedirectURI
				_, err = svc.ExchangeCode(context.Background(), input)
				require.NoError(t, err)
				require.Equal(t, session.RedirectURI, client.lastRedirectURI)
				require.Equal(t, clientID, client.lastClientID)
			})
		}
	}
}

func TestGenerateAuthURLForContextOpenAIWebHonorsChatGPTClientIDAndStoresSession(t *testing.T) {
	svc := NewOpenAIOAuthService(nil, &openaiOAuthClientAuthURLStub{})
	defer svc.Stop()

	result, err := svc.GenerateAuthURLForContext(context.Background(), OpenAIAuthURLInput{
		Platform:    PlatformOpenAI,
		AccountType: AccountTypeWeb,
		Mode:        "oauth",
		ClientID:    openai.ChatGPTWebOAuthClientID,
	})
	require.NoError(t, err)
	require.NotEmpty(t, result.AuthURL)
	require.NotEmpty(t, result.SessionID)
	require.Equal(t, openai.ChatGPTWebOAuthClientID, result.ClientID)
	require.Equal(t, openai.ChatGPTWebOAuthRedirectURI, result.RedirectURI)

	parsed, err := url.Parse(result.AuthURL)
	require.NoError(t, err)
	q := parsed.Query()
	require.Equal(t, openai.ChatGPTWebOAuthClientID, q.Get("client_id"))
	require.Equal(t, openai.ChatGPTWebOAuthRedirectURI, q.Get("redirect_uri"))

	session, ok := svc.sessionStore.Get(result.SessionID)
	require.True(t, ok)
	require.Equal(t, openai.ChatGPTWebOAuthClientID, session.ClientID)
	require.Equal(t, openai.ChatGPTWebOAuthRedirectURI, session.RedirectURI)
}

func TestOpenAIOAuthService_GenerateAuthURL_WebOAuthStoresPlatformOAuthContextAndSkipsCodexFlow(t *testing.T) {
	for _, tc := range []struct {
		name        string
		accountType string
	}{
		{name: "canonical web", accountType: AccountTypeWeb},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewOpenAIOAuthService(nil, &openaiOAuthClientAuthURLStub{})
			defer svc.Stop()

			result, err := svc.GenerateAuthURLForContext(context.Background(), OpenAIAuthURLInput{
				Platform:    PlatformOpenAI,
				AccountType: tc.accountType,
				Mode:        "oauth",
			})
			require.NoError(t, err)
			require.NotEmpty(t, result.AuthURL)
			require.NotEmpty(t, result.SessionID)

			parsed, err := url.Parse(result.AuthURL)
			require.NoError(t, err)
			q := parsed.Query()
			require.Equal(t, openai.WebOAuthClientID, q.Get("client_id"))
			require.Equal(t, openai.WebOAuthRedirectURI, q.Get("redirect_uri"))
			require.Empty(t, q.Get("codex_cli_simplified_flow"))
			require.Contains(t, q.Get("scope"), "offline_access")

			session, ok := svc.sessionStore.Get(result.SessionID)
			require.True(t, ok)
			require.Equal(t, openai.WebOAuthClientID, session.ClientID)
			require.Equal(t, openai.WebOAuthRedirectURI, session.RedirectURI)
			require.Equal(t, tc.accountType, session.AccountType)
			require.Equal(t, "oauth", session.Mode)
			require.Equal(t, PlatformOpenAI, session.Platform)
		})
	}
}
