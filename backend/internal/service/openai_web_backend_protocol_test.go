package service

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestBuildOpenAIWebSearchConversationRequestUsesFixedModel(t *testing.T) {
	payload := buildOpenAIWebSearchConversationRequest("how do I summarize this doc?")
	require.Equal(t, "next", gjson.GetBytes(marshalJSONForTest(t, payload), "action").String())
	require.Equal(t, "gpt-5-5", gjson.GetBytes(marshalJSONForTest(t, payload), "model").String())
	require.Equal(t, "text", gjson.GetBytes(marshalJSONForTest(t, payload), "messages.0.content.content_type").String())
	require.Equal(t, "how do I summarize this doc?", gjson.GetBytes(marshalJSONForTest(t, payload), "messages.0.content.parts.0").String())
	require.False(t, gjson.GetBytes(marshalJSONForTest(t, payload), "thinking_effort").Exists())
}

func TestBuildOpenAIWebEditableFileConversationRequestUsesThinkingModel(t *testing.T) {
	payload, err := buildOpenAIWebEditableFileConversationRequest(EditableFileTaskKindPPT, "make a deck", nil)
	require.NoError(t, err)
	body := marshalJSONForTest(t, payload)
	require.Equal(t, "gpt-5-5-thinking", gjson.GetBytes(body, "model").String())
	require.Equal(t, "extended", gjson.GetBytes(body, "thinking_effort").String())
	require.Equal(t, "make a deck", gjson.GetBytes(body, "messages.0.content.parts.0").String())
	require.False(t, gjson.GetBytes(body, "base64_images").Exists())
}

func TestBuildOpenAIWebEditableFileConversationRequestRequiresBase64ImagesForPSD(t *testing.T) {
	_, err := buildOpenAIWebEditableFileConversationRequest(EditableFileTaskKindPSD, "make a layered mockup", nil)
	require.Error(t, err)

	payload, err := buildOpenAIWebEditableFileConversationRequest(EditableFileTaskKindPSD, "make a layered mockup", []string{base64.StdEncoding.EncodeToString([]byte("fake-image"))})
	require.NoError(t, err)
	body := marshalJSONForTest(t, payload)
	require.Equal(t, "gpt-5-5-thinking", gjson.GetBytes(body, "model").String())
	require.Equal(t, "extended", gjson.GetBytes(body, "thinking_effort").String())
	require.True(t, gjson.GetBytes(body, "base64_images.0").Exists())
}

func TestReadOpenAIWebBackendConversationStreamExtractsAssistantTextAndFiles(t *testing.T) {
	resp := newOpenAIWebBackendTestResponse(`data: {"v":{"conversation_id":"conv-1"},"message":{"author":{"role":"assistant"},"content":{"parts":["final answer"]}}}

` +
		`data: {"message":{"author":{"role":"assistant"},"content":{"parts":[{"asset_pointer":"file-service://file-1"},{"asset_pointer":"file-service://file-2"}]}}}

` +
		`data: [DONE]

`)

	conversationID, files, _, _, reply, err := readOpenAIWebConversationStream(resp, time.Now(), 0)
	require.NoError(t, err)
	require.Equal(t, "conv-1", conversationID)
	require.Equal(t, "final answer", reply.Text)
	require.Len(t, files, 2)
	require.Equal(t, "file-service://file-1", files[0].Pointer)
	require.Equal(t, "file-service://file-2", files[1].Pointer)
}

func marshalJSONForTest(t *testing.T, v any) []byte {
	t.Helper()
	b, err := jsonMarshalForTest(v)
	require.NoError(t, err)
	return b
}

func jsonMarshalForTest(v any) ([]byte, error) {
	return json.Marshal(v)
}

func newOpenAIWebBackendTestResponse(body string) *req.Response {
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewBufferString(body)),
	}
	return &req.Response{Response: resp}
}
