package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type accountTestImageModeUpstream struct {
	responses []*http.Response
	requests  []*http.Request
	bodies    [][]byte
	onRequest func(*http.Request)
}

func (u *accountTestImageModeUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
		_ = req.Body.Close()
		req.Body = io.NopCloser(bytes.NewReader(body))
	}
	u.requests = append(u.requests, req)
	u.bodies = append(u.bodies, body)
	if u.onRequest != nil {
		u.onRequest(req)
	}
	if len(u.responses) == 0 {
		return nil, nil
	}
	response := u.responses[0]
	u.responses = u.responses[1:]
	return response, nil
}

func (u *accountTestImageModeUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

type accountTestImageModeWSInvalidator struct {
	accountIDs []int64
}

func (w *accountTestImageModeWSInvalidator) InvalidateAgentIdentityWSConnections(accountID int64) {
	w.accountIDs = append(w.accountIDs, accountID)
}

type accountTestSynchronizedResponseWriter struct {
	gin.ResponseWriter
	active atomic.Int32
	raced  atomic.Bool
}

func (w *accountTestSynchronizedResponseWriter) enter() func() {
	if w.active.Add(1) > 1 {
		w.raced.Store(true)
	}
	time.Sleep(100 * time.Microsecond)
	return func() { w.active.Add(-1) }
}

func (w *accountTestSynchronizedResponseWriter) Write(data []byte) (int, error) {
	leave := w.enter()
	defer leave()
	return w.ResponseWriter.Write(data)
}

func (w *accountTestSynchronizedResponseWriter) Flush() {
	leave := w.enter()
	defer leave()
	w.ResponseWriter.Flush()
}

type accountTestImageModeSettingRepo struct {
	values map[string]string
}

func (r *accountTestImageModeSettingRepo) Get(_ context.Context, key string) (*Setting, error) {
	value, ok := r.values[key]
	if !ok {
		return nil, ErrSettingNotFound
	}
	return &Setting{Key: key, Value: value}, nil
}

func (r *accountTestImageModeSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	value, ok := r.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return value, nil
}

func (r *accountTestImageModeSettingRepo) Set(_ context.Context, key, value string) error {
	if r.values == nil {
		r.values = make(map[string]string)
	}
	r.values[key] = value
	return nil
}

func (r *accountTestImageModeSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	values := make(map[string]string)
	for _, key := range keys {
		if value, ok := r.values[key]; ok {
			values[key] = value
		}
	}
	return values, nil
}

func (r *accountTestImageModeSettingRepo) SetMultiple(_ context.Context, values map[string]string) error {
	for key, value := range values {
		if err := r.Set(context.Background(), key, value); err != nil {
			return err
		}
	}
	return nil
}

func (r *accountTestImageModeSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	values := make(map[string]string, len(r.values))
	for key, value := range r.values {
		values[key] = value
	}
	return values, nil
}

func (r *accountTestImageModeSettingRepo) Delete(_ context.Context, key string) error {
	delete(r.values, key)
	return nil
}

func TestAccountTestGeminiCompatibleImageUpstream(t *testing.T) {
	models := []string{
		"gemini-2.5-flash-image", "gemini-2.5-flash-image-preview",
		"gemini-3-pro-image", "gemini-3-pro-image-preview",
		"gemini-3.1-flash-image", "gemini-3.1-flash-image-preview", "gemini-3.1-flash-image-vip",
	}
	reference := testFireFlyPNGBytes(t)
	imageURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(reference)
	for _, model := range models {
		for _, mode := range []string{"", AccountTestModeImage, AccountTestModeImageResponses} {
			for _, route := range []string{"images_generations", "images_edits", "responses"} {
				for _, mapped := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/%s/%s/mapped=%t", model, mode, route, mapped), func(t *testing.T) {
						type capturedRequest struct {
							path, model, toolModel, image string
							file                          []byte
							err                           error
						}
						captured := make(chan capturedRequest, 1)
						server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
							got := capturedRequest{path: r.URL.Path}
							if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
								got.err = r.ParseMultipartForm(10 << 20)
								if got.err == nil {
									defer r.MultipartForm.RemoveAll()
									got.model = r.FormValue("model")
									files := r.MultipartForm.File["image[]"]
									if len(files) == 0 {
										files = r.MultipartForm.File["image"]
									}
									if len(files) != 1 {
										got.err = fmt.Errorf("expected one reference image, got %d", len(files))
									} else if f, err := files[0].Open(); err != nil {
										got.err = err
									} else {
										got.file, got.err = io.ReadAll(f)
										_ = f.Close()
									}
								}
							} else {
								body, err := io.ReadAll(r.Body)
								got.err = err
								got.model = gjson.GetBytes(body, "model").String()
								got.toolModel = gjson.GetBytes(body, "tools.0.model").String()
								got.image = gjson.GetBytes(body, "image").String()
								if route == "responses" {
									got.image = gjson.GetBytes(body, "input.0.content.1.image_url").String()
								}
							}
							captured <- got
							if route == "responses" {
								w.Header().Set("Content-Type", "text/event-stream")
								item := map[string]any{"id": "ig_gemini", "type": "image_generation_call", "status": "completed", "result": base64.StdEncoding.EncodeToString(reference)}
								done, _ := json.Marshal(map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item})
								completed, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp_gemini", "model": model, "status": "completed", "output": []any{item}}})
								_, _ = fmt.Fprintf(w, "event: response.output_item.done\ndata: %s\n\nevent: response.completed\ndata: %s\n\ndata: [DONE]\n\n", done, completed)
							} else {
								w.Header().Set("Content-Type", "application/json")
								_, _ = io.WriteString(w, `{"data":[{"b64_json":"aGVsbG8="}]}`)
							}
						}))
						defer server.Close()
						capability := route
						if route == "responses" {
							// Native Responses is enabled through the text capability;
							// "responses" is not a configurable API-key capability.
							capability = "chat_completions"
						}
						account := testAccountImageModeAPIKey([]any{capability})
						if route == "responses" {
							require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative))
							require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityImagesGenerations))
							require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityImagesEdits))
						}
						account.Credentials["base_url"] = server.URL + "/v1"
						requested := model
						if mapped {
							requested = "image-alias"
							account.Credentials["model_mapping"] = map[string]any{requested: model}
						}
						cfg := &config.Config{}
						cfg.Security.URLAllowlist.AllowInsecureHTTP = true
						svc := &AccountTestService{cfg: cfg, httpUpstream: openAIImageMaterializeTestHTTPUpstream{client: server.Client()}}
						recorder := httptest.NewRecorder()
						c, _ := gin.CreateTestContext(recorder)
						c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
						opts := AccountTestOptions{}
						if route != "images_generations" {
							opts.ImageDataURL = imageURL
						}
						require.NoError(t, svc.testOpenAIAccountConnection(c, account, requested, "draw a cat", mode, opts))
						var got capturedRequest
						select {
						case got = <-captured:
						default:
							t.Fatal("no upstream request received")
						}
						require.NoError(t, got.err)
						require.Equal(t, model, got.model)
						if route == "responses" {
							require.Equal(t, "/v1/responses", got.path)
							require.Equal(t, model, got.toolModel)
							require.Equal(t, imageURL, got.image)
						} else if route == "images_edits" {
							require.Equal(t, "/v1/images/edits", got.path)
							require.Equal(t, reference, got.file)
						} else {
							require.Equal(t, "/v1/images/generations", got.path)
							require.Empty(t, got.image)
						}
						require.Contains(t, recorder.Body.String(), `"success":true`)
						require.Contains(t, recorder.Body.String(), `"type":"image"`)
						if route == "responses" {
							require.Contains(t, recorder.Body.String(), imageURL)
						}
					})
				}
			}
		}
	}
}

func TestAccountTestImageOutputUpstreamJSON(t *testing.T) {
	for _, mode := range []string{AccountTestModeImage, AccountTestModeImageResponses} {
		t.Run(mode, func(t *testing.T) {
			account := testAccountImageModeAPIKey([]any{"images_generations"})
			account.Credentials["model_mapping"] = map[string]any{"paint": "gpt-image-2.5-flare"}
			upstream := &accountTestImageModeUpstream{responses: []*http.Response{
				accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`),
			}}
			svc := &AccountTestService{httpUpstream: upstream}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
			err := svc.testOpenAIAccountConnection(c, account, "paint", "draw", mode, AccountTestOptions{Quality: "max", OutputFormat: "jpeg"})
			require.NoError(t, err, recorder.Body.String())
			require.Len(t, upstream.bodies, 1)
			require.Equal(t, "max", gjson.GetBytes(upstream.bodies[0], "quality").String())
			require.Equal(t, "jpeg", gjson.GetBytes(upstream.bodies[0], "output_format").String())
			require.Equal(t, "gpt-image-2.5-flare", gjson.GetBytes(upstream.bodies[0], "model").String())
		})
	}
}

func TestAccountTestNativeImageFormats(t *testing.T) {
	var author OpenAIImagesSVGOptions
	require.NoError(t, json.Unmarshal([]byte(`{"model":"gpt-6-astra","reasoning":{"effort":"max"}}`), &author))
	for _, mode := range []string{AccountTestModeImage, AccountTestModeImageResponses} {
		for _, account := range []*Account{testAccountImageModeAPIKey([]any{"images_generations"}), testAccountImageModeOAuth("plus")} {
			for _, test := range []struct {
				name    string
				options AccountTestOptions
				mime    string
			}{
				{name: "gif defaults", options: AccountTestOptions{OutputFormat: "gif"}, mime: "image/gif"},
				{name: "gif frames", options: AccountTestOptions{OutputFormat: "gif", FrameCount: new(9), FrameDurationMS: new(200)}, mime: "image/gif"},
				{name: "svg defaults", options: AccountTestOptions{OutputFormat: "svg"}, mime: "image/svg+xml"},
				{name: "svg author", options: AccountTestOptions{OutputFormat: "svg", SVG: &author}, mime: "image/svg+xml"},
			} {
				t.Run(mode+"/"+account.Type+"/"+test.name, func(t *testing.T) {
					upstream := &accountTestImageModeUpstream{responses: []*http.Response{
						accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`),
					}}
					svc := &AccountTestService{httpUpstream: upstream}
					recorder := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(recorder)
					c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
					test.options.Quality = "high"
					test.options.ImageSize = "1024x1024"
					require.NoError(t, svc.testOpenAIAccountConnection(c, account, "gpt-image-2.6-flare", "draw", mode, test.options), recorder.Body.String())
					require.Len(t, upstream.bodies, 1)
					body := upstream.bodies[0]
					require.Equal(t, test.options.OutputFormat, gjson.GetBytes(body, "output_format").String())
					require.Equal(t, "high", gjson.GetBytes(body, "quality").String())
					require.Equal(t, "1024x1024", gjson.GetBytes(body, "size").String())
					for _, field := range []string{"stream", "partial_images", "output_compression"} {
						require.False(t, gjson.GetBytes(body, field).Exists(), field)
					}
					require.Equal(t, test.options.FrameCount != nil, gjson.GetBytes(body, "frame_count").Exists())
					require.Equal(t, test.options.FrameDurationMS != nil, gjson.GetBytes(body, "frame_duration_ms").Exists())
					if test.options.FrameCount != nil {
						require.EqualValues(t, 9, gjson.GetBytes(body, "frame_count").Int())
						require.EqualValues(t, 200, gjson.GetBytes(body, "frame_duration_ms").Int())
					}
					require.Equal(t, test.options.SVG != nil, gjson.GetBytes(body, "svg").Exists())
					if test.options.SVG != nil {
						require.Equal(t, author.Model, gjson.GetBytes(body, "svg.model").String())
						require.Equal(t, "max", gjson.GetBytes(body, "svg.reasoning.effort").String())
					}
					events := parseAccountTestImageModeEvents(t, recorder.Body.String())
					image := firstAccountTestImageModeEvent(events, "image")
					require.Equal(t, test.mime, image.MimeType)
					require.Equal(t, "data:"+test.mime+";base64,aGVsbG8=", image.ImageURL)
					require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
					require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
					require.Zero(t, countAccountTestImageModeEvents(events, "error"))
					require.Len(t, upstream.requests, 1)
					statuses := collectAccountTestImageModeStatusText(events)
					require.Contains(t, statuses, "上游协议: "+upstream.requests[0].URL.Path)
					if mode == AccountTestModeImageResponses {
						require.Contains(t, statuses, "请求协议: /v1/responses")
						require.NotContains(t, collectAccountTestImageModeText(events), "Calling Codex /responses")
					}
				})
			}
		}
	}
}

func TestAccountTestGIFEditsMultipart(t *testing.T) {
	for _, mode := range []string{AccountTestModeImage, AccountTestModeImageResponses} {
		t.Run(mode, func(t *testing.T) {
			upstream := &accountTestImageModeUpstream{responses: []*http.Response{
				accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`),
			}}
			svc := &AccountTestService{httpUpstream: upstream}
			reference := testFireFlyPNGBytes(t)
			options := AccountTestOptions{OutputFormat: "gif", FrameCount: new(16), FrameDurationMS: new(2000), ImageDataURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(reference)}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
			require.NoError(t, svc.testOpenAIAccountConnection(c, testAccountImageModeAPIKey([]any{"images_edits"}), "gpt-image-2.6-flare", "animate", mode, options), recorder.Body.String())
			require.Len(t, upstream.requests, 1)
			require.Equal(t, openAIImagesEditsEndpoint, upstream.requests[0].URL.Path)
			request := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(upstream.bodies[0]))
			request.Header.Set("Content-Type", upstream.requests[0].Header.Get("Content-Type"))
			require.NoError(t, request.ParseMultipartForm(1<<20))
			defer request.MultipartForm.RemoveAll()
			require.Equal(t, "gif", request.FormValue("output_format"))
			require.Equal(t, "16", request.FormValue("frame_count"))
			require.Equal(t, "2000", request.FormValue("frame_duration_ms"))
			for _, field := range []string{"stream", "partial_images", "output_compression", "svg"} {
				require.NotContains(t, request.MultipartForm.Value, field)
			}
			file, _, err := request.FormFile("image")
			require.NoError(t, err)
			data, err := io.ReadAll(file)
			require.NoError(t, err)
			require.NoError(t, file.Close())
			require.Equal(t, reference, data)
			events := parseAccountTestImageModeEvents(t, recorder.Body.String())
			require.Equal(t, "image/gif", firstAccountTestImageModeEvent(events, "image").MimeType)
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
			require.Zero(t, countAccountTestImageModeEvents(events, "error"))
		})
	}
}

func TestAccountTestNativeImageMappedCustomModel(t *testing.T) {
	for format, mime := range map[string]string{"gif": "image/gif", "svg": "image/svg+xml"} {
		t.Run(format, func(t *testing.T) {
			account := testAccountImageModeAPIKey([]any{"images_generations"})
			account.Credentials["model_mapping"] = map[string]any{"gpt-image-2": "custom-drawing"}
			upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`)}}
			svc := &AccountTestService{httpUpstream: upstream}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
			require.NoError(t, svc.testOpenAIAccountConnection(c, account, "gpt-image-2", "draw", AccountTestModeImage, AccountTestOptions{OutputFormat: format}), recorder.Body.String())
			require.Len(t, upstream.requests, 1)
			require.Equal(t, openAIImagesGenerationsEndpoint, upstream.requests[0].URL.Path)
			require.Equal(t, "custom-drawing", gjson.GetBytes(upstream.bodies[0], "model").String())
			require.Equal(t, format, gjson.GetBytes(upstream.bodies[0], "output_format").String())
			event := firstAccountTestImageModeEvent(parseAccountTestImageModeEvents(t, recorder.Body.String()), "image")
			require.Equal(t, mime, event.MimeType)
		})
	}
}

func TestAccountTestCompactRejectsNativeImageOptions(t *testing.T) {
	for _, options := range []AccountTestOptions{
		{OutputFormat: "gif"},
		{OutputFormat: "svg"},
		{FrameCount: new(9)},
		{FrameDurationMS: new(200)},
		{SVG: &OpenAIImagesSVGOptions{Model: "author"}},
	} {
		upstream := &accountTestImageModeUpstream{}
		svc := &AccountTestService{httpUpstream: upstream}
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
		err := svc.testOpenAIAccountConnection(c, testAccountImageModeAPIKey(nil), "gpt-5", "hi", AccountTestModeCompact, options)
		require.ErrorContains(t, err, "GIF/SVG options require an image test")
		require.Empty(t, upstream.requests)
		require.Equal(t, 1, countAccountTestImageModeEvents(parseAccountTestImageModeEvents(t, recorder.Body.String()), "error"))
	}
}

func TestAccountTestImageFormatPrecedence(t *testing.T) {
	tests := []struct {
		name, requestFormat, response, mime string
	}{
		{name: "item", requestFormat: "gif", response: `{"output_format":"svg","data":[{"b64_json":"aGVsbG8=","output_format":"webp"}]}`, mime: "image/webp"},
		{name: "top", requestFormat: "gif", response: `{"output_format":"svg","data":[{"b64_json":"aGVsbG8="}]}`, mime: "image/svg+xml"},
		{name: "mime", requestFormat: "gif", response: `{"output_format":"jpeg","data":[{"b64_json":"aGVsbG8=","mime_type":"image/svg+xml"}]}`, mime: "image/svg+xml"},
		{name: "item beats mime", requestFormat: "gif", response: `{"output_format":"jpeg","data":[{"b64_json":"aGVsbG8=","output_format":"webp","mime_type":"image/svg+xml"}]}`, mime: "image/webp"},
		{name: "request gif", requestFormat: "gif", response: `{"data":[{"b64_json":"aGVsbG8="}]}`, mime: "image/gif"},
		{name: "request png", requestFormat: "png", response: `{"data":[{"b64_json":"aGVsbG8="}]}`, mime: "image/png"},
		{name: "request jpeg", requestFormat: "jpeg", response: `{"data":[{"b64_json":"aGVsbG8="}]}`, mime: "image/jpeg"},
		{name: "request webp", requestFormat: "webp", response: `{"data":[{"b64_json":"aGVsbG8="}]}`, mime: "image/webp"},
	}
	for _, account := range []*Account{testAccountImageModeAPIKey([]any{"images_generations"}), testAccountImageModeOAuth("plus")} {
		for _, test := range tests {
			t.Run(account.Type+"/"+test.name, func(t *testing.T) {
				upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("application/json", test.response)}}
				svc := &AccountTestService{httpUpstream: upstream}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
				require.NoError(t, svc.testOpenAIAccountConnection(c, account, "gpt-image-2.6-flare", "draw", AccountTestModeImage, AccountTestOptions{OutputFormat: test.requestFormat}), recorder.Body.String())
				event := firstAccountTestImageModeEvent(parseAccountTestImageModeEvents(t, recorder.Body.String()), "image")
				require.Equal(t, test.mime, event.MimeType)
				require.Equal(t, "data:"+test.mime+";base64,aGVsbG8=", event.ImageURL)
			})
		}
	}
	for _, test := range tests {
		t.Run("adapter/"+test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			target, _ := gin.CreateTestContext(recorder)
			target.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
			base, _ := gin.CreateTestContext(httptest.NewRecorder())
			writer := newAccountTestOpenAIImageResponseWriter(base.Writer, target, OpenAIImageProtocolImages)
			writer.requestOutputFormat = test.requestFormat
			_, err := writer.Write([]byte(test.response))
			require.NoError(t, err)
			require.NoError(t, writer.finalize())
			event := firstAccountTestImageModeEvent(parseAccountTestImageModeEvents(t, recorder.Body.String()), "image")
			require.Equal(t, test.mime, event.MimeType)
			require.Equal(t, "data:"+test.mime+";base64,aGVsbG8=", event.ImageURL)
		})
	}
}

func TestAccountTestAPIKeyImageEditsMultipart(t *testing.T) {
	reference := testFireFlyPNGBytes(t)
	imageURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(reference)
	for _, mode := range []string{"", AccountTestModeImage, AccountTestModeImageResponses} {
		t.Run("mode="+mode, func(t *testing.T) {
			type capturedRequest struct {
				path, contentType, prompt, model, n, responseFormat, quality, outputFormat string
				file                                                                       []byte
				err                                                                        error
			}
			captured := make(chan capturedRequest, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got := capturedRequest{path: r.URL.Path, contentType: r.Header.Get("Content-Type")}
				got.err = r.ParseMultipartForm(10 << 20)
				if got.err == nil {
					defer r.MultipartForm.RemoveAll()
					got.prompt = r.FormValue("prompt")
					got.model = r.FormValue("model")
					got.n = r.FormValue("n")
					got.responseFormat = r.FormValue("response_format")
					got.quality = r.FormValue("quality")
					got.outputFormat = r.FormValue("output_format")
					file, _, err := r.FormFile("image")
					got.err = err
					if err == nil {
						got.file, got.err = io.ReadAll(file)
						_ = file.Close()
					}
				}
				captured <- got
				w.Header().Set("Content-Type", "application/json")
				if got.prompt == "" {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":{"message":"prompt is required"}}`)
					return
				}
				if got.err != nil {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":{"message":"multipart image is required"}}`)
					return
				}
				_, _ = fmt.Fprintf(w, `{"data":[{"b64_json":%q}]}`, base64.StdEncoding.EncodeToString(reference))
			}))
			defer server.Close()
			account := testAccountImageModeAPIKey([]any{"images_edits"})
			account.Credentials["base_url"] = server.URL + "/v1"
			account.Credentials["model_mapping"] = map[string]any{"image-alias": "gpt-image-2", "gpt-image-2": "gpt-image-1"}
			cfg := &config.Config{}
			cfg.Security.URLAllowlist.AllowInsecureHTTP = true
			svc := &AccountTestService{cfg: cfg, httpUpstream: openAIImageMaterializeTestHTTPUpstream{client: server.Client()}}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
			err := svc.testOpenAIAccountConnection(c, account, "image-alias", "  edit this cat  ", mode, AccountTestOptions{ImageDataURL: imageURL, Quality: "high", OutputFormat: "webp"})
			require.NoError(t, err, recorder.Body.String())
			var got capturedRequest
			select {
			case got = <-captured:
			default:
				t.Fatal("no upstream request received")
			}
			require.NoError(t, got.err)
			require.Equal(t, "/v1/images/edits", got.path)
			require.True(t, strings.HasPrefix(got.contentType, "multipart/form-data;"), got.contentType)
			require.Equal(t, "edit this cat", got.prompt)
			require.Equal(t, "gpt-image-2", got.model)
			require.Equal(t, "1", got.n)
			require.Empty(t, got.responseFormat)
			require.Equal(t, "high", got.quality)
			require.Equal(t, "webp", got.outputFormat)
			require.Equal(t, reference, got.file)
			events := parseAccountTestImageModeEvents(t, recorder.Body.String())
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
			require.Equal(t, 0, countAccountTestImageModeEvents(events, "error"))
			require.Contains(t, recorder.Body.String(), `"success":true`)
		})
	}
}

func TestAccountTestAPIKeyImageEditsMappedResponseFormat(t *testing.T) {
	account := testAccountImageModeAPIKey([]any{OpenAIEndpointCapabilityImagesEdits})
	account.Credentials["model_mapping"] = map[string]any{"gpt-image-2": "dall-e-2"}
	options := AccountTestOptions{ImageDataURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(testFireFlyPNGBytes(t))}
	task, _, err := buildAccountTestOpenAIImageTask(account, "gpt-image-2", "edit this cat", OpenAIImageProtocolImages, options)
	require.NoError(t, err)
	require.Equal(t, "gpt-image-2", task.Model)
	require.Equal(t, "b64_json", task.ResponseFormat)

	upstream := &accountTestImageModeUpstream{responses: []*http.Response{
		accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`),
	}}
	svc := &AccountTestService{httpUpstream: upstream}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
	require.NoError(t, svc.testOpenAIAccountConnection(c, account, "gpt-image-2", "edit this cat", AccountTestModeImage, options), recorder.Body.String())
	require.Len(t, upstream.requests, 1)
	req := httptest.NewRequest(http.MethodPost, openAIImagesEditsEndpoint, bytes.NewReader(upstream.bodies[0]))
	req.Header.Set("Content-Type", upstream.requests[0].Header.Get("Content-Type"))
	require.NoError(t, req.ParseMultipartForm(1<<20))
	t.Cleanup(func() { _ = req.MultipartForm.RemoveAll() })
	require.Equal(t, "dall-e-2", req.FormValue("model"))
	require.Equal(t, "b64_json", req.FormValue("response_format"))
	events := parseAccountTestImageModeEvents(t, recorder.Body.String())
	require.Equal(t, "data:image/png;base64,aGVsbG8=", firstAccountTestImageModeEvent(events, "image").ImageURL)
	require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
	require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
	require.Zero(t, countAccountTestImageModeEvents(events, "error"))
}

func TestAccountTestGeminiCompatibleImageValidation(t *testing.T) {
	for _, model := range []string{"gemini-2.5-flash", "gemini-3-pro-preview", "gemini-3.1-flash", "gpt-image"} {
		require.False(t, isOpenAIImageGenerationModel(model), model)
		for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
			_, _, err := buildAccountTestOpenAIImageTask(testAccountImageModeAPIKey(nil), model, "draw", protocol)
			require.Error(t, err, model)
		}
	}
	require.False(t, IsGPTImageGenerationModel("gemini-3.1-flash-image-vip"))
}

func TestAccountTestOpenAIImageEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name       string
		protocol   OpenAIImageProtocol
		endpoint   string
		capability OpenAIEndpointCapability
		images     []string
		want       string
	}{
		{name: "responses with reference", protocol: OpenAIImageProtocolResponses, images: []string{"image"}, want: "/v1/responses"},
		{name: "chat", protocol: OpenAIImageProtocolChatCompletions, want: "/v1/chat/completions"},
		{name: "unknown", protocol: OpenAIImageProtocol("future"), want: "未知端点 (future)"},
		{name: "backend", protocol: OpenAIImageProtocolBackend, want: "/backend-api/f/conversation"},
		{name: "generations", protocol: OpenAIImageProtocolImages, want: "/v1/images/generations"},
		{name: "edits endpoint", protocol: OpenAIImageProtocolImages, endpoint: "/v1/images/edits", want: "/v1/images/edits"},
		{name: "edits capability", protocol: OpenAIImageProtocolImages, capability: OpenAIEndpointCapabilityImagesEdits, want: "/v1/images/edits"},
		{name: "edits reference", protocol: OpenAIImageProtocolImages, images: []string{"image"}, want: "/v1/images/edits"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &OpenAIImageTask{Endpoint: tc.endpoint, InputImageURLs: tc.images}
			require.Equal(t, tc.want, accountTestOpenAIImageEndpoint(task, tc.protocol, tc.capability))
		})
	}
}

func TestAccountTestExcelImageEndpointStatus(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, editing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/edit=%t", downstream, editing), func(t *testing.T) {
				want := excelImagesEndpointPrefix + "generations"
				requestEndpoint := openAIImagesGenerationsEndpoint
				opts := AccountTestOptions{}
				if editing {
					want = excelImagesEndpointPrefix + "edits"
					requestEndpoint = openAIImagesEditsEndpoint
					opts.ImageDataURL = "data:image/png;base64," + excelImageTestPNGBase64
				}
				if downstream == OpenAIImageProtocolResponses {
					requestEndpoint = openAIImageResponsesUpstreamEndpoint
				}
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					require.Equal(t, want, req.URL.Path)
					return accountTestImageModeResponse("application/json", excelImageResponseFixture(`{"input_tokens":1,"output_tokens":2}`)), nil
				}}
				svc := &AccountTestService{openaiGatewayService: excelImageServiceFixture(transport)}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
				require.NoError(t, svc.testOpenAIImageByDownstream(c, c.Request.Context(), excelImageAccountFixture(), "gpt-image-2", "draw a cat", downstream, opts))
				require.Equal(t, 1, transport.calls)
				events := parseAccountTestImageModeEvents(t, recorder.Body.String())
				status := collectAccountTestImageModeStatusText(events)
				require.Contains(t, status, "请求协议: "+requestEndpoint)
				require.Contains(t, status, "上游协议: "+want)
				require.NotContains(t, status, "excel_images")
			})
		}
	}
}

func TestAccountTestSeedreamImageEndpointStatus(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, editing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/edit=%t", downstream, editing), func(t *testing.T) {
				upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`)}}
				svc := &AccountTestService{httpUpstream: upstream}
				account := testAccountImageModeAPIKey([]any{"seedream"})
				opts := AccountTestOptions{}
				requestEndpoint := openAIImagesGenerationsEndpoint
				if editing {
					opts.ImageDataURL = "data:image/png;base64," + excelImageTestPNGBase64
					requestEndpoint = openAIImagesEditsEndpoint
				}
				if downstream == OpenAIImageProtocolResponses {
					requestEndpoint = openAIImageResponsesUpstreamEndpoint
				}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
				require.NoError(t, svc.testOpenAIImageByDownstream(c, c.Request.Context(), account, "gpt-image-2", "draw", downstream, opts))
				require.Len(t, upstream.requests, 1)
				require.Equal(t, openAIImagesGenerationsEndpoint, upstream.requests[0].URL.Path)
				status := collectAccountTestImageModeStatusText(parseAccountTestImageModeEvents(t, recorder.Body.String()))
				require.Contains(t, status, "请求协议: "+requestEndpoint)
				require.Contains(t, status, "上游协议: "+openAIImagesGenerationsEndpoint)
				require.NotContains(t, status, "上游协议: "+openAIImagesEditsEndpoint)
			})
		}
	}
}

// Exercise the account-test adapter with a real dispatcher client and synthetic
// upstream images, including native Responses streaming and multipart edits.
func TestAccountTestImageAutoSizeUpscaleDispatch(t *testing.T) {
	original := postprocessFixture(t, 16, 16)
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, upstreamProtocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
			for _, editing := range []bool{false, true} {
				for _, tc := range []struct {
					name, target string
					width, calls int
				}{
					{"enlarge", "32x32", 32, 1},
					{"equal", "16x16", 16, 0},
					{"shrink", "8x8", 8, 0},
					{"explicit_auto", "auto", 32, 1},
					{"quality_only", "", 16, 0},
				} {
					t.Run(fmt.Sprintf("%s/%s/edit=%t/%s", downstream, upstreamProtocol, editing, tc.name), func(t *testing.T) {
						var dispatches atomic.Int32
						output := upscaleWebP(t, 32, 32)
						dispatcher := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
							if postprocessLegacyProbe(w, r) {
								return
							}
							dispatches.Add(1)
							if err := r.ParseMultipartForm(1 << 20); err != nil {
								t.Error(err)
								w.WriteHeader(http.StatusBadRequest)
								return
							}
							defer r.MultipartForm.RemoveAll()
							assertSize := r.FormValue("size")
							if assertSize != tc.target || r.FormValue("quality") != "high" || r.FormValue("model") != "RealESRNet_x4plus" {
								t.Errorf("unexpected dispatcher parameters: %v", r.MultipartForm.Value)
							}
							w.Header().Set("Content-Type", "image/webp")
							_, _ = w.Write(output)
						}))
						defer dispatcher.Close()
						upscale, _ := newUpscaleFixture(t, dispatcher.URL)
						response := accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"`+original.B64JSON+`","output_format":"png"}]}`)
						capabilities := []any{"images_generations", "images_edits"}
						if upstreamProtocol == OpenAIImageProtocolResponses {
							capabilities = []any{"chat_completions"}
							item := map[string]any{"id": "ig_auto", "type": "image_generation_call", "status": "completed", "result": original.B64JSON, "output_format": "png"}
							done, err := json.Marshal(map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item})
							require.NoError(t, err)
							completed, err := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp_auto", "status": "completed", "output": []any{item}}})
							require.NoError(t, err)
							response = accountTestImageModeResponse("text/event-stream", fmt.Sprintf("event: response.output_item.done\ndata: %s\n\nevent: response.completed\ndata: %s\n\ndata: [DONE]\n\n", done, completed))
						}
						upstream := &accountTestImageModeUpstream{responses: []*http.Response{response}}
						svc := &AccountTestService{httpUpstream: upstream}
						svc.SetOpenAIGatewayService(&OpenAIGatewayService{httpUpstream: upstream, imageUpscaleService: upscale})
						opts := AccountTestOptions{ImageSize: "auto", ImageUpscale: new(true), ImageUpscaleSize: tc.target, ImageUpscaleQuality: "high", ImageUpscaleModel: "RealESRNet_x4plus"}
						if editing {
							opts.ImageDataURL = "data:image/png;base64," + original.B64JSON
						}
						recorder := httptest.NewRecorder()
						c, _ := gin.CreateTestContext(recorder)
						c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
						require.NoError(t, svc.testOpenAIImageByDownstream(c, c.Request.Context(), testAccountImageModeAPIKey(capabilities), "gpt-image-2", "draw", downstream, opts))
						require.Len(t, upstream.requests, 1)
						request := upstream.requests[0]
						switch {
						case upstreamProtocol == OpenAIImageProtocolResponses:
							require.Equal(t, "auto", gjson.GetBytes(upstream.bodies[0], "tools.0.size").String())
							require.Zero(t, gjson.GetBytes(upstream.bodies[0], "tools.0.partial_images").Int())
						case editing:
							require.NoError(t, request.ParseMultipartForm(1<<20))
							defer request.MultipartForm.RemoveAll()
							require.Equal(t, "auto", request.FormValue("size"))
						default:
							require.Equal(t, "auto", gjson.GetBytes(upstream.bodies[0], "size").String())
						}
						require.EqualValues(t, tc.calls, dispatches.Load())
						events := parseAccountTestImageModeEvents(t, recorder.Body.String())
						require.Zero(t, countAccountTestImageModeEvents(events, "error"))
						require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
						var finalImageURL string
						for _, event := range events {
							if event.Type == "image" {
								finalImageURL = event.ImageURL
							}
						}
						require.NotEmpty(t, finalImageURL)
						data, _, err := decodeAccountTestDataURL(finalImageURL)
						require.NoError(t, err)
						img, _ := postprocessDecode(t, OpenAIImageArtifact{B64JSON: base64.StdEncoding.EncodeToString(data)})
						require.Equal(t, tc.width, img.Bounds().Dx())
						require.Equal(t, tc.width, img.Bounds().Dy())
					})
				}
			}
		}
	}
}

func TestAccountTestImageUpscaleModelDispatch(t *testing.T) {
	original := postprocessFixture(t, 16, 8)
	output := upscaleWebP(t, 32, 16)
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, originalMode := range []bool{false, true} {
			for _, model := range []string{"", "auto", "realesr-general-x4v3", "RealESRGAN_x2plus", "RealESRGAN_x4plus", "RealESRNet_x4plus"} {
				t.Run(fmt.Sprintf("%s/original=%t/model=%s", downstream, originalMode, model), func(t *testing.T) {
					var dispatches atomic.Int32
					dispatcher := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if postprocessLegacyProbe(w, r) {
							return
						}
						dispatches.Add(1)
						require.NoError(t, r.ParseMultipartForm(1<<20))
						defer r.MultipartForm.RemoveAll()
						expected := map[string][]string{"size": {"auto"}, "quality": {"medium"}, "output_format": {"webp"}, "output_compression": {"90"}, "background": {"auto"}}
						if model != "" {
							expected["model"] = []string{model}
						}
						require.Equal(t, expected, r.MultipartForm.Value)
						file, header, err := r.FormFile("image")
						require.NoError(t, err)
						defer file.Close()
						if originalMode {
							require.Equal(t, "image/png", header.Header.Get("Content-Type"))
							data, err := io.ReadAll(file)
							require.NoError(t, err)
							require.Equal(t, original.B64JSON, base64.StdEncoding.EncodeToString(data))
						} else {
							require.Equal(t, "image/webp", header.Header.Get("Content-Type"))
						}
						w.Header().Set("Content-Type", "image/webp")
						_, _ = w.Write(output)
					}))
					defer dispatcher.Close()
					upscale, _ := newUpscaleFixture(t, dispatcher.URL)
					upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"`+original.B64JSON+`","output_format":"png"}],"usage":{"input_tokens":11,"output_tokens":22}}`)}}
					svc := &AccountTestService{httpUpstream: upstream}
					svc.SetOpenAIGatewayService(&OpenAIGatewayService{httpUpstream: upstream, imageUpscaleService: upscale})
					opts := AccountTestOptions{ImageSize: "auto", Quality: "low", OutputFormat: "png", ImageUpscale: new(true), ImageUpscaleSize: "auto", ImageUpscaleQuality: "medium", ImageUpscaleModel: model, ImageUpscaleOriginal: new(originalMode)}
					recorder := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(recorder)
					c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
					// Public policy headers are not an input to typed admin options.
					c.Request.Header.Set("X-Image-Upscale-Model", "invalid-inbound-model")
					c.Request.Header.Set("X-Image-Upscale", "false")
					require.NoError(t, svc.testOpenAIImageByDownstream(c, c.Request.Context(), testAccountImageModeAPIKey([]any{"images_generations"}), "gpt-image-2", "draw", downstream, opts))
					require.EqualValues(t, 1, dispatches.Load())
					require.Len(t, upstream.requests, 1)
					for key := range upstream.requests[0].Header {
						require.False(t, IsOpenAIImageUpscaleHeader(key), key)
					}
					require.Equal(t, "gpt-image-2", gjson.GetBytes(upstream.bodies[0], "model").String())
					require.Equal(t, "auto", gjson.GetBytes(upstream.bodies[0], "size").String())
					require.Equal(t, "low", gjson.GetBytes(upstream.bodies[0], "quality").String())
					require.Equal(t, "png", gjson.GetBytes(upstream.bodies[0], "output_format").String())
					require.NotContains(t, string(upstream.bodies[0]), "image_upscale")
					events := parseAccountTestImageModeEvents(t, recorder.Body.String())
					require.Zero(t, countAccountTestImageModeEvents(events, "error"))
					require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
					require.Equal(t, 2, countAccountTestImageModeEvents(events, "image"))
					var previewEvent, imageEvent TestEvent
					for _, event := range events {
						if event.Type != "image" {
							continue
						}
						switch event.ImageRole {
						case "original":
							previewEvent = event
						case "upscaled":
							imageEvent = event
						}
					}
					require.NotEmpty(t, previewEvent.ImagePairID)
					require.Equal(t, previewEvent.ImagePairID, imageEvent.ImagePairID)
					previewData, previewMIME, err := decodeAccountTestDataURL(previewEvent.ImageURL)
					require.NoError(t, err)
					require.Equal(t, "image/png", previewMIME)
					require.Equal(t, original.B64JSON, base64.StdEncoding.EncodeToString(previewData))
					data, mime, err := decodeAccountTestDataURL(imageEvent.ImageURL)
					require.NoError(t, err)
					img, _ := postprocessDecode(t, OpenAIImageArtifact{B64JSON: base64.StdEncoding.EncodeToString(data)})
					require.Equal(t, 32, img.Bounds().Dx())
					require.Equal(t, 16, img.Bounds().Dy())
					if originalMode {
						require.Equal(t, "image/webp", mime)
						require.Equal(t, output, data)
					} else {
						require.Equal(t, "image/png", mime)
					}
				})
			}
		}
	}
}

func TestAccountTestImageUpscaleModelTypedValidation(t *testing.T) {
	for _, model := range []string{"invalid", "AUTO", " auto", "auto ", "realesrnet_x4plus"} {
		for _, enabled := range []*bool{nil, new(false), new(true)} {
			options := AccountTestOptions{ImageUpscale: enabled, ImageUpscaleModel: model}
			require.ErrorContains(t, options.ApplyImageUpscaleEncoding(&OpenAIImageTask{}), "image_upscale_model")
		}
	}
}

func TestAccountTestImageTierDispatch(t *testing.T) {
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		runAccountTestImageTierDispatch(t, protocol, protocol, false)
	}
}

func runAccountTestImageTierDispatch(t *testing.T, downstream, upstreamProtocol OpenAIImageProtocol, large bool) {
	t.Helper()
	width, height, target := 64, 32, "64x32"
	sourceWidth, sourceHeight := 16, 8
	if large {
		width, height, target = 2048, 1024, "2k"
		sourceWidth, sourceHeight = 512, 256
	}
	original := postprocessFixture(t, sourceWidth, sourceHeight)
	output := upscaleWebP(t, width, height)
	t.Run(fmt.Sprintf("%s/%s", downstream, upstreamProtocol), func(t *testing.T) {
		var calls atomic.Int32
		dispatcher := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if postprocessLegacyProbe(w, r) {
				return
			}
			calls.Add(1)
			require.NoError(t, r.ParseMultipartForm(12<<20))
			require.Equal(t, target, r.FormValue("size"))
			w.Header().Set("Content-Type", "image/webp")
			_, _ = w.Write(output)
		}))
		defer dispatcher.Close()
		upscale, _ := newUpscaleFixture(t, dispatcher.URL)
		response := accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"`+original.B64JSON+`","output_format":"png"}]}`)
		capabilities := []any{"images_generations"}
		if upstreamProtocol == OpenAIImageProtocolResponses {
			capabilities = []any{"chat_completions"}
			item := map[string]any{"id": "ig_tier", "type": "image_generation_call", "status": "completed", "result": original.B64JSON, "output_format": "png"}
			done, err := json.Marshal(map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item})
			require.NoError(t, err)
			completed, err := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp_tier", "status": "completed", "output": []any{item}}})
			require.NoError(t, err)
			response = accountTestImageModeResponse("text/event-stream", fmt.Sprintf("event: response.output_item.done\ndata: %s\n\nevent: response.completed\ndata: %s\n\ndata: [DONE]\n\n", done, completed))
		}
		upstream := &accountTestImageModeUpstream{responses: []*http.Response{response}}
		svc := &AccountTestService{httpUpstream: upstream}
		svc.SetOpenAIGatewayService(&OpenAIGatewayService{httpUpstream: upstream, imageUpscaleService: upscale})
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
		// Exercise both encoding paths while keeping the target independent of generation.
		originalMode := downstream == OpenAIImageProtocolResponses
		opts := AccountTestOptions{ImageSize: "1k", ImageUpscale: new(true), ImageUpscaleSize: target, ImageUpscaleOriginal: &originalMode}
		require.NoError(t, svc.testOpenAIImageByDownstream(c, c.Request.Context(), testAccountImageModeAPIKey(capabilities), "gpt-image-2", "draw", downstream, opts))
		require.Len(t, upstream.requests, 1)
		sizePath := "size"
		if upstreamProtocol == OpenAIImageProtocolResponses {
			sizePath = "tools.0.size"
		}
		require.Equal(t, "auto", gjson.GetBytes(upstream.bodies[0], sizePath).String())
		require.Equal(t, int32(1), calls.Load())
		var finalURL string
		for _, event := range parseAccountTestImageModeEvents(t, recorder.Body.String()) {
			if event.Type == "image" {
				finalURL = event.ImageURL
			}
		}
		require.NotEmpty(t, finalURL)
		data, _, err := decodeAccountTestDataURL(finalURL)
		require.NoError(t, err)
		img, _ := postprocessDecode(t, OpenAIImageArtifact{B64JSON: base64.StdEncoding.EncodeToString(data)})
		require.Equal(t, width, img.Bounds().Dx())
		require.Equal(t, height, img.Bounds().Dy())
		if originalMode {
			require.Equal(t, output, data)
		}
	})
}

func TestAccountTestImageUpscalePolicy(t *testing.T) {
	original := postprocessFixture(t, 16, 16)
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, editing := range []bool{false, true} {
			for _, tc := range []struct {
				name    string
				enabled *bool
				size    string
				width   int
				target  string
			}{
				{"legacy", nil, "8x8", 16, ""},
				{"enabled", new(true), "8x8", 8, ""},
				{"disabled", new(false), "8x8", 16, "8x8"},
				{"auto", new(true), "auto", 16, ""},
				{"equal", new(true), "16x16", 16, ""},
				{"target_auto", new(true), "8x8", 16, "auto"},
				{"independent", new(true), "1024x1024", 8, "8*8"},
				{"generation_auto", new(true), "auto", 8, "8x8"},
				{"tier_1k", nil, "1k", 16, ""},
				{"tier_2k_disabled", new(false), "2k", 16, ""},
				{"tier_4k_target", nil, "4k", 8, "8x8"},
			} {
				t.Run(fmt.Sprintf("%s/edit=%t/%s", protocol, editing, tc.name), func(t *testing.T) {
					upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"`+original.B64JSON+`","output_format":"png"}]}`)}}
					svc := &AccountTestService{httpUpstream: upstream}
					account := testAccountImageModeAPIKey([]any{"images_generations", "images_edits"})
					opts := AccountTestOptions{ImageSize: tc.size, ImageUpscale: tc.enabled, ImageUpscaleSize: tc.target, ImageUpscaleQuality: "high", ImageUpscaleModel: "RealESRNet_x4plus", Quality: "low"}
					if editing {
						opts.ImageDataURL = "data:image/png;base64," + original.B64JSON
					}
					recorder := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(recorder)
					c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
					// Only the typed admin option controls policy, not an inbound header.
					c.Request.Header.Set("x-image-upscale", "true")
					require.NoError(t, svc.testOpenAIImageByDownstream(c, c.Request.Context(), account, "gpt-image-2", "draw", protocol, opts))
					require.Len(t, upstream.requests, 1)
					require.Empty(t, upstream.requests[0].Header.Get("x-image-upscale"))
					require.Empty(t, upstream.requests[0].Header.Get("x-image-upscale-quality"))
					require.NotContains(t, string(upstream.bodies[0]), "image_upscale")
					upstreamSize := tc.size
					if tc.size == "1k" || tc.size == "2k" || tc.size == "4k" {
						upstreamSize = "auto"
					}
					if editing {
						require.NoError(t, upstream.requests[0].ParseMultipartForm(1<<20))
						require.Equal(t, upstreamSize, upstream.requests[0].FormValue("size"))
						require.Equal(t, "low", upstream.requests[0].FormValue("quality"))
						require.Equal(t, "0", upstream.requests[0].FormValue("partial_images"))
						require.Contains(t, upstream.requests[0].Header.Get("Content-Type"), "multipart/form-data")
					} else {
						require.Equal(t, upstreamSize, gjson.GetBytes(upstream.bodies[0], "size").String())
						require.Equal(t, "low", gjson.GetBytes(upstream.bodies[0], "quality").String())
						require.Equal(t, int64(0), gjson.GetBytes(upstream.bodies[0], "partial_images").Int())
					}
					var finalImageURL string
					for _, event := range parseAccountTestImageModeEvents(t, recorder.Body.String()) {
						if event.Type != "image" {
							continue
						}
						finalImageURL = event.ImageURL
					}
					require.NotEmpty(t, finalImageURL)
					data, _, err := decodeAccountTestDataURL(finalImageURL)
					require.NoError(t, err)
					img, _ := postprocessDecode(t, OpenAIImageArtifact{B64JSON: base64.StdEncoding.EncodeToString(data)})
					require.Equal(t, tc.width, img.Bounds().Dx())
				})
			}
		}
	}
}

func TestAccountTestReferenceImageMatrix(t *testing.T) {
	reference := testFireFlyPNGBytes(t)
	imageURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(reference)
	for _, caps := range [][]any{{"images_edits"}, {"images_generations", "images_edits"}} {
		for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
			t.Run(fmt.Sprint(caps)+string(protocol), func(t *testing.T) {
				upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`)}}
				svc := &AccountTestService{httpUpstream: upstream}
				account := testAccountImageModeAPIKey(caps)
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest("POST", "/test", nil)
				err := svc.testOpenAIImageByDownstream(c, c.Request.Context(), account, "gpt-image-2", "edit this", protocol, AccountTestOptions{ImageDataURL: imageURL})
				require.NoError(t, err)
				require.Len(t, upstream.requests, 1)
				req := upstream.requests[0]
				require.Equal(t, "/v1/images/edits", req.URL.Path)
				events := parseAccountTestImageModeEvents(t, recorder.Body.String())
				requestEndpoint := "/v1/images/edits"
				if protocol == OpenAIImageProtocolResponses {
					requestEndpoint = "/v1/responses"
				}
				require.Equal(t, TestEvent{Type: "status", Text: "请求协议: " + requestEndpoint}, events[1])
				require.Contains(t, events, TestEvent{Type: "status", Text: "上游协议: /v1/images/edits"})
				require.NoError(t, req.ParseMultipartForm(10<<20))
				defer req.MultipartForm.RemoveAll()
				require.Equal(t, "gpt-image-2", req.FormValue("model"))
				require.Equal(t, "edit this", req.FormValue("prompt"))
				files := req.MultipartForm.File["image[]"]
				if len(files) == 0 {
					files = req.MultipartForm.File["image"]
				}
				require.Len(t, files, 1)
				f, err := files[0].Open()
				require.NoError(t, err)
				defer f.Close()
				data, err := io.ReadAll(f)
				require.NoError(t, err)
				require.Equal(t, reference, data)
			})
		}
	}
}

func TestAccountTestReferenceImageFormalRoutes(t *testing.T) {
	imageURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(testFireFlyPNGBytes(t))
	for _, account := range []*Account{testAccountImageModeAPIKey([]any{"chat_completions"}), testAccountImageModeOAuth("plus")} {
		for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
			t.Run(account.Type+string(protocol), func(t *testing.T) {
				upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("text/event-stream", "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"image_generation_call\",\"result\":\"aGVsbG8=\"}]}}\n\n")}}
				native := account.IsOpenAIOAuth() && protocol == OpenAIImageProtocolImages
				if native {
					upstream.responses[0] = accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`)
				}
				svc := &AccountTestService{httpUpstream: upstream}
				r := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(r)
				c.Request = httptest.NewRequest("POST", "/test", nil)
				require.NoError(t, svc.testOpenAIImageByDownstream(c, c.Request.Context(), account, "gpt-image-2", "edit", protocol, AccountTestOptions{ImageDataURL: imageURL}))
				require.Len(t, upstream.requests, 1)
				events := parseAccountTestImageModeEvents(t, r.Body.String())
				require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
				require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
				require.Equal(t, 0, countAccountTestImageModeEvents(events, "error"))
				if native {
					require.Equal(t, "/backend-api/codex/images/edits", upstream.requests[0].URL.Path)
					require.Equal(t, "edit", gjson.GetBytes(upstream.bodies[0], "prompt").String())
					require.Equal(t, "gpt-image-2", gjson.GetBytes(upstream.bodies[0], "model").String())
					require.Contains(t, collectAccountTestImageModeStatusText(events), "上游协议: /backend-api/codex/images/edits")
				} else {
					require.True(t, strings.HasSuffix(upstream.requests[0].URL.Path, "/responses"))
					require.True(t, gjson.GetBytes(upstream.bodies[0], "stream").Bool())
					require.Contains(t, collectAccountTestImageModeStatusText(events), "上游协议: /v1/responses")
				}
				require.NotEmpty(t, upstream.requests[0].Header.Get("Authorization"))
				require.Contains(t, string(upstream.bodies[0]), imageURL)
			})
		}
	}
}

func TestAccountTestEditsOnlyNeedsReference(t *testing.T) {
	account := testAccountImageModeAPIKey([]any{"images_edits"})
	task, _, err := buildAccountTestOpenAIImageTask(account, "gpt-image-2", "draw", OpenAIImageProtocolResponses)
	require.NoError(t, err)
	_, err = planAccountTestOpenAIImageRoute(account, task)
	require.ErrorContains(t, err, "requires a reference image")
}

func TestAccountTestReferenceImageValidation(t *testing.T) {
	for _, raw := range []string{"data:text/plain;base64,YQ==", "data:image/png;base64,!!", "data:image/png;base64,", "https://example.test/image", "data:image/png;base64," + base64.StdEncoding.EncodeToString(make([]byte, (6<<20)+1))} {
		_, err := validateAccountTestReferenceImage(raw)
		require.Error(t, err)
	}
	_, err := validateAccountTestReferenceImage("data:image/png;base64," + base64.StdEncoding.EncodeToString(make([]byte, 6<<20)))
	require.NoError(t, err)
}

func TestAccountTestResponseTextParts(t *testing.T) {
	cases := []struct {
		name   string
		events []string
		want   string
	}{
		{"reasoning stages use single separator", []string{
			`{"type":"response.reasoning_summary_text.delta","summary_index":0,"delta":"正在准备"}`,
			`{"type":"response.reasoning_summary_text.done","summary_index":0,"text":"正在准备"}`,
			`{"type":"response.reasoning_summary_text.delta","summary_index":1,"delta":"准备会话"}`,
			`{"type":"response.reasoning_summary_text.done","summary_index":1,"text":"准备会话 耗时: 12ms"}`,
			`{"type":"response.reasoning_summary_text.delta","summary_index":2,"delta":"正在上传"}`,
		}, "正在准备\n准备会话 耗时: 12ms\n正在上传"},
		{"reasoning preserves upstream paragraphs and code", []string{
			`{"type":"response.reasoning_summary_text.delta","summary_index":0,"delta":"first\n"}`,
			`{"type":"response.reasoning_summary_text.delta","summary_index":0,"delta":"\nsecond\n"}`,
			`{"type":"response.reasoning_summary_text.done","summary_index":0,"text":"first\n\nsecond\n"}`,
			`{"type":"response.reasoning_summary_text.delta","summary_index":1,"delta":"\n  code\n    indented\n"}`,
		}, "first\n\nsecond\n\n  code\n    indented\n"},
		{"reasoning snapshot stages", []string{
			`{"type":"response.completed","response":{"output":[{"id":"r","type":"reasoning","summary":[{"type":"summary_text","text":"准备"},{"type":"summary_text","text":"上传"}]}]}}`,
		}, "准备\n上传"},
		{"progress existing newline is enough", []string{
			`{"type":"response.progress.done","content_index":0,"text":"prepare\n"}`,
			`{"type":"response.progress.delta","content_index":1,"delta":"upload"}`,
		}, "prepare\nupload"},
		{"reasoning text stages", []string{
			`{"type":"response.reasoning_text.done","content_index":0,"text":"prepare"}`,
			`{"type":"response.reasoning_text.delta","content_index":1,"delta":"upload"}`,
		}, "prepare\nupload"},
		{"newlines split across deltas", []string{`{"type":"response.output_text.delta","content_index":0,"delta":"A\n"}`, `{"type":"response.output_text.delta","content_index":0,"delta":"\n"}`, `{"type":"response.output_text.done","content_index":0,"text":"A\n\n"}`, `{"type":"response.output_text.delta","content_index":1,"delta":"B"}`}, "A\n\nB"},
		{"completed fills earlier part before buffered later part", []string{`{"type":"response.output_text.delta","item_id":"m","content_index":0,"delta":"hel"}`, `{"type":"response.output_text.delta","item_id":"m","content_index":1,"delta":"B"}`, `{"type":"response.completed","response":{"output":[{"id":"m","content":[{"type":"output_text","text":"hello"},{"type":"output_text","text":"B"}]}]}}`}, "hello\n\nB"},
		{"missing part done and completed snapshot", []string{`{"type":"response.output_text.delta","content_index":0,"delta":"A"}`, `{"type":"response.output_text.delta","content_index":1,"delta":"B"}`, `{"type":"response.completed"}`}, "A\n\nB"},
		{"tokens and original newlines", []string{`{"type":"response.output_text.delta","delta":"\nhello"}`, `{"type":"response.output_text.delta","delta":" world\n"}`, `{"type":"response.output_text.done","text":"\nhello world\n"}`}, "\nhello world\n"},
		{"same text different parts", []string{`{"type":"response.output_text.delta","item_id":"m","output_index":0,"content_index":0,"delta":"same"}`, `{"type":"response.content_part.done","item_id":"m","output_index":0,"content_index":0,"part":{"type":"output_text","text":"same"}}`, `{"type":"response.output_text.delta","item_id":"m","output_index":0,"content_index":1,"delta":"same"}`, `{"type":"response.completed","response":{"output":[{"id":"m","type":"message","content":[{"type":"output_text","text":"same"},{"type":"output_text","text":"same"}]}]}}`}, "same\n\nsame"},
		{"items without output index", []string{`{"type":"response.output_item.done","item":{"id":"a","content":[{"type":"output_text","text":"same"}]}}`, `{"type":"response.output_item.done","item":{"id":"b","content":[{"type":"output_text","text":"same"}]}}`}, "same\n\nsame"},
		{"completed only", []string{`{"type":"response.completed","response":{"output":[{"id":"a","content":[{"type":"output_text","text":"A\n"}]},{"id":"b","content":[{"type":"output_text","text":"\nB"}]}]}}`}, "A\n\nB"},
		{"id only snapshot suffix", []string{`{"type":"response.output_text.delta","item_id":"a","delta":"he"}`, `{"type":"response.completed","response":{"output":[{"id":"a","content":[{"type":"output_text","text":"hello\n"}]}]}}`}, "hello\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var tracker accountTestResponseText
			var text strings.Builder
			for _, event := range tc.events {
				tracker.consume(gjson.Parse(event), func(s string) { text.WriteString(s) })
			}
			require.Equal(t, tc.want, text.String())
			imageRecorder := httptest.NewRecorder()
			imageContext, _ := gin.CreateTestContext(imageRecorder)
			baseContext, _ := gin.CreateTestContext(httptest.NewRecorder())
			adapter := newAccountTestOpenAIImageResponseWriter(baseContext.Writer, imageContext, OpenAIImageProtocolResponses)
			adapter.hasFinalImage = true
			for _, event := range tc.events {
				frame := "data: " + event + "\n\n"
				for _, chunk := range []string{frame[:len(frame)/2], frame[len(frame)/2:]} {
					_, err := adapter.Write([]byte(chunk))
					require.NoError(t, err)
				}
			}
			require.Equal(t, tc.want, collectAccountTestImageModeText(parseAccountTestImageModeEvents(t, imageRecorder.Body.String())))
			// Ordinary Responses consumes the same boundaries and final snapshots.
			r := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(r)
			var stream strings.Builder
			for _, event := range tc.events {
				stream.WriteString("data: " + event + "\n\n")
			}
			stream.WriteString("data: {\"type\":\"response.completed\"}\n\n")
			require.NoError(t, (&AccountTestService{}).processOpenAIStream(c, strings.NewReader(stream.String())))
			require.Equal(t, tc.want, collectAccountTestImageModeText(parseAccountTestImageModeEvents(t, r.Body.String())))
		})
	}
}

func TestAccountTestResponseTextImageProgress(t *testing.T) {
	recorder := httptest.NewRecorder()
	target, _ := gin.CreateTestContext(recorder)
	upstream, _ := gin.CreateTestContext(httptest.NewRecorder())
	upstream.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	upstream.Writer = newAccountTestOpenAIImageResponseWriter(upstream.Writer, target, OpenAIImageProtocolResponses)
	writer := NewOpenAIResponsesImageProgressWriter(upstream, "gpt-image-2")

	var want string
	for i, stage := range []string{"正在准备", "准备会话", "正在上传参考图"} {
		if i > 0 {
			want += "\n"
		}
		want += stage
		require.NoError(t, writer.EmitReasoningDelta(stage, false))
		require.Equal(t, want, collectAccountTestImageModeText(parseAccountTestImageModeEvents(t, recorder.Body.String())), "stage text must appear before completion")
		want += " 耗时: 12ms"
		require.NoError(t, writer.EmitReasoningDelta(" 耗时: 12ms", true))
		require.Equal(t, want, collectAccountTestImageModeText(parseAccountTestImageModeEvents(t, recorder.Body.String())))
	}
	require.NoError(t, writer.CloseReasoning())
	require.Equal(t, want, collectAccountTestImageModeText(parseAccountTestImageModeEvents(t, recorder.Body.String())), "final snapshots must not repeat stage text")
}

func TestAccountTestResponseTextBuffersLaterPartUntilEarlierDone(t *testing.T) {
	var tracker accountTestResponseText
	var text strings.Builder
	send := func(s string) { text.WriteString(s) }
	tracker.consume(gjson.Parse(`{"type":"response.output_text.delta","content_index":0,"delta":"hel"}`), send)
	require.Equal(t, "hel", text.String())
	tracker.consume(gjson.Parse(`{"type":"response.output_text.delta","content_index":1,"delta":"B"}`), send)
	require.Equal(t, "hel", text.String(), "later part must remain buffered while earlier snapshot can grow")
	tracker.consume(gjson.Parse(`{"type":"response.output_text.done","content_index":0,"text":"hello"}`), send)
	require.Equal(t, "hello\n\nB", text.String())
}

func TestAccountTestImagesPartialFinalFallback(t *testing.T) {
	for _, prefix := range []string{"image_generation", "image_edit"} {
		t.Run(prefix, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			target, _ := gin.CreateTestContext(recorder)
			route, _ := gin.CreateTestContext(httptest.NewRecorder())
			writer := newAccountTestOpenAIImageResponseWriter(route.Writer, target, OpenAIImageProtocolImages)
			writer.Header().Set("Content-Type", "text/event-stream")
			writer.consumeResponsesPayloadLocked([]byte(`{"type":"` + prefix + `.partial_image","b64_json":"b3JpZ2luYWw=","output_format":"png"}`))
			require.False(t, writer.hasFinalImage)
			require.False(t, writer.completed)
			// A failed enhancement can return the original as the final artifact.
			writer.consumeResponsesPayloadLocked([]byte(`{"type":"` + prefix + `.completed","b64_json":"b3JpZ2luYWw=","output_format":"png"}`))
			require.True(t, writer.hasFinalImage)
			require.True(t, writer.completed)
			require.NoError(t, writer.finalize())
			events := parseAccountTestImageModeEvents(t, recorder.Body.String())
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
		})
	}
}

func TestAccountTestImagePreviewOptIn(t *testing.T) {
	original := postprocessFixture(t, 16, 16)
	enabled, disabled := true, false
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, setting := range []struct {
			name          string
			upscale       *bool
			images, width int
		}{{"default", nil, 1, 16}, {"disabled", &disabled, 1, 16}, {"enabled", &enabled, 2, 8}} {
			t.Run(string(protocol)+"/"+setting.name, func(t *testing.T) {
				upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"`+original.B64JSON+`","output_format":"png"}]}`)}}
				svc := &AccountTestService{httpUpstream: upstream}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
				err := svc.testOpenAIImageByDownstream(c, c.Request.Context(), testAccountImageModeAPIKey([]any{"images_generations"}), "gpt-image-2", "draw", protocol, AccountTestOptions{ImageSize: "8x8", ImageUpscale: setting.upscale})
				require.NoError(t, err)
				require.Len(t, upstream.bodies, 1)
				require.Zero(t, gjson.GetBytes(upstream.bodies[0], "partial_images").Int())
				events := parseAccountTestImageModeEvents(t, recorder.Body.String())
				require.Equal(t, setting.images, countAccountTestImageModeEvents(events, "image"))
				require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
				var images []string
				for _, event := range events {
					if event.Type == "image" {
						images = append(images, event.ImageURL)
					}
				}
				if setting.upscale != nil && *setting.upscale {
					data, _, err := decodeAccountTestDataURL(images[0])
					require.NoError(t, err)
					require.Equal(t, original.B64JSON, base64.StdEncoding.EncodeToString(data))
				}
				data, _, err := decodeAccountTestDataURL(images[len(images)-1])
				require.NoError(t, err)
				image, _ := postprocessDecode(t, OpenAIImageArtifact{B64JSON: base64.StdEncoding.EncodeToString(data)})
				require.Equal(t, setting.width, image.Bounds().Dx())
			})
		}
	}
}

func TestBuildAccountTestOpenAIImageTaskPartialImages(t *testing.T) {
	imageURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(testFireFlyPNGBytes(t))
	enabled, disabled := true, false
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, setting := range []struct {
			name    string
			upscale *bool
			want    int
		}{{"default", nil, 0}, {"disabled", &disabled, 0}, {"enabled", &enabled, 1}} {
			for _, attachment := range []string{"none", "image", "text", "image_and_text"} {
				t.Run(string(protocol)+"/"+setting.name+"/"+attachment, func(t *testing.T) {
					options := AccountTestOptions{ImageUpscale: setting.upscale}
					if strings.Contains(attachment, "image") {
						options.ImageDataURL = imageURL
					}
					if strings.Contains(attachment, "text") {
						options.TextFiles = []AccountTestTextFile{{Filename: "prompt.txt", FileData: "data:text/plain;base64,aGVsbG8="}}
					}
					account := testAccountImageModeAPIKey([]any{OpenAIEndpointCapabilityImagesEdits})
					account.Credentials["model_mapping"] = map[string]any{"customer-art": "gpt-image-2"}
					task, body, err := buildAccountTestOpenAIImageTask(account, "customer-art", "draw", protocol, options)
					require.NoError(t, err)
					require.NotNil(t, task.PartialImages)
					require.Equal(t, setting.want, *task.PartialImages)
					require.NotNil(t, task.imageUpstreamPartialImages)
					require.Zero(t, *task.imageUpstreamPartialImages)
					require.Equal(t, protocol == OpenAIImageProtocolResponses || setting.want > 0, task.Stream)
					require.Equal(t, body, task.Body)
					if strings.HasPrefix(task.ContentType, "multipart/") {
						req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
						req.Header.Set("Content-Type", task.ContentType)
						require.NoError(t, req.ParseMultipartForm(1<<20))
						defer req.MultipartForm.RemoveAll()
						require.Equal(t, fmt.Sprint(setting.want), req.FormValue("partial_images"))
					} else {
						path := "partial_images"
						if protocol == OpenAIImageProtocolResponses {
							path = "tools.0.partial_images"
						}
						value := gjson.GetBytes(body, path)
						require.True(t, value.Exists())
						require.Equal(t, int64(setting.want), value.Int())
					}
				})
			}
		}
	}
}

func TestBuildAccountTestOpenAIImageTask(t *testing.T) {
	t.Run("images downstream", func(t *testing.T) {
		task, body, err := buildAccountTestOpenAIImageTask(testAccountImageModeAPIKey(nil), "gpt-image-2", "draw a cat", OpenAIImageProtocolImages)
		require.NoError(t, err)
		require.Equal(t, OpenAIImageProtocolImages, task.Downstream)
		require.Equal(t, openAIImagesGenerationsEndpoint, task.Endpoint)
		require.Equal(t, "gpt-image-2", task.Model)
		require.Equal(t, "draw a cat", task.Prompt)
		require.False(t, task.Stream)
		require.Equal(t, "b64_json", task.ResponseFormat)
		require.Equal(t, "gpt-image-2", gjson.GetBytes(body, "model").String())
		require.Equal(t, "draw a cat", gjson.GetBytes(body, "prompt").String())
	})

	t.Run("responses downstream", func(t *testing.T) {
		task, body, err := buildAccountTestOpenAIImageTask(testAccountImageModeAPIKey(nil), "gpt-image-2", "draw a cat", OpenAIImageProtocolResponses)
		require.NoError(t, err)
		require.Equal(t, OpenAIImageProtocolResponses, task.Downstream)
		require.Equal(t, "gpt-image-2", task.Model)
		require.Equal(t, "draw a cat", task.Prompt)
		require.True(t, task.Stream)
		require.Equal(t, "image_generation", gjson.GetBytes(body, "tools.0.type").String())
		require.Equal(t, "gpt-image-2", gjson.GetBytes(body, "tools.0.model").String())
		require.Equal(t, "image_generation", gjson.GetBytes(body, "tool_choice.type").String())
		require.Equal(t, "draw a cat", gjson.GetBytes(body, "input.0.content.0.text").String())
	})

	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		t.Run("account mapped image alias "+string(downstream), func(t *testing.T) {
			account := testAccountImageModeAPIKey(nil)
			account.Credentials["model_mapping"] = map[string]any{"customer-art": "gpt-image-2"}
			task, body, err := buildAccountTestOpenAIImageTask(account, "customer-art", "draw a cat", downstream)
			require.NoError(t, err)
			require.Equal(t, "customer-art", task.Model)
			require.Equal(t, "customer-art", task.RequestModel)
			require.Equal(t, "customer-art", gjson.GetBytes(body, "model").String())
			if downstream == OpenAIImageProtocolImages {
				require.Equal(t, OpenAIImagesCapabilityNative, task.ImagesCapability)
			}
		})

		t.Run("firefly arbitrary model "+string(downstream), func(t *testing.T) {
			account := &Account{Platform: PlatformOpenAI, Type: AccountTypeFireFly}
			task, _, err := buildAccountTestOpenAIImageTask(account, "imagen-4", "draw a cat", downstream)
			require.NoError(t, err)
			require.Equal(t, "imagen-4", task.Model)
			require.Equal(t, downstream, task.Downstream)
		})
	}
}

func TestBuildAccountTestOpenAIImageTaskCapabilityOptions(t *testing.T) {
	upscale := true
	noUpscale := false
	for _, encoding := range []string{"json", "multipart image", "multipart text"} {
		for _, test := range []struct {
			name         string
			options      AccountTestOptions
			wantSize     bool
			wantNative   bool
			backendError string
		}{
			{name: "defaults"},
			{name: "disabled upscale", options: AccountTestOptions{ImageUpscale: &noUpscale}},
			{name: "explicit auto size", options: AccountTestOptions{ImageSize: "auto"}, wantSize: true},
			{name: "explicit size", options: AccountTestOptions{ImageSize: "1024x1024"}, wantSize: true},
			{name: "explicit auto quality", options: AccountTestOptions{Quality: "auto"}, wantNative: true},
			{name: "explicit quality", options: AccountTestOptions{Quality: "high"}, wantNative: true},
			{name: "explicit png", options: AccountTestOptions{OutputFormat: "png"}, wantNative: true},
			{name: "explicit webp", options: AccountTestOptions{OutputFormat: "webp"}, wantNative: true, backendError: "output_format=webp"},
			{name: "explicit jpeg", options: AccountTestOptions{OutputFormat: "jpeg"}, wantNative: true, backendError: "output_format=jpeg"},
			{name: "upscale", options: AccountTestOptions{ImageUpscale: &upscale}, wantNative: true},
		} {
			t.Run(encoding+"/"+test.name, func(t *testing.T) {
				account := testAccountImageModeOAuth("free")
				options := test.options
				switch encoding {
				case "multipart image":
					account = testAccountImageModeAPIKey([]any{"images_edits"})
					options.ImageDataURL = "data:image/png;base64," + base64.StdEncoding.EncodeToString(testFireFlyPNGBytes(t))
				case "multipart text":
					options.TextFiles = []AccountTestTextFile{{Filename: "prompt.txt", FileData: "data:text/plain;base64,aGVsbG8="}}
				}
				task, body, err := buildAccountTestOpenAIImageTask(account, "gpt-image-2", "draw a cat", OpenAIImageProtocolImages, options)
				require.NoError(t, err)
				require.Equal(t, test.wantSize, task.ExplicitSize)
				wantCapability := OpenAIImagesCapabilityBasic
				if test.wantSize || test.wantNative {
					wantCapability = OpenAIImagesCapabilityNative
				}
				require.Equal(t, wantCapability, task.ImagesCapability, "the builder retains the requested native capability")
				parsed := task.ToImagesRequest()
				require.Equal(t, encoding != "json", strings.HasPrefix(parsed.ContentType, "multipart/"))
				// Wire defaults stay compatible with existing upstream payloads.
				wire := &OpenAIImagesRequest{}
				require.NoError(t, parseOpenAIImagesRequestBody(parsed.ContentType, body, wire))
				wantSize, err := NormalizeAccountTestImageSize(options.ImageSize)
				require.NoError(t, err)
				quality, format, err := NormalizeAccountTestImageOutput(options.Quality, options.OutputFormat)
				require.NoError(t, err)
				require.Equal(t, wantSize, wire.Size)
				require.Equal(t, quality, wire.Quality)
				require.Equal(t, format, wire.OutputFormat)
				before := *task
				plan, err := planAccountTestOpenAIImageRoute(testAccountImageModeOAuth("free"), task)
				require.Equal(t, &before, task, "backend planning does not downgrade the canonical task")
				if test.backendError != "" {
					require.ErrorContains(t, err, test.backendError)
				} else {
					require.NoError(t, err)
					require.Equal(t, OpenAIImageProtocolBackend, plan.Upstream)
					require.Equal(t, OpenAIImagesCapabilityBasic, plan.ImagesCapability)
				}
			})
		}
	}
}

func TestAccountImageWriterDefersSuccessUntilForwardCompletes(t *testing.T) {
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		t.Run(string(protocol), func(t *testing.T) {
			r := httptest.NewRecorder()
			target, _ := gin.CreateTestContext(r)
			inner, _ := gin.CreateTestContext(httptest.NewRecorder())
			w := newAccountTestOpenAIImageResponseWriter(inner.Writer, target, protocol)
			w.Header().Set("Content-Type", "text/event-stream")
			frame := `data: {"type":"image_generation.completed","b64_json":"aGVsbG8="}`
			if protocol == OpenAIImageProtocolResponses {
				frame = `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"image_generation_call","result":"aGVsbG8="}]}}`
			}
			_, err := w.Write([]byte(frame + "\n\n"))
			require.NoError(t, err)
			require.NotContains(t, r.Body.String(), "test_complete")
			w.fail("late forwarding failure")
			require.ErrorContains(t, w.finalize(), "late forwarding failure")
			require.NotContains(t, r.Body.String(), "test_complete")
		})
	}
}

func TestAccountTestServiceOpenAIImageLateForwardError(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		t.Run(fmt.Sprintf("terminal_%v", terminal), func(t *testing.T) {
			body := "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"aGVsbG8=\"}\n\n"
			if terminal {
				body += "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n"
			}
			response := accountTestImageModeResponse("text/event-stream", body)
			if terminal {
				response.Body = io.NopCloser(io.MultiReader(strings.NewReader(body), iotest.ErrReader(io.ErrUnexpectedEOF)))
			}
			upstream := &accountTestImageModeUpstream{responses: []*http.Response{response}}
			svc := &AccountTestService{httpUpstream: upstream}
			events, err := runAccountTestImageMode(t, svc, testAccountImageModeOAuth("plus"), OpenAIImageProtocolResponses)
			require.Error(t, err)
			require.Len(t, upstream.requests, 1)
			require.Equal(t, "/backend-api/codex/responses", upstream.requests[0].URL.Path)
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "error"))
			require.Equal(t, 0, countAccountTestImageModeEvents(events, "test_complete"))
		})
	}
}

func TestAccountImageFormalEgress(t *testing.T) {
	for _, mode := range []string{"generation", "reference", "upload", "mask_fidelity", "fallback_json", "images_sse", "responses_sse", "failure"} {
		t.Run(mode, func(t *testing.T) {
			account := testAccountImageModeOAuth("plus")
			account.Credentials["model_mapping"] = map[string]any{"image-alias": "gpt-image-2", "gpt-image-2": "gpt-image-1"}
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "image-alias", RequestModel: "image-alias", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, N: 1}
			response := accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`)
			if mode == "reference" || mode == "mask_fidelity" {
				task.Endpoint = openAIImagesEditsEndpoint
				task.InputImageURLs = []string{"https://example.com/reference.png"}
			}
			if mode == "upload" {
				task.Endpoint = openAIImagesEditsEndpoint
				task.Uploads = []OpenAIImagesUpload{{FieldName: "image", FileName: "reference.png", ContentType: "image/png", Data: testFireFlyPNGBytes(t)}}
			}
			if mode == "mask_fidelity" {
				task.MaskImageURL = "https://example.com/mask.png"
				task.InputFidelity = "high"
			}
			if mode == "images_sse" {
				task.Stream = true
				response = accountTestImageModeResponse("text/event-stream", "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"aGVsbG8=\"}\n\n")
			}
			if mode == "responses_sse" {
				task.Downstream = OpenAIImageProtocolResponses
				task.Stream = true
				response = accountTestImageModeResponse("text/event-stream", "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"image_generation_call\",\"result\":\"aGVsbG8=\"}]}}\n\n")
			}
			upstream := &accountTestImageModeUpstream{responses: []*http.Response{response}}
			if mode == "fallback_json" {
				missing := accountTestImageModeResponse("application/json", `{"error":{"message":"missing"}}`)
				missing.StatusCode = 404
				upstream.responses = []*http.Response{missing, accountTestImageModeResponse("text/event-stream", "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"image_generation_call\",\"result\":\"aGVsbG8=\"}]}}\n\n")}
			}
			if mode == "failure" {
				response.StatusCode = 500
			}
			original := cloneOpenAIImageTask(task)
			plan, err := planAccountTestOpenAIImageRoute(account, task)
			require.NoError(t, err)
			formal, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: original, Account: account})
			require.NoError(t, err)
			require.Equal(t, formal, plan)
			r := httptest.NewRecorder()
			target, _ := gin.CreateTestContext(r)
			innerRecorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(innerRecorder)
			adapter := newAccountTestOpenAIImageResponseWriter(c.Writer, target, task.Downstream)
			c.Writer = adapter
			c.Request = httptest.NewRequest(http.MethodPost, task.Endpoint, nil)
			gateway := &OpenAIGatewayService{httpUpstream: upstream}
			_, err = gateway.ForwardOpenAIImageByRoute(c.Request.Context(), c, account, task, plan, "")
			if mode == "failure" {
				require.Error(t, err)
				adapter.fail(err.Error())
				require.Error(t, adapter.finalize())
				require.NotContains(t, r.Body.String(), "test_complete")
				return
			}
			require.NoError(t, err)
			require.NotContains(t, r.Body.String(), "test_complete")
			require.NoError(t, adapter.finalize())
			require.Equal(t, original.Downstream, task.Downstream)
			require.Equal(t, original.Stream, task.Stream)
			require.Equal(t, original.Model, task.Model)
			if task.Stream {
				require.Contains(t, innerRecorder.Header().Get("Content-Type"), "text/event-stream")
				if task.Downstream == OpenAIImageProtocolResponses {
					require.Contains(t, innerRecorder.Body.String(), "response.completed")
				} else {
					require.Contains(t, innerRecorder.Body.String(), "image_generation.completed")
				}
			} else {
				require.Contains(t, innerRecorder.Header().Get("Content-Type"), "application/json")
				require.True(t, gjson.Valid(innerRecorder.Body.String()))
				require.Equal(t, "aGVsbG8=", gjson.Get(innerRecorder.Body.String(), "data.0.b64_json").String())
			}
			if mode != "responses_sse" {
				require.Equal(t, "/backend-api/codex/images/"+strings.TrimPrefix(task.Endpoint, "/v1/images/"), upstream.requests[0].URL.Path)
				require.Equal(t, "gpt-image-2", gjson.GetBytes(upstream.bodies[0], "model").String())
			}
			if mode == "reference" {
				require.Contains(t, string(upstream.bodies[0]), task.InputImageURLs[0])
			}
			if mode == "upload" {
				require.Contains(t, string(upstream.bodies[0]), base64.StdEncoding.EncodeToString(task.Uploads[0].Data))
			}
			if mode == "mask_fidelity" {
				require.Equal(t, task.MaskImageURL, gjson.GetBytes(upstream.bodies[0], "mask.image_url").String())
				require.Equal(t, "high", gjson.GetBytes(upstream.bodies[0], "input_fidelity").String())
			}
			if mode == "fallback_json" {
				require.Len(t, upstream.requests, 2)
				require.Equal(t, "/backend-api/codex/responses", upstream.requests[1].URL.Path)
				require.True(t, gjson.GetBytes(upstream.bodies[1], "stream").Bool())
			} else {
				require.Len(t, upstream.requests, 1)
			}
		})
	}
}

func TestAccountImagePlannerReferenceRestrictionsMatchFormal(t *testing.T) {
	for _, mode := range []string{"input_file", "preupload"} {
		t.Run(mode, func(t *testing.T) {
			account := testAccountImageModeOAuth("plus")
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Endpoint: openAIImagesEditsEndpoint, Prompt: "edit"}
			if mode == "input_file" {
				task.referenceInputs = []openAIReferenceInput{{FieldName: "file", Value: "https://example.com/document.pdf"}}
				task.HasMask = true
			} else {
				task.SetOpenAIImagePreuploadBinding(&OpenAIImagePreuploadBinding{AccountID: 99})
			}
			formal, formalErr := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
			require.NoError(t, formalErr)
			actual, err := planAccountTestOpenAIImageRoute(account, task)
			require.NoError(t, err)
			require.Equal(t, formal, actual)
			require.Equal(t, OpenAIImageProtocolResponses, actual.Upstream)
			// Invalid tasks must retain the formal planner error even with references.
			task.Model = "invalid-model"
			_, formalErr = PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
			require.Error(t, formalErr)
			_, err = planAccountTestOpenAIImageRoute(account, task)
			require.EqualError(t, err, formalErr.Error())
			require.Equal(t, OpenAIImageProtocolImages, task.Downstream)
			require.False(t, task.Stream)
		})
	}
}

func TestAccountImagePlannerPreservesRequest(t *testing.T) {
	account := testAccountImageModeOAuth("plus")
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Endpoint: openAIImagesEditsEndpoint, InputImageURLs: []string{"https://example.com/ref.png"}}
	formal, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
	require.NoError(t, err)
	actual, err := planAccountTestOpenAIImageRoute(account, task)
	require.NoError(t, err)
	require.Equal(t, formal, actual)
	require.Equal(t, OpenAIImageProtocolImages, task.Downstream)
	require.False(t, task.Stream)
}

func TestPlanAccountTestOpenAIImageBackendRoutePreservesTask(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, options := range []AccountTestOptions{{}, {ImageSize: "1536x1024", Quality: "high", OutputFormat: "png"}} {
			t.Run(string(downstream)+"/"+options.ImageSize, func(t *testing.T) {
				account := testAccountImageModeOAuth("free")
				task, body, err := buildAccountTestOpenAIImageTask(account, "gpt-image-2", "draw a cat", downstream, options)
				require.NoError(t, err)
				if options.ImageSize == "" {
					require.Equal(t, "auto", task.Size)
					require.Equal(t, "auto", task.Quality)
					require.Equal(t, "png", task.OutputFormat)
				}
				billingSize, billingQuality := "2048x1536", "medium"
				task.originalSize, task.originalQuality, task.originalQualitySource = &billingSize, &billingQuality, "request"
				upscale := false
				task.imageUpscaleOverride, task.imageUpscaleSize = &upscale, "4K"
				before := *task
				plan, err := planAccountTestOpenAIImageRoute(account, task)
				require.NoError(t, err)
				require.Equal(t, OpenAIImageProtocolBackend, plan.Upstream)
				require.Equal(t, OpenAIImagesCapabilityBasic, plan.ImagesCapability)
				require.Equal(t, &before, task)
				require.Equal(t, body, task.Body)
				require.Equal(t, "2048x1536", task.imageInputSize())
				require.Equal(t, &billingQuality, task.originalQuality)

				prepared, err := PrepareOpenAIImageBackendRouteTask(task)
				require.NoError(t, err)
				require.Contains(t, prepared.Prompt, "Image size: "+task.Size)
				require.Contains(t, prepared.Prompt, "Quality: "+task.Quality)
				require.Equal(t, 1, strings.Count(prepared.Prompt, "Image size: "))
				require.Equal(t, 1, strings.Count(prepared.Prompt, "Quality: "))
				require.Equal(t, "2048x1536", prepared.imageInputSize())
				require.Equal(t, &billingQuality, prepared.originalQuality)
				require.Equal(t, task.imageUpscaleOverride, prepared.imageUpscaleOverride)
				require.Equal(t, task.decodedPrompt, prepared.ToImagesRequest().decodedPrompt)
				require.Equal(t, &before, task)
			})
		}
	}
}

func TestPlanAccountTestOpenAIImageBackendRouteRejectsParameters(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		t.Run(string(downstream)+"/multiple images", func(t *testing.T) {
			account := testAccountImageModeOAuth("free")
			task, _, err := buildAccountTestOpenAIImageTask(account, "gpt-image-2", "draw", downstream)
			require.NoError(t, err)
			task.N = 2
			_, err = planAccountTestOpenAIImageRoute(account, task)
			if downstream == OpenAIImageProtocolResponses {
				require.ErrorContains(t, err, "only one image per request")
			} else {
				require.ErrorContains(t, err, "n=2")
			}
		})
		for _, count := range []int{openAIImagesMaxTranscodedReferenceInputs, openAIImagesMaxTranscodedReferenceInputs + 1} {
			t.Run(fmt.Sprintf("%s/references=%d", downstream, count), func(t *testing.T) {
				account := testAccountImageModeOAuth("free")
				task, _, err := buildAccountTestOpenAIImageTask(account, "gpt-image-2", "draw", downstream)
				require.NoError(t, err)
				for index := 0; index < count; index++ {
					task.InputImageURLs = append(task.InputImageURLs, fmt.Sprintf("https://example.com/ref-%d.png", index))
				}
				before := *task
				_, err = planAccountTestOpenAIImageRoute(account, task)
				if count > openAIImagesMaxTranscodedReferenceInputs {
					require.ErrorContains(t, err, "reference inputs")
				} else {
					require.NoError(t, err)
				}
				require.Equal(t, &before, task)
			})
		}
	}
}

func TestPlanAccountTestOpenAIImageRouteMatrix(t *testing.T) {
	seedream := testAccountImageModeAPIKey([]any{"seedream", "chat_completions"})
	seedream.Credentials["model_mapping"] = map[string]any{"gpt-image-2": "doubao-seedream-5-0-pro-260628"}
	tests := []struct {
		name       string
		account    *Account
		model      string
		downstream OpenAIImageProtocol
		upstream   OpenAIImageProtocol
	}{
		{name: "api key images native", account: testAccountImageModeAPIKey(nil), model: "gpt-image-2", downstream: OpenAIImageProtocolImages, upstream: OpenAIImageProtocolImages},
		{name: "api key responses native", account: testAccountImageModeAPIKey(nil), model: "gpt-image-2", downstream: OpenAIImageProtocolResponses, upstream: OpenAIImageProtocolResponses},
		{name: "api key images converted to responses", account: testAccountImageModeAPIKey([]any{"chat_completions"}), model: "gpt-image-2", downstream: OpenAIImageProtocolImages, upstream: OpenAIImageProtocolResponses},
		{name: "api key responses converted to images", account: testAccountImageModeAPIKey([]any{"images_generations"}), model: "gpt-image-2", downstream: OpenAIImageProtocolResponses, upstream: OpenAIImageProtocolImages},
		{name: "oauth paid native images", account: testAccountImageModeOAuth("plus"), model: "gpt-image-2", downstream: OpenAIImageProtocolImages, upstream: OpenAIImageProtocolImages},
		{name: "oauth paid responses native", account: testAccountImageModeOAuth("plus"), model: "gpt-image-2", downstream: OpenAIImageProtocolResponses, upstream: OpenAIImageProtocolResponses},
		{name: "oauth free images converted to backend", account: testAccountImageModeOAuth("free"), model: "gpt-image-2", downstream: OpenAIImageProtocolImages, upstream: OpenAIImageProtocolBackend},
		{name: "oauth free responses converted to backend", account: testAccountImageModeOAuth("free"), model: "gpt-image-2", downstream: OpenAIImageProtocolResponses, upstream: OpenAIImageProtocolBackend},
		{name: "seedream images", account: seedream, model: "gpt-image-2", downstream: OpenAIImageProtocolImages, upstream: OpenAIImageProtocolImages},
		{name: "seedream responses prefers images", account: seedream, model: "gpt-image-2", downstream: OpenAIImageProtocolResponses, upstream: OpenAIImageProtocolImages},
		{name: "excel images", account: excelImageAccountFixture(), model: "gpt-image-2", downstream: OpenAIImageProtocolImages, upstream: OpenAIImageProtocolExcel},
		{name: "excel responses", account: excelImageAccountFixture(), model: "gpt-image-2", downstream: OpenAIImageProtocolResponses, upstream: OpenAIImageProtocolExcel},
		{name: "firefly images native", account: &Account{Platform: PlatformOpenAI, Type: AccountTypeFireFly}, model: "imagen-4", downstream: OpenAIImageProtocolImages, upstream: OpenAIImageProtocolFireFly},
		{name: "firefly responses converted", account: &Account{Platform: PlatformOpenAI, Type: AccountTypeFireFly}, model: "imagen-4", downstream: OpenAIImageProtocolResponses, upstream: OpenAIImageProtocolFireFly},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			task, _, err := buildAccountTestOpenAIImageTask(test.account, test.model, "draw a cat", test.downstream)
			require.NoError(t, err)
			plan, err := planAccountTestOpenAIImageRoute(test.account, task)
			require.NoError(t, err)
			require.Equal(t, test.downstream, plan.Downstream)
			require.Equal(t, test.upstream, plan.Upstream)
		})
	}
}

func TestAccountTestOpenAIImageResponseWriterMapsResponsesEvents(t *testing.T) {
	gin.SetMode(gin.TestMode)
	targetRecorder := httptest.NewRecorder()
	target, _ := gin.CreateTestContext(targetRecorder)
	target.Request = httptest.NewRequest(http.MethodPost, "/account/test", nil)

	innerRecorder := httptest.NewRecorder()
	inner, _ := gin.CreateTestContext(innerRecorder)
	writer := newAccountTestOpenAIImageResponseWriter(inner.Writer, target, OpenAIImageProtocolResponses)

	frames := []string{
		"event: response.reasoning_summary_text.delta\ndata: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"preparing\"}\n\n",
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"assistant text\"}\n\n",
		"data: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"ig_1\",\"type\":\"image_generation_call\",\"status\":\"completed\",\"result\":\"aGVsbG8=\",\"output_format\":\"png\"}}\n\n",
		"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"id\":\"ig_1\",\"type\":\"image_generation_call\",\"status\":\"completed\",\"result\":\"aGVsbG8=\",\"output_format\":\"png\"}]}}\n\n",
		"data: [DONE]\n\n",
	}
	for _, frame := range frames {
		midpoint := len(frame) / 2
		_, err := writer.Write([]byte(frame[:midpoint]))
		require.NoError(t, err)
		_, err = writer.Write([]byte(frame[midpoint:]))
		require.NoError(t, err)
	}
	require.NoError(t, writer.finalize())

	events := parseAccountTestImageModeEvents(t, targetRecorder.Body.String())
	require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
	require.Equal(t, 0, countAccountTestImageModeEvents(events, "error"))
	require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
	require.Contains(t, collectAccountTestImageModeText(events), "preparing")
	require.Contains(t, collectAccountTestImageModeText(events), "assistant text")
	require.Equal(t, "data:image/png;base64,aGVsbG8=", firstAccountTestImageModeEvent(events, "image").ImageURL)
}

func TestAccountTestOpenAIImageResponseWriterRequiresFinalImageAndTerminal(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name   string
		frames []string
		want   string
	}{
		{
			name: "partial image is not final output",
			frames: []string{
				`data: {"type":"response.image_generation_call.partial_image","partial_image_b64":"cGFydGlhbA==","output_format":"png"}` + "\n\n",
				`data: {"type":"response.completed","response":{"status":"completed","output":[]}}` + "\n\n",
			},
			want: "No final image returned",
		},
		{
			name: "final image without completed terminal",
			frames: []string{
				`data: {"type":"response.image_generation_call.completed","result":"ZmluYWw=","output_format":"png"}` + "\n\n",
				"data: [DONE]\n\n",
			},
			want: "before a completed terminal event",
		},
		{
			name: "assistant output without image",
			frames: []string{
				`data: {"type":"response.output_text.done","text":"no image generated"}` + "\n\n",
				`data: {"type":"response.completed","response":{"status":"completed","output":[]}}` + "\n\n",
			},
			want: "No final image returned",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			targetRecorder := httptest.NewRecorder()
			target, _ := gin.CreateTestContext(targetRecorder)
			target.Request = httptest.NewRequest(http.MethodPost, "/account/test", nil)
			innerRecorder := httptest.NewRecorder()
			inner, _ := gin.CreateTestContext(innerRecorder)
			writer := newAccountTestOpenAIImageResponseWriter(inner.Writer, target, OpenAIImageProtocolResponses)

			for _, frame := range test.frames {
				_, err := writer.Write([]byte(frame))
				require.NoError(t, err)
			}
			require.ErrorContains(t, writer.finalize(), test.want)

			events := parseAccountTestImageModeEvents(t, targetRecorder.Body.String())
			require.Equal(t, 0, countAccountTestImageModeEvents(events, "test_complete"))
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "error"))
		})
	}
}

func TestAccountTestOpenAIImageResponseWriterSerializesWriteAndFlush(t *testing.T) {
	gin.SetMode(gin.TestMode)
	targetRecorder := httptest.NewRecorder()
	target, _ := gin.CreateTestContext(targetRecorder)
	innerRecorder := httptest.NewRecorder()
	inner, _ := gin.CreateTestContext(innerRecorder)
	detector := &accountTestSynchronizedResponseWriter{ResponseWriter: inner.Writer}
	writer := newAccountTestOpenAIImageResponseWriter(detector, target, OpenAIImageProtocolResponses)

	var wg sync.WaitGroup
	for range 20 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = writer.Write([]byte(":\n\n"))
		}()
		go func() {
			defer wg.Done()
			writer.Flush()
		}()
	}
	wg.Wait()
	require.False(t, detector.raced.Load())
}

func TestAccountTestOpenAIImageResponseWriterMapsFormalProgressAndBackendText(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("progress and image", func(t *testing.T) {
		targetRecorder := httptest.NewRecorder()
		target, _ := gin.CreateTestContext(targetRecorder)
		target.Request = httptest.NewRequest(http.MethodPost, "/account/test", nil)
		innerRecorder := httptest.NewRecorder()
		inner, _ := gin.CreateTestContext(innerRecorder)
		adapter := newAccountTestOpenAIImageResponseWriter(inner.Writer, target, OpenAIImageProtocolResponses)
		inner.Writer = adapter
		inner.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		progress := NewOpenAIResponsesImageProgressWriter(inner, "gpt-image-2")
		inner.Request = inner.Request.WithContext(WithOpenAIResponsesImageProgressWriter(inner.Request.Context(), progress))

		require.NoError(t, progress.EmitReasoning("acquiring session"))
		require.NoError(t, WriteOpenAIImageResponsesEgress(inner, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Stream:         true,
			ResponseFormat: "b64_json",
		}, &OpenAIImageResult{
			Model: "gpt-image-2",
			Images: []OpenAIImageArtifact{{
				B64JSON:      "aGVsbG8=",
				OutputFormat: "png",
			}},
		}))
		require.NoError(t, adapter.finalize())

		events := parseAccountTestImageModeEvents(t, targetRecorder.Body.String())
		require.Contains(t, collectAccountTestImageModeText(events), "acquiring session")
		require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
		require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
	})

	t.Run("backend assistant text without image is not success", func(t *testing.T) {
		targetRecorder := httptest.NewRecorder()
		target, _ := gin.CreateTestContext(targetRecorder)
		target.Request = httptest.NewRequest(http.MethodPost, "/account/test", nil)
		innerRecorder := httptest.NewRecorder()
		inner, _ := gin.CreateTestContext(innerRecorder)
		adapter := newAccountTestOpenAIImageResponseWriter(inner.Writer, target, OpenAIImageProtocolResponses)
		inner.Writer = adapter
		inner.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		require.NoError(t, WriteOpenAIImageResponsesEgress(inner, &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Stream:     true,
		}, &OpenAIImageResult{
			Model:         "gpt-image-2",
			AssistantText: "backend assistant explanation",
		}))
		require.ErrorContains(t, adapter.finalize(), "No final image returned")

		events := parseAccountTestImageModeEvents(t, targetRecorder.Body.String())
		require.Contains(t, collectAccountTestImageModeText(events), "backend assistant explanation")
		require.Equal(t, 0, countAccountTestImageModeEvents(events, "image"))
		require.Equal(t, 0, countAccountTestImageModeEvents(events, "test_complete"))
		require.Equal(t, 1, countAccountTestImageModeEvents(events, "error"))
	})
}

func TestAccountTestOpenAIImageResponseWriterDeduplicatesFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	targetRecorder := httptest.NewRecorder()
	target, _ := gin.CreateTestContext(targetRecorder)
	target.Request = httptest.NewRequest(http.MethodPost, "/account/test", nil)
	innerRecorder := httptest.NewRecorder()
	inner, _ := gin.CreateTestContext(innerRecorder)
	writer := newAccountTestOpenAIImageResponseWriter(inner.Writer, target, OpenAIImageProtocolResponses)

	_, err := writer.Write([]byte("data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"message\":\"generation denied\"}}}\n\n"))
	require.NoError(t, err)
	_, err = writer.Write([]byte("data: {\"type\":\"error\",\"error\":{\"message\":\"duplicate\"}}\n\n"))
	require.NoError(t, err)
	require.ErrorContains(t, writer.finalize(), "generation denied")

	events := parseAccountTestImageModeEvents(t, targetRecorder.Body.String())
	require.Equal(t, 1, countAccountTestImageModeEvents(events, "error"))
	require.Equal(t, 0, countAccountTestImageModeEvents(events, "test_complete"))
	require.Equal(t, "generation denied", firstAccountTestImageModeEvent(events, "error").Error)
}

func TestAccountTestSeedreamResponsesURLOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, failure := range []bool{false, true} {
		t.Run(fmt.Sprintf("download_failure=%t", failure), func(t *testing.T) {
			image := string(testFireFlyPNGBytes(t))
			if failure {
				image = "not an image"
			}
			upstream := &accountTestImageModeUpstream{responses: []*http.Response{
				accountTestImageModeResponse("application/json", `{"data":[{"url":"https://example.com/generated.png"}]}`),
				accountTestImageModeResponse("image/png", image),
			}}
			svc := &AccountTestService{httpUpstream: upstream}
			account := testAccountImageModeAPIKey([]any{"seedream"})
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/account/test", nil)
			err := svc.testOpenAIAccountConnection(c, account, "doubao-seedream-4-0-250828", "draw a cat", AccountTestModeImageResponses)
			require.Contains(t, recorder.Body.String(), "构建生成请求")
			require.Contains(t, recorder.Body.String(), "正在请求上游")
			require.Contains(t, recorder.Body.String(), "正在读取响应")
			require.Contains(t, recorder.Body.String(), "下载第 1 张结果图")
			events := parseAccountTestImageModeEvents(t, recorder.Body.String())
			require.Len(t, upstream.requests, 2)
			require.Equal(t, "b64_json", gjson.GetBytes(upstream.bodies[0], "response_format").String())
			require.Equal(t, http.MethodGet, upstream.requests[1].Method)
			if failure {
				require.ErrorContains(t, err, "convert upstream image")
				require.Zero(t, countAccountTestImageModeEvents(events, "image"))
				require.Zero(t, countAccountTestImageModeEvents(events, "test_complete"))
				require.Equal(t, 1, countAccountTestImageModeEvents(events, "error"))
			} else {
				require.NoError(t, err)
				require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
				require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
				require.Zero(t, countAccountTestImageModeEvents(events, "error"))
			}
		})
	}
}

func TestAccountTestSeedreamImageModes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, capabilities := range [][]any{{"seedream"}, {"seedream", "chat_completions"}} {
		for _, mode := range []string{AccountTestModeDefault, AccountTestModeImage, AccountTestModeImageResponses} {
			for _, mapped := range []bool{false, true} {
				for _, valid := range []bool{false, true} {
					t.Run(fmt.Sprintf("%v/%s/mapped=%t/valid=%t", capabilities, mode, mapped, valid), func(t *testing.T) {
						imageBase64 := base64.StdEncoding.EncodeToString(testFireFlyPNGBytes(t))
						body := fmt.Sprintf(`{"data":[{"b64_json":%q}]}`, imageBase64)
						if !valid {
							body = `{"data":`
						}
						upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("application/json", body)}}
						svc := &AccountTestService{httpUpstream: upstream}
						account := testAccountImageModeAPIKey(capabilities)
						account.Credentials["base_url"] = "https://ark.example.test/api/v3"
						model := "doubao-seedream-4-0-250828"
						requested := model
						if mapped {
							requested = "image-alias"
							account.Credentials["model_mapping"] = map[string]any{requested: model}
						}
						recorder := httptest.NewRecorder()
						c, _ := gin.CreateTestContext(recorder)
						c.Request = httptest.NewRequest(http.MethodPost, "/account/test", nil)
						err := svc.testOpenAIAccountConnection(c, account, requested, "draw a cat", mode)
						events := parseAccountTestImageModeEvents(t, recorder.Body.String())
						require.Len(t, upstream.requests, 1)
						require.Equal(t, "/api/v3/images/generations", upstream.requests[0].URL.Path)
						require.Equal(t, model, gjson.GetBytes(upstream.bodies[0], "model").String())
						if valid {
							require.NoError(t, err)
							require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
							require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
							require.Zero(t, countAccountTestImageModeEvents(events, "error"))
						} else {
							require.ErrorContains(t, err, "Upstream returned invalid JSON for image generation")
							require.Contains(t, firstAccountTestImageModeEvent(events, "error").Error, "Upstream returned invalid JSON for image generation")
							require.Zero(t, countAccountTestImageModeEvents(events, "image"))
							require.Zero(t, countAccountTestImageModeEvents(events, "test_complete"))
							require.Equal(t, 1, countAccountTestImageModeEvents(events, "error"))
						}
					})
				}
			}
		}
	}
}

func TestAccountTestServiceOpenAIImageExplicitModesUseFormalRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("images downstream to images upstream", func(t *testing.T) {
		upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8=","revised_prompt":"draw a cat"}]}`)}}
		upstream.onRequest = func(req *http.Request) {
			require.IsType(t, (func(string, int))(nil), req.Context().Value(openAIImageRouteObserverKey{}))
			notifyOpenAIImageRoute(req.Context(), req.URL.Path, 0)
			notifyOpenAIImageRoute(req.Context(), req.URL.Path, 0)
		}
		svc := &AccountTestService{httpUpstream: upstream}
		account := testAccountImageModeAPIKey(nil)
		events, err := runAccountTestImageMode(t, svc, account, OpenAIImageProtocolImages)
		require.NoError(t, err)
		require.Len(t, upstream.requests, 1)
		require.Equal(t, "/v1/images/generations", upstream.requests[0].URL.Path)
		statusText := collectAccountTestImageModeStatusText(events)
		require.Contains(t, statusText, "请求协议: "+openAIImagesGenerationsEndpoint)
		require.Contains(t, statusText, "上游协议: "+openAIImagesGenerationsEndpoint)
		require.Equal(t, 1, strings.Count(statusText, "上游协议: "))
		require.NotContains(t, statusText, "图片上游路由")
		require.Equal(t, "gpt-image-2", gjson.GetBytes(upstream.bodies[0], "model").String())
		require.Equal(t, "draw a cat", gjson.GetBytes(upstream.bodies[0], "prompt").String())
		require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
		require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
	})

	t.Run("images downstream applies arbitrary provider account mapping", func(t *testing.T) {
		upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`)}}
		svc := &AccountTestService{httpUpstream: upstream}
		account := testAccountImageModeAPIKey(nil)
		account.Credentials["base_url"] = "https://ark.example.test/api/v3"
		account.Credentials["model_mapping"] = map[string]any{
			"gpt-image-2": "doubao-seedream-5-0-pro-260628",
		}

		events, err := runAccountTestImageMode(t, svc, account, OpenAIImageProtocolImages)
		require.NoError(t, err)
		require.Len(t, upstream.requests, 1)
		require.Equal(t, "/api/v3/images/generations", upstream.requests[0].URL.Path)
		require.Equal(t, "doubao-seedream-5-0-pro-260628", gjson.GetBytes(upstream.bodies[0], "model").String())
		require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
		require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
	})

	t.Run("responses downstream to responses upstream with split mappings", func(t *testing.T) {
		upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("text/event-stream", strings.Join([]string{
			`data: {"type":"response.reasoning_summary_text.delta","delta":"thinking"}`,
			``,
			`data: {"type":"response.output_text.delta","delta":"assistant"}`,
			``,
			`data: {"type":"response.output_item.done","item":{"id":"ig_1","type":"image_generation_call","status":"completed","result":"aGVsbG8=","output_format":"png"}}`,
			``,
			`data: {"type":"response.completed","response":{"status":"completed","output":[]}}`,
			``,
			`data: [DONE]`,
			``,
		}, "\n"))}}
		settingRepo := &accountTestImageModeSettingRepo{values: map[string]string{
			SettingKeyOpenAIImageResponsesModelMappingConfig: `{"default_model":"gpt-5.4-mini","model_mapping":{"gpt-image-2":"gpt-5.9-image-orchestrator"}}`,
		}}
		svc := &AccountTestService{
			httpUpstream:   upstream,
			settingService: &SettingService{settingRepo: settingRepo},
		}
		account := testAccountImageModeAPIKey(nil)
		account.Credentials["model_mapping"] = map[string]any{"gpt-image-2": "gpt-image-1.5"}
		events, err := runAccountTestImageMode(t, svc, account, OpenAIImageProtocolResponses)
		require.NoError(t, err)
		require.Len(t, upstream.requests, 1)
		require.Equal(t, "/v1/responses", upstream.requests[0].URL.Path)
		require.Contains(t, collectAccountTestImageModeStatusText(events), "上游协议: "+openAIImageResponsesUpstreamEndpoint)
		require.Equal(t, "gpt-5.9-image-orchestrator", gjson.GetBytes(upstream.bodies[0], "model").String())
		require.Equal(t, "gpt-image-1.5", gjson.GetBytes(upstream.bodies[0], "tools.0.model").String())
		require.Equal(t, "image_generation", gjson.GetBytes(upstream.bodies[0], "tool_choice.type").String())
		require.Equal(t, "draw a cat", gjson.GetBytes(upstream.bodies[0], "input.0.content.0.text").String())
		require.Contains(t, collectAccountTestImageModeText(events), "thinking")
		require.Contains(t, collectAccountTestImageModeText(events), "assistant")
		require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
		require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
	})

	t.Run("responses downstream falls back to images upstream", func(t *testing.T) {
		upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`)}}
		svc := &AccountTestService{httpUpstream: upstream}
		account := testAccountImageModeAPIKey([]any{"images_generations"})
		events, err := runAccountTestImageMode(t, svc, account, OpenAIImageProtocolResponses)
		require.NoError(t, err)
		require.Len(t, upstream.requests, 1)
		require.Equal(t, "/v1/images/generations", upstream.requests[0].URL.Path)
		require.Contains(t, collectAccountTestImageModeStatusText(events), "上游协议: "+openAIImagesGenerationsEndpoint)
		require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
		require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
	})

	t.Run("images downstream converts to responses upstream", func(t *testing.T) {
		upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("text/event-stream", strings.Join([]string{
			`data: {"type":"response.output_item.done","item":{"id":"ig_1","type":"image_generation_call","status":"completed","result":"aGVsbG8=","output_format":"png"}}`,
			``,
			`data: {"type":"response.completed","response":{"status":"completed","output":[]}}`,
			``,
			`data: [DONE]`,
			``,
		}, "\n"))}}
		svc := &AccountTestService{httpUpstream: upstream}
		account := testAccountImageModeAPIKey([]any{"chat_completions"})
		events, err := runAccountTestImageMode(t, svc, account, OpenAIImageProtocolImages)
		require.NoError(t, err)
		require.Len(t, upstream.requests, 1)
		require.Equal(t, "/v1/responses", upstream.requests[0].URL.Path)
		require.Contains(t, collectAccountTestImageModeStatusText(events), "上游协议: "+openAIImageResponsesUpstreamEndpoint)
		require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
		require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
	})
}

func TestAccountTestServiceOpenAIImageDefaultOAuthUsesNativeImages(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8=","output_format":"png"}]}`)}}
	svc := &AccountTestService{httpUpstream: upstream}
	account := testAccountImageModeOAuth("plus")
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/102/test", nil)

	err := svc.testOpenAIAccountConnection(c, account, "gpt-image-2", "draw a default cat", AccountTestModeDefault)
	require.NoError(t, err)
	require.Len(t, upstream.requests, 1)
	require.Equal(t, "/backend-api/codex/images/generations", upstream.requests[0].URL.Path)

	events := parseAccountTestImageModeEvents(t, recorder.Body.String())
	statusText := collectAccountTestImageModeStatusText(events)
	require.Contains(t, statusText, "请求协议: /v1/images/generations")
	require.Contains(t, statusText, "上游协议: /backend-api/codex/images/generations")
	require.Equal(t, 1, strings.Count(statusText, "上游协议: "))
	require.NotContains(t, statusText, "图片上游路由")
	require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
	require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
}

func TestAccountTestServiceOpenAIImageAPIKeyAliasMappedOnce(t *testing.T) {
	upstream := &accountTestImageModeUpstream{responses: []*http.Response{accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`)}}
	svc := &AccountTestService{httpUpstream: upstream}
	account := testAccountImageModeAPIKey(nil)
	account.Credentials["model_mapping"] = map[string]any{"image-alias": "gpt-image-2", "gpt-image-2": "gpt-image-1"}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/test", nil)
	require.NoError(t, svc.testOpenAIAccountConnection(c, account, "image-alias", "draw", AccountTestModeDefault))
	require.Len(t, upstream.requests, 1)
	require.Equal(t, "gpt-image-2", gjson.GetBytes(upstream.bodies[0], "model").String())
	require.Equal(t, "/v1/images/generations", upstream.requests[0].URL.Path)
}

func TestAccountTestServiceOpenAIImageInjectedGatewayFallback(t *testing.T) {
	for _, status := range []int{404, 405} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			unavailable := accountTestImageModeResponse("application/json", `{"error":{"message":"unavailable"}}`)
			unavailable.StatusCode = status
			upstream := &accountTestImageModeUpstream{responses: []*http.Response{unavailable, accountTestImageModeResponse("application/json", `{"output":[{"type":"image_generation_call","result":"aGVsbG8=","output_format":"png"}]}`)}}
			gateway := &OpenAIGatewayService{httpUpstream: upstream}
			svc := &AccountTestService{openaiGatewayService: gateway}
			require.Same(t, gateway, svc.newOpenAIImageTestGateway())
			account := testAccountImageModeOAuth("plus")
			account.Credentials["model_mapping"] = map[string]any{"image-alias": "gpt-image-2", "gpt-image-2": "gpt-image-1"}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("POST", "/test", nil)
			err := svc.testOpenAIAccountConnection(c, account, "image-alias", "draw", AccountTestModeDefault)
			require.NoError(t, err)
			require.Len(t, upstream.requests, 2)
			require.Equal(t, "gpt-image-2", gjson.GetBytes(upstream.bodies[0], "model").String())
			require.Equal(t, "gpt-image-2", gjson.GetBytes(upstream.bodies[1], "tools.0.model").String())
			events := parseAccountTestImageModeEvents(t, recorder.Body.String())
			statusText := collectAccountTestImageModeStatusText(events)
			require.Equal(t, "/backend-api/codex/images/generations", upstream.requests[0].URL.Path)
			require.Equal(t, "/backend-api/codex/responses", upstream.requests[1].URL.Path)
			require.Contains(t, statusText, "请求协议: "+openAIImagesGenerationsEndpoint)
			require.Contains(t, statusText, "上游协议: "+upstream.requests[0].URL.Path)
			require.Equal(t, 1, strings.Count(statusText, "上游协议: "))
			require.NotContains(t, statusText, "图片上游路由")
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
			require.Equal(t, "data:image/png;base64,aGVsbG8=", firstAccountTestImageModeEvent(events, "image").ImageURL)
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
			require.Zero(t, countAccountTestImageModeEvents(events, "error"))
		})
	}
}

func TestAccountTestServiceOpenAIImageGatewayCarriesProductionAuthDependencies(t *testing.T) {
	provider := &OpenAITokenProvider{}
	invalidator := &accountTestImageModeWSInvalidator{}
	svc := &AccountTestService{
		openAITokenProvider: provider,
		agentIdentityWS:     invalidator,
	}

	gateway := svc.newOpenAIImageTestGateway()
	require.Same(t, provider, gateway.openAITokenProvider)
	require.Same(t, invalidator, gateway.agentIdentityWS)
	require.Same(t, invalidator, gateway.agentIdentityWSInvalidator())
}

type accountTestBackendImageRepo struct {
	chatgptInitProbeRepoStub
	account *Account
}

func (r *accountTestBackendImageRepo) GetByID(_ context.Context, _ int64) (*Account, error) {
	return r.account, nil
}

func TestAccountTestConnectionWebBackendFormats(t *testing.T) {
	// The shared factory is restored by each serial subtest; unmatched URLs are
	// rejected by the existing mock client instead of reaching the network.
	for _, mode := range []string{AccountTestModeImage, AccountTestModeImageResponses} {
		for format, expectedMIME := range map[string]string{"gif": "image/gif", "svg": "image/svg+xml"} {
			t.Run(mode+"/"+format, func(t *testing.T) {
				account := testAccountImageModeOAuth("free")
				account.Type, account.Status, account.Schedulable = AccountTypeWeb, StatusActive, true
				account.Credentials["access_token"] = "web-format-test-token"
				account.Credentials["session"] = map[string]any{"cookie_header": "session=web-format-test"}
				account.Extra["openai_device_id"] = "web-format-device"
				repo := &accountTestBackendImageRepo{account: account}
				model := "gpt-image-2"
				options := AccountTestOptions{OutputFormat: format}
				data := []byte(openAIImageSpecialFormatsSVGFixture)
				stream := openAIImageBackendTestConversationSSE(false, "conv_backend")
				if format == "svg" {
					model = "auto"
					event := marshalOpenAIImagesTestJSON(t, map[string]any{
						"conversation_id": "conv_backend", "usage": map[string]any{"input_tokens": 3, "output_tokens": 5},
						"message": map[string]any{"id": "svg-format-reply", "parent_id": openAIImageBackendTestUserPlaceholder, "author": map[string]any{"role": "assistant"},
							"channel": "final", "recipient": "all", "status": "finished_successfully", "end_turn": true,
							"content": map[string]any{"content_type": "text", "parts": []string{openAIImageSpecialFormatsSVGFixture}}},
					})
					stream = []byte("data: " + string(event) + "\n\ndata: [DONE]\n\n")
				} else {
					data = openAIImageSpecialFormatsGIF(t, 2)
					if mode == AccountTestModeImageResponses {
						options.FrameCount, options.FrameDurationMS = new(120), new(10000)
					}
				}
				client, _ := newOpenAIImageBackendSuccessClient(t, stream)
				var generationCalls, downloads atomic.Int32
				var conversationBody []byte
				client.GetTransport().WrapRoundTripFunc(func(base http.RoundTripper) req.HttpRoundTripFunc {
					return func(request *http.Request) (*http.Response, error) {
						if request.URL.String() == openAIChatGPTConversationURL {
							generationCalls.Add(1)
							var err error
							conversationBody, err = io.ReadAll(request.Body)
							if err != nil {
								return nil, err
							}
							_ = request.Body.Close()
							request.Body = io.NopCloser(bytes.NewReader(conversationBody))
						}
						if request.URL.String() == "https://files.oaiusercontent.com/generated.png" {
							downloads.Add(1)
							return newOpenAIImageTestHTTPResponse(request, http.StatusOK, http.Header{"Content-Type": {"image/gif"}}, data), nil
						}
						return base.RoundTrip(request)
					}
				})
				withOpenAIWebBackendAPIClientFactory(t, func(string) (*req.Client, error) { return client, nil })
				native := &accountTestImageModeUpstream{responses: []*http.Response{{StatusCode: http.StatusBadGateway, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("unexpected native format route"))}}}
				svc := &AccountTestService{accountRepo: repo, httpUpstream: native}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
				require.NoError(t, svc.TestAccountConnection(c, account.ID, model, "draw", mode, options), recorder.Body.String())
				require.Empty(t, native.requests)
				require.EqualValues(t, 1, generationCalls.Load(), "one generation POST per account test")
				events := parseAccountTestImageModeEvents(t, recorder.Body.String())
				require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_start"))
				require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
				require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
				require.Zero(t, countAccountTestImageModeEvents(events, "error"))
				event := firstAccountTestImageModeEvent(events, "image")
				decoded, mime, err := decodeAccountTestDataURL(event.ImageURL)
				require.NoError(t, err)
				require.Equal(t, data, decoded)
				require.Equal(t, expectedMIME, mime)
				require.Equal(t, mime, event.MimeType)
				require.Contains(t, collectAccountTestImageModeStatusText(events), "上游协议: "+openAIImageBackendUpstreamEndpoint)
				prompt := gjson.GetBytes(conversationBody, "messages.0.content.parts.0").String()
				if format == "svg" {
					require.Zero(t, downloads.Load())
					require.Equal(t, "auto", gjson.GetBytes(conversationBody, "model").String())
					require.NotContains(t, string(conversationBody), "picture_v2")
					require.NotContains(t, collectAccountTestImageModeText(events), "<svg", "SVG stays buffered until its validated image artifact")
				} else {
					require.EqualValues(t, 1, downloads.Load())
					require.Contains(t, prompt, "real animated GIF")
					if options.FrameCount == nil {
						require.NotContains(t, prompt, "frame_count=")
						require.NotContains(t, prompt, "frame_duration_ms=")
					} else {
						require.Contains(t, prompt, "frame_count=120")
						require.Contains(t, prompt, "frame_duration_ms=10000")
					}
				}
			})
		}
	}
}

func TestAccountTestConnectionOpenAIImageBackend(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// These subtests replace a global factory and must remain serial. The
	// shared mock transport rejects every unmatched URL instead of using the network.
	for _, mode := range []string{AccountTestModeImage, AccountTestModeImageResponses} {
		for _, test := range []struct {
			name      string
			options   AccountTestOptions
			remaining int
			blocked   bool
			status    int
			parameter string
		}{
			{name: "normalized defaults", remaining: 20},
			{name: "size and quality", options: AccountTestOptions{ImageSize: "1536x1024", Quality: "high"}, remaining: 20},
			{name: "nine remaining for one image", remaining: 9},
			{name: "jpeg rejected", options: AccountTestOptions{OutputFormat: "jpeg"}, parameter: "output_format=jpeg"},
			{name: "webp rejected", options: AccountTestOptions{OutputFormat: "webp"}, parameter: "output_format=webp"},
			{name: "local quota precheck", blocked: true},
			{name: "upstream 429", remaining: 20, status: http.StatusTooManyRequests},
		} {
			t.Run(mode+"/"+test.name, func(t *testing.T) {
				account := testAccountImageModeOAuth("free")
				account.Type, account.Status, account.Schedulable = AccountTypeWeb, StatusActive, true
				account.Credentials["access_token"] = "backend-admin-access-private"
				account.Credentials["session"] = map[string]any{"cookie_header": "session=backend-admin-cookie-private"}
				account.Extra["openai_device_id"] = "backend-admin-device-private"
				account.Extra["openai_session_id"] = "backend-admin-session-private"
				repo := &accountTestBackendImageRepo{account: account}
				reset := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
				initResponse := map[string]any{
					"type":            "conversation_detail_metadata",
					"limits_progress": []any{map[string]any{"feature_name": "image_gen", "remaining": test.remaining, "reset_after": reset}},
				}
				if test.blocked {
					initResponse["blocked_features"] = []any{map[string]any{
						"name": "image_gen", "resets_after": reset, "description": "fixture image quota exhausted",
					}}
				}
				initBody := marshalOpenAIImagesTestJSON(t, initResponse)
				client, _ := newOpenAIImageBackendSuccessClient(t, openAIImageBackendTestConversationSSE(false, "conv_backend"))
				var mu sync.Mutex
				calls := make(map[string]int)
				var prepareBody, conversationBody []byte
				client.GetTransport().WrapRoundTripFunc(func(base http.RoundTripper) req.HttpRoundTripFunc {
					return func(request *http.Request) (*http.Response, error) {
						var body []byte
						if request.Body != nil {
							var err error
							body, err = io.ReadAll(request.Body)
							if err != nil {
								return nil, err
							}
							_ = request.Body.Close()
							request.Body = io.NopCloser(bytes.NewReader(body))
						}
						mu.Lock()
						calls[request.URL.String()]++
						switch request.URL.String() {
						case openAIChatGPTConversationPrepareURL:
							prepareBody = append([]byte(nil), body...)
						case openAIChatGPTConversationURL:
							conversationBody = append([]byte(nil), body...)
						}
						mu.Unlock()
						if request.URL.String() == openAIChatGPTConversationInitURL {
							return newOpenAIImageTestHTTPResponse(request, http.StatusOK, nil, initBody), nil
						}
						if request.URL.String() == openAIChatGPTConversationURL && test.status != 0 {
							require.Equal(t, "Bearer backend-admin-access-private", request.Header.Get("Authorization"))
							require.Contains(t, request.Header.Get("Cookie"), "backend-admin-cookie-private")
							require.Equal(t, "chat-token", request.Header.Get("openai-sentinel-chat-requirements-token"))
							upstreamBody := marshalOpenAIImagesTestJSON(t, map[string]any{"error": map[string]any{
								"message": "fixture upstream rate limit", "authorization": request.Header.Get("Authorization"),
								"cookie": request.Header.Get("Cookie"), "sentinel_token": request.Header.Get("openai-sentinel-chat-requirements-token"),
							}})
							return newOpenAIImageTestHTTPResponse(request, test.status, nil, upstreamBody), nil
						}
						return base.RoundTrip(request)
					}
				})
				withOpenAIWebBackendAPIClientFactory(t, func(string) (*req.Client, error) { return client, nil })
				// Native protocol requests are captured locally too, so a route
				// regression cannot accidentally contact a public upstream.
				nativeUpstream := &accountTestImageModeUpstream{responses: []*http.Response{
					{StatusCode: http.StatusBadGateway, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("unexpected native image route"))},
				}}
				svc := &AccountTestService{accountRepo: repo, httpUpstream: nativeUpstream}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/admin/accounts/%d/test", account.ID), nil)
				err := svc.TestAccountConnection(c, account.ID, "gpt-image-2", "draw a cat", mode, test.options)
				events := parseAccountTestImageModeEvents(t, recorder.Body.String())
				require.Empty(t, nativeUpstream.requests)
				require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_start"))
				if test.parameter != "" {
					require.ErrorContains(t, err, test.parameter)
					require.Contains(t, firstAccountTestImageModeEvent(events, "error").Error, test.parameter)
					require.Empty(t, calls)
				} else if test.blocked {
					require.Error(t, err)
					var failover *UpstreamFailoverError
					require.ErrorAs(t, err, &failover)
					require.Equal(t, GatewayFailureOriginLocal, failover.Origin)
					require.Equal(t, "chatgpt_init_precheck", failover.Phase)
					require.Equal(t, GatewayFailureReason("blocked_feature"), failover.Reason)
					require.Empty(t, failover.ResponseBody)
					require.Empty(t, failover.ResponseHeaders)
					resetAt, parseErr := time.Parse(time.RFC3339, reset)
					require.NoError(t, parseErr)
					require.Equal(t, resetAt, repo.modelUntil)
					require.Equal(t, int32(1), atomic.LoadInt32(&repo.modelCalls))
					if mode == AccountTestModeImageResponses {
						require.Contains(t, collectAccountTestImageModeText(events), failover.ClientMessage)
					}
					errorEvent := firstAccountTestImageModeEvent(events, "error")
					for _, detail := range []string{"本地配额预检", "feature=image_gen", "requested=1", "remaining=0", "reset=", "reason="} {
						require.Contains(t, errorEvent.Error, detail)
					}
					require.Equal(t, failover.ClientMessage, errorEvent.Error)
					require.Nil(t, errorEvent.ErrorResponseBody)
					require.Zero(t, errorEvent.UpstreamStatusCode)
					if errorEvent.UpstreamResponseReceived != nil {
						require.False(t, *errorEvent.UpstreamResponseReceived)
					}
					require.Equal(t, 1, calls[openAIChatGPTConversationInitURL])
					require.Zero(t, calls[openAIChatGPTConversationPrepareURL])
					require.Zero(t, calls[openAIChatGPTConversationURL])
				} else if test.status != 0 {
					require.Error(t, err)
					var failover *UpstreamFailoverError
					require.ErrorAs(t, err, &failover)
					require.Equal(t, GatewayFailureOriginUpstream, failover.Origin)
					errorEvent := firstAccountTestImageModeEvent(events, "error")
					require.Equal(t, http.StatusTooManyRequests, errorEvent.UpstreamStatusCode)
					require.NotNil(t, errorEvent.UpstreamResponseReceived)
					require.True(t, *errorEvent.UpstreamResponseReceived)
					require.NotNil(t, errorEvent.ErrorResponseBody)
					require.Contains(t, *errorEvent.ErrorResponseBody, "fixture upstream rate limit")
					require.NotContains(t, *errorEvent.ErrorResponseBody, "backend-admin-access-private")
					require.NotContains(t, *errorEvent.ErrorResponseBody, "backend-admin-cookie-private")
					require.NotContains(t, *errorEvent.ErrorResponseBody, "backend-admin-device-private")
					require.NotContains(t, *errorEvent.ErrorResponseBody, "chat-token")
					require.Contains(t, *errorEvent.ErrorResponseBody, "[REDACTED]")
					for _, secret := range []string{"backend-admin-access-private", "backend-admin-cookie-private", "backend-admin-device-private", "chat-token"} {
						require.NotContains(t, recorder.Body.String(), secret)
					}
					require.False(t, errorEvent.ErrorResponseBodyTruncated)
					require.Equal(t, 1, calls[openAIChatGPTConversationURL])
				} else {
					require.NoError(t, err)
					require.Equal(t, 1, calls[openAIChatGPTConversationInitURL])
					require.Equal(t, 1, calls[openAIChatGPTConversationPrepareURL])
					require.Equal(t, 1, calls[openAIChatGPTConversationURL])
					// Images keeps its decoded prompt, while Responses receives the
					// adapter hints once. Preserve both established execution contracts.
					expectedPrompt := "draw a cat"
					if mode == AccountTestModeImageResponses {
						size, quality := test.options.ImageSize, test.options.Quality
						if size == "" {
							size = "auto"
						}
						if quality == "" {
							quality = "auto"
						}
						expectedPrompt += "\n\nImage size: " + size + "\nQuality: " + quality
					}
					require.Equal(t, expectedPrompt, gjson.GetBytes(prepareBody, "partial_query.content.parts.0").String())
					require.Equal(t, expectedPrompt, gjson.GetBytes(conversationBody, "messages.0.content.parts.0").String())
					require.Equal(t, 1, countAccountTestImageModeEvents(events, "image"))
					require.Equal(t, 1, countAccountTestImageModeEvents(events, "test_complete"))
					require.True(t, firstAccountTestImageModeEvent(events, "test_complete").Success)
					require.Zero(t, countAccountTestImageModeEvents(events, "error"))
					require.Contains(t, collectAccountTestImageModeStatusText(events), "上游协议: "+openAIImageBackendUpstreamEndpoint)
					return
				}
				require.Equal(t, 1, countAccountTestImageModeEvents(events, "error"))
				require.Zero(t, countAccountTestImageModeEvents(events, "test_complete"))
				require.Zero(t, countAccountTestImageModeEvents(events, "image"))
			})
		}
	}
}

func TestAccountTestConnectionOpenAIImageBackendActiveUnknownResetPersists(t *testing.T) {
	gin.SetMode(gin.TestMode)
	account := testAccountImageModeOAuth("free")
	account.Type = AccountTypeWeb
	now := time.Now().UTC()
	account.Extra["chatgpt_blocked_image_gen_active"] = true
	account.Extra["chatgpt_blocked_image_gen_resets_at"] = now.Add(-time.Hour).Format(time.RFC3339)
	account.Extra["chatgpt_limits_image_gen_remaining"] = 0.0
	account.Extra["chatgpt_limits_image_gen_reset_at"] = now.Add(-time.Hour).Format(time.RFC3339)
	account.Extra["chatgpt_limits_image_gen_observed_at"] = now.Add(-2 * time.Hour).Format(time.RFC3339)
	repo := &accountTestBackendImageRepo{account: account}
	gateway := &OpenAIGatewayService{accountRepo: repo, chatgptInitProbeThrottle: newAccountWriteThrottle(time.Hour)}
	svc := &AccountTestService{accountRepo: repo, openaiGatewayService: gateway}
	var initCalls atomic.Int32
	client := newOpenAIImageTestReqClient(t, func(request *http.Request) (*http.Response, error) {
		switch request.URL.String() {
		case openAIChatGPTStartURL:
			return newOpenAIImageTestHTTPResponse(request, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
		case openAIChatGPTChatRequirementsURL:
			return newOpenAIImageTestHTTPResponse(request, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
		case openAIChatGPTConversationInitURL:
			if initCalls.Add(1) == 1 {
				return newOpenAIImageTestHTTPResponse(request, http.StatusOK, nil, []byte(`{"blocked_features":[{"name":"image_gen","title":"fixture active image quota"}]}`)), nil
			}
			return newOpenAIImageTestHTTPResponse(request, http.StatusServiceUnavailable, nil, []byte(`{"error":{"message":"init fixture unavailable"}}`)), nil
		default:
			t.Fatalf("unexpected backend request: %s %s", request.Method, request.URL.String())
			return nil, fmt.Errorf("unexpected request")
		}
	})
	withOpenAIWebBackendAPIClientFactory(t, func(string) (*req.Client, error) { return client, nil })
	for _, attempt := range []string{"fresh init", "throttled init", "failed init"} {
		t.Run(attempt, func(t *testing.T) {
			if attempt == "throttled init" {
				update := []byte(fmt.Sprintf(`{"type":"conversation_detail_metadata","limits_progress":[{"feature_name":"file_upload","remaining":9,"reset_after":%q}]}`, now.Add(time.Hour).Format(time.RFC3339)))
				mergeAccountExtra(account, chatGPTLimitsProgressUpdates(update, time.Now()))
			}
			if attempt == "failed init" {
				gateway.chatgptInitProbeThrottle = newAccountWriteThrottle(time.Hour)
			}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/102/test", nil)
			err := svc.TestAccountConnection(c, account.ID, "gpt-image-2", "draw a cat", AccountTestModeImageResponses)
			var failover *UpstreamFailoverError
			require.ErrorAs(t, err, &failover)
			require.Equal(t, GatewayFailureOriginLocal, failover.Origin)
			require.Equal(t, "chatgpt_init_precheck", failover.Phase)
			require.Contains(t, failover.ClientMessage, "reset=unknown")
			require.Empty(t, failover.ResponseBody)
			events := parseAccountTestImageModeEvents(t, recorder.Body.String())
			require.Equal(t, 1, countAccountTestImageModeEvents(events, "error"))
			require.Zero(t, countAccountTestImageModeEvents(events, "test_complete"))
			errorEvent := firstAccountTestImageModeEvent(events, "error")
			require.Equal(t, failover.ClientMessage, errorEvent.Error)
			require.Nil(t, errorEvent.ErrorResponseBody)
			require.Zero(t, errorEvent.UpstreamStatusCode)
			if attempt == "failed init" {
				require.Equal(t, int32(2), initCalls.Load())
			} else {
				require.Equal(t, int32(1), initCalls.Load())
			}
			require.Zero(t, atomic.LoadInt32(&repo.modelCalls), "unknown reset must not invent a cooldown")
			value, present := account.Extra["chatgpt_blocked_image_gen_resets_at"]
			require.True(t, present)
			require.Nil(t, value)
		})
	}
}

func runAccountTestImageMode(t *testing.T, svc *AccountTestService, account *Account, downstream OpenAIImageProtocol) ([]TestEvent, error) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/1/test", nil)
	err := svc.testOpenAIImageByDownstream(c, c.Request.Context(), account, "gpt-image-2", "draw a cat", downstream)
	return parseAccountTestImageModeEvents(t, recorder.Body.String()), err
}

func accountTestImageModeResponse(contentType, body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{contentType}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func testAccountImageModeAPIKey(capabilities []any) *Account {
	credentials := map[string]any{
		"api_key":  "test-key",
		"base_url": "https://image.example.test/v1",
	}
	if capabilities != nil {
		credentials[openAIEndpointCapabilitiesCredentialKey] = capabilities
	}
	return &Account{
		ID:          101,
		Name:        "image-api-key",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: credentials,
		Concurrency: 1,
	}
}

func testAccountImageModeOAuth(planType string) *Account {
	return &Account{
		ID:       102,
		Name:     "image-oauth",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "test-token",
			"plan_type":    planType,
		},
		Extra: map[string]any{openAIOAuthWebBackendEnabledExtraKey: true},
	}
}

func parseAccountTestImageModeEvents(t *testing.T, body string) []TestEvent {
	t.Helper()
	var events []TestEvent
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event TestEvent
		require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event))
		events = append(events, event)
	}
	return events
}

func countAccountTestImageModeEvents(events []TestEvent, eventType string) int {
	count := 0
	for _, event := range events {
		if event.Type == eventType {
			count++
		}
	}
	return count
}

func firstAccountTestImageModeEvent(events []TestEvent, eventType string) TestEvent {
	for _, event := range events {
		if event.Type == eventType {
			return event
		}
	}
	return TestEvent{}
}

func collectAccountTestImageModeStatusText(events []TestEvent) string {
	var text strings.Builder
	for _, event := range events {
		if event.Type == "status" {
			text.WriteString(event.Text)
		}
	}
	return text.String()
}

func collectAccountTestImageModeText(events []TestEvent) string {
	var text strings.Builder
	for _, event := range events {
		if event.Type == "content" {
			text.WriteString(event.Text)
		}
	}
	return text.String()
}
