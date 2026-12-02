//go:build unit

package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCopyOpenAIUsageFromResponsesUsageTrustsCanonicalCacheCreationValue(t *testing.T) {
	usage := &apicompat.ResponsesUsage{
		InputTokens:              20,
		OutputTokens:             2,
		CacheCreationInputTokens: 0,
		InputTokensDetails: &apicompat.ResponsesInputTokensDetails{
			CachedTokens:     3,
			CacheWriteTokens: 19,
		},
	}

	got := copyOpenAIUsageFromResponsesUsage(usage)

	require.Equal(t, 20, got.InputTokens)
	require.Equal(t, 3, got.CacheReadInputTokens)
	require.Zero(t, got.CacheCreationInputTokens)
}

func TestAnthropicStreamingTerminalUsagePreservesFullSnapshot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const fullUsage = `{"input_tokens":100,"output_tokens":40,"input_tokens_details":{"cached_tokens":5,"cache_write_tokens":10,"cache_write_tokens_details":{"ttl_30m_tokens":3,"ttl_12h_tokens":7},"text_tokens":80,"image_tokens":20},"output_tokens_details":{"text_tokens":30,"image_tokens":6,"reasoning_tokens":4}}`
	const failedResponse = `"id":"resp_usage","status":"failed","error":{"code":"invalid_request_error","message":"Content policy violation"}`
	fullSnapshot := OpenAIUsage{
		InputTokens:                 100,
		OutputTokens:                40,
		CacheReadInputTokens:        5,
		CacheCreationInputTokens:    10,
		CacheCreation30mInputTokens: 3,
		CacheCreation12hInputTokens: 7,
		TextInputTokens:             80,
		ImageInputTokens:            20,
		TextOutputTokens:            30,
		ImageOutputTokens:           6,
		ThinkingTokens:              4,
	}
	type usageTestCase struct {
		name     string
		prior    []string
		terminal string
		want     OpenAIUsage
		failed   bool
	}
	tests := []usageTestCase{
		{
			name:     "failed_nested_full_usage",
			terminal: fmt.Sprintf(`{"type":"response.failed","response":{%s,"usage":%s}}`, failedResponse, fullUsage),
			want:     fullSnapshot,
			failed:   true,
		},
		{
			name:     "failed_top_level_full_usage",
			terminal: fmt.Sprintf(`{"type":"response.failed","usage":%s,"response":{%s}}`, fullUsage, failedResponse),
			want:     fullSnapshot,
			failed:   true,
		},
		{
			name:     "nested_terminal_is_authoritative_over_outer_and_prior_usage",
			prior:    []string{`{"type":"response.in_progress","response":{"usage":{"input_tokens":2000,"output_tokens":1000}}}`},
			terminal: fmt.Sprintf(`{"type":"response.failed","usage":{"input_tokens":900,"output_tokens":500,"input_tokens_details":{"cache_write_tokens":90,"cache_write_tokens_details":{"ttl_30m_tokens":40,"ttl_12h_tokens":50}}},"response":{%s,"usage":%s}}`, failedResponse, fullUsage),
			want:     fullSnapshot,
			failed:   true,
		},
		{
			name:     "zero_nested_terminal_retains_prior_without_outer_contamination",
			prior:    []string{fmt.Sprintf(`{"type":"response.in_progress","response":{"usage":%s}}`, fullUsage)},
			terminal: fmt.Sprintf(`{"type":"response.failed","usage":{"input_tokens":900,"output_tokens":500},"response":{%s,"usage":{"input_tokens":0,"output_tokens":0}}}`, failedResponse),
			want:     fullSnapshot,
			failed:   true,
		},
		{
			name:     "empty_nested_terminal_retains_prior",
			prior:    []string{fmt.Sprintf(`{"type":"response.in_progress","response":{"usage":%s}}`, fullUsage)},
			terminal: fmt.Sprintf(`{"type":"response.failed","response":{%s,"usage":{}}}`, failedResponse),
			want:     fullSnapshot,
			failed:   true,
		},
		{
			name: "sparse_progressive_usage_retains_other_dimensions",
			prior: []string{
				fmt.Sprintf(`{"type":"response.in_progress","response":{"usage":%s}}`, fullUsage),
				`{"type":"response.in_progress","usage":{"input_tokens":90}}`,
			},
			terminal: fmt.Sprintf(`{"type":"response.failed","response":{%s}}`, failedResponse),
			want: OpenAIUsage{
				InputTokens: 90, OutputTokens: 40, CacheReadInputTokens: 5,
				CacheCreationInputTokens: 10, CacheCreation30mInputTokens: 3, CacheCreation12hInputTokens: 7,
				TextInputTokens: 90, ImageInputTokens: 20, TextOutputTokens: 30, ImageOutputTokens: 6, ThinkingTokens: 4,
			},
			failed: true,
		},
		{
			name:     "nonzero_terminal_rejects_prior_images_above_authoritative_totals",
			prior:    []string{fmt.Sprintf(`{"type":"response.in_progress","response":{"usage":%s}}`, fullUsage)},
			terminal: fmt.Sprintf(`{"type":"response.failed","response":{%s,"usage":{"input_tokens":2,"output_tokens":0,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0}}}}`, failedResponse),
			want:     OpenAIUsage{InputTokens: 2, TextInputTokens: 2},
			failed:   true,
		},
		{
			name:     "failed_terminal_merges_hosted_tool_image_usage",
			terminal: fmt.Sprintf(`{"type":"response.failed","response":{%s,"usage":{"input_tokens":100,"output_tokens":40},"tool_usage":{"image_gen":{"input_tokens_details":{"image_tokens":17},"output_tokens_details":{"image_tokens":6}}}}}`, failedResponse),
			want:     OpenAIUsage{InputTokens: 100, OutputTokens: 40, TextInputTokens: 100, TextOutputTokens: 40, ImageInputTokens: 17, ImageOutputTokens: 6},
			failed:   true,
		},
		{
			name:     "hosted_prior_images_are_independent_of_final_totals",
			prior:    []string{`{"type":"response.in_progress","response":{"usage":{"input_tokens":100,"output_tokens":40},"tool_usage":{"image_gen":{"input_tokens_details":{"image_tokens":17},"output_tokens_details":{"image_tokens":6}}}}}`},
			terminal: fmt.Sprintf(`{"type":"response.failed","response":{%s,"usage":{"input_tokens":2,"output_tokens":1}}}`, failedResponse),
			want:     OpenAIUsage{InputTokens: 2, OutputTokens: 1, TextInputTokens: 2, TextOutputTokens: 1, ImageInputTokens: 17, ImageOutputTokens: 6},
			failed:   true,
		},
		{
			name: "ordinary_report_replaces_hosted_prior_source",
			prior: []string{
				`{"type":"response.in_progress","response":{"usage":{"input_tokens":100,"output_tokens":40},"tool_usage":{"image_gen":{"input_tokens_details":{"image_tokens":17},"output_tokens_details":{"image_tokens":6}}}}}`,
				fmt.Sprintf(`{"type":"response.in_progress","response":{"usage":%s}}`, fullUsage),
			},
			terminal: fmt.Sprintf(`{"type":"response.failed","response":{%s,"usage":{"input_tokens":2,"output_tokens":1}}}`, failedResponse),
			want:     OpenAIUsage{InputTokens: 2, OutputTokens: 1, TextInputTokens: 2, TextOutputTokens: 1},
			failed:   true,
		},
		{
			name: "hosted_report_replaces_ordinary_source_at_same_value",
			prior: []string{
				fmt.Sprintf(`{"type":"response.in_progress","response":{"usage":%s}}`, fullUsage),
				`{"type":"response.in_progress","response":{"usage":{"input_tokens":100,"output_tokens":40},"tool_usage":{"image_gen":{"input_tokens_details":{"image_tokens":20},"output_tokens_details":{"image_tokens":6}}}}}`,
			},
			terminal: fmt.Sprintf(`{"type":"response.failed","response":{%s,"usage":{"input_tokens":2,"output_tokens":1}}}`, failedResponse),
			want:     OpenAIUsage{InputTokens: 2, OutputTokens: 1, TextInputTokens: 2, TextOutputTokens: 1, ImageInputTokens: 20, ImageOutputTokens: 6},
			failed:   true,
		},
		{
			name:     "tool_only_prior_images_are_independent_of_final_totals",
			prior:    []string{`{"type":"response.in_progress","tool_usage":{"image_gen":{"usage":{"input_tokens_details":{"image_tokens":17},"output_tokens_details":{"image_tokens":6}}}}}`},
			terminal: fmt.Sprintf(`{"type":"response.failed","response":{%s,"usage":{"input_tokens":2,"output_tokens":1}}}`, failedResponse),
			want:     OpenAIUsage{InputTokens: 2, OutputTokens: 1, TextInputTokens: 2, TextOutputTokens: 1, ImageInputTokens: 17, ImageOutputTokens: 6},
			failed:   true,
		},
		{
			name:     "completed_terminal_preserves_full_usage",
			terminal: fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_usage","status":"completed","output":[],"usage":%s}}`, fullUsage),
			want:     fullSnapshot,
		},
	}

	for _, eventType := range []string{"response.completed", "response.failed", "error"} {
		for _, nested := range []bool{false, true} {
			for _, snapshot := range []struct {
				name string
				body string
				tool string
				want OpenAIUsage
			}{
				{name: "empty", body: `{}`, want: fullSnapshot},
				{name: "zero", body: `{"input_tokens":0,"output_tokens":0}`, want: fullSnapshot},
				{
					name: "nonzero_sparse",
					body: `{"input_tokens":10,"output_tokens":0,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0}}`,
					want: OpenAIUsage{InputTokens: 10, TextInputTokens: 10},
				},
				{
					name: "omitted_images_fit_authoritative_totals",
					body: `{"input_tokens":25,"output_tokens":10}`,
					want: OpenAIUsage{InputTokens: 25, OutputTokens: 10, TextInputTokens: 25, TextOutputTokens: 10, ImageInputTokens: 20, ImageOutputTokens: 6},
				},
				{
					name: "omitted_images_exceed_authoritative_totals",
					body: `{"input_tokens":2,"output_tokens":1}`,
					want: OpenAIUsage{InputTokens: 2, OutputTokens: 1, TextInputTokens: 2, TextOutputTokens: 1},
				},
				{
					name: "explicit_hosted_images_exceed_base_totals",
					body: `{"input_tokens":2,"output_tokens":1}`,
					tool: `,"tool_usage":{"image_gen":{"input_tokens_details":{"image_tokens":17},"output_tokens_details":{"image_tokens":6}}}`,
					want: OpenAIUsage{InputTokens: 2, OutputTokens: 1, TextInputTokens: 2, TextOutputTokens: 1, ImageInputTokens: 17, ImageOutputTokens: 6},
				},
				{
					name: "null_images_use_hosted_tool",
					body: `{"input_tokens":2,"output_tokens":1,"input_tokens_details":{"image_tokens":null,"text_tokens":2},"output_tokens_details":{"image_tokens":null,"text_tokens":1}}`,
					tool: `,"tool_usage":{"image_gen":{"input_tokens_details":{"image_tokens":17},"output_tokens_details":{"image_tokens":6}}}`,
					want: OpenAIUsage{InputTokens: 2, OutputTokens: 1, TextInputTokens: 2, TextOutputTokens: 1, ImageInputTokens: 17, ImageOutputTokens: 6},
				},
				{
					name: "fractional_and_negative_images_use_hosted_tool",
					body: `{"input_tokens":2,"output_tokens":1,"input_tokens_details":{"image_tokens":1.5,"text_tokens":2},"output_tokens_details":{"image_tokens":-1,"text_tokens":1}}`,
					tool: `,"tool_usage":{"image_gen":{"input_tokens_details":{"image_tokens":17},"output_tokens_details":{"image_tokens":6}}}`,
					want: OpenAIUsage{InputTokens: 2, OutputTokens: 1, TextInputTokens: 2, TextOutputTokens: 1, ImageInputTokens: 17, ImageOutputTokens: 6},
				},
				{
					name: "string_images_use_hosted_tool",
					body: `{"input_tokens":2,"output_tokens":1,"input_tokens_details":{"image_tokens":"20","text_tokens":2},"output_tokens_details":{"image_tokens":"9","text_tokens":1}}`,
					tool: `,"tool_usage":{"image_gen":{"input_tokens_details":{"image_tokens":17},"output_tokens_details":{"image_tokens":6}}}`,
					want: OpenAIUsage{InputTokens: 2, OutputTokens: 1, TextInputTokens: 2, TextOutputTokens: 1, ImageInputTokens: 17, ImageOutputTokens: 6},
				},
				{
					name: "invalid_hosted_images_are_missing",
					body: `{"input_tokens":100,"output_tokens":40}`,
					tool: `,"tool_usage":{"image_gen":{"input_tokens_details":{"image_tokens":null},"output_tokens_details":{"image_tokens":"invalid"}}}`,
					want: OpenAIUsage{InputTokens: 100, OutputTokens: 40, TextInputTokens: 100, TextOutputTokens: 40, ImageInputTokens: 20, ImageOutputTokens: 6},
				},
				{
					name: "explicit_image_zero_overrides_hosted_tool",
					body: `{"input_tokens":2,"output_tokens":1,"input_tokens_details":{"image_tokens":0,"text_tokens":2},"output_tokens_details":{"image_tokens":0,"text_tokens":1}}`,
					tool: `,"tool_usage":{"image_gen":{"input_tokens_details":{"image_tokens":99},"output_tokens_details":{"image_tokens":99}}}`,
					want: OpenAIUsage{InputTokens: 2, OutputTokens: 1, TextInputTokens: 2, TextOutputTokens: 1},
				},
				{
					name: "hosted_tool_zero_overrides_prior_images",
					body: `{"input_tokens":2,"output_tokens":1}`,
					tool: `,"tool_usage":{"image_gen":{"input_tokens_details":{"image_tokens":0},"output_tokens_details":{"image_tokens":0}}}`,
					want: OpenAIUsage{InputTokens: 2, OutputTokens: 1, TextInputTokens: 2, TextOutputTokens: 1},
				},
				{
					name: "hosted_tool_fills_omitted_images",
					body: `{"input_tokens":100,"output_tokens":40}`,
					tool: `,"tool_usage":{"image_gen":{"input_tokens_details":{"image_tokens":17},"output_tokens_details":{"image_tokens":6}}}`,
					want: OpenAIUsage{InputTokens: 100, OutputTokens: 40, TextInputTokens: 100, TextOutputTokens: 40, ImageInputTokens: 17, ImageOutputTokens: 6},
				},
				{
					name: "explicit_images_override_hosted_tool",
					body: fullUsage,
					tool: `,"tool_usage":{"image_gen":{"input_tokens_details":{"image_tokens":99},"output_tokens_details":{"image_tokens":99}}}`,
					want: fullSnapshot,
				},
			} {
				response := `"id":"resp_usage","status":"completed","output":[]`
				errorFields := ""
				if eventType != "response.completed" {
					response = failedResponse
					errorFields = `,"error":{"code":"invalid_request_error","message":"Content policy violation"}`
				}
				terminal := fmt.Sprintf(`{"type":%q%s,"usage":%s%s,"response":{%s}}`, eventType, errorFields, snapshot.body, snapshot.tool, response)
				if nested {
					terminal = fmt.Sprintf(`{"type":%q%s,"usage":{"input_tokens":900,"output_tokens":500},"response":{%s,"usage":%s%s}}`, eventType, errorFields, response, snapshot.body, snapshot.tool)
				}
				tests = append(tests, usageTestCase{
					name:     fmt.Sprintf("%s/nested=%t/%s", eventType, nested, snapshot.name),
					prior:    []string{fmt.Sprintf(`{"type":"response.in_progress","response":{"usage":%s}}`, fullUsage)},
					terminal: terminal,
					want:     snapshot.want,
					failed:   eventType != "response.completed",
				})
			}
		}
	}

	for _, async := range []bool{false, true} {
		for _, tt := range tests {
			t.Run(fmt.Sprintf("async=%t/%s", async, tt.name), func(t *testing.T) {
				cfg := &config.Config{}
				if async {
					cfg.Gateway.StreamKeepaliveInterval = 3600
				}
				svc := &OpenAIGatewayService{cfg: cfg}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				stream := `data: {"type":"response.created","response":{"id":"resp_usage","status":"in_progress","output":[]}}` + "\n\n" +
					`data: {"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"partial"}` + "\n\n"
				for _, payload := range tt.prior {
					stream += "data: " + payload + "\n\n"
				}
				stream += "data: " + tt.terminal + "\n\n"
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(stream)),
				}
				t.Cleanup(func() { _ = resp.Body.Close() })

				result, err := svc.handleAnthropicStreamingResponse(context.Background(), resp, c, rawChatCompletionsTestAccount(), "gpt-5.4", "gpt-5.4", "gpt-5.4", time.Now())
				if tt.failed {
					require.ErrorContains(t, err, "upstream response failed")
					require.Contains(t, recorder.Body.String(), "event: error")
					require.NotContains(t, recorder.Body.String(), "event: message_delta")
				} else {
					require.NoError(t, err)
					var clientUsage gjson.Result
					messageDeltas := 0
					for _, line := range strings.Split(recorder.Body.String(), "\n") {
						if data, ok := extractOpenAISSEDataLine(line); ok && gjson.Get(data, "type").String() == "message_delta" {
							messageDeltas++
							clientUsage = gjson.Get(data, "usage")
						}
					}
					require.Equal(t, 1, messageDeltas)
					for field, want := range map[string]int{
						"input_tokens":                max(tt.want.InputTokens-tt.want.CacheReadInputTokens-tt.want.CacheCreationInputTokens, 0),
						"output_tokens":               tt.want.OutputTokens,
						"cache_read_input_tokens":     tt.want.CacheReadInputTokens,
						"cache_creation_input_tokens": tt.want.CacheCreationInputTokens,
					} {
						require.True(t, clientUsage.Get(field).Exists(), field)
						require.Equal(t, want, int(clientUsage.Get(field).Int()), field)
					}
				}
				require.NotNil(t, result)
				require.Equal(t, tt.want, result.Usage)
				cost := (&BillingService{}).computeTokenBreakdown(&ModelPricing{
					OutputPricePerToken: 1, ImageOutputPricePerToken: 2,
				}, result.Usage.billingUsageTokens(), 1, "", false)
				require.Equal(t, float64(tt.want.ImageOutputTokens)*2, cost.ImageOutputCost)
				require.Equal(t, float64(max(tt.want.OutputTokens-tt.want.ImageOutputTokens, 0)), cost.OutputCost)
			})
		}
	}
}
