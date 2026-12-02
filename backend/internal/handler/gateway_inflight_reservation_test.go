package handler

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRequestMaxOutputTokens(t *testing.T) {
	require.Equal(t, 1024, requestMaxOutputTokens([]byte(`{"max_tokens":1024}`)))
	require.Equal(t, 2048, requestMaxOutputTokens([]byte(`{"max_completion_tokens":2048}`)))
	require.Equal(t, 4096, requestMaxOutputTokens([]byte(`{"max_output_tokens":4096}`)))
	require.Equal(t, 512, requestMaxOutputTokens([]byte(`{"generationConfig":{"maxOutputTokens":512}}`)))
	require.Equal(t, 0, requestMaxOutputTokens([]byte(`{"max_tokens":"x"}`)))
	require.Equal(t, 0, requestMaxOutputTokens([]byte(`{}`)))
}

type countingEstimator struct {
	calls  int
	cost   float64
	priced bool
}

func (e *countingEstimator) EstimateInflightReservation(context.Context, *service.APIKey, service.InflightEstimateRequest) (float64, bool) {
	e.calls++
	return e.cost, e.priced
}

func newInflightTestGinContext() *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	return c
}

func TestReserveInflightBalance_SkipsWhenDisabledOrSubscription(t *testing.T) {
	cfg := &config.Config{}
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	est := &countingEstimator{cost: 1, priced: true}
	apiKey := &service.APIKey{User: &service.User{ID: 1}}

	done, err := reserveInflightBalance(newInflightTestGinContext(), billing, est, apiKey, nil, tokenInflightEstimate("m", []byte(`{}`)))
	require.NoError(t, err)
	done()
	require.Equal(t, 0, est.calls, "disabled switch must not even estimate")

	cfg.Billing.InflightReservation.Enabled = true
	apiKey.Group = &service.Group{SubscriptionType: service.SubscriptionTypeSubscription}
	done, err = reserveInflightBalance(newInflightTestGinContext(), billing, est, apiKey, &service.UserSubscription{}, tokenInflightEstimate("m", []byte(`{}`)))
	require.NoError(t, err)
	done()
	require.Equal(t, 0, est.calls, "subscription mode must be unaffected")
}

func TestReserveInflightBalance_UnpricedFailOpenByDefaultFailClosedOptIn(t *testing.T) {
	cache := newHandlerInflightCache(10)
	cfg := &config.Config{}
	cfg.Billing.InflightReservation = config.InflightReservationConfig{Enabled: true, TTLSeconds: 60}
	billing := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	apiKey := &service.APIKey{User: &service.User{ID: 1}}
	est := &countingEstimator{priced: false}

	done, err := reserveInflightBalance(newInflightTestGinContext(), billing, est, apiKey, nil, tokenInflightEstimate("unknown", nil))
	require.NoError(t, err)
	done()

	cfg.Billing.InflightReservation.FailClosedOnUnpriced = true
	_, err = reserveInflightBalance(newInflightTestGinContext(), billing, est, apiKey, nil, tokenInflightEstimate("unknown", nil))
	require.ErrorIs(t, err, service.ErrInsufficientBalance)
}

type inflightEstimatorFunc func(context.Context, *service.APIKey, service.InflightEstimateRequest) (float64, bool)

func (f inflightEstimatorFunc) EstimateInflightReservation(ctx context.Context, key *service.APIKey, req service.InflightEstimateRequest) (float64, bool) {
	return f(ctx, key, req)
}

func TestBillingGroupInflightReservation_SubscriptionToBalance(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(map[bool]string{false: "reserve", true: "reject"}[reject], func(t *testing.T) {
			cache := newHandlerInflightCache(1)
			cfg := &config.Config{}
			cfg.Billing.InflightReservation = config.InflightReservationConfig{Enabled: true, TTLSeconds: 60}
			billing := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
			t.Cleanup(billing.Stop)
			first := &service.Group{ID: 1, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeSubscription}
			second := &service.Group{ID: 2, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard}
			subscription := &service.UserSubscription{ID: 1, GroupID: first.ID}
			key := &service.APIKey{User: &service.User{ID: 1}, Group: first, GroupID: &first.ID}
			originalKey := key
			c := newInflightTestGinContext()
			selections := []*service.APIKeyGroupSelection{{Group: first, Subscription: subscription}, {Group: second, SortOrder: 1}}
			c.Set(string(middleware2.ContextKeyBillingGroupCandidates), selections)
			c.Set(string(middleware2.ContextKeyBillingGroupSelection), selections[0])
			est := &countingEstimator{cost: 0.8, priced: true}
			done, err := reserveInflightBalance(c, billing, est, key, subscription, tokenInflightEstimate("m", nil))
			require.NoError(t, err)
			defer done()
			require.Equal(t, 0, est.calls)
			require.Equal(t, 0, cache.count())
			if reject {
				held, err := billing.ReserveInflight(context.Background(), key.User, second, nil, 0.8)
				require.NoError(t, err)
				defer held.HandlerDone()
			}
			validated := false
			switched := tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, &subscription, billingGroupTestUpstreamFailure(), false, false, func(next *service.APIKey, sub *service.UserSubscription) error {
				validated = true
				require.Same(t, second, next.Group)
				require.Nil(t, sub)
				return nil
			})
			require.True(t, validated)
			require.Equal(t, !reject, switched)
			require.Equal(t, 1, est.calls)
			require.Equal(t, 1, cache.count())
			if reject {
				require.Same(t, originalKey, key)
				require.Nil(t, service.InflightReservationFromContext(c.Request.Context()))
			} else {
				require.InDelta(t, 0.8, service.InflightReservationFromContext(c.Request.Context()).Amount(), 1e-9)
				done()
				require.Equal(t, 0, cache.count(), "initial subscription cleanup must release the later balance reservation")
			}
		})
	}
}

func TestBillingGroupInflightReservation_BalanceSwitchLifecycle(t *testing.T) {
	for _, target := range []string{"balance", "subscription", "free", "unpriced", "rejected"} {
		t.Run(target, func(t *testing.T) {
			cache := newHandlerInflightCache(10)
			cfg := &config.Config{}
			cfg.Billing.InflightReservation = config.InflightReservationConfig{Enabled: true, TTLSeconds: 60, FailClosedOnUnpriced: true}
			billing := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
			t.Cleanup(billing.Stop)
			first := &service.Group{ID: 1, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard}
			second := &service.Group{ID: 2, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard}
			var nextSub *service.UserSubscription
			if target == "subscription" {
				second.SubscriptionType = service.SubscriptionTypeSubscription
				nextSub = &service.UserSubscription{ID: 2, GroupID: second.ID}
			}
			key := &service.APIKey{User: &service.User{ID: 1}, Group: first, GroupID: &first.ID}
			originalKey := key
			var subscription *service.UserSubscription
			c := newInflightTestGinContext()
			selections := []*service.APIKeyGroupSelection{{Group: first}, {Group: second, Subscription: nextSub, SortOrder: 1}}
			c.Set(string(middleware2.ContextKeyBillingGroupCandidates), selections)
			c.Set(string(middleware2.ContextKeyBillingGroupSelection), selections[0])
			req := tokenInflightEstimate("m", []byte(`{"max_tokens":17}`))
			var estimatedGroups []int64
			est := inflightEstimatorFunc(func(_ context.Context, key *service.APIKey, got service.InflightEstimateRequest) (float64, bool) {
				require.Equal(t, req, got)
				estimatedGroups = append(estimatedGroups, key.Group.ID)
				if key.Group.ID == first.ID {
					return 1, true
				}
				switch target {
				case "free":
					return 0, true
				case "unpriced":
					return 0, false
				case "rejected":
					return 10, true
				default:
					return 3, true
				}
			})
			done, err := reserveInflightBalance(c, billing, est, key, nil, req)
			require.NoError(t, err)
			defer done()
			oldCtx := c.Request.Context()
			oldReservation := service.InflightReservationFromContext(oldCtx)
			oldTask, oldAbandon := wrapUsageRecordTaskContext(oldCtx, func(context.Context) {
				require.Same(t, oldReservation, service.InflightReservationFromContext(oldCtx))
			})
			defer oldAbandon()
			switched := tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, &subscription, billingGroupTestUpstreamFailure(), false, false, nil)
			require.Equal(t, target != "unpriced" && target != "rejected", switched)
			if target == "subscription" {
				require.Equal(t, []int64{1}, estimatedGroups)
			} else {
				require.Equal(t, []int64{1, 2}, estimatedGroups, "target group must be priced again")
			}
			current := service.InflightReservationFromContext(c.Request.Context())
			if target == "balance" {
				require.NotSame(t, oldReservation, current)
				require.InDelta(t, 3, current.Amount(), 1e-9)
				require.Equal(t, 2, cache.count(), "old worker keeps its own reservation")
				newCtx := c.Request.Context()
				newTask, abandon := wrapUsageRecordTaskContext(newCtx, func(context.Context) {
					require.Same(t, current, service.InflightReservationFromContext(newCtx))
				})
				defer abandon()
				done()
				require.Equal(t, 2, cache.count())
				newTask(context.Background())
			} else {
				require.Nil(t, current, "no-op and rejected targets must mask the old reservation")
				if !switched {
					require.Same(t, originalKey, key)
				}
				done()
			}
			require.Equal(t, 1, cache.count(), "handler cleanup must preserve the old worker reference")
			oldTask(context.Background())
			require.Equal(t, 0, cache.count())
			done()
		})
	}
}

func TestBillingGroupInflightReservation_ReplacesHandlerReferenceBeforeReserve(t *testing.T) {
	cache := newHandlerInflightCache(1)
	cfg := &config.Config{}
	cfg.Billing.InflightReservation = config.InflightReservationConfig{Enabled: true, TTLSeconds: 60}
	billing := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	first := &service.Group{ID: 1, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard}
	second := &service.Group{ID: 2, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard}
	third := &service.Group{ID: 3, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard}
	key := &service.APIKey{User: &service.User{ID: 1}, Group: first, GroupID: &first.ID}
	c := newInflightTestGinContext()
	selections := []*service.APIKeyGroupSelection{{Group: first}, {Group: second, SortOrder: 1}, {Group: third, SortOrder: 2}}
	c.Set(string(middleware2.ContextKeyBillingGroupCandidates), selections)
	c.Set(string(middleware2.ContextKeyBillingGroupSelection), selections[0])
	est := &countingEstimator{cost: 0.8, priced: true}
	// 自管 context 的 WebSocket 与 HTTP 共用同一个请求级生命周期。
	ctx, done, err := reserveInflightBalanceCtx(c.Request.Context(), billing, est, key, nil, tokenInflightEstimate("m", nil))
	require.NoError(t, err)
	defer done()
	c.Request = c.Request.WithContext(ctx)
	for _, group := range []*service.Group{second, third} {
		require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, billingGroupTestUpstreamFailure(), false, false, nil))
		require.Same(t, group, key.Group)
		require.Equal(t, 1, cache.count(), "a previous handler-only reservation must not block its replacement")
	}
	require.Equal(t, 3, est.calls)
	done()
	require.Equal(t, 0, cache.count())
}

// handlerInflightCache 内存版余额缓存 + 在途预留（语义同 Redis Lua）。
type handlerInflightCache struct {
	service.BillingCache
	mu      sync.Mutex
	balance float64
	res     map[string]float64
}

func newHandlerInflightCache(balance float64) *handlerInflightCache {
	return &handlerInflightCache{balance: balance, res: map[string]float64{}}
}

func (m *handlerInflightCache) GetUserBalance(context.Context, int64) (float64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.balance, nil
}

func (m *handlerInflightCache) GetUserPlatformQuotaCache(context.Context, int64, string) (*service.UserPlatformQuotaCacheEntry, bool, error) {
	return nil, false, nil
}

func (m *handlerInflightCache) ReserveInflightBalance(_ context.Context, _ int64, id string, amount, balance float64, _ time.Duration) (bool, float64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sum := 0.0
	for _, v := range m.res {
		sum += v
	}
	if len(m.res) > 0 && balance-sum < amount {
		return false, sum, nil
	}
	m.res[id] = amount
	return true, sum, nil
}

func (m *handlerInflightCache) ReleaseInflightBalance(_ context.Context, _ int64, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.res, id)
	return nil
}

func (m *handlerInflightCache) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.res)
}

func TestWrapUsageRecordTaskContext_HandsReservationToBillingTask(t *testing.T) {
	cache := newHandlerInflightCache(1)
	cfg := &config.Config{}
	cfg.Billing.InflightReservation = config.InflightReservationConfig{Enabled: true, TTLSeconds: 60}
	billing := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	apiKey := &service.APIKey{User: &service.User{ID: 5}}

	c := newInflightTestGinContext()
	done, err := reserveInflightBalance(c, billing, &countingEstimator{cost: 0.9, priced: true}, apiKey, nil, tokenInflightEstimate("m", nil))
	require.NoError(t, err)
	require.Equal(t, 1, cache.count())

	ran := false
	task, abandon := wrapUsageRecordTaskContext(c.Request.Context(), func(context.Context) { ran = true })
	done() // handler returns; billing still pending
	require.Equal(t, 1, cache.count(), "reservation held until the billing task finishes")
	task(context.Background())
	require.True(t, ran)
	require.Equal(t, 0, cache.count())
	abandon() // idempotent with the task's own done

	// Dropped task: the submitter abandons it and the reservation is released.
	c2 := newInflightTestGinContext()
	done2, err := reserveInflightBalance(c2, billing, &countingEstimator{cost: 0.9, priced: true}, apiKey, nil, tokenInflightEstimate("m", nil))
	require.NoError(t, err)
	_, abandon2 := wrapUsageRecordTaskContext(c2.Request.Context(), func(context.Context) {})
	done2()
	require.Equal(t, 1, cache.count())
	abandon2()
	require.Equal(t, 0, cache.count())
}

// 新接入的端点（独立 web_search）：在途预留超过余额时拒绝，且不残留预留。
func TestWebSearch_RejectsWhenInflightExceedsBalance(t *testing.T) {
	cache := newHandlerInflightCache(1.5)
	cfg := &config.Config{}
	cfg.Billing.InflightReservation = config.InflightReservationConfig{Enabled: true, TTLSeconds: 60}
	billingCache := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCache.Stop)
	billing := service.NewBillingService(cfg, nil)
	gw := service.NewGatewayService(
		nil, nil, nil, nil, nil, nil, nil, nil, cfg, nil, nil, billing, nil, nil,
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, service.NewModelPricingResolver(nil, billing), nil, nil, nil,
	)
	h := &GatewayHandler{gatewayService: gw, billingCacheService: billingCache}

	groupID := int64(3)
	perK := 1000.0 // $1 per search
	apiKey := &service.APIKey{
		ID: 9, User: &service.User{ID: 42, Balance: 1.5}, GroupID: &groupID,
		Group: &service.Group{ID: groupID, Platform: service.PlatformGrok, RateMultiplier: 1, SearchPricePer1k: &perK},
	}

	// Another in-flight request of this user already holds $1.
	held, err := billingCache.ReserveInflight(context.Background(), apiKey.User, apiKey.Group, nil, 1.0)
	require.NoError(t, err)
	defer held.HandlerDone()

	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/web_search", bytes.NewBufferString(`{"query":"sub2api"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("Accept-Language", "en")
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)

	h.WebSearch(c)

	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), `"type":"billing_error"`)
	require.Contains(t, w.Body.String(), "balance")
	require.Equal(t, 1, cache.count(), "rejected request must not leave a reservation behind")
}
