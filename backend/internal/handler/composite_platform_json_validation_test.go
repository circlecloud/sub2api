package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestCompositePlatformCaptureRejectsUnvalidatedJSON(t *testing.T) {
	for _, tc := range []struct{ name, body, field string }{
		{"model", `{"model":"public-alias","model":"other"}`, "model"},
		{"escaped", `{"model":"public-alias","m\u006fdel":"public-alias"}`, "model"},
		{"case_alias", `{"model":"public-alias","Model":"public-alias"}`, "Model"},
		{"nested", `{"metadata":{"key":1,"key":2}}`, "metadata.key"},
		{"trailing", `{"model":"public-alias"} {}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, resolver := newCompositeFailoverContext(t, service.CompositeRouteEndpointResponses, tc.body)
			require.True(t, c.IsAborted())
			require.Nil(t, compositePlatformState(c))
			called := false
			DispatchCompositePlatform(c, resolver, func(c *gin.Context) { called = true })
			require.False(t, called)
			require.Equal(t, http.StatusBadRequest, c.Writer.Status())
			if tc.field != "" {
				reason, marked := middleware2.GetIngressRejectReason(c)
				require.True(t, marked)
				require.Equal(t, middleware2.IngressRejectConflictingRequestFields, reason)
				recorder := c.MustGet("composite_test_recorder").(*httptest.ResponseRecorder)
				require.Contains(t, recorder.Body.String(), tc.field)
			}
		})
	}
}

func TestCompositePlatformReplayValidatesStoredBytes(t *testing.T) {
	for _, stage := range []string{"prepare", "rewrite", "rebuild"} {
		t.Run(stage, func(t *testing.T) {
			c, resolver := newCompositeFailoverContext(t, service.CompositeRouteEndpointResponses, `{"model":"public-alias","other":"x"}`)
			state := compositePlatformState(c)
			require.NotNil(t, state)
			state.body = []byte(`{"model":"public-alias","model":"x"}`)
			switch stage {
			case "prepare":
				require.False(t, prepareCompositePlatformGroup(c, state, resolver))
			case "rewrite":
				applyCompositePlatformDecision(c, state, service.CompositeRouteDecision{Matched: true, TargetPlatform: service.PlatformOpenAI, UpstreamModel: "gpt-first"})
			case "rebuild":
				state.keys = cloneCompositeKeys(c.Keys)
				state.writer = c.Writer
				state.status = c.Writer.Status()
				state.header = c.Writer.Header().Clone()
				rebuildCompositePlatformRequest(c, state)
			}
			require.True(t, c.IsAborted())
			require.Equal(t, http.StatusBadRequest, c.Writer.Status())
			reason, marked := middleware2.GetIngressRejectReason(c)
			require.True(t, marked)
			require.Equal(t, middleware2.IngressRejectConflictingRequestFields, reason)
			if stage == "rewrite" {
				_, resolved := service.ResolvedUpstreamModelFromContext(c.Request.Context())
				require.False(t, resolved, "reject original bytes before applying any route decision")
			}
			called := false
			DispatchCompositePlatform(c, resolver, func(c *gin.Context) { called = true })
			require.False(t, called)
		})
	}
}

func TestCompositePlatformOriginalBodyErrorsPrecedeFieldChecks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"invalid_suffix", http.StatusBadRequest},
		{"budget", http.StatusServiceUnavailable},
		{"canceled", 499},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newCompositeFailoverContext(t, service.CompositeRouteEndpointResponses, `{"model":"public-alias"}`)
			state := compositePlatformState(c)
			require.NotNil(t, state)
			state.body = []byte(`{"model":"public-alias","model":"other"}`)
			switch tc.name {
			case "invalid_suffix":
				state.body = []byte(`{"model":"public-alias","model":"other","tail":`)
			case "budget":
				ctx, release := httputil.WithRequestBodyMemoryBudget(c.Request.Context(), httputil.NewBodyMemoryBudget(1))
				defer release()
				c.Request = c.Request.WithContext(ctx)
			case "canceled":
				ctx, cancel := context.WithCancel(c.Request.Context())
				cancel()
				c.Request = c.Request.WithContext(ctx)
			}
			applyCompositePlatformDecision(c, state, service.CompositeRouteDecision{Matched: true, TargetPlatform: service.PlatformOpenAI, UpstreamModel: "gpt-first"})
			require.True(t, c.IsAborted())
			require.Equal(t, tc.status, c.Writer.Status())
			reason, _ := middleware2.GetIngressRejectReason(c)
			require.NotEqual(t, middleware2.IngressRejectConflictingRequestFields, reason)
			_, resolved := service.ResolvedUpstreamModelFromContext(c.Request.Context())
			require.False(t, resolved)
		})
	}
}

func TestCompositePlatformRewritePreservesUniqueJSONBytes(t *testing.T) {
	body := ` {"z":123456789012345678901234567890,"model":"public-alias","a":{"id":1},"b":{"id":2},"input":"{\"x\":1,\"x\":2}"} `
	c, resolver := newCompositeFailoverContext(t, service.CompositeRouteEndpointResponses, body)
	called := 0
	DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
		called++
		got, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		require.Equal(t, strings.Replace(body, `"model":"public-alias"`, `"model":"gpt-first"`, 1), string(got))
	})
	require.Equal(t, 1, called)
}
