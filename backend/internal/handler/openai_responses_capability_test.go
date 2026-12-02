package handler

import (
	"errors"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestResolveOpenAIResponsesRequiredCapability_ClaudeNativeReasonsStillRequireNative(t *testing.T) {
	body := []byte(`{"model":"claude-haiku-4.5","stream":true,"include":["reasoning.encrypted_content"],"reasoning":{"summary":"auto"},"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"pong"}]}]}`)

	capability, message := resolveOpenAIResponsesRequiredCapability(false, "claude-haiku-4.5", body)

	require.Equal(t, service.OpenAIEndpointCapabilityResponsesNative, capability)
	require.Contains(t, message, "include")
	require.Contains(t, message, "reasoning.summary")
}

func TestResolveOpenAIResponsesRequiredCapability_OpenAIModelStillRequiresNative(t *testing.T) {
	body := []byte(`{"model":"gpt-5.4","stream":true,"previous_response_id":"resp_123","store":true,"include":["reasoning.encrypted_content"],"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"pong"}]}]}`)

	capability, message := resolveOpenAIResponsesRequiredCapability(false, "gpt-5.4", body)

	require.Equal(t, service.OpenAIEndpointCapabilityResponsesNative, capability)
	require.Contains(t, message, "previous_response_id")
	require.Contains(t, message, "store")
}

func TestResolveOpenAIResponsesRequiredCapability_OpenAIModelSoftNativeDecorationsAllowChatFallback(t *testing.T) {
	body := []byte(`{"model":"gpt-5.4","stream":true,"include":["reasoning.encrypted_content"],"reasoning":{"summary":"auto"},"tools":[{"type":"web_search"}],"input":[{"type":"reasoning","summary":[{"type":"summary_text","text":"thinking"}],"encrypted_content":"enc"},{"type":"web_search_call","status":"completed","action":{"type":"search","query":"openai"}},{"role":"user","content":[{"type":"input_text","text":"pong"}]}]}`)

	capability, message := resolveOpenAIResponsesRequiredCapability(false, "gpt-5.4", body)

	require.Equal(t, service.OpenAIEndpointCapabilityResponses, capability)
	require.Empty(t, message)
}

func TestResolveOpenAIResponsesRequiredCapability_OpenAIModelAdditionalCustomToolsAllowChatFallback(t *testing.T) {
	body := []byte(`{"model":"gpt-5.4","stream":true,"input":[{"type":"additional_tools","tools":[{"type":"custom","name":"exec"},{"type":"tool_search"},{"type":"namespace","name":"mcp","tools":[{"type":"function","name":"read"}]}]},{"role":"user","content":[{"type":"input_text","text":"pong"}]}]}`)

	capability, message := resolveOpenAIResponsesRequiredCapability(false, "gpt-5.4", body)

	require.Equal(t, service.OpenAIEndpointCapabilityResponses, capability)
	require.Empty(t, message)
}

func TestOpenAIResponsesEndpointCapabilityClientMessage(t *testing.T) {
	const endpointIncompatibleMessage = "No available OpenAI accounts support native /v1/responses semantics; chat_completions upstream accounts are incompatible."

	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "actual endpoint incompatibility",
			err: &service.OpenAIAccountSelectionError{
				Reason: service.OpenAISelectionFailureReasonEndpointIncompatible,
				Cause:  service.ErrNoAvailableAccounts,
			},
			want: endpointIncompatibleMessage,
		},
		{
			name: "channel model restriction",
			err: &service.OpenAIAccountSelectionError{
				Reason: service.OpenAISelectionFailureReasonChannelModelRestricted,
				Detail: "当前分组测试不支持 gpt-5.4 模型",
				Cause:  service.NewChannelModelRestrictionError(1, "测试", "gpt-5.4", "gpt-5.4"),
			},
		},
		{name: "nil error"},
		{name: "ordinary no-account error", err: service.ErrNoAvailableAccounts},
		{
			name: "ordinary scheduling reason",
			err: &service.OpenAIAccountSelectionError{
				Reason: "warm_pool_empty",
				Cause:  service.ErrNoAvailableAccounts,
			},
		},
		{
			name: "model unsupported continues downstream classification",
			err: &service.OpenAIAccountSelectionError{
				Reason: service.OpenAISelectionFailureReasonModelUnsupported,
				Cause:  service.ErrNoAvailableAccounts,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := openAIResponsesEndpointCapabilityClientMessage(tt.err, service.OpenAIEndpointCapabilityResponsesNative)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestOpenAIMessagesEndpointCapabilityClientMessageUsesTypedError(t *testing.T) {
	endpointErr := &service.OpenAIAccountSelectionError{
		Reason: service.OpenAISelectionFailureReasonEndpointIncompatible,
		Cause:  service.ErrNoAvailableAccounts,
	}
	require.Contains(t, openAIResponsesEndpointCapabilityClientMessage(endpointErr, service.OpenAIEndpointCapabilityMessages), "/v1/messages")

	for _, err := range []error{
		service.ErrNoAvailableAccounts,
		&service.OpenAIAccountSelectionError{Reason: "concurrency_backend_error", Cause: errors.New("database unavailable")},
		&service.OpenAIAccountSelectionError{
			Reason: service.OpenAISelectionFailureReasonChannelModelRestricted,
			Cause:  service.NewChannelModelRestrictionError(1, "restricted", "gpt-5.4", "gpt-5.4"),
		},
	} {
		require.Empty(t, openAIResponsesEndpointCapabilityClientMessage(err, service.OpenAIEndpointCapabilityMessages))
	}
}

func TestOpenAIEndpointCapabilityCloseReasonUsesTypedError(t *testing.T) {
	endpointErr := &service.OpenAIAccountSelectionError{
		Reason: service.OpenAISelectionFailureReasonEndpointIncompatible,
		Cause:  service.ErrNoAvailableAccounts,
	}
	require.Contains(t, openAIEndpointCapabilityCloseReason(endpointErr, service.OpenAIEndpointCapabilityResponsesWebSocket, "gpt-5.4"), "not supported")

	modelErr := &service.OpenAIAccountSelectionError{
		Reason: service.OpenAISelectionFailureReasonModelUnsupported,
		Cause:  service.ErrNoAvailableAccounts,
	}
	require.Contains(t, openAIEndpointCapabilityCloseReason(modelErr, service.OpenAIEndpointCapabilityResponsesWebSocket, "gpt-5.4"), "gpt-5.4")

	for _, err := range []error{
		service.ErrNoAvailableAccounts,
		&service.OpenAIAccountSelectionError{Reason: "concurrency_backend_error", Cause: errors.New("redis unavailable")},
		&service.OpenAIAccountSelectionError{
			Reason: service.OpenAISelectionFailureReasonChannelModelRestricted,
			Cause:  service.NewChannelModelRestrictionError(1, "restricted", "gpt-5.4", "gpt-5.4"),
		},
	} {
		require.Empty(t, openAIEndpointCapabilityCloseReason(err, service.OpenAIEndpointCapabilityResponsesWebSocket, "gpt-5.4"))
	}
}
