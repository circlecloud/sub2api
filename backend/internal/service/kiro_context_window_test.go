package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResolveKiroContextWindowFromSettings(t *testing.T) {
	settings := &KiroSystemSettings{
		DefaultContextWindow: 750_000,
		ModelContextWindows: map[string]int{
			"requested-model": 111_000,
			"mapped-model":    222_000,
			"gpt-*":           333_000,
			"gpt-5.4*":        444_000,
			"bad":             0,
		},
	}

	t.Run("exact mapped model wins", func(t *testing.T) {
		got := resolveKiroContextWindowFromSettings(settings, "requested-model", "mapped-model")
		require.Equal(t, 222_000, got.Window)
		require.Equal(t, "mapped-model", got.Model)
		require.Equal(t, kiroContextWindowSourceSettings, got.Source)
	})

	t.Run("requested model used when mapped is empty", func(t *testing.T) {
		got := resolveKiroContextWindowFromSettings(settings, "requested-model", "")
		require.Equal(t, 111_000, got.Window)
		require.Equal(t, "requested-model", got.Model)
		require.Equal(t, kiroContextWindowSourceSettings, got.Source)
	})

	t.Run("wildcard matches", func(t *testing.T) {
		got := resolveKiroContextWindowFromSettings(settings, "gpt-5.1", "")
		require.Equal(t, 333_000, got.Window)
		require.Equal(t, "gpt-*", got.Model)
		require.Equal(t, kiroContextWindowSourceSettings, got.Source)
	})

	t.Run("longest wildcard wins", func(t *testing.T) {
		got := resolveKiroContextWindowFromSettings(settings, "gpt-5.4-mini", "")
		require.Equal(t, 444_000, got.Window)
		require.Equal(t, "gpt-5.4*", got.Model)
		require.Equal(t, kiroContextWindowSourceSettings, got.Source)
	})

	t.Run("invalid configured window ignored", func(t *testing.T) {
		got := resolveKiroContextWindowFromSettings(settings, "bad", "")
		require.Equal(t, 750_000, got.Window)
		require.Equal(t, "bad", got.Model)
		require.Equal(t, kiroContextWindowSourceDefault, got.Source)
	})

	t.Run("nil settings uses hard fallback", func(t *testing.T) {
		got := resolveKiroContextWindowFromSettings(nil, "unknown", "")
		require.Equal(t, defaultKiroContextWindow, got.Window)
		require.Equal(t, "unknown", got.Model)
		require.Equal(t, kiroContextWindowSourceDefault, got.Source)
	})
}

func TestKiroGatewayResolveContextWindowFallsBackToDefaults(t *testing.T) {
	svc := &KiroGatewayService{}
	got := svc.resolveKiroContextWindow(context.Background(), "gpt-5.4", "")
	require.Equal(t, defaultKiroContextWindow, got.Window)
	require.Equal(t, kiroContextWindowSourceDefault, got.Source)

	defaultConfigured := resolveKiroContextWindowFromSettings(defaultKiroSystemSettings(), "claude-sonnet-4.6", "")
	require.Equal(t, 1_000_000, defaultConfigured.Window)
	require.Equal(t, kiroContextWindowSourceSettings, defaultConfigured.Source)

	autoConfigured := resolveKiroContextWindowFromSettings(defaultKiroSystemSettings(), "auto", "")
	require.Equal(t, defaultKiroContextWindow, autoConfigured.Window)
	require.Equal(t, kiroContextWindowSourceSettings, autoConfigured.Source)
}
