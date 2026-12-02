package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// A linked group references the source's native evidence; members never acquire
// a verdict by comparing the source's samples with their own fingerprints.
type intelligenceLinkedGroup struct {
	ID      string
	Source  string
	Members []string
}

type IntelligenceLinkedSource struct {
	GroupID                string                    `json:"group_id"`
	RequestModel           string                    `json:"request_model"`
	UpstreamModel          string                    `json:"upstream_model"`
	IsMember               bool                      `json:"is_member"`
	SchedulingState        string                    `json:"scheduling_state"`
	Blocked                bool                      `json:"blocked"`
	CooldownUntil          *time.Time                `json:"cooldown_until,omitempty"`
	CooldownReason         string                    `json:"cooldown_reason,omitempty"`
	PausedReason           string                    `json:"paused_reason,omitempty"`
	Latest                 *LMDetectorResult         `json:"latest,omitempty"`
	LatestAttempt          *LMDetectorResult         `json:"latest_attempt,omitempty"`
	LatestAvailable        bool                      `json:"latest_available"`
	LatestAttemptAvailable bool                      `json:"latest_attempt_available"`
	Period                 *IntelligenceLinkedPeriod `json:"period,omitempty"`
}

func normalizeIntelligenceLinkedRules(c *OpenAIIntelligenceDetectionConfig) error {
	if len(c.LinkedModelRules) > 20 {
		return fmt.Errorf("intelligence detection accepts at most 20 linked_model_rules")
	}
	ids, members := map[string]bool{}, map[string]bool{}
	for i := range c.LinkedModelRules {
		r := &c.LinkedModelRules[i]
		r.ID = strings.TrimSpace(r.ID)
		if r.ID == "" || len(r.ID) > 128 || ids[r.ID] {
			return fmt.Errorf("intelligence linked_model_rules %d: id is empty, duplicated or too long", i+1)
		}
		ids[r.ID] = true
		clean := make([]string, 0, len(r.RequestModels))
		for _, name := range r.RequestModels {
			name = strings.TrimSpace(name)
			if name == "" || len(name) > 256 {
				return fmt.Errorf("intelligence linked_model_rules %d: model is empty or too long", i+1)
			}
			if !slices.Contains(clean, name) {
				clean = append(clean, name)
			}
		}
		if len(clean) == 0 || len(clean) > 20 {
			return fmt.Errorf("intelligence linked_model_rules %d: request_models requires 1-20 models", i+1)
		}
		r.RequestModels = clean
		// Retain the legacy API field while sharing the source verdict across all members.
		r.BlockedRequestModels = slices.Clone(clean)
		for _, name := range r.RequestModels {
			if members[name] {
				return fmt.Errorf("intelligence linked_model_rules %d: request model %q appears in more than one group", i+1, name)
			}
			members[name] = true
		}
		if !slices.ContainsFunc(c.Rules, func(rule OpenAIIntelligenceDetectionRule) bool { return rule.Model == r.RequestModels[0] }) {
			return fmt.Errorf("intelligence linked_model_rules %d: first request model requires a detection rule", i+1)
		}
	}
	return nil
}

func intelligenceLinkedAccountAllowed(account *Account, cfg OpenAIIntelligenceDetectionConfig) bool {
	cfg = cfg.withLinkedModelRulesDefaults()
	if account != nil && account.IsOpenAISiwc() && ValidateOpenAISiwcInferenceAccount(account) != nil {
		return false
	}
	return account != nil && (!cfg.LinkedModelRulesOAuthOnly || account.IsOAuth())
}

func intelligenceLinkedAccountConfig(account *Account, cfg OpenAIIntelligenceDetectionConfig) OpenAIIntelligenceDetectionConfig {
	if !intelligenceLinkedAccountAllowed(account, cfg) {
		cfg.LinkedModelRules = nil
	}
	return cfg
}

func intelligenceLinkedGroups(cfg OpenAIIntelligenceDetectionConfig, supported []string) []intelligenceLinkedGroup {
	groups := make([]intelligenceLinkedGroup, 0, len(cfg.LinkedModelRules))
	for _, rule := range cfg.LinkedModelRules {
		if len(rule.RequestModels) == 0 {
			continue
		}
		g := intelligenceLinkedGroup{ID: rule.ID, Source: rule.RequestModels[0]}
		for _, model := range rule.RequestModels {
			if intelligenceSupportsModel(supported, model) {
				g.Members = append(g.Members, model)
			}
		}
		groups = append(groups, g)
	}
	return groups
}

func intelligenceLinkedRule(cfg OpenAIIntelligenceDetectionConfig, model string) *OpenAIIntelligenceLinkedModelRule {
	for i := range cfg.LinkedModelRules {
		if slices.Contains(cfg.LinkedModelRules[i].RequestModels, model) {
			return &cfg.LinkedModelRules[i]
		}
	}
	return nil
}

func intelligenceLinkedSourceTarget(targets []IntelligenceAccountTarget, cfg OpenAIIntelligenceDetectionConfig, model, upstream string) *IntelligenceAccountTarget {
	if len(targets) > 0 && targets[0].Account != nil {
		cfg = intelligenceLinkedAccountConfig(targets[0].Account, cfg)
	}
	if rule := intelligenceLinkedRule(cfg, model); rule != nil {
		for i := range targets {
			t := &targets[i]
			if t.linked != nil && t.linked.ID == rule.ID && slices.Contains(t.linked.Members, model) && t.Rule.Model == t.linked.Source && !t.RequireCompact {
				if !slices.Contains(t.linked.Members, t.linked.Source) {
					copy := *t
					copy.UnsupportedReason = "unsupported_model"
					return &copy
				}
				return t
			}
		}
		return nil
	}
	for i := range targets {
		t := &targets[i]
		if t.Rule.Model == model && !t.RequireCompact && (upstream == "" || t.Target.Model == upstream) {
			return t
		}
	}
	return nil
}

// A grouped source's native cooldown applies to every supported member.
func intelligenceTargetBlocksRequest(cfg OpenAIIntelligenceDetectionConfig, target IntelligenceAccountTarget, requested, actual string) bool {
	if target.linked != nil {
		return intelligenceLinkedAccountAllowed(target.Account, cfg) && !target.RequireCompact && target.Rule.Model == target.linked.Source && slices.Contains(target.linked.Members, target.linked.Source) && slices.Contains(target.linked.Members, requested) && target.Rule.ExpectedModelID != ""
	}
	return target.Target.Model == actual && intelligenceTargetApplies(cfg, target, requested)
}

// Each input is a restriction on the same request route; confirmed blocks win.
func mergeIntelligenceSchedulingState(current, incoming string) string {
	merged := "normal"
	for _, state := range []string{current, incoming} {
		switch state {
		case "blocked":
			return "blocked"
		case "normal":
		case "observation":
			if merged == "normal" {
				merged = "observation"
			}
		default:
			merged = "unknown"
		}
	}
	return merged
}

func projectIntelligenceLinkedSources(ctx context.Context, store *IntelligenceStore, accountID int64, status *IntelligenceStatus, cfg OpenAIIntelligenceDetectionConfig, targets []IntelligenceAccountTarget) {
	groups := intelligenceLinkedGroups(cfg, status.SupportedModels)
	// Sources retain their native projection while Models accumulates contributions.
	originals := slices.Clone(status.Models)
	for _, group := range groups {
		var target *IntelligenceAccountTarget
		var original *IntelligenceModel
		matches := 0
		for i := range targets {
			if targets[i].Rule.Model == group.Source && !targets[i].RequireCompact {
				target = &targets[i]
				matches++
			}
		}
		if matches != 1 || target.linked == nil || target.linked.ID != group.ID {
			target = nil
		}
		if target != nil {
			for i := range originals {
				m := &originals[i]
				if m.RequestModel == group.Source && !m.RequireCompact && m.EvidenceKey == lmResultKey(target.Target) {
					original = m
					break
				}
			}
		}
		source := IntelligenceLinkedSource{GroupID: group.ID, RequestModel: group.Source, SchedulingState: "unknown", PausedReason: "unsupported_model"}
		var periodErr error
		source.Period, periodErr = store.intelligenceLinkedPeriod(ctx, accountID, group.ID)
		if periodErr != nil {
			status.RuntimeAvailable = false
		}
		if source.Period != nil {
			source.Period.ConfigValid = target != nil && target.UnsupportedReason == "" && source.Period.identity == lmResultKey(target.Target)
		}
		if original != nil && target != nil && slices.Contains(group.Members, group.Source) {
			source.UpstreamModel = original.UpstreamModel
			source.Latest, source.LatestAttempt = original.Latest, original.LatestAttempt
			source.LatestAvailable, source.LatestAttemptAvailable = original.LatestAvailable, original.LatestAttemptAvailable
			source.PausedReason = original.PausedReason
			source.SchedulingState = original.SchedulingState
			source.Blocked = source.SchedulingState == "blocked"
			if source.Blocked {
				source.CooldownUntil, source.CooldownReason = original.CooldownUntil, original.CooldownReason
			}
			if target.Rule.EffectiveMode() == IntelligenceModeDisabled && target.UnsupportedReason == "" {
				source.PausedReason = "disabled"
			}
		}
		for _, name := range group.Members {
			upstream := name
			if len(targets) > 0 && targets[0].Account != nil {
				upstream = intelligenceUpstreamModel(targets[0].Account, name, false)
			}
			index := -1
			for i := range status.Models {
				m := &status.Models[i]
				if m.RequestModel == name && m.UpstreamModel == upstream && !m.RequireCompact && m.PausedReason != "configuration_changed" {
					index = i
					break
				}
			}
			if index < 0 {
				status.Models = append(status.Models, IntelligenceModel{Model: upstream, UpstreamModel: upstream, RequestModel: name, SchedulingState: "normal", LMHistory: []LMDetectorResult{}})
				index = len(status.Models) - 1
			}
			m := &status.Models[index]
			if slices.ContainsFunc(m.LinkedSources, func(s IntelligenceLinkedSource) bool { return s.GroupID == group.ID }) {
				continue
			}
			ref := source
			ref.IsMember = true
			m.LinkedSources = append(m.LinkedSources, ref)
			m.SchedulingState = mergeIntelligenceSchedulingState(m.SchedulingState, ref.SchedulingState)
			m.Blocked = m.SchedulingState == "blocked"
			if ref.Blocked && ref.CooldownUntil != nil && (m.CooldownUntil == nil || m.CooldownUntil.Before(*ref.CooldownUntil)) {
				m.CooldownUntil, m.CooldownReason = ref.CooldownUntil, ref.CooldownReason
			}
			if !m.Blocked {
				m.CooldownUntil, m.CooldownReason = nil, ""
			}
		}
	}
}
