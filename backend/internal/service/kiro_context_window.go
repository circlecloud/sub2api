package service

import (
	"context"
	"strings"
)

const (
	kiroContextWindowSourceSettings = "kiro_settings"
	kiroContextWindowSourceDefault  = "kiro_default"
)

type KiroContextWindowResolution struct {
	Window int
	Model  string
	Source string
}

func (s *KiroGatewayService) currentKiroSettings(ctx context.Context) *KiroSystemSettings {
	if s != nil && s.settingService != nil {
		return s.settingService.kiroSettingsCached(ctx)
	}
	return defaultKiroSystemSettings()
}

func (s *KiroGatewayService) resolveKiroContextWindow(ctx context.Context, requestedModel, mappedModel string) KiroContextWindowResolution {
	return resolveKiroContextWindowFromSettings(s.currentKiroSettings(ctx), requestedModel, mappedModel)
}

func resolveKiroContextWindowFromSettings(settings *KiroSystemSettings, requestedModel string, mappedModel string) KiroContextWindowResolution {
	requested := normalizeKiroContextWindowModel(requestedModel)
	mapped := normalizeKiroContextWindowModel(mappedModel)
	if mapped == "" {
		mapped = requested
	}

	if settings != nil {
		windows := normalizeKiroContextWindowMap(settings.ModelContextWindows)
		if resolution, ok := resolveKiroContextWindowExact(windows, mapped); ok {
			return resolution
		}
		if requested != mapped {
			if resolution, ok := resolveKiroContextWindowExact(windows, requested); ok {
				return resolution
			}
		}
		if resolution, ok := resolveKiroContextWindowWildcard(windows, mapped); ok {
			return resolution
		}
		if requested != mapped {
			if resolution, ok := resolveKiroContextWindowWildcard(windows, requested); ok {
				return resolution
			}
		}
		if settings.DefaultContextWindow > 0 {
			return KiroContextWindowResolution{Window: settings.DefaultContextWindow, Model: firstNonEmptyKiroContextWindowModel(mapped, requested), Source: kiroContextWindowSourceDefault}
		}
	}

	return KiroContextWindowResolution{Window: defaultKiroContextWindow, Model: firstNonEmptyKiroContextWindowModel(mapped, requested), Source: kiroContextWindowSourceDefault}
}

func normalizeKiroContextWindowModel(model string) string {
	return strings.ToLower(strings.TrimSpace(model))
}

func normalizeKiroContextWindowMap(windows map[string]int) map[string]int {
	out := make(map[string]int, len(windows))
	for model, window := range windows {
		if window <= 0 {
			continue
		}
		normalized := normalizeKiroContextWindowModel(model)
		if normalized == "" {
			continue
		}
		out[normalized] = window
	}
	return out
}

func resolveKiroContextWindowExact(windows map[string]int, model string) (KiroContextWindowResolution, bool) {
	if model == "" {
		return KiroContextWindowResolution{}, false
	}
	window, ok := windows[model]
	if !ok || window <= 0 {
		return KiroContextWindowResolution{}, false
	}
	return KiroContextWindowResolution{Window: window, Model: model, Source: kiroContextWindowSourceSettings}, true
}

func resolveKiroContextWindowWildcard(windows map[string]int, model string) (KiroContextWindowResolution, bool) {
	if model == "" {
		return KiroContextWindowResolution{}, false
	}
	bestPattern := ""
	bestWindow := 0
	for pattern, window := range windows {
		if window <= 0 || !strings.HasSuffix(pattern, "*") {
			continue
		}
		if !matchWildcard(pattern, model) {
			continue
		}
		if len(pattern) > len(bestPattern) {
			bestPattern = pattern
			bestWindow = window
		}
	}
	if bestWindow <= 0 {
		return KiroContextWindowResolution{}, false
	}
	return KiroContextWindowResolution{Window: bestWindow, Model: bestPattern, Source: kiroContextWindowSourceSettings}, true
}

func firstNonEmptyKiroContextWindowModel(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
