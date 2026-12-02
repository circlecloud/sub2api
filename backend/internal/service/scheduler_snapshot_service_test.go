package service

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type schedulerSnapshotGroupRepoStub struct {
	GroupRepository
	groupIDs []int64
}

func (s *schedulerSnapshotGroupRepoStub) ListActiveIDs(context.Context) ([]int64, error) {
	return append([]int64(nil), s.groupIDs...), nil
}

type schedulerSnapshotTimeoutCacheStub struct {
	SchedulerCache
	mu           sync.Mutex
	readTimeout  time.Duration
	writeTimeout time.Duration
	blockRead    bool
	blockWrite   bool
}

func (s *schedulerSnapshotTimeoutCacheStub) captureDeadline(ctx context.Context) time.Duration {
	if ctx == nil {
		return 0
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return 0
	}
	remaining := time.Until(deadline)
	if remaining < 0 {
		return 0
	}
	return remaining
}

func (s *schedulerSnapshotTimeoutCacheStub) GetSnapshot(ctx context.Context, _ SchedulerBucket) ([]*Account, bool, error) {
	s.mu.Lock()
	s.readTimeout = s.captureDeadline(ctx)
	blockRead := s.blockRead
	s.mu.Unlock()
	if blockRead {
		<-ctx.Done()
		return nil, false, ctx.Err()
	}
	return nil, false, nil
}

func (s *schedulerSnapshotTimeoutCacheStub) CaptureBucketWriteToken(_ context.Context, bucket SchedulerBucket) (SchedulerBucketWriteToken, error) {
	return SchedulerBucketWriteToken{Bucket: bucket, Epoch: 1}, nil
}

func (s *schedulerSnapshotTimeoutCacheStub) SetSnapshot(ctx context.Context, _ SchedulerBucket, _ SchedulerBucketWriteToken, _ []Account) error {
	s.mu.Lock()
	s.writeTimeout = s.captureDeadline(ctx)
	blockWrite := s.blockWrite
	s.mu.Unlock()
	if blockWrite {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func (s *schedulerSnapshotTimeoutCacheStub) GetAccount(ctx context.Context, _ int64) (*Account, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s *schedulerSnapshotTimeoutCacheStub) SetAccount(context.Context, *Account) error { return nil }
func (s *schedulerSnapshotTimeoutCacheStub) DeleteAccount(context.Context, int64) error { return nil }
func (s *schedulerSnapshotTimeoutCacheStub) DeleteAccounts(context.Context, []int64) error {
	return nil
}
func (s *schedulerSnapshotTimeoutCacheStub) UpdateLastUsed(context.Context, map[int64]time.Time) error {
	return nil
}
func (s *schedulerSnapshotTimeoutCacheStub) TryLockBucket(context.Context, SchedulerBucket, time.Duration) (bool, error) {
	return true, nil
}
func (s *schedulerSnapshotTimeoutCacheStub) UnlockBucket(context.Context, SchedulerBucket) error {
	return nil
}
func (s *schedulerSnapshotTimeoutCacheStub) ListBuckets(context.Context) ([]SchedulerBucket, error) {
	return nil, nil
}
func (s *schedulerSnapshotTimeoutCacheStub) GetOutboxWatermark(context.Context) (int64, error) {
	return 0, nil
}
func (s *schedulerSnapshotTimeoutCacheStub) SetOutboxWatermark(context.Context, int64) error {
	return nil
}

func (s *schedulerSnapshotTimeoutCacheStub) observedReadTimeout() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readTimeout
}

func (s *schedulerSnapshotTimeoutCacheStub) observedWriteTimeout() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeTimeout
}

type schedulerSnapshotOutboxCacheStub struct {
	SchedulerCache
	mu                sync.Mutex
	watermark         int64
	setWatermarkCalls int
	buckets           []SchedulerBucket
}

func (s *schedulerSnapshotOutboxCacheStub) GetSnapshot(context.Context, SchedulerBucket) ([]*Account, bool, error) {
	return nil, false, nil
}

func (s *schedulerSnapshotOutboxCacheStub) CaptureBucketWriteToken(_ context.Context, bucket SchedulerBucket) (SchedulerBucketWriteToken, error) {
	return SchedulerBucketWriteToken{Bucket: bucket, Epoch: 1}, nil
}

func (s *schedulerSnapshotOutboxCacheStub) SetSnapshot(context.Context, SchedulerBucket, SchedulerBucketWriteToken, []Account) error {
	return nil
}

func (s *schedulerSnapshotOutboxCacheStub) GetAccount(context.Context, int64) (*Account, error) {
	return nil, nil
}

func (s *schedulerSnapshotOutboxCacheStub) SetAccount(context.Context, *Account) error    { return nil }
func (s *schedulerSnapshotOutboxCacheStub) DeleteAccount(context.Context, int64) error    { return nil }
func (s *schedulerSnapshotOutboxCacheStub) DeleteAccounts(context.Context, []int64) error { return nil }
func (s *schedulerSnapshotOutboxCacheStub) UpdateLastUsed(context.Context, map[int64]time.Time) error {
	return nil
}
func (s *schedulerSnapshotOutboxCacheStub) TryLockBucket(context.Context, SchedulerBucket, time.Duration) (bool, error) {
	return true, nil
}
func (s *schedulerSnapshotOutboxCacheStub) UnlockBucket(context.Context, SchedulerBucket) error {
	return nil
}
func (s *schedulerSnapshotOutboxCacheStub) ListBuckets(ctx context.Context) ([]SchedulerBucket, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]SchedulerBucket(nil), s.buckets...), nil
}
func (s *schedulerSnapshotOutboxCacheStub) GetOutboxWatermark(ctx context.Context) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.watermark, nil
}
func (s *schedulerSnapshotOutboxCacheStub) SetOutboxWatermark(ctx context.Context, id int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.watermark = id
	s.setWatermarkCalls++
	return nil
}

func (s *schedulerSnapshotOutboxCacheStub) observedWatermark() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.watermark
}

func (s *schedulerSnapshotOutboxCacheStub) observedSetWatermarkCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setWatermarkCalls
}

type schedulerSnapshotOutboxRepoStub struct {
	SchedulerOutboxRepository
	events []SchedulerOutboxEvent
	maxID  int64
}

func (s *schedulerSnapshotOutboxRepoStub) ListAfterAndReleaseDedup(ctx context.Context, afterID int64, limit int) ([]SchedulerOutboxEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		return nil, nil
	}
	out := make([]SchedulerOutboxEvent, 0, len(s.events))
	for _, event := range s.events {
		if event.ID <= afterID {
			continue
		}
		out = append(out, event)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *schedulerSnapshotOutboxRepoStub) FirstCreatedAtAfter(ctx context.Context, afterID int64) (time.Time, bool, error) {
	if err := ctx.Err(); err != nil {
		return time.Time{}, false, err
	}
	for _, event := range s.events {
		if event.ID > afterID {
			return event.CreatedAt, true, nil
		}
	}
	return time.Time{}, false, nil
}

func (s *schedulerSnapshotOutboxRepoStub) MaxID(ctx context.Context) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return s.maxID, nil
}

func (s *schedulerSnapshotOutboxRepoStub) DeleteConsumedUpTo(ctx context.Context, watermark int64, limit int) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return 0, nil
}

func (s *schedulerSnapshotOutboxRepoStub) TryAcquireCleanupLock(ctx context.Context) (SchedulerOutboxCleanupLease, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	return nil, false, nil
}

type delayedSchedulerSnapshotAccountRepo struct {
	stubOpenAIAccountRepo
	delay time.Duration
}

func (r *delayedSchedulerSnapshotAccountRepo) wait(ctx context.Context) error {
	if r.delay <= 0 {
		return nil
	}
	select {
	case <-time.After(r.delay):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r stubOpenAIAccountRepo) ListModelAvailabilityCandidates(ctx context.Context, groupID *int64, platforms []string, includeGrouped bool) ([]Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var accounts []Account
	for _, account := range r.accounts {
		if account.Status != StatusActive || !account.Schedulable || !slices.Contains(platforms, account.Platform) {
			continue
		}
		if groupID != nil {
			var ok bool
			account, ok = r.accountForGroupQuery(account, *groupID)
			if !ok {
				continue
			}
		} else if !includeGrouped && (len(account.GroupIDs) > 0 || len(account.Groups) > 0 || len(account.AccountGroups) > 0) {
			continue
		}
		accounts = append(accounts, account)
	}
	return accounts, nil
}

func (r *delayedSchedulerSnapshotAccountRepo) ListModelAvailabilityCandidates(ctx context.Context, groupID *int64, platforms []string, includeGrouped bool) ([]Account, error) {
	if err := r.wait(ctx); err != nil {
		return nil, err
	}
	return r.stubOpenAIAccountRepo.ListModelAvailabilityCandidates(ctx, groupID, platforms, includeGrouped)
}

func (r *delayedSchedulerSnapshotAccountRepo) ListSchedulableByPlatform(ctx context.Context, platform string) ([]Account, error) {
	if err := r.wait(ctx); err != nil {
		return nil, err
	}
	return r.stubOpenAIAccountRepo.ListSchedulableByPlatform(ctx, platform)
}

func (r *delayedSchedulerSnapshotAccountRepo) ListSchedulableUngroupedByPlatform(ctx context.Context, platform string) ([]Account, error) {
	if err := r.wait(ctx); err != nil {
		return nil, err
	}
	return r.stubOpenAIAccountRepo.ListSchedulableUngroupedByPlatform(ctx, platform)
}

type warmPoolFreshLookupErrorRepo struct {
	stubOpenAIAccountRepo
	err error
}

func (r *warmPoolFreshLookupErrorRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.stubOpenAIAccountRepo.GetByID(ctx, id)
}

type schedulerSnapshotAccountSyncCacheStub struct {
	SchedulerCache
	setAccounts  []*Account
	setSnapshots map[string][]Account
	getSnapshots map[string][]Account
	setBuckets   []SchedulerBucket
}

func (s *schedulerSnapshotAccountSyncCacheStub) GetSnapshot(_ context.Context, bucket SchedulerBucket) ([]*Account, bool, error) {
	if s.getSnapshots == nil {
		return nil, false, nil
	}
	accounts, ok := s.getSnapshots[bucket.String()]
	if !ok {
		return nil, false, nil
	}
	result := make([]*Account, 0, len(accounts))
	for i := range accounts {
		account := accounts[i]
		result = append(result, &account)
	}
	return result, true, nil
}
func (s *schedulerSnapshotAccountSyncCacheStub) CaptureBucketWriteToken(_ context.Context, bucket SchedulerBucket) (SchedulerBucketWriteToken, error) {
	return SchedulerBucketWriteToken{Bucket: bucket, Epoch: 1}, nil
}

func (s *schedulerSnapshotAccountSyncCacheStub) SetSnapshot(_ context.Context, bucket SchedulerBucket, _ SchedulerBucketWriteToken, accounts []Account) error {
	if s.setSnapshots == nil {
		s.setSnapshots = make(map[string][]Account)
	}
	copied := append([]Account(nil), accounts...)
	s.setSnapshots[bucket.String()] = copied
	s.setBuckets = append(s.setBuckets, bucket)
	return nil
}
func (s *schedulerSnapshotAccountSyncCacheStub) GetAccount(context.Context, int64) (*Account, error) {
	return nil, nil
}
func (s *schedulerSnapshotAccountSyncCacheStub) SetAccount(_ context.Context, account *Account) error {
	if account != nil {
		copied := *account
		s.setAccounts = append(s.setAccounts, &copied)
	}
	return nil
}
func (s *schedulerSnapshotAccountSyncCacheStub) DeleteAccount(context.Context, int64) error {
	return nil
}
func (s *schedulerSnapshotAccountSyncCacheStub) DeleteAccounts(context.Context, []int64) error {
	return nil
}
func (s *schedulerSnapshotAccountSyncCacheStub) UpdateLastUsed(context.Context, map[int64]time.Time) error {
	return nil
}
func (s *schedulerSnapshotAccountSyncCacheStub) TryLockBucket(context.Context, SchedulerBucket, time.Duration) (bool, error) {
	return true, nil
}
func (s *schedulerSnapshotAccountSyncCacheStub) UnlockBucket(context.Context, SchedulerBucket) error {
	return nil
}
func (s *schedulerSnapshotAccountSyncCacheStub) ListBuckets(context.Context) ([]SchedulerBucket, error) {
	return nil, nil
}
func (s *schedulerSnapshotAccountSyncCacheStub) GetOutboxWatermark(context.Context) (int64, error) {
	return 0, nil
}
func (s *schedulerSnapshotAccountSyncCacheStub) SetOutboxWatermark(context.Context, int64) error {
	return nil
}

type noRebuildSchedulerSnapshotRepo struct {
	stubOpenAIAccountRepo
	listCalls atomic.Int32
}

func (r *noRebuildSchedulerSnapshotRepo) ListModelAvailabilityCandidates(ctx context.Context, groupID *int64, platforms []string, includeGrouped bool) ([]Account, error) {
	r.listCalls.Add(1)
	return r.stubOpenAIAccountRepo.ListModelAvailabilityCandidates(ctx, groupID, platforms, includeGrouped)
}

func (r *noRebuildSchedulerSnapshotRepo) ListSchedulableByGroupIDAndPlatform(ctx context.Context, groupID int64, platform string) ([]Account, error) {
	r.listCalls.Add(1)
	return r.stubOpenAIAccountRepo.ListSchedulableByGroupIDAndPlatform(ctx, groupID, platform)
}

func (r *noRebuildSchedulerSnapshotRepo) ListSchedulableByGroupIDAndPlatforms(ctx context.Context, groupID int64, platforms []string) ([]Account, error) {
	r.listCalls.Add(1)
	return r.stubOpenAIAccountRepo.ListSchedulableByGroupIDAndPlatforms(ctx, groupID, platforms)
}

func (r *noRebuildSchedulerSnapshotRepo) ListSchedulableByPlatform(ctx context.Context, platform string) ([]Account, error) {
	r.listCalls.Add(1)
	return r.stubOpenAIAccountRepo.ListSchedulableByPlatform(ctx, platform)
}

func (r *noRebuildSchedulerSnapshotRepo) ListSchedulableByPlatforms(ctx context.Context, platforms []string) ([]Account, error) {
	r.listCalls.Add(1)
	return r.stubOpenAIAccountRepo.ListSchedulableByPlatforms(ctx, platforms)
}

func (r *noRebuildSchedulerSnapshotRepo) ListSchedulableUngroupedByPlatform(ctx context.Context, platform string) ([]Account, error) {
	r.listCalls.Add(1)
	return r.stubOpenAIAccountRepo.ListSchedulableUngroupedByPlatform(ctx, platform)
}

func (r *noRebuildSchedulerSnapshotRepo) ListSchedulableUngroupedByPlatforms(ctx context.Context, platforms []string) ([]Account, error) {
	r.listCalls.Add(1)
	return r.stubOpenAIAccountRepo.ListSchedulableUngroupedByPlatforms(ctx, platforms)
}

type failingSchedulerObserver struct {
	calls atomic.Int32
	err   error
}

func (o *failingSchedulerObserver) HandleSchedulerOutboxEvent(ctx context.Context, event SchedulerOutboxEvent) error {
	o.calls.Add(1)
	return o.err
}

func TestSchedulerSnapshotCandidateRepoKeepsConfiguredPool(t *testing.T) {
	future := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Hour)
	repo := stubOpenAIAccountRepo{accounts: []Account{
		{ID: 99101, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, GroupIDs: []int64{99}, RateLimitResetAt: &future},
		{ID: 99102, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, GroupIDs: []int64{99}, TempUnschedulableUntil: &future},
		{ID: 99103, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, GroupIDs: []int64{99}, OverloadUntil: &future},
		{ID: 99104, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, GroupIDs: []int64{99}, AutoPauseOnExpired: true, ExpiresAt: &past},
		{ID: 99105, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true},
		{ID: 99106, Platform: PlatformKiro, Status: StatusActive, Schedulable: true, GroupIDs: []int64{99}},
		{ID: 99107, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, GroupIDs: []int64{100}},
		{ID: 99108, Platform: PlatformOpenAI, Status: "disabled", Schedulable: true, GroupIDs: []int64{99}},
		{ID: 99109, Platform: PlatformOpenAI, Status: StatusActive, GroupIDs: []int64{99}},
	}}
	ctx := context.Background()
	groupID := int64(99)
	accounts, err := repo.ListModelAvailabilityCandidates(ctx, &groupID, []string{PlatformOpenAI}, false)
	require.NoError(t, err)
	require.Equal(t, []int64{99101, 99102, 99103, 99104}, schedulerSnapshotTestAccountIDs(accounts), "配置池保留限时封禁账号")
	accounts, err = repo.ListModelAvailabilityCandidates(ctx, nil, []string{PlatformOpenAI}, false)
	require.NoError(t, err)
	require.Equal(t, []int64{99105}, schedulerSnapshotTestAccountIDs(accounts), "普通无组查询只返回未绑定账号")
	accounts, err = repo.ListModelAvailabilityCandidates(ctx, nil, []string{PlatformOpenAI}, true)
	require.NoError(t, err)
	require.Equal(t, []int64{99101, 99102, 99103, 99104, 99105, 99107}, schedulerSnapshotTestAccountIDs(accounts), "简单模式同时包含已分组账号")
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = repo.ListModelAvailabilityCandidates(canceled, &groupID, []string{PlatformOpenAI}, false)
	require.ErrorIs(t, err, context.Canceled)
}

func TestSchedulerSnapshotService_HandleAccountEvent_SyncsAccountAndRebuildsCapabilityBuckets(t *testing.T) {
	cfg := newOpenAIWarmPoolTestConfig()
	groupID := int64(9901)
	accountID := int64(99001)
	fireFlyID := int64(99002)
	repo := &noRebuildSchedulerSnapshotRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{
		{
			ID:          accountID,
			Name:        "acc-99001",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			GroupIDs:    []int64{groupID},
			Groups:      []*Group{{ID: groupID, Name: "G9901", Platform: PlatformOpenAI}},
		},
		{
			ID:          fireFlyID,
			Name:        "firefly-99002",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeFireFly,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			GroupIDs:    []int64{groupID},
			Groups:      []*Group{{ID: groupID, Name: "G9901", Platform: PlatformOpenAI}},
		},
	}}}
	cache := &schedulerSnapshotAccountSyncCacheStub{}
	svc := NewSchedulerSnapshotService(cache, nil, repo, nil, cfg)

	err := svc.handleAccountEvent(context.Background(), &accountID, nil, nil)
	require.NoError(t, err)
	require.Len(t, cache.setAccounts, 1)
	require.Equal(t, accountID, cache.setAccounts[0].ID)
	require.Greater(t, repo.listCalls.Load(), int32(0), "普通 account_changed 事件应触发相关 bucket 重建")

	textBucket := SchedulerBucket{GroupID: groupID, Platform: PlatformOpenAI, Mode: SchedulerModeSingle, Capability: AccountInterfaceCapabilityText}
	imageBucket := SchedulerBucket{GroupID: groupID, Platform: PlatformOpenAI, Mode: SchedulerModeSingle, Capability: AccountInterfaceCapabilityOpenAIImages}
	webBackendBucket := SchedulerBucket{GroupID: groupID, Platform: PlatformOpenAI, Mode: SchedulerModeSingle, Capability: AccountInterfaceCapabilityOpenAIWebBackend}
	require.Contains(t, cache.setSnapshots, textBucket.String())
	require.Contains(t, cache.setSnapshots, imageBucket.String())
	require.Contains(t, cache.setSnapshots, webBackendBucket.String())
	require.Equal(t, []int64{accountID}, schedulerSnapshotTestAccountIDs(cache.setSnapshots[textBucket.String()]))
	require.Equal(t, []int64{accountID, fireFlyID}, schedulerSnapshotTestAccountIDs(cache.setSnapshots[imageBucket.String()]))
	require.Empty(t, schedulerSnapshotTestAccountIDs(cache.setSnapshots[webBackendBucket.String()]))
}

func TestSchedulerSnapshotService_ListSchedulableAccountsForCapability_LoadsOpenAIImagesFromDB(t *testing.T) {
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.Scheduling.DbFallbackEnabled = true
	cfg.Gateway.Scheduling.DbFallbackTimeoutSeconds = 5
	groupID := int64(9903)
	group := &Group{ID: groupID, Name: "G9903", Platform: PlatformOpenAI}
	fireFly := Account{ID: 99031, Name: "firefly-99031", Platform: PlatformOpenAI, Type: AccountTypeFireFly, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Groups: []*Group{group}}
	text := Account{ID: 99032, Name: "text-99032", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Groups: []*Group{group}}
	cache := &schedulerSnapshotTimeoutCacheStub{}
	svc := NewSchedulerSnapshotService(cache, nil, &warmPoolFreshLookupErrorRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{fireFly, text}}}, nil, cfg)

	accounts, useMixed, err := svc.ListSchedulableAccountsForCapability(context.Background(), &groupID, PlatformOpenAI, false, AccountInterfaceCapabilityOpenAIImages)
	require.NoError(t, err)
	require.False(t, useMixed)
	require.Equal(t, []int64{fireFly.ID, text.ID}, schedulerSnapshotTestAccountIDs(accounts))
}

func TestSchedulerSnapshotService_ListSchedulableAccountsForCapability_TextExcludesOpenAIWebAccounts(t *testing.T) {
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.Scheduling.DbFallbackEnabled = true
	cfg.Gateway.Scheduling.DbFallbackTimeoutSeconds = 5
	groupID := int64(9904)
	group := &Group{ID: groupID, Name: "G9904", Platform: PlatformOpenAI}
	accounts := []Account{
		{ID: 99041, Name: "oauth-99041", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Groups: []*Group{group}},
		{ID: 99042, Name: "web-99042", Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Groups: []*Group{group}},
	}
	cache := &schedulerSnapshotAccountSyncCacheStub{}
	svc := NewSchedulerSnapshotService(cache, nil, &warmPoolFreshLookupErrorRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: accounts}}, nil, cfg)

	result, useMixed, err := svc.ListSchedulableAccountsForCapability(context.Background(), &groupID, PlatformOpenAI, false, AccountInterfaceCapabilityText)
	require.NoError(t, err)
	require.False(t, useMixed)
	require.Equal(t, []int64{99041}, schedulerSnapshotTestAccountIDs(result))
	require.Equal(t, []int64{99041}, schedulerSnapshotTestAccountIDs(cache.setSnapshots[SchedulerBucket{GroupID: groupID, Platform: PlatformOpenAI, Mode: SchedulerModeSingle, Capability: AccountInterfaceCapabilityText}.String()]))
}

func TestSchedulerSnapshotService_ListSchedulableAccountsForCapability_TextFiltersOpenAIWebAccountsFromCache(t *testing.T) {
	cfg := newOpenAIWarmPoolTestConfig()
	groupID := int64(9907)
	bucket := SchedulerBucket{GroupID: groupID, Platform: PlatformOpenAI, Mode: SchedulerModeSingle, Capability: AccountInterfaceCapabilityText}
	cache := &schedulerSnapshotAccountSyncCacheStub{
		getSnapshots: map[string][]Account{
			bucket.String(): {
				{ID: 99071, Name: "oauth-99071", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}},
				{ID: 99072, Name: "web-99072", Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}},
			},
		},
	}
	svc := NewSchedulerSnapshotService(cache, nil, nil, nil, cfg)

	result, useMixed, err := svc.ListSchedulableAccountsForCapability(context.Background(), &groupID, PlatformOpenAI, false, AccountInterfaceCapabilityText)
	require.NoError(t, err)
	require.False(t, useMixed)
	require.Equal(t, []int64{99071}, schedulerSnapshotTestAccountIDs(result))
}

func TestSchedulerSnapshotService_DefaultBuckets_IncludeOpenAITextImagesAndWebBackendCapabilities(t *testing.T) {
	svc := NewSchedulerSnapshotService(nil, nil, nil, nil, newOpenAIWarmPoolTestConfig())

	buckets, err := svc.defaultBuckets(context.Background())
	require.NoError(t, err)

	for _, capability := range []AccountInterfaceCapability{
		AccountInterfaceCapabilityText,
		AccountInterfaceCapabilityOpenAIChat,
		AccountInterfaceCapabilityOpenAIResponses,
		AccountInterfaceCapabilityOpenAIImages,
		AccountInterfaceCapabilityOpenAIWebBackend,
		AccountInterfaceCapabilityOpenAICompact,
		AccountInterfaceCapabilityOpenAIWebSocket,
		AccountInterfaceCapabilityOpenAIPrevious,
	} {
		require.Contains(t, buckets, SchedulerBucket{GroupID: 0, Platform: PlatformOpenAI, Mode: SchedulerModeSingle, Capability: capability})
		require.Contains(t, buckets, SchedulerBucket{GroupID: 0, Platform: PlatformOpenAI, Mode: SchedulerModeForced, Capability: capability})
	}
}

func schedulerSnapshotTestAccountIDs(accounts []Account) []int64 {
	ids := make([]int64, 0, len(accounts))
	for _, account := range accounts {
		ids = append(ids, account.ID)
	}
	return ids
}

func TestSchedulerSnapshotService_GetAccount_FallbackSyncsSingleAccountCache(t *testing.T) {
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.Scheduling.DbFallbackEnabled = true
	cfg.Gateway.Scheduling.DbFallbackTimeoutSeconds = 5
	accountID := int64(99011)
	cache := &schedulerSnapshotAccountSyncCacheStub{}
	repo := &warmPoolFreshLookupErrorRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:          accountID,
		Name:        "acc-99011",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "sk-test-secret"},
		Extra:       map[string]any{"privacy_mode": PrivacyModeTrainingOff},
	}}}}
	svc := NewSchedulerSnapshotService(cache, nil, repo, nil, cfg)

	account, err := svc.GetAccount(context.Background(), accountID)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, accountID, account.ID)
	require.Equal(t, "sk-test-secret", account.GetCredential("api_key"))
	require.Len(t, cache.setAccounts, 1)
	require.Equal(t, accountID, cache.setAccounts[0].ID)
	require.Equal(t, "sk-test-secret", cache.setAccounts[0].GetCredential("api_key"))
}

func TestSchedulerSnapshotService_ListSchedulableAccounts_FastFailsCacheTimeouts(t *testing.T) {
	oldCacheReadTimeout := schedulerCacheReadTimeout
	oldCacheWriteTimeout := schedulerCacheWriteTimeout
	oldSnapshotReadTimeout := schedulerSnapshotReadTimeout
	oldSnapshotWriteTimeout := schedulerSnapshotWriteTimeout
	schedulerCacheReadTimeout = 10 * time.Millisecond
	schedulerCacheWriteTimeout = 20 * time.Millisecond
	schedulerSnapshotReadTimeout = 40 * time.Millisecond
	schedulerSnapshotWriteTimeout = 40 * time.Millisecond
	defer func() {
		schedulerCacheReadTimeout = oldCacheReadTimeout
		schedulerCacheWriteTimeout = oldCacheWriteTimeout
		schedulerSnapshotReadTimeout = oldSnapshotReadTimeout
		schedulerSnapshotWriteTimeout = oldSnapshotWriteTimeout
	}()

	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.Scheduling.DbFallbackEnabled = true
	cfg.Gateway.Scheduling.DbFallbackTimeoutSeconds = 5
	groupID := int64(9801)
	group := &Group{ID: groupID, Name: "G9801", Platform: PlatformOpenAI}
	accounts := []Account{{ID: 98001, Name: "acc-98001", Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, Concurrency: 1, Groups: []*Group{group}, GroupIDs: []int64{groupID}}}
	cache := &schedulerSnapshotTimeoutCacheStub{blockRead: true, blockWrite: true}
	svc := NewSchedulerSnapshotService(cache, nil, &warmPoolFreshLookupErrorRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: accounts}}, nil, cfg)

	start := time.Now()
	result, useMixed, err := svc.ListSchedulableAccounts(context.Background(), &groupID, PlatformOpenAI, false)
	elapsed := time.Since(start)

	require.NoError(t, err)
	require.False(t, useMixed)
	require.Len(t, result, 1)
	require.Equal(t, int64(98001), result[0].ID)
	require.Less(t, elapsed, 500*time.Millisecond, "Redis 卡住时应快速降级到 DB，而不是等待多秒 socket timeout")
	require.NotZero(t, cache.observedReadTimeout())
	require.NotZero(t, cache.observedWriteTimeout())
	require.Greater(t, cache.observedReadTimeout(), schedulerCacheReadTimeout, "快照读取应使用专用读超时，而不是单键缓存读超时")
	require.LessOrEqual(t, cache.observedReadTimeout(), schedulerSnapshotReadTimeout+20*time.Millisecond)
	require.LessOrEqual(t, cache.observedWriteTimeout(), schedulerSnapshotWriteTimeout+20*time.Millisecond)
}

func TestSchedulerSnapshotService_ListSchedulableAccounts_SkipsFallbackCacheWriteForLargeBuckets(t *testing.T) {
	oldMaxItems := schedulerSnapshotSyncWriteMaxItems
	schedulerSnapshotSyncWriteMaxItems = 1
	defer func() { schedulerSnapshotSyncWriteMaxItems = oldMaxItems }()

	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.Scheduling.DbFallbackEnabled = true
	cfg.Gateway.Scheduling.DbFallbackTimeoutSeconds = 5
	groupID := int64(98015)
	group := &Group{ID: groupID, Name: "G98015", Platform: PlatformOpenAI}
	accounts := []Account{
		{ID: 98011, Name: "acc-98011", Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, Concurrency: 1, Groups: []*Group{group}, GroupIDs: []int64{groupID}},
		{ID: 98012, Name: "acc-98012", Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, Concurrency: 1, Groups: []*Group{group}, GroupIDs: []int64{groupID}},
	}
	cache := &schedulerSnapshotTimeoutCacheStub{}
	svc := NewSchedulerSnapshotService(cache, nil, &warmPoolFreshLookupErrorRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: accounts}}, nil, cfg)

	result, useMixed, err := svc.ListSchedulableAccounts(context.Background(), &groupID, PlatformOpenAI, false)
	require.NoError(t, err)
	require.False(t, useMixed)
	require.Len(t, result, len(accounts))
	require.Zero(t, cache.observedWriteTimeout(), "超大 bucket 的请求链路回源不应同步回写快照缓存")
}

func TestSchedulerSnapshotService_RebuildBucket_UsesSnapshotWriteTimeout(t *testing.T) {
	oldCacheWriteTimeout := schedulerCacheWriteTimeout
	oldSnapshotWriteTimeout := schedulerSnapshotWriteTimeout
	oldRebuildLoadTimeout := schedulerSnapshotRebuildLoadTimeout
	schedulerCacheWriteTimeout = 10 * time.Millisecond
	schedulerSnapshotWriteTimeout = 40 * time.Millisecond
	schedulerSnapshotRebuildLoadTimeout = 100 * time.Millisecond
	defer func() {
		schedulerCacheWriteTimeout = oldCacheWriteTimeout
		schedulerSnapshotWriteTimeout = oldSnapshotWriteTimeout
		schedulerSnapshotRebuildLoadTimeout = oldRebuildLoadTimeout
	}()

	cfg := newOpenAIWarmPoolTestConfig()
	groupID := int64(9802)
	group := &Group{ID: groupID, Name: "G9802", Platform: PlatformOpenAI}
	accounts := []Account{{ID: 98002, Name: "acc-98002", Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, Concurrency: 1, Groups: []*Group{group}, GroupIDs: []int64{groupID}}}
	cache := &schedulerSnapshotTimeoutCacheStub{blockWrite: true}
	svc := NewSchedulerSnapshotService(cache, nil, &warmPoolFreshLookupErrorRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: accounts}}, nil, cfg)

	start := time.Now()
	err := svc.rebuildBucket(context.Background(), SchedulerBucket{GroupID: groupID, Platform: PlatformOpenAI, Mode: SchedulerModeSingle}, "test")
	elapsed := time.Since(start)

	require.Error(t, err)
	require.Less(t, elapsed, 500*time.Millisecond, "重建写缓存超时时应尽快返回，而不是被长时间卡住")
	require.NotZero(t, cache.observedWriteTimeout())
	require.Greater(t, cache.observedWriteTimeout(), schedulerCacheWriteTimeout, "重建写缓存应使用专用快照写超时")
	require.LessOrEqual(t, cache.observedWriteTimeout(), schedulerSnapshotWriteTimeout+20*time.Millisecond)
}

func TestSchedulerSnapshotService_PollOutbox_WritesWatermarkWithFreshContext(t *testing.T) {
	oldTimeout := schedulerOutboxPollTimeout
	schedulerOutboxPollTimeout = 20 * time.Millisecond
	defer func() { schedulerOutboxPollTimeout = oldTimeout }()

	cfg := newOpenAIWarmPoolTestConfig()
	accounts := []Account{{ID: 98201, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, Concurrency: 1}}
	cache := &schedulerSnapshotOutboxCacheStub{
		buckets: []SchedulerBucket{{GroupID: 0, Platform: PlatformOpenAI, Mode: SchedulerModeSingle}},
	}
	outboxRepo := &schedulerSnapshotOutboxRepoStub{
		events: []SchedulerOutboxEvent{{ID: 7, EventType: SchedulerOutboxEventFullRebuild, CreatedAt: time.Now()}},
		maxID:  7,
	}
	accountRepo := &delayedSchedulerSnapshotAccountRepo{
		stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: accounts},
		delay:                 30 * time.Millisecond,
	}
	svc := NewSchedulerSnapshotService(cache, outboxRepo, accountRepo, &schedulerSnapshotGroupRepoStub{}, cfg)

	svc.pollOutbox()

	require.Equal(t, int64(7), cache.observedWatermark(), "即使事件处理耗时超过本轮 poll 超时，watermark 也应使用新的上下文成功写入")
	require.Equal(t, 1, cache.observedSetWatermarkCalls())
}

func TestSchedulerSnapshotService_PollOutbox_ObserverFailureDoesNotBlockWatermark(t *testing.T) {
	cfg := newOpenAIWarmPoolTestConfig()
	accounts := []Account{{ID: 98211, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, Concurrency: 1}}
	cache := &schedulerSnapshotOutboxCacheStub{
		buckets: []SchedulerBucket{{GroupID: 0, Platform: PlatformOpenAI, Mode: SchedulerModeSingle}},
	}
	outboxRepo := &schedulerSnapshotOutboxRepoStub{
		events: []SchedulerOutboxEvent{{ID: 8, EventType: SchedulerOutboxEventFullRebuild, CreatedAt: time.Now()}},
		maxID:  8,
	}
	svc := NewSchedulerSnapshotService(cache, outboxRepo, &delayedSchedulerSnapshotAccountRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: accounts}}, &schedulerSnapshotGroupRepoStub{}, cfg)
	observer := &failingSchedulerObserver{err: errors.New("observer down")}
	svc.RegisterObserver(observer)

	require.NotPanics(t, func() { svc.pollOutbox() })
	require.Equal(t, int32(1), observer.calls.Load())
	require.Equal(t, int64(8), cache.observedWatermark(), "observer 失败时也不应阻断主 scheduler watermark 推进")
	require.Equal(t, 1, cache.observedSetWatermarkCalls())
}

func TestOpenAIWarmPoolProbeCandidate_FreshLookupErrorDoesNotPanic(t *testing.T) {
	cfg := newOpenAIWarmPoolTestConfig()
	accounts := []Account{{ID: 98101, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0}}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.accountRepo = &warmPoolFreshLookupErrorRepo{
		stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: accounts},
		err:                   errors.New("fresh lookup failed"),
	}
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()

	require.NotPanics(t, func() {
		result := pool.probeCandidate(context.Background(), 0, &accounts[0], "")
		require.Equal(t, openAIWarmPoolProbeFailedOutcome, result.Outcome)
		require.Equal(t, "fresh_account_lookup_failed", result.Reason)
		require.Error(t, result.Err)
	})
}
