package admin

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// FireFlyModelMappingDTO 是 FireFly 模型映射的传输形态。
type FireFlyModelMappingDTO struct {
	ModelID              string `json:"model_id"`
	UpstreamModelID      string `json:"upstream_model_id"`
	UpstreamModelVersion string `json:"upstream_model_version"`
}

// FireFlySettingsDTO 是 FireFly 原生匿名链路全局设置的传输形态。
type FireFlySettingsDTO struct {
	BaseURL                              string                   `json:"firefly_base_url"`
	IMSTokenURL                          string                   `json:"firefly_ims_token_url"`
	ClientID                             string                   `json:"firefly_client_id"`
	Origin                               string                   `json:"firefly_origin"`
	Referer                              string                   `json:"firefly_referer"`
	UserAgent                            string                   `json:"firefly_user_agent"`
	TokenScope                           string                   `json:"firefly_token_scope"`
	FeatureAuthProfileURL                string                   `json:"firefly_feature_auth_profile_url"`
	IMSValidateTokenURL                  string                   `json:"firefly_ims_validate_token_url"`
	GeneratePath                         string                   `json:"firefly_generate_path"`
	UploadImagePath                      string                   `json:"firefly_upload_image_path"`
	PollAttempts                         int                      `json:"firefly_poll_attempts"`
	PollIntervalSeconds                  int                      `json:"firefly_poll_interval_seconds"`
	DeviceTTLSeconds                     int                      `json:"firefly_device_ttl_seconds"`
	DefaultModelID                       string                   `json:"firefly_default_model_id"`
	DefaultModelVersion                  string                   `json:"firefly_default_model_version,omitempty"`
	SessionPoolMode                      string                   `json:"firefly_session_pool_mode"`
	SessionWarmPoolEnabled               bool                     `json:"firefly_session_warm_pool_enabled"`
	SessionWarmPoolTargetReady           int                      `json:"firefly_session_warm_pool_target_ready"`
	SessionWarmPoolLowWatermark          int                      `json:"firefly_session_warm_pool_low_watermark"`
	SessionWarmPoolPerProxyTarget        int                      `json:"firefly_session_warm_pool_per_proxy_target"`
	SessionWarmPoolRefillBatchSize       int                      `json:"firefly_session_warm_pool_refill_batch_size"`
	SessionWarmPoolRefillIntervalSeconds int                      `json:"firefly_session_warm_pool_refill_interval_seconds"`
	SessionWarmPoolProxyCooldownSeconds  int                      `json:"firefly_session_warm_pool_proxy_cooldown_seconds"`
	Session429Switches                   int                      `json:"firefly_429_session_switches"`
	ReferenceDownloadRetries             int                      `json:"firefly_reference_download_retries"`
	ResultDownloadRetries                int                      `json:"firefly_result_download_retries"`
	ModelMappings                        []FireFlyModelMappingDTO `json:"firefly_model_mappings"`
}

// UpdateFireFlySettingsRequest 支持部分更新；nil 表示保留当前值。
type UpdateFireFlySettingsRequest struct {
	BaseURL                              *string                  `json:"firefly_base_url"`
	IMSTokenURL                          *string                  `json:"firefly_ims_token_url"`
	ClientID                             *string                  `json:"firefly_client_id"`
	Origin                               *string                  `json:"firefly_origin"`
	Referer                              *string                  `json:"firefly_referer"`
	UserAgent                            *string                  `json:"firefly_user_agent"`
	TokenScope                           *string                  `json:"firefly_token_scope"`
	FeatureAuthProfileURL                *string                  `json:"firefly_feature_auth_profile_url"`
	IMSValidateTokenURL                  *string                  `json:"firefly_ims_validate_token_url"`
	GeneratePath                         *string                  `json:"firefly_generate_path"`
	UploadImagePath                      *string                  `json:"firefly_upload_image_path"`
	PollAttempts                         *int                     `json:"firefly_poll_attempts"`
	PollIntervalSeconds                  *int                     `json:"firefly_poll_interval_seconds"`
	DeviceTTLSeconds                     *int                     `json:"firefly_device_ttl_seconds"`
	DefaultModelID                       *string                  `json:"firefly_default_model_id"`
	SessionPoolMode                      *string                  `json:"firefly_session_pool_mode"`
	SessionWarmPoolEnabled               *bool                    `json:"firefly_session_warm_pool_enabled"`
	SessionWarmPoolTargetReady           *int                     `json:"firefly_session_warm_pool_target_ready"`
	SessionWarmPoolLowWatermark          *int                     `json:"firefly_session_warm_pool_low_watermark"`
	SessionWarmPoolPerProxyTarget        *int                     `json:"firefly_session_warm_pool_per_proxy_target"`
	SessionWarmPoolRefillBatchSize       *int                     `json:"firefly_session_warm_pool_refill_batch_size"`
	SessionWarmPoolRefillIntervalSeconds *int                     `json:"firefly_session_warm_pool_refill_interval_seconds"`
	SessionWarmPoolProxyCooldownSeconds  *int                     `json:"firefly_session_warm_pool_proxy_cooldown_seconds"`
	Session429Switches                   *int                     `json:"firefly_429_session_switches"`
	ReferenceDownloadRetries             *int                     `json:"firefly_reference_download_retries"`
	ResultDownloadRetries                *int                     `json:"firefly_result_download_retries"`
	ModelMappings                        []FireFlyModelMappingDTO `json:"firefly_model_mappings"`
	ModelIDs                             []string                 `json:"firefly_model_ids"`
	DefaultModelVersion                  *string                  `json:"firefly_default_model_version"`
}

func (h *SettingHandler) GetFireFlySettings(c *gin.Context) {
	settings, err := h.settingService.GetFireFlySettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, fireFlySettingsDTOFromService(settings))
}

func (h *SettingHandler) UpdateFireFlySettings(c *gin.Context) {
	var req UpdateFireFlySettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	ctx := c.Request.Context()
	current, err := h.settingService.GetFireFlySettings(ctx)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	merged := mergeFireFlySettings(current, &req)
	if err := h.settingService.UpdateFireFlySettingsFields(ctx, merged, fireFlySettingsRequestKeys(&req)); err != nil {
		if isFireFlyValidationError(err) {
			response.BadRequest(c, err.Error())
			return
		}
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, fireFlySettingsDTOFromService(merged))
}

func fireFlySettingsDTOFromService(in *service.FireFlySettings) FireFlySettingsDTO {
	if in == nil {
		return FireFlySettingsDTO{}
	}
	return FireFlySettingsDTO{
		BaseURL:                              in.BaseURL,
		IMSTokenURL:                          in.IMSTokenURL,
		ClientID:                             in.ClientID,
		Origin:                               in.Origin,
		Referer:                              in.Referer,
		UserAgent:                            in.UserAgent,
		TokenScope:                           in.TokenScope,
		FeatureAuthProfileURL:                in.FeatureAuthProfileURL,
		IMSValidateTokenURL:                  in.IMSValidateTokenURL,
		GeneratePath:                         resolveFireFlySettingsEndpoint(in.BaseURL, in.GeneratePath),
		UploadImagePath:                      resolveFireFlySettingsEndpoint(in.BaseURL, in.UploadImagePath),
		PollAttempts:                         in.PollAttempts,
		PollIntervalSeconds:                  in.PollIntervalSeconds,
		DeviceTTLSeconds:                     in.DeviceTTLSeconds,
		DefaultModelID:                       in.DefaultModelID,
		DefaultModelVersion:                  in.DefaultModelVersion,
		SessionPoolMode:                      in.SessionPoolMode,
		SessionWarmPoolEnabled:               in.SessionWarmPoolEnabled,
		SessionWarmPoolTargetReady:           in.SessionWarmPoolTargetReady,
		SessionWarmPoolLowWatermark:          in.SessionWarmPoolLowWatermark,
		SessionWarmPoolPerProxyTarget:        in.SessionWarmPoolPerProxyTarget,
		SessionWarmPoolRefillBatchSize:       in.SessionWarmPoolRefillBatchSize,
		SessionWarmPoolRefillIntervalSeconds: in.SessionWarmPoolRefillIntervalSeconds,
		SessionWarmPoolProxyCooldownSeconds:  in.SessionWarmPoolProxyCooldownSeconds,
		Session429Switches:                   in.Session429Switches,
		ReferenceDownloadRetries:             in.ReferenceDownloadRetries,
		ResultDownloadRetries:                in.ResultDownloadRetries,
		ModelMappings:                        fireFlyModelMappingDTOsFromService(in.ModelMappings),
	}
}

func resolveFireFlySettingsEndpoint(baseURL, endpoint string) string {
	resolved, err := service.ResolveFireFlyEndpointURL(baseURL, endpoint)
	if err != nil {
		return strings.TrimSpace(endpoint)
	}
	return resolved
}

func mergeFireFlySettings(base *service.FireFlySettings, req *UpdateFireFlySettingsRequest) *service.FireFlySettings {
	if base == nil {
		base = &service.FireFlySettings{}
	}
	out := *base
	out.ModelMappings = append([]service.FireFlyModelMapping(nil), base.ModelMappings...)
	if req == nil {
		return &out
	}
	if req.BaseURL != nil {
		out.BaseURL = strings.TrimSpace(*req.BaseURL)
	}
	if req.IMSTokenURL != nil {
		out.IMSTokenURL = strings.TrimSpace(*req.IMSTokenURL)
	}
	if req.ClientID != nil {
		out.ClientID = strings.TrimSpace(*req.ClientID)
	}
	if req.Origin != nil {
		out.Origin = strings.TrimSpace(*req.Origin)
	}
	if req.Referer != nil {
		out.Referer = strings.TrimSpace(*req.Referer)
	}
	if req.UserAgent != nil {
		out.UserAgent = strings.TrimSpace(*req.UserAgent)
	}
	if req.TokenScope != nil {
		out.TokenScope = strings.TrimSpace(*req.TokenScope)
	}
	if req.FeatureAuthProfileURL != nil {
		out.FeatureAuthProfileURL = strings.TrimSpace(*req.FeatureAuthProfileURL)
	}
	if req.IMSValidateTokenURL != nil {
		out.IMSValidateTokenURL = strings.TrimSpace(*req.IMSValidateTokenURL)
	}
	if req.GeneratePath != nil {
		out.GeneratePath = strings.TrimSpace(*req.GeneratePath)
	}
	if req.UploadImagePath != nil {
		out.UploadImagePath = strings.TrimSpace(*req.UploadImagePath)
	}
	if req.PollAttempts != nil {
		out.PollAttempts = *req.PollAttempts
	}
	if req.PollIntervalSeconds != nil {
		out.PollIntervalSeconds = *req.PollIntervalSeconds
	}
	if req.DeviceTTLSeconds != nil {
		out.DeviceTTLSeconds = *req.DeviceTTLSeconds
	}
	if req.DefaultModelID != nil {
		out.DefaultModelID = strings.TrimSpace(*req.DefaultModelID)
	}
	if req.DefaultModelVersion != nil {
		out.DefaultModelVersion = strings.TrimSpace(*req.DefaultModelVersion)
	}
	if req.SessionPoolMode != nil {
		out.SessionPoolMode = strings.TrimSpace(*req.SessionPoolMode)
	}
	if req.SessionWarmPoolEnabled != nil {
		out.SessionWarmPoolEnabled = *req.SessionWarmPoolEnabled
	}
	if req.SessionWarmPoolTargetReady != nil {
		out.SessionWarmPoolTargetReady = *req.SessionWarmPoolTargetReady
	}
	if req.SessionWarmPoolLowWatermark != nil {
		out.SessionWarmPoolLowWatermark = *req.SessionWarmPoolLowWatermark
	}
	if req.SessionWarmPoolPerProxyTarget != nil {
		out.SessionWarmPoolPerProxyTarget = *req.SessionWarmPoolPerProxyTarget
	}
	if req.SessionWarmPoolRefillBatchSize != nil {
		out.SessionWarmPoolRefillBatchSize = *req.SessionWarmPoolRefillBatchSize
	}
	if req.SessionWarmPoolRefillIntervalSeconds != nil {
		out.SessionWarmPoolRefillIntervalSeconds = *req.SessionWarmPoolRefillIntervalSeconds
	}
	if req.SessionWarmPoolProxyCooldownSeconds != nil {
		out.SessionWarmPoolProxyCooldownSeconds = *req.SessionWarmPoolProxyCooldownSeconds
	}
	if req.Session429Switches != nil {
		out.Session429Switches = *req.Session429Switches
	}
	if req.ReferenceDownloadRetries != nil {
		out.ReferenceDownloadRetries = *req.ReferenceDownloadRetries
	}
	if req.ResultDownloadRetries != nil {
		out.ResultDownloadRetries = *req.ResultDownloadRetries
	}
	if req.ModelMappings != nil {
		out.ModelMappings = fireFlyModelMappingsFromDTOs(req.ModelMappings)
	} else if req.ModelIDs != nil {
		out.ModelMappings = fireFlyModelMappingsFromLegacyIDs(req.ModelIDs)
	}
	return &out
}

func fireFlySettingsRequestKeys(req *UpdateFireFlySettingsRequest) []string {
	if req == nil {
		return nil
	}
	keys := make([]string, 0, 24)
	if req.BaseURL != nil {
		keys = append(keys, service.SettingKeyFireFlyBaseURL)
	}
	if req.IMSTokenURL != nil {
		keys = append(keys, service.SettingKeyFireFlyIMSTokenURL)
	}
	if req.ClientID != nil {
		keys = append(keys, service.SettingKeyFireFlyClientID)
	}
	if req.Origin != nil {
		keys = append(keys, service.SettingKeyFireFlyOrigin)
	}
	if req.Referer != nil {
		keys = append(keys, service.SettingKeyFireFlyReferer)
	}
	if req.UserAgent != nil {
		keys = append(keys, service.SettingKeyFireFlyUserAgent)
	}
	if req.TokenScope != nil {
		keys = append(keys, service.SettingKeyFireFlyTokenScope)
	}
	if req.FeatureAuthProfileURL != nil {
		keys = append(keys, service.SettingKeyFireFlyFeatureAuthProfileURL)
	}
	if req.IMSValidateTokenURL != nil {
		keys = append(keys, service.SettingKeyFireFlyIMSValidateTokenURL)
	}
	if req.GeneratePath != nil {
		keys = append(keys, service.SettingKeyFireFlyGeneratePath)
	}
	if req.UploadImagePath != nil {
		keys = append(keys, service.SettingKeyFireFlyUploadImagePath)
	}
	if req.PollAttempts != nil {
		keys = append(keys, service.SettingKeyFireFlyPollAttempts)
	}
	if req.PollIntervalSeconds != nil {
		keys = append(keys, service.SettingKeyFireFlyPollIntervalSeconds)
	}
	if req.DeviceTTLSeconds != nil {
		keys = append(keys, service.SettingKeyFireFlyDeviceTTLSeconds)
	}
	if req.DefaultModelID != nil {
		keys = append(keys, service.SettingKeyFireFlyDefaultModelID)
	}
	if req.DefaultModelVersion != nil {
		keys = append(keys, service.SettingKeyFireFlyDefaultModelVersion)
	}
	if req.SessionPoolMode != nil {
		keys = append(keys, service.SettingKeyFireFlySessionPoolMode)
	}
	if req.SessionWarmPoolEnabled != nil {
		keys = append(keys, service.SettingKeyFireFlySessionWarmPoolEnabled)
	}
	if req.SessionWarmPoolTargetReady != nil {
		keys = append(keys, service.SettingKeyFireFlySessionWarmPoolTargetReady)
	}
	if req.SessionWarmPoolLowWatermark != nil {
		keys = append(keys, service.SettingKeyFireFlySessionWarmPoolLowWatermark)
	}
	if req.SessionWarmPoolPerProxyTarget != nil {
		keys = append(keys, service.SettingKeyFireFlySessionWarmPoolPerProxyTarget)
	}
	if req.SessionWarmPoolRefillBatchSize != nil {
		keys = append(keys, service.SettingKeyFireFlySessionWarmPoolRefillBatchSize)
	}
	if req.SessionWarmPoolRefillIntervalSeconds != nil {
		keys = append(keys, service.SettingKeyFireFlySessionWarmPoolRefillIntervalSeconds)
	}
	if req.SessionWarmPoolProxyCooldownSeconds != nil {
		keys = append(keys, service.SettingKeyFireFlySessionWarmPoolProxyCooldownSeconds)
	}
	if req.Session429Switches != nil {
		keys = append(keys, service.SettingKeyFireFly429SessionSwitches)
	}
	if req.ReferenceDownloadRetries != nil {
		keys = append(keys, service.SettingKeyFireFlyReferenceDownloadRetries)
	}
	if req.ResultDownloadRetries != nil {
		keys = append(keys, service.SettingKeyFireFlyResultDownloadRetries)
	}
	if req.ModelMappings != nil {
		keys = append(keys, service.SettingKeyFireFlyModelMappings)
	} else if req.ModelIDs != nil {
		keys = append(keys, service.SettingKeyFireFlyModelMappings)
	}
	return keys
}

func isFireFlyValidationError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "firefly_") || strings.Contains(msg, "firefly settings")
}

func fireFlyModelMappingDTOsFromService(mappings []service.FireFlyModelMapping) []FireFlyModelMappingDTO {
	out := make([]FireFlyModelMappingDTO, 0, len(mappings))
	for _, mapping := range mappings {
		out = append(out, FireFlyModelMappingDTO{
			ModelID:              mapping.ModelID,
			UpstreamModelID:      mapping.UpstreamModelID,
			UpstreamModelVersion: mapping.UpstreamModelVersion,
		})
	}
	return out
}

func fireFlyModelMappingsFromDTOs(mappings []FireFlyModelMappingDTO) []service.FireFlyModelMapping {
	out := make([]service.FireFlyModelMapping, 0, len(mappings))
	seen := make(map[string]struct{}, len(mappings))
	for _, mapping := range mappings {
		normalized := service.FireFlyModelMapping{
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

func fireFlyModelMappingsFromLegacyIDs(ids []string) []service.FireFlyModelMapping {
	out := make([]service.FireFlyModelMapping, 0, len(ids))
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
		out = append(out, service.FireFlyModelMapping{ModelID: trimmed, UpstreamModelID: legacyFireFlyUpstreamModelID(trimmed), UpstreamModelVersion: legacyFireFlyUpstreamModelVersion(trimmed)})
	}
	return out
}

func legacyFireFlyUpstreamModelID(modelID string) string {
	switch modelID {
	case "gpt-image-2", "gpt-image-1.5", "gpt-image-1":
		return "gpt-image"
	case "imagen-4", "imagen-3":
		return "imagen"
	case "gemini-flash-3", "gemini-flash-1":
		return "gemini-flash"
	case "flux-pro":
		return "fluxPro"
	case "flux-ultra":
		return "fluxUltra"
	case "flux-pro-2", "flux-kontext-pro", "flux-kontext-max":
		return "flux"
	case "runway":
		return "runway-gen4-image"
	default:
		return modelID
	}
}

func legacyFireFlyUpstreamModelVersion(modelID string) string {
	switch modelID {
	case "gpt-image-2":
		return "2"
	case "gpt-image-1.5":
		return "1.5"
	case "gpt-image-1":
		return "1"
	case "imagen-4":
		return "4.0-generate-preview"
	case "imagen-3":
		return "3.0-generate-002"
	case "gemini-flash-3":
		return "nano-banana-3"
	case "gemini-flash-1":
		return "nano-banana"
	case "flux-pro", "flux-ultra":
		return "1.1"
	case "flux-pro-2":
		return "fluxPro-2"
	case "flux-kontext-pro":
		return "fluxKontextPro"
	case "flux-kontext-max":
		return "fluxKontextMax"
	default:
		return ""
	}
}
