//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestAntigravityIDEGatewayToolHistoryAndImages(t *testing.T) {
	var wire []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wire, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"id\":\"call3\",\"name\":\"lookup\",\"args\":{\"n\":3}},\"thoughtSignature\":\"EsgKCsUKQUJDRA==\"}]},\"finishReason\":\"STOP\"}]}}\n\n")
	}))
	defer server.Close()
	for _, stream := range []bool{false, true} {
		c := ideGatewayContext(httptest.NewRecorder())
		body := fmt.Sprintf(`{"model":"gemini-4-hydrogen-low","stream":%v,"max_tokens":1024,"tools":[{"name":"lookup","input_schema":{"type":"object","properties":{"n":{"type":"integer"}}}}],"messages":[{"role":"user","content":[{"type":"text","text":"question"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"aGVsbG8="}}]},{"role":"assistant","content":[{"type":"tool_use","id":"call1","name":"lookup","input":{"n":1}},{"type":"tool_use","id":"call2","name":"lookup","input":{"n":2},"signature":"EsgKCsUKQUJDRA=="}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"call1","content":"one"},{"type":"tool_result","tool_use_id":"call2","content":"two"}]}]}`, stream)
		result, err := ideGatewayService(server).Forward(context.Background(), c, ideGatewayAccount(1), []byte(body), false)
		require.NoError(t, err)
		require.Equal(t, 1, result.ImageInputCount)
		require.Contains(t, string(wire), `"thoughtSignature":"EsgKCsUKQUJDRA=="`)
		require.Contains(t, string(wire), `"functionResponse"`)
		require.Contains(t, string(wire), `"inlineData"`)
		require.Equal(t, "lookup", gjson.GetBytes(wire, "request.tools.0.functionDeclarations.0.name").String())
	}
}

func TestAntigravityIDEGatewayDoneTerminal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hello\"}]}}]}}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	for _, native := range []bool{false, true} {
		for _, stream := range []bool{false, true} {
			w := httptest.NewRecorder()
			c := ideGatewayContext(w)
			s := ideGatewayService(server)
			var err error
			if native {
				_, err = s.ForwardGemini(context.Background(), c, ideGatewayAccount(1), "gemini-4-hydrogen-low", "generateContent", stream, []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`), false)
			} else {
				_, err = s.Forward(context.Background(), c, ideGatewayAccount(1), []byte(fmt.Sprintf(`{"model":"gemini-4-hydrogen-low","max_tokens":1024,"stream":%v,"messages":[{"role":"user","content":"hi"}]}`, stream)), false)
			}
			require.NoError(t, err, "native=%v stream=%v", native, stream)
			require.Contains(t, w.Body.String(), "hello")
		}
	}
}

type ideGatewayShortWriter struct{ headers http.Header }

func (w *ideGatewayShortWriter) Header() http.Header          { return w.headers }
func (*ideGatewayShortWriter) WriteHeader(int)                {}
func (*ideGatewayShortWriter) Write(data []byte) (int, error) { return len(data) / 2, nil }
func (*ideGatewayShortWriter) Flush()                         {}

func TestAntigravityIDEGatewayShortWriteStopsReplay(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); ideGatewayWriteSSE(w) }))
	defer server.Close()
	c := ideGatewayContext(&ideGatewayShortWriter{headers: make(http.Header)})
	result, err := ideGatewayService(server).Forward(context.Background(), c, ideGatewayAccount(1), []byte(`{"model":"gemini-4-hydrogen-low","max_tokens":1024,"stream":true,"messages":[{"role":"user","content":"hi"}]}`), false)
	require.ErrorIs(t, err, io.ErrShortWrite)
	require.True(t, result.ClientDisconnect)
	var failure *UpstreamFailoverError
	require.False(t, errors.As(err, &failure))
	require.EqualValues(t, 1, calls.Load())
}

func TestAntigravityIDEGatewayResponseLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ideGatewayWriteSSE(w) }))
	defer server.Close()
	s := ideGatewayService(server)
	s.settingService = &SettingService{cfg: &config.Config{Gateway: config.GatewayConfig{UpstreamResponseReadMaxBytes: 32}}}
	c := ideGatewayContext(httptest.NewRecorder())
	_, err := s.Forward(context.Background(), c, ideGatewayAccount(1), []byte(`{"model":"gemini-4-hydrogen-low","max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`), false)
	var failure *UpstreamFailoverError
	require.ErrorAs(t, err, &failure)
	require.ErrorIs(t, err, ErrUpstreamResponseBodyTooLarge)
}

func TestAntigravityIDEGatewayRetryCancellation(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(429)
		io.WriteString(w, `{"error":{"code":429}}`)
	}))
	defer server.Close()
	s := ideGatewayService(server)
	s.sleep = antigravityIDESleep
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(20*time.Millisecond, cancel)
	c := ideGatewayContext(httptest.NewRecorder())
	_, err := s.Forward(ctx, c, ideGatewayAccount(1), []byte(`{"model":"gemini-4-hydrogen-low","max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`), false)
	require.ErrorIs(t, err, context.Canceled)
	require.EqualValues(t, 1, calls.Load())
}

func TestAntigravityIDEGatewayExplicitMappingAndAlias(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		require.Equal(t, "gemini-3.8-flash-high", gjson.GetBytes(body, "model").String())
		ideGatewayWriteSSE(w)
	}))
	defer server.Close()
	account := ideGatewayAccount(1)
	account.Credentials["model_mapping"] = map[string]any{"my-model": "gemini-3.8-flash"}
	w := httptest.NewRecorder()
	c := ideGatewayContext(w)
	result, err := ideGatewayService(server).Forward(context.Background(), c, account, []byte(`{"model":"my-model","max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`), false)
	require.NoError(t, err)
	require.Equal(t, "my-model", result.Model)
	require.Equal(t, "gemini-3.8-flash-high", result.UpstreamModel)
	require.Equal(t, "my-model", gjson.GetBytes(w.Body.Bytes(), "model").String())
}

func TestAntigravityIDEGatewayEmbeddedRPCError(t *testing.T) {
	for _, status := range []int{401, 403, 429, 503} {
		var attempts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempt := attempts.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			if status == 401 && attempt > 1 {
				fmt.Fprintf(w, "data: %s\n\n", ideGatewayFrame2)
				return
			}
			fmt.Fprintf(w, "data: {\"error\":{\"code\":%d}}\n\n", status)
		}))
		c := ideGatewayContext(httptest.NewRecorder())
		_, err := ideGatewayService(server).Forward(context.Background(), c, ideGatewayAccount(1), []byte(`{"model":"gemini-4-hydrogen-low","max_tokens":1024,"stream":true,"messages":[{"role":"user","content":"hi"}]}`), false)
		server.Close()
		if status == 401 {
			require.NoError(t, err)
			require.EqualValues(t, 2, attempts.Load())
		} else {
			var failure *UpstreamFailoverError
			require.ErrorAs(t, err, &failure)
			require.Equal(t, status, failure.StatusCode)
			require.False(t, c.Writer.Written())
		}
	}
}

func TestAntigravityIDEGatewayGroundingDoesNotInventBillableCalls(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]},"groundingMetadata":{"webSearchQueries":["query one","query two"]},"finishReason":"STOP"}]}}`)
	}))
	defer server.Close()
	for _, stream := range []bool{false, true} {
		c := ideGatewayContext(httptest.NewRecorder())
		result, err := ideGatewayService(server).Forward(context.Background(), c, ideGatewayAccount(1), []byte(fmt.Sprintf(`{"model":"gemini-4-hydrogen-low","stream":%v,"max_tokens":1024,"messages":[{"role":"user","content":"hello"}]}`, stream)), false)
		require.NoError(t, err)
		require.Zero(t, result.SearchCount)
	}
}

func TestAntigravityIDEGatewayNativeCapabilityBoundary(t *testing.T) {
	var calls atomic.Int32
	s := NewAntigravityIDEGatewayService(&ideGatewayTokens{}, &ideGatewayUpstream{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("unexpected upstream call")
	}}, nil)
	for _, request := range []struct{ model, body string }{
		{"gemini-3.1-flash-image", `{"contents":[{"role":"user","parts":[{"text":"draw"}]}]}`},
		{"gemini-4-hydrogen-low", `{"contents":[{"role":"user","parts":[{"text":"search"}]}],"tools":[{"googleSearch":{}}]}`},
	} {
		w := httptest.NewRecorder()
		c := ideGatewayContext(w)
		_, err := s.ForwardGemini(context.Background(), c, ideGatewayAccount(1), request.model, "generateContent", false, []byte(request.body), false)
		require.Error(t, err)
		require.Equal(t, 400, w.Code)
	}
	require.Zero(t, calls.Load())
}

func TestAntigravityIDEGatewayDefaultProbeModel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		require.Equal(t, "claude-sonnet-5-5-high", gjson.GetBytes(body, "model").String())
		ideGatewayWriteSSE(w)
	}))
	defer server.Close()
	result, err := ideGatewayService(server).TestConnectionWithPrompt(context.Background(), ideGatewayAccount(1), "", "hello")
	require.NoError(t, err)
	require.Contains(t, result.Text, "hello")
}

func TestAntigravityIDEGatewayImageProbe(t *testing.T) {
	const model = "gemini-3.1-flash-image"
	const documentSuffix = "\n\n--- 说明.md ---\n" + accountTextTestDocument
	for _, tc := range []struct {
		name, requested, mapped, prompt, wantText string
		opts                                      AccountTestOptions
		wantImages                                int
	}{
		{name: "Empty", wantText: defaultGeminiImageTestPrompt},
		{name: "Whitespace", prompt: " \t\n ", wantText: defaultGeminiImageTestPrompt},
		{name: "ImageOnly", opts: AccountTestOptions{ImageDataURL: "data:image/png;base64,YQ=="}, wantText: defaultGeminiImageTestPrompt, wantImages: 1},
		{name: "WhitespaceAndImages", prompt: " \t\n ", opts: AccountTestOptions{ImageDataURLs: []string{"data:image/png;base64,YQ==", "data:image/jpeg;base64,Yg=="}}, wantText: defaultGeminiImageTestPrompt, wantImages: 2},
		{name: "TextOnly", opts: AccountTestOptions{TextFiles: accountTextTestOptions().TextFiles}, wantText: defaultGeminiImageTestPrompt + documentSuffix},
		{name: "AttachmentsOnly", opts: accountTextTestOptions(), wantText: defaultGeminiImageTestPrompt + documentSuffix, wantImages: 1},
		{name: "Custom", prompt: "  draw a cat\n ", wantText: "  draw a cat\n "},
		{name: "CustomAndAttachments", prompt: accountTextTestPrompt, opts: accountTextTestOptions(), wantText: accountTextTestPrompt + documentSuffix, wantImages: 1},
		{name: "MappedImage", requested: "image-alias", mapped: model, wantText: defaultGeminiImageTestPrompt},
		{name: "MappedTextName", requested: "gemini-4-hydrogen-low", mapped: model, opts: accountTextTestOptions(), wantText: defaultGeminiImageTestPrompt + documentSuffix, wantImages: 1},
		{name: "ImageOptions", opts: AccountTestOptions{GeminiImageSize: "2K", GeminiAspectRatio: "16:9"}, wantText: defaultGeminiImageTestPrompt},
		{name: "MappedImageOptions", requested: "image-alias", mapped: model, opts: AccountTestOptions{GeminiImageSize: "1K", GeminiAspectRatio: "1:8"}, wantText: defaultGeminiImageTestPrompt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var wire []byte
			var path string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				wire, _ = io.ReadAll(r.Body)
				path = r.URL.Path
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"response":{"candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":"aGVsbG8="}}]},"finishReason":"STOP"}]}}`)
			}))
			defer server.Close()
			account := ideGatewayAccount(1)
			requested := tc.requested
			if requested == "" {
				requested = model
			}
			if tc.mapped != "" {
				account.Credentials["model_mapping"] = map[string]any{requested: tc.mapped}
			}
			result, err := ideGatewayService(server).TestConnectionWithPrompt(context.Background(), account, requested, tc.prompt, tc.opts)
			require.NoError(t, err)
			require.Equal(t, model, result.MappedModel)
			require.Equal(t, []TestConnectionImage{{MimeType: "image/png", ImageURL: "data:image/png;base64,aGVsbG8="}}, result.Images)
			require.True(t, strings.HasSuffix(path, ":generateContent"), path)
			require.Equal(t, "image_gen", gjson.GetBytes(wire, "requestType").String())
			require.Equal(t, model, gjson.GetBytes(wire, "model").String())
			require.JSONEq(t, `["TEXT","IMAGE"]`, gjson.GetBytes(wire, "request.generationConfig.responseModalities").Raw)
			require.False(t, gjson.GetBytes(wire, "request.generationConfig.maxOutputTokens").Exists())
			if !tc.opts.hasGeminiImageOptions() {
				require.Equal(t, "1:1", gjson.GetBytes(wire, "request.generationConfig.imageConfig.aspectRatio").String())
				require.False(t, gjson.GetBytes(wire, "request.generationConfig.imageConfig.imageSize").Exists())
			}
			contents := gjson.GetBytes(wire, "request.contents").Array()
			require.Len(t, contents, 1)
			require.Equal(t, "user", contents[0].Get("role").String())
			parts := contents[0].Get("parts").Array()
			require.Len(t, parts, 1+tc.wantImages)
			require.Equal(t, tc.wantText, parts[0].Get("text").String())
			if tc.wantImages > 0 {
				require.Equal(t, "image/png", parts[1].Get("inlineData.mimeType").String())
				require.Equal(t, "YQ==", parts[1].Get("inlineData.data").String())
			}
			if tc.wantImages > 1 {
				require.Equal(t, "image/jpeg", parts[2].Get("inlineData.mimeType").String())
				require.Equal(t, "Yg==", parts[2].Get("inlineData.data").String())
			}
			if tc.opts.hasGeminiImageOptions() {
				require.Equal(t, tc.opts.GeminiImageSize, gjson.GetBytes(wire, "request.generationConfig.imageConfig.imageSize").String())
				require.Equal(t, tc.opts.GeminiAspectRatio, gjson.GetBytes(wire, "request.generationConfig.imageConfig.aspectRatio").String())
			}
		})
	}
}

func TestAntigravityIDEGatewayImageProbeRequiresImages(t *testing.T) {
	for _, tc := range []struct{ name, parts string }{
		{"Image", `[{"inlineData":{"mimeType":"image/png","data":"aGVsbG8="}}]`},
		{"TextOnly", `[{"text":"OK"}]`},
		{"StopOnly", `[]`},
		{"EmptyImage", `[{"inlineData":{"mimeType":"image/png","data":""}}]`},
		{"ForgedDataURL", `[{"text":"![image](data:image/png;base64,aGVsbG8=)"}]`},
	} {
		for _, sse := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/SSE=%v", tc.name, sse), func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body := fmt.Sprintf(`{"response":{"candidates":[{"content":{"role":"model","parts":%s},"finishReason":"STOP"}]}}`, tc.parts)
					if sse {
						w.Header().Set("Content-Type", "text/event-stream")
						fmt.Fprintf(w, "data: %s\n\n", body)
					} else {
						w.Header().Set("Content-Type", "application/json")
						io.WriteString(w, body)
					}
				}))
				defer server.Close()
				result, err := ideGatewayService(server).TestConnectionWithPrompt(context.Background(), ideGatewayAccount(1), "gemini-3.1-flash-image", "")
				if tc.name == "Image" {
					require.NoError(t, err)
					require.Len(t, result.Images, 1)
				} else if tc.name == "EmptyImage" {
					require.ErrorIs(t, err, antigravityide.ErrInvalidUpstreamResponse)
					require.Nil(t, result)
				} else {
					require.ErrorContains(t, err, "No images returned from API")
					require.Nil(t, result)
				}
			})
		}
	}
}

func TestAntigravityIDEGatewayImageProbeRequiresObservedAndParsedImages(t *testing.T) {
	for _, tc := range []struct {
		name        string
		forwarded   *ForwardResult
		images      []TestConnectionImage
		wantSuccess bool
	}{
		{name: "ObservedAndParsed", forwarded: &ForwardResult{ImageCount: 1}, images: []TestConnectionImage{{ImageURL: "data:image/png;base64,aGVsbG8="}}, wantSuccess: true},
		{name: "Unobserved", forwarded: &ForwardResult{}, images: []TestConnectionImage{{ImageURL: "data:image/png;base64,aGVsbG8="}}},
		{name: "Unparsed", forwarded: &ForwardResult{ImageCount: 1}},
		{name: "MissingForwardResult", images: []TestConnectionImage{{ImageURL: "data:image/png;base64,aGVsbG8="}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := &TestConnectionResult{Text: "OK", Images: tc.images}
			result, err := validateAntigravityIDEProbeResult(input, tc.forwarded, true)
			if tc.wantSuccess {
				require.NoError(t, err)
				require.Same(t, input, result)
			} else {
				require.ErrorContains(t, err, "No images returned from API")
				require.Nil(t, result)
			}
		})
	}
}

func TestAntigravityIDEGatewayTextProbeRequiresVisibleContent(t *testing.T) {
	for _, models := range []struct{ requested, mapped string }{
		{"gemini-4-hydrogen-low", "gemini-4-hydrogen-low"},
		{"claude-sonnet-5-5-high", "claude-sonnet-5-5-high"},
		{"gemini-3.1-flash-image", "gemini-4-hydrogen-low"},
		{"image-alias", "claude-sonnet-5-5-high"},
	} {
		for _, tc := range []struct {
			name, parts string
			wantSuccess bool
		}{
			{name: "Text", parts: `[{"text":"OK"}]`, wantSuccess: true},
			{name: "Image", parts: `[{"inlineData":{"mimeType":"image/png","data":"aGVsbG8="}}]`, wantSuccess: true},
			{name: "Whitespace", parts: `[{"text":" \t\n "}]`},
			{name: "StopOnly", parts: `[]`},
			{name: "ThoughtOnly", parts: `[{"thought":true,"text":"private reasoning"}]`},
		} {
			t.Run(models.requested+"/"+tc.name, func(t *testing.T) {
				var wire []byte
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					wire, _ = io.ReadAll(r.Body)
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"response":{"candidates":[{"content":{"role":"model","parts":%s},"finishReason":"STOP"}]}}`, tc.parts)
				}))
				defer server.Close()
				account := ideGatewayAccount(1)
				if models.requested != models.mapped {
					account.Credentials["model_mapping"] = map[string]any{models.requested: models.mapped}
				}
				result, err := ideGatewayService(server).TestConnectionWithPrompt(context.Background(), account, models.requested, "")
				require.Equal(t, defaultGeminiTextTestPrompt, gjson.GetBytes(wire, "request.contents.0.parts.0.text").String())
				if tc.wantSuccess {
					require.NoError(t, err)
					require.Equal(t, models.mapped, result.MappedModel)
					if tc.name == "Text" {
						require.Equal(t, "OK", result.Text)
					} else {
						require.Len(t, result.Images, 1)
					}
				} else {
					require.ErrorContains(t, err, "上游未返回可见文本或图片")
					require.Nil(t, result)
				}
			})
		}
	}
}

func TestAntigravityIDEGatewayGeminiProbeInlineDataCandidates(t *testing.T) {
	const imageParts = `[{"inlineData":{"mimeType":"image/png","data":"aGVsbG8="}}]`
	const audioParts = `[{"inlineData":{"mimeType":"audio/wav","data":"aGVsbG8="}}]`
	for _, tc := range []struct {
		name, firstParts, laterParts, wantText string
		wantImages                             int
		wantSuccess                            bool
		wantCause                              error
	}{
		{name: "FirstAudio", firstParts: audioParts, laterParts: `[]`},
		{name: "LaterAudio", firstParts: `[]`, laterParts: audioParts},
		{name: "LaterDocument", firstParts: `[]`, laterParts: `[{"inlineData":{"mimeType":"application/pdf","data":"aGVsbG8="}}]`},
		{name: "LaterImage", firstParts: `[]`, laterParts: imageParts},
		{name: "TextAndLaterAudio", firstParts: `[{"text":"OK"}]`, laterParts: audioParts, wantText: "OK", wantSuccess: true},
		{name: "LaterTextAndAudio", firstParts: `[]`, laterParts: `[{"text":"OK"},{"inlineData":{"mimeType":"audio/wav","data":"aGVsbG8="}}]`},
		{name: "LaterImageAndAudio", firstParts: `[]`, laterParts: `[{"inlineData":{"mimeType":"image/png","data":"aGVsbG8="}},{"inlineData":{"mimeType":"audio/wav","data":"aGVsbG8="}}]`},
	} {
		for _, sse := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/SSE=%v", tc.name, sse), func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body := fmt.Sprintf(`{"response":{"candidates":[{"index":0,"content":{"role":"model","parts":%s},"finishReason":"STOP"},{"index":1,"content":{"role":"model","parts":%s},"finishReason":"STOP"}]}}`, tc.firstParts, tc.laterParts)
					if sse {
						w.Header().Set("Content-Type", "text/event-stream")
						fmt.Fprintf(w, "data: %s\n\n", body)
					} else {
						w.Header().Set("Content-Type", "application/json")
						io.WriteString(w, body)
					}
				}))
				defer server.Close()
				result, err := ideGatewayService(server).TestConnectionWithPrompt(context.Background(), ideGatewayAccount(1), "gemini-4-hydrogen-low", "")
				if tc.wantSuccess {
					require.NoError(t, err)
					require.Equal(t, tc.wantText, result.Text)
					require.Len(t, result.Images, tc.wantImages)
					if tc.wantImages > 0 {
						require.Equal(t, []TestConnectionImage{{MimeType: "image/png", ImageURL: "data:image/png;base64,aGVsbG8="}}, result.Images)
					}
				} else {
					if tc.wantCause != nil {
						require.ErrorIs(t, err, tc.wantCause)
					} else {
						require.ErrorContains(t, err, "上游未返回可见文本或图片")
					}
					require.Nil(t, result)
				}
			})
		}
	}
}

func TestAntigravityIDEGatewayProbePreservesUpstreamErrors(t *testing.T) {
	for _, model := range []string{"gemini-3.1-flash-image", "gemini-4-hydrogen-low", "claude-sonnet-5-5-high"} {
		for _, tc := range []struct {
			name, body         string
			status, wantStatus int
			wantCause          error
		}{
			{name: "HTTP", status: http.StatusForbidden, body: `{"error":{"code":403,"message":"permission denied"}}`, wantStatus: http.StatusForbidden},
			{name: "RPC", body: `{"error":{"code":403,"message":"permission denied"}}`, wantStatus: http.StatusForbidden},
			{name: "Decode", body: `{"response":`, wantStatus: http.StatusBadGateway, wantCause: antigravityide.ErrInvalidUpstreamResponse},
			{name: "MissingTerminal", body: `{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"partial"}]}}]}}`, wantStatus: http.StatusBadGateway},
		} {
			t.Run(model+"/"+tc.name, func(t *testing.T) {
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					w.Header().Set("Content-Type", "application/json")
					if tc.status != 0 {
						w.WriteHeader(tc.status)
					}
					io.WriteString(w, tc.body)
				}))
				defer server.Close()
				result, err := ideGatewayService(server).TestConnectionWithPrompt(context.Background(), ideGatewayAccount(1), model, "", AccountTestOptions{requireCompleteResponse: tc.name == "MissingTerminal"})
				if tc.name == "MissingTerminal" {
					require.ErrorContains(t, err, "缺少 finishReason")
				}
				var failure *UpstreamFailoverError
				require.ErrorAs(t, err, &failure)
				require.Equal(t, tc.wantStatus, failure.StatusCode)
				if tc.wantCause != nil {
					require.ErrorIs(t, err, tc.wantCause)
				}
				require.Nil(t, result)
				require.NotContains(t, err.Error(), "No images returned from API")
				require.NotContains(t, err.Error(), "上游未返回可见文本或图片")
				require.EqualValues(t, 1, calls.Load())
			})
		}
	}
}

func TestAccountTestServiceAntigravityIDEProbeEvents(t *testing.T) {
	for _, tc := range []struct {
		name, model, parts, wantError string
	}{
		{name: "Image", model: "gemini-3.1-flash-image", parts: `[{"inlineData":{"mimeType":"image/png","data":"aGVsbG8="}}]`},
		{name: "TextOnlyImage", model: "gemini-3.1-flash-image", parts: `[{"text":"OK"}]`, wantError: "No images returned from API"},
		{name: "EmptyImage", model: "gemini-3.1-flash-image", parts: `[]`, wantError: "No images returned from API"},
		{name: "EmptyGemini", model: "gemini-4-hydrogen-low", parts: `[]`, wantError: "上游未返回可见文本或图片"},
		{name: "EmptyClaude", model: "claude-sonnet-5-5-high", parts: `[]`, wantError: "上游未返回可见文本或图片"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"response":{"candidates":[{"content":{"role":"model","parts":%s},"finishReason":"STOP"}]}}`, tc.parts)
			}))
			defer server.Close()
			account := ideGatewayAccount(1)
			s := &AccountTestService{
				accountRepo:                  &mockAccountRepoForGemini{accountsByID: map[int64]*Account{account.ID: account}},
				antigravityIDEGatewayService: ideGatewayService(server),
			}
			c, recorder := newTestContext()
			err := s.TestAccountConnection(c, account.ID, tc.model, "", "")
			require.Contains(t, recorder.Body.String(), `"type":"test_start"`)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				require.Contains(t, recorder.Body.String(), `"type":"error"`)
				require.Contains(t, recorder.Body.String(), tc.wantError)
				require.NotContains(t, recorder.Body.String(), `"type":"test_complete"`)
				require.NotContains(t, recorder.Body.String(), `"type":"content"`)
				require.NotContains(t, recorder.Body.String(), `"type":"image"`)
			} else {
				require.NoError(t, err)
				require.Contains(t, recorder.Body.String(), `"type":"image"`)
				require.Contains(t, recorder.Body.String(), `"type":"test_complete","success":true`)
				require.NotContains(t, recorder.Body.String(), `"type":"error"`)
			}
		})
	}
}

func TestAntigravityIDEGatewayImageAndSearchAction(t *testing.T) {
	for _, intent := range []string{"image_gen", "web_search"} {
		t.Run(intent, func(t *testing.T) {
			var path string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path = r.URL.Path
				w.Header().Set("Content-Type", "application/json")
				if intent == "image_gen" {
					io.WriteString(w, `{"response":{"candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":"aGVsbG8="}}]},"finishReason":"STOP"}]}}`)
				} else {
					io.WriteString(w, ideGatewayFrame2)
				}
			}))
			defer server.Close()
			model := "gemini-4-hydrogen-low"
			if intent == "image_gen" {
				model = "gemini-3.1-flash-image"
			}
			c := ideGatewayContext(httptest.NewRecorder())
			body := fmt.Sprintf(`{"model":%q,"request_type":%q,"messages":[{"role":"user","content":"hi"}]}`, model, intent)
			result, err := ideGatewayService(server).Forward(context.Background(), c, ideGatewayAccount(1), []byte(body), false)
			require.NoError(t, err)
			require.True(t, strings.HasSuffix(path, ":generateContent"), path)
			require.Zero(t, result.SearchCount)
			if intent == "image_gen" {
				require.Equal(t, 1, result.ImageCount)
				require.True(t, result.ImageEndpoint)
			}
		})
	}
}
