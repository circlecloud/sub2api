package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type channelModelMappingImportAdminService struct {
	*stubAdminService
	accounts       []service.Account
	groupPlatforms map[int64]string
}

func (s *channelModelMappingImportAdminService) ListAccounts(_ context.Context, page, pageSize int, filters service.AccountListFilters, sortBy, sortOrder string) ([]service.Account, int64, error) {
	s.lastListAccounts.page = page
	s.lastListAccounts.pageSize = pageSize
	s.lastListAccounts.filters = filters
	s.lastListAccounts.sortBy = sortBy
	s.lastListAccounts.sortOrder = sortOrder
	s.lastListAccounts.calls++

	groupSet := parseTestGroupFilter(filters.GroupIDs)
	out := make([]service.Account, 0, len(s.accounts))
	for _, account := range s.accounts {
		if strings.TrimSpace(filters.Platform) != "" && account.Platform != filters.Platform {
			continue
		}
		if len(groupSet) > 0 && !testAccountInAnyGroup(account, groupSet) {
			continue
		}
		out = append(out, account)
	}
	if pageSize <= 0 {
		return out, int64(len(out)), nil
	}
	start := (page - 1) * pageSize
	if start >= len(out) {
		return []service.Account{}, int64(len(out)), nil
	}
	end := start + pageSize
	if end > len(out) {
		end = len(out)
	}
	return out[start:end], int64(len(out)), nil
}

func (s *channelModelMappingImportAdminService) GetGroup(_ context.Context, id int64) (*service.Group, error) {
	platform := service.PlatformOpenAI
	if configured, ok := s.groupPlatforms[id]; ok {
		platform = configured
	}
	return &service.Group{ID: id, Platform: platform, Status: service.StatusActive}, nil
}

func parseTestGroupFilter(raw string) map[int64]struct{} {
	out := map[int64]struct{}{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.ParseInt(part, 10, 64)
		if err == nil && id > 0 {
			out[id] = struct{}{}
		}
	}
	return out
}

func testAccountInAnyGroup(account service.Account, groupSet map[int64]struct{}) bool {
	for _, groupID := range account.GroupIDs {
		if _, ok := groupSet[groupID]; ok {
			return true
		}
	}
	return false
}

func setupChannelModelMappingImportRouter(svc service.AdminService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := NewChannelHandler(nil, nil, nil, svc)
	router.POST("/api/v1/admin/channels/model-mapping/import", handler.ImportModelMapping)
	return router
}

func postChannelModelMappingImport(t *testing.T, router *gin.Engine, body string) (int, channelModelMappingImportResponse) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/channels/model-mapping/import", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	var resp struct {
		Data channelModelMappingImportResponse `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return rec.Code, resp.Data
}

func TestChannelHandlerImportModelMappingAntigravityUsesInheritedCatalog(t *testing.T) {
	svc := &channelModelMappingImportAdminService{stubAdminService: newStubAdminService(), accounts: []service.Account{{ID: 1, Platform: service.PlatformAntigravity, GroupIDs: []int64{1}}}, groupPlatforms: map[int64]string{1: service.PlatformAntigravity}}
	h := NewChannelHandler(nil, nil, nil, svc)
	h.SetSettingService(service.NewSettingService(newSettingHandlerRepoStub(map[string]string{service.SettingKeyAntigravityModelIDs: `["hydrogen-inherited"]`}), nil))
	router := gin.New()
	router.POST("/api/v1/admin/channels/model-mapping/import", h.ImportModelMapping)
	code, data := postChannelModelMappingImport(t, router, `{"platform":"antigravity","group_ids":[1],"existing_mapping":{"retained":"upstream-retained"},"mode":"fill_missing"}`)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "upstream-retained", data.Mapping["retained"])
	require.Equal(t, map[string]string{
		"retained":           "upstream-retained",
		"hydrogen-inherited": "hydrogen-inherited",
	}, data.Mapping)
}

func TestChannelHandlerImportModelMappingPreservesExistingAndFillsMissing(t *testing.T) {
	svc := &channelModelMappingImportAdminService{
		stubAdminService: newStubAdminService(),
		accounts: []service.Account{
			{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, GroupIDs: []int64{1}, Credentials: map[string]any{"model_mapping": map[string]any{"old-source": "upstream-old", "model-a": "upstream-a"}}},
			{ID: 2, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, GroupIDs: []int64{2}, Credentials: map[string]any{"model_mapping": map[string]any{"old-source": "upstream-old"}}},
		},
	}
	router := setupChannelModelMappingImportRouter(svc)

	code, data := postChannelModelMappingImport(t, router, `{"platform":"openai","group_ids":[1,2],"existing_mapping":{"old-source":"old-target"},"mode":"fill_missing"}`)

	require.Equal(t, http.StatusOK, code)
	require.Equal(t, map[string]string{"old-source": "old-target", "model-a": "model-a"}, data.Mapping)
	require.Equal(t, 1, data.ImportedCount)
	require.Equal(t, 1, data.SkippedCount)
	require.Equal(t, 2, data.SourceAccountCount)
	require.Empty(t, svc.lastListAccounts.filters.Platform)
	require.Equal(t, "1,2", svc.lastListAccounts.filters.GroupIDs)
}

func TestChannelHandlerImportModelMappingDeduplicatesAndSortsModels(t *testing.T) {
	svc := &channelModelMappingImportAdminService{
		stubAdminService: newStubAdminService(),
		accounts: []service.Account{
			{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, GroupIDs: []int64{7}, Credentials: map[string]any{"model_mapping": map[string]any{"model-b": "upstream-b", "model-a": "upstream-a"}}},
			{ID: 2, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, GroupIDs: []int64{7}, Credentials: map[string]any{"model_mapping": map[string]any{"model-b": "upstream-b", "model-c": "upstream-c"}}},
		},
	}
	router := setupChannelModelMappingImportRouter(svc)

	code, data := postChannelModelMappingImport(t, router, `{"platform":"openai","group_ids":[7]}`)

	require.Equal(t, http.StatusOK, code)
	require.Equal(t, map[string]string{"model-a": "model-a", "model-b": "model-b", "model-c": "model-c"}, data.Mapping)
	require.Equal(t, 3, data.ImportedCount)
	require.Equal(t, 0, data.SkippedCount)
}

func TestChannelHandlerImportModelMappingRejectsEmptyGroupIDs(t *testing.T) {
	router := setupChannelModelMappingImportRouter(&channelModelMappingImportAdminService{stubAdminService: newStubAdminService()})

	code, _ := postChannelModelMappingImport(t, router, `{"platform":"kiro","group_ids":[]}`)

	require.Equal(t, http.StatusBadRequest, code)
}

func TestChannelHandlerImportModelMappingKiroTargetUsesEligibleSourceGroups(t *testing.T) {
	for _, sourcePlatform := range []string{service.PlatformKiro, service.PlatformComposite, service.PlatformOpenAI} {
		t.Run(sourcePlatform, func(t *testing.T) {
			svc := &channelModelMappingImportAdminService{
				stubAdminService: newStubAdminService(),
				accounts: []service.Account{
					{ID: 1, Platform: service.PlatformKiro, Type: service.AccountTypeOAuth, GroupIDs: []int64{9}},
				},
				groupPlatforms: map[int64]string{9: sourcePlatform},
			}
			router := setupChannelModelMappingImportRouter(svc)

			code, data := postChannelModelMappingImport(t, router, `{"platform":"kiro","group_ids":[9]}`)

			require.Equal(t, http.StatusOK, code)
			if sourcePlatform == service.PlatformOpenAI {
				require.Empty(t, data.Mapping)
				require.Zero(t, data.SourceAccountCount)
				return
			}
			require.Contains(t, data.Mapping, "claude-sonnet-4.6")
			require.Equal(t, "claude-sonnet-4.6", data.Mapping["claude-sonnet-4.6"])
			require.Equal(t, 1, data.SourceAccountCount)
		})
	}
}

func TestChannelHandlerImportModelMappingImportsKiroModelsEvenWithStaleAccountMapping(t *testing.T) {
	svc := &channelModelMappingImportAdminService{
		stubAdminService: newStubAdminService(),
		accounts: []service.Account{
			{
				ID:       1,
				Platform: service.PlatformKiro,
				Type:     service.AccountTypeOAuth,
				GroupIDs: []int64{9},
				Credentials: map[string]any{
					"model_mapping": map[string]any{
						"stale-client-model": "stale-upstream-model",
					},
				},
			},
		},
		groupPlatforms: map[int64]string{9: service.PlatformKiro},
	}
	router := setupChannelModelMappingImportRouter(svc)

	code, data := postChannelModelMappingImport(t, router, `{"platform":"kiro","group_ids":[9]}`)

	require.Equal(t, http.StatusOK, code)
	require.Contains(t, data.Mapping, "claude-sonnet-4.6")
	require.Equal(t, "claude-sonnet-4.6", data.Mapping["claude-sonnet-4.6"])
	require.NotContains(t, data.Mapping, "stale-client-model")
}

func TestChannelHandlerImportModelMappingUsesTargetAccountPool(t *testing.T) {
	for _, platform := range []string{service.PlatformOpenAI, service.PlatformAnthropic} {
		t.Run(platform, func(t *testing.T) {
			svc := &channelModelMappingImportAdminService{
				stubAdminService: newStubAdminService(),
				accounts: []service.Account{
					{ID: 1, Platform: service.PlatformKiro, Type: service.AccountTypeOAuth, GroupIDs: []int64{7}},
					{ID: 2, Platform: platform, Type: service.AccountTypeAPIKey, GroupIDs: []int64{7}, Credentials: map[string]any{"model_mapping": map[string]any{"native-alias": "upstream"}}},
				},
				groupPlatforms: map[int64]string{7: service.PlatformComposite},
			}
			router := setupChannelModelMappingImportRouter(svc)

			body := `{"platform":"` + platform + `","group_ids":[7]}`
			code, data := postChannelModelMappingImport(t, router, body)

			require.Equal(t, http.StatusOK, code)
			require.Equal(t, map[string]string{"native-alias": "native-alias"}, data.Mapping)
			require.Equal(t, 1, data.SourceAccountCount)
		})
	}
}

func TestChannelHandlerImportModelMappingPaginatesAllMatchedAccounts(t *testing.T) {
	accounts := make([]service.Account, channelModelMappingImportAccountPageSize+1)
	for i := range accounts {
		accounts[i] = service.Account{
			ID:       int64(i + 1),
			Platform: service.PlatformOpenAI,
			Type:     service.AccountTypeOAuth,
			GroupIDs: []int64{7},
			Credentials: map[string]any{
				"model_mapping": map[string]any{"shared-model": "upstream"},
			},
		}
	}
	svc := &channelModelMappingImportAdminService{
		stubAdminService: newStubAdminService(),
		accounts:         accounts,
	}
	router := setupChannelModelMappingImportRouter(svc)

	code, data := postChannelModelMappingImport(t, router, `{"platform":"openai","group_ids":[7]}`)

	require.Equal(t, http.StatusOK, code)
	require.Equal(t, map[string]string{"shared-model": "shared-model"}, data.Mapping)
	require.Equal(t, channelModelMappingImportAccountPageSize+1, data.SourceAccountCount)
	require.GreaterOrEqual(t, svc.lastListAccounts.calls, 2)
}

func TestChannelHandlerImportModelMappingReturnsExistingWhenNoModels(t *testing.T) {
	svc := &channelModelMappingImportAdminService{
		stubAdminService: newStubAdminService(),
		accounts:         []service.Account{},
	}
	router := setupChannelModelMappingImportRouter(svc)

	code, data := postChannelModelMappingImport(t, router, `{"platform":"custom","group_ids":[9],"existing_mapping":{"old-source":"old-target"}}`)

	require.Equal(t, http.StatusOK, code)
	require.Equal(t, map[string]string{"old-source": "old-target"}, data.Mapping)
	require.Equal(t, 0, data.ImportedCount)
	require.Equal(t, 0, data.SkippedCount)
	require.Equal(t, 0, data.SourceAccountCount)
}
