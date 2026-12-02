//go:build slow

package service

import "testing"

func TestSlowImageUpscaleTierPolicyAndGeometry(t *testing.T) {
	for _, size := range []string{"1k", "2k", "4k"} {
		runImageUpscalePolicyAndGeometry(t, size, imageUpscaleTierEdge(size))
	}
}

func TestSlowImageUpscaleTierResponseBounds(t *testing.T) {
	for _, tc := range []imageUpscaleResponseBoundsCase{
		{"1k", 1024, 512, true}, {"1k", 2048, 1024, true},
		{"1k", 512, 256, false}, {"auto", 4097, 1, false},
		{"1024x1024", 1024, 512, false},
	} {
		runImageUpscaleResponseBounds(t, tc)
	}
}
