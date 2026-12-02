//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type intelligenceProbeReadFailure struct {
	err    error
	onRead func()
}

func (r intelligenceProbeReadFailure) Read([]byte) (int, error) {
	if r.onRead != nil {
		r.onRead()
	}
	return 0, r.err
}

func TestIntelligenceProbeStreamFailuresContinueSlotsAndUsage(t *testing.T) {
	const engine = IntelligenceEngineLMDetector
	for _, retryable := range []bool{false, true} {
		mode := "not_retryable"
		readErr := errors.New("fixture stream failure")
		wantRequests := intelligenceSamples
		if retryable {
			mode, readErr = "retryable", io.ErrUnexpectedEOF
		}
		t.Run(engine+"/"+mode, func(t *testing.T) {
			svc, _, target := lmTestFixture(t)
			defer svc.Stop()
			var calls atomic.Int32
			svc.tests.httpUpstream = &intelligenceConcurrentHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				calls.Add(1)
				response := newJSONResponse(200, "")
				prefix := "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":2,\"output_tokens\":3,\"total_tokens\":5}}}\n\n"
				response.Body = io.NopCloser(io.MultiReader(strings.NewReader(prefix), intelligenceProbeReadFailure{err: readErr}))
				return response, nil
			}}
			task := newIntelligenceTask(target.Account.ID, target.Rule.Model, "manual")
			round := intelligenceDetector(engine).NewRound(target, time.Now(), uuid.NewString())
			result := svc.tests.executeIntelligenceProbe(context.Background(), target.Account, target.Target.Model, target.Rule, task.emit, nil, intelligenceSampleBudget{initial: time.Second, extended: time.Second}, round)
			require.EqualValues(t, wantRequests, calls.Load())
			require.Equal(t, "stream_error", result.reason())
			for _, sample := range task.copy().Samples {
				if sample.Status == "failed" {
					require.Equal(t, "stream_error", sample.Reason)
				}
			}
			usage := IntelligenceUsage{InputTokens: int64(2 * wantRequests), OutputTokens: int64(3 * wantRequests), TotalTokens: int64(5 * wantRequests)}
			require.NotNil(t, result.LMDetector)
			require.Equal(t, usage, result.LMDetector.Usage)
			require.Equal(t, wantRequests, result.LMDetector.Execution.Requests)
			require.Equal(t, intelligenceSamples, result.LMDetector.Execution.CompletedSamples)
			require.Zero(t, result.LMDetector.Analysis.ValidSamples)
			require.Len(t, result.LMDetector.Samples, intelligenceSamples)
			for index := 1; index < len(result.LMDetector.Samples); index++ {
				require.NotEqual(t, result.LMDetector.Samples[index-1].Prompt, result.LMDetector.Samples[index].Prompt)
			}
		})
	}
}

func TestIntelligenceProbeParentCancellationPriority(t *testing.T) {
	const engine = IntelligenceEngineLMDetector
	for _, tc := range []struct {
		reason string
		cause  error
	}{
		{"cancelled", errIntelligenceCancelled},
		{"service_stopped", errIntelligenceServiceStopped},
		{"timeout", context.DeadlineExceeded},
		{"lease_lost", errIntelligenceRouteLeaseLost},
		{"lease_check_failed", errIntelligenceRouteLeaseCheck},
	} {
		for _, mode := range []string{"response", "transport", "read", "wrapped_read", "upstream_event_read", "upstream_event_wrapped_read", "upstream_status_read", "upstream_status_wrapped_read"} {
			t.Run(engine+"/"+tc.reason+"/"+mode, func(t *testing.T) {
				svc, _, target := lmTestFixture(t)
				defer svc.Stop()
				ctx, cancel := context.WithCancelCause(context.Background())
				defer cancel(nil)
				var calls atomic.Int32
				svc.tests.httpUpstream = &intelligenceConcurrentHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					calls.Add(1)
					if strings.Contains(mode, "read") {
						readErr := context.Canceled
						if strings.Contains(mode, "wrapped") {
							readErr = errors.Join(errors.New("fixture read failed"), readErr)
						}
						response := newJSONResponse(200, "")
						prefix := ""
						if strings.HasPrefix(mode, "upstream_event") {
							prefix = "event: response.cancelled\ndata: {}\n\n"
						} else if strings.HasPrefix(mode, "upstream_status") {
							prefix = "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"cancelled\"}}\n\n"
						}
						response.Body = io.NopCloser(io.MultiReader(strings.NewReader(prefix), intelligenceProbeReadFailure{err: readErr, onRead: func() { cancel(tc.cause) }}))
						return response, nil
					}
					cancel(tc.cause)
					if mode == "transport" {
						return nil, context.Canceled
					}
					return newJSONResponse(200, "data: {\"type\":\"response.cancelled\"}\n\n"), nil
				}}
				task := newIntelligenceTask(target.Account.ID, target.Rule.Model, "manual")
				round := intelligenceDetector(engine).NewRound(target, time.Now(), uuid.NewString())
				result := svc.tests.executeIntelligenceProbe(ctx, target.Account, target.Target.Model, target.Rule, task.emit, nil, intelligenceSampleBudget{initial: time.Second, extended: time.Second}, round)
				require.EqualValues(t, 1, calls.Load())
				require.Equal(t, tc.reason, result.reason())
				require.Equal(t, tc.reason, task.copy().Samples[0].Reason)
				require.NotNil(t, result.LMDetector)
				require.Len(t, result.LMDetector.Samples, 1)
				require.Equal(t, tc.reason, result.LMDetector.Samples[0].Reason)
				require.Equal(t, "interrupted", result.LMDetector.Samples[0].Completion)
			})
		}
	}
}

func TestIntelligenceDoesNotAdoptLegacyTaskOrCancellation(t *testing.T) {
	svc, _, target := intelligenceManualFixture(t)
	ctx := context.Background()
	id := uuid.NewString()
	legacyKey := "openai:intelligence:task:" + id
	raw, err := json.Marshal(IntelligenceTaskSnapshot{TaskID: id, AccountID: target.Target.AccountID, Status: "running", UpstreamModel: target.Target.Model})
	require.NoError(t, err)
	require.NoError(t, svc.store.client.Set(ctx, legacyKey, raw, time.Hour).Err())
	task, err := svc.IntelligenceTask(ctx, target.Target.AccountID, id)
	require.ErrorIs(t, err, ErrIntelligenceTaskNotFound)
	require.Nil(t, task)
	require.ErrorIs(t, svc.CancelIntelligenceTask(ctx, target.Target.AccountID, id), ErrIntelligenceTaskNotFound)
	cancelCount, err := svc.store.client.Exists(ctx, legacyKey+":cancel").Result()
	require.NoError(t, err)
	require.Zero(t, cancelCount)
}
