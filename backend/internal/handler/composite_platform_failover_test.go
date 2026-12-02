package handler

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type compositeFailoverRouteRepo struct {
	service.CompositeModelRouteRepository
	routes []service.CompositeModelRoute
}

func (r *compositeFailoverRouteRepo) ListByGroup(_ context.Context, groupID int64, _ bool) ([]service.CompositeModelRoute, error) {
	var routes []service.CompositeModelRoute
	for _, route := range r.routes {
		if route.GroupID == groupID {
			routes = append(routes, route)
		}
	}
	return routes, nil
}

func compositeFailoverRoute(id, groupID int64, endpoint, platform, model string) service.CompositeModelRoute {
	return service.CompositeModelRoute{ID: id, GroupID: groupID, PublicModel: "public-alias", MatchType: service.CompositeRouteMatchExact,
		Endpoint: endpoint, TargetPlatform: platform, UpstreamModel: model, Priority: int(id), Enabled: true}
}

func newCompositeFailoverContext(t *testing.T, endpoint string, body string) (*gin.Context, *service.CompositeRouteResolver) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set("composite_test_recorder", recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/"+endpoint+"?trace=original", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Params = gin.Params{{Key: "modelAction", Value: "/public-alias:generateContent"}}
	group := &service.Group{ID: 1, Platform: service.PlatformComposite, Status: service.StatusActive, Hydrated: true}
	key := &service.APIKey{ID: 1, Group: group, GroupID: &group.ID, User: &service.User{ID: 1, Balance: 100}}
	c.Set(string(middleware2.ContextKeyAPIKey), key)
	c.Set(string(middleware2.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: group})
	c.Set(middleware2.BillingGroupCompositeEndpointKey, endpoint)
	resolver := service.NewCompositeRouteResolver(&compositeFailoverRouteRepo{routes: []service.CompositeModelRoute{
		compositeFailoverRoute(1, 1, endpoint, service.PlatformOpenAI, "gpt-first"),
		compositeFailoverRoute(2, 1, endpoint, service.PlatformAnthropic, "claude-second"),
	}})
	c.Set(middleware2.BillingGroupCompositeResolverKey, resolver)
	CaptureCompositePlatformRequest(c, endpoint, "public-alias", []byte(body))
	return c, resolver
}

func TestCompositePlatformDispatcherRebuildsOriginalInputAfterDefers(t *testing.T) {
	for _, endpoint := range []string{service.CompositeRouteEndpointMessages, service.CompositeRouteEndpointChatCompletions, service.CompositeRouteEndpointResponses} {
		t.Run(endpoint, func(t *testing.T) {
			body := `{"model":"public-alias","input":"original","max_tokens":7}`
			c, resolver := newCompositeFailoverContext(t, endpoint, body)
			c.Header("X-Request-Baseline", "keep")
			var events []string
			var models, platforms []string
			frozen := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
				wire, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				model := gjson.GetBytes(wire, "model").String()
				models = append(models, model)
				platforms = append(platforms, effectiveAPIKeyPlatformForContext(c))
				events = append(events, "enter:"+model)
				defer func() { events = append(events, "release:"+model) }()
				if len(models) == 1 {
					require.True(t, service.HasCompositeRequestAdmissionScope(c.Request.Context()))
					require.Equal(t, frozen, service.CompositeRequestFrozenPricingTime(c.Request.Context(), frozen))
					c.Set("parsed_request", "old")
					c.Set("queue_notifier", "old")
					c.Set("ops_test_diagnostic", "keep")
					c.Header("X-Attempt", "old")
					c.Status(http.StatusBadGateway)
					c.Request.Header.Set("X-Upstream-Only", "old")
					c.Request.URL.RawQuery = "old=1"
					c.Params[0].Value = "mutated"
					c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.PrefetchedStickyAccountID, int64(9)))
					require.True(t, tryYieldCompositePlatform(c, service.ErrNoAvailableAccounts, false, false, false))
					return
				}
				require.Equal(t, []string{"enter:gpt-first", "release:gpt-first", "enter:claude-second"}, events)
				require.Equal(t, "original", gjson.GetBytes(wire, "input").String())
				require.Equal(t, "trace=original", c.Request.URL.RawQuery)
				require.Equal(t, "/public-alias:generateContent", c.Param("modelAction"))
				require.Empty(t, c.Request.Header.Get("X-Upstream-Only"))
				require.Empty(t, c.Writer.Header().Get("X-Attempt"))
				require.Equal(t, "keep", c.Writer.Header().Get("X-Request-Baseline"))
				require.Equal(t, http.StatusOK, c.Writer.Status())
				require.Nil(t, c.Request.Context().Value(ctxkey.PrefetchedStickyAccountID))
				_, parsed := c.Get("parsed_request")
				require.False(t, parsed)
				_, queued := c.Get("queue_notifier")
				require.False(t, queued)
				require.Equal(t, "keep", c.GetString("ops_test_diagnostic"))
				require.Equal(t, frozen, service.CompositeRequestFrozenPricingTime(c.Request.Context(), frozen.Add(time.Hour)))
				require.Equal(t, service.PlatformAnthropic, c.GetString("billing_group_dispatch_platform"))
				require.False(t, tryYieldCompositePlatform(c, service.ErrNoAvailableAccounts, false, false, false))
				c.JSON(http.StatusOK, gin.H{"ok": true})
			})
			require.Equal(t, []string{"gpt-first", "claude-second"}, models)
			require.Equal(t, []string{service.PlatformOpenAI, service.PlatformAnthropic}, platforms)
			require.Len(t, events, 4)
		})
	}
}

func TestCompositePlatformDispatcherAdaptsClaude55Thinking(t *testing.T) {
	for _, tc := range []struct {
		name     string
		thinking string
		models   []string
		want     []string
	}{
		{name: "first opus", thinking: `{"type":"enabled","budget_tokens":4096}`, models: []string{"claude-opus-5-5"}, want: []string{"adaptive"}},
		{name: "later opus", thinking: `{"type":"enabled","budget_tokens":4096}`, models: []string{"claude-sonnet-4-5", "claude-opus-5-5"}, want: []string{"enabled", "adaptive"}},
		{name: "first sonnet", thinking: `{"type":"disabled"}`, models: []string{"claude-sonnet-5-5"}, want: []string{"between_tools"}},
		{name: "later sonnet", thinking: `{"type":"disabled"}`, models: []string{"claude-sonnet-4-5", "claude-sonnet-5-5"}, want: []string{"disabled", "between_tools"}},
		{name: "opus to legacy restores budget", thinking: `{"type":"enabled","budget_tokens":4096}`, models: []string{"claude-opus-5-5", "claude-sonnet-4-5"}, want: []string{"adaptive", "enabled"}},
		{name: "sonnet to legacy restores disabled", thinking: `{"type":"disabled"}`, models: []string{"claude-sonnet-5-5", "claude-sonnet-4-5"}, want: []string{"between_tools", "disabled"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"model":"public-alias","max_tokens":8192,"thinking":` + tc.thinking + `,"messages":[{"role":"user","content":"original"}]}`
			c, _ := newCompositeFailoverContext(t, service.CompositeRouteEndpointMessages, body)
			var routes []service.CompositeModelRoute
			for i, model := range tc.models {
				routes = append(routes, compositeFailoverRoute(int64(i+1), 1, service.CompositeRouteEndpointMessages, service.PlatformAnthropic, model))
			}
			resolver := service.NewCompositeRouteResolver(&compositeFailoverRouteRepo{routes: routes})
			calls := 0
			DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
				i := calls
				calls++
				wire, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				require.Equal(t, tc.models[i], gjson.GetBytes(wire, "model").String())
				require.Equal(t, tc.want[i], gjson.GetBytes(wire, "thinking.type").String())
				require.Equal(t, "original", gjson.GetBytes(wire, "messages.0.content").String())
				budget := gjson.GetBytes(wire, "thinking.budget_tokens")
				if tc.want[i] == "enabled" {
					require.Equal(t, int64(4096), budget.Int())
				} else {
					require.False(t, budget.Exists())
				}
				if calls < len(tc.models) {
					require.True(t, tryYieldCompositePlatform(c, service.ErrNoAvailableAccounts, false, false, false))
					return
				}
				c.Status(http.StatusNoContent)
			})
			require.Equal(t, len(tc.models), calls)
			require.Equal(t, http.StatusNoContent, c.Writer.Status())
			require.JSONEq(t, body, string(compositePlatformState(c).body), "all candidates use unchanged client input")
		})
	}
}

func TestCompositePlatformDispatcherStopsOnModelRewriteError(t *testing.T) {
	for _, retry := range []bool{false, true} {
		t.Run(map[bool]string{false: "first candidate", true: "later candidate"}[retry], func(t *testing.T) {
			c, _ := newCompositeFailoverContext(t, service.CompositeRouteEndpointMessages, `[]`)
			routes := []service.CompositeModelRoute{compositeFailoverRoute(2, 1, service.CompositeRouteEndpointMessages, service.PlatformAnthropic, "claude-opus-5-5")}
			if retry {
				routes = append(routes, compositeFailoverRoute(1, 1, service.CompositeRouteEndpointMessages, service.PlatformAnthropic, "public-alias"))
			}
			resolver := service.NewCompositeRouteResolver(&compositeFailoverRouteRepo{routes: routes})
			calls := 0
			DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
				calls++
				require.True(t, tryYieldCompositePlatform(c, service.ErrNoAvailableAccounts, false, false, false))
			})
			wantCalls := 0
			if retry {
				wantCalls = 1
			}
			require.Equal(t, wantCalls, calls)
			require.True(t, c.IsAborted())
			require.Equal(t, http.StatusInternalServerError, c.Writer.Status())
			value, _ := c.Get("composite_test_recorder")
			require.Contains(t, value.(*httptest.ResponseRecorder).Body.String(), "Failed to apply composite model route")
		})
	}
}

func TestCompositePlatformYieldRequiresCurrentRetryableFailureAndSafeResponse(t *testing.T) {
	tests := []struct {
		name                    string
		body                    string
		failure                 error
		stream, forced, partial bool
		mutate                  func(*gin.Context)
	}{
		{name: "internal error", failure: errors.New("internal")},
		{name: "nil error"},
		{name: "account stop", failure: &service.UpstreamFailoverError{Origin: service.GatewayFailureOriginUpstream, NextAccountAction: service.NextAccountStop}},
		{name: "canceled error", failure: context.Canceled},
		{name: "stream", failure: service.ErrNoAvailableAccounts, stream: true},
		{name: "forced account", failure: service.ErrNoAvailableAccounts, forced: true},
		{name: "partial usage", failure: service.ErrNoAvailableAccounts, partial: true},
		{name: "written", failure: service.ErrNoAvailableAccounts, mutate: func(c *gin.Context) { _, _ = c.Writer.Write([]byte("data: keepalive\n\n")) }},
		{name: "aborted", failure: service.ErrNoAvailableAccounts, mutate: func(c *gin.Context) { c.Abort() }},
		{name: "context canceled", failure: service.ErrNoAvailableAccounts, mutate: func(c *gin.Context) {
			ctx, cancel := context.WithCancel(c.Request.Context())
			cancel()
			c.Request = c.Request.WithContext(ctx)
		}},
		{name: "continuation", body: `{"model":"public-alias","previous_response_id":"resp_1"}`, failure: service.ErrNoAvailableAccounts},
		{name: "cached resource", body: `{"model":"public-alias","cachedContent":"cachedContents/1"}`, failure: service.ErrNoAvailableAccounts},
		{name: "image tool", body: `{"model":"public-alias","tools":[{"type":"image_generation"}]}`, failure: service.ErrNoAvailableAccounts},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := tt.body
			if body == "" {
				body = `{"model":"public-alias"}`
			}
			c, resolver := newCompositeFailoverContext(t, service.CompositeRouteEndpointResponses, body)
			calls := 0
			DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
				calls++
				if tt.mutate != nil {
					tt.mutate(c)
				}
				require.False(t, tryYieldCompositePlatform(c, tt.failure, tt.stream, tt.forced, tt.partial))
				require.False(t, compositePlatformYieldPending(c))
			})
			require.Equal(t, 1, calls)
		})
	}
}

func TestCompositePlatformDispatcherStopsWhenDeferCommitsOrCancels(t *testing.T) {
	for _, commit := range []bool{false, true} {
		t.Run(map[bool]string{false: "cancel", true: "keepalive"}[commit], func(t *testing.T) {
			c, resolver := newCompositeFailoverContext(t, service.CompositeRouteEndpointResponses, `{"model":"public-alias"}`)
			calls := 0
			DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
				calls++
				defer func() {
					if commit {
						_, _ = c.Writer.Write([]byte(": ping\n\n"))
						c.Writer.Flush()
					} else {
						ctx, cancel := context.WithCancel(c.Request.Context())
						cancel()
						c.Request = c.Request.WithContext(ctx)
					}
				}()
				require.True(t, tryYieldCompositePlatform(c, service.ErrNoAvailableAccounts, false, false, false))
			})
			require.Equal(t, 1, calls)
			value, _ := c.Get("composite_test_recorder")
			wire := value.(*httptest.ResponseRecorder).Body.String()
			if commit {
				require.Contains(t, wire, "event: response.failed")
				require.Contains(t, wire, "No available accounts")
			} else {
				require.Empty(t, wire)
			}
		})
	}
}

func TestCompositePlatformLegacyTypedRetryStaysInsideBillingGroup(t *testing.T) {
	c, resolver := newCompositeFailoverContext(t, service.CompositeRouteEndpointResponses, `{"model":"public-alias"}`)
	key, _ := middleware2.GetAPIKeyFromContext(c)
	second := &service.Group{ID: 2, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true}
	selections := []*service.APIKeyGroupSelection{{Group: key.Group}, {Group: second, SortOrder: 1}}
	c.Set(string(middleware2.ContextKeyBillingGroupSelection), selections[0])
	c.Set(string(middleware2.ContextKeyBillingGroupCandidates), selections)
	legacy := &service.UpstreamFailoverError{StatusCode: http.StatusBadGateway}
	c.Set(billingGroupUpstreamFailureKey, billingGroupTestUpstreamFailure())
	c.Set(billingGroupUseUpstreamFailureKey, true)
	calls := 0
	DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
		calls++
		if calls == 1 {
			require.False(t, tryYieldCompositePlatform(c, errors.New("current internal failure"), false, false, false), "retained upstream evidence cannot authorize the current failure")
			require.True(t, tryYieldCompositePlatform(c, legacy, false, false, false))
			require.Same(t, legacy, compositePlatformState(c).pending.cause)
			return
		}
		require.False(t, tryYieldCompositePlatform(c, legacy, false, false, false), "each candidate is attempted once")
		require.False(t, tryAdvanceAPIKeyToNextBillingGroup(c, &key, nil, legacy, false, false), "legacy retry authority does not cross billing groups")
		require.Equal(t, int64(1), key.Group.ID)
		c.Status(http.StatusNoContent)
	})
	require.Equal(t, 2, calls)
}

func TestCompositePlatformCaptureKeepsConcreteAndForcedRoutesUnchanged(t *testing.T) {
	c, resolver := newCompositeFailoverContext(t, service.CompositeRouteEndpointResponses, `{"model":"public-alias"}`)
	key, _ := middleware2.GetAPIKeyFromContext(c)
	key.Group.Platform = service.PlatformOpenAI
	DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
		require.False(t, service.HasCompositeRequestAdmissionScope(c.Request.Context()))
		require.False(t, tryYieldCompositePlatform(c, service.ErrNoAvailableAccounts, false, false, false))
	})
	for _, contextOnly := range []bool{false, true} {
		forced, _ := gin.CreateTestContext(httptest.NewRecorder())
		forced.Request = httptest.NewRequest(http.MethodPost, "/antigravity/v1/messages", nil)
		if contextOnly {
			forced.Request = forced.Request.WithContext(context.WithValue(forced.Request.Context(), ctxkey.ForcePlatform, service.PlatformAntigravity))
		} else {
			forced.Set(string(middleware2.ContextKeyForcePlatform), service.PlatformAntigravity)
		}
		CaptureCompositePlatformRequest(forced, service.CompositeRouteEndpointMessages, "public-alias", nil)
		require.Nil(t, compositePlatformState(forced))
	}
}

func TestCompositePlatformGroupRebindUsesOriginalModelAndReleasesOldReservation(t *testing.T) {
	c, _, key := newBillingGroupFailoverTestContext(t)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"public-alias","max_tokens":7}`))
	c.Request.Header.Set("Content-Type", "application/json")
	selections, _ := middleware2.GetBillingGroupCandidatesFromContext(c)
	selections[0].Group.Platform = service.PlatformOpenAI
	selections[1].Group.Platform = service.PlatformComposite
	resolver := service.NewCompositeRouteResolver(&compositeFailoverRouteRepo{routes: []service.CompositeModelRoute{
		compositeFailoverRoute(1, 2, service.CompositeRouteEndpointMessages, service.PlatformAnthropic, "claude-new-group"),
	}})
	c.Set(middleware2.BillingGroupCompositeResolverKey, resolver)
	c.Set(middleware2.BillingGroupCompositeEndpointKey, service.CompositeRouteEndpointMessages)
	_, captured := middleware2.CaptureBillingGroupRequestModels(c)
	require.True(t, captured)
	CaptureCompositePlatformRequest(c, service.CompositeRouteEndpointMessages, "public-alias", []byte(`{"model":"public-alias","max_tokens":7}`))
	cache := newHandlerInflightCache(10)
	cfg := &config.Config{}
	cfg.Billing.InflightReservation = config.InflightReservationConfig{Enabled: true, TTLSeconds: 60}
	billing := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	var models []string
	estimator := inflightEstimatorFunc(func(_ context.Context, _ *service.APIKey, req service.InflightEstimateRequest) (float64, bool) {
		models = append(models, req.Model)
		return 1, true
	})
	calls := 0
	var originalPricingAt time.Time
	DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
		calls++
		pricingCtx, pricingAt := service.WithGatewayTokenRequestPricing(c.Request.Context())
		c.Request = c.Request.WithContext(pricingCtx)
		if calls == 1 {
			originalPricingAt = pricingAt
		} else {
			require.Equal(t, originalPricingAt, pricingAt, "concrete -> Composite preserves the first pricing instant")
		}
		body, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		model := gjson.GetBytes(body, "model").String()
		current, _ := middleware2.GetAPIKeyFromContext(c)
		if calls == 2 {
			require.Equal(t, 0, cache.count(), "old handler reservation must be released before re-entry")
		}
		done, err := reserveInflightBalance(c, billing, estimator, current, nil, tokenInflightEstimate(model, body))
		require.NoError(t, err)
		defer done()
		if calls == 1 {
			require.False(t, service.HasCompositeRequestAdmissionScope(c.Request.Context()))
			require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, service.ErrNoAvailableAccounts, false, false, func(next *service.APIKey, _ *service.UserSubscription) error {
				require.Equal(t, int64(2), next.Group.ID)
				require.True(t, service.HasCompositeRequestAdmissionScope(c.Request.Context()))
				return nil
			}))
			require.True(t, compositePlatformYieldPending(c))
			require.Len(t, models, 1, "validation must not reserve the new selection with the old estimate")
			return
		}
		require.Equal(t, int64(2), current.Group.ID)
		require.Equal(t, "claude-new-group", model)
		require.Equal(t, service.PlatformAnthropic, c.GetString("billing_group_dispatch_platform"))
		c.Status(http.StatusNoContent)
	})
	require.Equal(t, 2, calls)
	require.Equal(t, []string{"public-alias", "claude-new-group"}, models)
	require.Equal(t, 0, cache.count())
}

func TestCompositePlatformConcreteKiroMessagesRebindRunsAfterRelease(t *testing.T) {
	for _, first := range []string{service.PlatformKiro, service.PlatformOpenAI} {
		t.Run(first, func(t *testing.T) {
			c, _, key := newBillingGroupFailoverTestContext(t)
			body := `{"model":"claude-sonnet-4.6","max_tokens":7,"system":"keep system","messages":[{"role":"user","content":"hi"}]}`
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			selections, _ := middleware2.GetBillingGroupCandidatesFromContext(c)
			selections[0].Group.Platform = first
			second := service.PlatformOpenAI
			if first == service.PlatformOpenAI {
				second = service.PlatformKiro
			}
			selections[1].Group.Platform = second
			selections[2].Group.Platform = second
			_, captured := middleware2.CaptureBillingGroupRequestModels(c)
			require.True(t, captured)
			CaptureCompositePlatformRequest(c, service.CompositeRouteEndpointMessages, "claude-sonnet-4.6", []byte(body))
			var events []string
			DispatchCompositePlatform(c, nil, func(c *gin.Context) {
				platform := effectiveAPIKeyPlatformForContext(c)
				events = append(events, "enter:"+platform)
				defer func() { events = append(events, "release:"+platform) }()
				wire, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				require.JSONEq(t, body, string(wire))
				if platform == first {
					require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, service.ErrNoAvailableAccounts, false, false, func(next *service.APIKey, _ *service.UserSubscription) error {
						if next.Group.ID == 2 {
							return service.ErrGroupRPMExceeded
						}
						return nil
					}))
					require.True(t, compositePlatformYieldPending(c))
					return
				}
				require.Equal(t, []string{"enter:" + first, "release:" + first, "enter:" + second}, events)
				require.Equal(t, int64(3), key.Group.ID)
				c.Status(http.StatusNoContent)
			})
			require.Equal(t, []string{"enter:" + first, "release:" + first, "enter:" + second, "release:" + second}, events)
		})
	}
}

func TestCompositePlatformCompactGroupRebindUsesSafeScope(t *testing.T) {
	for _, path := range []string{"/v1/responses/compact", "/responses/compact", "/backend-api/codex/responses/compact"} {
		for _, initiallyComposite := range []bool{false, true} {
			name := path + map[bool]string{false: "/concrete", true: "/mapped-composite"}[initiallyComposite]
			t.Run(name, func(t *testing.T) {
				c, _, key := newBillingGroupFailoverTestContext(t)
				body := `{"model":"public-alias","input":"original compact input"}`
				c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				c.Request.Header.Set("Content-Type", "application/json")
				selections, _ := middleware2.GetBillingGroupCandidatesFromContext(c)
				if initiallyComposite {
					selections[0].Group.Platform = service.PlatformComposite
				}
				selections[1].Group.Platform = service.PlatformComposite
				resolver := service.NewCompositeRouteResolver(&compositeFailoverRouteRepo{routes: []service.CompositeModelRoute{
					compositeFailoverRoute(1, 1, service.CompositeRouteEndpointResponses, service.PlatformOpenAI, "gpt-first-compact"),
					compositeFailoverRoute(2, 2, service.CompositeRouteEndpointResponses, service.PlatformAnthropic, "claude-second-compact"),
				}})
				c.Set(middleware2.BillingGroupCompositeResolverKey, resolver)
				c.Set(middleware2.BillingGroupCompositeEndpointKey, service.CompositeRouteEndpointResponses)
				_, captured := middleware2.CaptureBillingGroupRequestModels(c)
				require.True(t, captured)
				require.False(t, billingGroupCanRebindRequestModel(c), "compact keeps the legacy boundary without the dispatcher scope")
				CaptureCompositePlatformRequest(c, service.CompositeRouteEndpointResponses, "public-alias", []byte(body))
				var models, events []string
				DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
					wire, err := io.ReadAll(c.Request.Body)
					require.NoError(t, err)
					model := gjson.GetBytes(wire, "model").String()
					models = append(models, model)
					events = append(events, "enter:"+model)
					defer func() { events = append(events, "release:"+model) }()
					require.True(t, billingGroupCanRebindRequestModel(c))
					if len(models) == 1 {
						require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, service.ErrNoAvailableAccounts, false, false, func(next *service.APIKey, _ *service.UserSubscription) error {
							require.Equal(t, int64(2), next.Group.ID)
							return nil
						}))
						require.True(t, compositePlatformYieldPending(c))
						return
					}
					require.Len(t, events, 3, "the first handler defer finishes before compact re-entry")
					require.Equal(t, "claude-second-compact", model)
					require.Equal(t, "original compact input", gjson.GetBytes(wire, "input").String())
					require.Equal(t, path, c.Request.URL.Path)
					require.Equal(t, service.PlatformAnthropic, c.GetString("billing_group_dispatch_platform"))
					c.Status(http.StatusNoContent)
				})
				firstModel := "public-alias"
				if initiallyComposite {
					firstModel = "gpt-first-compact"
				}
				require.Equal(t, []string{firstModel, "claude-second-compact"}, models)
			})
		}
	}
}

func TestCompositePlatformPureGeminiThoughtSignatureIsBound(t *testing.T) {
	for _, field := range []string{"thoughtSignature", "thought_signature"} {
		t.Run(field, func(t *testing.T) {
			body := `{"contents":[{"role":"model","parts":[{"text":"prior thought","` + field + `":"account-bound-signature"}]},{"role":"user","parts":[{"text":"continue"}]}]}`
			c, _ := newCompositeFailoverContext(t, service.CompositeRouteEndpointGemini, body)
			resolver := service.NewCompositeRouteResolver(&compositeFailoverRouteRepo{routes: []service.CompositeModelRoute{
				compositeFailoverRoute(1, 1, service.CompositeRouteEndpointGemini, service.PlatformGemini, "gemini-first"),
				compositeFailoverRoute(2, 1, service.CompositeRouteEndpointGemini, service.PlatformAntigravity, "gemini-second"),
			}})
			calls := 0
			DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
				calls++
				require.Len(t, compositePlatformState(c).scope.candidates, 2, "a real next platform exists")
				require.True(t, compositePlatformState(c).bound)
				require.False(t, tryYieldCompositePlatform(c, service.ErrNoAvailableAccounts, false, false, false))
				require.False(t, compositePlatformYieldPending(c))
				wire, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				require.JSONEq(t, body, string(wire), "binding detection does not strip the signature")
				c.Status(http.StatusNoContent)
			})
			require.Equal(t, 1, calls)
		})
	}
	for _, body := range []string{
		`{"contents":[{"parts":[{"text":"ordinary"}]}]}`,
		`{"contents":[{"parts":[{"thoughtSignature":" "},{"thought_signature":null}]}]}`,
	} {
		require.False(t, compositePlatformBoundRequest([]byte(body)), "empty signatures do not bind an otherwise ordinary Gemini request")
	}
}

func TestCompositePlatformGroupValidationRollbackRestoresScope(t *testing.T) {
	c, resolver := newCompositeFailoverContext(t, service.CompositeRouteEndpointResponses, `{"model":"public-alias"}`)
	key, _ := middleware2.GetAPIKeyFromContext(c)
	second := &service.Group{ID: 2, Status: service.StatusActive, Hydrated: true, Platform: service.PlatformAnthropic}
	selections := []*service.APIKeyGroupSelection{{Group: key.Group}, {Group: second, SortOrder: 1}}
	c.Set(string(middleware2.ContextKeyBillingGroupSelection), selections[0])
	c.Set(string(middleware2.ContextKeyBillingGroupCandidates), selections)
	_, captured := middleware2.CaptureBillingGroupRequestModels(c)
	require.True(t, captured)
	failure := errors.New("validation dependency unavailable")
	DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
		state := compositePlatformState(c)
		originalScope, originalRequest, originalKey := state.scope, c.Request, key
		require.True(t, billingGroupCanRebindRequestModel(c))
		require.False(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, service.ErrNoAvailableAccounts, false, false, func(*service.APIKey, *service.UserSubscription) error { return failure }))
		require.Same(t, originalKey, key)
		require.Same(t, originalScope, state.scope)
		require.Same(t, originalRequest, c.Request)
		require.False(t, compositePlatformYieldPending(c))
		require.Equal(t, service.PlatformOpenAI, c.GetString("billing_group_dispatch_platform"))
	})
}
