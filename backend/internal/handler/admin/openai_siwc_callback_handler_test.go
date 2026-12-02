package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSIWCHTTPCallbackSessionReason(t *testing.T) {
	for _, tc := range []struct {
		name, body string
	}{
		{"missing", `{"oauth_flow":"siwc","account_id":10,"callback_url":"synthetic"}`},
		{"empty", `{"oauth_flow":"siwc","account_id":10,"session_id":"","callback_url":"synthetic"}`},
		{"null", `{"oauth_flow":"siwc","account_id":10,"session_id":null,"callback_url":"synthetic"}`},
		{"normalized flow", `{"oauth_flow":" SIWC ","account_id":10,"callback_url":"synthetic"}`},
		{"unknown", `{"oauth_flow":"siwc","account_id":10,"session_id":"synthetic-missing","callback_url":"synthetic"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router, _, _, _ := siwcHandlerFixture(t)
			req := httptest.NewRequest(http.MethodPost, "/exchange", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			require.Equal(t, http.StatusBadRequest, response.Code)
			var body struct {
				Reason string `json:"reason"`
			}
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
			require.Equal(t, "OPENAI_SIWC_INVALID_SESSION", body.Reason)
		})
	}
}

func TestSIWCHTTPCallbackBindingKeepsOtherValidation(t *testing.T) {
	for _, body := range []string{
		`{}`, // The legacy flow still requires a session ID.
		`{"oauth_flow":"codex","session_id":""}`,
		`{"oauth_flow":"unknown","session_id":""}`,
		`{"oauth_flow":"siwc",`,
		`{"oauth_flow":"siwc","session_id":42}`,
		`{"oauth_flow":"siwc","account_id":"10"}`,
		`{"oauth_flow":"siwc","callback_url":42}`,
		`{"oauth_flow":"siwc","proxy_id":"wrong-type"}`,
	} {
		t.Run(body, func(t *testing.T) {
			router, _, _, _ := siwcHandlerFixture(t)
			req := httptest.NewRequest(http.MethodPost, "/exchange", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			require.Equal(t, http.StatusBadRequest, response.Code)
			var result struct {
				Reason  string `json:"reason"`
				Message string `json:"message"`
			}
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &result))
			require.Empty(t, result.Reason)
			require.Equal(t, "Invalid request", result.Message)
		})
	}
}

func TestSIWCHTTPCallbackCorrectionKeepsSessionUntilValid(t *testing.T) {
	router, _, _, _ := siwcHandlerFixture(t)
	generated := siwcHandlerPost(t, router, "/generate", map[string]any{"oauth_flow": "siwc", "account_id": 10})
	require.Equal(t, http.StatusOK, generated.Code, generated.Body.String())
	var generation struct {
		Data service.OpenAIAuthURLResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal(generated.Body.Bytes(), &generation))
	u, err := url.Parse(generation.Data.AuthURL)
	require.NoError(t, err)
	callback := openai.SIWCRedirectURI + "?" + url.Values{"state": {u.Query().Get("state")}, "code": {"synthetic-code"}, "client_id": {"app_synthetic_registered"}}.Encode()
	request := map[string]any{"oauth_flow": "siwc", "account_id": 10, "session_id": generation.Data.SessionID, "callback_url": strings.Replace(callback, "127.0.0.1", "localhost", 1)}
	invalid := siwcHandlerPost(t, router, "/exchange", request)
	require.Equal(t, http.StatusBadRequest, invalid.Code)
	var body struct {
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal(invalid.Body.Bytes(), &body))
	require.Equal(t, "OPENAI_SIWC_INVALID_CALLBACK", body.Reason)
	request["callback_url"] = callback
	completed := siwcHandlerPost(t, router, "/exchange", request)
	require.Equal(t, http.StatusOK, completed.Code, completed.Body.String())
	replay := siwcHandlerPost(t, router, "/exchange", request)
	require.Equal(t, http.StatusBadRequest, replay.Code)
	require.NoError(t, json.Unmarshal(replay.Body.Bytes(), &body))
	require.Equal(t, "OPENAI_SIWC_INVALID_SESSION", body.Reason)
}
