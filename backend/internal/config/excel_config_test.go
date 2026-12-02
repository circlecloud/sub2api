package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExcelConfigDefaults(t *testing.T) {
	resetViperWithJWTSecret(t)
	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, DefaultExcelConfig(), cfg.Excel)
	require.Equal(t, int64(10*1024*1024), cfg.Excel.MaxImageBytes)
	require.Equal(t, 8, cfg.Excel.MaxImagesPerRequest)
	require.Equal(t, 120, cfg.Excel.UploadTimeoutSeconds)
	require.Equal(t, 256, cfg.Excel.UploadCacheSize)
	require.Equal(t, 3, cfg.Excel.PictureRetryLimit)
	require.True(t, cfg.Excel.AttachmentUploadEnabled)
}

func TestExcelConfigEnvironment(t *testing.T) {
	resetViperWithJWTSecret(t)
	t.Setenv("EXCEL_ATTACHMENT_UPLOAD_ENABLED", "false")
	t.Setenv("EXCEL_MAX_IMAGE_BYTES", "2048")
	t.Setenv("EXCEL_MAX_IMAGES_PER_REQUEST", "2")
	t.Setenv("EXCEL_UPLOAD_TIMEOUT_SECONDS", "15")
	t.Setenv("EXCEL_UPLOAD_CACHE_SIZE", "0")
	t.Setenv("EXCEL_PICTURE_RETRY_LIMIT", "0")
	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, ExcelConfig{MaxImageBytes: 2048, MaxImagesPerRequest: 2, UploadTimeoutSeconds: 15, ImageGenerationTimeoutSeconds: 600}, cfg.Excel)
}

func TestExcelConfigFileAndEnvironmentPrecedence(t *testing.T) {
	resetViperWithJWTSecret(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("excel:\n  attachment_upload_enabled: false\n  max_image_bytes: 1024\n  max_images_per_request: 3\n  upload_timeout_seconds: 30\n  upload_cache_size: 4\n  picture_retry_limit: 2\n"), 0600))
	t.Setenv("CONFIG_FILE", path)
	t.Setenv("EXCEL_MAX_IMAGES_PER_REQUEST", "5")
	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, ExcelConfig{MaxImageBytes: 1024, MaxImagesPerRequest: 5, UploadTimeoutSeconds: 30, UploadCacheSize: 4, PictureRetryLimit: 2, ImageGenerationTimeoutSeconds: 600}, cfg.Excel)
}

func TestExcelConfigAttachmentUploadSwitch(t *testing.T) {
	for _, tt := range []struct {
		name string
		file string
		env  string
		want bool
	}{
		{"default-enabled", "", "", true},
		{"environment-disabled", "", "false", false},
		{"file-disabled", "false", "", false},
		{"environment-disables-file", "true", "false", false},
		{"environment-enables-file", "false", "true", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resetViperWithJWTSecret(t)
			t.Setenv("EXCEL_ATTACHMENT_UPLOAD_ENABLED", tt.env)
			if tt.file != "" {
				path := filepath.Join(t.TempDir(), "config.yaml")
				require.NoError(t, os.WriteFile(path, []byte("excel:\n  attachment_upload_enabled: "+tt.file+"\n"), 0600))
				t.Setenv("CONFIG_FILE", path)
			}
			cfg, err := Load()
			require.NoError(t, err)
			require.Equal(t, tt.want, cfg.Excel.AttachmentUploadEnabled)
			require.Equal(t, DefaultExcelConfig().MaxImageBytes, cfg.Excel.MaxImageBytes, "upload policy does not disturb the byte budget")
		})
	}
}

func TestExcelConfigValidation(t *testing.T) {
	tests := []struct {
		name  string
		value string
		field string
	}{
		{"MAX_IMAGE_BYTES", "0", "max_image_bytes"},
		{"MAX_IMAGE_BYTES", "33554433", "max_image_bytes"},
		{"MAX_IMAGES_PER_REQUEST", "0", "max_images_per_request"},
		{"MAX_IMAGES_PER_REQUEST", "33", "max_images_per_request"},
		{"UPLOAD_TIMEOUT_SECONDS", "0", "upload_timeout_seconds"},
		{"UPLOAD_TIMEOUT_SECONDS", "601", "upload_timeout_seconds"},
		{"UPLOAD_CACHE_SIZE", "-1", "upload_cache_size"},
		{"UPLOAD_CACHE_SIZE", "65537", "upload_cache_size"},
		{"PICTURE_RETRY_LIMIT", "-1", "picture_retry_limit"},
		{"PICTURE_RETRY_LIMIT", "9", "picture_retry_limit"},
	}
	for _, tt := range tests {
		t.Run(tt.name+"_"+tt.value, func(t *testing.T) {
			resetViperWithJWTSecret(t)
			t.Setenv("EXCEL_"+tt.name, tt.value)
			_, err := Load()
			require.ErrorContains(t, err, "excel."+tt.field)
		})
	}
}
