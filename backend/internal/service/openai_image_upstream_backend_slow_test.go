//go:build slow

package service

import "testing"

func TestSlowForwardOpenAIImageToBackend(t *testing.T) {
	testForwardOpenAIImageToBackend(t, true)
}

func TestSlowOpenAIImageBackendModelMapping(t *testing.T) {
	testOpenAIImageBackendModelMapping(t, true)
}
