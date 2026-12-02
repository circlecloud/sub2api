package repository

import (
	"context"
	"net/http"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	openAIAuthEmailOTPSendURL         = "https://auth.openai.com/api/accounts/email-otp/send"
	openAIAuthPasswordlessOTPSendURL  = "https://auth.openai.com/api/accounts/passwordless/send-otp"
	openAIAuthEmailOTPValidateURL     = "https://auth.openai.com/api/accounts/email-otp/validate"
	openAIAuthEmailOTPVerificationURL = "https://auth.openai.com/email-verification"
	openAIAuthLoginURL                = "https://auth.openai.com/log-in"
	openAIAuthPasswordURL             = "https://auth.openai.com/log-in/password"
)

type openAIAuthHTTPSession interface {
	Get(ctx context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error)
	PostJSON(ctx context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error)
}

type openAIAuthOTPValidateResult struct {
	ContinueURL      string
	PageType         string
	ResponseURL      string
	WorkspaceOptions []service.OpenAIWorkspaceOption
	WorkspacesKnown  bool
	MFAChallenge     *openAILoginHTTPResponse
	Response         *openAILoginHTTPResponse
}

// Responses stay in memory so the SIWC state machine can inspect consent metadata.
func openAIAuthVerificationResult(resp *openAILoginHTTPResponse, fallbackURL string) *openAIAuthOTPValidateResult {
	result := &openAIAuthOTPValidateResult{
		Response:    resp,
		ContinueURL: openAILoginExtractContinueURL(resp),
		PageType:    openAILoginExtractPageType(resp),
		ResponseURL: openAILoginResponseURL(resp, fallbackURL),
	}
	if result.ContinueURL == "" && resp != nil {
		result.ContinueURL = resp.Headers.Get("Location")
	}
	result.WorkspaceOptions, result.WorkspacesKnown = openAILoginToOAuthWorkspaceCandidatesFromPayload(openAILoginResponseMap(resp))
	challengeURL := result.ContinueURL
	if challengeURL == "" {
		challengeURL = result.ResponseURL
	}
	if isOpenAITOTPChallenge(resp, challengeURL) {
		result.MFAChallenge = resp
	}
	return result
}

func openAIAuthSendEmailOTP(ctx context.Context, session openAIAuthHTTPSession, referer string, reason string) error {
	service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "phase", Phase: "email_otp_send", Message: "send openai email otp"})
	if session == nil {
		return infraerrors.New(http.StatusBadGateway, reason, "failed to send openai email otp")
	}
	referer = normalizeOpenAIAuthOTPReferer(referer)
	resp, err := session.Get(ctx, openAILoginHTTPRequest{
		URL: openAIAuthEmailOTPSendURL,
		Headers: openAILoginMergeHeaders(openAILoginJSONHeaders(referer), http.Header{
			"Origin": []string{openAILoginAuthOrigin},
		}),
	})
	if err != nil {
		return infraerrors.New(http.StatusBadGateway, reason, "failed to send openai email otp")
	}
	if resp == nil {
		return infraerrors.New(http.StatusBadGateway, reason, "failed to send openai email otp")
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "phase", Phase: "email_otp_send", Message: "sent openai email otp"})
		return nil
	}
	if resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusTooManyRequests {
		return nil
	}
	return openAIAuthOTPUpstreamError(resp, reason, "failed to send openai email otp")
}

func openAIAuthSendPasswordlessOTP(ctx context.Context, session openAIAuthHTTPSession, referer string, reason string) error {
	service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "phase", Phase: "passwordless_otp_send", Message: "send openai passwordless otp"})
	if session == nil {
		return infraerrors.New(http.StatusBadGateway, reason, "failed to send openai passwordless otp")
	}
	referer = normalizeOpenAIAuthOTPReferer(referer)
	resp, err := session.PostJSON(ctx, openAILoginHTTPRequest{
		URL: openAIAuthPasswordlessOTPSendURL,
		Headers: openAILoginMergeHeaders(openAILoginJSONHeaders(referer), http.Header{
			"Origin": []string{openAILoginAuthOrigin},
		}),
	})
	if err != nil {
		return infraerrors.New(http.StatusBadGateway, reason, "failed to send openai passwordless otp")
	}
	if resp == nil {
		return infraerrors.New(http.StatusBadGateway, reason, "failed to send openai passwordless otp")
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "phase", Phase: "passwordless_otp_send", Message: "sent openai passwordless otp"})
		return nil
	}
	if resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusTooManyRequests {
		return nil
	}
	return openAIAuthOTPUpstreamError(resp, reason, "failed to send openai passwordless otp")
}

func openAIAuthValidateEmailOTP(ctx context.Context, session openAIAuthHTTPSession, code string, referer string, reason string) (*openAIAuthOTPValidateResult, error) {
	service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "phase", Phase: "email_otp_validate", Message: "validate openai email otp"})
	if session == nil {
		return nil, infraerrors.New(http.StatusBadGateway, reason, "failed to validate openai email otp")
	}
	trimmedCode := strings.TrimSpace(code)
	if trimmedCode == "" {
		return nil, infraerrors.New(http.StatusBadRequest, reason, "openai email otp code is required")
	}
	referer = normalizeOpenAIAuthOTPReferer(referer)
	resp, err := session.PostJSON(ctx, openAILoginHTTPRequest{
		URL: openAIAuthEmailOTPValidateURL,
		Headers: openAILoginMergeHeaders(openAILoginJSONHeaders(referer), http.Header{
			"Origin": []string{openAILoginAuthOrigin},
		}),
		JSON: map[string]any{
			"code": trimmedCode,
		},
	})
	if err != nil {
		return nil, infraerrors.New(http.StatusBadGateway, reason, "failed to validate openai email otp")
	}
	if resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, openAIAuthOTPUpstreamError(resp, reason, "failed to validate openai email otp")
	}
	result := openAIAuthVerificationResult(resp, openAIAuthEmailOTPValidateURL)
	emitOpenAILoginFlowPhase(ctx, "oauth", "email_otp_validate", "validated openai email otp", map[string]string{"page_type": result.PageType, "continue_url": result.ContinueURL})
	return result, nil
}

func normalizeOpenAIAuthOTPReferer(referer string) string {
	if trimmed := strings.TrimSpace(referer); trimmed != "" {
		return trimmed
	}
	return openAIAuthEmailOTPVerificationURL
}

func openAIAuthOTPUpstreamError(resp *openAILoginHTTPResponse, reason, message string) *infraerrors.ApplicationError {
	return openAILoginUpstreamResponseError(resp, reason, message)
}
