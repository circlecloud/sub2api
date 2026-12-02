//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	reqv3 "github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

func TestIsOpenAIImageRateLimitError(t *testing.T) {
	imageBody := []byte(`{"error":{"message":"Rate limit reached for gpt-image-2-codex (for limit gpt-image) in organization org on input-images per min: Limit 4000, Used 4000. Please try again in 467ms."}}`)
	textBody := []byte(`{"error":{"message":"Rate limit reached for gpt-5.4 in organization org on tokens per min: Limit 30000, Used 30000. Please try again in 1s."}}`)

	require.True(t, isOpenAIImageRateLimitError(http.StatusTooManyRequests, imageBody))
	require.False(t, isOpenAIImageRateLimitError(http.StatusTooManyRequests, textBody))
	require.False(t, isOpenAIImageRateLimitError(http.StatusBadRequest, imageBody))
}

func TestRateLimitService_HandleOpenAIImageRateLimit_ParsesTryAgainCooldown(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	svc := &RateLimitService{accountRepo: repo}
	account := &Account{ID: 201, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	body := []byte(`{"error":{"type":"rate_limit_exceeded","message":"Rate limit reached for gpt-image-2-codex (for limit gpt-image) on input-images per min. Please try again in 2s."}}`)

	before := time.Now()
	handled := svc.HandleOpenAIImageRateLimit(context.Background(), account, http.StatusTooManyRequests, http.Header{}, body)

	require.True(t, handled)
	require.Len(t, repo.modelRateLimitCalls, 1)
	call := repo.modelRateLimitCalls[0]
	require.Equal(t, account.ID, call.accountID)
	require.Equal(t, openAIImageGenerationRateLimitKey, call.scope)
	require.Equal(t, openAIImageRateLimitReason, call.reason)
	require.WithinDuration(t, before.Add(2*time.Second), call.resetAt, time.Second)
}

func TestRateLimitService_HandleOpenAIImageRateLimit_DefaultsToOneMinute(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	svc := &RateLimitService{accountRepo: repo}
	account := &Account{ID: 202, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	body := []byte(`{"error":{"type":"rate_limit_exceeded","message":"Rate limit reached for gpt-image-2-codex (for limit gpt-image) on input-images per min."}}`)

	before := time.Now()
	handled := svc.HandleOpenAIImageRateLimit(context.Background(), account, http.StatusTooManyRequests, http.Header{}, body)

	require.True(t, handled)
	require.Len(t, repo.modelRateLimitCalls, 1)
	call := repo.modelRateLimitCalls[0]
	require.Equal(t, openAIImageGenerationRateLimitKey, call.scope)
	require.Equal(t, openAIImageRateLimitReason, call.reason)
	require.WithinDuration(t, before.Add(time.Minute), call.resetAt, time.Second)
}

type openAIImageCooldownContextRepo struct {
	modelNotFoundAccountRepoStub
	modelRateLimitContextErr error
}

func (r *openAIImageCooldownContextRepo) SetModelRateLimit(ctx context.Context, id int64, scope string, resetAt time.Time, reason ...string) error {
	r.modelRateLimitContextErr = ctx.Err()
	return r.modelNotFoundAccountRepoStub.SetModelRateLimit(ctx, id, scope, resetAt, reason...)
}

func newOpenAIImageCooldownProxyAccount(id int64) *Account {
	return &Account{
		ID:       id,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Proxy: &Proxy{
			Protocol:              ProxyProtocolPool,
			PoolSwitchOnStatus:    true,
			PoolSwitchStatusCodes: []int{http.StatusTooManyRequests},
		},
	}
}

func openAIImageCooldownTestBody() []byte {
	return []byte(`{"error":{"type":"rate_limit_exceeded","message":"Rate limit reached for gpt-image-2-codex (for limit gpt-image) on input-images per min. Please try again in 1s."}}`)
}

func openAIImageCooldownTestSSEPayload() []byte {
	return []byte(`{"type":"response.failed","error":{"type":"rate_limit_exceeded","message":"Rate limit reached for gpt-image-2-codex (for limit gpt-image) on input-images per min. Please try again in 1s."}}`)
}

func openAIImageCooldownTestSSEBody() []byte {
	body := append([]byte("event: response.failed\ndata: "), openAIImageCooldownTestSSEPayload()...)
	return append(body, '\n', '\n')
}

func openAIImageCooldownPartialResponsesSSEBody() []byte {
	return []byte("event: response.output_text.delta\n" +
		`data: {"type":"response.output_text.delta","delta":"partial output"}` + "\n\n" +
		"event: response.failed\n" +
		"data: " + string(openAIImageCooldownTestSSEPayload()) + "\n\n")
}

func openAIImagesOAuthPartialRateLimitSSEBody() []byte {
	return []byte("event: response.created\n" +
		`data: {"type":"response.created","response":{"id":"resp_image_partial","status":"in_progress","model":"gpt-image-2","output":[]}}` + "\n\n" +
		"event: response.image_generation_call.partial_image\n" +
		`data: {"type":"response.image_generation_call.partial_image","item_id":"ig_partial","output_index":0,"partial_image_index":0,"partial_image_b64":"cGFydGlhbA==","output_format":"png"}` + "\n\n" +
		"event: response.failed\n" +
		`data: {"type":"response.failed","response":{"id":"resp_image_partial","status":"failed","error":{"type":"rate_limit_exceeded","code":"rate_limit_exceeded","message":"Rate limit reached for gpt-image-2-codex (for limit gpt-image) on input-images per min. Please try again in 1s.","status":429}}}` + "\n\n")
}

type openAIImagePendingHeaderReadCloser struct {
	reader  *bytes.Reader
	started chan struct{}
	release <-chan struct{}
	once    sync.Once
}

func (r *openAIImagePendingHeaderReadCloser) Read(data []byte) (int, error) {
	r.once.Do(func() { close(r.started) })
	<-r.release
	return r.reader.Read(data)
}

func (r *openAIImagePendingHeaderReadCloser) Close() error { return nil }

func TestOpenAIGatewayService_ImageOAuth429RetryPolicy(t *testing.T) {
	for _, accountType := range []string{AccountTypeOAuth, AccountTypeSetupToken} {
		for _, scenario := range []string{"transient", "retry_after", "capped", "quota", "disabled", "expired"} {
			t.Run(accountType+"/"+scenario, func(t *testing.T) {
				repo := &modelNotFoundAccountRepoStub{}
				svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
				account := &Account{ID: 203, Platform: PlatformOpenAI, Type: accountType}
				headers := http.Header{}
				body := openAIImageCooldownTestBody()
				delay := openAIOAuth429RetryDelay
				switch scenario {
				case "retry_after":
					headers.Set("Retry-After", "2")
					delay = 2 * time.Second
				case "capped":
					headers.Set("Retry-After", "120")
					delay = openAIOAuth429MaxRetryDelay
				case "quota":
					headers.Set("X-Codex-Primary-Used-Percent", "100")
				case "disabled":
					body = []byte(`{"error":{"code":"account_deactivated","message":"Account disabled"}}`)
				case "expired":
					svc.openaiOAuth429RetryStartedAt.Store(account.ID, time.Now().Add(-openAIOAuth429RetryWindow))
				}
				before := time.Now()
				failoverErr := svc.newOpenAIImagesUpstreamFailoverError(context.Background(), account, http.StatusTooManyRequests, headers, body, "gpt-image-2", true)
				if scenario == "quota" || scenario == "disabled" || scenario == "expired" {
					require.False(t, failoverErr.RetryableOnSameAccount)
					require.True(t, failoverErr.SameAccountRetryDeadline.IsZero())
					require.False(t, failoverErr.HasPendingOpenAIImageCooldown())
					return
				}
				require.True(t, failoverErr.RetryableOnSameAccount)
				require.WithinDuration(t, before.Add(openAIOAuth429RetryWindow), failoverErr.SameAccountRetryDeadline, time.Second)
				require.InDelta(t, delay, failoverErr.SameAccountRetryDelay, float64(20*time.Millisecond))
				require.True(t, failoverErr.HasPendingOpenAIImageCooldown())
				require.Empty(t, repo.modelRateLimitCalls)
				next := svc.newOpenAIImagesUpstreamFailoverError(context.Background(), account, http.StatusTooManyRequests, headers, body, "gpt-image-2", true)
				require.Equal(t, failoverErr.SameAccountRetryDeadline, next.SameAccountRetryDeadline)
				failoverErr.DiscardPendingOpenAIImageCooldown()
				require.Empty(t, repo.modelRateLimitCalls)
				next.FinalizePendingOpenAIImageCooldown(context.Background())
				next.FinalizePendingOpenAIImageCooldown(context.Background())
				require.Len(t, repo.modelRateLimitCalls, 1)
				require.Equal(t, openAIImageGenerationRateLimitKey, repo.modelRateLimitCalls[0].scope)
			})
		}
	}
}

func TestOpenAIGatewayService_DirectImageRateLimitWritesAfterRetryWindow(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	account := &Account{ID: 203, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	svc.openaiOAuth429RetryStartedAt.Store(account.ID, time.Now().Add(-openAIOAuth429RetryWindow))
	body := openAIImageCooldownTestBody()

	failoverErr := svc.newOpenAIImagesUpstreamFailoverError(
		context.Background(),
		account,
		http.StatusTooManyRequests,
		http.Header{},
		body,
		"gpt-image-2",
		false,
	)

	require.NotNil(t, failoverErr)
	require.False(t, failoverErr.HasPendingOpenAIImageCooldown())
	require.Len(t, repo.modelRateLimitCalls, 1)
	require.Equal(t, openAIImageGenerationRateLimitKey, repo.modelRateLimitCalls[0].scope)
	_, wholeAccountBlocked := svc.openaiAccountRuntimeBlockUntil.Load(account.ID)
	require.False(t, wholeAccountBlocked)
}

func TestOpenAIGatewayService_ProxyPoolImageRateLimitWithoutSwitchWritesImmediately(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	account := newOpenAIImageCooldownProxyAccount(213)
	account.Proxy.PoolSwitchStatusCodes = []int{http.StatusServiceUnavailable}
	svc.openaiOAuth429RetryStartedAt.Store(account.ID, time.Now().Add(-openAIOAuth429RetryWindow))
	body := openAIImageCooldownTestBody()
	require.False(t, ShouldRetryProxyPoolSwitchFailover(account, http.StatusTooManyRequests))

	failoverErr := svc.newOpenAIImagesUpstreamFailoverError(
		context.Background(),
		account,
		http.StatusTooManyRequests,
		http.Header{},
		body,
		"gpt-image-2",
		false,
	)

	require.False(t, failoverErr.HasPendingOpenAIImageCooldown())
	require.Len(t, repo.modelRateLimitCalls, 1)
	require.Equal(t, openAIImageGenerationRateLimitKey, repo.modelRateLimitCalls[0].scope)
}

func TestOpenAIGatewayService_ProxyPoolImageRateLimitDefersCooldown(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	account := newOpenAIImageCooldownProxyAccount(204)
	body := openAIImageCooldownTestBody()
	require.True(t, ShouldRetryProxyPoolSwitchFailover(account, http.StatusTooManyRequests))

	failoverErr := svc.newOpenAIImagesUpstreamFailoverError(
		context.Background(),
		account,
		http.StatusTooManyRequests,
		http.Header{},
		body,
		"gpt-image-2",
		true,
	)

	require.True(t, failoverErr.HasPendingOpenAIImageCooldown())
	require.Empty(t, repo.modelRateLimitCalls)
	_, wholeAccountBlocked := svc.openaiAccountRuntimeBlockUntil.Load(account.ID)
	require.False(t, wholeAccountBlocked)
}

func TestOpenAIGatewayService_GenericProxy429HasNoImagePending(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	account := newOpenAIImageCooldownProxyAccount(205)
	body := []byte(`{"error":{"type":"rate_limit_exceeded","message":"Rate limit reached for gpt-5.4 tokens per min. Please try again in 1s."}}`)

	outcome := svc.handleOpenAIImageAccountUpstreamError(context.Background(), account, http.StatusTooManyRequests, http.Header{}, body, "gpt-5.4")
	failoverErr := (&UpstreamFailoverError{StatusCode: http.StatusTooManyRequests, ResponseBody: body}).withOpenAIAccountUpstreamErrorOutcome(outcome)

	require.False(t, failoverErr.HasPendingOpenAIImageCooldown())
	require.Empty(t, repo.modelRateLimitCalls)
	_, wholeAccountBlocked := svc.openaiAccountRuntimeBlockUntil.Load(account.ID)
	require.False(t, wholeAccountBlocked)
}

func TestOpenAIGatewayService_StreamFailoverUsesAttemptImageIntent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &modelNotFoundAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	account := newOpenAIImageCooldownProxyAccount(211)
	body := openAIImageCooldownTestBody()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)

	SetOpenAIImageIntentHint(c, false)
	imageErr := svc.newOpenAIStreamFailoverError(c, account, false, "req-image", body, "image rate limited", true)
	require.True(t, imageErr.HasPendingOpenAIImageCooldown())
	require.Equal(t, body, imageErr.ResponseBody)

	unknownRec := httptest.NewRecorder()
	unknownCtx, _ := gin.CreateTestContext(unknownRec)
	unknownCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	SetOpenAIClientTransport(unknownCtx, OpenAIClientTransportHTTP)
	unknownErr := svc.newOpenAIStreamFailoverError(unknownCtx, account, false, "req-unknown", body, "image rate limited")
	require.True(t, unknownErr.HasPendingOpenAIImageCooldown())
	require.Equal(t, body, unknownErr.ResponseBody)

	SetOpenAIImageIntentHint(c, true)
	textErr := svc.newOpenAIStreamFailoverError(c, account, false, "req-text", body, "image rate limited", false)
	require.False(t, textErr.HasPendingOpenAIImageCooldown())
	require.JSONEq(t, `{"error":{"type":"rate_limit_error","message":"image rate limited"}}`, string(textErr.ResponseBody))
	require.Empty(t, repo.modelRateLimitCalls)
}

func TestOpenAIGatewayService_StreamFailoverImageIntentBoundaries(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, test := range []struct {
		name        string
		known       bool
		intent      bool
		platform    string
		imageBody   bool
		wantPending bool
	}{
		{name: "unknown ordinary 429", platform: PlatformOpenAI},
		{name: "false with image evidence", known: true, platform: PlatformOpenAI, imageBody: true},
		{name: "true without override", known: true, intent: true, platform: PlatformOpenAI, imageBody: true, wantPending: true},
		{name: "non OpenAI image evidence", known: true, intent: true, platform: PlatformGrok, imageBody: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			repo := &modelNotFoundAccountRepoStub{}
			svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
			account := newOpenAIImageCooldownProxyAccount(211)
			account.Platform = test.platform
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
			if test.known {
				SetOpenAIImageIntentHint(c, test.intent)
			}
			body := []byte(`{"error":{"type":"rate_limit_exceeded","message":"Rate limit reached for gpt-5.4 tokens per min. Please try again in 1s."}}`)
			if test.imageBody {
				body = openAIImageCooldownTestBody()
			}
			failoverErr := svc.newOpenAIStreamFailoverError(c, account, false, "req-boundary", body, "rate limited")
			require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
			require.Equal(t, test.wantPending, failoverErr.HasPendingOpenAIImageCooldown())
			require.Empty(t, repo.modelRateLimitCalls)
			failoverErr.FinalizePendingOpenAIImageCooldown(context.Background())
			failoverErr.FinalizePendingOpenAIImageCooldown(context.Background())
			if test.wantPending {
				require.Len(t, repo.modelRateLimitCalls, 1)
				require.Equal(t, openAIImageGenerationRateLimitKey, repo.modelRateLimitCalls[0].scope)
			} else {
				require.Empty(t, repo.modelRateLimitCalls)
			}
		})
	}
}

func TestOpenAIGatewayService_NonStreamingSSEImageRateLimitReturnsPendingCooldown(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name   string
		handle func(*OpenAIGatewayService, context.Context, *http.Response, *gin.Context, *Account) error
	}{
		{
			name: "response handling",
			handle: func(svc *OpenAIGatewayService, ctx context.Context, resp *http.Response, c *gin.Context, account *Account) error {
				_, err := svc.handleNonStreamingResponse(
					ctx,
					resp,
					c,
					account,
					"gpt-image-2",
					"gpt-image-2-codex",
					newOpenAINonStreamingResponseAttempt(c, account, true),
				)
				return err
			},
		},
		{
			name: "passthrough",
			handle: func(svc *OpenAIGatewayService, ctx context.Context, resp *http.Response, c *gin.Context, account *Account) error {
				_, err := svc.handleNonStreamingResponsePassthrough(
					ctx,
					resp,
					c,
					account,
					"gpt-image-2",
					"gpt-image-2-codex",
					newOpenAINonStreamingResponseAttempt(c, account, true),
				)
				return err
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repo := &modelNotFoundAccountRepoStub{}
			svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
			account := newOpenAIImageCooldownProxyAccount(214)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
			SetOpenAIImageIntentHint(c, true)
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type": []string{"text/event-stream"},
					"Retry-After":  []string{"7"},
					"X-Request-Id": []string{"req-non-stream-image"},
				},
				Body: io.NopCloser(bytes.NewReader(openAIImageCooldownTestSSEBody())),
			}

			err := test.handle(svc, c.Request.Context(), resp, c, account)

			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr)
			require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
			require.Equal(t, openAIImageCooldownTestSSEPayload(), failoverErr.ResponseBody)
			require.Equal(t, "7", failoverErr.ResponseHeaders.Get("Retry-After"))
			require.Equal(t, "req-non-stream-image", failoverErr.ResponseHeaders.Get("X-Request-Id"))
			require.True(t, failoverErr.RetryableOnSameAccount)
			require.True(t, failoverErr.HasPendingOpenAIImageCooldown())
			require.Empty(t, repo.modelRateLimitCalls)
			require.Empty(t, rec.Body.String())
		})
	}
}

func TestOpenAIGatewayService_StreamingSSEPendingUsesInitialResponseHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name   string
		handle func(*OpenAIGatewayService, context.Context, *http.Response, *gin.Context, *Account) error
	}{
		{
			name: "response handling",
			handle: func(svc *OpenAIGatewayService, ctx context.Context, resp *http.Response, c *gin.Context, account *Account) error {
				_, err := svc.handleStreamingResponseWithReasoning(
					ctx,
					resp,
					c,
					account,
					time.Now(),
					"gpt-image-2",
					"gpt-image-2-codex",
					"",
					true,
				)
				return err
			},
		},
		{
			name: "passthrough",
			handle: func(svc *OpenAIGatewayService, ctx context.Context, resp *http.Response, c *gin.Context, account *Account) error {
				_, err := svc.handleStreamingResponsePassthrough(
					ctx,
					resp,
					c,
					account,
					time.Now(),
					"gpt-image-2",
					"gpt-image-2-codex",
					true,
				)
				return err
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repo := &modelNotFoundAccountRepoStub{}
			svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
			account := newOpenAIImageCooldownProxyAccount(215)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
			SetOpenAIImageIntentHint(c, true)
			release := make(chan struct{})
			reader := &openAIImagePendingHeaderReadCloser{
				reader:  bytes.NewReader(openAIImageCooldownTestSSEBody()),
				started: make(chan struct{}),
				release: release,
			}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type": []string{"text/event-stream"},
					"Retry-After":  []string{"7"},
					"X-Request-Id": []string{"req-stream-image"},
				},
				Body: reader,
			}
			errCh := make(chan error, 1)
			go func() {
				errCh <- test.handle(svc, c.Request.Context(), resp, c, account)
			}()
			<-reader.started
			resp.Header.Set("Retry-After", "30")
			resp.Header.Set("X-Request-Id", "req-mutated")
			close(release)

			err := <-errCh
			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr)
			require.Equal(t, "7", failoverErr.ResponseHeaders.Get("Retry-After"))
			require.Equal(t, "req-stream-image", failoverErr.ResponseHeaders.Get("X-Request-Id"))
			require.True(t, failoverErr.RetryableOnSameAccount)
			require.True(t, failoverErr.HasPendingOpenAIImageCooldown())
			require.Empty(t, repo.modelRateLimitCalls)
			before := time.Now()

			failoverErr.FinalizePendingOpenAIImageCooldown(context.Background())

			require.Len(t, repo.modelRateLimitCalls, 1)
			require.WithinDuration(t, before.Add(7*time.Second), repo.modelRateLimitCalls[0].resetAt, time.Second)
		})
	}
}

func TestOpenAIGatewayService_GenericStreamingPartialImageRateLimitFinalizesProxyCooldownOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &modelNotFoundAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	account := newOpenAIImageCooldownProxyAccount(216)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
	SetOpenAIImageIntentHint(c, true)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"text/event-stream"},
			"Retry-After":  []string{"7"},
			"X-Request-Id": []string{"req-generic-partial-image"},
		},
		Body: io.NopCloser(bytes.NewReader(openAIImageCooldownPartialResponsesSSEBody())),
	}

	_, err := svc.handleStreamingResponseWithReasoning(
		c.Request.Context(),
		resp,
		c,
		account,
		time.Now(),
		"gpt-image-2",
		"gpt-image-2-codex",
		"",
		true,
	)

	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.False(t, errors.As(err, &failoverErr), "partial output 后不得再触发 failover")
	require.Len(t, repo.modelRateLimitCalls, 1, "proxy-pool partial image 429 必须且只能 finalize 一次 cooldown")
	require.Equal(t, account.ID, repo.modelRateLimitCalls[0].accountID)
	require.Equal(t, openAIImageGenerationRateLimitKey, repo.modelRateLimitCalls[0].scope)
	require.Contains(t, rec.Body.String(), "partial output")
	require.Equal(t, 1, strings.Count(rec.Body.String(), "event: response.failed"), "普通 partial error 的终态不得丢失或重复")
}

func TestOpenAIGatewayService_GenericStreamingCanonicalFalseSkipsPartialImageRateLimitEffect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &modelNotFoundAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	account := newOpenAIImageCooldownProxyAccount(217)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
	SetOpenAIImageIntentHint(c, true)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(bytes.NewReader(openAIImageCooldownPartialResponsesSSEBody())),
	}

	_, err := svc.handleStreamingResponseWithReasoning(
		c.Request.Context(),
		resp,
		c,
		account,
		time.Now(),
		"gpt-5.4",
		"gpt-image-2-codex",
		"",
		false,
	)

	require.Error(t, err)
	require.Empty(t, repo.modelRateLimitCalls, "canonical known false 时禁止图片 cooldown 副作用")
	require.Contains(t, rec.Body.String(), "partial output")
	require.Equal(t, 1, strings.Count(rec.Body.String(), "event: response.failed"))
}

func TestOpenAIGatewayService_PassthroughStreamingPartialImageRateLimitUsesInitialHeadersAndFinalizesOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &modelNotFoundAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	account := newOpenAIImageCooldownProxyAccount(218)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
	SetOpenAIImageIntentHint(c, true)
	release := make(chan struct{})
	reader := &openAIImagePendingHeaderReadCloser{
		reader:  bytes.NewReader(openAIImageCooldownPartialResponsesSSEBody()),
		started: make(chan struct{}),
		release: release,
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"text/event-stream"},
			"Retry-After":  []string{"7"},
			"X-Request-Id": []string{"req-passthrough-partial-image"},
		},
		Body: reader,
	}
	errCh := make(chan error, 1)
	go func() {
		_, err := svc.handleStreamingResponsePassthrough(
			c.Request.Context(),
			resp,
			c,
			account,
			time.Now(),
			"gpt-image-2",
			"gpt-image-2-codex",
			true,
		)
		errCh <- err
	}()
	<-reader.started
	resp.Header.Set("Retry-After", "30")
	resp.Header.Set("X-Request-Id", "req-mutated")
	before := time.Now()
	close(release)

	err := <-errCh
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.False(t, errors.As(err, &failoverErr), "partial output 后 passthrough 不得 failover")
	require.Len(t, repo.modelRateLimitCalls, 1, "passthrough partial image 429 必须且只能 finalize 一次 cooldown")
	require.WithinDuration(t, before.Add(7*time.Second), repo.modelRateLimitCalls[0].resetAt, time.Second, "cooldown 必须使用初始响应 headers")
	require.Contains(t, rec.Body.String(), "partial output")
	require.Equal(t, 1, strings.Count(rec.Body.String(), "event: response.failed"), "passthrough 终态不得重复写")
}

func TestOpenAIGatewayService_ImagesOAuthStreamingPartialImageRateLimitFinalizesProxyCooldownOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &modelNotFoundAccountRepoStub{}
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"text/event-stream"},
			"Retry-After":  []string{"7"},
			"X-Request-Id": []string{"req-images-oauth-partial-image"},
		},
		Body: io.NopCloser(bytes.NewReader(openAIImagesOAuthPartialRateLimitSSEBody())),
	}}
	svc := &OpenAIGatewayService{
		httpUpstream:     upstream,
		rateLimitService: &RateLimitService{accountRepo: repo},
		proxyResolver: NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
			{ID: 1, ProxyID: 7, NormalizedURL: "http://pool-images-oauth.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		}}),
	}
	account := testOpenAIImageResponsesOAuthAccount()
	account.Proxy = &Proxy{
		ID:                    7,
		Protocol:              ProxyProtocolPool,
		PoolSwitchOnStatus:    true,
		PoolSwitchStatusCodes: []int{http.StatusTooManyRequests},
	}
	account.ProxyID = &account.Proxy.ID
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	partialImages := 1
	parsed := &OpenAIImagesRequest{
		Endpoint:       openAIImagesGenerationsEndpoint,
		Model:          "gpt-image-2",
		RequestModel:   "gpt-image-2",
		ExplicitModel:  true,
		Prompt:         "draw a cat",
		Stream:         true,
		N:              1,
		ResponseFormat: "b64_json",
		PartialImages:  &partialImages,
		Body:           []byte(`{"model":"gpt-image-2","prompt":"draw a cat","stream":true,"partial_images":1}`),
	}

	result, err := svc.forwardOpenAIImagesOAuth(withOpenAIImagesForceResponses(context.Background()), c, account, parsed, "")

	require.Nil(t, result)
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.False(t, errors.As(err, &failoverErr), "partial 图片已写出后不得重试")
	var upstreamErr *OpenAIImagesUpstreamError
	require.ErrorAs(t, err, &upstreamErr, "普通上游 error 必须保留")
	require.Equal(t, http.StatusTooManyRequests, upstreamErr.StatusCode)
	require.Len(t, repo.modelRateLimitCalls, 1, "proxy-pool partial image 429 必须且只能 finalize 一次 cooldown")
	require.Equal(t, account.ID, repo.modelRateLimitCalls[0].accountID)
	require.Equal(t, openAIImageGenerationRateLimitKey, repo.modelRateLimitCalls[0].scope)
	require.Contains(t, rec.Body.String(), "partial_image")
	require.Equal(t, 1, strings.Count(rec.Body.String(), "event: error"), "Images writer 不得重复写终态")

	rawEvents, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := rawEvents.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 1)
}

func TestOpenAIGatewayService_GrokImageMarkerHasNoOpenAIImagePending(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	account := newOpenAIImageCooldownProxyAccount(209)
	account.Platform = PlatformGrok
	body := openAIImageCooldownTestBody()

	outcome := svc.handleOpenAIImageAccountUpstreamError(context.Background(), account, http.StatusTooManyRequests, http.Header{}, body, "grok-image")
	failoverErr := (&UpstreamFailoverError{StatusCode: http.StatusTooManyRequests, ResponseBody: body}).withOpenAIAccountUpstreamErrorOutcome(outcome)

	require.False(t, failoverErr.HasPendingOpenAIImageCooldown())
	require.Empty(t, repo.modelRateLimitCalls)
}

func TestOpenAIGatewayService_ConversationPoll429HasNoImagePending(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	account := newOpenAIImageCooldownProxyAccount(210)
	body := openAIImageCooldownTestBody()
	statusErr := &openAIImageStatusError{
		StatusCode:      http.StatusTooManyRequests,
		Message:         string(body),
		ResponseHeaders: http.Header{"Retry-After": []string{"1"}},
		ResponseBody:    body,
		URL:             "https://chatgpt.com/backend-api/conversation/conv-poll?tree=true",
	}

	err := svc.wrapOpenAIImageBackendError(context.Background(), nil, account, statusErr)

	var failoverErr *UpstreamFailoverError
	require.True(t, errors.As(err, &failoverErr))
	require.False(t, failoverErr.HasPendingOpenAIImageCooldown())
	require.Empty(t, repo.modelRateLimitCalls)
}

func TestUpstreamFailoverError_FinalizePendingOpenAIImageCooldownIsIdempotent(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	failoverErr := svc.newOpenAIImagesUpstreamFailoverError(
		context.Background(),
		newOpenAIImageCooldownProxyAccount(206),
		http.StatusTooManyRequests,
		http.Header{},
		openAIImageCooldownTestBody(),
		"gpt-image-2",
		true,
	)

	failoverErr.FinalizePendingOpenAIImageCooldown(context.Background())
	failoverErr.FinalizePendingOpenAIImageCooldown(context.Background())

	require.False(t, failoverErr.HasPendingOpenAIImageCooldown())
	require.Len(t, repo.modelRateLimitCalls, 1)
}

func TestUpstreamFailoverError_DiscardPendingOpenAIImageCooldownPreventsWrite(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	failoverErr := svc.newOpenAIImagesUpstreamFailoverError(
		context.Background(),
		newOpenAIImageCooldownProxyAccount(207),
		http.StatusTooManyRequests,
		http.Header{},
		openAIImageCooldownTestBody(),
		"gpt-image-2",
		true,
	)

	failoverErr.DiscardPendingOpenAIImageCooldown()
	failoverErr.FinalizePendingOpenAIImageCooldown(context.Background())

	require.False(t, failoverErr.HasPendingOpenAIImageCooldown())
	require.Empty(t, repo.modelRateLimitCalls)
}

func TestUpstreamFailoverError_FinalizeAndDiscardResolveOnce(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	failoverErr := svc.newOpenAIImagesUpstreamFailoverError(
		context.Background(),
		newOpenAIImageCooldownProxyAccount(212),
		http.StatusTooManyRequests,
		http.Header{},
		openAIImageCooldownTestBody(),
		"gpt-image-2",
		true,
	)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		failoverErr.FinalizePendingOpenAIImageCooldown(context.Background())
	}()
	go func() {
		defer wg.Done()
		<-start
		failoverErr.DiscardPendingOpenAIImageCooldown()
	}()

	close(start)
	wg.Wait()

	require.False(t, failoverErr.HasPendingOpenAIImageCooldown())
	require.LessOrEqual(t, len(repo.modelRateLimitCalls), 1)
}

func TestUpstreamFailoverError_FinalizePendingOpenAIImageCooldownDetachesCanceledContextAndCopiesInputs(t *testing.T) {
	repo := &openAIImageCooldownContextRepo{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	headers := http.Header{"x-request-id": []string{"req-original"}}
	body := openAIImageCooldownTestBody()
	failoverErr := svc.newOpenAIImagesUpstreamFailoverError(
		context.Background(),
		newOpenAIImageCooldownProxyAccount(208),
		http.StatusTooManyRequests,
		headers,
		body,
		"gpt-image-2",
		true,
	)
	headers.Set("Retry-After", "30")
	for i := range body {
		body[i] = 'x'
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := time.Now()

	failoverErr.FinalizePendingOpenAIImageCooldown(ctx)

	require.NoError(t, repo.modelRateLimitContextErr)
	require.Len(t, repo.modelRateLimitCalls, 1)
	require.WithinDuration(t, before.Add(time.Second), repo.modelRateLimitCalls[0].resetAt, time.Second)
}

func TestOpenAIGatewayServiceForwardImages_ProxyImageRateLimitReturnsPendingCooldown(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &modelNotFoundAccountRepoStub{}
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat"}`)
	errorBody := `{"error":{"type":"rate_limit_exceeded","message":"Rate limit reached for gpt-image-2-codex (for limit gpt-image) in organization org on input-images per min: Limit 4000, Used 4000. Please try again in 1s."}}`

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case openAIChatGPTStartURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
		case openAIChatGPTChatRequirementsURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
		case openAIChatGPTConversationPrepareURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
		case openAIChatGPTConversationURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusTooManyRequests, http.Header{"X-Request-Id": []string{"req_img_rate_limited"}}, []byte(errorBody)), nil
		default:
			t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	withOpenAIWebBackendAPIClientFactory(t, func(string) (*reqv3.Client, error) {
		return client, nil
	})

	svc := &OpenAIGatewayService{
		rateLimitService: &RateLimitService{accountRepo: repo},
		proxyResolver: NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
			{ID: 1, ProxyID: 7, NormalizedURL: "http://pool-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		}}),
	}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	account := &Account{
		ID:       204,
		Name:     "openai-oauth",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Proxy: &Proxy{
			ID:                 7,
			Protocol:           ProxyProtocolPool,
			PoolSwitchOnStatus: true,
		},
		Credentials: map[string]any{
			"access_token": "token-123",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")

	require.Nil(t, result)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
	require.True(t, failoverErr.RetryableOnSameAccount)
	require.Contains(t, string(failoverErr.ResponseBody), "input-images per min")
	require.True(t, failoverErr.HasPendingOpenAIImageCooldown())
	require.Empty(t, repo.modelRateLimitCalls)
}

// issue #6171：上游"回文字没回图"是**这一轮**的结果（模型选择了说话），不是账号能力
// 失效。它同时被判为可重试（502）并驱动 failover，若还写 30 分钟账号级冷却，一次闲聊
// 回复就会沿号池把每个被重试到的账号依次冷却掉。冷却仍保留给结构化上游证据，见
// TestOpenAIGatewayServiceForwardImages_StructuredUnavailableCoolsImageCapability。
func TestOpenAIGatewayServiceForwardImages_TextFallbackDoesNotCoolImageCapability(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &modelNotFoundAccountRepoStub{}
	body := []byte(`{"model":"gpt-image-1","prompt":"draw a cat"}`)
	upstreamSSE := "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r\",\"status\":\"completed\",\"model\":\"gpt-5.4-mini\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"Here's a polished image prompt for your request.\"}]}]}}\n\n"

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{
		accountRepo: repo,
		httpUpstream: &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(upstreamSSE)),
			},
		},
	}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	account := &Account{
		ID:       205,
		Name:     "openai-oauth",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "token-123",
			"plan_type":    "plus",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")

	require.Nil(t, result)
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.False(t, failoverErr.RetryableOnSameAccount)
	// 换号行为不变：该判据仍足以放弃本账号重试这一次请求……
	require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
	// ……但不再写任何账号级状态，否则重试会把冷却一路刷到整个号池。
	require.Empty(t, repo.modelRateLimitCalls,
		"模型回文字只说明这一轮没出图，不构成账号 30 分钟不可用的证据")
}

// 对照不变式：上游 error 帧点名 image_generation_unavailable 时仍写冷却，
// 保证 #6171 的修复没有把这项能力保护整个废掉。
func TestOpenAIGatewayServiceForwardImages_StructuredUnavailableCoolsImageCapability(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &modelNotFoundAccountRepoStub{}
	body := []byte(`{"model":"gpt-image-1","prompt":"draw a cat"}`)
	upstreamSSE := "data: {\"type\":\"response.failed\",\"response\":{\"id\":\"r\",\"error\":" +
		"{\"type\":\"upstream_error\",\"code\":\"image_generation_unavailable\"," +
		"\"message\":\"image generation tool is not available for this account\"}}}\n\n"

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{
		accountRepo: repo,
		httpUpstream: &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(upstreamSSE)),
			},
		},
	}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	account := &Account{
		ID:       206,
		Name:     "openai-oauth",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "token-123",
			"plan_type":    "plus",
		},
	}

	before := time.Now()
	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")

	require.Nil(t, result)
	require.Error(t, err)
	require.Len(t, repo.modelRateLimitCalls, 1, "upstream error: %v", err)
	call := repo.modelRateLimitCalls[0]
	require.Equal(t, account.ID, call.accountID)
	require.Equal(t, openAIImageGenerationRateLimitKey, call.scope)
	require.Equal(t, openAIImagesOAuthUnavailableReason, call.reason)
	require.WithinDuration(t, before.Add(openAIImagesOAuthUnavailableDefaultCooldown), call.resetAt, time.Second)
}

func TestOpenAIGatewayServiceForwardImages_SSEUnavailableCooldownBoundaries(t *testing.T) {
	gin.SetMode(gin.TestMode)
	structured := `{"type":"response.failed","response":{"id":"r","error":{"type":"upstream_error","code":"image_generation_unavailable","message":"image generation tool is not available for this account","status":503}}}`
	generic := `{"type":"response.failed","response":{"id":"r","error":{"type":"upstream_error","code":"server_error","message":"Service unavailable","status":503}}}`
	imageMessage := strings.Replace(generic, "Service unavailable", "image generation service unavailable", 1)
	textFallback := `{"type":"response.completed","response":{"id":"r","status":"completed","model":"gpt-5.4-mini","output":[{"type":"message","content":[{"type":"output_text","text":"Here's a polished image prompt for your request."}]}]}}`
	partial := "data: " + `{"type":"response.image_generation_call.partial_image","item_id":"ig_partial","output_index":0,"partial_image_index":0,"partial_image_b64":"cGFydGlhbA==","output_format":"png"}` + "\n\n"
	for _, test := range []struct {
		name        string
		stream      bool
		payload     string
		prefix      string
		wantCool    bool
		wantWritten bool
		status      int
	}{
		{name: "structured nonstream", payload: structured, wantCool: true, status: http.StatusServiceUnavailable},
		{name: "structured stream", stream: true, payload: structured, wantCool: true, status: http.StatusServiceUnavailable},
		{name: "generic 503", payload: generic, status: http.StatusServiceUnavailable},
		{name: "image message only", stream: true, payload: imageMessage, status: http.StatusServiceUnavailable},
		{name: "synthetic text no image", stream: true, payload: textFallback, status: http.StatusBadGateway},
		{name: "structured after partial output", stream: true, payload: structured, prefix: partial, wantCool: true, wantWritten: true, status: http.StatusServiceUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			repo := &modelNotFoundAccountRepoStub{}
			body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat"}`)
			if test.stream {
				body = []byte(`{"model":"gpt-image-2","prompt":"draw a cat","stream":true}`)
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			svc := &OpenAIGatewayService{
				accountRepo: repo,
				httpUpstream: &httpUpstreamRecorder{resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(test.prefix + "data: " + test.payload + "\n\n")),
				}},
			}
			parsed, err := svc.ParseOpenAIImagesRequest(c, body)
			require.NoError(t, err)
			account := &Account{ID: 206, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
				Credentials: map[string]any{"access_token": "token-123", "plan_type": "plus"}}
			before := time.Now()
			result, err := svc.ForwardImages(withOpenAIImagesForceResponses(context.Background()), c, account, body, parsed, "")
			require.Nil(t, result)
			require.Error(t, err)
			var failoverErr *UpstreamFailoverError
			if test.wantWritten {
				require.False(t, errors.As(err, &failoverErr), "already emitted output must not trigger failover")
				require.Contains(t, rec.Body.String(), "partial_image")
				require.Equal(t, 1, strings.Count(rec.Body.String(), "event: error\n"))
			} else {
				require.ErrorAs(t, err, &failoverErr)
				require.Equal(t, test.status, failoverErr.StatusCode)
				require.Empty(t, rec.Body.String())
				failoverErr.FinalizePendingOpenAIImageCooldown(context.Background())
				failoverErr.FinalizePendingOpenAIImageCooldown(context.Background())
			}
			if test.wantCool {
				require.Len(t, repo.modelRateLimitCalls, 1)
				call := repo.modelRateLimitCalls[0]
				require.Equal(t, account.ID, call.accountID)
				require.Equal(t, openAIImageGenerationRateLimitKey, call.scope)
				require.Equal(t, openAIImagesOAuthUnavailableReason, call.reason)
				require.WithinDuration(t, before.Add(openAIImagesOAuthUnavailableDefaultCooldown), call.resetAt, time.Second)
			} else {
				require.Empty(t, repo.modelRateLimitCalls)
			}
		})
	}
}

func TestOpenAIGatewayService_CoolOpenAIImagesOAuthToolUsesConfiguredCooldown(t *testing.T) {
	accountRepo := &modelNotFoundAccountRepoStub{}
	settingRepo := newMockSettingRepo()
	settingRepo.data[SettingKeyOpenAIImagesOAuthUnavailableCooldownSettings] = `{"cooldown_minutes":7}`
	svc := &OpenAIGatewayService{
		accountRepo:    accountRepo,
		settingService: NewSettingService(settingRepo, &config.Config{}),
	}

	before := time.Now()
	svc.coolOpenAIImagesOAuthTool(context.Background(), &Account{ID: 206, Platform: PlatformOpenAI, Type: AccountTypeOAuth})

	require.Len(t, accountRepo.modelRateLimitCalls, 1)
	require.WithinDuration(t, before.Add(7*time.Minute), accountRepo.modelRateLimitCalls[0].resetAt, time.Second)
}

func TestOpenAIGatewayServiceForwardImages_CapabilityLossCoolsImageScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &modelNotFoundAccountRepoStub{}
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat"}`)
	errorBody := `{"error":{"message":"Tool choice 'image_generation' not found in 'tools' parameter.","param":"tool_choice","type":"invalid_request_error"}}`

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{
		rateLimitService: &RateLimitService{accountRepo: repo},
		httpUpstream: &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"X-Request-Id": []string{"req_img_capability_lost"}},
				Body:       io.NopCloser(strings.NewReader(errorBody)),
			},
		},
	}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	account := &Account{
		ID:       205,
		Name:     "openai-oauth",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "token-123",
			"plan_type":    "plus",
		},
	}

	before := time.Now()
	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")

	require.Nil(t, result)
	require.Error(t, err)
	require.Len(t, repo.modelRateLimitCalls, 1)
	call := repo.modelRateLimitCalls[0]
	require.Equal(t, account.ID, call.accountID)
	require.Equal(t, openAIImageGenerationRateLimitKey, call.scope)
	require.Equal(t, openAIImageCapabilityLossReason, call.reason)
	require.WithinDuration(t, before.Add(openAIImageCapabilityLossCooldown), call.resetAt, time.Second)
}

func TestOpenAIGatewayServiceHandleUpstreamError_PassthroughCapabilityLossDoesNotCool(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	account := &Account{ID: 206, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	body := []byte(`{"error":{"message":"Tool choice 'image_generation' not found in 'tools' parameter.","param":"tool_choice","type":"invalid_request_error"}}`)

	disabled := svc.handleOpenAIAccountUpstreamError(context.Background(), account, http.StatusBadRequest, http.Header{}, body, "gpt-5.5")

	require.False(t, disabled)
	require.Empty(t, repo.modelRateLimitCalls)
	_, wholeAccountBlocked := svc.openaiAccountRuntimeBlockUntil.Load(account.ID)
	require.False(t, wholeAccountBlocked)
}

func TestRateLimitServiceHandleOpenAIImageCapabilityLoss_IgnoresGenericBadRequest(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	svc := &RateLimitService{accountRepo: repo}
	account := &Account{ID: 207, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	body := []byte(`{"error":{"message":"Invalid type for input[0].arguments"}}`)

	handled := svc.HandleOpenAIImageCapabilityLoss(context.Background(), account, http.StatusBadRequest, body)

	require.False(t, handled)
	require.Empty(t, repo.modelRateLimitCalls)
}

func TestRateLimitServiceHandleOpenAIImageCapabilityLoss_RespectsPlatformAndErrorCodePolicy(t *testing.T) {
	body := []byte(`{"error":{"message":"Tool choice 'image_generation' not found in 'tools' parameter.","param":"tool_choice","type":"invalid_request_error"}}`)

	t.Run("non_openai_platform", func(t *testing.T) {
		repo := &modelNotFoundAccountRepoStub{}
		svc := &RateLimitService{accountRepo: repo}
		account := &Account{ID: 208, Platform: PlatformAnthropic, Type: AccountTypeOAuth}

		handled := svc.HandleOpenAIImageCapabilityLoss(context.Background(), account, http.StatusBadRequest, body)

		require.False(t, handled)
		require.Empty(t, repo.modelRateLimitCalls)
	})

	t.Run("custom_error_code_policy_excludes_400", func(t *testing.T) {
		repo := &modelNotFoundAccountRepoStub{}
		svc := &RateLimitService{accountRepo: repo}
		account := &Account{
			ID:       209,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"custom_error_codes_enabled": true,
				"custom_error_codes":         []any{float64(http.StatusTooManyRequests)},
			},
		}

		require.False(t, account.ShouldHandleErrorCode(http.StatusBadRequest))
		handled := svc.HandleOpenAIImageCapabilityLoss(context.Background(), account, http.StatusBadRequest, body)

		require.False(t, handled)
		require.Empty(t, repo.modelRateLimitCalls)
	})
}

func TestIsOpenAIImageCapabilityLossError(t *testing.T) {
	capabilityLossBody := []byte(`{"error":{"message":"Tool choice 'image_generation' not found in 'tools' parameter.","param":"tool_choice","type":"invalid_request_error"}}`)
	genericBadRequestBody := []byte(`{"error":{"message":"Invalid type for input[0].arguments"}}`)

	require.True(t, isOpenAIImageCapabilityLossError(http.StatusBadRequest, capabilityLossBody))
	require.False(t, isOpenAIImageCapabilityLossError(http.StatusBadRequest, genericBadRequestBody))
	require.False(t, isOpenAIImageCapabilityLossError(http.StatusTooManyRequests, capabilityLossBody))
}
