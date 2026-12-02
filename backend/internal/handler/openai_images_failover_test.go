//go:build unit

package handler

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

type openAIImagesFailoverAccountRepo struct {
	service.AccountRepository
	accounts []service.Account
}

func (r openAIImagesFailoverAccountRepo) GetByID(_ context.Context, id int64) (*service.Account, error) {
	for i := range r.accounts {
		if r.accounts[i].ID == id {
			account := r.accounts[i]
			return &account, nil
		}
	}
	return nil, service.ErrNoAvailableAccounts
}

func (r openAIImagesFailoverAccountRepo) ListModelAvailabilityCandidates(_ context.Context, _ *int64, platforms []string, _ bool) ([]service.Account, error) {
	var accounts []service.Account
	for _, platform := range platforms {
		accounts = append(accounts, r.accountsForPlatform(platform)...)
	}
	return accounts, nil
}

func (r openAIImagesFailoverAccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, _ int64, platform string) ([]service.Account, error) {
	return r.accountsForPlatform(platform), nil
}

func (r openAIImagesFailoverAccountRepo) ListSchedulableByPlatform(_ context.Context, platform string) ([]service.Account, error) {
	return r.accountsForPlatform(platform), nil
}

func (r openAIImagesFailoverAccountRepo) ListSchedulableUngroupedByPlatform(_ context.Context, platform string) ([]service.Account, error) {
	return r.accountsForPlatform(platform), nil
}

func (r openAIImagesFailoverAccountRepo) ListWithFilters(_ context.Context, params pagination.PaginationParams, filters service.AccountListFilters) ([]service.Account, *pagination.PaginationResult, error) {
	accounts := r.accountsForPlatform(filters.Platform)
	page := &pagination.PaginationResult{Total: int64(len(accounts)), Page: params.Page, PageSize: params.Limit()}
	return accounts, page, nil
}

func (r openAIImagesFailoverAccountRepo) accountsForPlatform(platform string) []service.Account {
	out := make([]service.Account, 0, len(r.accounts))
	for _, account := range r.accounts {
		if account.Platform == platform {
			out = append(out, account)
		}
	}
	return out
}

type openAIImagesFailoverHTTPUpstream struct {
	service.HTTPUpstream
	mu         sync.Mutex
	accountIDs []int64
	delay      time.Duration
	streamBody *string
}

func (u *openAIImagesFailoverHTTPUpstream) Do(_ *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	u.mu.Lock()
	u.accountIDs = append(u.accountIDs, accountID)
	u.mu.Unlock()
	if u.streamBody != nil {
		reader, writer := io.Pipe()
		go func() {
			defer writer.Close()
			if u.delay > 0 {
				<-time.After(u.delay)
			}
			_, _ = io.WriteString(writer, *u.streamBody)
		}()
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: reader}, nil
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"text/event-stream"},
			"X-Request-Id": []string{"req_img_failover"},
		},
		Body: io.NopCloser(bytes.NewBufferString(
			"data: {\"type\":\"error\",\"error\":{\"type\":\"server_error\",\"code\":\"server_error\",\"message\":\"image backend unavailable\"}}\n\n",
		)),
	}, nil
}

func (u *openAIImagesFailoverHTTPUpstream) calls() []int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]int64(nil), u.accountIDs...)
}

func TestOpenAIGatewayHandlerImages_ServerErrorFailsOverAndReturnsClearErrorWhenExhausted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(3130)
	accounts := []service.Account{
		{
			ID:          1,
			Name:        "image-account-1",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 0,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"access_token": "token-1", "plan_type": "plus"},
		},
		{
			ID:          2,
			Name:        "image-account-2",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 0,
			Priority:    1,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"access_token": "token-2", "plan_type": "plus"},
		},
	}
	accountRepo := openAIImagesFailoverAccountRepo{accounts: accounts}
	upstream := &openAIImagesFailoverHTTPUpstream{}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	billingService := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingService.Stop)
	concurrencyService := service.NewConcurrencyService(nil)
	gatewayService := service.NewOpenAIGatewayService(
		accountRepo,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		concurrencyService,
		service.NewBillingService(cfg, nil),
		nil,
		billingService,
		upstream,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)
	handler := NewOpenAIGatewayHandler(
		gatewayService,
		nil,
		concurrencyService,
		billingService,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
		nil,
		nil,
		nil,
		nil,
		cfg,
	)
	handler.maxAccountSwitches = 10

	body := []byte(`{"model":"gpt-image-1","prompt":"draw a cat","quality":"high","size":"1536x1024"}`)
	core, observedLogs := observer.New(zap.DebugLevel)
	requestCtx := logger.IntoContext(context.Background(), zap.New(core))
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body)).WithContext(requestCtx)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		ID:      99,
		GroupID: &groupID,
		Group: &service.Group{
			ID:                   groupID,
			AllowImageGeneration: true,
		},
		User: &service.User{ID: 100},
	})
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 100, Concurrency: 0})

	handler.Images(c)

	accountSelectingLogs := observedLogs.FilterMessage("openai.images.account_selecting").All()
	require.NotEmpty(t, accountSelectingLogs)
	accountSelectingFields := accountSelectingLogs[0].ContextMap()
	require.Equal(t, "high", accountSelectingFields["img_quality"])
	require.Equal(t, "1536x1024", accountSelectingFields["img_size"])
	require.NotContains(t, accountSelectingFields, "prompt")

	require.ElementsMatch(t, []int64{1, 2}, upstream.calls())
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Equal(t, "upstream_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
	require.Equal(t, "Upstream service temporarily unavailable", gjson.GetBytes(rec.Body.Bytes(), "error.message").String())

	rawEvents, ok := c.Get(service.OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := rawEvents.([]*service.OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 2)
	require.Equal(t, "failover", events[0].Kind)
	require.Equal(t, "failover", events[1].Kind)
}

func TestOpenAIImagesNativeTerminalChain(t *testing.T) {
	serverError := "data: {\"type\":\"error\",\"error\":{\"type\":\"server_error\",\"code\":\"server_error\",\"message\":\"unavailable\"}}\n\n"
	partial := "data: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"aGVsbG8=\"}\n\n"
	for _, tc := range []struct {
		name, body string
		delay      time.Duration
		calls      int
		preview    bool
		jsonStatus int
	}{
		{"empty_eof", "", 0, 1, false, http.StatusBadGateway},
		{"heartbeat_eof", "", 5100 * time.Millisecond, 1, false, 0},
		{"partial_eof", partial, 0, 1, false, http.StatusBadGateway},
		{"partial_eof_preview", partial, 0, 1, true, 0},
		{"first_server_error", serverError, 0, 2, false, http.StatusBadGateway},
		{"two_heartbeat_server_errors", serverError, 5100 * time.Millisecond, 2, false, 0},
		{"business_server_error", partial + serverError, 0, 2, false, http.StatusBadGateway},
		{"business_server_error_preview", partial + serverError, 0, 1, true, 0},
		{"policy", "data: {\"type\":\"error\",\"error\":{\"type\":\"invalid_request_error\",\"code\":\"moderation_blocked\",\"message\":\"policy rejected\"}}\n\n", 0, 1, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			groupID := int64(3130)
			accounts := []service.Account{}
			for i := int64(1); i <= 2; i++ {
				accounts = append(accounts, service.Account{ID: i, Name: "native", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Priority: int(i), GroupIDs: []int64{groupID}, Credentials: map[string]any{"access_token": "token", "plan_type": "plus"}})
			}
			upstream := &openAIImagesFailoverHTTPUpstream{streamBody: &tc.body, delay: tc.delay}
			cfg := &config.Config{RunMode: config.RunModeSimple}
			cfg.Gateway.ImageStreamKeepaliveInterval = 1
			billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
			t.Cleanup(billing.Stop)
			concurrency := service.NewConcurrencyService(nil)
			gateway := service.NewOpenAIGatewayService(openAIImagesFailoverAccountRepo{accounts: accounts}, nil, nil, nil, nil, nil, nil, cfg, nil, concurrency, service.NewBillingService(cfg, nil), nil, billing, upstream, &service.DeferredService{}, nil, nil, nil, nil)
			handler := NewOpenAIGatewayHandler(gateway, nil, concurrency, billing, service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)
			handler.maxAccountSwitches = 1
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			requestBody := `{"model":"gpt-image-2","prompt":"draw","stream":true}`
			if tc.preview {
				requestBody = `{"model":"gpt-image-2","prompt":"draw","stream":true,"partial_images":1}`
			}
			c.Request = httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(requestBody))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{ID: 99, GroupID: &groupID, Group: &service.Group{ID: groupID, AllowImageGeneration: true}, User: &service.User{ID: 100}})
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 100})
			handler.Images(c)
			require.Len(t, upstream.calls(), tc.calls, rec.Body.String())
			if tc.calls == 2 {
				require.ElementsMatch(t, []int64{1, 2}, upstream.calls())
			}
			if tc.jsonStatus != 0 {
				require.Equal(t, tc.jsonStatus, rec.Code, rec.Body.String())
				require.Equal(t, "application/json; charset=utf-8", rec.Result().Header.Get("Content-Type"))
				require.True(t, gjson.ValidBytes(rec.Body.Bytes()), rec.Body.String())
				require.True(t, gjson.GetBytes(rec.Body.Bytes(), "error.message").Exists(), rec.Body.String())
			} else {
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				require.Contains(t, rec.Result().Header.Get("Content-Type"), "text/event-stream")
				require.Equal(t, 1, strings.Count(rec.Body.String(), "event: error\n"), rec.Body.String())
				require.True(t, strings.HasSuffix(rec.Body.String(), "\n\n"))
				require.NotContains(t, strings.SplitN(rec.Body.String(), "event: error\n", 2)[1], "\n\nevent:")
			}
			if tc.preview {
				require.Equal(t, 1, strings.Count(rec.Body.String(), "event: image_generation.partial_image\n"))
			} else {
				require.NotContains(t, rec.Body.String(), "partial_image")
			}
			if tc.delay > 0 {
				require.Contains(t, rec.Body.String(), ":\n\n")
			}
		})
	}
}

func TestBindOpenAIImagesAttemptContext_PreservesBillingFailoverContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	type requestMetadataKey struct{}

	firstGroup := &service.Group{ID: 3131, Status: service.StatusActive}
	secondGroup := &service.Group{ID: 3132, Status: service.StatusActive}
	firstSelection := &service.APIKeyGroupSelection{Group: firstGroup, SortOrder: 0}
	secondSelection := &service.APIKeyGroupSelection{Group: secondGroup, SortOrder: 1}
	apiKey := &service.APIKey{ID: 100, Group: firstGroup, GroupID: &firstGroup.ID, User: &service.User{ID: 101}}

	requestCtx := context.WithValue(context.Background(), requestMetadataKey{}, "multi-group-request")
	requestCtx = context.WithValue(requestCtx, ctxkey.Group, firstGroup)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil).WithContext(requestCtx)
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware2.ContextKeyBillingGroupSelection), firstSelection)
	c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{firstSelection, secondSelection})

	initialAttemptCtx := bindOpenAIImagesAttemptContext(c)
	require.True(t, service.OpenAIImageGenerationIntentFromContext(initialAttemptCtx))
	require.True(t, service.OpenAIImagesEndpointFromContext(initialAttemptCtx))
	require.True(t, service.WithOpenAIImageRequestRetryState(initialAttemptCtx) == initialAttemptCtx)

	switched := tryAdvanceAPIKeyToNextBillingGroupValidated(c, &apiKey, nil, billingGroupTestUpstreamFailure(), false, false, nil)
	require.True(t, switched)
	require.True(t, service.WithOpenAIImageRequestRetryState(c.Request.Context()) == c.Request.Context())
	failoverAttemptCtx := bindOpenAIImagesAttemptContext(c)

	require.True(t, service.OpenAIImageGenerationIntentFromContext(failoverAttemptCtx))
	require.True(t, service.OpenAIImagesEndpointFromContext(failoverAttemptCtx))
	require.True(t, service.WithOpenAIImageRequestRetryState(failoverAttemptCtx) == failoverAttemptCtx)
	require.Equal(t, "multi-group-request", failoverAttemptCtx.Value(requestMetadataKey{}))
	group, ok := failoverAttemptCtx.Value(ctxkey.Group).(*service.Group)
	require.True(t, ok)
	require.Same(t, secondGroup, group)
	selection, ok := middleware2.GetBillingGroupSelectionFromContext(c)
	require.True(t, ok)
	require.Same(t, secondSelection, selection)
}

func TestOpenAIResponsesImageIntentContext_DoesNotSetImagesEndpoint(t *testing.T) {
	responsesCtx := service.WithOpenAIImageGenerationIntent(context.Background())
	responsesCtx = service.WithOpenAIImageRequestRetryState(responsesCtx)

	require.True(t, service.OpenAIImageGenerationIntentFromContext(responsesCtx))
	require.False(t, service.OpenAIImagesEndpointFromContext(responsesCtx))
	require.True(t, service.WithOpenAIImageRequestRetryState(responsesCtx) == responsesCtx)
}
