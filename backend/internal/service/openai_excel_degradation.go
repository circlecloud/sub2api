package service

import (
	"context"
	"sort"
	"strings"
	"sync"
)

// excelRequestDegradedHeader mirrors the existing image-degradation marker
// (X-Excel-Image-Degraded) so a client can detect that the request it sent is
// not the request that reached the upstream. Its value is the sorted list of
// dropped or degraded request fields.
const excelRequestDegradedHeader = "X-Excel-Request-Degraded"

// excelDegradations collects the request fields this adapter dropped or
// degraded for one client request. Excel forwarding normalizes the same body
// more than once (pre-flight validation, then once per image retry), so the
// collector is a set and reports each field exactly once.
type excelDegradations struct {
	mu    sync.Mutex
	items map[string]struct{}
}

type excelDegradationContextKey struct{}

// withExcelDegradations attaches a fresh collector for one client request.
func withExcelDegradations(ctx context.Context) (context.Context, *excelDegradations) {
	collector := &excelDegradations{items: map[string]struct{}{}}
	return context.WithValue(ctx, excelDegradationContextKey{}, collector), collector
}

func excelDegradationsFrom(ctx context.Context) *excelDegradations {
	if ctx == nil {
		return nil
	}
	collector, _ := ctx.Value(excelDegradationContextKey{}).(*excelDegradations)
	return collector
}

func (d *excelDegradations) add(field string) bool {
	if d == nil {
		return false
	}
	field = strings.TrimSpace(field)
	if field == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, exists := d.items[field]; exists {
		return false
	}
	d.items[field] = struct{}{}
	return true
}

func (d *excelDegradations) list() []string {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, 0, len(d.items))
	for field := range d.items {
		out = append(out, field)
	}
	sort.Strings(out)
	return out
}

func (d *excelDegradations) headerValue() string {
	return strings.Join(d.list(), ",")
}

// recordExcelDegradation drops one unsupported request field from the forwarded
// body and records it once in the response-header marker's collector.
func recordExcelDegradation(ctx context.Context, _ *Account, container map[string]any, key, field string) {
	if container != nil {
		delete(container, key)
	}
	excelDegradationsFrom(ctx).add(field)
}
