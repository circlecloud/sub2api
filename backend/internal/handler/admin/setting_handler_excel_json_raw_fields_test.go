package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func excelJSONRawSettingsTestRouter(svc *service.SettingService) *gin.Engine {
	handler := NewSettingHandler(svc, nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings", handler.GetSettings)
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)
	router.PUT("/api/v1/admin/settings", handler.UpdateSettings)
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
	return router
}

func TestSettingHandler_ExcelJSONRawFieldsRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	paths := []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"}
	key := service.SettingKeyOpenAIExcelJSONRawFields
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			repo := newSettingHandlerRepoStub(map[string]string{})
			svc := service.NewSettingService(repo, &config.Config{})
			router := excelJSONRawSettingsTestRouter(svc)
			request := func(method, endpoint, payload string, want service.OpenAIExcelJSONRawFieldsConfig) {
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
				var got service.OpenAIExcelJSONRawFieldsConfig
				require.NoError(t, json.Unmarshal(response.Data[key], &got))
				require.Equal(t, want, got)
			}
			defaults := service.DefaultOpenAIExcelJSONRawFieldsConfig()
			for _, endpoint := range paths {
				request(http.MethodGet, endpoint, "", defaults)
			}
			require.NotContains(t, repo.values, key)
			want := service.OpenAIExcelJSONRawFieldsConfig{
				Code: []string{"Source"}, References: []string{"source"}, ExtendedSummary: []string{"a/b"},
				Methods: map[string]service.OpenAIExcelJSONRawFieldGroups{"Tools.Run": {Code: []string{}, References: []string{"input"}, ExtendedSummary: []string{}}},
			}
			raw, err := json.Marshal(want)
			require.NoError(t, err)
			request(http.MethodPut, path, `{"openai_excel_json_raw_fields":`+string(raw)+`,"openai_excel_tool_transport":{"default":"json_raw","models":{"Custom/SOL":"json","custom/sol":"json_raw"}}}`, want)
			inFlight := svc.GetOpenAIExcelSettings(t.Context())
			require.Equal(t, service.ExcelToolProtocolJSONRaw, inFlight.ToolTransport.Default)
			require.Equal(t, service.ExcelToolProtocolJSON, inFlight.ToolTransport.Resolve("Custom/SOL"))
			require.Equal(t, service.ExcelToolProtocolJSONRaw, inFlight.ToolTransport.Resolve("custom/sol"))
			stored := repo.values[key]
			for _, endpoint := range paths {
				request(http.MethodGet, endpoint, "", want)
				request(http.MethodPut, endpoint, `{}`, want)
				request(http.MethodPut, endpoint, `{"openai_excel_blank_delta_threshold":32}`, want)
				require.Equal(t, stored, repo.values[key])
			}
			empty := service.OpenAIExcelJSONRawFieldsConfig{Code: []string{}, References: []string{}, ExtendedSummary: []string{}, Methods: map[string]service.OpenAIExcelJSONRawFieldGroups{}}
			request(http.MethodPut, path, `{"openai_excel_json_raw_fields":{"code":[],"references":[],"extended_summary":[]}}`, empty)
			request(http.MethodPut, path, `{"openai_excel_json_raw_fields":null}`, defaults)
			for _, endpoint := range paths {
				request(http.MethodGet, endpoint, "", defaults)
			}
			require.Equal(t, want, inFlight.JSONRawFields)
			require.Equal(t, defaults, svc.GetOpenAIExcelSettings(t.Context()).JSONRawFields)
			require.Equal(t, service.ExcelToolProtocolJSONRaw, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport.Default)
		})
	}
}

func TestSettingHandler_ExcelJSONRawFieldsRejectInvalidWithoutWrites(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, path := range []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"} {
		t.Run(path, func(t *testing.T) {
			stored := `{"code":["source"],"references":[],"extended_summary":[],"methods":{}}`
			repo := newSettingHandlerRepoStub(map[string]string{service.SettingKeyOpenAIExcelJSONRawFields: stored})
			svc := service.NewSettingService(repo, &config.Config{})
			router := excelJSONRawSettingsTestRouter(svc)
			for _, body := range []string{
				`{"openai_excel_json_raw_fields":{}}`,
				`{"openai_excel_json_raw_fields":[]}`,
				`{"openai_excel_json_raw_fields":{"code":null,"references":[],"extended_summary":[]}}`,
				`{"openai_excel_json_raw_fields":{"code":["a/b"],"references":[],"extended_summary":[]}}`,
				`{"openai_excel_json_raw_fields":{"code":["a"],"references":["a"],"extended_summary":[]}}`,
				`{"openai_excel_json_raw_fields":{"code":["\ud800"],"references":[],"extended_summary":[]}}`,
				`{"openai_excel_json_raw_fields":{"code":[],"references":[],"extended_summary":[],"extra":[]}}`,
				`{"openai_excel_json_raw_fields":{"code":[],"code":[],"references":[],"extended_summary":[]}}`,
				`{"openai_excel_json_raw_fields":{"code":[],"references":[],"extended_summary":[],"methods":{"run":{"code":[],"references":[],"extended_summary":[]},"RUN":{"code":[],"references":[],"extended_summary":[]}}}}`,
				`{"openai_excel_json_raw_fields":{"code":[],"references":[],"extended_summary":[],"methods":{"run":{"code":[],"references":[],"extended_summary":[]},"run":{"code":[],"references":[],"extended_summary":[]}}}}`,
				`{"openai_excel_json_raw_fields":{"code":[],"references":[],"extended_summary":[],"methods":{"run":{"code":[],"references":[],"extended_summary":[],"code":[]}}}}`,
				`{"openai_excel_json_raw_fields":null,"openai_excel_json_raw_fields":null}`,
				`{"openai_excel_json_raw_fields":null,"openai_excel_tool_transport":{"default":"invalid","models":{}}}`,
			} {
				req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusBadRequest, rec.Code, body+": "+rec.Body.String())
				require.Equal(t, 0, repo.setMultipleCalls)
				require.Equal(t, map[string]string{service.SettingKeyOpenAIExcelJSONRawFields: stored}, repo.values)
			}
		})
	}
}

func TestSettingHandler_ExcelJSONRawFieldsCorruptStorageRepair(t *testing.T) {
	gin.SetMode(gin.TestMode)
	paths := []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"}
	key := service.SettingKeyOpenAIExcelJSONRawFields
	for _, path := range paths {
		for _, replacement := range []string{`null`, `{"code":[],"references":[],"extended_summary":[],"methods":{}}`} {
			t.Run(path+"/"+replacement, func(t *testing.T) {
				repo := newSettingHandlerRepoStub(map[string]string{key: "broken-private-stored-config"})
				svc := service.NewSettingService(repo, &config.Config{})
				router := excelJSONRawSettingsTestRouter(svc)
				request := func(method, endpoint, body string, status int) {
					req := httptest.NewRequest(method, endpoint, strings.NewReader(body))
					req.Header.Set("Content-Type", "application/json")
					rec := httptest.NewRecorder()
					router.ServeHTTP(rec, req)
					require.Equal(t, status, rec.Code, rec.Body.String())
					require.NotContains(t, rec.Body.String(), "broken-private-stored-config")
				}
				for _, endpoint := range paths {
					request(http.MethodGet, endpoint, "", http.StatusInternalServerError)
					request(http.MethodPut, endpoint, `{"openai_excel_blank_delta_threshold":33}`, http.StatusInternalServerError)
					require.Equal(t, 0, repo.setMultipleCalls)
				}
				request(http.MethodPut, path, `{"openai_excel_json_raw_fields":`+replacement+`}`, http.StatusOK)
				for _, endpoint := range paths {
					request(http.MethodGet, endpoint, "", http.StatusOK)
				}
				require.NoError(t, svc.GetOpenAIExcelSettings(t.Context()).JSONRawFields.Validate())
			})
		}
	}
}

func TestSettingHandler_ExcelJSONRawFieldsAuditDTOAndSnapshots(t *testing.T) {
	before := &service.SystemSettings{}
	config := service.DefaultOpenAIExcelJSONRawFieldsConfig()
	config.Code = []string{"source"}
	config.Methods["Tools.Run"] = service.OpenAIExcelJSONRawFieldGroups{Code: []string{"method"}, References: []string{}, ExtendedSummary: []string{}}
	after := &service.SystemSettings{OpenAIExcelJSONRawFields: &config}
	want := []string{service.SettingKeyOpenAIExcelJSONRawFields}
	require.Equal(t, want, appendAdminOpenAIDiff(nil, before, after))
	require.ElementsMatch(t, want, diffSettings(before, after, nil, nil, UpdateSettingsRequest{}))
	require.Equal(t, service.DefaultOpenAIExcelJSONRawFieldsConfig(), buildOpenAISettingsDTO(nil).OpenAIExcelJSONRawFields)
	payload := buildOpenAISettingsDTO(after)
	payload.OpenAIExcelJSONRawFields.Code[0] = "local"
	payload.OpenAIExcelJSONRawFields.Methods["Tools.Run"].Code[0] = "local"
	require.Equal(t, "source", config.Code[0])
	require.Equal(t, "method", config.Methods["Tools.Run"].Code[0])
	var general dto.SystemSettings
	applyOpenAISettingsToSystemSettingsDTO(&general, after)
	general.OpenAIExcelJSONRawFields.Code[0] = "local"
	general.OpenAIExcelJSONRawFields.Methods["Tools.Run"].Code[0] = "local"
	require.Equal(t, "source", config.Code[0])
	require.Equal(t, "method", config.Methods["Tools.Run"].Code[0])
	target := &service.SystemSettings{}
	applyAdminOpenAIExcelJSONRawFieldsUpdate(target, after, service.OpenAIExcelJSONRawFieldsInput{})
	require.False(t, target.OpenAIExcelJSONRawFieldsSet)
	target.OpenAIExcelJSONRawFields.Code[0] = "local"
	require.Equal(t, "source", config.Code[0])
	applyAdminOpenAIExcelJSONRawFieldsUpdate(target, before, service.OpenAIExcelJSONRawFieldsInput{Config: &config})
	require.True(t, target.OpenAIExcelJSONRawFieldsSet)
	target.OpenAIExcelJSONRawFields.Methods["Tools.Run"].Code[0] = "local"
	require.Equal(t, "method", config.Methods["Tools.Run"].Code[0])
}
