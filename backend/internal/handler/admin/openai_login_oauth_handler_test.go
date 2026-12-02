package admin

import (
	"bytes"
	"context"
	"time"

	"encoding/json"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpenAILoginHandler_TOTPChecksAuthenticatedOwner(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := service.NewOpenAILoginToOAuthService(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	events := make(chan service.OpenAILoginFlowLogEvent, 1)
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ctx = service.WithOpenAILoginFlowLogger(service.WithOpenAILoginOwner(ctx, 77), service.OpenAILoginFlowLoggerFunc(func(_ context.Context, event service.OpenAILoginFlowLogEvent) { events <- event }))
	go func() { _, err := svc.WaitForOpenAITOTP(ctx); done <- err }()
	var event service.OpenAILoginFlowLogEvent
	select {
	case event = <-events:
	case <-ctx.Done():
		t.Fatal("missing TOTP event")
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		id := int64(88)
		if c.GetHeader("test-owner") == "owner" {
			id = 77
		}
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: id})
	})
	handler := NewOpenAILoginHandler(nil, svc, nil)
	router.POST("/sessions/:id/submit-otp", handler.SubmitOTP)
	payload, _ := json.Marshal(map[string]any{"challenge_id": event.ChallengeID, "verification_type": "totp", "code": "123456"})
	for _, owner := range []string{"other", "owner"} {
		request := httptest.NewRequest(http.MethodPost, "/sessions/"+event.SessionID+"/submit-otp", bytes.NewReader(payload))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("test-owner", owner)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if owner == "other" {
			require.Equal(t, http.StatusForbidden, response.Code)
		} else {
			require.Equal(t, http.StatusOK, response.Code)
		}
	}
	require.NoError(t, <-done)
}

func TestOpenAILoginHandler_SelectWorkspaceRejectsEmptyWorkspaceID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := NewOpenAILoginHandler(nil, service.NewOpenAILoginToOAuthService(nil, nil, nil, nil, nil, nil, nil, nil, nil), nil)
	r.POST("/sessions/:id/select-workspace", h.SelectWorkspace)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/session-1/select-workspace", bytes.NewBufferString(`{"workspace_id":""}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
	var body response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Contains(t, body.Message, "workspace_id")
}

func TestOpenAILoginHandler_SelectWorkspaceCallsService(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := NewOpenAILoginHandler(nil, service.NewOpenAILoginToOAuthService(nil, nil, nil, nil, nil, nil, nil, nil, nil), nil)
	r.POST("/sessions/:id/select-workspace", h.SelectWorkspace)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/missing/select-workspace", bytes.NewBufferString(`{"workspace_id":"ws-1"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusConflict, w.Code)
	var body response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "OPENAI_LOGIN_SESSION_NOT_FOUND", body.Reason)
}

func TestOpenAILoginHandler_ReauthorizeOAuthMalformedJSONReturnsBadRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := NewOpenAILoginHandler(nil, service.NewOpenAILoginToOAuthService(nil, nil, nil, nil, nil, nil, nil, nil, nil), nil)
	r.POST("/accounts/:id/reauthorize-oauth", h.ReauthorizeOAuth)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/accounts/42/reauthorize-oauth", bytes.NewBufferString("{"))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
	var body response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Contains(t, body.Message, "Invalid request")
}

func TestOpenAILoginHandler_ReauthorizeOAuthEmptyBodyFallsThroughToService(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := NewOpenAILoginHandler(nil, service.NewOpenAILoginToOAuthService(nil, nil, nil, nil, nil, nil, nil, nil, nil), nil)
	r.POST("/accounts/:id/reauthorize-oauth", h.ReauthorizeOAuth)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/accounts/42/reauthorize-oauth", nil)
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusInternalServerError, w.Code)
	var body response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, service.OpenAILoginToOAuthUpdateFailedReason, body.Reason)
}

func TestOpenAILoginHandler_ReauthorizeOAuthStreamMalformedJSONReturnsStreamError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := NewOpenAILoginHandler(nil, service.NewOpenAILoginToOAuthService(nil, nil, nil, nil, nil, nil, nil, nil, nil), nil)
	r.POST("/accounts/:id/reauthorize-oauth/stream", h.ReauthorizeOAuthStream)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/accounts/42/reauthorize-oauth/stream", bytes.NewBufferString("{"))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	frames := parseOpenAILoginStreamFrames(t, w.Body.String())
	errorFrame := requireOpenAILoginStreamFrame(t, frames, "error")
	require.Equal(t, float64(http.StatusBadRequest), errorFrame.data["status"])
	require.Equal(t, "INVALID_REQUEST", errorFrame.data["reason"])
	doneFrame := requireOpenAILoginStreamFrame(t, frames, "done")
	require.Equal(t, false, doneFrame.data["ok"])
}

func TestOpenAILoginHandler_ReauthorizeOAuthStreamEmptyBodyFallsThroughToService(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := NewOpenAILoginHandler(nil, service.NewOpenAILoginToOAuthService(nil, nil, nil, nil, nil, nil, nil, nil, nil), nil)
	r.POST("/accounts/:id/reauthorize-oauth/stream", h.ReauthorizeOAuthStream)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/accounts/42/reauthorize-oauth/stream", nil)
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	frames := parseOpenAILoginStreamFrames(t, w.Body.String())
	errorFrame := requireOpenAILoginStreamFrame(t, frames, "error")
	require.Equal(t, float64(http.StatusInternalServerError), errorFrame.data["status"])
	require.Equal(t, service.OpenAILoginToOAuthUpdateFailedReason, errorFrame.data["reason"])
	doneFrame := requireOpenAILoginStreamFrame(t, frames, "done")
	require.Equal(t, false, doneFrame.data["ok"])
}

func requireOpenAILoginStreamFrame(t *testing.T, frames []openAILoginStreamFrame, event string) openAILoginStreamFrame {
	t.Helper()
	for _, frame := range frames {
		if frame.event == event {
			return frame
		}
	}
	require.FailNowf(t, "missing stream frame", "event %s not found in %#v", event, frames)
	return openAILoginStreamFrame{}
}
