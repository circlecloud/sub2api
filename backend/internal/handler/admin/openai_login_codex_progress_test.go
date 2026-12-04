package admin

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

func TestCodexOAuthStreamFlushesActualProgress(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tt := range []struct {
		name, path, clientID, failAt string
		accountType                  string
		stages                       []string
	}{
		{"create", "/create-oauth/stream", openai.ClientID, "", service.AccountTypeOAuth,
			[]string{"exchange_code", "check_account", "check_subscription", "set_privacy", "persist_account"}},
		{"reauthorize", "/accounts/42/reauthorize-oauth/stream", openai.ClientID, "", service.AccountTypeOAuth,
			[]string{"exchange_code", "check_account", "check_subscription", "set_privacy", "delete_cache", "persist_account", "sync_cache"}},
		{"exchange failure", "/create-oauth/stream", openai.ClientID, "exchange_code", service.AccountTypeOAuth,
			[]string{"exchange_code"}},
		{"persistence failure", "/accounts/42/reauthorize-oauth/stream", openai.ClientID, "persist_account", service.AccountTypeOAuth,
			[]string{"exchange_code", "check_account", "set_privacy", "delete_cache", "persist_account"}},
		{"Excel conversion", "/accounts/42/convert-to-oauth/stream", openai.ExcelWebOAuthClientID, "", service.AccountTypeWeb,
			[]string{"exchange_code", "persist_account"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			gate := codexProgressGate{entered: make(chan string, 1), advance: make(chan struct{}), failAt: tt.failAt}
			claims := `{"https://api.openai.com/auth":{"chatgpt_account_id":"fixture-account"}}`
			if tt.failAt == "persist_account" {
				claims = `{"https://api.openai.com/auth":{"chatgpt_account_id":"fixture-account","chatgpt_subscription_active_until":"2028-01-01T00:00:00Z"}}`
			}
			client := &codexProgressExchangeClient{gate: gate, expectedClientID: tt.clientID, accessToken: "e30." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".fixture"}
			oauth := service.NewOpenAIOAuthService(nil, client)
			defer oauth.Stop()
			oauth.SetPrivacyClientFactory(codexProgressPrivacyFactory(gate))
			repo := &codexProgressAccountRepo{gate: gate, openAIWebOAuthHandlerAccountRepo: newOpenAIWebOAuthHandlerAccountRepo(&service.Account{
				ID: 42, Platform: service.PlatformOpenAI, Type: tt.accountType,
				Credentials: map[string]any{"email": "fixture@example.invalid", "password": "fixture-password", "totp_secret": "JBSWY3DPEHPK3PXP"},
			})}
			var cache service.OpenAITokenCache
			if strings.Contains(tt.path, "reauthorize-oauth") {
				cache = &codexProgressTokenCache{gate: gate}
			}
			login := service.NewOpenAILoginToOAuthService(repo, nil, nil, nil, oauth, &openAILoginImageSizeHandlerOAuthClient{}, cache, nil, nil)
			handler := NewOpenAILoginHandler(nil, login, nil)
			router := gin.New()
			router.POST("/create-oauth/stream", handler.CreateOAuthStream)
			router.POST("/accounts/:id/reauthorize-oauth/stream", handler.ReauthorizeOAuthStream)
			router.POST("/accounts/:id/convert-to-oauth/stream", handler.ConvertToOAuthStream)
			payload := `{"login_method":"password_totp"}`
			if tt.path == "/create-oauth/stream" {
				payload = `{"login_method":"password_totp","email":"fixture@example.invalid","password":{"password":"fixture-password"},"totp_secret":"JBSWY3DPEHPK3PXP"}`
			} else if tt.accountType == service.AccountTypeWeb {
				payload = `{"login_method":"password_totp","client_id":"` + tt.clientID + `"}`
			}
			request := httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader(payload)).WithContext(ctx)
			request.Header.Set("Content-Type", "application/json")
			recorder := &codexProgressRecorder{ResponseRecorder: httptest.NewRecorder(), flushed: make(chan string, 32)}
			returned := make(chan struct{})
			go func() {
				defer close(returned)
				defer close(recorder.flushed)
				router.ServeHTTP(recorder, request)
			}()

			var seen []string
			readFrame := func() openAILoginStreamFrame {
				t.Helper()
				for {
					select {
					case chunk, ok := <-recorder.flushed:
						require.True(t, ok, "stream ended before the expected frame")
						if strings.HasPrefix(chunk, ":") {
							continue
						}
						frames := parseOpenAILoginStreamFrames(t, chunk)
						require.Len(t, frames, 1)
						frame := frames[0]
						if metadata, ok := frame.data["metadata"].(map[string]any); ok && metadata["oauth_flow"] == "codex" {
							require.Equal(t, "log", frame.event)
							require.Equal(t, "phase", frame.data["type"])
							require.Equal(t, map[string]any{"oauth_flow": "codex"}, metadata)
							require.Len(t, frame.data, 6)
							seen = append(seen, frame.data["phase"].(string))
						}
						return frame
					case <-ctx.Done():
						t.Fatal("expected a flushed frame before releasing the mock")
					}
				}
			}
			for _, stage := range tt.stages {
				select {
				case entered := <-gate.entered:
					require.Equal(t, stage, entered)
				case <-ctx.Done():
					t.Fatalf("mock stage %s not reached", stage)
				}
				if tt.accountType == service.AccountTypeOAuth || stage == "exchange_code" {
					for frame := readFrame(); frame.data["phase"] != stage; frame = readFrame() {
						require.Equal(t, "log", frame.event)
					}
				}
				gate.advance <- struct{}{}
			}
			var terminal []string
			for frame := readFrame(); ; frame = readFrame() {
				if frame.event != "log" {
					terminal = append(terminal, frame.event)
				}
				if frame.event == "done" {
					require.Equal(t, tt.failAt == "", frame.data["ok"])
					break
				}
			}
			<-returned
			if tt.accountType == service.AccountTypeWeb {
				require.Empty(t, seen)
			} else {
				want := append([]string{}, tt.stages...)
				if tt.failAt != "exchange_code" {
					want = append([]string{"exchange_code", "verify_identity"}, want[1:]...)
				}
				if tt.failAt == "" {
					want = append(want, "success")
				}
				require.Equal(t, want, seen)
			}
			if tt.failAt != "" {
				require.Equal(t, []string{"error", "done"}, terminal)
			} else {
				require.Equal(t, []string{"result", "done"}, terminal)
			}
		})
	}
}

type codexProgressRecorder struct {
	*httptest.ResponseRecorder
	flushed chan string
	offset  int
}

func (r *codexProgressRecorder) Flush() {
	r.ResponseRecorder.Flush()
	r.flushed <- r.Body.String()[r.offset:]
	r.offset = r.Body.Len()
}

type codexProgressGate struct {
	entered chan string
	advance chan struct{}
	failAt  string
}

func (g codexProgressGate) wait(ctx context.Context, stage string) error {
	select {
	case g.entered <- stage:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-g.advance:
		if g.failAt == stage {
			return errors.New("fixture failure")
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type codexProgressExchangeClient struct {
	openAIWebOAuthHandlerClientStub
	gate                          codexProgressGate
	expectedClientID, accessToken string
}

func (c *codexProgressExchangeClient) ExchangeCode(ctx context.Context, _, _, _, _, clientID string) (*openai.TokenResponse, error) {
	if clientID != c.expectedClientID {
		return nil, errors.New("unexpected OAuth client")
	}
	if err := c.gate.wait(ctx, "exchange_code"); err != nil {
		return nil, err
	}
	return &openai.TokenResponse{AccessToken: c.accessToken, ExpiresIn: 3600}, nil
}

type codexProgressAccountRepo struct {
	*openAIWebOAuthHandlerAccountRepo
	gate codexProgressGate
}

func (r *codexProgressAccountRepo) Create(ctx context.Context, account *service.Account) error {
	account.ID = 42
	return r.Update(ctx, account)
}

func (r *codexProgressAccountRepo) Update(ctx context.Context, account *service.Account) error {
	if err := r.gate.wait(ctx, "persist_account"); err != nil {
		return err
	}
	return r.openAIWebOAuthHandlerAccountRepo.Update(ctx, account)
}

func (r *codexProgressAccountRepo) FinalizeOpenAIOAuthReauthorization(ctx context.Context, _, account *service.Account, _ string, _ map[string]any) error {
	return r.Update(ctx, account)
}

type codexProgressTokenCache struct {
	openAIWebOAuthHandlerTokenCacheStub
	gate    codexProgressGate
	cleared bool
}

func (c *codexProgressTokenCache) DeleteAccessToken(ctx context.Context, _ string) error {
	stage := "sync_cache"
	if !c.cleared {
		stage = "delete_cache"
		c.cleared = true
	}
	return c.gate.wait(ctx, stage)
}

func codexProgressPrivacyFactory(gate codexProgressGate) service.PrivacyClientFactory {
	return func(string) (*req.Client, error) {
		client := req.C()
		client.GetTransport().WrapRoundTripFunc(func(http.RoundTripper) req.HttpRoundTripFunc {
			return func(r *http.Request) (*http.Response, error) {
				var stage string
				switch r.URL.Path {
				case "/backend-api/accounts/check/v4-2023-04-27":
					stage = "check_account"
				case "/backend-api/subscriptions":
					stage = "check_subscription"
				case "/backend-api/settings/account_user_setting":
					stage = "set_privacy"
				default:
					return nil, errors.New("unexpected privacy request")
				}
				if err := gate.wait(r.Context(), stage); err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
			}
		})
		return client, nil
	}
}
