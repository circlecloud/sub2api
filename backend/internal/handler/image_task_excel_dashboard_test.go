package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAsyncImageRunsWithoutExcelDashboardObservation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const multipartBody = "--img\r\nContent-Disposition: form-data; name=\"image\"; filename=\"image.png\"\r\n\r\n\x00\xff\r\n--img--\r\n"
	for _, tt := range []struct {
		name, path, body, contentType string
		upstreamResult                string
		wantStatus                    int
		wantError                     string
	}{
		{"generation", "/images/generations/async", " {\"model\":\"gpt-image-1\"}\n", "application/json", `{"data":[{"url":"https://example.test/image.png"}]}`, http.StatusOK, ""},
		{"edit", "/v1/images/edits/async", multipartBody, "multipart/form-data; boundary=img", `{"data":[{"url":"https://example.test/image.png"}]}`, http.StatusOK, ""},
		{"edit with background panic", "/v1/images/edits/async", multipartBody, "multipart/form-data; boundary=img", "", http.StatusInternalServerError, "image generation task panicked"},
		{"edit with malformed result", "/images/edits/async", multipartBody, "multipart/form-data; boundary=img", `  {"data":]}`, http.StatusBadGateway, "upstream returned an invalid image response"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tasks := service.NewImageTaskServiceWithUploader(&asyncImageMemoryStore{tasks: make(map[string]*service.ImageTaskRecord)}, nil, time.Hour, time.Minute)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				body, err := io.ReadAll(req.Body)
				if err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				w.Header().Set("Content-Type", "text/plain")
				_, _ = fmt.Fprintf(w, "provider received %s", body)
			}))
			t.Cleanup(upstream.Close)
			start := make(chan struct{})
			release := sync.OnceFunc(func() { close(start) })
			t.Cleanup(release)
			h := &AsyncImageHandler{tasks: tasks, execute: func(_ string, c *gin.Context) {
				<-start
				ctx := c.Request.Context()
				if err := ctx.Err(); err != nil {
					t.Errorf("detached execution canceled before routing: %v", err)
					return
				}
				if exceldashboard.Enabled(ctx) {
					t.Error("the detached image request inherited Dashboard observation")
				}
				exceldashboard.Start(ctx, 42, "excel-account")
				if exceldashboard.Active(ctx) {
					t.Error("selecting an Excel account activated Dashboard observation")
				}
				body, err := io.ReadAll(c.Request.Body)
				if err != nil || string(body) != tt.body {
					t.Errorf("detached image body = %q, error = %v", body, err)
				}
				for i := 1; i <= 2; i++ {
					req, err := http.NewRequestWithContext(ctx, http.MethodPost, upstream.URL, strings.NewReader(fmt.Sprintf("attempt %d", i)))
					if err == nil {
						req.Header.Set("Content-Type", "text/plain")
						var resp *http.Response
						resp, err = exceldashboard.CaptureHTTP(ctx, "image", req, func() (*http.Response, error) { return upstream.Client().Do(req) })
						if err == nil {
							_, err = io.Copy(io.Discard, resp.Body)
							_ = resp.Body.Close()
						}
					}
					if err != nil {
						t.Errorf("provider attempt %d: %v", i, err)
						return
					}
				}
				if tt.upstreamResult == "" {
					panic("image task panic test")
				}
				c.Data(http.StatusOK, "application/json", []byte(tt.upstreamResult))
			}}
			router := asyncImageDashboardTestRouter(h, tt.path)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req := httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader(tt.body)).WithContext(ctx)
			req.Header.Set("Content-Type", tt.contentType)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
			var task service.ImageTask
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))

			// Cancel the 202 request before the background work starts.
			cancel()
			release()
			wantTaskStatus := service.ImageTaskStatusCompleted
			if tt.wantError != "" {
				wantTaskStatus = service.ImageTaskStatusFailed
			}
			owner := service.ImageTaskOwner{UserID: 7, APIKeyID: 9}
			require.Eventually(t, func() bool {
				result, err := tasks.Get(context.Background(), owner, task.ID)
				return err == nil && result.Status == wantTaskStatus
			}, 3*time.Second, 5*time.Millisecond)
			result, err := tasks.Get(t.Context(), owner, task.ID)
			require.NoError(t, err)
			require.Equal(t, tt.wantStatus, result.HTTPStatus)
			if tt.wantError == "" {
				require.JSONEq(t, tt.upstreamResult, string(result.Result))
			} else {
				require.Contains(t, string(result.Error), tt.wantError)
			}
		})
	}
}

func TestAsyncImageDashboardRetainsEnabledSubmission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const path = "/v1/images/generations/async"
	const body = `{"model":"gpt-image-2","prompt":"draw a cat"}`
	store, err := exceldashboard.Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	tasks := service.NewImageTaskServiceWithUploader(&asyncImageMemoryStore{tasks: make(map[string]*service.ImageTaskRecord)}, nil, time.Hour, time.Minute)
	begin := make(chan struct{})
	release := sync.OnceFunc(func() { close(begin) })
	t.Cleanup(release)
	h := &AsyncImageHandler{tasks: tasks, execute: func(_ string, c *gin.Context) {
		<-begin
		ctx := c.Request.Context()
		exceldashboard.StartKind(ctx, exceldashboard.CaptureImage, 42, "excel")
		if !exceldashboard.Active(ctx) {
			t.Error("detached Excel image did not retain its submission's capture policy")
		}
		c.Data(http.StatusOK, "application/json", []byte(`{"data":[{"url":"https://example.test/image.png"}]}`))
	}}
	router := asyncImageDashboardTestRouter(h, path, store.Middleware(exceldashboard.CaptureImage))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	cancel()
	release()

	require.Eventually(t, func() bool {
		page, err := store.List(t.Context(), false, "", 1, 10)
		return err == nil && len(page.Items) == 1
	}, 3*time.Second, 5*time.Millisecond)
	page, err := store.List(t.Context(), false, "", 1, 10)
	require.NoError(t, err)
	require.Equal(t, path, page.Items[0].Path)
	require.Equal(t, http.StatusAccepted, page.Items[0].Status)
	_, captured, err := store.OpenBody(t.Context(), page.Items[0].ID, exceldashboard.ClientRequest, 0)
	require.NoError(t, err)
	defer captured.Close()
	data, err := io.ReadAll(captured)
	require.NoError(t, err)
	require.Equal(t, body, string(data))
}

func TestAsyncImageRejectsStreamingSubmissionWithoutExcelDashboardObservation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const path = "/v1/images/generations/async"
	const body = `{"model":"gpt-image-1", "stream":true}`
	taskStore := &asyncImageMemoryStore{tasks: make(map[string]*service.ImageTaskRecord)}
	tasks := service.NewImageTaskServiceWithUploader(taskStore, nil, time.Hour, time.Minute)
	h := &AsyncImageHandler{tasks: tasks, execute: func(_ string, _ *gin.Context) { t.Error("rejected submission launched a task") }}
	router := asyncImageDashboardTestRouter(h, path)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "streaming image requests cannot be submitted as asynchronous tasks")
	require.Empty(t, taskStore.tasks)
}

func asyncImageDashboardTestRouter(h *AsyncImageHandler, path string, observation ...gin.HandlerFunc) *gin.Engine {
	router := gin.New()
	router.Use(func(c *gin.Context) {
		group := &service.Group{ID: 3, Platform: service.PlatformOpenAI, AllowImageGeneration: true}
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{ID: 9, UserID: 7, GroupID: &group.ID, Group: group})
		c.Next()
	})
	router.Use(observation...)
	router.Use(middleware2.GatewayJSONBodyGuard(1<<20, 1<<20, func(_ context.Context, id int64) bool { return id == 3 }))
	router.POST(path, h.Submit)
	return router
}
