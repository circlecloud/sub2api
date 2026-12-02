package service

import (
	"context"
	"errors"
	"math"
	"sort"
)

// OpenAISessionCache is independent of the legacy sticky namespace. Admission
// must be called only after concurrency and terminal profit checks succeed.
type OpenAISessionCache interface {
	GetOpenAISession(context.Context, int64, string) (int64, error)
	CountOpenAISessions(context.Context, int64) (int64, error)
	AdmitOpenAISession(context.Context, int64, string, int64, int64, int64, int, int) (OpenAISessionAdmission, error)
	DeleteOpenAISession(context.Context, int64, string, int64) (bool, error)
}

var ErrOpenAISessionAdmission = errors.New("OpenAI session admission failed")

type OpenAISessionAdmission int

const (
	OpenAISessionAdmitted OpenAISessionAdmission = iota
	OpenAISessionCapacityFull
	OpenAISessionBindingConflict
)

const (
	OpenAISchedulingDefault              = "default"
	OpenAISchedulingLRU                  = "lru"
	OpenAISchedulingSingleFirst          = "single_first"
	OpenAISchedulingLoadBalance          = "load_balance"
	OpenAISchedulingSubscriptionPriority = "subscription_priority"
)

type OpenAISessionSchedulingSettings struct {
	Mode                              string
	CapacityRatio                     float64
	TTLSeconds                        int
	RenewalSeconds                    int
	SubscriptionPriorityResetEnabled  bool
	SubscriptionPriorityExpiryEnabled bool
}

func DefaultOpenAISessionSchedulingSettings() OpenAISessionSchedulingSettings {
	return OpenAISessionSchedulingSettings{Mode: OpenAISchedulingDefault, CapacityRatio: 1.5, TTLSeconds: 3600, RenewalSeconds: 3600, SubscriptionPriorityResetEnabled: true, SubscriptionPriorityExpiryEnabled: true}
}

func (s OpenAISessionSchedulingSettings) Validate() error {
	switch s.Mode {
	case OpenAISchedulingDefault, OpenAISchedulingLRU, OpenAISchedulingSingleFirst, OpenAISchedulingLoadBalance, OpenAISchedulingSubscriptionPriority:
	default:
		return errors.New("invalid openai_scheduling_mode")
	}
	if math.IsNaN(s.CapacityRatio) || math.IsInf(s.CapacityRatio, 0) || s.CapacityRatio <= 0 {
		return errors.New("openai_sticky_session_capacity_ratio must be finite and positive")
	}
	if s.TTLSeconds < 1 || s.TTLSeconds > 604800 || s.RenewalSeconds < 0 || s.RenewalSeconds > 604800 {
		return errors.New("invalid OpenAI sticky session TTL or renewal")
	}
	return nil
}

// Capacity uses configured concurrency, never effective load or idle slots.
// Saturation below Lua's exact integer limit prevents floating-point overflow.
func (s OpenAISessionSchedulingSettings) Capacity(concurrency int) int64 {
	const maxExactInteger = int64(1<<53 - 1)
	n := math.Floor(float64(concurrency) * s.CapacityRatio)
	if math.IsNaN(n) || n < 1 {
		return 1
	}
	if n >= float64(maxExactInteger) {
		return maxExactInteger
	}
	return int64(n)
}

// admitOpenAIStickySession fails closed for the binding, not the upstream request.
// Callers already report binding errors; an unavailable cache must not silently
// create an uncounted legacy binding in a non-default mode.
func (s *OpenAIGatewayService) admitOpenAIStickySession(ctx context.Context, groupID *int64, hash string, accountID int64, settings OpenAISessionSchedulingSettings) error {
	cache, ok := s.cache.(OpenAISessionCache)
	if !ok {
		return errors.New("OpenAI session capacity cache unavailable")
	}
	if s.accountRepo == nil {
		return errors.New("OpenAI session account repository unavailable")
	}
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return err
	}
	if account == nil {
		return errors.New("OpenAI session account not found")
	}
	result, err := cache.AdmitOpenAISession(ctx, derefGroupID(groupID), hash, accountID, 0, settings.Capacity(account.Concurrency), settings.TTLSeconds, settings.RenewalSeconds)
	if err != nil {
		return err
	}
	switch result {
	case OpenAISessionAdmitted:
		return nil
	case OpenAISessionCapacityFull:
		return errors.New("OpenAI sticky session capacity full")
	case OpenAISessionBindingConflict:
		return errors.New("OpenAI sticky session binding conflict")
	default:
		return errors.New("unexpected OpenAI session admission result")
	}
}

// sortOpenAISessionCandidates operates within one existing warm-pool layer.
// Load balance deliberately leaves the original scoring order unchanged.
func sortOpenAISessionCandidates(accounts []*Account, mode string) {
	if mode != OpenAISchedulingLRU && mode != OpenAISchedulingSingleFirst {
		return
	}
	sort.SliceStable(accounts, func(i, j int) bool {
		a, b := accounts[i], accounts[j]
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		if mode == OpenAISchedulingLRU {
			if a.LastUsedAt == nil && b.LastUsedAt != nil {
				return true
			}
			if a.LastUsedAt != nil && b.LastUsedAt == nil {
				return false
			}
			if a.LastUsedAt != nil && b.LastUsedAt != nil && !a.LastUsedAt.Equal(*b.LastUsedAt) {
				return a.LastUsedAt.Before(*b.LastUsedAt)
			}
		}
		return a.ID < b.ID
	})
}
