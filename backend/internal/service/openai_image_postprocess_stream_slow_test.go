//go:build slow

package service

import "testing"

func TestSlowOpenAIImagePostprocessDirectWaitHeartbeat(t *testing.T) {
	testOpenAIImagePostprocessDirectWait(t, false)
}
