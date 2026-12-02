package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type excelProxyCreateAdmin struct {
	service.AdminService
	options  service.ShadowOptions
	parentID int64
	calls    int
}

func (s *excelProxyCreateAdmin) CreateShadow(_ context.Context, parentID int64, options service.ShadowOptions) (*service.Account, error) {
	s.options, s.parentID = options, parentID
	s.calls++
	extra, err := service.MergeAccountProxyPoolConfig(nil, options.ProxyPoolConfig)
	if err != nil {
		return nil, err
	}
	return &service.Account{ID: 43, ParentAccountID: &parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, UpstreamProtocol: service.UpstreamProtocolExcel, ProxyID: options.ProxyID, Extra: extra}, nil
}

func TestCreateExcelShadowHandlerProxyFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, body string
		proxy      *int64
		config     *service.AccountProxyPoolConfig
	}{
		{name: "omitted", body: `{"shadow_type":"excel"}`},
		{name: "null", body: `{"shadow_type":"excel","proxy_id":null,"proxy_pool_config":null}`},
		{name: "direct", body: `{"shadow_type":"excel","proxy_id":0}`, proxy: excelProxyID(0)},
		{name: "fixed", body: `{"shadow_type":"excel","proxy_id":7}`, proxy: excelProxyID(7)},
		{name: "pool", body: `{"shadow_type":"excel","proxy_id":8,"proxy_pool_config":{"count":2,"concurrency":3}}`, proxy: excelProxyID(8), config: &service.AccountProxyPoolConfig{Count: 2, Concurrency: 3}},
		{name: "clear config", body: `{"shadow_type":"excel","proxy_id":8,"proxy_pool_config":{"count":0,"concurrency":0}}`, proxy: excelProxyID(8), config: &service.AccountProxyPoolConfig{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &excelProxyCreateAdmin{}
			h := NewOpenAIOAuthHandler(nil, stub, nil, nil)
			router := gin.New()
			router.POST("/accounts/:id/shadow", h.CreateShadow)
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/accounts/42/shadow", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, int64(42), stub.parentID)
			require.Equal(t, 1, stub.calls)
			require.Equal(t, "excel", stub.options.ShadowType)
			require.Equal(t, tc.proxy, stub.options.ProxyID)
			require.Equal(t, tc.config, stub.options.ProxyPoolConfig)
		})
	}
}

func excelProxyID(value int64) *int64 { return &value }

func TestCreateExcelShadowHandlerRejectsMalformedProxy(t *testing.T) {
	for _, body := range []string{`{"shadow_type":"excel","proxy_id":"7"}`, `{"shadow_type":"excel","proxy_pool_config":{"count":1.5}}`, `{"shadow_type":"excel","proxy_pool_config":{"concurrency":"2"}}`} {
		stub := &excelProxyCreateAdmin{}
		h := NewOpenAIOAuthHandler(nil, stub, nil, nil)
		router := gin.New()
		router.POST("/accounts/:id/shadow", h.CreateShadow)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/accounts/42/shadow", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Zero(t, stub.calls)
	}
}

func TestExcelProxyUpdateJSONThreeStates(t *testing.T) {
	for _, input := range []string{`{}`, `{"proxy_id":null}`, `{"proxy_id":0}`, `{"proxy_id":7}`} {
		var fields UpdateAccountRequest
		var bulk BulkUpdateAccountsRequest
		require.NoError(t, json.Unmarshal([]byte(input), &fields))
		require.NoError(t, json.Unmarshal([]byte(input), &bulk))
		require.Equal(t, fields.ProxyID, bulk.ProxyID)
		switch input {
		case `{}`, `{"proxy_id":null}`:
			require.Nil(t, fields.ProxyID)
		case `{"proxy_id":0}`:
			require.Equal(t, int64(0), *fields.ProxyID)
		default:
			require.Equal(t, int64(7), *fields.ProxyID)
		}
	}
}
