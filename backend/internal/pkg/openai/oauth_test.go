package openai

import (
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSessionStore_Stop_Idempotent(t *testing.T) {
	store := NewSessionStore()

	store.Stop()
	store.Stop()

	select {
	case <-store.stopCh:
		// ok
	case <-time.After(time.Second):
		t.Fatal("stopCh 未关闭")
	}
}

func TestSessionStore_Stop_Concurrent(t *testing.T) {
	store := NewSessionStore()

	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			store.Stop()
		}()
	}

	wg.Wait()

	select {
	case <-store.stopCh:
		// ok
	case <-time.After(time.Second):
		t.Fatal("stopCh 未关闭")
	}
}

func TestBuildAuthorizationURLForPlatform_OpenAI(t *testing.T) {
	authURL := BuildAuthorizationURLForPlatform("state-1", "challenge-1", DefaultRedirectURI, OAuthPlatformOpenAI)
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("Parse URL failed: %v", err)
	}
	q := parsed.Query()
	if got := q.Get("client_id"); got != ClientID {
		t.Fatalf("client_id mismatch: got=%q want=%q", got, ClientID)
	}
	if got := q.Get("codex_cli_simplified_flow"); got != "true" {
		t.Fatalf("codex flow mismatch: got=%q want=true", got)
	}
	if got := q.Get("id_token_add_organizations"); got != "true" {
		t.Fatalf("id_token_add_organizations mismatch: got=%q want=true", got)
	}
}

func TestBuildAuthorizationURLForOpenAIWebOAuthUsesPlatformOAuthClientAndRedirect(t *testing.T) {
	assertOpenAIWebOAuthAuthURLUsesPlatformOAuth(t, "web")
}

func TestIsOpenAIWebOAuthAccountTypeCanonicalType(t *testing.T) {
	require.True(t, isOpenAIWebOAuthAccountType(" WEB "))
	require.False(t, isOpenAIWebOAuthAccountType("openai-login"))
}

func TestBuildAuthorizationURLForOpenAIWebOAuthHonorsExplicitRedirect(t *testing.T) {
	customRedirect := "https://example.test/oauth/callback"
	authURL, err := BuildAuthorizationURLForContext(AuthorizationURLContext{
		Platform:      "openai",
		AccountType:   "web",
		Mode:          "oauth",
		State:         "state-custom",
		CodeChallenge: "challenge-custom",
		RedirectURI:   customRedirect,
	})
	require.NoError(t, err)
	parsed, err := url.Parse(authURL)
	require.NoError(t, err)
	q := parsed.Query()
	require.Equal(t, WebOAuthClientID, q.Get("client_id"))
	require.Equal(t, customRedirect, q.Get("redirect_uri"))
	require.Empty(t, q.Get("codex_cli_simplified_flow"))
}

func TestBuildAuthorizationURLForOpenAIWebOAuthCanUseChatGPTClientAndRedirect(t *testing.T) {
	authURL, err := BuildAuthorizationURLForContext(AuthorizationURLContext{
		Platform:      OAuthPlatformOpenAI,
		AccountType:   "web",
		Mode:          "oauth",
		ClientID:      ChatGPTWebOAuthClientID,
		State:         "state-chatgpt",
		CodeChallenge: "challenge-chatgpt",
	})
	require.NoError(t, err)

	parsed, err := url.Parse(authURL)
	require.NoError(t, err)
	q := parsed.Query()
	require.Equal(t, ChatGPTWebOAuthClientID, q.Get("client_id"))
	require.Equal(t, ChatGPTWebOAuthRedirectURI, q.Get("redirect_uri"))
	require.Empty(t, q.Get("codex_cli_simplified_flow"))
}

func TestBuildAuthorizationURLForCodexIgnoresWebClientSelection(t *testing.T) {
	authURL, err := BuildAuthorizationURLForContext(AuthorizationURLContext{
		Platform:      OAuthPlatformOpenAI,
		AccountType:   "oauth",
		Mode:          "oauth",
		ClientID:      ChatGPTWebOAuthClientID,
		State:         "state-codex",
		CodeChallenge: "challenge-codex",
	})
	require.NoError(t, err)

	parsed, err := url.Parse(authURL)
	require.NoError(t, err)
	q := parsed.Query()
	require.Equal(t, ClientID, q.Get("client_id"))
	require.Equal(t, DefaultRedirectURI, q.Get("redirect_uri"))
	require.Equal(t, "true", q.Get("codex_cli_simplified_flow"))
}

func TestBuildAuthorizationURLForExcelWebOAuth(t *testing.T) {
	for _, accountType := range []string{"web"} {
		t.Run(accountType, func(t *testing.T) {
			authURL, err := BuildAuthorizationURLForContext(AuthorizationURLContext{
				Platform: OAuthPlatformOpenAI, AccountType: accountType, Mode: "oauth",
				ClientID: ExcelWebOAuthClientID, State: "bps.state.PC", CodeChallenge: "challenge",
			})
			require.NoError(t, err)
			parsed, err := url.Parse(authURL)
			require.NoError(t, err)
			require.Equal(t, ExcelWebOAuthAuthorizeURL, parsed.Scheme+"://"+parsed.Host+parsed.Path)
			require.Equal(t, url.Values{
				"response_type": {"code"}, "client_id": {ExcelWebOAuthClientID},
				"redirect_uri": {ExcelWebOAuthRedirectURI}, "scope": {ExcelWebOAuthScopes},
				"state": {"bps.state.PC"}, "code_challenge": {"challenge"},
				"code_challenge_method": {"S256"}, "audience": {"https://api.openai.com/v1"}, "platform": {"PC"},
			}, parsed.Query())
		})
	}
	require.Equal(t, ExcelWebOAuthClientID, NormalizeWebOAuthClientID(" "+ExcelWebOAuthClientID+" "))
	clientID, codexFlow := OAuthClientConfigByContextAndClientID(OAuthPlatformOpenAI, "oauth", "oauth", ExcelWebOAuthClientID)
	require.Equal(t, ClientID, clientID)
	require.True(t, codexFlow)
}

func TestWebOAuthClientAllowsRefresh(t *testing.T) {
	require.True(t, WebOAuthClientAllowsRefresh(ExcelWebOAuthClientID))
	require.True(t, WebOAuthClientAllowsRefresh(WebOAuthClientID))
	require.True(t, WebOAuthClientAllowsRefresh(""))
	require.False(t, WebOAuthClientAllowsRefresh(ChatGPTWebOAuthClientID))
}

func assertOpenAIWebOAuthAuthURLUsesPlatformOAuth(t *testing.T, accountType string) {
	t.Helper()
	authURL, err := BuildAuthorizationURLForContext(AuthorizationURLContext{
		Platform:      "openai",
		AccountType:   accountType,
		Mode:          "oauth",
		State:         "state-1",
		CodeChallenge: "challenge-1",
	})
	require.NoError(t, err)
	parsed, err := url.Parse(authURL)
	require.NoError(t, err)
	q := parsed.Query()
	require.Equal(t, WebOAuthClientID, q.Get("client_id"))
	require.Equal(t, WebOAuthRedirectURI, q.Get("redirect_uri"))
	require.NotEqual(t, ClientID, q.Get("client_id"))
	require.Empty(t, q.Get("codex_cli_simplified_flow"))
	require.Contains(t, q.Get("scope"), "offline_access")
}
