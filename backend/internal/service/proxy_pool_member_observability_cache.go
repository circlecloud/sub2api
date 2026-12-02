package service

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

const (
	ProxyPoolMemberConnectivityReachable   = "reachable"
	ProxyPoolMemberConnectivityUnreachable = "unreachable"
	ProxyPoolMemberUpstreamOK              = "ok"
	ProxyPoolMemberUpstreamRateLimited     = "rate_limited"
	ProxyPoolMemberUpstreamError           = "error"

	DefaultProxyPoolMemberConnectivityTTL             = 15 * time.Minute
	DefaultProxyPoolMemberUpstreamTTL                 = 15 * time.Minute
	ProxyPoolMemberUpstreamTTLBuffer                  = 5 * time.Minute
	ProxyPoolMemberObservabilityOperationTimeout      = 100 * time.Millisecond
	defaultProxyPoolMemberObservabilityWriteQueueSize = 256
)

type ProxyPoolMemberConnectivityState struct {
	Status    string    `json:"status"`
	LatencyMs int       `json:"latency_ms,omitempty"`
	Error     string    `json:"error,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

type ProxyPoolMemberUpstreamState struct {
	Status            string     `json:"status"`
	StatusCode        int        `json:"status_code,omitempty"`
	Error             string     `json:"error,omitempty"`
	ObservedAt        time.Time  `json:"observed_at"`
	DisabledUntil     *time.Time `json:"disabled_until,omitempty"`
	RetryAfterSeconds int        `json:"retry_after_seconds,omitempty"`
}

func proxyPoolMemberObservabilityContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, ProxyPoolMemberObservabilityOperationTimeout)
}

func proxyPoolMemberObservabilityDetachedContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	} else {
		ctx = context.WithoutCancel(ctx)
	}
	return context.WithTimeout(ctx, ProxyPoolMemberObservabilityOperationTimeout)
}

type ProxyPoolMemberObservabilityCache interface {
	GetMemberConnectivityStates(ctx context.Context, poolID int64, memberIDs []int64) (map[int64]ProxyPoolMemberConnectivityState, error)
	GetMemberUpstreamStates(ctx context.Context, poolID int64, memberIDs []int64) (map[int64]ProxyPoolMemberUpstreamState, error)
	SetMemberConnectivityState(ctx context.Context, poolID, memberID int64, state ProxyPoolMemberConnectivityState, ttl time.Duration) error
	SetMemberUpstreamState(ctx context.Context, poolID, memberID int64, state ProxyPoolMemberUpstreamState, ttl time.Duration) error
	DeleteMemberStates(ctx context.Context, poolID, memberID int64) error
	DeletePoolMemberStates(ctx context.Context, poolID int64, memberIDs []int64) error
}

type proxyPoolMemberObservabilityWriteKind uint8

const (
	proxyPoolMemberObservabilityWriteConnectivity proxyPoolMemberObservabilityWriteKind = iota + 1
	proxyPoolMemberObservabilityWriteUpstream
)

type proxyPoolMemberObservabilityWrite struct {
	kind         proxyPoolMemberObservabilityWriteKind
	poolID       int64
	memberID     int64
	connectivity ProxyPoolMemberConnectivityState
	upstream     ProxyPoolMemberUpstreamState
	ttl          time.Duration
}

type proxyPoolMemberObservabilityWriter struct {
	cache    ProxyPoolMemberObservabilityCache
	queue    chan proxyPoolMemberObservabilityWrite
	stopCh   chan struct{}
	stopOnce sync.Once
	stopped  atomic.Bool
	dropped  atomic.Uint64
}

func newProxyPoolMemberObservabilityWriter(cache ProxyPoolMemberObservabilityCache) *proxyPoolMemberObservabilityWriter {
	return newProxyPoolMemberObservabilityWriterWithQueueSize(cache, defaultProxyPoolMemberObservabilityWriteQueueSize)
}

func newProxyPoolMemberObservabilityWriterWithQueueSize(cache ProxyPoolMemberObservabilityCache, queueSize int) *proxyPoolMemberObservabilityWriter {
	if cache == nil {
		return nil
	}
	if queueSize <= 0 {
		queueSize = 1
	}
	writer := &proxyPoolMemberObservabilityWriter{
		cache:  cache,
		queue:  make(chan proxyPoolMemberObservabilityWrite, queueSize),
		stopCh: make(chan struct{}),
	}
	go writer.run()
	return writer
}

func (w *proxyPoolMemberObservabilityWriter) enqueueConnectivity(poolID, memberID int64, state ProxyPoolMemberConnectivityState, ttl time.Duration) {
	w.enqueue(proxyPoolMemberObservabilityWrite{kind: proxyPoolMemberObservabilityWriteConnectivity, poolID: poolID, memberID: memberID, connectivity: state, ttl: ttl})
}

func (w *proxyPoolMemberObservabilityWriter) enqueueUpstream(poolID, memberID int64, state ProxyPoolMemberUpstreamState, ttl time.Duration) {
	if state.DisabledUntil != nil {
		disabledUntil := *state.DisabledUntil
		state.DisabledUntil = &disabledUntil
	}
	w.enqueue(proxyPoolMemberObservabilityWrite{kind: proxyPoolMemberObservabilityWriteUpstream, poolID: poolID, memberID: memberID, upstream: state, ttl: ttl})
}

func (w *proxyPoolMemberObservabilityWriter) enqueue(write proxyPoolMemberObservabilityWrite) {
	if w == nil || w.cache == nil || w.stopped.Load() || write.poolID <= 0 || write.memberID <= 0 {
		return
	}
	select {
	case w.queue <- write:
	default:
		w.dropped.Add(1)
	}
}

func (w *proxyPoolMemberObservabilityWriter) run() {
	for {
		select {
		case <-w.stopCh:
			return
		default:
		}
		select {
		case <-w.stopCh:
			return
		case write := <-w.queue:
			w.write(write)
		}
	}
}

func (w *proxyPoolMemberObservabilityWriter) write(write proxyPoolMemberObservabilityWrite) {
	ctx, cancel := context.WithTimeout(context.Background(), ProxyPoolMemberObservabilityOperationTimeout)
	defer cancel()
	var err error
	switch write.kind {
	case proxyPoolMemberObservabilityWriteConnectivity:
		err = w.cache.SetMemberConnectivityState(ctx, write.poolID, write.memberID, write.connectivity, write.ttl)
	case proxyPoolMemberObservabilityWriteUpstream:
		err = w.cache.SetMemberUpstreamState(ctx, write.poolID, write.memberID, write.upstream, write.ttl)
	}
	if err != nil {
		slog.Warn("proxy pool member observability cache write failed", "pool_id", write.poolID, "member_id", write.memberID, "error", err)
	}
}

func (w *proxyPoolMemberObservabilityWriter) stop() {
	if w == nil {
		return
	}
	w.stopOnce.Do(func() {
		w.stopped.Store(true)
		close(w.stopCh)
	})
}

func deleteProxyPoolMemberObservabilityStates(ctx context.Context, cache ProxyPoolMemberObservabilityCache, poolID int64, memberIDs []int64) {
	if cache == nil || poolID <= 0 || len(memberIDs) == 0 {
		return
	}
	deleteCtx, cancel := proxyPoolMemberObservabilityDetachedContext(ctx)
	defer cancel()
	if err := cache.DeletePoolMemberStates(deleteCtx, poolID, memberIDs); err != nil {
		slog.Warn("proxy pool member observability cache delete failed", "pool_id", poolID, "error", err)
	}
}

func proxyPoolMemberConnectivityTTL(proxy *Proxy) time.Duration {
	if proxy == nil || proxy.PoolCandidateEntryTTLSeconds <= 0 {
		return DefaultProxyPoolMemberConnectivityTTL
	}
	ttl := 3 * time.Duration(proxy.PoolCandidateEntryTTLSeconds) * time.Second
	if ttl < DefaultProxyPoolMemberConnectivityTTL {
		return DefaultProxyPoolMemberConnectivityTTL
	}
	return ttl
}

func proxyPoolMemberUpstreamTTL(now time.Time, disabledUntil *time.Time) time.Duration {
	ttl := DefaultProxyPoolMemberUpstreamTTL
	if disabledUntil != nil && disabledUntil.After(now) {
		if candidate := disabledUntil.Sub(now) + ProxyPoolMemberUpstreamTTLBuffer; candidate > ttl {
			ttl = candidate
		}
	}
	return ttl
}
