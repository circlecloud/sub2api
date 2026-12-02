package repository

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	openaisentinel "github.com/Wei-Shaw/sub2api/internal/pkg/openaisentinel"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type fakeOpenAITOTPProvider struct{ calls int }

func (p *fakeOpenAITOTPProvider) WaitForOpenAITOTP(context.Context) (string, error) {
	p.calls++
	return "123456", nil
}
func TestOpenAIPasswordWebLoginFixture(t *testing.T) {
	for _, mode := range []string{"none", "auto", "manual", "auto_email", "consent_metadata", "email_consent_metadata"} {
		t.Run(mode, func(t *testing.T) {
			session := newFakeOpenAILoginHTTPSession(t)
			transport := &fakeOpenAILoginHTTPClient{session: session}
			client := &openAILoginClient{httpClient: transport, now: func() time.Time { return time.Unix(59, 0) }}
			callback := "https://chatgpt.com/api/auth/callback/openai?code=fixture"
			session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				switch req.URL {
				case openAILoginChatGPTCSRFURL:
					return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"csrfToken": "csrf"}), nil
				case "https://auth.openai.com/workspace":
					require.NotNil(t, session.findCookie("fixture-auth"))
					return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": "workspace_selection"}, "workspaces": []any{map[string]any{"id": "workspace-fixture", "name": "Fixture"}}}), nil
				case openAILoginToOAuthConsentFallbackURL:
					require.NotNil(t, session.findCookie("fixture-auth"))
					return &openAILoginHTTPResponse{StatusCode: 200, URL: req.URL, Body: "consent required"}, nil
				case openAILoginChatGPTSessionURL:
					return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"accessToken": "fixture-access"}), nil
				case "https://auth.openai.com/resume":
					return &openAILoginHTTPResponse{StatusCode: 302, URL: req.URL, Headers: http.Header{"Location": []string{"/bridge"}}}, nil
				case "https://auth.openai.com/bridge":
					return &openAILoginHTTPResponse{StatusCode: 302, URL: req.URL, Headers: http.Header{"Location": []string{callback}}}, nil
				default:
					return &openAILoginHTTPResponse{StatusCode: 200, URL: req.URL}, nil
				}
			}
			session.postFormOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				require.Equal(t, "https://chatgpt.com/api/auth/signin/openai", req.URL)
				require.Equal(t, "login", req.Query.Get("screen_hint"))
				require.Equal(t, "person@example.com", req.Query.Get("login_hint"))
				require.Equal(t, "csrf", req.Form.Get("csrfToken"))
				return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"url": "https://auth.openai.com/authorize/start"}), nil
			}
			passwordCalls, mfaCalls := 0, 0
			session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				_, sentinelURL, _ := openaisentinel.Endpoints("")
				switch req.URL {
				case sentinelURL:
					return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"token": "sentinel"}), nil
				case "https://auth.openai.com/api/accounts/authorize/continue":
					require.Equal(t, map[string]any{"username": map[string]any{"value": "person@example.com", "kind": "email"}, "screen_hint": "login"}, req.JSON)
					return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": "login_password"}, "continue_url": openAIAuthPasswordURL}), nil
				case openAILoginToOAuthPasswordVerifyURL:
					passwordCalls++
					session.SetCookie(openAILoginHTTPCookie{Name: "fixture-auth", Value: "cookie-proof", Domain: "auth.openai.com", Path: "/"})
					require.Equal(t, "https://auth.openai.com/api/accounts/password/verify", req.URL)
					require.Equal(t, map[string]any{"password": " pass "}, req.JSON)
					next := "https://auth.openai.com/resume"
					if mode == "consent_metadata" {
						return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": openAILoginToOAuthConsentFallbackURL, "oai-client-auth-session": map[string]any{"workspaces": []any{map[string]any{"id": "workspace-fixture"}}}}), nil
					}
					if mode != "none" {
						return fakeOpenAILoginJSONResponse(req.URL, 200, openAITOTPSelectedFactorFixture()), nil
					}
					return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": next}), nil
				case openAILoginAuthOrigin + "/api/accounts/mfa/verify":
					mfaCalls++
					require.NotNil(t, session.findCookie("fixture-auth"))
					next := "https://auth.openai.com/resume"
					if mode == "auto_email" || mode == "email_consent_metadata" {
						next = openAIAuthEmailOTPVerificationURL
					}
					return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": next}), nil
				case openAIAuthEmailOTPValidateURL:
					require.NotNil(t, session.findCookie("fixture-auth"))
					require.Equal(t, "654321", req.JSON.(map[string]any)["code"])
					if mode == "email_consent_metadata" {
						return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": openAILoginToOAuthConsentFallbackURL, "workspaces": []any{map[string]any{"id": "workspace-fixture"}}}), nil
					}
					return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": "https://auth.openai.com/workspace"}), nil
				case openAILoginToOAuthWorkspaceSelectURL:
					require.NotNil(t, session.findCookie("fixture-auth"))
					require.Equal(t, "workspace-fixture", req.JSON.(map[string]any)["workspace_id"])
					return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": "https://auth.openai.com/resume"}), nil
				default:
					t.Fatalf("unexpected request %s", req.URL)
					return nil, nil
				}
			}
			manual := &fakeOpenAITOTPProvider{}
			credential, err := client.LoginWithPassword(context.Background(), service.OpenAIPasswordLoginInput{Email: "person@example.com", Password: " pass ", TOTPSecret: "JBSWY3DPEHPK3PXP", TOTPMode: mode, TOTPProvider: manual, ManualOTPProvider: &fakeManualOTPProvider{codes: []string{"654321"}}, ProxyURL: "http://proxy.local:8080"})
			require.NoError(t, err)
			require.Equal(t, "fixture-access", credential.AccessToken)
			require.Contains(t, credential.CookieHeader, "fixture-auth=cookie-proof")
			require.Equal(t, 1, passwordCalls)
			require.Equal(t, []string{"http://proxy.local:8080"}, transport.proxyURLs)
			if mode == "none" || mode == "consent_metadata" {
				require.Zero(t, mfaCalls)
			} else {
				require.Equal(t, 1, mfaCalls)
			}
			if mode == "manual" {
				require.Equal(t, 1, manual.calls)
			} else {
				require.Zero(t, manual.calls)
			}
		})
	}
}

func TestOpenAIPasswordOAuthMFAReachesStateCheckedCallback(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}, now: func() time.Time { return time.Unix(59, 0) }}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": "login_password"}}), nil
	}
	calls := 0
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		calls++
		if req.URL == openAILoginToOAuthPasswordVerifyURL {
			return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": "/mfa-challenge/fixture"}), nil
		}
		require.Equal(t, openAILoginAuthOrigin+"/api/accounts/mfa/verify", req.URL)
		return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=fixture-code&state=expected"}), nil
	}
	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{AuthURL: "https://auth.openai.com/log-in/password", RedirectURI: "http://localhost:1455/auth/callback", State: "expected", LoginMethod: service.OpenAILoginMethodPasswordTOTP, Email: "person@example.com", Password: &service.OpenAIAccountPasswordInput{Password: "fixture"}, TOTPSecret: "JBSWY3DPEHPK3PXP"})
	require.NoError(t, err)
	require.Equal(t, "fixture-code", result.Code)
	require.Equal(t, "expected", result.State)
	require.Equal(t, 2, calls)
}

func TestOpenAIPasswordBootstrapUsesResolvedStep(t *testing.T) {
	for _, landing := range []string{
		"https://auth.openai.com/log-in/password",
		"https://auth.openai.com/email-verification",
		"https://chatgpt.com/api/auth/callback/openai?code=fixture",
	} {
		t.Run(landing, func(t *testing.T) {
			session := newFakeOpenAILoginHTTPSession(t)
			client := &openAILoginClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
			session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				require.NotEqual(t, "https://auth.openai.com/create-account", req.URL)
				if req.URL == "https://chatgpt.com/api/auth/csrf" {
					return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"csrfToken": "csrf"}), nil
				}
				return &openAILoginHTTPResponse{StatusCode: 200, URL: req.URL}, nil
			}
			session.postFormOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				require.Equal(t, "https://chatgpt.com/api/auth/signin/openai", req.URL)
				require.Equal(t, "login", req.Query.Get("screen_hint"))
				require.Equal(t, "person@example.com", req.Query.Get("login_hint"))
				require.Equal(t, "csrf", req.Form.Get("csrfToken"))
				return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"url": landing}), nil
			}
			session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				t.Fatalf("resolved login step must not resubmit identity: %s", req.URL)
				return nil, nil
			}
			challenge, err := client.StartEmailLogin(context.WithValue(context.Background(), openAIPasswordLoginContextKey{}, true), "person@example.com", "")
			require.NoError(t, err)
			require.Equal(t, landing, challenge.Raw["continue_url"])
		})
	}
}

func TestOpenAILoginPublicErrorCodeRedaction(t *testing.T) {
	for _, code := range []string{"unknown_parameter", "invalid_request_error", "invalid_username_or_password", "wrong_email_otp_code"} {
		for _, errorObject := range []any{map[string]any{"code": code}, map[string]string{"code": code}} {
			value := openAILoginFlowSanitizeResponseAny(map[string]any{"error": errorObject, "code": code}, "").(map[string]any)
			require.Equal(t, code, value["error"].(map[string]any)["code"])
			require.Equal(t, openAILoginFlowRedacted, value["code"])
		}
	}
	for _, code := range []any{"123456", "opaqueOAuthCode", "unknown_parameter_secret", 123456} {
		value := openAILoginFlowSanitizeResponseAny(map[string]any{"error": map[string]any{"code": code}}, "").(map[string]any)
		require.Equal(t, openAILoginFlowRedacted, value["error"].(map[string]any)["code"])
	}
	require.Contains(t, openAILoginFlowBodySnippet(`{"error":{"code":"unknown_parameter","param":"username"},"code":"123456"}`, 4096), `"code":"unknown_parameter"`)
	require.NotContains(t, openAILoginFlowBodySnippet(`{"error":{"code":"unknown_parameter"},"code":"123456"}`, 4096), "123456")
}

func TestOpenAILoginTOTPBodySnippetRedaction(t *testing.T) {
	for _, body := range []string{`{"code":"123456"}`, `{"otp":"123456"}`, `{"totp":"123456"}`, `{"totp_secret":"JBSWY3DPEHPK3PXP"}`, `{"nested":{"password":"fixture-password","code":"123456"}}`} {
		snippet := openAILoginFlowBodySnippet(body, 4096)
		require.NotContains(t, snippet, "123456")
		require.NotContains(t, snippet, "JBSWY3DPEHPK3PXP")
		require.NotContains(t, snippet, "fixture-password")
	}
}

func TestOpenAITOTPFactorMetadata(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload map[string]any
		allowed bool
	}{
		{"legacy challenge", nil, true},
		{"explicit totp", map[string]any{"factor_type": "totp"}, true},
		{"http method with totp", map[string]any{"method": "POST", "factor_type": "totp"}, true},
		{"http method alone", map[string]any{"method": "POST"}, false},
		{"nested page totp", map[string]any{"method": "POST", "page": map[string]any{"type": "totp_challenge"}}, true},
		{"nested payload", map[string]any{"method": "POST", "page": map[string]any{"type": "mfa", "payload": map[string]any{"factor_type": "authenticator"}}}, true},
		{"string methods", map[string]any{"method": "POST", "methods": []any{"sms", "totp", "passkey"}}, true},
		{"object methods", map[string]any{"method": "GET", "methods": []any{map[string]any{"type": "sms"}, map[string]any{"type": "totp"}}}, true},
		{"selected sms beats available totp", map[string]any{"factor_type": "sms", "methods": []any{"totp"}}, false},
		{"nested sms", map[string]any{"page": map[string]any{"payload": map[string]any{"method": "sms"}}}, false},
		{"challenge passkey", map[string]any{"challenge": map[string]any{"type": "passkey"}}, false},
		{"challenge totp", map[string]any{"method": "POST", "challenge": map[string]any{"type": "totp"}}, true},
		{"sms only", map[string]any{"methods": []any{"sms"}}, false},
		{"passkey only", map[string]any{"methods": []any{map[string]any{"type": "passkey"}}}, false},
		{"unknown selected", map[string]any{"method": "otp", "methods": []any{"totp"}}, false},
		{"empty methods", map[string]any{"methods": []any{}}, false},
		{"malformed methods", map[string]any{"methods": "totp"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := newFakeOpenAILoginHTTPSession(t)
			provider := &fakeOpenAITOTPProvider{}
			calls := 0
			session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				calls++
				require.Equal(t, openAILoginAuthOrigin+"/api/accounts/mfa/verify", req.URL)
				require.Equal(t, map[string]any{"code": "123456", "type": "totp", "id": "fixture"}, req.JSON)
				return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": "/consent"}), nil
			}
			resp := &openAILoginHTTPResponse{StatusCode: 200, JSON: tc.payload}
			_, err := verifyOpenAITOTP(context.Background(), session, resp, openAILoginAuthOrigin+"/mfa-challenge/fixture", service.OpenAILoginToOAuthAuthorizeInput{TOTPMode: "manual", TOTPProvider: provider}, time.Unix(59, 0))
			if tc.allowed {
				require.NoError(t, err)
				require.Equal(t, 1, calls)
				require.Equal(t, 1, provider.calls)
			} else {
				require.Equal(t, "OPENAI_LOGIN_MFA_UNSUPPORTED", infraerrors.Reason(err))
				require.Zero(t, calls)
				require.Zero(t, provider.calls)
			}
		})
	}
}

// All identifiers and session metadata in this fixture are synthetic.
func openAITOTPSelectedFactorFixture() map[string]any {
	factor := map[string]any{"factor_type": "totp", "id": "fixture-factor", "is_recovery": false, "metadata": nil}
	return map[string]any{
		"continue_url": openAILoginAuthOrigin + "/mfa-challenge/fixture-factor",
		"method":       "GET",
		"oai-client-auth-session": map[string]any{
			"mfa_challenge_factors": []any{factor},
			"mfa_factors":           []any{factor},
		},
		"page": map[string]any{"type": "mfa_challenge", "payload": map[string]any{
			"factor_id": "fixture-factor", "factors": []any{factor},
		}},
	}
}

func TestOpenAITOTPSelectedFactorFixture(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mutate  func(map[string]any)
		allowed bool
	}{
		{"complete response", func(map[string]any) {}, true},
		{"page factors only", func(p map[string]any) { delete(p, "oai-client-auth-session") }, true},
		{"session factors only", func(p map[string]any) { delete(p, "page") }, true},
		{"challenge factors only", func(p map[string]any) {
			delete(p, "page")
			delete(p["oai-client-auth-session"].(map[string]any), "mfa_factors")
		}, true},
		{"account factors only", func(p map[string]any) {
			delete(p, "page")
			delete(p["oai-client-auth-session"].(map[string]any), "mfa_challenge_factors")
		}, true},
		{"selected sms in mixed list", func(p map[string]any) { setOpenAITOTPFixtureSelectedFactor(p, "sms", false) }, false},
		{"selected webauthn in mixed list", func(p map[string]any) { setOpenAITOTPFixtureSelectedFactor(p, "webauthn", false) }, false},
		{"selected recovery in mixed list", func(p map[string]any) { setOpenAITOTPFixtureSelectedFactor(p, "totp", true) }, false},
		{"selected totp in mixed list", func(p map[string]any) { setOpenAITOTPFixtureSelectedFactor(p, "totp", false) }, true},
		{"selected id mismatch", func(p map[string]any) {
			p["page"].(map[string]any)["payload"].(map[string]any)["factor_id"] = "other-factor"
		}, false},
		{"selected id absent from lists", func(p map[string]any) {
			p["page"].(map[string]any)["payload"].(map[string]any)["factors"].([]any)[0].(map[string]any)["id"] = "other-factor"
		}, false},
		{"conflicting factor descriptions", func(p map[string]any) {
			p["oai-client-auth-session"].(map[string]any)["mfa_factors"] = []any{map[string]any{"id": "fixture-factor", "factor_type": "sms"}}
		}, false},
		{"missing factor type", func(p map[string]any) {
			delete(p["page"].(map[string]any)["payload"].(map[string]any)["factors"].([]any)[0].(map[string]any), "factor_type")
		}, false},
		{"malformed factors", func(p map[string]any) {
			p["page"].(map[string]any)["payload"].(map[string]any)["factors"] = "totp"
		}, false},
		{"empty factors", func(p map[string]any) {
			p["page"].(map[string]any)["payload"].(map[string]any)["factors"] = []any{}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := openAITOTPSelectedFactorFixture()
			tc.mutate(payload)
			session := newFakeOpenAILoginHTTPSession(t)
			provider := &fakeOpenAITOTPProvider{}
			calls := 0
			session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				calls++
				require.Equal(t, map[string]any{"code": "123456", "type": "totp", "id": "fixture-factor"}, req.JSON)
				return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": "/consent"}), nil
			}
			resp := fakeOpenAILoginJSONResponse(openAILoginToOAuthPasswordVerifyURL, 200, payload)
			_, err := verifyOpenAITOTP(context.Background(), session, resp, openAILoginAuthOrigin+"/mfa-challenge/fixture-factor", service.OpenAILoginToOAuthAuthorizeInput{TOTPMode: "manual", TOTPProvider: provider}, time.Unix(59, 0))
			if tc.allowed {
				require.NoError(t, err)
				require.Equal(t, 1, calls)
				require.Equal(t, 1, provider.calls)
			} else {
				require.Equal(t, "OPENAI_LOGIN_MFA_UNSUPPORTED", infraerrors.Reason(err))
				require.Zero(t, calls)
				require.Zero(t, provider.calls)
			}
		})
	}
}

func TestOpenAITOTPSelectedFactorRequiresConsistentSelection(t *testing.T) {
	for _, currentURL := range []string{
		openAILoginAuthOrigin + "/mfa-challenge/other-factor",
		openAILoginAuthOrigin + "/mfa-challenge/fixture-factor?challenge_id=other-factor",
	} {
		require.False(t, openAIMFAAllowsTOTP(&openAILoginHTTPResponse{JSON: openAITOTPSelectedFactorFixture()}, currentURL))
	}
	payload := openAITOTPSelectedFactorFixture()
	delete(payload, "continue_url")
	delete(payload["page"].(map[string]any)["payload"].(map[string]any), "factor_id")
	require.False(t, openAIMFAAllowsTOTP(&openAILoginHTTPResponse{JSON: payload}, openAILoginAuthOrigin+"/mfa-challenge"))
	payload = map[string]any{"page": map[string]any{"payload": map[string]any{"factor_id": "fixture-factor"}}}
	require.False(t, openAIMFAAllowsTOTP(&openAILoginHTTPResponse{JSON: payload}, openAILoginAuthOrigin+"/mfa-challenge/fixture-factor"))
}

func setOpenAITOTPFixtureSelectedFactor(p map[string]any, factorType string, recovery bool) {
	selected := map[string]any{"id": "fixture-factor", "factor_type": factorType, "is_recovery": recovery}
	factors := []any{map[string]any{"id": "available-totp", "factor_type": "totp"}, selected, map[string]any{"id": "available-sms", "factor_type": "sms"}}
	p["page"].(map[string]any)["payload"].(map[string]any)["factors"] = factors
	p["oai-client-auth-session"].(map[string]any)["mfa_challenge_factors"] = factors
	p["oai-client-auth-session"].(map[string]any)["mfa_factors"] = factors
}

func TestOpenAITOTPChallengeMetadata(t *testing.T) {
	for _, tc := range []struct {
		name string
		resp *openAILoginHTTPResponse
	}{
		{"page payload", &openAILoginHTTPResponse{JSON: map[string]any{"page": map[string]any{"payload": map[string]any{"challenge_id": "fixture-id"}}}}},
		{"challenge object", &openAILoginHTTPResponse{JSON: map[string]any{"challenge": map[string]any{"id": "fixture-id"}}}},
		{"html attribute", &openAILoginHTTPResponse{Body: `<div data-challenge-id="fixture-id"></div>`}},
		{"html input", &openAILoginHTTPResponse{Body: `<input name="challenge_id" value="fixture-id">`}},
		{"html entities", &openAILoginHTTPResponse{Body: `{&quot;challenge_id&quot;:&quot;fixture-id&quot;}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, "fixture-id", openAIMFAChallengeID(tc.resp, openAILoginAuthOrigin+"/mfa-challenge"))
		})
	}
}

func TestOpenAITOTPRFC6238(t *testing.T) {
	for _, tc := range []struct {
		timestamp int64
		code      string
	}{{59, "287082"}, {1111111109, "081804"}, {1111111111, "050471"}, {1234567890, "005924"}, {2000000000, "279037"}, {20000000000, "353130"}} {
		code, err := generateOpenAITOTP("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", time.Unix(tc.timestamp, 0))
		require.NoError(t, err)
		require.Equal(t, tc.code, code)
	}
}
func TestOpenAITOTPManualOverrideAndEndpointFallback(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	provider := &fakeOpenAITOTPProvider{}
	calls := 0
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		calls++
		require.Equal(t, "123456", req.JSON.(map[string]any)["code"])
		if calls == 1 {
			require.Equal(t, "fixture-factor", req.JSON.(map[string]any)["id"])
			return fakeOpenAILoginJSONResponse(req.URL, 404, map[string]any{"error": map[string]any{"code": "route_not_found"}}), nil
		}
		require.Equal(t, openAILoginAuthOrigin+"/api/accounts/mfa/challenge/fixture-factor/verify", req.URL)
		require.NotContains(t, req.JSON, "id")
		return &openAILoginHTTPResponse{StatusCode: 200, JSON: map[string]any{"continue_url": "/email-verification"}}, nil
	}
	next, err := verifyOpenAITOTP(context.Background(), session, &openAILoginHTTPResponse{JSON: openAITOTPSelectedFactorFixture()}, "https://auth.openai.com/mfa-challenge/fixture-factor", service.OpenAILoginToOAuthAuthorizeInput{TOTPSecret: "INVALID SECRET!", TOTPMode: "manual", TOTPProvider: provider}, time.Unix(59, 0))
	require.NoError(t, err)
	require.Equal(t, "https://auth.openai.com/email-verification", next)
	require.Equal(t, 2, calls)
	require.Equal(t, 1, provider.calls)
}
func TestOpenAITOTPExpiredChallengeDoesNotFallbackEndpoint(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	calls := 0
	session.postJSONOverride = func(context.Context, openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		calls++
		return fakeOpenAILoginJSONResponse("", 404, map[string]any{"error": map[string]any{"code": "challenge_expired"}}), nil
	}
	_, err := verifyOpenAITOTP(context.Background(), session, nil, "https://auth.openai.com/mfa-challenge/fixture", service.OpenAILoginToOAuthAuthorizeInput{TOTPSecret: "JBSWY3DPEHPK3PXP"}, time.Unix(59, 0))
	require.Equal(t, "OPENAI_LOGIN_CHALLENGE_EXPIRED", infraerrors.Reason(err))
	require.Equal(t, 1, calls)
}

func TestOpenAITOTPAcceptedChallengeIsNotResubmitted(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	calls := 0
	session.postJSONOverride = func(context.Context, openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		calls++
		return &openAILoginHTTPResponse{StatusCode: 200, JSON: map[string]any{"continue_url": "/consent"}}, nil
	}
	ctx := context.WithValue(context.Background(), openAIMFAVerifiedContextKey{}, map[string]bool{})
	input := service.OpenAILoginToOAuthAuthorizeInput{TOTPSecret: "JBSWY3DPEHPK3PXP"}
	_, err := verifyOpenAITOTP(ctx, session, nil, "https://auth.openai.com/mfa-challenge/fixture", input, time.Unix(59, 0))
	require.NoError(t, err)
	_, err = verifyOpenAITOTP(ctx, session, nil, "https://auth.openai.com/mfa-challenge/fixture", input, time.Unix(59, 0))
	require.Equal(t, "OPENAI_LOGIN_CHALLENGE_CONSUMED", infraerrors.Reason(err))
	require.Equal(t, 1, calls)
}

func TestOpenAITOTPDoesNotRetryUnknownRejectedOrLimited(t *testing.T) {
	for _, tc := range []struct {
		status  int
		network bool
		reason  string
	}{{404, false, "OPENAI_LOGIN_TOTP_REJECTED"}, {405, false, "OPENAI_LOGIN_TOTP_REJECTED"}, {429, false, "OPENAI_LOGIN_RATE_LIMITED"}, {400, false, "OPENAI_LOGIN_TOTP_REJECTED"}, {200, false, "OPENAI_LOGIN_VERIFICATION_UNKNOWN"}, {0, true, "OPENAI_LOGIN_VERIFICATION_UNKNOWN"}, {410, false, "OPENAI_LOGIN_CHALLENGE_EXPIRED"}} {
		session := newFakeOpenAILoginHTTPSession(t)
		calls := 0
		session.postJSONOverride = func(context.Context, openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
			calls++
			if tc.network {
				return nil, errors.New("transport")
			}
			return &openAILoginHTTPResponse{StatusCode: tc.status}, nil
		}
		_, err := verifyOpenAITOTP(context.Background(), session, nil, "https://auth.openai.com/mfa-challenge/test", service.OpenAILoginToOAuthAuthorizeInput{TOTPSecret: "JBSWY3DPEHPK3PXP"}, time.Unix(59, 0))
		require.Equal(t, tc.reason, infraerrors.Reason(err))
		require.Equal(t, 1, calls)
	}
}
func TestOpenAIPasswordNoPasswordlessFallback(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	calls := 0
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		calls++
		require.Equal(t, openAILoginToOAuthPasswordVerifyURL, req.URL)
		require.Equal(t, "  password  ", req.JSON.(map[string]any)["password"])
		return &openAILoginHTTPResponse{StatusCode: http.StatusUnauthorized}, nil
	}
	client := &openAILoginToOAuthClient{}
	_, err := client.runOAuthLoginPassword(context.Background(), session, openAIAuthPasswordURL, service.OpenAILoginToOAuthAuthorizeInput{Email: "person@example.com", LoginMethod: service.OpenAILoginMethodPasswordTOTP, Password: &service.OpenAIAccountPasswordInput{Password: "  password  "}}, &openAILoginToOAuthFlow{})
	require.Equal(t, "OPENAI_LOGIN_PASSWORD_REJECTED", infraerrors.Reason(err))
	require.Equal(t, 1, calls)
}

func TestOpenAIPasswordMFAWithoutContinueURLKeepsDefaultReferer(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{}
	const callback = "http://localhost:1455/auth/callback?code=fixture-code&state=fixture-state"
	calls := 0
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		calls++
		switch req.URL {
		case openAILoginToOAuthPasswordVerifyURL:
			return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": "totp_challenge"}, "challenge_id": "fixture-challenge"}), nil
		case openAILoginAuthOrigin + "/api/accounts/mfa/verify":
			require.Equal(t, openAILoginAuthOrigin+"/mfa-challenge", req.Headers.Get("Referer"))
			return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": callback}), nil
		default:
			t.Fatalf("unexpected POST %s", req.URL)
			return nil, nil
		}
	}
	nextURL, err := client.runOAuthLoginPassword(context.Background(), session, openAIAuthPasswordURL, service.OpenAILoginToOAuthAuthorizeInput{Email: "fixture@example.com", Password: &service.OpenAIAccountPasswordInput{Password: "fixture-password"}, TOTPMode: "manual", TOTPProvider: &fakeOpenAITOTPProvider{}}, &openAILoginToOAuthFlow{})
	require.NoError(t, err)
	require.Equal(t, callback, nextURL)
	require.Equal(t, 2, calls)
}
