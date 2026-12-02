package handler

import (
	"context"
	"strings"
	"testing"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

func TestOpenAIResponsesWebSocket_JSONValidation(t *testing.T) {
	invalid := []struct {
		name    string
		payload string
		reason  string
	}{
		{"duplicate_model", `{"type":"response.create","model":"gpt-5.4","model":"gpt-4.1","stream":false}`, `declares field "model" more than once`},
		{"identical_model", `{"type":"response.create","model":"gpt-5.4","model":"gpt-5.4","stream":false}`, `declares field "model" more than once`},
		{"duplicate_type", `{"type":"response.create","type":"session.update","model":"gpt-5.4","stream":false}`, `declares field "type" more than once`},
		{"escaped_model", `{"type":"response.create","model":"gpt-5.4","m\u006fdel":"gpt-4.1","stream":false}`, `declares field "model" more than once`},
		{"nested_object", `{"type":"response.create","model":"gpt-5.4","metadata":{"secret":"one","secret":"two"}}`, `declares field "metadata.secret" more than once`},
		{"array_object", `{"type":"response.create","model":"gpt-5.4","input":[{"role":"user","role":"user"}]}`, `declares field "input[0].role" more than once`},
		{"session_update", `{"type":"session.update","session":{"model":"gpt-5.4","model":"gpt-4.1"}}`, `declares field "session.model" more than once`},
		{"invalid_json", `{"type":"response.create","model":"gpt-5.4",`, "invalid JSON payload"},
		{"trailing_json", `{"type":"response.create","model":"gpt-5.4"} {}`, "invalid JSON payload"},
		{"duplicate_invalid_suffix", `{"type":"response.create","model":"gpt-5.4","model":"gpt-4.1","tail":`, "invalid JSON payload"},
		{"duplicate_trailing_json", `{"type":"response.create","model":"gpt-5.4","model":"gpt-4.1"} {}`, "invalid JSON payload"},
	}
	for _, boundary := range []string{"first", "later"} {
		t.Run(boundary, func(t *testing.T) {
			for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeDedicated, service.OpenAIWSIngressModeHTTPBridge} {
				t.Run(mode, func(t *testing.T) {
					for _, msgType := range []coderws.MessageType{coderws.MessageText, coderws.MessageBinary} {
						t.Run(msgType.String(), func(t *testing.T) {
							for _, tc := range invalid {
								t.Run(tc.name, func(t *testing.T) {
									wsCase := openAIResponsesWSUsageLogCase{
										firstPayload:     `{"type":"response.create","model":"gpt-5.4","stream":false}`,
										group:            wsAllowlistGroup(false, "gpt-5.4", "gpt-4.1"),
										ingressMode:      mode,
										closeReason:      tc.reason,
										bodyMemoryBudget: pkghttputil.NewBodyMemoryBudget(1 << 20),
									}
									if boundary == "first" {
										wsCase.firstPayload = tc.payload
										wsCase.firstMessageType = msgType
										wsCase.firstFrameCloseExpected = true
										if tc.name == "session_update" {
											wsCase.closeReason = "model is required in first response.create payload"
										}
									} else {
										wsCase.secondPayload = tc.payload
										wsCase.secondMessageType = msgType
										wsCase.secondTurnCloseExpected = true
									}
									got := runOpenAIResponsesWebSocketUsageLogCase(t, wsCase)
									if boundary == "later" {
										require.Len(t, got.logs, 1)
									}
								})
							}
						})
					}
				})
			}
		})
	}
}

func TestOpenAIResponsesWebSocket_JSONValidationValidPayloads(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeDedicated, service.OpenAIWSIngressModeHTTPBridge} {
		t.Run(mode, func(t *testing.T) {
			payload := `{"type":"response.create","model":"gpt-5.4","stream":false,"metadata":{"left":{"key":1},"right":{"key":2},"labels":{"id":1,"ID":2},"text":"{\"key\":1,\"key\":2}"},"large_integer":9007199254740993123456789}`
			got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
				firstPayload:      payload,
				secondPayload:     payload,
				firstMessageType:  coderws.MessageBinary,
				secondMessageType: coderws.MessageBinary,
				ingressMode:       mode,
				bodyMemoryBudget:  pkghttputil.NewBodyMemoryBudget(1 << 20),
			})
			require.Len(t, got.logs, 2)
			require.Len(t, got.upstreamPayloads, 2)
		})
	}
	t.Run("passthrough_session_bytes_and_binary_type", func(t *testing.T) {
		payload := " {\"type\":\"session.update\",\"session\":{\"metadata\":{\"left\":{\"key\":1},\"right\":{\"key\":1}},\"large\":1e9999}} \n"
		got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
			firstPayload:     `{"type":"response.create","model":"gpt-5.4","stream":false}`,
			midPayload:       payload,
			midMessageType:   coderws.MessageBinary,
			secondPayload:    `{"type":"response.create","model":"gpt-5.4","stream":false}`,
			ingressMode:      service.OpenAIWSIngressModePassthrough,
			bodyMemoryBudget: pkghttputil.NewBodyMemoryBudget(1 << 20),
		})
		require.Equal(t, []byte(payload), got.upstreamPayloads[1])
		require.Equal(t, coderws.MessageBinary, got.upstreamMessageTypes[1])
		require.Len(t, got.logs, 2)
	})
}

func TestOpenAIResponsesWebSocket_JSONValidationBudget(t *testing.T) {
	const budgetBytes = 1 << 20
	for _, boundary := range []string{"first", "later"} {
		for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeDedicated, service.OpenAIWSIngressModeHTTPBridge} {
			t.Run(boundary+"/"+mode, func(t *testing.T) {
				budget := pkghttputil.NewBodyMemoryBudget(budgetBytes)
				occupyCtx, release := pkghttputil.WithRequestBodyMemoryBudget(context.Background(), budget)
				defer release()
				wsCase := openAIResponsesWSUsageLogCase{
					firstPayload:     `{"type":"response.create","model":"gpt-5.4","stream":false}`,
					ingressMode:      mode,
					bodyMemoryBudget: budget,
					closeStatus:      coderws.StatusTryAgainLater,
					closeReason:      "websocket JSON validation resources exhausted",
				}
				if boundary == "first" {
					require.NoError(t, pkghttputil.ReserveRequestBodyMemory(occupyCtx, budgetBytes))
					wsCase.firstFrameCloseExpected = true
				} else {
					wsCase.secondPayload = `{"type":"session.update","session":{"model":"gpt-5.4"}}`
					wsCase.secondMessageType = coderws.MessageBinary
					wsCase.secondTurnCloseExpected = true
					wsCase.afterFirstUpstreamRequest = func(*service.ChannelService) error {
						return pkghttputil.ReserveRequestBodyMemory(occupyCtx, budgetBytes-(64<<10))
					}
				}
				runOpenAIResponsesWebSocketUsageLogCase(t, wsCase)
				release()
				probeCtx, releaseProbe := pkghttputil.WithRequestBodyMemoryBudget(context.Background(), budget)
				defer releaseProbe()
				require.NoError(t, pkghttputil.ReserveRequestBodyMemory(probeCtx, budgetBytes))
			})
		}
	}
}

func TestOpenAIResponsesWebSocket_JSONValidationAllModelsAllowed(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeDedicated, service.OpenAIWSIngressModeHTTPBridge} {
		for _, boundary := range []string{"first", "later"} {
			t.Run(mode+"/"+boundary, func(t *testing.T) {
				duplicate := `{"type":"response.create","model":"gpt-5.4","model":"gpt-4.1","stream":false}`
				wsCase := openAIResponsesWSUsageLogCase{
					firstPayload: `{"type":"response.create","model":"gpt-5.4","stream":false}`,
					group:        wsAllowlistGroup(true, "gpt-5.4", "gpt-4.1"),
					ingressMode:  mode,
					closeReason:  `declares field "model" more than once`,
				}
				if boundary == "first" {
					wsCase.firstPayload = duplicate
					wsCase.firstFrameCloseExpected = true
				} else {
					wsCase.secondPayload = duplicate
					wsCase.secondTurnCloseExpected = true
				}
				runOpenAIResponsesWebSocketUsageLogCase(t, wsCase)
			})
		}
	}
}

func TestOpenAIResponsesWebSocket_JSONValidationDepth(t *testing.T) {
	payload := `{"type":"response.create","model":"gpt-5.4","metadata":` + strings.Repeat("[", 10000) + `0` + strings.Repeat("]", 10000) + `}`
	runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload:            payload,
		firstFrameCloseExpected: true,
		closeReason:             "JSON nesting depth limit exceeded",
		bodyMemoryBudget:        pkghttputil.NewBodyMemoryBudget(32 << 20),
	})
}
