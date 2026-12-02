package admin

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type excelSettingsModelListStub struct {
	calls     int
	tier      string
	accountID int64
	err       error
}

func (s *excelSettingsModelListStub) SearchCandidates(_ context.Context, tier, q string) ([]service.OpenAIModelListAccountCandidate, error) {
	s.calls++
	s.tier = tier
	return []service.OpenAIModelListAccountCandidate{{ID: 7, Name: "Excel shadow", Type: "oauth", PlanType: "free"}}, s.err
}
func (s *excelSettingsModelListStub) Sync(_ context.Context, tier string, id int64) ([]string, error) {
	s.calls++
	s.tier = tier
	s.accountID = id
	return []string{"model-live"}, s.err
}

func TestExcelSettingsModelListHandlers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &excelSettingsModelListStub{}
	h := &SettingHandler{}
	h.SetOpenAIExcelModelListService(svc)
	router := gin.New()
	router.GET("/accounts", h.SearchOpenAIExcelModelListAccounts)
	router.POST("/sync", h.SyncOpenAIExcelModelList)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/accounts?tier=free&q=Excel", nil))
	require.Equal(t, 200, rec.Code)
	require.Contains(t, rec.Body.String(), `"type":"oauth"`)
	for _, body := range []string{`{"tier":"invalid","account_id":7}`, `{"tier":"free","account_id":0}`, `{`} {
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", "/sync", strings.NewReader(body)))
		require.Equal(t, 400, rec.Code)
	}
	require.Equal(t, 1, svc.calls)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("POST", "/sync", strings.NewReader(`{"tier":"paid","account_id":7}`)))
	require.Equal(t, 200, rec.Code)
	require.JSONEq(t, `{"code":0,"message":"success","data":{"tier":"paid","models":["model-live"]}}`, rec.Body.String())
	require.Equal(t, "paid", svc.tier)
	require.Equal(t, int64(7), svc.accountID)
	svc.err = errors.New("failed")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("POST", "/sync", strings.NewReader(`{"tier":"free","account_id":7}`)))
	require.Equal(t, 500, rec.Code)
}
