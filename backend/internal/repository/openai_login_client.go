package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/browserhttp"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	openaisentinel "github.com/Wei-Shaw/sub2api/internal/pkg/openaisentinel"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/httputil"
	"github.com/google/uuid"
	"golang.org/x/net/http2"
)

const (
	openAILoginChatGPTHomeURL    = "https://chatgpt.com/"
	openAILoginChatGPTCSRFURL    = "https://chatgpt.com/api/auth/csrf"
	openAILoginChatGPTSigninURL  = "https://chatgpt.com/api/auth/signin/openai"
	openAILoginChatGPTSessionURL = "https://chatgpt.com/api/auth/session"

	openAILoginAuthOrigin             = "https://auth.openai.com"
	openAILoginAuthCreateAccountURL   = "https://auth.openai.com/create-account"
	openAILoginAuthorizeContinueURL   = "https://auth.openai.com/api/accounts/authorize/continue"
	openAILoginChromeFullVersion      = "136.0.0.0"
	openAILoginChromePlatformVersion  = "15.0.0"
	openAILoginChromeClientHintBrands = `"Chromium";v="136", "Google Chrome";v="136", "Not.A/Brand";v="99"`

	openAILoginPageChatGPTCallback         = "chatgpt_callback"
	openAILoginPageAuthLogin               = "auth_login"
	openAILoginPageEmailOTPVerification    = "email_otp_verification"
	openAILoginPageLoginPassword           = "login_password"
	openAILoginPageAddPhone                = "add_phone"
	openAILoginPageAboutYou                = "about_you"
	openAILoginPageSignupPassword          = "signup_password"
	openAILoginFlowAuthorizeContinue       = "authorize_continue"
	openAILoginChallengeRawHTTPSession     = "session"
	openAILoginChallengeRawProxyConfigured = "proxy_configured"
	openAILoginDefaultCookieDomain         = "chatgpt.com"
	openAILoginDefaultCookiePath           = "/"
	openAILoginMaxCallbackRedirectHops     = 8
	openAILoginProductionRequestTimeout    = 30 * time.Second
)

// NewOpenAILoginClient returns the production HTTP-session OpenAI Login client.
func NewOpenAILoginClient() service.OpenAILoginClient {
	return &openAILoginClient{
		httpClient: reqOpenAILoginHTTPClient{},
		newID:      uuid.NewString,
		now:        time.Now,
	}
}

type openAILoginClient struct {
	httpClient      openAILoginHTTPClient
	newID           func() string
	now             func() time.Time
	sentinelBaseURL string
}

type openAILoginHTTPClient interface {
	NewSession(proxyURL string) (openAILoginHTTPSession, error)
}

type openAILoginHTTPSession interface {
	Get(ctx context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error)
	PostForm(ctx context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error)
	PostJSON(ctx context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error)
	SetCookie(cookie openAILoginHTTPCookie)
	Cookies() []openAILoginHTTPCookie
}

type openAILoginHTTPRequest struct {
	URL     string
	Query   url.Values
	Form    url.Values
	Headers http.Header
	JSON    any
}

type openAILoginHTTPResponse struct {
	StatusCode int
	URL        string
	Headers    http.Header
	Body       string
	JSON       map[string]any
}

type openAILoginHTTPCookie struct {
	Name     string
	Value    string
	Domain   string
	Path     string
	Secure   bool
	HTTPOnly bool
}

func (c *openAILoginClient) StartEmailLogin(ctx context.Context, email, proxyURL string, passwordInput ...*service.OpenAIAccountPasswordInput) (*service.OpenAILoginChallenge, error) {
	normalizedEmail := normalizeOpenAILoginClientEmail(email)
	if normalizedEmail == "" {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_EMAIL_REQUIRED", "email is required")
	}

	var requestedPassword *service.OpenAIAccountPasswordInput
	if len(passwordInput) > 0 && passwordInput[0] != nil {
		requestedPassword = &service.OpenAIAccountPasswordInput{Password: passwordInput[0].Password}
	}

	passwordMode, _ := ctx.Value(openAIPasswordLoginContextKey{}).(bool)
	screenHint := "login_or_signup"
	if passwordMode {
		screenHint = "login"
	}
	emitOpenAILoginFlowPhase(ctx, "create", "start", "start openai email login", map[string]string{"email": normalizedEmail})
	session, err := c.newSession(proxyURL)
	if err != nil {
		err = openAILoginBadGatewayError("OPENAI_LOGIN_CLIENT_INIT_FAILED", "failed to initialize openai login http session")
		emitOpenAILoginFlowError(ctx, "create", "start", err)
		return nil, err
	}
	session = newOpenAILoginLoggingSession(ctx, session, "create")

	did := c.generateID()
	loggingID := c.generateID()
	session.SetCookie(openAILoginHTTPCookie{
		Name:   "oai-did",
		Value:  did,
		Domain: openAILoginDefaultCookieDomain,
		Path:   openAILoginDefaultCookiePath,
		Secure: true,
	})

	emitOpenAILoginFlowPhase(ctx, "create", "bootstrap", "bootstrap chatgpt login session", nil)
	if _, err := openAILoginGetSuccess(ctx, session, openAILoginHTTPRequest{
		URL:     openAILoginChatGPTHomeURL,
		Headers: openAILoginHTMLHeaders(openAILoginChatGPTHomeURL),
	}, "OPENAI_LOGIN_BOOTSTRAP_FAILED", "failed to bootstrap chatgpt login session"); err != nil {
		emitOpenAILoginFlowError(ctx, "create", "bootstrap", err)
		return nil, err
	}
	if !passwordMode {
		if _, err := openAILoginGetSuccess(ctx, session, openAILoginHTTPRequest{
			URL:     openAILoginAuthCreateAccountURL,
			Headers: openAILoginHTMLHeaders(openAILoginAuthOrigin + "/"),
		}, "OPENAI_LOGIN_AUTH_PREWARM_FAILED", "failed to prewarm openai auth create account session"); err != nil {
			emitOpenAILoginFlowError(ctx, "create", "bootstrap", err)
			return nil, err
		}
	}

	emitOpenAILoginFlowPhase(ctx, "create", "csrf", "fetch chatgpt csrf token", nil)
	csrfResp, err := openAILoginGetSuccess(ctx, session, openAILoginHTTPRequest{
		URL:     openAILoginChatGPTCSRFURL,
		Headers: openAILoginJSONHeaders(openAILoginChatGPTHomeURL),
	}, "OPENAI_LOGIN_CSRF_FAILED", "failed to fetch chatgpt csrf token")
	if err != nil {
		emitOpenAILoginFlowError(ctx, "create", "csrf", err)
		return nil, err
	}
	csrfToken := openAILoginResponseString(csrfResp, "csrfToken", "csrf_token")
	if csrfToken == "" {
		err := infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_CSRF_TOKEN_MISSING", "chatgpt csrf response did not include a csrf token")
		emitOpenAILoginFlowError(ctx, "create", "csrf", err)
		return nil, err
	}

	emitOpenAILoginFlowPhase(ctx, "create", "signin", "submit chatgpt signin request", nil)
	signinResp, err := openAILoginPostFormSuccess(ctx, session, openAILoginHTTPRequest{
		URL: openAILoginChatGPTSigninURL,
		Query: url.Values{
			"prompt":                  []string{"login"},
			"ext-oai-did":             []string{did},
			"auth_session_logging_id": []string{loggingID},
			"screen_hint":             []string{screenHint},
			"login_hint":              []string{normalizedEmail},
		},
		Form: url.Values{
			"callbackUrl": []string{openAILoginChatGPTHomeURL},
			"csrfToken":   []string{csrfToken},
			"json":        []string{"true"},
		},
		Headers: openAILoginFormHeaders(openAILoginChatGPTHomeURL),
	}, "OPENAI_LOGIN_SIGNIN_FAILED", "failed to submit chatgpt signin request")
	if err != nil {
		emitOpenAILoginFlowError(ctx, "create", "signin", err)
		return nil, err
	}
	authorizeURL := openAILoginResponseString(signinResp, "url", "authorize_url")
	if authorizeURL == "" {
		err := infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_AUTHORIZE_URL_MISSING", "chatgpt signin response did not include an authorize url")
		emitOpenAILoginFlowError(ctx, "create", "signin", err)
		return nil, err
	}

	emitOpenAILoginFlowPhase(ctx, "create", "authorize_continue", "follow authorize redirect", map[string]string{"url": authorizeURL})
	authorizeFinalURL, err := openAILoginFollowHTTPRedirects(ctx, session, authorizeURL, openAILoginChatGPTHomeURL, openAILoginMaxCallbackRedirectHops)
	if err != nil {
		emitOpenAILoginFlowError(ctx, "create", "authorize_continue", err)
		return nil, err
	}

	// A login_hint may take an existing account straight to its next step.
	// Do not submit the identifier again after the login entry has been consumed.
	if passwordMode {
		pageType := resolveChatGPTLoginPageType(authorizeFinalURL)
		switch pageType {
		case openAILoginPageLoginPassword, openAILoginPageEmailOTPVerification, openAILoginPageChatGPTCallback:
			return &service.OpenAILoginChallenge{Email: normalizedEmail, State: pageType, Raw: map[string]any{"continue_url": authorizeFinalURL, openAILoginChallengeRawHTTPSession: session}}, nil
		}
	}

	sentinelToken, err := c.fetchAuthorizeContinueSentinelToken(ctx, session, did, authorizeFinalURL)
	if err != nil {
		emitOpenAILoginFlowError(ctx, "create", "authorize_continue", err)
		return nil, err
	}

	emitOpenAILoginFlowPhase(ctx, "create", "authorize_continue", "continue openai authorize login", map[string]string{"url": authorizeFinalURL})
	continueResp, err := openAILoginPostJSONSuccess(ctx, session, openAILoginHTTPRequest{
		URL: openAILoginAuthorizeContinueURL,
		Headers: openAILoginMergeHeaders(openAILoginJSONHeaders(authorizeFinalURL), http.Header{
			"Origin":                []string{openAILoginAuthOrigin},
			"openai-sentinel-token": []string{openaisentinel.BuildHeader(did, openAILoginFlowAuthorizeContinue, sentinelToken)},
		}),
		JSON: map[string]any{
			"username": map[string]any{
				"value": normalizedEmail,
				"kind":  "email",
			},
			"screen_hint": screenHint,
		},
	}, "OPENAI_LOGIN_AUTHORIZE_CONTINUE_FAILED", "failed to continue openai authorize login")
	if err != nil {
		emitOpenAILoginFlowError(ctx, "create", "authorize_continue", err)
		return nil, err
	}

	pageType := openAILoginNormalizePageType(openAILoginExtractPageType(continueResp))
	continueURL := openAILoginExtractContinueURL(continueResp)
	if pageType == "" {
		pageType = resolveChatGPTLoginPageType(continueURL)
	}
	if pageType == "" {
		pageType = resolveChatGPTLoginPageType(authorizeFinalURL)
	}
	if pageType == "" {
		pageType = openAILoginCreatePageTypeFromHTML(continueResp.Body)
	}
	if continueURL == "" {
		continueURL = authorizeFinalURL
	}
	emitOpenAILoginFlowPhase(ctx, "create", "page", "resolved openai login page", map[string]string{"page_type": pageType, "continue_url": continueURL})

	if passwordMode {
		return &service.OpenAILoginChallenge{Email: normalizedEmail, State: pageType, Raw: map[string]any{"continue_url": continueURL, "response": continueResp, openAILoginChallengeRawHTTPSession: session}}, nil
	}
	switch pageType {
	case openAILoginPageEmailOTPVerification:
		return &service.OpenAILoginChallenge{
			ChallengeID: did,
			State:       pageType,
			Email:       normalizedEmail,
			Raw: map[string]any{
				"did":                                  did,
				"page_type":                            pageType,
				"continue_url":                         continueURL,
				openAILoginChallengeRawHTTPSession:     session,
				openAILoginChallengeRawProxyConfigured: strings.TrimSpace(proxyURL) != "",
			},
		}, nil
	case openAILoginPageSignupPassword:
		emitOpenAILoginFlowPhase(ctx, "create", "signup_password", "create openai account password", nil)
		challenge, err := c.startSignupPasswordEmailOTP(ctx, session, normalizedEmail, continueURL, did, requestedPassword, proxyURL)
		if err != nil {
			emitOpenAILoginFlowError(ctx, "create", "signup_password", err)
			return nil, err
		}
		return challenge, nil
	case openAILoginPageLoginPassword:
		emitOpenAILoginFlowPhase(ctx, "create", "force_otp", "force password login into passwordless otp", nil)
		if err := openAIAuthSendPasswordlessOTP(ctx, session, openAIAuthPasswordURL, "OPENAI_LOGIN_FORCE_OTP_FAILED"); err != nil {
			if appErr, ok := err.(*infraerrors.ApplicationError); ok {
				md := map[string]string{"page_type": openAILoginPageLoginPassword}
				for key, value := range appErr.Metadata {
					md[key] = value
				}
				return nil, appErr.WithMetadata(md)
			}
			return nil, err
		}
		return &service.OpenAILoginChallenge{
			ChallengeID: did,
			State:       openAILoginPageEmailOTPVerification,
			Email:       normalizedEmail,
			Raw: map[string]any{
				"did":                                  did,
				"page_type":                            openAILoginPageEmailOTPVerification,
				"original_page_type":                   openAILoginPageLoginPassword,
				"continue_url":                         openAIAuthEmailOTPVerificationURL,
				"force_otp":                            true,
				openAILoginChallengeRawHTTPSession:     session,
				openAILoginChallengeRawProxyConfigured: strings.TrimSpace(proxyURL) != "",
			},
		}, nil
	default:
		err := infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_UNSUPPORTED_PAGE", "openai login returned an unsupported page")
		emitOpenAILoginFlowError(ctx, "create", "page", err)
		return nil, err
	}
}

func (c *openAILoginClient) startSignupPasswordEmailOTP(ctx context.Context, session openAIAuthHTTPSession, email, currentURL, did string, input *service.OpenAIAccountPasswordInput, proxyURL string) (*service.OpenAILoginChallenge, error) {
	referer := normalizeOpenAILoginAuthURL(currentURL)
	if referer == "" || !strings.Contains(strings.ToLower(referer), "create-account/password") {
		referer = openAILoginToOAuthCreatePasswordURL
	}
	password := strings.TrimSpace("")
	if input != nil {
		password = strings.TrimSpace(input.Password)
	}
	if password == "" {
		password = openAILoginToOAuthGeneratedPassword(email)
	}
	if did == "" {
		did = c.generateID()
	}
	resp, err := session.PostJSON(ctx, openAILoginHTTPRequest{
		URL: openAILoginToOAuthRegisterAccountURL,
		Headers: openAILoginMergeHeaders(openAILoginJSONHeaders(referer), http.Header{
			"Origin":                []string{openAILoginAuthOrigin},
			"oai-device-id":         []string{did},
			"openai-sentinel-token": []string{openaisentinel.BuildHeader(did, "username_password_create", openaisentinel.GenerateRequirementsToken(openaisentinel.DefaultUserAgent))},
		}),
		JSON: map[string]any{
			"username": email,
			"password": password,
		},
	})
	if err != nil {
		return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_PASSWORD_CREATE_FAILED", "failed to create openai account password")
	}
	if resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, openAIAuthOTPUpstreamError(resp, "OPENAI_LOGIN_PASSWORD_CREATE_FAILED", "openai account password creation returned a non-success response")
	}

	continueURL := openAILoginExtractContinueURL(resp)
	if continueURL == "" {
		continueURL = resp.Headers.Get("Location")
	}
	if continueURL == "" {
		continueURL = openAIAuthEmailOTPVerificationURL
	}
	continueURL, err = openAILoginToOAuthURLJoin(referer, continueURL)
	if err != nil {
		return nil, err
	}
	return &service.OpenAILoginChallenge{
		ChallengeID: did,
		State:       openAILoginPageEmailOTPVerification,
		Email:       normalizeOpenAILoginClientEmail(email),
		Raw: map[string]any{
			"did":                                  did,
			"page_type":                            openAILoginPageEmailOTPVerification,
			"original_page_type":                   openAILoginPageSignupPassword,
			"continue_url":                         continueURL,
			"password":                             &service.OpenAIAccountPasswordInput{Password: password},
			openAILoginChallengeRawHTTPSession:     session,
			openAILoginChallengeRawProxyConfigured: strings.TrimSpace(proxyURL) != "",
		},
	}, nil
}

func (c *openAILoginClient) ResendEmailOTP(ctx context.Context, challenge *service.OpenAILoginChallenge, proxyURL string) error {
	emitOpenAILoginFlowPhase(ctx, "create", "resend_otp", "resend openai email otp", nil)
	if challenge == nil {
		return infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_CHALLENGE_REQUIRED", "openai login challenge is required")
	}
	session, err := c.sessionFromChallenge(ctx, challenge, proxyURL)
	if err != nil {
		return err
	}
	referer := openAIAuthEmailOTPVerificationURL
	if challenge.Raw != nil {
		forceOTP, _ := challenge.Raw["force_otp"].(bool)
		if forceOTP && (strings.TrimSpace(openAILoginRawString(challenge.Raw, "original_page_type")) == openAILoginPageLoginPassword || strings.TrimSpace(openAILoginRawString(challenge.Raw, "page_type")) == openAILoginPageLoginPassword) {
			return openAIAuthSendPasswordlessOTP(ctx, session, openAIAuthPasswordURL, "OPENAI_LOGIN_EMAIL_OTP_RESEND_FAILED")
		}
		if raw := strings.TrimSpace(openAILoginRawString(challenge.Raw, "continue_url")); raw != "" {
			referer = raw
		}
	}
	return openAIAuthSendEmailOTP(ctx, session, referer, "OPENAI_LOGIN_EMAIL_OTP_RESEND_FAILED")
}

func (c *openAILoginClient) SubmitEmailCode(ctx context.Context, challenge *service.OpenAILoginChallenge, code, proxyURL string) (*service.OpenAILoginSessionCredential, error) {
	emitOpenAILoginFlowPhase(ctx, "create", "submit_code", "submit openai email otp", nil)
	trimmedCode := strings.TrimSpace(code)
	if trimmedCode == "" {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_CODE_REQUIRED", "email code is required")
	}
	if challenge == nil || challenge.Raw == nil {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_CHALLENGE_REQUIRED", "openai login challenge is required")
	}

	session, err := c.sessionFromChallenge(ctx, challenge, proxyURL)
	if err != nil {
		return nil, err
	}
	if pageType := strings.TrimSpace(openAILoginRawString(challenge.Raw, "page_type")); pageType != "" && pageType != openAILoginPageEmailOTPVerification {
		forceOTP, _ := challenge.Raw["force_otp"].(bool)
		if pageType == openAILoginPageLoginPassword && forceOTP {
			// Backward-compatible handling for persisted/in-flight challenges created
			// while the password page was already force-switched to email OTP.
		} else if pageType == openAILoginPageLoginPassword {
			return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_PASSWORD_REQUIRED", "openai account requires password login before email otp can continue")
		} else {
			return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_UNSUPPORTED_PAGE", "openai login challenge has an unsupported page")
		}
	}

	validateResult, err := openAIAuthValidateEmailOTP(ctx, session, trimmedCode, openAIAuthEmailOTPVerificationURL, "OPENAI_LOGIN_EMAIL_OTP_VALIDATE_FAILED")
	if err != nil {
		return nil, err
	}

	continueURL := validateResult.ContinueURL
	if continueURL == "" {
		continueURL = openAILoginRawString(challenge.Raw, "continue_url")
	}
	if resolveChatGPTLoginPageType(continueURL) == openAILoginPageAboutYou || openAILoginNormalizePageType(validateResult.PageType) == openAILoginPageAboutYou {
		emitOpenAILoginFlowPhase(ctx, "create", "about_you", "complete openai account profile", map[string]string{"continue_url": continueURL})
		profile, err := c.completeAboutYou(ctx, session, continueURL, openAILoginProfileFromChallenge(challenge))
		if err != nil {
			return nil, err
		}
		continueURL = profile
	}
	if _, err := openAILoginFollowChatGPTCallback(ctx, session, continueURL); err != nil {
		emitOpenAILoginFlowError(ctx, "create", "callback", err)
		return nil, err
	}
	emitOpenAILoginFlowPhase(ctx, "create", "session", "fetch chatgpt session credential", nil)
	credential, err := c.fetchChatGPTSessionCredential(ctx, session)
	if err != nil {
		emitOpenAILoginFlowError(ctx, "create", "session", err)
		return nil, err
	}
	if credential != nil {
		credential.Password = strings.TrimSpace(openAILoginPasswordFromChallenge(challenge))
	}
	return credential, nil
}

func (c *openAILoginClient) RefreshSession(ctx context.Context, credential *service.OpenAILoginSessionCredential, proxyURL string) (*service.OpenAILoginSessionCredential, error) {
	if credential == nil {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_SESSION_CREDENTIAL_REQUIRED", "openai login session credential is required")
	}
	session, err := c.newSession(proxyURL)
	if err != nil {
		return nil, openAILoginBadGatewayError("OPENAI_LOGIN_CLIENT_INIT_FAILED", "failed to initialize openai login http session")
	}
	openAILoginSeedCredentialCookies(session, credential)
	return c.fetchChatGPTSessionCredential(ctx, session)
}

func (c *openAILoginClient) completeAboutYou(ctx context.Context, session openAIAuthHTTPSession, currentURL string, profile *service.OpenAIAccountProfileInput) (string, error) {
	referer := normalizeOpenAILoginAuthURL(currentURL)
	if referer == "" || !strings.Contains(strings.ToLower(referer), "about-you") {
		referer = openAILoginToOAuthAboutYouURL
	}
	did := c.generateID()
	accountProfile := openAILoginToOAuthResolveProfile(profile, did, c.currentTime())
	resp, err := session.PostJSON(ctx, openAILoginHTTPRequest{
		URL: openAILoginToOAuthCreateAccountURL,
		Headers: openAILoginMergeHeaders(openAILoginJSONHeaders(referer), http.Header{
			"Origin":                []string{openAILoginAuthOrigin},
			"oai-device-id":         []string{did},
			"openai-sentinel-token": []string{openaisentinel.BuildHeader(did, "create_account", openaisentinel.GenerateRequirementsToken(openaisentinel.DefaultUserAgent))},
		}),
		JSON: accountProfile,
	})
	if err != nil {
		return "", openAILoginBadGatewayError("OPENAI_LOGIN_PROFILE_COMPLETE_FAILED", "failed to complete openai account profile")
	}
	if resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, ensureErr := openAILoginEnsureSuccess(resp, nil, "OPENAI_LOGIN_PROFILE_COMPLETE_FAILED", "openai account profile completion returned a non-success response")
		if ensureErr != nil {
			return "", ensureErr
		}
		return "", openAILoginBadGatewayError("OPENAI_LOGIN_PROFILE_COMPLETE_FAILED", "openai account profile completion returned a non-success response")
	}
	continueURL := openAILoginExtractContinueURL(resp)
	if continueURL == "" {
		continueURL = resp.Headers.Get("Location")
	}
	if continueURL == "" {
		return "", openAILoginBadGatewayError("OPENAI_LOGIN_PROFILE_COMPLETE_FAILED", "openai account profile completion did not return a continue url")
	}
	return openAILoginToOAuthURLJoin(referer, continueURL)
}

func openAILoginPasswordFromChallenge(challenge *service.OpenAILoginChallenge) string {
	if challenge == nil || challenge.Raw == nil {
		return ""
	}
	if password, ok := challenge.Raw["password"].(*service.OpenAIAccountPasswordInput); ok && password != nil {
		return strings.TrimSpace(password.Password)
	}
	if passwordMap := openAILoginAnyMap(challenge.Raw["password"]); passwordMap != nil {
		return strings.TrimSpace(openAILoginMapString(passwordMap, "password"))
	}
	return ""
}

func openAILoginProfileFromChallenge(challenge *service.OpenAILoginChallenge) *service.OpenAIAccountProfileInput {
	if challenge == nil || challenge.Raw == nil {
		return nil
	}
	if profile, ok := challenge.Raw["profile"].(*service.OpenAIAccountProfileInput); ok {
		return profile
	}
	if profileMap := openAILoginAnyMap(challenge.Raw["profile"]); profileMap != nil {
		return &service.OpenAIAccountProfileInput{
			Name:      openAILoginMapString(profileMap, "name"),
			Birthdate: openAILoginMapString(profileMap, "birthdate", "birthday"),
		}
	}
	return nil
}

func (c *openAILoginClient) fetchAuthorizeContinueSentinelToken(ctx context.Context, session openAILoginHTTPSession, did, referer string) (string, error) {
	_, sentinelReqURL, _ := openaisentinel.Endpoints(c.sentinelBaseURL)
	referer = strings.TrimSpace(referer)
	if referer == "" {
		referer = openAILoginChatGPTHomeURL
	}
	resp, err := openAILoginPostJSONSuccess(ctx, session, openAILoginHTTPRequest{
		URL: sentinelReqURL,
		Headers: openAILoginMergeHeaders(openAILoginJSONHeaders(referer), http.Header{
			"Origin": []string{"https://chatgpt.com"},
		}),
		JSON: openaisentinel.BuildNoAuthRequestPayload(did, openAILoginFlowAuthorizeContinue),
	}, "OPENAI_LOGIN_SENTINEL_FAILED", "failed to request openai sentinel token")
	if err != nil {
		return "", err
	}
	token := openAILoginExtractSentinelToken(resp)
	if token == "" {
		return "", infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_SENTINEL_TOKEN_MISSING", "openai sentinel response did not include a token")
	}
	return token, nil
}

func (c *openAILoginClient) fetchChatGPTSessionCredential(ctx context.Context, session openAILoginHTTPSession) (*service.OpenAILoginSessionCredential, error) {
	resp, err := openAILoginGetSuccess(ctx, session, openAILoginHTTPRequest{
		URL:     openAILoginChatGPTSessionURL,
		Headers: openAILoginJSONHeaders(openAILoginChatGPTHomeURL),
	}, "OPENAI_LOGIN_SESSION_FETCH_FAILED", "failed to fetch chatgpt auth session")
	if err != nil {
		return nil, err
	}
	payload := openAILoginResponseMap(resp)
	accessToken := openAILoginMapString(payload, "accessToken", "access_token")
	if accessToken == "" {
		return nil, infraerrors.New(http.StatusUnauthorized, "OPENAI_LOGIN_ACCESS_TOKEN_MISSING", "chatgpt auth session did not include an access token")
	}
	credential := buildOpenAILoginSessionCredential(accessToken, session.Cookies(), c.currentTime())
	credential.AuthorizedEmail = openAILoginMapString(openAILoginAnyMap(payload["user"]), "email")
	credential.ExpiresAt = openAILoginMapString(payload, "expires", "expiresAt", "expires_at")
	return credential, nil
}

func (c *openAILoginClient) sessionFromChallenge(ctx context.Context, challenge *service.OpenAILoginChallenge, proxyURL string) (openAILoginHTTPSession, error) {
	if challenge != nil && challenge.Raw != nil {
		if session, ok := challenge.Raw[openAILoginChallengeRawHTTPSession].(openAILoginHTTPSession); ok && session != nil {
			if configured, ok := challenge.Raw[openAILoginChallengeRawProxyConfigured].(bool); ok && configured != (strings.TrimSpace(proxyURL) != "") {
				return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_PROXY_CHANGED", "proxy cannot be changed after the login session has started; please restart openai login")
			}
			return session, nil
		}
	}
	session, err := c.newSession(proxyURL)
	if err != nil {
		return nil, openAILoginBadGatewayError("OPENAI_LOGIN_CLIENT_INIT_FAILED", "failed to initialize openai login http session")
	}
	session = newOpenAILoginLoggingSession(ctx, session, "create")
	if challenge != nil && challenge.Raw != nil {
		if did := openAILoginRawString(challenge.Raw, "did"); did != "" {
			session.SetCookie(openAILoginHTTPCookie{Name: "oai-did", Value: did, Domain: openAILoginDefaultCookieDomain, Path: openAILoginDefaultCookiePath, Secure: true})
		}
	}
	return session, nil
}

func (c *openAILoginClient) newSession(proxyURL string) (openAILoginHTTPSession, error) {
	factory := c.httpClient
	if factory == nil {
		factory = reqOpenAILoginHTTPClient{}
	}
	return factory.NewSession(strings.TrimSpace(proxyURL))
}

func (c *openAILoginClient) generateID() string {
	if c != nil && c.newID != nil {
		if id := strings.TrimSpace(c.newID()); id != "" {
			return id
		}
	}
	return uuid.NewString()
}

func (c *openAILoginClient) currentTime() time.Time {
	if c != nil && c.now != nil {
		return c.now()
	}
	return time.Now()
}

type reqOpenAILoginHTTPClient struct{}

func (reqOpenAILoginHTTPClient) NewSession(proxyURL string) (openAILoginHTTPSession, error) {
	session, err := browserhttp.NewChromeAutoSession(proxyURL,
		browserhttp.WithTimeout(openAILoginProductionRequestTimeout),
		browserhttp.WithUserAgent(openaisentinel.DefaultUserAgent),
		browserhttp.WithInitialURLs(openAILoginChatGPTHomeURL, openAILoginAuthOrigin+"/"),
		browserhttp.WithDefaultCookieDomain(openAILoginDefaultCookieDomain),
		browserhttp.WithDefaultCookiePath(openAILoginDefaultCookiePath),
	)
	if err != nil {
		return nil, err
	}
	return &openAILoginBrowserHTTPSession{
		Session:       session,
		client:        session.HTTPClient(),
		jar:           session.CookieJar(),
		h2Transport:   session.H2Transport(),
		alpnProtocols: session.ALPNProtocols(),
		fingerprint:   session.Fingerprint(),
	}, nil
}

type openAILoginBrowserHTTPSession struct {
	*browserhttp.Session
	client        *http.Client
	jar           http.CookieJar
	h2Transport   *http2.Transport
	alpnProtocols []string
	fingerprint   string
}

func (s *openAILoginBrowserHTTPSession) Get(ctx context.Context, request openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
	resp, err := s.Session.Get(ctx, openAILoginBrowserRequest(request))
	return openAILoginBrowserResponse(resp), err
}

func (s *openAILoginBrowserHTTPSession) PostForm(ctx context.Context, request openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
	resp, err := s.Session.PostForm(ctx, openAILoginBrowserRequest(request))
	return openAILoginBrowserResponse(resp), err
}

func (s *openAILoginBrowserHTTPSession) PostJSON(ctx context.Context, request openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
	resp, err := s.Session.PostJSON(ctx, openAILoginBrowserRequest(request))
	return openAILoginBrowserResponse(resp), err
}

func (s *openAILoginBrowserHTTPSession) SetCookie(cookie openAILoginHTTPCookie) {
	s.Session.SetCookie(browserhttp.Cookie{
		Name:     cookie.Name,
		Value:    cookie.Value,
		Domain:   cookie.Domain,
		Path:     cookie.Path,
		Secure:   cookie.Secure,
		HTTPOnly: cookie.HTTPOnly,
	})
}

func (s *openAILoginBrowserHTTPSession) Cookies() []openAILoginHTTPCookie {
	cookies := s.Session.Cookies()
	out := make([]openAILoginHTTPCookie, 0, len(cookies))
	for _, cookie := range cookies {
		out = append(out, openAILoginHTTPCookie{
			Name:     cookie.Name,
			Value:    cookie.Value,
			Domain:   cookie.Domain,
			Path:     cookie.Path,
			Secure:   cookie.Secure,
			HTTPOnly: cookie.HTTPOnly,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Domain != out[j].Domain {
			return out[i].Domain < out[j].Domain
		}
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func openAILoginBrowserRequest(request openAILoginHTTPRequest) browserhttp.Request {
	return browserhttp.Request{
		URL:     request.URL,
		Query:   request.Query,
		Form:    request.Form,
		Headers: request.Headers,
		JSON:    request.JSON,
	}
}

func openAILoginBrowserResponse(resp *browserhttp.Response) *openAILoginHTTPResponse {
	if resp == nil {
		return nil
	}
	return &openAILoginHTTPResponse{
		StatusCode: resp.StatusCode,
		URL:        resp.URL,
		Headers:    resp.Headers,
		Body:       resp.Body,
		JSON:       resp.JSON,
	}
}

func openAILoginGetSuccess(ctx context.Context, session openAILoginHTTPSession, request openAILoginHTTPRequest, reason, message string) (*openAILoginHTTPResponse, error) {
	resp, err := session.Get(ctx, request)
	return openAILoginEnsureSuccess(resp, err, reason, message)
}

func openAILoginPostFormSuccess(ctx context.Context, session openAILoginHTTPSession, request openAILoginHTTPRequest, reason, message string) (*openAILoginHTTPResponse, error) {
	resp, err := session.PostForm(ctx, request)
	return openAILoginEnsureSuccess(resp, err, reason, message)
}

func openAILoginPostJSONSuccess(ctx context.Context, session openAILoginHTTPSession, request openAILoginHTTPRequest, reason, message string) (*openAILoginHTTPResponse, error) {
	resp, err := session.PostJSON(ctx, request)
	return openAILoginEnsureSuccess(resp, err, reason, message)
}

func openAILoginEnsureSuccess(resp *openAILoginHTTPResponse, err error, reason, message string) (*openAILoginHTTPResponse, error) {
	if err != nil {
		return nil, openAILoginBadGatewayError(reason, message)
	}
	if resp == nil {
		return nil, openAILoginBadGatewayError(reason, message)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, openAILoginUpstreamResponseError(resp, reason, message)
	}
	return resp, nil
}

func openAILoginFollowChatGPTCallback(ctx context.Context, session openAILoginHTTPSession, startURL string) (string, error) {
	currentURL := normalizeOpenAILoginAuthURL(startURL)
	if currentURL == "" {
		currentURL = openAILoginChatGPTHomeURL
	}
	return openAILoginFollowHTTPRedirects(ctx, session, currentURL, openAILoginAuthOrigin, openAILoginMaxCallbackRedirectHops)
}

func openAILoginFollowHTTPRedirects(ctx context.Context, session openAILoginHTTPSession, startURL, referer string, maxHops int) (string, error) {
	currentURL := normalizeOpenAILoginAuthURL(startURL)
	if currentURL == "" {
		currentURL = openAILoginChatGPTHomeURL
	}
	finalURL := currentURL
	if maxHops <= 0 {
		maxHops = openAILoginMaxCallbackRedirectHops
	}
	for hop := 0; hop < maxHops; hop++ {
		resp, err := session.Get(ctx, openAILoginHTTPRequest{
			URL:     currentURL,
			Headers: openAILoginHTMLHeaders(referer),
		})
		if err != nil {
			return "", openAILoginBadGatewayError("OPENAI_LOGIN_CALLBACK_FAILED", "failed to follow openai login callback")
		}
		if resp != nil && strings.TrimSpace(resp.URL) != "" {
			finalURL = resp.URL
		}
		statusCode := 0
		if resp != nil {
			statusCode = resp.StatusCode
		}
		if statusCode >= 200 && statusCode < 300 {
			return finalURL, nil
		}
		if statusCode < 300 || statusCode >= 400 {
			_, ensureErr := openAILoginEnsureSuccess(resp, nil, "OPENAI_LOGIN_CALLBACK_FAILED", "openai login callback returned a non-success response")
			if ensureErr != nil {
				return "", ensureErr
			}
			return "", openAILoginBadGatewayError("OPENAI_LOGIN_CALLBACK_FAILED", "openai login callback returned a non-success response")
		}
		location := ""
		if resp != nil && resp.Headers != nil {
			location = strings.TrimSpace(resp.Headers.Get("Location"))
		}
		if location == "" {
			return "", openAILoginBadGatewayError("OPENAI_LOGIN_CALLBACK_FAILED", "openai login callback redirect did not include a location")
		}
		nextURL, err := url.Parse(location)
		if err != nil {
			return "", openAILoginBadGatewayError("OPENAI_LOGIN_CALLBACK_FAILED", "openai login callback returned an invalid redirect")
		}
		baseURL, _ := url.Parse(finalURL)
		currentURL = baseURL.ResolveReference(nextURL).String()
		finalURL = currentURL
	}
	return "", infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_CALLBACK_REDIRECT_LIMIT", "openai login callback exceeded redirect limit")
}

func buildOpenAILoginSessionCredential(accessToken string, cookies []openAILoginHTTPCookie, savedAt time.Time) *service.OpenAILoginSessionCredential {
	if savedAt.IsZero() {
		savedAt = time.Now()
	}
	serviceCookies := make([]service.OpenAILoginCookie, 0, len(cookies))
	for _, cookie := range cookies {
		name := strings.TrimSpace(cookie.Name)
		if name == "" {
			continue
		}
		serviceCookies = append(serviceCookies, service.OpenAILoginCookie{
			Name:     name,
			Value:    cookie.Value,
			Domain:   strings.TrimPrefix(strings.TrimSpace(cookie.Domain), "."),
			Path:     strings.TrimSpace(cookie.Path),
			Secure:   cookie.Secure,
			HTTPOnly: cookie.HTTPOnly,
		})
	}
	return &service.OpenAILoginSessionCredential{
		AccessToken:  strings.TrimSpace(accessToken),
		Cookies:      serviceCookies,
		CookieHeader: buildOpenAILoginCookieHeader(cookies),
		SavedAt:      savedAt.UTC().Format(time.RFC3339),
	}
}

func buildOpenAILoginCookieHeader(cookies []openAILoginHTTPCookie) string {
	ordered := make([]openAILoginHTTPCookie, 0, len(cookies))
	for _, cookie := range cookies {
		if openAILoginCookieDomainMatches(cookie.Domain, openAILoginDefaultCookieDomain) {
			ordered = append(ordered, cookie)
		}
	}
	for _, cookie := range cookies {
		if !openAILoginCookieDomainMatches(cookie.Domain, openAILoginDefaultCookieDomain) {
			ordered = append(ordered, cookie)
		}
	}

	parts := make([]string, 0, len(ordered))
	seen := make(map[string]struct{}, len(ordered))
	for _, cookie := range ordered {
		name := strings.TrimSpace(cookie.Name)
		if name == "" {
			continue
		}
		if _, ok := seen[strings.ToLower(name)]; ok {
			continue
		}
		seen[strings.ToLower(name)] = struct{}{}
		parts = append(parts, name+"="+cookie.Value)
	}
	return strings.Join(parts, "; ")
}

func openAILoginCookieDomainMatches(domain, target string) bool {
	domain = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(domain)), ".")
	target = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(target)), ".")
	return domain == target || strings.HasSuffix(domain, "."+target)
}

func openAILoginSeedCredentialCookies(session openAILoginHTTPSession, credential *service.OpenAILoginSessionCredential) {
	if session == nil || credential == nil {
		return
	}
	if len(credential.Cookies) > 0 {
		for _, cookie := range credential.Cookies {
			session.SetCookie(openAILoginHTTPCookie{
				Name:     cookie.Name,
				Value:    cookie.Value,
				Domain:   cookie.Domain,
				Path:     cookie.Path,
				Secure:   cookie.Secure,
				HTTPOnly: cookie.HTTPOnly,
			})
		}
		return
	}
	for _, cookie := range parseOpenAILoginCookieHeader(credential.CookieHeader) {
		session.SetCookie(cookie)
	}
}

func parseOpenAILoginCookieHeader(header string) []openAILoginHTTPCookie {
	parts := strings.Split(header, ";")
	cookies := make([]openAILoginHTTPCookie, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, value, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		for _, domain := range []string{openAILoginDefaultCookieDomain, "auth.openai.com"} {
			cookies = append(cookies, openAILoginHTTPCookie{
				Name:   name,
				Value:  strings.TrimSpace(value),
				Domain: domain,
				Path:   openAILoginDefaultCookiePath,
				Secure: true,
			})
		}
	}
	return cookies
}

func openAILoginExtractSentinelToken(resp *openAILoginHTTPResponse) string {
	payload := openAILoginResponseMap(resp)
	if token := openAILoginMapString(payload, "token", "sentinel_token", "sentinelToken", "openai_sentinel_token"); token != "" {
		return token
	}
	if openAILoginHasAnyKey(payload, "c", "p", "t") && resp != nil {
		return strings.TrimSpace(resp.Body)
	}
	if token := openAILoginMapString(payload, "c"); token != "" {
		return token
	}
	if resp != nil && payload == nil {
		return strings.TrimSpace(resp.Body)
	}
	return ""
}

func openAILoginExtractPageType(resp *openAILoginHTTPResponse) string {
	payload := openAILoginResponseMap(resp)
	if payload == nil {
		return ""
	}
	if page := openAILoginAnyMap(payload["page"]); page != nil {
		if pageType := openAILoginMapString(page, "type", "page_type", "pageType"); pageType != "" {
			return pageType
		}
	}
	if pageText := strings.TrimSpace(openAILoginAnyString(payload["page"])); pageText != "" {
		return pageText
	}
	return openAILoginMapString(payload, "page_type", "pageType", "type")
}

func openAILoginExtractContinueURL(resp *openAILoginHTTPResponse) string {
	payload := openAILoginResponseMap(resp)
	if payload == nil {
		return ""
	}
	return openAILoginMapString(payload, "continue_url", "continueUrl", "target_url", "targetUrl", "redirect_url", "redirectUrl", "url")
}

func openAILoginNormalizePageType(pageType string) string {
	switch strings.ToLower(strings.TrimSpace(pageType)) {
	case "signup_password", "create_account_password", "username_password_create", "register_password":
		return openAILoginPageSignupPassword
	case "about_you", "about-you", "create_account":
		return openAILoginPageAboutYou
	case "add_phone", "add-phone", "phone_verification", "phone_otp_verification", "phone_number_verification":
		return openAILoginPageAddPhone
	case "email_otp_verification", "email-verification", "email_otp":
		return openAILoginPageEmailOTPVerification
	case "login_password", "log-in/password":
		return openAILoginPageLoginPassword
	}
	return strings.TrimSpace(pageType)
}

func openAILoginCreatePageTypeFromHTML(body string) string {
	lower := strings.ToLower(body)
	switch {
	case strings.Contains(lower, "create-account/password") || strings.Contains(lower, "create your password") || strings.Contains(lower, "create a password") || strings.Contains(lower, "set password"):
		return openAILoginPageSignupPassword
	case strings.Contains(lower, "email-verification") || strings.Contains(lower, "email otp") || strings.Contains(lower, "verification code"):
		return openAILoginPageEmailOTPVerification
	case strings.Contains(lower, "about-you"):
		return openAILoginPageAboutYou
	case strings.Contains(lower, "add-phone") || strings.Contains(lower, "phone number") || strings.Contains(lower, "sms"):
		return openAILoginPageAddPhone
	}
	return ""
}

func resolveChatGPTLoginPageType(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	path := strings.ToLower(parsed.Path)
	if host == "chatgpt.com" || strings.HasSuffix(host, ".chatgpt.com") {
		return openAILoginPageChatGPTCallback
	}
	if strings.Contains(path, "email-verification") || strings.Contains(path, "email-otp") {
		return openAILoginPageEmailOTPVerification
	}
	if strings.Contains(path, "about-you") {
		return openAILoginPageAboutYou
	}
	if strings.Contains(path, "create-account/password") {
		return openAILoginPageSignupPassword
	}
	if strings.Contains(path, "log-in/password") {
		return openAILoginPageLoginPassword
	}
	if strings.Contains(path, "log-in") {
		return openAILoginPageAuthLogin
	}
	if strings.Contains(path, "add-phone") {
		return openAILoginPageAddPhone
	}
	return ""
}

func openAILoginResponseString(resp *openAILoginHTTPResponse, keys ...string) string {
	return openAILoginMapString(openAILoginResponseMap(resp), keys...)
}

func openAILoginResponseMap(resp *openAILoginHTTPResponse) map[string]any {
	if resp == nil {
		return nil
	}
	if resp.JSON != nil {
		return resp.JSON
	}
	body := strings.TrimSpace(resp.Body)
	if body == "" {
		return nil
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return nil
	}
	return payload
}

func openAILoginResponseURL(resp *openAILoginHTTPResponse, fallback string) string {
	if resp != nil && strings.TrimSpace(resp.URL) != "" {
		return strings.TrimSpace(resp.URL)
	}
	return strings.TrimSpace(fallback)
}

func openAILoginMapString(payload map[string]any, keys ...string) string {
	if payload == nil {
		return ""
	}
	for _, key := range keys {
		if value := strings.TrimSpace(openAILoginAnyString(payload[key])); value != "" {
			return value
		}
	}
	return ""
}

func openAILoginAnyString(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		return v.String()
	default:
		return ""
	}
}

func openAILoginAnyMap(value any) map[string]any {
	switch v := value.(type) {
	case map[string]any:
		return v
	case map[string]string:
		out := make(map[string]any, len(v))
		for key, value := range v {
			out[key] = value
		}
		return out
	default:
		return nil
	}
}

func openAILoginHasAnyKey(payload map[string]any, keys ...string) bool {
	if payload == nil {
		return false
	}
	for _, key := range keys {
		if _, ok := payload[key]; ok {
			return true
		}
	}
	return false
}

func openAILoginRawString(raw map[string]any, key string) string {
	if raw == nil {
		return ""
	}
	return strings.TrimSpace(openAILoginAnyString(raw[key]))
}

func normalizeOpenAILoginAuthURL(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	parsed, err := url.Parse(rawURL)
	if err == nil && parsed.Scheme != "" && parsed.Host != "" {
		return parsed.String()
	}
	joined, err := openAILoginURLJoin(openAILoginAuthOrigin+"/", rawURL)
	if err != nil {
		return ""
	}
	return joined
}

func openAILoginURLJoin(baseURL, ref string) (string, error) {
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return "", err
	}
	reference, err := url.Parse(strings.TrimSpace(ref))
	if err != nil {
		return "", err
	}
	return base.ResolveReference(reference).String(), nil
}

func openAILoginURLHostEndsWith(rawURL, suffix string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	suffix = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(suffix), "."))
	return host == suffix || strings.HasSuffix(host, "."+suffix)
}

func openAILoginHTMLHeaders(referer string) http.Header {
	headers := openAILoginChromeHeaders()
	headers.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	headers.Set("Referer", strings.TrimSpace(referer))
	headers.Set("Upgrade-Insecure-Requests", "1")
	return headers
}

func openAILoginJSONHeaders(referer string) http.Header {
	headers := openAILoginChromeHeaders()
	headers.Set("Accept", "application/json")
	headers.Set("Content-Type", "application/json")
	headers.Set("Referer", strings.TrimSpace(referer))
	return headers
}

func openAILoginFormHeaders(referer string) http.Header {
	headers := openAILoginChromeHeaders()
	headers.Set("Accept", "application/json")
	headers.Set("Content-Type", "application/x-www-form-urlencoded")
	headers.Set("Origin", "https://chatgpt.com")
	headers.Set("Referer", strings.TrimSpace(referer))
	return headers
}

func openAILoginChromeHeaders() http.Header {
	headers := http.Header{}
	headers.Set("User-Agent", openaisentinel.DefaultUserAgent)
	headers.Set("Accept-Language", "en-US,en;q=0.9")
	headers.Set("sec-ch-ua", openAILoginChromeClientHintBrands)
	headers.Set("sec-ch-ua-mobile", "?0")
	headers.Set("sec-ch-ua-platform", "\"Windows\"")
	headers.Set("sec-ch-ua-arch", "\"x86\"")
	headers.Set("sec-ch-ua-bitness", "\"64\"")
	headers.Set("sec-ch-ua-full-version", "\""+openAILoginChromeFullVersion+"\"")
	headers.Set("sec-ch-ua-platform-version", "\""+openAILoginChromePlatformVersion+"\"")
	return headers
}

func openAILoginMergeHeaders(base http.Header, extra http.Header) http.Header {
	merged := base.Clone()
	if merged == nil {
		merged = http.Header{}
	}
	for key, values := range extra {
		if len(values) == 0 {
			continue
		}
		for _, value := range values {
			merged.Add(key, value)
		}
	}
	return merged
}

func cloneOpenAILoginValues(values url.Values) url.Values {
	if values == nil {
		return nil
	}
	cloned := make(url.Values, len(values))
	for key, items := range values {
		cloned[key] = append([]string(nil), items...)
	}
	return cloned
}

func normalizeOpenAILoginClientEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func openAILoginUpstreamResponseError(resp *openAILoginHTTPResponse, reason, message string) *infraerrors.ApplicationError {
	md, upstreamMessage := openAILoginUpstreamResponseMetadata(resp)
	if strings.TrimSpace(upstreamMessage) != "" {
		message = upstreamMessage
	}
	return openAILoginBadGatewayError(reason, message).WithMetadata(md)
}

func openAILoginUpstreamResponseMetadata(resp *openAILoginHTTPResponse) (map[string]string, string) {
	md := map[string]string{}
	if resp == nil {
		return md, ""
	}
	md["upstream_status"] = strconv.Itoa(resp.StatusCode)
	if rawURL := strings.TrimSpace(resp.URL); rawURL != "" {
		md["upstream_url"] = openAILoginFlowSanitizeURL(rawURL)
	}
	body := []byte(resp.Body)
	cloudflareChallenge := httputil.IsCloudflareChallengeResponse(resp.StatusCode, resp.Headers, body)
	upstreamMessage := ""
	if !cloudflareChallenge {
		upstreamCode, extractedMessage := openAILoginExtractUpstreamErrorCodeAndMessage(body)
		if strings.TrimSpace(upstreamCode) != "" {
			md["upstream_error"] = strings.TrimSpace(upstreamCode)
		}
		if strings.TrimSpace(extractedMessage) != "" {
			upstreamMessage = openAILoginFlowSanitizeFreeform(strings.TrimSpace(extractedMessage))
			md["upstream_message"] = upstreamMessage
		}
	}
	if cloudflareChallenge {
		md["cloudflare_challenge"] = "true"
		if rayID := httputil.ExtractCloudflareRayID(resp.Headers, body); rayID != "" {
			md["cf_ray"] = rayID
		}
	}
	return md, upstreamMessage
}

func openAILoginExtractUpstreamErrorCodeAndMessage(body []byte) (string, string) {
	code, message := httputil.ExtractUpstreamErrorCodeAndMessage(body)
	if strings.TrimSpace(code) != "" || strings.TrimSpace(message) != "" {
		return strings.TrimSpace(code), strings.TrimSpace(message)
	}

	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" || !json.Valid([]byte(trimmed)) {
		return "", ""
	}
	var payload any
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return "", ""
	}
	code = openAILoginFirstJSONPathString(payload, []string{"error", "type"}, []string{"error"})
	message = openAILoginFirstJSONPathString(payload,
		[]string{"error_description"},
		[]string{"error", "detail"},
		[]string{"detail"},
		[]string{"title"},
	)
	return strings.TrimSpace(code), strings.TrimSpace(message)
}

func openAILoginFirstJSONPathString(value any, paths ...[]string) string {
	for _, path := range paths {
		if s := strings.TrimSpace(openAILoginJSONPathString(value, path...)); s != "" {
			return s
		}
	}
	return ""
}

func openAILoginJSONPathString(value any, path ...string) string {
	current := value
	for _, segment := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current = object[segment]
	}
	switch typed := current.(type) {
	case string:
		return typed
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(typed)
	case nil:
		return ""
	default:
		return fmt.Sprint(typed)
	}
}

func openAILoginBadGatewayError(reason, message string) *infraerrors.ApplicationError {
	return infraerrors.New(http.StatusBadGateway, reason, message)
}
