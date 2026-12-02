package handler

import (
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSeedOpenAIForwardImageIntentHint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name          string
		nilContext    bool
		channelMapped bool
		imageIntent   bool
		hasPreseed    bool
		preseed       bool
		probe         bool
		wantHint      bool
	}{
		{name: "nil context does not panic", nilContext: true},
		{name: "unmapped true seeds hint", imageIntent: true, probe: false, wantHint: true},
		{name: "unmapped false seeds hint", imageIntent: false, probe: true, wantHint: false},
		{name: "mapped true stays unknown", channelMapped: true, imageIntent: true, probe: false, wantHint: false},
		{name: "preseed true is preserved", imageIntent: false, hasPreseed: true, preseed: true, probe: false, wantHint: true},
		{name: "preseed false is preserved", imageIntent: true, hasPreseed: true, preseed: false, probe: true, wantHint: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.nilContext {
				require.NotPanics(t, func() {
					seedOpenAIForwardImageIntentHint(nil, tt.channelMapped, tt.imageIntent)
				})
				return
			}

			c := &gin.Context{Request: httptest.NewRequest("POST", "/v1/responses", nil)}
			service.SetOpenAIClientTransport(c, service.OpenAIClientTransportHTTP)
			if tt.hasPreseed {
				service.SetOpenAIImageIntentHint(c, tt.preseed)
			}

			seedOpenAIForwardImageIntentHint(c, tt.channelMapped, tt.imageIntent)
			require.Equal(t, tt.imageIntent, service.OpenAIImageGenerationIntentFromContext(c.Request.Context()))

			// Probe through the public seed-if-unknown behavior instead of reading the
			// service's private context key. An existing hint must reject the probe.
			service.SetOpenAIImageIntentHintIfUnknown(c, tt.probe)
			var hints []bool
			for _, value := range c.Keys {
				if hint, ok := value.(bool); ok {
					hints = append(hints, hint)
				}
			}
			require.Equal(t, []bool{tt.wantHint}, hints)
		})
	}
}
