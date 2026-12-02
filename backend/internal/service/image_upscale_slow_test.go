//go:build unit && slow

package service

import "testing"

func TestSlowImageUpscalePreResize(t *testing.T) {
	runImageUpscaleInputGeometry(t, 2050, 2048)
}
