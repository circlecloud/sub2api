package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	_ "unsafe"
)

//go:linkname openAIWebBackendAPIClientFactoryForHandlerTest github.com/Wei-Shaw/sub2api/internal/service.openAIWebBackendAPIClientFactory
var openAIWebBackendAPIClientFactoryForHandlerTest func(proxyURL string) (*req.Client, error)

//go:linkname openAIImagesBackendAPIClientFactoryForHandlerTest github.com/Wei-Shaw/sub2api/internal/service.openAIImagesBackendAPIClientFactory
var openAIImagesBackendAPIClientFactoryForHandlerTest func(proxyURL string) (*req.Client, error)

//go:linkname newOpenAIBackendAPIClientForHandlerTest github.com/Wei-Shaw/sub2api/internal/service.newOpenAIBackendAPIClient
func newOpenAIBackendAPIClientForHandlerTest(proxyURL string) (*req.Client, error)

//go:linkname openAIWebSandboxPublicHTTPClientFactoryForHandlerTest github.com/Wei-Shaw/sub2api/internal/service.openAIWebSandboxPublicHTTPClientFactory
var openAIWebSandboxPublicHTTPClientFactoryForHandlerTest func(context.Context) *http.Client

//go:linkname openAIWebSandboxTargetValidatorForHandlerTest github.com/Wei-Shaw/sub2api/internal/service.openAIWebSandboxTargetValidator
var openAIWebSandboxTargetValidatorForHandlerTest func(context.Context, *url.URL) error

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

func withTestFireFlyBrowserHTTPClient(t *testing.T, upstream *openAIHandlerHTTPUpstreamStub) {
	t.Helper()
	t.Cleanup(setFireFlyBrowserHTTPClientFactoryForHandlerTest(func(proxyURL string, _ *service.FireFlySettings) (*http.Client, error) {
		jar, err := cookiejar.New(nil)
		if err != nil {
			return nil, err
		}
		return &http.Client{
			Jar: jar,
			Transport: openAIHandlerRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				return upstream.Do(req, proxyURL, 0, 0)
			}),
		}, nil
	}))
}

func withTestFireFlyBFPDeviceMinter(t *testing.T) {
	t.Helper()
	var seq atomic.Int64
	t.Cleanup(setFireFlyBFPDeviceMinterForHandlerTest(func(ctx context.Context, usesRemaining int, proxyURL string, _ *service.FireFlySettings) (*service.FireFlyAnonymousDevice, error) {
		_ = ctx
		now := time.Now()
		n := seq.Add(1)
		return &service.FireFlyAnonymousDevice{
			FP:            fmt.Sprintf("fp-handler-firefly-test-%d", n),
			ARP:           fmt.Sprintf("arp-handler-firefly-test-%d", n),
			ForterID:      fmt.Sprintf("guest-handler-firefly-test-%d", n),
			UsesRemaining: usesRemaining,
			MintedAt:      now,
			ExpiresAt:     now.Add(time.Hour),
			ProxyURL:      strings.TrimSpace(proxyURL),
		}, nil
	}))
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

func TestOpenAIImageRoutesLocalRenderFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// U+10FFFF has no glyph in the bundled fonts and fails before HTTP forwarding.
	file := "data:text/plain;base64,9I+/vw=="
	for _, route := range []struct{ path, body string }{
		{"/v1/images/edits", `{"model":"gpt-image-2","prompt":"edit","image":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aD1sAAAAASUVORK5CYII=","file":"` + file + `"}`},
		{"/v1/responses", `{"model":"gpt-image-2","tools":[{"type":"image_generation"}],"input":[{"role":"user","content":[{"type":"input_text","text":"edit"},{"type":"input_image","image_url":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aD1sAAAAASUVORK5CYII="},{"type":"input_file","filename":"reference.txt","file_data":"` + file + `"}]}]}`},
	} {
		t.Run(route.path, func(t *testing.T) {
			account := newOpenAIResponsesNativeAndImagesAPIKeyAccount(1, 1, []any{"images_edits", "images_generations"})
			account.Extra = map[string]any{"openai_images_edits_text_as_image": true}
			upstream := &openAIHandlerHTTPUpstreamStub{}
			h := newOpenAIHandlerForImageSlotTestWithCache(t, []service.Account{account}, &config.Config{}, upstream, nil, nil)
			w, c := newOpenAIImagesHandlerTestContext(1, route.path, route.body)
			switch route.path {
			case "/v1/images/edits":
				var body bytes.Buffer
				writer := multipart.NewWriter(&body)
				require.NoError(t, writer.WriteField("model", "gpt-image-2"))
				require.NoError(t, writer.WriteField("prompt", "edit"))
				part, err := writer.CreateFormFile("image", "source.jpg")
				require.NoError(t, err)
				_, err = io.WriteString(part, newOpenAIHandlerFireFlyReferenceJPEG())
				require.NoError(t, err)
				part, err = writer.CreateFormFile("file", "reference.txt")
				require.NoError(t, err)
				text, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(file, "data:text/plain;base64,"))
				require.NoError(t, err)
				_, err = part.Write(text)
				require.NoError(t, err)
				require.NoError(t, writer.Close())
				c.Request = httptest.NewRequest(http.MethodPost, route.path, &body)
				c.Request.Header.Set("Content-Type", writer.FormDataContentType())
				h.Images(c)
			case "/v1/responses":
				h.Responses(c)
			default:
				h.ChatCompletions(c)
			}
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), "text_reference_invalid")
			require.Empty(t, upstream.requests)
			metrics := h.gatewayService.SnapshotOpenAIAccountSchedulerMetrics()
			require.Zero(t, metrics.RuntimeStatsAccountCount, "local failures must not report scheduler results")
			require.Zero(t, metrics.AccountSwitchTotal)
		})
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

func TestOpenAIImageRoutesCanceledDoesNotPenalizeAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, route := range []struct{ path, body string }{
		{"/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw"}`},
		{"/v1/responses", `{"model":"gpt-image-2","tools":[{"type":"image_generation"}],"input":"draw"}`},
		{"/v1/chat/completions", `{"model":"gpt-image-2","messages":[{"role":"user","content":"draw"}]}`},
	} {
		t.Run(route.path, func(t *testing.T) {
			account := newOpenAIResponsesNativeAndImagesAPIKeyAccount(1, 1, []any{"images_generations", "images_edits"})
			upstream := &openAIHandlerHTTPUpstreamStub{err: context.Canceled}
			cache := newOpenAIImageSlotTestConcurrencyCache()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cache.acquireAccountSlotFn = func(context.Context, int64, int, string) (bool, error) {
				cancel()
				return true, nil
			}
			h := newOpenAIHandlerForImageSlotTestWithCache(t, []service.Account{account}, &config.Config{}, upstream, nil, cache)
			w, c := newOpenAIImagesHandlerTestContext(1, route.path, route.body)
			c.Request = c.Request.WithContext(ctx)
			switch route.path {
			case "/v1/images/generations":
				h.Images(c)
			case "/v1/responses":
				h.Responses(c)
			default:
				h.ChatCompletions(c)
			}
			require.ErrorIs(t, ctx.Err(), context.Canceled)
			require.LessOrEqual(t, len(upstream.requests), 1, "cancellation must not retry")
			require.Empty(t, w.Body.String())
			metrics := h.gatewayService.SnapshotOpenAIAccountSchedulerMetrics()
			require.Zero(t, metrics.RuntimeStatsAccountCount)
			require.Zero(t, metrics.AccountSwitchTotal)
		})
	}
}

func TestOpenAIImages_RejectsUnsupportedRouteBeforeAcquiringAccountSlot(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9700)
	cache := newOpenAIImageSlotTestConcurrencyCache()
	accounts := []service.Account{newOpenAIImagesPreuploadBackendAccount(9701, groupID, true)}
	h := newOpenAIHandlerForImageSlotTestWithCache(t, accounts, &config.Config{}, nil, nil, cache)
	imageRefs := strings.TrimRight(strings.Repeat(`"https://example.com/ref.png",`, 17), ",")
	body := `{"model":"gpt-image-2","prompt":"edit these","images":[` + imageRefs + `]}`
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/images/edits", body)

	h.Images(c)

	require.NotEqual(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Zero(t, atomic.LoadInt32(&cache.releaseAccountCalled))
}

func newOpenAIHandlerFireFlySettingService(baseURL string, overrides ...map[string]string) *service.SettingService {
	values := map[string]string{
		service.SettingKeyFireFlyBaseURL:             baseURL,
		service.SettingKeyFireFlyPollAttempts:        "1",
		service.SettingKeyFireFlyPollIntervalSeconds: "1",
	}
	for _, override := range overrides {
		for key, value := range override {
			values[key] = value
		}
	}
	return service.NewSettingService(&openAIHandlerFireFlySettingRepoStub{values: values}, &config.Config{})
}

func newOpenAIHandlerFireFlyNativeSuccessUpstream(imageBytes string) *openAIHandlerHTTPUpstreamStub {
	return newOpenAIHandlerFireFlyNativeResponderUpstream(imageBytes)
}

func newOpenAIHandlerFireFlyNativeEditSuccessUpstream(imageBytes string) *openAIHandlerHTTPUpstreamStub {
	return newOpenAIHandlerFireFlyNativeResponderUpstream(imageBytes)
}

func newOpenAIHandlerFireFlyAnonymousPool(accounts []service.Account) *service.FireFlyAnonymousPool {
	pool := service.NewFireFlyAnonymousPool()
	now := time.Now()
	for _, account := range accounts {
		if account.Type != service.AccountTypeFireFly {
			continue
		}
		proxyURL := ""
		if account.Proxy != nil {
			proxyURL = account.Proxy.URL()
		}
		pool.Release(account.ID, &service.FireFlyAnonymousDevice{
			FP:            fmt.Sprintf("fp-handler-firefly-%d", account.ID),
			ARP:           fmt.Sprintf("arp-handler-firefly-%d", account.ID),
			ForterID:      fmt.Sprintf("guest-handler-firefly-%d", account.ID),
			UsesRemaining: 2,
			MintedAt:      now,
			ExpiresAt:     now.Add(time.Hour),
			ProxyURL:      proxyURL,
		}, nil)
	}
	return pool
}

func newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t *testing.T, accounts []service.Account, cfg *config.Config, httpUpstream service.HTTPUpstream, usageLogRepo service.UsageLogRepository, settingService *service.SettingService) *OpenAIGatewayHandler {
	t.Helper()
	return newOpenAIHandlerForEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, cfg, httpUpstream, usageLogRepo, settingService, newOpenAIHandlerFireFlyAnonymousPool(accounts))
}

func newOpenAIHandlerFireFlyReferenceJPEG() string {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		panic(err)
	}
	return buf.String()
}

func requireOpenAIHandlerFireFlyImageUsageLog(t *testing.T, usageRepo *openAIHandlerUsageLogRepoStub, wantImageCount, wantImageInputCount, wantFileInputCount int, wantImageSize string, wantCost float64) *service.UsageLog {
	t.Helper()
	require.Equal(t, 1, usageRepo.snapshot().calls)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	log := usageRepo.snapshot().lastLog
	require.Equal(t, wantImageCount, log.ImageCount)
	require.Equal(t, wantImageInputCount, log.ImageInputCount)
	require.Equal(t, wantFileInputCount, log.FileInputCount)
	if wantImageSize != "" {
		require.NotNil(t, log.ImageSize)
		require.Equal(t, wantImageSize, *log.ImageSize)
	}
	require.NotNil(t, log.BillingMode)
	require.Equal(t, string(service.BillingModeImage), *log.BillingMode)
	require.Zero(t, log.ImageOutputCost, "per-image usage stores totals without a token image-output component")
	require.InDelta(t, wantCost, log.TotalCost, 1e-12)
	require.InDelta(t, wantCost, log.ActualCost, 1e-12)
	require.InDelta(t, 1.0, log.RateMultiplier, 1e-12)
	return log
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

func newOpenAIHandlerFireFlyNativeResponderUpstream(imageBytes string) *openAIHandlerHTTPUpstreamStub {
	referenceJPEG := newOpenAIHandlerFireFlyReferenceJPEG()
	return &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, accountID int64) (*http.Response, error) {
		status := http.StatusOK
		contentType := "application/json"
		body := `{"access_token":"ims-token","expires_in":3600}`
		if req != nil {
			switch {
			case strings.Contains(req.URL.Path, "/v2/storage/image"):
				body = `{"id":"blob-ref","mediaType":"image/jpeg"}`
			case strings.Contains(req.URL.Path, "/v2/3p-images/generate-async"):
				status = http.StatusAccepted
				body = `{"links":{"result":{"href":"https://poll.firefly.test/result/1"}}}`
			case strings.Contains(req.URL.Host, "poll.firefly.test"):
				body = `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.firefly.test/generated.jpg"}]}`
			case strings.Contains(req.URL.Host, "cdn.firefly.test"):
				contentType = "image/jpeg"
				body = imageBytes
			case strings.Contains(req.URL.Host, "example.com"):
				contentType = "image/jpeg"
				body = referenceJPEG
			}
		}
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{contentType}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}}
}

const openAIHandlerFireFlyInvalidSizeMessage = "Invalid image size 512x512: total minimum number of pixels in the requested resolution must be at least 655,360 (got 262,144)"

func newOpenAIHandlerFireFlyInvalidSizeUpstream() *openAIHandlerHTTPUpstreamStub {
	upstream := newOpenAIHandlerFireFlyNativeResponderUpstream("unused")
	upstream.responder = func(req *http.Request, accountID int64) (*http.Response, error) {
		status := http.StatusOK
		body := `{"access_token":"ims-token","expires_in":3600}`
		if req != nil && strings.Contains(req.URL.Path, "/v2/3p-images/generate-async") {
			status = http.StatusBadRequest
			body = `{"error":{"message":"` + openAIHandlerFireFlyInvalidSizeMessage + `","type":"invalid_request_error"}}`
		}
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}
	return upstream
}

func requireOpenAIHandlerFireFlyRequestByPathContains(t *testing.T, upstream *openAIHandlerHTTPUpstreamStub, pathContains string) (*http.Request, []byte) {
	t.Helper()

	for i, req := range upstream.requests {
		if req == nil || req.URL == nil || !strings.Contains(req.URL.Path, pathContains) {
			continue
		}
		return req, openAIHandlerRecordedRequestBody(t, upstream, req, i)
	}
	require.Failf(t, "missing FireFly upstream request", "path does not contain %q", pathContains)
	return nil, nil
}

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

func requireOpenAIHandlerFireFlyNativeSubmitBody(t *testing.T, upstream *openAIHandlerHTTPUpstreamStub) []byte {
	t.Helper()
	_, body := requireOpenAIHandlerFireFlyRequestByPathContains(t, upstream, "/v2/3p-images/generate-async")
	require.NotNil(t, body)
	return body
}

func requireOpenAIHandlerFireFlyUploadRequest(t *testing.T, upstream *openAIHandlerHTTPUpstreamStub) *http.Request {
	t.Helper()
	req, _ := requireOpenAIHandlerFireFlyRequestByPathContains(t, upstream, "/v2/storage/image")
	return req
}

func requireOpenAIHandlerFireFlyRequestPathSequence(t *testing.T, upstream *openAIHandlerHTTPUpstreamStub, want []string) {
	t.Helper()
	require.NotNil(t, upstream)
	got := openAIHandlerFireFlyRequestPathSequence(upstream)
	requireOpenAIHandlerFireFlySubsequence(t, got, want)
}

func openAIHandlerFireFlyRequestPathSequence(upstream *openAIHandlerHTTPUpstreamStub) []string {
	if upstream == nil {
		return nil
	}
	paths := make([]string, 0, len(upstream.requests))
	for _, req := range upstream.requests {
		if req == nil || req.URL == nil {
			paths = append(paths, "")
			continue
		}
		paths = append(paths, req.URL.String())
	}
	return paths
}

func requireOpenAIHandlerFireFlySubsequence(t *testing.T, got, want []string) {
	t.Helper()
	next := 0
	for _, entry := range got {
		if next < len(want) && strings.Contains(entry, want[next]) {
			next++
		}
	}
	require.Equalf(t, len(want), next, "missing FireFly request subsequence %v in %v", want, got)
}

func openAIHandlerFireFlyRequestsByPathContains(upstream *openAIHandlerHTTPUpstreamStub, pathContains string) []*http.Request {
	if upstream == nil {
		return nil
	}
	requests := make([]*http.Request, 0)
	for _, req := range upstream.requests {
		if req != nil && req.URL != nil && strings.Contains(req.URL.Path, pathContains) {
			requests = append(requests, req)
		}
	}
	return requests
}

func openAIHandlerFireFlyRequestBodiesByPathContains(t *testing.T, upstream *openAIHandlerHTTPUpstreamStub, pathContains string) [][]byte {
	t.Helper()
	if upstream == nil {
		return nil
	}
	bodies := make([][]byte, 0)
	for i, req := range upstream.requests {
		if req != nil && req.URL != nil && strings.Contains(req.URL.Path, pathContains) {
			bodies = append(bodies, openAIHandlerRecordedRequestBody(t, upstream, req, i))
		}
	}
	return bodies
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

func requireOpenAIHandlerFireFlyRemoteReferenceRequest(t *testing.T, upstream *openAIHandlerHTTPUpstreamStub, rawURL string) *http.Request {
	t.Helper()
	for _, req := range upstream.requests {
		if req != nil && req.URL != nil && req.URL.String() == rawURL {
			return req
		}
	}
	require.Failf(t, "missing FireFly reference request", "url %q", rawURL)
	return nil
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

func TestOpenAIImages_FireFlyAccountRoutesGenerationsThroughFireFlyAdapter(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9901)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := newOpenAIHandlerFireFlyNativeSuccessUpstream("firefly-cat")
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(990101, groupID)}
	cfg := &config.Config{}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, cfg, upstream, usageRepo, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/images/generations", `{"model":"gpt-image-2","prompt":"a firefly cat","size":"1024x1024"}`)
	configureOpenAIHandlerImageUsagePricing(t, c, 0.12, 0.34)
	h.Images(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	requireOpenAIHandlerFireFlyRequestPathSequence(t, upstream, []string{
		"adobeid-na1.services.adobe.com/ims/check/v6/token",
		"/v2/3p-images/generate-async",
		"https://poll.firefly.test/result/1",
		"https://cdn.firefly.test/generated.jpg",
	})
	submitBody := requireOpenAIHandlerFireFlyNativeSubmitBody(t, upstream)
	require.Equal(t, "a firefly cat", gjson.GetBytes(submitBody, "prompt").String())
	require.Equal(t, "gpt-image", gjson.GetBytes(submitBody, "modelId").String())
	require.Equal(t, 1024, int(gjson.GetBytes(submitBody, "size.width").Int()))
	require.Equal(t, 1024, int(gjson.GetBytes(submitBody, "size.height").Int()))
	require.Equal(t, "ZmlyZWZseS1jYXQ=", gjson.Get(w.Body.String(), "data.0.b64_json").String())
	usageLog := requireOpenAIHandlerFireFlyImageUsageLog(t, usageRepo, 1, 0, 0, service.ImageBillingSize1K, 0.12)
	require.NotNil(t, usageLog.InboundEndpoint)
	require.Equal(t, EndpointImagesGenerations, *usageLog.InboundEndpoint)
	require.NotNil(t, usageLog.UpstreamEndpoint)
	require.Equal(t, "/v2/3p-images/generate-async", *usageLog.UpstreamEndpoint)
}

func TestOpenAIImages_FireFlyNonFailoverUpstreamErrorWritesSingleJSONBody(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9915)
	upstream := newOpenAIHandlerFireFlyInvalidSizeUpstream()
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(991501, groupID)}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, &config.Config{}, upstream, &openAIHandlerUsageLogRepoStub{}, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/images/generations", `{"model":"gpt-image-2","prompt":"small firefly image","size":"512x512"}`)
	h.Images(c)

	require.Equalf(t, http.StatusBadGateway, w.Code, "body=%s", w.Body.String())
	require.Truef(t, json.Valid(w.Body.Bytes()), "body must be one valid JSON document, got %s", w.Body.String())
	require.Equal(t, 1, strings.Count(w.Body.String(), "Upstream request failed"), "fallback error must not be duplicated")
	require.NotContains(t, w.Body.String(), openAIHandlerFireFlyInvalidSizeMessage)
	require.Equal(t, "Upstream request failed", gjson.Get(w.Body.String(), "error.message").String())
	require.Equal(t, "upstream_error", gjson.Get(w.Body.String(), "error.type").String())
}

func TestOpenAIImages_HigherPriorityFireFlySelectedForCompatibleRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9907)
	var backendCalls atomic.Int32
	backendClient := newOpenAIImageTestReqClientForHandlerTest(t, func(req *http.Request) (*http.Response, error) {
		backendCalls.Add(1)
		t.Fatalf("compatible FireFly request must prefer FireFly over Web Backend: %s %s", req.Method, req.URL.String())
		return nil, context.Canceled
	})
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
		return backendClient, nil
	})

	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := newOpenAIHandlerFireFlyNativeSuccessUpstream("firefly-preferred")
	fireFly := newOpenAIHandlerFireFlyAccount(990702, groupID)
	fireFly.Priority = -1
	webBackend := service.Account{
		ID:          990701,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"refresh_token": "refresh-token"},
		Extra: map[string]any{
			"openai_oauth_web_backend_enabled": true,
		},
	}
	accounts := []service.Account{fireFly, webBackend}
	cfg := &config.Config{}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, cfg, upstream, usageRepo, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/images/generations", `{"model":"gpt-image-2","prompt":"a compatible firefly preferred cat","size":"1024x1024"}`)
	h.Images(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	requireOpenAIHandlerFireFlyNativeSubmitBody(t, upstream)
	require.Equal(t, int32(0), backendCalls.Load())
	require.Equal(t, 1, usageRepo.snapshot().calls)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.NotNil(t, usageRepo.snapshot().lastLog.UpstreamEndpoint)
	require.Equal(t, "/v2/3p-images/generate-async", *usageRepo.snapshot().lastLog.UpstreamEndpoint)
}

func TestOpenAIImages_FireFlyAccountRoutesImageReferencesToEdits(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9902)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := newOpenAIHandlerFireFlyNativeEditSuccessUpstream("firefly-edit")
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(990201, groupID)}
	cfg := &config.Config{}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, cfg, upstream, usageRepo, newOpenAIHandlerFireFlySettingService("https://firefly.test"))

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/images/edits", `{"model":"gpt-image-2","prompt":"edit a firefly cat","image":"https://example.com/ref.png"}`)
	configureOpenAIHandlerImageUsagePricing(t, c, 0.12, 0.34)
	h.Images(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	requireOpenAIHandlerFireFlyRequestPathSequence(t, upstream, []string{
		"adobeid-na1.services.adobe.com/ims/check/v6/token",
		"https://example.com/ref.png",
		"/v2/storage/image",
		"/v2/3p-images/generate-async",
		"https://poll.firefly.test/result/1",
		"https://cdn.firefly.test/generated.jpg",
	})
	requireOpenAIHandlerFireFlyRemoteReferenceRequest(t, upstream, "https://example.com/ref.png")
	requireOpenAIHandlerFireFlyUploadRequest(t, upstream)
	submitBody := requireOpenAIHandlerFireFlyNativeSubmitBody(t, upstream)
	require.Equal(t, "edit a firefly cat", gjson.GetBytes(submitBody, "prompt").String())
	require.Equal(t, "blob-ref", gjson.GetBytes(submitBody, "referenceBlobs.0.id").String())
	require.Equal(t, "ZmlyZWZseS1lZGl0", gjson.Get(w.Body.String(), "data.0.b64_json").String())
	usageLog := requireOpenAIHandlerFireFlyImageUsageLog(t, usageRepo, 1, 1, 0, service.ImageBillingSize2K, 0.34)
	require.NotNil(t, usageLog.InboundEndpoint)
	require.Equal(t, EndpointImagesEdits, *usageLog.InboundEndpoint)
	require.NotNil(t, usageLog.UpstreamEndpoint)
	require.Equal(t, "/v2/3p-images/generate-async", *usageLog.UpstreamEndpoint)
}

func TestOpenAIImages_FireFlyRemoteImageHeaderTimeoutReturns502WithoutFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9922)
	firstAccount := newOpenAIHandlerFireFlyAccount(992201, groupID)
	firstAccount.Priority = 0
	secondAccount := newOpenAIHandlerFireFlyAccount(992202, groupID)
	secondAccount.Priority = 10
	accounts := []service.Account{firstAccount, secondAccount}
	timeoutErr := &service.UpstreamResponseHeaderTimeoutError{Timeout: 30 * time.Second, Err: context.DeadlineExceeded}
	referenceDownloads := 0
	upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, _ int64) (*http.Response, error) {
		if req != nil && req.URL.String() == "https://example.com/ref.png" {
			referenceDownloads++
			return nil, timeoutErr
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"access_token":"ims-token","expires_in":3600}`)),
			Request:    req,
		}, nil
	}}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, &config.Config{}, upstream, nil, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))
	h.maxAccountSwitches = 2

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/images/edits", `{"model":"gpt-image-2","prompt":"edit a timeout image","image":"https://example.com/ref.png"}`)
	h.Images(c)

	require.Equalf(t, http.StatusBadGateway, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "upstream_error", gjson.Get(w.Body.String(), "error.type").String())
	require.Equal(t, "upstream_timeout", gjson.Get(w.Body.String(), "error.code").String())
	require.Equal(t, 1, referenceDownloads, "typed timeout must not retry or switch accounts")
	tokenAccountIDs := upstream.requestsAccountIDsByPath("/ims/check/v6/token")
	require.Len(t, tokenAccountIDs, 1, "typed timeout must remain terminal in the Images handler")
}

func TestOpenAIImages_FireFlySubmit500RetriesSameAccountAndRecordsUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9903)
	firstAccountID := int64(990301)
	secondAccountID := int64(990302)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	submitCalls := 0
	var submitAccountIDs []int64
	upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, accountID int64) (*http.Response, error) {
		status := http.StatusOK
		contentType := "application/json"
		body := `{"access_token":"ims-token","expires_in":3600}`
		header := http.Header{"Content-Type": []string{contentType}}
		if req != nil {
			switch {
			case strings.Contains(req.URL.Path, "/v2/3p-images/generate-async"):
				submitCalls++
				submitAccountIDs = append(submitAccountIDs, accountID)
				if submitCalls == 1 {
					status = http.StatusInternalServerError
					header.Set("X-Request-Id", "req_firefly_failover_a")
					body = `{"error":{"type":"api_error","code":"runtime_error","message":"firefly temporarily unavailable"}}`
				} else {
					status = http.StatusAccepted
					header.Set("X-Request-Id", "req_firefly_failover_b")
					body = `{"links":{"result":{"href":"https://poll.firefly.test/result/failover"}}}`
				}
			case strings.Contains(req.URL.Host, "poll.firefly.test"):
				body = `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.firefly.test/failover.jpg"}]}`
			case strings.Contains(req.URL.Host, "cdn.firefly.test"):
				contentType = "image/jpeg"
				header.Set("Content-Type", contentType)
				body = "firefly-failover"
			}
		}
		return &http.Response{
			StatusCode: status,
			Header:     header,
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}}
	firstAccount := newOpenAIHandlerFireFlyAccount(firstAccountID, groupID)
	firstAccount.Priority = 0
	secondAccount := newOpenAIHandlerFireFlyAccount(secondAccountID, groupID)
	secondAccount.Priority = 10
	accounts := []service.Account{firstAccount, secondAccount}
	cfg := &config.Config{}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, cfg, upstream, usageRepo, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))
	h.maxAccountSwitches = 2

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw a firefly failover cat"}`)
	h.Images(c)

	require.Equal(t, []int64{firstAccountID, firstAccountID}, submitAccountIDs, "submit 500 retry must remain on the same account and route")
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "ZmlyZWZseS1mYWlsb3Zlcg==", gjson.Get(w.Body.String(), "data.0.b64_json").String())
	require.Equal(t, 1, usageRepo.snapshot().calls)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.NotNil(t, usageRepo.snapshot().lastLog.UpstreamEndpoint)
	require.Equal(t, "/v2/3p-images/generate-async", *usageRepo.snapshot().lastLog.UpstreamEndpoint)

	_, hasOpsFailure := c.Get(service.OpsUpstreamErrorsKey)
	require.False(t, hasOpsFailure, "a recovered same-route submit retry must not be recorded as account failover")
}

func TestOpenAIImages_FireFlySubmit503RetriesSameAccountThenSwitchesAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(99031)
	firstAccountID := int64(9903101)
	secondAccountID := int64(9903102)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	var submitAccountIDs []int64
	upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, accountID int64) (*http.Response, error) {
		status := http.StatusOK
		contentType := "application/json"
		body := `{"access_token":"ims-token","guestId":"guest","expires_in":3600}`
		if req != nil {
			switch {
			case strings.Contains(req.URL.Path, "/v2/3p-images/generate-async"):
				submitAccountIDs = append(submitAccountIDs, accountID)
				if accountID == firstAccountID {
					status = http.StatusServiceUnavailable
					body = `{"error":{"type":"server_error","code":"service_unavailable","message":"generation temporarily unavailable"}}`
				} else {
					status = http.StatusAccepted
					body = `{"links":{"result":{"href":"https://poll.firefly.test/result/account-failover"}}}`
				}
			case strings.Contains(req.URL.Host, "poll.firefly.test"):
				body = `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.firefly.test/account-failover.jpg"}]}`
			case strings.Contains(req.URL.Host, "cdn.firefly.test"):
				contentType = "image/jpeg"
				body = "firefly-account-failover"
			}
		}
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{contentType}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}}
	firstAccount := newOpenAIHandlerFireFlyAccount(firstAccountID, groupID)
	firstAccount.Priority = 0
	secondAccount := newOpenAIHandlerFireFlyAccount(secondAccountID, groupID)
	secondAccount.Priority = 10
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(
		t,
		[]service.Account{firstAccount, secondAccount},
		&config.Config{},
		upstream,
		usageRepo,
		newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"),
	)
	h.maxAccountSwitches = 2

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw after account failover"}`)
	h.Images(c)

	require.Equal(t, []int64{firstAccountID, firstAccountID, secondAccountID}, submitAccountIDs)
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "ZmlyZWZseS1hY2NvdW50LWZhaWxvdmVy", gjson.Get(w.Body.String(), "data.0.b64_json").String())
	require.Equal(t, 1, usageRepo.snapshot().calls)
}

func TestOpenAIImages_FireFlySubmitClientStatusSwitchesAccountWithoutInnerRetry(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for index, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{name: "401", status: http.StatusUnauthorized, body: `{"error":{"type":"authentication_error","code":"invalid_token","message":"Oauth token is not valid"}}`},
		{name: "429", status: http.StatusTooManyRequests, body: `{"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"rate limited on submit"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			groupID := int64(99032 + index)
			firstAccountID := int64(9903201 + index*10)
			secondAccountID := firstAccountID + 1
			var submitAccountIDs []int64
			upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, accountID int64) (*http.Response, error) {
				status := http.StatusOK
				contentType := "application/json"
				body := `{"access_token":"ims-token","guestId":"guest","expires_in":3600}`
				if req != nil {
					switch {
					case strings.Contains(req.URL.Path, "/v2/3p-images/generate-async"):
						submitAccountIDs = append(submitAccountIDs, accountID)
						if accountID == firstAccountID {
							status = tc.status
							body = tc.body
						} else {
							status = http.StatusAccepted
							body = `{"links":{"result":{"href":"https://poll.firefly.test/result/client-status-account-failover"}}}`
						}
					case strings.Contains(req.URL.Host, "poll.firefly.test"):
						body = `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.firefly.test/client-status-account-failover.jpg"}]}`
					case strings.Contains(req.URL.Host, "cdn.firefly.test"):
						contentType = "image/jpeg"
						body = "firefly-client-status-account-failover"
					}
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{contentType}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			}}
			firstAccount := newOpenAIHandlerFireFlyAccount(firstAccountID, groupID)
			firstAccount.Priority = 0
			secondAccount := newOpenAIHandlerFireFlyAccount(secondAccountID, groupID)
			secondAccount.Priority = 10
			h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(
				t,
				[]service.Account{firstAccount, secondAccount},
				&config.Config{},
				upstream,
				&openAIHandlerUsageLogRepoStub{},
				newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"),
			)
			h.maxAccountSwitches = 2
			w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw after client status failover"}`)

			h.Images(c)

			require.Equal(t, []int64{firstAccountID, secondAccountID}, submitAccountIDs, "client-status submit must skip inner retry but allow the outer account switch")
			require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
			require.Equal(t, "ZmlyZWZseS1jbGllbnQtc3RhdHVzLWFjY291bnQtZmFpbG92ZXI=", gjson.Get(w.Body.String(), "data.0.b64_json").String())
		})
	}
}

func TestOpenAIImages_FireFlyContentPolicyErrorUsesOpenAIImagesErrorFormat(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9904)
	upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, accountID int64) (*http.Response, error) {
		status := http.StatusOK
		header := http.Header{"Content-Type": []string{"application/json"}}
		body := `{"access_token":"ims-token","expires_in":3600}`
		if req != nil && strings.Contains(req.URL.Path, "/v2/3p-images/generate-async") {
			status = http.StatusBadRequest
			header.Set("X-Request-Id", "req_firefly_policy")
			body = `{"error":{"message":"content rejected by policy","code":"content_policy_violation"}}`
		}
		return &http.Response{
			StatusCode: status,
			Header:     header,
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}}
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(990401, groupID)}
	cfg := &config.Config{}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, cfg, upstream, nil, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/images/generations", `{"model":"gpt-image-2","prompt":"blocked content"}`)
	h.Images(c)

	require.Equalf(t, http.StatusBadGateway, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "upstream_error", gjson.Get(w.Body.String(), "error.type").String())
	require.False(t, gjson.Get(w.Body.String(), "error.code").Exists())
	require.Equal(t, "Upstream request failed", gjson.Get(w.Body.String(), "error.message").String())
	require.NotContains(t, w.Body.String(), "content rejected by policy")
}

func TestOpenAIImages_FireFlyUnsafePollErrorUsesContentPolicyCode(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const upstreamMessage = "The generated images appear to be unsafe. Try modifying the prompts or the seeds."
	groupID := int64(9924)
	upstream := newOpenAIHandlerFireFlyNativeResponderUpstream("unused")
	upstream.responder = func(req *http.Request, accountID int64) (*http.Response, error) {
		status := http.StatusOK
		body := `{"access_token":"ims-token","expires_in":3600}`
		if req != nil {
			switch {
			case strings.Contains(req.URL.Path, "/v2/3p-images/generate-async"):
				status = http.StatusAccepted
				body = `{"links":{"result":{"href":"https://poll.firefly.test/result/unsafe-images"}}}`
			case strings.Contains(req.URL.Host, "poll.firefly.test"):
				body = `{"status":"failed","error_code":"upstream_error","message":"` + upstreamMessage + `"}`
			}
		}
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(992401, groupID)}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, &config.Config{}, upstream, nil, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/images/generations", `{"model":"gpt-image-2","prompt":"blocked content"}`)
	h.Images(c)

	require.Equalf(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "invalid_request_error", gjson.Get(w.Body.String(), "error.type").String())
	require.Equal(t, "content_policy_violation", gjson.Get(w.Body.String(), "error.code").String())
	require.Equal(t, upstreamMessage, gjson.Get(w.Body.String(), "error.message").String())
}

func TestOpenAIImages_FireFlyProxyCredentialRedactedFromUpstreamError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9905)
	upstream := &openAIHandlerHTTPUpstreamStub{err: errors.New("proxyconnect tcp: proxy http://user:pass@127.0.0.1:8080 refused")}
	account := newOpenAIHandlerFireFlyAccount(990501, groupID)
	account.Proxy.Protocol = service.ProxyProtocolHTTP
	account.Proxy.Host = "127.0.0.1"
	account.Proxy.Port = 8080
	account.Proxy.Username = "user"
	account.Proxy.Password = "pass"
	cfg := &config.Config{}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, []service.Account{account}, cfg, upstream, nil, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw a cat"}`)
	h.Images(c)

	require.NotEqual(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	requireFireFlyProxyCredentialRedacted(t, w.Body.String())
	if rawMessage, ok := c.Get(service.OpsUpstreamErrorMessageKey); ok {
		requireFireFlyProxyCredentialRedacted(t, rawMessage)
	}
	if rawDetail, ok := c.Get(service.OpsUpstreamErrorDetailKey); ok {
		requireFireFlyProxyCredentialRedacted(t, rawDetail)
	}
	if rawEvents, ok := c.Get(service.OpsUpstreamErrorsKey); ok {
		events, ok := rawEvents.([]*service.OpsUpstreamErrorEvent)
		require.True(t, ok)
		for _, event := range events {
			requireFireFlyProxyCredentialRedacted(t, event.Message)
			requireFireFlyProxyCredentialRedacted(t, event.Detail)
			requireFireFlyProxyCredentialRedacted(t, event.UpstreamURL)
		}
	}
}

func requireFireFlyProxyCredentialRedacted(t *testing.T, value any) {
	t.Helper()
	text := ""
	if value != nil {
		text = strings.TrimSpace(fmt.Sprint(value))
	}
	require.NotContains(t, text, "user:pass")
	require.NotContains(t, text, "user@")
	require.NotContains(t, text, "user:")
	require.NotContains(t, text, ":pass")
	require.NotContains(t, text, "pass@")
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

func TestOpenAIImages_HigherPriorityAccountWinsOverStickySession(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9702)
	stickyAccountID := int64(970201)
	fallbackAccountID := int64(970202)
	accounts := []service.Account{
		{
			ID:          stickyAccountID,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    10,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"api_key": "sk-sticky-images"},
		},
		{
			ID:          fallbackAccountID,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"api_key": "sk-fallback-images"},
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	cfg.Gateway.OpenAIWS.LBTopK = 1
	stickyCache := &openAIHandlerStickyCacheStub{accountID: stickyAccountID}
	var accountAcquireAttempts atomic.Int32
	concurrencyCache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return accountAcquireAttempts.Add(1) > 1, nil
		},
		incrementAccountWaitCountFn: func(ctx context.Context, accountID int64, maxWait int) (bool, error) {
			return true, nil
		},
	}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"application/json"},
			"X-Request-Id": []string{"req_images_queue_retry"},
		},
		body: `{"created":1710000000,"data":[{"b64_json":"cmV0cmllZA==","revised_prompt":"draw a retry cat","output_format":"png"}],"usage":{"input_tokens":11,"output_tokens":22,"output_tokens_details":{"image_tokens":1}}}`,
	}
	h := newOpenAIHandlerForImageSlotTestWithCache(t, accounts, cfg, upstream, stickyCache, concurrencyCache)
	h.maxAccountSwitches = 2

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/images/generations", `{"model":"gpt-image-2","prompt":"draw a retry cat"}`)
	c.Request.Header.Set("session_id", "sticky-images-queue-full-session")
	h.Images(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, fallbackAccountID, upstream.lastAccountID)
	require.Equal(t, int32(2), accountAcquireAttempts.Load(), "the scheduler probes the highest-priority account before the handler waits for its slot")
	require.Positive(t, stickyCache.getSessionCalls)
	require.Positive(t, stickyCache.setSessionCalls)
	require.Zero(t, stickyCache.refreshCalls)
	require.Equal(t, fallbackAccountID, stickyCache.setAccountID)
	require.Equal(t, "cmV0cmllZA==", gjson.Get(w.Body.String(), "data.0.b64_json").String())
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

func TestOpenAIImages_CompositeMultipartPreservesRequestedModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(2902)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": []string{"application/json"}},
		body:       `{"data":[{"b64_json":"aGVsbG8="}]}`,
	}
	accounts := []service.Account{{
		ID: 2903, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID},
		Credentials: map[string]any{"api_key": "image-key", "model_mapping": map[string]any{"gpt-image-2": "gpt-image-1"}},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("model", "public-image"))
	require.NoError(t, writer.WriteField("prompt", "edit"))
	require.NoError(t, writer.WriteField("size", "1024x1024"))
	part, err := writer.CreateFormFile("image", "input.png")
	require.NoError(t, err)
	_, err = part.Write([]byte("image-bytes"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/images/edits", body.String())
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), service.CompositeRouteDecision{
		Matched: true, TargetPlatform: service.PlatformOpenAI, PublicModel: "public-image", UpstreamModel: "gpt-image-2",
	}))
	configureOpenAIHandlerImageUsagePricing(t, c, 0.02, 0.04)
	h.Images(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	log := requireOpenAIHandlerFireFlyImageUsageLog(t, usageRepo, 1, 1, 0, "1K", 0.02)
	require.Equal(t, "public-image", log.RequestedModel)
	require.Equal(t, "public-image", log.Model)
	routingModel, ok := service.ResolvedUpstreamModelFromContext(c.Request.Context())
	require.True(t, ok)
	require.Equal(t, "gpt-image-2", routingModel)
	require.NotNil(t, log.UpstreamModel)
	require.Equal(t, "gpt-image-1", *log.UpstreamModel)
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

func newOpenAIHandlerFireFlyAccount(accountID, groupID int64) service.Account {
	proxyID := int64(990000)
	return service.Account{
		ID:          accountID,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeFireFly,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{},
		ProxyID:     &proxyID,
		Proxy: &service.Proxy{
			ID:       proxyID,
			Protocol: service.ProxyProtocolDirect,
			Status:   service.StatusActive,
		},
	}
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

func newOpenAIHandlerForImageSlotTestWithCache(t *testing.T, accounts []service.Account, cfg *config.Config, httpUpstream service.HTTPUpstream, gatewayCache service.GatewayCache, cache *concurrencyCacheMock) *OpenAIGatewayHandler {
	t.Helper()
	if cfg == nil {
		cfg = &config.Config{}
	}
	cfg.RunMode = config.RunModeSimple
	if cache == nil {
		cache = newOpenAIImageSlotTestConcurrencyCache()
	}
	concurrencyService := service.NewConcurrencyService(cache)
	billingCacheService := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
	if httpUpstream == nil {
		httpUpstream = &openAIHandlerHTTPUpstreamStub{}
	}
	gatewayService := service.NewOpenAIGatewayService(
		openAIHandlerAccountRepoStub{accounts: accounts},
		nil,
		nil,
		nil,
		nil,
		nil,
		gatewayCache,
		cfg,
		nil,
		concurrencyService,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheService,
		httpUpstream,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
		newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"),
	)
	return NewOpenAIGatewayHandler(gatewayService, nil, concurrencyService, billingCacheService, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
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

func newOpenAIImageBackendSuccessClientForHandlerTest(t *testing.T) (*req.Client, *atomic.Int32) {
	t.Helper()
	client, calls, _ := newOpenAIImageScopedBackendSuccessClientForHandlerTest(t)
	return client, calls
}

func withOpenAIWebSandboxPublicClientForHandlerTest(t *testing.T, client *http.Client) {
	t.Helper()
	previousFactory := openAIWebSandboxPublicHTTPClientFactoryForHandlerTest
	previousValidator := openAIWebSandboxTargetValidatorForHandlerTest
	openAIWebSandboxPublicHTTPClientFactoryForHandlerTest = func(context.Context) *http.Client { return client }
	openAIWebSandboxTargetValidatorForHandlerTest = func(ctx context.Context, target *url.URL) error {
		// The production origin/host allowlist still runs; the offline fixture
		// replaces only DNS resolution for its two fixed destinations.
		switch target.Hostname() {
		case "chatgpt.com", "files.oaiusercontent.com":
			return ctx.Err()
		default:
			return errors.New("unexpected target in offline backend fixture")
		}
	}
	t.Cleanup(func() {
		openAIWebSandboxPublicHTTPClientFactoryForHandlerTest = previousFactory
		openAIWebSandboxTargetValidatorForHandlerTest = previousValidator
	})
}

func newOpenAIImageScopedBackendSuccessClientForHandlerTest(t *testing.T) (*req.Client, *atomic.Int32, string) {
	t.Helper()
	imageBytes := image.NewRGBA(image.Rect(0, 0, 2, 2))
	imageBytes.Set(0, 0, color.RGBA{R: 255, A: 255})
	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, imageBytes))
	pngBytes := encoded.Bytes()
	pngBase64 := base64.StdEncoding.EncodeToString(pngBytes)

	var calls atomic.Int32
	var userMessageID, parentMessageID string
	assistant := map[string]any{
		"id": "assistant_backend", "author": map[string]any{"role": "assistant"},
		"recipient": "image_gen.text2im", "status": "finished_successfully",
		"content": map[string]any{"content_type": "text", "parts": []any{"draw a cat"}},
	}
	tool := map[string]any{
		"id": "tool_backend", "author": map[string]any{"role": "tool", "name": "image_gen"},
		"status": "finished_successfully", "end_turn": true,
		"metadata": map[string]any{"async_task_type": "image_gen", "image_gen_title": "draw a cat"},
		"content":  map[string]any{"content_type": "multimodal_text", "parts": []any{map[string]any{"asset_pointer": "file-service://output-image"}}},
	}
	marshal := func(value any) []byte {
		result, err := json.Marshal(value)
		require.NoError(t, err)
		return result
	}
	client := newOpenAIImageTestReqClientForHandlerTest(t, func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		switch request.URL.String() {
		case "https://chatgpt.com/":
			return newOpenAIImageTestHTTPResponseForHandlerTest(request, http.StatusOK, http.Header{"Content-Type": {"text/html"}}, nil), nil
		case "https://chatgpt.com/backend-api/sentinel/chat-requirements":
			return newOpenAIImageTestHTTPResponseForHandlerTest(request, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
		case "https://chatgpt.com/backend-api/conversation/init":
			return newOpenAIImageTestHTTPResponseForHandlerTest(request, http.StatusOK, nil, []byte(`{"type":"conversation_detail_metadata","blocked_features":[],"limits_progress":[{"feature_name":"image_gen","remaining":12},{"feature_name":"file_upload","remaining":12}]}`)), nil
		case "https://chatgpt.com/backend-api/f/conversation/prepare":
			return newOpenAIImageTestHTTPResponseForHandlerTest(request, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
		case "https://chatgpt.com/backend-api/f/conversation":
			body, err := io.ReadAll(request.Body)
			require.NoError(t, err)
			userMessageID = gjson.GetBytes(body, "messages.0.id").String()
			parentMessageID = gjson.GetBytes(body, "parent_message_id").String()
			require.NotEmpty(t, userMessageID)
			require.NotEmpty(t, parentMessageID)
			var stream bytes.Buffer
			for _, event := range []map[string]any{
				{"conversation_id": "conv_backend", "parent_id": userMessageID, "current_node": "assistant_backend", "message": assistant},
				{"conversation_id": "conv_backend", "parent_id": "assistant_backend", "current_node": "tool_backend", "message": tool},
			} {
				stream.WriteString("data: ")
				stream.Write(marshal(event))
				stream.WriteString("\n\n")
			}
			stream.WriteString("data: [DONE]\n\n")
			return newOpenAIImageTestHTTPResponseForHandlerTest(request, http.StatusOK, http.Header{"Content-Type": {"text/event-stream"}}, stream.Bytes()), nil
		case "https://chatgpt.com/backend-api/conversation/conv_backend":
			require.NotEmpty(t, userMessageID)
			detail := map[string]any{
				"conversation_id": "conv_backend", "current_node": "tool_backend",
				"mapping": map[string]any{
					parentMessageID: map[string]any{"id": parentMessageID, "children": []string{userMessageID}},
					userMessageID: map[string]any{"id": userMessageID, "parent": parentMessageID, "children": []string{"assistant_backend"}, "message": map[string]any{
						"id": userMessageID, "author": map[string]any{"role": "user"}, "content": map[string]any{"content_type": "text", "parts": []string{"draw a cat"}},
					}},
					"assistant_backend": map[string]any{"id": "assistant_backend", "parent": userMessageID, "children": []string{"tool_backend"}, "message": assistant},
					"tool_backend":      map[string]any{"id": "tool_backend", "parent": "assistant_backend", "children": []string{}, "message": tool},
				},
			}
			return newOpenAIImageTestHTTPResponseForHandlerTest(request, http.StatusOK, nil, marshal(detail)), nil
		case "https://chatgpt.com/backend-api/files/output-image/download":
			return newOpenAIImageTestHTTPResponseForHandlerTest(request, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/generated.png"}`)), nil
		default:
			t.Fatalf("unexpected authenticated backend request: %s %s", request.Method, request.URL.String())
			return nil, context.Canceled
		}
	})
	publicClient := newOpenAIImageTestReqClientForHandlerTest(t, func(request *http.Request) (*http.Response, error) {
		require.Equal(t, "https://files.oaiusercontent.com/generated.png", request.URL.String())
		require.Empty(t, request.Header.Get("Authorization"))
		require.Empty(t, request.Header.Get("Cookie"))
		return newOpenAIImageTestHTTPResponseForHandlerTest(request, http.StatusOK, http.Header{"Content-Type": {"image/png"}}, pngBytes), nil
	})
	withOpenAIWebSandboxPublicClientForHandlerTest(t, publicClient.GetClient())
	return client, &calls, pngBase64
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
