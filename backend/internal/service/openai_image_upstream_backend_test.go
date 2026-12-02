package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestForwardOpenAIImageToBackend(t *testing.T) {
	testForwardOpenAIImageToBackend(t, false)
}

func testForwardOpenAIImageToBackend(t *testing.T, pollConversation bool) {
	t.Helper()

	t.Run("rejects nil task", func(t *testing.T) {
		svc := &OpenAIGatewayService{}

		result, err := svc.ForwardOpenAIImageToBackend(context.Background(), testOpenAIImageBackendAccount(), nil, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "image task is required")
	})

	t.Run("rejects nil account", func(t *testing.T) {
		svc := &OpenAIGatewayService{}
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}

		result, err := svc.ForwardOpenAIImageToBackend(context.Background(), nil, task, "")
		require.Nil(t, result)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
	})

	t.Run("rejects non backend oauth account", func(t *testing.T) {
		svc := &OpenAIGatewayService{}
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}

		result, err := svc.ForwardOpenAIImageToBackend(context.Background(), &Account{
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "sk-test"},
		}, task, "")
		require.Nil(t, result)
		var failoverErr2 *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr2)
	})

	t.Run("drops backend unsupported options and continues", func(t *testing.T) {
		var preparedPrompt string
		var conversationUserID string
		client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case openAIChatGPTStartURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
			case openAIChatGPTChatRequirementsURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
			case openAIChatGPTConversationPrepareURL:
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				preparedPrompt = gjson.GetBytes(body, "partial_query.content.parts.0").String()
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
			case openAIChatGPTConversationURL:
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.Equal(t, "draw a cat\n\nImage size: 1792*1024\nStyle: vivid\nQuality: high\nBackground: transparent", gjson.GetBytes(body, "messages.0.content.parts.0").String())
				conversationUserID = gjson.GetBytes(body, "messages.0.id").String()
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, openAIImageBackendTestConversationSSE(pollConversation, "conv_backend", conversationUserID)), nil
			case "https://chatgpt.com/backend-api/conversation/conv_backend":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, openAIImageBackendTestConversationDetail(strings.TrimPrefix(req.URL.Path, "/backend-api/conversation/"), conversationUserID)), nil
			case openAIChatGPTFilesURL + "/output-image/download":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/generated.png"}`)), nil
			case "https://files.oaiusercontent.com/generated.png":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
			default:
				t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
				return nil, nil
			}
		})
		withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
			return client, nil
		})

		svc := &OpenAIGatewayService{}
		observedEndpoint := ""
		ctx := context.WithValue(context.Background(), openAIImageRouteObserverKey{}, func(endpoint string, status int) {
			observedEndpoint = endpoint
			require.Zero(t, status)
		})
		result, err := svc.ForwardOpenAIImageToBackend(ctx, testOpenAIImageBackendAccount(), &OpenAIImageTask{
			Downstream:       OpenAIImageProtocolResponses,
			Model:            "gpt-image-2",
			Prompt:           "draw a cat",
			Endpoint:         openAIImagesGenerationsEndpoint,
			ResponseFormat:   "b64_json",
			Size:             "1792*1024",
			ExplicitSize:     true,
			Quality:          "high",
			Background:       "transparent",
			OutputFormat:     "png",
			Moderation:       "low",
			InputFidelity:    "high",
			Style:            "vivid",
			HasNativeOptions: true,
			N:                1,
		}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, openAIImageBackendUpstreamEndpoint, observedEndpoint)
		require.Equal(t, result.UpstreamEndpoint, observedEndpoint)
		require.Equal(t, "1792*1024", result.ImageInputSize)
		require.True(t, result.imageInputSizeCaptured)
		require.Equal(t, []string{"1x1"}, result.ImageOutputSizes)
		require.Equal(t, "draw a cat\n\nImage size: 1792*1024\nStyle: vivid\nQuality: high\nBackground: transparent", preparedPrompt)
		require.Equal(t, OpenAIImageProtocolBackend, result.UpstreamProtocol)
		require.Equal(t, 1, result.ImageCount)
		require.Equal(t, "2K", result.ImageSize)
		require.Nil(t, result.ReasoningEffort)
		require.Len(t, result.Images, 1)
	})

	t.Run("returns failover error after semantic progress on chat requirements 429", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
			authz := strings.TrimSpace(req.Header.Get("Authorization"))
			switch req.URL.String() {
			case openAIChatGPTStartURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
			case openAIChatGPTChatRequirementsURL:
				require.Contains(t, authz, "fail-token")
				return newOpenAIImageTestHTTPResponse(req, http.StatusTooManyRequests, nil, []byte(`{"detail":"account rate limited"}`)), nil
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
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
		ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
		c.Request = req.WithContext(ctx)

		svc := &OpenAIGatewayService{}
		result, err := svc.ForwardOpenAIImageToBackend(ctx, &Account{
			ID:          120,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{"access_token": "fail-token", "plan_type": "free"},
			Extra:       map[string]any{openAIOAuthWebBackendEnabledExtraKey: true},
		}, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
			Stream:         true,
		}, "")
		require.Nil(t, result)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
		require.True(t, writer.HasSemanticOutput())

		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		require.GreaterOrEqual(t, len(events), 4)
		require.Equal(t, "response.created", events[0].Name)
		require.Equal(t, "response.output_item.added", events[1].Name)
		require.Equal(t, "reasoning", gjson.Get(events[1].Data, "item.type").String())
		require.Equal(t, "response.reasoning_summary_part.added", events[2].Name)
		require.Equal(t, "response.reasoning_summary_text.delta", events[3].Name)
		require.Equal(t, "准备生成图片", gjson.Get(events[3].Data, "delta").String())
	})

	t.Run("stream progress metadata refreshes account identity before created event", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		client, _ := newOpenAIImageBackendSuccessClient(t, openAIImageBackendTestConversationSSE(pollConversation, "conv_backend"))
		withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
			return client, nil
		})

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
		writer.SetRouteMetadata(map[string]any{
			"route":      string(OpenAIImageProtocolBackend),
			"account":    "stale-paid-account",
			"account_id": int64(1685),
			"upstream":   openAIImageBackendUpstreamEndpoint,
		})
		ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
		c.Request = req.WithContext(ctx)

		account := testOpenAIImageBackendAccount()
		account.ID = 1686
		account.Name = "backend-enabled-account"
		svc := &OpenAIGatewayService{}
		result, err := svc.ForwardOpenAIImageToBackend(ctx, account, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
			Stream:         true,
		}, "")
		require.NoError(t, err)
		require.NotNil(t, result)

		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		require.NotEmpty(t, events)
		require.Equal(t, "response.created", events[0].Name)
		metadata := gjson.Get(events[0].Data, "response.metadata")
		require.Equal(t, "backend-enabled-account", metadata.Get("account").String())
		require.Equal(t, int64(1686), metadata.Get("account_id").Int())
		require.Equal(t, string(OpenAIImageProtocolBackend), metadata.Get("route").String())
		require.Equal(t, openAIImageBackendUpstreamEndpoint, metadata.Get("upstream").String())
	})

	t.Run("success without gin context", func(t *testing.T) {
		client, backendCalls := newOpenAIImageBackendSuccessClient(t, openAIImageBackendTestConversationSSE(pollConversation, "conv_backend"))
		withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
			return client, nil
		})

		svc := &OpenAIGatewayService{}
		result, err := svc.ForwardOpenAIImageToBackend(context.Background(), testOpenAIImageBackendAccount(), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
		}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.GreaterOrEqual(t, backendCalls.Load(), int32(1))
		require.Equal(t, OpenAIImageProtocolBackend, result.UpstreamProtocol)
		require.Equal(t, "/backend-api/f/conversation", result.UpstreamEndpoint)
		require.Equal(t, "gpt-image-2", result.Model)
		require.Equal(t, "auto", result.UpstreamModel)
		require.Equal(t, 1, result.ImageCount)
		require.Equal(t, "2K", result.ImageSize)
		require.Zero(t, result.Usage.ImageOutputTokens)
		require.Len(t, result.Images, 1)
		require.Equal(t, openAIImageBackendTestPNGBase64, result.Images[0].B64JSON)
		require.Equal(t, "png", result.Images[0].OutputFormat)
		require.Equal(t, "image/png", result.Images[0].MIMEType)
	})

	t.Run("sniffs reference image metadata for backend upload", func(t *testing.T) {
		inputPNG, err := base64.StdEncoding.DecodeString(openAIImagesTestPNGBase64)
		require.NoError(t, err)

		var createUploadBody []byte
		var conversationBody []byte
		var uploadContentType string
		client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case openAIChatGPTStartURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
			case openAIChatGPTChatRequirementsURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
			case openAIChatGPTConversationPrepareURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
			case openAIChatGPTFilesURL:
				createUploadBody, err = io.ReadAll(req.Body)
				require.NoError(t, err)
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"file_id":"input-file","upload_url":"https://upload.example.com/input-file"}`)), nil
			case "https://upload.example.com/input-file":
				uploadContentType = req.Header.Get("Content-Type")
				return newOpenAIImageTestHTTPResponse(req, http.StatusCreated, http.Header{"Content-Type": []string{"application/json"}}, []byte(`{"ok":true}`)), nil
			case openAIChatGPTFilesURL + "/input-file/uploaded":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
			case openAIChatGPTConversationURL:
				conversationBody, err = io.ReadAll(req.Body)
				require.NoError(t, err)
				stream := openAIImageBackendTestConversationSSE(false, "conv_sniffed_upload", gjson.GetBytes(conversationBody, "messages.0.id").String())
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, []byte(strings.ReplaceAll(string(stream), "output-image", "output-file"))), nil
			case "https://chatgpt.com/backend-api/conversation/conv_sniffed_upload":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{
					"mapping": {
						"tool_1": {
							"message": {
								"author": {"role": "tool"},
								"metadata": {"async_task_type": "image_gen", "image_gen_title": "edit the image"},
								"content": {
									"content_type": "multimodal_text",
									"parts": [{"asset_pointer": "file-service://output-file"}]
								},
								"create_time": 1
							}
						}
					}
				}`)), nil
			case openAIChatGPTFilesURL + "/output-file/download":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/generated-sniffed.png"}`)), nil
			case "https://files.oaiusercontent.com/generated-sniffed.png":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
			default:
				t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
				return nil, nil
			}
		})
		withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
			return client, nil
		})

		svc := &OpenAIGatewayService{}
		result, err := svc.ForwardOpenAIImageToBackend(context.Background(), testOpenAIImageBackendAccount(), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "edit the image",
			Endpoint:       openAIImagesEditsEndpoint,
			ResponseFormat: "b64_json",
			Uploads: []OpenAIImagesUpload{{
				FieldName: "image",
				FileName:  "input.png",
				Data:      inputPNG,
			}},
			N: 1,
		}, "")
		require.NoError(t, err)
		require.NotNil(t, result)

		require.Equal(t, "image/png", uploadContentType)
		require.Equal(t, int64(1), gjson.GetBytes(createUploadBody, "width").Int())
		require.Equal(t, int64(1), gjson.GetBytes(createUploadBody, "height").Int())
		require.Equal(t, "image_asset_pointer", gjson.GetBytes(conversationBody, "messages.0.content.parts.0.content_type").String())
		require.Equal(t, int64(1), gjson.GetBytes(conversationBody, "messages.0.content.parts.0.width").Int())
		require.Equal(t, int64(1), gjson.GetBytes(conversationBody, "messages.0.content.parts.0.height").Int())
		require.Equal(t, "image/png", gjson.GetBytes(conversationBody, "messages.0.metadata.attachments.0.mimeType").String())
	})

	t.Run("emits responses progress lifecycle for backend stream execution", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case openAIChatGPTStartURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
			case openAIChatGPTChatRequirementsURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
			case openAIChatGPTConversationPrepareURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
			case openAIChatGPTFilesURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"file_id":"input-file","upload_url":"https://upload.example.com/input-file"}`)), nil
			case "https://upload.example.com/input-file":
				return newOpenAIImageTestHTTPResponse(req, http.StatusCreated, http.Header{"Content-Type": []string{"application/json"}}, []byte(`{"ok":true}`)), nil
			case openAIChatGPTFilesURL + "/input-file/uploaded":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
			case openAIChatGPTConversationURL:
				stream := openAIImageBackendTestConversationSSE(false, "conv_progress", openAIImageBackendTestRequestUserID(t, req))
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, []byte(strings.ReplaceAll(string(stream), "output-image", "output-file"))), nil
			case "https://chatgpt.com/backend-api/conversation/conv_progress":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{
					"mapping": {
						"tool_1": {
							"message": {
								"author": {"role": "tool"},
								"metadata": {"async_task_type": "image_gen", "image_gen_title": "refined cat"},
								"content": {
									"content_type": "multimodal_text",
									"parts": [{"asset_pointer": "file-service://output-file"}]
								},
								"create_time": 1
							}
						}
					}
				}`)), nil
			case openAIChatGPTFilesURL + "/output-file/download":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/generated-progress.png"}`)), nil
			case "https://files.oaiusercontent.com/generated-progress.png":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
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
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
		ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
		c.Request = req.WithContext(ctx)

		svc := &OpenAIGatewayService{}
		task := &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "replace the background",
			Endpoint:       openAIImagesEditsEndpoint,
			ResponseFormat: "b64_json",
			Uploads: []OpenAIImagesUpload{{
				FieldName:   "image",
				FileName:    "input.png",
				ContentType: "image/png",
				Data:        []byte("INPUTPNG"),
				Width:       1,
				Height:      1,
			}},
			N:      1,
			Stream: true,
		}
		result, err := svc.ForwardOpenAIImageToBackend(ctx, testOpenAIImageBackendAccount(), task, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Len(t, result.Images, 1)
		require.NoError(t, WriteOpenAIImageResponsesEgress(c, task, result))

		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		require.GreaterOrEqual(t, len(events), 7)
		require.Equal(t, "response.created", events[0].Name)
		reasoningDeltas := make([]string, 0, len(events))
		for _, event := range events {
			if event.Name == "response.reasoning_summary_text.delta" {
				requireOpenAIImageReasoningDeltaOfficialFields(t, event)
				reasoningDeltas = append(reasoningDeltas, gjson.Get(event.Data, "delta").String())
			}
		}
		require.Contains(t, reasoningDeltas, "准备生成图片")
		require.Contains(t, reasoningDeltas, "正在上传 input.png")
		require.Contains(t, reasoningDeltas, "参考图上传完成")
		require.Contains(t, reasoningDeltas, "生成图片中")
		require.Contains(t, reasoningDeltas, "下载第 1 张结果图")
	})

	if pollConversation {
		t.Run("emits retry progress when backend reference upload transiently fails", func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			var createUploadCalls int
			client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
				switch req.URL.String() {
				case openAIChatGPTStartURL:
					return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
				case openAIChatGPTChatRequirementsURL:
					return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
				case openAIChatGPTConversationPrepareURL:
					return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
				case openAIChatGPTFilesURL:
					require.Equal(t, http.MethodPost, req.Method)
					createUploadCalls++
					if createUploadCalls == 1 {
						return newOpenAIImageTestHTTPResponse(req, http.StatusServiceUnavailable, nil, []byte(`{"detail":"temporary overload"}`)), nil
					}
					return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"file_id":"input-file","upload_url":"https://upload.example.com/input-file"}`)), nil
				case "https://upload.example.com/input-file":
					require.Equal(t, http.MethodPut, req.Method)
					return newOpenAIImageTestHTTPResponse(req, http.StatusCreated, http.Header{"Content-Type": []string{"application/json"}}, []byte(`{"ok":true}`)), nil
				case openAIChatGPTFilesURL + "/input-file/uploaded":
					require.Equal(t, http.MethodPost, req.Method)
					return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
				case openAIChatGPTConversationURL:
					stream := openAIImageBackendTestConversationSSE(false, "conv_retry_progress", openAIImageBackendTestRequestUserID(t, req))
					return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, []byte(strings.ReplaceAll(string(stream), "output-image", "output-file"))), nil
				case "https://chatgpt.com/backend-api/conversation/conv_retry_progress":
					return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{
					"mapping": {
						"tool_1": {
							"message": {
								"author": {"role": "tool"},
								"metadata": {"async_task_type": "image_gen", "image_gen_title": "refined cat"},
								"content": {
									"content_type": "multimodal_text",
									"parts": [{"asset_pointer": "file-service://output-file"}]
								},
								"create_time": 1
							}
						}
					}
				}`)), nil
				case openAIChatGPTFilesURL + "/output-file/download":
					return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/generated-retry-progress.png"}`)), nil
				case "https://files.oaiusercontent.com/generated-retry-progress.png":
					return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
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
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
			ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
			c.Request = req.WithContext(ctx)

			svc := &OpenAIGatewayService{}
			result, err := svc.ForwardOpenAIImageToBackend(ctx, testOpenAIImageBackendAccount(), &OpenAIImageTask{
				Downstream:     OpenAIImageProtocolResponses,
				Model:          "gpt-image-2",
				Prompt:         "replace the background",
				Endpoint:       openAIImagesEditsEndpoint,
				ResponseFormat: "b64_json",
				Uploads: []OpenAIImagesUpload{{
					FieldName:   "image",
					FileName:    "input.png",
					ContentType: "image/png",
					Data:        []byte("INPUTPNG"),
					Width:       1,
					Height:      1,
				}},
				N:      1,
				Stream: true,
			}, "")
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Len(t, result.Images, 1)
			require.Equal(t, 2, createUploadCalls)

			events := parseOpenAIImageTestSSEEvents(rec.Body.String())
			var retryDelta string
			for _, event := range events {
				if event.Name != "response.reasoning_summary_text.delta" {
					continue
				}
				delta := gjson.Get(event.Data, "delta").String()
				if strings.Contains(delta, "正在重试第 2/3 次") {
					retryDelta = delta
					break
				}
			}
			require.NotEmpty(t, retryDelta, "expected uploading_input_retry reasoning delta in %s", rec.Body.String())
			require.Contains(t, retryDelta, "参考图上传失败")
			require.Contains(t, retryDelta, "正在重试第 2/3 次")
		})
	}

	t.Run("filters uploaded input pointers from stream and keeps outputs", func(t *testing.T) {
		client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case openAIChatGPTStartURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
			case openAIChatGPTChatRequirementsURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
			case openAIChatGPTConversationPrepareURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
			case openAIChatGPTFilesURL:
				require.Equal(t, http.MethodPost, req.Method)
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"file_id":"input-file","upload_url":"https://upload.example.com/input-file"}`)), nil
			case "https://upload.example.com/input-file":
				require.Equal(t, http.MethodPut, req.Method)
				return newOpenAIImageTestHTTPResponse(req, http.StatusCreated, http.Header{"Content-Type": []string{"application/json"}}, []byte(`{"ok":true}`)), nil
			case openAIChatGPTFilesURL + "/input-file/uploaded":
				require.Equal(t, http.MethodPost, req.Method)
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
			case openAIChatGPTConversationURL:
				seed := openAIImageBackendTestRequestUserID(t, req)
				stream := fmt.Sprintf(`data: {"conversation_id":"conv_stream_filtered","message":{"id":"tool_1","parent_id":%q,"author":{"role":"tool"},"metadata":{"async_task_type":"image_gen","image_gen_title":"refined cat"},"content":{"content_type":"multimodal_text","parts":[{"asset_pointer":"file-service://input-file"},{"asset_pointer":"file-service://output-file"}]}}}`+"\n\ndata: [DONE]\n\n", seed)
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, []byte(stream)), nil
			case "https://chatgpt.com/backend-api/conversation/conv_stream_filtered":
				return newOpenAIImageTestHTTPResponse(req, http.StatusBadRequest, nil, []byte(`{"detail":"conversation expired"}`)), nil
			case openAIChatGPTFilesURL + "/input-file/download":
				t.Fatalf("unexpected input file download request: %s", req.URL.String())
				return nil, nil
			case openAIChatGPTFilesURL + "/output-file/download":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/generated-stream.png"}`)), nil
			case "https://files.oaiusercontent.com/generated-stream.png":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
			default:
				t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
				return nil, nil
			}
		})
		withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
			return client, nil
		})

		svc := &OpenAIGatewayService{}
		result, err := svc.ForwardOpenAIImageToBackend(context.Background(), testOpenAIImageBackendAccount(), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "replace the background",
			Endpoint:       openAIImagesEditsEndpoint,
			ResponseFormat: "b64_json",
			Uploads: []OpenAIImagesUpload{{
				FieldName:   "image",
				FileName:    "input.png",
				ContentType: "image/png",
				Data:        []byte("INPUTPNG"),
				Width:       1,
				Height:      1,
			}},
			N: 1,
		}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Len(t, result.Images, 1)
		require.Equal(t, openAIImageBackendTestPNGBase64, result.Images[0].B64JSON)
		require.Equal(t, "refined cat", result.Images[0].RevisedPrompt)
	})
}

func TestOpenAIImageBackendModelMapping_FallbackWarnings(t *testing.T) {
	testCases := []struct {
		name          string
		repoValues    map[string]string
		settingSvcNil bool
		wantReason    string
		wantError     bool
	}{
		{
			name:       "warns when config is missing",
			repoValues: map[string]string{},
			wantReason: "config_not_configured",
		},
		{
			name:       "warns when all stored configs are invalid",
			repoValues: map[string]string{SettingKeyOpenAIImageBackendModelMappingConfig: `{invalid-json}`},
			wantReason: "config_not_configured",
		},
		{
			name:       "warns when stored config is empty",
			repoValues: map[string]string{SettingKeyOpenAIImageBackendModelMappingConfig: "   "},
			wantReason: "config_not_configured",
		},
		{
			name:       "warns when config is default empty",
			repoValues: map[string]string{SettingKeyOpenAIImageBackendModelMappingConfig: `{}`},
			wantReason: "config_default_auto",
		},
		{
			name:       "warns when config is semantic empty",
			repoValues: map[string]string{SettingKeyOpenAIImageBackendModelMappingConfig: `{"default_model":" auto ","model_mapping":{"   ":"gpt-5"}}`},
			wantReason: "config_default_auto",
		},
		{
			name:          "warns when setting service is nil",
			settingSvcNil: true,
			wantReason:    "setting_service_nil",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			sink, cleanup := captureStructuredLog(t)
			defer cleanup()

			svc := &OpenAIGatewayService{}
			if !tc.settingSvcNil {
				repo := newOpenAIImageBackendModelMappingRepoStub()
				for key, value := range tc.repoValues {
					repo.values[key] = value
				}
				svc.settingService = NewSettingService(repo, &config.Config{})
			}

			resolved := svc.resolveOpenAIImageBackendPayloadModel(context.Background(), "gpt-image-2")
			require.Equal(t, "auto", resolved)
			require.True(t, sink.ContainsMessageAtLevel("OpenAI backend image model mapping unavailable, fallback to auto", "warn"))
			require.False(t, sink.ContainsMessageAtLevel("OpenAI backend image model mapping unavailable, fallback to auto", "error"))
			require.True(t, sink.ContainsFieldValue("reason", tc.wantReason))
			require.True(t, sink.ContainsFieldValue("fallback_model", "auto"))
			require.False(t, sink.ContainsField("error"))
		})
	}
}

func TestOpenAIImageBackendPayloadModel_FallsBackWhenCanonicalInvalid(t *testing.T) {
	testCases := []struct {
		name         string
		canonicalRaw string
		legacyKey    string
		legacyRaw    string
		want         string
	}{
		{
			name:         "bad canonical falls back to legacy",
			canonicalRaw: `{invalid-json}`,
			legacyKey:    SettingKeyOpenAIImageBackendModelMapping,
			legacyRaw:    `{"default_model":"legacy-default","model_mapping":{"gpt-image-2":"legacy-target"}}`,
			want:         "legacy-target",
		},
		{
			name:         "empty canonical falls back to legacy",
			canonicalRaw: `{}`,
			legacyKey:    SettingKeyOpenAIImageBackendModelMapping,
			legacyRaw:    `{"default_model":"legacy-default","model_mapping":{"gpt-image-2":"legacy-target"}}`,
			want:         "legacy-target",
		},
		{
			name:         "semantic empty canonical falls back to legacy",
			canonicalRaw: `{"default_model":"auto","model_mapping":{}}`,
			legacyKey:    SettingKeyOpenAIImageBackendModelMapping,
			legacyRaw:    `{"default_model":"legacy-default","model_mapping":{"gpt-image-2":"legacy-target"}}`,
			want:         "legacy-target",
		},
		{
			name:         "blank canonical and bad legacy fall back to older legacy",
			canonicalRaw: " \n\t ",
			legacyKey:    SettingKeyOpenAIImageBackendModelMappingConfig,
			legacyRaw:    `{"default_model":"older-legacy-default","model_mapping":{"gpt-image-2":"older-legacy-target"}}`,
			want:         "older-legacy-target",
		},
		{
			name:         "semantic empty canonical and semantic empty legacy fall back to older legacy",
			canonicalRaw: `{}`,
			legacyKey:    SettingKeyOpenAIImageBackendModelMappingConfig,
			legacyRaw:    `{"default_model":"older-legacy-default","model_mapping":{"gpt-image-2":"older-legacy-target"}}`,
			want:         "older-legacy-target",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newOpenAIImageBackendModelMappingRepoStub()
			repo.values[SettingKeyOpenAIWebBackendModelMapping] = tc.canonicalRaw
			if tc.legacyKey == SettingKeyOpenAIImageBackendModelMappingConfig {
				repo.values[SettingKeyOpenAIImageBackendModelMapping] = `{malformed`
				if strings.Contains(tc.name, "semantic empty legacy") {
					repo.values[SettingKeyOpenAIImageBackendModelMapping] = `{"default_model":"auto","model_mapping":{}}`
				}
			}
			repo.values[tc.legacyKey] = tc.legacyRaw
			svc := &OpenAIGatewayService{settingService: NewSettingService(repo, &config.Config{})}

			resolved := svc.resolveOpenAIImageBackendPayloadModel(context.Background(), "gpt-image-2")
			require.Equal(t, tc.want, resolved)
		})
	}
}

func openAIImageBackendTestRequestUserID(t *testing.T, request *http.Request) string {
	t.Helper()
	body, err := io.ReadAll(request.Body)
	require.NoError(t, err)
	_ = request.Body.Close()
	request.Body = io.NopCloser(strings.NewReader(string(body)))
	var payload map[string]any
	require.NoError(t, json.Unmarshal(body, &payload))
	seed := openAIImageBackendUserMessageID(payload)
	require.NotEmpty(t, seed, "fixture must use the submitted user message ID")
	return seed
}

const openAIImageBackendTestPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+ip1sAAAAASUVORK5CYII="

func openAIImageBackendTestPNG(t *testing.T) []byte {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(openAIImageBackendTestPNGBase64)
	require.NoError(t, err)
	return data
}

const openAIImageBackendTestUserPlaceholder = "backend-fixture-user-placeholder"

func openAIImageBackendTestConversationSSE(pollConversation bool, conversationID string, userMessageIDs ...string) []byte {
	if pollConversation {
		return []byte(fmt.Sprintf("data: {\"conversation_id\":%q}\n\ndata: [DONE]\n\n", conversationID))
	}
	userID := openAIImageBackendTestUserPlaceholder
	if len(userMessageIDs) > 0 {
		userID = userMessageIDs[0]
	}
	return []byte(fmt.Sprintf(`data: {"conversation_id":%q,"message":{"id":"tool_1","parent_id":%q,"author":{"role":"tool"},"status":"finished_successfully","metadata":{"async_task_type":"image_gen","image_gen_title":"draw a cat"},"content":{"content_type":"multimodal_text","parts":[{"asset_pointer":"file-service://output-image"}]}}}`+"\n\ndata: [DONE]\n\n", conversationID, userID))
}

func openAIImageBackendTestConversationDetail(conversationID, userID string) []byte {
	return []byte(fmt.Sprintf(`{
		"id":%q,"current_node":"tool_1","mapping":{
			%q:{"id":%q,"message":{"id":%q,"author":{"role":"user"},"content":{"content_type":"text","parts":["draw"]}}},
			"tool_1":{"id":"tool_1","parent":%q,"message":{"id":"tool_1","parent_id":%q,"author":{"role":"tool"},"metadata":{"async_task_type":"image_gen","image_gen_title":"draw a cat"},"content":{"content_type":"multimodal_text","parts":[{"asset_pointer":"file-service://output-image"}]},"create_time":1}}
		}
	}`, conversationID, userID, userID, userID, userID, userID))
}

func TestOpenAIImageBackendModelMapping(t *testing.T) {
	testOpenAIImageBackendModelMapping(t, false)
}

func testOpenAIImageBackendModelMapping(t *testing.T, pollConversation bool) {
	t.Helper()

	t.Run("uses effective request model for backend mapping when channel model overrides task model", func(t *testing.T) {
		repo := newOpenAIImageBackendModelMappingRepoStub()
		repo.values[SettingKeyOpenAIImageBackendModelMappingConfig] = `{"default_model":"auto","model_mapping":{"gpt-image-2":"gpt-5.4"}}`

		var prepareModel string
		var conversationModel string
		var conversationUserID string
		client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case openAIChatGPTStartURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
			case openAIChatGPTChatRequirementsURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
			case openAIChatGPTConversationPrepareURL:
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				prepareModel = gjson.GetBytes(body, "model").String()
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
			case openAIChatGPTConversationURL:
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				conversationModel = gjson.GetBytes(body, "model").String()
				conversationUserID = gjson.GetBytes(body, "messages.0.id").String()
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, openAIImageBackendTestConversationSSE(pollConversation, "conv_backend_mapping", conversationUserID)), nil
			case "https://chatgpt.com/backend-api/conversation/conv_backend_mapping":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, openAIImageBackendTestConversationDetail(strings.TrimPrefix(req.URL.Path, "/backend-api/conversation/"), conversationUserID)), nil
			case openAIChatGPTFilesURL + "/output-image/download":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/generated-mapping.png"}`)), nil
			case "https://files.oaiusercontent.com/generated-mapping.png":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
			default:
				t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
				return nil, nil
			}
		})
		withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
			return client, nil
		})

		svc := &OpenAIGatewayService{settingService: NewSettingService(repo, &config.Config{})}
		result, err := svc.ForwardOpenAIImageToBackend(context.Background(), testOpenAIImageBackendAccount(), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2-original",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
		}, "gpt-image-2")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, "gpt-image-2-original", result.Model)
		require.Equal(t, "gpt-5.4", prepareModel)
		require.Equal(t, "gpt-5.4", conversationModel)
		require.Equal(t, "gpt-5.4", result.UpstreamModel)
	})

	t.Run("falls back to auto when mapping config parse fails", func(t *testing.T) {
		repo := newOpenAIImageBackendModelMappingRepoStub()
		repo.values[SettingKeyOpenAIImageBackendModelMappingConfig] = `{invalid-json}`

		var prepareModel string
		var conversationModel string
		var conversationUserID string
		client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case openAIChatGPTStartURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
			case openAIChatGPTChatRequirementsURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
			case openAIChatGPTConversationPrepareURL:
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				prepareModel = gjson.GetBytes(body, "model").String()
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
			case openAIChatGPTConversationURL:
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				conversationModel = gjson.GetBytes(body, "model").String()
				conversationUserID = gjson.GetBytes(body, "messages.0.id").String()
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, openAIImageBackendTestConversationSSE(pollConversation, "conv_backend_parse_fallback", conversationUserID)), nil
			case "https://chatgpt.com/backend-api/conversation/conv_backend_parse_fallback":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, openAIImageBackendTestConversationDetail(strings.TrimPrefix(req.URL.Path, "/backend-api/conversation/"), conversationUserID)), nil
			case openAIChatGPTFilesURL + "/output-image/download":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/generated-parse-fallback.png"}`)), nil
			case "https://files.oaiusercontent.com/generated-parse-fallback.png":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
			default:
				t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
				return nil, nil
			}
		})
		withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
			return client, nil
		})

		svc := &OpenAIGatewayService{settingService: NewSettingService(repo, &config.Config{})}
		result, err := svc.ForwardOpenAIImageToBackend(context.Background(), testOpenAIImageBackendAccount(), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
		}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, "gpt-image-2", result.Model)
		require.Equal(t, "auto", prepareModel)
		require.Equal(t, "auto", conversationModel)
		require.Equal(t, "auto", result.UpstreamModel)
	})

	t.Run("falls back to auto when mapping config is unavailable", func(t *testing.T) {
		sink, cleanup := captureStructuredLog(t)
		defer cleanup()

		var prepareModel string
		var conversationModel string
		var conversationUserID string
		client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case openAIChatGPTStartURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
			case openAIChatGPTChatRequirementsURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
			case openAIChatGPTConversationPrepareURL:
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				prepareModel = gjson.GetBytes(body, "model").String()
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
			case openAIChatGPTConversationURL:
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				conversationModel = gjson.GetBytes(body, "model").String()
				conversationUserID = gjson.GetBytes(body, "messages.0.id").String()
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, openAIImageBackendTestConversationSSE(pollConversation, "conv_backend_auto", conversationUserID)), nil
			case "https://chatgpt.com/backend-api/conversation/conv_backend_auto":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, openAIImageBackendTestConversationDetail(strings.TrimPrefix(req.URL.Path, "/backend-api/conversation/"), conversationUserID)), nil
			case openAIChatGPTFilesURL + "/output-image/download":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/generated-auto.png"}`)), nil
			case "https://files.oaiusercontent.com/generated-auto.png":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
			default:
				t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
				return nil, nil
			}
		})
		withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
			return client, nil
		})

		svc := &OpenAIGatewayService{}
		result, err := svc.ForwardOpenAIImageToBackend(context.Background(), testOpenAIImageBackendAccount(), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
		}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, "gpt-image-2", result.Model)
		require.Equal(t, "auto", prepareModel)
		require.Equal(t, "auto", conversationModel)
		require.Equal(t, "auto", result.UpstreamModel)
		require.True(t, sink.ContainsMessageAtLevel("OpenAI backend image model mapping unavailable", "warn"))
		require.True(t, sink.ContainsMessage("reason=setting_service_nil"))
	})
}

func TestOpenAIImageResultFromBackendExecution(t *testing.T) {
	t.Run("rejects empty results", func(t *testing.T) {
		result, err := openAIImageResultFromBackendExecution(nil)
		require.Nil(t, result)
		require.ErrorContains(t, err, "no result")

		result, err = openAIImageResultFromBackendExecution(&openAIImageBackendExecutionResult{})
		require.Nil(t, result)
		require.ErrorContains(t, err, "no images")
	})

	t.Run("maps backend fields into canonical result", func(t *testing.T) {
		firstTokenMs := 321
		reasoningEffort := "medium"
		duration := 42 * time.Millisecond
		backend := &openAIImageBackendExecutionResult{
			Items: []openAIImageOutputItem{{
				B64JSON:       "YmFzZTY0",
				URL:           "data:image/webp;base64,YmFzZTY0",
				RevisedPrompt: "revised prompt",
				OutputFormat:  "webp",
			}},
			RequestID:     "req_backend",
			Usage:         OpenAIUsage{ImageOutputTokens: 7},
			Model:         "gpt-image-2",
			UpstreamModel: "auto",
			ResponseHeaders: http.Header{
				"X-Request-Id": []string{"req_backend"},
			},
			Duration:        duration,
			FirstTokenMs:    &firstTokenMs,
			ImageCount:      3,
			ImageSize:       "2K",
			ReasoningEffort: &reasoningEffort,
		}

		result, err := openAIImageResultFromBackendExecution(backend)
		require.NoError(t, err)
		require.Equal(t, OpenAIImageProtocolBackend, result.UpstreamProtocol)
		require.Equal(t, "/backend-api/f/conversation", result.UpstreamEndpoint)
		require.Equal(t, "req_backend", result.RequestID)
		require.Equal(t, OpenAIUsage{ImageOutputTokens: 7}, result.Usage)
		require.Equal(t, "gpt-image-2", result.Model)
		require.Equal(t, "auto", result.UpstreamModel)
		require.Equal(t, "req_backend", result.ResponseHeaders.Get("X-Request-Id"))
		require.Equal(t, duration, result.Duration)
		require.NotNil(t, result.FirstTokenMs)
		require.Equal(t, firstTokenMs, *result.FirstTokenMs)
		require.Equal(t, 3, result.ImageCount)
		require.Equal(t, "2K", result.ImageSize)
		require.NotNil(t, result.ReasoningEffort)
		require.Equal(t, reasoningEffort, *result.ReasoningEffort)
		require.Len(t, result.Images, 1)
		require.Equal(t, "YmFzZTY0", result.Images[0].B64JSON)
		require.Equal(t, "data:image/webp;base64,YmFzZTY0", result.Images[0].URL)
		require.Equal(t, "revised prompt", result.Images[0].RevisedPrompt)
		require.Equal(t, "webp", result.Images[0].OutputFormat)
		require.Equal(t, "image/webp", result.Images[0].MIMEType)
	})
}

func TestBackendImageOutputDimensions(t *testing.T) {
	for _, format := range []string{"b64_json", "url"} {
		t.Run(format, func(t *testing.T) {
			downloads := 0
			client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
				require.Equal(t, "https://files.oaiusercontent.com/result.png", req.URL.String())
				downloads++
				data, err := base64.StdEncoding.DecodeString(excelImageTestPNGBase64)
				require.NoError(t, err)
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, data), nil
			})
			items, err := resolveOpenAIImageBackendOutputItems(context.Background(), client, nil, "", []openAIImagePointerInfo{
				{DownloadURL: "https://files.oaiusercontent.com/result.png", MimeType: "image/png"},
				{B64JSON: base64.StdEncoding.EncodeToString([]byte("unknown")), MimeType: "image/png"},
			}, format, 1024)
			require.NoError(t, err)
			require.Len(t, items, 2)
			require.Equal(t, 1, downloads)
			require.Equal(t, "1x1", items[0].Size)
			require.Empty(t, items[1].Size)
			backend := &openAIImageBackendExecutionResult{Items: items, ImageCount: 2, ImageSize: "2K", ImageInputSize: "1024x1024", ImageOutputSizes: []string{items[0].Size, items[1].Size}}
			result, err := openAIImageResultFromBackendExecution(backend)
			require.NoError(t, err)
			require.Equal(t, "1024x1024", result.ImageInputSize)
			require.Equal(t, []string{"1x1", ""}, result.ImageOutputSizes)
			require.Equal(t, 1, result.Images[0].Width)
			require.Equal(t, 1, result.Images[0].Height)
			forward := backend.toForwardResult(false)
			require.Equal(t, result.ImageOutputSizes, forward.ImageOutputSizes)
			require.Equal(t, "1024x1024", forward.ImageInputSize)
			backend.ImageInputSize = ""
			forward = backend.toForwardResult(false)
			require.Empty(t, forward.ImageInputSize)
			require.True(t, forward.imageInputSizeCaptured)
		})
	}
}

func testOpenAIImageBackendAccount() *Account {
	return &Account{
		ID:          120,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"access_token": "token-123",
			"plan_type":    "free",
		},
		Extra: map[string]any{
			openAIOAuthWebBackendEnabledExtraKey: true,
			"openai_device_id":                   "device-123",
			"openai_session_id":                  "session-123",
		},
	}
}
