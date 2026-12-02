package handler

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenAIWSNextAttemptMessageUsesCurrentTurnPayload(t *testing.T) {
	firstMessage := []byte(`{"type":"response.create","input":"first"}`)
	currentTurn := []byte(`{"type":"response.create","input":"turn-281"}`)

	next, ok := openAIWSNextAttemptMessage(firstMessage, currentTurn, true)

	require.True(t, ok)
	require.Equal(t, currentTurn, next)
	next[0] = 'x'
	require.Equal(t, byte('{'), currentTurn[0], "retry payload must be cloned")
}

func TestOpenAIWSNextAttemptMessageRejectsMissingCurrentTurnPayload(t *testing.T) {
	next, ok := openAIWSNextAttemptMessage([]byte(`{"type":"response.create"}`), nil, true)

	require.False(t, ok)
	require.Nil(t, next)
}

func TestOpenAIWSNextAttemptMessageKeepsInitialMessageForFirstTurnFailover(t *testing.T) {
	firstMessage := []byte(`{"type":"response.create","input":"first"}`)

	next, ok := openAIWSNextAttemptMessage(firstMessage, nil, false)

	require.True(t, ok)
	require.Equal(t, firstMessage, next)
}

func TestOpenAIResponsesWebSocket_LaterTurnWaitPlanInvalidReselectsAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(4205)
	firstAccountID := int64(9920)
	secondAccountID := int64(9921)
	accounts := []service.Account{
		{
			ID:          firstAccountID,
			Name:        "deleted-after-first-turn",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"api_key": "sk-first", "base_url": "https://api.example.test"},
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
				"openai_apikey_responses_websockets_v2_mode":    service.OpenAIWSIngressModeHTTPBridge,
			},
		},
		{
			ID:          secondAccountID,
			Name:        "replacement-account",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    10,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"api_key": "sk-second", "base_url": "https://api.example.test"},
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
				"openai_apikey_responses_websockets_v2_mode":    service.OpenAIWSIngressModeHTTPBridge,
			},
		},
	}

	var firstDeleted atomic.Bool
	var waitPlanInvalidations atomic.Int32
	repo := openAIHandlerAccountRepoStub{
		accounts: accounts,
		getWaitPlanAccountFn: func(_ context.Context, id int64) (*service.Account, error) {
			if id == firstAccountID && firstDeleted.Load() {
				waitPlanInvalidations.Add(1)
				return nil, service.ErrAccountNotFound
			}
			for i := range accounts {
				if accounts[i].ID == id {
					account := accounts[i]
					account.GroupIDs = append([]int64(nil), accounts[i].GroupIDs...)
					return &account, nil
				}
			}
			return nil, service.ErrAccountNotFound
		},
	}

	var upstreamMu sync.Mutex
	var upstreamAccountIDs []int64
	upstream := &openAIHandlerHTTPUpstreamStub{
		responder: func(req *http.Request, accountID int64) (*http.Response, error) {
			upstreamMu.Lock()
			upstreamAccountIDs = append(upstreamAccountIDs, accountID)
			upstreamMu.Unlock()

			var body string
			switch accountID {
			case firstAccountID:
				body = `data: {"type":"response.completed","response":{"id":"resp_first","output":[{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"output_text","text":"first-ok"}]},{"id":"fc_1","type":"function_call","call_id":"call_1","name":"inspect","arguments":"{}"}],"usage":{"input_tokens":1,"output_tokens":1}}}` + "\n\n"
			case secondAccountID:
				body = `data: {"type":"response.completed","response":{"id":"resp_second","output":[{"id":"msg_2","type":"message","role":"assistant","content":[{"type":"output_text","text":"second-ok"}]}],"usage":{"input_tokens":4,"output_tokens":1}}}` + "\n\n"
			default:
				return nil, &service.AccountWaitPlanInvalidError{AccountID: accountID, Reason: service.AccountWaitPlanInvalidNotFound}
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    req,
			}, nil
		},
	}

	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.IngressInterTurnIdleTimeoutSeconds = 3
	cfg.Gateway.MaxAccountSwitches = 3

	var successfulAccountAcquires atomic.Int32
	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) {
			successfulAccountAcquires.Add(1)
			return true, nil
		},
	}
	keyAdmissionCache := newGenerationAdmissionCache()
	keyAdmissionCache.rpmEnforce = true
	concurrencyService := service.NewConcurrencyService(&generationBridgeCache{concurrencyCacheMock: cache, admission: keyAdmissionCache})
	billingCacheService := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
	t.Cleanup(billingCacheService.Stop)
	gatewayService := service.NewOpenAIGatewayService(
		repo,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		concurrencyService,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheService,
		upstream,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)
	keyRepo := newWSGroupPricingAPIKeyRepoStub(1)
	keyRepo.apiKey.ID = 1805
	keyRepo.apiKey.UserID = 1705
	keyRepo.apiKey.User.ID = 1705
	keyRepo.apiKey.GroupID = &groupID
	keyRepo.group.ID = groupID
	keyRepo.apiKey.ConcurrencyLimit = 1
	keyRepo.apiKey.RPMLimit = 2
	keyRepo.apiKey.RequestLimitsLoaded = true
	keyService := newWSGroupPricingAPIKeyService(keyRepo)
	h := NewOpenAIGatewayHandler(
		gatewayService,
		concurrencyService,
		billingCacheService,
		keyService,
		cfg,
	)

	apiKey, err := keyService.GetByKey(context.Background(), wsGroupPricingKey)
	require.NoError(t, err)
	handlerDone := make(chan struct{})
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: 1})
		c.Next()
	})
	router.GET("/openai/v1/responses", func(c *gin.Context) {
		h.ResponsesWebSocket(c)
		close(handlerDone)
	})
	handlerServer := httptest.NewServer(router)
	defer handlerServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(
		dialCtx,
		"ws"+strings.TrimPrefix(handlerServer.URL, "http")+"/openai/v1/responses",
		&coderws.DialOptions{CompressionMode: coderws.CompressionContextTakeover},
	)
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = clientConn.CloseNow() }()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.6-sol","input":[{"role":"user","content":"first"}]}`))
	cancelWrite()
	require.NoError(t, err)

	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	_, firstCompleted, err := clientConn.Read(readCtx)
	cancelRead()
	require.NoError(t, err)
	require.Equal(t, "response.completed", gjson.GetBytes(firstCompleted, "type").String())
	require.Equal(t, "resp_first", gjson.GetBytes(firstCompleted, "response.id").String())

	firstDeleted.Store(true)
	writeCtx, cancelWrite = context.WithTimeout(context.Background(), 3*time.Second)
	secondPayload := []byte(`{"type":"response.create","model":"gpt-5.6-sol","previous_response_id":"resp_first","input":[{"type":"function_call_output","call_id":"call_1","output":"second"}]}`)
	err = clientConn.Write(writeCtx, coderws.MessageText, secondPayload)
	cancelWrite()
	require.NoError(t, err)

	readCtx, cancelRead = context.WithTimeout(context.Background(), 5*time.Second)
	_, secondCompleted, err := clientConn.Read(readCtx)
	cancelRead()
	require.NoError(t, err)
	require.Equal(t, "response.completed", gjson.GetBytes(secondCompleted, "type").String())
	require.Equal(t, "resp_second", gjson.GetBytes(secondCompleted, "response.id").String())
	keyAdmissionCache.mu.Lock()
	require.Equal(t, 2, keyAdmissionCache.rpmCalls, "replaying a later turn as attempt turn=1 must retain its RPM identity")
	require.Equal(t, 2, keyAdmissionCache.rpmAdmitted)
	keyAdmissionCache.mu.Unlock()

	// The same raw frame from the client is a third logical generation. The
	// already-admitted replay above exhausted RPM=2, so it cannot reach upstream.
	writeCtx, cancelWrite = context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, secondPayload)
	cancelWrite()
	require.NoError(t, err)
	readCtx, cancelRead = context.WithTimeout(context.Background(), 3*time.Second)
	_, terminal, err := clientConn.Read(readCtx)
	cancelRead()
	require.NoError(t, err)
	require.Equal(t, keyRPMLimitCode, gjson.GetBytes(terminal, "response.error.code").String())
	readCtx, cancelRead = context.WithTimeout(context.Background(), 3*time.Second)
	_, _, closeErr := clientConn.Read(readCtx)
	cancelRead()
	require.Equal(t, coderws.StatusTryAgainLater, coderws.CloseStatus(closeErr))

	select {
	case <-handlerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("websocket handler did not finish after replacement-account turn")
	}

	upstreamMu.Lock()
	calls := append([]int64(nil), upstreamAccountIDs...)
	upstreamMu.Unlock()
	require.Equal(t, []int64{firstAccountID, secondAccountID}, calls)
	require.Positive(t, waitPlanInvalidations.Load(), "later-turn pre-acquire validation must observe account deletion")
	require.Equal(t, successfulAccountAcquires.Load(), atomic.LoadInt32(&cache.releaseAccountCalled), "all old and replacement account slots must be released")
	require.Zero(t, atomic.LoadInt32(&cache.accountWaitCount))
	keyAdmissionCache.mu.Lock()
	defer keyAdmissionCache.mu.Unlock()
	require.Equal(t, 3, keyAdmissionCache.rpmCalls)
	require.Equal(t, 2, keyAdmissionCache.rpmAdmitted)
	require.Empty(t, keyAdmissionCache.active)
}
