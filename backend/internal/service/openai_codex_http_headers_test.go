package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type codexHeaderBlockedBody struct {
	started   chan struct{}
	release   chan struct{}
	startOnce sync.Once
	closeOnce sync.Once
}

func (b *codexHeaderBlockedBody) Read([]byte) (int, error) {
	b.startOnce.Do(func() { close(b.started) })
	<-b.release
	return 0, io.ErrUnexpectedEOF
}

func (b *codexHeaderBlockedBody) Close() error {
	b.closeOnce.Do(func() { close(b.release) })
	return nil
}

func TestCodexHTTPHeadersObserveBeforeBody(t *testing.T) {
	for _, transport := range []string{"responses", "compatibility", "image-responses"} {
		for _, tc := range []struct {
			name         string
			status       int
			accountType  string
			allowCredits bool
			blocked      bool
		}{
			{"oauth", http.StatusOK, AccountTypeOAuth, false, true},
			{"other-success", http.StatusCreated, AccountTypeOAuth, false, true},
			{"api-key", http.StatusOK, AccountTypeAPIKey, false, false},
			{"redirect", http.StatusTemporaryRedirect, AccountTypeOAuth, false, false},
			{"error", http.StatusTooManyRequests, AccountTypeOAuth, false, false},
			{"allow-credits", http.StatusOK, AccountTypeOAuth, true, false},
		} {
			t.Run(transport+"/"+tc.name, func(t *testing.T) {
				account := &Account{ID: 90101, Platform: PlatformOpenAI, Type: tc.accountType,
					Credentials: map[string]any{"access_token": t.Name()},
					Extra:       map[string]any{OpenAIAllowCreditsExtraKey: tc.allowCredits},
				}
				if tc.allowCredits {
					account.Extra[openaiQuotaCreditsKey] = openAICreditsSnapshot{Credits: codexCreditsTestBalance("2.5"), FetchedAt: time.Now().Unix()}
					bindOpenAICodexCreditsSnapshot(account, account.Extra)
				}
				selected := *account
				repo := newCodexQuotaStateRepo(account)
				body := &codexHeaderBlockedBody{started: make(chan struct{}), release: make(chan struct{})}
				t.Cleanup(func() { _ = body.Close() })
				upstream := &httpUpstreamRecorder{resp: &http.Response{
					StatusCode: tc.status,
					Header:     http.Header{"Content-Type": {"text/event-stream"}, "X-Codex-Primary-Used-Percent": {"100"}, "X-Codex-Primary-Reset-After-Seconds": {"300"}},
					Body:       body,
				}}
				svc := &OpenAIGatewayService{httpUpstream: upstream, accountRepo: repo}
				req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://upstream.invalid/backend-api/codex/responses", strings.NewReader(`{"model":"gpt-5"}`))
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer "+account.GetCredential("access_token"))
				require.False(t, codexQuotaTestLimited(t, repo, selected.ID))
				var resp *http.Response
				switch transport {
				case "responses":
					resp, err = svc.doOpenAIUpstream(req, "", account)
				case "compatibility":
					resp, err = svc.doOpenAIHTTPUpstream(req, "", account)
				case "image-responses":
					resp, err = svc.doOpenAIImageResponsesUpstream(req, "", account)
				}
				require.NoError(t, err)
				require.Equal(t, tc.blocked, codexQuotaTestLimited(t, repo, selected.ID), "headers must affect subsequent admission before any body read")
				require.Nil(t, selected.RateLimitResetAt, "transport observation does not mutate shared scheduler pointers")
				select {
				case <-body.started:
					t.Fatal("transport consumed the response body")
				default:
				}
				done := make(chan error, 1)
				go func() { _, readErr := io.ReadAll(resp.Body); done <- readErr }()
				select {
				case <-body.started:
				case <-time.After(5 * time.Second):
					t.Fatal("response reader did not start")
				}
				require.Equal(t, tc.blocked, codexQuotaTestLimited(t, repo, selected.ID), "a blocked body must not delay quota protection")
				require.NoError(t, body.Close())
				select {
				case readErr := <-done:
					require.ErrorIs(t, readErr, io.ErrUnexpectedEOF)
				case <-time.After(5 * time.Second):
					t.Fatal("response reader did not finish")
				}
				require.Equal(t, tc.blocked, codexQuotaTestLimited(t, repo, selected.ID), "body failure must retain header evidence")
				require.NoError(t, resp.Body.Close())
				require.Equal(t, account.GetOpenAIAccessToken(), selected.GetOpenAIAccessToken())
			})
		}
	}
}

func TestCodexHTTPStreamingQuotaUsesResponseHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, protocol := range []string{"chat", "responses", "passthrough", "images", "http-bridge"} {
		for _, usedPercent := range []string{"0", "100"} {
			t.Run(protocol+"/header="+usedPercent, func(t *testing.T) {
				account := codexAdmissionTestAccount(t, 98424)
				account.Concurrency = 1
				quotaFrame := fmt.Sprintf("data: {\"type\":\"codex.rate_limits\",\"rate_limits\":{\"primary\":{\"used_percent\":100,\"reset_at\":%d}}}\n\n", time.Now().Add(5*time.Minute).Unix())
				sse := quotaFrame + "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n" +
					"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_headers\",\"model\":\"gpt-5.4\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":13,\"output_tokens\":7}}}\n\n"
				if protocol == "images" {
					sse = quotaFrame + "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"b2s=\",\"usage\":{\"input_tokens\":13,\"output_tokens\":7}}\n\n"
				}
				upstream := &httpUpstreamRecorder{resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}, "X-Codex-Primary-Used-Percent": {usedPercent}, "X-Codex-Primary-Reset-After-Seconds": {"300"}},
					Body:       io.NopCloser(strings.NewReader(sse)),
				}}
				repo := newCodexQuotaStateRepo(account)
				svc := &OpenAIGatewayService{httpUpstream: upstream, accountRepo: repo, cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				var usage OpenAIUsage
				if protocol == "http-bridge" {
					payload := []byte(`{"type":"response.create","model":"gpt-5.4","stream":true,"input":"hello"}`)
					result, err := svc.proxyOpenAIWSHTTPBridgeTurn(context.Background(), c, account, account.GetOpenAIAccessToken(), payload, len(payload), "gpt-5.4", false, "", "", "", "", 1, nil, func(message []byte) error {
						_, writeErr := recorder.Write(message)
						return writeErr
					})
					require.NoError(t, err)
					require.NotNil(t, result)
					usage = result.Usage
				} else {
					request := httptest.NewRequest(http.MethodPost, "https://upstream.invalid/backend-api/codex/responses", strings.NewReader(`{"model":"gpt-5.4","stream":true}`))
					request.Header.Set("Authorization", "Bearer "+account.GetOpenAIAccessToken())
					response, err := svc.doOpenAIUpstream(request, "", account)
					require.NoError(t, err)
					defer response.Body.Close()
					switch protocol {
					case "chat":
						result, streamErr := svc.handleChatStreamingResponse(context.Background(), response, c, account, "gpt-5.4", "gpt-5.4", "gpt-5.4", time.Now(), 1, false)
						require.NoError(t, streamErr)
						usage = result.Usage
					case "responses":
						result, streamErr := svc.handleStreamingResponse(context.Background(), response, c, account, time.Now(), "gpt-5.4", "gpt-5.4")
						require.NoError(t, streamErr)
						usage = *result.usage
					case "passthrough":
						result, streamErr := svc.handleStreamingResponsePassthrough(context.Background(), response, c, account, time.Now(), "gpt-5.4", "gpt-5.4")
						require.NoError(t, streamErr)
						usage = *result.usage
					case "images":
						var streamErr error
						usage, _, _, _, streamErr = svc.handleOpenAIImagesStreamingResponse(response, c, time.Now(), nil, account)
						require.NoError(t, streamErr)
					}
				}
				if protocol == "images" {
					require.Contains(t, recorder.Body.String(), `"b64_json":"b2s="`)
				} else {
					require.Contains(t, recorder.Body.String(), "ok")
				}
				require.Equal(t, 13, usage.InputTokens)
				require.Equal(t, 7, usage.OutputTokens)
				require.Equal(t, usedPercent == "100", codexQuotaTestLimited(t, repo, account.ID), "HTTP quota is determined by response headers while the current SSE stream completes")
			})
		}
	}
}

func TestCodexHTTPQuotaUsesSentCredentials(t *testing.T) {
	for _, tc := range []struct {
		name              string
		selectedWorkspace string
		sentWorkspace     string
	}{
		{"refreshed-token", "", ""},
		{"changed-workspace", "old-workspace", "new-workspace"},
		{"omitted-workspace", "old-workspace", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected := &Account{ID: 90102, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
				Credentials: map[string]any{"access_token": t.Name() + "-old", "chatgpt_account_id": tc.selectedWorkspace},
			}
			actual := &Account{ID: selected.ID, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
				Credentials: map[string]any{"access_token": t.Name() + "-sent", "chatgpt_account_id": tc.sentWorkspace},
			}
			repo := newCodexQuotaStateRepo(actual)
			req, err := http.NewRequest(http.MethodPost, "https://upstream.invalid/backend-api/codex/responses", strings.NewReader(`{"model":"gpt-5"}`))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer "+actual.GetOpenAIAccessToken())
			if tc.sentWorkspace != "" {
				req.Header.Set("ChatGPT-Account-ID", tc.sentWorkspace)
			}
			upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusOK,
				Header: http.Header{"X-Codex-Primary-Used-Percent": {"100"}, "X-Codex-Primary-Reset-After-Seconds": {"300"}},
				Body:   io.NopCloser(strings.NewReader("")),
			}}
			svc := &OpenAIGatewayService{httpUpstream: upstream, accountRepo: repo}
			resp, err := svc.doOpenAIHTTPUpstream(req, "", selected)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.True(t, codexQuotaTestLimited(t, repo, actual.ID), "quota belongs to the credentials sent after refresh")
			require.Nil(t, selected.RateLimitResetAt, "shared scheduler pointer remains unchanged")
			require.Equal(t, t.Name()+"-old", selected.GetOpenAIAccessToken(), "shared scheduler snapshots stay immutable")
			require.Equal(t, tc.selectedWorkspace, selected.GetChatGPTAccountID())
			require.Equal(t, openAICodexCreditsScope(actual), openAICodexCreditsScope(codexQuotaAccountForResponse(selected, resp)), "response metadata retains the sent identity")
		})
	}
}
