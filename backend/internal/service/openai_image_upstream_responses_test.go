package service

import (
	"bytes"
	"context"
	"errors"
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
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type openAIImageResponsesContextProbeUpstream struct {
	req    *http.Request
	ctxErr error
	resp   *http.Response
}

func (u *openAIImageResponsesContextProbeUpstream) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	u.req = req
	if req != nil {
		u.ctxErr = req.Context().Err()
	}
	if req != nil && req.Body != nil {
		_, _ = io.ReadAll(req.Body)
		_ = req.Body.Close()
	}
	return u.resp, nil
}

func (u *openAIImageResponsesContextProbeUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

type openAIImageResponsesFailingWriter struct {
	header http.Header
}

func (w *openAIImageResponsesFailingWriter) Header() http.Header {
	if w.header == nil {
		w.header = http.Header{}
	}
	return w.header
}

func (w *openAIImageResponsesFailingWriter) Write([]byte) (int, error) {
	return 0, errors.New("client write failed")
}

func (w *openAIImageResponsesFailingWriter) WriteHeader(statusCode int) {}

func (w *openAIImageResponsesFailingWriter) Flush() {}

type openAIImageResponsesFailingOnSubstringWriter struct {
	header        http.Header
	failSubstring string
}

func (w *openAIImageResponsesFailingOnSubstringWriter) Header() http.Header {
	if w.header == nil {
		w.header = http.Header{}
	}
	return w.header
}

func (w *openAIImageResponsesFailingOnSubstringWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.failSubstring) {
		return 0, errors.New("client write failed")
	}
	return len(p), nil
}

func (w *openAIImageResponsesFailingOnSubstringWriter) WriteHeader(statusCode int) {}

func (w *openAIImageResponsesFailingOnSubstringWriter) Flush() {}

type openAIImageResponsesConcurrentWriteProbe struct {
	header http.Header

	mu   sync.Mutex
	body bytes.Buffer

	active              atomic.Int32
	concurrent          atomic.Bool
	returned            atomic.Bool
	writeAfterReturn    atomic.Bool
	heartbeatStarted    chan struct{}
	mainWriteStarted    chan struct{}
	releaseHeartbeat    chan struct{}
	heartbeatStartedOne sync.Once
	mainWriteStartedOne sync.Once
}

func newOpenAIImageResponsesConcurrentWriteProbe() *openAIImageResponsesConcurrentWriteProbe {
	return &openAIImageResponsesConcurrentWriteProbe{
		header:           http.Header{},
		heartbeatStarted: make(chan struct{}),
		mainWriteStarted: make(chan struct{}),
		releaseHeartbeat: make(chan struct{}),
	}
}

func (w *openAIImageResponsesConcurrentWriteProbe) enter() func() {
	if w.active.Add(1) > 1 {
		w.concurrent.Store(true)
	}
	if w.returned.Load() {
		w.writeAfterReturn.Store(true)
	}
	return func() { w.active.Add(-1) }
}

func (w *openAIImageResponsesConcurrentWriteProbe) Header() http.Header {
	return w.header
}

func (w *openAIImageResponsesConcurrentWriteProbe) Write(p []byte) (int, error) {
	leave := w.enter()
	defer leave()
	if string(p) == ":\n\n" {
		w.heartbeatStartedOne.Do(func() { close(w.heartbeatStarted) })
		<-w.releaseHeartbeat
	} else {
		w.mainWriteStartedOne.Do(func() { close(w.mainWriteStarted) })
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.body.Write(p)
}

func (w *openAIImageResponsesConcurrentWriteProbe) WriteHeader(statusCode int) {
	leave := w.enter()
	defer leave()
}

func (w *openAIImageResponsesConcurrentWriteProbe) Flush() {
	leave := w.enter()
	defer leave()
}

func (w *openAIImageResponsesConcurrentWriteProbe) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.body.String()
}

type openAIImageResponsesBlockingBody struct {
	first   []byte
	emitted bool
	closed  chan struct{}
	once    sync.Once
}

func newOpenAIImageResponsesBlockingBody(first string) *openAIImageResponsesBlockingBody {
	return &openAIImageResponsesBlockingBody{
		first:  []byte(first),
		closed: make(chan struct{}),
	}
}

func (b *openAIImageResponsesBlockingBody) Read(p []byte) (int, error) {
	if !b.emitted {
		b.emitted = true
		return copy(p, b.first), nil
	}
	<-b.closed
	return 0, io.EOF
}

func (b *openAIImageResponsesBlockingBody) Close() error {
	b.once.Do(func() { close(b.closed) })
	return nil
}

func TestBuildOpenAIResponsesImageRouteUsageFields(t *testing.T) {
	t.Setenv("SUB2API_IMAGES_MAIN_MODEL", "gpt-5.6-sol")
	t.Run("records responses main model mapping", func(t *testing.T) {
		fields := BuildOpenAIResponsesImageRouteUsageFields(context.Background(), nil, ChannelMappingResult{}, "gpt-image-2", nil, &OpenAIForwardResult{
			Model:            "gpt-image-2",
			UpstreamModel:    "gpt-image-2",
			UpstreamEndpoint: "/v1/responses",
		})

		require.Equal(t, "gpt-image-2", fields.OriginalModel)
		require.Equal(t, "gpt-image-2", fields.ChannelMappedModel)
		require.Equal(t, "gpt-image-2→gpt-5.6-sol", fields.ModelMappingChain)
	})

	t.Run("keeps non-responses upstream model", func(t *testing.T) {
		fields := BuildOpenAIResponsesImageRouteUsageFields(context.Background(), nil, ChannelMappingResult{}, "gpt-image-2", nil, &OpenAIForwardResult{
			Model:            "gpt-image-2",
			UpstreamModel:    "gpt-image-9",
			UpstreamEndpoint: "/v1/images/generations",
		})

		require.Equal(t, "gpt-image-2→gpt-image-9", fields.ModelMappingChain)
	})

	t.Run("keeps channel mapped image model in chain", func(t *testing.T) {
		fields := BuildOpenAIResponsesImageRouteUsageFields(context.Background(), nil, ChannelMappingResult{
			Mapped:             true,
			MappedModel:        "gpt-image-9",
			BillingModelSource: BillingModelSourceChannelMapped,
		}, "gpt-image-2", nil, &OpenAIForwardResult{
			Model:            "gpt-image-2",
			UpstreamModel:    "gpt-image-9",
			UpstreamEndpoint: "/v1/responses",
		})

		require.Equal(t, "gpt-image-2", fields.OriginalModel)
		require.Equal(t, "gpt-image-9", fields.ChannelMappedModel)
		require.Equal(t, BillingModelSourceChannelMapped, fields.BillingModelSource)
		require.Equal(t, "gpt-image-2→gpt-image-9→gpt-5.6-sol", fields.ModelMappingChain)
	})
}

func TestBuildOpenAIResponsesImageRouteUsageFieldsGemini(t *testing.T) {
	t.Setenv("SUB2API_IMAGES_MAIN_MODEL", "gpt-5.6-sol")
	models := []string{
		"gemini-2.5-flash-image", "gemini-2.5-flash-image-preview",
		"gemini-3-pro-image", "gemini-3-pro-image-preview",
		"gemini-3.1-flash-image", "gemini-3.1-flash-image-preview", "gemini-3.1-flash-image-vip",
	}
	for _, model := range models {
		for _, mapped := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/mapped=%t", model, mapped), func(t *testing.T) {
				requested := model
				mapping := ChannelMappingResult{BillingModelSource: BillingModelSourceUpstream}
				if mapped {
					requested = "image-alias"
					mapping.Mapped = true
					mapping.MappedModel = "gemini-2.5-flash-image"
				}
				account := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
				result := &OpenAIForwardResult{Model: requested, UpstreamModel: model, UpstreamEndpoint: "/v1/responses"}
				fields := BuildOpenAIResponsesImageRouteUsageFields(context.Background(), nil, mapping, requested, account, result)
				require.Equal(t, requested, fields.OriginalModel)
				wantMapped := requested
				if mapped {
					wantMapped = mapping.MappedModel
				}
				require.Equal(t, wantMapped, fields.ChannelMappedModel)
				require.Equal(t, mapping.BuildModelMappingChain(requested, model), fields.ModelMappingChain)
				require.Equal(t, BillingModelSourceUpstream, fields.BillingModelSource)
				require.Equal(t, model, resolveChannelUsageBillingModel(fields, result.Model, result.UpstreamModel, "gpt-5.6-sol"))
				require.Equal(t, model, result.UpstreamModel)
			})
		}
	}

	t.Run("oauth uses configured responses main model", func(t *testing.T) {
		account := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}
		fields := BuildOpenAIResponsesImageRouteUsageFields(context.Background(), nil, ChannelMappingResult{}, "gemini-2.5-flash-image", account, &OpenAIForwardResult{
			UpstreamModel: "gemini-2.5-flash-image", UpstreamEndpoint: "/v1/responses",
		})
		require.Equal(t, "gemini-2.5-flash-image→gpt-5.6-sol", fields.ModelMappingChain)
	})
}

func TestResolveOpenAIImageResponsesPassThroughModelUsesTopLevelImageModel(t *testing.T) {
	body := []byte(`{"model":"gpt-image-2","input":"draw a cat","tools":[{"type":"image_generation","model":"gpt-image-1.5","size":"1024x1024"}]}`)
	task, err := ParseOpenAIResponsesImageTask(body)
	require.NoError(t, err)

	requestModel := resolveOpenAIImageResponsesRequestModel(task, "")
	require.Equal(t, "gpt-image-2", requestModel)

	upstreamBody, _, err := buildOpenAIImageResponsesUpstreamRequest(task, requestModel, openAIImagesResponsesMainModel)
	require.NoError(t, err)
	require.Equal(t, openAIImagesResponsesMainModel, gjson.GetBytes(upstreamBody, "model").String())
	require.Equal(t, "gpt-image-2", gjson.GetBytes(upstreamBody, `tools.#(type=="image_generation").model`).String())
}

func TestResolveOpenAIImageAPIModelsSeparatesTextAndImageMappings(t *testing.T) {
	task := &OpenAIImageTask{Model: "gpt-image-2", RequestModel: "gpt-image-2"}

	require.Equal(t, "gpt-image-2", resolveOpenAIImageResponsesRequestModel(task, "gpt-5.4-mini"))
	require.Equal(t, "gpt-image-2", resolveOpenAIImageImagesRequestModel(task, "gpt-5.4-mini"))
	require.Equal(t, "gpt-image-9", resolveOpenAIImageResponsesRequestModel(task, "gpt-image-9"))
	require.Equal(t, "gpt-image-9", resolveOpenAIImageImagesRequestModel(task, "gpt-image-9"))

	textMappedAccount := &Account{Credentials: map[string]any{
		"model_mapping": map[string]any{"gpt-image-2": "gpt-5.4-mini"},
	}}
	imageMappedAccount := &Account{Credentials: map[string]any{
		"model_mapping": map[string]any{"gpt-image-2": "gpt-image-9"},
	}}
	require.Equal(t, "gpt-image-2", resolveOpenAIImageAPIUpstreamModel(textMappedAccount, "gpt-image-2"))
	require.Equal(t, "gpt-image-9", resolveOpenAIImageAPIUpstreamModel(imageMappedAccount, "gpt-image-2"))
}

func TestOpenAIImagesUpstreamErrorFromHTTPRateLimitMessage(t *testing.T) {
	t.Run("empty body uses safe rate limit fallback", func(t *testing.T) {
		header := http.Header{
			"Retry-After":  []string{"17"},
			"X-Request-Id": []string{"req_empty_429"},
		}

		upstreamErr := openAIImagesUpstreamErrorFromHTTP(http.StatusTooManyRequests, header, nil)

		require.Equal(t, http.StatusTooManyRequests, upstreamErr.StatusCode)
		require.Equal(t, "rate_limit_error", upstreamErr.ErrorType)
		require.Equal(t, "Upstream rate limit exceeded, please retry later", upstreamErr.Message)
		require.Equal(t, "req_empty_429", upstreamErr.UpstreamRequestID)
		require.Equal(t, "17", upstreamErr.ResponseHeaders.Get("Retry-After"))
	})

	t.Run("upstream message remains preferred", func(t *testing.T) {
		upstreamErr := openAIImagesUpstreamErrorFromHTTP(
			http.StatusTooManyRequests,
			nil,
			[]byte(`{"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"provider quota exhausted"}}`),
		)

		require.Equal(t, "rate_limit_error", upstreamErr.ErrorType)
		require.Equal(t, "rate_limit_exceeded", upstreamErr.Code)
		require.Equal(t, "provider quota exhausted", upstreamErr.Message)
	})
}

func TestOpenAIImagesUpstreamErrorFromSSEPayloadTokenRevokedStatus(t *testing.T) {
	payload := []byte(`{"type":"response.failed","response":{"id":"resp_revoked","status":"failed","error":{"type":"authentication_error","code":"token_revoked","message":"Encountered invalidated oauth token for user, failing request","status":401}}}`)

	upstreamErr := openAIImagesUpstreamErrorFromSSEPayload(payload)

	require.NotNil(t, upstreamErr)
	require.Equal(t, http.StatusUnauthorized, upstreamErr.StatusCode)
	require.Equal(t, "authentication_error", upstreamErr.ErrorType)
	require.Equal(t, "token_revoked", upstreamErr.Code)
	require.Equal(t, "resp_revoked", upstreamErr.UpstreamRequestID)
}

func TestExtractOpenAIImagesUpstreamErrorTokenRevokedSSEBody(t *testing.T) {
	body := []byte("data: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_revoked\",\"status\":\"failed\",\"error\":{\"type\":\"authentication_error\",\"code\":\"token_revoked\",\"message\":\"Encountered invalidated oauth token for user, failing request\",\"status\":401}}}\n\n" +
		"data: [DONE]\n\n")

	upstreamErr := extractOpenAIImagesUpstreamError(body)

	require.NotNil(t, upstreamErr)
	require.Equal(t, http.StatusUnauthorized, upstreamErr.StatusCode)
	require.Equal(t, "token_revoked", upstreamErr.Code)
}

func TestResponsesImageTerminalMarkerRequiresDelivery(t *testing.T) {
	for _, mode := range []string{"write_failure", "short_write", "event_only"} {
		t.Run(mode, func(t *testing.T) {
			var writer http.ResponseWriter = &openAIImageResponsesFailingWriter{}
			if mode == "short_write" {
				writer = codexImageShortWriter{httptest.NewRecorder()}
			}
			body := "event: error\ndata: {\"error\":{\"type\":\"invalid_request_error\",\"message\":\"policy rejected\"}}\n\n"
			if mode == "event_only" {
				writer = httptest.NewRecorder()
				body = "event: error\n"
			}
			c, _ := gin.CreateTestContext(writer)
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: codexImageTestResponse(200, body, "text/event-stream")}}
			result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Model: "gpt-image-2", Prompt: "draw", Endpoint: "/v1/responses", Stream: true}, "")
			require.NotNil(t, result)
			require.False(t, OpenAIImageStreamErrorCommunicated(c))
			if mode == "event_only" {
				require.Error(t, err)
			} else {
				require.True(t, result.ClientDisconnected)
			}
		})
	}
}

func TestForwardOpenAIImageToResponses_RequestAndOutputSizes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, account := range []*Account{testOpenAIImageResponsesAPIKeyAccount(), testOpenAIImageResponsesOAuthAccount()} {
		for _, size := range []string{"", "auto", "1024x1024"} {
			for _, mode := range []string{"json", "sse", "sse-incomplete"} {
				t.Run(account.Type+"/"+size+"/"+mode, func(t *testing.T) {
					image := encodeOpenAIImageTestWebPVP8X(3072, 2048)
					item := fmt.Sprintf(`{"type":"image_generation_call","id":"img","result":%q,"size":"1024x1024"}`, image)
					payload := fmt.Sprintf(`{"id":"resp","output":[%s],"usage":{"input_tokens":10,"output_tokens":20}}`, item)
					contentType := "application/json"
					if mode != "json" {
						payload = "data: {\"type\":\"response.image_generation_call.partial_image\",\"item_id\":\"img\",\"partial_image_b64\":\"preview\"}\n\n" + fmt.Sprintf("data: {\"type\":\"response.output_item.done\",\"item\":%s}\n\n", item)
						if mode == "sse" {
							payload += fmt.Sprintf("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp\",\"output\":[%s],\"usage\":{\"input_tokens\":10,\"output_tokens\":20}}}\n\ndata: [DONE]\n\n", item)
						}
						contentType = "text/event-stream"
					}
					svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(payload))}}}
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
					task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Model: "gpt-image-2", Prompt: "draw", Endpoint: "/v1/responses", Size: size, Stream: mode != "json"}
					result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, account, task, "")
					if mode == "sse-incomplete" {
						require.Error(t, err)
					} else {
						require.NoError(t, err)
					}
					require.NotNil(t, result)
					require.Equal(t, size, result.ImageInputSize)
					require.Equal(t, []string{"3072x2048"}, result.ImageOutputSizes)
					require.Equal(t, 1, result.ImageCount)
					forward := openAIImageResultToForwardResult(task, result)
					ApplyOpenAIImageBillingResolution(forward)
					ApplyOpenAIImageBillingResolution(forward)
					require.Equal(t, size, forward.ImageInputSize)
					require.Equal(t, "3072x2048", forward.ImageOutputSize)
					require.Equal(t, ImageBillingSize4K, forward.ImageSize)
				})
			}
		}
	}
}

func TestForwardOpenAIImageToResponses_OutputMetadataIsPerImage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	payload := `{"tools":[{"type":"image_generation","size":"4096x4096"}],"output":[{"id":"unknown","type":"image_generation_call","result":"invalid-first"},{"id":"known","type":"image_generation_call","result":"invalid-second","size":"1536x1024"},{"id":"unknown-last","type":"image_generation_call","result":"invalid-third"}]}`
	svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(payload))}}}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Model: "gpt-image-2", Prompt: "draw", Size: "1024x1024"}
	result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), task, "")
	require.NoError(t, err)
	require.Equal(t, 3, result.ImageCount)
	require.Equal(t, []string{"", "1536x1024", ""}, result.ImageOutputSizes)
	forward := openAIImageResultToForwardResult(task, result)
	ApplyOpenAIImageBillingResolution(forward)
	require.Equal(t, "1024x1024", forward.ImageInputSize)
	require.Equal(t, "1536x1024", forward.ImageOutputSize)
	require.Equal(t, map[string]int{"2K": 1}, forward.ImageSizeBreakdown)
}

func TestForwardOpenAIImageToResponses_PreservesOutputAfterReadError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, account := range []*Account{testOpenAIImageResponsesAPIKeyAccount(), testOpenAIImageResponsesOAuthAccount()} {
		for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolChatCompletions} {
			t.Run(string(downstream)+"/"+account.Type, func(t *testing.T) {
				payload := fmt.Sprintf("data: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"img\",\"type\":\"image_generation_call\",\"result\":%q},\"usage\":{\"input_tokens\":10,\"output_tokens\":20}}\n\n", encodeOpenAIImageTestWebPVP8X(1536, 1024))
				svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(io.MultiReader(strings.NewReader(payload), iotest.ErrReader(io.ErrUnexpectedEOF)))}}}
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, nil)
				task := &OpenAIImageTask{Downstream: downstream, Model: "gpt-image-2", Prompt: "draw", Stream: true}
				result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, account, task, "")
				require.ErrorIs(t, err, io.ErrUnexpectedEOF)
				require.NotNil(t, result)
				require.Equal(t, 1, result.ImageCount)
				require.Empty(t, result.ImageInputSize)
				require.True(t, result.imageInputSizeCaptured)
				require.Equal(t, []string{"1536x1024"}, result.ImageOutputSizes)
				require.Equal(t, 10, result.Usage.InputTokens)
				require.Equal(t, 20, result.Usage.OutputTokens)
			})
		}
	}
}

func TestForwardOpenAIImageToResponses_PreservesOutputAfterLateError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, terminal := range []string{
		`{"type":"error","error":{"type":"server_error","message":"late failure"}}`,
		`{"type":"response.failed","response":{"status":"failed","error":{"type":"server_error","message":"late failure"}}}`,
	} {
		for _, contentType := range []string{"text/event-stream", "application/json"} {
			t.Run(contentType+"/"+terminal, func(t *testing.T) {
				payload := fmt.Sprintf("data: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"img\",\"type\":\"image_generation_call\",\"result\":%q},\"usage\":{\"input_tokens\":10,\"output_tokens\":20}}\n\ndata: %s\n\n", encodeOpenAIImageTestWebPVP8X(1536, 1024), terminal)
				svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(payload))}}}
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, nil)
				task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Size: "auto"}
				result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), task, "")
				require.ErrorContains(t, err, "late failure")
				require.NotNil(t, result)
				require.Equal(t, 1, result.ImageCount)
				require.Equal(t, "auto", result.ImageInputSize)
				require.Equal(t, []string{"1536x1024"}, result.ImageOutputSizes)
				require.Equal(t, 10, result.Usage.InputTokens)
				require.Equal(t, 20, result.Usage.OutputTokens)
			})
		}
	}
}

func TestForwardOpenAIImageToResponses_OAuthWireRequirements(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, oauth := range []bool{false, true} {
		for _, store := range []string{"", `,"store":true`, `,"store":false`} {
			for _, stream := range []string{"", `,"stream":false`, `,"stream":true`} {
				for _, instructions := range []string{"", `,"instructions":null`, `,"instructions":""`, `,"instructions":"Draw precisely."`} {
					t.Run(fmt.Sprintf("oauth=%t/store=%s/stream=%s/instructions=%s", oauth, store, stream, instructions), func(t *testing.T) {
						body := []byte(`{"model":"gpt-image-2","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"draw a cat"},{"type":"input_image","image_url":"data:image/png;base64,aGVsbG8="}]}],"tools":[{"type":"function","name":"audit","parameters":{"type":"object","properties":{}}},{"type":"image_generation","model":"gpt-image-2","quality":"high"}],"tool_choice":{"type":"image_generation"}` + store + stream + instructions + `}`)
						task := &OpenAIImageTask{
							Downstream: OpenAIImageProtocolResponses,
							Model:      "gpt-image-2",
							Prompt:     "draw a cat",
							Endpoint:   openAIImagesGenerationsEndpoint,
							Body:       append([]byte(nil), body...),
							N:          1,
							Stream:     gjson.GetBytes(body, "stream").Bool(),
						}
						task.normalize()
						originalTask := *task
						account := testOpenAIImageResponsesAPIKeyAccount()
						if oauth {
							account = testOpenAIImageResponsesOAuthAccount()
						}
						upstream := &httpUpstreamRecorder{resp: &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": {"text/event-stream"}},
							Body:       io.NopCloser(strings.NewReader("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_image\",\"output\":[{\"type\":\"image_generation_call\",\"result\":\"aGVsbG8=\",\"output_format\":\"png\"}]}}\n\ndata: [DONE]\n\n")),
						}}
						svc := &OpenAIGatewayService{httpUpstream: upstream}
						rec := httptest.NewRecorder()
						c, _ := gin.CreateTestContext(rec)
						c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))

						result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, account, task, "gpt-image-9")
						require.NoError(t, err)
						require.NotNil(t, result)
						require.Equal(t, 1, result.ImageCount)
						require.Equal(t, originalTask, *task)
						require.Equal(t, body, task.Body)
						if oauth {
							require.Equal(t, gjson.False, gjson.GetBytes(upstream.lastBody, "store").Type)
							require.Equal(t, gjson.True, gjson.GetBytes(upstream.lastBody, "stream").Type)
							require.Equal(t, gjson.String, gjson.GetBytes(upstream.lastBody, "instructions").Type)
							require.Equal(t, gjson.GetBytes(body, "instructions").String(), gjson.GetBytes(upstream.lastBody, "instructions").String())
						} else {
							for _, field := range []string{"store", "stream", "instructions"} {
								require.Equal(t, gjson.GetBytes(body, field).Raw, gjson.GetBytes(upstream.lastBody, field).Raw, field)
							}
						}
						require.Equal(t, svc.resolveOpenAIImageResponsesMainModelForUpstream(context.Background(), "gpt-image-9"), gjson.GetBytes(upstream.lastBody, "model").String())
						require.Equal(t, "gpt-image-9", gjson.GetBytes(upstream.lastBody, "tools.1.model").String())
						for _, field := range []string{"input", "tools.0", "tools.1.type", "tools.1.quality", "tool_choice"} {
							require.JSONEq(t, gjson.GetBytes(body, field).Raw, gjson.GetBytes(upstream.lastBody, field).Raw, field)
						}
						if task.Stream {
							require.Contains(t, rec.Body.String(), "response.completed")
						} else {
							require.Empty(t, rec.Body.String())
						}
					})
				}
			}
		}
	}
}

func TestForwardOpenAIImageToResponses(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("rejects nil task context account", func(t *testing.T) {
		svc := &OpenAIGatewayService{}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(nil))
		account := testOpenAIImageResponsesAPIKeyAccount()
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, account, nil, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "image task is required")

		result, err = svc.ForwardOpenAIImageToResponses(context.Background(), nil, account, task, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "request context is required")

		result, err = svc.ForwardOpenAIImageToResponses(context.Background(), c, nil, task, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "requires an openai api key account or paid openai oauth responses route")

		result, err = (&OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{}}).ForwardOpenAIImageToResponses(nil, c, account, task, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "upstream context is required")
	})

	t.Run("rejects backend-routed oauth account", func(t *testing.T) {
		svc := &OpenAIGatewayService{}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageBackendAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "backend-routed openai oauth image account")
	})

	t.Run("records input file count on result", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Request-Id": []string{"req_file_count"},
			},
			Body: io.NopCloser(strings.NewReader(`{"id":"resp_file_count","model":"gpt-image-2","usage":{"input_tokens":5,"output_tokens":9,"output_tokens_details":{"image_tokens":4}},"output":[{"type":"image_generation_call","result":"aGVsbG8=","output_format":"png"}]}`)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw from spec",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
			referenceInputs: []openAIReferenceInput{
				{FieldName: "file", Value: "https://example.com/spec.pdf", FileName: "spec.pdf"},
				{FieldName: "file", Value: "https://example.com/spec.pdf", FileName: "spec-copy.pdf"},
			},
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, 0, result.ImageInputCount)
		require.Equal(t, 1, result.FileInputCount)
	})

	t.Run("images downstream success with sse upstream", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_sse"},
			},
			Body: io.NopCloser(strings.NewReader(
				"data: {\"type\":\"response.created\",\"response\":{\"created_at\":1710000001,\"tools\":[{\"type\":\"image_generation\",\"model\":\"gpt-image-9\",\"background\":\"transparent\",\"output_format\":\"webp\",\"quality\":\"high\",\"size\":\"1536x1024\"}]}}\n\n" +
					"data: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"img_1\",\"type\":\"image_generation_call\",\"result\":\"aGVsbG8=\",\"revised_prompt\":\"draw a cat\",\"output_format\":\"webp\"},\"usage\":{\"input_tokens\":11,\"output_tokens\":22,\"output_tokens_details\":{\"image_tokens\":7}}}\n\n" +
					"data: {\"type\":\"response.completed\",\"response\":{\"created_at\":1710000001,\"usage\":{\"input_tokens\":11,\"output_tokens\":22,\"output_tokens_details\":{\"image_tokens\":7}},\"tool_usage\":{\"image_gen\":{\"images\":1}},\"tools\":[{\"type\":\"image_generation\",\"model\":\"gpt-image-9\",\"background\":\"transparent\",\"output_format\":\"webp\",\"quality\":\"high\",\"size\":\"1536x1024\"}],\"output\":[{\"type\":\"image_generation_call\",\"result\":\"aGVsbG8=\",\"revised_prompt\":\"draw a cat\",\"output_format\":\"webp\"}]}}\n\n" +
					"data: [DONE]\n\n",
			)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream:       OpenAIImageProtocolImages,
			Model:            "gpt-image-2",
			Prompt:           "draw a cat",
			Endpoint:         openAIImagesGenerationsEndpoint,
			Size:             "1024x1024",
			ExplicitSize:     true,
			Quality:          "high",
			HasNativeOptions: true,
			N:                1,
		}, "gpt-image-9")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.NotNil(t, upstream.lastReq)
		require.Equal(t, "application/json", upstream.lastReq.Header.Get("Content-Type"))
		require.Equal(t, "text/event-stream", upstream.lastReq.Header.Get("Accept"))
		require.Equal(t, http.MethodPost, upstream.lastReq.Method)
		require.True(t, gjson.GetBytes(upstream.lastBody, "stream").Bool())
		require.Equal(t, openAIImagesResponsesMainModel, gjson.GetBytes(upstream.lastBody, "model").String())
		require.Equal(t, "image_generation", gjson.GetBytes(upstream.lastBody, "tool_choice.type").String())
		require.Equal(t, "image_generation", gjson.GetBytes(upstream.lastBody, "tools.0.type").String())
		require.Equal(t, "gpt-image-9", gjson.GetBytes(upstream.lastBody, "tools.0.model").String())
		require.Equal(t, "draw a cat", gjson.GetBytes(upstream.lastBody, "input.0.content.0.text").String())
		require.Empty(t, rec.Body.String())
		require.Equal(t, "req_sse", result.RequestID)
		require.Equal(t, OpenAIImageProtocolResponses, result.UpstreamProtocol)
		require.Equal(t, "/v1/responses", result.UpstreamEndpoint)
		require.Equal(t, "gpt-image-2", result.Model)
		require.Equal(t, "gpt-image-9", result.UpstreamModel)
		require.Equal(t, OpenAIUsage{InputTokens: 11, OutputTokens: 22, TextInputTokens: 11, TextOutputTokens: 15, ImageOutputTokens: 7}, result.Usage)
		require.Equal(t, 1, result.ImageCount)
		require.Equal(t, "1K", result.ImageSize)
		require.Equal(t, "1024x1024", result.ImageInputSize)
		require.Empty(t, result.ImageOutputSizes) // Tool configuration is not output-item metadata.
		require.NotNil(t, result.ReasoningEffort)
		require.Equal(t, "high", *result.ReasoningEffort)
		require.NotNil(t, result.FirstTokenMs)
		require.GreaterOrEqual(t, *result.FirstTokenMs, 0)
		require.GreaterOrEqual(t, result.Duration, time.Duration(0))
		require.Len(t, result.Images, 1)
		require.Equal(t, "aGVsbG8=", result.Images[0].B64JSON)
		require.Equal(t, "draw a cat", result.Images[0].RevisedPrompt)
		require.Equal(t, "webp", result.Images[0].OutputFormat)
		require.Equal(t, "image/webp", result.Images[0].MIMEType)
		require.Equal(t, "req_sse", result.ResponseHeaders.Get("X-Request-Id"))
		upstream.resp.Header.Set("X-Request-Id", "mutated")
		require.Equal(t, "req_sse", result.ResponseHeaders.Get("X-Request-Id"))
	})

	t.Run("http token revoked returns failover", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusUnauthorized,
			Header: http.Header{
				"Content-Type": []string{"text/plain"},
				"X-Request-Id": []string{"req_http_token_revoked"},
			},
			Body: io.NopCloser(strings.NewReader("Encountered invalidated oauth token for user, failing request")),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream:       OpenAIImageProtocolImages,
			Model:            "gpt-image-2",
			Prompt:           "draw a cat",
			Endpoint:         openAIImagesGenerationsEndpoint,
			HasNativeOptions: true,
			N:                1,
		}, "gpt-image-2")

		require.Nil(t, result)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusUnauthorized, failoverErr.StatusCode)
		require.Contains(t, string(failoverErr.ResponseBody), "invalidated oauth token")
	})

	t.Run("sse response failed token revoked is forwarded through done", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		failedEvent := "event: response.failed\n" +
			"data: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_revoked\",\"status\":\"failed\",\"error\":{\"type\":\"authentication_error\",\"code\":\"token_revoked\",\"message\":\"Encountered invalidated oauth token for user, failing request\",\"status\":401}}}\n\n"
		doneEvent := "data: [DONE]\n\n"
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_sse_token_revoked"},
			},
			Body: io.NopCloser(strings.NewReader(failedEvent + doneEvent)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       []byte(`{"model":"gpt-image-2","stream":true}`),
			N:          1,
			Stream:     true,
		}, "gpt-image-2")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.True(t, result.UpstreamError)
		require.True(t, result.StreamCompleted)
		require.Equal(t, OpenAIImageStreamEndReasonUpstreamError, result.StreamEndReason)
		require.Equal(t, failedEvent+doneEvent, rec.Body.String())
		v, ok := c.Get(OpsUpstreamErrorsKey)
		require.True(t, ok)
		events, ok := v.([]*OpsUpstreamErrorEvent)
		require.True(t, ok)
		require.Len(t, events, 1)
		require.Contains(t, events[0].Message, "invalidated oauth token")
		require.Equal(t, http.StatusOK, events[0].UpstreamStatusCode)
	})

	t.Run("streaming responses forwards raw image lifecycle to responses downstream", func(t *testing.T) {
		for _, downstream := range []OpenAIImageProtocol{
			OpenAIImageProtocolResponses,
		} {
			t.Run(string(downstream), func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

				upstream := &httpUpstreamRecorder{resp: &http.Response{
					StatusCode: http.StatusOK,
					Header: http.Header{
						"Content-Type": []string{"text/event-stream"},
						"X-Request-Id": []string{"req_partial_progress"},
					},
					Body: io.NopCloser(strings.NewReader(
						"event: response.created\n" +
							"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_partial\",\"model\":\"gpt-image-2\",\"output\":[],\"status\":\"in_progress\"}}\n\n" +
							"event: response.output_item.added\n" +
							"data: {\"type\":\"response.output_item.added\",\"output_index\":2,\"item\":{\"id\":\"ig_partial\",\"type\":\"image_generation_call\",\"status\":\"in_progress\",\"result\":\"\"}}\n\n" +
							"event: response.image_generation_call.partial_image\n" +
							"data: {\"type\":\"response.image_generation_call.partial_image\",\"item_id\":\"ig_partial\",\"output_index\":2,\"partial_image_index\":0,\"partial_image_b64\":\"cGFydGlhbA==\",\"output_format\":\"png\"}\n\n" +
							"event: response.output_item.done\n" +
							"data: {\"type\":\"response.output_item.done\",\"output_index\":2,\"item\":{\"id\":\"ig_partial\",\"type\":\"image_generation_call\",\"status\":\"generating\",\"result\":\"ZmluYWw=\",\"output_format\":\"png\"}}\n\n" +
							"event: response.completed\n" +
							"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_partial\",\"model\":\"gpt-image-2\",\"output\":[{\"id\":\"ig_partial\",\"type\":\"image_generation_call\",\"result\":\"ZmluYWw=\"}],\"status\":\"completed\",\"usage\":{\"input_tokens\":5,\"output_tokens\":9,\"output_tokens_details\":{\"image_tokens\":4}}}}\n\n" +
							"data: [DONE]\n\n",
					)),
				}}
				svc := &OpenAIGatewayService{httpUpstream: upstream}

				result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
					Downstream:    downstream,
					Model:         "gpt-image-2",
					Prompt:        "draw a cat",
					Endpoint:      openAIImagesGenerationsEndpoint,
					Body:          []byte(`{"model":"gpt-image-2","stream":true,"tools":[{"type":"image_generation","partial_images":1}]}`),
					PartialImages: postprocessPartialImages(1),
					N:             1,
					Stream:        true,
				}, "")

				require.NoError(t, err)
				require.NotNil(t, result)
				require.Equal(t, 1, result.ImageCount)
				events := parseOpenAIImageTestSSEEvents(rec.Body.String())
				eventNames := make([]string, 0, len(events))
				for _, event := range events {
					eventNames = append(eventNames, event.Name)
				}
				require.Equal(t, []string{
					"response.created",
					"response.output_item.added",
					"response.image_generation_call.partial_image",
					"response.output_item.done",
					"response.completed",
					"",
				}, eventNames)
				require.Equal(t, "image_generation_call", gjson.Get(events[1].Data, "item.type").String())
				require.Equal(t, "cGFydGlhbA==", gjson.Get(events[2].Data, "partial_image_b64").String())
				require.Equal(t, "ZmluYWw=", gjson.Get(events[3].Data, "item.result").String())
				require.Equal(t, "completed", gjson.Get(events[4].Data, "response.status").String())
				require.Equal(t, "[DONE]", events[5].Data)
				require.Equal(t, 5, result.Usage.InputTokens)
				require.Equal(t, 9, result.Usage.OutputTokens)
				require.Equal(t, 4, result.Usage.ImageOutputTokens)
			})
		}
	})

	// Keep this window in real time: downstream mutex contention prevents a
	// synctest bubble from advancing while the heartbeat write is held.
	t.Run("streaming keepalive serializes writer access and exits before return", func(t *testing.T) {
		previousCache, _ := gatewayForwardingCache.Load().(*cachedGatewayForwardingSettings)
		gatewayForwardingCache.Store(&cachedGatewayForwardingSettings{
			openAIResponsesDeveloperPrefixModels: []string{},
			openAIImageStreamKeepaliveEnabled:    true,
			openAIImageStreamKeepaliveInterval:   1,
			expiresAt:                            time.Now().Add(time.Minute).UnixNano(),
		})
		gatewayForwardingSF.Forget("gateway_forwarding")
		t.Cleanup(func() {
			gatewayForwardingSF.Forget("gateway_forwarding")
			gatewayForwardingCache.Store(previousCache)
		})

		probe := newOpenAIImageResponsesConcurrentWriteProbe()
		var releaseHeartbeatOnce sync.Once
		releaseHeartbeat := func() {
			releaseHeartbeatOnce.Do(func() { close(probe.releaseHeartbeat) })
		}
		c, _ := gin.CreateTestContext(probe)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))
		reader, writer := io.Pipe()
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       reader,
		}}
		svc := &OpenAIGatewayService{
			httpUpstream:   upstream,
			settingService: NewSettingService(&gatewayForwardingSettingRepoStub{}, &config.Config{}),
		}
		require.Equal(t, time.Second, svc.openAIImageStreamKeepaliveInterval(context.Background()))

		resultDone := make(chan struct{})
		t.Cleanup(func() {
			releaseHeartbeat()
			_ = reader.Close()
			_ = writer.Close()
			<-resultDone
		})
		var (
			result *OpenAIImageResult
			err    error
		)
		go func() {
			defer close(resultDone)
			result, err = svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
				Downstream: OpenAIImageProtocolResponses,
				Model:      "gpt-image-2",
				Prompt:     "draw a cat",
				Endpoint:   "/v1/responses",
				Stream:     true,
				N:          1,
			}, "")
		}()

		select {
		case <-probe.heartbeatStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("keepalive did not start")
		}
		require.Equal(t, time.Second, svc.openAIImageStreamKeepaliveInterval(context.Background()))

		upstreamWriteDone := make(chan error, 1)
		go func() {
			_, writeErr := io.WriteString(writer,
				"data:{\"type\":\"response.output_item.done\",\"item\":{\"id\":\"ig_serial\",\"type\":\"image_generation_call\",\"status\":\"completed\",\"result\":\"ZGF0YQ==\",\"output_format\":\"png\"}}\n\n"+
					"data:{\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n"+
					"data:[DONE]\n\n")
			if writeErr == nil {
				writeErr = writer.Close()
			}
			upstreamWriteDone <- writeErr
		}()

		select {
		case writeErr := <-upstreamWriteDone:
			require.NoError(t, writeErr)
		case <-time.After(time.Second):
			t.Fatal("upstream stream was not consumed")
		}
		select {
		case <-probe.mainWriteStarted:
			t.Fatal("main stream write interleaved with blocked keepalive write")
		case <-resultDone:
			t.Fatal("stream returned while keepalive write was blocked")
		case <-time.After(50 * time.Millisecond):
		}

		releaseHeartbeat()
		select {
		case <-resultDone:
		case <-time.After(3 * time.Second):
			t.Fatal("stream did not return after keepalive release")
		}
		probe.returned.Store(true)
		time.Sleep(25 * time.Millisecond)

		require.NoError(t, err)
		require.NotNil(t, result)
		require.True(t, result.StreamedDirect)
		require.False(t, probe.concurrent.Load())
		require.False(t, probe.writeAfterReturn.Load())
		require.Contains(t, probe.String(), "response.output_item.done")
		require.Contains(t, probe.String(), "data: [DONE]")
	})

	t.Run("responses downstream streaming records only final upstream SSE error", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_images_stream_error"},
			},
			Body: io.NopCloser(strings.NewReader(
				"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_error\",\"model\":\"gpt-image-2\",\"status\":\"in_progress\"}}\n\n" +
					"event: error\n" +
					"data: {\"error\":{\"message\":\"first image stream error\",\"type\":\"upstream_error\"}}\n\n" +
					"event: error\n" +
					"data: {\"error\":{\"message\":\"unexpected EOF\",\"type\":\"upstream_error\"}}\n\n" +
					"data: [DONE]\n\n",
			)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   "/v1/responses",
			N:          1,
			Stream:     true,
		}, "gpt-image-9")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.True(t, result.UpstreamError)
		require.Contains(t, rec.Body.String(), "first image stream error")
		require.Equal(t, 1, strings.Count(rec.Body.String(), "event: error\n"))
		require.True(t, OpenAIImageStreamErrorCommunicated(c))

		v, ok := c.Get(OpsUpstreamErrorsKey)
		require.True(t, ok)
		events, ok := v.([]*OpsUpstreamErrorEvent)
		require.True(t, ok)
		require.Len(t, events, 1)
		require.Equal(t, "unexpected EOF", events[0].Message)
		require.Equal(t, http.StatusOK, events[0].UpstreamStatusCode)
		require.Equal(t, "req_images_stream_error", events[0].UpstreamRequestID)
		require.Empty(t, events[0].UpstreamResponseBody)
	})

	t.Run("responses downstream streaming records final data error without stream body", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		errorEvent := "event:error\n" +
			"data: {\"error\":{\"message\":\"Error while downloading http://img.china.alibaba.com/img/ibank/O1CN01sQuwmb25xe29jHxHI_!!2496227593-0-cib.jpg. Upstream status code: 404.\",\"type\":\"invalid_request_error\"}}\n\n"
		doneEvent := "data: [DONE]\n\n"
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_responses_stream_error"},
			},
			Body: io.NopCloser(strings.NewReader(errorEvent + doneEvent)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       []byte(`{"model":"gpt-image-2","stream":true}`),
			N:          1,
			Stream:     true,
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.True(t, result.UpstreamError)
		require.True(t, result.StreamCompleted)
		require.Equal(t, OpenAIImageStreamEndReasonUpstreamError, result.StreamEndReason)
		require.Equal(t, errorEvent+doneEvent, rec.Body.String())

		v, ok := c.Get(OpsUpstreamErrorsKey)
		require.True(t, ok)
		events, ok := v.([]*OpsUpstreamErrorEvent)
		require.True(t, ok)
		require.Len(t, events, 1)
		require.Equal(t, "Error while downloading http://img.china.alibaba.com/img/ibank/O1CN01sQuwmb25xe29jHxHI_!!2496227593-0-cib.jpg. Upstream status code: 404.", events[0].Message)
		require.Equal(t, http.StatusOK, events[0].UpstreamStatusCode)
		require.Equal(t, "req_responses_stream_error", events[0].UpstreamRequestID)
		require.Empty(t, events[0].UpstreamResponseBody)
	})

	t.Run("streaming responses preserves image event payload and usage", func(t *testing.T) {
		testForwardOpenAIImageToResponsesSSEImageEvent(t, 1024)
	})

	t.Run("streaming responses treats response completed as terminal without done sentinel", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_completed_no_done"},
			},
			Body: io.NopCloser(strings.NewReader(
				"event: response.created\n" +
					"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_no_done\",\"model\":\"gpt-image-2\",\"output\":[],\"status\":\"in_progress\"}}\n\n" +
					"event: response.completed\n" +
					"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_no_done\",\"model\":\"gpt-image-2\",\"output\":[],\"status\":\"completed\",\"usage\":{\"input_tokens\":1,\"output_tokens\":2}}}\n\n",
			)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       []byte(`{"model":"gpt-image-2","stream":true}`),
			N:          1,
			Stream:     true,
		}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.True(t, result.StreamedDirect)
		require.Equal(t, "req_completed_no_done", result.RequestID)
		require.Equal(t, OpenAIUsage{InputTokens: 1, OutputTokens: 2, TextInputTokens: 1, TextOutputTokens: 2}, result.Usage)
		require.True(t, result.ResponsesFinalUsageCaptured)
		require.True(t, result.StreamCompleted)
		require.False(t, result.StreamIncomplete)
		require.False(t, result.ClientDisconnected)
		require.Equal(t, OpenAIImageStreamEndReasonCompleted, result.StreamEndReason)
		body := rec.Body.String()
		require.Contains(t, body, "event: response.completed")
		require.Contains(t, body, `"status":"completed"`)
		require.NotContains(t, body, "upstream stream ended unexpectedly without completion")
		require.NotContains(t, body, "event: error")
	})

	t.Run("streaming nonterminal usage is not marked as final responses usage", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_nonterminal_usage"},
			},
			Body: io.NopCloser(strings.NewReader(
				"event: response.output_item.done\n" +
					"data: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"msg_1\",\"type\":\"message\"},\"usage\":{\"input_tokens\":3,\"output_tokens\":4,\"output_tokens_details\":{\"image_tokens\":4}}}\n\n" +
					"data: [DONE]\n\n",
			)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       []byte(`{"model":"gpt-image-2","stream":true}`),
			N:          1,
			Stream:     true,
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, 4, result.Usage.ImageOutputTokens)
		require.False(t, result.ResponsesFinalUsageCaptured)
		require.True(t, result.StreamCompleted)
		require.Zero(t, result.ImageCount)
	})

	t.Run("streaming upstream request ignores canceled downstream request context", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		requestCtx, cancelRequest := context.WithCancel(context.Background())
		cancelRequest()
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil)).WithContext(requestCtx)

		upstream := &openAIImageResponsesContextProbeUpstream{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_detached"},
			},
			Body: io.NopCloser(strings.NewReader(
				"event: response.completed\n" +
					"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_detached\",\"model\":\"gpt-image-2\",\"output\":[],\"status\":\"completed\"}}\n\n",
			)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(requestCtx, c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       []byte(`{"model":"gpt-image-2","stream":true}`),
			N:          1,
			Stream:     true,
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.True(t, result.StreamedDirect)
		require.NotNil(t, upstream.req)
		require.NoError(t, upstream.ctxErr)
	})

	t.Run("streaming drains upstream to completion after downstream write fails", func(t *testing.T) {
		c, _ := gin.CreateTestContext(&openAIImageResponsesFailingWriter{})
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		upstream := &openAIImageResponsesContextProbeUpstream{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_drain_after_write_fail"},
			},
			Body: io.NopCloser(strings.NewReader(
				"event: response.created\n" +
					"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_drain\",\"model\":\"gpt-image-2\",\"output\":[],\"status\":\"in_progress\"}}\n\n" +
					"event: response.output_item.done\n" +
					"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"ig_drain\",\"type\":\"image_generation_call\",\"status\":\"completed\",\"result\":\"ZmluYWw=\",\"output_format\":\"png\"}}\n\n" +
					"event: response.completed\n" +
					"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_drain\",\"model\":\"gpt-image-2\",\"output\":[],\"status\":\"completed\",\"usage\":{\"input_tokens\":3,\"output_tokens\":4}}}\n\n",
			)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       []byte(`{"model":"gpt-image-2","stream":true}`),
			N:          1,
			Stream:     true,
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.NotNil(t, upstream.req)
		require.True(t, result.ClientDisconnected)
		require.True(t, result.StreamCompleted)
		require.False(t, result.StreamIncomplete)
		require.Equal(t, OpenAIImageStreamEndReasonCompleted, result.StreamEndReason)
		require.Equal(t, 1, result.ImageCount)
		require.Equal(t, OpenAIUsage{InputTokens: 3, OutputTokens: 4, TextInputTokens: 3, TextOutputTokens: 4}, result.Usage)
		require.False(t, result.UpstreamError)
	})

	t.Run("streaming upstream error remains upstream error when downstream write fails", func(t *testing.T) {
		c, _ := gin.CreateTestContext(&openAIImageResponsesFailingWriter{})
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		upstream := &openAIImageResponsesContextProbeUpstream{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_error_then_disconnect"},
			},
			Body: io.NopCloser(strings.NewReader(
				"event: error\n" +
					"data: {\"error\":{\"message\":\"image generation failed upstream\",\"type\":\"upstream_error\"}}\n\n",
			)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       []byte(`{"model":"gpt-image-2","stream":true}`),
			N:          1,
			Stream:     true,
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.True(t, result.ClientDisconnected)
		require.True(t, result.StreamIncomplete)
		require.False(t, result.StreamCompleted)
		require.Equal(t, OpenAIImageStreamEndReasonUpstreamError, result.StreamEndReason)
		require.True(t, result.UpstreamError)
		require.Equal(t, 0, result.ImageCount)
		v, ok := c.Get(OpsUpstreamErrorsKey)
		require.True(t, ok)
		events, ok := v.([]*OpsUpstreamErrorEvent)
		require.True(t, ok)
		require.Len(t, events, 1)
		require.Contains(t, events[0].Message, "image generation failed upstream")
	})

	t.Run("streaming upstream EOF without terminal marks upstream incomplete", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_upstream_incomplete"},
			},
			Body: io.NopCloser(strings.NewReader(
				"event: response.created\n" +
					"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_incomplete\",\"model\":\"gpt-image-2\",\"output\":[],\"status\":\"in_progress\"}}\n\n",
			)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       []byte(`{"model":"gpt-image-2","stream":true}`),
			N:          1,
			Stream:     true,
		}, "")

		require.ErrorContains(t, err, "upstream stream ended unexpectedly without completion")
		require.NotNil(t, result)
		require.False(t, result.StreamCompleted)
		require.True(t, result.StreamIncomplete)
		require.False(t, result.ClientDisconnected)
		require.Equal(t, OpenAIImageStreamEndReasonUpstreamIncomplete, result.StreamEndReason)
		require.True(t, result.UpstreamError)
		require.Equal(t, 0, result.ImageCount)
		_, ok := c.Get(OpsUpstreamErrorsKey)
		require.True(t, ok)
	})

	t.Run("streaming keeps final image count and upstream error when error follows output done", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_image_then_error"},
			},
			Body: io.NopCloser(strings.NewReader(
				"event: response.output_item.done\n" +
					"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"ig_done\",\"type\":\"image_generation_call\",\"status\":\"completed\",\"result\":\"ZmluYWw=\",\"output_format\":\"png\"}}\n\n" +
					"event: error\n" +
					"data: {\"error\":{\"message\":\"late upstream error\",\"type\":\"upstream_error\"}}\n\n",
			)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       []byte(`{"model":"gpt-image-2","stream":true}`),
			N:          1,
			Stream:     true,
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, 1, result.ImageCount)
		require.True(t, result.UpstreamError)
		require.True(t, result.StreamIncomplete)
		require.False(t, result.StreamCompleted)
		require.Equal(t, OpenAIImageStreamEndReasonUpstreamError, result.StreamEndReason)
		v, ok := c.Get(OpsUpstreamErrorsKey)
		require.True(t, ok)
		events, ok := v.([]*OpsUpstreamErrorEvent)
		require.True(t, ok)
		require.Len(t, events, 1)
		require.Contains(t, events[0].Message, "late upstream error")
	})

	t.Run("streaming keeps final image count when downstream disconnects after output done", func(t *testing.T) {
		c, _ := gin.CreateTestContext(&openAIImageResponsesFailingOnSubstringWriter{failSubstring: "event: response.output_item.done"})
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		upstream := &openAIImageResponsesContextProbeUpstream{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_disconnect_after_image"},
			},
			Body: io.NopCloser(strings.NewReader(
				"event: response.output_item.added\n" +
					"data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"ig_done\",\"type\":\"image_generation_call\",\"status\":\"in_progress\",\"result\":\"\"}}\n\n" +
					"event: response.output_item.done\n" +
					"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"ig_done\",\"type\":\"image_generation_call\",\"status\":\"completed\",\"result\":\"ZmluYWw=\",\"output_format\":\"png\"}}\n\n",
			)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       []byte(`{"model":"gpt-image-2","stream":true}`),
			N:          1,
			Stream:     true,
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, 1, result.ImageCount)
		require.True(t, result.ClientDisconnected)
		require.True(t, result.StreamIncomplete)
		require.False(t, result.StreamCompleted)
		require.Equal(t, OpenAIImageStreamEndReasonClientDisconnected, result.StreamEndReason)
		require.False(t, result.UpstreamError)
	})

	t.Run("responses downstream success with json upstream", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		body := []byte(`{"model":"gpt-image-2","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"draw a dog"}]}],"tools":[{"type":"function","name":"audit"},{"type":"image_generation","model":"gpt-image-2"}]}`)
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Request-Id": []string{"req_json"},
			},
			Body: io.NopCloser(strings.NewReader(`{"id":"resp_123","object":"response","model":"gpt-image-2","usage":{"input_tokens":3,"output_tokens":4,"output_tokens_details":{"image_tokens":1}},"tools":[{"type":"image_generation","size":"1024x1024","output_format":"png"}],"output":[{"type":"image_generation_call","result":"ZGF0YQ==","revised_prompt":"draw a dog","output_format":"png"}]}`)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a dog",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       append([]byte(nil), body...),
			Quality:    "medium",
			N:          1,
		}, "gpt-image-9")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, "function", gjson.GetBytes(upstream.lastBody, "tools.0.type").String())
		require.Equal(t, "audit", gjson.GetBytes(upstream.lastBody, "tools.0.name").String())
		require.Equal(t, "image_generation", gjson.GetBytes(upstream.lastBody, "tools.1.type").String())
		require.Equal(t, "gpt-image-9", gjson.GetBytes(upstream.lastBody, "tools.1.model").String())
		require.Equal(t, "application/json", upstream.lastReq.Header.Get("Content-Type"))
		require.Equal(t, "text/event-stream", upstream.lastReq.Header.Get("Accept"))
		require.Empty(t, rec.Body.String())
		require.Equal(t, "req_json", result.RequestID)
		require.Equal(t, OpenAIImageProtocolResponses, result.UpstreamProtocol)
		require.Equal(t, "/v1/responses", result.UpstreamEndpoint)
		require.Equal(t, "gpt-image-2", result.Model)
		require.Equal(t, "gpt-image-9", result.UpstreamModel)
		require.Equal(t, OpenAIUsage{InputTokens: 3, OutputTokens: 4, TextInputTokens: 3, TextOutputTokens: 3, ImageOutputTokens: 1}, result.Usage)
		require.Equal(t, 1, result.ImageCount)
		require.Equal(t, "1024x1024", result.ImageSize)
		require.NotNil(t, result.ReasoningEffort)
		require.Equal(t, "medium", *result.ReasoningEffort)
		require.Nil(t, result.FirstTokenMs)
		require.Len(t, result.Images, 1)
		require.Equal(t, "ZGF0YQ==", result.Images[0].B64JSON)
		require.Equal(t, "draw a dog", result.Images[0].RevisedPrompt)
		require.Equal(t, "png", result.Images[0].OutputFormat)
		require.Equal(t, "image/png", result.Images[0].MIMEType)
	})

	t.Run("oauth json text-only output becomes billable no-image failure", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
			},
			Body: io.NopCloser(strings.NewReader(`{"id":"resp_no_image","object":"response","model":"gpt-image-9","status":"completed","usage":{"input_tokens":5,"output_tokens":7},"output":[{"id":"msg_no_image","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"I could not generate that image."}]}]}`)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       []byte(`{"model":"gpt-image-2"}`),
			N:          1,
		}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), task, "gpt-image-9")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.True(t, result.BillableFailure)
		require.Equal(t, "resp_no_image", result.ResponseID)
		require.Equal(t, "msg_no_image", result.AssistantMessageID)
		require.Equal(t, "I could not generate that image.", result.AssistantText)
		require.Equal(t, OpenAIUsage{InputTokens: 5, OutputTokens: 7, TextInputTokens: 5, TextOutputTokens: 7}, result.Usage)

		require.NoError(t, WriteOpenAIImageResponsesEgress(c, task, result))
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "failed", gjson.Get(rec.Body.String(), "status").String())
		require.Equal(t, "resp_no_image", gjson.Get(rec.Body.String(), "id").String())
		require.Equal(t, "gpt-image-2", gjson.Get(rec.Body.String(), "model").String())
		require.Equal(t, "no_image_generated", gjson.Get(rec.Body.String(), "error.code").String())
		require.Equal(t, "I could not generate that image.", gjson.Get(rec.Body.String(), "error.message").String())
		require.Equal(t, int64(5), gjson.Get(rec.Body.String(), "usage.input_tokens").Int())
		require.Equal(t, int64(7), gjson.Get(rec.Body.String(), "usage.output_tokens").Int())
		require.Empty(t, gjson.Get(rec.Body.String(), "output").Array())
	})

	t.Run("oauth non-stream request accepts buffered sse text-only output", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader("event: response.output_item.done\n" +
				"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"msg_buffered\",\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"Buffered refusal text\"}]}}\n\n" +
				"event: response.completed\n" +
				"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_buffered\",\"model\":\"gpt-image-2\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":2,\"output_tokens\":3}}}\n\n" +
				"data: [DONE]\n\n")),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       []byte(`{"model":"gpt-image-2"}`),
			N:          1,
		}
		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), task, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.True(t, result.BillableFailure)
		require.Equal(t, "resp_buffered", result.ResponseID)
		require.Equal(t, "Buffered refusal text", result.AssistantText)
		require.Equal(t, 2, result.Usage.InputTokens)
		require.Equal(t, 3, result.Usage.OutputTokens)

		task.Stream = true
		require.NoError(t, WriteOpenAIImageResponsesEgress(c, task, result))
		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		require.Len(t, events, 3)
		require.Equal(t, "response.failed", events[1].Name)
		require.Equal(t, "resp_buffered", gjson.Get(events[1].Data, "response.id").String())
		require.Equal(t, "no_image_generated", gjson.Get(events[1].Data, "response.error.code").String())
		require.Equal(t, "[DONE]", events[2].Data)
		require.NotContains(t, rec.Body.String(), "response.completed")
		require.NotContains(t, rec.Body.String(), "succeeded")
	})

	t.Run("api key text-only output remains a real upstream error", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"resp_api_key_text","model":"gpt-image-2","output":[{"type":"message","content":[{"type":"output_text","text":"no image"}]}]}`)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       []byte(`{"model":"gpt-image-2"}`),
			N:          1,
		}, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "image output")
	})

	t.Run("oauth streaming text-only output rewrites completed to failed", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))
		upstream := &openAIImageResponsesContextProbeUpstream{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body: io.NopCloser(strings.NewReader("event: response.output_item.done\n" +
				"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"msg_stream_no_image\",\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"Final streamed refusal\"}]}}\n\n" +
				"event: response.completed\n" +
				"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_stream_no_image\",\"object\":\"response\",\"model\":\"gpt-image-9\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":11,\"output_tokens\":13}}}\n\n" +
				"data: [DONE]\n\n")),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       []byte(`{"model":"gpt-image-2","stream":true}`),
			N:          1,
			Stream:     true,
		}, "gpt-image-9")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.True(t, result.BillableFailure)
		require.True(t, result.StreamCompleted)
		require.False(t, result.UpstreamError)
		require.Equal(t, 0, result.ImageCount)
		require.Equal(t, 11, result.Usage.InputTokens)
		require.Equal(t, 13, result.Usage.OutputTokens)
		require.False(t, (&OpenAIForwardResult{BillableFailure: result.BillableFailure}).SucceededForScheduling())

		streamBody := rec.Body.String()
		require.NotContains(t, streamBody, "event: response.completed")
		require.Contains(t, streamBody, "event: response.failed\n")
		require.Equal(t, "response.failed", gjson.Get(extractSSEEventDataForTest(streamBody, "response.failed"), "type").String())
		require.Equal(t, "resp_stream_no_image", gjson.Get(extractSSEEventDataForTest(streamBody, "response.failed"), "response.id").String())
		require.Equal(t, "gpt-image-2", gjson.Get(extractSSEEventDataForTest(streamBody, "response.failed"), "response.model").String())
		require.Equal(t, "no_image_generated", gjson.Get(extractSSEEventDataForTest(streamBody, "response.failed"), "response.error.code").String())
		require.Equal(t, "Final streamed refusal", gjson.Get(extractSSEEventDataForTest(streamBody, "response.failed"), "response.error.message").String())
		require.Equal(t, int64(11), gjson.Get(extractSSEEventDataForTest(streamBody, "response.failed"), "response.usage.input_tokens").Int())
		require.Contains(t, streamBody, "data: [DONE]")
	})

	t.Run("upstream http error returns error and closes body", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		body := &trackingReadCloser{Reader: strings.NewReader(`{"error":{"message":"rate limited"}}`)}
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       body,
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       []byte(`{"model":"gpt-image-2"}`),
			N:          1,
		}, "")
		require.Nil(t, result)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
		require.Contains(t, string(failoverErr.ResponseBody), "rate limited")
		require.True(t, body.closed)
		require.Empty(t, rec.Body.String())
	})

	t.Run("upstream with no image output returns error", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
			},
			Body: io.NopCloser(strings.NewReader(`{"id":"resp_empty","object":"response","usage":{"input_tokens":1,"output_tokens":2},"output":[{"type":"message"}]}`)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			Body:       []byte(`{"model":"gpt-image-2"}`),
			N:          1,
		}, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "image output")
		require.Empty(t, rec.Body.String())
	})
}

func testForwardOpenAIImageToResponsesSSEImageEvent(t *testing.T, resultBytes int) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

	imageResult := strings.Repeat("a", resultBytes)
	body := &trackingReadCloser{Reader: strings.NewReader(
		"event: response.output_item.done\n" +
			`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"ig_large","type":"image_generation_call","status":"completed","result":"` + imageResult + `","output_format":"png"}}` + "\n\n" +
			"event: response.completed\n" +
			`data: {"type":"response.completed","response":{"id":"resp_large","model":"gpt-image-2","output":[],"status":"completed","usage":{"input_tokens":1,"output_tokens":2}}}` + "\n\n",
	)}
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"text/event-stream"},
			"X-Request-Id": []string{"req_large_image_event"},
		},
		Body: body,
	}}
	svc := &OpenAIGatewayService{
		cfg:          &config.Config{Gateway: config.GatewayConfig{MaxLineSize: 12 * 1024 * 1024}},
		httpUpstream: upstream,
	}

	result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
		Downstream: OpenAIImageProtocolResponses,
		Model:      "gpt-image-2",
		Prompt:     "draw a cat",
		Endpoint:   openAIImagesGenerationsEndpoint,
		Body:       []byte(`{"model":"gpt-image-2","stream":true}`),
		N:          1,
		Stream:     true,
	}, "")

	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.StreamedDirect)
	require.Equal(t, "req_large_image_event", result.RequestID)
	require.Contains(t, rec.Body.String(), "response.output_item.done")
	require.NotContains(t, rec.Body.String(), "token too long")
	require.Equal(t, imageResult, gjson.Get(extractSSEEventDataForTest(rec.Body.String(), "response.output_item.done"), "item.result").String())
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, 1, result.Usage.InputTokens)
	require.Equal(t, 2, result.Usage.OutputTokens)
	require.True(t, result.ResponsesFinalUsageCaptured)
	require.Equal(t, OpenAIImageStreamEndReasonCompleted, result.StreamEndReason)
	require.True(t, body.closed)
}

func testForwardOpenAIImageToResponsesDisconnectDrainTimeout(t *testing.T) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(&openAIImageResponsesFailingWriter{})
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))
	body := newOpenAIImageResponsesBlockingBody(
		"event: response.created\n" +
			"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_timeout\",\"model\":\"gpt-image-2\",\"output\":[],\"status\":\"in_progress\"}}\n\n",
	)
	upstream := &openAIImageResponsesContextProbeUpstream{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"text/event-stream"},
			"X-Request-Id": []string{"req_drain_timeout"},
		},
		Body: body,
	}}
	svc := &OpenAIGatewayService{
		cfg:          &config.Config{Gateway: config.GatewayConfig{ImageStreamDataIntervalTimeout: 1}},
		httpUpstream: upstream,
	}

	result, err := svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
		Downstream: OpenAIImageProtocolResponses,
		Model:      "gpt-image-2",
		Prompt:     "draw a cat",
		Endpoint:   openAIImagesGenerationsEndpoint,
		Body:       []byte(`{"model":"gpt-image-2","stream":true}`),
		N:          1,
		Stream:     true,
	}, "")

	require.ErrorContains(t, err, "image stream data interval timeout")
	require.NotNil(t, result)
	require.True(t, result.ClientDisconnected)
	require.False(t, result.StreamCompleted)
	require.True(t, result.StreamIncomplete)
	require.Equal(t, OpenAIImageStreamEndReasonClientDisconnected, result.StreamEndReason)
	require.Equal(t, 0, result.ImageCount)
	require.False(t, result.UpstreamError)
	select {
	case <-body.closed:
	default:
		t.Fatal("upstream body was not closed after the drain timeout")
	}
}

type trackingReadCloser struct {
	*strings.Reader
	closed bool
}

func (r *trackingReadCloser) Close() error {
	r.closed = true
	return nil
}

func extractSSEEventDataForTest(body string, event string) string {
	lines := strings.Split(body, "\n")
	wanted := "event: " + strings.TrimSpace(event)
	for index, line := range lines {
		if strings.TrimSpace(line) != wanted {
			continue
		}
		for next := index + 1; next < len(lines); next++ {
			if data, ok := extractOpenAISSEDataLine(lines[next]); ok {
				return data
			}
			if strings.HasPrefix(strings.TrimSpace(lines[next]), "event:") {
				break
			}
		}
	}
	return ""
}

func testOpenAIImageResponsesAPIKeyAccount() *Account {
	return &Account{
		ID:          301,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"api_key": "sk-test",
		},
	}
}

func testOpenAIImageResponsesOAuthAccount() *Account {
	return &Account{
		ID:          302,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"access_token":       "token-123",
			"plan_type":          "plus",
			"chatgpt_account_id": "acct-123",
		},
	}
}
