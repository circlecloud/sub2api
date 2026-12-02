//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide"
	"github.com/stretchr/testify/require"
)

type ideManagementFunc func(context.Context, string, string, []byte) (json.RawMessage, error)

func (f ideManagementFunc) DoManagement(ctx context.Context, operation, token string, body []byte) (json.RawMessage, error) {
	return f(ctx, operation, token, body)
}
func ideTestManagement(f ideManagementFunc) *AntigravityIDEManagement {
	return &AntigravityIDEManagement{newClient: func(string, string) (AntigravityIDEManagementClient, error) { return f, nil }}
}
func ideTestAccount() *Account {
	return &Account{ID: 1, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusActive, Extra: map[string]any{AntigravityRequestModeExtraKey: "ide"}, Credentials: map[string]any{"access_token": "valid-token", "refresh_token": "refresh-token", "project_id": "existing-project", "expires_at": strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)}}
}

func TestAntigravityIDEOAuthSessionModeIsolation(t *testing.T) {
	legacy := NewAntigravityOAuthService(nil)
	defer legacy.Stop()
	ide := NewAntigravityIDEOAuthService(legacy, NewAntigravityIDEManagement(), nil)
	oldSession, err := legacy.GenerateAuthURL(context.Background(), nil)
	require.NoError(t, err)
	ideSession, err := ide.GenerateAuthURL(context.Background(), nil)
	require.NoError(t, err)
	require.Equal(t, oldSession.AuthURL[:40], ideSession.AuthURL[:40])
	_, err = legacy.ExchangeCode(context.Background(), &AntigravityExchangeCodeInput{SessionID: ideSession.SessionID, State: ideSession.State, Code: "code"})
	require.ErrorContains(t, err, "session")
	_, err = ide.ExchangeCode(context.Background(), &AntigravityExchangeCodeInput{SessionID: oldSession.SessionID, State: oldSession.State, Code: "code"})
	require.ErrorContains(t, err, "IDE session")
	_, err = ide.ExchangeCode(context.Background(), &AntigravityExchangeCodeInput{SessionID: ideSession.SessionID, State: "wrong", Code: "code"})
	require.ErrorContains(t, err, "state")
}

func TestAntigravityIDEManagementProjectAndPrivacy(t *testing.T) {
	var operations []string
	manager := ideTestManagement(func(_ context.Context, operation, token string, body []byte) (json.RawMessage, error) {
		operations = append(operations, operation)
		require.Equal(t, "token", token)
		var request map[string]any
		require.NoError(t, json.Unmarshal(body, &request))
		switch operation {
		case "loadCodeAssist":
			metadata := request["metadata"].(map[string]any)
			require.Equal(t, "ANTIGRAVITY", metadata["ide_type"])
			require.Equal(t, antigravityide.DefaultNodeVersion, metadata["ide_version"])
			require.NotContains(t, metadata, "ideType")
			return json.RawMessage(`{"allowedTiers":[{"id":"free-tier","isDefault":true}]}`), nil
		case "onboardUser":
			require.Equal(t, "free-tier", request["tier_id"])
			return json.RawMessage(`{"done":true,"response":{"cloudaicompanionProject":{"id":"new-project"}}}`), nil
		case "setUserSettings":
			require.Contains(t, request, "user_settings")
			return json.RawMessage(`{"userSettings":{}}`), nil
		case "fetchUserInfo":
			require.Equal(t, "new-project", request["project"])
			return json.RawMessage(`{"userSettings":{}}`), nil
		case "retrieveUserQuotaSummary":
			return json.RawMessage(`{"groups":[]}`), nil
		default:
			return nil, fmt.Errorf("unexpected operation %s", operation)
		}
	})
	project, _, err := manager.ResolveProject(context.Background(), "token", "")
	require.NoError(t, err)
	require.Equal(t, "new-project", project)
	require.Equal(t, AntigravityPrivacySet, manager.SetPrivacy(context.Background(), "token", project, ""))
	_, err = manager.RetrieveUserQuotaSummary(context.Background(), "token", project, "")
	require.NoError(t, err)
	require.Equal(t, []string{"loadCodeAssist", "onboardUser", "setUserSettings", "fetchUserInfo", "retrieveUserQuotaSummary"}, operations)
}

func TestAntigravityIDEManagementFallbackAndCancellation(t *testing.T) {
	var hosts []string
	manager := &AntigravityIDEManagement{newClient: func(_, host string) (AntigravityIDEManagementClient, error) {
		hosts = append(hosts, host)
		return ideManagementFunc(func(context.Context, string, string, []byte) (json.RawMessage, error) {
			if len(hosts) == 1 {
				return nil, &antigravityide.StatusError{StatusCode: 503}
			}
			return json.RawMessage(`{"cloudaicompanionProject":"project"}`), nil
		}), nil
	}}
	_, _, err := manager.LoadCodeAssist(context.Background(), "token", "")
	require.NoError(t, err)
	require.Equal(t, []string{antigravityide.BaseURL, antigravityide.ProductionBaseURL}, hosts)
	manager = ideTestManagement(func(context.Context, string, string, []byte) (json.RawMessage, error) {
		return json.RawMessage(`{"allowedTiers":[{"id":"free","isDefault":true}]}`), nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err = manager.ResolveProject(ctx, "token", "")
	require.ErrorIs(t, err, context.Canceled)
}

type ideTokenTestRepo struct {
	AccountRepository
	mu          sync.Mutex
	account     *Account
	writes      int
	extraWrites int
}

func (r *ideTokenTestRepo) GetByID(context.Context, int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	copy := *r.account
	copy.Credentials = maps.Clone(copy.Credentials)
	copy.Extra = maps.Clone(copy.Extra)
	return &copy, nil
}
func (r *ideTokenTestRepo) UpdateCredentials(_ context.Context, _ int64, credentials map[string]any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writes++
	r.account.Credentials = maps.Clone(credentials)
	return nil
}
func (r *ideTokenTestRepo) UpdateExtra(_ context.Context, _ int64, updates map[string]any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.extraWrites++
	r.account.Extra = maps.Clone(r.account.Extra)
	for key, value := range updates {
		r.account.Extra[key] = value
	}
	return nil
}

func TestAntigravityIDETokenRefreshReuseProxyAndLock(t *testing.T) {
	legacy := NewAntigravityOAuthService(nil)
	defer legacy.Stop()
	management := ideTestManagement(func(context.Context, string, string, []byte) (json.RawMessage, error) {
		t.Fatal("existing project must not trigger management calls")
		return nil, nil
	})
	oauth := NewAntigravityIDEOAuthService(legacy, management, nil)
	account := ideTestAccount()
	account.Credentials["expires_at"] = "1"
	proxyID := int64(7)
	account.ProxyID = &proxyID
	account.Proxy = &Proxy{ID: 7, Protocol: "http", Host: "127.0.0.1", Port: 8080}
	var refreshes atomic.Int32
	oauth.refreshToken = func(_ context.Context, refresh, proxy string) (*AntigravityTokenInfo, error) {
		refreshes.Add(1)
		require.Equal(t, "refresh-token", refresh)
		require.Equal(t, "http://127.0.0.1:8080", proxy)
		return &AntigravityTokenInfo{AccessToken: "new-token", ExpiresAt: time.Now().Add(time.Hour).Unix()}, nil
	}
	repo := &ideTokenTestRepo{account: account}
	provider := NewAntigravityIDETokenProvider(repo, nil, oauth, NewOAuthRefreshAPI(repo, nil))
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			snapshot, err := repo.GetByID(context.Background(), 1)
			require.NoError(t, err)
			token, err := provider.GetAccessToken(context.Background(), snapshot)
			require.NoError(t, err)
			require.Equal(t, "new-token", token)
		}()
	}
	wg.Wait()
	require.Equal(t, int32(1), refreshes.Load())
	require.Equal(t, 1, repo.writes)
	require.Equal(t, "existing-project", repo.account.GetCredential("project_id"))
	require.Equal(t, "refresh-token", repo.account.GetCredential("refresh_token"))
	account, err := repo.GetByID(context.Background(), 1)
	require.NoError(t, err)
	account.Extra = map[string]any{}
	_, err = provider.GetAccessToken(context.Background(), account)
	require.Error(t, err)
}

func TestAntigravityIDEProjectCompletionUsesSharedRefreshLock(t *testing.T) {
	var calls atomic.Int32
	manager := ideTestManagement(func(context.Context, string, string, []byte) (json.RawMessage, error) {
		calls.Add(1)
		return json.RawMessage(`{"cloudaicompanionProject":"completed-project"}`), nil
	})
	legacy := NewAntigravityOAuthService(nil)
	defer legacy.Stop()
	account := ideTestAccount()
	delete(account.Credentials, "project_id")
	repo := &ideTokenTestRepo{account: account}
	oauth := NewAntigravityIDEOAuthService(legacy, manager, nil)
	oauth.refreshToken = func(context.Context, string, string) (*AntigravityTokenInfo, error) {
		t.Fatal("project completion must not rotate a valid token")
		return nil, nil
	}
	provider := NewAntigravityIDETokenProvider(repo, nil, oauth, NewOAuthRefreshAPI(repo, nil))
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			snapshot, err := repo.GetByID(context.Background(), 1)
			require.NoError(t, err)
			project, err := provider.GetProjectID(context.Background(), snapshot)
			require.NoError(t, err)
			require.Equal(t, "completed-project", project)
		}()
	}
	wg.Wait()
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, 1, repo.writes)
	require.Equal(t, "valid-token", repo.account.GetCredential("access_token"))
}

func TestAntigravityIDEManualRefreshAndModeChanged(t *testing.T) {
	legacy := NewAntigravityOAuthService(nil)
	defer legacy.Stop()
	oauth := NewAntigravityIDEOAuthService(legacy, NewAntigravityIDEManagement(), nil)
	account := ideTestAccount()
	account.Status = StatusError
	oauth.refreshToken = func(context.Context, string, string) (*AntigravityTokenInfo, error) {
		return &AntigravityTokenInfo{AccessToken: "manual-token", ExpiresAt: time.Now().Add(time.Hour).Unix()}, nil
	}
	repo := &ideTokenTestRepo{account: account}
	provider := NewAntigravityIDETokenProvider(repo, nil, oauth, NewOAuthRefreshAPI(repo, nil))
	_, err := provider.ForceRefreshAccessToken(context.Background(), account)
	require.Error(t, err)
	updated, err := provider.RefreshAccount(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, "manual-token", updated.GetCredential("access_token"))
	repo.account.Extra = map[string]any{}
	_, err = provider.RefreshAccount(context.Background(), account)
	require.Error(t, err)
	require.Equal(t, 1, repo.writes)
	oauth.refreshToken = func(context.Context, string, string) (*AntigravityTokenInfo, error) {
		return nil, errors.New("IDE refresh failed")
	}
	repo.account.Extra = map[string]any{AntigravityRequestModeExtraKey: "ide"}
	_, err = provider.RefreshAccount(context.Background(), repo.account)
	require.ErrorContains(t, err, "IDE refresh failed")
}

func TestAntigravityIDEManagementEntryPoints(t *testing.T) {
	var operations []string
	management := ideTestManagement(func(_ context.Context, operation, _ string, body []byte) (json.RawMessage, error) {
		operations = append(operations, operation)
		if operation == "fetchAvailableModels" || operation == "retrieveUserQuotaSummary" || operation == "fetchUserInfo" {
			var request map[string]any
			require.NoError(t, json.Unmarshal(body, &request))
			require.Equal(t, "manual-project", request["project"])
		}
		switch operation {
		case "loadCodeAssist":
			return json.RawMessage(`{"currentTier":{"id":"free-tier"},"cloudaicompanionProject":"existing-project"}`), nil
		case "fetchAvailableModels":
			return json.RawMessage(`{"models":{"gemini-future":{"quotaInfo":{"remainingFraction":0.5}}}}`), nil
		case "retrieveUserQuotaSummary":
			return json.RawMessage(`{"groups":[]}`), nil
		case "setUserSettings", "fetchUserInfo":
			return json.RawMessage(`{"userSettings":{}}`), nil
		default:
			return nil, fmt.Errorf("unexpected %s", operation)
		}
	})
	legacy := NewAntigravityOAuthService(nil)
	defer legacy.Stop()
	oauth := NewAntigravityIDEOAuthService(legacy, management, nil)
	tokens := NewAntigravityIDETokenProvider(nil, nil, oauth, nil)
	account := ideTestAccount()
	delete(account.Credentials, "project_id")
	account.Credentials["antigravity_project_id"] = "manual-project"
	account.Extra["antigravity_project_id"] = "extra-project"
	testService := &AccountTestService{antigravityIDETokenProvider: tokens, antigravityIDEManagement: management}
	ids, _, err := testService.fetchAntigravityOAuthUpstreamModelsFromURL(context.Background(), account, antigravityide.BaseURL)
	require.NoError(t, err)
	require.Equal(t, []string{"gemini-future"}, ids)
	fetcher := &AntigravityQuotaFetcher{ideTokens: tokens, ideManagement: management}
	quota, err := fetcher.FetchQuota(context.Background(), account, "")
	require.NoError(t, err)
	require.NotNil(t, quota.UsageInfo)
	buckets := NewGoogleQuotaBucketService(&googleQuotaBucketAccountReaderStub{account: account}, tokens, nil)
	buckets.ideManagement = management
	buckets.fetchSummary = func(context.Context, string, string, string) (*antigravity.QuotaSummaryResponse, error) {
		t.Fatal("IDE must not use legacy quota client")
		return nil, nil
	}
	_, err = buckets.Fetch(context.Background(), account.ID)
	require.NoError(t, err)
	models, _, _, _ := googleModelListTestService(t)
	models.adminService = &openAIModelListAdminStub{accounts: []Account{*account}}
	models.ideManagement = management
	models.loadCodeAssist = func(context.Context, string, string) (*antigravity.LoadCodeAssistResponse, error) {
		t.Fatal("IDE must not use legacy subscription client")
		return nil, nil
	}
	_, err = models.Sync(context.Background(), "free", account.ID)
	require.NoError(t, err)
	repo := &ideTokenTestRepo{account: account}
	admin := &adminServiceImpl{accountRepo: repo, antigravityIDEManagement: management}
	require.Equal(t, AntigravityPrivacySet, admin.ForceAntigravityPrivacy(context.Background(), account))
	account.Extra["privacy_mode"] = AntigravityPrivacyFailed
	background := &TokenRefreshService{accountRepo: repo, antigravityIDEManagement: management}
	background.ensureAntigravityPrivacy(context.Background(), account)
	require.Equal(t, 2, repo.extraWrites)
	require.Contains(t, operations, "retrieveUserQuotaSummary")
	require.Contains(t, operations, "loadCodeAssist")
	require.Contains(t, operations, "fetchAvailableModels")
	background = NewTokenRefreshService(repo, nil, nil, nil, legacy, oauth)
	registrations := 0
	for _, registration := range background.registrations {
		if registration.platform == PlatformAntigravity {
			registrations++
			_, ok := registration.executor.(*AntigravityModeTokenRefresher)
			require.True(t, ok)
		}
	}
	require.Equal(t, 1, registrations)
}

func TestAntigravityIDEConfiguredProjectPriority(t *testing.T) {
	legacy := NewAntigravityOAuthService(nil)
	defer legacy.Stop()
	var discoveries atomic.Int32
	management := ideTestManagement(func(context.Context, string, string, []byte) (json.RawMessage, error) {
		discoveries.Add(1)
		return nil, errors.New("configured projects must not trigger discovery")
	})
	oauth := NewAntigravityIDEOAuthService(legacy, management, nil)
	oauth.refreshToken = func(context.Context, string, string) (*AntigravityTokenInfo, error) {
		return &AntigravityTokenInfo{AccessToken: "refreshed", ExpiresAt: time.Now().Add(time.Hour).Unix()}, nil
	}
	provider := NewAntigravityIDETokenProvider(nil, nil, oauth, nil)
	for _, test := range []struct{ primary, credential, extra, want string }{
		{" primary ", "manual", "extra", "primary"},
		{" ", " manual ", "extra", "manual"},
		{"", " ", " extra ", "extra"},
	} {
		t.Run(test.want, func(t *testing.T) {
			account := ideTestAccount()
			account.Credentials["project_id"] = test.primary
			account.Credentials["antigravity_project_id"] = test.credential
			account.Extra["antigravity_project_id"] = test.extra
			project, err := provider.GetProjectID(context.Background(), account)
			require.NoError(t, err)
			require.Equal(t, test.want, project)
			project, err = oauth.FillProjectID(context.Background(), account, "token")
			require.NoError(t, err)
			require.Equal(t, test.want, project)
			refreshed, err := oauth.RefreshAccountToken(context.Background(), account)
			require.NoError(t, err)
			require.Equal(t, strings.TrimSpace(test.primary), refreshed.ProjectID)
			account.Credentials = MergeCredentials(account.Credentials, oauth.BuildAccountCredentials(refreshed))
			require.Equal(t, test.want, account.AntigravityConfiguredProjectID())
		})
	}
	require.Zero(t, discoveries.Load())
}

func TestAntigravityIDERefreshPreservesEditableProjectFallback(t *testing.T) {
	for _, location := range []string{"credentials", "extra"} {
		t.Run(location, func(t *testing.T) {
			legacy := NewAntigravityOAuthService(nil)
			defer legacy.Stop()
			management := ideTestManagement(func(context.Context, string, string, []byte) (json.RawMessage, error) {
				t.Fatal("manual project must not trigger online discovery")
				return nil, nil
			})
			oauth := NewAntigravityIDEOAuthService(legacy, management, nil)
			oauth.refreshToken = func(context.Context, string, string) (*AntigravityTokenInfo, error) {
				return &AntigravityTokenInfo{AccessToken: "refreshed", ExpiresAt: time.Now().Add(time.Hour).Unix()}, nil
			}
			account := ideTestAccount()
			delete(account.Credentials, "project_id")
			if location == "credentials" {
				account.Credentials["antigravity_project_id"] = "project-a"
			} else {
				account.Extra["antigravity_project_id"] = "project-a"
			}
			repo := &ideTokenTestRepo{account: account}
			provider := NewAntigravityIDETokenProvider(repo, nil, oauth, NewOAuthRefreshAPI(repo, nil))
			refreshed, err := provider.RefreshAccount(context.Background(), account)
			require.NoError(t, err)
			require.NotContains(t, refreshed.Credentials, "project_id", "fallback is not promoted during token refresh")
			require.Equal(t, "project-a", refreshed.AntigravityConfiguredProjectID())
			if location == "credentials" {
				repo.account.Credentials["antigravity_project_id"] = "project-b"
			} else {
				repo.account.Extra["antigravity_project_id"] = "project-b"
			}
			edited, err := repo.GetByID(context.Background(), account.ID)
			require.NoError(t, err)
			project, err := provider.GetProjectID(context.Background(), edited)
			require.NoError(t, err)
			require.Equal(t, "project-b", project)
		})
	}
}

func TestAntigravityIDEModelDescriptorProjectSwitchIsolation(t *testing.T) {
	var projects []string
	management := ideTestManagement(func(_ context.Context, operation, _ string, body []byte) (json.RawMessage, error) {
		require.Equal(t, "fetchAvailableModels", operation)
		var request map[string]any
		require.NoError(t, json.Unmarshal(body, &request))
		project, _ := request["project"].(string)
		projects = append(projects, project)
		limit := 1000
		if project == "project-b" {
			limit = 2000
		}
		return json.RawMessage(fmt.Sprintf(`{"models":{"gemini-future":{"supportsThinking":true,"maxOutputTokens":%d}}}`, limit)), nil
	})
	legacy := NewAntigravityOAuthService(nil)
	defer legacy.Stop()
	provider := NewAntigravityIDETokenProvider(nil, nil, NewAntigravityIDEOAuthService(legacy, management, nil), nil)
	account := ideTestAccount()
	delete(account.Credentials, "project_id")
	account.Extra["antigravity_project_id"] = "project-a"
	first, err := provider.GetModelDescriptor(context.Background(), account, "gemini-future")
	require.NoError(t, err)
	require.Equal(t, 1000, first.MaxOutputTokens)
	account.Extra["antigravity_project_id"] = "project-b"
	second, err := provider.GetModelDescriptor(context.Background(), account, "gemini-future")
	require.NoError(t, err)
	require.Equal(t, 2000, second.MaxOutputTokens)
	_, err = provider.GetModelDescriptor(context.Background(), account, "gemini-future")
	require.NoError(t, err)
	require.Equal(t, []string{"project-a", "project-b"}, projects)
}

func TestAntigravityIDEModelDescriptorCacheIsolation(t *testing.T) {
	var calls atomic.Int32
	management := ideTestManagement(func(_ context.Context, operation, token string, _ []byte) (json.RawMessage, error) {
		require.Equal(t, "fetchAvailableModels", operation)
		calls.Add(1)
		limit := 1000
		if token == "second-token" {
			limit = 2000
		}
		return json.RawMessage(fmt.Sprintf(`{"models":{"gemini-future":{"supportsThinking":true,"thinkingLevel":"HIGH","maxOutputTokens":%d}}}`, limit)), nil
	})
	legacy := NewAntigravityOAuthService(nil)
	defer legacy.Stop()
	provider := NewAntigravityIDETokenProvider(nil, nil, NewAntigravityIDEOAuthService(legacy, management, nil), nil)
	first := ideTestAccount()
	second := ideTestAccount()
	second.ID = 2
	second.Credentials["access_token"] = "second-token"
	descriptor, err := provider.GetModelDescriptor(context.Background(), first, "gemini-future")
	require.NoError(t, err)
	require.Equal(t, 1000, descriptor.MaxOutputTokens)
	descriptor, err = provider.GetModelDescriptor(context.Background(), second, "gemini-future")
	require.NoError(t, err)
	require.Equal(t, 2000, descriptor.MaxOutputTokens)
	descriptor.MaxOutputTokens = 99
	descriptor, err = provider.GetModelDescriptor(context.Background(), second, "gemini-future")
	require.NoError(t, err)
	require.Equal(t, 2000, descriptor.MaxOutputTokens)
	require.Equal(t, int32(2), calls.Load())
	provider.modelsMu.Lock()
	entry := provider.models[first.ID]
	entry.expiresAt = time.Now().Add(-time.Second)
	provider.models[first.ID] = entry
	provider.modelsMu.Unlock()
	_, err = provider.GetModelDescriptor(context.Background(), first, "missing")
	require.NoError(t, err)
	require.Equal(t, int32(3), calls.Load())
}
