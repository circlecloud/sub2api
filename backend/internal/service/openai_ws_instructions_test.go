package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Record the bytes accepted by both pooled WS and raw passthrough transports.
// Responses are released by each test only after its upstream write is observed.
type openAIWSInstructionsConn struct {
	*stagedPassthroughConn
	failWrite int
	writeNo   int
}

func (c *openAIWSInstructionsConn) WriteJSON(ctx context.Context, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := c.WriteFrame(ctx, coderws.MessageText, payload); err != nil {
		return err
	}
	c.writeNo++
	if c.writeNo == c.failWrite {
		return fmt.Errorf("test upstream write failure")
	}
	return nil
}

func newOpenAIWSInstructionsService(mode string, upstream *openAIWSInstructionsConn) (*OpenAIGatewayService, *Account) {
	cfg := passthroughLifecycleConfig()
	cfg.Gateway.OpenAIWS.MaxConnsPerAccount = 1
	cfg.Gateway.OpenAIWS.MinIdlePerAccount = 0
	cfg.Gateway.OpenAIWS.MaxIdlePerAccount = 1
	cfg.Gateway.OpenAIWS.QueueLimitPerConn = 8
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 5
	cfg.Gateway.OpenAIWS.IngressInterTurnIdleTimeoutSeconds = 5
	account := passthroughLifecycleAccount()
	account.Extra["openai_apikey_responses_websockets_v2_mode"] = mode
	svc := newPassthroughLifecycleService(cfg, upstream.stagedPassthroughConn)
	svc.openaiWSPassthroughDialer = &stagedPassthroughDialer{conn: upstream}
	pool := newOpenAIWSConnPool(cfg)
	pool.setClientDialerForTest(&stagedPassthroughDialer{conn: upstream})
	svc.openaiWSPool = pool
	return svc, account
}

func writeOpenAIWSInstructionsFrame(t *testing.T, client *coderws.Conn, payload string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(payload)))
}

func completeOpenAIWSInstructionsTurn(t *testing.T, client *coderws.Conn, upstream *stagedPassthroughConn, turn int) {
	t.Helper()
	responseID := fmt.Sprintf("resp_instructions_%d", turn)
	upstream.Send(fmt.Sprintf(`{"type":"response.completed","response":{"id":%q,"status":"completed","usage":{"input_tokens":1,"output_tokens":1}}}`, responseID))
	event, err := readPassthroughLifecycleFrame(t, client, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, responseID, gjson.GetBytes(event, "response.id").String())
}

func requireOpenAIWSInstructionsPrefix(t *testing.T, payload []byte, instructions string, wantInput string) {
	t.Helper()
	require.False(t, gjson.GetBytes(payload, "instructions").Exists(), string(payload))
	require.Equal(t, "developer", gjson.GetBytes(payload, "input.0.role").String(), string(payload))
	require.Equal(t, instructions, gjson.GetBytes(payload, "input.0.content").String(), string(payload))
	items := gjson.GetBytes(payload, "input").Array()
	original := make([]json.RawMessage, 0, len(items)-1)
	for _, item := range items[1:] {
		original = append(original, json.RawMessage(item.Raw))
	}
	encoded, err := json.Marshal(original)
	require.NoError(t, err)
	require.JSONEq(t, wantInput, string(encoded))
}

func TestOpenAIWSInstructions_InitialAndFollowupWire(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, mode := range []string{OpenAIWSIngressModeCtxPool, OpenAIWSIngressModePassthrough} {
		t.Run(mode, func(t *testing.T) {
			controlCtx, cancel := context.WithCancelCause(context.Background())
			defer cancel(context.Canceled)
			upstream := &openAIWSInstructionsConn{stagedPassthroughConn: newStagedPassthroughConn()}
			svc, account := newOpenAIWSInstructionsService(mode, upstream)
			hooks := &OpenAIWSIngressHooks{MapRequestModel: func(_ int, model string) (string, error) {
				if model == "client-model" {
					return "gpt-6.2-sol", nil
				}
				return model, nil
			}}
			server, serverErr := startPassthroughLifecycleServerWithHooks(t, controlCtx, svc, account, func(*gin.Context) *OpenAIWSIngressHooks { return hooks })
			defer server.Close()
			originalInput := `[{"role":"developer","content":"existing"},{"role":"user","content":"hello"}]`
			first := `{"type":"response.create","model":"client-model","stream":false,"instructions":"follow rules","input":` + originalInput + `,"sequence":900719925474099312345}`
			client := dialPassthroughLifecycleClientWithPayload(t, server, first)
			defer func() { _ = client.CloseNow() }()
			wire := requirePassthroughUpstreamWrite(t, upstream.stagedPassthroughConn, 3*time.Second)
			require.Equal(t, "gpt-6.2-sol", gjson.GetBytes(wire, "model").String())
			require.Equal(t, "900719925474099312345", gjson.GetBytes(wire, "sequence").Raw)
			requireOpenAIWSInstructionsPrefix(t, wire, "follow rules", originalInput)
			completeOpenAIWSInstructionsTurn(t, client, upstream.stagedPassthroughConn, 1)

			writeOpenAIWSInstructionsFrame(t, client, `{"type":"response.create","stream":false,"instructions":"follow rules","input":"continue","previous_response_id":"resp_instructions_1"}`)
			wire = requirePassthroughUpstreamWrite(t, upstream.stagedPassthroughConn, 3*time.Second)
			require.Equal(t, "gpt-6.2-sol", gjson.GetBytes(wire, "model").String())
			require.Equal(t, "resp_instructions_1", gjson.GetBytes(wire, "previous_response_id").String())
			requireOpenAIWSInstructionsPrefix(t, wire, "follow rules", `[{"role":"user","content":"continue"}]`)
			completeOpenAIWSInstructionsTurn(t, client, upstream.stagedPassthroughConn, 2)

			writeOpenAIWSInstructionsFrame(t, client, `{"type":"response.create","model":"gpt-6.1","stream":false,"instructions":"old rules","input":[],"previous_response_id":"resp_instructions_2"}`)
			wire = requirePassthroughUpstreamWrite(t, upstream.stagedPassthroughConn, 3*time.Second)
			require.Equal(t, "gpt-6.1", gjson.GetBytes(wire, "model").String())
			require.Equal(t, "old rules", gjson.GetBytes(wire, "instructions").String())
			require.Empty(t, gjson.GetBytes(wire, "input").Array())
			completeOpenAIWSInstructionsTurn(t, client, upstream.stagedPassthroughConn, 3)
			require.NoError(t, client.Close(coderws.StatusNormalClosure, "done"))
			select {
			case err := <-serverErr:
				require.NoError(t, err)
			case <-time.After(3 * time.Second):
				t.Fatal("WS instructions session did not finish")
			}
		})
	}
}

func TestOpenAIWSInstructions_ConfiguredFirstAndFollowup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, mode := range []string{OpenAIWSIngressModeCtxPool, OpenAIWSIngressModePassthrough} {
		for _, tc := range []struct {
			name, model, raw string
			migrate          bool
		}{
			{"default astra", "gpt-6.2-astra", "", true},
			{"unselected variant", "gpt-6.2-foo", "", false},
			{"disabled sol", "gpt-6.2-sol", `[]`, false},
			{"custom selected", "custom", `["custom"]`, true},
			{"client alias only", "gpt-6.2-sol", `["public"]`, false},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				settings, _ := newOpenAIInstructionsSettingService(t, tc.raw)
				controlCtx, cancel := context.WithCancelCause(context.Background())
				defer cancel(context.Canceled)
				upstream := &openAIWSInstructionsConn{stagedPassthroughConn: newStagedPassthroughConn()}
				svc, account := newOpenAIWSInstructionsService(mode, upstream)
				svc.settingService = settings
				hooks := &OpenAIWSIngressHooks{MapRequestModel: func(_ int, model string) (string, error) {
					if model == "public" {
						return tc.model, nil
					}
					return model, nil
				}}
				server, serverErr := startPassthroughLifecycleServerWithHooks(t, controlCtx, svc, account, func(*gin.Context) *OpenAIWSIngressHooks { return hooks })
				defer server.Close()
				client := dialPassthroughLifecycleClientWithPayload(t, server, `{"type":"response.create","model":"public","instructions":"first","input":[]}`)
				defer func() { _ = client.CloseNow() }()
				for turn, instructions := range []string{"first", "second"} {
					if turn > 0 {
						writeOpenAIWSInstructionsFrame(t, client, `{"type":"response.create","instructions":"second","input":[],"previous_response_id":"resp_config_0"}`)
					}
					wire := requirePassthroughUpstreamWrite(t, upstream.stagedPassthroughConn, 3*time.Second)
					require.Equal(t, tc.model, gjson.GetBytes(wire, "model").String())
					if tc.migrate {
						requireOpenAIWSInstructionsPrefix(t, wire, instructions, `[]`)
					} else {
						require.Equal(t, instructions, gjson.GetBytes(wire, "instructions").String())
						require.Empty(t, gjson.GetBytes(wire, "input").Array())
					}
					if turn > 0 {
						require.Equal(t, "resp_config_0", gjson.GetBytes(wire, "previous_response_id").String())
					}
					echo := `"upstream"`
					wantEcho := "upstream"
					if tc.migrate {
						echo = "null"
						wantEcho = instructions
					}
					upstream.Send(fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_config_%d","status":"completed","instructions":%s,"usage":{"input_tokens":1,"output_tokens":1}}}`, turn, echo))
					event, err := readPassthroughLifecycleFrame(t, client, 3*time.Second)
					require.NoError(t, err)
					require.Equal(t, wantEcho, gjson.GetBytes(event, "response.instructions").String())
				}
				require.NoError(t, client.Close(coderws.StatusNormalClosure, "done"))
				select {
				case err := <-serverErr:
					require.NoError(t, err)
				case <-time.After(3 * time.Second):
					t.Fatal("configured WS session did not finish")
				}
			})
		}
	}
}

func TestOpenAIWSInstructions_NativeEchoIsScopedToAcceptedTurn(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, mode := range []string{OpenAIWSIngressModeCtxPool, OpenAIWSIngressModePassthrough} {
		t.Run(mode, func(t *testing.T) {
			controlCtx, cancel := context.WithCancelCause(context.Background())
			defer cancel(context.Canceled)
			upstream := &openAIWSInstructionsConn{stagedPassthroughConn: newStagedPassthroughConn()}
			svc, account := newOpenAIWSInstructionsService(mode, upstream)
			server, serverErr := startPassthroughLifecycleServer(t, controlCtx, svc, account)
			defer server.Close()
			client := dialPassthroughLifecycleClientWithPayload(t, server, `{"type":"response.create","model":"gpt-6.2-sol","instructions":"first\n rules","input":[]}`)
			defer func() { _ = client.CloseNow() }()
			wire := requirePassthroughUpstreamWrite(t, upstream.stagedPassthroughConn, 3*time.Second)
			requireOpenAIWSInstructionsPrefix(t, wire, "first\n rules", `[]`)
			readEvent := func() []byte {
				t.Helper()
				event, err := readPassthroughLifecycleFrame(t, client, 3*time.Second)
				require.NoError(t, err)
				return event
			}
			complete := func(turn int, upstreamInstructions, wantInstructions string) {
				t.Helper()
				upstream.Send(fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_echo_%d","instructions":%s,"status":"completed","usage":{"input_tokens":1,"output_tokens":1}}}`, turn, upstreamInstructions))
				event := readEvent()
				require.Equal(t, "response.completed", gjson.GetBytes(event, "type").String())
				require.Equal(t, wantInstructions, gjson.GetBytes(event, "response.instructions").String(), string(event))
			}

			upstream.Send(`{"type":"response.created","response":{"id":"resp_echo_1","instructions":null}}`)
			require.Equal(t, "first\n rules", gjson.GetBytes(readEvent(), "response.instructions").String())
			if mode == OpenAIWSIngressModePassthrough {
				control := `{"type":"session.update","session":{"model":"gpt-6.2-sol","instructions":"session rules"},"instructions":"control rules"}`
				writeOpenAIWSInstructionsFrame(t, client, control)
				wire = requirePassthroughUpstreamWrite(t, upstream.stagedPassthroughConn, 3*time.Second)
				require.JSONEq(t, control, string(wire))
			}
			controlEcho := `{"type":"session.updated","session":{"instructions":"session rules"},"response":{"instructions":null}}`
			upstream.Send(controlEcho)
			require.JSONEq(t, controlEcho, string(readEvent()), "non-Responses frames keep their upstream fields")
			complete(1, "null", "first\n rules")

			writeOpenAIWSInstructionsFrame(t, client, `{"type":"response.create","instructions":"second rules","input":[]}`)
			wire = requirePassthroughUpstreamWrite(t, upstream.stagedPassthroughConn, 3*time.Second)
			requireOpenAIWSInstructionsPrefix(t, wire, "second rules", `[]`)
			complete(2, "null", "second rules")

			writeOpenAIWSInstructionsFrame(t, client, `{"type":"response.create","input":[]}`)
			wire = requirePassthroughUpstreamWrite(t, upstream.stagedPassthroughConn, 3*time.Second)
			require.False(t, gjson.GetBytes(wire, "instructions").Exists())
			require.Empty(t, gjson.GetBytes(wire, "input").Array())
			complete(3, `"upstream session rules"`, "upstream session rules")

			writeOpenAIWSInstructionsFrame(t, client, `{"type":"response.create","model":"gpt-6.1","instructions":"legacy rules","input":[]}`)
			wire = requirePassthroughUpstreamWrite(t, upstream.stagedPassthroughConn, 3*time.Second)
			require.Equal(t, "legacy rules", gjson.GetBytes(wire, "instructions").String())
			complete(4, `"legacy upstream echo"`, "legacy upstream echo")
			require.NoError(t, client.Close(coderws.StatusNormalClosure, "done"))
			select {
			case err := <-serverErr:
				require.NoError(t, err)
			case <-time.After(3 * time.Second):
				t.Fatal("native WS echo session did not finish")
			}
		})
	}
}

func TestOpenAIWSInstructions_PassthroughSessionModelUpdates(t *testing.T) {
	gin.SetMode(gin.TestMode)
	controlCtx, cancel := context.WithCancelCause(context.Background())
	defer cancel(context.Canceled)
	upstream := &openAIWSInstructionsConn{stagedPassthroughConn: newStagedPassthroughConn()}
	svc, account := newOpenAIWSInstructionsService(OpenAIWSIngressModePassthrough, upstream)
	server, _ := startPassthroughLifecycleServer(t, controlCtx, svc, account)
	defer server.Close()
	client := dialPassthroughLifecycleClientWithPayload(t, server, `{"type":"response.create","model":"gpt-6.1","instructions":"first","input":[]}`)
	defer func() { _ = client.CloseNow() }()
	first := requirePassthroughUpstreamWrite(t, upstream.stagedPassthroughConn, 3*time.Second)
	require.Equal(t, "first", gjson.GetBytes(first, "instructions").String())
	completeOpenAIWSInstructionsTurn(t, client, upstream.stagedPassthroughConn, 1)

	for i, model := range []string{"gpt-6.2-sol", "gpt-6.1"} {
		update := fmt.Sprintf(`{"type":"session.update","session":{"model":%q,"instructions":"session rules"},"instructions":"control only","input":[]}`, model)
		writeOpenAIWSInstructionsFrame(t, client, update)
		wire := requirePassthroughUpstreamWrite(t, upstream.stagedPassthroughConn, 3*time.Second)
		require.JSONEq(t, update, string(wire), "session.update must remain a control frame")
		writeOpenAIWSInstructionsFrame(t, client, `{"type":"response.create","instructions":"next rules","input":[]}`)
		wire = requirePassthroughUpstreamWrite(t, upstream.stagedPassthroughConn, 3*time.Second)
		require.Equal(t, model, gjson.GetBytes(wire, "model").String())
		if i == 0 {
			requireOpenAIWSInstructionsPrefix(t, wire, "next rules", `[]`)
		} else {
			require.Equal(t, "next rules", gjson.GetBytes(wire, "instructions").String())
			require.Empty(t, gjson.GetBytes(wire, "input").Array())
		}
		completeOpenAIWSInstructionsTurn(t, client, upstream.stagedPassthroughConn, i+2)
	}
}

func TestOpenAIWSInstructions_ReconnectUsesOriginalPayload(t *testing.T) {
	gin.SetMode(gin.TestMode)
	controlCtx, cancel := context.WithCancelCause(context.Background())
	defer cancel(context.Canceled)
	first := &openAIWSInstructionsConn{stagedPassthroughConn: newStagedPassthroughConn(), failWrite: 2}
	second := &openAIWSInstructionsConn{stagedPassthroughConn: newStagedPassthroughConn()}
	svc, account := newOpenAIWSInstructionsService(OpenAIWSIngressModeCtxPool, first)
	dialer := &openAIWSQueueDialer{conns: []openAIWSClientConn{first, second}}
	svc.openaiWSPool.setClientDialerForTest(dialer)
	server, _ := startPassthroughLifecycleServer(t, controlCtx, svc, account)
	defer server.Close()
	client := dialPassthroughLifecycleClientWithPayload(t, server, `{"type":"response.create","model":"gpt-6.2-sol","instructions":"rules","input":[]}`)
	defer func() { _ = client.CloseNow() }()
	requireOpenAIWSInstructionsPrefix(t, requirePassthroughUpstreamWrite(t, first.stagedPassthroughConn, 3*time.Second), "rules", `[]`)
	completeOpenAIWSInstructionsTurn(t, client, first.stagedPassthroughConn, 1)
	writeOpenAIWSInstructionsFrame(t, client, `{"type":"response.create","instructions":"next rules","input":[{"role":"user","content":"continue"}]}`)
	failed := requirePassthroughUpstreamWrite(t, first.stagedPassthroughConn, 3*time.Second)
	retried := requirePassthroughUpstreamWrite(t, second.stagedPassthroughConn, 3*time.Second)
	for _, wire := range [][]byte{failed, retried} {
		requireOpenAIWSInstructionsPrefix(t, wire, "next rules", `[{"role":"user","content":"continue"}]`)
	}
	completeOpenAIWSInstructionsTurn(t, client, second.stagedPassthroughConn, 2)
	require.Equal(t, 2, dialer.DialCount())
}

func TestOpenAIWSInstructions_IndexedRejectionUsesWirePositions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	controlCtx, cancel := context.WithCancelCause(context.Background())
	defer cancel(context.Canceled)
	upstream := &openAIWSInstructionsConn{stagedPassthroughConn: newStagedPassthroughConn()}
	svc, account := newOpenAIWSInstructionsService(OpenAIWSIngressModeCtxPool, upstream)
	server, _ := startPassthroughLifecycleServer(t, controlCtx, svc, account)
	defer server.Close()
	originalInput := `[{"type":"message","role":"assistant","content":"prior","status":"completed"},{"type":"function_call","name":"lookup","call_id":"call_1","arguments":"{}","status":"completed"}]`
	client := dialPassthroughLifecycleClientWithPayload(t, server, `{"type":"response.create","model":"gpt-6.2-sol","instructions":"rules","input":`+originalInput+`}`)
	defer func() { _ = client.CloseNow() }()
	first := requirePassthroughUpstreamWrite(t, upstream.stagedPassthroughConn, 3*time.Second)
	requireOpenAIWSInstructionsPrefix(t, first, "rules", originalInput)
	upstream.Send(`{"type":"error","status":400,"error":{"type":"invalid_request_error","code":"invalid_parameter","param":"input[2].status","message":"Unsupported parameter: input[2].status"}}`)
	retried := requirePassthroughUpstreamWrite(t, upstream.stagedPassthroughConn, 3*time.Second)
	requireOpenAIWSInstructionsPrefix(t, retried, "rules", `[{"type":"message","role":"assistant","content":"prior","status":"completed"},{"type":"function_call","name":"lookup","call_id":"call_1","arguments":"{}"}]`)
	completeOpenAIWSInstructionsTurn(t, client, upstream.stagedPassthroughConn, 1)
}

func TestOpenAIWSInstructions_HTTPBridgeWire(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, mode := range []string{OpenAIWSIngressModeHTTPBridge, OpenAIWSIngressModeCtxPool} {
		for _, tc := range []struct {
			name, model, raw string
			migrate          bool
		}{
			{"default", "gpt-6.2-sol", "", true},
			{"legacy", "gpt-6.1", "", false},
			{"disabled", "gpt-6.2-sol", `[]`, false},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				controlCtx, cancel := context.WithCancelCause(context.Background())
				defer cancel(context.Canceled)
				unusedWS := &openAIWSInstructionsConn{stagedPassthroughConn: newStagedPassthroughConn()}
				svc, account := newOpenAIWSInstructionsService(mode, unusedWS)
				svc.settingService, _ = newOpenAIInstructionsSettingService(t, tc.raw)
				svc.cfg.Gateway.OpenAIWS.HTTPBridgeEnabled = true
				svc.cfg.Gateway.OpenAIWS.HTTPBridgeThresholdBytes = 1
				upstream := &httpUpstreamRecorder{}
				for turn := 1; turn <= 3; turn++ {
					echo := `"upstream rules"`
					if tc.migrate && turn < 3 {
						echo = "null"
					}
					sse := fmt.Sprintf("data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_bridge_%d\",\"instructions\":%s}}\n\ndata: {\"type\":\"session.updated\",\"session\":{\"instructions\":\"session rules\"},\"response\":{\"instructions\":null}}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_bridge_%d\",\"instructions\":%s,\"status\":\"completed\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n", turn, echo, turn, echo)
					upstream.responses = append(upstream.responses, &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"text/event-stream"}},
						Body:       io.NopCloser(strings.NewReader(sse)),
					})
				}
				svc.httpUpstream = upstream
				contexts := make(chan *gin.Context, 1)
				server, serverErr := startPassthroughLifecycleServerWithHooks(t, controlCtx, svc, account, func(c *gin.Context) *OpenAIWSIngressHooks {
					contexts <- c
					return nil
				})
				defer server.Close()
				client := dialPassthroughLifecycleClientWithPayload(t, server, fmt.Sprintf(`{"type":"response.create","model":%q,"instructions":"bridge\n first rules","input":[{"role":"user","content":"hello"}]}`, tc.model))
				defer func() { _ = client.CloseNow() }()
				for turn, instructions := range []string{"bridge\n first rules", "bridge second rules", ""} {
					if turn == 1 {
						writeOpenAIWSInstructionsFrame(t, client, `{"type":"response.create","instructions":"bridge second rules","previous_response_id":"resp_bridge_1","input":[]}`)
					} else if turn == 2 {
						writeOpenAIWSInstructionsFrame(t, client, `{"type":"response.create","input":[]}`)
					}
					wantEcho := "upstream rules"
					if tc.migrate && turn < 2 {
						wantEcho = instructions
					}
					for _, eventType := range []string{"response.created", "session.updated", "response.completed"} {
						event, err := readPassthroughLifecycleFrame(t, client, 3*time.Second)
						require.NoError(t, err)
						require.Equal(t, eventType, gjson.GetBytes(event, "type").String())
						if eventType == "session.updated" {
							require.JSONEq(t, `{"type":"session.updated","session":{"instructions":"session rules"},"response":{"instructions":null}}`, string(event))
						} else {
							require.Equal(t, fmt.Sprintf("resp_bridge_%d", turn+1), gjson.GetBytes(event, "response.id").String())
							require.Equal(t, wantEcho, gjson.GetBytes(event, "response.instructions").String(), string(event))
						}
					}
				}
				// A rejected control frame must not replace the accepted turn's echo source.
				writeOpenAIWSInstructionsFrame(t, client, `{"type":"session.update","instructions":"control rules"}`)
				select {
				case err := <-serverErr:
					require.ErrorContains(t, err, "unsupported websocket request type: session.update")
				case <-time.After(3 * time.Second):
					t.Fatal("HTTP bridge instructions session did not finish")
				}
				c := <-contexts
				stored, ok := c.Get(openAIResponsesClientInstructionsKey)
				require.True(t, ok)
				require.Equal(t, openAIResponsesClientInstructions{}, stored)
				require.Empty(t, openAIResponsesInstructionsEchoRestoreValue(c))
				require.Len(t, upstream.bodies, 3)
				for turn, wire := range upstream.bodies {
					require.False(t, gjson.GetBytes(wire, "type").Exists())
					require.False(t, gjson.GetBytes(wire, "previous_response_id").Exists())
					wantInput := `[{"role":"user","content":"hello"}]`
					if turn == 2 {
						wantInput = `[]`
						require.False(t, gjson.GetBytes(wire, "instructions").Exists())
						require.JSONEq(t, wantInput, gjson.GetBytes(wire, "input").Raw)
					} else if tc.migrate {
						requireOpenAIWSInstructionsPrefix(t, wire, []string{"bridge\n first rules", "bridge second rules"}[turn], wantInput)
					} else {
						require.Equal(t, []string{"bridge\n first rules", "bridge second rules"}[turn], gjson.GetBytes(wire, "instructions").String())
						require.JSONEq(t, wantInput, gjson.GetBytes(wire, "input").Raw)
					}
				}
			})
		}
	}
}

func TestOpenAIWSInstructions_WSV2RetainsReconstructionMap(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := newOpenAIWSV2TestConfig()
	cfg.Gateway.OpenAIWS.MinIdlePerAccount = 0
	first := &openAIWSCaptureConn{events: [][]byte{[]byte(`{"type":"response.completed","response":{"id":"resp_new","status":"completed"}}`)}}
	second := &openAIWSCaptureConn{events: [][]byte{[]byte(`{"type":"response.completed","response":{"id":"resp_old","status":"completed"}}`)}}
	svc := &OpenAIGatewayService{cfg: cfg}
	account := passthroughLifecycleAccount()
	request := map[string]any{"model": "gpt-6.2-sol", "stream": false, "instructions": "rules", "input": []any{map[string]any{"role": "user", "content": "hello"}}}
	for i, model := range []string{"gpt-6.2-sol", "gpt-6.1"} {
		pool := newOpenAIWSConnPool(cfg)
		pool.setClientDialerForTest(&openAIWSCaptureDialer{conn: []*openAIWSCaptureConn{first, second}[i]})
		svc.openaiWSPool = pool
		request["model"] = model
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		_, err := svc.forwardOpenAIWSV2(context.Background(), c, account, request, "", "", "sk-test", "wss://example.test/v1/responses", "", OpenAIWSProtocolDecision{Transport: OpenAIUpstreamTransportResponsesWebsocketV2}, false, false, model, model, false, time.Now(), i+1, "", nil)
		require.NoError(t, err)
		require.Equal(t, "rules", request["instructions"])
		require.Len(t, request["input"], 1, "wire migration must not alter the reconstruction map")
	}
	requireOpenAIWSInstructionsPrefix(t, []byte(requestToJSONString(first.lastWrite)), "rules", `[{"role":"user","content":"hello"}]`)
	require.Equal(t, "rules", second.lastWrite["instructions"], "a retry on an older final model retains top-level instructions")
	require.Len(t, second.lastWrite["input"], 1)
}

func TestOpenAIWSInstructions_ForwardWSV2Wire(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		prewarm, stream bool
		model, raw      string
		migrate         bool
	}{
		{model: "gpt-6.2-sol", migrate: true},
		{prewarm: true, model: "gpt-6.2-sol", migrate: true},
		{stream: true, model: "gpt-6.2-sol", migrate: true},
		{prewarm: true, model: "custom", raw: `["custom"]`, migrate: true},
		{prewarm: true, model: "gpt-6.2-sol", raw: `[]`},
	} {
		t.Run(fmt.Sprintf("prewarm_%t_stream_%t_model_%s_config_%s", tc.prewarm, tc.stream, tc.model, tc.raw), func(t *testing.T) {
			settings, _ := newOpenAIInstructionsSettingService(t, tc.raw)
			prewarm := tc.prewarm
			cfg := newOpenAIWSV2TestConfig()
			cfg.Security.URLAllowlist.Enabled = false
			cfg.Security.URLAllowlist.AllowInsecureHTTP = true
			cfg.Gateway.OpenAIWS.MinIdlePerAccount = 0
			cfg.Gateway.OpenAIWS.PrewarmGenerateEnabled = prewarm
			capture := &openAIWSCaptureConn{}
			if prewarm {
				capture.events = append(capture.events, []byte(`{"type":"response.completed","response":{"id":"resp_prewarm"}}`))
			}
			capture.events = append(capture.events, []byte(`{"type":"response.completed","response":{"id":"resp_forward","model":"gpt-6.2-sol","instructions":null,"status":"completed","usage":{"input_tokens":1,"output_tokens":1}}}`))
			pool := newOpenAIWSConnPool(cfg)
			pool.setClientDialerForTest(&openAIWSCaptureDialer{conn: capture})
			svc := &OpenAIGatewayService{cfg: cfg, settingService: settings, httpUpstream: &httpUpstreamRecorder{}, cache: &stubGatewayCache{}, openaiWSResolver: NewOpenAIWSProtocolResolver(cfg), toolCorrector: NewCodexToolCorrector(), openaiWSPool: pool}
			account := &Account{ID: 902, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Credentials: map[string]any{"api_key": "sk-test", "model_mapping": map[string]any{"client-model": tc.model}}, Extra: map[string]any{"responses_websockets_v2_enabled": true}}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			body := []byte(fmt.Sprintf(`{"model":"client-model","stream":%t,"instructions":"rules","input":[{"role":"user","content":"hello"}]}`, tc.stream))
			original := string(body)
			result, err := svc.Forward(context.Background(), c, account, body)
			require.NoError(t, err)
			require.True(t, result.OpenAIWSMode)
			require.Equal(t, original, string(body))
			wantWrites := 1
			if prewarm {
				wantWrites++
			}
			require.Len(t, capture.writes, wantWrites)
			for _, written := range capture.writes {
				wire := []byte(requestToJSONString(written))
				require.Equal(t, tc.model, gjson.GetBytes(wire, "model").String())
				if tc.migrate {
					requireOpenAIWSInstructionsPrefix(t, wire, "rules", `[{"role":"user","content":"hello"}]`)
				} else {
					require.Equal(t, "rules", gjson.GetBytes(wire, "instructions").String())
					require.Len(t, gjson.GetBytes(wire, "input").Array(), 1)
				}
			}
			if tc.migrate {
				require.Equal(t, `"rules"`, openAIResponsesInstructionsEchoRestoreValue(c), "echo compares the actual migrated wire body")
				require.Contains(t, recorder.Body.String(), `"instructions":"rules"`, "HTTP clients retain their original instructions echo over the WS transport")
			} else {
				require.Empty(t, openAIResponsesInstructionsEchoRestoreValue(c))
			}
		})
	}
}
