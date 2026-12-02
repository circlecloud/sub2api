package handler

import (
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestResolveOpenAIImagesUsageUpstreamEndpoint_PrefersResultOverride(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Set(ctxKeyInboundEndpoint, EndpointImagesGenerations)

	resolved := resolveOpenAIImagesUsageUpstreamEndpoint(c, service.PlatformOpenAI, &service.OpenAIForwardResult{
		UpstreamEndpoint: "/v1/responses",
	})

	require.Equal(t, "/v1/responses", resolved)
}

func TestResolveOpenAIImagesUsageUpstreamEndpoint_PreservesFireFlyNativeResultOverride(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Set(ctxKeyInboundEndpoint, EndpointImagesGenerations)

	resolved := resolveOpenAIImagesUsageUpstreamEndpoint(c, service.PlatformOpenAI, &service.OpenAIForwardResult{
		UpstreamEndpoint: "/v2/3p-images/generate-async",
	})

	require.Equal(t, "/v2/3p-images/generate-async", resolved)
}

func TestResolveOpenAIImagesUsageUpstreamEndpoint_FallsBackToDerivedEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	req := httptest.NewRequest("POST", "/v1/images/generations", nil)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	c.Set(ctxKeyInboundEndpoint, EndpointImagesGenerations)

	resolved := resolveOpenAIImagesUsageUpstreamEndpoint(c, service.PlatformOpenAI, &service.OpenAIForwardResult{})

	require.Equal(t, EndpointImagesGenerations, resolved)
}
