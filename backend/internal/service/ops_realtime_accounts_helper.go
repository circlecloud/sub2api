package service

import (
	"sort"
)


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

