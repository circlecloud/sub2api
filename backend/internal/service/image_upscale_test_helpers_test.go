package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/deepteams/webp"
	"github.com/stretchr/testify/require"
)

type upscaleGroups struct{ GroupRepository }

func (upscaleGroups) GetByID(_ context.Context, id int64) (*Group, error) {
	if id == 7 {
		return &Group{ID: id}, nil
	}
	return nil, errors.New("missing")
}

// Keep shared fixtures independent of the unit-only storage test helpers.
type upscaleSettingRepo struct {
	SettingRepository
	mu     sync.Mutex
	values map[string]string
}

func (r *upscaleSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.values[key], nil
}

func (r *upscaleSettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values[key] = value
	return nil
}

type upscaleEncryptor struct{}

func (upscaleEncryptor) Encrypt(plaintext string) (string, error) {
	return "enc:" + plaintext, nil
}

func (upscaleEncryptor) Decrypt(ciphertext string) (string, error) {
	rest, ok := strings.CutPrefix(ciphertext, "enc:")
	if !ok {
		return "", errors.New("not encrypted")
	}
	return rest, nil
}

func newUpscaleFixture(t *testing.T, url string) (*ImageUpscaleService, *upscaleSettingRepo) {
	t.Helper()
	repo := &upscaleSettingRepo{values: map[string]string{}}
	svc := NewImageUpscaleService(repo, upscaleGroups{}, upscaleEncryptor{}, &config.Config{Totp: config.TotpConfig{EncryptionKeyConfigured: true}})
	// Runtime fixtures represent already persisted settings; authentication is
	// covered separately by Update tests using local verification servers.
	raw, err := json.Marshal(ImageUpscaleSettings{ServiceURL: url, APIKey: "enc:test-only-key", TimeoutSeconds: 390, EnabledGroupIDs: []int64{7}})
	require.NoError(t, err)
	repo.values[settingKeyImageUpscale] = string(raw)
	return svc, repo
}

func upscaleWebP(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, webp.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, w, h)), &webp.EncoderOptions{Quality: 90, AlphaQuality: 100}))
	return buf.Bytes()
}
