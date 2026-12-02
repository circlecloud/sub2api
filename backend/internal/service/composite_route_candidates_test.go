package service

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCompositeRouteResolverCandidatesKeepStrongestTier(t *testing.T) {
	for _, scenario := range []struct {
		name   string
		routes []CompositeModelRoute
		want   []int64
	}{
		{
			name: "exact any beats endpoint prefix",
			routes: []CompositeModelRoute{
				{ID: 4, PublicModel: "router/gpt-5", MatchType: CompositeRouteMatchExact, Priority: 20},
				{ID: 3, PublicModel: "router/gpt-5", MatchType: CompositeRouteMatchExact, Priority: 10},
				{ID: 2, PublicModel: "router/gpt-5", MatchType: CompositeRouteMatchPrefix, Endpoint: CompositeRouteEndpointResponses, Priority: 1},
				{ID: 1, PublicModel: "router/gpt-5", MatchType: CompositeRouteMatchExact, Priority: 10},
			},
			want: []int64{1, 3, 4},
		},
		{
			name: "specific endpoint exact tier",
			routes: []CompositeModelRoute{
				{ID: 1, PublicModel: "router/gpt-5", MatchType: CompositeRouteMatchExact, Priority: 1},
				{ID: 4, PublicModel: "router/gpt-5", MatchType: CompositeRouteMatchExact, Endpoint: CompositeRouteEndpointResponses, Priority: 20},
				{ID: 3, PublicModel: "router/gpt-5", MatchType: CompositeRouteMatchExact, Endpoint: CompositeRouteEndpointResponses, Priority: 10},
				{ID: 2, PublicModel: "router/gpt-5", MatchType: CompositeRouteMatchExact, Endpoint: CompositeRouteEndpointMessages, Priority: 1},
			},
			want: []int64{3, 4},
		},
		{
			name: "endpoint takes precedence over longer prefix",
			routes: []CompositeModelRoute{
				{ID: 1, PublicModel: "router/gpt-", MatchType: CompositeRouteMatchPrefix, Priority: 1},
				{ID: 2, PublicModel: "router/", MatchType: CompositeRouteMatchPrefix, Endpoint: CompositeRouteEndpointResponses, Priority: 20},
				{ID: 3, PublicModel: "router/", MatchType: CompositeRouteMatchPrefix, Endpoint: CompositeRouteEndpointResponses, Priority: 10},
			},
			want: []int64{3, 2},
		},
		{
			name: "longest prefix within endpoint tier",
			routes: []CompositeModelRoute{
				{ID: 1, PublicModel: "router/", MatchType: CompositeRouteMatchPrefix, Endpoint: CompositeRouteEndpointResponses, Priority: 1},
				{ID: 3, PublicModel: "router/gpt-", MatchType: CompositeRouteMatchPrefix, Endpoint: CompositeRouteEndpointResponses, Priority: 20},
				{ID: 2, PublicModel: "router/gpt-", MatchType: CompositeRouteMatchPrefix, Endpoint: CompositeRouteEndpointResponses, Priority: 20},
			},
			want: []int64{2, 3},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			for i := range scenario.routes {
				scenario.routes[i].GroupID = 7
				scenario.routes[i].Enabled = true
				scenario.routes[i].TargetPlatform = PlatformOpenAI
			}
			original := append([]CompositeModelRoute(nil), scenario.routes...)
			resolver := NewCompositeRouteResolver(compositeRouteRepoStub{routes: scenario.routes})
			candidates, err := resolver.ResolveCandidates(context.Background(), 7, " router/gpt-5 ", " RESPONSES ")
			require.NoError(t, err)
			var ids []int64
			for _, decision := range candidates {
				require.True(t, decision.Matched)
				require.Equal(t, CompositeRouteSourceExplicit, decision.Source)
				require.Equal(t, "router/gpt-5", decision.PublicModel)
				require.Equal(t, "router/gpt-5", decision.UpstreamModel)
				require.Equal(t, CompositeRouteEndpointResponses, decision.Endpoint)
				ids = append(ids, decision.Route.ID)
			}
			require.Equal(t, scenario.want, ids)
			first, err := resolver.Resolve(context.Background(), 7, "router/gpt-5", CompositeRouteEndpointResponses)
			require.NoError(t, err)
			require.Equal(t, candidates[0], first)
			require.Equal(t, original, scenario.routes)
		})
	}
}

func TestCompositeRouteCandidatesIgnoreDisabledRules(t *testing.T) {
	routes := []CompositeModelRoute{
		{ID: 1, GroupID: 7, PublicModel: "alias", MatchType: CompositeRouteMatchExact, Endpoint: CompositeRouteEndpointResponses, TargetPlatform: PlatformAnthropic, Enabled: false},
		{ID: 3, GroupID: 7, PublicModel: "alias", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformOpenAI, UpstreamModel: "gpt-5", Priority: 20, Enabled: true},
		{ID: 2, GroupID: 7, PublicModel: "alias", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformGemini, UpstreamModel: "gemini-2.5-pro", Priority: 10, Enabled: true},
	}
	matched := matchCompositeRouteCandidates(routes, "alias", CompositeRouteEndpointResponses)
	require.Len(t, matched, 2)
	require.Equal(t, int64(2), matched[0].ID)
	require.Equal(t, int64(3), matched[1].ID)

	resolver := NewCompositeRouteResolver(compositeRouteRepoStub{routes: routes})
	candidates, err := resolver.ResolveCandidates(context.Background(), 7, "alias", CompositeRouteEndpointResponses)
	require.NoError(t, err)
	require.Len(t, candidates, 2)
	require.Equal(t, "gemini-2.5-pro", candidates[0].UpstreamModel)
	require.Equal(t, "gpt-5", candidates[1].UpstreamModel)
	require.NotSame(t, candidates[0].Route, candidates[1].Route)
}

type compositeRouteErrorRepo struct {
	compositeRouteRepoStub
	err error
}

func (r compositeRouteErrorRepo) ListByGroup(context.Context, int64, bool) ([]CompositeModelRoute, error) {
	return nil, r.err
}

func TestCompositeRouteCandidatesFallbackPreservesResolve(t *testing.T) {
	lookupErr := errors.New("catalog unavailable")
	for _, scenario := range []struct {
		name      string
		model     string
		resolver  *CompositeRouteResolver
		ownership CompositeModelOwnership
		lookupErr error
	}{
		{name: "nil resolver", model: "gpt-5"},
		{name: "empty model", model: " ", resolver: NewCompositeRouteResolver(nil)},
		{name: "unknown model", model: "company-alias", resolver: NewCompositeRouteResolver(nil)},
		{name: "account ownership", model: "alias", resolver: NewCompositeRouteResolver(nil), ownership: CompositeModelOwnership{Matched: true, TargetPlatform: PlatformGemini}},
		{name: "ambiguous ownership", model: "gpt-5", resolver: NewCompositeRouteResolver(nil), ownership: CompositeModelOwnership{Ambiguous: true, OpenAIGatewayOAuthClaimed: true}},
		{name: "unknown ownership error", model: "alias", resolver: NewCompositeRouteResolver(nil), lookupErr: lookupErr},
		{name: "detectable ownership error", model: "gpt-5", resolver: NewCompositeRouteResolver(nil), lookupErr: lookupErr},
		{name: "repository error", model: "gpt-5", resolver: NewCompositeRouteResolver(compositeRouteErrorRepo{err: lookupErr})},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			if scenario.resolver != nil && scenario.resolver.repo == nil {
				scenario.resolver.SetModelOwnershipResolver(func(context.Context, int64, string) (CompositeModelOwnership, error) {
					return scenario.ownership, scenario.lookupErr
				})
			}
			candidates, candidatesErr := scenario.resolver.ResolveCandidates(context.Background(), 7, scenario.model, CompositeRouteEndpointResponses)
			decision, resolveErr := scenario.resolver.Resolve(context.Background(), 7, scenario.model, CompositeRouteEndpointResponses)
			require.Len(t, candidates, 1)
			require.Equal(t, decision, candidates[0])
			if resolveErr != nil {
				require.EqualError(t, candidatesErr, resolveErr.Error())
			} else {
				require.NoError(t, candidatesErr)
			}
		})
	}
}

func TestCompositeRouteResolverListExactPublicModelsStableUnique(t *testing.T) {
	resolver := NewCompositeRouteResolver(compositeRouteRepoStub{routes: []CompositeModelRoute{
		{ID: 1, GroupID: 7, PublicModel: " zeta ", MatchType: CompositeRouteMatchExact, Endpoint: CompositeRouteEndpointAny, TargetPlatform: PlatformOpenAI, Priority: 10, Enabled: true},
		{ID: 2, GroupID: 7, PublicModel: "alpha", MatchType: CompositeRouteMatchExact, Endpoint: CompositeRouteEndpointResponses, TargetPlatform: PlatformTypeSafe, Priority: 1, Enabled: true},
		{ID: 3, GroupID: 7, PublicModel: "zeta", MatchType: CompositeRouteMatchExact, Endpoint: CompositeRouteEndpointResponses, TargetPlatform: PlatformGemini, Priority: 20, Enabled: true},
		{ID: 4, GroupID: 7, PublicModel: "alpha", MatchType: CompositeRouteMatchExact, Endpoint: CompositeRouteEndpointAny, TargetPlatform: PlatformOpenAI, Priority: 10, Enabled: true},
		{ID: 5, GroupID: 7, PublicModel: "messages-only", MatchType: CompositeRouteMatchExact, Endpoint: CompositeRouteEndpointMessages, TargetPlatform: PlatformOpenAI, Enabled: true},
		{ID: 6, GroupID: 7, PublicModel: "disabled", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformOpenAI},
		{ID: 7, GroupID: 7, PublicModel: "prefix", MatchType: CompositeRouteMatchPrefix, TargetPlatform: PlatformOpenAI, Enabled: true},
	}})
	models, err := resolver.ListExactPublicModels(context.Background(), 7, CompositeRouteEndpointResponses, true)
	require.NoError(t, err)
	require.Equal(t, []string{"zeta", "alpha"}, models)
	models, err = resolver.ListExactPublicModels(context.Background(), 7, CompositeRouteEndpointResponses, false)
	require.NoError(t, err)
	require.Equal(t, []string{"zeta"}, models)
	models, err = resolver.ListExactPublicModels(context.Background(), 7, CompositeRouteEndpointMessages, false)
	require.NoError(t, err)
	require.Equal(t, []string{"zeta", "alpha", "messages-only"}, models)
}
