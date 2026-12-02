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

func TestWriteOpenAIImageByRouteEgressChatCompletions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(nil))

	err := writeOpenAIImageByRouteEgress(c, &OpenAIImageTask{
		Downstream: OpenAIImageProtocolChatCompletions,
		Model:      "gpt-image-2",
	}, &OpenAIImageResult{
		Model: "gpt-image-2",
		Images: []OpenAIImageArtifact{{
			B64JSON:      "aGVsbG8=",
			OutputFormat: "png",
		}},
	}, OpenAIImageProtocolChatCompletions)

	require.NoError(t, err)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, "chat.completion", gjson.Get(recorder.Body.String(), "object").String())
}
