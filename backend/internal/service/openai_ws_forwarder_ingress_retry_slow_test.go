//go:build slow

package service

import (
	"testing"
	"time"
)

func TestSlowOpenAIGatewayService_ProxyResponsesWebSocketFromClient_PreflightPingToleratesSlowPong(t *testing.T) {
	runOpenAIGatewayServiceProxyResponsesWebSocketFromClientPreflightPingKeepsHealthyConnection(t, 2500*time.Millisecond)
}
