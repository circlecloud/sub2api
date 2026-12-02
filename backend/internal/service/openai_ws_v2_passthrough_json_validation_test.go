package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIWSJSONValidation_PassthroughRejectedFramePreservesAcceptedTurn(t *testing.T) {
	for _, terminal := range []string{"late", "already_completed", "racing", "missing"} {
		for _, rejection := range []string{"duplicate", "case_variant", "resource"} {
			resource := rejection == "resource"
			for _, msgType := range []coderws.MessageType{coderws.MessageText, coderws.MessageBinary} {
				name := terminal + "/" + msgType.String() + "/" + rejection
				t.Run(name, func(t *testing.T) {
					gin.SetMode(gin.TestMode)
					const budgetBytes = 1 << 20
					budget := httputil.NewBodyMemoryBudget(budgetBytes)
					ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), budget)
					defer release()
					cfg := passthroughLifecycleConfig()
					cfg.Gateway.OpenAIFirstOutputTimeoutSeconds = 5
					cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 5
					upstream := newStagedPassthroughConn()
					svc := newPassthroughLifecycleService(cfg, upstream)
					results := make(chan *OpenAIForwardResult, 4)
					hooks := &OpenAIWSIngressHooks{AfterTurn: func(_ int, result *OpenAIForwardResult, _ error) {
						if result != nil {
							results <- result
						}
					}}
					server, serverErr := startPassthroughHookRecordingServer(t, ctx, svc, passthroughLifecycleAccount(), hooks)
					defer server.Close()
					client := dialPassthroughLifecycleClient(t, server)
					defer func() { _ = client.CloseNow() }()
					require.Equal(t, "response.create", gjson.GetBytes(requirePassthroughUpstreamWrite(t, upstream, time.Second), "type").String())
					upstream.Send(`{"type":"response.created","response":{"id":"resp_accepted","model":"gpt-5.1"}}`)
					created, err := readPassthroughLifecycleFrame(t, client, time.Second)
					require.NoError(t, err)
					require.Equal(t, "response.created", gjson.GetBytes(created, "type").String())
					completed := `{"type":"response.completed","response":{"id":"resp_accepted","model":"gpt-5.1","usage":{"input_tokens":7,"output_tokens":3}}}`
					if terminal == "already_completed" {
						upstream.Send(completed)
						payload, err := readPassthroughLifecycleFrame(t, client, time.Second)
						require.NoError(t, err)
						require.Equal(t, "response.completed", gjson.GetBytes(payload, "type").String())
					}
					payload := `{"type":"session.update","session":{"model":"gpt-5.1","model":"gpt-5.1"}}`
					wantCause := errOpenAIWSConflictingRequestFields
					wantStatus := coderws.StatusPolicyViolation
					wantReason := `websocket request payload declares field "session.model" more than once`
					if rejection == "case_variant" {
						payload = `{"type":"session.update","session":{"model":"gpt-5.1","Model":"gpt-5.1"}}`
						wantReason = `websocket request payload declares field "session.Model" more than once`
					}
					if resource {
						require.NoError(t, httputil.ReserveRequestBodyMemory(ctx, budgetBytes-(64<<10)))
						payload = `{"type":"session.update","session":{"model":"gpt-5.1"}}`
						wantCause = httputil.ErrRequestBodyMemoryBudget
						wantStatus = coderws.StatusTryAgainLater
						wantReason = "websocket JSON validation resources exhausted"
					}
					started := time.Now()
					writeCtx, cancelWrite := context.WithTimeout(context.Background(), time.Second)
					err = client.Write(writeCtx, msgType, []byte(payload))
					cancelWrite()
					require.NoError(t, err)
					if terminal == "racing" {
						upstream.Send(completed)
					}
					var readErr error
					for range 3 {
						_, readErr = readPassthroughLifecycleFrame(t, client, time.Second)
						if readErr != nil {
							break
						}
					}
					var closeErr coderws.CloseError
					require.ErrorAs(t, readErr, &closeErr)
					require.Equal(t, wantStatus, closeErr.Code)
					require.Equal(t, wantReason, closeErr.Reason)
					if terminal == "late" {
						// Keep terminal unavailable through the close/cancel race. A
						// bounded drain must leave the accepted upstream turn readable.
						select {
						case <-upstream.closed:
							t.Fatal("accepted upstream turn closed before delayed terminal usage")
						case <-time.After(40 * time.Millisecond):
						}
						upstream.Send(completed)
					}
					select {
					case err := <-serverErr:
						require.ErrorIs(t, err, wantCause)
						var serviceClose *OpenAIWSClientCloseError
						require.ErrorAs(t, err, &serviceClose)
						require.Equal(t, wantStatus, serviceClose.StatusCode())
					case <-time.After(3 * time.Second):
						t.Fatal("JSON rejection did not release the relay within its bounded drain")
					}
					require.Empty(t, upstream.writes, "the rejected frame must not reach upstream")
					if terminal == "missing" {
						require.Empty(t, results)
					} else {
						require.Len(t, results, 1, "accepted-turn usage must be settled exactly once")
						result := <-results
						require.Equal(t, "resp_accepted", result.RequestID)
						require.Equal(t, 7, result.Usage.InputTokens)
						require.Equal(t, 3, result.Usage.OutputTokens)
					}
					if terminal == "already_completed" {
						require.Less(t, time.Since(started), time.Second, "a settled connection must not wait for an upstream drain")
					}
					select {
					case <-upstream.closed:
					default:
						t.Fatal("upstream connection was not released")
					}
					if resource {
						httputil.ReleaseRequestBodyMemory(ctx, budgetBytes-(64<<10))
					}
					require.NoError(t, httputil.ReserveRequestBodyMemory(ctx, budgetBytes), "JSON validation must release all per-frame decoder reservations")
				})
			}
		}
	}
}
