package repository

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type openAIPasswordLoginContextKey struct{}
type openAIMFAVerifiedContextKey struct{}

var openAIMFAChallengePattern = regexp.MustCompile(`(?:/mfa-challenge/|["'](?:challenge_id|challengeId|mfa_challenge_id|mfaChallengeId)["']\s*:\s*["']|data-challenge-id\s*=\s*["']|name\s*=\s*["']challenge_id["'][^>]*value\s*=\s*["'])([A-Za-z0-9_-]+)`)

// Inspect only authentication metadata containers, not arbitrary nested objects
// (which can describe other available factors rather than the active challenge).
func openAIMFAMetadata(resp *openAILoginHTTPResponse) []map[string]any {
	payload := openAILoginResponseMap(resp)
	page := openAILoginAnyMap(payload["page"])
	return []map[string]any{payload, page, openAILoginAnyMap(page["payload"]), openAILoginAnyMap(payload["challenge"])}
}

func openAIMFAAllowsTOTP(resp *openAILoginHTTPResponse, currentURL string) bool {
	isTOTP := func(value string) bool {
		return value == "totp" || value == "authenticator"
	}
	hasTOTP, hasHTTPMethod := false, false
	metadataMaps := openAIMFAMetadata(resp)
	metadataMaps = append(metadataMaps, openAILoginAnyMap(openAILoginResponseMap(resp)["oai-client-auth-session"]))
	selectedID := openAIMFAChallengeID(resp, currentURL)
	hasSelectedFactor := false
	bindSelectedID := func(id string) bool {
		if id == "" {
			return false
		}
		if selectedID != "" && selectedID != id {
			return false
		}
		selectedID = id
		return true
	}
	for _, candidate := range []string{currentURL, openAILoginExtractContinueURL(resp)} {
		if match := openAIMFAChallengePattern.FindStringSubmatch(candidate); len(match) > 1 && !bindSelectedID(match[1]) {
			return false
		}
	}
	for _, metadata := range metadataMaps {
		if raw, exists := metadata["factor_id"]; exists {
			hasSelectedFactor = true
			id, ok := raw.(string)
			if !ok || !bindSelectedID(strings.TrimSpace(id)) {
				return false
			}
		}
		if recovery, exists := metadata["is_recovery"]; exists && recovery != false {
			return false
		}
	}
	// Factor inventories are not evidence by themselves: each supplied list
	// must describe the selected factor, and all descriptions must agree.
	for _, metadata := range metadataMaps {
		for _, key := range []string{"factors", "mfa_challenge_factors", "mfa_factors"} {
			raw, exists := metadata[key]
			if !exists {
				continue
			}
			factors, ok := raw.([]any)
			if !ok || selectedID == "" {
				return false
			}
			matched := false
			for _, item := range factors {
				factor := openAILoginAnyMap(item)
				if openAILoginMapString(factor, "id") != selectedID {
					continue
				}
				if !isTOTP(strings.ToLower(openAILoginMapString(factor, "factor_type"))) {
					return false
				}
				if recovery, exists := factor["is_recovery"]; exists && recovery != false {
					return false
				}
				matched = true
			}
			if !matched {
				return false
			}
			hasTOTP = true
		}
	}
	challenge := openAILoginAnyMap(openAILoginResponseMap(resp)["challenge"])
	if factor := strings.ToLower(openAILoginMapString(challenge, "type")); factor != "" {
		if !isTOTP(factor) {
			return false
		}
		hasTOTP = true
	}
	pageType := strings.ToLower(openAILoginExtractPageType(resp))
	if pageType == "totp" || pageType == "totp_challenge" {
		hasTOTP = true
	}
	for _, metadata := range metadataMaps {
		for _, key := range []string{"factor_type", "verification_type", "method"} {
			if raw := metadata[key]; raw != nil {
				if _, ok := raw.(string); !ok {
					return false
				}
			}
			method := strings.ToLower(openAILoginMapString(metadata, key))
			if method == "" {
				continue
			}
			// A continuation's HTTP verb is not an MFA factor. Require
			// independent TOTP evidence before accepting this ambiguous shape.
			if key == "method" && (method == "post" || method == "get") {
				hasHTTPMethod = true
				continue
			}
			if !isTOTP(method) {
				return false
			}
			hasTOTP = true
		}
		if raw, exists := metadata["methods"]; exists {
			methods, ok := raw.([]any)
			if !ok {
				return false
			}
			available := false
			for _, item := range methods {
				method, ok := item.(string)
				if !ok {
					method = openAILoginMapString(openAILoginAnyMap(item), "factor_type", "type", "method")
				}
				available = available || isTOTP(strings.ToLower(strings.TrimSpace(method)))
			}
			if !available {
				return false
			}
			hasTOTP = true
		}
	}
	// Keep the existing challenge-only flow used by HTML pages. Explicit
	// factor metadata always takes precedence over this legacy shape.
	return hasTOTP || (!hasHTTPMethod && !hasSelectedFactor)
}

func generateOpenAITOTP(secret string, now time.Time) (string, error) {
	secret = strings.TrimRight(strings.ToUpper(strings.Join(strings.Fields(secret), "")), "=")
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil || len(key) == 0 || now.Unix() < 0 {
		return "", infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_INVALID_TOTP_SECRET", "invalid TOTP secret")
	}
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(now.Unix()/30))
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 15
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", value%1000000), nil
}
func isOpenAITOTPChallenge(resp *openAILoginHTTPResponse, currentURL string) bool {
	page := strings.ToLower(openAILoginExtractPageType(resp))
	return strings.Contains(page, "mfa") || strings.Contains(page, "totp") || strings.Contains(currentURL, "/mfa-challenge")
}
func openAIMFAChallengeID(resp *openAILoginHTTPResponse, currentURL string) string {
	for _, candidate := range []string{currentURL, openAILoginExtractContinueURL(resp)} {
		if parsed, err := url.Parse(candidate); err == nil {
			for _, key := range []string{"challenge_id", "challengeId", "mfa_challenge_id", "mfaChallengeId"} {
				if id := strings.TrimSpace(parsed.Query().Get(key)); id != "" {
					return id
				}
			}
		}
	}
	for _, text := range []string{currentURL, openAILoginExtractContinueURL(resp), func() string {
		if resp != nil {
			return resp.Body
		}
		return ""
	}()} {
		if match := openAIMFAChallengePattern.FindStringSubmatch(html.UnescapeString(text)); len(match) > 1 {
			return match[1]
		}
	}
	for _, metadata := range openAIMFAMetadata(resp) {
		for _, key := range []string{"challenge_id", "challengeId", "mfa_challenge_id", "mfaChallengeId", "factor_id", "id"} {
			if id := openAILoginMapString(metadata, key); id != "" {
				return id
			}
		}
	}
	return ""
}
func verifyOpenAITOTP(ctx context.Context, session openAIAuthHTTPSession, resp *openAILoginHTTPResponse, currentURL string, input service.OpenAILoginToOAuthAuthorizeInput, now time.Time) (string, error) {
	result, err := verifyOpenAITOTPResult(ctx, session, resp, currentURL, input, now)
	if err != nil {
		return "", err
	}
	return result.ContinueURL, nil
}

func verifyOpenAITOTPResult(ctx context.Context, session openAIAuthHTTPSession, resp *openAILoginHTTPResponse, currentURL string, input service.OpenAILoginToOAuthAuthorizeInput, now time.Time) (*openAIAuthOTPValidateResult, error) {
	currentURL = normalizeOpenAILoginAuthURL(currentURL)
	if currentURL == "" {
		currentURL = openAILoginAuthOrigin + "/mfa-challenge"
	}
	if input.TOTPProvider == nil && input.TOTPSecret == "" {
		return nil, openAILoginToOAuthMFAChallengeRequired(resp, currentURL)
	}
	if !openAIMFAAllowsTOTP(resp, currentURL) {
		return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_MFA_UNSUPPORTED", "only authenticator TOTP is supported")
	}
	challenge := openAIMFAChallengeID(resp, currentURL)
	if challenge == "" {
		return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_MFA_CHALLENGE_MISSING", "TOTP challenge identifier is missing")
	}
	verifiedChallenges, _ := ctx.Value(openAIMFAVerifiedContextKey{}).(map[string]bool)
	if verifiedChallenges[challenge] {
		return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_CHALLENGE_CONSUMED", "TOTP challenge was already accepted")
	}
	code := ""
	var err error
	if input.TOTPMode != "manual" && input.TOTPSecret != "" {
		code, err = generateOpenAITOTP(input.TOTPSecret, now)
	} else if input.TOTPProvider != nil {
		code, err = input.TOTPProvider.WaitForOpenAITOTP(ctx)
	} else {
		return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_MFA_INPUT_REQUIRED", "TOTP input is required")
	}
	if err != nil {
		return nil, err
	}
	endpoints := []string{openAILoginAuthOrigin + "/api/accounts/mfa/verify", openAILoginAuthOrigin + "/api/accounts/mfa/challenge/" + url.PathEscape(challenge) + "/verify"}
	for index, endpoint := range endpoints {
		body := map[string]any{"code": code, "type": "totp"}
		if index == 0 {
			body["id"] = challenge
		}
		verified, requestErr := session.PostJSON(ctx, openAILoginHTTPRequest{URL: endpoint, Headers: openAILoginMergeHeaders(openAILoginJSONHeaders(currentURL), http.Header{"Origin": []string{openAILoginAuthOrigin}}), JSON: body})
		if requestErr != nil {
			return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_VERIFICATION_UNKNOWN", "verification result is unknown; restart authorization")
		}
		if verified == nil {
			return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_VERIFICATION_UNKNOWN", "verification returned no response")
		}
		if verified.StatusCode == http.StatusRequestTimeout || verified.StatusCode >= http.StatusInternalServerError {
			return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_VERIFICATION_UNKNOWN", "TOTP verification is temporarily unavailable")
		}
		errorCode := strings.ToLower(openAILoginMapString(openAILoginAnyMap(openAILoginResponseMap(verified)["error"]), "code", "type"))
		if strings.Contains(errorCode, "expired") || errorCode == "challenge_not_found" {
			return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_CHALLENGE_EXPIRED", "TOTP challenge expired")
		}
		endpointUnsupported := errorCode == "route_not_found" || errorCode == "method_not_allowed" || errorCode == "unsupported_endpoint"
		if (verified.StatusCode == http.StatusNotFound || verified.StatusCode == http.StatusMethodNotAllowed) && index == 0 && endpointUnsupported {
			continue
		}
		if verified.StatusCode == http.StatusTooManyRequests {
			return nil, infraerrors.New(http.StatusTooManyRequests, "OPENAI_LOGIN_RATE_LIMITED", "verification rate limited")
		}
		if verified.StatusCode == http.StatusGone {
			return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_CHALLENGE_EXPIRED", "TOTP challenge expired")
		}
		if verified.StatusCode < 200 || verified.StatusCode >= 300 {
			return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_TOTP_REJECTED", "TOTP verification rejected")
		}
		if errorValue := openAILoginResponseMap(verified)["error"]; errorValue != nil {
			return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_TOTP_REJECTED", "TOTP verification rejected")
		}
		if verifiedChallenges != nil {
			verifiedChallenges[challenge] = true
		}
		result := openAIAuthVerificationResult(verified, currentURL)
		if strings.ToLower(strings.TrimSpace(input.OAuthFlow)) == "siwc" && result.ContinueURL == "" && result.MFAChallenge == nil {
			switch openAILoginToOAuthResolvePageType(result.ResponseURL, verified) {
			case openAILoginToOAuthPageWorkspaceSelection, openAILoginSIWCPageConsent, "external_url":
				result.ContinueURL = result.ResponseURL
			}
		}
		if result.ContinueURL == "" || result.MFAChallenge != nil {
			return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_VERIFICATION_UNKNOWN", "TOTP response did not confirm authorization progress")
		}
		result.ContinueURL, err = openAILoginToOAuthURLJoin(openAILoginAuthOrigin, result.ContinueURL)
		if err != nil {
			return nil, err
		}
		return result, nil
	}
	return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_MFA_UNSUPPORTED", "TOTP verification endpoint is unsupported")
}

func (c *openAILoginClient) LoginWithPassword(ctx context.Context, input service.OpenAIPasswordLoginInput) (*service.OpenAILoginSessionCredential, error) {
	ctx = context.WithValue(ctx, openAIMFAVerifiedContextKey{}, map[string]bool{})
	challenge, err := c.StartEmailLogin(context.WithValue(ctx, openAIPasswordLoginContextKey{}, true), input.Email, input.ProxyURL, &service.OpenAIAccountPasswordInput{Password: input.Password})
	if err != nil {
		return nil, err
	}
	session, ok := challenge.Raw[openAILoginChallengeRawHTTPSession].(openAILoginHTTPSession)
	if !ok {
		return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_SESSION_MISSING", "login HTTP session is missing")
	}
	resp, _ := challenge.Raw["response"].(*openAILoginHTTPResponse)
	currentURL := openAILoginRawString(challenge.Raw, "continue_url")
	oauth := &openAILoginToOAuthClient{now: c.now, newID: c.newID, sentinelBaseURL: c.sentinelBaseURL}
	flow := &openAILoginToOAuthFlow{}
	authInput := service.OpenAILoginToOAuthAuthorizeInput{Email: input.Email, LoginMethod: service.OpenAILoginMethodPasswordTOTP, Password: &service.OpenAIAccountPasswordInput{Password: input.Password}, TOTPSecret: input.TOTPSecret, TOTPMode: input.TOTPMode, TOTPProvider: input.TOTPProvider, ManualOTPProvider: input.ManualOTPProvider, WorkspaceSelector: input.WorkspaceSelector}
	for step := 0; step < openAILoginToOAuthMaxSteps; step++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if resp != nil && resp.StatusCode >= 300 && resp.StatusCode < 400 && resolveChatGPTLoginPageType(currentURL) != openAILoginPageChatGPTCallback && !strings.HasPrefix(currentURL, openAILoginChatGPTHomeURL) {
			resp, err = session.Get(ctx, openAILoginHTTPRequest{URL: currentURL, Headers: openAILoginHTMLHeaders(openAILoginAuthOrigin)})
			if err != nil || resp == nil {
				return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_VERIFICATION_UNKNOWN", "failed to follow login continuation")
			}
			if resp.StatusCode >= 300 && resp.StatusCode < 400 {
				currentURL, err = openAILoginToOAuthRedirectLocation(resp, currentURL)
				if err != nil {
					return nil, err
				}
				continue
			}
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_FAILED", "login continuation rejected")
			}
		}
		page := openAILoginToOAuthResolvePageType(currentURL, resp)
		if resolveChatGPTLoginPageType(currentURL) == openAILoginPageChatGPTCallback || strings.HasPrefix(currentURL, openAILoginChatGPTHomeURL) {
			if _, err := openAILoginFollowChatGPTCallback(ctx, session, currentURL); err != nil {
				return nil, err
			}
			credential, err := c.fetchChatGPTSessionCredential(ctx, session)
			if err != nil {
				return nil, err
			}
			return credential, nil
		}
		var next string
		switch page {
		case openAILoginPageLoginPassword:
			next, err = oauth.runOAuthLoginPassword(ctx, session, currentURL, authInput, flow)
		case openAILoginToOAuthPageMFA:
			verification := openAIAuthVerificationResult(resp, currentURL)
			if verification.MFAChallenge == nil {
				verification.MFAChallenge = resp
			}
			next, err = oauth.advanceOAuthVerification(ctx, session, verification, currentURL, authInput, flow)
		case openAILoginPageEmailOTPVerification:
			next, err = oauth.runOAuthEmailOTP(ctx, session, authInput, flow)
		case openAILoginToOAuthPageWorkspaceSelection:
			next, err = oauth.runOAuthWorkspaceSelection(ctx, session, resp, currentURL, input.WorkspaceSelector, flow)
		case openAILoginToOAuthPageConsent:
			next, err = oauth.runOAuthConsent(ctx, session, resp, currentURL, input.WorkspaceSelector, flow)
		default:
			return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_UNSUPPORTED_PAGE", "password login returned an unsupported authentication step")
		}
		if err != nil {
			return nil, err
		}
		if next == "" {
			return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_VERIFICATION_UNKNOWN", "login did not return a continuation")
		}
		currentURL = next
		if resolveChatGPTLoginPageType(currentURL) == openAILoginPageChatGPTCallback || strings.HasPrefix(currentURL, openAILoginChatGPTHomeURL) {
			continue
		}
		resp, err = session.Get(ctx, openAILoginHTTPRequest{URL: currentURL, Headers: openAILoginHTMLHeaders(openAILoginAuthOrigin)})
		if err != nil {
			return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_VERIFICATION_UNKNOWN", "failed to advance login")
		}
		if resp == nil {
			return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_VERIFICATION_UNKNOWN", "login returned no response")
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			currentURL, err = openAILoginToOAuthRedirectLocation(resp, currentURL)
			if err != nil {
				return nil, err
			}
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_FAILED", "login continuation rejected")
		}
		if nextURL := openAILoginExtractContinueURL(resp); nextURL != "" {
			currentURL, err = openAILoginToOAuthURLJoin(currentURL, nextURL)
			if err != nil {
				return nil, err
			}
		}
	}
	return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_CALLBACK_NOT_REACHED", "login callback not reached")
}
