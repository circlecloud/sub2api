package proberequest

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
)

func TestBudgetPerSampleLimit(t *testing.T) {
	for _, retries := range []int{0, 1, 2} {
		ctx, budget := WithBudget(t.Context(), 1+retries)
		for i := 0; i < 1+retries; i++ {
			if err := Acquire(ctx); err != nil {
				t.Fatal(err)
			}
		}
		err := Acquire(ctx)
		var exhausted *BudgetExhaustedError
		if !errors.Is(err, ErrBudgetExhausted) || !errors.As(err, &exhausted) {
			t.Fatalf("expected typed exhaustion: %v", err)
		}
		if budget.Used() != 1+retries || budget.Remaining() != 0 || exhausted.Limit != 1+retries {
			t.Fatalf("incorrect budget state: used=%d remaining=%d error=%v", budget.Used(), budget.Remaining(), err)
		}
		otherCtx, other := WithBudget(ctx, 1+retries)
		if err := Acquire(otherCtx); err != nil || other.Used() != 1 || budget.Remaining() != 0 {
			t.Fatalf("sample budgets are not isolated: %v", err)
		}
	}
}

func TestBudgetConcurrentAcquisition(t *testing.T) {
	ctx, budget := WithBudget(t.Context(), 3)
	var successes atomic.Int32
	var group sync.WaitGroup
	for i := 0; i < 30; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			if err := Acquire(ctx); err == nil {
				successes.Add(1)
			} else if !errors.Is(err, ErrBudgetExhausted) {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	group.Wait()
	if successes.Load() != 3 || budget.Used() != 3 || budget.Remaining() != 0 {
		t.Fatalf("budget exceeded: successes=%d used=%d", successes.Load(), budget.Used())
	}
}

func TestBudgetCancellationAndResponseMetadata(t *testing.T) {
	ctx, budget := WithBudget(t.Context(), 2)
	if err := Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	header := http.Header{"Retry-After": {"7"}}
	ObserveResponse(ctx, &http.Response{StatusCode: 529, Header: header})
	header.Set("Retry-After", "99")
	ObserveResponse(ctx, &http.Response{StatusCode: http.StatusForbidden})
	status, copy := budget.LastResponse()
	if status != 529 || copy.Get("Retry-After") != "7" {
		t.Fatalf("metadata changed: status=%d headers=%v", status, copy)
	}
	copy.Set("Retry-After", "88")
	_, copy = budget.LastResponse()
	if copy.Get("Retry-After") != "7" {
		t.Fatal("response metadata was not copied for readers")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := Acquire(canceled); !errors.Is(err, context.Canceled) || budget.Used() != 1 {
		t.Fatalf("cancellation consumed budget: %v", err)
	}
	if err := Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if status, _ := budget.LastResponse(); status != 0 {
		t.Fatal("a new physical attempt retained an older response")
	}
	if err := Acquire(context.Background()); err != nil || Enabled(context.Background()) {
		t.Fatalf("ordinary request was changed: %v", err)
	}
}
