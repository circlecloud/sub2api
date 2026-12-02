//go:build unit

package admin

import (
	"context"
	"encoding/json"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestIntelligenceManualHandlerRejectsClientOverrides(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, body := range []string{
		`{}`, `{"request_model":""}`, `{"request_model":"gpt-5","prompt":"injected"}`, `{"request_model":"gpt-5","expected_model_id":"other"}`,
		`{"request_model":"gpt-5","upstream_url":"https://example.invalid"}`, `{"request_model":"gpt-5","credentials":{}}`,
		`{"request_model":"gpt-5"} {}`, `{"request_model":"gpt-5","rule":{}}`,
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Params = gin.Params{{Key: "id", Value: "1"}}
		c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		(&AccountHandler{}).TestIntelligence(c)
		require.Equal(t, http.StatusBadRequest, w.Code, body)
		require.NotContains(t, w.Body.String(), "injected")
	}
}

type intelligenceFailedFlushWriter struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (w *intelligenceFailedFlushWriter) SetWriteDeadline(deadline time.Time) error {
	w.deadline = deadline
	return nil
}
func (w *intelligenceFailedFlushWriter) FlushError() error { return io.ErrClosedPipe }

func TestIntelligenceTaskHandlerTerminalBindingAndExpiry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	clock := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: clock.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	svc := service.NewOpenAIIntelligenceService(nil, service.NewIntelligenceStore(client), nil, nil)
	h := &AccountHandler{intelligenceService: svc}
	id := uuid.NewString()
	snapshot := service.IntelligenceTaskSnapshot{Engine: service.IntelligenceEngineLMDetector, TaskID: id, Version: 7, AccountID: 91, Source: "background", Status: "completed", Saved: true, Samples: []service.IntelligenceTaskSample{{IntelligenceSample: service.IntelligenceSample{Index: 1, Answer: "final answer", Status: "completed"}}}}
	raw, err := json.Marshal(snapshot)
	require.NoError(t, err)
	require.NoError(t, client.Set(context.Background(), "intelligence:engines:lm-detector:task:"+id, raw, 5*time.Minute).Err())
	router := gin.New()
	router.GET("/accounts/:id/tasks/:task_id/events", h.IntelligenceTaskEvents)
	router.POST("/accounts/:id/tasks/:task_id/cancel", h.CancelIntelligenceTask)
	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/accounts/91/tasks/"+id+"/events", nil))
		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, 1, strings.Count(w.Body.String(), "event: snapshot"))
		require.Contains(t, w.Body.String(), `"version":7`)
		require.Contains(t, w.Body.String(), "final answer")
		require.NotContains(t, w.Body.String(), "owner")
	}
	for _, path := range []string{"events", "cancel"} {
		method := http.MethodGet
		if path == "cancel" {
			method = http.MethodPost
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, "/accounts/92/tasks/"+id+"/"+path, nil))
		require.Equal(t, http.StatusNotFound, w.Code)
		require.NotContains(t, w.Body.String(), "final answer")
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/accounts/91/tasks/"+id+"/cancel", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.JSONEq(t, `{"cancelled":true}`, w.Body.String())
	// Gin's Flusher wrapper must not swallow the underlying socket flush error.
	failed := &intelligenceFailedFlushWriter{ResponseRecorder: httptest.NewRecorder()}
	c, _ := gin.CreateTestContext(failed)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	running := snapshot
	running.Status = "running"
	h.observeIntelligence(c, 91, &running)
	require.WithinDuration(t, time.Now().Add(10*time.Second), failed.deadline, time.Second)
	require.False(t, clock.Exists("intelligence:engines:lm-detector:task:"+id+":cancel"))
	releases := []func(){}
	for i := 0; i < 8; i++ {
		release, err := svc.ObserveIntelligenceTask(id)
		require.NoError(t, err)
		releases = append(releases, release)
	}
	for _, release := range releases {
		release()
	}
	clock.FastForward(5 * time.Minute)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/accounts/91/tasks/"+id+"/events", nil))
	require.Equal(t, http.StatusNotFound, w.Code)
}

type intelligenceVersionedReadClient struct {
	redis.UniversalClient
	values []string
	reads  int
}

func (c *intelligenceVersionedReadClient) Get(ctx context.Context, key string) *redis.StringCmd {
	index := min(c.reads, len(c.values)-1)
	c.reads++
	return redis.NewStringResult(c.values[index], nil)
}
func TestIntelligenceTaskHandlerNeverRegressesSnapshotVersion(t *testing.T) {
	id := uuid.NewString()
	initial := service.IntelligenceTaskSnapshot{Engine: service.IntelligenceEngineLMDetector, TaskID: id, Version: 10, AccountID: 91, Status: "running"}
	stale, fresh := initial, initial
	stale.Version, stale.Status = 9, "completed"
	fresh.Version, fresh.Status = 11, "completed"
	oldRaw, err := json.Marshal(stale)
	require.NoError(t, err)
	newRaw, err := json.Marshal(fresh)
	require.NoError(t, err)
	client := &intelligenceVersionedReadClient{values: []string{string(oldRaw), string(newRaw)}}
	svc := service.NewOpenAIIntelligenceService(nil, service.NewIntelligenceStore(client), nil, nil)
	h := &AccountHandler{intelligenceService: svc}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
	h.observeIntelligence(c, 91, &initial)
	require.Equal(t, 2, strings.Count(writer.Body.String(), "event: snapshot"))
	require.Contains(t, writer.Body.String(), `"version":10`)
	require.Contains(t, writer.Body.String(), `"version":11`)
	require.NotContains(t, writer.Body.String(), `"version":9`)
}

func TestIntelligenceLinkedTaskHandlerExpiredReferenceTerminates(t *testing.T) {
	id := uuid.NewString()
	initial := service.IntelligenceTaskSnapshot{Engine: service.IntelligenceEngineLMDetector, TaskID: id, Version: 10, AccountID: 91, Source: "background", RequestModel: "A", UpstreamModel: "wire-A", LinkedGroupID: "group", Status: "running"}
	expired := initial
	expired.Version, expired.Status, expired.SnapshotExpired = 1, "completed", true
	raw, err := json.Marshal(expired)
	require.NoError(t, err)
	client := &intelligenceVersionedReadClient{values: []string{string(raw)}}
	svc := service.NewOpenAIIntelligenceService(nil, service.NewIntelligenceStore(client), nil, nil)
	h := &AccountHandler{intelligenceService: svc}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
	h.observeIntelligence(c, 91, &initial)
	require.NoError(t, ctx.Err())
	require.Equal(t, 2, strings.Count(writer.Body.String(), "event: snapshot"))
	require.Contains(t, writer.Body.String(), `"snapshot_expired":true`)
	require.Equal(t, 1, strings.Count(writer.Body.String(), "event: done"))
}

func TestIntelligenceManualHandlerStreamsSafeUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"request_model":"gpt-5"}`))
	(&AccountHandler{}).TestIntelligence(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
	require.Contains(t, w.Body.String(), "event: result\n")
	require.Contains(t, w.Body.String(), "event: done\n")
	require.Contains(t, w.Body.String(), `"saved":false`)
	require.Contains(t, w.Body.String(), `"reason":"service_unavailable"`)
	require.Less(t, strings.Index(w.Body.String(), "event: result"), strings.Index(w.Body.String(), "event: done"))
}
