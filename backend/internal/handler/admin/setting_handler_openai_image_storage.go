package admin

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func defaultOpenAIChatImageObjectStorageSettingsDTO() dto.OpenAIChatImageObjectStorageSettings {
	defaults := service.DefaultOpenAIChatImageObjectStorageConfig()
	return openAIChatImageObjectStorageSettingsFromService(&defaults)
}

func openAIChatImageObjectStorageSettingsFromService(cfg *service.OpenAIChatImageObjectStorageConfig) dto.OpenAIChatImageObjectStorageSettings {
	defaults := service.DefaultOpenAIChatImageObjectStorageConfig()
	if cfg == nil {
		cfg = &defaults
	}
	return dto.OpenAIChatImageObjectStorageSettings{
		Enabled:                   cfg.Enabled,
		Endpoint:                  cfg.Endpoint,
		Region:                    cfg.Region,
		Bucket:                    cfg.Bucket,
		AccessKeyID:               cfg.AccessKeyID,
		SecretAccessKey:           cfg.SecretAccessKey,
		SecretAccessKeyConfigured: cfg.SecretAccessKeyConfigured,
		Prefix:                    cfg.Prefix,
		ProxyID:                   cfg.ProxyID,
		ForcePathStyle:            cfg.ForcePathStyle,
		URLStrategy:               cfg.URLStrategy,
		PublicBaseURL:             cfg.PublicBaseURL,
		PresignTTLSeconds:         cfg.PresignTTLSeconds,
		UploadTimeoutSeconds:      cfg.UploadTimeoutSeconds,
		MaxBytes:                  cfg.MaxBytes,
		MirrorRemoteURL:           cfg.MirrorRemoteURL,
		FallbackToDataURL:         cfg.FallbackToDataURL,
	}
}

func openAIChatImageObjectStorageServiceConfigFromDTO(cfg dto.OpenAIChatImageObjectStorageSettings) service.OpenAIChatImageObjectStorageConfig {
	return service.OpenAIChatImageObjectStorageConfig{
		Enabled:                   cfg.Enabled,
		Endpoint:                  cfg.Endpoint,
		Region:                    cfg.Region,
		Bucket:                    cfg.Bucket,
		AccessKeyID:               cfg.AccessKeyID,
		SecretAccessKey:           cfg.SecretAccessKey,
		SecretAccessKeyConfigured: cfg.SecretAccessKeyConfigured,
		Prefix:                    cfg.Prefix,
		ProxyID:                   cfg.ProxyID,
		ForcePathStyle:            cfg.ForcePathStyle,
		URLStrategy:               cfg.URLStrategy,
		PublicBaseURL:             cfg.PublicBaseURL,
		PresignTTLSeconds:         cfg.PresignTTLSeconds,
		UploadTimeoutSeconds:      cfg.UploadTimeoutSeconds,
		MaxBytes:                  cfg.MaxBytes,
		MirrorRemoteURL:           cfg.MirrorRemoteURL,
		FallbackToDataURL:         cfg.FallbackToDataURL,
	}
}

func (h *SettingHandler) getOpenAIChatImageObjectStorageSettings(ctx context.Context) (dto.OpenAIChatImageObjectStorageSettings, error) {
	if h.openAIChatImageObjectStorageService == nil {
		return defaultOpenAIChatImageObjectStorageSettingsDTO(), nil
	}
	cfg, err := h.openAIChatImageObjectStorageService.GetConfig(ctx)
	if err != nil {
		return dto.OpenAIChatImageObjectStorageSettings{}, err
	}
	return openAIChatImageObjectStorageSettingsFromService(cfg), nil
}

// TestOpenAIChatImageObjectStorage 测试 OpenAI Chat 图片对象存储连接。
// POST /api/v1/admin/settings/openai/chat-image-object-storage/test
func (h *SettingHandler) TestOpenAIChatImageObjectStorage(c *gin.Context) {
	if h.openAIChatImageObjectStorageService == nil {
		response.Success(c, gin.H{"ok": false, "message": "OpenAI chat image object storage service is unavailable"})
		return
	}

	var req dto.OpenAIChatImageObjectStorageSettings
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	if err := h.openAIChatImageObjectStorageService.TestConnection(c.Request.Context(), openAIChatImageObjectStorageServiceConfigFromDTO(req)); err != nil {
		response.Success(c, gin.H{"ok": false, "message": err.Error()})
		return
	}
	response.Success(c, gin.H{"ok": true, "message": "connection successful"})
}
