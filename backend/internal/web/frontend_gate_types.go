package web

import "context"

// FrontendAccessVerificationSettings contains the settings needed by the frontend access gate.
type FrontendAccessVerificationSettings struct {
	Enabled                    bool
	TurnstileEnabled           bool
	TurnstileSiteKey           string
	TurnstileSecretKey         string
	TencentCaptchaEnabled      bool
	TencentCaptchaAppID        string
	AliyunCaptchaEnabled       bool
	AliyunCaptchaSceneID       string
	AliyunCaptchaPrefix        string
	AliyunCaptchaRegion        string
	GeetestEnabled             bool
	GeetestCaptchaID           string
	GeetestCaptchaKey          string
}

// FrontendAccessVerificationSettingsProvider fetches frontend access gate settings.
type FrontendAccessVerificationSettingsProvider interface {
	IsFrontendAccessVerificationEnabled(ctx context.Context) bool
	IsTurnstileEnabled(ctx context.Context) bool
	GetTurnstileSiteKey(ctx context.Context) string
	GetTurnstileSecretKey(ctx context.Context) string
	IsGeetestEnabled(ctx context.Context) bool
	GetGeetestCaptchaID(ctx context.Context) string
	GetGeetestCaptchaKey(ctx context.Context) string
}

// FrontendTencentCaptchaSettingsProvider exposes Tencent's public browser configuration.
type FrontendTencentCaptchaSettingsProvider interface {
	IsTencentCaptchaEnabled(ctx context.Context) bool
	GetTencentCaptchaAppID(ctx context.Context) string
}

// FrontendAliyunCaptchaSettingsProvider exposes Aliyun's public browser configuration.
type FrontendAliyunCaptchaSettingsProvider interface {
	IsAliyunCaptchaEnabled(ctx context.Context) bool
	GetAliyunCaptchaSceneID(ctx context.Context) string
	GetAliyunCaptchaPrefix(ctx context.Context) string
	GetAliyunCaptchaRegion(ctx context.Context) string
}

// CaptchaVerifier verifies single-token captcha proofs using the existing auth service path.
type CaptchaVerifier interface {
	VerifyCaptcha(ctx context.Context, token string, remoteIP string) error
}

// CaptchaProofVerifier verifies provider-specific proofs while keeping the legacy token verifier compatible.
type CaptchaProofVerifier interface {
	VerifyCaptchaProof(ctx context.Context, token, tencentTicket, tencentRandstr, remoteIP string) error
}
