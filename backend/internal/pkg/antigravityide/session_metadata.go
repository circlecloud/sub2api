// Adapted from narrafork-unified-gateway internal/antigravity/agcore/session_metadata.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"strconv"
	"strings"
)

// LabelsForRequest derives model facts from the same table as request encoding.
// Trace coordinates are supplied by the channel's per-user conversation store;
// no values from another user's capture are copied into a new request.
//
// used_claude_conservative IS a family flag, contrary to what this comment used
// to claim. The earlier "official constant false (16/16)" reading came from a
// capture set that contained only Gemini requests, so it could not distinguish
// "this family does not set it" from "this key never moves". AGCAP-20260920-B
// captured an official claude-opus-4-6-thinking request carrying
// used_claude=true / used_claude_conservative=true / used_non_gemini_model=true,
// with Gemini requests in the same run still all false. buildRequestLabels now
// derives it from the same claude-* predicate as used_claude.
//
// This helper only produces the model/trajectory keys. Production agent
// requests use LabelsForTrajectory, which adds the cascade/request keys the
// 2026-11 client sends.
func LabelsForRequest(model, trajectory string, lastStep uint64) map[string]string {
	labels := buildRequestLabels(model, trajectory)
	labels["last_step_index"] = strconv.FormatUint(lastStep, 10)
	return labels
}

// TrajectoryLabels are the per-request trace coordinates of one agent request.
type TrajectoryLabels struct {
	// Cascade is the conversation uuid: requestId segment 2. The captured
	// client sends it as both cascade_id and root_cascade_id.
	Cascade    string
	Trajectory string
	// RequestIndex is the 0-based index of this request within the trajectory;
	// labels.request_id is "<trajectory>-<RequestIndex>".
	RequestIndex uint64
	// LastStep is labels.last_step_index; the matching requestId step is
	// LastStep+1.
	LastStep uint64
	// LastExecution is the previous request's execution uuid. Empty on the
	// first request of a trajectory, where the key is absent.
	LastExecution string
}

// LabelsForTrajectory builds the full agent labels of the 2026-11 client
// (AGCAP-20261102-A, 10/10 agent requests):
//
//	cascade_id / root_cascade_id  requestId segment 2 (same uuid, top-level cascade)
//	request_id                    "<trajectory_id>-<n>", n = 0,1,2,… per trajectory
//	last_execution_id             uuid; absent on the first request (3/3), present after (7/7)
//	last_step_index               0/2/4/6 alongside requestId step 1/3/5/7
//
// plus the model/trajectory keys of LabelsForRequest. An empty Cascade omits
// the cascade keys rather than inventing a value.
func LabelsForTrajectory(model string, t TrajectoryLabels) map[string]string {
	labels := LabelsForRequest(model, t.Trajectory, t.LastStep)
	if cascade := strings.TrimSpace(t.Cascade); cascade != "" {
		labels["cascade_id"] = cascade
		labels["root_cascade_id"] = cascade
	}
	if strings.TrimSpace(t.Trajectory) != "" {
		labels["request_id"] = t.Trajectory + "-" + strconv.FormatUint(t.RequestIndex, 10)
	}
	if exec := strings.TrimSpace(t.LastExecution); exec != "" {
		labels["last_execution_id"] = exec
	}
	return labels
}

// RelabelForModel returns a copy of labels with the model-derived keys
// (used_claude, used_claude_conservative, used_non_gemini_model, model_enum)
// recomputed for model, keeping every trace key (trajectory/cascade/request/
// execution/step) untouched. Use it when the physical model is only known after
// credential selection: rebuilding from scratch would silently drop the trace
// keys the session store allocated. A non-empty modelEnum (live registry)
// overrides the shipped table; an unknown model drops model_enum rather than
// keeping one that belongs to a different model.
func RelabelForModel(labels map[string]string, model, modelEnum string) map[string]string {
	out := cloneStringMap(labels)
	if out == nil {
		out = map[string]string{}
	}
	fresh := buildRequestLabels(model, out["trajectory_id"])
	for _, key := range []string{"used_claude", "used_claude_conservative", "used_non_gemini_model"} {
		out[key] = fresh[key]
	}
	if _, ok := out["last_step_index"]; !ok {
		out["last_step_index"] = fresh["last_step_index"]
	}
	if _, ok := out["trajectory_id"]; !ok {
		out["trajectory_id"] = fresh["trajectory_id"]
	}
	if enum := strings.TrimSpace(modelEnum); enum != "" {
		out["model_enum"] = enum
	} else if enum, ok := fresh["model_enum"]; ok {
		out["model_enum"] = enum
	} else {
		delete(out, "model_enum")
	}
	return out
}
