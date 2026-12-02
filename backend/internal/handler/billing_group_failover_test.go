package handler

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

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
