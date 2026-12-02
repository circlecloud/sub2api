package repository

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	openaisentinel "github.com/Wei-Shaw/sub2api/internal/pkg/openaisentinel"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeManualOTPProvider struct {
	mu    sync.Mutex
	codes []string
	err   error
	delay time.Duration
	calls int
}

func (p *fakeManualOTPProvider) WaitForOpenAIEmailOTP(ctx context.Context) (string, error) {
	if p.delay > 0 {
		select {
		case <-time.After(p.delay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.err != nil {
		return "", p.err
	}
	if len(p.codes) >= p.calls {
		return p.codes[p.calls-1], nil
	}
	return "123456", nil
}

func TestReqOpenAILoginToOAuthHTTPClientNewSessionDoesNotPrimeInitialURLs(t *testing.T) {
	session, err := reqOpenAILoginToOAuthHTTPClient{}.NewSession("")
	require.NoError(t, err)
	browserSession, ok := session.(*openAILoginBrowserHTTPSession)
	require.True(t, ok)

	authURL, err := url.Parse(openAILoginAuthOrigin + "/")
	require.NoError(t, err)
	chatGPTURL, err := url.Parse(openAILoginChatGPTHomeURL)
	require.NoError(t, err)
	browserSession.jar.SetCookies(authURL, []*http.Cookie{{Name: "auth-probe", Value: "1", Domain: "auth.openai.com", Path: "/", Secure: true}})
	browserSession.jar.SetCookies(chatGPTURL, []*http.Cookie{{Name: "chatgpt-probe", Value: "1", Domain: "chatgpt.com", Path: "/", Secure: true}})

	cookies := browserSession.Cookies()
	require.False(t, openAILoginToOAuthTestHasCookie(cookies, "auth-probe", "auth.openai.com"))
	require.False(t, openAILoginToOAuthTestHasCookie(cookies, "chatgpt-probe", "chatgpt.com"))
}

func TestOpenAILoginToOAuthClientAuthorizeDirectCallback(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/oauth/authorize?state=expected", req.URL)
		require.Equal(t, openAILoginAuthOrigin+"/", req.Headers.Get("Referer"))
		require.NotEqual(t, openAILoginChatGPTHomeURL, req.Headers.Get("Referer"))
		require.NotNil(t, session.findCookieWithDomain("login", "chatgpt.com"))
		require.NotNil(t, session.findCookieWithDomain("login", "auth.openai.com"))
		return &openAILoginHTTPResponse{StatusCode: http.StatusFound, URL: req.URL, Headers: http.Header{"Location": []string{"http://localhost:1455/auth/callback?code=auth-code&state=expected"}}}, nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Equal(t, "expected", result.State)
}

func TestOpenAILoginToOAuthClientAuthorizeCallbackEmbeddedInHTML(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/oauth/authorize?state=expected", req.URL)
		return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL, Body: `<html><a href="http://localhost:1455/auth/callback?code=auth-code&state=expected">continue</a></html>`}, nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Equal(t, "expected", result.State)
}

func TestOpenAILoginToOAuthClientAuthorizeStateMismatch(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		return &openAILoginHTTPResponse{StatusCode: http.StatusFound, URL: req.URL, Headers: http.Header{"Location": []string{"http://localhost:1455/auth/callback?code=auth-code&state=wrong"}}}, nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
	})
	require.Nil(t, result)
	require.Error(t, err)
	require.Equal(t, service.OpenAILoginToOAuthStateMismatchReason, infraerrors.Reason(err))
}

func TestOpenAILoginToOAuthClientAuthorizeExcelEmailOTP(t *testing.T) {
	const state = "bps.excel-authorization-state.PC"
	const code = "excel-auth-code+/="
	challenge := openai.GenerateCodeChallenge("excel-test-code-verifier")
	authURL, err := openai.BuildAuthorizationURLForContext(openai.AuthorizationURLContext{
		Platform: openai.OAuthPlatformOpenAI, AccountType: "web", Mode: "auto",
		ClientID: openai.ExcelWebOAuthClientID, State: state, CodeChallenge: challenge,
		RedirectURI: openai.ExcelWebOAuthRedirectURI,
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name          string
		callbackState string
		fragment      bool
		wantReason    string
	}{
		{name: "query_callback", callbackState: state},
		{name: "different_state", callbackState: "bps.other-state.PC", wantReason: service.OpenAILoginToOAuthStateMismatchReason},
		{name: "missing_prefix", callbackState: "excel-authorization-state.PC", wantReason: service.OpenAILoginToOAuthStateMismatchReason},
		{name: "missing_platform_suffix", callbackState: "bps.excel-authorization-state", wantReason: service.OpenAILoginToOAuthStateMismatchReason},
		{name: "different_platform_suffix", callbackState: "bps.excel-authorization-state.MAC", wantReason: service.OpenAILoginToOAuthStateMismatchReason},
		{name: "missing_state", wantReason: service.OpenAILoginToOAuthCallbackNotReachedReason},
		{name: "fragment_callback", callbackState: state, fragment: true, wantReason: service.OpenAILoginToOAuthCallbackNotReachedReason},
	} {
		t.Run(tc.name, func(t *testing.T) {
			callback, err := url.Parse(openai.ExcelWebOAuthRedirectURI)
			require.NoError(t, err)
			params := url.Values{"code": {code}, "state": {tc.callbackState}}
			if tc.fragment {
				callback.Fragment = params.Encode()
			} else {
				callback.RawQuery = params.Encode()
			}
			requests := make(chan string, 4)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- r.Method + " " + r.URL.Path
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case "GET /api/accounts/authorize":
					assert.Equal(t, url.Values{
						"client_id": {openai.ExcelWebOAuthClientID}, "redirect_uri": {openai.ExcelWebOAuthRedirectURI},
						"scope": {openai.ExcelWebOAuthScopes}, "state": {state}, "response_type": {"code"},
						"code_challenge": {challenge}, "code_challenge_method": {"S256"},
						"audience": {"https://api.openai.com/v1"}, "platform": {"PC"},
					}, r.URL.Query())
					assert.Equal(t, openAILoginAuthOrigin+"/", r.Header.Get("Referer"))
					_ = json.NewEncoder(w).Encode(map[string]any{"page": map[string]any{"type": "email_otp_verification"}})
				case "POST /api/accounts/email-otp/validate":
					var body map[string]any
					if assert.NoError(t, json.NewDecoder(r.Body).Decode(&body)) {
						assert.Equal(t, "654321", body["code"])
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"continue_url": callback.String()})
				default:
					t.Errorf("unexpected local request: %s %s", r.Method, r.URL)
					http.Error(w, "unexpected request", http.StatusNotFound)
				}
			}))
			defer server.Close()

			// Keep canonical OAuth URLs in the state machine while routing all HTTP to the local fixture.
			transportSession, err := reqOpenAILoginToOAuthHTTPClient{}.NewSession("")
			require.NoError(t, err)
			session := newFakeOpenAILoginHTTPSession(t)
			localRequest := func(ctx context.Context, req openAILoginHTTPRequest, post bool) (*openAILoginHTTPResponse, error) {
				originalURL := req.URL
				parsed, err := url.Parse(originalURL)
				require.NoError(t, err)
				require.Equal(t, "https", parsed.Scheme)
				require.Equal(t, "auth.openai.com", parsed.Host, "BPS callback must be captured without an HTTP request")
				req.URL = server.URL + parsed.RequestURI()
				var resp *openAILoginHTTPResponse
				if post {
					resp, err = transportSession.PostJSON(ctx, req)
				} else {
					resp, err = transportSession.Get(ctx, req)
				}
				if resp != nil {
					resp.URL = originalURL
				}
				return resp, err
			}
			session.getOverride = func(ctx context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				return localRequest(ctx, req, false)
			}
			session.postJSONOverride = func(ctx context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				return localRequest(ctx, req, true)
			}
			manualOTP := &fakeManualOTPProvider{codes: []string{"654321"}}
			client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
			result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
				AuthURL: authURL, State: state, RedirectURI: openai.ExcelWebOAuthRedirectURI,
				Email: "excel@example.com", ManualOTPProvider: manualOTP,
			})
			if tc.wantReason != "" {
				require.Error(t, err)
				require.Nil(t, result)
				require.Equal(t, tc.wantReason, infraerrors.Reason(err))
			} else {
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Equal(t, code, result.Code)
				require.Equal(t, state, result.State)
				require.Equal(t, callback.String(), result.RedirectURL)
			}
			require.Equal(t, 1, manualOTP.calls)
			require.Len(t, requests, 2)
			require.Equal(t, "GET /api/accounts/authorize", <-requests)
			require.Equal(t, "POST /api/accounts/email-otp/validate", <-requests)
		})
	}
}

func TestOpenAILoginToOAuthClientAuthorizeEmailOTPUsesCodeSentBeforeWaitStarts(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	flowStartedAt := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	mailDate := flowStartedAt.Add(-30 * time.Second)
	fetcher := &fakeOpenAILoginToOAuthFetcher{otp: &service.MailCodeOTPResult{Code: "654321"}}
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}, fetcher: fetcher, now: func() time.Time { return flowStartedAt }}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "email_otp_verification"}}), nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/email-otp/validate", req.URL)
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		require.Equal(t, "654321", body["code"])
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:     &service.OpenAILoginSessionCredential{},
		AuthURL:        "https://auth.openai.com/oauth/authorize?state=expected",
		State:          "expected",
		RedirectURI:    "http://localhost:1455/auth/callback",
		Email:          "user@example.com",
		MailProviderID: 1,
		MailboxID:      10,
		Mailbox:        "user",
	})

	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Len(t, fetcher.sinces, 1)
	require.False(t, mailDate.Before(fetcher.sinces[0]), "initial OAuth OTP lookup should include messages sent shortly before the wait step")
}

func TestOpenAILoginToOAuthClientAuthorizeEmailOTPUsesExistingCodeWithoutResending(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	fetcher := &fakeOpenAILoginToOAuthFetcher{otp: &service.MailCodeOTPResult{Code: "654321"}}
	startedAt := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}, fetcher: fetcher, now: func() time.Time { return startedAt }}
	sendCalls := 0
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "email_otp_verification"}}), nil
		case "https://auth.openai.com/api/accounts/email-otp/send":
			sendCalls++
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"ok": true}), nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/email-otp/validate", req.URL)
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		require.Equal(t, "654321", body["code"])
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:     &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:        "https://auth.openai.com/oauth/authorize?state=expected",
		State:          "expected",
		RedirectURI:    "http://localhost:1455/auth/callback",
		Email:          "user@example.com",
		MailProviderID: 1,
		MailProvider:   &service.MailCodeProvider{ID: 1, Type: service.MailCodeProviderTypeInbucket, Config: map[string]any{"base_url": "http://mail.local"}},
		MailboxID:      10,
		Mailbox:        "user",
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Equal(t, 0, sendCalls)
	require.Equal(t, 1, fetcher.calls)
	require.Len(t, fetcher.sinces, 1)
	require.Equal(t, startedAt.Add(-openAILoginToOAuthEmailOTPInitialLookback), fetcher.sinces[0])
	require.NotNil(t, fetcher.lastProvider)
	require.Equal(t, service.MailCodeProviderTypeInbucket, fetcher.lastProvider.Type)
	require.Equal(t, map[string]any{"base_url": "http://mail.local"}, fetcher.lastProvider.Config)
}

func TestOpenAILoginToOAuthClientAuthorizeEmailOTPUsesManualCodeWithoutMailProvider(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	manualOTP := &fakeManualOTPProvider{codes: []string{"654321"}}
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "email_otp_verification"}}), nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/email-otp/validate", req.URL)
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		require.Equal(t, "654321", body["code"])
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:        &service.OpenAILoginSessionCredential{},
		AuthURL:           "https://auth.openai.com/oauth/authorize?state=expected",
		State:             "expected",
		RedirectURI:       "http://localhost:1455/auth/callback",
		Email:             "manual@example.com",
		ManualOTPProvider: manualOTP,
	})

	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Equal(t, 1, manualOTP.calls)
}

func TestOpenAILoginToOAuthClientManualFallbackDelayStartsAfterOTPPage(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	manualOTP := &fakeManualOTPProvider{codes: []string{"777888"}}
	fetcher := &fakeOpenAILoginToOAuthFetcher{block: true, waitStarted: make(chan struct{}, 1)}
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}, fetcher: fetcher, manualOTPDelay: 10 * time.Millisecond}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			time.Sleep(30 * time.Millisecond)
			require.Equal(t, 0, manualOTP.calls, "manual OTP must not start before the OTP page is reached")
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "email_otp_verification"}}), nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/email-otp/validate", req.URL)
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		require.Equal(t, "777888", body["code"])
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:        &service.OpenAILoginSessionCredential{},
		AuthURL:           "https://auth.openai.com/oauth/authorize?state=expected",
		State:             "expected",
		RedirectURI:       "http://localhost:1455/auth/callback",
		Email:             "manual@example.com",
		MailProviderID:    1,
		MailProvider:      &service.MailCodeProvider{ID: 1, Name: "inbucket"},
		MailboxID:         10,
		Mailbox:           "manual",
		ManualOTPProvider: manualOTP,
	})

	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Equal(t, 1, manualOTP.calls)
	require.Eventually(t, func() bool { return fetcher.Calls() == 1 }, time.Second, 10*time.Millisecond)
}

func TestOpenAILoginToOAuthClientAuthorizeEmailOTPUsesManualCodeWithMailProvider(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	manualOTP := &fakeManualOTPProvider{codes: []string{"777888"}}
	fetcher := &fakeOpenAILoginToOAuthFetcher{block: true, waitStarted: make(chan struct{}, 1)}
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}, fetcher: fetcher, manualOTPDelay: 10 * time.Millisecond}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "email_otp_verification"}}), nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/email-otp/validate", req.URL)
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		require.Equal(t, "777888", body["code"])
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:        &service.OpenAILoginSessionCredential{},
		AuthURL:           "https://auth.openai.com/oauth/authorize?state=expected",
		State:             "expected",
		RedirectURI:       "http://localhost:1455/auth/callback",
		Email:             "manual@example.com",
		MailProviderID:    1,
		MailProvider:      &service.MailCodeProvider{ID: 1, Name: "inbucket"},
		MailboxID:         10,
		Mailbox:           "manual",
		ManualOTPProvider: manualOTP,
	})

	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Equal(t, 1, manualOTP.calls)
	require.Eventually(t, func() bool { return fetcher.Calls() == 1 }, time.Second, 10*time.Millisecond)
	require.Equal(t, "manual", fetcher.lastMailbox)
}

func TestOpenAILoginToOAuthClientAuthorizeEmailOTPKeepsManualFallbackAfterFetcherFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		otp  *service.MailCodeOTPResult
		err  error
	}{
		{name: "fetcher error", err: errors.New("mail unavailable")},
		{name: "fetcher empty", otp: &service.MailCodeOTPResult{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manualOTP := &fakeManualOTPProvider{codes: []string{"777888"}, delay: 20 * time.Millisecond}
			client := &openAILoginToOAuthClient{fetcher: &fakeOpenAILoginToOAuthFetcher{otp: tc.otp, err: tc.err}, manualOTPDelay: 10 * time.Millisecond}
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()

			code, err := client.waitOAuthEmailOTPCode(ctx, service.OpenAILoginToOAuthAuthorizeInput{
				MailProviderID:    1,
				MailProvider:      &service.MailCodeProvider{ID: 1, Name: "inbucket"},
				ManualOTPProvider: manualOTP,
			}, "manual", time.Now(), true, true)

			require.NoError(t, err)
			require.Equal(t, "777888", code)
			require.Equal(t, 1, manualOTP.calls)
		})
	}
}

func TestOpenAILoginToOAuthClientAuthorizeEmailOTPRequestsFreshCodeAfterWrongCode(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	fetcher := &fakeOpenAILoginToOAuthFetcher{otps: []*service.MailCodeOTPResult{{Code: "111111"}, {Code: "222222"}}}
	currentTime := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}, fetcher: fetcher, now: func() time.Time { return currentTime }}
	sendCalls := 0
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "email_otp_verification"}}), nil
		case "https://auth.openai.com/api/accounts/email-otp/send":
			sendCalls++
			currentTime = currentTime.Add(time.Minute)
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"ok": true}), nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	validatedCodes := []string{}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/email-otp/validate", req.URL)
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		code, _ := body["code"].(string)
		validatedCodes = append(validatedCodes, code)
		switch code {
		case "111111":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusUnauthorized, map[string]any{"error": "wrong_email_otp_code", "message": "Wrong code. Please check it and try again."}), nil
		case "222222":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
		default:
			t.Fatalf("unexpected OTP code %s", code)
			return nil, nil
		}
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:     &service.OpenAILoginSessionCredential{},
		AuthURL:        "https://auth.openai.com/oauth/authorize?state=expected",
		State:          "expected",
		RedirectURI:    "http://localhost:1455/auth/callback",
		Email:          "user@example.com",
		MailProviderID: 1,
		MailboxID:      10,
		Mailbox:        "user",
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Equal(t, []string{"111111", "222222"}, validatedCodes)
	require.Equal(t, 2, fetcher.calls)
	require.Len(t, fetcher.sinces, 2)
	require.Equal(t, time.Date(2026, 5, 3, 11, 59, 30, 0, time.UTC), fetcher.sinces[0])
	require.Equal(t, time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC), fetcher.sinces[1])
	require.Equal(t, 1, sendCalls)
}

func TestOpenAILoginToOAuthClientAuthorizeEmailOTPResendsWhenFirstWaitFindsNoCode(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	fetcher := &fakeOpenAILoginToOAuthFetcher{otps: []*service.MailCodeOTPResult{{Code: ""}, {Code: "778899"}}}
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}, fetcher: fetcher, now: func() time.Time { return time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC) }}
	sendCalls := 0
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "email_otp_verification"}}), nil
		case "https://auth.openai.com/api/accounts/email-otp/send":
			sendCalls++
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"ok": true}), nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/email-otp/validate", req.URL)
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		require.Equal(t, "778899", body["code"])
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:     &service.OpenAILoginSessionCredential{},
		AuthURL:        "https://auth.openai.com/oauth/authorize?state=expected",
		State:          "expected",
		RedirectURI:    "http://localhost:1455/auth/callback",
		Email:          "user@example.com",
		MailProviderID: 1,
		MailboxID:      10,
		Mailbox:        "user",
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Equal(t, 2, fetcher.calls)
	require.Equal(t, 1, sendCalls)
}

func TestOpenAILoginToOAuthClientAuthorizeAuthLoginRunsEmailOTPLogin(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	fetcher := &fakeOpenAILoginToOAuthFetcher{otp: &service.MailCodeOTPResult{Code: "654321"}}
	client := &openAILoginToOAuthClient{
		httpClient: &fakeOpenAILoginHTTPClient{session: session},
		fetcher:    fetcher,
		newID: func() string {
			t.Fatalf("oauth login should reuse the oai-did seeded by the oauth authorize page")
			return ""
		},
		sentinelBaseURL: "https://sentinel.test",
		now:             func() time.Time { return time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC) },
	}
	authorizeGets := 0
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			authorizeGets++
			session.SetCookie(openAILoginHTTPCookie{Name: "oai-did", Value: "auth-url-did", Domain: "auth.openai.com", Path: "/", Secure: true})
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "auth_login"}}), nil
		case "https://auth.openai.com/email-verification":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "email_otp_verification"}}), nil
		case "https://auth.openai.com/api/accounts/email-otp/send":
			require.Equal(t, "https://auth.openai.com/email-verification", req.Headers.Get("Referer"))
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"ok": true}), nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	_, sentinelReqURL, _ := openaisentinel.Endpoints("https://sentinel.test")
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case sentinelReqURL:
			body := fakeOpenAILoginBodyMap(t, req.JSON)
			require.Equal(t, "auth-url-did", body["id"])
			require.Equal(t, "authorize_continue", body["flow"])
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"token": "sentinel-token"}), nil
		case "https://auth.openai.com/api/accounts/authorize/continue":
			require.Equal(t, "https://auth.openai.com/log-in", req.Headers.Get("Referer"))
			require.NotEmpty(t, req.Headers.Get("openai-sentinel-token"))
			body := fakeOpenAILoginBodyMap(t, req.JSON)
			username := fakeOpenAILoginNestedMap(t, body["username"])
			require.Equal(t, "user@example.com", username["value"])
			require.Equal(t, "email", username["kind"])
			require.Equal(t, "login", body["screen_hint"])
			require.NotContains(t, body, "auth_session_logging_id")
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "email_otp_verification"}, "continue_url": "https://auth.openai.com/email-verification"}), nil
		case "https://auth.openai.com/api/accounts/email-otp/validate":
			body := fakeOpenAILoginBodyMap(t, req.JSON)
			require.Equal(t, "654321", body["code"])
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
		default:
			t.Fatalf("unexpected POST_JSON %s", req.URL)
			return nil, nil
		}
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:     &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:        "https://auth.openai.com/oauth/authorize?state=expected",
		State:          "expected",
		RedirectURI:    "http://localhost:1455/auth/callback",
		Email:          "user@example.com",
		MailProviderID: 1,
		MailboxID:      10,
		Mailbox:        "user",
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Equal(t, 1, fetcher.calls)
	require.Equal(t, 1, authorizeGets)
}

func TestOpenAILoginToOAuthClientAuthorizeLoginPasswordHTMLWithSecurityHintSubmitsPassword(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL, Body: "<html><h1>Enter your password</h1><p>Use a security key to keep your account safe.</p></html>"}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/password/verify", req.URL)
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		require.Len(t, body, 1)
		require.Equal(t, "UserPassw0rd!", body["password"])
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"target_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1", Password: "UserPassw0rd!"},
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
		Email:       "user@example.com",
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
}

func TestOpenAILoginToOAuthClientAuthorizeLoginPasswordSubmitsPasswordAndFollowsTargetURL(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	fetcher := &fakeOpenAILoginToOAuthFetcher{otp: &service.MailCodeOTPResult{Code: "654321"}}
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}, fetcher: fetcher, now: func() time.Time { return time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC) }}
	otpSendCalls := 0
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "login_password"}}), nil
		case "https://auth.openai.com/api/accounts/email-otp/send":
			otpSendCalls++
			t.Fatalf("password login must not request email otp before following the password target url")
			return nil, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/password/verify", req.URL)
		require.Equal(t, "https://auth.openai.com/log-in/password", req.Headers.Get("Referer"))
		require.NotEmpty(t, req.Headers.Get("openai-sentinel-token"))
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		require.Len(t, body, 1)
		require.Equal(t, "UserPassw0rd!", body["password"])
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"target_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1", Password: "UserPassw0rd!"},
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
		Email:       "user@example.com",
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Zero(t, fetcher.calls)
	require.Zero(t, otpSendCalls)
}

func TestOpenAILoginToOAuthClientAuthorizeLoginPasswordDispatchesConsentTargetURL(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}, now: func() time.Time { return time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC) }}
	consentURL := "https://auth.openai.com/sign-in-with-chatgpt/codex/consent?client_id=codex"
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "login_password"}}), nil
		case consentURL:
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL, Body: "consent required"}, nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		case "https://auth.openai.com/api/accounts/email-otp/send":
			t.Fatalf("password target url dispatch must not request email otp before visiting consent")
			return nil, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/api/accounts/password/verify":
			body := fakeOpenAILoginBodyMap(t, req.JSON)
			require.Len(t, body, 1)
			require.Equal(t, "UserPassw0rd!", body["password"])
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"target_url": consentURL, "oai-client-auth-session": map[string]any{"workspaces": []any{map[string]any{"id": "workspace-fixture"}}}}), nil
		case openAILoginToOAuthWorkspaceSelectURL:
			require.Equal(t, map[string]any{"workspace_id": "workspace-fixture"}, req.JSON)
			require.Equal(t, consentURL, req.Headers.Get("Referer"))
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
		default:
			t.Fatalf("unexpected POST_JSON %s", req.URL)
			return nil, nil
		}
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1", Password: "UserPassw0rd!"},
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
		Email:       "user@example.com",
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Contains(t, fakeOpenAILoginCallSequence(session.calls), "POST_JSON "+openAILoginToOAuthWorkspaceSelectURL)
}

func TestOpenAILoginToOAuthClientAuthorizeLoginPasswordDispatchesEmailOTPOnlyWhenTargetRequiresIt(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	fetcher := &fakeOpenAILoginToOAuthFetcher{otp: &service.MailCodeOTPResult{Code: "654321"}}
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}, fetcher: fetcher, now: func() time.Time { return time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC) }}
	otpSendCalls := 0
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "login_password"}}), nil
		case "https://auth.openai.com/email-verification":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "email_otp_verification"}}), nil
		case "https://auth.openai.com/api/accounts/email-otp/send":
			otpSendCalls++
			require.Equal(t, "https://auth.openai.com/email-verification", req.Headers.Get("Referer"))
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"ok": true}), nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/api/accounts/password/verify":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"target_url": "https://auth.openai.com/email-verification"}), nil
		case "https://auth.openai.com/api/accounts/email-otp/validate":
			body := fakeOpenAILoginBodyMap(t, req.JSON)
			require.Equal(t, "654321", body["code"])
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
		default:
			t.Fatalf("unexpected POST_JSON %s", req.URL)
			return nil, nil
		}
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:     &service.OpenAILoginSessionCredential{CookieHeader: "login=1", Password: "UserPassw0rd!"},
		AuthURL:        "https://auth.openai.com/oauth/authorize?state=expected",
		State:          "expected",
		RedirectURI:    "http://localhost:1455/auth/callback",
		Email:          "user@example.com",
		MailProviderID: 1,
		MailboxID:      10,
		Mailbox:        "user",
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Equal(t, 1, fetcher.calls)
	require.Equal(t, 0, otpSendCalls, "existing OTP should be tried before sending a new code")
}

func TestOpenAILoginToOAuthClientAuthorizeLoginPasswordDispatchesAddPhoneTargetURL(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "login_password"}}), nil
		case "https://auth.openai.com/add-phone":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL, Body: "Add phone Phone number required"}, nil
		case "https://auth.openai.com/api/accounts/email-otp/send":
			t.Fatalf("add-phone target must not request email otp")
			return nil, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/password/verify", req.URL)
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"target_url": "https://auth.openai.com/add-phone"}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1", Password: "UserPassw0rd!"},
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
		Email:       "user@example.com",
	})
	require.Nil(t, result)
	require.Error(t, err)
	require.Equal(t, service.OpenAILoginToOAuthPhoneVerificationRequiredReason, infraerrors.Reason(err))
}

func TestOpenAILoginToOAuthClientAuthorizeLoginPasswordFallsBackToPasswordlessOTPWhenPasswordMissing(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	fetcher := &fakeOpenAILoginToOAuthFetcher{otp: &service.MailCodeOTPResult{Code: "654321"}}
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}, fetcher: fetcher, now: func() time.Time { return time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC) }}
	passwordlessSendCalls := 0
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "login_password"}}), nil
		case "https://auth.openai.com/api/accounts/email-otp/send":
			t.Fatalf("passwordless login must not use email-otp/send")
			return nil, nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/api/accounts/password/verify":
			t.Fatalf("missing password must not submit password verify")
			return nil, nil
		case "https://auth.openai.com/api/accounts/passwordless/send-otp":
			passwordlessSendCalls++
			require.Equal(t, "https://auth.openai.com/log-in/password", req.Headers.Get("Referer"))
			require.Nil(t, req.JSON)
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"ok": true}), nil
		case "https://auth.openai.com/api/accounts/email-otp/validate":
			body := fakeOpenAILoginBodyMap(t, req.JSON)
			require.Equal(t, "654321", body["code"])
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
		default:
			t.Fatalf("unexpected POST_JSON %s", req.URL)
			return nil, nil
		}
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:     &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:        "https://auth.openai.com/oauth/authorize?state=expected",
		State:          "expected",
		RedirectURI:    "http://localhost:1455/auth/callback",
		Email:          "user@example.com",
		MailProviderID: 1,
		MailboxID:      10,
		Mailbox:        "user",
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Equal(t, 1, fetcher.calls)
	require.Equal(t, 1, passwordlessSendCalls, "missing password should fall back to passwordless OTP")
}

func TestOpenAILoginToOAuthClientAuthorizeLoginPasswordFallsBackToPasswordlessOTPWhenPasswordVerifyFails(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	fetcher := &fakeOpenAILoginToOAuthFetcher{otp: &service.MailCodeOTPResult{Code: "654321"}}
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}, fetcher: fetcher, now: func() time.Time { return time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC) }}
	passwordVerifyCalls := 0
	passwordlessSendCalls := 0
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "login_password"}}), nil
		case "https://auth.openai.com/api/accounts/email-otp/send":
			t.Fatalf("passwordless fallback must not use email-otp/send")
			return nil, nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/api/accounts/password/verify":
			passwordVerifyCalls++
			body := fakeOpenAILoginBodyMap(t, req.JSON)
			require.Len(t, body, 1)
			require.Equal(t, "WrongPassw0rd!", body["password"])
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusBadRequest, map[string]any{"error": "invalid_password"}), nil
		case "https://auth.openai.com/api/accounts/passwordless/send-otp":
			passwordlessSendCalls++
			require.Equal(t, "https://auth.openai.com/log-in/password", req.Headers.Get("Referer"))
			require.Nil(t, req.JSON)
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"ok": true}), nil
		case "https://auth.openai.com/api/accounts/email-otp/validate":
			body := fakeOpenAILoginBodyMap(t, req.JSON)
			require.Equal(t, "654321", body["code"])
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
		default:
			t.Fatalf("unexpected POST_JSON %s", req.URL)
			return nil, nil
		}
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:     &service.OpenAILoginSessionCredential{CookieHeader: "login=1", Password: "WrongPassw0rd!"},
		AuthURL:        "https://auth.openai.com/oauth/authorize?state=expected",
		State:          "expected",
		RedirectURI:    "http://localhost:1455/auth/callback",
		Email:          "user@example.com",
		MailProviderID: 1,
		MailboxID:      10,
		Mailbox:        "user",
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Equal(t, 1, passwordVerifyCalls)
	require.Equal(t, 1, passwordlessSendCalls, "failed password verification should fall back to passwordless OTP")
	require.Equal(t, 1, fetcher.calls)
}

func TestOpenAILoginToOAuthClientAuthorizeOTPMailboxRequired(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "email_otp_verification"}}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
	})
	require.Nil(t, result)
	require.Error(t, err)
	require.Equal(t, service.OpenAILoginToOAuthOTPMailboxRequiredReason, infraerrors.Reason(err))
}

func TestOpenAILoginToOAuthClientCompletesAboutYouBeforeCallback(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{
		httpClient: &fakeOpenAILoginHTTPClient{session: session},
		newID:      func() string { return "user-info-id" },
		now:        func() time.Time { return time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC) },
	}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "https://auth.openai.com/about-you"}), nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/create_account", req.URL)
		require.Equal(t, "https://auth.openai.com/about-you", req.Headers.Get("Referer"))
		require.NotEmpty(t, req.Headers.Get("openai-sentinel-token"))
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		require.Equal(t, "Test User", body["name"])
		require.Equal(t, "2000-01-02", body["birthdate"])
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
		Profile: &service.OpenAIAccountProfileInput{
			Name:      "Test User",
			Birthdate: "2000-01-02",
		},
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
}

func TestOpenAILoginToOAuthClientCompletesAboutYouWithGeneratedProfile(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{
		httpClient: &fakeOpenAILoginHTTPClient{session: session},
		newID:      func() string { return "generated-seed" },
		now:        func() time.Time { return time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC) },
	}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "about_you"}}), nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/create_account", req.URL)
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		require.NotEmpty(t, body["name"])
		require.NotEmpty(t, body["birthdate"])
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
}

func TestOpenAILoginToOAuthClientAuthorizeCodexConsentRequiresWorkspace(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	consentURL := "https://auth.openai.com/sign-in-with-chatgpt/codex/consent?client_id=codex"
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: consentURL, Body: "consent required"}, nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		t.Fatalf("missing Codex workspace must not submit consent: %s", req.URL)
		return nil, nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
	})
	require.Nil(t, result)
	require.Equal(t, service.OpenAILoginToOAuthWorkspaceSelectionRequiredReason, infraerrors.Reason(err))
}

func TestOpenAILoginToOAuthClientAuthorizeConsentSelectsWorkspaceFromCookieBeforeGrant(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	selector := &fakeOpenAIWorkspaceSelector{selectedID: "ws-team"}
	consentURL := "https://auth.openai.com/sign-in-with-chatgpt/codex/consent?client_id=codex"
	session.SetCookie(openAILoginHTTPCookie{Name: "oai-client-auth-session", Value: fakeOpenAIAuthSessionCookieValue(t, map[string]any{
		"workspaces": []map[string]any{
			{"id": "ws-personal", "name": "Personal"},
			{"id": "ws-team", "name": "Team"},
		},
	}), Domain: ".auth.openai.com", Path: "/", Secure: true})
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: consentURL, Body: "consent required"}, nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.NotEqual(t, "https://auth.openai.com/api/accounts/consent/grant", req.URL)
		require.Equal(t, "https://auth.openai.com/api/accounts/workspace/select", req.URL)
		require.Equal(t, consentURL, req.Headers.Get("Referer"))
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		require.Equal(t, "ws-team", body["workspace_id"])
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:        &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:           "https://auth.openai.com/oauth/authorize?state=expected",
		State:             "expected",
		RedirectURI:       "http://localhost:1455/auth/callback",
		WorkspaceSelector: selector,
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Len(t, selector.options, 2)
	require.Equal(t, "ws-team", selector.options[1].ID)
}

func TestOpenAILoginToOAuthClientAuthorizeAddPhoneReturnsPhoneVerificationRequired(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: "https://auth.openai.com/add-phone", Body: "Add phone Phone number required"}, nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
	})
	require.Nil(t, result)
	require.Error(t, err)
	require.Equal(t, service.OpenAILoginToOAuthPhoneVerificationRequiredReason, infraerrors.Reason(err))
	var app *infraerrors.ApplicationError
	require.True(t, errors.As(err, &app))
	require.Equal(t, "https://auth.openai.com/add-phone", app.Metadata["upstream_url"])
	require.Equal(t, "add_phone", app.Metadata["page_type"])
}

func TestOpenAILoginToOAuthClientAuthorizeMFAChallengeJSONAliasesReturnMFARequired(t *testing.T) {
	for _, pageType := range []string{"multi-factor", "two-factor"} {
		t.Run(pageType, func(t *testing.T) {
			session := newFakeOpenAILoginHTTPSession(t)
			client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
			session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				return fakeOpenAILoginJSONResponse("https://auth.openai.com/mfa/challenge", http.StatusOK, map[string]any{"page": map[string]any{"type": pageType}}), nil
			}

			result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
				Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
				AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
				State:       "expected",
				RedirectURI: "http://localhost:1455/auth/callback",
			})
			require.Nil(t, result)
			require.Error(t, err)
			require.Equal(t, service.OpenAILoginToOAuthMFAChallengeRequiredReason, infraerrors.Reason(err))
			var app *infraerrors.ApplicationError
			require.True(t, errors.As(err, &app))
			require.Equal(t, "https://auth.openai.com/mfa/challenge", app.Metadata["upstream_url"])
			require.Equal(t, "mfa", app.Metadata["page_type"])
		})
	}
}

func TestOpenAILoginToOAuthClientAuthorizeMFAChallengeReturnsMFARequired(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: "https://auth.openai.com/mfa/challenge", Body: "Multi-factor authentication"}, nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
	})
	require.Nil(t, result)
	require.Error(t, err)
	require.Equal(t, http.StatusConflict, infraerrors.Code(err))
	require.Equal(t, service.OpenAILoginToOAuthMFAChallengeRequiredReason, infraerrors.Reason(err))
	var app *infraerrors.ApplicationError
	require.True(t, errors.As(err, &app))
	require.Equal(t, "https://auth.openai.com/mfa/challenge", app.Metadata["upstream_url"])
	require.Equal(t, "mfa", app.Metadata["page_type"])
}

func TestOpenAILoginToOAuthClientAuthorizeWorkspaceSelection(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "workspace_selection"}, "workspace_id": "ws-1"}), nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/workspace/select", req.URL)
		require.Equal(t, "https://auth.openai.com", req.Headers.Get("Origin"))
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		require.Equal(t, "ws-1", body["workspace_id"])
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
}

func TestOpenAILoginToOAuthClientAuthorizeWorkspaceSelectionWaitsForAdminChoice(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	selector := &fakeOpenAIWorkspaceSelector{selectedID: "ws-team"}
	session.SetCookie(openAILoginHTTPCookie{Name: "oai-client-auth-session", Value: fakeOpenAIAuthSessionCookieValue(t, map[string]any{
		"workspaces": []map[string]any{
			{"id": "ws-personal", "name": "Personal"},
			{"id": "ws-team", "name": "Team"},
		},
	}), Domain: ".auth.openai.com", Path: "/", Secure: true})
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "workspace_selection"}}), nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/workspace/select", req.URL)
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		require.Equal(t, "ws-team", body["workspace_id"])
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:        &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:           "https://auth.openai.com/oauth/authorize?state=expected",
		State:             "expected",
		RedirectURI:       "http://localhost:1455/auth/callback",
		WorkspaceSelector: selector,
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
	require.Len(t, selector.options, 2)
	require.Equal(t, "ws-personal", selector.options[0].ID)
	require.Equal(t, "Personal", selector.options[0].Name)
	require.Equal(t, "ws-team", selector.options[1].ID)
	require.Equal(t, "Team", selector.options[1].Name)
}

func TestOpenAILoginToOAuthClientAuthorizeWorkspaceSelectionAutoSelectsSingleCookieCandidate(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	session.SetCookie(openAILoginHTTPCookie{Name: "oai-client-auth-session.0", Value: fakeOpenAIAuthSessionCookieValue(t, map[string]any{
		"workspaces": []map[string]any{{"id": "ws-only", "name": "Only Workspace"}},
	}), Domain: ".auth.openai.com", Path: "/", Secure: true})
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize?state=expected":
			return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "workspace_selection"}}), nil
		case "http://localhost:1455/auth/callback?code=auth-code&state=expected":
			return &openAILoginHTTPResponse{StatusCode: http.StatusOK, URL: req.URL}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, "https://auth.openai.com/api/accounts/workspace/select", req.URL)
		body := fakeOpenAILoginBodyMap(t, req.JSON)
		require.Equal(t, "ws-only", body["workspace_id"])
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
	})
	require.NoError(t, err)
	require.Equal(t, "auth-code", result.Code)
}

func TestOpenAILoginToOAuthClientAuthorizeWorkspaceSelectionRequired(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "workspace_selection"}}), nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
	})
	require.Nil(t, result)
	require.Error(t, err)
	require.Equal(t, service.OpenAILoginToOAuthWorkspaceSelectionRequiredReason, infraerrors.Reason(err))
}

func TestOpenAILoginToOAuthClientAuthorizeCloudflareChallenge(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		return &openAILoginHTTPResponse{StatusCode: http.StatusForbidden, URL: req.URL, Headers: http.Header{"Content-Type": []string{"text/html"}, "Cf-Ray": []string{"ray-403"}}, Body: "<!doctype html><title>Just a moment...</title><script>window._cf_chl_opt={};</script>"}, nil
	}

	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{
		Credential:  &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
		AuthURL:     "https://auth.openai.com/oauth/authorize?state=expected",
		State:       "expected",
		RedirectURI: "http://localhost:1455/auth/callback",
	})
	require.Nil(t, result)
	require.Error(t, err)
	require.Equal(t, service.OpenAILoginToOAuthCloudflareChallengeReason, infraerrors.Reason(err))
	var app *infraerrors.ApplicationError
	require.True(t, errors.As(err, &app))
	require.Equal(t, "true", app.Metadata["cloudflare_challenge"])
	require.Equal(t, "ray-403", app.Metadata["cf_ray"])
}

type fakeOpenAIWorkspaceSelector struct {
	selectedID string
	options    []service.OpenAIWorkspaceOption
}

func (s *fakeOpenAIWorkspaceSelector) WaitForOpenAIWorkspaceSelection(_ context.Context, options []service.OpenAIWorkspaceOption) (string, error) {
	s.options = append([]service.OpenAIWorkspaceOption(nil), options...)
	return s.selectedID, nil
}

func fakeOpenAIAuthSessionCookieValue(t *testing.T, payload map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	return base64.RawURLEncoding.EncodeToString(raw) + ".sig"
}

type fakeOpenAILoginToOAuthFetcher struct {
	mu           sync.Mutex
	otp          *service.MailCodeOTPResult
	otps         []*service.MailCodeOTPResult
	err          error
	block        bool
	waitStarted  chan struct{}
	calls        int
	lastMailbox  string
	lastProvider *service.MailCodeProvider
	lastSince    time.Time
	sinces       []time.Time
}

var _ service.MailCodeFetcher = (*fakeOpenAILoginToOAuthFetcher)(nil)

func (f *fakeOpenAILoginToOAuthFetcher) ListMessages(ctx context.Context, provider *service.MailCodeProvider, mailbox string) ([]service.MailCodeMessageSummary, error) {
	return nil, nil
}

func (f *fakeOpenAILoginToOAuthFetcher) GetMessage(ctx context.Context, provider *service.MailCodeProvider, mailbox, messageID string) (*service.MailCodeMessage, error) {
	return nil, nil
}

func (f *fakeOpenAILoginToOAuthFetcher) WaitForOpenAICode(ctx context.Context, provider *service.MailCodeProvider, mailbox string, since time.Time) (*service.MailCodeOTPResult, error) {
	f.mu.Lock()
	f.calls++
	call := f.calls
	f.lastProvider = provider
	f.lastMailbox = mailbox
	f.lastSince = since
	f.sinces = append(f.sinces, since)
	waitStarted := f.waitStarted
	block := f.block
	err := f.err
	var otp *service.MailCodeOTPResult
	if len(f.otps) >= call {
		otp = f.otps[call-1]
	} else if f.otp != nil {
		otp = f.otp
	} else {
		otp = &service.MailCodeOTPResult{Code: "123456"}
	}
	f.mu.Unlock()
	if waitStarted != nil {
		select {
		case waitStarted <- struct{}{}:
		default:
		}
	}
	if block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	return otp, nil
}

func (f *fakeOpenAILoginToOAuthFetcher) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeOpenAILoginToOAuthFetcher) Test(ctx context.Context, provider *service.MailCodeProvider) error {
	return nil
}

func TestOpenAILoginToOAuthClientTerminalMailErrorStopsWithoutManualWaitOrResend(t *testing.T) {
	for _, providerType := range []string{service.MailCodeProviderTypeOutlook, service.MailCodeProviderTypeIMAP} {
		for _, reason := range []string{"MAIL_CODE_CREDENTIALS_REQUIRED", "MAIL_CODE_AUTHENTICATION_FAILED"} {
			for _, mode := range []string{"automatic", "manual fallback"} {
				t.Run(providerType+"/"+reason+"/"+mode, func(t *testing.T) {
					session := newFakeOpenAILoginHTTPSession(t)
					fetcher := &fakeOpenAILoginToOAuthFetcher{err: errors.Join(errors.New("mail fetch failed"), service.NewTerminalMailCodeError(reason, "mailbox authentication requires attention"))}
					client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}, fetcher: fetcher, manualOTPDelay: time.Hour}
					sendCalls, validateCalls := 0, 0
					session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
						switch req.URL {
						case "https://auth.openai.com/oauth/authorize?state=expected":
							return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"page": map[string]any{"type": "email_otp_verification"}}), nil
						case "https://auth.openai.com/api/accounts/email-otp/send":
							sendCalls++
							return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"ok": true}), nil
						default:
							t.Fatalf("unexpected GET %s", req.URL)
							return nil, nil
						}
					}
					session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
						validateCalls++
						return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=auth-code&state=expected"}), nil
					}
					input := service.OpenAILoginToOAuthAuthorizeInput{
						Credential: &service.OpenAILoginSessionCredential{CookieHeader: "login=1"},
						AuthURL:    "https://auth.openai.com/oauth/authorize?state=expected", State: "expected", RedirectURI: "http://localhost:1455/auth/callback",
						Email: "user+tag@example.com", MailProviderID: 1, MailProvider: &service.MailCodeProvider{ID: 1, Type: providerType, Enabled: true}, MailboxID: 10, Mailbox: "user+tag@example.com",
					}
					manual := &fakeManualOTPProvider{}
					if mode == "manual fallback" {
						input.ManualOTPProvider = manual
					}
					ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
					defer cancel()
					result, err := client.AuthorizeOAuthFromLoginSession(ctx, input)
					require.Nil(t, result)
					require.Equal(t, reason, infraerrors.Reason(err))
					require.True(t, service.IsTerminalMailCodeError(err))
					require.NoError(t, ctx.Err())
					require.Equal(t, 1, fetcher.Calls())
					require.Equal(t, "user+tag@example.com", fetcher.lastMailbox)
					require.Zero(t, sendCalls)
					require.Zero(t, validateCalls)
					require.Zero(t, manual.calls)
				})
			}
		}
	}
}

func TestOpenAILoginToOAuthExtractCallback(t *testing.T) {
	result, ok, err := openAILoginToOAuthCallbackFromURL("http://localhost:1455/auth/callback?code=c&state=s", "http://localhost:1455/auth/callback", "s")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "c", result.Code)
}

func TestOpenAILoginToOAuthSeedCredentialCookies(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	openAILoginToOAuthSeedCredential(session, &service.OpenAILoginSessionCredential{CookieHeader: "a=1; b=2"})
	require.NotNil(t, session.findCookieWithDomain("a", "chatgpt.com"))
	require.NotNil(t, session.findCookieWithDomain("a", "auth.openai.com"))
	require.Equal(t, "a=1; b=2", openAILoginToOAuthCookieHeader(session.Cookies()))
}

func openAILoginToOAuthTestHasCookie(cookies []openAILoginHTTPCookie, name, domain string) bool {
	for _, cookie := range cookies {
		if cookie.Name == name && cookie.Domain == domain {
			return true
		}
	}
	return false
}

func TestOpenAILoginToOAuthPageTypeFromHTML(t *testing.T) {
	require.Equal(t, openAILoginToOAuthPageConsent, openAILoginToOAuthPageTypeFromHTML("please consent to continue"))
	require.Equal(t, openAILoginPageLoginPassword, openAILoginToOAuthPageTypeFromHTML("enter your password"))
	require.Equal(t, openAILoginToOAuthPageWorkspaceSelection, openAILoginToOAuthPageTypeFromHTML("select workspace"))
}

func TestOpenAILoginToOAuthWorkspaceIDFromPayload(t *testing.T) {
	require.Equal(t, "ws-1", openAILoginToOAuthWorkspaceIDFromPayload(map[string]any{"workspace": map[string]any{"id": "ws-1"}}))
	require.Equal(t, "ws-2", openAILoginToOAuthWorkspaceIDFromBody(`{"workspaces":[{"id":"ws-2"}]}`))
}

type openAILoginRecoveryRepository struct {
	service.AccountRepository
	mu        sync.Mutex
	account   *service.Account
	failure   string
	tempUntil *time.Time
}

func (r *openAILoginRecoveryRepository) GetByID(context.Context, int64) (*service.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	account := *r.account
	return &account, nil
}
func (r *openAILoginRecoveryRepository) SetTempUnschedulable(_ context.Context, _ int64, until time.Time, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tempUntil = &until
	return nil
}
func (r *openAILoginRecoveryRepository) SetError(_ context.Context, _ int64, message string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failure = message
	return nil
}

type openAILoginRecoveryAuthorizeFunc func(context.Context, service.OpenAILoginReauthorizeOAuthInput) (*service.Account, error)

func (f openAILoginRecoveryAuthorizeFunc) ReauthorizeOAuthFromEmailOTP(ctx context.Context, input service.OpenAILoginReauthorizeOAuthInput) (*service.Account, error) {
	return f(ctx, input)
}

func TestOpenAILoginToOAuthRecoveryRepositoryErrorsReachQueue(t *testing.T) {
	for _, tc := range []struct {
		name, step       string
		status           int
		provider, manual bool
	}{
		{name: "manual_without_provider", step: "email", manual: true},
		{name: "manual_after_provider_failure", step: "email", provider: true, manual: true},
		{name: "password_rejected", step: "password", status: 400, manual: true},
		{name: "password_timeout", step: "password", status: 408},
		{name: "password_rate_limit", step: "password", status: 429},
		{name: "password_unavailable", step: "password", status: 503},
		{name: "totp_rejected", step: "totp", status: 400, manual: true},
		{name: "totp_timeout", step: "totp", status: 408},
		{name: "totp_rate_limit", step: "totp", status: 429},
		{name: "totp_internal_error", step: "totp", status: 500},
		{name: "totp_gateway_error", step: "totp", status: 502},
		{name: "totp_unavailable", step: "totp", status: 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &openAILoginRecoveryRepository{account: &service.Account{ID: 913, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{
				"email": "fixture@example.com", "login_method": service.OpenAILoginMethodPasswordTOTP,
				"password": "  fixture!$  ", "totp_secret": "JBSWY3DPEHPK3PXP", "chatgpt_account_id": "original", "access_token": "old-token",
			}}}
			session := newFakeOpenAILoginHTTPSession(t)
			requests := 0
			session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				requests++
				return fakeOpenAILoginJSONResponse(req.URL, tc.status, map[string]any{}), nil
			}
			session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				requests++
				return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{}), nil
			}
			fetcher := &fakeOpenAILoginToOAuthFetcher{err: errors.New("fixture mail unavailable")}
			client := &openAILoginToOAuthClient{fetcher: fetcher, manualOTPDelay: time.Millisecond}
			observed := make(chan error, 1)
			reauthorizer := openAILoginRecoveryAuthorizeFunc(func(ctx context.Context, input service.OpenAILoginReauthorizeOAuthInput) (*service.Account, error) {
				authInput := service.OpenAILoginToOAuthAuthorizeInput{LoginMethod: input.LoginMethod, Email: input.Email, Password: input.Password, TOTPSecret: input.TOTPSecret, TOTPMode: input.TOTPMode, ManualOTPProvider: &service.OpenAILoginToOAuthService{}}
				var err error
				switch tc.step {
				case "email":
					if tc.provider {
						authInput.MailProviderID = 1
						authInput.MailboxID = 10
						authInput.Mailbox = "fixture"
					}
					_, err = client.runOAuthOTP(ctx, session, authInput, openAIAuthEmailOTPVerificationURL, service.OpenAILoginToOAuthOTPFailedReason, false, false, &openAILoginToOAuthFlow{})
				case "password":
					_, err = client.runOAuthLoginPassword(ctx, session, openAIAuthPasswordURL, authInput, &openAILoginToOAuthFlow{})
				case "totp":
					_, err = verifyOpenAITOTP(ctx, session, nil, "https://auth.openai.com/mfa-challenge/fixture", authInput, time.Unix(59, 0))
				}
				observed <- err
				return nil, err
			})
			queue := service.NewOpenAIOAuthRecoveryQueue(repo, nil, nil, reauthorizer, nil, nil, nil, nil, 1, 4)
			defer queue.Stop()
			require.NoError(t, queue.TryEnqueueOpenAIOAuthRecovery(913, "oauth_401"))
			var err error
			select {
			case err = <-observed:
			case <-time.After(2 * time.Second):
				t.Fatal("recovery did not return from repository authentication")
			}
			queue.Stop()
			require.Error(t, err)
			if tc.step == "email" {
				require.Equal(t, service.OpenAILoginManualRequiredReason, infraerrors.Reason(err))
				require.Zero(t, requests, "manual intervention must not resend email OTP")
				if tc.provider {
					require.Equal(t, 1, fetcher.Calls())
				}
			} else {
				require.Equal(t, 1, requests)
			}
			if tc.manual {
				require.NotEmpty(t, repo.failure)
			} else {
				require.Empty(t, repo.failure)
			}
			require.NotNil(t, repo.tempUntil)
			require.Equal(t, "old-token", repo.account.GetCredential("access_token"))
			require.NotContains(t, repo.failure, "fixture!$")
			require.NotContains(t, repo.failure, "JBSWY3DPEHPK3PXP")
		})
	}
}

type validatingOpenAIWorkspaceSelector struct {
	fakeOpenAIWorkspaceSelector
	expectedID string
}

func (s *validatingOpenAIWorkspaceSelector) ValidateOpenAIWorkspaceSelection(_ context.Context, workspaceID string) error {
	if workspaceID != s.expectedID {
		return infraerrors.New(http.StatusConflict, service.OpenAILoginManualRequiredReason, "manual authorization required")
	}
	return nil
}

func TestOpenAILoginToOAuthWorkspaceValidationPrecedesSelectionRequest(t *testing.T) {
	for _, source := range []string{"single", "direct"} {
		for _, candidate := range []string{"original", "other"} {
			t.Run(source+"/"+candidate, func(t *testing.T) {
				session := newFakeOpenAILoginHTTPSession(t)
				posts := 0
				session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
					posts++
					require.Equal(t, "original", req.JSON.(map[string]any)["workspace_id"])
					return fakeOpenAILoginJSONResponse(req.URL, http.StatusOK, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=code"}), nil
				}
				payload := map[string]any{"workspace": map[string]any{"id": candidate}}
				if source == "single" {
					payload = map[string]any{"workspaces": []any{map[string]any{"id": candidate}}}
				}
				resp := fakeOpenAILoginJSONResponse(openAILoginToOAuthWorkspaceSelectURL, http.StatusOK, payload)
				selector := &validatingOpenAIWorkspaceSelector{expectedID: "original"}
				_, err := (&openAILoginToOAuthClient{}).runOAuthWorkspaceSelection(context.Background(), session, resp, openAILoginToOAuthWorkspaceSelectURL, selector, &openAILoginToOAuthFlow{})
				if candidate == "original" {
					require.NoError(t, err)
					require.Equal(t, 1, posts)
				} else {
					require.Equal(t, service.OpenAILoginManualRequiredReason, infraerrors.Reason(err))
					require.Zero(t, posts)
				}
			})
		}
	}
}

func TestOpenAILoginToOAuthPasswordFailurePreservesTemporaryErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		reason string
	}{
		{http.StatusUnauthorized, "OPENAI_LOGIN_PASSWORD_REJECTED"},
		{http.StatusTooManyRequests, "OPENAI_LOGIN_RATE_LIMITED"},
		{http.StatusRequestTimeout, service.OpenAILoginToOAuthAuthorizationFailedReason},
		{http.StatusInternalServerError, service.OpenAILoginToOAuthAuthorizationFailedReason},
		{http.StatusServiceUnavailable, service.OpenAILoginToOAuthAuthorizationFailedReason},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			session := newFakeOpenAILoginHTTPSession(t)
			session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				return fakeOpenAILoginJSONResponse(req.URL, tc.status, map[string]any{"error": "fixture upstream failure"}), nil
			}
			_, err := (&openAILoginToOAuthClient{}).runOAuthLoginPassword(context.Background(), session, openAIAuthPasswordURL,
				service.OpenAILoginToOAuthAuthorizeInput{Email: "fixture@example.com", LoginMethod: service.OpenAILoginMethodPasswordTOTP, Password: &service.OpenAIAccountPasswordInput{Password: "fixture"}}, &openAILoginToOAuthFlow{})
			require.Equal(t, tc.reason, infraerrors.Reason(err))
		})
	}
}

func TestOpenAILoginToOAuthCreatedPasswordMatchesSuccessfulRegistration(t *testing.T) {
	for _, supplied := range []string{"", "  P!$特殊\\\"  "} {
		for _, status := range []int{http.StatusOK, http.StatusBadRequest} {
			t.Run(supplied+"/"+http.StatusText(status), func(t *testing.T) {
				session := newFakeOpenAILoginHTTPSession(t)
				client := &openAILoginToOAuthClient{}
				var actual, created string
				session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
					require.Equal(t, openAILoginToOAuthRegisterAccountURL, req.URL)
					actual = req.JSON.(map[string]any)["password"].(string)
					return fakeOpenAILoginJSONResponse(req.URL, status, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=created&state=expected"}), nil
				}
				_, err := client.runOAuthCreatePassword(context.Background(), session, openAILoginToOAuthCreatePasswordURL, service.OpenAILoginToOAuthAuthorizeInput{
					Email: "created@example.com", Password: &service.OpenAIAccountPasswordInput{Password: supplied}, CreatedPassword: &created,
				}, &openAILoginToOAuthFlow{})
				if status != http.StatusOK {
					require.Error(t, err)
					require.Empty(t, created)
					return
				}
				require.NoError(t, err)
				require.NotEmpty(t, actual)
				require.Equal(t, actual, created)
				if supplied != "" {
					require.Equal(t, supplied, actual)
				}
				encoded, err := json.Marshal(service.OpenAILoginToOAuthAuthorizeInput{CreatedPassword: &created})
				require.NoError(t, err)
				require.NotContains(t, string(encoded), "CreatedPassword")
				require.NotContains(t, string(encoded), created)
			})
		}
	}
}

func TestOpenAILoginToOAuthWorkspaceOptionDisplayFields(t *testing.T) {
	options := openAILoginToOAuthWorkspaceOptionsFromAny([]any{
		map[string]any{"id": "  original-id  ", "name": nil, "kind": "personal", "profile_picture_alt_text": "Techno Hochberg", "totp_secret": "fixture-secret"},
		map[string]any{"id": "missing"},
		map[string]any{"id": "null", "kind": nil, "profile_picture_alt_text": nil},
		map[string]any{"id": "org-a", "kind": "organization", "name": "Team A"},
	})
	require.Len(t, options, 4)
	require.Equal(t, "organization", options[3].Kind)
	require.Equal(t, "personal", options[0].Kind)
	require.Equal(t, "Techno Hochberg", options[0].ProfilePictureAltText)
	require.Empty(t, options[1].Kind)
	require.Empty(t, options[2].ProfilePictureAltText)
	encoded, err := json.Marshal(options)
	require.NoError(t, err)
	require.Contains(t, string(encoded), `"kind":"personal"`)
	require.Contains(t, string(encoded), `"profile_picture_alt_text":"Techno Hochberg"`)
	require.NotContains(t, string(encoded), "fixture-secret")
}

func TestOpenAILoginToOAuthWorkspaceOptionsDoNotExposeRawSensitivePayload(t *testing.T) {
	options := openAILoginToOAuthWorkspaceOptionsFromPayload(map[string]any{
		"workspaces": []any{
			map[string]any{"id": "ws-1", "name": "Personal", "access_token": "secret-token", "password": "secret-password"},
		},
	})
	require.Len(t, options, 1)
	encoded, err := json.Marshal(options)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "raw")
	require.NotContains(t, string(encoded), "secret-token")
	require.NotContains(t, string(encoded), "secret-password")
}

func TestOpenAILoginToOAuthURLJoin(t *testing.T) {
	joined, err := openAILoginToOAuthURLJoin("https://auth.openai.com/path", "/next")
	require.NoError(t, err)
	require.Equal(t, "https://auth.openai.com/next", joined)
	_, err = url.Parse(joined)
	require.NoError(t, err)
}

func TestOpenAILoginToOAuthCookieHeaderEmpty(t *testing.T) {
	require.Equal(t, "", openAILoginToOAuthCookieHeader(nil))
}

func TestOpenAILoginToOAuthResolvePageTypeFromURL(t *testing.T) {
	require.Equal(t, openAILoginPageEmailOTPVerification, openAILoginToOAuthResolvePageType("https://auth.openai.com/email-verification", nil))
	require.Equal(t, openAILoginToOAuthPageConsent, openAILoginToOAuthResolvePageType("https://auth.openai.com/sign-in-with-chatgpt/codex/consent", nil))
	require.Equal(t, openAILoginToOAuthPageWorkspaceSelection, openAILoginToOAuthResolvePageType("https://auth.openai.com/workspace/select", nil))
}

func TestOpenAILoginToOAuthNormalizeRedirectURI(t *testing.T) {
	require.Equal(t, "http://localhost:1455/auth/callback", openAILoginToOAuthNormalizeRedirectURI(""))
	require.Equal(t, "http://localhost/cb", openAILoginToOAuthNormalizeRedirectURI(" http://localhost/cb "))
}

func TestOpenAILoginToOAuthStringContainsAny(t *testing.T) {
	require.True(t, openAILoginToOAuthStringContainsAny("Login Password", "password"))
	require.False(t, openAILoginToOAuthStringContainsAny("Login", "workspace"))
}

func TestOpenAILoginToOAuthVerifiedLoginConsentWorkspaceSequence(t *testing.T) {
	for _, login := range []string{"password", "email", "fallback_missing", "fallback_400", "fallback_401", "create_password"} {
		for _, mfa := range []bool{false, true} {
			name := login + "/without_mfa"
			if mfa {
				name = login + "/with_mfa"
			}
			t.Run(name, func(t *testing.T) {
				session := newFakeOpenAILoginHTTPSession(t)
				client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
				const authURL = "https://auth.openai.com/oauth/authorize?state=fixture-state"
				const callback = "http://localhost:1455/auth/callback?code=fixture-code&state=fixture-state"
				var sequence []string
				page := "login_password"
				if login == "email" {
					page = "email_otp_verification"
				} else if login == "create_password" {
					page = "signup_password"
				}
				session.SetCookie(openAILoginHTTPCookie{Name: "oai-client-auth-session", Value: fakeOpenAIAuthSessionCookieValue(t, map[string]any{"workspaces": []any{map[string]any{"id": "workspace-old-cookie"}}}), Domain: "auth.openai.com", Path: "/"})
				session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
					sequence = append(sequence, "GET "+req.URL)
					switch req.URL {
					case authURL:
						return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": page}}), nil
					case openAILoginToOAuthConsentFallbackURL:
						require.NotNil(t, session.findCookie("fixture-verified-session"))
						return &openAILoginHTTPResponse{StatusCode: 200, URL: req.URL, Body: "consent required"}, nil
					default:
						t.Fatalf("unexpected GET, challenge metadata must survive its validation response: %s", req.URL)
						return nil, nil
					}
				}
				completed := func() map[string]any {
					return map[string]any{
						"continue_url": openAILoginToOAuthConsentFallbackURL, "method": "GET",
						"oai-client-auth-session": map[string]any{
							"workspaces": []any{map[string]any{"id": "workspace-verified", "kind": "personal", "name": nil}},
							// An inventory remains present after verification, without an active challenge.
							"mfa_factors": []any{map[string]any{"id": "fixture-factor", "factor_type": "totp"}},
						},
					}
				}
				session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
					sequence = append(sequence, "POST "+req.URL)
					switch req.URL {
					case openAIAuthPasswordlessOTPSendURL:
						return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{}), nil
					case openAILoginToOAuthPasswordVerifyURL, openAIAuthEmailOTPValidateURL, openAILoginToOAuthRegisterAccountURL:
						if req.URL == openAILoginToOAuthPasswordVerifyURL && (login == "fallback_400" || login == "fallback_401") {
							status := http.StatusBadRequest
							if login == "fallback_401" {
								status = http.StatusUnauthorized
							}
							return fakeOpenAILoginJSONResponse(req.URL, status, map[string]any{"error": map[string]any{"code": "fixture_password_rejected"}}), nil
						}
						session.SetCookie(openAILoginHTTPCookie{Name: "fixture-verified-session", Value: "fixture-session", Domain: "auth.openai.com", Path: "/"})
						if mfa {
							challenge := openAITOTPSelectedFactorFixture()
							openAILoginAnyMap(challenge["oai-client-auth-session"])["workspaces"] = []any{map[string]any{"id": "workspace-before-mfa"}}
							return fakeOpenAILoginJSONResponse(req.URL, 200, challenge), nil
						}
						return fakeOpenAILoginJSONResponse(req.URL, 200, completed()), nil
					case openAILoginAuthOrigin + "/api/accounts/mfa/verify":
						require.True(t, mfa)
						require.NotNil(t, session.findCookie("fixture-verified-session"))
						require.Equal(t, "fixture-factor", req.JSON.(map[string]any)["id"])
						return fakeOpenAILoginJSONResponse(req.URL, 200, completed()), nil
					case openAILoginToOAuthWorkspaceSelectURL:
						require.Equal(t, "GET "+openAILoginToOAuthConsentFallbackURL, sequence[len(sequence)-2])
						require.NotNil(t, session.findCookie("fixture-verified-session"))
						require.Equal(t, map[string]any{"workspace_id": "workspace-verified"}, req.JSON)
						require.Equal(t, openAILoginToOAuthConsentFallbackURL, req.Headers.Get("Referer"))
						return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": callback}), nil
					default:
						t.Fatalf("unexpected POST %s", req.URL)
						return nil, nil
					}
				}
				input := service.OpenAILoginToOAuthAuthorizeInput{
					AuthURL: authURL, State: "fixture-state", Email: "fixture@example.com",
					Password:          &service.OpenAIAccountPasswordInput{Password: "fixture-password"},
					ManualOTPProvider: &fakeManualOTPProvider{}, TOTPMode: "manual", TOTPProvider: &fakeOpenAITOTPProvider{},
				}
				if login == "fallback_missing" {
					input.Password = nil
				}
				result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), input)
				require.NoError(t, err)
				require.Equal(t, "fixture-code", result.Code)
				verifyURL := openAILoginToOAuthPasswordVerifyURL
				expected := []string{"GET " + authURL}
				switch login {
				case "email":
					verifyURL = openAIAuthEmailOTPValidateURL
				case "fallback_missing", "fallback_400", "fallback_401":
					if login != "fallback_missing" {
						expected = append(expected, "POST "+openAILoginToOAuthPasswordVerifyURL)
					}
					expected = append(expected, "POST "+openAIAuthPasswordlessOTPSendURL)
					verifyURL = openAIAuthEmailOTPValidateURL
				case "create_password":
					verifyURL = openAILoginToOAuthRegisterAccountURL
				}
				expected = append(expected, "POST "+verifyURL)
				if mfa {
					expected = append(expected, "POST "+openAILoginAuthOrigin+"/api/accounts/mfa/verify")
				}
				expected = append(expected, "GET "+openAILoginToOAuthConsentFallbackURL, "POST "+openAILoginToOAuthWorkspaceSelectURL)
				require.Equal(t, expected, sequence)
			})
		}
	}
}

func TestOpenAILoginToOAuthWorkspaceCandidatePresence(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload map[string]any
		known   bool
		ids     []string
	}{
		{name: "missing"},
		{name: "challenge id", payload: map[string]any{"id": "fixture-challenge"}},
		{name: "MFA challenge id", payload: map[string]any{"page": map[string]any{"type": "mfa_challenge"}, "id": "fixture-challenge"}},
		{name: "top empty", payload: map[string]any{"workspaces": []any{}}, known: true},
		{name: "nested empty", payload: map[string]any{"oai-client-auth-session": map[string]any{"workspaces": []any{}}}, known: true},
		{name: "top workspace", payload: map[string]any{"workspaces": []any{map[string]any{"id": "fixture-personal"}}}, known: true, ids: []string{"fixture-personal"}},
		{name: "top account", payload: map[string]any{"accounts": []any{map[string]any{"account_id": "fixture-account"}}}, known: true, ids: []string{"fixture-account"}},
		{name: "nested workspace", payload: map[string]any{"oai-client-auth-session": map[string]any{"workspaces": []any{map[string]any{"id": "fixture-personal"}, map[string]any{"id": "fixture-team"}}}}, known: true, ids: []string{"fixture-personal", "fixture-team"}},
		{name: "explicit id", payload: map[string]any{"workspace_id": "fixture-explicit"}, known: true, ids: []string{"fixture-explicit"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options, known := openAILoginToOAuthWorkspaceCandidatesFromPayload(tc.payload)
			require.Equal(t, tc.known, known)
			var ids []string
			for _, option := range options {
				ids = append(ids, option.ID)
			}
			require.Equal(t, tc.ids, ids)
		})
	}
}

func TestOpenAILoginToOAuthWorkspaceCandidatePrecedence(t *testing.T) {
	for _, tc := range []struct {
		name      string
		verified  map[string]any
		consent   map[string]any
		cookie    bool
		selection string
		want      string
	}{
		{name: "verification wins cookie", verified: map[string]any{"workspaces": []any{map[string]any{"id": "fixture-fresh"}}}, cookie: true, want: "fixture-fresh"},
		{name: "verification wins generic consent id", verified: map[string]any{"oai-client-auth-session": map[string]any{"workspaces": []any{map[string]any{"id": "fixture-fresh"}}}}, consent: map[string]any{"id": "fixture-session-id"}, want: "fixture-fresh"},
		{name: "explicit empty blocks generic consent id", verified: map[string]any{"oai-client-auth-session": map[string]any{"workspaces": []any{}}}, consent: map[string]any{"id": "fixture-session-id"}},
		{name: "missing uses cookie", cookie: true, want: "fixture-cookie"},
		{name: "explicit empty blocks cookie", verified: map[string]any{"workspaces": []any{}}, cookie: true},
		{name: "nested empty blocks cookie", verified: map[string]any{"oai-client-auth-session": map[string]any{"workspaces": []any{}}}, cookie: true},
		{name: "challenge id is not workspace", verified: map[string]any{"id": "fixture-challenge"}},
		{name: "workspace page generic id", consent: map[string]any{"page": map[string]any{"type": "workspace_selection"}, "id": "fixture-workspace-page"}, want: "fixture-workspace-page"},
		{name: "consent refreshes candidates", verified: map[string]any{"workspaces": []any{map[string]any{"id": "fixture-prior"}}}, consent: map[string]any{"workspaces": []any{map[string]any{"id": "fixture-consent"}}}, cookie: true, want: "fixture-consent"},
		{name: "consent empty clears candidates", verified: map[string]any{"workspaces": []any{map[string]any{"id": "fixture-prior"}}}, consent: map[string]any{"workspaces": []any{}}, cookie: true},
		{name: "multiple requires selector", verified: map[string]any{"workspaces": []any{map[string]any{"id": "fixture-one"}, map[string]any{"id": "fixture-two"}}}},
		{name: "multiple uses selection", verified: map[string]any{"workspaces": []any{map[string]any{"id": "fixture-one"}, map[string]any{"id": "fixture-two"}}}, selection: "fixture-two", want: "fixture-two"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := newFakeOpenAILoginHTTPSession(t)
			client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
			if tc.cookie {
				session.SetCookie(openAILoginHTTPCookie{Name: "oai-client-auth-session", Value: fakeOpenAIAuthSessionCookieValue(t, map[string]any{"workspaces": []any{map[string]any{"id": "fixture-cookie"}}}), Domain: "auth.openai.com", Path: "/"})
			}
			session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				if req.URL == openAILoginToOAuthConsentFallbackURL {
					payload := map[string]any{"page": map[string]any{"type": "consent"}}
					for key, value := range tc.consent {
						payload[key] = value
					}
					return fakeOpenAILoginJSONResponse(req.URL, 200, payload), nil
				}
				return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": "email_otp_verification"}}), nil
			}
			selectCalls := 0
			session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				if req.URL == openAIAuthEmailOTPValidateURL {
					payload := map[string]any{"continue_url": openAILoginToOAuthConsentFallbackURL}
					for key, value := range tc.verified {
						payload[key] = value
					}
					return fakeOpenAILoginJSONResponse(req.URL, 200, payload), nil
				}
				require.Equal(t, openAILoginToOAuthWorkspaceSelectURL, req.URL)
				selectCalls++
				require.NotEmpty(t, tc.want)
				require.Equal(t, tc.want, req.JSON.(map[string]any)["workspace_id"])
				return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=fixture-code&state=fixture-state"}), nil
			}
			input := service.OpenAILoginToOAuthAuthorizeInput{AuthURL: "https://auth.openai.com/oauth/authorize", State: "fixture-state", Email: "fixture@example.com", ManualOTPProvider: &fakeManualOTPProvider{}}
			if tc.selection != "" {
				input.WorkspaceSelector = &fakeOpenAIWorkspaceSelector{selectedID: tc.selection}
			}
			result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), input)
			if tc.want == "" {
				require.Nil(t, result)
				require.Equal(t, service.OpenAILoginToOAuthWorkspaceSelectionRequiredReason, infraerrors.Reason(err))
				require.Zero(t, selectCalls)
			} else {
				require.NoError(t, err)
				require.Equal(t, "fixture-code", result.Code)
				require.Equal(t, 1, selectCalls)
			}
		})
	}
}

type openAITOTPProviderFunc func(context.Context) (string, error)

func (f openAITOTPProviderFunc) WaitForOpenAITOTP(ctx context.Context) (string, error) { return f(ctx) }

func TestOpenAILoginToOAuthMFABlocksWorkspaceUntilVerified(t *testing.T) {
	for _, scenario := range []string{"required", "rejected", "expired", "cancelled", "repeated_response", "consumed_challenge", "page_variant"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			session := newFakeOpenAILoginHTTPSession(t)
			client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
			mfaCalls := 0
			challenge := func() map[string]any {
				payload := openAITOTPSelectedFactorFixture()
				openAILoginAnyMap(payload["oai-client-auth-session"])["workspaces"] = []any{map[string]any{"id": "fixture-not-yet-authorized"}}
				if scenario == "page_variant" {
					openAILoginAnyMap(payload["page"])["type"] = "mfa_challenge_required"
					payload["continue_url"] = openAILoginToOAuthConsentFallbackURL
				}
				return payload
			}
			session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				if req.URL == "https://auth.openai.com/fixture-resume" {
					return fakeOpenAILoginJSONResponse(req.URL, 200, challenge()), nil
				}
				require.Equal(t, "https://auth.openai.com/oauth/authorize", req.URL)
				return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": "email_otp_verification"}}), nil
			}
			session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				if req.URL == openAIAuthEmailOTPValidateURL {
					return fakeOpenAILoginJSONResponse(req.URL, 200, challenge()), nil
				}
				require.Equal(t, openAILoginAuthOrigin+"/api/accounts/mfa/verify", req.URL, "pending MFA must not select a workspace or grant consent")
				mfaCalls++
				switch scenario {
				case "rejected", "page_variant":
					return fakeOpenAILoginJSONResponse(req.URL, http.StatusUnauthorized, map[string]any{}), nil
				case "expired":
					return fakeOpenAILoginJSONResponse(req.URL, http.StatusGone, map[string]any{}), nil
				case "repeated_response":
					return fakeOpenAILoginJSONResponse(req.URL, 200, challenge()), nil
				case "consumed_challenge":
					return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": "/fixture-resume"}), nil
				default:
					t.Fatal("MFA request must not occur before valid challenge input")
					return nil, nil
				}
			}
			input := service.OpenAILoginToOAuthAuthorizeInput{AuthURL: "https://auth.openai.com/oauth/authorize", State: "fixture-state", Email: "fixture@example.com", ManualOTPProvider: &fakeManualOTPProvider{}, TOTPMode: "manual", TOTPProvider: &fakeOpenAITOTPProvider{}}
			wantReason := "OPENAI_LOGIN_TOTP_REJECTED"
			switch scenario {
			case "required":
				input.TOTPProvider = nil
				wantReason = service.OpenAILoginToOAuthMFAChallengeRequiredReason
			case "expired":
				wantReason = "OPENAI_LOGIN_CHALLENGE_EXPIRED"
			case "cancelled":
				input.TOTPProvider = openAITOTPProviderFunc(func(ctx context.Context) (string, error) { cancel(); return "", ctx.Err() })
			case "repeated_response":
				wantReason = "OPENAI_LOGIN_VERIFICATION_UNKNOWN"
			case "consumed_challenge":
				wantReason = "OPENAI_LOGIN_CHALLENGE_CONSUMED"
			}
			result, err := client.AuthorizeOAuthFromLoginSession(ctx, input)
			require.Nil(t, result)
			if scenario == "cancelled" {
				require.ErrorIs(t, err, context.Canceled)
			} else {
				require.Equal(t, wantReason, infraerrors.Reason(err))
			}
			if scenario == "required" || scenario == "cancelled" {
				require.Zero(t, mfaCalls)
			} else {
				require.Equal(t, 1, mfaCalls)
			}
		})
	}
}

type openAILoginToOAuthSessionFactoryFunc func(string) (openAILoginHTTPSession, error)

func (f openAILoginToOAuthSessionFactoryFunc) NewSession(proxy string) (openAILoginHTTPSession, error) {
	return f(proxy)
}

func TestOpenAILoginToOAuthConcurrentAuthorizationsKeepWorkspaceLocal(t *testing.T) {
	var verified sync.WaitGroup
	verified.Add(2)
	sessions := make(map[string]openAILoginHTTPSession)
	selected := make(chan string, 2)
	for _, flowID := range []string{"fixture-a", "fixture-b"} {
		flowID := flowID
		session := newFakeOpenAILoginHTTPSession(t)
		sessions[flowID] = session
		session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
			if req.URL == openAILoginToOAuthConsentFallbackURL {
				verified.Wait()
				return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": "consent"}}), nil
			}
			return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": "email_otp_verification"}}), nil
		}
		session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
			if req.URL == openAIAuthEmailOTPValidateURL {
				verified.Done()
				return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": openAILoginToOAuthConsentFallbackURL, "oai-client-auth-session": map[string]any{"workspaces": []any{map[string]any{"id": flowID}}}}), nil
			}
			assert.Equal(t, openAILoginToOAuthWorkspaceSelectURL, req.URL)
			assert.Equal(t, flowID, req.JSON.(map[string]any)["workspace_id"])
			selected <- flowID
			return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=" + flowID + "&state=" + flowID}), nil
		}
	}
	client := &openAILoginToOAuthClient{httpClient: openAILoginToOAuthSessionFactoryFunc(func(flowID string) (openAILoginHTTPSession, error) { return sessions[flowID], nil })}
	var complete sync.WaitGroup
	complete.Add(2)
	for _, flowID := range []string{"fixture-a", "fixture-b"} {
		flowID := flowID
		go func() {
			defer complete.Done()
			result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{AuthURL: "https://auth.openai.com/oauth/authorize", State: flowID, ProxyURL: flowID, Email: "fixture@example.com", ManualOTPProvider: &fakeManualOTPProvider{}})
			if assert.NoError(t, err) {
				assert.Equal(t, flowID, result.Code)
			}
		}()
	}
	complete.Wait()
	close(selected)
	var ids []string
	for id := range selected {
		ids = append(ids, id)
	}
	require.ElementsMatch(t, []string{"fixture-a", "fixture-b"}, ids)
}

func TestOpenAILoginToOAuthEmailOTPFollowsMFAChallengeURL(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	var sequence []string
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		sequence = append(sequence, "GET "+req.URL)
		switch req.URL {
		case "https://auth.openai.com/oauth/authorize":
			return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": "email_otp_verification"}}), nil
		case openAILoginAuthOrigin + "/mfa-challenge":
			return fakeOpenAILoginJSONResponse(req.URL, 200, openAITOTPSelectedFactorFixture()), nil
		case openAILoginToOAuthConsentFallbackURL:
			return &openAILoginHTTPResponse{StatusCode: 200, URL: req.URL, Body: "consent required"}, nil
		default:
			t.Fatalf("unexpected GET %s", req.URL)
			return nil, nil
		}
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		sequence = append(sequence, "POST "+req.URL)
		switch req.URL {
		case openAIAuthEmailOTPValidateURL:
			return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": "/mfa-challenge", "method": "GET", "oai-client-auth-session": map[string]any{"workspaces": []any{map[string]any{"id": "fixture-verified"}}}}), nil
		case openAILoginAuthOrigin + "/api/accounts/mfa/verify":
			require.Equal(t, "fixture-factor", req.JSON.(map[string]any)["id"])
			return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": openAILoginToOAuthConsentFallbackURL}), nil
		case openAILoginToOAuthWorkspaceSelectURL:
			require.Equal(t, "fixture-verified", req.JSON.(map[string]any)["workspace_id"])
			return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=fixture-code&state=fixture-state"}), nil
		default:
			t.Fatalf("unexpected POST %s", req.URL)
			return nil, nil
		}
	}
	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{AuthURL: "https://auth.openai.com/oauth/authorize", State: "fixture-state", Email: "fixture@example.com", ManualOTPProvider: &fakeManualOTPProvider{}, TOTPMode: "manual", TOTPProvider: &fakeOpenAITOTPProvider{}})
	require.NoError(t, err)
	require.Equal(t, "fixture-code", result.Code)
	require.Equal(t, []string{"GET https://auth.openai.com/oauth/authorize", "POST " + openAIAuthEmailOTPValidateURL, "GET " + openAILoginAuthOrigin + "/mfa-challenge", "POST " + openAILoginAuthOrigin + "/api/accounts/mfa/verify", "GET " + openAILoginToOAuthConsentFallbackURL, "POST " + openAILoginToOAuthWorkspaceSelectURL}, sequence)
}

func TestOpenAILoginToOAuthWorkspaceURLSupportsPageID(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload map[string]any
	}{
		{name: "page id", payload: map[string]any{"id": "fixture-workspace-page"}},
		{name: "selected workspace id", payload: map[string]any{"workspace_id": "fixture-workspace-page", "workspaces": []any{map[string]any{"id": "fixture-one"}, map[string]any{"id": "fixture-two"}}}},
		{name: "selected workspace object", payload: map[string]any{"workspace": map[string]any{"id": "fixture-workspace-page"}, "workspaces": []any{map[string]any{"id": "fixture-one"}, map[string]any{"id": "fixture-two"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := newFakeOpenAILoginHTTPSession(t)
			client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
			const workspaceURL = "https://auth.openai.com/workspace/select"
			session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				require.Equal(t, workspaceURL, req.URL)
				return fakeOpenAILoginJSONResponse(req.URL, 200, tc.payload), nil
			}
			session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
				require.Equal(t, openAILoginToOAuthWorkspaceSelectURL, req.URL)
				require.Equal(t, "fixture-workspace-page", req.JSON.(map[string]any)["workspace_id"])
				return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=fixture-code&state=fixture-state"}), nil
			}
			result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{AuthURL: workspaceURL, State: "fixture-state"})
			require.NoError(t, err)
			require.Equal(t, "fixture-code", result.Code)
		})
	}
}

func TestOpenAILoginToOAuthNonCodexConsentGrant(t *testing.T) {
	session := newFakeOpenAILoginHTTPSession(t)
	client := &openAILoginToOAuthClient{httpClient: &fakeOpenAILoginHTTPClient{session: session}}
	const consentURL = "https://auth.openai.com/sign-in-with-chatgpt/consent"
	session.getOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, consentURL, req.URL)
		return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"page": map[string]any{"type": "consent"}}), nil
	}
	session.postJSONOverride = func(_ context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
		require.Equal(t, openAILoginToOAuthConsentGrantURL, req.URL)
		require.Equal(t, consentURL, req.Headers.Get("Referer"))
		return fakeOpenAILoginJSONResponse(req.URL, 200, map[string]any{"continue_url": "http://localhost:1455/auth/callback?code=fixture-code&state=fixture-state"}), nil
	}
	result, err := client.AuthorizeOAuthFromLoginSession(context.Background(), service.OpenAILoginToOAuthAuthorizeInput{AuthURL: consentURL, State: "fixture-state"})
	require.NoError(t, err)
	require.Equal(t, "fixture-code", result.Code)
}
