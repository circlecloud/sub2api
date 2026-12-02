package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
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

func assertGroupModelsCatalogForTest(t *testing.T, f *groupModelsFixture, want []string) *httptest.ResponseRecorder {
	t.Helper()
	user := groupModelsRequestForTest(f.handler)
	admin, c := adminGroupModelsContextForTest(context.Background(), "91", "71")
	f.handler.GetAdminUserGroupModels(c)
	gateway := requestModelForTest(f.handler, &f.groups.groups[0], "", "")
	require.Equal(t, http.StatusOK, gateway.Code, gateway.Body.String())
	userIDs, adminIDs := groupModelsIDsForTest(t, user), groupModelsIDsForTest(t, admin)
	gatewayIDs := ordinaryPinnedModelIDs(t, gateway)
	require.Equal(t, want, userIDs, "user group catalogue")
	require.Equal(t, want, adminIDs, "target-user group catalogue")
	require.Equal(t, want, gatewayIDs, "ordinary single-group catalogue without a key allowlist")
	require.Equal(t, gatewayIDs, userIDs)
	require.Equal(t, gatewayIDs, adminIDs)
	return gateway
}

func TestGroupModelsCatalog_AntigravityPermissionsDoNotExpandDirectory(t *testing.T) {
	for _, tc := range []struct {
		visible, allowed string
		want             []string
	}{
		{"claude-opus-4-6", "claude-opus-4-6-thinking", []string{}},
		{"claude-opus-4-6", "CLAUDE-OPUS-4-6", []string{"claude-opus-4-6"}},
		{"claude-opus-4-6-thinking", "claude-opus-4-6", []string{"claude-opus-4-6-thinking"}},
	} {
		t.Run(tc.visible+"/"+tc.allowed, func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			f.groups.groups[0].Platform = service.PlatformAntigravity
			f.groups.groups[0].ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{tc.allowed}}
			f.inventory.byGroup[groupModelsTestGroupID] = []service.Account{{ID: 1, Platform: service.PlatformAntigravity}}
			h := newGatewayModelsHandlerForTest(f.inventory, googleDiscoverySettingsForTest(t, tc.visible))
			h.apiKeyService = f.handler.apiKeyService
			f.handler = h
			assertGroupModelsCatalogForTest(t, f, tc.want)
		})
	}
}

func TestGroupModelsCatalog_AntigravityDirectoryAndFixedOpenAI(t *testing.T) {
	settings := googleDiscoverySettingsForTest(t, "public-visible", "unsupported")
	f := newGroupModelsFixtureForTest()
	f.groups.groups[0].Platform = service.PlatformAntigravity
	f.inventory.byGroup[groupModelsTestGroupID] = []service.Account{{ID: 1, Platform: service.PlatformAntigravity, Credentials: map[string]any{"model_mapping": map[string]any{"public-*": "gemini-3-flash", "hidden": "gemini-3-flash"}}}}
	h := newGatewayModelsHandlerForTest(f.inventory, settings)
	h.apiKeyService = f.handler.apiKeyService
	f.handler = h
	assertGroupModelsCatalogForTest(t, f, []string{"hidden", "public-visible"})
	ids := []string{"unsupported"}
	_, err := settings.UpdateGoogleSettings(context.Background(), &service.GoogleSettingsPatch{AntigravityModelIDs: &ids})
	require.NoError(t, err)
	assertGroupModelsCatalogForTest(t, f, []string{"hidden"})
	fixed := newGroupModelsFixtureForTest()
	fixed.handler.settingService = settings
	fixed.groups.groups[0].CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}
	assertGroupModelsCatalogForTest(t, fixed, []string{"public-a"})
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

func TestGatewayHandlerGetGroupModels_AuthorizedGroupsFollowDiscoveryConfig(t *testing.T) {
	for _, kind := range []string{"public", "allowed exclusive", "allowed restricted public", "active subscription"} {
		t.Run(kind, func(t *testing.T) {
			for _, enabled := range []bool{false, true} {
				t.Run(map[bool]string{false: "local", true: "discovery"}[enabled], func(t *testing.T) {
					f := newGroupModelsFixtureForTest()
					switch kind {
					case "allowed exclusive":
						f.groups.groups[0].IsExclusive = true
						f.users.user.AllowedGroups = []int64{groupModelsTestGroupID}
					case "allowed restricted public":
						f.users.user.RestrictPublicGroups = true
						f.users.user.AllowedGroups = []int64{groupModelsTestGroupID}
					case "active subscription":
						f.groups.groups[0].SubscriptionType = "subscription"
						f.groups.groups[0].IsExclusive = true
						f.groups.groups[0].Extra = domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{72, groupModelsTestGroupID}}}
						f.subscriptions.subscriptions = []service.UserSubscription{{
							UserID: groupModelsTestUserID, GroupID: groupModelsTestGroupID,
							Status: service.SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour),
						}}
					}
					f.groups.groups[0].CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: enabled, AccountIDs: []int64{1}}
					want := []string{"public-a", "public-b"}
					if enabled {
						want = []string{"public-a"}
					}
					catalog := assertGroupModelsCatalogForTest(t, f, want)
					require.Equal(t, groupModelsTestUserID, f.users.userID)
					if enabled {
						require.Zero(t, f.inventory.calls)
						require.Equal(t, []int64{1}, f.upstream.accountIDs())
						require.Contains(t, catalog.Body.String(), `"owned_by":"discovered-owner"`)
						require.Contains(t, catalog.Body.String(), `"created":123`)
						require.Contains(t, catalog.Body.String(), `"capabilities":{"vision":true}`)
					} else {
						require.Positive(t, f.inventory.calls)
						require.Empty(t, f.upstream.accountIDs())
					}
				})
			}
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

func TestCompositeAvailableModels_PreservesPartialResults(t *testing.T) {
	for _, stage := range []string{"inventory", "routes"} {
		t.Run(stage, func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			groupID := groupModelsTestGroupID
			routes := &gatewayModelsRouteRepoStub{routes: []service.CompositeModelRoute{{PublicModel: "route-only", MatchType: service.CompositeRouteMatchExact, Enabled: true}}}
			failure := errors.New("composite " + stage + " unavailable")
			want := []string{"public-a", "public-b"}
			if stage == "inventory" {
				f.inventory.err = failure
				want = []string{"route-only"}
			} else {
				routes.err = failure
			}
			f.handler.gatewayService = newGatewayModelsHandlerForTest(f.inventory, routes).gatewayService
			models, restricted, err := f.handler.compositeAvailableModelsCatalog(context.Background(), &groupID, "", true, true)
			require.ErrorIs(t, err, failure)
			require.Equal(t, want, models, "read errors retain the models available from successful sources")
			require.False(t, restricted)
			legacyModels, legacyRestricted := f.handler.compositeAvailableModels(context.Background(), &groupID, "", true)
			require.Equal(t, want, legacyModels, "existing callers retain their partial-result semantics")
			require.Equal(t, restricted, legacyRestricted)
		})
	}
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

func TestGroupModelsCatalog_SourcePoliciesMatchAllEndpoints(t *testing.T) {
	for _, tc := range []struct {
		name         string
		configure    func(*groupModelsFixture)
		want         []string
		wantUpstream bool
		wantLocal    bool
	}{
		{name: "unconfigured", want: []string{"public-a", "public-b"}, wantLocal: true},
		{name: "enabled", configure: func(f *groupModelsFixture) {
			f.groups.groups[0].CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}
		}, want: []string{"public-a"}, wantUpstream: true},
		{name: "missing pinned account", configure: func(f *groupModelsFixture) {
			f.groups.groups[0].CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{99}}
		}, want: []string{"public-a", "public-b"}, wantLocal: true},
		{name: "empty pinned config", configure: func(f *groupModelsFixture) {
			f.groups.groups[0].CodexModelsManifestConfig.Enabled = true
		}, want: []string{"public-a", "public-b"}, wantLocal: true},
		{name: "scheduler fallback", configure: func(f *groupModelsFixture) {
			f.groups.groups[0].CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{99}, FallbackToScheduler: true}
		}, want: []string{"public-a"}, wantUpstream: true},
		{name: "successful empty", configure: func(f *groupModelsFixture) {
			f.groups.groups[0].CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}, FallbackToScheduler: true}
			f.upstream.bodies[1] = `{"data":[]}`
		}, want: []string{}, wantUpstream: true},
		{name: "mapped empty", configure: func(f *groupModelsFixture) {
			f.groups.groups[0].CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}
			f.upstream.bodies[1] = `{"data":[{"id":"not-in-account-mapping"}]}`
		}, want: []string{}, wantUpstream: true},
		{name: "group filtered empty", configure: func(f *groupModelsFixture) {
			f.groups.groups[0].CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}, FallbackToScheduler: true}
			f.groups.groups[0].ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"public-b"}}
		}, want: []string{}, wantUpstream: true},
		{name: "group wildcard order", configure: func(f *groupModelsFixture) {
			f.groups.groups[0].CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}
			f.groups.groups[0].ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"public-b", "public-*"}}
			f.upstream.bodies[1] = `{"data":[{"id":"private-upstream-a"},{"id":"private-upstream-b"}]}`
		}, want: []string{"public-b", "public-a"}, wantUpstream: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			if tc.configure != nil {
				tc.configure(f)
			}
			assertGroupModelsCatalogForTest(t, f, tc.want)
			if tc.wantUpstream {
				require.Equal(t, []int64{1}, f.upstream.accountIDs(), "all three endpoints share the raw discovery cache")
			} else {
				require.Empty(t, f.upstream.accountIDs())
			}
			if tc.wantLocal {
				require.Positive(t, f.inventory.calls)
			} else {
				require.Zero(t, f.inventory.calls, "an authoritative discovery result must not read or append local inventory")
			}
		})
	}
}

func TestGroupModelsCatalog_DiscoveryToggleAndConditionalRequests(t *testing.T) {
	f := newGroupModelsFixtureForTest()
	group := &f.groups.groups[0]
	group.CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}
	catalog := assertGroupModelsCatalogForTest(t, f, []string{"public-a"})
	etag := catalog.Header().Get("ETag")
	require.NotEmpty(t, etag)
	require.Equal(t, http.StatusNotModified, requestModelForTest(f.handler, group, "", etag).Code)

	for _, admin := range []bool{false, true} {
		var recorder *httptest.ResponseRecorder
		var c *gin.Context
		if admin {
			recorder, c = adminGroupModelsContextForTest(context.Background(), "91", "71")
		} else {
			recorder, c = groupModelsContextForTest(context.Background(), "71", middleware2.AuthSubject{UserID: groupModelsTestUserID})
		}
		c.Request.Header.Set("If-None-Match", etag)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{ModelAllowlist: &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"public-b"}}})
		if admin {
			f.handler.GetAdminUserGroupModels(c)
		} else {
			f.handler.GetGroupModels(c)
		}
		require.Equal(t, []string{"public-a"}, groupModelsIDsForTest(t, recorder), "page catalogues are complete group representations")
		require.Empty(t, recorder.Header().Get("ETag"))
	}

	group.CodexModelsManifestConfig.Enabled = false
	assertGroupModelsCatalogForTest(t, f, []string{"public-a", "public-b"})
	require.Equal(t, []int64{1}, f.upstream.accountIDs(), "disabled discovery must not use or refresh the populated discovery cache")
}

func TestGroupModelsCatalog_DiscoveryChannelAndGroupRestrictions(t *testing.T) {
	for _, allowed := range [][]string{{"public-b"}, {"not-in-upstream"}, {}} {
		t.Run("channel="+fmt.Sprint(allowed), func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			group := &f.groups.groups[0]
			group.CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}
			group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"public-b", "public-a", "absent"}}
			f.upstream.bodies[1] = `{"data":[{"id":"private-upstream-a"},{"id":"private-upstream-b"}]}`
			channels := service.NewChannelService(&gatewayModelsChannelRepoStub{
				channels: []service.Channel{{
					ID: 1, Status: service.StatusActive, RestrictModels: true,
					BillingModelSource: service.BillingModelSourceRequested, GroupIDs: []int64{group.ID},
					ModelPricing: []service.ChannelModelPricing{{Platform: service.PlatformOpenAI, Models: allowed}},
				}},
				groupPlatforms: map[int64]string{group.ID: service.PlatformOpenAI},
			}, nil, nil, nil, nil)
			f.handler.gatewayService = newGatewayHandlerModelsTestServiceWithDeps(f.inventory, nil, channels)
			f.handler.openAIGatewayService = service.NewOpenAIGatewayService(
				codexModelsFailoverAccountRepo{accounts: f.inventory.byGroup[group.ID]},
				nil, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeSimple},
				nil, nil, nil, nil, nil, f.upstream, nil, nil, nil, nil, channels,
			)
			want := []string{}
			if len(allowed) > 0 && allowed[0] == "public-b" {
				want = []string{"public-b"}
			}
			assertGroupModelsCatalogForTest(t, f, want)
			require.Equal(t, []int64{1}, f.upstream.accountIDs())
			require.Zero(t, f.inventory.calls)
		})
	}
}

func TestGroupModelsCatalog_ErrorsPreserveStatusAndSource(t *testing.T) {
	for _, tc := range []struct {
		name         string
		configure    func(*groupModelsFixture)
		status       int
		errorType    string
		wantUpstream bool
	}{
		{name: "discovery not configured", configure: func(f *groupModelsFixture) {
			f.handler.openAIGatewayService = nil
		}, status: http.StatusInternalServerError, errorType: "api_error"},
		{name: "local inventory", configure: func(f *groupModelsFixture) {
			f.groups.groups[0].CodexModelsManifestConfig.Enabled = false
			f.inventory.err = infraerrors.New(http.StatusServiceUnavailable, "INVENTORY_UNAVAILABLE", "Inventory is unavailable")
		}, status: http.StatusServiceUnavailable, errorType: "api_error"},
		{name: "fallback inventory", configure: func(f *groupModelsFixture) {
			f.groups.groups[0].CodexModelsManifestConfig.AccountIDs = []int64{99}
			f.inventory.err = infraerrors.New(http.StatusServiceUnavailable, "INVENTORY_UNAVAILABLE", "Inventory is unavailable")
		}, status: http.StatusServiceUnavailable, errorType: "api_error"},
		{name: "composite inventory", configure: func(f *groupModelsFixture) {
			f.groups.groups[0].Platform = service.PlatformComposite
			f.inventory.err = errors.New("composite inventory unavailable")
			routes := &gatewayModelsRouteRepoStub{routes: []service.CompositeModelRoute{{PublicModel: "route-only", MatchType: service.CompositeRouteMatchExact, Enabled: true}}}
			f.handler.gatewayService = newGatewayModelsHandlerForTest(f.inventory, routes).gatewayService
		}, status: http.StatusInternalServerError, errorType: "api_error"},
		{name: "composite routes", configure: func(f *groupModelsFixture) {
			f.groups.groups[0].Platform = service.PlatformComposite
			routes := &gatewayModelsRouteRepoStub{err: errors.New("composite routes unavailable")}
			f.handler.gatewayService = newGatewayModelsHandlerForTest(f.inventory, routes).gatewayService
		}, status: http.StatusInternalServerError, errorType: "api_error"},
		{name: "upstream failure", configure: func(f *groupModelsFixture) {
			f.upstream.statuses = map[int64]int{1: http.StatusServiceUnavailable}
		}, status: http.StatusBadGateway, errorType: "upstream_error", wantUpstream: true},
		{name: "missing data", configure: func(f *groupModelsFixture) {
			f.upstream.bodies[1] = `{"error":{"message":"not a catalogue"}}`
		}, status: http.StatusBadGateway, errorType: "upstream_error", wantUpstream: true},
		{name: "null data", configure: func(f *groupModelsFixture) {
			f.upstream.bodies[1] = `{"data":null}`
		}, status: http.StatusBadGateway, errorType: "upstream_error", wantUpstream: true},
		{name: "invalid id", configure: func(f *groupModelsFixture) {
			f.upstream.bodies[1] = `{"data":[{"id":42}]}`
		}, status: http.StatusBadGateway, errorType: "upstream_error", wantUpstream: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			group := &f.groups.groups[0]
			group.CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}
			tc.configure(f)
			user := groupModelsRequestForTest(f.handler)
			admin, c := adminGroupModelsContextForTest(context.Background(), "91", "71")
			f.handler.GetAdminUserGroupModels(c)
			for _, recorder := range []*httptest.ResponseRecorder{user, admin} {
				require.Equal(t, tc.status, recorder.Code, recorder.Body.String())
				var body map[string]any
				require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
				require.Equal(t, float64(tc.status), body["code"])
				require.NotContains(t, body, "data", "errors must not become empty success")
			}
			for _, grouped := range []bool{false, true} {
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
				c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group, GroupID: &group.ID})
				if grouped {
					c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: group}})
				}
				f.handler.Models(c)
				require.Equal(t, tc.status, recorder.Code, recorder.Body.String())
				var body struct {
					Error struct {
						Type string `json:"type"`
					} `json:"error"`
				}
				require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
				require.Equal(t, tc.errorType, body.Error.Type)
			}
			if tc.wantUpstream {
				require.NotEmpty(t, f.upstream.accountIDs())
				require.Zero(t, f.inventory.calls)
			} else {
				require.Empty(t, f.upstream.accountIDs())
			}
		})
	}
}

func TestModelIDsFromGroupCatalog_ValidatesArrayAndIDs(t *testing.T) {
	for _, body := range []string{"", "null", `{}`, `{"error":"denied"}`, `{"Data":[]}`, `{"data":null}`, `{"data":{}}`, `{"data":[null]}`, `{"data":[{}]}`, `{"data":[{"ID":"wrong-field"}]}`, `{"data":[{"id":null}]}`, `{"data":[{"id":42}]}`, `{"data":[{"id":" "}]}`, `{"data":[{"id":"ok"},{"id":""}]}`} {
		t.Run(body, func(t *testing.T) {
			models, err := modelIDsFromGroupCatalog(&service.OpenAIModelsResponse{Body: []byte(body)})
			require.Error(t, err)
			require.Equal(t, http.StatusBadGateway, infraerrors.Code(err))
			require.Nil(t, models)
		})
	}
	_, err := modelIDsFromGroupCatalog(nil)
	require.Error(t, err)
	models, err := modelIDsFromGroupCatalog(&service.OpenAIModelsResponse{Body: []byte(`{"data":[]}`)})
	require.NoError(t, err)
	require.Equal(t, []string{}, models)
	models, err = modelIDsFromGroupCatalog(&service.OpenAIModelsResponse{Body: []byte(`{"data":[{"id":"Provider/Model:high","ID":"not-the-model-id"},{"id":"custom-*"}]}`)})
	require.NoError(t, err)
	require.Equal(t, []string{"Provider/Model:high", "custom-*"}, models)
}

type cancelingGroupModelsHTTPUpstream struct {
	*codexModelsPinnedHTTPUpstream
	cancel context.CancelFunc
}

func (u *cancelingGroupModelsHTTPUpstream) Do(req *http.Request, proxy string, accountID int64, concurrency int) (*http.Response, error) {
	response, err := u.codexModelsPinnedHTTPUpstream.Do(req, proxy, accountID, concurrency)
	u.cancel()
	return response, err
}

func TestGroupModelsCatalog_CancellationDuringDiscovery(t *testing.T) {
	for _, endpoint := range []string{"user", "admin", "gateway", "gateway grouped"} {
		t.Run(endpoint, func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			group := &f.groups.groups[0]
			group.CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}
			f.handler.openAIGatewayService = service.NewOpenAIGatewayService(
				codexModelsFailoverAccountRepo{accounts: f.inventory.byGroup[group.ID]},
				nil, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeSimple},
				nil, nil, nil, nil, nil, &cancelingGroupModelsHTTPUpstream{codexModelsPinnedHTTPUpstream: f.upstream, cancel: cancel},
				nil, nil, nil, nil, nil, nil, nil, nil,
			)
			recorder, c := groupModelsContextForTest(ctx, "71", middleware2.AuthSubject{UserID: groupModelsTestUserID})
			switch endpoint {
			case "user":
				f.handler.GetGroupModels(c)
			case "admin":
				recorder, c = adminGroupModelsContextForTest(ctx, "91", "71")
				f.handler.GetAdminUserGroupModels(c)
			default:
				c.Request = httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/models", nil)
				c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group, GroupID: &group.ID})
				if endpoint == "gateway grouped" {
					c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: group}})
				}
				f.handler.Models(c)
			}
			require.ErrorIs(t, ctx.Err(), context.Canceled)
			require.False(t, c.Writer.Written(), recorder.Body.String())
			require.Equal(t, []int64{1}, f.upstream.accountIDs())
			require.Zero(t, f.inventory.calls)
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
