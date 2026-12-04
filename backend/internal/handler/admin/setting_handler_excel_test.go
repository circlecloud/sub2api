package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSettingHandler_ExcelDashboardCaptureSettings(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const path = "/api/v1/admin/settings/openai"
	repo := newSettingHandlerRepoStub(map[string]string{})
	newRouter := func(settings *service.SettingService) *gin.Engine {
		h := NewSettingHandler(settings, nil, nil, nil, nil, nil)
		router := gin.New()
		router.GET(path, h.GetOpenAISettings)
		router.PUT(path, h.UpdateOpenAISettings)
		return router
	}
	settings := service.NewSettingService(repo, &config.Config{})
	router := newRouter(settings)
	request := func(method, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, status, w.Code, w.Body.String())
		return w
	}
	assertGates := func(w *httptest.ResponseRecorder, text, image bool) {
		t.Helper()
		var result struct {
			Data struct {
				Text  *bool `json:"openai_excel_capture_text_enabled"`
				Image *bool `json:"openai_excel_capture_image_enabled"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
		require.Equal(t, &text, result.Data.Text)
		require.Equal(t, &image, result.Data.Image)
	}

	assertGates(request(http.MethodGet, "", http.StatusOK), false, false)
	assertGates(request(http.MethodPut, `{"openai_excel_capture_text_enabled":true}`, http.StatusOK), true, false)
	assertGates(request(http.MethodPut, `{"openai_excel_capture_image_enabled":true}`, http.StatusOK), true, true)
	assertGates(request(http.MethodPut, `{}`, http.StatusOK), true, true)
	assertGates(request(http.MethodPut, `{"openai_excel_capture_text_enabled":false}`, http.StatusOK), false, true)
	request(http.MethodPut, `{"openai_excel_capture_image_enabled":"false"}`, http.StatusBadRequest)
	repo.setMultipleErr = errors.New("settings write failed")
	request(http.MethodPut, `{"openai_excel_capture_image_enabled":false}`, http.StatusInternalServerError)
	repo.setMultipleErr = nil
	text, image := settings.GetOpenAIExcelCaptureSettings(t.Context())
	require.False(t, text)
	require.True(t, image)
	require.Equal(t, "false", repo.values[service.SettingKeyOpenAIExcelCaptureTextEnabled])
	require.Equal(t, "true", repo.values[service.SettingKeyOpenAIExcelCaptureImageEnabled])

	router = newRouter(service.NewSettingService(repo, &config.Config{}))
	assertGates(request(http.MethodGet, "", http.StatusOK), false, true)
	assertGates(request(http.MethodPut, `{"openai_excel_capture_image_enabled":false}`, http.StatusOK), false, false)
}

func TestSettingHandler_ExcelToolTransportRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	paths := []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"}
	key := service.SettingKeyOpenAIExcelToolTransport
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			repo := newSettingHandlerRepoStub(map[string]string{})
			svc := service.NewSettingService(repo, &config.Config{})
			handler := NewSettingHandler(svc, nil, nil, nil, nil, nil)
			router := gin.New()
			router.GET(paths[0], handler.GetSettings)
			router.GET(paths[1], handler.GetOpenAISettings)
			router.PUT(paths[0], handler.UpdateSettings)
			router.PUT(paths[1], handler.UpdateOpenAISettings)
			request := func(method, endpoint, payload string, want service.OpenAIExcelToolTransportConfig) {
				req := httptest.NewRequest(method, endpoint, strings.NewReader(payload))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				var response struct {
					Data map[string]json.RawMessage `json:"data"`
				}
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
				require.Contains(t, response.Data, key)
				var got service.OpenAIExcelToolTransportConfig
				require.NoError(t, json.Unmarshal(response.Data[key], &got))
				require.Equal(t, want, got)
			}
			defaults := service.DefaultOpenAIExcelToolTransportConfig()
			for _, endpoint := range paths {
				request(http.MethodGet, endpoint, "", defaults)
			}
			require.NotContains(t, repo.values, key)
			want := service.OpenAIExcelToolTransportConfig{Default: service.ExcelToolProtocolJSON, Models: map[string]service.ExcelToolProtocol{"Custom/SOL": service.ExcelToolProtocolRAW, "custom/sol": service.ExcelToolProtocolJSON}}
			request(http.MethodPut, path, `{"openai_excel_tool_transport":{"default":"json","models":{"Custom/SOL":"raw","custom/sol":"json"}}}`, want)
			inFlight := svc.GetOpenAIExcelSettings(t.Context())
			stored := repo.values[key]
			for _, endpoint := range paths {
				request(http.MethodGet, endpoint, "", want)
				request(http.MethodPut, endpoint, `{}`, want)
				request(http.MethodPut, endpoint, `{"openai_excel_blank_delta_threshold":32}`, want)
				require.Equal(t, stored, repo.values[key])
			}
			cleared := service.DefaultOpenAIExcelToolTransportConfig()
			cleared.Default = service.ExcelToolProtocolJSON
			request(http.MethodPut, path, `{"openai_excel_tool_transport":{"default":"json","models":{}}}`, cleared)
			request(http.MethodPut, path, `{"openai_excel_tool_transport":null}`, defaults)
			for _, endpoint := range paths {
				request(http.MethodGet, endpoint, "", defaults)
			}
			require.Equal(t, want, inFlight.ToolTransport)
			require.Equal(t, defaults, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport)
		})
	}
}

func TestSettingHandler_ExcelToolTransportRejectInvalid(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, path := range []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"} {
		t.Run(path, func(t *testing.T) {
			stored := `{"default":"json","models":{"Custom":"raw"}}`
			repo := newSettingHandlerRepoStub(map[string]string{service.SettingKeyOpenAIExcelToolTransport: stored})
			svc := service.NewSettingService(repo, &config.Config{})
			handler := NewSettingHandler(svc, nil, nil, nil, nil, nil)
			router := gin.New()
			if strings.HasSuffix(path, "/openai") {
				router.PUT(path, handler.UpdateOpenAISettings)
			} else {
				router.PUT(path, handler.UpdateSettings)
			}
			for _, value := range []string{
				`{}`, `[]`, `"raw"`, `true`, `{"default":"raw"}`, `{"models":{}}`,
				`{"default":"raw","models":null}`, `{"default":"raw","models":[]}`,
				`{"default":"RAW","models":{}}`, `{"default":"raw","models":{},"version":1}`,
				`{"default":"raw","models":{},"default":"json"}`,
				`{"default":"raw","models":{"model":"raw","model":"json"}}`,
				`{"default":"raw","models":{"":"json"}}`,
				`{"default":"raw","models":{" leading":"json"}}`,
				`{"default":"raw","models":{"trailing ":"json"}}`,
				`{"default":"raw","models":{"control\nmodel":"json"}}`,
				`{"default":"raw","models":{"model":"JSON"}}`,
				`{"default":"raw","models":{"model":false}}`,
			} {
				req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(`{"openai_excel_tool_transport":`+value+`}`))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusBadRequest, rec.Code, value+": "+rec.Body.String())
				require.Equal(t, stored, repo.values[service.SettingKeyOpenAIExcelToolTransport])
			}
			req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(`{"openai_excel_tool_transport":null,"openai_excel_tool_transport":{"default":"json","models":{}}}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			require.Equal(t, stored, repo.values[service.SettingKeyOpenAIExcelToolTransport])
		})
	}
}

func TestSettingHandler_ExcelToolTransportCorruptStorageRepair(t *testing.T) {
	gin.SetMode(gin.TestMode)
	paths := []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"}
	key := service.SettingKeyOpenAIExcelToolTransport
	for _, path := range paths {
		for _, replacement := range []string{`null`, `{"default":"json","models":{"Custom/SOL":"raw"}}`} {
			t.Run(path+"/"+replacement, func(t *testing.T) {
				repo := newSettingHandlerRepoStub(map[string]string{key: "broken-private-stored-config"})
				svc := service.NewSettingService(repo, &config.Config{})
				handler := NewSettingHandler(svc, nil, nil, nil, nil, nil)
				router := gin.New()
				router.GET(paths[0], handler.GetSettings)
				router.GET(paths[1], handler.GetOpenAISettings)
				router.PUT(paths[0], handler.UpdateSettings)
				router.PUT(paths[1], handler.UpdateOpenAISettings)
				request := func(method, endpoint, body string, status int) *httptest.ResponseRecorder {
					req := httptest.NewRequest(method, endpoint, strings.NewReader(body))
					req.Header.Set("Content-Type", "application/json")
					rec := httptest.NewRecorder()
					router.ServeHTTP(rec, req)
					require.Equal(t, status, rec.Code, rec.Body.String())
					require.NotContains(t, rec.Body.String(), "broken-private-stored-config")
					return rec
				}
				for _, endpoint := range paths {
					request(http.MethodGet, endpoint, "", http.StatusInternalServerError)
					request(http.MethodPut, endpoint, `{"openai_excel_blank_delta_threshold":33}`, http.StatusInternalServerError)
					require.Equal(t, "broken-private-stored-config", repo.values[key])
				}
				request(http.MethodPut, path, `{"openai_excel_tool_transport":`+replacement+`}`, http.StatusOK)
				for _, endpoint := range paths {
					request(http.MethodGet, endpoint, "", http.StatusOK)
				}
				require.NoError(t, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport.Validate())
				want := service.ExcelToolProtocolJSON
				if replacement == "null" {
					want = service.ExcelToolProtocolRAW
				}
				require.Equal(t, want, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport.Default)
			})
		}
	}
}

func TestSettingHandler_ExcelToolTransportAuditDTOAndSnapshots(t *testing.T) {
	before := &service.SystemSettings{}
	config := service.OpenAIExcelToolTransportConfig{Default: service.ExcelToolProtocolJSON, Models: map[string]service.ExcelToolProtocol{"Custom/SOL": service.ExcelToolProtocolRAW}}
	after := &service.SystemSettings{OpenAIExcelToolTransport: &config}
	want := []string{service.SettingKeyOpenAIExcelToolTransport}
	require.Equal(t, want, appendAdminOpenAIDiff(nil, before, after))
	require.ElementsMatch(t, want, diffSettings(before, after, nil, nil, UpdateSettingsRequest{}))
	require.Equal(t, service.DefaultOpenAIExcelToolTransportConfig(), buildOpenAISettingsDTO(nil).OpenAIExcelToolTransport)
	payload := buildOpenAISettingsDTO(after)
	payload.OpenAIExcelToolTransport.Models["Custom/SOL"] = service.ExcelToolProtocolJSON
	require.Equal(t, service.ExcelToolProtocolRAW, config.Resolve("Custom/SOL"))
	var general dto.SystemSettings
	applyOpenAISettingsToSystemSettingsDTO(&general, after)
	general.OpenAIExcelToolTransport.Models["Custom/SOL"] = service.ExcelToolProtocolJSON
	require.Equal(t, service.ExcelToolProtocolRAW, config.Resolve("Custom/SOL"))
	target := &service.SystemSettings{}
	applyAdminOpenAIExcelToolTransportUpdate(target, after, service.OpenAIExcelToolTransportInput{})
	require.False(t, target.OpenAIExcelToolTransportSet)
	target.OpenAIExcelToolTransport.Models["Custom/SOL"] = service.ExcelToolProtocolJSON
	require.Equal(t, service.ExcelToolProtocolRAW, config.Resolve("Custom/SOL"))
	applyAdminOpenAIExcelToolTransportUpdate(target, before, service.OpenAIExcelToolTransportInput{Config: &config})
	require.True(t, target.OpenAIExcelToolTransportSet)
	target.OpenAIExcelToolTransport.Models["Custom/SOL"] = service.ExcelToolProtocolJSON
	require.Equal(t, service.ExcelToolProtocolRAW, config.Resolve("Custom/SOL"))
}

func TestSettingHandler_ExcelLegacyBridgeFieldsAreIgnored(t *testing.T) {
	gin.SetMode(gin.TestMode)
	paths := []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			legacySettings := map[string]string{
				"openai_excel_passthrough_url":           "invalid stored address",
				"openai_excel_passthrough_text_enabled":  "false",
				"openai_excel_passthrough_image_enabled": "true",
			}
			repo := newSettingHandlerRepoStub(legacySettings)
			svc := service.NewSettingService(repo, &config.Config{})
			handler := NewSettingHandler(svc, nil, nil, nil, nil, nil)
			router := gin.New()
			router.GET(paths[0], handler.GetSettings)
			router.GET(paths[1], handler.GetOpenAISettings)
			router.PUT(paths[0], handler.UpdateSettings)
			router.PUT(paths[1], handler.UpdateOpenAISettings)
			request := func(method, endpoint, payload string) {
				t.Helper()
				req := httptest.NewRequest(method, endpoint, strings.NewReader(payload))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				var response struct {
					Data map[string]json.RawMessage `json:"data"`
				}
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
				for key := range legacySettings {
					require.NotContains(t, response.Data, key)
				}
				require.JSONEq(t, "true", string(response.Data[service.SettingKeyOpenAIExcelProtocolRepairEnabled]))
			}

			request(http.MethodPut, path, `{
				"openai_excel_passthrough_url": "https://bridge.example",
				"openai_excel_passthrough_text_enabled": true,
				"openai_excel_passthrough_image_enabled": false,
				"openai_excel_protocol_repair_enabled": true
			}`)
			for _, endpoint := range paths {
				request(http.MethodGet, endpoint, "")
			}
			for key, value := range legacySettings {
				require.Equal(t, value, repo.values[key], key)
			}
			require.Equal(t, "true", repo.values[service.SettingKeyOpenAIExcelProtocolRepairEnabled])
			require.True(t, svc.GetOpenAIExcelSettings(t.Context()).ProtocolRepairEnabled)
		})
	}
}

func TestSettingHandler_ExcelProtocolRepairRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	paths := []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			repo := newSettingHandlerRepoStub(map[string]string{})
			svc := service.NewSettingService(repo, &config.Config{})
			handler := NewSettingHandler(svc, nil, nil, nil, nil, nil)
			router := gin.New()
			router.GET(paths[0], handler.GetSettings)
			router.GET(paths[1], handler.GetOpenAISettings)
			router.PUT(paths[0], handler.UpdateSettings)
			router.PUT(paths[1], handler.UpdateOpenAISettings)
			request := func(method, endpoint string, payload map[string]any) map[string]json.RawMessage {
				body, err := json.Marshal(payload)
				require.NoError(t, err)
				req := httptest.NewRequest(method, endpoint, bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				var response struct {
					Data map[string]json.RawMessage `json:"data"`
				}
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
				return response.Data
			}
			assertEnabled := func(data map[string]json.RawMessage, want bool) {
				require.Contains(t, data, service.SettingKeyOpenAIExcelProtocolRepairEnabled)
				var enabled bool
				require.NoError(t, json.Unmarshal(data[service.SettingKeyOpenAIExcelProtocolRepairEnabled], &enabled))
				require.Equal(t, want, enabled)
			}
			for _, endpoint := range paths {
				assertEnabled(request(http.MethodGet, endpoint, nil), false)
			}
			require.NotContains(t, repo.values, service.SettingKeyOpenAIExcelProtocolRepairEnabled)
			assertEnabled(request(http.MethodPut, path, map[string]any{service.SettingKeyOpenAIExcelProtocolRepairEnabled: true}), true)
			require.Equal(t, "true", repo.values[service.SettingKeyOpenAIExcelProtocolRepairEnabled])
			inFlight := svc.GetOpenAIExcelSettings(context.Background())
			require.True(t, inFlight.ProtocolRepairEnabled)
			for _, endpoint := range paths {
				assertEnabled(request(http.MethodGet, endpoint, nil), true)
				assertEnabled(request(http.MethodPut, endpoint, map[string]any{}), true)
				assertEnabled(request(http.MethodPut, endpoint, map[string]any{service.SettingKeyOpenAIExcelProtocolRepairEnabled: nil}), true)
				require.Equal(t, "true", repo.values[service.SettingKeyOpenAIExcelProtocolRepairEnabled])
			}
			assertEnabled(request(http.MethodPut, path, map[string]any{service.SettingKeyOpenAIExcelProtocolRepairEnabled: false}), false)
			require.Equal(t, "false", repo.values[service.SettingKeyOpenAIExcelProtocolRepairEnabled])
			require.False(t, svc.GetOpenAIExcelSettings(context.Background()).ProtocolRepairEnabled)
			require.True(t, inFlight.ProtocolRepairEnabled)
			for _, endpoint := range paths {
				assertEnabled(request(http.MethodPut, endpoint, map[string]any{}), false)
				assertEnabled(request(http.MethodGet, endpoint, nil), false)
			}
		})
	}
}

func TestSettingHandler_ExcelProtocolRepairAuditAndMerge(t *testing.T) {
	snapshot := func(value bool) *service.SystemSettings {
		return &service.SystemSettings{OpenAIExcelProtocolRepairEnabled: &value}
	}
	for _, values := range [][2]bool{{false, true}, {true, false}, {true, true}, {false, false}} {
		before, after := snapshot(values[0]), snapshot(values[1])
		var want []string
		if values[0] != values[1] {
			want = []string{service.SettingKeyOpenAIExcelProtocolRepairEnabled}
		}
		require.Equal(t, want, appendAdminOpenAIDiff(nil, before, after))
		require.ElementsMatch(t, want, diffSettings(before, after, nil, nil, UpdateSettingsRequest{}))
	}
	for _, before := range []*service.SystemSettings{{}, snapshot(false)} {
		require.Empty(t, appendAdminOpenAIDiff(nil, before, snapshot(false)))
		require.Empty(t, diffSettings(before, snapshot(false), nil, nil, UpdateSettingsRequest{}))
	}
	require.False(t, buildOpenAISettingsDTO(nil).OpenAIExcelProtocolRepairEnabled)
	require.True(t, buildOpenAISettingsDTO(snapshot(true)).OpenAIExcelProtocolRepairEnabled)
	previous := snapshot(true)
	target := &service.SystemSettings{}
	applyAdminOpenAISettingsUpdate(target, previous, UpdateOpenAISettingsRequest{})
	require.NotSame(t, previous.OpenAIExcelProtocolRepairEnabled, target.OpenAIExcelProtocolRepairEnabled)
	require.True(t, *target.OpenAIExcelProtocolRepairEnabled)
	disabled := false
	applyAdminOpenAISettingsUpdate(target, previous, UpdateOpenAISettingsRequest{OpenAIExcelProtocolRepairEnabled: &disabled})
	require.False(t, *target.OpenAIExcelProtocolRepairEnabled)
	require.True(t, *previous.OpenAIExcelProtocolRepairEnabled)
	disabled = true
	require.False(t, *target.OpenAIExcelProtocolRepairEnabled)
}

func TestSettingHandler_ExcelTempUnschedulableRulesRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, path := range []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"} {
		t.Run(path, func(t *testing.T) {
			repo := newSettingHandlerRepoStub(map[string]string{})
			svc := service.NewSettingService(repo, &config.Config{})
			handler := NewSettingHandler(svc, nil, nil, nil, nil, nil)
			router := gin.New()
			router.GET("/api/v1/admin/settings", handler.GetSettings)
			router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)
			router.PUT("/api/v1/admin/settings", handler.UpdateSettings)
			router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
			request := func(method, endpoint string, payload map[string]any) map[string]json.RawMessage {
				body, err := json.Marshal(payload)
				require.NoError(t, err)
				req := httptest.NewRequest(method, endpoint, bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				var response struct {
					Data map[string]json.RawMessage `json:"data"`
				}
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
				require.NotContains(t, response.Data, "openai_excel_temp_unschedulable_enabled")
				return response.Data
			}
			assertRules := func(data map[string]json.RawMessage, want string) {
				require.JSONEq(t, want, string(data[service.SettingKeyOpenAIExcelTempUnschedulableRules]))
			}
			for _, endpoint := range []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"} {
				assertRules(request(http.MethodGet, endpoint, nil), "[]")
			}
			rules := []service.TempUnschedulableRule{
				{ErrorCode: 503, Keywords: []string{"capacity"}, DurationMinutes: 2, Description: "busy", Scope: service.TempUnschedScopeModel},
				{ErrorCode: 0, Keywords: []string{}, DurationMinutes: 1},
			}
			encoded, err := json.Marshal(rules)
			require.NoError(t, err)
			assertRules(request(http.MethodPut, path, map[string]any{service.SettingKeyOpenAIExcelTempUnschedulableRules: rules}), string(encoded))
			require.JSONEq(t, string(encoded), repo.values[service.SettingKeyOpenAIExcelTempUnschedulableRules])
			assertRules(request(http.MethodPut, path, map[string]any{}), string(encoded))
			assertRules(request(http.MethodPut, path, map[string]any{service.SettingKeyOpenAIExcelTempUnschedulableRules: nil}), string(encoded))
			assertRules(request(http.MethodPut, "/api/v1/admin/settings", map[string]any{"openai_excel_blank_delta_threshold": 20}), string(encoded))
			require.Equal(t, rules, svc.GetOpenAIExcelSettings(context.Background()).TempUnschedulableRules)
			for _, endpoint := range []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"} {
				assertRules(request(http.MethodGet, endpoint, nil), string(encoded))
			}
			assertRules(request(http.MethodPut, path, map[string]any{service.SettingKeyOpenAIExcelTempUnschedulableRules: []service.TempUnschedulableRule{}}), "[]")
			require.Equal(t, "[]", repo.values[service.SettingKeyOpenAIExcelTempUnschedulableRules])
			assertRules(request(http.MethodPut, path, map[string]any{}), "[]")
			require.Equal(t, []service.TempUnschedulableRule{}, svc.GetOpenAIExcelSettings(context.Background()).TempUnschedulableRules)
			for _, endpoint := range []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"} {
				assertRules(request(http.MethodGet, endpoint, nil), "[]")
			}
		})
	}
}

func TestSettingHandler_ExcelTempUnschedulableRulesAuditAndSnapshots(t *testing.T) {
	before := &service.SystemSettings{}
	after := &service.SystemSettings{OpenAIExcelTempUnschedulableRules: []service.TempUnschedulableRule{{ErrorCode: 503, Keywords: []string{"capacity"}, DurationMinutes: 1}}}
	assertChanged := func(before, after *service.SystemSettings) {
		want := []string{service.SettingKeyOpenAIExcelTempUnschedulableRules}
		require.Equal(t, want, appendAdminOpenAIDiff(nil, before, after))
		require.Equal(t, want, diffSettings(before, after, nil, nil, UpdateSettingsRequest{}))
	}
	assertChanged(before, after)
	for _, rule := range []service.TempUnschedulableRule{
		{ErrorCode: 429, Keywords: []string{"capacity"}, DurationMinutes: 1},
		{ErrorCode: 503, Keywords: []string{"busy"}, DurationMinutes: 1},
		{ErrorCode: 503, Keywords: []string{"capacity"}, DurationMinutes: 2},
		{ErrorCode: 503, Keywords: []string{"capacity"}, DurationMinutes: 1, Description: "busy"},
		{ErrorCode: 503, Keywords: []string{"capacity"}, DurationMinutes: 1, Scope: service.TempUnschedScopeAccount},
	} {
		assertChanged(after, &service.SystemSettings{OpenAIExcelTempUnschedulableRules: []service.TempUnschedulableRule{rule}})
	}
	require.Empty(t, appendAdminOpenAIDiff(nil, after, after))
	require.Empty(t, diffSettings(after, after, nil, nil, UpdateSettingsRequest{}))
	empty := &service.SystemSettings{OpenAIExcelTempUnschedulableRules: []service.TempUnschedulableRule{}}
	require.Empty(t, appendAdminOpenAIDiff(nil, before, empty))
	require.Empty(t, diffSettings(before, empty, nil, nil, UpdateSettingsRequest{}))
	defaults := buildOpenAISettingsDTO(nil)
	require.Equal(t, []service.TempUnschedulableRule{}, defaults.OpenAIExcelTempUnschedulableRules)
	snapshot := buildOpenAISettingsDTO(after)
	snapshot.OpenAIExcelTempUnschedulableRules[0].Keywords[0] = "changed"
	snapshot.OpenAIExcelTempUnschedulableRules[0].ErrorCode = 429
	require.Equal(t, "capacity", after.OpenAIExcelTempUnschedulableRules[0].Keywords[0])
	require.Equal(t, 503, after.OpenAIExcelTempUnschedulableRules[0].ErrorCode)
}

func TestSettingHandler_ExcelRetryConditionsRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, path := range []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"} {
		t.Run(path, func(t *testing.T) {
			const oldKey = "openai_excel_rate_limit_retry_intervals"
			repo := newSettingHandlerRepoStub(map[string]string{oldKey: "[300]"})
			svc := service.NewSettingService(repo, &config.Config{})
			handler := NewSettingHandler(svc, nil, nil, nil, nil, nil)
			router := gin.New()
			router.PUT("/api/v1/admin/settings", handler.UpdateSettings)
			router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
			update := func(payload map[string]any) map[string]json.RawMessage {
				body, err := json.Marshal(payload)
				require.NoError(t, err)
				req := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				var response struct {
					Data map[string]json.RawMessage `json:"data"`
				}
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
				require.NotContains(t, response.Data, oldKey)
				return response.Data
			}
			assertPolicy := func(data map[string]json.RawMessage, intervals, statuses, codes string) {
				require.JSONEq(t, intervals, string(data[service.SettingKeyOpenAIExcelRetryIntervals]))
				require.JSONEq(t, statuses, string(data[service.SettingKeyOpenAIExcelRetryStatusCodes]))
				require.JSONEq(t, codes, string(data[service.SettingKeyOpenAIExcelRetrySSEErrorCodes]))
			}
			assertPolicy(update(map[string]any{oldKey: []int{1}}), "[]", "[429]", `["rate_limit_exceeded"]`)
			updated := update(map[string]any{
				oldKey: []int{300},
				service.SettingKeyOpenAIExcelRetryIntervals:     []int{3, 1, 1},
				service.SettingKeyOpenAIExcelRetryStatusCodes:   []int{503, 429, 503},
				service.SettingKeyOpenAIExcelRetrySSEErrorCodes: []string{" busy ", "busy", "Busy"},
			})
			assertPolicy(updated, "[3,1,1]", "[503,429]", `["busy","Busy"]`)
			assertPolicy(update(map[string]any{}), "[3,1,1]", "[503,429]", `["busy","Busy"]`)
			assertPolicy(update(map[string]any{oldKey: "ignored"}), "[3,1,1]", "[503,429]", `["busy","Busy"]`)
			assertPolicy(update(map[string]any{service.SettingKeyOpenAIExcelRetryIntervals: nil, service.SettingKeyOpenAIExcelRetryStatusCodes: nil, service.SettingKeyOpenAIExcelRetrySSEErrorCodes: nil}), "[3,1,1]", "[503,429]", `["busy","Busy"]`)
			snapshot := svc.GetOpenAIExcelSettings(context.Background())
			require.Equal(t, []int{503, 429}, snapshot.RetryStatusCodes)
			require.Equal(t, []string{"busy", "Busy"}, snapshot.RetrySSEErrorCodes)
			assertPolicy(update(map[string]any{service.SettingKeyOpenAIExcelRetryStatusCodes: []int{}}), "[3,1,1]", "[]", `["busy","Busy"]`)
			assertPolicy(update(map[string]any{service.SettingKeyOpenAIExcelRetrySSEErrorCodes: []string{}}), "[3,1,1]", "[]", "[]")
			assertPolicy(update(map[string]any{service.SettingKeyOpenAIExcelRetryIntervals: []int{}}), "[]", "[]", "[]")
			assertPolicy(update(map[string]any{}), "[]", "[]", "[]")
			require.Equal(t, "[300]", repo.values[oldKey])
			require.Equal(t, []int{3, 1, 1}, snapshot.RetryIntervals)
			require.Equal(t, []int{503, 429}, snapshot.RetryStatusCodes)
			require.Equal(t, []string{"busy", "Busy"}, snapshot.RetrySSEErrorCodes)
		})
	}
}

func TestSettingHandler_ExcelRetryAudit(t *testing.T) {
	before := &service.SystemSettings{}
	after := &service.SystemSettings{OpenAIExcelRetryIntervals: []int{1}, OpenAIExcelRetryStatusCodes: []int{503}, OpenAIExcelRetrySSEErrorCodes: []string{"busy"}}
	want := []string{service.SettingKeyOpenAIExcelRetryIntervals, service.SettingKeyOpenAIExcelRetryStatusCodes, service.SettingKeyOpenAIExcelRetrySSEErrorCodes}
	require.ElementsMatch(t, want, appendAdminOpenAIDiff(nil, before, after))
	require.ElementsMatch(t, want, diffSettings(before, after, nil, nil, UpdateSettingsRequest{}))
	require.Empty(t, appendAdminOpenAIDiff(nil, after, after))
	require.Empty(t, diffSettings(after, after, nil, nil, UpdateSettingsRequest{}))
}

func TestSettingHandler_ExcelSettingsDefaults(t *testing.T) {
	defaults := buildOpenAISettingsDTO(nil)
	require.Equal(t, 10, defaults.OpenAIExcelBlankDeltaThreshold)
	require.Equal(t, "complete_tools", defaults.OpenAIExcelBlankDeltaAction)
}

func TestSettingHandler_ExcelSettingsPreserveSavedThreshold(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{service.SettingKeyOpenAIExcelBlankDeltaThreshold: "50"})
	svc := service.NewSettingService(repo, &config.Config{})
	handler := NewSettingHandler(svc, nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
	router.PUT("/api/v1/admin/settings", handler.UpdateSettings)
	require.Equal(t, 50, performUpdateOpenAISettingsRequest(t, router, map[string]any{}).OpenAIExcelBlankDeltaThreshold)
	require.Equal(t, 50, performUpdateSettingsRequest(t, router, map[string]any{}).OpenAIExcelBlankDeltaThreshold)
}

func TestSettingHandler_ExcelSettingsRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := service.NewSettingService(newSettingHandlerRepoStub(map[string]string{}), &config.Config{})
	handler := NewSettingHandler(svc, nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
	router.PUT("/api/v1/admin/settings", handler.UpdateSettings)
	initial := performUpdateOpenAISettingsRequest(t, router, map[string]any{})
	require.Equal(t, []int{}, initial.OpenAIExcelRetryIntervals)
	require.Equal(t, 10, initial.OpenAIExcelBlankDeltaThreshold)
	require.Equal(t, "complete_tools", initial.OpenAIExcelBlankDeltaAction)
	updated := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_excel_retry_intervals": []int{3, 1, 1, 300}, "openai_excel_blank_delta_threshold": 1, "openai_excel_blank_delta_action": "error",
	})
	require.Equal(t, []int{3, 1, 1, 300}, updated.OpenAIExcelRetryIntervals)
	omitted := performUpdateOpenAISettingsRequest(t, router, map[string]any{})
	require.Equal(t, updated, omitted)
	general := performUpdateSettingsRequest(t, router, map[string]any{})
	require.Equal(t, updated.OpenAIExcelRetryIntervals, general.OpenAIExcelRetryIntervals)
	require.Equal(t, 1, general.OpenAIExcelBlankDeltaThreshold)
	require.Equal(t, "error", general.OpenAIExcelBlankDeltaAction)
	general = performUpdateSettingsRequest(t, router, map[string]any{
		"openai_excel_retry_intervals": []int{}, "openai_excel_blank_delta_threshold": 10000, "openai_excel_blank_delta_action": "complete_tools",
	})
	require.Equal(t, []int{}, general.OpenAIExcelRetryIntervals)
	require.Equal(t, 10000, general.OpenAIExcelBlankDeltaThreshold)
	require.Equal(t, "complete_tools", general.OpenAIExcelBlankDeltaAction)
	want := (*service.SettingService)(nil).GetOpenAIExcelSettings(nil)
	want.BlankDeltaThreshold = 10000
	require.Equal(t, want, svc.GetOpenAIExcelSettings(context.Background()))
	cleared := performUpdateOpenAISettingsRequest(t, router, map[string]any{"openai_excel_retry_intervals": []int{}})
	require.Equal(t, []int{}, cleared.OpenAIExcelRetryIntervals)
}

func TestSettingHandler_ExcelModelSettingsRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := service.NewSettingService(newSettingHandlerRepoStub(map[string]string{}), &config.Config{})
	handler := NewSettingHandler(svc, nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
	router.PUT("/api/v1/admin/settings", handler.UpdateSettings)
	defaults := performUpdateOpenAISettingsRequest(t, router, map[string]any{})
	wantDefaults := (*service.SettingService)(nil).GetOpenAIExcelSettings(context.Background())
	require.Equal(t, wantDefaults.FreeModels, defaults.OpenAIExcelFreeModels)
	require.Equal(t, wantDefaults.PaidModels, defaults.OpenAIExcelPaidModels)
	require.Equal(t, 918000, defaults.OpenAIExcelContextCompactThreshold)
	updated := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_excel_free_models":               []string{" custom-free ", "custom-free", "second"},
		"openai_excel_paid_models":               []string{},
		"openai_excel_context_compact_threshold": 2000000,
	})
	require.Equal(t, []string{"custom-free", "second"}, updated.OpenAIExcelFreeModels)
	require.Equal(t, []string{}, updated.OpenAIExcelPaidModels)
	require.Equal(t, 2000000, updated.OpenAIExcelContextCompactThreshold)
	general := performUpdateSettingsRequest(t, router, map[string]any{})
	require.Equal(t, updated.OpenAIExcelFreeModels, general.OpenAIExcelFreeModels)
	require.Equal(t, []string{}, general.OpenAIExcelPaidModels)
	require.Equal(t, 2000000, general.OpenAIExcelContextCompactThreshold)
	general = performUpdateSettingsRequest(t, router, map[string]any{
		"openai_excel_free_models": []string{}, "openai_excel_paid_models": []string{" paid ", "paid"}, "openai_excel_context_compact_threshold": 1,
	})
	require.Equal(t, []string{}, general.OpenAIExcelFreeModels)
	require.Equal(t, []string{"paid"}, general.OpenAIExcelPaidModels)
	omitted := performUpdateOpenAISettingsRequest(t, router, map[string]any{})
	require.Equal(t, []string{}, omitted.OpenAIExcelFreeModels)
	require.Equal(t, []string{"paid"}, omitted.OpenAIExcelPaidModels)
	require.Equal(t, 1, omitted.OpenAIExcelContextCompactThreshold)
	snapshot := svc.GetOpenAIExcelSettings(context.Background())
	require.Equal(t, []string{}, snapshot.FreeModels)
	require.Equal(t, []string{"paid"}, snapshot.PaidModels)
	require.Equal(t, 1, snapshot.ContextCompactThreshold)
	snapshot.PaidModels[0] = "changed"
	require.Equal(t, []string{"paid"}, svc.GetOpenAIExcelSettings(context.Background()).PaidModels)
}

func TestSettingHandler_ExcelFastBillingRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := service.NewSettingService(newSettingHandlerRepoStub(map[string]string{}), &config.Config{})
	handler := NewSettingHandler(svc, nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
	router.PUT("/api/v1/admin/settings", handler.UpdateSettings)
	defaults := performUpdateOpenAISettingsRequest(t, router, map[string]any{})
	require.False(t, defaults.OpenAIExcelFastBillingEnabled)
	require.Empty(t, defaults.OpenAIExcelFastBillingModels)
	enabled := performUpdateOpenAISettingsRequest(t, router, map[string]any{"openai_excel_fast_billing_enabled": true, "openai_excel_fast_billing_models": []string{" gpt-5.6-sol ", "gpt-5.6-sol"}})
	require.True(t, enabled.OpenAIExcelFastBillingEnabled)
	require.Equal(t, []string{"gpt-5.6-sol"}, enabled.OpenAIExcelFastBillingModels)
	omitted := performUpdateSettingsRequest(t, router, map[string]any{})
	require.True(t, omitted.OpenAIExcelFastBillingEnabled)
	require.Equal(t, enabled.OpenAIExcelFastBillingModels, omitted.OpenAIExcelFastBillingModels)
	snapshot := svc.GetOpenAIExcelSettings(context.Background())
	require.True(t, snapshot.FastBillingEnabled)
	snapshot.FastBillingModels[0] = "mutated"
	require.Equal(t, []string{"gpt-5.6-sol"}, svc.GetOpenAIExcelSettings(context.Background()).FastBillingModels)
	disabled := performUpdateSettingsRequest(t, router, map[string]any{"openai_excel_fast_billing_enabled": false, "openai_excel_fast_billing_models": []string{}})
	require.False(t, disabled.OpenAIExcelFastBillingEnabled)
	require.Empty(t, disabled.OpenAIExcelFastBillingModels)
	all := performUpdateOpenAISettingsRequest(t, router, map[string]any{"openai_excel_fast_billing_enabled": true})
	require.True(t, all.OpenAIExcelFastBillingEnabled)
	require.Empty(t, all.OpenAIExcelFastBillingModels)
	require.True(t, svc.GetOpenAIExcelSettings(context.Background()).FastBillingEnabled)
}

func TestSettingHandler_ExcelSettingsRejectInvalid(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, path := range []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"} {
		for _, payload := range []map[string]any{
			{service.SettingKeyOpenAIExcelProtocolRepairEnabled: "true"},
			{service.SettingKeyOpenAIExcelProtocolRepairEnabled: "false"},
			{service.SettingKeyOpenAIExcelProtocolRepairEnabled: 0},
			{service.SettingKeyOpenAIExcelProtocolRepairEnabled: 1},
			{service.SettingKeyOpenAIExcelProtocolRepairEnabled: []bool{true}},
			{service.SettingKeyOpenAIExcelProtocolRepairEnabled: map[string]bool{"enabled": true}},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: false},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: "[]"},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: []any{nil}},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: json.RawMessage(`[{"duration_minutes":1}]`)},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: json.RawMessage(`[{"error_code":null,"duration_minutes":1}]`)},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: json.RawMessage(`[{"error_code":0.0,"duration_minutes":1}]`)},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: json.RawMessage(`[{"error_code":503.5,"duration_minutes":1}]`)},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: json.RawMessage(`[{"error_code":"0","duration_minutes":1}]`)},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: json.RawMessage(`[{"error_code":false,"duration_minutes":1}]`)},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: json.RawMessage(`[{"error_code":503,"duration_minutes":1},{"duration_minutes":1}]`), "openai_excel_blank_delta_threshold": 20},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: json.RawMessage(`[{"error_code":503,"duration_minutes":1},{"error_code":null,"duration_minutes":1}]`), "openai_excel_blank_delta_threshold": 20},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: json.RawMessage(`[{"error_code":503,"duration_minutes":1},{"error_code":0.0,"duration_minutes":1}]`), "openai_excel_blank_delta_threshold": 20},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: []service.TempUnschedulableRule{{ErrorCode: -1, DurationMinutes: 1}}},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: []service.TempUnschedulableRule{{ErrorCode: 99, DurationMinutes: 1}}},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: []service.TempUnschedulableRule{{ErrorCode: 600, DurationMinutes: 1}}},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: []service.TempUnschedulableRule{{ErrorCode: 503, DurationMinutes: 0}}},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: []service.TempUnschedulableRule{{ErrorCode: 503, DurationMinutes: -1}}},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: []service.TempUnschedulableRule{{ErrorCode: 503, DurationMinutes: int((1<<63-1)/int64(time.Minute)) + 1}}},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: []service.TempUnschedulableRule{{ErrorCode: 503, DurationMinutes: 1, Scope: "global"}}},
			{service.SettingKeyOpenAIExcelTempUnschedulableRules: []service.TempUnschedulableRule{{ErrorCode: 503, DurationMinutes: 1}, {ErrorCode: 600, DurationMinutes: 1}}, "openai_excel_blank_delta_threshold": 20},
			{"openai_excel_fast_billing_enabled": "true"},
			{"openai_excel_fast_billing_models": []string{" "}},
			{"openai_excel_fast_billing_models": []int{1}},
			{"openai_excel_context_compact_threshold": 0},
			{"openai_excel_context_compact_threshold": -1},
			{"openai_excel_context_compact_threshold": 1.5},
			{"openai_excel_free_models": []string{" "}},
			{"openai_excel_paid_models": []string{"valid", "\t"}},
			{"openai_excel_free_models": []int{1}},
			{"openai_excel_retry_intervals": []int{0}},
			{"openai_excel_retry_intervals": []int{-1}},
			{"openai_excel_retry_intervals": []int{301}},
			{"openai_excel_retry_intervals": []int{1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1}},
			{"openai_excel_retry_intervals": []float64{1.5}},
			{"openai_excel_retry_intervals": []any{nil}},
			{"openai_excel_retry_status_codes": []int{399}},
			{"openai_excel_retry_status_codes": []int{600}},
			{"openai_excel_retry_status_codes": []int{0}},
			{"openai_excel_retry_status_codes": []float64{429.5}},
			{"openai_excel_retry_status_codes": []string{"429"}},
			{"openai_excel_retry_status_codes": []any{nil}},
			{"openai_excel_retry_status_codes": []int{429, 429, 429, 429, 429, 429, 429, 429, 429, 429, 429, 429, 429, 429, 429, 429, 429, 429, 429, 429, 429}},
			{"openai_excel_retry_sse_error_codes": []string{" "}},
			{"openai_excel_retry_sse_error_codes": []string{strings.Repeat("a", 129)}},
			{"openai_excel_retry_sse_error_codes": strings.Split(strings.Repeat("busy,", 20)+"busy", ",")},
			{"openai_excel_retry_sse_error_codes": []any{nil}},
			{"openai_excel_retry_sse_error_codes": []int{429}},
			{"openai_excel_retry_sse_error_codes": "busy"},
			{"openai_excel_blank_delta_threshold": 0},
			{"openai_excel_blank_delta_threshold": 10001},
			{"openai_excel_blank_delta_action": ""},
			{"openai_excel_blank_delta_action": "other"},
		} {
			repo := newSettingHandlerRepoStub(map[string]string{})
			svc := service.NewSettingService(repo, &config.Config{})
			handler := NewSettingHandler(svc, nil, nil, nil, nil, nil)
			router := gin.New()
			router.PUT("/api/v1/admin/settings", handler.UpdateSettings)
			router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
			body, err := json.Marshal(payload)
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusBadRequest, rec.Code, "%s %s", path, body)
			require.NotContains(t, rec.Body.String(), "secret")
			require.Zero(t, repo.setMultipleCalls, "%s %s", path, body)
			require.Empty(t, repo.values, "%s %s", path, body)
		}
	}
}
