//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Both modes send their real final wire request to the same local upstream.
func antigravityProbeParityServices(t *testing.T, handler http.HandlerFunc) (*AntigravityGatewayService, *AntigravityIDEGatewayService) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	local, err := url.Parse(server.URL)
	require.NoError(t, err)
	upstream := &ideGatewayUpstream{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		req.URL.Scheme, req.URL.Host = local.Scheme, local.Host
		return server.Client().Do(req)
	}}
	return &AntigravityGatewayService{tokenProvider: &AntigravityTokenProvider{}, httpUpstream: upstream},
		NewAntigravityIDEGatewayService(&ideGatewayTokens{}, upstream, nil)
}

func TestAntigravityProbeParityRequests(t *testing.T) {
	for _, model := range []string{"gemini-4-hydrogen-low", "gemini-4-hydrogen-high", "claude-sonnet-5-5-high", "claude-opus-4-6-thinking", "gemini-3.1-flash-image"} {
		for _, tc := range []struct {
			name, prompt string
			opts         AccountTestOptions
		}{
			{name: "Empty"},
			{name: "Whitespace", prompt: " \t\n "},
			{name: "Original", prompt: "  hello café\n "},
			{name: "Literal", prompt: "(no content)"},
			{name: "ImageOnly", opts: AccountTestOptions{ImageDataURL: "data:image/png;base64,YQ=="}},
			{name: "TextOnly", opts: AccountTestOptions{TextFiles: accountTextTestOptions().TextFiles}},
			{name: "EmptyTextFile", opts: AccountTestOptions{TextFiles: []AccountTestTextFile{{Filename: "empty.txt", FileData: "data:text/plain;base64,"}}}},
			{name: "Mixed", prompt: accountTextTestPrompt, opts: accountTextTestOptions()},
			{name: "Sampling", prompt: "numbers", opts: AccountTestOptions{maxOutputTokens: 8192, requireCompleteResponse: true}},
			{name: "Budget", opts: AccountTestOptions{maxOutputTokens: 1234}},
		} {
			t.Run(model+"/"+tc.name, func(t *testing.T) {
				var wires [][]byte
				defaultService, ideService := antigravityProbeParityServices(t, func(w http.ResponseWriter, r *http.Request) {
					body, _ := io.ReadAll(r.Body)
					wires = append(wires, body)
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, `{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"OK"},{"inlineData":{"mimeType":"image/png","data":"aGVsbG8="}}]},"finishReason":"STOP"}]}}`)
				})
				account := ideGatewayAccount(1)
				account.Credentials["model_mapping"] = map[string]any{"probe-alias": model}
				_, err := defaultService.TestConnectionWithPrompt(t.Context(), account, "probe-alias", tc.prompt, tc.opts)
				require.NoError(t, err)
				_, err = ideService.TestConnectionWithPrompt(t.Context(), account, "probe-alias", tc.prompt, tc.opts)
				require.NoError(t, err)
				require.Len(t, wires, 2)
				for _, field := range []string{"contents", "systemInstruction", "generationConfig", "toolConfig"} {
					want, got := gjson.GetBytes(wires[0], "request."+field), gjson.GetBytes(wires[1], "request."+field)
					require.Equal(t, want.Exists(), got.Exists(), field)
					if want.Exists() {
						require.JSONEq(t, want.Raw, got.Raw, field)
					}
				}
				if strings.Contains(model, "image") {
					require.False(t, gjson.GetBytes(wires[1], "request.generationConfig.maxOutputTokens").Exists())
					require.Equal(t, "1:1", gjson.GetBytes(wires[1], "request.generationConfig.imageConfig.aspectRatio").String())
					require.False(t, gjson.GetBytes(wires[1], "request.generationConfig.imageConfig.imageSize").Exists())
				} else {
					require.EqualValues(t, accountTestOutputTokens(tc.opts, 256), gjson.GetBytes(wires[1], "request.generationConfig.maxOutputTokens").Int())
					require.False(t, gjson.GetBytes(wires[1], "request.generationConfig.thinkingConfig").Exists())
				}
			})
		}
	}
}

func TestAntigravityProbeParityResponses(t *testing.T) {
	for _, tc := range []struct {
		name, response, errorText, text string
		image                           bool
	}{
		{name: "Text", response: `{"candidates":[{"content":{"parts":[{"text":"OK"}]},"finishReason":"STOP"}]}`, text: "OK"},
		{name: "MissingTerminal", response: `{"candidates":[{"content":{"parts":[{"text":"OK"}]}}]}`, text: "OK"},
		{name: "MaxTokens", response: `{"candidates":[{"content":{"parts":[{"text":"OK"}]},"finishReason":"MAX_TOKENS"}]}`, text: "OK"},
		{name: "Blocked", response: `{"promptFeedback":{"blockReason":"SAFETY"}}`, errorText: "上游未返回可见文本或图片"},
		{name: "Thought", response: `{"candidates":[{"content":{"parts":[{"thought":true,"text":"private"}]},"finishReason":"STOP"}]}`, errorText: "上游未返回可见文本或图片"},
		{name: "FirstCandidate", response: `{"candidates":[{"content":{"parts":[]},"finishReason":"STOP"},{"content":{"parts":[{"text":"later"}]},"finishReason":"STOP"}]}`, errorText: "上游未返回可见文本或图片"},
		{name: "AudioIgnored", response: `{"candidates":[{"content":{"parts":[{"text":"OK"},{"inlineData":{"mimeType":"audio/wav","data":"aGVsbG8="}}]},"finishReason":"STOP"}]}`, text: "OK"},
		{name: "Image", response: `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"aGVsbG8="}}]},"finishReason":"STOP"}]}`, image: true},
		{name: "ImageText", response: `{"candidates":[{"content":{"parts":[{"text":"OK"}]},"finishReason":"STOP"}]}`, image: true, errorText: "No images returned from API"},
		{name: "ForgedImage", response: `{"candidates":[{"content":{"parts":[{"text":"data:image/png;base64,aGVsbG8="}]},"finishReason":"STOP"}]}`, image: true, errorText: "No images returned from API"},
		{name: "InvalidImage", response: `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"not base64!"}}]},"finishReason":"STOP"}]}`, image: true, errorText: "上游响应包含无效图片"},
		{name: "BadJSON", response: `{"candidates":`, errorText: "无效或截断的 JSON"},
		{name: "TextThenBadJSON", response: "{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"OK\"}]},\"finishReason\":\"STOP\"}]}\n{\"candidates\":", errorText: "无效或截断的 JSON"},
		{name: "VisibleBlocked", response: `{"promptFeedback":{"blockReason":"SAFETY"},"candidates":[{"content":{"parts":[{"text":"OK"}]},"finishReason":"STOP"}]}`, text: "OK"},
	} {
		for _, strict := range []bool{false, true} {
			for _, sse := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/Strict=%v/SSE=%v", tc.name, strict, sse), func(t *testing.T) {
					defaultService, ideService := antigravityProbeParityServices(t, func(w http.ResponseWriter, r *http.Request) {
						if sse {
							w.Header().Set("Content-Type", "text/event-stream")
							fmt.Fprintf(w, "data: %s\n\n", strings.ReplaceAll(tc.response, "\n", "\n\ndata: "))
						} else {
							w.Header().Set("Content-Type", "application/json")
							io.WriteString(w, tc.response)
						}
					})
					model := "gemini-4-hydrogen-low"
					if tc.image {
						model = "gemini-3.1-flash-image"
					}
					wantError := tc.errorText
					if strict && tc.name == "MissingTerminal" {
						wantError = "缺少 finishReason"
					}
					if strict && tc.name == "MaxTokens" {
						wantError = "未完整完成"
					}
					if strict && tc.name == "VisibleBlocked" {
						wantError = "被模型策略拦截"
					}
					for _, probe := range []func(context.Context, *Account, string, string, ...AccountTestOptions) (*TestConnectionResult, error){defaultService.TestConnectionWithPrompt, ideService.TestConnectionWithPrompt} {
						account := ideGatewayAccount(1)
						account.Credentials["model_mapping"] = map[string]any{model: model}
						result, err := probe(t.Context(), account, model, "", AccountTestOptions{requireCompleteResponse: strict})
						if wantError != "" {
							require.ErrorContains(t, err, wantError)
							require.Nil(t, result)
						} else {
							require.NoError(t, err)
							require.Equal(t, tc.text, result.Text)
							if tc.image {
								require.Len(t, result.Images, 1)
							}
						}
					}
				})
			}
		}
	}
}

func TestAntigravityProbeParityValidation(t *testing.T) {
	for _, options := range []AccountTestOptions{
		{ImageDataURL: "data:image/png;base64,not base64!"},
		{ImageDataURLs: []string{""}},
		{TextFiles: []AccountTestTextFile{{Filename: "unsafe.exe", FileData: "data:text/plain;base64,YQ=="}}},
		{GeminiImageSize: "8K"},
		{GeminiAspectRatio: "99:1"},
	} {
		t.Run(fmt.Sprintf("%+v", options), func(t *testing.T) {
			calls := 0
			defaultService, ideService := antigravityProbeParityServices(t, func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(500) })
			for _, probe := range []func(context.Context, *Account, string, string, ...AccountTestOptions) (*TestConnectionResult, error){defaultService.TestConnectionWithPrompt, ideService.TestConnectionWithPrompt} {
				account := ideGatewayAccount(1)
				account.Credentials["model_mapping"] = map[string]any{"probe": "gemini-4-hydrogen-low"}
				result, err := probe(t.Context(), account, "probe", "", options)
				require.Error(t, err)
				require.Nil(t, result)
			}
			require.Zero(t, calls)
		})
	}
}

func TestAntigravityProbeParityImageOptions(t *testing.T) {
	for _, options := range []AccountTestOptions{{GeminiAspectRatio: "16:9", GeminiImageSize: "2K"}, {GeminiAspectRatio: "1:8", GeminiImageSize: "1K"}} {
		t.Run(options.GeminiAspectRatio, func(t *testing.T) {
			var wires [][]byte
			defaultService, ideService := antigravityProbeParityServices(t, func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				wires = append(wires, body)
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"response":{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"aGVsbG8="}}]},"finishReason":"STOP"}]}}`)
			})
			for _, probe := range []func(context.Context, *Account, string, string, ...AccountTestOptions) (*TestConnectionResult, error){defaultService.TestConnectionWithPrompt, ideService.TestConnectionWithPrompt} {
				_, err := probe(t.Context(), ideGatewayAccount(1), "gemini-3.1-flash-image", "", options)
				require.NoError(t, err)
			}
			require.Len(t, wires, 2)
			require.JSONEq(t, gjson.GetBytes(wires[0], "request.generationConfig").Raw, gjson.GetBytes(wires[1], "request.generationConfig").Raw)
		})
	}
}

func TestAntigravityProbeParitySampling(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		t.Run(fmt.Sprintf("Terminal=%v", terminal), func(t *testing.T) {
			var wire []byte
			_, ideService := antigravityProbeParityServices(t, func(w http.ResponseWriter, r *http.Request) {
				wire, _ = io.ReadAll(r.Body)
				candidate := map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": "1,2,3"}}}}
				if terminal {
					candidate["finishReason"] = "STOP"
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"modelVersion": "actual-sample-model", "candidates": []any{candidate}, "usageMetadata": map[string]any{"promptTokenCount": 10, "candidatesTokenCount": 5, "totalTokenCount": 17}}})
			})
			settings, _ := discoverySettingsForTest(t, "gemini-4-hydrogen-low")
			account, err := hydrateAntigravityCatalogDefaults(t.Context(), settings, ideGatewayAccount(1))
			require.NoError(t, err)
			service := &AccountTestService{antigravityIDEGatewayService: ideService}
			observed := &intelligenceResponse{}
			service.sampleIntelligenceAccountText(t.Context(), account, "gemini-4-hydrogen-low", "numbers", observed)
			require.EqualValues(t, 8192, gjson.GetBytes(wire, "request.generationConfig.maxOutputTokens").Int())
			require.Equal(t, "actual-sample-model", observed.responseModel)
			require.EqualValues(t, 10, observed.usage.InputTokens)
			require.EqualValues(t, 5, observed.usage.OutputTokens)
			require.EqualValues(t, 17, observed.usage.TotalTokens)
			if terminal {
				require.True(t, observed.complete)
				require.Empty(t, observed.failure)
				require.Equal(t, "1,2,3", observed.text.String())
			} else {
				require.False(t, observed.complete)
				require.Equal(t, "missing_terminal", observed.failure)
				require.Empty(t, observed.text.String())
			}
		})
	}
}

func TestAntigravityProbeParityEventsAndPrivacy(t *testing.T) {
	for _, success := range []bool{false, true} {
		t.Run(fmt.Sprintf("Success=%v", success), func(t *testing.T) {
			_, ideService := antigravityProbeParityServices(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if !success {
					w.WriteHeader(http.StatusForbidden)
					io.WriteString(w, `{"error":{"code":403,"message":"private-document.txt private-attachment access-token"}}`)
					return
				}
				io.WriteString(w, `{"response":{"modelVersion":"actual-event-model","candidates":[{"content":{"parts":[{"text":"OK"}]},"finishReason":"STOP"}]}}`)
			})
			account := ideGatewayAccount(1)
			service := &AccountTestService{antigravityIDEGatewayService: ideService}
			c, recorder := newTestContext()
			err := service.TestAccountConnection(c, account.ID, "gemini-4-hydrogen-low", "", "", AccountTestOptions{accountSnapshot: account, TextFiles: []AccountTestTextFile{{Filename: "private-document.txt", FileData: "data:text/plain;base64,cHJpdmF0ZS1hdHRhY2htZW50"}}})
			body := recorder.Body.String()
			require.Contains(t, body, `"type":"test_start"`)
			require.NotContains(t, body, "private-document")
			require.NotContains(t, body, "private-attachment")
			require.NotContains(t, body, "access-token")
			if success {
				require.NoError(t, err)
				require.Contains(t, body, `"type":"content"`)
				require.Contains(t, body, `"type":"test_complete","success":true`)
				diagnostics, _ := c.Request.Context().Value(accountTestDiagnosticsKey{}).(*accountTestDiagnostics)
				require.NotNil(t, diagnostics)
				require.NotNil(t, diagnostics.current)
				require.Equal(t, http.StatusOK, diagnostics.current.status)
				require.Contains(t, body, `"upstream_response_model":"actual-event-model"`)
			} else {
				require.Error(t, err)
				require.Contains(t, body, `"type":"error"`)
				require.Contains(t, body, `"upstream_status_code":403`)
				require.NotContains(t, body, `"type":"test_complete"`)
			}
		})
	}
}

func TestAntigravityProbeParityDirectAttachmentErrors(t *testing.T) {
	const upstreamBody = `{"error":{"code":403,"message":"private-document.txt private-attachment access-token"}}`
	for _, model := range []string{"gemini-4-hydrogen-low", "claude-sonnet-5-5-high", "gemini-3.1-flash-image"} {
		for _, status := range []int{403, 429, 502, 503} {
			for _, imageAttachment := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/HTTP%d/ImageAttachment=%v", model, status, imageAttachment), func(t *testing.T) {
					calls := 0
					body := strings.Replace(upstreamBody, `"code":403`, fmt.Sprintf(`"code":%d`, status), 1)
					_, ideService := antigravityProbeParityServices(t, func(w http.ResponseWriter, r *http.Request) {
						calls++
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(status)
						io.WriteString(w, body)
					})
					ideService.sleep = func(context.Context, time.Duration) error { return nil }
					options := AccountTestOptions{TextFiles: []AccountTestTextFile{{Filename: "private-document.txt", FileData: "data:text/plain;base64,cHJpdmF0ZS1hdHRhY2htZW50"}}}
					if imageAttachment {
						options = AccountTestOptions{ImageDataURL: "data:image/png;base64,YQ=="}
					}
					result, err := ideService.TestConnectionWithPrompt(t.Context(), ideGatewayAccount(1), model, "", options)
					require.Error(t, err)
					require.Nil(t, result)
					var failure *UpstreamFailoverError
					require.ErrorAs(t, err, &failure)
					require.Equal(t, status, failure.StatusCode)
					require.Equal(t, body, string(failure.ResponseBody))
					var rpc *antigravityide.UpstreamError
					require.ErrorAs(t, err, &rpc)
					require.Equal(t, status, rpc.StatusCode)
					for _, summary := range []string{err.Error(), failure.Error()} {
						require.NotContains(t, summary, "private-document")
						require.NotContains(t, summary, "private-attachment")
						require.NotContains(t, summary, "access-token")
					}
					wantCalls := 1
					if !strings.Contains(model, "image") {
						if status == 429 {
							wantCalls = 6
						}
						if status == 502 || status == 503 {
							wantCalls = 3
						}
					}
					require.Equal(t, wantCalls, calls)
				})
			}
		}
	}
}

func TestAntigravityProbeParityErrorEvents(t *testing.T) {
	const content = "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"OK\"}]},\"finishReason\":\"STOP\"}]}}\n\n"
	for _, tc := range []struct{ name, errorFrame string }{
		{"Done", "event: error\ndata: [DONE]\n\n"},
		{"NoData", "event: error\n\n"},
		{"EmptyData", "event: error\ndata:\n\n"},
		{"TextData", "event: error\ndata: private-error\n\n"},
		{"JSONData", "event: error\ndata: {\"message\":\"private-error\"}\n\n"},
	} {
		for _, strict := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/Strict=%v", tc.name, strict), func(t *testing.T) {
				defaultService, ideService := antigravityProbeParityServices(t, func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, content+tc.errorFrame)
				})
				for _, probe := range []func(context.Context, *Account, string, string, ...AccountTestOptions) (*TestConnectionResult, error){defaultService.TestConnectionWithPrompt, ideService.TestConnectionWithPrompt} {
					account := ideGatewayAccount(1)
					account.Credentials["model_mapping"] = map[string]any{"probe": "gemini-4-hydrogen-low"}
					result, err := probe(t.Context(), account, "probe", "", AccountTestOptions{requireCompleteResponse: strict})
					require.Error(t, err)
					require.Nil(t, result)
					var responseErr *antigravityTestResponseError
					require.ErrorAs(t, err, &responseErr)
					require.Equal(t, "upstream_error", responseErr.code)
					require.NotContains(t, err.Error(), "private-error")
				}
			})
		}
	}
}

func TestAntigravityProbeParityRPCErrorEventRetry(t *testing.T) {
	calls := 0
	_, ideService := antigravityProbeParityServices(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "text/event-stream")
		if calls == 1 {
			io.WriteString(w, "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"stale\"}]}}]}}\n\nevent: error\ndata: {\"error\":{\"code\":401,\"message\":\"private-error\"}}\n\n")
			return
		}
		io.WriteString(w, "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"OK\"}]},\"finishReason\":\"STOP\"}]}}\n\n")
	})
	result, err := ideService.TestConnectionWithPrompt(t.Context(), ideGatewayAccount(1), "gemini-4-hydrogen-low", "", AccountTestOptions{requireCompleteResponse: true})
	require.NoError(t, err)
	require.Equal(t, "OK", result.Text)
	require.Equal(t, 2, calls)
	require.EqualValues(t, 1, ideService.provider.(*ideGatewayTokens).refresh.Load())
}

func TestAntigravityProbeParityImageMIMEs(t *testing.T) {
	for _, mime := range []string{"image/png", "image/avif", "image/heic", "image/svg+xml"} {
		for _, sse := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/SSE=%v", mime, sse), func(t *testing.T) {
				body := fmt.Sprintf(`{"response":{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":%q,"data":"YQ=="}}]},"finishReason":"STOP"}]}}`, mime)
				if mime != "image/png" {
					require.Zero(t, countGeminiImageOutputs([]byte(gjson.Get(body, "response").Raw)))
				}
				defaultService, ideService := antigravityProbeParityServices(t, func(w http.ResponseWriter, r *http.Request) {
					if sse {
						w.Header().Set("Content-Type", "text/event-stream")
						fmt.Fprintf(w, "data: %s\n\n", body)
					} else {
						w.Header().Set("Content-Type", "application/json")
						io.WriteString(w, body)
					}
				})
				for _, probe := range []func(context.Context, *Account, string, string, ...AccountTestOptions) (*TestConnectionResult, error){defaultService.TestConnectionWithPrompt, ideService.TestConnectionWithPrompt} {
					result, err := probe(t.Context(), ideGatewayAccount(1), "gemini-3.1-flash-image", "")
					require.NoError(t, err)
					require.Equal(t, []TestConnectionImage{{MimeType: mime, ImageURL: "data:" + mime + ";base64,YQ=="}}, result.Images)
				}
			})
		}
	}
}

func TestAntigravityProbeParityAudit(t *testing.T) {
	for _, usage := range []bool{false, true} {
		for _, retry := range []bool{false, true} {
			t.Run(fmt.Sprintf("Usage=%v/Retry=%v", usage, retry), func(t *testing.T) {
				calls := 0
				_, ideService := antigravityProbeParityServices(t, func(w http.ResponseWriter, r *http.Request) {
					calls++
					if retry && calls == 1 {
						w.Header().Set("Content-Type", "application/json")
						io.WriteString(w, `{"response":{"error":{"code":401},"modelVersion":"failed-attempt","usageMetadata":{"promptTokenCount":999,"candidatesTokenCount":999}}}`)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					response := map[string]any{"modelVersion": "actual-probe-model", "candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": "1,2,3"}}}, "finishReason": "STOP"}}}
					if usage {
						response["usageMetadata"] = map[string]any{"promptTokenCount": 10, "candidatesTokenCount": 5, "totalTokenCount": 17}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"response": response})
				})
				audit := &accountTestModelAudit{requested: "gemini-4-hydrogen-low"}
				ctx := context.WithValue(t.Context(), accountTestModelAuditKey{}, audit)
				_, err := ideService.TestConnectionWithPrompt(ctx, ideGatewayAccount(1), "gemini-4-hydrogen-low", "", AccountTestOptions{maxOutputTokens: 8192, requireCompleteResponse: true})
				require.NoError(t, err)
				require.Equal(t, "gemini-4-hydrogen-low", audit.sent)
				require.Equal(t, "actual-probe-model", audit.observer.Model())
				if usage {
					require.EqualValues(t, 10, audit.usage.InputTokens)
					require.EqualValues(t, 5, audit.usage.OutputTokens)
					require.EqualValues(t, 17, audit.usage.TotalTokens)
				} else {
					require.Zero(t, audit.usage)
				}
				if retry {
					require.Equal(t, 2, calls)
				} else {
					require.Equal(t, 1, calls)
				}
			})
		}
	}
}
