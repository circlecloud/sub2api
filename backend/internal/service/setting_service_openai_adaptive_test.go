package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeOpenAIStreamRectifierAdaptiveSettingsKeepsTimeoutBoundsMonotonic(t *testing.T) {
	settings := DefaultOpenAIStreamRectifierAdaptiveSettings()
	settings.ResponseHeaderMinSeconds = settings.ResponseHeaderMaxSeconds + 100
	settings.ResponseHeaderMaxSeconds = 1
	settings.FirstTokenMinSeconds = settings.FirstTokenMaxSeconds + 100
	settings.FirstTokenMaxSeconds = 1

	normalized := NormalizeOpenAIStreamRectifierAdaptiveSettings(settings)

	require.GreaterOrEqual(t, normalized.ResponseHeaderMaxSeconds, normalized.ResponseHeaderMinSeconds)
	require.GreaterOrEqual(t, normalized.FirstTokenMaxSeconds, normalized.FirstTokenMinSeconds)
}

func TestNormalizeOpenAIStreamRectifierAdaptiveSettingsKeepsHardMaxAboveFallbackMax(t *testing.T) {
	settings := DefaultOpenAIStreamRectifierAdaptiveSettings()
	settings.ResponseHeaderMaxSeconds = 90
	settings.ResponseHeaderHardMaxSeconds = 30
	settings.FirstTokenMaxSeconds = 120
	settings.FirstTokenHardMaxSeconds = 45

	normalized := NormalizeOpenAIStreamRectifierAdaptiveSettings(settings)

	require.GreaterOrEqual(t, normalized.ResponseHeaderHardMaxSeconds, normalized.ResponseHeaderMaxSeconds)
	require.GreaterOrEqual(t, normalized.FirstTokenHardMaxSeconds, normalized.FirstTokenMaxSeconds)
}

func TestNormalizeOpenAIStreamRectifierAdaptiveSettingsAcceptsQuantileOneAndBoundsRatios(t *testing.T) {
	settings := DefaultOpenAIStreamRectifierAdaptiveSettings()
	settings.ResponseHeaderQuantile = 1
	settings.FirstTokenQuantile = 1
	settings.MaxIncreaseRatio = 2
	settings.MaxDecreaseRatio = 0

	normalized := NormalizeOpenAIStreamRectifierAdaptiveSettings(settings)
	defaults := DefaultOpenAIStreamRectifierAdaptiveSettings()

	require.Equal(t, float64(1), normalized.ResponseHeaderQuantile)
	require.Equal(t, float64(1), normalized.FirstTokenQuantile)
	require.Equal(t, defaults.MaxIncreaseRatio, normalized.MaxIncreaseRatio)
	require.Zero(t, normalized.MaxDecreaseRatio)
	require.Equal(t, defaults, NormalizeOpenAIStreamRectifierAdaptiveSettings(OpenAIStreamRectifierAdaptiveSettings{}))
}
