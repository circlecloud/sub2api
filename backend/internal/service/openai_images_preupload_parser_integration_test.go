package service

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func parseOpenAIImagesPreuploadTestRequest(t *testing.T, body []byte) *OpenAIImagesRequest {
	t.Helper()
	gin.SetMode(gin.TestMode)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	parsed, err := (&OpenAIGatewayService{}).ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	require.NotNil(t, parsed)
	return parsed
}

func TestParseOpenAIImagesRequest_PreuploadRefString(t *testing.T) {
	body := []byte(`{
		"model":"gpt-image-2",
		"prompt":"replace the background",
		"image":"sub2api-image-ref://imgref_source_123"
	}`)

	parsed := parseOpenAIImagesPreuploadTestRequest(t, body)
	require.Equal(t, openAIImagesEditsEndpoint, parsed.Endpoint)
	require.Empty(t, parsed.InputImageURLs)
	require.Len(t, parsed.referenceInputs, 1)
	require.Equal(t, "image", parsed.referenceInputs[0].FieldName)
	require.Equal(t, "imgref_source_123", parsed.referenceInputs[0].RefID)

	inputs, err := collectOpenAIReferenceInputs(parsed)
	require.NoError(t, err)
	require.Len(t, inputs, 1)
	require.Equal(t, "imgref_source_123", inputs[0].RefID)
}

func TestParseOpenAIImagesRequest_PreuploadFileIDObject(t *testing.T) {
	body := []byte(`{
		"model":"gpt-image-2",
		"prompt":"replace the background",
		"image":{"file_id":"imgref_source_456"}
	}`)

	parsed := parseOpenAIImagesPreuploadTestRequest(t, body)
	require.Equal(t, openAIImagesEditsEndpoint, parsed.Endpoint)
	require.Empty(t, parsed.InputImageURLs)
	require.Len(t, parsed.referenceInputs, 1)
	require.Equal(t, "image", parsed.referenceInputs[0].FieldName)
	require.Equal(t, "imgref_source_456", parsed.referenceInputs[0].RefID)

	task, err := OpenAIImagesRequestToTask(parsed, nil)
	require.NoError(t, err)
	require.Len(t, task.referenceInputs, 1)
	require.Equal(t, "imgref_source_456", task.referenceInputs[0].RefID)
}

func TestParseOpenAIResponsesImageTask_PreuploadRefString(t *testing.T) {
	body := []byte(`{
		"model":"gpt-image-2",
		"input":[{"role":"user","content":[
			{"type":"input_text","text":"replace the background"},
			{"type":"input_image","image_url":"sub2api-image-ref://imgref_response_123"}
		]}]
	}`)

	task, err := ParseOpenAIResponsesImageTask(body)
	require.NoError(t, err)
	require.Equal(t, openAIImagesEditsEndpoint, task.Endpoint)
	require.Empty(t, task.InputImageURLs)
	require.Len(t, task.referenceInputs, 1)
	require.Equal(t, "image", task.referenceInputs[0].FieldName)
	require.Equal(t, "imgref_response_123", task.referenceInputs[0].RefID)

	cloned := cloneOpenAIImageTask(task)
	require.Len(t, cloned.referenceInputs, 1)
	require.Equal(t, "imgref_response_123", cloned.referenceInputs[0].RefID)
}

func TestParseOpenAIResponsesImageTask_PreuploadFileIDObject(t *testing.T) {
	body := []byte(`{
		"model":"gpt-image-2",
		"input":[{"role":"user","content":[
			{"type":"input_text","text":"replace the background"},
			{"type":"input_image","image_url":{"file_id":"imgref_response_456"}}
		]}]
	}`)

	task, err := ParseOpenAIResponsesImageTask(body)
	require.NoError(t, err)
	require.Equal(t, openAIImagesEditsEndpoint, task.Endpoint)
	require.Empty(t, task.InputImageURLs)
	require.Len(t, task.referenceInputs, 1)
	require.Equal(t, "image", task.referenceInputs[0].FieldName)
	require.Equal(t, "imgref_response_456", task.referenceInputs[0].RefID)

	req := task.ToImagesRequest()
	require.Len(t, req.referenceInputs, 1)
	require.Equal(t, "imgref_response_456", req.referenceInputs[0].RefID)
}

func TestParseOpenAIResponsesImageTask_RejectsUpstreamFileID(t *testing.T) {
	body := []byte(`{
		"model":"gpt-image-2",
		"prompt":"draw a cat",
		"input":[{"role":"user","content":[
			{"type":"input_image","image_url":{"file_id":"file-abc123"}}
		]}]
	}`)

	task, err := ParseOpenAIResponsesImageTask(body)
	require.Nil(t, task)
	require.Error(t, err)
	require.ErrorContains(t, err, "input_image file_id is not supported")
	require.ErrorContains(t, err, "upstream file_id is not supported")
}
