package repository

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

const siwcFixtureAuthURL = "https://auth.openai.com/api/accounts/authorize?state=synthetic-state"
const siwcFixtureCallback = "http://127.0.0.1:1455/auth/callback?code=synthetic-code&state=synthetic-state&iss=https%3A%2F%2Fauth.openai.com&client_id=synthetic-issued-client"

func siwcFixtureResource(version int) map[string]any {
	return map[string]any{"version": version, "client_id": "synthetic-issued-client", "resource": openAILoginSIWCResource, "permissions": []any{
		map[string]any{"kind": "identity", "scopes": []any{"openid", "profile", "email"}},
		map[string]any{"kind": "resource_invoke"}, map[string]any{"kind": "chatgpt_allowance"}, map[string]any{"kind": "offline_access"},
	}}
}
func siwcFixtureScopeForKind(kind string) string {
	return map[string]string{
		"resource_invoke":   "resource.invoke",
		"chatgpt_allowance": "chatgpt.tokens.use.direct",
		"offline_access":    "offline_access",
	}[kind]
}

func siwcFixtureSetNonIdentityScopes(resource map[string]any) {
	for _, raw := range resource["permissions"].([]any) {
		permission := openAILoginAnyMap(raw)
		if scope := siwcFixtureScopeForKind(openAILoginMapString(permission, "kind")); scope != "" {
			permission["scopes"] = []any{scope}
		}
	}
}

func siwcFixtureConsent(dynamic bool) map[string]any {
	version := 2
	if dynamic {
		version = 1
	}
	resource := siwcFixtureResource(version)
	metadata := map[string]any{"session_id": "synthetic-auth-session", "openai_client_id": "synthetic-issued-client", "oauth_resource_consent": resource}
	if dynamic {
		metadata["pending_agent_registration"] = map[string]any{"version": 1, "client_id": "synthetic-issued-client", "agent_name_hint": "Synthetic App"}
	} else {
		resource["selection"] = map[string]any{"context": "synthetic-opaque-context", "required_permissions": []any{"identity", "resource_invoke", "chatgpt_allowance", "offline_access"}}
	}
	return map[string]any{"continue_url": "https://auth.openai.com/sign-in-with-chatgpt/consent", "page": map[string]any{"type": openAILoginSIWCPageConsent}, "oai-client-auth-session": metadata}
}

// The workspace selection response contains routing state, not consent metadata.
func siwcFixtureConsentRoute() map[string]any {
	return map[string]any{
		"continue_url":            "https://auth.openai.com/sign-in-with-chatgpt/consent",
		"method":                  "GET",
		"oai-client-auth-session": "synthetic-opaque-auth-session",
		"page":                    map[string]any{"backstack_behavior": "default", "type": openAILoginSIWCPageConsent},
	}
}

func siwcFixtureInput() service.OpenAILoginToOAuthAuthorizeInput {
	return service.OpenAILoginToOAuthAuthorizeInput{OAuthFlow: "siwc", AgentName: "Synthetic App", AuthURL: siwcFixtureAuthURL, State: "synthetic-state", RedirectURI: "http://127.0.0.1:1455/auth/callback", Email: "synthetic@example.test", Password: &service.OpenAIAccountPasswordInput{Password: "synthetic-password"}, TOTPMode: "manual", TOTPProvider: &fakeOpenAITOTPProvider{}, ManualOTPProvider: &fakeManualOTPProvider{}}
}
func siwcFixtureExternal(callback string) map[string]any {
	return map[string]any{"continue_url": callback, "page": map[string]any{"type": "external_url", "payload": map[string]any{"url": callback}}}
}

func TestOpenAILoginSIWCVerifiedWorkspaceDynamicRegistration(t *testing.T) {
	for _, method := range []string{"email", "password"} {
		for _, mfa := range []bool{false, true} {
			name := method
			if mfa {
				name += "/totp"
			}
			for _, delivery := range []string{"inline", "inline_get", "route"} {
				routed := delivery == "route"
				t.Run(name+"/"+delivery, func(t *testing.T) {
					session := newFakeOpenAILoginHTTPSession(t)
					client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
					var posts []string
					var events []service.OpenAILoginFlowLogEvent
					ctx := service.WithOpenAILoginFlowLogger(context.Background(), service.OpenAILoginFlowLoggerFunc(func(_ context.Context, event service.OpenAILoginFlowLogEvent) { events = append(events, event) }))
					consentGETs := 0
					session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
						if routed && req.URL == openAILoginAuthOrigin+"/sign-in-with-chatgpt/consent" {
							consentGETs++
							require.Equal(t, openAILoginToOAuthWorkspaceSelectURL, req.Headers.Get("Referer"))
							fixture := siwcFixtureConsent(true)
							resource := openAILoginAnyMap(openAILoginAnyMap(fixture["oai-client-auth-session"])["oauth_resource_consent"])
							siwcFixtureSetNonIdentityScopes(resource)
							return fakeOpenAILoginJSONResponse(req.URL, 200, fixture), nil
						}
						require.Equal(t, siwcFixtureAuthURL, req.URL, "POST results must be inspected before a continuation GET")
						page := "login_password"
						if method == "email" {
							page = "email_otp_verification"
						}
						return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": page}, "oai-client-auth-session": map[string]any{"openai_client_id": "dynamic_agent_client"}}), nil
					}
					workspace := func() map[string]any {
						return map[string]any{"page": map[string]any{"type": "workspace", "payload": map[string]any{"workspaces": []any{map[string]any{"id": "synthetic-personal", "kind": "personal"}, map[string]any{"id": "synthetic-org", "kind": "organization"}}}}, "oai-client-auth-session": map[string]any{"openai_client_id": "synthetic-issued-client"}}
					}
					session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
						posts = append(posts, req.URL)
						switch req.URL {
						case openAILoginToOAuthPasswordVerifyURL, openAIAuthEmailOTPValidateURL:
							if mfa {
								return fakeOpenAILoginJSONResponse(req.URL, 200, openAITOTPSelectedFactorFixture()), nil
							}
							return fakeOpenAILoginJSONResponse(req.URL, 200, workspace()), nil
						case openAILoginAuthOrigin + "/api/accounts/mfa/verify":
							require.True(t, mfa)
							return fakeOpenAILoginJSONResponse(req.URL, 200, workspace()), nil
						case openAILoginToOAuthWorkspaceSelectURL:
							require.Equal(t, map[string]any{"workspace_id": "synthetic-org"}, req.JSON)
							if routed {
								return fakeOpenAILoginJSONResponse(req.URL, 200, siwcFixtureConsentRoute()), nil
							}
							fixture := siwcFixtureConsent(true)
							if delivery == "inline_get" {
								fixture["method"] = "GET"
							}
							return fakeOpenAILoginJSONResponse(req.URL, 200, fixture), nil
						case openAILoginSIWCDynamicGrantURL:
							require.Equal(t, map[string]any{"auth_session_id": "synthetic-auth-session", "agent_name": "Synthetic App"}, req.JSON)
							return fakeOpenAILoginJSONResponse(req.URL, 200, siwcFixtureExternal(siwcFixtureCallback)), nil
						default:
							t.Fatalf("unexpected POST %s", req.URL)
							return nil, nil
						}
					}
					input := siwcFixtureInput()
					if method == "password" {
						input.LoginMethod = service.OpenAILoginMethodPasswordTOTP
					}
					selector := &fakeOpenAIWorkspaceSelector{selectedID: "synthetic-org"}
					input.WorkspaceSelector = selector
					result, err := client.AuthorizeOAuthFromLoginSession(ctx, input)
					require.NoError(t, err)
					require.Equal(t, siwcFixtureCallback, result.RedirectURL)
					require.Equal(t, []string{"synthetic-issued-client"}, result.CandidateClientIDs)
					require.Len(t, selector.options, 2)
					if routed {
						require.Equal(t, 1, consentGETs)
					} else {
						require.Zero(t, consentGETs)
					}
					require.NotContains(t, posts, openAILoginSIWCAvailabilityURL)
					require.NotContains(t, posts, openAILoginToOAuthConsentGrantURL)
					encoded, err := json.Marshal(events)
					require.NoError(t, err)
					for _, sensitive := range []string{"synthetic-auth-session", "synthetic-code", "synthetic-password", siwcFixtureCallback} {
						require.NotContains(t, string(encoded), sensitive)
					}
				})
			}
		}
	}
}

func TestOpenAILoginSIWCWorkspaceConsentRouteFailures(t *testing.T) {
	for _, failure := range []string{"html", "html_callback", "script", "loop", "host", "relative", "path", "userinfo", "fragment", "query", "conflicting_url", "redirect", "redirect_loop", "response_host", "get_continuation", "get_callback", "client", "session", "cookie_session", "cookie_context", "unknown_scope", "missing_permissions", "other_page", "non_get_method", "upstream_failure"} {
		t.Run(failure, func(t *testing.T) {
			session := newFakeOpenAILoginHTTPSession(t)
			consentGETs := 0
			session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				if req.URL == siwcFixtureAuthURL {
					return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": "workspace", "payload": map[string]any{"workspaces": []any{map[string]any{"id": "synthetic-org"}}}}}), nil
				}
				require.Equal(t, openAILoginAuthOrigin+"/sign-in-with-chatgpt/consent", req.URL, "untrusted destinations must never be requested")
				consentGETs++
				require.Equal(t, 1, consentGETs, "a routing response must only be fetched once")
				fixture := siwcFixtureConsent(false)
				metadata := openAILoginAnyMap(fixture["oai-client-auth-session"])
				resource := openAILoginAnyMap(metadata["oauth_resource_consent"])
				switch failure {
				case "html", "html_callback", "script":
					body := "<html><body>Consent</body></html>"
					if failure == "html_callback" {
						body = "<html><script>window.location='" + siwcFixtureCallback + "';</script></html>"
					}
					if failure == "script" {
						encoded, err := json.Marshal(fixture)
						require.NoError(t, err)
						body = "<html><script>window.syntheticConsent=" + string(encoded) + ";</script></html>"
					}
					return &openAILoginHTTPResponse{StatusCode: 200, URL: req.URL, Body: body}, nil
				case "loop":
					fixture = siwcFixtureConsentRoute()
				case "redirect", "redirect_loop":
					target := "https://example.test/consent"
					if failure == "redirect_loop" {
						target = req.URL
					}
					return &openAILoginHTTPResponse{StatusCode: 302, URL: req.URL, Headers: http.Header{"Location": []string{target}}}, nil
				case "response_host":
					return fakeOpenAILoginJSONResponse("https://example.test/consent", 200, fixture), nil
				case "get_continuation":
					fixture["continue_url"] = "https://example.test/consent"
				case "get_callback":
					fixture["continue_url"] = siwcFixtureCallback
				case "client":
					metadata["openai_client_id"] = "synthetic-other-client"
				case "cookie_session":
					session.SetCookie(openAILoginHTTPCookie{Name: "oai-client-auth-session", Domain: "auth.openai.com", Path: "/", Value: fakeOpenAIAuthSessionCookieValue(t, map[string]any{"session_id": "synthetic-other-session"})})
				case "cookie_context":
					openAILoginAnyMap(resource["selection"])["context"] = "synthetic-other-context"
				case "unknown_scope":
					openAILoginAnyMap(resource["permissions"].([]any)[1])["scopes"] = []any{"synthetic-sensitive-scope"}
				case "missing_permissions":
					delete(resource, "permissions")
				case "other_page":
					openAILoginAnyMap(fixture["page"])["type"] = "consent"
				case "upstream_failure":
					return fakeOpenAILoginJSONResponse(req.URL, 503, map[string]any{}), nil
				}
				return fakeOpenAILoginJSONResponse(req.URL, 200, fixture), nil
			}
			session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				require.Equal(t, openAILoginToOAuthWorkspaceSelectURL, req.URL, "invalid consent state must not submit availability or grant")
				fixture := siwcFixtureConsentRoute()
				switch failure {
				case "host":
					fixture["continue_url"] = "https://auth.openai.com.example.test/sign-in-with-chatgpt/consent"
				case "relative":
					fixture["continue_url"] = "//example.test/sign-in-with-chatgpt/consent"
				case "path":
					fixture["continue_url"] = "https://auth.openai.com/other/consent"
				case "userinfo":
					fixture["continue_url"] = "https://synthetic-user@auth.openai.com/sign-in-with-chatgpt/consent"
				case "fragment":
					fixture["continue_url"] = "https://auth.openai.com/sign-in-with-chatgpt/consent#synthetic-fragment"
				case "query":
					fixture["continue_url"] = "https://auth.openai.com/sign-in-with-chatgpt/consent?state=synthetic-other-state&client_id=synthetic-other-client&code_challenge=synthetic-other-pkce"
				case "conflicting_url":
					openAILoginAnyMap(fixture["page"])["payload"] = map[string]any{"url": "https://example.test/consent"}
				case "non_get_method":
					fixture["method"] = "POST"
				case "session":
					fixture["oai-client-auth-session"] = map[string]any{"session_id": "synthetic-before-session"}
				case "cookie_session":
					session.SetCookie(openAILoginHTTPCookie{Name: "oai-client-auth-session", Domain: "auth.openai.com", Path: "/", Value: fakeOpenAIAuthSessionCookieValue(t, map[string]any{"session_id": "synthetic-auth-session"})})
				case "cookie_context":
					session.SetCookie(openAILoginHTTPCookie{Name: "oai-client-auth-session", Domain: "auth.openai.com", Path: "/", Value: fakeOpenAIAuthSessionCookieValue(t, openAILoginAnyMap(siwcFixtureConsent(false)["oai-client-auth-session"]))})
				}
				return fakeOpenAILoginJSONResponse(req.URL, 200, fixture), nil
			}
			input := siwcFixtureInput()
			input.ClientID = "synthetic-issued-client"
			result, err := (&openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}).AuthorizeOAuthFromLoginSession(context.Background(), input)
			require.Nil(t, result)
			reason := "OPENAI_SIWC_MANUAL_AUTH_REQUIRED"
			if failure == "upstream_failure" {
				reason = service.OpenAILoginToOAuthAuthorizationFailedReason
			}
			require.Equal(t, reason, infraerrors.Reason(err))
			require.NotContains(t, err.Error(), "synthetic-")
			switch failure {
			case "host", "relative", "path", "userinfo", "fragment", "query", "conflicting_url", "non_get_method":
				require.Zero(t, consentGETs)
			default:
				require.Equal(t, 1, consentGETs)
			}
		})
	}
}

func TestOpenAILoginSIWCWorkspaceRouteCookieConsistency(t *testing.T) {
	for _, mutation := range []string{"unchanged", "refreshed", "context", "metadata_context", "permissions", "identity_scopes", "partial_route_metadata_context", "json_unchanged_cookie_context", "get_method_post", "get_method_invalid", "method_post", "method_missing", "method_invalid", "method_post_bad_target", "method_get_bad_target", "inline", "inline_without_continuation", "inline_query", "inline_cross_host"} {
		t.Run(mutation, func(t *testing.T) {
			session := newFakeOpenAILoginHTTPSession(t)
			var effectiveResource map[string]any
			consentGETs, availabilityPOSTs, grantPOSTs := 0, 0, 0
			setMetadataCookie := func(metadata map[string]any) {
				session.SetCookie(openAILoginHTTPCookie{Name: "oai-client-auth-session", Domain: "auth.openai.com", Path: "/", Value: fakeOpenAIAuthSessionCookieValue(t, metadata)})
			}
			session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				if req.URL == siwcFixtureAuthURL {
					return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": "workspace", "payload": map[string]any{"workspaces": []any{map[string]any{"id": "synthetic-org"}}}}}), nil
				}
				require.Equal(t, openAILoginAuthOrigin+"/sign-in-with-chatgpt/consent", req.URL)
				consentGETs++
				metadata := openAILoginAnyMap(siwcFixtureConsent(false)["oai-client-auth-session"])
				resource := openAILoginAnyMap(metadata["oauth_resource_consent"])
				switch mutation {
				case "get_method_post", "get_method_invalid":
					fixture := siwcFixtureConsentRoute()
					fixture["method"] = "POST"
					if mutation == "get_method_invalid" {
						fixture["method"] = 1
					}
					return fakeOpenAILoginJSONResponse(req.URL, 200, fixture), nil
				case "refreshed":
					metadata["synthetic_refresh_marker"] = true
				case "context", "partial_route_metadata_context", "json_unchanged_cookie_context":
					openAILoginAnyMap(resource["selection"])["context"] = "synthetic-updated-context"
				case "metadata_context":
					metadata["context"] = "synthetic-updated-context"
				case "permissions":
					resource["permissions"] = resource["permissions"].([]any)[:3]
					openAILoginAnyMap(resource["selection"])["required_permissions"] = []any{"identity", "resource_invoke", "chatgpt_allowance"}
				case "identity_scopes":
					openAILoginAnyMap(resource["permissions"].([]any)[0])["scopes"] = []any{"openid"}
				}
				if mutation != "unchanged" {
					setMetadataCookie(metadata)
				}
				if mutation == "json_unchanged_cookie_context" {
					return fakeOpenAILoginJSONResponse(req.URL, 200, siwcFixtureConsent(false)), nil
				}
				effectiveResource = resource
				return &openAILoginHTTPResponse{StatusCode: 200, URL: req.URL, Body: "<html><body>Consent</body></html>"}, nil
			}
			session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				switch req.URL {
				case openAILoginToOAuthWorkspaceSelectURL:
					metadata := openAILoginAnyMap(siwcFixtureConsent(false)["oai-client-auth-session"])
					setMetadataCookie(metadata)
					effectiveResource = openAILoginAnyMap(metadata["oauth_resource_consent"])
					fixture := siwcFixtureConsentRoute()
					switch mutation {
					case "method_post", "method_post_bad_target":
						fixture["method"] = "POST"
					case "method_missing":
						delete(fixture, "method")
					case "method_invalid":
						fixture["method"] = 1
					case "partial_route_metadata_context":
						fixture["oai-client-auth-session"] = map[string]any{"session_id": "synthetic-auth-session", "openai_client_id": "synthetic-issued-client"}
					case "inline", "inline_without_continuation", "inline_query", "inline_cross_host":
						fixture = siwcFixtureConsent(false)
						switch mutation {
						case "inline_without_continuation":
							delete(fixture, "continue_url")
						case "inline_query":
							fixture["continue_url"] = openAILoginAuthOrigin + "/sign-in-with-chatgpt/consent?foo=bar"
						case "inline_cross_host":
							fixture["continue_url"] = "https://example.test/consent"
						}
					}
					if strings.HasSuffix(mutation, "bad_target") {
						fixture["continue_url"] = "https://example.test/consent"
					}
					return fakeOpenAILoginJSONResponse(req.URL, 200, fixture), nil
				case openAILoginSIWCAvailabilityURL:
					availabilityPOSTs++
					selection := openAILoginAnyMap(effectiveResource["selection"])
					require.Equal(t, map[string]any{"auth_session_id": "synthetic-auth-session", "context": selection["context"]}, req.JSON)
					entries := []any{}
					for _, kind := range selection["required_permissions"].([]any) {
						entries = append(entries, map[string]any{"kind": kind, "availability": "available"})
					}
					return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"oauth_consent_availability": map[string]any{"context": selection["context"], "permissions": entries}}), nil
				case openAILoginToOAuthConsentGrantURL:
					grantPOSTs++
					return fakeOpenAILoginJSONResponse(req.URL, 200, siwcFixtureExternal(siwcFixtureCallback)), nil
				default:
					t.Fatalf("unexpected POST %s", req.URL)
					return nil, nil
				}
			}
			input := siwcFixtureInput()
			input.ClientID = "synthetic-issued-client"
			result, err := (&openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}).AuthorizeOAuthFromLoginSession(context.Background(), input)
			allowed := mutation == "unchanged" || mutation == "refreshed" || mutation == "json_unchanged_cookie_context" || mutation == "inline" || mutation == "inline_without_continuation" || mutation == "inline_query"
			if allowed {
				require.NoError(t, err)
				require.Equal(t, siwcFixtureCallback, result.RedirectURL)
				require.Equal(t, 1, availabilityPOSTs)
				require.Equal(t, 1, grantPOSTs)
			} else {
				require.Equal(t, "OPENAI_SIWC_MANUAL_AUTH_REQUIRED", infraerrors.Reason(err))
				require.Nil(t, result)
				require.Zero(t, availabilityPOSTs)
				require.Zero(t, grantPOSTs)
			}
			if strings.HasPrefix(mutation, "method_") || strings.HasPrefix(mutation, "inline") {
				require.Zero(t, consentGETs)
			} else {
				require.Equal(t, 1, consentGETs)
			}
		})
	}
}

func TestOpenAILoginSIWCNonIdentityScopeStructures(t *testing.T) {
	for _, kind := range []string{"resource_invoke", "chatgpt_allowance", "offline_access"} {
		scope := siwcFixtureScopeForKind(kind)
		for _, tc := range []struct {
			name    string
			value   any
			allowed bool
		}{
			{"missing", nil, true},
			{"null", nil, true},
			{"empty_array", []any{}, true},
			{"empty_typed_array", []string{}, true},
			{"known_scope_array", []any{scope}, true},
			{"typed_array", []string{scope}, true},
			{"unknown_scope_array", []any{"synthetic-unknown-scope"}, false},
			{"mixed_known_unknown", []any{scope, "synthetic-unknown-scope"}, false},
			{"mixed_types", []any{scope, float64(1)}, false},
			{"non_string", []any{float64(1)}, false},
			{"empty_element", []any{""}, false},
			{"duplicate", []any{scope, scope}, false},
			{"leading_space", []any{" " + scope}, false},
			{"trailing_space", []any{scope + " "}, false},
			{"object", map[string]any{"synthetic-private": "synthetic-sensitive-value"}, false},
			{"empty_object", map[string]any{}, false},
			{"empty_string", "", false},
			{"string", scope, false},
			{"boolean", false, false},
			{"number", float64(0), false},
		} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				resource := siwcFixtureResource(2)
				for _, raw := range resource["permissions"].([]any) {
					permission := openAILoginAnyMap(raw)
					if permission["kind"] == kind && tc.name != "missing" {
						permission["scopes"] = tc.value
					}
				}
				kinds, err := openAILoginSIWCPermissions(resource)
				if tc.allowed {
					require.NoError(t, err)
					require.Equal(t, []string{"identity", "resource_invoke", "chatgpt_allowance", "offline_access"}, kinds)
				} else {
					require.Equal(t, "OPENAI_SIWC_MANUAL_AUTH_REQUIRED", infraerrors.Reason(err))
					require.Nil(t, kinds)
					require.NotContains(t, err.Error(), "synthetic-")
				}
			})
		}
	}
}

func TestOpenAILoginSIWCCrossKindScopes(t *testing.T) {
	for _, kind := range []string{"resource_invoke", "chatgpt_allowance", "offline_access"} {
		for _, otherKind := range []string{"resource_invoke", "chatgpt_allowance", "offline_access"} {
			if kind == otherKind {
				continue
			}
			t.Run(kind+"/"+otherKind, func(t *testing.T) {
				resource := siwcFixtureResource(2)
				for _, raw := range resource["permissions"].([]any) {
					permission := openAILoginAnyMap(raw)
					if permission["kind"] == kind {
						permission["scopes"] = []any{siwcFixtureScopeForKind(otherKind)}
					}
				}
				kinds, err := openAILoginSIWCPermissions(resource)
				require.Nil(t, kinds)
				require.Equal(t, "OPENAI_SIWC_MANUAL_AUTH_REQUIRED", infraerrors.Reason(err))
			})
		}
	}
}

func TestOpenAILoginSIWCSameNonIdentityPermissionScopes(t *testing.T) {
	for _, kind := range []string{"resource_invoke", "chatgpt_allowance", "offline_access"} {
		resourceWithScopes := func(form string) map[string]any {
			resource := siwcFixtureResource(2)
			for _, raw := range resource["permissions"].([]any) {
				permission := openAILoginAnyMap(raw)
				if permission["kind"] != kind {
					continue
				}
				switch form {
				case "null":
					permission["scopes"] = nil
				case "empty":
					permission["scopes"] = []any{}
				case "nonempty":
					permission["scopes"] = []any{siwcFixtureScopeForKind(kind)}
				}
			}
			return resource
		}
		for _, left := range []string{"missing", "null", "empty", "nonempty"} {
			for _, right := range []string{"missing", "null", "empty", "nonempty"} {
				t.Run(kind+"/"+left+"/"+right, func(t *testing.T) {
					require.Equal(t, (left == "nonempty") == (right == "nonempty"), openAILoginSIWCSamePermissionScopes(resourceWithScopes(left), resourceWithScopes(right)))
				})
			}
		}
	}
}

func TestOpenAILoginSIWCNonIdentityScopeStateConsistency(t *testing.T) {
	for _, kind := range []string{"resource_invoke", "chatgpt_allowance", "offline_access"} {
		for _, stage := range []string{"get_json", "get_cookie", "availability", "grant"} {
			for _, change := range []string{"add", "remove", "matching", "empty_equivalent"} {
				t.Run(kind+"/"+stage+"/"+change, func(t *testing.T) {
					sourceScoped := change == "remove" || change == "matching"
					returnedScoped := change == "add" || change == "matching"
					metadataForScopes := func(scoped, returned bool) map[string]any {
						metadata := openAILoginAnyMap(siwcFixtureConsent(false)["oai-client-auth-session"])
						resource := openAILoginAnyMap(metadata["oauth_resource_consent"])
						siwcFixtureSetNonIdentityScopes(resource)
						for _, raw := range resource["permissions"].([]any) {
							permission := openAILoginAnyMap(raw)
							if permission["kind"] != kind || scoped {
								continue
							}
							delete(permission, "scopes")
							if returned && change == "empty_equivalent" {
								permission["scopes"] = []any{}
							}
						}
						return metadata
					}
					session := newFakeOpenAILoginHTTPSession(t)
					setCookie := func(metadata map[string]any) {
						session.SetCookie(openAILoginHTTPCookie{Name: "oai-client-auth-session", Domain: "auth.openai.com", Path: "/", Value: fakeOpenAIAuthSessionCookieValue(t, metadata)})
					}
					consentGETs, availabilityPOSTs, grantPOSTs := 0, 0, 0
					session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
						if req.URL == siwcFixtureAuthURL {
							return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": "workspace", "payload": map[string]any{"workspaces": []any{map[string]any{"id": "synthetic-org"}}}}}), nil
						}
						require.Equal(t, openAILoginAuthOrigin+"/sign-in-with-chatgpt/consent", req.URL)
						consentGETs++
						metadata := metadataForScopes(sourceScoped, false)
						if stage == "get_json" || stage == "get_cookie" {
							metadata = metadataForScopes(returnedScoped, true)
						}
						if stage == "get_cookie" {
							setCookie(metadata)
							return &openAILoginHTTPResponse{StatusCode: 200, URL: req.URL, Body: "<html><body>Consent</body></html>"}, nil
						}
						fixture := siwcFixtureConsent(false)
						fixture["oai-client-auth-session"] = metadata
						return fakeOpenAILoginJSONResponse(req.URL, 200, fixture), nil
					}
					session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
						switch req.URL {
						case openAILoginToOAuthWorkspaceSelectURL:
							setCookie(metadataForScopes(sourceScoped, false))
							return fakeOpenAILoginJSONResponse(req.URL, 200, siwcFixtureConsentRoute()), nil
						case openAILoginSIWCAvailabilityURL:
							availabilityPOSTs++
							metadata := metadataForScopes(sourceScoped, false)
							if stage == "availability" {
								metadata = metadataForScopes(returnedScoped, true)
							}
							entries := []any{}
							for _, permissionKind := range []string{"identity", "resource_invoke", "chatgpt_allowance", "offline_access"} {
								entries = append(entries, map[string]any{"kind": permissionKind, "availability": "available"})
							}
							metadata["oauth_consent_availability"] = map[string]any{"context": "synthetic-opaque-context", "permissions": entries}
							return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"oai-client-auth-session": metadata}), nil
						case openAILoginToOAuthConsentGrantURL:
							grantPOSTs++
							require.Equal(t, map[string]any{"auth_session_id": "synthetic-auth-session", "permission_selection": map[string]any{"context": "synthetic-opaque-context", "selected_permissions": []string{"identity", "resource_invoke", "chatgpt_allowance", "offline_access"}}}, req.JSON)
							metadata := metadataForScopes(sourceScoped, false)
							if stage == "grant" {
								metadata = metadataForScopes(returnedScoped, true)
							}
							fixture := siwcFixtureExternal(siwcFixtureCallback)
							fixture["oai-client-auth-session"] = metadata
							return fakeOpenAILoginJSONResponse(req.URL, 200, fixture), nil
						default:
							t.Fatalf("unexpected POST %s", req.URL)
							return nil, nil
						}
					}
					input := siwcFixtureInput()
					input.ClientID = "synthetic-issued-client"
					result, err := (&openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}).AuthorizeOAuthFromLoginSession(context.Background(), input)
					require.Equal(t, 1, consentGETs)
					if change == "matching" || change == "empty_equivalent" {
						require.NoError(t, err)
						require.Equal(t, siwcFixtureCallback, result.RedirectURL)
						require.Equal(t, 1, availabilityPOSTs)
						require.Equal(t, 1, grantPOSTs)
					} else {
						require.Equal(t, "OPENAI_SIWC_MANUAL_AUTH_REQUIRED", infraerrors.Reason(err))
						require.Nil(t, result)
						if stage == "get_json" || stage == "get_cookie" {
							require.Zero(t, availabilityPOSTs)
						} else {
							require.Equal(t, 1, availabilityPOSTs)
						}
						if stage == "grant" {
							require.Equal(t, 1, grantPOSTs)
						} else {
							require.Zero(t, grantPOSTs)
						}
					}
				})
			}
		}
	}
}

func TestOpenAILoginSIWCPermissionDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name       string
		permission map[string]any
		metadata   map[string]string
	}{
		{"identity_missing", map[string]any{"kind": "identity"}, map[string]string{"permission_kind": "identity", "scopes_type": "missing"}},
		{"identity_null", map[string]any{"kind": "identity", "scopes": nil}, map[string]string{"permission_kind": "identity", "scopes_type": "null"}},
		{"identity_empty", map[string]any{"kind": "identity", "scopes": []any{}}, map[string]string{"permission_kind": "identity", "scopes_type": "array", "scopes_count": "0", "scopes_element_types": "empty", "scopes_known_count": "0", "scopes_kind_match_count": "0", "scopes_unknown_count": "0", "scopes_non_string_count": "0"}},
		{"identity_unknown", map[string]any{"kind": "identity", "scopes": []any{"synthetic-secret-scope"}}, map[string]string{"permission_kind": "identity", "scopes_type": "array", "scopes_count": "1", "scopes_element_types": "string", "scopes_known_count": "0", "scopes_kind_match_count": "0", "scopes_unknown_count": "1", "scopes_non_string_count": "0"}},
		{"unknown_kind", map[string]any{"kind": "synthetic-secret-kind", "scopes": []any{"synthetic-secret-scope"}}, map[string]string{"permission_kind": "unknown", "scopes_type": "array", "scopes_count": "1", "scopes_element_types": "string", "scopes_known_count": "0", "scopes_kind_match_count": "0", "scopes_unknown_count": "1", "scopes_non_string_count": "0"}},
		{"resource_typed_duplicates", map[string]any{"kind": "resource_invoke", "scopes": []string{"resource.invoke", "resource.invoke"}}, map[string]string{"permission_kind": "resource_invoke", "scopes_type": "array", "scopes_count": "2", "scopes_element_types": "string", "scopes_known_count": "2", "scopes_kind_match_count": "2", "scopes_unknown_count": "0", "scopes_non_string_count": "0"}},
		{"resource_cross_kind", map[string]any{"kind": "resource_invoke", "scopes": []any{"chatgpt.tokens.use.direct"}}, map[string]string{"permission_kind": "resource_invoke", "scopes_type": "array", "scopes_count": "1", "scopes_element_types": "string", "scopes_known_count": "1", "scopes_kind_match_count": "0", "scopes_unknown_count": "0", "scopes_non_string_count": "0"}},
		{"resource_mixed", map[string]any{"kind": "resource_invoke", "scopes": []any{"resource.invoke", "synthetic-secret-scope", false, map[string]any{"synthetic-secret-key": "synthetic-secret-value"}}}, map[string]string{"permission_kind": "resource_invoke", "scopes_type": "array", "scopes_count": "4", "scopes_element_types": "mixed", "scopes_known_count": "1", "scopes_kind_match_count": "1", "scopes_unknown_count": "1", "scopes_non_string_count": "2"}},
		{"resource_non_string", map[string]any{"kind": "resource_invoke", "scopes": []any{map[string]any{"synthetic-secret-key": "synthetic-secret-value"}}}, map[string]string{"permission_kind": "resource_invoke", "scopes_type": "array", "scopes_count": "1", "scopes_element_types": "non_string", "scopes_known_count": "0", "scopes_kind_match_count": "0", "scopes_unknown_count": "0", "scopes_non_string_count": "1"}},
		{"resource_object", map[string]any{"kind": "resource_invoke", "scopes": map[string]any{"synthetic-secret-key": "synthetic-secret-value"}}, map[string]string{"permission_kind": "resource_invoke", "scopes_type": "object"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resource := siwcFixtureResource(2)
			resource["permissions"] = []any{tc.permission}
			_, err := openAILoginSIWCPermissions(resource)
			var appErr *infraerrors.ApplicationError
			require.ErrorAs(t, err, &appErr)
			require.Equal(t, tc.metadata, appErr.Metadata)
			require.NotContains(t, err.Error(), "synthetic-")
			encoded, marshalErr := json.Marshal(appErr)
			require.NoError(t, marshalErr)
			require.NotContains(t, string(encoded), "synthetic-")
			require.NotContains(t, string(encoded), "resource.invoke")
			require.NotContains(t, string(encoded), "chatgpt.tokens.use.direct")
		})
	}
}

func TestOpenAILoginSIWCResourceConsent(t *testing.T) {
	for _, source := range []string{"inline", "route_json", "route_cookie"} {
		for _, failure := range []string{"", "missing_availability", "context", "session", "cookie_session", "client", "unavailable", "unknown_permission", "changed_permissions", "changed_identity_scopes"} {
			t.Run(source+"/"+failure, func(t *testing.T) {
				session := newFakeOpenAILoginHTTPSession(t)
				client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
				consentGETs := 0
				session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
					if source != "inline" && req.URL == siwcFixtureAuthURL {
						return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": "workspace", "payload": map[string]any{"workspaces": []any{map[string]any{"id": "synthetic-org"}}}}}), nil
					}
					if source == "inline" {
						require.Equal(t, siwcFixtureAuthURL, req.URL)
					} else {
						require.Equal(t, openAILoginAuthOrigin+"/sign-in-with-chatgpt/consent", req.URL)
						consentGETs++
					}
					fixture := siwcFixtureConsent(false)
					if source != "inline" {
						resource := openAILoginAnyMap(openAILoginAnyMap(fixture["oai-client-auth-session"])["oauth_resource_consent"])
						siwcFixtureSetNonIdentityScopes(resource)
					}
					if failure == "unknown_permission" {
						resource := openAILoginAnyMap(openAILoginAnyMap(fixture["oai-client-auth-session"])["oauth_resource_consent"])
						resource["permissions"] = append(resource["permissions"].([]any), map[string]any{"kind": "synthetic_unknown"})
					}
					if source == "route_cookie" {
						session.SetCookie(openAILoginHTTPCookie{Name: "oai-client-auth-session", Domain: "auth.openai.com", Path: "/", Value: fakeOpenAIAuthSessionCookieValue(t, openAILoginAnyMap(fixture["oai-client-auth-session"]))})
						return &openAILoginHTTPResponse{StatusCode: 200, URL: req.URL, Body: "<html><body>Consent</body></html>"}, nil
					}
					return fakeOpenAILoginJSONResponse(req.URL, 200, fixture), nil
				}
				var posts []string
				session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
					posts = append(posts, req.URL)
					switch req.URL {
					case openAILoginToOAuthWorkspaceSelectURL:
						require.NotEqual(t, "inline", source)
						return fakeOpenAILoginJSONResponse(req.URL, 200, siwcFixtureConsentRoute()), nil
					case openAILoginSIWCAvailabilityURL:
						require.Equal(t, map[string]any{"auth_session_id": "synthetic-auth-session", "context": "synthetic-opaque-context"}, req.JSON)
						if failure == "missing_availability" {
							return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{}), nil
						}
						contextValue := "synthetic-opaque-context"
						if failure == "context" {
							contextValue = "synthetic-different-context"
						}
						entries := []any{}
						for _, kind := range []string{"identity", "resource_invoke", "chatgpt_allowance", "offline_access"} {
							state := "available"
							if failure == "unavailable" && kind == "resource_invoke" {
								state = "unavailable"
							}
							entries = append(entries, map[string]any{"kind": kind, "availability": state})
						}
						metadata := map[string]any{"session_id": "synthetic-auth-session", "openai_client_id": "synthetic-issued-client", "oauth_consent_availability": map[string]any{"context": contextValue, "permissions": entries, "receipt_checked": true}}
						if failure == "session" {
							metadata["session_id"] = "synthetic-other-auth-session"
						}
						if failure == "cookie_session" {
							session.SetCookie(openAILoginHTTPCookie{Name: "oai-client-auth-session", Domain: "auth.openai.com", Path: "/", Value: fakeOpenAIAuthSessionCookieValue(t, map[string]any{"session_id": "synthetic-other-auth-session"})})
						}
						if failure == "client" {
							metadata["openai_client_id"] = "synthetic-other-client"
						}
						if failure == "changed_identity_scopes" {
							r := openAILoginAnyMap(openAILoginAnyMap(siwcFixtureConsent(false)["oai-client-auth-session"])["oauth_resource_consent"])
							openAILoginAnyMap(r["permissions"].([]any)[0])["scopes"] = []any{"openid"}
							metadata["oauth_resource_consent"] = r
						}
						if failure == "changed_permissions" {
							r := siwcFixtureResource(2)
							r["permissions"] = []any{map[string]any{"kind": "offline_access"}}
							r["selection"] = map[string]any{"context": contextValue}
							metadata["oauth_resource_consent"] = r
						}
						return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"oai-client-auth-session": metadata}), nil
					case openAILoginToOAuthConsentGrantURL:
						require.Equal(t, map[string]any{"auth_session_id": "synthetic-auth-session", "permission_selection": map[string]any{"context": "synthetic-opaque-context", "selected_permissions": []string{"identity", "resource_invoke", "chatgpt_allowance", "offline_access"}}}, req.JSON)
						return fakeOpenAILoginJSONResponse(req.URL, 200, siwcFixtureExternal(strings.ReplaceAll(siwcFixtureCallback, "&client_id=synthetic-issued-client", ""))), nil
					default:
						t.Fatalf("unexpected POST %s", req.URL)
						return nil, nil
					}
				}
				input := siwcFixtureInput()
				input.ClientID = "synthetic-issued-client"
				result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), input)
				if failure != "" {
					require.Error(t, err)
					require.Nil(t, result)
					require.NotContains(t, posts, openAILoginToOAuthConsentGrantURL)
				} else {
					require.NoError(t, err)
					require.Contains(t, result.RedirectURL, "synthetic-code")
					require.NotContains(t, result.RedirectURL, "client_id")
				}
				require.NotContains(t, posts, openAILoginSIWCDynamicGrantURL)
				if source == "inline" {
					require.Zero(t, consentGETs)
				} else {
					require.Equal(t, 1, consentGETs)
				}
			})
		}
	}
}

func TestOpenAILoginSIWCResourceGrantMetadataConsistency(t *testing.T) {
	for _, mutation := range []string{"omitted", "matching", "context", "top_context", "metadata_context", "resource", "version", "client", "kinds", "scopes", "required", "malformed"} {
		t.Run(mutation, func(t *testing.T) {
			session := newFakeOpenAILoginHTTPSession(t)
			session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				require.Equal(t, siwcFixtureAuthURL, req.URL, "callbacks must not be requested")
				return fakeOpenAILoginJSONResponse(req.URL, 200, siwcFixtureConsent(false)), nil
			}
			var posts []string
			session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				posts = append(posts, req.URL)
				switch req.URL {
				case openAILoginSIWCAvailabilityURL:
					permissions := []any{}
					for _, kind := range []string{"identity", "resource_invoke", "chatgpt_allowance", "offline_access"} {
						permissions = append(permissions, map[string]any{"kind": kind, "availability": "available"})
					}
					return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"oauth_consent_availability": map[string]any{"context": "synthetic-opaque-context", "permissions": permissions}}), nil
				case openAILoginToOAuthConsentGrantURL:
					fixture := siwcFixtureExternal(strings.ReplaceAll(siwcFixtureCallback, "&client_id=synthetic-issued-client", ""))
					if mutation != "omitted" {
						metadata := openAILoginAnyMap(siwcFixtureConsent(false)["oai-client-auth-session"])
						resource := openAILoginAnyMap(metadata["oauth_resource_consent"])
						selection := openAILoginAnyMap(resource["selection"])
						switch mutation {
						case "context":
							selection["context"] = "synthetic-other-context"
						case "top_context":
							fixture["context"] = "synthetic-other-context"
						case "metadata_context":
							metadata["context"] = "synthetic-other-context"
						case "resource":
							resource["resource"] = "https://example.test/unsupported"
						case "version":
							resource["version"] = 1
						case "client":
							resource["client_id"] = "synthetic-other-client"
						case "kinds":
							resource["permissions"] = resource["permissions"].([]any)[:3]
						case "scopes":
							openAILoginAnyMap(resource["permissions"].([]any)[0])["scopes"] = []any{"openid"}
						case "required":
							selection["required_permissions"] = []any{"identity"}
						case "malformed":
							metadata["oauth_resource_consent"] = nil
						}
						fixture["oai-client-auth-session"] = metadata
					}
					return fakeOpenAILoginJSONResponse(req.URL, 200, fixture), nil
				default:
					t.Fatalf("unexpected POST %s", req.URL)
					return nil, nil
				}
			}
			input := siwcFixtureInput()
			input.ClientID = "synthetic-issued-client"
			client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
			result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), input)
			if mutation == "omitted" || mutation == "matching" {
				require.NoError(t, err)
				require.Contains(t, result.RedirectURL, "synthetic-code")
			} else {
				require.Equal(t, "OPENAI_SIWC_MANUAL_AUTH_REQUIRED", infraerrors.Reason(err))
				require.Nil(t, result, "changed grant metadata must not complete authorization")
			}
			require.Equal(t, []string{openAILoginSIWCAvailabilityURL, openAILoginToOAuthConsentGrantURL}, posts)
		})
	}
}

func TestOpenAILoginSIWCMetadataAndCallbackFailures(t *testing.T) {
	for _, failure := range []string{"client", "version", "resource", "app_name", "cookie_session", "callback_conflict", "callback_missing_client", "callback_wrong_client", "callback_duplicate", "session_selection"} {
		t.Run(failure, func(t *testing.T) {
			session := newFakeOpenAILoginHTTPSession(t)
			client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
			session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				require.Equal(t, siwcFixtureAuthURL, req.URL)
				fixture := siwcFixtureConsent(true)
				metadata := openAILoginAnyMap(fixture["oai-client-auth-session"])
				registration := openAILoginAnyMap(metadata["pending_agent_registration"])
				switch failure {
				case "client":
					registration["client_id"] = "synthetic-other-client"
				case "version":
					registration["version"] = 3
				case "resource":
					openAILoginAnyMap(metadata["oauth_resource_consent"])["resource"] = "https://example.test/unsupported"
				case "app_name":
					registration["agent_name_hint"] = "Other App"
				case "cookie_session":
					session.SetCookie(openAILoginHTTPCookie{Name: "oai-client-auth-session", Domain: "auth.openai.com", Path: "/", Value: fakeOpenAIAuthSessionCookieValue(t, map[string]any{"session_id": "synthetic-other-auth-session"})})
				case "session_selection":
					fixture = map[string]any{"page": map[string]any{"type": "session_selection"}, "continue_url": "https://auth.openai.com/sign-in-with-chatgpt/consent"}
				}
				return fakeOpenAILoginJSONResponse(req.URL, 200, fixture), nil
			}
			posts := 0
			session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				posts++
				require.Equal(t, openAILoginSIWCDynamicGrantURL, req.URL)
				callback := siwcFixtureCallback
				if failure == "callback_missing_client" {
					callback = strings.ReplaceAll(callback, "&client_id=synthetic-issued-client", "")
				}
				if failure == "callback_wrong_client" {
					callback = strings.ReplaceAll(callback, "synthetic-issued-client", "synthetic-other-client")
				}
				if failure == "callback_duplicate" {
					callback += "&state=synthetic-state"
				}
				fixture := siwcFixtureExternal(callback)
				if failure == "callback_conflict" {
					openAILoginSIWCPagePayload(fakeOpenAILoginJSONResponse(req.URL, 200, fixture))["url"] = callback + "&scope=extra"
				}
				return fakeOpenAILoginJSONResponse(req.URL, 200, fixture), nil
			}
			result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), siwcFixtureInput())
			require.Error(t, err)
			require.Nil(t, result)
			if !strings.HasPrefix(failure, "callback_") {
				require.Zero(t, posts)
			}
		})
	}
}

func TestOpenAILoginSIWCExplicitEmptyWorkspaceAndInvalidChoice(t *testing.T) {
	for _, empty := range []bool{true, false} {
		t.Run(map[bool]string{true: "empty", false: "invalid_choice"}[empty], func(t *testing.T) {
			session := newFakeOpenAILoginHTTPSession(t)
			session.SetCookie(openAILoginHTTPCookie{Name: "oai-client-auth-session", Domain: "auth.openai.com", Path: "/", Value: fakeOpenAIAuthSessionCookieValue(t, map[string]any{"workspaces": []any{map[string]any{"id": "synthetic-old-cookie-workspace"}}})})
			session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				options := []any{}
				if !empty {
					options = append(options, map[string]any{"id": "synthetic-a"}, map[string]any{"id": "synthetic-b"})
				}
				return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": "workspace", "payload": map[string]any{"workspaces": options}}, "oai-client-auth-session": map[string]any{"workspaces": []any{map[string]any{"id": "synthetic-metadata-workspace"}}}}), nil
			}
			session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				t.Fatalf("workspace candidate must be validated before POST %s", req.URL)
				return nil, nil
			}
			input := siwcFixtureInput()
			input.WorkspaceSelector = &fakeOpenAIWorkspaceSelector{selectedID: "synthetic-unlisted"}
			_, err := (&openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}).AuthorizeOAuthFromLoginSession(context.Background(), input)
			require.Equal(t, service.OpenAILoginToOAuthWorkspaceSelectionRequiredReason, infraerrors.Reason(err))
		})
	}
}

func TestOpenAILoginSIWCWorkspaceSubmissionContinuation(t *testing.T) {
	workspacePage := func(id string) map[string]any {
		return map[string]any{"page": map[string]any{"type": "workspace", "payload": map[string]any{
			"workspaces": []any{map[string]any{"id": id}},
		}}}
	}
	const firstWorkspace = "synthetic-personal"
	for _, tc := range []struct {
		name          string
		nextWorkspace string
	}{
		{name: "missing_continuation"},
		{name: "explicit_new_workspace_page", nextWorkspace: "synthetic-org"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := newFakeOpenAILoginHTTPSession(t)
			session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				require.Equal(t, siwcFixtureAuthURL, req.URL)
				return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, workspacePage(firstWorkspace)), nil
			}
			var submissions []any
			session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				require.Equal(t, openAILoginToOAuthWorkspaceSelectURL, req.URL)
				submissions = append(submissions, req.JSON)
				if len(submissions) > 1 {
					return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, siwcFixtureExternal(siwcFixtureCallback)), nil
				}
				reply := map[string]any{}
				if tc.nextWorkspace != "" {
					reply = workspacePage(tc.nextWorkspace)
				}
				return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, reply), nil
			}
			client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
			result, err := client.AuthorizeOAuthFromLoginSession(t.Context(), siwcFixtureInput())
			wantSubmissions := []any{map[string]any{"workspace_id": firstWorkspace}}
			if tc.nextWorkspace == "" {
				require.Nil(t, result)
				require.Equal(t, service.OpenAILoginToOAuthCallbackNotReachedReason, infraerrors.Reason(err))
			} else {
				wantSubmissions = append(wantSubmissions, map[string]any{"workspace_id": tc.nextWorkspace})
				require.NoError(t, err)
				require.Equal(t, siwcFixtureCallback, result.RedirectURL)
			}
			require.Equal(t, wantSubmissions, submissions)
		})
	}
}

func TestOpenAILoginSIWCReturningCallbackWithoutGET(t *testing.T) {
	input := siwcFixtureInput()
	input.ClientID = "synthetic-issued-client"
	input.AuthURL = strings.ReplaceAll(siwcFixtureCallback, "&client_id=synthetic-issued-client", "")
	session := newFakeOpenAILoginHTTPSession(t)
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		t.Fatalf("callback must not be requested: %s", req.URL)
		return nil, nil
	}
	result, err := (&openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}).AuthorizeOAuthFromLoginSession(context.Background(), input)
	require.NoError(t, err)
	require.Equal(t, input.AuthURL, result.RedirectURL)
}

func TestOpenAILoginSIWCOAuthErrorCallbackReachesCommonValidation(t *testing.T) {
	input := siwcFixtureInput()
	input.AuthURL = "http://127.0.0.1:1455/auth/callback?error=3p_login_workspace_scope_denied&state=synthetic-state"
	session := newFakeOpenAILoginHTTPSession(t)
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		t.Fatalf("callback must not be requested: %s", req.URL)
		return nil, nil
	}
	result, err := (&openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}).AuthorizeOAuthFromLoginSession(context.Background(), input)
	require.NoError(t, err)
	require.Equal(t, input.AuthURL, result.RedirectURL)
	require.Empty(t, result.Code)
}

func TestOpenAILoginSIWCFlowNormalization(t *testing.T) {
	for _, tc := range []struct {
		flow  string
		valid bool
	}{
		{"siwc", true}, {"SIWC", true}, {"\u00a0 SIWC\u2003", true}, {"", true}, {"\u2003", true}, {" CODEX ", true}, {"ſiwc", false}, {"siwc-other", false},
	} {
		t.Run(tc.flow, func(t *testing.T) {
			session := newFakeOpenAILoginHTTPSession(t)
			session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				t.Fatalf("callback must not be requested: %s", req.URL)
				return nil, nil
			}
			input := siwcFixtureInput()
			input.OAuthFlow, input.AuthURL = tc.flow, siwcFixtureCallback
			result, err := (&openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}).AuthorizeOAuthFromLoginSession(context.Background(), input)
			if tc.valid {
				require.NoError(t, err)
				require.Equal(t, siwcFixtureCallback, result.RedirectURL)
			} else {
				require.Equal(t, "OPENAI_OAUTH_FLOW_INVALID", infraerrors.Reason(err))
				require.Nil(t, result)
			}
		})
	}
}

func TestOpenAILoginSIWCLogsKeepInteractionAndHideUpstreamState(t *testing.T) {
	payload := map[string]any{
		"session_id":              "synthetic-upstream-session",
		"auth_session_id":         "synthetic-auth-session",
		"context":                 "synthetic-opaque-context",
		"oai-client-auth-session": map[string]any{"session_id": "synthetic-nested-session"},
		"page":                    map[string]any{"type": "external_url", "payload": map[string]any{"url": siwcFixtureCallback}},
		"continue_url":            siwcFixtureCallback,
		"links":                   map[string]string{"callback_url": siwcFixtureCallback},
		"error":                   map[string]any{"code": "3p_login_workspace_scope_denied"},
	}
	payload["urls"] = []string{siwcFixtureCallback}
	response := fakeOpenAILoginJSONResponse(openAILoginSIWCDynamicGrantURL, 200, payload)
	response.Headers.Set("Location", siwcFixtureCallback)
	response.Headers.Set("Set-Cookie", "synthetic-cookie-value")
	encoded, err := json.Marshal(openAILoginFlowResponsePayload(response))
	require.NoError(t, err)
	for _, sensitive := range []string{"synthetic-cookie-value", "synthetic-upstream-session", "synthetic-auth-session", "synthetic-nested-session", "synthetic-opaque-context", "synthetic-code", siwcFixtureCallback} {
		require.NotContains(t, string(encoded), sensitive)
	}
	require.Contains(t, string(encoded), "3p_login_workspace_scope_denied")
	var event service.OpenAILoginFlowLogEvent
	ctx := service.WithOpenAILoginFlowLogger(context.Background(), service.OpenAILoginFlowLoggerFunc(func(_ context.Context, input service.OpenAILoginFlowLogEvent) { event = input }))
	service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "workspace", SessionID: "synthetic-local-interaction", ChallengeID: "synthetic-local-challenge"})
	require.Equal(t, "synthetic-local-interaction", event.SessionID)
	require.Equal(t, "synthetic-local-challenge", event.ChallengeID)
}
