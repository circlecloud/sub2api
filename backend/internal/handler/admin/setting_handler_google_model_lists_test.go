//go:build unit

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSettingHandlerGoogleModelListAccounts_ReturnsCandidateArrayAndSupportsOmittedTier(t *testing.T) {
	for _, query := range []string{"?tier=paid&q=source", "?q=source"} {
		t.Run(query, func(t *testing.T) {
			svc := &googleModelListHandlerStub{candidates: []service.GoogleModelListAccountCandidate{{
				ID: 7, Name: "source", Email: "source@example.com", PlanType: "Pro", Type: "oauth", Status: "active",
			}}}
			h := &SettingHandler{}
			h.SetGoogleModelListService(svc)
			router := googleModelListTestRouter(h)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/google/model-lists/accounts"+query, nil))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var envelope struct {
				Data []GoogleModelListAccountCandidateDTO `json:"data"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
			require.Len(t, envelope.Data, 1)
			require.Equal(t, int64(7), envelope.Data[0].ID)
			require.Equal(t, "source@example.com", envelope.Data[0].Email)
			require.Equal(t, "source", svc.query)
			if strings.Contains(query, "tier=") {
				require.Equal(t, "paid", svc.tier)
			} else {
				require.Empty(t, svc.tier)
			}
		})
	}
}

func TestSettingHandlerGoogleModelListSync_ReturnsCompleteSettingsAndCommitError(t *testing.T) {
	free, paid := []string{}, []string{"paid-new"}
	settings := &service.GoogleSettings{
		AntigravityModelIDs: []string{"public"}, AntigravityFreeModelIDs: &free, AntigravityPaidModelIDs: &paid,
		AntigravityHiddenQuotaWindows: []service.AntigravityHiddenQuotaWindow{{GroupKey: "argon", Window: "weekly"}},
	}
	svc := &googleModelListHandlerStub{settings: settings}
	router := googleModelListTestRouter(&SettingHandler{googleModelListService: svc})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/google/model-lists/sync", strings.NewReader(`{"tier":"paid","account_id":7}`)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var envelope struct {
		Data *service.GoogleSettings `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
	require.Equal(t, settings, envelope.Data)
	require.Equal(t, int64(7), svc.accountID)
	require.Equal(t, "paid", svc.tier)

	svc.err = infraerrors.InternalServer("GOOGLE_SETTINGS_COMMITTED_READ_FAILED", "设置已保存，但读取结果失败")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/google/model-lists/sync", strings.NewReader(`{"tier":"free","account_id":7}`)))
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Contains(t, rec.Body.String(), `"reason":"GOOGLE_SETTINGS_COMMITTED_READ_FAILED"`)
}

func TestSettingHandlerGoogleModelLists_InvalidRequestsDoNotCallService(t *testing.T) {
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/google/model-lists/accounts?tier=unknown", ""},
		{http.MethodPost, "/google/model-lists/sync", `{}`},
		{http.MethodPost, "/google/model-lists/sync", `{"tier":"free","account_id":0}`},
		{http.MethodPost, "/google/model-lists/sync", `{"tier":"free","account_id":-1}`},
		{http.MethodPost, "/google/model-lists/sync", `{"tier":"unknown","account_id":7}`},
		{http.MethodPost, "/google/model-lists/sync", `{`},
	} {
		t.Run(tc.path+tc.body, func(t *testing.T) {
			svc := &googleModelListHandlerStub{}
			router := googleModelListTestRouter(&SettingHandler{googleModelListService: svc})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Zero(t, svc.calls)
		})
	}
}

func googleModelListTestRouter(h *SettingHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/google/model-lists/accounts", h.SearchGoogleModelListAccounts)
	r.POST("/google/model-lists/sync", h.SyncGoogleModelList)
	return r
}

type googleModelListHandlerStub struct {
	candidates []service.GoogleModelListAccountCandidate
	settings   *service.GoogleSettings
	err        error
	tier       string
	query      string
	accountID  int64
	calls      int
}

func (s *googleModelListHandlerStub) SearchCandidates(_ context.Context, tier, query string) ([]service.GoogleModelListAccountCandidate, error) {
	s.calls++
	s.tier, s.query = tier, query
	return s.candidates, s.err
}

func (s *googleModelListHandlerStub) Sync(_ context.Context, tier string, accountID int64) (*service.GoogleSettings, error) {
	s.calls++
	s.tier, s.accountID = tier, accountID
	return s.settings, s.err
}
