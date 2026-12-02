package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type groupCapacitySummaryServiceStub struct {
	results []service.GroupCapacitySummary
	err     error
	calls   int
}

func (s *groupCapacitySummaryServiceStub) GetAllGroupCapacity(ctx context.Context) ([]service.GroupCapacitySummary, error) {
	s.calls++
	return s.results, s.err
}

func setupGroupCapacitySummaryRouter(capacitySvc groupCapacitySummaryService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := NewGroupHandler(newStubAdminService(), nil, capacitySvc)
	router.GET("/api/v1/admin/groups/capacity-summary", handler.GetCapacitySummary)
	return router
}

func TestGroupHandlerGetCapacitySummary_Success(t *testing.T) {
	capacitySvc := &groupCapacitySummaryServiceStub{
		results: []service.GroupCapacitySummary{
			{
				GroupID:         11,
				ConcurrencyUsed: 2,
				ConcurrencyMax:  5,
				SessionsUsed:    3,
				SessionsMax:     8,
				RPMUsed:         50,
				RPMMax:          120,
			},
			{
				GroupID:         12,
				ConcurrencyUsed: 1,
				ConcurrencyMax:  4,
				SessionsUsed:    0,
				SessionsMax:     6,
				RPMUsed:         25,
				RPMMax:          90,
			},
		},
	}
	router := setupGroupCapacitySummaryRouter(capacitySvc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/groups/capacity-summary", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, capacitySvc.calls)

	var resp struct {
		Code    int                            `json:"code"`
		Message string                         `json:"message"`
		Data    []service.GroupCapacitySummary `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.Equal(t, "success", resp.Message)
	require.Equal(t, capacitySvc.results, resp.Data)
}

func TestGroupHandlerGetCapacitySummary_ServiceError(t *testing.T) {
	capacitySvc := &groupCapacitySummaryServiceStub{err: errors.New("boom")}
	router := setupGroupCapacitySummaryRouter(capacitySvc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/groups/capacity-summary", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Equal(t, 1, capacitySvc.calls)

	var resp struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, http.StatusInternalServerError, resp.Code)
	require.Equal(t, "Failed to get group capacity summary", resp.Message)
}

func setupGroupMutationRouter(adminSvc *stubAdminService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := NewGroupHandler(adminSvc, nil, nil)
	router.POST("/api/v1/admin/groups", handler.Create)
	router.PUT("/api/v1/admin/groups/:id", handler.Update)
	router.POST("/api/v1/admin/groups/bulk-update", handler.BulkUpdateGroups)
	return router
}

func setupGroupBulkUpdateRouter(adminSvc *stubAdminService) *gin.Engine {
	return setupGroupMutationRouter(adminSvc)
}

func TestGroupHandlerCreateGroup_PassesSubscriptionConcurrency(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupGroupMutationRouter(adminSvc)
	body := []byte(`{
		"name": "subscription-group",
		"rate_multiplier": 1,
		"subscription_type": "subscription",
		"subscription_concurrency": 7
	}`)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/groups", bytes.NewReader(body))
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, adminSvc.createdGroups, 1)
	require.Equal(t, 7, adminSvc.createdGroups[0].SubscriptionConcurrency)
}

func TestGroupHandlerUpdateGroup_PassesSubscriptionConcurrency(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupGroupMutationRouter(adminSvc)
	body := []byte(`{"subscription_concurrency": 3}`)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/groups/42", bytes.NewReader(body))
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, []int64{42}, adminSvc.updatedGroupIDs)
	require.Len(t, adminSvc.updatedGroups, 1)
	require.NotNil(t, adminSvc.updatedGroups[0].SubscriptionConcurrency)
	require.Equal(t, 3, *adminSvc.updatedGroups[0].SubscriptionConcurrency)
}

func TestGroupHandlerUpdateGroupPassesExtraPatch(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupGroupMutationRouter(adminSvc)
	body := []byte(`{"extra":{"subscription":{"reset_type":"calendar","concurrency":5}}}`)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/groups/42", bytes.NewReader(body))
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, adminSvc.updatedGroups, 1)
	require.NotNil(t, adminSvc.updatedGroups[0].Extra)
	require.Equal(t, domain.SubscriptionResetTypeCalendar, adminSvc.updatedGroups[0].Extra.Subscription.ResetType)
	require.Equal(t, 5, *adminSvc.updatedGroups[0].Extra.Subscription.Concurrency)
}

func TestGroupHandlerUpdateGroupAcceptsUnknownExtraFields(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupGroupMutationRouter(adminSvc)
	body := []byte(`{"extra":{"future":{"version":2},"subscription":{"future_key":"keep","reset_type":"calendar"}}}`)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/groups/42", bytes.NewReader(body))
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, adminSvc.updatedGroups, 1)
	require.NotNil(t, adminSvc.updatedGroups[0].Extra)
	raw, err := json.Marshal(adminSvc.updatedGroups[0].Extra)
	require.NoError(t, err)
	require.JSONEq(t, `{"future":{"version":2},"subscription":{"future_key":"keep","reset_type":"calendar"}}`, string(raw))
}

func TestGroupHandlerBulkUpdateGroups_PassesFieldMaskPatch(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupGroupBulkUpdateRouter(adminSvc)
	body := []byte(`{
		"group_ids": [1, 2],
		"field_mask": ["status", "rate_multiplier", "fallback_group_id", "copy_accounts_from_group_ids"],
		"patch": {
			"status": "inactive",
			"rate_multiplier": 1.25,
			"fallback_group_id": null,
			"copy_accounts_from_group_ids": [10, 11]
		}
	}`)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/groups/bulk-update", bytes.NewReader(body))
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, adminSvc.lastBulkUpdateGroups)
	require.Equal(t, []int64{1, 2}, adminSvc.lastBulkUpdateGroups.GroupIDs)
	require.Equal(t, []string{"status", "rate_multiplier", "fallback_group_id", "copy_accounts_from_group_ids"}, adminSvc.lastBulkUpdateGroups.FieldMask)
	require.Equal(t, "inactive", adminSvc.lastBulkUpdateGroups.Patch.Status)
	require.NotNil(t, adminSvc.lastBulkUpdateGroups.Patch.RateMultiplier)
	require.InDelta(t, 1.25, *adminSvc.lastBulkUpdateGroups.Patch.RateMultiplier, 0.0001)
	require.Nil(t, adminSvc.lastBulkUpdateGroups.Patch.FallbackGroupID)
	require.Equal(t, []int64{10, 11}, adminSvc.lastBulkUpdateGroups.Patch.CopyAccountsFromGroupIDs)

	var resp struct {
		Code int                            `json:"code"`
		Data service.BulkUpdateGroupsResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.Equal(t, 2, resp.Data.Success)
}

func TestGroupHandlerBulkUpdateGroups_RejectsEmptyFieldMask(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupGroupBulkUpdateRouter(adminSvc)
	body := []byte(`{"group_ids": [1], "field_mask": [], "patch": {"status": "inactive"}}`)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/groups/bulk-update", bytes.NewReader(body))
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Nil(t, adminSvc.lastBulkUpdateGroups)
}
