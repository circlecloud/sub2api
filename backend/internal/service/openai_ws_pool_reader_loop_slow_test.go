//go:build slow

package service

import (
	"testing"
	"time"
)

func TestSlowOpenAIWSConnPool_BackgroundPingSweepToleratesSlowPong(t *testing.T) {
	runOpenAIWSConnPoolBackgroundPingSweepKeepsHealthyConnection(t, 2500*time.Millisecond)
}

func TestSlowOpenAIWSConnPool_AcquireIdleHealthCheckStillAppliesWithoutReaderLoop(t *testing.T) {
	runOpenAIWSConnPoolAcquireIdleHealthCheckStillAppliesWithoutReaderLoop(t)
}
