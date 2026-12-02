package service

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestIntelligenceLMOnlyRegistryAndResult(t *testing.T) {
	detector, err := IntelligenceDetectorByID(IntelligenceEngineLMDetector)
	require.NoError(t, err)
	require.Equal(t, "application/zip", detector.ImportFormat())
	for _, id := range []string{"ModelTrace", "modeltrace", "v1", "v2", "unknown"} {
		_, err := IntelligenceDetectorByID(id)
		require.Error(t, err)
		_, err = NormalizeOpenAIIntelligenceDetectionConfig(OpenAIIntelligenceDetectionConfig{Engine: id})
		require.Error(t, err)
		var result IntelligenceResult
		require.Error(t, json.Unmarshal([]byte(`{"engine":"`+id+`"}`), &result))
	}
	require.Equal(t, IntelligenceEngineLMDetector, DefaultOpenAIIntelligenceDetectionConfig().Engine)
	result := intelligenceRejectedResult("", "model", "disabled")
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	var restored IntelligenceResult
	require.NoError(t, json.Unmarshal(raw, &restored))
	require.Equal(t, "disabled", restored.reason())
	require.Equal(t, "failed", restored.terminalStatus())
}

func TestIntelligenceRetiredSelectionKeepsLMPolicyPaused(t *testing.T) {
	ctx := context.Background()
	for _, raw := range []string{"", `{"engine":"ModelTrace","enabled":true,"rules":[{"model":"old-model","mode":"enable"}]}`, `{"enabled":true,"rules":[{"model":"old-model","mode":"enable"}]}`} {
		repo := &modelRouterBlockRepo{values: map[string]string{SettingKeyOpenAIIntelligenceDetection: raw,
			intelligenceEngineSettingsKey(IntelligenceEngineLMDetector): `{"engine":"lm-detector","enabled":true,"interval_minutes":17,"history_count":7,"rules":[{"model":"lm-model","mode":"observe"}]}`}}
		settings := NewSettingService(repo, nil)
		config, err := settings.GetOpenAIIntelligenceDetectionConfig(ctx)
		require.NoError(t, err)
		require.Equal(t, IntelligenceEngineLMDetector, config.Engine)
		require.False(t, config.Enabled)
		require.Equal(t, 17, config.IntervalMinutes)
		require.Equal(t, "lm-model", config.Rules[0].Model)
		require.Equal(t, raw, repo.values[SettingKeyOpenAIIntelligenceDetection])
	}
	settings := NewSettingService(&modelRouterBlockRepo{values: map[string]string{SettingKeyOpenAIIntelligenceDetection: `{"engine":"ModelTrace","enabled":true}`}}, nil)
	config, err := settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	require.NoError(t, err)
	require.False(t, config.Enabled)
	require.Empty(t, config.Rules)
}

func TestIntelligenceCanonicalAccountDoesNotAdoptRetiredPolicies(t *testing.T) {
	original := &Account{Extra: map[string]any{"intelligence_detection_modeltrace_config": map[string]any{"mode": "enabled"}, "intelligence_detection_config": map[string]any{"mode": "enabled"}}}
	view := IntelligenceAccountCanonicalView(original)
	mode, valid := IntelligenceAccountMode(view)
	require.True(t, valid)
	require.Equal(t, "inherit", mode)
	require.False(t, EffectiveIntelligenceAccountEnabled(view, true, false))
	view.Extra["note"] = "detached"
	require.NotContains(t, original.Extra, "note")
}

func TestIntelligenceTaskRejectsUnsupportedEngine(t *testing.T) {
	ctx := context.Background()
	store, _ := intelligenceTestStore(t)
	svc := NewOpenAIIntelligenceService(nil, store, nil, nil)
	id := uuid.NewString()
	for _, engine := range []string{"", "ModelTrace", "v1", "v2", "unknown"} {
		raw, err := json.Marshal(IntelligenceTaskSnapshot{Engine: engine, TaskID: id, AccountID: 42, Status: "completed"})
		require.NoError(t, err)
		require.NoError(t, store.client.Set(ctx, intelligenceTaskStorageKey(IntelligenceEngineLMDetector, id), raw, time.Minute).Err())
		task, err := svc.IntelligenceTask(ctx, 42, id)
		require.ErrorIs(t, err, ErrIntelligenceTaskNotFound)
		require.Nil(t, task)
		require.ErrorIs(t, svc.CancelIntelligenceTask(ctx, 42, id), ErrIntelligenceTaskNotFound)
		require.Zero(t, store.client.Exists(ctx, intelligenceTaskStorageKey(IntelligenceEngineLMDetector, id)+":cancel").Val())
	}
}
