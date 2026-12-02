package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

const (
	// KeyGenerationLeaseTTL is shared with the single-key Redis lease scripts.
	KeyGenerationLeaseTTL             = 60 * time.Second
	keyGenerationLeaseRefreshInterval = 20 * time.Second
	keyGenerationOperationTimeout     = 2 * time.Second
)

var (
	ErrKeyConcurrencyLimit     = errors.New("api key generation concurrency limit exceeded")
	ErrKeyRPMLimit             = errors.New("api key generation rpm limit exceeded")
	ErrKeyAdmissionUnavailable = errors.New("api key generation admission unavailable")
)

// KeyAdmissionError preserves key-specific attribution across gateway retries.
// RetryAfter is the remaining duration in the Redis fixed-minute RPM window.
type KeyAdmissionError struct {
	Err        error
	Cause      error
	Remaining  int
	RetryAfter time.Duration
}

func (e *KeyAdmissionError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%v: %v", e.Err, e.Cause)
	}
	return e.Err.Error()
}

func (e *KeyAdmissionError) Unwrap() error { return e.Err }

// KeyRPMResult is returned by the atomic fixed-minute admission. Remaining is -1
// when RPM is unlimited. Rejections do not increment the Redis counter.
type KeyRPMResult struct {
	Allowed    bool
	Remaining  int
	RetryAfter time.Duration
}

// KeyGenerationRPMState belongs to one logical generation, not one attempt.
// A handler keeps it across fallback/replay and creates a new state on each new
// client generation event. Slot release deliberately leaves this state intact.
// The zero value is ready for use. Do not copy a state after first use.
type KeyGenerationRPMState struct {
	mu       sync.Mutex
	apiKeyID int64
	done     chan struct{}
	result   KeyRPMResult
	err      error
}

func NewKeyGenerationRPMState() *KeyGenerationRPMState { return &KeyGenerationRPMState{} }

func (s *KeyGenerationRPMState) admit(ctx context.Context, cache KeyGenerationAdmissionCache, apiKeyID int64, limit int) (KeyRPMResult, error) {
	s.mu.Lock()
	if s.done != nil {
		if s.apiKeyID != apiKeyID {
			s.mu.Unlock()
			return KeyRPMResult{}, errors.New("key rpm state belongs to another api key")
		}
		done := s.done
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return KeyRPMResult{}, ctx.Err()
		case <-done:
			return s.result, s.err
		}
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return KeyRPMResult{}, err
	}
	s.apiKeyID = apiKeyID
	s.done = make(chan struct{})
	s.mu.Unlock()

	// Cache both success and failure: a timed-out command may already have
	// consumed this generation's RPM and must never be sent a second time.
	result, err := cache.AdmitKeyGenerationRPM(ctx, apiKeyID, limit)
	s.mu.Lock()
	s.result, s.err = result, err
	close(s.done)
	s.mu.Unlock()
	return result, err
}

// KeyGenerationLease owns exactly one attempt's generation slot. Its Context
// MUST be used for real scheduling/upstream work. Release cancels that context;
// a retry must derive a fresh lease from the stable request/turn parent instead.
type KeyGenerationLease struct {
	RPMResult KeyRPMResult

	ctx         context.Context
	cancel      context.CancelCauseFunc
	cache       KeyGenerationAdmissionCache
	apiKeyID    int64
	slotID      string
	strict      bool
	confirmedAt time.Time
	refreshDone chan struct{}
	releaseOnce sync.Once
}

func (l *KeyGenerationLease) Context() context.Context {
	if l == nil || l.ctx == nil {
		return context.Background()
	}
	return l.ctx
}

// Release joins the heartbeat before removing the member, so an in-flight
// refresh cannot recreate capacity after cleanup. Context cancellation and
// explicit release share this single cleanup, including heartbeat failures.
func (l *KeyGenerationLease) Release() {
	if l == nil {
		return
	}
	l.releaseOnce.Do(func() {
		l.cancel(nil)
		<-l.refreshDone
		if l.cache != nil {
			releaseKeyGenerationSlot(l.cache, l.apiKeyID, l.slotID)
		}
	})
}

func releaseKeyGenerationSlot(cache KeyGenerationAdmissionCache, apiKeyID int64, slotID string) {
	// Acquisition may have succeeded even when its response timed out. This
	// context must remain usable after the acquisition/request context expires.
	ctx, cancel := context.WithTimeout(context.Background(), keyGenerationOperationTimeout)
	defer cancel()
	if err := cache.ReleaseKeyGenerationSlot(ctx, apiKeyID, slotID); err != nil {
		logger.L().Warn("key_generation_slot_release_failed", zap.Int64("api_key_id", apiKeyID), zap.Error(err))
	}
}

func newKeyGenerationLease(ctx context.Context, cache KeyGenerationAdmissionCache, apiKeyID int64, slotID string, strict bool, confirmedAt time.Time) *KeyGenerationLease {
	leaseCtx, cancel := context.WithCancelCause(ctx)
	lease := &KeyGenerationLease{
		RPMResult: KeyRPMResult{Allowed: true, Remaining: -1},
		ctx:       leaseCtx, cancel: cancel, cache: cache, apiKeyID: apiKeyID,
		slotID: slotID, strict: strict, confirmedAt: confirmedAt,
		refreshDone: make(chan struct{}),
	}
	if cache != nil {
		go lease.refreshLoop()
	} else {
		close(lease.refreshDone)
	}
	context.AfterFunc(leaseCtx, lease.Release)
	return lease
}

func (l *KeyGenerationLease) refreshLoop() {
	ticker := time.NewTicker(keyGenerationLeaseRefreshInterval)
	defer ticker.Stop()
	l.maintain(ticker.C)
}

// maintain accepts a clocked tick stream so lifecycle races can be exercised
// without waiting for a production heartbeat interval.
func (l *KeyGenerationLease) maintain(ticks <-chan time.Time) {
	defer close(l.refreshDone)
	confirmedAt := l.confirmedAt
	// Stop constrained execution before its last confirmed Redis slot can
	// expire, even if subsequent refresh commands keep failing.
	safetyTTL := KeyGenerationLeaseTTL - keyGenerationOperationTimeout
	deadline := time.NewTimer(time.Until(confirmedAt.Add(safetyTTL)))
	defer deadline.Stop()
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-deadline.C:
			if l.strict {
				l.cancel(&KeyAdmissionError{Err: ErrKeyAdmissionUnavailable, Cause: errors.New("generation slot renewal deadline exceeded")})
				return
			}
			// Unlimited requests remain fail-open during infrastructure faults.
		case <-ticks:
			startedAt := time.Now()
			refreshCtx, cancel := context.WithTimeout(l.ctx, keyGenerationOperationTimeout)
			owned, err := l.cache.RefreshKeyGenerationSlot(refreshCtx, l.apiKeyID, l.slotID)
			cancel()
			if l.ctx.Err() != nil {
				return
			}
			if err == nil && owned {
				confirmedAt = startedAt
				if !deadline.Stop() {
					select {
					case <-deadline.C:
					default:
					}
				}
				deadline.Reset(time.Until(confirmedAt.Add(safetyTTL)))
				continue
			}
			lost := err == nil && !owned
			if lost {
				err = errors.New("generation slot ownership lost")
			}
			logger.L().Warn("key_generation_slot_refresh_failed", zap.Int64("api_key_id", l.apiKeyID), zap.Error(err))
			if l.strict && (lost || time.Since(confirmedAt) >= safetyTTL) {
				l.cancel(&KeyAdmissionError{Err: ErrKeyAdmissionUnavailable, Cause: err})
				return
			}
		}
	}
}

// AcquireKeyGeneration acquires an attempt slot, then admits RPM exactly once
// per logical state. A zero limit still registers/renews the slot and counts RPM
// to support limits tightened while generation is already running. Only when
// both limits are zero do dependency errors preserve fail-open compatibility.
func (s *ConcurrencyService) AcquireKeyGeneration(ctx context.Context, apiKeyID int64, concurrencyLimit, rpmLimit int, state *KeyGenerationRPMState) (*KeyGenerationLease, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	strict := concurrencyLimit > 0 || rpmLimit > 0
	if apiKeyID <= 0 || concurrencyLimit < 0 || rpmLimit < 0 || int64(concurrencyLimit) > 2147483647 || int64(rpmLimit) > 2147483647 {
		return nil, &KeyAdmissionError{Err: ErrKeyAdmissionUnavailable, Cause: errors.New("invalid api key generation limits")}
	}
	if state == nil {
		if strict {
			return nil, &KeyAdmissionError{Err: ErrKeyAdmissionUnavailable, Cause: errors.New("key rpm state is missing")}
		}
		state = NewKeyGenerationRPMState()
	}
	var cache KeyGenerationAdmissionCache
	if s != nil && s.cache != nil {
		cache, _ = s.cache.(KeyGenerationAdmissionCache)
	}
	if cache == nil {
		if strict {
			return nil, &KeyAdmissionError{Err: ErrKeyAdmissionUnavailable, Cause: errors.New("key admission cache is unavailable")}
		}
		return newKeyGenerationLease(ctx, nil, apiKeyID, "", false, time.Now()), nil
	}

	slotID := generateRequestID()
	startedAt := time.Now()
	acquireCtx, cancel := context.WithTimeout(ctx, keyGenerationOperationTimeout)
	acquired, err := cache.AcquireKeyGenerationSlot(acquireCtx, apiKeyID, concurrencyLimit, slotID)
	cancel()
	if err != nil {
		releaseKeyGenerationSlot(cache, apiKeyID, slotID)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if strict {
			return nil, &KeyAdmissionError{Err: ErrKeyAdmissionUnavailable, Cause: err}
		}
		return newKeyGenerationLease(ctx, nil, apiKeyID, "", false, time.Now()), nil
	}
	if parentErr := ctx.Err(); parentErr != nil {
		if acquired {
			releaseKeyGenerationSlot(cache, apiKeyID, slotID)
		}
		return nil, parentErr
	}
	if !acquired {
		return nil, &KeyAdmissionError{Err: ErrKeyConcurrencyLimit, Remaining: 0}
	}

	lease := newKeyGenerationLease(ctx, cache, apiKeyID, slotID, strict, startedAt)
	rpmCtx, rpmCancel := context.WithTimeout(lease.Context(), keyGenerationOperationTimeout)
	result, err := state.admit(rpmCtx, cache, apiKeyID, rpmLimit)
	rpmCancel()
	if parentErr := ctx.Err(); parentErr != nil {
		lease.Release()
		return nil, parentErr
	}
	if err != nil {
		executionErr := lease.Context().Err()
		lease.Release()
		if parentErr := ctx.Err(); parentErr != nil {
			return nil, parentErr
		}
		if executionErr != nil || strict {
			return nil, &KeyAdmissionError{Err: ErrKeyAdmissionUnavailable, Cause: err}
		}
		return newKeyGenerationLease(ctx, nil, apiKeyID, "", false, time.Now()), nil
	}
	if !result.Allowed {
		lease.Release()
		if parentErr := ctx.Err(); parentErr != nil {
			return nil, parentErr
		}
		return nil, &KeyAdmissionError{Err: ErrKeyRPMLimit, Remaining: result.Remaining, RetryAfter: result.RetryAfter}
	}
	if err := lease.Context().Err(); err != nil {
		lease.Release()
		if parentErr := ctx.Err(); parentErr != nil {
			return nil, parentErr
		}
		return nil, &KeyAdmissionError{Err: ErrKeyAdmissionUnavailable, Cause: err}
	}
	lease.RPMResult = result
	return lease, nil
}
