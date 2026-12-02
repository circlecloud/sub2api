package securityaudit

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type fakeLegacyEngine struct {
	decision *LegacyDecision
	err      error
	calls    atomic.Int64
}

func (f *fakeLegacyEngine) Check(context.Context, Request) (*LegacyDecision, error) {
	f.calls.Add(1)
	return f.decision, f.err
}

type fakePromptEngine struct {
	mode      Mode
	decision  *PromptDecision
	err       error
	enqueues  atomic.Int64
	evaluates atomic.Int64
}

func (f *fakePromptEngine) EffectiveMode() Mode { return f.mode }
func (f *fakePromptEngine) Enqueue(context.Context, Request) error {
	f.enqueues.Add(1)
	return f.err
}
func (f *fakePromptEngine) Evaluate(context.Context, Request) (*PromptDecision, error) {
	f.evaluates.Add(1)
	return f.decision, f.err
}

type capturedLegacyEngine struct {
	request Request
}

func (e *capturedLegacyEngine) Check(_ context.Context, req Request) (*LegacyDecision, error) {
	e.request = req.Clone()
	return &LegacyDecision{Allowed: true, StatusCode: http.StatusOK, Action: "allow"}, nil
}

type capturedPromptEngine struct {
	mode    Mode
	request Request
}

func (e *capturedPromptEngine) EffectiveMode() Mode { return e.mode }
func (e *capturedPromptEngine) Enqueue(_ context.Context, req Request) error {
	e.request = req.Clone()
	return nil
}
func (e *capturedPromptEngine) Evaluate(_ context.Context, req Request) (*PromptDecision, error) {
	e.request = req.Clone()
	return &PromptDecision{Kind: DecisionAllow, AllowNextStage: true}, nil
}

type fakeLegacyModerationService struct {
	inputs []service.ContentModerationCheckInput
}

func (s *fakeLegacyModerationService) Check(_ context.Context, input service.ContentModerationCheckInput) (*service.ContentModerationDecision, error) {
	input.Body = append([]byte(nil), input.Body...)
	s.inputs = append(s.inputs, input)
	return &service.ContentModerationDecision{Allowed: true, Action: service.ContentModerationActionAllow}, nil
}

func TestCoordinatorModesAndPriority(t *testing.T) {
	tests := []struct {
		name           string
		mode           Mode
		legacy         *LegacyDecision
		prompt         *PromptDecision
		promptErr      error
		wantKind       DecisionKind
		wantCode       string
		wantEnqueue    int64
		wantEvaluation int64
	}{
		{name: "off", mode: ModeOff, wantKind: DecisionAllow},
		{name: "async only enqueues", mode: ModeAsync, wantKind: DecisionAllow, wantEnqueue: 1},
		{name: "prompt block", mode: ModeBlocking, prompt: &PromptDecision{Kind: DecisionBlock}, wantKind: DecisionBlock, wantCode: ErrorCodeBlocked, wantEvaluation: 1},
		{name: "prompt unavailable", mode: ModeBlocking, promptErr: errors.New("down"), wantKind: DecisionUnavailable, wantCode: ErrorCodeUnavailable, wantEvaluation: 1},
		{name: "legacy wins both block", mode: ModeBlocking,
			legacy: &LegacyDecision{Blocked: true, StatusCode: http.StatusForbidden, ErrorCode: "content_policy_violation", Message: "legacy"},
			prompt: &PromptDecision{Kind: DecisionBlock}, wantKind: DecisionBlock, wantCode: "content_policy_violation", wantEvaluation: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			legacy := &fakeLegacyEngine{decision: tt.legacy}
			prompt := &fakePromptEngine{mode: tt.mode, decision: tt.prompt, err: tt.promptErr}
			decision := NewCoordinator(legacy, prompt).Check(context.Background(), Request{Body: []byte(`{}`)})
			require.Equal(t, tt.wantKind, decision.Kind)
			require.Equal(t, tt.wantCode, decision.ErrorCode)
			require.Equal(t, int64(1), legacy.calls.Load())
			require.Equal(t, tt.wantEnqueue, prompt.enqueues.Load())
			require.Equal(t, tt.wantEvaluation, prompt.evaluates.Load())
		})
	}
}

func TestCoordinatorDoesNotMutateRequestBody(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":"hello"}]}`)
	original := append([]byte(nil), body...)
	prompt := &fakePromptEngine{mode: ModeAsync}
	decision := NewCoordinator(&fakeLegacyEngine{}, prompt).Check(context.Background(), Request{Body: body})
	require.True(t, decision.AllowNextStage)
	require.Equal(t, original, body)
}

func TestRequestCloneDeepCopiesLegacyModerationBody(t *testing.T) {
	groupID := int64(7)
	request := Request{
		GroupID: &groupID,
		Body: []byte(`{"prompt":"prompt only"}`),
		LegacyModerationBody: []byte(`{"prompt":"prompt only","images":[{"image_url":"data:image/png;base64,IMAGE_CANARY"}]}`),
	}

	cloned := request.Clone()
	cloned.Body[0] = '['
	cloned.LegacyModerationBody[0] = '['
	*cloned.GroupID = 99

	require.Equal(t, byte('{'), request.Body[0])
	require.Equal(t, byte('{'), request.LegacyModerationBody[0])
	require.Equal(t, int64(7), *request.GroupID)
}

func TestCoordinatorSeparatesLegacyModerationBodyFromPromptEngine(t *testing.T) {
	const imageCanary = "OPENAI_WEB_IMAGE_CANARY_BASE64"
	for _, mode := range []Mode{ModeAsync, ModeBlocking} {
		t.Run(string(mode), func(t *testing.T) {
			legacy := &capturedLegacyEngine{}
			prompt := &capturedPromptEngine{mode: mode}
			request := Request{
				Protocol: service.ContentModerationProtocolOpenAIWebTask,
				Body: []byte(`{"prompt":"prompt only"}`),
				LegacyModerationBody: []byte(`{"prompt":"prompt only","images":[{"image_url":"data:image/png;base64,` + imageCanary + `"}]}`),
			}

			decision := NewCoordinator(legacy, prompt).Check(context.Background(), request)

			require.True(t, decision.AllowNextStage)
			require.Contains(t, string(legacy.request.LegacyModerationBody), imageCanary)
			require.JSONEq(t, `{"prompt":"prompt only"}`, string(legacy.request.Body))
			require.Empty(t, prompt.request.LegacyModerationBody)
			require.JSONEq(t, `{"prompt":"prompt only"}`, string(prompt.request.Body))
			require.NotContains(t, string(prompt.request.Body), imageCanary)
		})
	}
}

func TestLegacyModerationAdapterPrefersDedicatedBodyAndFallsBackToPromptBody(t *testing.T) {
	moderation := &fakeLegacyModerationService{}
	adapter := &LegacyModerationAdapter{service: moderation}
	promptBody := []byte(`{"prompt":"prompt only"}`)
	legacyBody := []byte(`{"prompt":"prompt only","images":[{"image_url":"data:image/png;base64,IMAGE"}]}`)

	_, err := adapter.Check(context.Background(), Request{Body: promptBody, LegacyModerationBody: legacyBody})
	require.NoError(t, err)
	_, err = adapter.Check(context.Background(), Request{Body: promptBody})
	require.NoError(t, err)

	require.Len(t, moderation.inputs, 2)
	require.Equal(t, legacyBody, moderation.inputs[0].Body)
	require.Equal(t, promptBody, moderation.inputs[1].Body)
}

func TestCoordinatorBlockingPriorityCoversBothEngineDecisionMatrix(t *testing.T) {
	legacyCases := []struct {
		name     string
		decision *LegacyDecision
	}{
		{name: "allow", decision: &LegacyDecision{Allowed: true, StatusCode: http.StatusOK, Action: "allow"}},
		{name: "flag", decision: &LegacyDecision{Allowed: true, Flagged: true, StatusCode: http.StatusOK, Action: "flag"}},
		{name: "block", decision: &LegacyDecision{Blocked: true, StatusCode: http.StatusForbidden, ErrorCode: "legacy_exact_code", Message: "legacy exact message", Action: "block"}},
	}
	promptCases := []struct {
		name     string
		decision *PromptDecision
		wantKind DecisionKind
		wantCode string
	}{
		{name: "allow", decision: &PromptDecision{Kind: DecisionAllow, AllowNextStage: true}, wantKind: DecisionAllow},
		{name: "flag", decision: &PromptDecision{Kind: DecisionFlag, AllowNextStage: true}, wantKind: DecisionFlag},
		{name: "block", decision: &PromptDecision{Kind: DecisionBlock}, wantKind: DecisionBlock, wantCode: ErrorCodeBlocked},
		{name: "unavailable", decision: &PromptDecision{Kind: DecisionUnavailable, ErrorCode: ErrorCodeUnavailable}, wantKind: DecisionUnavailable, wantCode: ErrorCodeUnavailable},
		{name: "invalid", decision: &PromptDecision{Kind: DecisionInvalid, ErrorCode: ErrorCodeInvalidResponse}, wantKind: DecisionInvalid, wantCode: ErrorCodeInvalidResponse},
	}

	for _, legacyCase := range legacyCases {
		for _, promptCase := range promptCases {
			t.Run(fmt.Sprintf("legacy_%s_prompt_%s", legacyCase.name, promptCase.name), func(t *testing.T) {
				legacy := &fakeLegacyEngine{decision: legacyCase.decision}
				prompt := &fakePromptEngine{mode: ModeBlocking, decision: promptCase.decision}
				decision := NewCoordinator(legacy, prompt).Check(context.Background(), Request{})

				require.Same(t, legacyCase.decision, decision.Legacy)
				require.Same(t, promptCase.decision, decision.Prompt)
				require.Equal(t, int64(1), legacy.calls.Load())
				require.Equal(t, int64(1), prompt.evaluates.Load())
				if legacyCase.name == "block" {
					require.Equal(t, DecisionBlock, decision.Kind)
					require.Equal(t, "legacy_exact_code", decision.ErrorCode)
					require.Equal(t, "legacy exact message", decision.ClientMessage)
					require.False(t, decision.AllowNextStage)
					return
				}
				require.Equal(t, promptCase.wantKind, decision.Kind)
				require.Equal(t, promptCase.wantCode, decision.ErrorCode)
				require.Equal(t, promptCase.decision.AllowNextStage, decision.AllowNextStage)
			})
		}
	}
}

func TestCoordinatorPreservesIndependentEngineFactsAndMapsOnlyGatewayOutcome(t *testing.T) {
	legacyDecision := &LegacyDecision{
		Allowed: true, Flagged: true, Message: "legacy finding", StatusCode: http.StatusAccepted,
		ErrorCode: "legacy_observation", Action: "legacy_action",
	}
	promptResult := &NormalizedResult{
		Decision: EventCritical, RiskLevel: RiskCritical, Action: ActionBlock,
		Categories: []string{"pii"}, ScannerScores: map[string]float64{"pii": 1},
	}
	promptDecision := &PromptDecision{Kind: DecisionBlock, Result: promptResult}
	decision := NewCoordinator(
		&fakeLegacyEngine{decision: legacyDecision},
		&fakePromptEngine{mode: ModeBlocking, decision: promptDecision},
	).Check(context.Background(), Request{})

	require.Same(t, legacyDecision, decision.Legacy)
	require.Same(t, promptDecision, decision.Prompt)
	require.Same(t, promptResult, decision.Prompt.Result)
	require.Equal(t, "legacy finding", decision.Legacy.Message)
	require.Equal(t, []string{"pii"}, decision.Prompt.Result.Categories)
	require.Equal(t, ErrorCodeBlocked, decision.ErrorCode)
}

func TestCoordinatorAsyncEnqueueFailuresNeverChangeResponseOrDownstreamDispatch(t *testing.T) {
	for _, enqueueErr := range []error{ErrQueueFull, ErrQueueAdmissionBusy, errors.New("redis unavailable"), errors.New("publish failed")} {
		prompt := &fakePromptEngine{mode: ModeAsync, err: enqueueErr}
		decision := NewCoordinator(&fakeLegacyEngine{decision: &LegacyDecision{Allowed: true}}, prompt).Check(context.Background(), Request{})
		downstreamDispatches := 0
		status := http.StatusOK
		responseBody := "unchanged-upstream-response"
		if decision.AllowNextStage {
			downstreamDispatches++
		} else {
			status = decision.HTTPStatus
			responseBody = decision.ClientMessage
		}
		require.Equal(t, http.StatusOK, status)
		require.Equal(t, "unchanged-upstream-response", responseBody)
		require.Equal(t, 1, downstreamDispatches)
		require.Equal(t, int64(1), prompt.enqueues.Load())
		require.Zero(t, prompt.evaluates.Load())
	}
}
