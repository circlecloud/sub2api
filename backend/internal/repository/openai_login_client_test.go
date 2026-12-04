package repository

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	openaisentinel "github.com/Wei-Shaw/sub2api/internal/pkg/openaisentinel"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestNewOpenAILoginClientNoLongerReturnsNotConfigured(t *testing.T) {
	client := NewOpenAILoginClient()
	require.NotNil(t, client)

	_, err := client.StartEmailLogin(context.Background(), " ", "")
	require.Error(t, err)
	require.Equal(t, "OPENAI_LOGIN_EMAIL_REQUIRED", infraerrors.Reason(err))
	require.NotContains(t, err.Error(), "OPENAI_LOGIN_NOT_CONFIGURED")
}

func TestOpenAILoginClientStartEmailLoginUsesChromeClientHints(t *testing.T) {
	headers := openAILoginHTMLHeaders("https://auth.openai.com/")
	require.Equal(t, openaisentinel.DefaultUserAgent, headers.Get("User-Agent"))
	require.NotEmpty(t, headers.Get("Accept-Language"))
	require.NotEmpty(t, headers.Values("sec-ch-ua"))
	require.Equal(t, []string{"?0"}, headers.Values("sec-ch-ua-mobile"))
	require.Equal(t, []string{"\"Windows\""}, headers.Values("sec-ch-ua-platform"))
	require.Equal(t, []string{"\"x86\""}, headers.Values("sec-ch-ua-arch"))
	require.Equal(t, []string{"\"64\""}, headers.Values("sec-ch-ua-bitness"))
	require.NotEmpty(t, headers.Values("sec-ch-ua-full-version"))
	require.NotEmpty(t, headers.Values("sec-ch-ua-platform-version"))
}

func TestOpenAILoginClientStartEmailLoginBootstrapsSigninWithSentinel(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	fakeHTTP := &fakeOpenAILoginHTTPClient{session: session}
	client := &openAILoginClient{
		httpClient: fakeHTTP,
		newID:      fakeOpenAILoginIDGenerator("did-test", "logging-test"),
		now:        func() time.Time { return time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC) },
	}

	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://chatgpt.com/":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL, Body: "<html></html>"}, nil
		case "https://auth.openai.com/create-account":
			require.Equal(t, "https://auth.openai.com/", req.Headers.Get("Referer"))
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL, Body: "<html></html>"}, nil
		case "https://chatgpt.com/api/auth/csrf":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"csrfToken": "csrf-token"}), nil
		case "https://auth.openai.com/authorize/start":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: "https://auth.openai.com/log-in"}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postFormOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://chatgpt.com/api/auth/signin/openai", req.URL)
		require.Equal(t, "login", req.Query.Get("prompt"))
		require.Equal(t, "did-test", req.Query.Get("ext-oai-did"))
		require.Equal(t, "logging-test", req.Query.Get("auth_session_logging_id"))
		require.Equal(t, "login_or_signup", req.Query.Get("screen_hint"))
		require.Equal(t, "user@example.com", req.Query.Get("login_hint"))
		require.Equal(t, "https://chatgpt.com/", req.Form.Get("callbackUrl"))
		require.Equal(t, "csrf-token", req.Form.Get("csrfToken"))
		require.Equal(t, "true", req.Form.Get("json"))
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"url": "https://auth.openai.com/authorize/start"}), nil
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		_, sentinelReqURL, _ := openaisentinel.Endpoints("")
		switch req.URL {
		case sentinelReqURL:
			_, _, sentinelFrameURL := openaisentinel.Endpoints("")
			require.Equal(t, "https://chatgpt.com", req.Headers.Get("Origin"))
			require.Equal(t, "https://auth.openai.com/log-in", req.Headers.Get("Referer"))
			require.NotEqual(t, sentinelFrameURL, req.Headers.Get("Referer"))
			body := fakeOpenAILoginBodyMap(t, req.JSON)
			require.Equal(t, "did-test", body["id"])
			require.Equal(t, "authorize_continue", body["flow"])
			require.Equal(t, "", body["p"])
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"token": "sentinel-token"}), nil
		case "https://auth.openai.com/api/accounts/authorize/continue":
			require.NotEmpty(t, req.Headers.Get("openai-sentinel-token"))
			body := fakeOpenAILoginBodyMap(t, req.JSON)
			username := fakeOpenAILoginNestedMap(t, body["username"])
			require.Equal(t, "user@example.com", username["value"])
			require.Equal(t, "email", username["kind"])
			require.Equal(t, "login_or_signup", body["screen_hint"])
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{
				"page":         map[string]any{"type": "email_otp_verification"},
				"continue_url": "https://auth.openai.com/email-verification",
			}), nil
		default:
			t.Fatalf("unexpected POST_JSON %s", req.URL)
			return nil, nil
		}
	}

	challenge, err := client.StartEmailLogin(context.Background(), " USER@Example.COM ", "http://proxy.local:8080")
	require.NoError(t, err)
	require.NotNil(t, challenge)
	require.Equal(t, "user@example.com", challenge.Email)
	require.Equal(t, "did-test", challenge.Raw["did"])
	require.Equal(t, "email_otp_verification", challenge.Raw["page_type"])
	require.Equal(t, "https://auth.openai.com/email-verification", challenge.Raw["continue_url"])
	require.Equal(t, true, challenge.Raw[openAILoginChallengeRawProxyConfigured])
	require.Equal(t, []string{"http://proxy.local:8080"}, fakeHTTP.proxyURLs)
	require.Contains(t, fakeOpenAILoginCallSequence(session.calls), "GET https://chatgpt.com/")
	require.Contains(t, fakeOpenAILoginCallSequence(session.calls), "POST_JSON https://auth.openai.com/api/accounts/authorize/continue")

	seeded := session.findCookie("oai-did")
	require.NotNil(t, seeded)
	require.Equal(t, "did-test", seeded.Value)
	require.Equal(t, "chatgpt.com", seeded.Domain)
}

func TestOpenAILoginClientStartEmailLoginCreatesPasswordWithoutDuplicateInitialOTP(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	fakeHTTP := &fakeOpenAILoginHTTPClient{session: session}
	client := &openAILoginClient{
		httpClient: fakeHTTP,
		newID:      fakeOpenAILoginIDGenerator("did-test", "logging-test"),
		now:        func() time.Time { return time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC) },
	}

	signupOTPSendCalls := 0
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://chatgpt.com/":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL, Body: "<html></html>"}, nil
		case "https://auth.openai.com/create-account":
			require.Equal(t, "https://auth.openai.com/", req.Headers.Get("Referer"))
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL, Body: "<html></html>"}, nil
		case "https://chatgpt.com/api/auth/csrf":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"csrfToken": "csrf-token"}), nil
		case "https://auth.openai.com/authorize/start":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: "https://auth.openai.com/create-account/password"}, nil
		case "https://auth.openai.com/api/accounts/email-otp/send":
			t.Fatalf("signup password flow must not GET email otp send")
			return nil, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postFormOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://chatgpt.com/api/auth/signin/openai", req.URL)
		require.Equal(t, "login_or_signup", req.Query.Get("screen_hint"))
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"url": "https://auth.openai.com/authorize/start"}), nil
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		_, sentinelReqURL, _ := openaisentinel.Endpoints("")
		switch req.URL {
		case sentinelReqURL:
			body := fakeOpenAILoginBodyMap(t, req.JSON)
			require.Equal(t, "did-test", body["id"])
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"token": "sentinel-token"}), nil
		case "https://auth.openai.com/api/accounts/authorize/continue":
			body := fakeOpenAILoginBodyMap(t, req.JSON)
			require.Equal(t, "login_or_signup", body["screen_hint"])
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{
				"page":         map[string]any{"type": "create_account_password"},
				"continue_url": "https://auth.openai.com/create-account/password",
			}), nil
		case "https://auth.openai.com/api/accounts/user/register":
			require.Equal(t, "https://auth.openai.com/create-account/password", req.Headers.Get("Referer"))
			require.NotEmpty(t, req.Headers.Get("openai-sentinel-token"))
			body := fakeOpenAILoginBodyMap(t, req.JSON)
			require.Equal(t, "user@example.com", body["username"])
			require.Equal(t, "CustomPassw0rd!", body["password"])
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{
				"page":         map[string]any{"type": "email_otp_verification"},
				"continue_url": "https://auth.openai.com/email-verification",
			}), nil
		case "https://auth.openai.com/api/accounts/email-otp/send":
			signupOTPSendCalls++
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"ok": true}), nil
		default:
			t.Fatalf("unexpected POST_JSON %s", req.URL)
			return nil, nil
		}
	}

	challenge, err := client.StartEmailLogin(context.Background(), " USER@Example.COM ", "http://proxy.local:8080", &service.OpenAIAccountPasswordInput{Password: " CustomPassw0rd! "})
	require.NoError(t, err)
	require.NotNil(t, challenge)
	require.Equal(t, "email_otp_verification", challenge.State)
	require.Equal(t, "email_otp_verification", challenge.Raw["page_type"])
	require.Equal(t, "signup_password", challenge.Raw["original_page_type"])
	require.Equal(t, "https://auth.openai.com/email-verification", challenge.Raw["continue_url"])
	password := challenge.Raw["password"].(*service.OpenAIAccountPasswordInput)
	require.Equal(t, "CustomPassw0rd!", password.Password)
	callSequence := fakeOpenAILoginCallSequence(session.calls)
	requireOpenAILoginCallOrder(t, callSequence,
		"GET https://chatgpt.com/",
		"GET https://auth.openai.com/create-account",
		"GET https://chatgpt.com/api/auth/csrf",
		"POST_JSON https://auth.openai.com/api/accounts/user/register",
	)
	require.Zero(t, signupOTPSendCalls, "password registration already triggers the initial OTP; sending again duplicates the first verification code")
	require.NotContains(t, callSequence, "POST_JSON https://auth.openai.com/api/accounts/email-otp/send")
}

func TestOpenAILoginClientStartEmailLoginForcesOTPWhenPasswordPageReturned(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	fakeHTTP := &fakeOpenAILoginHTTPClient{session: session}
	client := &openAILoginClient{
		httpClient: fakeHTTP,
		newID:      fakeOpenAILoginIDGenerator("did-test", "logging-test"),
		now:        func() time.Time { return time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC) },
	}

	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://chatgpt.com/":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL, Body: "<html></html>"}, nil
		case "https://auth.openai.com/create-account":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL, Body: "<html></html>"}, nil
		case "https://chatgpt.com/api/auth/csrf":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"csrfToken": "csrf-token"}), nil
		case "https://auth.openai.com/authorize/start":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: "https://auth.openai.com/log-in/password"}, nil
		case "https://auth.openai.com/api/accounts/email-otp/send":
			t.Fatalf("passwordless login must not use email-otp/send")
			return nil, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postFormOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://chatgpt.com/api/auth/signin/openai", req.URL)
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"url": "https://auth.openai.com/authorize/start"}), nil
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		_, sentinelReqURL, _ := openaisentinel.Endpoints("")
		switch req.URL {
		case sentinelReqURL:
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"token": "sentinel-token"}), nil
		case "https://auth.openai.com/api/accounts/authorize/continue":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{
				"page":         map[string]any{"type": "login_password"},
				"continue_url": "https://auth.openai.com/log-in/password",
			}), nil
		case "https://auth.openai.com/api/accounts/passwordless/send-otp":
			require.Equal(t, "https://auth.openai.com/log-in/password", req.Headers.Get("Referer"))
			require.Equal(t, "application/json", req.Headers.Get("Accept"))
			require.Nil(t, req.JSON)
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"ok": true}), nil
		default:
			t.Fatalf("unexpected POST_JSON %s", req.URL)
			return nil, nil
		}
	}

	challenge, err := client.StartEmailLogin(context.Background(), " USER@Example.COM ", "http://proxy.local:8080")
	require.NoError(t, err)
	require.NotNil(t, challenge)
	require.Equal(t, "did-test", challenge.ChallengeID)
	require.Equal(t, "email_otp_verification", challenge.State)
	require.Equal(t, "user@example.com", challenge.Email)
	require.Equal(t, "email_otp_verification", challenge.Raw["page_type"])
	require.Equal(t, "login_password", challenge.Raw["original_page_type"])
	require.Equal(t, true, challenge.Raw["force_otp"])
	require.Equal(t, "https://auth.openai.com/email-verification", challenge.Raw["continue_url"])
	require.Contains(t, fakeOpenAILoginCallSequence(session.calls), "POST_JSON https://auth.openai.com/api/accounts/passwordless/send-otp")
}

func TestOpenAILoginClientStartEmailLoginForceOTPFailureReturnsDiagnosticError(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginClient{
		httpClient: &fakeOpenAILoginHTTPClient{session: session},
		newID:      fakeOpenAILoginIDGenerator("did-test", "logging-test"),
	}

	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://chatgpt.com/":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		case "https://auth.openai.com/create-account":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL, Body: "<html></html>"}, nil
		case "https://chatgpt.com/api/auth/csrf":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"csrfToken": "csrf-token"}), nil
		case "https://auth.openai.com/authorize/start":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: "https://auth.openai.com/log-in/password"}, nil
		case "https://auth.openai.com/api/accounts/email-otp/send":
			t.Fatalf("passwordless login must not use email-otp/send")
			return nil, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postFormOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"url": "https://auth.openai.com/authorize/start"}), nil
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		_, sentinelReqURL, _ := openaisentinel.Endpoints("")
		switch req.URL {
		case sentinelReqURL:
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"token": "sentinel-token"}), nil
		case "https://auth.openai.com/api/accounts/authorize/continue":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "login_password"}}), nil
		case "https://auth.openai.com/api/accounts/passwordless/send-otp":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusBadRequest, map[string]any{"error": "bad"}), nil
		default:
			t.Fatalf("unexpected POST_JSON %s", req.URL)
			return nil, nil
		}
	}

	challenge, err := client.StartEmailLogin(context.Background(), "user@example.com", "")
	require.Nil(t, challenge)
	require.Error(t, err)
	require.Equal(t, "OPENAI_LOGIN_FORCE_OTP_FAILED", infraerrors.Reason(err))

	var app *infraerrors.ApplicationError
	require.True(t, errors.As(err, &app))
	require.Equal(t, "400", app.Metadata["upstream_status"])
	require.Equal(t, "https://auth.openai.com/api/accounts/passwordless/send-otp", app.Metadata["upstream_url"])
	require.Equal(t, "login_password", app.Metadata["page_type"])
}

func TestOpenAILoginClientResendEmailOTPUsesPasswordlessEndpointForForceOTPChallenge(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	challenge := &service.OpenAILoginChallenge{Raw: map[string]any{
		"page_type":          "email_otp_verification",
		"original_page_type": "login_password",
		"force_otp":          true,
		"continue_url":       "https://auth.openai.com/email-verification",
		"session":            session,
	}}

	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		if req.URL == "https://auth.openai.com/api/accounts/email-otp/send" {
			t.Fatalf("passwordless resend must not use email-otp/send")
		}
		t.Fatalf("unexpected GET %s", req.URL)
		return nil, nil
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/passwordless/send-otp", req.URL)
		require.Equal(t, "https://auth.openai.com/log-in/password", req.Headers.Get("Referer"))
		require.Nil(t, req.JSON)
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"ok": true}), nil
	}

	err := client.ResendEmailOTP(context.Background(), challenge, "")
	require.NoError(t, err)
	require.Contains(t, fakeOpenAILoginCallSequence(session.calls), "POST_JSON https://auth.openai.com/api/accounts/passwordless/send-otp")
}

func TestOpenAILoginClientSubmitEmailCodeAcceptsForceOTPChallenge(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	session.cookies = []openAILoginHTTPCookie{{Name: "__Secure-next-auth.session-token", Value: "cookie-value", Domain: "chatgpt.com", Path: "/", Secure: true}}
	client := &openAILoginClient{
		httpClient: &fakeOpenAILoginHTTPClient{session: session},
		now:        func() time.Time { return time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC) },
	}
	challenge := &service.OpenAILoginChallenge{Raw: map[string]any{
		"did":                "did-test",
		"page_type":          "login_password",
		"original_page_type": "login_password",
		"force_otp":          true,
		"continue_url":       "https://auth.openai.com/email-verification",
		"session":            session,
	}}

	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/email-otp/validate", req.URL)
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		require.Equal(t, "123456", body["code"])
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "/callback/first"}), nil
	}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/callback/first":
			return &openAILoginHTTPResponse{StatusCode: http.StatusFound, URL: req.URL, Headers: http.Header{"Location": []string{"https://chatgpt.com/?state=done"}}}, nil
		case "https://chatgpt.com/?state=done":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: "https://chatgpt.com/?state=done"}, nil
		case "https://chatgpt.com/api/auth/session":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"accessToken": "access-token"}), nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}

	credential, err := client.SubmitEmailCode(context.Background(), challenge, " 123456 ", "")
	require.NoError(t, err)
	require.Equal(t, "access-token", credential.AccessToken)
	require.Contains(t, fakeOpenAILoginCallSequence(session.calls), "POST_JSON https://auth.openai.com/api/accounts/email-otp/validate")
}

func TestOpenAILoginClientStartEmailLoginBootstrapCloudflareMetadata(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginClient{
		httpClient: &fakeOpenAILoginHTTPClient{session: session},
		newID:      fakeOpenAILoginIDGenerator("did-test", "logging-test"),
	}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, openAILoginChatGPTHomeURL, req.URL)
		return &openAILoginHTTPResponse{
			StatusCode: http.StatusForbidden,
			URL:        req.URL,
			Headers: http.Header{
				"Content-Type": []string{"text/html"},
				"Cf-Ray":       []string{"bootstrap-ray-403"},
			},
			Body: "<!doctype html><title>Just a moment...</title><script>window._cf_chl_opt={};</script>",
		}, nil
	}

	_, err := client.StartEmailLogin(context.Background(), "user@example.com", "")
	require.Error(t, err)
	require.Equal(t, "OPENAI_LOGIN_BOOTSTRAP_FAILED", infraerrors.Reason(err))
	require.Equal(t, "failed to bootstrap chatgpt login session", infraerrors.Message(err))

	var app *infraerrors.ApplicationError
	require.True(t, errors.As(err, &app))
	require.Equal(t, map[string]string{
		"upstream_status":      "403",
		"upstream_url":         "https://chatgpt.com/",
		"cloudflare_challenge": "true",
		"cf_ray":               "bootstrap-ray-403",
	}, app.Metadata)
}

func TestOpenAILoginClientSubmitEmailCodeCompletesAboutYouBeforeSession(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	session.cookies = []openAILoginHTTPCookie{{Name: "__Secure-next-auth.session-token", Value: "cookie-value", Domain: "chatgpt.com", Path: "/", Secure: true}}
	client := &openAILoginClient{
		httpClient: &fakeOpenAILoginHTTPClient{session: session},
		newID:      func() string { return "profile-seed" },
		now:        func() time.Time { return time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC) },
	}
	challenge := &service.OpenAILoginChallenge{Raw: map[string]any{
		"did":          "did-test",
		"page_type":    "email_otp_verification",
		"continue_url": "https://auth.openai.com/email-verification",
		"session":      session,
		"profile": map[string]any{
			"name":      "Test User",
			"birthdate": "2000-01-02",
		},
	}}

	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/api/accounts/email-otp/validate":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "https://auth.openai.com/about-you"}), nil
		case "https://auth.openai.com/api/accounts/create_account":
			require.Equal(t, "https://auth.openai.com/about-you", req.Headers.Get("Referer"))
			require.NotEmpty(t, req.Headers.Get("openai-sentinel-token"))
			body := fakeOpenAILoginBodyMap(t, req.JSON)
			require.Equal(t, "Test User", body["name"])
			require.Equal(t, "2000-01-02", body["birthdate"])
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "/callback/first"}), nil
		default:
			t.Fatalf("unexpected POST_JSON %s", req.URL)
			return nil, nil
		}
	}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/callback/first":
			return &openAILoginHTTPResponse{StatusCode: http.StatusFound, URL: req.URL, Headers: http.Header{"Location": []string{"https://chatgpt.com/?state=done"}}}, nil
		case "https://chatgpt.com/?state=done":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: "https://chatgpt.com/?state=done"}, nil
		case "https://chatgpt.com/api/auth/session":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"accessToken": "access-token"}), nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}

	credential, err := client.SubmitEmailCode(context.Background(), challenge, " 123456 ", "")
	require.NoError(t, err)
	require.Equal(t, "access-token", credential.AccessToken)
	require.Contains(t, fakeOpenAILoginCallSequence(session.calls), "POST_JSON https://auth.openai.com/api/accounts/create_account")
}

func TestOpenAILoginClientSubmitEmailCodeReturnsAccessSession(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	session.cookies = []openAILoginHTTPCookie{{Name: "__Secure-next-auth.session-token", Value: "cookie-value", Domain: "chatgpt.com", Path: "/", Secure: true}}
	client := &openAILoginClient{
		httpClient: &fakeOpenAILoginHTTPClient{session: session},
		now:        func() time.Time { return time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC) },
	}
	challenge := &service.OpenAILoginChallenge{Raw: map[string]any{
		"did":          "did-test",
		"page_type":    "email_otp_verification",
		"continue_url": "https://auth.openai.com/email-verification",
		"password":     &service.OpenAIAccountPasswordInput{Password: "StoredPassw0rd!"},
		"session":      session,
	}}

	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/email-otp/validate", req.URL)
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		require.Equal(t, "123456", body["code"])
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "/callback/first"}), nil
	}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/callback/first":
			return &openAILoginHTTPResponse{StatusCode: http.StatusFound, URL: req.URL, Headers: http.Header{"Location": []string{"https://chatgpt.com/?state=done"}}}, nil
		case "https://chatgpt.com/?state=done":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: "https://chatgpt.com/?state=done"}, nil
		case "https://chatgpt.com/api/auth/session":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{
				"accessToken": "access-token", "user": map[string]any{"email": "synthetic-session@example.invalid"},
			}), nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}

	credential, err := client.SubmitEmailCode(context.Background(), challenge, " 123456 ", "")
	require.NoError(t, err)
	require.Equal(t, "access-token", credential.AccessToken)
	require.Equal(t, "synthetic-session@example.invalid", credential.AuthorizedEmail)
	require.Equal(t, "__Secure-next-auth.session-token=cookie-value", credential.CookieHeader)
	require.Equal(t, "2026-05-02T12:00:00Z", credential.SavedAt)
	require.Equal(t, "StoredPassw0rd!", credential.Password)
	require.Len(t, credential.Cookies, 1)
	require.Equal(t, "chatgpt.com", credential.Cookies[0].Domain)
	require.Contains(t, fakeOpenAILoginCallSequence(session.calls), "GET https://auth.openai.com/callback/first")
	require.Contains(t, fakeOpenAILoginCallSequence(session.calls), "GET https://chatgpt.com/api/auth/session")
}

func TestOpenAILoginClientSubmitEmailCodeRejectsProxyConfigurationChangeForStoredSession(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginClient{
		httpClient: &fakeOpenAILoginHTTPClient{session: session},
	}
	challenge := &service.OpenAILoginChallenge{Raw: map[string]any{
		"page_type":                            "email_otp_verification",
		openAILoginChallengeRawHTTPSession:     session,
		openAILoginChallengeRawProxyConfigured: false,
	}}

	credential, err := client.SubmitEmailCode(context.Background(), challenge, "123456", "http://proxy.local:8080")
	require.Nil(t, credential)
	require.Error(t, err)
	require.Equal(t, "OPENAI_LOGIN_PROXY_CHANGED", infraerrors.Reason(err))
	require.Empty(t, session.calls)
}

func TestOpenAILoginClientRefreshSessionUsesCookieHeaderFallbackAcrossOpenAIDomains(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginClient{
		httpClient: &fakeOpenAILoginHTTPClient{session: session},
		now:        func() time.Time { return time.Date(2026, 5, 2, 12, 35, 0, 0, time.UTC) },
	}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://chatgpt.com/api/auth/session", req.URL)
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"accessToken": "fresh-token"}), nil
	}

	credential, err := client.RefreshSession(context.Background(), &service.OpenAILoginSessionCredential{CookieHeader: "session=old"}, "")
	require.NoError(t, err)
	require.Equal(t, "fresh-token", credential.AccessToken)
	require.Equal(t, "session=old", credential.CookieHeader)
	require.NotNil(t, session.findCookieWithDomain("session", "chatgpt.com"))
	require.NotNil(t, session.findCookieWithDomain("session", "auth.openai.com"))
}

func TestOpenAILoginFollowHTTPRedirectsReturnsErrorOnUpstreamFailure(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		return &openAILoginHTTPResponse{StatusCode: http.StatusInternalServerError, URL: req.URL}, nil
	}

	_, err := openAILoginFollowHTTPRedirects(context.Background(), session, "https://auth.openai.com/callback", openAILoginAuthOrigin, 8)
	require.Error(t, err)
	require.Equal(t, "OPENAI_LOGIN_CALLBACK_FAILED", infraerrors.Reason(err))
}

func TestOpenAILoginEnsureSuccessIncludesCloudflareMetadata(t *testing.T) {
	resp := &openAILoginHTTPResponse{
		StatusCode: http.StatusForbidden,
		URL:        "https://chatgpt.com/",
		Headers: http.Header{
			"Content-Type": []string{"text/html"},
			"Cf-Ray":       []string{"ray-403"},
		},
		Body: "<!doctype html><title>Just a moment...</title><script>window._cf_chl_opt={};</script>",
	}

	_, err := openAILoginEnsureSuccess(resp, nil, "OPENAI_LOGIN_BOOTSTRAP_FAILED", "failed to bootstrap chatgpt login session")
	require.Error(t, err)
	require.Equal(t, "OPENAI_LOGIN_BOOTSTRAP_FAILED", infraerrors.Reason(err))
	require.Equal(t, "failed to bootstrap chatgpt login session", infraerrors.Message(err))

	var app *infraerrors.ApplicationError
	require.True(t, errors.As(err, &app))
	require.Equal(t, map[string]string{
		"upstream_status":      "403",
		"upstream_url":         "https://chatgpt.com/",
		"cloudflare_challenge": "true",
		"cf_ray":               "ray-403",
	}, app.Metadata)
}

func TestOpenAILoginEnsureSuccessUsesUpstreamJSONErrorMessage(t *testing.T) {
	resp := fakeOpenAILoginJSONResponse("https://auth.openai.com/api/accounts/create_account", http.StatusBadRequest, map[string]any{
		"error": map[string]any{
			"code":    "invalid_phone_number",
			"message": "Phone number is not supported in this region",
		},
	})

	_, err := openAILoginEnsureSuccess(resp, nil, "OPENAI_LOGIN_PROFILE_COMPLETE_FAILED", "openai account profile completion returned a non-success response")
	require.Error(t, err)

	var app *infraerrors.ApplicationError
	require.True(t, errors.As(err, &app))
	require.Equal(t, "Phone number is not supported in this region", app.Message)
	require.Equal(t, map[string]string{
		"upstream_status":  "400",
		"upstream_url":     "https://auth.openai.com/api/accounts/create_account",
		"upstream_error":   "invalid_phone_number",
		"upstream_message": "Phone number is not supported in this region",
	}, app.Metadata)
}

func TestReqOpenAILoginHTTPClientNewSessionReturnsBrowserFingerprintSession(t *testing.T) {
	session, err := reqOpenAILoginHTTPClient{}.NewSession("")
	require.NoError(t, err)

	browserSession, ok := session.(*openAILoginBrowserHTTPSession)
	require.True(t, ok, "session type %T", session)
	require.NotNil(t, browserSession.client)
	require.NotNil(t, browserSession.jar)
	require.NotNil(t, browserSession.h2Transport)
	require.Equal(t, []string{"h2", "http/1.1"}, browserSession.alpnProtocols)
	require.Equal(t, "chrome_auto", browserSession.fingerprint)
}

func TestOpenAILoginFollowHTTPRedirectsErrorsAfterMaxHops(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		return &openAILoginHTTPResponse{StatusCode: http.StatusFound, URL: req.URL, Headers: http.Header{"Location": []string{"/again"}}}, nil
	}

	_, err := openAILoginFollowHTTPRedirects(context.Background(), session, "https://auth.openai.com/callback", openAILoginAuthOrigin, 1)
	require.Error(t, err)
	require.Equal(t, "OPENAI_LOGIN_CALLBACK_REDIRECT_LIMIT", infraerrors.Reason(err))
}

func TestOpenAILoginCookieHeaderPrefersChatGPTDomainForDuplicateNames(t *testing.T) {
	header := buildOpenAILoginCookieHeader([]openAILoginHTTPCookie{
		{Name: "session", Value: "auth", Domain: "auth.openai.com", Path: "/"},
		{Name: "session", Value: "chatgpt", Domain: "chatgpt.com", Path: "/"},
		{Name: "other", Value: "1", Domain: "auth.openai.com", Path: "/"},
	})
	require.Equal(t, "session=chatgpt; other=1", header)
}

func TestReqOpenAILoginHTTPClientDoesNotAutomaticallyFollowRedirects(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/final", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	session, err := reqOpenAILoginHTTPClient{}.NewSession("")
	require.NoError(t, err)
	resp, err := session.Get(context.Background(), openAILoginHTTPRequest{URL: server.URL + "/start"})
	require.NoError(t, err)
	require.Equal(t, http.StatusFound, resp.StatusCode)
	require.Equal(t, server.URL+"/start", resp.URL)
	require.Equal(t, "/final", resp.Headers.Get("Location"))
}

func TestOpenAILoginClientRefreshSessionUsesStoredCookies(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	fakeHTTP := &fakeOpenAILoginHTTPClient{session: session}
	client := &openAILoginClient{
		httpClient: fakeHTTP,
		now:        func() time.Time { return time.Date(2026, 5, 2, 12, 30, 0, 0, time.UTC) },
	}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://chatgpt.com/api/auth/session", req.URL)
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"access_token": "fresh-token"}), nil
	}

	credential, err := client.RefreshSession(context.Background(), &service.OpenAILoginSessionCredential{
		Cookies:      []service.OpenAILoginCookie{{Name: "stored", Value: "cookie", Domain: "chatgpt.com", Path: "/", Secure: true}},
		CookieHeader: "ignored=when-cookies-present",
	}, "http://proxy.local:8080")
	require.NoError(t, err)
	require.Equal(t, "fresh-token", credential.AccessToken)
	require.Equal(t, "stored=cookie", credential.CookieHeader)
	require.Equal(t, "2026-05-02T12:30:00Z", credential.SavedAt)
	require.Equal(t, []string{"http://proxy.local:8080"}, fakeHTTP.proxyURLs)

	seeded := session.findCookie("stored")
	require.NotNil(t, seeded)
	require.Equal(t, "cookie", seeded.Value)
	require.Equal(t, "chatgpt.com", seeded.Domain)
}

func TestOpenAILoginCookieHeaderSkipsEmptyNames(t *testing.T) {
	header := buildOpenAILoginCookieHeader([]openAILoginHTTPCookie{
		{Name: " ", Value: "skip"},
		{Name: "a", Value: "1"},
		{Name: " b ", Value: ""},
	})
	require.Equal(t, "a=1; b=", header)
}

func TestResolveChatGPTLoginPageType(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "chatgpt callback", raw: "https://chatgpt.com/?callback=true", want: "chatgpt_callback"},
		{name: "email verification", raw: "https://auth.openai.com/email-verification", want: "email_otp_verification"},
		{name: "email otp", raw: "https://auth.openai.com/api/accounts/email-otp/validate", want: "email_otp_verification"},
		{name: "signup password", raw: "https://auth.openai.com/create-account/password", want: "signup_password"},
		{name: "password", raw: "https://auth.openai.com/log-in/password", want: "login_password"},
		{name: "auth login", raw: "https://auth.openai.com/log-in", want: "auth_login"},
		{name: "add phone", raw: "https://auth.openai.com/add-phone", want: "add_phone"},
		{name: "empty", raw: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, resolveChatGPTLoginPageType(tt.raw))
		})
	}
}

type fakeOpenAILoginHTTPClient struct {
	session   *fakeOpenAILoginHTTPSession
	proxyURLs []string
}

func (c *fakeOpenAILoginHTTPClient) NewSession(proxyURL string) (openAILoginHTTPSession, error) {
	c.proxyURLs = append(c.proxyURLs, proxyURL)
	if c.session == nil {
		c.session = newFakeOpenAILoginHTTPSession(nil)
	}
	return c.session, nil
}

type fakeOpenAILoginHTTPSession struct {
	t                *testing.T
	calls            []fakeOpenAILoginHTTPCall
	cookies          []openAILoginHTTPCookie
	getOverride      func(context.Context, openAILoginHTTPRequest) (*openAILoginHTTPResponse, error)
	postFormOverride func(context.Context, openAILoginHTTPRequest) (*openAILoginHTTPResponse, error)
	postJSONOverride func(context.Context, openAILoginHTTPRequest) (*openAILoginHTTPResponse, error)
}

type fakeOpenAILoginHTTPCall struct {
	Method  string
	URL     string
	Query   url.Values
	Form    url.Values
	Headers http.Header
	JSON    any
}

func newFakeOpenAILoginHTTPSession(t *testing.T) *fakeOpenAILoginHTTPSession {
	return &fakeOpenAILoginHTTPSession{t: t}
}

func (s *fakeOpenAILoginHTTPSession) Get(ctx context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
	s.record("GET", req)
	if s.getOverride != nil {
		return s.getOverride(ctx, req)
	}
	if s.t != nil {
		s.t.Fatalf("unexpected GET %s", req.URL)
	}
	return &openAILoginHTTPResponse{StatusCode: http.StatusNotFound, URL: req.URL}, nil
}

func (s *fakeOpenAILoginHTTPSession) PostForm(ctx context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
	s.record("POST_FORM", req)
	if s.postFormOverride != nil {
		return s.postFormOverride(ctx, req)
	}
	if s.t != nil {
		s.t.Fatalf("unexpected POST_FORM %s", req.URL)
	}
	return &openAILoginHTTPResponse{StatusCode: http.StatusNotFound, URL: req.URL}, nil
}

func (s *fakeOpenAILoginHTTPSession) PostJSON(ctx context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
	s.record("POST_JSON", req)
	if s.postJSONOverride != nil {
		return s.postJSONOverride(ctx, req)
	}
	if s.t != nil {
		s.t.Fatalf("unexpected POST_JSON %s", req.URL)
	}
	return &openAILoginHTTPResponse{StatusCode: http.StatusNotFound, URL: req.URL}, nil
}

func (s *fakeOpenAILoginHTTPSession) SetCookie(cookie openAILoginHTTPCookie) {
	name := strings.TrimSpace(cookie.Name)
	if name == "" {
		return
	}
	cookie.Name = name
	for i := range s.cookies {
		if strings.EqualFold(strings.TrimSpace(s.cookies[i].Name), name) && strings.EqualFold(s.cookies[i].Domain, cookie.Domain) && s.cookies[i].Path == cookie.Path {
			s.cookies[i] = cookie
			return
		}
	}
	s.cookies = append(s.cookies, cookie)
}

func (s *fakeOpenAILoginHTTPSession) Cookies() []openAILoginHTTPCookie {
	return append([]openAILoginHTTPCookie(nil), s.cookies...)
}

func (s *fakeOpenAILoginHTTPSession) findCookie(name string) *openAILoginHTTPCookie {
	for i := range s.cookies {
		if s.cookies[i].Name == name {
			return &s.cookies[i]
		}
	}
	return nil
}

func (s *fakeOpenAILoginHTTPSession) findCookieWithDomain(name, domain string) *openAILoginHTTPCookie {
	for i := range s.cookies {
		if s.cookies[i].Name == name && s.cookies[i].Domain == domain {
			return &s.cookies[i]
		}
	}
	return nil
}

func (s *fakeOpenAILoginHTTPSession) record(method string, req openAILoginHTTPRequest) {
	s.calls = append(s.calls, fakeOpenAILoginHTTPCall{
		Method:  method,
		URL:     req.URL,
		Query:   cloneOpenAILoginValues(req.Query),
		Form:    cloneOpenAILoginValues(req.Form),
		Headers: req.Headers.Clone(),
		JSON:    req.JSON,
	})
}

func fakeOpenAILoginJSONResponse(rawURL string, statusCode int, payload map[string]any) *openAILoginHTTPResponse {
	body, _ := json.Marshal(payload)
	return &openAILoginHTTPResponse{StatusCode: statusCode, URL: rawURL, Body: string(body), JSON: payload, Headers: http.Header{"Content-Type": []string{"application/json"}}}
}

func fakeOpenAILoginBodyMap(t *testing.T, body any) map[string]any {
	t.Helper()
	m, ok := body.(map[string]any)
	require.True(t, ok, "body type %T", body)
	return m
}

func fakeOpenAILoginNestedMap(t *testing.T, body any) map[string]any {
	t.Helper()
	m, ok := body.(map[string]any)
	require.True(t, ok, "nested body type %T", body)
	return m
}

func fakeOpenAILoginCallSequence(calls []fakeOpenAILoginHTTPCall) []string {
	out := make([]string, 0, len(calls))
	for _, call := range calls {
		out = append(out, call.Method+" "+call.URL)
	}
	return out
}

func requireOpenAILoginCallOrder(t *testing.T, calls []string, expected ...string) {
	t.Helper()
	start := 0
	for _, want := range expected {
		found := -1
		for i := start; i < len(calls); i++ {
			if calls[i] == want {
				found = i
				break
			}
		}
		require.NotEqualf(t, -1, found, "expected call %q after index %d in sequence %v", want, start, calls)
		start = found + 1
	}
}

func fakeOpenAILoginIDGenerator(ids ...string) func() string {
	idx := 0
	return func() string {
		if idx >= len(ids) {
			return "extra-id"
		}
		id := ids[idx]
		idx++
		return id
	}
}
