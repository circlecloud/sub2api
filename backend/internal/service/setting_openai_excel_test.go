package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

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
