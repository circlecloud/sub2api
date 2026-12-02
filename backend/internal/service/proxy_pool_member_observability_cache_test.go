package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type proxyPoolMemberObservabilityCacheStub struct {
	mu sync.Mutex

	connectivity  map[int64]ProxyPoolMemberConnectivityState
	upstream      map[int64]ProxyPoolMemberUpstreamState
	getErr        error
	setErr        error
	deleteErr     error
	setStarted    chan struct{}
	setBlock      <-chan struct{}
	deleteStarted chan struct{}
	deleteBlock   <-chan struct{}

	connectivityWrites []proxyPoolMemberConnectivityWrite
	upstreamWrites     []proxyPoolMemberUpstreamWrite
	deletes            []proxyPoolMemberObservabilityDelete
}

type proxyPoolMemberConnectivityWrite struct {
	poolID   int64
	memberID int64
	state    ProxyPoolMemberConnectivityState
	ttl      time.Duration
}

type proxyPoolMemberUpstreamWrite struct {
	poolID   int64
	memberID int64
	state    ProxyPoolMemberUpstreamState
	ttl      time.Duration
}

type proxyPoolMemberObservabilityDelete struct {
	poolID    int64
	memberIDs []int64
}

func (c *proxyPoolMemberObservabilityCacheStub) GetMemberConnectivityStates(_ context.Context, _ int64, memberIDs []int64) (map[int64]ProxyPoolMemberConnectivityState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[int64]ProxyPoolMemberConnectivityState)
	for _, memberID := range memberIDs {
		if state, ok := c.connectivity[memberID]; ok {
			out[memberID] = state
		}
	}
	return out, c.getErr
}

func (c *proxyPoolMemberObservabilityCacheStub) GetMemberUpstreamStates(_ context.Context, _ int64, memberIDs []int64) (map[int64]ProxyPoolMemberUpstreamState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[int64]ProxyPoolMemberUpstreamState)
	for _, memberID := range memberIDs {
		if state, ok := c.upstream[memberID]; ok {
			out[memberID] = state
		}
	}
	return out, c.getErr
}

func (c *proxyPoolMemberObservabilityCacheStub) SetMemberConnectivityState(ctx context.Context, poolID, memberID int64, state ProxyPoolMemberConnectivityState, ttl time.Duration) error {
	c.signalSetStarted()
	if err := c.waitForSet(ctx); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.connectivityWrites = append(c.connectivityWrites, proxyPoolMemberConnectivityWrite{poolID: poolID, memberID: memberID, state: state, ttl: ttl})
	if c.connectivity == nil {
		c.connectivity = make(map[int64]ProxyPoolMemberConnectivityState)
	}
	c.connectivity[memberID] = state
	return c.setErr
}

func (c *proxyPoolMemberObservabilityCacheStub) SetMemberUpstreamState(ctx context.Context, poolID, memberID int64, state ProxyPoolMemberUpstreamState, ttl time.Duration) error {
	c.signalSetStarted()
	if err := c.waitForSet(ctx); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.upstreamWrites = append(c.upstreamWrites, proxyPoolMemberUpstreamWrite{poolID: poolID, memberID: memberID, state: state, ttl: ttl})
	if c.upstream == nil {
		c.upstream = make(map[int64]ProxyPoolMemberUpstreamState)
	}
	c.upstream[memberID] = state
	return c.setErr
}

func (c *proxyPoolMemberObservabilityCacheStub) signalSetStarted() {
	if c == nil || c.setStarted == nil {
		return
	}
	select {
	case c.setStarted <- struct{}{}:
	default:
	}
}

func (c *proxyPoolMemberObservabilityCacheStub) waitForSet(ctx context.Context) error {
	if c == nil || c.setBlock == nil {
		return nil
	}
	select {
	case <-c.setBlock:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *proxyPoolMemberObservabilityCacheStub) DeleteMemberStates(ctx context.Context, poolID, memberID int64) error {
	return c.DeletePoolMemberStates(ctx, poolID, []int64{memberID})
}

func (c *proxyPoolMemberObservabilityCacheStub) DeletePoolMemberStates(ctx context.Context, poolID int64, memberIDs []int64) error {
	if c.deleteStarted != nil {
		select {
		case c.deleteStarted <- struct{}{}:
		default:
		}
	}
	if c.deleteBlock != nil {
		select {
		case <-c.deleteBlock:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := append([]int64(nil), memberIDs...)
	c.deletes = append(c.deletes, proxyPoolMemberObservabilityDelete{poolID: poolID, memberIDs: ids})
	for _, memberID := range ids {
		delete(c.connectivity, memberID)
		delete(c.upstream, memberID)
	}
	return c.deleteErr
}

func (c *proxyPoolMemberObservabilityCacheStub) ConnectivityWrites() []proxyPoolMemberConnectivityWrite {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]proxyPoolMemberConnectivityWrite(nil), c.connectivityWrites...)
}

func (c *proxyPoolMemberObservabilityCacheStub) UpstreamWrites() []proxyPoolMemberUpstreamWrite {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]proxyPoolMemberUpstreamWrite(nil), c.upstreamWrites...)
}

func (c *proxyPoolMemberObservabilityCacheStub) Deletes() []proxyPoolMemberObservabilityDelete {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]proxyPoolMemberObservabilityDelete, len(c.deletes))
	for i, item := range c.deletes {
		out[i] = proxyPoolMemberObservabilityDelete{poolID: item.poolID, memberIDs: append([]int64(nil), item.memberIDs...)}
	}
	return out
}

func TestProxyPoolMemberObservabilityWriterIsBoundedAndNonBlocking(t *testing.T) {
	block := make(chan struct{})
	started := make(chan struct{}, 4)
	cache := &proxyPoolMemberObservabilityCacheStub{setStarted: started, setBlock: block}
	writer := newProxyPoolMemberObservabilityWriterWithQueueSize(cache, 1)
	t.Cleanup(writer.stop)

	writer.enqueueConnectivity(7, 101, ProxyPoolMemberConnectivityState{Status: ProxyPoolMemberConnectivityReachable}, time.Minute)
	require.Eventually(t, func() bool { return len(started) == 1 }, time.Second, time.Millisecond)

	began := time.Now()
	writer.enqueueConnectivity(7, 102, ProxyPoolMemberConnectivityState{Status: ProxyPoolMemberConnectivityReachable}, time.Minute)
	writer.enqueueUpstream(7, 103, ProxyPoolMemberUpstreamState{Status: ProxyPoolMemberUpstreamRateLimited}, time.Minute)
	require.Less(t, time.Since(began), 50*time.Millisecond)
	require.Equal(t, uint64(1), writer.dropped.Load())

	close(block)
	require.Eventually(t, func() bool { return len(cache.ConnectivityWrites()) == 2 }, time.Second, time.Millisecond)
	require.Empty(t, cache.UpstreamWrites())
}

func TestProxyPoolMemberObservabilityWriterBoundsEachCacheOperation(t *testing.T) {
	block := make(chan struct{})
	started := make(chan struct{}, 2)
	cache := &proxyPoolMemberObservabilityCacheStub{setStarted: started, setBlock: block}
	writer := newProxyPoolMemberObservabilityWriterWithQueueSize(cache, 2)
	t.Cleanup(writer.stop)

	writer.enqueueConnectivity(7, 101, ProxyPoolMemberConnectivityState{Status: ProxyPoolMemberConnectivityReachable}, time.Minute)
	writer.enqueueUpstream(7, 102, ProxyPoolMemberUpstreamState{Status: ProxyPoolMemberUpstreamRateLimited}, time.Minute)

	require.Eventually(t, func() bool { return len(started) == 2 }, 3*ProxyPoolMemberObservabilityOperationTimeout, time.Millisecond)
	require.Empty(t, cache.ConnectivityWrites())
	require.Empty(t, cache.UpstreamWrites())
}

func TestProxyPoolMemberObservabilityWriterStopReturnsImmediatelyWithoutDraining(t *testing.T) {
	block := make(chan struct{})
	started := make(chan struct{}, 1)
	cache := &proxyPoolMemberObservabilityCacheStub{setStarted: started, setBlock: block}
	writer := newProxyPoolMemberObservabilityWriterWithQueueSize(cache, 1)

	writer.enqueueConnectivity(7, 101, ProxyPoolMemberConnectivityState{Status: ProxyPoolMemberConnectivityReachable}, time.Minute)
	require.Eventually(t, func() bool { return len(started) == 1 }, time.Second, time.Millisecond)
	writer.enqueueConnectivity(7, 102, ProxyPoolMemberConnectivityState{Status: ProxyPoolMemberConnectivityReachable}, time.Minute)

	began := time.Now()
	writer.stop()
	writer.stop()
	require.Less(t, time.Since(began), 20*time.Millisecond)

	close(block)
	require.Eventually(t, func() bool { return len(cache.ConnectivityWrites()) == 1 }, time.Second, time.Millisecond)
}

func TestDeleteProxyPoolMemberObservabilityStatesTimesOutBestEffort(t *testing.T) {
	started := make(chan struct{}, 1)
	cache := &proxyPoolMemberObservabilityCacheStub{deleteStarted: started, deleteBlock: make(chan struct{})}

	began := time.Now()
	deleteProxyPoolMemberObservabilityStates(context.Background(), cache, 7, []int64{101})
	require.GreaterOrEqual(t, time.Since(began), ProxyPoolMemberObservabilityOperationTimeout)
	require.Less(t, time.Since(began), 3*ProxyPoolMemberObservabilityOperationTimeout)
	require.Len(t, started, 1)
	require.Empty(t, cache.Deletes())
}

func TestProxyPoolMemberObservabilityTTLDynamicBoundaries(t *testing.T) {
	t.Parallel()

	require.Equal(t, DefaultProxyPoolMemberConnectivityTTL, proxyPoolMemberConnectivityTTL(nil))
	require.Equal(t, DefaultProxyPoolMemberConnectivityTTL, proxyPoolMemberConnectivityTTL(&Proxy{PoolCandidateEntryTTLSeconds: 300}))
	require.Equal(t, 15*time.Minute+3*time.Second, proxyPoolMemberConnectivityTTL(&Proxy{PoolCandidateEntryTTLSeconds: 301}))

	now := time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC)
	require.Equal(t, DefaultProxyPoolMemberUpstreamTTL, proxyPoolMemberUpstreamTTL(now, nil))
	exactBoundary := now.Add(DefaultProxyPoolMemberUpstreamTTL - ProxyPoolMemberUpstreamTTLBuffer)
	require.Equal(t, DefaultProxyPoolMemberUpstreamTTL, proxyPoolMemberUpstreamTTL(now, &exactBoundary))
	pastBoundary := exactBoundary.Add(time.Second)
	require.Equal(t, DefaultProxyPoolMemberUpstreamTTL+time.Second, proxyPoolMemberUpstreamTTL(now, &pastBoundary))
}
