package admin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

func TestCodexImportProfileEmailPriority(t *testing.T) {
	jwt := func(email, profileEmail, accountID string) string {
		return buildCodexImportTestJWT(t, time.Now().Add(time.Hour), map[string]any{
			"email": email, "aud": openai.WebOAuthClientID,
			"https://api.openai.com/profile": map[string]any{"email": profileEmail},
			"https://api.openai.com/auth":    map[string]any{"chatgpt_account_id": accountID},
		})
	}
	accessToken := jwt("", " access@example.com ", "access-account")
	for _, tc := range []struct {
		name, email, idToken, accessToken, wantEmail, wantAccount string
	}{
		{"access profile", "", "", accessToken, "access@example.com", "access-account"},
		{"top-level before profile", "", "", jwt("top@example.com", "nested@example.com", "access-account"), "top@example.com", "access-account"},
		{"blank top-level", "", "", jwt(" ", "nested@example.com", "access-account"), "nested@example.com", "access-account"},
		{"explicit before claims", "json@example.com", jwt("", "id@example.com", "id-account"), accessToken, "json@example.com", "json-account"},
		{"ID before access", "", jwt("", "id@example.com", "id-account"), accessToken, "id@example.com", "id-account"},
		{"missing ID email", "", jwt("", "", "id-account"), accessToken, "access@example.com", "id-account"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := map[string]any{"access_token": tc.accessToken, "id_token": tc.idToken, "email": tc.email}
			if tc.email != "" {
				value["chatgpt_account_id"] = "json-account"
			}
			item, err := normalizeCodexImportEntry(codexImportEntry{Index: 1, Value: value})
			require.NoError(t, err)
			require.Equal(t, tc.wantEmail, item.Email)
			require.Equal(t, tc.wantEmail, item.Credentials["email"])
			require.Equal(t, tc.wantAccount, item.AccountID)
			require.NotNil(t, item.TokenExpiresAt)
		})
	}
}

func TestCodexImportMalformedProfilePreservesTokenValidation(t *testing.T) {
	for _, profile := range []any{"invalid-profile", map[string]any{"email": 123}} {
		for _, expired := range []bool{false, true} {
			expiresAt := time.Now().Add(time.Hour)
			if expired {
				expiresAt = time.Now().Add(-time.Hour)
			}
			token := buildCodexImportTestJWT(t, expiresAt, map[string]any{
				"email": "top@example.com", "https://api.openai.com/profile": profile,
				"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "local-account"},
			})
			item, err := normalizeCodexImportEntry(codexImportEntry{Index: 1, Value: token})
			if expired {
				require.ErrorContains(t, err, "已过期")
			} else {
				require.NoError(t, err)
				require.Equal(t, "top@example.com", item.Email)
				require.Equal(t, "local-account", item.AccountID)
			}
		}
	}
}

type codexImportProxyRepo struct {
	service.ProxyRepository
	proxy *service.Proxy
	err   error
}

func (r *codexImportProxyRepo) GetByID(_ context.Context, id int64) (*service.Proxy, error) {
	if r.proxy != nil && r.proxy.ID != id {
		return nil, errors.New("unexpected fixture proxy")
	}
	return r.proxy, r.err
}

func TestImportCodexSessionsPlatformAccountLookup(t *testing.T) {
	const defaultBody = `{"accounts":{"default":{"account":{"account_id":"default-account"}},"paid":{"account":{"account_id":"paid-account","plan_type":"pro"}}}}`
	const planBody = `{"accounts":{"default":{"account":{"account_id":"default-account","plan_type":"plus"}},"paid":{"account":{"account_id":"paid-account","plan_type":"pro"}}}}`
	for _, tc := range []struct {
		name, body, failure, wantID, existing, wantPlan, clientID, accountID string
		opaque, explicitPlan                                                 bool
		credentialPlan, jwtPlan, existingPlan                                string
	}{
		{name: "default", body: defaultBody, wantID: "default-account"},
		{name: "default updates existing", body: defaultBody, wantID: "default-account", existing: "refresh"},
		{name: "existing account proxy", body: planBody, wantID: "default-account", wantPlan: "plus", existing: "access"},
		{name: "directed account proxy", body: planBody, wantID: "default-account", wantPlan: "plus", existing: "directed"},
		{name: "unique", body: `{"accounts":{"alias":{"account":{"account_id":"unique-account"}}}}`, wantID: "unique-account"},
		{name: "ambiguous", body: `{"accounts":{"one":{"account":{"account_id":"one"}},"two":{"account":{"account_id":"two"}}}}`},
		{name: "missing explicit ID", body: `{"accounts":{"default":{"account":{"id":"database-id"}}}}`},
		{name: "unauthorized", body: `{}`, failure: "unauthorized"},
		{name: "invalid JSON", body: `{"accounts":`},
		{name: "network failure", failure: "network"},
		{name: "factory failure", failure: "factory"},
		{name: "JWT without plan", body: planBody, wantID: "default-account", wantPlan: "plus"},
		{name: "opaque Platform", body: planBody, wantID: "default-account", wantPlan: "plus", opaque: true},
		{name: "opaque ChatGPT", body: planBody, wantPlan: "plus", clientID: openai.ChatGPTWebOAuthClientID, opaque: true},
		{name: "known ID matches alias", body: planBody, wantID: "paid-account", wantPlan: "pro", accountID: "paid-account", clientID: openai.ChatGPTWebOAuthClientID},
		{name: "known ID absent", body: planBody, wantID: "other-account", accountID: "other-account"},
		{name: "known ID without plan", body: defaultBody, wantID: "default-account", accountID: "default-account"},
		{name: "explicit plan with missing ID", body: planBody, wantID: "default-account", explicitPlan: true},
		{name: "JWT plan with missing ID", body: planBody, wantID: "default-account", jwtPlan: "business"},
		{name: "credential plan override", body: planBody, wantID: "default-account", wantPlan: "team", credentialPlan: "team"},
		{name: "credential plan override updates existing", body: planBody, wantID: "default-account", wantPlan: "team", existing: "access", credentialPlan: "team"},
		{name: "existing plan override", body: planBody, wantID: "default-account", wantPlan: "business", existing: "access", existingPlan: "business"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clientID := tc.clientID
			if clientID == "" {
				clientID = openai.WebOAuthClientID
			}
			token := buildCodexImportTestJWT(t, time.Now().Add(time.Hour), map[string]any{
				"client_id":                      clientID,
				"https://api.openai.com/profile": map[string]any{"email": "platform@example.com"},
				"https://api.openai.com/auth": map[string]any{
					"chatgpt_account_id": tc.accountID,
					"chatgpt_plan_type":  tc.jwtPlan,
				},
			})
			if tc.opaque {
				token = "fixture-opaque-access-token"
			}
			proxy := &service.Proxy{ID: 17, Protocol: service.ProxyProtocolHTTP, Host: "127.0.0.1", Port: 18080}
			oauth := service.NewOpenAIOAuthService(&codexImportProxyRepo{proxy: proxy}, nil)
			defer oauth.Stop()
			factories, requests := 0, 0
			oauth.SetPrivacyClientFactory(func(proxyURL string) (*req.Client, error) {
				factories++
				require.Equal(t, proxy.URL(), proxyURL)
				if tc.failure == "factory" {
					return nil, errors.New("fixture client unavailable")
				}
				client := req.C().SetTimeout(time.Second)
				client.GetTransport().WrapRoundTripFunc(func(http.RoundTripper) req.HttpRoundTripFunc {
					return func(r *http.Request) (*http.Response, error) {
						requests++
						require.Equal(t, http.MethodGet, r.Method)
						require.Equal(t, "https://chatgpt.com/backend-api/accounts/check/v4-2023-04-27", r.URL.String())
						if r.Header.Get("Authorization") != "Bearer "+token {
							t.Error("account lookup authorization mismatch")
						}
						if tc.failure == "network" {
							return nil, errors.New("fixture network unavailable")
						}
						status := http.StatusOK
						if tc.failure == "unauthorized" {
							status = http.StatusUnauthorized
						}
						return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(tc.body)), Request: r}, nil
					}
				})
				return client, nil
			})
			svc := newCodexImportMemoryAdminService(nil)
			var value any = token
			request := CodexSessionImportRequest{Type: service.AccountTypeWeb, ProxyID: &proxy.ID}
			if tc.opaque {
				request.ClientID = clientID
				expiresAt := time.Now().Add(time.Hour).Unix()
				request.ExpiresAt = &expiresAt
				value = map[string]any{"access_token": token, "email": "platform@example.com"}
			}
			if tc.explicitPlan {
				value = map[string]any{"access_token": token, "plan_type": "team"}
			}
			if tc.credentialPlan != "" {
				request.CredentialExtras = map[string]any{"chatgpt_plan_type": tc.credentialPlan}
			}
			if tc.existing != "" {
				svc.accounts = []service.Account{{ID: 42, Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb, ProxyID: &proxy.ID, Credentials: map[string]any{"chatgpt_account_id": tc.wantID}}}
				if tc.existingPlan != "" {
					svc.accounts[0].Credentials["chatgpt_plan_type"] = tc.existingPlan
				}
				if tc.existing == "refresh" {
					value = map[string]any{"access_token": token, "refresh_token": "fixture-refresh"}
				} else {
					svc.accounts[0].Credentials["access_token"] = token
					request.ProxyID = nil
					if tc.existing == "directed" {
						request.AccountID = &svc.accounts[0].ID
					}
				}
			}
			handler := NewAccountHandler(svc, nil, oauth, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			result, err := handler.importCodexSessions(context.Background(), request, []codexImportEntry{{Index: 1, Value: value}})
			require.NoError(t, err)
			require.Zero(t, result.Failed)
			var credentials map[string]any
			if tc.existing != "" {
				require.Equal(t, 1, result.Updated)
				require.Zero(t, result.Created)
				require.Len(t, svc.updatedAccounts, 1)
				credentials = svc.updatedAccounts[0].input.Credentials
				require.Equal(t, tc.wantID, credentials["chatgpt_account_id"])
				require.Equal(t, tc.wantPlan, codexCredentialString(svc.accounts[0].Credentials, "chatgpt_plan_type"))
			} else {
				require.Equal(t, 1, result.Created)
				require.Len(t, svc.createdAccounts, 1)
				created := svc.createdAccounts[0]
				credentials = created.Credentials
				require.Equal(t, tc.wantID, codexCredentialString(credentials, "chatgpt_account_id"))
				require.Equal(t, "platform@example.com", credentials["email"])
				require.NotNil(t, created.ProxyID)
				require.Equal(t, proxy.ID, *created.ProxyID)
				require.NotContains(t, created.Extra, "privacy_mode")
			}
			if tc.wantPlan == "" {
				require.NotContains(t, credentials, "chatgpt_plan_type")
			} else {
				require.Equal(t, tc.wantPlan, credentials["chatgpt_plan_type"])
			}
			wantLegacyPlan := tc.jwtPlan
			if tc.explicitPlan {
				wantLegacyPlan = "team"
			}
			if wantLegacyPlan == "" {
				require.NotContains(t, credentials, "plan_type")
			} else {
				require.Equal(t, wantLegacyPlan, credentials["plan_type"])
			}
			require.Equal(t, 1, factories)
			wantRequests := 1
			if tc.failure == "factory" {
				wantRequests = 0
			}
			require.Equal(t, wantRequests, requests)
		})
	}
}

func TestImportCodexSessionsPlatformLookupBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, accountType, clientID, identitySource, proxyFailure string
	}{
		{"explicit JSON ID", service.AccountTypeWeb, openai.WebOAuthClientID, "json", ""},
		{"ID token ID", service.AccountTypeWeb, openai.WebOAuthClientID, "id_token", ""},
		{"access token ID", service.AccountTypeWeb, openai.WebOAuthClientID, "access_token", ""},
		{"Excel", service.AccountTypeWeb, openai.ExcelWebOAuthClientID, "", ""},
		{"ChatGPT", service.AccountTypeWeb, openai.ChatGPTWebOAuthClientID, "", ""},
		{"OAuth", service.AccountTypeOAuth, openai.WebOAuthClientID, "", ""},
		{"missing proxy repository", service.AccountTypeWeb, openai.WebOAuthClientID, "", "repository"},
		{"missing proxy", service.AccountTypeWeb, openai.WebOAuthClientID, "", "missing"},
		{"proxy lookup error", service.AccountTypeWeb, openai.WebOAuthClientID, "", "error"},
		{"pool resolver unavailable", service.AccountTypeWeb, openai.WebOAuthClientID, "", "pool"},
		{"missing client factory", service.AccountTypeWeb, openai.WebOAuthClientID, "", "factory"},
		{"missing OAuth service", service.AccountTypeWeb, openai.WebOAuthClientID, "", "service"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := map[string]any{"client_id": tc.clientID}
			if tc.identitySource == "access_token" {
				claims["https://api.openai.com/auth"] = map[string]any{"chatgpt_account_id": "local-account"}
			}
			value := map[string]any{"access_token": buildCodexImportTestJWT(t, time.Now().Add(time.Hour), claims)}
			switch tc.identitySource {
			case "json":
				value["chatgpt_account_id"] = "local-account"
			case "id_token":
				value["id_token"] = buildCodexImportTestJWT(t, time.Now().Add(time.Hour), map[string]any{"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "local-account"}})
			}
			if tc.identitySource != "" || tc.clientID == openai.ChatGPTWebOAuthClientID {
				value["plan_type"] = "team"
			}
			var repo service.ProxyRepository = &codexImportProxyRepo{}
			switch tc.proxyFailure {
			case "repository":
				repo = nil
			case "error":
				repo = &codexImportProxyRepo{err: errors.New("fixture proxy unavailable")}
			case "pool":
				repo = &codexImportProxyRepo{proxy: &service.Proxy{ID: 17, Protocol: service.ProxyProtocolPool}}
			}
			oauth := service.NewOpenAIOAuthService(repo, nil)
			defer oauth.Stop()
			if tc.proxyFailure != "factory" {
				oauth.SetPrivacyClientFactory(func(string) (*req.Client, error) {
					t.Error("account lookup must not create an HTTP client")
					return nil, errors.New("unexpected lookup")
				})
			}
			if tc.proxyFailure == "service" {
				oauth = nil
			}
			svc := newCodexImportMemoryAdminService(nil)
			handler := NewAccountHandler(svc, nil, oauth, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			request := CodexSessionImportRequest{Type: tc.accountType}
			if tc.proxyFailure != "" {
				proxyID := int64(17)
				request.ProxyID = &proxyID
				if tc.proxyFailure == "pool" {
					request.ProxyPoolConfig = &service.AccountProxyPoolConfig{Count: 2, Concurrency: 1}
				}
			}
			result, err := handler.importCodexSessions(context.Background(), request, []codexImportEntry{{Index: 1, Value: value}})
			require.NoError(t, err)
			require.Equal(t, 1, result.Created)
			require.Zero(t, result.Failed)
			wantID := ""
			if tc.identitySource != "" {
				wantID = "local-account"
			}
			require.Equal(t, wantID, codexCredentialString(svc.createdAccounts[0].Credentials, "chatgpt_account_id"))
		})
	}
}

func TestImportCodexSessionsWebEmailUpdate(t *testing.T) {
	for _, directed := range []bool{false, true} {
		for _, email := range []string{"", "new@example.com"} {
			t.Run(fmt.Sprintf("directed=%t/email=%s", directed, email), func(t *testing.T) {
				svc := newCodexImportMemoryAdminService([]service.Account{{
					ID: 42, Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb,
					Credentials: map[string]any{"email": "existing@example.com", "chatgpt_account_id": "local-account", "chatgpt_user_id": "local-user", "client_id": openai.WebOAuthClientID},
				}})
				handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
				request := CodexSessionImportRequest{Type: service.AccountTypeWeb}
				if directed {
					request.AccountID = &svc.accounts[0].ID
				}
				value := map[string]any{"access_token": buildCodexImportTestJWT(t, time.Now().Add(time.Hour), map[string]any{
					"client_id": openai.WebOAuthClientID, "sub": "local-user",
					"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "local-account"},
				}), "email": email}
				svc.accounts[0].Credentials["access_token"] = value["access_token"]
				result, err := handler.importCodexSessions(context.Background(), request, []codexImportEntry{{Index: 1, Value: value}})
				require.NoError(t, err)
				require.Equal(t, 1, result.Updated)
				require.Zero(t, result.Failed)
				wantEmail := email
				if email == "" {
					wantEmail = "existing@example.com"
				}
				require.Equal(t, wantEmail, svc.accounts[0].Credentials["email"])
			})
		}
	}
}

func TestCodexImportWebClientResolution(t *testing.T) {
	jwt := func(claims map[string]any) string {
		return buildCodexImportTestJWT(t, time.Now().Add(time.Hour), claims)
	}
	excelAT := jwt(map[string]any{"client_id": openai.ExcelWebOAuthClientID})
	plainAT := jwt(map[string]any{})
	cases := []struct {
		name    string
		value   any
		manual  string
		want    string
		warning bool
	}{
		{"AT only Excel", excelAT, "", openai.ExcelWebOAuthClientID, false},
		{"AT wins unknown resource audience", map[string]any{"access_token": excelAT, "id_token": jwt(map[string]any{"aud": "resource"})}, "", openai.ExcelWebOAuthClientID, false},
		{"ID string fallback", map[string]any{"access_token": plainAT, "id_token": jwt(map[string]any{"aud": openai.WebOAuthClientID})}, "", openai.WebOAuthClientID, false},
		{"ID array unique client", map[string]any{"tokens": map[string]any{"access_token": plainAT, "id_token": jwt(map[string]any{"aud": []any{"resource", openai.ChatGPTWebOAuthClientID, openai.ChatGPTWebOAuthClientID}})}}, "", openai.ChatGPTWebOAuthClientID, false},
		{"metadata top level", map[string]any{"access_token": plainAT, "client_id": openai.WebOAuthClientID}, "", openai.WebOAuthClientID, false},
		{"metadata tokens", map[string]any{"tokens": map[string]any{"access_token": plainAT, "client_id": openai.ExcelWebOAuthClientID}}, "", openai.ExcelWebOAuthClientID, false},
		{"all sources agree", map[string]any{"client_id": openai.ExcelWebOAuthClientID, "tokens": map[string]any{"access_token": excelAT, "refresh_token": "synthetic-refresh", "client_id": openai.ExcelWebOAuthClientID, "id_token": jwt(map[string]any{"aud": openai.ExcelWebOAuthClientID})}}, "", openai.ExcelWebOAuthClientID, false},
		{"manual mismatch", excelAT, openai.WebOAuthClientID, "", false},
		{"manual matches", excelAT, openai.ExcelWebOAuthClientID, openai.ExcelWebOAuthClientID, false},
		{"known AT ID conflict", map[string]any{"access_token": excelAT, "id_token": jwt(map[string]any{"aud": openai.WebOAuthClientID})}, "", "", false},
		{"known metadata conflict", map[string]any{"access_token": excelAT, "client_id": openai.WebOAuthClientID}, "", "", false},
		{"metadata sources conflict", map[string]any{"access_token": plainAT, "client_id": openai.WebOAuthClientID, "tokens": map[string]any{"client_id": openai.ExcelWebOAuthClientID}}, "", "", false},
		{"ambiguous audience", map[string]any{"access_token": plainAT, "id_token": jwt(map[string]any{"aud": []string{openai.WebOAuthClientID, openai.ExcelWebOAuthClientID}})}, "", "", false},
		{"unknown AT", jwt(map[string]any{"client_id": "unknown-sensitive-client"}), "", "", false},
		{"missing", plainAT, "", "", false},
		{"damaged", "damaged.synthetic.jwt", "", "", false},
		{"invalid aud type", map[string]any{"access_token": plainAT, "id_token": jwt(map[string]any{"aud": 123})}, "", "", false},
		{"invalid client type", jwt(map[string]any{"client_id": map[string]any{"x": "y"}}), "", "", false},
		{"unknown manual", plainAT, "not-supported", "", false},
		{"manual missing", plainAT, openai.WebOAuthClientID, openai.WebOAuthClientID, true},
		{"manual damaged", "damaged.synthetic.jwt", openai.ExcelWebOAuthClientID, openai.ExcelWebOAuthClientID, true},
		{"manual unknown", jwt(map[string]any{"client_id": "unknown-sensitive-client"}), openai.ChatGPTWebOAuthClientID, "", false},
		{"manual conflict", map[string]any{"access_token": excelAT, "client_id": openai.WebOAuthClientID}, openai.WebOAuthClientID, "", false},
		{"manual ambiguous", map[string]any{"access_token": plainAT, "id_token": jwt(map[string]any{"aud": []string{openai.WebOAuthClientID, openai.ExcelWebOAuthClientID}})}, openai.ExcelWebOAuthClientID, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item, err := normalizeCodexImportEntryForAccountType(codexImportEntry{Index: 1, Value: tc.value}, service.AccountTypeWeb, tc.manual)
			if tc.want == "" {
				if err == nil || !strings.Contains(err.Error(), "手动选择") || strings.Contains(err.Error(), "unknown-sensitive-client") {
					t.Fatalf("expected safe manual selection error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			credentials := buildCodexImportCredentials(item, service.AccountTypeWeb, nil)
			if credentials["client_id"] != tc.want {
				t.Fatalf("client = %v, want %s", credentials["client_id"], tc.want)
			}
			credential, err := service.OpenAIWebSessionCredentialFromAccount(&service.Account{Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb, Credentials: credentials})
			if err != nil || credential.ClientID != tc.want {
				t.Fatalf("session client mismatch: %+v, %v", credential, err)
			}
			warned := strings.Contains(strings.Join(item.WarningTexts, "\n"), "已使用手动选择")
			if warned != tc.warning {
				t.Fatalf("manual warning = %v, want %v", warned, tc.warning)
			}
		})
	}
}

func TestCodexImportWebClientValidationAndOAuthRegression(t *testing.T) {
	for _, value := range []any{
		map[string]any{"refresh_token": "synthetic-refresh"},
		map[string]any{"access_token": buildCodexImportTestJWT(t, time.Now().Add(-time.Hour), nil)},
	} {
		if _, err := normalizeCodexImportEntryForAccountType(codexImportEntry{Value: value}, service.AccountTypeWeb, openai.ExcelWebOAuthClientID); err == nil {
			t.Fatal("manual client must not bypass required access token or expiry validation")
		}
	}
	item, err := normalizeCodexImportEntryForAccountType(codexImportEntry{Value: map[string]any{"access_token": "synthetic-opaque-token", "refresh_token": "synthetic-refresh"}}, service.AccountTypeOAuth, openai.ExcelWebOAuthClientID)
	if err != nil || item.Credentials["client_id"] != openai.ClientID {
		t.Fatalf("OAuth default changed: %+v, %v", item, err)
	}
}

func TestCodexImportWebClientMixedBatch(t *testing.T) {
	for _, manual := range []string{"", openai.ExcelWebOAuthClientID, openai.WebOAuthClientID} {
		t.Run("manual="+manual, func(t *testing.T) {
			at := buildCodexImportTestJWT(t, time.Now().Add(time.Hour), map[string]any{"client_id": openai.ExcelWebOAuthClientID, "sub": "synthetic-excel"})
			content, err := json.Marshal([]any{map[string]any{"tokens": map[string]any{"access_token": at, "refresh_token": "synthetic-refresh"}}, map[string]any{"access_token": "synthetic-unknown-token", "expires_at": time.Now().Add(time.Hour).Unix()}})
			if err != nil {
				t.Fatal(err)
			}
			req := CodexSessionImportRequest{Content: string(content), Type: service.AccountTypeWeb, ClientID: manual}
			entries, err := parseCodexSessionImportEntries(req)
			if err != nil {
				t.Fatal(err)
			}
			svc := newStubAdminService()
			svc.accounts = nil
			handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			result, err := handler.importCodexSessions(context.Background(), req, entries)
			if err != nil {
				t.Fatal(err)
			}
			wantCreated, wantFailed := 1, 1
			if manual == openai.ExcelWebOAuthClientID {
				wantCreated, wantFailed = 2, 0
			}
			if result.Created != wantCreated || result.Failed != wantFailed {
				t.Fatalf("unexpected result: %+v", result)
			}
			if manual == openai.WebOAuthClientID {
				if len(result.Errors) != 1 || result.Errors[0].Index != 1 || !strings.Contains(result.Errors[0].Message, "不一致") {
					t.Fatalf("expected first item client mismatch: %+v", result)
				}
				if svc.createdAccounts[0].Credentials["client_id"] != manual {
					t.Fatal("missing-client fallback not persisted")
				}
				return
			}
			if svc.createdAccounts[0].Credentials["client_id"] != openai.ExcelWebOAuthClientID {
				t.Fatal("automatic Excel client not persisted")
			}
			if manual == "" {
				if len(result.Errors) != 1 || result.Errors[0].Index != 2 {
					t.Fatalf("bad per-item errors: %+v", result.Errors)
				}
			} else {
				if svc.createdAccounts[1].Credentials["client_id"] != manual {
					t.Fatal("manual client not persisted")
				}
				found := false
				for _, warning := range result.Warnings {
					if warning.Index == 2 && strings.Contains(warning.Message, "已使用手动选择") {
						found = true
					}
				}
				if !found {
					t.Fatal("manual confirmation warning missing")
				}
			}
		})
	}
}

func TestParseCodexSessionImportEntriesSupportsRawTokenJSONAndArray(t *testing.T) {
	token1 := "raw-access-token-1"
	token2 := buildCodexImportTestJWT(t, time.Now().Add(time.Hour), map[string]any{
		"email": "json@example.com",
	})
	token3 := "raw-access-token-3"

	req := CodexSessionImportRequest{
		Content: fmt.Sprintf("%s\n{\"accessToken\":%q}\n[%q]", token1, token2, token3),
	}

	entries, err := parseCodexSessionImportEntries(req)
	if err != nil {
		t.Fatalf("parseCodexSessionImportEntries error = %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("len(entries) = %d, want 3", len(entries))
	}

	first, err := normalizeCodexImportEntry(entries[0])
	if err != nil {
		t.Fatalf("normalize raw token error = %v", err)
	}
	if first.Credentials["access_token"] != token1 {
		t.Fatalf("raw token access_token = %v, want %s", first.Credentials["access_token"], token1)
	}

	second, err := normalizeCodexImportEntry(entries[1])
	if err != nil {
		t.Fatalf("normalize json token error = %v", err)
	}
	if second.Email != "json@example.com" {
		t.Fatalf("email = %q, want json@example.com", second.Email)
	}

	third, err := normalizeCodexImportEntry(entries[2])
	if err != nil {
		t.Fatalf("normalize array token error = %v", err)
	}
	if third.Credentials["access_token"] != token3 {
		t.Fatalf("array token access_token = %v, want %s", third.Credentials["access_token"], token3)
	}
}

func TestParseCodexSessionImportEntriesFallsBackToLineModeForMixedJSONAndToken(t *testing.T) {
	req := CodexSessionImportRequest{
		Content: "{\"accessToken\":\"json-line-token\"}\nraw-line-token",
	}

	entries, err := parseCodexSessionImportEntries(req)
	if err != nil {
		t.Fatalf("parseCodexSessionImportEntries error = %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("len(entries) = %d, want 2", len(entries))
	}

	first, err := normalizeCodexImportEntry(entries[0])
	if err != nil {
		t.Fatalf("normalize json line error = %v", err)
	}
	if first.Credentials["access_token"] != "json-line-token" {
		t.Fatalf("json line access_token = %v, want json-line-token", first.Credentials["access_token"])
	}

	second, err := normalizeCodexImportEntry(entries[1])
	if err != nil {
		t.Fatalf("normalize raw line error = %v", err)
	}
	if second.Credentials["access_token"] != "raw-line-token" {
		t.Fatalf("raw line access_token = %v, want raw-line-token", second.Credentials["access_token"])
	}
}

func TestNormalizeCodexSessionJSONExtractsCredentialsAndIgnoresSessionToken(t *testing.T) {
	accessToken := buildCodexImportTestJWT(t, time.Now().Add(time.Hour), map[string]any{
		"email": "claim@example.com",
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": "acct-from-claim",
			"chatgpt_user_id":    "user-from-claim",
			"chatgpt_plan_type":  "plus",
			"poid":               "org-from-claim",
		},
	})
	raw := map[string]any{
		"user": map[string]any{
			"id":    "user-from-json",
			"name":  "Sup OO",
			"email": "json@example.com",
			"image": "https://example.com/avatar.png",
		},
		"account": map[string]any{
			"id":       "acct-from-json",
			"planType": "free",
		},
		"accessToken":  accessToken,
		"sessionToken": "secret-session-token",
		"expires":      "2026-08-05T13:40:42.836Z",
	}

	item, err := normalizeCodexImportEntry(codexImportEntry{Index: 1, Value: raw})
	if err != nil {
		t.Fatalf("normalizeCodexImportEntry error = %v", err)
	}
	if item.Credentials["access_token"] != accessToken {
		t.Fatalf("access_token not stored")
	}
	if item.Credentials["email"] != "json@example.com" {
		t.Fatalf("email = %v, want json@example.com", item.Credentials["email"])
	}
	if item.Credentials["chatgpt_account_id"] != "acct-from-json" {
		t.Fatalf("chatgpt_account_id = %v, want acct-from-json", item.Credentials["chatgpt_account_id"])
	}
	if item.Credentials["chatgpt_user_id"] != "user-from-json" {
		t.Fatalf("chatgpt_user_id = %v, want user-from-json", item.Credentials["chatgpt_user_id"])
	}
	if item.Credentials["plan_type"] != "free" {
		t.Fatalf("plan_type = %v, want free", item.Credentials["plan_type"])
	}
	if _, ok := item.Credentials["session_token"]; ok {
		t.Fatalf("session_token should not be written to credentials")
	}
	if item.Extra["session_token_present"] != true {
		t.Fatalf("session_token_present = %v, want true", item.Extra["session_token_present"])
	}
	if item.Extra["session_expires_at"] != "2026-08-05T13:40:42Z" {
		t.Fatalf("session_expires_at = %v", item.Extra["session_expires_at"])
	}
	if item.TokenExpiresAt == nil {
		t.Fatalf("TokenExpiresAt should be parsed from accessToken")
	}
}

func TestImportCodexSessionsCreatesWebAccount(t *testing.T) {
	expiresAt := time.Now().Add(time.Hour).UTC()
	accessToken := buildCodexImportTestJWT(t, expiresAt, map[string]any{
		"email":     "login-import@example.com",
		"client_id": openai.WebOAuthClientID,
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": "acct-import-login",
		},
	})
	entries, err := parseCodexSessionImportEntries(CodexSessionImportRequest{Content: accessToken, Type: service.AccountTypeWeb})
	if err != nil {
		t.Fatalf("parseCodexSessionImportEntries error = %v", err)
	}
	svc := newStubAdminService()
	svc.accounts = nil
	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	result, err := handler.importCodexSessions(context.Background(), CodexSessionImportRequest{Content: accessToken, Type: service.AccountTypeWeb}, entries)

	if err != nil {
		t.Fatalf("importCodexSessions error = %v", err)
	}
	if result.Created != 1 || result.Updated != 0 || result.Failed != 0 {
		t.Fatalf("result = %+v, want one created", result)
	}
	if svc.lastListAccounts.filters.AccountType != service.AccountTypeWeb {
		t.Fatalf("list account type filter = %q, want %q", svc.lastListAccounts.filters.AccountType, service.AccountTypeWeb)
	}
	if len(svc.createdAccounts) != 1 {
		t.Fatalf("createdAccounts len = %d, want 1", len(svc.createdAccounts))
	}
	created := svc.createdAccounts[0]
	if created.Type != service.AccountTypeWeb {
		t.Fatalf("created type = %q, want %q", created.Type, service.AccountTypeWeb)
	}
	if created.Platform != service.PlatformOpenAI {
		t.Fatalf("created platform = %q, want openai", created.Platform)
	}
	if created.AutoPauseOnExpired == nil || !*created.AutoPauseOnExpired {
		t.Fatalf("auto_pause_on_expired = %v, want true", created.AutoPauseOnExpired)
	}
	if created.ExpiresAt == nil || *created.ExpiresAt != expiresAt.Unix() {
		t.Fatalf("expires_at = %v, want %d", created.ExpiresAt, expiresAt.Unix())
	}
	if created.Credentials["login_method"] != service.OpenAILoginMethodCodexImport {
		t.Fatalf("login_method = %v", created.Credentials["login_method"])
	}
	if created.Credentials["access_token"] != accessToken {
		t.Fatalf("access_token not stored on login credentials")
	}
	if created.Credentials["chatgpt_account_id"] != "acct-import-login" {
		t.Fatalf("chatgpt_account_id = %v", created.Credentials["chatgpt_account_id"])
	}
	if created.Extra["import_source"] != "codex_session" {
		t.Fatalf("import_source = %v, want codex_session", created.Extra["import_source"])
	}
}

func TestImportCodexSessionsWithAccountIDUpdatesSpecifiedAccount(t *testing.T) {
	expiresAt := time.Now().Add(time.Hour).UTC()
	accessToken := buildCodexImportTestJWT(t, expiresAt, map[string]any{
		"email":     "reauth@example.com",
		"client_id": openai.ExcelWebOAuthClientID,
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": "acct-reauth",
		},
	})
	accountID := int64(42)
	req := CodexSessionImportRequest{
		AccountID: &accountID,
		Content:   accessToken,
		Type:      service.AccountTypeWeb,
		ClientID:  openai.ExcelWebOAuthClientID,
		CredentialExtras: map[string]any{
			"login_method": "overridden",
			"session":      map[string]any{"client_id": openai.WebOAuthClientID, "refresh_token": "injected-refresh"},
			"mailbox_id":   int64(99),
		},
	}
	entries, err := parseCodexSessionImportEntries(req)
	if err != nil {
		t.Fatalf("parseCodexSessionImportEntries error = %v", err)
	}
	svc := newStubAdminService()
	svc.getAccountResult = &service.Account{
		ID:       accountID,
		Name:     "existing-web",
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeWeb,
		Credentials: map[string]any{
			"refresh_token": "existing-refresh",
			"model_mapping": map[string]any{"alias": "gpt-5"},
		},
		Extra: map[string]any{"operator_note": "preserve"},
	}
	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	mismatched := req
	mismatched.ClientID = openai.WebOAuthClientID
	rejected, err := handler.importCodexSessions(context.Background(), mismatched, entries)
	if err != nil || rejected.Failed != 1 || len(svc.updatedAccounts) != 0 {
		t.Fatalf("mismatched reauthorization must not write credentials: %+v, %v", rejected, err)
	}

	result, err := handler.importCodexSessions(context.Background(), req, entries)

	if err != nil {
		t.Fatalf("importCodexSessions error = %v", err)
	}
	if result.Updated != 1 || result.Created != 0 || result.Failed != 0 {
		t.Fatalf("result = %+v, want one updated", result)
	}
	if len(svc.createdAccounts) != 0 {
		t.Fatalf("createdAccounts len = %d, want 0", len(svc.createdAccounts))
	}
	if len(svc.updatedAccountIDs) != 1 || svc.updatedAccountIDs[0] != accountID {
		t.Fatalf("updatedAccountIDs = %v, want [%d]", svc.updatedAccountIDs, accountID)
	}
	if svc.updateAccountAndClearErrorCalls != 1 {
		t.Fatalf("UpdateAccountAndClearError calls = %d, want 1 so credential update and error cleanup stay atomic", svc.updateAccountAndClearErrorCalls)
	}
	updated := svc.updatedAccounts[0]
	if updated.Credentials["access_token"] != accessToken {
		t.Fatalf("access_token not updated")
	}
	if updated.Credentials["login_method"] != service.OpenAILoginMethodCodexImport || updated.Credentials["mailbox_id"] != int64(0) {
		t.Fatalf("credential extras overwrote identity metadata: %v", updated.Credentials)
	}
	if updated.Credentials["client_id"] != openai.ExcelWebOAuthClientID {
		t.Fatalf("reauthorization client_id = %v", updated.Credentials["client_id"])
	}
	session, ok := updated.Credentials["session"].(map[string]any)
	if !ok || session["client_id"] != openai.ExcelWebOAuthClientID {
		t.Fatalf("reauthorization session client = %v", session)
	}
	if _, ok := updated.Credentials["refresh_token"]; ok {
		t.Fatalf("handler must pass a credential delta and let the locked service preserve refresh_token: %#v", updated.Credentials)
	}
	if _, ok := updated.Credentials["model_mapping"]; ok {
		t.Fatalf("handler must not copy stale model_mapping into the transaction: %#v", updated.Credentials)
	}
	if _, ok := updated.Extra["operator_note"]; ok {
		t.Fatalf("handler must pass an extra delta and let the locked service preserve operator_note: %#v", updated.Extra)
	}
	if updated.RequiredPlatform != service.PlatformOpenAI || len(updated.AllowedCurrentTypes) != 1 || updated.AllowedCurrentTypes[0] != service.AccountTypeWeb {
		t.Fatalf("transaction requirements = platform %q types %v", updated.RequiredPlatform, updated.AllowedCurrentTypes)
	}
	if updated.OpenAICredentialMode != service.OpenAICredentialModeSession {
		t.Fatalf("OpenAICredentialMode = %q, want session replacement", updated.OpenAICredentialMode)
	}
}

func TestImportCodexSessionsWithAccountIDUsesTargetAccountCredentialShape(t *testing.T) {
	accountID := int64(42)
	svc := newStubAdminService()
	svc.getAccountResult = &service.Account{
		ID:          accountID,
		Name:        "existing-oauth",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Credentials: map[string]any{"refresh_token": "existing-refresh"},
	}
	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	result, err := handler.importCodexSessions(context.Background(), CodexSessionImportRequest{
		AccountID: &accountID,
		Type:      service.AccountTypeWeb,
	}, []codexImportEntry{{Index: 1, Value: buildCodexAccessOnlyImportValue(t, "workspace", "user")}})

	if err != nil {
		t.Fatalf("importCodexSessions error = %v", err)
	}
	if result.Updated != 1 || len(svc.updatedAccounts) != 1 {
		t.Fatalf("result = %+v, updates = %d, want one update", result, len(svc.updatedAccounts))
	}
	if _, ok := svc.updatedAccounts[0].Credentials["login_method"]; ok {
		t.Fatalf("directed OAuth reauthorization must not use Web credential shape: %v", svc.updatedAccounts[0].Credentials)
	}
}

func TestIsOpenAICodexCredentialAccount(t *testing.T) {
	tests := []struct {
		name    string
		account *service.Account
		want    bool
	}{
		{name: "oauth", account: &service.Account{Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth}, want: true},
		{name: "web", account: &service.Account{Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb}, want: true},
		{name: "api key", account: &service.Account{Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}, want: false},
		{name: "wrong platform", account: &service.Account{Platform: service.PlatformGrok, Type: service.AccountTypeOAuth}, want: false},
		{name: "nil", account: nil, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isOpenAICodexCredentialAccount(tt.account); got != tt.want {
				t.Fatalf("isOpenAICodexCredentialAccount() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestImportCodexSessionsWithAccountIDRejectsOpenAIAPIKey(t *testing.T) {
	accountID := int64(42)
	svc := newStubAdminService()
	svc.getAccountResult = &service.Account{ID: accountID, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}
	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	result, err := handler.importCodexSessions(context.Background(), CodexSessionImportRequest{
		AccountID: &accountID,
		Type:      service.AccountTypeOAuth,
	}, []codexImportEntry{{Index: 1, Value: buildCodexAccessOnlyImportValue(t, "workspace", "user")}})

	if err == nil || !strings.Contains(err.Error(), "oauth or web") {
		t.Fatalf("error = %v, want incompatible account type error", err)
	}
	if result.Created != 0 || result.Updated != 0 || svc.updateAccountAndClearErrorCalls != 0 {
		t.Fatalf("result = %+v, atomic updates = %d, want no account changes", result, svc.updateAccountAndClearErrorCalls)
	}
}

func TestImportCodexSessionsWithAccountIDRejectsMultipleEntries(t *testing.T) {
	accountID := int64(42)
	handler := NewAccountHandler(newStubAdminService(), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	entries := []codexImportEntry{{Index: 1, Value: "token-1"}, {Index: 2, Value: "token-2"}}

	result, err := handler.importCodexSessions(context.Background(), CodexSessionImportRequest{
		AccountID: &accountID,
		Type:      service.AccountTypeWeb,
	}, entries)

	if err == nil || !strings.Contains(err.Error(), "exactly one import entry") {
		t.Fatalf("error = %v, want single-entry validation error", err)
	}
	if result.Total != 2 || result.Created != 0 || result.Updated != 0 {
		t.Fatalf("result = %+v, want no account changes", result)
	}
}

func TestBuildCodexImportCredentialsPreservesWebRefreshMetadata(t *testing.T) {
	item := &codexImportAccount{
		AccessToken:  "web-access-token",
		RefreshToken: "web-refresh-token",
		Credentials: map[string]any{
			"client_id": "web-client-id",
		},
	}

	credentials := buildCodexImportCredentials(item, service.AccountTypeWeb, nil)

	if credentials["access_token"] != "web-access-token" {
		t.Fatalf("access_token = %v, want web-access-token", credentials["access_token"])
	}
	if credentials["refresh_token"] != "web-refresh-token" {
		t.Fatalf("refresh_token = %v, want web-refresh-token", credentials["refresh_token"])
	}
	if credentials["client_id"] != "web-client-id" {
		t.Fatalf("client_id = %v, want web-client-id", credentials["client_id"])
	}
}

func TestMergeCodexImportCredentialsPreservesExistingRefreshFieldsWhenIncomingHasNoRefreshToken(t *testing.T) {
	existing := map[string]any{
		"access_token":       "old-access-token",
		"refresh_token":      "old-refresh-token",
		"client_id":          "old-client-id",
		"id_token":           "old-id-token",
		"model_mapping":      map[string]any{"from": "existing"},
		"chatgpt_account_id": "acct-old",
		"unrelated_existing": "keep",
	}
	incoming := map[string]any{
		"access_token":       "new-access-token",
		"expires_at":         "2026-08-05T13:40:42Z",
		"chatgpt_account_id": "acct-new",
	}
	item := &codexImportAccount{
		AccessToken: "new-access-token",
	}

	merged := mergeCodexImportCredentials(existing, incoming, item)

	if merged["access_token"] != "new-access-token" {
		t.Fatalf("access_token = %v, want new-access-token", merged["access_token"])
	}
	if merged["chatgpt_account_id"] != "acct-new" {
		t.Fatalf("chatgpt_account_id = %v, want acct-new", merged["chatgpt_account_id"])
	}
	if merged["refresh_token"] != "old-refresh-token" {
		t.Fatalf("refresh_token = %v, want old-refresh-token", merged["refresh_token"])
	}
	if merged["client_id"] != "old-client-id" {
		t.Fatalf("client_id = %v, want old-client-id", merged["client_id"])
	}
	if _, ok := merged["id_token"]; ok {
		t.Fatalf("id_token should be cleared")
	}
	if merged["unrelated_existing"] != "keep" {
		t.Fatalf("unrelated_existing = %v, want keep", merged["unrelated_existing"])
	}
	if _, ok := merged["model_mapping"]; !ok {
		t.Fatalf("model_mapping should be preserved")
	}
}

func TestMergeCodexImportCredentialsKeepsRefreshFieldsWhenIncomingHasRefreshToken(t *testing.T) {
	existing := map[string]any{
		"refresh_token": "old-refresh-token",
		"client_id":     "old-client-id",
		"id_token":      "old-id-token",
	}
	incoming := map[string]any{
		"access_token":  "new-access-token",
		"refresh_token": "new-refresh-token",
		"client_id":     "new-client-id",
		"id_token":      "new-id-token",
	}
	item := &codexImportAccount{
		AccessToken:  "new-access-token",
		RefreshToken: "new-refresh-token",
		IDToken:      "new-id-token",
	}

	merged := mergeCodexImportCredentials(existing, incoming, item)

	if merged["refresh_token"] != "new-refresh-token" {
		t.Fatalf("refresh_token = %v, want new-refresh-token", merged["refresh_token"])
	}
	if merged["client_id"] != "new-client-id" {
		t.Fatalf("client_id = %v, want new-client-id", merged["client_id"])
	}
	if merged["id_token"] != "new-id-token" {
		t.Fatalf("id_token = %v, want new-id-token", merged["id_token"])
	}
}

func TestNormalizeCodexImportRejectsExpiredAccessToken(t *testing.T) {
	expiredToken := buildCodexImportTestJWT(t, time.Now().Add(-time.Hour), map[string]any{})

	_, err := normalizeCodexImportEntry(codexImportEntry{Index: 1, Value: expiredToken})
	if err == nil {
		t.Fatal("normalizeCodexImportEntry error = nil, want expired token error")
	}
	if !strings.Contains(err.Error(), "已过期") {
		t.Fatalf("error = %v, want expired token message", err)
	}
}

func TestResolveCodexImportExpiryForNoRefreshTokenUsesTokenExpiry(t *testing.T) {
	tokenExpiresAt := time.Now().Add(time.Hour).UTC()
	item := &codexImportAccount{
		AccessToken:    "access-token",
		Credentials:    map[string]any{"access_token": "access-token"},
		TokenExpiresAt: &tokenExpiresAt,
		WarningTexts:   []string{},
	}
	disabled := false
	req := CodexSessionImportRequest{AutoPauseOnExpired: &disabled}

	accountExpiresAt, credentialExpiresAt, autoPause, warnings, err := resolveCodexImportExpiry(req, item)
	if err != nil {
		t.Fatalf("resolveCodexImportExpiry error = %v", err)
	}
	if accountExpiresAt == nil || *accountExpiresAt != tokenExpiresAt.Unix() {
		t.Fatalf("account expires_at = %v, want %d", accountExpiresAt, tokenExpiresAt.Unix())
	}
	if credentialExpiresAt == nil || credentialExpiresAt.Unix() != tokenExpiresAt.Unix() {
		t.Fatalf("credential expires_at = %v, want %s", credentialExpiresAt, tokenExpiresAt)
	}
	if autoPause == nil || !*autoPause {
		t.Fatalf("autoPause = %v, want true", autoPause)
	}
	if len(warnings) == 0 {
		t.Fatalf("warnings should not be empty")
	}
}

func TestResolveCodexImportExpiryForNoRefreshTokenRequiresExpiry(t *testing.T) {
	item := &codexImportAccount{
		AccessToken:  "opaque-access-token",
		Credentials:  map[string]any{"access_token": "opaque-access-token"},
		WarningTexts: []string{},
	}

	_, _, _, _, err := resolveCodexImportExpiry(CodexSessionImportRequest{}, item)
	if err == nil {
		t.Fatal("resolveCodexImportExpiry error = nil, want missing expiry error")
	}
	if !strings.Contains(err.Error(), "无法解析 accessToken 过期时间") {
		t.Fatalf("error = %v, want missing expiry message", err)
	}
}

func TestResolveCodexImportExpiryForNoRefreshTokenUsesEarlierRequestExpiry(t *testing.T) {
	tokenExpiresAt := time.Now().Add(2 * time.Hour).UTC()
	requestExpiresAt := time.Now().Add(time.Hour).UTC()
	item := &codexImportAccount{
		AccessToken:    "access-token",
		Credentials:    map[string]any{"access_token": "access-token"},
		TokenExpiresAt: &tokenExpiresAt,
		WarningTexts:   []string{},
	}
	reqUnix := requestExpiresAt.Unix()
	req := CodexSessionImportRequest{ExpiresAt: &reqUnix}

	accountExpiresAt, credentialExpiresAt, _, _, err := resolveCodexImportExpiry(req, item)
	if err != nil {
		t.Fatalf("resolveCodexImportExpiry error = %v", err)
	}
	if accountExpiresAt == nil || *accountExpiresAt != requestExpiresAt.Unix() {
		t.Fatalf("account expires_at = %v, want %d", accountExpiresAt, requestExpiresAt.Unix())
	}
	if credentialExpiresAt == nil || credentialExpiresAt.Unix() != requestExpiresAt.Unix() {
		t.Fatalf("credential expires_at = %v, want %s", credentialExpiresAt, requestExpiresAt)
	}
}

func TestCodexIdentityKeysPreferStrongIdentifiers(t *testing.T) {
	keys := buildCodexImportIdentityKeys("acct-1", "user-1", "same@example.com", "token", "refresh")
	if len(keys) == 0 || keys[0] != "account_user:6:acct-16:user-1" {
		t.Fatalf("workspace-scoped user key should have highest priority when refresh token exists: %v", keys)
	}
	if keys[len(keys)-1] != "account:acct-1" {
		t.Fatalf("shared account key should be the last fallback: %v", keys)
	}
	for _, key := range keys {
		if strings.HasPrefix(key, "email:") {
			t.Fatalf("strong identity should not include email fallback: %v", keys)
		}
	}

	keys = buildCodexImportIdentityKeys("", "", "same@example.com", "token", "refresh")
	hasEmail := false
	for _, key := range keys {
		if key == "email:same@example.com" {
			hasEmail = true
		}
	}
	if !hasEmail {
		t.Fatalf("weak identity should include email fallback: %v", keys)
	}

	keys = buildCodexImportIdentityKeys("acct-1", "user-1", "same@example.com", "token", "")
	if len(keys) != 1 || !strings.HasPrefix(keys[0], "access:") {
		t.Fatalf("accessToken-only identity should use only access fingerprint: %v", keys)
	}
}

func TestCodexAccountIndexDoesNotMatchDifferentUsersInSameChatGPTAccount(t *testing.T) {
	existing := service.Account{
		ID: 10,
		Credentials: map[string]any{
			"chatgpt_account_id": "team-1",
			"chatgpt_user_id":    "user-1",
			"access_token":       "token-1",
			"refresh_token":      "refresh-1",
		},
	}
	index := buildCodexAccountIndex([]service.Account{existing})

	keys := buildCodexImportIdentityKeys("team-1", "user-2", "", "token-2", "refresh-2")
	if got, _ := index.Find(keys, "user-2"); got != nil {
		t.Fatalf("Find matched account ID %d for a different chatgpt_user_id in the same team", got.ID)
	}

	keys = buildCodexImportIdentityKeys("team-1", "user-1", "", "token-2", "refresh-2")
	got, _ := index.Find(keys, "user-1")
	if got == nil || got.ID != existing.ID {
		t.Fatalf("Find by same chatgpt_user_id = %v, want account ID %d", got, existing.ID)
	}
}

func TestCodexAccountIndexFallsBackToAccountKeyWhenRefreshTokenExistsAndUserIDMissing(t *testing.T) {
	// 含 refresh_token 的常规导入沿用 a5638a4e 的兼容逻辑：存量账号缺少
	// chatgpt_user_id 时，携带 user id 的重新导入仍可命中并回填。
	legacy := service.Account{
		ID: 20,
		Credentials: map[string]any{
			"chatgpt_account_id": "team-1",
			"access_token":       "token-old",
			"refresh_token":      "refresh-old",
		},
	}
	index := buildCodexAccountIndex([]service.Account{legacy})

	keys := buildCodexImportIdentityKeys("team-1", "user-1", "", "token-new", "refresh-new")
	got, matchedKey := index.Find(keys, "user-1")
	if got == nil || got.ID != legacy.ID {
		t.Fatalf("Find legacy account without stored user id = %v, want account ID %d", got, legacy.ID)
	}
	if matchedKey != "account:team-1" {
		t.Fatalf("matched key = %q, want account:team-1", matchedKey)
	}

	// 反向：含 refresh_token 的导入条目无法解析出 user id 时，仍应通过
	// account 键命中已有账号，保持常规导入去重行为。
	full := service.Account{
		ID: 21,
		Credentials: map[string]any{
			"chatgpt_account_id": "team-2",
			"chatgpt_user_id":    "user-9",
			"access_token":       "token-old",
			"refresh_token":      "refresh-old",
		},
	}
	index = buildCodexAccountIndex([]service.Account{full})

	keys = buildCodexImportIdentityKeys("team-2", "", "", "token-opaque", "refresh-new")
	got, _ = index.Find(keys, "")
	if got == nil || got.ID != full.ID {
		t.Fatalf("Find by account key without entry user id = %v, want account ID %d", got, full.ID)
	}
}

func TestCodexAccountIndexAccessTokenOnlyUsesTokenFingerprint(t *testing.T) {
	existing := service.Account{
		ID: 22,
		Credentials: map[string]any{
			"chatgpt_account_id": "team-1",
			"chatgpt_user_id":    "user-1",
			"access_token":       "token-old",
		},
	}
	index := buildCodexAccountIndex([]service.Account{existing})

	keys := buildCodexImportIdentityKeys("team-1", "user-1", "", "token-new", "")
	if got, matchedKey := index.Find(keys, "user-1"); got != nil {
		t.Fatalf("accessToken-only import matched by %q despite different token: account ID %d", matchedKey, got.ID)
	}

	keys = buildCodexImportIdentityKeys("team-1", "user-1", "", "token-old", "")
	got, matchedKey := index.Find(keys, "user-1")
	if got == nil || got.ID != existing.ID {
		t.Fatalf("Find accessToken-only duplicate by fingerprint = %v, want account ID %d", got, existing.ID)
	}
	if !strings.HasPrefix(matchedKey, "access:") {
		t.Fatalf("matched key = %q, want access fingerprint", matchedKey)
	}
}

func TestCodexAccountIndexKeepsAllCandidatesForSharedAccountKey(t *testing.T) {
	legacy := service.Account{
		ID: 30,
		Credentials: map[string]any{
			"chatgpt_account_id": "team-1",
			"access_token":       "token-legacy",
			"refresh_token":      "refresh-legacy",
		},
	}
	member := service.Account{
		ID: 31,
		Credentials: map[string]any{
			"chatgpt_account_id": "team-1",
			"chatgpt_user_id":    "user-2",
			"access_token":       "token-member",
			"refresh_token":      "refresh-member",
		},
	}

	// 无论索引构建顺序如何，携带新 user id 的条目都应跳过 user-2 的账号，
	// 命中缺少 user id 的存量账号，而不是因单一候选被遮蔽而落空。
	for _, accounts := range [][]service.Account{
		{member, legacy},
		{legacy, member},
	} {
		index := buildCodexAccountIndex(accounts)

		keys := buildCodexImportIdentityKeys("team-1", "user-1", "", "token-new", "refresh-new")
		got, matchedKey := index.Find(keys, "user-1")
		if got == nil || got.ID != legacy.ID {
			t.Fatalf("Find with shared account key = %v, want legacy account ID %d", got, legacy.ID)
		}
		if matchedKey != "account:team-1" {
			t.Fatalf("matched key = %q, want account:team-1", matchedKey)
		}

		keys = buildCodexImportIdentityKeys("team-1", "user-2", "", "token-new", "refresh-new")
		got, matchedKey = index.Find(keys, "user-2")
		if got == nil || got.ID != member.ID {
			t.Fatalf("Find by user key = %v, want member account ID %d", got, member.ID)
		}
		if matchedKey != "account_user:6:team-16:user-2" {
			t.Fatalf("matched key = %q, want account_user:6:team-16:user-2", matchedKey)
		}
	}
}

func TestImportCodexSessionsSameUserDifferentWorkspacesCreatesSeparateAccounts(t *testing.T) {
	svc := newCodexImportMemoryAdminService(nil)
	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	req := CodexSessionImportRequest{SkipDefaultGroupBind: boolPtr(true)}
	entries := []codexImportEntry{
		{Index: 1, Value: buildCodexRefreshImportValue(t, "workspace-1", "shared-user", "refresh-1")},
		{Index: 2, Value: buildCodexRefreshImportValue(t, "workspace-2", "shared-user", "refresh-2")},
	}

	result, err := handler.importCodexSessions(context.Background(), req, entries)
	if err != nil {
		t.Fatalf("importCodexSessions error = %v", err)
	}
	if result.Created != 2 || result.Updated != 0 || result.Skipped != 0 || result.Failed != 0 {
		t.Fatalf("result = %+v, want two created accounts", result)
	}
	if len(svc.createdAccounts) != 2 {
		t.Fatalf("created accounts = %d, want 2", len(svc.createdAccounts))
	}
	if got := svc.createdAccounts[0].Credentials["chatgpt_account_id"]; got != "workspace-1" {
		t.Fatalf("first workspace = %v, want workspace-1", got)
	}
	if got := svc.createdAccounts[1].Credentials["chatgpt_account_id"]; got != "workspace-2" {
		t.Fatalf("second workspace = %v, want workspace-2", got)
	}
}

func TestCodexImportIdentityKeySeparatesDelimiterValues(t *testing.T) {
	left := buildCodexImportIdentityKeys("ab:c", "shared-user", "", "", "refresh")
	right := buildCodexImportIdentityKeys("ab", "c:shared-user", "", "", "refresh")
	if left[0] == right[0] {
		t.Fatalf("composite identity keys collided: %q", left[0])
	}
}

func TestImportCodexSessionsSameWorkspaceAccountUpdatesAndDifferentUserIsolated(t *testing.T) {
	svc := newCodexImportMemoryAdminService(nil)
	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	req := CodexSessionImportRequest{SkipDefaultGroupBind: boolPtr(true)}
	initialEntries := []codexImportEntry{
		{Index: 1, Value: buildCodexRefreshImportValue(t, "workspace-1", "user-1", "refresh-1")},
		{Index: 2, Value: buildCodexRefreshImportValue(t, "workspace-1", "user-2", "refresh-2")},
	}

	initialResult, err := handler.importCodexSessions(context.Background(), req, initialEntries)
	if err != nil {
		t.Fatalf("importCodexSessions error = %v", err)
	}
	if initialResult.Created != 2 || initialResult.Updated != 0 || initialResult.Skipped != 0 || initialResult.Failed != 0 {
		t.Fatalf("initial result = %+v, want two created accounts", initialResult)
	}

	updateResult, err := handler.importCodexSessions(context.Background(), req, []codexImportEntry{
		{Index: 3, Value: buildCodexRefreshImportValue(t, "workspace-1", "user-1", "refresh-3")},
	})
	if err != nil {
		t.Fatalf("importCodexSessions update error = %v", err)
	}
	if updateResult.Created != 0 || updateResult.Updated != 1 || updateResult.Skipped != 0 || updateResult.Failed != 0 {
		t.Fatalf("update result = %+v, want one updated account", updateResult)
	}
	if len(svc.createdAccounts) != 2 || len(svc.updatedAccounts) != 1 {
		t.Fatalf("created = %d, updated = %d, want 2 and 1", len(svc.createdAccounts), len(svc.updatedAccounts))
	}
	if svc.updatedAccounts[0].id != 100 {
		t.Fatalf("updated account ID = %d, want user-1 account ID 100", svc.updatedAccounts[0].id)
	}
	if got := svc.updatedAccounts[0].input.Credentials["chatgpt_user_id"]; got != "user-1" {
		t.Fatalf("updated user = %v, want user-1", got)
	}
}

func TestCodexAccountIndexUpsertReplacesSameAccount(t *testing.T) {
	legacy := service.Account{
		ID: 40,
		Credentials: map[string]any{
			"chatgpt_account_id": "team-1",
			"access_token":       "token-old",
		},
	}
	index := buildCodexAccountIndex([]service.Account{legacy})

	backfilled := service.Account{
		ID: 40,
		Credentials: map[string]any{
			"chatgpt_account_id": "team-1",
			"chatgpt_user_id":    "user-1",
			"access_token":       "token-new",
			"refresh_token":      "refresh-new",
		},
	}
	index.Add(backfilled)

	// 回填后同一账号在 account 键下应被原位替换而非残留旧副本：
	// 其他成员的条目不应再通过旧副本（无 user id）命中该账号。
	keys := buildCodexImportIdentityKeys("team-1", "user-2", "", "token-other", "refresh-other")
	if got, matchedKey := index.Find(keys, "user-2"); got != nil {
		t.Fatalf("stale candidate matched after upsert by %q: account ID %d", matchedKey, got.ID)
	}

	keys = buildCodexImportIdentityKeys("team-1", "user-1", "", "token-other", "refresh-other")
	got, _ := index.Find(keys, "user-1")
	if got == nil || got.ID != backfilled.ID {
		t.Fatalf("Find after upsert = %v, want account ID %d", got, backfilled.ID)
	}
	if uid := codexCredentialString(got.Credentials, "chatgpt_user_id"); uid != "user-1" {
		t.Fatalf("upsert did not replace credentials, chatgpt_user_id = %q", uid)
	}
}

func TestCodexAccountIndexUpdateRemovesAllPreviousKeys(t *testing.T) {
	legacy := service.Account{
		ID: 50,
		Credentials: map[string]any{
			"chatgpt_account_id": "team-old",
			"chatgpt_user_id":    "user-old",
			"email":              "old@example.com",
			"access_token":       "access-old",
			"agent_runtime_id":   "runtime-old",
		},
	}
	index := buildCodexAccountIndex([]service.Account{legacy})

	updated := service.Account{
		ID: 50,
		Credentials: map[string]any{
			"chatgpt_account_id": "team-new",
			"chatgpt_user_id":    "user-new",
			"email":              "new@example.com",
			"access_token":       "access-new",
			"agent_runtime_id":   "runtime-new",
		},
	}
	index.Add(updated)

	oldKeys := append(buildCodexStoredIdentityKeys("team-old", "user-old", "old@example.com", "access-old"), "agent:runtime-old")
	for _, key := range oldKeys {
		if got, matchedKey := index.Find([]string{key}, "user-old"); got != nil {
			t.Fatalf("stale account matched by %q: account ID %d", matchedKey, got.ID)
		}
	}

	newKeys := append(buildCodexStoredIdentityKeys("team-new", "user-new", "new@example.com", "access-new"), "agent:runtime-new")
	for _, key := range newKeys {
		got, matchedKey := index.Find([]string{key}, "user-new")
		if got == nil || got.ID != updated.ID {
			t.Fatalf("updated account not found by %q: account=%v matched=%q", key, got, matchedKey)
		}
	}
}

func TestCodexAccountIndexUpdatePreservesSharedKeyCandidateOrder(t *testing.T) {
	first := service.Account{
		ID: 60,
		Credentials: map[string]any{
			"chatgpt_account_id": "team-shared",
			"access_token":       "access-first-old",
		},
	}
	second := service.Account{
		ID: 61,
		Credentials: map[string]any{
			"chatgpt_account_id": "team-shared",
			"access_token":       "access-second",
		},
	}
	index := buildCodexAccountIndex([]service.Account{first, second})

	first.Credentials["access_token"] = "access-first-new"
	index.Add(first)

	got, matchedKey := index.Find([]string{"account:team-shared"}, "")
	if got == nil || got.ID != first.ID {
		t.Fatalf("shared key candidate order changed after update: account=%v matched=%q", got, matchedKey)
	}
}

func TestCodexIdentitySeenDistinguishesTeamMembers(t *testing.T) {
	seen := map[string]codexSeenIdentity{}
	member1 := buildCodexImportIdentityKeys("team-1", "user-1", "", "token-1", "refresh-1")
	markCodexIdentitySeen(seen, member1, 1, "user-1")

	member2 := buildCodexImportIdentityKeys("team-1", "user-2", "", "token-2", "refresh-2")
	if index, ok := firstSeenCodexIdentity(seen, member2, "user-2"); ok {
		t.Fatalf("different team member treated as duplicate of entry %d", index)
	}

	again := buildCodexImportIdentityKeys("team-1", "user-1", "", "token-3", "refresh-3")
	index, ok := firstSeenCodexIdentity(seen, again, "user-1")
	if !ok || index != 1 {
		t.Fatalf("same user re-entry dedup = (%d, %v), want (1, true)", index, ok)
	}

	// 无 user id 的条目不应因共享 account id 与已见团队成员互相去重；
	// 只有相同 access token 指纹才视为重复。
	opaque := buildCodexImportIdentityKeys("team-1", "", "", "token-4", "")
	index, ok = firstSeenCodexIdentity(seen, opaque, "")
	if ok {
		t.Fatalf("entry without user id dedup = (%d, %v), want no match", index, ok)
	}
}

func TestNormalizeCodexImportUsesJWTSubForAccessTokenOnlyIdentity(t *testing.T) {
	accessToken := buildCodexImportTestJWT(t, time.Now().Add(time.Hour), map[string]any{
		"sub": "user-from-access-token",
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": "workspace-1",
		},
	})

	item, err := normalizeCodexImportEntry(codexImportEntry{Index: 1, Value: accessToken})
	if err != nil {
		t.Fatalf("normalizeCodexImportEntry error = %v", err)
	}
	if item.UserID != "user-from-access-token" {
		t.Fatalf("UserID = %q, want JWT sub", item.UserID)
	}
	if len(item.IdentityKeys) != 1 || !strings.HasPrefix(item.IdentityKeys[0], "access:") {
		t.Fatalf("IdentityKeys = %v, want access fingerprint only for accessToken-only import", item.IdentityKeys)
	}
	if got := item.Credentials["chatgpt_user_id"]; got != "user-from-access-token" {
		t.Fatalf("credential chatgpt_user_id = %v, want JWT sub", got)
	}
}

func TestImportCodexSessionsAccessTokenOnlySameWorkspaceDifferentUsersCreatesTwoAccounts(t *testing.T) {
	svc := newCodexImportMemoryAdminService(nil)
	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	req := CodexSessionImportRequest{SkipDefaultGroupBind: boolPtr(true)}
	entries := []codexImportEntry{
		{Index: 1, Value: buildCodexAccessOnlyImportValue(t, "workspace-1", "user-1")},
		{Index: 2, Value: buildCodexAccessOnlyImportValue(t, "workspace-1", "user-2")},
	}

	result, err := handler.importCodexSessions(context.Background(), req, entries)
	if err != nil {
		t.Fatalf("importCodexSessions error = %v", err)
	}
	if result.Created != 2 || result.Updated != 0 || result.Skipped != 0 || result.Failed != 0 {
		t.Fatalf("result = %+v, want two created accounts", result)
	}
	if len(svc.createdAccounts) != 2 {
		t.Fatalf("created accounts = %d, want 2", len(svc.createdAccounts))
	}
	if svc.createdAccounts[0].Credentials["chatgpt_user_id"] == svc.createdAccounts[1].Credentials["chatgpt_user_id"] {
		t.Fatalf("created accounts share user id: %v", svc.createdAccounts)
	}
}

func TestImportCodexSessionsAccessTokenOnlySameWorkspaceAndUserDifferentTokensCreatesTwoAccounts(t *testing.T) {
	svc := newCodexImportMemoryAdminService(nil)
	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	req := CodexSessionImportRequest{SkipDefaultGroupBind: boolPtr(true)}
	entries := []codexImportEntry{
		{Index: 1, Value: map[string]any{
			"access_token": buildCodexImportTestJWT(t, time.Now().Add(time.Hour), map[string]any{
				"sub": "shared-user",
				"jti": "token-1",
				"https://api.openai.com/auth": map[string]any{
					"chatgpt_account_id": "workspace-1",
				},
			}),
		}},
		{Index: 2, Value: map[string]any{
			"access_token": buildCodexImportTestJWT(t, time.Now().Add(time.Hour), map[string]any{
				"sub": "shared-user",
				"jti": "token-2",
				"https://api.openai.com/auth": map[string]any{
					"chatgpt_account_id": "workspace-1",
				},
			}),
		}},
	}

	result, err := handler.importCodexSessions(context.Background(), req, entries)
	if err != nil {
		t.Fatalf("importCodexSessions error = %v", err)
	}
	if result.Created != 2 || result.Updated != 0 || result.Skipped != 0 || result.Failed != 0 {
		t.Fatalf("result = %+v, want two created accounts", result)
	}
	if len(svc.createdAccounts) != 2 {
		t.Fatalf("created accounts = %d, want 2", len(svc.createdAccounts))
	}
}

func TestImportCodexSessionsAccessTokenOnlySameUserUpdatesExisting(t *testing.T) {
	existingToken := buildCodexAccessToken(t, "workspace-1", "user-1", time.Now().Add(time.Hour))
	svc := newCodexImportMemoryAdminService([]service.Account{{
		ID:       10,
		Name:     "existing",
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Credentials: map[string]any{
			"chatgpt_account_id": "workspace-1",
			"chatgpt_user_id":    "user-1",
			"access_token":       existingToken,
		},
		Extra: map[string]any{"openai_long_context_billing_enabled": false},
	}})
	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	req := CodexSessionImportRequest{SkipDefaultGroupBind: boolPtr(true)}
	entries := []codexImportEntry{
		{Index: 1, Value: map[string]any{"access_token": existingToken}},
	}

	result, err := handler.importCodexSessions(context.Background(), req, entries)
	if err != nil {
		t.Fatalf("importCodexSessions error = %v", err)
	}
	if result.Created != 0 || result.Updated != 1 || result.Failed != 0 {
		t.Fatalf("result = %+v, want one updated account", result)
	}
	if len(svc.createdAccounts) != 0 {
		t.Fatalf("created accounts = %d, want 0", len(svc.createdAccounts))
	}
	if len(svc.updatedAccounts) != 1 || svc.updatedAccounts[0].id != 10 {
		t.Fatalf("updated accounts = %+v, want account 10", svc.updatedAccounts)
	}
	if got := svc.updatedAccounts[0].input.Extra["openai_long_context_billing_enabled"]; got != false {
		t.Fatalf("openai_long_context_billing_enabled = %v, want false", got)
	}
}

func TestImportCodexSessionsUpgradesAccessTokenOnlyAccountWithRefreshToken(t *testing.T) {
	oldToken := buildCodexAccessTokenWithJTI(t, "workspace-1", "user-1", "old-token", time.Now().Add(time.Hour))
	newToken := buildCodexAccessTokenWithJTI(t, "workspace-1", "user-1", "new-token", time.Now().Add(time.Hour))
	svc := newCodexImportMemoryAdminService([]service.Account{{
		ID:       12,
		Name:     "existing",
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Credentials: map[string]any{
			"chatgpt_account_id": "workspace-1",
			"chatgpt_user_id":    "user-1",
			"access_token":       oldToken,
		},
	}})
	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	req := CodexSessionImportRequest{SkipDefaultGroupBind: boolPtr(true)}
	entries := []codexImportEntry{
		{Index: 1, Value: map[string]any{
			"access_token":  newToken,
			"refresh_token": "refresh-new",
		}},
	}

	result, err := handler.importCodexSessions(context.Background(), req, entries)
	if err != nil {
		t.Fatalf("importCodexSessions error = %v", err)
	}
	if result.Created != 0 || result.Updated != 1 || result.Failed != 0 {
		t.Fatalf("result = %+v, want one updated account", result)
	}
	if len(svc.updatedAccounts) != 1 || svc.updatedAccounts[0].id != 12 {
		t.Fatalf("updated accounts = %+v, want account 12", svc.updatedAccounts)
	}
	if got := svc.updatedAccounts[0].input.Credentials["refresh_token"]; got != "refresh-new" {
		t.Fatalf("updated refresh_token = %v, want refresh-new", got)
	}
}

func TestImportCodexSessionsAccessTokenOnlyPreservesExistingRefreshToken(t *testing.T) {
	existingToken := buildCodexAccessToken(t, "workspace-1", "user-1", time.Now().Add(time.Hour))
	svc := newCodexImportMemoryAdminService([]service.Account{{
		ID:       13,
		Name:     "existing",
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Credentials: map[string]any{
			"chatgpt_account_id": "workspace-1",
			"chatgpt_user_id":    "user-1",
			"access_token":       existingToken,
			"refresh_token":      "refresh-old",
			"client_id":          "client-old",
		},
	}})
	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	req := CodexSessionImportRequest{SkipDefaultGroupBind: boolPtr(true)}
	entries := []codexImportEntry{
		{Index: 1, Value: map[string]any{"access_token": existingToken}},
	}

	result, err := handler.importCodexSessions(context.Background(), req, entries)
	if err != nil {
		t.Fatalf("importCodexSessions error = %v", err)
	}
	if result.Created != 0 || result.Updated != 1 || result.Failed != 0 {
		t.Fatalf("result = %+v, want one updated account", result)
	}
	update := svc.updatedAccounts[0].input
	if got := update.Credentials["refresh_token"]; got != "refresh-old" {
		t.Fatalf("refresh_token = %v, want refresh-old", got)
	}
	if got := update.Credentials["client_id"]; got != "client-old" {
		t.Fatalf("client_id = %v, want client-old", got)
	}
	if update.ExpiresAt != nil {
		t.Fatalf("ExpiresAt = %v, want nil to preserve OAuth account expiry", *update.ExpiresAt)
	}
	if update.AutoPauseOnExpired != nil {
		t.Fatalf("AutoPauseOnExpired = %v, want nil to preserve OAuth account scheduling", *update.AutoPauseOnExpired)
	}
}

func TestImportCodexSessionsBatchOldAccessTokenDoesNotRollbackRefreshToken(t *testing.T) {
	oldToken := buildCodexAccessTokenWithJTI(t, "workspace-1", "user-1", "old-token", time.Now().Add(time.Hour))
	newToken := buildCodexAccessTokenWithJTI(t, "workspace-1", "user-1", "new-token", time.Now().Add(time.Hour))
	svc := newCodexImportMemoryAdminService([]service.Account{{
		ID:       14,
		Name:     "existing",
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Credentials: map[string]any{
			"chatgpt_account_id": "workspace-1",
			"chatgpt_user_id":    "user-1",
			"access_token":       oldToken,
			"refresh_token":      "refresh-old",
		},
	}})
	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	req := CodexSessionImportRequest{SkipDefaultGroupBind: boolPtr(true)}
	entries := []codexImportEntry{
		{Index: 1, Value: map[string]any{
			"access_token":  newToken,
			"refresh_token": "refresh-new",
		}},
		{Index: 2, Value: map[string]any{"access_token": oldToken}},
	}

	result, err := handler.importCodexSessions(context.Background(), req, entries)
	if err != nil {
		t.Fatalf("importCodexSessions error = %v", err)
	}
	if result.Updated != 1 || result.Created != 1 || result.Failed != 0 {
		t.Fatalf("result = %+v, want first item updated and stale access token created separately", result)
	}
	if len(svc.updatedAccounts) != 1 || svc.updatedAccounts[0].id != 14 {
		t.Fatalf("updated accounts = %+v, want account 14 updated once", svc.updatedAccounts)
	}
	stored, err := svc.GetAccount(context.Background(), 14)
	if err != nil {
		t.Fatalf("GetAccount error = %v", err)
	}
	if got := stored.Credentials["access_token"]; got != newToken {
		t.Fatalf("stored access_token rolled back = %v, want new token", got)
	}
	if got := stored.Credentials["refresh_token"]; got != "refresh-new" {
		t.Fatalf("stored refresh_token = %v, want refresh-new", got)
	}
}

func TestImportCodexSessionsWithRefreshTokenKeepsExistingDedup(t *testing.T) {
	existingToken := buildCodexAccessToken(t, "workspace-1", "user-1", time.Now().Add(time.Hour))
	svc := newCodexImportMemoryAdminService([]service.Account{{
		ID:       11,
		Name:     "existing",
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Credentials: map[string]any{
			"chatgpt_account_id": "workspace-1",
			"chatgpt_user_id":    "user-1",
			"access_token":       existingToken,
			"refresh_token":      "refresh-old",
		},
	}})
	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	req := CodexSessionImportRequest{SkipDefaultGroupBind: boolPtr(true)}
	entries := []codexImportEntry{
		{Index: 1, Value: buildCodexRefreshImportValue(t, "workspace-1", "user-1", "refresh-new")},
	}

	result, err := handler.importCodexSessions(context.Background(), req, entries)
	if err != nil {
		t.Fatalf("importCodexSessions error = %v", err)
	}
	if result.Created != 0 || result.Updated != 1 || result.Failed != 0 {
		t.Fatalf("result = %+v, want one updated account", result)
	}
	if got := svc.updatedAccounts[0].input.Credentials["refresh_token"]; got != "refresh-new" {
		t.Fatalf("updated refresh_token = %v, want refresh-new", got)
	}
}

type codexImportMemoryAdminService struct {
	*stubAdminService
	nextID          int64
	updatedAccounts []struct {
		id    int64
		input *service.UpdateAccountInput
	}
}

func newCodexImportMemoryAdminService(accounts []service.Account) *codexImportMemoryAdminService {
	stub := newStubAdminService()
	stub.accounts = append([]service.Account(nil), accounts...)
	return &codexImportMemoryAdminService{
		stubAdminService: stub,
		nextID:           100,
	}
}

func (s *codexImportMemoryAdminService) CreateAccount(ctx context.Context, input *service.CreateAccountInput) (*service.Account, error) {
	s.createdAccounts = append(s.createdAccounts, input)
	if s.createAccountErr != nil {
		return nil, s.createAccountErr
	}
	account := service.Account{
		ID:          s.nextID,
		Name:        input.Name,
		Platform:    input.Platform,
		Type:        input.Type,
		Status:      service.StatusActive,
		Credentials: cloneCodexImportTestMap(input.Credentials),
		Extra:       cloneCodexImportTestMap(input.Extra),
	}
	s.nextID++
	s.accounts = append(s.accounts, account)
	return &account, nil
}

func (s *codexImportMemoryAdminService) UpdateAccount(ctx context.Context, id int64, input *service.UpdateAccountInput) (*service.Account, error) {
	s.updatedAccounts = append(s.updatedAccounts, struct {
		id    int64
		input *service.UpdateAccountInput
	}{id: id, input: input})
	if s.updateAccountErr != nil {
		return nil, s.updateAccountErr
	}
	for idx := range s.accounts {
		if s.accounts[idx].ID == id {
			s.accounts[idx].Credentials = cloneCodexImportTestMap(input.Credentials)
			s.accounts[idx].Extra = cloneCodexImportTestMap(input.Extra)
			return &s.accounts[idx], nil
		}
	}
	account := service.Account{ID: id, Status: service.StatusActive, Credentials: cloneCodexImportTestMap(input.Credentials)}
	return &account, nil
}

func (s *codexImportMemoryAdminService) UpdateAccountAndClearError(ctx context.Context, id int64, input *service.UpdateAccountInput) (*service.Account, error) {
	s.updatedAccounts = append(s.updatedAccounts, struct {
		id    int64
		input *service.UpdateAccountInput
	}{id: id, input: input})
	if s.updateAccountErr != nil {
		return nil, s.updateAccountErr
	}
	for idx := range s.accounts {
		if s.accounts[idx].ID != id {
			continue
		}
		credentials := service.MergeCredentials(s.accounts[idx].Credentials, input.Credentials)
		for _, key := range input.CredentialKeysToDelete {
			delete(credentials, key)
		}
		extra := service.MergeCredentials(s.accounts[idx].Extra, input.Extra)
		delete(extra, "model_rate_limits")
		delete(extra, "antigravity_quota_scopes")
		s.accounts[idx].Credentials = credentials
		s.accounts[idx].Extra = extra
		s.accounts[idx].Status = service.StatusActive
		s.accounts[idx].ErrorMessage = ""
		return &s.accounts[idx], nil
	}
	return &service.Account{ID: id, Status: service.StatusActive, Credentials: cloneCodexImportTestMap(input.Credentials)}, nil
}

func (s *codexImportMemoryAdminService) GetAccount(ctx context.Context, id int64) (*service.Account, error) {
	for idx := range s.accounts {
		if s.accounts[idx].ID == id {
			return &s.accounts[idx], nil
		}
	}
	return s.stubAdminService.GetAccount(ctx, id)
}

func buildCodexAccessOnlyImportValue(t *testing.T, accountID, userID string) map[string]any {
	t.Helper()
	return map[string]any{
		"access_token": buildCodexAccessToken(t, accountID, userID, time.Now().Add(time.Hour)),
	}
}

func buildCodexRefreshImportValue(t *testing.T, accountID, userID, refreshToken string) map[string]any {
	t.Helper()
	return map[string]any{
		"access_token":  buildCodexAccessToken(t, accountID, userID, time.Now().Add(time.Hour)),
		"refresh_token": refreshToken,
	}
}

func buildCodexAccessToken(t *testing.T, accountID, userID string, exp time.Time) string {
	t.Helper()
	return buildCodexAccessTokenWithJTI(t, accountID, userID, "", exp)
}

func buildCodexAccessTokenWithJTI(t *testing.T, accountID, userID, jti string, exp time.Time) string {
	t.Helper()
	claims := map[string]any{
		"sub": userID,
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": accountID,
		},
	}
	if jti != "" {
		claims["jti"] = jti
	}
	return buildCodexImportTestJWT(t, exp, claims)
}

func cloneCodexImportTestMap(input map[string]any) map[string]any {
	if input == nil {
		return nil
	}
	out := make(map[string]any, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}

func boolPtr(v bool) *bool {
	return &v
}

func buildCodexImportTestJWT(t *testing.T, exp time.Time, extraClaims map[string]any) string {
	t.Helper()
	header := map[string]any{
		"alg": "none",
		"typ": "JWT",
	}
	claims := map[string]any{
		"sub": "user-from-sub",
		"exp": exp.Unix(),
		"iat": time.Now().Unix(),
	}
	for k, v := range extraClaims {
		claims[k] = v
	}
	headerBytes, err := json.Marshal(header)
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	claimBytes, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(headerBytes) + "." + base64.RawURLEncoding.EncodeToString(claimBytes) + "."
}
