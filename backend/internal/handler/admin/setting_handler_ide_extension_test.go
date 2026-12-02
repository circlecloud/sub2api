package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSettingHandlerIDEExtensionSettings_GetDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	h := &SettingHandler{settingService: service.NewSettingService(repo, nil)}
	r := gin.New()
	r.GET("/ide-extension", h.GetIDEExtensionSettings)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ide-extension", nil)
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"code":0,"message":"success","data":{"block_upstream_events":false,"event_user_agent_keywords":["NarraFork"]}}`, rec.Body.String())
}

func TestSettingHandlerIDEExtensionSettings_UpdateOnlyWritesIDEExtensionKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{"unrelated": "keep"})
	h := &SettingHandler{settingService: service.NewSettingService(repo, nil)}
	r := gin.New()
	r.PUT("/ide-extension", h.UpdateIDEExtensionSettings)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/ide-extension", bytes.NewBufferString(`{"event_user_agent_keywords":[" NarraFork ","myIDE","narrafork",""]}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"code":0,"message":"success","data":{"block_upstream_events":false,"event_user_agent_keywords":["NarraFork","myIDE"]}}`, rec.Body.String())

	var persisted []string
	require.NoError(t, json.Unmarshal([]byte(repo.values[service.SettingKeyIDEExtensionEventUserAgentKeywords]), &persisted))
	require.Equal(t, []string{"NarraFork", "myIDE"}, persisted)
	require.Equal(t, map[string]string{
		"unrelated": service.SettingKeyIDEExtensionEventUserAgentKeywords[:0] + "keep",
		service.SettingKeyIDEExtensionEventUserAgentKeywords: `["NarraFork","myIDE"]`,
	}, repo.values)
	require.Equal(t, 0, repo.setMultipleCalls, "PUT /ide-extension must use the single-key write path")
}

func TestSettingHandlerIDEExtensionSettings_UpdateRejectsInvalidJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	h := &SettingHandler{settingService: service.NewSettingService(repo, nil)}
	r := gin.New()
	r.PUT("/ide-extension", h.UpdateIDEExtensionSettings)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/ide-extension", bytes.NewBufferString(`{"event_user_agent_keywords":`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.NotEqual(t, 0, resp.Code)
}
