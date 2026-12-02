package handler

import (
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestStampAnthropicForwardReasoningEffortPreservesRequestedMax(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	body := []byte(`{"model":"claude-opus-4-6","output_config":{"effort":"max"},"messages":[{"role":"user","content":"hello"}]}`)
	bindRequestedReasoningEffort(c, body, "claude-opus-4-6")
	mapped, changed, err := service.ApplyReasoningEffortPolicy(body, "high", nil, "")
	require.NoError(t, err)
	require.True(t, changed)
	parsed, err := service.ParseGatewayRequest(service.NewRequestBodyRef(mapped), service.PlatformAnthropic)
	require.NoError(t, err)
	require.Equal(t, "high", parsed.OutputEffort)
	for _, captured := range []bool{false, true} {
		result := &service.ForwardResult{ReasoningEffortCaptured: captured}
		if captured {
			result.ReasoningEffort = service.NormalizeClaudeOutputEffort("high")
		}
		stampAnthropicForwardReasoningEffort(result, c, parsed)
		require.Equal(t, service.NormalizeClaudeOutputEffort("max"), result.RequestedReasoningEffort)
		require.Equal(t, service.NormalizeClaudeOutputEffort("high"), result.ReasoningEffort)
	}
}

func TestStampAnthropicForwardReasoningEffortKeepsObservedOmission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	body := []byte(`{"model":"claude-opus-4-6","output_config":{"effort":"max"}}`)
	bindRequestedReasoningEffort(c, body, "claude-opus-4-6")
	// A fallback may still hold the pre-sanitization body. An observed omitted
	// wire effort must not be replaced by that stale effort or thinking default.
	parsed := &service.ParsedRequest{OutputEffort: "max", ThinkingEnabled: true}
	result := &service.ForwardResult{Model: "kimi-k2-thinking", ReasoningEffortCaptured: true}
	stampAnthropicForwardReasoningEffort(result, c, parsed)
	require.Equal(t, service.NormalizeClaudeOutputEffort("max"), result.RequestedReasoningEffort)
	require.Nil(t, result.ReasoningEffort)
}

func TestStampAnthropicForwardReasoningEffortKeepsLegacyThinkingDefault(t *testing.T) {
	for _, captured := range []bool{false, true} {
		result := &service.ForwardResult{Model: "kimi-k2-thinking", ReasoningEffortCaptured: captured}
		stampAnthropicForwardReasoningEffort(result, nil, &service.ParsedRequest{ThinkingEnabled: true})
		require.Equal(t, service.NormalizeClaudeOutputEffort("high"), result.ReasoningEffort)
	}
}
