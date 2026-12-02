// Package proberequest bounds physical HTTP attempts for one detection sample.
// A budget also marks retries as owned by the sampling executor. Ordinary
// requests without a budget retain their existing transport and retry policy.
package proberequest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
)

type budgetKey struct{}

var ErrBudgetExhausted = errors.New("detection request budget exhausted")

type BudgetExhaustedError struct {
	Limit int
	Used  int
}

func (e *BudgetExhaustedError) Error() string {
	return fmt.Sprintf("%s (used %d of %d)", ErrBudgetExhausted, e.Used, e.Limit)
}

func (e *BudgetExhaustedError) Unwrap() error { return ErrBudgetExhausted }

// Budget is shared by all retries, redirects, and protocol attempts belonging
// to one sample slot. Create a separate budget for each sample slot.
type Budget struct {
	mu      sync.Mutex
	limit   int
	used    int
	status  int
	headers http.Header
}

func WithBudget(ctx context.Context, maxAttempts int) (context.Context, *Budget) {
	if maxAttempts < 0 {
		maxAttempts = 0
	}
	budget := &Budget{limit: maxAttempts}
	return context.WithValue(ctx, budgetKey{}, budget), budget
}

func FromContext(ctx context.Context) *Budget {
	if ctx == nil {
		return nil
	}
	budget, _ := ctx.Value(budgetKey{}).(*Budget)
	return budget
}

// Enabled means that the sampling executor owns HTTP status retries.
func Enabled(ctx context.Context) bool { return FromContext(ctx) != nil }

func (b *Budget) Limit() int { return b.limit }

func (b *Budget) Used() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}

func (b *Budget) Remaining() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limit - b.used
}

// Acquire belongs only at a physical sending boundary. Callers that delegate
// to an instrumented HTTP transport must not also acquire at their entry point.
// Test transports can acquire here to model an actual send without a network.
func Acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b := FromContext(ctx)
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.used >= b.limit {
		return &BudgetExhaustedError{Limit: b.limit, Used: b.used}
	}
	b.used++
	b.status, b.headers = 0, nil
	return nil
}

// ObserveResponse keeps the actual wire status and retry headers independent
// of adapter error text or protocol errors carried inside an HTTP 200 body.
// The first observation after acquisition wins: an outer adapter cannot replace
// a fallback's wire status with an earlier response or a protocol-level status.
// Observing an already-recorded response never consumes a send.
func ObserveResponse(ctx context.Context, resp *http.Response) {
	b := FromContext(ctx)
	if b == nil || resp == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.status != 0 {
		return
	}
	b.status, b.headers = resp.StatusCode, resp.Header.Clone()
}

func (b *Budget) LastResponse() (int, http.Header) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.status, b.headers.Clone()
}
