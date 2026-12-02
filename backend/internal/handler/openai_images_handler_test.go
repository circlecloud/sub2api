package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	_ "unsafe"
)

//go:linkname openAIWebBackendAPIClientFactoryForHandlerTest github.com/Wei-Shaw/sub2api/internal/service.openAIWebBackendAPIClientFactory
var openAIWebBackendAPIClientFactoryForHandlerTest func(proxyURL string) (*req.Client, error)

//go:linkname openAIImagesBackendAPIClientFactoryForHandlerTest github.com/Wei-Shaw/sub2api/internal/service.openAIImagesBackendAPIClientFactory
var openAIImagesBackendAPIClientFactoryForHandlerTest func(proxyURL string) (*req.Client, error)

//go:linkname newOpenAIBackendAPIClientForHandlerTest github.com/Wei-Shaw/sub2api/internal/service.newOpenAIBackendAPIClient
func newOpenAIBackendAPIClientForHandlerTest(proxyURL string) (*req.Client, error)

type openAIHandlerFireFlyBFPDeviceMinter func(context.Context, int, string, *service.FireFlySettings) (*service.FireFlyAnonymousDevice, error)

//go:linkname setFireFlyBFPDeviceMinterForHandlerTest github.com/Wei-Shaw/sub2api/internal/service.setFireFlyBFPDeviceMinterForTest
func setFireFlyBFPDeviceMinterForHandlerTest(openAIHandlerFireFlyBFPDeviceMinter) func()

type openAIHandlerFireFlyBrowserHTTPClientFactory func(string, *service.FireFlySettings) (*http.Client, error)

//go:linkname setFireFlyBrowserHTTPClientFactoryForHandlerTest github.com/Wei-Shaw/sub2api/internal/service.setFireFlyBrowserHTTPClientFactoryForTest
func setFireFlyBrowserHTTPClientFactoryForHandlerTest(openAIHandlerFireFlyBrowserHTTPClientFactory) func()

type openAIHandlerRoundTripperFunc func(*http.Request) (*http.Response, error)

func (f openAIHandlerRoundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestOpenAIImagePreparedSSEHeaderReturnsJSONError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, metadataResponse := range []bool{false, true} {
		t.Run(fmt.Sprintf("metadata=%t", metadataResponse), func(t *testing.T) {
			w, c := newOpenAIImagesHandlerTestContext(1, "/v1/images/generations", "{}")
			c.Header("Content-Type", "text/event-stream")
			require.False(t, c.Writer.Written())
			h := &OpenAIGatewayHandler{}
			if metadataResponse {
				h.errorResponseWithMetadata(c, http.StatusBadGateway, "upstream_error", "failed", "", nil)
			} else {
				h.handleStreamingAwareErrorDetails(c, http.StatusBadGateway, "upstream_error", "", "failed", "", nil, false, false)
			}
			require.Equal(t, http.StatusBadGateway, w.Code)
			require.Equal(t, "application/json; charset=utf-8", w.Result().Header.Get("Content-Type"))
			require.JSONEq(t, `{"error":{"type":"upstream_error","message":"failed"}}`, w.Body.String())
		})
	}
}

func TestOpenAIImageLocalErrorContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, path := range []string{"/v1/images/edits", "/v1/responses", "/v1/chat/completions"} {
		for _, stream := range []bool{false, true} {
			for _, status := range []int{400, 500} {
				t.Run(fmt.Sprintf("%s/stream=%t/status=%d", path, stream, status), func(t *testing.T) {
					w, c := newOpenAIImagesHandlerTestContext(1, path, "{}")
					if stream {
						c.Header("Content-Type", "text/event-stream")
						c.Writer.WriteHeaderNow()
					}
					local := &service.OpenAIImagesTextRenderError{StatusCode: status, ErrorType: "invalid_request_error", Code: "text_reference_invalid", Message: "invalid reference"}
					if status == 500 {
						local.ErrorType, local.Code = "api_error", "text_reference_render_failed"
					}
					h := &OpenAIGatewayHandler{}
					require.True(t, h.handleOpenAIImageLocalError(c, fmt.Errorf("prepare: %w", local), stream))
					require.Contains(t, w.Body.String(), local.Code)
					if !stream || path != "/v1/responses" {
						require.Contains(t, w.Body.String(), local.ErrorType)
					}
					require.Contains(t, w.Body.String(), local.Message)
					if !stream {
						require.Equal(t, status, w.Code)
						require.JSONEq(t, fmt.Sprintf(`{"error":{"type":%q,"code":%q,"message":%q}}`, local.ErrorType, local.Code, local.Message), w.Body.String())
					} else if path == "/v1/responses" {
						require.Contains(t, w.Body.String(), "event: response.failed")
						require.NotContains(t, w.Body.String(), "event: error")
					} else {
						require.Contains(t, w.Body.String(), "event: error")
					}
				})
			}
		}
	}
	for _, err := range []error{context.Canceled, fmt.Errorf("render: %w", context.Canceled)} {
		w, c := newOpenAIImagesHandlerTestContext(1, "/v1/images/edits", "{}")
		require.True(t, (&OpenAIGatewayHandler{}).handleOpenAIImageLocalError(c, err, false))
		require.False(t, c.Writer.Written())
		require.Empty(t, w.Body.String())
	}
	_, c := newOpenAIImagesHandlerTestContext(1, "/v1/images/edits", "{}")
	for _, err := range []error{nil, context.DeadlineExceeded, errors.New("upstream failure")} {
		require.False(t, (&OpenAIGatewayHandler{}).handleOpenAIImageLocalError(c, err, false))
	}
}

func TestOpenAIImageTextReferenceRouteCapture(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const imageData = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aD1sAAAAASUVORK5CYII="
	const fileData = "data:text/plain;base64,aGVsbG8="
	for _, enabled := range []bool{false, true} {
		for _, responses := range []bool{false, true} {
			t.Run(fmt.Sprintf("responses=%t/enabled=%t", responses, enabled), func(t *testing.T) {
				account := newOpenAIResponsesNativeAndImagesAPIKeyAccount(1, 1, []any{"chat_completions", "images_edits"})
				account.Extra = map[string]any{"openai_images_edits_text_as_image": enabled}
				upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, _ int64) (*http.Response, error) {
					status, body := http.StatusOK, `{"created":1710000000,"data":[{"b64_json":"aW1hZ2U=","output_format":"png"}]}`
					if req.URL.Path == "/v1/responses" {
						status, body = http.StatusInternalServerError, `{"error":{"type":"server_error","message":"native responses unavailable"}}`
					}
					return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
				}}
				h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, upstream, nil)
				h.maxAccountSwitches = 2
				originalImage, err := base64.StdEncoding.DecodeString(imageData)
				require.NoError(t, err)
				w, c := newOpenAIImagesHandlerTestContext(1, "/v1/responses", `{"model":"gpt-image-2","tools":[{"type":"image_generation"}],"input":[{"role":"user","content":[{"type":"input_text","text":"edit"},{"type":"input_image","image_url":"data:image/png;base64,`+imageData+`"},{"type":"input_file","filename":"reference.txt","file_data":"`+fileData+`"}]}]}`)
				if responses {
					h.Responses(c)
					require.Len(t, upstream.requests, 2)
					require.Equal(t, "/v1/responses", upstream.requests[0].URL.Path)
					var native map[string]any
					require.NoError(t, json.Unmarshal(upstream.bodies[0], &native))
					// Assert the file object itself, not just the presence of its name.
					content := gjson.GetBytes(upstream.bodies[0], "input.0.content").Array()
					require.Len(t, content, 3)
					require.JSONEq(t, `{"type":"input_file","filename":"reference.txt","file_data":"`+fileData+`"}`, content[2].Raw)
					require.Equal(t, "data:image/png;base64,"+imageData, content[1].Get("image_url").String())
				} else {
					var body bytes.Buffer
					writer := multipart.NewWriter(&body)
					require.NoError(t, writer.WriteField("model", "gpt-image-2"))
					require.NoError(t, writer.WriteField("prompt", "edit"))
					for _, file := range []struct {
						name, filename string
						data           []byte
					}{{"image", "source.png", originalImage}, {"file", "reference.txt", []byte("hello")}} {
						part, err := writer.CreateFormFile(file.name, file.filename)
						require.NoError(t, err)
						_, err = part.Write(file.data)
						require.NoError(t, err)
					}
					require.NoError(t, writer.Close())
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", &body)
					c.Request.Header.Set("Content-Type", writer.FormDataContentType())
					h.Images(c)
					require.Len(t, upstream.requests, 1)
				}
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				request := upstream.requests[len(upstream.requests)-1]
				require.Equal(t, "/v1/images/edits", request.URL.Path)
				require.NoError(t, request.ParseMultipartForm(8<<20))
				t.Cleanup(func() { _ = request.MultipartForm.RemoveAll() })
				require.Equal(t, "gpt-image-2-vip", request.FormValue("model"))
				originals, rendered := 0, 0
				for _, files := range request.MultipartForm.File {
					for _, file := range files {
						reader, err := file.Open()
						require.NoError(t, err)
						data, err := io.ReadAll(reader)
						require.NoError(t, err)
						require.NoError(t, reader.Close())
						if bytes.Equal(data, originalImage) {
							originals++
						}
						if strings.HasPrefix(file.Filename, "text-reference-") {
							rendered++
							_, err := png.Decode(bytes.NewReader(data))
							require.NoError(t, err)
						}
						if enabled {
							require.NotEqual(t, "reference.txt", file.Filename)
						}
					}
				}
				require.Equal(t, 1, originals)
				if enabled {
					require.Equal(t, 1, rendered)
				} else {
					require.Zero(t, rendered)
				}
			})
		}
	}
}

func configureOpenAIHandlerImageUsagePricing(t *testing.T, c *gin.Context, imagePrice1K, imagePrice2K float64) {
	t.Helper()
	apiKeyValue, ok := c.Get(string(middleware.ContextKeyAPIKey))
	require.True(t, ok)
	apiKey := apiKeyValue.(*service.APIKey)
	require.NotNil(t, apiKey.Group)
	apiKey.Group.RateMultiplier = 1.0
	apiKey.Group.ImagePrice1K = &imagePrice1K
	apiKey.Group.ImagePrice2K = &imagePrice2K
}

const openAIHandlerFireFlyInvalidSizeMessage = "Invalid image size 512x512: total minimum number of pixels in the requested resolution must be at least 655,360 (got 262,144)"

func openAIHandlerRecordedRequestBody(t *testing.T, upstream *openAIHandlerHTTPUpstreamStub, req *http.Request, index int) []byte {
	t.Helper()
	if upstream != nil && index >= 0 && index < len(upstream.bodies) && upstream.bodies[index] != nil {
		return upstream.bodies[index]
	}
	if req == nil || req.Body == nil {
		return nil
	}
	body, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	_ = req.Body.Close()
	req.Body = io.NopCloser(bytes.NewReader(body))
	return body
}

func (u *openAIHandlerHTTPUpstreamStub) requestsAccountIDsByPath(pathContains string) []int64 {
	if u == nil {
		return nil
	}
	accountIDs := make([]int64, 0)
	for i, req := range u.requests {
		if req == nil || req.URL == nil || !strings.Contains(req.URL.Path, pathContains) {
			continue
		}
		if i < len(u.accountIDs) {
			accountIDs = append(accountIDs, u.accountIDs[i])
		}
	}
	return accountIDs
}

type openAIHandlerFireFlySettingRepoStub struct {
	values map[string]string
}

func (r *openAIHandlerFireFlySettingRepoStub) Get(context.Context, string) (*service.Setting, error) {
	return nil, service.ErrSettingNotFound
}

func (r *openAIHandlerFireFlySettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	if value, ok := r.values[key]; ok {
		return value, nil
	}
	return "", service.ErrSettingNotFound
}

func (r *openAIHandlerFireFlySettingRepoStub) Set(_ context.Context, key, value string) error {
	r.values[key] = value
	return nil
}

func (r *openAIHandlerFireFlySettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := r.values[key]; ok {
			out[key] = value
		}
	}
	return out, nil
}

func (r *openAIHandlerFireFlySettingRepoStub) SetMultiple(_ context.Context, values map[string]string) error {
	for key, value := range values {
		r.values[key] = value
	}
	return nil
}

func (r *openAIHandlerFireFlySettingRepoStub) GetAll(context.Context) (map[string]string, error) {
	out := make(map[string]string, len(r.values))
	for key, value := range r.values {
		out[key] = value
	}
	return out, nil
}

func (r *openAIHandlerFireFlySettingRepoStub) Delete(_ context.Context, key string) error {
	delete(r.values, key)
	return nil
}

func TestOpenAIImages_APIKeyRouteUsesNativeImagesUpstreamAndImagesEgress(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"application/json"},
			"X-Request-Id": []string{"req_images_native"},
		},
		body: `{"created":1710000000,"data":[{"b64_json":"aGVsbG8=","revised_prompt":"draw a cat","output_format":"png"}],"usage":{"input_tokens":11,"output_tokens":22,"output_tokens_details":{"image_tokens":1}}}`,
	}
	accounts := []service.Account{{
		ID:          801,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-test-images"},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw a cat"}`)
	h.Images(c)

	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, "/v1/images/generations", upstream.lastReq.URL.Path)
	require.Equal(t, "aGVsbG8=", gjson.Get(w.Body.String(), "data.0.b64_json").String())
	require.Equal(t, 1, usageRepo.snapshot().calls)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.NotNil(t, usageRepo.snapshot().lastLog.UpstreamEndpoint)
	require.Equal(t, "/v1/images/generations", *usageRepo.snapshot().lastLog.UpstreamEndpoint)
}

func TestOpenAIImages_APIKeyEndpointCapabilitySkipsExplicitlyDisabledAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name               string
		endpoint           string
		body               string
		disabledCapability string
		enabledCapability  string
		wantUpstreamPath   string
	}{
		{
			name:               "generation",
			endpoint:           "/v1/images/generations",
			body:               `{"model":"gpt-image-2","prompt":"draw a cat"}`,
			disabledCapability: "images_edits",
			enabledCapability:  "images_generations",
			wantUpstreamPath:   "/v1/images/generations",
		},
		{
			name:               "edit",
			endpoint:           "/v1/images/edits",
			body:               `{"model":"gpt-image-2","prompt":"edit a cat","image":"https://example.com/cat.png"}`,
			disabledCapability: "images_generations",
			enabledCapability:  "images_edits",
			wantUpstreamPath:   "/v1/images/edits",
		},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			groupID := int64(8200 + i)
			disabledID := int64(8210 + i*2)
			enabledID := disabledID + 1
			upstream := &openAIHandlerHTTPUpstreamStub{
				statusCode: http.StatusOK,
				headers:    http.Header{"Content-Type": []string{"application/json"}},
				body:       `{"created":1710000000,"data":[{"b64_json":"aGVsbG8=","output_format":"png"}]}`,
			}
			accounts := []service.Account{
				{
					ID:          disabledID,
					Platform:    service.PlatformOpenAI,
					Type:        service.AccountTypeAPIKey,
					Status:      service.StatusActive,
					Schedulable: true,
					Concurrency: 1,
					Priority:    0,
					GroupIDs:    []int64{groupID},
					Credentials: map[string]any{"api_key": "sk-disabled", "openai_capabilities": []any{tc.disabledCapability}},
				},
				{
					ID:          enabledID,
					Platform:    service.PlatformOpenAI,
					Type:        service.AccountTypeAPIKey,
					Status:      service.StatusActive,
					Schedulable: true,
					Concurrency: 1,
					Priority:    10,
					GroupIDs:    []int64{groupID},
					Credentials: map[string]any{"api_key": "sk-enabled", "openai_capabilities": []any{tc.enabledCapability}},
				},
			}
			h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)

			w, c := newOpenAIImagesHandlerTestContext(groupID, tc.endpoint, tc.body)
			h.Images(c)

			require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
			require.Equal(t, enabledID, upstream.lastAccountID)
			require.NotNil(t, upstream.lastReq)
			require.Equal(t, tc.wantUpstreamPath, upstream.lastReq.URL.Path)
		})
	}
}

func TestOpenAIImages_APIKeyPoolModeRetriesSameAccountWithoutProxyPool(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9701)
	accountID := int64(970101)
	upstream := &openAIHandlerHTTPUpstreamSequenceStub{responses: []openAIHandlerHTTPUpstreamStub{
		{
			statusCode: http.StatusBadGateway,
			headers:    http.Header{"Content-Type": []string{"application/json"}},
			body:       `{"error":{"type":"server_error","message":"temporary image failure"}}`,
		},
		{
			statusCode: http.StatusOK,
			headers:    http.Header{"Content-Type": []string{"application/json"}, "X-Request-Id": []string{"req_images_pool_retry"}},
			body:       `{"created":1710000000,"data":[{"b64_json":"cG9vbC1yZXRyeQ==","revised_prompt":"draw a retry cat","output_format":"png"}],"usage":{"input_tokens":11,"output_tokens":22,"output_tokens_details":{"image_tokens":1}}}`,
		},
	}}
	accounts := []service.Account{{
		ID:          accountID,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":                      "sk-images-pool-retry",
			"pool_mode":                    true,
			"pool_mode_retry_count":        float64(1),
			"pool_mode_retry_status_codes": []any{float64(http.StatusBadGateway)},
		},
	}}
	require.Nil(t, accounts[0].Proxy)
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw a retry cat"}`)
	h.Images(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, []int64{accountID, accountID}, upstream.calls)
	require.Equal(t, "cG9vbC1yZXRyeQ==", gjson.Get(w.Body.String(), "data.0.b64_json").String())
}

func TestOpenAIImages_UpstreamErrorStreamWithoutImagesReturnsErrorAndSkipsUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"text/event-stream"},
			"X-Request-Id": []string{"req_images_upstream_error"},
		},
		body: "event: response.failed\n" +
			"data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"message\":\"empty output\"}}}\n\n" +
			"event: response.completed\n" +
			"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n" +
			"data: [DONE]\n\n",
	}
	accounts := []service.Account{{
		ID:          806,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-test-images-error"},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw a cat"}`)
	h.Images(c)

	require.Equal(t, http.StatusBadGateway, w.Code)
	require.Equal(t, "empty output", gjson.Get(w.Body.String(), "error.message").String())
	require.Equal(t, "api_error", gjson.Get(w.Body.String(), "error.type").String())
	require.Equal(t, 0, usageRepo.snapshot().calls)
}

func TestOpenAIImages_FreeOnlyGroupDowngradesSizeQualityToBackendAndImagesEgress(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct{ name, options string }{
		{"quality", `"quality":"high"`},
		{"size and quality", `"size":"1024x1024","quality":"high"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backendClient, backendCalls, pngBase64 := newOpenAIImageScopedBackendSuccessClientForHandlerTest(t)
			withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
				return backendClient, nil
			})

			groupID := int64(2)
			usageRepo := &openAIHandlerUsageLogRepoStub{}
			upstream := &openAIHandlerHTTPUpstreamStub{err: context.Canceled}
			accounts := []service.Account{{
				ID:          802,
				Platform:    service.PlatformOpenAI,
				Type:        service.AccountTypeOAuth,
				Status:      service.StatusActive,
				Schedulable: true,
				Concurrency: 1,
				GroupIDs:    []int64{groupID},
				Credentials: map[string]any{"access_token": "test-token", "plan_type": "free"},
				Extra: map[string]any{
					"openai_device_id":                 "device-123",
					"openai_session_id":                "session-123",
					"openai_oauth_web_backend_enabled": true,
				},
			}}
			h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)
			w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw a cat",`+tc.options+`,"response_format":"b64_json"}`)
			key, _ := middleware.GetAPIKeyFromContext(c)
			key.Group.Platform = service.PlatformOpenAI

			h.Images(c)

			require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
			require.GreaterOrEqual(t, backendCalls.Load(), int32(1))
			require.Nil(t, upstream.lastReq, "backend oauth images route must not hit native HTTP upstream")
			require.Equal(t, pngBase64, gjson.Get(w.Body.String(), "data.0.b64_json").String())
			usage := usageRepo.snapshot()
			require.Equal(t, 1, usage.calls)
			require.NotNil(t, usage.lastLog)
			require.NotNil(t, usage.lastLog.UpstreamEndpoint)
			require.Equal(t, "/backend-api/f/conversation", *usage.lastLog.UpstreamEndpoint)
			require.Equal(t, "high", valueOfOpenAIImagePolicyTestString(usage.lastLog.RequestedReasoningEffort))
			require.Nil(t, usage.lastLog.ReasoningEffort, "prompt-based quality does not send a structured upstream tier")
		})
	}
}

func TestOpenAIImages_FreeOnlyGroupRejectsUnsupportedNativeImageOptions(t *testing.T) {
	gin.SetMode(gin.TestMode)

	backendClient := newOpenAIImageTestReqClientForHandlerTest(t, func(req *http.Request) (*http.Response, error) {
		t.Fatalf("free-only unsupported native image parameters must not hit backend: %s %s", req.Method, req.URL.String())
		return nil, context.Canceled
	})
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
		return backendClient, nil
	})

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{err: context.Canceled}
	accounts := []service.Account{{
		ID:          812,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"access_token": "test-token", "plan_type": "free"},
		Extra: map[string]any{
			"openai_device_id":                 "device-123",
			"openai_session_id":                "session-123",
			"openai_oauth_web_backend_enabled": true,
		},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw a cat","output_format":"webp"}`)
	h.Images(c)

	require.Equalf(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())
	require.Contains(t, gjson.Get(w.Body.String(), "error.message").String(), "当前分组不支持")
	require.Nil(t, upstream.lastReq)
	require.Equal(t, 0, usageRepo.snapshot().calls)
}

func TestOpenAIImages_PaidOnlyGroupUsesNativeCodexImagesAndImagesEgress(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"application/json"},
			"X-Request-Id": []string{"req_images_responses"},
		},
		body: `{"model":"gpt-image-2","usage":{"input_tokens":3,"output_tokens":4,"output_tokens_details":{"image_tokens":1}},"data":[{"b64_json":"ZGF0YQ==","revised_prompt":"draw a dog","output_format":"png"}]}`,
	}
	accounts := []service.Account{{
		ID:          803,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"access_token": "test-token", "refresh_token": "test-refresh-token", "plan_type": "plus", "chatgpt_account_id": "acct-123"},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw a dog"}`)
	h.Images(c)

	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, "/backend-api/codex/images/generations", upstream.lastReq.URL.Path)
	require.Equal(t, "ZGF0YQ==", gjson.Get(w.Body.String(), "data.0.b64_json").String())
	require.Equal(t, 1, usageRepo.snapshot().calls)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.NotNil(t, usageRepo.snapshot().lastLog.UpstreamEndpoint)
	require.Equal(t, "/backend-api/codex/images/generations", *usageRepo.snapshot().lastLog.UpstreamEndpoint)
}

func TestOpenAIImages_RouteWritesFallbackAndRecordsUsageWhenImagesEgressFails(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"application/json"},
			"X-Request-Id": []string{"req_images_egress_fail"},
		},
		body: `{"model":"gpt-image-2","usage":{"input_tokens":5,"output_tokens":7,"output_tokens_details":{"image_tokens":1}},"data":[{"b64_json":"https://files.example.com/generated.png","revised_prompt":"draw a cat"}]}`,
	}
	accounts := []service.Account{{
		ID:          804,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"access_token": "test-token", "refresh_token": "test-refresh-token", "plan_type": "plus", "chatgpt_account_id": "acct-123"},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw a cat"}`)
	h.Images(c)

	require.Equal(t, http.StatusBadGateway, w.Code)
	require.Contains(t, w.Body.String(), "Upstream request failed")
	require.Equal(t, 1, usageRepo.snapshot().calls)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.Equal(t, "req_images_egress_fail", usageRepo.snapshot().lastLog.RequestID)
	require.Equal(t, "gpt-image-2", usageRepo.snapshot().lastLog.Model)
	require.Equal(t, 1, usageRepo.snapshot().lastLog.ImageCount)
	require.NotNil(t, usageRepo.snapshot().lastLog.UpstreamEndpoint)
	require.Equal(t, "/backend-api/codex/images/generations", *usageRepo.snapshot().lastLog.UpstreamEndpoint)
}

func TestOpenAIImages_CodexPartialErrorRecordsUsageOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"native-partial"}},
		body:       "data: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"ZGF0YQ==\"}\n\ndata: {\"type\":\"image_generation.completed\",\"b64_json\":\"ZGF0YQ==\",\"usage\":{\"input_tokens\":5,\"output_tokens\":7}}\n\ndata: {\"type\":\"error\",\"error\":{\"message\":\"failed\",\"status\":404}}\n\n",
	}
	accounts := []service.Account{{ID: 805, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Credentials: map[string]any{"access_token": "test-token", "plan_type": "plus"}}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw","stream":true,"partial_images":1}`)
	h.Images(c)
	require.Len(t, upstream.requests, 1)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Result().Header.Get("Content-Type"), "text/event-stream")
	require.Equal(t, 1, strings.Count(w.Body.String(), "event: error\n"))
	require.Contains(t, w.Body.String(), "partial_image")
	require.Contains(t, w.Body.String(), "failed")
	require.Equal(t, 1, usageRepo.snapshot().calls)
	require.Equal(t, 1, usageRepo.snapshot().lastLog.ImageCount)
	require.Equal(t, 5, usageRepo.snapshot().lastLog.InputTokens)
	require.Equal(t, 7, usageRepo.snapshot().lastLog.OutputTokens)
	require.Equal(t, "/backend-api/codex/images/generations", *usageRepo.snapshot().lastLog.UpstreamEndpoint)
}

func TestOpenAIImages_BillingEligibilityErrorHonorsEnglishAcceptLanguage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	cfg := &config.Config{RunMode: config.RunModeStandard}
	billingCache := openAIImagesBillingCacheStub{
		subscription: &service.SubscriptionCacheData{
			Status:     service.SubscriptionStatusActive,
			ExpiresAt:  time.Now().Add(time.Hour),
			DailyUsage: 0,
		},
	}
	rpmCache := &openAIImagesUserRPMCacheStub{userGroupCount: 2}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, nil, cfg, &openAIHandlerHTTPUpstreamStub{}, nil)
	cfg.RunMode = config.RunModeStandard
	h.billingCacheService.Stop()
	h.billingCacheService = service.NewBillingCacheService(billingCache, nil, nil, nil, rpmCache, nil, cfg)
	t.Cleanup(h.billingCacheService.Stop)

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw a cat"}`)
	c.Request.Header.Set("Accept-Language", "en-US,en;q=0.9")
	subscriptionGroup := &service.Group{
		ID:                   groupID,
		Name:                 "professional subscription",
		Platform:             service.PlatformOpenAI,
		Status:               service.StatusActive,
		SubscriptionType:     service.SubscriptionTypeSubscription,
		RPMLimit:             1,
		AllowImageGeneration: true,
	}
	apiKeyValue, ok := c.Get(string(middleware.ContextKeyAPIKey))
	require.True(t, ok)
	apiKey := apiKeyValue.(*service.APIKey)
	apiKey.Group = subscriptionGroup
	apiKey.GroupID = &groupID
	apiKey.User = &service.User{ID: 1}
	c.Set(string(middleware.ContextKeySubscription), &service.UserSubscription{
		UserID:    1,
		GroupID:   groupID,
		Status:    service.SubscriptionStatusActive,
		ExpiresAt: time.Now().Add(time.Hour),
		Group:     subscriptionGroup,
	})

	h.Images(c)

	require.Equal(t, http.StatusTooManyRequests, w.Code)
	require.NotEmpty(t, gjson.Get(w.Body.String(), "error.message").String())
	require.NotEmpty(t, w.Header().Get("Retry-After"))
}

func TestOpenAIImages_BillingEligibilityErrorReturnsLocalizedChineseMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	dailyLimit := 10.0
	cfg := &config.Config{RunMode: config.RunModeStandard}
	billingCache := openAIImagesBillingCacheStub{
		subscription: &service.SubscriptionCacheData{
			Status:     service.SubscriptionStatusActive,
			ExpiresAt:  time.Now().Add(time.Hour),
			DailyUsage: dailyLimit,
		},
	}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, nil, cfg, &openAIHandlerHTTPUpstreamStub{}, nil)
	cfg.RunMode = config.RunModeStandard
	h.billingCacheService.Stop()
	h.billingCacheService = service.NewBillingCacheService(billingCache, nil, nil, nil, nil, nil, cfg)
	t.Cleanup(h.billingCacheService.Stop)

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw a cat"}`)
	subscriptionGroup := &service.Group{
		ID:                   groupID,
		Name:                 "专业版订阅",
		Platform:             service.PlatformOpenAI,
		Status:               service.StatusActive,
		SubscriptionType:     service.SubscriptionTypeSubscription,
		DailyLimitUSD:        &dailyLimit,
		AllowImageGeneration: true,
	}
	apiKeyValue, ok := c.Get(string(middleware.ContextKeyAPIKey))
	require.True(t, ok)
	apiKey := apiKeyValue.(*service.APIKey)
	apiKey.Group = subscriptionGroup
	apiKey.GroupID = &groupID
	apiKey.User = &service.User{ID: 1, Balance: 0}
	windowStart := time.Now()
	subscription := &service.UserSubscription{
		ID:               1,
		UserID:           1,
		GroupID:          groupID,
		Status:           service.SubscriptionStatusActive,
		ExpiresAt:        time.Now().Add(time.Hour),
		Group:            subscriptionGroup,
		DailyUsageUSD:    dailyLimit,
		DailyWindowStart: &windowStart,
	}
	apiKey.BillingSubscriptionCandidates = []*service.UserSubscription{subscription}
	c.Set(string(middleware.ContextKeySubscription), subscription)

	h.Images(c)

	require.Equal(t, http.StatusForbidden, w.Code)
	require.Equal(t, "billing_error", gjson.Get(w.Body.String(), "error.type").String())
	require.Equal(t, "INSUFFICIENT_BALANCE", gjson.Get(w.Body.String(), "error.reason").String())
	require.Contains(t, gjson.Get(w.Body.String(), "error.message").String(), "余额不足，请充值或等待订阅额度重置")
	require.Contains(t, gjson.Get(w.Body.String(), "error.message").String(), "专业版订阅")
}

func TestOpenAIImages_RouteCapturesInboundEndpointBeforeAsyncUsageTask(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"application/json"},
			"X-Request-Id": []string{"req_images_async"},
		},
		body: `{"created":1710000000,"data":[{"b64_json":"aGVsbG8=","revised_prompt":"draw a cat","output_format":"png"}],"usage":{"input_tokens":11,"output_tokens":22,"output_tokens_details":{"image_tokens":1}}}`,
	}
	accounts := []service.Account{{
		ID:          805,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-test-images-async"},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)
	pool := service.NewUsageRecordWorkerPoolWithOptions(service.UsageRecordWorkerPoolOptions{
		WorkerCount:    1,
		QueueSize:      10,
		TaskTimeout:    time.Second,
		OverflowPolicy: "sync",
	})
	defer pool.Stop()
	h.usageRecordWorkerPool = pool

	block := make(chan struct{})
	started := make(chan struct{})
	h.submitUsageRecordTask(context.Background(), func(ctx context.Context) {
		close(started)
		<-block
	})
	<-started

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw a cat"}`)
	h.Images(c)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/chat/completions", strings.NewReader(`{}`))
	close(block)

	require.Equal(t, http.StatusOK, w.Code)
	require.Eventually(t, func() bool { return usageRepo.snapshot().calls == 1 }, time.Second, 10*time.Millisecond)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.NotNil(t, usageRepo.snapshot().lastLog.InboundEndpoint)
	require.Equal(t, "/v1/images/generations", *usageRepo.snapshot().lastLog.InboundEndpoint)
}

func TestOpenAIImagesRequestPayloadHashIncludesMultipartBody(t *testing.T) {
	parsed := &service.OpenAIImagesRequest{
		Multipart: true,
		Model:     "gpt-image-2",
		Prompt:    "edit this image",
		N:         1,
	}

	first := openAIImagesRequestPayloadHash([]byte("multipart-boundary-a-image-one"), parsed)
	second := openAIImagesRequestPayloadHash([]byte("multipart-boundary-a-image-two"), parsed)

	require.NotEmpty(t, first)
	require.NotEmpty(t, second)
	require.NotEqual(t, first, second)
}

func TestResolveOpenAIImagesNoAvailableAccountMessage_ChannelModelRestriction(t *testing.T) {
	decision := service.OpenAIAccountScheduleDecision{
		FailureReason: "channel_model_restricted",
		FailureDetail: "当前分组 订阅分组测试(5) 不支持 gpt-image-2 模型",
	}

	got := resolveOpenAIImagesNoAvailableAccountMessage(decision, service.ErrNoAvailableAccounts)

	require.Equal(t, "当前分组 订阅分组测试(5) 不支持 gpt-image-2 模型", got)
}

type openAIImagesBillingCacheStub struct {
	subscription *service.SubscriptionCacheData
}

func (s openAIImagesBillingCacheStub) GetUserBalance(ctx context.Context, userID int64) (float64, error) {
	return 0, nil
}

func (s openAIImagesBillingCacheStub) SetUserBalance(ctx context.Context, userID int64, balance float64) error {
	return nil
}

func (s openAIImagesBillingCacheStub) DeductUserBalance(ctx context.Context, userID int64, amount float64) error {
	return nil
}

func (s openAIImagesBillingCacheStub) InvalidateUserBalance(ctx context.Context, userID int64) error {
	return nil
}

func (s openAIImagesBillingCacheStub) GetSubscriptionCache(ctx context.Context, userID, groupID int64) (*service.SubscriptionCacheData, error) {
	return s.subscription, nil
}

func (s openAIImagesBillingCacheStub) SetSubscriptionCache(ctx context.Context, userID, groupID int64, data *service.SubscriptionCacheData) error {
	return nil
}

func (s openAIImagesBillingCacheStub) UpdateSubscriptionUsage(ctx context.Context, userID, groupID int64, cost float64) error {
	return nil
}

func (s openAIImagesBillingCacheStub) InvalidateSubscriptionCache(ctx context.Context, userID, groupID int64) error {
	return nil
}

func (s openAIImagesBillingCacheStub) GetAPIKeyRateLimit(ctx context.Context, keyID int64) (*service.APIKeyRateLimitCacheData, error) {
	return nil, nil
}

func (s openAIImagesBillingCacheStub) SetAPIKeyRateLimit(ctx context.Context, keyID int64, data *service.APIKeyRateLimitCacheData) error {
	return nil
}

func (s openAIImagesBillingCacheStub) UpdateAPIKeyRateLimitUsage(ctx context.Context, keyID int64, cost float64) error {
	return nil
}

func (s openAIImagesBillingCacheStub) InvalidateAPIKeyRateLimit(ctx context.Context, keyID int64) error {
	return nil
}

func (s openAIImagesBillingCacheStub) GetUserPlatformQuotaCache(ctx context.Context, userID int64, platform string) (*service.UserPlatformQuotaCacheEntry, bool, error) {
	return nil, false, nil
}

func (s openAIImagesBillingCacheStub) SetUserPlatformQuotaCache(ctx context.Context, userID int64, platform string, entry *service.UserPlatformQuotaCacheEntry, ttl time.Duration) error {
	return nil
}

func (s openAIImagesBillingCacheStub) DeleteUserPlatformQuotaCache(ctx context.Context, userID int64, platform string) error {
	return nil
}

func (s openAIImagesBillingCacheStub) IncrUserPlatformQuotaUsageCache(ctx context.Context, userID int64, platform string, cost float64, ttl time.Duration) error {
	return nil
}

func (s openAIImagesBillingCacheStub) PopDirtyUserPlatformQuotaKeys(ctx context.Context, n int) ([]service.UserPlatformQuotaKey, error) {
	return nil, nil
}

func (s openAIImagesBillingCacheStub) ReaddDirtyUserPlatformQuotaKeys(ctx context.Context, keys []service.UserPlatformQuotaKey) error {
	return nil
}

func (s openAIImagesBillingCacheStub) BatchGetUserPlatformQuotaCache(ctx context.Context, keys []service.UserPlatformQuotaKey) ([]*service.UserPlatformQuotaCacheEntry, error) {
	return nil, nil
}

type openAIImagesUserRPMCacheStub struct {
	userGroupCount int
	userCount      int
}

func (s *openAIImagesUserRPMCacheStub) IncrementUserGroupRPM(ctx context.Context, userID, groupID int64) (int, error) {
	return s.userGroupCount, nil
}

func (s *openAIImagesUserRPMCacheStub) IncrementUserRPM(ctx context.Context, userID int64) (int, error) {
	return s.userCount, nil
}

func (s *openAIImagesUserRPMCacheStub) GetUserGroupRPM(ctx context.Context, userID, groupID int64) (int, error) {
	return s.userGroupCount, nil
}

func (s *openAIImagesUserRPMCacheStub) GetUserRPM(ctx context.Context, userID int64) (int, error) {
	return s.userCount, nil
}

func newOpenAIImagesHandlerTestContext(groupID int64, path string, body string) (*httptest.ResponseRecorder, *gin.Context) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      101,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group:   &service.Group{ID: groupID, AllowImageGeneration: true},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
	return w, c
}

func newOpenAIImageSlotTestConcurrencyCache() *concurrencyCacheMock {
	return &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
	}
}

func withOpenAIWebBackendAPIClientFactoryForHandlerTest(t *testing.T, factory func(proxyURL string) (*req.Client, error)) {
	t.Helper()
	previousWeb := openAIWebBackendAPIClientFactoryForHandlerTest
	previousImages := openAIImagesBackendAPIClientFactoryForHandlerTest
	if factory == nil {
		openAIWebBackendAPIClientFactoryForHandlerTest = newOpenAIBackendAPIClientForHandlerTest
	} else {
		openAIWebBackendAPIClientFactoryForHandlerTest = factory
	}
	openAIImagesBackendAPIClientFactoryForHandlerTest = func(proxyURL string) (*req.Client, error) {
		return nil, errors.New("legacy images backend factory should not be used")
	}
	t.Cleanup(func() {
		openAIWebBackendAPIClientFactoryForHandlerTest = previousWeb
		openAIImagesBackendAPIClientFactoryForHandlerTest = previousImages
	})
}

func withOpenAIImagesBackendAPIClientFactoryForHandlerTest(t *testing.T, factory func(proxyURL string) (*req.Client, error)) {
	t.Helper()
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, factory)
}


func newOpenAIImageTestReqClientForHandlerTest(t *testing.T, handler func(req *http.Request) (*http.Response, error)) *req.Client {
	t.Helper()
	client := req.C()
	client.GetTransport().WrapRoundTripFunc(func(_ http.RoundTripper) req.HttpRoundTripFunc {
		return func(request *http.Request) (*http.Response, error) {
			return handler(request)
		}
	})
	return client
}

func newOpenAIImageTestHTTPResponseForHandlerTest(req *http.Request, status int, header http.Header, body []byte) *http.Response {
	if header == nil {
		header = make(http.Header)
	}
	if len(body) > 0 && header.Get("Content-Type") == "" {
		header.Set("Content-Type", "application/json")
	}
	return &http.Response{
		StatusCode: status,
		Header:     header,
		Body:       io.NopCloser(bytes.NewReader(body)),
		Request:    req,
	}
}
