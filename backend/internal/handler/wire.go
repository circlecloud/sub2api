package handler

import (
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/google/wire"
)

// ProvideAdminHandlers creates the AdminHandlers struct
func ProvideAdminHandlers(
	dashboardHandler *admin.DashboardHandler,
	userHandler *admin.UserHandler,
	groupHandler *admin.GroupHandler,
	virtualGroupHandler *admin.VirtualGroupHandler,
	accountHandler *admin.AccountHandler,
	announcementHandler *admin.AnnouncementHandler,
	dataManagementHandler *admin.DataManagementHandler,
	backupHandler *admin.BackupHandler,
	oauthHandler *admin.OAuthHandler,
	openaiOAuthHandler *admin.OpenAIOAuthHandler,
	openaiLoginHandler *admin.OpenAILoginHandler,
	geminiOAuthHandler *admin.GeminiOAuthHandler,
	antigravityOAuthHandler *admin.AntigravityOAuthHandler,
	grokOAuthHandler *admin.GrokOAuthHandler,
	cnProviderHandler *admin.CNProviderHandler,
	kiroOAuthHandler *admin.KiroOAuthHandler,
	proxyHandler *admin.ProxyHandler,
	redeemHandler *admin.RedeemHandler,
	promoHandler *admin.PromoHandler,
	settingHandler *admin.SettingHandler,
	opsHandler *admin.OpsHandler,
	systemHandler *admin.SystemHandler,
	subscriptionHandler *admin.SubscriptionHandler,
	usageHandler *admin.UsageHandler,
	userAttributeHandler *admin.UserAttributeHandler,
	errorPassthroughHandler *admin.ErrorPassthroughHandler,
	tlsFingerprintProfileHandler *admin.TLSFingerprintProfileHandler,
	pluginHandler *admin.PluginHandler,
	apiKeyHandler *admin.AdminAPIKeyHandler,
	scheduledTestHandler *admin.ScheduledTestHandler,
	channelHandler *admin.ChannelHandler,
	channelMonitorHandler *admin.ChannelMonitorHandler,
	channelMonitorTemplateHandler *admin.ChannelMonitorRequestTemplateHandler,
	contentModerationHandler *admin.ContentModerationHandler,
	promptAuditHandler *securityaudit.PromptAdminHandler,
	paymentHandler *admin.PaymentHandler,
	affiliateHandler *admin.AffiliateHandler,
	complianceHandler *admin.ComplianceHandler,
	auditLogHandler *admin.AuditLogHandler,
	mailCodeHandler *admin.MailCodeHandler,
	upstreamBillingProbe *service.UpstreamBillingProbeService,
	ollamaCloudUsage *service.OllamaCloudUsageService,
	opencodeGoUsage *service.OpenCodeGoUsageService,
	claudeResetCredits *service.ClaudeResetCreditService,
	settingService *service.SettingService,
	intelligenceStore *service.IntelligenceStore,
	intelligenceService *service.OpenAIIntelligenceService,
	ideOAuthService *service.AntigravityIDEOAuthService,
	ideTokenProvider *service.AntigravityIDETokenProvider,
) *AdminHandlers {
	accountHandler.SetUpstreamBillingProbeService(upstreamBillingProbe)
	accountHandler.SetOllamaCloudUsageService(ollamaCloudUsage)
	accountHandler.SetOpenCodeGoUsageService(opencodeGoUsage)
	accountHandler.SetClaudeResetCreditService(claudeResetCredits)
	accountHandler.SetIntelligenceStore(intelligenceStore)
	accountHandler.SetIntelligenceService(intelligenceService)
	accountHandler.SetAntigravityIDETokenProvider(ideTokenProvider)
	antigravityOAuthHandler.SetIDEOAuthService(ideOAuthService)
	return &AdminHandlers{
		Dashboard:              dashboardHandler,
		User:                   userHandler,
		Group:                  groupHandler,
		VirtualGroup:           virtualGroupHandler,
		Account:                accountHandler,
		Announcement:           announcementHandler,
		DataManagement:         dataManagementHandler,
		Backup:                 backupHandler,
		OAuth:                  oauthHandler,
		OpenAIOAuth:            openaiOAuthHandler,
		OpenAILogin:            openaiLoginHandler,
		GeminiOAuth:            geminiOAuthHandler,
		AntigravityOAuth:       antigravityOAuthHandler,
		GrokOAuth:              grokOAuthHandler,
		CNProvider:             cnProviderHandler,
		KiroOAuth:              kiroOAuthHandler,
		Proxy:                  proxyHandler,
		Redeem:                 redeemHandler,
		Promo:                  promoHandler,
		Setting:                settingHandler,
		Ops:                    opsHandler,
		System:                 systemHandler,
		Subscription:           subscriptionHandler,
		Usage:                  usageHandler,
		UserAttribute:          userAttributeHandler,
		ErrorPassthrough:       errorPassthroughHandler,
		TLSFingerprintProfile:  tlsFingerprintProfileHandler,
		Plugin:                 pluginHandler,
		APIKey:                 apiKeyHandler,
		ScheduledTest:          scheduledTestHandler,
		Channel:                channelHandler,
		ChannelMonitor:         channelMonitorHandler,
		ChannelMonitorTemplate: channelMonitorTemplateHandler,
		ContentModeration:      contentModerationHandler,
		PromptAudit:            promptAuditHandler,
		Payment:                paymentHandler,
		Affiliate:              affiliateHandler,
		Compliance:             complianceHandler,
		AuditLog:               auditLogHandler,
		MailCode:               mailCodeHandler,
		LMDetectorBank:         admin.NewLMDetectorBankHandler(settingService),
	}
}

func ProvideGatewayHandler(
	gatewayService *service.GatewayService,
	openAIGatewayService *service.OpenAIGatewayService,
	geminiCompatService *service.GeminiMessagesCompatService,
	antigravityGatewayService *service.AntigravityGatewayService,
	kiroGatewayService *service.KiroGatewayService,
	userService *service.UserService,
	concurrencyService *service.ConcurrencyService,
	billingCacheService *service.BillingCacheService,
	usageService *service.UsageService,
	apiKeyService *service.APIKeyService,
	usageRecordWorkerPool *service.UsageRecordWorkerPool,
	errorPassthroughService *service.ErrorPassthroughService,
	contentModerationService *service.ContentModerationService,
	userMsgQueueService *service.UserMessageQueueService,
	cfg *config.Config,
	settingService *service.SettingService,
	coordinator *securityaudit.Coordinator,
	geminiCachedContentService *service.GeminiCachedContentService,
	antigravityIDEGatewayService *service.AntigravityIDEGatewayService,
) *GatewayHandler {
	h := NewGatewayHandler(gatewayService, openAIGatewayService, geminiCompatService, antigravityGatewayService,
		kiroGatewayService, userService, concurrencyService, billingCacheService, usageService, apiKeyService,
		usageRecordWorkerPool, errorPassthroughService, contentModerationService, userMsgQueueService, cfg, settingService)
	h.securityAuditCoordinator = coordinator
	h.geminiCachedContentService = geminiCachedContentService
	h.antigravityIDEGatewayService = antigravityIDEGatewayService
	return h
}

// ProvideSystemHandler creates admin.SystemHandler with UpdateService.
func ProvideSystemHandler(updateService *service.UpdateService, lockService *service.SystemOperationLockService) *admin.SystemHandler {
	return admin.NewSystemHandler(updateService, lockService)
}

// ProvideAdminMailCodeHandler creates admin.MailCodeHandler with the concrete mail code service.
func ProvideAdminMailCodeHandler(mailCodeService *service.MailCodeService) *admin.MailCodeHandler {
	return admin.NewMailCodeHandler(mailCodeService)
}

// ProvideSettingHandler creates SettingHandler with version from BuildInfo.
func ProvideSettingHandler(settingService *service.SettingService, buildInfo BuildInfo, notificationEmailService *service.NotificationEmailService) *SettingHandler {
	h := NewSettingHandler(settingService, buildInfo.Version)
	h.SetNotificationEmailService(notificationEmailService)
	return h
}

// ProvideOpenAIGatewayHandler wires Kiro native forwarding, balance usage details,
// Grok quota eligibility, Ops diagnostics, and the security-audit coordinator.
func ProvideOpenAIGatewayHandler(
	gatewayService *service.OpenAIGatewayService,
	pluginManager *service.PluginManager,
	kiroGatewayService *service.KiroGatewayService,
	concurrencyService *service.ConcurrencyService,
	billingCacheService *service.BillingCacheService,
	usageService *service.UsageService,
	apiKeyService *service.APIKeyService,
	usageRecordWorkerPool *service.UsageRecordWorkerPool,
	errorPassthroughService *service.ErrorPassthroughService,
	contentModerationService *service.ContentModerationService,
	opsService *service.OpsService,
	grokQuotaService *service.GrokQuotaService,
	cfg *config.Config,
	coordinator *securityaudit.Coordinator,
	compositeResolver *service.CompositeRouteResolver,
) *OpenAIGatewayHandler {
	gatewayService.SetPluginManager(pluginManager)
	h := NewOpenAIGatewayHandler(
		gatewayService,
		kiroGatewayService,
		concurrencyService,
		billingCacheService,
		usageService,
		apiKeyService,
		usageRecordWorkerPool,
		errorPassthroughService,
		contentModerationService,
		opsService,
		grokQuotaService,
		cfg,
		coordinator,
	)
	h.securityAuditCoordinator = coordinator
	h.compositeResolver = compositeResolver
	return h
}

func ProvideBatchImageHandler(
	batchService *service.BatchImagePublicService,
	download *service.BatchImageDownloadService,
	cleanup *service.BatchImageCleanupService,
	openAI *OpenAIGatewayHandler,
) *BatchImageHandler {
	h := NewBatchImageHandler(batchService, download, cleanup)
	h.openAI = openAI
	return h
}

// ProvideAdminUserHandler creates UserHandler with user-attribute and API key creation support.
func ProvideAdminUserHandler(
	adminService service.AdminService,
	concurrencyService *service.ConcurrencyService,
	userPlatformQuotaRepo service.UserPlatformQuotaRepository,
	billingCache service.BillingCache,
	totpService *service.TotpService,
	userService *service.UserService,
	settingService *service.SettingService,
	userAttributeService *service.UserAttributeService,
	apiKeyService *service.APIKeyService,
) *admin.UserHandler {
	h := admin.NewUserHandler(adminService, concurrencyService, userPlatformQuotaRepo, billingCache, totpService, userService, settingService)
	h.SetPlatformDeps(userAttributeService, apiKeyService)
	return h
}

// ProvideAdminProxyHandler creates ProxyHandler with pool observability support.
func ProvideAdminProxyHandler(adminService service.AdminService, obs *service.ProxyPoolObservabilityService) *admin.ProxyHandler {
	return admin.NewProxyHandler(adminService, obs)
}

// ProvideAdminGroupHandler creates GroupHandler with the concrete capacity service.
func ProvideAdminGroupHandler(adminService service.AdminService, dashboardService *service.DashboardService, groupCapacityService *service.GroupCapacityService, cfg *config.Config) *admin.GroupHandler {
	return admin.NewGroupHandlerWithConfig(adminService, dashboardService, groupCapacityService, cfg)
}

// ProvideAdminChannelHandler creates ChannelHandler with pricing and account model import support.
func ProvideAdminChannelHandler(
	channelService *service.ChannelService,
	billingService *service.BillingService,
	pricingService *service.PricingService,
	adminService service.AdminService,
	settingService *service.SettingService,
) *admin.ChannelHandler {
	h := admin.NewChannelHandler(channelService, billingService, pricingService, adminService)
	h.SetSettingService(settingService)
	return h
}

// ProvideAdminSettingHandler creates admin.SettingHandler with captcha validation, notification, step-up,
// image storage, OpenAI runtime/model-list, and Kiro model-sync APIs.
func ProvideAdminSettingHandler(
	settingService *service.SettingService,
	emailService *service.EmailService,
	turnstileService *service.TurnstileService,
	aliyunCaptchaService *service.AliyunCaptchaService,
	opsService *service.OpsService,
	paymentConfigService *service.PaymentConfigService,
	paymentService *service.PaymentService,
	userAttributeService *service.UserAttributeService,
	notificationEmailService *service.NotificationEmailService,
	totpService *service.TotpService,
	userService *service.UserService,
	imageObjectStorage *service.OpenAIChatImageObjectStorageService,
	openAIGatewayService *service.OpenAIGatewayService,
	openAIModelListService *service.OpenAIModelListService,
	adminService service.AdminService,
	kiroModelService *service.KiroModelService,
	openAIExcelModelListService *service.OpenAIExcelModelListService,
	openAISIWCModelListService *service.OpenAISIWCModelListService,
	imageUpscaleService *service.ImageUpscaleService,
	googleModelListService *service.GoogleModelListService,
	googleQuotaBucketService *service.GoogleQuotaBucketService,
) *admin.SettingHandler {
	h := ProvideAdminSettingHandlerWithOpenAIStreamRectifierAdaptiveStatusProvider(
		settingService,
		emailService,
		turnstileService,
		aliyunCaptchaService,
		opsService,
		paymentConfigService,
		paymentService,
		userAttributeService,
		notificationEmailService,
		totpService,
		userService,
		imageObjectStorage,
		openAIGatewayService,
		openAIModelListService,
		adminService,
		kiroModelService,
	)
	h.SetOpenAIExcelModelListService(openAIExcelModelListService)
	h.SetOpenAISIWCModelListService(openAISIWCModelListService)
	h.SetImageUpscaleService(imageUpscaleService)
	h.SetGoogleModelListService(googleModelListService)
	h.SetGoogleQuotaBucketService(googleQuotaBucketService)
	return h
}

// ProvideAdminSettingHandlerWithOpenAIStreamRectifierAdaptiveStatusProvider is the
// testable provider variant for adaptive status implementations.
func ProvideAdminSettingHandlerWithOpenAIStreamRectifierAdaptiveStatusProvider(
	settingService *service.SettingService,
	emailService *service.EmailService,
	turnstileService *service.TurnstileService,
	aliyunCaptchaService *service.AliyunCaptchaService,
	opsService *service.OpsService,
	paymentConfigService *service.PaymentConfigService,
	paymentService *service.PaymentService,
	userAttributeService *service.UserAttributeService,
	notificationEmailService *service.NotificationEmailService,
	totpService *service.TotpService,
	userService *service.UserService,
	imageObjectStorage *service.OpenAIChatImageObjectStorageService,
	openAIGatewayService admin.OpenAIStreamRectifierAdaptiveStatusProvider,
	openAIModelListService *service.OpenAIModelListService,
	adminService service.AdminService,
	kiroModelService *service.KiroModelService,
) *admin.SettingHandler {
	h := admin.NewSettingHandlerWithOpenAIChatImageObjectStorage(settingService, emailService, turnstileService, opsService, paymentConfigService, paymentService, userAttributeService, imageObjectStorage)
	h.SetNotificationEmailService(notificationEmailService)
	h.SetAliyunCaptchaService(aliyunCaptchaService)
	h.SetStepUpDeps(totpService, userService)
	h.SetOpenAIGatewayService(openAIGatewayService)
	h.SetOpenAIModelListService(openAIModelListService)
	h.SetKiroModelSyncDeps(adminService, kiroModelService)
	return h
}

// ProvideHandlers creates the Handlers struct
func ProvideHandlers(
	authHandler *AuthHandler,
	userHandler *UserHandler,
	mcpOAuthHandler *MCPOAuthHandler,
	apiKeyHandler *APIKeyHandler,
	usageHandler *UsageHandler,
	redeemHandler *RedeemHandler,
	subscriptionHandler *SubscriptionHandler,
	announcementHandler *AnnouncementHandler,
	channelMonitorUserHandler *ChannelMonitorUserHandler,
	channelMonitorV2Handler *ChannelMonitorV2Handler,
	adminHandlers *AdminHandlers,
	gatewayHandler *GatewayHandler,
	openaiGatewayHandler *OpenAIGatewayHandler,
	settingHandler *SettingHandler,
	totpHandler *TotpHandler,
	passkeyHandler *PasskeyHandler,
	paymentHandler *PaymentHandler,
	paymentWebhookHandler *PaymentWebhookHandler,
	availableChannelHandler *AvailableChannelHandler,
	modelPlazaHandler *ModelPlazaHandler,
	asyncImageHandler *AsyncImageHandler,
	batchImageHandler *BatchImageHandler,
	_ *service.IdempotencyCoordinator,
	_ *service.IdempotencyCleanupService,
	_ *service.OpenAIQuotaAutoResetService,
) *Handlers {
	return &Handlers{
		Auth:             authHandler,
		User:             userHandler,
		MCPOAuth:         mcpOAuthHandler,
		APIKey:           apiKeyHandler,
		Usage:            usageHandler,
		Redeem:           redeemHandler,
		Subscription:     subscriptionHandler,
		Announcement:     announcementHandler,
		ChannelMonitor:   channelMonitorUserHandler,
		ChannelMonitorV2: channelMonitorV2Handler,
		Admin:            adminHandlers,
		Gateway:          gatewayHandler,
		OpenAIGateway:    openaiGatewayHandler,
		Setting:          settingHandler,
		Totp:             totpHandler,
		Passkey:          passkeyHandler,
		Payment:          paymentHandler,
		PaymentWebhook:   paymentWebhookHandler,
		AvailableChannel: availableChannelHandler,
		ModelPlaza:       modelPlazaHandler,
		AsyncImage:       asyncImageHandler,
		BatchImage:       batchImageHandler,
	}
}

// ProvideAdminOpenAIOAuthHandler adapts the legacy-compatible variadic constructor
// to the fixed-arity provider signature required by Wire.
func ProvideAdminOpenAIOAuthHandler(
	openaiOAuthService *service.OpenAIOAuthService,
	adminService service.AdminService,
	quotaService *service.OpenAIQuotaService,
	tokenCacheInvalidator service.TokenCacheInvalidator,
	rateLimitService *service.RateLimitService,
) *admin.OpenAIOAuthHandler {
	if openaiOAuthService != nil {
		openaiOAuthService.SetSIWCAccountCreator(adminService)
	}
	return admin.NewOpenAIOAuthHandlerWithTokenCache(
		openaiOAuthService,
		adminService,
		quotaService,
		tokenCacheInvalidator,
		rateLimitService,
	)
}

// ProviderSet is the Wire provider set for all handlers
var ProviderSet = wire.NewSet(
	// Top-level handlers
	NewAuthHandler,
	NewUserHandler,
	NewMCPOAuthHandler,
	NewAPIKeyHandler,
	NewUsageHandler,
	NewRedeemHandler,
	NewSubscriptionHandler,
	NewAnnouncementHandler,
	NewChannelMonitorUserHandler,
	NewChannelMonitorV2Handler,
	ProvideGatewayHandler,
	ProvideOpenAIGatewayHandler,
	NewTotpHandler,
	NewPasskeyHandler,
	ProvideSettingHandler,
	NewPaymentHandler,
	NewPaymentWebhookHandler,
	NewAvailableChannelHandler,
	NewModelPlazaHandler,
	NewAsyncImageHandler,
	ProvideBatchImageHandler,

	// Admin handlers
	admin.NewDashboardHandler,
	ProvideAdminUserHandler,
	ProvideAdminGroupHandler,
	admin.NewVirtualGroupHandler,
	admin.ProvideAccountHandler,
	admin.NewAnnouncementHandler,
	admin.NewDataManagementHandler,
	admin.NewBackupHandler,
	admin.NewOAuthHandler,
	ProvideAdminOpenAIOAuthHandler,
	admin.NewOpenAILoginHandler,
	admin.NewGeminiOAuthHandler,
	admin.NewAntigravityOAuthHandler,
	admin.NewGrokOAuthHandler,
	admin.NewCNProviderHandler,
	admin.NewKiroOAuthHandler,
	ProvideAdminProxyHandler,
	admin.NewRedeemHandler,
	admin.NewPromoHandler,
	ProvideAdminSettingHandler,
	admin.NewOpsHandler,
	ProvideSystemHandler,
	admin.NewSubscriptionHandler,
	admin.NewUsageHandler,
	admin.NewUserAttributeHandler,
	admin.NewErrorPassthroughHandler,
	admin.NewTLSFingerprintProfileHandler,
	admin.NewPluginHandler,
	admin.NewAdminAPIKeyHandler,
	admin.NewScheduledTestHandler,
	ProvideAdminChannelHandler,
	admin.NewChannelMonitorHandler,
	admin.NewChannelMonitorRequestTemplateHandler,
	admin.NewContentModerationHandler,
	admin.NewPaymentHandler,
	admin.NewAffiliateHandler,
	admin.NewComplianceHandler,
	admin.NewAuditLogHandler,
	ProvideAdminMailCodeHandler,

	// AdminHandlers and Handlers constructors
	ProvideAdminHandlers,
	ProvideHandlers,
)
