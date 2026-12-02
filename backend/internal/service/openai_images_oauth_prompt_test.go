package service

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIImagesOAuthBackendPrompt_RequestTaskRoundTripKeepsVerbatimPrompt(t *testing.T) {
	const originalPrompt = " \n生成海报文字“你好世界”\n\t "
	jsonBody, err := json.Marshal(map[string]any{
		"model":  "gpt-image-2",
		"prompt": originalPrompt,
	})
	require.NoError(t, err)
	multipartContentType, multipartBody := buildOpenAIImagesOAuthPromptMultipartBody(t, originalPrompt)

	for _, tc := range []struct {
		name        string
		contentType string
		body        []byte
	}{
		{name: "json", contentType: "application/json", body: jsonBody},
		{name: "multipart", contentType: multipartContentType, body: multipartBody},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", tc.contentType)

			parsed, err := (&OpenAIGatewayService{}).ParseOpenAIImagesRequest(c, tc.body)
			require.NoError(t, err)
			require.Equal(t, strings.TrimSpace(originalPrompt), parsed.Prompt)
			require.Equal(t, originalPrompt, openAIImagesOAuthBackendPrompt(parsed))

			downgradeOpenAIImagesRequestForBackend(parsed)
			require.Equal(t, strings.TrimSpace(originalPrompt)+openAIImageClaritySuffix, parsed.Prompt)

			task, err := OpenAIImagesRequestToTask(parsed, tc.body)
			require.NoError(t, err)
			require.Equal(t, parsed.Prompt, task.Prompt)
			require.Equal(t, originalPrompt, task.decodedPrompt)
			require.True(t, task.hasDecodedPrompt)
			require.Equal(t, strings.TrimSpace(originalPrompt), task.promptBeforeClaritySuffix)
			require.True(t, task.hasPromptBeforeClaritySuffix)

			preparedTask, err := PrepareOpenAIImageBackendRouteTask(task)
			require.NoError(t, err)
			roundTrip := preparedTask.ToImagesRequest()
			require.NotNil(t, roundTrip)
			require.Equal(t, strings.TrimSpace(originalPrompt)+openAIImageClaritySuffix, roundTrip.Prompt)
			require.Contains(t, roundTrip.Prompt, strings.TrimSpace(openAIImageClaritySuffix))
			require.Equal(t, originalPrompt, openAIImagesOAuthBackendPrompt(roundTrip))

			prepareBody, err := json.Marshal(buildOpenAIImageConversationPreparePayload(
				openAIImagesOAuthBackendPrompt(roundTrip),
				"parent-msg",
				"auto",
			))
			require.NoError(t, err)
			require.Equal(t, originalPrompt, gjson.GetBytes(prepareBody, "partial_query.content.parts.0").String())
			require.True(t, gjson.GetBytes(prepareBody, "client_contextual_info").Exists())
			require.False(t, gjson.GetBytes(prepareBody, "partial_query.client_contextual_info").Exists())

			conversationBody, err := json.Marshal(buildOpenAIImageConversationRequest(roundTrip, "parent-msg", nil, "auto"))
			require.NoError(t, err)
			require.Equal(t, originalPrompt, gjson.GetBytes(conversationBody, "messages.0.content.parts.0").String())
		})
	}
}

func buildOpenAIImagesOAuthPromptMultipartBody(t *testing.T, prompt string) (string, []byte) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("model", "gpt-image-2"))
	require.NoError(t, writer.WriteField("prompt", prompt))
	require.NoError(t, writer.Close())
	return writer.FormDataContentType(), body.Bytes()
}
