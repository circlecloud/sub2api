package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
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
	if (req.CreateShadow != nil || flow == "siwc") && adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
		response.Error(c, http.StatusForbidden, "SIWC authorization requires an administrator")
		return
	}
	req.AdminID = openAILoginAdminID(c)
	account, err := h.openAILoginToOAuthService.CreateOAuthFromEmailOTP(openAILoginRequestContext(c), req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.AccountFromService(account))
}

func (h *OpenAILoginHandler) CreateOAuthStream(c *gin.Context) {
	var req service.OpenAILoginCreateOAuthInput
	if err := c.ShouldBindJSON(&req); err != nil {
		writeOpenAILoginStreamError(c, infraerrors.New(http.StatusBadRequest, "INVALID_REQUEST", "Invalid request: "+err.Error()))
		return
	}
	flow, _ := service.NormalizeOpenAIOAuthFlow(req.OAuthFlow)
	if (req.CreateShadow != nil || flow == "siwc") && adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
		writeOpenAILoginStreamError(c, infraerrors.Forbidden("OPENAI_SIWC_ADMIN_REQUIRED", "SIWC authorization requires an administrator"))
		return
	}
	req.AdminID = openAILoginAdminID(c)
	h.streamOpenAILogin(c, func(ctx context.Context) (*service.Account, error) {
		return h.openAILoginToOAuthService.CreateOAuthFromEmailOTP(ctx, req)
	})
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
	account, err := h.openAILoginToOAuthService.ReauthorizeOAuthFromEmailOTP(openAILoginRequestContext(c), req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.AccountFromService(account))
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
	h.streamOpenAILogin(c, func(ctx context.Context) (*service.Account, error) {
		return h.openAILoginToOAuthService.ReauthorizeOAuthFromEmailOTP(ctx, req)
	})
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

func (h *OpenAILoginHandler) streamOpenAILogin(c *gin.Context, run func(context.Context) (*service.Account, error)) {
	streamOpenAILoginWithHeartbeat(c, run, 15*time.Second)
}

func streamOpenAILoginWithHeartbeat(c *gin.Context, run func(context.Context) (*service.Account, error), interval time.Duration) {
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
	if closed || ctx.Err() != nil {
		return
	}
	closed = true
	if err != nil {
		if write("error", openAILoginStreamErrorPayload(err)) {
			write("done", map[string]any{"ok": false})
		}
		return
	}
	if write("result", map[string]any{"account": dto.AccountFromService(account)}) {
		write("done", map[string]any{"ok": true})
	}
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

func writeOpenAILoginStreamError(c *gin.Context, err error) {
	prepareOpenAILoginStream(c)
	_ = encodeOpenAILoginStreamEvent(c.Writer, "error", openAILoginStreamErrorPayload(err))
	_ = encodeOpenAILoginStreamEvent(c.Writer, "done", map[string]any{"ok": false})
	flushOpenAILoginStream(c.Writer)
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
