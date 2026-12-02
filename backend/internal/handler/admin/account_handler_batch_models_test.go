package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type batchAvailableModelsAdminService struct {
	*stubAdminService
	projectionAccounts         []*service.Account
	projectionCalls            int
	heavyGetAccountsByIDsCalls int
}

func (s *batchAvailableModelsAdminService) GetAccountsByIDs(ctx context.Context, ids []int64) ([]*service.Account, error) {
	s.heavyGetAccountsByIDsCalls++
	return s.stubAdminService.GetAccountsByIDs(ctx, ids)
}

func (s *batchAvailableModelsAdminService) GetAccountsModelProjectionByIDs(_ context.Context, ids []int64) ([]*service.Account, error) {
	s.projectionCalls++
	out := make([]*service.Account, 0, len(ids))
	for _, id := range ids {
		for _, account := range s.projectionAccounts {
			if account != nil && account.ID == id {
				copyAccount := *account
				out = append(out, &copyAccount)
				break
			}
		}
	}
	return out, nil
}

func TestAccountHandlerGetBatchAvailableModels_AntigravityEffectiveAccountIntersection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &batchAvailableModelsAdminService{stubAdminService: newStubAdminService(), projectionAccounts: []*service.Account{
		{ID: 1, Platform: service.PlatformAntigravity, Credentials: map[string]any{"model_mapping": map[string]any{"common-*": "gemini-3-flash", "a-only": "gemini-3-flash", "hydrogen-override": "hydrogen-override"}}},
		{ID: 2, Platform: service.PlatformAntigravity, Type: service.AccountTypeOAuth, Extra: map[string]any{service.AntigravityRequestModeExtraKey: "ide"}, Credentials: map[string]any{"model_mapping": map[string]any{"common-alpha": "gemini-3-flash", "b-only": "gemini-3-flash", "hydrogen-override": "hydrogen-override"}}},
	}}
	repo := newSettingHandlerRepoStub(map[string]string{service.SettingKeyAntigravityModelIDs: `["common-alpha","common-beta","a-only","b-only","unsupported"]`})
	settings := service.NewSettingService(repo, nil)
	h := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetSettingService(settings)
	read := func() batchAvailableModelsResponse {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/models/batch", strings.NewReader(`{"account_ids":[1,2]}`))
		c.Request.Header.Set("Content-Type", "application/json")
		h.GetBatchAvailableModels(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body struct {
			Data batchAvailableModelsResponse `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		return body.Data
	}
	first := read()
	require.Equal(t, 2, first.SignatureCount)
	require.Len(t, first.RepresentativeAccounts, 2)
	hydrogen := availableModelItem{ID: "hydrogen-override", Type: "model", DisplayName: "hydrogen-override"}
	require.Equal(t, []availableModelItem{{ID: "common-alpha", Type: "model", DisplayName: "common-alpha"}, hydrogen}, first.Models)
	ids := []string{"unsupported"}
	_, err := settings.UpdateGoogleSettings(context.Background(), &service.GoogleSettingsPatch{AntigravityModelIDs: &ids})
	require.NoError(t, err)
	second := read()
	require.Equal(t, 2, second.SignatureCount)
	require.Equal(t, []availableModelItem{hydrogen}, second.Models)
	repo.getMultipleErr = errors.New("directory unavailable")
	require.Equal(t, []availableModelItem{hydrogen}, read().Models)
	svc.projectionAccounts[0].Credentials = nil
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/models/batch", strings.NewReader(`{"account_ids":[1,2]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	h.GetBatchAvailableModels(c)
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Contains(t, rec.Body.String(), "directory unavailable")
}

func TestAccountHandlerGetBatchAvailableModels_AntigravitySeparatesInheritedTiers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &batchAvailableModelsAdminService{stubAdminService: newStubAdminService(), projectionAccounts: []*service.Account{
		{ID: 1, Platform: service.PlatformAntigravity, Credentials: map[string]any{"plan_type": "Free"}},
		{ID: 2, Platform: service.PlatformAntigravity, Credentials: map[string]any{"plan_type": "Pro"}},
	}}
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyAntigravityModelIDs:     `["public-only"]`,
		service.SettingKeyAntigravityFreeModelIDs: `["shared","free-only"]`,
		service.SettingKeyAntigravityPaidModelIDs: `["shared","paid-only"]`,
	})
	h := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetSettingService(service.NewSettingService(repo, nil))
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/models/batch", strings.NewReader(`{"account_ids":[1,2]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	h.GetBatchAvailableModels(c)
	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Data batchAvailableModelsResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, 2, body.Data.SignatureCount)
	require.Equal(t, []availableModelItem{{ID: "shared", Type: "model", DisplayName: "shared"}}, body.Data.Models)
}

func TestAccountHandlerGetBatchAvailableModels_OpenAIAPIKeyDefaultsShareSignature(t *testing.T) {
	gin.SetMode(gin.TestMode)

	svc := &batchAvailableModelsAdminService{
		stubAdminService: newStubAdminService(),
		projectionAccounts: []*service.Account{
			{
				ID:          101,
				Name:        "openai-apikey-a",
				Platform:    service.PlatformOpenAI,
				Type:        service.AccountTypeAPIKey,
				Credentials: map[string]any{},
			},
			{
				ID:          202,
				Name:        "openai-apikey-b",
				Platform:    service.PlatformOpenAI,
				Type:        service.AccountTypeAPIKey,
				Credentials: map[string]any{},
			},
		},
	}

	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	method := reflect.ValueOf(handler).MethodByName("GetBatchAvailableModels")
	require.True(t, method.IsValid(), "AccountHandler should expose GetBatchAvailableModels")

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/models/batch", bytes.NewReader([]byte(`{"account_ids":[101,202]}`)))
	ctx.Request.Header.Set("Content-Type", "application/json")

	method.Call([]reflect.Value{reflect.ValueOf(ctx)})

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, svc.projectionCalls)
	require.Zero(t, svc.heavyGetAccountsByIDsCalls)

	var resp struct {
		Data struct {
			Count          int `json:"count"`
			SignatureCount int `json:"signature_count"`
			Models         []struct {
				ID string `json:"id"`
			} `json:"models"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 2, resp.Data.Count)
	require.Equal(t, 1, resp.Data.SignatureCount)
	require.Equal(t, openai.DefaultModelIDs(), collectAvailableModelIDs(resp.Data.Models))
}

func TestAccountHandlerGetBatchAvailableModels_OpenAIWebUsesImageCatalog(t *testing.T) {
	gin.SetMode(gin.TestMode)

	svc := &batchAvailableModelsAdminService{
		stubAdminService: newStubAdminService(),
		projectionAccounts: []*service.Account{
			{
				ID:          909,
				Name:        "web-images",
				Platform:    service.PlatformOpenAI,
				Type:        service.AccountTypeWeb,
				Credentials: map[string]any{},
			},
		},
	}

	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	method := reflect.ValueOf(handler).MethodByName("GetBatchAvailableModels")
	require.True(t, method.IsValid(), "AccountHandler should expose GetBatchAvailableModels")

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/models/batch", bytes.NewReader([]byte(`{"account_ids":[909]}`)))
	ctx.Request.Header.Set("Content-Type", "application/json")

	method.Call([]reflect.Value{reflect.ValueOf(ctx)})

	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Data struct {
			Models []struct {
				ID string `json:"id"`
			} `json:"models"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	ids := collectAvailableModelIDs(resp.Data.Models)
	require.Equal(t, []string{"gpt-image-2", "gpt-image-2.5"}, ids)
	require.NotContains(t, ids, "gpt-5.5")
}

func TestAccountHandlerGetBatchAvailableModels_KiroFreeSignatureUsesLatestFreeModelList(t *testing.T) {
	gin.SetMode(gin.TestMode)

	svc := &batchAvailableModelsAdminService{
		stubAdminService: newStubAdminService(),
		projectionAccounts: []*service.Account{
			{
				ID:          303,
				Name:        "kiro-free-a",
				Platform:    service.PlatformKiro,
				Type:        service.AccountTypeOAuth,
				Credentials: map[string]any{},
				Extra: map[string]any{
					"kiro_subscription_title": "KIRO FREE",
				},
			},
			{
				ID:          404,
				Name:        "kiro-free-b",
				Platform:    service.PlatformKiro,
				Type:        service.AccountTypeOAuth,
				Credentials: map[string]any{},
				Extra: map[string]any{
					"kiro_subscription_title": "KIRO FREE",
				},
			},
		},
	}

	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	method := reflect.ValueOf(handler).MethodByName("GetBatchAvailableModels")
	require.True(t, method.IsValid(), "AccountHandler should expose GetBatchAvailableModels")

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/models/batch", bytes.NewReader([]byte(`{"account_ids":[303,404]}`)))
	ctx.Request.Header.Set("Content-Type", "application/json")

	method.Call([]reflect.Value{reflect.ValueOf(ctx)})

	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data struct {
			Count          int `json:"count"`
			SignatureCount int `json:"signature_count"`
			Models         []struct {
				ID string `json:"id"`
			} `json:"models"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 2, resp.Data.Count)
	require.Equal(t, 1, resp.Data.SignatureCount)
	require.Equal(t, expectedKiroFreeModelIDs(), collectAvailableModelIDs(resp.Data.Models))
}

func TestAccountHandlerGetBatchAvailableModels_KiroFreeAndPaidUseSeparateSignatures(t *testing.T) {
	gin.SetMode(gin.TestMode)

	svc := &batchAvailableModelsAdminService{
		stubAdminService: newStubAdminService(),
		projectionAccounts: []*service.Account{
			{
				ID:          505,
				Name:        "kiro-power",
				Platform:    service.PlatformKiro,
				Type:        service.AccountTypeOAuth,
				Credentials: map[string]any{},
				Extra: map[string]any{
					"kiro_subscription_title": "KIRO POWER",
				},
			},
			{
				ID:          606,
				Name:        "kiro-free",
				Platform:    service.PlatformKiro,
				Type:        service.AccountTypeOAuth,
				Credentials: map[string]any{},
				Extra: map[string]any{
					"kiro_subscription_title": "KIRO FREE",
				},
			},
		},
	}

	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	method := reflect.ValueOf(handler).MethodByName("GetBatchAvailableModels")
	require.True(t, method.IsValid(), "AccountHandler should expose GetBatchAvailableModels")

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/models/batch", bytes.NewReader([]byte(`{"account_ids":[505,606]}`)))
	ctx.Request.Header.Set("Content-Type", "application/json")

	method.Call([]reflect.Value{reflect.ValueOf(ctx)})

	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data struct {
			SignatureCount int `json:"signature_count"`
			Models         []struct {
				ID string `json:"id"`
			} `json:"models"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 2, resp.Data.SignatureCount)
	ids := collectAvailableModelIDs(resp.Data.Models)
	require.NotContains(t, ids, "claude-opus-4-7")
	require.Contains(t, ids, "claude-sonnet-4")
}

func TestAccountHandlerGetBatchAvailableModels_UsesProjectionAndIntersectsSignatures(t *testing.T) {
	gin.SetMode(gin.TestMode)

	svc := &batchAvailableModelsAdminService{
		stubAdminService: newStubAdminService(),
		projectionAccounts: []*service.Account{
			{
				ID:       11,
				Name:     "openai-oauth-a",
				Platform: service.PlatformOpenAI,
				Type:     service.AccountTypeOAuth,
				Credentials: map[string]any{
					"model_mapping": map[string]any{
						"gpt-5.4": "gpt-5.4",
					},
				},
			},
			{
				ID:       22,
				Name:     "openai-oauth-b",
				Platform: service.PlatformOpenAI,
				Type:     service.AccountTypeOAuth,
				Credentials: map[string]any{
					"model_mapping": map[string]any{
						"gpt-5.4": "gpt-5.4",
					},
				},
			},
			{
				ID:       33,
				Name:     "openai-passthrough-a",
				Platform: service.PlatformOpenAI,
				Type:     service.AccountTypeOAuth,
				Credentials: map[string]any{
					"model_mapping": map[string]any{
						"gpt-5.4": "gpt-5.4",
					},
				},
				Extra: map[string]any{
					"openai_passthrough": true,
				},
			},
		},
	}

	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	method := reflect.ValueOf(handler).MethodByName("GetBatchAvailableModels")
	require.True(t, method.IsValid(), "AccountHandler should expose GetBatchAvailableModels")

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/models/batch", bytes.NewReader([]byte(`{"account_ids":[11,22,33]}`)))
	ctx.Request.Header.Set("Content-Type", "application/json")

	method.Call([]reflect.Value{reflect.ValueOf(ctx)})

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, svc.projectionCalls)
	require.Zero(t, svc.heavyGetAccountsByIDsCalls)

	var resp struct {
		Data struct {
			Count          int `json:"count"`
			SignatureCount int `json:"signature_count"`
			Models         []struct {
				ID string `json:"id"`
			} `json:"models"`
			RepresentativeAccounts []struct {
				ID       int64  `json:"id"`
				Name     string `json:"name"`
				Platform string `json:"platform"`
				Type     string `json:"type"`
			} `json:"representative_accounts"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 3, resp.Data.Count)
	require.Equal(t, 2, resp.Data.SignatureCount)
	require.Len(t, resp.Data.Models, 1)
	require.Equal(t, "gpt-5.4", resp.Data.Models[0].ID)
	require.Len(t, resp.Data.RepresentativeAccounts, 2)
	require.Equal(t, int64(11), resp.Data.RepresentativeAccounts[0].ID)
	require.Equal(t, "openai-oauth-a", resp.Data.RepresentativeAccounts[0].Name)
	require.Equal(t, service.PlatformOpenAI, resp.Data.RepresentativeAccounts[0].Platform)
	require.Equal(t, service.AccountTypeOAuth, resp.Data.RepresentativeAccounts[0].Type)
	require.Equal(t, int64(33), resp.Data.RepresentativeAccounts[1].ID)
	require.Equal(t, "openai-passthrough-a", resp.Data.RepresentativeAccounts[1].Name)
}
