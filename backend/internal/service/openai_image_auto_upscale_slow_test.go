//go:build slow

package service

import "testing"

func TestSlowOpenAIImageAutoUpscaleDispatchTarget(t *testing.T) {
	runOpenAIImageAutoUpscaleDispatchTarget(t, 941, 1672, 1152, 2048)
}

func TestSlowOpenAIImageAutoUpscaleUsesDimensionsBeforeResize(t *testing.T) {
	runOpenAIImageAutoUpscaleSatisfiedTargetFallback(t, 2048)
}
