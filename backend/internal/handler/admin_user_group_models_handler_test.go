package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const adminGroupModelsAdminID int64 = 901

type adminGroupModelsUserRepo struct {
	service.UserRepository
	users  map[int64]*service.User
	reads  []int64
	writes int
}

func (r *adminGroupModelsUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	r.reads = append(r.reads, id)
	user := r.users[id]
	if user == nil {
		return nil, service.ErrUserNotFound
	}
	return user, nil
}

func (r *adminGroupModelsUserRepo) AddGroupToAllowedGroups(context.Context, int64, int64) error {
	r.writes++
	return nil
}

func (r *adminGroupModelsUserRepo) Update(context.Context, *service.User, service.UserUpdateFields) error {
	r.writes++
	return nil
}

func (r *adminGroupModelsUserRepo) UpdateBalance(context.Context, int64, float64) error {
	r.writes++
	return nil
}

func (r *adminGroupModelsUserRepo) DeductBalance(context.Context, int64, float64) error {
	r.writes++
	return nil
}

func adminGroupModelsContextForTest(ctx context.Context, userID, groupID string) (*httptest.ResponseRecorder, *gin.Context) {
	recorder, c := groupModelsContextForTest(ctx, userID, middleware2.AuthSubject{UserID: adminGroupModelsAdminID})
	c.Params = append(c.Params, gin.Param{Key: "group_id", Value: groupID})
	c.Request = httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/admin/users/91/groups/71/models", nil)
	return recorder, c
}

func adminAvailableGroupIDsForTest(t *testing.T, recorder *httptest.ResponseRecorder) []int64 {
	t.Helper()
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var body struct {
		Code int         `json:"code"`
		Data []dto.Group `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Zero(t, body.Code)
	require.NotNil(t, body.Data, "empty group lists must be JSON arrays")
	ids := make([]int64, 0, len(body.Data))
	for _, group := range body.Data {
		ids = append(ids, group.ID)
	}
	return ids
}

func TestGatewayHandlerGetAdminUserGroups_RejectsInvalidIDs(t *testing.T) {
	for _, invalid := range []string{"", "0", "-1", "abc", "1.5", "1e2", " 91", "9223372036854775808"} {
		t.Run(invalid, func(t *testing.T) {
			for _, operation := range []string{"available", "models", "model group"} {
				t.Run(operation, func(t *testing.T) {
					f := newGroupModelsFixtureForTest()
					userID, groupID := invalid, "71"
					if operation == "model group" {
						userID, groupID = "91", invalid
					}
					recorder, c := adminGroupModelsContextForTest(context.Background(), userID, groupID)
					if operation == "available" {
						f.handler.GetAdminUserAvailableGroups(c)
					} else {
						f.handler.GetAdminUserGroupModels(c)
					}
					require.Equal(t, http.StatusBadRequest, recorder.Code)
					require.Zero(t, f.users.calls)
					require.Zero(t, f.groups.calls)
					require.Zero(t, f.inventory.calls)
					require.Empty(t, f.upstream.accountIDs())
				})
			}
		})
	}
}

func TestGatewayHandlerGetAdminUserGroups_TargetUserIsolationAndReadOnly(t *testing.T) {
	f := newGroupModelsFixtureForTest()
	f.groups.groups[0].IsExclusive = true
	f.groups.groups = append(f.groups.groups, service.Group{
		ID: 72, Name: "B", Platform: service.PlatformOpenAI, Status: service.StatusActive, IsExclusive: true,
	})
	f.groups.groups[0].CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}
	f.inventory.byGroup[72] = []service.Account{{
		ID: 2, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, GroupIDs: []int64{72},
		Credentials: map[string]any{"model_mapping": map[string]any{"public-c": "private-c"}},
	}}
	users := &adminGroupModelsUserRepo{users: map[int64]*service.User{
		91:                      {ID: 91, AllowedGroups: []int64{71}},
		92:                      {ID: 92, AllowedGroups: []int64{72}},
		adminGroupModelsAdminID: {ID: adminGroupModelsAdminID, AllowedGroups: []int64{71, 72}},
	}}
	f.handler.apiKeyService = service.NewAPIKeyService(nil, users, f.groups, f.subscriptions, nil, nil, nil)
	for _, tc := range []struct {
		userID  int64
		groupID int64
		models  []string
	}{
		{userID: 91, groupID: 71, models: []string{"public-a"}},
		{userID: 92, groupID: 72, models: []string{"public-c"}},
	} {
		t.Run(strconv.FormatInt(tc.userID, 10), func(t *testing.T) {
			userID := strconv.FormatInt(tc.userID, 10)
			recorder, c := adminGroupModelsContextForTest(context.Background(), userID, "71")
			f.handler.GetAdminUserAvailableGroups(c)
			require.Equal(t, []int64{tc.groupID}, adminAvailableGroupIDsForTest(t, recorder))
			for _, groupID := range []int64{71, 72} {
				recorder, c = adminGroupModelsContextForTest(context.Background(), userID, strconv.FormatInt(groupID, 10))
				f.handler.GetAdminUserGroupModels(c)
				if groupID != tc.groupID {
					require.Equal(t, http.StatusNotFound, recorder.Code)
					require.JSONEq(t, `{"code":404,"message":"Group not found"}`, recorder.Body.String())
				} else {
					require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
					var body struct {
						Data struct {
							GroupID int64    `json:"group_id"`
							Models  []string `json:"models"`
						} `json:"data"`
					}
					require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
					require.Equal(t, tc.groupID, body.Data.GroupID)
					require.Equal(t, tc.models, body.Data.Models)
					require.NotContains(t, recorder.Body.String(), "private-")
					require.NotContains(t, recorder.Body.String(), "sk-local-preview")
				}
				subject, ok := middleware2.GetAuthSubjectFromContext(c)
				require.True(t, ok)
				require.Equal(t, adminGroupModelsAdminID, subject.UserID)
			}
		})
	}
	require.Equal(t, []int64{91, 91, 91, 92, 92, 92}, users.reads)
	require.Zero(t, users.writes)
	require.Equal(t, []int64{71}, users.users[91].AllowedGroups)
	require.Equal(t, []int64{72}, users.users[92].AllowedGroups)
	require.Equal(t, []int64{1}, f.upstream.accountIDs())
}

func TestGatewayHandlerGetAdminUserAvailableGroups_MatchesUserDTO(t *testing.T) {
	f := newGroupModelsFixtureForTest()
	f.groups.groups[0].I18n = domain.GroupI18n{"zh": {Name: "目标分组", Description: "分组说明"}}
	userRecorder, userContext := groupModelsContextForTest(context.Background(), "71", middleware2.AuthSubject{UserID: groupModelsTestUserID})
	userContext.Request.Header.Set("Accept-Language", "zh-CN")
	NewAPIKeyHandler(f.handler.apiKeyService).GetAvailableGroups(userContext)

	adminRecorder, adminContext := adminGroupModelsContextForTest(context.Background(), "91", "71")
	adminContext.Request.Header.Set("Accept-Language", "zh-CN")
	f.handler.GetAdminUserAvailableGroups(adminContext)
	require.Equal(t, http.StatusOK, adminRecorder.Code)
	require.JSONEq(t, userRecorder.Body.String(), adminRecorder.Body.String())
	require.Contains(t, adminRecorder.Body.String(), "目标分组")
	require.NotContains(t, adminRecorder.Body.String(), `"i18n"`)
	require.Equal(t, groupModelsTestUserID, f.users.userID)
	require.Zero(t, f.inventory.calls)
}

func TestGatewayHandlerGetAdminUserGroups_RejectsUnavailableGroups(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*groupModelsFixture)
	}{
		{name: "missing", mutate: func(f *groupModelsFixture) { f.groups.groups = nil }},
		{name: "inactive", mutate: func(f *groupModelsFixture) { f.groups.groups[0].Status = service.StatusDisabled }},
		{name: "exclusive", mutate: func(f *groupModelsFixture) { f.groups.groups[0].IsExclusive = true }},
		{name: "restricted public", mutate: func(f *groupModelsFixture) { f.users.user.RestrictPublicGroups = true }},
		{name: "source only subscription", mutate: func(f *groupModelsFixture) {
			f.groups.groups[0].SubscriptionType = service.SubscriptionTypeSubscription
			f.groups.groups[0].Extra = domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{72}}}
			f.users.user.AllowedGroups = []int64{71}
			f.subscriptions.subscriptions = []service.UserSubscription{{
				UserID: 91, GroupID: 71, Status: service.SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour),
			}}
		}},
		{name: "no subscription", mutate: func(f *groupModelsFixture) {
			f.groups.groups[0].SubscriptionType = service.SubscriptionTypeSubscription
		}},
		{name: "expired subscription", mutate: func(f *groupModelsFixture) {
			f.groups.groups[0].SubscriptionType = service.SubscriptionTypeSubscription
			f.users.user.AllowedGroups = []int64{71}
			f.subscriptions.subscriptions = []service.UserSubscription{{
				UserID: 91, GroupID: 71, Status: service.SubscriptionStatusActive, ExpiresAt: time.Now().Add(-time.Hour),
			}}
		}},
		{name: "another user subscription", mutate: func(f *groupModelsFixture) {
			f.groups.groups[0].SubscriptionType = service.SubscriptionTypeSubscription
			f.subscriptions.subscriptions = []service.UserSubscription{{
				UserID: 92, GroupID: 71, Status: service.SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour),
			}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			f.groups.groups[0].CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}
			tc.mutate(f)
			recorder, c := adminGroupModelsContextForTest(context.Background(), "91", "71")
			f.handler.GetAdminUserAvailableGroups(c)
			require.Empty(t, adminAvailableGroupIDsForTest(t, recorder))

			recorder, c = adminGroupModelsContextForTest(context.Background(), "91", "71")
			f.handler.GetAdminUserGroupModels(c)
			require.Equal(t, http.StatusNotFound, recorder.Code)
			require.JSONEq(t, `{"code":404,"message":"Group not found"}`, recorder.Body.String())
			require.Equal(t, groupModelsTestUserID, f.users.userID)
			require.Zero(t, f.inventory.calls)
			require.Empty(t, f.upstream.accountIDs())
		})
	}
}

func TestGatewayHandlerGetAdminUserGroupModels_AllowlistAndSubscriptionScope(t *testing.T) {
	for _, tc := range []struct {
		name         string
		subscription bool
		models       []string
		want         []string
	}{
		{name: "ordered", models: []string{"public-b", "missing", "public-a"}, want: []string{"public-b", "public-a"}},
		{name: "wildcard", models: []string{"public-*"}, want: []string{"public-a", "public-b"}},
		{name: "empty", models: []string{}, want: []string{}},
		{name: "subscription including self", subscription: true, models: []string{"public-a"}, want: []string{"public-a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			f.groups.groups[0].IsExclusive = true
			f.users.user.AllowedGroups = []int64{71}
			f.groups.groups[0].ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: tc.models}
			if tc.subscription {
				f.groups.groups[0].SubscriptionType = service.SubscriptionTypeSubscription
				f.groups.groups[0].Extra = domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{72, 71}}}
				f.subscriptions.subscriptions = []service.UserSubscription{{
					UserID: 91, GroupID: 71, Status: service.SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour),
				}}
			}
			recorder, c := adminGroupModelsContextForTest(context.Background(), "91", "71")
			f.handler.GetAdminUserGroupModels(c)
			require.Equal(t, tc.want, groupModelsIDsForTest(t, recorder))
			require.Equal(t, groupModelsTestUserID, f.users.userID)
			require.Empty(t, f.upstream.accountIDs())
		})
	}
}

func TestGatewayHandlerGetAdminUserGroups_MissingTarget(t *testing.T) {
	for _, operation := range []string{"available", "models"} {
		t.Run(operation, func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			f.users.err = service.ErrUserNotFound
			recorder, c := adminGroupModelsContextForTest(context.Background(), "93", "71")
			if operation == "available" {
				f.handler.GetAdminUserAvailableGroups(c)
			} else {
				f.handler.GetAdminUserGroupModels(c)
			}
			require.Equal(t, http.StatusNotFound, recorder.Code, recorder.Body.String())
			require.Equal(t, int64(93), f.users.userID)
			require.Zero(t, f.groups.calls)
			require.Zero(t, f.inventory.calls)
			require.Empty(t, f.upstream.accountIDs())
		})
	}
}
