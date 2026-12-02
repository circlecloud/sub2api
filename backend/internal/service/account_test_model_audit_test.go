package service

import (
	"context"
	"encoding/json"
	"errors"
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
func TestAccountTestModelAuditProviderScope(t *testing.T) {
	for _, platform := range []string{PlatformAntigravity, PlatformGemini, PlatformOpenAI, ""} {
		t.Run(platform, func(t *testing.T) {
			const sent = "gemini-nebula-xhigh"
			const response = "gemini-nebula"
			audit := &accountTestModelAudit{requested: "picker-alias", platform: platform}
			ctx := context.WithValue(context.Background(), accountTestModelAuditKey{}, audit)
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://example.com/v1internal:streamGenerateContent", strings.NewReader(`{"model":"`+sent+`"}`))
			require.NoError(t, err)
			resp, err := observeAccountTestExchange(req, func() (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"response":{"modelVersion":"` + response + `"}}`))}, nil
			})
			require.NoError(t, err)
			_, err = io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = req
			event := withAccountTestModelAudit(c, TestEvent{Type: "test_complete"})
			require.Equal(t, "picker-alias", event.RequestedModel)
			require.Equal(t, sent, event.UpstreamModel)
			require.Equal(t, response, event.UpstreamResponseModel)
			require.Equal(t, boolPtrForModelAudit(platform != PlatformAntigravity), event.UpstreamModelMismatch)
		})
	}
}

func boolPtrForModelAudit(value bool) *bool { return &value }

func TestAccountTestModelAuditRequestScope(t *testing.T) {
	for _, tc := range []struct {
		name, request, response, wantSent, wantResponse string
		noGetBody, getBodyError, sendError              bool
	}{
		{name: "new_model", request: `{"model":"second"}`, response: `{"model":"second"}`, wantSent: "second", wantResponse: "second"},
		{name: "missing_model", request: `{}`, response: `{"model":"second"}`, wantResponse: "second"},
		{name: "invalid_model", request: `{"model":123}`, response: `{}`},
		{name: "blank_model", request: `{"model":"  "}`, response: `{}`},
		{name: "non_replayable", request: `{"model":"second"}`, noGetBody: true, response: `{"model":"second"}`, wantResponse: "second"},
		{name: "body_unavailable", request: `{"model":"second"}`, getBodyError: true, response: `{}`},
		{name: "transport_failure", request: `{"model":"second"}`, sendError: true, wantSent: "second"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			audit := &accountTestModelAudit{requested: "alias"}
			ctx := context.WithValue(context.Background(), accountTestModelAuditKey{}, audit)
			observe := func(req *http.Request, response string, sendError bool) {
				t.Helper()
				resp, err := observeAccountTestExchange(req, func() (*http.Response, error) {
					if req.Body != nil {
						_, readErr := io.ReadAll(req.Body)
						require.NoError(t, readErr)
					}
					if sendError {
						return nil, errors.New("transport unavailable")
					}
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(response))}, nil
				})
				if sendError {
					require.Error(t, err)
					require.Nil(t, resp)
					return
				}
				require.NoError(t, err)
				body, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				require.Equal(t, response, string(body))
				require.NoError(t, resp.Body.Close())
			}
			first, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://example.com/v1/responses", strings.NewReader(`{"model":"first"}`))
			require.NoError(t, err)
			observe(first, `{"model":"first"}`, false)
			require.Equal(t, "first", audit.sent)
			require.Equal(t, "first", audit.observer.Model())

			followup, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com/download", nil)
			require.NoError(t, err)
			observe(followup, `{"download":"result"}`, false)
			require.Equal(t, "first", audit.sent, "downloads must not replace the generation request")
			require.Equal(t, "first", audit.observer.Model())

			second, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://example.com/v1/responses", strings.NewReader(tc.request))
			require.NoError(t, err)
			if tc.noGetBody {
				second.GetBody = nil
			}
			if tc.getBodyError {
				second.GetBody = func() (io.ReadCloser, error) { return nil, errors.New("body unavailable") }
			}
			observe(second, tc.response, tc.sendError)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = second
			(&AccountTestService{}).sendEvent(c, TestEvent{Type: "test_complete", Success: !tc.sendError})
			events := parseAccountTestImageModeEvents(t, recorder.Body.String())
			require.Len(t, events, 1)
			require.Equal(t, "alias", events[0].RequestedModel)
			require.Equal(t, tc.wantSent, events[0].UpstreamModel)
			require.Equal(t, tc.wantResponse, events[0].UpstreamResponseModel)
			if tc.wantSent != "" && tc.wantResponse != "" {
				require.Equal(t, boolPtrForModelAudit(false), events[0].UpstreamModelMismatch)
			} else {
				require.Nil(t, events[0].UpstreamModelMismatch)
			}
			if tc.noGetBody {
				require.Nil(t, second.GetBody)
			}
		})
	}
}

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
