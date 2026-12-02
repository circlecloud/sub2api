package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// OpenAILoginHandler handles OpenAI Login email OTP account flows.
type OpenAILoginHandler struct {
	openAILoginService                 *service.OpenAILoginService
	openAILoginToOAuthService          *service.OpenAILoginToOAuthService
	openAIWebOAuthAuthorizationService *service.OpenAIWebOAuthAuthorizationService
}

func NewOpenAILoginHandler(openAILoginService *service.OpenAILoginService, openAILoginToOAuthService *service.OpenAILoginToOAuthService, openAIWebOAuthAuthorizationService *service.OpenAIWebOAuthAuthorizationService) *OpenAILoginHandler {
	return &OpenAILoginHandler{
		openAILoginService:                 openAILoginService,
		openAILoginToOAuthService:          openAILoginToOAuthService,
		openAIWebOAuthAuthorizationService: openAIWebOAuthAuthorizationService,
	}
}

// Start starts an OpenAI Login email OTP flow.
// POST /api/v1/admin/openai/login/start
func (h *OpenAILoginHandler) Start(c *gin.Context) {
	var req service.OpenAILoginStartInput
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	result, err := h.openAILoginService.Start(openAILoginRequestContext(c), req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

// Create starts email OTP, waits for the code and creates the OpenAI Login account.
// POST /api/v1/admin/openai/login/create
func (h *OpenAILoginHandler) Create(c *gin.Context) {
	var req service.OpenAILoginCreateInput
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	account, err := h.openAILoginService.CreateWithEmailOTP(openAILoginRequestContext(c), req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.AccountFromService(account))
}

func (h *OpenAILoginHandler) CreateStream(c *gin.Context) {
	var req service.OpenAILoginCreateInput
	if err := c.ShouldBindJSON(&req); err != nil {
		writeOpenAILoginStreamError(c, infraerrors.New(http.StatusBadRequest, "INVALID_REQUEST", "Invalid request: "+err.Error()))
		return
	}
	h.streamOpenAILogin(c, func(ctx context.Context) (*service.Account, error) {
		return h.openAILoginService.CreateWithEmailOTP(ctx, req)
	})
}

// CreateOAuth starts email OTP, authorizes OpenAI OAuth and creates the OAuth account.
// POST /api/v1/admin/openai/login/create-oauth
func (h *OpenAILoginHandler) CreateOAuth(c *gin.Context) {
	var req service.OpenAILoginCreateOAuthInput
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	flow, _ := service.NormalizeOpenAIOAuthFlow(req.OAuthFlow)
	parentID := int64(0)
	if req.CreateShadow != nil {
		parentID = req.CreateShadow.ParentAccountID
	}
	diagnostic := newOpenAILoginOAuthDiagnostic("create_oauth", false, flow == "siwc" || req.CreateShadow != nil, req.AccountID, parentID)
	if (req.CreateShadow != nil || flow == "siwc") && adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
		response.Error(c, http.StatusForbidden, "SIWC authorization requires an administrator")
		diagnostic.log(c, openAILoginOAuthResult(nil, infraerrors.Forbidden("OPENAI_SIWC_ADMIN_REQUIRED", "SIWC authorization requires an administrator")))
		return
	}
	req.AdminID = openAILoginAdminID(c)
	account, err := h.openAILoginToOAuthService.CreateOAuthFromEmailOTP(diagnostic.withObserver(openAILoginRequestContext(c)), req)
	if err != nil {
		diagnostic.writeJSONError(c, err)
	} else {
		response.Success(c, dto.AccountFromService(account))
	}
	diagnostic.log(c, openAILoginOAuthResult(account, err))
}

func (h *OpenAILoginHandler) CreateOAuthStream(c *gin.Context) {
	var req service.OpenAILoginCreateOAuthInput
	if err := c.ShouldBindJSON(&req); err != nil {
		writeOpenAILoginStreamError(c, infraerrors.New(http.StatusBadRequest, "INVALID_REQUEST", "Invalid request: "+err.Error()))
		return
	}
	flow, _ := service.NormalizeOpenAIOAuthFlow(req.OAuthFlow)
	parentID := int64(0)
	if req.CreateShadow != nil {
		parentID = req.CreateShadow.ParentAccountID
	}
	diagnostic := newOpenAILoginOAuthDiagnostic("create_oauth", true, flow == "siwc" || req.CreateShadow != nil, req.AccountID, parentID)
	if (req.CreateShadow != nil || flow == "siwc") && adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
		terminal := writeOpenAILoginStreamError(c, infraerrors.Forbidden("OPENAI_SIWC_ADMIN_REQUIRED", "SIWC authorization requires an administrator"))
		diagnostic.log(c, terminal)
		return
	}
	req.AdminID = openAILoginAdminID(c)
	terminal := h.streamOpenAILogin(c, func(ctx context.Context) (*service.Account, error) {
		return h.openAILoginToOAuthService.CreateOAuthFromEmailOTP(diagnostic.withObserver(ctx), req)
	})
	diagnostic.log(c, terminal)
}

// Complete waits for the email OTP and creates the OpenAI Login account.
// POST /api/v1/admin/openai/login/complete
func (h *OpenAILoginHandler) Complete(c *gin.Context) {
	var req service.OpenAILoginCompleteInput
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	account, err := h.openAILoginService.Complete(openAILoginRequestContext(c), req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.AccountFromService(account))
}

// ReauthorizeAccount runs the email OTP login flow again for an existing OpenAI Login account.
// POST /api/v1/admin/openai/login/accounts/:id/reauthorize
func (h *OpenAILoginHandler) ReauthorizeAccount(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	var req service.OpenAILoginReauthorizeInput
	if err := bindOptionalOpenAILoginJSON(c, &req); err != nil {
		response.BadRequest(c, "Invalid request")
		return
	}
	req.AccountID = accountID
	account, err := h.openAILoginService.ReauthorizeWithEmailOTP(openAILoginRequestContext(c), req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.AccountFromService(account))
}

func (h *OpenAILoginHandler) ReauthorizeOAuth(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	var req service.OpenAILoginReauthorizeOAuthInput
	if err := bindOptionalOpenAILoginJSON(c, &req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	req.AccountID = accountID
	req.AdminID = openAILoginAdminID(c)
	flow, _ := service.NormalizeOpenAIOAuthFlow(req.OAuthFlow)
	diagnostic := newOpenAILoginOAuthDiagnostic("reauthorize_oauth", false, flow == "siwc", accountID, 0)
	account, err := h.openAILoginToOAuthService.ReauthorizeOAuthFromEmailOTP(diagnostic.withObserver(openAILoginRequestContext(c)), req)
	if err != nil {
		diagnostic.writeJSONError(c, err)
	} else {
		response.Success(c, dto.AccountFromService(account))
	}
	diagnostic.log(c, openAILoginOAuthResult(account, err))
}

func (h *OpenAILoginHandler) ReauthorizeOAuthStream(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		writeOpenAILoginStreamError(c, infraerrors.New(http.StatusBadRequest, "INVALID_ACCOUNT_ID", "Invalid account ID"))
		return
	}
	var req service.OpenAILoginReauthorizeOAuthInput
	if err := bindOptionalOpenAILoginJSON(c, &req); err != nil {
		writeOpenAILoginStreamError(c, infraerrors.New(http.StatusBadRequest, "INVALID_REQUEST", "Invalid request: "+err.Error()))
		return
	}
	req.AccountID = accountID
	req.AdminID = openAILoginAdminID(c)
	flow, _ := service.NormalizeOpenAIOAuthFlow(req.OAuthFlow)
	diagnostic := newOpenAILoginOAuthDiagnostic("reauthorize_oauth", true, flow == "siwc", accountID, 0)
	terminal := h.streamOpenAILogin(c, func(ctx context.Context) (*service.Account, error) {
		return h.openAILoginToOAuthService.ReauthorizeOAuthFromEmailOTP(diagnostic.withObserver(ctx), req)
	})
	diagnostic.log(c, terminal)
}

type OpenAIWebOAuthExchangeCodeRequest struct {
	SessionID   string `json:"session_id" binding:"required"`
	Code        string `json:"code" binding:"required"`
	State       string `json:"state" binding:"required"`
	RedirectURI string `json:"redirect_uri,omitempty"`
	ProxyID     *int64 `json:"proxy_id,omitempty"`
	ClientID    string `json:"client_id,omitempty"`
}

func (h *OpenAILoginHandler) ExchangeWebOAuthCode(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	var req OpenAIWebOAuthExchangeCodeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if h.openAIWebOAuthAuthorizationService == nil {
		response.ErrorFrom(c, infraerrors.New(http.StatusInternalServerError, "OPENAI_WEB_OAUTH_SERVICE_NOT_CONFIGURED", "openai web oauth authorization service is not configured"))
		return
	}
	account, err := h.openAIWebOAuthAuthorizationService.ExchangeCode(openAILoginRequestContext(c), accountID, service.OpenAIWebOAuthExchangeCodeInput{
		SessionID:   req.SessionID,
		Code:        req.Code,
		State:       req.State,
		RedirectURI: req.RedirectURI,
		ProxyID:     req.ProxyID,
		ClientID:    req.ClientID,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.AccountFromService(account))
}

func bindOptionalOpenAILoginJSON(c *gin.Context, req any) error {
	if err := c.ShouldBindJSON(req); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	return nil
}

func (h *OpenAILoginHandler) ConvertToOAuth(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	var req service.OpenAILoginToOAuthInput
	if err := c.ShouldBindJSON(&req); err != nil {
		// Allow empty payload; account id is supplied by route.
		req = service.OpenAILoginToOAuthInput{}
	}
	req.AccountID = accountID
	account, err := h.openAILoginToOAuthService.Convert(openAILoginRequestContext(c), req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.AccountFromService(account))
}

func (h *OpenAILoginHandler) ConvertToOAuthStream(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		writeOpenAILoginStreamError(c, infraerrors.New(http.StatusBadRequest, "INVALID_ACCOUNT_ID", "Invalid account ID"))
		return
	}
	var req service.OpenAILoginToOAuthInput
	if err := c.ShouldBindJSON(&req); err != nil {
		req = service.OpenAILoginToOAuthInput{}
	}
	req.AccountID = accountID
	h.streamOpenAILogin(c, func(ctx context.Context) (*service.Account, error) {
		return h.openAILoginToOAuthService.Convert(ctx, req)
	})
}

const openAILoginOAuthStageLimit = 16

type openAILoginOAuthStageTiming struct {
	Stage     string `json:"stage"`
	ElapsedMS int64  `json:"elapsed_ms"`
}

type openAILoginOAuthDiagnostic struct {
	mu                    sync.Mutex
	operation             string
	stream                bool
	knownSIWC             bool
	targetID              int64
	parentID              int64
	stage                 string
	started, stageStarted time.Time
	stages                []openAILoginOAuthStageTiming
	stagesTruncated       bool
}

func newOpenAILoginOAuthDiagnostic(operation string, stream, knownSIWC bool, targetID, parentID int64) *openAILoginOAuthDiagnostic {
	now := time.Now()
	return &openAILoginOAuthDiagnostic{
		operation: operation, stream: stream, knownSIWC: knownSIWC, targetID: targetID, parentID: parentID,
		stage: "request", started: now, stageStarted: now,
	}
}

func (d *openAILoginOAuthDiagnostic) withObserver(ctx context.Context) context.Context {
	return service.WithOpenAILoginSIWCObserver(ctx, service.OpenAILoginSIWCObserver{
		KnownSIWC: func(parentID int64) {
			d.mu.Lock()
			defer d.mu.Unlock()
			d.knownSIWC = true
			if parentID > 0 {
				d.parentID = parentID
			}
		},
		Phase: func(phase string) {
			switch phase {
			case "load_account", "prepare_login", "generate_auth_url", "browser_authorization", "complete",
				"authorize", "auth_login", "email_otp", "email_otp_wait", "email_otp_wrong_code", "login_password",
				"passwordless_fallback", "signup_password", "about_you", "consent", "workspace_selection", "add_phone",
				"otp_required", "workspace_required", "credentials_required":
				d.mu.Lock()
				defer d.mu.Unlock()
				if d.stage == phase {
					return
				}
				now := time.Now()
				// Reserve the final slot for the phase active at termination.
				if len(d.stages) < openAILoginOAuthStageLimit-1 {
					d.stages = append(d.stages, openAILoginOAuthStageTiming{Stage: d.stage, ElapsedMS: now.Sub(d.stageStarted).Milliseconds()})
				} else {
					d.stagesTruncated = true
				}
				d.stage, d.stageStarted = phase, now
			}
		},
	})
}

func (d *openAILoginOAuthDiagnostic) writeJSONError(c *gin.Context, err error) {
	d.mu.Lock()
	knownSIWC := d.knownSIWC
	d.mu.Unlock()
	if knownSIWC {
		// Preserve the envelope and let the SIWC terminal diagnostic log the failure.
		code, status := infraerrors.ToHTTP(err)
		response.ErrorWithDetails(c, code, status.Message, status.Reason, status.Metadata)
		return
	}
	response.ErrorFrom(c, err)
}

func (d *openAILoginOAuthDiagnostic) log(c *gin.Context, terminal openAILoginOAuthTerminal) {
	d.mu.Lock()
	if !d.knownSIWC {
		d.mu.Unlock()
		return
	}
	now := time.Now()
	parentID, stagesTruncated := d.parentID, d.stagesTruncated
	finalStage := openAILoginOAuthStageTiming{Stage: d.stage, ElapsedMS: now.Sub(d.stageStarted).Milliseconds()}
	stages := make([]openAILoginOAuthStageTiming, len(d.stages)+1)
	copy(stages, d.stages)
	stages[len(stages)-1] = finalStage
	d.mu.Unlock()

	requestCtx := c.Request.Context()
	requestErr := requestCtx.Err()
	outcome, result := "completed", "success"
	if !terminal.finished {
		outcome, result = "cancelled", "not_started"
	} else if terminal.err != nil {
		outcome, result = "failed", "failed"
		if errors.Is(terminal.err, context.Canceled) || errors.Is(terminal.err, requestErr) || infraerrors.Reason(terminal.err) == "OPENAI_LOGIN_CANCELLED" {
			outcome, result = "cancelled", "cancelled"
		}
	}
	if terminal.writeFailed || (!terminal.doneWritten && requestErr != nil) {
		outcome = "cancelled"
	}
	attrs := []slog.Attr{
		slog.String("operation", d.operation), slog.Bool("stream", d.stream), slog.String("stage", finalStage.Stage),
		slog.String("outcome", outcome), slog.String("result", result), slog.Int64("elapsed_ms", now.Sub(d.started).Milliseconds()),
		slog.Int64("stage_elapsed_ms", finalStage.ElapsedMS), slog.Any("stages", stages), slog.Bool("stages_truncated", stagesTruncated),
	}
	targetID := d.targetID
	if terminal.accountID > 0 {
		targetID = terminal.accountID
	}
	if targetID > 0 {
		attrs = append(attrs, slog.Int64("target_id", targetID))
	}
	if parentID > 0 {
		attrs = append(attrs, slog.Int64("parent_id", parentID))
	}
	if requestID := openAILoginOAuthDiagnosticRequestID(c); requestID != "" {
		attrs = append(attrs, slog.String("request_id", requestID))
	}
	if c.Writer.Written() {
		attrs = append(attrs, slog.Int("http_status", c.Writer.Status()))
	}
	if d.stream {
		attrs = append(attrs, slog.Bool("terminal_event_written", terminal.eventWritten),
			slog.Bool("done_attempted", terminal.doneAttempted), slog.Bool("done_written", terminal.doneWritten),
			slog.Bool("write_failed", terminal.writeFailed))
		if terminal.doneAttempted {
			attrs = append(attrs, slog.Bool("done_ok", terminal.err == nil))
		}
	}
	switch requestErr {
	case context.Canceled:
		attrs = append(attrs, slog.String("request_end", "cancelled"))
	case context.DeadlineExceeded:
		attrs = append(attrs, slog.String("request_end", "deadline_exceeded"))
	}
	level := slog.LevelInfo
	if terminal.err != nil {
		attrs = appendOpenAILoginOAuthErrorAttrs(attrs, terminal.err)
		if outcome == "failed" && infraerrors.Code(terminal.err) >= http.StatusInternalServerError {
			level = slog.LevelError
		}
	}
	slog.LogAttrs(requestCtx, level, "openai_login.siwc_oauth_terminal", attrs...)
}

func openAILoginOAuthDiagnosticRequestID(c *gin.Context) string {
	id, _ := c.Request.Context().Value(ctxkey.RequestID).(string)
	// RequestLogger generates a v4 UUID when it does not accept a supplied correlation ID.
	suppliedID := strings.TrimSpace(strings.ToValidUTF8(c.GetHeader("X-Request-ID"), ""))
	if len(id) != 36 || id == suppliedID {
		return ""
	}
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.Version() != 4 || parsed.Variant() != uuid.RFC4122 || parsed.String() != id {
		return ""
	}
	return id
}

func appendOpenAILoginOAuthErrorAttrs(attrs []slog.Attr, err error) []slog.Attr {
	var app *infraerrors.ApplicationError
	if !errors.As(err, &app) || app == nil {
		if !errors.Is(err, context.Canceled) {
			attrs = append(attrs, slog.Int("error_status", http.StatusInternalServerError))
		}
		return attrs
	}
	if app.Code >= 100 && app.Code <= 599 {
		attrs = append(attrs, slog.Int("error_status", int(app.Code)))
	}
	switch app.Reason {
	case service.OpenAILoginToOAuthInvalidAccountReason, service.OpenAILoginToOAuthAuthorizationFailedReason,
		service.OpenAILoginToOAuthCallbackNotReachedReason, service.OpenAILoginToOAuthCloudflareChallengeReason,
		service.OpenAILoginToOAuthPhoneVerificationRequiredReason, service.OpenAILoginToOAuthMFAChallengeRequiredReason,
		service.OpenAILoginToOAuthOTPMailboxRequiredReason, service.OpenAILoginToOAuthOTPFailedReason,
		service.OpenAILoginToOAuthForceOTPFailedReason, service.OpenAILoginToOAuthWorkspaceSelectionRequiredReason,
		service.OpenAILoginToOAuthUpdateFailedReason, service.OpenAILoginManualRequiredReason,
		"OPENAI_LOGIN_CANCELLED", "OPENAI_LOGIN_INTERACTION_EXPIRED", "OPENAI_LOGIN_EMAIL_REQUIRED",
		"OPENAI_LOGIN_INVALID_METHOD", "OPENAI_LOGIN_INVALID_TOTP_MODE", "OPENAI_LOGIN_INVALID_TOTP_SECRET",
		"OPENAI_LOGIN_INVALID_EMAIL", "OPENAI_LOGIN_CREDENTIALS_REQUIRED", "OPENAI_LOGIN_PASSWORD_REQUIRED",
		"OPENAI_LOGIN_PASSWORD_REJECTED", "OPENAI_LOGIN_RATE_LIMITED", "OPENAI_LOGIN_OTP_NOT_FOUND",
		"OPENAI_LOGIN_TOTP_REJECTED", "OPENAI_LOGIN_MFA_UNSUPPORTED", "OPENAI_LOGIN_MFA_CHALLENGE_MISSING", "OPENAI_LOGIN_MFA_INPUT_REQUIRED",
		"OPENAI_LOGIN_CHALLENGE_EXPIRED", "OPENAI_LOGIN_CHALLENGE_CONSUMED", "OPENAI_LOGIN_VERIFICATION_UNKNOWN",
		"OPENAI_LOGIN_SESSION_MISSING", "OPENAI_LOGIN_FAILED", "OPENAI_LOGIN_UNSUPPORTED_PAGE", "OPENAI_LOGIN_CALLBACK_NOT_REACHED",
		"OPENAI_LOGIN_MAIL_PROVIDER_NOT_FOUND", "OPENAI_LOGIN_MAIL_PROVIDER_DISABLED", "OPENAI_LOGIN_MAILBOX_NOT_FOUND",
		"OPENAI_LOGIN_MAILBOX_DISABLED", "OPENAI_LOGIN_MAILBOX_EMAIL_MISMATCH", "OPENAI_LOGIN_MAILBOX_ALREADY_BOUND",
		"OPENAI_LOGIN_MAILBOX_PROVIDER_MISMATCH", "OPENAI_LOGIN_REGISTRATION_UNSUPPORTED", "OPENAI_OAUTH_FLOW_INVALID",
		"OPENAI_OAUTH_FLOW_MISMATCH", "ACCOUNT_NOT_FOUND",
		"SIWC_SHADOW_INVALID_PARENT", "SIWC_SHADOW_PARENT_IDENTITY_REQUIRED", "SIWC_SHADOW_PARENT_IDENTITY_MISMATCH",
		"OPENAI_SIWC_ADMIN_REQUIRED", "OPENAI_SIWC_NOT_CONFIGURED", "OPENAI_SIWC_FLOW_MISMATCH", "OPENAI_SIWC_PARENT_REQUIRED",
		"OPENAI_SIWC_PARENT_CHANGED", "OPENAI_SIWC_PARENT_VERIFICATION_UNAVAILABLE", "OPENAI_SIWC_PARENT_IDENTITY_MISMATCH",
		"OPENAI_SIWC_ACCOUNT_REQUIRED", "OPENAI_SIWC_ACCOUNT_CHANGED", "OPENAI_SIWC_ACCOUNT_MISMATCH", "OPENAI_SIWC_ACCOUNT_READ_FAILED",
		"OPENAI_SIWC_INVALID_CREATE_CONFIG", "OPENAI_SIWC_REGISTRATION_INVALID", "OPENAI_SIWC_CLIENT_MISMATCH", "OPENAI_SIWC_CLIENT_ID_IN_USE",
		"OPENAI_SIWC_PROXY_NOT_FOUND", "OPENAI_SIWC_PROXY_UNAVAILABLE", "OPENAI_SIWC_INVALID_PROXY", "OPENAI_SIWC_PROXY_CHANGED",
		"OPENAI_SIWC_INVALID_HOST", "OPENAI_SIWC_REDIRECT_MISMATCH", "OPENAI_SIWC_INVALID_SESSION", "OPENAI_SIWC_INVALID_CALLBACK",
		"OPENAI_SIWC_AUTHORIZATION_LOCK_TIMEOUT", "OPENAI_SIWC_REFRESH_LOCK_UNAVAILABLE", "OPENAI_SIWC_REFRESH_LEASE_INVALID",
		"OPENAI_SIWC_EXCHANGE_UNAVAILABLE", "OPENAI_SIWC_OAUTH_ERROR", "OPENAI_SIWC_INVALID_TOKEN_RESPONSE",
		"OPENAI_SIWC_INVALID_IDENTITY", "OPENAI_SIWC_IDENTITY_MISMATCH", "OPENAI_SIWC_SCOPE_INSUFFICIENT",
		"OPENAI_SIWC_MANUAL_AUTH_REQUIRED", "OPENAI_SIWC_INVALID_LOGIN_CREDENTIAL", "OPENAI_SIWC_CACHE_INVALIDATION_FAILED",
		"OPENAI_SIWC_CREDENTIAL_SAVE_FAILED", "OPENAI_SIWC_CREDENTIAL_READBACK_FAILED":
		attrs = append(attrs, slog.String("reason", app.Reason))
	}
	if status := app.Metadata["upstream_status"]; len(status) == 3 {
		if code, err := strconv.Atoi(status); err == nil && code >= 100 && code <= 599 {
			attrs = append(attrs, slog.Int("upstream_status", code))
		}
	}
	if code := openai.PublicSIWCOAuthErrorCode(app.Metadata["upstream_error"]); code != "" {
		attrs = append(attrs, slog.String("upstream_error", code))
	}
	if app.Metadata["cloudflare_challenge"] == "true" {
		attrs = append(attrs, slog.Bool("cloudflare_challenge", true))
	}
	if app.Metadata["stage"] == "credentials" {
		attrs = append(attrs, slog.String("error_stage", "credentials"))
	}
	return attrs
}

type openAILoginOAuthTerminal struct {
	accountID     int64
	err           error
	finished      bool
	writeFailed   bool
	eventWritten  bool
	doneAttempted bool
	doneWritten   bool
}

func openAILoginOAuthResult(account *service.Account, err error) openAILoginOAuthTerminal {
	terminal := openAILoginOAuthTerminal{err: err, finished: true}
	if account != nil {
		terminal.accountID = account.ID
	}
	return terminal
}

func (h *OpenAILoginHandler) streamOpenAILogin(c *gin.Context, run func(context.Context) (*service.Account, error)) openAILoginOAuthTerminal {
	return streamOpenAILoginWithHeartbeat(c, run, 15*time.Second)
}

func streamOpenAILoginWithHeartbeat(c *gin.Context, run func(context.Context) (*service.Account, error), interval time.Duration) (terminal openAILoginOAuthTerminal) {
	prepareOpenAILoginStream(c)
	writer := c.Writer
	ctx, cancel := context.WithCancel(openAILoginRequestContext(c))
	defer cancel()
	var mu sync.Mutex
	closed := false
	// All writes, including comments and terminal events, share the same lock.
	// A failed write cancels the authorization rather than leaving an orphan session.
	write := func(event string, payload any) bool {
		var err error
		if event == "" {
			_, err = io.WriteString(writer, ": heartbeat\n\n")
		} else {
			err = encodeOpenAILoginStreamEvent(writer, event, payload)
		}
		if err == nil {
			err = flushOpenAILoginStream(writer)
		}
		if err != nil {
			terminal.writeFailed = true
			closed = true
			cancel()
			return false
		}
		return true
	}
	// Commit headers immediately, even while the first upstream request is pending.
	if !write("", nil) {
		return
	}
	ctx = service.WithOpenAILoginFlowLogger(ctx, service.OpenAILoginFlowLoggerFunc(func(_ context.Context, event service.OpenAILoginFlowLogEvent) {
		mu.Lock()
		defer mu.Unlock()
		if !closed && ctx.Err() == nil {
			write("log", event)
		}
	}))
	stop := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				mu.Lock()
				if !closed && ctx.Err() == nil {
					write("", nil)
				}
				mu.Unlock()
			}
		}
	}()
	defer func() {
		close(stop)
		<-stopped
		mu.Lock()
		closed = true
		mu.Unlock()
	}()
	// Keep the flow attached to the request and wait for its cleanup on cancellation.
	account, err := run(ctx)
	mu.Lock()
	defer mu.Unlock()
	terminal.finished, terminal.err = true, err
	if account != nil {
		terminal.accountID = account.ID
	}
	if closed || ctx.Err() != nil {
		return
	}
	closed = true
	if err != nil {
		terminal.eventWritten = write("error", openAILoginStreamErrorPayload(err))
	} else {
		terminal.eventWritten = write("result", map[string]any{"account": dto.AccountFromService(account)})
	}
	if terminal.eventWritten {
		terminal.doneAttempted = true
		terminal.doneWritten = write("done", map[string]any{"ok": err == nil})
	}
	return
}

func prepareOpenAILoginStream(c *gin.Context) {
	c.Status(http.StatusOK)
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache, no-transform")
	// Hop-by-hop headers are invalid for HTTP/2; framing belongs to net/http.
	c.Writer.Header().Del("Connection")
	c.Writer.Header().Del("Transfer-Encoding")
	c.Header("X-Accel-Buffering", "no")
}

func writeOpenAILoginStreamError(c *gin.Context, err error) openAILoginOAuthTerminal {
	prepareOpenAILoginStream(c)
	eventErr := encodeOpenAILoginStreamEvent(c.Writer, "error", openAILoginStreamErrorPayload(err))
	doneErr := encodeOpenAILoginStreamEvent(c.Writer, "done", map[string]any{"ok": false})
	flushErr := flushOpenAILoginStream(c.Writer)
	return openAILoginOAuthTerminal{
		err: err, finished: true, writeFailed: eventErr != nil || doneErr != nil || flushErr != nil,
		eventWritten:  eventErr == nil && flushErr == nil,
		doneAttempted: true, doneWritten: doneErr == nil && flushErr == nil,
	}
}

func encodeOpenAILoginStreamEvent(w io.Writer, event string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(w, "event: "+event+"\n"); err != nil {
		return err
	}
	if _, err := io.WriteString(w, "data: "+string(data)+"\n\n"); err != nil {
		return err
	}
	return nil
}

func openAILoginStreamErrorPayload(err error) map[string]any {
	app := infraerrors.FromError(err)
	var metadata map[string]string
	if app.Metadata != nil {
		event := service.OpenAILoginFlowLogEvent{Metadata: app.Metadata}
		var captured service.OpenAILoginFlowLogEvent
		ctx := service.WithOpenAILoginFlowLogger(context.Background(), service.OpenAILoginFlowLoggerFunc(func(_ context.Context, event service.OpenAILoginFlowLogEvent) {
			captured = event
		}))
		service.EmitOpenAILoginFlowEvent(ctx, event)
		metadata = captured.Metadata
	}
	message := app.Message
	if metadata != nil {
		if upstreamMessage := strings.TrimSpace(metadata["upstream_message"]); upstreamMessage != "" {
			message = upstreamMessage
		}
	}
	return map[string]any{
		"status":   app.Code,
		"reason":   app.Reason,
		"message":  message,
		"metadata": metadata,
	}
}

func flushOpenAILoginStream(w gin.ResponseWriter) error {
	w.WriteHeaderNow()
	// Gin's Flush discards errors. Unwrap it so net/http's FlushError can
	// cancel the flow immediately when a buffered write fails.
	if unwrapper, ok := w.(interface{ Unwrap() http.ResponseWriter }); ok {
		return http.NewResponseController(unwrapper.Unwrap()).Flush()
	}
	return http.NewResponseController(w).Flush()
}

// SubmitOTP submits a manually-entered OTP code for a login session.
// POST /api/v1/admin/openai/login/sessions/:id/submit-otp
func openAILoginAdminID(c *gin.Context) int64 {
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	return subject.UserID
}

func openAILoginRequestContext(c *gin.Context) context.Context {
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	return service.WithOpenAILoginOwner(c.Request.Context(), subject.UserID)
}
func (h *OpenAILoginHandler) SubmitOTP(c *gin.Context) {
	var req service.OpenAILoginSubmitOTPInput
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request")
		return
	}
	if id := c.Param("id"); id != "" {
		req.SessionID = id
	}
	if err := service.SubmitOpenAILoginOTP(openAILoginRequestContext(c), req); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, map[string]any{"ok": true})
}
func (h *OpenAILoginHandler) SelectWorkspace(c *gin.Context) {
	var req struct {
		SessionID   string `json:"session_id"`
		ChallengeID string `json:"challenge_id"`
		WorkspaceID string `json:"workspace_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request")
		return
	}
	if id := c.Param("id"); id != "" {
		req.SessionID = id
	}
	if err := service.SubmitOpenAILoginWorkspace(openAILoginRequestContext(c), req.SessionID, req.ChallengeID, req.WorkspaceID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, map[string]any{"ok": true})
}
func (h *OpenAILoginHandler) SubmitCredentials(c *gin.Context) {
	var req service.OpenAILoginSubmitCredentialsInput
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request")
		return
	}
	if id := c.Param("id"); id != "" {
		req.SessionID = id
	}
	if err := service.SubmitOpenAILoginCredentials(openAILoginRequestContext(c), req); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, map[string]any{"ok": true})
}
func (h *OpenAILoginHandler) Cancel(c *gin.Context) {
	var req struct {
		SessionID string `json:"session_id"`
	}
	if err := bindOptionalOpenAILoginJSON(c, &req); err != nil {
		response.BadRequest(c, "Invalid request")
		return
	}
	if id := c.Param("id"); id != "" {
		req.SessionID = id
	}
	if err := service.CancelOpenAILoginInteraction(openAILoginRequestContext(c), req.SessionID); err != nil {
		if infraerrors.Reason(err) == "OPENAI_LOGIN_SESSION_NOT_FOUND" {
			err = h.openAILoginService.CancelSession(openAILoginRequestContext(c), req.SessionID)
		}
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
	}
	response.Success(c, map[string]any{"ok": true})
}

// ReauthorizeAccountStream runs the email OTP login flow again for an existing OpenAI Login account (SSE stream).
// POST /api/v1/admin/openai/login/accounts/:id/reauthorize/stream
func (h *OpenAILoginHandler) ReauthorizeAccountStream(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		writeOpenAILoginStreamError(c, infraerrors.New(http.StatusBadRequest, "INVALID_ACCOUNT_ID", "Invalid account ID"))
		return
	}
	var req service.OpenAILoginReauthorizeInput
	if err := bindOptionalOpenAILoginJSON(c, &req); err != nil {
		writeOpenAILoginStreamError(c, infraerrors.New(http.StatusBadRequest, "INVALID_REQUEST", "Invalid request"))
		return
	}
	req.AccountID = accountID
	h.streamOpenAILogin(c, func(ctx context.Context) (*service.Account, error) {
		return h.openAILoginService.ReauthorizeWithEmailOTP(ctx, req)
	})
}

func (h *OpenAILoginHandler) RefreshAccount(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	var req service.OpenAILoginRefreshInput
	if err := c.ShouldBindJSON(&req); err != nil {
		// Allow empty payload; account id is supplied by route.
		req = service.OpenAILoginRefreshInput{}
	}
	req.AccountID = accountID
	account, err := h.openAILoginService.Refresh(openAILoginRequestContext(c), req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.AccountFromService(account))
}
