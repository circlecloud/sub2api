//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAccountTestGeminiImageCapabilitiesResolvedModels(t *testing.T) {
	for _, tc := range []struct {
		name, platform, accountType, requested, mapped, variant, wantModel string
		wantRatios, wantSizes                                              int
	}{
		{"gemini_api", PlatformGemini, AccountTypeAPIKey, "image-alias", "gemini-3.1-flash-image", "", "gemini-3.1-flash-image", 14, 4},
		{"gemini_service_account", PlatformGemini, AccountTypeServiceAccount, "image-alias", "gemini-2.5-flash-image", "", "gemini-2.5-flash-image", 10, 0},
		{"gemini_oauth", PlatformGemini, AccountTypeOAuth, "gemini-3-pro-image", "gemini-2.5-flash-image", "", "gemini-3-pro-image", 10, 3},
		{"antigravity_inherited_api", PlatformAntigravity, AccountTypeAPIKey, "gemini-3-pro-image", "", "", "gemini-3.1-flash-image", 14, 4},
		{"antigravity_inherited_oauth", PlatformAntigravity, AccountTypeOAuth, "gemini-3-pro-image", "", "", "gemini-3.1-flash-image", 14, 4},
		{"antigravity_inherited_upstream", PlatformAntigravity, AccountTypeUpstream, "gemini-3-pro-image", "", "", "gemini-3.1-flash-image", 14, 4},
		{"antigravity_api_uses_direct", PlatformAntigravity, AccountTypeAPIKey, "gemini-3-pro-image", "gemini-3-pro-image", "gemini-2.5-flash-image", "gemini-3-pro-image", 10, 3},
		{"antigravity_oauth_uses_variant", PlatformAntigravity, AccountTypeOAuth, "gemini-3-pro-image", "gemini-3-pro-image", "gemini-2.5-flash-image", "gemini-2.5-flash-image", 10, 0},
		{"antigravity_upstream_uses_variant", PlatformAntigravity, AccountTypeUpstream, "gemini-2.5-flash-image", "gemini-2.5-flash-image", "gemini-3-pro-image", "gemini-3-pro-image", 10, 3},
		{"antigravity_unknown", PlatformAntigravity, AccountTypeOAuth, "image-alias", "gemini-3.1-flash-lite-image", "", "gemini-3.1-flash-lite-image", 0, 0},
		{"antigravity_claude_route", PlatformAntigravity, AccountTypeOAuth, "image-alias", "claude-sonnet-4-6", "", "", 0, 0},
		{"antigravity_api_prefix_route", PlatformAntigravity, AccountTypeAPIKey, "image-alias", "models/gemini-3-pro-image", "", "", 0, 0},
		{"antigravity_oauth_prefix_route", PlatformAntigravity, AccountTypeOAuth, "image-alias", "models/gemini-3-pro-image", "", "", 0, 0},
		{"wrong_platform", PlatformOpenAI, AccountTypeAPIKey, "image-alias", "gemini-3-pro-image", "", "", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{ID: 1, Platform: tc.platform, Type: tc.accountType, Credentials: map[string]any{}}
			if tc.mapped != "" {
				mapping := map[string]any{tc.requested: tc.mapped}
				if tc.variant != "" {
					mapping[tc.requested+"-high"] = tc.variant
				}
				account.Credentials["model_mapping"] = mapping
			}
			settings := NewSettingService(&antigravitySettingRepoStub{values: map[string]string{SettingKeyAntigravityModelIDs: `["gemini-3-pro-image"]`}}, nil)
			result, err := AccountTestGeminiImageCapabilities(context.Background(), settings, account, []string{tc.requested})
			require.NoError(t, err)
			if tc.wantModel == "" {
				require.Empty(t, result)
				return
			}
			capabilities := result[tc.requested]
			require.NotNil(t, capabilities)
			require.Equal(t, tc.wantModel, capabilities.ModelID)
			require.Len(t, capabilities.AspectRatios, tc.wantRatios)
			require.Len(t, capabilities.ImageSizes, tc.wantSizes)
			require.NotNil(t, capabilities.AspectRatios)
			require.NotNil(t, capabilities.ImageSizes)
			for _, ratio := range capabilities.AspectRatios {
				_, err := accountTestGeminiImageConfig(capabilities.ModelID, AccountTestOptions{GeminiAspectRatio: ratio})
				require.NoError(t, err)
			}
			for _, size := range capabilities.ImageSizes {
				_, err := accountTestGeminiImageConfig(capabilities.ModelID, AccountTestOptions{GeminiImageSize: size})
				require.NoError(t, err)
			}
		})
	}
}

func TestAccountTestGeminiImageConfigCapabilities(t *testing.T) {
	families := []struct {
		name, model                    string
		resolution, extended, verified bool
	}{
		{"flash25", "gemini-2.5-flash-image-preview", false, false, true},
		{"pro3", "MODELS/GEMINI-3-PRO-IMAGE-PREVIEW-VIP", true, false, true},
		{"flash31", "models/gemini-3.1-flash-image-preview", true, true, true},
		{"flashLite", "gemini-3.1-flash-lite-image-preview", false, false, false},
	}
	for _, family := range families {
		t.Run(family.name, func(t *testing.T) {
			config, err := accountTestGeminiImageConfig(family.model, AccountTestOptions{})
			require.NoError(t, err)
			require.Equal(t, map[string]any{"aspectRatio": "1:1"}, config)
			for i, ratio := range []string{"1:1", "2:3", "3:2", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9", "21:9", "1:4", "4:1", "1:8", "8:1"} {
				t.Run("ratio_"+ratio, func(t *testing.T) {
					config, err := accountTestGeminiImageConfig(family.model, AccountTestOptions{GeminiAspectRatio: ratio})
					allowed := ratio == "1:1" || family.verified && (i < 10 || family.extended)
					if !allowed {
						require.Error(t, err)
						return
					}
					require.NoError(t, err)
					require.Equal(t, map[string]any{"aspectRatio": ratio}, config)
				})
			}
			for _, size := range []string{"", "512", "1K", "2K", "4K"} {
				t.Run("size_"+size, func(t *testing.T) {
					config, err := accountTestGeminiImageConfig(family.model, AccountTestOptions{GeminiImageSize: size})
					allowed := size == "" || family.resolution && (size != "512" || family.extended)
					if !allowed {
						require.Error(t, err)
						return
					}
					require.NoError(t, err)
					require.Equal(t, "1:1", config["aspectRatio"])
					if size == "" {
						require.NotContains(t, config, "imageSize")
					} else {
						require.Equal(t, size, config["imageSize"])
					}
				})
			}
		})
	}
	for _, model := range []string{"gemini-3.1-flash", "claude-sonnet-4-6", "image-alias"} {
		t.Run(model, func(t *testing.T) {
			config, err := accountTestGeminiImageConfig(model, AccountTestOptions{})
			require.NoError(t, err)
			require.Nil(t, config)
			_, err = accountTestGeminiImageConfig(model, AccountTestOptions{GeminiAspectRatio: "1:1"})
			require.ErrorContains(t, err, "require a Gemini image model")
		})
	}
}

// TestIsImageGenerationModel_GeminiProImage 测试 gemini-3-pro-image 识别
func TestIsImageGenerationModel_GeminiProImage(t *testing.T) {
	require.True(t, isImageGenerationModel("gemini-3-pro-image"))
	require.True(t, isImageGenerationModel("gemini-3-pro-image-preview"))
	require.True(t, isImageGenerationModel("models/gemini-3-pro-image"))
}

// TestIsImageGenerationModel_GeminiFlashImage 测试 gemini-2.5-flash-image 识别
func TestIsImageGenerationModel_GeminiFlashImage(t *testing.T) {
	require.True(t, isImageGenerationModel("gemini-2.5-flash-image"))
	require.True(t, isImageGenerationModel("gemini-2.5-flash-image-preview"))
}

// TestIsImageGenerationModel_GeminiFlashLiteImage 测试 gemini-3.1-flash-lite-image 识别
func TestIsImageGenerationModel_GeminiFlashLiteImage(t *testing.T) {
	require.True(t, isImageGenerationModel("gemini-3.1-flash-lite-image"))
	require.True(t, isImageGenerationModel("models/gemini-3.1-flash-lite-image"))
	require.False(t, isImageGenerationModel("gemini-3.1-flash-lite"))
}

// TestIsImageGenerationModel_RegularModel 测试普通模型不被识别为图片模型
func TestIsImageGenerationModel_RegularModel(t *testing.T) {
	require.False(t, isImageGenerationModel("claude-3-opus"))
	require.False(t, isImageGenerationModel("claude-sonnet-4-20250514"))
	require.False(t, isImageGenerationModel("gpt-4o"))
	require.False(t, isImageGenerationModel("gemini-2.5-pro")) // 非图片模型
	require.False(t, isImageGenerationModel("gemini-2.5-flash"))
	// 验证不会误匹配包含关键词的自定义模型名
	require.False(t, isImageGenerationModel("my-gemini-3-pro-image-test"))
	require.False(t, isImageGenerationModel("custom-gemini-2.5-flash-image-wrapper"))
}

// TestIsImageGenerationModel_CaseInsensitive 测试大小写不敏感
func TestIsImageGenerationModel_CaseInsensitive(t *testing.T) {
	require.True(t, isImageGenerationModel("GEMINI-3-PRO-IMAGE"))
	require.True(t, isImageGenerationModel("Gemini-3-Pro-Image"))
	require.True(t, isImageGenerationModel("GEMINI-2.5-FLASH-IMAGE"))
}

// TestExtractImageSize_ValidSizes 测试有效尺寸解析
func TestExtractImageSize_ValidSizes(t *testing.T) {
	svc := &AntigravityGatewayService{}

	// 1K
	body := []byte(`{"generationConfig":{"imageConfig":{"imageSize":"1K"}}}`)
	require.Equal(t, "1K", NormalizeImageBillingTierOrDefault(svc.extractImageInputSize(body)))

	// 2K
	body = []byte(`{"generationConfig":{"imageConfig":{"imageSize":"2K"}}}`)
	require.Equal(t, "2K", NormalizeImageBillingTierOrDefault(svc.extractImageInputSize(body)))

	// 4K
	body = []byte(`{"generationConfig":{"imageConfig":{"imageSize":"4K"}}}`)
	require.Equal(t, "4K", NormalizeImageBillingTierOrDefault(svc.extractImageInputSize(body)))
}

// TestExtractImageSize_CaseInsensitive 测试大小写不敏感
func TestExtractImageSize_CaseInsensitive(t *testing.T) {
	svc := &AntigravityGatewayService{}

	body := []byte(`{"generationConfig":{"imageConfig":{"imageSize":"1k"}}}`)
	require.Equal(t, "1K", NormalizeImageBillingTierOrDefault(svc.extractImageInputSize(body)))

	body = []byte(`{"generationConfig":{"imageConfig":{"imageSize":"4k"}}}`)
	require.Equal(t, "4K", NormalizeImageBillingTierOrDefault(svc.extractImageInputSize(body)))
}

// TestExtractImageSize_Default 测试无 imageConfig 返回默认 2K
func TestExtractImageSize_Default(t *testing.T) {
	svc := &AntigravityGatewayService{}

	// 无 generationConfig
	body := []byte(`{"contents":[]}`)
	require.Equal(t, "2K", NormalizeImageBillingTierOrDefault(svc.extractImageInputSize(body)))

	// 有 generationConfig 但无 imageConfig
	body = []byte(`{"generationConfig":{"temperature":0.7}}`)
	require.Equal(t, "2K", NormalizeImageBillingTierOrDefault(svc.extractImageInputSize(body)))

	// 有 imageConfig 但无 imageSize
	body = []byte(`{"generationConfig":{"imageConfig":{}}}`)
	require.Equal(t, "2K", NormalizeImageBillingTierOrDefault(svc.extractImageInputSize(body)))
}

// TestExtractImageSize_InvalidJSON 测试非法 JSON 返回默认 2K
func TestExtractImageSize_InvalidJSON(t *testing.T) {
	svc := &AntigravityGatewayService{}

	body := []byte(`not valid json`)
	require.Equal(t, "2K", NormalizeImageBillingTierOrDefault(svc.extractImageInputSize(body)))

	body = []byte(`{"broken":`)
	require.Equal(t, "2K", NormalizeImageBillingTierOrDefault(svc.extractImageInputSize(body)))
}

// TestExtractImageSize_EmptySize 测试空 imageSize 返回默认 2K
func TestExtractImageSize_EmptySize(t *testing.T) {
	svc := &AntigravityGatewayService{}

	body := []byte(`{"generationConfig":{"imageConfig":{"imageSize":""}}}`)
	require.Equal(t, "2K", NormalizeImageBillingTierOrDefault(svc.extractImageInputSize(body)))

	// 空格
	body = []byte(`{"generationConfig":{"imageConfig":{"imageSize":"   "}}}`)
	require.Equal(t, "2K", NormalizeImageBillingTierOrDefault(svc.extractImageInputSize(body)))
}

// TestExtractImageSize_InvalidSize 测试无效尺寸返回默认 2K
func TestExtractImageSize_InvalidSize(t *testing.T) {
	svc := &AntigravityGatewayService{}

	body := []byte(`{"generationConfig":{"imageConfig":{"imageSize":"3K"}}}`)
	require.Equal(t, "2K", NormalizeImageBillingTierOrDefault(svc.extractImageInputSize(body)))

	body = []byte(`{"generationConfig":{"imageConfig":{"imageSize":"8K"}}}`)
	require.Equal(t, "2K", NormalizeImageBillingTierOrDefault(svc.extractImageInputSize(body)))

	body = []byte(`{"generationConfig":{"imageConfig":{"imageSize":"invalid"}}}`)
	require.Equal(t, "2K", NormalizeImageBillingTierOrDefault(svc.extractImageInputSize(body)))
}
