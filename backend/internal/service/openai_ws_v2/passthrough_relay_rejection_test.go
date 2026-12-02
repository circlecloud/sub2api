package openai_ws_v2

import (
	"context"
	"errors"
	"testing"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

type cancellationAwareRejectionFrameConn struct{ FrameConn }

func (c *cancellationAwareRejectionFrameConn) ReadFrame(ctx context.Context) (coderws.MessageType, []byte, error) {
	msgType, payload, err := c.FrameConn.ReadFrame(ctx)
	if ctx.Err() != nil {
		return msgType, nil, ctx.Err()
	}
	return msgType, payload, err
}

func TestRelay_SelectedClientRejectionDrainsWithoutChangingError(t *testing.T) {
	for _, optedIn := range []bool{false, true} {
		name := "default_immediate_close"
		if optedIn {
			name = "selected_rejection_drains"
		}
		t.Run(name, func(t *testing.T) {
			clientErr := errors.New("client JSON validation rejected")
			clientBase := newPassthroughTestFrameConn(nil, true)
			client := &eofReplacementFrameConn{FrameConn: clientBase, err: clientErr}
			upstreamBase := newPassthroughTestFrameConn([]passthroughTestFrame{{
				msgType: coderws.MessageText,
				payload: []byte(`{"type":"response.completed","response":{"id":"resp_accepted","usage":{"input_tokens":7,"output_tokens":3}}}`),
			}}, true)
			upstream := &cancellationAwareRejectionFrameConn{FrameConn: &delayedReadFrameConn{base: upstreamBase, firstDelay: 80 * time.Millisecond}}
			var turns []RelayTurnResult
			options := RelayOptions{
				UpstreamDrainTimeout: 400 * time.Millisecond,
				FirstMessageSent:     true,
				OnTurnComplete:       func(turn RelayTurnResult) { turns = append(turns, turn) },
				BeforeRelayCancel: func(exit RelayExit) {
					require.ErrorIs(t, exit.Err, clientErr)
					require.False(t, exit.Graceful)
				},
			}
			if optedIn {
				options.ShouldDrainClientReadError = func(err error) bool { return errors.Is(err, clientErr) }
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			result, exit := Relay(ctx, client, upstream, []byte(`{"type":"response.create","model":"gpt-5.1"}`), options)
			require.NotNil(t, exit)
			require.Equal(t, "read_client", exit.Stage)
			require.ErrorIs(t, exit.Err, clientErr)
			require.False(t, exit.Graceful)
			require.Empty(t, clientBase.Writes(), "terminal usage is collected without writing to the rejected client")
			require.Empty(t, upstreamBase.Writes(), "a rejected frame must never be forwarded")
			if optedIn {
				require.Len(t, turns, 1)
				require.Equal(t, 7, result.Usage.InputTokens)
				require.Equal(t, 3, result.Usage.OutputTokens)
				require.Equal(t, int64(1), result.DroppedDownstreamFrames)
			} else {
				require.Empty(t, turns)
				require.Zero(t, result.Usage.InputTokens)
			}
		})
	}
}

func TestRelay_SelectedClientRejectionDrainIsBounded(t *testing.T) {
	clientErr := errors.New("client JSON resource limit")
	client := &eofReplacementFrameConn{FrameConn: newPassthroughTestFrameConn(nil, true), err: clientErr}
	upstream := newPassthroughTestFrameConn(nil, false)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	started := time.Now()
	result, exit := Relay(ctx, client, upstream, []byte(`{"type":"response.create","model":"gpt-5.1"}`), RelayOptions{
		FirstMessageSent:           true,
		UpstreamDrainTimeout:       40 * time.Millisecond,
		ShouldDrainClientReadError: func(err error) bool { return errors.Is(err, clientErr) },
	})
	require.NotNil(t, exit)
	require.ErrorIs(t, exit.Err, clientErr)
	require.False(t, exit.Graceful)
	require.Zero(t, result.Usage.InputTokens)
	require.GreaterOrEqual(t, time.Since(started), 30*time.Millisecond)
	require.Less(t, time.Since(started), time.Second)
}

func TestRelay_SelectedClientRejectionKeepsCauseAfterUpstreamFailure(t *testing.T) {
	clientErr := errors.New("client JSON validation rejected")
	upstreamErr := errors.New("upstream failed during drain")
	client := &eofReplacementFrameConn{FrameConn: newPassthroughTestFrameConn(nil, true), err: clientErr}
	upstream := &delayedReadFrameConn{
		base:       &eofReplacementFrameConn{FrameConn: newPassthroughTestFrameConn(nil, true), err: upstreamErr},
		firstDelay: 40 * time.Millisecond,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, exit := Relay(ctx, client, upstream, []byte(`{"type":"response.create","model":"gpt-5.1"}`), RelayOptions{
		FirstMessageSent:           true,
		UpstreamDrainTimeout:       400 * time.Millisecond,
		ShouldDrainClientReadError: func(err error) bool { return errors.Is(err, clientErr) },
	})
	require.NotNil(t, exit)
	require.Equal(t, "read_client", exit.Stage)
	require.ErrorIs(t, exit.Err, clientErr)
	require.NotErrorIs(t, exit.Err, upstreamErr)
	require.False(t, exit.Graceful)
}
