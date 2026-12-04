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

type openAISettingsModelListStub struct {
	calls     int
	tier      string
	query     string
	accountID int64
	err       error
}

func (s *openAISettingsModelListStub) SearchCandidates(_ context.Context, tier, q string) ([]service.OpenAIModelListAccountCandidate, error) {
	s.calls++
	s.tier = tier
	s.query = q
	return []service.OpenAIModelListAccountCandidate{{ID: 7, Name: "Model source", Type: "oauth", PlanType: "free"}}, s.err
}
func (s *openAISettingsModelListStub) Sync(_ context.Context, tier string, id int64) ([]string, error) {
	s.calls++
	s.tier = tier
	s.accountID = id
	return []string{"model-live"}, s.err
}

func TestOpenAISettingsModelListHandlers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, name := range []string{"Excel", "SIWC"} {
		t.Run(name, func(t *testing.T) {
			svc := &openAISettingsModelListStub{}
			h := &SettingHandler{}
			router := gin.New()
			if name == "Excel" {
				h.SetOpenAIExcelModelListService(svc)
				router.GET("/accounts", h.SearchOpenAIExcelModelListAccounts)
				router.POST("/sync", h.SyncOpenAIExcelModelList)
			} else {
				h.SetOpenAISIWCModelListService(svc)
				router.GET("/accounts", h.SearchOpenAISIWCModelListAccounts)
				router.POST("/sync", h.SyncOpenAISIWCModelList)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest("GET", "/accounts?tier=free&q=source", nil))
			require.Equal(t, 200, rec.Code)
			require.JSONEq(t, `{"code":0,"message":"success","data":[{"id":7,"name":"Model source","email":"","plan_type":"free","type":"oauth","status":""}]}`, rec.Body.String())
			require.Equal(t, "source", svc.query)
			rec = httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest("GET", "/accounts?tier=bad", nil))
			require.Equal(t, 400, rec.Code)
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
		})
	}
}
