package dto

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestRedactAccountManagedExtraIntelligenceCooldown(t *testing.T) {
	limits := map[string]any{
		"openai:intelligence:scope": map[string]any{"reason": "private-evidence"},
		"gpt-5.4":                   map[string]any{"reason": "manual"},
	}
	extra := map[string]any{"model_rate_limits": limits, "other": true}
	redacted := redactAccountManagedExtra(extra)
	visible := redacted["model_rate_limits"].(map[string]any)
	require.NotContains(t, visible, "openai:intelligence:scope")
	require.Equal(t, limits["gpt-5.4"], visible["gpt-5.4"])
	require.True(t, redacted["other"].(bool))
	require.Contains(t, limits, "openai:intelligence:scope", "redaction must not mutate scheduler state")
}

func TestAccountIntelligenceCooldownDTOContract(t *testing.T) {
	until := time.Now().UTC().Add(time.Hour)
	account := &service.Account{ID: 42, Extra: map[string]any{"model_rate_limits": map[string]any{
		"openai:intelligence:private-scope": map[string]any{
			"reason":              service.IntelligenceDegradedCooldownReason,
			"evidence_key":        "private-evidence-key",
			"evidence_checked_at": "private-checked-at",
			"evidence_round_id":   "private-round-id",
		},
		"openai:intelligence:legacy-scope": map[string]any{"reason": "openai:intelligence:openai:intelligence:result:v2:private-legacy"},
		"gpt-5.4":                          map[string]any{"reason": "429"},
	}}}
	projected := AccountFromServiceShallow(account)
	projected.IntelligenceStatus = &service.IntelligenceStatus{Models: []service.IntelligenceModel{
		{RequestModel: "alias", Model: "upstream", SchedulingState: "blocked", Blocked: true, CooldownUntil: &until, CooldownReason: service.IntelligenceDegradedCooldownReason, LinkedSources: []service.IntelligenceLinkedSource{{GroupID: "blocked-group", RequestModel: "source", UpstreamModel: "source-upstream", IsMember: true, SchedulingState: "blocked", Blocked: true, CooldownUntil: &until, CooldownReason: service.IntelligenceDegradedCooldownReason}}},
		{RequestModel: "recovered", Model: "other", SchedulingState: "normal", LinkedSources: []service.IntelligenceLinkedSource{{GroupID: "normal-group", RequestModel: "source", UpstreamModel: "source-upstream", IsMember: true, SchedulingState: "normal"}}},
		{RequestModel: "observed", Model: "observed", SchedulingState: "observation", LinkedSources: []service.IntelligenceLinkedSource{{GroupID: "observation-group", RequestModel: "source", UpstreamModel: "source-upstream", IsMember: true, SchedulingState: "observation"}}},
		{RequestModel: "archived", Model: "archived", SchedulingState: "unknown", LinkedSources: []service.IntelligenceLinkedSource{{GroupID: "unknown-group", RequestModel: "source", UpstreamModel: "source-upstream", IsMember: true, SchedulingState: "unknown"}}},
	}}
	raw, err := json.Marshal(projected)
	require.NoError(t, err)
	for _, private := range []string{"private-scope", "legacy-scope", "private-evidence-key", "private-checked-at", "private-round-id", "private-legacy", "evidence_key", "evidence_checked_at", "evidence_round_id"} {
		require.NotContains(t, string(raw), private)
	}
	var decoded struct {
		IntelligenceStatus struct {
			Models []map[string]any `json:"models"`
		} `json:"intelligence_status"`
		Extra map[string]any `json:"extra"`
	}
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Equal(t, service.IntelligenceDegradedCooldownReason, decoded.IntelligenceStatus.Models[0]["cooldown_reason"])
	require.NotContains(t, decoded.IntelligenceStatus.Models[1], "cooldown_reason")
	for i, state := range []string{"blocked", "normal", "observation", "unknown"} {
		model := decoded.IntelligenceStatus.Models[i]
		require.Equal(t, state, model["scheduling_state"])
		require.Equal(t, state == "blocked", model["blocked"])
		source := model["linked_sources"].([]any)[0].(map[string]any)
		require.Equal(t, state, source["scheduling_state"])
		require.Equal(t, state == "blocked", source["blocked"])
	}
	require.Contains(t, decoded.Extra["model_rate_limits"], "gpt-5.4")
}
