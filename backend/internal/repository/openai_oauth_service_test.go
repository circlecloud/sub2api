package repository

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

func TestOpenAIOAuthTokenURLForClientID(t *testing.T) {
	for _, endpoint := range []string{"", openai.TokenURL} {
		svc := &openaiOAuthService{tokenURL: endpoint}
		require.Equal(t, openai.ExcelWebOAuthTokenURL, svc.tokenURLForClientID(openai.ExcelWebOAuthClientID))
		for _, clientID := range []string{openai.ClientID, openai.WebOAuthClientID, openai.ChatGPTWebOAuthClientID} {
			require.Equal(t, openai.TokenURL, svc.tokenURLForClientID(clientID))
		}
	}
	svc := &openaiOAuthService{tokenURL: "http://localhost/token?existing=value&unified=false"}
	require.Equal(t, "http://localhost/token?existing=value&unified=true", svc.tokenURLForClientID(openai.ExcelWebOAuthClientID))
	require.Equal(t, svc.tokenURL, svc.tokenURLForClientID(openai.WebOAuthClientID))
}

func TestOpenAIOAuthExcelExchangeAndRefresh(t *testing.T) {
	for _, refresh := range []bool{false, true} {
		name := "exchange"
		if refresh {
			name = "refresh"
		}
		t.Run(name, func(t *testing.T) {
			type capturedRequest struct {
				method, contentType string
				query, form         url.Values
			}
			requests := make(chan capturedRequest, 1)
			srv := newLocalTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseForm(); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				requests <- capturedRequest{r.Method, r.Header.Get("Content-Type"), r.URL.Query(), r.PostForm}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"access_token":"excel-at","refresh_token":"excel-rt","expires_in":3600}`)
			}))
			defer srv.Close()
			svc := &openaiOAuthService{tokenURL: srv.URL + "/token?existing=value"}
			var response *openai.TokenResponse
			var err error
			if refresh {
				response, err = svc.RefreshTokenWithClientID(context.Background(), "rt", "", openai.ExcelWebOAuthClientID)
			} else {
				response, err = svc.ExchangeCode(context.Background(), "code", "verifier", openai.ExcelWebOAuthRedirectURI, "", openai.ExcelWebOAuthClientID)
			}
			require.NoError(t, err)
			require.Equal(t, "excel-at", response.AccessToken)
			request := <-requests
			require.Equal(t, http.MethodPost, request.method)
			require.Contains(t, request.contentType, "application/x-www-form-urlencoded")
			require.Equal(t, url.Values{"unified": {"true"}, "existing": {"value"}}, request.query)
			if refresh {
				require.Equal(t, url.Values{"grant_type": {"refresh_token"}, "client_id": {openai.ExcelWebOAuthClientID}, "refresh_token": {"rt"}, "scope": {openai.RefreshScopes}}, request.form)
			} else {
				require.Equal(t, url.Values{"grant_type": {"authorization_code"}, "client_id": {openai.ExcelWebOAuthClientID}, "code": {"code"}, "code_verifier": {"verifier"}, "redirect_uri": {openai.ExcelWebOAuthRedirectURI}}, request.form)
			}
		})
	}
}

type OpenAIOAuthServiceSuite struct {
	suite.Suite
	ctx      context.Context
	srv      *httptest.Server
	svc      *openaiOAuthService
	received chan url.Values
}

func (s *OpenAIOAuthServiceSuite) SetupTest() {
	s.ctx = context.Background()
	s.received = make(chan url.Values, 1)
}

func (s *OpenAIOAuthServiceSuite) TearDownTest() {
	if s.srv != nil {
		s.srv.Close()
		s.srv = nil
	}
}

func (s *OpenAIOAuthServiceSuite) setupServer(handler http.HandlerFunc) {
	s.srv = newLocalTestServer(s.T(), handler)
	s.svc = &openaiOAuthService{tokenURL: s.srv.URL}
}

func (s *OpenAIOAuthServiceSuite) TestExchangeCode_DefaultRedirectURI() {
	errCh := make(chan string, 1)
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			errCh <- "method mismatch"
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := r.ParseForm(); err != nil {
			errCh <- "ParseForm failed"
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if got := r.PostForm.Get("grant_type"); got != "authorization_code" {
			errCh <- "grant_type mismatch"
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if got := r.PostForm.Get("client_id"); got != openai.ClientID {
			errCh <- "client_id mismatch"
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if got := r.PostForm.Get("code"); got != "code" {
			errCh <- "code mismatch"
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if got := r.PostForm.Get("redirect_uri"); got != openai.DefaultRedirectURI {
			errCh <- "redirect_uri mismatch"
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if got := r.PostForm.Get("code_verifier"); got != "ver" {
			errCh <- "code_verifier mismatch"
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		wantUA, wantOriginator := service.CodexCanonicalAuthIdentity()
		if got := r.Header.Get("User-Agent"); got != wantUA {
			errCh <- "user-agent mismatch"
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if got := r.Header.Get("originator"); got != wantOriginator {
			errCh <- "originator mismatch"
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"at","refresh_token":"rt","token_type":"bearer","expires_in":3600}`)
	}))

	resp, err := s.svc.ExchangeCode(s.ctx, "code", "ver", "", "", "")
	require.NoError(s.T(), err, "ExchangeCode")
	select {
	case msg := <-errCh:
		require.Fail(s.T(), msg)
	default:
	}
	require.Equal(s.T(), "at", resp.AccessToken)
	require.Equal(s.T(), "rt", resp.RefreshToken)
}

func (s *OpenAIOAuthServiceSuite) TestRefreshToken_FormFields() {
	errCh := make(chan string, 1)
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			errCh <- "ParseForm failed"
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if got := r.PostForm.Get("grant_type"); got != "refresh_token" {
			errCh <- "grant_type mismatch"
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if got := r.PostForm.Get("refresh_token"); got != "rt" {
			errCh <- "refresh_token mismatch"
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if got := r.PostForm.Get("client_id"); got != openai.ClientID {
			errCh <- "client_id mismatch"
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if got := r.PostForm.Get("scope"); got != openai.RefreshScopes {
			errCh <- "scope mismatch"
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		wantUA, wantOriginator := service.CodexCanonicalAuthIdentity()
		if got := r.Header.Get("User-Agent"); got != wantUA {
			errCh <- "user-agent mismatch"
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if got := r.Header.Get("originator"); got != wantOriginator {
			errCh <- "originator mismatch"
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"at2","refresh_token":"rt2","token_type":"bearer","expires_in":3600}`)
	}))

	resp, err := s.svc.RefreshToken(s.ctx, "rt", "")
	require.NoError(s.T(), err, "RefreshToken")
	select {
	case msg := <-errCh:
		require.Fail(s.T(), msg)
	default:
	}
	require.Equal(s.T(), "at2", resp.AccessToken)
	require.Equal(s.T(), "rt2", resp.RefreshToken)
}

// TestRefreshToken_DefaultsToOpenAIClientID 验证未指定 client_id 时默认使用 OpenAI ClientID，
// 且只发送一次请求（不再盲猜多个 client_id）。
func (s *OpenAIOAuthServiceSuite) TestRefreshToken_DefaultsToOpenAIClientID() {
	var seenClientIDs []string
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		clientID := r.PostForm.Get("client_id")
		seenClientIDs = append(seenClientIDs, clientID)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"at","refresh_token":"rt","token_type":"bearer","expires_in":3600}`)
	}))

	resp, err := s.svc.RefreshToken(s.ctx, "rt", "")
	require.NoError(s.T(), err, "RefreshToken")
	require.Equal(s.T(), "at", resp.AccessToken)
	// 只发送了一次请求，使用默认的 OpenAI ClientID
	require.Equal(s.T(), []string{openai.ClientID}, seenClientIDs)
}

func (s *OpenAIOAuthServiceSuite) TestRefreshToken_UseProvidedClientID() {
	const customClientID = "custom-client-id"
	var seenClientIDs []string
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		clientID := r.PostForm.Get("client_id")
		seenClientIDs = append(seenClientIDs, clientID)
		if clientID != customClientID {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"at-custom","refresh_token":"rt-custom","token_type":"bearer","expires_in":3600}`)
	}))

	resp, err := s.svc.RefreshTokenWithClientID(s.ctx, "rt", "", customClientID)
	require.NoError(s.T(), err, "RefreshTokenWithClientID")
	require.Equal(s.T(), "at-custom", resp.AccessToken)
	require.Equal(s.T(), "rt-custom", resp.RefreshToken)
	require.Equal(s.T(), []string{customClientID}, seenClientIDs)
}

func (s *OpenAIOAuthServiceSuite) TestNonSuccessStatus_IncludesBody() {
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "bad")
	}))

	_, err := s.svc.ExchangeCode(s.ctx, "code", "ver", openai.DefaultRedirectURI, "", "")
	require.Error(s.T(), err)
	require.ErrorContains(s.T(), err, "status 400")
	require.ErrorContains(s.T(), err, "bad")
}

func (s *OpenAIOAuthServiceSuite) TestRequestError_ClosedServer() {
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	s.srv.Close()

	_, err := s.svc.ExchangeCode(s.ctx, "code", "ver", openai.DefaultRedirectURI, "", "")
	require.Error(s.T(), err)
	require.ErrorContains(s.T(), err, "request failed")
}

func (s *OpenAIOAuthServiceSuite) TestExchangeCode_RequestErrorWithoutProxyReturnsProxyHint() {
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	s.srv.Close()

	_, err := s.svc.ExchangeCode(s.ctx, "code", "ver", openai.DefaultRedirectURI, "", "")

	require.Error(s.T(), err)
	require.Equal(s.T(), "OPENAI_OAUTH_PROXY_REQUIRED", infraerrors.Reason(err))
	require.Contains(s.T(), infraerrors.Message(err), "no proxy is configured")
}

func (s *OpenAIOAuthServiceSuite) TestContextCancel() {
	started := make(chan struct{})
	block := make(chan struct{})
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-block
	}))

	ctx, cancel := context.WithCancel(s.ctx)

	done := make(chan error, 1)
	go func() {
		_, err := s.svc.ExchangeCode(ctx, "code", "ver", openai.DefaultRedirectURI, "", "")
		done <- err
	}()

	<-started
	cancel()
	close(block)

	err := <-done
	require.Error(s.T(), err)
}

func (s *OpenAIOAuthServiceSuite) TestExchangeCode_UsesProvidedRedirectURI() {
	want := "http://localhost:9999/cb"
	errCh := make(chan string, 1)
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if got := r.PostForm.Get("redirect_uri"); got != want {
			errCh <- "redirect_uri mismatch"
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"at","token_type":"bearer","expires_in":1}`)
	}))

	_, err := s.svc.ExchangeCode(s.ctx, "code", "ver", want, "", "")
	require.NoError(s.T(), err, "ExchangeCode")
	select {
	case msg := <-errCh:
		require.Fail(s.T(), msg)
	default:
	}
}

func (s *OpenAIOAuthServiceSuite) TestExchangeCode_UseProvidedClientID() {
	wantClientID := "custom-exchange-client-id"
	errCh := make(chan string, 1)
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if got := r.PostForm.Get("client_id"); got != wantClientID {
			errCh <- "client_id mismatch"
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"at","token_type":"bearer","expires_in":1}`)
	}))

	_, err := s.svc.ExchangeCode(s.ctx, "code", "ver", openai.DefaultRedirectURI, "", wantClientID)
	require.NoError(s.T(), err, "ExchangeCode")
	select {
	case msg := <-errCh:
		require.Fail(s.T(), msg)
	default:
	}
}

func (s *OpenAIOAuthServiceSuite) TestTokenURL_CanBeOverriddenWithQuery() {
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		s.received <- r.PostForm
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"at","token_type":"bearer","expires_in":1}`)
	}))
	s.svc.tokenURL = s.srv.URL + "?x=1"

	_, err := s.svc.ExchangeCode(s.ctx, "code", "ver", openai.DefaultRedirectURI, "", "")
	require.NoError(s.T(), err, "ExchangeCode")
	select {
	case <-s.received:
	default:
		require.Fail(s.T(), "expected server to receive request")
	}
}

func (s *OpenAIOAuthServiceSuite) TestExchangeCode_SuccessButInvalidJSON() {
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "not-valid-json")
	}))

	_, err := s.svc.ExchangeCode(s.ctx, "code", "ver", openai.DefaultRedirectURI, "", "")
	require.Error(s.T(), err, "expected error for invalid JSON response")
}

func (s *OpenAIOAuthServiceSuite) TestRefreshToken_NonSuccessStatus() {
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, "unauthorized")
	}))

	_, err := s.svc.RefreshToken(s.ctx, "rt", "")
	require.Error(s.T(), err, "expected error for non-2xx status")
	require.ErrorContains(s.T(), err, "status 401")
}

func TestNewOpenAIOAuthClient_DefaultTokenURL(t *testing.T) {
	client := NewOpenAIOAuthClient()
	svc, ok := client.(*openaiOAuthService)
	require.True(t, ok)
	require.Equal(t, openai.TokenURL, svc.tokenURL)
}

func TestOpenAIOAuthServiceSuite(t *testing.T) {
	suite.Run(t, new(OpenAIOAuthServiceSuite))
}

func TestOpenAIOAuthThroughShadowsocks(t *testing.T) {
	for _, operation := range []string{"exchange", "refresh"} {
		for _, scenario := range []struct {
			name   string
			status int
			body   string
		}{
			{name: "success", status: http.StatusOK, body: `{"access_token":"fixture-at","refresh_token":"fixture-rt","token_type":"bearer","expires_in":3600}`},
			{name: "upstream_error", status: http.StatusBadRequest, body: `{"error":"fixture_invalid_grant"}`},
			{name: "invalid_json", status: http.StatusOK, body: `{"access_token":`},
		} {
			t.Run(operation+"/"+scenario.name, func(t *testing.T) {
				type capturedRequest struct {
					method string
					header http.Header
					form   url.Values
				}
				requests := make(chan capturedRequest, 1)
				upstream := newLocalTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if err := r.ParseForm(); err != nil {
						http.Error(w, "invalid fixture form", http.StatusBadRequest)
						return
					}
					requests <- capturedRequest{method: r.Method, header: r.Header.Clone(), form: r.PostForm}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(scenario.status)
					_, _ = io.WriteString(w, scenario.body)
				}))
				defer upstream.Close()
				proxy := newTestShadowsocksProxy(t, upstream.Listener.Addr().String())
				client, err := createOpenAIReqClient(proxy.URL)
				require.NoError(t, err)
				t.Cleanup(client.CloseIdleConnections)
				require.Equal(t, 120*time.Second, client.GetClient().Timeout)
				svc := &openaiOAuthService{tokenURL: upstream.URL + "/oauth/token"}
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				var response *openai.TokenResponse
				if operation == "exchange" {
					response, err = svc.ExchangeCode(ctx, "fixture-code", "fixture-verifier", "", proxy.URL, "")
				} else {
					response, err = svc.RefreshToken(ctx, "fixture-refresh", proxy.URL)
				}
				switch scenario.name {
				case "success":
					require.NoError(t, err)
					require.Equal(t, "fixture-at", response.AccessToken)
					require.Equal(t, "fixture-rt", response.RefreshToken)
					require.Equal(t, int64(3600), response.ExpiresIn)
				case "upstream_error":
					require.Nil(t, response)
					reason := "OPENAI_OAUTH_TOKEN_EXCHANGE_FAILED"
					if operation == "refresh" {
						reason = "OPENAI_OAUTH_TOKEN_REFRESH_FAILED"
					}
					require.Equal(t, reason, infraerrors.Reason(err))
					require.ErrorContains(t, err, "status 400")
					require.ErrorContains(t, err, "fixture_invalid_grant")
				case "invalid_json":
					require.Nil(t, response)
					require.Equal(t, "OPENAI_OAUTH_REQUEST_FAILED", infraerrors.Reason(err))
				}
				requireTestShadowsocksTarget(t, proxy, upstream.Listener.Addr().String())
				select {
				case request := <-requests:
					require.Equal(t, http.MethodPost, request.method)
					require.Empty(t, request.header.Get("Proxy-Authorization"))
					require.Contains(t, request.header.Get("Content-Type"), "application/x-www-form-urlencoded")
					wantUA, wantOriginator := service.CodexCanonicalAuthIdentity()
					require.Equal(t, wantUA, request.header.Get("User-Agent"))
					require.Equal(t, wantOriginator, request.header.Get("originator"))
					if operation == "exchange" {
						require.Equal(t, url.Values{"grant_type": {"authorization_code"}, "client_id": {openai.ClientID}, "code": {"fixture-code"}, "code_verifier": {"fixture-verifier"}, "redirect_uri": {openai.DefaultRedirectURI}}, request.form)
					} else {
						require.Equal(t, url.Values{"grant_type": {"refresh_token"}, "client_id": {openai.ClientID}, "refresh_token": {"fixture-refresh"}, "scope": {openai.RefreshScopes}}, request.form)
					}
				case <-ctx.Done():
					t.Fatal("local token endpoint did not receive the SS request")
				}
			})
		}
	}
}

func TestOpenAIOAuthInvalidShadowsocksFailsBeforeRequest(t *testing.T) {
	for _, operation := range []string{"exchange", "refresh"} {
		t.Run(operation, func(t *testing.T) {
			requests := make(chan struct{}, 1)
			upstream := newLocalTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests <- struct{}{}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer upstream.Close()
			svc := &openaiOAuthService{tokenURL: upstream.URL}
			const invalidProxy = "ss://unsupported-cipher:public-fixture@127.0.0.1:1"
			var response *openai.TokenResponse
			var err error
			if operation == "exchange" {
				response, err = svc.ExchangeCode(context.Background(), "fixture-code", "fixture-verifier", "", invalidProxy, "")
			} else {
				response, err = svc.RefreshToken(context.Background(), "fixture-refresh", invalidProxy)
			}
			require.Nil(t, response)
			require.Equal(t, "OPENAI_OAUTH_CLIENT_INIT_FAILED", infraerrors.Reason(err))
			_, cached := sharedReqClients.Load(buildReqClientKey(reqClientOptions{ProxyURL: invalidProxy, Timeout: 120 * time.Second}))
			require.False(t, cached)
			select {
			case <-requests:
				t.Fatal("invalid SS configuration reached the upstream without a proxy")
			default:
			}
		})
	}
}
