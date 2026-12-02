//go:build unit

package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Exercise the real Messages Forward path using only in-memory upstream responses.
// Each returned assistant message is echoed into the next two upstream requests.
func TestAntigravityForwardMessagesSignedPartsReplay(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name  string
		parts []string
		want  []antigravity.ClaudeContentItem
	}{
		{
			name:  "signed_text_between_plain_text",
			parts: []string{`{"text":"before"}`, `{"text":"signed","thoughtSignature":"synthetic-answer"}`, `{"text":"after"}`},
			want: []antigravity.ClaudeContentItem{
				{Type: "text", Text: "before"},
				{Type: "text", Text: "signed", Signature: "synthetic-answer"},
				{Type: "text", Text: "after"},
			},
		},
		{
			name:  "explicit_empty_signature_before_body",
			parts: []string{`{"text":"","thoughtSignature":"synthetic-empty"}`, `{"text":"body"}`},
			want: []antigravity.ClaudeContentItem{
				{Type: "text", Signature: "synthetic-empty"},
				{Type: "text", Text: "body"},
			},
		},
		{
			name:  "thought_then_independent_signatures_and_body",
			parts: []string{`{"thought":true,"text":"plan","thoughtSignature":"synthetic-thought"}`, `{"thoughtSignature":"synthetic-first"}`, `{"text":"","thoughtSignature":"synthetic-second"}`, `{"text":"body"}`},
			want: []antigravity.ClaudeContentItem{
				{Type: "thinking", Thinking: "plan", Signature: "synthetic-thought"},
				{Type: "text", Signature: "synthetic-first"},
				{Type: "text", Signature: "synthetic-second"},
				{Type: "text", Text: "body"},
			},
		},
		{
			name:  "body_then_explicit_empty_signature_at_eof",
			parts: []string{`{"text":"body"}`, `{"text":"","thoughtSignature":"synthetic-trailing"}`},
			want: []antigravity.ClaudeContentItem{
				{Type: "text", Text: "body"},
				{Type: "text", Signature: "synthetic-trailing"},
			},
		},
		{
			name:  "signature_only",
			parts: []string{`{"thoughtSignature":"synthetic-first"}`, `{"text":"","thoughtSignature":"synthetic-second"}`},
			want: []antigravity.ClaudeContentItem{
				{Type: "text", Signature: "synthetic-first"},
				{Type: "text", Signature: "synthetic-second"},
			},
		},
	} {
		for _, modes := range [][2]bool{{false, false}, {false, true}, {true, false}, {true, true}} {
			t.Run(fmt.Sprintf("%s/stream=%t-to-%t", tc.name, modes[0], modes[1]), func(t *testing.T) {
				var sse strings.Builder
				for _, part := range tc.parts {
					sse.WriteString(`data: {"response":{"candidates":[{"content":{"role":"model","parts":[` + part + `]}}],"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":30,"candidatesTokenCount":20,"thoughtsTokenCount":5}}}` + "\n\n")
				}
				// Repeat cumulative counters to verify signatures do not add tokens.
				sse.WriteString(`data: {"response":{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":30,"candidatesTokenCount":20,"thoughtsTokenCount":5}}}` + "\n\n")
				upstream := &queuedHTTPUpstreamStub{
					onCall: func(req *http.Request, _ *queuedHTTPUpstreamStub) {
						require.Equal(t, http.MethodPost, req.Method)
						require.Equal(t, "/v1internal:streamGenerateContent", req.URL.Path)
						require.Equal(t, "sse", req.URL.Query().Get("alt"))
					},
				}
				for i := 0; i < 3; i++ {
					upstream.responses = append(upstream.responses, &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
						Body:       io.NopCloser(strings.NewReader(sse.String())),
					})
				}
				svc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream)
				account := newAntigravityCompatAccount(AccountTypeOAuth)
				messages := []antigravity.ClaudeMessage{{Role: "user", Content: json.RawMessage(`"start"`)}}
				var wantParts []antigravity.GeminiPart
				for _, block := range tc.want {
					part := antigravity.GeminiPart{Text: block.Text, ThoughtSignature: block.Signature}
					if block.Type == "thinking" {
						part.Text, part.Thought = block.Thinking, true
					}
					wantParts = append(wantParts, part)
				}
				for round, stream := range []bool{modes[0], modes[1], modes[0]} {
					body, err := json.Marshal(antigravity.ClaudeRequest{Model: "gemini-3.1-pro-high", Messages: messages, MaxTokens: 1024, Stream: stream})
					require.NoError(t, err)
					c, recorder := newAntigravityCompatContext(http.MethodPost, "/v1/messages", body)
					result, err := svc.Forward(context.Background(), c, account, body, false)
					require.NoError(t, err)
					require.NotNil(t, result)
					require.Equal(t, round+1, upstream.callCount)
					require.Equal(t, http.StatusOK, recorder.Code)
					require.Equal(t, stream, result.Stream)
					require.Equal(t, ClaudeUsage{InputTokens: 70, OutputTokens: 25, ThinkingTokens: 5, CacheReadInputTokens: 30}, result.Usage)
					if !stream || tc.name == "signature_only" {
						require.Nil(t, result.FirstTokenMs, "opaque signatures must not start output timing")
					} else {
						require.NotNil(t, result.FirstTokenMs)
					}
					var request antigravity.V1InternalRequest
					require.NoError(t, json.Unmarshal(upstream.requestBodies[round], &request))
					require.Equal(t, "gemini-3.1-pro-high", request.Model)
					require.Equal(t, "agent", request.RequestType)
					require.Equal(t, "project-3757", request.Project)
					modelMessages := 0
					for _, message := range request.Request.Contents {
						if message.Role == "model" {
							require.Equal(t, wantParts, message.Parts, "signatures must stay on the original parts in both replay rounds")
							modelMessages++
						}
					}
					require.Equal(t, round, modelMessages)
					content := signatureForwardContent(t, recorder.Body.Bytes(), stream)
					require.Equal(t, tc.want, content)
					encodedContent, err := json.Marshal(content)
					require.NoError(t, err)
					messages = append(messages,
						antigravity.ClaudeMessage{Role: "assistant", Content: encodedContent},
						antigravity.ClaudeMessage{Role: "user", Content: json.RawMessage(`"continue"`)},
					)
				}
			})
		}
	}
}

// Compatibility protocols keep their established signed-text mapping. The Opus
// alias deliberately targets Gemini to exercise the original-model codec gate.
func TestAntigravityCompatSignaturesRemainProtocolScoped(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const signature = "synthetic-compat-signature"
	for _, fixture := range []struct {
		name       string
		parts      string
		signedText bool
	}{
		{name: "signed_text", parts: `{"text":"answer","thoughtSignature":"` + signature + `"}`, signedText: true},
		{name: "surrounding_text", parts: `{"text":"an"},{"text":"sw","thoughtSignature":"` + signature + `"},{"text":"er"}`, signedText: true},
		{name: "explicit_empty_after_body", parts: `{"text":"answer"},{"text":"","thoughtSignature":"` + signature + `"}`},
	} {
		for _, modelCase := range []struct{ original, physical string }{
			{original: "claude-opus-5-5", physical: "gemini-3.1-pro-high"},
			{original: "claude-opus-5-5", physical: "claude-opus-5-5"},
			{original: "gemini-3.1-pro-high", physical: "gemini-3.1-pro-high"},
		} {
			model, physicalModel := modelCase.original, modelCase.physical
			for _, stream := range []bool{false, true} {
				for _, protocol := range []string{"responses", "chat"} {
					t.Run(fmt.Sprintf("%s/%s/%s-to-%s/stream=%t", fixture.name, protocol, model, physicalModel, stream), func(t *testing.T) {
						legacyCarrier := fixture.signedText || !stream
						upstream := &queuedHTTPUpstreamStub{}
						for i := 0; i < 2; i++ {
							upstream.responses = append(upstream.responses, &http.Response{
								StatusCode: http.StatusOK,
								Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
								Body:       io.NopCloser(strings.NewReader(`data: {"response":{"candidates":[{"content":{"parts":[` + fixture.parts + `]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":30,"candidatesTokenCount":20,"thoughtsTokenCount":5}}}` + "\n\n")),
							})
						}
						svc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream)
						account := newAntigravityCompatAccount(AccountTypeOAuth)
						account.Credentials["model_mapping"].(map[string]any)[model] = physicalModel
						request := map[string]any{"model": model, "stream": stream, "input": "start"}
						if protocol == "chat" {
							delete(request, "input")
							request["messages"] = []map[string]any{{"role": "user", "content": "start"}}
						}
						for round := 0; round < 2; round++ {
							body, err := json.Marshal(request)
							require.NoError(t, err)
							path := "/v1/responses"
							if protocol == "chat" {
								path = "/v1/chat/completions"
							}
							c, recorder := newAntigravityCompatContext(http.MethodPost, path, body)
							var result *ForwardResult
							if protocol == "responses" {
								result, err = svc.ForwardAsResponses(context.Background(), c, account, body, nil)
							} else {
								result, err = svc.ForwardAsChatCompletions(context.Background(), c, account, body, nil)
							}
							require.NoError(t, err)
							require.NotNil(t, result)
							require.Equal(t, model, result.Model)
							require.Equal(t, ClaudeUsage{InputTokens: 70, OutputTokens: 25, ThinkingTokens: 5, CacheReadInputTokens: 30}, result.Usage)
							require.Equal(t, round+1, upstream.callCount)
							require.NotContains(t, recorder.Body.String(), signature, "opaque signatures must not become visible text")
							require.NotContains(t, recorder.Body.String(), "agsig1:")
							var forwarded antigravity.V1InternalRequest
							require.NoError(t, json.Unmarshal(upstream.requestBodies[round], &forwarded))
							require.Equal(t, physicalModel, forwarded.Model)
							if round == 1 {
								var modelParts []antigravity.GeminiPart
								for _, content := range forwarded.Request.Contents {
									if content.Role == "model" {
										modelParts = append(modelParts, content.Parts...)
									}
								}
								var replayedText string
								signedParts := make([]antigravity.GeminiPart, 0)
								for _, part := range modelParts {
									if !part.Thought {
										replayedText += part.Text
									}
									if part.ThoughtSignature != "" {
										signedParts = append(signedParts, part)
									}
								}
								require.Equal(t, "answer", replayedText)
								want := make([]antigravity.GeminiPart, 0)
								// The shared Gemini request converter already omits empty
								// thinking; the native Claude path retains its signed block.
								if protocol == "responses" && model == "claude-opus-5-5" && physicalModel == model && legacyCarrier {
									want = append(want, antigravity.GeminiPart{Thought: true, ThoughtSignature: signature})
								}
								require.Equal(t, want, signedParts, "replay must retain the protocol's established signature policy")
							}
							if protocol == "chat" {
								text, reasoning := signatureCompatChatText(t, recorder.Body.Bytes(), stream)
								require.Equal(t, "answer", text)
								require.Empty(t, reasoning)
								request["messages"] = []map[string]any{{"role": "user", "content": "start"}, {"role": "assistant", "content": text}, {"role": "user", "content": "continue"}}
								continue
							}
							response := signatureCompatResponses(t, recorder.Body.Bytes(), stream)
							var text string
							reasoningCount := 0
							input := make([]any, 0, len(response.Output)+1)
							for _, item := range response.Output {
								input = append(input, item)
								if item.Type == "message" {
									for _, part := range item.Content {
										text += part.Text
									}
								}
								if item.Type == "reasoning" {
									reasoningCount++
									if model == "claude-opus-5-5" {
										require.True(t, strings.HasPrefix(item.EncryptedContent, "anthropic-thinking-v1:"))
										payload, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(item.EncryptedContent, "anthropic-thinking-v1:"))
										require.NoError(t, err)
										var signed apicompat.AnthropicContentBlock
										require.NoError(t, json.Unmarshal(payload, &signed))
										require.Equal(t, "thinking", signed.Type)
										require.Empty(t, signed.Thinking)
										require.Equal(t, signature, signed.Signature)
									} else {
										require.Empty(t, item.EncryptedContent)
									}
								}
							}
							wantReasoning := 0
							if legacyCarrier && (model == "claude-opus-5-5" || stream) {
								wantReasoning = 1
							}
							require.Equal(t, wantReasoning, reasoningCount)
							require.Equal(t, "answer", text)
							request["input"] = append(input, map[string]any{"role": "user", "content": "continue"})
							if model == "claude-opus-5-5" {
								inputJSON, err := json.Marshal(request["input"])
								require.NoError(t, err)
								decoded, err := convertAntigravityCompatResponsesToAnthropic(&apicompat.ResponsesRequest{Model: model, Input: inputJSON})
								require.NoError(t, err)
								signatures := 0
								for _, message := range decoded.Messages {
									if message.Role != "assistant" {
										continue
									}
									var blocks []apicompat.AnthropicContentBlock
									require.NoError(t, json.Unmarshal(message.Content, &blocks))
									for _, block := range blocks {
										if block.Type == "thinking" && block.Signature == signature {
											signatures++
										}
									}
								}
								wantSignatures := 0
								if legacyCarrier {
									wantSignatures = 1
								}
								require.Equal(t, wantSignatures, signatures, "the existing Opus envelope codec must round-trip before physical-model conversion")
							}
						}
					})
				}
			}
		}
	}
}

func signatureCompatResponses(t *testing.T, body []byte, stream bool) apicompat.ResponsesResponse {
	t.Helper()
	var response apicompat.ResponsesResponse
	if !stream {
		require.NoError(t, json.Unmarshal(body, &response))
		return response
	}
	for _, line := range strings.Split(string(body), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event struct {
			Type     string                      `json:"type"`
			Response apicompat.ResponsesResponse `json:"response"`
		}
		require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event))
		if event.Type == "response.completed" {
			return event.Response
		}
	}
	t.Fatalf("missing response.completed: %s", body)
	return response
}

func signatureCompatChatText(t *testing.T, body []byte, stream bool) (string, string) {
	t.Helper()
	var text, reasoning string
	if !stream {
		var response apicompat.ChatCompletionsResponse
		require.NoError(t, json.Unmarshal(body, &response))
		require.Len(t, response.Choices, 1)
		require.NoError(t, json.Unmarshal(response.Choices[0].Message.Content, &text))
		return text, response.Choices[0].Message.ReasoningContent
	}
	for _, line := range strings.Split(string(body), "\n") {
		if !strings.HasPrefix(line, "data: ") || strings.TrimPrefix(line, "data: ") == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					Reasoning string `json:"reasoning_content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &chunk))
		for _, choice := range chunk.Choices {
			text += choice.Delta.Content
			reasoning += choice.Delta.Reasoning
		}
	}
	return text, reasoning
}

func signatureForwardContent(t *testing.T, body []byte, stream bool) []antigravity.ClaudeContentItem {
	t.Helper()
	if !stream {
		var response antigravity.ClaudeResponse
		require.NoError(t, json.Unmarshal(body, &response))
		var rawResponse struct {
			Content []map[string]any `json:"content"`
		}
		require.NoError(t, json.Unmarshal(body, &rawResponse))
		for _, block := range rawResponse.Content {
			if block["type"] == "text" && block["signature"] != nil {
				require.Contains(t, block, "text", "signed empty text must be explicit in the public response")
			}
		}
		return response.Content
	}
	var blocks []antigravity.ClaudeContentItem
	for _, line := range strings.Split(string(body), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event struct {
			Type  string                        `json:"type"`
			Index int                           `json:"index"`
			Block antigravity.ClaudeContentItem `json:"content_block"`
			Delta struct {
				Text      string `json:"text"`
				Thinking  string `json:"thinking"`
				Signature string `json:"signature"`
			} `json:"delta"`
		}
		require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event))
		switch event.Type {
		case "content_block_start":
			require.Equal(t, len(blocks), event.Index)
			blocks = append(blocks, event.Block)
		case "content_block_delta":
			require.Less(t, event.Index, len(blocks))
			blocks[event.Index].Text += event.Delta.Text
			blocks[event.Index].Thinking += event.Delta.Thinking
			blocks[event.Index].Signature += event.Delta.Signature
		}
	}
	return blocks
}
