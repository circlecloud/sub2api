package servertiming

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
)

func TestProbeBudgetPreservesTimingAndSingleAcquisition(t *testing.T) {
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sends.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	collector := New(time.Now())
	ctx, budget := proberequest.WithBudget(WithCollector(t.Context(), collector), 1)
	shared := InstrumentClient(server.Client())
	original := shared.Transport
	client := proberequest.Client(proberequest.Client(shared, ctx), ctx)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if sends.Load() != 1 || budget.Used() != 1 {
		t.Fatalf("timing wrapper doubled acquisition: sends=%d used=%d", sends.Load(), budget.Used())
	}
	if header := collector.HeaderValue(time.Now(), "bypass"); !strings.Contains(header, "dep_http") {
		t.Fatalf("timing observation was lost: %s", header)
	}
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	_, err = client.Do(req)
	if !errors.Is(err, proberequest.ErrBudgetExhausted) || sends.Load() != 1 || shared.Transport != original {
		t.Fatalf("budget or client isolation failed: sends=%d err=%v", sends.Load(), err)
	}
}
