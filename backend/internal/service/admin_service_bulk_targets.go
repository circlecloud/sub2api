package service

import (
	"context"
	"errors"
	"sort"
	"strconv"
)

type bulkUpdateTargetPreviewer interface {
	PreviewBulkUpdateTargets(ctx context.Context, filter AccountBulkFilter) (*BulkAccountTargetPreview, error)
}

type bulkUpdateTargetResolver interface {
	ResolveBulkUpdateTargets(ctx context.Context, filter AccountBulkFilter) ([]BulkAccountTargetRef, error)
}

type bulkGroupBatchBinder interface {
	BindGroupsBatch(ctx context.Context, accountIDs []int64, groupIDs []int64) error
}

type bulkUpdateByFilterRepository interface {
	BulkUpdateByFilter(ctx context.Context, filter AccountBulkFilter, updates AccountBulkUpdate) (int64, error)
}

func (s *adminServiceImpl) PreviewBulkUpdateTargets(ctx context.Context, filter AccountBulkFilter) (*BulkAccountTargetPreview, error) {
	previewer, ok := s.accountRepo.(bulkUpdateTargetPreviewer)
	if !ok {
		return nil, errors.New("bulk update target preview is not supported")
	}
	return previewer.PreviewBulkUpdateTargets(ctx, filter)
}

func (s *adminServiceImpl) ResolveBulkUpdateTargets(ctx context.Context, filter AccountBulkFilter) ([]BulkAccountTargetRef, error) {
	resolver, ok := s.accountRepo.(bulkUpdateTargetResolver)
	if !ok {
		return nil, errors.New("bulk update target resolver is not supported")
	}
	return resolver.ResolveBulkUpdateTargets(ctx, filter)
}

func (s *adminServiceImpl) resolveBulkUpdateTargetsForInput(ctx context.Context, input *BulkUpdateAccountsInput) ([]int64, []string, error) {
	if input == nil {
		return nil, nil, errors.New("bulk update input is required")
	}
	if len(input.AccountIDs) > 0 {
		targetIDs := append([]int64(nil), input.AccountIDs...)
		if input.GroupIDs == nil || input.SkipMixedChannelCheck {
			return targetIDs, nil, nil
		}
		accounts, err := s.accountRepo.GetByIDs(ctx, targetIDs)
		if err != nil {
			return nil, nil, err
		}
		return targetIDs, uniqueBulkAccountPlatforms(accounts), nil
	}
	if input.Filters == nil {
		return nil, nil, nil
	}
	resolver, ok := s.accountRepo.(bulkUpdateTargetResolver)
	if !ok {
		return nil, nil, errors.New("bulk update target resolver is not supported")
	}
	targets, err := resolver.ResolveBulkUpdateTargets(ctx, *input.Filters)
	if err != nil {
		return nil, nil, err
	}
	ids := make([]int64, 0, len(targets))
	for _, target := range targets {
		if target.ID <= 0 {
			continue
		}
		ids = append(ids, target.ID)
	}
	return ids, uniqueBulkTargetPlatforms(targets), nil
}

func (s *adminServiceImpl) bindGroupsForBulkUpdate(ctx context.Context, accountIDs []int64, groupIDs []int64) error {
	if len(accountIDs) == 0 {
		return nil
	}
	if binder, ok := s.accountRepo.(bulkGroupBatchBinder); ok {
		return binder.BindGroupsBatch(ctx, accountIDs, groupIDs)
	}
	for _, accountID := range accountIDs {
		if accountID <= 0 {
			continue
		}
		if err := s.accountRepo.BindGroups(ctx, accountID, groupIDs); err != nil {
			return err
		}
	}
	return nil
}

func uniqueBulkTargetPlatforms(targets []BulkAccountTargetRef) []string {
	platforms := make([]string, 0, len(targets))
	seen := make(map[string]struct{}, len(targets))
	for _, target := range targets {
		if target.Platform == "" {
			continue
		}
		if _, ok := seen[target.Platform]; ok {
			continue
		}
		seen[target.Platform] = struct{}{}
		platforms = append(platforms, target.Platform)
	}
	sort.Strings(platforms)
	return platforms
}

func uniqueBulkAccountPlatforms(accounts []*Account) []string {
	platforms := make([]string, 0, len(accounts))
	seen := make(map[string]struct{}, len(accounts))
	for _, account := range accounts {
		if account == nil || account.Platform == "" {
			continue
		}
		if _, ok := seen[account.Platform]; ok {
			continue
		}
		seen[account.Platform] = struct{}{}
		platforms = append(platforms, account.Platform)
	}
	sort.Strings(platforms)
	return platforms
}

func (s *adminServiceImpl) checkBulkTargetMixedChannelRisk(ctx context.Context, targetPlatforms []string, groupIDs []int64) error {
	if len(targetPlatforms) == 0 || len(groupIDs) == 0 {
		return nil
	}

	rawByChannel := make(map[string]string, len(targetPlatforms))
	for _, platform := range targetPlatforms {
		channel := getAccountPlatform(platform)
		if channel == "" {
			continue
		}
		if _, ok := rawByChannel[channel]; !ok {
			rawByChannel[channel] = platform
		}
	}
	if len(rawByChannel) == 0 {
		return nil
	}

	if _, hasAntigravity := rawByChannel["Antigravity"]; hasAntigravity {
		if _, hasAnthropic := rawByChannel["Anthropic"]; hasAnthropic {
			return s.newBulkMixedChannelError(ctx, groupIDs[0], "Antigravity", "Anthropic")
		}
	}

	for _, platform := range rawByChannel {
		if err := s.checkMixedChannelRisk(ctx, 0, platform, groupIDs); err != nil {
			return err
		}
	}
	return nil
}

func (s *adminServiceImpl) newBulkMixedChannelError(ctx context.Context, groupID int64, currentPlatform, otherPlatform string) error {
	groupName := "Group " + strconv.FormatInt(groupID, 10)
	if s.groupRepo != nil && groupID > 0 {
		if group, err := s.groupRepo.GetByID(ctx, groupID); err == nil && group != nil && group.Name != "" {
			groupName = group.Name
		}
	}
	return &MixedChannelError{
		GroupID:         groupID,
		GroupName:       groupName,
		CurrentPlatform: currentPlatform,
		OtherPlatform:   otherPlatform,
	}
}
