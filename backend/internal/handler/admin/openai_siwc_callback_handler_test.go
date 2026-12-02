package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestSIWCHTTPCallbackSessionReason(t *testing.T) {
	for _, tc := range []struct {
		name, body string
	}{
		{"missing", `{"oauth_flow":"siwc","account_id":10,"callback_url":"synthetic"}`},
		{"missing for account creation", `{"oauth_flow":"siwc","callback_url":"synthetic"}`},
		{"unknown for account creation", `{"oauth_flow":"siwc","session_id":"synthetic-missing","callback_url":"synthetic"}`},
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

func siwcHTTPCallbackRequest(t *testing.T, router *gin.Engine) map[string]any {
	t.Helper()
	generated := siwcHandlerPost(t, router, "/generate", map[string]any{"oauth_flow": "siwc", "account_id": 10})
	require.Equal(t, http.StatusOK, generated.Code, generated.Body.String())
	var generation struct {
		Data service.OpenAIAuthURLResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal(generated.Body.Bytes(), &generation))
	u, err := url.Parse(generation.Data.AuthURL)
	require.NoError(t, err)
	callback := openai.SIWCRedirectURI + "?" + url.Values{"state": {u.Query().Get("state")}, "code": {"synthetic-secret-callback-code"}, "client_id": {"app_synthetic_registered"}}.Encode()
	return map[string]any{"oauth_flow": "siwc", "account_id": 10, "session_id": generation.Data.SessionID, "callback_url": callback}
}

func requireSIWCHTTPFailure(t *testing.T, recorder *httptest.ResponseRecorder, status int, reason string, metadata map[string]string) response.Response {
	t.Helper()
	require.Equal(t, status, recorder.Code, recorder.Body.String())
	var body response.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Equal(t, status, body.Code)
	require.Equal(t, "OPENAI_SIWC_"+reason, body.Reason)
	require.Equal(t, metadata, body.Metadata)
	require.Nil(t, body.Data)
	require.NotContains(t, recorder.Body.String(), "synthetic-secret")
	return body
}

func TestSIWCHTTPCallbackRedactsUntrustedErrorText(t *testing.T) {
	router, _, _, _ := siwcHandlerFixture(t)
	request := siwcHTTPCallbackRequest(t, router)
	callback := request["callback_url"].(string)
	request["callback_url"] = callback + "&error=synthetic-secret-provider-text&error_description=synthetic-secret-description"
	requireSIWCHTTPFailure(t, siwcHandlerPost(t, router, "/exchange", request), http.StatusBadRequest, "INVALID_CALLBACK", nil)
	request["callback_url"] = callback + "&error=access_denied"
	denied := requireSIWCHTTPFailure(t, siwcHandlerPost(t, router, "/exchange", request), http.StatusBadRequest, "INVALID_CALLBACK", nil)
	require.Contains(t, denied.Message, "access_denied")
	request["callback_url"] = callback
	require.Equal(t, http.StatusOK, siwcHandlerPost(t, router, "/exchange", request).Code)
}

func TestSIWCHTTPCallbackExchangeAndVerificationErrors(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		exchangeErr, verifyErr error
		status                 int
		reason                 string
		metadata               map[string]string
	}{
		{name: "OAuth rejected", exchangeErr: &openai.SIWCOAuthError{Status: 400, Code: "invalid_grant"}, status: 400, reason: "OAUTH_ERROR", metadata: map[string]string{"upstream_status": "400", "upstream_error": "invalid_grant"}},
		{name: "unrecognized upstream code", exchangeErr: &openai.SIWCOAuthError{Status: 503, Code: "synthetic-secret-upstream-code"}, status: 502, reason: "OAUTH_ERROR", metadata: map[string]string{"upstream_status": "503"}},
		{name: "transport", exchangeErr: errors.New("proxy password synthetic-secret-proxy"), status: 502, reason: "EXCHANGE_UNAVAILABLE"},
		{name: "identity", verifyErr: errors.New("invalid ID token synthetic-secret-token"), status: 400, reason: "INVALID_IDENTITY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router, _, repo, client := siwcHandlerFixture(t)
			request := siwcHTTPCallbackRequest(t, router)
			client.exchangeErr, client.verifyErr = tc.exchangeErr, tc.verifyErr
			requireSIWCHTTPFailure(t, siwcHandlerPost(t, router, "/exchange", request), tc.status, tc.reason, tc.metadata)
			account, err := repo.GetByID(context.Background(), 10)
			require.NoError(t, err)
			require.Equal(t, "app_synthetic_registered", account.GetCredential("client_id"))
			require.Empty(t, account.GetCredential("access_token"))
			requireSIWCHTTPFailure(t, siwcHandlerPost(t, router, "/exchange", request), http.StatusBadRequest, "INVALID_SESSION", nil)
			require.Equal(t, 1, client.exchanges)
		})
	}
}

type siwcHandlerPersistenceFailureRepo struct {
	*siwcHandlerRepo
	operation        string
	err, nextReadErr error
}

func (r *siwcHandlerPersistenceFailureRepo) GetByID(ctx context.Context, id int64) (*service.Account, error) {
	if r.nextReadErr != nil {
		err := r.nextReadErr
		r.nextReadErr = nil
		return nil, err
	}
	return r.siwcHandlerRepo.GetByID(ctx, id)
}

func (r *siwcHandlerPersistenceFailureRepo) UpdateOpenAISIWCCredentialsIfUnchanged(ctx context.Context, id int64, expected map[string]any, proxyID *int64, credentials map[string]any) (bool, error) {
	switch r.operation {
	case "write":
		return false, r.err
	case "readback":
		r.nextReadErr = r.err
	case "read after rejected write":
		r.nextReadErr = r.err
		return false, nil
	}
	return r.siwcHandlerRepo.UpdateOpenAISIWCCredentialsIfUnchanged(ctx, id, expected, proxyID, credentials)
}

type siwcHandlerPersistenceFailureCache struct {
	siwcHandlerCache
	invalidateAt, invalidations int
}

func (c *siwcHandlerPersistenceFailureCache) DeleteAccessToken(context.Context, string) error {
	c.invalidations++
	if c.invalidations == c.invalidateAt {
		return errors.New("synthetic-secret-cache-connection")
	}
	return nil
}

func TestSIWCHTTPCallbackCredentialSaveDiagnostics(t *testing.T) {
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previous) })
	for _, tc := range []struct {
		operation, reason string
		saved             bool
	}{
		{"write", "CREDENTIAL_SAVE_FAILED", false},
		{"readback", "CREDENTIAL_READBACK_FAILED", true},
		{"read after rejected write", "ACCOUNT_READ_FAILED", false},
		{"cache", "CACHE_INVALIDATION_FAILED", true},
	} {
		t.Run(tc.operation, func(t *testing.T) {
			router, oauth, repo, client := siwcHandlerFixture(t)
			dbErr := fmt.Errorf("synthetic-secret-database-context: %w", &pq.Error{Code: "40001", Message: "synthetic-secret-database-message"})
			failureRepo := &siwcHandlerPersistenceFailureRepo{siwcHandlerRepo: repo, operation: tc.operation, err: dbErr}
			cache := &siwcHandlerPersistenceFailureCache{}
			metadata := map[string]string{"stage": "credentials"}
			if tc.operation == "cache" {
				cache.invalidateAt = 1
			} else {
				metadata["sqlstate"] = "40001"
			}
			oauth.SetSIWCDependencies(failureRepo, siwcHandlerSettings{}, cache, service.NewOAuthRefreshAPI(failureRepo, cache))
			request := siwcHTTPCallbackRequest(t, router)
			logs.Reset()
			requireSIWCHTTPFailure(t, siwcHandlerPost(t, router, "/exchange", request), http.StatusServiceUnavailable, tc.reason, metadata)
			require.Contains(t, logs.String(), "OPENAI_SIWC_"+tc.reason)
			require.Contains(t, logs.String(), "stage:credentials")
			require.NotContains(t, logs.String(), "synthetic-secret")
			require.NotContains(t, logs.String(), "provider OAuth failure contained for this cycle")
			requireSIWCHTTPFailure(t, siwcHandlerPost(t, router, "/exchange", request), http.StatusBadRequest, "INVALID_SESSION", nil)
			stored, err := repo.GetByID(context.Background(), 10)
			require.NoError(t, err)
			require.Equal(t, 1, client.exchanges)
			require.Equal(t, "app_synthetic_registered", stored.GetCredential("client_id"))
			require.Equal(t, tc.saved, stored.GetCredential("access_token") != "")
		})
	}
}
