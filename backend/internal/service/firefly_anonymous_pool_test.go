package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type fireFlyCloseCountingExecutor struct {
	closeCalls atomic.Int64
}

type fireFlyObservedContext struct {
	context.Context
	observed chan struct{}
	once     sync.Once
}

func (c *fireFlyObservedContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.observed) })
	return c.Context.Done()
}

type fireFlyCanceledContext struct {
	done chan struct{}
	err  error
}

func (c *fireFlyCanceledContext) Deadline() (time.Time, bool) {
	return time.Time{}, false
}

func (c *fireFlyCanceledContext) Done() <-chan struct{} {
	return c.done
}

func (c *fireFlyCanceledContext) Err() error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}

func (c *fireFlyCanceledContext) Value(any) any {
	return nil
}

func (e *fireFlyCloseCountingExecutor) Do(_ *http.Request) (*http.Response, error) {
	return nil, errors.New("unexpected firefly executor request")
}

func (e *fireFlyCloseCountingExecutor) CloseIdleConnections() {
	e.closeCalls.Add(1)
}

func newFireFlyAnonymousPoolProxyServer(t *testing.T, label string, started chan<- struct{}, release <-chan struct{}) (*httptest.Server, <-chan string) {
	t.Helper()
	requests := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if started != nil {
			started <- struct{}{}
		}
		if release != nil {
			<-release
		}
		requests <- req.URL.String()
		_, _ = io.WriteString(w, label)
	}))
	t.Cleanup(server.Close)
	return server, requests
}

func doFireFlyAnonymousPoolExecutorRequest(t *testing.T, executor fireFlyHTTPExecutor, targetURL string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, targetURL, nil)
	require.NoError(t, err)
	resp, err := executor.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return string(body)
}

func newFireFlyAnonymousPoolTestSession(id, proxyURL string, deviceTTL time.Duration) *FireFlyAnonymousSession {
	if deviceTTL <= 0 {
		deviceTTL = time.Hour
	}
	now := time.Now()
	session, err := newFireFlyAnonymousSession(&FireFlyAnonymousDevice{
		FP:            "fp-" + id,
		ARP:           "arp-" + id,
		ForterID:      "forter-" + id,
		UsesRemaining: fireFlyAnonymousSessionMaxUses,
		MintedAt:      now,
		ExpiresAt:     now.Add(deviceTTL),
		ProxyURL:      strings.TrimSpace(proxyURL),
	}, &FireFlyToken{
		AccessToken: "ims-" + id,
		GuestID:     "guest-" + id,
		ExpiresAt:   now.Add(time.Hour),
	}, proxyURL)
	if err != nil {
		panic(err)
	}
	return session
}

func cacheFireFlyAnonymousPoolTestSession(t *testing.T, pool *FireFlyAnonymousPool, accountID int64, session *FireFlyAnonymousSession, mode string) {
	t.Helper()
	pool.ReleaseSessionWithReleaseOptions(accountID, session, FireFlyAnonymousSessionReleaseOptions{
		Err:         errors.New("retryable transport error"),
		Mode:        mode,
		SkipConsume: true,
	})
}

func TestFireFlyAnonymousPoolRefillScheduling(t *testing.T) {
	globalOptions := FireFlyAnonymousWarmPoolOptions{
		PoolMode:        FireFlySessionPoolModeGlobalProxy,
		Enabled:         true,
		TargetReady:     5,
		LowWatermark:    3,
		PerProxyTarget:  3,
		RefillBatchSize: 2,
		ProxyCooldown:   time.Minute,
	}
	tests := []struct {
		name           string
		current        string
		assigned       []string
		options        FireFlyAnonymousWarmPoolOptions
		ready          map[string]int
		cooldown       []string
		wrapper        bool
		wantMints      map[string]int
		wantReady      map[string]int
		wantReadyTotal int
	}{
		{
			name:    "single URL wrapper fills its bucket",
			current: " http://single.example:8080 ",
			options: FireFlyAnonymousWarmPoolOptions{
				PoolMode: FireFlySessionPoolModeGlobalProxy, Enabled: true,
				TargetReady: 3, LowWatermark: 1, PerProxyTarget: 3, RefillBatchSize: 3,
			},
			wrapper:        true,
			wantMints:      map[string]int{"http://single.example:8080": 3},
			wantReady:      map[string]int{"http://single.example:8080": 3},
			wantReadyTotal: 3,
		},
		{
			name:           "low watermark stops refill without a cold candidate",
			current:        "http://warm.example:8080",
			options:        globalOptions,
			ready:          map[string]int{"http://warm.example:8080": 3},
			wantMints:      map[string]int{},
			wantReady:      map[string]int{"http://warm.example:8080": 3},
			wantReadyTotal: 3,
		},
		{
			name:     "cold assigned proxy refills above low watermark",
			current:  "http://warm.example:8080",
			assigned: []string{"http://cold.example:8080"},
			options:  globalOptions,
			ready:    map[string]int{"http://warm.example:8080": 3},
			wantMints: map[string]int{
				"http://cold.example:8080": 2,
			},
			wantReady: map[string]int{
				"http://warm.example:8080": 3,
				"http://cold.example:8080": 2,
			},
			wantReadyTotal: 5,
		},
		{
			name:     "target ready prevents cold assigned proxy refill",
			current:  "http://warm.example:8080",
			assigned: []string{"http://cold.example:8080"},
			options: FireFlyAnonymousWarmPoolOptions{
				PoolMode: FireFlySessionPoolModeGlobalProxy, Enabled: true,
				TargetReady: 3, LowWatermark: 3, PerProxyTarget: 3, RefillBatchSize: 2,
			},
			ready:          map[string]int{"http://warm.example:8080": 3},
			wantMints:      map[string]int{},
			wantReady:      map[string]int{"http://warm.example:8080": 3},
			wantReadyTotal: 3,
		},
		{
			name:     "literal direct and empty assigned URLs share one bucket",
			current:  "direct",
			assigned: []string{"", " direct ", "direct"},
			options: FireFlyAnonymousWarmPoolOptions{
				PoolMode: FireFlySessionPoolModeGlobalProxy, Enabled: true,
				TargetReady: 1, LowWatermark: 1, PerProxyTarget: 1, RefillBatchSize: 1,
			},
			wantMints:      map[string]int{"": 1},
			wantReady:      map[string]int{"": 1},
			wantReadyTotal: 1,
		},
		{
			name:     "current direct bucket is stable and assigned URLs are trimmed and deduplicated",
			current:  " ",
			assigned: []string{" http://a.example:8080 ", "", "http://b.example:8080", "http://a.example:8080", "   "},
			options: FireFlyAnonymousWarmPoolOptions{
				PoolMode: FireFlySessionPoolModeGlobalProxy, Enabled: true,
				TargetReady: 2, LowWatermark: 1, PerProxyTarget: 1, RefillBatchSize: 1,
			},
			wantMints:      map[string]int{"": 1, "http://a.example:8080": 1},
			wantReady:      map[string]int{"": 1, "http://a.example:8080": 1},
			wantReadyTotal: 2,
		},
		{
			name:     "cold proxies receive small batches before the current warm proxy",
			current:  "http://warm.example:8080",
			assigned: []string{"http://cold-a.example:8080", "http://cold-b.example:8080"},
			options:  globalOptions,
			ready:    map[string]int{"http://warm.example:8080": 2},
			wantMints: map[string]int{
				"http://cold-a.example:8080": 2,
				"http://cold-b.example:8080": 1,
			},
			wantReady: map[string]int{
				"http://warm.example:8080":   2,
				"http://cold-a.example:8080": 2,
				"http://cold-b.example:8080": 1,
			},
			wantReadyTotal: 5,
		},
		{
			name:     "cooldown removes a proxy from the schedule",
			current:  "http://cooldown.example:8080",
			assigned: []string{"http://ready.example:8080"},
			options: FireFlyAnonymousWarmPoolOptions{
				PoolMode: FireFlySessionPoolModeGlobalProxy, Enabled: true,
				TargetReady: 1, LowWatermark: 1, PerProxyTarget: 1, RefillBatchSize: 1,
			},
			cooldown:       []string{"http://cooldown.example:8080"},
			wantMints:      map[string]int{"http://ready.example:8080": 1},
			wantReady:      map[string]int{"http://ready.example:8080": 1},
			wantReadyTotal: 1,
		},
		{
			name:    "account mode does not run global refill",
			current: "http://account.example:8080",
			options: FireFlyAnonymousWarmPoolOptions{
				PoolMode: FireFlySessionPoolModeAccount, Enabled: true,
				TargetReady: 2, LowWatermark: 1, PerProxyTarget: 2, RefillBatchSize: 2,
			},
			wantMints: map[string]int{},
			wantReady: map[string]int{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool := NewFireFlyAnonymousPool()
			for proxyURL, count := range tt.ready {
				for i := 0; i < count; i++ {
					cacheFireFlyAnonymousPoolTestSession(t, pool, 1, newFireFlyAnonymousPoolTestSession(fmt.Sprintf("ready-%s-%d", proxyURL, i), proxyURL, time.Hour), FireFlySessionPoolModeGlobalProxy)
				}
			}
			for _, proxyURL := range tt.cooldown {
				pool.MarkProxyCooldown(proxyURL, time.Now().Add(time.Minute))
			}

			var mu sync.Mutex
			mints := make(map[string]int)
			mintSession := func(_ context.Context, _ *FireFlyAnonymousDevice, _ int, proxyURL string) (*FireFlyAnonymousSession, error) {
				mu.Lock()
				mints[proxyURL]++
				id := fmt.Sprintf("mint-%s-%d", proxyURL, mints[proxyURL])
				mu.Unlock()
				return newFireFlyAnonymousPoolTestSession(id, proxyURL, time.Hour), nil
			}
			if tt.wrapper {
				pool.MaybeRefillSessionsAsync(context.Background(), tt.current, tt.options, mintSession)
			} else {
				pool.MaybeRefillAssignedSessionsAsync(context.Background(), tt.assigned, tt.current, tt.options, mintSession)
			}

			if len(tt.wantMints) == 0 {
				require.Never(t, func() bool {
					mu.Lock()
					defer mu.Unlock()
					return len(mints) > 0 || pool.Stats(time.Now()).WarmupFlights > 0
				}, 75*time.Millisecond, 5*time.Millisecond)
			} else {
				require.Eventually(t, func() bool {
					mu.Lock()
					defer mu.Unlock()
					return pool.Stats(time.Now()).WarmupFlights == 0 && mapsEqualFireFlyMintCounts(mints, tt.wantMints)
				}, time.Second, 5*time.Millisecond)
			}

			stats := pool.Stats(time.Now())
			require.Equal(t, tt.wantReadyTotal, stats.ReadySessions)
			for proxyURL, count := range tt.wantReady {
				require.Equal(t, count, stats.ReadySessionsByProxyURL[proxyURL], proxyURL)
			}
		})
	}
}

func mapsEqualFireFlyMintCounts(got, want map[string]int) bool {
	if len(got) != len(want) {
		return false
	}
	for proxyURL, count := range want {
		if got[proxyURL] != count {
			return false
		}
	}
	return true
}

func TestFireFlyAnonymousPoolExternalSessionPreventsWarmupOverfill(t *testing.T) {
	pool := NewFireFlyAnonymousPool()
	proxyURL := "http://external-session.example:8080"
	options := FireFlyAnonymousWarmPoolOptions{
		PoolMode: FireFlySessionPoolModeGlobalProxy, Enabled: true,
		TargetReady: 1, LowWatermark: 1, PerProxyTarget: 1, RefillBatchSize: 1,
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	executor := &fireFlyCloseCountingExecutor{}

	pool.MaybeRefillSessionsAsync(context.Background(), proxyURL, options, func(_ context.Context, _ *FireFlyAnonymousDevice, _ int, proxyURL string) (*FireFlyAnonymousSession, error) {
		started <- struct{}{}
		<-release
		session := newFireFlyAnonymousPoolTestSession("warmup-overage", proxyURL, time.Hour)
		session.Device.browserExecutor = executor
		return session, nil
	})
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("warmup mint did not start")
	}

	external := newFireFlyAnonymousPoolTestSession("external", proxyURL, time.Hour)
	cacheFireFlyAnonymousPoolTestSession(t, pool, 42, external, FireFlySessionPoolModeGlobalProxy)
	close(release)

	require.Eventually(t, func() bool {
		stats := pool.Stats(time.Now())
		return stats.WarmupFlights == 0 && stats.ReadySessionsByProxyURL[proxyURL] == 1 && executor.closeCalls.Load() == 1
	}, time.Second, 5*time.Millisecond)
}

func TestFireFlyAnonymousPoolWarmupTTLExpiresAndRefills(t *testing.T) {
	pool := NewFireFlyAnonymousPool()
	proxyURL := "http://ttl.example:8080"
	options := FireFlyAnonymousWarmPoolOptions{
		PoolMode: FireFlySessionPoolModeGlobalProxy, Enabled: true,
		TargetReady: 1, LowWatermark: 1, PerProxyTarget: 1, RefillBatchSize: 1,
		DeviceTTL: 80 * time.Millisecond,
	}
	var calls atomic.Int64
	mintSession := func(_ context.Context, _ *FireFlyAnonymousDevice, _ int, proxyURL string) (*FireFlyAnonymousSession, error) {
		return newFireFlyAnonymousPoolTestSession(fmt.Sprintf("ttl-%d", calls.Add(1)), proxyURL, time.Hour), nil
	}

	pool.MaybeRefillSessionsAsync(context.Background(), proxyURL, options, mintSession)
	require.Eventually(t, func() bool {
		return calls.Load() == 1 && pool.ReadySessionCountForProxyURL(proxyURL, time.Now()) == 1
	}, time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool {
		return pool.ReadySessionCountForProxyURL(proxyURL, time.Now()) == 0
	}, time.Second, 5*time.Millisecond)

	pool.MaybeRefillSessionsAsync(context.Background(), proxyURL, options, mintSession)
	require.Eventually(t, func() bool {
		return calls.Load() == 2 && pool.ReadySessionCountForProxyURL(proxyURL, time.Now()) == 1
	}, time.Second, 5*time.Millisecond)
}

func TestFireFlyAnonymousPool429CooldownBlocksWarmup(t *testing.T) {
	pool := NewFireFlyAnonymousPool()
	account := &Account{ID: 7, Credentials: map[string]any{"anonymous_credential_count": 1}}
	proxyURL := " http://cooldown-429.example:8080 "
	trimmedProxyURL := strings.TrimSpace(proxyURL)
	startedAt := time.Now()

	session, err := pool.AcquireSessionWithOptions(context.Background(), account, nil, proxyURL, FireFlySessionPoolModeGlobalProxy, func(_ context.Context, _ *FireFlyAnonymousDevice, _ int, _ string) (*FireFlyAnonymousSession, error) {
		return nil, fireFlyImageUpstreamError(http.StatusTooManyRequests, nil, []byte(`{"error":{"message":"rate limited"}}`))
	})
	require.Nil(t, session)
	require.Error(t, err)
	until := pool.ProxyCooldownUntil(trimmedProxyURL)
	require.True(t, until.After(startedAt))
	require.LessOrEqual(t, until.Sub(startedAt), fireFlyAnonymousDefaultProxyCooldownDuration+time.Second)

	options := FireFlyAnonymousWarmPoolOptions{
		PoolMode: FireFlySessionPoolModeGlobalProxy, Enabled: true,
		TargetReady: 1, LowWatermark: 1, PerProxyTarget: 1, RefillBatchSize: 1,
	}
	var calls atomic.Int64
	mintSession := func(_ context.Context, _ *FireFlyAnonymousDevice, _ int, proxyURL string) (*FireFlyAnonymousSession, error) {
		return newFireFlyAnonymousPoolTestSession(fmt.Sprintf("after-cooldown-%d", calls.Add(1)), proxyURL, time.Hour), nil
	}
	pool.MaybeRefillSessionsAsync(context.Background(), proxyURL, options, mintSession)
	require.Never(t, func() bool { return calls.Load() > 0 }, 75*time.Millisecond, 5*time.Millisecond)

	pool.MarkProxyCooldown(trimmedProxyURL, time.Time{})
	pool.MaybeRefillSessionsAsync(context.Background(), proxyURL, options, mintSession)
	require.Eventually(t, func() bool {
		return calls.Load() == 1 && pool.ReadySessionCountForProxyURL(trimmedProxyURL, time.Now()) == 1
	}, time.Second, 5*time.Millisecond)
}

func TestFireFlyAnonymousPoolAcquireSessionFlightDeduplicatesConcurrentMint(t *testing.T) {
	pool := NewFireFlyAnonymousPool()
	account := &Account{ID: 8, Credentials: map[string]any{"anonymous_credential_count": 8}}
	proxyURL := "http://flight.example:8080"
	const callers = 3
	const batchMints = 4
	started := make(chan struct{}, batchMints)
	release := make(chan struct{})
	var calls atomic.Int64
	mintSession := func(_ context.Context, _ *FireFlyAnonymousDevice, _ int, proxyURL string) (*FireFlyAnonymousSession, error) {
		n := calls.Add(1)
		started <- struct{}{}
		<-release
		return newFireFlyAnonymousPoolTestSession(fmt.Sprintf("flight-%d", n), proxyURL, time.Hour), nil
	}

	var wg sync.WaitGroup
	sessions := make(chan *FireFlyAnonymousSession, callers)
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			session, err := pool.AcquireSessionWithProxyURL(context.Background(), account, nil, proxyURL, mintSession)
			if err != nil {
				errs <- err
				return
			}
			sessions <- session
		}()
	}
	for i := 0; i < batchMints; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatalf("only %d of %d mint workers started", i, batchMints)
		}
	}
	require.Never(t, func() bool { return calls.Load() > batchMints }, 75*time.Millisecond, 5*time.Millisecond)
	close(release)
	wg.Wait()
	close(sessions)
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}
	require.Len(t, sessions, callers)
	seen := make(map[*FireFlyAnonymousSession]struct{}, callers)
	for session := range sessions {
		seen[session] = struct{}{}
	}
	require.Len(t, seen, callers)
	require.Equal(t, int64(batchMints), calls.Load())
	require.Zero(t, pool.Stats(time.Now()).SessionMintFlights)
}

func TestFireFlyAnonymousPoolAcquireSessionFlightLeaderCancellationDoesNotPropagate(t *testing.T) {
	for _, leaderErr := range []error{context.Canceled, context.DeadlineExceeded} {
		leaderErr := leaderErr
		t.Run(leaderErr.Error(), func(t *testing.T) {
			pool := NewFireFlyAnonymousPool()
			account := &Account{ID: 9, Credentials: map[string]any{"anonymous_credential_count": 1}}
			proxyURL := "http://canceled-flight.example:8080"
			leaderCtx := &fireFlyCanceledContext{done: make(chan struct{}), err: leaderErr}
			waiterCtx, cancelWaiter := context.WithTimeout(context.Background(), time.Second)
			defer cancelWaiter()
			observedWaiterCtx := &fireFlyObservedContext{Context: waiterCtx, observed: make(chan struct{})}
			firstStarted := make(chan struct{})
			secondStarted := make(chan struct{})
			var calls atomic.Int64
			minter := func(ctx context.Context, _ *FireFlyAnonymousDevice, _ int, proxyURL string) (*FireFlyAnonymousSession, error) {
				switch calls.Add(1) {
				case 1:
					close(firstStarted)
					<-ctx.Done()
					return nil, ctx.Err()
				case 2:
					close(secondStarted)
					return newFireFlyAnonymousPoolTestSession("replacement-flight", proxyURL, time.Hour), nil
				default:
					return nil, errors.New("unexpected extra session mint")
				}
			}

			type result struct {
				session *FireFlyAnonymousSession
				err     error
			}
			leaderResult := make(chan result, 1)
			waiterResult := make(chan result, 1)
			go func() {
				session, err := pool.AcquireSessionWithProxyURL(leaderCtx, account, nil, proxyURL, minter)
				leaderResult <- result{session: session, err: err}
			}()
			select {
			case <-firstStarted:
			case <-time.After(time.Second):
				t.Fatal("leader session mint did not start")
			}

			go func() {
				session, err := pool.AcquireSessionWithProxyURL(observedWaiterCtx, account, nil, proxyURL, minter)
				waiterResult <- result{session: session, err: err}
			}()
			select {
			case <-observedWaiterCtx.observed:
			case <-time.After(time.Second):
				t.Fatal("waiter did not join the leader flight")
			}
			close(leaderCtx.done)

			leader := <-leaderResult
			require.Nil(t, leader.session)
			require.ErrorIs(t, leader.err, leaderErr)
			select {
			case <-secondStarted:
			case <-time.After(time.Second):
				t.Fatal("waiter did not start a replacement flight")
			}
			waiter := <-waiterResult
			require.NoError(t, waiter.err)
			require.NotNil(t, waiter.session)
			require.Equal(t, int64(2), calls.Load())
			require.Zero(t, pool.Stats(time.Now()).SessionMintFlights)
		})
	}
}

func TestFireFlyAnonymousPoolModes(t *testing.T) {
	newMinter := func(calls *atomic.Int64) FireFlyAnonymousSessionMinter {
		return func(_ context.Context, _ *FireFlyAnonymousDevice, _ int, proxyURL string) (*FireFlyAnonymousSession, error) {
			n := calls.Add(1)
			return newFireFlyAnonymousPoolTestSession(fmt.Sprintf("mode-%d", n), proxyURL, time.Hour), nil
		}
	}

	t.Run("account mode reuses within one account and isolates another account", func(t *testing.T) {
		pool := NewFireFlyAnonymousPool()
		accountA := &Account{ID: 11, Credentials: map[string]any{"anonymous_credential_count": 1}}
		accountB := &Account{ID: 12, Credentials: map[string]any{"anonymous_credential_count": 1}}
		var calls atomic.Int64
		minter := newMinter(&calls)

		proxyURL := "http://account.example:8080"
		first, err := pool.AcquireSessionWithProxyURL(context.Background(), accountA, nil, proxyURL, minter)
		require.NoError(t, err)
		cacheFireFlyAnonymousPoolTestSession(t, pool, accountA.ID, first, FireFlySessionPoolModeAccount)
		reused, err := pool.AcquireSessionWithProxyURL(context.Background(), accountA, nil, proxyURL, minter)
		require.NoError(t, err)
		require.Same(t, first, reused)
		cacheFireFlyAnonymousPoolTestSession(t, pool, accountA.ID, reused, FireFlySessionPoolModeAccount)

		isolated, err := pool.AcquireSessionWithProxyURL(context.Background(), accountB, nil, proxyURL, minter)
		require.NoError(t, err)
		require.NotSame(t, first, isolated)
		require.Equal(t, int64(2), calls.Load())
	})

	t.Run("global proxy mode reuses a proxy bucket across accounts", func(t *testing.T) {
		pool := NewFireFlyAnonymousPool()
		accountA := &Account{ID: 21, Credentials: map[string]any{"anonymous_credential_count": 1}}
		accountB := &Account{ID: 22, Credentials: map[string]any{"anonymous_credential_count": 1}}
		proxyURL := "http://shared.example:8080"
		var calls atomic.Int64
		minter := newMinter(&calls)

		first, err := pool.AcquireSessionWithOptions(context.Background(), accountA, nil, proxyURL, FireFlySessionPoolModeGlobalProxy, minter)
		require.NoError(t, err)
		cacheFireFlyAnonymousPoolTestSession(t, pool, accountA.ID, first, FireFlySessionPoolModeGlobalProxy)
		reused, err := pool.AcquireSessionWithOptions(context.Background(), accountB, nil, proxyURL, FireFlySessionPoolModeGlobalProxy, minter)
		require.NoError(t, err)
		require.Same(t, first, reused)
		require.Equal(t, int64(1), calls.Load())
	})
}

func TestFireFlyAnonymousPoolKnownProxyURLsAreNormalizedAndBounded(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	pool := NewFireFlyAnonymousPool()
	pool.knownProxyURLs = map[string]time.Time{
		"":                                   now,
		"direct":                             now,
		" http://known.example:8080 ":        now,
		"http://expired.example:8080":        now.Add(-fireFlyAnonymousKnownProxyURLTTL),
		"http://almost-expired.example:8080": now.Add(-fireFlyAnonymousKnownProxyURLTTL + time.Nanosecond),
	}

	require.Equal(t, []string{"", "http://almost-expired.example:8080", "http://known.example:8080"}, pool.KnownProxyURLs(now))
	require.Empty(t, pool.KnownProxyURLs(now.Add(fireFlyAnonymousKnownProxyURLTTL)))

	pool.MarkProxyCooldown(" direct ", time.Now().Add(time.Minute))
	require.False(t, pool.ProxyCooldownUntil("").IsZero())
	require.Equal(t, pool.ProxyCooldownUntil(""), pool.ProxyCooldownUntil("direct"))
}

func TestFireFlyAnonymousPoolAccountSessionRebindPreservesIdentity(t *testing.T) {
	pool := NewFireFlyAnonymousPool()
	account := &Account{ID: 31, Credentials: map[string]any{"anonymous_credential_count": 1}}
	proxyA, _ := newFireFlyAnonymousPoolProxyServer(t, "proxy-a", nil, nil)
	proxyB, proxyBRequests := newFireFlyAnonymousPoolProxyServer(t, "proxy-b", nil, nil)
	executorValue, err := newFireFlyBrowserExecutor(proxyA.URL, nil, nil)
	require.NoError(t, err)
	executor := executorValue.(*fireFlyBrowserExecutor)
	t.Cleanup(executor.CloseIdleConnections)
	cookieURL, err := url.Parse("https://firefly.example.test/")
	require.NoError(t, err)
	executor.CookieJar().SetCookies(cookieURL, []*http.Cookie{{Name: "firefly_session", Value: "persisted", Path: "/", Secure: true}})
	token := &FireFlyToken{AccessToken: "ims-rebind", GuestID: "guest-rebind", CookieHeader: "firefly_session=persisted", ExpiresAt: time.Now().Add(time.Hour)}
	session, err := newFireFlyAnonymousSession(&FireFlyAnonymousDevice{
		FP: "fp-rebind", ARP: "arp-rebind", ForterID: "forter-rebind", UsesRemaining: 2,
		MintedAt: time.Now(), ProxyURL: proxyA.URL, browserExecutor: executor,
	}, token, proxyA.URL)
	require.NoError(t, err)
	originalDevice := session.Device
	originalJar := executor.CookieJar()
	cacheFireFlyAnonymousPoolTestSession(t, pool, account.ID, session, FireFlySessionPoolModeAccount)

	rebound, err := pool.AcquireSessionWithProxyURL(context.Background(), account, nil, proxyB.URL, func(context.Context, *FireFlyAnonymousDevice, int, string) (*FireFlyAnonymousSession, error) {
		return nil, errors.New("unexpected session mint")
	})

	require.NoError(t, err)
	require.Same(t, session, rebound)
	require.Same(t, originalDevice, rebound.Device)
	require.Same(t, token, rebound.Token)
	require.Same(t, executor, rebound.Device.browserExecutor)
	require.Same(t, originalJar, executor.CookieJar())
	require.Equal(t, "ims-rebind", rebound.AccessToken)
	require.Equal(t, "firefly_session=persisted", rebound.CookieHeader)
	require.Equal(t, proxyB.URL, rebound.ProxyURL)
	cookies := executor.CookieJar().Cookies(cookieURL)
	require.Len(t, cookies, 1)
	require.Equal(t, "persisted", cookies[0].Value)
	require.Equal(t, "proxy-b", doFireFlyAnonymousPoolExecutorRequest(t, executor, "http://origin.example.test/rebound"))
	require.Equal(t, "http://origin.example.test/rebound", <-proxyBRequests)
}

func TestFireFlyAnonymousPoolRebindFailureDoesNotHalfBind(t *testing.T) {
	pool := NewFireFlyAnonymousPool()
	account := &Account{ID: 32, Credentials: map[string]any{"anonymous_credential_count": 1}}
	proxyA, _ := newFireFlyAnonymousPoolProxyServer(t, "proxy-a", nil, nil)
	executorValue, err := newFireFlyBrowserExecutor(proxyA.URL, nil, nil)
	require.NoError(t, err)
	executor := executorValue.(*fireFlyBrowserExecutor)
	token := &FireFlyToken{AccessToken: "ims-stable", GuestID: "guest-stable", CookieHeader: "stable=cookie", ExpiresAt: time.Now().Add(time.Hour)}
	session, err := newFireFlyAnonymousSession(&FireFlyAnonymousDevice{
		FP: "fp-stable", ARP: "arp-stable", ForterID: "forter-stable", UsesRemaining: 2,
		MintedAt: time.Now(), ProxyURL: proxyA.URL, browserExecutor: executor,
	}, token, proxyA.URL)
	require.NoError(t, err)
	cacheFireFlyAnonymousPoolTestSession(t, pool, account.ID, session, FireFlySessionPoolModeAccount)

	rebound, err := pool.AcquireSessionWithProxyURL(context.Background(), account, nil, "not-a-valid-proxy-url", func(context.Context, *FireFlyAnonymousDevice, int, string) (*FireFlyAnonymousSession, error) {
		return nil, errors.New("unexpected session mint")
	})

	require.Nil(t, rebound)
	require.ErrorContains(t, err, "rebind firefly browser session proxy")
	require.Same(t, token, session.Token)
	require.Equal(t, "ims-stable", session.AccessToken)
	require.Equal(t, "stable=cookie", session.CookieHeader)
	require.Equal(t, proxyA.URL, session.ProxyURL)
	require.Equal(t, proxyA.URL, session.Device.ProxyURL)
	executor.mu.RLock()
	require.True(t, executor.closed)
	require.Nil(t, executor.session)
	executor.mu.RUnlock()
}

func TestFireFlyBrowserExecutorRebindWaitsForActiveRequest(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	proxyA, _ := newFireFlyAnonymousPoolProxyServer(t, "proxy-a", started, release)
	proxyB, proxyBRequests := newFireFlyAnonymousPoolProxyServer(t, "proxy-b", nil, nil)
	executorValue, err := newFireFlyBrowserExecutor(proxyA.URL, nil, nil)
	require.NoError(t, err)
	executor := executorValue.(*fireFlyBrowserExecutor)
	t.Cleanup(executor.CloseIdleConnections)

	requestDone := make(chan error, 1)
	go func() {
		req, reqErr := http.NewRequest(http.MethodGet, "http://origin.example.test/active", nil)
		if reqErr != nil {
			requestDone <- reqErr
			return
		}
		resp, doErr := executor.Do(req)
		if doErr == nil {
			_, doErr = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
		requestDone <- doErr
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("active request did not start")
	}

	rebindDone := make(chan error, 1)
	go func() { rebindDone <- executor.RebindProxy(proxyB.URL) }()
	select {
	case err := <-rebindDone:
		t.Fatalf("rebind returned before active request completed: %v", err)
	case <-time.After(75 * time.Millisecond):
	}
	releaseOnce.Do(func() { close(release) })
	require.NoError(t, <-requestDone)
	require.NoError(t, <-rebindDone)
	require.Equal(t, "proxy-b", doFireFlyAnonymousPoolExecutorRequest(t, executor, "http://origin.example.test/after"))
	require.Equal(t, "http://origin.example.test/after", <-proxyBRequests)
}

func TestFireFlyBrowserExecutorCloseIsConcurrentAndIdempotent(t *testing.T) {
	executorValue, err := newFireFlyBrowserExecutor("", nil, nil)
	require.NoError(t, err)
	executor := executorValue.(*fireFlyBrowserExecutor)

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			executor.CloseIdleConnections()
		}()
	}
	wg.Wait()

	executor.mu.RLock()
	require.True(t, executor.closed)
	require.Nil(t, executor.session)
	executor.mu.RUnlock()
	require.ErrorContains(t, executor.RebindProxy("http://proxy.example:8080"), "closed")
	req, err := http.NewRequest(http.MethodGet, "http://origin.example.test/closed", nil)
	require.NoError(t, err)
	_, err = executor.Do(req)
	require.ErrorContains(t, err, "closed")
}

func TestFireFlyAnonymousPoolAccountMintFlightsByProxy(t *testing.T) {
	t.Run("same proxy serializes across accounts", func(t *testing.T) {
		pool := NewFireFlyAnonymousPool()
		accounts := []*Account{
			{ID: 41, Credentials: map[string]any{"anonymous_credential_count": 2}},
			{ID: 42, Credentials: map[string]any{"anonymous_credential_count": 2}},
		}
		proxyURL := "http://shared-flight.example:8080"
		started := make(chan struct{}, 2)
		release := make(chan struct{}, 2)
		var calls atomic.Int64
		minter := func(_ context.Context, _ *FireFlyAnonymousDevice, _ int, proxyURL string) (*FireFlyAnonymousSession, error) {
			n := calls.Add(1)
			started <- struct{}{}
			<-release
			return newFireFlyAnonymousPoolTestSession(fmt.Sprintf("serial-%d", n), proxyURL, time.Hour), nil
		}
		var wg sync.WaitGroup
		errs := make(chan error, len(accounts))
		for _, account := range accounts {
			wg.Add(1)
			go func(account *Account) {
				defer wg.Done()
				_, err := pool.AcquireSessionWithProxyURL(context.Background(), account, nil, proxyURL, minter)
				errs <- err
			}(account)
		}
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("first mint flight did not start")
		}
		require.Never(t, func() bool { return calls.Load() > 1 }, 75*time.Millisecond, 5*time.Millisecond)
		release <- struct{}{}
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("second mint flight did not start after first completed")
		}
		release <- struct{}{}
		wg.Wait()
		close(errs)
		for err := range errs {
			require.NoError(t, err)
		}
		require.Equal(t, int64(2), calls.Load())
	})

	t.Run("different proxies mint concurrently", func(t *testing.T) {
		pool := NewFireFlyAnonymousPool()
		items := []struct {
			account  *Account
			proxyURL string
		}{
			{&Account{ID: 43, Credentials: map[string]any{"anonymous_credential_count": 2}}, "http://flight-a.example:8080"},
			{&Account{ID: 44, Credentials: map[string]any{"anonymous_credential_count": 2}}, "http://flight-b.example:8080"},
		}
		started := make(chan string, len(items))
		release := make(chan struct{})
		minter := func(_ context.Context, _ *FireFlyAnonymousDevice, _ int, proxyURL string) (*FireFlyAnonymousSession, error) {
			started <- proxyURL
			<-release
			return newFireFlyAnonymousPoolTestSession(proxyURL, proxyURL, time.Hour), nil
		}
		var wg sync.WaitGroup
		errs := make(chan error, len(items))
		for _, item := range items {
			wg.Add(1)
			go func(item struct {
				account  *Account
				proxyURL string
			}) {
				defer wg.Done()
				_, err := pool.AcquireSessionWithProxyURL(context.Background(), item.account, nil, item.proxyURL, minter)
				errs <- err
			}(item)
		}
		seen := make(map[string]struct{}, len(items))
		for len(seen) < len(items) {
			select {
			case proxyURL := <-started:
				seen[proxyURL] = struct{}{}
			case <-time.After(time.Second):
				t.Fatalf("different proxy flights did not overlap: %v", seen)
			}
		}
		close(release)
		wg.Wait()
		close(errs)
		for err := range errs {
			require.NoError(t, err)
		}
	})
}

func TestFireFlyAnonymousPoolReleaseOutcomes(t *testing.T) {
	tests := []struct {
		name          string
		releaseErr    error
		wantReuse     bool
		wantRemaining int
	}{
		{name: "success consumes", wantReuse: true, wantRemaining: 1},
		{name: "invalid usage discards", releaseErr: &FireFlyImageUpstreamError{Category: FireFlyErrorInvalidUsage}, wantRemaining: 2},
		{name: "unauthorized discards", releaseErr: fireFlyImageUpstreamError(http.StatusUnauthorized, nil, []byte(`{"error":{"message":"unauthorized"}}`)), wantRemaining: 2},
		{name: "ordinary error reuses", releaseErr: errors.New("temporary upstream failure"), wantReuse: true, wantRemaining: 2},
		{name: "submit 429 retries", releaseErr: fireFlyAnonymousReleaseError(fireFlyImageUpstreamError(http.StatusTooManyRequests, nil, []byte(`{"error":{"message":"rate limited"}}`)), false), wantReuse: true, wantRemaining: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool := NewFireFlyAnonymousPool()
			account := &Account{ID: 51, Credentials: map[string]any{"anonymous_credential_count": 2}}
			var calls atomic.Int64
			minter := func(_ context.Context, _ *FireFlyAnonymousDevice, _ int, proxyURL string) (*FireFlyAnonymousSession, error) {
				return newFireFlyAnonymousPoolTestSession(fmt.Sprintf("release-%d", calls.Add(1)), proxyURL, time.Hour), nil
			}
			first, err := pool.AcquireSessionWithProxyURL(context.Background(), account, nil, "", minter)
			require.NoError(t, err)
			pool.ReleaseSession(account.ID, first, tt.releaseErr)
			require.Equal(t, tt.wantRemaining, first.Device.UsesRemaining)

			second, err := pool.AcquireSessionWithProxyURL(context.Background(), account, nil, "direct", minter)
			require.NoError(t, err)
			if tt.wantReuse {
				require.Same(t, first, second)
				require.Equal(t, int64(1), calls.Load())
			} else {
				require.NotSame(t, first, second)
				require.Equal(t, int64(2), calls.Load())
			}
		})
	}
}

func TestFireFlyAnonymousPoolPruneClosesExpiredExecutorOnce(t *testing.T) {
	pool := NewFireFlyAnonymousPool()
	now := time.Now()
	executor := &fireFlyCloseCountingExecutor{}
	device := &FireFlyAnonymousDevice{
		FP: "expired-fp", ARP: "expired-arp", ForterID: "expired-forter", UsesRemaining: 1,
		MintedAt: now.Add(-time.Minute), ExpiresAt: now.Add(-time.Second), browserExecutor: executor,
	}
	session := &FireFlyAnonymousSession{Device: device, AccessToken: "expired-token", MintedAt: device.MintedAt, ExpiresAt: now.Add(time.Hour)}
	key := fireFlyAnonymousAccountPoolKey(61)
	pool.accounts[key] = []*FireFlyAnonymousDevice{device}
	pool.sessions[key] = []*FireFlyAnonymousSession{session}

	stats := pool.Stats(now)
	require.Zero(t, stats.ReadyDevices)
	require.Zero(t, stats.ReadySessions)
	require.Equal(t, int64(1), executor.closeCalls.Load())
	pool.Stats(now)
	device.closeBrowserExecutor()
	require.Equal(t, int64(1), executor.closeCalls.Load())
}

func withTestFireFlyBFPDeviceMinter(t *testing.T) {
	t.Helper()
	var seq atomic.Int64
	t.Cleanup(setFireFlyBFPDeviceMinterForTest(func(ctx context.Context, usesRemaining int, proxyURL string, _ *FireFlySettings) (*FireFlyAnonymousDevice, error) {
		_ = ctx
		if usesRemaining <= 0 {
			usesRemaining = fireFlyAnonymousDefaultUses
		}
		n := seq.Add(1)
		now := time.Now()
		fp := fmt.Sprintf("fp-test-%d", n)
		forterToken := fmt.Sprintf("forter-token-%d", n)
		return &FireFlyAnonymousDevice{
			FP:            fp,
			ARP:           buildFireFlyARPWithSID(forterToken, "", fmt.Sprintf("00000000-0000-4000-8000-%012x", n)),
			ForterID:      fp,
			UsesRemaining: usesRemaining,
			MintedAt:      now,
			ProxyURL:      strings.TrimSpace(proxyURL),
		}, nil
	}))
}
