package service

import (
	"context"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/stretchr/testify/require"
)

func TestOpenAIZeroCostSSECapture_RedactsPayloadAndTracksTerminalEvent(t *testing.T) {
	capture := newOpenAIZeroCostSSECapture("gpt-image-2", 4096)
	require.NotNil(t, capture)

	capture.AddLine("event: response.created")
	capture.AddLine(`data: {"type":"response.created","response":{"id":"resp_1","status":"in_progress","model":"gpt-image-2"},"input":[{"content":"draw a private cat"}]}`)
	capture.AddLine("")
	capture.AddLine("event: response.incomplete")
	capture.AddLine(`data: {"type":"response.incomplete","response":{"status":"incomplete","output":[{"type":"image_generation_call","result":"iVBORw0KGgoAAA-private-base64"}],"usage":{"input_tokens":0,"output_tokens":0}}}`)
	capture.AddLine("")

	snapshot := capture.Snapshot()
	require.NotNil(t, snapshot)
	require.Equal(t, "response.incomplete", snapshot.TerminalEvent)
	require.False(t, snapshot.SawDone)
	require.False(t, snapshot.SawFailed)
	require.False(t, snapshot.Truncated)
	require.NotEmpty(t, snapshot.SHA256)
	require.Greater(t, snapshot.LineCount, 0)
	require.Greater(t, snapshot.RawBytes, 0)
	require.Greater(t, snapshot.CapturedBytes, 0)

	stream := snapshot.Stream
	require.Contains(t, stream, "event: response.created")
	require.Contains(t, stream, "response.incomplete")
	require.Contains(t, stream, `"status":"incomplete"`)
	require.NotContains(t, stream, "draw a private cat")
	require.NotContains(t, stream, "iVBORw0KGgoAAA-private-base64")
	require.Contains(t, stream, `"input":"***"`)
	require.Contains(t, stream, `"result":"***"`)
}

func TestOpenAIZeroCostSSECapture_TruncatesByMaxBytes(t *testing.T) {
	capture := newOpenAIZeroCostSSECapture("gpt-image-2", 64)
	require.NotNil(t, capture)

	capture.AddLine("event: response.created")
	capture.AddLine(`data: {"type":"response.created","response":{"id":"resp_1","status":"in_progress","model":"gpt-image-2"}}`)
	capture.AddLine("event: response.incomplete")
	capture.AddLine(`data: {"type":"response.incomplete","response":{"status":"incomplete"}}`)

	snapshot := capture.Snapshot()
	require.NotNil(t, snapshot)
	require.True(t, snapshot.Truncated)
	require.LessOrEqual(t, snapshot.CapturedBytes, 64)
	require.Greater(t, snapshot.RawBytes, snapshot.CapturedBytes)
	require.Equal(t, "response.incomplete", snapshot.TerminalEvent)
}

func TestOpenAIZeroCostSSECapture_DisabledForNonImageModel(t *testing.T) {
	require.Nil(t, newOpenAIZeroCostSSECapture("gpt-5.1", 4096))
}

func (s *openAIZeroCostSSETestSink) lastEvent() *logger.LogEvent {
	if len(s.events) == 0 {
		return nil
	}
	return s.events[len(s.events)-1]
}

func TestOpenAIZeroCostSSESnapshotLogFields(t *testing.T) {
	firstByteMs := 123
	result := &OpenAIForwardResult{
		RequestID:   "upstream-req",
		Model:       "gpt-image-2",
		Stream:      true,
		Duration:    2_000_000_000,
		FirstByteMs: &firstByteMs,
		Usage:       OpenAIUsage{},
		ZeroCostSSESnapshot: &OpenAIZeroCostSSESnapshot{
			Stream:        "event: response.completed\n",
			LineCount:     1,
			RawBytes:      28,
			CapturedBytes: 28,
			SHA256:        strings.Repeat("a", 64),
			TerminalEvent: "response.completed",
		},
	}
	billingMode := string(BillingModeToken)
	usageLog := &UsageLog{
		RequestID:   "client:req-1",
		Model:       "gpt-image-2",
		BillingMode: &billingMode,
		TotalCost:   0,
		ActualCost:  0,
		ImageCount:  0,
	}

	fields, ok := buildOpenAIZeroCostSSELogFields(result, usageLog, &Account{ID: 41, Platform: PlatformOpenAI}, &APIKey{ID: 7, UserID: 9})
	require.True(t, ok)
	require.Equal(t, "client:req-1", fields["request_id"])
	require.Equal(t, PlatformOpenAI, fields["platform"])
	require.Equal(t, "gpt-image-2", fields["model"])
	require.Equal(t, string(BillingModeToken), fields["billing_mode"])
	require.Equal(t, 0, fields["image_count"])
	require.Equal(t, 0.0, fields["total_cost"])
	require.Equal(t, 0.0, fields["actual_cost"])
	require.Equal(t, int64(2000), fields["duration_ms"])
	require.Equal(t, 123, fields["first_byte_ms"])
	require.Equal(t, "response.completed", fields["sse_terminal_event"])
	require.Equal(t, "event: response.completed\n", fields["sse_stream_redacted"])
}

func TestShouldLogOpenAIZeroCostSSERequiresTerminalStream(t *testing.T) {
	usageLog := &UsageLog{Model: "gpt-image-2"}
	incomplete := &OpenAIForwardResult{
		Model:  "gpt-image-2",
		Stream: true,
		ZeroCostSSESnapshot: &OpenAIZeroCostSSESnapshot{
			Stream:    "event: response.created\n",
			LineCount: 1,
		},
	}
	require.False(t, shouldLogOpenAIZeroCostSSE(incomplete, usageLog))

	withDone := &OpenAIForwardResult{
		Model:  "gpt-image-2",
		Stream: true,
		ZeroCostSSESnapshot: &OpenAIZeroCostSSESnapshot{
			Stream:  "data: [DONE]\n",
			SawDone: true,
		},
	}
	require.True(t, shouldLogOpenAIZeroCostSSE(withDone, usageLog))

	withTerminalEvent := &OpenAIForwardResult{
		Model:  "gpt-image-2",
		Stream: true,
		ZeroCostSSESnapshot: &OpenAIZeroCostSSESnapshot{
			Stream:        "event: response.completed\n",
			TerminalEvent: " response.completed ",
		},
	}
	require.True(t, shouldLogOpenAIZeroCostSSE(withTerminalEvent, usageLog))

	withDoneTerminalEvent := &OpenAIForwardResult{
		Model:  "gpt-image-2",
		Stream: true,
		ZeroCostSSESnapshot: &OpenAIZeroCostSSESnapshot{
			Stream:        "data: [DONE]\n",
			TerminalEvent: "[DONE]",
		},
	}
	require.True(t, shouldLogOpenAIZeroCostSSE(withDoneTerminalEvent, usageLog))

	for _, terminalEvent := range []string{"response.incomplete", "response.failed", "error", "response.cancelled"} {
		result := &OpenAIForwardResult{
			Model:  "gpt-image-2",
			Stream: true,
			ZeroCostSSESnapshot: &OpenAIZeroCostSSESnapshot{
				Stream:        "event: " + terminalEvent + "\n",
				TerminalEvent: terminalEvent,
			},
		}
		require.False(t, shouldLogOpenAIZeroCostSSE(result, usageLog), terminalEvent)
	}
}

func TestWriteOpenAIStreamNoBillingSSELogWritesSinkEvent(t *testing.T) {
	sink := &openAIZeroCostSSETestSink{components: map[string]bool{"openai.stream_no_billing_sse": true}}
	logger.SetSink(sink)
	t.Cleanup(func() { logger.SetSink(nil) })

	firstByteMs := 12
	firstTokenMs := 34
	WriteOpenAIStreamNoBillingSSELog(context.Background(), &OpenAIForwardResult{
		RequestID:          "upstream-req",
		Model:              "gpt-image-2",
		Stream:             true,
		StreamCompleted:    false,
		StreamIncomplete:   true,
		ClientDisconnected: true,
		StreamEndReason:    OpenAIImageStreamEndReasonClientDisconnected,
		FirstByteMs:        &firstByteMs,
		FirstTokenMs:       &firstTokenMs,
		ZeroCostSSESnapshot: &OpenAIZeroCostSSESnapshot{
			Stream:        "event: response.created\n",
			LineCount:     1,
			RawBytes:      24,
			CapturedBytes: 24,
			SHA256:        strings.Repeat("b", 64),
		},
	}, &Account{ID: 41, Platform: PlatformOpenAI}, &APIKey{ID: 7, UserID: 9}, "client_disconnected")

	event := sink.lastEvent()
	require.NotNil(t, event)
	require.Equal(t, "warn", event.Level)
	require.Equal(t, "openai.stream_no_billing_sse", event.Component)
	require.Equal(t, "skipped", event.Fields["billing_action"])
	require.Equal(t, "client_disconnected", event.Fields["no_billing_reason"])
	require.Equal(t, true, event.Fields["stream_incomplete"])
	require.Equal(t, true, event.Fields["client_disconnected"])
	require.Equal(t, string(OpenAIImageStreamEndReasonClientDisconnected), event.Fields["stream_end_reason"])
	require.Equal(t, "event: response.created\n", event.Fields["sse_stream_redacted"])
	require.Equal(t, int64(41), event.Fields["account_id"])
	require.Equal(t, int64(7), event.Fields["api_key_id"])
}
