package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestExcelAccountStateProductionWire(t *testing.T) {
	generated, err := os.ReadFile("wire_gen.go")
	require.NoError(t, err)
	source := string(generated)
	require.Contains(t, source, "rateLimitService := service.ProvideRateLimitService(accountRepository,")
	require.Contains(t, source, "ollamaCloudUsageService, openAIOAuthRecoveryQueue)")
	require.Regexp(t, `adminService := service\.ProvideAdminService\([^\n]*fireFlyAdobeAuthService, antigravityIDEManagement\)`, source)
	require.NotContains(t, source, "ExcelQuotaStore")
	require.NotContains(t, source, "excelQuotaStore")
}

func TestLMDetectorProductionWire(t *testing.T) {
	generated, err := os.ReadFile("wire_gen.go")
	require.NoError(t, err)
	source := string(generated)
	require.Contains(t, source, "intelligenceStore := service.ProvideIntelligenceStore(redisClient)")
	require.Contains(t, source, "configConfig, intelligenceStore)")
	require.Contains(t, source, "openAIIntelligenceService := service.ProvideOpenAIIntelligenceService(settingService, intelligenceStore, accountTestService, accountRepository, openAIGatewayService, configConfig)")
	require.Regexp(t, `adminHandlers := handler\.ProvideAdminHandlers\([^\n]*settingService, intelligenceStore, openAIIntelligenceService, antigravityIDEOAuthService, antigravityIDETokenProvider\)`, source)
	require.Contains(t, source, "proxyResolver, openAIIntelligenceService, store)")
	require.Contains(t, source, "intelligence.Stop()")
	provider, err := os.ReadFile("../../internal/service/wire.go")
	require.NoError(t, err)
	require.Contains(t, string(provider), "store.initLMDetector(cfg.LMDetector.DataDir)")
	require.Contains(t, string(provider), "settings.SetOnUpdateCallback(svc.NotifyConfigChanged)")
	require.Contains(t, string(provider), "svc.Start()")
}

func TestProvideServiceBuildInfo(t *testing.T) {
	in := handler.BuildInfo{
		Version:   "v-test",
		BuildType: "release",
	}
	out := provideServiceBuildInfo(in)
	require.Equal(t, in.Version, out.Version)
	require.Equal(t, in.BuildType, out.BuildType)
}

func TestExcelDashboardUnavailableDataDirectoryKeepsStartupOptional(t *testing.T) {
	invalidDataDir := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(invalidDataDir, nil, 0o600))
	t.Setenv("DATA_DIR", invalidDataDir)
	require.Nil(t, provideExcelDashboard())
}

func TestProvideCleanup_WithMinimalDependencies_NoPanic(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	excelDashboard := provideExcelDashboard()
	require.NotNil(t, excelDashboard)
	t.Cleanup(func() { require.NoError(t, excelDashboard.Close()) })
	require.FileExists(t, filepath.Join(dataDir, "excel-dashboard", "index.sqlite"))

	cfg := &config.Config{LMDetector: config.LMDetectorConfig{DataDir: t.TempDir()}}
	settings := service.NewSettingService(nil, cfg)
	store := service.ProvideIntelligenceStore(nil)
	settings.SetIntelligenceStore(store)
	intelligenceSvc := service.ProvideOpenAIIntelligenceService(settings, store, nil, nil, nil, cfg)
	t.Cleanup(intelligenceSvc.Stop)

	oauthSvc := service.NewOAuthService(nil, nil)
	openAIOAuthSvc := service.NewOpenAIOAuthService(nil, nil)
	geminiOAuthSvc := service.NewGeminiOAuthService(nil, nil, nil, nil, cfg)
	antigravityOAuthSvc := service.NewAntigravityOAuthService(nil)
	kiroOAuthSvc := service.NewKiroOAuthService(nil)
	proxyResolver := service.NewProxyResolver(nil)
	grokOAuthSvc := service.NewGrokOAuthService(nil, nil, proxyResolver)

	tokenRefreshSvc := service.NewTokenRefreshService(
		nil,
		oauthSvc,
		openAIOAuthSvc,
		geminiOAuthSvc,
		antigravityOAuthSvc,
		kiroOAuthSvc,
		nil,
		nil,
		cfg,
		nil,
		grokOAuthSvc,
		proxyResolver,
	)
	accountExpirySvc := service.NewAccountExpiryService(nil, time.Second)
	codexVersionSyncSvc := service.NewOpenAICodexVersionSyncService(nil, nil, nil, time.Second)
	proxyExpirySvc := service.NewProxyExpiryService(nil, time.Second)
	subscriptionExpirySvc := service.NewSubscriptionExpiryService(nil, time.Second)
	pricingSvc := service.NewPricingService(cfg, nil)
	emailQueueSvc := service.NewEmailQueueService(nil, 1)
	billingCacheSvc := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	idempotencyCleanupSvc := service.NewIdempotencyCleanupService(nil, cfg)
	schedulerSnapshotSvc := service.NewSchedulerSnapshotService(nil, nil, nil, nil, cfg)
	opsSystemLogSinkSvc := service.NewOpsSystemLogSink(nil)

	cleanup := provideCleanup(
		nil, // entClient
		nil, // redis
		&service.OpsMetricsCollector{},
		&service.OpsAggregationService{},
		&service.OpsAlertEvaluatorService{},
		&service.OpsCleanupService{},
		&service.OpsScheduledReportService{},
		opsSystemLogSinkSvc,
		nil, // opsService
		nil, // opsIngressRejectAggregator
		nil, // apiKeyService
		nil, // authCacheInvalidationWorker
		schedulerSnapshotSvc,
		nil, // openAIOAuthRecoveryQueue
		tokenRefreshSvc,
		accountExpirySvc,
		nil, // cnProviderBalanceCheck
		codexVersionSyncSvc,
		nil, // claudeCodeVersionSync
		proxyExpirySvc,
		subscriptionExpirySvc,
		&service.UsageCleanupService{},
		idempotencyCleanupSvc,
		service.NewGeminiCachedContentService(nil, nil, cfg),
		&service.BatchImageCleanupService{},
		nil, // batchImageWorker
		pricingSvc,
		emailQueueSvc,
		billingCacheSvc,
		&service.UsageRecordWorkerPool{},
		nil, // usageBillingLanes
		service.ProvideBalanceNotifyService(nil, nil, nil, nil),
		service.NewDigestSessionStore(),
		&service.SubscriptionService{},
		oauthSvc,
		openAIOAuthSvc,
		geminiOAuthSvc,
		antigravityOAuthSvc,
		grokOAuthSvc,
		nil,           // openAIGateway
		nil,           // scheduledTestRunner
		nil,           // backupSvc
		nil,           // paymentOrderExpiry
		nil,           // channelMonitorRunner
		nil,           // channelMonitorV2Aggregator
		nil,           // quotaFlusher
		nil,           // upstreamBillingProbe
		nil,           // ollamaCloudUsage
		nil,           // opencodeGoUsage
		nil,           // auditLog
		nil,           // openAIAutoReset
		nil,           // promptAudit
		nil,           // pluginManager
		proxyResolver, // proxy pool worker/cleanup
		intelligenceSvc,
		excelDashboard,
	)

	require.NotPanics(t, cleanup)
	_, err := excelDashboard.List(t.Context(), false, "", 1, 10)
	require.Error(t, err)
	stopped := make(chan struct{})
	go func() {
		intelligenceSvc.Stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("LM Detector probe lifecycle did not finish during cleanup")
	}
}

func TestWireGen_ProxyAwareProvidersStayWired(t *testing.T) {
	sourceBytes, err := os.ReadFile("wire_gen.go")
	require.NoError(t, err)
	source := string(sourceBytes)

	for _, expected := range []string{
		"claudeCodeVersionSyncService := service.ProvideClaudeCodeVersionSyncService(settingRepository, settingService, gitHubReleaseClient)",
		"openCodeGoUsageService := service.ProvideOpenCodeGoUsageService(accountRepository, httpUpstream, settingService, leaderLockCache, db)",
		"proxyPoolSelectionStore := repository.NewProxyPoolSelectionStore(redisClient)",
		"proxyPoolMemberObservabilityCache := repository.NewProxyPoolMemberObservabilityCache(redisClient)",
		"proxyLatencyCache := repository.NewProxyLatencyCache(redisClient)",
		"proxyResolver := service.ProvideProxyResolver(proxyPoolMemberRepository, proxyRepository, proxyPoolAssignmentCache, proxyPoolSelectionStore, proxyPoolMemberObservabilityCache)",
		"proxyPoolObservabilityService := service.ProvideProxyPoolObservabilityService(proxyRepository, proxyPoolMemberRepository, proxyResolver, proxyExitInfoProber, proxyPoolMemberQualityCache, proxyPoolMemberObservabilityCache)",
		"oAuthService := service.ProvideOAuthService(proxyRepository, claudeOAuthClient, proxyResolver)",
		"grokOAuthService := service.ProvideGrokOAuthService(proxyRepository, grokOAuthClient, configConfig, redisClient, proxyResolver)",
		"kiroOAuthService := service.ProvideKiroOAuthService(proxyRepository, proxyResolver)",
		"geminiOAuthService := service.ProvideGeminiOAuthService(proxyRepository, geminiOAuthClient, geminiCliCodeAssistClient, driveClient, configConfig, proxyResolver)",
		"antigravityOAuthService := service.ProvideAntigravityOAuthService(proxyRepository, proxyResolver)",
		"grokQuotaService := service.ProvideGrokQuotaService(accountRepository, proxyRepository, grokTokenProvider, httpUpstream, configConfig, usageLogRepository, settingService, proxyResolver)",
		"quotaPredictionCache := repository.NewQuotaPredictionCache(redisClient)",
		"quotaPredictionService := service.NewQuotaPredictionService(quotaPredictionCache, usageLogRepository)",
		"openAIQuotaService := service.ProvideOpenAIQuotaService(accountRepository, proxyRepository, openAITokenProvider, privacyClientFactory, openAIReferralClient, proxyResolver, quotaPredictionService)",
		"backupService := service.ProvideBackupService(settingRepository, configConfig, secretEncryptor, backupObjectStoreFactory, dbDumper, leaderLockCache, db, proxyRepository, proxyResolver)",
		"v := provideCleanup(client, redisClient, opsMetricsCollector, opsAggregationService, opsAlertEvaluatorService, opsCleanupService, opsScheduledReportService, opsSystemLogSink, opsService, opsIngressRejectAggregator, apiKeyService, authCacheInvalidationWorker, schedulerSnapshotService, openAIOAuthRecoveryQueue, tokenRefreshService, accountExpiryService, cnProviderBalanceCheckService, openAICodexVersionSyncService, claudeCodeVersionSyncService, proxyExpiryService, subscriptionExpiryService, usageCleanupService, idempotencyCleanupService, geminiCachedContentService, batchImageCleanupService, batchImageWorkerRuntime, pricingService, emailQueueService, billingCacheService, usageRecordWorkerPool, usageBillingLaneCombiner, balanceNotifyService, digestSessionStore, subscriptionService, oAuthService, openAIOAuthService, geminiOAuthService, antigravityOAuthService, grokOAuthService, openAIGatewayService, scheduledTestRunnerService, backupService, paymentOrderExpiryService, channelMonitorRunner, channelMonitorV2Aggregator, userPlatformQuotaUsageFlusher, upstreamBillingProbeService, ollamaCloudUsageService, openCodeGoUsageService, auditLogService, openAIQuotaAutoResetService, promptService, pluginManager, proxyResolver, openAIIntelligenceService, store)",
	} {
		require.Contains(t, source, expected)
	}

	require.NotContains(t, source, "service.NewProxyResolver(proxyPoolMemberRepository)")
	require.NotContains(t, source, "openAIQuotaService := service.ProvideOpenAIQuotaService(accountRepository, proxyRepository, openAITokenProvider, privacyClientFactory, openAIGatewayService, proxyResolver)")
}
