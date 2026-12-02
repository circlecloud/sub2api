package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
)

type SubscriptionResetType string

const (
	SubscriptionResetTypeRequest  SubscriptionResetType = "request"
	SubscriptionResetTypeCalendar SubscriptionResetType = "calendar"
	SubscriptionResetTypePurchase SubscriptionResetType = "purchase"
)

// GroupExtra contains infrequently changed group configuration. Unknown JSON
// members are retained so older binaries do not destroy newer configuration.
type GroupExtra struct {
	Subscription             *GroupSubscriptionExtra `json:"subscription,omitempty"`
	ImageTokenBillingEnabled *bool                   `json:"image_token_billing_enabled,omitempty"`
	unknown                  map[string]json.RawMessage
}

type GroupSubscriptionExtra struct {
	UsableGroupIDs          []int64               `json:"usable_group_ids,omitempty"`
	ResetType               SubscriptionResetType `json:"reset_type,omitempty"`
	Concurrency             *int                  `json:"concurrency,omitempty"`
	ActualCostMultiplier    *float64              `json:"actual_cost_multiplier,omitempty"`
	actualCostMultiplierSet bool
	unknown                 map[string]json.RawMessage
}

func (e *GroupExtra) UnmarshalJSON(data []byte) error {
	e.Subscription = nil
	e.ImageTokenBillingEnabled = nil
	e.unknown = nil
	var raw map[string]json.RawMessage
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	e.unknown = raw
	if value, ok := raw["image_token_billing_enabled"]; ok {
		if string(value) == "null" {
			return errors.New("image_token_billing_enabled must be a boolean")
		}
		var enabled bool
		if err := json.Unmarshal(value, &enabled); err != nil {
			return fmt.Errorf("decode group extra image_token_billing_enabled: %w", err)
		}
		e.ImageTokenBillingEnabled = &enabled
		delete(e.unknown, "image_token_billing_enabled")
	}
	if value, ok := raw["subscription"]; ok {
		var subscription GroupSubscriptionExtra
		if err := json.Unmarshal(value, &subscription); err != nil {
			return fmt.Errorf("decode group extra subscription: %w", err)
		}
		e.Subscription = &subscription
		delete(e.unknown, "subscription")
	}
	return nil
}

func (e GroupExtra) MarshalJSON() ([]byte, error) {
	raw := cloneRawMap(e.unknown)
	if e.ImageTokenBillingEnabled != nil {
		value, _ := json.Marshal(*e.ImageTokenBillingEnabled)
		raw["image_token_billing_enabled"] = value
	}
	if e.Subscription != nil {
		value, err := json.Marshal(e.Subscription)
		if err != nil {
			return nil, err
		}
		raw["subscription"] = value
	}
	return json.Marshal(raw)
}

func (e *GroupSubscriptionExtra) UnmarshalJSON(data []byte) error {
	e.ResetType = ""
	e.UsableGroupIDs = nil
	e.Concurrency = nil
	e.ActualCostMultiplier = nil
	e.actualCostMultiplierSet = false
	e.unknown = nil
	var raw map[string]json.RawMessage
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	e.unknown = raw
	if value, ok := raw["usable_group_ids"]; ok {
		if string(value) == "null" {
			return errors.New("subscription.usable_group_ids must be an array of positive integers")
		}
		if err := json.Unmarshal(value, &e.UsableGroupIDs); err != nil {
			return fmt.Errorf("decode subscription.usable_group_ids: %w", err)
		}
		ids, err := NormalizeUsableGroupIDs(e.UsableGroupIDs)
		if err != nil {
			return err
		}
		e.UsableGroupIDs = ids
		delete(e.unknown, "usable_group_ids")
	}
	if value, ok := raw["reset_type"]; ok {
		if err := json.Unmarshal(value, &e.ResetType); err != nil {
			return err
		}
		delete(e.unknown, "reset_type")
	}
	if value, ok := raw["concurrency"]; ok {
		if string(value) != "null" {
			var concurrency int
			if err := json.Unmarshal(value, &concurrency); err != nil {
				return err
			}
			e.Concurrency = &concurrency
		}
		delete(e.unknown, "concurrency")
	}
	if value, ok := raw["actual_cost_multiplier"]; ok {
		e.actualCostMultiplierSet = true
		if string(value) != "null" {
			var multiplier float64
			if err := json.Unmarshal(value, &multiplier); err != nil {
				return err
			}
			e.ActualCostMultiplier = &multiplier
		}
		delete(e.unknown, "actual_cost_multiplier")
	}
	return nil
}

func (e GroupSubscriptionExtra) MarshalJSON() ([]byte, error) {
	raw := cloneRawMap(e.unknown)
	if e.UsableGroupIDs != nil {
		value, err := json.Marshal(e.UsableGroupIDs)
		if err != nil {
			return nil, err
		}
		raw["usable_group_ids"] = value
	}
	if e.ResetType != "" {
		value, _ := json.Marshal(e.ResetType)
		raw["reset_type"] = value
	}
	if e.Concurrency != nil {
		value, _ := json.Marshal(*e.Concurrency)
		raw["concurrency"] = value
	}
	if e.ActualCostMultiplier != nil {
		value, _ := json.Marshal(*e.ActualCostMultiplier)
		raw["actual_cost_multiplier"] = value
	}
	return json.Marshal(raw)
}

// NormalizeUsableGroupIDs validates and deduplicates a patch without losing
// the distinction between omission and an explicitly empty list.
func NormalizeUsableGroupIDs(ids []int64) ([]int64, error) {
	if ids == nil {
		return nil, nil
	}
	out := make([]int64, 0, len(ids))
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, errors.New("subscription.usable_group_ids must contain positive integers")
		}
		if !seen[id] {
			out = append(out, id)
			seen[id] = true
		}
	}
	return out, nil
}

func cloneRawMap(src map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(src)+2)
	for key, value := range src {
		out[key] = append(json.RawMessage(nil), value...)
	}
	return out
}

func (e GroupExtra) Clone() GroupExtra {
	out := GroupExtra{unknown: cloneRawMap(e.unknown)}
	if e.ImageTokenBillingEnabled != nil {
		value := *e.ImageTokenBillingEnabled
		out.ImageTokenBillingEnabled = &value
	}
	if e.Subscription != nil {
		subscription := *e.Subscription
		if e.Subscription.UsableGroupIDs != nil {
			subscription.UsableGroupIDs = append([]int64{}, e.Subscription.UsableGroupIDs...)
		}
		subscription.unknown = cloneRawMap(e.Subscription.unknown)
		if e.Subscription.Concurrency != nil {
			value := *e.Subscription.Concurrency
			subscription.Concurrency = &value
		}
		if e.Subscription.ActualCostMultiplier != nil {
			value := *e.Subscription.ActualCostMultiplier
			subscription.ActualCostMultiplier = &value
		}
		out.Subscription = &subscription
	}
	return out
}

// Normalized returns an API/runtime-safe value and falls back to the legacy
// shadow column when concurrency is absent.
func (e GroupExtra) Normalized(legacyConcurrency int) GroupExtra {
	out := e.Clone()
	if out.Subscription == nil {
		out.Subscription = &GroupSubscriptionExtra{}
	}
	switch out.Subscription.ResetType {
	case SubscriptionResetTypeCalendar, SubscriptionResetTypePurchase:
	default:
		out.Subscription.ResetType = SubscriptionResetTypeRequest
	}
	if out.Subscription.Concurrency == nil {
		value := legacyConcurrency
		out.Subscription.Concurrency = &value
	}
	return out
}

// ValidateManagedPatch validates only fields managed by this binary. Unknown
// fields are intentionally accepted so read-modify-write clients can round-trip
// configuration introduced by newer versions.
func (e GroupExtra) ValidateManagedPatch() error {
	return e.Validate()
}

func (e GroupExtra) SubscriptionActualCostMultiplier() (*float64, bool) {
	if e.Subscription == nil {
		return nil, false
	}
	return e.Subscription.ActualCostMultiplier, e.Subscription.actualCostMultiplierSet || e.Subscription.ActualCostMultiplier != nil
}

func (e GroupExtra) Validate() error {
	if e.Subscription == nil {
		return nil
	}
	if _, err := NormalizeUsableGroupIDs(e.Subscription.UsableGroupIDs); err != nil {
		return err
	}
	if e.Subscription.ResetType != "" && e.Subscription.ResetType != SubscriptionResetTypeRequest && e.Subscription.ResetType != SubscriptionResetTypeCalendar && e.Subscription.ResetType != SubscriptionResetTypePurchase {
		return errors.New("subscription.reset_type must be request, calendar, or purchase")
	}
	if e.Subscription.Concurrency != nil && *e.Subscription.Concurrency < 0 {
		return errors.New("subscription.concurrency must be >= 0")
	}
	if e.Subscription.ActualCostMultiplier != nil {
		value := *e.Subscription.ActualCostMultiplier
		if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return errors.New("subscription.actual_cost_multiplier must be finite and >= 0")
		}
	}
	return nil
}

// MergeManaged applies only the currently managed configuration keys. Unknown
// fields already present in the receiver are retained.
func (e GroupExtra) MergeManaged(patch GroupExtra) GroupExtra {
	out := e.Clone()
	if patch.ImageTokenBillingEnabled != nil {
		value := *patch.ImageTokenBillingEnabled
		out.ImageTokenBillingEnabled = &value
	}
	if patch.Subscription == nil {
		return out
	}
	if out.Subscription == nil {
		out.Subscription = &GroupSubscriptionExtra{}
	}
	if patch.Subscription.UsableGroupIDs != nil {
		// Keep invalid programmatic input visible to Validate rather than turning
		// it into an empty scope. API patches are validated before this merge.
		ids, err := NormalizeUsableGroupIDs(patch.Subscription.UsableGroupIDs)
		if err != nil {
			ids = append([]int64{}, patch.Subscription.UsableGroupIDs...)
		}
		out.Subscription.UsableGroupIDs = ids
	}
	if patch.Subscription.ResetType != "" {
		out.Subscription.ResetType = patch.Subscription.ResetType
	}
	if patch.Subscription.Concurrency != nil {
		value := *patch.Subscription.Concurrency
		out.Subscription.Concurrency = &value
	}
	if patch.Subscription.actualCostMultiplierSet || patch.Subscription.ActualCostMultiplier != nil {
		out.Subscription.actualCostMultiplierSet = true
		out.Subscription.ActualCostMultiplier = nil
		if patch.Subscription.ActualCostMultiplier != nil {
			value := *patch.Subscription.ActualCostMultiplier
			out.Subscription.ActualCostMultiplier = &value
		}
	}
	return out
}
