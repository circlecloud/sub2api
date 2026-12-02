package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAntigravityRequestModeBatchModelIntersection(t *testing.T) {
	for _, order := range []string{"1,2", "2,1"} {
		admin := &batchAvailableModelsAdminService{stubAdminService: newStubAdminService(), projectionAccounts: []*service.Account{
			{ID: 1, Platform: service.PlatformAntigravity, Type: service.AccountTypeOAuth},
			{ID: 2, Platform: service.PlatformAntigravity, Type: service.AccountTypeOAuth, Extra: map[string]any{service.AntigravityRequestModeExtraKey: "ide"}},
		}}
		handler := NewAccountHandler(admin, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		settings := newSettingHandlerRepoStub(map[string]string{service.SettingKeyAntigravityModelIDs: `["gemini-4-hydrogen-low","gemini-4-neon-high"]`})
		handler.SetSettingService(service.NewSettingService(settings, nil))
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"account_ids":[`+order+`]}`))
		ctx.Request.Header.Set("Content-Type", "application/json")
		handler.GetBatchAvailableModels(ctx)
		require.Equal(t, http.StatusOK, recorder.Code)
		var response struct {
			Data batchAvailableModelsResponse `json:"data"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
		require.Equal(t, 2, response.Data.SignatureCount)
		require.Len(t, response.Data.Models, 2)
		require.Equal(t, "gemini-4-hydrogen-low", response.Data.Models[0].ID)
		require.Equal(t, "gemini-4-neon-high", response.Data.Models[1].ID)
	}
}

func TestAntigravityRequestModeAdminCatalogAndRefresh(t *testing.T) {
	for _, mode := range []string{"default", "ide"} {
		for _, refresh := range []string{"false", "true"} {
			t.Run(mode+"/refresh="+refresh, func(t *testing.T) {
				handler := NewAccountHandler(newStubAdminService(), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
				repo := newSettingHandlerRepoStub(map[string]string{service.SettingKeyAntigravityModelIDs: `["gemini-4-hydrogen-low","gemini-4-neon-high"]`})
				handler.SetSettingService(service.NewSettingService(repo, nil))
				account := &service.Account{ID: 1, Platform: service.PlatformAntigravity, Type: service.AccountTypeOAuth, Credentials: map[string]any{"model_mapping": map[string]any{"saved-alias": "gemini-4-hydrogen-low"}}, Extra: map[string]any{service.AntigravityRequestModeExtraKey: mode}}
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodGet, "/?refresh="+refresh, nil)
				handler.respondAvailableModels(ctx, account)
				require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
				var response struct {
					Data []accountTestAvailableModelItem `json:"data"`
				}
				require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
				ids := make([]string, len(response.Data))
				for i, model := range response.Data {
					ids[i] = model.ID
				}
				if refresh == "true" {
					require.Equal(t, []string{"gemini-4-hydrogen-low", "gemini-4-neon-high"}, ids)
				} else {
					require.Equal(t, []string{"saved-alias"}, ids)
				}
				require.Equal(t, map[string]any{"saved-alias": "gemini-4-hydrogen-low"}, account.Credentials["model_mapping"])
			})
		}
	}
}

func TestAntigravityRequestModeOAuthAPIValidation(t *testing.T) {
	legacy := service.NewAntigravityOAuthService(nil)
	defer legacy.Stop()
	ide := service.NewAntigravityIDEOAuthService(legacy, service.NewAntigravityIDEManagement(), nil)
	handler := NewAntigravityOAuthHandler(legacy)
	handler.SetIDEOAuthService(ide)
	for _, test := range []struct {
		handler gin.HandlerFunc
		body    string
	}{
		{handler.GenerateAuthURL, `{"request_mode":"unknown"}`},
		{handler.ExchangeCode, `{"request_mode":"unknown","session_id":"id","state":"state","code":"code"}`},
		{handler.RefreshToken, `{"request_mode":"unknown","refresh_token":"token"}`},
	} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(test.body))
		ctx.Request.Header.Set("Content-Type", "application/json")
		test.handler(ctx)
		require.Equal(t, http.StatusBadRequest, recorder.Code)
	}
	for _, mode := range []string{"", "default", "ide"} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"request_mode":"`+mode+`"}`))
		ctx.Request.Header.Set("Content-Type", "application/json")
		handler.GenerateAuthURL(ctx)
		require.Equal(t, http.StatusOK, recorder.Code)
		var response struct {
			Data service.AntigravityAuthURLResult `json:"data"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
		require.NotEmpty(t, response.Data.SessionID)
	}
	defaultSession, err := legacy.GenerateAuthURL(context.Background(), nil)
	require.NoError(t, err)
	ideSession, err := ide.GenerateAuthURL(context.Background(), nil)
	require.NoError(t, err)
	for _, test := range []struct {
		session *service.AntigravityAuthURLResult
		mode    string
	}{{defaultSession, "ide"}, {ideSession, "default"}} {
		body, _ := json.Marshal(map[string]any{"session_id": test.session.SessionID, "state": test.session.State, "code": "code", "request_mode": test.mode})
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
		ctx.Request.Header.Set("Content-Type", "application/json")
		handler.ExchangeCode(ctx)
		require.Equal(t, http.StatusBadRequest, recorder.Code)
	}
}
