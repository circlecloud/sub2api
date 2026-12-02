package service

import (
	"sort"
	"time"
	"github.com/Wei-Shaw/sub2api/internal/config"
)





func warmPoolBucketIDsForAccount(pool *openAIAccountWarmPoolService, account *Account) []int64 {
	if account == nil {
		return []int64{0}
	}
	if pool != nil && pool.service != nil && pool.service.cfg != nil && pool.service.cfg.RunMode == config.RunModeSimple {
		return []int64{0}
	}
	seen := make(map[int64]struct{}, len(account.Groups)+len(account.GroupIDs)+len(account.AccountGroups))
	bucketCap := len(account.Groups) + len(account.GroupIDs) + len(account.AccountGroups)
	if bucketCap <= 0 {
		bucketCap = 1
	}
	bucketIDs := make([]int64, 0, bucketCap)
	appendGroupID := func(groupID int64) {
		if groupID <= 0 {
			return
		}
		if _, exists := seen[groupID]; exists {
			return
		}
		seen[groupID] = struct{}{}
		bucketIDs = append(bucketIDs, groupID)
	}
	for _, group := range account.Groups {
		if group == nil {
			continue
		}
		appendGroupID(group.ID)
	}
	for _, groupID := range account.GroupIDs {
		appendGroupID(groupID)
	}
	for _, accountGroup := range account.AccountGroups {
		appendGroupID(accountGroup.GroupID)
	}
	if len(bucketIDs) == 0 {
		return []int64{0}
	}
	sort.Slice(bucketIDs, func(i, j int) bool { return bucketIDs[i] < bucketIDs[j] })
	return bucketIDs
}


func resolveWarmPoolGroupName(account *Account, groupID int64) string {
	if account == nil || groupID <= 0 {
		return ""
	}
	for _, group := range account.Groups {
		if group == nil || group.ID != groupID {
			continue
		}
		return group.Name
	}
	return ""
}




