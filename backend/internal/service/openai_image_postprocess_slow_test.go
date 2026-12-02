//go:build slow

package service

import "testing"

func TestSlowOpenAIImageTextRestoreSatisfiedTierPreservesDimensions(t *testing.T) {
	runOpenAIImageTextRestoreSatisfiedTarget(t, 2304, 1024, "2k", "1024x1024")
}

func TestSlowOpenAIImageUpscaleIndependentTargetOrchestrator(t *testing.T) {
	runOpenAIImageUpscaleIndependentTargetOrchestrator(t, 1024, 4096)
}
