package service

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type countingWarmPoolAccountRepo struct {
	stubOpenAIAccountRepo
	listByPlatformCalls atomic.Int32
	listByGroupCalls    atomic.Int32
	getByIDsCalls       atomic.Int32
}

func (r *countingWarmPoolAccountRepo) ListSchedulableByPlatform(ctx context.Context, platform string) ([]Account, error) {
	r.listByPlatformCalls.Add(1)
	return r.stubOpenAIAccountRepo.ListSchedulableByPlatform(ctx, platform)
}

func (r *countingWarmPoolAccountRepo) ListSchedulableByGroupIDAndPlatform(ctx context.Context, groupID int64, platform string) ([]Account, error) {
	r.listByGroupCalls.Add(1)
	return r.stubOpenAIAccountRepo.ListSchedulableByGroupIDAndPlatform(ctx, groupID, platform)
}

func (r *countingWarmPoolAccountRepo) GetByIDs(ctx context.Context, ids []int64) ([]*Account, error) {
	r.getByIDsCalls.Add(1)
	return r.stubOpenAIAccountRepo.GetByIDs(ctx, ids)
}

type warmPoolGroupMetadataRepoStub struct {
	groupRepoNoop
	groups           map[int64]Group
	err              error
	listActiveCalls  int
	getByIDLiteCalls int
}

func (r *warmPoolGroupMetadataRepoStub) ListActive(_ context.Context) ([]Group, error) {
	r.listActiveCalls++
	if r.err != nil {
		return nil, r.err
	}
	groups := make([]Group, 0, len(r.groups))
	for _, group := range r.groups {
		groups = append(groups, group)
	}
	return groups, nil
}

func (r *warmPoolGroupMetadataRepoStub) GetByIDLite(_ context.Context, id int64) (*Group, error) {
	r.getByIDLiteCalls++
	group, ok := r.groups[id]
	if !ok {
		return nil, nil
	}
	return &group, nil
}

func TestOpsServiceGetOpenAIWarmPoolStats_FillsNameForGroupWithoutAccounts(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	group := Group{ID: 9051, Name: "Empty Group", Platform: PlatformOpenAI}
	groupRepo := &warmPoolGroupMetadataRepoStub{groups: map[int64]Group{group.ID: group}}
	svc := newOpenAIWarmPoolTestService(cfg, nil, stubConcurrencyCache{})
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()
	waitForStartupBootstrapToSettle(t, pool)
	pool.bucketState(group.ID).lastAccess.Store(time.Now().UnixNano())

	opsSvc := &OpsService{
		cfg:                  cfg,
		gatewayService:       &GatewayService{groupRepo: groupRepo},
		openAIGatewayService: svc,
	}
	stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)
	require.NoError(t, err)
	require.Len(t, stats.Buckets, 1)
	require.Len(t, stats.GlobalCoverages, 1)
	require.Equal(t, group.Name, stats.Buckets[0].GroupName)
	require.Equal(t, group.Name, stats.GlobalCoverages[0].GroupName)
	require.Equal(t, 1, groupRepo.listActiveCalls, "bucket 和 global coverage 应复用一次批量查询")
	require.Zero(t, groupRepo.getByIDLiteCalls)
}

func TestOpsServiceGetOpenAIWarmPoolStats_GroupNameLookupFailureIsBestEffort(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	groupID := int64(9053)
	groupRepo := &warmPoolGroupMetadataRepoStub{err: errors.New("group metadata unavailable")}
	svc := newOpenAIWarmPoolTestService(cfg, nil, stubConcurrencyCache{})
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()
	waitForStartupBootstrapToSettle(t, pool)
	pool.bucketState(groupID).lastAccess.Store(time.Now().UnixNano())

	opsSvc := &OpsService{
		cfg:                  cfg,
		gatewayService:       &GatewayService{groupRepo: groupRepo},
		openAIGatewayService: svc,
	}
	stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)
	require.NoError(t, err)
	require.Len(t, stats.Buckets, 1)
	require.Empty(t, stats.Buckets[0].GroupName)
	require.Equal(t, 1, groupRepo.listActiveCalls)
	require.Zero(t, groupRepo.getByIDLiteCalls)
}

func TestBuildWarmPoolEligibleAccountSet_ReturnsNonNilEmptySetAfterSuccessfulEmptyLoad(t *testing.T) {
	eligibleAccountSet := buildWarmPoolEligibleAccountSet(nil)

	require.NotNil(t, eligibleAccountSet)
	require.Empty(t, eligibleAccountSet)
}

func TestOpsServiceGetOpenAIWarmPoolStats_ActiveBucketEmptyLoadFiltersStaleWarmState(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	svc := newOpenAIWarmPoolTestService(cfg, nil, stubConcurrencyCache{})
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	waitForStartupBootstrapToSettle(t, pool)

	now := time.Now()
	groupID := int64(9054)
	staleReadyAccountID := int64(905401)
	staleNetworkAccountID := int64(905402)
	pool.accountState(staleReadyAccountID).finishSuccess(now, pool.config().GlobalEntryTTL)
	pool.accountState(staleNetworkAccountID).markNetworkError(now, pool.config().NetworkErrorEntryTTL)
	bucket := pool.bucketState(groupID)
	require.True(t, bucket.promote(staleReadyAccountID, now, pool.config().BucketEntryTTL))
	bucket.lastAccess.Store(now.UnixNano())

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)

	require.NoError(t, err)
	require.NotNil(t, stats.Summary)
	require.Zero(t, stats.Summary.TrackedAccountCount)
	require.Zero(t, stats.Summary.GlobalReadyAccountCount)
	require.Zero(t, stats.Summary.NetworkErrorPoolCount)
	require.Len(t, stats.Buckets, 1)
	require.Zero(t, stats.Buckets[0].BucketReadyAccounts)
	require.NotNil(t, stats.NetworkErrorPool)
	require.Zero(t, stats.NetworkErrorPool.Count)
}

func TestOpsServiceGetOpenAIWarmPoolStats_NoActiveBucketsPreservesStartupAndNetworkState(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	svc := newOpenAIWarmPoolTestService(cfg, nil, stubConcurrencyCache{})
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	waitForStartupBootstrapToSettle(t, pool)

	now := time.Now()
	pool.accountState(905501).finishSuccess(now, pool.config().GlobalEntryTTL)
	pool.accountState(905502).markNetworkError(now, pool.config().NetworkErrorEntryTTL)

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)

	require.NoError(t, err)
	require.NotNil(t, stats.Summary)
	require.Equal(t, 2, stats.Summary.TrackedAccountCount)
	require.Equal(t, 1, stats.Summary.GlobalReadyAccountCount)
	require.Equal(t, 1, stats.Summary.NetworkErrorPoolCount)
	require.NotNil(t, stats.NetworkErrorPool)
	require.Equal(t, 1, stats.NetworkErrorPool.Count)
}

func TestOpsServiceGetOpenAIWarmPoolStats_ReportsRawSchedulableAndWarmPoolEligibleCounts(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	group := &Group{ID: 9061, Name: "Mixed Auth", Platform: PlatformOpenAI}
	oauth := Account{
		ID:          90601,
		Name:        "warm-oauth",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Groups:      []*Group{group},
	}
	apiKey := Account{
		ID:          90602,
		Name:        "ordinary-api-key",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Groups:      []*Group{group},
	}
	kiro := Account{
		ID:          90603,
		Name:        "warm-kiro",
		Platform:    PlatformKiro,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Groups:      []*Group{group},
	}
	accounts := []Account{oauth, apiKey, kiro}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	waitForStartupBootstrapToSettle(t, pool)
	now := time.Now()
	pool.accountState(oauth.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
	pool.accountState(apiKey.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
	pool.accountState(apiKey.ID).markNetworkError(now, pool.config().NetworkErrorEntryTTL)
	pool.accountState(kiro.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
	require.True(t, pool.bucketState(group.ID).promote(oauth.ID, now, pool.config().BucketEntryTTL))
	require.True(t, pool.bucketState(group.ID).promote(apiKey.ID, now, pool.config().BucketEntryTTL))
	require.True(t, pool.bucketState(group.ID).promote(kiro.ID, now, pool.config().BucketEntryTTL))
	pool.bucketState(group.ID).lastAccess.Store(now.UnixNano())

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)

	require.NoError(t, err)
	require.Len(t, stats.Buckets, 1)
	require.Equal(t, 2, stats.Buckets[0].SchedulableAccounts)
	require.Equal(t, 1, stats.Buckets[0].WarmPoolEligibleAccounts)
	require.Equal(t, 1, stats.Buckets[0].BucketReadyAccounts)
	require.Equal(t, 1, stats.Summary.TrackedAccountCount)
	require.Equal(t, 1, stats.Summary.BucketReadyAccountCount)
	require.Zero(t, stats.Summary.NetworkErrorPoolCount)
	require.Zero(t, stats.NetworkErrorPool.Count)
	require.Len(t, stats.GlobalCoverages, 1)
	require.Equal(t, 1, stats.GlobalCoverages[0].CoverageCount)

	detailedStats, err := opsSvc.GetOpenAIWarmPoolStatsWithOptions(ctx, nil, true, "", false)
	require.NoError(t, err)
	require.Len(t, detailedStats.Accounts, 1)
	require.Equal(t, oauth.ID, detailedStats.Accounts[0].AccountID)
	require.Equal(t, PlatformOpenAI, detailedStats.Accounts[0].Platform)

	readyStats, err := opsSvc.GetOpenAIWarmPoolStatsWithOptions(ctx, nil, true, "ready", true)
	require.NoError(t, err)
	require.Len(t, readyStats.Accounts, 1)
	require.Equal(t, oauth.ID, readyStats.Accounts[0].AccountID)
}

func TestOpenAIWarmPoolRealtimeCacheStatsUseWarmPoolEligibility(t *testing.T) {
	cfg := newOpenAIWarmPoolTestConfig()
	group := &Group{ID: 9062, Name: "Cached Mixed Auth", Platform: PlatformOpenAI}
	oauth := Account{ID: 90621, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Groups: []*Group{group}}
	apiKey := Account{ID: 90622, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Groups: []*Group{group}}
	kiro := Account{ID: 90623, Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Groups: []*Group{group}}
	accounts := []Account{oauth, apiKey, kiro}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	now := time.Now()
	inspectionCache := map[int64]openAIWarmAccountInspection{
		oauth.ID:  {Ready: true, VerifiedAt: &now},
		apiKey.ID: {Ready: true, VerifiedAt: &now},
		kiro.ID:   {Ready: true, VerifiedAt: &now},
	}
	snapshot := &cachedWarmBucketSnapshot{groupID: group.ID, readyIDs: []int64{oauth.ID, apiKey.ID, kiro.ID}}

	bucket, accountRows := buildOpenAIWarmPoolBucketStatsFromCache(pool, group.ID, snapshot, accounts, inspectionCache, true, "ready")
	require.Equal(t, 2, bucket.SchedulableAccounts)
	require.Equal(t, 1, bucket.WarmPoolEligibleAccounts)
	require.Equal(t, 1, bucket.BucketReadyAccounts)
	require.Len(t, accountRows, 1)
	require.Equal(t, oauth.ID, accountRows[0].AccountID)

	coverage := buildOpenAIWarmPoolCoverageFromCache(pool, []*cachedWarmBucketSnapshot{snapshot}, accounts, inspectionCache)
	require.Equal(t, 1, coverage.uniqueReadyCount)
	require.Equal(t, 1, coverage.coverageByGroup[group.ID])

	ineligibleOnlySet := buildWarmPoolEligibleAccountSet([]Account{apiKey})
	summary := buildOpsWarmPoolSummaryFromCache(
		pool,
		now,
		pool.config(),
		map[int64]*OpsRealtimeWarmAccountState{apiKey.ID: {State: "ready", VerifiedAt: &now}},
		openAIWarmPoolGlobalCoverageSnapshot{},
		nil,
		nil,
		ineligibleOnlySet,
	)
	require.Zero(t, summary.TrackedAccountCount, "空 eligible 集合必须排除缓存中的非预热账号")
}

func TestOpsServiceGetOpenAIWarmPoolStats_DoesNotDoubleCountSharedGlobalReadyAccount(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	groupA := &Group{ID: 9101, Name: "A", Platform: PlatformOpenAI}
	groupB := &Group{ID: 9102, Name: "B", Platform: PlatformOpenAI}
	accounts := []Account{{
		ID:          83001,
		Name:        "shared-openai",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Groups:      []*Group{groupA, groupB},
	}}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})

	now := time.Now()
	pool := svc.getOpenAIWarmPool()
	pool.accountState(83001).finishSuccess(now, pool.config().GlobalEntryTTL)
	require.True(t, pool.bucketState(groupA.ID).promote(83001, now, pool.config().BucketEntryTTL))
	require.True(t, pool.bucketState(groupB.ID).promote(83001, now, pool.config().BucketEntryTTL))
	pool.bucketState(groupA.ID).lastAccess.Store(now.UnixNano())
	pool.bucketState(groupB.ID).lastAccess.Store(now.UnixNano())
	pool.recordTake(&groupA.ID)
	pool.recordTake(&groupA.ID)

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, stats)
	require.NotNil(t, stats.Summary)
	require.Equal(t, 1, stats.Summary.TrackedAccountCount)
	require.Equal(t, 1, stats.Summary.GlobalReadyAccountCount)
	require.Equal(t, 2, stats.Summary.BucketReadyAccountCount)
	require.Equal(t, int64(2), stats.Summary.TakeCount)
	require.Len(t, stats.Buckets, 2)
	for _, bucket := range stats.Buckets {
		require.Equal(t, 1, bucket.SchedulableAccounts)
		require.Equal(t, 1, bucket.BucketReadyAccounts)
		require.Equal(t, cfg.Gateway.OpenAIWS.AccountWarmPool.BucketTargetSize, bucket.BucketTargetSize)
		require.Equal(t, cfg.Gateway.OpenAIWS.AccountWarmPool.BucketRefillBelow, bucket.BucketRefillBelow)
	}
}

func TestOpsServiceGetOpenAIWarmPoolStats_UsesGlobalReadyCoverageBeyondBucketMembers(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	cfg.Gateway.OpenAIWS.AccountWarmPool.BucketTargetSize = 1
	cfg.Gateway.OpenAIWS.AccountWarmPool.BucketRefillBelow = 1
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalTargetSize = 3
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalRefillBelow = 1
	group := &Group{ID: 9151, Name: "Global Coverage Group", Platform: PlatformOpenAI}
	accounts := []Account{
		{ID: 91501, Name: "global-ready-1", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, Groups: []*Group{group}},
		{ID: 91502, Name: "global-ready-2", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 1, Groups: []*Group{group}},
		{ID: 91503, Name: "global-ready-3", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 2, Groups: []*Group{group}},
	}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})

	now := time.Now()
	pool := svc.getOpenAIWarmPool()
	for _, accountID := range []int64{91501, 91502, 91503} {
		pool.accountState(accountID).finishSuccess(now, pool.config().GlobalEntryTTL)
	}
	require.True(t, pool.bucketState(group.ID).promote(91501, now, pool.config().BucketEntryTTL))
	pool.bucketState(group.ID).lastAccess.Store(now.UnixNano())

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, stats)
	require.NotNil(t, stats.Summary)
	require.Equal(t, 3, stats.Summary.GlobalReadyAccountCount)
	require.Len(t, stats.GlobalCoverages, 1)
	require.Equal(t, int64(group.ID), stats.GlobalCoverages[0].GroupID)
	require.Equal(t, 3, stats.GlobalCoverages[0].CoverageCount)
	require.Len(t, stats.Buckets, 1)
	require.Equal(t, 1, stats.Buckets[0].BucketReadyAccounts)
}

func TestOpsServiceGetOpenAIWarmPoolStats_GroupFilterIncludesAccountStates(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	groupID := int64(9201)
	group := &Group{ID: groupID, Name: "Warm Pool Group", Platform: PlatformOpenAI}
	accounts := []Account{
		{ID: 92001, Name: "ready-account", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, Groups: []*Group{group}},
		{ID: 92002, Name: "probing-account", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 1, Groups: []*Group{group}},
		{ID: 92003, Name: "cooling-account", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 2, Groups: []*Group{group}},
		{ID: 92004, Name: "network-error-account", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 3, Groups: []*Group{group}},
	}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})

	now := time.Now()
	pool := svc.getOpenAIWarmPool()
	pool.accountState(92001).finishSuccess(now, pool.config().GlobalEntryTTL)
	require.True(t, pool.bucketState(groupID).promote(92001, now, pool.config().BucketEntryTTL))
	require.True(t, pool.accountState(92002).tryStartProbe(now, false))
	pool.accountState(92003).finishFailure(now, pool.config().FailureCooldown)
	pool.accountState(92004).markNetworkError(now, pool.config().NetworkErrorEntryTTL)
	pool.bucketState(groupID).lastAccess.Store(now.UnixNano())
	pool.bucketState(groupID).lastRefill.Store(now.UnixNano())

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, &groupID)
	require.NoError(t, err)
	require.Len(t, stats.Buckets, 1)
	require.Equal(t, 1, stats.Buckets[0].BucketReadyAccounts)
	require.Equal(t, cfg.Gateway.OpenAIWS.AccountWarmPool.BucketTargetSize, stats.Buckets[0].BucketTargetSize)
	require.Equal(t, cfg.Gateway.OpenAIWS.AccountWarmPool.BucketRefillBelow, stats.Buckets[0].BucketRefillBelow)
	require.Equal(t, 1, stats.Buckets[0].ProbingAccounts)
	require.Equal(t, 1, stats.Buckets[0].CoolingAccounts)
	require.Len(t, stats.Accounts, 4)

	states := make(map[int64]string, len(stats.Accounts))
	for _, account := range stats.Accounts {
		states[account.AccountID] = account.State
	}
	require.Equal(t, "ready", states[92001])
	require.Equal(t, "probing", states[92002])
	require.Equal(t, "cooling", states[92003])
	require.Equal(t, "network_error", states[92004])
}

func TestOpsServiceGetOpenAIWarmPoolStats_ReadyAccountRowsUseTrackedReadyFastPathAndCache(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	groupA := &Group{ID: 9251, Name: "A", Platform: PlatformOpenAI}
	groupB := &Group{ID: 9252, Name: "B", Platform: PlatformOpenAI}
	accounts := []Account{{
		ID:          92501,
		Name:        "shared-ready",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Groups:      []*Group{groupA, groupB},
	}}
	repo := &countingWarmPoolAccountRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: accounts}}
	svc := &OpenAIGatewayService{
		accountRepo:        repo,
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{}),
	}
	svc.openaiWarmPool = newOpenAIAccountWarmPoolService(svc)
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})

	now := time.Now()
	pool := svc.getOpenAIWarmPool()
	waitForStartupBootstrapToSettle(t, pool)
	pool.accountState(92501).finishSuccess(now, pool.config().GlobalEntryTTL)
	require.True(t, pool.bucketState(groupA.ID).promote(92501, now, pool.config().BucketEntryTTL))
	require.True(t, pool.bucketState(groupB.ID).promote(92501, now, pool.config().BucketEntryTTL))
	pool.bucketState(groupA.ID).lastAccess.Store(now.UnixNano())
	pool.bucketState(groupB.ID).lastAccess.Store(now.UnixNano())
	baseListByPlatformCalls := repo.listByPlatformCalls.Load()
	baseListByGroupCalls := repo.listByGroupCalls.Load()
	baseGetByIDsCalls := repo.getByIDsCalls.Load()

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStatsWithOptions(ctx, nil, true, "ready", true)
	require.NoError(t, err)
	require.Len(t, stats.Accounts, 1)
	require.Len(t, stats.GlobalCoverages, 2)
	require.NotNil(t, stats.Summary)
	require.Equal(t, 1, stats.Summary.GlobalReadyAccountCount)
	require.EqualValues(t, baseListByPlatformCalls, repo.listByPlatformCalls.Load())
	require.EqualValues(t, baseListByGroupCalls, repo.listByGroupCalls.Load())
	require.EqualValues(t, baseGetByIDsCalls+1, repo.getByIDsCalls.Load())
	require.Equal(t, int64(92501), stats.Accounts[0].AccountID)
	require.Equal(t, "ready", stats.Accounts[0].State)
	require.Len(t, stats.Accounts[0].Groups, 2)

	cachedStats, err := opsSvc.GetOpenAIWarmPoolStatsWithOptions(ctx, nil, true, "ready", true)
	require.NoError(t, err)
	require.Len(t, cachedStats.Accounts, 1)
	require.Len(t, cachedStats.GlobalCoverages, 2)
	require.NotNil(t, cachedStats.Summary)
	require.Equal(t, 1, cachedStats.Summary.GlobalReadyAccountCount)
	require.EqualValues(t, baseListByPlatformCalls, repo.listByPlatformCalls.Load())
	require.EqualValues(t, baseListByGroupCalls, repo.listByGroupCalls.Load())
	require.EqualValues(t, baseGetByIDsCalls+1, repo.getByIDsCalls.Load(), "ready 列表第二次请求应命中缓存，不应重复回库")
	require.Equal(t, int64(92501), cachedStats.Accounts[0].AccountID)
	require.Equal(t, "ready", cachedStats.Accounts[0].State)
	require.Len(t, cachedStats.Accounts[0].Groups, 2)
}

func TestOpsServiceGetOpenAIWarmPoolStatsWithPage_PaginatesReadyAccountsAndPreservesSummary(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	group := &Group{ID: 9311, Name: "Paged Warm Group", Platform: PlatformOpenAI}
	accounts := make([]Account, 0, 21)
	for i := 0; i < 21; i++ {
		accountID := int64(93101 + i)
		accounts = append(accounts, Account{
			ID:          accountID,
			Name:        fmt.Sprintf("ready-account-%d", i+1),
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    i,
			Groups:      []*Group{group},
		})
	}
	repo := &countingWarmPoolAccountRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: accounts}}
	svc := &OpenAIGatewayService{
		accountRepo:        repo,
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{}),
	}
	svc.openaiWarmPool = newOpenAIAccountWarmPoolService(svc)
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})

	now := time.Now()
	pool := svc.getOpenAIWarmPool()
	waitForStartupBootstrapToSettle(t, pool)
	baseGetByIDsCalls := repo.getByIDsCalls.Load()
	for _, account := range accounts {
		pool.accountState(account.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
	}
	require.True(t, pool.bucketState(group.ID).promote(accounts[0].ID, now, pool.config().BucketEntryTTL))
	pool.bucketState(group.ID).lastAccess.Store(now.UnixNano())

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	page1, err := opsSvc.GetOpenAIWarmPoolStatsWithPage(ctx, nil, true, "ready", true, 1, 20)
	require.NoError(t, err)
	require.NotNil(t, page1)
	require.NotNil(t, page1.Summary)
	require.Equal(t, 21, page1.Summary.GlobalReadyAccountCount)
	require.Equal(t, 1, page1.Summary.ActiveGroupCount)
	require.Equal(t, 20, len(page1.Accounts))
	require.Equal(t, 1, page1.Page)
	require.Equal(t, 20, page1.PageSize)
	require.Equal(t, 21, page1.Total)
	require.Equal(t, 2, page1.Pages)
	require.Equal(t, int64(93101), page1.Accounts[0].AccountID)
	require.Equal(t, int64(93120), page1.Accounts[19].AccountID)
	require.Len(t, page1.GlobalCoverages, 1)
	require.Equal(t, int64(group.ID), page1.GlobalCoverages[0].GroupID)
	require.Equal(t, 21, page1.GlobalCoverages[0].CoverageCount)

	page2, err := opsSvc.GetOpenAIWarmPoolStatsWithPage(ctx, nil, true, "ready", true, 2, 20)
	require.NoError(t, err)
	require.NotNil(t, page2.Summary)
	require.Equal(t, 21, page2.Summary.GlobalReadyAccountCount)
	require.Len(t, page2.Accounts, 1)
	require.Equal(t, int64(93121), page2.Accounts[0].AccountID)
	require.Equal(t, 2, page2.Page)
	require.Equal(t, 20, page2.PageSize)
	require.Equal(t, 21, page2.Total)
	require.Equal(t, 2, page2.Pages)
	require.EqualValues(t, baseGetByIDsCalls+1, repo.getByIDsCalls.Load(), "分页 ready 列表应复用同一份缓存结果")
}

func TestOpsServiceGetOpenAIWarmPoolStatsWithPage_FillsGroupNamesWithoutMutatingReadyCache(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	group := Group{ID: 9312, Name: "Paged Empty Group", Platform: PlatformOpenAI}
	groupRepo := &warmPoolGroupMetadataRepoStub{groups: map[int64]Group{group.ID: group}}
	svc := newOpenAIWarmPoolTestService(cfg, nil, stubConcurrencyCache{})
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()
	waitForStartupBootstrapToSettle(t, pool)
	pool.bucketState(group.ID).lastAccess.Store(time.Now().UnixNano())

	opsSvc := &OpsService{
		cfg:                  cfg,
		gatewayService:       &GatewayService{groupRepo: groupRepo},
		openAIGatewayService: svc,
	}
	page1, err := opsSvc.GetOpenAIWarmPoolStatsWithPage(ctx, nil, true, "ready", true, 1, 20)
	require.NoError(t, err)
	require.Empty(t, page1.Accounts)
	require.Len(t, page1.GlobalCoverages, 1)
	require.Equal(t, group.Name, page1.GlobalCoverages[0].GroupName)

	cacheKey := buildOpsWarmPoolStatsCacheKey(nil, true, "ready", true, pool.getUsageReader() != nil, pool.isStartupBootstrapping(), pool.opsWarmPoolStatsCacheRevision())
	cached, ok := opsSvc.getCachedWarmPoolStats(cacheKey)
	require.True(t, ok)
	require.Empty(t, cached.GlobalCoverages[0].GroupName, "补全不应修改共享缓存对象")
	require.NotSame(t, cached.GlobalCoverages[0], page1.GlobalCoverages[0])

	page2, err := opsSvc.GetOpenAIWarmPoolStatsWithPage(ctx, nil, true, "ready", true, 1, 20)
	require.NoError(t, err)
	require.Equal(t, group.Name, page2.GlobalCoverages[0].GroupName)
	require.Empty(t, cached.GlobalCoverages[0].GroupName, "缓存命中补全仍不应污染共享对象")
	require.Equal(t, 2, groupRepo.listActiveCalls)
	require.Zero(t, groupRepo.getByIDLiteCalls)
}

func TestOpsServiceGetOpenAIWarmPoolStats_SortsResponseGroupsByMetadataAcrossCacheHits(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	missingGroup := &Group{ID: 9300, Name: "Missing Metadata", Platform: PlatformOpenAI}
	zeroGroup := &Group{ID: 9400, Name: "Stale Zero", Platform: PlatformOpenAI}
	groupA := &Group{ID: 9401, Name: "Stale A", Platform: PlatformOpenAI}
	groupB := &Group{ID: 9402, Name: "Stale B", Platform: PlatformOpenAI}
	groupRepo := &warmPoolGroupMetadataRepoStub{groups: map[int64]Group{
		zeroGroup.ID: {ID: zeroGroup.ID, Name: "Group Zero", Platform: PlatformOpenAI, SortOrder: 0},
		groupA.ID:    {ID: groupA.ID, Name: "Group A", Platform: PlatformOpenAI, SortOrder: 10},
		groupB.ID:    {ID: groupB.ID, Name: "Group B", Platform: PlatformOpenAI, SortOrder: 10},
	}}
	account := Account{
		ID:          94001,
		Name:        "shared-ready",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Groups:      []*Group{missingGroup, zeroGroup, groupA, groupB},
	}
	svc := newOpenAIWarmPoolTestService(cfg, []Account{account}, stubConcurrencyCache{})
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	waitForStartupBootstrapToSettle(t, pool)
	now := time.Now()
	pool.accountState(account.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
	for _, groupID := range []int64{missingGroup.ID, zeroGroup.ID, groupA.ID, groupB.ID} {
		require.True(t, pool.bucketState(groupID).promote(account.ID, now, pool.config().BucketEntryTTL))
		pool.bucketState(groupID).lastAccess.Store(now.UnixNano())
	}

	opsSvc := &OpsService{
		cfg:                  cfg,
		gatewayService:       &GatewayService{groupRepo: groupRepo},
		openAIGatewayService: svc,
	}
	stats, err := opsSvc.GetOpenAIWarmPoolStatsWithOptions(ctx, nil, true, "", false)
	require.NoError(t, err)
	require.Equal(t, []int64{zeroGroup.ID, groupA.ID, groupB.ID, missingGroup.ID}, []int64{stats.Buckets[0].GroupID, stats.Buckets[1].GroupID, stats.Buckets[2].GroupID, stats.Buckets[3].GroupID})
	require.Equal(t, []*int{openAIWarmPoolSortOrderPtr(0), openAIWarmPoolSortOrderPtr(10), openAIWarmPoolSortOrderPtr(10), nil}, []*int{stats.Buckets[0].SortOrder, stats.Buckets[1].SortOrder, stats.Buckets[2].SortOrder, stats.Buckets[3].SortOrder})
	require.Equal(t, []int64{zeroGroup.ID, groupA.ID, groupB.ID, missingGroup.ID}, []int64{stats.GlobalCoverages[0].GroupID, stats.GlobalCoverages[1].GroupID, stats.GlobalCoverages[2].GroupID, stats.GlobalCoverages[3].GroupID})
	require.Len(t, stats.Accounts, 1)
	require.Equal(t, []int64{zeroGroup.ID, groupA.ID, groupB.ID, missingGroup.ID}, []int64{stats.Accounts[0].Groups[0].GroupID, stats.Accounts[0].Groups[1].GroupID, stats.Accounts[0].Groups[2].GroupID, stats.Accounts[0].Groups[3].GroupID})
	require.Equal(t, []*int{openAIWarmPoolSortOrderPtr(0), openAIWarmPoolSortOrderPtr(10), openAIWarmPoolSortOrderPtr(10), nil}, []*int{stats.Accounts[0].Groups[0].SortOrder, stats.Accounts[0].Groups[1].SortOrder, stats.Accounts[0].Groups[2].SortOrder, stats.Accounts[0].Groups[3].SortOrder})
	require.Equal(t, "Group Zero", stats.Accounts[0].Groups[0].GroupName)
	require.Equal(t, "Group A", stats.Accounts[0].Groups[1].GroupName)
	require.Equal(t, "Group B", stats.Accounts[0].Groups[2].GroupName)
	require.Equal(t, "Missing Metadata", stats.Buckets[3].GroupName)
	require.Equal(t, "Missing Metadata", stats.Accounts[0].Groups[3].GroupName)
	require.Nil(t, stats.Accounts[0].Groups[3].SortOrder)

	firstCached, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, []int64{zeroGroup.ID, groupA.ID, groupB.ID, missingGroup.ID}, []int64{firstCached.Buckets[0].GroupID, firstCached.Buckets[1].GroupID, firstCached.Buckets[2].GroupID, firstCached.Buckets[3].GroupID})

	groupRepo.groups[groupA.ID] = Group{ID: groupA.ID, Name: "Group A Updated", Platform: PlatformOpenAI, SortOrder: 30}
	groupRepo.groups[groupB.ID] = Group{ID: groupB.ID, Name: "Group B Updated", Platform: PlatformOpenAI, SortOrder: 5}
	secondCached, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, []int64{zeroGroup.ID, groupB.ID, groupA.ID, missingGroup.ID}, []int64{secondCached.Buckets[0].GroupID, secondCached.Buckets[1].GroupID, secondCached.Buckets[2].GroupID, secondCached.Buckets[3].GroupID})
	require.Equal(t, []int64{zeroGroup.ID, groupB.ID, groupA.ID, missingGroup.ID}, []int64{secondCached.GlobalCoverages[0].GroupID, secondCached.GlobalCoverages[1].GroupID, secondCached.GlobalCoverages[2].GroupID, secondCached.GlobalCoverages[3].GroupID})
	require.Equal(t, []*int{openAIWarmPoolSortOrderPtr(0), openAIWarmPoolSortOrderPtr(5), openAIWarmPoolSortOrderPtr(30), nil}, []*int{secondCached.Buckets[0].SortOrder, secondCached.Buckets[1].SortOrder, secondCached.Buckets[2].SortOrder, secondCached.Buckets[3].SortOrder})
	require.Equal(t, "Group B Updated", secondCached.Buckets[1].GroupName)
	require.Equal(t, 3, groupRepo.listActiveCalls)
	require.Zero(t, groupRepo.getByIDLiteCalls)
}

func TestOpsServiceOpenAIWarmPoolReadyStats_SharesProviderAcrossPagedAndUnpagedRequests(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	groupA := &Group{ID: 9321, Name: "Group A", Platform: PlatformOpenAI}
	groupB := &Group{ID: 9322, Name: "Group B", Platform: PlatformOpenAI}
	accounts := make([]Account, 0, 30)
	for i := 0; i < 25; i++ {
		accounts = append(accounts, Account{
			ID:          int64(93201 + i),
			Name:        fmt.Sprintf("group-a-ready-%02d", i+1),
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    i,
			Groups:      []*Group{groupA},
		})
	}
	for i := 0; i < 5; i++ {
		accounts = append(accounts, Account{
			ID:          int64(93301 + i),
			Name:        fmt.Sprintf("group-b-ready-%02d", i+1),
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    i,
			Groups:      []*Group{groupB},
		})
	}
	repo := &countingWarmPoolAccountRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: accounts}}
	svc := &OpenAIGatewayService{
		accountRepo:        repo,
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{}),
	}
	svc.openaiWarmPool = newOpenAIAccountWarmPoolService(svc)
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})

	now := time.Now()
	pool := svc.getOpenAIWarmPool()
	waitForStartupBootstrapToSettle(t, pool)
	for _, account := range accounts {
		pool.accountState(account.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
	}
	require.True(t, pool.bucketState(groupA.ID).promote(accounts[0].ID, now, pool.config().BucketEntryTTL))
	require.True(t, pool.bucketState(groupB.ID).promote(accounts[len(accounts)-1].ID, now, pool.config().BucketEntryTTL))
	pool.bucketState(groupA.ID).lastAccess.Store(now.UnixNano())
	pool.bucketState(groupB.ID).lastAccess.Store(now.UnixNano())

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	unpaged, err := opsSvc.GetOpenAIWarmPoolStatsWithOptions(ctx, &groupA.ID, true, "ready", true)
	require.NoError(t, err)
	require.NotNil(t, unpaged)
	require.NotNil(t, unpaged.Summary)
	require.Equal(t, 30, unpaged.Summary.GlobalReadyAccountCount)
	require.Equal(t, 25, len(unpaged.Accounts))
	require.Len(t, unpaged.GlobalCoverages, 2)
	require.Equal(t, int64(groupA.ID), unpaged.GlobalCoverages[0].GroupID)
	require.Equal(t, 25, unpaged.GlobalCoverages[0].CoverageCount)
	require.Equal(t, int64(groupB.ID), unpaged.GlobalCoverages[1].GroupID)
	require.Equal(t, 5, unpaged.GlobalCoverages[1].CoverageCount)
	require.EqualValues(t, 1, repo.getByIDsCalls.Load())

	paged, err := opsSvc.GetOpenAIWarmPoolStatsWithPage(ctx, &groupA.ID, true, "ready", true, 2, 10)
	require.NoError(t, err)
	require.NotNil(t, paged.Summary)
	require.Equal(t, 30, paged.Summary.GlobalReadyAccountCount)
	require.Equal(t, 2, paged.Page)
	require.Equal(t, 10, paged.PageSize)
	require.Equal(t, 25, paged.Total)
	require.Equal(t, 3, paged.Pages)
	require.Len(t, paged.Accounts, 10)
	require.Equal(t, int64(93211), paged.Accounts[0].AccountID)
	require.Equal(t, int64(93220), paged.Accounts[9].AccountID)
	require.EqualValues(t, 1, repo.getByIDsCalls.Load(), "分页 ready 列表应复用同一份 ready provider 结果")
}

func TestOpsServiceGetOpenAIWarmPoolStats_DoesNotCountExpiredReadyAsGlobalReady(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	accounts := []Account{{ID: 92801, Name: "expired-ready", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0}}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()
	pool.accountState(92801).finishSuccess(time.Now().Add(-10*time.Minute), time.Minute)

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStatsWithOptions(ctx, nil, true, "", true)
	require.NoError(t, err)
	require.NotNil(t, stats.Summary)
	require.Equal(t, 0, stats.Summary.GlobalReadyAccountCount)
	require.Len(t, stats.Accounts, 1)
	require.Equal(t, "idle", stats.Accounts[0].State)
}

func TestOpsServiceGetOpenAIWarmPoolStats_DefaultOverviewSkipsAccountListing(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	groupID := int64(92901)
	group := &Group{ID: groupID, Name: "Overview Group", Platform: PlatformOpenAI}
	accounts := []Account{{ID: 92901, Name: "overview-account", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, Groups: []*Group{group}}}
	repo := &countingWarmPoolAccountRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: accounts}}
	svc := &OpenAIGatewayService{
		accountRepo:        repo,
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{}),
	}
	svc.openaiWarmPool = newOpenAIAccountWarmPoolService(svc)
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()
	waitForStartupBootstrapToSettle(t, pool)
	clearWarmPoolReadyStates(pool, accounts)
	baseListByPlatformCalls := repo.listByPlatformCalls.Load()
	baseListByGroupCalls := repo.listByGroupCalls.Load()
	baseGetByIDsCalls := repo.getByIDsCalls.Load()
	now := time.Now()
	pool.accountState(92901).finishSuccess(now, pool.config().GlobalEntryTTL)
	require.True(t, pool.bucketState(groupID).promote(92901, now, pool.config().BucketEntryTTL))
	pool.bucketState(groupID).lastAccess.Store(now.UnixNano())

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStatsWithOptions(ctx, nil, false, "", false)
	require.NoError(t, err)
	require.Empty(t, stats.Accounts)
	require.Len(t, stats.Buckets, 1)
	require.Len(t, stats.GlobalCoverages, 1)
	require.EqualValues(t, baseListByPlatformCalls, repo.listByPlatformCalls.Load(), "默认概览不应再触发额外的全平台可调度账号扫描")
	require.EqualValues(t, baseListByGroupCalls+1, repo.listByGroupCalls.Load(), "默认概览应只从活跃 bucket 分组加载 OpenAI 账号")
	require.EqualValues(t, baseGetByIDsCalls, repo.getByIDsCalls.Load())

	stats, err = opsSvc.GetOpenAIWarmPoolStatsWithOptions(ctx, nil, false, "", false)
	require.NoError(t, err)
	require.Empty(t, stats.Accounts)
	require.Len(t, stats.Buckets, 1)
	require.EqualValues(t, baseListByPlatformCalls, repo.listByPlatformCalls.Load())
	require.EqualValues(t, baseListByGroupCalls+1, repo.listByGroupCalls.Load(), "结果缓存命中后不应重复加载分组账号")
}

func TestOpsServiceGetOpenAIWarmPoolStats_BuildsNetworkErrorPoolSummary(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	accounts := []Account{{ID: 93001, Name: "network-error", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0}}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()
	pool.accountState(93001).markNetworkError(time.Now(), pool.config().NetworkErrorEntryTTL)

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, stats.NetworkErrorPool)
	require.Equal(t, 1, stats.NetworkErrorPool.Count)
	require.Equal(t, pool.config().NetworkErrorPoolSize, stats.NetworkErrorPool.Capacity)
	require.NotNil(t, stats.NetworkErrorPool.OldestEnteredAt)
}

func TestOpsServiceGetOpenAIWarmPoolStats_DoesNotTriggerBucketRefreshSideEffects(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	cfg.Gateway.OpenAIWS.AccountWarmPool.BucketEntryTTLSeconds = 1
	groupID := int64(93002)
	group := &Group{ID: groupID, Name: "Ops Slow Group", Platform: PlatformOpenAI}
	accounts := []Account{{ID: 93002, Name: "ready-account", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, Groups: []*Group{group}}}
	reader := &openAIWarmPoolUsageReaderStub{errs: map[int64]error{93002: context.DeadlineExceeded}}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.SetOpenAIWarmPoolUsageReader(reader)
	pool := svc.getOpenAIWarmPool()
	waitForStartupBootstrapToSettle(t, pool)
	baseReaderCalls := reader.CallCount()
	past := time.Now().Add(-2 * time.Second)
	pool.accountState(93002).finishSuccess(past, pool.config().GlobalEntryTTL)
	require.True(t, pool.bucketState(groupID).promote(93002, past, pool.config().BucketEntryTTL))
	pool.bucketState(groupID).lastAccess.Store(time.Now().UnixNano())

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)
	require.NoError(t, err)
	require.Len(t, stats.Buckets, 1)
	require.Equal(t, 1, stats.Buckets[0].BucketReadyAccounts)
	require.Never(t, func() bool { return reader.CallCount() > baseReaderCalls }, 200*time.Millisecond, 20*time.Millisecond, "OPS 查询不应触发分组池复检探测")
}

func TestOpsServiceTriggerOpenAIWarmPoolGlobalRefill_ClearsWarmPoolCache(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalTargetSize = 2
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalRefillCooldownSeconds = 3600
	groupID := int64(93003)
	group := &Group{ID: groupID, Name: "Ops Trigger Group", Platform: PlatformOpenAI}
	accounts := []Account{
		{ID: 93031, Name: "trigger-1", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, Groups: []*Group{group}},
		{ID: 93032, Name: "trigger-2", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 1, Groups: []*Group{group}},
	}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()
	pool.bucketState(groupID).lastAccess.Store(time.Now().UnixNano())
	pool.lastGlobalRefill.Store(time.Now().UnixNano())

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	opsSvc.realtimeWarmPoolCache.set("cached", &OpsOpenAIWarmPoolStats{Summary: &OpsOpenAIWarmPoolSummary{GlobalReadyAccountCount: 0}}, time.Minute, time.Now())
	_, ok := opsSvc.realtimeWarmPoolCache.get("cached", time.Now())
	require.True(t, ok)

	require.NoError(t, opsSvc.TriggerOpenAIWarmPoolGlobalRefill(ctx))
	_, ok = opsSvc.realtimeWarmPoolCache.get("cached", time.Now())
	require.False(t, ok, "手动触发全局池补充后应清空 OPS warm-pool 结果缓存")
	require.Equal(t, 2, pool.countWarmReady(cloneAccounts(accounts)), "手动触发全局池补充时应立即刷新全局 ready 状态")
}

func TestOpsServiceGetOpenAIWarmPoolStats_ReportsBootstrappingDuringStartupBootstrap(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalTargetSize = 1
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalRefillBelow = 1
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalRefillCooldownSeconds = 0
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalRefillIntervalSeconds = 3600
	groupID := int64(93004)
	group := &Group{ID: groupID, Name: "Ops Bootstrap Group", Platform: PlatformOpenAI}
	accounts := []Account{{ID: 93041, Name: "startup-ready", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, Groups: []*Group{group}}}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.settingService = NewSettingService(&warmPoolSettingRepoStub{values: map[string]string{
		SettingKeyOpenAIWarmPoolStartupGroupIDs: "93004",
	}}, cfg)
	openAIWarmPoolSF.Forget("openai_warm_pool")
	openAIWarmPoolCache.Store((*cachedOpenAIWarmPoolSettings)(nil))
	defer func() {
		openAIWarmPoolSF.Forget("openai_warm_pool")
		openAIWarmPoolCache.Store((*cachedOpenAIWarmPoolSettings)(nil))
	}()
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	reader := newBlockingWarmPoolUsageReaderStub()
	svc.SetOpenAIWarmPoolUsageReader(reader)

	select {
	case <-reader.Started():
	case <-time.After(time.Second):
		t.Fatal("expected startup bootstrap to start probing after usage reader became ready")
	}

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)
	require.NoError(t, err)
	require.True(t, stats.Bootstrapping, "首轮 startup bootstrap 进行中时，OPS stats 应显式返回 bootstrapping=true")

	reader.Release()
	require.Eventually(t, func() bool {
		return pool.countWarmReady(cloneAccounts(accounts)) == 1
	}, time.Second, 10*time.Millisecond, "startup bootstrap 释放后应完成首轮全局池补充")
	require.Eventually(t, func() bool {
		stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)
		require.NoError(t, err)
		return !stats.Bootstrapping
	}, time.Second, 10*time.Millisecond, "startup bootstrap 稳定后，OPS stats 应切回 bootstrapping=false")
}

func TestOpsServiceGetOpenAIWarmPoolStats_ReportsGlobalReadyAfterStartupBootstrapWithoutActiveBuckets(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalTargetSize = 1
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalRefillBelow = 1
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalRefillCooldownSeconds = 0
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalRefillIntervalSeconds = 3600
	groupID := int64(93014)
	group := &Group{ID: groupID, Name: "Ops Startup Summary Group", Platform: PlatformOpenAI}
	accounts := []Account{{ID: 93141, Name: "startup-summary", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, Groups: []*Group{group}}}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.settingService = NewSettingService(&warmPoolSettingRepoStub{values: map[string]string{
		SettingKeyOpenAIWarmPoolStartupGroupIDs: "93014",
	}}, cfg)
	openAIWarmPoolSF.Forget("openai_warm_pool")
	openAIWarmPoolCache.Store((*cachedOpenAIWarmPoolSettings)(nil))
	defer func() {
		openAIWarmPoolSF.Forget("openai_warm_pool")
		openAIWarmPoolCache.Store((*cachedOpenAIWarmPoolSettings)(nil))
	}()
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()

	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	require.Eventually(t, func() bool {
		return pool.countWarmReady(cloneAccounts(accounts)) == 1
	}, time.Second, 10*time.Millisecond)

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)
	require.NoError(t, err)
	require.False(t, stats.Bootstrapping)
	require.NotNil(t, stats.Summary)
	require.Equal(t, 1, stats.Summary.GlobalReadyAccountCount, "startup bootstrap 完成后，即使还没有 active bucket，OPS summary 也应反映已 ready 的全局账号")
}

func TestOpsServiceGetOpenAIWarmPoolStats_ShowsBucketDuringRefillWithoutAccess(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	groupID := int64(93024)
	group := &Group{ID: groupID, Name: "Refill Visible Group", Platform: PlatformOpenAI}
	accounts := []Account{{ID: 93241, Name: "refill-visible", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, Groups: []*Group{group}}}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	waitForStartupBootstrapToSettle(t, pool)

	now := time.Now()
	pool.bucketState(groupID).lastRefill.Store(now.UnixNano())

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)
	require.NoError(t, err)
	require.Len(t, stats.Buckets, 1, "最近补池过的分组在尚无真实访问时也应可见")
	require.Equal(t, groupID, stats.Buckets[0].GroupID)
	require.Equal(t, 1, stats.Buckets[0].SchedulableAccounts)
	require.Zero(t, stats.Buckets[0].BucketReadyAccounts)
	require.Nil(t, stats.Buckets[0].LastAccessAt)
	require.NotNil(t, stats.Buckets[0].LastRefillAt)
}

func TestOpsServiceGetOpenAIWarmPoolStats_ShowsStartupGroupCoverageWithoutAccess(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalTargetSize = 1
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalRefillBelow = 1
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalRefillCooldownSeconds = 0
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalRefillIntervalSeconds = 3600
	groupID := int64(93034)
	group := &Group{ID: groupID, Name: "Startup Visible Group", Platform: PlatformOpenAI}
	accounts := []Account{{ID: 93341, Name: "startup-visible", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, Groups: []*Group{group}}}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.settingService = NewSettingService(&warmPoolSettingRepoStub{values: map[string]string{
		SettingKeyOpenAIWarmPoolStartupGroupIDs: "93034",
	}}, cfg)
	openAIWarmPoolSF.Forget("openai_warm_pool")
	openAIWarmPoolCache.Store((*cachedOpenAIWarmPoolSettings)(nil))
	defer func() {
		openAIWarmPoolSF.Forget("openai_warm_pool")
		openAIWarmPoolCache.Store((*cachedOpenAIWarmPoolSettings)(nil))
	}()
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()

	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	require.Eventually(t, func() bool {
		return pool.countWarmReady(cloneAccounts(accounts)) == 1 &&
			pool.countBucketWarmReady(groupID, cloneAccounts(accounts)) >= cfg.Gateway.OpenAIWS.AccountWarmPool.BucketSyncFillMin
	}, time.Second, 10*time.Millisecond)

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, stats.Summary)
	require.Equal(t, 1, stats.Summary.GlobalReadyAccountCount)
	require.Equal(t, 1, stats.Summary.ActiveGroupCount, "startup 预热组在无人访问时也应继续参与 OPS 覆盖统计")
	require.Len(t, stats.GlobalCoverages, 1)
	require.Equal(t, groupID, stats.GlobalCoverages[0].GroupID)
	require.Equal(t, 1, stats.GlobalCoverages[0].CoverageCount)
	require.Len(t, stats.Buckets, 1, "startup 预热组在无人访问时也应出现在分组池列表中")
	require.Equal(t, groupID, stats.Buckets[0].GroupID)
	require.Equal(t, 1, stats.Buckets[0].SchedulableAccounts)
	require.GreaterOrEqual(t, stats.Buckets[0].BucketReadyAccounts, cfg.Gateway.OpenAIWS.AccountWarmPool.BucketSyncFillMin)
}

func TestOpsServiceGetOpenAIWarmPoolStats_ReleasesInactiveStartupGroupsWhenEnabled(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalTargetSize = 1
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalRefillBelow = 1
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalRefillCooldownSeconds = 0
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalRefillIntervalSeconds = 3600
	groupID := int64(93044)
	group := &Group{ID: groupID, Name: "Startup Releasable Group", Platform: PlatformOpenAI}
	accounts := []Account{{ID: 93441, Name: "startup-release", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, Groups: []*Group{group}}}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.settingService = NewSettingService(&warmPoolSettingRepoStub{values: map[string]string{
		SettingKeyOpenAIWarmPoolStartupGroupIDs:              "93044",
		SettingKeyOpenAIWarmPoolReleaseInactiveStartupGroups: "true",
	}}, cfg)
	openAIWarmPoolSF.Forget("openai_warm_pool")
	openAIWarmPoolCache.Store((*cachedOpenAIWarmPoolSettings)(nil))
	defer func() {
		openAIWarmPoolSF.Forget("openai_warm_pool")
		openAIWarmPoolCache.Store((*cachedOpenAIWarmPoolSettings)(nil))
	}()
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()

	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	require.Eventually(t, func() bool {
		return pool.countWarmReady(cloneAccounts(accounts)) == 1
	}, time.Second, 10*time.Millisecond)
	waitForStartupBootstrapToSettle(t, pool)
	staleAt := time.Now().Add(-pool.config().ActiveBucketTTL - time.Second)
	bucket := pool.bucketState(groupID)
	bucket.lastAccess.Store(staleAt.UnixNano())
	bucket.lastRefill.Store(staleAt.UnixNano())

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, stats.Summary)
	require.Equal(t, 1, stats.Summary.GlobalReadyAccountCount)
	require.Zero(t, stats.Summary.ActiveGroupCount, "启用后，闲置 startup 预热组不应继续参与 OPS 覆盖统计")
	require.Len(t, stats.GlobalCoverages, 0)
	require.Len(t, stats.Buckets, 0, "启用后，闲置 startup 预热组不应继续出现在分组池列表中")
}

func TestOpsServiceGetOpenAIWarmPoolStats_DoesNotReuseReaderReadyCacheAcrossReaderChanges(t *testing.T) {
	ctx := context.Background()
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	groupID := int64(93005)
	group := &Group{ID: groupID, Name: "Reader Ready Group", Platform: PlatformOpenAI}
	accounts := []Account{{ID: 93051, Name: "reader-ready-account", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, Groups: []*Group{group}}}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	waitForStartupBootstrapToSettle(t, pool)

	now := time.Now()
	pool.accountState(93051).finishSuccess(now, pool.config().GlobalEntryTTL)
	require.True(t, pool.bucketState(groupID).promote(93051, now, pool.config().BucketEntryTTL))
	pool.bucketState(groupID).lastAccess.Store(now.UnixNano())

	opsSvc := &OpsService{cfg: cfg, openAIGatewayService: svc}
	stats, err := opsSvc.GetOpenAIWarmPoolStats(ctx, nil)
	require.NoError(t, err)
	require.True(t, stats.ReaderReady)

	svc.SetOpenAIWarmPoolUsageReader(nil)
	stats, err = opsSvc.GetOpenAIWarmPoolStats(ctx, nil)
	require.NoError(t, err)
	require.False(t, stats.ReaderReady, "reader 状态变化后不应继续复用旧的 warm-pool 结果缓存")
}
