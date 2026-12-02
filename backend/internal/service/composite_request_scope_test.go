package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func TestCompositeRequestAdmissionScopeIsRequestLocalAndPreserved(t *testing.T) {
	require.False(t, HasCompositeRequestAdmissionScope(nil))
	require.False(t, HasCompositeRequestAdmissionScope(context.Background()))
	ctx := WithCompositeRequestAdmissionScope(nil)
	require.True(t, HasCompositeRequestAdmissionScope(ctx))
	require.Same(t, ctx, WithCompositeRequestAdmissionScope(ctx))
	require.NotSame(t, compositeRequestAdmissionScopeFromContext(ctx), compositeRequestAdmissionScopeFromContext(WithCompositeRequestAdmissionScope(context.Background())))
	resolved := WithCompositeRouteDecision(ctx, CompositeRouteDecision{
		Matched: true, PublicModel: "alias", UpstreamModel: "gpt-5", TargetPlatform: PlatformOpenAI,
	})
	require.Same(t, compositeRequestAdmissionScopeFromContext(ctx), compositeRequestAdmissionScopeFromContext(ClearCompositeRouteContext(resolved)))

	selection := &APIKeyGroupSelection{Group: &Group{ID: 7}, SortOrder: 2}
	bound := WithCompositeBillingSelection(ctx, selection)
	refreshed := WithCompositeBillingSelection(ctx, &APIKeyGroupSelection{Group: &Group{ID: 7}, SortOrder: 2})
	require.Equal(t, bound.Value(compositeBillingSelectionContextKey{}), refreshed.Value(compositeBillingSelectionContextKey{}))
	require.Nil(t, ctx.Value(compositeBillingSelectionContextKey{}), "selection bindings must not mutate sibling contexts")
	require.Equal(t, compositeBillingSelectionKey{}, WithCompositeBillingSelection(bound, nil).Value(compositeBillingSelectionContextKey{}))
	ordinary := context.Background()
	require.Equal(t, ordinary, WithCompositeBillingSelection(ordinary, selection))
}

func TestCompositeRequestFrozenPricingTime(t *testing.T) {
	first := time.Date(2026, time.January, 1, 8, 30, 0, 0, time.UTC)
	second := first.Add(time.Hour)
	require.Equal(t, first, CompositeRequestFrozenPricingTime(context.Background(), first))
	require.Equal(t, second, CompositeRequestFrozenPricingTime(context.Background(), second))
	require.Equal(t, first, CompositeRequestFrozenPricingTime(nil, first))
	ctx := WithCompositeRequestAdmissionScope(context.Background())
	require.True(t, CompositeRequestFrozenPricingTime(ctx, time.Time{}).IsZero())
	require.Equal(t, first, CompositeRequestFrozenPricingTime(ctx, first))
	require.Equal(t, first, CompositeRequestFrozenPricingTime(ctx, second))
	require.Equal(t, first, CompositeRequestFrozenPricingTime(ClearCompositeRouteContext(ctx), time.Time{}))
}

func TestCompositeRequestFrozenPricingTimeConcurrent(t *testing.T) {
	ctx := WithCompositeRequestAdmissionScope(context.Background())
	const callers = 32
	results := make(chan time.Time, callers)
	var workers sync.WaitGroup
	for i := 0; i < callers; i++ {
		workers.Add(1)
		go func(i int) {
			defer workers.Done()
			results <- CompositeRequestFrozenPricingTime(ctx, time.Unix(int64(i+1), 0))
		}(i)
	}
	workers.Wait()
	close(results)
	frozen := <-results
	for result := range results {
		require.Equal(t, frozen, result)
	}
}

func TestCompositeRequestPricingIsSharedAcrossHandlerFamilies(t *testing.T) {
	pricingAt := time.Date(2026, time.January, 1, 8, 30, 0, 0, time.UTC)
	group := &Group{ID: 7, Platform: PlatformComposite, Status: StatusActive, Hydrated: true}
	scope := WithCompositeRequestAdmissionScope(context.WithValue(context.Background(), ctxkey.Group, group))
	require.Equal(t, pricingAt, CompositeRequestFrozenPricingTime(scope, pricingAt))
	gatewayCtx, gatewayAt := WithGatewayTokenRequestPricing(scope)
	require.Equal(t, pricingAt, gatewayAt)
	require.Equal(t, pricingAt, GatewayTokenRequestPricingAtFromContext(gatewayCtx))
	require.Same(t, group, gatewayTokenRequestBillingGroupFromContext(gatewayCtx))

	svc := &OpenAIGatewayService{}
	openAICtx, openAIAt := svc.WithOpenAIRequestPricingContext(WithOpenAIProfitControlSuppressed(gatewayCtx), &group.ID)
	require.Equal(t, pricingAt, openAIAt)
	require.Equal(t, pricingAt, OpenAIPricingAtFromContext(openAICtx))
	otherGroup := &Group{ID: 8, Platform: PlatformComposite, Status: StatusActive, Hydrated: true}
	rebound := context.WithValue(openAICtx, ctxkey.Group, otherGroup)
	rebound, reboundAt := WithGatewayTokenRequestPricing(rebound)
	require.Equal(t, pricingAt, reboundAt)
	require.Same(t, otherGroup, gatewayTokenRequestBillingGroupFromContext(rebound))
}

func TestCompositeFrozenPricingDoesNotChangeOrdinaryRequestPricing(t *testing.T) {
	old := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	gatewayBase := context.WithValue(context.Background(), gatewayTokenRequestPricingAtCtxKey{}, old)
	_, gatewayAt := WithGatewayTokenRequestPricing(gatewayBase)
	require.True(t, gatewayAt.After(old))
	openAIBase := context.WithValue(WithOpenAIProfitControlSuppressed(context.Background()), openAIPricingAtCtxKey{}, old)
	_, openAIAt := (&OpenAIGatewayService{}).WithOpenAIRequestPricingContext(openAIBase, nil)
	require.True(t, openAIAt.After(old))
}
