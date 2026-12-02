package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type userAPIKeyRoutesAdminStub struct {
	service.AdminService
}

func (s *userAPIKeyRoutesAdminStub) GetUserAPIKeys(context.Context, int64, int, int, string, string, service.APIKeyListFilters) ([]service.APIKey, int64, error) {
	return []service.APIKey{
		{ID: 10, GroupRoute: &service.APIKeyGroupRoute{GroupIDs: []int64{9, 2}, Groups: []*service.Group{{ID: 9, Name: "Inactive", Status: "inactive"}, {ID: 2, Name: "Active", Status: "active"}}}},
		{ID: 20},
	}, 43, nil
}

func TestAdminUserAPIKeysResponseIncludesOrderedGroupRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := NewUserHandler(&userAPIKeyRoutesAdminStub{}, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/admin/users/:id/api-keys", handler.GetUserAPIKeys)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/admin/users/7/api-keys?page=3&page_size=2", nil))
	require.Equal(t, http.StatusOK, recorder.Code)
	var body struct {
		Data struct {
			Total    int64 `json:"total"`
			Page     int   `json:"page"`
			PageSize int   `json:"page_size"`
			Items    []struct {
				ID      int64 `json:"id"`
				Enabled bool  `json:"multi_group_routing_enabled"`
				Route   *struct {
					GroupIDs []int64 `json:"group_ids"`
					Groups   []struct {
						ID   int64  `json:"id"`
						Name string `json:"name"`
					} `json:"groups"`
				} `json:"group_route"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Equal(t, int64(43), body.Data.Total)
	require.Equal(t, 3, body.Data.Page)
	require.Equal(t, 2, body.Data.PageSize)
	require.Len(t, body.Data.Items, 2)
	require.Equal(t, int64(10), body.Data.Items[0].ID)
	require.True(t, body.Data.Items[0].Enabled)
	require.NotNil(t, body.Data.Items[0].Route)
	require.Equal(t, []int64{9, 2}, body.Data.Items[0].Route.GroupIDs)
	require.Len(t, body.Data.Items[0].Route.Groups, 2)
	require.Equal(t, "Inactive", body.Data.Items[0].Route.Groups[0].Name)
	require.False(t, body.Data.Items[1].Enabled)
	require.Nil(t, body.Data.Items[1].Route)
}
