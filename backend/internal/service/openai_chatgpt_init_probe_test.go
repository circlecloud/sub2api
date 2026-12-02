package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

const chatgptInitSampleBody = `{
  "type":"conversation_detail_metadata",
  "blocked_features":[{
    "name":"file_upload",
    "resets_after":"2026-05-10T05:46:48.275985+00:00",
    "resets_after_text":"58分钟 内",
    "limit":3.0,
    "description":"或者，等待额度于 13:46 后 重置。",
    "title":"你的上传限额已用尽。升级至 ChatGPT Plus，获享更高额度",
    "block_reason":null,
    "call_to_action":["get_plus"],
    "icon_image_url":null
  }],
  "model_limits":[],
  "limits_progress":[
    {"feature_name":"deep_research","remaining":5,"reset_after":"2026-06-09T04:49:45.267887+00:00"},
    {"feature_name":"file_upload","remaining":0,"reset_after":"2026-05-10T05:46:48.268279+00:00"},
    {"feature_name":"paste_text_to_file","remaining":3,"reset_after":"2026-05-11T04:49:45.268307+00:00"},
    {"feature_name":"image_gen","remaining":5,"reset_after":"2026-05-11T04:49:45.268314+00:00"}
  ],
  "default_model_slug":"auto",
  "atlas_mode_enabled":null
}`

func TestBuildOpenAIChatGPTInitExtraUpdates_Sample(t *testing.T) {
	t.Parallel()

	parsed, err := parseOpenAIChatGPTInitBody([]byte(chatgptInitSampleBody))
	require.NoError(t, err)

	now := time.Date(2026, 5, 10, 4, 48, 0, 0, time.UTC)
	updates := buildOpenAIChatGPTInitExtraUpdates(parsed, now)

	require.Equal(t, now.UTC().Format(time.RFC3339), updates["chatgpt_init_updated_at"])

	require.Equal(t, 0.0, updates["chatgpt_limits_file_upload_remaining"])
	require.Equal(t, 5.0, updates["chatgpt_limits_image_gen_remaining"])
	require.Equal(t, 5.0, updates["chatgpt_limits_deep_research_remaining"])
	require.Equal(t, 3.0, updates["chatgpt_limits_paste_text_to_file_remaining"])

	// RFC3339Nano formatting normalizes the timezone to Z.
	require.Equal(t, "2026-05-10T05:46:48.275985Z", updates["chatgpt_blocked_file_upload_resets_at"])
	require.Equal(t, 3.0, updates["chatgpt_blocked_file_upload_limit"])
	require.Equal(t, "你的上传限额已用尽。升级至 ChatGPT Plus，获享更高额度", updates["chatgpt_blocked_file_upload_title"])
	require.Equal(t, "或者，等待额度于 13:46 后 重置。", updates["chatgpt_blocked_file_upload_description"])
	require.Equal(t, "58分钟 内", updates["chatgpt_blocked_file_upload_resets_after_text"])
	require.Equal(t, "get_plus", updates["chatgpt_blocked_file_upload_call_to_action"])
	require.Equal(t, true, updates["chatgpt_blocked_file_upload_active"])

	// image_gen 本次没有 blocked 记录：清空 blocked 状态字段，但不触碰历史 limit/resets_at 快照。
	require.NotContains(t, updates, "chatgpt_blocked_image_gen_resets_at")
	require.NotContains(t, updates, "chatgpt_blocked_image_gen_limit")
	require.Nil(t, updates["chatgpt_blocked_image_gen_title"])
	require.Nil(t, updates["chatgpt_blocked_image_gen_description"])
	require.Nil(t, updates["chatgpt_blocked_image_gen_resets_after_text"])
	require.Nil(t, updates["chatgpt_blocked_image_gen_call_to_action"])
	require.Nil(t, updates["chatgpt_blocked_image_gen_block_reason"])
	require.Equal(t, false, updates["chatgpt_blocked_image_gen_active"])
}

func TestBuildOpenAIChatGPTInitExtraUpdates_NilResponse(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	updates := buildOpenAIChatGPTInitExtraUpdates(nil, now)
	require.Equal(t, now.UTC().Format(time.RFC3339), updates["chatgpt_init_updated_at"])
	for _, feature := range chatgptInitTrackedFeatures {
		require.Nil(t, updates["chatgpt_limits_"+feature+"_remaining"])
		require.NotContains(t, updates, "chatgpt_blocked_"+feature+"_resets_at")
		require.Nil(t, updates["chatgpt_blocked_"+feature+"_title"])
		require.Nil(t, updates["chatgpt_blocked_"+feature+"_description"])
		require.Equal(t, false, updates["chatgpt_blocked_"+feature+"_active"])
	}
}

func TestBuildOpenAIChatGPTInitExtraUpdates_BlockedFeatureMarksUnknownResetAndPreservesLimit(t *testing.T) {
	t.Parallel()

	parsed, err := parseOpenAIChatGPTInitBody([]byte(`{
		"blocked_features":[{
			"name":"file_upload",
			"title":"上传暂不可用",
			"description":"等待额度恢复"
		}]
	}`))
	require.NoError(t, err)

	updates := buildOpenAIChatGPTInitExtraUpdates(parsed, time.Date(2026, 5, 10, 4, 48, 0, 0, time.UTC))

	require.NotContains(t, updates, "chatgpt_blocked_file_upload_limit")
	require.Contains(t, updates, "chatgpt_blocked_file_upload_resets_at")
	require.Nil(t, updates["chatgpt_blocked_file_upload_resets_at"])
	require.Equal(t, "上传暂不可用", updates["chatgpt_blocked_file_upload_title"])
	require.Equal(t, "等待额度恢复", updates["chatgpt_blocked_file_upload_description"])
	require.Equal(t, true, updates["chatgpt_blocked_file_upload_active"])
}

func TestBuildOpenAIChatGPTInitExtraUpdates_BlockedFeatureUsesCurrentLimitsReset(t *testing.T) {
	t.Parallel()
	parsed, err := parseOpenAIChatGPTInitBody([]byte(`{
		"blocked_features":[{"name":"image_gen","title":"图片额度已用尽"}],
		"limits_progress":[{"feature_name":"image_gen","remaining":0,"reset_after":"2030-01-01T00:00:00Z"}]
	}`))
	require.NoError(t, err)
	updates := buildOpenAIChatGPTInitExtraUpdates(parsed, time.Date(2029, 12, 31, 0, 0, 0, 0, time.UTC))
	require.Equal(t, true, updates["chatgpt_blocked_image_gen_active"])
	require.Equal(t, "2030-01-01T00:00:00Z", updates["chatgpt_blocked_image_gen_resets_at"])
	require.Equal(t, 0.0, updates["chatgpt_limits_image_gen_remaining"])
}

func TestBuildOpenAIChatGPTInitExtraUpdates_OnlyLimitsProgressClearsBlockedStateButPreservesBlockedLimitSnapshot(t *testing.T) {
	t.Parallel()

	parsed, err := parseOpenAIChatGPTInitBody([]byte(`{
		"limits_progress":[
			{"feature_name":"image_gen","remaining":9,"reset_after":"2030-01-01T00:00:00Z"}
		]
	}`))
	require.NoError(t, err)

	updates := buildOpenAIChatGPTInitExtraUpdates(parsed, time.Date(2029, 12, 31, 0, 0, 0, 0, time.UTC))

	require.Equal(t, 9.0, updates["chatgpt_limits_image_gen_remaining"])
	require.Equal(t, "2030-01-01T00:00:00Z", updates["chatgpt_limits_image_gen_reset_at"])
	require.NotContains(t, updates, "chatgpt_blocked_image_gen_limit")
	require.NotContains(t, updates, "chatgpt_blocked_image_gen_resets_at")
	require.Nil(t, updates["chatgpt_blocked_image_gen_title"])
	require.Nil(t, updates["chatgpt_blocked_image_gen_description"])
	require.Nil(t, updates["chatgpt_blocked_image_gen_resets_after_text"])
	require.Nil(t, updates["chatgpt_blocked_image_gen_call_to_action"])
	require.Nil(t, updates["chatgpt_blocked_image_gen_block_reason"])
	require.Equal(t, false, updates["chatgpt_blocked_image_gen_active"])
}

func TestBuildOpenAIChatGPTInitExtraUpdates_BlockedFeatureUpdatesExplicitLimitAndResetsAfter(t *testing.T) {
	t.Parallel()

	parsed, err := parseOpenAIChatGPTInitBody([]byte(`{
		"blocked_features":[{
			"name":"image_gen",
			"limit":12,
			"resets_after":"2030-01-02T03:04:05Z",
			"title":"图片额度已用尽"
		}]
	}`))
	require.NoError(t, err)

	updates := buildOpenAIChatGPTInitExtraUpdates(parsed, time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))

	require.Equal(t, 12.0, updates["chatgpt_blocked_image_gen_limit"])
	require.Equal(t, "2030-01-02T03:04:05Z", updates["chatgpt_blocked_image_gen_resets_at"])
	require.Equal(t, "图片额度已用尽", updates["chatgpt_blocked_image_gen_title"])
	require.Equal(t, true, updates["chatgpt_blocked_image_gen_active"])
}

func TestProbeOpenAIChatGPTInit(t *testing.T) {
	t.Run("success posts browser init payload and parses sample body", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, http.MethodPost, r.Method)
			require.Equal(t, "application/json", r.Header.Get("Content-Type"))
			require.Equal(t, "*/*", r.Header.Get("Accept"))
			require.Equal(t, "/backend-api/conversation/init", r.Header.Get("X-Openai-Target-Path"))
			require.Equal(t, "/backend-api/conversation/init", r.Header.Get("X-Openai-Target-Route"))
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.JSONEq(t, `{"requested_default_model":null,"conversation_id":null,"timezone_offset_min":-480}`, string(body))
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(chatgptInitSampleBody))
		}))
		defer server.Close()

		client := req.C()
		// 覆盖默认 URL 以命中本地 server；通过 req 客户端的 RequestMiddleware 来做一次转发。
		origURL := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
		defer origURL()

		headers := http.Header{}
		headers.Set("Authorization", "Bearer test")

		resp, err := probeOpenAIChatGPTInit(context.Background(), client, headers)
		require.NoError(t, err)
		require.NotNil(t, resp)
		require.Len(t, resp.BlockedFeatures, 1)
		require.Equal(t, "file_upload", resp.BlockedFeatures[0].Name)
		require.NotNil(t, resp.BlockedFeatures[0].Limit)
		require.Equal(t, 3.0, *resp.BlockedFeatures[0].Limit)

		var imageGen *openAIChatGPTLimitProgress
		for i := range resp.LimitsProgress {
			if resp.LimitsProgress[i].FeatureName == "image_gen" {
				imageGen = &resp.LimitsProgress[i]
				break
			}
		}
		require.NotNil(t, imageGen)
		require.NotNil(t, imageGen.Remaining)
		require.Equal(t, 5.0, *imageGen.Remaining)
	})

	t.Run("non 2xx returns error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"detail":"rate limited"}`))
		}))
		defer server.Close()

		client := req.C()
		restore := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
		defer restore()

		resp, err := probeOpenAIChatGPTInit(context.Background(), client, nil)
		require.Error(t, err)
		require.Nil(t, resp)
	})
}

// openAIChatGPTConversationInitURLForTest 临时替换 probe 用的 URL，返回一个还原函数。
func openAIChatGPTConversationInitURLForTest(newURL string) func() {
	prev := chatgptInitTestOverrideURL
	chatgptInitTestOverrideURL = newURL
	return func() { chatgptInitTestOverrideURL = prev }
}
