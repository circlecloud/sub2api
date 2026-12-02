package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestApplyRouteGroupSelectionModelInventoryHintPreservesCandidateOrder(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groups := []*service.Group{
		{ID: 11, Name: "free", Platform: service.PlatformOpenAI, Status: service.StatusActive},
		{ID: 27, Name: "plus", Platform: service.PlatformOpenAI, Status: service.StatusActive},
	}
	state := service.NewAPIKeyGroupRouteState(groups)
	candidates := []*service.APIKeyGroupSelection{{Group: groups[0]}, {Group: groups[1], SortOrder: 1}}
	originalCandidates := append([]*service.APIKeyGroupSelection(nil), candidates...)
	for i, candidate := range candidates {
		require.False(t, candidate.Group.ModelAllowlist.Enabled)
		state.SetSelectionAt(i, candidate)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-6.1-sol"}`))
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{Group: groups[0], GroupID: &groups[0].ID})
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), candidates)
	c.Set(string(middleware.ContextKeyBillingGroupRouteState), state)
	c.Set(string(middleware.ContextKeyBillingGroupSelection), candidates[0])
	_, captured := middleware.CaptureBillingGroupRequestModels(c)
	require.True(t, captured)

	applyRouteGroupSelection(c, candidates[1])

	selected, ok := middleware.GetBillingGroupSelectionFromContext(c)
	require.True(t, ok)
	require.Same(t, originalCandidates[0], selected)
	selectedKey, ok := middleware.GetAPIKeyFromContext(c)
	require.True(t, ok)
	require.Equal(t, groups[0].ID, *selectedKey.GroupID)
	remaining, ok := middleware.GetBillingGroupCandidatesFromContext(c)
	require.True(t, ok)
	require.Equal(t, originalCandidates, remaining)
	require.Empty(t, state.PublicFailures(), "inventory must not diagnose account compatibility")
	require.False(t, state.SelectionProcessed(selected))
}


