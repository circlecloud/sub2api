package handler

import (
	"context"
	"errors"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
)

// The pointer is the identity of one client generation event. It is independent
// of attempt-local turn numbers, payload contents and slot ownership epochs.
type openAIWSLogicalGeneration struct {
	rpm *service.KeyGenerationRPMState
	key *service.APIKey
}

type openAIWSGenerationAdmission struct {
	mu         sync.Mutex
	generation *openAIWSLogicalGeneration
}

func keyGenerationLimitSnapshot(key *service.APIKey) *service.APIKey {
	if key == nil {
		return nil
	}
	return &service.APIKey{ID: key.ID, ConcurrencyLimit: key.ConcurrencyLimit, RPMLimit: key.RPMLimit, RequestLimitsLoaded: key.RequestLimitsLoaded}
}

func newOpenAIWSGenerationAdmission(key *service.APIKey) *openAIWSGenerationAdmission {
	return &openAIWSGenerationAdmission{generation: &openAIWSLogicalGeneration{rpm: service.NewKeyGenerationRPMState(), key: keyGenerationLimitSnapshot(key)}}
}

func (s *openAIWSGenerationAdmission) current() *openAIWSLogicalGeneration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation
}

// This is called only when ingress has accepted a newly received client
// response.create. Replays reuse current(), including replays called turn=1.
func (s *openAIWSGenerationAdmission) clientGenerationReceived(ctx context.Context, lookup openAIWSTurnAPIKeyLookup, conn *service.APIKey, accept ...func(func()) bool) error {
	previous := s.current()
	key := keyGenerationLimitSnapshot(previous.key)
	var lookupErr error
	if lookup != nil && conn != nil && conn.Key != "" {
		latest, err := lookup.GetByKey(ctx, conn.Key)
		if err == nil && latest != nil && latest.ID == conn.ID {
			key = keyGenerationLimitSnapshot(latest)
		} else {
			lookupErr = err
			if lookupErr == nil {
				lookupErr = errors.New("API key limit snapshot unavailable")
			}
		}
	} else {
		lookupErr = errors.New("API key lookup unavailable")
	}
	generation := &openAIWSLogicalGeneration{rpm: service.NewKeyGenerationRPMState(), key: key}
	publish := func() {
		s.mu.Lock()
		s.generation = generation
		s.mu.Unlock()
	}
	if len(accept) > 0 {
		if !accept[0](publish) {
			return context.Canceled
		}
	} else {
		publish()
	}
	if lookupErr != nil && key != nil && (key.ConcurrencyLimit > 0 || key.RPMLimit > 0) {
		return &service.KeyAdmissionError{Err: service.ErrKeyAdmissionUnavailable, Cause: lookupErr}
	}
	return nil
}

// A normal turn release cancels only that lease. Lease loss, in contrast,
// cancels the execution context passed to real selection, queues and proxying.
// The session context remains stable and Gin's shared Request is never mutated
// by ingress callbacks or renewal goroutines.
func (h *OpenAIGatewayHandler) acquireOpenAIWSGenerationSlot(ctx context.Context, conn *coderws.Conn, userID int64, maxConcurrency int, generation *openAIWSLogicalGeneration, cancelExecution context.CancelCauseFunc) (context.Context, func(), error) {
	if err := h.concurrencyHelper.generationDependencyError(generation.key); err != nil {
		return ctx, nil, err
	}
	userRelease, err := h.acquireOpenAIWSUserSlotWithQueue(ctx, conn, userID, maxConcurrency, generation.key.ID)
	if err != nil {
		return ctx, nil, err
	}
	lease, err := h.concurrencyHelper.acquireKeyGeneration(ctx, generation.key, generation.rpm)
	if err != nil {
		if userRelease != nil {
			userRelease()
		}
		return ctx, nil, err
	}
	if lease == nil {
		return ctx, wrapReleaseOnDone(ctx, userRelease), nil
	}
	leaseCtx := lease.Context()
	stop := context.AfterFunc(leaseCtx, func() {
		if cause := context.Cause(leaseCtx); errors.Is(cause, service.ErrKeyAdmissionUnavailable) && cancelExecution != nil {
			cancelExecution(cause)
		}
	})
	release := wrapReleaseOnDone(leaseCtx, func() {
		// Do not stop loss propagation before observing its cause: release and
		// the renewal callback may race after a lost lease.
		if cause := context.Cause(leaseCtx); errors.Is(cause, service.ErrKeyAdmissionUnavailable) && cancelExecution != nil {
			cancelExecution(cause)
		}
		stop()
		lease.Release()
		if userRelease != nil {
			userRelease()
		}
	})
	return leaseCtx, release, nil
}

func openAIWSKeyAdmissionCloseError(err error) error {
	if keyAdmissionErrorCode(err) == "" {
		return err
	}
	_, _, _, message := concurrencyErrorResponse(err, "key")
	return service.NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, message, err)
}
