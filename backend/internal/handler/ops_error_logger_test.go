package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type ingressRejectSettingRepo struct {
	service.SettingRepository
	getValueCalls int
}

func (r *ingressRejectSettingRepo) GetValue(context.Context, string) (string, error) {
	r.getValueCalls++
	return "", service.ErrSettingNotFound
}

func (r *ingressRejectSettingRepo) GetMultiple(context.Context, []string) (map[string]string, error) {
	r.getValueCalls++
	return map[string]string{}, nil
}

func (r *ingressRejectSettingRepo) Set(context.Context, string, string) error {
	return nil
}

type ingressRejectOpsRepo struct {
	service.OpsRepository
	insertCalls int
	entries     []*service.OpsInsertErrorLogInput
}

func (r *ingressRejectOpsRepo) InsertErrorLog(_ context.Context, entry *service.OpsInsertErrorLogInput) (int64, error) {
	r.insertCalls++
	r.entries = append(r.entries, entry)
	return 0, nil
}

func (r *ingressRejectOpsRepo) BatchInsertErrorLogs(_ context.Context, entries []*service.OpsInsertErrorLogInput) (int64, error) {
	r.insertCalls++
	r.entries = append(r.entries, entries...)
	return 0, nil
}

func TestSetOpsRequestContextCapturesBillingGroupDisplayModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), service.CompositeRouteDecision{
		Matched: true, PublicModel: "public-alias", UpstreamModel: "internal-model", TargetPlatform: service.PlatformOpenAI,
	}))
	setOpsRequestContext(c, "internal-model", true)
	require.Equal(t, "public-alias", c.GetString(billingGroupDisplayModelKey))
	require.Equal(t, "internal-model", c.GetString(opsModelKey))
	require.True(t, c.GetBool(opsStreamKey))
	require.Equal(t, "internal-model", c.Request.Context().Value(ctxkey.Model))

	c.Request = c.Request.WithContext(service.ClearCompositeRouteContext(c.Request.Context()))
	setOpsRequestContext(c, "next-internal-model", false)
	require.Equal(t, "public-alias", c.GetString(billingGroupDisplayModelKey))
	require.Equal(t, "next-internal-model", c.GetString(opsModelKey))
	require.False(t, c.GetBool(opsStreamKey))

	// An empty initialization clears display state, including a stale public alias.
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.RequestedPublicModel, "stale-public-alias"))
	setOpsRequestContext(c, " \t ", false)
	_, exists := c.Get(billingGroupDisplayModelKey)
	require.False(t, exists)
	c.Request = c.Request.WithContext(service.ClearCompositeRouteContext(c.Request.Context()))
	setOpsRequestContext(c, "new-request-model", false)
	require.Equal(t, "new-request-model", c.GetString(billingGroupDisplayModelKey))

	setOpsRequestContext(nil, "model", false)
	withoutRequest, _ := gin.CreateTestContext(httptest.NewRecorder())
	setOpsRequestContext(withoutRequest, "fallback-model", false)
	require.Equal(t, "fallback-model", withoutRequest.GetString(billingGroupDisplayModelKey))
}

func TestSetOpsRequestMetadataKeepsConnectionRequestStable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	setOpsRequestContext(c, "first-model", true)
	request := c.Request
	start := make(chan struct{})
	readError := make(chan error, 1)
	var done sync.WaitGroup
	done.Add(2)
	go func() {
		defer done.Done()
		<-start
		for turn := range 1000 {
			model := fmt.Sprintf("turn-model-%d", turn)
			setBillingGroupDisplayModel(c, model)
			setOpsRequestMetadata(c, model, true)
		}
	}()
	go func() {
		defer done.Done()
		<-start
		for range 1000 {
			if c.Request != request || c.Request.Context().Value(ctxkey.Model) != "first-model" {
				readError <- fmt.Errorf("turn metadata replaced the connection request context")
				return
			}
			if sessionID := service.ExtractClientSessionID(c); sessionID != "" {
				readError <- fmt.Errorf("turn metadata changed the connection session ID: %q", sessionID)
				return
			}
		}
	}()
	close(start)
	done.Wait()
	close(readError)
	for err := range readError {
		require.NoError(t, err)
	}
	require.Same(t, request, c.Request)
	require.Equal(t, "first-model", c.Request.Context().Value(ctxkey.Model))
	require.Equal(t, "turn-model-999", c.GetString(opsModelKey))
	require.Equal(t, "turn-model-999", c.GetString(billingGroupDisplayModelKey))
	require.True(t, c.GetBool(opsStreamKey))
	setOpsRequestMetadata(nil, "model", false)
}

func TestOpsErrorLoggerMiddleware_MultiGroupModelMessage(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 2)
	gin.SetMode(gin.TestMode)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	var wantMessage string
	router.POST("/v1/responses", func(c *gin.Context) {
		groups := []*service.Group{{ID: 1, Name: "first"}, {ID: 2, Name: "second"}}
		state := service.NewAPIKeyGroupRouteState(groups)
		for i := range groups {
			state.RecordFailure(i, service.GroupFailurePhaseHandler, service.GroupFailureCodeNoAvailableAccounts, "", service.ErrNoAvailableAccounts)
		}
		c.Set(string(middleware2.ContextKeyBillingGroupRouteState), state)
		setOpsRequestContext(c, "public-model", false)
		_, wantMessage, _, _ = multiGroupRouteUnavailableDetails(c)
		require.True(t, (&OpenAIGatewayHandler{}).handleOpenAIMultiGroupRouteUnavailable(c, false))
	})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	require.Equal(t, int64(1), OpsErrorLogQueueLength())
	job := <-opsErrorLogQueue
	require.Equal(t, http.StatusServiceUnavailable, job.entry.StatusCode)
	require.Equal(t, wantMessage, job.entry.ErrorMessage)
	require.Contains(t, job.entry.ErrorMessage, `模型 public-model 无可用分组`)
	parsed := parseOpsErrorResponse([]byte(job.entry.ErrorBody))
	require.Equal(t, wantMessage, parsed.Message)
	require.Equal(t, "multi_group_route_unavailable", parsed.Reason)
	require.Len(t, parsed.Metadata["group_failures"], 2)
}

func TestOpsErrorLogQueueByteBudget(t *testing.T) {
	previousBytes := opsErrorLogQueueBytes.Load()
	previousLen := opsErrorLogQueueLen.Load()
	opsErrorLogQueueBytes.Store(0)
	opsErrorLogQueueLen.Store(0)
	t.Cleanup(func() {
		opsErrorLogQueueBytes.Store(previousBytes)
		opsErrorLogQueueLen.Store(previousLen)
	})

	if !reserveOpsErrorLogQueueBytes(opsErrorLogMaxQueueBytes - 1) {
		t.Fatal("first reservation within byte budget should succeed")
	}
	if reserveOpsErrorLogQueueBytes(2) {
		t.Fatal("reservation beyond byte budget should be rejected")
	}
	if got := OpsErrorLogQueueBytes(); got != opsErrorLogMaxQueueBytes-1 {
		t.Fatalf("queued bytes = %d, want %d", got, opsErrorLogMaxQueueBytes-1)
	}
	if got := OpsErrorLogQueueLength(); got != 1 {
		t.Fatalf("queue length = %d, want 1", got)
	}
}

func TestEstimateOpsErrorLogJobBytesIncludesVariablePayloads(t *testing.T) {
	base := estimateOpsErrorLogJobBytes(&service.OpsInsertErrorLogInput{})
	message := "upstream message"
	detail := "upstream detail"
	events := `[{"error":"x"}]`
	entry := &service.OpsInsertErrorLogInput{
		ErrorBody:            strings.Repeat("x", 1024),
		ErrorMessage:         "client error",
		UserAgent:            "test-agent",
		UpstreamErrorMessage: &message,
		UpstreamErrorDetail:  &detail,
		UpstreamErrorsJSON:   &events,
	}
	if got := estimateOpsErrorLogJobBytes(entry); got <= base+1024 {
		t.Fatalf("estimated bytes = %d, expected variable payloads above %d", got, base+1024)
	}
}

type opsIgnoreSettingRepoStub struct {
	value string
}

func (s *opsIgnoreSettingRepoStub) Get(ctx context.Context, key string) (*service.Setting, error) {
	return nil, nil
}

func (s *opsIgnoreSettingRepoStub) GetValue(ctx context.Context, key string) (string, error) {
	if key == service.SettingKeyOpsAdvancedSettings {
		return s.value, nil
	}
	return "", nil
}

func (s *opsIgnoreSettingRepoStub) Set(ctx context.Context, key, value string) error {
	if key == service.SettingKeyOpsAdvancedSettings {
		s.value = value
	}
	return nil
}

func (s *opsIgnoreSettingRepoStub) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	result := make(map[string]string, len(keys))
	for _, key := range keys {
		value, _ := s.GetValue(ctx, key)
		result[key] = value
	}
	return result, nil
}

func (s *opsIgnoreSettingRepoStub) SetMultiple(ctx context.Context, settings map[string]string) error {
	for key, value := range settings {
		if err := s.Set(ctx, key, value); err != nil {
			return err
		}
	}
	return nil
}

func (s *opsIgnoreSettingRepoStub) GetAll(ctx context.Context) (map[string]string, error) {
	return map[string]string{service.SettingKeyOpsAdvancedSettings: s.value}, nil
}

func (s *opsIgnoreSettingRepoStub) Delete(ctx context.Context, key string) error {
	if key == service.SettingKeyOpsAdvancedSettings {
		s.value = ""
	}
	return nil
}

func resetOpsErrorLoggerStateForTest(t *testing.T) {
	t.Helper()

	opsErrorLogMu.Lock()
	ch := opsErrorLogQueue
	opsErrorLogQueue = nil
	opsErrorLogStopping = true
	opsErrorLogMu.Unlock()

	if ch != nil {
		close(ch)
	}
	opsErrorLogWorkersWg.Wait()

	opsErrorLogOnce = sync.Once{}
	opsErrorLogStopOnce = sync.Once{}
	opsErrorLogWorkersWg = sync.WaitGroup{}
	opsErrorLogMu = sync.RWMutex{}
	opsErrorLogStopping = false

	opsErrorLogQueueLen.Store(0)
	opsErrorLogQueueBytes.Store(0)
	opsErrorLogEnqueued.Store(0)
	opsErrorLogDropped.Store(0)
	opsErrorLogProcessed.Store(0)
	opsErrorLogSanitized.Store(0)
	opsErrorLogLastDropLogAt.Store(0)

	opsErrorLogShutdownCh = make(chan struct{})
	opsErrorLogShutdownOnce = sync.Once{}
	opsErrorLogDrained.Store(false)
}

func TestAttachOpsOpenAIAccountSelectFailure_MergesStructuredDetailsIntoErrorBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	service.SetOpsOpenAIAccountSelectFailure(c, service.OpenAIAccountScheduleDecision{
		Layer:                  "load_balance",
		FailureReason:          "warm_pool_empty",
		FailureDetail:          "schedulable_accounts=0",
		CandidateCount:         0,
		WarmPoolTried:          true,
		WarmPoolCandidateCount: 0,
	}, service.ErrNoAvailableAccounts, 2)

	entry := &service.OpsInsertErrorLogInput{ErrorBody: `{"error":{"message":"Service temporarily unavailable"}}`}
	attachOpsOpenAIAccountSelectFailure(c, entry)

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(entry.ErrorBody), &payload))
	selection, ok := payload["openai_account_select_failure"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "warm_pool_empty", selection["failure_reason"])
	require.Equal(t, "schedulable_accounts=0", selection["failure_detail"])
	require.EqualValues(t, 2, selection["excluded_account_count"])
}

func TestEnqueueOpsErrorLog_QueueFullDrop(t *testing.T) {
	resetOpsErrorLoggerStateForTest(t)

	// 禁止 enqueueOpsErrorLog 触发 workers，使用测试队列验证满队列降级。
	opsErrorLogOnce.Do(func() {})

	opsErrorLogMu.Lock()
	opsErrorLogQueue = make(chan opsErrorLogJob, 1)
	opsErrorLogMu.Unlock()

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	entry := &service.OpsInsertErrorLogInput{ErrorPhase: "upstream", ErrorType: "upstream_error"}

	enqueueOpsErrorLog(ops, entry)
	enqueueOpsErrorLog(ops, entry)

	require.Equal(t, int64(1), OpsErrorLogEnqueuedTotal())
	require.Equal(t, int64(1), OpsErrorLogDroppedTotal())
	require.Equal(t, int64(1), OpsErrorLogQueueLength())
}

func TestEnqueueOpsErrorLog_EarlyReturnBranches(t *testing.T) {
	resetOpsErrorLoggerStateForTest(t)

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	entry := &service.OpsInsertErrorLogInput{ErrorPhase: "upstream", ErrorType: "upstream_error"}

	// nil 入参分支
	enqueueOpsErrorLog(nil, entry)
	enqueueOpsErrorLog(ops, nil)
	require.Equal(t, int64(0), OpsErrorLogEnqueuedTotal())

	// shutdown 分支
	close(opsErrorLogShutdownCh)
	enqueueOpsErrorLog(ops, entry)
	require.Equal(t, int64(0), OpsErrorLogEnqueuedTotal())

	// stopping 分支
	resetOpsErrorLoggerStateForTest(t)
	opsErrorLogMu.Lock()
	opsErrorLogStopping = true
	opsErrorLogMu.Unlock()
	enqueueOpsErrorLog(ops, entry)
	require.Equal(t, int64(0), OpsErrorLogEnqueuedTotal())

	// queue nil 分支（防止启动 worker 干扰）
	resetOpsErrorLoggerStateForTest(t)
	opsErrorLogOnce.Do(func() {})
	opsErrorLogMu.Lock()
	opsErrorLogQueue = nil
	opsErrorLogMu.Unlock()
	enqueueOpsErrorLog(ops, entry)
	require.Equal(t, int64(0), OpsErrorLogEnqueuedTotal())
}

func TestOpsCaptureWriterPool_ResetOnRelease(t *testing.T) {
	gin.SetMode(gin.TestMode)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/test", nil)

	writer := acquireOpsCaptureWriter(c.Writer)
	require.NotNil(t, writer)
	c.Writer.WriteHeader(http.StatusInternalServerError)
	_, err := writer.WriteString("temp-error-body")
	require.NoError(t, err)
	require.NotEmpty(t, writer.capturedBytes())

	releaseOpsCaptureWriter(writer)

	reused := acquireOpsCaptureWriter(c.Writer)
	defer releaseOpsCaptureWriter(reused)

	require.Empty(t, reused.capturedBytes(), "writer should be reset before reuse")
}

func TestOpsCaptureWriterPool_DropsLargeBuffers(t *testing.T) {
	state := &opsCaptureWriterState{}
	state.buf.Grow(opsCaptureWriterPoolMaxRetainedCapacity + 1)
	require.False(t, shouldPoolOpsCaptureWriterState(state))
}

func TestEnqueueOpsErrorLog_SanitizesAndBoundsBodyBeforeQueue(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 1)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	secret := strings.Repeat("s", service.OpsErrorLogQueueBodyMaxBytes)
	plainBearerSecret := "queue-bearer-secret"
	upstreamMessage := "transport failed with Bearer " + plainBearerSecret
	upstreamDetail := "refresh_token=" + secret
	entry := &service.OpsInsertErrorLogInput{
		ErrorPhase:           "request",
		ErrorType:            "api_error",
		ErrorMessage:         "authorization=Bearer " + plainBearerSecret,
		ErrorBody:            `{"authorization":"Bearer ` + secret + `","message":"failed"}`,
		UserAgent:            "test-client access_token=" + plainBearerSecret,
		UpstreamEndpoint:     "/proxy?refresh_token=" + plainBearerSecret,
		UpstreamErrorMessage: &upstreamMessage,
		UpstreamErrorDetail:  &upstreamDetail,
		UpstreamErrors: []*service.OpsUpstreamErrorEvent{{
			Kind:    "request_error",
			Message: "access_token=" + secret,
			Detail:  "private_key=" + secret,
		}},
	}

	enqueueOpsErrorLog(ops, entry)
	job := <-opsErrorLogQueue
	require.LessOrEqual(t, len(job.entry.ErrorBody), service.OpsErrorLogQueueBodyMaxBytes)
	require.NotContains(t, job.entry.ErrorBody, secret)
	require.NotContains(t, job.entry.ErrorMessage, plainBearerSecret)
	require.NotContains(t, job.entry.UserAgent, plainBearerSecret)
	require.NotContains(t, job.entry.UpstreamEndpoint, plainBearerSecret)
	require.NotContains(t, *job.entry.UpstreamErrorMessage, plainBearerSecret)
	require.Contains(t, *job.entry.UpstreamErrorMessage, "Bearer [REDACTED]")
	require.NotContains(t, *job.entry.UpstreamErrorDetail, secret)
	require.Nil(t, job.entry.UpstreamErrors)
	require.NotNil(t, job.entry.UpstreamErrorsJSON)
	require.NotContains(t, *job.entry.UpstreamErrorsJSON, secret)
	require.Contains(t, *job.entry.UpstreamErrorsJSON, "***")
	require.Equal(t, int64(1), OpsErrorLogSanitizedTotal())
}

func TestOpsErrorLoggerMiddleware_AttachesRectifierRetryCountToErrorBody(t *testing.T) {
	resetOpsErrorLoggerStateForTest(t)
	gin.SetMode(gin.TestMode)

	opsErrorLogOnce.Do(func() {})
	opsErrorLogMu.Lock()
	opsErrorLogQueue = make(chan opsErrorLogJob, 1)
	opsErrorLogMu.Unlock()

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(ops))
	r.GET("/v1/responses", func(c *gin.Context) {
		service.SetOpsRectifierRetryCount(c, 2)
		c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"message": "Gateway timeout while waiting for upstream response"}})
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadGateway, rec.Code)
	select {
	case job := <-opsErrorLogQueue:
		require.NotNil(t, job.entry)
		require.EqualValues(t, 2, job.entry.RectifierRetryCount)
		var body map[string]any
		require.NoError(t, json.Unmarshal([]byte(job.entry.ErrorBody), &body))
		require.EqualValues(t, 2, body["rectifier_retry_count"])
	default:
		t.Fatal("expected error log to be enqueued")
	}
}

func TestOpsErrorLoggerMiddleware_LogsExplicitRequestError499WhenResponseAlreadyStarted(t *testing.T) {
	resetOpsErrorLoggerStateForTest(t)
	gin.SetMode(gin.TestMode)

	opsErrorLogOnce.Do(func() {})
	opsErrorLogMu.Lock()
	opsErrorLogQueue = make(chan opsErrorLogJob, 1)
	opsErrorLogMu.Unlock()

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(ops))
	r.GET("/v1/responses", func(c *gin.Context) {
		setOpsRequestContext(c, "gpt-image-2", true)
		service.SetOpsRequestError(c, 499, "client_closed", "client disconnected before image stream completed", "stream_end_reason=client_disconnected image_count=0")
		c.Status(http.StatusOK)
		_, _ = c.Writer.Write([]byte("event: response.created\n\n"))
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	select {
	case job := <-opsErrorLogQueue:
		require.NotNil(t, job.entry)
		require.Equal(t, 499, job.entry.StatusCode)
		require.Equal(t, "request", job.entry.ErrorPhase)
		require.Equal(t, "client_closed", job.entry.ErrorType)
		require.Equal(t, "client disconnected before image stream completed", job.entry.ErrorMessage)
		require.Equal(t, "stream_end_reason=client_disconnected image_count=0", job.entry.ErrorBody)
		require.Equal(t, "downstream_client", job.entry.ErrorSource)
		require.Equal(t, "client", job.entry.ErrorOwner)
		require.True(t, job.entry.IsBusinessLimited)
		require.Equal(t, "gpt-image-2", job.entry.Model)
		require.True(t, job.entry.Stream)
	default:
		t.Fatal("expected explicit 499 request error log to be enqueued")
	}
}

func TestOpsErrorLoggerMiddleware_ImageRouteUpstream400ClientErrorCountsAsProviderError(t *testing.T) {
	resetOpsErrorLoggerStateForTest(t)
	gin.SetMode(gin.TestMode)

	opsErrorLogOnce.Do(func() {})
	opsErrorLogMu.Lock()
	opsErrorLogQueue = make(chan opsErrorLogJob, 1)
	opsErrorLogMu.Unlock()

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(ops))
	r.POST("/v1/responses", func(c *gin.Context) {
		service.SetOpsUpstreamError(c, http.StatusBadRequest, "Error while downloading file", "")
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"type": "invalid_request_error", "message": "Error while downloading file"}})
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	select {
	case job := <-opsErrorLogQueue:
		require.NotNil(t, job.entry)
		require.Equal(t, "upstream", job.entry.ErrorPhase)
		require.Equal(t, "invalid_request_error", job.entry.ErrorType)
		require.Equal(t, "provider", job.entry.ErrorOwner)
		require.Equal(t, "upstream_http", job.entry.ErrorSource)
		require.False(t, job.entry.IsBusinessLimited)
		require.NotNil(t, job.entry.UpstreamStatusCode)
		require.Equal(t, http.StatusBadRequest, *job.entry.UpstreamStatusCode)
	default:
		t.Fatal("expected upstream image route error log to be enqueued")
	}
}

func TestOpsErrorLoggerMiddleware_RecoveredUpstreamErrorEnqueuesRecoveredLog(t *testing.T) {
	resetOpsErrorLoggerStateForTest(t)
	gin.SetMode(gin.TestMode)

	opsErrorLogOnce.Do(func() {})
	opsErrorLogMu.Lock()
	opsErrorLogQueue = make(chan opsErrorLogJob, 1)
	opsErrorLogMu.Unlock()

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(ops))
	r.GET("/v1/responses", func(c *gin.Context) {
		c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{{
			Platform:           service.PlatformOpenAI,
			AccountID:          42,
			AccountName:        "sticky-openai",
			UpstreamStatusCode: http.StatusBadGateway,
			Kind:               "request_error:rectifier_timeout",
			Message:            "OpenAI response header timeout after 8s on header attempt 2",
			Detail:             "phase=response_header timeout_ms=8000 attempt=2 header_attempt=2 first_token_attempt=1 authorization=Bearer upstream-secret",
		}})
		c.Status(http.StatusOK)
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	select {
	case job := <-opsErrorLogQueue:
		require.NotNil(t, job.entry)
		require.Equal(t, http.StatusOK, job.entry.StatusCode)
		require.Equal(t, "Recovered upstream error 502: OpenAI response header timeout after 8s on header attempt 2", job.entry.ErrorMessage)
		require.Nil(t, job.entry.UpstreamErrors)
		require.NotNil(t, job.entry.UpstreamErrorsJSON)
		require.NotContains(t, *job.entry.UpstreamErrorsJSON, "upstream-secret")
		require.Contains(t, *job.entry.UpstreamErrorsJSON, "***")
		var events []service.OpsUpstreamErrorEvent
		require.NoError(t, json.Unmarshal([]byte(*job.entry.UpstreamErrorsJSON), &events))
		require.Len(t, events, 1)
		require.Equal(t, "request_error:rectifier_timeout", events[0].Kind)
	default:
		t.Fatal("expected recovered upstream error log to be enqueued")
	}
}

func TestOpsErrorLoggerMiddleware_RecoveredUpstreamErrorHonorsIgnoreSettings(t *testing.T) {
	resetOpsErrorLoggerStateForTest(t)
	gin.SetMode(gin.TestMode)

	opsErrorLogOnce.Do(func() {})
	opsErrorLogMu.Lock()
	opsErrorLogQueue = make(chan opsErrorLogJob, 1)
	opsErrorLogMu.Unlock()

	repo := &opsIgnoreSettingRepoStub{value: `{"ignore_no_available_accounts":true}`}
	ops := service.NewOpsService(nil, repo, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(ops))
	r.GET("/v1/responses", func(c *gin.Context) {
		service.SetOpsUpstreamError(c, http.StatusServiceUnavailable, "No available accounts", "")
		c.Status(http.StatusOK)
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	select {
	case job := <-opsErrorLogQueue:
		t.Fatalf("expected recovered upstream error to be skipped, got %#v", job.entry)
	default:
	}
}

func TestOpsErrorLoggerMiddleware_BackfillsBusinessErrorIDsFromStructuredMetadata(t *testing.T) {
	resetOpsErrorLoggerStateForTest(t)
	gin.SetMode(gin.TestMode)

	opsErrorLogOnce.Do(func() {})
	opsErrorLogMu.Lock()
	opsErrorLogQueue = make(chan opsErrorLogJob, 1)
	opsErrorLogMu.Unlock()

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(ops))
	r.GET("/v1/messages", func(c *gin.Context) {
		middleware2.AbortWithStructuredError(c, http.StatusForbidden, "SUBSCRIPTION_NOT_FOUND", "未找到有效订阅", "SUBSCRIPTION_NOT_FOUND", map[string]string{
			"api_key_id": "17",
			"user_id":    "23",
			"group_id":   "42",
		})
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/messages", nil)
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusForbidden, rec.Code)
	select {
	case job := <-opsErrorLogQueue:
		require.NotNil(t, job.entry)
		require.Equal(t, int64(17), *job.entry.APIKeyID)
		require.Equal(t, int64(23), *job.entry.UserID)
		require.Equal(t, int64(42), *job.entry.GroupID)
		require.Equal(t, "request", job.entry.ErrorPhase)
		require.Equal(t, "subscription_error", job.entry.ErrorType)
		require.True(t, job.entry.IsBusinessLimited)
	default:
		t.Fatal("expected structured business error log to be enqueued")
	}
}

func TestOpsErrorLoggerMiddleware_ChannelModelRestrictionCountsAsBusinessLimited(t *testing.T) {
	resetOpsErrorLoggerStateForTest(t)
	gin.SetMode(gin.TestMode)

	opsErrorLogOnce.Do(func() {})
	opsErrorLogMu.Lock()
	opsErrorLogQueue = make(chan opsErrorLogJob, 1)
	opsErrorLogMu.Unlock()

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(ops))
	r.GET("/openai/v1/responses", func(c *gin.Context) {
		service.SetOpsOpenAIAccountSelectFailure(c, service.OpenAIAccountScheduleDecision{
			FailureReason: "channel_model_restricted",
			FailureDetail: "当前分组 NarraFork(5) 不支持 gpt-image-2 模型",
		}, nil, 0)
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": gin.H{
				"type":    "api_error",
				"message": "当前分组 NarraFork(5) 不支持 gpt-image-2 模型",
			},
		})
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/openai/v1/responses", nil)
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	select {
	case job := <-opsErrorLogQueue:
		require.NotNil(t, job.entry)
		require.Equal(t, "routing", job.entry.ErrorPhase)
		require.True(t, job.entry.IsBusinessLimited)
		require.Contains(t, job.entry.ErrorBody, "channel_model_restricted")
	default:
		t.Fatal("expected channel model restriction log to be enqueued")
	}
}

func TestOpsErrorLoggerMiddleware_DoesNotBreakOuterMiddlewares(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(middleware2.Recovery())
	r.Use(middleware2.RequestLogger())
	r.Use(middleware2.Logger())
	r.GET("/v1/messages", OpsErrorLoggerMiddleware(nil), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/messages", nil)

	require.NotPanics(t, func() {
		r.ServeHTTP(rec, req)
	})
	require.Equal(t, http.StatusNoContent, rec.Code)
}

// setupOpsErrorLogTestQueue 阻止 enqueueOpsErrorLog 启动真实 worker，改用可检查的测试队列。
func setupOpsErrorLogTestQueue(t *testing.T, size int) {
	t.Helper()
	resetOpsErrorLoggerStateForTest(t)
	opsErrorLogOnce.Do(func() {})
	opsErrorLogMu.Lock()
	opsErrorLogQueue = make(chan opsErrorLogJob, size)
	opsErrorLogMu.Unlock()
}

func TestOpsErrorLoggerMiddleware_HardSkipsIngressRejection(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 4)
	gin.SetMode(gin.TestMode)

	settings := &ingressRejectSettingRepo{}
	repo := &ingressRejectOpsRepo{}
	ops := service.NewOpsService(repo, settings, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	// Construction may read unrelated runtime settings; only request-path reads matter here.
	settings.getValueCalls = 0

	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.GET("/v1/messages", func(c *gin.Context) {
		middleware2.MarkIngressRejected(c, middleware2.IngressRejectInvalidAPIKey)
		c.JSON(http.StatusUnauthorized, gin.H{"code": "INVALID_API_KEY", "message": "Invalid API key"})
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/messages", nil)
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.JSONEq(t, `{"code":"INVALID_API_KEY","message":"Invalid API key"}`, w.Body.String())
	require.Zero(t, settings.getValueCalls, "ingress rejection must bypass monitoring settings reads")
	require.Zero(t, repo.insertCalls, "ingress rejection must bypass inserts")
	require.Zero(t, OpsErrorLogEnqueuedTotal(), "ingress rejection must not enter the error queue")
}

func TestOpsErrorLoggerMiddleware_DedicatedCyberSessionBlockRecordsExactlyOnce(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 3)
	gin.SetMode(gin.TestMode)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := &OpenAIGatewayHandler{opsService: ops}
	apiKey := &service.APIKey{ID: 41, Key: "sk-dedicated-test"}
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.POST("/v1/responses", func(c *gin.Context) {
		h.enqueueCyberSessionBlockedOpsEntry(c, apiKey, "gpt-test", "session-block-hash")
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{
			"type": "permission_error", "code": "session_blocked_by_cyber_policy", "message": "blocked",
		}})
	})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))

	require.Equal(t, http.StatusForbidden, recorder.Code)
	require.Equal(t, int64(1), OpsErrorLogQueueLength())
	job := <-opsErrorLogQueue
	require.Equal(t, "cyber_policy_session_blocked", job.entry.ErrorType)
	require.Equal(t, http.StatusForbidden, job.entry.StatusCode)
}

func TestOpsErrorLoggerMiddleware_OrdinaryPermissionStillRecords(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 2)
	gin.SetMode(gin.TestMode)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.POST("/v1/responses", func(c *gin.Context) {
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{
			"type": "permission_error", "code": "permission_denied", "message": "denied",
		}})
	})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))

	require.Equal(t, int64(1), OpsErrorLogQueueLength())
	job := <-opsErrorLogQueue
	require.Equal(t, "permission_error", job.entry.ErrorType)
	require.Equal(t, http.StatusForbidden, job.entry.StatusCode)
}

func TestOpsErrorLoggerMiddleware_RecordsRecoveredUpstreamTelemetryOutsideFailureSLA(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 2)
	gin.SetMode(gin.TestMode)

	repo := &ingressRejectOpsRepo{}
	ops := service.NewOpsService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.POST("/v1/responses", func(c *gin.Context) {
		c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{{
			UpstreamStatusCode: http.StatusTooManyRequests,
			Message:            "earlier attempt was rate limited",
		}})
		c.JSON(http.StatusOK, gin.H{"status": "completed"})
	})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, int64(1), OpsErrorLogQueueLength())
	job := <-opsErrorLogQueue
	require.Nil(t, job.entry.UpstreamErrors, "raw attempts must be released before async queueing")
	require.NotNil(t, job.entry.UpstreamErrorsJSON)
	queuedEvents, err := service.ParseOpsUpstreamErrors(*job.entry.UpstreamErrorsJSON)
	require.NoError(t, err)
	require.Len(t, queuedEvents, 1)
	require.Equal(t, http.StatusTooManyRequests, queuedEvents[0].UpstreamStatusCode)

	flushOpsErrorLogBatch([]opsErrorLogJob{job})
	require.Equal(t, 1, repo.insertCalls)
	require.Len(t, repo.entries, 1)
	persisted := repo.entries[0]
	require.Equal(t, http.StatusOK, persisted.StatusCode, "recovered telemetry must remain outside failed-request SLA")
	require.Equal(t, "upstream", persisted.ErrorPhase)
	require.Equal(t, "upstream_error", persisted.ErrorType)
	require.Equal(t, "Recovered upstream error 429: earlier attempt was rate limited", persisted.ErrorMessage)
	require.NotNil(t, persisted.UpstreamErrorsJSON)
	persistedEvents, err := service.ParseOpsUpstreamErrors(*persisted.UpstreamErrorsJSON)
	require.NoError(t, err)
	require.Len(t, persistedEvents, 1)
	require.Equal(t, http.StatusTooManyRequests, persistedEvents[0].UpstreamStatusCode)
}

func TestOpsErrorLoggerMiddleware_RecoveredTelemetryFiltersSkipMonitoringAttempts(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 2)
	gin.SetMode(gin.TestMode)

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.POST("/v1/responses", func(c *gin.Context) {
		c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{
			{UpstreamStatusCode: http.StatusTooManyRequests, Message: "visible retry"},
			{UpstreamStatusCode: http.StatusBadGateway, Message: "hidden retry", SkipMonitoring: true},
		})
		c.JSON(http.StatusOK, gin.H{"status": "completed"})
	})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))

	require.Equal(t, int64(1), OpsErrorLogQueueLength())
	job := <-opsErrorLogQueue
	require.Equal(t, "Recovered upstream error 429: visible retry", job.entry.ErrorMessage)
	require.NotNil(t, job.entry.UpstreamErrorsJSON)
	events, err := service.ParseOpsUpstreamErrors(*job.entry.UpstreamErrorsJSON)
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, "visible retry", events[0].Message)
}

func TestOpsErrorLoggerMiddleware_RecoveredTelemetrySkipsAllHiddenAttempts(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 2)
	gin.SetMode(gin.TestMode)

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.POST("/v1/responses", func(c *gin.Context) {
		c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{{
			UpstreamStatusCode: http.StatusTooManyRequests,
			Message:            "hidden retry",
			SkipMonitoring:     true,
		}})
		c.JSON(http.StatusOK, gin.H{"status": "completed"})
	})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))

	require.Equal(t, int64(0), OpsErrorLogQueueLength())
}

func TestOpsErrorLoggerMiddleware_IntermediateSkipMonitoringDoesNotHideFinalVisibleFailure(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 2)
	gin.SetMode(gin.TestMode)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.POST("/v1/responses", func(c *gin.Context) {
		c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{
			{UpstreamStatusCode: http.StatusBadGateway, Message: "hidden retry", SkipMonitoring: true},
			{UpstreamStatusCode: http.StatusServiceUnavailable, Message: "visible final"},
		})
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"type": "upstream_error", "message": "visible final"}})
	})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))
	require.Equal(t, int64(1), OpsErrorLogQueueLength())
	job := <-opsErrorLogQueue
	require.Equal(t, http.StatusServiceUnavailable, job.entry.StatusCode)
	require.Equal(t, "visible final", job.entry.ErrorMessage)
}

func TestOpsErrorLoggerMiddleware_CapturesSplitResponsesFailedSSE(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 2)
	gin.SetMode(gin.TestMode)

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.POST("/v1/responses", func(c *gin.Context) {
		setOpsRequestContext(c, "gpt-5.5", true)
		c.Status(http.StatusOK)
		_, _ = c.Writer.Write([]byte("event: response."))
		_, _ = c.Writer.Write([]byte("failed\n"))
		_, _ = c.Writer.Write([]byte(`data: {"type":"response.failed","response":{"error":{"code":"rate_limit_exceeded","message":"Too many pending requests"}}}`))
		_, _ = c.Writer.Write([]byte("\n\n"))
	})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, int64(1), OpsErrorLogQueueLength())
	job := <-opsErrorLogQueue
	require.Equal(t, http.StatusTooManyRequests, job.entry.StatusCode)
	require.Equal(t, "rate_limit_error", job.entry.ErrorType)
	require.Contains(t, job.entry.ErrorMessage, "Too many pending requests")
}

func TestOpsCaptureWriter_CapturesSplitDataOnlyTerminalMarkers(t *testing.T) {
	tests := []struct {
		name      string
		prefix    string
		suffix    string
		wantType  string
		wantCode  string
		wantError string
	}{
		{
			name:      "response failed with space",
			prefix:    `data: {"type":"response.`,
			suffix:    `failed","response":{"error":{"code":"server_is_overloaded","message":"busy"}}}`,
			wantType:  "overloaded_error",
			wantCode:  "server_is_overloaded",
			wantError: "busy",
		},
		{
			name:      "response failed without space",
			prefix:    `data:{"type":"response.`,
			suffix:    `failed","error":{"code":"rate_limit_exceeded","message":"slow down"}}`,
			wantType:  "rate_limit_error",
			wantCode:  "rate_limit_exceeded",
			wantError: "slow down",
		},
		{
			name:      "error with space",
			prefix:    `data: {"type":"er`,
			suffix:    `ror","error":{"type":"invalid_request_error","code":"invalid_request","message":"bad input"}}`,
			wantType:  "invalid_request_error",
			wantCode:  "invalid_request",
			wantError: "bad input",
		},
		{
			name:      "error without space",
			prefix:    `data:{"type":"er`,
			suffix:    `ror","error":{"type":"authentication_error","code":"authentication_failed","message":"sign in"}}`,
			wantType:  "authentication_error",
			wantCode:  "authentication_failed",
			wantError: "sign in",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := &opsCaptureWriterState{limit: opsCaptureWriterLimit}
			state.captureResponseChunk([]byte(tt.prefix), http.StatusOK)
			require.Empty(t, state.buf.Bytes(), "partial frame must remain in the bounded probe")
			state.captureResponseChunk([]byte(tt.suffix+"\n\n"), http.StatusOK)

			parsed := parseOpsErrorResponse(state.buf.Bytes())
			require.True(t, state.sseCapturing)
			require.True(t, parsed.StreamFailure)
			require.Equal(t, tt.wantType, parsed.ErrorType)
			require.Equal(t, tt.wantCode, parsed.Code)
			require.Equal(t, tt.wantError, parsed.Message)
			require.LessOrEqual(t, len(state.probe), opsTerminalSSEFrameProbeLimit)
		})
	}
}

func TestOpsErrorLoggerMiddleware_ExcelCurrentDiagnosticBoundary(t *testing.T) {
	for _, actualStatus := range []int{0, http.StatusOK} {
		for _, boundary := range []string{"current", "service_reset", "same_account", "other_account", "later_event", "native_account"} {
			t.Run(boundary+fmt.Sprint(actualStatus), func(t *testing.T) {
				setupOpsErrorLogTestQueue(t, 2)
				gin.SetMode(gin.TestMode)
				ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
				router := gin.New()
				router.Use(OpsErrorLoggerMiddleware(ops))
				router.POST("/v1/responses", func(c *gin.Context) {
					parentID := int64(41)
					account := &service.Account{ID: 42, ParentAccountID: &parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, UpstreamProtocol: service.UpstreamProtocolExcel, QuotaDimension: service.QuotaDimensionGlobal}
					setOpsSelectedAccount(c, account.ID, service.PlatformOpenAI)
					event := &service.OpsUpstreamErrorEvent{AccountID: account.ID, Platform: account.Platform, UpstreamStatusCode: actualStatus, Message: "EXCEL_DIAGNOSTIC_SENTINEL", Detail: "original diagnostic detail", Kind: "upstream_error"}
					c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{event})
					if boundary == "native_account" {
						account = &service.Account{ID: 42, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}
					}
					service.BindExcelFinalUpstreamDiagnostic(c, account, event)
					switch boundary {
					case "service_reset":
						service.ResetExcelRetryExhaustion(c)
					case "same_account":
						setOpsSelectedAccount(c, account.ID, service.PlatformOpenAI)
					case "other_account":
						setOpsSelectedAccount(c, 43, service.PlatformKiro)
					case "later_event":
						c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{event, {AccountID: account.ID, Message: "later failure"}})
					}
					c.Header("Content-Type", "text/event-stream")
					_, _ = c.Writer.WriteString("event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"type\":\"server_error\",\"status_code\":502,\"message\":\"public safe failure\"}}}\n\n")
				})
				w := httptest.NewRecorder()
				router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))
				require.Equal(t, 200, w.Code)
				require.Equal(t, int64(1), OpsErrorLogQueueLength())
				job := <-opsErrorLogQueue
				require.Equal(t, "public safe failure", job.entry.ErrorMessage)
				require.NotContains(t, job.entry.ErrorBody, "EXCEL_DIAGNOSTIC_SENTINEL")
				if boundary == "current" {
					require.Equal(t, "EXCEL_DIAGNOSTIC_SENTINEL", *job.entry.UpstreamErrorMessage)
					require.Equal(t, "original diagnostic detail", *job.entry.UpstreamErrorDetail)
					if actualStatus == 0 {
						require.Nil(t, job.entry.UpstreamStatusCode)
					} else {
						require.Equal(t, actualStatus, *job.entry.UpstreamStatusCode)
					}
				} else {
					require.Equal(t, "public safe failure", *job.entry.UpstreamErrorMessage)
					require.Equal(t, 502, *job.entry.UpstreamStatusCode)
				}
				wantEvents := 1
				if boundary == "later_event" {
					wantEvents++
				}
				require.NotNil(t, job.entry.UpstreamErrorsJSON)
				queuedEvents, parseErr := service.ParseOpsUpstreamErrors(*job.entry.UpstreamErrorsJSON)
				require.NoError(t, parseErr)
				require.Len(t, queuedEvents, wantEvents)
				if boundary == "other_account" {
					require.Equal(t, int64(43), *job.entry.AccountID)
				}
			})
		}
	}
}

func TestOpsErrorLoggerMiddleware_StreamFailureUsesTerminalErrorOverAttemptContext(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 2)
	gin.SetMode(gin.TestMode)

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.POST("/v1/responses", func(c *gin.Context) {
		service.SetOpsUpstreamError(c, http.StatusBadGateway, "Upstream transport error", "earlier attempt failed")
		c.Status(http.StatusOK)
		_, _ = c.Writer.WriteString("event: er")
		_, _ = c.Writer.WriteString("ror\n")
		_, _ = c.Writer.WriteString(`data: {"type":"error","error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"input exceeds the context window"}}`)
		_, _ = c.Writer.WriteString("\n\n")
	})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, int64(1), OpsErrorLogQueueLength())
	job := <-opsErrorLogQueue
	require.Equal(t, http.StatusBadRequest, job.entry.StatusCode)
	require.Equal(t, "invalid_request_error", job.entry.ErrorType)
	require.NotNil(t, job.entry.UpstreamStatusCode)
	require.Equal(t, http.StatusBadRequest, *job.entry.UpstreamStatusCode)
	require.NotNil(t, job.entry.UpstreamErrorMessage)
	require.Equal(t, "input exceeds the context window", *job.entry.UpstreamErrorMessage)
}

func TestOpsErrorLoggerMiddleware_PrefersContextRequestID(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 2)
	gin.SetMode(gin.TestMode)

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.POST("/v1/responses", func(c *gin.Context) {
		c.Header("X-Request-Id", "response-header-id")
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"type": "invalid_request_error", "message": "bad input"}})
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	request = request.WithContext(context.WithValue(request.Context(), ctxkey.RequestID, "context-request-id"))
	router.ServeHTTP(recorder, request)

	require.Equal(t, int64(1), OpsErrorLogQueueLength())
	job := <-opsErrorLogQueue
	require.Equal(t, "context-request-id", job.entry.RequestID)
}

func TestNormalizeOpsPersistentUserAgentBoundsAndPreservesUTF8(t *testing.T) {
	value := strings.Repeat("a", opsErrorLogMaxUserAgentBytes-1) + "你" + strings.Repeat("b", 32)
	got := normalizeOpsPersistentUserAgent("  " + value + "  ")
	require.LessOrEqual(t, len(got), opsErrorLogMaxUserAgentBytes)
	require.True(t, utf8.ValidString(got))
	require.NotContains(t, got, "b")
}

// 就地(in-band) SSE 错误挂在已固化的 HTTP 200 流上：wire 状态码为 200，
// 常规 status>=400 采集路径不会触发。logOpsStreamError 必须据 MarkOpsStreamError
// 补记一条错误日志，且用 IntendedStatus(429) 分级、StatusCode 仍记 wire 的 200。
func TestLogOpsStreamError_RecordsInBandConcurrencyLimit(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 4)

	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Set(opsModelKey, "test-model")

	service.MarkOpsStreamError(c, "rate_limit_error",
		"Concurrency limit exceeded for account, please retry later", http.StatusTooManyRequests)

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	logOpsStreamError(c, ops, http.StatusOK)

	require.Equal(t, int64(1), OpsErrorLogEnqueuedTotal())
	require.Equal(t, int64(1), OpsErrorLogQueueLength())

	job := <-opsErrorLogQueue
	require.NotNil(t, job.entry)
	require.Equal(t, "rate_limit_error", job.entry.ErrorType)
	require.Equal(t, "request", job.entry.ErrorPhase)
	require.True(t, job.entry.IsBusinessLimited)
	require.True(t, job.entry.Stream)
	require.Equal(t, http.StatusOK, job.entry.StatusCode) // wire 状态码保持 200
	require.Equal(t, "P1", job.entry.Severity)            // 用 IntendedStatus 429 分级
	require.Equal(t, "test-model", job.entry.Model)
	require.Equal(t, "Concurrency limit exceeded for account, please retry later", job.entry.ErrorMessage)
}

func TestLogOpsStreamError_UpstreamFailureCountsTowardsSLA(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 4)

	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Set(opsModelKey, "gpt-5.6-sol")

	service.MarkOpsStreamFailure(
		c,
		"upstream_error",
		service.OpenAIUpstreamHTTP2StreamErrorCode,
		"Upstream HTTP/2 stream failed",
		http.StatusBadGateway,
	)

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	logOpsStreamError(c, ops, http.StatusOK)

	job := <-opsErrorLogQueue
	require.NotNil(t, job.entry)
	require.Equal(t, http.StatusBadGateway, job.entry.StatusCode)
	require.Equal(t, "upstream_error", job.entry.ErrorType)
	require.Equal(t, "upstream", job.entry.ErrorPhase)
	require.Equal(t, "provider", job.entry.ErrorOwner)
	require.False(t, job.entry.IsBusinessLimited)
	require.Contains(t, job.entry.ErrorBody, service.OpenAIUpstreamHTTP2StreamErrorCode)
}

// 未标记流内错误时 logOpsStreamError 必须是 no-op（不误记正常的 200 流）。
func TestLogOpsStreamError_NoopWhenNotMarked(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 4)

	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	logOpsStreamError(c, ops, http.StatusOK)

	require.Equal(t, int64(0), OpsErrorLogEnqueuedTotal())
}

// 命中 skip_monitoring=true 透传规则时不落库，与其它采集分支一致。
func TestLogOpsStreamError_SkipWhenPassthroughSkipMonitoring(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 4)

	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	service.MarkOpsStreamError(c, "upstream_error", "Upstream request failed", http.StatusBadGateway)
	c.Set(service.OpsSkipPassthroughKey, true)

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	logOpsStreamError(c, ops, http.StatusOK)

	require.Equal(t, int64(0), OpsErrorLogEnqueuedTotal())
}

func TestShouldSkipFinalOpsFailureUsesOnlyFinalAttemptRule(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{
		{UpstreamStatusCode: http.StatusBadGateway, Message: "hidden intermediate", SkipMonitoring: true},
		{UpstreamStatusCode: http.StatusServiceUnavailable, Message: "visible final"},
	})
	require.False(t, shouldSkipFinalOpsFailure(c))

	c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{
		{UpstreamStatusCode: http.StatusBadGateway, Message: "visible intermediate"},
		nil,
		{UpstreamStatusCode: http.StatusServiceUnavailable, Message: "hidden final", SkipMonitoring: true},
	})
	require.True(t, shouldSkipFinalOpsFailure(c))
}

// MarkOpsStreamError 采用「首个标记生效」：后续的通用兜底帧不得覆盖根因错误。
func TestMarkOpsStreamError_FirstWins(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	service.MarkOpsStreamError(c, "rate_limit_error", "Concurrency limit exceeded for account", http.StatusTooManyRequests)
	service.MarkOpsStreamError(c, "upstream_error", "Upstream request failed", http.StatusBadGateway)

	se, ok := service.GetOpsStreamError(c)
	require.True(t, ok)
	require.Equal(t, "rate_limit_error", se.ErrType)
	require.Equal(t, "Concurrency limit exceeded for account", se.Message)
	require.Equal(t, http.StatusTooManyRequests, se.IntendedStatus)
}

func TestLogOpsStreamError_RecordsOneFailurePerWebSocketTurn(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 4)
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	service.SetOpenAIClientTransport(c, service.OpenAIClientTransportWS)

	service.BeginOpsStreamTurn(c, 1)
	service.MarkOpsStreamFailure(c, "rate_limit_error", "rate_limit_exceeded", "turn one failed", http.StatusTooManyRequests)
	service.MarkOpsStreamError(c, "upstream_error", "generic duplicate for turn one", http.StatusBadGateway)
	service.BeginOpsStreamTurn(c, 2)
	service.MarkOpsStreamFailure(c, "permission_error", "permission_denied", "turn two failed", http.StatusForbidden)

	streamErrors := service.GetOpsStreamErrors(c)
	require.Len(t, streamErrors, 2)
	require.Equal(t, 1, streamErrors[0].Turn)
	require.Equal(t, 2, streamErrors[1].Turn)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	logOpsStreamError(c, ops, http.StatusSwitchingProtocols)

	require.Equal(t, int64(2), OpsErrorLogQueueLength())
	first := <-opsErrorLogQueue
	second := <-opsErrorLogQueue
	require.Equal(t, "turn one failed", first.entry.ErrorMessage)
	require.Equal(t, http.StatusTooManyRequests, first.entry.StatusCode)
	require.Equal(t, "turn two failed", second.entry.ErrorMessage)
	require.Equal(t, http.StatusForbidden, second.entry.StatusCode)
}

func TestIsKnownOpsErrorType(t *testing.T) {
	known := []string{
		"invalid_request_error",
		"authentication_error",
		"rate_limit_error",
		"billing_error",
		"subscription_error",
		"upstream_error",
		"overloaded_error",
		"api_error",
		"not_found_error",
		"forbidden_error",
	}
	for _, k := range known {
		require.True(t, isKnownOpsErrorType(k), "expected known: %s", k)
	}

	unknown := []string{"<nil>", "null", "", "random_error", "some_new_type", "<nil>\u003e"}
	for _, u := range unknown {
		require.False(t, isKnownOpsErrorType(u), "expected unknown: %q", u)
	}
}

func TestNormalizeOpsErrorType(t *testing.T) {
	tests := []struct {
		name    string
		errType string
		code    string
		want    string
	}{
		// Known types pass through.
		{"known invalid_request_error", "invalid_request_error", "", "invalid_request_error"},
		{"known rate_limit_error", "rate_limit_error", "", "rate_limit_error"},
		{"known upstream_error", "upstream_error", "", "upstream_error"},

		// Unknown/garbage types are rejected and fall through to code-based or default.
		{"nil literal from upstream", "<nil>", "", "api_error"},
		{"null string", "null", "", "api_error"},
		{"random string", "something_weird", "", "api_error"},
		// Only the dedicated model-router logger preserves invalid_response in Ops logs.
		{"upstream invalid response", "invalid_response", "", "api_error"},
		{"upstream invalid response with code", "invalid_response", "invalid_response", "api_error"},

		// Unknown type but known code still maps correctly.
		{"nil with INSUFFICIENT_BALANCE code", "<nil>", "INSUFFICIENT_BALANCE", "billing_error"},
		{"nil with USAGE_LIMIT_EXCEEDED code", "<nil>", "USAGE_LIMIT_EXCEEDED", "subscription_error"},
		{"nil with API_KEY_QUOTA_EXHAUSTED code", "<nil>", "API_KEY_QUOTA_EXHAUSTED", "subscription_error"},

		// Empty type falls through to code-based mapping.
		{"empty type with balance code", "", "INSUFFICIENT_BALANCE", "billing_error"},
		{"empty type with subscription code", "", "SUBSCRIPTION_NOT_FOUND", "subscription_error"},
		{"empty type no code", "", "", "api_error"},

		// Known type overrides conflicting code-based mapping.
		{"known type overrides conflicting code", "rate_limit_error", "INSUFFICIENT_BALANCE", "rate_limit_error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizeOpsErrorType(tt.errType, tt.code)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestClassifyOpsNoAvailableAccountsExcludedFromSLA(t *testing.T) {
	const message = "No available accounts"
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	markOpsRoutingCapacityLimited(c)

	errType := normalizeOpsErrorType("api_error", "")
	phase, isBusinessLimited, errorOwner, errorSource := classifyOpsErrorLog(c, errType, message, "", "", http.StatusServiceUnavailable)

	require.Equal(t, "api_error", errType)
	require.Equal(t, "routing", phase)
	require.True(t, isBusinessLimited)
	require.Equal(t, "platform", errorOwner)
	require.Equal(t, "gateway", errorSource)
}

func TestClassifyOpsRoutingCapacityMarkerExcludesMaskedSelectionFailureFromSLA(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	markOpsRoutingCapacityLimited(c)

	phase, isBusinessLimited, errorOwner, errorSource := classifyOpsErrorLog(
		c,
		"api_error",
		"Service temporarily unavailable",
		"",
		"",
		http.StatusServiceUnavailable,
	)

	require.Equal(t, "routing", phase)
	require.True(t, isBusinessLimited)
	require.Equal(t, "platform", errorOwner)
	require.Equal(t, "gateway", errorSource)
}

func TestClassifyOpsLocalModelConfigurationRejection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)

	phase, isBusinessLimited, errorOwner, errorSource := classifyOpsErrorLog(
		c,
		"model_not_found",
		"Model \"gpt-missing\" is not supported by any configured account in this group",
		"",
		"",
		http.StatusNotFound,
	)

	require.Equal(t, "routing", phase)
	require.True(t, isBusinessLimited)
	require.Equal(t, "platform", errorOwner)
	require.Equal(t, "gateway", errorSource)
}

func TestClassifyOpsLocalModelConfigurationOverridesStaleUpstreamMarkers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
	c.Set(service.OpsUpstreamStatusCodeKey, http.StatusUnauthorized)
	c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{{
		Stage:              string(service.GatewayFailureStageAccountAuth),
		UpstreamStatusCode: http.StatusUnauthorized,
	}})

	phase, limited, owner, source := classifyOpsErrorLog(c, "model_not_found", "unsupported configured model", "", "", http.StatusNotFound)

	require.Equal(t, "routing", phase)
	require.True(t, limited)
	require.Equal(t, "platform", owner)
	require.Equal(t, "gateway", source)
}

func TestClassifyOpsLocalModelConfigurationRequiresMarkerAndReason(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(service.OpsClientBusinessLimitedReasonKey, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
	c.Set(service.OpsUpstreamStatusCodeKey, http.StatusBadGateway)

	phase, limited, owner, source := classifyOpsErrorLog(c, "upstream_error", "provider failed", "", "", http.StatusBadGateway)

	require.Equal(t, "upstream", phase)
	require.False(t, limited)
	require.Equal(t, "provider", owner)
	require.Equal(t, "upstream_http", source)
}

func TestOpsErrorLoggerMiddleware_LocalModelConfigurationFields(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 1)
	gin.SetMode(gin.TestMode)

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.POST("/v1/chat/completions", func(c *gin.Context) {
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
		c.Set(opsAccountIDKey, int64(99))
		c.Set(opsUpstreamModelKey, "stale-upstream-model")
		setActualUpstreamEndpoint(c, "/v1/chat/completions")
		c.Set(service.OpsUpstreamStatusCodeKey, http.StatusUnauthorized)
		c.Set(service.OpsUpstreamErrorMessageKey, "stale upstream error")
		c.Set(service.OpsUpstreamErrorDetailKey, "stale upstream detail")
		c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{{
			Stage:              string(service.GatewayFailureStageAccountAuth),
			UpstreamStatusCode: http.StatusUnauthorized,
			Message:            "stale auth failure",
		}})
		c.JSON(http.StatusNotFound, gin.H{
			"error": gin.H{
				"type":    "model_not_found",
				"message": "Model \"gpt-missing\" is not supported by any configured account in this group",
			},
		})
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusNotFound, w.Code)
	require.JSONEq(t, `{"error":{"type":"model_not_found","message":"Model \"gpt-missing\" is not supported by any configured account in this group"}}`, w.Body.String())
	job := <-opsErrorLogQueue
	require.Equal(t, http.StatusNotFound, job.entry.StatusCode)
	require.Equal(t, "routing", job.entry.ErrorPhase)
	require.True(t, job.entry.IsBusinessLimited)
	require.Equal(t, "platform", job.entry.ErrorOwner)
	require.Equal(t, "gateway", job.entry.ErrorSource)
	require.Nil(t, job.entry.AccountID)
	require.Nil(t, job.entry.UpstreamStatusCode)
	require.Nil(t, job.entry.UpstreamErrors)
	require.Nil(t, job.entry.UpstreamErrorMessage)
	require.Nil(t, job.entry.UpstreamErrorDetail)
	require.Empty(t, job.entry.UpstreamModel)
	require.Empty(t, job.entry.UpstreamEndpoint)
}

func TestClassifyOpsAuthClientErrorsExcludedFromSLA(t *testing.T) {
	tests := []struct {
		name        string
		errType     string
		message     string
		code        string
		status      int
		wantErrType string
	}{
		{
			name:        "standard invalid API key",
			errType:     "api_error",
			message:     "Invalid API key",
			code:        "INVALID_API_KEY",
			status:      http.StatusUnauthorized,
			wantErrType: "authentication_error",
		},
		{
			name:        "standard missing API key",
			errType:     "api_error",
			message:     "API key is required in Authorization header (Bearer scheme), x-api-key header, or x-goog-api-key header",
			code:        "API_KEY_REQUIRED",
			status:      http.StatusUnauthorized,
			wantErrType: "authentication_error",
		},
		{
			name:        "expired local API key",
			errType:     "api_error",
			message:     "API key 已过期",
			code:        "API_KEY_EXPIRED",
			status:      http.StatusForbidden,
			wantErrType: "api_error",
		},
		{
			name:        "disabled local API key",
			errType:     "api_error",
			message:     "API key is disabled",
			code:        "API_KEY_DISABLED",
			status:      http.StatusUnauthorized,
			wantErrType: "api_error",
		},
		{
			name:        "local API key user missing",
			errType:     "api_error",
			message:     "User associated with API key not found",
			code:        "USER_NOT_FOUND",
			status:      http.StatusUnauthorized,
			wantErrType: "api_error",
		},
		{
			name:        "inactive local API key user",
			errType:     "api_error",
			message:     "User account is not active",
			code:        "USER_INACTIVE",
			status:      http.StatusUnauthorized,
			wantErrType: "api_error",
		},
		{
			name:        "deleted local API key group",
			errType:     "api_error",
			message:     "API Key 所属分组已删除",
			code:        "GROUP_DELETED",
			status:      http.StatusForbidden,
			wantErrType: "api_error",
		},
		{
			name:        "disabled local API key group",
			errType:     "api_error",
			message:     "API Key 所属分组已停用",
			code:        "GROUP_DISABLED",
			status:      http.StatusForbidden,
			wantErrType: "api_error",
		},
		{
			name:        "google deleted API key group message without semantic code",
			errType:     "api_error",
			message:     "API Key 所属分组已删除",
			code:        "403",
			status:      http.StatusForbidden,
			wantErrType: "api_error",
		},
		{
			name:        "anthropic unassigned API key group",
			errType:     "permission_error",
			message:     "API Key is not assigned to any group and cannot be used. Please contact the administrator to assign it to a group.",
			code:        "",
			status:      http.StatusForbidden,
			wantErrType: "permission_error",
		},
		{
			name:        "google invalid API key",
			errType:     "api_error",
			message:     "Invalid API key",
			code:        "401",
			status:      http.StatusUnauthorized,
			wantErrType: "api_error",
		},
		{
			name:        "google missing API key",
			errType:     "api_error",
			message:     "API key is required",
			code:        "401",
			status:      http.StatusUnauthorized,
			wantErrType: "api_error",
		},
		{
			name:        "google disabled API key",
			errType:     "api_error",
			message:     "API key is disabled",
			code:        "401",
			status:      http.StatusUnauthorized,
			wantErrType: "api_error",
		},
		{
			name:        "google local API key user missing",
			errType:     "api_error",
			message:     "User associated with API key not found",
			code:        "401",
			status:      http.StatusUnauthorized,
			wantErrType: "api_error",
		},
		{
			name:        "google inactive local API key user",
			errType:     "api_error",
			message:     "User account is not active",
			code:        "401",
			status:      http.StatusUnauthorized,
			wantErrType: "api_error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)

			errType := normalizeOpsErrorType(tt.errType, tt.code)
			phase, isBusinessLimited, errorOwner, errorSource := classifyOpsErrorLog(c, errType, tt.message, tt.code, "", tt.status)

			require.Equal(t, tt.wantErrType, errType)
			require.Equal(t, "auth", phase)
			require.True(t, isBusinessLimited)
			require.Equal(t, "client", errorOwner)
			require.Equal(t, "client_request", errorSource)
		})
	}
}

func TestClassifyOpsLocalBusinessLimitErrorsExcludedFromSLA(t *testing.T) {
	tests := []struct {
		name        string
		errType     string
		message     string
		code        string
		status      int
		wantErrType string
		wantPhase   string
	}{
		{
			name:        "standard API key quota exhausted",
			errType:     "api_error",
			message:     "API key 额度已用完",
			code:        "API_KEY_QUOTA_EXHAUSTED",
			status:      http.StatusTooManyRequests,
			wantErrType: "subscription_error",
			wantPhase:   "request",
		},
		{
			name:        "standard query API key deprecated",
			errType:     "api_error",
			message:     "API key in query parameter is deprecated. Please use Authorization header instead.",
			code:        "api_key_in_query_deprecated",
			status:      http.StatusBadRequest,
			wantErrType: "api_error",
			wantPhase:   "request",
		},
		{
			name:        "google query API key deprecated",
			errType:     "api_error",
			message:     "Query parameter api_key is deprecated. Use Authorization header or key instead.",
			code:        "400",
			status:      http.StatusBadRequest,
			wantErrType: "api_error",
			wantPhase:   "request",
		},
		{
			name:        "google no active subscription",
			errType:     "api_error",
			message:     "No active subscription found for this group",
			code:        "403",
			status:      http.StatusForbidden,
			wantErrType: "api_error",
			wantPhase:   "request",
		},
		{
			name:        "gateway subscription invalid cache recheck",
			errType:     "billing_error",
			message:     "subscription is invalid or expired",
			code:        "billing_error",
			status:      http.StatusForbidden,
			wantErrType: "billing_error",
			wantPhase:   "request",
		},
		{
			name:        "google insufficient account balance",
			errType:     "api_error",
			message:     "Insufficient account balance",
			code:        "403",
			status:      http.StatusForbidden,
			wantErrType: "api_error",
			wantPhase:   "request",
		},
		{
			name:        "gateway billing cache insufficient balance",
			errType:     "billing_error",
			message:     "insufficient balance",
			code:        "",
			status:      http.StatusForbidden,
			wantErrType: "billing_error",
			wantPhase:   "request",
		},
		{
			name:        "gemini group platform mismatch",
			errType:     "api_error",
			message:     "API key group platform is not gemini",
			code:        "400",
			status:      http.StatusBadRequest,
			wantErrType: "api_error",
			wantPhase:   "request",
		},
		{
			name:        "gateway API key 5h rate limit",
			errType:     "api_error",
			message:     "api key 5小时限额已用完",
			code:        "rate_limit_exceeded",
			status:      http.StatusTooManyRequests,
			wantErrType: "api_error",
			wantPhase:   "request",
		},
		{
			name:        "gateway group RPM limit",
			errType:     "api_error",
			message:     "group requests-per-minute limit exceeded",
			code:        "rate_limit_exceeded",
			status:      http.StatusTooManyRequests,
			wantErrType: "api_error",
			wantPhase:   "request",
		},
		{
			name:        "google subscription daily limit",
			errType:     "api_error",
			message:     "daily usage limit exceeded",
			code:        "429",
			status:      http.StatusTooManyRequests,
			wantErrType: "api_error",
			wantPhase:   "request",
		},
		{
			name:        "user platform daily quota exhausted",
			errType:     "api_error",
			message:     "Daily usage quota exhausted for this platform.",
			code:        "rate_limit_exceeded",
			status:      http.StatusTooManyRequests,
			wantErrType: "api_error",
			wantPhase:   "request",
		},
		{
			name:        "local pending queue limit",
			errType:     "rate_limit_error",
			message:     "Too many pending requests, please retry later",
			code:        "",
			status:      http.StatusTooManyRequests,
			wantErrType: "rate_limit_error",
			wantPhase:   "request",
		},
		{
			name:        "local concurrency limit",
			errType:     "rate_limit_error",
			message:     "Concurrency limit exceeded for user, please retry later",
			code:        "",
			status:      http.StatusTooManyRequests,
			wantErrType: "rate_limit_error",
			wantPhase:   "request",
		},
		{
			name:        "group claude code only feature gate",
			errType:     "permission_error",
			message:     "This group is restricted to Claude Code clients (/v1/messages only)",
			code:        "",
			status:      http.StatusForbidden,
			wantErrType: "permission_error",
			wantPhase:   "request",
		},
		{
			name:        "group image generation feature gate",
			errType:     "permission_error",
			message:     "Image generation is not enabled for this group",
			code:        "",
			status:      http.StatusForbidden,
			wantErrType: "permission_error",
			wantPhase:   "request",
		},
		{
			name:        "group reasoning effort over limit deny",
			errType:     "permission_error",
			message:     `reasoning effort "high" exceeds this group's limit of "low"`,
			code:        "",
			status:      http.StatusForbidden,
			wantErrType: "permission_error",
			wantPhase:   "request",
		},
		{
			name:        "route token counting platform unsupported",
			errType:     "not_found_error",
			message:     "Token counting is not supported for this platform",
			code:        "",
			status:      http.StatusNotFound,
			wantErrType: "not_found_error",
			wantPhase:   "request",
		},
		{
			name:        "route images API platform unsupported",
			errType:     "not_found_error",
			message:     "Images API is not supported for this platform",
			code:        "",
			status:      http.StatusNotFound,
			wantErrType: "not_found_error",
			wantPhase:   "request",
		},
		{
			name:        "antigravity model whitelist feature gate",
			errType:     "permission_error",
			message:     "model claude-3-5-sonnet not in whitelist",
			code:        "",
			status:      http.StatusForbidden,
			wantErrType: "permission_error",
			wantPhase:   "request",
		},
		{
			name:        "google antigravity model whitelist feature gate",
			errType:     "api_error",
			message:     "model gemini-2.5-pro not in whitelist",
			code:        "403",
			status:      http.StatusForbidden,
			wantErrType: "api_error",
			wantPhase:   "request",
		},
		{
			name:        "claude beta policy block",
			errType:     "invalid_request_error",
			message:     "beta feature interleaved-thinking-2025-05-14 is not allowed",
			code:        "",
			status:      http.StatusBadRequest,
			wantErrType: "invalid_request_error",
			wantPhase:   "request",
		},
		{
			name:        "openai fast policy block",
			errType:     "permission_error",
			message:     "openai service_tier=priority is not allowed for model gpt-5.5",
			code:        "",
			status:      http.StatusForbidden,
			wantErrType: "permission_error",
			wantPhase:   "request",
		},
		{
			name:        "codex official client policy block",
			errType:     "forbidden_error",
			message:     "This account only allows Codex official clients",
			code:        "",
			status:      http.StatusForbidden,
			wantErrType: "forbidden_error",
			wantPhase:   "request",
		},
		{
			name:        "openai wsv1 unsupported feature gate",
			errType:     "invalid_request_error",
			message:     "OpenAI WSv1 is temporarily unsupported. Please enable responses_websockets_v2.",
			code:        "",
			status:      http.StatusBadRequest,
			wantErrType: "invalid_request_error",
			wantPhase:   "request",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)

			errType := normalizeOpsErrorType(tt.errType, tt.code)
			phase, isBusinessLimited, errorOwner, errorSource := classifyOpsErrorLog(c, errType, tt.message, tt.code, "", tt.status)

			require.Equal(t, tt.wantErrType, errType)
			require.Equal(t, tt.wantPhase, phase)
			require.True(t, isBusinessLimited)
			require.Equal(t, "client", errorOwner)
			require.Equal(t, "client_request", errorSource)
		})
	}
}

func TestClassifyOpsIPRestrictionAccessDeniedExcludedFromSLA(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonIPRestriction)

	errType := normalizeOpsErrorType("api_error", "ACCESS_DENIED")
	phase, isBusinessLimited, errorOwner, errorSource := classifyOpsErrorLog(c, errType, "Access denied", "ACCESS_DENIED", "", http.StatusForbidden)

	require.Equal(t, "api_error", errType)
	require.Equal(t, "auth", phase)
	require.True(t, isBusinessLimited)
	require.Equal(t, "client", errorOwner)
	require.Equal(t, "client_request", errorSource)
}

func TestClassifyOpsClientBusinessLimitedMarkerExcludesCustomPolicyDenialFromSLA(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalPolicyDenied)

	errType := normalizeOpsErrorType("invalid_request_error", "")
	phase, isBusinessLimited, errorOwner, errorSource := classifyOpsErrorLog(c, errType, "custom admin policy message", "", "", http.StatusBadRequest)

	require.Equal(t, "invalid_request_error", errType)
	require.Equal(t, "auth", phase)
	require.True(t, isBusinessLimited)
	require.Equal(t, "client", errorOwner)
	require.Equal(t, "client_request", errorSource)
}

func TestClassifyOpsRequestCanceledExcludedFromSLA(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	service.SetOpsUpstreamError(c, http.StatusInternalServerError, "upstream was still running", "")

	phase, isBusinessLimited, errorOwner, errorSource := classifyOpsErrorLog(c, "api_error", "context canceled", "", "", 499)

	require.Equal(t, "request", phase)
	require.True(t, isBusinessLimited)
	require.Equal(t, "client", errorOwner)
	require.Equal(t, "client_request", errorSource)
}

func TestClassifyOpsLocalImageInvalidRequestExcludedFromSLA(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	phase, isBusinessLimited, errorOwner, errorSource := classifyOpsErrorLog(c, "invalid_request_error", "Unsupported image parameter: background", "", "", http.StatusBadRequest)

	require.Equal(t, "request", phase)
	require.True(t, isBusinessLimited)
	require.Equal(t, "client", errorOwner)
	require.Equal(t, "client_request", errorSource)
}

func TestClassifyOpsOtherErrorsStillCountForSLA(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	errType := normalizeOpsErrorType("api_error", "INTERNAL_ERROR")
	phase, isBusinessLimited, errorOwner, errorSource := classifyOpsErrorLog(c, errType, "Failed to validate API key", "INTERNAL_ERROR", "", http.StatusInternalServerError)

	require.Equal(t, "api_error", errType)
	require.Equal(t, "internal", phase)
	require.False(t, isBusinessLimited)
	require.Equal(t, "platform", errorOwner)
	require.Equal(t, "gateway", errorSource)
}

func TestClassifyOpsUnsupportedModelExcludedFromSLA(t *testing.T) {
	tests := []string{
		"No available accounts: no available accounts supporting model: made-up-model",
		"No available accounts: no available OpenAI accounts supporting model: made-up-model",
		"No available Gemini accounts: no available Gemini accounts supporting model: made-up-model",
		"No available accounts: no available accounts supporting model: made-up-model (channel pricing restriction)",
	}

	for _, message := range tests {
		t.Run(message, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			markOpsRoutingCapacityLimited(c)

			errType := normalizeOpsErrorType("api_error", "")
			phase, isBusinessLimited, errorOwner, errorSource := classifyOpsErrorLog(c, errType, message, "", "", http.StatusServiceUnavailable)

			require.Equal(t, "api_error", errType)
			require.Equal(t, "routing", phase)
			require.True(t, isBusinessLimited)
			require.Equal(t, "platform", errorOwner)
			require.Equal(t, "gateway", errorSource)
		})
	}
}

func TestClassifyOpsUnmarkedNoAvailableTextStillCountsForSLA(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	phase, isBusinessLimited, errorOwner, errorSource := classifyOpsErrorLog(
		c,
		"api_error",
		"No available accounts",
		"",
		"",
		http.StatusServiceUnavailable,
	)

	require.Equal(t, "routing", phase)
	require.False(t, isBusinessLimited)
	require.Equal(t, "platform", errorOwner)
	require.Equal(t, "gateway", errorSource)
}

func TestClassifyOpsUpstreamAuthTextStillCountsForSLA(t *testing.T) {
	tests := []struct {
		name    string
		message string
		code    string
		status  int
	}{
		{
			name:    "invalid API key",
			message: "Invalid API key",
			code:    "401",
			status:  http.StatusUnauthorized,
		},
		{
			name:    "disabled API key",
			message: "API key is disabled",
			code:    "API_KEY_DISABLED",
			status:  http.StatusUnauthorized,
		},
		{
			name:    "gemini group platform mismatch",
			message: "API key group platform is not gemini",
			code:    "400",
			status:  http.StatusBadRequest,
		},
		{
			name:    "provider balance error",
			message: "Insufficient account balance",
			code:    "INSUFFICIENT_BALANCE",
			status:  http.StatusForbidden,
		},
		{
			name:    "provider subscription error",
			message: "No active subscription found for this group",
			code:    "SUBSCRIPTION_NOT_FOUND",
			status:  http.StatusForbidden,
		},
		{
			name:    "provider quota error",
			message: "api key 额度已用完",
			code:    "API_KEY_QUOTA_EXHAUSTED",
			status:  http.StatusTooManyRequests,
		},
		{
			name:    "provider deleted group shaped error",
			message: "API Key 所属分组已删除",
			code:    "GROUP_DELETED",
			status:  http.StatusForbidden,
		},
		{
			name:    "provider unassigned group shaped error",
			message: "API Key is not assigned to any group and cannot be used. Please contact the administrator to assign it to a group.",
			code:    "403",
			status:  http.StatusForbidden,
		},
		{
			name:    "provider local quota shaped error",
			message: "Daily usage quota exhausted for this platform.",
			code:    "rate_limit_exceeded",
			status:  http.StatusTooManyRequests,
		},
		{
			name:    "provider feature gate shaped error",
			message: "Image generation is not enabled for this group",
			code:    "403",
			status:  http.StatusForbidden,
		},
		{
			name:    "provider reasoning effort over limit shaped error",
			message: `reasoning effort "high" exceeds this group's limit of "low"`,
			code:    "403",
			status:  http.StatusForbidden,
		},
		{
			name:    "provider token counting unsupported shaped error",
			message: "Token counting is not supported for this platform",
			code:    "404",
			status:  http.StatusNotFound,
		},
		{
			name:    "provider image API unsupported shaped error",
			message: "Images API is not supported for this platform",
			code:    "404",
			status:  http.StatusNotFound,
		},
		{
			name:    "provider antigravity whitelist shaped error",
			message: "model claude-3-5-sonnet not in whitelist",
			code:    "403",
			status:  http.StatusForbidden,
		},
		{
			name:    "provider beta policy shaped error",
			message: "beta feature interleaved-thinking-2025-05-14 is not allowed",
			code:    "400",
			status:  http.StatusBadRequest,
		},
		{
			name:    "provider openai fast policy shaped error",
			message: "openai service_tier=priority is not allowed for model gpt-5.5",
			code:    "403",
			status:  http.StatusForbidden,
		},
		{
			name:    "provider codex client policy shaped error",
			message: "This account only allows Codex official clients",
			code:    "403",
			status:  http.StatusForbidden,
		},
		{
			name:    "provider wsv1 unsupported shaped error",
			message: "OpenAI WSv1 is temporarily unsupported. Please enable responses_websockets_v2.",
			code:    "400",
			status:  http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			service.SetOpsUpstreamError(c, tt.status, tt.message, "")

			phase, isBusinessLimited, errorOwner, errorSource := classifyOpsErrorLog(
				c,
				"api_error",
				tt.message,
				tt.code,
				"",
				tt.status,
			)

			require.Equal(t, "upstream", phase)
			require.False(t, isBusinessLimited)
			require.Equal(t, "provider", errorOwner)
			require.Equal(t, "upstream_http", errorSource)
		})
	}
}

func TestClassifyOpsUpstreamNoAvailableTextStillCountsForSLA(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	service.SetOpsUpstreamError(c, http.StatusServiceUnavailable, "No available accounts", "")

	phase, isBusinessLimited, errorOwner, errorSource := classifyOpsErrorLog(
		c,
		"api_error",
		"No available accounts",
		"",
		"",
		http.StatusServiceUnavailable,
	)

	require.Equal(t, "upstream", phase)
	require.False(t, isBusinessLimited)
	require.Equal(t, "provider", errorOwner)
	require.Equal(t, "upstream_http", errorSource)
}

func TestParseOpsErrorResponsePreservesNestedStringCode(t *testing.T) {
	parsed := parseOpsErrorResponse([]byte(`{"error":{"type":"permission_error","code":"GROUP_DELETED","message":"API Key 所属分组已删除"}}`))

	require.Equal(t, "permission_error", parsed.ErrorType)
	require.Equal(t, "GROUP_DELETED", parsed.Code)
	require.Equal(t, "API Key 所属分组已删除", parsed.Message)
}

func TestParseOpsErrorResponsePreservesStructuredTopLevelSemantics(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantType string
		wantCode string
		wantMsg  string
	}{
		{
			name:     "model not found",
			body:     `{"type":"model_not_found","code":404,"message":"model unavailable"}`,
			wantType: "model_not_found",
			wantCode: "404",
			wantMsg:  "model unavailable",
		},
		{
			name:     "string error",
			body:     `{"type":"service_unavailable","code":"temporarily_unavailable","error":"capacity exhausted"}`,
			wantType: "service_unavailable",
			wantCode: "temporarily_unavailable",
			wantMsg:  "capacity exhausted",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parsed := parseOpsErrorResponse([]byte(tt.body))
			require.Equal(t, tt.wantType, normalizeOpsErrorType(parsed.ErrorType, parsed.Code))
			require.Equal(t, tt.wantCode, parsed.Code)
			require.Equal(t, tt.wantMsg, parsed.Message)
		})
	}
}

func TestApplyOpsUpstreamFieldsUsesLastNonNilAttempt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	service.SetOpsUpstreamError(c, http.StatusUnauthorized, "stale context", "stale detail")
	c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{
		{UpstreamStatusCode: http.StatusTooManyRequests, Message: "first attempt", Detail: "first detail"},
		nil,
		{UpstreamStatusCode: http.StatusServiceUnavailable, Message: "final attempt", Detail: "final detail"},
		nil,
	})
	entry := &service.OpsInsertErrorLogInput{}

	applyOpsUpstreamFieldsFromContext(c, entry)

	require.NotNil(t, entry.UpstreamStatusCode)
	require.Equal(t, http.StatusServiceUnavailable, *entry.UpstreamStatusCode)
	require.NotNil(t, entry.UpstreamErrorMessage)
	require.Equal(t, "final attempt", *entry.UpstreamErrorMessage)
	require.NotNil(t, entry.UpstreamErrorDetail)
	require.Equal(t, "final detail", *entry.UpstreamErrorDetail)
	require.Len(t, entry.UpstreamErrors, 4)
}

func TestApplyOpsUpstreamFieldsPreservesExcelImageHTTPErrorDetail(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const message = "Your IP is not authorized to make this request."
	const code = "employee_api_key_requires_corporate_network"
	const requestID = "req-excel-image-corporate-network"
	const body = `{"error":{"type":"invalid_request_error","code":"employee_api_key_requires_corporate_network","message":"Your IP is not authorized to make this request.","param":"api_key"},"diagnostic":"[redacted]"}`
	for _, tc := range []struct{ name, detail string }{
		{name: "enabled", detail: body},
		{name: "disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			upstreamErr := &service.OpenAIImagesUpstreamError{
				StatusCode: http.StatusForbidden, ErrorType: "invalid_request_error", Code: code,
				Message: message, Param: "api_key", UpstreamRequestID: requestID,
				ResponseHeaders: http.Header{"X-Request-Id": {requestID}},
			}
			service.SetOpsUpstreamError(c, http.StatusForbidden, message, tc.detail)
			c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{{
				Platform: service.PlatformOpenAI, AccountID: 42, Kind: "http_error",
				UpstreamStatusCode: http.StatusForbidden, UpstreamRequestID: requestID,
				Message: message, Detail: tc.detail,
			}})

			require.True(t, (&OpenAIGatewayHandler{}).handleOpenAIImageClientFacingError(c, upstreamErr, false))
			require.Equal(t, http.StatusForbidden, c.Writer.Status())
			require.Equal(t, upstreamErr.Error(), c.GetString(service.OpsUpstreamErrorDetailKey))
			entry := &service.OpsInsertErrorLogInput{}
			applyOpsUpstreamFieldsFromContext(c, entry)

			require.NotNil(t, entry.UpstreamStatusCode)
			require.Equal(t, http.StatusForbidden, *entry.UpstreamStatusCode)
			require.NotNil(t, entry.UpstreamErrorMessage)
			require.Equal(t, message, *entry.UpstreamErrorMessage)
			if tc.detail == "" {
				require.Nil(t, entry.UpstreamErrorDetail)
			} else {
				require.NotNil(t, entry.UpstreamErrorDetail)
				require.JSONEq(t, body, *entry.UpstreamErrorDetail)
			}
			require.Len(t, entry.UpstreamErrors, 1)
			require.Equal(t, requestID, entry.UpstreamErrors[0].UpstreamRequestID)
			require.Equal(t, tc.detail, entry.UpstreamErrors[0].Detail)
		})
	}
}

func TestApplyOpsUpstreamFieldsFinalStatuslessAttemptClearsStaleContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	service.SetOpsUpstreamError(c, http.StatusBadGateway, "stale response", "stale body")
	c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{
		{UpstreamStatusCode: http.StatusBadGateway, Message: "first response"},
		{Kind: "request_error", Message: "final transport failure", Detail: "connection reset"},
	})
	entry := &service.OpsInsertErrorLogInput{}

	applyOpsUpstreamFieldsFromContext(c, entry)

	require.Nil(t, entry.UpstreamStatusCode)
	require.NotNil(t, entry.UpstreamErrorMessage)
	require.Equal(t, "final transport failure", *entry.UpstreamErrorMessage)
	require.NotNil(t, entry.UpstreamErrorDetail)
	require.Equal(t, "connection reset", *entry.UpstreamErrorDetail)
}

func TestOpsCaptureWriter_ProtocolLevelTerminalFrameDetection(t *testing.T) {
	state := &opsCaptureWriterState{limit: opsCaptureWriterLimit}
	chunks := []string{
		"event : response.failed\r\n",
		"data: { \"response\" : { \"error\" : { \"message\" : \"busy\", \"code\" : \"service_unavailable\" } },",
		" \"type\" : \"response.failed\" }\r\n\r\n",
	}
	for _, chunk := range chunks {
		state.captureResponseChunk([]byte(chunk), http.StatusOK)
	}

	parsed := parseOpsErrorResponse(state.buf.Bytes())
	require.True(t, state.sseCapturing)
	require.True(t, parsed.StreamFailure)
	require.Equal(t, "service_unavailable_error", parsed.ErrorType)
	require.Equal(t, "service_unavailable", parsed.Code)
	require.Equal(t, "busy", parsed.Message)
	require.Equal(t, http.StatusServiceUnavailable, inferStreamFailureStatus(nil, parsed))
}

func TestParseOpsSSEFailure_TopLevelErrorsAndUnknownStatus(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantType   string
		wantStatus int
	}{
		{
			name:       "top-level permission",
			body:       "event: error\ndata: {\"message\":\"denied\",\"code\":\"permission_denied\",\"type\":\"error\"}\n\n",
			wantType:   "permission_error",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "top-level unavailable",
			body:       "data: {\"message\":\"busy\",\"type\":\"error\",\"code\":\"service_unavailable\"}\n\n",
			wantType:   "service_unavailable_error",
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:       "unknown terminal",
			body:       "event: response.failed\ndata: {\"type\":\"response.failed\",\"error\":{\"code\":\"new_provider_code\",\"message\":\"failed\"}}\n\n",
			wantType:   "upstream_error",
			wantStatus: http.StatusBadGateway,
		},
		{
			name:       "explicit terminal status",
			body:       "event: error\ndata: {\"type\":\"error\",\"status_code\":429,\"code\":\"new_rate_code\",\"message\":\"slow down\"}\n\n",
			wantType:   "api_error",
			wantStatus: http.StatusTooManyRequests,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parsed := parseOpsErrorResponse([]byte(tt.body))
			require.True(t, parsed.StreamFailure)
			require.Equal(t, tt.wantType, parsed.ErrorType)
			gin.SetMode(gin.TestMode)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			service.SetOpsUpstreamError(c, http.StatusUnauthorized, "old attempt", "")
			require.Equal(t, tt.wantStatus, inferStreamFailureStatus(c, parsed), "terminal status must not inherit an earlier attempt")
		})
	}
}

func TestOpsCaptureWriter_OversizedNonTerminalFrameRemainsBounded(t *testing.T) {
	state := &opsCaptureWriterState{limit: opsCaptureWriterLimit}
	state.captureResponseChunk([]byte("data: "+strings.Repeat("x", opsTerminalSSEFrameProbeLimit*2)+"\n\n"), http.StatusOK)
	require.Empty(t, state.buf.Bytes())
	require.LessOrEqual(t, cap(state.probe), opsTerminalSSEFrameProbeLimit)

	state.captureResponseChunk([]byte("event: error\ndata: {\"type\":\"error\",\"code\":\"permission_denied\",\"message\":\"denied\"}\n\n"), http.StatusOK)
	require.True(t, state.sseCapturing)
	require.NotEmpty(t, state.buf.Bytes())
}

func TestOpsCaptureWriter_TerminalMetadataSurvivesBodyCaptureTruncation(t *testing.T) {
	state := &opsCaptureWriterState{limit: opsCaptureWriterLimit}
	frame := "event: response.failed\ndata: {\"padding\":\"" + strings.Repeat("x", opsCaptureWriterLimit) + "\",\"type\":\"response.failed\",\"error\":{\"code\":\"service_unavailable\",\"message\":\"busy\"}}\n\n"
	state.captureResponseChunk([]byte(frame), http.StatusOK)
	state.finalizeResponseCapture()

	require.Len(t, state.buf.Bytes(), opsCaptureWriterLimit)
	require.True(t, parseOpsErrorResponse(state.buf.Bytes()).StreamFailure, "the bounded parser must fail closed from the terminal event line")
	require.True(t, state.terminalFound)
	require.Equal(t, "service_unavailable_error", state.terminalError.ErrorType)
	require.Equal(t, "busy", state.terminalError.Message)
}

func TestOpsErrorLoggerMiddleware_LargeTerminalFrameUsesEventFallback(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 2)
	gin.SetMode(gin.TestMode)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.POST("/v1/responses", func(c *gin.Context) {
		c.Status(http.StatusOK)
		_, _ = c.Writer.WriteString("event: response.failed\n")
		_, _ = c.Writer.WriteString("data: {\"authorization\":\"Bearer must-not-persist\",\"padding\":\"" + strings.Repeat("x", opsTerminalSSEFrameProbeLimit*2) + "\"}")
	})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, int64(1), OpsErrorLogQueueLength())
	job := <-opsErrorLogQueue
	require.Equal(t, http.StatusBadGateway, job.entry.StatusCode)
	require.Equal(t, "upstream_error", job.entry.ErrorType)
	require.Equal(t, "upstream stream failed", job.entry.ErrorMessage)
	require.NotContains(t, job.entry.ErrorMessage, "must-not-persist")
	require.NotContains(t, job.entry.ErrorBody, "must-not-persist")
	require.Contains(t, job.entry.ErrorBody, `"payload_truncated":true`)
}

func TestOpsErrorLoggerMiddleware_DetectsTerminalDataAtEOFWithoutBlankLine(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 2)
	gin.SetMode(gin.TestMode)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.POST("/v1/responses", func(c *gin.Context) {
		c.Status(http.StatusOK)
		_, _ = c.Writer.WriteString(`data: {"message":"denied","code":"permission_denied","type":"error"}`)
	})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, int64(1), OpsErrorLogQueueLength())
	job := <-opsErrorLogQueue
	require.Equal(t, http.StatusForbidden, job.entry.StatusCode)
	require.Equal(t, "permission_error", job.entry.ErrorType)
	require.Equal(t, "denied", job.entry.ErrorMessage)
}

func TestOpsCaptureWriter_DetectsCROnlySSEFrame(t *testing.T) {
	state := &opsCaptureWriterState{limit: opsCaptureWriterLimit}
	state.captureResponseChunk([]byte("data: {\"type\":\"error\",\"code\":\"service_unavailable\",\"message\":\"busy\"}\r\r"), http.StatusOK)

	require.True(t, state.sseCapturing)
	parsed := parseOpsErrorResponse(state.buf.Bytes())
	require.True(t, parsed.StreamFailure)
	require.Equal(t, "service_unavailable_error", parsed.ErrorType)
}

func TestSanitizeOpsSSEDataForPersistence_RedactsJSONFields(t *testing.T) {
	body := []byte("event: error\ndata: {\"type\":\"error\",\"authorization\":\"Bearer secret\",\ndata: \"nested\":{\"api_key\":\"sk-secret\"}}\n\n")
	sanitized := sanitizeOpsSSEDataForPersistence(body)
	require.NotContains(t, sanitized, "Bearer secret")
	require.NotContains(t, sanitized, "sk-secret")
	require.Contains(t, sanitized, `"authorization":"[REDACTED]"`)
	require.Contains(t, sanitized, `"api_key":"[REDACTED]"`)
}

func TestSanitizeOpsSSEDataForPersistence_DropsTruncatedJSONFragment(t *testing.T) {
	body := []byte("event: error\ndata: {\"type\":\"error\",\"authorization\":\"Bearer leaked")
	sanitized := sanitizeOpsSSEDataForPersistence(body)
	require.NotContains(t, sanitized, "Bearer leaked")
	require.Contains(t, sanitized, `data: {"payload_truncated":true}`)
}

func BenchmarkOpsCaptureWriterSuccessfulSSEFrames(b *testing.B) {
	frame := []byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n")
	state := &opsCaptureWriterState{limit: opsCaptureWriterLimit}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		state.captureResponseChunk(frame, http.StatusOK)
	}
	if state.buf.Len() != 0 {
		b.Fatal("successful frames must not be captured")
	}
}

func TestParseOpsErrorResponse_OpenAIReasonMetadata(t *testing.T) {
	body := []byte(`{"error":{"type":"api_error","message":"分组 A 无可用账号","reason":"no_available_accounts","metadata":{"group_id":123}}}`)

	parsed := parseOpsErrorResponse(body)

	require.Equal(t, "api_error", parsed.ErrorType)
	require.Equal(t, "分组 A 无可用账号", parsed.Message)
	require.Equal(t, "no_available_accounts", parsed.Reason)
	require.NotNil(t, parsed.Metadata)
	require.EqualValues(t, 123, parsed.Metadata["group_id"])
}

func TestParseOpsErrorResponse_TopLevelStructuredErrorMetadata(t *testing.T) {
	body := []byte(`{"code":"SUBSCRIPTION_NOT_FOUND","message":"未找到有效订阅","reason":"SUBSCRIPTION_NOT_FOUND","metadata":{"api_key_id":"17","user_id":"23","group_id":"42"}}`)

	parsed := parseOpsErrorResponse(body)

	require.Equal(t, "api_error", parsed.ErrorType)
	require.Equal(t, "未找到有效订阅", parsed.Message)
	require.Equal(t, "SUBSCRIPTION_NOT_FOUND", parsed.Code)
	require.Equal(t, "SUBSCRIPTION_NOT_FOUND", parsed.Reason)
	require.Equal(t, "17", parsed.Metadata["api_key_id"])
	require.Equal(t, "23", parsed.Metadata["user_id"])
	require.Equal(t, "42", parsed.Metadata["group_id"])
}

func TestClassifyOpsPhase_NoAvailableAccountsReasonChineseMessage(t *testing.T) {
	require.Equal(t, "routing", classifyOpsPhase("api_error", "分组 A 无可用账号", "", "no_available_accounts"))
}

func TestClassifyOpsPhase_InvalidAPIKeyKeepsAuthSemantics(t *testing.T) {
	phase := classifyOpsPhase(normalizeOpsErrorType("", "INVALID_API_KEY"), "Invalid API key", "INVALID_API_KEY", "")

	require.Equal(t, "auth", phase)
	require.Equal(t, "client", classifyOpsErrorOwner(phase, "Invalid API key"))
	require.Equal(t, "client_request", classifyOpsErrorSource(phase, "Invalid API key"))
}

func TestClassifyOpsIsBusinessLimited(t *testing.T) {
	require.True(t, classifyOpsIsBusinessLimited("api_error", "internal", "API_KEY_QUOTA_EXHAUSTED", "", 429, "quota exhausted"))
	require.True(t, classifyOpsIsBusinessLimited("subscription_error", "request", "USAGE_LIMIT_EXCEEDED", "", 429, "usage limit exceeded"))
	require.True(t, classifyOpsIsBusinessLimited("authentication_error", "auth", "INVALID_API_KEY", "", 401, "invalid api key"))
	require.True(t, classifyOpsIsBusinessLimited("authentication_error", "auth", "API_KEY_REQUIRED", "", 401, "api key required"))
	require.True(t, classifyOpsIsBusinessLimited("api_error", "request", "", "SUBSCRIPTION_NOT_FOUND", 403, "未找到有效订阅"))
	require.True(t, classifyOpsIsBusinessLimited("subscription_error", "request", "SUBSCRIPTION_EXPIRED", "", 403, "订阅已过期"))
	require.False(t, classifyOpsIsBusinessLimited("api_error", "request", "", "", 429, "分组「Pro」今日用量已达上限"))
	require.False(t, classifyOpsIsBusinessLimited("api_error", "routing", "", "", 503, "No available accounts"))
	require.False(t, classifyOpsIsBusinessLimited("rate_limit_error", "upstream", "", "", 429, "upstream rate limit"))
}

func TestShouldSkipOpsErrorLog_IgnoresNoAvailableAccountsWhenEnabled(t *testing.T) {
	repo := &opsIgnoreSettingRepoStub{value: `{"ignore_no_available_accounts":true}`}
	ops := service.NewOpsService(nil, repo, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	require.True(t, shouldSkipOpsErrorLog(nil, ops, "No available accounts", "", "/v1/chat/completions"))
	require.True(t, shouldSkipOpsErrorLog(nil, ops, "", `{"error":"No available accounts"}`, "/v1/chat/completions"))
	require.True(t, shouldSkipOpsErrorLog(nil, ops, "分组 default 无可用账号", `{"error":{"message":"分组 default 无可用账号","reason":"no_available_accounts"}}`, "/v1/responses"))
}

func TestShouldSkipOpsErrorLog_IgnoresInvalidAPIKeyWhenEnabled(t *testing.T) {
	repo := &opsIgnoreSettingRepoStub{value: `{"ignore_invalid_api_key_errors":true}`}
	ops := service.NewOpsService(nil, repo, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	require.True(t, shouldSkipOpsErrorLog(nil, ops, "", `{"code":"INVALID_API_KEY","message":"invalid api key"}`, "/v1/chat/completions"))
	require.True(t, shouldSkipOpsErrorLog(nil, ops, "", `{"code":"api_key_required","message":"api key required"}`, "/v1/chat/completions"))
	require.True(t, shouldSkipOpsErrorLog(nil, ops, "Recovered upstream error 401: INVALID_API_KEY", "", "/v1/chat/completions"))
	require.True(t, shouldSkipOpsErrorLog(nil, ops, "Recovered upstream error 401: API key required", "", "/v1/chat/completions"))
}

func TestUsageLimitExceededNestedErrorCodeExcludedFromSLA(t *testing.T) {
	body := []byte(`{"error":{"code":"USAGE_LIMIT_EXCEEDED","message":"error: code=429 reason=\"DAILY_LIMIT_EXCEEDED\" message=\"daily usage limit exceeded\" metadata=map[]"}}`)

	parsed := parseOpsErrorResponse(body)
	normalizedType := normalizeOpsErrorType(parsed.ErrorType, parsed.Code)
	phase := classifyOpsPhase(normalizedType, parsed.Message, parsed.Code, parsed.Reason)

	require.Equal(t, "DAILY_LIMIT_EXCEEDED", parsed.Reason)
	require.True(t, classifyOpsIsBusinessLimited(normalizedType, phase, parsed.Code, parsed.Reason, 429, parsed.Message))
}

func TestUsageLimitExceededNestedErrorTypeExcludedFromSLA(t *testing.T) {
	body := []byte(`{"error":{"type":"USAGE_LIMIT_EXCEEDED","reason":"DAILY_LIMIT_EXCEEDED","message":"daily usage limit exceeded"}}`)

	parsed := parseOpsErrorResponse(body)
	normalizedType := normalizeOpsErrorType(parsed.ErrorType, parsed.Code)
	phase := classifyOpsPhase(normalizedType, parsed.Message, parsed.Code, parsed.Reason)

	require.True(t, classifyOpsIsBusinessLimited(normalizedType, phase, parsed.Code, parsed.Reason, 429, parsed.Message))
}

func TestSetOpsEndpointContext_SetsContextKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	setOpsEndpointContext(c, "claude-3-5-sonnet-20241022", int16(2)) // stream

	v, ok := c.Get(opsUpstreamModelKey)
	require.True(t, ok)
	vStr, ok := v.(string)
	require.True(t, ok)
	require.Equal(t, "claude-3-5-sonnet-20241022", vStr)

	rt, ok := c.Get(opsRequestTypeKey)
	require.True(t, ok)
	rtVal, ok := rt.(int16)
	require.True(t, ok)
	require.Equal(t, int16(2), rtVal)
}

func TestSetOpsEndpointContext_EmptyModelNotStored(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	setOpsEndpointContext(c, "", int16(1))

	_, ok := c.Get(opsUpstreamModelKey)
	require.False(t, ok, "empty upstream model should not be stored")

	rt, ok := c.Get(opsRequestTypeKey)
	require.True(t, ok)
	rtVal, ok := rt.(int16)
	require.True(t, ok)
	require.Equal(t, int16(1), rtVal)
}

func TestSetOpsEndpointContext_NilContext(t *testing.T) {
	require.NotPanics(t, func() {
		setOpsEndpointContext(nil, "model", int16(1))
	})
}

func TestGetOpsAPIKeyFallsBackToOpsFallbackKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	// 主 key 缺席（鉴权早退场景）：返回 nil。
	require.Nil(t, getOpsAPIKey(c))

	// 写入 ops 专用 fallback key 后应能取到，且带齐 user/group。
	groupID := int64(55)
	apiKey := &service.APIKey{
		ID:      100,
		GroupID: &groupID,
		User:    &service.User{ID: 7},
		Group:   &service.Group{ID: groupID, Platform: service.PlatformAnthropic},
	}
	c.Set(string(middleware2.ContextKeyOpsFallbackAPIKey), apiKey)

	got := getOpsAPIKey(c)
	require.NotNil(t, got)
	require.Equal(t, int64(100), got.ID)
	require.NotNil(t, got.User)
	require.Equal(t, int64(7), got.User.ID)
	require.NotNil(t, got.Group)
	require.Equal(t, service.PlatformAnthropic, got.Group.Platform)
}

func TestGetOpsAPIKeyPrefersPrimaryContextKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	primary := &service.APIKey{ID: 1}
	fallback := &service.APIKey{ID: 2}
	c.Set(string(middleware2.ContextKeyAPIKey), primary)
	c.Set(string(middleware2.ContextKeyOpsFallbackAPIKey), fallback)

	got := getOpsAPIKey(c)
	require.NotNil(t, got)
	require.Equal(t, int64(1), got.ID, "已鉴权请求应优先使用正式 api key")
}

// 分组模型白名单入口拒绝：业务限流原因复用 local_model_configuration，但
// 携带 ingress 拒绝原因 model_not_allowed，阶段应保持自然分类（request /
// client），不落到 routing。
func TestClassifyOpsIngressModelNotAllowedKeepsRequestPhase(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
	middleware2.MarkIngressRejected(c, middleware2.IngressRejectModelNotAllowed)

	phase, isBusinessLimited, errorOwner, errorSource := classifyOpsErrorLog(
		c,
		"not_found_error",
		`Model "gpt-4.1" is not available for this group`,
		"model_not_found",
		"",
		http.StatusNotFound,
	)

	require.Equal(t, "request", phase)
	require.True(t, isBusinessLimited)
	require.Equal(t, "client", errorOwner)
	require.Equal(t, "client_request", errorSource)
}

// 调度阶段的账号模型映射拒绝（无 ingress 标记）仍归类为 routing。
func TestClassifyOpsLocalModelConfigurationWithoutIngressMarkStaysRouting(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)

	phase, isBusinessLimited, errorOwner, _ := classifyOpsErrorLog(
		c,
		"model_not_found",
		"Model \"gpt-missing\" is not supported by any configured account in this group",
		"",
		"",
		http.StatusNotFound,
	)

	require.Equal(t, "routing", phase)
	require.True(t, isBusinessLimited)
	require.Equal(t, "platform", errorOwner)
}

// 带内错误也可能出现在非流式 2xx 响应体里（如 Gemini generateContent 的 finishReason）：
// NonStream 标记落库 stream=false，未标记的沿用流式。
func TestLogOpsStreamError_NonStreamInBandContentPolicy(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 4)

	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-3.7-flash:generateContent", nil)
	setOpsRequestContext(c, "gemini-3.7-flash", false)

	service.MarkOpsStreamErrorValue(c, service.OpsStreamError{
		ErrType:        "invalid_request_error",
		Code:           "PROHIBITED_CONTENT",
		Message:        "Gemini content policy stop (finishReason=PROHIBITED_CONTENT): Response stopped due to prohibited content.",
		IntendedStatus: http.StatusBadRequest,
		RequestScoped:  true,
		NonStream:      true,
	})

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	logOpsStreamError(c, ops, http.StatusOK)

	job := <-opsErrorLogQueue
	require.NotNil(t, job.entry)
	require.False(t, job.entry.Stream)
	require.Equal(t, "invalid_request_error", job.entry.ErrorType)
	require.Equal(t, "request", job.entry.ErrorPhase)
	require.Equal(t, "client", job.entry.ErrorOwner)
	require.True(t, job.entry.IsBusinessLimited)
	require.Equal(t, http.StatusBadRequest, job.entry.StatusCode, "请求级带内结果按 IntendedStatus 落库，才能进入错误列表")
	require.Equal(t, "P3", job.entry.Severity)
	require.Equal(t, "gemini-3.7-flash", job.entry.Model)
	require.Contains(t, job.entry.ErrorBody, "PROHIBITED_CONTENT")
}

// 请求级带内结果（RequestScoped）：此前尝试残留的上游错误上下文不参与分类、不做上游归因，
// 按业务限制计；透传规则的 skip_monitoring 残留也不影响它落库。
func TestLogOpsStreamError_RequestScopedIgnoresResidualUpstreamContext(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 4)

	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-3.7-flash:streamGenerateContent", nil)
	setOpsRequestContext(c, "gemini-3.7-flash", true)
	c.Set(service.OpsUpstreamStatusCodeKey, http.StatusTooManyRequests)
	c.Set(service.OpsUpstreamErrorMessageKey, "earlier attempt was rate limited")
	c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{{
		UpstreamStatusCode: http.StatusTooManyRequests,
		Message:            "earlier attempt was rate limited",
		SkipMonitoring:     true,
	}})

	service.MarkOpsStreamErrorValue(c, service.OpsStreamError{
		ErrType:        "invalid_request_error",
		Code:           "PROHIBITED_CONTENT",
		Message:        "Gemini content policy stop (finishReason=PROHIBITED_CONTENT): Response stopped due to prohibited content.",
		IntendedStatus: http.StatusBadRequest,
		RequestScoped:  true,
	})

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	logOpsStreamError(c, ops, http.StatusOK)

	require.Equal(t, int64(1), OpsErrorLogQueueLength())
	job := <-opsErrorLogQueue
	require.NotNil(t, job.entry)
	require.Equal(t, "invalid_request_error", job.entry.ErrorType)
	require.Equal(t, "request", job.entry.ErrorPhase)
	require.Equal(t, "client", job.entry.ErrorOwner)
	require.Equal(t, "client_request", job.entry.ErrorSource)
	require.True(t, job.entry.IsBusinessLimited)
	require.True(t, job.entry.Stream)
	require.Equal(t, http.StatusBadRequest, job.entry.StatusCode)
	require.Nil(t, job.entry.UpstreamStatusCode, "残留的 429 不得贴到内容策略行上")
	require.Nil(t, job.entry.UpstreamErrorMessage)
	require.Nil(t, job.entry.UpstreamErrorsJSON)
	require.Contains(t, job.entry.ErrorBody, "PROHIBITED_CONTENT")
}

// 请求级带内结果与此前尝试的上游错误并存时，中间件既落带内错误行，也保留恢复行的 provider 遥测。
func TestOpsErrorLoggerMiddleware_RequestScopedInBandErrorKeepsRecoveredTelemetry(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 4)
	gin.SetMode(gin.TestMode)

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.POST("/v1beta/models/gemini-3.7-flash:generateContent", func(c *gin.Context) {
		setOpsRequestContext(c, "gemini-3.7-flash", false)
		c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{{
			UpstreamStatusCode: http.StatusTooManyRequests,
			Message:            "earlier attempt was rate limited",
		}})
		service.MarkOpsStreamErrorValue(c, service.OpsStreamError{
			ErrType:        "invalid_request_error",
			Code:           "SAFETY",
			Message:        "Gemini content policy stop (finishReason=SAFETY): Response stopped due to safety reasons.",
			IntendedStatus: http.StatusBadRequest,
			RequestScoped:  true,
			NonStream:      true,
		})
		c.JSON(http.StatusOK, gin.H{"candidates": []any{}})
	})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-3.7-flash:generateContent", nil))
	require.Equal(t, http.StatusOK, recorder.Code)

	require.Equal(t, int64(2), OpsErrorLogQueueLength())
	inBand := <-opsErrorLogQueue
	require.Equal(t, "invalid_request_error", inBand.entry.ErrorType)
	require.Equal(t, "request", inBand.entry.ErrorPhase)
	require.Equal(t, "client", inBand.entry.ErrorOwner)
	require.True(t, inBand.entry.IsBusinessLimited)
	require.False(t, inBand.entry.Stream)
	require.Equal(t, http.StatusBadRequest, inBand.entry.StatusCode)
	require.Nil(t, inBand.entry.UpstreamStatusCode)
	require.Nil(t, inBand.entry.UpstreamErrorsJSON)

	recovered := <-opsErrorLogQueue
	require.Equal(t, "upstream", recovered.entry.ErrorPhase)
	require.Equal(t, "provider", recovered.entry.ErrorOwner)
	require.Equal(t, http.StatusOK, recovered.entry.StatusCode)
	require.Equal(t, "Recovered upstream error 429: earlier attempt was rate limited", recovered.entry.ErrorMessage)
}

// 非请求级带内失败（如上游错误信封）仍与既有语义一致：上游上下文参与分类并做归因，只落一行。
func TestOpsErrorLoggerMiddleware_UpstreamInBandFailureStillSingleRow(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 4)
	gin.SetMode(gin.TestMode)

	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.POST("/v1beta/models/gemini-3.7-flash:streamGenerateContent", func(c *gin.Context) {
		setOpsRequestContext(c, "gemini-3.7-flash", true)
		service.SetOpsUpstreamError(c, http.StatusTooManyRequests, "quota", "")
		c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{{
			UpstreamStatusCode: http.StatusTooManyRequests,
			Message:            "quota",
			Kind:               "stream_failed",
		}})
		service.MarkOpsStreamFailure(c, "rate_limit_error", "RESOURCE_EXHAUSTED", "quota", http.StatusTooManyRequests)
		c.Data(http.StatusOK, "text/event-stream", []byte("data: {\"error\":{\"code\":429}}\n\n"))
	})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-3.7-flash:streamGenerateContent", nil))

	require.Equal(t, int64(1), OpsErrorLogQueueLength())
	job := <-opsErrorLogQueue
	require.Equal(t, "rate_limit_error", job.entry.ErrorType)
	require.Equal(t, "upstream", job.entry.ErrorPhase)
	require.Equal(t, "provider", job.entry.ErrorOwner)
	require.Equal(t, http.StatusTooManyRequests, job.entry.StatusCode)
	require.True(t, job.entry.Stream)
	require.NotNil(t, job.entry.UpstreamStatusCode)
	require.Equal(t, http.StatusTooManyRequests, *job.entry.UpstreamStatusCode)
}

// Gemini 带内信号登记使用的错误类型必须都在 ops 白名单里，否则会被归一化成 api_error。
func TestNormalizeOpsErrorType_KeepsGeminiInBandSignalTypes(t *testing.T) {
	for _, errType := range []string{
		"invalid_request_error", "authentication_error", "permission_error",
		"not_found_error", "rate_limit_error", "upstream_error",
	} {
		require.Equal(t, errType, normalizeOpsErrorType(errType, "PROHIBITED_CONTENT"), errType)
	}
}

type opsAdvancedSettingsRepoStub struct {
	service.SettingRepository
	advanced string
}

func (r *opsAdvancedSettingsRepoStub) GetValue(context.Context, string) (string, error) {
	return "", service.ErrSettingNotFound
}

func (r *opsAdvancedSettingsRepoStub) GetMultiple(context.Context, []string) (map[string]string, error) {
	return map[string]string{service.SettingKeyOpsAdvancedSettings: r.advanced}, nil
}

func (r *opsAdvancedSettingsRepoStub) Set(context.Context, string, string) error {
	return nil
}

// serveClientClosedRequest 以已取消的请求 context 走 failoverClientGone，复现网关标记 499 的收尾路径。
func serveClientClosedRequest(t *testing.T, ops *service.OpsService, prepare func(c *gin.Context)) {
	t.Helper()
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(ops))
	router.POST("/v1/messages", func(c *gin.Context) {
		if prepare != nil {
			prepare(c)
		}
		failoverClientGone(c)
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx))
	require.Equal(t, statusClientClosedRequest, recorder.Code)
	require.Zero(t, recorder.Body.Len())
}

func TestOpsErrorLoggerMiddleware_SkipsPureClientClosed(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 2)
	gin.SetMode(gin.TestMode)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	require.True(t, ops.OpsAdvancedSettingsSnapshot().IgnoreContextCanceled)

	serveClientClosedRequest(t, ops, nil)

	require.Zero(t, OpsErrorLogQueueLength(), "纯客户端取消的 499 按 IgnoreContextCanceled 跳过")
}

func TestOpsErrorLoggerMiddleware_RecordsClientClosedAfterUpstreamFailure(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 2)
	gin.SetMode(gin.TestMode)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	serveClientClosedRequest(t, ops, func(c *gin.Context) {
		c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{{
			AccountID: 7, UpstreamStatusCode: 524, Kind: "failover", Message: "upstream timeout",
		}})
	})

	require.Equal(t, int64(1), OpsErrorLogQueueLength(), "上游失败后客户端离开仍按上游失败落库")
	job := <-opsErrorLogQueue
	require.Equal(t, statusClientClosedRequest, job.entry.StatusCode)
	require.Equal(t, "upstream", job.entry.ErrorPhase)
	require.NotNil(t, job.entry.UpstreamStatusCode)
	require.Equal(t, 524, *job.entry.UpstreamStatusCode)
}

func TestOpsErrorLoggerMiddleware_RecordsClientClosedWhenIgnoreContextCanceledDisabled(t *testing.T) {
	setupOpsErrorLogTestQueue(t, 2)
	gin.SetMode(gin.TestMode)
	settings := &opsAdvancedSettingsRepoStub{advanced: `{"ignore_context_canceled":false}`}
	ops := service.NewOpsService(nil, settings, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	require.False(t, ops.OpsAdvancedSettingsSnapshot().IgnoreContextCanceled)

	serveClientClosedRequest(t, ops, nil)

	require.Equal(t, int64(1), OpsErrorLogQueueLength())
	job := <-opsErrorLogQueue
	require.Equal(t, statusClientClosedRequest, job.entry.StatusCode)
}

func TestOpsErrorLoggerMiddleware_FailoverExhaustedStreamFrameKeepsSpecificUpstreamMessage(t *testing.T) {
	tests := []struct {
		name        string
		frame       string
		wantMessage string
	}{
		{
			name:        "failover exhausted keeps service message",
			frame:       `event: response.failed` + "\n" + `data: {"type":"response.failed","response":{"status":"failed","error":{"code":"rate_limit_exceeded","message":"Upstream rate limit exceeded, please retry later","reason":"failover_exhausted"}}}` + "\n\n",
			wantMessage: "ThrottlingException: Too many requests",
		},
		{
			name:        "upstream terminal error still wins",
			frame:       `event: response.failed` + "\n" + `data: {"type":"response.failed","response":{"status":"failed","error":{"code":"rate_limit_exceeded","message":"provider terminal message"}}}` + "\n\n",
			wantMessage: "provider terminal message",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupOpsErrorLogTestQueue(t, 2)
			gin.SetMode(gin.TestMode)
			ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			router := gin.New()
			router.Use(OpsErrorLoggerMiddleware(ops))
			router.POST("/v1/responses", func(c *gin.Context) {
				service.SetOpsUpstreamError(c, http.StatusTooManyRequests, "ThrottlingException: Too many requests", "")
				c.Header("Content-Type", "text/event-stream")
				c.Status(http.StatusOK)
				_, _ = c.Writer.WriteString(tt.frame)
			})
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))

			require.Equal(t, int64(1), OpsErrorLogQueueLength())
			job := <-opsErrorLogQueue
			require.NotNil(t, job.entry.UpstreamErrorMessage)
			require.Equal(t, tt.wantMessage, *job.entry.UpstreamErrorMessage)
			require.Contains(t, recorder.Body.String(), "rate_limit_exceeded")
		})
	}
}
