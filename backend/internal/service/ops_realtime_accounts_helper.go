package service

import (
	"context"
	"sort"
	"strings"
	"time"
)

func BuildOpsRealtimeAccountCacheEntry(account *Account) *OpsRealtimeAccountCacheEntry {
	if account == nil || account.ID <= 0 {
		return nil
	}
	entry := &OpsRealtimeAccountCacheEntry{
		AccountID:              account.ID,
		AccountName:            account.Name,
		Platform:               account.Platform,
		Type:                   account.Type,
		Concurrency:            account.Concurrency,
		Priority:               account.Priority,
		Status:                 account.Status,
		Schedulable:            account.Schedulable,
		ErrorMessage:           account.ErrorMessage,
		AutoPauseOnExpired:     account.AutoPauseOnExpired,
		ExpiresAt:              cloneTimePtr(account.ExpiresAt),
		RateLimitResetAt:       cloneTimePtr(account.RateLimitResetAt),
		OverloadUntil:          cloneTimePtr(account.OverloadUntil),
		TempUnschedulableUntil: cloneTimePtr(account.TempUnschedulableUntil),
		GroupIDs:               append([]int64(nil), account.GroupIDs...),
	}
	if len(account.Groups) > 0 {
		entry.Groups = make([]*OpsRealtimeGroupRef, 0, len(account.Groups))
		for _, group := range account.Groups {
			if group == nil || group.ID <= 0 {
				continue
			}
			entry.Groups = append(entry.Groups, &OpsRealtimeGroupRef{
				GroupID:   group.ID,
				GroupName: group.Name,
				Platform:  group.Platform,
				Status:    group.Status,
			})
		}
	}
	if len(entry.GroupIDs) == 0 && len(entry.Groups) > 0 {
		entry.GroupIDs = make([]int64, 0, len(entry.Groups))
		for _, group := range entry.Groups {
			if group == nil || group.GroupID <= 0 {
				continue
			}
			entry.GroupIDs = append(entry.GroupIDs, group.GroupID)
		}
	}
	if len(entry.GroupIDs) > 1 {
		sort.Slice(entry.GroupIDs, func(i, j int) bool { return entry.GroupIDs[i] < entry.GroupIDs[j] })
	}
	return entry
}

func (e *OpsRealtimeAccountCacheEntry) ToAccount() *Account {
	if e == nil || e.AccountID <= 0 {
		return nil
	}
	account := &Account{
		ID:                     e.AccountID,
		Name:                   e.AccountName,
		Platform:               e.Platform,
		Type:                   e.Type,
		Concurrency:            e.Concurrency,
		Priority:               e.Priority,
		Status:                 e.Status,
		Schedulable:            e.Schedulable,
		ErrorMessage:           e.ErrorMessage,
		AutoPauseOnExpired:     e.AutoPauseOnExpired,
		ExpiresAt:              cloneTimePtr(e.ExpiresAt),
		RateLimitResetAt:       cloneTimePtr(e.RateLimitResetAt),
		OverloadUntil:          cloneTimePtr(e.OverloadUntil),
		TempUnschedulableUntil: cloneTimePtr(e.TempUnschedulableUntil),
		GroupIDs:               append([]int64(nil), e.GroupIDs...),
	}
	if len(e.Groups) > 0 {
		account.Groups = make([]*Group, 0, len(e.Groups))
		for _, group := range e.Groups {
			if group == nil || group.GroupID <= 0 {
				continue
			}
			account.Groups = append(account.Groups, &Group{
				ID:       group.GroupID,
				Name:     group.GroupName,
				Platform: group.Platform,
				Status:   group.Status,
			})
		}
	}
	return account
}

func cloneTimePtr(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	copied := value.UTC()
	return &copied
}

type opsSharedRealtimeAccountsLoadResult struct {
	accounts  []Account
	hit       bool
	source    string
	sharedHit bool
}

func (s *OpsService) listAllAccountsForOpsFromRealtimeCache(ctx context.Context, platformFilter string, groupIDFilter *int64) ([]Account, bool, error) {
	result, err := s.loadSharedOpsRealtimeAccountsFromMirror(ctx, platformFilter, groupIDFilter)
	if err != nil {
		return nil, false, err
	}
	return result.accounts, result.hit, nil
}

func (s *OpsService) listOpenAICompatibleAccountsForOpsFromRealtimeCache(ctx context.Context, groupIDFilter *int64) ([]Account, bool, error) {
	if groupIDFilter != nil && *groupIDFilter > 0 {
		accounts, hit, err := s.listAllAccountsForOpsFromRealtimeCache(ctx, "", groupIDFilter)
		return filterAccountsForInterface(accounts, PlatformOpenAI, AccountInterfaceCapabilityOpenAIChat, false), hit, err
	}

	return s.mergeOpenAICompatibleAccountsForOpsFromRealtimeCache(ctx, nil, s.listAllAccountsForOpsFromRealtimeCache)
}

func (s *OpsService) listOpenAICompatibleAccountsForOpsFromRealtimeCacheUncached(ctx context.Context, groupIDFilter *int64) ([]Account, bool, error) {
	return s.mergeOpenAICompatibleAccountsForOpsFromRealtimeCache(ctx, groupIDFilter, s.listAllAccountsForOpsFromRealtimeCacheUncached)
}

func (s *OpsService) mergeOpenAICompatibleAccountsForOpsFromRealtimeCache(
	ctx context.Context,
	groupIDFilter *int64,
	load func(context.Context, string, *int64) ([]Account, bool, error),
) ([]Account, bool, error) {
	platforms := AccountCandidatePlatformsForInterface(PlatformOpenAI, AccountInterfaceCapabilityOpenAIChat, false)
	merged := make([]Account, 0)
	seen := make(map[int64]struct{})
	for _, platform := range platforms {
		accounts, hit, err := load(ctx, platform, groupIDFilter)
		if err != nil || !hit {
			return nil, hit, err
		}
		for _, account := range filterAccountsForInterface(accounts, PlatformOpenAI, AccountInterfaceCapabilityOpenAIChat, false) {
			if _, exists := seen[account.ID]; exists {
				continue
			}
			seen[account.ID] = struct{}{}
			merged = append(merged, account)
		}
	}
	return merged, true, nil
}

func (s *OpsService) loadSharedOpsRealtimeAccountsFromMirror(ctx context.Context, platformFilter string, groupIDFilter *int64) (opsSharedRealtimeAccountsLoadResult, error) {
	cacheKey := buildOpsRealtimeAccountsCacheKey(platformFilter, groupIDFilter)
	start := time.Now()
	if cacheKey != "" {
		if cached, ok := s.getCachedRealtimeAccounts(cacheKey); ok {
			result := opsSharedRealtimeAccountsLoadResult{accounts: cached, hit: true, source: "shared_cache", sharedHit: true}
			s.logRealtimeSharedSnapshot("ops_accounts_mirror", cacheKey, result.sharedHit, result.source, len(result.accounts), time.Since(start))
			return result, nil
		}
		value, err, _ := s.realtimeSnapshotFlight.Do("ops_accounts_mirror:"+cacheKey, func() (any, error) {
			if cached, ok := s.getCachedRealtimeAccounts(cacheKey); ok {
				return opsSharedRealtimeAccountsLoadResult{accounts: cached, hit: true, source: "shared_cache", sharedHit: true}, nil
			}
			accounts, hit, err := s.listAllAccountsForOpsFromRealtimeCacheUncached(ctx, platformFilter, groupIDFilter)
			if err != nil {
				return nil, err
			}
			if !hit {
				return opsSharedRealtimeAccountsLoadResult{source: "ops_realtime_cache_miss"}, nil
			}
			return opsSharedRealtimeAccountsLoadResult{
				accounts:  s.setCachedRealtimeAccounts(cacheKey, accounts),
				hit:       true,
				source:    "ops_realtime_cache",
				sharedHit: false,
			}, nil
		})
		if err != nil {
			s.logRealtimeSharedSnapshot("ops_accounts_mirror", cacheKey, false, "ops_realtime_cache_error", 0, time.Since(start))
			return opsSharedRealtimeAccountsLoadResult{}, err
		}
		result, _ := value.(opsSharedRealtimeAccountsLoadResult)
		s.logRealtimeSharedSnapshot("ops_accounts_mirror", cacheKey, result.sharedHit, result.source, len(result.accounts), time.Since(start))
		return result, nil
	}

	accounts, hit, err := s.listAllAccountsForOpsFromRealtimeCacheUncached(ctx, platformFilter, groupIDFilter)
	if err != nil {
		s.logRealtimeSharedSnapshot("ops_accounts_mirror", cacheKey, false, "ops_realtime_cache_error", 0, time.Since(start))
		return opsSharedRealtimeAccountsLoadResult{}, err
	}
	result := opsSharedRealtimeAccountsLoadResult{accounts: accounts, hit: hit, source: "ops_realtime_cache", sharedHit: false}
	if !hit {
		result.source = "ops_realtime_cache_miss"
	}
	s.logRealtimeSharedSnapshot("ops_accounts_mirror", cacheKey, result.sharedHit, result.source, len(result.accounts), time.Since(start))
	return result, nil
}

func (s *OpsService) loadSharedOpsRealtimeAccountsFromRepo(ctx context.Context, platformFilter string, groupIDFilter *int64) (opsSharedRealtimeAccountsLoadResult, error) {
	cacheKey := buildOpsRealtimeAccountsCacheKey(platformFilter, groupIDFilter)
	start := time.Now()
	if cacheKey != "" {
		if cached, ok := s.getCachedRealtimeAccounts(cacheKey); ok {
			result := opsSharedRealtimeAccountsLoadResult{accounts: cached, hit: true, source: "shared_cache", sharedHit: true}
			s.logRealtimeSharedSnapshot("ops_accounts_repo", cacheKey, result.sharedHit, result.source, len(result.accounts), time.Since(start))
			return result, nil
		}
		value, err, _ := s.realtimeSnapshotFlight.Do("ops_accounts_repo:"+cacheKey, func() (any, error) {
			if cached, ok := s.getCachedRealtimeAccounts(cacheKey); ok {
				return opsSharedRealtimeAccountsLoadResult{accounts: cached, hit: true, source: "shared_cache", sharedHit: true}, nil
			}
			loaded, err := s.listAllAccountsForOpsUncached(ctx, platformFilter, groupIDFilter)
			if err != nil {
				return nil, err
			}
			return opsSharedRealtimeAccountsLoadResult{
				accounts:  s.setCachedRealtimeAccounts(cacheKey, loaded),
				hit:       true,
				source:    "repository",
				sharedHit: false,
			}, nil
		})
		if err != nil {
			return opsSharedRealtimeAccountsLoadResult{}, err
		}
		result, _ := value.(opsSharedRealtimeAccountsLoadResult)
		s.logRealtimeSharedSnapshot("ops_accounts_repo", cacheKey, result.sharedHit, result.source, len(result.accounts), time.Since(start))
		return result, nil
	}

	loaded, err := s.listAllAccountsForOpsUncached(ctx, platformFilter, groupIDFilter)
	if err != nil {
		return opsSharedRealtimeAccountsLoadResult{}, err
	}
	result := opsSharedRealtimeAccountsLoadResult{accounts: loaded, hit: true, source: "repository", sharedHit: false}
	s.logRealtimeSharedSnapshot("ops_accounts_repo", cacheKey, result.sharedHit, result.source, len(result.accounts), time.Since(start))
	return result, nil
}

func (s *OpsService) listAllAccountsForOpsFromRealtimeCacheUncached(ctx context.Context, platformFilter string, groupIDFilter *int64) ([]Account, bool, error) {
	if s == nil || s.opsRealtimeCache == nil {
		return nil, false, nil
	}
	ready, err := s.opsRealtimeCache.IsAccountIndexReady(ctx)
	if err != nil || !ready {
		return nil, false, err
	}
	ids, err := s.opsRealtimeCache.ListAccountIDs(ctx, platformFilter, groupIDFilter)
	if err != nil {
		return nil, false, err
	}
	entries, err := s.opsRealtimeCache.GetAccounts(ctx, ids)
	if err != nil {
		return nil, false, err
	}
	if len(ids) > 0 && len(entries) < len(ids) {
		return nil, false, nil
	}
	accounts := make([]Account, 0, len(entries))
	for _, accountID := range ids {
		entry := entries[accountID]
		if entry == nil {
			return nil, false, nil
		}
		if strings.TrimSpace(platformFilter) != "" && entry.Platform != platformFilter {
			return nil, false, nil
		}
		if groupIDFilter != nil && *groupIDFilter > 0 && !opsRealtimeEntryHasGroup(entry, *groupIDFilter) {
			return nil, false, nil
		}
		account := entry.ToAccount()
		if account == nil {
			return nil, false, nil
		}
		accounts = append(accounts, *account)
	}
	sort.SliceStable(accounts, func(i, j int) bool { return accounts[i].ID > accounts[j].ID })
	return accounts, true, nil
}

func (s *OpsService) listSchedulableAccountsForConcurrencyFromRealtimeCache(ctx context.Context, platformFilter string, groupIDFilter *int64) ([]Account, bool, error) {
	result, err := s.loadSharedOpsRealtimeAccountsFromMirror(ctx, platformFilter, groupIDFilter)
	if err != nil || !result.hit {
		return nil, result.hit, err
	}
	filtered := make([]Account, 0, len(result.accounts))
	for _, account := range result.accounts {
		if !account.IsSchedulable() {
			continue
		}
		filtered = append(filtered, account)
	}
	return filtered, true, nil
}

func opsRealtimeEntryHasGroup(entry *OpsRealtimeAccountCacheEntry, groupID int64) bool {
	if entry == nil || groupID <= 0 {
		return false
	}
	for _, gid := range entry.GroupIDs {
		if gid == groupID {
			return true
		}
	}
	for _, group := range entry.Groups {
		if group != nil && group.GroupID == groupID {
			return true
		}
	}
	return false
}
