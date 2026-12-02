//go:build unit

package routes

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type excelDashboardRouteUsers struct{ scopedRouteUsers }

func (r *excelDashboardRouteUsers) GetByID(ctx context.Context, id int64) (*service.User, error) {
	if id == 10 {
		return &service.User{ID: id, Role: service.RoleUser, Status: service.StatusActive}, nil
	}
	return r.scopedRouteUsers.GetByID(ctx, id)
}

type excelDashboardRouteSettings struct{ service.SettingRepository }

func (*excelDashboardRouteSettings) GetValue(_ context.Context, key string) (string, error) {
	if key == "admin_compliance_acknowledgement:9" {
		return `{"version":"` + service.AdminComplianceVersion + `"}`, nil
	}
	return "", service.ErrSettingNotFound
}

func TestExcelDashboardAdminRoutesEnforceAccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	store, err := exceldashboard.Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	const attachment = "sample private attachment"
	const encodedAttachment = "c2FtcGxlIHByaXZhdGUgYXR0YWNobWVudA=="
	const raw = `{"instructions":"sample private body","input":[{"role":"user","content":[{"type":"input_file","filename":"sample.txt","file_data":"data:text/plain;base64,` + encodedAttachment + `"}]}]}` + "\n"
	captureRouter := gin.New()
	captureRouter.POST("/capture", store.Middleware(), func(c *gin.Context) {
		exceldashboard.Start(c.Request.Context(), 42, "excel")
		exceldashboard.SetClientRequest(c.Request.Context(), []byte(raw), "application/json")
		c.Status(http.StatusNoContent)
	})
	captureRouter.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/capture", nil))
	page, err := store.List(ctx, false, "", 1, 10)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	id := page.Items[0].ID

	cfg := &config.Config{JWT: config.JWTConfig{Secret: "excel-dashboard-test-secret", ExpireHour: 1}}
	settings := service.NewSettingService(&excelDashboardRouteSettings{}, cfg)
	settings.SetScopedAdminKeyRepository(&scopedRouteKeys{})
	scopedKey, _, err := settings.CreateScopedAdminKey(ctx, service.ScopedAdminKeyInput{
		Name: "limited admin key", Enabled: true,
		Policy: adminaccess.Policy{GlobalPermissions: []string{"models.defaults.read"}},
	}, 9)
	require.NoError(t, err)
	userRepo := &excelDashboardRouteUsers{}
	authService := service.NewAuthService(nil, nil, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	users := service.NewUserService(userRepo, nil, nil, nil)
	admin, err := userRepo.GetByID(ctx, 9)
	require.NoError(t, err)
	adminJWT, err := authService.GenerateToken(ctx, admin)
	require.NoError(t, err)
	user, err := userRepo.GetByID(ctx, 10)
	require.NoError(t, err)
	userJWT, err := authService.GenerateToken(ctx, user)
	require.NoError(t, err)

	auth := middleware.NewAdminAuthMiddleware(authService, users, settings, nil)
	router := gin.New()
	RegisterAdminRoutes(router.Group("/api/v1"), &handler.Handlers{Admin: &handler.AdminHandlers{}}, auth,
		middleware.NewAuditLogMiddleware(nil), nil, settings, nil, store)

	const base = "/api/v1/admin/excel-dashboard"
	rawPath := base + "/" + id + "/body/" + exceldashboard.ClientRequest
	displayPath := rawPath + "/display"
	attachmentPath := rawPath + "/attachments/1"
	server := httptest.NewServer(router)
	defer server.Close()
	liveListPath, liveDetailPath := base+"/live", base+"/"+id+"/live"
	for _, path := range []string{base, base + "/" + id, rawPath, displayPath, attachmentPath, liveListPath, liveDetailPath} {
		for _, tt := range []struct {
			name, header, value string
			status              int
		}{
			{name: "unauthenticated", status: http.StatusUnauthorized},
			{name: "normal user", header: "Authorization", value: "Bearer " + userJWT, status: http.StatusForbidden},
			{name: "restricted key", header: "x-api-key", value: scopedKey, status: http.StatusForbidden},
			{name: "admin", header: "Authorization", value: "Bearer " + adminJWT, status: http.StatusOK},
		} {
			t.Run(path+"/"+tt.name, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+path, nil)
				require.NoError(t, err)
				if tt.header != "" {
					req.Header.Set(tt.header, tt.value)
				}
				resp, err := server.Client().Do(req)
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, tt.status, resp.StatusCode)
				if tt.status == http.StatusOK && (path == liveListPath || path == liveDetailPath) {
					require.Contains(t, resp.Header.Get("Content-Type"), "text/event-stream")
					want := "requests"
					if path == liveDetailPath {
						want = "end" // This request is already in history.
					}
					scanner := bufio.NewScanner(resp.Body)
					for scanner.Scan() {
						if event, ok := strings.CutPrefix(scanner.Text(), "event:"); ok {
							require.Equal(t, want, strings.TrimSpace(event))
							return
						}
					}
					t.Fatalf("missing initial SSE event: %v", scanner.Err())
				}
				data, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				switch {
				case tt.status == http.StatusOK && path == rawPath:
					require.Equal(t, raw, string(data))
				case tt.status == http.StatusOK && path == displayPath:
					require.Contains(t, string(data), "sample private body")
					require.Contains(t, string(data), `"filename":"sample.txt"`)
					require.NotContains(t, string(data), encodedAttachment)
				case tt.status == http.StatusOK && path == attachmentPath:
					require.Equal(t, attachment, string(data))
				default:
					require.NotContains(t, resp.Header.Get("Content-Type"), "text/event-stream")
					require.NotContains(t, string(data), "sample private body")
					require.NotContains(t, string(data), attachment)
					require.NotContains(t, string(data), encodedAttachment)
				}
			})
		}
	}
}
