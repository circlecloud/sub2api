package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	openaiwsv2 "github.com/Wei-Shaw/sub2api/internal/service/openai_ws_v2"
	coderws "github.com/coder/websocket"
	"github.com/tidwall/gjson"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestMarkOpenAIWSClientVisibleFailure_ResponseFailedNestedError(t *testing.T) {
	c, _ := gin.CreateTestContext(nil)
	markOpenAIWSClientVisibleFailure(c, "response.failed", []byte(`{"type":"response.failed","response":{"error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"too long","status_code":400}}}`))

	got, ok := GetOpsStreamError(c)
	require.True(t, ok)
	require.True(t, got.CountTowardsSLA)
	require.Equal(t, http.StatusBadRequest, got.IntendedStatus)
	require.Equal(t, "invalid_request_error", got.ErrType)
	require.Equal(t, "context_length_exceeded", got.Code)
	require.Equal(t, "too long", got.Message)
}

func TestMarkOpenAIWSClientVisibleFailure_ErrorAndSuccessBoundary(t *testing.T) {
	t.Run("error", func(t *testing.T) {
		c, _ := gin.CreateTestContext(nil)
		markOpenAIWSClientVisibleFailure(c, "error", []byte(`{"type":"error","error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"slow down"}}`))
		got, ok := GetOpsStreamError(c)
		require.True(t, ok)
		require.Equal(t, http.StatusTooManyRequests, got.IntendedStatus)
	})

	t.Run("completed does not mark", func(t *testing.T) {
		c, _ := gin.CreateTestContext(nil)
		markOpenAIWSClientVisibleFailure(c, "response.completed", []byte(`{"type":"response.completed"}`))
		_, ok := GetOpsStreamError(c)
		require.False(t, ok)
	})
}

func TestOpenAIWSPassthroughFailureTurnConcurrentContextUpdates(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	requestCtx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxkey.AccountID, int64(901)))
	defer cancel()
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil).WithContext(requestCtx)
	request := c.Request.Clone(c.Request.Context())
	SetOpenAIClientTransport(c, OpenAIClientTransportWS)
	BeginOpsStreamTurn(c, 7)
	SetOpsUpstreamModel(c, "first-model")
	SetOpsUpstreamError(c, http.StatusServiceUnavailable, "first attempt", "first detail")
	ruleService := &ErrorPassthroughService{}
	BindErrorPassthroughService(c, ruleService)
	proxyID := int64(61)
	event := &OpsUpstreamErrorEvent{ProxyID: &proxyID, Message: "first attempt", SkipMonitoring: true}
	c.Set(OpsUpstreamErrorsKey, []*OpsUpstreamErrorEvent{nil, event})

	started, stop, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		c.Set(OpsFirstByteLatencyMsKey, int64(0))
		close(started)
		for i := int64(1); ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			// Model the prior turn's AfterTurn latency/cyber updates while
			// the next admitted turn snapshots its failure attribution.
			SetOpsLatencyMs(c, OpsFirstByteLatencyMsKey, i)
			c.Set("cyber_policy_recorded", false)
			c.Set("unrelated_mutable_state", map[string]int64{"iteration": i})
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
	})
	<-started
	var turn *openAIWSPassthroughFailureTurn
	for i := 0; i < 128; i++ {
		turn = newOpenAIWSPassthroughFailureTurn(c, request)
		require.Equal(t, OpenAIClientTransportWS, GetOpenAIClientTransport(turn.ctx))
		require.Equal(t, 7, turn.ctx.GetInt(OpsStreamTurnKey))
		require.Equal(t, "first-model", turn.ctx.GetString(OpsUpstreamModelKey))
		require.Equal(t, http.StatusServiceUnavailable, turn.ctx.GetInt(OpsUpstreamStatusCodeKey))
		require.Equal(t, "first attempt", turn.ctx.GetString(OpsUpstreamErrorMessageKey))
		require.Equal(t, "first detail", turn.ctx.GetString(OpsUpstreamErrorDetailKey))
		require.True(t, currentOpsFailureSkipMonitoring(turn.ctx))
		require.Same(t, ruleService, getBoundErrorPassthroughService(turn.ctx))
		_, exists := turn.ctx.Get("unrelated_mutable_state")
		require.False(t, exists)
	}

	// Published attempt evidence is immutable during admission. Mutating the
	// source afterwards must not alter the independent failure-turn snapshot.
	event.Message = "later attempt"
	proxyID = 62
	BeginOpsStreamTurn(c, 8)
	SetOpsUpstreamModel(c, "second-model")
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	turn.record(c, []byte(`{"type":"response.failed","response":{"error":{"type":"invalid_request_error","code":"bad_argument","message":"original","status_code":400}}}`), http.Header{"X-Request-Id": {"req_first"}}, nil)
	failures := GetOpsStreamErrors(c)
	require.Len(t, failures, 1)
	failure := failures[0]
	require.Equal(t, 7, failure.Turn)
	require.EqualValues(t, 901, failure.AccountID)
	require.Equal(t, "first-model", failure.UpstreamModel)
	require.True(t, failure.SkipMonitoring)
	require.Equal(t, http.StatusBadRequest, failure.UpstreamStatus)
	require.Contains(t, failure.UpstreamDetail, "req_first")
	require.Len(t, failure.UpstreamErrors, 2)
	require.Nil(t, failure.UpstreamErrors[0])
	require.Equal(t, "first attempt", failure.UpstreamErrors[1].Message)
	require.NotNil(t, failure.UpstreamErrors[1].ProxyID)
	require.EqualValues(t, 61, *failure.UpstreamErrors[1].ProxyID)
	cancel()
	require.ErrorIs(t, turn.ctx.Request.Context().Err(), context.Canceled)
}

func TestOpenAIWSPassthroughFailureTurnKeepsPreexistingTurnFailure(t *testing.T) {
	c, _ := gin.CreateTestContext(nil)
	SetOpenAIClientTransport(c, OpenAIClientTransportWS)
	BeginOpsStreamTurn(c, 2)
	SetOpsUpstreamModel(c, "current-model")
	proxyID := int64(61)
	event := &OpsUpstreamErrorEvent{ProxyID: &proxyID, Message: "original attempt"}
	original := OpsStreamError{
		ErrType: "invalid_request_error", Code: "original_failure", Message: "original message",
		IntendedStatus: http.StatusBadRequest, CountTowardsSLA: true, Turn: 2,
		SkipMonitoring: true, AccountID: 901, UpstreamModel: "original-model",
		UpstreamStatus: http.StatusBadRequest, UpstreamMessage: "original upstream", UpstreamDetail: "original detail",
		UpstreamErrors: []*OpsUpstreamErrorEvent{nil, event},
	}
	history := []OpsStreamError{{Turn: 1, Code: "prior_turn"}, original}
	c.Set(OpsStreamErrorKey, original)
	c.Set(OpsStreamErrorsKey, history)
	turn := newOpenAIWSPassthroughFailureTurn(c, c.Request)

	// Both the selected failure and its historical entry own their nested
	// evidence, even if the source is updated after admission.
	history[0].Code = "updated_prior_turn"
	proxyID = 62
	event.Message = "updated attempt"
	turn.record(c, []byte(`{"type":"error","error":{"code":"later_failure","message":"later message","status_code":503}}`), nil, nil)
	_, _, recorded := turn.output()
	require.True(t, recorded)
	selected, exists := GetOpsStreamError(turn.ctx)
	require.True(t, exists)
	snapshots := GetOpsStreamErrors(turn.ctx)
	require.Len(t, snapshots, 2)
	require.Equal(t, 1, snapshots[0].Turn)
	require.Equal(t, "prior_turn", snapshots[0].Code)
	require.Equal(t, 2, snapshots[1].Turn)
	for _, failure := range []OpsStreamError{selected, snapshots[1]} {
		require.Equal(t, "original_failure", failure.Code)
		require.Equal(t, "invalid_request_error", failure.ErrType)
		require.Equal(t, "original message", failure.Message)
		require.Equal(t, http.StatusBadRequest, failure.IntendedStatus)
		require.True(t, failure.CountTowardsSLA)
		require.True(t, failure.SkipMonitoring)
		require.EqualValues(t, 901, failure.AccountID)
		require.Equal(t, "original-model", failure.UpstreamModel)
		require.Equal(t, http.StatusBadRequest, failure.UpstreamStatus)
		require.Equal(t, "original upstream", failure.UpstreamMessage)
		require.Equal(t, "original detail", failure.UpstreamDetail)
		require.Len(t, failure.UpstreamErrors, 2)
		require.Nil(t, failure.UpstreamErrors[0])
		require.Equal(t, "original attempt", failure.UpstreamErrors[1].Message)
		require.NotNil(t, failure.UpstreamErrors[1].ProxyID)
		require.EqualValues(t, 61, *failure.UpstreamErrors[1].ProxyID)
	}
	failures := GetOpsStreamErrors(c)
	require.Len(t, failures, 2)
	require.Equal(t, "original_failure", failures[1].Code)
}

func TestOpenAIWSFinalFailureBeforeDeliveryAndTurnSnapshot(t *testing.T) {
	c, _ := gin.CreateTestContext(nil)
	SetOpenAIClientTransport(c, OpenAIClientTransportWS)
	BeginOpsStreamTurn(c, 1)
	SetOpsUpstreamModel(c, "first-model")
	turn := newOpenAIWSPassthroughFailureTurn(c, c.Request)
	body := []byte(`{"type":"error","request_id":"req_one","error":{"type":"invalid_request_error","code":"bad_argument","message":"original"}}`)
	turn.record(c, body, http.Header{"X-Request-Id": {"req_upstream"}}, nil)
	body[0] = ' '
	failures := GetOpsStreamErrors(c)
	require.Len(t, failures, 1)
	require.Equal(t, 1, failures[0].Turn)
	require.Equal(t, "bad_argument", failures[0].Code)
	require.Contains(t, failures[0].UpstreamDetail, "req_upstream")
	_, delivered, recorded := turn.output()
	require.True(t, recorded)
	require.False(t, delivered, "Ops must not depend on write success")

	BeginOpsStreamTurn(c, 2)
	SetOpsUpstreamModel(c, "second-model")
	turn.record(c, nil, nil, wrapOpenAIWSIngressTurnError("read_upstream", io.EOF, true))
	require.Len(t, GetOpsStreamErrors(c), 1, "EOF must not replace the original turn failure")
	second := newOpenAIWSPassthroughFailureTurn(c, c.Request)
	c.Set(OpsSkipPassthroughKey, true)
	second.record(c, []byte(`{"type":"response.failed","response":{"error":{"code":"second_error","message":"second"}}}`), nil, nil)
	failures = GetOpsStreamErrors(c)
	require.Len(t, failures, 2)
	require.Equal(t, "first-model", failures[0].UpstreamModel)
	require.Equal(t, 2, failures[1].Turn)
	require.True(t, failures[1].SkipMonitoring)
}

func TestOpenAIWSFinalFailureClientFirstDrain(t *testing.T) {
	c, _ := gin.CreateTestContext(nil)
	SetOpenAIClientTransport(c, OpenAIClientTransportWS)
	BeginOpsStreamTurn(c, 1)
	turn := newOpenAIWSPassthroughFailureTurn(c, c.Request)
	client, upstream := newStagedPassthroughConn(), newStagedPassthroughConn()
	client.Fail(io.EOF)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	observed := make(chan struct{})
	result, err := openaiwsv2.Relay(ctx, client, upstream, []byte(`{"type":"response.create"}`), openaiwsv2.RelayOptions{
		FirstMessageSent: true,
		BeforeRelayCancel: func(exit openaiwsv2.RelayExit) {
			if exit.Stage != "read_client" {
				return
			}
			upstream.Send(`{"type":"response.failed","response":{"id":"resp_drain","error":{"code":"drain_original","message":"late real error"}}}`)
			// Hold the callback until the upstream reader observes the error.
			// Publishing drop only after this callback would leak an error frame.
			select {
			case <-observed:
			case <-ctx.Done():
			}
		},
		BeforeWriteClient: func(_ coderws.MessageType, body []byte, _ bool) error {
			turn.record(c, body, nil, nil)
			close(observed)
			return nil
		},
	})
	require.Nil(t, err)
	require.EqualValues(t, 1, result.DroppedDownstreamFrames)
	require.Empty(t, client.writes)
	failures := GetOpsStreamErrors(c)
	require.Len(t, failures, 1)
	require.Equal(t, 1, failures[0].Turn)
	require.Equal(t, "drain_original", failures[0].Code)
}

func TestOpenAIWSFinalFailureLateSnapshotKeepsOriginalTurn(t *testing.T) {
	c, _ := gin.CreateTestContext(nil)
	SetOpenAIClientTransport(c, OpenAIClientTransportWS)
	BeginOpsStreamTurn(c, 1)
	SetOpsUpstreamModel(c, "first-model")
	first := newOpenAIWSPassthroughFailureTurn(c, c.Request)
	BeginOpsStreamTurn(c, 2)
	SetOpsUpstreamModel(c, "second-model")
	second := newOpenAIWSPassthroughFailureTurn(c, c.Request)
	second.record(c, []byte(`{"type":"error","error":{"code":"second"}}`), nil, nil)
	first.record(c, []byte(`{"type":"error","error":{"code":"first"}}`), nil, nil)
	first.record(c, nil, nil, wrapOpenAIWSIngressTurnError("read_upstream", io.EOF, true))
	failures := GetOpsStreamErrors(c)
	require.Len(t, failures, 2)
	require.Equal(t, 2, failures[0].Turn)
	require.Equal(t, 1, failures[1].Turn)
	require.Equal(t, "first-model", failures[1].UpstreamModel)
	require.Equal(t, "first", failures[1].Code)
}

func TestOpenAIWSFinalErrorSourceAttribution(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		want   bool
		status int
	}{
		{"empty_handshake", &openAIWSDialError{StatusCode: 403, ResponseHeaders: http.Header{"X-Request-Id": {"req_empty"}}, Err: errors.New("bad handshake")}, true, 403},
		{"upstream_eof", wrapOpenAIWSIngressTurnError("read_upstream", io.EOF, true), true, 502},
		{"upstream_close", wrapOpenAIWSIngressTurnError("read_upstream", coderws.CloseError{Code: 1013, Reason: "unavailable"}, true), true, 502},
		{"local_billing", NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "billing denied", errors.New("insufficient balance")), false, 0},
		{"local_policy_wrapped", wrapOpenAIWSIngressTurnError("read_client", NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "model denied", nil), true), false, 0},
		{"write_client", wrapOpenAIWSIngressTurnError("write_client", io.EOF, true), false, 0},
		{"cancel", wrapOpenAIWSIngressTurnError("read_upstream", context.Canceled, true), false, 0},
		{"lease_lost", ErrOpenAIWSIngressLeaseLost, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(nil)
			require.Equal(t, tc.want, RecordOpenAIWSFinalUpstreamError(c, tc.err))
			failure, exists := GetOpsStreamError(c)
			require.Equal(t, tc.want, exists)
			if tc.want {
				require.Equal(t, tc.status, failure.UpstreamStatus)
				if tc.name == "upstream_close" {
					require.EqualValues(t, 1013, gjson.Get(failure.UpstreamDetail, "ws_close_code").Int())
				}
			}
		})
	}
}

func TestOpenAIWSFinalCredentialFailureAttribution(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  *UpstreamFailoverError
		want bool
	}{
		{"upstream_rejection", newOpenAIUpstreamFailoverError(401, nil, []byte(`{"error":{"code":"deactivated_workspace","message":"invalid credential"}}`), "invalid credential", false), true},
		{"local_credentials", &UpstreamFailoverError{Stage: GatewayFailureStageAccountAuth, StatusCode: 401, ResponseBody: []byte(`{"error":{"message":"local credential store failure"}}`)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(nil)
			SetOpenAIClientTransport(c, OpenAIClientTransportWS)
			BeginOpsStreamTurn(c, 1)
			require.True(t, tc.err.IsCredentialFailure())
			require.Equal(t, tc.want, RecordOpenAIWSFinalUpstreamError(c, tc.err))
			require.Equal(t, tc.want, RecordOpenAIWSFinalUpstreamError(c, tc.err))
			if tc.want {
				require.Len(t, GetOpsStreamErrors(c), 1)
			} else {
				require.Empty(t, GetOpsStreamErrors(c))
			}
		})
	}
}

func TestOpenAIWSDiagnosticSecretRedaction(t *testing.T) {
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJwcml2YXRlIn0.signature_secret"
	for _, tc := range []struct {
		name, text string
		secrets    []string
	}{
		{"jwt", `{"error":{"message":"rejected ` + jwt + `"}}`, []string{jwt, "signature_secret"}},
		{"cookie_header", "Cookie: session=cookie_private; other=second_private\r\nSet-Cookie: sid=third_private; HttpOnly", []string{"cookie_private", "second_private", "third_private"}},
		{"nested_authorization", `{"error":{"headers":{"Authorization":"Basic nested_private","Cookie":"session=cookie_private; other=second_private"}}}`, []string{"nested_private", "cookie_private", "second_private"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			detail := openAIWSFailureDetail("handshake", []byte(tc.text), http.Header{"X-Request-Id": {jwt}}, errors.New(tc.text))
			require.True(t, gjson.Valid(detail))
			for _, secret := range append(tc.secrets, jwt) {
				require.NotContains(t, detail, secret)
			}
		})
	}
}

func TestOpenAIWSHandshakeRealDialBoundedDiagnostics(t *testing.T) {
	for _, body := range []string{"", `<html>Authorization: Bearer private-token</html>`, `{"error":{"code":"denied","message":"` + strings.Repeat("x", 2048) + `"}}`} {
		t.Run(string(rune(len(body)+65)), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Request-Id", "req_handshake")
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, body)
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_, status, headers, err := newDefaultOpenAIWSClientDialer().Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil, "")
			require.Error(t, err)
			var handshake *openAIWSHandshakeError
			require.ErrorAs(t, err, &handshake)
			require.LessOrEqual(t, len(handshake.Body), 1024)
			mapped := &openAIWSDialError{StatusCode: status, ResponseHeaders: headers, ResponseBody: handshake.Body, Err: err}
			c, _ := gin.CreateTestContext(nil)
			require.True(t, RecordOpenAIWSFinalUpstreamError(c, mapped))
			failure, _ := GetOpsStreamError(c)
			require.Equal(t, 403, failure.UpstreamStatus)
			require.Contains(t, failure.UpstreamDetail, "req_handshake")
			require.NotContains(t, failure.UpstreamDetail, "private-token")
			require.False(t, gjson.Get(failure.UpstreamDetail, "body_truncated").Bool())
			if len(body) > 1024 {
				require.True(t, gjson.Get(failure.UpstreamDetail, "body_may_be_truncated").Bool())
			}
			code, message := OpenAIWSClientUpstreamError(mapped)
			require.Empty(t, code)
			require.Empty(t, message)
		})
	}
}

func TestSetOpsUpstreamModelStoresOnlyTrimmedModelSlug(t *testing.T) {
	c, _ := gin.CreateTestContext(nil)
	SetOpsUpstreamModel(c, "  gpt-5.6-sol  ")
	value, ok := c.Get(OpsUpstreamModelKey)
	require.True(t, ok)
	require.Equal(t, "gpt-5.6-sol", value)

	SetOpsUpstreamModel(c, "  ")
	value, ok = c.Get(OpsUpstreamModelKey)
	require.True(t, ok)
	require.Equal(t, "gpt-5.6-sol", value)

	ClearOpsUpstreamModel(c)
	value, ok = c.Get(OpsUpstreamModelKey)
	require.True(t, ok)
	require.Equal(t, "", value)
}
