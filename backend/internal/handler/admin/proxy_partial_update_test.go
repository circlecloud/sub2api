//go:build unit

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type proxyPartialUpdateService struct {
	service.AdminService
	input *service.UpdateProxyInput
}

func (s *proxyPartialUpdateService) UpdateProxy(_ context.Context, _ int64, input *service.UpdateProxyInput) (*service.Proxy, error) {
	s.input = input
	return &service.Proxy{ID: 9}, nil
}

// passwordProxyRepository captures writes after the real admin service merges input.
type passwordProxyRepository struct {
	service.ProxyRepository
	proxy             service.Proxy
	duplicatePassword string
	writes            int
}

func (r *passwordProxyRepository) ListWithFilters(context.Context, pagination.PaginationParams, string, string, string) ([]service.Proxy, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{}, nil
}

func (r *passwordProxyRepository) Create(_ context.Context, p *service.Proxy) error {
	p.ID = 9
	r.proxy = *p
	r.writes++
	return nil
}

func (r *passwordProxyRepository) Update(_ context.Context, p *service.Proxy) error {
	r.proxy = *p
	r.writes++
	return nil
}

func (r *passwordProxyRepository) GetByID(context.Context, int64) (*service.Proxy, error) {
	p := r.proxy
	return &p, nil
}

func (r *passwordProxyRepository) ExistsByHostPortAuth(_ context.Context, _ string, _ int, _, password string) (bool, error) {
	r.duplicatePassword = password
	return false, nil
}

func TestProxyHandlerPasswordPreservation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const password = " \tsecret password\n "
	for _, protocol := range []string{"ss", "http", "https", "socks5", "socks5h"} {
		for _, operation := range []string{"create", "update", "update omitted protocol", "batch", "import"} {
			t.Run(protocol+"/"+operation, func(t *testing.T) {
				repo := &passwordProxyRepository{proxy: service.Proxy{ID: 9, Protocol: protocol, Host: "localhost", Port: 8388, Username: "aes-128-gcm", Password: "old", Status: service.StatusActive}}
				svc := service.NewAdminService(
					nil,  // cfg
					nil,  // userRepo
					nil,  // groupRepo
					nil,  // accountRepo
					repo, // proxyRepo
					nil,  // proxyPoolMemberRepo
					nil,  // apiKeyRepo
					nil,  // redeemCodeRepo
					nil,  // userGroupRateRepo
					nil,  // groupRouteRepo
					nil,  // userRPMCache
					nil,  // billingCacheService
					nil,  // proxyProber
					nil,  // proxyLatencyCache
					nil,  // authCacheInvalidator
					nil,  // entClient
					nil,  // settingService
					nil,  // defaultSubAssigner
					nil,  // userSubRepo
					nil,  // privacyClientFactory
					nil,  // proxyResolver
					nil,  // runtimeBlocker
					nil,  // affiliateService
					nil,  // compositeRouteRepo
					nil,  // compositeResolver
					nil,  // channelCacheInvalidator
					nil,  // userPlatformQuotaRepo
				)
				h := NewProxyHandler(svc)
				router := gin.New()
				router.POST("/proxies", h.Create)
				router.PUT("/proxies/:id", h.Update)
				router.POST("/proxies/batch", h.BatchCreate)
				router.POST("/proxies/import", h.ImportData)
				item := map[string]any{"name": "test", "protocol": protocol, "host": "localhost", "port": 8388, "username": "aes-128-gcm", "password": password}
				var payload any = item
				method, path := http.MethodPost, "/proxies"
				switch operation {
				case "update", "update omitted protocol":
					method, path = http.MethodPut, "/proxies/9"
					if operation == "update omitted protocol" {
						delete(item, "protocol")
					}
				case "batch":
					path = "/proxies/batch"
					payload = map[string]any{"proxies": []any{item}}
				case "import":
					path = "/proxies/import"
					payload = map[string]any{"data": map[string]any{"proxies": []any{item}, "accounts": []any{}}}
				}
				body, err := json.Marshal(payload)
				require.NoError(t, err)
				w := httptest.NewRecorder()
				req := httptest.NewRequest(method, path, strings.NewReader(string(body)))
				req.Header.Set("Content-Type", "application/json")
				router.ServeHTTP(w, req)
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				require.Equal(t, 1, repo.writes, w.Body.String())
				want := strings.TrimSpace(password)
				if protocol == "ss" {
					want = password
				}
				require.Equal(t, want, repo.proxy.Password)
				if operation == "batch" {
					require.Equal(t, want, repo.duplicatePassword)
				}
			})
		}
	}
}

func TestProxyHandlerBatchCreateName(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		nameJSON, want string
	}{
		{``, "default"},
		{`,"name":""`, "default"},
		{`,"name":"   "`, "default"},
		{`,"name":"香港 节点"`, "香港 节点"},
	} {
		t.Run(tc.nameJSON, func(t *testing.T) {
			repo := &passwordProxyRepository{}
			svc := service.NewAdminService(
				nil,  // cfg
				nil,  // userRepo
				nil,  // groupRepo
				nil,  // accountRepo
				repo, // proxyRepo
				nil,  // proxyPoolMemberRepo
				nil,  // apiKeyRepo
				nil,  // redeemCodeRepo
				nil,  // userGroupRateRepo
				nil,  // groupRouteRepo
				nil,  // userRPMCache
				nil,  // billingCacheService
				nil,  // proxyProber
				nil,  // proxyLatencyCache
				nil,  // authCacheInvalidator
				nil,  // entClient
				nil,  // settingService
				nil,  // defaultSubAssigner
				nil,  // userSubRepo
				nil,  // privacyClientFactory
				nil,  // proxyResolver
				nil,  // runtimeBlocker
				nil,  // affiliateService
				nil,  // compositeRouteRepo
				nil,  // compositeResolver
				nil,  // channelCacheInvalidator
				nil,  // userPlatformQuotaRepo
			)
			router := gin.New()
			router.POST("/proxies/batch", NewProxyHandler(svc).BatchCreate)
			body := `{"proxies":[{"protocol":"ss","host":"localhost","port":8388,"username":"aes-128-gcm","password":" secret "` + tc.nameJSON + `}]}`
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/proxies/batch", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Equal(t, 1, repo.writes, w.Body.String())
			require.Equal(t, tc.want, repo.proxy.Name)
		})
	}
}

func TestBuildProxyKeyPasswordPreservation(t *testing.T) {
	require.NotEqual(t, buildProxyKey("ss", "localhost", 8388, "aes-128-gcm", " secret "), buildProxyKey("ss", "localhost", 8388, "aes-128-gcm", "secret"))
	require.Equal(t, buildProxyKey("http", "localhost", 8080, "user", " secret "), buildProxyKey("http", "localhost", 8080, "user", "secret"))
}

func TestProxyHandlerUpdatePreservesFieldPresence(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, body       string
		set, clear, warn bool
	}{
		{name: "omitted", body: `{"status":"inactive"}`},
		{name: "null clears", body: `{"expires_at":null,"backup_proxy_id":null,"fallback_mode":"none","expiry_warn_days":0}`, set: true, clear: true, warn: true},
		{name: "zero clears expiry", body: `{"expires_at":0,"backup_proxy_id":null}`, set: true, clear: true},
		{name: "values", body: `{"expires_at":1800000000,"backup_proxy_id":10,"fallback_mode":"proxy","expiry_warn_days":7}`, set: true, warn: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &proxyPartialUpdateService{}
			router := gin.New()
			router.PUT("/proxies/:id", NewProxyHandler(svc).Update)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/proxies/9", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.NotNil(t, svc.input)
			require.Equal(t, tc.set, svc.input.ExpiresAt != nil || svc.input.ClearExpiresAt)
			require.Equal(t, tc.set, svc.input.BackupProxyID != nil || svc.input.ClearBackupID)
			require.Equal(t, tc.warn, svc.input.ExpiryWarnDays != nil)
			if !tc.set || tc.clear {
				require.Nil(t, svc.input.ExpiresAt)
				require.Nil(t, svc.input.BackupProxyID)
			} else {
				require.Equal(t, int64(1800000000), svc.input.ExpiresAt.Unix())
				require.Equal(t, int64(10), *svc.input.BackupProxyID)
			}
		})
	}
}
