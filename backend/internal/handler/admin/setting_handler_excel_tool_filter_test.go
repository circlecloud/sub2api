package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

var excelToolFilterSettingsPaths = []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"}

func excelToolFilterSettingsRequest(t *testing.T, router *gin.Engine, method, path, body string, status int) service.OpenAIExcelToolFilterConfig {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, status, rec.Code, rec.Body.String())
	if status != http.StatusOK {
		return service.OpenAIExcelToolFilterConfig{}
	}
	var response struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
	require.Contains(t, response.Data, service.SettingKeyOpenAIExcelToolFilter)
	var got service.OpenAIExcelToolFilterConfig
	require.NoError(t, json.Unmarshal(response.Data[service.SettingKeyOpenAIExcelToolFilter], &got))
	return got
}

func TestSettingHandler_ExcelToolFilterRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, path := range excelToolFilterSettingsPaths {
		t.Run(path, func(t *testing.T) {
			repo := newSettingHandlerRepoStub(map[string]string{service.SettingKeyOpenAIExcelBlankDeltaThreshold: "32", service.SettingKeyOpenAIExcelBlankDeltaAction: "error", service.SettingKeyOpenAIExcelRetryIntervals: "[3,7]"})
			svc := service.NewSettingService(repo, &config.Config{})
			router := excelJSONRawSettingsTestRouter(svc)
			defaults := service.DefaultOpenAIExcelToolFilterConfig()
			for _, endpoint := range excelToolFilterSettingsPaths {
				require.Equal(t, defaults, excelToolFilterSettingsRequest(t, router, http.MethodGet, endpoint, "", http.StatusOK))
			}
			require.NotContains(t, repo.values, service.SettingKeyOpenAIExcelToolFilter)
			for _, mode := range []string{"whitelist", "blacklist", "off"} {
				want := service.OpenAIExcelToolFilterConfig{Mode: mode, Names: []string{"private.compute", "执行", "Private.compute", "a·b"}}
				body := `{"openai_excel_tool_filter":{"mode":"` + mode + `","names":[" private.compute ","执行","private.compute","Private.compute","a·b"]}}`
				require.Equal(t, want, excelToolFilterSettingsRequest(t, router, http.MethodPut, path, body, http.StatusOK))
				inFlight := svc.GetOpenAIExcelSettings(t.Context())
				require.Equal(t, want, inFlight.ToolFilter)
				stored := repo.values[service.SettingKeyOpenAIExcelToolFilter]
				for _, endpoint := range excelToolFilterSettingsPaths {
					require.Equal(t, want, excelToolFilterSettingsRequest(t, router, http.MethodGet, endpoint, "", http.StatusOK))
					require.Equal(t, want, excelToolFilterSettingsRequest(t, router, http.MethodPut, endpoint, `{}`, http.StatusOK))
					require.Equal(t, want, excelToolFilterSettingsRequest(t, router, http.MethodPut, endpoint, `{"site_name":"updated"}`, http.StatusOK))
					require.Equal(t, stored, repo.values[service.SettingKeyOpenAIExcelToolFilter])
				}
				require.Equal(t, defaults, excelToolFilterSettingsRequest(t, router, http.MethodPut, path, `{"openai_excel_tool_filter":null}`, http.StatusOK))
				require.Equal(t, want, inFlight.ToolFilter)
			}
			want := service.OpenAIExcelToolFilterConfig{Mode: "blacklist", Names: []string{}}
			require.Equal(t, want, excelToolFilterSettingsRequest(t, router, http.MethodPut, path, `{"openai_excel_tool_filter":{"mode":"blacklist","names":[]}}`, http.StatusOK))
			got := svc.GetOpenAIExcelSettings(t.Context())
			require.Equal(t, want, got.ToolFilter)
			require.Equal(t, 32, got.BlankDeltaThreshold)
			require.Equal(t, "error", got.BlankDeltaAction)
			require.Equal(t, []int{3, 7}, got.RetryIntervals)
			require.Equal(t, service.ExcelToolProtocolRAW, got.ToolTransport.Default)
			require.Equal(t, service.DefaultOpenAIExcelJSONRawFieldsConfig(), got.JSONRawFields)
		})
	}
}

func TestSettingHandler_ExcelToolFilterInvalidBeforeAnyWrites(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, path := range excelToolFilterSettingsPaths {
		t.Run(path, func(t *testing.T) {
			stored := `{"mode":"blacklist","names":["blocked"]}`
			repo := newSettingHandlerRepoStub(map[string]string{service.SettingKeyOpenAIExcelToolFilter: stored})
			router := excelJSONRawSettingsTestRouter(service.NewSettingService(repo, &config.Config{}))
			for _, raw := range []string{
				`{}`, `[]`, `{"mode":"off"}`, `{"names":[]}`, `{"mode":"OFF","names":[]}`,
				`{"mode":"off","names":null}`, `{"mode":"off","names":[null]}`, `{"mode":"off","names":[7]}`,
				`{"mode":"off","names":[".bad"]}`, `{"mode":"off","names":["-bad"]}`, `{"mode":"off","names":["a*b"]}`,
				`{"mode":"off","names":["\ud800"]}`, `{"mode":"off","names":["a\u200cb"]}`,
				`{"mode":"off","names":["\u037a"]}`, `{"mode":"off","names":[],"unknown":true}`,
				`{"mode":"off","mode":"whitelist","names":[]}`,
			} {
				body := `{"site_name":"must-not-write","openai_excel_tool_filter":` + raw + `}`
				excelToolFilterSettingsRequest(t, router, http.MethodPut, path, body, http.StatusBadRequest)
				require.Zero(t, repo.setMultipleCalls, body)
				require.Equal(t, map[string]string{service.SettingKeyOpenAIExcelToolFilter: stored}, repo.values)
			}
			excelToolFilterSettingsRequest(t, router, http.MethodPut, path, `{"openai_excel_tool_filter":null,"openai_excel_tool_filter":null}`, http.StatusBadRequest)
			require.Zero(t, repo.setMultipleCalls)
		})
	}
}

func TestSettingHandler_ExcelToolFilterCorruptStorageReadableAndOmitted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, path := range excelToolFilterSettingsPaths {
		for _, raw := range []string{"broken-stored-filter", `{"mode":"blacklist","names":null}`, `{"mode":"blacklist","names":["blocked"],"names":[]}`, `{"mode":"off","names":[false]}`} {
			t.Run(path+raw, func(t *testing.T) {
				repo := newSettingHandlerRepoStub(map[string]string{service.SettingKeyOpenAIExcelToolFilter: raw})
				svc := service.NewSettingService(repo, &config.Config{})
				router := excelJSONRawSettingsTestRouter(svc)
				want := service.DefaultOpenAIExcelToolFilterConfig()
				if strings.Contains(raw, `"off"`) {
					want.Mode = "off"
				}
				for _, endpoint := range excelToolFilterSettingsPaths {
					require.Equal(t, want, excelToolFilterSettingsRequest(t, router, http.MethodGet, endpoint, "", http.StatusOK))
					require.Equal(t, raw, repo.values[service.SettingKeyOpenAIExcelToolFilter])
					require.Equal(t, want, excelToolFilterSettingsRequest(t, router, http.MethodPut, endpoint, `{"openai_excel_blank_delta_threshold":23}`, http.StatusOK))
					require.Equal(t, raw, repo.values[service.SettingKeyOpenAIExcelToolFilter])
				}
				excelToolFilterSettingsRequest(t, router, http.MethodPut, path, `{"openai_excel_tool_filter":{"mode":"whitelist","names":["fixed"]}}`, http.StatusOK)
				require.JSONEq(t, `{"mode":"whitelist","names":["fixed"]}`, repo.values[service.SettingKeyOpenAIExcelToolFilter])
				excelToolFilterSettingsRequest(t, router, http.MethodPut, path, `{"openai_excel_tool_filter":null}`, http.StatusOK)
				require.Equal(t, service.DefaultOpenAIExcelToolFilterConfig(), svc.GetOpenAIExcelSettings(t.Context()).ToolFilter)
			})
		}
	}
}

func TestSettingHandler_ExcelToolFilterAuditDTOAndPresence(t *testing.T) {
	before := &service.SystemSettings{}
	config := service.OpenAIExcelToolFilterConfig{Mode: "blacklist", Names: []string{"blocked"}}
	after := &service.SystemSettings{OpenAIExcelToolFilter: &config}
	want := []string{service.SettingKeyOpenAIExcelToolFilter}
	require.Equal(t, want, appendAdminOpenAIDiff(nil, before, after))
	require.ElementsMatch(t, want, diffSettings(before, after, nil, nil, UpdateSettingsRequest{}))
	require.Equal(t, service.DefaultOpenAIExcelToolFilterConfig(), buildOpenAISettingsDTO(nil).OpenAIExcelToolFilter)
	payload := buildOpenAISettingsDTO(after)
	payload.OpenAIExcelToolFilter.Names[0] = "local"
	var general dto.SystemSettings
	applyOpenAISettingsToSystemSettingsDTO(&general, after)
	general.OpenAIExcelToolFilter.Names[0] = "local"
	require.Equal(t, "blocked", config.Names[0])
	target := &service.SystemSettings{}
	applyAdminOpenAIExcelToolFilterUpdate(target, after, service.OpenAIExcelToolFilterInput{})
	require.False(t, target.OpenAIExcelToolFilterSet)
	target.OpenAIExcelToolFilter.Names[0] = "local"
	require.Equal(t, "blocked", config.Names[0])
	applyAdminOpenAIExcelToolFilterUpdate(target, before, service.OpenAIExcelToolFilterInput{Config: &config})
	require.True(t, target.OpenAIExcelToolFilterSet)
	target.OpenAIExcelToolFilter.Names[0] = "local"
	require.Equal(t, "blocked", config.Names[0])
	require.Contains(t, omittedSettingKeys(map[string]json.RawMessage{}), service.SettingKeyOpenAIExcelToolFilter)
	require.NotContains(t, omittedSettingKeys(map[string]json.RawMessage{service.SettingKeyOpenAIExcelToolFilter: json.RawMessage(`null`)}), service.SettingKeyOpenAIExcelToolFilter)
}

type excelToolFilterHandlerInterleaveRepo struct {
	*settingHandlerRepoStub
	beforeWrite      func()
	runtimeReadError error
}

func (repo *excelToolFilterHandlerInterleaveRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	for _, key := range keys {
		if key == service.SettingKeyOpenAIExcelToolFilter && repo.runtimeReadError != nil {
			return nil, repo.runtimeReadError
		}
	}
	return repo.settingHandlerRepoStub.GetMultiple(ctx, keys)
}

func (repo *excelToolFilterHandlerInterleaveRepo) SetMultiple(ctx context.Context, values map[string]string) error {
	if repo.beforeWrite != nil {
		hook := repo.beforeWrite
		repo.beforeWrite = nil
		hook()
	}
	return repo.settingHandlerRepoStub.SetMultiple(ctx, values)
}

func TestSettingHandler_ExcelToolFilterTwoWriteEntriesInterleave(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, outerPath := range excelToolFilterSettingsPaths {
		for _, outerFilter := range []bool{false, true} {
			for _, readFailure := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/filter=%v/readFailure=%v", outerPath, outerFilter, readFailure), func(t *testing.T) {
					repo := &excelToolFilterHandlerInterleaveRepo{settingHandlerRepoStub: newSettingHandlerRepoStub(map[string]string{})}
					svc := service.NewSettingService(repo, &config.Config{})
					router := excelJSONRawSettingsTestRouter(svc)
					excelToolFilterSettingsRequest(t, router, http.MethodPut, outerPath, `{"openai_excel_tool_filter":null}`, http.StatusOK)
					innerPath := excelToolFilterSettingsPaths[0]
					if innerPath == outerPath {
						innerPath = excelToolFilterSettingsPaths[1]
					}
					want := service.OpenAIExcelToolFilterConfig{Mode: "blacklist", Names: []string{"blocked"}}
					outerBody, innerBody := `{"openai_excel_blank_delta_threshold":29}`, `{"openai_excel_tool_filter":{"mode":"blacklist","names":["blocked"]}}`
					if outerFilter {
						outerBody, innerBody = innerBody, outerBody
					}
					repo.beforeWrite = func() {
						excelToolFilterSettingsRequest(t, router, http.MethodPut, innerPath, innerBody, http.StatusOK)
						if readFailure {
							repo.runtimeReadError = errors.New("temporary storage read failure")
						}
					}
					require.Equal(t, want, excelToolFilterSettingsRequest(t, router, http.MethodPut, outerPath, outerBody, http.StatusOK))
					require.JSONEq(t, `{"mode":"blacklist","names":["blocked"]}`, repo.values[service.SettingKeyOpenAIExcelToolFilter])
					require.Equal(t, want, svc.GetOpenAIExcelSettings(t.Context()).ToolFilter)
				})
			}
		}
	}
}
