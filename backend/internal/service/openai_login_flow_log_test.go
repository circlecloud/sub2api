package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOpenAILoginFlowLoggerDefaultsAndContext(t *testing.T) {
	var events []OpenAILoginFlowLogEvent
	ctx := WithOpenAILoginFlowLogger(context.Background(), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) {
		events = append(events, event)
	}))

	EmitOpenAILoginFlowEvent(ctx, OpenAILoginFlowLogEvent{Type: "phase", Phase: "start", Message: "starting"})

	require.Len(t, events, 1)
	require.Equal(t, "phase", events[0].Type)
	require.Equal(t, "info", events[0].Level)
	require.Equal(t, "start", events[0].Phase)
	require.NotEmpty(t, events[0].At)
	parsed, err := time.Parse(time.RFC3339Nano, events[0].At)
	require.NoError(t, err)
	require.Equal(t, time.UTC, parsed.Location())
}

func TestOpenAILoginFlowLoggerRedactsSensitiveMetadata(t *testing.T) {
	var events []OpenAILoginFlowLogEvent
	ctx := WithOpenAILoginFlowLogger(context.Background(), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) {
		events = append(events, event)
	}))

	EmitOpenAILoginFlowEvent(ctx, OpenAILoginFlowLogEvent{
		Type: "phase",
		Metadata: map[string]string{
			"upstream_url": "https://example.test/callback?code=secret&state=ok",
			"code":         "123456",
			"safe":         "value",
		},
	})

	require.Len(t, events, 1)
	require.Equal(t, "https://example.test/callback?code=%5BREDACTED%5D&state=%5BREDACTED%5D", events[0].Metadata["upstream_url"])
	require.Equal(t, "[REDACTED]", events[0].Metadata["code"])
	require.Equal(t, "value", events[0].Metadata["safe"])
}

func TestOpenAILoginFlowLoggerPreservesDiagnosticOTPMetadata(t *testing.T) {
	var events []OpenAILoginFlowLogEvent
	ctx := WithOpenAILoginFlowLogger(context.Background(), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) {
		events = append(events, event)
	}))

	EmitOpenAILoginFlowEvent(ctx, OpenAILoginFlowLogEvent{
		Type: "phase",
		Metadata: map[string]string{
			"page_type":        "email_otp_verification",
			"upstream_error":   "wrong_email_otp_code",
			"upstream_message": "Wrong code. Please check it and try again.",
		},
	})

	require.Len(t, events, 1)
	require.Equal(t, "email_otp_verification", events[0].Metadata["page_type"])
	require.Equal(t, "wrong_email_otp_code", events[0].Metadata["upstream_error"])
	require.Equal(t, "Wrong code. Please check it and try again.", events[0].Metadata["upstream_message"])
}

func TestOpenAILoginFlowLoggerPreservesExplicitFieldsAndNilLogger(t *testing.T) {
	ctx := WithOpenAILoginFlowLogger(context.Background(), nil)
	require.NotPanics(t, func() {
		EmitOpenAILoginFlowEvent(ctx, OpenAILoginFlowLogEvent{Type: "phase", Phase: "noop"})
	})

	status := 201
	var got OpenAILoginFlowLogEvent
	ctx = WithOpenAILoginFlowLogger(context.Background(), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) {
		got = event
	}))
	EmitOpenAILoginFlowEvent(ctx, OpenAILoginFlowLogEvent{
		Type:     "response",
		At:       "2026-05-04T01:02:03Z",
		Level:    "debug",
		Phase:    "http",
		Method:   "POST",
		URL:      "https://example.test",
		Status:   &status,
		Metadata: map[string]string{"flow": "create"},
	})

	require.Equal(t, "2026-05-04T01:02:03Z", got.At)
	require.Equal(t, "debug", got.Level)
	require.Equal(t, &status, got.Status)
	require.Equal(t, map[string]string{"flow": "create"}, got.Metadata)
}
