package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type kiroOAuthRoundTripper struct {
	handler http.Handler
}

func (rt kiroOAuthRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	req.URL.Scheme = "http"
	req.URL.Host = "kiro-oauth.test"
	rt.handler.ServeHTTP(rec, req)
	return rec.Result(), nil
}

type fakeKiroHandlerProxyRepo struct {
	service.ProxyRepository
	proxies map[int64]*service.Proxy
}

func (r *fakeKiroHandlerProxyRepo) GetByID(_ context.Context, id int64) (*service.Proxy, error) {
	return r.proxies[id], nil
}

func kiroHandlerTestRefreshToken(label string) string {
	return "kiro-handler-refresh-token-" + label + "-" + strings.Repeat("x", 128)
}

func newKiroOAuthTestRouter(handler *KiroOAuthHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/start", handler.StartDeviceAuth)
	r.POST("/poll", handler.PollDeviceAuth)
	r.POST("/refresh", handler.RefreshToken)
	r.POST("/import", handler.ImportToken)
	r.POST("/iam-sso/start", handler.StartIAMSSOLogin)
	r.POST("/iam-sso/complete", handler.CompleteIAMSSOLogin)
	return r
}

func decodeKiroOAuthResponse(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var envelope map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
	return envelope
}

func requireSafeKiroTokenInfo(t *testing.T, tokenInfo map[string]any) {
	t.Helper()
	for _, sensitiveField := range []string{"access_token", "accessToken", "refresh_token", "refreshToken", "client_secret", "clientSecret", "password"} {
		require.NotContains(t, tokenInfo, sensitiveField)
	}
}

func newKiroOAuthStartOnlyService(t *testing.T, deviceAuthHits *int) *service.KiroOAuthService {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/client/register", func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		_ = json.NewEncoder(w).Encode(map[string]any{"clientId": "client-1", "clientSecret": "secret-1"})
	})
	mux.HandleFunc("/device_authorization", func(w http.ResponseWriter, r *http.Request) {
		if deviceAuthHits != nil {
			*deviceAuthHits++
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"deviceCode":      "device-1",
			"userCode":        "ABCD-EFGH",
			"verificationUri": "https://example.test/verify",
			"interval":        5,
			"expiresIn":       600,
		})
	})
	return service.NewKiroOAuthService(&http.Client{Transport: kiroOAuthRoundTripper{handler: mux}})
}

func TestKiroOAuthHandler_StartDeviceAuthAllowsEmptyBodyDefaultRegion(t *testing.T) {
	deviceAuthHits := 0
	router := newKiroOAuthTestRouter(NewKiroOAuthHandler(newKiroOAuthStartOnlyService(t, &deviceAuthHits)))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/start", nil)
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, deviceAuthHits)
	data := decodeKiroOAuthResponse(t, rec)["data"].(map[string]any)
	require.Equal(t, "us-east-1", data["region"])
}

func TestKiroOAuthHandler_StartDeviceAuthMalformedJSONReturnsBadRequest(t *testing.T) {
	deviceAuthHits := 0
	router := newKiroOAuthTestRouter(NewKiroOAuthHandler(newKiroOAuthStartOnlyService(t, &deviceAuthHits)))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/start", bytes.NewBufferString(`{"region":`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, 0, deviceAuthHits)
	require.Contains(t, rec.Body.String(), "Invalid request")
}

func TestKiroOAuthHandler_StartPollRefreshAndImport(t *testing.T) {
	refreshToken := kiroHandlerTestRefreshToken("idc")
	mux := http.NewServeMux()
	mux.HandleFunc("/client/register", func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"clientId":     "client-1",
			"clientSecret": "secret-1",
		})
	})
	mux.HandleFunc("/device_authorization", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "client-1", body["clientId"])
		_ = json.NewEncoder(w).Encode(map[string]any{
			"deviceCode":              "device-1",
			"userCode":                "ABCD-EFGH",
			"verificationUri":         "https://example.test/verify",
			"verificationUriComplete": "https://example.test/verify?user_code=ABCD-EFGH",
			"interval":                7,
			"expiresIn":               600,
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var body map[string]any
		require.NoError(t, json.Unmarshal(bodyBytes, &body))
		switch body["grantType"] {
		case "urn:ietf:params:oauth:grant-type:device_code":
			require.Equal(t, "device-1", body["deviceCode"])
			_ = json.NewEncoder(w).Encode(map[string]any{
				"accessToken":  "access-device",
				"refreshToken": "refresh-device",
				"expiresIn":    3600,
			})
		case "refresh_token":
			require.Equal(t, refreshToken, body["refreshToken"])
			_ = json.NewEncoder(w).Encode(map[string]any{
				"accessToken": "access-refresh",
				"expiresIn":   1800,
			})
		default:
			t.Fatalf("unexpected token request body: %s", string(bodyBytes))
		}
	})

	svc := service.NewKiroOAuthService(&http.Client{Transport: kiroOAuthRoundTripper{handler: mux}})
	router := newKiroOAuthTestRouter(NewKiroOAuthHandler(svc))

	startRec := httptest.NewRecorder()
	startReq := httptest.NewRequest(http.MethodPost, "/start", bytes.NewBufferString(`{"region":"us-west-2"}`))
	startReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(startRec, startReq)
	require.Equal(t, http.StatusOK, startRec.Code)
	startEnvelope := decodeKiroOAuthResponse(t, startRec)
	startData := startEnvelope["data"].(map[string]any)
	require.NotEmpty(t, startData["session_id"])
	require.Equal(t, "ABCD-EFGH", startData["user_code"])
	require.Equal(t, "https://example.test/verify", startData["verification_uri"])
	require.Equal(t, "https://example.test/verify?user_code=ABCD-EFGH", startData["verification_uri_complete"])
	require.Equal(t, float64(600), startData["expires_in"])
	require.Equal(t, float64(7), startData["interval"])
	require.Equal(t, "us-west-2", startData["region"])

	pollRec := httptest.NewRecorder()
	pollReq := httptest.NewRequest(http.MethodPost, "/poll", bytes.NewBufferString(`{"session_id":"`+startData["session_id"].(string)+`"}`))
	pollReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(pollRec, pollReq)
	require.Equal(t, http.StatusOK, pollRec.Code)
	pollData := decodeKiroOAuthResponse(t, pollRec)["data"].(map[string]any)
	require.Equal(t, "completed", pollData["status"])
	tokenInfo := pollData["token_info"].(map[string]any)
	requireSafeKiroTokenInfo(t, tokenInfo)
	require.Equal(t, "Bearer", tokenInfo["token_type"])
	require.Equal(t, true, tokenInfo["has_refresh_token"])
	credentials := pollData["credentials"].(map[string]any)
	require.Equal(t, "access-device", credentials["access_token"])
	require.Equal(t, "refresh-device", credentials["refresh_token"])
	require.Equal(t, "secret-1", credentials["client_secret"])
	require.Equal(t, "client-1", credentials["client_id"])

	refreshRec := httptest.NewRecorder()
	refreshReq := httptest.NewRequest(http.MethodPost, "/refresh", bytes.NewBufferString(`{"refresh_token":"`+refreshToken+`","client_id":"client-1","client_secret":"secret-1","region":"us-west-2"}`))
	refreshReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(refreshRec, refreshReq)
	require.Equal(t, http.StatusOK, refreshRec.Code)
	refreshData := decodeKiroOAuthResponse(t, refreshRec)["data"].(map[string]any)
	refreshTokenInfo := refreshData["token_info"].(map[string]any)
	requireSafeKiroTokenInfo(t, refreshTokenInfo)
	require.Equal(t, "client-1", refreshTokenInfo["client_id"])
	require.Equal(t, true, refreshTokenInfo["has_refresh_token"])
	require.Equal(t, "access-refresh", refreshData["credentials"].(map[string]any)["access_token"])
	require.Equal(t, refreshToken, refreshData["credentials"].(map[string]any)["refresh_token"])
	require.Equal(t, "secret-1", refreshData["credentials"].(map[string]any)["client_secret"])

	importRec := httptest.NewRecorder()
	importReq := httptest.NewRequest(http.MethodPost, "/import", bytes.NewBufferString(`{"token_json":"{\"accessToken\":\"access-import\",\"refreshToken\":\"refresh-import\",\"expiresIn\":3600,\"clientId\":\"client-2\",\"clientSecret\":\"secret-2\",\"region\":\"eu-west-1\"}"}`))
	importReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(importRec, importReq)
	require.Equal(t, http.StatusOK, importRec.Code)
	importData := decodeKiroOAuthResponse(t, importRec)["data"].(map[string]any)
	importTokenInfo := importData["token_info"].(map[string]any)
	requireSafeKiroTokenInfo(t, importTokenInfo)
	require.Equal(t, "client-2", importTokenInfo["client_id"])
	require.Equal(t, "eu-west-1", importTokenInfo["region"])
	require.Equal(t, true, importTokenInfo["has_refresh_token"])
	require.Equal(t, "access-import", importData["credentials"].(map[string]any)["access_token"])
	require.Equal(t, "refresh-import", importData["credentials"].(map[string]any)["refresh_token"])
	require.Equal(t, "secret-2", importData["credentials"].(map[string]any)["client_secret"])
	require.Equal(t, "client-2", importData["credentials"].(map[string]any)["client_id"])
}

func TestKiroOAuthHandler_ImportTokenRefreshesEmailRefreshTokenPayload(t *testing.T) {
	refreshToken := kiroHandlerTestRefreshToken("email-import")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/refreshToken", r.URL.Path)
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, refreshToken, body["refreshToken"])
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accessToken":  "access-email-import",
			"refreshToken": "refresh-email-new",
			"expiresIn":    3600,
		})
	}))
	defer server.Close()

	svc := service.NewKiroOAuthService(nil)
	svc.SetSocialBaseURLForTest(server.URL)
	router := newKiroOAuthTestRouter(NewKiroOAuthHandler(svc))

	body, err := json.Marshal(map[string]string{
		"token_json": `{"email":"user@example.com","refreshToken":"` + refreshToken + `"}`,
	})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/import", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	data := decodeKiroOAuthResponse(t, rec)["data"].(map[string]any)
	credentials := data["credentials"].(map[string]any)
	require.Equal(t, "access-email-import", credentials["access_token"])
	require.Equal(t, "refresh-email-new", credentials["refresh_token"])
	require.Equal(t, "social", credentials["auth_method"])
	require.Equal(t, "user@example.com", credentials["email"])
}

func TestKiroOAuthHandler_ImportTokenAcceptsCompactSocialAccountLine(t *testing.T) {
	refreshToken := kiroHandlerTestRefreshToken("compact-social")
	router := newKiroOAuthTestRouter(NewKiroOAuthHandler(service.NewKiroOAuthService(nil)))
	body, err := json.Marshal(map[string]string{
		"token_json": "user@example.com----secret-pass----access-social----" + refreshToken,
	})
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/import", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	data := decodeKiroOAuthResponse(t, rec)["data"].(map[string]any)
	tokenInfo := data["token_info"].(map[string]any)
	requireSafeKiroTokenInfo(t, tokenInfo)
	require.Equal(t, "social", tokenInfo["auth_method"])
	credentials := data["credentials"].(map[string]any)
	require.Equal(t, "access-social", credentials["access_token"])
	require.Equal(t, refreshToken, credentials["refresh_token"])
	require.Equal(t, "social", credentials["auth_method"])
	require.Equal(t, "user@example.com", credentials["email"])
	require.Equal(t, "secret-pass", credentials["password"])
	require.NotContains(t, credentials, "client_id")
	require.NotContains(t, credentials, "client_secret")
}

func TestKiroOAuthHandler_IAMSSOStartAndComplete(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/client/register", func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		_ = json.NewEncoder(w).Encode(map[string]any{"clientId": "client-sso", "clientSecret": "secret-sso"})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "authorization_code", body["grantType"])
		require.Equal(t, "auth-code", body["code"])
		require.NotEmpty(t, body["codeVerifier"])
		_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": "access-sso", "refreshToken": "refresh-sso", "expiresIn": 3600})
	})
	svc := service.NewKiroOAuthService(&http.Client{Transport: kiroOAuthRoundTripper{handler: mux}})
	router := newKiroOAuthTestRouter(NewKiroOAuthHandler(svc))

	startBody, err := json.Marshal(map[string]string{"region": "us-west-2", "start_url": "https://example.awsapps.com/start"})
	require.NoError(t, err)
	startRec := httptest.NewRecorder()
	startReq := httptest.NewRequest(http.MethodPost, "/iam-sso/start", bytes.NewReader(startBody))
	startReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(startRec, startReq)
	require.Equal(t, http.StatusOK, startRec.Code)
	startData := decodeKiroOAuthResponse(t, startRec)["data"].(map[string]any)
	sessionID := startData["session_id"].(string)
	authorizeURL := startData["authorize_url"].(string)
	parsedAuthorizeURL, err := url.Parse(authorizeURL)
	require.NoError(t, err)
	state := parsedAuthorizeURL.Query().Get("state")
	require.NotEmpty(t, state)

	completeBody, err := json.Marshal(map[string]string{
		"session_id":   sessionID,
		"callback_url": "http://127.0.0.1/oauth/callback?code=auth-code&state=" + state,
	})
	require.NoError(t, err)
	completeRec := httptest.NewRecorder()
	completeReq := httptest.NewRequest(http.MethodPost, "/iam-sso/complete", bytes.NewReader(completeBody))
	completeReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(completeRec, completeReq)

	require.Equal(t, http.StatusOK, completeRec.Code)
	data := decodeKiroOAuthResponse(t, completeRec)["data"].(map[string]any)
	credentials := data["credentials"].(map[string]any)
	require.Equal(t, "access-sso", credentials["access_token"])
	require.Equal(t, "refresh-sso", credentials["refresh_token"])
	require.Equal(t, "client-sso", credentials["client_id"])
	require.Equal(t, "secret-sso", credentials["client_secret"])
	require.Equal(t, "idc", credentials["auth_method"])
}

func TestKiroOAuthHandler_ImportTokenAcceptsCredentialsExportFormat(t *testing.T) {
	router := newKiroOAuthTestRouter(NewKiroOAuthHandler(service.NewKiroOAuthService(nil)))
	tokenJSON := `{
		"accounts":[
			{"platform":"openai","credentials":{"api_key":"sk-openai"}},
			{"platform":"kiro","credentials":{"accessToken":"access-export","refreshToken":"refresh-export","expiresAt":1893456000,"authMethod":"social","region":"us-west-2"}}
		]
	}`
	body, err := json.Marshal(map[string]string{"token_json": tokenJSON})
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/import", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	data := decodeKiroOAuthResponse(t, rec)["data"].(map[string]any)
	credentials := data["credentials"].(map[string]any)
	require.Equal(t, "access-export", credentials["access_token"])
	require.Equal(t, "refresh-export", credentials["refresh_token"])
	require.Equal(t, "social", credentials["auth_method"])
	require.Equal(t, "us-west-2", credentials["region"])
}

func TestKiroOAuthHandler_RefreshTokenUsesProxyID(t *testing.T) {
	refreshToken := kiroHandlerTestRefreshToken("proxy")
	proxyHits := 0
	var seenURL string
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits++
		seenURL = r.URL.String()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accessToken":  "access-proxy",
			"refreshToken": "refresh-proxy-new",
			"expiresIn":    3600,
		})
	}))
	defer proxyServer.Close()
	proxyURL, err := url.Parse(proxyServer.URL)
	require.NoError(t, err)
	proxyPort, err := strconv.Atoi(proxyURL.Port())
	require.NoError(t, err)
	proxyID := int64(71)

	svc := service.NewKiroOAuthService(nil)
	svc.SetProxyRepository(&fakeKiroHandlerProxyRepo{proxies: map[int64]*service.Proxy{
		proxyID: {ID: proxyID, Protocol: proxyURL.Scheme, Host: proxyURL.Hostname(), Port: proxyPort, Status: service.StatusActive},
	}})
	svc.SetSocialBaseURLForTest("http://kiro-social.test")
	router := newKiroOAuthTestRouter(NewKiroOAuthHandler(svc))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/refresh", bytes.NewBufferString(`{"auth_method":"social","refresh_token":"`+refreshToken+`","proxy_id":71}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, proxyHits)
	require.Equal(t, "http://kiro-social.test/refreshToken", seenURL)
	data := decodeKiroOAuthResponse(t, rec)["data"].(map[string]any)
	credentials := data["credentials"].(map[string]any)
	require.Equal(t, "access-proxy", credentials["access_token"])
}

func TestKiroOAuthHandler_RefreshTokenSocialAcceptsRefreshTokenOnly(t *testing.T) {
	refreshToken := kiroHandlerTestRefreshToken("social")
	mux := http.NewServeMux()
	mux.HandleFunc("/refreshToken", func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, refreshToken, body["refreshToken"])
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accessToken":  "access-social",
			"refreshToken": "refresh-social-new",
			"profileArn":   "arn:aws:codewhisperer:us-west-2:123456789012:profile/social",
			"expiresIn":    3600,
		})
	})

	svc := service.NewKiroOAuthService(&http.Client{Transport: kiroOAuthRoundTripper{handler: mux}})
	router := newKiroOAuthTestRouter(NewKiroOAuthHandler(svc))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/refresh", bytes.NewBufferString(`{"auth_method":"social","refresh_token":"`+refreshToken+`","region":"us-west-2"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	data := decodeKiroOAuthResponse(t, rec)["data"].(map[string]any)
	credentials := data["credentials"].(map[string]any)
	require.Equal(t, "access-social", credentials["access_token"])
	require.Equal(t, "refresh-social-new", credentials["refresh_token"])
	require.Equal(t, "social", credentials["auth_method"])
	require.Equal(t, "arn:aws:codewhisperer:us-west-2:123456789012:profile/social", credentials["profile_arn"])
	require.NotContains(t, credentials, "client_secret")
}

func TestKiroOAuthHandler_RefreshTokenSocialPassesThroughRawUpstreamError(t *testing.T) {
	refreshToken := kiroHandlerTestRefreshToken("social-error")
	mux := http.NewServeMux()
	mux.HandleFunc("/refreshToken", func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(map[string]any{"message": "upstream rate limited"})
	})

	svc := service.NewKiroOAuthService(&http.Client{Transport: kiroOAuthRoundTripper{handler: mux}})
	router := newKiroOAuthTestRouter(NewKiroOAuthHandler(svc))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/refresh", bytes.NewBufferString(`{"auth_method":"social","refresh_token":"`+refreshToken+`","region":"us-west-2"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	envelope := decodeKiroOAuthResponse(t, rec)
	require.Equal(t, "refresh kiro social token failed: upstream rate limited: http 429", envelope["message"])
}

func TestKiroOAuthHandler_PollAccessDeniedReturnsStatus(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/client/register", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"clientId": "client-1", "clientSecret": "secret-1"})
	})
	mux.HandleFunc("/device_authorization", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"deviceCode":      "device-1",
			"userCode":        "ABCD-EFGH",
			"verificationUri": "https://example.test/verify",
			"interval":        5,
			"expiresIn":       600,
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "access_denied"})
	})

	svc := service.NewKiroOAuthService(&http.Client{Transport: kiroOAuthRoundTripper{handler: mux}})
	router := newKiroOAuthTestRouter(NewKiroOAuthHandler(svc))

	startRec := httptest.NewRecorder()
	startReq := httptest.NewRequest(http.MethodPost, "/start", bytes.NewBufferString(`{}`))
	startReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(startRec, startReq)
	require.Equal(t, http.StatusOK, startRec.Code)
	sessionID := decodeKiroOAuthResponse(t, startRec)["data"].(map[string]any)["session_id"].(string)

	pollRec := httptest.NewRecorder()
	pollReq := httptest.NewRequest(http.MethodPost, "/poll", bytes.NewBufferString(`{"session_id":"`+sessionID+`"}`))
	pollReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(pollRec, pollReq)

	require.Equal(t, http.StatusOK, pollRec.Code)
	pollData := decodeKiroOAuthResponse(t, pollRec)["data"].(map[string]any)
	require.Equal(t, "access_denied", pollData["status"])
	require.Contains(t, pollData["error"], "authorization denied")
}

func TestKiroOAuthHandler_PollNonCompletedStatuses(t *testing.T) {
	cases := []struct {
		name       string
		errorCode  string
		wantStatus string
		wantError  string
		wantInt    any
	}{
		{name: "slow down", errorCode: "slow_down", wantStatus: "slow_down", wantInt: float64(10)},
		{name: "expired", errorCode: "expired_token", wantStatus: "expired", wantError: "expired"},
		{name: "generic error", errorCode: "invalid_request", wantStatus: "error", wantError: "authorization error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("/client/register", func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"clientId": "client-1", "clientSecret": "secret-1"})
			})
			mux.HandleFunc("/device_authorization", func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"deviceCode":      "device-1",
					"userCode":        "ABCD-EFGH",
					"verificationUri": "https://example.test/verify",
					"interval":        5,
					"expiresIn":       600,
				})
			})
			mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": tc.errorCode})
			})

			svc := service.NewKiroOAuthService(&http.Client{Transport: kiroOAuthRoundTripper{handler: mux}})
			router := newKiroOAuthTestRouter(NewKiroOAuthHandler(svc))

			startRec := httptest.NewRecorder()
			startReq := httptest.NewRequest(http.MethodPost, "/start", bytes.NewBufferString(`{}`))
			startReq.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(startRec, startReq)
			require.Equal(t, http.StatusOK, startRec.Code)
			sessionID := decodeKiroOAuthResponse(t, startRec)["data"].(map[string]any)["session_id"].(string)

			pollRec := httptest.NewRecorder()
			pollReq := httptest.NewRequest(http.MethodPost, "/poll", bytes.NewBufferString(`{"session_id":"`+sessionID+`"}`))
			pollReq.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(pollRec, pollReq)

			require.Equal(t, http.StatusOK, pollRec.Code)
			pollData := decodeKiroOAuthResponse(t, pollRec)["data"].(map[string]any)
			require.Equal(t, tc.wantStatus, pollData["status"])
			if tc.wantError != "" {
				require.Contains(t, pollData["error"], tc.wantError)
			}
			if tc.wantInt != nil {
				require.Equal(t, tc.wantInt, pollData["interval"])
			}
		})
	}
}

func TestKiroOAuthHandler_Validation(t *testing.T) {
	router := newKiroOAuthTestRouter(NewKiroOAuthHandler(service.NewKiroOAuthService(nil)))

	cases := []struct {
		name string
		path string
		body string
	}{
		{name: "poll missing session", path: "/poll", body: `{}`},
		{name: "refresh idc missing credentials", path: "/refresh", body: `{"auth_method":"idc","refresh_token":"refresh-1"}`},
		{name: "import missing token json", path: "/import", body: `{}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusBadRequest, rec.Code)
		})
	}
}
