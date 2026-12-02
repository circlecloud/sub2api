package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type googleQuotaBucketFetchFunc func(context.Context, int64) (*service.GoogleQuotaBucketFetchResult, error)

func (f googleQuotaBucketFetchFunc) Fetch(ctx context.Context, accountID int64) (*service.GoogleQuotaBucketFetchResult, error) {
	return f(ctx, accountID)
}

func googleQuotaBucketTestRouter(h *SettingHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/api/v1/admin/settings/google/quota-buckets/fetch", h.FetchGoogleQuotaBuckets)
	return router
}

func googleQuotaBucketRequest(router *gin.Engine, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/api/v1/admin/settings/google/quota-buckets/fetch", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

func TestSettingHandlerFetchGoogleQuotaBuckets_EnvelopeAndNoSettingsWrite(t *testing.T) {
	for _, buckets := range [][]service.GoogleQuotaBucket{
		{},
		{
			{GroupKey: "gemini-argon-wtu", Window: "weekly", BucketID: "gemini-argon-wtu-weekly", DisplayName: "Argon weekly", GroupName: "Argon", Mappable: true},
			{BucketID: "unmapped", Window: "future", GroupName: "Future", Mappable: false, Warning: "Quota bucket identity is incomplete, invalid, or conflicts with its group"},
		},
	} {
		t.Run("buckets", func(t *testing.T) {
			repo := newSettingHandlerRepoStub(map[string]string{service.SettingKeyAntigravityHiddenQuotaWindows: `[{"group_key":"saved","window":"weekly"}]`})
			h := &SettingHandler{settingService: service.NewSettingService(repo, &config.Config{})}
			calls := 0
			h.SetGoogleQuotaBucketService(googleQuotaBucketFetchFunc(func(ctx context.Context, id int64) (*service.GoogleQuotaBucketFetchResult, error) {
				calls++
				require.NotNil(t, ctx)
				require.Equal(t, int64(42), id)
				return &service.GoogleQuotaBucketFetchResult{Buckets: buckets}, nil
			}))
			recorder := googleQuotaBucketRequest(googleQuotaBucketTestRouter(h), `{"account_id":42}`)
			require.Equal(t, http.StatusOK, recorder.Code)
			var envelope struct {
				Code int                                   `json:"code"`
				Data *service.GoogleQuotaBucketFetchResult `json:"data"`
			}
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
			require.Zero(t, envelope.Code)
			require.Equal(t, &service.GoogleQuotaBucketFetchResult{Buckets: buckets}, envelope.Data)
			require.Equal(t, 1, calls)
			require.Zero(t, repo.setMultipleCalls)
			require.Equal(t, `[{"group_key":"saved","window":"weekly"}]`, repo.values[service.SettingKeyAntigravityHiddenQuotaWindows])
		})
	}
}

func TestSettingHandlerFetchGoogleQuotaBuckets_RejectsInvalidAccountID(t *testing.T) {
	calls := 0
	h := &SettingHandler{}
	h.SetGoogleQuotaBucketService(googleQuotaBucketFetchFunc(func(context.Context, int64) (*service.GoogleQuotaBucketFetchResult, error) {
		calls++
		return nil, nil
	}))
	router := googleQuotaBucketTestRouter(h)
	for _, body := range []string{`{}`, `null`, `[]`, `{"account_id":null}`, `{"account_id":0}`, `{"account_id":-1}`, `{"account_id":"42"}`, `{"account_id":1.5}`, `{"account_id":9223372036854775808}`, `{"account_id":"secret-token"`, `{"account_id":true}`} {
		recorder := googleQuotaBucketRequest(router, body)
		require.Equal(t, http.StatusBadRequest, recorder.Code, body)
		require.NotContains(t, recorder.Body.String(), "secret-token")
	}
	require.Zero(t, calls)
}

func TestSettingHandlerFetchGoogleQuotaBuckets_FailureEnvelope(t *testing.T) {
	h := &SettingHandler{}
	h.SetGoogleQuotaBucketService(googleQuotaBucketFetchFunc(func(context.Context, int64) (*service.GoogleQuotaBucketFetchResult, error) {
		return nil, infraerrors.New(http.StatusBadGateway, "GOOGLE_QUOTA_BUCKET_FETCH_FAILED", "Failed to retrieve Antigravity quota buckets")
	}))
	recorder := googleQuotaBucketRequest(googleQuotaBucketTestRouter(h), `{"account_id":42}`)
	require.Equal(t, http.StatusBadGateway, recorder.Code)
	require.JSONEq(t, `{"code":502,"reason":"GOOGLE_QUOTA_BUCKET_FETCH_FAILED","message":"Failed to retrieve Antigravity quota buckets"}`, recorder.Body.String())

	recorder = googleQuotaBucketRequest(googleQuotaBucketTestRouter(&SettingHandler{}), `{"account_id":42}`)
	require.Equal(t, http.StatusInternalServerError, recorder.Code)
}
