package service

import (
	"context"
	"database/sql"
	"os"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/geminicli"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/google/wire"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

func ProvideGrokOAuthService(
	proxyRepo ProxyRepository,
	oauthClient GrokOAuthClient,
	cfg *config.Config,
	redisClient *redis.Client,
	proxyResolver *ProxyResolver,
) *GrokOAuthService {
	svc := NewGrokOAuthService(proxyRepo, oauthClient, cfg, proxyResolver)
	// wire.go is depguard-exempt for redis; construct the Redis session store here.
	if redisClient != nil {
		svc = svc.WithSessionStore(xai.NewRedisSessionStore(redisClient))
	}
	return svc
}

// BuildInfo contains build information
type BuildInfo struct {
	Version   string
	BuildType string
}

// ProvidePricingService creates and initializes PricingService
func ProvidePricingService(cfg *config.Config, remoteClient PricingRemoteClient) (*PricingService, error) {
	svc := NewPricingService(cfg, remoteClient)
	if err := svc.Initialize(); err != nil {
		// Pricing service initialization failure should not block startup, use fallback prices
		println("[Service] Warning: Pricing service initialization failed:", err.Error())
	}
	return svc, nil
}

// ProvideUpdateService creates UpdateService with BuildInfo
func ProvideUpdateService(cache UpdateCache, githubClient GitHubReleaseClient, buildInfo BuildInfo) *UpdateService {
	return NewUpdateService(cache, githubClient, buildInfo.Version, buildInfo.BuildType)
}

// ProvideEmailQueueService creates EmailQueueService with default worker count
func ProvideEmailQueueService(emailService *EmailService) *EmailQueueService {
	return NewEmailQueueService(emailService, 3)
}

// ProvideAuthService wires the optional captcha providers into AuthService while
// keeping NewAuthService's public constructor compatible with existing tests.
func ProvideAuthService(
	entClient *dbent.Client,
	userRepo UserRepository,
	redeemRepo RedeemCodeRepository,
	refreshTokenCache RefreshTokenCache,
	cfg *config.Config,
	settingService *SettingService,
	emailService *EmailService,
	turnstileService *TurnstileService,
	tencentCaptchaService *TencentCaptchaService,
	aliyunCaptchaService *AliyunCaptchaService,
	geeTestService *GeeTestService,
	emailQueueService *EmailQueueService,
	promoService *PromoService,
	defaultSubAssigner DefaultSubscriptionAssigner,
	affiliateService *AffiliateService,
	userPlatformQuotaRepo UserPlatformQuotaRepository,
	mcpOAuthService *MCPOAuthService,
) *AuthService {
	svc := NewAuthService(
		entClient,
		userRepo,
		redeemRepo,
		refreshTokenCache,
		cfg,
		settingService,
		emailService,
		turnstileService,
		emailQueueService,
		promoService,
		defaultSubAssigner,
		affiliateService,
		userPlatformQuotaRepo,
	)
	svc.SetTencentCaptchaService(tencentCaptchaService)
	svc.SetAliyunCaptchaService(aliyunCaptchaService)
	svc.SetGeeTestService(geeTestService)
	if mcpOAuthService != nil {
		svc.SetMCPGrantRevoker(mcpOAuthService)
	}
	return svc
}

// ProvideOAuthRefreshAPI creates OAuthRefreshAPI with the default lock TTL.
func ProvideOAuthRefreshAPI(accountRepo AccountRepository, tokenCache GeminiTokenCache) *OAuthRefreshAPI {
	return NewOAuthRefreshAPI(accountRepo, tokenCache)
}

func ProvideBatchImageModelPricingResolver(resolver *ModelPricingResolver) *BatchImageModelPricingResolver {
	return &BatchImageModelPricingResolver{Resolver: resolver}
}

func ProvideBatchImageCleanupService(repo BatchImageRepository, accountRepo AccountRepository, cfg *config.Config) *BatchImageCleanupService {
	svc := NewBatchImageCleanupService(repo, accountRepo, cfg)
	svc.Start()
	return svc
}

func ProvideProxyResolver(memberRepo ProxyPoolMemberRepository, proxyRepo ProxyRepository, assignmentCache ProxyPoolAssignmentCache, selectionStore ProxyPoolSelectionStore, observabilityCache ProxyPoolMemberObservabilityCache) *ProxyResolver {
	return NewProxyResolverWithStoresAndObservabilityCache(memberRepo, proxyRepo, assignmentCache, selectionStore, observabilityCache)
}

// ProvideOpenAIOAuthService creates OpenAIOAuthService with privacy/account enrichment support.
func ProvideOpenAIOAuthService(
	proxyRepo ProxyRepository,
	oauthClient OpenAIOAuthClient,
	privacyClientFactory PrivacyClientFactory,
	proxyResolver *ProxyResolver,
	accountRepo AccountRepository,
	settingRepo SettingRepository,
	tokenCache GeminiTokenCache,
	refreshAPI *OAuthRefreshAPI,
) *OpenAIOAuthService {
	svc := NewOpenAIOAuthService(proxyRepo, oauthClient)
	svc.SetPrivacyClientFactory(privacyClientFactory)
	svc.SetProxyResolver(proxyResolver)
	svc.identityGrantCache = tokenCache
	svc.SetSIWCDependencies(accountRepo, settingRepo, tokenCache, refreshAPI)
	return svc
}

// ProvideOpenAIWebOAuthAuthorizationService wires web-account OAuth exchange-code apply support.
func ProvideOpenAIWebOAuthAuthorizationService(accountRepo AccountRepository, openaiOAuthService *OpenAIOAuthService, tokenCache GeminiTokenCache) *OpenAIWebOAuthAuthorizationService {
	return NewOpenAIWebOAuthAuthorizationService(accountRepo, openaiOAuthService, tokenCache)
}

// ProvideOpenAILoginService creates OpenAILoginService with ChatGPT account enrichment support.
func ProvideOpenAILoginService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	providerRepo MailCodeProviderRepository,
	mailboxRepo MailCodeMailboxRepository,
	proxyRepo ProxyRepository,
	fetcher MailCodeFetcher,
	loginClient OpenAILoginClient,
	privacyClientFactory PrivacyClientFactory,
	proxyResolver *ProxyResolver,
	loginToOAuthService *OpenAILoginToOAuthService,
) *OpenAILoginService {
	svc := newOpenAILoginService(accountRepo, groupRepo, providerRepo, mailboxRepo, proxyRepo, fetcher, loginClient, privacyClientFactory)
	svc.loginToOAuthService = loginToOAuthService
	svc.SetProxyResolver(proxyResolver)
	return svc
}

// ProvideOpenAIOAuthRecoveryQueue creates OpenAIOAuthRecoveryQueue with default worker settings.
func ProvideOpenAIOAuthRecoveryQueue(
	accountRepo AccountRepository,
	refreshAPI *OAuthRefreshAPI,
	openaiOAuthService *OpenAIOAuthService,
	openAILoginToOAuthService *OpenAILoginToOAuthService,
	cacheInvalidator TokenCacheInvalidator,
	schedulerCache SchedulerCache,
	tempUnschedCache TempUnschedCache,
	proxyResolver *ProxyResolver,
) *OpenAIOAuthRecoveryQueue {
	refresher := NewOpenAITokenRefresher(openaiOAuthService, accountRepo, proxyResolver)
	return NewOpenAIOAuthRecoveryQueue(accountRepo, refreshAPI, refresher, openAILoginToOAuthService, cacheInvalidator, schedulerCache, tempUnschedCache, nil, 0, 0)
}

// ProvideOAuthService creates OAuthService with unified proxy resolution.
func ProvideOAuthService(proxyRepo ProxyRepository, oauthClient ClaudeOAuthClient, proxyResolver *ProxyResolver) *OAuthService {
	return NewOAuthService(proxyRepo, oauthClient, proxyResolver)
}

// ProvideGeminiOAuthService creates GeminiOAuthService with unified proxy resolution.
func ProvideGeminiOAuthService(
	proxyRepo ProxyRepository,
	oauthClient GeminiOAuthClient,
	codeAssist GeminiCliCodeAssistClient,
	driveClient geminicli.DriveClient,
	cfg *config.Config,
	proxyResolver *ProxyResolver,
) *GeminiOAuthService {
	return NewGeminiOAuthService(proxyRepo, oauthClient, codeAssist, driveClient, cfg, proxyResolver)
}

// ProvideAntigravityOAuthService creates AntigravityOAuthService with unified proxy resolution.
func ProvideAntigravityOAuthService(proxyRepo ProxyRepository, proxyResolver *ProxyResolver) *AntigravityOAuthService {
	return NewAntigravityOAuthService(proxyRepo, proxyResolver)
}

// ProvideTokenRefreshService creates and starts TokenRefreshService
func ProvideTokenRefreshService(
	accountRepo AccountRepository,
	oauthService *OAuthService,
	openaiOAuthService *OpenAIOAuthService,
	geminiOAuthService *GeminiOAuthService,
	antigravityOAuthService *AntigravityOAuthService,
	kiroOAuthService *KiroOAuthService,
	cacheInvalidator TokenCacheInvalidator,
	schedulerCache SchedulerCache,
	cfg *config.Config,
	tempUnschedCache TempUnschedCache,
	grokOAuthService *GrokOAuthService,
	proxyResolver *ProxyResolver,
	privacyClientFactory PrivacyClientFactory,
	proxyRepo ProxyRepository,
	refreshAPI *OAuthRefreshAPI,
	runtimeBlocker AccountRuntimeBlocker,
	openAIOAuthRecoveryQueue *OpenAIOAuthRecoveryQueue,
	ideOAuthService *AntigravityIDEOAuthService,
	ideManagement *AntigravityIDEManagement,
) *TokenRefreshService {
	svc := NewTokenRefreshService(accountRepo, oauthService, openaiOAuthService, geminiOAuthService, antigravityOAuthService, kiroOAuthService, cacheInvalidator, schedulerCache, cfg, tempUnschedCache, grokOAuthService, proxyResolver, ideOAuthService)
	// 注入 OpenAI privacy opt-out 依赖
	svc.SetPrivacyDeps(privacyClientFactory, proxyRepo)
	svc.antigravityIDEManagement = ideManagement
	// 注入统一 OAuth 刷新 API（消除 TokenRefreshService 与 TokenProvider 之间的竞争条件）
	svc.SetRefreshAPI(refreshAPI)
	// 调用侧显式注入后台刷新策略，避免策略漂移
	svc.SetRefreshPolicy(DefaultBackgroundRefreshPolicy())
	svc.SetAccountRuntimeBlocker(runtimeBlocker)
	svc.SetOpenAIOAuthRecoveryScheduler(openAIOAuthRecoveryQueue)
	svc.Start()
	return svc
}

// ProvideClaudeTokenProvider creates ClaudeTokenProvider with OAuthRefreshAPI injection
func ProvideClaudeTokenProvider(
	accountRepo AccountRepository,
	tokenCache GeminiTokenCache,
	oauthService *OAuthService,
	refreshAPI *OAuthRefreshAPI,
	proxyResolver *ProxyResolver,
) *ClaudeTokenProvider {
	p := NewClaudeTokenProvider(accountRepo, tokenCache, oauthService, proxyResolver)
	executor := NewClaudeTokenRefresher(oauthService)
	p.SetRefreshAPI(refreshAPI, executor)
	p.SetRefreshPolicy(ClaudeProviderRefreshPolicy())
	return p
}

// ProvideOpenAITokenProvider creates OpenAITokenProvider with OAuthRefreshAPI injection
func ProvideOpenAITokenProvider(
	accountRepo AccountRepository,
	tokenCache GeminiTokenCache,
	openaiOAuthService *OpenAIOAuthService,
	refreshAPI *OAuthRefreshAPI,
	proxyResolver *ProxyResolver,
) *OpenAITokenProvider {
	p := NewOpenAITokenProvider(accountRepo, tokenCache, openaiOAuthService)
	executor := NewOpenAITokenRefresher(openaiOAuthService, accountRepo, proxyResolver)
	p.SetRefreshAPI(refreshAPI, executor)
	p.SetRefreshPolicy(OpenAIProviderRefreshPolicy())
	return p
}

// ProvidePluginManager preserves account-directory wiring when regenerating Wire.
func ProvidePluginManager(repo PluginRepository, encryptor SecretEncryptor, cfg *config.Config, hostInfo PluginHostInfo, kvStore PluginKVStore, gateway *OpenAIGatewayService, tests *AccountTestService) *PluginManager {
	manager := NewPluginManager(repo, encryptor, cfg, hostInfo, kvStore)
	manager.SetAccountDirectory(gateway)
	tests.SetPluginManager(manager)
	return manager
}

// ProvideOpenAIQuotaService wires the OpenAI quota query/reset service.
// It depends on the OpenAI token provider for refreshed access tokens and the
// privacy client factory for the impersonated upstream HTTP client.
func ProvideOpenAIQuotaService(
	accountRepo AccountRepository,
	proxyRepo ProxyRepository,
	tokenProvider *OpenAITokenProvider,
	privacyClientFactory PrivacyClientFactory,
	referralClient OpenAIReferralClient,
	proxyResolver *ProxyResolver,
	prediction *QuotaPredictionService,
) *OpenAIQuotaService {
	return NewOpenAIQuotaService(accountRepo, proxyRepo, tokenProvider, privacyClientFactory, proxyResolver, prediction, referralClient)
}

// ProvideOpenAIQuotaAutoResetService 启动账号级自动用卡队列与补偿扫描。
func ProvideOpenAIQuotaAutoResetService(
	accountRepo AccountRepository,
	quotaService *OpenAIQuotaService,
	rateLimitService *RateLimitService,
	idempotency *IdempotencyCoordinator,
	audit *AuditLogService,
	settingService *SettingService,
	leaderLock LeaderLockCache,
) *OpenAIQuotaAutoResetService {
	service := NewOpenAIQuotaAutoResetService(
		accountRepo,
		quotaService,
		rateLimitService,
		idempotency,
		audit,
		settingService,
		leaderLock,
	)
	service.Start()
	return service
}

func ProvideGrokQuotaService(
	accountRepo AccountRepository,
	proxyRepo ProxyRepository,
	tokenProvider *GrokTokenProvider,
	httpUpstream HTTPUpstream,
	cfg *config.Config,
	usageLogRepo UsageLogRepository,
	settingService *SettingService,
	proxyResolver *ProxyResolver,
) *GrokQuotaService {
	return NewGrokQuotaService(accountRepo, proxyRepo, tokenProvider, httpUpstream, cfg, usageLogRepo, settingService, proxyResolver)
}

// ProvideCNProviderQuotaService 构造国产供应商 Coding Plan 额度探测服务。
func ProvideCNProviderQuotaService(
	accountRepo AccountRepository,
	proxyRepo ProxyRepository,
	httpUpstream HTTPUpstream,
	cfg *config.Config,
) *CNProviderQuotaService {
	return NewCNProviderQuotaService(accountRepo, proxyRepo, httpUpstream, cfg)
}

// ProvideCNProviderBalanceService 构造国产供应商余额探测服务。
func ProvideCNProviderBalanceService(
	accountRepo AccountRepository,
	proxyRepo ProxyRepository,
	httpUpstream HTTPUpstream,
	cfg *config.Config,
) *CNProviderBalanceService {
	return NewCNProviderBalanceService(accountRepo, proxyRepo, httpUpstream, cfg)
}

// ProvideCNProviderBalanceCheckService 构造并启动周期余额/额度检测任务。
// payg 账号探余额（低余额停调）；coding plan 账号探 5h/weekly 滚动窗口
// （落 extra 快照供调度阈值评估自动停调）。
// 间隔取自 gateway.cn_providers.balance_check_interval_minutes；<=0 或关闭时不启动。
func ProvideCNProviderBalanceCheckService(
	accountRepo AccountRepository,
	balanceService *CNProviderBalanceService,
	quotaService *CNProviderQuotaService,
	cfg *config.Config,
) *CNProviderBalanceCheckService {
	minutes := 10
	if cfg != nil && cfg.Gateway.CNProviders.BalanceCheckIntervalMinutes > 0 {
		minutes = cfg.Gateway.CNProviders.BalanceCheckIntervalMinutes
	}
	svc := NewCNProviderBalanceCheckService(accountRepo, balanceService, quotaService, cfg, time.Duration(minutes)*time.Minute)
	svc.Start()
	return svc
}

// ProvideKiroOAuthService creates KiroOAuthService with proxy-aware refresh support.
func ProvideKiroOAuthService(proxyRepo ProxyRepository, proxyResolver *ProxyResolver) *KiroOAuthService {
	return NewKiroOAuthServiceWithProxyRepository(nil, proxyRepo, proxyResolver)
}

func ProvideKiroTokenProvider(
	accountRepo AccountRepository,
	tokenCache GeminiTokenCache,
	oauthService *KiroOAuthService,
	refreshAPI *OAuthRefreshAPI,
	tempUnschedCache TempUnschedCache,
) *KiroTokenProvider {
	provider := NewKiroTokenProvider(accountRepo, tokenCache)
	provider.SetRefreshAPI(refreshAPI, NewKiroTokenRefresher(oauthService))
	provider.SetRefreshPolicy(KiroProviderRefreshPolicy())
	provider.SetTempUnschedCache(tempUnschedCache)
	return provider
}

func ProvideKiroModelService(tokenProvider *KiroTokenProvider, fetcher KiroModelFetcher, proxyResolver *ProxyResolver) *KiroModelService {
	return NewKiroModelService(tokenProvider, fetcher, proxyResolver)
}

func ProvideKiroGatewayService(
	accountRepo AccountRepository,
	cache GatewayCache,
	tokenProvider *KiroTokenProvider,
	rateLimitService *RateLimitService,
	usageFetcher KiroUsageFetcher,
	settingService *SettingService,
	proxyResolver *ProxyResolver,
	cfg *config.Config,
) *KiroGatewayService {
	return NewKiroGatewayService(KiroGatewayServiceDeps{
		AccountRepo:      accountRepo,
		Cache:            cache,
		TokenProvider:    tokenProvider,
		RateLimitService: rateLimitService,
		UsageFetcher:     usageFetcher,
		SettingService:   settingService,
		ProxyResolver:    proxyResolver,
		Config:           cfg,
	})
}

// ProvideAccountTestServiceForWire exposes the current constructor dependencies without its variadic tail.
func ProvideAccountTestServiceForWire(
	accountRepo AccountRepository,
	geminiTokenProvider *GeminiTokenProvider,
	claudeTokenProvider *ClaudeTokenProvider,
	grokTokenProvider *GrokTokenProvider,
	antigravityGatewayService *AntigravityGatewayService,
	kiroGatewayService *KiroGatewayService,
	rateLimitService *RateLimitService,
	httpUpstream HTTPUpstream,
	openAITokenProvider *OpenAITokenProvider,
	cfg *config.Config,
	tlsFPProfileService *TLSFingerprintProfileService,
	settingService *SettingService,
	proxyResolver *ProxyResolver,
	fireFlyAdobeAuth *FireFlyAdobeAuthService,
	fireFlyAdobeCredits *FireFlyAdobeCreditsService,
	ideGateway *AntigravityIDEGatewayService,
	ideTokens *AntigravityIDETokenProvider,
	ideManagement *AntigravityIDEManagement,
) *AccountTestService {
	svc := NewAccountTestService(
		accountRepo,
		geminiTokenProvider,
		claudeTokenProvider,
		grokTokenProvider,
		antigravityGatewayService,
		kiroGatewayService,
		rateLimitService,
		httpUpstream,
		openAITokenProvider,
		cfg,
		tlsFPProfileService,
		settingService,
		proxyResolver,
	)
	svc.fireFlyAdobeAuth = fireFlyAdobeAuth
	svc.fireFlyAdobeCredits = fireFlyAdobeCredits
	svc.antigravityIDEGatewayService = ideGateway
	svc.antigravityIDETokenProvider = ideTokens
	svc.antigravityIDEManagement = ideManagement
	return svc
}

// ProvideOpenAIModelListService wires the OpenAI model-list service with AccountTestService as upstream fetcher.
func ProvideOpenAIModelListService(adminService AdminService, settingService *SettingService, accountTestService *AccountTestService) *OpenAIModelListService {
	return NewOpenAIModelListService(adminService, settingService, accountTestService)
}

func ProvideGoogleModelListService(adminService AdminService, settingService *SettingService, accountTestService *AccountTestService, tokenProvider *AntigravityTokenProvider, proxyResolver *ProxyResolver, ideTokens *AntigravityIDETokenProvider, ideManagement *AntigravityIDEManagement) *GoogleModelListService {
	svc := NewGoogleModelListService(adminService, settingService, accountTestService, &AntigravityModeTokenProvider{legacy: tokenProvider, ide: ideTokens}, proxyResolver)
	svc.ideManagement = ideManagement
	return svc
}

func ProvideGoogleQuotaBucketService(adminService AdminService, tokenProvider *AntigravityTokenProvider, proxyResolver *ProxyResolver, ideTokens *AntigravityIDETokenProvider, ideManagement *AntigravityIDEManagement) *GoogleQuotaBucketService {
	svc := NewGoogleQuotaBucketService(adminService, &AntigravityModeTokenProvider{legacy: tokenProvider, ide: ideTokens}, proxyResolver)
	svc.ideManagement = ideManagement
	return svc
}

func ProvideOpenAIExcelModelListService(adminService AdminService, settingService *SettingService, accountTestService *AccountTestService) *OpenAIExcelModelListService {
	return NewOpenAIExcelModelListService(adminService, settingService, accountTestService)
}

func ProvideOpenAISIWCModelListService(adminService AdminService, settingService *SettingService, openAIGatewayService *OpenAIGatewayService) *OpenAISIWCModelListService {
	return NewOpenAISIWCModelListService(adminService, settingService, openAIGatewayService)
}

// ProvideAccountUsageService wires account usage without depending on the
// OpenAI gateway. The gateway injects the gateway-dependent agent identity
// invalidator after both services have been constructed.
func ProvideAccountUsageService(
	accountRepo AccountRepository,
	usageLogRepo UsageLogRepository,
	usageFetcher ClaudeUsageFetcher,
	geminiQuotaService *GeminiQuotaService,
	antigravityQuotaFetcher *AntigravityQuotaFetcher,
	grokQuotaFetcher *GrokQuotaFetcher,
	grokQuotaService *GrokQuotaService,
	openAIQuotaService *OpenAIQuotaService,
	kiroUsageFetcher KiroUsageFetcher,
	kiroTokenProvider *KiroTokenProvider,
	cache *UsageCache,
	identityCache IdentityCache,
	tlsFPProfileService *TLSFingerprintProfileService,
	openAIProbeMethodReader openAIUsageProbeMethodReader,
	proxyResolver *ProxyResolver,
	prediction *QuotaPredictionService,
	fireFlyAdobeCredits *FireFlyAdobeCreditsService,
) *AccountUsageService {
	svc := NewAccountUsageService(
		accountRepo,
		usageLogRepo,
		usageFetcher,
		geminiQuotaService,
		antigravityQuotaFetcher,
		grokQuotaFetcher,
		grokQuotaService,
		openAIQuotaService,
		kiroUsageFetcher,
		kiroTokenProvider,
		cache,
		identityCache,
		tlsFPProfileService,
		openAIProbeMethodReader,
		proxyResolver,
		prediction,
	)
	svc.fireFlyAdobeCredits = fireFlyAdobeCredits
	return svc
}

// ProvideGeminiTokenProvider creates GeminiTokenProvider with OAuthRefreshAPI injection
func ProvideGeminiTokenProvider(
	accountRepo AccountRepository,
	tokenCache GeminiTokenCache,
	geminiOAuthService *GeminiOAuthService,
	refreshAPI *OAuthRefreshAPI,
) *GeminiTokenProvider {
	p := NewGeminiTokenProvider(accountRepo, tokenCache, geminiOAuthService)
	executor := NewGeminiTokenRefresher(geminiOAuthService)
	p.SetRefreshAPI(refreshAPI, executor)
	p.SetRefreshPolicy(GeminiProviderRefreshPolicy())
	return p
}

// ProvideAntigravityTokenProvider creates AntigravityTokenProvider with OAuthRefreshAPI injection
func ProvideAntigravityTokenProvider(
	accountRepo AccountRepository,
	tokenCache GeminiTokenCache,
	antigravityOAuthService *AntigravityOAuthService,
	refreshAPI *OAuthRefreshAPI,
	tempUnschedCache TempUnschedCache,
	ideOAuthService *AntigravityIDEOAuthService,
) *AntigravityTokenProvider {
	p := NewAntigravityTokenProvider(accountRepo, tokenCache, antigravityOAuthService)
	executor := NewAntigravityModeTokenRefresher(antigravityOAuthService, ideOAuthService)
	p.SetRefreshAPI(refreshAPI, executor)
	p.SetRefreshPolicy(AntigravityProviderRefreshPolicy())
	p.SetTempUnschedCache(tempUnschedCache)
	return p
}

// ProvideGrokTokenProvider creates GrokTokenProvider with OAuthRefreshAPI injection.
func ProvideGrokTokenProvider(
	accountRepo AccountRepository,
	tokenCache GeminiTokenCache,
	grokOAuthService *GrokOAuthService,
	refreshAPI *OAuthRefreshAPI,
	tempUnschedCache TempUnschedCache,
) *GrokTokenProvider {
	p := NewGrokTokenProvider(accountRepo, tokenCache)
	executor := NewGrokTokenRefresher(grokOAuthService)
	p.SetRefreshAPI(refreshAPI, executor)
	p.SetRefreshPolicy(GrokProviderRefreshPolicy())
	p.SetTempUnschedCache(tempUnschedCache)
	return p
}

func ProvideAntigravityGatewayService(
	accountRepo AccountRepository,
	cache GatewayCache,
	schedulerSnapshot *SchedulerSnapshotService,
	tokenProvider *AntigravityTokenProvider,
	rateLimitService *RateLimitService,
	httpUpstream HTTPUpstream,
	settingService *SettingService,
	internal500Cache Internal500CounterCache,
	proxyResolver *ProxyResolver,
) *AntigravityGatewayService {
	return NewAntigravityGatewayService(accountRepo, cache, schedulerSnapshot, tokenProvider, rateLimitService, httpUpstream, settingService, internal500Cache, proxyResolver)
}

// ProvideDashboardAggregationService 创建并启动仪表盘聚合服务
func ProvideDashboardAggregationService(repo DashboardAggregationRepository, timingWheel *TimingWheelService, lockCache LeaderLockCache, db *sql.DB, cfg *config.Config, settingRepo SettingRepository) *DashboardAggregationService {
	svc := NewDashboardAggregationService(repo, timingWheel, cfg)
	svc.settingRepo = settingRepo
	svc.SetLeaderLock(lockCache, db)
	svc.Start()
	return svc
}

// ProvideUsageCleanupService 创建并启动使用记录清理任务服务
func ProvideUsageCleanupService(repo UsageCleanupRepository, timingWheel *TimingWheelService, dashboardAgg *DashboardAggregationService, cfg *config.Config) *UsageCleanupService {
	svc := NewUsageCleanupService(repo, timingWheel, dashboardAgg, cfg)
	svc.Start()
	return svc
}

// ProvideAccountExpiryService creates and starts AccountExpiryService.
func ProvideAccountExpiryService(accountRepo AccountRepository) *AccountExpiryService {
	svc := NewAccountExpiryService(accountRepo, time.Minute)
	svc.Start()
	return svc
}

// ProvideOpenAICodexVersionSyncService creates and starts OpenAICodexVersionSyncService.
// 出站 Codex 身份的版本号靠它跟随官方发布，无需为了跟版本而发新版本；面板可关闭。
func ProvideOpenAICodexVersionSyncService(
	settingRepo SettingRepository,
	settingService *SettingService,
	githubClient GitHubReleaseClient,
) *OpenAICodexVersionSyncService {
	svc := NewOpenAICodexVersionSyncService(settingRepo, settingService, githubClient, openAICodexVersionSyncInterval)
	svc.Start()
	return svc
}

// ProvideClaudeCodeVersionSyncService creates and starts ClaudeCodeVersionSyncService.
// 出站 Claude Code 身份的版本号靠它跟随官方发布，无需为了跟版本而发新版本；面板可关闭。
func ProvideClaudeCodeVersionSyncService(
	settingRepo SettingRepository,
	settingService *SettingService,
	githubClient GitHubReleaseClient,
) *ClaudeCodeVersionSyncService {
	svc := NewClaudeCodeVersionSyncService(settingRepo, settingService, githubClient, claudeCodeVersionSyncInterval)
	svc.Start()
	return svc
}

// ProvideProxyExpiryService creates and starts ProxyExpiryService.
func ProvideProxyExpiryService(proxyRepo ProxyRepository) *ProxyExpiryService {
	svc := NewProxyExpiryService(proxyRepo, time.Minute)
	svc.Start()
	return svc
}

// ProvideSubscriptionService wires subscription concurrency dependencies explicitly.
func ProvideSubscriptionService(
	groupRepo GroupRepository,
	userSubRepo UserSubscriptionRepository,
	billingCacheService *BillingCacheService,
	entClient *dbent.Client,
	cfg *config.Config,
	userRepo UserRepository,
	settingService *SettingService,
	authInvalidator APIKeyAuthCacheInvalidator,
	redeemRepo RedeemCodeRepository,
) *SubscriptionService {
	return NewSubscriptionService(groupRepo, userSubRepo, billingCacheService, entClient, cfg,
		WithSubscriptionConcurrencyDependencies(userRepo, settingService, authInvalidator, redeemRepo),
	)
}

// ProvideSubscriptionExpiryService creates and starts SubscriptionExpiryService.
func ProvideSubscriptionExpiryService(
	userSubRepo UserSubscriptionRepository,
	settingRepo SettingRepository,
	subscriptionService *SubscriptionService,
	billingCacheService *BillingCacheService,
	notificationEmailService *NotificationEmailService,
	lockCache LeaderLockCache,
	db *sql.DB,
) *SubscriptionExpiryService {
	svc := NewSubscriptionExpiryService(
		userSubRepo,
		time.Minute,
		WithSubscriptionExpiryRecalculator(subscriptionService),
		WithSubscriptionExpiryInvalidator(billingCacheService),
	)
	svc.SetSettingRepository(settingRepo)
	svc.SetNotificationEmailService(notificationEmailService)
	svc.SetLeaderLock(lockCache, db)
	svc.Start()
	return svc
}

// ProvideTimingWheelService creates and starts TimingWheelService
func ProvideTimingWheelService() (*TimingWheelService, error) {
	svc, err := NewTimingWheelService()
	if err != nil {
		return nil, err
	}
	svc.Start()
	return svc, nil
}

// ProvideDeferredService creates and starts DeferredService
func ProvideDeferredService(accountRepo AccountRepository, timingWheel *TimingWheelService) *DeferredService {
	svc := NewDeferredService(accountRepo, timingWheel, 10*time.Second)
	svc.Start()
	return svc
}

// ProvideConcurrencyService creates ConcurrencyService and starts slot cleanup worker.
func ProvideConcurrencyService(cache ConcurrencyCache, accountRepo AccountRepository, cfg *config.Config) *ConcurrencyService {
	svc := NewConcurrencyService(cache)
	if err := svc.CleanupStaleProcessSlots(context.Background()); err != nil {
		logger.LegacyPrintf("service.concurrency", "Warning: startup cleanup stale process slots failed: %v", err)
	}
	if cfg != nil {
		svc.SetAccountLoadBatchCacheTTL(time.Duration(cfg.Gateway.Scheduling.LoadBatchCacheTTLMS) * time.Millisecond)
		svc.StartSlotCleanupWorker(accountRepo, cfg.Gateway.Scheduling.SlotCleanupInterval)
	}
	return svc
}

// ProvideUserMessageQueueService 创建用户消息串行队列服务并启动清理 worker
func ProvideUserMessageQueueService(cache UserMsgQueueCache, rpmCache RPMCache, cfg *config.Config) *UserMessageQueueService {
	svc := NewUserMessageQueueService(cache, rpmCache, &cfg.Gateway.UserMessageQueue)
	if cfg.Gateway.UserMessageQueue.CleanupIntervalSeconds > 0 {
		svc.StartCleanupWorker(time.Duration(cfg.Gateway.UserMessageQueue.CleanupIntervalSeconds) * time.Second)
	}
	return svc
}

// ProvideSchedulerSnapshotService creates and starts SchedulerSnapshotService.
func ProvideSchedulerSnapshotService(
	cache SchedulerCache,
	outboxRepo SchedulerOutboxRepository,
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	cfg *config.Config,
	opsRealtimeCache OpsRealtimeCache,
	groupCapacityProjector *GroupCapacitySnapshotProjector,
) *SchedulerSnapshotService {
	svc := NewSchedulerSnapshotService(cache, outboxRepo, accountRepo, groupRepo, cfg)
	if groupCapacityProjector != nil {
		svc.RegisterObserver(groupCapacityProjector)
	}
	if projector := NewOpsRealtimeProjector(opsRealtimeCache, accountRepo); projector != nil {
		resetCtx, resetCancel := context.WithTimeout(context.Background(), 30*time.Second)
		if err := opsRealtimeCache.ClearWarmPoolState(resetCtx); err != nil {
			logger.LegacyPrintf("service.scheduler_snapshot", "[OpsRealtimeProjector] clear warm pool cache on startup failed: %v", err)
		}
		resetCancel()
		svc.RegisterObserver(projector)
		projector.Start(svc.stopCh)
		rebuildCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		if err := projector.RebuildAll(rebuildCtx); err != nil {
			logger.LegacyPrintf("service.scheduler_snapshot", "[OpsRealtimeProjector] initial rebuild failed: %v", err)
		}
		cancel()
	}
	svc.Start()
	return svc
}

func ProvideOpenAIChatImageObjectStorageService(
	settingRepo SettingRepository,
	encryptor SecretEncryptor,
	storeFactory ObjectStoreFactory,
	proxyRepo ProxyRepository,
	proxyResolver *ProxyResolver,
) *OpenAIChatImageObjectStorageService {
	svc := NewOpenAIChatImageObjectStorageService(settingRepo, encryptor, storeFactory)
	svc.SetProxyRepository(proxyRepo)
	svc.SetProxyResolver(proxyResolver)
	return svc
}

func ProvideGatewayService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	usageLogRepo UsageLogRepository,
	usageBillingRepo UsageBillingRepository,
	userRepo UserRepository,
	userSubRepo UserSubscriptionRepository,
	userGroupRateRepo UserGroupRateRepository,
	cache GatewayCache,
	cfg *config.Config,
	schedulerSnapshot *SchedulerSnapshotService,
	concurrencyService *ConcurrencyService,
	billingService *BillingService,
	rateLimitService *RateLimitService,
	billingCacheService *BillingCacheService,
	identityService *IdentityService,
	httpUpstream HTTPUpstream,
	deferredService *DeferredService,
	claudeTokenProvider *ClaudeTokenProvider,
	sessionLimitCache SessionLimitCache,
	rpmCache RPMCache,
	digestStore *DigestSessionStore,
	settingService *SettingService,
	tlsFPProfileService *TLSFingerprintProfileService,
	channelService *ChannelService,
	resolver *ModelPricingResolver,
	compositeResolver *CompositeRouteResolver,
	balanceNotifyService *BalanceNotifyService,
	userPlatformQuotaRepo UserPlatformQuotaRepository,
	proxyResolver *ProxyResolver,
	kiroAccountFlowLimiter *KiroAccountFlowLimiter,
) *GatewayService {
	return NewGatewayService(
		accountRepo,
		groupRepo,
		usageLogRepo,
		usageBillingRepo,
		userRepo,
		userSubRepo,
		userGroupRateRepo,
		cache,
		cfg,
		schedulerSnapshot,
		concurrencyService,
		billingService,
		rateLimitService,
		billingCacheService,
		identityService,
		httpUpstream,
		deferredService,
		claudeTokenProvider,
		sessionLimitCache,
		rpmCache,
		digestStore,
		settingService,
		tlsFPProfileService,
		channelService,
		resolver,
		compositeResolver,
		balanceNotifyService,
		userPlatformQuotaRepo,
		proxyResolver,
		kiroAccountFlowLimiter,
	)
}

func ProvideOpenAIGatewayService(
	accountRepo AccountRepository,
	usageLogRepo UsageLogRepository,
	usageBillingRepo UsageBillingRepository,
	userRepo UserRepository,
	userSubRepo UserSubscriptionRepository,
	userGroupRateRepo UserGroupRateRepository,
	cache GatewayCache,
	cfg *config.Config,
	schedulerSnapshot *SchedulerSnapshotService,
	concurrencyService *ConcurrencyService,
	billingService *BillingService,
	rateLimitService *RateLimitService,
	billingCacheService *BillingCacheService,
	httpUpstream HTTPUpstream,
	deferredService *DeferredService,
	openAITokenProvider *OpenAITokenProvider,
	grokTokenProvider *GrokTokenProvider,
	resolver *ModelPricingResolver,
	channelService *ChannelService,
	proxyRepo ProxyRepository,
	proxyProber ProxyExitInfoProber,
	balanceNotifyService *BalanceNotifyService,
	settingService *SettingService,
	kiroAccountFlowLimiter *KiroAccountFlowLimiter,
	openAIChatImageObjectStorageService *OpenAIChatImageObjectStorageService,
	userPlatformQuotaRepo UserPlatformQuotaRepository,
	opsRealtimeCache OpsRealtimeCache,
	proxyResolver *ProxyResolver,
	accountUsageService *AccountUsageService,
	openAIQuotaService *OpenAIQuotaService,
	accountTestService *AccountTestService,
	openAIOAuthRecoveryQueue *OpenAIOAuthRecoveryQueue,
	fireFlyAdobeAuth *FireFlyAdobeAuthService,
	fireFlyAdobeCredits *FireFlyAdobeCreditsService,
	intelligenceStore *IntelligenceStore,
	imageUpscaleService *ImageUpscaleService,
) *OpenAIGatewayService {
	svc := NewOpenAIGatewayService(
		accountRepo,
		usageLogRepo,
		usageBillingRepo,
		userRepo,
		userSubRepo,
		userGroupRateRepo,
		cache,
		cfg,
		schedulerSnapshot,
		concurrencyService,
		billingService,
		rateLimitService,
		billingCacheService,
		httpUpstream,
		deferredService,
		openAITokenProvider,
		grokTokenProvider,
		resolver,
		channelService,
		proxyRepo,
		proxyProber,
		balanceNotifyService,
		settingService,
		userPlatformQuotaRepo,
		opsRealtimeCache,
		openAIChatImageObjectStorageService,
		kiroAccountFlowLimiter,
		proxyResolver,
	)
	svc.SetIntelligenceStore(intelligenceStore)
	svc.SetImageUpscaleService(imageUpscaleService)
	svc.fireFlyAdobeAuth = fireFlyAdobeAuth
	svc.fireFlyAdobeCredits = fireFlyAdobeCredits
	accountUsageService.agentIdentityWS = svc
	if rateLimitService != nil {
		rateLimitService.openAICodexBalanceRefresh = accountUsageService.refreshOpenAICodexCreditsBalance
	}
	openAIQuotaService.agentIdentityWS = svc
	accountTestService.agentIdentityWS = svc
	accountTestService.SetOpenAIGatewayService(svc)
	svc.SetOpenAIWarmPoolUsageReader(newOpenAIWarmPoolAccountUsageReader(accountUsageService))
	if openAIOAuthRecoveryQueue != nil {
		openAIOAuthRecoveryQueue.SetAccountRuntimeBlocker(svc)
	}
	return svc
}

// ProvideRateLimitService creates RateLimitService with optional dependencies.
func ProvideRateLimitService(
	accountRepo AccountRepository,
	usageRepo UsageLogRepository,
	cfg *config.Config,
	geminiQuotaService *GeminiQuotaService,
	tempUnschedCache TempUnschedCache,
	timeoutCounterCache TimeoutCounterCache,
	openAI403CounterCache OpenAI403CounterCache,
	settingService *SettingService,
	tokenCacheInvalidator TokenCacheInvalidator,
	ollamaCloudUsage *OllamaCloudUsageService,
	openAIOAuthRecoveryQueue *OpenAIOAuthRecoveryQueue,
) *RateLimitService {
	svc := NewRateLimitService(accountRepo, usageRepo, cfg, geminiQuotaService, tempUnschedCache)
	if healthCache, ok := tempUnschedCache.(OpenAIAPIKeyHealthCache); ok {
		svc.SetOpenAIAPIKeyHealthCache(healthCache)
	}
	svc.SetTimeoutCounterCache(timeoutCounterCache)
	svc.SetOpenAI403CounterCache(openAI403CounterCache)
	svc.SetSettingService(settingService)
	svc.SetTokenCacheInvalidator(tokenCacheInvalidator)
	svc.SetOllamaCloudUsageProbeScheduler(ollamaCloudUsage)
	svc.SetOpenAIOAuthRecoveryScheduler(openAIOAuthRecoveryQueue)
	return svc
}

// ProvideOpsMetricsCollector creates and starts OpsMetricsCollector.
func ProvideOpsMetricsCollector(
	opsRepo OpsRepository,
	settingRepo SettingRepository,
	accountRepo AccountRepository,
	concurrencyService *ConcurrencyService,
	db *sql.DB,
	redisClient *redis.Client,
	cfg *config.Config,
) *OpsMetricsCollector {
	collector := NewOpsMetricsCollector(opsRepo, settingRepo, accountRepo, concurrencyService, db, redisClient, cfg)
	collector.Start()
	return collector
}

// ProvideOpsAggregationService creates and starts OpsAggregationService (hourly/daily pre-aggregation).
func ProvideOpsAggregationService(
	opsRepo OpsRepository,
	settingRepo SettingRepository,
	db *sql.DB,
	redisClient *redis.Client,
	cfg *config.Config,
) *OpsAggregationService {
	svc := NewOpsAggregationService(opsRepo, settingRepo, db, redisClient, cfg)
	svc.Start()
	return svc
}

// ProvideOpsAlertEvaluatorService creates and starts OpsAlertEvaluatorService.
func ProvideOpsAlertEvaluatorService(
	opsService *OpsService,
	opsRepo OpsRepository,
	emailService *EmailService,
	redisClient *redis.Client,
	cfg *config.Config,
	proxyRepo ProxyRepository,
) *OpsAlertEvaluatorService {
	svc := NewOpsAlertEvaluatorService(opsService, opsRepo, emailService, redisClient, cfg, proxyRepo)
	svc.Start()
	return svc
}

// ProvideOpsCleanupService creates and starts OpsCleanupService (cron scheduled).
// channelMonitorSvc 让维护任务（聚合 + 历史/聚合软删）跟随 ops 清理 cron 一起跑，
// 共享 leader lock + heartbeat。
// settingRepo 让 cleanup service 自己读 ops_advanced_settings.data_retention 覆盖 cfg；
// opsService 用来反向注入 cleanup hook，以便 UI 改清理设置时能 Reload cron。
func ProvideOpsCleanupService(
	opsRepo OpsRepository,
	db *sql.DB,
	redisClient *redis.Client,
	cfg *config.Config,
	channelMonitorSvc *ChannelMonitorService,
	settingRepo SettingRepository,
	opsService *OpsService,
) *OpsCleanupService {
	svc := NewOpsCleanupService(opsRepo, db, redisClient, cfg, channelMonitorSvc, settingRepo)
	svc.Start()
	if opsService != nil {
		opsService.SetCleanupReloader(svc)
	}
	return svc
}

func ProvideOpsSystemLogSink(opsRepo OpsRepository) *OpsSystemLogSink {
	sink := NewOpsSystemLogSink(opsRepo)
	sink.Start()
	logger.SetSink(sink)
	return sink
}

// ProvideAuditLogService 创建操作审计日志服务并启动异步写入与保留期清理协程。
// 停止逻辑挂在 cmd/server 的 provideCleanup。
func ProvideAuditLogService(repo AuditLogRepository, settingService *SettingService) *AuditLogService {
	svc := NewAuditLogService(repo, settingService)
	svc.Start()
	return svc
}

func buildIdempotencyConfig(cfg *config.Config) IdempotencyConfig {
	idempotencyCfg := DefaultIdempotencyConfig()
	if cfg != nil {
		if cfg.Idempotency.DefaultTTLSeconds > 0 {
			idempotencyCfg.DefaultTTL = time.Duration(cfg.Idempotency.DefaultTTLSeconds) * time.Second
		}
		if cfg.Idempotency.SystemOperationTTLSeconds > 0 {
			idempotencyCfg.SystemOperationTTL = time.Duration(cfg.Idempotency.SystemOperationTTLSeconds) * time.Second
		}
		if cfg.Idempotency.ProcessingTimeoutSeconds > 0 {
			idempotencyCfg.ProcessingTimeout = time.Duration(cfg.Idempotency.ProcessingTimeoutSeconds) * time.Second
		}
		if cfg.Idempotency.FailedRetryBackoffSeconds > 0 {
			idempotencyCfg.FailedRetryBackoff = time.Duration(cfg.Idempotency.FailedRetryBackoffSeconds) * time.Second
		}
		if cfg.Idempotency.MaxStoredResponseLen > 0 {
			idempotencyCfg.MaxStoredResponseLen = cfg.Idempotency.MaxStoredResponseLen
		}
		idempotencyCfg.ObserveOnly = cfg.Idempotency.ObserveOnly
	}
	return idempotencyCfg
}

func ProvideIdempotencyCoordinator(repo IdempotencyRepository, cfg *config.Config) *IdempotencyCoordinator {
	coordinator := NewIdempotencyCoordinator(repo, buildIdempotencyConfig(cfg))
	SetDefaultIdempotencyCoordinator(coordinator)
	return coordinator
}

func ProvideSystemOperationLockService(repo IdempotencyRepository, cfg *config.Config) *SystemOperationLockService {
	return NewSystemOperationLockService(repo, buildIdempotencyConfig(cfg))
}

func ProvideIdempotencyCleanupService(repo IdempotencyRepository, cfg *config.Config) *IdempotencyCleanupService {
	svc := NewIdempotencyCleanupService(repo, cfg)
	svc.Start()
	return svc
}

// ProvideGeminiCachedContentService creates GeminiCachedContentService and starts its mutation recovery loop.
func ProvideGeminiCachedContentService(repo GeminiCachedContentRepository, compat *GeminiMessagesCompatService, cfg *config.Config) *GeminiCachedContentService {
	svc := NewGeminiCachedContentService(repo, compat, cfg)
	svc.Start()
	return svc
}

// ProvideScheduledTestService creates ScheduledTestService.
func ProvideScheduledTestService(
	planRepo ScheduledTestPlanRepository,
	resultRepo ScheduledTestResultRepository,
) *ScheduledTestService {
	return NewScheduledTestService(planRepo, resultRepo)
}

// ProvideScheduledTestRunnerService creates and starts ScheduledTestRunnerService.
func ProvideScheduledTestRunnerService(
	planRepo ScheduledTestPlanRepository,
	scheduledSvc *ScheduledTestService,
	accountTestSvc *AccountTestService,
	rateLimitSvc *RateLimitService,
	cfg *config.Config,
) *ScheduledTestRunnerService {
	svc := NewScheduledTestRunnerService(planRepo, scheduledSvc, accountTestSvc, rateLimitSvc, cfg)
	svc.Start()
	return svc
}

// ProvideOpsScheduledReportService creates and starts OpsScheduledReportService.
func ProvideOpsScheduledReportService(
	opsService *OpsService,
	userService *UserService,
	emailService *EmailService,
	redisClient *redis.Client,
	cfg *config.Config,
) *OpsScheduledReportService {
	svc := NewOpsScheduledReportService(opsService, userService, emailService, redisClient, cfg)
	svc.Start()
	return svc
}

// ProvideAPIKeyAuthCacheInvalidator 提供 API Key 认证缓存失效能力
func ProvideAPIKeyAuthCacheInvalidator(apiKeyService *APIKeyService) APIKeyAuthCacheInvalidator {
	// Start Pub/Sub subscriber for L1 cache invalidation across instances
	apiKeyService.StartAuthCacheInvalidationSubscriber(context.Background())
	return apiKeyService
}

// ProvideImageStorageSettingService 构造异步生图对象存储的后台设置服务。
//
// config.yaml 里的 image_storage 作为回落：后台从未保存过设置时沿用它，
// 使升级前已通过配置文件开启该功能的部署不被打断。
func ProvideImageStorageSettingService(
	settingRepo SettingRepository,
	encryptor SecretEncryptor,
	backup *BackupService,
	factory ImageStorageFactory,
	cfg *config.Config,
) *ImageStorageSettingService {
	if cfg.ImageStorage.Enabled && !cfg.ImageStorage.Active() {
		// 列出具体缺失的键。若这些键其实已在环境变量里设过，说明它们没被读进来，
		// 请确认 setDefaults 中已为其注册默认值（见 config.setEnvReachableDefaults）。
		logger.L().Warn("image_storage.enabled is true in config but object storage is not fully configured; configure it in the admin UI or complete the config file",
			zap.Strings("missing_keys", cfg.ImageStorage.MissingCredentialKeys()))
	}
	return NewImageStorageSettingService(settingRepo, encryptor, backup, factory, cfg.ImageStorage)
}

// ProvideImageTaskService 构造异步图片任务服务。
//
// 对象存储是异步图片任务的启用前提：仅当开关打开且凭证齐全时功能才可用，否则整体禁用
// （handler 返回 404，不创建任务、不写 Redis），从而避免大 base64 结果撑爆 Redis。
// 启用状态由 settings 服务在运行时解析，因此后台改开关后无需重启即可生效。
func ProvideImageTaskService(store ImageTaskStore, settings *ImageStorageSettingService) *ImageTaskService {
	return NewImageTaskServiceWithResolver(store, settings.Resolver(), defaultImageTaskTTL, defaultImageTaskExecutionTimeout)
}

// ProvideBackupService creates and starts BackupService
func ProvideBackupService(
	settingRepo SettingRepository,
	cfg *config.Config,
	encryptor SecretEncryptor,
	storeFactory BackupObjectStoreFactory,
	dumper DBDumper,
	lockCache LeaderLockCache,
	db *sql.DB,
	proxyRepo ProxyRepository,
	proxyResolver *ProxyResolver,
) *BackupService {
	svc := NewBackupService(settingRepo, cfg, encryptor, storeFactory, dumper)
	svc.SetLeaderLock(lockCache, db)
	svc.SetProxyRepository(proxyRepo)
	svc.SetProxyResolver(proxyResolver)
	svc.Start()
	return svc
}

// ProvideGeminiMessagesCompatService creates the Gemini Messages compatibility service.
func ProvideGeminiMessagesCompatService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	cache GatewayCache,
	schedulerSnapshot *SchedulerSnapshotService,
	tokenProvider *GeminiTokenProvider,
	rateLimitService *RateLimitService,
	httpUpstream HTTPUpstream,
	antigravityGatewayService *AntigravityGatewayService,
	cfg *config.Config,
	proxyResolver *ProxyResolver,
) *GeminiMessagesCompatService {
	return NewGeminiMessagesCompatService(
		accountRepo,
		groupRepo,
		cache,
		schedulerSnapshot,
		tokenProvider,
		rateLimitService,
		httpUpstream,
		antigravityGatewayService,
		cfg,
		proxyResolver,
	)
}

func ProvideOpsService(
	opsRepo OpsRepository,
	settingRepo SettingRepository,
	cfg *config.Config,
	accountRepo AccountRepository,
	userRepo UserRepository,
	concurrencyService *ConcurrencyService,
	gatewayService *GatewayService,
	openAIGatewayService *OpenAIGatewayService,
	geminiCompatService *GeminiMessagesCompatService,
	antigravityGatewayService *AntigravityGatewayService,
	opsRealtimeCache OpsRealtimeCache,
	systemLogSink *OpsSystemLogSink,
	settingServices ...*SettingService,
) *OpsService {
	var settingService *SettingService
	if len(settingServices) > 0 {
		settingService = settingServices[0]
	}
	return newOpsServiceWithSetting(opsRepo, settingRepo, cfg, accountRepo, userRepo, concurrencyService, gatewayService, openAIGatewayService, geminiCompatService, antigravityGatewayService, opsRealtimeCache, systemLogSink, settingService, nil, nil, nil)
}

func ProvideOpsServiceForWire(
	opsRepo OpsRepository,
	settingRepo SettingRepository,
	cfg *config.Config,
	accountRepo AccountRepository,
	userRepo UserRepository,
	concurrencyService *ConcurrencyService,
	gatewayService *GatewayService,
	openAIGatewayService *OpenAIGatewayService,
	geminiCompatService *GeminiMessagesCompatService,
	antigravityGatewayService *AntigravityGatewayService,
	opsRealtimeCache OpsRealtimeCache,
	systemLogSink *OpsSystemLogSink,
	settingService *SettingService,
	authCacheInvalidationWorker *AuthCacheInvalidationWorker,
	apiKeyService *APIKeyService,
	accountUsageService *AccountUsageService,
) *OpsService {
	return newOpsServiceWithSetting(opsRepo, settingRepo, cfg, accountRepo, userRepo, concurrencyService, gatewayService, openAIGatewayService, geminiCompatService, antigravityGatewayService, opsRealtimeCache, systemLogSink, settingService, authCacheInvalidationWorker, apiKeyService, accountUsageService)
}

func newOpsServiceWithSetting(
	opsRepo OpsRepository,
	settingRepo SettingRepository,
	cfg *config.Config,
	accountRepo AccountRepository,
	userRepo UserRepository,
	concurrencyService *ConcurrencyService,
	gatewayService *GatewayService,
	openAIGatewayService *OpenAIGatewayService,
	geminiCompatService *GeminiMessagesCompatService,
	antigravityGatewayService *AntigravityGatewayService,
	opsRealtimeCache OpsRealtimeCache,
	systemLogSink *OpsSystemLogSink,
	settingService *SettingService,
	authCacheInvalidationWorker *AuthCacheInvalidationWorker,
	apiKeyService *APIKeyService,
	accountUsageService *AccountUsageService,
) *OpsService {
	svc := NewOpsService(
		opsRepo,
		settingRepo,
		cfg,
		accountRepo,
		userRepo,
		concurrencyService,
		gatewayService,
		openAIGatewayService,
		geminiCompatService,
		antigravityGatewayService,
		systemLogSink,
	)
	svc.opsRealtimeCache = opsRealtimeCache
	if settingService != nil {
		svc.SetOpenAIQuotaAutoPauseSettingsSink(settingService.SetOpenAIQuotaAutoPauseSettings)
		// Optional warm-up so the first scheduled request after process start observes
		// a populated cache rather than zero defaults. Best-effort, sync-bounded.
		settingService.WarmOpenAIQuotaAutoPauseSettings(context.Background())
	}
	svc.authCacheInvalidationWorker = authCacheInvalidationWorker
	svc.apiKeyService = apiKeyService
	// Usage is constructed before the OpenAI gateway; inject Ops after both are ready.
	if accountUsageService != nil {
		accountUsageService.opsMonitoring = svc
	}
	svc.StartRuntimeSettingsRefresh(context.Background())
	return svc
}

// ProvideOpsIngressRejectAggregator starts the bounded security aggregation
// runtime and attaches it to OpsService, which is the middleware recorder.
func ProvideOpsIngressRejectAggregator(opsRepo OpsRepository, opsService *OpsService) *OpsIngressRejectAggregator {
	repo, ok := opsRepo.(OpsIngressRejectRepository)
	if !ok {
		return nil
	}
	aggregator := NewOpsIngressRejectAggregator(repo)
	aggregator.Start()
	opsService.SetIngressRejectAggregator(aggregator)
	return aggregator
}

func ProvideIntelligenceStore(client *redis.Client) *IntelligenceStore {
	return NewIntelligenceStore(client)
}

// ProvideOpenAIIntelligenceService owns an independent probe lifecycle.
func ProvideOpenAIIntelligenceService(settings *SettingService, store *IntelligenceStore, tests *AccountTestService, accounts AccountRepository, gateway *OpenAIGatewayService, cfg *config.Config) *OpenAIIntelligenceService {
	store.initLMDetector(cfg.LMDetector.DataDir)
	svc := NewOpenAIIntelligenceService(settings, store, tests, accounts)
	if gateway != nil && gateway.rateLimitService != nil {
		svc.rateLimits = gateway.rateLimitService
		gateway.rateLimitService.intelligenceService = svc
	}
	settings.SetOnUpdateCallback(svc.NotifyConfigChanged)
	svc.Start()
	return svc
}

// ProvideSettingService wires SettingService with group reader and proxy repo.
func ProvideSettingService(scopedKeys ScopedAdminKeyRepository, settingRepo SettingRepository, groupRepo GroupRepository, proxyRepo ProxyRepository, cfg *config.Config, intelligenceStore *IntelligenceStore) *SettingService {
	svc := NewSettingService(settingRepo, cfg)
	svc.scopedAdminKeyRepo = scopedKeys
	svc.SetIntelligenceStore(intelligenceStore)
	svc.SetDefaultSubscriptionGroupReader(groupRepo)
	svc.SetProxyRepository(proxyRepo)
	if err := svc.LoadForwardedClientIPSettings(context.Background()); err != nil {
		logger.LegacyPrintf("service.setting", "Warning: load forwarded client IP settings failed: %v", err)
	}
	if err := svc.MigrateOpenAIAllowClaudeCodeCodexPluginSetting(context.Background()); err != nil {
		logger.LegacyPrintf("service.setting", "Warning: migrate openai allow Claude Code Codex plugin setting failed: %v", err)
	}
	if err := svc.MigrateCodexBodyFingerprintToSignals(context.Background()); err != nil {
		logger.LegacyPrintf("service.setting", "Warning: migrate codex body fingerprint to signals failed: %v", err)
	}
	if err := svc.MigrateGrokDefaultTextModel(context.Background()); err != nil {
		logger.LegacyPrintf("service.setting", "Warning: migrate Grok default text model failed: %v", err)
	}
	antigravity.SetUserAgentVersionResolver(svc.GetAntigravityUserAgentVersion)
	// enforceCodexIdentityHeaders 是所有 Codex 出站路径共用的纯函数收口点，拿不到 ctx，
	// 故注入无参解析器；解析器内部自带 60s TTL 缓存，热路径不触库。
	SetCodexCanonicalUserAgentResolver(func() string {
		return svc.GetOpenAICodexCanonicalUserAgent(context.Background())
	})
	// Claude CLI 伪装版本号同理：运行期解析（面板手动值 → 后台同步值 → 内置基线），
	// 解析器内部自带 60s TTL 缓存，热路径不触库。
	claude.SetCLIVersionResolver(func() string {
		return svc.GetClaudeCodeClientVersion(context.Background())
	})
	return svc
}

// ProvideBillingCacheService wires BillingCacheService with its RPM dependencies.
func ProvideBillingCacheService(
	cache BillingCache,
	userRepo UserRepository,
	subRepo UserSubscriptionRepository,
	apiKeyRepo APIKeyRepository,
	rpmCache UserRPMCache,
	rateRepo UserGroupRateRepository,
	cfg *config.Config,
	userPlatformQuotaRepo UserPlatformQuotaRepository,
) *BillingCacheService {
	return NewBillingCacheService(cache, userRepo, subRepo, apiKeyRepo, rpmCache, rateRepo, cfg, userPlatformQuotaRepo)
}

// ProvideAPIKeyService wires APIKeyService and connects rate-limit cache invalidation.
func ProvideAPIKeyService(
	apiKeyRepo APIKeyRepository,
	userRepo UserRepository,
	groupRepo GroupRepository,
	userSubRepo UserSubscriptionRepository,
	userGroupRateRepo UserGroupRateRepository,
	groupRouteRepo APIKeyGroupRouteRepository,
	cache APIKeyCache,
	cfg *config.Config,
	billingCacheService *BillingCacheService,
	concurrencyService *ConcurrencyService,
) *APIKeyService {
	svc := NewAPIKeyService(
		apiKeyRepo,
		userRepo,
		groupRepo,
		userSubRepo,
		userGroupRateRepo,
		cache,
		cfg,
		WithAPIKeyGroupRouteRepository(groupRouteRepo),
	)
	svc.SetRateLimitCacheInvalidator(billingCacheService)
	svc.SetConcurrencyService(concurrencyService)
	return svc
}

func ProvideGroupCapacitySnapshotProvider(accountRepo AccountRepository, groupRepo GroupRepository, projector *GroupCapacitySnapshotProjector) GroupCapacitySnapshotProvider {
	return NewGroupCapacitySnapshotProviderService(accountRepo, groupRepo, projector, 0)
}

func ProvideGroupCapacityRuntimeProvider(concurrencyService *ConcurrencyService, sessionLimitCache SessionLimitCache, rpmCache RPMCache) GroupCapacityRuntimeProvider {
	return NewGroupCapacityRuntimeProviderService(concurrencyService, sessionLimitCache, rpmCache, 0, 0)
}

func ProvideGroupCapacityService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	concurrencyService *ConcurrencyService,
	sessionLimitCache SessionLimitCache,
	rpmCache RPMCache,
	snapshotProvider GroupCapacitySnapshotProvider,
	runtimeProvider GroupCapacityRuntimeProvider,
) *GroupCapacityService {
	return NewGroupCapacityService(
		accountRepo,
		groupRepo,
		concurrencyService,
		sessionLimitCache,
		rpmCache,
		WithGroupCapacitySnapshotProvider(snapshotProvider),
		WithGroupCapacityRuntimeProvider(runtimeProvider),
	)
}

// ProviderSet is the Wire provider set for all services
var ProviderSet = wire.NewSet(
	// Core services
	ProvideAuthService,
	NewPasskeyService,
	NewUserService,
	NewMCPOAuthService,
	ProvideAPIKeyService,
	ProvideAPIKeyAuthCacheInvalidator,
	ProvideAuthCacheInvalidationWorker,
	NewGroupService,
	NewCompositeRouteResolver,
	NewVirtualGroupService,
	NewAccountService,
	NewProxyService,
	ProvideProxyResolver,
	ProvideProxyPoolObservabilityService,
	NewRedeemService,
	NewPromoService,
	NewUsageService,
	NewUsageActivityService,
	NewDashboardService,
	ProvidePricingService,
	NewBillingService,
	ProvideBillingCacheService,
	NewAnnouncementService,
	NewFireFlyAdobeAuthService,
	NewFireFlyAdobeCreditsService,
	ProvideAdminService,
	ProvideGatewayService,
	ProvideOpenAIChatImageObjectStorageService,
	ProvideOpenAIGatewayService,
	ProvideOpenAIModelListService,
	ProvideGoogleModelListService,
	ProvideGoogleQuotaBucketService,
	ProvideOpenAIExcelModelListService,
	ProvideOpenAISIWCModelListService,
	ProvideImageStorageSettingService,
	NewImageUpscaleService,
	ProvideImageTaskService,
	ProvideBatchImageModelPricingResolver,
	NewBatchImagePublicService,
	NewBatchImageDownloadService,
	ProvideBatchImageCleanupService,
	ProvideBatchImageWorkerRuntime,
	wire.Bind(new(AccountRuntimeBlocker), new(*OpenAIGatewayService)),
	ProvideOAuthService,
	ProvideClaudeResetCreditService,
	ProvideOpenAIOAuthService,
	ProvideOpenAIWebOAuthAuthorizationService,
	ProvideOpenAILoginService,
	NewOpenAILoginToOAuthService,
	NewMailCodeService,
	ProvideKiroOAuthService,
	ProvideGrokOAuthService,
	wire.Bind(new(GrokOAuthTokenService), new(*GrokOAuthService)),
	ProvideGeminiOAuthService,
	ProvideGeminiCachedContentService,
	NewGeminiQuotaService,
	NewCompositeTokenCacheInvalidator,
	wire.Bind(new(TokenCacheInvalidator), new(*CompositeTokenCacheInvalidator)),
	ProvideAntigravityOAuthService,
	NewAntigravityIDEManagement,
	NewAntigravityIDEOAuthService,
	NewAntigravityIDETokenProvider,
	ProvideAntigravityIDEGatewayService,
	ProvideOAuthRefreshAPI,
	ProvideOpenAIOAuthRecoveryQueue,
	ProvideGeminiTokenProvider,
	ProvideGeminiMessagesCompatService,
	ProvideAntigravityTokenProvider,
	ProvideGrokTokenProvider,
	ProvideKiroTokenProvider,
	ProvideOpenAITokenProvider,
	ProvideOpenAIQuotaService,
	ProvideOpenAIQuotaAutoResetService,
	ProvideGrokQuotaService,
	ProvideCNProviderQuotaService,
	ProvideCNProviderBalanceService,
	ProvideCNProviderBalanceCheckService,
	ProvideClaudeTokenProvider,
	ProvideAntigravityGatewayService,
	ProvideKiroGatewayService,
	ProvideRateLimitService,
	NewKiroUsageFetcher,
	NewKiroModelFetcher,
	ProvideKiroModelService,
	NewKiroAccountFlowLimiter,
	ProvideAccountUsageService,
	NewQuotaPredictionService,
	wire.Bind(new(openAIUsageProbeMethodReader), new(*SettingService)),
	ProvideAccountTestServiceForWire,
	ProvideUpstreamBillingProbeService,
	ProvideOllamaCloudUsageService,
	ProvideOpenCodeGoUsageService,
	ProvideSettingService,
	ProvideIntelligenceStore,
	ProvideOpenAIIntelligenceService,
	NewDataManagementService,
	ProvideBackupService,
	ProvideOpsSystemLogSink,
	ProvideOpsServiceForWire,
	ProvideOpsIngressRejectAggregator,
	ProvideAuditLogService,
	ProvideOpsMetricsCollector,
	ProvideOpsAggregationService,
	ProvideOpsAlertEvaluatorService,
	ProvideOpsCleanupService,
	ProvideOpsScheduledReportService,
	NewEmailService,
	NewNotificationEmailService,
	ProvideEmailQueueService,
	NewTurnstileService,
	NewTencentCaptchaService,
	NewAliyunCaptchaService,
	NewGeeTestService,
	ProvideSubscriptionService,
	wire.Bind(new(DefaultSubscriptionAssigner), new(*SubscriptionService)),
	ProvideConcurrencyService,
	ProvideUserMessageQueueService,
	NewUsageRecordWorkerPool,
	ProvideSchedulerSnapshotService,
	NewIdentityService,
	NewCRSSyncService,
	ProvideUpdateService,
	ProvideTokenRefreshService,
	wire.Bind(new(GrokOAuthReconciler), new(*TokenRefreshService)),
	ProvideAccountExpiryService,
	ProvideOpenAICodexVersionSyncService,
	ProvideClaudeCodeVersionSyncService,
	ProvideProxyExpiryService,
	ProvideSubscriptionExpiryService,
	ProvideTimingWheelService,
	ProvideDashboardAggregationService,
	ProvideUsageCleanupService,
	ProvideDeferredService,
	ProvideAntigravityQuotaFetcher,
	NewGrokQuotaFetcher,
	NewUserAttributeService,
	NewUsageCache,
	NewTotpService,
	NewErrorPassthroughService,
	NewTLSFingerprintProfileService,
	ProvidePluginManager,
	NewDigestSessionStore,
	ProvideIdempotencyCoordinator,
	ProvideSystemOperationLockService,
	ProvideIdempotencyCleanupService,
	ProvideScheduledTestService,
	ProvideScheduledTestRunnerService,
	NewGroupCapacitySnapshotProjector,
	ProvideGroupCapacitySnapshotProvider,
	ProvideGroupCapacityRuntimeProvider,
	ProvideGroupCapacityService,
	NewChannelService,
	wire.Bind(new(ChannelCacheInvalidator), new(*ChannelService)),
	NewModelPricingResolver,
	NewModelPlazaService,
	NewContentModerationService,
	NewAffiliateService,
	ProvidePaymentConfigService,
	ProvidePaymentService,
	ProvidePaymentOrderExpiryService,
	ProvideBalanceNotifyService,
	ProvideChannelMonitorService,
	ProvideChannelMonitorRunner,
	NewChannelMonitorQuotaFetcher,
	ProvideChannelMonitorV2Service,
	ProvideChannelMonitorV2Aggregator,
	NewChannelMonitorRequestTemplateService,
	ProvideUserPlatformQuotaUsageFlusher,
	NewUsageBillingLaneCombiner,
	ProvideUsageBillingRepository,
)

// ProvideUsageBillingRepository 以按用户合并结算的通道作为各服务使用的计费仓储。
func ProvideUsageBillingRepository(lanes *UsageBillingLaneCombiner) UsageBillingRepository {
	return lanes
}

// ProvideUserPlatformQuotaUsageFlusher 创建并启动 UserPlatformQuotaUsageFlusher。
func ProvideUserPlatformQuotaUsageFlusher(cfg *config.Config, cache BillingCache, quotaRepo UserPlatformQuotaRepository, tw *TimingWheelService) *UserPlatformQuotaUsageFlusher {
	svc := NewUserPlatformQuotaUsageFlusher(cfg, cache, quotaRepo, tw)
	svc.Start()
	return svc
}

// ProvidePaymentConfigService wraps NewPaymentConfigService to accept the named
// payment.EncryptionKey type instead of raw []byte, avoiding Wire ambiguity.
func ProvidePaymentConfigService(entClient *dbent.Client, settingRepo SettingRepository, key payment.EncryptionKey, groupRepo GroupRepository, subscriptions *SubscriptionService, authInvalidator APIKeyAuthCacheInvalidator) *PaymentConfigService {
	svc := NewPaymentConfigService(entClient, settingRepo, []byte(key), groupRepo)
	if subscriptions != nil {
		svc.subscriptionInvalidator = subscriptions
	}
	svc.authCacheInvalidator = authInvalidator
	return svc
}

// ProvideBalanceNotifyService creates BalanceNotifyService
func ProvideBalanceNotifyService(emailService *EmailService, settingRepo SettingRepository, accountRepo AccountRepository, notificationEmailService *NotificationEmailService) *BalanceNotifyService {
	svc := NewBalanceNotifyService(emailService, settingRepo, accountRepo)
	svc.SetNotificationEmailService(notificationEmailService)
	return svc
}

// ProvidePaymentService creates PaymentService and attaches notification email delivery.
func ProvidePaymentService(entClient *dbent.Client, registry *payment.Registry, loadBalancer payment.LoadBalancer, redeemService *RedeemService, subscriptionSvc *SubscriptionService, configService *PaymentConfigService, userRepo UserRepository, groupRepo GroupRepository, affiliateService *AffiliateService, notificationEmailService *NotificationEmailService) *PaymentService {
	svc := NewPaymentService(entClient, registry, loadBalancer, redeemService, subscriptionSvc, configService, userRepo, groupRepo, affiliateService)
	svc.SetNotificationEmailService(notificationEmailService)
	return svc
}

// ProvidePaymentOrderExpiryService creates and starts PaymentOrderExpiryService.
func ProvidePaymentOrderExpiryService(paymentSvc *PaymentService, lockCache LeaderLockCache, db *sql.DB) *PaymentOrderExpiryService {
	svc := NewPaymentOrderExpiryService(paymentSvc, 60*time.Second)
	svc.SetLeaderLock(lockCache, db)
	svc.Start()
	return svc
}

// ProvideChannelMonitorService 创建渠道监控服务（CRUD + RunCheck + 用户视图聚合）。
// 加密器复用 wire 中已注入的 SecretEncryptor（AES-256-GCM）。
// settingService gates RunCheck via channel_monitor_enabled + channel_monitor_mode.
func ProvideChannelMonitorService(
	repo ChannelMonitorRepository,
	encryptor SecretEncryptor,
	settingService *SettingService,
) *ChannelMonitorService {
	svc := NewChannelMonitorService(repo, encryptor)
	svc.SetRuntimeReader(settingService)
	return svc
}

// ProvideChannelMonitorRunner 创建并启动渠道监控调度器。
// 通过 SetScheduler 注入回 service 后再 Start，确保启动时加载所有 enabled monitor，
// 后续 CRUD 也能即时同步任务表。Runner.Stop 由 cleanup function 调用。
// settingService 用于 runner 每次 fire 读取功能开关。
// quotaFetcher（账号侧用量聚合）也在此注入：accountUsage/CN 服务在 wire 图中
// 晚于 channelMonitorService 构造，走 setter 注入避免调整既有构造顺序。
func ProvideChannelMonitorRunner(
	svc *ChannelMonitorService,
	settingService *SettingService,
	quotaFetcher *ChannelMonitorQuotaFetcher,
) *ChannelMonitorRunner {
	r := NewChannelMonitorRunner(svc, settingService)
	if svc != nil {
		// Ensure runtime reader is set even if ProvideChannelMonitorService
		// was constructed without settings (tests / alternate providers).
		svc.SetRuntimeReader(settingService)
		svc.SetScheduler(r)
		svc.SetQuotaFetcher(quotaFetcher)
	}
	r.Start()
	return r
}

// ProvideChannelMonitorV2Service wires settings for user-facing privacy flags
// (e.g. hide RPM/TPM throughput).
func ProvideChannelMonitorV2Service(repo ChannelMonitorV2Repository, settingService *SettingService) *ChannelMonitorV2Service {
	svc := NewChannelMonitorV2Service(repo)
	svc.SetRuntimeReader(settingService)
	return svc
}

// ProvideChannelMonitorV2Aggregator starts the passive minute-rollup worker.
// Aggregation only runs when channel_monitor_enabled=true and mode=v2 (and V2 config enabled).
// Set CHANNEL_MONITOR_V2_DISABLE_AGGREGATOR=1 to skip Start (local demo with seeded facts).
func ProvideChannelMonitorV2Aggregator(repo ChannelMonitorV2Repository, db *sql.DB, settingService *SettingService) *ChannelMonitorV2Aggregator {
	aggregator := NewChannelMonitorV2Aggregator(repo, db, settingService)
	if os.Getenv("CHANNEL_MONITOR_V2_DISABLE_AGGREGATOR") == "1" {
		return aggregator
	}
	aggregator.Start()
	return aggregator
}

// ProvideClaudeResetCreditService wires the Claude reset query and, with the
// idempotency store and Redis leases, manual redemption.
func ProvideClaudeResetCreditService(accounts AccountRepository, tokens *ClaudeTokenProvider, proxies ProxyRepository, settings *SettingService, idem *IdempotencyCoordinator, locks LeaderLockCache, predictions *QuotaPredictionService) *ClaudeResetCreditService {
	s := NewClaudeResetCreditService(accounts, tokens, proxies, settings, predictions)
	s.ConfigureRedemption(idem, locks)
	return s
}
