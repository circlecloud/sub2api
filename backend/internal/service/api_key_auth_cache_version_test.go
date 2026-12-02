package service

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/domain"
)

func TestAPIKeyService_RejectsV10AuthSnapshotWithoutModelAllowlist(t *testing.T) {
	groupID := int64(9)
	svc := &APIKeyService{}

	apiKey, ok, err := svc.applyAuthCacheEntry("k-legacy-models-list", &APIKeyAuthCacheEntry{
		Snapshot: &APIKeyAuthSnapshot{
			Version:  10,
			APIKeyID: 1,
			UserID:   2,
			GroupID:  &groupID,
			Status:   StatusActive,
			User: APIKeyAuthUserSnapshot{
				ID:          2,
				Status:      StatusActive,
				Role:        RoleUser,
				Balance:     10,
				Concurrency: 3,
			},
			Group: &APIKeyAuthGroupSnapshot{
				ID:               groupID,
				Name:             "openai",
				Platform:         PlatformOpenAI,
				Status:           StatusActive,
				SubscriptionType: SubscriptionTypeStandard,
				RateMultiplier:   1,
			},
		},
	})

	if err != nil {
		t.Fatalf("expected stale snapshot to be ignored without error, got %v", err)
	}
	if ok {
		t.Fatalf("expected v10 auth snapshot to be rejected after model_allowlist was added")
	}
	if apiKey != nil {
		t.Fatalf("expected no API key from stale snapshot, got %#v", apiKey)
	}
}

func TestAPIKeyService_RejectsV15AuthSnapshotWithoutReasoningEffortPolicy(t *testing.T) {
	svc := &APIKeyService{}

	apiKey, ok, err := svc.applyAuthCacheEntry("k-legacy-reasoning-mappings", &APIKeyAuthCacheEntry{
		Snapshot: &APIKeyAuthSnapshot{Version: 15},
	})

	if err != nil {
		t.Fatalf("expected stale snapshot to be ignored without error, got %v", err)
	}
	if ok {
		t.Fatal("expected v15 auth snapshot to be rejected after reasoning effort policy was added")
	}
	if apiKey != nil {
		t.Fatalf("expected no API key from stale snapshot, got %#v", apiKey)
	}
}

func TestAPIKeyService_RejectsV16AuthSnapshotsMissingCombinedSchema(t *testing.T) {
	tests := []struct {
		name     string
		cacheKey string
		snapshot *APIKeyAuthSnapshot
	}{
		{
			name:     "reasoning policy without multi-group routing",
			cacheKey: "k-v16-reasoning-only",
			snapshot: &APIKeyAuthSnapshot{
				Version: 16,
				Group: &APIKeyAuthGroupSnapshot{
					MaxReasoningEffort: "medium",
					ReasoningEffortMappings: []ReasoningEffortMapping{
						{From: "high", To: "medium"},
					},
				},
			},
		},
		{
			name:     "multi-group routing without reasoning policy",
			cacheKey: "k-v16-routing-only",
			snapshot: &APIKeyAuthSnapshot{
				Version: 16,
				GroupRoute: &APIKeyAuthGroupRouteSnapshot{
					GroupIDs: []int64{7, 9},
					Groups: []APIKeyAuthGroupSnapshot{
						{ID: 7},
						{ID: 9},
					},
				},
			},
		},
	}

	svc := &APIKeyService{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apiKey, ok, err := svc.applyAuthCacheEntry(tt.cacheKey, &APIKeyAuthCacheEntry{Snapshot: tt.snapshot})
			if err != nil {
				t.Fatalf("expected stale snapshot to be ignored without error, got %v", err)
			}
			if ok {
				t.Fatal("expected incompatible v16 auth snapshot to be rejected by v20 schema")
			}
			if apiKey != nil {
				t.Fatalf("expected no API key from stale snapshot, got %#v", apiKey)
			}
		})
	}
}

func TestAPIKeyService_AuthSnapshotSchemaVersionIncludesUsableGroups(t *testing.T) {
	if apiKeyAuthSnapshotVersion != 36 {
		t.Fatalf("expected auth snapshot schema v36 with Ultra Fast, API key request limits, model allowlist and shared group snapshots, got v%d", apiKeyAuthSnapshotVersion)
	}

	limit := 0
	apiKey, used, err := (&APIKeyService{}).applyAuthCacheEntry("k-v35", &APIKeyAuthCacheEntry{
		Snapshot: &APIKeyAuthSnapshot{
			Version: 35, ModelAllowlist: &APIKeyModelAllowlist{Models: []string{}},
			ConcurrencyLimit: &limit, RPMLimit: &limit,
		},
	})
	if err != nil || used || apiKey != nil {
		t.Fatalf("expected pre-merge v35 snapshot to be rejected, got key=%#v used=%v err=%v", apiKey, used, err)
	}
}

func TestAPIKeyService_RejectsV27AuthSnapshotWithoutSubscriptionActualCostMultiplier(t *testing.T) {
	svc := &APIKeyService{}

	apiKey, ok, err := svc.applyAuthCacheEntry("k-v27-without-subscription-actual-cost-multiplier", &APIKeyAuthCacheEntry{
		Snapshot: &APIKeyAuthSnapshot{Version: 27},
	})

	if err != nil {
		t.Fatalf("expected stale snapshot to be ignored without error, got %v", err)
	}
	if ok {
		t.Fatal("expected v27 auth snapshot to be rejected after subscription actual-cost multiplier was added")
	}
	if apiKey != nil {
		t.Fatalf("expected no API key from stale snapshot, got %#v", apiKey)
	}
}

func TestAPIKeyService_RejectsV18AuthSnapshotWithoutSubscriptionConcurrency(t *testing.T) {
	svc := &APIKeyService{}

	apiKey, ok, err := svc.applyAuthCacheEntry("k-v18-without-subscription-concurrency", &APIKeyAuthCacheEntry{
		Snapshot: &APIKeyAuthSnapshot{Version: 18},
	})

	if err != nil {
		t.Fatalf("expected stale snapshot to be ignored without error, got %v", err)
	}
	if ok {
		t.Fatal("expected incompatible v18 auth snapshot to be rejected by v20 schema")
	}
	if apiKey != nil {
		t.Fatalf("expected no API key from stale snapshot, got %#v", apiKey)
	}
}

func TestAPIKeyAuthGroupSnapshotMissingResetTypeDefaultsToRequest(t *testing.T) {
	group := groupFromAuthSnapshot(&APIKeyAuthGroupSnapshot{ID: 7, SubscriptionConcurrency: 3})
	if group.SubscriptionResetType() != domain.SubscriptionResetTypeRequest {
		t.Fatalf("expected missing reset type to default to request, got %q", group.SubscriptionResetType())
	}
	if group.SubscriptionConcurrencyValue() != 3 {
		t.Fatalf("expected concurrency fallback 3, got %d", group.SubscriptionConcurrencyValue())
	}
}

func TestAPIKeyAuthGroupSnapshot_SubscriptionConcurrencyJSONZeroValueCompatible(t *testing.T) {
	var legacy APIKeyAuthGroupSnapshot
	if err := json.Unmarshal([]byte(`{"id":7,"subscription_type":"subscription"}`), &legacy); err != nil {
		t.Fatalf("unmarshal legacy group snapshot: %v", err)
	}
	if legacy.SubscriptionConcurrency != 0 {
		t.Fatalf("expected missing subscription_concurrency to default to zero, got %d", legacy.SubscriptionConcurrency)
	}

	payload, err := json.Marshal(APIKeyAuthGroupSnapshot{ID: 7})
	if err != nil {
		t.Fatalf("marshal zero-value group snapshot: %v", err)
	}
	var encoded map[string]any
	if err := json.Unmarshal(payload, &encoded); err != nil {
		t.Fatalf("decode zero-value group snapshot: %v", err)
	}
	value, ok := encoded["subscription_concurrency"]
	if !ok || value != float64(0) {
		t.Fatalf("expected explicit zero subscription_concurrency in JSON, got %#v", encoded["subscription_concurrency"])
	}
}
