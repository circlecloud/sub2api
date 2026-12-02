package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	defaultFireFlyBaseURL                              = "https://firefly-3p.ff.adobe.io"
	defaultFireFlyIMSTokenURL                          = "https://adobeid-na1.services.adobe.com/ims/check/v6/token?jslVersion=v2-v0.54.0-3-g58cfcb7"
	defaultFireFlyClientID                             = "clio-playground-web"
	defaultFireFlyOrigin                               = "https://firefly.adobe.com"
	defaultFireFlyReferer                              = "https://firefly.adobe.com/"
	defaultFireFlyUserAgent                            = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/151.0.0.0 Safari/537.36"
	defaultFireFlyTokenScope                           = "AdobeID,firefly_api,openid,pps.read,pps.write,additional_info.projectedProductContext,additional_info.ownerOrg,uds_read,uds_write,ab.manage,read_organizations,additional_info.roles,account_cluster.read,creative_production,tk_platform,tk_platform_sync,profile"
	defaultFireFlyFeatureAuthProfileURL                = "https://bks.adobe.io/v1/feature-auth-profile?include-feature-cost=true&include-effective-quota-balance=true"
	defaultFireFlyIMSValidateTokenURL                  = "https://ims-na1.adobelogin.com/ims/validate_token/v1?jslVersion=v2-v0.54.0-3-g58cfcb7"
	defaultFireFlyGeneratePath                         = "/v2/3p-images/generate-async"
	defaultFireFlyUploadImagePath                      = "/v2/storage/image"
	defaultFireFlyPollAttempts                         = 30
	defaultFireFlyPollIntervalSeconds                  = 4
	defaultFireFlyDeviceTTLSeconds                     = 45
	defaultFireFlyDefaultModelID                       = "gpt-image-2"
	defaultFireFlyDefaultModelVersion                  = ""
	defaultFireFlySessionPoolMode                      = FireFlySessionPoolModeAccount
	defaultFireFlySessionWarmPoolEnabled               = false
	defaultFireFlySessionWarmPoolTargetReady           = 0
	defaultFireFlySessionWarmPoolLowWatermark          = 0
	defaultFireFlySessionWarmPoolPerProxyTarget        = 1
	defaultFireFlySessionWarmPoolRefillBatchSize       = 1
	defaultFireFlySessionWarmPoolRefillIntervalSeconds = 30
	defaultFireFlySessionWarmPoolProxyCooldownSeconds  = 60
	defaultFireFly429SessionSwitches                   = 0
	defaultFireFlyReferenceDownloadRetries             = 5
	defaultFireFlyResultDownloadRetries                = 5
	fireFlySettingsDBTimeout                           = 5 * time.Second
	fireFlySettingsSingleflightKey                     = "firefly_settings"
)

var defaultFireFlyModelMappings = []FireFlyModelMapping{
	{ModelID: "gpt-image-2", UpstreamModelID: "gpt-image", UpstreamModelVersion: "2"},
	{ModelID: "gpt-image-1.5", UpstreamModelID: "gpt-image", UpstreamModelVersion: "1.5"},
	{ModelID: "gpt-image-1", UpstreamModelID: "gpt-image", UpstreamModelVersion: "1"},
	{ModelID: "imagen-4", UpstreamModelID: "imagen", UpstreamModelVersion: "4.0-generate-preview"},
	{ModelID: "imagen-3", UpstreamModelID: "imagen", UpstreamModelVersion: "3.0-generate-002"},
	{ModelID: "gemini-flash-3", UpstreamModelID: "gemini-flash", UpstreamModelVersion: "nano-banana-3"},
	{ModelID: "gemini-flash-1", UpstreamModelID: "gemini-flash", UpstreamModelVersion: "nano-banana"},
	{ModelID: "flux-pro", UpstreamModelID: "fluxPro", UpstreamModelVersion: "1.1"},
	{ModelID: "flux-ultra", UpstreamModelID: "fluxUltra", UpstreamModelVersion: "1.1"},
	{ModelID: "flux-pro-2", UpstreamModelID: "flux", UpstreamModelVersion: "fluxPro-2"},
	{ModelID: "flux-kontext-pro", UpstreamModelID: "flux", UpstreamModelVersion: "fluxKontextPro"},
	{ModelID: "flux-kontext-max", UpstreamModelID: "flux", UpstreamModelVersion: "fluxKontextMax"},
	{ModelID: "runway", UpstreamModelID: "runway-gen4-image", UpstreamModelVersion: ""},
}

// FireFlyModelMapping maps the public downstream model ID to FireFly upstream model/version.
type FireFlyModelMapping struct {
	ModelID              string `json:"model_id"`
	UpstreamModelID      string `json:"upstream_model_id"`
	UpstreamModelVersion string `json:"upstream_model_version"`
}

// FireFlySettings 是 FireFly 原生匿名链路的全局 KV 设置。
type FireFlySettings struct {
	BaseURL                              string
	IMSTokenURL                          string
	ClientID                             string
	Origin                               string
	Referer                              string
	UserAgent                            string
	TokenScope                           string
	FeatureAuthProfileURL                string
	IMSValidateTokenURL                  string
	GeneratePath                         string
	UploadImagePath                      string
	PollAttempts                         int
	PollIntervalSeconds                  int
	DeviceTTLSeconds                     int
	DefaultModelID                       string
	DefaultModelVersion                  string
	SessionPoolMode                      string
	SessionWarmPoolEnabled               bool
	SessionWarmPoolTargetReady           int
	SessionWarmPoolLowWatermark          int
	SessionWarmPoolPerProxyTarget        int
	SessionWarmPoolRefillBatchSize       int
	SessionWarmPoolRefillIntervalSeconds int
	SessionWarmPoolProxyCooldownSeconds  int
	Session429Switches                   int
	ReferenceDownloadRetries             int
	ResultDownloadRetries                int
	ModelMappings                        []FireFlyModelMapping
}

type fireFlySettingsState struct {
	cache     atomic.Pointer[FireFlySettings]
	loadGroup singleflight.Group
}

func newFireFlySettingsState() *fireFlySettingsState {
	return &fireFlySettingsState{}
}

func (s *SettingService) GetFireFlySettings(ctx context.Context) (*FireFlySettings, error) {
	if s == nil || s.settingRepo == nil {
		return defaultFireFlySettings(), nil
	}
	state := s.fireFlySettings
	if state == nil {
		return s.loadFireFlySettings(ctx)
	}
	if cached := state.cache.Load(); cached != nil {
		return cloneFireFlySettings(cached), nil
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	_, err, _ := state.loadGroup.Do(fireFlySettingsSingleflightKey, func() (any, error) {
		expected := state.cache.Load()
		if expected != nil {
			return expected, nil
		}

		dbCtx, cancel := context.WithTimeout(context.Background(), fireFlySettingsDBTimeout)
		defer cancel()
		settings, loadErr := s.loadFireFlySettings(dbCtx)
		if loadErr != nil {
			return nil, loadErr
		}

		loaded := cloneFireFlySettings(settings)
		if state.cache.CompareAndSwap(expected, loaded) {
			return loaded, nil
		}
		if current := state.cache.Load(); current != nil {
			return current, nil
		}
		return nil, errors.New("get firefly settings: cache publication lost")
	})
	if err != nil {
		return nil, err
	}
	if current := state.cache.Load(); current != nil {
		return cloneFireFlySettings(current), nil
	}
	return nil, errors.New("get firefly settings: cache load returned no settings")
}

func (s *SettingService) loadFireFlySettings(ctx context.Context) (*FireFlySettings, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	values, err := s.settingRepo.GetMultiple(ctx, fireFlySettingKeys())
	if err != nil {
		return nil, fmt.Errorf("get firefly settings: %w", err)
	}
	out := defaultFireFlySettings()
	applyFireFlySettingsFromMap(out, values)
	return out, nil
}

func cloneFireFlySettings(settings *FireFlySettings) *FireFlySettings {
	if settings == nil {
		return nil
	}
	clone := *settings
	clone.ModelMappings = append([]FireFlyModelMapping(nil), settings.ModelMappings...)
	return &clone
}

func (s *SettingService) UpdateFireFlySettings(ctx context.Context, in *FireFlySettings) error {
	return s.UpdateFireFlySettingsFields(ctx, in, fireFlySettingKeys())
}

// UpdateFireFlySettingsFields preserves PUT partial-update semantics. The input
// may have been merged by a handler before this call, so only keys are authoritative.
// Writers serialize base selection, persistence, and snapshot publication so
// concurrent partial updates remain consistent in the database and cache.
func (s *SettingService) UpdateFireFlySettingsFields(ctx context.Context, in *FireFlySettings, keys []string) error {
	if s == nil || s.settingRepo == nil {
		return errors.New("setting service is not configured")
	}
	if in == nil {
		return errors.New("firefly settings payload is nil")
	}
	if err := validateFireFlySettingsRequestedFields(in, keys); err != nil {
		return err
	}
	patch := normalizeFireFlySettings(in)

	updated, err := func() (bool, error) {
		s.fireFlySettingsWriteMu.Lock()
		defer s.fireFlySettingsWriteMu.Unlock()

		var base *FireFlySettings
		if s.fireFlySettings != nil {
			base = s.fireFlySettings.cache.Load()
		}
		if base == nil {
			var loadErr error
			base, loadErr = s.loadFireFlySettings(ctx)
			if loadErr != nil {
				return false, loadErr
			}
		}
		settings := mergeFireFlySettingsFields(base, patch, keys)
		if validateErr := validateFireFlySettings(settings); validateErr != nil {
			return false, validateErr
		}
		updates := fireFlySettingsUpdates(settings, keys)
		if len(updates) == 0 {
			final := cloneFireFlySettings(settings)
			*in = *final
			return false, nil
		}
		if persistErr := s.settingRepo.SetMultiple(ctx, updates); persistErr != nil {
			return false, fmt.Errorf("persist firefly settings: %w", persistErr)
		}

		// Keep publication inside the writer lock so cache order matches successful
		// database write order. Failed writes never reach this point.
		s.publishFireFlySettings(settings)
		final := cloneFireFlySettings(settings)
		*in = *final
		return true, nil
	}()
	if err != nil {
		return err
	}
	if updated {
		s.triggerOnUpdate()
	}
	return nil
}

func mergeFireFlySettingsFields(base, patch *FireFlySettings, keys []string) *FireFlySettings {
	merged := cloneFireFlySettings(base)
	if merged == nil {
		merged = defaultFireFlySettings()
	}
	if patch == nil {
		return normalizeFireFlySettings(merged)
	}
	for _, key := range keys {
		switch key {
		case SettingKeyFireFlyBaseURL:
			merged.BaseURL = patch.BaseURL
		case SettingKeyFireFlyIMSTokenURL:
			merged.IMSTokenURL = patch.IMSTokenURL
		case SettingKeyFireFlyClientID:
			merged.ClientID = patch.ClientID
		case SettingKeyFireFlyOrigin:
			merged.Origin = patch.Origin
		case SettingKeyFireFlyReferer:
			merged.Referer = patch.Referer
		case SettingKeyFireFlyUserAgent:
			merged.UserAgent = patch.UserAgent
		case SettingKeyFireFlyTokenScope:
			merged.TokenScope = patch.TokenScope
		case SettingKeyFireFlyFeatureAuthProfileURL:
			merged.FeatureAuthProfileURL = patch.FeatureAuthProfileURL
		case SettingKeyFireFlyIMSValidateTokenURL:
			merged.IMSValidateTokenURL = patch.IMSValidateTokenURL
		case SettingKeyFireFlyGeneratePath:
			merged.GeneratePath = patch.GeneratePath
		case SettingKeyFireFlyUploadImagePath:
			merged.UploadImagePath = patch.UploadImagePath
		case SettingKeyFireFlyPollAttempts:
			merged.PollAttempts = patch.PollAttempts
		case SettingKeyFireFlyPollIntervalSeconds:
			merged.PollIntervalSeconds = patch.PollIntervalSeconds
		case SettingKeyFireFlyDeviceTTLSeconds:
			merged.DeviceTTLSeconds = patch.DeviceTTLSeconds
		case SettingKeyFireFlyDefaultModelID:
			merged.DefaultModelID = patch.DefaultModelID
		case SettingKeyFireFlyDefaultModelVersion:
			merged.DefaultModelVersion = patch.DefaultModelVersion
		case SettingKeyFireFlyModelMappings, SettingKeyFireFlyModelIDs:
			merged.ModelMappings = append([]FireFlyModelMapping(nil), patch.ModelMappings...)
		case SettingKeyFireFlySessionPoolMode:
			merged.SessionPoolMode = patch.SessionPoolMode
		case SettingKeyFireFlySessionWarmPoolEnabled:
			merged.SessionWarmPoolEnabled = patch.SessionWarmPoolEnabled
		case SettingKeyFireFlySessionWarmPoolTargetReady:
			merged.SessionWarmPoolTargetReady = patch.SessionWarmPoolTargetReady
		case SettingKeyFireFlySessionWarmPoolLowWatermark:
			merged.SessionWarmPoolLowWatermark = patch.SessionWarmPoolLowWatermark
		case SettingKeyFireFlySessionWarmPoolPerProxyTarget:
			merged.SessionWarmPoolPerProxyTarget = patch.SessionWarmPoolPerProxyTarget
		case SettingKeyFireFlySessionWarmPoolRefillBatchSize:
			merged.SessionWarmPoolRefillBatchSize = patch.SessionWarmPoolRefillBatchSize
		case SettingKeyFireFlySessionWarmPoolRefillIntervalSeconds:
			merged.SessionWarmPoolRefillIntervalSeconds = patch.SessionWarmPoolRefillIntervalSeconds
		case SettingKeyFireFlySessionWarmPoolProxyCooldownSeconds:
			merged.SessionWarmPoolProxyCooldownSeconds = patch.SessionWarmPoolProxyCooldownSeconds
		case SettingKeyFireFly429SessionSwitches:
			merged.Session429Switches = patch.Session429Switches
		case SettingKeyFireFlyReferenceDownloadRetries:
			merged.ReferenceDownloadRetries = patch.ReferenceDownloadRetries
		case SettingKeyFireFlyResultDownloadRetries:
			merged.ResultDownloadRetries = patch.ResultDownloadRetries
		}
	}
	return normalizeFireFlySettings(merged)
}

func (s *SettingService) publishFireFlySettings(settings *FireFlySettings) {
	if s == nil || s.fireFlySettings == nil || settings == nil {
		return
	}
	s.fireFlySettings.cache.Store(cloneFireFlySettings(settings))
}

func fireFlySettingKeys() []string {
	return []string{
		SettingKeyFireFlyBaseURL,
		SettingKeyFireFlyIMSTokenURL,
		SettingKeyFireFlyClientID,
		SettingKeyFireFlyOrigin,
		SettingKeyFireFlyReferer,
		SettingKeyFireFlyUserAgent,
		SettingKeyFireFlyTokenScope,
		SettingKeyFireFlyFeatureAuthProfileURL,
		SettingKeyFireFlyIMSValidateTokenURL,
		SettingKeyFireFlyGeneratePath,
		SettingKeyFireFlyUploadImagePath,
		SettingKeyFireFlyPollAttempts,
		SettingKeyFireFlyPollIntervalSeconds,
		SettingKeyFireFlyDeviceTTLSeconds,
		SettingKeyFireFlyDefaultModelID,
		SettingKeyFireFlyDefaultModelVersion,
		SettingKeyFireFlyModelMappings,
		SettingKeyFireFlyModelIDs,
		SettingKeyFireFlySessionPoolMode,
		SettingKeyFireFlySessionWarmPoolEnabled,
		SettingKeyFireFlySessionWarmPoolTargetReady,
		SettingKeyFireFlySessionWarmPoolLowWatermark,
		SettingKeyFireFlySessionWarmPoolPerProxyTarget,
		SettingKeyFireFlySessionWarmPoolRefillBatchSize,
		SettingKeyFireFlySessionWarmPoolRefillIntervalSeconds,
		SettingKeyFireFlySessionWarmPoolProxyCooldownSeconds,
		SettingKeyFireFly429SessionSwitches,
		SettingKeyFireFlyReferenceDownloadRetries,
		SettingKeyFireFlyResultDownloadRetries,
	}
}

func fireFlySettingsUpdates(settings *FireFlySettings, keys []string) map[string]string {
	updates := make(map[string]string, len(keys))
	if settings == nil {
		return updates
	}
	for _, key := range keys {
		switch key {
		case SettingKeyFireFlyBaseURL:
			updates[key] = settings.BaseURL
		case SettingKeyFireFlyIMSTokenURL:
			updates[key] = settings.IMSTokenURL
		case SettingKeyFireFlyClientID:
			updates[key] = settings.ClientID
		case SettingKeyFireFlyOrigin:
			updates[key] = settings.Origin
		case SettingKeyFireFlyReferer:
			updates[key] = settings.Referer
		case SettingKeyFireFlyUserAgent:
			updates[key] = settings.UserAgent
		case SettingKeyFireFlyTokenScope:
			updates[key] = settings.TokenScope
		case SettingKeyFireFlyFeatureAuthProfileURL:
			updates[key] = settings.FeatureAuthProfileURL
		case SettingKeyFireFlyIMSValidateTokenURL:
			updates[key] = settings.IMSValidateTokenURL
		case SettingKeyFireFlyGeneratePath:
			updates[key] = settings.GeneratePath
		case SettingKeyFireFlyUploadImagePath:
			updates[key] = settings.UploadImagePath
		case SettingKeyFireFlyPollAttempts:
			updates[key] = strconv.Itoa(settings.PollAttempts)
		case SettingKeyFireFlyPollIntervalSeconds:
			updates[key] = strconv.Itoa(settings.PollIntervalSeconds)
		case SettingKeyFireFlyDeviceTTLSeconds:
			updates[key] = strconv.Itoa(settings.DeviceTTLSeconds)
		case SettingKeyFireFlyDefaultModelID:
			updates[key] = settings.DefaultModelID
		case SettingKeyFireFlyDefaultModelVersion:
			updates[key] = settings.DefaultModelVersion
		case SettingKeyFireFlyModelMappings, SettingKeyFireFlyModelIDs:
			mappingsJSON, _ := json.Marshal(settings.ModelMappings)
			updates[SettingKeyFireFlyModelMappings] = string(mappingsJSON)
		case SettingKeyFireFlySessionPoolMode:
			updates[key] = settings.SessionPoolMode
		case SettingKeyFireFlySessionWarmPoolEnabled:
			updates[key] = strconv.FormatBool(settings.SessionWarmPoolEnabled)
		case SettingKeyFireFlySessionWarmPoolTargetReady:
			updates[key] = strconv.Itoa(settings.SessionWarmPoolTargetReady)
		case SettingKeyFireFlySessionWarmPoolLowWatermark:
			updates[key] = strconv.Itoa(settings.SessionWarmPoolLowWatermark)
		case SettingKeyFireFlySessionWarmPoolPerProxyTarget:
			updates[key] = strconv.Itoa(settings.SessionWarmPoolPerProxyTarget)
		case SettingKeyFireFlySessionWarmPoolRefillBatchSize:
			updates[key] = strconv.Itoa(settings.SessionWarmPoolRefillBatchSize)
		case SettingKeyFireFlySessionWarmPoolRefillIntervalSeconds:
			updates[key] = strconv.Itoa(settings.SessionWarmPoolRefillIntervalSeconds)
		case SettingKeyFireFlySessionWarmPoolProxyCooldownSeconds:
			updates[key] = strconv.Itoa(settings.SessionWarmPoolProxyCooldownSeconds)
		case SettingKeyFireFly429SessionSwitches:
			updates[key] = strconv.Itoa(settings.Session429Switches)
		case SettingKeyFireFlyReferenceDownloadRetries:
			updates[key] = strconv.Itoa(settings.ReferenceDownloadRetries)
		case SettingKeyFireFlyResultDownloadRetries:
			updates[key] = strconv.Itoa(settings.ResultDownloadRetries)
		}
	}
	return updates
}

func defaultFireFlySettings() *FireFlySettings {
	return &FireFlySettings{
		BaseURL:                              defaultFireFlyBaseURL,
		IMSTokenURL:                          defaultFireFlyIMSTokenURL,
		ClientID:                             defaultFireFlyClientID,
		Origin:                               defaultFireFlyOrigin,
		Referer:                              defaultFireFlyReferer,
		UserAgent:                            defaultFireFlyUserAgent,
		TokenScope:                           defaultFireFlyTokenScope,
		FeatureAuthProfileURL:                defaultFireFlyFeatureAuthProfileURL,
		IMSValidateTokenURL:                  defaultFireFlyIMSValidateTokenURL,
		GeneratePath:                         defaultFireFlyGeneratePath,
		UploadImagePath:                      defaultFireFlyUploadImagePath,
		PollAttempts:                         defaultFireFlyPollAttempts,
		PollIntervalSeconds:                  defaultFireFlyPollIntervalSeconds,
		DeviceTTLSeconds:                     defaultFireFlyDeviceTTLSeconds,
		DefaultModelID:                       defaultFireFlyDefaultModelID,
		DefaultModelVersion:                  defaultFireFlyDefaultModelVersion,
		SessionPoolMode:                      defaultFireFlySessionPoolMode,
		SessionWarmPoolEnabled:               defaultFireFlySessionWarmPoolEnabled,
		SessionWarmPoolTargetReady:           defaultFireFlySessionWarmPoolTargetReady,
		SessionWarmPoolLowWatermark:          defaultFireFlySessionWarmPoolLowWatermark,
		SessionWarmPoolPerProxyTarget:        defaultFireFlySessionWarmPoolPerProxyTarget,
		SessionWarmPoolRefillBatchSize:       defaultFireFlySessionWarmPoolRefillBatchSize,
		SessionWarmPoolRefillIntervalSeconds: defaultFireFlySessionWarmPoolRefillIntervalSeconds,
		SessionWarmPoolProxyCooldownSeconds:  defaultFireFlySessionWarmPoolProxyCooldownSeconds,
		Session429Switches:                   defaultFireFly429SessionSwitches,
		ReferenceDownloadRetries:             defaultFireFlyReferenceDownloadRetries,
		ResultDownloadRetries:                defaultFireFlyResultDownloadRetries,
		ModelMappings:                        append([]FireFlyModelMapping(nil), defaultFireFlyModelMappings...),
	}
}

func applyFireFlySettingsFromMap(target *FireFlySettings, settings map[string]string) {
	if target == nil {
		return
	}
	if value := strings.TrimSpace(settings[SettingKeyFireFlyBaseURL]); value != "" {
		target.BaseURL = value
	}
	if value := strings.TrimSpace(settings[SettingKeyFireFlyIMSTokenURL]); value != "" {
		target.IMSTokenURL = value
	}
	if value := strings.TrimSpace(settings[SettingKeyFireFlyClientID]); value != "" {
		target.ClientID = value
	}
	if value := strings.TrimSpace(settings[SettingKeyFireFlyOrigin]); value != "" {
		target.Origin = value
	}
	if value := strings.TrimSpace(settings[SettingKeyFireFlyReferer]); value != "" {
		target.Referer = value
	}
	if value := strings.TrimSpace(settings[SettingKeyFireFlyUserAgent]); value != "" {
		target.UserAgent = value
	}
	if value := strings.TrimSpace(settings[SettingKeyFireFlyTokenScope]); value != "" {
		target.TokenScope = value
	}
	if value := strings.TrimSpace(settings[SettingKeyFireFlyFeatureAuthProfileURL]); value != "" {
		target.FeatureAuthProfileURL = value
	}
	if value := strings.TrimSpace(settings[SettingKeyFireFlyIMSValidateTokenURL]); value != "" {
		target.IMSValidateTokenURL = value
	}
	if value := strings.TrimSpace(settings[SettingKeyFireFlyGeneratePath]); value != "" {
		target.GeneratePath = value
	}
	if value := strings.TrimSpace(settings[SettingKeyFireFlyUploadImagePath]); value != "" {
		target.UploadImagePath = value
	}
	if value, ok := parseFireFlyIntInRange(settings[SettingKeyFireFlyPollAttempts], 1, 120); ok {
		target.PollAttempts = value
	}
	if value, ok := parseFireFlyIntInRange(settings[SettingKeyFireFlyPollIntervalSeconds], 1, 30); ok {
		target.PollIntervalSeconds = value
	}
	if value, ok := parseFireFlyIntInRange(settings[SettingKeyFireFlyDeviceTTLSeconds], 10, 300); ok {
		target.DeviceTTLSeconds = value
	}
	if value := strings.TrimSpace(settings[SettingKeyFireFlyDefaultModelID]); value != "" {
		target.DefaultModelID = value
	}
	if raw, ok := settings[SettingKeyFireFlyDefaultModelVersion]; ok {
		target.DefaultModelVersion = strings.TrimSpace(raw)
	}
	if value, ok := parseFireFlySessionPoolMode(settings[SettingKeyFireFlySessionPoolMode]); ok {
		target.SessionPoolMode = value
	}
	if value, ok := parseFireFlyBool(settings[SettingKeyFireFlySessionWarmPoolEnabled]); ok {
		target.SessionWarmPoolEnabled = value
	}
	if value, ok := parseFireFlyIntInRange(settings[SettingKeyFireFlySessionWarmPoolTargetReady], 0, 1000); ok {
		target.SessionWarmPoolTargetReady = value
	}
	if value, ok := parseFireFlyIntInRange(settings[SettingKeyFireFlySessionWarmPoolLowWatermark], 0, 1000); ok {
		target.SessionWarmPoolLowWatermark = value
	}
	if value, ok := parseFireFlyIntInRange(settings[SettingKeyFireFlySessionWarmPoolPerProxyTarget], 1, 20); ok {
		target.SessionWarmPoolPerProxyTarget = value
	}
	if value, ok := parseFireFlyIntInRange(settings[SettingKeyFireFlySessionWarmPoolRefillBatchSize], 1, 64); ok {
		target.SessionWarmPoolRefillBatchSize = value
	}
	if value, ok := parseFireFlyIntInRange(settings[SettingKeyFireFlySessionWarmPoolRefillIntervalSeconds], 1, 60); ok {
		target.SessionWarmPoolRefillIntervalSeconds = value
	}
	if value, ok := parseFireFlyIntInRange(settings[SettingKeyFireFlySessionWarmPoolProxyCooldownSeconds], 1, 600); ok {
		target.SessionWarmPoolProxyCooldownSeconds = value
	}
	if value, ok := parseFireFlyIntInRange(settings[SettingKeyFireFly429SessionSwitches], 0, 10); ok {
		target.Session429Switches = value
	}
	if value, ok := parseFireFlyIntInRange(settings[SettingKeyFireFlyReferenceDownloadRetries], 1, 10); ok {
		target.ReferenceDownloadRetries = value
	}
	if value, ok := parseFireFlyIntInRange(settings[SettingKeyFireFlyResultDownloadRetries], 1, 10); ok {
		target.ResultDownloadRetries = value
	}
	if mappings := parseFireFlyModelMappings(settings[SettingKeyFireFlyModelMappings]); len(mappings) > 0 {
		target.ModelMappings = mappings
		return
	}
	if ids := parseFireFlyModelIDs(settings[SettingKeyFireFlyModelIDs]); len(ids) > 0 {
		target.ModelMappings = fireFlyModelMappingsFromLegacyIDs(ids)
	}
}

func normalizeFireFlySettings(in *FireFlySettings) *FireFlySettings {
	if in == nil {
		return nil
	}
	out := *in
	out.BaseURL = strings.TrimSpace(out.BaseURL)
	out.IMSTokenURL = strings.TrimSpace(out.IMSTokenURL)
	out.ClientID = strings.TrimSpace(out.ClientID)
	out.Origin = strings.TrimSpace(out.Origin)
	out.Referer = strings.TrimSpace(out.Referer)
	out.UserAgent = strings.TrimSpace(out.UserAgent)
	out.TokenScope = strings.TrimSpace(out.TokenScope)
	out.FeatureAuthProfileURL = strings.TrimSpace(out.FeatureAuthProfileURL)
	out.IMSValidateTokenURL = strings.TrimSpace(out.IMSValidateTokenURL)
	out.GeneratePath = strings.TrimSpace(out.GeneratePath)
	out.UploadImagePath = strings.TrimSpace(out.UploadImagePath)
	out.DefaultModelID = strings.TrimSpace(out.DefaultModelID)
	out.DefaultModelVersion = strings.TrimSpace(out.DefaultModelVersion)
	out.SessionPoolMode = strings.TrimSpace(strings.ToLower(out.SessionPoolMode))
	if fireFlyWarmPoolSettingsAreLegacyZeroValue(&out) {
		out.SessionPoolMode = defaultFireFlySessionPoolMode
		out.SessionWarmPoolPerProxyTarget = defaultFireFlySessionWarmPoolPerProxyTarget
		out.SessionWarmPoolRefillBatchSize = defaultFireFlySessionWarmPoolRefillBatchSize
		out.SessionWarmPoolRefillIntervalSeconds = defaultFireFlySessionWarmPoolRefillIntervalSeconds
		out.SessionWarmPoolProxyCooldownSeconds = defaultFireFlySessionWarmPoolProxyCooldownSeconds
	}
	out.ModelMappings = normalizeFireFlyModelMappings(out.ModelMappings)
	return &out
}

func fireFlyWarmPoolSettingsAreLegacyZeroValue(in *FireFlySettings) bool {
	return in != nil &&
		in.SessionPoolMode == "" &&
		!in.SessionWarmPoolEnabled &&
		in.SessionWarmPoolTargetReady == 0 &&
		in.SessionWarmPoolLowWatermark == 0 &&
		in.SessionWarmPoolPerProxyTarget == 0 &&
		in.SessionWarmPoolRefillBatchSize == 0 &&
		in.SessionWarmPoolRefillIntervalSeconds == 0 &&
		in.SessionWarmPoolProxyCooldownSeconds == 0
}

func validateFireFlySettings(in *FireFlySettings) error {
	if in == nil {
		return errors.New("firefly settings cannot be nil")
	}
	if err := validateFireFlyHTTPURL("firefly_base_url", in.BaseURL); err != nil {
		return err
	}
	if err := validateFireFlyHTTPURL("firefly_ims_token_url", in.IMSTokenURL); err != nil {
		return err
	}
	if strings.TrimSpace(in.ClientID) == "" {
		return errors.New("firefly_client_id cannot be empty")
	}
	if err := validateFireFlyOrigin("firefly_origin", in.Origin); err != nil {
		return err
	}
	if err := validateFireFlyHTTPURL("firefly_referer", in.Referer); err != nil {
		return err
	}
	if strings.TrimSpace(in.UserAgent) == "" {
		return errors.New("firefly_user_agent cannot be empty")
	}
	if strings.TrimSpace(in.TokenScope) == "" {
		return errors.New("firefly_token_scope cannot be empty")
	}
	if err := validateFireFlyHTTPURL("firefly_feature_auth_profile_url", in.FeatureAuthProfileURL); err != nil {
		return err
	}
	if err := validateFireFlyHTTPURL("firefly_ims_validate_token_url", in.IMSValidateTokenURL); err != nil {
		return err
	}
	if err := validateFireFlyEndpoint("firefly_generate_path", in.GeneratePath); err != nil {
		return err
	}
	if err := validateFireFlyEndpoint("firefly_upload_image_path", in.UploadImagePath); err != nil {
		return err
	}
	if in.PollAttempts < 1 || in.PollAttempts > 120 {
		return fmt.Errorf("firefly_poll_attempts must be in [1, 120]: got %d", in.PollAttempts)
	}
	if in.PollIntervalSeconds < 1 || in.PollIntervalSeconds > 30 {
		return fmt.Errorf("firefly_poll_interval_seconds must be in [1, 30]: got %d", in.PollIntervalSeconds)
	}
	if in.DeviceTTLSeconds < 10 || in.DeviceTTLSeconds > 300 {
		return fmt.Errorf("firefly_device_ttl_seconds must be in [10, 300]: got %d", in.DeviceTTLSeconds)
	}
	if in.SessionPoolMode != FireFlySessionPoolModeAccount && in.SessionPoolMode != FireFlySessionPoolModeGlobalProxy {
		return fmt.Errorf("firefly_session_pool_mode must be one of [%s, %s]: got %s", FireFlySessionPoolModeAccount, FireFlySessionPoolModeGlobalProxy, in.SessionPoolMode)
	}
	if in.SessionWarmPoolTargetReady < 0 || in.SessionWarmPoolTargetReady > 1000 {
		return fmt.Errorf("firefly_session_warm_pool_target_ready must be in [0, 1000]: got %d", in.SessionWarmPoolTargetReady)
	}
	if in.SessionWarmPoolLowWatermark < 0 || in.SessionWarmPoolLowWatermark > 1000 {
		return fmt.Errorf("firefly_session_warm_pool_low_watermark must be in [0, 1000]: got %d", in.SessionWarmPoolLowWatermark)
	}
	if in.SessionWarmPoolTargetReady > 0 && in.SessionWarmPoolLowWatermark > in.SessionWarmPoolTargetReady {
		return fmt.Errorf("firefly_session_warm_pool_low_watermark must be <= firefly_session_warm_pool_target_ready when target_ready > 0: got %d > %d", in.SessionWarmPoolLowWatermark, in.SessionWarmPoolTargetReady)
	}
	if in.SessionWarmPoolPerProxyTarget < 1 || in.SessionWarmPoolPerProxyTarget > 20 {
		return fmt.Errorf("firefly_session_warm_pool_per_proxy_target must be in [1, 20]: got %d", in.SessionWarmPoolPerProxyTarget)
	}
	if in.SessionWarmPoolRefillBatchSize < 1 || in.SessionWarmPoolRefillBatchSize > 64 {
		return fmt.Errorf("firefly_session_warm_pool_refill_batch_size must be in [1, 64]: got %d", in.SessionWarmPoolRefillBatchSize)
	}
	if in.SessionWarmPoolRefillIntervalSeconds < 1 || in.SessionWarmPoolRefillIntervalSeconds > 60 {
		return fmt.Errorf("firefly_session_warm_pool_refill_interval_seconds must be in [1, 60]: got %d", in.SessionWarmPoolRefillIntervalSeconds)
	}
	if in.SessionWarmPoolProxyCooldownSeconds < 1 || in.SessionWarmPoolProxyCooldownSeconds > 600 {
		return fmt.Errorf("firefly_session_warm_pool_proxy_cooldown_seconds must be in [1, 600]: got %d", in.SessionWarmPoolProxyCooldownSeconds)
	}
	if in.Session429Switches < 0 || in.Session429Switches > 10 {
		return fmt.Errorf("firefly_429_session_switches must be in [0, 10]: got %d", in.Session429Switches)
	}
	if in.ReferenceDownloadRetries < 1 || in.ReferenceDownloadRetries > 10 {
		return fmt.Errorf("firefly_reference_download_retries must be in [1, 10]: got %d", in.ReferenceDownloadRetries)
	}
	if in.ResultDownloadRetries < 1 || in.ResultDownloadRetries > 10 {
		return fmt.Errorf("firefly_result_download_retries must be in [1, 10]: got %d", in.ResultDownloadRetries)
	}
	if strings.TrimSpace(in.DefaultModelID) == "" {
		return errors.New("firefly_default_model_id cannot be empty")
	}
	if len(in.ModelMappings) == 0 {
		return errors.New("firefly_model_mappings cannot be empty")
	}
	defaultModelFound := false
	for _, mapping := range in.ModelMappings {
		modelID := strings.TrimSpace(mapping.ModelID)
		if modelID == "" {
			return errors.New("firefly_model_mappings model_id cannot be empty")
		}
		if strings.TrimSpace(mapping.UpstreamModelID) == "" {
			return errors.New("firefly_model_mappings upstream_model_id cannot be empty")
		}
		if modelID == strings.TrimSpace(in.DefaultModelID) {
			defaultModelFound = true
		}
	}
	if !defaultModelFound {
		return errors.New("firefly_default_model_id must be present in firefly_model_mappings")
	}
	return nil
}

func validateFireFlySettingsRequestedFields(in *FireFlySettings, keys []string) error {
	if in == nil {
		return errors.New("firefly settings cannot be nil")
	}
	legacyWarmPoolZeroValue := fireFlyWarmPoolSettingsAreLegacyZeroValue(in)
	for _, key := range keys {
		switch key {
		case SettingKeyFireFlyClientID:
			if strings.TrimSpace(in.ClientID) == "" {
				return errors.New("firefly_client_id cannot be empty")
			}
		case SettingKeyFireFlyOrigin:
			if err := validateFireFlyOrigin("firefly_origin", in.Origin); err != nil {
				return err
			}
		case SettingKeyFireFlyReferer:
			if err := validateFireFlyHTTPURL("firefly_referer", in.Referer); err != nil {
				return err
			}
		case SettingKeyFireFlyUserAgent:
			if strings.TrimSpace(in.UserAgent) == "" {
				return errors.New("firefly_user_agent cannot be empty")
			}
		case SettingKeyFireFlyTokenScope:
			if strings.TrimSpace(in.TokenScope) == "" {
				return errors.New("firefly_token_scope cannot be empty")
			}
		case SettingKeyFireFlyFeatureAuthProfileURL:
			if err := validateFireFlyHTTPURL("firefly_feature_auth_profile_url", in.FeatureAuthProfileURL); err != nil {
				return err
			}
		case SettingKeyFireFlyIMSValidateTokenURL:
			if err := validateFireFlyHTTPURL("firefly_ims_validate_token_url", in.IMSValidateTokenURL); err != nil {
				return err
			}
		case SettingKeyFireFlyGeneratePath:
			if err := validateFireFlyEndpoint("firefly_generate_path", in.GeneratePath); err != nil {
				return err
			}
		case SettingKeyFireFlyUploadImagePath:
			if err := validateFireFlyEndpoint("firefly_upload_image_path", in.UploadImagePath); err != nil {
				return err
			}
		case SettingKeyFireFlySessionWarmPoolPerProxyTarget:
			if legacyWarmPoolZeroValue {
				continue
			}
			if in.SessionWarmPoolPerProxyTarget < 1 || in.SessionWarmPoolPerProxyTarget > 20 {
				return fmt.Errorf("firefly_session_warm_pool_per_proxy_target must be in [1, 20]: got %d", in.SessionWarmPoolPerProxyTarget)
			}
		case SettingKeyFireFlySessionWarmPoolRefillBatchSize:
			if legacyWarmPoolZeroValue {
				continue
			}
			if in.SessionWarmPoolRefillBatchSize < 1 || in.SessionWarmPoolRefillBatchSize > 64 {
				return fmt.Errorf("firefly_session_warm_pool_refill_batch_size must be in [1, 64]: got %d", in.SessionWarmPoolRefillBatchSize)
			}
		case SettingKeyFireFlySessionWarmPoolRefillIntervalSeconds:
			if legacyWarmPoolZeroValue {
				continue
			}
			if in.SessionWarmPoolRefillIntervalSeconds < 1 || in.SessionWarmPoolRefillIntervalSeconds > 60 {
				return fmt.Errorf("firefly_session_warm_pool_refill_interval_seconds must be in [1, 60]: got %d", in.SessionWarmPoolRefillIntervalSeconds)
			}
		case SettingKeyFireFlySessionWarmPoolProxyCooldownSeconds:
			if legacyWarmPoolZeroValue {
				continue
			}
			if in.SessionWarmPoolProxyCooldownSeconds < 1 || in.SessionWarmPoolProxyCooldownSeconds > 600 {
				return fmt.Errorf("firefly_session_warm_pool_proxy_cooldown_seconds must be in [1, 600]: got %d", in.SessionWarmPoolProxyCooldownSeconds)
			}
		case SettingKeyFireFly429SessionSwitches:
			if in.Session429Switches < 0 || in.Session429Switches > 10 {
				return fmt.Errorf("firefly_429_session_switches must be in [0, 10]: got %d", in.Session429Switches)
			}
		case SettingKeyFireFlyReferenceDownloadRetries:
			if in.ReferenceDownloadRetries < 1 || in.ReferenceDownloadRetries > 10 {
				return fmt.Errorf("firefly_reference_download_retries must be in [1, 10]: got %d", in.ReferenceDownloadRetries)
			}
		case SettingKeyFireFlyResultDownloadRetries:
			if in.ResultDownloadRetries < 1 || in.ResultDownloadRetries > 10 {
				return fmt.Errorf("firefly_result_download_retries must be in [1, 10]: got %d", in.ResultDownloadRetries)
			}
		}
	}
	return nil
}

func validateFireFlyHTTPURL(field, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("%s cannot be empty", field)
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	scheme := ""
	if parsed != nil {
		scheme = strings.ToLower(parsed.Scheme)
	}
	if err != nil || parsed == nil || parsed.Host == "" || (scheme != "http" && scheme != "https") {
		return fmt.Errorf("%s must be an http or https URL", field)
	}
	return nil
}

func validateFireFlyOrigin(field, raw string) error {
	origin := strings.TrimSpace(raw)
	if err := validateFireFlyHTTPURL(field, origin); err != nil {
		return err
	}
	parsed, err := url.Parse(origin)
	schemeSeparator := strings.Index(origin, "://")
	if err != nil || parsed == nil || schemeSeparator < 0 || parsed.User != nil || origin[schemeSeparator+3:] != parsed.Host {
		return fmt.Errorf("%s must be an http or https origin without userinfo, path, query, or fragment", field)
	}
	return nil
}

func validateFireFlyEndpoint(field, raw string) error {
	endpoint := strings.TrimSpace(raw)
	if endpoint == "" {
		return fmt.Errorf("%s cannot be empty", field)
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed == nil {
		return fmt.Errorf("%s must be an http(s) URL or a relative path starting with /", field)
	}
	if parsed.IsAbs() || parsed.Host != "" {
		return validateFireFlyHTTPURL(field, endpoint)
	}
	if !strings.HasPrefix(endpoint, "/") || strings.HasPrefix(endpoint, "//") {
		return fmt.Errorf("%s must be an http(s) URL or a relative path starting with /", field)
	}
	return nil
}

// ResolveFireFlyEndpointURL resolves a legacy relative endpoint against BaseURL.
// Relative endpoints never inherit BaseURL query parameters; an endpoint's own
// query is preserved. Absolute endpoint URLs bypass BaseURL unchanged.
func ResolveFireFlyEndpointURL(baseURL, endpoint string) (string, error) {
	baseURL = strings.TrimSpace(baseURL)
	endpoint = strings.TrimSpace(endpoint)
	if err := validateFireFlyEndpoint("firefly endpoint", endpoint); err != nil {
		return "", err
	}
	parsedEndpoint, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	if parsedEndpoint.IsAbs() {
		return endpoint, nil
	}
	if err := validateFireFlyHTTPURL("firefly_base_url", baseURL); err != nil {
		return "", err
	}
	parsedBase, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}
	parsedBase.Path = strings.TrimRight(parsedBase.Path, "/") + "/" + strings.TrimLeft(parsedEndpoint.Path, "/")
	parsedBase.RawPath = ""
	parsedBase.RawQuery = parsedEndpoint.RawQuery
	parsedBase.Fragment = parsedEndpoint.Fragment
	return parsedBase.String(), nil
}

func parseFireFlyIntInRange(raw string, min, max int) (int, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return 0, false
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < min || parsed > max {
		return 0, false
	}
	return parsed, true
}

func parseFireFlyBool(raw string) (bool, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return false, false
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return false, false
	}
	return parsed, true
}

func parseFireFlySessionPoolMode(raw string) (string, bool) {
	value := strings.TrimSpace(strings.ToLower(raw))
	switch value {
	case FireFlySessionPoolModeAccount, FireFlySessionPoolModeGlobalProxy:
		return value, true
	default:
		return "", false
	}
}

func normalizeFireFlyModelMappings(mappings []FireFlyModelMapping) []FireFlyModelMapping {
	out := make([]FireFlyModelMapping, 0, len(mappings))
	seen := make(map[string]struct{}, len(mappings))
	for _, mapping := range mappings {
		normalized := FireFlyModelMapping{
			ModelID:              strings.TrimSpace(mapping.ModelID),
			UpstreamModelID:      strings.TrimSpace(mapping.UpstreamModelID),
			UpstreamModelVersion: strings.TrimSpace(mapping.UpstreamModelVersion),
		}
		if normalized.ModelID != "" {
			if _, ok := seen[normalized.ModelID]; ok {
				continue
			}
			seen[normalized.ModelID] = struct{}{}
		}
		out = append(out, normalized)
	}
	return out
}

func parseFireFlyModelMappings(raw string) []FireFlyModelMapping {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var mappings []FireFlyModelMapping
	if err := json.Unmarshal([]byte(raw), &mappings); err != nil {
		return nil
	}
	return normalizeFireFlyModelMappings(mappings)
}

func fireFlyModelMappingsFromLegacyIDs(ids []string) []FireFlyModelMapping {
	defaults := make(map[string]FireFlyModelMapping, len(defaultFireFlyModelMappings))
	for _, mapping := range defaultFireFlyModelMappings {
		defaults[mapping.ModelID] = mapping
	}
	out := make([]FireFlyModelMapping, 0, len(ids))
	for _, id := range normalizeFireFlyModelIDs(ids) {
		if mapping, ok := defaults[id]; ok {
			out = append(out, mapping)
			continue
		}
		out = append(out, FireFlyModelMapping{ModelID: id, UpstreamModelID: id, UpstreamModelVersion: ""})
	}
	return out
}

func fireFlyModelIDsFromMappings(mappings []FireFlyModelMapping) []string {
	ids := make([]string, 0, len(mappings))
	for _, mapping := range normalizeFireFlyModelMappings(mappings) {
		ids = append(ids, mapping.ModelID)
	}
	return ids
}

func normalizeFireFlyModelIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func parseFireFlyModelIDs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return nil
	}
	return normalizeFireFlyModelIDs(ids)
}
