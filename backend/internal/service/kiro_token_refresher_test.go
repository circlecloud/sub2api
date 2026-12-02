package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestKiroTokenRefresher_CanRefreshNeedsRefreshAndCacheKey(t *testing.T) {
	refresher := NewKiroTokenRefresher(nil)
	expiresSoon := strconv.FormatInt(time.Now().Add(2*time.Minute).Unix(), 10)
	expiresLater := strconv.FormatInt(time.Now().Add(30*time.Minute).Unix(), 10)

	require.True(t, refresher.CanRefresh(&Account{Platform: PlatformKiro, Type: AccountTypeOAuth}))
	require.False(t, refresher.CanRefresh(&Account{Platform: PlatformKiro, Type: AccountTypeAPIKey}))
	require.False(t, refresher.CanRefresh(&Account{Platform: PlatformGemini, Type: AccountTypeOAuth}))
	require.Equal(t, "kiro:token:42", refresher.CacheKey(&Account{ID: 42}))
	require.True(t, refresher.NeedsRefresh(&Account{Platform: PlatformKiro, Type: AccountTypeOAuth, Credentials: map[string]any{"expires_at": expiresSoon}}, 5*time.Minute))
	require.False(t, refresher.NeedsRefresh(&Account{Platform: PlatformKiro, Type: AccountTypeOAuth, Credentials: map[string]any{"expires_at": expiresLater}}, 5*time.Minute))
	require.True(t, refresher.NeedsRefresh(&Account{Platform: PlatformKiro, Type: AccountTypeOAuth, Credentials: map[string]any{}}, 5*time.Minute))
}

func TestKiroTokenRefresher_NeedsRefreshAtRefreshWindowBoundary(t *testing.T) {
	refresher := NewKiroTokenRefresher(nil)
	refreshWindow := 3 * time.Minute
	fixedNow := time.Date(2026, 5, 8, 12, 0, 0, 0, time.UTC)
	oldNow := kiroTokenNow
	kiroTokenNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { kiroTokenNow = oldNow })

	account := &Account{Platform: PlatformKiro, Type: AccountTypeOAuth, Credentials: map[string]any{
		"expires_at": fixedNow.Add(refreshWindow).Format(time.RFC3339),
	}}

	require.True(t, refresher.NeedsRefresh(account, refreshWindow))
}

func TestKiroTokenRefresher_RefreshMergesNonTokenFieldsAndDerivesMachineID(t *testing.T) {
	oldRefreshToken := kiroTestRefreshToken("old-refresher")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/token", r.URL.Path)
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "refresh_token", body["grantType"])
		require.Equal(t, oldRefreshToken, body["refreshToken"])
		require.Equal(t, "client-1", body["clientId"])
		require.Equal(t, "secret-1", body["clientSecret"])
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accessToken":  "new-access",
			"refreshToken": "new-refresh",
			"expiresIn":    3600,
			"tokenType":    "Bearer",
		})
	}))
	defer server.Close()

	svc := NewKiroOAuthService(server.Client())
	svc.oidcBaseURL = server.URL
	refresher := NewKiroTokenRefresher(svc)
	account := &Account{
		ID:       7,
		Platform: PlatformKiro,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token":  "old-access",
			"refresh_token": oldRefreshToken,
			"client_id":     "client-1",
			"client_secret": "secret-1",
			"region":        "us-west-2",
			"model_mapping": map[string]any{"claude": "kiro-model"},
			"profile_arn":   "arn:aws:iam::123456789012:role/KiroProfile",
		},
	}

	creds, err := refresher.Refresh(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, "new-access", creds["access_token"])
	require.Equal(t, "new-refresh", creds["refresh_token"])
	require.Equal(t, "client-1", creds["client_id"])
	require.Equal(t, "secret-1", creds["client_secret"])
	require.Equal(t, "us-west-2", creds["region"])
	require.Equal(t, map[string]any{"claude": "kiro-model"}, creds["model_mapping"])
	require.Equal(t, "arn:aws:iam::123456789012:role/KiroProfile", creds["profile_arn"])
	require.Equal(t, sha256HexForTest("KotlinNativeAPI/new-refresh"), creds["machine_id"])
}
