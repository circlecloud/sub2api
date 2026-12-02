package service

import "context"

// IsFrontendAccessVerificationEnabled 检查是否启用前端访问验证门禁。
func (s *SettingService) IsFrontendAccessVerificationEnabled(ctx context.Context) bool {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyFrontendAccessVerificationEnabled)
	if err != nil {
		return false
	}
	return value == "true"
}

// GetTurnstileSiteKey 获取 Turnstile Site Key。
func (s *SettingService) GetTurnstileSiteKey(ctx context.Context) string {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyTurnstileSiteKey)
	if err != nil {
		return ""
	}
	return value
}

// GetTencentCaptchaAppID 获取腾讯天御前端 CaptchaAppId。
func (s *SettingService) GetTencentCaptchaAppID(ctx context.Context) string {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyTencentCaptchaAppID)
	if err != nil {
		return ""
	}
	return value
}

// IsAliyunCaptchaEnabled 检查是否启用阿里云验证码。
func (s *SettingService) IsAliyunCaptchaEnabled(ctx context.Context) bool {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyAliyunCaptchaEnabled)
	return err == nil && value == "true"
}

// GetAliyunCaptchaSceneID 获取阿里云验证码前端场景 ID。
func (s *SettingService) GetAliyunCaptchaSceneID(ctx context.Context) string {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyAliyunCaptchaSceneID)
	if err != nil {
		return ""
	}
	return value
}

// GetAliyunCaptchaPrefix 获取阿里云验证码前端身份标。
func (s *SettingService) GetAliyunCaptchaPrefix(ctx context.Context) string {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyAliyunCaptchaPrefix)
	if err != nil {
		return ""
	}
	return value
}

// GetAliyunCaptchaRegion 获取阿里云验证码前端地域。
func (s *SettingService) GetAliyunCaptchaRegion(ctx context.Context) string {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyAliyunCaptchaRegion)
	if err != nil {
		return AliyunCaptchaRegionCN
	}
	return normalizeAliyunCaptchaRegion(value)
}
