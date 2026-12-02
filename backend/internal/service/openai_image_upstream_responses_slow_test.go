//go:build slow

package service

import "testing"

func TestSlowForwardOpenAIImageToResponses_GlobalMaxLineSizeLargeImageEvent(t *testing.T) {
	testForwardOpenAIImageToResponsesSSEImageEvent(t, 11*1024*1024)
}

func TestSlowForwardOpenAIImageToResponses_DisconnectDrainTimeout(t *testing.T) {
	testForwardOpenAIImageToResponsesDisconnectDrainTimeout(t)
}
