package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAccountTestModelAudit(t *testing.T) {
	for _, tc := range []struct {
		name, request, response, want string
		mismatch                      *bool
	}{
		{"terminal wins", `{"model":"sent"}`, "data: {\"type\":\"response.created\",\"response\":{\"model\":\"early\"}}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"model\":\"sent\"}}\n\n", "sent", boolPtrForModelAudit(false)},
		{"anthropic", `{"model":"sent"}`, "data: {\"type\":\"message_start\",\"message\":{\"model\":\"other\"}}\n\n", "other", boolPtrForModelAudit(true)},
		{"gemini", `{"model":"sent"}`, `{"response":{"modelVersion":"sent-001"}}`, "sent-001", boolPtrForModelAudit(true)},
		{"channel prefixes preserve raw response", `{"model":"kiro/claude-sonnet-4"}`, `{"model":"dms/claude-sonnet-4"}`, "dms/claude-sonnet-4", boolPtrForModelAudit(false)},
		{"missing response", `{"model":"sent"}`, `{"choices":[]}`, "", nil},
		{"missing sent", `{}`, `{"model":"other"}`, "other", nil},
		{"invalid model", `{"model":"sent"}`, `{"model":123}`, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			audit := &accountTestModelAudit{requested: "picker"}
			ctx := context.WithValue(context.Background(), accountTestModelAuditKey{}, audit)
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://example.com/v1/responses", strings.NewReader(tc.request))
			require.NoError(t, err)
			resp, err := observeAccountTestExchange(req, func() (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
			})
			require.NoError(t, err)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, tc.response, string(body))
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = req
			(&AccountTestService{}).sendEvent(c, TestEvent{Type: "test_complete", Success: true})
			var event TestEvent
			require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(recorder.Body.String(), "data: "))), &event))
			require.Equal(t, "picker", event.RequestedModel)
			require.Equal(t, tc.want, event.UpstreamResponseModel)
			require.Equal(t, tc.mismatch, event.UpstreamModelMismatch)
		})
	}
}
func boolPtrForModelAudit(value bool) *bool { return &value }

func TestAccountTestAuditBeforeStreamCompletion(t *testing.T) {
	audit := &accountTestModelAudit{requested: "alias"}
	req, _ := http.NewRequestWithContext(context.WithValue(context.Background(), accountTestModelAuditKey{}, audit), "POST", "https://example.com/v1/responses", strings.NewReader(`{"model":"normalized"}`))
	resp, err := observeAccountTestExchange(req, func() (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("data: {\"type\":\"response.completed\",\"response\":{\"model\":\"normalized\"}}\n\n"))}, nil
	})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = req
	require.NoError(t, (&AccountTestService{}).processOpenAIStream(c, resp.Body))
	require.Contains(t, recorder.Body.String(), `"upstream_model":"normalized"`)
	require.Contains(t, recorder.Body.String(), `"upstream_model_mismatch":false`)
	require.Contains(t, recorder.Body.String(), `"type":"test_complete"`)
}
