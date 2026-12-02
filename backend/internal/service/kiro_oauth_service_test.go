package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func kiroTestRefreshToken(label string) string {
	return "kiro-test-refresh-token-" + label + "-" + strings.Repeat("x", 128)
}

func TestKiroOAuthService_ImportTokenJSON(t *testing.T) {
	svc := NewKiroOAuthService(nil)

	before := time.Now().Unix()
	tokenInfo, err := svc.ImportTokenJSON(`{
		"accessToken":"access-1",
		"refresh_token":"refresh-1",
		"machineId":"2582956e-cc88-4669-b546-07adbffcb894",
		"clientId":"client-1",
		"client_secret":"secret-1",
		"expiresIn":3600,
		"tokenType":"Bearer",
		"scope":"codewhisperer:completions",
		"region":"us-west-2"
	}`)
	after := time.Now().Unix()

	require.NoError(t, err)
	require.Equal(t, "access-1", tokenInfo.AccessToken)
	require.Equal(t, "refresh-1", tokenInfo.RefreshToken)
	require.Equal(t, "client-1", tokenInfo.ClientID)
	require.Equal(t, "secret-1", tokenInfo.ClientSecret)
	require.Equal(t, int64(3600), tokenInfo.ExpiresIn)
	require.GreaterOrEqual(t, tokenInfo.ExpiresAt, before+3600)
	require.LessOrEqual(t, tokenInfo.ExpiresAt, after+3600)
	require.Equal(t, "Bearer", tokenInfo.TokenType)
	require.Equal(t, "codewhisperer:completions", tokenInfo.Scope)
	require.Equal(t, "us-west-2", tokenInfo.Region)
	require.Equal(t, "2582956ecc884669b54607adbffcb8942582956ecc884669b54607adbffcb894", tokenInfo.MachineID)
	require.Equal(t, "2582956ecc884669b54607adbffcb8942582956ecc884669b54607adbffcb894", svc.BuildAccountCredentials(tokenInfo)["machine_id"])
}

func TestKiroOAuthService_ImportTokenJSONAcceptsRFC3339ExpiresAt(t *testing.T) {
	svc := NewKiroOAuthService(nil)

	tokenInfo, err := svc.ImportTokenJSON(`{
		"accessToken":"access-rfc3339",
		"refreshToken":"refresh-rfc3339",
		"expiresAt":"2030-01-02T03:04:05Z",
		"authMethod":"builderid",
		"region":"us-west-2"
	}`)

	require.NoError(t, err)
	require.Equal(t, "access-rfc3339", tokenInfo.AccessToken)
	require.Equal(t, int64(1893553445), tokenInfo.ExpiresAt)
	require.Equal(t, "idc", tokenInfo.AuthMethod)
}

func TestKiroOAuthService_ImportTokenJSONCanonicalizesSocialAuthAliases(t *testing.T) {
	svc := NewKiroOAuthService(nil)

	tokenInfo, err := svc.ImportTokenJSON(`{
		"accessToken":"access-social-alias",
		"refreshToken":"refresh-social-alias",
		"expiresAt":1893456000,
		"authMethod":"github"
	}`)

	require.NoError(t, err)
	require.Equal(t, "social", tokenInfo.AuthMethod)
}

func TestKiroOAuthService_ImportTokenJSONCredentialsArray(t *testing.T) {
	svc := NewKiroOAuthService(nil)

	tokenInfo, err := svc.ImportTokenJSON(`{
		"credentials":[
			{"accessToken":"access-array","refreshToken":"refresh-array","expiresAt":1893456000,"authMethod":"social","region":"us-west-2"},
			{"accessToken":"access-array-2","refreshToken":"refresh-array-2","expiresAt":1893457000,"authMethod":"idc","region":"us-east-1"}
		]
	}`)

	require.NoError(t, err)
	require.Equal(t, "access-array", tokenInfo.AccessToken)
	require.Equal(t, "refresh-array", tokenInfo.RefreshToken)
	require.Equal(t, int64(1893456000), tokenInfo.ExpiresAt)
	require.Equal(t, "social", tokenInfo.AuthMethod)
	require.Equal(t, "us-west-2", tokenInfo.Region)
}

func TestKiroOAuthService_ImportTokenJSONExportAccountsFormat(t *testing.T) {
	svc := NewKiroOAuthService(nil)

	tokenInfo, err := svc.ImportTokenJSON(`{
		"accounts":[
			{
				"name":"Kiro IDE",
				"credentials":{"access_token":"access-export","refresh_token":"refresh-export","expires_at":"1893456001","auth_method":"idc","client_id":"client-export","client_secret":"secret-export"}
			}
		]
	}`)

	require.NoError(t, err)
	require.Equal(t, "access-export", tokenInfo.AccessToken)
	require.Equal(t, "refresh-export", tokenInfo.RefreshToken)
	require.Equal(t, int64(1893456001), tokenInfo.ExpiresAt)
	require.Equal(t, "idc", tokenInfo.AuthMethod)
	require.Equal(t, "client-export", tokenInfo.ClientID)
	require.Equal(t, "secret-export", tokenInfo.ClientSecret)
}

func TestKiroOAuthService_ImportTokenJSONExportAccountsSkipsNonKiro(t *testing.T) {
	svc := NewKiroOAuthService(nil)

	tokenInfo, err := svc.ImportTokenJSON(`{
		"accounts":[
			{"platform":"openai","credentials":{"api_key":"sk-openai"}},
			{"platform":"kiro","credentials":{"access_token":"access-kiro","refresh_token":"refresh-kiro","expires_at":1893456003,"region":"us-west-2"}}
		]
	}`)

	require.NoError(t, err)
	require.Equal(t, "access-kiro", tokenInfo.AccessToken)
	require.Equal(t, "refresh-kiro", tokenInfo.RefreshToken)
	require.Equal(t, "us-west-2", tokenInfo.Region)
}

func TestKiroOAuthService_ImportTokenJSONRootArray(t *testing.T) {
	svc := NewKiroOAuthService(nil)

	tokenInfo, err := svc.ImportTokenJSON(`[
		{"access_token":"access-root-array","refresh_token":"refresh-root-array","expires_at":1893456002,"region":"eu-west-1"}
	]`)

	require.NoError(t, err)
	require.Equal(t, "access-root-array", tokenInfo.AccessToken)
	require.Equal(t, "refresh-root-array", tokenInfo.RefreshToken)
	require.Equal(t, "eu-west-1", tokenInfo.Region)
}

func TestKiroOAuthService_ImportTokenJSONRefreshesEmailRefreshTokenPayload(t *testing.T) {
	refreshToken := kiroTestRefreshToken("email-import")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/refreshToken", r.URL.Path)
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, refreshToken, body["refreshToken"])
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accessToken":  "access-email-import",
			"refreshToken": "refresh-email-new",
			"expiresIn":    3600,
			"profileArn":   "arn:aws:codewhisperer:us-east-1:123456789012:profile/email",
		})
	}))
	defer server.Close()

	svc := NewKiroOAuthService(nil)
	svc.socialBaseURL = server.URL

	tokenInfo, err := svc.ImportTokenJSON(context.Background(), `{
		"email":"user@example.com",
		"refreshToken":"`+refreshToken+`"
	}`)

	require.NoError(t, err)
	require.Equal(t, "access-email-import", tokenInfo.AccessToken)
	require.Equal(t, "refresh-email-new", tokenInfo.RefreshToken)
	require.Equal(t, "social", tokenInfo.AuthMethod)
	require.Equal(t, "user@example.com", tokenInfo.Email)
	require.Equal(t, "arn:aws:codewhisperer:us-east-1:123456789012:profile/email", tokenInfo.ProfileARN)
	require.Greater(t, tokenInfo.ExpiresAt, time.Now().Unix())
}

func TestKiroOAuthService_ImportTokenJSONAcceptsCompactSocialAccountLine(t *testing.T) {
	refreshToken := kiroTestRefreshToken("compact-social")
	svc := NewKiroOAuthService(nil)

	tokenInfo, err := svc.ImportTokenJSON("user@example.com----secret-pass----access-social----" + refreshToken)

	require.NoError(t, err)
	require.Equal(t, "access-social", tokenInfo.AccessToken)
	require.Equal(t, refreshToken, tokenInfo.RefreshToken)
	require.Equal(t, "social", tokenInfo.AuthMethod)
	require.Equal(t, "user@example.com", tokenInfo.Email)
	require.Zero(t, tokenInfo.ExpiresAt)
	credentials := svc.BuildAccountCredentials(tokenInfo)
	require.Equal(t, "secret-pass", credentials["password"])
	require.Equal(t, "social", credentials["auth_method"])
	require.NotContains(t, credentials, "client_id")
	require.NotContains(t, credentials, "client_secret")
}

func TestKiroOAuthService_ImportTokenJSONMissingAccessToken(t *testing.T) {
	svc := NewKiroOAuthService(nil)

	tokenInfo, err := svc.ImportTokenJSON(`{"expiresIn":3600,"authMethod":"social"}`)

	require.Error(t, err)
	require.Nil(t, tokenInfo)
	require.Contains(t, err.Error(), "access_token")
}

func TestKiroOAuthService_ImportTokenJSONMissingExpiry(t *testing.T) {
	svc := NewKiroOAuthService(nil)

	tokenInfo, err := svc.ImportTokenJSON(`{"access_token":"access-1","refresh_token":"refresh-1"}`)

	require.Error(t, err)
	require.Nil(t, tokenInfo)
	require.Contains(t, err.Error(), "expiry")
}

func TestKiroOAuthService_IAMSSOLoginStartAndComplete(t *testing.T) {
	var tokenRequest map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/client/register":
			require.Equal(t, http.MethodPost, r.Method)
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, "https://example.awsapps.com/start", body["issuerUrl"])
			require.Contains(t, body["grantTypes"], "authorization_code")
			require.Contains(t, body["grantTypes"], "refresh_token")
			require.Contains(t, body["redirectUris"], "http://127.0.0.1/oauth/callback")
			_ = json.NewEncoder(w).Encode(map[string]any{"clientId": "client-sso", "clientSecret": "secret-sso"})
		case "/token":
			require.Equal(t, http.MethodPost, r.Method)
			require.NoError(t, json.NewDecoder(r.Body).Decode(&tokenRequest))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"accessToken":  "access-sso",
				"refreshToken": "refresh-sso",
				"expiresIn":    3600,
				"tokenType":    "Bearer",
			})
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	svc := NewKiroOAuthService(server.Client())
	svc.oidcBaseURL = server.URL
	start, err := svc.StartIAMSSOLogin(context.Background(), KiroIAMSSOLoginInput{
		Region:      "us-west-2",
		StartURL:    "https://example.awsapps.com/start",
		RedirectURI: "http://127.0.0.1/oauth/callback",
	})
	require.NoError(t, err)
	require.NotEmpty(t, start.SessionID)
	require.Equal(t, "us-west-2", start.Region)
	require.Equal(t, int64(600), start.ExpiresIn)
	authorizeURL, err := url.Parse(start.AuthorizeURL)
	require.NoError(t, err)
	require.Equal(t, server.URL+"/authorize", server.URL+authorizeURL.Path)
	query := authorizeURL.Query()
	require.Equal(t, "code", query.Get("response_type"))
	require.Equal(t, "client-sso", query.Get("client_id"))
	require.Equal(t, "S256", query.Get("code_challenge_method"))
	require.NotEmpty(t, query.Get("code_challenge"))
	require.NotEmpty(t, query.Get("state"))
	require.Contains(t, query.Get("scopes"), "codewhisperer:completions")

	tokenInfo, err := svc.CompleteIAMSSOLogin(context.Background(), start.SessionID, "http://127.0.0.1/oauth/callback?code=auth-code&state="+query.Get("state"))
	require.NoError(t, err)
	require.Equal(t, "access-sso", tokenInfo.AccessToken)
	require.Equal(t, "refresh-sso", tokenInfo.RefreshToken)
	require.Equal(t, "client-sso", tokenInfo.ClientID)
	require.Equal(t, "secret-sso", tokenInfo.ClientSecret)
	require.Equal(t, "idc", tokenInfo.AuthMethod)
	require.Equal(t, "us-west-2", tokenInfo.Region)
	require.Equal(t, "authorization_code", tokenRequest["grantType"])
	require.Equal(t, "auth-code", tokenRequest["code"])
	require.NotEmpty(t, tokenRequest["codeVerifier"])
}

func TestKiroOAuthService_RefreshTokenSocialDoesNotRequireClientCredentials(t *testing.T) {
	refreshToken := kiroTestRefreshToken("social")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/refreshToken", r.URL.Path)
		require.Equal(t, http.MethodPost, r.Method)
		expectedMachineID := sha256HexForTest("KotlinNativeAPI/" + refreshToken)
		require.Contains(t, r.Header.Get("User-Agent"), "KiroIDE-0.12.345-")
		require.Contains(t, r.Header.Get("User-Agent"), expectedMachineID)
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, refreshToken, body["refreshToken"])
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accessToken":  "access-social",
			"refreshToken": "refresh-social-new",
			"profileArn":   "arn:aws:codewhisperer:us-west-2:123456789012:profile/social",
			"expiresIn":    3600,
			"tokenType":    "Bearer",
		})
	}))
	defer server.Close()

	svc := NewKiroOAuthService(server.Client())
	svc.socialBaseURL = server.URL

	tokenInfo, err := svc.RefreshToken(context.Background(), KiroRefreshTokenInput{
		AuthMethod:   "social",
		RefreshToken: refreshToken,
		Region:       "us-west-2",
		KiroVersion:  "0.12.345",
	})

	require.NoError(t, err)
	require.Equal(t, "access-social", tokenInfo.AccessToken)
	require.Equal(t, "refresh-social-new", tokenInfo.RefreshToken)
	require.Equal(t, "arn:aws:codewhisperer:us-west-2:123456789012:profile/social", tokenInfo.ProfileARN)
	require.Equal(t, "social", tokenInfo.AuthMethod)
	require.Equal(t, "us-west-2", tokenInfo.Region)
	require.Equal(t, sha256HexForTest("KotlinNativeAPI/refresh-social-new"), tokenInfo.MachineID)
}

func TestKiroOAuthService_RefreshTokenRejectsInvalidTokenBeforeNetwork(t *testing.T) {
	tests := []struct {
		name         string
		refreshToken string
	}{
		{name: "short", refreshToken: "short-refresh-token"},
		{name: "truncated", refreshToken: "refresh-social..."},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				_ = json.NewEncoder(w).Encode(map[string]any{
					"accessToken": "access-social",
					"expiresIn":   3600,
				})
			}))
			defer server.Close()

			svc := NewKiroOAuthService(server.Client())
			svc.socialBaseURL = server.URL

			tokenInfo, err := svc.RefreshToken(context.Background(), KiroRefreshTokenInput{
				AuthMethod:   "social",
				RefreshToken: tt.refreshToken,
				Region:       "us-west-2",
			})

			require.Error(t, err)
			require.Nil(t, tokenInfo)
			require.Contains(t, err.Error(), "truncated")
			require.Equal(t, 0, calls)
		})
	}
}

func TestKiroOAuthService_RefreshAccountTokenUsesAccountProxyID(t *testing.T) {
	refreshToken := kiroTestRefreshToken("account-proxy")
	proxyHits := 0
	var seenProxyURL string
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits++
		seenProxyURL = r.URL.String()
		require.Equal(t, http.MethodPost, r.Method)
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, refreshToken, body["refreshToken"])
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accessToken":  "access-via-proxy",
			"refreshToken": "refresh-via-proxy-new",
			"expiresIn":    3600,
		})
	}))
	defer proxyServer.Close()

	proxyURL, err := url.Parse(proxyServer.URL)
	require.NoError(t, err)
	proxyPort, err := strconv.Atoi(proxyURL.Port())
	require.NoError(t, err)
	proxyID := int64(41)

	svc := NewKiroOAuthService(nil)
	svc.SetProxyRepository(&fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{
		proxyID: {ID: proxyID, Protocol: proxyURL.Scheme, Host: proxyURL.Hostname(), Port: proxyPort, Status: StatusActive},
	}})
	svc.socialBaseURL = "http://kiro-social.test"

	account := &Account{
		ID:       7001,
		Platform: PlatformKiro,
		Type:     AccountTypeOAuth,
		ProxyID:  &proxyID,
		Credentials: map[string]any{
			"refresh_token": refreshToken,
			"auth_method":   "social",
			"region":        "us-east-1",
		},
	}

	tokenInfo, err := svc.RefreshAccountToken(context.Background(), account)

	require.NoError(t, err)
	require.Equal(t, "access-via-proxy", tokenInfo.AccessToken)
	require.Equal(t, 1, proxyHits)
	require.Equal(t, "http://kiro-social.test/refreshToken", seenProxyURL)
}

func TestKiroOAuthService_RefreshTokenWithProxyURLDoesNotBypassProxyOnTransportError(t *testing.T) {
	refreshToken := kiroTestRefreshToken("strict-proxy")
	directCalls := 0
	svc := NewKiroOAuthService(nil)
	svc.directHTTPClient = &http.Client{Transport: kiroOAuthRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		directCalls++
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"accessToken":"direct-access","expiresIn":3600}`)),
		}, nil
	})}

	tokenInfo, err := svc.RefreshToken(context.Background(), KiroRefreshTokenInput{
		AuthMethod:   "social",
		RefreshToken: refreshToken,
		Region:       "us-west-2",
		ProxyURL:     "http://127.0.0.1:1",
	})

	require.Error(t, err)
	require.Nil(t, tokenInfo)
	require.Equal(t, 0, directCalls)
}

func TestKiroOAuthService_RefreshTokenFallsBackToDirectClientOnTransportError(t *testing.T) {
	refreshToken := kiroTestRefreshToken("social-fallback")
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Equal(t, "/refreshToken", r.URL.Path)
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, refreshToken, body["refreshToken"])
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accessToken":  "access-social",
			"refreshToken": "refresh-social-new",
			"expiresIn":    3600,
			"tokenType":    "Bearer",
		})
	}))
	defer server.Close()

	svc := NewKiroOAuthService(&http.Client{Transport: kiroOAuthRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	})})
	svc.directHTTPClient = server.Client()
	svc.socialBaseURL = server.URL

	tokenInfo, err := svc.RefreshToken(context.Background(), KiroRefreshTokenInput{
		AuthMethod:   "social",
		RefreshToken: refreshToken,
		Region:       "us-west-2",
	})

	require.NoError(t, err)
	require.Equal(t, "access-social", tokenInfo.AccessToken)
	require.Equal(t, 1, calls)
}

func TestKiroOAuthService_RefreshTokenDoesNotFallbackOnBusinessError(t *testing.T) {
	refreshToken := kiroTestRefreshToken("business-no-fallback")
	directCalls := 0
	svc := NewKiroOAuthService(&http.Client{Transport: kiroOAuthRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return nil, errors.New("business rule failed")
	})})
	svc.directHTTPClient = &http.Client{Transport: kiroOAuthRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		directCalls++
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	})}

	tokenInfo, err := svc.RefreshToken(context.Background(), KiroRefreshTokenInput{
		AuthMethod:   "social",
		RefreshToken: refreshToken,
		Region:       "us-west-2",
	})

	require.Error(t, err)
	require.Nil(t, tokenInfo)
	require.Contains(t, err.Error(), "business rule failed")
	require.Equal(t, 0, directCalls)
}

func TestKiroOAuthService_RefreshTokenDoesNotFallbackOnContextCancellation(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{name: "canceled", err: context.Canceled},
		{name: "deadline", err: context.DeadlineExceeded},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			refreshToken := kiroTestRefreshToken("context-no-fallback-" + tt.name)
			directCalls := 0
			svc := NewKiroOAuthService(&http.Client{Transport: kiroOAuthRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				return nil, tt.err
			})})
			svc.directHTTPClient = &http.Client{Transport: kiroOAuthRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				directCalls++
				return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
			})}

			tokenInfo, err := svc.RefreshToken(context.Background(), KiroRefreshTokenInput{
				AuthMethod:   "social",
				RefreshToken: refreshToken,
				Region:       "us-west-2",
			})

			require.Error(t, err)
			require.Nil(t, tokenInfo)
			require.ErrorIs(t, err, tt.err)
			require.Equal(t, 0, directCalls)
		})
	}
}

type kiroOAuthRoundTripperFunc func(req *http.Request) (*http.Response, error)

func (fn kiroOAuthRoundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestKiroOAuthService_RefreshTokenInvalidGrantIsHardFailure(t *testing.T) {
	tests := []struct {
		name string
		body map[string]any
	}{
		{name: "error only", body: map[string]any{"error": "invalid_grant"}},
		{name: "description without refresh", body: map[string]any{"error": "invalid_grant", "error_description": "authorization grant is invalid"}},
		{name: "message contains invalid grant", body: map[string]any{"message": "Invalid refresh token provided: invalid_grant"}},
		{name: "nested detail contains invalid grant", body: map[string]any{"detail": map[string]any{"error_description": "invalid_grant"}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			refreshToken := kiroTestRefreshToken("invalid-" + strings.ReplaceAll(tt.name, " ", "-"))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(tt.body)
			}))
			defer server.Close()

			directCalls := 0
			svc := NewKiroOAuthService(server.Client())
			svc.directHTTPClient = &http.Client{Transport: kiroOAuthRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				directCalls++
				return nil, errors.New("direct fallback must not be used")
			})}
			svc.socialBaseURL = server.URL

			tokenInfo, err := svc.RefreshToken(context.Background(), KiroRefreshTokenInput{
				AuthMethod:   "social",
				RefreshToken: refreshToken,
				Region:       "us-west-2",
			})

			require.Error(t, err)
			require.Nil(t, tokenInfo)
			var invalidErr *KiroInvalidRefreshTokenError
			require.ErrorAs(t, err, &invalidErr)
			require.Equal(t, 0, directCalls)
		})
	}
}

func TestKiroOAuthService_BuildAccountCredentialsOmitsZeroExpiry(t *testing.T) {
	svc := NewKiroOAuthService(nil)

	creds := svc.BuildAccountCredentials(&KiroTokenInfo{AccessToken: "access-1"})

	require.Equal(t, "access-1", creds["access_token"])
	require.NotContains(t, creds, "expires_at")
}

func TestKiroOAuthService_StartBuilderIDDeviceFlowAndPoll(t *testing.T) {
	var sawRegister, sawDeviceAuthorization, sawToken bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/client/register":
			sawRegister = true
			require.Equal(t, http.MethodPost, r.Method)
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, "Kiro", body["clientName"])
			require.Equal(t, "public", body["clientType"])
			require.Contains(t, body["grantTypes"], "urn:ietf:params:oauth:grant-type:device_code")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"clientId":     "client-1",
				"clientSecret": "secret-1",
			})
		case "/device_authorization":
			sawDeviceAuthorization = true
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, "client-1", body["clientId"])
			require.Equal(t, "secret-1", body["clientSecret"])
			require.Equal(t, kiroBuilderIDStartURL, body["startUrl"])
			_ = json.NewEncoder(w).Encode(map[string]any{
				"deviceCode":              "device-1",
				"userCode":                "ABCD-EFGH",
				"verificationUri":         "https://example.test/verify",
				"verificationUriComplete": "https://example.test/verify?user_code=ABCD-EFGH",
				"interval":                7,
				"expiresIn":               600,
			})
		case "/token":
			sawToken = true
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, "client-1", body["clientId"])
			require.Equal(t, "secret-1", body["clientSecret"])
			require.Equal(t, "urn:ietf:params:oauth:grant-type:device_code", body["grantType"])
			require.Equal(t, "device-1", body["deviceCode"])
			_ = json.NewEncoder(w).Encode(map[string]any{
				"accessToken":  "access-1",
				"refreshToken": "refresh-1",
				"expiresIn":    3600,
				"tokenType":    "Bearer",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	svc := NewKiroOAuthService(server.Client())
	svc.oidcBaseURL = server.URL

	session, err := svc.StartBuilderIDDeviceFlow(context.Background(), "us-west-2")
	require.NoError(t, err)
	require.NotEmpty(t, session.ID)
	require.Equal(t, "client-1", session.ClientID)
	require.Equal(t, "secret-1", session.ClientSecret)
	require.Equal(t, "device-1", session.DeviceCode)
	require.Equal(t, "ABCD-EFGH", session.UserCode)
	require.Equal(t, "https://example.test/verify", session.VerificationURI)
	require.Equal(t, "https://example.test/verify?user_code=ABCD-EFGH", session.VerificationURIComplete)
	require.Equal(t, 7, session.Interval)
	require.Equal(t, "us-west-2", session.Region)

	poll, err := svc.PollBuilderIDDeviceFlow(context.Background(), session.ID)
	require.NoError(t, err)
	require.Equal(t, "completed", poll.Status)
	require.Equal(t, "access-1", poll.TokenInfo.AccessToken)
	require.Equal(t, "refresh-1", poll.TokenInfo.RefreshToken)
	require.Equal(t, "client-1", poll.TokenInfo.ClientID)
	require.Equal(t, "secret-1", poll.TokenInfo.ClientSecret)
	require.Equal(t, "us-west-2", poll.TokenInfo.Region)
	require.True(t, sawRegister)
	require.True(t, sawDeviceAuthorization)
	require.True(t, sawToken)
}

func TestKiroOAuthService_PollBuilderIDDeviceFlowPending(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/token", r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "authorization_pending"})
	}))
	defer server.Close()

	svc := NewKiroOAuthService(server.Client())
	svc.oidcBaseURL = server.URL
	svc.sessions.Store("session-1", &KiroDeviceFlowSession{
		ID:           "session-1",
		ClientID:     "client-1",
		ClientSecret: "secret-1",
		DeviceCode:   "device-1",
		ExpiresAt:    time.Now().Add(time.Minute),
		Region:       "us-east-1",
	})

	poll, err := svc.PollBuilderIDDeviceFlow(context.Background(), "session-1")
	require.NoError(t, err)
	require.Equal(t, "pending", poll.Status)
	require.Nil(t, poll.TokenInfo)
}

func TestKiroOAuthService_CleanupExpiredSessions(t *testing.T) {
	svc := NewKiroOAuthService(nil)
	svc.sessions.Store("expired", &KiroDeviceFlowSession{ID: "expired", ExpiresAt: time.Now().Add(-time.Second)})
	svc.sessions.Store("active", &KiroDeviceFlowSession{ID: "active", ExpiresAt: time.Now().Add(time.Minute)})

	removed := svc.CleanupExpiredSessions()

	require.Equal(t, 1, removed)
	_, expiredOK := svc.sessions.Load("expired")
	_, activeOK := svc.sessions.Load("active")
	require.False(t, expiredOK)
	require.True(t, activeOK)
}

func TestKiroOAuthService_PollBuilderIDDeviceFlowExpiredSessionDeletesSession(t *testing.T) {
	svc := NewKiroOAuthService(nil)
	svc.sessions.Store("session-1", &KiroDeviceFlowSession{ID: "session-1", ExpiresAt: time.Now().Add(-time.Second)})

	poll, err := svc.PollBuilderIDDeviceFlow(context.Background(), "session-1")

	require.Error(t, err)
	require.Nil(t, poll)
	require.Contains(t, err.Error(), "expired")
	_, ok := svc.sessions.Load("session-1")
	require.False(t, ok)
}

func TestKiroOAuthService_PollBuilderIDDeviceFlowSlowDownStoresCopy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/token", r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "slow_down"})
	}))
	defer server.Close()

	svc := NewKiroOAuthService(server.Client())
	svc.oidcBaseURL = server.URL
	original := &KiroDeviceFlowSession{
		ID:           "session-1",
		ClientID:     "client-1",
		ClientSecret: "secret-1",
		DeviceCode:   "device-1",
		Interval:     5,
		ExpiresAt:    time.Now().Add(time.Minute),
		Region:       "us-east-1",
	}
	svc.sessions.Store("session-1", original)

	poll, err := svc.PollBuilderIDDeviceFlow(context.Background(), "session-1")

	require.NoError(t, err)
	require.Equal(t, "slow_down", poll.Status)
	require.Equal(t, 10, poll.Interval)
	require.Equal(t, 5, original.Interval)
	raw, ok := svc.sessions.Load("session-1")
	require.True(t, ok)
	stored, ok := raw.(KiroDeviceFlowSession)
	require.True(t, ok)
	require.Equal(t, 10, stored.Interval)
}

func TestKiroOAuthService_PollBuilderIDDeviceFlowMissingAccessToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/token", r.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"refreshToken": "refresh-1",
			"expiresIn":    3600,
			"tokenType":    "Bearer",
		})
	}))
	defer server.Close()

	svc := NewKiroOAuthService(server.Client())
	svc.oidcBaseURL = server.URL
	svc.sessions.Store("session-1", &KiroDeviceFlowSession{
		ID:           "session-1",
		ClientID:     "client-1",
		ClientSecret: "secret-1",
		DeviceCode:   "device-1",
		ExpiresAt:    time.Now().Add(time.Minute),
		Region:       "us-east-1",
	})

	poll, err := svc.PollBuilderIDDeviceFlow(context.Background(), "session-1")

	require.Error(t, err)
	require.Nil(t, poll)
	require.Contains(t, err.Error(), "access_token")
	_, ok := svc.sessions.Load("session-1")
	require.True(t, ok)
}

func TestKiroOAuthService_PollBuilderIDDeviceFlowMissingExpiryKeepsSession(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/token", r.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accessToken":  "access-1",
			"refreshToken": "refresh-1",
			"tokenType":    "Bearer",
		})
	}))
	defer server.Close()

	svc := NewKiroOAuthService(server.Client())
	svc.oidcBaseURL = server.URL
	svc.sessions.Store("session-1", &KiroDeviceFlowSession{
		ID:           "session-1",
		ClientID:     "client-1",
		ClientSecret: "secret-1",
		DeviceCode:   "device-1",
		ExpiresAt:    time.Now().Add(time.Minute),
		Region:       "us-east-1",
	})

	poll, err := svc.PollBuilderIDDeviceFlow(context.Background(), "session-1")

	require.Error(t, err)
	require.Nil(t, poll)
	require.Contains(t, err.Error(), "expiry")
	_, ok := svc.sessions.Load("session-1")
	require.True(t, ok)
}

func TestKiroOAuthService_RefreshTokenMissingAccessToken(t *testing.T) {
	refreshToken := kiroTestRefreshToken("missing-access")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/token", r.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"refreshToken": "refresh-2",
			"expiresIn":    3600,
			"tokenType":    "Bearer",
		})
	}))
	defer server.Close()

	svc := NewKiroOAuthService(server.Client())
	svc.oidcBaseURL = server.URL

	tokenInfo, err := svc.RefreshToken(context.Background(), KiroRefreshTokenInput{
		RefreshToken: refreshToken,
		ClientID:     "client-1",
		ClientSecret: "secret-1",
		Region:       "us-west-2",
	})

	require.Error(t, err)
	require.Nil(t, tokenInfo)
	require.Contains(t, err.Error(), "access_token")
}

func TestKiroOAuthService_RefreshTokenMissingExpiry(t *testing.T) {
	refreshToken := kiroTestRefreshToken("missing-expiry")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/token", r.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accessToken":  "access-2",
			"refreshToken": "refresh-2",
			"tokenType":    "Bearer",
		})
	}))
	defer server.Close()

	svc := NewKiroOAuthService(server.Client())
	svc.oidcBaseURL = server.URL

	tokenInfo, err := svc.RefreshToken(context.Background(), KiroRefreshTokenInput{
		RefreshToken: refreshToken,
		ClientID:     "client-1",
		ClientSecret: "secret-1",
		Region:       "us-west-2",
	})

	require.Error(t, err)
	require.Nil(t, tokenInfo)
	require.Contains(t, err.Error(), "expiry")
}

func TestKiroOAuthService_RefreshToken(t *testing.T) {
	refreshToken := kiroTestRefreshToken("idc")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/token", r.URL.Path)
		require.Equal(t, "aws-sdk-js/3.980.0 KiroIDE", r.Header.Get("x-amz-user-agent"))
		require.Contains(t, r.Header.Get("user-agent"), "api/sso-oidc#3.980.0")
		require.Contains(t, r.Header.Get("user-agent"), "os/win32#10.0.22631")
		require.Contains(t, r.Header.Get("user-agent"), "md/nodejs#23.1.0")
		require.NotEmpty(t, r.Header.Get("amz-sdk-invocation-id"))
		require.Equal(t, "attempt=1; max=4", r.Header.Get("amz-sdk-request"))
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "refresh_token", body["grantType"])
		require.Equal(t, refreshToken, body["refreshToken"])
		require.Equal(t, "client-1", body["clientId"])
		require.Equal(t, "secret-1", body["clientSecret"])
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accessToken":  "access-2",
			"refreshToken": "refresh-2",
			"expiresIn":    3600,
			"tokenType":    "Bearer",
		})
	}))
	defer server.Close()

	svc := NewKiroOAuthService(server.Client())
	svc.oidcBaseURL = server.URL

	tokenInfo, err := svc.RefreshToken(context.Background(), KiroRefreshTokenInput{
		RefreshToken:  refreshToken,
		ClientID:      "client-1",
		ClientSecret:  "secret-1",
		Region:        "us-west-2",
		SystemVersion: "win32#10.0.22631",
		NodeVersion:   "23.1.0",
	})

	require.NoError(t, err)
	require.Equal(t, "access-2", tokenInfo.AccessToken)
	require.Equal(t, "refresh-2", tokenInfo.RefreshToken)
	require.Equal(t, "client-1", tokenInfo.ClientID)
	require.Equal(t, "secret-1", tokenInfo.ClientSecret)
	require.Equal(t, "us-west-2", tokenInfo.Region)
}
