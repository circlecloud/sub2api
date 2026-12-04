package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

type authorizedIdentityTokenClient struct {
	OpenAIOAuthClient
	token *openai.TokenResponse
}

func (c authorizedIdentityTokenClient) ExchangeCode(context.Context, string, string, string, string, string) (*openai.TokenResponse, error) {
	return c.token, nil
}

func (c authorizedIdentityTokenClient) RefreshTokenWithClientID(context.Context, string, string, string) (*openai.TokenResponse, error) {
	return c.token, nil
}

type authorizedIdentityVerifierFunc func(context.Context, string, string, string) (*openai.SIWCIdentity, error)

func (f authorizedIdentityVerifierFunc) VerifyOAuthIDToken(ctx context.Context, raw, clientID, proxyURL string) (*openai.SIWCIdentity, error) {
	return f(ctx, raw, clientID, proxyURL)
}

func testOpenAIAuthorizedIdentityJWT(t *testing.T, email, clientID string) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"iss": openai.SIWCIssuer, "aud": []string{clientID}, "sub": "synthetic-user",
		"email": email, "email_verified": true,
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
		"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "synthetic-workspace"},
	})
	require.NoError(t, err)
	return "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString(payload) + ".synthetic-signature"
}

func TestOpenAIAuthorizedIdentityTwoStageGrant(t *testing.T) {
	const email = "synthetic@example.invalid"
	for _, tc := range []struct {
		accountType string
		clientID    string
	}{
		{AccountTypeOAuth, openai.ClientID},
		{AccountTypeWeb, openai.WebOAuthClientID},
	} {
		t.Run(tc.accountType, func(t *testing.T) {
			ctx := context.Background()
			idToken := testOpenAIAuthorizedIdentityJWT(t, email, tc.clientID)
			client := authorizedIdentityTokenClient{token: &openai.TokenResponse{
				AccessToken: "synthetic-access", RefreshToken: "synthetic-refresh", IDToken: idToken, ExpiresIn: 3600,
			}}
			exchange := NewOpenAIOAuthService(nil, client)
			t.Cleanup(exchange.Stop)
			writer := NewOpenAIOAuthService(nil, nil)
			t.Cleanup(writer.Stop)
			cache := &siwcTestTokenCache{}
			exchange.identityGrantCache, writer.identityGrantCache = cache, cache
			exchange.identityVerifier = authorizedIdentityVerifierFunc(func(_ context.Context, raw, clientID, _ string) (*openai.SIWCIdentity, error) {
				require.Equal(t, tc.clientID, clientID)
				require.Equal(t, idToken, raw)
				return &openai.SIWCIdentity{Email: email, EmailVerified: true}, nil
			})
			auth, err := exchange.GenerateAuthURLForContext(ctx, OpenAIAuthURLInput{
				Platform: PlatformOpenAI, AccountType: tc.accountType, Mode: "oauth", ClientID: tc.clientID,
			})
			require.NoError(t, err)
			result, err := exchange.ExchangeCode(ctx, &OpenAIExchangeCodeInput{
				SessionID: auth.SessionID, State: extractOAuthStateFromAuthURL(auth.AuthURL), Code: "isolated-code",
			})
			require.NoError(t, err)
			exchange.RememberAuthorizedIdentity(ctx, result)
			wireJSON, err := json.Marshal(result)
			require.NoError(t, err)
			require.NotContains(t, string(wireJSON), "authorized_email")
			require.NotContains(t, string(wireJSON), OpenAIAuthorizedIdentityCredentialKey)
			var clientCopy OpenAITokenInfo
			require.NoError(t, json.Unmarshal(wireJSON, &clientCopy))
			credentials := writer.BuildAccountCredentials(&clientCopy)
			credentials["email"] = "editable@example.invalid"
			account := &Account{ID: 1, Platform: PlatformOpenAI, Type: tc.accountType, Credentials: maps.Clone(credentials)}
			applyOpenAIAuthorizedIdentityGrant(writer.WithRememberedAuthorizedIdentity(ctx, credentials), account, credentials)
			require.Equal(t, email, openAITrustedAuthorizedEmail(account))
			account.Credentials["refresh_token"] = "different-refresh"
			require.Empty(t, openAITrustedAuthorizedEmail(account))
			delete(account.Credentials, OpenAIAuthorizedIdentityCredentialKey)
			applyOpenAIAuthorizedIdentityGrant(writer.WithRememberedAuthorizedIdentity(ctx, account.Credentials), account, account.Credentials)
			require.Empty(t, openAITrustedAuthorizedEmail(account))

			// A refresh response uses the same two-stage flow as an authorization code.
			rotated, err := exchange.RefreshTokenWithClientID(ctx, "synthetic-old-refresh", "", tc.clientID)
			require.NoError(t, err)
			require.Equal(t, email, rotated.verifiedEmail)
		})
	}
}

func TestOpenAIAuthorizedIdentityAccountRefresh(t *testing.T) {
	ctx := context.Background()
	const email = "synthetic@example.invalid"
	client := authorizedIdentityTokenClient{token: &openai.TokenResponse{
		AccessToken: "synthetic-rotated-access", RefreshToken: "synthetic-rotated-refresh", ExpiresIn: 3600,
	}}
	oauth := NewOpenAIOAuthService(nil, client)
	t.Cleanup(oauth.Stop)
	for _, tc := range []struct {
		name, recordedRefresh, newID, wantEmail string
	}{
		{name: "verified refresh without an ID token", recordedRefresh: "synthetic-refresh", wantEmail: email},
		{name: "retained refresh from a different authorization"},
		{name: "unverifiable ID token", recordedRefresh: "synthetic-refresh", newID: "unverifiable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{
				"access_token": "synthetic-access", "refresh_token": "synthetic-refresh", "client_id": openai.ClientID,
			}}
			recordOpenAIAuthorizedIdentity(account.Credentials, email, tc.recordedRefresh)
			client.token.IDToken = tc.newID
			rotated, err := oauth.RefreshAccountToken(ctx, account)
			require.NoError(t, err)
			credentials := MergeCredentials(account.Credentials, oauth.BuildAccountCredentials(rotated))
			renewOpenAIAuthorizedIdentity(rotated, credentials)
			account.Credentials = credentials
			require.Equal(t, tc.wantEmail, openAITrustedAuthorizedEmail(account))
			if tc.wantEmail != "" {
				require.Equal(t, client.token.RefreshToken, recordedOpenAIRefreshToken(account, client.token.RefreshToken))
			}
		})
	}
}

func TestOpenAIAuthorizedIdentityUnverifiedAndConflictingGrants(t *testing.T) {
	ctx := context.Background()
	const email = "synthetic@example.invalid"
	idToken := testOpenAIAuthorizedIdentityJWT(t, email, openai.ClientID)
	client := authorizedIdentityTokenClient{token: &openai.TokenResponse{
		AccessToken: "synthetic-access", RefreshToken: "synthetic-refresh", IDToken: idToken, ExpiresIn: 3600,
	}}
	oauth := NewOpenAIOAuthService(nil, client)
	t.Cleanup(oauth.Stop)
	oauth.identityVerifier = authorizedIdentityVerifierFunc(func(context.Context, string, string, string) (*openai.SIWCIdentity, error) {
		return nil, errors.New("synthetic signature verification failed")
	})
	result, err := oauth.RefreshTokenWithClientID(ctx, "synthetic-refresh", "", openai.ClientID)
	require.NoError(t, err)
	require.Equal(t, email, result.Email, "unverified metadata remains available for ordinary accounts")
	require.Empty(t, result.verifiedEmail)
	credentials := oauth.BuildAccountCredentials(result)
	credentials["authorized_email"] = email
	account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: credentials}
	require.Empty(t, openAITrustedAuthorizedEmail(account))

	credentials["access_token"] = testOpenAIAuthorizedIdentityJWT(t, "another@example.invalid", openai.ClientID)
	RecordOpenAIAuthorizedIdentity(credentials, email)
	require.NotContains(t, credentials, OpenAIAuthorizedIdentityCredentialKey)

	payload, err := json.Marshal(map[string]any{
		"email": email, "aud": openai.ClientID,
		"https://api.openai.com/profile": map[string]string{"email": "another@example.invalid"},
	})
	require.NoError(t, err)
	credentials["access_token"] = "opaque-access"
	credentials["id_token"] = "header." + base64.RawURLEncoding.EncodeToString(payload) + ".synthetic-signature"
	RecordOpenAIAuthorizedIdentity(credentials, email)
	require.NotContains(t, credentials, OpenAIAuthorizedIdentityCredentialKey)
	_, err = SIWCShadowParentEmail(account)
	require.ErrorContains(t, err, "conflicting authorized emails")
}
