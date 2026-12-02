package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type bulkIdentityAdminStub struct {
	*stubAdminService
	accounts []*service.Account
	ids      []int64
}

func (s *bulkIdentityAdminStub) GetAccountsByIDs(_ context.Context, ids []int64) ([]*service.Account, error) {
	s.ids = ids
	return s.accounts, nil
}

func TestAccountHandlerResolveBulkIdentity(t *testing.T) {
	parent := int64(10)
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"identities", `{"account_ids":[12,11]}`, http.StatusOK},
		{"missing", `{"account_ids":[11,99]}`, http.StatusNotFound},
		{"invalid id", `{"account_ids":[0]}`, http.StatusNotFound},
		{"empty", `{"account_ids":[]}`, http.StatusBadRequest},
		{"mixed nested", `{"account_ids":[11],"filters":{}}`, http.StatusBadRequest},
		{"mixed flat", `{"account_ids":[11],"platform":"openai"}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &bulkIdentityAdminStub{stubAdminService: newStubAdminService(), accounts: []*service.Account{
				{ID: 11, ParentAccountID: &parent, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, UpstreamProtocol: service.UpstreamProtocolExcel, Credentials: map[string]any{"access_token": "secret"}, Extra: map[string]any{"private": true}},
				{ID: 12, Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb},
			}}
			gin.SetMode(gin.TestMode)
			router := gin.New()
			h := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			router.POST("/resolve", h.ResolveBulkUpdateTargets)
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/resolve", bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			if tc.status == http.StatusOK {
				var result struct {
					Items []service.BulkAccountTargetRef `json:"items"`
					Total int                            `json:"total"`
				}
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
				require.Equal(t, 2, result.Total)
				require.Equal(t, int64(12), result.Items[0].ID)
				require.Nil(t, result.Items[0].ParentAccountID)
				require.Equal(t, &parent, result.Items[1].ParentAccountID)
				require.Equal(t, service.QuotaDimensionGlobal, result.Items[1].QuotaDimension)
				require.Equal(t, service.UpstreamProtocolExcel, result.Items[1].UpstreamProtocol)
				require.NotContains(t, rec.Body.String(), "credentials")
				require.NotContains(t, rec.Body.String(), "secret")
				require.NotContains(t, rec.Body.String(), "extra")
			}
		})
	}
}
