package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestGatewayForwardCapturesWireReasoningEffort(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, passthrough := range []bool{false, true} {
		for _, mode := range []string{"nonstream", "stream", "partial"} {
			for _, effort := range []string{"max", "high", ""} {
				t.Run(fmt.Sprintf("passthrough=%t/%s/effort=%s", passthrough, mode, effort), func(t *testing.T) {
					stream := mode != "nonstream"
					body := []byte(fmt.Sprintf(`{"model":"claude-opus-4-6","stream":%t,"max_tokens":1024,"messages":[{"role":"user","content":"hello"}]}`, stream))
					if effort != "" {
						body = []byte(strings.TrimSuffix(string(body), "}") + `,"output_config":{"effort":"` + effort + `"}}`)
					}
					parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
					require.NoError(t, err)
					response := `{"id":"msg_effort","type":"message","role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":11,"output_tokens":5}}`
					contentType := "application/json"
					if stream {
						contentType = "text/event-stream"
						response = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_effort\",\"type\":\"message\",\"model\":\"claude-opus-4-6\",\"usage\":{\"input_tokens\":11}}}\n\n" +
							"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n" +
							"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n"
						if mode == "stream" {
							response += "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
						}
					}
					upstream := &anthropicHTTPUpstreamRecorder{resp: &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{contentType}},
						Body:       io.NopCloser(strings.NewReader(response)),
					}}
					svc := newForwardPartialUsageServiceForTest(upstream)
					account := newAnthropicAPIKeyAccountForTest()
					account.Extra["anthropic_passthrough"] = passthrough
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
					result, err := svc.Forward(context.Background(), c, account, parsed)
					if mode == "partial" {
						require.ErrorContains(t, err, "missing terminal event")
					} else {
						require.NoError(t, err)
					}
					require.NotNil(t, result)
					require.Equal(t, effort, gjson.GetBytes(upstream.lastBody, "output_config.effort").String())
					require.Equal(t, NormalizeClaudeOutputEffort(effort), result.ReasoningEffort)
					require.True(t, result.ReasoningEffortCaptured)
					require.Equal(t, 11, result.Usage.InputTokens)
					require.Equal(t, 5, result.Usage.OutputTokens)
				})
			}
		}
	}
}
