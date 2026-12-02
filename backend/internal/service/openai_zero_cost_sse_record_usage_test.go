package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/stretchr/testify/require"
)

type openAIZeroCostSSETestSink struct {
	components map[string]bool
	events     []*logger.LogEvent
}

func (s *openAIZeroCostSSETestSink) WriteLogEvent(event *logger.LogEvent) {
	if event == nil {
		return
	}
	components := s.components
	if len(components) == 0 {
		components = map[string]bool{"openai.zero_cost_sse": true}
	}
	if !components[event.Component] {
		return
	}
	s.events = append(s.events, event)
}

func TestOpenAIGatewayServiceRecordUsage_ZeroCostCompletedImageStreamWritesSSELog(t *testing.T) {
	sink := &openAIZeroCostSSETestSink{}
	logger.SetSink(sink)
	t.Cleanup(func() { logger.SetSink(nil) })

	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)

	firstByteMs := 305717
	ctx := context.WithValue(context.Background(), ctxkey.ClientRequestID, "upstream-req-1")
	err := svc.RecordUsage(ctx, &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:   "upstream-req-1",
			Model:       "gpt-image-2",
			Stream:      true,
			Duration:    335741 * time.Millisecond,
			FirstByteMs: &firstByteMs,
			Usage:       OpenAIUsage{},
			ZeroCostSSESnapshot: &OpenAIZeroCostSSESnapshot{
				Stream:        "event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n",
				LineCount:     3,
				RawBytes:      72,
				CapturedBytes: 72,
				SHA256:        "sha",
				TerminalEvent: "response.completed",
			},
		},
		APIKey: &APIKey{
			ID:     7,
			UserID: 9,
			Quota:  100,
			Group:  &Group{ID: 4, RateMultiplier: 1},
		},
		User:          &User{ID: 9},
		Account:       &Account{ID: 41, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		APIKeyService: &openAIRecordUsageAPIKeyQuotaStub{},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeToken), *usageRepo.lastLog.BillingMode)
	require.Zero(t, usageRepo.lastLog.TotalCost)
	require.Zero(t, usageRepo.lastLog.ActualCost)

	require.Len(t, sink.events, 1)
	event := sink.events[0]
	require.Equal(t, "warn", event.Level)
	require.Equal(t, "openai.zero_cost_sse", event.Component)
	require.Equal(t, "openai zero-cost image stream captured", event.Message)
	require.Equal(t, "client:upstream-req-1", event.Fields["request_id"])
	require.Equal(t, PlatformOpenAI, event.Fields["platform"])
	require.Equal(t, "gpt-image-2", event.Fields["model"])
	require.Equal(t, "response.completed", event.Fields["sse_terminal_event"])
	require.Contains(t, event.Fields["sse_stream_redacted"], "response.completed")
}

func TestOpenAIGatewayServiceRecordUsage_DoesNotWriteSSELogForIncompleteImageStream(t *testing.T) {
	sink := &openAIZeroCostSSETestSink{}
	logger.SetSink(sink)
	t.Cleanup(func() { logger.SetSink(nil) })

	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "upstream-incomplete",
			Model:     "gpt-image-2",
			Stream:    true,
			Usage:     OpenAIUsage{},
			ZeroCostSSESnapshot: &OpenAIZeroCostSSESnapshot{
				Stream:        "event: response.incomplete\ndata: {\"type\":\"response.incomplete\"}\n\n",
				TerminalEvent: "response.incomplete",
			},
		},
		APIKey:        &APIKey{ID: 7, UserID: 9, Quota: 100, Group: &Group{ID: 4, RateMultiplier: 1}},
		User:          &User{ID: 9},
		Account:       &Account{ID: 41, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		APIKeyService: &openAIRecordUsageAPIKeyQuotaStub{},
	})

	require.NoError(t, err)
	require.Empty(t, sink.events)
}

func TestOpenAIGatewayServiceRecordUsage_DoesNotWriteSSELogForTextZeroUsage(t *testing.T) {
	sink := &openAIZeroCostSSETestSink{}
	logger.SetSink(sink)
	t.Cleanup(func() { logger.SetSink(nil) })

	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "text-zero",
			Model:     "gpt-5.1",
			Stream:    true,
			Usage:     OpenAIUsage{},
			ZeroCostSSESnapshot: &OpenAIZeroCostSSESnapshot{
				Stream: "event: response.completed\n",
			},
		},
		APIKey:        &APIKey{ID: 7, UserID: 9, Quota: 100, Group: &Group{ID: 4, RateMultiplier: 1}},
		User:          &User{ID: 9},
		Account:       &Account{ID: 41, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		APIKeyService: &openAIRecordUsageAPIKeyQuotaStub{},
	})

	require.NoError(t, err)
	require.Empty(t, sink.events)
}
