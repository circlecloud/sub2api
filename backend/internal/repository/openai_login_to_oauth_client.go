package repository

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"hash/fnv"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/browserhttp"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	openaisentinel "github.com/Wei-Shaw/sub2api/internal/pkg/openaisentinel"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/httputil"
	"github.com/google/uuid"
)

const (
	openAILoginToOAuthMaxSteps                = 25
	openAILoginToOAuthEmailOTPInitialLookback = 30 * time.Second

	openAILoginToOAuthPageConsent              = "consent"
	openAILoginToOAuthPageWorkspaceSelection   = "workspace_selection"
	openAILoginToOAuthPageAboutYou             = "about_you"
	openAILoginToOAuthPageAddPhone             = "add_phone"
	openAILoginToOAuthPageMFA                  = "mfa"
	openAILoginToOAuthPageSignupPassword       = "signup_password"
	openAILoginToOAuthWorkspaceSelectURL       = "https://auth.openai.com/api/accounts/workspace/select"
	openAILoginToOAuthConsentGrantURL          = "https://auth.openai.com/api/accounts/consent/grant"
	openAILoginToOAuthPasswordVerifyURL        = "https://auth.openai.com/api/accounts/password/verify"
	openAILoginToOAuthCreateAccountURL         = "https://auth.openai.com/api/accounts/create_account"
	openAILoginToOAuthRegisterAccountURL       = "https://auth.openai.com/api/accounts/user/register"
	openAILoginToOAuthAboutYouURL              = "https://auth.openai.com/about-you"
	openAILoginToOAuthCreatePasswordURL        = "https://auth.openai.com/create-account/password"
	openAILoginToOAuthConsentFallbackURL       = "https://auth.openai.com/sign-in-with-chatgpt/codex/consent"
	openAILoginToOAuthProductionRequestTimeout = 30 * time.Second
)

type openAILoginToOAuthHTTPClient interface {
	NewSession(proxyURL string) (openAILoginHTTPSession, error)
}

type openAILoginToOAuthClient struct {
	httpClient      openAILoginToOAuthHTTPClient
	fetcher         service.MailCodeFetcher
	newID           func() string
	now             func() time.Time
	manualOTPDelay  time.Duration
	sentinelBaseURL string
}

// Authorization state belongs to one invocation, never to the shared client or credentials.
type openAILoginToOAuthFlow struct {
	workspaceOptions        []service.OpenAIWorkspaceOption
	workspacesKnown         bool
	pendingWorkspaceOptions []service.OpenAIWorkspaceOption
	pendingWorkspacesKnown  bool
	siwc                    bool
	boundClientID           string
	pendingResponse         *openAILoginHTTPResponse
	candidateClientIDs      []string
}

func (f *openAILoginToOAuthFlow) rememberWorkspaces(options []service.OpenAIWorkspaceOption, known bool) {
	if f != nil && known {
		f.workspaceOptions = append([]service.OpenAIWorkspaceOption(nil), options...)
		f.workspacesKnown = true
	}
}

func (f *openAILoginToOAuthFlow) workspaces(session openAILoginHTTPSession, resp *openAILoginHTTPResponse) ([]service.OpenAIWorkspaceOption, bool) {
	options, known := openAILoginToOAuthWorkspaceCandidatesFromPayload(openAILoginResponseMap(resp))
	if known {
		f.rememberWorkspaces(options, true)
		return options, true
	}
	if f != nil && f.workspacesKnown {
		return f.workspaceOptions, true
	}
	options, _ = openAILoginToOAuthWorkspaceCandidatesFromPayload(openAILoginToOAuthAuthSessionCookiePayload(session))
	// Cookie fallback alone does not change the legacy non-Codex grant path.
	return options, false
}

// Password, email OTP and MFA verification share the same post-verification transition.
func (c *openAILoginToOAuthClient) advanceOAuthVerification(ctx context.Context, session openAIAuthHTTPSession, result *openAIAuthOTPValidateResult, referer string, input service.OpenAILoginToOAuthAuthorizeInput, flow *openAILoginToOAuthFlow) (string, error) {
	if flow != nil && flow.siwc {
		if fullSession, ok := session.(openAILoginHTTPSession); ok {
			if err := flow.inspectSIWCResponse(fullSession, result.Response); err != nil {
				return "", err
			}
		}
	}
	if result.MFAChallenge != nil {
		challengeURL := result.ContinueURL
		if challengeURL == "" && openAILoginToOAuthResolvePageType(result.ResponseURL, nil) == openAILoginToOAuthPageMFA {
			challengeURL = result.ResponseURL
		}
		verified, err := verifyOpenAITOTPResult(ctx, session, result.MFAChallenge, challengeURL, input, c.currentTime())
		if err != nil {
			return "", err
		}
		// Challenge-time candidates become selectable only after MFA succeeds.
		if !verified.WorkspacesKnown {
			verified.WorkspaceOptions, verified.WorkspacesKnown = result.WorkspaceOptions, result.WorkspacesKnown
			if !verified.WorkspacesKnown && flow != nil {
				verified.WorkspaceOptions, verified.WorkspacesKnown = flow.pendingWorkspaceOptions, flow.pendingWorkspacesKnown
			}
		}
		if flow != nil {
			flow.pendingWorkspaceOptions, flow.pendingWorkspacesKnown = nil, false
		}
		result = verified
	}
	if flow != nil && flow.siwc {
		flow.pendingResponse = result.Response
		flow.rememberWorkspaces(result.WorkspaceOptions, result.WorkspacesKnown)
		if result.ContinueURL == "" {
			return openAILoginResponseURL(result.Response, referer), nil
		}
	}
	if result.ContinueURL == "" {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthCallbackNotReachedReason, "openai authentication verification did not return a continue url")
	}
	nextURL, err := openAILoginToOAuthURLJoin(referer, result.ContinueURL)
	if err != nil {
		return "", err
	}
	flow.rememberWorkspaces(result.WorkspaceOptions, result.WorkspacesKnown)
	return nextURL, nil
}

func NewOpenAILoginToOAuthClient(fetcher service.MailCodeFetcher) service.OpenAILoginToOAuthClient {
	return &openAILoginToOAuthClient{
		httpClient:     reqOpenAILoginToOAuthHTTPClient{},
		fetcher:        fetcher,
		newID:          uuid.NewString,
		now:            time.Now,
		manualOTPDelay: service.OpenAIEmailOTPManualFallbackDelay,
	}
}

func (c *openAILoginToOAuthClient) AuthorizeOAuthFromLoginSession(ctx context.Context, input service.OpenAILoginToOAuthAuthorizeInput) (*service.OpenAILoginToOAuthAuthorizeResult, error) {
	oauthFlow, err := service.NormalizeOpenAIOAuthFlow(input.OAuthFlow)
	if err != nil {
		return nil, err
	}
	input.OAuthFlow = oauthFlow
	ctx = context.WithValue(ctx, openAIMFAVerifiedContextKey{}, map[string]bool{})
	flow := &openAILoginToOAuthFlow{siwc: input.OAuthFlow == "siwc", boundClientID: input.ClientID}
	if strings.TrimSpace(input.AuthURL) == "" {
		return nil, infraerrors.New(http.StatusBadRequest, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai oauth authorization url is required")
	}
	emitOpenAILoginFlowPhase(ctx, "oauth", "authorize", "start openai login to oauth authorization", nil)
	session, err := c.newSession(input.ProxyURL)
	if err != nil {
		err = infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthAuthorizationFailedReason, "failed to initialize openai oauth authorization session")
		emitOpenAILoginFlowError(ctx, "oauth", "authorize", err)
		return nil, err
	}
	session = newOpenAILoginLoggingSession(ctx, session, "oauth")
	// Direct OAuth login keeps auth.openai.com browser cookies in this flow's jar.
	// Those cookies are OAuth interaction state, not a prerequisite ChatGPT Web session.
	openAILoginToOAuthSeedCredential(session, input.Credential)

	redirectURI := openAILoginToOAuthNormalizeRedirectURI(input.RedirectURI)
	currentURL := strings.TrimSpace(input.AuthURL)
	referer := openAILoginToOAuthInitialReferer(currentURL)
	for step := 0; step < openAILoginToOAuthMaxSteps; step++ {
		emitOpenAILoginFlowPhase(ctx, "oauth", "step", "openai oauth authorization step", map[string]string{"step": strconv.Itoa(step), "current_url": currentURL})
		resp := flow.pendingResponse
		pendingResponse := resp != nil
		flow.pendingResponse = nil
		siwcConsentPage := false
		if resp == nil {
			if result, ok, err := flow.callbackFromURL(currentURL, redirectURI, input.State); ok || err != nil {
				if err != nil {
					return nil, err
				}
				return flow.complete(result, input)
			}
			if flow.siwc && !openAILoginSIWCAuthURL(currentURL) {
				return nil, openAILoginSIWCManualRequired("authorization returned an unsupported destination")
			}
			resp, err = session.Get(ctx, openAILoginHTTPRequest{URL: currentURL, Headers: openAILoginHTMLHeaders(referer)})
			if err != nil {
				return nil, infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthAuthorizationFailedReason, "failed to request openai oauth authorization page")
			}
		}
		workspaceSubmissionResponse := flow.siwc && pendingResponse && openAILoginResponseURL(resp, currentURL) == openAILoginToOAuthWorkspaceSelectURL
		var siwcResponseURL string
		if flow.siwc {
			if err := flow.inspectSIWCResponse(session, resp); err != nil {
				return nil, err
			}
			if workspaceSubmissionResponse && openAILoginExtractPageType(resp) == openAILoginSIWCPageConsent {
				resp, err = flow.getSIWCConsentRoute(ctx, session, resp)
				if err != nil {
					return nil, err
				}
				currentURL = openAILoginResponseURL(resp, currentURL)
				siwcConsentPage = true
			}
			siwcResponseURL, err = openAILoginSIWCResponseURL(resp)
			if err != nil {
				return nil, err
			}
			if siwcResponseURL != "" {
				if result, ok, err := flow.callbackFromURL(siwcResponseURL, redirectURI, input.State); ok || err != nil {
					if err != nil {
						return nil, err
					}
					return flow.complete(result, input)
				}
			}
		}
		if !siwcConsentPage {
			if result, ok, err := c.callbackFromResponse(resp, redirectURI, input.State, currentURL, flow); ok || err != nil {
				if err != nil {
					return nil, err
				}
				return flow.complete(result, input)
			}
		}
		if err := openAILoginToOAuthCheckCloudflare(resp); err != nil {
			return nil, err
		}

		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		if status >= 300 && status < 400 {
			nextURL, err := openAILoginToOAuthRedirectLocation(resp, currentURL)
			if err != nil {
				return nil, err
			}
			referer = currentURL
			currentURL = nextURL
			continue
		}
		if status < 200 || status >= 300 {
			return nil, openAILoginToOAuthUpstreamError(resp, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai oauth authorization returned a non-success response")
		}

		pageType := openAILoginToOAuthResolvePageType(openAILoginResponseURL(resp, currentURL), resp)
		if siwcConsentPage {
			// The routed page remains SIWC even when its body is HTML or only cookies carry metadata.
			pageType = openAILoginSIWCPageConsent
		}
		continueURL := openAILoginExtractContinueURL(resp)
		emitOpenAILoginFlowPhase(ctx, "oauth", "page", "resolved openai oauth page", map[string]string{"step": strconv.Itoa(step), "current_url": currentURL, "page_type": pageType, "continue_url": continueURL})
		if isOpenAITOTPChallenge(resp, continueURL) {
			pageType = openAILoginToOAuthPageMFA
		}
		if flow.siwc && pageType == openAILoginSIWCPageConsent {
			nextURL, err := c.runSIWCConsent(ctx, session, resp, currentURL, input, flow)
			if err != nil {
				return nil, err
			}
			currentURL = nextURL
			continue
		}
		if flow.siwc {
			switch pageType {
			case "", openAILoginPageAuthLogin, openAILoginPageLoginPassword, openAILoginPageEmailOTPVerification, openAILoginToOAuthPageWorkspaceSelection, openAILoginToOAuthPageMFA, openAILoginToOAuthPageAboutYou, openAILoginToOAuthPageSignupPassword, openAILoginToOAuthPageAddPhone:
			default:
				return nil, openAILoginSIWCManualRequired("authorization requires an unsupported page")
			}
		}
		if continueURL != "" && pageType != openAILoginToOAuthPageMFA && !(flow.siwc && pageType == openAILoginToOAuthPageWorkspaceSelection) && !openAILoginToOAuthIsCodexConsent(openAILoginResponseURL(resp, currentURL)) {
			if pageType == openAILoginToOAuthPageConsent || pageType == openAILoginToOAuthPageWorkspaceSelection {
				options, known := openAILoginToOAuthWorkspaceCandidatesFromPayload(openAILoginResponseMap(resp))
				flow.rememberWorkspaces(options, known)
			}
			nextURL, err := openAILoginToOAuthURLJoin(currentURL, continueURL)
			if err != nil {
				return nil, infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai oauth authorization returned an invalid continue url")
			}
			nextPageType := openAILoginToOAuthResolvePageType(nextURL, nil)
			if nextPageType != openAILoginToOAuthPageAboutYou && nextPageType != openAILoginToOAuthPageSignupPassword && nextPageType != openAILoginToOAuthPageAddPhone {
				currentURL = nextURL
				continue
			}
			pageType = nextPageType
			currentURL = nextURL
		}

		switch pageType {
		case openAILoginPageEmailOTPVerification:
			emitOpenAILoginFlowPhase(ctx, "oauth", "email_otp", "run openai oauth email otp", nil)
			nextURL, err := c.runOAuthEmailOTP(ctx, session, input, flow)
			if err != nil {
				return nil, err
			}
			currentURL = nextURL
		case openAILoginPageAuthLogin:
			emitOpenAILoginFlowPhase(ctx, "oauth", "auth_login", "restart openai oauth email login", nil)
			nextURL, err := c.runOAuthAuthLogin(ctx, session, currentURL, input, flow)
			if err != nil {
				return nil, err
			}
			currentURL = nextURL
		case openAILoginPageLoginPassword:
			emitOpenAILoginFlowPhase(ctx, "oauth", "login_password", "submit openai oauth password login", nil)
			nextURL, err := c.runOAuthLoginPassword(ctx, session, currentURL, input, flow)
			if err != nil {
				return nil, err
			}
			currentURL = nextURL
		case openAILoginToOAuthPageSignupPassword:
			if input.LoginMethod == service.OpenAILoginMethodPasswordTOTP {
				return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_REGISTRATION_UNSUPPORTED", "password login requires an existing account")
			}
			emitOpenAILoginFlowPhase(ctx, "oauth", "signup_password", "create openai account password", nil)
			nextURL, err := c.runOAuthCreatePassword(ctx, session, currentURL, input, flow)
			if err != nil {
				return nil, err
			}
			currentURL = nextURL
		case openAILoginToOAuthPageConsent:
			emitOpenAILoginFlowPhase(ctx, "oauth", "consent", "submit openai oauth consent", nil)
			nextURL, err := c.runOAuthConsent(ctx, session, resp, openAILoginResponseURL(resp, currentURL), input.WorkspaceSelector, flow)
			if err != nil {
				return nil, err
			}
			currentURL = nextURL
		case openAILoginToOAuthPageAboutYou:
			emitOpenAILoginFlowPhase(ctx, "oauth", "about_you", "complete openai account profile", nil)
			nextURL, err := c.runOAuthAboutYou(ctx, session, currentURL, input.Profile, flow)
			if err != nil {
				return nil, err
			}
			currentURL = nextURL
		case openAILoginToOAuthPageWorkspaceSelection:
			// The submission URL can still look like a workspace page after a response with no next step.
			if workspaceSubmissionResponse && siwcResponseURL == "" && openAILoginExtractPageType(resp) == "" {
				payload := openAILoginResponseMap(resp)
				_, hasWorkspaceCandidates := openAILoginToOAuthWorkspaceCandidatesFromPayload(payload)
				if !hasWorkspaceCandidates && openAILoginToOAuthWorkspaceID(resp) == "" && (payload != nil || openAILoginToOAuthPageTypeFromHTML(resp.Body) == "") {
					return nil, infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthCallbackNotReachedReason, "openai oauth workspace selection did not return a continuation")
				}
			}
			emitOpenAILoginFlowPhase(ctx, "oauth", "workspace_selection", "select openai oauth workspace", nil)
			nextURL, err := c.runOAuthWorkspaceSelection(ctx, session, resp, currentURL, input.WorkspaceSelector, flow)
			if err != nil {
				return nil, err
			}
			currentURL = nextURL
		case openAILoginToOAuthPageAddPhone:
			emitOpenAILoginFlowPhase(ctx, "oauth", "add_phone", "openai oauth requires phone verification", nil)
			return nil, openAILoginToOAuthPhoneVerificationRequired(resp, currentURL)
		case openAILoginToOAuthPageMFA:
			verification := openAIAuthVerificationResult(resp, currentURL)
			if verification.MFAChallenge == nil {
				verification.MFAChallenge = resp
			}
			nextURL, err := c.advanceOAuthVerification(ctx, session, verification, currentURL, input, flow)
			if err != nil {
				return nil, err
			}
			currentURL = nextURL
		default:
			if flow.siwc {
				return nil, openAILoginSIWCManualRequired("authorization returned an unsupported page")
			}
			err := infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai oauth authorization returned an unsupported page")
			emitOpenAILoginFlowError(ctx, "oauth", "page", err)
			return nil, err
		}
		referer = openAILoginResponseURL(resp, currentURL)
	}
	err = infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthCallbackNotReachedReason, "openai oauth callback was not reached")
	emitOpenAILoginFlowError(ctx, "oauth", "max_steps", err)
	return nil, err
}

func (c *openAILoginToOAuthClient) newSession(proxyURL string) (openAILoginHTTPSession, error) {
	factory := c.httpClient
	if factory == nil {
		factory = reqOpenAILoginToOAuthHTTPClient{}
	}
	return factory.NewSession(strings.TrimSpace(proxyURL))
}

func openAILoginToOAuthInitialReferer(authURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(authURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return openAILoginAuthOrigin + "/"
	}
	return parsed.Scheme + "://" + parsed.Host + "/"
}

func (c *openAILoginToOAuthClient) callbackFromResponse(resp *openAILoginHTTPResponse, redirectURI, expectedState, currentURL string, flow *openAILoginToOAuthFlow) (*service.OpenAILoginToOAuthAuthorizeResult, bool, error) {
	if resp == nil {
		return nil, false, nil
	}
	for _, rawURL := range []string{openAILoginResponseURL(resp, currentURL), resp.Headers.Get("Location"), openAILoginToOAuthCallbackURLFromBody(resp.Body, redirectURI)} {
		if rawURL == "" {
			continue
		}
		resolved := rawURL
		if rawURL == resp.Headers.Get("Location") {
			if joined, err := openAILoginToOAuthURLJoin(currentURL, rawURL); err == nil {
				resolved = joined
			}
		}
		if result, ok, err := flow.callbackFromURL(resolved, redirectURI, expectedState); ok || err != nil {
			return result, ok, err
		}
	}
	return nil, false, nil
}

func (c *openAILoginToOAuthClient) runOAuthEmailOTP(ctx context.Context, session openAIAuthHTTPSession, input service.OpenAILoginToOAuthAuthorizeInput, flow *openAILoginToOAuthFlow) (string, error) {
	return c.runOAuthOTP(ctx, session, input, openAIAuthEmailOTPVerificationURL, service.OpenAILoginToOAuthOTPFailedReason, false, false, flow)
}

func (c *openAILoginToOAuthClient) runOAuthForceEmailOTP(ctx context.Context, session openAIAuthHTTPSession, input service.OpenAILoginToOAuthAuthorizeInput, flow *openAILoginToOAuthFlow) (string, error) {
	return c.runOAuthOTP(ctx, session, input, openAIAuthPasswordURL, service.OpenAILoginToOAuthForceOTPFailedReason, true, true, flow)
}

func (c *openAILoginToOAuthClient) runOAuthLoginPassword(ctx context.Context, session openAIAuthHTTPSession, currentURL string, input service.OpenAILoginToOAuthAuthorizeInput, flow *openAILoginToOAuthFlow) (string, error) {
	referer := normalizeOpenAILoginAuthURL(currentURL)
	if referer == "" || !strings.Contains(strings.ToLower(referer), "log-in/password") {
		referer = openAIAuthPasswordURL
	}
	username := normalizeOpenAILoginClientEmail(input.Email)
	if username == "" && input.Credential != nil {
		username = normalizeOpenAILoginClientEmail(openAILoginCredentialEmailFromCookieHeader(input.Credential.CookieHeader))
	}
	if username == "" {
		return "", infraerrors.New(http.StatusConflict, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai oauth password login requires email")
	}
	password := openAILoginToOAuthResolveExistingPassword(input.Password, input.Credential)
	if password == "" {
		if input.LoginMethod == service.OpenAILoginMethodPasswordTOTP {
			return "", infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_PASSWORD_REQUIRED", "password is required")
		}
		return c.runOAuthForceEmailOTP(ctx, session, input, flow)
	}
	did := ""
	if cookieSession, ok := session.(openAILoginHTTPSession); ok {
		did = openAILoginToOAuthSessionCookieValue(cookieSession, "oai-did")
	}
	if did == "" {
		if c != nil && c.newID != nil {
			did = c.newID()
		} else {
			did = uuid.NewString()
		}
	}
	resp, err := session.PostJSON(ctx, openAILoginHTTPRequest{
		URL: openAILoginToOAuthPasswordVerifyURL,
		Headers: openAILoginMergeHeaders(openAILoginJSONHeaders(referer), http.Header{
			"Origin":                []string{openAILoginAuthOrigin},
			"oai-device-id":         []string{did},
			"openai-sentinel-token": []string{openaisentinel.BuildHeader(did, "username_password_login", openaisentinel.GenerateRequirementsToken(openaisentinel.DefaultUserAgent))},
		}),
		// authorize/continue binds the identity; password/verify accepts only the password.
		JSON: map[string]any{"password": password},
	})
	if err != nil {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthAuthorizationFailedReason, "failed to submit openai oauth password login")
	}
	if resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if input.LoginMethod == service.OpenAILoginMethodPasswordTOTP {
			if resp != nil && resp.StatusCode == http.StatusTooManyRequests {
				return "", infraerrors.New(http.StatusTooManyRequests, "OPENAI_LOGIN_RATE_LIMITED", "password verification rate limited")
			}
			if resp == nil || resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= http.StatusInternalServerError {
				return "", openAILoginToOAuthUpstreamError(resp, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai password verification is temporarily unavailable")
			}
			return "", infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_PASSWORD_REJECTED", "password verification rejected")
		}
		if input.LoginMethod != service.OpenAILoginMethodPasswordTOTP && openAILoginToOAuthPasswordVerifyShouldFallback(resp) {
			emitOpenAILoginFlowPhase(ctx, "oauth", "passwordless_fallback", "openai oauth password login failed; fall back to passwordless otp", nil)
			return c.runOAuthForceEmailOTP(ctx, session, input, flow)
		}
		return "", openAILoginToOAuthUpstreamError(resp, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai oauth password login returned a non-success response")
	}
	if input.Credential != nil {
		input.Credential.Password = password
	}
	result := openAIAuthVerificationResult(resp, referer)
	if result.MFAChallenge == nil && result.ContinueURL == "" && (flow == nil || !flow.siwc) {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthCallbackNotReachedReason, "openai oauth password login did not return a target url")
	}
	return c.advanceOAuthVerification(ctx, session, result, referer, input, flow)
}

func openAILoginToOAuthPasswordVerifyShouldFallback(resp *openAILoginHTTPResponse) bool {
	if resp == nil {
		return false
	}
	switch resp.StatusCode {
	case http.StatusBadRequest, http.StatusUnauthorized:
		return true
	default:
		return false
	}
}

func (c *openAILoginToOAuthClient) runOAuthOTP(ctx context.Context, session openAIAuthHTTPSession, input service.OpenAILoginToOAuthAuthorizeInput, sendReferer, sendReason string, sendBeforeFirstWait, sendPasswordless bool, flow *openAILoginToOAuthFlow) (string, error) {
	if err := validateOpenAILoginToOAuthMailboxInput(input); err != nil {
		return "", err
	}
	manualOTP := isOpenAILoginToOAuthManualOTP(input)
	hasMailProvider := input.MailProviderID > 0
	if hasMailProvider && c.fetcher == nil {
		return "", infraerrors.New(http.StatusConflict, service.OpenAILoginToOAuthOTPMailboxRequiredReason, "openai oauth conversion requires a mail code fetcher")
	}
	if !hasMailProvider && !manualOTP {
		return "", infraerrors.New(http.StatusConflict, service.OpenAILoginToOAuthOTPMailboxRequiredReason, "openai oauth conversion requires manual otp input")
	}
	mailboxName := strings.TrimSpace(input.Mailbox)
	if mailboxName == "" {
		mailboxName = strings.TrimSpace(input.Email)
	}
	requestedAt := c.currentTime().Add(-openAILoginToOAuthEmailOTPInitialLookback)
	if sendBeforeFirstWait {
		sentAt, err := c.requestOAuthOTP(ctx, session, sendReferer, sendReason, mailboxName, 1, sendPasswordless)
		if err != nil {
			return "", err
		}
		requestedAt = sentAt
	}
	var lastWaitErr error
	for attempt := 1; attempt <= 2; attempt++ {
		service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "phase", Phase: "email_otp_wait", Message: "wait for openai oauth email otp", Metadata: map[string]string{"attempt": strconv.Itoa(attempt), "mailbox": mailboxName}})
		code, waitErr := c.waitOAuthEmailOTPCode(ctx, input, mailboxName, requestedAt, hasMailProvider, manualOTP)
		if waitErr != nil {
			if service.IsTerminalMailCodeError(waitErr) || ctx.Err() != nil || infraerrors.Reason(waitErr) == service.OpenAILoginManualRequiredReason || infraerrors.Reason(waitErr) == "OPENAI_LOGIN_CANCELLED" || infraerrors.Reason(waitErr) == "OPENAI_LOGIN_INTERACTION_EXPIRED" {
				return "", waitErr
			}
			lastWaitErr = waitErr
		} else if strings.TrimSpace(code) != "" {
			result, err := openAIAuthValidateEmailOTP(ctx, session, code, openAIAuthEmailOTPVerificationURL, service.OpenAILoginToOAuthOTPFailedReason)
			if err == nil {
				if flow != nil && flow.siwc {
					if fullSession, ok := session.(openAILoginHTTPSession); ok {
						if err := flow.inspectSIWCResponse(fullSession, result.Response); err != nil {
							return "", err
						}
					}
				}
				if result.MFAChallenge != nil && openAIMFAChallengeID(result.MFAChallenge, result.ContinueURL) == "" && openAILoginToOAuthResolvePageType(result.ContinueURL, nil) == openAILoginToOAuthPageMFA {
					// Keep the existing OTP continuation GET when the challenge page supplies its identifier.
					if flow != nil && result.WorkspacesKnown {
						flow.pendingWorkspaceOptions = append([]service.OpenAIWorkspaceOption(nil), result.WorkspaceOptions...)
						flow.pendingWorkspacesKnown = true
					}
					return openAILoginToOAuthURLJoin(openAIAuthEmailOTPVerificationURL, result.ContinueURL)
				}
				if strings.TrimSpace(result.ContinueURL) == "" && result.MFAChallenge == nil {
					result.ContinueURL = openAIAuthEmailOTPVerificationURL
				}
				return c.advanceOAuthVerification(ctx, session, result, openAIAuthEmailOTPVerificationURL, input, flow)
			}
			if !isOpenAILoginToOAuthWrongEmailOTPError(err) || attempt == 2 {
				return "", normalizeOpenAILoginToOAuthOTPError(err, service.OpenAILoginToOAuthOTPFailedReason)
			}
			service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "phase", Phase: "email_otp_wrong_code", Message: "openai oauth email otp was rejected; requesting a new code", Metadata: map[string]string{"attempt": strconv.Itoa(attempt), "mailbox": input.Mailbox}})
		} else if attempt == 2 {
			break
		}
		if attempt == 1 {
			sentAt, err := c.requestOAuthOTP(ctx, session, sendReferer, sendReason, mailboxName, attempt+1, sendPasswordless)
			if err != nil {
				return "", err
			}
			requestedAt = sentAt
		}
	}
	if lastWaitErr != nil {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthOTPFailedReason, "failed to wait for openai oauth email otp").WithCause(lastWaitErr)
	}
	return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthOTPFailedReason, "openai oauth email otp was not found")
}

type openAILoginToOAuthOTPWaitResult struct {
	code string
	err  error
}

func (c *openAILoginToOAuthClient) manualOTPFallbackDelay() time.Duration {
	if c != nil && c.manualOTPDelay != 0 {
		if c.manualOTPDelay < 0 {
			return 0
		}
		return c.manualOTPDelay
	}
	return service.OpenAIEmailOTPManualFallbackDelay
}

func (c *openAILoginToOAuthClient) waitOAuthEmailOTPCode(ctx context.Context, input service.OpenAILoginToOAuthAuthorizeInput, mailboxName string, requestedAt time.Time, hasMailProvider, manualOTP bool) (string, error) {
	if !hasMailProvider {
		return input.ManualOTPProvider.WaitForOpenAIEmailOTP(ctx)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	fetchCh := make(chan openAILoginToOAuthOTPWaitResult, 1)
	go func() {
		otp, err := c.fetcher.WaitForOpenAICode(runCtx, openAILoginToOAuthMailProvider(input), mailboxName, requestedAt)
		code := ""
		if otp != nil {
			code = strings.TrimSpace(otp.Code)
		}
		fetchCh <- openAILoginToOAuthOTPWaitResult{code: code, err: err}
	}()
	if !manualOTP {
		result := <-fetchCh
		return result.code, result.err
	}
	manualCh := make(chan openAILoginToOAuthOTPWaitResult, 1)
	startManualWait := func() {
		go func() {
			code, err := input.ManualOTPProvider.WaitForOpenAIEmailOTP(runCtx)
			manualCh <- openAILoginToOAuthOTPWaitResult{code: strings.TrimSpace(code), err: err}
		}()
	}
	manualDelay := c.manualOTPFallbackDelay()
	var manualTimer *time.Timer
	var manualTimerC <-chan time.Time
	manualChActive := (<-chan openAILoginToOAuthOTPWaitResult)(nil)
	if manualDelay <= 0 {
		startManualWait()
		manualChActive = manualCh
	} else {
		manualTimer = time.NewTimer(manualDelay)
		manualTimerC = manualTimer.C
		defer manualTimer.Stop()
	}
	var fetchResult *openAILoginToOAuthOTPWaitResult
	fetchChActive := fetchCh
	for {
		select {
		case <-manualTimerC:
			startManualWait()
			manualChActive = manualCh
			manualTimerC = nil
		case result := <-manualChActive:
			if result.err != nil && fetchResult != nil && ctx.Err() != nil {
				return fetchResult.code, fetchResult.err
			}
			return result.code, result.err
		case result := <-fetchChActive:
			if service.IsTerminalMailCodeError(result.err) {
				return "", result.err
			}
			if result.err == nil && strings.TrimSpace(result.code) != "" {
				return result.code, nil
			}
			fetchResult = &result
			fetchChActive = nil
		case <-ctx.Done():
			if fetchResult != nil {
				return fetchResult.code, fetchResult.err
			}
			return "", ctx.Err()
		}
	}
}

func (c *openAILoginToOAuthClient) requestOAuthOTP(ctx context.Context, session openAIAuthHTTPSession, sendReferer, sendReason, mailbox string, attempt int, passwordless bool) (time.Time, error) {
	sentAt := c.currentTime()
	phase := "email_otp_resend"
	message := "request openai oauth email otp"
	if passwordless {
		phase = "passwordless_otp_resend"
		message = "request openai oauth passwordless otp"
	}
	service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "phase", Phase: phase, Message: message, Metadata: map[string]string{"attempt": strconv.Itoa(attempt), "mailbox": mailbox}})
	var sendErr error
	if passwordless {
		sendErr = openAIAuthSendPasswordlessOTP(ctx, session, sendReferer, sendReason)
	} else {
		sendErr = openAIAuthSendEmailOTP(ctx, session, sendReferer, sendReason)
	}
	if sendErr != nil {
		return time.Time{}, normalizeOpenAILoginToOAuthOTPError(sendErr, sendReason)
	}
	return sentAt, nil
}

func (c *openAILoginToOAuthClient) runOAuthAuthLogin(ctx context.Context, session openAILoginHTTPSession, currentURL string, input service.OpenAILoginToOAuthAuthorizeInput, flow *openAILoginToOAuthFlow) (string, error) {
	if err := validateOpenAILoginToOAuthMailboxInput(input); err != nil {
		return "", err
	}
	did := openAILoginToOAuthSessionCookieValue(session, "oai-did")
	if did == "" {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai oauth authorization page did not set a device id")
	}
	referer := openAIAuthLoginURL
	sentinelToken, err := c.fetchOAuthAuthorizeContinueSentinelToken(ctx, session, did, referer)
	if err != nil {
		return "", normalizeOpenAILoginToOAuthLoginError(err)
	}
	continueResp, err := session.PostJSON(ctx, openAILoginHTTPRequest{
		URL: openAILoginAuthorizeContinueURL,
		Headers: openAILoginMergeHeaders(openAILoginJSONHeaders(referer), http.Header{
			"Origin":                []string{openAILoginAuthOrigin},
			"openai-sentinel-token": []string{openaisentinel.BuildHeader(did, openAILoginFlowAuthorizeContinue, sentinelToken)},
		}),
		JSON: map[string]any{
			"username": map[string]any{
				"value": input.Email,
				"kind":  "email",
			},
			"screen_hint": "login",
		},
	})
	if err != nil {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthAuthorizationFailedReason, "failed to continue openai oauth login")
	}
	if continueResp == nil || continueResp.StatusCode < 200 || continueResp.StatusCode >= 300 {
		return "", openAILoginToOAuthUpstreamError(continueResp, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai oauth login returned a non-success response")
	}
	if flow != nil && flow.siwc {
		flow.pendingResponse = continueResp
	}
	continueURL := openAILoginExtractContinueURL(continueResp)
	if continueURL == "" {
		continueURL = openAILoginResponseURL(continueResp, currentURL)
	}
	return openAILoginToOAuthURLJoin(referer, continueURL)
}

func (c *openAILoginToOAuthClient) fetchOAuthAuthorizeContinueSentinelToken(ctx context.Context, session openAILoginHTTPSession, did, referer string) (string, error) {
	baseURL := ""
	if c != nil {
		baseURL = c.sentinelBaseURL
	}
	_, sentinelReqURL, _ := openaisentinel.Endpoints(baseURL)
	referer = strings.TrimSpace(referer)
	if referer == "" {
		referer = openAILoginChatGPTHomeURL
	}
	resp, err := session.PostJSON(ctx, openAILoginHTTPRequest{
		URL: sentinelReqURL,
		Headers: openAILoginMergeHeaders(openAILoginJSONHeaders(referer), http.Header{
			"Origin": []string{"https://chatgpt.com"},
		}),
		JSON: openaisentinel.BuildNoAuthRequestPayload(did, openAILoginFlowAuthorizeContinue),
	})
	if err != nil {
		return "", err
	}
	if resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", openAILoginToOAuthUpstreamError(resp, service.OpenAILoginToOAuthAuthorizationFailedReason, "failed to request openai sentinel token")
	}
	token := openAILoginExtractSentinelToken(resp)
	if token == "" {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai sentinel response did not include a token")
	}
	return token, nil
}

func normalizeOpenAILoginToOAuthLoginError(err error) error {
	if err == nil {
		return nil
	}
	app := infraerrors.FromError(err)
	if app == nil {
		return err
	}
	return infraerrors.New(int(app.Code), service.OpenAILoginToOAuthAuthorizationFailedReason, app.Message).WithMetadata(app.Metadata).WithCause(err)
}

func openAILoginToOAuthIsCodexConsent(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	return err == nil && parsed.Hostname() == "auth.openai.com" && strings.TrimRight(parsed.Path, "/") == "/sign-in-with-chatgpt/codex/consent"
}

func (c *openAILoginToOAuthClient) runOAuthConsent(ctx context.Context, session openAILoginHTTPSession, pageResp *openAILoginHTTPResponse, currentURL string, selector service.OpenAIWorkspaceSelectionProvider, flow *openAILoginToOAuthFlow) (string, error) {
	referer := strings.TrimSpace(currentURL)
	if referer == "" || !strings.Contains(strings.ToLower(referer), "consent") {
		referer = openAILoginToOAuthConsentFallbackURL
	}
	options, known := flow.workspaces(session, pageResp)
	if openAILoginToOAuthIsCodexConsent(currentURL) || known || openAILoginToOAuthWorkspaceID(pageResp) != "" || len(options) > 0 {
		return c.runOAuthWorkspaceSelection(ctx, session, pageResp, referer, selector, flow)
	}
	headers := openAILoginJSONHeaders(referer)
	headers.Set("Origin", openAILoginAuthOrigin)
	headers.Set("Accept", "application/json, text/plain, */*")
	resp, err := session.PostJSON(ctx, openAILoginHTTPRequest{
		URL:     openAILoginToOAuthConsentGrantURL,
		Headers: headers,
		JSON:    map[string]any{},
	})
	if err != nil {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthAuthorizationFailedReason, "failed to submit openai oauth consent")
	}
	if resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", openAILoginToOAuthUpstreamError(resp, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai oauth consent returned a non-success response")
	}
	continueURL := openAILoginExtractContinueURL(resp)
	if continueURL == "" {
		continueURL = resp.Headers.Get("Location")
	}
	if continueURL == "" {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthCallbackNotReachedReason, "openai oauth consent did not return a continue url")
	}
	return openAILoginToOAuthURLJoin(referer, continueURL)
}

func (c *openAILoginToOAuthClient) runOAuthCreatePassword(ctx context.Context, session openAIAuthHTTPSession, currentURL string, input service.OpenAILoginToOAuthAuthorizeInput, flow *openAILoginToOAuthFlow) (string, error) {
	referer := normalizeOpenAILoginAuthURL(currentURL)
	if referer == "" || !strings.Contains(strings.ToLower(referer), "create-account/password") {
		referer = openAILoginToOAuthCreatePasswordURL
	}
	username := normalizeOpenAILoginClientEmail(input.Email)
	if username == "" && input.Credential != nil {
		username = normalizeOpenAILoginClientEmail(openAILoginCredentialEmailFromCookieHeader(input.Credential.CookieHeader))
	}
	if username == "" {
		return "", infraerrors.New(http.StatusConflict, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai account password creation requires email")
	}
	password := openAILoginToOAuthResolvePassword(input.Password, input.Credential, username)
	if password == "" {
		password = openAILoginToOAuthGeneratedPassword(username)
	}
	did := ""
	if c != nil && c.newID != nil {
		did = c.newID()
	} else {
		did = uuid.NewString()
	}
	resp, err := session.PostJSON(ctx, openAILoginHTTPRequest{
		URL: openAILoginToOAuthRegisterAccountURL,
		Headers: openAILoginMergeHeaders(openAILoginJSONHeaders(referer), http.Header{
			"Origin":                []string{openAILoginAuthOrigin},
			"oai-device-id":         []string{did},
			"openai-sentinel-token": []string{openaisentinel.BuildHeader(did, "username_password_create", openaisentinel.GenerateRequirementsToken(openaisentinel.DefaultUserAgent))},
		}),
		JSON: map[string]any{
			"username": username,
			"password": password,
		},
	})
	if err != nil {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthAuthorizationFailedReason, "failed to create openai account password")
	}
	if resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", openAILoginToOAuthUpstreamError(resp, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai account password creation returned a non-success response")
	}
	if input.Credential != nil {
		input.Credential.Password = password
	}
	if input.CreatedPassword != nil {
		*input.CreatedPassword = password
	}
	result := openAIAuthVerificationResult(resp, referer)
	if result.MFAChallenge == nil && result.ContinueURL == "" && (flow == nil || !flow.siwc) {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthCallbackNotReachedReason, "openai account password creation did not return a continue url")
	}
	return c.advanceOAuthVerification(ctx, session, result, referer, input, flow)
}

func (c *openAILoginToOAuthClient) runOAuthAboutYou(ctx context.Context, session openAIAuthHTTPSession, currentURL string, profile *service.OpenAIAccountProfileInput, flow *openAILoginToOAuthFlow) (string, error) {
	referer := strings.TrimSpace(currentURL)
	if referer == "" || !strings.Contains(strings.ToLower(referer), "about-you") {
		referer = openAILoginToOAuthAboutYouURL
	}
	did := ""
	if c != nil && c.newID != nil {
		did = c.newID()
	} else {
		did = uuid.NewString()
	}
	accountProfile := openAILoginToOAuthResolveProfile(profile, did, c.currentTime())
	createResp, err := session.PostJSON(ctx, openAILoginHTTPRequest{
		URL: openAILoginToOAuthCreateAccountURL,
		Headers: openAILoginMergeHeaders(openAILoginJSONHeaders(referer), http.Header{
			"Origin":                []string{openAILoginAuthOrigin},
			"oai-device-id":         []string{did},
			"openai-sentinel-token": []string{openaisentinel.BuildHeader(did, "create_account", openaisentinel.GenerateRequirementsToken(openaisentinel.DefaultUserAgent))},
		}),
		JSON: accountProfile,
	})
	if err != nil {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthAuthorizationFailedReason, "failed to complete openai account profile")
	}
	if createResp == nil || createResp.StatusCode < 200 || createResp.StatusCode >= 300 {
		return "", openAILoginToOAuthUpstreamError(createResp, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai account profile completion returned a non-success response")
	}
	if flow != nil && flow.siwc {
		flow.pendingResponse = createResp
		return openAILoginResponseURL(createResp, referer), nil
	}
	continueURL := openAILoginExtractContinueURL(createResp)
	if continueURL == "" {
		continueURL = createResp.Headers.Get("Location")
	}
	if continueURL == "" {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthCallbackNotReachedReason, "openai account profile completion did not return a continue url")
	}
	return openAILoginToOAuthURLJoin(referer, continueURL)
}

func (c *openAILoginToOAuthClient) runOAuthWorkspaceSelection(ctx context.Context, session openAILoginHTTPSession, resp *openAILoginHTTPResponse, currentURL string, selector service.OpenAIWorkspaceSelectionProvider, flow *openAILoginToOAuthFlow) (string, error) {
	options, known := flow.workspaces(session, resp)
	workspaceID := ""
	if !known {
		workspaceID = openAILoginToOAuthWorkspaceID(resp)
	}
	if workspaceID == "" {
		if len(options) == 1 {
			workspaceID = options[0].ID
		} else if len(options) > 1 && selector != nil {
			selected, err := selector.WaitForOpenAIWorkspaceSelection(ctx, options)
			if err != nil {
				return "", err
			}
			workspaceID = strings.TrimSpace(selected)
		}
	}
	if workspaceID == "" {
		return "", infraerrors.New(http.StatusConflict, service.OpenAILoginToOAuthWorkspaceSelectionRequiredReason, "openai oauth authorization requires workspace selection")
	}
	if len(options) > 0 {
		found := false
		for _, option := range options {
			if option.ID == workspaceID {
				found = true
				break
			}
		}
		if !found {
			return "", infraerrors.New(http.StatusBadRequest, service.OpenAILoginToOAuthWorkspaceSelectionRequiredReason, "selected workspace is not a candidate")
		}
	}
	if validator, ok := selector.(service.OpenAIWorkspaceSelectionValidator); ok {
		if err := validator.ValidateOpenAIWorkspaceSelection(ctx, workspaceID); err != nil {
			return "", err
		}
	}
	selectResp, err := session.PostJSON(ctx, openAILoginHTTPRequest{
		URL: openAILoginToOAuthWorkspaceSelectURL,
		Headers: openAILoginMergeHeaders(openAILoginJSONHeaders(currentURL), http.Header{
			"Origin": []string{openAILoginAuthOrigin},
		}),
		JSON: map[string]any{
			"workspace_id": workspaceID,
		},
	})
	if err != nil {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthAuthorizationFailedReason, "failed to select openai oauth workspace")
	}
	if selectResp == nil || selectResp.StatusCode < 200 || selectResp.StatusCode >= 300 {
		return "", openAILoginToOAuthUpstreamError(selectResp, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai oauth workspace selection returned a non-success response")
	}
	if flow != nil && flow.siwc {
		flow.pendingResponse = selectResp
		return openAILoginResponseURL(selectResp, currentURL), nil
	}
	continueURL := openAILoginExtractContinueURL(selectResp)
	if continueURL == "" {
		continueURL = selectResp.Headers.Get("Location")
	}
	if continueURL == "" {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthCallbackNotReachedReason, "openai oauth workspace selection did not return a continue url")
	}
	return openAILoginToOAuthURLJoin(currentURL, continueURL)
}

func (c *openAILoginToOAuthClient) currentTime() time.Time {
	if c != nil && c.now != nil {
		return c.now()
	}
	return time.Now()
}

func openAILoginToOAuthSessionCookieValue(session openAILoginHTTPSession, name string) string {
	if session == nil {
		return ""
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	cookies := session.Cookies()
	for _, domain := range []string{"auth.openai.com", "openai.com", openAILoginDefaultCookieDomain} {
		for _, cookie := range cookies {
			if !strings.EqualFold(strings.TrimSpace(cookie.Name), name) {
				continue
			}
			if !strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(cookie.Domain), "."), domain) {
				continue
			}
			if value := strings.TrimSpace(cookie.Value); value != "" {
				return value
			}
		}
	}
	for _, cookie := range cookies {
		if strings.EqualFold(strings.TrimSpace(cookie.Name), name) {
			if value := strings.TrimSpace(cookie.Value); value != "" {
				return value
			}
		}
	}
	return ""
}

type reqOpenAILoginToOAuthHTTPClient struct{}

func (reqOpenAILoginToOAuthHTTPClient) NewSession(proxyURL string) (openAILoginHTTPSession, error) {
	session, err := browserhttp.NewChromeAutoSession(proxyURL,
		browserhttp.WithTimeout(openAILoginToOAuthProductionRequestTimeout),
		browserhttp.WithUserAgent(openaisentinel.DefaultUserAgent),
		browserhttp.WithDefaultCookieDomain(openAILoginDefaultCookieDomain),
		browserhttp.WithDefaultCookiePath(openAILoginDefaultCookiePath),
	)

	if err != nil {
		return nil, err
	}
	return &openAILoginBrowserHTTPSession{Session: session, client: session.HTTPClient(), jar: session.CookieJar(), h2Transport: session.H2Transport(), alpnProtocols: session.ALPNProtocols(), fingerprint: session.Fingerprint()}, nil
}

func openAILoginToOAuthMailProvider(input service.OpenAILoginToOAuthAuthorizeInput) *service.MailCodeProvider {
	if input.MailProvider != nil {
		provider := *input.MailProvider
		provider.ID = input.MailProviderID
		if provider.Config != nil {
			provider.Config = openAILoginToOAuthCloneMap(provider.Config)
		}
		return &provider
	}
	return &service.MailCodeProvider{ID: input.MailProviderID}
}

func openAILoginToOAuthCloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func validateOpenAILoginToOAuthMailboxInput(input service.OpenAILoginToOAuthAuthorizeInput) error {
	if input.MailProviderID > 0 {
		if input.MailboxID <= 0 || strings.TrimSpace(input.Mailbox) == "" || strings.TrimSpace(input.Email) == "" {
			return infraerrors.New(http.StatusConflict, service.OpenAILoginToOAuthOTPMailboxRequiredReason, "openai oauth conversion requires mailbox metadata for email otp")
		}
		return nil
	}
	if isOpenAILoginToOAuthManualOTP(input) {
		if strings.TrimSpace(input.Email) == "" {
			return infraerrors.New(http.StatusConflict, service.OpenAILoginToOAuthOTPMailboxRequiredReason, "openai oauth conversion requires email for manual otp")
		}
		return nil
	}
	return infraerrors.New(http.StatusConflict, service.OpenAILoginToOAuthOTPMailboxRequiredReason, "openai oauth conversion requires mailbox metadata for email otp")
}

func isOpenAILoginToOAuthManualOTP(input service.OpenAILoginToOAuthAuthorizeInput) bool {
	return input.ManualOTPProvider != nil
}

func normalizeOpenAILoginToOAuthOTPError(err error, reason string) error {
	if err == nil {
		return nil
	}
	app := infraerrors.FromError(err)
	if app == nil {
		return err
	}
	return infraerrors.New(int(app.Code), reason, app.Message).WithMetadata(app.Metadata).WithCause(err)
}

func isOpenAILoginToOAuthWrongEmailOTPError(err error) bool {
	app := infraerrors.FromError(err)
	if app == nil {
		return false
	}
	metadata := app.Metadata
	if strings.EqualFold(strings.TrimSpace(metadata["upstream_error"]), "wrong_email_otp_code") {
		return true
	}
	if strings.TrimSpace(metadata["upstream_status"]) != strconv.Itoa(http.StatusUnauthorized) {
		return false
	}
	if !strings.Contains(strings.ToLower(strings.TrimSpace(metadata["upstream_url"])), "/api/accounts/email-otp/validate") {
		return false
	}
	message := strings.ToLower(strings.TrimSpace(metadata["upstream_message"] + " " + app.Message))
	return strings.Contains(message, "wrong code") || strings.Contains(message, "otp")
}

func openAILoginToOAuthResolvePassword(input *service.OpenAIAccountPasswordInput, credential *service.OpenAILoginSessionCredential, seed string) string {
	if password := openAILoginToOAuthResolveExistingPassword(input, credential); password != "" {
		return password
	}
	return openAILoginToOAuthGeneratedPassword(seed)
}

func openAILoginToOAuthResolveExistingPassword(input *service.OpenAIAccountPasswordInput, credential *service.OpenAILoginSessionCredential) string {
	if input != nil {
		if password := input.Password; password != "" {
			return password
		}
	}
	if credential != nil {
		if password := credential.Password; password != "" {
			return password
		}
	}
	return ""
}

func openAILoginToOAuthGeneratedPassword(seed string) string {
	seed = strings.TrimSpace(seed)
	if seed == "" {
		seed = uuid.NewString()
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(seed))
	sum := h.Sum64()
	return "Oai" + strconv.FormatUint(sum, 36) + "!" + strconv.Itoa(int(sum%90)+10) + "aA"
}

func openAILoginCredentialEmailFromCookieHeader(cookieHeader string) string {
	return ""
}

func openAILoginToOAuthResolveProfile(input *service.OpenAIAccountProfileInput, seed string, now time.Time) map[string]any {
	name := ""
	birthdate := ""
	if input != nil {
		name = strings.TrimSpace(input.Name)
		birthdate = strings.TrimSpace(input.Birthdate)
	}
	firstNames := []string{"James", "John", "Robert", "Michael", "William", "David", "Richard", "Joseph", "Thomas", "Charles", "Emma", "Olivia", "Ava", "Isabella", "Sophia", "Mia", "Charlotte", "Amelia", "Harper", "Evelyn"}
	lastNames := []string{"Smith", "Johnson", "Williams", "Brown", "Jones", "Garcia", "Miller", "Davis", "Rodriguez", "Martinez", "Hernandez", "Lopez", "Gonzalez", "Wilson", "Anderson", "Thomas", "Taylor", "Moore", "Jackson", "Martin"}
	seed = strings.TrimSpace(seed)
	if seed == "" {
		seed = uuid.NewString()
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(seed))
	sum := h.Sum64()
	if name == "" {
		name = firstNames[int(sum%uint64(len(firstNames)))] + " " + lastNames[int((sum/uint64(len(firstNames)))%uint64(len(lastNames)))]
	}
	if birthdate == "" {
		if now.IsZero() {
			now = time.Now()
		}
		year := now.Year() - 18 - int((sum/7919)%28)
		month := int((sum/97)%12) + 1
		day := int((sum/997)%28) + 1
		birthdate = time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
	}
	return map[string]any{"name": name, "birthdate": birthdate}
}

func openAILoginToOAuthCheckCloudflare(resp *openAILoginHTTPResponse) error {
	if resp == nil {
		return nil
	}
	body := []byte(resp.Body)
	if httputil.IsCloudflareChallengeResponse(resp.StatusCode, resp.Headers, body) {
		md := map[string]string{"upstream_status": strconv.Itoa(resp.StatusCode)}
		if rawURL := openAILoginFlowSanitizeURL(resp.URL); rawURL != "" {
			md["upstream_url"] = rawURL
		}
		md["cloudflare_challenge"] = "true"
		if rayID := httputil.ExtractCloudflareRayID(resp.Headers, body); rayID != "" {
			md["cf_ray"] = rayID
		}
		return infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthCloudflareChallengeReason, "openai oauth authorization returned a cloudflare challenge").WithMetadata(md)
	}
	return nil
}

func openAILoginToOAuthUpstreamError(resp *openAILoginHTTPResponse, reason, message string) *infraerrors.ApplicationError {
	md := openAILoginToOAuthResponseMetadata(resp, "")
	return infraerrors.New(http.StatusBadGateway, reason, message).WithMetadata(md)
}

func openAILoginToOAuthPhoneVerificationRequired(resp *openAILoginHTTPResponse, currentURL string) *infraerrors.ApplicationError {
	md := openAILoginToOAuthResponseMetadata(resp, currentURL)
	md["page_type"] = openAILoginToOAuthPageAddPhone
	return infraerrors.New(http.StatusConflict, service.OpenAILoginToOAuthPhoneVerificationRequiredReason, "openai oauth authorization requires phone verification").WithMetadata(md)
}

func openAILoginToOAuthMFAChallengeRequired(resp *openAILoginHTTPResponse, currentURL string) *infraerrors.ApplicationError {
	md := openAILoginToOAuthResponseMetadata(resp, currentURL)
	md["page_type"] = openAILoginToOAuthPageMFA
	return infraerrors.New(http.StatusConflict, service.OpenAILoginToOAuthMFAChallengeRequiredReason, "openai oauth authorization requires mfa challenge").WithMetadata(md)
}

func openAILoginToOAuthResponseMetadata(resp *openAILoginHTTPResponse, fallbackURL string) map[string]string {
	md := map[string]string{}
	if resp != nil {
		md["upstream_status"] = strconv.Itoa(resp.StatusCode)
		if rawURL := openAILoginFlowSanitizeURL(resp.URL); rawURL != "" {
			md["upstream_url"] = rawURL
		}
	}
	if md["upstream_url"] == "" {
		if rawURL := openAILoginFlowSanitizeURL(fallbackURL); rawURL != "" {
			md["upstream_url"] = rawURL
		}
	}
	return md
}

func openAILoginToOAuthRedirectLocation(resp *openAILoginHTTPResponse, baseURL string) (string, error) {
	if resp == nil || resp.Headers == nil {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai oauth redirect did not include a location")
	}
	location := strings.TrimSpace(resp.Headers.Get("Location"))
	if location == "" {
		return "", infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthAuthorizationFailedReason, "openai oauth redirect did not include a location")
	}
	return openAILoginToOAuthURLJoin(baseURL, location)
}

func openAILoginToOAuthCallbackURLFromBody(body, redirectURI string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	redirectBase := strings.TrimRight(strings.TrimSpace(openAILoginToOAuthNormalizeRedirectURI(redirectURI)), "/")
	if redirectBase != "" {
		pattern := regexp.QuoteMeta(redirectBase) + `[^\s"'<>]*`
		if match := regexp.MustCompile(pattern).FindString(body); match != "" {
			return strings.NewReplacer("&amp;", "&").Replace(strings.TrimRight(match, `"'`))
		}
	}
	if match := regexp.MustCompile(`https?://localhost[^\s"'<>]+`).FindString(body); match != "" {
		return strings.NewReplacer("&amp;", "&").Replace(strings.TrimRight(match, `"'`))
	}
	return ""
}

func openAILoginToOAuthCallbackFromURL(rawURL, redirectURI, expectedState string) (*service.OpenAILoginToOAuthAuthorizeResult, bool, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, false, nil
	}
	redirect, err := url.Parse(openAILoginToOAuthNormalizeRedirectURI(redirectURI))
	if err != nil || redirect.Scheme == "" || redirect.Host == "" {
		return nil, false, nil
	}
	if !strings.EqualFold(parsed.Scheme, redirect.Scheme) || !strings.EqualFold(parsed.Host, redirect.Host) || parsed.Path != redirect.Path {
		return nil, false, nil
	}
	code := strings.TrimSpace(parsed.Query().Get("code"))
	state := strings.TrimSpace(parsed.Query().Get("state"))
	if state == "" || code == "" {
		return nil, true, infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthCallbackNotReachedReason, "openai oauth callback did not include code/state")
	}
	if expected := strings.TrimSpace(expectedState); expected != "" && state != expected {
		return nil, true, infraerrors.New(http.StatusBadRequest, service.OpenAILoginToOAuthStateMismatchReason, "openai oauth callback state mismatch")
	}
	return &service.OpenAILoginToOAuthAuthorizeResult{Code: code, State: state, RedirectURL: parsed.String()}, true, nil
}

func openAILoginToOAuthNormalizeRedirectURI(redirectURI string) string {
	if trimmed := strings.TrimSpace(redirectURI); trimmed != "" {
		return trimmed
	}
	return "http://localhost:1455/auth/callback"
}

func openAILoginToOAuthResolvePageType(rawURL string, resp *openAILoginHTTPResponse) string {
	if pageType := openAILoginExtractPageType(resp); pageType != "" {
		if strings.EqualFold(pageType, "workspace") || strings.EqualFold(pageType, "workspace_select") || strings.EqualFold(pageType, "workspace_selection") {
			return openAILoginToOAuthPageWorkspaceSelection
		}
		if strings.EqualFold(pageType, "about_you") || strings.EqualFold(pageType, "about-you") || strings.EqualFold(pageType, "create_account") {
			return openAILoginToOAuthPageAboutYou
		}
		if strings.EqualFold(pageType, "signup_password") || strings.EqualFold(pageType, "create_account_password") || strings.EqualFold(pageType, "username_password_create") || strings.EqualFold(pageType, "register_password") {
			return openAILoginToOAuthPageSignupPassword
		}
		if strings.EqualFold(pageType, "add_phone") || strings.EqualFold(pageType, "add-phone") || strings.EqualFold(pageType, "phone_verification") || strings.EqualFold(pageType, "phone_otp_verification") || strings.EqualFold(pageType, "phone_number_verification") {
			return openAILoginToOAuthPageAddPhone
		}
		if strings.EqualFold(pageType, "mfa_challenge") || strings.EqualFold(pageType, "totp_challenge") || strings.EqualFold(pageType, "mfa") || strings.EqualFold(pageType, "multi_factor") || strings.EqualFold(pageType, "multi-factor") || strings.EqualFold(pageType, "two_factor") || strings.EqualFold(pageType, "two-factor") || strings.EqualFold(pageType, "totp") || strings.EqualFold(pageType, "authenticator") {
			return openAILoginToOAuthPageMFA
		}
		if strings.EqualFold(pageType, "consent") {
			return openAILoginToOAuthPageConsent
		}
		return pageType
	}
	if pageType := resolveChatGPTLoginPageType(rawURL); pageType != "" {
		return pageType
	}
	lowerURL := strings.ToLower(strings.TrimSpace(rawURL))
	if strings.Contains(lowerURL, "consent") {
		return openAILoginToOAuthPageConsent
	}
	if strings.Contains(lowerURL, "about-you") {
		return openAILoginToOAuthPageAboutYou
	}
	if strings.Contains(lowerURL, "create-account/password") {
		return openAILoginToOAuthPageSignupPassword
	}
	if strings.Contains(lowerURL, "add-phone") || strings.Contains(lowerURL, "phone-verification") {
		return openAILoginToOAuthPageAddPhone
	}
	if openAILoginToOAuthStringContainsAny(lowerURL, "mfa", "multi-factor", "two-factor", "totp") {
		return openAILoginToOAuthPageMFA
	}
	if strings.Contains(lowerURL, "workspace") {
		return openAILoginToOAuthPageWorkspaceSelection
	}
	if resp != nil {
		return openAILoginToOAuthPageTypeFromHTML(resp.Body)
	}
	return ""
}

func openAILoginToOAuthPageTypeFromHTML(body string) string {
	lower := strings.ToLower(body)
	switch {
	case openAILoginToOAuthStringContainsAny(lower, "email-verification", "email otp", "verification code"):
		return openAILoginPageEmailOTPVerification
	case openAILoginToOAuthStringContainsAny(lower, "create account password", "create-account/password", "create your password", "create a password", "set password"):
		return openAILoginToOAuthPageSignupPassword
	case openAILoginToOAuthStringContainsAny(lower, "password"):
		return openAILoginPageLoginPassword
	case openAILoginToOAuthHTMLContainsMFA(lower):
		return openAILoginToOAuthPageMFA
	case openAILoginToOAuthStringContainsAny(lower, "workspace"):
		return openAILoginToOAuthPageWorkspaceSelection
	case openAILoginToOAuthStringContainsAny(lower, "about you", "about-you", "birthdate", "birthday"):
		return openAILoginToOAuthPageAboutYou
	case openAILoginToOAuthStringContainsAny(lower, "add phone", "add-phone", "phone number", "telephone", "sms", "手机号", "手机号码"):
		return openAILoginToOAuthPageAddPhone
	case openAILoginToOAuthStringContainsAny(lower, "consent", "allow", "authorize"):
		return openAILoginToOAuthPageConsent
	default:
		return ""
	}
}

func openAILoginToOAuthHTMLContainsMFA(lower string) bool {
	if openAILoginToOAuthStringContainsAny(lower, "multi-factor", "two-factor", "authenticator code", "mfa", "totp") {
		return true
	}
	return strings.Contains(lower, "security key") && openAILoginToOAuthStringContainsAny(lower, "challenge", "authentication", "verify")
}

func openAILoginToOAuthStringContainsAny(s string, needles ...string) bool {
	s = strings.ToLower(s)
	for _, needle := range needles {
		if strings.Contains(s, strings.ToLower(strings.TrimSpace(needle))) {
			return true
		}
	}
	return false
}

func openAILoginToOAuthWorkspaceID(resp *openAILoginHTTPResponse) string {
	if resp == nil {
		return ""
	}
	if id := openAILoginToOAuthWorkspaceIDFromPayload(openAILoginResponseMap(resp)); id != "" {
		return id
	}
	return openAILoginToOAuthWorkspaceIDFromBody(resp.Body)
}

func openAILoginToOAuthWorkspaceOptions(session openAILoginHTTPSession, resp *openAILoginHTTPResponse) []service.OpenAIWorkspaceOption {
	options, _ := (*openAILoginToOAuthFlow)(nil).workspaces(session, resp)
	return options
}

func openAILoginToOAuthWorkspaceIDFromPayload(payload map[string]any) string {
	if payload == nil {
		return ""
	}
	if id := openAILoginMapString(payload, "workspace_id", "workspaceId", "id"); id != "" {
		return id
	}
	if workspace := openAILoginAnyMap(payload["workspace"]); workspace != nil {
		if id := openAILoginMapString(workspace, "id", "workspace_id", "workspaceId"); id != "" {
			return id
		}
	}
	if options := openAILoginToOAuthWorkspaceOptionsFromPayload(payload); len(options) == 1 {
		return options[0].ID
	}
	return ""
}

func openAILoginToOAuthWorkspaceIDFromBody(body string) string {
	var payload map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(body)), &payload); err == nil {
		return openAILoginToOAuthWorkspaceIDFromPayload(payload)
	}
	return ""
}

func openAILoginToOAuthWorkspaceOptionsFromPayload(payload map[string]any) []service.OpenAIWorkspaceOption {
	options, _ := openAILoginToOAuthWorkspaceCandidatesFromPayload(payload)
	return options
}

// Presence matters: an explicit empty list supersedes any older cookie candidates.
func openAILoginToOAuthWorkspaceCandidatesFromPayload(payload map[string]any) ([]service.OpenAIWorkspaceOption, bool) {
	if payload == nil {
		return nil, false
	}
	page := openAILoginAnyMap(payload["page"])
	containers := []map[string]any{openAILoginAnyMap(page["payload"]), openAILoginAnyMap(payload["oai-client-auth-session"]), payload}
	for _, container := range containers {
		if id := openAILoginMapString(container, "workspace_id", "workspaceId"); id != "" {
			return []service.OpenAIWorkspaceOption{{ID: id}}, true
		}
		if workspace := openAILoginAnyMap(container["workspace"]); openAILoginMapString(workspace, "id", "workspace_id", "workspaceId") != "" {
			return openAILoginToOAuthWorkspaceOptionsFromAny([]any{workspace}), true
		}
		for _, key := range []string{"workspaces", "accounts"} {
			if value, exists := container[key]; exists {
				return openAILoginToOAuthWorkspaceOptionsFromAny(value), true
			}
		}
		if workspace, exists := container["workspace"]; exists {
			return openAILoginToOAuthWorkspaceOptionsFromAny([]any{workspace}), true
		}
	}
	// Verification payload.id can identify an MFA challenge, not a workspace.
	return nil, false
}

func openAILoginToOAuthWorkspaceOptionsFromBody(body string) []service.OpenAIWorkspaceOption {
	var payload map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(body)), &payload); err != nil {
		return nil
	}
	return openAILoginToOAuthWorkspaceOptionsFromPayload(payload)
}

func openAILoginToOAuthWorkspaceOptionsFromAny(value any) []service.OpenAIWorkspaceOption {
	arr, ok := value.([]any)
	if !ok {
		return nil
	}
	options := make([]service.OpenAIWorkspaceOption, 0, len(arr))
	for _, item := range arr {
		m := openAILoginAnyMap(item)
		if m == nil {
			continue
		}
		id := openAILoginMapString(m, "id", "workspace_id", "workspaceId", "account_id", "accountId")
		if id == "" {
			continue
		}
		options = append(options, service.OpenAIWorkspaceOption{
			ID:                    id,
			Name:                  openAILoginMapString(m, "name"),
			DisplayName:           openAILoginMapString(m, "display_name", "displayName", "title"),
			Email:                 openAILoginMapString(m, "email"),
			Kind:                  openAILoginMapString(m, "kind"),
			ProfilePictureAltText: openAILoginMapString(m, "profile_picture_alt_text"),
		})
	}
	return options
}

func openAILoginToOAuthWorkspaceOptionsFromAuthSessionCookie(session openAILoginHTTPSession) []service.OpenAIWorkspaceOption {
	payload := openAILoginToOAuthAuthSessionCookiePayload(session)
	return openAILoginToOAuthWorkspaceOptionsFromPayload(payload)
}

func openAILoginToOAuthAuthSessionCookiePayload(session openAILoginHTTPSession) map[string]any {
	if session == nil {
		return nil
	}
	if value := openAILoginToOAuthSessionCookieValue(session, "oai-client-auth-session"); value != "" {
		if payload := openAILoginToOAuthDecodeCookieJSONPayload(value); payload != nil {
			return payload
		}
	}
	parts := []string{}
	for idx := 0; idx < 10; idx++ {
		value := openAILoginToOAuthSessionCookieValue(session, "oai-client-auth-session."+strconv.Itoa(idx))
		if value == "" {
			if idx == 0 {
				return nil
			}
			break
		}
		parts = append(parts, value)
	}
	if len(parts) == 0 {
		return nil
	}
	return openAILoginToOAuthDecodeCookieJSONPayload(strings.Join(parts, ""))
}

func openAILoginToOAuthDecodeCookieJSONPayload(value string) map[string]any {
	value = strings.Trim(strings.TrimSpace(value), "\"'")
	if value == "" {
		return nil
	}
	candidates := []string{value}
	current := value
	for i := 0; i < 3; i++ {
		unquoted, err := url.QueryUnescape(current)
		if err != nil || unquoted == current {
			break
		}
		candidates = append(candidates, unquoted)
		current = unquoted
	}
	for _, candidate := range candidates {
		if payload := openAILoginToOAuthDecodeJSONBlob(candidate); payload != nil {
			return payload
		}
		if first, _, ok := strings.Cut(candidate, "."); ok {
			if payload := openAILoginToOAuthDecodeJSONBlob(first); payload != nil {
				return payload
			}
		}
	}
	return nil
}

func openAILoginToOAuthDecodeJSONBlob(blob string) map[string]any {
	blob = strings.Trim(strings.TrimSpace(blob), "\"'")
	if blob == "" {
		return nil
	}
	decoders := []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding}
	for _, decoder := range decoders {
		decoded, err := decoder.DecodeString(blob)
		if err != nil {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(decoded, &payload); err == nil {
			return payload
		}
	}
	return nil
}

func openAILoginToOAuthURLJoin(baseURL, ref string) (string, error) {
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

func openAILoginToOAuthSeedCredential(session openAILoginHTTPSession, credential *service.OpenAILoginSessionCredential) {
	openAILoginSeedCredentialCookies(session, credential)
	if session == nil || credential == nil || strings.TrimSpace(credential.CookieHeader) == "" {
		return
	}
	for _, cookie := range parseOpenAILoginCookieHeader(credential.CookieHeader) {
		session.SetCookie(cookie)
	}
}

func openAILoginToOAuthCookieHeader(cookies []openAILoginHTTPCookie) string {
	return buildOpenAILoginCookieHeader(cookies)
}
