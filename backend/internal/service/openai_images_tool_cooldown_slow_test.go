//go:build unit && slow

package service

import "testing"

func TestSlowImageRepairCancelledSilentNative(t *testing.T) {
	testImageRepairCancelledSilentNative(t, true)
}
