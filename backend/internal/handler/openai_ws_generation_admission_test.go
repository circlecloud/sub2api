package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Wrap the existing slot fixture without replacing its account/queue assertions.
type generationBridgeCache struct {
	*concurrencyCacheMock
	admission *generationAdmissionCache
}

func (c *generationBridgeCache) AcquireKeyGenerationSlot(ctx context.Context, id int64, limit int, slot string) (bool, error) {
	return c.admission.AcquireKeyGenerationSlot(ctx, id, limit, slot)
}
func (c *generationBridgeCache) RefreshKeyGenerationSlot(ctx context.Context, id int64, slot string) (bool, error) {
	return c.admission.RefreshKeyGenerationSlot(ctx, id, slot)
}
func (c *generationBridgeCache) ReleaseKeyGenerationSlot(ctx context.Context, id int64, slot string) error {
	return c.admission.ReleaseKeyGenerationSlot(ctx, id, slot)
}
func (c *generationBridgeCache) AdmitKeyGenerationRPM(ctx context.Context, id int64, limit int) (service.KeyRPMResult, error) {
	return c.admission.AdmitKeyGenerationRPM(ctx, id, limit)
}

func TestOpenAIWSGenerationPassthroughNewTurnRejectsRPMWithoutUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cache := newGenerationAdmissionCache()
	cache.rpmEnforce = true
	cache.accountSeq = []bool{true, true, true}
	var generations, controls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			_, payload, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var response []byte
			if gjson.GetBytes(payload, "type").String() == "session.update" {
				controls.Add(1)
				response = []byte(`{"type":"session.updated","session":{"model":"gpt-5.6-sol"}}`)
			} else {
				turn := generations.Add(1)
				response = []byte(fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_key_%d","model":"gpt-5.6-sol","output":[],"usage":{"input_tokens":1,"output_tokens":1}}}`, turn))
			}
			if err := conn.Write(r.Context(), coderws.MessageText, response); err != nil {
				return
			}
		}
	}))
	t.Cleanup(upstream.Close)
	groupID := int64(4201)
	account := service.Account{ID: 9901, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Credentials: map[string]any{"api_key": "sk-offline", "base_url": upstream.URL}, Extra: map[string]any{"openai_apikey_responses_websockets_v2_enabled": true, "openai_apikey_responses_websockets_v2_mode": service.OpenAIWSIngressModePassthrough}}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
	concurrency := service.NewConcurrencyService(cache)
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
	t.Cleanup(billing.Stop)
	gateway := service.NewOpenAIGatewayService(&openAIHandlerAccountRepoStub{accounts: []service.Account{account}}, nil, nil, nil, nil, nil, nil, cfg, nil, concurrency, service.NewBillingService(cfg, nil), nil, billing, &compositeWSHTTPUpstream{}, &service.DeferredService{}, nil, nil, nil, nil)
	keyRepo := newWSGroupPricingAPIKeyRepoStub(1)
	keyRepo.apiKey.ConcurrencyLimit = 1
	keyRepo.apiKey.RPMLimit = 1
	keyRepo.apiKey.RequestLimitsLoaded = true
	keyService := newWSGroupPricingAPIKeyService(keyRepo)
	key, err := keyService.GetByKey(context.Background(), wsGroupPricingKey)
	require.NoError(t, err)
	h := NewOpenAIGatewayHandler(gateway, concurrency, billing, keyService, cfg)
	done := make(chan struct{})
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyAPIKey), key)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: key.User.ID, Concurrency: 1})
		c.Next()
	})
	router.GET("/openai/v1/responses", func(c *gin.Context) { defer close(done); h.ResponsesWebSocket(c) })
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/openai/v1/responses", &coderws.DialOptions{HTTPHeader: http.Header{"User-Agent": []string{"NarraFork test"}}})
	require.NoError(t, err)
	t.Cleanup(func() { conn.CloseNow() })
	payload := []byte(`{"type":"response.create","model":"gpt-5.6-sol","input":"same client payload"}`)
	require.NoError(t, conn.Write(ctx, coderws.MessageText, payload))
	readEvent := func() []byte { t.Helper(); _, event, err := conn.Read(ctx); require.NoError(t, err); return event }
	first := readEvent()
	require.Equal(t, "response.completed", gjson.GetBytes(first, "type").String())
	require.Equal(t, "resp_key_1", gjson.GetBytes(first, "response.id").String())
	require.NoError(t, conn.Write(ctx, coderws.MessageText, []byte(`{"type":"session.update","session":{"model":"gpt-5.6-sol"}}`)))
	control := readEvent()
	require.Equal(t, "session.updated", gjson.GetBytes(control, "type").String())
	cache.mu.Lock()
	require.Equal(t, 1, cache.rpmCalls)
	cache.mu.Unlock()
	// Equal content is a new generation, not a replay of the first one.
	require.NoError(t, conn.Write(ctx, coderws.MessageText, payload))
	terminal := readEvent()
	require.Equal(t, "response.completed", gjson.GetBytes(terminal, "type").String())
	require.Equal(t, "failed", gjson.GetBytes(terminal, "response.status").String())
	require.Equal(t, keyRPMLimitCode, gjson.GetBytes(terminal, "response.error.code").String())
	_, _, closeErr := conn.Read(ctx)
	require.Equal(t, coderws.StatusTryAgainLater, coderws.CloseStatus(closeErr))
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("Key-rejected handler did not finish after close handshake")
	}
	require.Equal(t, int32(1), generations.Load())
	require.Equal(t, int32(1), controls.Load())
	cache.mu.Lock()
	require.Equal(t, 2, cache.rpmCalls)
	require.Equal(t, 1, cache.rpmAdmitted)
	require.Empty(t, cache.active)
	cache.mu.Unlock()
	cache.helperConcurrencyCacheStub.mu.Lock()
	defer cache.helperConcurrencyCacheStub.mu.Unlock()
	require.Equal(t, 1, cache.accountAcquireCalls, "Key rejection must precede another account acquisition")
	require.Equal(t, 2, cache.userAcquireCalls)
	require.Equal(t, 2, cache.userReleaseCalls)
	var envelope map[string]any
	require.NoError(t, json.Unmarshal(terminal, &envelope))
}
