package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestKiroGatewayService_ConfiguredCatalogModelForwarding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, entry := range []string{"anthropic", "chat", "responses"} {
		for _, tt := range []struct {
			name      string
			free      bool
			mapping   map[string]any
			requested string
			supported bool
		}{
			{"unmapped paid", false, nil, "claude-sonnet-5.5", true},
			{"empty mapping paid", false, map[string]any{}, "claude-sonnet-5.5", true},
			{"free excludes paid", true, nil, "claude-sonnet-5.5", false},
			{"explicit alias", false, map[string]any{"alias": "claude-sonnet-5.5"}, "alias", true},
			{"explicit miss", false, map[string]any{"alias": "claude-sonnet-5.5"}, "claude-sonnet-5.5", false},
			{"explicit target outside catalog", false, map[string]any{"alias": "missing"}, "alias", false},
		} {
			t.Run(entry+"/"+tt.name, func(t *testing.T) {
				var seenModel atomic.Value
				var calls atomic.Int32
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					var payload kiro.KiroPayload
					require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
					seenModel.Store(payload.ConversationState.CurrentMessage.UserInputMessage.ModelID)
					w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
					_, _ = w.Write(kiroTestEventStream(kiroTestFrame("assistantResponseEvent", `{"content":"hello"}`)))
				}))
				defer upstream.Close()
				settings := newKiroTestSettingService(newKiroTestSettingRepo())
				require.NoError(t, settings.UpdateKiroSettings(context.Background(), &KiroSystemSettings{
					CreditUSDRate: 0.04, DefaultRegion: "us-east-1",
					FreeModelIDs: []string{"auto"}, PaidModelIDs: []string{"claude-sonnet-5.5"},
				}))
				svc := newTestKiroGatewayService(upstream.URL)
				svc.settingService = settings
				account := newTestKiroAccount()
				if tt.free {
					account.Extra = map[string]any{"kiro_subscription_title": "KIRO FREE"}
				}
				if tt.mapping != nil {
					account.Credentials["model_mapping"] = tt.mapping
				}
				body := []byte(fmt.Sprintf(`{"model":%q,"max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`, tt.requested))
				if entry == "responses" {
					body = []byte(fmt.Sprintf(`{"model":%q,"input":"hi"}`, tt.requested))
				}
				writer := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(writer)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/"+entry, bytes.NewReader(body))
				var result *ForwardResult
				var err error
				switch entry {
				case "anthropic":
					result, err = svc.ForwardAnthropic(context.Background(), c, account, body, kiro.AnthropicRequest{Model: tt.requested}, false)
				case "chat":
					result, err = svc.ForwardAsChatCompletions(context.Background(), c, account, body, &ParsedRequest{Model: tt.requested})
				case "responses":
					result, err = svc.ForwardAsResponses(context.Background(), c, account, body, &ParsedRequest{Model: tt.requested})
				}
				if !tt.supported {
					var failover *UpstreamFailoverError
					require.ErrorAs(t, err, &failover)
					require.Equal(t, "model_selection", failover.Phase)
					require.Nil(t, result)
					require.Zero(t, calls.Load())
					return
				}
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Equal(t, int32(1), calls.Load())
				require.Equal(t, "claude-sonnet-5.5", seenModel.Load())
				require.Equal(t, tt.requested, result.Model)
				if tt.requested == "alias" {
					require.Equal(t, "claude-sonnet-5.5", result.UpstreamModel)
				}
			})
		}
	}
}

func TestKiroGatewayService_ClientErrorPreservesFailureOrigin(t *testing.T) {
	for _, origin := range []GatewayFailureOrigin{GatewayFailureOriginLocal, GatewayFailureOriginUpstream, GatewayFailureOriginUnknown} {
		for _, cause := range []error{
			&kiro.HTTPStatusError{StatusCode: http.StatusServiceUnavailable, Body: `{"message":"overloaded"}`},
			fmt.Errorf("transport unavailable"),
		} {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			err := (&KiroGatewayService{}).handleKiroClientError(context.Background(), c, &Account{ID: 1, Platform: PlatformKiro}, cause, true, origin)
			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr)
			require.Equal(t, origin, failoverErr.Origin)
			require.True(t, failoverErr.ShouldRetryNextAccount())
			require.True(t, failoverErr.RetryableOnSameAccount)
			require.True(t, failoverErr.ForceCacheBilling)
			require.Equal(t, origin == GatewayFailureOriginUpstream, failoverErr.ShouldRetryNextBillingGroup())
		}
	}
}

func TestKiroGatewayService_ForwardAnthropic_NonStreamingAggregatesEventStream(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var seenAuth atomic.Value
	var seenModel atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth.Store(r.Header.Get("Authorization"))
		var payload kiro.KiroPayload
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		seenModel.Store(payload.ConversationState.CurrentMessage.UserInputMessage.ModelID)
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"Hello "}`),
			kiroTestFrame("assistantResponseEvent", `{"content":"world"}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":11,"outputTokens":7}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":false,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, http.StatusOK, writer.Code)
	require.Equal(t, "Bearer test-access-token", seenAuth.Load())
	require.Equal(t, "claude-sonnet-4.6", seenModel.Load())
	require.Equal(t, 11, result.Usage.InputTokens)
	require.Equal(t, 7, result.Usage.OutputTokens)
	require.Equal(t, "claude-sonnet-4.6", result.Model)
	require.Empty(t, result.UpstreamModel)
	require.False(t, result.Stream)
	require.GreaterOrEqual(t, result.Duration, time.Duration(0))

	var resp struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Model   string `json:"model"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage ClaudeUsage `json:"usage"`
	}
	require.NoError(t, json.Unmarshal(writer.Body.Bytes(), &resp))
	require.Equal(t, "message", resp.Type)
	require.Equal(t, "assistant", resp.Role)
	require.Equal(t, "claude-sonnet-4.6", resp.Model)
	require.Len(t, resp.Content, 1)
	require.Equal(t, "text", resp.Content[0].Type)
	require.Equal(t, "Hello world", resp.Content[0].Text)
	require.Equal(t, 11, resp.Usage.InputTokens)
	require.Equal(t, 7, resp.Usage.OutputTokens)
}

func TestKiroGatewayService_ForwardAnthropic_APIKeyAccountUsesAPIKeyCredential(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var seenAuth atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"api key "}`),
			kiroTestFrame("assistantResponseEvent", `{"content":"response"}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":6,"outputTokens":4}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := &Account{
		ID:       124,
		Platform: PlatformKiro,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key": "kiro-api-key",
		},
	}
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":false,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, http.StatusOK, writer.Code)
	require.Equal(t, "Bearer kiro-api-key", seenAuth.Load())
	require.Equal(t, 6, result.Usage.InputTokens)
	require.Equal(t, 4, result.Usage.OutputTokens)

	var resp struct {
		Type    string `json:"type"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		Usage ClaudeUsage `json:"usage"`
	}
	require.NoError(t, json.Unmarshal(writer.Body.Bytes(), &resp))
	require.Equal(t, "message", resp.Type)
	require.Len(t, resp.Content, 1)
	require.Equal(t, "api key response", resp.Content[0].Text)
	require.Equal(t, 6, resp.Usage.InputTokens)
	require.Equal(t, 4, resp.Usage.OutputTokens)
}

func TestKiroGatewayService_ForwardAnthropic_UsesImportedMachineIDAndKiroRsRequestOptionsFromCredentials(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var seen struct {
		Host         string
		TokenType    string
		AmzUserAgent string
		UserAgent    string
		AgentMode    string
		ProfileARN   string
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload kiro.KiroPayload
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		seen = struct {
			Host         string
			TokenType    string
			AmzUserAgent string
			UserAgent    string
			AgentMode    string
			ProfileARN   string
		}{
			Host:         r.Host,
			TokenType:    r.Header.Get("tokentype"),
			AmzUserAgent: r.Header.Get("X-Amz-User-Agent"),
			UserAgent:    r.Header.Get("User-Agent"),
			AgentMode:    r.Header.Get("x-amzn-kiro-agent-mode"),
			ProfileARN:   payload.ProfileArn,
		}
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"hello"}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := &Account{
		ID:       125,
		Platform: PlatformKiro,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":        "kiro-api-key",
			"api_region":     "eu-west-1",
			"machine_id":     "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"profile_arn":    "arn:aws:codewhisperer:eu-west-1:123456789012:profile/test",
			"kiro_version":   "0.11.107",
			"system_version": "win32#10.0.22631",
			"node_version":   "22.22.0",
		},
	}
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "q.eu-west-1.amazonaws.com", seen.Host)
	require.Equal(t, "API_KEY", seen.TokenType)
	require.Equal(t, "vibe", seen.AgentMode)
	require.Equal(t, "aws-sdk-js/1.0.34 KiroIDE-0.11.107-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", seen.AmzUserAgent)
	require.Contains(t, seen.UserAgent, "os/win32#10.0.22631")
	require.Contains(t, seen.UserAgent, "md/nodejs#22.22.0")
	require.Equal(t, "arn:aws:codewhisperer:eu-west-1:123456789012:profile/test", seen.ProfileARN)
}

func TestKiroGatewayService_ForwardAnthropic_StreamingWritesClaudeSSE(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"Hello"}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":3,"outputTokens":2}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.Stream)
	require.Equal(t, 3, result.Usage.InputTokens)
	require.Equal(t, 2, result.Usage.OutputTokens)

	bodyText := writer.Body.String()
	require.Equal(t, "text/event-stream", writer.Header().Get("Content-Type"))
	requireKiroSSESequence(t, bodyText, []string{
		"message_start",
		"content_block_start",
		"content_block_delta",
		"content_block_stop",
		"message_delta",
		"message_stop",
	})
	require.Contains(t, bodyText, `"index":0`)
	require.Contains(t, bodyText, `"text":"Hello"`)
	require.Contains(t, bodyText, `"input_tokens":3`)
	require.Contains(t, bodyText, `"output_tokens":2`)
}

func TestKiroGatewayService_ForwardAnthropic_NonStreamingContextUsageSetsInputTokensAndStopReason(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("contextUsageEvent", `{"contextUsagePercentage":100}`),
			kiroTestFrame("assistantResponseEvent", `{"content":"Hello"}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"outputTokens":2}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":false,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1_000_000, result.Usage.InputTokens)
	require.Equal(t, 2, result.Usage.OutputTokens)

	var resp struct {
		StopReason string      `json:"stop_reason"`
		Usage      ClaudeUsage `json:"usage"`
	}
	require.NoError(t, json.Unmarshal(writer.Body.Bytes(), &resp))
	require.Equal(t, "model_context_window_exceeded", resp.StopReason)
	require.Equal(t, 1_000_000, resp.Usage.InputTokens)
	require.Equal(t, 2, resp.Usage.OutputTokens)
}

func TestKiroGatewayService_ForwardAnthropic_ContextUsageSetsInputTokensAndStopReason(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("contextUsageEvent", `{"contextUsagePercentage":100}`),
			kiroTestFrame("assistantResponseEvent", `{"content":"Hello"}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"outputTokens":2}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1_000_000, result.Usage.InputTokens)
	require.Equal(t, 2, result.Usage.OutputTokens)

	bodyText := writer.Body.String()
	require.Contains(t, bodyText, `"stop_reason":"model_context_window_exceeded"`)
}

func TestKiroGatewayService_ForwardAnthropic_StreamParseErrorAfterOutputWritesSSEError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"Hello"}`),
			[]byte{0, 0, 0, 8, 0, 0, 0, 0, 0, 0, 0, 0},
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.Nil(t, result)
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.NotErrorAs(t, err, &failoverErr)

	bodyText := writer.Body.String()
	require.Equal(t, http.StatusOK, writer.Code)
	require.Equal(t, "text/event-stream", writer.Header().Get("Content-Type"))
	requireKiroSSESequence(t, bodyText, []string{
		"message_start",
		"content_block_start",
		"content_block_delta",
		"content_block_stop",
		"error",
	})
	require.Contains(t, bodyText, `"text":"Hello"`)
	require.Contains(t, bodyText, `"type":"error"`)
	require.Contains(t, bodyText, `"type":"upstream_error"`)
	require.NotContains(t, bodyText, "\n{\"error\"")
	require.NotContains(t, bodyText, "\n{\"type\":\"error\",\"error\"")
}

func TestKiroGatewayStreamWriter_WriteToolUseReturnsMarshalError(t *testing.T) {
	writer := newKiroStreamWriter(nil, "claude-sonnet-4.6", time.Now())
	err := writer.writeToolUse(&kiro.KiroToolUse{
		ToolUseID: "toolu_bad",
		Name:      "bad",
		Input:     map[string]any{"unsupported": func() {}},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "marshal")
}

func TestKiroGatewayService_ForwardAnthropic_ToolUseAggregatesToClaudeBlock(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("toolUseEvent", `{"toolUseId":"toolu_1","name":"lookup","input":"{\"query\":"}`),
			kiroTestFrame("toolUseEvent", `{"input":"\"weather\"}"}`),
			kiroTestFrame("toolUseEvent", `{"stop":true}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":9,"outputTokens":4}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"messages":[{"role":"user","content":"use tool"}],"tools":[{"name":"lookup","input_schema":{"type":"object","properties":{"query":{"type":"string"}}}}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.NoError(t, err)
	require.NotNil(t, result)

	var resp struct {
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type  string         `json:"type"`
			ID    string         `json:"id"`
			Name  string         `json:"name"`
			Input map[string]any `json:"input"`
		} `json:"content"`
	}
	require.NoError(t, json.Unmarshal(writer.Body.Bytes(), &resp))
	require.Equal(t, "tool_use", resp.StopReason)
	require.Len(t, resp.Content, 1)
	require.Equal(t, "tool_use", resp.Content[0].Type)
	require.Equal(t, "toolu_1", resp.Content[0].ID)
	require.Equal(t, "lookup", resp.Content[0].Name)
	require.Equal(t, "weather", resp.Content[0].Input["query"])
}

func TestKiroGatewayService_ForwardAnthropic_StreamingToolUseSetsToolUseStopReason(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("toolUseEvent", `{"toolUseId":"toolu_1","name":"lookup","input":"{\"query\":"}`),
			kiroTestFrame("toolUseEvent", `{"input":"\"weather\"}"}`),
			kiroTestFrame("toolUseEvent", `{"stop":true}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":9,"outputTokens":4}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"use tool"}],"tools":[{"name":"lookup","input_schema":{"type":"object"}}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.Stream)
	require.Equal(t, 9, result.Usage.InputTokens)
	require.Equal(t, 4, result.Usage.OutputTokens)

	bodyText := writer.Body.String()
	requireKiroSSESequence(t, bodyText, []string{
		"message_start",
		"content_block_start",
		"content_block_delta",
		"content_block_stop",
		"message_delta",
		"message_stop",
	})
	require.Contains(t, bodyText, `"type":"tool_use"`)
	require.Contains(t, bodyText, `"stop_reason":"tool_use"`)
	require.NotContains(t, bodyText, `"stop_reason":"end_turn"`)
}

func TestKiroGatewayService_ForwardAnthropic_UpstreamModelEmptyWhenMappingDoesNotChangeModel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var seenModel atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload kiro.KiroPayload
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		seenModel.Store(payload.ConversationState.CurrentMessage.UserInputMessage.ModelID)
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"same model"}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	settingSvc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, settingSvc.UpdateKiroSettings(context.Background(), &KiroSystemSettings{
		CreditUSDRate: 0.04,
		DefaultRegion: "us-east-1",
		FreeModelIDs:  []string{"free-upstream"},
		PaidModelIDs:  []string{"claude-same"},
	}))
	svc.settingService = settingSvc
	account := newTestKiroAccount()
	account.Credentials["model_mapping"] = map[string]any{"claude-same": "claude-same"}
	body := []byte(`{"model":"claude-same","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-same"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "claude-same", result.Model)
	require.Empty(t, result.UpstreamModel)
	require.Equal(t, "claude-same", seenModel.Load())
}

func TestKiroGatewayService_ForwardAnthropic_ChannelMappedRequestPreservesOriginalModel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var seenModel atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload kiro.KiroPayload
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		seenModel.Store(payload.ConversationState.CurrentMessage.UserInputMessage.ModelID)
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"mapped response"}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":4,"outputTokens":2}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-client-alias","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6", OriginalModel: "claude-client-alias"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "claude-client-alias", result.Model)
	require.Equal(t, "claude-sonnet-4.6", result.UpstreamModel)
	require.Equal(t, "claude-sonnet-4.6", seenModel.Load())

	var resp struct {
		Model string      `json:"model"`
		Usage ClaudeUsage `json:"usage"`
	}
	require.NoError(t, json.Unmarshal(writer.Body.Bytes(), &resp))
	require.Equal(t, "claude-client-alias", resp.Model)
	require.Equal(t, 4, resp.Usage.InputTokens)
	require.Equal(t, 2, resp.Usage.OutputTokens)
}

func TestKiroGatewayService_ForwardAnthropic_StreamUsesOriginalModelInMessageStart(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var seenModel atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload kiro.KiroPayload
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		seenModel.Store(payload.ConversationState.CurrentMessage.UserInputMessage.ModelID)
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"streamed"}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":5,"outputTokens":3}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-client-alias","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6", OriginalModel: "claude-client-alias"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "claude-client-alias", result.Model)
	require.Equal(t, "claude-sonnet-4.6", result.UpstreamModel)
	require.Equal(t, "claude-sonnet-4.6", seenModel.Load())
	require.Contains(t, writer.Body.String(), `"model":"claude-client-alias"`)
	require.NotContains(t, writer.Body.String(), `"model":"claude-sonnet-4.6"`)
}

func TestKiroGatewayService_ForwardAnthropic_UpstreamModelSetWhenMappingChangesModel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var seenModel atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload kiro.KiroPayload
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		seenModel.Store(payload.ConversationState.CurrentMessage.UserInputMessage.ModelID)
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"mapped model"}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	settingSvc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, settingSvc.UpdateKiroSettings(context.Background(), &KiroSystemSettings{
		CreditUSDRate: 0.04,
		DefaultRegion: "us-east-1",
		FreeModelIDs:  []string{"free-upstream"},
		PaidModelIDs:  []string{"claude-upstream"},
	}))
	svc.settingService = settingSvc
	account := newTestKiroAccount()
	account.Credentials["model_mapping"] = map[string]any{"claude-requested": "claude-upstream"}
	body := []byte(`{"model":"claude-requested","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-requested"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "claude-requested", result.Model)
	require.Equal(t, "claude-upstream", result.UpstreamModel)
	require.Equal(t, "claude-upstream", seenModel.Load())
}

func TestKiroGatewayService_ForwardAnthropic_PaidCustomMappingMustBeAllowedByConfiguredPaidModels(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"should not be called"}`),
		))
	}))
	defer upstream.Close()

	settingSvc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, settingSvc.UpdateKiroSettings(context.Background(), &KiroSystemSettings{
		CreditUSDRate: 0.04,
		DefaultRegion: "us-east-1",
		FreeModelIDs:  []string{"free-upstream"},
		PaidModelIDs:  []string{"paid-request"},
	}))

	svc := newTestKiroGatewayService(upstream.URL)
	svc.settingService = settingSvc
	account := newTestKiroAccount()
	account.Extra = map[string]any{"kiro_subscription_title": "KIRO POWER"}
	account.Credentials["model_mapping"] = map[string]any{"paid-alias": "paid-upstream"}
	body := []byte(`{"model":"paid-alias","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "paid-alias"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.Nil(t, result)
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusPaymentRequired, failoverErr.StatusCode)
	require.Equal(t, int32(0), upstreamCalls.Load())
}

func TestKiroGatewayService_ForwardAnthropic_Ordinary4xxWritesClaudeError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"bad prompt"}`, http.StatusBadRequest)
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.Nil(t, result)
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.NotErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusBadRequest, writer.Code)
	require.Contains(t, writer.Body.String(), `"type":"error"`)
}

func TestResolveKiroMappedModel_FreeSubscriptionUsesLatestFreeAllowlist(t *testing.T) {
	account := &Account{Platform: PlatformKiro, Type: AccountTypeOAuth, Extra: map[string]any{"kiro_subscription_title": "KIRO FREE"}}
	require.True(t, kiroAccountSupportsRequestedModel(account, "auto"))
	require.True(t, kiroAccountSupportsRequestedModel(account, "claude-sonnet-4.5"))
	require.True(t, kiroAccountSupportsRequestedModel(account, "deepseek-3.2"))
	require.False(t, kiroAccountSupportsRequestedModel(account, "claude-opus-4.7"))
	require.False(t, kiroAccountSupportsRequestedModel(account, "claude-sonnet-4.6"))

	powerAccount := &Account{Platform: PlatformKiro, Type: AccountTypeOAuth, Extra: map[string]any{"kiro_subscription_title": "KIRO POWER"}}
	require.True(t, kiroAccountSupportsRequestedModel(powerAccount, "claude-opus-4.7"))
	require.True(t, kiroAccountSupportsRequestedModel(powerAccount, "claude-sonnet-4.6"))
}

func TestKiroGatewayService_ForwardAnthropic_MonthlyRequestLimit402TriggersFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = w.Write([]byte(`{"message":"You have reached the limit.","reason":"MONTHLY_REQUEST_COUNT"}`))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)

	require.Nil(t, result)
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusPaymentRequired, failoverErr.StatusCode)
	require.False(t, failoverErr.RetryableOnSameAccount)
	require.Contains(t, string(failoverErr.ResponseBody), "MONTHLY_REQUEST_COUNT")
	require.Equal(t, 200, writer.Code, "failover should not write a client-facing 402 response directly")
}

func TestKiroGatewayService_ForwardAnthropic_FailoverStatusSetsSameAccountRetryability(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name                 string
		status               int
		wantSameAccountRetry bool
	}{
		{name: "internal server error", status: http.StatusInternalServerError, wantSameAccountRetry: true},
		{name: "bad gateway", status: http.StatusBadGateway, wantSameAccountRetry: true},
		{name: "unauthorized", status: http.StatusUnauthorized, wantSameAccountRetry: false},
		{name: "forbidden", status: http.StatusForbidden, wantSameAccountRetry: false},
		{name: "rate limited", status: http.StatusTooManyRequests, wantSameAccountRetry: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, `{"message":"upstream failure"}`, tc.status)
			}))
			defer upstream.Close()

			svc := newTestKiroGatewayService(upstream.URL)
			account := newTestKiroAccount()
			body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
			parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
			writer := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(writer)

			result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
			require.Nil(t, result)
			require.Error(t, err)
			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr)
			require.Equal(t, tc.status, failoverErr.StatusCode)
			require.Equal(t, tc.wantSameAccountRetry, failoverErr.RetryableOnSameAccount)
			require.NotEmpty(t, failoverErr.ResponseBody)
		})
	}
}

func TestKiroGatewayService_ForwardAsChatCompletions_StreamingFirstTokenIgnoresBeginFrame(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		time.Sleep(25 * time.Millisecond)
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"hello"}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

	result, err := svc.ForwardAsChatCompletions(context.Background(), c, account, body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: true})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.NotNil(t, result.FirstTokenMs)
	require.GreaterOrEqual(t, *result.FirstTokenMs, 20)
}

func TestKiroGatewayService_ForwardAsResponses_ReturnsUpstreamResponseHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.Header().Set("X-Kiro-Debug", "header-value")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"hello"}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":13,"outputTokens":5}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","stream":false,"input":"hi"}`)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))

	result, err := svc.ForwardAsResponses(context.Background(), c, account, body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: false})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "header-value", result.ResponseHeaders.Get("X-Kiro-Debug"))

	openAIResult := OpenAIForwardResultFromGatewayForwardResult(result)
	require.NotNil(t, openAIResult)
	require.Equal(t, "header-value", openAIResult.ResponseHeaders.Get("X-Kiro-Debug"))
}

func TestKiroGatewayService_ForwardAsResponses_RecordsOpsUpstreamDetailOnHTTPStatusError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstreamBody := `{"message":"kiro bad gateway","request_id":"up-req"}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(upstreamBody))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	svc.cfg = &config.Config{Gateway: config.GatewayConfig{LogUpstreamErrorBody: true, LogUpstreamErrorBodyMaxBytes: 4096}}
	account := newTestKiroAccount()
	account.Name = "kiro-test"
	body := []byte(`{"model":"claude-sonnet-4.6","stream":false,"input":"hi"}`)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))

	result, err := svc.ForwardAsResponses(context.Background(), c, account, body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: false})
	require.Nil(t, result)
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
	require.JSONEq(t, upstreamBody, string(failoverErr.ResponseBody))

	statusValue, ok := c.Get(OpsUpstreamStatusCodeKey)
	require.True(t, ok)
	require.Equal(t, http.StatusBadGateway, statusValue)
	messageValue, ok := c.Get(OpsUpstreamErrorMessageKey)
	require.True(t, ok)
	require.Equal(t, "kiro bad gateway", messageValue)
	detailValue, ok := c.Get(OpsUpstreamErrorDetailKey)
	require.True(t, ok)
	require.JSONEq(t, upstreamBody, detailValue.(string))

	eventsValue, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := eventsValue.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 1)
	event := events[0]
	require.Equal(t, PlatformKiro, event.Platform)
	require.Equal(t, account.ID, event.AccountID)
	require.Equal(t, account.Name, event.AccountName)
	require.Equal(t, http.StatusBadGateway, event.UpstreamStatusCode)
	require.Equal(t, "failover", event.Kind)
	require.Equal(t, "kiro bad gateway", event.Message)
	require.JSONEq(t, upstreamBody, event.Detail)
}

func TestKiroGatewayService_ForwardAsResponses_PreservesOriginalModelWhenBodyWasChannelMapped(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"hello"}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":13,"outputTokens":5}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.5","stream":false,"input":"hi"}`)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))

	result, err := svc.ForwardAsResponses(context.Background(), c, account, body, &ParsedRequest{Model: "claude-sonnet-4.5", Stream: false})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "claude-sonnet-4.5", result.Model)
	require.Empty(t, result.UpstreamModel)
}

func TestKiroGatewayService_ForwardAsResponses_FreeSubscriptionRejectsPaidOnlyRequestedModel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"should not be called"}`),
		))
	}))
	defer upstream.Close()

	settingSvc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, settingSvc.UpdateKiroSettings(context.Background(), &KiroSystemSettings{
		CreditUSDRate: 0.04,
		DefaultRegion: "us-east-1",
		FreeModelIDs:  []string{"auto", "claude-sonnet-4.5"},
		PaidModelIDs:  []string{"claude-sonnet-4.6"},
	}))
	svc := newTestKiroGatewayService(upstream.URL)
	svc.settingService = settingSvc
	account := newTestKiroAccount()
	account.Extra = map[string]any{"kiro_subscription_title": "KIRO FREE"}
	body := []byte(`{"model":"claude-sonnet-4.6","stream":false,"input":"hi"}`)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))

	result, err := svc.ForwardAsResponses(context.Background(), c, account, body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: false})
	require.Nil(t, result)
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusPaymentRequired, failoverErr.StatusCode)
	require.Equal(t, "model_selection", failoverErr.Phase)
	require.Equal(t, GatewayFailureOriginLocal, failoverErr.Origin)
	require.False(t, failoverErr.ShouldRetryNextBillingGroup())
	require.Equal(t, int32(0), upstreamCalls.Load())
}

func TestKiroGatewayService_ForwardAsChatCompletions_UsesMeteringEventCreditCostWithoutUsageLimitsFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"hello"}`),
			kiroTestFrame("meteringEvent", `{"usage":2.5}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":13,"outputTokens":5}}`),
		))
	}))
	defer upstream.Close()

	usageFetcher := &kiroGatewayUsageFetcherSpy{}
	svc := newTestKiroGatewayService(upstream.URL, usageFetcher)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","stream":false,"messages":[{"role":"user","content":"hi"}]}`)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

	result, err := svc.ForwardAsChatCompletions(context.Background(), c, account, body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: false})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.NotNil(t, result.CreditCost)
	require.InDelta(t, 2.5, *result.CreditCost, 1e-9)
	require.Equal(t, int32(0), usageFetcher.calls.Load(), "meteringEvent credit usage must not call usage-limits fallback")
}

func TestKiroGatewayService_ForwardAsResponses_UsesMeteringEventCreditCostWithoutUsageLimitsFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"hello"}`),
			kiroTestFrame("meteringEvent", `{"usage":2.5}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":13,"outputTokens":5}}`),
		))
	}))
	defer upstream.Close()

	usageFetcher := &kiroGatewayUsageFetcherSpy{}
	svc := newTestKiroGatewayService(upstream.URL, usageFetcher)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","stream":false,"input":"hi"}`)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))

	result, err := svc.ForwardAsResponses(context.Background(), c, account, body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: false})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.NotNil(t, result.CreditCost)
	require.InDelta(t, 2.5, *result.CreditCost, 1e-9)
	require.Equal(t, 13, result.Usage.InputTokens)
	require.Equal(t, 5, result.Usage.OutputTokens)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, int32(0), usageFetcher.calls.Load(), "meteringEvent credit usage must not call usage-limits fallback")
}

func TestKiroGatewayService_ForwardAsResponses_NonStreamingUsesConfiguredContextWindowMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("contextUsageEvent", `{"contextUsagePercentage":37.5}`),
			kiroTestFrame("assistantResponseEvent", `{"content":"hello"}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"outputTokens":5}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	svc.settingService = newKiroGatewayContextWindowSettingService(t, "gpt-5.4", 1_000_000)
	account := newTestKiroAccount()
	body := []byte(`{"model":"gpt-5.4","stream":false,"input":"hi"}`)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))

	result, err := svc.ForwardAsResponses(context.Background(), c, account, body, &ParsedRequest{Model: "gpt-5.4", Stream: false})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 375_000, result.Usage.InputTokens)
	require.Equal(t, 5, result.Usage.OutputTokens)

	var resp struct {
		Usage struct {
			InputTokens            int      `json:"input_tokens"`
			OutputTokens           int      `json:"output_tokens"`
			ContextWindow          int      `json:"context_window"`
			ContextUsagePercentage *float64 `json:"context_usage_percentage"`
			ContextUsageEstimated  bool     `json:"context_usage_estimated"`
			ContextWindowModel     string   `json:"context_window_model"`
			ContextWindowSource    string   `json:"context_window_source"`
		} `json:"usage"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 375_000, resp.Usage.InputTokens)
	require.Equal(t, 5, resp.Usage.OutputTokens)
	require.Equal(t, 1_000_000, resp.Usage.ContextWindow)
	require.NotNil(t, resp.Usage.ContextUsagePercentage)
	require.InDelta(t, 37.5, *resp.Usage.ContextUsagePercentage, 1e-9)
	require.True(t, resp.Usage.ContextUsageEstimated)
	require.Equal(t, "gpt-5.4", resp.Usage.ContextWindowModel)
	require.Equal(t, kiroContextWindowSourceSettings, resp.Usage.ContextWindowSource)
}

func TestKiroGatewayService_ForwardAsResponses_StreamingUsesConfiguredContextWindowMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("contextUsageEvent", `{"contextUsagePercentage":37.5}`),
			kiroTestFrame("assistantResponseEvent", `{"content":"hello"}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"outputTokens":5}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	svc.settingService = newKiroGatewayContextWindowSettingService(t, "gpt-5.4", 1_000_000)
	account := newTestKiroAccount()
	body := []byte(`{"model":"gpt-5.4","stream":true,"input":"hi"}`)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))

	result, err := svc.ForwardAsResponses(context.Background(), c, account, body, &ParsedRequest{Model: "gpt-5.4", Stream: true})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 375_000, result.Usage.InputTokens)

	bodyText := rec.Body.String()
	require.Contains(t, bodyText, `"type":"response.completed"`)
	require.Contains(t, bodyText, `"input_tokens":375000`)
	require.Contains(t, bodyText, `"context_window":1000000`)
	require.Contains(t, bodyText, `"context_usage_percentage":37.5`)
	require.Contains(t, bodyText, `"context_usage_estimated":true`)
	require.Contains(t, bodyText, `"context_window_source":"kiro_settings"`)
}

func TestKiroGatewayService_ForwardAsChatCompletions_UsesConfiguredContextWindowForUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("contextUsageEvent", `{"contextUsagePercentage":37.5}`),
			kiroTestFrame("assistantResponseEvent", `{"content":"hello"}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"outputTokens":5}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	svc.settingService = newKiroGatewayContextWindowSettingService(t, "gpt-5.4", 1_000_000)
	account := newTestKiroAccount()
	body := []byte(`{"model":"gpt-5.4","stream":false,"messages":[{"role":"user","content":"hi"}]}`)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

	result, err := svc.ForwardAsChatCompletions(context.Background(), c, account, body, &ParsedRequest{Model: "gpt-5.4", Stream: false})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 375_000, result.Usage.InputTokens)

	var resp struct {
		Usage struct {
			PromptTokens int `json:"prompt_tokens"`
		} `json:"usage"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 375_000, resp.Usage.PromptTokens)
	require.NotContains(t, rec.Body.String(), "context_window")
}

func TestKiroGatewayService_ForwardAnthropic_UsesConfiguredContextWindowForUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("contextUsageEvent", `{"contextUsagePercentage":37.5}`),
			kiroTestFrame("assistantResponseEvent", `{"content":"Hello"}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"outputTokens":2}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	svc.settingService = newKiroGatewayContextWindowSettingService(t, "gpt-5.4", 1_000_000)
	account := newTestKiroAccount()
	body := []byte(`{"model":"gpt-5.4","max_tokens":64,"stream":false,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "gpt-5.4"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 375_000, result.Usage.InputTokens)
	require.Equal(t, 2, result.Usage.OutputTokens)

	var resp struct {
		Usage ClaudeUsage `json:"usage"`
	}
	require.NoError(t, json.Unmarshal(writer.Body.Bytes(), &resp))
	require.Equal(t, 375_000, resp.Usage.InputTokens)
	require.NotContains(t, writer.Body.String(), "context_window")
}

func TestKiroGatewayService_ForwardAsResponses_DefaultContextWindowFallbackMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("contextUsageEvent", `{"contextUsagePercentage":50}`),
			kiroTestFrame("assistantResponseEvent", `{"content":"hello"}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"outputTokens":5}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	svc.settingService = newKiroGatewayContextWindowSettingService(t, "gpt-5.4", 200_000)
	account := newTestKiroAccount()
	body := []byte(`{"model":"gpt-5.4","stream":false,"input":"hi"}`)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))

	result, err := svc.ForwardAsResponses(context.Background(), c, account, body, &ParsedRequest{Model: "gpt-5.4", Stream: false})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 100_000, result.Usage.InputTokens)

	var resp struct {
		Usage struct {
			InputTokens         int    `json:"input_tokens"`
			ContextWindow       int    `json:"context_window"`
			ContextWindowSource string `json:"context_window_source"`
		} `json:"usage"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 100_000, resp.Usage.InputTokens)
	require.Equal(t, 200_000, resp.Usage.ContextWindow)
	require.Equal(t, kiroContextWindowSourceDefault, resp.Usage.ContextWindowSource)
}

func TestKiroGatewayService_ForwardAsResponses_StreamingDecodeErrorReturnsUpstreamError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("not-an-event-stream-frame"))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","stream":true,"input":"hi"}`)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))

	result, err := svc.ForwardAsResponses(context.Background(), c, account, body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: true})
	require.Nil(t, result)
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
	require.Equal(t, "first_token", failoverErr.Phase)
}

func TestKiroGatewayService_ForwardAnthropic_UsesGlobalDefaultRegionAndProfileARNWhenAccountCredentialsMissing(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var seenHost string
	var seenProfileARN string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHost = r.Host
		var payload struct {
			ProfileArn string `json:"profileArn"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		seenProfileARN = payload.ProfileArn
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"ok"}`),
		))
	}))
	defer upstream.Close()

	repo := newKiroTestSettingRepo()
	settingSvc := newKiroTestSettingService(repo)
	require.NoError(t, settingSvc.UpdateKiroSettings(context.Background(), &KiroSystemSettings{
		CreditUSDRate:     0.04,
		DefaultRegion:     "eu-west-1",
		DefaultProfileARN: "arn:aws:codewhisperer:eu-west-1:123456789012:profile/global",
		FreeModelIDs:      []string{"claude-sonnet-4.6"},
		PaidModelIDs:      []string{"claude-sonnet-4.6"},
	}))

	svc := newTestKiroGatewayService(upstream.URL)
	svc.settingService = settingSvc
	account := newTestKiroAccount()
	account.Credentials = removeKiroTestCredentialKeys(account.Credentials, "region", "api_region", "profile_arn")

	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":false,"messages":[{"role":"user","content":"hi"}]}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))

	_, err := svc.ForwardAnthropic(context.Background(), c, account, body, kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}, false)
	require.NoError(t, err)
	require.Contains(t, seenHost, "eu-west-1")
	require.Equal(t, "arn:aws:codewhisperer:eu-west-1:123456789012:profile/global", seenProfileARN)
}

func kiroImageTestPNG(t *testing.T, w, h int) string {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))))
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// kiroImageTestService returns a Kiro service whose upstream records the payload.
func kiroImageTestService(t *testing.T, keep, downscale bool) (*KiroGatewayService, *kiro.KiroPayload, func()) {
	t.Helper()
	seen := &kiro.KiroPayload{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(seen)
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(kiroTestEventStream(kiroTestFrame("assistantResponseEvent", `{"content":"ok"}`)))
	}))
	settingSvc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, settingSvc.UpdateKiroSettings(context.Background(), &KiroSystemSettings{
		CreditUSDRate:             0.04,
		DefaultRegion:             "us-east-1",
		FreeModelIDs:              []string{"claude-sonnet-4.6"},
		PaidModelIDs:              []string{"claude-sonnet-4.6"},
		KeepHistoryImagesEnabled:  keep,
		ManyImageDownscaleEnabled: downscale,
	}))
	svc := newTestKiroGatewayService(upstream.URL)
	svc.settingService = settingSvc
	return svc, seen, upstream.Close
}

func kiroImageTestBytes(images []kiro.KiroImage) []string {
	out := make([]string, 0, len(images))
	for _, img := range images {
		out = append(out, img.Source.Bytes)
	}
	return out
}

func TestKiroGatewayService_ForwardAnthropic_ImageModesFollowSettings(t *testing.T) {
	gin.SetMode(gin.TestMode)

	oversized := kiroImageTestPNG(t, 4000, 100)
	small := kiroImageTestPNG(t, 2, 2)
	toolResult := map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": []any{
		map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": oversized}},
	}}
	current := []any{map[string]any{"type": "text", "text": "look"}}
	for i := 0; i < 20; i++ {
		current = append(current, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": small}})
	}
	body, err := json.Marshal(map[string]any{
		"model": "claude-sonnet-4.6", "max_tokens": 64, "stream": false,
		"messages": []any{
			map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": "toolu_1", "name": "read", "input": map[string]any{}}}},
			map[string]any{"role": "user", "content": []any{toolResult}},
			map[string]any{"role": "assistant", "content": "ok"},
			map[string]any{"role": "user", "content": current},
		},
	})
	require.NoError(t, err)

	cases := []struct {
		name            string
		keep, downscale bool
		wantHistory     int
		wantDownscaled  bool
	}{
		{name: "keep off ignores downscale", keep: false, downscale: true, wantHistory: 0},
		{name: "keep on without downscale", keep: true, downscale: false, wantHistory: 1},
		{name: "keep on with downscale over 20 images", keep: true, downscale: true, wantHistory: 1, wantDownscaled: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, seen, closeUpstream := kiroImageTestService(t, tc.keep, tc.downscale)
			defer closeUpstream()
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))
			_, err := svc.ForwardAnthropic(context.Background(), c, newTestKiroAccount(), body, kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}, false)
			require.NoError(t, err)

			history := seen.ConversationState.History
			require.NotEmpty(t, history)
			require.NotNil(t, history[1].UserInputMessage)
			histUser := history[1].UserInputMessage
			require.Len(t, histUser.Images, tc.wantHistory)
			require.Len(t, seen.ConversationState.CurrentMessage.UserInputMessage.Images, 20)
			if tc.wantHistory == 0 {
				require.Equal(t, "[Image omitted from tool result]", histUser.Content)
				return
			}
			if !tc.wantDownscaled {
				require.Equal(t, oversized, histUser.Images[0].Source.Bytes)
				return
			}
			raw, err := base64.StdEncoding.DecodeString(histUser.Images[0].Source.Bytes)
			require.NoError(t, err)
			cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
			require.NoError(t, err)
			require.Equal(t, 3000, cfg.Width)
			require.Equal(t, 75, cfg.Height)
		})
	}
}

func TestKiroGatewayService_ForwardAsResponses_ToolOutputImages(t *testing.T) {
	gin.SetMode(gin.TestMode)

	imageItem := func(data string) map[string]any {
		return map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_image", "image_url": "data:image/png;base64," + data}}}
	}
	body, err := json.Marshal(map[string]any{
		"model": "claude-sonnet-4.6", "stream": false,
		"input": []any{
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "input_text", "text": "see this"},
				map[string]any{"type": "input_image", "image_url": "data:image/png;base64,dXNlcg=="},
			}},
			map[string]any{"type": "function_call", "call_id": "call_h", "name": "view", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "call_h", "output": "history"},
			imageItem("aGlzdA=="),
			map[string]any{"type": "function_call", "call_id": "call_a", "name": "view", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "call_a", "output": []any{
				map[string]any{"type": "input_text", "text": "array"},
				map[string]any{"type": "input_image", "image_url": "data:image/png;base64,YXJyYXk="},
			}},
			map[string]any{"type": "function_call", "call_id": "call_c", "name": "view", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "call_c", "output": "current"},
			imageItem("Y3Vycg=="),
		},
	})
	require.NoError(t, err)

	for _, keep := range []bool{false, true} {
		t.Run(fmt.Sprintf("keep=%v", keep), func(t *testing.T) {
			svc, seen, closeUpstream := kiroImageTestService(t, keep, false)
			defer closeUpstream()
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
			_, err := svc.ForwardAsResponses(context.Background(), c, newTestKiroAccount(), body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: false})
			require.NoError(t, err)

			var users []*kiro.KiroUserInputMessage
			for _, h := range seen.ConversationState.History {
				if h.UserInputMessage != nil {
					users = append(users, h.UserInputMessage)
				}
			}
			require.Len(t, users, 3)
			require.Equal(t, "see this", users[0].Content)
			require.Equal(t, []string{"dXNlcg=="}, kiroImageTestBytes(users[0].Images))
			for i, want := range []string{"history", "array"} {
				results := users[i+1].UserInputMessageContext.ToolResults
				require.Len(t, results, 1)
				require.Equal(t, want, results[0].Content[0].Text)
			}
			current := seen.ConversationState.CurrentMessage.UserInputMessage
			require.Equal(t, "current", current.UserInputMessageContext.ToolResults[0].Content[0].Text)
			require.Equal(t, []string{"Y3Vycg=="}, kiroImageTestBytes(current.Images))
			if keep {
				require.Equal(t, []string{"aGlzdA=="}, kiroImageTestBytes(users[1].Images))
				require.Equal(t, []string{"YXJyYXk="}, kiroImageTestBytes(users[2].Images))
				require.Empty(t, users[1].Content)
				return
			}
			require.Empty(t, users[1].Images)
			require.Empty(t, users[2].Images)
			require.Equal(t, "[Image omitted from tool result]", users[1].Content)
			require.Equal(t, "[Image omitted from tool result]", users[2].Content)
		})
	}
}

func TestKiroGatewayService_ForwardAsChatCompletions_ToolOutputImages(t *testing.T) {
	gin.SetMode(gin.TestMode)

	imageMessage := func(data string) map[string]any {
		return map[string]any{"role": "user", "content": []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + data}}}}
	}
	toolCall := func(id string) map[string]any {
		return map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": id, "type": "function", "function": map[string]any{"name": "view", "arguments": "{}"}}}}
	}
	body, err := json.Marshal(map[string]any{
		"model": "claude-sonnet-4.6", "stream": false,
		"messages": []any{
			map[string]any{"role": "user", "content": "start"},
			toolCall("call_h"),
			map[string]any{"role": "tool", "tool_call_id": "call_h", "content": "history"},
			imageMessage("aGlzdA=="),
			toolCall("call_c"),
			map[string]any{"role": "tool", "tool_call_id": "call_c", "content": "current"},
			imageMessage("Y3Vycg=="),
		},
	})
	require.NoError(t, err)

	for _, keep := range []bool{false, true} {
		t.Run(fmt.Sprintf("keep=%v", keep), func(t *testing.T) {
			svc, seen, closeUpstream := kiroImageTestService(t, keep, false)
			defer closeUpstream()
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
			_, err := svc.ForwardAsChatCompletions(context.Background(), c, newTestKiroAccount(), body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: false})
			require.NoError(t, err)

			var histUser *kiro.KiroUserInputMessage
			for _, h := range seen.ConversationState.History {
				if h.UserInputMessage != nil && h.UserInputMessage.UserInputMessageContext != nil {
					histUser = h.UserInputMessage
				}
			}
			require.NotNil(t, histUser)
			require.Equal(t, "history", histUser.UserInputMessageContext.ToolResults[0].Content[0].Text)
			current := seen.ConversationState.CurrentMessage.UserInputMessage
			require.Equal(t, "current", current.UserInputMessageContext.ToolResults[0].Content[0].Text)
			require.Equal(t, []string{"Y3Vycg=="}, kiroImageTestBytes(current.Images))
			if keep {
				require.Equal(t, []string{"aGlzdA=="}, kiroImageTestBytes(histUser.Images))
				return
			}
			require.Empty(t, histUser.Images)
			require.Equal(t, "[Image omitted from tool result]", histUser.Content)
		})
	}
}

type kiroGatewayUsageFetcherSpy struct {
	calls atomic.Int32
}

func (f *kiroGatewayUsageFetcherSpy) FetchUsageLimits(ctx context.Context, accessToken string, opts kiro.RequestOptions) (*kiro.UsageLimitsResponse, error) {
	f.calls.Add(1)
	return &kiro.UsageLimitsResponse{
		UsageBreakdownList: []kiro.UsageBreakdown{{
			CurrentUsageWithPrecision: 99,
			UsageLimitWithPrecision:   100,
		}},
	}, nil
}

func newKiroGatewayContextWindowSettingService(t *testing.T, model string, defaultWindow int) *SettingService {
	t.Helper()
	repo := newKiroTestSettingRepo()
	settingSvc := newKiroTestSettingService(repo)
	require.NoError(t, settingSvc.UpdateKiroSettings(context.Background(), &KiroSystemSettings{
		CreditUSDRate:        0.04,
		DefaultRegion:        "us-east-1",
		FreeModelIDs:         []string{model},
		PaidModelIDs:         []string{model},
		DefaultContextWindow: defaultWindow,
		ModelContextWindows:  map[string]int{},
	}))
	if defaultWindow != defaultKiroContextWindow {
		settings, err := settingSvc.GetKiroSettings(context.Background())
		require.NoError(t, err)
		settings.ModelContextWindows = map[string]int{model: defaultWindow}
		require.NoError(t, settingSvc.UpdateKiroSettings(context.Background(), settings))
	}
	return settingSvc
}

func TestKiroGatewayServiceUpstreamClientForAccountResolvesProxyPool(t *testing.T) {
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{{
		ID:            82,
		ProxyID:       92,
		NormalizedURL: "http://pool-member.example:8080",
		Scheme:        ProxyProtocolHTTP,
		Status:        ProxyPoolMemberStatusActive,
		Enabled:       true,
	}}}
	resolver := NewProxyResolver(repo)
	svc := NewKiroGatewayService(KiroGatewayServiceDeps{ProxyResolver: resolver})
	account := &Account{
		ID:    704,
		Proxy: &Proxy{ID: 92, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount},
	}

	client, err := svc.upstreamClientForAccount(context.Background(), account, kiro.RequestOptions{APIRegion: "eu-west-1"})
	require.NoError(t, err)
	require.NotNil(t, client)
	require.Same(t, resolver, svc.proxyResolver)
	require.Equal(t, 1, repo.listCalls)
}

func TestKiroGatewayServiceUpstreamClientForAccountPreservesInjectedClient(t *testing.T) {
	repo := &proxyResolverMemberRepoStub{}
	injected := kiro.NewClient(kiro.ClientOptions{HTTPClient: http.DefaultClient})
	svc := NewKiroGatewayService(KiroGatewayServiceDeps{
		Client:        injected,
		ProxyResolver: NewProxyResolver(repo),
	})
	account := &Account{
		ID:    705,
		Proxy: &Proxy{ID: 93, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount},
	}

	client, err := svc.upstreamClientForAccount(context.Background(), account, kiro.RequestOptions{APIRegion: "eu-west-1"})
	require.NoError(t, err)
	require.Same(t, injected, client)
	require.Zero(t, repo.listCalls)
}

func newTestKiroGatewayService(upstreamURL string, usageFetchers ...KiroUsageFetcher) *KiroGatewayService {
	var usageFetcher KiroUsageFetcher
	if len(usageFetchers) > 0 {
		usageFetcher = usageFetchers[0]
	}
	return NewKiroGatewayService(KiroGatewayServiceDeps{
		TokenProvider: NewKiroTokenProvider(nil, nil),
		UsageFetcher:  usageFetcher,
		Client: kiro.NewClient(kiro.ClientOptions{
			HTTPClient: http.DefaultClient,
			Endpoints: []kiro.Endpoint{{
				Name:      "test",
				URL:       upstreamURL,
				Origin:    "AI_EDITOR",
				AmzTarget: "AmazonCodeWhispererStreamingService.GenerateAssistantResponse",
			}},
		}),
	})
}

func newTestKiroAccount() *Account {
	return &Account{
		ID:       123,
		Platform: PlatformKiro,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "test-access-token",
			"expires_at":   time.Now().Add(time.Hour).Format(time.RFC3339),
		},
	}
}

func removeKiroTestCredentialKeys(raw map[string]any, keys ...string) map[string]any {
	copyMap := make(map[string]any, len(raw))
	for key, value := range raw {
		copyMap[key] = value
	}
	for _, key := range keys {
		delete(copyMap, key)
	}
	return copyMap
}

func kiroTestEventStream(frames ...[]byte) []byte {
	return bytes.Join(frames, nil)
}

func kiroTestFrame(eventType string, payload string) []byte {
	var headers bytes.Buffer
	headers.WriteByte(byte(len(":event-type")))
	headers.WriteString(":event-type")
	headers.WriteByte(7)
	_ = binary.Write(&headers, binary.BigEndian, uint16(len(eventType)))
	headers.WriteString(eventType)

	payloadBytes := []byte(payload)
	totalLength := 12 + headers.Len() + len(payloadBytes) + 4
	frame := make([]byte, totalLength)
	binary.BigEndian.PutUint32(frame[0:4], uint32(totalLength))
	binary.BigEndian.PutUint32(frame[4:8], uint32(headers.Len()))
	binary.BigEndian.PutUint32(frame[8:12], crc32.ChecksumIEEE(frame[:8]))
	copy(frame[12:12+headers.Len()], headers.Bytes())
	copy(frame[12+headers.Len():totalLength-4], payloadBytes)
	binary.BigEndian.PutUint32(frame[totalLength-4:], crc32.ChecksumIEEE(frame[:totalLength-4]))
	return frame
}

func requireSSEEvent(t *testing.T, body string, event string) {
	t.Helper()
	require.True(t, strings.Contains(body, "event: "+event), "missing SSE event %s in body: %s", event, body)
}

func requireKiroSSESequence(t *testing.T, body string, events []string) {
	t.Helper()
	last := -1
	for _, event := range events {
		needle := "event: " + event
		idx := strings.Index(body, needle)
		require.NotEqualf(t, -1, idx, "missing SSE event %s in body: %s", event, body)
		require.Greaterf(t, idx, last, "SSE event %s is out of order in body: %s", event, body)
		last = idx
	}
}

func TestKiroGatewayService_ForwardAnthropic_TruncatedFrameAfterOutputWritesSSEError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"Hello"}`),
			[]byte{0, 0, 0, 24},
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.Nil(t, result)
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.NotErrorAs(t, err, &failoverErr)

	bodyText := writer.Body.String()
	require.Equal(t, http.StatusOK, writer.Code)
	require.Equal(t, "text/event-stream", writer.Header().Get("Content-Type"))
	requireKiroSSESequence(t, bodyText, []string{
		"message_start",
		"content_block_start",
		"content_block_delta",
		"content_block_stop",
		"error",
	})
	require.Contains(t, bodyText, `"text":"Hello"`)
	require.Contains(t, bodyText, `"type":"error"`)
	require.Contains(t, bodyText, `"type":"upstream_error"`)
	require.NotContains(t, bodyText, "message_stop")
	require.NotContains(t, bodyText, "\n{\"error\"")
}

func TestKiroGatewayService_ForwardAnthropic_InvalidToolInputWritesSSEError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("toolUseEvent", `{"toolUseId":"toolu_bad","name":"lookup","input":"{\"query\":"}`),
			kiroTestFrame("toolUseEvent", `{"input":"not-json}"}`),
			kiroTestFrame("toolUseEvent", `{"stop":true}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"use tool"}],"tools":[{"name":"lookup","input_schema":{"type":"object"}}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.Nil(t, result)
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.NotErrorAs(t, err, &failoverErr)

	bodyText := writer.Body.String()
	require.Equal(t, http.StatusOK, writer.Code)
	require.Equal(t, "text/event-stream", writer.Header().Get("Content-Type"))
	requireKiroSSESequence(t, bodyText, []string{"message_start", "error"})
	require.Contains(t, bodyText, `"type":"upstream_error"`)
	require.NotContains(t, bodyText, "tool_use")
	require.NotContains(t, bodyText, "message_stop")
	require.NotContains(t, bodyText, "\n{\"error\"")
}

func TestKiroGatewayService_ForwardAnthropic_TruncatedEventStreamNonStreamReturnsFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"Hello"}`),
			[]byte{0, 0, 0, 24},
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":false,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.Nil(t, result)
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
	require.True(t, failoverErr.RetryableOnSameAccount)
	require.Equal(t, "first_token", failoverErr.Phase)
	require.Empty(t, writer.Body.String())
}

func TestKiroGatewayService_ForwardAnthropic_EmptyEventStreamNonStreamReturnsFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":false,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.Nil(t, result)
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
	require.True(t, failoverErr.RetryableOnSameAccount)
	require.Equal(t, "first_token", failoverErr.Phase)
	require.Empty(t, writer.Body.String())
}

func TestKiroGatewayService_ForwardAnthropic_InvalidToolInputNonStreamReturnsFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("toolUseEvent", `{"toolUseId":"toolu_bad","name":"lookup","input":"{\"query\":"}`),
			kiroTestFrame("toolUseEvent", `{"input":"not-json}"}`),
			kiroTestFrame("toolUseEvent", `{"stop":true}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":false,"messages":[{"role":"user","content":"use tool"}],"tools":[{"name":"lookup","input_schema":{"type":"object"}}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	writer := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(writer)

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	require.Nil(t, result)
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
	require.True(t, failoverErr.RetryableOnSameAccount)
	require.Equal(t, "first_token", failoverErr.Phase)
	require.Empty(t, writer.Body.String())
}

func TestKiroGatewayService_ForwardAnthropic_FinishWriteFailureDoesNotReturnFailoverOrWriteJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"Hello"}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":3,"outputTokens":2}}`),
		))
	}))
	defer upstream.Close()

	svc := newTestKiroGatewayService(upstream.URL)
	account := newTestKiroAccount()
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	parsed := kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Writer = &kiroFailingResponseWriter{ResponseWriter: c.Writer, failAfterWrites: 6}

	result, err := svc.ForwardAnthropic(context.Background(), c, account, body, parsed, false)
	var failoverErr *UpstreamFailoverError
	require.NotErrorAs(t, err, &failoverErr)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.Stream)

	bodyText := recorder.Body.String()
	require.Contains(t, bodyText, "event: message_start")
	require.Contains(t, bodyText, "event: content_block_delta")
	require.NotContains(t, bodyText, "\n{\"error\"")
	require.NotContains(t, bodyText, "\n{\"type\":\"error\",\"error\"")
}

type kiroFailingResponseWriter struct {
	gin.ResponseWriter
	writeCalls      int
	failAfterWrites int
	// failFrom, when set, fails the first write containing it and every
	// write after it.
	failFrom string
	failing  bool
}

func (w *kiroFailingResponseWriter) shouldFail(data string) bool {
	w.writeCalls++
	if w.failFrom != "" && strings.Contains(data, w.failFrom) {
		w.failing = true
	}
	return w.failing || (w.failAfterWrites > 0 && w.writeCalls > w.failAfterWrites)
}

func (w *kiroFailingResponseWriter) Write(data []byte) (int, error) {
	if w.shouldFail(string(data)) {
		return 0, errKiroTestWriteFailure{}
	}
	return w.ResponseWriter.Write(data)
}

func (w *kiroFailingResponseWriter) WriteString(data string) (int, error) {
	if w.shouldFail(data) {
		return 0, errKiroTestWriteFailure{}
	}
	return w.ResponseWriter.WriteString(data)
}

type errKiroTestWriteFailure struct{}

func (errKiroTestWriteFailure) Error() string { return "test write failure" }

// kiroTimingUpstream flushes headers, waits, sends a non-output metadata frame
// (first byte B), waits again, then sends the first content frame (first token T).
func kiroTimingUpstream() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		if flusher != nil {
			flusher.Flush()
		}
		time.Sleep(30 * time.Millisecond)
		_, _ = w.Write(kiroTestFrame("contextUsageEvent", `{"contextUsagePercentage":1.5}`))
		if flusher != nil {
			flusher.Flush()
		}
		time.Sleep(40 * time.Millisecond)
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"hello"}`),
			kiroTestFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":13,"outputTokens":5}}`),
		))
	}))
}

func TestKiroGatewayService_TimingFields(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name   string
		stream bool
		call   func(svc *KiroGatewayService, c *gin.Context, stream bool) (*ForwardResult, error)
	}{
		{name: "anthropic", call: func(svc *KiroGatewayService, c *gin.Context, stream bool) (*ForwardResult, error) {
			body := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":%t,"messages":[{"role":"user","content":"hi"}]}`, stream))
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))
			return svc.ForwardAnthropic(context.Background(), c, newTestKiroAccount(), body, kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}, false)
		}},
		{name: "chat_completions", call: func(svc *KiroGatewayService, c *gin.Context, stream bool) (*ForwardResult, error) {
			body := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4.6","stream":%t,"messages":[{"role":"user","content":"hi"}]}`, stream))
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
			return svc.ForwardAsChatCompletions(context.Background(), c, newTestKiroAccount(), body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: stream})
		}},
		{name: "responses", call: func(svc *KiroGatewayService, c *gin.Context, stream bool) (*ForwardResult, error) {
			body := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4.6","stream":%t,"input":"hi"}`, stream))
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
			return svc.ForwardAsResponses(context.Background(), c, newTestKiroAccount(), body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: stream})
		}},
	}

	for _, tc := range cases {
		for _, stream := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/stream=%t", tc.name, stream), func(t *testing.T) {
				upstream := kiroTimingUpstream()
				defer upstream.Close()

				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				result, err := tc.call(newTestKiroGatewayService(upstream.URL), c, stream)
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Equal(t, stream, result.Stream)

				require.NotNil(t, result.FirstByteMs, "first byte (R->B)")
				require.GreaterOrEqual(t, *result.FirstByteMs, 25)
				if !stream {
					// Buffered responses cannot observe a distinct first output.
					require.Nil(t, result.StreamFirstEventMs)
					require.Nil(t, result.FirstTokenMs)
					return
				}
				require.NotNil(t, result.StreamFirstEventMs, "first event (B->T)")
				require.NotNil(t, result.FirstTokenMs, "first token (R->T)")
				require.GreaterOrEqual(t, *result.StreamFirstEventMs, 35)
				// T-R, T-B and B-R share one tracker base; allow 1ms per rounding.
				require.InDelta(t, *result.FirstByteMs+*result.StreamFirstEventMs, *result.FirstTokenMs, 1)
			})
		}
	}
}

func TestKiroGatewayService_ThinkingTokensSeparatedFromOutput(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// reasoningTokens reads the client-visible reasoning token count at path:
	// from the JSON body when buffered, or from the last SSE payload that
	// carries it when streaming.
	reasoningTokens := func(body string, stream bool, path string) int64 {
		if !stream {
			return gjson.Get(body, path).Int()
		}
		var got int64
		for _, line := range strings.Split(body, "\n") {
			payload, ok := strings.CutPrefix(line, "data: ")
			if !ok {
				continue
			}
			if r := gjson.Get(payload, path); r.Exists() {
				got = r.Int()
			}
		}
		return got
	}

	cases := []struct {
		name string
		// Client usage paths for reasoning tokens; empty for anthropic, whose
		// usage has no reasoning breakdown.
		bufferedPath, streamPath string
		call                     func(svc *KiroGatewayService, c *gin.Context, stream bool) (*ForwardResult, error)
	}{
		{name: "anthropic", call: func(svc *KiroGatewayService, c *gin.Context, stream bool) (*ForwardResult, error) {
			body := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":%t,"messages":[{"role":"user","content":"hi"}]}`, stream))
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))
			return svc.ForwardAnthropic(context.Background(), c, newTestKiroAccount(), body, kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}, false)
		}},
		{
			name:         "chat_completions",
			bufferedPath: "usage.completion_tokens_details.reasoning_tokens",
			streamPath:   "usage.completion_tokens_details.reasoning_tokens",
			call: func(svc *KiroGatewayService, c *gin.Context, stream bool) (*ForwardResult, error) {
				body := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4.6","stream":%t,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hi"}]}`, stream))
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
				return svc.ForwardAsChatCompletions(context.Background(), c, newTestKiroAccount(), body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: stream})
			},
		},
		{
			name:         "responses",
			bufferedPath: "usage.output_tokens_details.reasoning_tokens",
			streamPath:   "response.usage.output_tokens_details.reasoning_tokens",
			call: func(svc *KiroGatewayService, c *gin.Context, stream bool) (*ForwardResult, error) {
				body := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4.6","stream":%t,"input":"hi"}`, stream))
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
				return svc.ForwardAsResponses(context.Background(), c, newTestKiroAccount(), body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: stream})
			},
		},
	}

	for _, tc := range cases {
		for _, stream := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/stream=%t", tc.name, stream), func(t *testing.T) {
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
					_, _ = w.Write(kiroTestEventStream(
						kiroTestFrame("reasoningContentEvent", `{"text":"Let me think through the problem step by step."}`),
						kiroTestFrame("reasoningContentEvent", `{"signature":"sig-abc"}`),
						kiroTestFrame("assistantResponseEvent", `{"content":"The answer is forty two."}`),
					))
				}))
				defer upstream.Close()

				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				result, err := tc.call(newTestKiroGatewayService(upstream.URL), c, stream)
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Equal(t, stream, result.Stream)
				require.Positive(t, result.Usage.ThinkingTokens)
				require.Less(t, result.Usage.ThinkingTokens, result.Usage.OutputTokens)

				path := tc.bufferedPath
				if stream {
					path = tc.streamPath
				}
				if path != "" {
					require.EqualValues(t, result.Usage.ThinkingTokens, reasoningTokens(rec.Body.String(), stream, path))
				}
			})
		}
	}
}

type kiroContextUsageSetCall struct {
	key   string
	value string
	ttl   time.Duration
}

// kiroContextUsageCacheStub is an in-memory KiroContextUsageStore; the Kiro
// gateway uses no other GatewayCache method.
type kiroContextUsageCacheStub struct {
	GatewayCache
	values map[string]string
	gets   []string
	sets   []kiroContextUsageSetCall
}

func (s *kiroContextUsageCacheStub) GetKiroContextUsage(_ context.Context, key string) (string, bool, error) {
	s.gets = append(s.gets, key)
	value, ok := s.values[key]
	return value, ok, nil
}

func (s *kiroContextUsageCacheStub) SetKiroContextUsage(_ context.Context, key string, value string, ttl time.Duration) error {
	s.sets = append(s.sets, kiroContextUsageSetCall{key: key, value: value, ttl: ttl})
	s.values[key] = value
	return nil
}

const (
	kiroContextUsageTestAPIKeyID   = int64(77)
	kiroContextUsageTestSession    = "sess-abc"
	kiroContextUsageTestStoreKey   = "kiro:ctx_usage:77:sess-abc"
	kiroContextUsageTestTotalInput = 1000
	kiroContextUsageTestOutput     = 5
)

// kiroContextUsageEndpoint drives one Kiro entry point in the context usage tests.
type kiroContextUsageEndpoint struct {
	name, path string
	// inputIncludesCache is true when the client input field is the OpenAI
	// total (uncached + cached) rather than the Anthropic uncached share.
	inputIncludesCache                    bool
	bufferedInputPath, bufferedCachedPath string
	streamInputPath, streamCachedPath     string
	// finalMarker opens the client write that delivers the end of the stream.
	finalMarker string
	call        func(ctx context.Context, svc *KiroGatewayService, c *gin.Context, stream bool) (*ForwardResult, error)
}

var kiroContextUsageEndpoints = []kiroContextUsageEndpoint{
	{
		name: "anthropic", path: "/v1/messages",
		bufferedInputPath: "usage.input_tokens", bufferedCachedPath: "usage.cache_read_input_tokens",
		streamInputPath: "usage.input_tokens", streamCachedPath: "usage.cache_read_input_tokens",
		finalMarker: "event: message_delta",
		call: func(ctx context.Context, svc *KiroGatewayService, c *gin.Context, stream bool) (*ForwardResult, error) {
			body := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":%t,"messages":[{"role":"user","content":"hi"}]}`, stream))
			return svc.ForwardAnthropic(ctx, c, newTestKiroAccount(), body, kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}, false)
		},
	},
	{
		name: "chat_completions", path: "/v1/chat/completions",
		inputIncludesCache: true,
		bufferedInputPath:  "usage.prompt_tokens", bufferedCachedPath: "usage.prompt_tokens_details.cached_tokens",
		streamInputPath: "usage.prompt_tokens", streamCachedPath: "usage.prompt_tokens_details.cached_tokens",
		finalMarker: "data: [DONE]",
		call: func(ctx context.Context, svc *KiroGatewayService, c *gin.Context, stream bool) (*ForwardResult, error) {
			body := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4.6","stream":%t,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hi"}]}`, stream))
			return svc.ForwardAsChatCompletions(ctx, c, newTestKiroAccount(), body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: stream})
		},
	},
	{
		name: "responses", path: "/v1/responses",
		inputIncludesCache: true,
		bufferedInputPath:  "usage.input_tokens", bufferedCachedPath: "usage.input_tokens_details.cached_tokens",
		streamInputPath: "response.usage.input_tokens", streamCachedPath: "response.usage.input_tokens_details.cached_tokens",
		finalMarker: "event: response.completed",
		call: func(ctx context.Context, svc *KiroGatewayService, c *gin.Context, stream bool) (*ForwardResult, error) {
			body := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4.6","stream":%t,"input":"hi"}`, stream))
			return svc.ForwardAsResponses(ctx, c, newTestKiroAccount(), body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: stream})
		},
	},
}

// newKiroContextUsageUpstream serves one Kiro reply reporting
// kiroContextUsageTestTotalInput input and kiroContextUsageTestOutput output tokens.
func newKiroContextUsageUpstream(t *testing.T) *httptest.Server {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(kiroTestEventStream(
			kiroTestFrame("assistantResponseEvent", `{"content":"hello"}`),
			kiroTestFrame("messageMetadataEvent", fmt.Sprintf(`{"tokenUsage":{"inputTokens":%d,"outputTokens":%d}}`, kiroContextUsageTestTotalInput, kiroContextUsageTestOutput)),
		))
	}))
	t.Cleanup(upstream.Close)
	return upstream
}

// forwardKiroContextUsage sends one request for ep through a Kiro gateway
// backed by store; prepare, when set, adjusts the gin context first.
func forwardKiroContextUsage(upstreamURL string, ep kiroContextUsageEndpoint, store *kiroContextUsageCacheStub, cacheKey string, stream bool, prepare func(c *gin.Context)) (*httptest.ResponseRecorder, *ForwardResult, error) {
	svc := newTestKiroGatewayService(upstreamURL)
	svc.cache = store
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, ep.path, nil)
	c.Set("api_key", &APIKey{ID: kiroContextUsageTestAPIKeyID})
	if prepare != nil {
		prepare(c)
	}
	result, err := ep.call(WithKiroCacheKey(context.Background(), cacheKey), svc, c, stream)
	return rec, result, err
}

func TestKiroGatewayService_CachedContextSplitsInputTokens(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := newKiroContextUsageUpstream(t)
	const totalInput = kiroContextUsageTestTotalInput

	// usageValue reads a client usage field: from the JSON body when buffered,
	// or from the last SSE payload carrying it when streaming.
	usageValue := func(body string, stream bool, path string) int64 {
		if !stream {
			return gjson.Get(body, path).Int()
		}
		var got int64
		for _, line := range strings.Split(body, "\n") {
			payload, ok := strings.CutPrefix(line, "data: ")
			if !ok {
				continue
			}
			if r := gjson.Get(payload, path); r.Exists() {
				got = r.Int()
			}
		}
		return got
	}

	cases := []struct {
		name     string
		cacheKey string
		// stored is the session's stored previous usage; "" means none.
		stored    string
		wantCache int
	}{
		{name: "continued conversation", cacheKey: kiroContextUsageTestSession, stored: "600:300", wantCache: 900},
		{name: "regenerated reply", cacheKey: kiroContextUsageTestSession, stored: "800:500", wantCache: 800},
		{name: "compacted context", cacheKey: kiroContextUsageTestSession, stored: "5000:100", wantCache: 0},
		{name: "legacy single value", cacheKey: kiroContextUsageTestSession, stored: "600", wantCache: 600},
		{name: "invalid stored value", cacheKey: kiroContextUsageTestSession, stored: "600:-1", wantCache: 0},
		{name: "no cache key", stored: "600:300", wantCache: 0},
	}

	for _, ep := range kiroContextUsageEndpoints {
		for _, stream := range []bool{true, false} {
			for _, tc := range cases {
				t.Run(fmt.Sprintf("%s/stream=%t/%s", ep.name, stream, tc.name), func(t *testing.T) {
					store := &kiroContextUsageCacheStub{values: map[string]string{}}
					if tc.stored != "" {
						store.values[kiroContextUsageTestStoreKey] = tc.stored
					}
					rec, result, err := forwardKiroContextUsage(upstream.URL, ep, store, tc.cacheKey, stream, nil)
					require.NoError(t, err)
					require.NotNil(t, result)
					require.Equal(t, stream, result.Stream)
					require.False(t, result.ClientDisconnect)
					require.Equal(t, totalInput, result.Usage.InputTokens+result.Usage.CacheReadInputTokens)
					require.Equal(t, tc.wantCache, result.Usage.CacheReadInputTokens)

					wantInput := totalInput - tc.wantCache
					if ep.inputIncludesCache {
						wantInput = totalInput
					}
					inputPath, cachedPath := ep.bufferedInputPath, ep.bufferedCachedPath
					if stream {
						inputPath, cachedPath = ep.streamInputPath, ep.streamCachedPath
					}
					body := rec.Body.String()
					require.EqualValues(t, wantInput, usageValue(body, stream, inputPath))
					require.EqualValues(t, tc.wantCache, usageValue(body, stream, cachedPath))

					if tc.cacheKey == "" {
						require.Empty(t, store.gets)
						require.Empty(t, store.sets)
						return
					}
					require.Equal(t, []string{kiroContextUsageTestStoreKey}, store.gets)
					wantValue := fmt.Sprintf("%d:%d", totalInput, kiroContextUsageTestOutput)
					require.Equal(t, []kiroContextUsageSetCall{{key: kiroContextUsageTestStoreKey, value: wantValue, ttl: 24 * time.Hour}}, store.sets)
				})
			}
		}
	}
}

// TestKiroGatewayService_CachedContextSkipsIncompleteRequests keeps the stored
// session usage when the client did not receive the whole reply.
func TestKiroGatewayService_CachedContextSkipsIncompleteRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := newKiroContextUsageUpstream(t)
	const stored = "600:300"

	for _, ep := range kiroContextUsageEndpoints {
		cases := []struct {
			name           string
			stream         bool
			prepare        func(c *gin.Context)
			wantDisconnect bool
		}{
			{
				name: "stream final write fails", stream: true, wantDisconnect: true,
				prepare: func(c *gin.Context) {
					c.Writer = &kiroFailingResponseWriter{ResponseWriter: c.Writer, failFrom: ep.finalMarker}
				},
			},
			{
				name: "buffered request canceled", stream: false,
				prepare: func(c *gin.Context) {
					ctx, cancel := context.WithCancel(c.Request.Context())
					cancel()
					c.Request = c.Request.WithContext(ctx)
				},
			},
		}
		for _, tc := range cases {
			t.Run(ep.name+"/"+tc.name, func(t *testing.T) {
				store := &kiroContextUsageCacheStub{values: map[string]string{kiroContextUsageTestStoreKey: stored}}
				rec, result, err := forwardKiroContextUsage(upstream.URL, ep, store, kiroContextUsageTestSession, tc.stream, tc.prepare)
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Equal(t, tc.stream, result.Stream)
				require.Equal(t, tc.wantDisconnect, result.ClientDisconnect)
				require.Equal(t, kiroContextUsageTestTotalInput, result.Usage.InputTokens+result.Usage.CacheReadInputTokens)
				require.Equal(t, 900, result.Usage.CacheReadInputTokens)
				require.Equal(t, kiroContextUsageTestOutput, result.Usage.OutputTokens)
				if tc.wantDisconnect {
					require.NotContains(t, rec.Body.String(), ep.finalMarker)
				}

				require.Equal(t, []string{kiroContextUsageTestStoreKey}, store.gets)
				require.Empty(t, store.sets)
				require.Equal(t, stored, store.values[kiroContextUsageTestStoreKey])
			})
		}
	}
}

// kiroTestMessageFrame builds an event-stream frame with arbitrary string
// headers, e.g. :message-type=exception.
func kiroTestMessageFrame(headerPairs [][2]string, payload string) []byte {
	var headers bytes.Buffer
	for _, pair := range headerPairs {
		headers.WriteByte(byte(len(pair[0])))
		headers.WriteString(pair[0])
		headers.WriteByte(7)
		_ = binary.Write(&headers, binary.BigEndian, uint16(len(pair[1])))
		headers.WriteString(pair[1])
	}
	payloadBytes := []byte(payload)
	totalLength := 12 + headers.Len() + len(payloadBytes) + 4
	frame := make([]byte, totalLength)
	binary.BigEndian.PutUint32(frame[0:4], uint32(totalLength))
	binary.BigEndian.PutUint32(frame[4:8], uint32(headers.Len()))
	binary.BigEndian.PutUint32(frame[8:12], crc32.ChecksumIEEE(frame[:8]))
	copy(frame[12:12+headers.Len()], headers.Bytes())
	copy(frame[12+headers.Len():totalLength-4], payloadBytes)
	binary.BigEndian.PutUint32(frame[totalLength-4:], crc32.ChecksumIEEE(frame[:totalLength-4]))
	return frame
}

func kiroTestForwardEntry(t *testing.T, svc *KiroGatewayService, c *gin.Context, account *Account, entry string, stream bool) error {
	t.Helper()
	switch entry {
	case "anthropic":
		body := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":%t,"messages":[{"role":"user","content":"hi"}]}`, stream))
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))
		_, err := svc.ForwardAnthropic(context.Background(), c, account, body, kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}, false)
		return err
	case "chat_completions":
		body := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4.6","stream":%t,"messages":[{"role":"user","content":"hi"}]}`, stream))
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
		_, err := svc.ForwardAsChatCompletions(context.Background(), c, account, body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: stream})
		return err
	default:
		body := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4.6","stream":%t,"input":"hi"}`, stream))
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
		_, err := svc.ForwardAsResponses(context.Background(), c, account, body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: stream})
		return err
	}
}

func kiroTestLastOpsEvent(t *testing.T, c *gin.Context) *OpsUpstreamErrorEvent {
	t.Helper()
	value, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := value.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.NotEmpty(t, events)
	return events[len(events)-1]
}

func TestKiroGatewayService_StreamFailuresRecordOpsUpstreamError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const exceptionPayload = `{"message":"Too many requests, slow down","secret_marker":"PAYLOAD_ONLY_IN_OPS"}`
	exceptionStream := kiroTestEventStream(kiroTestMessageFrame([][2]string{
		{":message-type", "exception"},
		{":exception-type", "ThrottlingException"},
	}, exceptionPayload))
	corrupted := kiroTestFrame("assistantResponseEvent", `{"content":"hello"}`)
	corrupted[len(corrupted)-1] ^= 0xff

	type scenario struct {
		name        string
		stream      []byte
		wantKind    string
		wantMessage string
		wantDetail  string
	}
	scenarios := []scenario{
		{name: "exception", stream: exceptionStream, wantKind: "stream_exception", wantMessage: "ThrottlingException: Too many requests, slow down", wantDetail: exceptionPayload},
		{name: "empty", stream: nil, wantKind: "empty_stream", wantMessage: "empty Kiro event stream"},
		{name: "crc", stream: corrupted, wantKind: "stream_error", wantMessage: "event stream message CRC mismatch"},
	}
	entries := map[string][]string{
		"exception": {"anthropic", "chat_completions", "responses"},
		"empty":     {"anthropic", "responses"},
		"crc":       {"anthropic", "chat_completions"},
	}

	for _, sc := range scenarios {
		for _, entry := range entries[sc.name] {
			for _, stream := range []bool{false, true} {
				if sc.name == "empty" && stream && entry == "anthropic" {
					// An empty Anthropic stream finishes normally after message_start.
					continue
				}
				t.Run(fmt.Sprintf("%s/%s/stream=%t", sc.name, entry, stream), func(t *testing.T) {
					upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
						_, _ = w.Write(sc.stream)
					}))
					defer upstream.Close()

					svc := newTestKiroGatewayService(upstream.URL)
					svc.cfg = &config.Config{Gateway: config.GatewayConfig{LogUpstreamErrorBody: true, LogUpstreamErrorBodyMaxBytes: 4096}}
					account := newTestKiroAccount()
					account.Name = "kiro-ops"
					rec := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(rec)

					err := kiroTestForwardEntry(t, svc, c, account, entry, stream)
					if sc.name == "empty" && stream {
						// Empty OpenAI-compatible streams complete without error.
						require.NoError(t, err)
						_, recorded := c.Get(OpsUpstreamErrorsKey)
						require.False(t, recorded)
						return
					}
					require.Error(t, err)

					event := kiroTestLastOpsEvent(t, c)
					require.Equal(t, sc.wantKind, event.Kind)
					require.Contains(t, event.Message, sc.wantMessage)
					require.Zero(t, event.UpstreamStatusCode)
					require.Equal(t, account.ID, event.AccountID)
					require.Equal(t, account.Name, event.AccountName)
					if sc.wantDetail != "" {
						require.JSONEq(t, sc.wantDetail, event.Detail)
						require.Equal(t, "ThrottlingException", event.Reason)
					}
					message, _ := c.Get(OpsUpstreamErrorMessageKey)
					require.Contains(t, message, sc.wantMessage)
					require.NotContains(t, rec.Body.String(), "PAYLOAD_ONLY_IN_OPS")
					require.NotContains(t, rec.Body.String(), "slow down")
				})
			}
		}
	}
}

func TestKiroRequestErrorCategory(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "deadline", err: fmt.Errorf("post: %w", context.DeadlineExceeded), want: "timeout"},
		{name: "canceled", err: fmt.Errorf("post: %w", context.Canceled), want: "context_canceled"},
		{name: "dns", err: &net.DNSError{Err: "no such host", Name: "q.example"}, want: "dns"},
		{name: "refused", err: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, want: "connection_refused"},
		{name: "unknown", err: errors.New("boom"), want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, kiroRequestErrorCategory(tt.err))
		})
	}

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	(&KiroGatewayService{}).recordKiroRequestError(c, newTestKiroAccount(), fmt.Errorf("kiro: %w", context.DeadlineExceeded))
	event := kiroTestLastOpsEvent(t, c)
	require.Equal(t, "request_error", event.Kind)
	require.Equal(t, "timeout", event.Detail)
}

func TestKiroUpstreamHTTPClientOptionsBoundOnlyResponseHeaders(t *testing.T) {
	opts := kiroUpstreamHTTPClientOptions("")
	require.Zero(t, opts.Timeout)
	require.Equal(t, 300*time.Second, opts.ResponseHeaderTimeout)

	httpClient, err := httpclient.GetClient(opts)
	require.NoError(t, err)
	require.Zero(t, httpClient.Timeout)
}

type kiroTestTimeoutNetError struct{}

func (kiroTestTimeoutNetError) Error() string {
	return "net/http: request canceled (Client.Timeout or context cancellation while reading body)"
}
func (kiroTestTimeoutNetError) Timeout() bool   { return true }
func (kiroTestTimeoutNetError) Temporary() bool { return false }

func TestKiroRecordStreamErrorMarksTransportFailureClass(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "net_timeout", err: fmt.Errorf("read: %w", kiroTestTimeoutNetError{}), want: "timeout"},
		{name: "deadline", err: fmt.Errorf("read: %w", context.DeadlineExceeded), want: "timeout"},
		{name: "canceled", err: fmt.Errorf("read: %w", context.Canceled), want: "context_canceled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			(&KiroGatewayService{}).recordKiroStreamError(c, newTestKiroAccount(), tt.err)
			event := kiroTestLastOpsEvent(t, c)
			require.Equal(t, "stream_error", event.Kind)
			require.Equal(t, tt.want, event.Reason)
			require.Equal(t, tt.want, event.Detail)
			require.Equal(t, tt.err.Error(), event.Message)
		})
	}
}

type kiroIdleTestBody struct {
	reads  chan []byte
	closed chan struct{}
	once   atomic.Bool
}

func newKiroIdleTestBody() *kiroIdleTestBody {
	return &kiroIdleTestBody{reads: make(chan []byte, 16), closed: make(chan struct{})}
}

func (b *kiroIdleTestBody) Read(p []byte) (int, error) {
	select {
	case data := <-b.reads:
		return copy(p, data), nil
	case <-b.closed:
		return 0, errors.New("read on closed body")
	}
}

func (b *kiroIdleTestBody) Close() error {
	if b.once.CompareAndSwap(false, true) {
		close(b.closed)
	}
	return nil
}

func TestKiroIdleTimeoutReadCloser(t *testing.T) {
	const interval = 60 * time.Millisecond

	t.Run("non-positive interval returns original body", func(t *testing.T) {
		for _, d := range []time.Duration{0, -time.Second} {
			body := newKiroIdleTestBody()
			require.Same(t, body, newKiroIdleTimeoutReadCloser(body, d))
		}
	})

	t.Run("steady data does not time out", func(t *testing.T) {
		body := newKiroIdleTestBody()
		rc := newKiroIdleTimeoutReadCloser(body, interval)
		defer func() { _ = rc.Close() }()
		buf := make([]byte, 8)
		for i := 0; i < 6; i++ {
			time.Sleep(interval / 3)
			body.reads <- []byte("x")
			n, err := rc.Read(buf)
			require.NoError(t, err)
			require.Equal(t, 1, n)
		}
	})

	t.Run("idle upstream returns timeout error", func(t *testing.T) {
		body := newKiroIdleTestBody()
		rc := newKiroIdleTimeoutReadCloser(body, interval)
		defer func() { _ = rc.Close() }()
		body.reads <- []byte("x")
		buf := make([]byte, 8)
		_, err := rc.Read(buf)
		require.NoError(t, err)

		start := time.Now()
		_, err = rc.Read(buf)
		require.Error(t, err)
		require.Less(t, time.Since(start), 2*time.Second)
		require.Equal(t, "timeout", kiroRequestErrorCategory(err))
		require.Equal(t, "timeout", kiroRequestErrorCategory(fmt.Errorf("truncated event stream frame: %w", err)))
		require.Contains(t, err.Error(), "kiro upstream stream idle timeout after 60ms")
		var netErr net.Error
		require.ErrorAs(t, err, &netErr)
		require.True(t, netErr.Timeout())

		_, err = rc.Read(buf)
		require.Equal(t, "timeout", kiroRequestErrorCategory(err))
	})

	t.Run("close stops the timer", func(t *testing.T) {
		body := newKiroIdleTestBody()
		rc := newKiroIdleTimeoutReadCloser(body, interval).(*kiroIdleTimeoutReadCloser)
		require.NoError(t, rc.Close())
		time.Sleep(3 * interval)
		rc.mu.Lock()
		timedOut := rc.timedOut
		rc.mu.Unlock()
		require.False(t, timedOut)
	})
}

// newKiroHangingUpstream sends response headers and one event, then holds the
// connection open without data until the returned release func is called.
func newKiroHangingUpstream(t *testing.T) (*httptest.Server, func()) {
	t.Helper()
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(kiroTestEventStream(kiroTestFrame("assistantResponseEvent", `{"content":"Hello"}`)))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	var once atomic.Bool
	return upstream, func() {
		if once.CompareAndSwap(false, true) {
			close(release)
		}
		upstream.Close()
	}
}

func requireKiroStreamIdleTimeoutOpsEvent(t *testing.T, c *gin.Context) {
	t.Helper()
	eventsValue, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := eventsValue.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 1)
	require.Equal(t, "stream_error", events[0].Kind)
	require.Equal(t, "timeout", events[0].Reason)
	require.Equal(t, "timeout", events[0].Detail)
	require.Contains(t, events[0].Message, "kiro upstream stream idle timeout")
}

func TestKiroGatewayService_StreamIdleTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const idle = 100 * time.Millisecond

	t.Run("config seconds map to duration and zero disables", func(t *testing.T) {
		require.Zero(t, (*KiroGatewayService)(nil).kiroStreamIdleTimeout())
		require.Zero(t, (&KiroGatewayService{}).kiroStreamIdleTimeout())
		require.Zero(t, (&KiroGatewayService{cfg: &config.Config{}}).kiroStreamIdleTimeout())
		svc := &KiroGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{StreamDataIntervalTimeout: 180}}}
		require.Equal(t, 180*time.Second, svc.kiroStreamIdleTimeout())
	})

	t.Run("anthropic streaming", func(t *testing.T) {
		upstream, release := newKiroHangingUpstream(t)
		defer release()
		svc := newTestKiroGatewayService(upstream.URL)
		svc.streamIdleTimeoutOverride = idle
		body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		writer := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(writer)

		start := time.Now()
		result, err := svc.ForwardAnthropic(context.Background(), c, newTestKiroAccount(), body, kiro.AnthropicRequest{Model: "claude-sonnet-4.6"}, false)
		require.Less(t, time.Since(start), 5*time.Second)
		require.Nil(t, result)
		require.Error(t, err)
		var failoverErr *UpstreamFailoverError
		require.NotErrorAs(t, err, &failoverErr)
		bodyText := writer.Body.String()
		require.Contains(t, bodyText, `"text":"Hello"`)
		require.Contains(t, bodyText, `"type":"upstream_error"`)
		require.Contains(t, bodyText, "Failed to parse Kiro event stream")
		requireKiroStreamIdleTimeoutOpsEvent(t, c)
	})

	for _, tc := range []struct {
		name    string
		path    string
		body    string
		forward func(*KiroGatewayService, *gin.Context, []byte) (*ForwardResult, error)
	}{
		{
			name: "chat completions streaming",
			path: "/v1/chat/completions",
			body: `{"model":"claude-sonnet-4.6","stream":true,"messages":[{"role":"user","content":"hi"}]}`,
			forward: func(svc *KiroGatewayService, c *gin.Context, body []byte) (*ForwardResult, error) {
				return svc.ForwardAsChatCompletions(context.Background(), c, newTestKiroAccount(), body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: true})
			},
		},
		{
			name: "responses streaming",
			path: "/v1/responses",
			body: `{"model":"claude-sonnet-4.6","stream":true,"input":"hi"}`,
			forward: func(svc *KiroGatewayService, c *gin.Context, body []byte) (*ForwardResult, error) {
				return svc.ForwardAsResponses(context.Background(), c, newTestKiroAccount(), body, &ParsedRequest{Model: "claude-sonnet-4.6", Stream: true})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream, release := newKiroHangingUpstream(t)
			defer release()
			svc := newTestKiroGatewayService(upstream.URL)
			svc.streamIdleTimeoutOverride = idle
			body := []byte(tc.body)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(body))

			start := time.Now()
			result, err := tc.forward(svc, c, body)
			require.Less(t, time.Since(start), 5*time.Second)
			require.Nil(t, result)
			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr)
			require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
			require.Equal(t, "failed to parse Kiro event stream", string(failoverErr.ResponseBody))
			require.True(t, failoverErr.RetryableOnSameAccount)
			requireKiroStreamIdleTimeoutOpsEvent(t, c)
		})
	}
}
