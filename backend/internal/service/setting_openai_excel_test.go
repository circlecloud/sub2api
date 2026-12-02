package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestOpenAIExcelToolTransportConfigValidationAndExactSelection(t *testing.T) {
	defaults := DefaultOpenAIExcelToolTransportConfig()
	require.Equal(t, ExcelToolProtocolRAW, defaults.Default)
	require.Empty(t, defaults.Models)
	require.NotNil(t, defaults.Models)
	require.NoError(t, defaults.Validate())
	require.Equal(t, ExcelToolProtocolRAW, defaults.Resolve("anything"))

	var config OpenAIExcelToolTransportConfig
	require.NoError(t, json.Unmarshal([]byte(`{"default":"json","models":{"Custom-Model/SOL":"raw","custom-model/sol":"json","模型 ID":"raw"}}`), &config))
	require.Equal(t, ExcelToolProtocolRAW, config.Resolve("Custom-Model/SOL"))
	require.Equal(t, ExcelToolProtocolJSON, config.Resolve("CUSTOM-MODEL/SOL"))
	require.Equal(t, ExcelToolProtocolJSON, config.Resolve("Custom-Model"))
	require.Equal(t, ExcelToolProtocolRAW, config.Resolve("模型 ID"))
	clone := config.Clone()
	clone.Models["Custom-Model/SOL"] = ExcelToolProtocolJSON
	require.Equal(t, ExcelToolProtocolRAW, config.Resolve("Custom-Model/SOL"))

	for _, raw := range []string{
		`null`, `[]`, `"raw"`, `{}`, `{"default":"raw"}`, `{"models":{}}`,
		`{"default":"raw","models":null}`, `{"default":"raw","models":[]}`,
		`{"default":"raw","models":"raw"}`, `{"default":null,"models":{}}`,
		`{"default":1,"models":{}}`, `{"default":"RAW","models":{}}`,
		`{"default":"json_v1","models":{}}`, `{"default":"raw","models":{},"version":1}`,
		`{"default":"raw","models":{},"default":"json"}`,
		`{"default":"raw","models":{},"models":{}}`,
		`{"default":"raw","models":{"same":"raw","same":"json"}}`,
		`{"default":"raw","models":{"same":"raw","\u0073ame":"json"}}`,
		`{"default":"raw","models":{"":"raw"}}`,
		`{"default":"raw","models":{" leading":"raw"}}`,
		`{"default":"raw","models":{"trailing ":"raw"}}`,
		`{"default":"raw","models":{"\u00a0model":"raw"}}`,
		`{"default":"raw","models":{"control\nmodel":"raw"}}`,
		`{"default":"raw","models":{"control\u007fmodel":"raw"}}`,
		`{"default":"raw","models":{"model":"RAW"}}`,
		`{"default":"raw","models":{"model":null}}`,
		`{"default":"raw","models":{"model":{}}}`,
	} {
		t.Run(raw, func(t *testing.T) {
			var value OpenAIExcelToolTransportConfig
			require.Error(t, json.Unmarshal([]byte(raw), &value))
		})
	}
	invalid := defaults.Clone()
	invalid.Models[" leading"] = ExcelToolProtocolJSON
	require.Error(t, invalid.Validate())
}

func TestOpenAIExcelToolTransportInputPresence(t *testing.T) {
	for _, tc := range []struct {
		raw      string
		present  bool
		protocol ExcelToolProtocol
	}{
		{`{}`, false, ""},
		{`{"value":null}`, true, ExcelToolProtocolRAW},
		{`{"value":{"default":"json","models":{}}}`, true, ExcelToolProtocolJSON},
	} {
		var request struct {
			Value OpenAIExcelToolTransportInput `json:"value"`
		}
		require.NoError(t, json.Unmarshal([]byte(tc.raw), &request))
		require.Equal(t, tc.present, request.Value.Config != nil)
		if tc.present {
			require.Equal(t, tc.protocol, request.Value.Config.Default)
			require.NoError(t, request.Value.Config.Validate())
		}
	}
	var request struct {
		Value OpenAIExcelToolTransportInput `json:"value"`
	}
	require.Error(t, json.Unmarshal([]byte(`{"value":null,"value":{"default":"json","models":{}}}`), &request))
}

func TestOpenAIExcelToolTransportPersistencePresenceAndSnapshots(t *testing.T) {
	for _, entry := range []string{"general", "openai"} {
		t.Run(entry, func(t *testing.T) {
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
			stored := `{"default": "json", "models": {"Custom/SOL": "raw"}}`
			repo := &gatewayForwardingSettingRepoStub{values: map[string]string{SettingKeyOpenAIExcelToolTransport: stored}}
			svc := NewSettingService(repo, &config.Config{})
			update := svc.UpdateSettings
			if entry == "openai" {
				update = svc.UpdateOpenAISettings
			}
			original := svc.GetOpenAIExcelSettings(t.Context())
			require.Equal(t, ExcelToolProtocolRAW, original.ToolTransport.Resolve("Custom/SOL"))
			require.Equal(t, ExcelToolProtocolJSON, original.ToolTransport.Resolve("custom/sol"))
			loaded, err := svc.GetAllSettings(t.Context())
			require.NoError(t, err)
			require.False(t, loaded.OpenAIExcelToolTransportSet)
			loaded.OpenAIExcelToolTransport.Default = ExcelToolProtocolRAW
			loaded.OpenAIExcelBlankDeltaThreshold = 21
			require.NoError(t, update(t.Context(), loaded))
			require.Equal(t, stored, repo.values[SettingKeyOpenAIExcelToolTransport])
			require.Equal(t, ExcelToolProtocolJSON, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport.Default)

			replacement := OpenAIExcelToolTransportConfig{Default: ExcelToolProtocolRAW, Models: map[string]ExcelToolProtocol{"gpt-6.1-sol": ExcelToolProtocolJSON}}
			loaded, err = svc.GetAllSettings(t.Context())
			require.NoError(t, err)
			loaded.OpenAIExcelToolTransport = &replacement
			loaded.OpenAIExcelToolTransportSet = true
			require.NoError(t, update(t.Context(), loaded))
			inFlight := svc.GetOpenAIExcelSettings(t.Context())
			require.Equal(t, replacement, inFlight.ToolTransport)
			copied := &SystemSettings{}
			copyOpenAISettings(copied, loaded)
			copied.OpenAIExcelToolTransport.Models["gpt-6.1-sol"] = ExcelToolProtocolRAW
			require.Equal(t, ExcelToolProtocolJSON, loaded.OpenAIExcelToolTransport.Resolve("gpt-6.1-sol"))
			snapshot := svc.GetOpenAIExcelSettings(t.Context())
			snapshot.ToolTransport.Models["gpt-6.1-sol"] = ExcelToolProtocolRAW
			require.Equal(t, ExcelToolProtocolJSON, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport.Resolve("gpt-6.1-sol"))
			require.NoError(t, svc.UpdateOpenAIExcelModelList(t.Context(), "free", []string{"gpt-6-luna"}))
			require.Equal(t, ExcelToolProtocolJSON, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport.Resolve("gpt-6.1-sol"))

			cleared := DefaultOpenAIExcelToolTransportConfig()
			cleared.Default = ExcelToolProtocolJSON
			loaded, err = svc.GetAllSettings(t.Context())
			require.NoError(t, err)
			loaded.OpenAIExcelToolTransport, loaded.OpenAIExcelToolTransportSet = &cleared, true
			require.NoError(t, update(t.Context(), loaded))
			require.Empty(t, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport.Models)
			require.Equal(t, ExcelToolProtocolJSON, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport.Default)
			loaded, err = svc.GetAllSettings(t.Context())
			require.NoError(t, err)
			loaded.OpenAIExcelToolTransport, loaded.OpenAIExcelToolTransportSet = nil, true
			require.NoError(t, update(t.Context(), loaded))
			require.Equal(t, DefaultOpenAIExcelToolTransportConfig(), svc.GetOpenAIExcelSettings(t.Context()).ToolTransport)
			require.Equal(t, ExcelToolProtocolJSON, inFlight.ToolTransport.Resolve("gpt-6.1-sol"))
			require.Equal(t, ExcelToolProtocolRAW, original.ToolTransport.Resolve("Custom/SOL"))
			require.Equal(t, ExcelToolProtocolJSON, original.ToolTransport.Default)
		})
	}
}

type excelToolTransportInterleavingRepo struct {
	*gatewayForwardingSettingRepoStub
	beforeUnrelatedWrite func()
	getMultipleErr       error
}

func (repo *excelToolTransportInterleavingRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	if repo.getMultipleErr != nil {
		return nil, repo.getMultipleErr
	}
	return repo.gatewayForwardingSettingRepoStub.GetMultiple(ctx, keys)
}

func (repo *excelToolTransportInterleavingRepo) SetMultiple(ctx context.Context, updates map[string]string) error {
	if _, writesTransport := updates[SettingKeyOpenAIExcelToolTransport]; !writesTransport && repo.beforeUnrelatedWrite != nil {
		hook := repo.beforeUnrelatedWrite
		repo.beforeUnrelatedWrite = nil
		hook()
	}
	return repo.gatewayForwardingSettingRepoStub.SetMultiple(ctx, updates)
}

func TestOpenAIExcelToolTransportConcurrentUnrelatedUpdatePreservesCache(t *testing.T) {
	for _, readFailure := range []bool{false, true} {
		t.Run(fmtBool(readFailure), func(t *testing.T) {
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
			repo := &excelToolTransportInterleavingRepo{gatewayForwardingSettingRepoStub: &gatewayForwardingSettingRepoStub{values: map[string]string{
				SettingKeyOpenAIExcelToolTransport: `{"default":"raw","models":{}}`,
			}}}
			svc := NewSettingService(repo, &config.Config{})
			require.Equal(t, ExcelToolProtocolRAW, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport.Default)
			var observed []ExcelToolProtocol
			svc.SetOnUpdateCallback(func() {
				observed = append(observed, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport.Default)
			})
			replacement := DefaultOpenAIExcelToolTransportConfig()
			replacement.Default = ExcelToolProtocolJSON
			replacementSettings, err := svc.GetAllSettings(t.Context())
			require.NoError(t, err)
			replacementSettings.OpenAIExcelToolTransport, replacementSettings.OpenAIExcelToolTransportSet = &replacement, true
			unrelatedSettings, err := svc.GetAllSettings(t.Context())
			require.NoError(t, err)
			unrelatedSettings.OpenAIExcelBlankDeltaThreshold = 27
			repo.beforeUnrelatedWrite = func() {
				// The unrelated update already read RAW. Complete the JSON update before
				// allowing it to write and refresh its remaining settings.
				require.NoError(t, svc.UpdateOpenAISettings(t.Context(), replacementSettings))
				require.Equal(t, ExcelToolProtocolJSON, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport.Default)
				if readFailure {
					repo.getMultipleErr = errors.New("temporary settings read failure")
				}
			}
			require.NoError(t, svc.UpdateOpenAISettings(t.Context(), unrelatedSettings))
			require.JSONEq(t, `{"default":"json","models":{}}`, repo.values[SettingKeyOpenAIExcelToolTransport])
			require.Equal(t, []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolJSON}, observed)
			current := svc.GetOpenAIExcelSettings(t.Context())
			require.Equal(t, ExcelToolProtocolJSON, current.ToolTransport.Default)
			require.False(t, current.ConfigUnavailable)
			if readFailure {
				repo.getMultipleErr = nil
				expireGatewayForwardingSettingsCache()
			}
			require.Equal(t, 27, svc.GetOpenAIExcelSettings(t.Context()).BlankDeltaThreshold)
		})
	}
}

func TestOpenAIExcelToolTransportUnrelatedUpdateReadFailurePreservesSnapshot(t *testing.T) {
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
	repo := &openAIExcelFailingSettingsRepo{gatewayForwardingSettingRepoStub: &gatewayForwardingSettingRepoStub{values: map[string]string{
		SettingKeyOpenAIExcelToolTransport:      `{"default":"json","models":{"Custom/SOL":"raw"}}`,
		SettingKeyOpenAIExcelFastBillingEnabled: "true",
	}}}
	svc := NewSettingService(repo, &config.Config{})
	original := svc.GetOpenAIExcelSettings(t.Context())
	loaded, err := svc.GetAllSettings(t.Context())
	require.NoError(t, err)
	loaded.OpenAIHideGroupNameInErrors = true
	svc.SetOnUpdateCallback(func() { repo.getMultipleErr = errors.New("temporary settings read failure") })
	require.NoError(t, svc.UpdateOpenAISettings(t.Context(), loaded))
	readsBefore := repo.getMultipleCalls
	snapshot := svc.GetOpenAIExcelSettings(t.Context())
	require.Greater(t, repo.getMultipleCalls, readsBefore)
	require.Equal(t, original, snapshot)
	require.NoError(t, snapshot.ToolTransport.Validate())
	require.Equal(t, ExcelToolProtocolJSON, snapshot.ToolTransport.Default)
	require.False(t, snapshot.ConfigUnavailable)
}

func TestOpenAIExcelToolTransportCorruptStorageRepair(t *testing.T) {
	for _, entry := range []string{"general", "openai"} {
		for _, raw := range []string{"", "broken", "null", `{"default":"raw"}`, `{"default":"raw","models":{"same":"raw","same":"json"}}`} {
			t.Run(entry+"/"+raw, func(t *testing.T) {
				gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
				t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
				repo := &gatewayForwardingSettingRepoStub{values: map[string]string{SettingKeyOpenAIExcelToolTransport: raw}}
				svc := NewSettingService(repo, &config.Config{})
				update := svc.UpdateSettings
				if entry == "openai" {
					update = svc.UpdateOpenAISettings
				}
				require.Error(t, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport.Validate())
				require.Empty(t, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport.Resolve("model"))
				loaded, err := svc.GetAllSettings(t.Context())
				require.NoError(t, err)
				loaded.OpenAIExcelBlankDeltaThreshold = 22
				require.NoError(t, update(t.Context(), loaded))
				require.Equal(t, raw, repo.values[SettingKeyOpenAIExcelToolTransport])
				require.Error(t, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport.Validate())
				replacement := DefaultOpenAIExcelToolTransportConfig()
				replacement.Default = ExcelToolProtocolJSON
				loaded, err = svc.GetAllSettings(t.Context())
				require.NoError(t, err)
				loaded.OpenAIExcelToolTransport, loaded.OpenAIExcelToolTransportSet = &replacement, true
				require.NoError(t, update(t.Context(), loaded))
				require.NoError(t, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport.Validate())
				require.Equal(t, ExcelToolProtocolJSON, svc.GetOpenAIExcelSettings(t.Context()).ToolTransport.Default)
			})
		}
	}
}

type openAIExcelFailingSettingsRepo struct {
	*gatewayForwardingSettingRepoStub
	getMultipleErr   error
	getMultipleCalls int
}

func (s *openAIExcelFailingSettingsRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	s.getMultipleCalls++
	if s.getMultipleErr != nil {
		return nil, s.getMultipleErr
	}
	return s.gatewayForwardingSettingRepoStub.GetMultiple(ctx, keys)
}

func TestOpenAIExcelSettingsExpiredCacheReadFailurePreservesSnapshot(t *testing.T) {
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
	repo := &openAIExcelFailingSettingsRepo{gatewayForwardingSettingRepoStub: &gatewayForwardingSettingRepoStub{values: map[string]string{
		SettingKeyOpenAIExcelToolFilter:              `{"mode":"blacklist","names":["shell"]}`,
		SettingKeyOpenAIExcelProtocolRepairEnabled:   "true",
		SettingKeyOpenAIExcelFastBillingEnabled:      "true",
		SettingKeyOpenAIExcelFastBillingModels:       `["fast-model"]`,
		SettingKeyOpenAIExcelFreeModels:              `["free-model"]`,
		SettingKeyOpenAIExcelPaidModels:              `["paid-model"]`,
		SettingKeyOpenAIExcelContextCompactThreshold: "50000",
		SettingKeyOpenAIExcelRetryIntervals:          "[2,3]",
		SettingKeyOpenAIExcelRetryStatusCodes:        "[429,503]",
		SettingKeyOpenAIExcelRetrySSEErrorCodes:      `["busy"]`,
		SettingKeyOpenAIExcelTempUnschedulableRules:  `[{"error_code":503,"duration_minutes":4}]`,
		SettingKeyOpenAIExcelBlankDeltaThreshold:     "50",
		SettingKeyOpenAIExcelBlankDeltaAction:        "error",
	}}}
	svc := NewSettingService(repo, &config.Config{})
	original := svc.GetOpenAIExcelSettings(t.Context())
	require.Equal(t, []string{"shell"}, original.ToolFilter.Names)
	require.True(t, original.FastBillingEnabled)
	expireGatewayForwardingSettingsCache()
	repo.getMultipleErr = errors.New("settings temporarily unavailable")
	repo.values = map[string]string{SettingKeyOpenAIExcelFastBillingEnabled: "false"}
	fallback := svc.GetOpenAIExcelSettings(t.Context())
	require.Equal(t, original, fallback)
	require.False(t, fallback.ConfigUnavailable)
	require.Equal(t, 2, repo.getMultipleCalls)
	fallback.ToolFilter.Names[0] = "changed"
	fallback.FastBillingModels[0] = "changed"
	fallback.RetryIntervals[0] = 99
	fallback.TempUnschedulableRules[0].DurationMinutes = 99
	require.Equal(t, original, svc.GetOpenAIExcelSettings(t.Context()))
	require.Equal(t, 2, repo.getMultipleCalls)
	expireGatewayForwardingSettingsCache()
	repo.getMultipleErr = nil
	recovered := svc.GetOpenAIExcelSettings(t.Context())
	require.Equal(t, DefaultOpenAIExcelToolFilterConfig(), recovered.ToolFilter)
	require.False(t, recovered.FastBillingEnabled)
	require.False(t, recovered.ConfigUnavailable)
	require.Equal(t, []string{"shell"}, original.ToolFilter.Names)
	require.True(t, original.FastBillingEnabled)
}

func TestOpenAIExcelSettingsColdReadFailureUnavailable(t *testing.T) {
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
	repo := &openAIExcelFailingSettingsRepo{
		gatewayForwardingSettingRepoStub: &gatewayForwardingSettingRepoStub{values: map[string]string{
			SettingKeyOpenAIExcelToolFilter: `{"mode":"blacklist","names":["shell"]}`,
		}},
		getMultipleErr: errors.New("settings unavailable"),
	}
	svc := NewSettingService(repo, &config.Config{})
	unavailable := svc.GetOpenAIExcelSettings(t.Context())
	require.True(t, unavailable.ConfigUnavailable)
	require.Equal(t, unavailable, svc.GetOpenAIExcelSettings(t.Context()))
	require.Equal(t, 1, repo.getMultipleCalls)
	encoded, err := json.Marshal(unavailable)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "ConfigUnavailable")
	require.False(t, (*SettingService)(nil).GetOpenAIExcelSettings(t.Context()).ConfigUnavailable)
	require.False(t, NewSettingService(nil, &config.Config{}).GetOpenAIExcelSettings(t.Context()).ConfigUnavailable)
	expireGatewayForwardingSettingsCache()
	require.True(t, svc.GetOpenAIExcelSettings(t.Context()).ConfigUnavailable)
	expireGatewayForwardingSettingsCache()
	repo.getMultipleErr = nil
	recovered := svc.GetOpenAIExcelSettings(t.Context())
	require.False(t, recovered.ConfigUnavailable)
	require.Equal(t, []string{"shell"}, recovered.ToolFilter.Names)
	require.True(t, unavailable.ConfigUnavailable)
}

func TestOpenAIExcelProtocolRepairDefaultsAndParsing(t *testing.T) {
	require.False(t, defaultOpenAIExcelSettings().ProtocolRepairEnabled)
	require.False(t, (*SettingService)(nil).GetOpenAIExcelSettings(context.Background()).ProtocolRepairEnabled)
	for _, raw := range []string{"", "false", "TRUE", "1", " true ", "invalid"} {
		require.False(t, parseOpenAIExcelSettings(map[string]string{SettingKeyOpenAIExcelProtocolRepairEnabled: raw}).ProtocolRepairEnabled, raw)
	}
	require.True(t, parseOpenAIExcelSettings(map[string]string{SettingKeyOpenAIExcelProtocolRepairEnabled: "true"}).ProtocolRepairEnabled)
	for _, enabled := range []bool{false, true} {
		settings := &SystemSettings{OpenAIExcelProtocolRepairEnabled: &enabled}
		require.Equal(t, enabled, openAIExcelSettingsFromSystem(settings).ProtocolRepairEnabled)
		updates := map[string]string{}
		require.NoError(t, appendOpenAIExcelSettingsUpdates(updates, settings))
		require.Equal(t, map[string]string{SettingKeyOpenAIExcelProtocolRepairEnabled: fmtBool(enabled)}, updates)
		copied := &SystemSettings{}
		copyOpenAISettings(copied, settings)
		require.NotSame(t, settings.OpenAIExcelProtocolRepairEnabled, copied.OpenAIExcelProtocolRepairEnabled)
		require.Equal(t, enabled, *copied.OpenAIExcelProtocolRepairEnabled)
		*copied.OpenAIExcelProtocolRepairEnabled = !enabled
		require.Equal(t, enabled, *settings.OpenAIExcelProtocolRepairEnabled)
		copyOpenAISettings(settings, &SystemSettings{})
		require.Equal(t, enabled, *settings.OpenAIExcelProtocolRepairEnabled)
	}
	updates := map[string]string{}
	require.NoError(t, appendOpenAIExcelSettingsUpdates(updates, &SystemSettings{}))
	require.NotContains(t, updates, SettingKeyOpenAIExcelProtocolRepairEnabled)
	copied := &SystemSettings{}
	copyOpenAISettings(copied, &SystemSettings{})
	require.Nil(t, copied.OpenAIExcelProtocolRepairEnabled)
}

func TestOpenAIExcelCapturePersistenceAndColdStart(t *testing.T) {
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
	repo := &gatewayForwardingSettingRepoStub{values: make(map[string]string)}
	settings := NewSettingService(repo, &config.Config{})
	assertGates := func(instance *SettingService, wantText, wantImage bool) {
		t.Helper()
		text, image := instance.GetOpenAIExcelCaptureSettings(t.Context())
		require.Equal(t, wantText, text)
		require.Equal(t, wantImage, image)
	}
	assertGates(settings, false, false)
	stale, err := settings.GetAllSettings(t.Context())
	require.NoError(t, err)
	require.NoError(t, settings.UpdateOpenAISettingsWithAdditionalUpdates(t.Context(), stale, map[string]string{
		SettingKeyOpenAIExcelCaptureTextEnabled: "true",
	}))
	assertGates(settings, true, false)
	require.NoError(t, settings.UpdateOpenAISettingsWithAdditionalUpdates(t.Context(), stale, map[string]string{
		SettingKeyOpenAIExcelCaptureImageEnabled: "true",
	}))
	assertGates(settings, true, true)
	require.NoError(t, settings.UpdateSettings(t.Context(), stale))
	assertGates(settings, true, true)

	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	restarted := NewSettingService(repo, &config.Config{})
	assertGates(restarted, true, true)
	require.NoError(t, restarted.UpdateOpenAISettingsWithAdditionalUpdates(t.Context(), stale, map[string]string{
		SettingKeyOpenAIExcelCaptureTextEnabled: "false",
	}))
	assertGates(restarted, false, true)
}

func TestOpenAIExcelProtocolRepairPersistenceAndSnapshots(t *testing.T) {
	for _, entry := range []string{"general", "openai"} {
		t.Run(entry, func(t *testing.T) {
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
			repo := &gatewayForwardingSettingRepoStub{values: map[string]string{}}
			svc := NewSettingService(repo, &config.Config{})
			ctx := context.Background()
			update := svc.UpdateSettings
			if entry == "openai" {
				update = svc.UpdateOpenAISettings
			}
			require.False(t, svc.GetOpenAIExcelSettings(ctx).ProtocolRepairEnabled)
			loaded, err := svc.GetAllSettings(ctx)
			require.NoError(t, err)
			require.NotNil(t, loaded.OpenAIExcelProtocolRepairEnabled)
			require.False(t, *loaded.OpenAIExcelProtocolRepairEnabled)
			require.NotContains(t, repo.values, SettingKeyOpenAIExcelProtocolRepairEnabled)
			omitted := *loaded
			omitted.OpenAIExcelProtocolRepairEnabled = nil
			require.NoError(t, update(ctx, &omitted))
			require.NotContains(t, repo.values, SettingKeyOpenAIExcelProtocolRepairEnabled)
			enabled := true
			loaded.OpenAIExcelProtocolRepairEnabled = &enabled
			require.NoError(t, update(ctx, loaded))
			require.Equal(t, "true", repo.values[SettingKeyOpenAIExcelProtocolRepairEnabled])
			inFlight := svc.GetOpenAIExcelSettings(ctx)
			require.True(t, inFlight.ProtocolRepairEnabled)
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			require.True(t, svc.GetOpenAIExcelSettings(ctx).ProtocolRepairEnabled)
			loaded.OpenAIExcelProtocolRepairEnabled = nil
			require.NoError(t, update(ctx, loaded))
			require.NoError(t, update(ctx, &omitted))
			require.Equal(t, "true", repo.values[SettingKeyOpenAIExcelProtocolRepairEnabled])
			require.True(t, svc.GetOpenAIExcelSettings(ctx).ProtocolRepairEnabled)
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			require.True(t, svc.GetOpenAIExcelSettings(ctx).ProtocolRepairEnabled)
			disabled := false
			loaded.OpenAIExcelProtocolRepairEnabled = &disabled
			require.NoError(t, update(ctx, loaded))
			require.Equal(t, "false", repo.values[SettingKeyOpenAIExcelProtocolRepairEnabled])
			require.False(t, svc.GetOpenAIExcelSettings(ctx).ProtocolRepairEnabled)
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			require.False(t, svc.GetOpenAIExcelSettings(ctx).ProtocolRepairEnabled)
			require.True(t, inFlight.ProtocolRepairEnabled)
			loaded, err = svc.GetAllSettings(ctx)
			require.NoError(t, err)
			require.NotNil(t, loaded.OpenAIExcelProtocolRepairEnabled)
			require.False(t, *loaded.OpenAIExcelProtocolRepairEnabled)
			require.NoError(t, update(ctx, loaded))
			require.Equal(t, "false", repo.values[SettingKeyOpenAIExcelProtocolRepairEnabled])
		})
	}
}

func TestOpenAIExcelTempUnschedulableRulesValidation(t *testing.T) {
	maxMinutes := int((1<<63 - 1) / int64(time.Minute))
	for _, rules := range [][]TempUnschedulableRule{
		nil, {},
		{{ErrorCode: 0, DurationMinutes: 1}},
		{{ErrorCode: 100, DurationMinutes: 1, Scope: TempUnschedScopeAccount}},
		{{ErrorCode: 599, DurationMinutes: maxMinutes, Keywords: []string{}, Scope: TempUnschedScopeModel}},
	} {
		settings := defaultOpenAIExcelSettings()
		settings.TempUnschedulableRules = rules
		require.NoError(t, settings.Validate())
	}
	for _, rule := range []TempUnschedulableRule{
		{ErrorCode: -1, DurationMinutes: 1},
		{ErrorCode: 1, DurationMinutes: 1},
		{ErrorCode: 99, DurationMinutes: 1},
		{ErrorCode: 600, DurationMinutes: 1},
		{ErrorCode: 503, DurationMinutes: 0},
		{ErrorCode: 503, DurationMinutes: -1},
		{ErrorCode: 503, DurationMinutes: maxMinutes + 1},
		{ErrorCode: 503, DurationMinutes: 1, Scope: "global"},
	} {
		settings := defaultOpenAIExcelSettings()
		settings.TempUnschedulableRules = []TempUnschedulableRule{{ErrorCode: 503, DurationMinutes: 1}, rule}
		require.Error(t, settings.Validate(), "%+v", rule)
		updates := map[string]string{"keep": "original"}
		require.Error(t, appendOpenAIExcelSettingsUpdates(updates, &SystemSettings{OpenAIExcelTempUnschedulableRules: settings.TempUnschedulableRules}))
		require.Equal(t, map[string]string{"keep": "original"}, updates)
	}
}

func TestOpenAIExcelTempUnschedulableRulesParsing(t *testing.T) {
	t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
	for _, raw := range []string{
		"", "null", "false", "{}", "[]", "[null]", `[{}]`,
		`[{"duration_minutes":1}]`,
		`[{"error_code":null,"duration_minutes":1}]`,
		`[{"error_code":0.0,"duration_minutes":1}]`,
		`[{"error_code":503.5,"duration_minutes":1}]`,
		`[{"error_code":"0","duration_minutes":1}]`,
		`[{"error_code":false,"duration_minutes":1}]`,
		`[{"error_code":503,"duration_minutes":1},{"duration_minutes":1}]`,
		`[{"error_code":503,"duration_minutes":1},{"error_code":null,"duration_minutes":1}]`,
		`[{"error_code":503,"duration_minutes":1},{"error_code":0.0,"duration_minutes":1}]`,
		`[{"error_code":503,"duration_minutes":1},{"error_code":600,"duration_minutes":1}]`,
	} {
		values := map[string]string{SettingKeyOpenAIExcelTempUnschedulableRules: raw}
		settings := parseOpenAIExcelSettings(values)
		require.Equal(t, []TempUnschedulableRule{}, settings.TempUnschedulableRules, raw)
		gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
		svc := NewSettingService(&gatewayForwardingSettingRepoStub{values: values}, &config.Config{})
		require.Equal(t, []TempUnschedulableRule{}, svc.GetOpenAIExcelSettings(context.Background()).TempUnschedulableRules, raw)
		loaded, err := svc.GetAllSettings(context.Background())
		require.NoError(t, err)
		require.Equal(t, []TempUnschedulableRule{}, loaded.OpenAIExcelTempUnschedulableRules, raw)
	}
	rules := []TempUnschedulableRule{{ErrorCode: 0, DurationMinutes: 2, Keywords: []string{}}, {ErrorCode: 503, Keywords: []string{"capacity"}, DurationMinutes: 3, Scope: TempUnschedScopeModel}}
	encoded, err := json.Marshal(rules)
	require.NoError(t, err)
	settings := parseOpenAIExcelSettings(map[string]string{SettingKeyOpenAIExcelTempUnschedulableRules: string(encoded)})
	require.Equal(t, rules, settings.TempUnschedulableRules)
	require.Equal(t, []TempUnschedulableRule{}, cloneOpenAIExcelTempUnschedulableRules(nil))
}

func TestOpenAIExcelTempUnschedulableRulesPersistenceAndSnapshots(t *testing.T) {
	for _, entry := range []string{"general", "openai"} {
		t.Run(entry, func(t *testing.T) {
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
			repo := &gatewayForwardingSettingRepoStub{values: map[string]string{}}
			svc := NewSettingService(repo, &config.Config{})
			ctx := context.Background()
			update := svc.UpdateSettings
			if entry == "openai" {
				update = svc.UpdateOpenAISettings
			}
			require.Equal(t, []TempUnschedulableRule{}, svc.GetOpenAIExcelSettings(ctx).TempUnschedulableRules)
			settings, err := svc.GetAllSettings(ctx)
			require.NoError(t, err)
			require.Equal(t, []TempUnschedulableRule{}, settings.OpenAIExcelTempUnschedulableRules)
			want := []TempUnschedulableRule{{ErrorCode: 503, Keywords: []string{"capacity"}, DurationMinutes: 2, Description: "busy", Scope: TempUnschedScopeModel}, {ErrorCode: 0, Keywords: []string{}, DurationMinutes: 1}}
			settings.OpenAIExcelTempUnschedulableRules = cloneOpenAIExcelTempUnschedulableRules(want)
			require.NoError(t, update(ctx, settings))
			require.Equal(t, want, svc.GetOpenAIExcelSettings(ctx).TempUnschedulableRules)
			encoded, err := json.Marshal(want)
			require.NoError(t, err)
			require.JSONEq(t, string(encoded), repo.values[SettingKeyOpenAIExcelTempUnschedulableRules])
			settings.OpenAIExcelTempUnschedulableRules[0].Keywords[0] = "input changed"
			snapshot := svc.GetOpenAIExcelSettings(ctx)
			snapshot.TempUnschedulableRules[0].ErrorCode = 429
			snapshot.TempUnschedulableRules[0].Keywords[0] = "snapshot changed"
			require.Equal(t, want, svc.GetOpenAIExcelSettings(ctx).TempUnschedulableRules)
			loaded, err := svc.GetAllSettings(ctx)
			require.NoError(t, err)
			copied := &SystemSettings{}
			copyOpenAISettings(copied, loaded)
			copied.OpenAIExcelTempUnschedulableRules[0].ErrorCode = 429
			copied.OpenAIExcelTempUnschedulableRules[0].Keywords[0] = "copy changed"
			fromSystem := openAIExcelSettingsFromSystem(loaded)
			fromSystem.TempUnschedulableRules[0].Keywords[0] = "system snapshot changed"
			require.Equal(t, want, loaded.OpenAIExcelTempUnschedulableRules)
			loaded.OpenAIExcelTempUnschedulableRules = nil
			require.NoError(t, update(ctx, loaded))
			require.Equal(t, want, svc.GetOpenAIExcelSettings(ctx).TempUnschedulableRules)
			loaded.OpenAIExcelBlankDeltaThreshold = 20
			require.NoError(t, svc.UpdateSettings(ctx, loaded))
			require.Equal(t, want, svc.GetOpenAIExcelSettings(ctx).TempUnschedulableRules)
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			require.Equal(t, want, svc.GetOpenAIExcelSettings(ctx).TempUnschedulableRules)
			before, err := repo.GetAll(ctx)
			require.NoError(t, err)
			invalid := *loaded
			invalid.OpenAIExcelBlankDeltaThreshold = 30
			invalid.OpenAIExcelTempUnschedulableRules = []TempUnschedulableRule{want[0], {ErrorCode: 600, DurationMinutes: 1}}
			require.ErrorContains(t, update(ctx, &invalid), "Excel temporary unschedulable error codes")
			require.Equal(t, before, repo.values)
			require.Equal(t, want, svc.GetOpenAIExcelSettings(ctx).TempUnschedulableRules)
			loaded.OpenAIExcelTempUnschedulableRules = []TempUnschedulableRule{}
			require.NoError(t, update(ctx, loaded))
			require.Equal(t, "[]", repo.values[SettingKeyOpenAIExcelTempUnschedulableRules])
			require.Equal(t, []TempUnschedulableRule{}, svc.GetOpenAIExcelSettings(ctx).TempUnschedulableRules)
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			require.Equal(t, []TempUnschedulableRule{}, svc.GetOpenAIExcelSettings(ctx).TempUnschedulableRules)
		})
	}
}

func TestOpenAIExcelRetryConditionsValidation(t *testing.T) {
	for _, statuses := range [][]int{nil, {}, {400, 429, 599}, {429, 429}} {
		s := defaultOpenAIExcelSettings()
		s.RetryStatusCodes = statuses
		require.NoError(t, s.Validate())
	}
	for _, statuses := range [][]int{{0}, {399}, {600}, make([]int, 21)} {
		s := defaultOpenAIExcelSettings()
		s.RetryStatusCodes = statuses
		require.Error(t, s.Validate())
	}
	for _, codes := range [][]string{nil, {}, {" rate_limit_exceeded ", "Rate_Limit_Exceeded"}, {strings.Repeat("错", 128)}} {
		s := defaultOpenAIExcelSettings()
		s.RetrySSEErrorCodes = codes
		require.NoError(t, s.Validate())
	}
	for _, codes := range [][]string{{""}, {" \t"}, {strings.Repeat("a", 129)}, make([]string, 21)} {
		s := defaultOpenAIExcelSettings()
		s.RetrySSEErrorCodes = codes
		require.Error(t, s.Validate())
	}
}

func TestOpenAIExcelRetrySettingsParsing(t *testing.T) {
	const oldKey = "openai_excel_rate_limit_retry_intervals"
	defaults := defaultOpenAIExcelSettings()
	require.Equal(t, []int{}, defaults.RetryIntervals)
	require.Equal(t, []int{429}, defaults.RetryStatusCodes)
	require.Equal(t, []string{"rate_limit_exceeded"}, defaults.RetrySSEErrorCodes)
	require.Equal(t, defaults, parseOpenAIExcelSettings(map[string]string{oldKey: "[1,2]"}))
	values := map[string]string{
		oldKey:                                  "[300]",
		SettingKeyOpenAIExcelRetryIntervals:     "[3,1,1]",
		SettingKeyOpenAIExcelRetryStatusCodes:   "[503,429,503]",
		SettingKeyOpenAIExcelRetrySSEErrorCodes: `[" busy ","busy","Busy"]`,
	}
	s := parseOpenAIExcelSettings(values)
	require.Equal(t, []int{3, 1, 1}, s.RetryIntervals)
	require.Equal(t, []int{503, 429}, s.RetryStatusCodes)
	require.Equal(t, []string{"busy", "Busy"}, s.RetrySSEErrorCodes)
	for _, raw := range []string{"", "null", "{}", "[null]", "[true]", "[1.5]"} {
		require.Equal(t, defaults, parseOpenAIExcelSettings(map[string]string{
			SettingKeyOpenAIExcelRetryIntervals:     raw,
			SettingKeyOpenAIExcelRetryStatusCodes:   raw,
			SettingKeyOpenAIExcelRetrySSEErrorCodes: raw,
		}), raw)
	}
	empty := parseOpenAIExcelSettings(map[string]string{
		SettingKeyOpenAIExcelRetryIntervals:     "[]",
		SettingKeyOpenAIExcelRetryStatusCodes:   "[]",
		SettingKeyOpenAIExcelRetrySSEErrorCodes: "[]",
	})
	require.Equal(t, []int{}, empty.RetryIntervals)
	require.Equal(t, []int{}, empty.RetryStatusCodes)
	require.Equal(t, []string{}, empty.RetrySSEErrorCodes)
	require.Equal(t, defaults, openAIExcelSettingsFromSystem(&SystemSettings{}))
	require.Equal(t, empty, openAIExcelSettingsFromSystem(&SystemSettings{OpenAIExcelRetryIntervals: []int{}, OpenAIExcelRetryStatusCodes: []int{}, OpenAIExcelRetrySSEErrorCodes: []string{}}))
}

func TestOpenAIExcelRetrySettingsPersistenceAndSnapshots(t *testing.T) {
	for _, entry := range []string{"general", "openai"} {
		t.Run(entry, func(t *testing.T) {
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
			const oldKey = "openai_excel_rate_limit_retry_intervals"
			repo := &gatewayForwardingSettingRepoStub{values: map[string]string{oldKey: "[300]"}}
			svc := NewSettingService(repo, &config.Config{})
			ctx := context.Background()
			update := svc.UpdateSettings
			if entry == "openai" {
				update = svc.UpdateOpenAISettings
			}
			require.Equal(t, defaultOpenAIExcelSettings(), svc.GetOpenAIExcelSettings(ctx))
			settings, err := svc.GetAllSettings(ctx)
			require.NoError(t, err)
			settings.OpenAIExcelRetryIntervals = []int{3, 1, 1}
			settings.OpenAIExcelRetryStatusCodes = []int{503, 429, 503}
			settings.OpenAIExcelRetrySSEErrorCodes = []string{" busy ", "busy", "Busy"}
			require.NoError(t, update(ctx, settings))
			want := svc.GetOpenAIExcelSettings(ctx)
			require.Equal(t, []int{3, 1, 1}, want.RetryIntervals)
			require.Equal(t, []int{503, 429}, want.RetryStatusCodes)
			require.Equal(t, []string{"busy", "Busy"}, want.RetrySSEErrorCodes)
			require.Equal(t, "[503,429]", repo.values[SettingKeyOpenAIExcelRetryStatusCodes])
			require.Equal(t, `["busy","Busy"]`, repo.values[SettingKeyOpenAIExcelRetrySSEErrorCodes])
			settings.OpenAIExcelRetryStatusCodes[0] = 400
			settings.OpenAIExcelRetrySSEErrorCodes[0] = "changed"
			snapshot := svc.GetOpenAIExcelSettings(ctx)
			snapshot.RetryIntervals[0] = 9
			snapshot.RetryStatusCodes[0] = 400
			snapshot.RetrySSEErrorCodes[0] = "changed"
			require.Equal(t, want, svc.GetOpenAIExcelSettings(ctx))
			loaded, err := svc.GetAllSettings(ctx)
			require.NoError(t, err)
			copied := &SystemSettings{}
			copyOpenAISettings(copied, loaded)
			copied.OpenAIExcelRetryStatusCodes[0] = 400
			copied.OpenAIExcelRetrySSEErrorCodes[0] = "changed"
			require.Equal(t, want, openAIExcelSettingsFromSystem(loaded))
			loaded.OpenAIExcelRetryIntervals = nil
			loaded.OpenAIExcelRetryStatusCodes = nil
			loaded.OpenAIExcelRetrySSEErrorCodes = nil
			require.NoError(t, update(ctx, loaded))
			require.Equal(t, want, svc.GetOpenAIExcelSettings(ctx))
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			require.Equal(t, want, svc.GetOpenAIExcelSettings(ctx))
			for _, invalid := range []*SystemSettings{
				{OpenAIExcelRetryIntervals: []int{301}},
				{OpenAIExcelRetryStatusCodes: []int{200}},
				{OpenAIExcelRetrySSEErrorCodes: []string{" "}},
			} {
				require.Error(t, update(ctx, invalid))
				require.Equal(t, want, svc.GetOpenAIExcelSettings(ctx))
				require.Equal(t, want, parseOpenAIExcelSettings(repo.values))
			}
			loaded.OpenAIExcelRetryStatusCodes = []int{}
			require.NoError(t, update(ctx, loaded))
			want.RetryStatusCodes = []int{}
			require.Equal(t, want, svc.GetOpenAIExcelSettings(ctx))
			loaded.OpenAIExcelRetrySSEErrorCodes = []string{}
			loaded.OpenAIExcelRetryIntervals = []int{}
			require.NoError(t, update(ctx, loaded))
			require.Equal(t, "[]", repo.values[SettingKeyOpenAIExcelRetryIntervals])
			require.Equal(t, "[]", repo.values[SettingKeyOpenAIExcelRetryStatusCodes])
			require.Equal(t, "[]", repo.values[SettingKeyOpenAIExcelRetrySSEErrorCodes])
			require.Equal(t, "[300]", repo.values[oldKey])
			require.Equal(t, []string{}, svc.GetOpenAIExcelSettings(ctx).RetrySSEErrorCodes)
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			require.Equal(t, []int{}, svc.GetOpenAIExcelSettings(ctx).RetryStatusCodes)
			require.Equal(t, []string{}, svc.GetOpenAIExcelSettings(ctx).RetrySSEErrorCodes)
		})
	}
}

func TestOpenAIExcelSettingsDefaultsAndValidation(t *testing.T) {
	require.Equal(t, 10, defaultOpenAIExcelSettings().BlankDeltaThreshold)
	require.Equal(t, "complete_tools", defaultOpenAIExcelSettings().BlankDeltaAction)
	for _, value := range []string{"", "invalid", "0", "-1", "10001"} {
		settings := parseOpenAIExcelSettings(map[string]string{SettingKeyOpenAIExcelBlankDeltaThreshold: value})
		require.Equal(t, 10, settings.BlankDeltaThreshold, value)
	}
	for _, threshold := range []int{1, 50, 100, 10000} {
		settings := parseOpenAIExcelSettings(map[string]string{SettingKeyOpenAIExcelBlankDeltaThreshold: fmtInt(threshold)})
		require.Equal(t, threshold, settings.BlankDeltaThreshold)
		require.NoError(t, settings.Validate())
	}
	require.Equal(t, defaultOpenAIExcelSettings(), (*SettingService)(nil).GetOpenAIExcelSettings(context.Background()))
	require.Equal(t, defaultOpenAIExcelSettings(), parseOpenAIExcelSettings(nil))
	for _, values := range [][]int{nil, {}, {1, 1, 300}, {1, 2, 3, 4, 5, 6, 7, 8, 9, 10}} {
		settings := defaultOpenAIExcelSettings()
		settings.RetryIntervals = values
		require.NoError(t, settings.Validate())
	}
	for _, values := range [][]int{{0}, {-1}, {301}, {1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1}} {
		settings := defaultOpenAIExcelSettings()
		settings.RetryIntervals = values
		require.Error(t, settings.Validate())
	}
	for _, threshold := range []int{0, -1, 10001} {
		settings := defaultOpenAIExcelSettings()
		settings.BlankDeltaThreshold = threshold
		require.Error(t, settings.Validate())
	}
	for _, action := range []string{"", "complete", "ERROR"} {
		settings := defaultOpenAIExcelSettings()
		settings.BlankDeltaAction = action
		require.Error(t, settings.Validate())
	}
	require.Equal(t, defaultOpenAIExcelSettings(), parseOpenAIExcelSettings(map[string]string{
		SettingKeyOpenAIExcelRetryIntervals: "[0]", SettingKeyOpenAIExcelBlankDeltaThreshold: "10001", SettingKeyOpenAIExcelBlankDeltaAction: "invalid",
	}))
}

func TestOpenAIExcelSettingsModels(t *testing.T) {
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
	defaults := defaultOpenAIExcelSettings()
	require.Equal(t, 918000, defaults.ContextCompactThreshold)
	invalid := defaults
	invalid.ContextCompactThreshold = 0
	require.Error(t, invalid.Validate())
	require.Equal(t, []string{"gpt-5.6-luna", "gpt-6-luna"}, defaults.FreeModels)
	require.Equal(t, []string{"gpt-5.6-luna", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-6-astra", "gpt-6-luna", "gpt-6-sol", "gpt-6.1-sol"}, defaults.PaidModels)
	defaults.FreeModels[0] = "changed"
	require.NotEqual(t, defaults.FreeModels[0], defaults.PaidModels[0])
	repo := &gatewayForwardingSettingRepoStub{values: map[string]string{}}
	svc := NewSettingService(repo, &config.Config{})
	ctx := context.Background()
	loaded, err := svc.GetAllSettings(ctx)
	require.NoError(t, err)
	loaded.OpenAIExcelFreeModels = []string{" free ", "free", "other"}
	loaded.OpenAIExcelPaidModels = []string{}
	loaded.OpenAIExcelContextCompactThreshold = 2000000
	require.NoError(t, svc.UpdateOpenAISettings(ctx, loaded))
	snapshot := svc.GetOpenAIExcelSettings(ctx)
	require.Equal(t, []string{"free", "other"}, snapshot.FreeModels)
	require.Equal(t, []string{}, snapshot.PaidModels)
	require.Equal(t, 2000000, snapshot.ContextCompactThreshold)
	snapshot.FreeModels[0] = "changed"
	require.Equal(t, "free", svc.GetOpenAIExcelSettings(ctx).FreeModels[0])
	loaded, err = svc.GetAllSettings(ctx)
	require.NoError(t, err)
	copied := &SystemSettings{}
	copyOpenAISettings(copied, loaded)
	copied.OpenAIExcelFreeModels[0] = "changed"
	require.Equal(t, "free", loaded.OpenAIExcelFreeModels[0])
	loaded.OpenAIExcelFreeModels = []string{}
	loaded.OpenAIExcelPaidModels = []string{" paid ", "paid"}
	loaded.OpenAIExcelContextCompactThreshold = 1
	require.NoError(t, svc.UpdateSettings(ctx, loaded))
	require.Equal(t, "[]", repo.values[SettingKeyOpenAIExcelFreeModels])
	require.Equal(t, []string{}, svc.GetOpenAIExcelSettings(ctx).FreeModels)
	require.Equal(t, []string{"paid"}, svc.GetOpenAIExcelSettings(ctx).PaidModels)
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	require.Equal(t, []string{}, svc.GetOpenAIExcelSettings(ctx).FreeModels)
	loaded.OpenAIExcelPaidModels = []string{" "}
	require.Error(t, svc.UpdateOpenAISettings(ctx, loaded))
	loaded.OpenAIExcelPaidModels = []string{}
	loaded.OpenAIExcelContextCompactThreshold = -1
	require.Error(t, svc.UpdateSettings(ctx, loaded))
}

func TestOpenAIExcelSettingsPersistenceAndCache(t *testing.T) {
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
	repo := &gatewayForwardingSettingRepoStub{values: map[string]string{}}
	svc := NewSettingService(repo, &config.Config{})
	ctx := context.Background()
	require.Equal(t, defaultOpenAIExcelSettings(), svc.GetOpenAIExcelSettings(ctx))
	settings, err := svc.GetAllSettings(ctx)
	require.NoError(t, err)
	settings.OpenAIExcelRetryIntervals = []int{3, 1, 1, 300}
	settings.OpenAIExcelBlankDeltaThreshold = 1
	settings.OpenAIExcelBlankDeltaAction = "error"
	require.NoError(t, svc.UpdateOpenAISettings(ctx, settings))
	want := defaultOpenAIExcelSettings()
	want.RetryIntervals = []int{3, 1, 1, 300}
	want.BlankDeltaThreshold = 1
	want.BlankDeltaAction = "error"
	require.Equal(t, want, svc.GetOpenAIExcelSettings(ctx))
	settings.OpenAIExcelRetryIntervals[0] = 9
	snapshot := svc.GetOpenAIExcelSettings(ctx)
	snapshot.RetryIntervals[0] = 8
	require.Equal(t, want, svc.GetOpenAIExcelSettings(ctx))
	loaded, err := svc.GetAllSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, want, openAIExcelSettingsFromSystem(loaded))
	copied := &SystemSettings{}
	copyOpenAISettings(copied, loaded)
	copied.OpenAIExcelRetryIntervals[0] = 9
	require.Equal(t, 3, loaded.OpenAIExcelRetryIntervals[0])
	loaded.OpenAIExcelRetryIntervals = []int{}
	loaded.OpenAIExcelBlankDeltaThreshold = 10000
	require.NoError(t, svc.UpdateSettings(ctx, loaded))
	require.Equal(t, "[]", repo.values[SettingKeyOpenAIExcelRetryIntervals])
	require.Equal(t, []int{}, svc.GetOpenAIExcelSettings(ctx).RetryIntervals)
	require.Equal(t, 10000, svc.GetOpenAIExcelSettings(ctx).BlankDeltaThreshold)
	loaded.OpenAIExcelRetryIntervals = []int{301}
	require.Error(t, svc.UpdateOpenAISettings(ctx, loaded))
	require.Equal(t, "[]", repo.values[SettingKeyOpenAIExcelRetryIntervals])
	require.Equal(t, []int{}, svc.GetOpenAIExcelSettings(ctx).RetryIntervals)
	require.Error(t, svc.UpdateSettings(ctx, loaded))
	require.Equal(t, "[]", repo.values[SettingKeyOpenAIExcelRetryIntervals])
	updates := map[string]string{}
	require.NoError(t, appendOpenAIExcelSettingsUpdates(updates, &SystemSettings{}))
	require.Empty(t, updates)
}
