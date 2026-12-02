package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/google/uuid"
)

type OpenAIChatImageObjectStorageConfig struct {
	Enabled                   bool   `json:"enabled"`
	Endpoint                  string `json:"endpoint"`
	Region                    string `json:"region"`
	Bucket                    string `json:"bucket"`
	AccessKeyID               string `json:"access_key_id"`
	SecretAccessKey           string `json:"secret_access_key,omitempty"`
	SecretAccessKeyConfigured bool   `json:"secret_access_key_configured"`
	Prefix                    string `json:"prefix"`
	ProxyID                   *int64 `json:"proxy_id,omitempty"`
	ProxyURL                  string `json:"-"`
	ForcePathStyle            bool   `json:"force_path_style"`
	URLStrategy               string `json:"url_strategy"`
	PublicBaseURL             string `json:"public_base_url"`
	PresignTTLSeconds         int    `json:"presign_ttl_seconds"`
	UploadTimeoutSeconds      int    `json:"upload_timeout_seconds"`
	MaxBytes                  int64  `json:"max_bytes"`
	MirrorRemoteURL           bool   `json:"mirror_remote_url"`
	FallbackToDataURL         bool   `json:"fallback_to_data_url"`
}

type openAIChatImageObjectStorageConfigPayload struct {
	Enabled              *bool   `json:"enabled"`
	Endpoint             *string `json:"endpoint"`
	Region               *string `json:"region"`
	Bucket               *string `json:"bucket"`
	AccessKeyID          *string `json:"access_key_id"`
	SecretAccessKey      *string `json:"secret_access_key"`
	Prefix               *string `json:"prefix"`
	ProxyID              *int64  `json:"proxy_id,omitempty"`
	ForcePathStyle       *bool   `json:"force_path_style"`
	URLStrategy          *string `json:"url_strategy"`
	PublicBaseURL        *string `json:"public_base_url"`
	PresignTTLSeconds    *int    `json:"presign_ttl_seconds"`
	UploadTimeoutSeconds *int    `json:"upload_timeout_seconds"`
	MaxBytes             *int64  `json:"max_bytes"`
	MirrorRemoteURL      *bool   `json:"mirror_remote_url"`
	FallbackToDataURL    *bool   `json:"fallback_to_data_url"`
}

type OpenAIChatImageObjectStorageService struct {
	settingRepo   SettingRepository
	proxyRepo     ProxyRepository
	proxyResolver *ProxyResolver
	encryptor     SecretEncryptor
	storeFactory  ObjectStoreFactory
}

func DefaultOpenAIChatImageObjectStorageConfig() OpenAIChatImageObjectStorageConfig {
	return OpenAIChatImageObjectStorageConfig{
		Enabled:              false,
		Endpoint:             "",
		Region:               "us-east-1",
		Bucket:               "",
		AccessKeyID:          "",
		Prefix:               "openai-images",
		ForcePathStyle:       true,
		URLStrategy:          "presigned_url",
		PublicBaseURL:        "",
		PresignTTLSeconds:    86400,
		UploadTimeoutSeconds: 30,
		MaxBytes:             20971520,
		MirrorRemoteURL:      true,
		FallbackToDataURL:    false,
	}
}

func NewOpenAIChatImageObjectStorageService(settingRepo SettingRepository, encryptor SecretEncryptor, storeFactory ObjectStoreFactory) *OpenAIChatImageObjectStorageService {
	return &OpenAIChatImageObjectStorageService{
		settingRepo:  settingRepo,
		encryptor:    encryptor,
		storeFactory: storeFactory,
	}
}

func (s *OpenAIChatImageObjectStorageService) SetProxyRepository(repo ProxyRepository) {
	s.proxyRepo = repo
}

func (s *OpenAIChatImageObjectStorageService) SetProxyResolver(resolver *ProxyResolver) {
	s.proxyResolver = resolver
}

func (s *OpenAIChatImageObjectStorageService) GetConfig(ctx context.Context) (*OpenAIChatImageObjectStorageConfig, error) {
	cfg, _, err := s.loadConfig(ctx)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		defaults := DefaultOpenAIChatImageObjectStorageConfig()
		return &defaults, nil
	}
	cfg.SecretAccessKeyConfigured = strings.TrimSpace(cfg.SecretAccessKey) != ""
	cfg.SecretAccessKey = ""
	cfg.ProxyURL = ""
	return cfg, nil
}

func (s *OpenAIChatImageObjectStorageService) ValidateConfigForUpdate(ctx context.Context, cfg OpenAIChatImageObjectStorageConfig) error {
	_, err := s.prepareConfigForUpdate(ctx, cfg, true)
	return err
}

func (s *OpenAIChatImageObjectStorageService) PrepareConfigValueForUpdate(ctx context.Context, cfg OpenAIChatImageObjectStorageConfig) (string, *OpenAIChatImageObjectStorageConfig, error) {
	normalized, err := s.prepareConfigForUpdate(ctx, cfg, false)
	if err != nil {
		return "", nil, err
	}

	data, err := json.Marshal(normalized)
	if err != nil {
		return "", nil, fmt.Errorf("marshal openai chat image object storage config: %w", err)
	}

	responseCfg := normalized
	responseCfg.SecretAccessKey = ""
	responseCfg.ProxyURL = ""
	return string(data), &responseCfg, nil
}

func (s *OpenAIChatImageObjectStorageService) UpdateConfig(ctx context.Context, cfg OpenAIChatImageObjectStorageConfig) (*OpenAIChatImageObjectStorageConfig, error) {
	data, responseCfg, err := s.PrepareConfigValueForUpdate(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := s.settingRepo.Set(ctx, SettingKeyOpenAIChatImageObjectStorageConfig, data); err != nil {
		return nil, fmt.Errorf("save openai chat image object storage config: %w", err)
	}
	return responseCfg, nil
}

func (s *OpenAIChatImageObjectStorageService) TestConnection(ctx context.Context, cfg OpenAIChatImageObjectStorageConfig) (err error) {
	if s.storeFactory == nil {
		return fmt.Errorf("object store factory is not configured")
	}

	normalized := normalizeOpenAIChatImageObjectStorageConfig(cfg)
	needsStoredSecret := strings.TrimSpace(normalized.SecretAccessKey) == ""
	needsStoredProxy := cfg.ProxyID == nil
	var savedCfg *OpenAIChatImageObjectStorageConfig
	if needsStoredSecret || needsStoredProxy {
		var loadErr error
		savedCfg, _, loadErr = s.loadConfig(ctx)
		if loadErr != nil {
			return loadErr
		}
	}
	if needsStoredSecret && savedCfg != nil {
		normalized.SecretAccessKey = savedCfg.SecretAccessKey
	}
	if needsStoredProxy {
		if savedCfg != nil {
			normalized.ProxyID = savedCfg.ProxyID
		} else {
			normalized.ProxyID = nil
		}
	} else {
		normalized.ProxyID = normalizeOpenAIChatImageObjectStorageProxyID(cfg.ProxyID)
	}

	if normalized.Bucket == "" || normalized.AccessKeyID == "" || strings.TrimSpace(normalized.SecretAccessKey) == "" {
		return fmt.Errorf("incomplete object storage config: bucket, access_key_id, secret_access_key are required")
	}
	if err := validateOpenAIChatImageObjectStorageURLStrategy(normalized.URLStrategy); err != nil {
		return err
	}
	if err := validateOpenAIChatImageObjectStoragePublicBaseURL(normalized.URLStrategy, normalized.PublicBaseURL); err != nil {
		return err
	}

	resolvedCfg, err := s.resolveOpenAIChatImageObjectStorageConfigProxy(ctx, &normalized)
	if err != nil {
		return err
	}
	store, err := s.storeFactory(ctx, toOpenAIChatImageObjectStorageS3Config(*resolvedCfg))
	if err != nil {
		return err
	}
	if err := store.HeadBucket(ctx); err != nil {
		return err
	}

	healthcheckKey := buildOpenAIChatImageObjectStorageHealthcheckKey(resolvedCfg.Prefix)
	uploadCtx := ctx
	cancel := func() {}
	if resolvedCfg.UploadTimeoutSeconds > 0 {
		uploadCtx, cancel = context.WithTimeout(ctx, time.Duration(resolvedCfg.UploadTimeoutSeconds)*time.Second)
	}
	defer cancel()

	uploaded := false
	defer func() {
		if !uploaded {
			return
		}
		deleteErr := store.Delete(ctx, healthcheckKey)
		if shouldIgnoreOpenAIChatImageObjectStorageDeleteError(deleteErr) {
			return
		}
		if err == nil {
			err = deleteErr
			return
		}
		err = errors.Join(err, fmt.Errorf("cleanup healthcheck object: %w", deleteErr))
	}()

	payload := fmt.Sprintf("openai chat image object storage healthcheck %s", uuid.NewString())
	if _, err := store.Upload(uploadCtx, healthcheckKey, strings.NewReader(payload), "text/plain; charset=utf-8"); err != nil {
		return err
	}
	uploaded = true
	if resolvedCfg.URLStrategy == "presigned_url" {
		if _, err := store.PresignURL(ctx, healthcheckKey, time.Duration(resolvedCfg.PresignTTLSeconds)*time.Second); err != nil {
			return err
		}
	}
	return nil
}

func (s *OpenAIChatImageObjectStorageService) loadConfig(ctx context.Context) (*OpenAIChatImageObjectStorageConfig, string, error) {
	raw, err := s.settingRepo.GetValue(ctx, SettingKeyOpenAIChatImageObjectStorageConfig)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return nil, "", nil
		}
		return nil, "", fmt.Errorf("get openai chat image object storage config: %w", err)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, "", nil
	}

	cfg, rawSecret, err := parseOpenAIChatImageObjectStorageConfig(raw)
	if err != nil {
		return nil, "", fmt.Errorf("parse openai chat image object storage config: %w", err)
	}
	if rawSecret != "" {
		cfg.SecretAccessKey = rawSecret
		if s.encryptor == nil {
			logger.LegacyPrintf("service.openai_chat_image_object_storage", "secret encryptor is nil, using stored secret value as-is")
		} else if decrypted, decryptErr := s.encryptor.Decrypt(rawSecret); decryptErr != nil {
			logger.LegacyPrintf("service.openai_chat_image_object_storage", "secret_access_key decrypt failed, falling back to legacy plaintext value: %v", decryptErr)
		} else {
			cfg.SecretAccessKey = decrypted
		}
	}
	cfg.SecretAccessKeyConfigured = strings.TrimSpace(rawSecret) != ""
	cfg.ProxyURL = ""
	return cfg, rawSecret, nil
}

func parseOpenAIChatImageObjectStorageConfig(raw string) (*OpenAIChatImageObjectStorageConfig, string, error) {
	var payload openAIChatImageObjectStorageConfigPayload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, "", err
	}
	cfg := DefaultOpenAIChatImageObjectStorageConfig()
	if payload.Enabled != nil {
		cfg.Enabled = *payload.Enabled
	}
	if payload.Endpoint != nil {
		cfg.Endpoint = strings.TrimSpace(*payload.Endpoint)
	}
	if payload.Region != nil {
		cfg.Region = strings.TrimSpace(*payload.Region)
	}
	if payload.Bucket != nil {
		cfg.Bucket = strings.TrimSpace(*payload.Bucket)
	}
	if payload.AccessKeyID != nil {
		cfg.AccessKeyID = strings.TrimSpace(*payload.AccessKeyID)
	}
	rawSecret := ""
	if payload.SecretAccessKey != nil {
		rawSecret = strings.TrimSpace(*payload.SecretAccessKey)
	}
	if payload.Prefix != nil {
		cfg.Prefix = normalizeOpenAIChatImageObjectStoragePrefix(*payload.Prefix)
	}
	cfg.ProxyID = normalizeOpenAIChatImageObjectStorageProxyID(payload.ProxyID)
	cfg.ProxyURL = ""
	if payload.ForcePathStyle != nil {
		cfg.ForcePathStyle = *payload.ForcePathStyle
	}
	if payload.URLStrategy != nil {
		cfg.URLStrategy = normalizeOpenAIChatImageObjectStorageURLStrategy(*payload.URLStrategy)
	}
	if payload.PublicBaseURL != nil {
		cfg.PublicBaseURL = strings.TrimSpace(*payload.PublicBaseURL)
	}
	if payload.PresignTTLSeconds != nil && *payload.PresignTTLSeconds > 0 {
		cfg.PresignTTLSeconds = *payload.PresignTTLSeconds
	}
	if payload.UploadTimeoutSeconds != nil && *payload.UploadTimeoutSeconds > 0 {
		cfg.UploadTimeoutSeconds = *payload.UploadTimeoutSeconds
	}
	if payload.MaxBytes != nil && *payload.MaxBytes > 0 {
		cfg.MaxBytes = *payload.MaxBytes
	}
	if payload.MirrorRemoteURL != nil {
		cfg.MirrorRemoteURL = *payload.MirrorRemoteURL
	}
	if payload.FallbackToDataURL != nil {
		cfg.FallbackToDataURL = *payload.FallbackToDataURL
	}
	return &cfg, rawSecret, nil
}

func (s *OpenAIChatImageObjectStorageService) prepareConfigForUpdate(ctx context.Context, cfg OpenAIChatImageObjectStorageConfig, requireCompleteWhenEnabled bool) (OpenAIChatImageObjectStorageConfig, error) {
	normalized := normalizeOpenAIChatImageObjectStorageConfig(cfg)
	storedCfg, rawStoredSecret, err := s.loadConfig(ctx)
	if err != nil {
		return OpenAIChatImageObjectStorageConfig{}, err
	}

	newSecret := strings.TrimSpace(cfg.SecretAccessKey)
	switch {
	case newSecret != "":
		if s.encryptor == nil {
			return OpenAIChatImageObjectStorageConfig{}, fmt.Errorf("secret encryptor is not configured")
		}
		encrypted, err := s.encryptor.Encrypt(newSecret)
		if err != nil {
			return OpenAIChatImageObjectStorageConfig{}, fmt.Errorf("encrypt secret_access_key: %w", err)
		}
		normalized.SecretAccessKey = encrypted
	case rawStoredSecret != "":
		normalized.SecretAccessKey = rawStoredSecret
	default:
		normalized.SecretAccessKey = ""
	}
	if cfg.ProxyID == nil {
		if storedCfg != nil {
			normalized.ProxyID = storedCfg.ProxyID
		} else {
			normalized.ProxyID = nil
		}
	} else {
		normalized.ProxyID = normalizeOpenAIChatImageObjectStorageProxyID(cfg.ProxyID)
	}
	normalized.ProxyURL = ""
	normalized.SecretAccessKeyConfigured = strings.TrimSpace(normalized.SecretAccessKey) != ""
	if err := validateOpenAIChatImageObjectStorageConfigForSave(normalized, requireCompleteWhenEnabled); err != nil {
		return OpenAIChatImageObjectStorageConfig{}, err
	}
	return normalized, nil
}

func normalizeOpenAIChatImageObjectStorageConfig(cfg OpenAIChatImageObjectStorageConfig) OpenAIChatImageObjectStorageConfig {
	defaults := DefaultOpenAIChatImageObjectStorageConfig()
	defaults.Enabled = cfg.Enabled
	defaults.Endpoint = strings.TrimSpace(cfg.Endpoint)
	if trimmed := strings.TrimSpace(cfg.Region); trimmed != "" {
		defaults.Region = trimmed
	}
	defaults.Bucket = strings.TrimSpace(cfg.Bucket)
	defaults.AccessKeyID = strings.TrimSpace(cfg.AccessKeyID)
	defaults.SecretAccessKey = strings.TrimSpace(cfg.SecretAccessKey)
	defaults.Prefix = normalizeOpenAIChatImageObjectStoragePrefix(cfg.Prefix)
	defaults.ProxyID = normalizeOpenAIChatImageObjectStorageProxyID(cfg.ProxyID)
	defaults.ProxyURL = ""
	defaults.ForcePathStyle = cfg.ForcePathStyle
	defaults.URLStrategy = normalizeOpenAIChatImageObjectStorageURLStrategy(cfg.URLStrategy)
	defaults.PublicBaseURL = strings.TrimSpace(cfg.PublicBaseURL)
	if cfg.PresignTTLSeconds > 0 {
		defaults.PresignTTLSeconds = cfg.PresignTTLSeconds
	}
	if cfg.UploadTimeoutSeconds > 0 {
		defaults.UploadTimeoutSeconds = cfg.UploadTimeoutSeconds
	}
	if cfg.MaxBytes > 0 {
		defaults.MaxBytes = cfg.MaxBytes
	}
	defaults.MirrorRemoteURL = cfg.MirrorRemoteURL
	defaults.FallbackToDataURL = cfg.FallbackToDataURL
	defaults.SecretAccessKeyConfigured = strings.TrimSpace(defaults.SecretAccessKey) != ""
	return defaults
}

func normalizeOpenAIChatImageObjectStoragePrefix(prefix string) string {
	return strings.Trim(strings.TrimSpace(prefix), "/")
}

func buildOpenAIChatImageObjectStorageKey(prefix string, parts ...string) string {
	segments := make([]string, 0, len(parts)+1)
	if normalizedPrefix := normalizeOpenAIChatImageObjectStoragePrefix(prefix); normalizedPrefix != "" {
		segments = append(segments, normalizedPrefix)
	}
	for _, part := range parts {
		segment := strings.Trim(strings.TrimSpace(part), "/")
		if segment == "" {
			continue
		}
		segments = append(segments, segment)
	}
	return strings.Join(segments, "/")
}

func normalizeOpenAIChatImageObjectStorageURLStrategy(strategy string) string {
	trimmed := strings.TrimSpace(strategy)
	if trimmed == "" {
		return DefaultOpenAIChatImageObjectStorageConfig().URLStrategy
	}
	return strings.ToLower(trimmed)
}

func normalizeOpenAIChatImageObjectStorageProxyID(proxyID *int64) *int64 {
	if proxyID == nil || *proxyID <= 0 {
		return nil
	}
	return proxyID
}

func (s *OpenAIChatImageObjectStorageService) resolveOpenAIChatImageObjectStorageConfigProxy(ctx context.Context, cfg *OpenAIChatImageObjectStorageConfig) (*OpenAIChatImageObjectStorageConfig, error) {
	if cfg == nil {
		return nil, nil //nolint:nilnil // nil config is a valid state for callers
	}

	resolved := *cfg
	resolved.ProxyURL = ""
	resolved.ProxyID = normalizeOpenAIChatImageObjectStorageProxyID(resolved.ProxyID)
	if resolved.ProxyID == nil || s.proxyRepo == nil {
		return &resolved, nil
	}

	proxy, err := s.proxyRepo.GetByID(ctx, *resolved.ProxyID)
	if err != nil {
		return nil, fmt.Errorf("resolve openai chat image object storage proxy: %w", err)
	}
	if proxy != nil {
		proxyAccount := &Account{ProxyID: resolved.ProxyID, Proxy: proxy}
		resolved.ProxyURL, err = ResolveAccountProxyURL(ctx, s.proxyResolver, proxyAccount, resolved.Endpoint)
		if err != nil {
			return nil, fmt.Errorf("resolve openai chat image object storage proxy pool member: %w", err)
		}
	}
	return &resolved, nil
}

func validateOpenAIChatImageObjectStorageURLStrategy(strategy string) error {
	switch normalizeOpenAIChatImageObjectStorageURLStrategy(strategy) {
	case "public_url", "presigned_url":
		return nil
	default:
		return fmt.Errorf("url_strategy must be one of public_url or presigned_url")
	}
}

func validateOpenAIChatImageObjectStoragePublicBaseURL(strategy string, raw string) error {
	if normalizeOpenAIChatImageObjectStorageURLStrategy(strategy) != "public_url" {
		return nil
	}
	_, err := normalizeOpenAIChatImageObjectStoragePublicBaseURL(raw)
	return err
}

func validateOpenAIChatImageObjectStorageConfigForSave(cfg OpenAIChatImageObjectStorageConfig, requireCompleteWhenEnabled bool) error {
	if err := validateOpenAIChatImageObjectStorageURLStrategy(cfg.URLStrategy); err != nil {
		return err
	}
	if err := validateOpenAIChatImageObjectStoragePublicBaseURL(cfg.URLStrategy, cfg.PublicBaseURL); err != nil {
		return err
	}
	if !requireCompleteWhenEnabled || !cfg.Enabled {
		return nil
	}
	missing := make([]string, 0, 3)
	if strings.TrimSpace(cfg.Bucket) == "" {
		missing = append(missing, "bucket")
	}
	if strings.TrimSpace(cfg.AccessKeyID) == "" {
		missing = append(missing, "access_key_id")
	}
	if strings.TrimSpace(cfg.SecretAccessKey) == "" {
		missing = append(missing, "secret_access_key")
	}
	if len(missing) > 0 {
		return fmt.Errorf("incomplete object storage config: %s are required when enabled", strings.Join(missing, ", "))
	}
	return nil
}

func normalizeOpenAIChatImageObjectStoragePublicBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("public_base_url is required when url_strategy=public_url")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || !isHTTPURL(trimmed) || strings.TrimSpace(parsed.Host) == "" {
		return "", fmt.Errorf("public_base_url must be a valid http(s) URL")
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || strings.Contains(trimmed, "#") {
		return "", fmt.Errorf("public_base_url must not include query or fragment")
	}
	return strings.TrimRight(trimmed, "/"), nil
}

func toOpenAIChatImageObjectStorageS3Config(cfg OpenAIChatImageObjectStorageConfig) *S3CompatibleConfig {
	return &S3CompatibleConfig{
		Endpoint:        cfg.Endpoint,
		Region:          cfg.Region,
		Bucket:          cfg.Bucket,
		AccessKeyID:     cfg.AccessKeyID,
		SecretAccessKey: cfg.SecretAccessKey,
		Prefix:          cfg.Prefix,
		ProxyID:         cfg.ProxyID,
		ProxyURL:        cfg.ProxyURL,
		ForcePathStyle:  cfg.ForcePathStyle,
	}
}

func buildOpenAIChatImageObjectStorageHealthcheckKey(prefix string) string {
	return buildOpenAIChatImageObjectStorageKey(prefix, "_healthcheck", uuid.NewString()+".txt")
}

func shouldIgnoreOpenAIChatImageObjectStorageDeleteError(err error) bool {
	if err == nil {
		return true
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "not found") || strings.Contains(message, "no such key") || strings.Contains(message, "404")
}
