package antigravityide

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestPartialAgentPlansRecoverConsistentIdentity(t *testing.T) {
	for _, test := range []struct {
		name string
		plan V1InternalPlan
	}{
		{"request-id", V1InternalPlan{RequestID: "agent/cascade/1730000000000/trajectory/7"}},
		{"labels", V1InternalPlan{Labels: map[string]string{"cascade_id": "cascade", "root_cascade_id": "cascade", "trajectory_id": "trajectory", "last_step_index": "6", "request_id": "trajectory-3", "custom": "retained"}}},
		{"last-step-only", V1InternalPlan{ConversationID: "cascade", Labels: map[string]string{"trajectory_id": "trajectory", "last_step_index": "6"}}},
		{"request-index-only", V1InternalPlan{ConversationID: "cascade", Labels: map[string]string{"request_id": "trajectory-3"}}},
		{"partial-fields", V1InternalPlan{ConversationID: "cascade", RequestID: "agent/cascade/1730000000000/trajectory/7", Labels: map[string]string{"custom": "retained"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			inputLabels := cloneStringMap(test.plan.Labels)
			plan, err := NormalizePlanChecked(test.plan)
			if err != nil {
				t.Fatal(err)
			}
			if plan.ConversationID != "cascade" || plan.TrajectoryID != "trajectory" || plan.Labels["cascade_id"] != "cascade" || plan.Labels["root_cascade_id"] != "cascade" || plan.Labels["trajectory_id"] != "trajectory" || plan.Labels["last_step_index"] != "6" || plan.Labels["request_id"] != "trajectory-3" {
				t.Fatalf("partial identity: %+v", plan)
			}
			if !strings.HasPrefix(plan.RequestID, "agent/cascade/") || !strings.HasSuffix(plan.RequestID, "/trajectory/7") {
				t.Fatalf("request identity: %s", plan.RequestID)
			}
			if !reflect.DeepEqual(plan, NormalizePlan(plan)) {
				t.Fatal("normalization is not idempotent")
			}
			if !reflect.DeepEqual(inputLabels, test.plan.Labels) {
				t.Fatal("caller labels mutated")
			}
		})
	}
}

func TestConflictingAgentPlansFailBeforeEncoding(t *testing.T) {
	base := V1InternalPlan{Model: "gemini-3.8-flash-high", Project: "project", RequestID: "agent/cascade/1730000000000/trajectory/7"}
	for _, change := range []func(*V1InternalPlan){
		func(plan *V1InternalPlan) { plan.ConversationID = "other" },
		func(plan *V1InternalPlan) { plan.TrajectoryID = "other" },
		func(plan *V1InternalPlan) { plan.Labels = map[string]string{"root_cascade_id": "other"} },
		func(plan *V1InternalPlan) { plan.Labels = map[string]string{"last_step_index": "5"} },
		func(plan *V1InternalPlan) { plan.Labels = map[string]string{"request_id": "other-3"} },
		func(plan *V1InternalPlan) { plan.Labels = map[string]string{"request_id": "trajectory-2"} },
		func(plan *V1InternalPlan) {
			plan.RequestID = ""
			plan.Labels = map[string]string{"trajectory_id": "trajectory", "last_step_index": "6", "request_id": "trajectory-2"}
		},
		func(plan *V1InternalPlan) { plan.RequestID = "agent/cascade/1730000000000/trajectory/6" },
		func(plan *V1InternalPlan) {
			plan.RequestID = ""
			plan.Labels = map[string]string{"request_id": "trajectory-18446744073709551615"}
		},
		func(plan *V1InternalPlan) { plan.RequestID = "agent/malformed" },
	} {
		plan := base
		change(&plan)
		if _, err := NormalizePlanChecked(plan); !errors.Is(err, ErrInvalidPlanIdentity) {
			t.Fatalf("identity conflict accepted: %+v %v", plan, err)
		}
		if _, err := EncodeMessages([]byte(`{"model":"gemini-3.8-flash-high","max_tokens":32768,"messages":[{"role":"user","content":"hello"}]}`), plan); !errors.Is(err, ErrInvalidPlanIdentity) {
			t.Fatalf("Messages conflict encoded: %v", err)
		}
		if _, err := EncodeGemini([]byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`), plan); !errors.Is(err, ErrInvalidPlanIdentity) {
			t.Fatalf("Gemini conflict encoded: %v", err)
		}
	}
}
