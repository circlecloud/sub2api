package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type openAISnapshotCacheStub struct {
	SchedulerCache
	snapshotAccounts             []*Account
	snapshotAccountsByCapability map[AccountInterfaceCapability][]*Account
	accountsByID                 map[int64]*Account
	snapshotHit                  bool
	snapshotHitsByCapability     map[AccountInterfaceCapability]bool
	seenBuckets                  []SchedulerBucket
	setBuckets                   []SchedulerBucket
}

type schedulerTestOpenAIAccountRepo struct {
	AccountRepository
	accounts []Account
}

type schedulerGetByIDErrorRepo struct {
	schedulerGroupAwareOpenAIAccountRepo
	err error
}

type schedulerGetByIDErrorByIDRepo struct {
	schedulerTestOpenAIAccountRepo
	errs map[int64]error
}

func (r schedulerGetByIDErrorByIDRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	if err := r.errs[id]; err != nil {
		return nil, err
	}
	return r.schedulerTestOpenAIAccountRepo.GetByID(ctx, id)
}

func (r schedulerGetByIDErrorRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.schedulerGroupAwareOpenAIAccountRepo.GetByID(ctx, id)
}

type schedulerRequestAbortQueryAccountRepo struct {
	schedulerTestOpenAIAccountRepo
	queryErr       error
	queryErrAfter  int
	platforms      []string
	platformsByPtr *[]string
}

type schedulerQueryErrorAccountRepo struct {
	schedulerTestOpenAIAccountRepo
	queryErr error
}

func (r schedulerQueryErrorAccountRepo) ListSchedulableByGroupIDAndPlatform(context.Context, int64, string) ([]Account, error) {
	return nil, r.queryErr
}

func (r schedulerQueryErrorAccountRepo) ListSchedulableByPlatform(context.Context, string) ([]Account, error) {
	return nil, r.queryErr
}

func (r schedulerQueryErrorAccountRepo) ListSchedulableUngroupedByPlatform(context.Context, string) ([]Account, error) {
	return nil, r.queryErr
}

func (r schedulerQueryErrorAccountRepo) ListWithFilters(context.Context, pagination.PaginationParams, AccountListFilters) ([]Account, *pagination.PaginationResult, error) {
	return nil, nil, r.queryErr
}

type schedulerDBFallbackQueryErrorRepo struct {
	schedulerTestOpenAIAccountRepo
	err error
}

func (r schedulerDBFallbackQueryErrorRepo) ListSchedulableByGroupIDAndPlatform(context.Context, int64, string) ([]Account, error) {
	return nil, r.err
}

func (r schedulerDBFallbackQueryErrorRepo) ListSchedulableByPlatform(context.Context, string) ([]Account, error) {
	return nil, r.err
}

func (r schedulerDBFallbackQueryErrorRepo) ListSchedulableUngroupedByPlatform(context.Context, string) ([]Account, error) {
	return nil, r.err
}

func (r schedulerRequestAbortQueryAccountRepo) recordPlatform(platform string) []string {
	if r.platformsByPtr != nil {
		*r.platformsByPtr = append(*r.platformsByPtr, platform)
		return *r.platformsByPtr
	}
	r.platforms = append(r.platforms, platform)
	return r.platforms
}

func (r schedulerRequestAbortQueryAccountRepo) shouldFail(platform string) bool {
	platforms := r.recordPlatform(platform)
	if r.queryErrAfter > 0 {
		return len(platforms) > r.queryErrAfter
	}
	return true
}

func (r schedulerRequestAbortQueryAccountRepo) ListSchedulableByGroupIDAndPlatform(ctx context.Context, groupID int64, platform string) ([]Account, error) {
	if ctx.Err() != nil && r.shouldFail(platform) {
		return nil, r.queryErr
	}
	return r.schedulerTestOpenAIAccountRepo.ListSchedulableByGroupIDAndPlatform(ctx, groupID, platform)
}

func (r schedulerRequestAbortQueryAccountRepo) ListSchedulableByPlatform(ctx context.Context, platform string) ([]Account, error) {
	if ctx.Err() != nil && r.shouldFail(platform) {
		return nil, r.queryErr
	}
	return r.schedulerTestOpenAIAccountRepo.ListSchedulableByPlatform(ctx, platform)
}

func (r schedulerRequestAbortQueryAccountRepo) ListSchedulableUngroupedByPlatform(ctx context.Context, platform string) ([]Account, error) {
	if ctx.Err() != nil && r.shouldFail(platform) {
		return nil, r.queryErr
	}
	return r.schedulerTestOpenAIAccountRepo.ListSchedulableUngroupedByPlatform(ctx, platform)
}

func (r schedulerRequestAbortQueryAccountRepo) ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters AccountListFilters) ([]Account, *pagination.PaginationResult, error) {
	if ctx.Err() != nil && r.shouldFail(filters.Platform) {
		return nil, nil, r.queryErr
	}
	return r.schedulerTestOpenAIAccountRepo.ListWithFilters(ctx, params, filters)
}

func (r schedulerTestOpenAIAccountRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	for i := range r.accounts {
		if r.accounts[i].ID == id {
			return &r.accounts[i], nil
		}
	}
	return nil, ErrAccountNotFound
}

func (r schedulerTestOpenAIAccountRepo) hasAnyGroupMetadata() bool {
	for _, acc := range r.accounts {
		if len(acc.Groups) > 0 || len(acc.GroupIDs) > 0 || len(acc.AccountGroups) > 0 {
			return true
		}
	}
	return false
}

func (r schedulerTestOpenAIAccountRepo) accountForGroupQuery(acc Account, groupID int64) (Account, bool) {
	if groupID <= 0 {
		return acc, true
	}
	if !r.hasAnyGroupMetadata() {
		return accountWithQueriedGroupForTest(acc, groupID), true
	}
	if openAIStickyAccountMatchesGroup(&acc, &groupID) {
		return acc, true
	}
	return Account{}, false
}

func (r schedulerTestOpenAIAccountRepo) ListSchedulableByGroupIDAndPlatform(ctx context.Context, groupID int64, platform string) ([]Account, error) {
	var result []Account
	synthesizeGroups := !r.hasAnyGroupMetadata()
	if synthesizeGroups {
		for index := range r.accounts {
			r.accounts[index] = accountWithQueriedGroupForTest(r.accounts[index], groupID)
		}
	}
	for index := range r.accounts {
		acc := r.accounts[index]
		if acc.Platform != platform {
			continue
		}
		if synthesizeGroups {
			result = append(result, acc)
			continue
		}
		if hydrated, ok := r.accountForGroupQuery(acc, groupID); ok {
			result = append(result, hydrated)
		}
	}
	return result, nil
}

func (r schedulerTestOpenAIAccountRepo) ListSchedulableByGroupID(ctx context.Context, groupID int64) ([]Account, error) {
	return append([]Account(nil), r.accounts...), nil
}

func (r schedulerTestOpenAIAccountRepo) ListModelAvailabilityCandidates(ctx context.Context, groupID *int64, _ []string, _ bool) ([]Account, error) {
	return r.ListSchedulableByGroupID(ctx, *groupID)
}

func (r schedulerTestOpenAIAccountRepo) ListSchedulableByPlatform(ctx context.Context, platform string) ([]Account, error) {
	var result []Account
	for _, acc := range r.accounts {
		if acc.Platform == platform {
			result = append(result, acc)
		}
	}
	return result, nil
}

func (r schedulerTestOpenAIAccountRepo) ListSchedulableByPlatforms(ctx context.Context, platforms []string) ([]Account, error) {
	platformSet := make(map[string]struct{}, len(platforms))
	for _, platform := range platforms {
		platformSet[platform] = struct{}{}
	}
	var result []Account
	for _, acc := range r.accounts {
		if _, ok := platformSet[acc.Platform]; ok {
			result = append(result, acc)
		}
	}
	return result, nil
}

func (r schedulerTestOpenAIAccountRepo) ListSchedulableByGroupIDAndPlatforms(ctx context.Context, groupID int64, platforms []string) ([]Account, error) {
	platformSet := make(map[string]struct{}, len(platforms))
	for _, platform := range platforms {
		platformSet[platform] = struct{}{}
	}
	var result []Account
	synthesizeGroups := !r.hasAnyGroupMetadata()
	for index := range r.accounts {
		acc := r.accounts[index]
		if _, ok := platformSet[acc.Platform]; !ok {
			continue
		}
		if synthesizeGroups {
			hydrated := accountWithQueriedGroupForTest(acc, groupID)
			r.accounts[index] = hydrated
			result = append(result, hydrated)
			continue
		}
		if hydrated, ok := r.accountForGroupQuery(acc, groupID); ok {
			result = append(result, hydrated)
		}
	}
	return result, nil
}

func (r schedulerTestOpenAIAccountRepo) ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters AccountListFilters) ([]Account, *pagination.PaginationResult, error) {
	var groupID int64
	if filters.GroupIDs != "" && filters.GroupIDs != AccountListGroupUngroupedQueryValue {
		parsed, err := strconv.ParseInt(filters.GroupIDs, 10, 64)
		if err != nil {
			return nil, nil, err
		}
		groupID = parsed
	}
	var result []Account
	synthesizeGroups := groupID > 0 && !r.hasAnyGroupMetadata()
	for index := range r.accounts {
		acc := r.accounts[index]
		if filters.Platform != "" && acc.Platform != filters.Platform {
			continue
		}
		if filters.AccountType != "" && acc.Type != filters.AccountType {
			continue
		}
		if filters.Status != "" && acc.Status != filters.Status {
			continue
		}
		if filters.GroupIDs == AccountListGroupUngroupedQueryValue && !openAIStickyAccountMatchesGroup(&acc, nil) {
			continue
		}
		if groupID > 0 {
			if synthesizeGroups {
				acc = accountWithQueriedGroupForTest(acc, groupID)
				r.accounts[index] = acc
			} else {
				hydrated, ok := r.accountForGroupQuery(acc, groupID)
				if !ok {
					continue
				}
				acc = hydrated
			}
		}
		result = append(result, acc)
	}
	return result, &pagination.PaginationResult{Total: int64(len(result))}, nil
}

func (r schedulerTestOpenAIAccountRepo) ListSchedulableUngroupedByPlatform(ctx context.Context, platform string) ([]Account, error) {
	var result []Account
	for _, acc := range r.accounts {
		if acc.Platform == platform && openAIStickyAccountMatchesGroup(&acc, nil) {
			result = append(result, acc)
		}
	}
	return result, nil
}

func (r schedulerTestOpenAIAccountRepo) ListSchedulableUngroupedByPlatforms(ctx context.Context, platforms []string) ([]Account, error) {
	platformSet := make(map[string]struct{}, len(platforms))
	for _, platform := range platforms {
		platformSet[platform] = struct{}{}
	}
	var result []Account
	for _, acc := range r.accounts {
		if _, ok := platformSet[acc.Platform]; ok && openAIStickyAccountMatchesGroup(&acc, nil) {
			result = append(result, acc)
		}
	}
	return result, nil
}

type schedulerGroupAwareOpenAIAccountRepo struct {
	schedulerTestOpenAIAccountRepo
}

func (r schedulerGroupAwareOpenAIAccountRepo) ListSchedulableByGroupIDAndPlatform(ctx context.Context, groupID int64, platform string) ([]Account, error) {
	var result []Account
	for _, acc := range r.accounts {
		if acc.Platform == platform && openAIStickyAccountMatchesGroup(&acc, &groupID) {
			result = append(result, acc)
		}
	}
	return result, nil
}

func (r schedulerGroupAwareOpenAIAccountRepo) ListSchedulableUngroupedByPlatform(ctx context.Context, platform string) ([]Account, error) {
	var result []Account
	for _, acc := range r.accounts {
		if acc.Platform == platform && openAIStickyAccountMatchesGroup(&acc, nil) {
			result = append(result, acc)
		}
	}
	return result, nil
}

type schedulerTestConcurrencyCache struct {
	ConcurrencyCache
	loadBatchErr     error
	loadBatchCalls   *int
	loadMap          map[int64]*AccountLoadInfo
	acquireResults   map[int64]bool
	acquireResultSeq map[int64][]bool
	acquireErr       error
	acquireErrs      map[int64]error
	releaseCounts    map[int64]int
	waitCounts       map[int64]int
	skipDefaultLoad  bool
	acquiredIDs      *[]int64
	releasedIDs      *[]int64
}

func (c schedulerTestConcurrencyCache) AcquireAccountSlot(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
	if c.acquiredIDs != nil {
		*c.acquiredIDs = append(*c.acquiredIDs, accountID)
	}
	if c.acquireErr != nil {
		return false, c.acquireErr
	}
	if err := c.acquireErrs[accountID]; err != nil {
		return false, err
	}
	if sequence := c.acquireResultSeq[accountID]; len(sequence) > 0 {
		result := sequence[0]
		c.acquireResultSeq[accountID] = sequence[1:]
		return result, nil
	}
	if c.acquireResults != nil {
		if result, ok := c.acquireResults[accountID]; ok {
			return result, nil
		}
	}
	return true, nil
}

func (c schedulerTestConcurrencyCache) ReleaseAccountSlot(ctx context.Context, accountID int64, requestID string) error {
	if c.releasedIDs != nil {
		*c.releasedIDs = append(*c.releasedIDs, accountID)
	}
	if c.releaseCounts != nil {
		c.releaseCounts[accountID]++
	}
	return nil
}

func (c schedulerTestConcurrencyCache) GetAccountsLoadBatch(ctx context.Context, accounts []AccountWithConcurrency) (map[int64]*AccountLoadInfo, error) {
	if c.loadBatchCalls != nil {
		*c.loadBatchCalls++
	}
	if c.loadBatchErr != nil {
		return nil, c.loadBatchErr
	}
	out := make(map[int64]*AccountLoadInfo, len(accounts))
	if c.skipDefaultLoad && c.loadMap != nil {
		for _, acc := range accounts {
			if load, ok := c.loadMap[acc.ID]; ok {
				out[acc.ID] = load
			}
		}
		return out, nil
	}
	for _, acc := range accounts {
		if c.loadMap != nil {
			if load, ok := c.loadMap[acc.ID]; ok {
				out[acc.ID] = load
				continue
			}
		}
		out[acc.ID] = &AccountLoadInfo{AccountID: acc.ID, LoadRate: 0}
	}
	return out, nil
}

func (c schedulerTestConcurrencyCache) GetAccountWaitingCount(ctx context.Context, accountID int64) (int, error) {
	if c.waitCounts != nil {
		if count, ok := c.waitCounts[accountID]; ok {
			return count, nil
		}
	}
	return 0, nil
}

type schedulerTestGatewayCache struct {
	sessionBindings     map[string]int64
	getSessionCalls     map[string]int
	setSessionCalls     map[string]int
	refreshSessionCalls map[string]int
	deletedSessions     map[string]int
}

func (c *schedulerTestGatewayCache) GetSessionAccountID(ctx context.Context, groupID int64, sessionHash string) (int64, error) {
	if c.getSessionCalls == nil {
		c.getSessionCalls = make(map[string]int)
	}
	c.getSessionCalls[sessionHash]++
	if id, ok := c.sessionBindings[sessionHash]; ok {
		return id, nil
	}
	return 0, ErrStickySessionNotFound
}

func (c *schedulerTestGatewayCache) SetSessionAccountID(ctx context.Context, groupID int64, sessionHash string, accountID int64, ttl time.Duration) error {
	if c.sessionBindings == nil {
		c.sessionBindings = make(map[string]int64)
	}
	if c.setSessionCalls == nil {
		c.setSessionCalls = make(map[string]int)
	}
	c.setSessionCalls[sessionHash]++
	c.sessionBindings[sessionHash] = accountID
	return nil
}

func (c *schedulerTestGatewayCache) RefreshSessionTTL(ctx context.Context, groupID int64, sessionHash string, ttl time.Duration) error {
	if c.refreshSessionCalls == nil {
		c.refreshSessionCalls = make(map[string]int)
	}
	c.refreshSessionCalls[sessionHash]++
	return nil
}

func (c *schedulerTestGatewayCache) DeleteSessionAccountID(ctx context.Context, groupID int64, sessionHash string) error {
	if c.sessionBindings == nil {
		return nil
	}
	if c.deletedSessions == nil {
		c.deletedSessions = make(map[string]int)
	}
	c.deletedSessions[sessionHash]++
	delete(c.sessionBindings, sessionHash)
	return nil
}

func (c *schedulerTestGatewayCache) SetGrokVideoPendingBilling(_ context.Context, _ string, _ []byte, _ time.Duration) error {
	return nil
}
func (c *schedulerTestGatewayCache) GetGrokVideoPendingBilling(_ context.Context, _ string) ([]byte, error) {
	return nil, nil
}
func (c *schedulerTestGatewayCache) ClaimGrokVideoBilled(_ context.Context, _ string, _ time.Duration) (bool, error) {
	return true, nil
}

func (c *schedulerTestGatewayCache) ReleaseGrokVideoBilled(_ context.Context, _ string) error {
	return nil
}

func (c *schedulerTestGatewayCache) SetReasoningContent(_ context.Context, _ string, _ string, _ time.Duration) error {
	return nil
}
func (c *schedulerTestGatewayCache) GetReasoningContent(_ context.Context, _ string) (string, error) {
	return "", ErrReasoningContentNotFound
}

func newSchedulerTestOpenAIWSV2Config() *config.Config {
	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.OAuthEnabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.StickyResponseIDTTLSeconds = 3600
	return cfg
}

func newSchedulerTestSubscriptionPriorityConfig() *config.Config {
	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.LBTopK = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 0
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 0
	return cfg
}

func openAITestOAuthRefreshCredentials() map[string]any {
	return map[string]any{"refresh_token": "test-refresh-token"}
}

func countInt64Value(values []int64, want int64) int {
	count := 0
	for _, value := range values {
		if value == want {
			count++
		}
	}
	return count
}

func TestAddExcludedAccountID_ClonesExistingSet(t *testing.T) {
	excludedIDs := map[int64]struct{}{101: {}}

	updated := addExcludedAccountID(excludedIDs, 202)

	require.Contains(t, updated, int64(101))
	require.Contains(t, updated, int64(202))
	require.NotContains(t, excludedIDs, int64(202))
}

type openAIAdvancedSchedulerSettingRepoStub struct {
	values map[string]string
}

func (s *openAIAdvancedSchedulerSettingRepoStub) Get(ctx context.Context, key string) (*Setting, error) {
	value, err := s.GetValue(ctx, key)
	if err != nil {
		return nil, err
	}
	return &Setting{Key: key, Value: value}, nil
}

func (s *openAIAdvancedSchedulerSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	if s == nil || s.values == nil {
		return "", ErrSettingNotFound
	}
	value, ok := s.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return value, nil
}

func (s *openAIAdvancedSchedulerSettingRepoStub) Set(context.Context, string, string) error {
	panic("unexpected call to Set")
}

func (s *openAIAdvancedSchedulerSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	result := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, err := s.GetValue(context.Background(), key); err == nil {
			result[key] = value
		}
	}
	return result, nil
}

func (s *openAIAdvancedSchedulerSettingRepoStub) SetMultiple(context.Context, map[string]string) error {
	panic("unexpected call to SetMultiple")
}

func (s *openAIAdvancedSchedulerSettingRepoStub) GetAll(context.Context) (map[string]string, error) {
	panic("unexpected call to GetAll")
}

func (s *openAIAdvancedSchedulerSettingRepoStub) Delete(context.Context, string) error {
	panic("unexpected call to Delete")
}

type kiroFlowSettingRepoStub struct {
	values map[string]string
}

type kiroFlowSettingErrorRepoStub struct {
	kiroFlowSettingRepoStub
	err error
}

func (s *kiroFlowSettingErrorRepoStub) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	for _, key := range keys {
		if key == SettingKeyKiroAccountRequestIntervalSeconds {
			return nil, s.err
		}
	}
	return s.kiroFlowSettingRepoStub.GetMultiple(ctx, keys)
}

func (s *kiroFlowSettingRepoStub) Get(ctx context.Context, key string) (*Setting, error) {
	value, err := s.GetValue(ctx, key)
	if err != nil {
		return nil, err
	}
	return &Setting{Key: key, Value: value}, nil
}

func (s *kiroFlowSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	if s == nil || s.values == nil {
		return "", ErrSettingNotFound
	}
	value, ok := s.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return value, nil
}

func (s *kiroFlowSettingRepoStub) Set(context.Context, string, string) error {
	panic("unexpected call to Set")
}

func (s *kiroFlowSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	if s == nil || s.values == nil {
		return out, nil
	}
	for _, key := range keys {
		if value, ok := s.values[key]; ok {
			out[key] = value
		}
	}
	return out, nil
}

func (s *kiroFlowSettingRepoStub) SetMultiple(context.Context, map[string]string) error {
	panic("unexpected call to SetMultiple")
}

func (s *kiroFlowSettingRepoStub) GetAll(context.Context) (map[string]string, error) {
	panic("unexpected call to GetAll")
}

func (s *kiroFlowSettingRepoStub) Delete(context.Context, string) error {
	panic("unexpected call to Delete")
}

func newOpenAIAdvancedSchedulerRateLimitService(enabled string, values ...string) *RateLimitService {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	repo := &openAIAdvancedSchedulerSettingRepoStub{
		values: map[string]string{},
	}
	if enabled != "" {
		repo.values[openAIAdvancedSchedulerSettingKey] = enabled
	}
	if len(values) > 0 && values[0] != "" {
		repo.values[SettingKeyOpenAIAdvancedSchedulerStickyWeightedEnabled] = values[0]
	}
	if len(values) > 1 && values[1] != "" {
		repo.values[SettingKeyOpenAIAdvancedSchedulerSubscriptionPriorityEnabled] = values[1]
	}
	return &RateLimitService{
		settingService: NewSettingService(repo, &config.Config{}),
	}
}

func (s *openAISnapshotCacheStub) GetSnapshot(ctx context.Context, bucket SchedulerBucket) ([]*Account, bool, error) {
	s.seenBuckets = append(s.seenBuckets, bucket)
	if s.snapshotAccountsByCapability != nil {
		accounts, exists := s.snapshotAccountsByCapability[bucket.Capability]
		if !exists {
			if s.snapshotHitsByCapability != nil && s.snapshotHitsByCapability[bucket.Capability] {
				return []*Account{}, true, nil
			}
			return nil, false, nil
		}
		out := make([]*Account, 0, len(accounts))
		for _, account := range accounts {
			if account == nil {
				continue
			}
			cloned := *account
			out = append(out, &cloned)
		}
		return out, true, nil
	}
	if len(s.snapshotAccounts) == 0 {
		if s.snapshotHit {
			return []*Account{}, true, nil
		}
		return nil, false, nil
	}
	out := make([]*Account, 0, len(s.snapshotAccounts))
	for _, account := range s.snapshotAccounts {
		if account == nil {
			continue
		}
		cloned := *account
		out = append(out, &cloned)
	}
	return out, true, nil
}

func (s *openAISnapshotCacheStub) CaptureBucketWriteToken(_ context.Context, bucket SchedulerBucket) (SchedulerBucketWriteToken, error) {
	return SchedulerBucketWriteToken{Bucket: bucket, Epoch: 1}, nil
}

func (s *openAISnapshotCacheStub) SetSnapshot(ctx context.Context, bucket SchedulerBucket, _ SchedulerBucketWriteToken, accounts []Account) error {
	s.setBuckets = append(s.setBuckets, bucket)
	return nil
}

func (s *openAISnapshotCacheStub) GetAccount(ctx context.Context, accountID int64) (*Account, error) {
	if s.accountsByID == nil {
		return nil, nil
	}
	account := s.accountsByID[accountID]
	if account == nil {
		return nil, nil
	}
	cloned := *account
	return &cloned, nil
}

func (s *openAISnapshotCacheStub) SetAccount(ctx context.Context, account *Account) error {
	if account == nil {
		return nil
	}
	if s.accountsByID == nil {
		s.accountsByID = make(map[int64]*Account)
	}
	cloned := *account
	s.accountsByID[account.ID] = &cloned
	return nil
}

func TestOpenAIGatewayService_OpenAIAdvancedSchedulerRuntimeSettings_DBOverridesConfig(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	defer resetOpenAIAdvancedSchedulerSettingCacheForTest()

	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.LBTopK = 11
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights = config.GatewayOpenAIWSSchedulerScoreWeights{
		Priority:         1,
		Load:             2,
		Queue:            3,
		ErrorRate:        4,
		TTFT:             5,
		Reset:            6,
		QuotaHeadroom:    7,
		UpstreamCost:     8,
		PreviousResponse: 9,
		SessionSticky:    10,
	}
	repo := &openAIAdvancedSchedulerSettingRepoStub{
		values: map[string]string{
			openAIAdvancedSchedulerSettingKey:                       "true",
			SettingKeyOpenAIAdvancedSchedulerLBTopK:                 "3",
			SettingKeyOpenAIAdvancedSchedulerWeightPriority:         "2.5",
			SettingKeyOpenAIAdvancedSchedulerWeightReset:            "0.25",
			SettingKeyOpenAIAdvancedSchedulerWeightPreviousResponse: "12",
		},
	}
	svc := &OpenAIGatewayService{
		cfg:              cfg,
		rateLimitService: &RateLimitService{settingService: NewSettingService(repo, cfg)},
	}

	ctx := context.Background()
	require.Equal(t, 3, svc.openAIWSLBTopKForRequest(ctx))
	weights := svc.openAIWSSchedulerWeightsForRequest(ctx)
	require.Equal(t, 2.5, weights.Priority)
	require.Equal(t, 2.0, weights.Load)
	require.Equal(t, 8.0, weights.UpstreamCost)
	require.Equal(t, 0.25, weights.Reset)
	require.Equal(t, 12.0, weights.Previous)
	require.Equal(t, 10.0, weights.SessionSticky)
}

func TestOpenAIGatewayService_OpenAIAdvancedSchedulerRuntimeSettings_InvalidWeightSumsFallBackToConfig(t *testing.T) {
	base := config.GatewayOpenAIWSSchedulerScoreWeights{
		Priority: 1, Load: 2, Queue: 3, ErrorRate: 4, TTFT: 5, Reset: 6,
		QuotaHeadroom: 7, UpstreamCost: 8, PreviousResponse: 9, SessionSticky: 10,
	}
	maxFloat := strconv.FormatFloat(math.MaxFloat64, 'g', -1, 64)
	tests := []struct {
		name   string
		values map[string]string
	}{
		{
			name: "invalid single value",
			values: map[string]string{
				SettingKeyOpenAIAdvancedSchedulerWeightPriority: "NaN",
			},
		},
		{
			name: "base sum overflow",
			values: map[string]string{
				SettingKeyOpenAIAdvancedSchedulerWeightPriority: maxFloat,
				SettingKeyOpenAIAdvancedSchedulerWeightLoad:     maxFloat,
			},
		},
		{
			name: "sticky total sum overflow",
			values: map[string]string{
				SettingKeyOpenAIAdvancedSchedulerWeightPriority:         maxFloat,
				SettingKeyOpenAIAdvancedSchedulerWeightPreviousResponse: maxFloat,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			defer resetOpenAIAdvancedSchedulerSettingCacheForTest()
			tt.values[openAIAdvancedSchedulerSettingKey] = "true"
			cfg := &config.Config{}
			cfg.Gateway.OpenAIWS.SchedulerScoreWeights = base
			repo := &openAIAdvancedSchedulerSettingRepoStub{values: tt.values}
			svc := &OpenAIGatewayService{cfg: cfg, rateLimitService: &RateLimitService{settingService: NewSettingService(repo, cfg)}}

			require.Equal(t, (&OpenAIGatewayService{cfg: cfg}).openAIWSSchedulerWeights(), svc.openAIWSSchedulerWeightsForRequest(context.Background()))
		})
	}
}

func TestOpenAIGatewayService_ListSchedulableAccountsForOpenAIInterface_UsesOpenAISnapshot(t *testing.T) {
	ctx := context.Background()
	openAIAccount := &Account{ID: 41001, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0}
	kiroAccount := Account{ID: 41002, Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 1}
	svc := &OpenAIGatewayService{
		accountRepo:       schedulerTestOpenAIAccountRepo{accounts: []Account{*openAIAccount, kiroAccount}},
		schedulerSnapshot: &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{snapshotAccounts: []*Account{openAIAccount}}},
	}

	accounts, err := svc.listSchedulableAccountsForOpenAIInterface(ctx, nil, AccountInterfaceCapabilityOpenAIChat)

	require.NoError(t, err)
	require.Len(t, accounts, 1)
	require.Equal(t, int64(41001), accounts[0].ID)
}

func TestOpenAIGatewayService_ListSchedulableAccountsForOpenAIInterface_RequestAbortStopsBeforeDBMergePreservesContextError(t *testing.T) {
	tests := []struct {
		name          string
		ctxFn         func() context.Context
		queryErr      error
		expectedErr   error
		expectedCause string
	}{
		{
			name:          "canceled",
			ctxFn:         canceledContextForSchedulerTest,
			queryErr:      errors.New("pq: canceling statement due to user request"),
			expectedErr:   context.Canceled,
			expectedCause: "request_canceled",
		},
		{
			name:          "deadline exceeded",
			ctxFn:         expiredContextForSchedulerTest,
			queryErr:      errors.New("pq: canceling statement due to user request"),
			expectedErr:   context.DeadlineExceeded,
			expectedCause: "request_timeout",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			openAIAccount := &Account{ID: 41201, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0}
			kiroAccount := Account{ID: 41202, Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 1}
			accounts := []Account{*openAIAccount, kiroAccount}
			decision := OpenAIAccountScheduleDecision{}
			queriedPlatforms := []string{}
			svc := &OpenAIGatewayService{
				accountRepo: schedulerRequestAbortQueryAccountRepo{
					schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: accounts},
					queryErr:                       tt.queryErr,
					queryErrAfter:                  1,
					platformsByPtr:                 &queriedPlatforms,
				},
				schedulerSnapshot: &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{
					snapshotAccounts: []*Account{openAIAccount},
				}},
			}

			result, err := svc.listSchedulableAccountsForOpenAIInterface(tt.ctxFn(), nil, AccountInterfaceCapabilityOpenAIChat)
			reason, _ := classifyOpenAIAccountSelectFailure(err)
			decision.setFailure(reason, "")

			require.ErrorIs(t, err, tt.expectedErr)
			require.Empty(t, queriedPlatforms)
			require.Nil(t, result)
			require.Equal(t, tt.expectedCause, decision.FailureReason)
		})
	}
}

func TestClassifyOpenAIAccountSelectFailure_KiroQueueReasons(t *testing.T) {
	tests := []struct {
		err    error
		reason string
	}{
		{err: ErrKiroAccountQueueTooLong, reason: "kiro_account_queue_full"},
		{err: ErrKiroAccountQueueTimeout, reason: "kiro_account_queue_timeout"},
	}
	for _, tt := range tests {
		reason, detail := classifyOpenAIAccountSelectFailure(tt.err)
		require.Equal(t, tt.reason, reason)
		require.Equal(t, tt.err.Error(), detail)
	}
}

func canceledContextForSchedulerTest() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func expiredContextForSchedulerTest() context.Context {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	return ctx
}

func TestOpenAIGatewayService_ListSchedulableAccountsForOpenAIInterface_DoesNotMergeKiroForImageOrCompact(t *testing.T) {
	ctx := context.Background()
	openAIAccount := &Account{ID: 41101, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0}
	kiroAccount := Account{ID: 41102, Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 1}
	svc := &OpenAIGatewayService{
		accountRepo:       schedulerTestOpenAIAccountRepo{accounts: []Account{*openAIAccount, kiroAccount}},
		schedulerSnapshot: &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{snapshotAccounts: []*Account{openAIAccount}}},
	}

	for _, capability := range []AccountInterfaceCapability{AccountInterfaceCapabilityOpenAIImages, AccountInterfaceCapabilityOpenAICompact, AccountInterfaceCapabilityOpenAIWebSocket, AccountInterfaceCapabilityOpenAIPrevious} {
		accounts, err := svc.listSchedulableAccountsForOpenAIInterface(ctx, nil, capability)
		require.NoError(t, err)
		require.Len(t, accounts, 1, string(capability))
		require.Equal(t, PlatformOpenAI, accounts[0].Platform, string(capability))
	}
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForFireFlyPreferredImages_ImagesSnapshotMissFallsBackToFireFlyDB(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(12021)
	login := &Account{
		ID:          1202101,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Extra: map[string]any{
			openAIOAuthWebBackendEnabledExtraKey: true,
		},
	}
	fireFly := Account{
		ID:          1202102,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
	}
	snapshotCache := &openAISnapshotCacheStub{
		snapshotAccountsByCapability: map[AccountInterfaceCapability][]*Account{
			AccountInterfaceCapabilityText: {login},
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{fireFly}}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		schedulerSnapshot:  &SchedulerSnapshotService{cache: snapshotCache, accountRepo: schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{fireFly}}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForFireFlyPreferredImages(ctx, &groupID, "", "gpt-image-2", nil, OpenAIImagesCapabilityBasic)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, fireFly.ID, selection.Account.ID)
	require.False(t, decision.WarmPoolTried)
	require.NotEmpty(t, snapshotCache.seenBuckets)
	require.Equal(t, AccountInterfaceCapabilityOpenAIImages, snapshotCache.seenBuckets[0].Capability)
	for _, bucket := range snapshotCache.seenBuckets {
		require.NotEqual(t, AccountInterfaceCapabilityText, bucket.Capability)
	}
	require.NotEmpty(t, snapshotCache.setBuckets)
	require.Equal(t, AccountInterfaceCapabilityOpenAIImages, snapshotCache.setBuckets[0].Capability)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForEndpoint_ResponsesDoesNotUseImagesSnapshot(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(12022)
	fireFly := &Account{
		ID:          1202201,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
	}
	chat := Account{
		ID:          1202202,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Extra: map[string]any{
			"openai_capabilities": []any{"responses"},
		},
	}
	snapshotCache := &openAISnapshotCacheStub{
		snapshotAccountsByCapability: map[AccountInterfaceCapability][]*Account{
			AccountInterfaceCapabilityOpenAIImages: {fireFly},
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{chat}}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		schedulerSnapshot:  &SchedulerSnapshotService{cache: snapshotCache, accountRepo: schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{chat}}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithSchedulerForEndpoint(ctx, &groupID, "", "", "gpt-4.1", nil, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, chat.ID, selection.Account.ID)
	require.NotEqual(t, AccountTypeFireFly, selection.Account.Type)
	require.NotEmpty(t, snapshotCache.seenBuckets)
	require.Equal(t, AccountInterfaceCapabilityOpenAIResponses, snapshotCache.seenBuckets[0].Capability)
	for _, bucket := range snapshotCache.seenBuckets {
		require.NotEqual(t, AccountInterfaceCapabilityOpenAIImages, bucket.Capability)
	}
	require.NotEmpty(t, snapshotCache.setBuckets)
	require.Equal(t, AccountInterfaceCapabilityOpenAIResponses, snapshotCache.setBuckets[0].Capability)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_DefaultDisabledUsesLegacyLoadAwareness(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10106)
	accounts := []Account{
		{
			ID:          36001,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    5,
		},
		{
			ID:          36002,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	cache := &schedulerTestGatewayCache{}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              cache,
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	store := svc.getOpenAIWSStateStore()
	require.NoError(t, store.BindResponseAccount(ctx, groupID, "resp_disabled_001", 36001, time.Hour))
	require.False(t, svc.isOpenAIAdvancedSchedulerEnabled(ctx))

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"resp_disabled_001",
		"",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(36002), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.False(t, decision.StickyPreviousHit)
}

// Regression: the legacy load-batch path had two bare ErrNoAvailableAccounts
// exits that bypassed the diagnostics added for both the advanced scheduler and
// the non-batched legacy selector. This is the default path when load batching
// is enabled, so quota auto-pause could still surface as an opaque 503.
func TestOpenAIGatewayService_SelectAccountWithScheduler_DefaultDisabled_LoadBatchReportsFilterReasons(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := withOpenAIQuotaAutoPauseSettings(context.Background(), OpsOpenAIAccountQuotaAutoPauseSettings{DefaultThreshold7d: 0.9})
	groupID := int64(10107)
	quotaPaused := Account{
		ID:          36003,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Extra: map[string]any{
			"codex_7d_used_percent":  95.0,
			"codex_7d_reset_at":      time.Now().Add(24 * time.Hour).Format(time.RFC3339),
			"codex_usage_updated_at": time.Now().Add(-time.Minute).Format(time.RFC3339),
		},
	}
	mappingMiss := Account{
		ID:          36004,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Credentials: map[string]any{
			"model_mapping": map[string]any{"gpt-4o": "gpt-4o"},
		},
	}
	excluded := Account{
		ID:          36005,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = true
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{quotaPaused, mappingMiss, excluded}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	require.False(t, svc.isOpenAIAdvancedSchedulerEnabled(ctx))
	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.4-mini",
		map[int64]struct{}{excluded.ID: {}},
		OpenAIUpstreamTransportAny,
		false,
	)

	require.Error(t, err)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, selection)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.EqualError(t, err, "no available OpenAI accounts supporting model: gpt-5.4-mini (pool=3, filtered: excluded=1 model_not_supported=1 quota_auto_pause_7d=1)")
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_DefaultDisabled_RequiredWSV2_SkipsHTTPOnlyAccount(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10108)
	accounts := []Account{
		{
			ID:          36011,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
		},
		{
			ID:          36012,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    5,
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
			},
		},
	}
	cfg := newSchedulerTestOpenAIWSV2Config()
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportResponsesWebsocketV2,
		false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(36012), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_RequiredWSV2RejectsClaudeModelOnOpenAIAccount(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10111)
	accounts := []Account{{
		ID:          36041,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Extra: map[string]any{
			"openai_apikey_responses_websockets_v2_enabled": true,
		},
	}}
	cfg := newSchedulerTestOpenAIWSV2Config()
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"",
		"claude-sonnet-4.6",
		nil,
		OpenAIUpstreamTransportResponsesWebsocketV2,
		false,
	)
	require.ErrorContains(t, err, "no available OpenAI accounts")
	require.Nil(t, selection)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
}

func TestOpenAIGatewayService_SchedulingKiroConfiguredCatalogModel(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		for _, loadBatch := range []bool{false, true} {
			for _, tt := range []struct {
				name      string
				free      bool
				mapping   map[string]any
				requested string
				supported bool
			}{
				{"unmapped", false, nil, "claude-sonnet-5.5", true},
				{"empty mapping", false, map[string]any{}, "claude-sonnet-5.5", true},
				{"free excludes paid", true, nil, "claude-sonnet-5.5", false},
				{"explicit alias", false, map[string]any{"alias": "claude-sonnet-5.5"}, "alias", true},
				{"explicit miss", false, map[string]any{"alias": "claude-sonnet-5.5"}, "claude-sonnet-5.5", false},
				{"explicit invalid target", false, map[string]any{"alias": "missing"}, "alias", false},
			} {
				t.Run(fmt.Sprintf("advanced=%t/batch=%t/%s", advanced, loadBatch, tt.name), func(t *testing.T) {
					resetOpenAIAdvancedSchedulerSettingCacheForTest()
					t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
					ctx := context.Background()
					groupID := int64(51055)
					account := Account{ID: 55001, Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}}
					if tt.free {
						account.Extra = map[string]any{"kiro_subscription_title": "KIRO FREE"}
					}
					if tt.mapping != nil {
						account.Credentials = map[string]any{"model_mapping": tt.mapping}
					}
					settings := newKiroTestSettingService(newKiroTestSettingRepo())
					require.NoError(t, settings.UpdateKiroSettings(ctx, &KiroSystemSettings{
						CreditUSDRate: 0.04, DefaultRegion: "us-east-1", FreeModelIDs: []string{"auto"}, PaidModelIDs: []string{"claude-sonnet-5.5"},
					}))
					cfg := &config.Config{}
					cfg.Gateway.Scheduling.LoadBatchEnabled = loadBatch
					concurrency := NewConcurrencyService(schedulerTestConcurrencyCache{})
					svc := &OpenAIGatewayService{
						accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{account}}, cache: &schedulerTestGatewayCache{},
						cfg: cfg, concurrencyService: concurrency, settingService: settings,
						rateLimitService:       newOpenAIAdvancedSchedulerRateLimitService(strconv.FormatBool(advanced)),
						kiroAccountFlowLimiter: testKiroFlowLimiter(newFakeKiroAccountFlowStore(), concurrency, defaultFlowOptions()),
					}
					diag := svc.DiagnoseModelAvailabilityForPlatform(ctx, &groupID, tt.requested, PlatformKiro)
					require.True(t, diag.HasAccountsInPool)
					require.Equal(t, tt.supported, diag.HasModelSupport)
					selection, decision, err := svc.SelectAccountWithSchedulerForEndpointOnPlatform(ctx, &groupID, "", "", tt.requested, nil, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses, PlatformKiro)
					if !tt.supported {
						require.Error(t, err)
						require.Nil(t, selection)
						return
					}
					require.NoError(t, err, "decision=%+v", decision)
					require.NotNil(t, selection)
					require.Equal(t, account.ID, selection.Account.ID)
					require.True(t, selection.Acquired)
					require.NotNil(t, selection.ReleaseFunc)
					selection.ReleaseFunc()
				})
			}
		}
	}
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForEndpointOnPlatform_FiltersKiroFreeUnsupportedModel(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10113)
	accounts := []Account{{
		ID:          36053,
		Platform:    PlatformKiro,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Extra:       map[string]any{"kiro_subscription_title": "KIRO FREE"},
	}}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpointOnPlatform(
		ctx,
		&groupID,
		"",
		"",
		"claude-sonnet-4.6",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
		PlatformKiro,
	)
	require.ErrorContains(t, err, "no available OpenAI accounts")
	require.Nil(t, selection)
	require.Equal(t, "model_unsupported", decision.FailureReason)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_KiroCandidateUsesFlowLimiter(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10114)
	accounts := []Account{{
		ID:          36061,
		Platform:    PlatformKiro,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
	}}
	store := newFakeKiroAccountFlowStore()
	queueLengthCalls := 0
	store.queueLengthHook = func(poolHash string) { queueLengthCalls++ }
	var acquiredIDs []int64
	concurrency := NewConcurrencyService(schedulerTestConcurrencyCache{acquiredIDs: &acquiredIDs})
	settingRepo := &kiroFlowSettingRepoStub{}
	settingService := NewSettingService(settingRepo, &config.Config{})
	svc := &OpenAIGatewayService{
		accountRepo:            schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:                  &schedulerTestGatewayCache{},
		cfg:                    &config.Config{},
		concurrencyService:     concurrency,
		settingService:         settingService,
		kiroAccountFlowLimiter: testKiroFlowLimiter(store, concurrency, defaultFlowOptions()),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpointOnPlatform(
		ctx,
		&groupID,
		"",
		"",
		"claude-sonnet-4.6",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
		PlatformKiro,
	)

	require.NoError(t, err, "decision=%+v", decision)
	require.NotNil(t, selection)
	require.Equal(t, int64(36061), selection.Account.ID)
	require.True(t, selection.Acquired)
	require.NotNil(t, selection.ReleaseFunc)
	require.Nil(t, selection.WaitPlan)
	require.Greater(t, queueLengthCalls, 0, "Kiro limiter store should be consulted")
	require.Equal(t, []int64{selection.Account.ID}, acquiredIDs, "Kiro must acquire its slot only through the flow limiter")
	selection.ReleaseFunc()

	svc.kiroAccountFlowLimiter = nil
	selection, _, err = svc.SelectAccountWithSchedulerForEndpointOnPlatform(ctx, &groupID, "", "", "claude-sonnet-4.6", nil, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses, PlatformKiro)
	require.ErrorContains(t, err, "kiro account flow limiter is not configured")
	require.Nil(t, selection)
	require.Equal(t, []int64{accounts[0].ID}, acquiredIDs)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickyKiroCandidateUsesFlowLimiter(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10117)
	sessionHash := "sticky-kiro-flow"
	account := Account{
		ID:          36064,
		Platform:    PlatformKiro,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
	}
	store := newFakeKiroAccountFlowStore()
	queueLengthCalls := 0
	store.queueLengthHook = func(poolHash string) { queueLengthCalls++ }
	var acquiredIDs []int64
	concurrency := NewConcurrencyService(schedulerTestConcurrencyCache{acquiredIDs: &acquiredIDs})
	settingService := NewSettingService(&kiroFlowSettingRepoStub{}, &config.Config{})
	svc := &OpenAIGatewayService{
		accountRepo:            schedulerTestOpenAIAccountRepo{accounts: []Account{account}},
		cache:                  &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + sessionHash: account.ID}},
		cfg:                    &config.Config{},
		concurrencyService:     concurrency,
		settingService:         settingService,
		kiroAccountFlowLimiter: testKiroFlowLimiter(store, concurrency, defaultFlowOptions()),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpointOnPlatform(
		ctx,
		&groupID,
		"",
		sessionHash,
		"claude-sonnet-4.6",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
		PlatformKiro,
	)

	require.NoError(t, err, "decision=%+v", decision)
	require.NotNil(t, selection)
	require.Equal(t, account.ID, selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
	require.True(t, selection.Acquired)
	require.NotNil(t, selection.ReleaseFunc)
	require.Greater(t, queueLengthCalls, 0, "sticky Kiro selection must consult the flow limiter")
	require.Equal(t, []int64{account.ID}, acquiredIDs)
	selection.ReleaseFunc()

	svc.kiroAccountFlowLimiter = nil
	selection, _, err = svc.SelectAccountWithSchedulerForEndpointOnPlatform(ctx, &groupID, "", sessionHash, "claude-sonnet-4.6", nil, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses, PlatformKiro)
	require.ErrorContains(t, err, "kiro account flow limiter is not configured")
	require.Nil(t, selection)
	require.Equal(t, []int64{account.ID}, acquiredIDs)
}

func TestOpenAIGatewayService_AcquireKiroFlowWithoutWaitPlanDoesNotQueue(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	groupID := int64(101171)
	account := Account{
		ID:          360641,
		Platform:    PlatformKiro,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
	}
	store := newFakeKiroAccountFlowStore()
	concurrency, cache := newFakeFlowConcurrencyService()
	cache.active[account.ID] = account.Concurrency
	svc := &OpenAIGatewayService{
		cfg:                    &config.Config{},
		concurrencyService:     concurrency,
		settingService:         NewSettingService(&kiroFlowSettingRepoStub{}, &config.Config{}),
		kiroAccountFlowLimiter: testKiroFlowLimiter(store, concurrency, defaultFlowOptions()),
	}

	selection, attempted, err := svc.acquireKiroOpenAIAccountFlowWithWaitPolicy(
		ctx,
		&groupID,
		"claude-sonnet-4.6",
		kiroOpenAIFlowCapabilities(OpenAIEndpointCapabilityResponses),
		[]*Account{&account},
		false,
		OpenAIEndpointCapabilityResponses,
	)

	require.NoError(t, err)
	require.True(t, attempted)
	require.Nil(t, selection)
	require.NoError(t, ctx.Err())
	queueLengthCalls, enqueueCalls, positionCalls := store.queueCallCounts()
	require.Equal(t, 1, queueLengthCalls)
	require.Zero(t, enqueueCalls)
	require.Zero(t, positionCalls)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickyKiroRetainsFlowQueueLimits(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	ctx := context.Background()
	groupID := int64(10118)
	sessionHash := "sticky-kiro-queue-full"
	account := Account{ID: 36065, Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}}
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	settingService := NewSettingService(&kiroFlowSettingRepoStub{values: map[string]string{
		SettingKeyKiroAccountRequestIntervalSeconds: "10",
		SettingKeyKiroAccountQueueTimeoutSeconds:    "1",
		SettingKeyKiroAccountQueueMaxSize:           "0",
	}}, &config.Config{})
	svc := &OpenAIGatewayService{
		accountRepo:            schedulerTestOpenAIAccountRepo{accounts: []Account{account}},
		cache:                  &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + sessionHash: account.ID}},
		cfg:                    &config.Config{},
		concurrencyService:     concurrency,
		settingService:         settingService,
		kiroAccountFlowLimiter: testKiroFlowLimiter(store, concurrency, defaultFlowOptions()),
	}

	first, _, err := svc.SelectAccountWithSchedulerForEndpointOnPlatform(ctx, &groupID, "", sessionHash, "claude-sonnet-4.6", nil, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses, PlatformKiro)
	require.NoError(t, err)
	require.NotNil(t, first)
	defer first.ReleaseFunc()

	svc.cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = OpenAIStickySessionNoSlotActionExceedConcurrency
	for _, blockedBy := range []string{"busy", "cooldown"} {
		if blockedBy == "cooldown" {
			first.ReleaseFunc()
		}
		selection, decision, err := svc.SelectAccountWithSchedulerForEndpointOnPlatform(ctx, &groupID, "", sessionHash, "claude-sonnet-4.6", nil, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses, PlatformKiro)
		require.ErrorIs(t, err, ErrKiroAccountQueueTooLong, "blocked_by=%s", blockedBy)
		require.Nil(t, selection)
		require.Equal(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
	}
	_, enqueueCalls, positionCalls := store.queueCallCounts()
	require.Equal(t, 2, enqueueCalls)
	require.Zero(t, positionCalls)
}

func TestKiroOpenAIFlowPoolHashIgnoresTransportForSameCandidatePool(t *testing.T) {
	accountIDs := []int64{36071, 36072}
	groupID := int64(10116)
	model := "claude-sonnet-4.6"

	base := KiroAccountFlowPoolHash(accountIDs, groupID, model, kiroOpenAIFlowCapabilities(OpenAIEndpointCapabilityResponses))
	httpSSE := KiroAccountFlowPoolHash(accountIDs, groupID, model, kiroOpenAIFlowCapabilities(OpenAIEndpointCapabilityResponses, string(OpenAIUpstreamTransportHTTPSSE)))
	wsV2 := KiroAccountFlowPoolHash(accountIDs, groupID, model, kiroOpenAIFlowCapabilities(OpenAIEndpointCapabilityResponses, string(OpenAIUpstreamTransportResponsesWebsocketV2)))

	require.Equal(t, base, httpSSE)
	require.Equal(t, base, wsV2)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_MixedPoolNativeOpenAIDoesNotUseKiroLimiter(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10115)
	accounts := []Account{
		{
			ID:          36062,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			Credentials: map[string]any{"model_mapping": map[string]any{"claude-sonnet-4.6": "gpt-5.1"}},
		},
		{
			ID:          36063,
			Platform:    PlatformKiro,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    1,
		},
	}
	store := newFakeKiroAccountFlowStore()
	store.queueLengthHook = func(poolHash string) { t.Fatalf("native OpenAI selection must not touch Kiro limiter") }
	concurrency := NewConcurrencyService(schedulerTestConcurrencyCache{})
	svc := &OpenAIGatewayService{
		accountRepo:            schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:                  &schedulerTestGatewayCache{},
		cfg:                    &config.Config{},
		concurrencyService:     concurrency,
		kiroAccountFlowLimiter: testKiroFlowLimiter(store, concurrency, defaultFlowOptions()),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&groupID,
		"",
		"",
		"claude-sonnet-4.6",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
	)

	require.NoError(t, err, "decision=%+v", decision)
	require.NotNil(t, selection)
	require.Equal(t, int64(36062), selection.Account.ID)
	require.True(t, selection.Acquired)
	selection.ReleaseFunc()
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForEndpointOnPlatform_LimitsCandidates(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10112)
	accounts := []Account{
		{
			ID:          36051,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			Credentials: map[string]any{"model_mapping": map[string]any{"claude-sonnet-4.6": "gpt-5.4"}},
		},
		{
			ID:          36052,
			Platform:    PlatformKiro,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    100,
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	svc.kiroAccountFlowLimiter = testKiroFlowLimiter(newFakeKiroAccountFlowStore(), svc.concurrencyService, defaultFlowOptions())
	kiroSelection, kiroDecision, kiroErr := svc.SelectAccountWithSchedulerForEndpointOnPlatform(
		ctx,
		&groupID,
		"",
		"",
		"claude-sonnet-4.6",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
		PlatformKiro,
	)
	require.NoError(t, kiroErr, "decision=%+v", kiroDecision)
	require.NotNil(t, kiroSelection)
	require.Equal(t, int64(36052), kiroSelection.Account.ID)

	openAISelection, openAIDecision, openAIErr := svc.SelectAccountWithSchedulerForEndpointOnPlatform(
		ctx,
		&groupID,
		"",
		"",
		"claude-sonnet-4.6",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
		PlatformOpenAI,
	)
	require.NoError(t, openAIErr, "decision=%+v", openAIDecision)
	require.NotNil(t, openAISelection)
	require.Equal(t, int64(36051), openAISelection.Account.ID)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_RequiredWSV2RejectsKiroOnlyAccount(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10110)
	accounts := []Account{{
		ID:          36031,
		Platform:    PlatformKiro,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
	}}
	cfg := newSchedulerTestOpenAIWSV2Config()
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"",
		"claude-sonnet-4.6",
		nil,
		OpenAIUpstreamTransportResponsesWebsocketV2,
		false,
	)
	require.ErrorContains(t, err, "no available OpenAI accounts")
	require.Nil(t, selection)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_DefaultDisabled_RequiredWSV2_NoAvailableAccount(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10109)
	accounts := []Account{
		{
			ID:          36021,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
		},
	}
	cfg := newSchedulerTestOpenAIWSV2Config()
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportResponsesWebsocketV2,
		false,
	)
	require.ErrorContains(t, err, "no available OpenAI accounts")
	require.Nil(t, selection)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_DefaultDisabled_EmbeddingsSkipsChatOnlyAccount(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10110)
	accounts := []Account{
		{
			ID:          36031,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			Credentials: map[string]any{
				"openai_capabilities": []any{"chat_completions"},
			},
		},
		{
			ID:          36032,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    5,
			Credentials: map[string]any{
				"openai_capabilities": []any{"chat_completions", "embeddings"},
			},
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForCapability(
		ctx,
		&groupID,
		"",
		"",
		"text-embedding-3-small",
		nil,
		OpenAIUpstreamTransportHTTPSSE,
		OpenAIEndpointCapabilityEmbeddings,
		false,
		false,
		true,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(36032), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
}

func TestOpenAIGatewayService_SelectAccountForTokenCount_DoesNotAcquireGenerationSlot(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10115)
	acquiredIDs := make([]int64, 0)
	accounts := []Account{
		{
			ID: 36501, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
			Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0,
			Credentials: map[string]any{"openai_capabilities": []any{"chat_completions"}},
		},
		{
			ID: 36502, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
			Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5,
			Credentials: map[string]any{"openai_capabilities": []any{"embeddings"}},
		},
		{
			ID: 36503, Platform: PlatformGrok, Type: AccountTypeAPIKey,
			Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 10,
			Credentials: map[string]any{"openai_capabilities": []any{"chat_completions"}},
		},
		{
			ID: 36504, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
			Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 15,
			Credentials: map[string]any{
				"openai_capabilities": []any{"chat_completions"},
				"model_mapping":       map[string]any{"gpt-4o": "gpt-4o"},
			},
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo: schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:       &schedulerTestGatewayCache{},
		cfg:         &config.Config{},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{
			acquireResults: map[int64]bool{36501: false},
			acquiredIDs:    &acquiredIDs,
		}),
	}

	account, err := svc.SelectAccountForTokenCount(
		ctx,
		&groupID,
		"",
		"gpt-5.1",
		OpenAIEndpointCapabilityChatCompletions,
		PlatformOpenAI,
	)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(36501), account.ID)
	require.Empty(t, acquiredIDs, "token counting must not acquire a generation slot")
}

// 生图意图的 /v1/responses 请求要求 OpenAIEndpointCapabilityResponses：探测确认
// 不支持 Responses API 的 APIKey 账号必须被排除，避免 forward 阶段降级为无法生图
// 的 Chat Completions 直转（#4417）。
func TestOpenAIGatewayService_SelectAccountWithScheduler_ResponsesCapabilityExcludesUnsupportedAPIKey(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10120)

	newSvc := func(accounts []Account) *OpenAIGatewayService {
		cfg := &config.Config{}
		cfg.Gateway.Scheduling.LoadBatchEnabled = false
		return &OpenAIGatewayService{
			accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
			cache:              &schedulerTestGatewayCache{},
			cfg:                cfg,
			concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
		}
	}

	supported := Account{
		ID: 37001, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0,
	}
	// 更高优先级但探测确认不支持 Responses——若门控失效会被优先选中。
	unsupported := Account{
		ID: 37002, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5,
		Extra: map[string]any{"openai_responses_supported": false},
	}

	t.Run("生图意图仅选中支持 responses 的账号", func(t *testing.T) {
		svc := newSvc([]Account{supported, unsupported})
		selection, _, err := svc.SelectAccountWithSchedulerForCapability(
			ctx, &groupID, "", "", "gpt-image-2", nil,
			OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponsesNative,
			false, false, false,
		)
		require.NoError(t, err)
		require.NotNil(t, selection)
		require.NotNil(t, selection.Account)
		require.Equal(t, int64(37001), selection.Account.ID)
	})

	t.Run("仅有不支持 responses 的账号时生图意图无可用账号", func(t *testing.T) {
		svc := newSvc([]Account{unsupported})
		selection, _, err := svc.SelectAccountWithSchedulerForCapability(
			ctx, &groupID, "", "", "gpt-image-2", nil,
			OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponsesNative,
			false, false, false,
		)
		require.Error(t, err)
		require.Nil(t, selection)
	})

	t.Run("非生图路径仍可选中不支持 responses 的账号", func(t *testing.T) {
		svc := newSvc([]Account{unsupported})
		selection, _, err := svc.SelectAccountWithSchedulerForCapability(
			ctx, &groupID, "", "", "gpt-5.1", nil,
			OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityChatCompletions,
			false, false, true,
		)
		require.NoError(t, err)
		require.NotNil(t, selection)
		require.NotNil(t, selection.Account)
		require.Equal(t, int64(37002), selection.Account.ID)
	})
}

// alpha/search 调度必须同时放行 OAuth 与 APIKey 账号：v0.1.157 曾因 OAuth-only
// 门控把 APIKey 账号从候选池剔除，纯 APIKey 分组的独立搜索请求在选号阶段就
// 报无可用账号，Codex 网页搜索整体失效（转发层其实一直支持 APIKey 路径）。
func TestOpenAIGatewayService_SelectAccountWithScheduler_AlphaSearchAllowsAPIKeyAccount(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10125)
	accounts := []Account{
		{
			ID:          38001,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithSchedulerForCapability(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.6-sol",
		nil,
		OpenAIUpstreamTransportHTTPSSE,
		OpenAIEndpointCapabilityAlphaSearch,
		false,
		false,
		false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(38001), selection.Account.ID)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_AlphaSearchAgentIdentityMatrix(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	tests := []struct {
		name        string
		accountType string
		credentials map[string]any
		wantSelect  bool
	}{
		{
			name:        "web agent identity",
			accountType: AccountTypeWeb,
			credentials: map[string]any{"auth_mode": OpenAIAuthModeAgentIdentity},
			wantSelect:  true,
		},
		{
			name:        "plain web",
			accountType: AccountTypeWeb,
			wantSelect:  false,
		},
		{
			name:        "web personal access token",
			accountType: AccountTypeWeb,
			credentials: map[string]any{"auth_mode": OpenAIAuthModePersonalAccessToken},
			wantSelect:  false,
		},
	}

	for index, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groupID := int64(10130 + index)
			account := Account{
				ID:          int64(38100 + index),
				Platform:    PlatformOpenAI,
				Type:        tt.accountType,
				Status:      StatusActive,
				Schedulable: true,
				Concurrency: 1,
				Credentials: tt.credentials,
			}
			cfg := &config.Config{}
			cfg.Gateway.Scheduling.LoadBatchEnabled = false
			svc := &OpenAIGatewayService{
				accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{account}},
				cache:              &schedulerTestGatewayCache{},
				cfg:                cfg,
				concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
			}

			selection, _, err := svc.SelectAccountWithSchedulerForCapability(
				context.Background(),
				&groupID,
				"",
				"",
				"gpt-5.6-sol",
				nil,
				OpenAIUpstreamTransportHTTPSSE,
				OpenAIEndpointCapabilityAlphaSearch,
				false,
				false,
				false,
			)
			if tt.wantSelect {
				require.NoError(t, err)
				require.NotNil(t, selection)
				require.NotNil(t, selection.Account)
				require.Equal(t, account.ID, selection.Account.ID)
				return
			}
			require.Error(t, err)
			require.Nil(t, selection)
		})
	}
}

type platformIsolatedSchedulerAccountRepo struct {
	schedulerTestOpenAIAccountRepo
	queriedPlatforms []string
}

func (r *platformIsolatedSchedulerAccountRepo) ListSchedulableByGroupIDAndPlatform(ctx context.Context, groupID int64, platform string) ([]Account, error) {
	r.queriedPlatforms = append(r.queriedPlatforms, platform)
	return r.schedulerTestOpenAIAccountRepo.ListSchedulableByGroupIDAndPlatform(ctx, groupID, platform)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_CompatibleProvidersStayOnPlatform(t *testing.T) {
	platforms := []string{PlatformKimi, PlatformZhipu, PlatformDeepseek, PlatformMiniMax, PlatformOpenCodeGo, PlatformCommandCode, PlatformCline}
	groupID := int64(10114)
	const model = "shared-provider-model"
	accounts := make([]Account, 0, len(platforms)+1)
	for index, platform := range append(append([]string{}, platforms...), PlatformOpenAI) {
		accounts = append(accounts, Account{
			ID: int64(36100 + index), Platform: platform, Type: AccountTypeAPIKey,
			Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID},
			Credentials: map[string]any{"model_mapping": map[string]any{model: "provider-upstream-model"}},
		})
	}
	for index, platform := range platforms {
		t.Run(platform, func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			repo := &platformIsolatedSchedulerAccountRepo{schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: accounts}}
			cfg := &config.Config{}
			cfg.Gateway.Scheduling.LoadBatchEnabled = false
			svc := &OpenAIGatewayService{
				accountRepo: repo, cache: &schedulerTestGatewayCache{}, cfg: cfg,
				concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
			}
			selection, decision, err := svc.SelectAccountWithSchedulerForCapability(
				context.Background(), &groupID, "", "", model, nil, OpenAIUpstreamTransportAny,
				OpenAIEndpointCapabilityChatCompletions, false, false, false, platform,
			)
			require.NoError(t, err, "decision=%+v", decision)
			require.NotNil(t, selection)
			require.Equal(t, accounts[index].ID, selection.Account.ID)
			require.Equal(t, platform, selection.Account.Platform)
			require.Equal(t, []string{platform}, repo.queriedPlatforms)
			if selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
			}
			for _, account := range accounts {
				require.Equal(t, account.Platform == platform, isOpenAICompatibleAccountPlatformEligible(&account, platform))
			}
			restricted := Account{Platform: platform, Type: AccountTypeAPIKey, Credentials: map[string]any{
				openAIEndpointCapabilitiesCredentialKey: []string{"embeddings"},
			}}
			require.False(t, restricted.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
			require.True(t, restricted.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityEmbeddings))
			if platform == PlatformDeepseek {
				require.False(t, restricted.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative))
				native, nativeDecision, nativeErr := svc.SelectAccountWithSchedulerForCapability(
					context.Background(), &groupID, "", "", model, nil, OpenAIUpstreamTransportAny,
					OpenAIEndpointCapabilityResponsesNative, false, false, false, platform,
				)
				require.NoError(t, nativeErr, "decision=%+v", nativeDecision)
				require.NotNil(t, native)
				require.Equal(t, accounts[index].ID, native.Account.ID)
				require.Equal(t, []string{platform, platform}, repo.queriedPlatforms)
				if native.ReleaseFunc != nil {
					native.ReleaseFunc()
				}
			}
		})
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_DefaultDisabled_AllowsGrokChatAccount(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10113)
	accounts := []Account{
		{
			ID:          36041,
			Platform:    PlatformGrok,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForCapability(
		ctx,
		&groupID,
		"",
		"",
		"grok-4.3",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityChatCompletions,
		false,
		false,
		false,
		PlatformGrok,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(36041), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_GrokMediaCapabilityFiltersIneligibleAccounts(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10114)
	ineligible := Account{
		ID: 36051, Platform: PlatformGrok, Type: AccountTypeOAuth,
		Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5,
		Extra: map[string]any{GrokMediaEligibleExtraKey: false},
	}
	eligible := Account{
		ID: 36052, Platform: PlatformGrok, Type: AccountTypeOAuth,
		Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0,
		Extra: map[string]any{GrokMediaEligibleExtraKey: true},
	}
	newService := func(accounts []Account) *OpenAIGatewayService {
		cfg := &config.Config{}
		cfg.Gateway.Scheduling.LoadBatchEnabled = false
		return &OpenAIGatewayService{
			accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
			cache:              &schedulerTestGatewayCache{},
			cfg:                cfg,
			concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
		}
	}

	t.Run("media generation skips higher priority ineligible account", func(t *testing.T) {
		selection, _, err := newService([]Account{ineligible, eligible}).SelectAccountWithSchedulerForCapability(
			ctx, &groupID, "", "", "grok-imagine-video", nil,
			OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityGrokMediaGeneration,
			false, false, false, PlatformGrok,
		)

		require.NoError(t, err)
		require.NotNil(t, selection)
		require.NotNil(t, selection.Account)
		require.Equal(t, eligible.ID, selection.Account.ID)
	})

	t.Run("media generation fails closed when all accounts are ineligible", func(t *testing.T) {
		selection, _, err := newService([]Account{ineligible}).SelectAccountWithSchedulerForCapability(
			ctx, &groupID, "", "", "grok-imagine-video", nil,
			OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityGrokMediaGeneration,
			false, false, false, PlatformGrok,
		)

		require.Error(t, err)
		require.ErrorIs(t, err, ErrNoAvailableAccounts)
		require.ErrorContains(t, err, "filtered: endpoint_incompatible=1")
		require.Nil(t, selection)
	})

	t.Run("chat remains routable on media-ineligible account", func(t *testing.T) {
		selection, _, err := newService([]Account{ineligible}).SelectAccountWithSchedulerForCapability(
			ctx, &groupID, "", "", "grok-4.3", nil,
			OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityChatCompletions,
			false, false, false, PlatformGrok,
		)

		require.NoError(t, err)
		require.NotNil(t, selection)
		require.NotNil(t, selection.Account)
		require.Equal(t, ineligible.ID, selection.Account.ID)
	})
}

// Regression #4599: when the advanced scheduler's load-balance initial filter
// drops every candidate, the resulting "no available OpenAI accounts" error must
// carry per-reason exclusion counts. Previously all filter branches were silent
// (debug logs at best), so a 503 with excluded_account_count=0 could not be
// diagnosed from the error alone.
func TestOpenAIGatewayService_SelectAccountWithScheduler_NoAvailableErrorReportsQuotaAutoPauseExclusion(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := withOpenAIQuotaAutoPauseSettings(context.Background(), OpsOpenAIAccountQuotaAutoPauseSettings{DefaultThreshold7d: 0.9})
	groupID := int64(101201)
	accounts := []Account{
		{
			ID:          38101,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Extra: map[string]any{
				"codex_7d_used_percent":  95.0,
				"codex_7d_reset_at":      time.Now().Add(24 * time.Hour).Format(time.RFC3339),
				"codex_usage_updated_at": time.Now().Add(-time.Minute).Format(time.RFC3339),
			},
		},
	}
	cfg := &config.Config{}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx, &groupID, "", "", "gpt-5.4-mini", nil, OpenAIUpstreamTransportAny, false,
	)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, selection)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.EqualError(t, err, "no available OpenAI accounts supporting model: gpt-5.4-mini (pool=1, filtered: quota_auto_pause_7d=1)")
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_NoAvailableErrorAggregatesQuotaAndProfitExclusions(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	groupID := int64(101205)
	now := time.Now()
	quotaPaused := profitControlTestAccountWithRate(upstreamCostTestOAuthAccount(38131), 0.1)
	quotaPaused.Status = StatusActive
	quotaPaused.Schedulable = true
	quotaPaused.Concurrency = 1
	quotaPaused.Extra = map[string]any{
		"codex_7d_used_percent":  95.0,
		"codex_7d_reset_at":      now.Add(24 * time.Hour).Format(time.RFC3339),
		"codex_usage_updated_at": now.Add(-time.Minute).Format(time.RFC3339),
	}
	expensive := profitControlTestAccountWithRate(upstreamCostTestAccount(38132, UpstreamBillingProbeStatusOK, 0.8, now.Add(-time.Minute), 30*time.Minute), 0.8)
	expensive.Status = StatusActive
	expensive.Schedulable = true
	expensive.Concurrency = 1
	invalidRate := upstreamCostTestOAuthAccount(38133)
	invalidRate.Status = StatusActive
	invalidRate.Schedulable = true
	invalidRate.Concurrency = 1

	ctx := profitControlTestCtx(profitControlTestGroup(groupID, 0.5, 0))
	ctx = withOpenAIQuotaAutoPauseSettings(ctx, OpsOpenAIAccountQuotaAutoPauseSettings{DefaultThreshold7d: 0.9})
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{*quotaPaused, *expensive, *invalidRate}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{},
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithScheduler(
		ctx, &groupID, "", "", "gpt-5.4-mini", nil, OpenAIUpstreamTransportAny, false,
	)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, selection)
	require.EqualError(t, err, "no available OpenAI accounts supporting model: gpt-5.4-mini (pool=3, filtered: profit_invalid_account_rate=1 profit_threshold=1 quota_auto_pause_7d=1)")
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_NoAvailableErrorReportsModelNotSupported(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(101202)
	// OAuth account with empty model_mapping: foreign-family models (grok-*)
	// are not servable by Codex upstream (#3662) and are dropped by the filter.
	accounts := []Account{
		{
			ID:          38111,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{},
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx, &groupID, "", "", "grok-4.5", nil, OpenAIUpstreamTransportAny, false,
	)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, selection)
	require.Equal(t, OpenAISelectionFailureReasonModelUnsupported, decision.FailureReason)
	var selectionErr *OpenAIAccountSelectionError
	require.ErrorAs(t, err, &selectionErr)
	require.Equal(t, decision.FailureReason, selectionErr.Reason)
	require.Equal(t, decision.FailureDetail, selectionErr.Detail)
	require.EqualError(t, err, "no available OpenAI accounts supporting model: grok-4.5 (pool=1, filtered: model_not_supported=1)")
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_NoAvailableErrorAggregatesReasonsDeterministically(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := withOpenAIQuotaAutoPauseSettings(context.Background(), OpsOpenAIAccountQuotaAutoPauseSettings{DefaultThreshold7d: 0.9})
	groupID := int64(101203)
	quotaPaused := Account{
		ID:          38121,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Extra: map[string]any{
			"codex_7d_used_percent":  95.0,
			"codex_7d_reset_at":      time.Now().Add(24 * time.Hour).Format(time.RFC3339),
			"codex_usage_updated_at": time.Now().Add(-time.Minute).Format(time.RFC3339),
		},
	}
	mappingMiss := Account{
		ID:          38122,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Credentials: map[string]any{
			"model_mapping": map[string]any{"gpt-4o": "gpt-4o"},
		},
	}
	excluded := Account{
		ID:          38123,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{quotaPaused, mappingMiss, excluded}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{},
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithScheduler(
		ctx, &groupID, "", "", "gpt-5.4-mini", map[int64]struct{}{38123: {}}, OpenAIUpstreamTransportAny, false,
	)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, selection)
	// Reasons are sorted lexicographically, so the message is deterministic.
	require.EqualError(t, err, "no available OpenAI accounts supporting model: gpt-5.4-mini (pool=3, filtered: excluded=1 model_not_supported=1 quota_auto_pause_7d=1)")
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_NoAvailableErrorReportsEmptyPool(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(101204)
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{},
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithScheduler(
		ctx, &groupID, "", "", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false,
	)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	var typedErr *openAINoAvailableSelectionError
	require.ErrorAs(t, err, &typedErr)
	require.Nil(t, selection)
	require.EqualError(t, err, "no available OpenAI accounts supporting model: gpt-5.1 (pool=0)")
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_EnabledUsesAdvancedPreviousResponseRouting(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10107)
	accounts := []Account{
		{
			ID:          37001,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    5,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
			},
		},
		{
			ID:          37002,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.OAuthEnabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.StickyResponseIDTTLSeconds = 3600
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	store := svc.getOpenAIWSStateStore()
	require.NoError(t, store.BindResponseAccount(ctx, groupID, "resp_enabled_001", 37001, time.Hour))
	require.True(t, svc.isOpenAIAdvancedSchedulerEnabled(ctx))

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"resp_enabled_001",
		"",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(37001), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerPreviousResponse, decision.Layer)
	require.True(t, decision.StickyPreviousHit)
}

func TestOpenAISessionModesIgnoreLegacyStickyWeight(t *testing.T) {
	for _, mode := range []string{OpenAISchedulingDefault, OpenAISchedulingLRU, OpenAISchedulingSingleFirst, OpenAISchedulingLoadBalance, OpenAISchedulingSubscriptionPriority} {
		for _, advanced := range []bool{false, true} {
			for _, weighted := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/advanced=%t/weighted=%t", mode, advanced, weighted), func(t *testing.T) {
					resetOpenAIAdvancedSchedulerSettingCacheForTest()
					groupID := int64(101071)
					account := Account{ID: 37101, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}}
					svc := &OpenAIGatewayService{
						accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{account}},
						cache:       &schedulerTestGatewayCache{}, cfg: &config.Config{},
						concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
					}
					svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService(strconv.FormatBool(advanced), strconv.FormatBool(weighted))
					scheduler := svc.getOpenAIAccountScheduler(context.Background())
					if advanced {
						require.NotNil(t, scheduler)
					} else {
						require.Nil(t, scheduler)
						scheduler = newDefaultOpenAIAccountScheduler(svc, nil)
					}
					selection, decision, err := scheduler.Select(context.Background(), OpenAIAccountScheduleRequest{
						GroupID: &groupID, SessionHash: "ordinary", StickyAccountID: account.ID,
						RequestedModel: "gpt-5.1", Platform: PlatformOpenAI, StickyWeighted: weighted, SessionSchedulingMode: mode, LegacyLoadAwareness: !advanced,
					})
					require.NoError(t, err)
					require.NotNil(t, selection)
					defer releaseOpenAIAccountSelection(selection)
					require.Equal(t, account.ID, selection.Account.ID)
					if mode == OpenAISchedulingDefault && weighted {
						require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
					} else {
						require.Equal(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
					}
				})
			}
		}
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickyWeightedSessionInTopKUsesStickyFirst(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(101071)
	accounts := []Account{
		{
			ID:          37101,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    100,
			GroupIDs:    []int64{groupID},
		},
		{
			ID:          37102,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.LBTopK = 2
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 0.7
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 0.8
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 0.5
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.SessionSticky = 3
	cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{
		"openai:session_hash_weighted_topk": 37101,
	}}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              cache,
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true", "true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"session_hash_weighted_topk",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(37101), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.True(t, decision.StickySessionHit)
	require.Equal(t, 2, decision.TopK)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_AccountModelRouteOnlyUsesClaimingAccount(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(1010711)
	owner := Account{
		ID: 371011, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 10,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"model_mapping": map[string]any{"team-alias": "gpt-5.1"}},
	}
	nonOwner := Account{
		ID: 371012, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0,
		GroupIDs: []int64{groupID},
	}
	repo := schedulerTestOpenAIAccountRepo{accounts: []Account{owner, nonOwner}}
	ownership, err := (&GatewayService{accountRepo: repo}).resolveCompositeModelOwnership(ctx, groupID, "team-alias")
	require.NoError(t, err)
	require.Equal(t, CompositeModelOwnership{TargetPlatform: PlatformOpenAI, Matched: true}, ownership)
	ctx = WithCompositeRouteDecision(ctx, CompositeRouteDecision{
		Matched: true, Source: CompositeRouteSourceAccount, GroupID: groupID,
		PublicModel: "team-alias", TargetPlatform: ownership.TargetPlatform, UpstreamModel: "team-alias",
	})

	for _, tt := range []struct {
		name            string
		sessionHash     string
		sessionBindings map[string]int64
	}{
		{name: "initial filter excludes non owner"},
		{name: "non owner sticky hit is rejected", sessionHash: "non-owner", sessionBindings: map[string]int64{"openai:non-owner": nonOwner.ID}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Gateway.Scheduling.LoadBatchEnabled = false
			svc := &OpenAIGatewayService{
				accountRepo:        repo,
				cache:              &schedulerTestGatewayCache{sessionBindings: tt.sessionBindings},
				cfg:                cfg,
				rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
				concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
			}

			selection, _, selectErr := svc.SelectAccountWithScheduler(
				ctx, &groupID, "", tt.sessionHash, "team-alias", nil, OpenAIUpstreamTransportAny, false,
			)
			require.NoError(t, selectErr)
			require.NotNil(t, selection)
			require.NotNil(t, selection.Account)
			require.Equal(t, owner.ID, selection.Account.ID)
			if selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
			}
		})
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_AccountModelRouteDBRecheckFailsOverToOwner(t *testing.T) {
	ctx := context.Background()
	groupID := int64(1010712)
	mapping := map[string]any{"model_mapping": map[string]any{"team-alias": "gpt-5.1"}}
	stalePrimary := &Account{
		ID: 371021, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0,
		GroupIDs: []int64{groupID}, Credentials: mapping,
	}
	staleBackup := &Account{
		ID: 371022, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 10,
		GroupIDs: []int64{groupID}, Credentials: mapping,
	}
	dbPrimary := *stalePrimary
	dbPrimary.Credentials = nil
	dbBackup := *staleBackup
	repo := schedulerTestOpenAIAccountRepo{accounts: []Account{dbPrimary, dbBackup}}
	ctx = WithCompositeRouteDecision(ctx, CompositeRouteDecision{
		Matched: true, Source: CompositeRouteSourceAccount, GroupID: groupID,
		PublicModel: "team-alias", TargetPlatform: PlatformOpenAI, UpstreamModel: "team-alias",
	})
	acquiredIDs, releasedIDs := []int64{}, []int64{}
	svc := &OpenAIGatewayService{
		accountRepo:      repo,
		cfg:              &config.Config{RunMode: config.RunModeStandard},
		rateLimitService: newOpenAIAdvancedSchedulerRateLimitService("true"),
		schedulerSnapshot: &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{
			snapshotAccounts: []*Account{stalePrimary, staleBackup},
			accountsByID:     map[int64]*Account{stalePrimary.ID: stalePrimary, staleBackup.ID: staleBackup},
		}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{
			acquiredIDs: &acquiredIDs, releasedIDs: &releasedIDs,
		}),
	}

	selection, _, err := svc.SelectAccountWithScheduler(
		ctx, &groupID, "", "", "team-alias", nil, OpenAIUpstreamTransportAny, false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, dbBackup.ID, selection.Account.ID)
	if containsInt64(acquiredIDs, dbPrimary.ID) {
		require.Contains(t, releasedIDs, dbPrimary.ID)
	}
	require.Contains(t, acquiredIDs, dbBackup.ID)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickyWeightedPreviousRequiresMovableContext(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(101072)
	accounts := []Account{
		{
			ID:          37111,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    100,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
			},
		},
		{
			ID:          37112,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
			},
		},
	}
	cfg := newSchedulerTestOpenAIWSV2Config()
	cfg.Gateway.OpenAIWS.LBTopK = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 0.7
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 0.8
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 0.5
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true", "true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}
	store := svc.getOpenAIWSStateStore()
	require.NoError(t, store.BindResponseAccount(ctx, groupID, "resp_weighted_unmovable", 37111, time.Hour))

	selection, decision, err := svc.SelectAccountWithSchedulerForCapability(
		ctx,
		&groupID,
		"resp_weighted_unmovable",
		"",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityChatCompletions,
		false,
		false,
		true,
		PlatformOpenAI,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(37111), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerPreviousResponse, decision.Layer)
	require.True(t, decision.StickyPreviousHit)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}

	selection, decision, err = svc.SelectAccountWithSchedulerForCapability(
		ctx,
		&groupID,
		"resp_weighted_unmovable",
		"",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityChatCompletions,
		false,
		true,
		true,
		PlatformOpenAI,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(37112), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.False(t, decision.StickyPreviousHit)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_PreviousResponseCompactUnsupportedDeletesBinding(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(101073)
	accounts := []Account{
		{
			ID:          37121,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
				"openai_compact_mode":                           OpenAICompactModeForceOff,
			},
		},
		{
			ID:          37122,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    10,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
				"openai_compact_mode":                           OpenAICompactModeForceOn,
			},
		},
	}
	cfg := newSchedulerTestOpenAIWSV2Config()
	cfg.Gateway.OpenAIWS.LBTopK = 2
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 0.7
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 0.8
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 0.5
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}
	store := svc.getOpenAIWSStateStore()
	require.NoError(t, store.BindResponseAccount(ctx, groupID, "resp_compact_unsupported", 37121, time.Hour))

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"resp_compact_unsupported",
		"",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		true,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(37122), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.False(t, decision.StickyPreviousHit)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}

	accountID, err := store.GetResponseAccount(ctx, groupID, "resp_compact_unsupported")
	require.NoError(t, err)
	require.Zero(t, accountID)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_Enabled_EmbeddingsSkipsChatOnlyAccount(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10111)
	accounts := []Account{
		{
			ID:          37011,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			Credentials: map[string]any{
				"openai_capabilities": []any{"chat_completions"},
			},
		},
		{
			ID:          37012,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    5,
			Credentials: map[string]any{
				"openai_capabilities": []any{"chat_completions", "embeddings"},
			},
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForCapability(
		ctx,
		&groupID,
		"",
		"",
		"text-embedding-3-small",
		nil,
		OpenAIUpstreamTransportHTTPSSE,
		OpenAIEndpointCapabilityEmbeddings,
		false,
		false,
		true,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(37012), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.Equal(t, 1, decision.CandidateCount)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_Enabled_EmbeddingsSkipsChatOnlyStickyBindings(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(10112)
	accounts := []Account{
		{
			ID:          37021,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			Credentials: map[string]any{
				"openai_capabilities": []any{"chat_completions"},
			},
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
			},
		},
		{
			ID:          37022,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    5,
			Credentials: map[string]any{
				"openai_capabilities": []any{"chat_completions", "embeddings"},
			},
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
			},
		},
	}
	cfg := newSchedulerTestOpenAIWSV2Config()
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	cache := &schedulerTestGatewayCache{
		sessionBindings: map[string]int64{
			"openai:session_hash_embeddings": 37021,
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              cache,
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}
	store := svc.getOpenAIWSStateStore()
	require.NoError(t, store.BindResponseAccount(ctx, groupID, "resp_embeddings_chat_only", 37021, time.Hour))

	selection, decision, err := svc.SelectAccountWithSchedulerForCapability(
		ctx,
		&groupID,
		"resp_embeddings_chat_only",
		"session_hash_embeddings",
		"text-embedding-3-small",
		nil,
		OpenAIUpstreamTransportHTTPSSE,
		OpenAIEndpointCapabilityEmbeddings,
		false,
		false,
		true,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(37022), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.False(t, decision.StickyPreviousHit)
	require.False(t, decision.StickySessionHit)
	require.Equal(t, int64(37022), cache.sessionBindings["openai:session_hash_embeddings"])
}

func TestOpenAIGatewayService_OpenAIAccountSchedulerMetrics_DisabledNoOp(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	svc := &OpenAIGatewayService{}
	ttft := 120
	svc.ReportOpenAIAccountScheduleResult(&Account{ID: 10}, "", true, &ttft)
	svc.RecordOpenAIAccountSwitch()

	snapshot := svc.SnapshotOpenAIAccountSchedulerMetrics()
	require.Equal(t, OpenAIAccountSchedulerMetricsSnapshot{}, snapshot)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_SkipsQuarantinedSharedProxy(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	proxyA := int64(4698)
	proxyB := int64(4699)
	accounts := []Account{
		{ID: 469801, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, ProxyID: &proxyA},
		{ID: 469802, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, ProxyID: &proxyA},
		{ID: 469803, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5, ProxyID: &proxyB},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
		openaiProxyStreamCircuit: newOpenAIProxyStreamCircuit(openAIProxyStreamCircuitSettings{
			failureThreshold: 1,
			failureWindow:    time.Minute,
			quarantineTTL:    10 * time.Minute,
			maxEntries:       16,
		}),
	}
	svc.openaiProxyStreamCircuit.recordFailure(proxyA, time.Now())

	selection, _, err := svc.SelectAccountWithScheduler(
		context.Background(), nil, "", "", "gpt-5.6-sol", nil, OpenAIUpstreamTransportAny, false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(469803), selection.Account.ID)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_FailsOpenWhenAllProxiesQuarantined(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	// Every schedulable account shares the quarantined proxy: the circuit must
	// degrade to a preference instead of zeroing out capacity (#5056).
	proxyA := int64(5056)
	accounts := []Account{
		{ID: 505601, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, ProxyID: &proxyA},
		{ID: 505602, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5, ProxyID: &proxyA},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
		openaiProxyStreamCircuit: newOpenAIProxyStreamCircuit(openAIProxyStreamCircuitSettings{
			failureThreshold: 1,
			failureWindow:    time.Minute,
			quarantineTTL:    10 * time.Minute,
			maxEntries:       16,
		}),
	}
	tripped, _ := svc.openaiProxyStreamCircuit.recordFailure(proxyA, time.Now())
	require.True(t, tripped)

	selection, _, err := svc.SelectAccountWithScheduler(
		context.Background(), nil, "", "", "gpt-5.6-sol", nil, OpenAIUpstreamTransportAny, false,
	)
	require.NoError(t, err, "quarantine must fail open instead of returning no available accounts")
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.NotNil(t, selection.Account.ProxyID)
	require.Equal(t, proxyA, *selection.Account.ProxyID)
	require.True(t, svc.openaiProxyStreamCircuit.isBlocked(proxyA, time.Now()),
		"fail-open must not clear the quarantine; only a completed stream or TTL expiry does")
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_SessionStickyRateLimitedAccountFallsBackToFreshCandidate(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10101)
	rateLimitedUntil := time.Now().Add(30 * time.Minute)
	staleSticky := &Account{ID: 31001, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, GroupIDs: []int64{groupID}, Credentials: openAITestOAuthRefreshCredentials()}
	staleBackup := &Account{ID: 31002, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5, GroupIDs: []int64{groupID}, Credentials: openAITestOAuthRefreshCredentials()}
	freshSticky := &Account{ID: 31001, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, GroupIDs: []int64{groupID}, RateLimitResetAt: &rateLimitedUntil, Credentials: openAITestOAuthRefreshCredentials()}
	freshBackup := &Account{ID: 31002, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5, GroupIDs: []int64{groupID}, Credentials: openAITestOAuthRefreshCredentials()}
	cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:session_hash_rate_limited": 31001}}
	snapshotCache := &openAISnapshotCacheStub{snapshotAccounts: []*Account{staleSticky, staleBackup}, accountsByID: map[int64]*Account{31001: freshSticky, 31002: freshBackup}}
	snapshotService := &SchedulerSnapshotService{cache: snapshotCache}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{*freshSticky, *freshBackup}},
		cache:              cache,
		cfg:                &config.Config{},
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		schedulerSnapshot:  snapshotService,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "session_hash_rate_limited", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(31002), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
}

func TestOpenAIGatewayService_SelectAccountForModelWithExclusions_AutoPauseBy5hThreshold(t *testing.T) {
	ctx := context.Background()
	primary := Account{
		ID:          35001,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Extra: map[string]any{
			"codex_5h_used_percent":   95.0,
			"auto_pause_5h_threshold": 0.95,
		},
	}
	secondary := Account{ID: 35002, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5}
	svc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{primary, secondary}}, cfg: &config.Config{}}

	account, err := svc.SelectAccountForModelWithExclusions(ctx, nil, "", "gpt-5.1", nil)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(35002), account.ID)
}

func TestOpenAIGatewayService_SelectAccountForModelWithExclusions_AllowsBelow5hThreshold(t *testing.T) {
	ctx := context.Background()
	primary := Account{
		ID:          35101,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Extra: map[string]any{
			"codex_5h_used_percent":   80.0,
			"auto_pause_5h_threshold": 0.95,
		},
	}
	secondary := Account{ID: 35102, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5}
	svc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{primary, secondary}}, cfg: &config.Config{}}

	account, err := svc.SelectAccountForModelWithExclusions(ctx, nil, "", "gpt-5.1", nil)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(35101), account.ID)
}

func TestOpenAIGatewayService_SelectAccountForModelWithExclusions_AutoPauseBy7dThreshold(t *testing.T) {
	ctx := context.Background()
	primary := Account{
		ID:          35201,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Extra: map[string]any{
			"codex_7d_used_percent":   95.0,
			"auto_pause_7d_threshold": 0.95,
		},
	}
	secondary := Account{ID: 35202, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5}
	svc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{primary, secondary}}, cfg: &config.Config{}}

	account, err := svc.SelectAccountForModelWithExclusions(ctx, nil, "", "gpt-5.1", nil)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(35202), account.ID)
}

func TestOpenAIGatewayService_SelectAccountForModelWithExclusions_UnconfiguredThresholdKeepsLegacyBehavior(t *testing.T) {
	ctx := context.Background()
	primary := Account{ID: 35301, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, Extra: map[string]any{"codex_5h_used_percent": 99.0, "codex_7d_used_percent": 99.0}}
	secondary := Account{ID: 35302, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5}
	svc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{primary, secondary}}, cfg: &config.Config{}}

	account, err := svc.SelectAccountForModelWithExclusions(ctx, nil, "", "gpt-5.1", nil)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(35301), account.ID)
}

func TestOpenAIGatewayService_SelectAccountForModelWithExclusions_UsesGlobalDefaultThreshold(t *testing.T) {
	ctx := withOpenAIQuotaAutoPauseSettings(context.Background(), OpsOpenAIAccountQuotaAutoPauseSettings{DefaultThreshold5h: 0.95})
	primary := Account{
		ID:          35401,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Extra: map[string]any{
			"codex_5h_used_percent": 95.0,
		},
	}
	secondary := Account{ID: 35402, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5}
	svc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{primary, secondary}}, cfg: &config.Config{}}

	account, err := svc.SelectAccountForModelWithExclusions(ctx, nil, "", "gpt-5.1", nil)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(35402), account.ID)
}

// Regression: a per-account explicit-disable flag exempts the account from auto-pause
// even when a global default threshold is set. Without this, "leave threshold blank"
// silently falls back to global default and admins have no way to whitelist a single
// account.
func TestOpenAIGatewayService_SelectAccountForModelWithExclusions_PerAccountDisableOverridesGlobalDefault(t *testing.T) {
	ctx := withOpenAIQuotaAutoPauseSettings(context.Background(), OpsOpenAIAccountQuotaAutoPauseSettings{DefaultThreshold5h: 0.95})
	// Account has high usage AND no per-account threshold (would normally fall back to
	// the global default and get paused), but the explicit disable flag is set.
	primary := Account{
		ID:          35701,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Extra: map[string]any{
			"codex_5h_used_percent":  99.0,
			"auto_pause_5h_disabled": true,
		},
	}
	secondary := Account{ID: 35702, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5}
	svc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{primary, secondary}}, cfg: &config.Config{}}

	account, err := svc.SelectAccountForModelWithExclusions(ctx, nil, "", "gpt-5.1", nil)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(35701), account.ID)
}

// Disable is per-window: disabling only 5h must still allow 7d auto-pause to fire.
func TestOpenAIGatewayService_SelectAccountForModelWithExclusions_PerWindowDisableScoped(t *testing.T) {
	ctx := context.Background()
	primary := Account{
		ID:          35801,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Extra: map[string]any{
			"codex_5h_used_percent":   99.0,
			"codex_7d_used_percent":   99.0,
			"auto_pause_5h_disabled":  true,
			"auto_pause_7d_threshold": 0.95,
		},
	}
	secondary := Account{ID: 35802, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5}
	svc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{primary, secondary}}, cfg: &config.Config{}}

	account, err := svc.SelectAccountForModelWithExclusions(ctx, nil, "", "gpt-5.1", nil)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(35802), account.ID, "7d auto-pause must still fire even though 5h is disabled")
}

func TestOpenAIGatewayService_SelectAccountForModelWithExclusions_StaleUsageWindowResetSkipsPause(t *testing.T) {
	ctx := context.Background()
	// Usage is over threshold but the window's reset time has already passed, so the
	// cached percentage is stale (the real window rolled over) and the account must NOT
	// stay paused — otherwise it could be skipped forever with no traffic to refresh it.
	primary := Account{
		ID:          35501,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Extra: map[string]any{
			"codex_5h_used_percent":   99.0,
			"auto_pause_5h_threshold": 0.95,
			"codex_5h_reset_at":       time.Now().Add(-time.Minute).Format(time.RFC3339),
		},
	}
	secondary := Account{ID: 35502, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5}
	svc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{primary, secondary}}, cfg: &config.Config{}}

	account, err := svc.SelectAccountForModelWithExclusions(ctx, nil, "", "gpt-5.1", nil)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(35501), account.ID)
}

func TestOpenAIGatewayService_SelectAccountForModelWithExclusions_FreshUsageWindowStillPauses(t *testing.T) {
	ctx := context.Background()
	// Same as above but the window has not reset yet, so the account stays paused.
	primary := Account{
		ID:          35601,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Extra: map[string]any{
			"codex_5h_used_percent":   99.0,
			"auto_pause_5h_threshold": 0.95,
			"codex_5h_reset_at":       time.Now().Add(time.Hour).Format(time.RFC3339),
		},
	}
	secondary := Account{ID: 35602, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5}
	svc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{primary, secondary}}, cfg: &config.Config{}}

	account, err := svc.SelectAccountForModelWithExclusions(ctx, nil, "", "gpt-5.1", nil)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(35602), account.ID)
}

// Issue #2994: an account poisoned with an inflated used% (e.g. from the reverted #2918
// inversion) gets excluded from scheduling, and a paused account never receives traffic to
// refresh its snapshot. When the snapshot is stale (codex_usage_updated_at older than the
// staleness bound) the account must be allowed a request so it can self-heal from the real
// response headers when no valid future window reset is known.
func TestOpenAIGatewayService_SelectAccountForModelWithExclusions_StaleUsageSnapshotSkipsPause_Issue2994(t *testing.T) {
	ctx := context.Background()
	primary := Account{
		ID:          35701,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Extra: map[string]any{
			"codex_5h_used_percent":   99.0,
			"auto_pause_5h_threshold": 0.95,
			// No reset time is known, so stale snapshot self-heal applies.
			// Snapshot is stale: older than openAICodexAutoPauseStaleAfter (2h).
			"codex_usage_updated_at": time.Now().Add(-3 * time.Hour).Format(time.RFC3339),
		},
	}
	secondary := Account{ID: 35702, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5}
	svc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{primary, secondary}}, cfg: &config.Config{}}

	account, err := svc.SelectAccountForModelWithExclusions(ctx, nil, "", "gpt-5.1", nil)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(35701), account.ID)
}

// Issue #2994 guardrail: a genuinely-exhausted account whose snapshot was refreshed recently
// (codex_usage_updated_at fresh) must STILL be auto-paused. The stale self-heal must not let a
// real 99%-used account escape pause.
func TestOpenAIGatewayService_SelectAccountForModelWithExclusions_FreshExhaustedSnapshotStillPauses_Issue2994(t *testing.T) {
	ctx := context.Background()
	primary := Account{
		ID:          35801,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Extra: map[string]any{
			"codex_5h_used_percent":   99.0,
			"auto_pause_5h_threshold": 0.95,
			"codex_5h_reset_at":       time.Now().Add(time.Hour).Format(time.RFC3339),
			// Snapshot refreshed 1 minute ago: not stale, so the account stays paused.
			"codex_usage_updated_at": time.Now().Add(-time.Minute).Format(time.RFC3339),
		},
	}
	secondary := Account{ID: 35802, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5}
	svc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{primary, secondary}}, cfg: &config.Config{}}

	account, err := svc.SelectAccountForModelWithExclusions(ctx, nil, "", "gpt-5.1", nil)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(35802), account.ID)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_FallsBackToDBWhenSnapshotBucketIsEmpty(t *testing.T) {
	ctx := context.Background()
	groupID := int64(101011)
	dbAccount := Account{
		ID:          31011,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: openAITestOAuthRefreshCredentials(),
	}
	snapshotCache := &openAISnapshotCacheStub{snapshotHit: true, accountsByID: map[int64]*Account{dbAccount.ID: &dbAccount}}
	snapshotService := &SchedulerSnapshotService{cache: snapshotCache, accountRepo: stubOpenAIAccountRepo{accounts: []Account{dbAccount}}}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{dbAccount}},
		cfg:                &config.Config{},
		schedulerSnapshot:  snapshotService,
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, dbAccount.ID, selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_DBFallbackErrorUsesFinalFailureReason(t *testing.T) {
	ctx := context.Background()
	groupID := int64(101014)
	snapshotChatOnly := &Account{
		ID:          31014,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
		},
	}
	dbModelUnsupported := Account{
		ID:          31015,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: openAITestOAuthRefreshCredentials(),
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{dbModelUnsupported}},
		cfg:                &config.Config{},
		schedulerSnapshot:  &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{snapshotAccounts: []*Account{snapshotChatOnly}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&groupID,
		"",
		"",
		"grok-4.5",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponsesCompact,
	)

	require.Nil(t, selection)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Equal(t, OpenAISelectionFailureReasonModelUnsupported, decision.FailureReason)
	require.Contains(t, decision.FailureDetail, "snapshot_failure_reason="+OpenAISelectionFailureReasonEndpointIncompatible)
	var selectionErr *OpenAIAccountSelectionError
	require.ErrorAs(t, err, &selectionErr)
	require.Equal(t, decision.FailureReason, selectionErr.Reason)
	require.Equal(t, decision.FailureDetail, selectionErr.Detail)
	require.False(t, IsOpenAIAccountSelectionFailureReason(err, OpenAISelectionFailureReasonEndpointIncompatible))
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_DBFallbackQueryErrorReclassifiesSnapshotEndpointFailure(t *testing.T) {
	ctx := context.Background()
	groupID := int64(101015)
	snapshotChatOnly := &Account{
		ID:          31016,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
		},
	}
	dbErr := errors.New("postgres connection reset")
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerQueryErrorAccountRepo{queryErr: dbErr},
		cfg:                &config.Config{},
		schedulerSnapshot:  &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{snapshotAccounts: []*Account{snapshotChatOnly}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.4",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponsesCompact,
	)

	require.Nil(t, selection)
	require.ErrorIs(t, err, dbErr)
	require.Equal(t, "concurrency_backend_error", decision.FailureReason)
	require.Contains(t, decision.FailureDetail, "db_fallback_query_failed=")
	require.Contains(t, decision.FailureDetail, "snapshot_failure_reason="+OpenAISelectionFailureReasonEndpointIncompatible)
	var selectionErr *OpenAIAccountSelectionError
	require.ErrorAs(t, err, &selectionErr)
	require.Equal(t, decision.FailureReason, selectionErr.Reason)
	require.Equal(t, decision.FailureDetail, selectionErr.Detail)
	require.False(t, IsOpenAIAccountSelectionFailureReason(err, OpenAISelectionFailureReasonEndpointIncompatible))
	require.False(t, errors.Is(err, ErrNoAvailableAccounts))
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_DBFallbackConcurrencyErrorReclassifiesSnapshotEndpointFailure(t *testing.T) {
	ctx := context.Background()
	groupID := int64(101016)
	snapshotChatOnly := &Account{
		ID:          31017,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
		},
	}
	dbAccount := Account{
		ID:          31018,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: openAITestOAuthRefreshCredentials(),
	}
	concurrencyErr := errors.New("redis load batch unavailable")
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{dbAccount}},
		cfg:                &config.Config{},
		schedulerSnapshot:  &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{snapshotAccounts: []*Account{snapshotChatOnly}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{acquireErr: concurrencyErr}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.4",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponsesCompact,
	)

	require.Nil(t, selection)
	require.ErrorIs(t, err, concurrencyErr)
	require.Equal(t, "concurrency_backend_error", decision.FailureReason)
	require.Contains(t, decision.FailureDetail, "snapshot_failure_reason="+OpenAISelectionFailureReasonEndpointIncompatible)
	require.False(t, IsOpenAIAccountSelectionFailureReason(err, OpenAISelectionFailureReasonEndpointIncompatible))
	var selectionErr *OpenAIAccountSelectionError
	require.ErrorAs(t, err, &selectionErr)
	require.Equal(t, decision.FailureReason, selectionErr.Reason)
	require.Equal(t, decision.FailureDetail, selectionErr.Detail)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_DoesNotSelectAccountRemovedFromGroupAfterSnapshotInvalidation(t *testing.T) {
	ctx := context.Background()
	groupID, otherGroupID := int64(101012), int64(101013)
	removedAccount := Account{
		ID:          31012,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{otherGroupID},
		Credentials: openAITestOAuthRefreshCredentials(),
	}
	snapshotCache := &openAISnapshotCacheStub{
		snapshotHit: true,
	}
	snapshotService := &SchedulerSnapshotService{cache: snapshotCache, accountRepo: stubOpenAIAccountRepo{accounts: []Account{removedAccount}}}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{removedAccount}},
		cfg:                &config.Config{},
		schedulerSnapshot:  snapshotService,
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)

	require.Error(t, err)
	require.True(t, errors.Is(err, ErrNoAvailableAccounts) || strings.Contains(err.Error(), "no available OpenAI accounts"))
	require.Nil(t, selection)
	require.Contains(t, []string{"warm_pool_empty", "all_candidates_filtered", "all_candidates_became_unschedulable", "no_available_accounts"}, decision.FailureReason)
}

func TestOpenAIGatewayService_ResolveNoAvailableAccountClientMessage_DetectsAuthBlockedCandidates(t *testing.T) {
	ctx := context.Background()
	groupID := int64(88)
	repo := authCandidateAccountRepo{accounts: []Account{{
		ID:           8801,
		Platform:     PlatformOpenAI,
		Type:         AccountTypeOAuth,
		Status:       StatusError,
		ErrorMessage: "Access forbidden (403): workspace forbidden",
		GroupIDs:     []int64{groupID},
	}}}
	svc := &OpenAIGatewayService{accountRepo: repo}

	msg := svc.ResolveNoAvailableAccountClientMessage(ctx, &groupID, "")
	require.Equal(t, "Upstream authentication failed, please contact administrator", msg)
}

func TestOpenAIGatewayService_SelectAccountForModelWithExclusions_SkipsFreshlyRateLimitedSnapshotCandidate(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10102)
	rateLimitedUntil := time.Now().Add(30 * time.Minute)
	stalePrimary := &Account{ID: 32001, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, GroupIDs: []int64{groupID}}
	staleSecondary := &Account{ID: 32002, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5, GroupIDs: []int64{groupID}}
	freshPrimary := &Account{ID: 32001, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, GroupIDs: []int64{groupID}, RateLimitResetAt: &rateLimitedUntil}
	freshSecondary := &Account{ID: 32002, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5, GroupIDs: []int64{groupID}}
	snapshotCache := &openAISnapshotCacheStub{snapshotAccounts: []*Account{stalePrimary, staleSecondary}, accountsByID: map[int64]*Account{32001: freshPrimary, 32002: freshSecondary}}
	snapshotService := &SchedulerSnapshotService{cache: snapshotCache}
	svc := &OpenAIGatewayService{
		accountRepo:       schedulerTestOpenAIAccountRepo{accounts: []Account{*freshPrimary, *freshSecondary}},
		cfg:               &config.Config{},
		rateLimitService:  newOpenAIAdvancedSchedulerRateLimitService("true"),
		schedulerSnapshot: snapshotService,
	}

	account, err := svc.SelectAccountForModelWithExclusions(ctx, &groupID, "", "gpt-5.1", nil)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(32002), account.ID)
}

func TestOpenAIGatewayService_SelectAccountForModelWithExclusions_ModelRateLimitOnlySkipsThatModel(t *testing.T) {
	ctx := context.Background()
	resetAt := time.Now().Add(30 * time.Minute).Format(time.RFC3339)
	primary := Account{
		ID:          32101,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Extra: map[string]any{
			modelRateLimitsKey: map[string]any{
				"gpt-5.4": map[string]any{
					"rate_limit_reset_at": resetAt,
				},
			},
		},
	}
	secondary := Account{
		ID:          32102,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    5,
	}
	svc := &OpenAIGatewayService{
		accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{primary, secondary}},
		cfg:         &config.Config{},
	}

	account, err := svc.SelectAccountForModelWithExclusions(ctx, nil, "", "gpt-5.4", nil)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(32102), account.ID)

	account, err = svc.SelectAccountForModelWithExclusions(ctx, nil, "", "gpt-5.3", nil)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(32101), account.ID)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_SessionStickyCachePrefilterRunsBeforeFreshDBRecheck(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10103)
	rateLimitedUntil := time.Now().Add(30 * time.Minute)
	staleSticky := &Account{ID: 33001, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, GroupIDs: []int64{groupID}, Credentials: openAITestOAuthRefreshCredentials()}
	staleBackup := &Account{ID: 33002, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5, GroupIDs: []int64{groupID}, Credentials: openAITestOAuthRefreshCredentials()}
	cachedSticky := &Account{ID: 33001, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, GroupIDs: []int64{groupID}, RateLimitResetAt: &rateLimitedUntil, Credentials: openAITestOAuthRefreshCredentials()}
	cachedBackup := &Account{ID: 33002, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5, GroupIDs: []int64{groupID}, Credentials: openAITestOAuthRefreshCredentials()}
	dbSticky := Account{ID: 33001, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, GroupIDs: []int64{groupID}, Credentials: openAITestOAuthRefreshCredentials()}
	dbBackup := Account{ID: 33002, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5, GroupIDs: []int64{groupID}, Credentials: openAITestOAuthRefreshCredentials()}
	cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:session_hash_snapshot_cache": 33001}}
	snapshotCache := &openAISnapshotCacheStub{
		snapshotAccounts: []*Account{staleSticky, staleBackup},
		accountsByID:     map[int64]*Account{33001: cachedSticky, 33002: cachedBackup},
	}
	snapshotService := &SchedulerSnapshotService{cache: snapshotCache}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{dbSticky, dbBackup}},
		cache:              cache,
		cfg:                &config.Config{},
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		schedulerSnapshot:  snapshotService,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "session_hash_snapshot_cache", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(33002), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.False(t, decision.StickySessionHit)
}

func TestDefaultOpenAIAccountScheduler_TryAcquirePreservesFreshDBAccount(t *testing.T) {
	ctx := context.Background()
	groupID := int64(101031)
	stale := &Account{
		ID:          33011,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "snapshot-stale"},
	}
	fresh := &Account{
		ID:          stale.ID,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 8,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "db-fresh"},
	}
	repo := &sequentialOpenAIAccountRepo{
		stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{*fresh}},
		getByIDResults:        []sequentialOpenAIAccountRepoGetByIDResult{{account: fresh}},
	}
	acquiredMaxConcurrency := 0
	svc := &OpenAIGatewayService{
		accountRepo: repo,
		cfg:         &config.Config{},
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			acquiredMaxConcurrency = maxConcurrency
			return true, nil
		}}),
		schedulerSnapshot: &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{accountsByID: map[int64]*Account{stale.ID: stale}}},
	}
	scheduler := &defaultOpenAIAccountScheduler{service: svc, stats: newOpenAIAccountRuntimeStats()}
	req := OpenAIAccountScheduleRequest{
		GroupID:                 &groupID,
		Platform:                PlatformOpenAI,
		RequiredAccountPlatform: PlatformOpenAI,
		RequiredTransport:       OpenAIUpstreamTransportAny,
		RequiredCapability:      OpenAIEndpointCapabilityAny,
	}

	selection, compactBlocked, err := scheduler.tryAcquireOpenAISelectionOrder(ctx, req, []openAIAccountCandidateScore{{account: stale}})

	require.NoError(t, err)
	require.False(t, compactBlocked)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.True(t, selection.Acquired)
	require.Equal(t, "db-fresh", selection.Account.GetOpenAIApiKey())
	require.Equal(t, 8, selection.Account.Concurrency)
	require.Equal(t, 8, acquiredMaxConcurrency)
	require.Equal(t, 1, repo.getByIDCalls)
}

func TestOpenAIGatewayService_SelectAccountForModelWithExclusions_UsesCachePrefilterBeforeFreshDBFinalRecheck(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10104)
	rateLimitedUntil := time.Now().Add(30 * time.Minute)
	stalePrimary := &Account{ID: 34001, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, GroupIDs: []int64{groupID}, Credentials: openAITestOAuthRefreshCredentials()}
	staleSecondary := &Account{ID: 34002, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5, GroupIDs: []int64{groupID}, Credentials: openAITestOAuthRefreshCredentials()}
	cachedPrimary := &Account{ID: 34001, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, GroupIDs: []int64{groupID}, RateLimitResetAt: &rateLimitedUntil, Credentials: openAITestOAuthRefreshCredentials()}
	cachedSecondary := &Account{ID: 34002, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5, GroupIDs: []int64{groupID}, Credentials: openAITestOAuthRefreshCredentials()}
	dbPrimary := Account{ID: 34001, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, GroupIDs: []int64{groupID}, Credentials: openAITestOAuthRefreshCredentials()}
	dbSecondary := Account{ID: 34002, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5, GroupIDs: []int64{groupID}}
	snapshotCache := &openAISnapshotCacheStub{
		snapshotAccounts: []*Account{stalePrimary, staleSecondary},
		accountsByID:     map[int64]*Account{34001: cachedPrimary, 34002: cachedSecondary},
	}
	snapshotService := &SchedulerSnapshotService{cache: snapshotCache}
	svc := &OpenAIGatewayService{
		accountRepo:       schedulerTestOpenAIAccountRepo{accounts: []Account{dbPrimary, dbSecondary}},
		cfg:               &config.Config{},
		rateLimitService:  newOpenAIAdvancedSchedulerRateLimitService("true"),
		schedulerSnapshot: snapshotService,
	}

	account, err := svc.SelectAccountForModelWithExclusions(ctx, &groupID, "", "gpt-5.1", nil)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(34002), account.ID)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_DBFreshGroupRecheckReleasesMovedAccount(t *testing.T) {
	ctx := context.Background()
	groupID, otherGroupID := int64(10105), int64(10106)
	stalePrimary := &Account{ID: 34101, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, GroupIDs: []int64{groupID}}
	staleBackup := &Account{ID: 34102, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 10, GroupIDs: []int64{groupID}}
	dbPrimary := *stalePrimary
	dbPrimary.GroupIDs = []int64{otherGroupID}
	dbBackup := *staleBackup
	snapshotCache := &openAISnapshotCacheStub{
		snapshotAccounts: []*Account{stalePrimary, staleBackup},
		accountsByID:     map[int64]*Account{stalePrimary.ID: stalePrimary, staleBackup.ID: staleBackup},
	}
	acquiredIDs, releasedIDs := []int64{}, []int64{}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	svc := &OpenAIGatewayService{
		accountRepo:       schedulerTestOpenAIAccountRepo{accounts: []Account{dbPrimary, dbBackup}},
		cfg:               cfg,
		schedulerSnapshot: &SchedulerSnapshotService{cache: snapshotCache},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{
			acquiredIDs: &acquiredIDs,
			releasedIDs: &releasedIDs,
		}),
	}
	scheduler := &defaultOpenAIAccountScheduler{service: svc}

	selection, _, err := scheduler.tryAcquireOpenAISelectionOrder(ctx, OpenAIAccountScheduleRequest{
		GroupID: &groupID, Platform: PlatformOpenAI, RequestedModel: "gpt-5.1",
	}, []openAIAccountCandidateScore{
		{account: stalePrimary, loadInfo: &AccountLoadInfo{AccountID: stalePrimary.ID}},
		{account: staleBackup, loadInfo: &AccountLoadInfo{AccountID: staleBackup.ID}},
	})
	require.NoError(t, err)
	require.Equal(t, staleBackup.ID, selection.Account.ID)
	require.Equal(t, []int64{stalePrimary.ID, staleBackup.ID}, acquiredIDs)
	require.Equal(t, []int64{stalePrimary.ID}, releasedIDs)
	selection.ReleaseFunc()
}

func TestOpenAIGatewayService_SelectAccountWithLoadAwareness_DBFreshGroupRecheckWaitsOnValidAccount(t *testing.T) {
	ctx := context.Background()
	groupID, otherGroupID := int64(10107), int64(10108)
	stalePrimary := &Account{ID: 34201, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, GroupIDs: []int64{groupID}}
	staleBackup := &Account{ID: 34202, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 10, GroupIDs: []int64{groupID}}
	dbPrimary := *stalePrimary
	dbPrimary.GroupIDs = []int64{otherGroupID}
	dbBackup := *staleBackup
	snapshotCache := &openAISnapshotCacheStub{
		snapshotAccounts: []*Account{stalePrimary, staleBackup},
		accountsByID:     map[int64]*Account{stalePrimary.ID: stalePrimary, staleBackup.ID: staleBackup},
	}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Gateway.Scheduling.LoadBatchEnabled = true
	svc := &OpenAIGatewayService{
		accountRepo:       schedulerTestOpenAIAccountRepo{accounts: []Account{dbPrimary, dbBackup}},
		cfg:               cfg,
		schedulerSnapshot: &SchedulerSnapshotService{cache: snapshotCache},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{
			acquireResults: map[int64]bool{staleBackup.ID: false},
		}),
	}

	selection, err := svc.SelectAccountWithLoadAwareness(ctx, &groupID, "", "gpt-5.1", nil)
	require.NoError(t, err)
	require.NotNil(t, selection.WaitPlan)
	require.Equal(t, staleBackup.ID, selection.Account.ID)
	require.Equal(t, staleBackup.ID, selection.WaitPlan.AccountID)
}

func TestOpenAIGatewayService_RecheckSelectedOpenAIAccountFromDB_SimpleModeUsesFullPool(t *testing.T) {
	grouped := Account{ID: 34301, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{99}}
	svc := &OpenAIGatewayService{
		accountRepo:       schedulerTestOpenAIAccountRepo{accounts: []Account{grouped}},
		cfg:               &config.Config{RunMode: config.RunModeSimple},
		schedulerSnapshot: &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{}},
	}
	requestedGroupID := int64(100)

	for _, groupID := range []*int64{nil, &requestedGroupID} {
		fresh := svc.recheckSelectedOpenAIAccountFromDB(context.Background(), &grouped, groupID, PlatformOpenAI, "gpt-5.1", false, "")
		require.NotNil(t, fresh)
		require.Equal(t, grouped.ID, fresh.ID)
	}

	ungrouped := grouped
	ungrouped.ID++
	ungrouped.GroupIDs = nil
	standardSvc := &OpenAIGatewayService{
		accountRepo:       schedulerTestOpenAIAccountRepo{accounts: []Account{grouped, ungrouped}},
		cfg:               &config.Config{RunMode: config.RunModeStandard},
		schedulerSnapshot: &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{}},
	}
	require.Nil(t, standardSvc.recheckSelectedOpenAIAccountFromDB(context.Background(), &grouped, nil, PlatformOpenAI, "gpt-5.1", false, ""))
	require.NotNil(t, standardSvc.recheckSelectedOpenAIAccountFromDB(context.Background(), &ungrouped, nil, PlatformOpenAI, "gpt-5.1", false, ""))
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_PreviousResponseSticky(t *testing.T) {
	ctx := context.Background()
	groupID := int64(9)
	account := Account{
		ID:          1001,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 2,
		GroupIDs:    []int64{groupID},
		Extra: map[string]any{
			"openai_apikey_responses_websockets_v2_enabled": true,
		},
	}
	cache := &schedulerTestGatewayCache{}
	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.OAuthEnabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.StickySessionTTLSeconds = 1800
	cfg.Gateway.OpenAIWS.StickyResponseIDTTLSeconds = 3600

	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{account}},
		cache:              cache,
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	store := svc.getOpenAIWSStateStore()
	require.NoError(t, store.BindResponseAccount(ctx, groupID, "resp_prev_001", account.ID, time.Hour))

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"resp_prev_001",
		"session_hash_001",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, account.ID, selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerPreviousResponse, decision.Layer)
	require.True(t, decision.StickyPreviousHit)
	require.Equal(t, account.ID, cache.sessionBindings["openai:session_hash_001"])
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_PreviousResponseExceedConcurrencyPreservesSessionBinding(t *testing.T) {
	ctx := context.Background()
	groupID := int64(901)
	sessionHash := "session_prev_exceed"
	account := Account{
		ID:          10001,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Extra: map[string]any{
			"openai_apikey_responses_websockets_v2_enabled": true,
		},
	}
	cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + sessionHash: account.ID}}
	cfg := newSchedulerTestOpenAIWSV2Config()
	cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = OpenAIStickySessionNoSlotActionExceedConcurrency
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{account}},
		cache:              cache,
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{acquireResults: map[int64]bool{account.ID: false}}),
	}
	require.NoError(t, svc.getOpenAIWSStateStore().BindResponseAccount(ctx, groupID, "resp_prev_exceed", account.ID, time.Hour))

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"resp_prev_exceed",
		sessionHash,
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)

	require.NoError(t, err, "decision=%+v", decision)
	require.NotNil(t, selection)
	require.Equal(t, account.ID, selection.Account.ID)
	require.True(t, selection.Acquired)
	require.Nil(t, selection.ReleaseFunc)
	require.Nil(t, selection.WaitPlan)
	require.True(t, selection.preservesStickyBinding())
	require.Equal(t, account.ID, cache.sessionBindings["openai:"+sessionHash])
	require.Zero(t, cache.setSessionCalls["openai:"+sessionHash])
	require.Zero(t, cache.refreshSessionCalls["openai:"+sessionHash])
	require.Equal(t, openAIAccountScheduleLayerPreviousResponse, decision.Layer)
	require.True(t, decision.StickyPreviousHit)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_PreviousResponseAcquireErrorPropagates(t *testing.T) {
	ctx := context.Background()
	groupID := int64(91)
	account := Account{
		ID:          10011,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
	}
	cache := &schedulerTestGatewayCache{}
	acquireErr := errors.New("redis account slot unavailable")
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{account}},
		cache:              cache,
		cfg:                newSchedulerTestOpenAIWSV2Config(),
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{acquireErr: acquireErr}),
	}
	require.NoError(t, svc.getOpenAIWSStateStore().BindResponseAccount(ctx, groupID, "resp_prev_acquire_error", account.ID, time.Hour))

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"resp_prev_acquire_error",
		"session_prev_acquire_error",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)

	require.ErrorIs(t, err, acquireErr)
	require.Nil(t, selection)
	require.Equal(t, openAIAccountScheduleLayerPreviousResponse, decision.Layer)
	require.Equal(t, "concurrency_backend_error", decision.FailureReason)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_SessionSticky(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10)
	account := Account{
		ID:          2001,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: openAITestOAuthRefreshCredentials(),
	}
	cache := &schedulerTestGatewayCache{
		sessionBindings: map[string]int64{
			"openai:session_hash_abc": account.ID,
		},
	}

	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{account}},
		cache:              cache,
		cfg:                &config.Config{},
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"session_hash_abc",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, account.ID, selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
	require.True(t, decision.StickySessionHit)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickyNoSlotActionWaitKeepsOriginalWaitPlan(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10100)
	accounts := []Account{
		{
			ID:          21001,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
		},
		{
			ID:          21002,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    9,
			GroupIDs:    []int64{groupID},
		},
	}
	cache := &schedulerTestGatewayCache{
		sessionBindings: map[string]int64{
			"openai:session_hash_sticky_busy": 21001,
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.StickySessionMaxWaiting = 2
	cfg.Gateway.Scheduling.StickySessionWaitTimeout = 45 * time.Second
	cfg.Gateway.OpenAIScheduler.StickyEscapeEnabled = false
	cfg.Gateway.OpenAIScheduler.StickyEscapeTTFTMs = 15000
	cfg.Gateway.OpenAIScheduler.StickyEscapeErrorRate = 0.5
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.OAuthEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = OpenAIStickySessionNoSlotActionWait

	acquiredIDs := make([]int64, 0, 1)
	concurrencyCache := schedulerTestConcurrencyCache{
		acquiredIDs: &acquiredIDs,
		acquireResults: map[int64]bool{
			21001: false, // sticky 账号已满
			21002: true,  // 若回退负载均衡会命中该账号（本测试要求不能切换）
		},
		waitCounts: map[int64]int{
			21001: 999,
		},
		loadMap: map[int64]*AccountLoadInfo{
			21001: {AccountID: 21001, LoadRate: 90, WaitingCount: 9},
			21002: {AccountID: 21002, LoadRate: 1, WaitingCount: 0},
		},
	}

	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              cache,
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"session_hash_sticky_busy",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(21001), selection.Account.ID, "busy sticky account should remain selected")
	require.False(t, selection.Acquired)
	require.NotNil(t, selection.WaitPlan)
	require.Equal(t, int64(21001), selection.WaitPlan.AccountID)
	require.Equal(t, 1, selection.WaitPlan.MaxConcurrency)
	require.Equal(t, 45*time.Second, selection.WaitPlan.Timeout)
	require.Equal(t, 2, selection.WaitPlan.MaxWaiting)
	require.Nil(t, selection.ReleaseFunc)
	require.False(t, selection.preservesStickyBinding())
	require.Equal(t, []int64{21001}, acquiredIDs)
	require.Equal(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
	require.True(t, decision.StickySessionHit)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickyNoSlotActionExceedConcurrencyKeepsOriginalAccount(t *testing.T) {
	ctx := context.Background()
	groupID := int64(101001)
	sessionHash := "session_hash_sticky_exceed"
	sticky := Account{
		ID:          210011,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
	}
	alternate := Account{
		ID:          210012,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    1,
		GroupIDs:    []int64{groupID},
	}
	cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + sessionHash: sticky.ID}}
	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = OpenAIStickySessionNoSlotActionExceedConcurrency
	acquiredIDs := make([]int64, 0, 1)
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{sticky, alternate}},
		cache:              cache,
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{acquiredIDs: &acquiredIDs, acquireResults: map[int64]bool{sticky.ID: false, alternate.ID: true}}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", sessionHash, "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)

	require.NoError(t, err, "decision=%+v", decision)
	require.NotNil(t, selection)
	require.Equal(t, sticky.ID, selection.Account.ID)
	require.True(t, selection.Acquired)
	require.Nil(t, selection.ReleaseFunc)
	require.Nil(t, selection.WaitPlan)
	require.True(t, selection.preservesStickyBinding())
	require.Equal(t, []int64{sticky.ID}, acquiredIDs)
	require.Equal(t, sticky.ID, cache.sessionBindings["openai:"+sessionHash])
	require.Zero(t, cache.refreshSessionCalls["openai:"+sessionHash])
	require.Zero(t, cache.setSessionCalls["openai:"+sessionHash])
	require.Equal(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
	require.True(t, decision.StickySessionHit)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_SessionStickyEscapeByTTFT(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10101)
	accounts := []Account{
		{
			ID:          21101,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
		},
		{
			ID:          21102,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    1,
			GroupIDs:    []int64{groupID},
		},
	}
	cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:session_hash_sticky_ttft": 21101}}
	cfg := &config.Config{}
	cfg.Gateway.OpenAIScheduler.StickyEscapeEnabled = true
	cfg.Gateway.OpenAIScheduler.StickyEscapeTTFTMs = 15000
	cfg.Gateway.OpenAIScheduler.StickyEscapeErrorRate = 0.5
	concurrencyCache := schedulerTestConcurrencyCache{acquireResults: map[int64]bool{21102: true}}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              cache,
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
		openaiAccountStats: newOpenAIAccountRuntimeStats(),
	}
	fastTTFT := 14999
	svc.openaiAccountStats.report(21101, true, &fastTTFT)
	stableTTFT := 14999
	svc.openaiAccountStats.report(21101, true, &stableTTFT)

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "session_hash_sticky_ttft", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(21101), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
	require.True(t, decision.StickySessionHit)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}

	slowTTFT := 20000
	for i := 0; i < 3; i++ {
		svc.openaiAccountStats.report(21101, true, &slowTTFT)
	}

	selection, decision, err = svc.SelectAccountWithScheduler(ctx, &groupID, "", "session_hash_sticky_ttft", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(21102), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.False(t, decision.StickySessionHit)
	require.Equal(t, int64(21101), cache.sessionBindings["openai:session_hash_sticky_ttft"])
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_SessionStickyEscapeByErrorRate(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10102)
	accounts := []Account{
		{ID: 21201, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, GroupIDs: []int64{groupID}},
		{ID: 21202, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 1, GroupIDs: []int64{groupID}},
	}
	cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:session_hash_sticky_error_rate": 21201}}
	cfg := &config.Config{}
	cfg.Gateway.OpenAIScheduler.StickyEscapeEnabled = true
	cfg.Gateway.OpenAIScheduler.StickyEscapeTTFTMs = 15000
	cfg.Gateway.OpenAIScheduler.StickyEscapeErrorRate = 0.5
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              cache,
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{acquireResults: map[int64]bool{21202: true}}),
		openaiAccountStats: newOpenAIAccountRuntimeStats(),
	}
	for i := 0; i < 3; i++ {
		svc.openaiAccountStats.report(21201, false, nil)
	}
	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "session_hash_sticky_error_rate", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(21201), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
	require.True(t, decision.StickySessionHit)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
	for i := 0; i < 2; i++ {
		svc.openaiAccountStats.report(21201, false, nil)
	}

	selection, decision, err = svc.SelectAccountWithScheduler(ctx, &groupID, "", "session_hash_sticky_error_rate", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(21202), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.False(t, decision.StickySessionHit)
	require.Equal(t, int64(21201), cache.sessionBindings["openai:session_hash_sticky_error_rate"])
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_SessionStickyBusyEscapes(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10103)
	accounts := []Account{
		{ID: 21301, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, GroupIDs: []int64{groupID}},
		{ID: 21302, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 1, GroupIDs: []int64{groupID}},
	}
	cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:session_hash_sticky_busy_escape": 21301}}
	cfg := &config.Config{}
	cfg.Gateway.OpenAIScheduler.StickyEscapeEnabled = true
	cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = OpenAIStickySessionNoSlotActionSwitchAccount
	cfg.Gateway.OpenAIScheduler.StickyEscapeTTFTMs = 15000
	cfg.Gateway.OpenAIScheduler.StickyEscapeErrorRate = 0.5
	cfg.Gateway.Scheduling.StickySessionMaxWaiting = 2
	cfg.Gateway.Scheduling.StickySessionWaitTimeout = 45 * time.Second
	concurrencyCache := schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{21301: false, 21302: true},
		waitCounts:     map[int64]int{21301: 999},
		loadMap: map[int64]*AccountLoadInfo{
			21301: {AccountID: 21301, LoadRate: 95, WaitingCount: 9},
			21302: {AccountID: 21302, LoadRate: 1, WaitingCount: 0},
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              cache,
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "session_hash_sticky_busy_escape", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(21302), selection.Account.ID)
	require.Nil(t, selection.WaitPlan)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.True(t, decision.StickySessionHit)
	require.Equal(t, int64(21301), cache.sessionBindings["openai:session_hash_sticky_busy_escape"])
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_SessionStickyEscapeDisabledKeepsLegacyBehavior(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10104)
	accounts := []Account{
		{ID: 21401, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, GroupIDs: []int64{groupID}},
		{ID: 21402, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 1, GroupIDs: []int64{groupID}},
	}
	cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:session_hash_sticky_disabled": 21401}}
	cfg := &config.Config{}
	cfg.Gateway.OpenAIScheduler.StickyEscapeEnabled = false
	cfg.Gateway.OpenAIScheduler.StickyEscapeTTFTMs = 15000
	cfg.Gateway.OpenAIScheduler.StickyEscapeErrorRate = 0.5
	cfg.Gateway.Scheduling.StickySessionMaxWaiting = 2
	cfg.Gateway.Scheduling.StickySessionWaitTimeout = 45 * time.Second
	concurrencyCache := schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{21401: false, 21402: true},
		waitCounts:     map[int64]int{21401: 999},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              cache,
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
		openaiAccountStats: newOpenAIAccountRuntimeStats(),
	}
	slowTTFT := 20000
	svc.openaiAccountStats.report(21401, true, &slowTTFT)
	for i := 0; i < 5; i++ {
		svc.openaiAccountStats.report(21401, false, nil)
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "session_hash_sticky_disabled", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(21401), selection.Account.ID)
	require.NotNil(t, selection.WaitPlan)
	require.Equal(t, int64(21401), selection.WaitPlan.AccountID)
	require.Equal(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
	require.True(t, decision.StickySessionHit)
}

func TestPartitionOpenAIChatGPTSubscriptionAccountsUsesEffectivePlanType(t *testing.T) {
	accounts := []*Account{
		{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"chatgpt_plan_type": " Plus "}},
		{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": " ", "chatgpt_plan_type": "TEAM"}},
		{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": map[string]any{"name": "free"}, "chatgpt_plan_type": " K12 "}},
		{ID: 4, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": []any{"free"}, "chatgpt_plan_type": "ChatGPTPro"}},
		{ID: 5, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "free", "chatgpt_plan_type": "plus"}},
		{ID: 6, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "abnormal", "chatgpt_plan_type": "team"}},
		{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": 42, "chatgpt_plan_type": "free"}},
		{ID: 8, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"chatgpt_plan_type": "plus"}},
		{ID: 9, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"chatgpt_plan_type": "plus"}},
	}

	subscription, regular := partitionOpenAIChatGPTSubscriptionAccounts(accounts)
	ids := func(items []*Account) []int64 {
		result := make([]int64, 0, len(items))
		for _, account := range items {
			result = append(result, account.ID)
		}
		return result
	}

	require.Equal(t, []int64{1, 2, 3, 4, 8}, ids(subscription))
	require.Equal(t, []int64{5, 6, 7, 9}, ids(regular))
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_SubscriptionPriorityChoosesSubscriptionPoolFirst(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10120)
	cheapAPIKey := upstreamCostTestAccount(21602, UpstreamBillingProbeStatusOK, 0.01, time.Now().Add(-time.Minute), 30*time.Minute)
	cheapAPIKey.Status = StatusActive
	cheapAPIKey.Schedulable = true
	cheapAPIKey.Concurrency = 1
	cheapAPIKey.Priority = 0
	cheapAPIKey.GroupIDs = []int64{groupID}
	accounts := []Account{
		{
			ID:          21601,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    10,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"plan_type": "plus"},
		},
		*cheapAPIKey,
	}
	concurrencyCache := schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{21601: true, 21602: true},
		loadMap: map[int64]*AccountLoadInfo{
			21601: {AccountID: 21601, LoadRate: 90, WaitingCount: 1},
			21602: {AccountID: 21602, LoadRate: 0, WaitingCount: 0},
		},
	}
	cfg := newSchedulerTestSubscriptionPriorityConfig()
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.UpstreamCost = 100
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true", "", "true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "session_subscription_first", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(21601), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.Equal(t, 1, decision.TopK)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_SubscriptionPriorityFallsBackWhenSubscriptionFull(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10121)
	accounts := []Account{
		{
			ID:          21611,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"plan_type": "team"},
		},
		{
			ID:          21612,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    9,
			GroupIDs:    []int64{groupID},
		},
	}
	concurrencyCache := schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{21611: false, 21612: true},
		loadMap: map[int64]*AccountLoadInfo{
			21611: {AccountID: 21611, LoadRate: 0, WaitingCount: 0},
			21612: {AccountID: 21612, LoadRate: 90, WaitingCount: 1},
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                newSchedulerTestSubscriptionPriorityConfig(),
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true", "", "true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "session_subscription_fallback", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(21612), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.True(t, selection.Acquired)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_SubscriptionPriorityRetriesRegularPoolWithFreshLoad(t *testing.T) {
	ctx := context.Background()
	groupID := int64(101211)
	subscriptionID, regularID := int64(216111), int64(216112)
	accounts := []Account{
		{
			ID:          subscriptionID,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"plan_type": "plus"},
		},
		{
			ID:          regularID,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    10,
			GroupIDs:    []int64{groupID},
		},
	}
	loadBatchCalls := 0
	acquiredIDs := make([]int64, 0, 4)
	concurrencyCache := schedulerTestConcurrencyCache{
		loadBatchCalls: &loadBatchCalls,
		loadMap: map[int64]*AccountLoadInfo{
			subscriptionID: {AccountID: subscriptionID, LoadRate: 0},
			regularID:      {AccountID: regularID, LoadRate: 0},
		},
		acquireResultSeq: map[int64][]bool{
			subscriptionID: {false, false},
			regularID:      {false, true},
		},
		acquiredIDs: &acquiredIDs,
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                newSchedulerTestSubscriptionPriorityConfig(),
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true", "", "true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "session_subscription_regular_fresh", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, regularID, selection.Account.ID)
	require.True(t, selection.Acquired)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.Equal(t, []int64{subscriptionID, subscriptionID, regularID, regularID}, acquiredIDs)
	require.Equal(t, 3, loadBatchCalls, "initial load plus fresh subscription and regular reads")
	releaseOpenAIAccountSelection(selection)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_SubscriptionPriorityDisabledUsesScore(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10122)
	accounts := []Account{
		{
			ID:          21621,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    10,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"plan_type": "pro"},
		},
		{
			ID:          21622,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
		},
	}
	concurrencyCache := schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{21621: true, 21622: true},
		loadMap: map[int64]*AccountLoadInfo{
			21621: {AccountID: 21621, LoadRate: 90, WaitingCount: 1},
			21622: {AccountID: 21622, LoadRate: 0, WaitingCount: 0},
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                newSchedulerTestSubscriptionPriorityConfig(),
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true", "", "false"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "session_subscription_disabled", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(21622), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_UsesAccountPriorityWithinGroupPool(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10123)
	accounts := []Account{
		{
			ID:          21631,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    1,
			AccountGroups: []AccountGroup{
				{AccountID: 21631, GroupID: groupID, Priority: 100},
			},
			GroupIDs: []int64{groupID},
		},
		{
			ID:          21632,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    100000,
			AccountGroups: []AccountGroup{
				{AccountID: 21632, GroupID: groupID, Priority: 1},
			},
			GroupIDs: []int64{groupID},
		},
	}
	cfg := newSchedulerTestSubscriptionPriorityConfig()
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 0
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 0
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: accounts}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "session_group_priority", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(21631), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIAccountScheduler_SkipsAccountBlockedForRequestedModel(t *testing.T) {
	now := time.Now()
	account := &Account{ID: 21633, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	svc := &OpenAIGatewayService{openaiModelTransient: newOpenAIAccountModelTransientState(128)}
	svc.openaiModelTransient.recordFailure(account.ID, "gpt-5.5", now)
	svc.openaiModelTransient.recordFailure(account.ID, "gpt-5.5", now.Add(time.Millisecond))
	scheduler := &defaultOpenAIAccountScheduler{service: svc}

	require.False(t, scheduler.isAccountRequestCompatible(context.Background(), account, OpenAIAccountScheduleRequest{RequestedModel: "gpt-5.5"}))
	require.True(t, scheduler.isAccountRequestCompatible(context.Background(), account, OpenAIAccountScheduleRequest{RequestedModel: "gpt-5.6-sol"}))
}

func TestReportOpenAIAccountScheduleResult_SuccessClearsModelTransientState(t *testing.T) {
	svc := &OpenAIGatewayService{openaiModelTransient: newOpenAIAccountModelTransientState(128)}
	now := time.Now()
	svc.openaiModelTransient.recordFailure(21636, "gpt-5.5", now)
	svc.openaiModelTransient.recordFailure(21636, "gpt-5.5", now.Add(time.Millisecond))
	require.True(t, svc.openaiModelTransient.isBlocked(21636, "gpt-5.5", now.Add(2*time.Millisecond)))

	svc.ReportOpenAIAccountScheduleResult(&Account{ID: 21636}, "gpt-5.5", true, nil)

	require.False(t, svc.openaiModelTransient.isBlocked(21636, "gpt-5.5", now.Add(2*time.Millisecond)))
}

func TestDefaultOpenAIAccountScheduler_ShouldEscapeStickyAccount_ThresholdBoundary(t *testing.T) {
	stats := newOpenAIAccountRuntimeStats()
	accountID := int64(21501)
	ttft := 15000
	stats.report(accountID, true, &ttft)
	stats.report(accountID, false, nil)
	stats.report(accountID, true, nil)
	scheduler := &defaultOpenAIAccountScheduler{stats: stats}

	reason, errorRate, observedTTFT, shouldEscape := scheduler.shouldEscapeStickyAccount(accountID, openAIStickyEscapeConfig{
		enabled:   true,
		ttftMs:    15000,
		errorRate: 0.5,
	})
	require.False(t, shouldEscape)
	require.Empty(t, reason)
	require.InDelta(t, 0.16, errorRate, 1e-9)
	require.InDelta(t, 15000, observedTTFT, 1e-9)

	for i := 0; i < 4; i++ {
		stats.report(accountID, false, nil)
	}
	reason, errorRate, _, shouldEscape = scheduler.shouldEscapeStickyAccount(accountID, openAIStickyEscapeConfig{
		enabled:   true,
		ttftMs:    15000,
		errorRate: 1,
	})
	require.False(t, shouldEscape)
	require.Empty(t, reason)
	reason, errorRate, observedTTFT, shouldEscape = scheduler.shouldEscapeStickyAccount(accountID, openAIStickyEscapeConfig{
		enabled:   true,
		ttftMs:    15000,
		errorRate: errorRate,
	})
	require.False(t, shouldEscape)
	require.Empty(t, reason)
	require.InDelta(t, 0.655936, errorRate, 1e-9)
	require.InDelta(t, 15000, observedTTFT, 1e-9)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_SessionSticky_ForceHTTP(t *testing.T) {
	ctx := context.Background()
	groupID := int64(1010)
	account := Account{
		ID:          2101,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: openAITestOAuthRefreshCredentials(),
		Extra: map[string]any{
			"openai_ws_force_http": true,
		},
	}
	cache := &schedulerTestGatewayCache{
		sessionBindings: map[string]int64{
			"openai:session_hash_force_http": account.ID,
		},
	}

	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{account}},
		cache:              cache,
		cfg:                &config.Config{},
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"session_hash_force_http",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, account.ID, selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
	require.True(t, decision.StickySessionHit)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_RequiredWSV2_SkipsStickyHTTPAccount(t *testing.T) {
	ctx := context.Background()
	groupID := int64(1011)
	accounts := []Account{
		{
			ID:          2201,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
		},
		{
			ID:          2202,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    5,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
			},
		},
	}
	cache := &schedulerTestGatewayCache{
		sessionBindings: map[string]int64{
			"openai:session_hash_ws_only": 2201,
		},
	}
	cfg := newSchedulerTestOpenAIWSV2Config()

	// 构造“HTTP-only 账号负载更低”的场景，验证 required transport 会强制过滤。
	concurrencyCache := schedulerTestConcurrencyCache{
		loadMap: map[int64]*AccountLoadInfo{
			2201: {AccountID: 2201, LoadRate: 0, WaitingCount: 0},
			2202: {AccountID: 2202, LoadRate: 90, WaitingCount: 5},
		},
	}

	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              cache,
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"session_hash_ws_only",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportResponsesWebsocketV2,
		false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(2202), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.False(t, decision.StickySessionHit)
	require.Equal(t, 1, decision.CandidateCount)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_ClearsStickyAccountOutsideGroup(t *testing.T) {
	ctx := context.Background()
	groupID := int64(1013)
	accounts := []Account{
		{
			ID:          2401,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
		},
		{
			ID:          2402,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    5,
			AccountGroups: []AccountGroup{
				{AccountID: 2402, GroupID: groupID},
			},
		},
	}
	cache := &schedulerTestGatewayCache{
		sessionBindings: map[string]int64{
			"openai:session_hash_removed_group": 2401,
		},
	}

	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: accounts}},
		cache:              cache,
		cfg:                &config.Config{},
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"session_hash_removed_group",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(2402), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.False(t, decision.StickySessionHit)
	require.Equal(t, 1, cache.deletedSessions["openai:session_hash_removed_group"])
	require.Equal(t, int64(2402), cache.sessionBindings["openai:session_hash_removed_group"])
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_RequiredWSV2_NoAvailableAccount(t *testing.T) {
	ctx := context.Background()
	groupID := int64(1012)
	accounts := []Account{
		{
			ID:          2301,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Credentials: openAITestOAuthRefreshCredentials(),
		},
	}

	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                newSchedulerTestOpenAIWSV2Config(),
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportResponsesWebsocketV2,
		false,
	)
	require.Error(t, err)
	require.Nil(t, selection)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.Equal(t, 0, decision.CandidateCount)
	require.Equal(t, "transport_incompatible", decision.FailureReason)
	require.Contains(t, decision.FailureDetail, "transport_incompatible=1")
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForEndpoint_MessagesSkipsChatCompletionsOnlyAccounts(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10122)
	accounts := []Account{
		{
			ID:          2312,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
			},
		},
		{
			ID:          2313,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    5,
			GroupIDs:    []int64{groupID},
		},
	}

	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: accounts},
		cache:              &stubGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityMessages,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(2313), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForEndpoint_ResponsesNativeSkipsChatCompletionsOnlyAccounts(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10123)
	accounts := []Account{
		{
			ID:          2412,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
			},
		},
		{
			ID:          2413,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    5,
			GroupIDs:    []int64{groupID},
		},
	}

	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: accounts},
		cache:              &stubGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapability("responses_native"),
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(2413), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
}

func TestOpenAIAccountSelectionErrorPreservesOriginalCauseChain(t *testing.T) {
	channelErr := NewChannelModelRestrictionError(88, "Restricted", "gpt-5.4", "gpt-5.4")
	err := withOpenAIAccountSelectionFailure(
		channelErr,
		OpenAISelectionFailureReasonChannelModelRestricted,
		"final channel detail",
	)

	require.Equal(t, channelErr.Error(), err.Error())
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	var restrictionErr *ChannelModelRestrictionError
	require.ErrorAs(t, err, &restrictionErr)
	require.Same(t, channelErr, restrictionErr)
	var selectionErr *OpenAIAccountSelectionError
	require.ErrorAs(t, err, &selectionErr)
	require.Same(t, channelErr, selectionErr.Unwrap())
	require.Equal(t, OpenAISelectionFailureReasonChannelModelRestricted, selectionErr.Reason)
	require.Equal(t, "final channel detail", selectionErr.Detail)
}

func TestWithOpenAIAccountSelectionDecisionPreservesExistingTypedCause(t *testing.T) {
	original := &OpenAIAccountSelectionError{
		Reason: OpenAISelectionFailureReasonEndpointIncompatible,
		Detail: "snapshot endpoint detail",
		Cause:  ErrNoAvailableAccounts,
	}
	decision := OpenAIAccountScheduleDecision{
		FailureReason: "concurrency_backend_error",
		FailureDetail: "db fallback concurrency failed",
	}

	err := WithOpenAIAccountSelectionDecision(original, decision)

	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	var finalErr *OpenAIAccountSelectionError
	require.ErrorAs(t, err, &finalErr)
	require.Equal(t, decision.FailureReason, finalErr.Reason)
	require.Equal(t, decision.FailureDetail, finalErr.Detail)
	require.Same(t, original, finalErr.Unwrap())
	require.False(t, IsOpenAIAccountSelectionFailureReason(err, OpenAISelectionFailureReasonEndpointIncompatible))
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForEndpoint_EndpointFailureCarriesTypedReason(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10124)
	chatOnly := Account{
		ID:          2414,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{chatOnly}},
		cache:              &stubGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponsesNative,
	)

	require.Nil(t, selection)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	var selectionErr *OpenAIAccountSelectionError
	require.ErrorAs(t, err, &selectionErr)
	require.Equal(t, OpenAISelectionFailureReasonEndpointIncompatible, decision.FailureReason)
	require.Equal(t, decision.FailureReason, selectionErr.Reason)
	require.Equal(t, decision.FailureDetail, selectionErr.Detail)
	require.True(t, IsOpenAIAccountSelectionFailureReason(err, OpenAISelectionFailureReasonEndpointIncompatible))
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_RequestAbortStopsBeforeMergeReportsRequestCanceled(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := canceledContextForSchedulerTest()
	groupID := int64(10122)
	openAIAccount := &Account{ID: 2321, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, Credentials: openAITestOAuthRefreshCredentials()}
	kiroAccount := Account{ID: 2322, Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 1}
	queriedPlatforms := []string{}
	svc := &OpenAIGatewayService{
		accountRepo: schedulerRequestAbortQueryAccountRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{*openAIAccount, kiroAccount}},
			queryErr:                       errors.New("pq: canceling statement due to user request"),
			platformsByPtr:                 &queriedPlatforms,
		},
		cache: &stubGatewayCache{},
		cfg:   &config.Config{},
		schedulerSnapshot: &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{
			snapshotAccounts: []*Account{openAIAccount},
		}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)

	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, selection)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.Equal(t, 0, decision.CandidateCount)
	require.Equal(t, 0, decision.TopK)
	require.Zero(t, decision.LoadSkew)
	require.Zero(t, decision.SelectedAccountID)
	require.Equal(t, "request_canceled", decision.FailureReason)
	var selectionErr *OpenAIAccountSelectionError
	require.ErrorAs(t, err, &selectionErr)
	require.Equal(t, decision.FailureReason, selectionErr.Reason)
	require.Equal(t, decision.FailureDetail, selectionErr.Detail)
	require.Empty(t, queriedPlatforms)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_RequestAbortFallbackOverridesPreviousFailureReason(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	tests := []struct {
		name           string
		ctxFn          func() context.Context
		expectedErr    error
		expectedReason string
	}{
		{
			name:           "canceled",
			ctxFn:          canceledContextForSchedulerTest,
			expectedErr:    context.Canceled,
			expectedReason: "request_canceled",
		},
		{
			name:           "deadline exceeded",
			ctxFn:          expiredContextForSchedulerTest,
			expectedErr:    context.DeadlineExceeded,
			expectedReason: "request_timeout",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groupID := int64(10123)
			staleAccount := &Account{ID: 2331, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, Credentials: openAITestOAuthRefreshCredentials()}
			svc := &OpenAIGatewayService{
				accountRepo: schedulerRequestAbortQueryAccountRepo{
					schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{*staleAccount}},
					queryErr:                       errors.New("pq: canceling statement due to user request"),
				},
				cache: &stubGatewayCache{},
				cfg:   &config.Config{},
				schedulerSnapshot: &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{
					snapshotAccounts: []*Account{staleAccount},
				}},
				concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
			}

			selection, decision, err := svc.SelectAccountWithSchedulerForImages(
				tt.ctxFn(),
				&groupID,
				"",
				"gpt-5.1",
				nil,
				OpenAIImagesCapabilityNative,
			)

			require.ErrorIs(t, err, tt.expectedErr)
			require.Nil(t, selection)
			require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
			require.Equal(t, tt.expectedReason, decision.FailureReason)
			require.NotEqual(t, OpenAISelectionFailureReasonEndpointIncompatible, decision.FailureReason)
			require.Contains(t, decision.FailureDetail, "db_fallback_query_failed=query accounts from db fallback failed")
			require.Contains(t, decision.FailureDetail, "pq: canceling statement due to user request")
			require.Contains(t, decision.FailureDetail, "db_fallback_attempted=true")
		})
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_DBFallbackEmptyPreservesSnapshotFailure(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	groupID := int64(10124)
	svc := &OpenAIGatewayService{
		accountRepo: schedulerTestOpenAIAccountRepo{},
		cache:       &stubGatewayCache{},
		cfg:         &config.Config{},
		schedulerSnapshot: &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{
			snapshotHit: true,
		}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForImages(
		context.Background(), &groupID, "", "gpt-image-2", nil, OpenAIImagesCapabilityNative,
	)

	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, selection)
	require.Contains(t, decision.FailureDetail, "snapshot_failure_reason=no_available_accounts")
	require.Contains(t, decision.FailureDetail, "snapshot_failure_detail=pool=0")
	require.Contains(t, decision.FailureDetail, "db_fallback_attempted=true")
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_DBFallbackQueryFailurePreservesSnapshotFailure(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	groupID := int64(10125)
	staleAccount := &Account{
		ID:          2341,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
	}
	queryErr := errors.New("database unavailable")
	svc := &OpenAIGatewayService{
		accountRepo: schedulerDBFallbackQueryErrorRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{*staleAccount}},
			err:                            queryErr,
		},
		cache: &stubGatewayCache{},
		cfg:   &config.Config{},
		schedulerSnapshot: &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{
			snapshotAccounts: []*Account{staleAccount},
		}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForImages(
		context.Background(),
		&groupID,
		"",
		"gpt-image-2",
		map[int64]struct{}{staleAccount.ID: {}},
		OpenAIImagesCapabilityNative,
	)

	require.Error(t, err)
	require.ErrorContains(t, err, queryErr.Error())
	require.Nil(t, selection)
	require.Equal(t, "concurrency_backend_error", decision.FailureReason)
	require.Contains(t, decision.FailureDetail, "snapshot_failure_reason=all_excluded")
	require.Contains(t, decision.FailureDetail, "snapshot_failure_detail=pool=1, filtered: excluded=1")
	require.Contains(t, decision.FailureDetail, "db_fallback_query_failed=query accounts from db fallback failed")
	require.Contains(t, decision.FailureDetail, "database unavailable")
	require.Contains(t, decision.FailureDetail, "db_fallback_attempted=true")
	var selectionErr *OpenAIAccountSelectionError
	require.ErrorAs(t, err, &selectionErr)
	require.Equal(t, decision.FailureReason, selectionErr.Reason)
	require.Equal(t, decision.FailureDetail, selectionErr.Detail)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_RuntimeBlockDiagnosticsAndFilteredDBFallback(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	tests := []struct {
		name          string
		block         func(*OpenAIGatewayService, *Account)
		wantReason    string
		wantAvailable bool
	}{
		{
			name: "stale account runtime block without persisted cooldown",
			block: func(svc *OpenAIGatewayService, account *Account) {
				svc.BlockAccountScheduling(account, time.Now().Add(time.Minute), "429")
			},
			wantAvailable: true,
		},
		{
			name: "model runtime block",
			block: func(svc *OpenAIGatewayService, account *Account) {
				now := time.Now()
				svc.recordOpenAIAccountModelTransientFailure(account, "gpt-image-2", now)
				svc.recordOpenAIAccountModelTransientFailure(account, "gpt-image-2", now.Add(time.Second))
			},
			wantReason: "model_runtime_blocked",
		},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groupID := int64(10130 + i)
			account := &Account{
				ID:          int64(2350 + i),
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Schedulable: true,
				Concurrency: 1,
				GroupIDs:    []int64{groupID},
			}
			repo := schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{*account}}}
			svc := &OpenAIGatewayService{
				accountRepo: repo,
				cache:       &stubGatewayCache{},
				cfg:         &config.Config{},
				schedulerSnapshot: &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{
					snapshotAccounts: []*Account{account},
				}},
				concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
			}
			tt.block(svc, account)

			selection, decision, err := svc.SelectAccountWithSchedulerForImages(
				context.Background(), &groupID, "", "gpt-image-2", nil, OpenAIImagesCapabilityNative,
			)

			if tt.wantAvailable {
				require.NoError(t, err)
				require.NotNil(t, selection)
				require.Equal(t, account.ID, selection.Account.ID)
				require.False(t, svc.isOpenAIAccountRuntimeBlocked(account))
				if selection.ReleaseFunc != nil {
					selection.ReleaseFunc()
				}
				return
			}
			require.ErrorIs(t, err, ErrNoAvailableAccounts)
			require.Nil(t, selection)
			require.Contains(t, decision.FailureDetail, tt.wantReason+"=1")
			require.NotContains(t, decision.FailureDetail, " runtime_blocked=1")
			require.Contains(t, decision.FailureDetail, "snapshot_failure_reason=all_candidates_filtered")
			require.Contains(t, decision.FailureDetail, "db_fallback_attempted=true")
		})
	}
}

func TestOpenAIGatewayService_SelectAccountWithLoadAwareness_StickyAcquireErrorPropagates(t *testing.T) {
	ctx := context.Background()
	groupID := int64(101201)
	sessionHash := "legacy-sticky-acquire-error"
	account := Account{
		ID:          23101,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: openAITestOAuthRefreshCredentials(),
	}
	acquireErr := errors.New("redis sticky slot unavailable")
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = true
	svc := &OpenAIGatewayService{
		accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{account}},
		cache: &schedulerTestGatewayCache{sessionBindings: map[string]int64{
			"openai:" + sessionHash: account.ID,
		}},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{acquireErr: acquireErr}),
	}

	selection, err := svc.SelectAccountWithLoadAwareness(ctx, &groupID, sessionHash, "gpt-5.1", nil)

	require.ErrorIs(t, err, acquireErr)
	require.Nil(t, selection)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_ConcurrencyAcquireErrorReportsFailureReason(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10121)
	accounts := []Account{{
		ID:          2311,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		Credentials: openAITestOAuthRefreshCredentials(),
	}}
	concurrencyCache := stubConcurrencyCache{
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return false, errors.New("redis unavailable")
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: accounts},
		cache:              &stubGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(concurrencyCache),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)
	require.Error(t, err)
	require.Nil(t, selection)
	require.Equal(t, "concurrency_backend_error", decision.FailureReason)
	require.Contains(t, decision.FailureDetail, "redis unavailable")
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_LoadBalanceTopKFallback(t *testing.T) {
	ctx := context.Background()
	groupID := int64(11)
	accounts := []Account{
		{
			ID:          3001,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
		},
		{
			ID:          3002,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
		},
		{
			ID:          3003,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
		},
	}

	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.LBTopK = 2
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 0.4
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 1.0
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 1.0
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 0.2
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 0.1

	concurrencyCache := schedulerTestConcurrencyCache{
		loadMap: map[int64]*AccountLoadInfo{
			3001: {AccountID: 3001, LoadRate: 95, WaitingCount: 8},
			3002: {AccountID: 3002, LoadRate: 20, WaitingCount: 1},
			3003: {AccountID: 3003, LoadRate: 10, WaitingCount: 0},
		},
		acquireResults: map[int64]bool{
			3003: false, // top1 失败，必须回退到 top-K 的下一候选
			3002: true,
		},
	}

	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(3002), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.Equal(t, 3, decision.CandidateCount)
	require.Equal(t, 2, decision.TopK)
	require.Greater(t, decision.LoadSkew, 0.0)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

// Regression: TopK initial filter must drop quota-auto-paused accounts. Otherwise
// the candidate pool is filled with paused accounts, healthy accounts fall outside
// TopK, and the scheduler returns "no available accounts" even though healthy ones
// exist.
func TestOpenAIGatewayService_SelectAccountWithScheduler_LoadBalanceTopKExcludesQuotaPaused(t *testing.T) {
	ctx := context.Background()
	groupID := int64(110)
	accounts := []Account{
		{
			ID:          37001,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			Extra: map[string]any{
				"codex_5h_used_percent":   96.0,
				"auto_pause_5h_threshold": 0.95,
			},
		},
		{
			ID:          37002,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    5,
		},
	}

	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.LBTopK = 1 // TopK=1 makes the bug fatal: paused account would crowd out the healthy one entirely
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 0.4
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 1.0
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 1.0

	concurrencyCache := schedulerTestConcurrencyCache{
		loadMap: map[int64]*AccountLoadInfo{
			37001: {AccountID: 37001, LoadRate: 5, WaitingCount: 0},
			37002: {AccountID: 37002, LoadRate: 5, WaitingCount: 0},
		},
		acquireResults: map[int64]bool{
			37002: true,
		},
	}

	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(37002), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	// Only the healthy account should ever enter the candidate pool; the paused one
	// must be filtered out at the initial-filter stage.
	require.Equal(t, 1, decision.CandidateCount)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_ModelRateLimitedCandidateFallsBack(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10131)
	resetAt := time.Now().Add(30 * time.Minute).Format(time.RFC3339)
	accounts := []Account{
		{
			ID:          37001,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			Extra: map[string]any{
				modelRateLimitsKey: map[string]any{
					"gpt-5.1": map[string]any{"rate_limit_reset_at": resetAt},
				},
			},
		},
		{
			ID:          37002,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    10,
		},
	}

	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.LBTopK = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 0
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 0
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 0
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 0

	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(37002), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_LoadRateFullCandidateSkipped(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10132)
	accounts := []Account{
		{ID: 37011, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0},
		{ID: 37012, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 10},
	}
	concurrencyCache := schedulerTestConcurrencyCache{loadMap: map[int64]*AccountLoadInfo{
		37011: {AccountID: 37011, LoadRate: 100, WaitingCount: 0},
		37012: {AccountID: 37012, LoadRate: 10, WaitingCount: 0},
	}}
	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.LBTopK = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 0
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 0
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 0
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 0

	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(37012), selection.Account.ID)
	require.Equal(t, 1, decision.CandidateCount)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_AllLoadRateFullReturnsWaitPlan(t *testing.T) {
	ctx := context.Background()
	groupID := int64(101321)
	accounts := []Account{
		{
			ID:          37013,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 2,
			Priority:    0,
		},
		{
			ID:          37014,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 2,
			Priority:    0,
		},
	}
	concurrencyCache := schedulerTestConcurrencyCache{
		loadMap: map[int64]*AccountLoadInfo{
			37013: {AccountID: 37013, CurrentConcurrency: 2, WaitingCount: 3, LoadRate: 250},
			37014: {AccountID: 37014, CurrentConcurrency: 2, WaitingCount: 0, LoadRate: 100},
		},
		acquireResults: map[int64]bool{
			37013: false,
			37014: false,
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.FallbackWaitTimeout = 12 * time.Second
	cfg.Gateway.Scheduling.FallbackMaxWaiting = 40

	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.False(t, selection.Acquired)
	require.NotNil(t, selection.WaitPlan)
	require.Equal(t, int64(37014), selection.Account.ID)
	require.Equal(t, int64(37014), selection.WaitPlan.AccountID)
	require.Equal(t, 2, selection.WaitPlan.MaxConcurrency)
	require.Equal(t, 12*time.Second, selection.WaitPlan.Timeout)
	require.Equal(t, 40, selection.WaitPlan.MaxWaiting)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.Empty(t, decision.FailureReason)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_LoadBatchErrorFallsBackPriorityLRU(t *testing.T) {
	ctx := context.Background()
	groupID := int64(10133)
	recent := time.Now()
	older := recent.Add(-time.Hour)
	accounts := []Account{
		{ID: 37021, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5, LastUsedAt: &older},
		{ID: 37022, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0, LastUsedAt: &recent},
	}
	concurrencyCache := schedulerTestConcurrencyCache{loadBatchErr: errors.New("redis unavailable")}
	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.LBTopK = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 0
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 0
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 0
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 0

	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(37022), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_OpenAIAccountSchedulerMetrics(t *testing.T) {
	ctx := context.Background()
	groupID := int64(12)
	account := Account{
		ID:          4001,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
	}
	cache := &schedulerTestGatewayCache{
		sessionBindings: map[string]int64{
			"openai:session_hash_metrics": account.ID,
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{account}},
		cache:              cache,
		cfg:                &config.Config{},
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "session_hash_metrics", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	svc.ReportOpenAIAccountScheduleResult(&account, "", true, intPtrForTest(120))
	svc.RecordOpenAIAccountSwitch()

	snapshot := svc.SnapshotOpenAIAccountSchedulerMetrics()
	require.GreaterOrEqual(t, snapshot.SelectTotal, int64(1))
	require.GreaterOrEqual(t, snapshot.StickySessionHitTotal, int64(1))
	require.GreaterOrEqual(t, snapshot.AccountSwitchTotal, int64(1))
	require.GreaterOrEqual(t, snapshot.SchedulerLatencyMsAvg, float64(0))
	require.GreaterOrEqual(t, snapshot.StickyHitRatio, 0.0)
	require.GreaterOrEqual(t, snapshot.RuntimeStatsAccountCount, 1)
}

func intPtrForTest(v int) *int {
	return &v
}

func TestOpenAIAccountRuntimeStats_ReportAndSnapshot(t *testing.T) {
	stats := newOpenAIAccountRuntimeStats()
	stats.report(1001, true, nil)
	firstTTFT := 100
	stats.report(1001, false, &firstTTFT)
	secondTTFT := 200
	stats.report(1001, false, &secondTTFT)

	errorRate, ttft, hasTTFT := stats.snapshot(1001)
	require.True(t, hasTTFT)
	require.InDelta(t, 0.36, errorRate, 1e-9)
	require.InDelta(t, 120.0, ttft, 1e-9)
	require.Equal(t, 1, stats.size())
}

func TestOpenAIAccountRuntimeStats_ReportConcurrent(t *testing.T) {
	stats := newOpenAIAccountRuntimeStats()

	const (
		accountCount = 4
		workers      = 16
		iterations   = 800
	)
	var wg sync.WaitGroup
	wg.Add(workers)
	for worker := 0; worker < workers; worker++ {
		worker := worker
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				accountID := int64(i%accountCount + 1)
				success := (i+worker)%3 != 0
				ttft := 80 + (i+worker)%40
				stats.report(accountID, success, &ttft)
			}
		}()
	}
	wg.Wait()

	require.Equal(t, accountCount, stats.size())
	for accountID := int64(1); accountID <= accountCount; accountID++ {
		errorRate, ttft, hasTTFT := stats.snapshot(accountID)
		require.GreaterOrEqual(t, errorRate, 0.0)
		require.LessOrEqual(t, errorRate, 1.0)
		require.True(t, hasTTFT)
		require.Greater(t, ttft, 0.0)
	}
}

func TestSelectTopKOpenAICandidates(t *testing.T) {
	candidates := []openAIAccountCandidateScore{
		{
			account:  &Account{ID: 11, Priority: 2},
			loadInfo: &AccountLoadInfo{LoadRate: 10, WaitingCount: 1},
			score:    10.0,
		},
		{
			account:  &Account{ID: 12, Priority: 1},
			loadInfo: &AccountLoadInfo{LoadRate: 20, WaitingCount: 1},
			score:    9.5,
		},
		{
			account:  &Account{ID: 13, Priority: 1},
			loadInfo: &AccountLoadInfo{LoadRate: 30, WaitingCount: 0},
			score:    10.0,
		},
		{
			account:  &Account{ID: 14, Priority: 0},
			loadInfo: &AccountLoadInfo{LoadRate: 40, WaitingCount: 0},
			score:    8.0,
		},
	}

	top2 := selectTopKOpenAICandidates(candidates, 2)
	require.Len(t, top2, 2)
	require.Equal(t, int64(13), top2[0].account.ID)
	require.Equal(t, int64(11), top2[1].account.ID)

	topAll := selectTopKOpenAICandidates(candidates, 8)
	require.Len(t, topAll, len(candidates))
	require.Equal(t, int64(13), topAll[0].account.ID)
	require.Equal(t, int64(11), topAll[1].account.ID)
	require.Equal(t, int64(12), topAll[2].account.ID)
	require.Equal(t, int64(14), topAll[3].account.ID)
}

func TestBuildOpenAIWeightedSelectionOrder_DeterministicBySessionSeed(t *testing.T) {
	candidates := []openAIAccountCandidateScore{
		{
			account:  &Account{ID: 101},
			loadInfo: &AccountLoadInfo{LoadRate: 10, WaitingCount: 0},
			score:    4.2,
		},
		{
			account:  &Account{ID: 102},
			loadInfo: &AccountLoadInfo{LoadRate: 30, WaitingCount: 1},
			score:    3.5,
		},
		{
			account:  &Account{ID: 103},
			loadInfo: &AccountLoadInfo{LoadRate: 50, WaitingCount: 2},
			score:    2.1,
		},
	}
	req := OpenAIAccountScheduleRequest{
		GroupID:        int64PtrForTest(99),
		SessionHash:    "session_seed_fixed",
		RequestedModel: "gpt-5.1",
	}

	first := buildOpenAIWeightedSelectionOrder(candidates, req)
	second := buildOpenAIWeightedSelectionOrder(candidates, req)
	require.Len(t, first, len(candidates))
	require.Len(t, second, len(candidates))
	for i := range first {
		require.Equal(t, first[i].account.ID, second[i].account.ID)
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_LoadBalanceDistributesAcrossSessions(t *testing.T) {
	ctx := context.Background()
	groupID := int64(15)
	accounts := []Account{
		{
			ID:          5101,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 3,
			Priority:    0,
		},
		{
			ID:          5102,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 3,
			Priority:    0,
		},
		{
			ID:          5103,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 3,
			Priority:    0,
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.LBTopK = 3
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 1

	concurrencyCache := schedulerTestConcurrencyCache{
		loadMap: map[int64]*AccountLoadInfo{
			5101: {AccountID: 5101, LoadRate: 20, WaitingCount: 1},
			5102: {AccountID: 5102, LoadRate: 20, WaitingCount: 1},
			5103: {AccountID: 5103, LoadRate: 20, WaitingCount: 1},
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{sessionBindings: map[string]int64{}},
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
	}

	selected := make(map[int64]int, len(accounts))
	for i := 0; i < 60; i++ {
		sessionHash := fmt.Sprintf("session_hash_lb_%d", i)
		selection, decision, err := svc.SelectAccountWithScheduler(
			ctx,
			&groupID,
			"",
			sessionHash,
			"gpt-5.1",
			nil,
			OpenAIUpstreamTransportAny,
			false,
		)
		require.NoError(t, err)
		require.NotNil(t, selection)
		require.NotNil(t, selection.Account)
		require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
		selected[selection.Account.ID]++
		if selection.ReleaseFunc != nil {
			selection.ReleaseFunc()
		}
	}

	// 多 session 应该能打散到多个账号，避免“恒定单账号命中”。
	require.GreaterOrEqual(t, len(selected), 2)
}

func TestDeriveOpenAISelectionSeed_NoAffinityAddsEntropy(t *testing.T) {
	req := OpenAIAccountScheduleRequest{
		RequestedModel: "gpt-5.1",
	}
	seed1 := deriveOpenAISelectionSeed(req)
	time.Sleep(1 * time.Millisecond)
	seed2 := deriveOpenAISelectionSeed(req)
	require.NotZero(t, seed1)
	require.NotZero(t, seed2)
	require.NotEqual(t, seed1, seed2)
}

func TestBuildOpenAIWeightedSelectionOrder_HandlesInvalidScores(t *testing.T) {
	candidates := []openAIAccountCandidateScore{
		{
			account:  &Account{ID: 901},
			loadInfo: &AccountLoadInfo{LoadRate: 5, WaitingCount: 0},
			score:    math.NaN(),
		},
		{
			account:  &Account{ID: 902},
			loadInfo: &AccountLoadInfo{LoadRate: 5, WaitingCount: 0},
			score:    math.Inf(1),
		},
		{
			account:  &Account{ID: 903},
			loadInfo: &AccountLoadInfo{LoadRate: 5, WaitingCount: 0},
			score:    -1,
		},
	}
	req := OpenAIAccountScheduleRequest{
		SessionHash: "seed_invalid_scores",
	}

	order := buildOpenAIWeightedSelectionOrder(candidates, req)
	require.Len(t, order, len(candidates))
	seen := map[int64]struct{}{}
	for _, item := range order {
		seen[item.account.ID] = struct{}{}
	}
	require.Len(t, seen, len(candidates))
}

func TestOpenAISelectionRNG_SeedZeroStillWorks(t *testing.T) {
	rng := newOpenAISelectionRNG(0)
	v1 := rng.nextUint64()
	v2 := rng.nextUint64()
	require.NotEqual(t, v1, v2)
	require.GreaterOrEqual(t, rng.nextFloat64(), 0.0)
	require.Less(t, rng.nextFloat64(), 1.0)
}

func TestOpenAIAccountCandidateHeap_PushPopAndInvalidType(t *testing.T) {
	h := openAIAccountCandidateHeap{}
	h.Push(openAIAccountCandidateScore{
		account:  &Account{ID: 7001},
		loadInfo: &AccountLoadInfo{LoadRate: 0, WaitingCount: 0},
		score:    1.0,
	})
	require.Equal(t, 1, h.Len())
	popped, ok := h.Pop().(openAIAccountCandidateScore)
	require.True(t, ok)
	require.Equal(t, int64(7001), popped.account.ID)
	require.Equal(t, 0, h.Len())

	require.Panics(t, func() {
		h.Push("bad_element_type")
	})
}

func TestClamp01_AllBranches(t *testing.T) {
	require.Equal(t, 0.0, clamp01(-0.2))
	require.Equal(t, 1.0, clamp01(1.3))
	require.Equal(t, 0.5, clamp01(0.5))
}

func TestCalcLoadSkewByMoments_Branches(t *testing.T) {
	require.Equal(t, 0.0, calcLoadSkewByMoments(1, 1, 1))
	// variance < 0 分支：sumSquares/count - mean^2 为负值时应钳制为 0。
	require.Equal(t, 0.0, calcLoadSkewByMoments(1, 0, 2))
	require.GreaterOrEqual(t, calcLoadSkewByMoments(6, 20, 3), 0.0)
}

func TestDefaultOpenAIAccountScheduler_ReportSwitchAndSnapshot(t *testing.T) {
	schedulerAny := newDefaultOpenAIAccountScheduler(&OpenAIGatewayService{}, nil)
	scheduler, ok := schedulerAny.(*defaultOpenAIAccountScheduler)
	require.True(t, ok)

	ttft := 100
	scheduler.ReportResult(1001, true, &ttft)
	scheduler.ReportSwitch()
	scheduler.metrics.recordSelect(OpenAIAccountScheduleDecision{
		Layer:             openAIAccountScheduleLayerLoadBalance,
		LatencyMs:         8,
		LoadSkew:          0.5,
		StickyPreviousHit: true,
	})
	scheduler.metrics.recordSelect(OpenAIAccountScheduleDecision{
		Layer:            openAIAccountScheduleLayerSessionSticky,
		LatencyMs:        6,
		LoadSkew:         0.2,
		StickySessionHit: true,
	})

	snapshot := scheduler.SnapshotMetrics()
	require.Equal(t, int64(2), snapshot.SelectTotal)
	require.Equal(t, int64(1), snapshot.StickyPreviousHitTotal)
	require.Equal(t, int64(1), snapshot.StickySessionHitTotal)
	require.Equal(t, int64(1), snapshot.LoadBalanceSelectTotal)
	require.Equal(t, int64(1), snapshot.AccountSwitchTotal)
	require.Greater(t, snapshot.SchedulerLatencyMsAvg, 0.0)
	require.Greater(t, snapshot.StickyHitRatio, 0.0)
	require.Greater(t, snapshot.LoadSkewAvg, 0.0)
}

func TestOpenAIGatewayService_SchedulerWrappersAndDefaults(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	svc := &OpenAIGatewayService{}
	ttft := 120
	svc.ReportOpenAIAccountScheduleResult(&Account{ID: 10}, "", true, &ttft)
	svc.RecordOpenAIAccountSwitch()
	snapshot := svc.SnapshotOpenAIAccountSchedulerMetrics()
	require.Equal(t, OpenAIAccountSchedulerMetricsSnapshot{}, snapshot)
	require.Equal(t, 7, svc.openAIWSLBTopK())
	require.Equal(t, openaiStickySessionTTL, svc.openAIWSSessionStickyTTL())

	defaultWeights := svc.openAIWSSchedulerWeights()
	require.Equal(t, 1.0, defaultWeights.Priority)
	require.Equal(t, 1.0, defaultWeights.Load)
	require.Equal(t, 0.7, defaultWeights.Queue)
	require.Equal(t, 0.8, defaultWeights.ErrorRate)
	require.Equal(t, 0.5, defaultWeights.TTFT)

	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.LBTopK = 9
	cfg.Gateway.OpenAIWS.StickySessionTTLSeconds = 180
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 0.2
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 0.3
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 0.4
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 0.5
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 0.6
	svcWithCfg := &OpenAIGatewayService{cfg: cfg}

	require.Equal(t, 9, svcWithCfg.openAIWSLBTopK())
	require.Equal(t, 180*time.Second, svcWithCfg.openAIWSSessionStickyTTL())
	customWeights := svcWithCfg.openAIWSSchedulerWeights()
	require.Equal(t, 0.2, customWeights.Priority)
	require.Equal(t, 0.3, customWeights.Load)
	require.Equal(t, 0.4, customWeights.Queue)
	require.Equal(t, 0.5, customWeights.ErrorRate)
	require.Equal(t, 0.6, customWeights.TTFT)
}

func TestDefaultOpenAIAccountScheduler_IsAccountTransportCompatible_Branches(t *testing.T) {
	scheduler := &defaultOpenAIAccountScheduler{}
	require.True(t, scheduler.isAccountTransportCompatible(nil, OpenAIUpstreamTransportAny))
	require.True(t, scheduler.isAccountTransportCompatible(nil, OpenAIUpstreamTransportHTTPSSE))
	require.False(t, scheduler.isAccountTransportCompatible(nil, OpenAIUpstreamTransportResponsesWebsocketV2))
	require.False(t, scheduler.isAccountTransportCompatible(nil, OpenAIUpstreamTransportResponsesWebsocketV2Ingress))

	cfg := newSchedulerTestOpenAIWSV2Config()
	scheduler.service = &OpenAIGatewayService{cfg: cfg}
	account := &Account{
		ID:          8801,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Extra: map[string]any{
			"openai_apikey_responses_websockets_v2_enabled": true,
		},
	}
	require.True(t, scheduler.isAccountTransportCompatible(account, OpenAIUpstreamTransportResponsesWebsocketV2))
	require.True(t, scheduler.isAccountTransportCompatible(account, OpenAIUpstreamTransportResponsesWebsocketV2Ingress))

	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	account.Extra["openai_apikey_responses_websockets_v2_mode"] = OpenAIWSIngressModeHTTPBridge
	require.False(t, scheduler.isAccountTransportCompatible(account, OpenAIUpstreamTransportResponsesWebsocketV2))
	require.True(t, scheduler.isAccountTransportCompatible(account, OpenAIUpstreamTransportResponsesWebsocketV2Ingress))

	account.Extra["openai_apikey_responses_websockets_v2_mode"] = OpenAIWSIngressModeOff
	require.False(t, scheduler.isAccountTransportCompatible(account, OpenAIUpstreamTransportResponsesWebsocketV2Ingress))
}

func TestIsFireFlyPreferredFallbackFailure(t *testing.T) {
	tests := []struct {
		name     string
		decision OpenAIAccountScheduleDecision
		err      error
		want     bool
	}{
		{
			name:     "err no available with channel model restricted does not fallback",
			decision: OpenAIAccountScheduleDecision{FailureReason: "channel_model_restricted"},
			err:      ErrNoAvailableAccounts,
			want:     false,
		},
		{
			name:     "wrapped no available text with channel model restricted does not fallback",
			decision: OpenAIAccountScheduleDecision{FailureReason: "channel_model_restricted"},
			err:      errors.New("no available OpenAI accounts"),
			want:     false,
		},
		{
			name:     "err no available with all candidates filtered falls back",
			decision: OpenAIAccountScheduleDecision{FailureReason: "all_candidates_filtered"},
			err:      ErrNoAvailableAccounts,
			want:     true,
		},
		{
			name:     "context canceled with fallback reason does not fallback",
			decision: OpenAIAccountScheduleDecision{FailureReason: "all_candidates_filtered"},
			err:      context.Canceled,
			want:     false,
		},
		{
			name:     "err no available with privacy not set does not fallback",
			decision: OpenAIAccountScheduleDecision{FailureReason: "privacy_not_set"},
			err:      ErrNoAvailableAccounts,
			want:     false,
		},
		{
			name:     "err no available with privacy required does not fallback",
			decision: OpenAIAccountScheduleDecision{FailureReason: "privacy_required"},
			err:      ErrNoAvailableAccounts,
			want:     false,
		},
		{
			name:     "err no available with channel upstream restricted does not fallback",
			decision: OpenAIAccountScheduleDecision{FailureReason: "channel_upstream_restricted"},
			err:      ErrNoAvailableAccounts,
			want:     false,
		},
		{
			name:     "database error with fallback reason does not fallback",
			decision: OpenAIAccountScheduleDecision{FailureReason: "all_candidates_filtered"},
			err:      errors.New("database unavailable"),
			want:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, isFireFlyPreferredFallbackFailure(tt.decision, tt.err))
		})
	}
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForFireFlyPreferredImages_SelectsFireFlyBeforeBackend(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(12001)
	backend := Account{
		ID:          1200101,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: openAITestOAuthRefreshCredentials(),
		Extra: map[string]any{
			openAIOAuthWebBackendEnabledExtraKey: true,
		},
	}
	fireFly := Account{
		ID:          1200102,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    50,
		GroupIDs:    []int64{groupID},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{backend, fireFly}}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithSchedulerForFireFlyPreferredImages(
		ctx,
		&groupID,
		"session-firefly-first",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityBasic,
	)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, fireFly.ID, selection.Account.ID)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForFireFlyPreferredImages_FallsBackToBackendWhenFireFlyUnavailable(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(12001)
	backend := Account{
		ID:          1200101,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: openAITestOAuthRefreshCredentials(),
		Extra: map[string]any{
			openAIOAuthWebBackendEnabledExtraKey: true,
		},
	}
	fireFly := Account{
		ID:          1200102,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: false,
		Concurrency: 1,
		Priority:    50,
		GroupIDs:    []int64{groupID},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{backend, fireFly}}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithSchedulerForFireFlyPreferredImages(
		ctx,
		&groupID,
		"session-firefly-fallback",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityBasic,
	)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, backend.ID, selection.Account.ID)
}

func TestOpenAIGatewayService_SelectedBeforeClearCannotRecordModelTransientFailureAfterClear(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(12004)
	account := Account{
		ID:          1200401,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-test"},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{account}}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	staleSelection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx, &groupID, "", "", "gpt-5.5", nil, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses,
	)
	require.NoError(t, err, "decision=%+v", decision)
	require.NotNil(t, staleSelection)
	require.NotNil(t, staleSelection.Account)
	require.True(t, staleSelection.Account.openAIModelTransientRequestSequenceSet)

	svc.ClearAccountSchedulingBlock(account.ID)
	staleDecision := svc.recordOpenAIAccountModelTransientFailure(staleSelection.Account, "gpt-5.5", time.Now())
	require.Zero(t, staleDecision.FailureStreak)
	require.False(t, svc.isOpenAIAccountModelRuntimeBlocked(&account, "gpt-5.5"))
	if staleSelection.ReleaseFunc != nil {
		staleSelection.ReleaseFunc()
	}

	freshSelection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx, &groupID, "", "", "gpt-5.5", nil, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses,
	)
	require.NoError(t, err, "decision=%+v", decision)
	require.NotNil(t, freshSelection)
	require.NotNil(t, freshSelection.Account)
	now := time.Now()
	svc.recordOpenAIAccountModelTransientFailure(freshSelection.Account, "gpt-5.5", now)
	freshDecision := svc.recordOpenAIAccountModelTransientFailure(freshSelection.Account, "gpt-5.5", now.Add(time.Second))
	require.Equal(t, 2, freshDecision.FailureStreak)
	if freshSelection.ReleaseFunc != nil {
		freshSelection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForFireFlyPreferredImages_ClearingRuntimeStateRestoresBackendFallback(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(12005)
	backend := Account{
		ID:          1200501,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: openAITestOAuthRefreshCredentials(),
		Extra: map[string]any{
			openAIOAuthWebBackendEnabledExtraKey: true,
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{backend}}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}
	now := time.Now()
	svc.recordOpenAIAccountModelTransientFailure(&backend, "gpt-image-2", now)
	svc.recordOpenAIAccountModelTransientFailure(&backend, "gpt-image-2", now.Add(time.Second))

	selection, fireFlyDecision, err := svc.selectAccountWithSchedulerFireFlyTypedOnly(
		ctx, &groupID, "gpt-image-2", nil, OpenAIImagesCapabilityBasic,
	)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, selection)
	require.Contains(t, fireFlyDecision.FailureDetail, "required_account_platform_mismatch=1")

	selection, fallbackDecision, err := svc.selectAccountWithSchedulerExcludingFireFly(
		ctx,
		&groupID,
		"",
		"",
		"gpt-image-2",
		nil,
		OpenAIUpstreamTransportHTTPSSE,
		OpenAIEndpointCapabilityAny,
		OpenAIImagesCapabilityBasic,
	)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, selection)
	require.Contains(t, fallbackDecision.FailureDetail, "model_runtime_blocked=1")

	svc.ClearAccountSchedulingBlock(backend.ID)
	selection, decision, err := svc.SelectAccountWithSchedulerForFireFlyPreferredImages(
		ctx, &groupID, "", "gpt-image-2", nil, OpenAIImagesCapabilityBasic,
	)

	require.NoError(t, err, "decision=%+v", decision)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, backend.ID, selection.Account.ID)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_OrdinaryTextEndpointsNeverSelectFireFly(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	groupID := int64(12006)
	regular := Account{
		ID:          1200601,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    10,
		GroupIDs:    []int64{groupID},
		Credentials: openAITestOAuthRefreshCredentials(),
		Extra: map[string]any{
			"openai_compact_supported": true,
		},
	}
	fireFly := Account{
		ID:          1200602,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
	}
	tests := []struct {
		name       string
		capability OpenAIEndpointCapability
	}{
		{name: "text", capability: OpenAIEndpointCapabilityAny},
		{name: "chat", capability: OpenAIEndpointCapabilityChatCompletions},
		{name: "responses", capability: OpenAIEndpointCapabilityResponses},
		{name: "compact", capability: OpenAIEndpointCapabilityResponsesCompact},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &OpenAIGatewayService{
				accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{fireFly, regular}}},
				cache:              &schedulerTestGatewayCache{},
				cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
				concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
			}

			selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
				context.Background(), &groupID, "", "", "gpt-5.4", nil, OpenAIUpstreamTransportAny, tt.capability,
			)

			require.NoError(t, err, "decision=%+v", decision)
			require.NotNil(t, selection)
			require.NotNil(t, selection.Account)
			require.Equal(t, regular.ID, selection.Account.ID)
			require.False(t, selection.Account.IsOpenAIFireFly())
			if selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
			}
		})
	}
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForFireFlyOnlyImages_DoesNotFallbackToNonFireFlyOrWriteSticky(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(12004)
	backend := Account{
		ID:          1200401,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: openAITestOAuthRefreshCredentials(),
		Extra: map[string]any{
			openAIOAuthWebBackendEnabledExtraKey: true,
		},
	}
	fireFly := Account{
		ID:          1200402,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: false,
		Concurrency: 1,
		Priority:    50,
		GroupIDs:    []int64{groupID},
	}
	releaseCounts := map[int64]int{}
	cache := &schedulerTestGatewayCache{}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{backend, fireFly}}},
		cache:              cache,
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{releaseCounts: releaseCounts}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForFireFlyOnlyImages(
		ctx,
		&groupID,
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityBasic,
	)

	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, selection)
	var selectionErr *OpenAIAccountSelectionError
	require.ErrorAs(t, err, &selectionErr)
	require.Equal(t, decision.FailureReason, selectionErr.Reason)
	require.Equal(t, decision.FailureDetail, selectionErr.Detail)
	require.Empty(t, releaseCounts)
	require.Empty(t, cache.sessionBindings)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForFireFlyPreferredImages_DoesNotFallbackOnContextCanceled(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := canceledContextForSchedulerTest()
	groupID := int64(12002)
	backend := Account{
		ID:          1200201,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: openAITestOAuthRefreshCredentials(),
		Extra: map[string]any{
			openAIOAuthWebBackendEnabledExtraKey: true,
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo: schedulerRequestAbortQueryAccountRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{backend}},
			queryErr:                       context.Canceled,
		},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForFireFlyPreferredImages(
		ctx,
		&groupID,
		"session-firefly-canceled",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityBasic,
	)

	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, selection)
	require.Equal(t, "request_canceled", decision.FailureReason)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForFireFlyPreferredImages_ReleasesNonFireFlyBeforeFallback(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(12003)
	backend := Account{
		ID:          1200301,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
	}
	releaseCounts := map[int64]int{}
	cache := &schedulerTestGatewayCache{}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{backend}}},
		cache:              cache,
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{releaseCounts: releaseCounts}),
	}

	selection, _, err := svc.SelectAccountWithSchedulerForFireFlyPreferredImages(
		ctx,
		&groupID,
		"session-firefly-release-fallback",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityBasic,
	)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, backend.ID, selection.Account.ID)
	require.Equal(t, 1, releaseCounts[backend.ID])
	require.Empty(t, cache.getSessionCalls)
	require.Empty(t, cache.setSessionCalls)
	require.Empty(t, cache.refreshSessionCalls)
	require.Empty(t, cache.sessionBindings)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForFireFlyConstrainedImages_IgnoresStickySession(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(12014)
	stickyBackend := Account{
		ID:          1201401,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    100,
		GroupIDs:    []int64{groupID},
		Credentials: openAITestOAuthRefreshCredentials(),
		Extra: map[string]any{
			openAIOAuthWebBackendEnabledExtraKey: true,
		},
	}
	preferredBackend := Account{
		ID:          1201402,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: openAITestOAuthRefreshCredentials(),
		Extra: map[string]any{
			openAIOAuthWebBackendEnabledExtraKey: true,
		},
	}
	cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:constrained-image-session": stickyBackend.ID}}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{preferredBackend, stickyBackend}}},
		cache:              cache,
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForFireFlyConstrainedImages(ctx, &groupID, "constrained-image-session", "gpt-image-2", nil)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.False(t, decision.StickySessionHit)
	require.NotEqual(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
	require.Zero(t, cache.getSessionCalls["openai:constrained-image-session"])
	require.Zero(t, cache.setSessionCalls["openai:constrained-image-session"])
	require.Zero(t, cache.refreshSessionCalls["openai:constrained-image-session"])
	require.Equal(t, stickyBackend.ID, cache.sessionBindings["openai:constrained-image-session"])
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForFireFlyConstrainedImages_SelectsWebBackendBeforeResponsesAndFireFly(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(12011)
	backend := Account{
		ID:          1201101,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    50,
		GroupIDs:    []int64{groupID},
		Credentials: openAITestOAuthRefreshCredentials(),
		Extra: map[string]any{
			openAIOAuthWebBackendEnabledExtraKey: true,
		},
	}
	responses := Account{
		ID:          1201102,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"plan_type":     "plus",
			"refresh_token": "responses-refresh-token",
		},
	}
	fireFly := Account{
		ID:          1201103,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    100,
		GroupIDs:    []int64{groupID},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{backend, responses, fireFly}}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithSchedulerForFireFlyConstrainedImages(ctx, &groupID, "session-constrained-backend", "gpt-image-2", nil)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, backend.ID, selection.Account.ID)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForFireFlyConstrainedImages_FallsBackToResponsesExcludingFireFly(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(12012)
	responses := Account{
		ID:          1201201,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"plan_type":     "plus",
			"refresh_token": "responses-refresh-token",
		},
	}
	fireFly := Account{
		ID:          1201202,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    100,
		GroupIDs:    []int64{groupID},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{responses, fireFly}}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithSchedulerForFireFlyConstrainedImages(ctx, &groupID, "session-constrained-responses", "gpt-image-2", nil)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, responses.ID, selection.Account.ID)
	require.False(t, selection.Account.IsOpenAIFireFly())
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForFireFlyConstrainedImages_OnlyFireFlyReturnsError(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(12013)
	fireFly := Account{
		ID:          1201301,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{fireFly}}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForFireFlyConstrainedImages(ctx, &groupID, "session-constrained-firefly-only", "gpt-image-2", nil)

	require.Error(t, err)
	require.Nil(t, selection)
	require.Zero(t, decision.SelectedAccountID)
	require.Equal(t, "firefly_constrained_no_compatible_route", decision.FailureReason)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImages_SchedulableFireFlyWithoutProxyID(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61001)
	fireFlyMissingProxyID := Account{
		ID:          61001,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    10,
	}
	svc := newFireFlySchedulerProxyRequirementTestService([]Account{fireFlyMissingProxyID})

	selection, decision, err := svc.SelectAccountWithSchedulerForImages(
		ctx,
		&groupID,
		"",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityBasic,
	)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, fireFlyMissingProxyID.ID, selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.Equal(t, fireFlyMissingProxyID.ID, decision.SelectedAccountID)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImages_SchedulableFireFlyWithProxyIDButNilProxy(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61002)
	proxyID := int64(61020)
	fireFlyMissingProxyObject := Account{
		ID:          61002,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    10,
		ProxyID:     &proxyID,
	}
	svc := newFireFlySchedulerProxyRequirementTestService([]Account{fireFlyMissingProxyObject})

	selection, decision, err := svc.SelectAccountWithSchedulerForImages(
		ctx,
		&groupID,
		"",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityBasic,
	)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, fireFlyMissingProxyObject.ID, selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.Equal(t, fireFlyMissingProxyObject.ID, decision.SelectedAccountID)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImages_SchedulableFireFlyWithProxy(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61011)
	proxyID := int64(61012)
	fireFlyWithProxy := Account{
		ID:          61011,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    10,
		ProxyID:     &proxyID,
		Proxy: &Proxy{
			Protocol: ProxyProtocolHTTP,
			Host:     "127.0.0.1",
			Port:     8080,
		},
	}
	svc := newFireFlySchedulerProxyRequirementTestService([]Account{fireFlyWithProxy})

	selection, decision, err := svc.SelectAccountWithSchedulerForImages(
		ctx,
		&groupID,
		"",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityBasic,
	)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, fireFlyWithProxy.ID, selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.Equal(t, fireFlyWithProxy.ID, decision.SelectedAccountID)
}

func TestOpenAIGatewayService_FireFlyImagesDoNotRequireWebBackendWarmPool(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61021)
	proxyID := int64(61022)
	fireFlyWithProxy := Account{
		ID:          61021,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    10,
		ProxyID:     &proxyID,
		Proxy: &Proxy{
			Protocol: ProxyProtocolHTTP,
			Host:     "127.0.0.1",
			Port:     8080,
		},
	}
	svc := newFireFlySchedulerProxyRequirementTestService([]Account{fireFlyWithProxy})

	require.True(t, AccountCanServeInterface(&fireFlyWithProxy, PlatformOpenAI, AccountInterfaceCapabilityOpenAIImages, false))
	require.False(t, AccountCanServeInterface(&fireFlyWithProxy, PlatformOpenAI, AccountInterfaceCapabilityOpenAIWebBackend, false))
	require.False(t, isOpenAIWebBackendRouteAccount(&fireFlyWithProxy))
	require.False(t, isOpenAIBackendImageRouteAccount(&fireFlyWithProxy))
	require.False(t, isOpenAIBackendImageAccountEligible(&fireFlyWithProxy, time.Now()))

	requireWebBackendSelection, err := svc.shouldRequireOpenAIImagesBackendSelection(ctx, &groupID)
	require.NoError(t, err)
	require.False(t, requireWebBackendSelection)

	selection, decision, err := svc.SelectAccountWithSchedulerForImages(
		ctx,
		&groupID,
		"",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityBasic,
	)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, fireFlyWithProxy.ID, selection.Account.ID)
	require.False(t, decision.WarmPoolTried)
	require.Zero(t, decision.WarmPoolCandidateCount)
}

func newFireFlySchedulerProxyRequirementTestService(accounts []Account) *OpenAIGatewayService {
	return &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{},
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImages_IgnoresStickySession(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61601)
	stickyAccount := Account{
		ID:          61601,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    100,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-sticky"},
	}
	preferredAccount := Account{
		ID:          61602,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-preferred"},
	}
	cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:image-session": stickyAccount.ID}}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{preferredAccount, stickyAccount}}},
		cache:              cache,
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForImages(
		ctx,
		&groupID,
		"image-session",
		"gpt-image-2",
		nil,
		OpenAIImagesCapabilityNative,
	)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.False(t, decision.StickySessionHit)
	require.NotEqual(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
	require.Equal(t, preferredAccount.ID, selection.Account.ID)
	require.Zero(t, cache.getSessionCalls["openai:image-session"])
	require.Zero(t, cache.setSessionCalls["openai:image-session"])
	require.Zero(t, cache.refreshSessionCalls["openai:image-session"])
	require.Equal(t, stickyAccount.ID, cache.sessionBindings["openai:image-session"])
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForEndpointAndImages_IgnoresStickySession(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61611)
	stickyAccount := Account{
		ID:          61611,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    100,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-sticky"},
	}
	preferredAccount := Account{
		ID:          61612,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-preferred"},
	}
	cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:image-endpoint-session": stickyAccount.ID}}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{preferredAccount, stickyAccount}}},
		cache:              cache,
		cfg:                &config.Config{Gateway: config.GatewayConfig{Scheduling: config.GatewaySchedulingConfig{LoadBatchEnabled: false}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpointAndImages(
		ctx,
		&groupID,
		"",
		"image-endpoint-session",
		"gpt-image-2",
		nil,
		OpenAIUpstreamTransportHTTPSSE,
		OpenAIEndpointCapabilityResponsesNative,
		OpenAIImagesCapabilityNative,
	)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.False(t, decision.StickySessionHit)
	require.NotEqual(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
	require.Equal(t, preferredAccount.ID, selection.Account.ID)
	require.Zero(t, cache.getSessionCalls["openai:image-endpoint-session"])
	require.Zero(t, cache.setSessionCalls["openai:image-endpoint-session"])
	require.Zero(t, cache.refreshSessionCalls["openai:image-endpoint-session"])
	require.Equal(t, stickyAccount.ID, cache.sessionBindings["openai:image-endpoint-session"])
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImages_NativeSkipsFreeOAuth(t *testing.T) {
	testCases := []struct {
		name            string
		eligibleAccount Account
		wantID          int64
	}{
		{
			name: "paid_oauth",
			eligibleAccount: Account{
				ID:          61102,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeOAuth,
				Status:      StatusActive,
				Schedulable: true,
				Concurrency: 1,
				Priority:    5,
				Credentials: map[string]any{
					"plan_type":     "plus",
					"refresh_token": "paid-oauth-refresh-token",
				},
			},
			wantID: 61102,
		},
		{
			name: "api_key",
			eligibleAccount: Account{
				ID:          61103,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Schedulable: true,
				Concurrency: 1,
				Priority:    5,
				Credentials: map[string]any{
					"api_key": "sk-test",
				},
			},
			wantID: 61103,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()

			ctx := context.Background()
			groupID := int64(61101)
			freeOAuth := Account{
				ID:          61101,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeOAuth,
				Status:      StatusActive,
				Schedulable: true,
				Concurrency: 1,
				Priority:    0,
				Credentials: map[string]any{
					"plan_type": "free",
				},
			}
			svc := &OpenAIGatewayService{
				accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{freeOAuth, tc.eligibleAccount}},
				cache:              &schedulerTestGatewayCache{},
				cfg:                &config.Config{},
				rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
				concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
			}

			selection, decision, err := svc.SelectAccountWithSchedulerForImages(
				ctx,
				&groupID,
				"",
				"",
				nil,
				OpenAIImagesCapabilityNative,
			)
			require.NoError(t, err)
			require.NotNil(t, selection)
			require.NotNil(t, selection.Account)
			require.Equal(t, tc.wantID, selection.Account.ID)
			require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
			require.True(t, selection.Account.SupportsOpenAIImageCapability(OpenAIImagesCapabilityNative))
		})
	}
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImages_NativeDoesNotFallbackToBasic(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61201)
	accounts := []Account{
		{
			ID:          61201,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			Credentials: map[string]any{
				"plan_type": "free",
			},
		},
		{
			ID:          61202,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    5,
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{},
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForImages(
		ctx,
		&groupID,
		"",
		"",
		nil,
		OpenAIImagesCapabilityNative,
	)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, selection)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.Zero(t, decision.SelectedAccountID)
	require.NotEmpty(t, decision.FailureReason)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForEndpointAndImages_NativeSkipsFreeOAuth(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61301)
	accounts := []Account{
		{
			ID:          61301,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{
				"plan_type": "free",
			},
		},
		{
			ID:          61302,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    5,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{
				"plan_type":     "plus",
				"refresh_token": "native-refresh-token",
			},
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{},
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpointAndImages(
		ctx,
		&groupID,
		"",
		"",
		"gpt-image-2",
		nil,
		OpenAIUpstreamTransportHTTPSSE,
		OpenAIEndpointCapabilityResponsesNative,
		OpenAIImagesCapabilityNative,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(61302), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForEndpointAndImages_NativeDoesNotFallbackToFreeOAuth(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61401)
	accounts := []Account{
		{
			ID:          61401,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{
				"plan_type": "free",
			},
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{},
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpointAndImages(
		ctx,
		&groupID,
		"",
		"",
		"gpt-image-2",
		nil,
		OpenAIUpstreamTransportHTTPSSE,
		OpenAIEndpointCapabilityResponsesNative,
		OpenAIImagesCapabilityNative,
	)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, selection)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.Zero(t, decision.SelectedAccountID)
}

func TestOpenAIGatewayService_ResponsesImageNativePoolExcludesHigherPriorityImagesOnlyAPIKey(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61441)
	native := Account{
		ID:          61441,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":                               "sk-native",
			openAIEndpointCapabilitiesCredentialKey: []any{"chat_completions", "images_generations"},
		},
	}
	imagesOnly := Account{
		ID:          61442,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    100,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":                               "sk-images-only",
			openAIEndpointCapabilitiesCredentialKey: []any{"images_generations"},
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{imagesOnly, native}}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithSchedulerForEndpointAndImages(
		ctx,
		&groupID,
		"",
		"",
		"gpt-image-2",
		nil,
		OpenAIUpstreamTransportHTTPSSE,
		OpenAIEndpointCapabilityResponsesNative,
		OpenAIImagesCapabilityNative,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, native.ID, selection.Account.ID)
	releaseOpenAIAccountSelection(selection)

	selection, _, err = svc.SelectAccountWithSchedulerForEndpointAndImages(
		ctx,
		&groupID,
		"",
		"",
		"gpt-image-2",
		map[int64]struct{}{native.ID: {}},
		OpenAIUpstreamTransportHTTPSSE,
		OpenAIEndpointCapabilityResponsesNative,
		OpenAIImagesCapabilityNative,
	)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, selection)

	selection, _, err = svc.SelectAccountWithSchedulerForResponsesImagesFallback(
		ctx,
		&groupID,
		"gpt-image-2",
		map[int64]struct{}{native.ID: {}},
		OpenAIEndpointCapabilityImagesGenerations,
		OpenAIImagesCapabilityNative,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, imagesOnly.ID, selection.Account.ID)
	releaseOpenAIAccountSelection(selection)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForResponsesImagesFallback(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61451)
	nativeAndImages := Account{
		ID:          61451,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":                               "sk-native-images",
			openAIEndpointCapabilitiesCredentialKey: []any{"chat_completions", "images_generations"},
		},
	}
	imagesOnly := Account{
		ID:          61452,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    10,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":                               "sk-images-only",
			openAIEndpointCapabilitiesCredentialKey: []any{"images_generations"},
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{nativeAndImages, imagesOnly}}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithSchedulerForResponsesImagesFallback(
		ctx,
		&groupID,
		"gpt-image-2",
		nil,
		OpenAIEndpointCapabilityImagesGenerations,
		OpenAIImagesCapabilityNative,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, nativeAndImages.ID, selection.Account.ID)
	releaseOpenAIAccountSelection(selection)

	selection, _, err = svc.SelectAccountWithSchedulerForResponsesImagesFallback(
		ctx,
		&groupID,
		"gpt-image-2",
		map[int64]struct{}{nativeAndImages.ID: {}},
		OpenAIEndpointCapabilityImagesGenerations,
		OpenAIImagesCapabilityNative,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, imagesOnly.ID, selection.Account.ID)
	releaseOpenAIAccountSelection(selection)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForResponsesImagesFallbackMatchesEndpoint(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61461)
	generationOnly := Account{
		ID:          61461,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":                               "sk-generation-only",
			openAIEndpointCapabilitiesCredentialKey: []any{"images_generations"},
		},
	}
	editsOnly := generationOnly
	editsOnly.ID = 61462
	editsOnly.Credentials = map[string]any{
		"api_key":                               "sk-edits-only",
		openAIEndpointCapabilitiesCredentialKey: []any{"images_edits"},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{generationOnly, editsOnly}}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithSchedulerForResponsesImagesFallback(ctx, &groupID, "gpt-image-2", nil, OpenAIEndpointCapabilityImagesGenerations, OpenAIImagesCapabilityNative)
	require.NoError(t, err)
	require.Equal(t, generationOnly.ID, selection.Account.ID)
	releaseOpenAIAccountSelection(selection)

	selection, _, err = svc.SelectAccountWithSchedulerForResponsesImagesFallback(ctx, &groupID, "gpt-image-2", nil, OpenAIEndpointCapabilityImagesEdits, OpenAIImagesCapabilityNative)
	require.NoError(t, err)
	require.Equal(t, editsOnly.ID, selection.Account.ID)
	releaseOpenAIAccountSelection(selection)
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImagesEndpointHonorsAPIKeyCapability(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61471)
	disabled := Account{
		ID:          61471,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":                               "sk-generation-disabled",
			openAIEndpointCapabilitiesCredentialKey: []any{"images_edits"},
		},
	}
	legacyDefault := disabled
	legacyDefault.ID = 61472
	legacyDefault.Priority = 10
	legacyDefault.Credentials = map[string]any{"api_key": "sk-legacy-default"}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{disabled, legacyDefault}}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithSchedulerForImagesEndpoint(ctx, &groupID, "", "gpt-image-2", nil, OpenAIEndpointCapabilityImagesGenerations, OpenAIImagesCapabilityNative)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, legacyDefault.ID, selection.Account.ID)
	releaseOpenAIAccountSelection(selection)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_PromotesGlobalWarmCandidateWhenBucketCandidatesBusy(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61501)
	group := &Group{ID: groupID, Name: "NarraFork", Platform: PlatformOpenAI}
	accounts := []Account{
		{
			ID:          61501,
			Name:        "busy-bucket-ready",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Groups:      []*Group{group},
			Credentials: map[string]any{"refresh_token": "busy-refresh-token"},
		},
		{
			ID:          61502,
			Name:        "global-ready-replacement",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    1,
			GroupIDs:    []int64{groupID},
			Groups:      []*Group{group},
			Credentials: map[string]any{"refresh_token": "global-refresh-token"},
		},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cache := stubConcurrencyCache{loadMap: map[int64]*AccountLoadInfo{
		61501: {AccountID: 61501, LoadRate: 100},
		61502: {AccountID: 61502, LoadRate: 0},
	}}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, cache)
	svc.cache = &schedulerTestGatewayCache{}
	svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	now := time.Now()
	pool.accountState(61501).finishSuccess(now, pool.config().GlobalEntryTTL)
	pool.accountState(61502).finishSuccess(now, pool.config().GlobalEntryTTL)
	require.True(t, pool.bucketState(groupID).promote(61501, now, pool.config().BucketEntryTTL))

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.6-luna",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
	)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(61502), selection.Account.ID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.True(t, decision.WarmPoolTried)
	require.Contains(t, pool.bucketState(groupID).readyIDs(), int64(61502))
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_WarmPoolAllBusyFallsBackToWaitPlan(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61511)
	group := &Group{ID: groupID, Name: "NarraFork", Platform: PlatformOpenAI}
	accounts := []Account{
		{
			ID:          61511,
			Name:        "warm-busy-a",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 2,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Groups:      []*Group{group},
			Credentials: map[string]any{"refresh_token": "warm-busy-a-token"},
		},
		{
			ID:          61512,
			Name:        "warm-busy-b",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 2,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Groups:      []*Group{group},
			Credentials: map[string]any{"refresh_token": "warm-busy-b-token"},
		},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.Scheduling.FallbackWaitTimeout = 15 * time.Second
	cfg.Gateway.Scheduling.FallbackMaxWaiting = 50
	cache := stubConcurrencyCache{
		loadMap: map[int64]*AccountLoadInfo{
			61511: {AccountID: 61511, CurrentConcurrency: 2, WaitingCount: 4, LoadRate: 300},
			61512: {AccountID: 61512, CurrentConcurrency: 2, WaitingCount: 0, LoadRate: 100},
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return false, nil
		},
	}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, cache)
	svc.cache = &schedulerTestGatewayCache{}
	svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	now := time.Now()
	pool.accountState(61511).finishSuccess(now, pool.config().GlobalEntryTTL)
	pool.accountState(61512).finishSuccess(now, pool.config().GlobalEntryTTL)
	require.True(t, pool.bucketState(groupID).promote(61511, now, pool.config().BucketEntryTTL))
	require.True(t, pool.bucketState(groupID).promote(61512, now, pool.config().BucketEntryTTL))

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.6-luna",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
	)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.False(t, selection.Acquired)
	require.NotNil(t, selection.WaitPlan)
	require.Equal(t, int64(61512), selection.Account.ID)
	require.Equal(t, int64(61512), selection.WaitPlan.AccountID)
	require.Equal(t, 2, selection.WaitPlan.MaxConcurrency)
	require.Equal(t, 15*time.Second, selection.WaitPlan.Timeout)
	require.Equal(t, 50, selection.WaitPlan.MaxWaiting)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.True(t, decision.WarmPoolTried)
	require.Empty(t, decision.FailureReason)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickyFullSwitchesToWarmReadyWithoutMovingBinding(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61513)
	sessionHash := "sticky-warm-fallback"
	group := &Group{ID: groupID, Name: "Sticky SwitchAccount", Platform: PlatformOpenAI}
	sticky := Account{
		ID:          61513,
		Name:        "sticky-full",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Groups:      []*Group{group},
		Credentials: map[string]any{"refresh_token": "sticky-full-token"},
	}
	fallback := Account{
		ID:          61514,
		Name:        "warm-fallback",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Groups:      []*Group{group},
		Credentials: map[string]any{"refresh_token": "warm-fallback-token"},
	}
	acquiredIDs := make([]int64, 0, 2)
	cache := schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{sticky.ID: false, fallback.ID: true},
		acquiredIDs:    &acquiredIDs,
		waitCounts:     map[int64]int{sticky.ID: 23},
		loadMap: map[int64]*AccountLoadInfo{
			sticky.ID:   {AccountID: sticky.ID, CurrentConcurrency: 1, LoadRate: 100},
			fallback.ID: {AccountID: fallback.ID, LoadRate: 0},
		},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = OpenAIStickySessionNoSlotActionSwitchAccount
	cfg.Gateway.OpenAIScheduler.StickyEscapeEnabled = true
	cfg.Gateway.Scheduling.StickySessionMaxWaiting = 23
	gatewayCache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + sessionHash: sticky.ID}}
	svc := newOpenAIWarmPoolTestService(cfg, []Account{sticky, fallback}, cache)
	svc.cache = gatewayCache
	svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
	usageReader := &openAIWarmPoolUsageReaderStub{}
	svc.SetOpenAIWarmPoolUsageReader(usageReader)
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	waitForStartupBootstrapToSettle(t, pool)
	usageReader.ResetCalls()
	now := time.Now()
	pool.accountState(sticky.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
	pool.accountState(fallback.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
	bucket := pool.bucketState(groupID)
	require.True(t, bucket.promote(sticky.ID, now, pool.config().BucketEntryTTL))
	bucket.mu.Lock()
	dueEntry := bucket.entries[sticky.ID]
	dueEntry.refreshAt = now.Add(-time.Second)
	bucket.entries[sticky.ID] = dueEntry
	bucket.mu.Unlock()

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&groupID,
		"",
		sessionHash,
		"gpt-5.6-luna",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
	)

	require.NoError(t, err, "decision=%+v", decision)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, fallback.ID, selection.Account.ID)
	require.True(t, selection.Acquired)
	require.Nil(t, selection.WaitPlan)
	require.True(t, selection.preservesStickyBinding())
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	require.True(t, decision.StickySessionHit)
	require.True(t, decision.WarmPoolTried)
	require.Equal(t, 1, decision.WarmPoolCandidateCount)
	require.Equal(t, []int64{sticky.ID, fallback.ID}, acquiredIDs)
	require.Zero(t, gatewayCache.refreshSessionCalls["openai:"+sessionHash])
	require.Never(t, func() bool { return usageReader.CallCount() > 0 }, 50*time.Millisecond, time.Millisecond,
		"sticky fallback must not refresh due bucket members or invoke the usage reader")

	selectionCtx := ContextWithSelectionProfitGate(ctx, selection)
	require.True(t, preserveOpenAIStickyBindingFromContext(selectionCtx))
	require.NoError(t, svc.BindStickySessionAfterProfitAdmission(selectionCtx, &groupID, sessionHash, fallback.ID))
	require.Equal(t, sticky.ID, gatewayCache.sessionBindings["openai:"+sessionHash])
	require.Zero(t, gatewayCache.setSessionCalls["openai:"+sessionHash])

	connectionCtx := ContextWithSelectionProfitGateOnly(selectionCtx, selection)
	require.False(t, preserveOpenAIStickyBindingFromContext(connectionCtx))
	require.NoError(t, svc.BindStickySessionAfterProfitAdmission(connectionCtx, &groupID, sessionHash, fallback.ID))
	require.Equal(t, fallback.ID, gatewayCache.sessionBindings["openai:"+sessionHash],
		"one-selection preserve marker must not leak into later WebSocket turns or failover selections")
	require.Equal(t, 1, gatewayCache.setSessionCalls["openai:"+sessionHash])
	releaseOpenAIAccountSelection(selection)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickySwitchAccountUsesOrdinaryCandidatesWhenWarmPoolDisabled(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(615131)
	sessionHash := "sticky-switch-warm-disabled"
	group := &Group{ID: groupID, Name: "Sticky Switch Warm Disabled", Platform: PlatformOpenAI}
	sticky := Account{
		ID:          615131,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Groups:      []*Group{group},
		Credentials: openAITestOAuthRefreshCredentials(),
	}
	ordinary := Account{
		ID:          615132,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    1,
		GroupIDs:    []int64{groupID},
		Groups:      []*Group{group},
		Credentials: openAITestOAuthRefreshCredentials(),
	}
	acquiredIDs := make([]int64, 0, 2)
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.OpenAIWS.AccountWarmPool.Enabled = false
	cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = OpenAIStickySessionNoSlotActionSwitchAccount
	gatewayCache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + sessionHash: sticky.ID}}
	svc := newOpenAIWarmPoolTestService(cfg, []Account{sticky, ordinary}, schedulerTestConcurrencyCache{
		acquiredIDs:    &acquiredIDs,
		acquireResults: map[int64]bool{sticky.ID: false, ordinary.ID: true},
		loadMap: map[int64]*AccountLoadInfo{
			sticky.ID:   {AccountID: sticky.ID, CurrentConcurrency: 1, LoadRate: 100},
			ordinary.ID: {AccountID: ordinary.ID, LoadRate: 0},
		},
	})
	svc.cache = gatewayCache
	svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
	pool := svc.getOpenAIWarmPool()
	t.Cleanup(pool.Stop)

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&groupID,
		"",
		sessionHash,
		"gpt-5.6-luna",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
	)

	require.NoError(t, err, "decision=%+v", decision)
	require.NotNil(t, selection)
	require.Equal(t, ordinary.ID, selection.Account.ID)
	require.True(t, selection.Acquired)
	require.Nil(t, selection.WaitPlan)
	require.True(t, selection.preservesStickyBinding())
	require.Equal(t, []int64{sticky.ID, ordinary.ID}, acquiredIDs)
	require.False(t, decision.WarmPoolTried)
	require.Zero(t, decision.WarmPoolCandidateCount)
	require.Equal(t, sticky.ID, gatewayCache.sessionBindings["openai:"+sessionHash])
	releaseOpenAIAccountSelection(selection)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickySwitchAccountFallsBackFromBusyWarmToOrdinaryWithoutRetryingWarm(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(615133)
	sessionHash := "sticky-switch-warm-to-ordinary"
	group := &Group{ID: groupID, Name: "Sticky Switch Warm To Ordinary", Platform: PlatformOpenAI}
	sticky := Account{ID: 615133, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Groups: []*Group{group}, Credentials: openAITestOAuthRefreshCredentials()}
	warmBusy := Account{ID: 615134, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Groups: []*Group{group}, Credentials: openAITestOAuthRefreshCredentials()}
	ordinary := Account{ID: 615135, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 1, GroupIDs: []int64{groupID}, Groups: []*Group{group}, Credentials: openAITestOAuthRefreshCredentials()}
	acquiredIDs := make([]int64, 0, 4)
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.OpenAIWS.LBTopK = 1
	cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = OpenAIStickySessionNoSlotActionSwitchAccount
	gatewayCache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + sessionHash: sticky.ID}}
	svc := newOpenAIWarmPoolTestService(cfg, []Account{sticky, warmBusy, ordinary}, schedulerTestConcurrencyCache{
		acquiredIDs: &acquiredIDs,
		acquireResultSeq: map[int64][]bool{
			sticky.ID:   {false},
			warmBusy.ID: {false, false, true},
			ordinary.ID: {true},
		},
		loadMap: map[int64]*AccountLoadInfo{
			sticky.ID:   {AccountID: sticky.ID, CurrentConcurrency: 1, LoadRate: 100},
			warmBusy.ID: {AccountID: warmBusy.ID, LoadRate: 0},
			ordinary.ID: {AccountID: ordinary.ID, LoadRate: 10},
		},
	})
	svc.cache = gatewayCache
	svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
	pool := svc.getOpenAIWarmPool()
	t.Cleanup(pool.Stop)
	waitForStartupBootstrapToSettle(t, pool)
	clearWarmPoolReadyStates(pool, []Account{sticky, warmBusy, ordinary})
	now := time.Now()
	pool.accountState(warmBusy.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
	require.True(t, pool.bucketState(groupID).promote(warmBusy.ID, now, pool.config().BucketEntryTTL))

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&groupID,
		"",
		sessionHash,
		"gpt-5.6-luna",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
	)

	require.NoError(t, err, "decision=%+v acquired=%v", decision, acquiredIDs)
	require.NotNil(t, selection)
	require.Equal(t, ordinary.ID, selection.Account.ID)
	require.True(t, selection.Acquired)
	require.True(t, selection.preservesStickyBinding())
	require.True(t, decision.WarmPoolTried)
	require.Equal(t, 1, decision.WarmPoolCandidateCount)
	require.Equal(t, 2, countInt64Value(acquiredIDs, warmBusy.ID), "warm ready candidate may be retried only by its own fresh-load pass")
	require.Equal(t, 1, countInt64Value(acquiredIDs, ordinary.ID))
	require.Equal(t, ordinary.ID, acquiredIDs[len(acquiredIDs)-1])
	require.Equal(t, sticky.ID, gatewayCache.sessionBindings["openai:"+sessionHash])
	releaseOpenAIAccountSelection(selection)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_PreviousResponseDisablesSessionStickyWarmSwitchAccount(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(615141)
	sessionHash := "sticky-previous-response"
	group := &Group{ID: groupID, Name: "Previous Response Sticky", Platform: PlatformOpenAI}
	sticky := Account{
		ID:          615141,
		Name:        "sticky-full",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Groups:      []*Group{group},
		Credentials: map[string]any{"refresh_token": "sticky-token"},
	}
	fallback := Account{
		ID:          615142,
		Name:        "warm-ready",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Groups:      []*Group{group},
		Credentials: map[string]any{"refresh_token": "fallback-token"},
	}
	acquiredIDs := make([]int64, 0, 2)
	concurrencyCache := schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{sticky.ID: false, fallback.ID: true},
		acquiredIDs:    &acquiredIDs,
		loadMap: map[int64]*AccountLoadInfo{
			sticky.ID:   {AccountID: sticky.ID, CurrentConcurrency: 1, LoadRate: 100},
			fallback.ID: {AccountID: fallback.ID, LoadRate: 0},
		},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = OpenAIStickySessionNoSlotActionSwitchAccount
	cfg.Gateway.Scheduling.StickySessionWaitTimeout = 11 * time.Second
	cfg.Gateway.Scheduling.StickySessionMaxWaiting = 23
	gatewayCache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + sessionHash: sticky.ID}}
	svc := newOpenAIWarmPoolTestService(cfg, []Account{sticky, fallback}, concurrencyCache)
	svc.cache = gatewayCache
	svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	now := time.Now()
	pool.accountState(fallback.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
	require.True(t, pool.bucketState(groupID).promote(fallback.ID, now, pool.config().BucketEntryTTL))

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&groupID,
		"resp_missing_owner",
		sessionHash,
		"gpt-5.6-luna",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
	)

	require.NoError(t, err, "decision=%+v", decision)
	require.NotNil(t, selection)
	require.Equal(t, sticky.ID, selection.Account.ID)
	require.False(t, selection.Acquired)
	require.NotNil(t, selection.WaitPlan)
	require.Equal(t, sticky.ID, selection.WaitPlan.AccountID)
	require.Equal(t, 11*time.Second, selection.WaitPlan.Timeout)
	require.Equal(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
	require.False(t, decision.WarmPoolTried)
	require.Equal(t, []int64{sticky.ID}, acquiredIDs)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickyFullKeepsOriginalWaitPlanWhenWarmCandidatesBusy(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61515)
	sessionHash := "sticky-warm-all-busy"
	group := &Group{ID: groupID, Name: "Sticky SwitchAccount Busy", Platform: PlatformOpenAI}
	sticky := Account{
		ID:          61515,
		Name:        "sticky-full",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 2,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Groups:      []*Group{group},
		Credentials: map[string]any{"refresh_token": "sticky-full-token"},
	}
	warmBusy := Account{
		ID:          61516,
		Name:        "warm-busy",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 3,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Groups:      []*Group{group},
		Credentials: map[string]any{"refresh_token": "warm-busy-token"},
	}
	acquiredIDs := make([]int64, 0, 2)
	cache := schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{sticky.ID: false, warmBusy.ID: false},
		acquiredIDs:    &acquiredIDs,
		waitCounts:     map[int64]int{sticky.ID: 23},
		loadMap: map[int64]*AccountLoadInfo{
			sticky.ID:   {AccountID: sticky.ID, CurrentConcurrency: 2, LoadRate: 100},
			warmBusy.ID: {AccountID: warmBusy.ID, LoadRate: 0},
		},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = OpenAIStickySessionNoSlotActionSwitchAccount
	cfg.Gateway.OpenAIScheduler.StickyEscapeEnabled = true
	cfg.Gateway.Scheduling.StickySessionWaitTimeout = 17 * time.Second
	cfg.Gateway.Scheduling.StickySessionMaxWaiting = 23
	gatewayCache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + sessionHash: sticky.ID}}
	svc := newOpenAIWarmPoolTestService(cfg, []Account{sticky, warmBusy}, cache)
	svc.cache = gatewayCache
	svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	now := time.Now()
	pool.accountState(warmBusy.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
	require.True(t, pool.bucketState(groupID).promote(warmBusy.ID, now, pool.config().BucketEntryTTL))

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&groupID,
		"",
		sessionHash,
		"gpt-5.6-luna",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
	)

	require.NoError(t, err, "decision=%+v", decision)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, sticky.ID, selection.Account.ID)
	require.False(t, selection.Acquired)
	require.NotNil(t, selection.WaitPlan)
	require.Equal(t, sticky.ID, selection.WaitPlan.AccountID)
	require.Equal(t, sticky.Concurrency, selection.WaitPlan.MaxConcurrency)
	require.Equal(t, 17*time.Second, selection.WaitPlan.Timeout)
	require.Equal(t, 23, selection.WaitPlan.MaxWaiting)
	require.False(t, selection.preservesStickyBinding())
	require.Equal(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
	require.True(t, decision.StickySessionHit)
	require.GreaterOrEqual(t, len(acquiredIDs), 2)
	require.Equal(t, sticky.ID, acquiredIDs[0])
	for _, accountID := range acquiredIDs[1:] {
		require.Equal(t, warmBusy.ID, accountID)
	}
	require.Equal(t, sticky.ID, gatewayCache.sessionBindings["openai:"+sessionHash])
}

type stickyNoSlotSwitchTestFixture struct {
	svc          *OpenAIGatewayService
	sticky       Account
	warm         []Account
	groupID      int64
	sessionHash  string
	gatewayCache *schedulerTestGatewayCache
	pool         *openAIAccountWarmPoolService
}

func newStickyNoSlotSwitchTestFixture(t *testing.T, groupID int64, warm []Account, concurrencyCache ConcurrencyCache) stickyNoSlotSwitchTestFixture {
	t.Helper()
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	group := &Group{ID: groupID, Name: "Sticky SwitchAccount Regression", Platform: PlatformOpenAI}
	sticky := Account{
		ID:          groupID,
		Name:        "sticky-full",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Groups:      []*Group{group},
		Credentials: map[string]any{"refresh_token": "sticky-full-token"},
	}
	for i := range warm {
		if warm[i].Name == "" {
			warm[i].Name = fmt.Sprintf("warm-%d", warm[i].ID)
		}
		if warm[i].Platform == "" {
			warm[i].Platform = PlatformOpenAI
		}
		if warm[i].Type == "" {
			warm[i].Type = AccountTypeOAuth
		}
		if warm[i].Status == "" {
			warm[i].Status = StatusActive
		}
		warm[i].Schedulable = true
		if warm[i].Concurrency <= 0 {
			warm[i].Concurrency = 1
		}
		warm[i].GroupIDs = []int64{groupID}
		warm[i].Groups = []*Group{group}
		if warm[i].Proxy != nil && warm[i].Proxy.IsPool() && !warm[i].Proxy.PoolCandidateEnabledSet {
			warm[i].Proxy.PoolCandidateEnabled = false
			warm[i].Proxy.PoolCandidateEnabledSet = true
		}
		if warm[i].Platform == PlatformOpenAI && warm[i].Credentials == nil {
			warm[i].Credentials = map[string]any{"refresh_token": fmt.Sprintf("warm-token-%d", warm[i].ID)}
		}
	}
	accounts := append([]Account{sticky}, warm...)
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = OpenAIStickySessionNoSlotActionSwitchAccount
	cfg.Gateway.OpenAIWS.LBTopK = len(warm)
	cfg.Gateway.Scheduling.StickySessionWaitTimeout = 19 * time.Second
	cfg.Gateway.Scheduling.StickySessionMaxWaiting = 29
	sessionHash := fmt.Sprintf("sticky-fallback-regression-%d", groupID)
	gatewayCache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + sessionHash: sticky.ID}}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, concurrencyCache)
	svc.cache = gatewayCache
	svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
	pool := svc.getOpenAIWarmPool()
	t.Cleanup(pool.Stop)
	now := time.Now()
	for i := range warm {
		pool.accountState(warm[i].ID).finishSuccess(now, pool.config().GlobalEntryTTL)
		require.True(t, pool.bucketState(groupID).promote(warm[i].ID, now, pool.config().BucketEntryTTL))
	}
	return stickyNoSlotSwitchTestFixture{
		svc:          svc,
		sticky:       sticky,
		warm:         warm,
		groupID:      groupID,
		sessionHash:  sessionHash,
		gatewayCache: gatewayCache,
		pool:         pool,
	}
}

func (f stickyNoSlotSwitchTestFixture) selectAccount(ctx context.Context, model string) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	return f.svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&f.groupID,
		"",
		f.sessionHash,
		model,
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
	)
}

func TestOpenAIAccountScheduler_StickySwitchAccountSessionOrder(t *testing.T) {
	old, recent := time.Unix(10, 0), time.Unix(20, 0)
	for _, tc := range []struct {
		mode string
		want []int64
	}{
		{OpenAISchedulingSingleFirst, []int64{61705, 61701, 61702, 61703, 61704}},
		{OpenAISchedulingLRU, []int64{61705, 61704, 61702, 61703, 61701}},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			accounts := []Account{
				{ID: 61703, Priority: 1, LastUsedAt: &old},
				{ID: 61701, Priority: 1, LastUsedAt: &recent},
				{ID: 61704, Priority: 1},
				{ID: 61705, Priority: 0, LastUsedAt: &recent},
				{ID: 61702, Priority: 1, LastUsedAt: &old},
			}
			var acquiredIDs []int64
			loads := map[int64]*AccountLoadInfo{}
			acquireResults := map[int64]bool{61700: false}
			for i, id := range tc.want {
				// Score order is the reverse of session order, despite every
				// snapshot reporting capacity. Atomic acquisition is independent.
				loads[id] = &AccountLoadInfo{AccountID: id, LoadRate: 80 - i*20}
				acquireResults[id] = i == len(tc.want)-1
			}
			fixture := newStickyNoSlotSwitchTestFixture(t, 61700, accounts, schedulerTestConcurrencyCache{
				loadMap: loads, acquireResults: acquireResults, acquiredIDs: &acquiredIDs,
			})
			fixture.svc.cfg.Gateway.OpenAIWS.AccountWarmPool.Enabled = false
			fixture.svc.cfg.Gateway.OpenAIWS.SchedulerScoreWeights = config.GatewayOpenAIWSSchedulerScoreWeights{Load: 1}
			scheduler := newDefaultOpenAIAccountScheduler(fixture.svc, nil)
			req := OpenAIAccountScheduleRequest{
				GroupID: &fixture.groupID, SessionHash: fixture.sessionHash, StickyAccountID: fixture.sticky.ID,
				RequestedModel: "gpt-5.6-luna", Platform: PlatformOpenAI, SessionSchedulingMode: tc.mode,
				LegacyLoadAwareness: true,
			}
			selection, decision, err := scheduler.Select(context.Background(), req)
			require.NoError(t, err, "decision=%+v", decision)
			require.NotNil(t, selection)
			defer releaseOpenAIAccountSelection(selection)
			require.Equal(t, append([]int64{fixture.sticky.ID}, tc.want...), acquiredIDs)
			require.True(t, selection.Acquired)
			require.Nil(t, selection.WaitPlan)
		})
	}
}

func TestOpenAIAccountScheduler_StickySwitchAccountOutsideTopK(t *testing.T) {
	for _, mode := range []string{OpenAISchedulingSingleFirst, OpenAISchedulingLRU} {
		for _, warmEnabled := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/warm=%t", mode, warmEnabled), func(t *testing.T) {
				var acquiredIDs []int64
				releases := map[int64]int{}
				fixture := newStickyNoSlotSwitchTestFixture(t, 61710, []Account{
					{ID: 61712, Priority: 1}, {ID: 61711, Priority: 0},
				}, schedulerTestConcurrencyCache{
					acquireResults: map[int64]bool{61710: false, 61711: false, 61712: true},
					acquiredIDs:    &acquiredIDs, releaseCounts: releases,
					loadMap: map[int64]*AccountLoadInfo{
						61711: {AccountID: 61711, LoadRate: 0},
						61712: {AccountID: 61712, LoadRate: 50},
					},
				})
				fixture.svc.cfg.Gateway.OpenAIWS.AccountWarmPool.Enabled = warmEnabled
				fixture.svc.cfg.Gateway.OpenAIWS.LBTopK = 1
				fixture.svc.cfg.Gateway.OpenAIWS.SchedulerScoreWeights = config.GatewayOpenAIWSSchedulerScoreWeights{Load: 1}
				scheduler := newDefaultOpenAIAccountScheduler(fixture.svc, nil)
				selection, decision, err := scheduler.Select(context.Background(), OpenAIAccountScheduleRequest{
					GroupID: &fixture.groupID, SessionHash: fixture.sessionHash, StickyAccountID: fixture.sticky.ID,
					RequestedModel: "gpt-5.6-luna", Platform: PlatformOpenAI, SessionSchedulingMode: mode,
				})
				require.NoError(t, err, "decision=%+v", decision)
				require.NotNil(t, selection)
				defer releaseOpenAIAccountSelection(selection)
				require.True(t, selection.Acquired, "must not wait on A when a candidate outside score TopK has a slot")
				require.Equal(t, int64(61712), selection.Account.ID)
				require.Nil(t, selection.WaitPlan)
				require.Equal(t, []int64{61710, 61711, 61712}, acquiredIDs)
				require.Equal(t, warmEnabled, decision.WarmPoolTried)
				require.True(t, selection.preservesStickyBinding())
				require.Equal(t, fixture.sticky.ID, fixture.gatewayCache.sessionBindings["openai:"+fixture.sessionHash])
				releaseOpenAIAccountSelection(selection)
				require.Equal(t, map[int64]int{61712: 1}, releases)
			})
		}
	}
}

func TestOpenAIAccountScheduler_StickySwitchAccountFreshPreservesRequestAndBinding(t *testing.T) {
	for _, mode := range []string{OpenAISchedulingSingleFirst, OpenAISchedulingLRU} {
		t.Run(mode, func(t *testing.T) {
			var acquiredIDs []int64
			loadCalls := 0
			releases := map[int64]int{}
			fixture := newStickyNoSlotSwitchTestFixture(t, 61720, []Account{
				{ID: 61722, Priority: 1}, {ID: 61721, Priority: 0}, {ID: 61723, Priority: -1},
			}, schedulerTestConcurrencyCache{
				acquireResultSeq: map[int64][]bool{61720: {false, true}, 61721: {false, true}},
				acquireResults:   map[int64]bool{61722: false}, acquiredIDs: &acquiredIDs,
				releaseCounts: releases, loadBatchCalls: &loadCalls,
				loadMap: map[int64]*AccountLoadInfo{
					61721: {AccountID: 61721, LoadRate: 50},
					61722: {AccountID: 61722, LoadRate: 0},
				},
			})
			fixture.svc.cfg.Gateway.OpenAIWS.AccountWarmPool.Enabled = false
			fixture.svc.cfg.Gateway.OpenAIWS.LBTopK = 1
			fixture.svc.cfg.Gateway.OpenAIWS.SchedulerScoreWeights = config.GatewayOpenAIWSSchedulerScoreWeights{Load: 1}
			scheduler := newDefaultOpenAIAccountScheduler(fixture.svc, nil)
			req := OpenAIAccountScheduleRequest{
				GroupID: &fixture.groupID, SessionHash: fixture.sessionHash, StickyAccountID: fixture.sticky.ID,
				StickyPreviousAccountID: 61722, ExcludedIDs: map[int64]struct{}{61723: {}},
				RequestedModel: "gpt-5.6-luna", Platform: PlatformOpenAI, SessionSchedulingMode: mode,
				RequiredTransport: OpenAIUpstreamTransportAny, RequiredCapability: OpenAIEndpointCapabilityResponses,
				PreviousResponseCanMove: true, LegacyLoadAwareness: true,
			}
			original := req
			original.ExcludedIDs = map[int64]struct{}{61723: {}}
			selection, decision, err := scheduler.Select(context.Background(), req)
			require.NoError(t, err, "decision=%+v", decision)
			require.NotNil(t, selection)
			defer releaseOpenAIAccountSelection(selection)
			require.True(t, selection.Acquired)
			require.Nil(t, selection.WaitPlan)
			require.Equal(t, int64(61721), selection.Account.ID)
			require.Equal(t, []int64{61720, 61721, 61722, 61721}, acquiredIDs)
			require.Equal(t, 2, loadCalls, "second pass must refresh load without retrying the excluded sticky account")
			require.Equal(t, original, req, "local affinity cleanup must not mutate any caller fields or its exclusion map")
			selectionCtx := ContextWithSelectionProfitGate(context.Background(), selection)
			require.NoError(t, fixture.svc.BindStickySessionAfterProfitAdmission(selectionCtx, &fixture.groupID, fixture.sessionHash, selection.Account.ID))
			require.Equal(t, fixture.sticky.ID, fixture.gatewayCache.sessionBindings["openai:"+fixture.sessionHash])
			require.Empty(t, fixture.gatewayCache.setSessionCalls)
			require.Empty(t, fixture.gatewayCache.deletedSessions)
			releaseOpenAIAccountSelection(selection)
			// A recovers; resolve the persistent binding again rather than forcing its ID.
			req.StickyAccountID = 0
			req.StickyPreviousAccountID = 0
			selection, decision, err = scheduler.Select(context.Background(), req)
			require.NoError(t, err)
			require.NotNil(t, selection)
			defer releaseOpenAIAccountSelection(selection)
			require.True(t, selection.Acquired)
			require.Equal(t, fixture.sticky.ID, selection.Account.ID)
			require.Equal(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
			releaseOpenAIAccountSelection(selection)
			require.Equal(t, map[int64]int{61720: 1, 61721: 1}, releases)
		})
	}
}

func TestOpenAIAccountScheduler_StickySwitchAccountWarmLayerOrder(t *testing.T) {
	for _, mode := range []string{OpenAISchedulingSingleFirst, OpenAISchedulingLRU} {
		for _, warmAvailable := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/warmAvailable=%t", mode, warmAvailable), func(t *testing.T) {
				var acquiredIDs []int64
				fixture := newStickyNoSlotSwitchTestFixture(t, 61750, []Account{
					{ID: 61752, Priority: 3}, {ID: 61751, Priority: 2},
					{ID: 61754, Priority: 1}, {ID: 61753, Priority: 0},
				}, schedulerTestConcurrencyCache{
					acquireResults: map[int64]bool{61750: false, 61751: false, 61752: warmAvailable, 61753: false, 61754: true},
					acquiredIDs:    &acquiredIDs,
					loadMap: map[int64]*AccountLoadInfo{
						61751: {AccountID: 61751, LoadRate: 50}, 61752: {AccountID: 61752, LoadRate: 0},
						61753: {AccountID: 61753, LoadRate: 50}, 61754: {AccountID: 61754, LoadRate: 0},
					},
				})
				fixture.svc.cfg.Gateway.OpenAIWS.SchedulerScoreWeights = config.GatewayOpenAIWSSchedulerScoreWeights{Load: 1}
				waitForStartupBootstrapToSettle(t, fixture.pool)
				clearWarmPoolReadyStates(fixture.pool, fixture.warm)
				now := time.Now()
				for _, id := range []int64{61751, 61752} {
					fixture.pool.accountState(id).finishSuccess(now, fixture.pool.config().GlobalEntryTTL)
				}
				scheduler := newDefaultOpenAIAccountScheduler(fixture.svc, nil)
				selection, decision, err := scheduler.Select(context.Background(), OpenAIAccountScheduleRequest{
					GroupID: &fixture.groupID, SessionHash: fixture.sessionHash, StickyAccountID: fixture.sticky.ID,
					RequestedModel: "gpt-5.6-luna", Platform: PlatformOpenAI, SessionSchedulingMode: mode, LegacyLoadAwareness: true,
				})
				require.NoError(t, err)
				require.NotNil(t, selection)
				defer releaseOpenAIAccountSelection(selection)
				require.True(t, selection.Acquired)
				require.Nil(t, selection.WaitPlan)
				require.True(t, decision.WarmPoolTried)
				require.Equal(t, 2, decision.WarmPoolCandidateCount)
				if warmAvailable {
					require.Equal(t, []int64{61750, 61751, 61752}, acquiredIDs, "warm layer must precede higher-priority ordinary accounts")
				} else {
					require.Equal(t, []int64{61750, 61751, 61752, 61751, 61752, 61753, 61754}, acquiredIDs,
						"fresh retries stay in warm; ordinary must retain its own order and never retry warm")
				}
			})
		}
	}
}

func TestOpenAIAccountScheduler_StickySwitchAccountPreservesStrategyLayers(t *testing.T) {
	for _, mode := range []string{OpenAISchedulingSingleFirst, OpenAISchedulingLRU, OpenAISchedulingSubscriptionPriority} {
		for _, compact := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/compact=%t", mode, compact), func(t *testing.T) {
				preferred := Account{ID: 61761, Priority: 5}
				regular := Account{ID: 61762, Priority: 0}
				if compact {
					preferred.Extra = map[string]any{"openai_compact_supported": true}
				} else {
					preferred.Credentials = map[string]any{"refresh_token": "subscription-token", "plan_type": "plus"}
				}
				fixture := newStickyNoSlotSwitchTestFixture(t, 61760, []Account{regular, preferred}, schedulerTestConcurrencyCache{})
				fixture.svc.cfg.Gateway.OpenAIWS.AccountWarmPool.Enabled = false
				scheduler := newDefaultOpenAIAccountScheduler(fixture.svc, nil).(*defaultOpenAIAccountScheduler)
				selection, err := scheduler.trySelectStickyNoSlotSwitchAccount(context.Background(), OpenAIAccountScheduleRequest{
					GroupID: &fixture.groupID, SessionHash: fixture.sessionHash, StickyAccountID: fixture.sticky.ID,
					RequestedModel: "gpt-5.6-luna", Platform: PlatformOpenAI, SessionSchedulingMode: mode,
					SubscriptionPriority: !compact, RequireCompact: compact,
				}, fixture.sticky.ID)
				require.NoError(t, err)
				require.NotNil(t, selection)
				defer releaseOpenAIAccountSelection(selection)
				require.True(t, selection.Acquired)
				require.Equal(t, preferred.ID, selection.Account.ID, "subscription/compact supported layer must precede global Priority")
			})
		}
	}
}

func TestOpenAIAccountScheduler_StickySwitchAccountOtherModesKeepTopK(t *testing.T) {
	for _, mode := range []string{OpenAISchedulingDefault, OpenAISchedulingLoadBalance} {
		for _, legacy := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/legacy=%t", mode, legacy), func(t *testing.T) {
				var acquiredIDs []int64
				fixture := newStickyNoSlotSwitchTestFixture(t, 61770, []Account{{ID: 61771}, {ID: 61772, Priority: 1}}, schedulerTestConcurrencyCache{
					acquireResults: map[int64]bool{61770: false, 61771: false, 61772: true}, acquiredIDs: &acquiredIDs,
					loadMap: map[int64]*AccountLoadInfo{61771: {AccountID: 61771}, 61772: {AccountID: 61772, LoadRate: 50}},
				})
				fixture.svc.cfg.Gateway.OpenAIWS.AccountWarmPool.Enabled = false
				fixture.svc.cfg.Gateway.OpenAIWS.LBTopK = 1
				fixture.svc.cfg.Gateway.OpenAIWS.SchedulerScoreWeights = config.GatewayOpenAIWSSchedulerScoreWeights{Load: 1}
				scheduler := newDefaultOpenAIAccountScheduler(fixture.svc, nil)
				selection, _, err := scheduler.Select(context.Background(), OpenAIAccountScheduleRequest{
					GroupID: &fixture.groupID, SessionHash: fixture.sessionHash, StickyAccountID: fixture.sticky.ID,
					RequestedModel: "gpt-5.6-luna", Platform: PlatformOpenAI, SessionSchedulingMode: mode, LegacyLoadAwareness: legacy,
				})
				require.NoError(t, err)
				require.NotNil(t, selection)
				require.False(t, selection.Acquired)
				require.NotNil(t, selection.WaitPlan)
				require.Equal(t, fixture.sticky.ID, selection.WaitPlan.AccountID)
				require.Equal(t, 19*time.Second, selection.WaitPlan.Timeout)
				require.Equal(t, 29, selection.WaitPlan.MaxWaiting)
				require.Equal(t, fixture.sticky.Concurrency, selection.WaitPlan.MaxConcurrency)
				require.Equal(t, []int64{61770, 61771, 61771}, acquiredIDs, "other modes retain TopK, including the fresh pass")
			})
		}
	}
}

func TestOpenAIAccountScheduler_StickySwitchAccountAffinityGuards(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configure func(*OpenAIAccountScheduleRequest)
	}{
		{"guardian", func(req *OpenAIAccountScheduleRequest) { req.GuardianParentAccountID = 61730 }},
		{"fixed_previous", func(req *OpenAIAccountScheduleRequest) { req.PreviousResponseID = "resp_fixed" }},
		{"movable_previous", func(req *OpenAIAccountScheduleRequest) {
			req.PreviousResponseID = "resp_movable"
			req.PreviousResponseCanMove = true
		}},
		{"weighted", func(req *OpenAIAccountScheduleRequest) { req.StickyWeighted = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var acquiredIDs []int64
			fixture := newStickyNoSlotSwitchTestFixture(t, 61730, []Account{{ID: 61731}}, schedulerTestConcurrencyCache{acquiredIDs: &acquiredIDs})
			scheduler := newDefaultOpenAIAccountScheduler(fixture.svc, nil).(*defaultOpenAIAccountScheduler)
			req := OpenAIAccountScheduleRequest{
				GroupID: &fixture.groupID, SessionHash: fixture.sessionHash, StickyAccountID: fixture.sticky.ID,
				StickyPreviousAccountID: 61731, RequestedModel: "gpt-5.5", Platform: PlatformOpenAI,
				SessionSchedulingMode: OpenAISchedulingSingleFirst,
			}
			tc.configure(&req)
			original := req
			selection, _, _, err := scheduler.selectStickyAccountAfterNoSlot(context.Background(), req, &fixture.sticky, OpenAIStickySessionNoSlotActionSwitchAccount)
			require.NoError(t, err)
			require.NotNil(t, selection)
			require.False(t, selection.Acquired)
			require.NotNil(t, selection.WaitPlan)
			require.Equal(t, fixture.sticky.ID, selection.WaitPlan.AccountID)
			require.Equal(t, 1, selection.WaitPlan.MaxConcurrency)
			require.Equal(t, 19*time.Second, selection.WaitPlan.Timeout)
			require.Equal(t, 29, selection.WaitPlan.MaxWaiting)
			require.Empty(t, acquiredIDs, "protected affinity must not probe an alternate account")
			require.Equal(t, original, req)
			require.Equal(t, fixture.sticky.ID, fixture.gatewayCache.sessionBindings["openai:"+fixture.sessionHash])
		})
	}
}

func TestOpenAIAccountScheduler_StickySwitchAccountSkipsDBRejectedCandidate(t *testing.T) {
	var acquiredIDs []int64
	releases := map[int64]int{}
	fixture := newStickyNoSlotSwitchTestFixture(t, 61740, []Account{{ID: 61742, Priority: 1}, {ID: 61741}}, schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{61740: false}, acquiredIDs: &acquiredIDs, releaseCounts: releases,
	})
	fixture.svc.cfg.Gateway.OpenAIWS.AccountWarmPool.Enabled = false
	fixture.svc.accountRepo = schedulerGetByIDErrorByIDRepo{
		schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: append([]Account{fixture.sticky}, fixture.warm...)},
		errs:                           map[int64]error{61741: ErrAccountNotFound},
	}
	scheduler := newDefaultOpenAIAccountScheduler(fixture.svc, nil)
	selection, _, err := scheduler.Select(context.Background(), OpenAIAccountScheduleRequest{
		GroupID: &fixture.groupID, SessionHash: fixture.sessionHash, StickyAccountID: fixture.sticky.ID,
		RequestedModel: "gpt-5.6-luna", Platform: PlatformOpenAI, SessionSchedulingMode: OpenAISchedulingSingleFirst,
	})
	require.NoError(t, err)
	require.NotNil(t, selection)
	defer releaseOpenAIAccountSelection(selection)
	require.True(t, selection.Acquired)
	require.Nil(t, selection.WaitPlan)
	require.Equal(t, int64(61742), selection.Account.ID)
	require.Equal(t, []int64{61740, 61741, 61742}, acquiredIDs)
	require.Equal(t, 1, releases[61741], "DB-rejected candidate must release its slot")
	releaseOpenAIAccountSelection(selection)
	require.Equal(t, map[int64]int{61741: 1, 61742: 1}, releases)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickySwitchAccountPropagatesLoadBackendError(t *testing.T) {
	loadErr := errors.New("redis load batch unavailable")
	warm := Account{ID: 61602}
	fixture := newStickyNoSlotSwitchTestFixture(t, 61601, []Account{warm}, schedulerTestConcurrencyCache{
		loadBatchErr:   loadErr,
		acquireResults: map[int64]bool{61601: false, warm.ID: true},
	})

	selection, decision, err := fixture.selectAccount(context.Background(), "gpt-5.6-luna")

	require.ErrorIs(t, err, loadErr)
	require.Nil(t, selection)
	require.Equal(t, openAIAccountScheduleLayerSessionSticky, decision.Layer)
	require.Equal(t, fixture.sticky.ID, fixture.gatewayCache.sessionBindings["openai:"+fixture.sessionHash])
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickySwitchAccountPropagatesCanceledContext(t *testing.T) {
	warm := Account{ID: 61607}
	fixture := newStickyNoSlotSwitchTestFixture(t, 61606, []Account{warm}, schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{61606: false, warm.ID: false},
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	selection, _, err := fixture.selectAccount(ctx, "gpt-5.6-luna")

	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, selection)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickySwitchAccountPropagatesFinalDBError(t *testing.T) {
	dbErr := errors.New("account database unavailable")
	warm := Account{ID: 61612}
	releaseCounts := map[int64]int{}
	fixture := newStickyNoSlotSwitchTestFixture(t, 61611, []Account{warm}, schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{61611: false, warm.ID: true},
		releaseCounts:  releaseCounts,
	})
	fixture.svc.accountRepo = schedulerGetByIDErrorByIDRepo{
		schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: append([]Account{fixture.sticky}, fixture.warm...)},
		errs:                           map[int64]error{warm.ID: dbErr},
	}

	selection, _, err := fixture.selectAccount(context.Background(), "gpt-5.6-luna")

	require.ErrorIs(t, err, dbErr)
	require.Nil(t, selection)
	require.Equal(t, 1, releaseCounts[warm.ID], "failed final DB recheck must release the warm account slot")
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickySwitchAccountSkipsExhaustedProxyCandidate(t *testing.T) {
	proxyWarm := Account{
		ID:       61622,
		Priority: 0,
		Proxy: &Proxy{
			ID:           71622,
			Protocol:     ProxyProtocolPool,
			PoolStrategy: PoolStrategyStickyAccount,
		},
	}
	fallbackWarm := Account{ID: 61623, Priority: 1}
	releaseCounts := map[int64]int{}
	fixture := newStickyNoSlotSwitchTestFixture(t, 61621, []Account{proxyWarm, fallbackWarm}, schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{61621: false, proxyWarm.ID: true, fallbackWarm.ID: true},
		releaseCounts:  releaseCounts,
		loadMap: map[int64]*AccountLoadInfo{
			proxyWarm.ID:    {AccountID: proxyWarm.ID, LoadRate: 0},
			fallbackWarm.ID: {AccountID: fallbackWarm.ID, LoadRate: 0},
		},
	})
	resolver := NewProxyResolverWithAssignmentCache(&proxyResolverMemberRepoStub{}, nil, newAdminAccountProxyPoolCache())
	fixture.svc.proxyResolver = resolver
	t.Cleanup(resolver.Stop)

	// Try the higher-priority exhausted proxy before the fallback, independent of model-seeded sampling.
	scheduler := newDefaultOpenAIAccountScheduler(fixture.svc, nil)
	selection, decision, err := scheduler.Select(context.Background(), OpenAIAccountScheduleRequest{
		GroupID: &fixture.groupID, SessionHash: fixture.sessionHash, StickyAccountID: fixture.sticky.ID,
		RequestedModel: "gpt-5.6-luna", Platform: PlatformOpenAI, SessionSchedulingMode: OpenAISchedulingSingleFirst,
		LegacyLoadAwareness: true,
	})

	require.NoError(t, err, "decision=%+v", decision)
	require.NotNil(t, selection)
	require.Equal(t, fallbackWarm.ID, selection.Account.ID)
	require.True(t, selection.Acquired)
	require.Equal(t, 1, releaseCounts[proxyWarm.ID], "proxy-exhausted candidate must release its account slot")
	releaseOpenAIAccountSelection(selection)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickySwitchAccountKeepsWaitPlanWhenAllProxyCandidatesExhausted(t *testing.T) {
	proxyWarm := Account{
		ID: 61627,
		Proxy: &Proxy{
			ID:           71627,
			Protocol:     ProxyProtocolPool,
			PoolStrategy: PoolStrategyStickyAccount,
		},
	}
	releaseCounts := map[int64]int{}
	fixture := newStickyNoSlotSwitchTestFixture(t, 61626, []Account{proxyWarm}, schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{61626: false, proxyWarm.ID: true},
		releaseCounts:  releaseCounts,
	})
	resolver := NewProxyResolverWithAssignmentCache(&proxyResolverMemberRepoStub{}, nil, newAdminAccountProxyPoolCache())
	fixture.svc.proxyResolver = resolver
	t.Cleanup(resolver.Stop)

	selection, decision, err := fixture.selectAccount(context.Background(), "gpt-5.6-luna")

	require.NoError(t, err, "decision=%+v", decision)
	require.NotNil(t, selection)
	require.Equal(t, fixture.sticky.ID, selection.Account.ID)
	require.False(t, selection.Acquired)
	require.NotNil(t, selection.WaitPlan)
	require.Equal(t, fixture.sticky.ID, selection.WaitPlan.AccountID)
	require.Equal(t, 19*time.Second, selection.WaitPlan.Timeout)
	require.GreaterOrEqual(t, releaseCounts[proxyWarm.ID], 1)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickySwitchAccountPropagatesProxyInfrastructureError(t *testing.T) {
	proxyErr := errors.New("proxy pool repository unavailable")
	proxyWarm := Account{
		ID: 61632,
		Proxy: &Proxy{
			ID:           71632,
			Protocol:     ProxyProtocolPool,
			PoolStrategy: PoolStrategyStickyAccount,
		},
	}
	fixture := newStickyNoSlotSwitchTestFixture(t, 61631, []Account{proxyWarm}, schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{61631: false, proxyWarm.ID: true},
	})
	resolver := NewProxyResolverWithAssignmentCache(&proxyResolverMemberRepoStub{err: proxyErr}, nil, newAdminAccountProxyPoolCache())
	fixture.svc.proxyResolver = resolver
	t.Cleanup(resolver.Stop)

	selection, _, err := fixture.selectAccount(context.Background(), "gpt-5.6-luna")

	require.ErrorIs(t, err, proxyErr)
	require.Nil(t, selection)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_ExplicitKiroPropagatesInfrastructureErrors(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configure func(*stickyNoSlotSwitchTestFixture, *fakeKiroAccountFlowStore, error)
	}{
		{
			name: "settings",
			configure: func(f *stickyNoSlotSwitchTestFixture, _ *fakeKiroAccountFlowStore, wantErr error) {
				f.svc.settingService = NewSettingService(&kiroFlowSettingErrorRepoStub{err: wantErr}, f.svc.cfg)
			},
		},
		{
			name: "store",
			configure: func(_ *stickyNoSlotSwitchTestFixture, store *fakeKiroAccountFlowStore, wantErr error) {
				store.queueLengthErr = wantErr
			},
		},
		{
			name: "concurrency_backend",
			configure: func(f *stickyNoSlotSwitchTestFixture, _ *fakeKiroAccountFlowStore, wantErr error) {
				f.svc.concurrencyService = NewConcurrencyService(schedulerTestConcurrencyCache{
					acquireResults: map[int64]bool{f.sticky.ID: false},
					acquireErrs:    map[int64]error{f.warm[0].ID: wantErr},
				})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kiro := Account{ID: 61642, Platform: PlatformKiro}
			fixture := newStickyNoSlotSwitchTestFixture(t, 61641, []Account{kiro}, schedulerTestConcurrencyCache{
				acquireResults: map[int64]bool{61641: false, kiro.ID: true},
			})
			store := newFakeKiroAccountFlowStore()
			fixture.svc.settingService = NewSettingService(&kiroFlowSettingRepoStub{}, fixture.svc.cfg)
			fixture.svc.kiroAccountFlowLimiter = testKiroFlowLimiter(store, fixture.svc.concurrencyService, defaultFlowOptions())
			wantErr := errors.New("kiro " + tc.name + " unavailable")
			tc.configure(&fixture, store, wantErr)
			if tc.name == "concurrency_backend" {
				fixture.svc.kiroAccountFlowLimiter = testKiroFlowLimiter(store, fixture.svc.concurrencyService, defaultFlowOptions())
			}

			selection, _, err := fixture.svc.SelectAccountWithSchedulerForEndpointOnPlatform(context.Background(), &fixture.groupID, "", "", "claude-sonnet-4.6", nil, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses, PlatformKiro)

			require.ErrorIs(t, err, wantErr)
			require.Nil(t, selection)
			_, enqueueCalls, positionCalls := store.queueCallCounts()
			require.Zero(t, enqueueCalls, "sticky fallback Kiro flow must never enqueue")
			require.Zero(t, positionCalls, "sticky fallback Kiro flow must never poll a queue")
		})
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_WarmPoolUsesRequestAwareEndpointCandidates(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61521)
	group := &Group{ID: groupID, Name: "Request Aware", Platform: PlatformOpenAI}
	account := Account{
		ID:          61521,
		Name:        "request-aware-warm",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Groups:      []*Group{group},
		Credentials: map[string]any{
			"refresh_token": "request-aware-refresh-token",
			"model_mapping": map[string]any{"gpt-5.6-luna": "gpt-5.6-luna"},
		},
		Extra: map[string]any{"openai_compact_supported": true},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.OpenAIWS.LBTopK = 1
	svc := newOpenAIWarmPoolTestService(cfg, []Account{account}, stubConcurrencyCache{acquireResults: map[int64]bool{account.ID: true}})
	svc.cache = &schedulerTestGatewayCache{}
	svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	now := time.Now()
	pool.accountState(account.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
	require.True(t, pool.bucketState(groupID).promote(account.ID, now, pool.config().BucketEntryTTL))

	for _, tc := range []struct {
		name       string
		capability OpenAIEndpointCapability
	}{
		{name: "chat", capability: OpenAIEndpointCapabilityChatCompletions},
		{name: "responses_native", capability: OpenAIEndpointCapabilityResponsesNative},
		{name: "compact", capability: OpenAIEndpointCapabilityResponsesCompact},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
				ctx,
				&groupID,
				"",
				"",
				"gpt-5.6-luna",
				nil,
				OpenAIUpstreamTransportAny,
				tc.capability,
			)

			require.NoError(t, err, "decision=%+v", decision)
			require.NotNil(t, selection)
			require.NotNil(t, selection.Account)
			require.Equal(t, account.ID, selection.Account.ID)
			require.True(t, decision.WarmPoolTried)
			require.Equal(t, 1, decision.WarmPoolCandidateCount)
			releaseOpenAIAccountSelection(selection)
		})
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_WarmPoolUsesRequestAwareRuntimeTopK(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	defer resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(615211)
	group := &Group{ID: groupID, Name: "Request Aware TopK", Platform: PlatformOpenAI}
	accounts := []Account{
		{
			ID:          615211,
			Name:        "bucket-ready",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Groups:      []*Group{group},
			Credentials: map[string]any{"refresh_token": "bucket-ready-token"},
		},
		{
			ID:          615212,
			Name:        "global-ready",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    1,
			GroupIDs:    []int64{groupID},
			Groups:      []*Group{group},
			Credentials: map[string]any{"refresh_token": "global-ready-token"},
		},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.OpenAIWS.LBTopK = 1
	concurrencyCache := schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{accounts[0].ID: true, accounts[1].ID: true},
		loadMap: map[int64]*AccountLoadInfo{
			accounts[0].ID: {AccountID: accounts[0].ID, LoadRate: 0},
			accounts[1].ID: {AccountID: accounts[1].ID, LoadRate: 0},
		},
	}
	svc := newOpenAIWarmPoolTestService(cfg, accounts, concurrencyCache)
	svc.cache = &schedulerTestGatewayCache{}
	svc.rateLimitService = &RateLimitService{settingService: NewSettingService(&openAIAdvancedSchedulerSettingRepoStub{values: map[string]string{
		openAIAdvancedSchedulerSettingKey:       "true",
		SettingKeyOpenAIAdvancedSchedulerLBTopK: "2",
	}}, cfg)}
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	now := time.Now()
	for i := range accounts {
		pool.accountState(accounts[i].ID).finishSuccess(now, pool.config().GlobalEntryTTL)
	}
	require.True(t, pool.bucketState(groupID).promote(accounts[0].ID, now, pool.config().BucketEntryTTL))

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.6-luna",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
	)

	require.NoError(t, err, "decision=%+v", decision)
	require.NotNil(t, selection)
	require.True(t, decision.WarmPoolTried)
	require.Equal(t, 2, decision.WarmPoolCandidateCount)
	require.Equal(t, 2, decision.TopK)
	require.ElementsMatch(t, []int64{accounts[0].ID, accounts[1].ID}, pool.bucketState(groupID).readyIDs())
	releaseOpenAIAccountSelection(selection)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_WarmPoolDoesNotReintroduceAccountsOutsideRequestCandidates(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61522)
	group := &Group{ID: groupID, Name: "Request Boundary", Platform: PlatformOpenAI}
	outside := Account{
		ID:          615221,
		Name:        "compact-incompatible-warm",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Groups:      []*Group{group},
		Credentials: map[string]any{
			"refresh_token": "outside-refresh-token",
			"model_mapping": map[string]any{"gpt-5.6-luna": "gpt-5.6-luna"},
		},
		Extra: map[string]any{"openai_compact_supported": false},
	}
	allowed := Account{
		ID:          615222,
		Name:        "compact-compatible-warm",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    100,
		GroupIDs:    []int64{groupID},
		Groups:      []*Group{group},
		Credentials: map[string]any{
			"refresh_token": "allowed-refresh-token",
			"model_mapping": map[string]any{"gpt-5.6-luna": "gpt-5.6-luna"},
		},
		Extra: map[string]any{"openai_compact_supported": true},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.OpenAIWS.LBTopK = 1
	svc := newOpenAIWarmPoolTestService(cfg, []Account{outside, allowed}, stubConcurrencyCache{
		acquireResults: map[int64]bool{outside.ID: true, allowed.ID: true},
		loadMap: map[int64]*AccountLoadInfo{
			outside.ID: {AccountID: outside.ID, LoadRate: 0},
			allowed.ID: {AccountID: allowed.ID, LoadRate: 100},
		},
	})
	svc.schedulerSnapshot = NewSchedulerSnapshotService(&openAISnapshotCacheStub{
		snapshotAccountsByCapability: map[AccountInterfaceCapability][]*Account{
			AccountInterfaceCapabilityOpenAICompact: {&allowed},
		},
	}, nil, svc.accountRepo, nil, cfg)
	svc.cache = &schedulerTestGatewayCache{}
	svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	now := time.Now()
	for _, account := range []Account{outside, allowed} {
		pool.accountState(account.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
		require.True(t, pool.bucketState(groupID).promote(account.ID, now, pool.config().BucketEntryTTL))
	}

	selection, decision, err := svc.SelectAccountWithSchedulerForEndpoint(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.6-luna",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponsesCompact,
	)

	require.NoError(t, err, "decision=%+v", decision)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, allowed.ID, selection.Account.ID)
	require.True(t, decision.WarmPoolTried)
	require.Equal(t, 1, decision.WarmPoolCandidateCount)
	releaseOpenAIAccountSelection(selection)
}

func TestOpenAIAccountScheduleRequestBypassesWarmPool(t *testing.T) {
	tests := []struct {
		name string
		req  OpenAIAccountScheduleRequest
		want bool
	}{
		{
			name: "ordinary request",
			req:  OpenAIAccountScheduleRequest{},
			want: false,
		},
		{
			name: "web backend",
			req:  OpenAIAccountScheduleRequest{RequireOpenAIWebBackendEnabled: true},
			want: true,
		},
		{
			name: "basic image capability",
			req:  OpenAIAccountScheduleRequest{RequiredImageCapability: OpenAIImagesCapabilityBasic},
			want: true,
		},
		{
			name: "images backend",
			req:  OpenAIAccountScheduleRequest{RequireOpenAIImagesBackendEnabled: true},
			want: true,
		},
		{
			name: "ignore rate limit for backend images",
			req:  OpenAIAccountScheduleRequest{IgnoreRateLimitForBackendImages: true},
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, shouldBypassOpenAIWarmPoolForRequest(tc.req))
		})
	}
}

func TestOpenAIGatewayService_SelectAccountWithSchedulerForImages_WarmPoolEnabledBypassesForFireFly(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(61031)
	group := &Group{ID: groupID, Name: "G61031", Platform: PlatformOpenAI}
	fireFly := Account{
		ID:          610311,
		Name:        "firefly-images",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Groups:      []*Group{group},
	}
	warmOAuth := Account{
		ID:          610312,
		Name:        "warm-oauth-images",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    100,
		GroupIDs:    []int64{groupID},
		Groups:      []*Group{group},
		Credentials: map[string]any{
			"access_token":  "warm-access-token",
			"refresh_token": "warm-refresh-token",
			"plan_type":     "plus",
			"model_mapping": map[string]any{"gpt-image-2": "gpt-image-2"},
		},
	}
	accounts := []Account{fireFly, warmOAuth}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Gateway.OpenAIWS.LBTopK = 1
	cfg.Gateway.OpenAIWS.AccountWarmPool.BucketSyncFillMin = 0
	svc := newOpenAIWarmPoolTestService(cfg, accounts, stubConcurrencyCache{})
	svc.cache = &schedulerTestGatewayCache{}
	svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
	svc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	pool := svc.getOpenAIWarmPool()
	defer pool.Stop()
	waitForStartupBootstrapToSettle(t, pool)
	clearWarmPoolReadyStates(pool, accounts)
	now := time.Now()
	pool.accountState(warmOAuth.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
	require.True(t, pool.bucketState(groupID).promote(warmOAuth.ID, now, pool.config().BucketEntryTTL))

	selection, decision, err := svc.SelectAccountWithSchedulerForImages(ctx, &groupID, "", "gpt-image-2", nil, OpenAIImagesCapabilityBasic)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, fireFly.ID, selection.Account.ID)
	require.False(t, decision.WarmPoolTried)
	require.Zero(t, decision.WarmPoolCandidateCount)
}

func int64PtrForTest(v int64) *int64 {
	return &v
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickyWeightedFallbackSkipsOutOfGroupStickyAccount(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(101081)
	otherGroupID := int64(101082)
	accounts := []Account{
		{
			ID:          38001,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    10,
			GroupIDs:    []int64{groupID},
		},
		{
			// 会话粘连绑定指向的账号已被移出请求分组（绑定 TTL 内账号改组的场景）。
			ID:          38002,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{otherGroupID},
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.LBTopK = 2
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 0.7
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 0.8
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 0.5
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.SessionSticky = 3
	cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{
		"openai:session_weighted_out_of_group": 38002,
	}}
	concurrencyCache := schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{38001: false, 38002: true},
	}
	staleSticky := accounts[1]
	staleSticky.GroupIDs = []int64{groupID}
	snapshotCache := &openAISnapshotCacheStub{
		snapshotAccounts: []*Account{&accounts[0]},
		accountsByID:     map[int64]*Account{staleSticky.ID: &staleSticky},
	}
	repo := schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: accounts}}
	svc := &OpenAIGatewayService{
		accountRepo:        repo,
		cache:              cache,
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true", "true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
		schedulerSnapshot:  NewSchedulerSnapshotService(snapshotCache, nil, repo, nil, cfg),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"session_weighted_out_of_group",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	// 组内唯一候选 38001 满并发：必须返回其等待计划，绝不能把请求泄漏到组外的粘连账号 38002。
	require.Equal(t, int64(38001), selection.Account.ID)
	require.False(t, selection.Acquired)
	require.NotNil(t, selection.WaitPlan)
	require.Equal(t, int64(38001), selection.WaitPlan.AccountID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
	// 失效的粘连绑定应被清理，避免后续请求反复走同一条泄漏路径。
	require.Positive(t, cache.deletedSessions["openai:session_weighted_out_of_group"])
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_StickyWeightedLookupErrorPropagatesAndKeepsBinding(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(101083)
	accounts := []Account{
		{
			ID:          38003,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    10,
			GroupIDs:    []int64{groupID},
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.LBTopK = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 0.7
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 0.8
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 0.5
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.SessionSticky = 3
	cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{
		"openai:session_weighted_lookup_error": 38003,
	}}
	lookupErr := errors.New("temporary snapshot lookup failure")
	svc := &OpenAIGatewayService{
		accountRepo: schedulerGetByIDErrorRepo{
			schedulerGroupAwareOpenAIAccountRepo: schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: accounts}},
			err:                                  lookupErr,
		},
		cache:              cache,
		cfg:                cfg,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true", "true"),
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"session_weighted_lookup_error",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		false,
	)

	require.Error(t, err, "decision=%+v", decision)
	require.ErrorIs(t, err, lookupErr)
	require.Nil(t, selection)
	require.Zero(t, cache.deletedSessions["openai:session_weighted_lookup_error"])
	require.Equal(t, int64(38003), cache.sessionBindings["openai:session_weighted_lookup_error"])
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_SubscriptionPriorityWaitsOnBusySubscriptionWhenRegularUnusable(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(101091)
	accounts := []Account{
		{
			// 订阅账号：支持 compact，但并发已满（busy-but-waitable）。
			ID:          38011,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"plan_type": "team"},
			Extra:       map[string]any{"openai_compact_supported": true},
		},
		{
			// 常规账号：明确不支持 compact，无法服务本次请求。
			ID:          38012,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    9,
			GroupIDs:    []int64{groupID},
			Extra:       map[string]any{"openai_compact_supported": false},
		},
	}
	concurrencyCache := schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{38011: false, 38012: true},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                newSchedulerTestSubscriptionPriorityConfig(),
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true", "", "true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
	}

	selection, decision, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"session_subscription_wait",
		"gpt-5.1",
		nil,
		OpenAIUpstreamTransportAny,
		true,
	)
	// 常规池无可用候选时，忙碌的订阅账号应产生等待计划，而不是直接返回 no available accounts。
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(38011), selection.Account.ID)
	require.False(t, selection.Acquired)
	require.NotNil(t, selection.WaitPlan)
	require.Equal(t, int64(38011), selection.WaitPlan.AccountID)
	require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_LegacyAccountModelRouteExcludesNonOwner(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(1010713)
	owner := Account{
		ID: 371031, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 10,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"model_mapping": map[string]any{"team-alias": "gpt-5.1"}},
		// WS transport must be resolvable for the websocket sub-case so the
		// ownership filter, not transport admission, is the behavior under test.
		Extra: map[string]any{"responses_websockets_v2_enabled": true},
	}
	nonOwner := Account{
		ID: 371032, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0,
		GroupIDs: []int64{groupID},
		Extra:    map[string]any{"responses_websockets_v2_enabled": true},
	}
	repo := schedulerTestOpenAIAccountRepo{accounts: []Account{owner, nonOwner}}
	ownership, err := (&GatewayService{accountRepo: repo}).resolveCompositeModelOwnership(ctx, groupID, "team-alias")
	require.NoError(t, err)
	require.Equal(t, CompositeModelOwnership{TargetPlatform: PlatformOpenAI, Matched: true}, ownership)
	ctx = WithCompositeRouteDecision(ctx, CompositeRouteDecision{
		Matched: true, Source: CompositeRouteSourceAccount, GroupID: groupID,
		PublicModel: "team-alias", TargetPlatform: ownership.TargetPlatform, UpstreamModel: "team-alias",
	})

	for _, tt := range []struct {
		name              string
		requiredTransport OpenAIUpstreamTransport
		sessionHash       string
		sessionBindings   map[string]int64
	}{
		{name: "initial filter excludes non owner", requiredTransport: OpenAIUpstreamTransportAny},
		{name: "initial filter excludes non owner for websocket transport", requiredTransport: OpenAIUpstreamTransportResponsesWebsocket},
		{name: "non owner sticky hit is rejected", requiredTransport: OpenAIUpstreamTransportAny, sessionHash: "non-owner", sessionBindings: map[string]int64{"openai:non-owner": nonOwner.ID}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Gateway.OpenAIWS.Enabled = true
			cfg.Gateway.OpenAIWS.APIKeyEnabled = true
			cfg.Gateway.OpenAIWS.ResponsesWebsockets = true
			svc := &OpenAIGatewayService{
				accountRepo:        repo,
				cache:              &schedulerTestGatewayCache{sessionBindings: tt.sessionBindings},
				cfg:                cfg,
				rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("false"),
				concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
			}
			require.Nil(t, svc.getOpenAIAccountScheduler(ctx), "test precondition: advanced scheduler disabled")

			selection, _, selectErr := svc.SelectAccountWithScheduler(
				ctx, &groupID, "", tt.sessionHash, "team-alias", nil, tt.requiredTransport, false,
			)
			require.NoError(t, selectErr)
			require.NotNil(t, selection)
			require.NotNil(t, selection.Account)
			require.Equal(t, owner.ID, selection.Account.ID)
			if selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
			}
		})
	}
}

func TestExcelSchedulerOwnSlotsAndPreservesStickyRoute(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		for _, sticky := range []bool{false, true} {
			for _, busy := range []bool{false, true} {
				t.Run(fmt.Sprintf("advanced=%t/sticky=%t/busy=%t", advanced, sticky, busy), func(t *testing.T) {
					parent, excel, _ := excelResourceAccounts()
					groupID := int64(91900)
					excel.GroupIDs = []int64{groupID}
					cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{}}
					if sticky {
						cache.sessionBindings["openai:excel-session"] = excel.ID
					}
					acquired, released := []int64{}, []int64{}
					concurrencyCache := schedulerTestConcurrencyCache{acquiredIDs: &acquired, releasedIDs: &released, acquireResults: map[int64]bool{excel.ID: !busy}, waitCounts: map[int64]int{excel.ID: 1}, loadMap: map[int64]*AccountLoadInfo{excel.ID: {AccountID: excel.ID}}}
					cfg := &config.Config{}
					cfg.Gateway.Scheduling.StickySessionMaxWaiting = 3
					cfg.Gateway.Scheduling.StickySessionWaitTimeout = time.Second
					cfg.Gateway.Scheduling.FallbackWaitTimeout = time.Second
					cfg.Gateway.Scheduling.FallbackMaxWaiting = 3
					svc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{*parent, *excel}}, cache: cache, cfg: cfg, concurrencyService: NewConcurrencyService(concurrencyCache)}
					svc.rateLimitService = newExcelTestRateLimiter(t, svc.accountRepo)
					if advanced {
						settingsLimiter := newOpenAIAdvancedSchedulerRateLimitService("true")
						svc.rateLimitService.settingService = settingsLimiter.settingService
					}
					selected, _, err := svc.SelectAccountWithScheduler(context.Background(), &groupID, "", "excel-session", "gpt-5.6-sol", nil, OpenAIUpstreamTransportAny, false)
					require.NoError(t, err)
					require.NotNil(t, selected)
					require.Equal(t, excel.ID, selected.Account.ID)
					if busy {
						require.False(t, selected.Acquired)
						require.NotNil(t, selected.WaitPlan)
						require.Equal(t, excel.ID, selected.WaitPlan.AccountID)
						require.Equal(t, excel.Concurrency, selected.WaitPlan.MaxConcurrency)
					} else {
						require.True(t, selected.Acquired)
						require.NotNil(t, selected.ReleaseFunc)
						selected.ReleaseFunc()
						require.Equal(t, []int64{excel.ID}, released)
					}
					require.NotEmpty(t, acquired)
					for _, id := range acquired {
						require.Equal(t, excel.ID, id)
					}
					if sticky || !busy {
						require.Equal(t, excel.ID, cache.sessionBindings["openai:excel-session"], "sticky binding must retain the Excel route")
					} else {
						require.Zero(t, cache.sessionBindings["openai:excel-session"], "new wait plans bind only after acquisition")
					}
				})
			}
		}
	}
}

// 用户的核心运营场景端到端:母账号被运维关闭(手动停调度 + status 非 active),
// Excel 影子仍被调度器选中并使用自身并发槽;母账号共用额度被 429 时影子随之退出。
func TestExcelSchedulerServesWhileParentOperationallyClosed(t *testing.T) {
	newService := func(parent, excel *Account, acquired *[]int64) *OpenAIGatewayService {
		concurrencyCache := schedulerTestConcurrencyCache{
			acquiredIDs:    acquired,
			releasedIDs:    &[]int64{},
			acquireResults: map[int64]bool{excel.ID: true},
			loadMap:        map[int64]*AccountLoadInfo{excel.ID: {AccountID: excel.ID}},
		}
		return &OpenAIGatewayService{
			rateLimitService:   newExcelTestRateLimiter(t, nil),
			accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{*parent, *excel}},
			cache:              &schedulerTestGatewayCache{sessionBindings: map[string]int64{}},
			cfg:                &config.Config{},
			concurrencyService: NewConcurrencyService(concurrencyCache),
		}
	}
	groupID := int64(91901)

	for _, tt := range []struct {
		name        string
		status      string
		schedulable bool
	}{
		{"manual pause", StatusActive, false},
		{"disabled", StatusDisabled, true},
		{"inactive", "inactive", true},
		{"disabled and manual pause", StatusDisabled, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parent, excel, _ := excelResourceAccounts()
			excel.GroupIDs = []int64{groupID}
			parent.Schedulable, parent.Status = tt.schedulable, tt.status
			acquired := []int64{}
			svc := newService(parent, excel, &acquired)
			selected, _, err := svc.SelectAccountWithScheduler(context.Background(), &groupID, "", "excel-closed-parent", "gpt-5.6-sol", nil, OpenAIUpstreamTransportAny, false)
			require.NoError(t, err)
			require.NotNil(t, selected)
			require.Equal(t, excel.ID, selected.Account.ID)
			require.True(t, selected.Acquired)
			require.Equal(t, []int64{excel.ID}, acquired, "slots belong to the selected route")
			require.NotNil(t, selected.ReleaseFunc)
			selected.ReleaseFunc()
		})
	}

	// A shadow's ordinary cooldown is independent of its disabled credential owner.
	limited, limitedExcel, _ := excelResourceAccounts()
	limitedExcel.GroupIDs = []int64{groupID}
	limited.Schedulable = false
	limited.Status = StatusDisabled
	future := time.Now().Add(time.Hour)
	limitedExcel.RateLimitResetAt = &future
	blockedAcquired := []int64{}
	limitedService := newService(limited, limitedExcel, &blockedAcquired)
	limitedService.rateLimitService = newExcelTestRateLimiter(t, limitedService.accountRepo)
	_, _, err := limitedService.SelectAccountWithScheduler(context.Background(), &groupID, "", "excel-closed-parent", "gpt-5.6-sol", nil, OpenAIUpstreamTransportAny, false)
	require.Error(t, err)
	require.Empty(t, blockedAcquired)

	// error 是共享上游故障,即使运维也关闭了母号,仍须以独立原因拒绝。
	delete(limited.Extra, modelRateLimitsKey)
	limitedExcel.RateLimitResetAt = nil
	limited.RateLimitResetAt = nil
	limited.Status = StatusError
	selected, _, err := newService(limited, limitedExcel, &blockedAcquired).
		SelectAccountWithScheduler(context.Background(), &groupID, "", "excel-error-parent", "gpt-5.6-sol", nil, OpenAIUpstreamTransportAny, false)
	require.Error(t, err)
	require.Nil(t, selected)
	require.Contains(t, err.Error(), openAIExcelParentStatusErrorReason)
	require.Empty(t, blockedAcquired)
}

func TestExcelSchedulerResourceLoadAndProbeBudgetDeduplicate(t *testing.T) {
	parent, excel, spark := excelResourceAccounts()
	loads := buildOpenAIAccountLoadRequest([]*Account{nil, parent, excel, spark})
	require.Equal(t, []AccountWithConcurrency{{ID: parent.ID, MaxConcurrency: parent.EffectiveLoadFactor()}, {ID: excel.ID, MaxConcurrency: excel.EffectiveLoadFactor()}, {ID: spark.ID, MaxConcurrency: spark.EffectiveLoadFactor()}}, loads)
	require.Zero(t, openAIAccountSchedulingID(nil))
	require.Equal(t, excel.ID, openAIAccountSchedulingID(excel))
	require.Zero(t, openAIAccountResourceID(nil))
	require.Equal(t, excel.ID, openAIAccountResourceID(excel))
	require.Equal(t, spark.ID, openAIAccountResourceID(spark))
}

func TestExcelSchedulerModelAndProtocolCapabilities(t *testing.T) {
	_, excel, spark := excelResourceAccounts()
	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	excel.Extra = map[string]any{"openai_responses_websockets_v2": true, "openai_compact_support": true}
	require.True(t, svc.isOpenAIAccountTransportCompatible(excel, OpenAIUpstreamTransportHTTPSSE))
	require.False(t, svc.isOpenAIAccountTransportCompatible(excel, OpenAIUpstreamTransportResponsesWebsocketV2))
	require.False(t, svc.isOpenAIAccountTransportCompatible(excel, OpenAIUpstreamTransportResponsesWebsocketV2Ingress))
	require.Zero(t, openAICompactSupportTier(excel))
	require.NotZero(t, openAICompactSupportTier(spark))
	require.False(t, accountSupportsOpenAICompatibleEndpointCapability(excel, OpenAIEndpointCapabilityResponsesCompact))
	require.False(t, accountSupportsOpenAICompatibleEndpointCapability(excel, OpenAIEndpointCapabilityResponsesWebSocket))
	require.True(t, accountSupportsOpenAICompatibleEndpointCapability(excel, OpenAIEndpointCapabilityResponses))
	require.True(t, accountSupportsOpenAICompatibleEndpointCapability(excel, OpenAIEndpointCapabilityChatCompletions))
	require.True(t, accountSupportsOpenAICompatibleEndpointCapability(excel, OpenAIEndpointCapabilityMessages))
	// 原生 Responses 语义请求降级进入 Excel，不再被判 endpoint_incompatible。
	require.True(t, accountSupportsOpenAICompatibleEndpointCapability(excel, OpenAIEndpointCapabilityResponsesNative))
	require.Equal(t, "gpt-5.6-sol", resolveOpenAIAccountUpstreamModelForRequest(excel, "gpt-5.6-sol", false))
	require.Empty(t, resolveOpenAIAccountUpstreamModelForRequest(excel, "gpt-5.6-sol", true))
	require.Empty(t, resolveOpenAIAccountUpstreamModelForRequest(excel, "gpt-5.6-sol-unlisted", false))
	require.True(t, isOpenAIAccountRequestedModelCompatible(context.Background(), excel, "gpt-5.6-sol", nil))
	require.False(t, isOpenAIAccountRequestedModelCompatible(context.Background(), excel, "gpt-5.6", nil))
	billing, upstream := resolveOpenAIForwardMappedModels(excel, "gpt-5.6-sol", false)
	require.Equal(t, "gpt-5.6-sol", billing)
	require.Equal(t, billing, upstream)
}

// 模型兼容性只看影子自己的 model_mapping：配了某个 key 就兼容，没配就不兼容，
// 与任何内建模型 ID 清单无关。
// ResponsesNative 的放行只属于 Excel 影子：普通 OpenAI OAuth/API-key 账号与 Kiro
// 账号各自沿用原有判定，不因 Excel 降级而被放宽。
func TestExcelResponsesNativeRelaxationIsScopedToExcelShadow(t *testing.T) {
	_, excel, spark := excelResourceAccounts()
	require.True(t, accountSupportsOpenAICompatibleEndpointCapability(excel, OpenAIEndpointCapabilityResponsesNative))

	// spark 影子走 OAuth，不是 Excel 协议。
	require.Equal(t,
		spark.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative),
		accountSupportsOpenAICompatibleEndpointCapability(spark, OpenAIEndpointCapabilityResponsesNative))

	oauth := &Account{ID: 92001, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true}
	require.Equal(t,
		oauth.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative),
		accountSupportsOpenAICompatibleEndpointCapability(oauth, OpenAIEndpointCapabilityResponsesNative))

	// chat_completions-only API key 仍然不兼容原生 Responses。
	apiKey := &Account{ID: 92002, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true}
	require.Equal(t,
		apiKey.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative),
		accountSupportsOpenAICompatibleEndpointCapability(apiKey, OpenAIEndpointCapabilityResponsesNative))

	// Kiro 的白名单一字不变：ResponsesNative 不在其中。
	kiro := &Account{ID: 92003, Platform: PlatformKiro, Status: StatusActive, Schedulable: true}
	require.False(t, accountSupportsOpenAICompatibleEndpointCapability(kiro, OpenAIEndpointCapabilityResponsesNative))
	require.True(t, accountSupportsOpenAICompatibleEndpointCapability(kiro, OpenAIEndpointCapabilityResponses))
	require.True(t, accountSupportsOpenAICompatibleEndpointCapability(kiro, OpenAIEndpointCapabilityChatCompletions))
	require.False(t, accountSupportsOpenAICompatibleEndpointCapability(kiro, OpenAIEndpointCapabilityResponsesCompact))
	require.False(t, accountSupportsOpenAICompatibleEndpointCapability(kiro, OpenAIEndpointCapabilityResponsesWebSocket))
}

func TestExcelSchedulerModelCompatibilityFollowsOperatorMapping(t *testing.T) {
	_, excel, _ := excelResourceAccounts()
	excel.Credentials = map[string]any{"model_mapping": map[string]any{"my-alias": "gpt-7-nova"}}
	ctx := context.Background()

	require.True(t, isOpenAIAccountRequestedModelCompatible(ctx, excel, "my-alias", nil))
	require.Equal(t, "gpt-7-nova", resolveOpenAIAccountUpstreamModelForRequest(excel, "my-alias", false))
	require.Empty(t, openAICompatibleAccountEligibilityFailureReasonBeforeProfit(ctx, excel, PlatformOpenAI, "my-alias", false, OpenAIEndpointCapabilityResponses))

	// 未配置的 key 不兼容，即使它是产品侧常见模型 ID。
	require.False(t, isOpenAIAccountRequestedModelCompatible(ctx, excel, "gpt-5.6-sol", nil))
	require.Empty(t, resolveOpenAIAccountUpstreamModelForRequest(excel, "gpt-5.6-sol", false))
	require.Equal(t, "model_not_supported",
		openAICompatibleAccountEligibilityFailureReasonBeforeProfit(ctx, excel, PlatformOpenAI, "gpt-5.6-sol", false, OpenAIEndpointCapabilityResponses))

	// 上游模型 ID 本身不是请求 key。
	require.False(t, isOpenAIAccountRequestedModelCompatible(ctx, excel, "gpt-7-nova", nil))
}

func TestExcelSchedulingSnapshotUsesLiveParentResources(t *testing.T) {
	parent, excel, spark := excelResourceAccounts()
	now := time.Now()
	parent.LastUsedAt = &now
	shadowLastUsed := now.Add(-time.Hour)
	excel.LastUsedAt = &shadowLastUsed
	parent.Concurrency = 1
	parent.Priority = 17
	parent.LoadFactor = intPtr(3)
	parent.RateMultiplier = floatPtr(0.3)
	parent.Extra = map[string]any{"codex_5h_used_percent": 40.0}
	excel.Concurrency = 99
	excel.Priority = 5
	excel.Extra = map[string]any{"codex_5h_used_percent": 5.0, "route_setting": "preserved"}
	svc := &OpenAIGatewayService{accountRepo: &excelResourceAccountRepo{parent: parent}, cfg: &config.Config{}, rateLimitService: newExcelTestRateLimiter(t, nil)}
	snapshot, err := svc.resolveOpenAIExcelSchedulingAccount(context.Background(), excel)
	require.NoError(t, err)
	require.NotSame(t, excel, snapshot)
	require.Equal(t, excel.ID, snapshot.ID)
	require.Equal(t, excel.UpstreamProtocol, snapshot.UpstreamProtocol)
	require.Equal(t, excel.GetModelMapping(), snapshot.GetModelMapping())
	require.Equal(t, excel.Concurrency, snapshot.Concurrency)
	require.Equal(t, excel.Priority, snapshot.Priority)
	require.Equal(t, excel.LoadFactor, snapshot.LoadFactor)
	require.Equal(t, excel.RateMultiplier, snapshot.RateMultiplier)
	require.Equal(t, parent.RateMultiplier, snapshot.effectiveLedgerRateMultiplier())
	require.Equal(t, excel.LastUsedAt, snapshot.LastUsedAt)
	require.Equal(t, 40.0, snapshot.Extra["codex_5h_used_percent"])
	require.NotContains(t, snapshot.Extra, "route_setting", "shared Extra comes only from the live parent")
	require.Equal(t, 99, excel.Concurrency, "shared route snapshots must remain immutable")
	require.Equal(t, &shadowLastUsed, excel.LastUsedAt)
	require.Equal(t, 5.0, excel.Extra["codex_5h_used_percent"])
	untouched, err := svc.resolveOpenAIExcelSchedulingAccount(context.Background(), spark)
	require.NoError(t, err)
	require.Same(t, spark, untouched)
}

type excelSharedSlotCache struct {
	schedulerTestConcurrencyCache
	mu     sync.Mutex
	active map[int64]int
	limits []int
}

func (c *excelSharedSlotCache) AcquireAccountSlot(_ context.Context, id int64, maxConcurrency int, _ string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.limits = append(c.limits, maxConcurrency)
	if c.active[id] >= maxConcurrency {
		return false, nil
	}
	c.active[id]++
	return true, nil
}
func (c *excelSharedSlotCache) ReleaseAccountSlot(_ context.Context, id int64, _ string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.active[id]--
	return nil
}

func TestExcelSchedulerFamilyIndependentSlotLifecycle(t *testing.T) {
	parent, excel, spark := excelResourceAccounts()
	sibling := *excel
	sibling.ID = spark.ID + 1
	accounts := []*Account{parent, excel, &sibling, spark}
	slots := &excelSharedSlotCache{active: map[int64]int{}}
	svc := &OpenAIGatewayService{concurrencyService: NewConcurrencyService(slots)}
	ctx := context.Background()
	releases := make(map[int64]func())
	for _, account := range accounts {
		account.Concurrency = 1
		result, err := svc.tryAcquireAccountSlot(ctx, openAIAccountSchedulingID(account), account.Concurrency)
		require.NoError(t, err)
		require.True(t, result.Acquired)
		releases[account.ID] = result.ReleaseFunc
	}
	for _, account := range accounts {
		result, err := svc.tryAcquireAccountSlot(ctx, openAIAccountSchedulingID(account), account.Concurrency)
		require.NoError(t, err)
		require.False(t, result.Acquired)
		require.Equal(t, 1, slots.active[account.ID])
	}
	releases[excel.ID]()
	require.Zero(t, slots.active[excel.ID])
	for _, account := range []*Account{parent, &sibling, spark} {
		require.Equal(t, 1, slots.active[account.ID], "releasing Excel must not release sibling or parent capacity")
		releases[account.ID]()
	}
	for _, count := range slots.active {
		require.Zero(t, count)
	}
	require.Len(t, buildOpenAIAccountLoadRequest(accounts), 4)
	require.Len(t, deduplicateOpenAIExcelResourceCandidates(accounts, OpenAIAccountScheduleRequest{StickyAccountID: excel.ID}), 4)
}

func TestExcelSchedulerParentAndChildIndependentConcurrency(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		t.Run(strconv.FormatBool(advanced), func(t *testing.T) {
			parent, excel, _ := excelResourceAccounts()
			groupID := int64(91900)
			parent.GroupIDs, excel.GroupIDs = []int64{groupID}, []int64{groupID}
			parent.Concurrency = 1
			excel.Concurrency = 1
			parent.Credentials["model_mapping"] = map[string]any{"gpt-5.4": "gpt-5.4"}
			cfg := &config.Config{}
			cfg.Gateway.Scheduling.FallbackMaxWaiting = 3
			cfg.Gateway.Scheduling.FallbackWaitTimeout = time.Second
			slots := &excelSharedSlotCache{active: map[int64]int{}}
			svc := &OpenAIGatewayService{accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{*parent, *excel}}, cfg: cfg, cache: &schedulerTestGatewayCache{sessionBindings: map[string]int64{}}, concurrencyService: NewConcurrencyService(slots), rateLimitService: newExcelTestRateLimiter(t, nil)}
			if advanced {
				svc.rateLimitService.settingService = newOpenAIAdvancedSchedulerRateLimitService("true").settingService
			}
			first, _, err := svc.SelectAccountWithScheduler(context.Background(), &groupID, "", "parent-route", "gpt-5.4", nil, OpenAIUpstreamTransportAny, false)
			require.NoError(t, err)
			require.True(t, first.Acquired)
			require.Equal(t, parent.ID, first.Account.ID)
			second, _, err := svc.SelectAccountWithScheduler(context.Background(), &groupID, "", "excel-route", "gpt-5.6-sol", nil, OpenAIUpstreamTransportAny, false)
			require.NoError(t, err)
			require.Equal(t, excel.ID, second.Account.ID)
			require.True(t, second.Acquired)
			require.Equal(t, map[int64]int{parent.ID: 1, excel.ID: 1}, slots.active)
			first.ReleaseFunc()
			third, _, err := svc.SelectAccountWithScheduler(context.Background(), &groupID, "", "excel-wait-route", "gpt-5.6-sol", nil, OpenAIUpstreamTransportAny, false)
			require.NoError(t, err)
			require.False(t, third.Acquired)
			require.Equal(t, excel.ID, third.Account.ID)
			require.Equal(t, excel.ID, third.WaitPlan.AccountID)
			require.Equal(t, 1, third.WaitPlan.MaxConcurrency)
			require.Equal(t, map[int64]int{parent.ID: 0, excel.ID: 1}, slots.active)
			second.ReleaseFunc()
			require.Equal(t, map[int64]int{parent.ID: 0, excel.ID: 0}, slots.active)
			for _, limit := range slots.limits {
				require.Equal(t, 1, limit)
			}
		})
	}
}

func newOpenAIQuotaSchedulerTestAccount(id int64, exhausted bool) Account {
	account := codexCreditsTestAccount(time.Now())
	account.ID = id
	account.Concurrency = 1
	account.Credentials["refresh_token"] = "quota-scheduler-refresh"
	account.Extra["codex_7d_used_percent"] = 20.0
	if !exhausted {
		account.Extra["codex_5h_used_percent"] = 20.0
	}
	account.Extra["auto_pause_5h_disabled"] = true
	account.Extra["auto_pause_7d_disabled"] = true
	account.Extra["openai_oauth_responses_websockets_v2_enabled"] = true
	bindOpenAICodexCreditsSnapshot(account, account.Extra)
	return *account
}

func newOpenAIQuotaSchedulerTestService(accounts []Account, concurrencyCache ConcurrencyCache) *OpenAIGatewayService {
	return &OpenAIGatewayService{
		accountRepo: schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:       &schedulerTestGatewayCache{}, cfg: newSchedulerTestOpenAIWSV2Config(),
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(concurrencyCache),
	}
}

func TestOpenAIAccountScheduler_QuotaBeforeCredits(t *testing.T) {
	for _, tc := range []struct {
		name                                                    string
		advancedOff, warm, ordinaryIneligible, ordinaryExcluded bool
	}{
		{name: "ordinary quota beats priority"},
		{name: "advanced scheduler disabled", advancedOff: true},
		{name: "credits ready in warm bucket", warm: true},
		{name: "unhealthy ordinary permits credits", ordinaryIneligible: true},
		{name: "request exclusion permits credits", ordinaryExcluded: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			ordinary, credits := newOpenAIQuotaSchedulerTestAccount(71001, false), newOpenAIQuotaSchedulerTestAccount(71002, true)
			ordinary.Priority, credits.Priority = 100, 0
			if tc.ordinaryIneligible {
				until := time.Now().Add(time.Hour)
				ordinary.TempUnschedulableUntil = &until
			}
			var excluded map[int64]struct{}
			if tc.ordinaryExcluded {
				excluded = map[int64]struct{}{ordinary.ID: {}}
			}
			accounts := []Account{ordinary, credits}
			cache := schedulerTestConcurrencyCache{}
			svc := newOpenAIQuotaSchedulerTestService(accounts, cache)
			if tc.advancedOff {
				svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("false")
			}
			if tc.warm {
				svc.cfg = newOpenAIWarmPoolTestConfig()
				svc.cfg.Gateway.OpenAIWS.AccountWarmPool.BucketTargetSize = 1
				svc.openaiWarmPool = newOpenAIAccountWarmPoolService(svc)
				pool := svc.getOpenAIWarmPool()
				t.Cleanup(pool.Stop)
				now := time.Now()
				pool.accountState(ordinary.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
				pool.accountState(credits.ID).finishSuccess(now, pool.config().GlobalEntryTTL)
				require.True(t, pool.bucketState(0).promote(credits.ID, now, pool.config().BucketEntryTTL))
			}
			selection, decision, err := svc.SelectAccountWithScheduler(context.Background(), nil, "", "", "gpt-5.1", excluded, OpenAIUpstreamTransportAny, false)
			require.NoError(t, err)
			require.NotNil(t, selection)
			want := ordinary.ID
			if tc.ordinaryIneligible || tc.ordinaryExcluded {
				want = credits.ID
			}
			require.Equal(t, want, selection.Account.ID)
			if tc.warm {
				require.True(t, decision.WarmPoolTried)
			}
			releaseOpenAIAccountSelection(selection)
		})
	}
}

func TestOpenAIAccountScheduler_QuotaBusyKeepsCreditsFallbackClosed(t *testing.T) {
	for _, mode := range []string{"free selection", "sticky switch", "sticky queue escape"} {
		t.Run(mode, func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			ordinary, credits := newOpenAIQuotaSchedulerTestAccount(71101, false), newOpenAIQuotaSchedulerTestAccount(71102, true)
			acquired := []int64{}
			svc := newOpenAIQuotaSchedulerTestService([]Account{ordinary, credits}, schedulerTestConcurrencyCache{
				acquireResults: map[int64]bool{ordinary.ID: false, credits.ID: true},
				acquiredIDs:    &acquired, waitCounts: map[int64]int{ordinary.ID: 999},
				loadMap: map[int64]*AccountLoadInfo{ordinary.ID: {AccountID: ordinary.ID, LoadRate: 100, CurrentConcurrency: 1}},
			})
			session := ""
			if mode != "free selection" {
				session = "quota-busy-sticky"
				svc.cache = &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + session: ordinary.ID}}
				svc.cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = OpenAIStickySessionNoSlotActionSwitchAccount
			}
			if mode == "sticky queue escape" {
				svc.cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = OpenAIStickySessionNoSlotActionWait
				svc.cfg.Gateway.OpenAIScheduler.StickyEscapeEnabled = true
				svc.cfg.Gateway.Scheduling.StickySessionMaxWaiting = 1
			}
			selection, _, err := svc.SelectAccountWithScheduler(context.Background(), nil, "", session, "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
			if mode == "sticky queue escape" {
				require.ErrorIs(t, err, ErrNoAvailableAccounts)
				require.Nil(t, selection)
			} else {
				require.NoError(t, err)
				require.NotNil(t, selection)
				require.Equal(t, ordinary.ID, selection.Account.ID)
				require.False(t, selection.Acquired)
				require.NotNil(t, selection.WaitPlan)
			}
			require.NotContains(t, acquired, credits.ID)
		})
	}
}

func TestOpenAIAccountScheduler_QuotaContinuationCredits(t *testing.T) {
	for _, tc := range []struct {
		name                                            string
		exhausted, allowed, previous, movable, weighted bool
		wantOriginal, wantFailure, repeatPrevious       bool
	}{
		{name: "ordinary session ignores disabled credits", wantOriginal: true},
		{name: "exhausted session uses valid credits", exhausted: true, allowed: true, wantOriginal: true},
		{name: "disabled credits switches session", exhausted: true},
		{name: "previous uses valid credits", exhausted: true, allowed: true, previous: true, wantOriginal: true},
		{name: "unmovable previous fails safely", exhausted: true, previous: true, wantFailure: true},
		{name: "unmovable previous retains exhausted binding across requests", exhausted: true, previous: true, wantFailure: true, repeatPrevious: true},
		{name: "movable previous selects ordinary", exhausted: true, previous: true, movable: true},
		{name: "weighted existing binding uses credits", exhausted: true, allowed: true, weighted: true, wantOriginal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			bound, ordinary := newOpenAIQuotaSchedulerTestAccount(71201, tc.exhausted), newOpenAIQuotaSchedulerTestAccount(71202, false)
			bound.Extra[OpenAIAllowCreditsExtraKey] = tc.allowed
			if tc.repeatPrevious {
				until := time.Now().Add(time.Hour)
				bound.RateLimitResetAt = &until
			}
			cache := schedulerTestConcurrencyCache{}
			if tc.weighted {
				cache.acquireResults = map[int64]bool{ordinary.ID: false}
			}
			svc := newOpenAIQuotaSchedulerTestService([]Account{bound, ordinary}, cache)
			if tc.weighted {
				svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true", "true")
			}
			ctx := context.Background()
			previous, session := "", "quota-continuation"
			if tc.previous {
				previous, session = "resp_quota_continuation", ""
				require.NoError(t, svc.getOpenAIWSStateStore().BindResponseAccount(ctx, 0, previous, bound.ID, time.Hour))
			} else {
				svc.cache = &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:" + session: bound.ID}}
			}
			selectAccount := func() (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
				return svc.SelectAccountWithSchedulerForCapability(ctx, nil, previous, session, "gpt-5.1", nil,
					OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses, false, tc.movable, true, PlatformOpenAI)
			}
			selection, _, err := selectAccount()
			if tc.wantFailure {
				require.ErrorIs(t, err, ErrNoAvailableAccounts)
				require.Nil(t, selection)
				if tc.repeatPrevious {
					boundID, lookupErr := svc.getOpenAIWSStateStore().GetResponseAccount(ctx, 0, previous)
					require.NoError(t, lookupErr)
					require.Equal(t, bound.ID, boundID)
					selection, decision, repeatErr := selectAccount()
					require.ErrorIs(t, repeatErr, ErrNoAvailableAccounts)
					require.Nil(t, selection)
					require.Equal(t, openAIAccountScheduleLayerPreviousResponse, decision.Layer)
					boundID, lookupErr = svc.getOpenAIWSStateStore().GetResponseAccount(ctx, 0, previous)
					require.NoError(t, lookupErr)
					require.Equal(t, bound.ID, boundID)
				}
				return
			}
			require.NoError(t, err)
			require.NotNil(t, selection)
			want := ordinary.ID
			if tc.wantOriginal {
				want = bound.ID
			}
			require.Equal(t, want, selection.Account.ID)
			releaseOpenAIAccountSelection(selection)
		})
	}
}

func TestOpenAIAccountScheduler_QuotaCreditsFinalAdmission(t *testing.T) {
	for _, observation := range []string{"positive balance", "zero", "unknown"} {
		t.Run(observation, func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			credits := newOpenAIQuotaSchedulerTestAccount(71301, true)
			switch observation {
			case "positive balance":
				credits.Extra[openaiQuotaCreditsKey] = openAICreditsSnapshot{Credits: codexCreditsTestBalance("2.5"), FetchedAt: time.Now().Add(-24 * time.Hour).Unix()}
				credits.Extra[openAICodexCreditsScopeKey] = "other-account"
			case "zero":
				credits.Extra[openaiQuotaCreditsKey] = openAICreditsSnapshot{Credits: codexCreditsTestBalance("0")}
			case "unknown":
				credits.Extra[openaiQuotaCreditsKey] = openAICreditsSnapshot{Credits: &OpenAICredits{HasCredits: true}}
			}
			acquired, released := []int64{}, []int64{}
			svc := newOpenAIQuotaSchedulerTestService([]Account{credits}, schedulerTestConcurrencyCache{acquiredIDs: &acquired, releasedIDs: &released})
			selection, _, err := svc.SelectAccountWithScheduler(context.Background(), nil, "", "", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
			if observation == "zero" || observation == "unknown" {
				require.ErrorIs(t, err, ErrNoAvailableAccounts)
				require.Nil(t, selection)
			} else {
				require.NoError(t, err)
				require.Equal(t, credits.ID, selection.Account.ID)
				releaseOpenAIAccountSelection(selection)
			}
			require.NotEmpty(t, acquired)
			require.Equal(t, acquired, released)
		})
	}

	t.Run("final DB change preserves quota tier and releases slot", func(t *testing.T) {
		resetOpenAIAdvancedSchedulerSettingCacheForTest()
		stale, latest := newOpenAIQuotaSchedulerTestAccount(71311, false), newOpenAIQuotaSchedulerTestAccount(71311, true)
		acquired, released := []int64{}, []int64{}
		loadBatchCalls := 0
		svc := newOpenAIQuotaSchedulerTestService([]Account{latest}, schedulerTestConcurrencyCache{
			acquiredIDs: &acquired, releasedIDs: &released, loadBatchCalls: &loadBatchCalls,
		})
		svc.schedulerSnapshot = &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{
			snapshotHit: true, snapshotAccounts: []*Account{&stale}, accountsByID: map[int64]*Account{stale.ID: &stale},
		}}
		selection, decision, err := svc.SelectAccountWithScheduler(context.Background(), nil, "", "", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
		require.ErrorIs(t, err, ErrNoAvailableAccounts)
		require.Nil(t, selection)
		// The existing fresh-load retry probes the same snapshot candidate twice;
		// both final checks reject it, then DB fallback filters its credits tier.
		require.Equal(t, 2, loadBatchCalls)
		require.Equal(t, []int64{stale.ID, stale.ID}, acquired)
		require.Equal(t, acquired, released)
		require.Contains(t, decision.FailureDetail, "codex_credits_fallback=1")
		require.Contains(t, decision.FailureDetail, "db_fallback_attempted=true")
	})

	t.Run("wait validator retains free selection tier after session bind", func(t *testing.T) {
		resetOpenAIAdvancedSchedulerSettingCacheForTest()
		ordinary := newOpenAIQuotaSchedulerTestAccount(71321, false)
		accounts := []Account{ordinary}
		svc := newOpenAIQuotaSchedulerTestService(accounts, schedulerTestConcurrencyCache{acquireResults: map[int64]bool{ordinary.ID: false}})
		ctx := context.Background()
		selection, _, err := svc.SelectAccountWithScheduler(ctx, nil, "", "new-quota-session", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
		require.NoError(t, err)
		require.NotNil(t, selection.WaitPlan)
		require.NoError(t, selection.WaitPlan.ValidateAccountForWait(ctx))
		require.NoError(t, svc.BindStickySession(ctx, nil, "new-quota-session", ordinary.ID))
		accounts[0].Extra["codex_5h_used_percent"] = 100.0
		require.Error(t, selection.WaitPlan.ValidateAccountForWait(ctx))
	})

	t.Run("continuation wait validates current credits", func(t *testing.T) {
		resetOpenAIAdvancedSchedulerSettingCacheForTest()
		credits := newOpenAIQuotaSchedulerTestAccount(71331, true)
		accounts := []Account{credits}
		svc := newOpenAIQuotaSchedulerTestService(accounts, schedulerTestConcurrencyCache{acquireResults: map[int64]bool{credits.ID: false}})
		svc.cache = &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:credit-wait": credits.ID}}
		svc.cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = OpenAIStickySessionNoSlotActionWait
		svc.cfg.Gateway.Scheduling.StickySessionMaxWaiting = 1
		ctx := context.Background()
		selection, _, err := svc.SelectAccountWithScheduler(ctx, nil, "", "credit-wait", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
		require.NoError(t, err)
		require.NotNil(t, selection.WaitPlan)
		require.NoError(t, selection.WaitPlan.ValidateAccountForWait(ctx))
		accounts[0].Extra[openaiQuotaCreditsKey] = openAICreditsSnapshot{Credits: codexCreditsTestBalance("0")}
		require.Error(t, selection.WaitPlan.ValidateAccountForWait(ctx))
	})
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_LegacyAccountModelRouteDBRecheckFailsOverToOwner(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(1010714)
	mapping := map[string]any{"model_mapping": map[string]any{"team-alias": "gpt-5.1"}}
	stalePrimary := &Account{
		ID: 371041, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 0,
		GroupIDs: []int64{groupID}, Credentials: mapping,
	}
	staleBackup := &Account{
		ID: 371042, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 10,
		GroupIDs: []int64{groupID}, Credentials: mapping,
	}
	dbPrimary := *stalePrimary
	dbPrimary.Credentials = nil
	dbBackup := *staleBackup
	repo := schedulerTestOpenAIAccountRepo{accounts: []Account{dbPrimary, dbBackup}}
	ctx = WithCompositeRouteDecision(ctx, CompositeRouteDecision{
		Matched: true, Source: CompositeRouteSourceAccount, GroupID: groupID,
		PublicModel: "team-alias", TargetPlatform: PlatformOpenAI, UpstreamModel: "team-alias",
	})
	acquiredIDs, releasedIDs := []int64{}, []int64{}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	svc := &OpenAIGatewayService{
		accountRepo:      repo,
		cfg:              cfg,
		rateLimitService: newOpenAIAdvancedSchedulerRateLimitService("false"),
		schedulerSnapshot: &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{
			snapshotAccounts: []*Account{stalePrimary, staleBackup},
			accountsByID:     map[int64]*Account{stalePrimary.ID: stalePrimary, staleBackup.ID: staleBackup},
		}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{
			acquiredIDs: &acquiredIDs, releasedIDs: &releasedIDs,
		}),
	}
	require.Nil(t, svc.getOpenAIAccountScheduler(ctx), "test precondition: advanced scheduler disabled")

	selection, _, err := svc.SelectAccountWithScheduler(
		ctx, &groupID, "", "", "team-alias", nil, OpenAIUpstreamTransportAny, false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, dbBackup.ID, selection.Account.ID)
	if containsInt64(acquiredIDs, dbPrimary.ID) {
		require.Contains(t, releasedIDs, dbPrimary.ID)
	}
	require.Contains(t, acquiredIDs, dbBackup.ID)
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
}
