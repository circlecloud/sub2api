package handler

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type gatewayHandlerKiroGroupRepoStub struct {
	service.GroupRepository
	group *service.Group
}

type gatewayHandlerKiroCreditFetcher struct {
	values []float64
	idx    int
}

func (f *gatewayHandlerKiroCreditFetcher) FetchUsageLimits(ctx context.Context, accessToken string, opts kiro.RequestOptions) (*kiro.UsageLimitsResponse, error) {
	if len(f.values) == 0 {
		return &kiro.UsageLimitsResponse{}, nil
	}
	idx := f.idx
	if idx >= len(f.values) {
		idx = len(f.values) - 1
	}
	f.idx++
	return &kiro.UsageLimitsResponse{
		UsageBreakdownList: []kiro.UsageBreakdown{{
			CurrentUsageWithPrecision: f.values[idx],
			UsageLimitWithPrecision:   100,
		}},
	}, nil
}

func (r *gatewayHandlerKiroGroupRepoStub) GetByID(ctx context.Context, id int64) (*service.Group, error) {
	return r.group, nil
}

func (r *gatewayHandlerKiroGroupRepoStub) GetByIDLite(ctx context.Context, id int64) (*service.Group, error) {
	return r.group, nil
}

func (r *gatewayHandlerKiroGroupRepoStub) List(ctx context.Context, params pagination.PaginationParams) ([]service.Group, *pagination.PaginationResult, error) {
	return []service.Group{*r.group}, &pagination.PaginationResult{}, nil
}

func TestGatewayHandlerMessages_KiroRoutesToKiroGatewayAndRecordUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(6101)
	accountID := int64(7101)
	group := &service.Group{
		ID:               groupID,
		Hydrated:         true,
		Platform:         service.PlatformKiro,
		Status:           service.StatusActive,
		RateMultiplier:   1,
		SubscriptionType: service.SubscriptionTypeStandard,
	}
	account := service.Account{
		ID:          accountID,
		Name:        "kiro-1",
		Platform:    service.PlatformKiro,
		Type:        service.AccountTypeOAuth,
		Concurrency: 1,
		Priority:    1,
		Status:      service.StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"access_token": "test-access-token",
			"expires_at":   time.Now().Add(time.Hour).Format(time.RFC3339),
		},
		AccountGroups: []service.AccountGroup{{AccountID: accountID, GroupID: groupID}},
		GroupIDs:      []int64{groupID},
	}

	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		require.Equal(t, "Bearer test-access-token", r.Header.Get("Authorization"))
		var payload kiro.KiroPayload
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		current := payload.ConversationState.CurrentMessage.UserInputMessage
		require.Equal(t, "claude-sonnet-4.6", current.ModelID)
		require.Contains(t, current.Content, "You are concise.")
		require.Contains(t, current.Content, "summarize the file")
		require.NotNil(t, current.UserInputMessageContext)
		require.Len(t, current.UserInputMessageContext.Tools, 1)
		tool := current.UserInputMessageContext.Tools[0].ToolSpecification
		require.Equal(t, "read_file", tool.Name)
		require.Equal(t, "Read a file", tool.Description)
		require.Equal(t, map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}}, tool.InputSchema.JSON)
		require.Len(t, current.UserInputMessageContext.ToolResults, 1)
		require.Equal(t, "toolu_1", current.UserInputMessageContext.ToolResults[0].ToolUseID)
		require.Equal(t, "package main", current.UserInputMessageContext.ToolResults[0].Content[0].Text)
		require.Len(t, payload.ConversationState.History, 2)
		require.Equal(t, "read_file", payload.ConversationState.History[1].AssistantResponseMessage.ToolUses[0].Name)
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(gatewayHandlerKiroEventStream(
			gatewayHandlerKiroFrame("assistantResponseEvent", `{"content":"hello from kiro"}`),
			gatewayHandlerKiroFrame("meteringEvent", `{"usage":2.5}`),
			gatewayHandlerKiroFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":13,"outputTokens":5}}`),
		))
	}))
	defer upstream.Close()

	usageRepo := &openAIHandlerUsageLogRepoStub{}
	creditFetcher := &gatewayHandlerKiroCreditFetcher{values: []float64{10, 12.5}}
	h, cleanup := newGatewayHandlerForKiroTest(t, group, account, upstream.URL, usageRepo, creditFetcher)

	defer cleanup()

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":false,"system":[{"type":"text","text":"You are concise."}],"tools":[{"name":"read_file","description":"Read a file","input_schema":{"type":"object","properties":{"path":{"type":"string"}}}}],"messages":[{"role":"user","content":"read main.go"},{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"read_file","input":{"path":"main.go"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"package main"},{"type":"text","text":"summarize the file"}]}]}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, group))
	c.Request = req

	apiKey := &service.APIKey{
		ID:      8103,
		UserID:  9103,
		GroupID: &groupID,
		Status:  service.StatusActive,
		User:    &service.User{ID: 9103, Concurrency: 10, Balance: 100},
		Group:   group,
	}
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.UserID, Concurrency: 10})

	h.Messages(c)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, int32(1), upstreamHits.Load(), "Kiro account must be forwarded through KiroGatewayService")
	require.Equal(t, 1, usageRepo.snapshot().calls, "Kiro forwarding must still use GatewayService.RecordUsage")
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.Equal(t, accountID, usageRepo.snapshot().lastLog.AccountID)
	require.Equal(t, 18, usageRepo.snapshot().lastLog.TotalTokens())
	require.NotNil(t, usageRepo.snapshot().lastLog.BillingMode)
	require.Equal(t, "credit", *usageRepo.snapshot().lastLog.BillingMode)
	require.InDelta(t, 0.1, usageRepo.snapshot().lastLog.TotalCost, 1e-9)
	require.InDelta(t, 0.1, usageRepo.snapshot().lastLog.ActualCost, 1e-9)
	require.NotNil(t, usageRepo.snapshot().lastLog.AccountStatsCost)
	require.InDelta(t, 0.1, *usageRepo.snapshot().lastLog.AccountStatsCost, 1e-9)
	require.NotNil(t, usageRepo.snapshot().lastLog.UpstreamUsageQuantity)
	require.InDelta(t, 2.5, *usageRepo.snapshot().lastLog.UpstreamUsageQuantity, 1e-9)
	require.NotNil(t, usageRepo.snapshot().lastLog.UpstreamUsageUnit)
	require.Equal(t, "kiro_credit", *usageRepo.snapshot().lastLog.UpstreamUsageUnit)
	require.NotNil(t, usageRepo.snapshot().lastLog.UpstreamUsageUSDPerUnit)
	require.InDelta(t, 0.04, *usageRepo.snapshot().lastLog.UpstreamUsageUSDPerUnit, 1e-9)
	require.NotNil(t, usageRepo.snapshot().lastLog.UpstreamUsageSource)
	require.Equal(t, "metering_event", *usageRepo.snapshot().lastLog.UpstreamUsageSource)
	require.Equal(t, 0, creditFetcher.idx, "meteringEvent credit usage must not call usage-limits fallback")

	var resp struct {
		Type    string `json:"type"`
		Model   string `json:"model"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, "message", resp.Type)
	require.Equal(t, "claude-sonnet-4.6", resp.Model)
	require.Len(t, resp.Content, 1)
	require.Equal(t, "hello from kiro", resp.Content[0].Text)
}

func TestGatewayHandlerMessages_KiroMissingGatewayServiceReturnsConfigError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(6102)
	accountID := int64(7102)
	group := &service.Group{
		ID:               groupID,
		Hydrated:         true,
		Platform:         service.PlatformKiro,
		Status:           service.StatusActive,
		RateMultiplier:   1,
		SubscriptionType: service.SubscriptionTypeStandard,
	}
	account := service.Account{
		ID:          accountID,
		Name:        "kiro-missing-service",
		Platform:    service.PlatformKiro,
		Type:        service.AccountTypeOAuth,
		Concurrency: 1,
		Priority:    1,
		Status:      service.StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"access_token": "test-access-token",
			"expires_at":   time.Now().Add(time.Hour).Format(time.RFC3339),
		},
		AccountGroups: []service.AccountGroup{{AccountID: accountID, GroupID: groupID}},
		GroupIDs:      []int64{groupID},
	}

	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	usageRepo := &openAIHandlerUsageLogRepoStub{}
	h, cleanup := newGatewayHandlerForKiroTest(t, group, account, upstream.URL, usageRepo)
	defer cleanup()
	h.kiroGatewayService = nil

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	body := []byte(`{"model":"claude-sonnet-4.6","max_tokens":64,"stream":false,"messages":[{"role":"user","content":"hi"}]}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, group))
	c.Request = req

	apiKey := &service.APIKey{
		ID:      8102,
		UserID:  9102,
		GroupID: &groupID,
		Status:  service.StatusActive,
		User:    &service.User{ID: 9102, Concurrency: 10, Balance: 100},
		Group:   group,
	}
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.UserID, Concurrency: 10})

	require.NotPanics(t, func() {
		h.Messages(c)
	})

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Equal(t, int32(0), upstreamHits.Load(), "misconfigured Kiro service must not call upstream")
	require.Equal(t, 0, usageRepo.snapshot().calls, "misconfigured Kiro service must not record usage")
	var resp struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, "error", resp.Type)
	require.Equal(t, "api_error", resp.Error.Type)
	require.Contains(t, resp.Error.Message, "Kiro gateway service is not configured")
}

func TestStreamWrittenGuard_KiroPath_AbortFailoverOnSSEContentWritten(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	sizeBeforeForward := c.Writer.Size()
	_, err := c.Writer.Write([]byte(partialMessageStartSSE))
	require.NoError(t, err)
	require.NotEqual(t, sizeBeforeForward, c.Writer.Size())

	failoverErr := &service.UpstreamFailoverError{StatusCode: http.StatusTooManyRequests}
	h := &GatewayHandler{}
	h.handleFailoverExhausted(c, failoverErr, service.PlatformKiro, true)

	body := w.Body.String()
	require.Contains(t, body, "event: message_start")
	require.Contains(t, body, `"type":"error"`)
	require.Equal(t, strings.Index(body, "event: message_start"), strings.LastIndex(body, "event: message_start"))
}

func newGatewayHandlerForKiroTest(t *testing.T, group *service.Group, account service.Account, upstreamURL string, usageRepo service.UsageLogRepository, creditFetchers ...service.KiroUsageFetcher) (*GatewayHandler, func()) {
	t.Helper()
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Default.RateMultiplier = 1

	accountRepo := openAIHandlerAccountRepoStub{accounts: []service.Account{account}}
	groupRepo := &gatewayHandlerKiroGroupRepoStub{group: group}
	channelSvc := service.NewChannelService(&gatewayModelsChannelRepoStub{
		channels: []service.Channel{{
			ID:                         1,
			Name:                       "kiro-test-channel",
			Status:                     service.StatusActive,
			GroupIDs:                   []int64{group.ID},
			ApplyPricingToAccountStats: true,
		}},
		groupPlatforms: map[int64]string{group.ID: service.PlatformKiro},
	}, groupRepo, nil, nil, nil)
	billingCacheSvc := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
	var accountAcquires atomic.Int32
	concurrencyCache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			accountAcquires.Add(1)
			return true, nil
		},
	}
	concurrencySvc := service.NewConcurrencyService(concurrencyCache)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	kiroLimiter := service.NewKiroAccountFlowLimiter(repository.NewKiroAccountFlowStore(rdb), concurrencySvc)
	gatewaySvc := service.NewGatewayService(
		accountRepo,
		groupRepo,
		usageRepo,
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		nil,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheSvc,
		nil,
		nil,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		channelSvc,
		nil,
		nil,
		nil,
		kiroLimiter,
	)
	var creditFetcher service.KiroUsageFetcher
	if len(creditFetchers) > 0 {
		creditFetcher = creditFetchers[0]
	}
	kiroGatewaySvc := service.NewKiroGatewayService(service.KiroGatewayServiceDeps{
		TokenProvider: service.NewKiroTokenProvider(nil, nil),
		UsageFetcher:  creditFetcher,
		Client: kiro.NewClient(kiro.ClientOptions{
			HTTPClient: http.DefaultClient,
			Endpoints: []kiro.Endpoint{{
				Name:      "test",
				URL:       upstreamURL,
				Origin:    "AI_EDITOR",
				AmzTarget: "AmazonCodeWhispererStreamingService.GenerateAssistantResponse",
			}},
		}),
	})
	h := &GatewayHandler{
		gatewayService:           gatewaySvc,
		kiroGatewayService:       kiroGatewaySvc,
		billingCacheService:      billingCacheSvc,
		concurrencyHelper:        NewConcurrencyHelper(concurrencySvc, SSEPingFormatClaude, 0),
		maxAccountSwitches:       1,
		maxAccountSwitchesGemini: 1,
		cfg:                      cfg,
	}
	return h, func() {
		billingCacheSvc.Stop()
		require.Equal(t, int32(1), accountAcquires.Load(), "Kiro admission must acquire the account slot once")
		require.Equal(t, int32(1), atomic.LoadInt32(&concurrencyCache.releaseAccountCalled), "Kiro account slot must be released once")
	}
}

func gatewayHandlerKiroEventStream(frames ...[]byte) []byte {
	return bytes.Join(frames, nil)
}

func gatewayHandlerKiroFrame(eventType string, payload string) []byte {
	var headers bytes.Buffer
	headers.WriteByte(byte(len(":event-type")))
	headers.WriteString(":event-type")
	headers.WriteByte(7)
	_ = binary.Write(&headers, binary.BigEndian, uint16(len(eventType)))
	headers.WriteString(eventType)

	payloadBytes := []byte(payload)
	totalLength := 12 + headers.Len() + len(payloadBytes) + 4
	frame := make([]byte, totalLength)
	binary.BigEndian.PutUint32(frame[0:4], uint32(totalLength))
	binary.BigEndian.PutUint32(frame[4:8], uint32(headers.Len()))
	binary.BigEndian.PutUint32(frame[8:12], crc32.ChecksumIEEE(frame[0:8]))
	copy(frame[12:12+headers.Len()], headers.Bytes())
	copy(frame[12+headers.Len():totalLength-4], payloadBytes)
	binary.BigEndian.PutUint32(frame[totalLength-4:], crc32.ChecksumIEEE(frame[:totalLength-4]))
	return frame
}
