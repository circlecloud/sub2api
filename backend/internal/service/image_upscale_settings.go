package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const settingKeyImageUpscale = "image_upscale_config"

// ImageUpscaleSettings is the administrator-owned dispatcher configuration.
// APIKey is accepted only on writes; persisted credentials are encrypted.
type ImageUpscaleSettings struct {
	ServiceURL       string  `json:"service_url"`
	APIKey           string  `json:"api_key,omitempty"`
	APIKeyConfigured bool    `json:"api_key_configured"`
	EnabledGroupIDs  []int64 `json:"enabled_group_ids"`
	TimeoutSeconds   int     `json:"timeout_seconds"`
}

type ImageUpscaleService struct {
	repo      SettingRepository
	groups    GroupRepository
	encryptor SecretEncryptor
	fixedKey  bool
	mu        sync.Mutex
}

func NewImageUpscaleService(repo SettingRepository, groups GroupRepository, encryptor SecretEncryptor, cfg *config.Config) *ImageUpscaleService {
	return &ImageUpscaleService{repo: repo, groups: groups, encryptor: encryptor, fixedKey: cfg != nil && cfg.Totp.EncryptionKeyConfigured}
}

func (s *ImageUpscaleService) load(ctx context.Context) (*ImageUpscaleSettings, error) {
	out := &ImageUpscaleSettings{EnabledGroupIDs: []int64{}, TimeoutSeconds: 390}
	if s == nil || s.repo == nil {
		return out, nil
	}
	raw, err := s.repo.GetValue(ctx, settingKeyImageUpscale)
	if errors.Is(err, ErrSettingNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, errors.New("read image upscale settings failed")
	}
	if raw != "" {
		if json.Unmarshal([]byte(raw), out) != nil {
			return nil, errors.New("image upscale settings are corrupt")
		}
	}
	// Preserve existing configurations from the original 1-second minimum.
	// This is a read-time normalization only; new writes remain strictly validated.
	if out.TimeoutSeconds >= 1 && out.TimeoutSeconds < 10 {
		out.TimeoutSeconds = 10
	}
	if out.EnabledGroupIDs == nil {
		out.EnabledGroupIDs = []int64{}
	}
	return out, nil
}

func (s *ImageUpscaleService) Get(ctx context.Context) (*ImageUpscaleSettings, error) {
	out, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	out.APIKeyConfigured = out.APIKey != ""
	out.APIKey = ""
	return out, nil
}

func validateImageUpscaleSettings(in *ImageUpscaleSettings) error {
	in.ServiceURL = strings.TrimRight(strings.TrimSpace(in.ServiceURL), "/")
	if in.ServiceURL != "" {
		u, err := url.Parse(in.ServiceURL)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(in.ServiceURL, "?#") || strings.ContainsAny(in.ServiceURL, "\r\n\t ") {
			return infraerrors.BadRequest("IMAGE_UPSCALE_INVALID_URL", "service_url must be an HTTP(S) URL without credentials, query or fragment")
		}
		if port := u.Port(); port != "" {
			p, err := strconv.Atoi(port)
			if err != nil || p < 1 || p > 65535 {
				return infraerrors.BadRequest("IMAGE_UPSCALE_INVALID_URL", "service_url port must be between 1 and 65535")
			}
		}
	}
	if in.TimeoutSeconds < 10 || in.TimeoutSeconds > 1200 {
		return infraerrors.BadRequest("IMAGE_UPSCALE_INVALID_TIMEOUT", "timeout_seconds must be between 10 and 1200")
	}
	if strings.IndexFunc(in.APIKey, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return infraerrors.BadRequest("IMAGE_UPSCALE_INVALID_KEY", "API key contains invalid characters")
	}
	return nil
}

func (s *ImageUpscaleService) Update(ctx context.Context, in ImageUpscaleSettings) (*ImageUpscaleSettings, error) {
	if err := validateImageUpscaleSettings(&in); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]int64, 0, len(in.EnabledGroupIDs))
	seen := map[int64]bool{}
	for _, id := range in.EnabledGroupIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		if id <= 0 || s.groups == nil {
			return nil, infraerrors.BadRequest("IMAGE_UPSCALE_INVALID_GROUP", "enabled group does not exist")
		}
		group, err := s.groups.GetByID(ctx, id)
		if err != nil || group == nil {
			return nil, infraerrors.BadRequest("IMAGE_UPSCALE_INVALID_GROUP", "enabled group does not exist")
		}
		ids = append(ids, id)
	}
	in.EnabledGroupIDs = ids
	candidateKey := in.APIKey
	if in.APIKey == "" {
		old, err := s.load(ctx)
		if err != nil {
			return nil, err
		}
		in.APIKey = old.APIKey
		if in.APIKey != "" {
			if s.encryptor == nil {
				return nil, infraerrors.BadRequest("IMAGE_UPSCALE_AUTH_REQUIRED", "saved API key cannot be read; enter a new API key")
			}
			candidateKey, err = s.encryptor.Decrypt(in.APIKey)
			if err != nil {
				return nil, infraerrors.BadRequest("IMAGE_UPSCALE_AUTH_REQUIRED", "saved API key cannot be read; enter a new API key")
			}
		}
	} else {
		if !s.fixedKey || s.encryptor == nil {
			return nil, infraerrors.BadRequest("SECRET_ENCRYPTION_KEY_NOT_CONFIGURED", "configure a fixed secret encryption key before saving the dispatcher API key")
		}
		encrypted, err := s.encryptor.Encrypt(in.APIKey)
		if err != nil {
			return nil, errors.New("encrypt image upscale API key failed")
		}
		in.APIKey = encrypted
	}
	// An entirely unconfigured, disabled initial state may be saved. Every
	// configured candidate is authenticated before the single repository write.
	if in.ServiceURL != "" || candidateKey != "" || len(ids) != 0 {
		if candidateKey == "" || strings.IndexFunc(candidateKey, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
			return nil, infraerrors.BadRequest("IMAGE_UPSCALE_AUTH_REQUIRED", "an API key is required to verify image upscale authentication")
		}
		if in.ServiceURL == "" {
			return nil, infraerrors.BadRequest("IMAGE_UPSCALE_INVALID_URL", "service_url is required to verify image upscale authentication")
		}
		if err := verifyImageUpscaleAuthentication(ctx, in.ServiceURL, candidateKey); err != nil {
			return nil, err
		}
	}
	in.APIKeyConfigured = false
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	if err = s.repo.Set(ctx, settingKeyImageUpscale, string(raw)); err != nil {
		return nil, errors.New("save image upscale settings failed")
	}
	in.APIKeyConfigured = in.APIKey != ""
	in.APIKey = ""
	return &in, nil
}

func (s *ImageUpscaleService) credentials(ctx context.Context) (*ImageUpscaleSettings, error) {
	cfg, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	if err = validateImageUpscaleSettings(cfg); err != nil {
		return nil, err
	}
	if cfg.ServiceURL == "" || cfg.APIKey == "" || s.encryptor == nil {
		return nil, &ImageUpscaleError{Code: "not_configured"}
	}
	cfg.APIKey, err = s.encryptor.Decrypt(cfg.APIKey)
	if err != nil {
		return nil, &ImageUpscaleError{Code: "credentials"}
	}
	if cfg.APIKey == "" || strings.IndexFunc(cfg.APIKey, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return nil, &ImageUpscaleError{Code: "credentials"}
	}
	return cfg, nil
}
