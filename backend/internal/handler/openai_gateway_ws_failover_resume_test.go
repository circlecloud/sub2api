package handler

import (
	"context"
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
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIWSSessionAdmissionReleasesWrappedSlotOnce(t *testing.T) {
	for _, tc := range []struct {
		name         string
		previousID   string
		canMove      bool
		switches     int
		wantRetry    bool
		wantExcluded bool
	}{
		{name: "reselect", wantRetry: true, wantExcluded: true},
		{name: "movable_previous_response", previousID: "resp_1", canMove: true, wantRetry: true, wantExcluded: true},
		{name: "pinned_previous_response", previousID: "resp_1"},
		{name: "budget_exhausted", switches: 2, wantExcluded: true},
	} {
		for _, cancelFirst := range []bool{false, true} {
			order := "exit_then_cancel"
			if cancelFirst {
				order = "cancel_then_exit"
			}
			t.Run(tc.name+"/"+order, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var rejectedReleases, replacementReleases atomic.Int32
				var slots openAIWSTurnSlots
				rejectedRelease := wrapReleaseOnDone(ctx, func() { rejectedReleases.Add(1) })
				slots.setAccount(rejectedRelease)
				releaseAccountSlot := slots.releaseAccount
				failed := make(map[int64]struct{})
				switches := tc.switches
				func() {
					defer releaseAccountSlot()
					retry := retryOpenAIWSSessionAdmission(releaseAccountSlot, tc.previousID, tc.canMove, failed, 1, &switches, 2)
					require.Equal(t, tc.wantRetry, retry)
					require.False(t, slots.hasAccount(), "rejected slot must be consumed before reselect or exit")
					require.Equal(t, int32(1), rejectedReleases.Load())
					_, excluded := failed[1]
					require.Equal(t, tc.wantExcluded, excluded)
					if retry {
						require.Equal(t, tc.switches+1, switches)
						slots.setAccount(wrapReleaseOnDone(ctx, func() { replacementReleases.Add(1) }))
					} else {
						require.Equal(t, tc.switches, switches)
					}
					if cancelFirst {
						cancel()
						if retry {
							require.Eventually(t, func() bool { return replacementReleases.Load() == 1 }, time.Second, time.Millisecond)
						}
					}
				}()
				cancel()
				// Exercise a late callback deterministically rather than relying on
				// the cancellation goroutine being scheduled before the assertion.
				rejectedRelease()
				releaseAccountSlot()
				require.Equal(t, int32(1), rejectedReleases.Load())
				if tc.wantRetry {
					require.Equal(t, int32(1), replacementReleases.Load())
				} else {
					require.Zero(t, replacementReleases.Load())
				}
			})
		}
	}
}

func TestOpenAIWSTurnSlotsReleaseCallbacksRunOutsideLock(t *testing.T) {
	var slots openAIWSTurnSlots
	var firstUser, firstAccount, nextUser, nextAccount atomic.Int32
	accountReleaseStarted := make(chan struct{})
	allowAccountRelease := make(chan struct{})
	var unblock sync.Once
	t.Cleanup(func() { unblock.Do(func() { close(allowAccountRelease) }) })
	slots.setUser(func() { firstUser.Add(1) })
	slots.setAccount(func() {
		firstAccount.Add(1)
		close(accountReleaseStarted)
		<-allowAccountRelease
	})
	epoch := slots.beginAttempt()
	completed := make(chan struct{})
	go func() {
		slots.completeTurn(epoch)
		close(completed)
	}()
	select {
	case <-accountReleaseStarted:
	case <-time.After(time.Second):
		t.Fatal("first turn did not enter its detached release callback")
	}

	published := make(chan bool, 1)
	go func() {
		sequence, active := slots.beginTurn(epoch)
		published <- active && slots.publish(epoch, sequence, openAIWSTurnSlotReleases{
			user:    func() { nextUser.Add(1) },
			account: func() { nextAccount.Add(1) },
		})
	}()
	select {
	case accepted := <-published:
		require.True(t, accepted)
	case <-time.After(time.Second):
		t.Fatal("new admission waited for an old release callback under the slot lock")
	}
	unblock.Do(func() { close(allowAccountRelease) })
	<-completed
	require.Equal(t, int32(1), firstUser.Load())
	require.Equal(t, int32(1), firstAccount.Load())
	require.Zero(t, nextUser.Load(), "the old completion releases only its detached callbacks")
	require.Zero(t, nextAccount.Load())
	slots.completeTurn(epoch)
	slots.endAttempt(epoch)
	slots.release()
	require.Equal(t, int32(1), nextUser.Load())
	require.Equal(t, int32(1), nextAccount.Load())
}

func TestOpenAIWSTurnSlotsLateCompletionsPreserveNewAdmission(t *testing.T) {
	var slots openAIWSTurnSlots
	var userReleases, accountReleases [3]atomic.Int32
	slots.setUser(func() { userReleases[0].Add(1) })
	slots.setAccount(func() { accountReleases[0].Add(1) })
	epoch := slots.beginAttempt()
	// Two successive BeforeTurn calls may both carry ingress turn=2. Slot
	// ownership instead advances once per admission, independently of that ID.
	for index := 1; index < 3; index++ {
		sequence, active := slots.beginTurn(epoch)
		require.True(t, active)
		require.True(t, slots.publish(epoch, sequence, openAIWSTurnSlotReleases{
			user:    func() { userReleases[index].Add(1) },
			account: func() { accountReleases[index].Add(1) },
		}))
	}
	for completed := 0; completed < 2; completed++ {
		slots.completeTurn(epoch)
		require.Zero(t, userReleases[2].Load())
		require.Zero(t, accountReleases[2].Load(), "a previous completion must not release the third admission")
	}
	slots.completeTurn(epoch)
	slots.endAttempt(epoch)
	for index := range userReleases {
		require.Equal(t, int32(1), userReleases[index].Load())
		require.Equal(t, int32(1), accountReleases[index].Load())
	}
}

func TestOpenAIWSTurnSlotsEndedAttemptRejectsLateAcquisition(t *testing.T) {
	for _, accountAcquired := range []bool{false, true} {
		name := "user_only"
		if accountAcquired {
			name = "both_slots"
		}
		t.Run(name, func(t *testing.T) {
			var slots openAIWSTurnSlots
			oldEpoch := slots.beginAttempt()
			sequence, active := slots.beginTurn(oldEpoch)
			require.True(t, active)
			acquired := make(chan struct{})
			allowPublish := make(chan struct{})
			published := make(chan bool, 1)
			var lateUser, lateAccount, nextUser, nextAccount atomic.Int32
			go func() {
				releases := openAIWSTurnSlotReleases{user: func() { lateUser.Add(1) }}
				if accountAcquired {
					releases.account = func() { lateAccount.Add(1) }
				}
				close(acquired)
				<-allowPublish
				published <- slots.publish(oldEpoch, sequence, releases)
			}()
			<-acquired
			slots.endAttempt(oldEpoch)
			slots.setUser(func() { nextUser.Add(1) })
			slots.setAccount(func() { nextAccount.Add(1) })
			nextEpoch := slots.beginAttempt()
			close(allowPublish)
			require.False(t, <-published)
			slots.completeTurn(oldEpoch)
			slots.endAttempt(oldEpoch)
			require.Equal(t, int32(1), lateUser.Load())
			if accountAcquired {
				require.Equal(t, int32(1), lateAccount.Load())
			} else {
				require.Zero(t, lateAccount.Load())
			}
			require.Zero(t, nextUser.Load())
			require.Zero(t, nextAccount.Load())
			slots.endAttempt(nextEpoch)
			slots.release()
			require.Equal(t, int32(1), nextUser.Load())
			require.Equal(t, int32(1), nextAccount.Load())
		})
	}
}

func TestOpenAIWSTurnSlotsConcurrentCleanupReleasesOnce(t *testing.T) {
	var slots openAIWSTurnSlots
	var users, accounts atomic.Int32
	slots.setUser(func() { users.Add(1) })
	slots.setAccount(func() { accounts.Add(1) })
	epoch := slots.beginAttempt()
	start := make(chan struct{})
	var done sync.WaitGroup
	for range 16 {
		done.Add(1)
		go func() {
			defer done.Done()
			<-start
			slots.completeTurn(epoch)
			slots.releaseAccount()
			slots.endAttempt(epoch)
			slots.release()
		}()
	}
	close(start)
	done.Wait()
	require.Equal(t, int32(1), users.Load())
	require.Equal(t, int32(1), accounts.Load())
	require.False(t, slots.hasUser())
	require.False(t, slots.hasAccount())
}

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

func TestOpenAIResponsesWebSocket_BillingGroupMigrationUsesCurrentTurnContext(t *testing.T) {
	const (
		boundFirstPayload    = `{"type":"response.create","model":"gpt-5.4","stream":true,"previous_response_id":"resp_external_bound","input":[{"type":"function_call_output","call_id":"call_external","output":"first"}]}`
		independentPayload   = `{"type":"response.create","model":"gpt-5.4","stream":true,"input":[{"role":"user","content":"independent"}]}`
		reconstructedPayload = `{"type":"response.create","model":"gpt-5.4","stream":true,"previous_response_id":"resp_ws_9901_1","input":[{"type":"function_call","call_id":"call_rebuilt","name":"inspect","arguments":"{}"},{"type":"function_call_output","call_id":"call_rebuilt","output":"rebuilt"}]}`
		boundToolPayload     = `{"type":"response.create","model":"gpt-5.4","stream":true,"previous_response_id":"resp_ws_9901_1","input":[{"type":"function_call_output","call_id":"call_without_context","output":"bound"}]}`
	)
	for _, tc := range []struct {
		name          string
		mode          string
		firstPayload  string
		secondPayload string
		keepBound     bool
	}{
		{name: "bound_first_turn_then_independent_turn", mode: service.OpenAIWSIngressModeCtxPool, firstPayload: boundFirstPayload, secondPayload: independentPayload},
		{name: "bound_first_turn_then_self_contained_tool_turn", mode: service.OpenAIWSIngressModeCtxPool, firstPayload: boundFirstPayload, secondPayload: reconstructedPayload},
		{name: "independent_first_turn_then_bound_tool_turn", mode: service.OpenAIWSIngressModeCtxPool, secondPayload: boundToolPayload, keepBound: true},
		{name: "bound_first_turn_then_self_contained_tool_turn", mode: service.OpenAIWSIngressModePassthrough, firstPayload: boundFirstPayload, secondPayload: reconstructedPayload},
		{name: "independent_first_turn_then_bound_tool_turn", mode: service.OpenAIWSIngressModePassthrough, secondPayload: boundToolPayload, keepBound: true},
	} {
		t.Run(tc.mode+"/"+tc.name, func(t *testing.T) {
			got := runOpenAIResponsesWebSocketBillingGroupExhaustionCase(t, openAIResponsesWSBillingGroupExhaustionCase{
				mode: tc.mode, includeSecond: true, firstPayload: tc.firstPayload, secondPayload: tc.secondPayload,
				waitFirstBilling: true, keepSecondTurnBound: tc.keepBound,
			})
			require.Equal(t, []int64{9901}, got.firstAccountCalls)
			if tc.keepBound {
				require.Empty(t, got.secondAccountCalls, "a later turn needs its own reconstruction proof")
				require.NotContains(t, got.accountAcquires, int64(9902))
				require.Equal(t, coderws.StatusPolicyViolation, coderws.CloseStatus(got.closeErr))
				return
			}
			require.Equal(t, []int64{9902}, got.secondAccountCalls)
			require.Contains(t, got.accountAcquires, int64(9902))
			require.Len(t, got.secondAccountPayloads, 1)
			require.JSONEq(t, gjson.Get(tc.secondPayload, "input").Raw, gjson.GetBytes(got.secondAccountPayloads[0], "input").Raw, "migration must replay this turn rather than the connection's first frame")
			require.Empty(t, gjson.GetBytes(got.secondAccountPayloads[0], "previous_response_id").String(), "a migrated turn must use its self-contained input")
			require.True(t, openAIWSClientEventsContainValue(got.clientEvents, "response.completed", "response.id", "resp_ws_9902_1"))
			require.NoError(t, got.closeErr)
		})
	}
}

func TestOpenAIResponsesWebSocket_BillingGroupMigrationKeepsCurrentTurnModel(t *testing.T) {
	for _, tc := range []struct {
		name          string
		mode          string
		sessionUpdate bool
	}{
		{name: "oauth_http_bridge_channel_alias", mode: service.OpenAIWSIngressModeHTTPBridge},
		{name: "passthrough_session_model_alias", mode: service.OpenAIWSIngressModePassthrough, sessionUpdate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const initialModel, requestedModel = "entry-alias", "premium-alias"
			mappings := map[int64]map[string]string{
				4301: {"entry-alias": "gpt-5.6-terra", "premium-alias": "gpt-6.1-sol"},
				4302: {"entry-alias": "gpt-5.6-terra", "premium-alias": "gpt-6.1-sol", "gpt-6.1-sol": "gpt-5.6-terra"},
			}
			firstPayload := fmt.Sprintf(`{"type":"response.create","model":%q,"stream":true,"input":[{"role":"user","content":"initial"}]}`, initialModel)
			secondPayload := fmt.Sprintf(`{"type":"response.create","model":%q,"stream":true,"input":[{"role":"user","content":"current"}]}`, requestedModel)
			sessionModel := ""
			if tc.sessionUpdate {
				sessionModel = requestedModel
				secondPayload = `{"type":"response.create","stream":true,"input":[{"role":"user","content":"current"}]}`
			}
			got := runOpenAIResponsesWebSocketBillingGroupExhaustionCase(t, openAIResponsesWSBillingGroupExhaustionCase{
				mode: tc.mode, includeSecond: true, splitTextModels: true, waitFirstBilling: true,
				firstPayload: firstPayload, secondPayload: secondPayload, channelMappings: mappings, sessionUpdateModel: sessionModel,
			})
			require.Equal(t, []int64{9901}, got.firstAccountCalls)
			require.Equal(t, []int64{9903}, got.secondAccountCalls, "the paid-only current model must exclude the free account before acquiring its slot")
			require.NotContains(t, got.accountAcquires, int64(9902))
			require.Len(t, got.secondAccountPayloads, 1)
			require.Equal(t, "gpt-6.1-sol", gjson.GetBytes(got.secondAccountPayloads[0], "model").String())
			require.Equal(t, "current", gjson.GetBytes(got.secondAccountPayloads[0], "input.0.content").String())
			require.Len(t, got.usageLogs, 2)
			usage := got.usageLogs[1]
			require.Equal(t, int64(9903), usage.AccountID)
			require.NotNil(t, usage.GroupID)
			require.Equal(t, int64(4302), *usage.GroupID)
			require.Equal(t, requestedModel, usage.RequestedModel)
			require.NotNil(t, usage.UpstreamModel)
			require.Equal(t, "gpt-6.1-sol", *usage.UpstreamModel)
			require.Len(t, got.billingCommands, 2)
			command := got.billingCommands[1]
			require.Equal(t, int64(9903), command.AccountID)
			require.Equal(t, int64(4302), command.ActualGroupID)
			require.Equal(t, requestedModel, command.Model)
			require.InDelta(t, 5, command.ActualCost, 1e-8, "billing must use the current upstream model's price rather than the first model's price")
			require.NoError(t, got.closeErr)
		})
	}
}
