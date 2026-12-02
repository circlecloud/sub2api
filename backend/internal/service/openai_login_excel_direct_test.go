package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

func TestOpenAILoginExcelDirectAuthorization(t *testing.T) {
	for _, method := range []string{OpenAILoginMethodPasswordTOTP, OpenAILoginMethodEmailOTP} {
		for _, previousStatus := range []string{"", StatusError, "legacy", StatusDisabled, StatusActive} {
			reauthorize := previousStatus != ""
			for _, fail := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/previous_status_%s/failure_%t", method, previousStatus, fail), func(t *testing.T) {
					svc, web, fetcher, repo, _ := newOpenAILoginServiceForTest()
					web.startErr = errors.New("Web bootstrap must not run")
					svc.loginClient = &passwordServiceTestClient{fakeOpenAILoginClient: web, login: func(OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error) {
						t.Fatal("Web password login must not run")
						return nil, nil
					}}
					exchange := &excelEmailOTPOAuthClient{accessToken: "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_plan_type":"plus"}}`)) + ".sig"}
					oauth := NewOpenAIOAuthService(nil, exchange)
					defer oauth.Stop()
					svc.privacyClientFactory = func(string) (*req.Client, error) {
						t.Fatal("Excel must not request ChatGPT metadata or privacy settings")
						return nil, errors.New("unexpected ChatGPT request")
					}
					oauth.SetPrivacyClientFactory(svc.privacyClientFactory)
					authorizer := &fakeOpenAILoginToOAuthClient{authorizeFn: func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
						require.Nil(t, input.Credential)
						require.Equal(t, method, input.LoginMethod)
						require.Equal(t, "person@example.com", input.Email)
						require.NotNil(t, input.ManualOTPProvider)
						require.NotNil(t, input.WorkspaceSelector)
						require.NotNil(t, input.TOTPProvider)
						if method == OpenAILoginMethodPasswordTOTP {
							require.Equal(t, "fixture-password", input.Password.Password)
							require.Equal(t, "JBSWY3DPEHPK3PXP", input.TOTPSecret)
						}
						parsed, err := url.Parse(input.AuthURL)
						require.NoError(t, err)
						require.Equal(t, openai.ExcelWebOAuthClientID, parsed.Query().Get("client_id"))
						require.Equal(t, "/api/accounts/authorize", parsed.Path)
						if fail {
							return nil, errors.New("authorization failed")
						}
						return &OpenAILoginToOAuthAuthorizeResult{Code: "excel-code", State: input.State}, nil
					}}
					cache := &openAILoginTokenCacheStub{}
					svc.loginToOAuthService = NewOpenAILoginToOAuthService(repo, svc.mailboxRepo, svc.providerRepo, nil, oauth, authorizer, cache, fetcher, web)
					var result *Account
					var err error
					cooldown := time.Now().Add(time.Hour)
					if reauthorize {
						previous := &Account{ID: 200, Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: previousStatus, Credentials: map[string]any{
							"email": "person@example.com", "authorized_email": "person@example.com", "client_id": openai.ExcelWebOAuthClientID,
							"access_token": "old-access", "refresh_token": "old-refresh", "password": "fixture-password", "totp_secret": "JBSWY3DPEHPK3PXP",
							"cookie_header": "legacy-web-cookie", "chatgpt_plan_type": "old-web-plan", "plan_type": "admin-override",
						}, RateLimitResetAt: &cooldown, OverloadUntil: &cooldown}
						if previousStatus == StatusError {
							previous.ErrorMessage = "Token revoked (401): synthetic old credential"
							previous.TempUnschedulableUntil = &cooldown
							previous.TempUnschedulableReason = "OAuth 401: synthetic old credential"
						}
						if previousStatus == "legacy" {
							previous.Status = StatusError
							previous.UpdatedAt = time.Now().Add(-time.Hour).UTC()
							previous.Credentials[openAILoginCredentialUpdatedAtKey] = previous.UpdatedAt.Format(time.RFC3339)
							previous.Extra = map[string]any{"openai_login_updated_at": previous.UpdatedAt.Format(time.RFC3339)}
						}
						repo.store.accounts[200] = cloneAccountForOpenAILoginTest(previous)
						// Bulk reauthorization can reuse the stored credentials and target client.
						result, err = svc.ReauthorizeWithEmailOTP(context.Background(), OpenAILoginReauthorizeInput{AccountID: 200, LoginMethod: method})
						if fail {
							require.Equal(t, previous, repo.store.accounts[200])
							require.Zero(t, cache.deleteCalled)
						}
					} else {
						result, err = svc.CreateWithEmailOTP(context.Background(), OpenAILoginCreateInput{
							ClientID: openai.ExcelWebOAuthClientID, LoginMethod: method, Email: "person@example.com",
							Password: &OpenAIAccountPasswordInput{Password: "fixture-password"}, TOTPSecret: "JBSWY3DPEHPK3PXP",
						})
					}
					require.Zero(t, web.startCalls)
					require.Zero(t, web.submitCalls)
					require.Zero(t, fetcher.calls)
					if fail {
						require.Error(t, err)
						require.Nil(t, result)
						require.Zero(t, exchange.exchangeCalled)
						return
					}
					require.NoError(t, err)
					require.Equal(t, AccountTypeWeb, result.Type)
					require.Equal(t, exchange.accessToken, result.GetCredential("access_token"))
					require.Equal(t, openai.ExcelWebOAuthClientID, result.GetCredential("client_id"))
					require.Equal(t, openai.ExcelWebOAuthClientID, exchange.lastClientID)
					credential := openAILoginSessionCredentialFromCredentials(result.Credentials)
					require.Empty(t, credential.CookieHeader)
					require.Empty(t, credential.Cookies)
					require.Empty(t, result.GetCredential("cookie_header"))
					require.Equal(t, "plus", result.GetCredential("chatgpt_plan_type"))
					if reauthorize {
						require.Equal(t, "admin-override", result.GetCredential("plan_type"))
						require.Equal(t, result, repo.store.accounts[200])
						require.Equal(t, &cooldown, result.RateLimitResetAt)
						require.Equal(t, &cooldown, result.OverloadUntil)
						require.Nil(t, result.TempUnschedulableUntil)
						require.Empty(t, result.TempUnschedulableReason)
						require.Empty(t, result.ErrorMessage)
						if previousStatus == StatusError || previousStatus == "legacy" {
							require.Equal(t, StatusActive, result.Status)
							require.True(t, result.Schedulable)
						} else {
							require.Equal(t, previousStatus, result.Status)
							require.False(t, result.Schedulable)
						}
					}
					if method == OpenAILoginMethodPasswordTOTP {
						require.Equal(t, "fixture-password", result.GetCredential("password"))
						require.Equal(t, "JBSWY3DPEHPK3PXP", result.GetCredential("totp_secret"))
					}
				})
			}
		}
	}
}

func TestOpenAILoginPlatformDirectAuthorization(t *testing.T) {
	for _, method := range []string{OpenAILoginMethodPasswordTOTP, OpenAILoginMethodEmailOTP} {
		for _, reauthorize := range []bool{false, true} {
			for _, cacheFails := range []bool{false, true} {
				if !reauthorize && cacheFails {
					continue
				}
				t.Run(fmt.Sprintf("%s/reauthorize_%t/cache_fails_%t", method, reauthorize, cacheFails), func(t *testing.T) {
					svc, web, fetcher, repo, _ := newOpenAILoginServiceForTest()
					web.startErr = errors.New("Web bootstrap must not run")
					svc.loginClient = &passwordServiceTestClient{fakeOpenAILoginClient: web, login: func(OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error) {
						t.Fatal("Web password login must not run")
						return nil, nil
					}}
					proxyID := int64(7)
					proxyRepo := &fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{7: {ID: 7, Protocol: "http", Host: "127.0.0.7", Port: 18080}}}
					svc.proxyRepo = proxyRepo
					const proxyURL = "http://127.0.0.7:18080"
					exchange := &excelEmailOTPOAuthClient{accessToken: "platform-fixture-access", idToken: "platform-fixture-id"}
					oauth := NewOpenAIOAuthService(proxyRepo, exchange)
					defer oauth.Stop()
					checks, settings := 0, 0
					mockFactory := newMockChatGPTAccountInfoFactory(t, `{"accounts":{"default":{"account":{"account_id":"default-account","plan_type":"free"},"entitlement":{"expires_at":"2031-01-01T00:00:00Z"}},"paid":{"account":{"account_id":"paid-account","plan_type":"pro"},"entitlement":{"expires_at":"2032-01-01T00:00:00Z"}}}}`, func(r *http.Request) {
						require.Equal(t, int32(1), exchange.exchangeCalled, "metadata must follow exchange")
						require.Equal(t, "Bearer "+exchange.accessToken, r.Header.Get("Authorization"))
						if r.URL.Path == "/backend-api/accounts/check/v4-2023-04-27" {
							checks++
						} else if r.URL.Path == "/backend-api/settings/account_user_setting" {
							settings++
						} else {
							t.Errorf("unexpected Platform endpoint: %s", r.URL.Path)
						}
					})
					svc.privacyClientFactory = func(proxy string) (*req.Client, error) {
						require.Equal(t, proxyURL, proxy)
						return mockFactory(proxy)
					}
					oauth.SetPrivacyClientFactory(svc.privacyClientFactory)
					authorizer := &fakeOpenAILoginToOAuthClient{authorizeFn: func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
						require.Nil(t, input.Credential)
						require.Equal(t, method, input.LoginMethod)
						require.Equal(t, "person@example.com", input.Email)
						require.Equal(t, proxyURL, input.ProxyURL)
						require.NotNil(t, input.ManualOTPProvider)
						require.NotNil(t, input.TOTPProvider)
						if method == OpenAILoginMethodPasswordTOTP {
							require.Equal(t, "fixture-password", input.Password.Password)
							require.Equal(t, "JBSWY3DPEHPK3PXP", input.TOTPSecret)
						}
						parsed, err := url.Parse(input.AuthURL)
						require.NoError(t, err)
						require.Equal(t, openai.WebOAuthClientID, parsed.Query().Get("client_id"))
						require.Equal(t, openai.WebOAuthRedirectURI, parsed.Query().Get("redirect_uri"))
						require.Equal(t, openai.WebOAuthRedirectURI, input.RedirectURI)
						require.NotEmpty(t, input.State)
						require.Equal(t, input.State, parsed.Query().Get("state"))
						return &OpenAILoginToOAuthAuthorizeResult{Code: "platform-code", State: input.State}, nil
					}}
					cache := &openAILoginTokenCacheStub{}
					if cacheFails {
						cache.deleteErr = errors.New("fixture cache unavailable")
					}
					svc.loginToOAuthService = NewOpenAILoginToOAuthService(repo, svc.mailboxRepo, svc.providerRepo, proxyRepo, oauth, authorizer, cache, fetcher, web)
					var result *Account
					var err error
					before := time.Now().Unix()
					previous := &Account{ID: 200, Platform: PlatformOpenAI, Type: AccountTypeWeb, ProxyID: &proxyID, Credentials: map[string]any{
						"email": "person@example.com", "authorized_email": "person@example.com", "client_id": openai.WebOAuthClientID,
						"password": "fixture-password", "totp_secret": "JBSWY3DPEHPK3PXP", "access_token": "old-access", "refresh_token": "old-refresh", "id_token": "old-id",
						"chatgpt_account_id": "default-account", "chatgpt_plan_type": "old-plan", "plan_type": "admin-override",
						"cookie_header": "legacy-cookie", "session_token": "legacy-session-token", "session": map[string]any{"cookie_header": "legacy-cookie", "refresh_token": "old-refresh"},
					}}
					if reauthorize {
						repo.store.accounts[200] = cloneAccountForOpenAILoginTest(previous)
						result, err = svc.ReauthorizeWithEmailOTP(context.Background(), OpenAILoginReauthorizeInput{AccountID: 200, LoginMethod: method})
					} else {
						result, err = svc.CreateWithEmailOTP(context.Background(), OpenAILoginCreateInput{ClientID: openai.WebOAuthClientID, LoginMethod: method, Email: "person@example.com", ProxyID: &proxyID,
							Password: &OpenAIAccountPasswordInput{Password: "fixture-password"}, TOTPSecret: "JBSWY3DPEHPK3PXP"})
					}
					require.Zero(t, web.startCalls)
					require.Zero(t, web.submitCalls)
					require.Zero(t, fetcher.calls)
					require.Equal(t, 1, checks, "reuse enrichment's single accounts/check request")
					require.Equal(t, 1, settings)
					require.Equal(t, proxyURL, exchange.lastProxyURL)
					if cacheFails {
						require.Error(t, err)
						require.Nil(t, result)
						require.Equal(t, previous, repo.store.accounts[200])
						return
					}
					require.NoError(t, err)
					require.Equal(t, exchange.accessToken, result.GetCredential("access_token"))
					require.Equal(t, "rt", result.GetCredential("refresh_token"))
					require.Equal(t, exchange.idToken, result.GetCredential("id_token"))
					require.Equal(t, openai.WebOAuthClientID, result.GetCredential("client_id"))
					require.Equal(t, openai.WebOAuthClientID, exchange.lastClientID)
					require.Equal(t, openai.WebOAuthRedirectURI, exchange.lastRedirectURI)
					require.Equal(t, "default-account", result.GetCredential("chatgpt_account_id"))
					require.Equal(t, "free", result.GetCredential("chatgpt_plan_type"))
					require.Equal(t, "2031-01-01T00:00:00Z", result.GetCredential("subscription_expires_at"))
					expiry, parseErr := time.Parse(time.RFC3339, result.GetCredential("expires_at"))
					require.NoError(t, parseErr)
					require.GreaterOrEqual(t, expiry.Unix(), before+3600)
					require.LessOrEqual(t, expiry.Unix(), time.Now().Unix()+3600)
					require.Empty(t, result.GetCredential("cookie_header"))
					require.Empty(t, result.GetCredential("session_token"))
					require.Empty(t, openAILoginSessionCredentialFromCredentials(result.Credentials).CookieHeader)
					if reauthorize {
						require.Equal(t, "admin-override", result.GetCredential("plan_type"))
					}
				})
			}
		}
	}
}

func TestOpenAIWebOAuth_PlatformManualExchangeEnrichesDefaultAccount(t *testing.T) {
	for _, failure := range []string{"", "unauthorized", "network", "invalid_json", "no_accounts"} {
		t.Run(failure, func(t *testing.T) {
			proxyID := int64(7)
			proxyRepo := &fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{7: {ID: 7, Protocol: "http", Host: "127.0.0.7", Port: 18080}}}
			exchange := &excelEmailOTPOAuthClient{accessToken: "platform-fixture-access", idToken: "platform-fixture-id"}
			oauth := NewOpenAIOAuthService(proxyRepo, exchange)
			defer oauth.Stop()
			checks, settings := 0, 0
			factory := newMockChatGPTPrivacyClientFactory(t, func(r *http.Request) (*http.Response, error) {
				require.Equal(t, "Bearer "+exchange.accessToken, r.Header.Get("Authorization"))
				require.Equal(t, int32(1), exchange.exchangeCalled)
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/backend-api/accounts/check/v4-2023-04-27":
					checks++
					switch failure {
					case "unauthorized":
						return chatGPTTestJSONResponse(r, http.StatusUnauthorized, `{}`), nil
					case "network":
						return nil, errors.New("fixture connection failed")
					case "invalid_json":
						return chatGPTTestJSONResponse(r, http.StatusOK, `{"accounts":`), nil
					case "no_accounts":
						return chatGPTTestJSONResponse(r, http.StatusOK, `{}`), nil
					default:
						return chatGPTTestJSONResponse(r, http.StatusOK, `{"accounts":{"default":{"account":{"account_id":"default-account","plan_type":"free"},"entitlement":{"expires_at":"2031-01-01T00:00:00Z"}},"paid":{"account":{"account_id":"paid-account","plan_type":"pro"}}}}`), nil
					}
				case r.Method == http.MethodPatch && r.URL.Path == "/backend-api/settings/account_user_setting":
					settings++
					return chatGPTTestJSONResponse(r, http.StatusOK, `{}`), nil
				default:
					t.Errorf("unexpected manual exchange HTTP request: %s %s", r.Method, r.URL.Path)
					return nil, errors.New("unexpected manual exchange HTTP request")
				}
			})
			oauth.SetPrivacyClientFactory(func(proxyURL string) (*req.Client, error) {
				require.Equal(t, "http://127.0.0.7:18080", proxyURL)
				return factory(proxyURL)
			})
			auth, err := oauth.GenerateAuthURLForContext(context.Background(), OpenAIAuthURLInput{Platform: PlatformOpenAI, AccountType: AccountTypeWeb, Mode: "oauth", ClientID: openai.WebOAuthClientID, ProxyID: &proxyID})
			require.NoError(t, err)
			parsed, err := url.Parse(auth.AuthURL)
			require.NoError(t, err)
			repo := newFakeOpenAILoginAccountRepo()
			repo.store.accounts[200] = &Account{ID: 200, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"email": "person@example.com", "authorized_email": "person@example.com", "access_token": "old-access", "client_id": openai.WebOAuthClientID}}
			cache := &openAILoginTokenCacheStub{}
			writer := NewOpenAIWebOAuthAuthorizationService(repo, oauth, cache)
			before := time.Now().Unix()
			account, err := writer.ExchangeCode(context.Background(), 200, OpenAIWebOAuthExchangeCodeInput{SessionID: auth.SessionID, Code: "manual-platform-code", State: parsed.Query().Get("state"), ClientID: openai.WebOAuthClientID, RedirectURI: auth.RedirectURI})
			require.NoError(t, err)
			require.Equal(t, 1, checks)
			require.Equal(t, 1, settings)
			require.Equal(t, exchange.accessToken, account.GetCredential("access_token"))
			require.Equal(t, "rt", account.GetCredential("refresh_token"))
			require.Equal(t, exchange.idToken, account.GetCredential("id_token"))
			require.Equal(t, openai.WebOAuthClientID, account.GetCredential("client_id"))
			require.Equal(t, "http://127.0.0.7:18080", exchange.lastProxyURL)
			require.GreaterOrEqual(t, account.GetCredentialAsInt64("expires_at"), before+3600)
			require.LessOrEqual(t, account.GetCredentialAsInt64("expires_at"), time.Now().Unix()+3600)
			require.Equal(t, account.Credentials, repo.store.accounts[200].Credentials)
			require.Equal(t, int32(2), cache.deleteCalled)
			if failure == "" {
				require.Equal(t, "default-account", account.GetCredential("chatgpt_account_id"))
				require.Equal(t, "free", account.GetCredential("chatgpt_plan_type"))
				require.Equal(t, "2031-01-01T00:00:00Z", account.GetCredential("subscription_expires_at"))
			} else {
				require.Empty(t, account.GetCredential("chatgpt_account_id"))
				require.Empty(t, account.GetCredential("chatgpt_plan_type"))
			}
		})
	}
}

func TestOpenAILoginOAuthGrantRejectsConflictingIdentity(t *testing.T) {
	for _, info := range []*OpenAITokenInfo{
		{AccessToken: "fixture-access", Email: "other@example.com"},
		{AccessToken: "fixture-access", Email: "person@example.com", ChatGPTUserID: "other-user"},
	} {
		credential := &OpenAILoginSessionCredential{AccessToken: "original-access", ChatGPTUserID: "original-user"}
		err := applyOpenAILoginOAuthGrant(credential, info, "person@example.com")
		require.ErrorContains(t, err, "OPENAI_LOGIN_OAUTH_IDENTITY_MISMATCH")
		require.Equal(t, "original-access", credential.AccessToken)
		require.Equal(t, "original-user", credential.ChatGPTUserID)
	}
}

func TestOpenAIExcelTokenIdentityWithoutWebMetadata(t *testing.T) {
	claims := `{"email":"excel@example.com","https://api.openai.com/auth":{"chatgpt_account_id":"excel-account","chatgpt_user_id":"excel-user","organizations":[{"id":"excel-org","is_default":true}]}}`
	token := &OpenAITokenInfo{ClientID: openai.ExcelWebOAuthClientID, AccessToken: "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".sig"}
	svc := &OpenAIOAuthService{privacyClientFactory: func(string) (*req.Client, error) {
		t.Fatal("Excel identity must come from its token")
		return nil, nil
	}}
	svc.enrichTokenInfo(context.Background(), token, "")
	require.Equal(t, "excel@example.com", token.Email)
	require.Equal(t, "excel-account", token.ChatGPTAccountID)
	require.Equal(t, "excel-user", token.ChatGPTUserID)
	require.Equal(t, "excel-org", token.OrganizationID)
}

func TestOpenAILoginPlanGrantMatrix(t *testing.T) {
	for _, clientID := range []string{openai.ClientID, openai.ExcelWebOAuthClientID, openai.WebOAuthClientID, openai.ChatGPTWebOAuthClientID} {
		for _, tc := range []struct{ name, structuredPlan, idPlan, accessPlan, want string }{
			{"structured", "team", "plus", "free", "team"}, {"id", "", "plus", "free", "plus"}, {"id_fallback", "", "pro", "", "pro"}, {"access", "", "", "plus", "plus"}, {"unknown", "", "", "", ""},
		} {
			t.Run(clientID+"/"+tc.name, func(t *testing.T) {
				claims := fmt.Sprintf(`{"iss":"https://auth.openai.com","exp":2000000000,"https://api.openai.com/profile":{"email":"fixture@example.com"},"https://api.openai.com/auth":{"chatgpt_account_id":"account","chatgpt_user_id":"fixture-user","user_id":"fixture-auth-user","chatgpt_plan_type":%q}}`, tc.accessPlan)
				idClaims := fmt.Sprintf(`{"https://api.openai.com/auth":{"chatgpt_account_id":"account","chatgpt_plan_type":%q}}`, tc.idPlan)
				info := &OpenAITokenInfo{ClientID: clientID, PlanType: tc.structuredPlan, IDToken: "header." + base64.RawURLEncoding.EncodeToString([]byte(idClaims)) + ".sig", AccessToken: "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".sig"}
				(&OpenAIOAuthService{}).enrichTokenInfo(context.Background(), info, "")
				require.Equal(t, "fixture@example.com", info.Email)
				require.Empty(t, info.SubscriptionExpiresAt) // JWT exp describes token validity only.
				info.SubscriptionExpiresAt = "2030-01-01T00:00:00Z"
				credential := &OpenAILoginSessionCredential{}
				require.NoError(t, applyOpenAILoginOAuthGrant(credential, info, "fixture@example.com"))
				stored := buildOpenAILoginAccountCredentials(credential, 0, 0, "fixture@example.com", time.Time{})
				require.Equal(t, tc.want, stringCredential(stored, "chatgpt_plan_type"))
				require.Empty(t, stored["plan_type"])
				require.Equal(t, info.SubscriptionExpiresAt, stored["subscription_expires_at"])
			})
		}
	}
}

func TestOpenAILoginSubscriptionClaimsPriority(t *testing.T) {
	jwt := func(plan, expiry, account string) string {
		claims := fmt.Sprintf(`{"exp":2000000000,"https://api.openai.com/auth":{"chatgpt_account_id":%q,"chatgpt_plan_type":%q,"chatgpt_subscription_active_until":%q}}`, account, plan, expiry)
		return "header." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".sig"
	}
	for _, tc := range []struct{ name, structuredPlan, structuredExpiry, idPlan, idExpiry, accessPlan, accessExpiry, accessAccount, wantPlan, wantExpiry string }{
		{"structured", "pro", "2025-01-01T00:00:00Z", "plus", "2030-01-01T00:00:00Z", "free", "2031-01-01T00:00:00Z", "account", "pro", "2025-01-01T00:00:00Z"},
		{"id", "", "", "pro", "2025-01-01T00:00:00Z", "free", "2031-01-01T00:00:00Z", "account", "pro", "2025-01-01T00:00:00Z"},
		{"id_expiry_only", "", "", "", "2030-01-01T00:00:00Z", "plus", "2031-01-01T00:00:00Z", "account", "plus", "2030-01-01T00:00:00Z"},
		{"access_expiry", "", "", "plus", "", "plus", "2031-01-01T00:00:00Z", "account", "plus", "2031-01-01T00:00:00Z"},
		{"conflicting_plan", "", "", "pro", "", "free", "2031-01-01T00:00:00Z", "account", "pro", ""},
		{"different_identity", "", "", "pro", "", "pro", "2031-01-01T00:00:00Z", "other-account", "pro", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &OpenAITokenInfo{ClientID: openai.ExcelWebOAuthClientID, PlanType: tc.structuredPlan, SubscriptionExpiresAt: tc.structuredExpiry, IDToken: jwt(tc.idPlan, tc.idExpiry, "account"), AccessToken: jwt(tc.accessPlan, tc.accessExpiry, tc.accessAccount)}
			(&OpenAIOAuthService{}).enrichTokenInfo(context.Background(), info, "")
			require.Equal(t, tc.wantPlan, info.PlanType)
			require.Equal(t, tc.wantExpiry, info.SubscriptionExpiresAt)
			credential := &OpenAILoginSessionCredential{}
			require.NoError(t, applyOpenAILoginOAuthGrant(credential, info, "fixture@example.com"))
			stored := buildOpenAILoginAccountCredentials(credential, 0, 0, "fixture@example.com", time.Time{})
			require.Equal(t, tc.wantExpiry, stringCredential(stored, "subscription_expires_at"))
			merged := MergeOpenAIWebOAuthTokenCredentials(&Account{Credentials: map[string]any{"chatgpt_account_id": "account", "chatgpt_plan_type": tc.wantPlan}}, info)
			require.Equal(t, tc.wantExpiry, stringCredential(merged, "subscription_expires_at"))
			if tc.structuredPlan == "" {
				oauth := NewOpenAIOAuthService(nil, &openaiOAuthClientRefreshStub{response: &openai.TokenResponse{AccessToken: info.AccessToken, IDToken: info.IDToken, ExpiresIn: 3600}})
				defer oauth.Stop()
				refreshed, err := oauth.RefreshTokenWithClientID(context.Background(), "refresh-fixture", "", openai.ExcelWebOAuthClientID)
				require.NoError(t, err)
				require.Equal(t, tc.wantPlan, refreshed.PlanType)
				require.Equal(t, tc.wantExpiry, refreshed.SubscriptionExpiresAt)
				require.Equal(t, tc.wantExpiry, stringCredential(oauth.BuildAccountCredentials(refreshed), "subscription_expires_at"))
			}
		})
	}
}

func TestOpenAILoginPlanOpaqueAccessFallback(t *testing.T) {
	for _, accessToken := range []string{"opaque-access", "header.invalid-json.signature", "header.e30.signature"} {
		info := &OpenAITokenInfo{ClientID: openai.ExcelWebOAuthClientID, AccessToken: accessToken, PlanType: "plus"}
		(&OpenAIOAuthService{}).enrichTokenInfo(context.Background(), info, "")
		require.Equal(t, "plus", info.PlanType)
		require.Empty(t, info.SubscriptionExpiresAt)
	}
}

func TestOpenAILoginPlanReauthorizationMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, email, accountID, plan, expiry, wantPlan, wantExpiry string
		changed                                                    bool
	}{
		{"same_empty", "same@example.com", "account", "", "", "plus", "2030-01-01T00:00:00Z", false},
		{"same_plan", "same@example.com", "account", "plus", "", "plus", "2030-01-01T00:00:00Z", false},
		{"new_plan", "same@example.com", "account", "pro", "", "pro", "", false},
		{"new_expiry", "same@example.com", "account", "pro", "2031-01-01T00:00:00Z", "pro", "2031-01-01T00:00:00Z", false},
		{"new_email", "other@example.com", "account", "", "", "", "", true},
		{"new_account", "same@example.com", "other-account", "", "", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := map[string]any{"email": "same@example.com", "authorized_email": "same@example.com", "chatgpt_account_id": "account", "chatgpt_plan_type": "plus", "plan_type": "manual-pro", "subscription_expires_at": "2030-01-01T00:00:00Z", "session": map[string]any{"plan_type": "plus", "subscription_expires_at": "2030-01-01T00:00:00Z"}}
			merged := MergeOpenAIWebOAuthTokenCredentials(&Account{Credentials: old}, &OpenAITokenInfo{Email: tc.email, ChatGPTAccountID: tc.accountID, PlanType: tc.plan, SubscriptionExpiresAt: tc.expiry})
			require.Equal(t, tc.wantPlan, stringCredential(merged, "chatgpt_plan_type"))
			require.Equal(t, tc.wantExpiry, stringCredential(merged, "subscription_expires_at"))
			if tc.changed {
				require.Empty(t, merged["plan_type"])
				require.Empty(t, merged["session"])
			} else {
				require.Equal(t, "manual-pro", merged["plan_type"])
				credential := &OpenAILoginSessionCredential{PlanType: tc.plan, SubscriptionExpiresAt: tc.expiry, ChatGPTAccountID: tc.accountID}
				preserveOpenAILoginSubscription(credential, old)
				require.Equal(t, tc.wantPlan, credential.PlanType)
				require.Equal(t, tc.wantExpiry, credential.SubscriptionExpiresAt)
			}
			require.Equal(t, "plus", old["chatgpt_plan_type"])
		})
	}
}

func TestOpenAILoginDirectStartBindsOwnerAndClientWithoutWebClient(t *testing.T) {
	for _, clientID := range []string{openai.ExcelWebOAuthClientID, openai.WebOAuthClientID, ""} {
		t.Run(clientID, func(t *testing.T) {
			svc, _, _, repo, _ := newOpenAILoginServiceForTest()
			svc.loginClient = nil
			ctx := WithOpenAILoginOwner(context.Background(), 7)
			started, err := svc.Start(ctx, OpenAILoginStartInput{ClientID: clientID, Email: "person@example.com"})
			require.NoError(t, err)
			require.Equal(t, "pending_authorization", started.Status)
			session, ok := svc.sessionStore.Get(started.LoginSessionID)
			require.True(t, ok)
			require.Equal(t, openai.NormalizeWebOAuthClientID(clientID), session.ClientID)
			_, err = svc.Complete(WithOpenAILoginOwner(context.Background(), 8), OpenAILoginCompleteInput{LoginSessionID: started.LoginSessionID})
			require.ErrorContains(t, err, "OPENAI_LOGIN_SESSION_FORBIDDEN")
			_, err = svc.Complete(ctx, OpenAILoginCompleteInput{LoginSessionID: started.LoginSessionID, ClientID: openai.ChatGPTWebOAuthClientID})
			require.ErrorContains(t, err, "OPENAI_LOGIN_CLIENT_CHANGED")
			require.Empty(t, repo.store.accounts)
			require.NoError(t, svc.CancelSession(ctx, started.LoginSessionID))
		})
	}
}
