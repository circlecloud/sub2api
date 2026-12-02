//go:build unit

package service

import (
	"reflect"
	"testing"
	"time"
)

// A manual refresh (force=true) must not be answered from the antigravity usage cache: an
// account upgraded or reset upstream otherwise keeps showing old figures for the cache TTL.
func TestCachedAntigravityUsage_ForceSkipsFreshCache(t *testing.T) {
	s := &AccountUsageService{cache: NewUsageCache()}
	resetsAt := time.Now().Add(2 * time.Hour)
	stored := &UsageInfo{FiveHour: &UsageProgress{Utilization: 25, ResetsAt: &resetsAt}}
	storedWindow := *stored.FiveHour
	s.cache.antigravityCache.Store(int64(6), &antigravityUsageCache{usageInfo: stored, timestamp: time.Now()})

	usage, ok := s.cachedAntigravityUsage(6, false)
	if !ok || usage == nil || usage.FiveHour == nil {
		t.Fatalf("fresh cache should answer a normal query, got ok=%v", ok)
	}
	if usage == stored || usage.FiveHour == stored.FiveHour {
		t.Fatalf("cached usage and its window must be isolated copies")
	}
	if usage.FiveHour.RemainingSeconds <= 0 {
		t.Fatalf("remaining seconds should be recalculated, got %d", usage.FiveHour.RemainingSeconds)
	}
	wantWindow := storedWindow
	wantWindow.RemainingSeconds = usage.FiveHour.RemainingSeconds
	if !reflect.DeepEqual(*usage.FiveHour, wantWindow) {
		t.Fatalf("cached window values must be preserved: got %+v, want %+v", *usage.FiveHour, wantWindow)
	}
	if !reflect.DeepEqual(*stored.FiveHour, storedWindow) {
		t.Fatalf("recalculating remaining seconds must not mutate the cached window")
	}
	if usage, ok := s.cachedAntigravityUsage(6, true); ok || usage != nil {
		t.Fatalf("a forced query must skip the cache")
	}
}

func TestCachedAntigravityUsage_ExpiredOrMissing(t *testing.T) {
	s := &AccountUsageService{cache: NewUsageCache()}
	if _, ok := s.cachedAntigravityUsage(7, false); ok {
		t.Fatalf("missing entry must miss")
	}
	s.cache.antigravityCache.Store(int64(7), &antigravityUsageCache{usageInfo: &UsageInfo{}, timestamp: time.Now().Add(-time.Hour)})
	if _, ok := s.cachedAntigravityUsage(7, false); ok {
		t.Fatalf("expired entry must miss")
	}
	s.cache.antigravityCache.Store(int64(7), (*antigravityUsageCache)(nil))
	if usage, ok := s.cachedAntigravityUsage(7, false); ok || usage != nil {
		t.Fatalf("nil cache entry must miss")
	}
	s.cache.antigravityCache.Store(int64(7), &antigravityUsageCache{timestamp: time.Now()})
	if usage, ok := s.cachedAntigravityUsage(7, false); ok || usage != nil {
		t.Fatalf("nil cached usage must miss")
	}
}
