//go:build unit

package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)
func intelligenceTestSample(model, text string) string {
	raw, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"model": model, "status": "completed", "usage": map[string]any{"input_tokens": 2, "output_tokens": 3, "total_tokens": 5}, "output": []any{map[string]any{"id": "msg", "type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": text}}}}}})
	done, _ := json.Marshal(map[string]any{"type": "response.output_item.done", "output_index": 0, "item": gjson.ParseBytes(raw).Get("response.output.0").Value()})
	return string(done) + "\n\ndata: " + string(raw)
}
func TestIntelligenceProbeExcelPreservesParentHealth(t *testing.T) {
	bank, _ := intelligenceLMFixture(t)
	parent := excelTestParent()
	shadow := excelTestAccount()
	shadow.Credentials["model_mapping"] = map[string]any{"gpt-5.4": "gpt-5.6-sol"}
	runtime, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{parent.ID: parent, shadow.ID: shadow}}}
	transport := &excelTestHTTP{do: func(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
		require.Equal(t, parent.ID, id)
		require.Equal(t, "Bearer parent-token", req.Header.Get("Authorization"))
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.NotContains(t, string(body), "legacy question")
		require.NotContains(t, string(body), "input_file")
		require.Equal(t, "explicit", gjson.GetBytes(body, "model_selection").String())
		return newJSONResponse(401, `{"model":"wrong","error":"denied"}`), nil
	}}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: transport, openaiGatewayService: &OpenAIGatewayService{httpUpstream: transport, rateLimitService: newExcelTestRateLimiter(t, repo)}}
	result := svc.probeLMForTest(context.Background(), runtime, "gpt-5.6-sol", OpenAIIntelligenceDetectionRule{Model: "gpt-5.4", ExpectedModelID: "gpt-5.4", Question: "legacy question", Attachments: []OpenAIIntelligenceDetectionAttachment{{Filename: "a.pdf", MIMEType: "application/pdf", DataBase64: "cGRm"}}}, bank)
	require.Equal(t, "http_401", result.Category)
	require.Equal(t, intelligenceSamples, transport.calls)
	require.Zero(t, repo.errorID)
	require.Zero(t, repo.tempUnschedID)
	require.Nil(t, repo.updatedExtra)
}
