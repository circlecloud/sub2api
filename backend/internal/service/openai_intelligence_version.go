package service

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
)

func (c OpenAIIntelligenceDetectionConfig) engine() string {
	if c.Engine == "" {
		return IntelligenceEngineLMDetector
	}
	return c.Engine
}
func (c OpenAIIntelligenceDetectionConfig) configRevision() string { return c.Revision }

func normalizeIntelligenceEngine(c OpenAIIntelligenceDetectionConfig) OpenAIIntelligenceDetectionConfig {
	if c.Engine == "" {
		c.Engine = IntelligenceEngineLMDetector
	}
	return c
}

func (s *SettingService) baseIntelligenceConfig(ctx context.Context) (OpenAIIntelligenceDetectionConfig, error) {
	if s == nil || s.settingRepo == nil {
		return DefaultOpenAIIntelligenceDetectionConfig(), nil
	}
	raw, err := s.settingRepo.GetValue(ctx, SettingKeyOpenAIIntelligenceDetection)
	if errors.Is(err, ErrSettingNotFound) || (err == nil && raw == "") {
		return s.intelligenceConfigForEngine(ctx, IntelligenceEngineLMDetector, false)
	}
	if err != nil {
		return DefaultOpenAIIntelligenceDetectionConfig(), err
	}
	var selection struct {
		Engine string `json:"engine"`
	}
	if err := json.Unmarshal([]byte(raw), &selection); err != nil {
		return DefaultOpenAIIntelligenceDetectionConfig(), err
	}
	if selection.Engine != IntelligenceEngineLMDetector {
		// Retired or implicit selections must not copy their enabled flag or
		// rules into LM Detector. Keep its independent policy available, paused.
		return s.intelligenceConfigForEngine(ctx, IntelligenceEngineLMDetector, false)
	}
	c := DefaultOpenAIIntelligenceDetectionConfig()
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return c, err
	}
	return NormalizeOpenAIIntelligenceDetectionConfig(c)
}
func (s *SettingService) intelligenceConfigForEngine(ctx context.Context, engine string, enabled bool) (OpenAIIntelligenceDetectionConfig, error) {
	c := DefaultOpenAIIntelligenceDetectionConfig()
	c.Engine, c.Enabled = engine, enabled
	if _, err := IntelligenceDetectorByID(engine); err != nil {
		return c, err
	}
	if s == nil || s.settingRepo == nil {
		return c, nil
	}
	raw, err := s.settingRepo.GetValue(ctx, intelligenceEngineSettingsKey(engine))
	if errors.Is(err, ErrSettingNotFound) || (err == nil && raw == "") {
		return c, nil
	} else if err != nil {
		return c, err
	} else if err = json.Unmarshal([]byte(raw), &c); err != nil {
		return c, err
	}
	c.Engine, c.Enabled = engine, enabled
	return NormalizeOpenAIIntelligenceDetectionConfig(c)
}
func intelligenceEngineSettingsKey(engine string) string {
	return "intelligence_detection:" + engine + ":config"
}
func intelligenceStorageJSON(c OpenAIIntelligenceDetectionConfig) ([]byte, error) {
	return json.Marshal(c)
}
func intelligenceAccountForEngine(account *Account, engine string) *Account {
	if account == nil {
		return nil
	}
	view := IntelligenceAccountCanonicalView(account)
	detector := intelligenceDetector(engine)
	if detector == nil {
		return view
	}
	view.Extra = maps.Clone(view.Extra)
	if view.Extra == nil {
		view.Extra = map[string]any{}
	}
	view.Extra[IntelligenceDetectionConfigExtraKey] = view.Extra[detector.AccountConfigKey()]
	return view
}
func effectiveIntelligenceAccountEnabled(account *Account, cfg OpenAIIntelligenceDetectionConfig) bool {
	return EffectiveIntelligenceAccountEnabled(intelligenceAccountForEngine(account, cfg.engine()), cfg.Enabled, cfg.GlobalDefaultEnabled)
}
func intelligenceTaskStorageKey(engine, id string) string {
	return intelligencePrefix(engine) + "task:" + id
}
