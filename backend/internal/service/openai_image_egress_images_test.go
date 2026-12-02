package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestBuildOpenAIImageImagesEgressBody(t *testing.T) {
	t.Run("builds image api url payloads", func(t *testing.T) {
		task := &OpenAIImageTask{ResponseFormat: "url"}
		result := &OpenAIImageResult{
			Images: []OpenAIImageArtifact{
				{
					PublicURL:     "https://cdn.example.com/image-1.png?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=abc&X-Amz-Signature=deadbeef",
					URL:           "https://example.com/image-1.png",
					RevisedPrompt: "first prompt",
				},
				{
					B64JSON:       "YmJi",
					MIMEType:      "image/png",
					OutputFormat:  "webp",
					RevisedPrompt: "second prompt",
				},
				{
					B64JSON:      "Y2Nj",
					OutputFormat: "jpg",
				},
				{
					B64JSON: "data:image/png;base64,ZGRk",
				},
				{
					URL:          "data:image/png;base64,ZWVl",
					OutputFormat: "webp",
				},
			},
		}

		body, err := BuildOpenAIImageImagesEgressBody(task, result)
		require.NoError(t, err)
		require.True(t, gjson.ValidBytes(body))
		require.Equal(t, "https://cdn.example.com/image-1.png?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=abc&X-Amz-Signature=deadbeef", gjson.GetBytes(body, "data.0.url").String())
		require.Contains(t, string(body), "&X-Amz-Credential=abc")
		require.NotContains(t, string(body), `\u0026`)
		require.Equal(t, "first prompt", gjson.GetBytes(body, "data.0.revised_prompt").String())
		require.Equal(t, "data:image/webp;base64,YmJi", gjson.GetBytes(body, "data.1.url").String())
		require.Equal(t, "second prompt", gjson.GetBytes(body, "data.1.revised_prompt").String())
		require.Equal(t, "data:image/jpeg;base64,Y2Nj", gjson.GetBytes(body, "data.2.url").String())
		require.Equal(t, "data:image/png;base64,ZGRk", gjson.GetBytes(body, "data.3.url").String())
		require.Equal(t, "data:image/webp;base64,ZWVl", gjson.GetBytes(body, "data.4.url").String())
	})

	t.Run("builds default b64 payloads and strips data urls", func(t *testing.T) {
		task := &OpenAIImageTask{}
		result := &OpenAIImageResult{
			Images: []OpenAIImageArtifact{{
				B64JSON:       "data:image/png;base64,QUJD",
				RevisedPrompt: "draw a cat",
			}},
		}

		body, err := BuildOpenAIImageImagesEgressBody(task, result)
		require.NoError(t, err)
		require.Equal(t, "QUJD", gjson.GetBytes(body, "data.0.b64_json").String())
		require.Equal(t, "draw a cat", gjson.GetBytes(body, "data.0.revised_prompt").String())
		require.False(t, gjson.GetBytes(body, "data.0.url").Exists())
	})

	t.Run("falls back to data urls for unsafe remote urls", func(t *testing.T) {
		task := &OpenAIImageTask{ResponseFormat: "url"}
		result := &OpenAIImageResult{
			Images: []OpenAIImageArtifact{{
				URL:          "ftp://example.com/image.png",
				B64JSON:      "QUJD",
				OutputFormat: "png",
			}},
		}

		body, err := BuildOpenAIImageImagesEgressBody(task, result)
		require.NoError(t, err)
		require.Equal(t, "data:image/png;base64,QUJD", gjson.GetBytes(body, "data.0.url").String())
		require.NotContains(t, string(body), "ftp://example.com/image.png")
	})

	t.Run("rejects invalid inputs", func(t *testing.T) {
		_, err := BuildOpenAIImageImagesEgressBody(nil, &OpenAIImageResult{Images: []OpenAIImageArtifact{{B64JSON: "aGVsbG8="}}})
		require.ErrorContains(t, err, "task")

		_, err = BuildOpenAIImageImagesEgressBody(&OpenAIImageTask{}, nil)
		require.ErrorContains(t, err, "result")

		_, err = BuildOpenAIImageImagesEgressBody(&OpenAIImageTask{}, &OpenAIImageResult{})
		require.ErrorContains(t, err, "images")

		_, err = BuildOpenAIImageImagesEgressBody(&OpenAIImageTask{}, &OpenAIImageResult{
			Images: []OpenAIImageArtifact{{URL: "https://example.com/image.png"}},
		})
		require.ErrorContains(t, err, "base64")
	})
}

func TestWriteOpenAIImageImagesEgress(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("writes json response for non streaming task", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)

		task := &OpenAIImageTask{Stream: false}
		result := &OpenAIImageResult{
			Images: []OpenAIImageArtifact{{
				B64JSON:       "aGVsbG8=",
				RevisedPrompt: "draw a cat",
			}},
		}

		err := WriteOpenAIImageImagesEgress(c, task, result)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "application/json; charset=utf-8", rec.Header().Get("Content-Type"))
		require.Equal(t, "aGVsbG8=", gjson.Get(rec.Body.String(), "data.0.b64_json").String())
	})

	t.Run("writes completed image stream events and done marker", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)

		task := &OpenAIImageTask{
			Endpoint:       openAIImagesEditsEndpoint,
			Stream:         true,
			ResponseFormat: "url",
			OutputFormat:   "webp",
		}
		result := &OpenAIImageResult{
			Model:         "gpt-image-2",
			UpstreamModel: "gpt-image-9",
			Images: []OpenAIImageArtifact{
				{
					PublicURL:    "https://cdn.example.com/edit-1.webp",
					B64JSON:      "ZWRpdDE=",
					OutputFormat: "webp",
				},
				{
					B64JSON: "data:image/png;base64,ZWRpdDI=",
				},
			},
		}

		err := WriteOpenAIImageImagesEgress(c, task, result)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))
		require.Equal(t, "keep-alive", rec.Header().Get("Connection"))
		require.Equal(t, "no", rec.Header().Get("X-Accel-Buffering"))
		require.True(t, rec.Flushed)

		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		require.Len(t, events, 3)
		require.Equal(t, "image_edit.completed", events[0].Name)
		require.Equal(t, "image_edit.completed", gjson.Get(events[0].Data, "type").String())
		require.Equal(t, "ZWRpdDE=", gjson.Get(events[0].Data, "b64_json").String())
		require.Equal(t, "https://cdn.example.com/edit-1.webp", gjson.Get(events[0].Data, "url").String())
		require.Equal(t, "gpt-image-2", gjson.Get(events[0].Data, "model").String())
		require.Equal(t, "gpt-image-2", gjson.Get(events[1].Data, "model").String())
		require.Equal(t, "image_edit.completed", events[1].Name)
		require.Equal(t, "ZWRpdDI=", gjson.Get(events[1].Data, "b64_json").String())
		require.Equal(t, "data:image/png;base64,ZWRpdDI=", gjson.Get(events[1].Data, "url").String())
		require.Equal(t, "[DONE]", events[2].Data)
	})

	t.Run("rejects remote-url-only artifacts for streaming tasks", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)

		task := &OpenAIImageTask{Stream: true, ResponseFormat: "url"}
		result := &OpenAIImageResult{
			Images: []OpenAIImageArtifact{{
				URL: "ftp://example.com/image.png",
			}},
		}

		err := WriteOpenAIImageImagesEgress(c, task, result)
		require.ErrorContains(t, err, "base64")
		require.Empty(t, rec.Body.String())
	})

	t.Run("rejects nil inputs", func(t *testing.T) {
		result := &OpenAIImageResult{Images: []OpenAIImageArtifact{{B64JSON: "aGVsbG8="}}}
		err := WriteOpenAIImageImagesEgress(nil, &OpenAIImageTask{}, result)
		require.ErrorContains(t, err, "context")

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)

		err = WriteOpenAIImageImagesEgress(c, nil, result)
		require.ErrorContains(t, err, "task")

		err = WriteOpenAIImageImagesEgress(c, &OpenAIImageTask{}, nil)
		require.ErrorContains(t, err, "result")
	})
}
