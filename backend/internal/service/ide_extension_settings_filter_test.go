package service

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestIDEUpstreamSSEFilterWireAndLimits(t *testing.T) {
	for _, test := range []struct{ name, wire, want string }{
		{"named", "id: private\r\nevent: quotaBalanceEvent\r\nretry: 5\r\ndata: {}\r\n\r\n: keepalive\r\n\r\ndata: {\"type\":\"response.completed\"}\r\n\r\n", ": keepalive\r\n\r\ndata: {\"type\":\"response.completed\"}\r\n\r\n"},
		{"late_header", "data: {}\nevent: queueEvent\n\ndata: [DONE]\n\n", "data: [DONE]\n\n"},
		{"multiline", "data: {\ndata: \"type\":\"quotaBalanceEvent\"}\n\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"queueEvent\"}\n\n", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"queueEvent\"}\n\n"},
		{"event_only", "event: queueEvent\nid: private\n\ndata: [DONE]\n\n", "data: [DONE]\n\n"},
		{"eof_extension", "data: {\"type\":\"queueEvent\"}", ""},
		{"eof_kept", "data: {\"type\":\"response.completed\"}", "data: {\"type\":\"response.completed\"}"},
		{"malformed", "data: {\"type\":\"queueEvent\",\n\n", "data: {\"type\":\"queueEvent\",\n\n"},
		{"unrelated", ": keepalive\n\nevent: response.done\nid: kept\nretry: 1\ndata: {\"content\":\"quotaBalanceEvent\"}\n\n", ": keepalive\n\nevent: response.done\nid: kept\nretry: 1\ndata: {\"content\":\"quotaBalanceEvent\"}\n\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, chunk := range []int{1, 7, 4096} {
				for _, blocked := range []bool{false, true} {
					svc := &OpenAIGatewayService{settingService: &SettingService{ideExtensionBlockUpstreamEventsCached: true, ideExtensionBlockUpstreamEvents: blocked}}
					source := &excelChunkReader{Reader: strings.NewReader(test.wire), size: chunk}
					reader := svc.filterUpstreamIDEEvents(t.Context(), source, nil, true)
					if !blocked {
						require.Same(t, source, reader)
					}
					wire, err := io.ReadAll(reader)
					require.NoError(t, err)
					want := test.wire
					if blocked {
						want = test.want
					}
					require.Equal(t, want, string(wire))
				}
			}
		})
	}
	for _, cfg := range []*config.Config{
		{Gateway: config.GatewayConfig{MaxLineSize: 20}},
		{Gateway: config.GatewayConfig{MaxLineSize: 100, SSEEventMaxBytes: 30}},
		{Gateway: config.GatewayConfig{MaxLineSize: 100, SSEEventMaxLines: 1}},
	} {
		svc := &OpenAIGatewayService{cfg: cfg, settingService: &SettingService{ideExtensionBlockUpstreamEventsCached: true, ideExtensionBlockUpstreamEvents: true}}
		_, err := io.ReadAll(svc.filterUpstreamIDEEvents(t.Context(), strings.NewReader("event: queueEvent\ndata: "+strings.Repeat("x", 40)+"\n\n"), nil, true))
		require.ErrorIs(t, err, errSSETransportLimit)
	}
}

func TestIDEUpstreamSSEFilterReadErrorsAndStreaming(t *testing.T) {
	for _, wire := range []string{"event: queueEvent\ndata: {}\n\n", "data: {\"type\":\"response.completed\"}\n\n"} {
		svc := &OpenAIGatewayService{settingService: &SettingService{ideExtensionBlockUpstreamEventsCached: true, ideExtensionBlockUpstreamEvents: true}}
		source := &excelDashboardTerminalReadError{Reader: strings.NewReader(wire), err: io.ErrUnexpectedEOF}
		got, err := io.ReadAll(svc.filterUpstreamIDEEvents(t.Context(), source, nil, true))
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		if strings.Contains(wire, "queueEvent") {
			require.Empty(t, got)
		} else {
			require.Equal(t, wire, string(got))
		}
	}
	t.Run("no_eof_needed", func(t *testing.T) {
		reader, writer := io.Pipe()
		defer reader.Close()
		defer writer.Close()
		svc := &OpenAIGatewayService{settingService: &SettingService{ideExtensionBlockUpstreamEventsCached: true, ideExtensionBlockUpstreamEvents: true}}
		const retained = "data: {\"type\":\"response.completed\"}\n\n"
		finished := make(chan error, 1)
		go func() { _, err := io.WriteString(writer, "event: queueEvent\ndata: {}\n\n"+retained); finished <- err }()
		got := make([]byte, len(retained))
		_, err := io.ReadFull(svc.filterUpstreamIDEEvents(t.Context(), reader, nil, true), got)
		require.NoError(t, err)
		require.Equal(t, retained, string(got))
		require.NoError(t, <-finished)
	})
	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		reader, writer := io.Pipe()
		defer reader.Close()
		defer writer.Close()
		stop := context.AfterFunc(ctx, func() { _ = writer.CloseWithError(ctx.Err()) })
		defer stop()
		svc := &OpenAIGatewayService{settingService: &SettingService{ideExtensionBlockUpstreamEventsCached: true, ideExtensionBlockUpstreamEvents: true}}
		finished := make(chan error, 1)
		go func() { _, err := io.ReadAll(svc.filterUpstreamIDEEvents(ctx, reader, nil, true)); finished <- err }()
		_, err := io.WriteString(writer, "event: queueEvent\ndata: {}\n\n")
		require.NoError(t, err)
		cancel()
		require.ErrorIs(t, <-finished, context.Canceled)
	})
}

func TestIsIDEExtensionUpstreamEvent(t *testing.T) {
	for _, eventType := range []string{"queueEvent", "quotaBalanceEvent", " QUEUEEVENT "} {
		if !IsIDEExtensionUpstreamEvent(eventType) {
			t.Errorf("expected IDE extension event: %q", eventType)
		}
	}
	for _, eventType := range []string{"thread/started", "turn/completed", "item/completed", "response.created", "response.output_text.delta", "error", ""} {
		if IsIDEExtensionUpstreamEvent(eventType) {
			t.Errorf("unexpected IDE extension event: %q", eventType)
		}
	}
}
