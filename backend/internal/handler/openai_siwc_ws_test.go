package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

type siwcHandlerWSConn struct{ conn *coderws.Conn }

func (c *siwcHandlerWSConn) WriteJSON(ctx context.Context, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return c.conn.Write(ctx, coderws.MessageText, payload)
}
func (c *siwcHandlerWSConn) ReadMessage(ctx context.Context) ([]byte, error) {
	_, payload, err := c.conn.Read(ctx)
	return payload, err
}
func (c *siwcHandlerWSConn) Ping(ctx context.Context) error { return c.conn.Ping(ctx) }
func (c *siwcHandlerWSConn) Close() error                   { return c.conn.CloseNow() }
func (c *siwcHandlerWSConn) CloseNow() error                { return c.conn.CloseNow() }
func (c *siwcHandlerWSConn) WriteFrame(ctx context.Context, typ coderws.MessageType, payload []byte) error {
	return c.conn.Write(ctx, typ, payload)
}

type siwcHandlerWSDialer struct {
	t      *testing.T
	target string
	calls  atomic.Int32
}

func (d *siwcHandlerWSDialer) Dial(ctx context.Context, target string, headers http.Header, _ string) (service.OpenAIWSClientConn, int, http.Header, error) {
	d.calls.Add(1)
	if target != "wss://api.openai.com/v1/responses" {
		d.t.Errorf("unexpected public WS target %q", target)
	}
	if !service.HTTPUpstreamRedirectsDisabled(ctx) {
		d.t.Error("SIWC websocket did not disable redirects")
	}
	if headers.Get("Authorization") != "Bearer synthetic-siwc-at" {
		d.t.Error("SIWC websocket did not use its own bearer")
	}
	for _, name := range []string{"Cookie", "ChatGPT-Account-Id", "Originator", "X-Codex-Turn-State", "OpenAI-Beta"} {
		if headers.Get(name) != "" {
			d.t.Errorf("private header reached SIWC: %s", name)
		}
	}
	conn, resp, err := coderws.Dial(ctx, d.target, &coderws.DialOptions{HTTPHeader: headers})
	if err != nil {
		return nil, 502, nil, err
	}
	return &siwcHandlerWSConn{conn}, 101, resp.Header, nil
}

type siwcInjectedDialer struct {
	dial func(context.Context) (service.OpenAIWSClientConn, int, http.Header, error)
}

func (d *siwcInjectedDialer) Dial(ctx context.Context, _ string, _ http.Header, _ string) (service.OpenAIWSClientConn, int, http.Header, error) {
	return d.dial(ctx)
}

type siwcCancelReadConn struct {
	started  chan struct{}
	failRead chan struct{}
	writes   atomic.Int32
}

func (c *siwcCancelReadConn) WriteJSON(context.Context, any) error { c.writes.Add(1); return nil }
func (c *siwcCancelReadConn) ReadMessage(ctx context.Context) ([]byte, error) {
	close(c.started)
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("synthetic read failure after cancellation")
	case <-c.failRead:
		return nil, io.EOF
	}
}
func (c *siwcCancelReadConn) Ping(context.Context) error { return nil }
func (c *siwcCancelReadConn) Close() error               { return nil }

type siwcLeaseLossCache struct {
	*concurrencyCacheMock
	admission      *generationAdmissionCache
	loseKey        bool
	loseIngress    bool
	keyRefresh     atomic.Int32
	ingressRefresh atomic.Int32
	ingressRelease atomic.Int32
}

func (c *siwcLeaseLossCache) AcquireKeyGenerationSlot(ctx context.Context, id int64, limit int, slot string) (bool, error) {
	return c.admission.AcquireKeyGenerationSlot(ctx, id, limit, slot)
}
func (c *siwcLeaseLossCache) RefreshKeyGenerationSlot(ctx context.Context, id int64, slot string) (bool, error) {
	c.keyRefresh.Add(1)
	if c.loseKey {
		return false, nil
	}
	return c.admission.RefreshKeyGenerationSlot(ctx, id, slot)
}
func (c *siwcLeaseLossCache) ReleaseKeyGenerationSlot(ctx context.Context, id int64, slot string) error {
	return c.admission.ReleaseKeyGenerationSlot(ctx, id, slot)
}
func (c *siwcLeaseLossCache) AdmitKeyGenerationRPM(ctx context.Context, id int64, limit int) (service.KeyRPMResult, error) {
	return c.admission.AdmitKeyGenerationRPM(ctx, id, limit)
}
func (c *siwcLeaseLossCache) AcquireOpenAIWSIngressLease(context.Context, int64, int, string) (bool, error) {
	return true, nil
}
func (c *siwcLeaseLossCache) RefreshOpenAIWSIngressLease(context.Context, int64, string) (bool, error) {
	c.ingressRefresh.Add(1)
	return !c.loseIngress, nil
}
func (c *siwcLeaseLossCache) ReleaseOpenAIWSIngressLease(context.Context, int64, string) error {
	c.ingressRelease.Add(1)
	return nil
}

// Settings refresh can outlive the handler and overlap fixture cleanup.
type siwcHandlerSettingRepo struct {
	mu           sync.RWMutex
	values       map[string]string
	modelReadErr error
}

var _ service.SettingRepository = (*siwcHandlerSettingRepo)(nil)

func (r *siwcHandlerSettingRepo) Get(ctx context.Context, key string) (*service.Setting, error) {
	value, err := r.GetValue(ctx, key)
	if err != nil {
		return nil, err
	}
	return &service.Setting{Key: key, Value: value}, nil
}

func (r *siwcHandlerSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if value, ok := r.values[key]; ok {
		return value, nil
	}
	return "", service.ErrSettingNotFound
}

func (r *siwcHandlerSettingRepo) Set(ctx context.Context, key, value string) error {
	return r.SetMultiple(ctx, map[string]string{key: value})
}

func (r *siwcHandlerSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]string, len(keys))
	for _, key := range keys {
		if r.modelReadErr != nil && (key == service.SettingKeyOpenAISIWCFreeModelIDs || key == service.SettingKeyOpenAISIWCPaidModelIDs) {
			return nil, r.modelReadErr
		}
		if value, ok := r.values[key]; ok {
			out[key] = value
		}
	}
	return out, nil
}

func (r *siwcHandlerSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = make(map[string]string, len(settings))
	}
	for key, value := range settings {
		r.values[key] = value
	}
	return nil
}

func (r *siwcHandlerSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]string, len(r.values))
	for key, value := range r.values {
		out[key] = value
	}
	return out, nil
}

func (r *siwcHandlerSettingRepo) Delete(_ context.Context, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.values, key)
	return nil
}

type siwcHandlerModelSettingsFailure struct{ err error }

func newSIWCHandlerSettings(cfg *config.Config, modelReadErr error) *service.SettingService {
	return service.NewSettingService(&siwcHandlerSettingRepo{
		values: map[string]string{
			service.SettingKeyOpenAISIWCFreeModelIDs: `["siwc-model","gpt-4o-mini","gpt-5.6-luna"]`,
			service.SettingKeyOpenAISIWCPaidModelIDs: `["paid-only-model"]`,
		},
		modelReadErr: modelReadErr,
	}, cfg)
}

type siwcHandlerWSFixture struct {
	h          *OpenAIGatewayHandler
	dialer     *siwcHandlerWSDialer
	slots      *concurrencyCacheMock
	usage      *openAIHandlerUsageLogRepoStub
	applied    chan *service.UsageBillingCommand
	keyService *service.APIKeyService
	keyRepo    *wsGroupPricingAPIKeyRepoStub
	requests   *atomic.Int32
	admission  *generationAdmissionCache
	http       *openAIHandlerHTTPUpstreamStub
	gateway    *service.OpenAIGatewayService
}

func newSIWCWSHandlerFixture(t *testing.T, advanced bool, respond func(*coderws.Conn, context.Context, []byte), options ...any) siwcHandlerWSFixture {
	t.Helper()
	var enableRPM bool
	var leaseLoss *siwcLeaseLossCache
	var modelSettingsErr error
	for _, option := range options {
		switch value := option.(type) {
		case bool:
			enableRPM = value
		case *siwcLeaseLossCache:
			leaseLoss = value
		case siwcHandlerModelSettingsFailure:
			modelSettingsErr = value.err
		}
	}
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-Id", "fixed-siwc-handshake-id")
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
			requests.Add(1)
			respond(conn, r.Context(), payload)
		}
	}))
	t.Cleanup(upstream.Close)
	keyRepo := newWSGroupPricingAPIKeyRepoStub(1)
	keyRepo.apiKey.User.Balance = 100
	if enableRPM {
		keyRepo.apiKey.RPMLimit = 1
		keyRepo.apiKey.RequestLimitsLoaded = true
	}
	if leaseLoss != nil {
		keyRepo.apiKey.ConcurrencyLimit = 1
		keyRepo.apiKey.RequestLimitsLoaded = true
	}
	keyService := newWSGroupPricingAPIKeyService(keyRepo)
	key, err := keyService.GetByKey(context.Background(), wsGroupPricingKey)
	require.NoError(t, err)
	account := siwcHandlerAccount(91, 1)
	account.GroupIDs = []int64{wsGroupPricingGroupID}
	account.Credentials["model_mapping"] = map[string]any{
		"gpt-4o-mini":         "gpt-4o-mini",
		"gpt-5.6-luna":        "gpt-5.6-luna",
		"legacy-forged-model": "legacy-forged-model",
		"paid-only-model":     "paid-only-model",
	}
	setSIWCHandlerLegacyCatalog(&account)
	repo := &siwcHandlerAccountRepo{openAIHandlerAccountRepoStub: &openAIHandlerAccountRepoStub{accounts: []service.Account{account}}}
	cfg := &config.Config{}
	cfg.Default.RateMultiplier = 1
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.OAuthEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	if leaseLoss != nil {
		cfg.Gateway.OpenAIWS.MaxIngressConnectionsPerAPIKey = 1
		cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 60
	}
	settingSvc := newSIWCHandlerSettings(cfg, modelSettingsErr)
	require.NoError(t, settingSvc.UpdateSettings(context.Background(), &service.SystemSettings{OpenAIAdvancedSchedulerEnabled: advanced, OpenAIAdvancedSchedulerLBTopK: "1"}))
	t.Cleanup(func() { _ = settingSvc.UpdateSettings(context.Background(), &service.SystemSettings{}) })
	slots := &concurrencyCacheMock{acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil }, acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil }}
	var concurrencyCache service.ConcurrencyCache = slots
	var admission *generationAdmissionCache
	if enableRPM || leaseLoss != nil {
		admission = newGenerationAdmissionCache()
		admission.rpmEnforce = enableRPM
		concurrencyCache = &generationBridgeCache{concurrencyCacheMock: slots, admission: admission}
		if leaseLoss != nil {
			leaseLoss.concurrencyCacheMock = slots
			leaseLoss.admission = admission
			concurrencyCache = leaseLoss
		}
	}
	concurrency := service.NewConcurrencyService(concurrencyCache)
	billing := service.NewBillingCacheService(nil, openAIHandlerUserRepoStub{user: key.User}, nil, nil, nil, nil, cfg)
	t.Cleanup(billing.Stop)
	usage := &openAIHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 8)}
	applied := make(chan *service.UsageBillingCommand, 8)
	billingRepo := &openAIWSUsageHandlerBillingRepoStub{applyFn: func(_ context.Context, cmd *service.UsageBillingCommand) (*service.UsageBillingApplyResult, error) {
		applied <- cmd
		return &service.UsageBillingApplyResult{Applied: true}, nil
	}}
	httpUpstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, _ int64) (*http.Response, error) {
		err := fmt.Errorf("unexpected SIWC HTTP request %s %s", req.Method, req.URL)
		t.Error(err)
		return nil, err
	}}
	gateway := service.NewOpenAIGatewayService(repo, usage, billingRepo, nil, nil, nil, nil, cfg, nil, concurrency, service.NewBillingService(cfg, nil), nil, billing, httpUpstream, &service.DeferredService{}, service.NewOpenAITokenProvider(repo, nil, nil), nil, nil, nil, settingSvc)
	dialer := &siwcHandlerWSDialer{t: t, target: "ws" + strings.TrimPrefix(upstream.URL, "http")}
	gateway.SetOpenAIWSClientDialer(dialer)
	h := NewOpenAIGatewayHandler(gateway, concurrency, billing, keyService, cfg)
	return siwcHandlerWSFixture{h: h, dialer: dialer, slots: slots, usage: usage, applied: applied, keyService: keyService, keyRepo: keyRepo, requests: &requests, admission: admission, http: httpUpstream, gateway: gateway}
}

func siwcHandlerWSClient(t *testing.T, ctx context.Context, f siwcHandlerWSFixture) (*coderws.Conn, <-chan *gin.Context) {
	t.Helper()
	key, err := f.keyService.GetByKey(ctx, wsGroupPricingKey)
	require.NoError(t, err)
	done := make(chan *gin.Context, 1)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyAPIKey), key)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: key.User.ID, Concurrency: 1})
		c.Next()
	})
	router.GET("/v1/responses", func(c *gin.Context) { f.h.ResponsesWebSocket(c); done <- c })
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	client, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses", &coderws.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer client-key"}, "Cookie": {"client-cookie"}, "Originator": {"codex_cli_rs"}, "X-Codex-Turn-State": {"private-turn"}}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.CloseNow() })
	return client, done
}

func TestOpenAISiwcWSHandlerFailureUsageIsRecordedOnce(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		for _, terminal := range []string{"response.failed", "response.incomplete", "response.cancelled", "response.error"} {
			t.Run(fmt.Sprintf("advanced=%t/%s", advanced, terminal), func(t *testing.T) {
				f := newSIWCWSHandlerFixture(t, advanced, func(conn *coderws.Conn, ctx context.Context, payload []byte) {
					if gjson.GetBytes(payload, "model").String() != "gpt-4o-mini" || !gjson.GetBytes(payload, "input").IsArray() || gjson.GetBytes(payload, "store").Bool() || !gjson.GetBytes(payload, "stream").Bool() {
						t.Error("unexpected SIWC request body")
					}
					failure := fmt.Sprintf(`{"type":%q,"response":{"id":"resp_failed_siwc","status":"failed","usage":{"input_tokens":11,"output_tokens":5},"error":{"code":"synthetic_failure","message":"synthetic failure"}}}`, terminal)
					_ = conn.Write(ctx, coderws.MessageText, []byte(failure))
					_ = conn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.completed","response":{"id":"resp_failed_siwc","status":"completed","output":[],"usage":{"input_tokens":11,"output_tokens":5}}}`))
				})
				ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
				defer cancel()
				client, done := siwcHandlerWSClient(t, ctx, f)
				require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-4o-mini","input":[{"role":"user","content":"hello"}]}`)))
				_, event, err := client.Read(ctx)
				require.NoError(t, err)
				require.Equal(t, "response.failed", gjson.GetBytes(event, "type").String())
				_, _, _ = client.Read(ctx)
				var ginCtx *gin.Context
				select {
				case ginCtx = <-done:
				case <-ctx.Done():
					t.Fatal("handler did not finish its terminal close")
				}
				select {
				case log := <-f.usage.created:
					require.Equal(t, 11, log.InputTokens)
					require.Equal(t, 5, log.OutputTokens)
				case <-ctx.Done():
					t.Fatal("failure usage was not recorded")
				}
				select {
				case <-f.applied:
				case <-ctx.Done():
					t.Fatal("failure usage was not billed")
				}
				require.Equal(t, 1, f.usage.snapshot().calls)
				require.Empty(t, f.usage.created)
				require.Empty(t, f.applied)
				streamErr, ok := service.GetOpsStreamError(ginCtx)
				require.True(t, ok)
				require.Equal(t, "synthetic_failure", streamErr.Code)
				require.True(t, service.OpenAISiwcWSAccountFailure(ginCtx))
				if advanced {
					require.Equal(t, 1, f.gateway.SnapshotOpenAIAccountSchedulerMetrics().RuntimeStatsAccountCount)
				}
				require.EqualValues(t, 1, f.requests.Load())
				require.EqualValues(t, 1, f.dialer.calls.Load())
				require.EqualValues(t, 1, atomic.LoadInt32(&f.slots.releaseUserCalled))
				require.EqualValues(t, 1, atomic.LoadInt32(&f.slots.releaseAccountCalled))
			})
		}
	}
}

func TestOpenAISiwcWSHandlerPerTurnSettlementIDs(t *testing.T) {
	for _, ending := range []string{"completed", "failed", "failed_without_id"} {
		t.Run(ending, func(t *testing.T) {
			var turn atomic.Int32
			f := newSIWCWSHandlerFixture(t, true, func(conn *coderws.Conn, ctx context.Context, _ []byte) {
				n := turn.Add(1)
				typ, status, id := "response.completed", "completed", fmt.Sprintf("resp_unique_%d", n)
				if n == 2 && ending != "completed" {
					typ, status = "response.failed", "failed"
				}
				if n == 2 && ending == "failed_without_id" {
					id = ""
				}
				payload := fmt.Sprintf(`{"type":%q,"response":{"id":%q,"status":%q,"output":[],"usage":{"input_tokens":4,"output_tokens":2},"error":null}}`, typ, id, status)
				_ = conn.Write(ctx, coderws.MessageText, []byte(payload))
			})
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			client, done := siwcHandlerWSClient(t, ctx, f)
			ids := make([]string, 0, 2)
			for n := 1; n <= 2; n++ {
				payload := `{"model":"gpt-4o-mini","input":[]}`
				if n == 2 {
					payload = `{"previous_response_id":"resp_unique_1","input":[]}`
				}
				require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(payload)))
				_, event, err := client.Read(ctx)
				require.NoError(t, err)
				want := "response.completed"
				if n == 2 && ending != "completed" {
					want = "response.failed"
				}
				require.Equal(t, want, gjson.GetBytes(event, "type").String())
				select {
				case <-f.usage.created:
				case <-ctx.Done():
					t.Fatal("turn usage was not recorded")
				}
				select {
				case cmd := <-f.applied:
					ids = append(ids, cmd.RequestID)
				case <-ctx.Done():
					t.Fatal("turn was not billed")
				}
			}
			if ending != "completed" {
				_, _, _ = client.Read(ctx)
			} else {
				_ = client.CloseNow()
			}
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("handler did not finish")
			}
			require.NotEqual(t, ids[0], ids[1])
			require.Equal(t, "resp_unique_1", ids[0])
			require.NotEqual(t, "fixed-siwc-handshake-id", ids[1])
			if ending == "failed_without_id" {
				require.True(t, strings.HasPrefix(ids[1], "siwc_ws_"))
			} else {
				require.Equal(t, "resp_unique_2", ids[1])
			}
			require.Equal(t, 2, f.usage.snapshot().calls)
			require.Empty(t, f.usage.created)
			require.Empty(t, f.applied)
			require.EqualValues(t, 2, f.requests.Load())
			require.EqualValues(t, 1, f.dialer.calls.Load())
		})
	}
}

func TestOpenAISiwcWSHandlerRejectsPreviousTurnDuplicateTerminal(t *testing.T) {
	var turn atomic.Int32
	completed := []byte(`{"type":"response.completed","response":{"id":"resp_first","status":"completed","output":[],"usage":{"input_tokens":4,"output_tokens":2}}}`)
	f := newSIWCWSHandlerFixture(t, true, func(conn *coderws.Conn, ctx context.Context, _ []byte) {
		turn.Add(1)
		_ = conn.Write(ctx, coderws.MessageText, completed)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	client, done := siwcHandlerWSClient(t, ctx, f)
	require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"model":"gpt-4o-mini","input":[]}`)))
	_, event, err := client.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, "response.completed", gjson.GetBytes(event, "type").String())
	select {
	case <-f.usage.created:
	case <-ctx.Done():
		t.Fatal("first usage was not recorded")
	}
	select {
	case <-f.applied:
	case <-ctx.Done():
		t.Fatal("first usage was not billed")
	}
	// The second physical request reaches the upstream before its old terminal
	// is resent, making the cross-turn ordering deterministic.
	require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"previous_response_id":"resp_first","input":[]}`)))
	_, event, err = client.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, "response.failed", gjson.GetBytes(event, "type").String())
	_, _, _ = client.Read(ctx)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("duplicate-terminal handler did not finish")
	}
	require.EqualValues(t, 2, turn.Load())
	require.Equal(t, 1, f.usage.snapshot().calls)
	require.Empty(t, f.usage.created)
	require.Empty(t, f.applied)
}

func TestOpenAISiwcWSHandlerRPMRejectsBeforeAccountSlot(t *testing.T) {
	f := newSIWCWSHandlerFixture(t, true, func(conn *coderws.Conn, ctx context.Context, _ []byte) {
		_ = conn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.completed","response":{"id":"resp_rpm_siwc","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}}`))
	}, true)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	client, done := siwcHandlerWSClient(t, ctx, f)
	require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"model":"gpt-4o-mini","input":[]}`)))
	_, event, err := client.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, "response.completed", gjson.GetBytes(event, "type").String())
	require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"previous_response_id":"resp_rpm_siwc","input":[]}`)))
	_, event, err = client.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, "response.failed", gjson.GetBytes(event, "type").String())
	require.Equal(t, "key_rpm_limit", gjson.GetBytes(event, "response.error.code").String())
	_, _, _ = client.Read(ctx)
	var ginCtx *gin.Context
	select {
	case ginCtx = <-done:
	case <-ctx.Done():
		t.Fatal("RPM-rejected handler did not finish")
	}
	require.False(t, service.OpenAISiwcWSAccountFailure(ginCtx))
	require.EqualValues(t, 1, f.requests.Load())
	require.EqualValues(t, 1, f.dialer.calls.Load())
	require.EqualValues(t, 1, atomic.LoadInt32(&f.slots.releaseAccountCalled))
	require.EqualValues(t, 2, atomic.LoadInt32(&f.slots.releaseUserCalled))
	f.admission.mu.Lock()
	require.Equal(t, 2, f.admission.rpmCalls)
	require.Equal(t, 1, f.admission.rpmAdmitted)
	require.Empty(t, f.admission.active)
	f.admission.mu.Unlock()
}

func TestOpenAISiwcWSHandlerLocalParameterDoesNotAffectAccountHealth(t *testing.T) {
	f := newSIWCWSHandlerFixture(t, true, func(*coderws.Conn, context.Context, []byte) { t.Error("local rejection reached the upstream") })
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	client, done := siwcHandlerWSClient(t, ctx, f)
	require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"model":"gpt-4o-mini","input":[],"temperature":1}`)))
	_, event, err := client.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, "response.failed", gjson.GetBytes(event, "type").String())
	_, _, _ = client.Read(ctx)
	var ginCtx *gin.Context
	select {
	case ginCtx = <-done:
	case <-ctx.Done():
		t.Fatal("local-rejected handler did not finish")
	}
	require.False(t, service.OpenAISiwcWSAccountFailure(ginCtx))
	require.Zero(t, f.gateway.SnapshotOpenAIAccountSchedulerMetrics().RuntimeStatsAccountCount)
	require.Zero(t, f.dialer.calls.Load())
	require.Empty(t, f.usage.created)
	require.Empty(t, f.applied)
}

func requireSIWCHandlerInferenceRequest(t *testing.T, req *http.Request, id int64) {
	t.Helper()
	require.Equal(t, http.MethodPost, req.Method)
	require.Equal(t, service.OpenAISiwcResponsesURL, req.URL.String())
	require.Equal(t, int64(91), id)
	require.Equal(t, "Bearer synthetic-siwc-at", req.Header.Get("Authorization"))
}

func TestOpenAISiwcHTTPMeasuredFailureBillsOnceWithoutRetry(t *testing.T) {
	for _, endpoint := range []string{"responses", "chat", "messages"} {
		for _, status := range []int{429, 503} {
			t.Run(fmt.Sprintf("%s/%d", endpoint, status), func(t *testing.T) {
				f := newSIWCWSHandlerFixture(t, true, func(*coderws.Conn, context.Context, []byte) { t.Error("HTTP failure dialed websocket") })
				f.http.responder = func(req *http.Request, id int64) (*http.Response, error) {
					requireSIWCHandlerInferenceRequest(t, req, id)
					return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"measured-http-error"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"synthetic_measured_failure","message":"upstream rejected"},"response":{"id":"resp_measured_http","usage":{"input_tokens":9,"output_tokens":3}}}`))}, nil
				}
				ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
				defer cancel()
				key, err := f.keyService.GetByKey(ctx, wsGroupPricingKey)
				require.NoError(t, err)
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				path, body := "/v1/responses", `{"model":"gpt-4o-mini","input":[],"stream":false}`
				if endpoint == "chat" {
					path, body = "/v1/chat/completions", `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hello"}],"stream":false}`
				}
				if endpoint == "messages" {
					path, body = "/v1/messages", `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hello"}],"max_tokens":16,"stream":false}`
					key.Group.AllowMessagesDispatch = true
				}
				c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(ctx)
				c.Request.Header.Set("Content-Type", "application/json")
				c.Set(string(middleware2.ContextKeyAPIKey), key)
				c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: key.User.ID, Concurrency: 1})
				switch endpoint {
				case "chat":
					f.h.ChatCompletions(c)
				case "messages":
					f.h.Messages(c)
				default:
					f.h.Responses(c)
				}
				select {
				case log := <-f.usage.created:
					require.Equal(t, 9, log.InputTokens)
					require.Equal(t, 3, log.OutputTokens)
				case <-ctx.Done():
					t.Fatal("HTTP error usage was not recorded")
				}
				select {
				case <-f.applied:
				case <-ctx.Done():
					t.Fatal("HTTP error usage was not billed")
				}
				require.Equal(t, status, w.Code)
				require.Equal(t, 1, f.usage.snapshot().calls)
				require.Empty(t, f.usage.created)
				require.Empty(t, f.applied)
				require.Len(t, f.http.requests, 1)
				require.Zero(t, f.dialer.calls.Load())
			})
		}
	}
}

func TestOpenAISiwcWSHandlerDialCancellationHealthAttribution(t *testing.T) {
	for _, clientCancel := range []bool{false, true} {
		t.Run(fmt.Sprint(clientCancel), func(t *testing.T) {
			f := newSIWCWSHandlerFixture(t, true, func(*coderws.Conn, context.Context, []byte) { t.Error("injected dial reached the network") })
			f.h.cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 1
			entered := make(chan struct{})
			f.gateway.SetOpenAIWSClientDialer(&siwcInjectedDialer{dial: func(ctx context.Context) (service.OpenAIWSClientConn, int, http.Header, error) {
				close(entered)
				<-ctx.Done()
				return nil, 0, nil, ctx.Err()
			}})
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			client, done := siwcHandlerWSClient(t, ctx, f)
			require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"model":"gpt-4o-mini","input":[]}`)))
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("dial was not reached")
			}
			if clientCancel {
				_ = client.CloseNow()
			} else {
				_, event, err := client.Read(ctx)
				require.NoError(t, err)
				require.Equal(t, "response.failed", gjson.GetBytes(event, "type").String())
				_, _, _ = client.Read(ctx)
			}
			var ginCtx *gin.Context
			select {
			case ginCtx = <-done:
			case <-ctx.Done():
				t.Fatal("dial handler did not finish")
			}
			require.Equal(t, !clientCancel, service.OpenAISiwcWSAccountFailure(ginCtx))
			want := 0
			if !clientCancel {
				want = 1
			}
			require.Equal(t, want, f.gateway.SnapshotOpenAIAccountSchedulerMetrics().RuntimeStatsAccountCount)
			require.EqualValues(t, 1, atomic.LoadInt32(&f.slots.releaseUserCalled))
			require.EqualValues(t, 1, atomic.LoadInt32(&f.slots.releaseAccountCalled))
			require.Empty(t, f.usage.created)
			require.Empty(t, f.applied)
		})
	}
}

func TestOpenAISiwcWSHandlerConcurrentReadCancellationHealthAttribution(t *testing.T) {
	for _, clientCancel := range []bool{false, true} {
		t.Run(fmt.Sprint(clientCancel), func(t *testing.T) {
			f := newSIWCWSHandlerFixture(t, true, func(*coderws.Conn, context.Context, []byte) { t.Error("injected read reached the network") })
			upstream := &siwcCancelReadConn{started: make(chan struct{}), failRead: make(chan struct{})}
			f.gateway.SetOpenAIWSClientDialer(&siwcInjectedDialer{dial: func(context.Context) (service.OpenAIWSClientConn, int, http.Header, error) {
				return upstream, 101, http.Header{}, nil
			}})
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			client, done := siwcHandlerWSClient(t, ctx, f)
			require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"model":"gpt-4o-mini","input":[]}`)))
			select {
			case <-upstream.started:
			case <-ctx.Done():
				t.Fatal("upstream reader was not reached")
			}
			if clientCancel {
				_ = client.CloseNow()
			} else {
				close(upstream.failRead)
				_, event, err := client.Read(ctx)
				require.NoError(t, err)
				require.Equal(t, "response.failed", gjson.GetBytes(event, "type").String())
				_, _, _ = client.Read(ctx)
			}
			var ginCtx *gin.Context
			select {
			case ginCtx = <-done:
			case <-ctx.Done():
				t.Fatal("read handler did not finish")
			}
			require.Equal(t, !clientCancel, service.OpenAISiwcWSAccountFailure(ginCtx))
			want := 0
			if !clientCancel {
				want = 1
			}
			require.Equal(t, want, f.gateway.SnapshotOpenAIAccountSchedulerMetrics().RuntimeStatsAccountCount)
			require.EqualValues(t, 1, upstream.writes.Load())
			require.EqualValues(t, 1, atomic.LoadInt32(&f.slots.releaseUserCalled))
			require.EqualValues(t, 1, atomic.LoadInt32(&f.slots.releaseAccountCalled))
			require.Empty(t, f.usage.created)
			require.Empty(t, f.applied)
		})
	}
}

func TestOpenAISiwcWSHandlerLeaseRenewalLossReportsTerminalOnce(t *testing.T) {
	for _, scope := range []string{"key", "ingress"} {
		t.Run(scope, func(t *testing.T) {
			t.Parallel()
			lease := &siwcLeaseLossCache{loseKey: scope == "key", loseIngress: scope == "ingress"}
			f := newSIWCWSHandlerFixture(t, true, func(conn *coderws.Conn, ctx context.Context, _ []byte) {
				_ = conn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.in_progress","response":{"id":"resp_lease_loss","status":"in_progress","usage":{"input_tokens":5,"output_tokens":2}}}`))
			}, lease)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			client, done := siwcHandlerWSClient(t, ctx, f)
			require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"model":"gpt-4o-mini","input":[]}`)))
			_, event, err := client.Read(ctx)
			require.NoError(t, err)
			require.Equal(t, "response.in_progress", gjson.GetBytes(event, "type").String())
			// Exercise the real lease renewal loops. Their first confirmation runs
			// after 20 seconds and the synthetic cache reports ownership lost.
			_, event, err = client.Read(ctx)
			require.NoError(t, err)
			require.Equal(t, "response.failed", gjson.GetBytes(event, "type").String())
			code := "key_admission_unavailable"
			if scope == "ingress" {
				code = "websocket_ingress_lease_lost"
			}
			require.Equal(t, code, gjson.GetBytes(event, "response.error.code").String())
			_, _, err = client.Read(ctx)
			require.Equal(t, coderws.StatusTryAgainLater, coderws.CloseStatus(err))
			var ginCtx *gin.Context
			select {
			case ginCtx = <-done:
			case <-ctx.Done():
				t.Fatal("lease-lost handler did not finish")
			}
			require.False(t, service.OpenAISiwcWSAccountFailure(ginCtx))
			require.EqualValues(t, 1, f.requests.Load())
			require.EqualValues(t, 1, f.dialer.calls.Load())
			select {
			case log := <-f.usage.created:
				require.Equal(t, 5, log.InputTokens)
				require.Equal(t, 2, log.OutputTokens)
			case <-ctx.Done():
				t.Fatal("lease loss lost measured usage")
			}
			select {
			case <-f.applied:
			case <-ctx.Done():
				t.Fatal("lease loss lost billing")
			}
			require.Equal(t, 1, f.usage.snapshot().calls)
			require.Empty(t, f.usage.created)
			require.Empty(t, f.applied)
			require.EqualValues(t, 1, atomic.LoadInt32(&f.slots.releaseUserCalled))
			require.EqualValues(t, 1, atomic.LoadInt32(&f.slots.releaseAccountCalled))
			require.EqualValues(t, 1, lease.ingressRelease.Load())
			lease.admission.mu.Lock()
			require.Equal(t, 1, lease.admission.releaseCalls)
			require.Empty(t, lease.admission.active)
			lease.admission.mu.Unlock()
			if scope == "key" {
				require.GreaterOrEqual(t, lease.keyRefresh.Load(), int32(1))
			} else {
				require.GreaterOrEqual(t, lease.ingressRefresh.Load(), int32(1))
			}
		})
	}
}

func TestOpenAISiwcWSHandlerRevokedKeyBlocksNextTurn(t *testing.T) {
	f := newSIWCWSHandlerFixture(t, true, func(conn *coderws.Conn, ctx context.Context, _ []byte) {
		_ = conn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.completed","response":{"id":"resp_key_siwc","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}}`))
	})
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	client, done := siwcHandlerWSClient(t, ctx, f)
	require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"model":"gpt-4o-mini","input":[]}`)))
	_, event, err := client.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, "response.completed", gjson.GetBytes(event, "type").String())
	require.NoError(t, f.keyRepo.adminUpdate(f.keyService, func(key *service.APIKey, _ *service.Group) { key.Status = service.StatusAPIKeyDisabled }))
	require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"previous_response_id":"resp_key_siwc","input":[]}`)))
	_, event, err = client.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, "response.failed", gjson.GetBytes(event, "type").String())
	require.Equal(t, "api_key_rejected", gjson.GetBytes(event, "response.error.code").String())
	_, _, _ = client.Read(ctx)
	var ginCtx *gin.Context
	select {
	case ginCtx = <-done:
	case <-ctx.Done():
		t.Fatal("key-rejected handler did not close")
	}
	require.False(t, service.OpenAISiwcWSAccountFailure(ginCtx))
	require.EqualValues(t, 1, f.requests.Load())
	require.EqualValues(t, 1, f.dialer.calls.Load())
	require.EqualValues(t, 1, atomic.LoadInt32(&f.slots.releaseAccountCalled))
	require.EqualValues(t, 1, atomic.LoadInt32(&f.slots.releaseUserCalled))
}
