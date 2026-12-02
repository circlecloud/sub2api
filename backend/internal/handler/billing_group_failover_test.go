package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func billingGroupTestUpstreamFailure() *service.UpstreamFailoverError {
	return &service.UpstreamFailoverError{Origin: service.GatewayFailureOriginUpstream, StatusCode: 502}
}

func newBillingGroupFailoverTestContext(t *testing.T) (*gin.Context, *httptest.ResponseRecorder, *service.APIKey) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	groups := []*service.Group{
		{ID: 1, Name: "first", Status: service.StatusActive, Hydrated: true, Platform: service.PlatformOpenAI},
		{ID: 2, Name: "second", Status: service.StatusActive, Hydrated: true, Platform: service.PlatformOpenAI},
		{ID: 3, Name: "third", Status: service.StatusActive, Hydrated: true, Platform: service.PlatformOpenAI},
	}
	key := &service.APIKey{ID: 1, User: &service.User{ID: 1, Balance: 100, Concurrency: 1}, Group: groups[0], GroupID: &groups[0].ID, GroupRoute: &service.APIKeyGroupRoute{Groups: groups}}
	selections := []*service.APIKeyGroupSelection{{Group: groups[0]}, {Group: groups[1], SortOrder: 1}, {Group: groups[2], SortOrder: 2}}
	state := service.NewAPIKeyGroupRouteState(groups)
	for i, selection := range selections {
		state.SetSelectionAt(i, selection)
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), key)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 1, Concurrency: 1})
	c.Set(string(middleware2.ContextKeyBillingGroupSelection), selections[0])
	c.Set(string(middleware2.ContextKeyBillingGroupCandidates), selections)
	c.Set(string(middleware2.ContextKeyBillingGroupRouteState), state)
	return c, recorder, key
}

func TestBillingGroupFailoverDoesNotBlindlyReplayAcrossProtocolHandlers(t *testing.T) {
	c, _, key := newBillingGroupFailoverTestContext(t)
	candidates, _ := middleware2.GetBillingGroupCandidatesFromContext(c)
	candidates[1].Group.Platform = service.PlatformAnthropic
	var checked []int64
	require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, service.ErrNoAvailableAccounts, false, false, func(next *service.APIKey, _ *service.UserSubscription) error {
		checked = append(checked, next.Group.ID)
		return nil
	}))
	require.Equal(t, []int64{3}, checked)
	state, _ := middleware2.GetBillingGroupRouteStateFromContext(c)
	require.True(t, state.Statuses[1].PreselectedBypass)
	require.Nil(t, state.Statuses[1].Failure)
	require.Len(t, state.PublicFailures(), 1)
}

func TestBillingGroupCompositeFailoverResolvesActualEndpointAndOriginalModel(t *testing.T) {
	c, _, key := newBillingGroupFailoverTestContext(t)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"public-alias"}`))
	_, done := middleware2.CaptureBillingGroupRequestModels(c)
	require.True(t, done)
	candidates, _ := middleware2.GetBillingGroupCandidatesFromContext(c)
	candidates[1].Group.Platform = service.PlatformComposite
	candidates[1].Group.Name = "Composite实际名称"
	resolver := service.NewCompositeRouteResolver(&compositeWSRouteRepo{routes: []service.CompositeModelRoute{{
		GroupID: 2, PublicModel: "public-alias", MatchType: service.CompositeRouteMatchExact, TargetPlatform: service.PlatformAnthropic,
		Endpoint: service.CompositeRouteEndpointEmbeddings, UpstreamModel: "mapped-internal-model", Enabled: true,
	}}})
	c.Set(middleware2.BillingGroupCompositeResolverKey, resolver)
	c.Set(middleware2.BillingGroupCompositeEndpointKey, service.CompositeRouteEndpointEmbeddings)
	var checked []int64
	require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, service.ErrNoAvailableAccounts, false, false, func(next *service.APIKey, _ *service.UserSubscription) error {
		checked = append(checked, next.Group.ID)
		return nil
	}))
	require.Equal(t, []int64{3}, checked)
	state, _ := middleware2.GetBillingGroupRouteStateFromContext(c)
	require.Len(t, state.PublicFailures(), 2)
	require.Equal(t, "不支持当前接口", state.PublicFailures()[1].Message)
	require.Equal(t, service.GroupFailureCodeRequestNotSupported, state.PublicFailures()[1].Code)
	require.False(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, service.ErrNoAvailableAccounts, false, false, nil))
	_, message, _, complete := multiGroupRouteUnavailableDetails(c)
	require.True(t, complete)
	require.Contains(t, message, "模型 public-alias 无可用分组")
	require.Contains(t, message, "分组 Composite实际名称(#2) 不支持当前接口")
	require.NotContains(t, message, "mapped-internal-model")
}

func TestBillingGroupCompositeAmbiguityRetainsLocalTerminationAndUnknownBypass(t *testing.T) {
	for _, oauth := range []bool{false, true} {
		t.Run(map[bool]string{false: "unknown ownership", true: "OAuth ownership ambiguity"}[oauth], func(t *testing.T) {
			c, recorder, key := newBillingGroupFailoverTestContext(t)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-5.4"}`))
			_, done := middleware2.CaptureBillingGroupRequestModels(c)
			require.True(t, done)
			candidates, _ := middleware2.GetBillingGroupCandidatesFromContext(c)
			candidates[1].Group.Platform = service.PlatformComposite
			resolver := service.NewCompositeRouteResolver(nil)
			resolver.SetModelOwnershipResolver(func(context.Context, int64, string) (service.CompositeModelOwnership, error) {
				return service.CompositeModelOwnership{Ambiguous: true, OpenAIGatewayOAuthClaimed: oauth}, nil
			})
			c.Set(middleware2.BillingGroupCompositeResolverKey, resolver)
			switched := tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, service.ErrNoAvailableAccounts, false, false, nil)
			state, _ := middleware2.GetBillingGroupRouteStateFromContext(c)
			require.Nil(t, state.Statuses[1].Failure)
			if oauth {
				require.False(t, switched)
				require.NotNil(t, billingGroupValidationFailure(c))
				require.True(t, (&OpenAIGatewayHandler{}).handleOpenAIMultiGroupRouteUnavailable(c, false))
				require.Equal(t, http.StatusBadRequest, recorder.Code)
				require.Contains(t, recorder.Body.String(), "configure an explicit composite route")
				require.NotContains(t, recorder.Body.String(), "multi_group_route_unavailable")
			} else {
				require.True(t, switched)
				require.Equal(t, int64(3), key.Group.ID)
				require.True(t, state.Statuses[1].PreselectedBypass)
				require.Nil(t, billingGroupValidationFailure(c))
			}
		})
	}
}

func TestBillingGroupCompositeResolutionErrorStopsWithoutInventingFailure(t *testing.T) {
	c, recorder, key := newBillingGroupFailoverTestContext(t)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"public-alias"}`))
	_, done := middleware2.CaptureBillingGroupRequestModels(c)
	require.True(t, done)
	candidates, _ := middleware2.GetBillingGroupCandidatesFromContext(c)
	candidates[1].Group.Platform = service.PlatformComposite
	resolverErr := errors.New("route repository unavailable")
	c.Set(middleware2.BillingGroupCompositeResolverKey, service.NewCompositeRouteResolver(&compositeWSRouteRepo{err: resolverErr}))
	require.False(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, service.ErrNoAvailableAccounts, false, false, nil))
	require.ErrorIs(t, billingGroupValidationFailure(c), resolverErr)
	state, _ := middleware2.GetBillingGroupRouteStateFromContext(c)
	require.Nil(t, state.Statuses[1].Failure)
	require.Nil(t, state.Statuses[2].Failure)
	require.False(t, state.Complete())
	require.True(t, (&OpenAIGatewayHandler{}).handleOpenAIMultiGroupRouteUnavailable(c, false))
	require.Equal(t, http.StatusInternalServerError, recorder.Code)
	require.Contains(t, recorder.Body.String(), "Failed to resolve composite model route")
}

func TestBillingGroupFailoverDistinguishesQualificationAndRequestFailures(t *testing.T) {
	for _, tc := range []struct {
		name          string
		failure       error
		streamStarted bool
		forced        bool
		cancel        bool
		wantSwitch    bool
	}{
		{name: "upstream", failure: billingGroupTestUpstreamFailure(), wantSwitch: true},
		{name: "ordinary local", failure: errors.New("request validation failed")},
		{name: "no accounts", failure: service.ErrNoAvailableAccounts, wantSwitch: true},
		{name: "no compact accounts", failure: service.ErrNoAvailableCompactAccounts, wantSwitch: true},
		{name: "model unsupported", failure: &service.OpenAIAccountSelectionError{Reason: service.OpenAISelectionFailureReasonModelUnsupported, Cause: service.ErrNoAvailableAccounts}, wantSwitch: true},
		{name: "current channel model restriction", failure: service.NewChannelModelRestrictionError(1, "first", "model", "model"), wantSwitch: true},
		{name: "other group channel restriction", failure: service.NewChannelModelRestrictionError(2, "second", "model", "model")},
		{name: "endpoint incompatible", failure: &service.OpenAIAccountSelectionError{Reason: service.OpenAISelectionFailureReasonEndpointIncompatible, Cause: service.ErrNoAvailableAccounts}, wantSwitch: true},
		{name: "image capability mismatch", failure: &service.OpenAIAccountSelectionError{Reason: service.OpenAISelectionFailureReasonImageCapabilityMismatch, Cause: service.ErrNoAvailableAccounts}, wantSwitch: true},
		{name: "unknown selection reason", failure: &service.OpenAIAccountSelectionError{Reason: "concurrency_backend_error", Cause: service.ErrNoAvailableAccounts}},
		{name: "joined local failure", failure: errors.Join(service.ErrNoAvailableAccounts, errors.New("account binding unavailable"))},
		{name: "group request not supported", failure: service.ErrGroupRequestNotSupported, wantSwitch: true},
		{name: "global api key window", failure: service.ErrAPIKeyRateLimit1dExceeded},
		{name: "global user rpm", failure: service.ErrUserRPMExceeded},
		{name: "billing backend unavailable", failure: service.ErrBillingServiceUnavailable},
		{name: "invalid api key", failure: errors.New("invalid API key")},
		{name: "local forward wrapping no accounts", failure: &service.UpstreamFailoverError{Origin: service.GatewayFailureOriginLocal, Cause: service.ErrNoAvailableAccounts}},
		{name: "nil failure"},
		{name: "routing canceled request", failure: service.ErrNoAvailableAccounts, cancel: true},
		{name: "routing stream written", failure: service.ErrNoAvailableAccounts, streamStarted: true},
		{name: "routing bound account", failure: service.ErrNoAvailableAccounts, forced: true},
		{name: "unknown origin", failure: &service.UpstreamFailoverError{StatusCode: 503}},
		{name: "local origin", failure: &service.UpstreamFailoverError{Origin: service.GatewayFailureOriginLocal, StatusCode: 503}},
		{name: "stop", failure: &service.UpstreamFailoverError{Origin: service.GatewayFailureOriginUpstream, StatusCode: 503, NextAccountAction: service.NextAccountStop}},
		{name: "canceled error", failure: context.Canceled},
		{name: "deadline error", failure: &service.UpstreamFailoverError{Origin: service.GatewayFailureOriginUpstream, Cause: context.DeadlineExceeded}},
		{name: "canceled request", failure: billingGroupTestUpstreamFailure(), cancel: true},
		{name: "stream written", failure: billingGroupTestUpstreamFailure(), streamStarted: true},
		{name: "bound account", failure: billingGroupTestUpstreamFailure(), forced: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _, key := newBillingGroupFailoverTestContext(t)
			if tc.cancel {
				ctx, cancel := context.WithCancel(c.Request.Context())
				cancel()
				c.Request = c.Request.WithContext(ctx)
			}
			if tc.streamStarted {
				c.Writer.WriteHeaderNow()
			}
			calls := 0
			switched := tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, tc.failure, tc.streamStarted, tc.forced, func(*service.APIKey, *service.UserSubscription) error { calls++; return nil })
			require.Equal(t, tc.wantSwitch, switched)
			if tc.wantSwitch {
				require.Equal(t, int64(2), key.Group.ID)
				require.Equal(t, 1, calls)
			} else {
				require.Equal(t, int64(1), key.Group.ID)
				require.Zero(t, calls, "later groups must not be validated")
			}
		})
	}
}

func TestBillingGroupRoutingExhaustionReturnsAggregate(t *testing.T) {
	c, recorder, key := newBillingGroupFailoverTestContext(t)
	var calls []int64
	validate := func(next *service.APIKey, _ *service.UserSubscription) error {
		calls = append(calls, next.Group.ID)
		return nil
	}
	require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, service.ErrNoAvailableAccounts, false, false, validate))
	require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, service.ErrNoAvailableAccounts, false, false, validate))
	require.False(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, service.ErrNoAvailableAccounts, false, false, validate))
	require.Equal(t, []int64{2, 3}, calls)
	require.Equal(t, int64(3), key.Group.ID)
	require.True(t, (&OpenAIGatewayHandler{}).handleOpenAIMultiGroupRouteUnavailable(c, false))
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	require.Contains(t, recorder.Body.String(), "multi_group_route_unavailable")
	state, _ := middleware2.GetBillingGroupRouteStateFromContext(c)
	require.Len(t, state.Failures(), 3)
}

func TestBillingGroupQualificationPreservesFundingCandidates(t *testing.T) {
	for _, tc := range []struct {
		name                string
		failure             error
		balance             float64
		subscriptionGroup   bool
		subscriptionFunding bool
		secondFailure       error
		wantGroup           int64
	}{
		{name: "payg balance exhausted to subscription", failure: service.ErrInsufficientBalance, subscriptionGroup: true, subscriptionFunding: true, wantGroup: 2},
		{name: "payg balance exhausted to subscription funded payg", failure: service.ErrInsufficientBalance, subscriptionFunding: true, wantGroup: 2},
		{name: "subscription quota exhausted to next subscription", failure: service.ErrDailyLimitExceeded, subscriptionGroup: true, subscriptionFunding: true, wantGroup: 2},
		{name: "subscription quota exhausted to allowed balance", failure: service.ErrDailyLimitExceeded, balance: 100, wantGroup: 2},
		{name: "subscription quota exhausted through expired candidate", failure: service.ErrDailyLimitExceeded, balance: 100, subscriptionGroup: true, subscriptionFunding: true, secondFailure: service.ErrSubscriptionExpired, wantGroup: 3},
		{name: "balance platform quota to subscription", failure: service.ErrUserPlatformDailyQuotaExhausted, subscriptionGroup: true, subscriptionFunding: true, wantGroup: 2},
		{name: "group rpm to next group", failure: service.ErrGroupRPMExceeded, balance: 100, wantGroup: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _, key := newBillingGroupFailoverTestContext(t)
			key.User.Balance = tc.balance
			candidates, _ := middleware2.GetBillingGroupCandidatesFromContext(c)
			if tc.subscriptionGroup {
				candidates[1].Group.SubscriptionType = service.SubscriptionTypeSubscription
			}
			if tc.subscriptionFunding {
				candidates[1].Subscription = &service.UserSubscription{ID: 20, UserID: key.User.ID, GroupID: candidates[1].Group.ID}
			}
			var checked []int64
			var subscription *service.UserSubscription
			require.True(t, tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c, &key, &subscription, tc.failure, false, false, func(next *service.APIKey, sub *service.UserSubscription) error {
				checked = append(checked, next.Group.ID)
				if next.Group.ID == 2 && tc.secondFailure != nil {
					return tc.secondFailure
				}
				if sub == nil && next.User.Balance <= 0 {
					return service.ErrInsufficientBalance
				}
				return nil
			}))
			require.Equal(t, tc.wantGroup, key.Group.ID)
			if tc.wantGroup == 2 {
				require.Equal(t, []int64{2}, checked)
			} else {
				require.Equal(t, []int64{2, 3}, checked)
			}
			require.Nil(t, billingGroupValidationFailure(c))
		})
	}
}

func TestBillingGroupQualificationUsesOnlyAuthorizedCompatibleCandidates(t *testing.T) {
	c, _, key := newBillingGroupFailoverTestContext(t)
	candidates, _ := middleware2.GetBillingGroupCandidatesFromContext(c)
	candidates[1].Group.IsExclusive = true
	var checked []int64
	require.True(t, tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c, &key, nil, service.ErrGroupNotAllowed, false, false, func(next *service.APIKey, _ *service.UserSubscription) error {
		checked = append(checked, next.Group.ID)
		return nil
	}))
	require.Equal(t, int64(3), key.Group.ID)
	require.Equal(t, []int64{3}, checked, "unauthorized candidates must not reach validation")
}

func TestBillingGroupQualificationSkipsIncompatibleModels(t *testing.T) {
	c, _, key := newBillingGroupFailoverTestContext(t)
	unsupported := &service.OpenAIAccountSelectionError{Reason: service.OpenAISelectionFailureReasonModelUnsupported, Cause: service.ErrNoAvailableAccounts}
	var checked []int64
	require.True(t, tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c, &key, nil, unsupported, false, false, func(next *service.APIKey, _ *service.UserSubscription) error {
		checked = append(checked, next.Group.ID)
		if next.Group.ID == 2 {
			return &service.OpenAIAccountSelectionError{Reason: service.OpenAISelectionFailureReasonModelUnsupported, Cause: service.ErrNoAvailableAccounts}
		}
		return nil
	}))
	require.Equal(t, int64(3), key.Group.ID)
	require.Equal(t, []int64{2, 3}, checked)
}

func TestBillingGroupQualificationExhaustionReturnsAggregate(t *testing.T) {
	c, recorder, key := newBillingGroupFailoverTestContext(t)
	var checked []int64
	require.False(t, tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c, &key, nil, service.ErrGroupRequestNotSupported, false, false, func(next *service.APIKey, _ *service.UserSubscription) error {
		checked = append(checked, next.Group.ID)
		return service.ErrGroupRequestNotSupported
	}))
	require.Equal(t, []int64{2, 3}, checked)
	require.Nil(t, billingGroupValidationFailure(c))
	require.True(t, (&OpenAIGatewayHandler{}).handleOpenAIMultiGroupRouteUnavailable(c, false))
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	require.Contains(t, recorder.Body.String(), "multi_group_route_unavailable")
}

func TestBillingGroupQualificationSuccessKeepsLaterFailureInSelectedGroup(t *testing.T) {
	c, recorder, key := newBillingGroupFailoverTestContext(t)
	firstFailure := billingGroupTestUpstreamFailure()
	firstFailure.StatusCode = http.StatusTooManyRequests
	var checked []int64
	require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, firstFailure, false, false, func(next *service.APIKey, _ *service.UserSubscription) error {
		checked = append(checked, next.Group.ID)
		if next.Group.ID == 2 {
			return service.ErrGroupRequestNotSupported
		}
		return nil
	}))
	require.Equal(t, []int64{2, 3}, checked)
	require.Equal(t, int64(3), key.Group.ID)
	require.Nil(t, billingGroupValidationFailure(c))
	require.False(t, c.GetBool(billingGroupLocalFailureKey))
	require.Nil(t, billingGroupRetainedUpstreamFailure(c))
	selected, _ := middleware2.GetAPIKeyFromContext(c)
	require.Same(t, key, selected)
	lastFailure := &service.UpstreamFailoverError{Origin: service.GatewayFailureOriginUpstream, StatusCode: http.StatusBadGateway, ClientStatusCode: http.StatusBadGateway, ClientMessage: "third group upstream failure"}
	require.False(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, lastFailure, false, false, nil))
	require.True(t, (&OpenAIGatewayHandler{}).handleOpenAIMultiGroupRouteUnavailable(c, false))
	require.Equal(t, http.StatusBadGateway, recorder.Code)
	require.Contains(t, recorder.Body.String(), "third group upstream failure")
	require.NotContains(t, recorder.Body.String(), "multi_group_route_unavailable")
}

func TestBillingGroupQualificationCannotOverrideForwardStop(t *testing.T) {
	for _, current := range []*service.UpstreamFailoverError{
		{Origin: service.GatewayFailureOriginLocal, StatusCode: 503},
		{StatusCode: 503},
		{Origin: service.GatewayFailureOriginUpstream, StatusCode: 503, NextAccountAction: service.NextAccountStop},
	} {
		c, _, key := newBillingGroupFailoverTestContext(t)
		cause := billingGroupSelectionFailoverCause(service.ErrNoAvailableAccounts, current)
		require.Same(t, current, cause)
		calls := 0
		require.False(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, cause, false, false, func(*service.APIKey, *service.UserSubscription) error { calls++; return nil }))
		require.Zero(t, calls)
		require.Equal(t, int64(1), key.Group.ID)
	}
}

func TestBillingGroupFailoverStopsAtUnknownCandidateValidationFailure(t *testing.T) {
	c, recorder, key := newBillingGroupFailoverTestContext(t)
	var calls []int64
	failure := billingGroupTestUpstreamFailure()
	failure.StatusCode = http.StatusTooManyRequests
	require.False(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, failure, false, false, func(next *service.APIKey, _ *service.UserSubscription) error {
		calls = append(calls, next.Group.ID)
		return service.ErrBillingServiceUnavailable
	}))
	require.Equal(t, []int64{2}, calls)
	require.Equal(t, int64(1), key.Group.ID)
	require.ErrorIs(t, billingGroupValidationFailure(c), service.ErrBillingServiceUnavailable)
	(&OpenAIGatewayHandler{}).handleFailoverExhausted(c, failure, false)
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	require.Contains(t, recorder.Body.String(), "billing_service_error")
	require.NotContains(t, recorder.Body.String(), "multi_group_route_unavailable")
}

func TestBillingGroupFailoverRetainsUpstreamResponseAfterRoutingExhaustion(t *testing.T) {
	for _, protocol := range []struct {
		name  string
		write func(*gin.Context) bool
	}{
		{"OpenAI", func(c *gin.Context) bool {
			return (&OpenAIGatewayHandler{}).handleOpenAIMultiGroupRouteUnavailable(c, false)
		}},
		{"Anthropic", func(c *gin.Context) bool {
			return (&OpenAIGatewayHandler{}).handleAnthropicMultiGroupRouteUnavailable(c, false)
		}},
		{"Responses", func(c *gin.Context) bool {
			return (&GatewayHandler{}).handleResponsesMultiGroupRouteUnavailable(c, false)
		}},
		{"Chat", func(c *gin.Context) bool { return (&GatewayHandler{}).handleCCMultiGroupRouteUnavailable(c, false) }},
		{"Gemini", func(c *gin.Context) bool { return (&GatewayHandler{}).handleGeminiMultiGroupRouteUnavailable(c, false) }},
	} {
		t.Run(protocol.name, func(t *testing.T) {
			c, recorder, key := newBillingGroupFailoverTestContext(t)
			failure := billingGroupTestUpstreamFailure()
			failure.StatusCode = http.StatusTooManyRequests
			failure.ResponseBody = []byte(`{"error":{"message":"secret-upstream-body"}}`)
			calls := 0
			validate := func(*service.APIKey, *service.UserSubscription) error { calls++; return nil }
			require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, failure, false, false, validate))
			// Entering B clears its account-level failure; A remains response evidence.
			var currentFailure *service.UpstreamFailoverError
			require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, billingGroupSelectionFailoverCause(service.ErrNoAvailableAccounts, currentFailure), false, false, validate))
			require.False(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, billingGroupSelectionFailoverCause(service.ErrNoAvailableAccounts, currentFailure), false, false, validate))
			require.Equal(t, int64(3), key.Group.ID)
			require.Equal(t, 2, calls, "routing-only exhaustion may inspect the next authorized group")
			require.Same(t, failure, billingGroupRetainedUpstreamFailure(c))
			require.True(t, protocol.write(c))
			require.Equal(t, http.StatusTooManyRequests, recorder.Code)
			require.NotContains(t, recorder.Body.String(), "multi_group_route_unavailable")
			require.NotContains(t, recorder.Body.String(), "secret-upstream-body")
		})
	}
}

func TestBillingGroupFailoverLocalTerminalAndSuccessKeepOwnResponse(t *testing.T) {
	for _, success := range []bool{false, true} {
		t.Run(map[bool]string{false: "local terminal", true: "success"}[success], func(t *testing.T) {
			c, recorder, key := newBillingGroupFailoverTestContext(t)
			calls := 0
			validate := func(*service.APIKey, *service.UserSubscription) error { calls++; return nil }
			require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, billingGroupTestUpstreamFailure(), false, false, validate))
			if success {
				c.JSON(http.StatusOK, gin.H{"result": "second group success"})
				require.Equal(t, http.StatusOK, recorder.Code)
				require.Contains(t, recorder.Body.String(), "second group success")
			} else {
				require.False(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, errors.New("local request validation"), false, false, validate))
				require.False(t, (&OpenAIGatewayHandler{}).handleOpenAIMultiGroupRouteUnavailable(c, false))
				(&OpenAIGatewayHandler{}).errorResponse(c, http.StatusBadRequest, "invalid_request_error", "local request validation")
				require.Equal(t, http.StatusBadRequest, recorder.Code)
				require.Contains(t, recorder.Body.String(), "local request validation")
			}
			require.Equal(t, 1, calls)
			require.Equal(t, int64(2), key.Group.ID)
			require.NotContains(t, recorder.Body.String(), "multi_group_route_unavailable")
		})
	}
}

func TestBillingGroupSelectionLocalErrorKeepsCurrentFailure(t *testing.T) {
	for _, selectionErr := range []error{
		errors.New("account repository unavailable"),
		service.ErrAPIKeyRateLimit1dExceeded,
		service.ErrUserRPMExceeded,
		errors.Join(service.ErrNoAvailableAccounts, errors.New("account repository unavailable")),
	} {
		c, _, key := newBillingGroupFailoverTestContext(t)
		failure := billingGroupTestUpstreamFailure()
		cause := billingGroupSelectionFailoverCause(selectionErr, failure)
		require.Same(t, selectionErr, cause)
		calls := 0
		require.False(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, cause, false, false, func(*service.APIKey, *service.UserSubscription) error { calls++; return nil }))
		require.Zero(t, calls)
		require.Equal(t, int64(1), key.Group.ID)
	}
}

func TestBillingGroupLocalSlotFailureAfterHeartbeatClearsRetainedUpstream(t *testing.T) {
	c, recorder, key := newBillingGroupFailoverTestContext(t)
	calls := 0
	validate := func(*service.APIKey, *service.UserSubscription) error { calls++; return nil }
	require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, billingGroupTestUpstreamFailure(), false, false, validate))
	_, err := c.Writer.WriteString(": heartbeat\n\n")
	require.NoError(t, err)
	require.False(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, errors.New("account slot wait failed"), true, false, validate))
	require.Nil(t, billingGroupRetainedUpstreamFailure(c))
	require.False(t, (&OpenAIGatewayHandler{}).handleOpenAIMultiGroupRouteUnavailable(c, true))
	require.False(t, (&GatewayHandler{}).handleGeminiMultiGroupRouteUnavailable(c, true))
	require.Equal(t, ": heartbeat\n\n", recorder.Body.String())
	require.Equal(t, 1, calls)
	require.Equal(t, int64(2), key.Group.ID)
}

func TestBillingGroupQualificationAfterHeartbeatKeepsCurrentGroupFailure(t *testing.T) {
	c, recorder, key := newBillingGroupFailoverTestContext(t)
	require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, billingGroupTestUpstreamFailure(), false, false, nil))
	_, err := c.Writer.WriteString(": heartbeat\n\n")
	require.NoError(t, err)
	calls := 0
	require.False(t, tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c, &key, nil, service.ErrInsufficientBalance, true, false, func(*service.APIKey, *service.UserSubscription) error { calls++; return nil }))
	require.Zero(t, calls)
	require.Equal(t, int64(2), key.Group.ID)
	require.Nil(t, billingGroupRetainedUpstreamFailure(c))
	require.False(t, (&OpenAIGatewayHandler{}).handleOpenAIMultiGroupRouteUnavailable(c, true))
	require.Equal(t, ": heartbeat\n\n", recorder.Body.String())
}

func TestBillingGroupRetainedResponsesFailurePreservesStreamMode(t *testing.T) {
	for _, status := range []int{http.StatusBadGateway, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			c, recorder, key := newBillingGroupFailoverTestContext(t)
			failure := billingGroupTestUpstreamFailure()
			failure.StatusCode = status
			require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, failure, false, false, nil))
			require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, service.ErrNoAvailableAccounts, false, false, nil))
			require.False(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, service.ErrNoAvailableAccounts, false, false, nil))
			require.True(t, (&OpenAIGatewayHandler{}).handleOpenAIResponsesMultiGroupRouteUnavailable(c, false, true))
			if status == http.StatusTooManyRequests {
				require.Equal(t, status, recorder.Code)
				require.NotContains(t, recorder.Body.String(), "event: response.failed")
			} else {
				require.Contains(t, recorder.Body.String(), "event: response.failed")
				require.Contains(t, recorder.Header().Get("Content-Type"), "text/event-stream")
			}
		})
	}
}

func TestBillingGroupRetainedResponsesFailureStopsOnCancellation(t *testing.T) {
	c, recorder, key := newBillingGroupFailoverTestContext(t)
	require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, billingGroupTestUpstreamFailure(), false, false, nil))
	ctx, cancel := context.WithCancel(c.Request.Context())
	cancel()
	c.Request = c.Request.WithContext(ctx)
	require.True(t, (&OpenAIGatewayHandler{}).handleOpenAIResponsesMultiGroupRouteUnavailable(c, false, true))
	require.Equal(t, statusClientClosedRequest, c.Writer.Status())
	require.Empty(t, recorder.Body.String())
}

func TestBillingGroupCandidateValidationCancellationStopsWithoutBillingResponse(t *testing.T) {
	c, recorder, key := newBillingGroupFailoverTestContext(t)
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	calls := 0
	require.False(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, billingGroupTestUpstreamFailure(), false, false, func(*service.APIKey, *service.UserSubscription) error {
		calls++
		cancel()
		return ctx.Err()
	}))
	require.True(t, (&OpenAIGatewayHandler{}).handleOpenAIMultiGroupRouteUnavailable(c, false))
	require.Equal(t, 1, calls)
	require.Equal(t, int64(1), key.Group.ID)
	require.Equal(t, statusClientClosedRequest, c.Writer.Status())
	require.Empty(t, recorder.Body.String())
}

type billingGroupFailingRequestBody struct{}

func (billingGroupFailingRequestBody) Read([]byte) (int, error) {
	return 0, errors.New("body read failed")
}
func (billingGroupFailingRequestBody) Close() error { return nil }

func TestBillingGroupFailoverBodyReadFailurePreserves400(t *testing.T) {
	c, recorder, key := newBillingGroupFailoverTestContext(t)
	c.Request.Body = billingGroupFailingRequestBody{}
	c.Request.ContentLength = -1
	upstream := &openAIHandlerHTTPUpstreamStub{statusCode: http.StatusOK, body: `{}`}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, nil, &config.Config{RunMode: config.RunModeStandard}, upstream)
	h.Responses(c)
	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.Contains(t, recorder.Body.String(), `"type":"invalid_request_error"`)
	require.Contains(t, recorder.Body.String(), "Failed to read request body")
	require.Zero(t, upstream.lastAccountID)
	selected, ok := middleware2.GetAPIKeyFromContext(c)
	require.True(t, ok)
	require.Same(t, key, selected)
	state, _ := middleware2.GetBillingGroupRouteStateFromContext(c)
	require.Empty(t, state.Failures())
}

func TestCloneAPIKeyWithGroupClonesUserAndBindsFallbackGroupRPMOverride(t *testing.T) {
	primary := &service.Group{ID: 1, Name: "primary", Platform: service.PlatformAnthropic}
	fallback := &service.Group{ID: 2, Name: "fallback", Platform: service.PlatformAnthropic}
	primaryOverride := 11
	fallbackOverride := 23
	originalUser := &service.User{ID: 10, UserGroupRPMOverride: &primaryOverride}
	apiKey := &service.APIKey{
		ID:      100,
		User:    originalUser,
		Group:   primary,
		GroupID: &primary.ID,
		GroupRoute: &service.APIKeyGroupRoute{
			Groups: []*service.Group{primary, fallback},
			UserGroupRPMOverrides: map[int64]*int{
				primary.ID:  &primaryOverride,
				fallback.ID: &fallbackOverride,
			},
		},
	}

	cloned := cloneAPIKeyWithGroup(apiKey, fallback)

	require.NotNil(t, cloned)
	require.NotSame(t, apiKey, cloned)
	require.NotSame(t, originalUser, cloned.User)
	require.Equal(t, fallback.ID, *cloned.GroupID)
	require.Equal(t, fallback.ID, cloned.Group.ID)
	require.Same(t, &fallbackOverride, cloned.User.UserGroupRPMOverride)
	require.Same(t, &primaryOverride, originalUser.UserGroupRPMOverride)
}

func TestAdvanceAPIKeyToNextBillingGroupSwitchesContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	first := &service.Group{ID: 1, Name: "first", Status: service.StatusActive, Hydrated: true, Platform: service.PlatformOpenAI, SubscriptionType: service.SubscriptionTypeStandard}
	second := &service.Group{ID: 2, Name: "second", Status: service.StatusActive, Hydrated: true, Platform: service.PlatformOpenAI, SubscriptionType: service.SubscriptionTypeStandard}
	user := &service.User{ID: 10, Balance: 1}
	apiKey := &service.APIKey{
		ID:         100,
		User:       user,
		Group:      first,
		GroupID:    &first.ID,
		GroupRoute: &service.APIKeyGroupRoute{Groups: []*service.Group{first, second}},
	}
	secondSub := &service.UserSubscription{ID: 22, UserID: user.ID, GroupID: second.ID}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/openai/v1/responses", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware2.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: first, SortOrder: 0})
	c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{
		{Group: first, SortOrder: 0},
		{Group: second, Subscription: secondSub, SortOrder: 1},
	})
	c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), service.CompositeRouteDecision{
		Matched: true, PublicModel: "public-model", UpstreamModel: "first-internal-model", TargetPlatform: service.PlatformOpenAI,
	}))
	setOpsRequestContext(c, "first-internal-model", false)

	nextKey, nextSub, switched := advanceAPIKeyToNextBillingGroup(c, apiKey)

	require.True(t, switched)
	require.Equal(t, second.ID, *nextKey.GroupID)
	require.Equal(t, second.ID, nextKey.Group.ID)
	require.Equal(t, secondSub, nextSub)

	ctxKey, ok := middleware2.GetAPIKeyFromContext(c)
	require.True(t, ok)
	require.Equal(t, second.ID, *ctxKey.GroupID)

	selection, ok := middleware2.GetBillingGroupSelectionFromContext(c)
	require.True(t, ok)
	require.Equal(t, second.ID, selection.Group.ID)

	ctxGroup, ok := c.Request.Context().Value(ctxkey.Group).(*service.Group)
	require.True(t, ok)
	require.Equal(t, second.ID, ctxGroup.ID)
	_, hasPublicModel := service.RequestedPublicModelFromContext(c.Request.Context())
	require.False(t, hasPublicModel)
	c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), service.CompositeRouteDecision{
		Matched: true, PublicModel: "second-alias", UpstreamModel: "second-internal-model", TargetPlatform: service.PlatformOpenAI,
	}))
	setOpsRequestContext(c, "second-internal-model", false)
	require.Equal(t, "public-model", c.GetString(billingGroupDisplayModelKey))
	require.Equal(t, "second-internal-model", c.GetString(opsModelKey))
	require.Equal(t, "second-internal-model", c.Request.Context().Value(ctxkey.Model))

	state := service.NewAPIKeyGroupRouteState([]*service.Group{first, second})
	state.RecordFailure(0, service.GroupFailurePhaseHandler, service.GroupFailureCodeNoAvailableAccounts, "", service.ErrNoAvailableAccounts)
	c.Set(string(middleware2.ContextKeyBillingGroupRouteState), state)
	_, _, _, complete := multiGroupRouteUnavailableDetails(c)
	require.False(t, complete, "a usable fallback group must not produce a terminal model error")
	state.RecordFailure(1, service.GroupFailurePhaseHandler, service.GroupFailureCodeNoAvailableAccounts, "", service.ErrNoAvailableAccounts)
	_, message, _, complete := multiGroupRouteUnavailableDetails(c)
	require.True(t, complete)
	require.Contains(t, message, `模型 public-model 无可用分组`)
	require.NotContains(t, message, "internal-model")
	require.NotContains(t, message, "second-alias")
}

func TestRecordCurrentBillingGroupAccountFailureBuildsOrderedAggregate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	first := &service.Group{ID: 5, Name: "分组名称", Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeSubscription}
	second := &service.Group{ID: 3, Name: "按量计费", Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard}
	state := service.NewAPIKeyGroupRouteState([]*service.Group{first, second})
	state.SetSelection(&service.APIKeyGroupSelection{Group: first, SortOrder: 0})
	state.RecordFailure(1, service.GroupFailurePhaseSelector, service.GroupFailureCodeInsufficientBalance, "internal balance detail", service.ErrInsufficientBalance)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	c.Set(string(middleware2.ContextKeyBillingGroupRouteState), state)
	c.Set(string(middleware2.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: first, SortOrder: 0})

	require.True(t, recordCurrentBillingGroupAccountFailure(c, service.ErrNoAvailableAccounts, false, false))
	status, message, metadata, ok := multiGroupRouteUnavailableDetails(c)

	require.True(t, ok)
	require.Equal(t, 503, status)
	require.Equal(t, "当前请求无可用分组: 分组 分组名称(#5) 无可用账号, 分组 按量计费(#3) 账户余额不足", message)
	failures, ok := metadata["group_failures"].([]service.APIKeyGroupFailure)
	require.True(t, ok)
	require.Len(t, failures, 2)
	require.Equal(t, service.GroupFailureCodeNoAvailableAccounts, failures[0].Code)
	require.Equal(t, service.GroupFailureCodeInsufficientBalance, failures[1].Code)
}

func TestRecordCurrentBillingGroupAccountFailureUsesSelectionIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	first := &service.Group{ID: 7, Name: "first", Status: service.StatusActive}
	second := &service.Group{ID: 7, Name: "second", Status: service.StatusActive}
	firstSelection := &service.APIKeyGroupSelection{Group: first, SortOrder: 3}
	secondSelection := &service.APIKeyGroupSelection{Group: second, SortOrder: 3}
	state := service.NewAPIKeyGroupRouteState([]*service.Group{first, second})
	state.SetSelectionAt(0, firstSelection)
	state.SetSelectionAt(1, secondSelection)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set(string(middleware2.ContextKeyBillingGroupRouteState), state)
	c.Set(string(middleware2.ContextKeyBillingGroupSelection), secondSelection)

	require.True(t, recordCurrentBillingGroupAccountFailure(c, service.ErrNoAvailableAccounts, false, false))
	require.Nil(t, state.Statuses[0].Failure)
	require.NotNil(t, state.Statuses[1].Failure)
	require.Equal(t, "second", state.Statuses[1].Group.Name)
}

func TestMultiGroupRouteUnavailableDetailsModelMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name                string
		codes               []string
		model               string
		status              int
		wantModel           bool
		incomplete          bool
		balanceDeduplicated bool
	}{
		{name: "no accounts", codes: []string{service.GroupFailureCodeNoAvailableAccounts, service.GroupFailureCodeNoAvailableAccounts}, model: "public-model", status: 503, wantModel: true},
		{name: "compatibility skipped", codes: []string{"", ""}, model: "public-model", status: 503, wantModel: true},
		{name: "mixed balance", codes: []string{service.GroupFailureCodeNoAvailableAccounts, service.GroupFailureCodeInsufficientBalance}, model: "public-model", status: 503, wantModel: true},
		{name: "balance", codes: []string{service.GroupFailureCodeInsufficientBalance, service.GroupFailureCodeInsufficientBalance}, model: "public-model", status: 403, balanceDeduplicated: true},
		{name: "quota", codes: []string{service.GroupFailureCodeUsageLimitExceeded, service.GroupFailureCodeUsageLimitExceeded}, model: "public-model", status: 429},
		{name: "subscription", codes: []string{service.GroupFailureCodeSubscriptionExpired, service.GroupFailureCodeSubscriptionMissing}, model: "public-model", status: 403},
		{name: "upstream", codes: []string{service.GroupFailureCodeServiceUnavailable, service.GroupFailureCodeServiceUnavailable}, model: "public-model", status: 503},
		{name: "empty model", codes: []string{service.GroupFailureCodeNoAvailableAccounts, service.GroupFailureCodeNoAvailableAccounts}, status: 503},
		{name: "incomplete", codes: []string{service.GroupFailureCodeNoAvailableAccounts}, model: "public-model", incomplete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			groups := []*service.Group{{ID: 1, Name: "first"}, {ID: 2, Name: "second"}}
			state := service.NewAPIKeyGroupRouteState(groups)
			for i, code := range tc.codes {
				if code == "" {
					require.True(t, state.SkipFailure(i))
				} else {
					recorded := state.RecordFailure(i, service.GroupFailurePhaseHandler, code, "detail", nil)
					if tc.balanceDeduplicated && i == 1 {
						require.False(t, recorded)
						require.True(t, state.Statuses[i].BalanceCovered)
						require.Nil(t, state.Statuses[i].Failure)
					} else {
						require.True(t, recorded)
					}
				}
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			c.Set(string(middleware2.ContextKeyBillingGroupRouteState), state)
			setOpsRequestContext(c, tc.model, false)
			failuresBefore := state.Failures()
			status, message, metadata, ok := multiGroupRouteUnavailableDetails(c)
			if tc.incomplete {
				require.False(t, ok)
				require.Zero(t, status)
				require.Empty(t, message)
				require.Nil(t, metadata)
				return
			}
			require.True(t, ok)
			require.Equal(t, tc.status, status)
			require.Equal(t, failuresBefore, metadata["group_failures"])
			require.Equal(t, failuresBefore, state.Failures())
			require.Equal(t, state.SummaryForModel(tc.model), message)
			require.NotContains(t, message, "\n")
		})
	}
}

func TestMultiGroupRouteUnavailableDetailsEscapesAndBoundsDisplayModel(t *testing.T) {
	for _, tc := range []struct {
		name    string
		model   string
		display string
	}{
		{name: "control and quotes", model: "public\"\\\n\t\r\x00\x7f\u0085模型", display: `public\"\\\n\t\r\x00\x7f\u0085模型`},
		{name: "128 unicode runes", model: strings.Repeat("模", 128), display: strings.Repeat("模", 128)},
		{name: "129 unicode runes", model: strings.Repeat("模", 129), display: strings.Repeat("模", 128) + `…`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := multiGroupRouteErrorContext(t, "/v1/responses")
			setOpsRequestContext(c, tc.model, false)
			_, message, _, ok := multiGroupRouteUnavailableDetails(c)
			require.True(t, ok)
			require.True(t, utf8.ValidString(message))
			require.True(t, strings.HasPrefix(message, "模型 "+tc.display+" 无可用分组"), message)
			require.Equal(t, tc.model, c.GetString(opsModelKey))
			require.Equal(t, tc.model, c.Request.Context().Value(ctxkey.Model))
			require.Equal(t, tc.model, c.GetString(billingGroupDisplayModelKey))
		})
	}
}

func TestSubscriptionStateErrorsMapToStableForbiddenResponses(t *testing.T) {
	for _, tc := range []struct {
		name         string
		err          error
		failureCode  string
		failureText  string
		responseCode string
	}{
		{name: "invalid", err: service.ErrSubscriptionInvalid, failureCode: service.GroupFailureCodeSubscriptionInvalid, failureText: "订阅无效或已过期", responseCode: "SUBSCRIPTION_INVALID"},
		{name: "suspended", err: service.ErrSubscriptionSuspended, failureCode: service.GroupFailureCodeSubscriptionSuspend, failureText: "订阅已暂停", responseCode: "SUBSCRIPTION_SUSPENDED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failureCode, failureText := service.ClassifyAPIKeyGroupFailure(tc.err)
			require.Equal(t, tc.failureCode, failureCode)
			require.Equal(t, tc.failureText, failureText)

			state := service.NewAPIKeyGroupRouteState([]*service.Group{{ID: 1, Name: "subscription", Status: service.StatusActive}})
			state.RecordFailure(0, service.GroupFailurePhaseHandler, failureCode, failureText, tc.err)
			require.Equal(t, 403, state.HTTPStatus())

			status, responseCode, responseMessage, _, _, _ := billingErrorDetailsWithMetadata(httptest.NewRequest("POST", "/v1/responses", nil), tc.err)
			require.Equal(t, 403, status)
			require.Equal(t, tc.responseCode, responseCode)
			require.NotEmpty(t, responseMessage)
		})
	}
}

func TestRecordCurrentBillingGroupAccountFailureSkipsNonTraversableRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groups := []*service.Group{
		{ID: 1, Status: service.StatusActive},
		{ID: 2, Status: service.StatusActive},
	}
	for _, tc := range []struct {
		name          string
		err           error
		streamStarted bool
		forcedAccount bool
	}{
		{name: "canceled", err: context.Canceled},
		{name: "timeout", err: context.DeadlineExceeded},
		{name: "stream started", err: service.ErrNoAvailableAccounts, streamStarted: true},
		{name: "forced account", err: service.ErrNoAvailableAccounts, forcedAccount: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := service.NewAPIKeyGroupRouteState(groups)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			c.Set(string(middleware2.ContextKeyBillingGroupRouteState), state)
			c.Set(string(middleware2.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: groups[0], SortOrder: 0})

			setOpsRequestContext(c, "public-model", true)
			require.False(t, recordCurrentBillingGroupAccountFailure(c, tc.err, tc.streamStarted, tc.forcedAccount))
			require.Empty(t, state.Failures())
			_, _, _, complete := multiGroupRouteUnavailableDetails(c)
			require.False(t, complete)
		})
	}
}

func TestValidatedAdvanceSkipsLaterPayAsYouGoAfterRuntimeBalanceFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	first := &service.Group{ID: 1, Name: "first payg", Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard}
	second := &service.Group{ID: 2, Name: "second payg", Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard}
	third := &service.Group{ID: 3, Name: "subscription", Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeSubscription}
	user := &service.User{ID: 10, Balance: 1}
	apiKey := &service.APIKey{ID: 100, User: user, Group: first, GroupID: &first.ID, GroupRoute: &service.APIKeyGroupRoute{Groups: []*service.Group{first, second, third}}}
	firstSelection := &service.APIKeyGroupSelection{Group: first, SortOrder: 0}
	secondSelection := &service.APIKeyGroupSelection{Group: second, SortOrder: 1}
	thirdSelection := &service.APIKeyGroupSelection{Group: third, SortOrder: 2}
	state := service.NewAPIKeyGroupRouteState(apiKey.GroupRoute.Groups)
	state.SetSelection(firstSelection)
	state.SetSelection(secondSelection)
	state.SetSelection(thirdSelection)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set(string(middleware2.ContextKeyBillingGroupRouteState), state)
	c.Set(string(middleware2.ContextKeyBillingGroupSelection), firstSelection)
	c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{firstSelection, secondSelection, thirdSelection})

	var validatedGroups []int64
	switched := tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c, &apiKey, nil, service.ErrInsufficientBalance, false, false, func(nextKey *service.APIKey, _ *service.UserSubscription) error {
		validatedGroups = append(validatedGroups, nextKey.Group.ID)
		return nil
	})

	require.True(t, switched)
	require.Equal(t, third.ID, apiKey.Group.ID)
	require.Equal(t, []int64{third.ID}, validatedGroups)
	require.True(t, state.Statuses[1].BalanceCovered)
	failures := state.Failures()
	require.Len(t, failures, 1)
	require.Equal(t, first.ID, failures[0].GroupID)
	require.Equal(t, service.GroupFailureCodeInsufficientBalance, failures[0].Code)
}

func TestAdvanceAPIKeyToNextBillingGroupRejectsAmbiguousDuplicateGroupIDWithoutSelection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	first := &service.Group{ID: 7, Name: "first", Status: service.StatusActive}
	second := &service.Group{ID: 7, Name: "second", Status: service.StatusActive}
	third := &service.Group{ID: 8, Name: "third", Status: service.StatusActive}
	apiKey := &service.APIKey{ID: 100, GroupID: &first.ID, User: &service.User{ID: 10, Balance: 1}}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{
		{Group: first, SortOrder: 4},
		{Group: second, SortOrder: 4},
		{Group: third, SortOrder: 99},
	})

	nextKey, nextSub, switched := advanceAPIKeyToNextBillingGroup(c, apiKey)

	require.False(t, switched)
	require.Same(t, apiKey, nextKey)
	require.Nil(t, nextSub)
	_, hasSelection := middleware2.GetBillingGroupSelectionFromContext(c)
	require.False(t, hasSelection)
}

func TestAdvanceAPIKeyToNextBillingGroupUsesSelectionPointerWithDuplicateSortOrder(t *testing.T) {
	gin.SetMode(gin.TestMode)
	first := &service.Group{ID: 7, Name: "first", Status: service.StatusActive}
	second := &service.Group{ID: 7, Name: "second", Status: service.StatusActive}
	third := &service.Group{ID: 8, Name: "third", Status: service.StatusActive}
	firstSelection := &service.APIKeyGroupSelection{Group: first, SortOrder: 5}
	secondSelection := &service.APIKeyGroupSelection{Group: second, SortOrder: 5}
	thirdSelection := &service.APIKeyGroupSelection{Group: third, SortOrder: 100}
	apiKey := &service.APIKey{ID: 100, Group: second, GroupID: &second.ID, User: &service.User{ID: 10, Balance: 1}}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set(string(middleware2.ContextKeyBillingGroupSelection), secondSelection)
	c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{firstSelection, secondSelection, thirdSelection})

	nextKey, _, switched := advanceAPIKeyToNextBillingGroup(c, apiKey)

	require.True(t, switched)
	require.Equal(t, third.ID, nextKey.Group.ID)
	selection, ok := middleware2.GetBillingGroupSelectionFromContext(c)
	require.True(t, ok)
	require.Same(t, thirdSelection, selection)
}

func TestCountTokensValidatedAdvanceRechecksBillingAndRecordsRejectedCandidate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	first := &service.Group{ID: 31, Name: "count-primary", Status: service.StatusActive}
	second := &service.Group{ID: 32, Name: "count-expired", Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeSubscription}
	third := &service.Group{ID: 33, Name: "count-backup", Status: service.StatusActive}
	user := &service.User{ID: 10, Balance: 100}
	apiKey := &service.APIKey{ID: 100, User: user, Group: first, GroupID: &first.ID, GroupRoute: &service.APIKeyGroupRoute{Groups: []*service.Group{first, second, third}}}
	firstSelection := &service.APIKeyGroupSelection{Group: first, SortOrder: 3}
	secondSelection := &service.APIKeyGroupSelection{Group: second, SortOrder: 17}
	thirdSelection := &service.APIKeyGroupSelection{Group: third, SortOrder: 42}
	state := service.NewAPIKeyGroupRouteState(apiKey.GroupRoute.Groups)
	state.SetSelectionAt(0, firstSelection)
	state.SetSelectionAt(1, secondSelection)
	state.SetSelectionAt(2, thirdSelection)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/messages/count_tokens", nil)
	c.Set(string(middleware2.ContextKeyBillingGroupRouteState), state)
	c.Set(string(middleware2.ContextKeyBillingGroupSelection), firstSelection)
	c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{firstSelection, secondSelection, thirdSelection})

	recordCurrentBillingGroupAccountFailure(c, service.ErrNoAvailableAccounts, false, false)
	var checked []int64
	switched := tryAdvanceAPIKeyToNextBillingGroupValidated(c, &apiKey, nil, billingGroupTestUpstreamFailure(), false, false, func(nextKey *service.APIKey, _ *service.UserSubscription) error {
		checked = append(checked, nextKey.Group.ID)
		if nextKey.Group.ID == second.ID {
			return service.ErrSubscriptionExpired
		}
		return nil
	})

	require.True(t, switched)
	require.Equal(t, []int64{second.ID, third.ID}, checked)
	require.Equal(t, third.ID, apiKey.Group.ID)
	require.Nil(t, billingGroupValidationFailure(c))
	failures := state.Failures()
	require.Len(t, failures, 2)
	require.Equal(t, first.ID, failures[0].GroupID)
	require.Equal(t, service.GroupFailureCodeNoAvailableAccounts, failures[0].Code)
	require.Equal(t, second.ID, failures[1].GroupID)
	require.Equal(t, service.GroupFailureCodeSubscriptionExpired, failures[1].Code)
}

func TestAdvanceAPIKeyToNextBillingGroupSkipsInactiveCandidates(t *testing.T) {
	gin.SetMode(gin.TestMode)
	first := &service.Group{ID: 1, Name: "first", Status: service.StatusActive, Hydrated: true, Platform: service.PlatformOpenAI, SubscriptionType: service.SubscriptionTypeStandard}
	disabled := &service.Group{ID: 2, Name: "disabled", Status: service.StatusDisabled, Hydrated: true, Platform: service.PlatformOpenAI, SubscriptionType: service.SubscriptionTypeStandard}
	third := &service.Group{ID: 3, Name: "third", Status: service.StatusActive, Hydrated: true, Platform: service.PlatformOpenAI, SubscriptionType: service.SubscriptionTypeStandard}
	user := &service.User{ID: 10, Balance: 1}
	apiKey := &service.APIKey{ID: 100, User: user, Group: first, GroupID: &first.ID, GroupRoute: &service.APIKeyGroupRoute{Groups: []*service.Group{first, disabled, third}}}
	thirdSub := &service.UserSubscription{ID: 33, UserID: user.ID, GroupID: third.ID}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/openai/v1/responses", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware2.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: first, SortOrder: 0})
	c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{
		{Group: first, SortOrder: 0},
		{Group: disabled, SortOrder: 1},
		{Group: third, Subscription: thirdSub, SortOrder: 2},
	})

	nextKey, nextSub, switched := advanceAPIKeyToNextBillingGroup(c, apiKey)

	require.True(t, switched)
	require.Equal(t, third.ID, *nextKey.GroupID)
	require.Equal(t, third.ID, nextKey.Group.ID)
	require.Equal(t, thirdSub, nextSub)
	selection, ok := middleware2.GetBillingGroupSelectionFromContext(c)
	require.True(t, ok)
	require.Equal(t, third.ID, selection.Group.ID)
}
