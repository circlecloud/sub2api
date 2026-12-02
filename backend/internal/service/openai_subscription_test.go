package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

func TestFetchChatGPTSubscriptionExpiresAt(t *testing.T) {
	const wantExpiresAt = "2026-06-10T02:52:15Z"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/backend-api/subscriptions", r.URL.Path)
		require.Equal(t, "acc_123", r.URL.Query().Get("account_id"))
		require.Equal(t, "Bearer access-token", r.Header.Get("Authorization"))

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"plan_type":    "plus",
			"active_until": wantExpiresAt,
			"will_renew":   true,
			"id":           "sub_123",
		})
	}))
	defer server.Close()

	oldURL := chatGPTSubscriptionsURL
	chatGPTSubscriptionsURL = server.URL + "/backend-api/subscriptions"
	t.Cleanup(func() { chatGPTSubscriptionsURL = oldURL })

	got := fetchChatGPTSubscriptionExpiresAt(context.Background(), newTestPrivacyClientFactory(t), "access-token", "", "acc_123")

	require.Equal(t, wantExpiresAt, got)
}

func TestFetchChatGPTAccountInfo_SkipsExpiredWorkspaceCandidate(t *testing.T) {
	expiredAt := time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/backend-api/accounts/check/v4-2023-04-27", r.URL.Path)
		require.Equal(t, "Bearer access-token", r.Header.Get("Authorization"))

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accounts": map[string]any{
				"org-expired-workspace": map[string]any{
					"account": map[string]any{
						"plan_type":  "self_serve_business_usage_based",
						"is_default": true,
					},
					"entitlement": map[string]any{
						"expires_at": expiredAt,
					},
				},
				"personal-account": map[string]any{
					"account": map[string]any{
						"plan_type": "free",
					},
				},
			},
		})
	}))
	defer server.Close()

	oldURL := chatGPTAccountsCheckURL
	chatGPTAccountsCheckURL = server.URL + "/backend-api/accounts/check/v4-2023-04-27"
	t.Cleanup(func() { chatGPTAccountsCheckURL = oldURL })

	got := fetchChatGPTAccountInfo(context.Background(), newTestPrivacyClientFactory(t), "access-token", "", "org-expired-workspace")

	require.NotNil(t, got)
	require.Equal(t, "free", got.PlanType)
	require.Empty(t, got.SubscriptionExpiresAt)
}

func TestFetchChatGPTAccountInfo_SkipsDeactivatedWorkspaceCandidate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/backend-api/accounts/check/v4-2023-04-27", r.URL.Path)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accounts": map[string]any{
				"org-deactivated-workspace": map[string]any{
					"account": map[string]any{
						"plan_type":      "self_serve_business_usage_based",
						"is_default":     true,
						"is_deactivated": true,
					},
				},
				"personal-account": map[string]any{
					"account": map[string]any{
						"plan_type": "pro",
					},
				},
			},
		})
	}))
	defer server.Close()

	oldURL := chatGPTAccountsCheckURL
	chatGPTAccountsCheckURL = server.URL + "/backend-api/accounts/check/v4-2023-04-27"
	t.Cleanup(func() { chatGPTAccountsCheckURL = oldURL })

	got := fetchChatGPTAccountInfo(context.Background(), newTestPrivacyClientFactory(t), "access-token", "", "org-deactivated-workspace")

	require.NotNil(t, got)
	require.Equal(t, "pro", got.PlanType)
}

func TestShouldApplyChatGPTAccountInfoPlanType(t *testing.T) {
	require.False(t, shouldApplyChatGPTAccountInfoPlanType("pro", "self_serve_business_usage_based"))
	require.False(t, shouldApplyChatGPTAccountInfoPlanType("free", "team"))
	require.False(t, shouldApplyChatGPTAccountInfoPlanType("", ""))
	require.True(t, shouldApplyChatGPTAccountInfoPlanType("", "pro"))
}

func TestChatGPTAccountInfoBelongsToTokenAccount(t *testing.T) {
	require.False(t, chatGPTAccountInfoBelongsToTokenAccount(
		&OpenAITokenInfo{ChatGPTAccountID: "personal-a"}, &ChatGPTAccountInfo{AccountID: "workspace-b"}))
	require.True(t, chatGPTAccountInfoBelongsToTokenAccount(
		&OpenAITokenInfo{ChatGPTAccountID: "personal-a"}, &ChatGPTAccountInfo{AccountID: "PERSONAL-A"}))
	// 任一侧缺 ID 时无法区分，保持既有行为（采用 accounts/check 的值）。
	require.True(t, chatGPTAccountInfoBelongsToTokenAccount(
		&OpenAITokenInfo{}, &ChatGPTAccountInfo{AccountID: "workspace-b"}))
	require.True(t, chatGPTAccountInfoBelongsToTokenAccount(
		&OpenAITokenInfo{ChatGPTAccountID: "personal-a"}, &ChatGPTAccountInfo{}))
}

// accounts 的 map key 可能是 "default" 这类别名，account.account_id 才是账号标识。
func TestFetchChatGPTAccountInfo_ReportsAccountID(t *testing.T) {
	futureAt := time.Now().Add(720 * time.Hour).UTC().Format(time.RFC3339)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accounts": map[string]any{
				"default": map[string]any{
					"account": map[string]any{
						"account_id": "personal-account-a",
						"plan_type":  "plus",
						"is_default": true,
					},
					"entitlement": map[string]any{"expires_at": futureAt},
				},
			},
		})
	}))
	defer server.Close()

	oldURL := chatGPTAccountsCheckURL
	chatGPTAccountsCheckURL = server.URL + "/backend-api/accounts/check/v4-2023-04-27"
	t.Cleanup(func() { chatGPTAccountsCheckURL = oldURL })

	got := fetchChatGPTAccountInfo(context.Background(), newTestPrivacyClientFactory(t), "access-token", "", "")
	require.NotNil(t, got)
	require.Equal(t, "plus", got.PlanType)
	require.Equal(t, "personal-account-a", got.AccountID, "应优先取 account.account_id 而不是 map key")
}

// issue #5459：poid 指向的默认 Personal workspace 与 chatgpt_account_id 是两个不同的
// 标识时，accounts/check 返回的是 workspace 的 entitlement.expires_at。plan_type 那侧
// 已被 shouldApplyChatGPTAccountInfoPlanType 挡住（保留 JWT 里的个人套餐），到期时间
// 这侧原先无条件覆盖，于是显示成「个人 Pro + workspace 到期时间」。
func TestEnrichTokenInfo_WorkspaceEntitlementDoesNotOverridePersonalSubscription(t *testing.T) {
	const (
		personalAccountID   = "personal-account-a"
		workspaceAccountID  = "personal-workspace-b"
		personalActiveUntil = "2027-03-01T00:00:00Z"
	)
	workspaceExpiresAt := time.Now().Add(720 * time.Hour).UTC().Format(time.RFC3339)

	subscriptionCalls := 0
	server := newChatGPTBackendTestServer(t, chatGPTBackendTestServerConfig{
		accountsCheck: map[string]any{
			"accounts": map[string]any{
				workspaceAccountID: map[string]any{
					"account": map[string]any{
						"account_id": workspaceAccountID,
						"plan_type":  "pro",
						"is_default": true,
					},
					"entitlement": map[string]any{"expires_at": workspaceExpiresAt},
				},
			},
		},
		onSubscription: func(accountID string) map[string]any {
			subscriptionCalls++
			require.Equal(t, personalAccountID, accountID,
				"必须用个人 chatgpt_account_id 查订阅，而不是 poid workspace")
			return map[string]any{"plan_type": "pro", "active_until": personalActiveUntil, "will_renew": true}
		},
	})
	defer server.Close()

	tokenInfo := &OpenAITokenInfo{
		AccessToken:      "access-token",
		ChatGPTAccountID: personalAccountID,
		OrganizationID:   workspaceAccountID,
		PlanType:         "pro", // 来自 id_token 的个人套餐
	}
	svc := &OpenAIOAuthService{privacyClientFactory: newTestPrivacyClientFactory(t)}
	svc.enrichTokenInfo(context.Background(), tokenInfo, "")

	require.Equal(t, "pro", tokenInfo.PlanType)
	require.Equal(t, personalActiveUntil, tokenInfo.SubscriptionExpiresAt,
		"到期时间必须来自个人订阅 active_until，不能是 workspace 的 entitlement.expires_at")
	require.NotEqual(t, workspaceExpiresAt, tokenInfo.SubscriptionExpiresAt)
	require.Equal(t, 1, subscriptionCalls)
}

// 单个人账号（poid == chatgpt_account_id）是绝大多数情况，行为必须保持不变：
// 直接用 accounts/check 的 entitlement，不额外打订阅端点。
func TestEnrichTokenInfo_KeepsEntitlementWhenAccountMatches(t *testing.T) {
	const personalAccountID = "personal-account-a"
	entitlementExpiresAt := time.Now().Add(720 * time.Hour).UTC().Format(time.RFC3339)

	subscriptionCalls := 0
	server := newChatGPTBackendTestServer(t, chatGPTBackendTestServerConfig{
		accountsCheck: map[string]any{
			"accounts": map[string]any{
				personalAccountID: map[string]any{
					"account": map[string]any{
						"account_id": personalAccountID,
						"plan_type":  "plus",
						"is_default": true,
					},
					"entitlement": map[string]any{"expires_at": entitlementExpiresAt},
				},
			},
		},
		onSubscription: func(string) map[string]any {
			subscriptionCalls++
			return map[string]any{}
		},
	})
	defer server.Close()

	tokenInfo := &OpenAITokenInfo{
		AccessToken:      "access-token",
		ChatGPTAccountID: personalAccountID,
		OrganizationID:   personalAccountID,
		PlanType:         "plus",
	}
	svc := &OpenAIOAuthService{privacyClientFactory: newTestPrivacyClientFactory(t)}
	svc.enrichTokenInfo(context.Background(), tokenInfo, "")

	require.Equal(t, entitlementExpiresAt, tokenInfo.SubscriptionExpiresAt)
	require.Zero(t, subscriptionCalls, "账号一致时不应额外请求订阅端点")
}

// 反向不变式：套餐本身就取自 accounts/check（JWT 没有 plan_type）时，到期时间必须
// 跟着取同一条记录，否则会变成「workspace 套餐 + 个人到期时间」的另一种错配。
func TestEnrichTokenInfo_WorkspacePlanTypeKeepsItsOwnExpiry(t *testing.T) {
	const workspaceAccountID = "workspace-b"
	workspaceExpiresAt := time.Now().Add(720 * time.Hour).UTC().Format(time.RFC3339)

	subscriptionCalls := 0
	server := newChatGPTBackendTestServer(t, chatGPTBackendTestServerConfig{
		accountsCheck: map[string]any{
			"accounts": map[string]any{
				workspaceAccountID: map[string]any{
					"account": map[string]any{
						"account_id": workspaceAccountID,
						"plan_type":  "self_serve_business_usage_based",
						"is_default": true,
					},
					"entitlement": map[string]any{"expires_at": workspaceExpiresAt},
				},
			},
		},
		onSubscription: func(string) map[string]any {
			subscriptionCalls++
			return map[string]any{}
		},
	})
	defer server.Close()

	tokenInfo := &OpenAITokenInfo{
		AccessToken:      "access-token",
		ChatGPTAccountID: "personal-account-a",
		OrganizationID:   workspaceAccountID,
		// id_token 没带 chatgpt_plan_type
	}
	svc := &OpenAIOAuthService{privacyClientFactory: newTestPrivacyClientFactory(t)}
	svc.enrichTokenInfo(context.Background(), tokenInfo, "")

	require.Equal(t, "self_serve_business_usage_based", tokenInfo.PlanType)
	require.Equal(t, workspaceExpiresAt, tokenInfo.SubscriptionExpiresAt,
		"套餐与到期时间必须来自同一条记录")
	require.Zero(t, subscriptionCalls)
}

func TestFetchChatGPTAccountInfo_PlatformDefaultSelection(t *testing.T) {
	for _, tc := range []struct {
		name, body, accountID, plan, expiry string
	}{
		{"default_before_paid", `{"accounts":{"default":{"account":{"account_id":"personal","plan_type":"free"},"entitlement":{"expires_at":"2031-01-01T00:00:00Z"}},"paid":{"account":{"account_id":"paid","plan_type":"pro","is_default":true},"entitlement":{"expires_at":"2032-01-01T00:00:00Z"}}}}`, "personal", "free", "2031-01-01T00:00:00Z"},
		{"default_after_paid", `{"accounts":{"paid":{"account":{"account_id":"paid","plan_type":"pro","is_default":true}},"default":{"account":{"account_id":"personal","plan_type":"free"},"entitlement":{"expires_at":"2031-01-01T00:00:00Z"}}}}`, "personal", "free", "2031-01-01T00:00:00Z"},
		{"default_alias", `{"accounts":{"default":{"account":{"account_id":"personal","plan_type":"free"}},"personal":{"account":{"account_id":"personal","plan_type":"free"}}}}`, "personal", "free", ""},
		{"unique_without_default", `{"accounts":{"workspace-key":{"account":{"account_id":"personal","plan_type":"plus"}}}}`, "personal", "plus", ""},
		{"duplicate_alias_without_default", `{"accounts":{"alias":{"account":{"account_id":"personal","plan_type":"plus"}},"personal":{"account":{"account_id":"personal","plan_type":"plus"}}}}`, "personal", "plus", ""},
		{"invalid_default_with_unique", `{"accounts":{"default":null,"personal":{"account":{"account_id":"personal","plan_type":"plus"}}}}`, "personal", "plus", ""},
		{"multiple_without_default", `{"accounts":{"personal":{"account":{"account_id":"personal","plan_type":"free"}},"paid":{"account":{"account_id":"paid","plan_type":"pro","is_default":true}}}}`, "", "", ""},
		{"explicit_id_only", `{"accounts":{"default":{"account":{"account_id":"personal"}},"paid":{"account":{"account_id":"paid","plan_type":"pro"}}}}`, "personal", "", ""},
		{"unique_id_without_plan", `{"accounts":{"personal":{"account":{"account_id":"personal"}}}}`, "personal", "", ""},
		{"expired_default", `{"accounts":{"default":{"account":{"account_id":"personal","plan_type":"plus"},"entitlement":{"expires_at":"2000-01-01T00:00:00Z"}},"paid":{"account":{"account_id":"paid","plan_type":"pro"}}}}`, "personal", "", ""},
		{"disabled_default", `{"accounts":{"default":{"account":{"account_id":"personal","plan_type":"plus","is_deactivated":true}},"paid":{"account":{"account_id":"paid","plan_type":"pro"}}}}`, "personal", "", ""},
		{"no_explicit_id", `{"accounts":{"default":{"account":{"id":"database-id","organization_id":"org-id","plan_type":"plus"}}}}`, "", "", ""},
		{"unknown_actual_account", `{"accounts":{"known":{"account":{"account_id":"personal","plan_type":"plus"}},"unknown":{"account":{"id":"database-id","plan_type":"free"}}}}`, "", "", ""},
		{"invalid_default_actual_account", `{"accounts":{"default":{"account":{"plan_type":"free"}},"known":{"account":{"account_id":"personal","plan_type":"plus"}}}}`, "", "", ""},
		{"missing_accounts", `{}`, "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			factory := newMockChatGPTAccountInfoFactory(t, tc.body, func(r *http.Request) {
				require.Equal(t, "Bearer fixture-access", r.Header.Get("Authorization"))
				calls++
			})
			// Repetition also exercises Go's changing map traversal order.
			for i := 0; i < 12; i++ {
				got := fetchChatGPTDefaultAccountInfo(context.Background(), factory, "fixture-access", "fixture-proxy")
				if tc.accountID == "" {
					require.Nil(t, got)
					continue
				}
				require.NotNil(t, got)
				require.Equal(t, tc.accountID, got.AccountID)
				require.Equal(t, tc.plan, got.PlanType)
				require.Equal(t, tc.expiry, got.SubscriptionExpiresAt)
			}
			require.Equal(t, 12, calls)
		})
	}
}

func TestFetchChatGPTAccountInfo_LegacySelectionContract(t *testing.T) {
	noPlan := newMockChatGPTAccountInfoFactory(t, `{"accounts":{"default":{"account":{"account_id":"personal"}}}}`, nil)
	require.Nil(t, fetchChatGPTAccountInfo(context.Background(), noPlan, "fixture-access", "", ""))
	require.Equal(t, "personal", fetchChatGPTDefaultAccountInfo(context.Background(), noPlan, "fixture-access", "").AccountID)

	paid := newMockChatGPTAccountInfoFactory(t, `{"accounts":{"default":{"account":{"account_id":"personal","plan_type":"free"}},"paid":{"account":{"account_id":"paid","plan_type":"pro"}}}}`, nil)
	legacy := fetchChatGPTAccountInfo(context.Background(), paid, "fixture-access", "", "")
	require.Equal(t, "paid", legacy.AccountID)
	require.Equal(t, "pro", legacy.PlanType)
}

func TestEnrichTokenInfo_PlatformDefaultAccountMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, body, accountID, plan, expiry string
	}{
		{"default_metadata", `{"accounts":{"default":{"account":{"account_id":"personal","plan_type":"free"},"entitlement":{"expires_at":"2031-01-01T00:00:00Z"}},"paid":{"account":{"account_id":"paid","plan_type":"pro"},"entitlement":{"expires_at":"2032-01-01T00:00:00Z"}}}}`, "personal", "free", "2031-01-01T00:00:00Z"},
		{"default_id_only", `{"accounts":{"default":{"account":{"account_id":"personal"}},"paid":{"account":{"account_id":"paid","plan_type":"pro"},"entitlement":{"expires_at":"2032-01-01T00:00:00Z"}}}}`, "personal", "", ""},
		{"unique", `{"accounts":{"alias":{"account":{"account_id":"personal","plan_type":"plus"}}}}`, "personal", "plus", ""},
		{"ambiguous", `{"accounts":{"one":{"account":{"account_id":"one","plan_type":"free"}},"two":{"account":{"account_id":"two","plan_type":"pro"}}}}`, "", "", ""},
		{"unknown", `{"accounts":{"default":{"account":{"id":"database-id","plan_type":"plus"}}}}`, "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checks, settings, subscriptions := 0, 0, 0
			factory := newMockChatGPTAccountInfoFactory(t, tc.body, func(r *http.Request) {
				require.Equal(t, "Bearer fixture-access", r.Header.Get("Authorization"))
				switch r.URL.Path {
				case "/backend-api/accounts/check/v4-2023-04-27":
					checks++
				case "/backend-api/subscriptions":
					subscriptions++
					require.NotEmpty(t, tc.accountID)
					require.Equal(t, tc.accountID, r.URL.Query().Get("account_id"))
				case "/backend-api/settings/account_user_setting":
					settings++
				}
			})
			svc := &OpenAIOAuthService{privacyClientFactory: func(proxy string) (*req.Client, error) {
				require.Equal(t, "fixture-proxy", proxy)
				return factory(proxy)
			}}
			info := &OpenAITokenInfo{ClientID: openai.WebOAuthClientID, AccessToken: "fixture-access", RefreshToken: "fixture-refresh", IDToken: "fixture-id-token", ExpiresIn: 3600, ExpiresAt: 2000000000, OrganizationID: "unrelated-org"}
			svc.enrichTokenInfo(context.Background(), info, "fixture-proxy")
			require.Equal(t, tc.accountID, info.ChatGPTAccountID)
			require.Equal(t, tc.plan, info.PlanType)
			require.Equal(t, tc.expiry, info.SubscriptionExpiresAt)
			require.Equal(t, "unrelated-org", info.OrganizationID)
			require.Equal(t, "fixture-access", info.AccessToken)
			require.Equal(t, "fixture-refresh", info.RefreshToken)
			require.Equal(t, "fixture-id-token", info.IDToken)
			require.Equal(t, openai.WebOAuthClientID, info.ClientID)
			require.Equal(t, int64(3600), info.ExpiresIn)
			require.Equal(t, int64(2000000000), info.ExpiresAt)
			require.Equal(t, 1, checks)
			require.Equal(t, 1, settings)
			if tc.accountID == "" || tc.expiry != "" {
				require.Zero(t, subscriptions)
			} else {
				require.Equal(t, 1, subscriptions)
			}
		})
	}
}

func TestEnrichTokenInfo_PlatformClaimsPriority(t *testing.T) {
	jwt := func(accountID, plan, expiry string) string {
		body, err := json.Marshal(map[string]any{"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": accountID, "chatgpt_plan_type": plan, "chatgpt_subscription_active_until": expiry,
		}})
		require.NoError(t, err)
		return "header." + base64.RawURLEncoding.EncodeToString(body) + ".signature"
	}
	for _, source := range []string{"structured", "id_token", "access_token", "missing_id"} {
		t.Run(source, func(t *testing.T) {
			factory := newMockChatGPTAccountInfoFactory(t, `{"accounts":{"default":{"account":{"account_id":"default-account","plan_type":"free"},"entitlement":{"expires_at":"2032-01-01T00:00:00Z"}}}}`, nil)
			info := &OpenAITokenInfo{ClientID: openai.WebOAuthClientID, AccessToken: "opaque-access"}
			switch source {
			case "structured":
				info.ChatGPTAccountID, info.PlanType, info.SubscriptionExpiresAt = "canonical", "pro", "2031-01-01T00:00:00Z"
			case "id_token":
				info.IDToken = jwt("canonical", "pro", "2031-01-01T00:00:00Z")
			case "access_token":
				info.AccessToken = jwt("canonical", "pro", "2031-01-01T00:00:00Z")
			case "missing_id":
				info.IDToken = jwt("", "pro", "2031-01-01T00:00:00Z")
			}
			(&OpenAIOAuthService{privacyClientFactory: factory}).enrichTokenInfo(context.Background(), info, "")
			wantID := "canonical"
			if source == "missing_id" {
				wantID = "default-account"
			}
			require.Equal(t, wantID, info.ChatGPTAccountID)
			require.Equal(t, "pro", info.PlanType)
			require.Equal(t, "2031-01-01T00:00:00Z", info.SubscriptionExpiresAt)
		})
	}
}

func TestEnrichTokenInfo_PlatformAccountCheckBestEffort(t *testing.T) {
	for _, failure := range []string{"unauthorized", "network", "invalid_json", "no_accounts", "missing_id"} {
		t.Run(failure, func(t *testing.T) {
			checks, settings := 0, 0
			factory := newMockChatGPTPrivacyClientFactory(t, func(r *http.Request) (*http.Response, error) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/backend-api/accounts/check/v4-2023-04-27":
					checks++
					switch failure {
					case "unauthorized":
						return chatGPTTestJSONResponse(r, http.StatusUnauthorized, `{"error":"unauthorized"}`), nil
					case "network":
						return nil, errors.New("fixture connection failed")
					case "invalid_json":
						return chatGPTTestJSONResponse(r, http.StatusOK, `{"accounts":`), nil
					case "missing_id":
						return chatGPTTestJSONResponse(r, http.StatusOK, `{"accounts":{"default":{"account":{"id":"database-id"}}}}`), nil
					default:
						return chatGPTTestJSONResponse(r, http.StatusOK, `{}`), nil
					}
				case r.Method == http.MethodPatch && r.URL.Path == "/backend-api/settings/account_user_setting":
					settings++
					return chatGPTTestJSONResponse(r, http.StatusOK, `{}`), nil
				default:
					t.Errorf("unexpected best-effort HTTP request: %s %s", r.Method, r.URL.Path)
					return nil, errors.New("unexpected best-effort HTTP request")
				}
			})
			info := &OpenAITokenInfo{ClientID: openai.WebOAuthClientID, AccessToken: "fixture-access", RefreshToken: "fixture-refresh", IDToken: "fixture-id", ExpiresIn: 3600, ExpiresAt: 2000000000, OrganizationID: "unrelated-org", PlanType: "pro"}
			before := *info
			(&OpenAIOAuthService{privacyClientFactory: factory}).enrichTokenInfo(context.Background(), info, "")
			before.PrivacyMode = PrivacyModeTrainingOff
			require.Equal(t, before, *info, "metadata failure must preserve the valid grant")
			require.Equal(t, 1, checks)
			require.Equal(t, 1, settings)
		})
	}
}

func newMockChatGPTAccountInfoFactory(t *testing.T, body string, inspect func(*http.Request)) PrivacyClientFactory {
	t.Helper()
	return newMockChatGPTPrivacyClientFactory(t, func(r *http.Request) (*http.Response, error) {
		if inspect != nil {
			inspect(r)
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/backend-api/accounts/check/v4-2023-04-27":
			return chatGPTTestJSONResponse(r, http.StatusOK, body), nil
		case r.Method == http.MethodGet && r.URL.Path == "/backend-api/subscriptions":
			return chatGPTTestJSONResponse(r, http.StatusOK, `{}`), nil
		case r.Method == http.MethodPatch && r.URL.Path == "/backend-api/settings/account_user_setting":
			require.Equal(t, "training_allowed", r.URL.Query().Get("feature"))
			require.Equal(t, "false", r.URL.Query().Get("value"))
			return chatGPTTestJSONResponse(r, http.StatusOK, `{}`), nil
		default:
			t.Errorf("unexpected metadata HTTP request: %s %s", r.Method, r.URL.Path)
			return nil, errors.New("unexpected metadata HTTP request")
		}
	})
}

type chatGPTBackendTestServerConfig struct {
	accountsCheck  map[string]any
	onSubscription func(accountID string) map[string]any
}

// newChatGPTBackendTestServer 同时接管 accounts/check 与 subscriptions 两个端点，
// 并在 t.Cleanup 里还原包级 URL 变量。
func newChatGPTBackendTestServer(t *testing.T, cfg chatGPTBackendTestServerConfig) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/backend-api/accounts/check/v4-2023-04-27":
			_ = json.NewEncoder(w).Encode(cfg.accountsCheck)
		case "/backend-api/subscriptions":
			body := map[string]any{}
			if cfg.onSubscription != nil {
				body = cfg.onSubscription(r.URL.Query().Get("account_id"))
			}
			_ = json.NewEncoder(w).Encode(body)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	oldAccounts, oldSubscriptions := chatGPTAccountsCheckURL, chatGPTSubscriptionsURL
	chatGPTAccountsCheckURL = server.URL + "/backend-api/accounts/check/v4-2023-04-27"
	chatGPTSubscriptionsURL = server.URL + "/backend-api/subscriptions"
	t.Cleanup(func() {
		chatGPTAccountsCheckURL, chatGPTSubscriptionsURL = oldAccounts, oldSubscriptions
	})
	return server
}

// All requests are intercepted: settings are answered in memory, and only the
// exact loopback fixture endpoints may reach a transport. Unexpected URLs fail.
func newTestPrivacyClientFactory(t *testing.T) PrivacyClientFactory {
	t.Helper()
	return func(string) (*req.Client, error) {
		client := req.C().SetTimeout(time.Second)
		client.GetTransport().WrapRoundTripFunc(func(base http.RoundTripper) req.HttpRoundTripFunc {
			return func(r *http.Request) (*http.Response, error) {
				if r.Method == http.MethodPatch && r.URL.Scheme+"://"+r.URL.Host+r.URL.Path == openAISettingsURL {
					return chatGPTTestJSONResponse(r, http.StatusOK, `{}`), nil
				}
				endpoint := r.URL.Scheme + "://" + r.URL.Host + r.URL.Path
				if r.Method == http.MethodGet && r.URL.Scheme == "http" && r.URL.Hostname() == "127.0.0.1" && (endpoint == chatGPTAccountsCheckURL || endpoint == chatGPTSubscriptionsURL) {
					return base.RoundTrip(r)
				}
				t.Errorf("unexpected privacy HTTP request: %s %s", r.Method, endpoint)
				return nil, errors.New("unexpected privacy HTTP request")
			}
		})
		return client, nil
	}
}

// newMockChatGPTPrivacyClientFactory never delegates to a network transport.
func newMockChatGPTPrivacyClientFactory(t *testing.T, handle func(*http.Request) (*http.Response, error)) PrivacyClientFactory {
	t.Helper()
	return func(string) (*req.Client, error) {
		client := req.C().SetTimeout(time.Second)
		client.GetTransport().WrapRoundTripFunc(func(http.RoundTripper) req.HttpRoundTripFunc {
			return func(r *http.Request) (*http.Response, error) {
				if r.URL.Scheme != "https" || r.URL.Host != "chatgpt.com" {
					t.Errorf("unexpected privacy HTTP target: %s", r.URL.Host)
					return nil, errors.New("unexpected privacy HTTP target")
				}
				return handle(r)
			}
		})
		return client, nil
	}
}

func chatGPTTestJSONResponse(r *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)), Request: r,
	}
}
