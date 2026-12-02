package service

import (
	"context"
	"math"
	"reflect"
	"sync"
	"time"

	"github.com/tidwall/gjson"
)

// chatGPTLimitsProgressUpdates reuses the init schema, but treats streamed metadata
// as a partial observation. Unknown features and invalid values are not snapshots.
func chatGPTLimitsProgressUpdates(data []byte, now time.Time) map[string]any {
	if !gjson.ValidBytes(data) || gjson.GetBytes(data, "type").String() != "conversation_detail_metadata" {
		return nil
	}
	parsed, err := parseOpenAIChatGPTInitBody(data)
	if err != nil {
		return nil
	}
	updates := make(map[string]any)
	for _, item := range parsed.LimitsProgress {
		tracked := false
		for _, feature := range chatgptInitTrackedFeatures {
			tracked = tracked || feature == item.FeatureName
		}
		if !tracked {
			continue
		}
		prefix := "chatgpt_limits_" + item.FeatureName
		valid := false
		if item.Remaining != nil && *item.Remaining >= 0 && !math.IsInf(*item.Remaining, 0) && !math.IsNaN(*item.Remaining) {
			updates[prefix+"_remaining"] = *item.Remaining
			valid = true
		}
		if item.ResetAfter != nil {
			updates[prefix+"_reset_at"] = item.ResetAfter.UTC().Format(time.RFC3339Nano)
			valid = true
		}
		if valid {
			updates[prefix+"_observed_at"] = now.UTC().Format(time.RFC3339Nano)
		}
	}
	if len(updates) > 0 {
		updates["chatgpt_init_updated_at"] = now.UTC().Format(time.RFC3339Nano)
	}
	return updates
}

func chatGPTExtraTime(extra map[string]any, key string) time.Time {
	value, _ := extra[key].(string)
	ts, _ := parseChatGPTInitTime(value)
	return ts
}

// preserveChatGPTLimitsProgress protects streamed observations when init/cache data
// is merged back. Without a newer reset boundary, an increase is ambiguous; keep
// the lower remaining value. This is deliberately not a cross-process CAS.
func preserveChatGPTLimitsProgress(current, incoming map[string]any) map[string]any {
	updates := cloneAnyMap(incoming)
	for _, feature := range chatgptInitTrackedFeatures {
		prefix := "chatgpt_limits_" + feature
		observedKey := prefix + "_observed_at"
		oldObserved := chatGPTExtraTime(current, observedKey)
		newObserved := chatGPTExtraTime(updates, observedKey)
		if oldObserved.IsZero() && newObserved.IsZero() {
			continue
		}
		oldReset := chatGPTExtraTime(current, prefix+"_reset_at")
		newReset := chatGPTExtraTime(updates, prefix+"_reset_at")
		observation := newObserved
		if observation.IsZero() {
			observation = chatGPTExtraTime(updates, "chatgpt_init_updated_at")
		}
		stale := (!oldObserved.IsZero() && observation.Before(oldObserved)) || (!oldReset.IsZero() && !newReset.IsZero() && newReset.Before(oldReset))
		// Keep the remaining value associated with its own reset when the two
		// fields arrive in separate events.
		remainingResetKey := prefix + "_remaining_reset_at"
		remainingReset := chatGPTExtraTime(current, remainingResetKey)
		if remainingReset.IsZero() {
			remainingReset = oldReset
		}
		effectiveReset := newReset
		if effectiveReset.IsZero() {
			effectiveReset = oldReset
		}
		newPeriod := !effectiveReset.IsZero() && !remainingReset.IsZero() && effectiveReset.After(remainingReset)
		changed := false
		for _, suffix := range []string{"_remaining", "_reset_at"} {
			key := prefix + suffix
			value, exists := updates[key]
			if !exists {
				continue
			}
			if stale || value == nil {
				delete(updates, key)
				continue
			}
			if suffix == "_remaining" && !newPeriod && current[key] != nil && parseExtraFloat64(value) > parseExtraFloat64(current[key]) {
				delete(updates, key)
				continue
			}
			// Equal remaining still records consumption in a newer period, including
			// when its reset boundary arrived in an earlier event.
			if reflect.DeepEqual(value, current[key]) && !(suffix == "_remaining" && newPeriod) {
				delete(updates, key)
				continue
			}
			changed = true
		}
		if !changed {
			delete(updates, observedKey)
			delete(updates, remainingResetKey)
		} else if updates[prefix+"_remaining"] != nil && !effectiveReset.IsZero() {
			updates[remainingResetKey] = effectiveReset.UTC().Format(time.RFC3339Nano)
		} else if updates[prefix+"_reset_at"] != nil && current[prefix+"_remaining"] != nil && !remainingReset.IsZero() {
			updates[remainingResetKey] = remainingReset.UTC().Format(time.RFC3339Nano)
		}
	}
	// A duplicate stream observation must not generate a freshness-only write.
	if len(updates) == 1 && updates["chatgpt_init_updated_at"] != nil {
		return nil
	}
	if chatGPTExtraTime(updates, "chatgpt_init_updated_at").Before(chatGPTExtraTime(current, "chatgpt_init_updated_at")) {
		delete(updates, "chatgpt_init_updated_at")
	}
	return updates
}

// newChatGPTLimitsProgressObserver has one coalescing slot and at most one worker
// per stream. Neither repository latency nor request cancellation stalls SSE reads.
func (s *OpenAIGatewayService) newChatGPTLimitsProgressObserver(account *Account) func([]byte) {
	if s == nil || s.accountRepo == nil || account == nil || account.ID <= 0 || account.IsShadow() {
		return nil
	}
	accountID := account.ID
	local := &Account{Extra: cloneAnyMap(account.Extra)}
	var mu sync.Mutex
	var pending map[string]any
	running := false
	var lastWrite time.Time
	var drain func()
	drain = func() {
		for {
			// Bound writes while retaining the latest partial updates, including zero.
			if delay := time.Until(lastWrite.Add(250 * time.Millisecond)); delay > 0 {
				timer := time.NewTimer(delay)
				<-timer.C
			}
			mu.Lock()
			updates := pending
			pending = nil
			if len(updates) == 0 {
				running = false
				mu.Unlock()
				return
			}
			mu.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			current, err := s.accountRepo.GetByID(ctx, accountID)
			if err == nil && current != nil && current.ID == accountID && !current.IsShadow() {
				updates = preserveChatGPTLimitsProgress(current.Extra, updates)
				if len(updates) > 0 {
					_ = s.accountRepo.UpdateExtra(ctx, accountID, updates)
				}
			}
			cancel()
			lastWrite = time.Now()
		}
	}
	return func(data []byte) {
		updates := chatGPTLimitsProgressUpdates(data, time.Now())
		if len(updates) == 0 {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		updates = preserveChatGPTLimitsProgress(local.Extra, updates)
		if len(updates) == 0 {
			return
		}
		mergeAccountExtra(local, updates)
		if pending == nil {
			pending = make(map[string]any)
		}
		for key, value := range updates {
			pending[key] = value
		}
		if !running {
			running = true
			go drain()
		}
	}
}
