package admin

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestGroupRequestValidationAcceptsKiroPlatform(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		adminSvc := newStubAdminService()
		router := setupGroupMutationRouter(adminSvc)
		body := []byte(`{"name":"kiro-group","platform":"kiro","rate_multiplier":1}`)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/groups", bytes.NewReader(body))
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		require.Len(t, adminSvc.createdGroups, 1)
		require.Equal(t, service.PlatformKiro, adminSvc.createdGroups[0].Platform)
	})

	t.Run("update", func(t *testing.T) {
		adminSvc := newStubAdminService()
		router := setupGroupMutationRouter(adminSvc)
		body := []byte(`{"platform":"kiro"}`)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/groups/42", bytes.NewReader(body))
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		require.Len(t, adminSvc.updatedGroups, 1)
		require.Equal(t, service.PlatformKiro, adminSvc.updatedGroups[0].Platform)
	})
}
