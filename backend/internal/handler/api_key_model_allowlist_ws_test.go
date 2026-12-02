package handler

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestOpenAIResponsesWebSocket_APIKeyFirstFrameCandidates(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeDedicated} {
		for _, tc := range []struct{ payload, closeReason string }{
			{`{"type":"response.create","model":"gpt-4.1"}`, ""},
			{`{"type":"response.create","model":"gpt-5.4-high"}`, ""},
			{`{"type":"response.create","model":"models/gpt-5.4"}`, ""},
			{`{"type":"response.create","model":"gpt-5.4","model":"gpt-4.1"}`, `Model "gpt-4.1" is not available for this API key`},
			{`{"type":"response.create","model":"gpt-5.4","MODEL":"gpt-4.1"}`, ""},
			{`{"type":"response.create","model":"gpt-5.4","session":{"model":"gpt-4.1"}}`, ""},
		} {
			t.Run(mode+tc.payload, func(t *testing.T) {
				runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
					firstPayload:            tc.payload,
					closeReason:             tc.closeReason,
					modelAllowlist:          &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"gpt-5.4"}},
					ingressMode:             mode,
					firstFrameCloseExpected: true,
				})
			})
		}
	}
}

func TestOpenAIResponsesWebSocket_APIKeySubsequentTurnCandidates(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeDedicated} {
		for _, tc := range []struct{ payload, closeReason string }{
			{`{"type":"response.create","model":"gpt-4.1"}`, ""},
			{`{"type":"response.create","model":"gpt-5.4","Model":"gpt-4.1"}`, `declares field "Model" more than once`},
		} {
			t.Run(mode+tc.payload, func(t *testing.T) {
				runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
					firstPayload:            `{"type":"response.create","model":"gpt-5.4"}`,
					secondPayload:           tc.payload,
					closeReason:             tc.closeReason,
					modelAllowlist:          &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"gpt-5.4"}},
					ingressMode:             mode,
					secondTurnCloseExpected: true,
				})
			})
		}
	}
}

func TestOpenAIResponsesWebSocket_APIKeyInheritedModel(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeDedicated} {
		t.Run(mode, func(t *testing.T) {
			got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
				firstPayload:   `{"type":"response.create","model":"gpt-5.4"}`,
				secondPayload:  `{"type":"response.create"}`,
				modelAllowlist: &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"gpt-5.4"}},
				ingressMode:    mode,
			})
			require.Len(t, got.clientEvents, 2)
			require.Len(t, got.upstreamPayloads, 2)
		})
	}
}

func TestOpenAIResponsesWebSocket_APIKeySessionUpdateRotation(t *testing.T) {
	runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload:            `{"type":"response.create","model":"gpt-5.4"}`,
		midPayload:              `{"type":"session.update","session":{"model":"gpt-4.1"}}`,
		secondPayload:           `{"type":"response.create","session":{"model":"gpt-5.4"}}`,
		modelAllowlist:          &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"gpt-5.4"}},
		ingressMode:             service.OpenAIWSIngressModePassthrough,
		secondTurnCloseExpected: true,
	})
}
