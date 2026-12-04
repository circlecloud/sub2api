package routes

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type excelDashboardSettingsRepo struct {
	service.SettingRepository
	mu     sync.RWMutex
	values map[string]string
}

func (r *excelDashboardSettingsRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if value, ok := r.values[key]; ok {
		return value, nil
	}
	return "", service.ErrSettingNotFound
}

func (r *excelDashboardSettingsRepo) GetMultiple(ctx context.Context, _ []string) (map[string]string, error) {
	return r.GetAll(ctx)
}

func (r *excelDashboardSettingsRepo) GetAll(_ context.Context) (map[string]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return maps.Clone(r.values), nil
}

func (r *excelDashboardSettingsRepo) SetMultiple(_ context.Context, values map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	maps.Copy(r.values, values)
	return nil
}

func TestExcelDashboardGatewayCandidatesRunAfterAuthAndBeforeBodyValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{Gateway: config.GatewayConfig{MaxBodySize: 1024, TextMaxBodySize: 1024}}
	const requestID = "dashboard-test-request"
	const observationHeader = "X-Dashboard-Test-Observed"
	dataDir := t.TempDir()
	dashboard, err := exceldashboard.Open(dataDir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, dashboard.Close()) })
	router := gin.New()
	router.Use(middleware.RequestLogger())
	auth := middleware.APIKeyAuthMiddleware(func(c *gin.Context) {
		if c.GetHeader("Authorization") != "Bearer gateway-test-key" {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		group := &service.Group{ID: 1, Platform: service.PlatformOpenAI}
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 3, GroupID: &group.ID, Group: group})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
		c.Next()
	})
	wrapObservation := func(next gin.HandlerFunc) gin.HandlerFunc {
		return dashboard.Wrap(func(c *gin.Context) {
			key, ok := middleware.GetAPIKeyFromContext(c)
			if !ok || key.ID != 3 {
				t.Error("gateway API key was unavailable to observer")
			}
			ctx := c.Request.Context()
			if id := ctx.Value(ctxkey.RequestID); id != requestID {
				t.Errorf("observer request ID = %v, want %q", id, requestID)
			}
			if id, _ := ctx.Value(ctxkey.ClientRequestID).(string); id == "" || id != c.Writer.Header().Get("X-Client-Request-ID") {
				t.Errorf("observer client request ID = %q, want gateway response ID", id)
			}
			c.Header(observationHeader, "yes")
			kind := exceldashboard.CaptureText
			if excelDashboardRouteKinds(c) == exceldashboard.CaptureImage {
				kind = exceldashboard.CaptureImage
			}
			exceldashboard.StartKind(ctx, kind, 42, "excel-account")
			next(c)
		})
	}
	settings := service.NewSettingService(&excelDashboardSettingsRepo{values: make(map[string]string)}, cfg)
	update := func(values map[string]string) {
		t.Helper()
		require.NoError(t, settings.UpdateOpenAISettingsWithAdditionalUpdates(context.Background(), &service.SystemSettings{}, values))
	}
	update(map[string]string{
		service.SettingKeyOpenAIExcelCaptureTextEnabled:  "true",
		service.SettingKeyOpenAIExcelCaptureImageEnabled: "true",
	})
	t.Cleanup(func() {
		update(map[string]string{
			service.SettingKeyOpenAIExcelCaptureTextEnabled:  "false",
			service.SettingKeyOpenAIExcelCaptureImageEnabled: "false",
		})
	})
	RegisterGatewayRoutes(router, newGatewayRoutesTestHandlers(cfg), auth, nil, nil, nil, settings, nil, cfg, wrapObservation)

	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Request-ID", requestID)
		req.Header.Set("Authorization", "Bearer gateway-test-key")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	textPaths := []string{
		"/responses", "/v1/responses", "/backend-api/codex/responses",
		"/responses/input_tokens", "/v1/responses/input_tokens", "/backend-api/codex/responses/input_tokens",
		"/responses/compact", "/v1/responses/compact", "/backend-api/codex/responses/compact",
		"/responses/images/input",
		"/chat/completions", "/v1/chat/completions",
		"/messages", "/v1/messages", "/messages/count_tokens", "/v1/messages/count_tokens",
	}
	for _, path := range textPaths {
		t.Run(path, func(t *testing.T) {
			w := post(path, `{"model":`)
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			require.Equal(t, "yes", w.Header().Get(observationHeader))
		})
	}
	withAttachment := post("/v1/responses", `{"input":[{"role":"user","content":[{"type":"input_image","image_url":"https://example.test/image.png"}]}]}`)
	require.Equal(t, http.StatusBadRequest, withAttachment.Code, withAttachment.Body.String())
	require.Equal(t, "yes", withAttachment.Header().Get(observationHeader))

	imagePaths := []string{
		"/images/generations", "/v1/images/generations", "/images/edits", "/v1/images/edits",
		"/images/generations/async", "/v1/images/generations/async", "/images/edits/async", "/v1/images/edits/async",
	}
	for _, path := range imagePaths {
		t.Run(path, func(t *testing.T) {
			w := post(path, `{"model":`)
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			require.Equal(t, "yes", w.Header().Get(observationHeader))
		})
	}
	for _, path := range []string{"/images/preuploads", "/v1/images/preuploads", "/v1/images/batches"} {
		w := post(path, `{"model":`)
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		require.Empty(t, w.Header().Get(observationHeader))
	}
	page, err := dashboard.List(t.Context(), false, requestID, 1, 100)
	require.NoError(t, err)
	require.Equal(t, len(textPaths)+len(imagePaths)+1, page.Total)
	bodyDirs, err := os.ReadDir(filepath.Join(dataDir, "excel-dashboard", "bodies"))
	require.NoError(t, err)
	require.Len(t, bodyDirs, page.Total)

	unauthorized := httptest.NewRecorder()
	router.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))
	require.Equal(t, http.StatusUnauthorized, unauthorized.Code)
	require.Empty(t, unauthorized.Header().Get(observationHeader))

	embedding := httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":`))
	embedding.Header.Set("Content-Type", "application/json")
	embedding.Header.Set("Authorization", "Bearer gateway-test-key")
	unrelated := httptest.NewRecorder()
	router.ServeHTTP(unrelated, embedding)
	require.Equal(t, http.StatusBadRequest, unrelated.Code)
	require.Empty(t, unrelated.Header().Get(observationHeader))

	total := page.Total
	for _, gates := range []struct {
		text, image string
	}{
		{"true", "false"}, {"false", "true"}, {"false", "false"},
	} {
		t.Run("text="+gates.text+"/image="+gates.image, func(t *testing.T) {
			update(map[string]string{
				service.SettingKeyOpenAIExcelCaptureTextEnabled:  gates.text,
				service.SettingKeyOpenAIExcelCaptureImageEnabled: gates.image,
			})
			for path, enabled := range map[string]string{
				"/v1/messages/count_tokens":    gates.text,
				"/v1/images/generations":       gates.image,
				"/v1/images/generations/async": gates.image,
			} {
				w := post(path, `{"model":`)
				require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				if enabled == "true" {
					require.Equal(t, "yes", w.Header().Get(observationHeader))
					total++
				} else {
					require.Empty(t, w.Header().Get(observationHeader))
				}
			}
			page, err := dashboard.List(t.Context(), false, requestID, 1, 100)
			require.NoError(t, err)
			require.Equal(t, total, page.Total)
			var historyPaths []string
			for _, item := range page.Items {
				historyPaths = append(historyPaths, item.Path)
			}
			for _, path := range imagePaths {
				require.Contains(t, historyPaths, path)
			}
		})
	}
}
