package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const (
	groupModelsTestGroupID int64 = 71
	groupModelsTestUserID  int64 = 91
)

type groupModelsUserRepoStub struct {
	service.UserRepository
	user      *service.User
	err       error
	calls     int
	userID    int64
	ctx       context.Context
	afterRead func()
}

func (r *groupModelsUserRepoStub) GetByID(ctx context.Context, id int64) (*service.User, error) {
	r.calls++
	r.userID, r.ctx = id, ctx
	if r.afterRead != nil {
		r.afterRead()
	}
	return r.user, r.err
}

type groupModelsGroupRepoStub struct {
	service.GroupRepository
	groups []service.Group
	err    error
	calls  int
}

func (r *groupModelsGroupRepoStub) ListActive(context.Context) ([]service.Group, error) {
	r.calls++
	active := make([]service.Group, 0, len(r.groups))
	for _, group := range r.groups {
		if group.Status == service.StatusActive {
			active = append(active, group)
		}
	}
	return active, r.err
}

type groupModelsSubscriptionRepoStub struct {
	service.UserSubscriptionRepository
	subscriptions []service.UserSubscription
	err           error
	calls         int
}

func (r *groupModelsSubscriptionRepoStub) ListActiveByUserID(_ context.Context, userID int64) ([]service.UserSubscription, error) {
	r.calls++
	active := make([]service.UserSubscription, 0, len(r.subscriptions))
	for _, sub := range r.subscriptions {
		if sub.UserID == userID && sub.IsActive() {
			active = append(active, sub)
		}
	}
	return active, r.err
}

type groupModelsInventoryRepoStub struct {
	*gatewayModelsAccountRepoStub
	err       error
	calls     int
	ctx       context.Context
	afterRead func()
}

func (r *groupModelsInventoryRepoStub) ListSchedulableByGroupID(ctx context.Context, id int64) ([]service.Account, error) {
	r.calls++
	r.ctx = ctx
	if r.afterRead != nil {
		r.afterRead()
	}
	if r.err != nil {
		return nil, r.err
	}
	return r.gatewayModelsAccountRepoStub.ListSchedulableByGroupID(ctx, id)
}

type groupModelsFixture struct {
	handler       *GatewayHandler
	users         *groupModelsUserRepoStub
	groups        *groupModelsGroupRepoStub
	subscriptions *groupModelsSubscriptionRepoStub
	inventory     *groupModelsInventoryRepoStub
	upstream      *codexModelsPinnedHTTPUpstream
}

func newGroupModelsFixtureForTest() *groupModelsFixture {
	accounts := []service.Account{{
		ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, GroupIDs: []int64{groupModelsTestGroupID},
		Credentials: map[string]any{
			"api_key": "sk-local-preview", "base_url": "https://upstream.example/v1",
			"model_mapping": map[string]any{"public-a": "private-upstream-a", "public-b": "private-upstream-b"},
		},
	}}
	f := &groupModelsFixture{
		users: &groupModelsUserRepoStub{user: &service.User{ID: groupModelsTestUserID}},
		groups: &groupModelsGroupRepoStub{groups: []service.Group{{
			ID: groupModelsTestGroupID, Name: "private-group-name", Description: "private-group-description",
			Platform: service.PlatformOpenAI, Status: service.StatusActive,
		}}},
		subscriptions: &groupModelsSubscriptionRepoStub{},
		inventory: &groupModelsInventoryRepoStub{gatewayModelsAccountRepoStub: &gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{groupModelsTestGroupID: accounts},
		}},
		upstream: &codexModelsPinnedHTTPUpstream{bodies: map[int64]string{
			1: `{"object":"list","data":[{"id":"private-upstream-a","owned_by":"discovered-owner","created":123,"capabilities":{"vision":true}}]}`,
		}},
	}
	f.handler = newGatewayModelsHandlerForTest(f.inventory)
	f.handler.apiKeyService = service.NewAPIKeyService(nil, f.users, f.groups, f.subscriptions, nil, nil, nil)
	f.handler.openAIGatewayService = newPinnedCodexTestHandler(accounts, f.upstream, 3).gatewayService
	f.handler.maxAccountSwitches = 3
	return f
}

func groupModelsContextForTest(ctx context.Context, id string, subject any) (*httptest.ResponseRecorder, *gin.Context) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/groups/71/models", nil)
	c.Params = gin.Params{{Key: "id", Value: id}}
	if subject != nil {
		c.Set(string(middleware2.ContextKeyUser), subject)
	}
	return recorder, c
}

func groupModelsRequestForTest(h *GatewayHandler) *httptest.ResponseRecorder {
	recorder, c := groupModelsContextForTest(context.Background(), "71", middleware2.AuthSubject{UserID: groupModelsTestUserID})
	h.GetGroupModels(c)
	return recorder
}

func groupModelsIDsForTest(t *testing.T, recorder *httptest.ResponseRecorder) []string {
	t.Helper()
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var body struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			GroupID int64    `json:"group_id"`
			Models  []string `json:"models"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Zero(t, body.Code)
	require.Equal(t, "success", body.Message)
	require.Equal(t, groupModelsTestGroupID, body.Data.GroupID)
	require.NotNil(t, body.Data.Models, "empty model lists must be JSON arrays")
	return body.Data.Models
}

func TestGatewayHandlerGetGroupModels_RequiresAuthenticatedSubject(t *testing.T) {
	for _, tc := range []struct {
		name    string
		subject any
	}{
		{name: "missing subject"},
		{name: "invalid subject type", subject: &service.User{ID: groupModelsTestUserID}},
		{name: "zero user", subject: middleware2.AuthSubject{}},
		{name: "negative user", subject: middleware2.AuthSubject{UserID: -1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			recorder, c := groupModelsContextForTest(context.Background(), "71", tc.subject)
			c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{UserID: groupModelsTestUserID})
			f.handler.GetGroupModels(c)
			require.Equal(t, http.StatusUnauthorized, recorder.Code)
			require.Zero(t, f.users.calls)
			require.Zero(t, f.inventory.calls)
			require.Empty(t, f.upstream.accountIDs())
		})
	}
}

func TestGatewayHandlerGetGroupModels_RejectsInvalidID(t *testing.T) {
	for _, id := range []string{"", "0", "-1", "abc", "1.5", "1e2", " 71", "9223372036854775808"} {
		t.Run(id, func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			recorder, c := groupModelsContextForTest(context.Background(), id, middleware2.AuthSubject{UserID: groupModelsTestUserID})
			f.handler.GetGroupModels(c)
			require.Equal(t, http.StatusBadRequest, recorder.Code)
			require.Zero(t, f.users.calls)
			require.Zero(t, f.inventory.calls)
			require.Empty(t, f.upstream.accountIDs())
		})
	}
}

func TestGatewayHandlerGetGroupModels_RejectsUnavailableGroups(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*groupModelsFixture)
	}{
		{name: "missing", mutate: func(f *groupModelsFixture) { f.groups.groups = nil }},
		{name: "inactive", mutate: func(f *groupModelsFixture) { f.groups.groups[0].Status = service.StatusDisabled }},
		{name: "exclusive", mutate: func(f *groupModelsFixture) { f.groups.groups[0].IsExclusive = true }},
		{name: "restricted public", mutate: func(f *groupModelsFixture) { f.users.user.RestrictPublicGroups = true }},
		{name: "source only subscription", mutate: func(f *groupModelsFixture) {
			f.groups.groups[0].SubscriptionType = "subscription"
			f.groups.groups[0].Extra = domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{72}}}
			f.users.user.AllowedGroups = []int64{groupModelsTestGroupID}
			f.subscriptions.subscriptions = []service.UserSubscription{{
				UserID: groupModelsTestUserID, GroupID: groupModelsTestGroupID,
				Status: service.SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour),
			}}
		}},
		{name: "no subscription", mutate: func(f *groupModelsFixture) { f.groups.groups[0].SubscriptionType = "subscription" }},
		{name: "expired subscription", mutate: func(f *groupModelsFixture) {
			f.groups.groups[0].SubscriptionType = "subscription"
			f.users.user.AllowedGroups = []int64{groupModelsTestGroupID}
			f.subscriptions.subscriptions = []service.UserSubscription{{
				UserID: groupModelsTestUserID, GroupID: groupModelsTestGroupID,
				Status: service.SubscriptionStatusActive, ExpiresAt: time.Now().Add(-time.Hour),
			}}
		}},
		{name: "another user subscription", mutate: func(f *groupModelsFixture) {
			f.groups.groups[0].SubscriptionType = "subscription"
			f.subscriptions.subscriptions = []service.UserSubscription{{
				UserID: groupModelsTestUserID + 1, GroupID: groupModelsTestGroupID,
				Status: service.SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour),
			}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			f.groups.groups[0].CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}
			tc.mutate(f)
			recorder := groupModelsRequestForTest(f.handler)
			require.Equal(t, http.StatusNotFound, recorder.Code)
			require.JSONEq(t, `{"code":404,"message":"Group not found"}`, recorder.Body.String())
			require.Equal(t, groupModelsTestUserID, f.users.userID)
			require.Equal(t, 1, f.groups.calls)
			require.Equal(t, 1, f.subscriptions.calls)
			require.Zero(t, f.inventory.calls)
			require.Empty(t, f.upstream.accountIDs())
		})
	}
}


func TestGatewayHandlerGetGroupModels_AllowlistAndEmptyArray(t *testing.T) {
	for _, tc := range []struct {
		name   string
		models []string
		want   []string
	}{
		{name: "ordered", models: []string{"public-b", "missing", "public-a"}, want: []string{"public-b", "public-a"}},
		{name: "wildcard", models: []string{"public-*"}, want: []string{"public-a", "public-b"}},
		{name: "unavailable", models: []string{"missing"}, want: []string{}},
		{name: "empty", models: []string{}, want: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			f.groups.groups[0].ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: tc.models}
			assertGroupModelsCatalogForTest(t, f, tc.want)
			require.Empty(t, f.upstream.accountIDs())
		})
	}
}

func TestGatewayHandlerGetGroupModels_DefaultFallback(t *testing.T) {
	f := newGroupModelsFixtureForTest()
	f.groups.groups[0].Platform = service.PlatformGemini
	f.inventory.byGroup = nil
	assertGroupModelsCatalogForTest(t, f, defaultModelIDsForPlatform(service.PlatformGemini))
	require.Empty(t, f.upstream.accountIDs())
}

func TestGatewayHandlerGetGroupModels_CompositePublicModels(t *testing.T) {
	f := newGroupModelsFixtureForTest()
	f.groups.groups[0].Platform = service.PlatformComposite
	routes := &gatewayModelsRouteRepoStub{routes: []service.CompositeModelRoute{
		{PublicModel: "route-only", MatchType: service.CompositeRouteMatchExact, Enabled: true},
		{PublicModel: "public-a", MatchType: service.CompositeRouteMatchExact, Enabled: true},
		{PublicModel: "image-only", MatchType: service.CompositeRouteMatchExact, Endpoint: service.CompositeRouteEndpointImages, Enabled: true},
		{PublicModel: "disabled", MatchType: service.CompositeRouteMatchExact, Enabled: false},
		{PublicModel: "prefix-", MatchType: service.CompositeRouteMatchPrefix, Enabled: true},
	}}
	f.handler.gatewayService = newGatewayModelsHandlerForTest(f.inventory, routes).gatewayService
	assertGroupModelsCatalogForTest(t, f, []string{"public-a", "public-b", "route-only", "image-only"})
	f.groups.groups[0].ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"route-only", "private-upstream-a", "missing"}}
	assertGroupModelsCatalogForTest(t, f, []string{"route-only"})
	require.Empty(t, f.upstream.accountIDs())
}

func TestGatewayHandlerGetGroupModels_ChannelRestrictions(t *testing.T) {
	for _, tc := range []struct {
		name      string
		models    []string
		inventory bool
		want      []string
	}{
		{name: "intersection", models: []string{"public-a"}, inventory: true, want: []string{"public-a"}},
		{name: "no matching models", models: []string{"not-in-inventory"}, inventory: true, want: []string{}},
		{name: "no accounts", models: []string{"public-a"}, want: []string{}},
		{name: "empty same platform", inventory: true, want: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			if !tc.inventory {
				f.inventory.byGroup = nil
			}
			channels := service.NewChannelService(&gatewayModelsChannelRepoStub{
				channels: []service.Channel{{
					ID: 1, Status: service.StatusActive, RestrictModels: true,
					BillingModelSource: service.BillingModelSourceRequested, GroupIDs: []int64{groupModelsTestGroupID},
					ModelPricing: []service.ChannelModelPricing{{Platform: service.PlatformOpenAI, Models: tc.models}},
				}},
				groupPlatforms: map[int64]string{groupModelsTestGroupID: service.PlatformOpenAI},
			}, nil, nil, nil, nil)
			f.handler.gatewayService = newGatewayHandlerModelsTestServiceWithDeps(f.inventory, nil, channels)
			assertGroupModelsCatalogForTest(t, f, tc.want)
			require.Empty(t, f.upstream.accountIDs())
		})
	}
}

func TestGatewayHandlerGetGroupModels_RepositoryErrors(t *testing.T) {
	for _, stage := range []string{"user", "group", "subscription", "inventory"} {
		t.Run(stage, func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			failure := errors.New("local repository unavailable")
			switch stage {
			case "user":
				f.users.err = failure
			case "group":
				f.groups.err = failure
			case "subscription":
				f.subscriptions.err = failure
			case "inventory":
				f.inventory.err = failure
			}
			recorder := groupModelsRequestForTest(f.handler)
			require.Equal(t, http.StatusInternalServerError, recorder.Code, recorder.Body.String())
			var body map[string]any
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
			require.Equal(t, float64(http.StatusInternalServerError), body["code"])
			require.NotContains(t, body, "data", "failed inventories must not fall back to defaults")
			if stage != "inventory" {
				require.Zero(t, f.inventory.calls)
			}
			require.Empty(t, f.upstream.accountIDs())
		})
	}
}

func TestGatewayHandlerGetGroupModels_Cancellation(t *testing.T) {
	for _, stage := range []string{"before request", "authorization", "inventory"} {
		t.Run(stage, func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch stage {
			case "before request":
				cancel()
			case "authorization":
				f.users.afterRead = cancel
			case "inventory":
				f.inventory.afterRead = cancel
			}
			recorder, c := groupModelsContextForTest(ctx, "71", middleware2.AuthSubject{UserID: groupModelsTestUserID})
			f.handler.GetGroupModels(c)
			require.False(t, c.Writer.Written(), recorder.Body.String())
			if stage == "before request" {
				require.Zero(t, f.users.calls)
			} else {
				require.Equal(t, ctx, f.users.ctx)
			}
			if stage == "inventory" {
				require.Equal(t, ctx.Done(), f.inventory.ctx.Done())
				require.ErrorIs(t, f.inventory.ctx.Err(), context.Canceled)
			} else {
				require.Zero(t, f.inventory.calls)
			}
			require.Empty(t, f.upstream.accountIDs())
		})
	}
}
