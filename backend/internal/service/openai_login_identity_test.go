package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

func (r *fakeOpenAILoginAccountRepo) FindOpenAILoginIdentity(ctx context.Context, accountType, accountID, userID string) (*Account, error) {
	accountID, userID = strings.TrimSpace(accountID), strings.TrimSpace(userID)
	if accountID == "" || userID == "" {
		return nil, nil
	}
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	var existing *Account
	for _, account := range r.store.accounts {
		if account.Platform == PlatformOpenAI && account.Type == accountType && account.ParentAccountID == nil &&
			!account.IsOpenAIPersonalAccessToken() && !account.IsOpenAIAgentIdentity() &&
			strings.TrimSpace(account.GetCredential("chatgpt_account_id")) == accountID && strings.TrimSpace(account.GetCredential("chatgpt_user_id")) == userID {
			if existing != nil {
				return nil, infraerrors.New(http.StatusConflict, OpenAILoginIdentityConflictReason, "multiple accounts match the openai login identity")
			}
			existing = cloneAccountForOpenAILoginTest(account)
		}
	}
	return existing, nil
}

func TestOpenAILoginCreateImageSizeTiers(t *testing.T) {
	for _, accountType := range []string{AccountTypeWeb, AccountTypeOAuth} {
		for _, method := range []string{OpenAILoginMethodEmailOTP, OpenAILoginMethodPasswordTOTP} {
			t.Run(accountType+"/"+method, func(t *testing.T) {
				create, repo := newOpenAILoginImageSizeCreator(t, accountType, method)
				first := create("first", `{"extra":{"openai_image_size_tiers":["1K","2K"]}}`)
				require.Equal(t, []string{"1K", "2K"}, first.OpenAIImageSizeTiers())
				require.Equal(t, []any{"1K", "2K"}, repo.store.accounts[first.ID].Extra[AccountExtraOpenAIImageSizeTiers])
				require.Equal(t, true, first.Extra[openAIOAuthWebBackendEnabledExtraKey])

				second := create("second", `{"extra":{"openai_image_size_tiers":["4K"]}}`)
				require.NotEqual(t, first.ID, second.ID)
				require.Equal(t, []string{"4K"}, second.OpenAIImageSizeTiers())
				require.Equal(t, []string{"1K", "2K"}, repo.store.accounts[first.ID].OpenAIImageSizeTiers())

				first.Extra["managed_setting"] = "keep"
				require.NoError(t, repo.Update(context.Background(), first))
				for _, request := range []struct {
					name, payload string
					want          []any
				}{
					{"omitted extra", `{}`, []any{"1K", "2K"}},
					{"empty extra", `{"extra":{}}`, []any{"1K", "2K"}},
					{"other extra", `{"extra":{"other_setting":true}}`, []any{"1K", "2K"}},
					{"replace tiers", `{"extra":{"openai_image_size_tiers":["2K"]}}`, []any{"2K"}},
					{"unrestricted empty", `{"extra":{"openai_image_size_tiers":[]}}`, []any{}},
					{"unrestricted all", `{"extra":{"openai_image_size_tiers":["1K","2K","4K"]}}`, []any{"1K", "2K", "4K"}},
				} {
					t.Run(request.name, func(t *testing.T) {
						updated := create("first", request.payload)
						require.Equal(t, first.ID, updated.ID)
						require.Equal(t, request.want, updated.Extra[AccountExtraOpenAIImageSizeTiers])
						require.Equal(t, request.want, repo.store.accounts[first.ID].Extra[AccountExtraOpenAIImageSizeTiers])
						require.Equal(t, "keep", updated.Extra["managed_setting"])
						require.Equal(t, []string{"4K"}, repo.store.accounts[second.ID].OpenAIImageSizeTiers())
						if len(request.want) == 0 || len(request.want) == 3 {
							require.Nil(t, updated.OpenAIImageSizeTiers())
						}
					})
				}
				unrestricted := create("third", `{}`)
				require.NotContains(t, unrestricted.Extra, AccountExtraOpenAIImageSizeTiers)
				require.Nil(t, unrestricted.OpenAIImageSizeTiers())
				require.Len(t, repo.store.accounts, 3)
			})
		}
	}
}

func newOpenAILoginImageSizeCreator(t *testing.T, accountType, method string) (func(string, string) *Account, *fakeOpenAILoginAccountRepo) {
	t.Helper()
	if accountType == AccountTypeOAuth {
		svc, client, repo := identityOAuthService(t)
		return func(identity, payload string) *Account {
			t.Helper()
			client.token.IDToken = openAILoginPlanAccessToken(t, identity, "user", "org")
			input := identityOAuthLoginInput()
			input.LoginMethod = method
			input.Password = &OpenAIAccountPasswordInput{Password: "fixture-password"}
			input.TOTPSecret = "JBSWY3DPEHPK3PXP"
			require.NoError(t, json.Unmarshal([]byte(payload), &input))
			account, err := svc.CreateOAuthFromEmailOTP(context.Background(), input)
			require.NoError(t, err)
			return account
		}, repo
	}
	svc, client, _, repo, _ := newOpenAILoginServiceForTest()
	if method == OpenAILoginMethodPasswordTOTP {
		svc.loginClient = &passwordServiceTestClient{fakeOpenAILoginClient: client, login: func(input OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error) {
			require.Equal(t, "fixture-password", input.Password)
			require.Equal(t, "JBSWY3DPEHPK3PXP", input.TOTPSecret)
			return client.submitCredential, nil
		}}
	}
	return func(identity, payload string) *Account {
		t.Helper()
		client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "access", ChatGPTAccountID: identity, ChatGPTUserID: "user"}
		input := identityWebLoginInput()
		input.LoginMethod = method
		input.Password = &OpenAIAccountPasswordInput{Password: "fixture-password"}
		input.TOTPSecret = "JBSWY3DPEHPK3PXP"
		require.NoError(t, json.Unmarshal([]byte(payload), &input))
		account, err := svc.CreateWithEmailOTP(context.Background(), input)
		require.NoError(t, err)
		return account
	}, repo
}

func TestOpenAILoginCompleteImageSizeTiers(t *testing.T) {
	svc, _, _, repo, _ := newOpenAILoginServiceForTest()
	start, err := svc.Start(context.Background(), OpenAILoginStartInput{
		ClientID: openai.ChatGPTWebOAuthClientID, Email: "user@example.com", MailProviderID: 1, MailboxID: 10,
	})
	require.NoError(t, err)
	input := OpenAILoginCompleteInput{LoginSessionID: start.LoginSessionID, ClientID: openai.ChatGPTWebOAuthClientID}
	require.NoError(t, json.Unmarshal([]byte(`{"extra":{"openai_image_size_tiers":["4K"]}}`), &input))
	account, err := svc.Complete(context.Background(), input)
	require.NoError(t, err)
	require.Equal(t, []string{"4K"}, account.OpenAIImageSizeTiers())
	require.Equal(t, []any{"4K"}, repo.store.accounts[account.ID].Extra[AccountExtraOpenAIImageSizeTiers])
}

func identityWebLoginInput() OpenAILoginCreateInput {
	return OpenAILoginCreateInput{Email: "user@example.com", MailProviderID: 1, MailboxID: 10, ClientID: openai.ChatGPTWebOAuthClientID}
}

func TestOpenAILoginIdentityWebRetryPreservesManagementConfiguration(t *testing.T) {
	for _, status := range []string{StatusActive, StatusError, StatusDisabled} {
		t.Run(status, func(t *testing.T) {
			svc, client, fetcher, repo, _ := newOpenAILoginServiceForTest()
			fetcher.otp = &MailCodeOTPResult{Code: "123456"}
			client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "old-token", RefreshToken: "old-refresh", ChatGPTAccountID: "acct", ChatGPTUserID: "user"}
			account, err := svc.CreateWithEmailOTP(context.Background(), identityWebLoginInput())
			require.NoError(t, err)
			oldProxyID := int64(48)
			until := time.Now().Add(time.Hour)
			account.Name, account.ProxyID, account.Concurrency, account.Priority = "managed", &oldProxyID, 17, 23
			account.Status, account.Schedulable = status, false
			account.ErrorMessage, account.RateLimitResetAt = "invalid authentication", &until
			account.TempUnschedulableUntil, account.TempUnschedulableReason = &until, "existing temporary block"
			account.GroupIDs = []int64{7, 8}
			account.Credentials["model_mapping"] = map[string]any{"custom": "gpt"}
			account.Extra[openAIOAuthWebBackendEnabledExtraKey] = false
			account.Extra["openai_images_oauth_route"] = "managed-route"
			require.NoError(t, repo.Update(context.Background(), account))
			cache := &openAILoginTokenCacheStub{}
			svc.loginToOAuthService = &OpenAILoginToOAuthService{tokenCache: cache}
			client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "new-token", RefreshToken: "new-refresh", ChatGPTAccountID: "acct", ChatGPTUserID: "user"}
			input := identityWebLoginInput()
			input.Name, input.Concurrency, input.Priority, input.GroupIDs = "requested", 2, 3, []int64{999}
			flowProxyID := int64(8)
			input.OAuthProxyID = &flowProxyID
			svc.proxyRepo = &fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{8: {ID: 8, Protocol: "http", Host: "localhost", Port: 8080}}}
			updated, err := svc.CreateWithEmailOTP(context.Background(), input)
			require.NoError(t, err)
			require.Equal(t, account.ID, updated.ID)
			require.Len(t, repo.store.accounts, 1)
			require.Equal(t, "new-token", updated.GetCredential("access_token"))
			require.Equal(t, "new-refresh", OpenAIWebRefreshTokenFromAccount(updated))
			require.Equal(t, "managed", updated.Name)
			require.Equal(t, &oldProxyID, updated.ProxyID)
			require.Equal(t, 17, updated.Concurrency)
			require.Equal(t, 23, updated.Priority)
			require.Equal(t, []int64{7, 8}, updated.GroupIDs)
			require.Equal(t, account.Credentials["model_mapping"], updated.Credentials["model_mapping"])
			require.Equal(t, false, updated.Extra[openAIOAuthWebBackendEnabledExtraKey])
			require.Equal(t, "managed-route", updated.Extra["openai_images_oauth_route"])
			require.Equal(t, status == StatusError, updated.Schedulable)
			require.Equal(t, account.TempUnschedulableUntil, updated.TempUnschedulableUntil)
			require.Equal(t, account.TempUnschedulableReason, updated.TempUnschedulableReason)
			require.Equal(t, updated.TempUnschedulableUntil, repo.store.accounts[updated.ID].TempUnschedulableUntil)
			require.Equal(t, updated.TempUnschedulableReason, repo.store.accounts[updated.ID].TempUnschedulableReason)
			expectedStatus := status
			if status == StatusError {
				expectedStatus = StatusActive
			}
			require.Equal(t, expectedStatus, updated.Status)
			require.Empty(t, updated.ErrorMessage)
			require.Nil(t, updated.RateLimitResetAt)
			require.Equal(t, int32(2), cache.deleteCalled)
			require.Equal(t, int32(0), cache.setCalled)
			require.Equal(t, 2, client.submitCalls)
		})
	}
}

type identityOAuthClient struct {
	openaiOAuthClientStateStub
	token *openai.TokenResponse
}

func (c *identityOAuthClient) ExchangeCode(context.Context, string, string, string, string, string) (*openai.TokenResponse, error) {
	clone := *c.token
	return &clone, nil
}

func identityOAuthService(t *testing.T) (*OpenAILoginToOAuthService, *identityOAuthClient, *fakeOpenAILoginAccountRepo) {
	t.Helper()
	svc, _, _, _, repo, _ := newOpenAILoginToOAuthEmailOTPServiceForTest()
	svc.oauthService.Stop()
	client := &identityOAuthClient{token: &openai.TokenResponse{AccessToken: "old-access", RefreshToken: "old-refresh", ExpiresIn: 3600, IDToken: openAILoginPlanAccessToken(t, "acct", "user", "org")}}
	svc.oauthService = NewOpenAIOAuthService(&fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{}}, client)
	t.Cleanup(svc.oauthService.Stop)
	return svc, client, repo
}

func identityOAuthLoginInput() OpenAILoginCreateOAuthInput {
	return OpenAILoginCreateOAuthInput{Email: "user@example.com", MailProviderID: 1, MailboxID: 10}
}

func TestOpenAILoginIdentityOAuthRetryPreservesManagementConfiguration(t *testing.T) {
	svc, client, repo := identityOAuthService(t)
	account, err := svc.CreateOAuthFromEmailOTP(context.Background(), identityOAuthLoginInput())
	require.NoError(t, err)
	proxyID := int64(12)
	account.Name, account.Priority, account.Concurrency, account.ProxyID = "managed", 9, 15, &proxyID
	account.Status, account.Schedulable = StatusDisabled, false
	account.GroupIDs = []int64{2}
	account.Credentials["plan_type"] = "administrator-override"
	account.Extra[openAIOAuthWebBackendEnabledExtraKey] = false
	require.NoError(t, repo.Update(context.Background(), account))
	client.token.AccessToken, client.token.RefreshToken = "new-access", "new-refresh"
	input := identityOAuthLoginInput()
	input.Name, input.Priority, input.Concurrency, input.GroupIDs = "requested", 1, 2, []int64{999}
	updated, err := svc.CreateOAuthFromEmailOTP(context.Background(), input)
	require.NoError(t, err)
	require.Equal(t, account.ID, updated.ID)
	require.Len(t, repo.store.accounts, 1)
	require.Equal(t, "new-access", updated.GetCredential("access_token"))
	require.Equal(t, "new-refresh", updated.GetCredential("refresh_token"))
	require.Equal(t, "administrator-override", updated.GetCredential("plan_type"))
	require.Equal(t, false, updated.Extra[openAIOAuthWebBackendEnabledExtraKey])
	require.Equal(t, "managed", updated.Name)
	require.Equal(t, &proxyID, updated.ProxyID)
	require.Equal(t, 9, updated.Priority)
	require.Equal(t, 15, updated.Concurrency)
	require.Equal(t, []int64{2}, updated.GroupIDs)
	require.Equal(t, StatusDisabled, updated.Status)
	require.False(t, updated.Schedulable)
	require.Equal(t, int32(2), svc.tokenCache.(*openAILoginTokenCacheStub).deleteCalled)
}

func TestOpenAILoginIdentityMatchingRequiresTypeAndBothIDs(t *testing.T) {
	for _, targetType := range []string{AccountTypeWeb, AccountTypeOAuth} {
		for _, test := range []struct {
			name, accountID, userID string
			otherType, reuse        bool
		}{
			{"same", "acct", "user", false, true},
			{"trimmed", " acct \n", " user \t", false, true},
			{"other_type", "acct", "user", true, false},
			{"other_account", "other", "user", false, false},
			{"other_user", "acct", "other", false, false},
			{"missing_account", "", "user", false, false},
			{"missing_user", "acct", "", false, false},
		} {
			t.Run(targetType+"/"+test.name, func(t *testing.T) {
				var repo *fakeOpenAILoginAccountRepo
				var login func() (*Account, error)
				if targetType == AccountTypeWeb {
					svc, client, fetcher, accounts, _ := newOpenAILoginServiceForTest()
					repo = accounts
					fetcher.otp = &MailCodeOTPResult{Code: "123456"}
					client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "fresh", ChatGPTAccountID: test.accountID, ChatGPTUserID: test.userID}
					login = func() (*Account, error) { return svc.CreateWithEmailOTP(context.Background(), identityWebLoginInput()) }
				} else {
					svc, client, accounts := identityOAuthService(t)
					repo = accounts
					client.token.IDToken = openAILoginPlanAccessToken(t, test.accountID, test.userID, "org")
					login = func() (*Account, error) {
						return svc.CreateOAuthFromEmailOTP(context.Background(), identityOAuthLoginInput())
					}
				}
				accountType := targetType
				if test.otherType {
					if targetType == AccountTypeWeb {
						accountType = AccountTypeOAuth
					} else {
						accountType = AccountTypeWeb
					}
				}
				existing := &Account{Platform: PlatformOpenAI, Type: accountType, Credentials: map[string]any{"email": "user@example.com", "chatgpt_account_id": " acct\t", "chatgpt_user_id": " user\n"}}
				require.NoError(t, repo.Create(context.Background(), existing))
				account, err := login()
				require.NoError(t, err)
				require.Equal(t, test.reuse, account.ID == existing.ID)
				if !test.reuse {
					require.Len(t, repo.store.accounts, 2)
					require.Empty(t, repo.store.accounts[existing.ID].GetCredential("access_token"))
				}
			})
		}
	}
}

func TestOpenAILoginIdentityDuplicateCandidatesFailWithoutWrites(t *testing.T) {
	svc, client, fetcher, repo, _ := newOpenAILoginServiceForTest()
	fetcher.otp = &MailCodeOTPResult{Code: "123456"}
	for i := 0; i < 2; i++ {
		require.NoError(t, repo.Create(context.Background(), &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"chatgpt_account_id": "acct", "chatgpt_user_id": "user", "access_token": "old"}}))
	}
	client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "fresh", ChatGPTAccountID: "acct", ChatGPTUserID: "user"}
	_, err := svc.CreateWithEmailOTP(context.Background(), identityWebLoginInput())
	require.Equal(t, OpenAILoginIdentityConflictReason, infraerrors.Reason(err))
	require.Zero(t, repo.store.updateCalls)
	require.Zero(t, repo.store.deletedID)
	require.Len(t, repo.store.accounts, 2)
}

func TestOpenAILoginIdentityOAuthRetryRestoresErrorSchedulingAndRetainsTemporaryBlock(t *testing.T) {
	for _, status := range []string{StatusActive, StatusError, StatusDisabled} {
		t.Run(status, func(t *testing.T) {
			svc, _, repo := identityOAuthService(t)
			until := time.Now().Add(time.Hour)
			existing := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: status, Schedulable: false,
				TempUnschedulableUntil: &until, TempUnschedulableReason: "existing temporary block",
				Credentials: map[string]any{"email": "user@example.com", "chatgpt_account_id": "acct", "chatgpt_user_id": "user"}}
			require.NoError(t, repo.Create(context.Background(), existing))
			updated, err := svc.CreateOAuthFromEmailOTP(context.Background(), identityOAuthLoginInput())
			require.NoError(t, err)
			require.Equal(t, existing.ID, updated.ID)
			require.Equal(t, status == StatusError, updated.Schedulable)
			expectedStatus := status
			if status == StatusError {
				expectedStatus = StatusActive
			}
			require.Equal(t, expectedStatus, updated.Status)
			require.Equal(t, existing.TempUnschedulableUntil, updated.TempUnschedulableUntil)
			require.Equal(t, existing.TempUnschedulableReason, updated.TempUnschedulableReason)
			require.Equal(t, updated.TempUnschedulableUntil, repo.store.accounts[updated.ID].TempUnschedulableUntil)
			require.Equal(t, updated.TempUnschedulableReason, repo.store.accounts[updated.ID].TempUnschedulableReason)
		})
	}
}

func TestOpenAILoginIdentityRetryPreservesPlanOverrideAcrossEmailMetadataChanges(t *testing.T) {
	for _, accountType := range []string{AccountTypeWeb, AccountTypeOAuth} {
		for _, oldEmail := range []string{"", "previous@example.com", "user@example.com"} {
			t.Run(accountType+"/"+oldEmail, func(t *testing.T) {
				var repo *fakeOpenAILoginAccountRepo
				var login func() (*Account, error)
				if accountType == AccountTypeWeb {
					svc, client, fetcher, accounts, _ := newOpenAILoginServiceForTest()
					repo = accounts
					fetcher.otp = &MailCodeOTPResult{Code: "123456"}
					client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "fresh", ChatGPTAccountID: "acct", ChatGPTUserID: "user"}
					login = func() (*Account, error) { return svc.CreateWithEmailOTP(context.Background(), identityWebLoginInput()) }
				} else {
					svc, client, accounts := identityOAuthService(t)
					repo = accounts
					client.token.AccessToken = "fresh"
					login = func() (*Account, error) {
						return svc.CreateOAuthFromEmailOTP(context.Background(), identityOAuthLoginInput())
					}
				}
				existing := &Account{Platform: PlatformOpenAI, Type: accountType, Credentials: map[string]any{
					"email": oldEmail, "authorized_email": oldEmail, "chatgpt_account_id": "acct", "chatgpt_user_id": "user",
					"access_token": "stale", "refresh_token": "stale-refresh", "client_id": "previous-client",
					"password": "stale-password", "totp_secret": "stale-secret", "plan_type": "administrator-override",
				}}
				require.NoError(t, repo.Create(context.Background(), existing))
				updated, err := login()
				require.NoError(t, err)
				require.Equal(t, existing.ID, updated.ID)
				require.Len(t, repo.store.accounts, 1)
				require.Equal(t, "fresh", updated.GetCredential("access_token"))
				require.Equal(t, "administrator-override", updated.GetCredential("plan_type"))
				require.NotEqual(t, "stale-refresh", updated.GetCredential("refresh_token"))
				if oldEmail != "user@example.com" {
					require.Empty(t, updated.GetCredential("password"))
					require.Empty(t, updated.GetCredential("totp_secret"))
				}
				if accountType == AccountTypeOAuth {
					require.True(t, updated.HasOpenAIRefreshToken())
				}
			})
		}
	}
}

func TestOpenAILoginIdentitySaveFailuresPreserveExistingAccount(t *testing.T) {
	for _, accountType := range []string{AccountTypeWeb, AccountTypeOAuth} {
		for _, failure := range []string{"update", "cache"} {
			t.Run(accountType+"/"+failure, func(t *testing.T) {
				var repo *fakeOpenAILoginAccountRepo
				var cache *openAILoginTokenCacheStub
				var login func() (*Account, error)
				if accountType == AccountTypeWeb {
					svc, client, fetcher, accounts, _ := newOpenAILoginServiceForTest()
					repo = accounts
					fetcher.otp = &MailCodeOTPResult{Code: "123456"}
					client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "fresh", ChatGPTAccountID: "acct", ChatGPTUserID: "user"}
					cache = &openAILoginTokenCacheStub{}
					svc.loginToOAuthService = &OpenAILoginToOAuthService{tokenCache: cache}
					proxyID := int64(8)
					svc.proxyRepo = &fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{8: {ID: 8, Protocol: "http", Host: "localhost", Port: 8080}}}
					input := identityWebLoginInput()
					input.OAuthProxyID = &proxyID
					login = func() (*Account, error) { return svc.CreateWithEmailOTP(context.Background(), input) }
				} else {
					svc, _, accounts := identityOAuthService(t)
					repo, cache = accounts, svc.tokenCache.(*openAILoginTokenCacheStub)
					login = func() (*Account, error) {
						return svc.CreateOAuthFromEmailOTP(context.Background(), identityOAuthLoginInput())
					}
				}
				existing := &Account{Name: "managed", Platform: PlatformOpenAI, Type: accountType, Credentials: map[string]any{"email": "user@example.com", "chatgpt_account_id": "acct", "chatgpt_user_id": "user", "access_token": "old"}}
				require.NoError(t, repo.Create(context.Background(), existing))
				before := cloneAccountForOpenAILoginTest(repo.store.accounts[existing.ID])
				if failure == "update" {
					repo.store.updateErr = errors.New("save failed")
				} else {
					cache.deleteErr = errors.New("cache unavailable")
				}
				_, err := login()
				require.Error(t, err)
				require.Equal(t, before, repo.store.accounts[existing.ID])
				require.Zero(t, repo.store.deletedID)
				require.Equal(t, int32(1), cache.deleteCalled)
			})
		}
	}
}
