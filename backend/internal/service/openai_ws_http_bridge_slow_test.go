//go:build slow

package service

import "testing"

func TestSlowOpenAIWSHTTPBridgeAcceptsFirstFrameAboveLegacy16MiB(t *testing.T) {
	runOpenAIWSHTTPBridgeAcceptsFirstFrameAboveLegacy16MiB(t)
}
