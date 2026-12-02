package antigravityide

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

var ErrInvalidPlanIdentity = errors.New("inconsistent IDE request identity")

type agentIdentity struct {
	conversation  string
	trajectory    string
	lastStep      uint64
	requestIndex  uint64
	requestParsed bool
}

func mergePlanIdentity(values ...string) (string, error) {
	result := ""
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if result != "" && result != value {
			return "", ErrInvalidPlanIdentity
		}
		result = value
	}
	return result, nil
}

func agentIdentityFromPlan(plan V1InternalPlan) (agentIdentity, error) {
	var identity agentIdentity
	var requestConversation, requestTrajectory string
	var requestStep uint64
	stepKnown, indexKnown := false, false
	requestID := strings.TrimSpace(plan.RequestID)
	if strings.HasPrefix(requestID, "agent/") {
		fields := strings.Split(requestID, "/")
		if len(fields) != 5 || fields[1] == "" || fields[3] == "" {
			return identity, ErrInvalidPlanIdentity
		}
		stamp, stampErr := strconv.ParseInt(fields[2], 10, 64)
		step, stepErr := strconv.ParseUint(fields[4], 10, 64)
		if stampErr != nil || stamp <= 0 || stepErr != nil || step == 0 {
			return identity, ErrInvalidPlanIdentity
		}
		requestConversation, requestTrajectory, requestStep = fields[1], fields[3], step
		identity.requestParsed = true
		identity.lastStep = step - 1
		stepKnown = true
	}
	labelTrajectory := ""
	if labelRequest := strings.TrimSpace(plan.Labels["request_id"]); labelRequest != "" {
		separator := strings.LastIndexByte(labelRequest, '-')
		if separator <= 0 {
			return identity, ErrInvalidPlanIdentity
		}
		index, err := strconv.ParseUint(labelRequest[separator+1:], 10, 64)
		if err != nil {
			return identity, ErrInvalidPlanIdentity
		}
		labelTrajectory = labelRequest[:separator]
		identity.requestIndex = index
		indexKnown = true
	}
	var err error
	identity.conversation, err = mergePlanIdentity(plan.ConversationID, requestConversation, plan.Labels["cascade_id"], plan.Labels["root_cascade_id"])
	if err != nil {
		return identity, err
	}
	identity.trajectory, err = mergePlanIdentity(plan.TrajectoryID, requestTrajectory, plan.Labels["trajectory_id"], labelTrajectory)
	if err != nil {
		return identity, err
	}
	if last := strings.TrimSpace(plan.Labels["last_step_index"]); last != "" {
		step, err := strconv.ParseUint(last, 10, 64)
		if err != nil || step == ^uint64(0) || (identity.requestParsed && requestStep-1 != step) {
			return identity, ErrInvalidPlanIdentity
		}
		identity.lastStep = step
		stepKnown = true
	}
	// The root-agent wire uses step 2*N+1, last_step_index 2*N, and
	// labels.request_id "<trajectory>-N" for the same request index N.
	if stepKnown && identity.lastStep%2 != 0 {
		return identity, ErrInvalidPlanIdentity
	}
	if indexKnown {
		if identity.requestIndex > ^uint64(0)/2 || (stepKnown && identity.requestIndex != identity.lastStep/2) {
			return identity, ErrInvalidPlanIdentity
		}
		if !stepKnown {
			identity.lastStep = 2 * identity.requestIndex
		}
	} else if stepKnown {
		identity.requestIndex = identity.lastStep / 2
	}
	return identity, nil
}

func validatePlanIdentity(plan V1InternalPlan) error {
	if plan.normalizationErr != nil {
		return plan.normalizationErr
	}
	if plan.Intent != "" && plan.Intent != IntentAgent {
		return nil
	}
	if plan.RequestType != "" && plan.RequestType != "agent" {
		return nil
	}
	_, err := agentIdentityFromPlan(plan)
	return err
}

func normalizeAgentPlanIdentity(plan V1InternalPlan) V1InternalPlan {
	identity, err := agentIdentityFromPlan(plan)
	if err != nil {
		plan.normalizationErr = err
		return plan
	}
	if identity.conversation == "" {
		identity.conversation = newUUIDString()
	}
	if identity.trajectory == "" {
		identity.trajectory = newUUIDString()
	}
	plan.ConversationID = identity.conversation
	plan.TrajectoryID = identity.trajectory
	if plan.RequestID == "" {
		plan.RequestID = fmt.Sprintf("agent/%s/%d/%s/%d", identity.conversation, time.Now().UnixMilli(), identity.trajectory, identity.lastStep+1)
	}
	labels := LabelsForTrajectory(plan.Model, TrajectoryLabels{Cascade: identity.conversation, Trajectory: identity.trajectory, RequestIndex: identity.requestIndex, LastStep: identity.lastStep, LastExecution: plan.Labels["last_execution_id"]})
	for key, value := range plan.Labels {
		if strings.TrimSpace(value) != "" {
			labels[key] = value
		}
	}
	plan.Labels = labels
	return plan
}

// NormalizePlanChecked is the explicit error-returning variant. NormalizePlan
// retains its original convenience signature; encoders surface the same error.
func NormalizePlanChecked(plan V1InternalPlan) (V1InternalPlan, error) {
	plan = NormalizePlan(plan)
	return plan, plan.normalizationErr
}
