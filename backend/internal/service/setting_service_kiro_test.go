package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/stretchr/testify/require"
)

// kiroTestSettingRepo is a minimal in-memory SettingRepository for Kiro setting tests.
type kiroTestSettingRepo struct {
	data             map[string]string
	getMultipleCalls atomic.Int64
	getMultipleErr   error
	getMultipleHook  func(context.Context)
}

func newKiroTestSettingRepo() *kiroTestSettingRepo {
	return &kiroTestSettingRepo{data: make(map[string]string)}
}

func (r *kiroTestSettingRepo) Get(_ context.Context, key string) (*Setting, error) {
	v, ok := r.data[key]
	if !ok {
		return nil, ErrSettingNotFound
	}
	return &Setting{Key: key, Value: v}, nil
}

func (r *kiroTestSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	v, ok := r.data[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return v, nil
}

func (r *kiroTestSettingRepo) Set(_ context.Context, key, value string) error {
	r.data[key] = value
	return nil
}

func (r *kiroTestSettingRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	r.getMultipleCalls.Add(1)
	if r.getMultipleHook != nil {
		r.getMultipleHook(ctx)
	}
	if r.getMultipleErr != nil {
		return nil, r.getMultipleErr
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.data[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *kiroTestSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	for k, v := range settings {
		r.data[k] = v
	}
	return nil
}

func (r *kiroTestSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	out := make(map[string]string, len(r.data))
	for k, v := range r.data {
		out[k] = v
	}
	return out, nil
}

func (r *kiroTestSettingRepo) Delete(_ context.Context, key string) error {
	delete(r.data, key)
	return nil
}

func newKiroTestSettingService(repo *kiroTestSettingRepo) *SettingService {
	return &SettingService{settingRepo: repo, kiroSettings: newKiroSettingsState()}
}

func TestKiroSettings_DefaultValues(t *testing.T) {
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	settings, err := svc.GetKiroSettings(context.Background())
	require.NoError(t, err)
	require.InDelta(t, 0.04, settings.CreditUSDRate, 1e-9)
	require.Equal(t, "us-east-1", settings.DefaultRegion)
	require.Equal(t, "", settings.DefaultProfileARN)
	require.Equal(t, domain.DefaultKiroFreeModelIDs, settings.FreeModelIDs)
	require.Equal(t, []string{
		"auto",
		"claude-opus-4.7",
		"claude-opus-4.6",
		"claude-sonnet-4.6",
		"claude-opus-4.5",
		"claude-sonnet-4.5",
		"claude-sonnet-4",
		"claude-haiku-4.5",
		"deepseek-3.2",
		"minimax-m2.5",
		"minimax-m2.1",
		"glm-5",
		"qwen3-coder-next",
	}, settings.PaidModelIDs)
	require.Equal(t, defaultKiroContextWindow, settings.DefaultContextWindow)
	require.Equal(t, 0, settings.AccountRequestIntervalSeconds)
	require.Equal(t, 30, settings.AccountQueueTimeoutSeconds)
	require.Equal(t, 100, settings.AccountQueueMaxSize)
	require.Equal(t, defaultKiroModelContextWindows(), settings.ModelContextWindows)
	require.Equal(t, 1_000_000, settings.ModelContextWindows["claude-opus-4.7"])
	require.Equal(t, 1_000_000, settings.ModelContextWindows["claude-opus-4.6"])
	require.Equal(t, 1_000_000, settings.ModelContextWindows["claude-sonnet-4.6"])
	require.Equal(t, defaultKiroContextWindow, settings.ModelContextWindows["auto"])
	require.False(t, settings.KeepHistoryImagesEnabled)
	require.False(t, settings.ManyImageDownscaleEnabled)
}

func TestKiroSettings_RoundTrip(t *testing.T) {
	repo := newKiroTestSettingRepo()
	svc := newKiroTestSettingService(repo)
	ctx := context.Background()

	err := svc.UpdateKiroSettings(ctx, &KiroSystemSettings{
		CreditUSDRate:                 0.08,
		DefaultRegion:                 "eu-west-1",
		DefaultProfileARN:             "arn:aws:codewhisperer:eu-west-1:123456789012:profile/test",
		FreeModelIDs:                  []string{" free-a ", "", "free-a", "free-b"},
		PaidModelIDs:                  []string{"paid-a", " paid-b ", "paid-a"},
		DefaultContextWindow:          1_000_000,
		AccountRequestIntervalSeconds: 12,
		AccountQueueTimeoutSeconds:    45,
		AccountQueueMaxSize:           250,
		ModelContextWindows:           map[string]int{" gpt-5.4 ": 1_000_000, "claude-sonnet-4.6": 200_000},
		KeepHistoryImagesEnabled:      true,
		ManyImageDownscaleEnabled:     true,
	})
	require.NoError(t, err)

	settings, err := svc.GetKiroSettings(ctx)
	require.NoError(t, err)
	require.InDelta(t, 0.08, settings.CreditUSDRate, 1e-9)
	require.Equal(t, "eu-west-1", settings.DefaultRegion)
	require.Equal(t, "arn:aws:codewhisperer:eu-west-1:123456789012:profile/test", settings.DefaultProfileARN)
	require.Equal(t, []string{"free-a", "free-b"}, settings.FreeModelIDs)
	require.Equal(t, []string{"paid-a", "paid-b"}, settings.PaidModelIDs)
	require.Equal(t, 1_000_000, settings.DefaultContextWindow)
	require.Equal(t, 12, settings.AccountRequestIntervalSeconds)
	require.Equal(t, 45, settings.AccountQueueTimeoutSeconds)
	require.Equal(t, 250, settings.AccountQueueMaxSize)
	require.Equal(t, map[string]int{"gpt-5.4": 1_000_000, "claude-sonnet-4.6": 200_000}, settings.ModelContextWindows)
	require.True(t, settings.KeepHistoryImagesEnabled)
	require.True(t, settings.ManyImageDownscaleEnabled)
	require.Equal(t, "true", repo.data[SettingKeyKiroKeepHistoryImagesEnabled])
	require.Equal(t, "true", repo.data[SettingKeyKiroManyImageDownscaleEnabled])
}

func TestKiroSettings_ValidationRejectsInvalidAccountQueueSettings(t *testing.T) {
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	ctx := context.Background()

	base := func() *KiroSystemSettings {
		return &KiroSystemSettings{
			CreditUSDRate:                 0.08,
			DefaultRegion:                 "us-east-1",
			FreeModelIDs:                  []string{"free"},
			PaidModelIDs:                  []string{"paid"},
			DefaultContextWindow:          defaultKiroContextWindow,
			ModelContextWindows:           map[string]int{"paid": defaultKiroContextWindow},
			AccountQueueTimeoutSeconds:    30,
			AccountQueueMaxSize:           100,
			AccountRequestIntervalSeconds: 0,
		}
	}

	settings := base()
	settings.AccountRequestIntervalSeconds = -1
	require.ErrorContains(t, svc.UpdateKiroSettings(ctx, settings), "account_request_interval_seconds")

	settings = base()
	settings.AccountRequestIntervalSeconds = 86401
	require.ErrorContains(t, svc.UpdateKiroSettings(ctx, settings), "account_request_interval_seconds")

	settings = base()
	settings.AccountQueueTimeoutSeconds = 0
	require.ErrorContains(t, svc.UpdateKiroSettings(ctx, settings), "account_queue_timeout_seconds")

	settings = base()
	settings.AccountQueueTimeoutSeconds = 3601
	require.ErrorContains(t, svc.UpdateKiroSettings(ctx, settings), "account_queue_timeout_seconds")

	settings = base()
	settings.AccountQueueMaxSize = -1
	require.ErrorContains(t, svc.UpdateKiroSettings(ctx, settings), "account_queue_max_size")

	settings = base()
	settings.AccountQueueMaxSize = 10001
	require.ErrorContains(t, svc.UpdateKiroSettings(ctx, settings), "account_queue_max_size")
}

func TestKiroSettings_ValidationRejectsInvalidRate(t *testing.T) {
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	ctx := context.Background()

	tests := []struct {
		name string
		rate float64
	}{
		{"zero", 0},
		{"negative", -0.5},
		{"too_large", 100},
		{"exactly_100", 100.0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := svc.UpdateKiroSettings(ctx, &KiroSystemSettings{
				CreditUSDRate: tt.rate,
				DefaultRegion: "us-east-1",
				FreeModelIDs:  []string{"free"},
				PaidModelIDs:  []string{"paid"},
			})
			require.Error(t, err)
			require.Contains(t, err.Error(), "credit_usd_rate")
		})
	}
}

func TestKiroSettings_ValidationRejectsEmptyModelLists(t *testing.T) {
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	ctx := context.Background()
	err := svc.UpdateKiroSettings(ctx, &KiroSystemSettings{CreditUSDRate: 0.08, DefaultRegion: "us-east-1", FreeModelIDs: []string{" "}, PaidModelIDs: []string{"paid"}})
	require.Error(t, err)
	require.Contains(t, err.Error(), "free_model_ids")
	err = svc.UpdateKiroSettings(ctx, &KiroSystemSettings{CreditUSDRate: 0.08, DefaultRegion: "us-east-1", FreeModelIDs: []string{"free"}, PaidModelIDs: []string{""}})
	require.Error(t, err)
	require.Contains(t, err.Error(), "paid_model_ids")
}

func TestKiroSettings_ModelIDsForAccountAndSupportsMappedModel(t *testing.T) {
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	ctx := context.Background()
	require.NoError(t, svc.UpdateKiroSettings(ctx, &KiroSystemSettings{
		CreditUSDRate: 0.08,
		DefaultRegion: "us-east-1",
		FreeModelIDs:  []string{"free-upstream"},
		PaidModelIDs:  []string{"paid-request"},
	}))
	free := &Account{Platform: PlatformKiro, Extra: map[string]any{"kiro_subscription_title": "KIRO FREE"}, Credentials: map[string]any{"model_mapping": map[string]any{"free-alias": "free-upstream"}}}
	paid := &Account{Platform: PlatformKiro, Extra: map[string]any{"kiro_subscription_title": "KIRO POWER"}, Credentials: map[string]any{"model_mapping": map[string]any{"paid-alias": "paid-upstream"}}}
	require.Equal(t, []string{"free-upstream"}, svc.KiroModelIDsForAccount(ctx, free))
	require.Equal(t, []string{"paid-request", "free-upstream"}, svc.KiroModelIDsForAccount(ctx, paid))
	require.True(t, svc.KiroAccountSupportsModel(ctx, free, "free-alias", "free-upstream"))
	require.False(t, svc.KiroAccountSupportsModel(ctx, free, "paid-request", "paid-request"))
	require.False(t, svc.KiroAccountSupportsModel(ctx, paid, "free-alias", "free-upstream"), "explicit mapping must own the requested alias")
	require.False(t, svc.KiroAccountSupportsModel(ctx, paid, "paid-alias", "paid-upstream"))
	require.False(t, svc.KiroAccountSupportsModel(ctx, paid, "paid-request", "paid-upstream"))
}

func TestKiroResolveSupportedModel_SubscriptionCatalogAndExplicitMapping(t *testing.T) {
	settings := &KiroSystemSettings{FreeModelIDs: []string{"free-new"}, PaidModelIDs: []string{"claude-sonnet-5.5", "paid-other"}}
	for _, tt := range []struct {
		name      string
		account   *Account
		requested string
		mapped    string
		supported bool
	}{
		{"nil account", nil, "claude-sonnet-5.5", "", false},
		{"other platform", &Account{Platform: PlatformAnthropic}, "claude-sonnet-5.5", "", false},
		{"nil credentials", &Account{Platform: PlatformKiro}, "claude-sonnet-5.5", "claude-sonnet-5.5", true},
		{"empty mapping", &Account{Platform: PlatformKiro, Credentials: map[string]any{"model_mapping": map[string]any{}}}, "claude-sonnet-5.5", "claude-sonnet-5.5", true},
		{"normalized request", &Account{Platform: PlatformKiro}, " claude-sonnet-5.5 ", "claude-sonnet-5.5", true},
		{"legacy dashed spelling", &Account{Platform: PlatformKiro}, "claude-sonnet-5-5", "claude-sonnet-5-5", false},
		{"paid includes free", &Account{Platform: PlatformKiro}, "free-new", "free-new", true},
		{"free excludes paid", &Account{Platform: PlatformKiro, Extra: map[string]any{"kiro_subscription_title": "KIRO FREE"}}, "claude-sonnet-5.5", "claude-sonnet-5.5", false},
		{"empty request", &Account{Platform: PlatformKiro, Credentials: map[string]any{"model_mapping": map[string]any{"alias": "missing"}}}, " ", "", true},
		{"exact alias", &Account{Platform: PlatformKiro, Credentials: map[string]any{"model_mapping": map[string]any{"alias": "claude-sonnet-5.5"}}}, "alias", "claude-sonnet-5.5", true},
		{"normalized alias", &Account{Platform: PlatformKiro, Credentials: map[string]any{"model_mapping": map[string]any{"alias": "claude-sonnet-5.5"}}}, " alias ", "claude-sonnet-5.5", true},
		{"normalized mapping target", &Account{Platform: PlatformKiro, Credentials: map[string]any{"model_mapping": map[string]any{"alias": " claude-sonnet-5.5 "}}}, "alias", "claude-sonnet-5.5", true},
		{"wildcard alias", &Account{Platform: PlatformKiro, Credentials: map[string]any{"model_mapping": map[string]any{"alias-*": "claude-sonnet-5.5", "alias-special-*": "paid-other"}}}, "alias-special-x", "paid-other", true},
		{"exact precedes wildcard", &Account{Platform: PlatformKiro, Credentials: map[string]any{"model_mapping": map[string]any{"alias-*": "paid-other", "alias-exact": "claude-sonnet-5.5"}}}, "alias-exact", "claude-sonnet-5.5", true},
		{"typed mapping", &Account{Platform: PlatformKiro, Credentials: map[string]any{"model_mapping": map[string]string{"alias": "claude-sonnet-5.5"}}}, "alias", "claude-sonnet-5.5", true},
		{"mapping miss rejects catalog ID", &Account{Platform: PlatformKiro, Credentials: map[string]any{"model_mapping": map[string]any{"alias": "claude-sonnet-5.5"}}}, "claude-sonnet-5.5", "claude-sonnet-5.5", false},
		{"mapping target outside catalog", &Account{Platform: PlatformKiro, Credentials: map[string]any{"model_mapping": map[string]any{"alias": "missing"}}}, "alias", "missing", false},
		{"free alias cannot bypass subscription", &Account{Platform: PlatformKiro, Extra: map[string]any{"kiro_subscription_title": "KIRO FREE"}, Credentials: map[string]any{"model_mapping": map[string]any{"free-new": "claude-sonnet-5.5"}}}, "free-new", "claude-sonnet-5.5", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mapped, supported := KiroResolveSupportedModel(settings, tt.account, tt.requested)
			require.Equal(t, tt.mapped, mapped)
			require.Equal(t, tt.supported, supported)
		})
	}
}

type kiroFailingModelSettingRepo struct{ SettingRepository }

func (kiroFailingModelSettingRepo) GetMultiple(context.Context, []string) (map[string]string, error) {
	return nil, ErrSettingNotFound
}

func TestKiroResolveSupportedModel_DefaultSettingsFallback(t *testing.T) {
	for _, settings := range []*SettingService{nil, {settingRepo: kiroFailingModelSettingRepo{}}} {
		account := &Account{Platform: PlatformKiro}
		mapped, supported := settings.KiroResolveSupportedModel(context.Background(), account, "claude-sonnet-4.6")
		require.True(t, supported)
		require.Equal(t, "claude-sonnet-4.6", mapped)
		_, supported = settings.KiroResolveSupportedModel(context.Background(), account, "claude-sonnet-5.5")
		require.False(t, supported)
	}
}

func TestKiroSettings_GetKiroCreditUSDRate_DefaultWhenNotSet(t *testing.T) {
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	rate := svc.GetKiroCreditUSDRate(context.Background())
	require.InDelta(t, 0.04, rate, 1e-9)
}

func TestKiroSettings_GetKiroCreditUSDRate_ReadsPersistedValue(t *testing.T) {
	repo := newKiroTestSettingRepo()
	svc := newKiroTestSettingService(repo)
	ctx := context.Background()

	err := svc.UpdateKiroSettings(ctx, &KiroSystemSettings{
		CreditUSDRate: 0.10,
		DefaultRegion: "us-east-1",
		FreeModelIDs:  []string{"free"},
		PaidModelIDs:  []string{"paid"},
	})
	require.NoError(t, err)

	// 清除缓存（模拟 TTL 过期）
	if state := svc.kiroState(); state != nil {
		state.settingsCache.Store((*cachedKiroSettings)(nil))
	}

	rate := svc.GetKiroCreditUSDRate(ctx)
	require.InDelta(t, 0.10, rate, 1e-9)
}

func TestKiroSettings_CreditRateCacheIsolatedPerSettingService(t *testing.T) {
	ctx := context.Background()

	repoA := newKiroTestSettingRepo()
	svcA := newKiroTestSettingService(repoA)
	require.NoError(t, svcA.UpdateKiroSettings(ctx, &KiroSystemSettings{CreditUSDRate: 0.11, DefaultRegion: "us-east-1", FreeModelIDs: []string{"free"}, PaidModelIDs: []string{"paid"}}))

	repoB := newKiroTestSettingRepo()
	svcB := newKiroTestSettingService(repoB)
	require.NoError(t, svcB.UpdateKiroSettings(ctx, &KiroSystemSettings{CreditUSDRate: 0.22, DefaultRegion: "us-east-1", FreeModelIDs: []string{"free"}, PaidModelIDs: []string{"paid"}}))

	require.InDelta(t, 0.11, svcA.GetKiroCreditUSDRate(ctx), 1e-9)
	require.InDelta(t, 0.22, svcB.GetKiroCreditUSDRate(ctx), 1e-9)
}

func TestKiroSettings_CacheSharedAcrossHotPaths(t *testing.T) {
	ctx := context.Background()
	repo := newKiroTestSettingRepo()
	svc := newKiroTestSettingService(repo)
	settings := defaultKiroSystemSettings()
	settings.CreditUSDRate = 0.12
	settings.DefaultRegion = "eu-west-1"
	settings.FreeModelIDs = []string{"free-a", "free-b"}
	settings.PaidModelIDs = []string{"paid-a", "paid-b"}
	settings.ModelContextWindows = map[string]int{"paid-a": 800_000}
	settings.KeepHistoryImagesEnabled = true
	settings.ManyImageDownscaleEnabled = true
	require.NoError(t, svc.UpdateKiroSettings(ctx, settings))
	gateway := &KiroGatewayService{settingService: svc}
	accounts := []*Account{
		{ID: 1, Platform: PlatformKiro, Extra: map[string]any{"kiro_subscription_title": "KIRO FREE"}},
		{ID: 2, Platform: PlatformKiro},
		{ID: 3, Platform: PlatformKiro},
	}

	for range 3 {
		for _, account := range accounts {
			ids := []string{"paid-a", "paid-b", "free-a", "free-b"}
			if kiroAccountHasFreeSubscription(account) {
				ids = []string{"free-a", "free-b"}
			}
			for _, model := range ids {
				mapped, supported := svc.KiroResolveSupportedModel(ctx, account, model)
				require.True(t, supported)
				require.Equal(t, model, mapped)
			}
			returnedIDs := svc.KiroModelIDsForAccount(ctx, account)
			require.Equal(t, ids, returnedIDs)
			returnedIDs[0] = "caller-owned"
			require.InDelta(t, 0.12, svc.GetKiroCreditUSDRate(ctx), 1e-9)
			require.Equal(t, "eu-west-1", gateway.buildKiroRequestOptions(ctx, account).Region)
		}
		options := gateway.kiroTranslateOptions(ctx)
		require.True(t, options.KeepHistoryImages)
		require.True(t, options.DownscaleManyImages)
		require.Equal(t, 800_000, gateway.resolveKiroContextWindow(ctx, "paid-a", "paid-a").Window)
	}

	require.Equal(t, settings, svc.kiroSettingsCached(ctx))
	require.Equal(t, int64(1), repo.getMultipleCalls.Load())
}

func TestKiroSettings_CacheInvalidatedByUpdate(t *testing.T) {
	ctx := context.Background()
	repo := newKiroTestSettingRepo()
	svc := newKiroTestSettingService(repo)
	settings := defaultKiroSystemSettings()
	settings.PaidModelIDs = []string{"paid-old"}
	require.NoError(t, svc.UpdateKiroSettings(ctx, settings))
	cached := svc.kiroSettingsCached(ctx)
	require.Equal(t, []string{"paid-old"}, cached.PaidModelIDs)
	require.Equal(t, int64(1), repo.getMultipleCalls.Load())

	settings.PaidModelIDs = []string{"paid-new"}
	settings.CreditUSDRate = 0.25
	require.NoError(t, svc.UpdateKiroSettings(ctx, settings))
	account := &Account{Platform: PlatformKiro}
	require.Contains(t, svc.KiroModelIDsForAccount(ctx, account), "paid-new")
	require.NotContains(t, svc.KiroModelIDsForAccount(ctx, account), "paid-old")
	require.InDelta(t, 0.25, svc.GetKiroCreditUSDRate(ctx), 1e-9)
	require.Equal(t, int64(2), repo.getMultipleCalls.Load())
	require.Equal(t, []string{"paid-old"}, cached.PaidModelIDs)
}

func TestKiroSettings_CacheRefreshesAfterExpiry(t *testing.T) {
	ctx := context.Background()
	repo := newKiroTestSettingRepo()
	repo.data[SettingKeyKiroCreditUSDRate] = "0.11"
	svc := newKiroTestSettingService(repo)
	require.InDelta(t, 0.11, svc.GetKiroCreditUSDRate(ctx), 1e-9)
	repo.data[SettingKeyKiroCreditUSDRate] = "0.22"
	require.InDelta(t, 0.11, svc.GetKiroCreditUSDRate(ctx), 1e-9)

	cached := *svc.kiroState().settingsCache.Load().(*cachedKiroSettings)
	cached.expiresAt = time.Now().Add(-time.Second).UnixNano()
	svc.kiroState().settingsCache.Store(&cached)
	require.InDelta(t, 0.22, svc.GetKiroCreditUSDRate(ctx), 1e-9)
	require.Equal(t, int64(2), repo.getMultipleCalls.Load())
}

func TestKiroSettings_CacheFailureDefaultsAndRetriesAfterErrorTTL(t *testing.T) {
	ctx := context.Background()
	repo := newKiroTestSettingRepo()
	repo.getMultipleErr = errors.New("settings database unavailable")
	repo.data[SettingKeyKiroPaidModelIDs] = `["paid-recovered"]`
	repo.data[SettingKeyKiroCreditUSDRate] = "0.18"
	svc := newKiroTestSettingService(repo)
	before := time.Now()
	require.Equal(t, defaultKiroSystemSettings(), svc.kiroSettingsCached(ctx))
	require.InDelta(t, defaultKiroCreditUSDRate, svc.GetKiroCreditUSDRate(ctx), 1e-9)
	_, supported := svc.KiroResolveSupportedModel(ctx, &Account{Platform: PlatformKiro}, "claude-sonnet-4.6")
	require.True(t, supported)
	require.Equal(t, int64(1), repo.getMultipleCalls.Load())

	cached := *svc.kiroState().settingsCache.Load().(*cachedKiroSettings)
	require.ErrorIs(t, cached.err, repo.getMultipleErr)
	require.GreaterOrEqual(t, cached.expiresAt, before.Add(kiroSettingsErrorTTL).UnixNano())
	require.LessOrEqual(t, cached.expiresAt, time.Now().Add(kiroSettingsErrorTTL).UnixNano())
	repo.getMultipleErr = nil
	require.Equal(t, defaultKiroSystemSettings(), svc.kiroSettingsCached(ctx))
	cached.expiresAt = time.Now().Add(-time.Second).UnixNano()
	svc.kiroState().settingsCache.Store(&cached)

	recovered, err := svc.kiroSettingsCachedWithError(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"paid-recovered"}, recovered.PaidModelIDs)
	require.InDelta(t, 0.18, recovered.CreditUSDRate, 1e-9)
	require.Equal(t, int64(2), repo.getMultipleCalls.Load())
}

func TestKiroSettings_CacheConcurrentReadsShareLoad(t *testing.T) {
	repo := newKiroTestSettingRepo()
	repo.data[SettingKeyKiroCreditUSDRate] = "0.16"
	svc := newKiroTestSettingService(repo)
	started := make(chan struct{})
	release := make(chan struct{})
	repo.getMultipleHook = func(context.Context) {
		close(started)
		<-release
	}
	var wg sync.WaitGroup
	results := make(chan *KiroSystemSettings, 32)
	for range cap(results) {
		wg.Go(func() { results <- svc.kiroSettingsCached(context.Background()) })
	}
	<-started
	close(release)
	wg.Wait()
	close(results)
	var first *KiroSystemSettings
	for settings := range results {
		require.InDelta(t, 0.16, settings.CreditUSDRate, 1e-9)
		if first == nil {
			first = settings
		}
		require.Same(t, first, settings)
	}
	require.Equal(t, int64(1), repo.getMultipleCalls.Load())
}

func TestKiroSettings_CacheLoadIgnoresRequestCancellation(t *testing.T) {
	repo := newKiroTestSettingRepo()
	repo.getMultipleHook = func(ctx context.Context) {
		require.NoError(t, ctx.Err())
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		require.WithinDuration(t, time.Now().Add(kiroSettingsDBTimeout), deadline, time.Second)
	}
	svc := newKiroTestSettingService(repo)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.Equal(t, defaultKiroSystemSettings(), svc.kiroSettingsCached(ctx))
	require.Equal(t, int64(1), repo.getMultipleCalls.Load())
	require.Equal(t, defaultKiroSystemSettings(), svc.kiroSettingsCached(nil))
}

func TestKiroSettings_GetBypassesCacheAndReturnsDatabaseErrors(t *testing.T) {
	repo := newKiroTestSettingRepo()
	svc := newKiroTestSettingService(repo)
	ctx := context.Background()
	cached := svc.kiroSettingsCached(ctx)
	repo.data[SettingKeyKiroCreditUSDRate] = "0.33"
	fresh, err := svc.GetKiroSettings(ctx)
	require.NoError(t, err)
	require.InDelta(t, 0.33, fresh.CreditUSDRate, 1e-9)
	require.Same(t, cached, svc.kiroSettingsCached(ctx))

	repo.getMultipleErr = errors.New("settings database unavailable")
	fresh, err = svc.GetKiroSettings(ctx)
	require.Nil(t, fresh)
	require.ErrorIs(t, err, repo.getMultipleErr)
	require.Same(t, cached, svc.kiroSettingsCached(ctx))
	require.Equal(t, int64(3), repo.getMultipleCalls.Load())
}

func TestKiroSettings_CachePreservesCreditRateParsing(t *testing.T) {
	for _, raw := range []string{"", "invalid", "0", "-1", "100", "+Inf", "-Inf", " 0.27 "} {
		t.Run(raw, func(t *testing.T) {
			repo := newKiroTestSettingRepo()
			repo.data[SettingKeyKiroCreditUSDRate] = raw
			svc := newKiroTestSettingService(repo)
			require.Equal(t, parseKiroCreditUSDRate(raw), svc.GetKiroCreditUSDRate(context.Background()))
		})
	}
}

func TestKiroSettings_AccountFlowPreservesCachedDatabaseError(t *testing.T) {
	repo := newKiroTestSettingRepo()
	repo.getMultipleErr = errors.New("settings database unavailable")
	settings := newKiroTestSettingService(repo)
	svc := &OpenAIGatewayService{
		settingService:         settings,
		kiroAccountFlowLimiter: NewKiroAccountFlowLimiter(nil, nil),
	}
	ctx := context.Background()
	require.Equal(t, defaultKiroSystemSettings(), settings.kiroSettingsCached(ctx))
	for range 2 {
		selection, handled, err := svc.acquireKiroOpenAIAccountFlowWithWaitPolicy(
			ctx, nil, "claude-sonnet-4.6", nil, []*Account{{ID: 1, Platform: PlatformKiro}}, false,
		)
		require.Nil(t, selection)
		require.True(t, handled)
		require.ErrorContains(t, err, "kiro account flow settings unavailable")
		require.ErrorIs(t, err, repo.getMultipleErr)
	}
	require.Equal(t, int64(1), repo.getMultipleCalls.Load())
}

func TestKiroSettings_RequestOptionsPreserveAccountRegionOnCachedError(t *testing.T) {
	repo := newKiroTestSettingRepo()
	repo.getMultipleErr = errors.New("settings database unavailable")
	settings := newKiroTestSettingService(repo)
	gateway := &KiroGatewayService{settingService: settings}
	account := &Account{Platform: PlatformKiro, Credentials: map[string]any{"region": "eu-west-1"}}
	ctx := context.Background()
	require.Equal(t, defaultKiroSystemSettings(), settings.kiroSettingsCached(ctx))
	for range 2 {
		options := gateway.buildKiroRequestOptions(ctx, account)
		require.Equal(t, "eu-west-1", options.Region)
		require.Empty(t, options.APIRegion)
		require.Equal(t, "https://q.eu-west-1.amazonaws.com/generateAssistantResponse", kiro.DefaultIDEEndpoint(options).URL)
	}
	require.Equal(t, int64(1), repo.getMultipleCalls.Load())
}

func TestKiroSettings_ValidationRejectsInvalidContextWindows(t *testing.T) {
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	ctx := context.Background()

	base := func() *KiroSystemSettings {
		return &KiroSystemSettings{
			CreditUSDRate:        0.08,
			DefaultRegion:        "us-east-1",
			FreeModelIDs:         []string{"free"},
			PaidModelIDs:         []string{"paid"},
			DefaultContextWindow: defaultKiroContextWindow,
			ModelContextWindows:  map[string]int{"paid": defaultKiroContextWindow},
		}
	}

	settings := base()
	settings.DefaultContextWindow = 0
	require.ErrorContains(t, svc.UpdateKiroSettings(ctx, settings), "default_context_window")

	settings = base()
	settings.ModelContextWindows["paid"] = 0
	require.ErrorContains(t, svc.UpdateKiroSettings(ctx, settings), "model_context_windows")

	settings = base()
	settings.ModelContextWindows[""] = defaultKiroContextWindow
	require.ErrorContains(t, svc.UpdateKiroSettings(ctx, settings), "model_context_windows")

	settings = base()
	settings.ModelContextWindows[string(make([]byte, kiroModelContextKeyMaxBytes+1))] = defaultKiroContextWindow
	require.ErrorContains(t, svc.UpdateKiroSettings(ctx, settings), "model_context_windows")
}

func TestKiroSettings_AllowsClearingModelContextWindows(t *testing.T) {
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	ctx := context.Background()

	require.NoError(t, svc.UpdateKiroSettings(ctx, &KiroSystemSettings{
		CreditUSDRate:        0.08,
		DefaultRegion:        "us-east-1",
		FreeModelIDs:         []string{"free"},
		PaidModelIDs:         []string{"paid"},
		DefaultContextWindow: 1_000_000,
		ModelContextWindows:  map[string]int{},
	}))

	settings, err := svc.GetKiroSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, 1_000_000, settings.DefaultContextWindow)
	require.Equal(t, map[string]int{}, settings.ModelContextWindows)
}

func TestKiroSettings_NilService(t *testing.T) {
	var svc *SettingService
	rate := svc.GetKiroCreditUSDRate(context.Background())
	require.InDelta(t, 0.04, rate, 1e-9)
}
