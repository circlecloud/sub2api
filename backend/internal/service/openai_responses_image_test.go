package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestShouldForceBackendForOpenAIResponsesImageRoute_GroupPolicy(t *testing.T) {
	groupID := int64(7)
	freeBackend := Account{
		ID:          1,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"plan_type": "free"},
		Extra: map[string]any{
			openAIOAuthWebBackendEnabledExtraKey: true,
		},
	}
	paidNative := Account{
		ID:          2,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"plan_type": "plus"},
	}
	basicReq := &OpenAIImagesRequest{Model: "gpt-image-2", N: 1}
	nativeReq := &OpenAIImagesRequest{Model: "gpt-image-2", N: 1, OutputFormat: "webp", HasNativeOptions: true}
	partialImages := 2
	partialImagesReq := &OpenAIImagesRequest{Model: "gpt-image-2", N: 1, PartialImages: &partialImages, HasNativeOptions: true}

	tests := []struct {
		name        string
		model       string
		groupID     *int64
		accounts    []Account
		req         *OpenAIImagesRequest
		wantBackend bool
		wantErr     error
	}{
		{
			name:        "free-only basic forces backend",
			model:       "gpt-image-2",
			groupID:     &groupID,
			accounts:    []Account{freeBackend},
			req:         basicReq,
			wantBackend: true,
		},
		{
			name:     "free-only unsupported native parameter is rejected",
			model:    "gpt-image-2",
			groupID:  &groupID,
			accounts: []Account{freeBackend},
			req:      nativeReq,
			wantErr:  ErrOpenAIImagesFreeOnlyUnsupportedParameters,
		},
		{
			name:        "free-only partial images forces backend",
			model:       "gpt-image-2",
			groupID:     &groupID,
			accounts:    []Account{freeBackend},
			req:         partialImagesReq,
			wantBackend: true,
		},
		{
			name:        "mixed basic forces backend",
			model:       "gpt-image-2",
			groupID:     &groupID,
			accounts:    []Account{freeBackend, paidNative},
			req:         basicReq,
			wantBackend: true,
		},
		{
			name:        "mixed native parameter uses paid native",
			model:       "gpt-image-2",
			groupID:     &groupID,
			accounts:    []Account{freeBackend, paidNative},
			req:         nativeReq,
			wantBackend: false,
		},
		{
			name:        "mixed partial images downgrades to backend",
			model:       "gpt-image-2",
			groupID:     &groupID,
			accounts:    []Account{freeBackend, paidNative},
			req:         partialImagesReq,
			wantBackend: true,
		},
		{
			name:        "paid-only uses native",
			model:       "gpt-image-2",
			groupID:     &groupID,
			accounts:    []Account{paidNative},
			req:         basicReq,
			wantBackend: false,
		},
		{
			name:        "text model never enters image route policy",
			model:       "gpt-5.4-mini",
			groupID:     &groupID,
			accounts:    []Account{freeBackend},
			req:         basicReq,
			wantBackend: false,
		},
		{
			name:        "nil group keeps native fallback disabled",
			model:       "gpt-image-2",
			groupID:     nil,
			accounts:    []Account{freeBackend},
			req:         basicReq,
			wantBackend: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &OpenAIGatewayService{accountRepo: stubOpenAIAccountRepo{accounts: tc.accounts}}
			got, err := svc.ShouldForceBackendForOpenAIResponsesImageRoute(context.Background(), tc.groupID, tc.model, tc.req)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantBackend, got)
		})
	}
}

func TestForwardResponsesImageBackendRouteRequiresBackendOAuthAccount(t *testing.T) {
	svc := &OpenAIGatewayService{}
	_, err := svc.ForwardResponsesImageBackendRoute(context.Background(), nil, &Account{
		ID:          11,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
	}, &OpenAIImagesRequest{Model: "gpt-image-2"}, "")
	require.ErrorContains(t, err, "responses image backend route requires a backend-routed openai oauth image account")
}

func TestForwardResponsesImageBackendRouteWritesResponsesBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client, _ := newOpenAIImageBackendSuccessClient(t, openAIImageBackendTestConversationSSE(false, "conv_backend"))
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return client, nil
	})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	svc := &OpenAIGatewayService{}
	account := &Account{
		ID:          12,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"access_token": "test-token", "plan_type": "free"},
		Extra:       map[string]any{openAIOAuthWebBackendEnabledExtraKey: true},
	}
	parsed := &OpenAIImagesRequest{
		Endpoint:           openAIImagesGenerationsEndpoint,
		Model:              "gpt-image-2",
		Prompt:             "draw a cat",
		N:                  1,
		SizeTier:           "2K",
		RequiredCapability: OpenAIImagesCapabilityBasic,
	}

	result, err := svc.ForwardResponsesImageBackendRoute(context.Background(), c, account, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "response", gjson.Get(rec.Body.String(), "object").String())
	require.Equal(t, "image_generation_call", gjson.Get(rec.Body.String(), "output.0.type").String())
	require.Equal(t, openAIImageBackendTestPNGBase64, gjson.Get(rec.Body.String(), "output.0.result").String())
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, "/backend-api/f/conversation", result.UpstreamEndpoint)
}

func TestForwardResponsesImageBackendRouteStreamingNoImageEmitsFailedTerminal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case openAIChatGPTStartURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
		case openAIChatGPTChatRequirementsURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
		case openAIChatGPTConversationInitURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
		case openAIChatGPTConversationPrepareURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
		case openAIChatGPTConversationURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, []byte("data: {\"message\":{\"author\":{\"role\":\"assistant\"},\"content\":{\"parts\":[\"Backend refusal text\"]}}}\n\ndata: [DONE]\n\n")), nil
		default:
			t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return client, nil
	})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	progress := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
	request = request.WithContext(WithOpenAIResponsesImageProgressWriter(request.Context(), progress))
	c.Request = request

	result, err := (&OpenAIGatewayService{}).ForwardResponsesImageBackendRoute(request.Context(), c, &Account{
		ID:          13,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"access_token": "test-token", "plan_type": "free"},
		Extra:       map[string]any{openAIOAuthWebBackendEnabledExtraKey: true},
	}, &OpenAIImagesRequest{
		Endpoint:           openAIImagesGenerationsEndpoint,
		Model:              "gpt-image-2",
		Prompt:             "draw a cat",
		N:                  1,
		Stream:             true,
		RequiredCapability: OpenAIImagesCapabilityBasic,
	}, "")
	var upstreamErr *OpenAIImagesUpstreamError
	require.ErrorAs(t, err, &upstreamErr)
	require.Equal(t, "no_image_generated", upstreamErr.Code)
	require.NotNil(t, result)
	require.Zero(t, result.ImageCount)

	events := parseOpenAIImageTestSSEEvents(rec.Body.String())
	require.NotEmpty(t, events)
	require.Equal(t, "response.failed", events[len(events)-2].Name)
	require.Equal(t, "[DONE]", events[len(events)-1].Data)
	require.Equal(t, "failed", gjson.Get(events[len(events)-2].Data, "response.status").String())
	require.Equal(t, "no_image_generated", gjson.Get(events[len(events)-2].Data, "response.error.code").String())
	require.Equal(t, "Image generation returned no image", gjson.Get(events[len(events)-2].Data, "response.error.message").String())
	require.Equal(t, progress.ResponseID(), gjson.Get(events[len(events)-2].Data, "response.id").String())
	require.NotContains(t, rec.Body.String(), "response.completed")
	require.NotContains(t, rec.Body.String(), `"code":"succeeded"`)
}

func TestOpenAIResponsesImageProgressWriterRewritePreservesAllSummaryParts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")

	require.NoError(t, writer.EmitReasoningDelta("正在上传参考图 1", false))
	require.NoError(t, writer.EmitReasoningDelta(" 耗时: 1200ms\r\n", true))
	require.NoError(t, writer.EmitReasoningDelta("生成任务已提交\r\n", true))

	body, err := writer.RewriteResponseBody([]byte(`{"id":"resp_old","created_at":0,"output":[{"id":"ig_old","type":"image_generation_call","status":"completed","result":"aGVsbG8="}]}`))
	require.NoError(t, err)
	require.Len(t, gjson.GetBytes(body, "output.0.summary").Array(), 2)
	require.Equal(t, "正在上传参考图 1 耗时: 1200ms", gjson.GetBytes(body, "output.0.summary.0.text").String())
	require.Equal(t, "生成任务已提交", gjson.GetBytes(body, "output.0.summary.1.text").String())
	require.NotContains(t, gjson.GetBytes(body, "output.0.summary.0.text").String(), "\r")
	require.NotContains(t, gjson.GetBytes(body, "output.0.summary.0.text").String(), "\n")
}

func TestOpenAIResponsesImageProgressWriterIgnoresProgressAfterCloseAndCloseIsIdempotent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")

	require.NoError(t, writer.EmitReasoningDelta("正在上传参考图", true))
	beforeClose := rec.Body.String()
	require.NoError(t, writer.CloseReasoning())
	afterClose := rec.Body.String()
	require.NotEqual(t, beforeClose, afterClose)
	require.NoError(t, writer.CloseReasoning())
	require.Equal(t, afterClose, rec.Body.String())

	require.NoError(t, writer.EmitReasoning("不得追加到已完成 reasoning"))
	require.NoError(t, writer.EmitReasoningDelta("不得追加到已完成 reasoning", true))
	require.Equal(t, afterClose, rec.Body.String())

	body, err := writer.RewriteResponseBody([]byte(`{"id":"resp_old","created_at":0,"output":[{"id":"ig_old","type":"image_generation_call","status":"completed","result":"aGVsbG8="}]}`))
	require.NoError(t, err)
	require.Equal(t, "正在上传参考图", gjson.GetBytes(body, "output.0.summary.0.text").String())
	require.Len(t, gjson.GetBytes(body, "output.0.summary").Array(), 1)
}

func TestBuildOpenAIResponsesImageResponseBody(t *testing.T) {
	items := []openAIImageOutputItem{{
		B64JSON:       "aGVsbG8=",
		RevisedPrompt: "draw a cat",
		OutputFormat:  "png",
	}}

	body, err := buildOpenAIResponsesImageResponseBody("gpt-image-2", items, OpenAIUsage{ImageOutputTokens: 1})
	require.NoError(t, err)
	require.True(t, gjson.ValidBytes(body))
	require.Equal(t, "response", gjson.GetBytes(body, "object").String())
	require.Equal(t, "completed", gjson.GetBytes(body, "status").String())
	require.Equal(t, "gpt-image-2", gjson.GetBytes(body, "model").String())
	require.Equal(t, "image_generation_call", gjson.GetBytes(body, "output.0.type").String())
	require.Equal(t, "completed", gjson.GetBytes(body, "output.0.status").String())
	require.Equal(t, "aGVsbG8=", gjson.GetBytes(body, "output.0.result").String())
	require.Equal(t, "draw a cat", gjson.GetBytes(body, "output.0.revised_prompt").String())
	require.Equal(t, int64(1), gjson.GetBytes(body, "usage.output_tokens_details.image_tokens").Int())
}

func TestWriteOpenAIResponsesImageSSEEventFlushesEachEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	err := writeOpenAIResponsesImageSSEEvent(c, "response.created", map[string]any{
		"type": "response.created",
	})
	require.NoError(t, err)
	require.True(t, rec.Flushed)
	require.Contains(t, rec.Body.String(), "event: response.created\n")
}

func TestParseOpenAIResponsesImageRequest(t *testing.T) {
	outputCompression := 65
	partialImages := 2

	tests := []struct {
		name                  string
		body                  []byte
		wantModel             string
		wantPrompt            string
		wantStream            bool
		wantEndpoint          string
		wantImages            []string
		wantBackground        string
		wantOutputFormat      string
		wantModeration        string
		wantInputFidelity     string
		wantOutputCompression *int
		wantPartialImages     *int
		wantErr               string
	}{
		{
			name:         "top level prompt",
			body:         []byte(`{"model":"gpt-image-2","prompt":"draw a cat","size":"1024x1024","stream":true}`),
			wantModel:    "gpt-image-2",
			wantPrompt:   "draw a cat",
			wantStream:   true,
			wantEndpoint: openAIImagesGenerationsEndpoint,
		},
		{
			name:         "responses input string",
			body:         []byte(`{"model":"gpt-image-2","input":"draw a dog"}`),
			wantModel:    "gpt-image-2",
			wantPrompt:   "draw a dog",
			wantEndpoint: openAIImagesGenerationsEndpoint,
		},
		{
			name:         "responses message string content",
			body:         []byte(`{"model":"gpt-image-2","input":[{"role":"user","content":"draw a skyline"}]}`),
			wantModel:    "gpt-image-2",
			wantPrompt:   "draw a skyline",
			wantEndpoint: openAIImagesGenerationsEndpoint,
		},
		{
			name:                  "responses message content parts preserve image native options",
			body:                  []byte(`{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"input_text","text":"replace background"},{"type":"input_image","image_url":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+iA0QAAAAASUVORK5CYII="}]}],"background":"transparent","output_format":"png","moderation":"low","input_fidelity":"high","output_compression":65,"partial_images":2}`),
			wantModel:             "gpt-image-2",
			wantPrompt:            "replace background",
			wantEndpoint:          openAIImagesEditsEndpoint,
			wantImages:            []string{"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+iA0QAAAAASUVORK5CYII="},
			wantBackground:        "transparent",
			wantOutputFormat:      "png",
			wantModeration:        "low",
			wantInputFidelity:     "high",
			wantOutputCompression: &outputCompression,
			wantPartialImages:     &partialImages,
		},
		{
			name:    "non image model is rejected by parser",
			body:    []byte(`{"model":"gpt-5.4-mini","input":"hi"}`),
			wantErr: "responses image route requires an image model",
		},
		{
			name:    "missing prompt or input text",
			body:    []byte(`{"model":"gpt-image-2","input":[]}`),
			wantErr: "prompt or input text is required",
		},
		{
			name:    "input_text missing text is rejected",
			body:    []byte(`{"model":"gpt-image-2","prompt":"draw a cat","input":[{"role":"user","content":[{"type":"input_text"}]}]}`),
			wantErr: "input_text text is required",
		},
		{
			name:    "unsupported input image reference is rejected",
			body:    []byte(`{"model":"gpt-image-2","prompt":"draw a cat","input":[{"role":"user","content":[{"type":"input_image","image_url":{"file_id":"file-123"}}]}]}`),
			wantErr: "input_image file_id is not supported",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseOpenAIResponsesImageRequest(tc.body)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantModel, got.Model)
			require.Equal(t, tc.wantPrompt, got.Prompt)
			require.Equal(t, tc.wantStream, got.Stream)
			require.Equal(t, tc.wantEndpoint, got.Endpoint)
			require.Equal(t, OpenAIImagesCapabilityBasic, got.RequiredCapability)
			require.Equal(t, tc.wantImages, got.InputImageURLs)
			require.Equal(t, tc.wantBackground, got.Background)
			require.Equal(t, tc.wantOutputFormat, got.OutputFormat)
			require.Equal(t, tc.wantModeration, got.Moderation)
			require.Equal(t, tc.wantInputFidelity, got.InputFidelity)
			if tc.wantOutputCompression != nil {
				require.NotNil(t, got.OutputCompression)
				require.Equal(t, *tc.wantOutputCompression, *got.OutputCompression)
			} else {
				require.Nil(t, got.OutputCompression)
			}
			if tc.wantPartialImages != nil {
				require.NotNil(t, got.PartialImages)
				require.Equal(t, *tc.wantPartialImages, *got.PartialImages)
			} else {
				require.Nil(t, got.PartialImages)
			}

		})
	}
}
