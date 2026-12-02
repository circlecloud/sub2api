package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type availableModelsAdminService struct {
	*stubAdminService
	account service.Account
}

type availableModelsKiroLiveService struct {
	calls   int
	account *service.Account
	models  []kiro.Model
	err     error
}

func (s *availableModelsKiroLiveService) FetchAvailableModelsForAccount(_ context.Context, account *service.Account) ([]kiro.Model, error) {
	s.calls++
	s.account = account
	return s.models, s.err
}

func (s *availableModelsAdminService) GetAccount(_ context.Context, id int64) (*service.Account, error) {
	if s.account.ID == id {
		acc := s.account
		return &acc, nil
	}
	return s.stubAdminService.GetAccount(context.Background(), id)
}

func setupAvailableModelsRouter(adminSvc service.AdminService, liveServices ...*availableModelsKiroLiveService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	if len(liveServices) > 0 {
		handler.SetKiroModelService(liveServices[0])
	}
	router.GET("/api/v1/admin/accounts/:id/models", handler.GetAvailableModels)
	router.GET("/api/v1/admin/accounts/kiro/default-model-mapping", handler.GetKiroDefaultModelMapping)
	return router
}

type syncUpstreamHTTPUpstream struct {
	calls     int
	resp      *http.Response
	responses []*http.Response
	err       error
}

func (u *syncUpstreamHTTPUpstream) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	u.calls++
	if u.err != nil {
		return nil, u.err
	}
	if len(u.responses) > 0 {
		resp := u.responses[0]
		u.responses = u.responses[1:]
		return resp, nil
	}
	return u.resp, nil
}

func (u *syncUpstreamHTTPUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

func setupSyncUpstreamModelsRouter(adminSvc service.AdminService, upstream service.HTTPUpstream) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	accountTestSvc := service.NewAccountTestService(
		nil,
		nil,
		nil,
		nil,
		nil,
		upstream,

		&config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{Enabled: false}}},
		nil,
		nil,
	)
	handler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, accountTestSvc, nil, nil, nil, nil, nil)
	router.POST("/api/v1/admin/accounts/:id/models/sync-upstream", handler.SyncUpstreamModels)
	router.POST("/api/v1/admin/accounts/models/sync-upstream-preview", handler.SyncUpstreamModelsPreview)
	return router
}

func TestAccountHandlerGetAvailableModels_OpenAIOAuthRefreshReturnsCandidates(t *testing.T) {
	for _, plan := range []string{"free", "self_serve_business_prolite", "self_serve_business_pro"} {
		t.Run(plan, func(t *testing.T) {
			svc := &availableModelsAdminService{account: service.Account{
				ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
				Credentials: map[string]any{
					"plan_type":     plan,
					"model_mapping": map[string]any{"old-model": "old-model"},
				},
			}}
			router := setupAvailableModelsRouter(svc)
			for _, refresh := range []bool{false, true, false} {
				url := "/api/v1/admin/accounts/1/models"
				want := []string{"old-model"}
				if refresh {
					url += "?refresh=true"
					want = (*service.SettingService)(nil).OpenAIModelIDsForAccount(context.Background(), &svc.account)
				}
				recorder := httptest.NewRecorder()
				router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, url, nil))
				require.Equal(t, http.StatusOK, recorder.Code)
				var body struct {
					Data []availableModelItem `json:"data"`
				}
				require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
				ids := make([]string, 0, len(body.Data))
				for _, item := range body.Data {
					ids = append(ids, item.ID)
				}
				require.Equal(t, want, ids)
			}
		})
	}
}

func TestAccountHandlerGetAvailableModels_OpenAIConfiguredCatalog(t *testing.T) {
	settings := service.NewSettingService(newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyOpenAIFreeModelIDs:           `["free-model"]`,
		service.SettingKeyOpenAIPaidModelIDs:           `["paid-model"]`,
		service.SettingKeyOpenAIWebBackendModelMapping: `{"default_model":"internal-driver","model_mapping":{"portrait":"internal-driver","images-*":"auto"}}`,
	}), &config.Config{})
	for _, accountType := range []string{service.AccountTypeOAuth, service.AccountTypeWeb} {
		for _, plan := range []string{"free", "plus", "unknown"} {
			t.Run(accountType+"/"+plan, func(t *testing.T) {
				svc := &availableModelsAdminService{account: service.Account{
					ID: 1, Platform: service.PlatformOpenAI, Type: accountType,
					Credentials: map[string]any{"plan_type": plan, "access_token": "test-token"},
				}}
				upstream := &syncUpstreamHTTPUpstream{resp: &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"models":[{"slug":"live-model"}]}`)),
				}}
				testSvc := service.NewAccountTestService(nil, nil, nil, nil, nil, upstream, &config.Config{}, nil, nil)
				handler := &AccountHandler{adminService: svc, settingService: settings, accountTestService: testSvc}
				router := gin.New()
				router.GET("/accounts/:id/models", handler.GetAvailableModels)
				for _, mapped := range []bool{false, true} {
					if mapped {
						svc.account.Credentials["model_mapping"] = map[string]any{"public-alias": "upstream-model"}
					}
					for _, query := range []string{"", "?refresh=true", ""} {
						want := []string{"paid-model"}
						if plan == "free" {
							want = []string{"free-model"}
						}
						if accountType == service.AccountTypeWeb {
							want = []string{"portrait"}
						}
						if mapped && query == "" {
							want = []string{"public-alias"}
						}
						rec := httptest.NewRecorder()
						router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/accounts/1/models"+query, nil))
						require.Equal(t, http.StatusOK, rec.Code)
						var body struct {
							Data []availableModelItem `json:"data"`
						}
						require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
						ids := make([]string, 0, len(body.Data))
						for _, item := range body.Data {
							ids = append(ids, item.ID)
						}
						require.Equal(t, want, ids)
					}
				}
				require.Zero(t, upstream.calls)
			})
		}
	}
}

func TestAccountHandlerGetAvailableModels_GrokUsesXAIModels(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:       44,
			Name:     "grok-oauth",
			Platform: service.PlatformGrok,
			Type:     service.AccountTypeOAuth,
			Status:   service.StatusActive,
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"grok-4.3": "grok-4.3",
				},
			},
		},
	}
	router := setupAvailableModelsRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/44/models", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp.Data, 1)
	require.Equal(t, "grok-4.3", resp.Data[0].ID)
}

func TestAccountHandlerGetAvailableModels_GrokDefaultsToXAIModelsWithoutMapping(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:       45,
			Name:     "grok-oauth-defaults",
			Platform: service.PlatformGrok,
			Type:     service.AccountTypeOAuth,
			Status:   service.StatusActive,
		},
	}
	router := setupAvailableModelsRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/45/models", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.NotEmpty(t, resp.Data)

	var ids []string
	for _, model := range resp.Data {
		id := model.ID
		ids = append(ids, id)
		require.NotContains(t, strings.ToLower(id), "claude")
	}
	require.Contains(t, ids, "grok-4.3")
	require.Contains(t, ids, "grok-build-0.1")
}

func TestAccountHandlerGetAvailableModels_OpenAIOAuthUsesExplicitModelMapping(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:       42,
			Name:     "openai-oauth",
			Platform: service.PlatformOpenAI,
			Type:     service.AccountTypeOAuth,
			Status:   service.StatusActive,
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"gpt-5.4": "gpt-5.5",
				},
			},
		},
	}
	router := setupAvailableModelsRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/42/models", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp.Data, 1)
	require.Equal(t, "gpt-5.4", resp.Data[0].ID)
}

func TestAccountHandlerKiroOAuthAvailableModelsUsesExplicitModelMapping(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:       44,
			Name:     "kiro-oauth",
			Platform: service.PlatformKiro,
			Type:     service.AccountTypeOAuth,
			Status:   service.StatusActive,
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"claude-sonnet-4.6": "claude-sonnet-4.6",
					"claude-opus-4.6":   "claude-opus-4.6",
					"claude-haiku-4.5":  "claude-haiku-4.5",
				},
			},
		},
	}
	router := setupAvailableModelsRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/44/models", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, []string{
		"claude-haiku-4.5",
		"claude-opus-4.6",
		"claude-sonnet-4.6",
	}, collectAvailableModelIDs(resp.Data))
}

func TestAccountHandlerKiroAPIKeyAvailableModelsUsesExplicitModelMapping(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:       45,
			Name:     "kiro-apikey",
			Platform: service.PlatformKiro,
			Type:     service.AccountTypeAPIKey,
			Status:   service.StatusActive,
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"custom-kiro-model": "claude-sonnet-4.6",
				},
			},
		},
	}
	router := setupAvailableModelsRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/45/models", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, []string{"custom-kiro-model"}, collectAvailableModelIDs(resp.Data))
}

func TestAccountHandlerKiroOAuthAvailableModelsFallsBackToDefaultModels(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:          46,
			Name:        "kiro-oauth-defaults",
			Platform:    service.PlatformKiro,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Credentials: map[string]any{},
		},
	}
	router := setupAvailableModelsRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/46/models", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, expectedKiroDefaultModelIDs(), collectAvailableModelIDs(resp.Data))
}

func TestAccountHandlerKiroFreeAvailableModelsUsesLatestFreeModelList(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:          47,
			Name:        "kiro-free-defaults",
			Platform:    service.PlatformKiro,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Credentials: map[string]any{},
			Extra: map[string]any{
				"kiro_subscription_title": "KIRO FREE",
			},
		},
	}
	router := setupAvailableModelsRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/47/models", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, expectedKiroFreeModelIDs(), collectAvailableModelIDs(resp.Data))
}

func TestAccountHandlerGetAvailableModels_KiroDefaultDoesNotFetchLive(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:          49,
			Name:        "kiro-default-no-live",
			Platform:    service.PlatformKiro,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Credentials: map[string]any{},
		},
	}
	live := &availableModelsKiroLiveService{models: []kiro.Model{{ID: "live-only", Object: "model", OwnedBy: "kiro"}}}
	router := setupAvailableModelsRouter(svc, live)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/49/models", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Zero(t, live.calls)

	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, expectedKiroDefaultModelIDs(), collectAvailableModelIDs(resp.Data))
}

func TestAccountHandlerGetAvailableModels_KiroRefreshUsesLiveModels(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:          50,
			Name:        "kiro-refresh-live",
			Platform:    service.PlatformKiro,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Credentials: map[string]any{},
		},
	}
	live := &availableModelsKiroLiveService{models: []kiro.Model{{ID: "claude-sonnet-4.6", Object: "model", OwnedBy: "kiro"}}}
	router := setupAvailableModelsRouter(svc, live)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/50/models?refresh=true", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, live.calls)
	require.NotNil(t, live.account)
	require.Equal(t, int64(50), live.account.ID)

	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, []string{"claude-sonnet-4.6"}, collectAvailableModelIDs(resp.Data))
}

func TestAccountHandlerGetAvailableModels_KiroRefreshReturnsLiveError(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:          51,
			Name:        "kiro-refresh-error",
			Platform:    service.PlatformKiro,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Credentials: map[string]any{},
		},
	}
	live := &availableModelsKiroLiveService{err: errors.New("kiro live fetch failed")}
	router := setupAvailableModelsRouter(svc, live)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/51/models?refresh=true", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, 1, live.calls)
	require.NotEqual(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "kiro live fetch failed")
}

func TestAccountHandlerKiroAPIKeyAvailableModelsFallsBackToDefaultModels(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:          47,
			Name:        "kiro-apikey-defaults",
			Platform:    service.PlatformKiro,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Credentials: map[string]any{},
		},
	}
	router := setupAvailableModelsRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/47/models", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, expectedKiroDefaultModelIDs(), collectAvailableModelIDs(resp.Data))
}

func TestAccountHandlerGetKiroDefaultModelMapping(t *testing.T) {
	router := setupAvailableModelsRouter(newStubAdminService())

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/kiro/default-model-mapping", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data map[string]string `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	want := make(map[string]string)
	for _, id := range (*service.SettingService)(nil).KiroModelIDsForAccount(context.Background(), nil) {
		want[id] = id
	}
	require.Equal(t, want, resp.Data)
}

func TestAccountHandlerGetKiroDefaultModelMappingUsesConfiguredCatalog(t *testing.T) {
	settings := service.NewSettingService(newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyKiroPaidModelIDs: `["claude-sonnet-5.5"]`,
		service.SettingKeyKiroFreeModelIDs: `["auto"]`,
	}), nil)
	handler := &AccountHandler{settingService: settings}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/kiro/default-model-mapping", nil)
	handler.GetKiroDefaultModelMapping(c)
	require.Equal(t, http.StatusOK, writer.Code)
	var resp struct {
		Data map[string]string `json:"data"`
	}
	require.NoError(t, json.Unmarshal(writer.Body.Bytes(), &resp))
	require.Equal(t, map[string]string{"claude-sonnet-5.5": "claude-sonnet-5.5", "auto": "auto"}, resp.Data)
}

func TestAccountHandlerGetKiroDefaultModelMappingReturnsCopy(t *testing.T) {
	mapping := kiroDefaultModelMappingResponse(context.Background(), nil)
	mapping["mutated-model"] = "polluted-upstream"

	fresh := kiroDefaultModelMappingResponse(context.Background(), nil)
	require.NotContains(t, fresh, "mutated-model")
	require.Equal(t, len(fresh)+1, len(mapping))
}

func TestAccountHandlerGetAvailableModels_OpenAIAPIKeyFallsBackToDefaultModels(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:          48,
			Name:        "openai-apikey-defaults",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Credentials: map[string]any{},
		},
	}
	router := setupAvailableModelsRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/48/models", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, openai.DefaultModelIDs(), collectAvailableModelIDs(resp.Data))
}

func TestAccountHandlerGetAvailableModels_OpenAIOAuthPassthroughExplicitMappingWins(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:       43,
			Name:     "openai-oauth-passthrough",
			Platform: service.PlatformOpenAI,
			Type:     service.AccountTypeOAuth,
			Status:   service.StatusActive,
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"gpt-5": "gpt-5.1",
				},
			},
			Extra: map[string]any{
				"openai_passthrough": true,
			},
		},
	}
	router := setupAvailableModelsRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/43/models", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, []string{"gpt-5"}, collectAvailableModelIDs(resp.Data))
}

func TestAccountHandlerGetAvailableModels_OpenAIAPIKeyDefaultsToConcreteGPT56Sol(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:       46,
			Name:     "openai-apikey",
			Platform: service.PlatformOpenAI,
			Type:     service.AccountTypeAPIKey,
			Status:   service.StatusActive,
			Credentials: map[string]any{
				"api_key": "test-key",
			},
		},
	}
	router := setupAvailableModelsRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/46/models", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.NotEmpty(t, resp.Data)
	require.Equal(t, "gpt-5.6-sol", resp.Data[0].ID)
}

func collectAvailableModelIDs(models []struct {
	ID string `json:"id"`
}) []string {
	ids := make([]string, 0, len(models))
	for _, model := range models {
		ids = append(ids, model.ID)
	}
	return ids
}

func expectedKiroDefaultModelIDs() []string {
	models := kiro.DefaultModels()
	ids := make([]string, 0, len(models))
	for _, model := range models {
		ids = append(ids, model.ID)
	}
	return ids
}

func TestAccountHandlerGetAvailableModels_OpenAISparkShadowReturnsMappingModels(t *testing.T) {
	parentID := int64(100)
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:              44,
			Name:            "openai-spark-shadow",
			Platform:        service.PlatformOpenAI,
			Type:            service.AccountTypeOAuth,
			Status:          service.StatusActive,
			ParentAccountID: &parentID,
			QuotaDimension:  service.QuotaDimensionSpark,
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"gpt-5.3-codex-spark": "gpt-5.3-codex-spark",
				},
			},
		},
	}
	router := setupAvailableModelsRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/44/models", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	ids := make([]string, 0, len(resp.Data))
	for _, m := range resp.Data {
		ids = append(ids, m.ID)
	}
	require.ElementsMatch(t, []string{
		"gpt-5.3-codex-spark",
	}, ids, "影子可用模型由 model_mapping 派生（非写死）")
}

func TestAccountHandlerGetAvailableModels_GeminiGoogleOneUsesConservativeCatalog(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:       45,
			Name:     "google-one",
			Platform: service.PlatformGemini,
			Type:     service.AccountTypeOAuth,
			Status:   service.StatusActive,
			Credentials: map[string]any{
				"oauth_type": "google_one",
			},
		},
	}
	router := setupAvailableModelsRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/45/models", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	ids := make([]string, 0, len(resp.Data))
	for _, model := range resp.Data {
		ids = append(ids, model.ID)
	}
	require.ElementsMatch(t, []string{"gemini-2.0-flash", "gemini-2.5-flash", "gemini-2.5-pro"}, ids)
	require.NotContains(t, ids, "gemini-3.5-flash")
	require.NotContains(t, ids, "gemini-2.5-flash-image")
}

func TestAccountHandlerGetAvailableModels_GeminiImageCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name, platform, accountType, requested, mapped, variant, wantModel string
		wantRatios, wantSizes                                              int
	}{
		{"gemini_api", service.PlatformGemini, service.AccountTypeAPIKey, "image-alias", "gemini-3.1-flash-image", "", "gemini-3.1-flash-image", 14, 4},
		{"gemini_service_account", service.PlatformGemini, service.AccountTypeServiceAccount, "image-alias", "gemini-2.5-flash-image", "", "gemini-2.5-flash-image", 10, 0},
		{"gemini_oauth", service.PlatformGemini, service.AccountTypeOAuth, "gemini-3-pro-image", "gemini-2.5-flash-image", "", "gemini-3-pro-image", 10, 3},
		{"antigravity_inherited_api", service.PlatformAntigravity, service.AccountTypeAPIKey, "gemini-3-pro-image", "", "", "gemini-3.1-flash-image", 14, 4},
		{"antigravity_inherited_oauth", service.PlatformAntigravity, service.AccountTypeOAuth, "gemini-3-pro-image", "", "", "gemini-3.1-flash-image", 14, 4},
		{"antigravity_inherited_upstream", service.PlatformAntigravity, service.AccountTypeUpstream, "gemini-3-pro-image", "", "", "gemini-3.1-flash-image", 14, 4},
		{"antigravity_oauth_variant_to_flash25", service.PlatformAntigravity, service.AccountTypeOAuth, "gemini-3-pro-image", "gemini-3-pro-image", "gemini-2.5-flash-image", "gemini-2.5-flash-image", 10, 0},
		{"antigravity_upstream_variant_to_pro", service.PlatformAntigravity, service.AccountTypeUpstream, "gemini-2.5-flash-image", "gemini-2.5-flash-image", "gemini-3-pro-image", "gemini-3-pro-image", 10, 3},
		{"antigravity_api_direct", service.PlatformAntigravity, service.AccountTypeAPIKey, "gemini-3-pro-image", "gemini-3-pro-image", "gemini-2.5-flash-image", "gemini-3-pro-image", 10, 3},
		{"unknown_image_options", service.PlatformAntigravity, service.AccountTypeOAuth, "image-alias", "gemini-3.1-flash-lite-image", "", "gemini-3.1-flash-lite-image", 0, 0},
		{"text_model", service.PlatformGemini, service.AccountTypeAPIKey, "image-alias", "gemini-3.1-flash", "", "", 0, 0},
		{"claude_route", service.PlatformAntigravity, service.AccountTypeOAuth, "image-alias", "claude-sonnet-4-6", "", "", 0, 0},
		{"strict_api_route", service.PlatformAntigravity, service.AccountTypeAPIKey, "image-alias", "GEMINI-3-PRO-IMAGE", "", "", 0, 0},
		{"non_native_route", service.PlatformAntigravity, service.AccountTypeOAuth, "image-alias", "models/gemini-3-pro-image", "", "", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := service.Account{ID: 51, Platform: tc.platform, Type: tc.accountType, Credentials: map[string]any{}}
			if tc.mapped != "" {
				mapping := map[string]any{tc.requested: tc.mapped}
				if tc.variant != "" {
					mapping[tc.requested+"-high"] = tc.variant
				}
				account.Credentials["model_mapping"] = mapping
			}
			adminSvc := &availableModelsAdminService{account: account}
			repo := newSettingHandlerRepoStub(map[string]string{service.SettingKeyAntigravityModelIDs: `["gemini-3-pro-image"]`})
			upstream := &syncUpstreamHTTPUpstream{err: errors.New("unexpected upstream request")}
			handler := &AccountHandler{adminService: adminSvc, settingService: service.NewSettingService(repo, nil), accountTestService: service.NewAccountTestService(nil, nil, nil, nil, nil, upstream, &config.Config{}, nil, nil)}
			router := gin.New()
			router.GET("/accounts/:id/models", handler.GetAvailableModels)
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/accounts/51/models", nil))
			require.Equal(t, http.StatusOK, recorder.Code)
			var body struct {
				Data []map[string]any `json:"data"`
			}
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
			var item map[string]any
			for _, candidate := range body.Data {
				if candidate["id"] == tc.requested {
					item = candidate
				}
			}
			require.NotNil(t, item)
			require.Equal(t, "model", item["type"])
			require.NotEmpty(t, item["display_name"])
			require.Contains(t, item, "created_at")
			if tc.wantModel == "" {
				require.NotContains(t, item, "gemini_image_capabilities")
			} else {
				capabilities := item["gemini_image_capabilities"].(map[string]any)
				require.Equal(t, tc.wantModel, capabilities["model_id"])
				require.Len(t, capabilities["aspect_ratios"], tc.wantRatios)
				require.Len(t, capabilities["image_sizes"], tc.wantSizes)
				require.IsType(t, []any{}, capabilities["aspect_ratios"])
				require.IsType(t, []any{}, capabilities["image_sizes"])
			}
			require.Zero(t, upstream.calls)
			require.Zero(t, repo.setMultipleCalls)
		})
	}
}

func TestAccountHandlerGetAvailableModels_GeminiImageCapabilitiesRefresh(t *testing.T) {
	const requested = "gemini-3-pro-image"
	adminSvc := &availableModelsAdminService{account: service.Account{ID: 51, Platform: service.PlatformAntigravity, Type: service.AccountTypeOAuth}}
	repo := newSettingHandlerRepoStub(map[string]string{service.SettingKeyAntigravityModelIDs: `["gemini-3-pro-image"]`})
	handler := &AccountHandler{adminService: adminSvc, settingService: service.NewSettingService(repo, nil)}
	router := gin.New()
	router.GET("/accounts/:id/models", handler.GetAvailableModels)
	for _, tc := range []struct {
		query, target, want string
		sizes               int
	}{
		{"", "", "gemini-3.1-flash-image", 4},
		{"?refresh=true", "gemini-2.5-flash-image", "gemini-2.5-flash-image", 0},
		{"?refresh=true", "gemini-3-pro-image-high", "gemini-3-pro-image-high", 3},
	} {
		if tc.target != "" {
			adminSvc.account.Credentials = map[string]any{"model_mapping": map[string]any{requested: requested, requested + "-high": tc.target}}
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/accounts/51/models"+tc.query, nil))
		require.Equal(t, http.StatusOK, recorder.Code)
		var body struct {
			Data []accountTestAvailableModelItem `json:"data"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
		require.Len(t, body.Data, 1)
		require.Equal(t, requested, body.Data[0].ID)
		require.NotNil(t, body.Data[0].GeminiImageCapabilities)
		require.Equal(t, tc.want, body.Data[0].GeminiImageCapabilities.ModelID)
		require.Len(t, body.Data[0].GeminiImageCapabilities.ImageSizes, tc.sizes)
	}
}

func TestAccountHandlerGetAvailableModels_Antigravity(t *testing.T) {
	defaults := antigravity.DefaultModels()
	known := defaults[0]
	custom := antigravity.ClaudeModel{ID: "hydrogen-override", Type: "model", DisplayName: "hydrogen-override"}
	cases := []struct {
		name        string
		credentials map[string]any
		directory   []string
		want        []antigravity.ClaudeModel
		wantStatus  int
	}{
		{name: "nil credentials", want: defaults},
		{name: "missing mapping", credentials: map[string]any{}, want: defaults},
		{name: "empty JSON mapping", credentials: map[string]any{"model_mapping": map[string]any{}}, want: defaults},
		{name: "empty string mapping", credentials: map[string]any{"model_mapping": map[string]string{}}, want: defaults},
		{name: "invalid nonempty mapping fails closed", credentials: map[string]any{"model_mapping": map[string]any{" ": "upstream-model"}}, directory: []string{known.ID}, wantStatus: http.StatusInternalServerError},
		{name: "wildcard supports concrete directory entries", credentials: map[string]any{"model_mapping": map[string]any{"claude-*": "claude-sonnet-4-6", "gemini-3*": "gemini-3-flash"}}, directory: []string{known.ID}, want: []antigravity.ClaudeModel{known}},
		{name: "JSON mapping keys and metadata skips wildcards", credentials: map[string]any{"model_mapping": map[string]any{
			known.ID: known.ID, custom.ID: "upstream-model", "claude-*": "claude-sonnet-4-6",
		}}, directory: []string{known.ID}, want: []antigravity.ClaudeModel{custom, known}},
		{name: "string mapping follows effective account capability", credentials: map[string]any{"model_mapping": map[string]string{
			known.ID: known.ID, custom.ID: "upstream-model", "gemini-*": "gemini-3-flash",
		}}, directory: []string{known.ID}, want: []antigravity.ClaudeModel{custom, known}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, accountType := range []string{service.AccountTypeOAuth, service.AccountTypeAPIKey} {
				t.Run(accountType, func(t *testing.T) {
					svc := &availableModelsAdminService{
						stubAdminService: newStubAdminService(),
						account:          service.Account{ID: 51, Platform: service.PlatformAntigravity, Type: accountType, Credentials: tc.credentials},
					}
					handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
					if tc.directory != nil {
						encoded, err := json.Marshal(tc.directory)
						require.NoError(t, err)
						handler.SetSettingService(service.NewSettingService(newSettingHandlerRepoStub(map[string]string{service.SettingKeyAntigravityModelIDs: string(encoded)}), nil))
					}
					router := gin.New()
					router.GET("/api/v1/admin/accounts/:id/models", handler.GetAvailableModels)
					rec := httptest.NewRecorder()
					router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/51/models", nil))
					if tc.wantStatus != 0 {
						require.Equal(t, tc.wantStatus, rec.Code)
						return
					}
					require.Equal(t, http.StatusOK, rec.Code)
					var resp struct {
						Data []antigravity.ClaudeModel `json:"data"`
					}
					require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
					require.ElementsMatch(t, tc.want, resp.Data)
				})
			}
		})
	}
}

func TestAccountHandlerGetAvailableModels_AntigravityRefreshReturnsCandidates(t *testing.T) {
	for _, tc := range []struct{ accountType, plan, model string }{
		{service.AccountTypeOAuth, "Free", "free-model"},
		{service.AccountTypeAPIKey, "Pro", "paid-model"},
	} {
		t.Run(tc.accountType, func(t *testing.T) {
			mapping := map[string]any{"saved-alias": "upstream-model"}
			svc := &availableModelsAdminService{account: service.Account{
				ID: 51, Platform: service.PlatformAntigravity, Type: tc.accountType,
				Credentials: map[string]any{"plan_type": tc.plan, "model_mapping": mapping},
			}}
			repo := newSettingHandlerRepoStub(map[string]string{
				service.SettingKeyAntigravityModelIDs:     `["shared-model"]`,
				service.SettingKeyAntigravityFreeModelIDs: `["free-model"]`,
				service.SettingKeyAntigravityPaidModelIDs: `["paid-model"]`,
			})
			upstream := &syncUpstreamHTTPUpstream{err: errors.New("unexpected upstream request")}
			testSvc := service.NewAccountTestService(nil, nil, nil, nil, nil, upstream, &config.Config{}, nil, nil)
			handler := &AccountHandler{adminService: svc, settingService: service.NewSettingService(repo, nil), accountTestService: testSvc}
			router := gin.New()
			router.GET("/accounts/:id/models", handler.GetAvailableModels)
			for _, query := range []string{"", "?refresh=true", ""} {
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/accounts/51/models"+query, nil))
				require.Equal(t, http.StatusOK, rec.Code)
				var body struct {
					Data []availableModelItem `json:"data"`
				}
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
				model := "saved-alias"
				if query != "" {
					model = tc.model
				}
				require.Equal(t, []availableModelItem{{ID: model, Type: "model", DisplayName: model}}, body.Data)
			}
			require.Equal(t, map[string]any{"saved-alias": "upstream-model"}, svc.account.Credentials["model_mapping"])
			require.Zero(t, upstream.calls)
			require.Zero(t, repo.setMultipleCalls)

			repo.values[service.SettingKeyAntigravityFreeModelIDs] = `[]`
			repo.values[service.SettingKeyAntigravityPaidModelIDs] = `[]`
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/accounts/51/models?refresh=true", nil))
			require.Equal(t, http.StatusOK, rec.Code)
			var emptyBody struct {
				Data json.RawMessage `json:"data"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &emptyBody))
			require.JSONEq(t, `[]`, string(emptyBody.Data))

			repo.getMultipleErr = errors.New("settings unavailable")
			rec = httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/accounts/51/models?refresh=true", nil))
			require.Equal(t, http.StatusInternalServerError, rec.Code)
			require.Contains(t, rec.Body.String(), "settings unavailable")
		})
	}
}

func TestAccountHandlerSyncUpstreamModels_ConfigErrorReturnsBadRequest(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:       44,
			Name:     "openai-apikey-missing-key",
			Platform: service.PlatformOpenAI,
			Type:     service.AccountTypeAPIKey,
			Status:   service.StatusActive,
			Credentials: map[string]any{
				"base_url": "https://openai.example.com/v1",
			},
		},
	}
	router := setupSyncUpstreamModelsRouter(svc, &syncUpstreamHTTPUpstream{})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/44/models/sync-upstream", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "No OpenAI API key is available")
}

func TestAccountHandlerSyncUpstreamModelsReturnsCapabilityMetadata(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID: 48, Name: "custom-openai", Platform: service.PlatformOpenAI,
			Type: service.AccountTypeAPIKey, Status: service.StatusActive,
			Credentials: map[string]any{"api_key": "key", "base_url": "https://provider.example/v1"},
		},
	}
	upstream := &syncUpstreamHTTPUpstream{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"models":[{
			"id":"custom-thinking-model",
			"reasoning":true,
			"default_reasoning_level":"high",
			"supported_reasoning_levels":["low","high"],
			"input_modalities":["text","image"],
			"context_window":256000
		}]}`)),
	}}
	router := setupSyncUpstreamModelsRouter(svc, upstream)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/48/models/sync-upstream", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Data service.UpstreamModelCatalog `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, []string{"custom-thinking-model"}, resp.Data.Models)
	metadata := resp.Data.Metadata["custom-thinking-model"]
	require.NotNil(t, metadata.Reasoning)
	require.True(t, *metadata.Reasoning)
	require.Equal(t, []string{"low", "high"}, metadata.SupportedReasoningLevels)
	require.Equal(t, []string{"text", "image"}, metadata.InputModalities)
}

// Scenario: 创建账号 preview 将具体 mapping 传给 404/405 配置回退。
func TestAccountHandlerSyncUpstreamModelsPreviewUsesProvidedModelMapping(t *testing.T) {
	upstream := &syncUpstreamHTTPUpstream{responses: []*http.Response{
		{
			StatusCode: http.StatusNotFound,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":"not found"}`)),
		},
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{
				"configured-provider": {
					"api": "https://provider.example/v1",
					"models": {
						"glm-5.3": {
							"id": "glm-5.3",
							"reasoning": true,
							"reasoning_options": [{"type":"effort","values":["low","high"]}],
							"modalities": {"input":["text"],"output":["text"]},
							"limit": {"context":1000000,"output":131072}
						}
					}
				}
			}`)),
		},
	}}
	router := setupSyncUpstreamModelsRouter(newStubAdminService(), upstream)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/admin/accounts/models/sync-upstream-preview",
		strings.NewReader(`{
			"platform":"openai",
			"type":"apikey",
			"base_url":"https://provider.example/v1",
			"api_key":"key",
			"model_mapping":{"public-glm":"glm-5.3"}
		}`),
	)
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Data service.UpstreamModelCatalog `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, []string{"glm-5.3"}, resp.Data.Models)
	require.Equal(t, []string{"low", "high"}, resp.Data.Metadata["glm-5.3"].SupportedReasoningLevels)
}

func TestAccountHandlerSyncUpstreamModels_UpstreamErrorDoesNotExposeBody(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:       45,
			Name:     "openai-apikey-upstream-error",
			Platform: service.PlatformOpenAI,
			Type:     service.AccountTypeAPIKey,
			Status:   service.StatusActive,
			Credentials: map[string]any{
				"api_key":  "openai-key",
				"base_url": "https://openai.example.com/v1",
			},
		},
	}
	upstream := &syncUpstreamHTTPUpstream{resp: &http.Response{
		StatusCode: http.StatusBadGateway,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":"SECRET_TOKEN should not be exposed"}`)),
	}}
	router := setupSyncUpstreamModelsRouter(svc, upstream)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/45/models/sync-upstream", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Contains(t, rec.Body.String(), "Upstream model list request failed with HTTP 502")
	require.NotContains(t, rec.Body.String(), "SECRET_TOKEN")
}

// Scenario: 能力补全失败显示部分成功。
func TestAccountHandlerSyncUpstreamModels_MetadataEnrichmentFailureReturnsWarning(t *testing.T) {
	svc := &availableModelsAdminService{
		stubAdminService: newStubAdminService(),
		account: service.Account{
			ID:       46,
			Name:     "opencode-id-only-model-list",
			Platform: service.PlatformOpenAI,
			Type:     service.AccountTypeAPIKey,
			Status:   service.StatusActive,
			Credentials: map[string]any{
				"api_key":  "opencode-key",
				"base_url": "https://opencode.ai/zen/v1",
			},
		},
	}
	upstream := &syncUpstreamHTTPUpstream{responses: []*http.Response{
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"data":[{"id":"x-preview-f-free"}]}`)),
		},
		{
			StatusCode: http.StatusBadGateway,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":"registry unavailable"}`)),
		},
	}}
	router := setupSyncUpstreamModelsRouter(svc, upstream)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/46/models/sync-upstream", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Data struct {
			Models   []string `json:"models"`
			Warnings []struct {
				Code string `json:"code"`
			} `json:"warnings"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, []string{"x-preview-f-free"}, resp.Data.Models)
	require.Len(t, resp.Data.Warnings, 1)
	require.Equal(t, "upstream_model_metadata_incomplete", resp.Data.Warnings[0].Code)
}

func TestAccountHandlerGetAvailableModels_TypeSafeOnlyReturnsJev(t *testing.T) {
	for _, credentials := range []map[string]any{
		{"api_key": "ts-secret"},
		{"api_key": "ts-secret", "model_mapping": map[string]any{"jev-latest": "jev-latest"}},
	} {
		svc := &availableModelsAdminService{
			stubAdminService: newStubAdminService(),
			account: service.Account{
				ID:          46,
				Name:        "typesafe",
				Platform:    service.PlatformTypeSafe,
				Type:        service.AccountTypeAPIKey,
				Status:      service.StatusActive,
				Credentials: credentials,
			},
		}
		router := setupAvailableModelsRouter(svc)

		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/46/models", nil))
		require.Equal(t, http.StatusOK, rec.Code)

		var resp struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.Data, 1)
		require.Equal(t, "jev-latest", resp.Data[0].ID)
	}
}

func expectedKiroFreeModelIDs() []string {
	return []string{
		"auto",
		"claude-sonnet-4.5",
		"claude-sonnet-4",
		"claude-haiku-4.5",
		"deepseek-3.2",
		"minimax-m2.5",
		"minimax-m2.1",
		"glm-5",
		"qwen3-coder-next",
	}
}
