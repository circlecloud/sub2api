package service

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestBuildOpenAIImageChatCompletionsEgressBody(t *testing.T) {
	t.Run("builds markdown data url chat completion", func(t *testing.T) {
		body, err := BuildOpenAIImageChatCompletionsEgressBody(&OpenAIImageTask{Model: "gpt-image-2"}, &OpenAIImageResult{
			Model: "gpt-image-2",
			Usage: OpenAIUsage{InputTokens: 3, OutputTokens: 4, ImageOutputTokens: 1},
			Images: []OpenAIImageArtifact{{
				B64JSON:      "aGVsbG8=",
				OutputFormat: "png",
			}},
		})
		require.NoError(t, err)

		require.Equal(t, "chat.completion", gjson.GetBytes(body, "object").String())
		require.Equal(t, "gpt-image-2", gjson.GetBytes(body, "model").String())
		require.Equal(t, "assistant", gjson.GetBytes(body, "choices.0.message.role").String())
		require.Equal(t, "![image](data:image/png;base64,aGVsbG8=)", gjson.GetBytes(body, "choices.0.message.content").String())
		require.Equal(t, int64(3), gjson.GetBytes(body, "usage.prompt_tokens").Int())
		require.Equal(t, int64(4), gjson.GetBytes(body, "usage.completion_tokens").Int())
		require.Equal(t, int64(7), gjson.GetBytes(body, "usage.total_tokens").Int())
		require.Equal(t, int64(1), gjson.GetBytes(body, "usage.completion_tokens_details.image_tokens").Int())
	})

	t.Run("prefers public urls and separates multiple images without html escaping query separators", func(t *testing.T) {
		publicURL := "https://cdn.example.com/a.png?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=abc&X-Amz-Signature=deadbeef"
		body, err := BuildOpenAIImageChatCompletionsEgressBody(&OpenAIImageTask{Model: "gpt-image-2"}, &OpenAIImageResult{
			Images: []OpenAIImageArtifact{
				{PublicURL: publicURL, URL: "data:image/png;base64,YQ=="},
				{URL: "https://files.example.com/b.png"},
			},
		})
		require.NoError(t, err)
		require.Equal(t, "![image]("+publicURL+")\n\n![image](https://files.example.com/b.png)", gjson.GetBytes(body, "choices.0.message.content").String())
		require.Contains(t, string(body), "&X-Amz-Credential=abc")
		require.NotContains(t, string(body), `\u0026`)
	})
}

func TestWriteOpenAIImageChatCompletionsEgressStreaming(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(nil))

	err := WriteOpenAIImageChatCompletionsEgress(c, &OpenAIImageTask{
		Model:        "gpt-image-2",
		Stream:       true,
		IncludeUsage: true,
	}, &OpenAIImageResult{
		Model: "gpt-image-2",
		Usage: OpenAIUsage{InputTokens: 1, OutputTokens: 2, ImageOutputTokens: 1},
		Images: []OpenAIImageArtifact{{
			PublicURL:    "https://cdn.example.com/generated.webp?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=abc&X-Amz-Signature=deadbeef",
			B64JSON:      "aGVsbG8=",
			OutputFormat: "webp",
		}},
	})
	require.NoError(t, err)
	require.Contains(t, recorder.Header().Get("Content-Type"), "text/event-stream")
	body := recorder.Body.String()
	require.Contains(t, body, `"object":"chat.completion.chunk"`)
	require.Contains(t, body, `"role":"assistant"`)
	require.Contains(t, body, `![image](https://cdn.example.com/generated.webp?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=abc&X-Amz-Signature=deadbeef)`)
	require.Contains(t, body, `&X-Amz-Credential=abc`)
	require.NotContains(t, body, `\u0026`)
	require.NotContains(t, body, `data:image/webp;base64,aGVsbG8=`)
	require.Contains(t, body, `"usage"`)
	require.Contains(t, body, "data: [DONE]")
}
