package admin

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func intelligenceSettingsAPIFixture(t *testing.T, paths []string, decode func([]byte) service.OpenAIIntelligenceDetectionConfig) (*settingHandlerRepoStub, *gin.Engine, func(string, string, string) service.OpenAIIntelligenceDetectionConfig) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyOpenAIIntelligenceDetection: `{"engine":"lm-detector","enabled":false,"revision":"stable","policy_activation_revision":"stable-policy","rules":[]}`,
	})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET(paths[0], handler.GetSettings)
	router.PUT(paths[0], handler.UpdateSettings)
	router.GET(paths[1], handler.GetOpenAISettings)
	router.PUT(paths[1], handler.UpdateOpenAISettings)
	return repo, router, func(method, endpoint, payload string) service.OpenAIIntelligenceDetectionConfig {
		t.Helper()
		req := httptest.NewRequest(method, endpoint, strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var envelope struct {
			Data struct {
				Config json.RawMessage `json:"openai_intelligence_detection"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
		return decode(envelope.Data.Config)
	}
}

func TestIntelligenceSamplingSettingsAPIRoundTrip(t *testing.T) {
	paths := []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			decode := func(raw []byte) service.OpenAIIntelligenceDetectionConfig {
				t.Helper()
				var fields map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(raw, &fields))
				for _, field := range []string{"match_pass_rate", "mismatch_pass_rate", "request_error_retry_count", "linked_model_rules_oauth_only"} {
					require.Contains(t, fields, field)
				}
				var got service.OpenAIIntelligenceDetectionConfig
				require.NoError(t, json.Unmarshal(raw, &got))
				return got
			}
			repo, router, request := intelligenceSettingsAPIFixture(t, paths, decode)
			for _, endpoint := range paths {
				got := request(http.MethodGet, endpoint, "")
				require.Equal(t, float64(60), got.MatchPassRate)
				require.Equal(t, float64(95), got.MismatchPassRate)
				require.Equal(t, 1, got.RequestErrorRetryCount)
				require.True(t, got.LinkedModelRulesOAuthOnly)
			}
			for _, tc := range []struct {
				payload         string
				match, mismatch float64
				retries         int
			}{
				{`{}`, 60, 95, 1},
				{`{"match_pass_rate":0,"mismatch_pass_rate":0,"request_error_retry_count":0}`, 0, 0, 0},
				{`{"match_pass_rate":0}`, 0, 95, 1},
				{`{"match_pass_rate":62.125,"mismatch_pass_rate":98.75,"request_error_retry_count":2}`, 62.125, 98.75, 2},
			} {
				check := func(got service.OpenAIIntelligenceDetectionConfig) {
					t.Helper()
					require.Equal(t, tc.match, got.MatchPassRate)
					require.Equal(t, tc.mismatch, got.MismatchPassRate)
					require.Equal(t, tc.retries, got.RequestErrorRetryCount)
				}
				check(request(http.MethodPut, path, `{"openai_intelligence_detection":`+tc.payload+`}`))
				for _, key := range []string{service.SettingKeyOpenAIIntelligenceDetection, "intelligence_detection:lm-detector:config"} {
					check(decode([]byte(repo.values[key])))
				}
				for _, endpoint := range paths {
					check(request(http.MethodGet, endpoint, ""))
				}
			}
			for _, payload := range []string{
				`{"match_pass_rate":-1}`, `{"match_pass_rate":100.01}`, `{"match_pass_rate":null}`, `{"match_pass_rate":"60"}`, `{"match_pass_rate":1e1000}`,
				`{"mismatch_pass_rate":-1}`, `{"mismatch_pass_rate":100.01}`, `{"mismatch_pass_rate":null}`, `{"mismatch_pass_rate":"95"}`,
				`{"request_error_retry_count":-1}`, `{"request_error_retry_count":1.5}`, `{"request_error_retry_count":null}`, `{"request_error_retry_count":"1"}`, `{"request_error_retry_count":9007199254740991}`,
				`{"linked_model_rules_oauth_only":null}`, `{"linked_model_rules_oauth_only":"false"}`, `{"linked_model_rules_oauth_only":0}`,
			} {
				before := maps.Clone(repo.values)
				req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(`{"openai_intelligence_detection":`+payload+`}`))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
				require.Equal(t, before, repo.values)
			}
			got := request(http.MethodPut, path, `{}`)
			require.Equal(t, float64(62.125), got.MatchPassRate)
			require.Equal(t, float64(98.75), got.MismatchPassRate)
			require.Equal(t, 2, got.RequestErrorRetryCount)
			got = request(http.MethodPut, path, `{"openai_intelligence_detection":{"linked_model_rules_oauth_only":false}}`)
			require.False(t, got.LinkedModelRulesOAuthOnly)
			for _, key := range []string{service.SettingKeyOpenAIIntelligenceDetection, "intelligence_detection:lm-detector:config"} {
				require.False(t, decode([]byte(repo.values[key])).LinkedModelRulesOAuthOnly)
			}
			for _, endpoint := range paths {
				require.False(t, request(http.MethodGet, endpoint, "").LinkedModelRulesOAuthOnly)
			}
			require.False(t, request(http.MethodPut, path, `{}`).LinkedModelRulesOAuthOnly)
			require.True(t, request(http.MethodPut, path, `{"openai_intelligence_detection":{}}`).LinkedModelRulesOAuthOnly)
		})
	}
}

func TestIntelligenceSettingsModeRoundTrip(t *testing.T) {
	for _, mode := range []string{"", service.IntelligenceModeObserve, service.IntelligenceModeEnable, service.IntelligenceModeDisabled} {
		t.Run("mode_"+mode, func(t *testing.T) {
			modeField := ""
			if mode != "" {
				modeField = `,"mode":"` + mode + `"`
			}
			payload := `{"openai_intelligence_detection":{"enabled":true,"rules":[{"model":"model","question":"q","expected_answer":"a"` + modeField + `}]}}`
			var req UpdateOpenAISettingsRequest
			require.NoError(t, json.Unmarshal([]byte(payload), &req))
			target := &service.SystemSettings{}
			applyAdminOpenAISettingsUpdate(target, &service.SystemSettings{}, req)
			normalized, err := service.NormalizeOpenAIIntelligenceDetectionConfig(target.OpenAIIntelligenceDetection)
			require.NoError(t, err)
			target.OpenAIIntelligenceDetection = normalized
			expected := mode
			if expected == "" {
				expected = service.IntelligenceModeObserve
			}
			dto := buildOpenAISettingsDTO(target)
			require.Equal(t, expected, dto.OpenAIIntelligenceDetection.Rules[0].Mode)
			raw, err := json.Marshal(dto)
			require.NoError(t, err)
			var roundTrip UpdateOpenAISettingsRequest
			require.NoError(t, json.Unmarshal(raw, &roundTrip))
			require.NotNil(t, roundTrip.OpenAIIntelligenceDetection)
			require.Equal(t, expected, roundTrip.OpenAIIntelligenceDetection.Rules[0].Mode)
			dto.OpenAIIntelligenceDetection.Rules[0].Mode = "mutated"
			require.Equal(t, expected, target.OpenAIIntelligenceDetection.Rules[0].Mode)
		})
	}
}

func TestIntelligenceFingerprintSettingsRoundTrip(t *testing.T) {
	var req UpdateOpenAISettingsRequest
	require.NoError(t, json.Unmarshal([]byte(`{"openai_intelligence_detection":{"enabled":false,"global_default_enabled":true,"bank_auto_update_enabled":true,"parallel_requests":true,"loose_mode":true,"rules":[{"model":"request-alias","expected_model_id":"candidate-label","mode":"observe"}]}}`), &req))
	target := &service.SystemSettings{}
	applyAdminOpenAISettingsUpdate(target, &service.SystemSettings{}, req)
	normalized, err := service.NormalizeOpenAIIntelligenceDetectionConfig(target.OpenAIIntelligenceDetection)
	require.NoError(t, err)
	target.OpenAIIntelligenceDetection = normalized
	dto := buildOpenAISettingsDTO(target)
	raw, err := json.Marshal(dto)
	require.NoError(t, err)
	var roundTrip UpdateOpenAISettingsRequest
	require.NoError(t, json.Unmarshal(raw, &roundTrip))
	require.NotNil(t, roundTrip.OpenAIIntelligenceDetection)
	got := roundTrip.OpenAIIntelligenceDetection
	require.False(t, got.Enabled)
	require.True(t, got.GlobalDefaultEnabled)
	require.True(t, got.BankAutoUpdateEnabled)
	require.True(t, got.ParallelRequests)
	require.True(t, got.LooseMode)
	require.Len(t, got.Rules, 1)
	require.Equal(t, "request-alias", got.Rules[0].Model)
	require.Empty(t, got.Rules[0].ExpectedModelID)
	require.NotContains(t, string(raw), `"expected_model_id"`)
	require.Equal(t, "request-alias", normalized.Rules[0].ExpectedModelID)
	require.Equal(t, service.IntelligenceModeObserve, got.Rules[0].Mode)
	dto.OpenAIIntelligenceDetection.Rules[0].ExpectedModelID = "changed"
	require.Equal(t, "request-alias", target.OpenAIIntelligenceDetection.Rules[0].ExpectedModelID)
}

func TestIntelligenceSettingsDTOAndPartialUpdate(t *testing.T) {
	previous := &service.SystemSettings{OpenAIIntelligenceDetection: service.OpenAIIntelligenceDetectionConfig{Enabled: true, IntervalMinutes: 20, HistoryCount: 5, Rules: []service.OpenAIIntelligenceDetectionRule{{Model: "model", Question: "question", ExpectedAnswer: "answer", Attachments: []service.OpenAIIntelligenceDetectionAttachment{{Filename: "x.txt", MIMEType: "text/plain", DataBase64: "YQ=="}}}}}}
	target := &service.SystemSettings{}
	var req UpdateOpenAISettingsRequest
	require.NoError(t, json.Unmarshal([]byte(`{}`), &req))
	applyAdminOpenAISettingsUpdate(target, previous, req)
	expected := previous.OpenAIIntelligenceDetection
	expected.ModelMappings = []service.OpenAIIntelligenceModelMapping{}
	expected.ConditionRules = []service.IntelligenceConditionRule{}
	expected.DegradedModelRules = []service.OpenAIIntelligenceDegradedModelRule{}
	expected.LinkedModelRules = []service.OpenAIIntelligenceLinkedModelRule{}
	require.Equal(t, expected, target.OpenAIIntelligenceDetection)
	require.NotNil(t, target.OpenAIIntelligenceDetection.LinkedModelRules)
	require.Empty(t, target.OpenAIIntelligenceDetection.LinkedModelRules)
	require.Nil(t, previous.OpenAIIntelligenceDetection.ModelMappings)
	require.Nil(t, previous.OpenAIIntelligenceDetection.LinkedModelRules)
	target.OpenAIIntelligenceDetection.Rules[0].Attachments[0].Filename = "changed"
	require.Equal(t, "x.txt", previous.OpenAIIntelligenceDetection.Rules[0].Attachments[0].Filename)
	dto := buildOpenAISettingsDTO(previous)
	raw, err := json.Marshal(dto)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"openai_intelligence_detection"`)
	require.Contains(t, string(raw), `"model_mappings":[]`)
	require.Contains(t, string(raw), `"linked_model_rules":[]`)
	require.Contains(t, string(raw), `"linked_model_rules_oauth_only":true`)
	require.Contains(t, string(raw), `"match_pass_rate":60`)
	require.Contains(t, string(raw), `"mismatch_pass_rate":95`)
	require.Contains(t, string(raw), `"request_error_retry_count":1`)
	require.Nil(t, previous.OpenAIIntelligenceDetection.LinkedModelRules)
	dto.OpenAIIntelligenceDetection.Rules[0].Question = "mutated"
	require.Equal(t, "question", previous.OpenAIIntelligenceDetection.Rules[0].Question)
	require.NoError(t, json.Unmarshal([]byte(`{"openai_intelligence_detection":{"enabled":false,"interval_minutes":20,"history_count":5,"rules":[]}}`), &req))
	applyAdminOpenAISettingsUpdate(target, previous, req)
	require.False(t, target.OpenAIIntelligenceDetection.Enabled)
	changed := appendAdminOpenAIDiff(nil, previous, target)
	require.Contains(t, changed, "openai_intelligence_detection")
	require.NotContains(t, strings.Join(changed, " "), "YQ==")
	var generic UpdateSettingsRequest
	require.NoError(t, json.Unmarshal([]byte(`{"openai_intelligence_detection":{"enabled":false,"rules":[]}}`), &generic))
	require.NotNil(t, generic.OpenAIIntelligenceDetection)
}

func TestIntelligenceTaskLimitsSettingsAPIRoundTrip(t *testing.T) {
	paths := []string{"/api/v1/admin/settings", "/api/v1/admin/settings/openai"}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			repo, router, request := intelligenceSettingsAPIFixture(t, paths, func(raw []byte) service.OpenAIIntelligenceDetectionConfig {
				t.Helper()
				var got service.OpenAIIntelligenceDetectionConfig
				require.NoError(t, json.Unmarshal(raw, &got))
				return got
			})
			for _, endpoint := range paths {
				got := request(http.MethodGet, endpoint, "")
				require.Equal(t, 4, got.AutoMaxAccounts)
				require.Equal(t, 2, got.AutoMaxTasksPerAccount)
			}
			for _, limits := range []struct {
				payload         string
				accounts, tasks int
			}{
				{`{}`, 4, 2},
				{`{"auto_max_accounts":0,"auto_max_tasks_per_account":0}`, 4, 2},
				{`{"auto_max_accounts":9,"auto_max_tasks_per_account":3}`, 9, 3},
				{`{"auto_max_accounts":64,"auto_max_tasks_per_account":20}`, 64, 20},
			} {
				got := request(http.MethodPut, path, `{"openai_intelligence_detection":`+limits.payload+`}`)
				require.Equal(t, limits.accounts, got.AutoMaxAccounts)
				require.Equal(t, limits.tasks, got.AutoMaxTasksPerAccount)
				require.Equal(t, "stable", got.Revision)
				require.Equal(t, "stable-policy", got.PolicyActivationRevision)
				for _, key := range []string{service.SettingKeyOpenAIIntelligenceDetection, "intelligence_detection:lm-detector:config"} {
					var stored service.OpenAIIntelligenceDetectionConfig
					require.NoError(t, json.Unmarshal([]byte(repo.values[key]), &stored))
					require.Equal(t, limits.accounts, stored.AutoMaxAccounts)
					require.Equal(t, limits.tasks, stored.AutoMaxTasksPerAccount)
				}
				for _, endpoint := range paths {
					read := request(http.MethodGet, endpoint, "")
					require.Equal(t, limits.accounts, read.AutoMaxAccounts)
					require.Equal(t, limits.tasks, read.AutoMaxTasksPerAccount)
				}
			}
			for _, payload := range []string{
				`{"auto_max_accounts":-1}`, `{"auto_max_accounts":65}`, `{"auto_max_accounts":1.5}`, `{"auto_max_accounts":"4"}`,
				`{"auto_max_tasks_per_account":-1}`, `{"auto_max_tasks_per_account":21}`, `{"auto_max_tasks_per_account":1.5}`, `{"auto_max_tasks_per_account":"2"}`,
			} {
				before := maps.Clone(repo.values)
				req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(`{"openai_intelligence_detection":`+payload+`}`))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
				require.Equal(t, before, repo.values, "invalid limits must not write settings")
			}
			got := request(http.MethodPut, path, `{}`)
			require.Equal(t, 64, got.AutoMaxAccounts)
			require.Equal(t, 20, got.AutoMaxTasksPerAccount)
		})
	}
}
