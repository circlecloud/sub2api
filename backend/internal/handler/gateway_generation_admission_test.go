package handler

import (
	"context"
	"encoding/json"
	"errors"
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
)

type generationAdmissionCache struct {
	*helperConcurrencyCacheStub
	mu             sync.Mutex
	acquireAllowed bool
	acquireErr     error
	rpmAllowed     bool
	rpmEnforce     bool
	rpmAdmitted    int
	rpmErr         error
	active         map[string]struct{}
	acquireCalls   int
	rpmCalls       int
	releaseCalls   int
	limits         []int
}

func newGenerationAdmissionCache() *generationAdmissionCache {
	return &generationAdmissionCache{helperConcurrencyCacheStub: &helperConcurrencyCacheStub{userSeq: []bool{true, true, true, true}}, acquireAllowed: true, rpmAllowed: true, active: make(map[string]struct{})}
}

func (s *generationAdmissionCache) AcquireKeyGenerationSlot(ctx context.Context, _ int64, limit int, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.acquireCalls++
	s.limits = append(s.limits, limit)
	if s.acquireErr != nil || !s.acquireAllowed {
		return false, s.acquireErr
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	s.active[id] = struct{}{}
	return true, nil
}
func (s *generationAdmissionCache) RefreshKeyGenerationSlot(_ context.Context, _ int64, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.active[id]
	return ok, nil
}
func (s *generationAdmissionCache) ReleaseKeyGenerationSlot(_ context.Context, _ int64, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.active[id]; ok {
		delete(s.active, id)
		s.releaseCalls++
	}
	return nil
}
func (s *generationAdmissionCache) AdmitKeyGenerationRPM(_ context.Context, _ int64, limit int) (service.KeyRPMResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rpmCalls++
	allowed := s.rpmAllowed && (!s.rpmEnforce || limit <= 0 || s.rpmAdmitted < limit)
	if allowed && s.rpmErr == nil {
		s.rpmAdmitted++
	}
	return service.KeyRPMResult{Allowed: allowed, Remaining: 0, RetryAfter: 17 * time.Second}, s.rpmErr
}

func generationAdmissionContext(t *testing.T, key *service.APIKey) *gin.Context {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), key)
	return c
}

func TestGenerationAdmissionRejectsAndReleasesUserAndStats(t *testing.T) {
	for _, tc := range []struct {
		name        string
		configure   func(*generationAdmissionCache)
		target      error
		keyReleases int
	}{
		{"concurrency", func(s *generationAdmissionCache) { s.acquireAllowed = false }, service.ErrKeyConcurrencyLimit, 0},
		{"rpm", func(s *generationAdmissionCache) { s.rpmAllowed = false }, service.ErrKeyRPMLimit, 1},
		{"backend", func(s *generationAdmissionCache) { s.acquireErr = errors.New("offline") }, service.ErrKeyAdmissionUnavailable, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := newGenerationAdmissionCache()
			tc.configure(cache)
			helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0)
			c := generationAdmissionContext(t, &service.APIKey{ID: 77, ConcurrencyLimit: 1, RPMLimit: 2, RequestLimitsLoaded: true})
			started := false
			release, err := helper.AcquireGenerationUserSlotWithQueue(c, 7, 2, false, &started)
			require.ErrorIs(t, err, tc.target)
			require.Nil(t, release)
			cache.helperConcurrencyCacheStub.mu.Lock()
			require.Equal(t, 1, cache.userAcquireCalls)
			require.Equal(t, 1, cache.userReleaseCalls)
			require.Equal(t, 1, cache.apiKeyTrackCalls)
			require.Equal(t, 1, cache.apiKeyReleaseCalls)
			require.Zero(t, cache.waitIncrementCalls)
			cache.helperConcurrencyCacheStub.mu.Unlock()
			cache.mu.Lock()
			require.Empty(t, cache.active)
			require.Equal(t, tc.keyReleases, cache.releaseCalls)
			cache.mu.Unlock()
		})
	}
}

func TestGenerationAdmissionRetryUsesStableContextAndChargesRPMOnce(t *testing.T) {
	cache := newGenerationAdmissionCache()
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0)
	c := generationAdmissionContext(t, &service.APIKey{ID: 77, ConcurrencyLimit: 1, RPMLimit: 2, RequestLimitsLoaded: true})
	started := false
	first, err := helper.AcquireGenerationUserSlotWithQueue(c, 7, 2, false, &started)
	require.NoError(t, err)
	firstCtx := c.Request.Context()
	first()
	first()
	require.ErrorIs(t, firstCtx.Err(), context.Canceled)
	// A routing fallback may add values after the preceding handler released its lease.
	type routeKey struct{}
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), routeKey{}, "next"))
	second, err := helper.AcquireGenerationUserSlotWithQueue(c, 7, 2, false, &started)
	require.NoError(t, err)
	require.NoError(t, c.Request.Context().Err())
	require.Equal(t, "next", c.Request.Context().Value(routeKey{}))
	second()
	cache.mu.Lock()
	defer cache.mu.Unlock()
	require.Equal(t, 2, cache.acquireCalls)
	require.Equal(t, 1, cache.rpmCalls)
	require.Equal(t, 2, cache.releaseCalls)
	require.Empty(t, cache.active)
}

func TestGenerationAdmissionLostLeaseStopsFallbackAndPreserves503(t *testing.T) {
	c := generationAdmissionContext(t, &service.APIKey{ID: 77, RPMLimit: 1})
	state := prepareGenerationAdmission(c)
	leaseCtx, cancel := context.WithCancelCause(c.Request.Context())
	state.execution = leaseCtx
	c.Request = c.Request.WithContext(leaseCtx)
	cancel(service.ErrKeyAdmissionUnavailable)
	require.ErrorIs(t, context.Cause(generationRequestParent(c)), service.ErrKeyAdmissionUnavailable)
	cache := newGenerationAdmissionCache()
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0)
	started := false
	release, err := helper.AcquireGenerationUserSlotWithQueue(c, 7, 2, false, &started)
	require.ErrorIs(t, err, service.ErrKeyAdmissionUnavailable)
	require.Nil(t, release)
	require.Zero(t, cache.userAcquireCalls, "lost capacity is not an account/group retry")
	h := &OpenAIGatewayHandler{}
	h.handleConcurrencyError(c, context.Canceled, "account", false)
	require.Equal(t, http.StatusServiceUnavailable, c.Writer.Status())
}

func TestGenerationAdmissionPanicFallbackDistinguishesExecutionAndClientCancellation(t *testing.T) {
	for _, protocol := range []string{"openai", "anthropic"} {
		for _, reason := range []string{"released", "lease_lost", "client_canceled"} {
			t.Run(protocol+"/"+reason, func(t *testing.T) {
				cache := newGenerationAdmissionCache()
				helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0)
				c := generationAdmissionContext(t, &service.APIKey{ID: 77, RPMLimit: 1})
				recorder := httptest.NewRecorder()
				writerContext, _ := gin.CreateTestContext(recorder)
				c.Writer = writerContext.Writer
				parent, cancelParent := context.WithCancel(c.Request.Context())
				defer cancelParent()
				c.Request = c.Request.WithContext(parent)
				started := false
				release, err := helper.AcquireGenerationUserSlotWithQueue(c, 7, 2, false, &started)
				require.NoError(t, err)
				if reason == "lease_lost" {
					lostCtx, cancelLost := context.WithCancelCause(c.Request.Context())
					cancelLost(service.ErrKeyAdmissionUnavailable)
					c.Request = c.Request.WithContext(lostCtx)
					value, _ := c.Get(gatewayGenerationAdmissionKey)
					value.(*gatewayGenerationAdmission).execution = lostCtx
				}
				if reason == "client_canceled" {
					cancelParent()
				}
				func() {
					if protocol == "openai" {
						defer (&OpenAIGatewayHandler{}).recoverResponsesPanic(c, &started)
					} else {
						defer func() {
							if recover() != nil {
								(&GatewayHandler{}).ensureForwardErrorResponse(c, started)
							}
						}()
					}
					defer release()
					panic("offline execution panic")
				}()
				switch reason {
				case "client_canceled":
					require.Equal(t, statusClientClosedRequest, c.Writer.Status())
					require.False(t, c.Writer.Written(), "disconnected client must not receive a fallback body")
					require.Empty(t, recorder.Body.String())
				case "lease_lost":
					require.Equal(t, http.StatusServiceUnavailable, c.Writer.Status())
					require.True(t, c.Writer.Written())
					require.Contains(t, recorder.Body.String(), keyAdmissionUnavailableCode)
				default:
					require.Equal(t, http.StatusBadGateway, c.Writer.Status())
					require.True(t, c.Writer.Written(), "normal lease cleanup must not swallow panic recovery")
					require.Contains(t, recorder.Body.String(), "upstream_error")
				}
				cache.mu.Lock()
				require.Empty(t, cache.active)
				require.Equal(t, 1, cache.releaseCalls)
				cache.mu.Unlock()
				cache.helperConcurrencyCacheStub.mu.Lock()
				require.Equal(t, 1, cache.userReleaseCalls)
				require.Equal(t, 1, cache.apiKeyReleaseCalls)
				cache.helperConcurrencyCacheStub.mu.Unlock()
			})
		}
	}
}

func TestGenerationAdmissionNonGenerationHelperDoesNotAdmit(t *testing.T) {
	cache := newGenerationAdmissionCache()
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0)
	c := generationAdmissionContext(t, &service.APIKey{ID: 77, ConcurrencyLimit: 1, RPMLimit: 1, RequestLimitsLoaded: true})
	started := false
	release, err := helper.AcquireUserSlotWithQueue(c, 7, 2, false, &started)
	require.NoError(t, err)
	release()
	cache.mu.Lock()
	defer cache.mu.Unlock()
	require.Zero(t, cache.acquireCalls)
	require.Zero(t, cache.rpmCalls)
	require.Equal(t, 1, cache.apiKeyTrackCalls)
}

func TestGenerationAdmissionConfiguredMissingCapabilityFailsClosed(t *testing.T) {
	helper := NewConcurrencyHelper(service.NewConcurrencyService(&helperConcurrencyCacheStub{userSeq: []bool{true}}), SSEPingFormatNone, 0)
	c := generationAdmissionContext(t, &service.APIKey{ID: 77, RPMLimit: 1, RequestLimitsLoaded: true})
	started := false
	release, err := helper.AcquireGenerationUserSlotWithQueue(c, 7, 2, false, &started)
	require.ErrorIs(t, err, service.ErrKeyAdmissionUnavailable)
	require.Nil(t, release)
}

func TestGenerationAdmissionMissingServiceFailsClosed(t *testing.T) {
	for _, helper := range []*ConcurrencyHelper{nil, {}} {
		c := generationAdmissionContext(t, &service.APIKey{ID: 77, RPMLimit: 1})
		started := false
		release, err := helper.AcquireGenerationUserSlotWithQueue(c, 7, 2, false, &started)
		require.ErrorIs(t, err, service.ErrKeyAdmissionUnavailable)
		require.Nil(t, release)
	}
}

func TestGenerationAdmissionCancellationReleasesAllSlotsOnce(t *testing.T) {
	cache := newGenerationAdmissionCache()
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0)
	c := generationAdmissionContext(t, &service.APIKey{ID: 77, RPMLimit: 1, RequestLimitsLoaded: true})
	parent, cancel := context.WithCancel(c.Request.Context())
	c.Request = c.Request.WithContext(parent)
	started := false
	release, err := helper.AcquireGenerationUserSlotWithQueue(c, 7, 2, false, &started)
	require.NoError(t, err)
	cancel()
	release()
	release()
	require.ErrorIs(t, c.Request.Context().Err(), context.Canceled)
	cache.mu.Lock()
	require.Empty(t, cache.active)
	require.Equal(t, 1, cache.releaseCalls)
	cache.mu.Unlock()
	cache.helperConcurrencyCacheStub.mu.Lock()
	defer cache.helperConcurrencyCacheStub.mu.Unlock()
	require.Equal(t, 1, cache.userReleaseCalls)
	require.Equal(t, 1, cache.apiKeyReleaseCalls)
}

type generationKeyLookup struct {
	key   *service.APIKey
	err   error
	calls int
}

func (l *generationKeyLookup) GetByKey(context.Context, string) (*service.APIKey, error) {
	l.calls++
	return l.key, l.err
}

func TestOpenAIWSGenerationIdentityAndLimitsSurviveReplay(t *testing.T) {
	conn := &service.APIKey{ID: 77, Key: "test-key", ConcurrencyLimit: 3, RPMLimit: 7, RequestLimitsLoaded: true}
	state := newOpenAIWSGenerationAdmission(conn)
	first := state.current()
	var slots openAIWSTurnSlots
	epoch := slots.beginAttempt()
	slots.endAttempt(epoch)
	require.Same(t, first, state.current(), "attempt teardown cannot replace logical generation state")
	lookup := &generationKeyLookup{key: &service.APIKey{ID: 77, ConcurrencyLimit: 1, RPMLimit: 2, RequestLimitsLoaded: true}}
	require.NoError(t, state.clientGenerationReceived(context.Background(), lookup, conn))
	second := state.current()
	require.NotSame(t, first.rpm, second.rpm, "identical client payloads are still independent requests")
	require.Equal(t, 1, second.key.ConcurrencyLimit)
	require.Equal(t, 2, second.key.RPMLimit)
	require.Equal(t, 3, conn.ConcurrencyLimit, "the shared connection authentication snapshot stays immutable")
	epoch = slots.beginAttempt()
	slots.endAttempt(epoch)
	require.Same(t, second.rpm, state.current().rpm)
	require.Equal(t, 1, lookup.calls)
	lookup.key.ConcurrencyLimit = 4
	require.NoError(t, state.clientGenerationReceived(context.Background(), lookup, conn))
	require.Equal(t, 4, state.current().key.ConcurrencyLimit)
	require.Equal(t, 1, second.key.ConcurrencyLimit, "each logical generation owns a scalar snapshot")
}

func TestOpenAIWSGenerationLateAttemptCannotReplaceReplayIdentity(t *testing.T) {
	conn := &service.APIKey{ID: 77, Key: "test-key", RPMLimit: 2}
	state := newOpenAIWSGenerationAdmission(conn)
	var slots openAIWSTurnSlots
	oldEpoch := slots.beginAttempt()
	slots.endAttempt(oldEpoch)
	newEpoch := slots.beginAttempt()
	defer slots.endAttempt(newEpoch)
	current := state.current()
	err := state.clientGenerationReceived(context.Background(), &generationKeyLookup{key: conn}, conn, func(publish func()) bool { return slots.acceptClientGeneration(oldEpoch, publish) })
	require.ErrorIs(t, err, context.Canceled)
	require.Same(t, current, state.current(), "a late callback cannot create a replacement RPM identity")
}

func TestOpenAIWSGenerationConfiguredRefreshFailureFailsClosed(t *testing.T) {
	conn := &service.APIKey{ID: 77, Key: "test-key", RPMLimit: 1}
	state := newOpenAIWSGenerationAdmission(conn)
	err := state.clientGenerationReceived(context.Background(), &generationKeyLookup{err: errors.New("offline")}, conn)
	require.ErrorIs(t, err, service.ErrKeyAdmissionUnavailable)
}

func TestOpenAIWSGenerationFirstFrameAndReplayCountOnce(t *testing.T) {
	cache := newGenerationAdmissionCache()
	h := &OpenAIGatewayHandler{concurrencyHelper: NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0)}
	key := &service.APIKey{ID: 77, ConcurrencyLimit: 2, RPMLimit: 3}
	state := newOpenAIWSGenerationAdmission(key)
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	for i := 0; i < 2; i++ {
		turnCtx, release, err := h.acquireOpenAIWSGenerationSlot(ctx, nil, 7, 2, state.current(), cancel)
		require.NoError(t, err)
		require.NoError(t, turnCtx.Err())
		release()
		release()
		require.NoError(t, ctx.Err(), "normal turn release must not poison the connection or replay")
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	require.Equal(t, 2, cache.acquireCalls)
	require.Equal(t, 1, cache.rpmCalls)
	require.Equal(t, 2, cache.releaseCalls)
}

func TestOpenAIWSGenerationRejectsBeforeAccountOrUpstream(t *testing.T) {
	cache := newGenerationAdmissionCache()
	cache.rpmAllowed = false
	h := &OpenAIGatewayHandler{concurrencyHelper: NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0)}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	state := newOpenAIWSGenerationAdmission(&service.APIKey{ID: 77, RPMLimit: 1})
	_, release, err := h.acquireOpenAIWSGenerationSlot(ctx, nil, 7, 2, state.current(), cancel)
	require.ErrorIs(t, err, service.ErrKeyRPMLimit)
	require.Nil(t, release)
	cache.helperConcurrencyCacheStub.mu.Lock()
	defer cache.helperConcurrencyCacheStub.mu.Unlock()
	require.Zero(t, cache.accountAcquireCalls)
	require.Equal(t, 1, cache.userReleaseCalls)
}

func newGenerationImagesHandler(t *testing.T, cache *generationAdmissionCache, upstream *openAIHandlerHTTPUpstreamStub) *OpenAIGatewayHandler {
	t.Helper()
	account := service.Account{ID: 801, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{2}, Credentials: map[string]any{"api_key": "sk-offline"}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{RunMode: config.RunModeSimple}, upstream, &openAIHandlerUsageLogRepoStub{})
	h.concurrencyHelper = NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0)
	return h
}

func newGenerationImagesContext(path string) (*httptest.ResponseRecorder, *gin.Context) {
	w, c := newOpenAIImagesHandlerTestContext(2, path, `{"model":"gpt-image-2","prompt":"draw a cat"}`)
	key, _ := middleware2.GetAPIKeyFromContext(c)
	key.UserID = 1
	key.Group.Platform = service.PlatformOpenAI
	key.ConcurrencyLimit = 1
	key.RPMLimit = 3
	key.RequestLimitsLoaded = true
	return w, c
}

func TestGenerationAdmissionImagesRejectWithoutUpstreamOrAccountSelection(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configure func(*generationAdmissionCache)
		status    int
		code      string
	}{
		{"concurrency", func(s *generationAdmissionCache) { s.acquireAllowed = false }, 429, keyConcurrencyLimitCode},
		{"rpm", func(s *generationAdmissionCache) { s.rpmAllowed = false }, 429, keyRPMLimitCode},
		{"unavailable", func(s *generationAdmissionCache) { s.acquireErr = errors.New("offline") }, 503, keyAdmissionUnavailableCode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := newGenerationAdmissionCache()
			tc.configure(cache)
			upstream := &openAIHandlerHTTPUpstreamStub{}
			h := newGenerationImagesHandler(t, cache, upstream)
			w, c := newGenerationImagesContext("/v1/images/generations")
			h.Images(c)
			require.Equal(t, tc.status, w.Code)
			require.Contains(t, w.Body.String(), tc.code)
			require.Nil(t, upstream.lastReq)
			cache.mu.Lock()
			require.Equal(t, 1, cache.acquireCalls)
			require.Empty(t, cache.active)
			cache.mu.Unlock()
			cache.helperConcurrencyCacheStub.mu.Lock()
			require.Zero(t, cache.accountAcquireCalls)
			require.Equal(t, 1, cache.userReleaseCalls)
			cache.helperConcurrencyCacheStub.mu.Unlock()
			if tc.code == keyRPMLimitCode {
				require.Equal(t, "17", w.Header().Get("Retry-After"))
			}
		})
	}
}

func TestOpenAIWSGenerationFirstFrameRejectionDoesNotCallUpstream(t *testing.T) {
	cache := newGenerationAdmissionCache()
	cache.rpmAllowed = false
	upstream := &openAIHandlerHTTPUpstreamStub{}
	h := newGenerationImagesHandler(t, cache, upstream)
	h.cfg.Gateway.OpenAIWS.Enabled = true
	h.cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	h.cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		_, c := newGenerationImagesContext("/openai/v1/responses")
		writerCtx, _ := gin.CreateTestContext(w)
		c.Writer = writerCtx.Writer
		c.Request = r
		h.ResponsesWebSocket(c)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	require.NoError(t, err)
	defer conn.CloseNow()
	require.NoError(t, conn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.1"}`)))
	_, body, err := conn.Read(ctx)
	require.NoError(t, err)
	require.Contains(t, string(body), keyRPMLimitCode)
	_, _, closeErr := conn.Read(ctx)
	require.Equal(t, coderws.StatusTryAgainLater, coderws.CloseStatus(closeErr))
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("rejected WebSocket did not finish")
	}
	require.Nil(t, upstream.lastReq)
	cache.mu.Lock()
	require.Equal(t, 1, cache.acquireCalls)
	require.Equal(t, 1, cache.rpmCalls)
	require.Empty(t, cache.active)
	cache.mu.Unlock()
	cache.helperConcurrencyCacheStub.mu.Lock()
	defer cache.helperConcurrencyCacheStub.mu.Unlock()
	require.Zero(t, cache.accountAcquireCalls)
	require.Equal(t, 1, cache.userReleaseCalls)
}

func TestAsyncImageGenerationAdmissionOwnsBackgroundLifecycle(t *testing.T) {
	for _, panics := range []bool{false, true} {
		name := "success"
		if panics {
			name = "panic"
		}
		t.Run(name, func(t *testing.T) {
			cache := newGenerationAdmissionCache()
			cache.accountSeq = []bool{true, true}
			entered := make(chan context.Context, 1)
			finish := make(chan struct{})
			var finishOnce sync.Once
			defer finishOnce.Do(func() { close(finish) })
			var calls atomic.Int32
			upstream := &openAIHandlerHTTPUpstreamStub{responder: func(r *http.Request, _ int64) (*http.Response, error) {
				calls.Add(1)
				entered <- r.Context()
				<-finish
				if panics {
					panic("offline upstream panic")
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"created":1710000000,"data":[{"b64_json":"aGVsbG8="}]}`)), Request: r}, nil
			}}
			openAI := newGenerationImagesHandler(t, cache, upstream)
			store := &asyncImageMemoryStore{tasks: make(map[string]*service.ImageTaskRecord)}
			tasks := service.NewImageTaskServiceWithUploader(store, nil, time.Hour, time.Minute)
			h := NewAsyncImageHandler(tasks, openAI)
			w, c := newGenerationImagesContext("/v1/images/generations/async")
			requestCtx, cancelRequest := context.WithCancel(c.Request.Context())
			defer cancelRequest()
			c.Request = c.Request.WithContext(requestCtx)
			h.Submit(c)
			require.Equal(t, http.StatusAccepted, w.Code)
			var accepted struct {
				TaskID string `json:"task_id"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &accepted))
			var upstreamCtx context.Context
			select {
			case upstreamCtx = <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("background generation did not reach the mock upstream")
			}
			cancelRequest()
			require.NoError(t, upstreamCtx.Err(), "202 request cancellation must not cancel background generation")
			cache.mu.Lock()
			require.Len(t, cache.active, 1)
			require.Equal(t, 1, cache.rpmCalls)
			cache.mu.Unlock()
			finishOnce.Do(func() { close(finish) })
			wantStatus := service.ImageTaskStatusCompleted
			if panics {
				wantStatus = service.ImageTaskStatusFailed
			}
			require.Eventually(t, func() bool {
				task, err := tasks.Get(context.Background(), service.ImageTaskOwner{UserID: 1, APIKeyID: 101}, accepted.TaskID)
				return err == nil && task.Status == wantStatus
			}, 3*time.Second, time.Millisecond)
			cache.mu.Lock()
			require.Empty(t, cache.active)
			require.Equal(t, 1, cache.rpmCalls)
			require.Equal(t, 1, cache.releaseCalls)
			cache.mu.Unlock()
			require.Equal(t, int32(1), calls.Load())
			cache.helperConcurrencyCacheStub.mu.Lock()
			require.Equal(t, 1, cache.userReleaseCalls)
			require.Equal(t, 1, cache.apiKeyTrackCalls)
			require.Equal(t, 1, cache.apiKeyReleaseCalls)
			cache.helperConcurrencyCacheStub.mu.Unlock()
		})
	}
}

func TestAsyncImageGenerationAdmissionRejectionRecordsTaskFailure(t *testing.T) {
	cache := newGenerationAdmissionCache()
	cache.rpmAllowed = false
	upstream := &openAIHandlerHTTPUpstreamStub{}
	store := &asyncImageMemoryStore{tasks: make(map[string]*service.ImageTaskRecord)}
	tasks := service.NewImageTaskServiceWithUploader(store, nil, time.Hour, time.Minute)
	h := NewAsyncImageHandler(tasks, newGenerationImagesHandler(t, cache, upstream))
	w, c := newGenerationImagesContext("/v1/images/generations/async")
	h.Submit(c)
	require.Equal(t, http.StatusAccepted, w.Code)
	var accepted struct {
		TaskID string `json:"task_id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &accepted))
	var failed *service.ImageTask
	require.Eventually(t, func() bool {
		task, err := tasks.Get(context.Background(), service.ImageTaskOwner{UserID: 1, APIKeyID: 101}, accepted.TaskID)
		failed = task
		return err == nil && task.Status == service.ImageTaskStatusFailed
	}, 3*time.Second, time.Millisecond)
	require.Equal(t, http.StatusTooManyRequests, failed.HTTPStatus)
	require.Contains(t, string(failed.Error), keyRPMLimitCode)
	require.Nil(t, upstream.lastReq)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	require.Equal(t, 1, cache.rpmCalls)
	require.Empty(t, cache.active)
}

func TestGenerationAdmissionErrorsKeepKeyAttributionAndStreamStatus(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{service.ErrKeyConcurrencyLimit, 429, "key_concurrency_limit"},
		{service.ErrKeyRPMLimit, 429, "key_rpm_limit"},
		{service.ErrKeyAdmissionUnavailable, 503, "key_admission_unavailable"},
	} {
		status, _, code, _ := concurrencyErrorResponse(tc.err, "user")
		require.Equal(t, tc.status, status)
		require.Equal(t, tc.code, code)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Writer.Header().Set("Content-Type", "text/event-stream")
		_, _ = c.Writer.WriteString(": heartbeat\n\n")
		c.Writer.Flush()
		h := &OpenAIGatewayHandler{}
		h.handleConcurrencyError(c, tc.err, "user", true)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), tc.code)
	}
}
