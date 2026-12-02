package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type usageModelPricingRemote struct {
	body  []byte
	calls int
}

func (r *usageModelPricingRemote) FetchPricingJSON(context.Context, string) ([]byte, error) {
	r.calls++
	return r.body, nil
}

func (*usageModelPricingRemote) FetchHashText(context.Context, string) (string, error) {
	return "", nil
}

func newUsageModelPricingServices(t *testing.T, body string) (*service.BillingService, *service.PricingService, *usageModelPricingRemote, *config.Config) {
	t.Helper()
	cfg := &config.Config{Pricing: config.PricingConfig{
		RemoteURL: "https://pricing.example.test/models.json",
		DataDir:   t.TempDir(),
	}}
	remote := &usageModelPricingRemote{body: []byte(body)}
	pricing := service.NewPricingService(cfg, remote)
	require.NoError(t, pricing.ForceUpdate())
	return service.NewBillingService(cfg, pricing), pricing, remote, cfg
}

func newUsageModelPricingRouter(billing *service.BillingService, authenticated bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	if authenticated {
		router.Use(func(c *gin.Context) {
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})
		})
	}
	h := NewUsageHandler(nil, nil, nil, nil, nil, nil, billing)
	router.POST("/usage/model-pricing", h.ModelPricing)
	return router
}

func requestUsageModelPricing(router *gin.Engine, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/usage/model-pricing", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, req)
	return recorder
}

func decodeUsageModelPricing(t *testing.T, recorder *httptest.ResponseRecorder) map[string]*modelTokenPricing {
	t.Helper()
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var envelope struct {
		Code int                           `json:"code"`
		Data map[string]*modelTokenPricing `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	require.Zero(t, envelope.Code)
	return envelope.Data
}

func TestUsageModelPricingValidation(t *testing.T) {
	billing := service.NewBillingService(&config.Config{}, nil)
	router := newUsageModelPricingRouter(billing, true)
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "invalid JSON", body: `{"models":`},
		{name: "missing models", body: `{}`},
		{name: "null models", body: `{"models":null}`},
		{name: "models is string", body: `{"models":"model"}`},
		{name: "non-string model", body: `{"models":[42]}`},
		{name: "null model", body: `{"models":[null]}`},
		{name: "blank model", body: `{"models":[" \t\n "]}`},
		{name: "empty model", body: `{"models":[""]}`},
		{name: "long model", body: `{"models":["` + strings.Repeat("a", 257) + `"]}`},
		{name: "too many original entries", body: `{"models":[` + strings.TrimSuffix(strings.Repeat(`"same-model",`, 101), ",") + `]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := requestUsageModelPricing(router, tc.body)
			require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
		})
	}

	t.Run("empty list", func(t *testing.T) {
		recorder := requestUsageModelPricing(router, `{"models":[]}`)
		require.Equal(t, http.StatusOK, recorder.Code)
		require.JSONEq(t, `{"code":0,"message":"success","data":{}}`, recorder.Body.String())
	})
	t.Run("100 original entries deduplicate", func(t *testing.T) {
		recorder := requestUsageModelPricing(router, `{"models":[`+strings.TrimSuffix(strings.Repeat(`" same-model ",`, 100), ",")+`]}`)
		prices := decodeUsageModelPricing(t, recorder)
		require.Equal(t, map[string]*modelTokenPricing{"same-model": nil}, prices)
	})
	t.Run("256 Unicode characters after trim", func(t *testing.T) {
		model := strings.Repeat("模", 256)
		recorder := requestUsageModelPricing(router, `{"models":[" `+model+` "]}`)
		prices := decodeUsageModelPricing(t, recorder)
		require.Contains(t, prices, model)
	})
}

func TestUsageModelPricingRequiresAuthentication(t *testing.T) {
	recorder := requestUsageModelPricing(newUsageModelPricingRouter(nil, false), `{"models":[]}`)
	require.Equal(t, http.StatusUnauthorized, recorder.Code)
}

func TestUsageModelPricingReturnsOnlyStandardTokenPrices(t *testing.T) {
	billing, _, remote, _ := newUsageModelPricingServices(t, `{
		"unit-base": {
			"input_cost_per_token":0.000002,
			"output_cost_per_token":0.000007,
			"input_cost_per_token_priority":0.00002,
			"output_cost_per_token_priority":0.00007,
			"cache_creation_input_token_cost":0.0000025,
			"cache_read_input_token_cost":0.0000002,
			"input_cost_per_image_token":0.00008,
			"output_cost_per_image_token":0.00009,
			"supports_service_tier":true
		},
		"unit-cache": {
			"input_cost_per_token":0.000003,
			"output_cost_per_token":0.000009,
			"cache_creation_input_token_cost":0.00000375,
			"cache_creation_input_token_cost_above_1hr":0.000006,
			"cache_read_input_token_cost":0.0000003
		},
		"gpt-6-sol": {
			"input_cost_per_token":0.000004,
			"output_cost_per_token":0.000008
		}
	}`)
	router := newUsageModelPricingRouter(billing, true)
	recorder := requestUsageModelPricing(router, `{"models":[" unit-base ","unit-base","unit-cache","gpt-6-sol","unknown-price-fixture"]}`)
	prices := decodeUsageModelPricing(t, recorder)
	require.Len(t, prices, 4)
	require.Nil(t, prices["unknown-price-fixture"])
	require.Equal(t, &modelTokenPricing{
		InputPrice: 0.000002, OutputPrice: 0.000007,
		CacheWritePrice: 0.0000025, CacheReadPrice: 0.0000002,
	}, prices["unit-base"])
	require.NotNil(t, prices["unit-cache"])
	require.Equal(t, 0.00000375, prices["unit-cache"].CacheWritePrice)
	require.NotNil(t, prices["unit-cache"].CacheWrite1hPrice)
	require.Equal(t, 0.000006, *prices["unit-cache"].CacheWrite1hPrice)
	require.NotNil(t, prices["gpt-6-sol"])
	require.InDelta(t, 0.000005, prices["gpt-6-sol"].CacheWritePrice, 1e-15)
	require.NotNil(t, prices["gpt-6-sol"].CacheWrite12hPrice)
	require.InDelta(t, 0.00001, *prices["gpt-6-sol"].CacheWrite12hPrice, 1e-15)

	var envelope struct {
		Data map[string]map[string]json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	for _, model := range []string{"unit-base", "unit-cache", "gpt-6-sol"} {
		require.Len(t, envelope.Data[model], 6)
		for _, field := range []string{"input_price", "output_price", "cache_write_price", "cache_read_price", "cache_write_1h_price", "cache_write_12h_price"} {
			require.Contains(t, envelope.Data[model], field)
		}
	}
	require.Equal(t, 1, remote.calls, "queries only read the existing pricing cache")
}

func TestUsageModelPricingReadsUpdatedRemoteAndOverridePrices(t *testing.T) {
	billing, pricing, remote, cfg := newUsageModelPricingServices(t, `{
		"unit-live":{"input_cost_per_token":0.000002,"output_cost_per_token":0.000005}
	}`)
	router := newUsageModelPricingRouter(billing, true)
	query := func() *modelTokenPricing {
		t.Helper()
		return decodeUsageModelPricing(t, requestUsageModelPricing(router, `{"models":["unit-live"]}`))["unit-live"]
	}
	require.Equal(t, 0.000002, query().InputPrice)
	require.Equal(t, 0.000002, query().InputPrice)
	require.Equal(t, 1, remote.calls)

	remote.body = []byte(`{"unit-live":{"input_cost_per_token":0.000003,"output_cost_per_token":0.000008}}`)
	require.NoError(t, pricing.ForceUpdate())
	updated := query()
	require.Equal(t, 0.000003, updated.InputPrice)
	require.Equal(t, 0.000008, updated.OutputPrice)
	require.Equal(t, 2, remote.calls)

	cfg.Pricing.OverrideFile = filepath.Join(t.TempDir(), "override.json")
	require.NoError(t, os.WriteFile(cfg.Pricing.OverrideFile, []byte(`{"unit-live":{"input_cost_per_token":0.000004}}`), 0600))
	require.NoError(t, pricing.ForceUpdate())
	updated = query()
	require.Equal(t, 0.000004, updated.InputPrice)
	require.Equal(t, 0.000008, updated.OutputPrice)
	require.Equal(t, 3, remote.calls)
}
