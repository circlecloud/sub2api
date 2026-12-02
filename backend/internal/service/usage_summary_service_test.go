package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

type usageSummaryRepoStub struct {
	*usageBatchLogRepoStub
	filters    []usagestats.UsageLogFilters
	groupModes []bool
}

func (r *usageSummaryRepoStub) GetUserUsageSummary(_ context.Context, _ string, _ string, groupByAPIKey bool, filters usagestats.UsageLogFilters, _ int) ([]usagestats.UserUsageSummaryRow, *usagestats.UserUsageAggregate, bool, error) {
	r.filters = append(r.filters, filters)
	r.groupModes = append(r.groupModes, groupByAPIKey)
	apiKeyID := int64(88)
	empty := ""
	row := usagestats.UserUsageSummaryRow{Bucket: "2026-03-01", GroupID: 7, Model: "gpt-5", Requests: 2, TotalTokens: 30, ActualCost: 1.25}
	if groupByAPIKey {
		row.APIKeyID = &apiKeyID
		row.APIKeyName = &empty
	}
	return []usagestats.UserUsageSummaryRow{row}, &usagestats.UserUsageAggregate{Requests: 2, TotalTokens: 30, ActualCost: 1.25}, false, nil
}

func (r *usageSummaryRepoStub) GetUserUsageAPIKeyBreakdown(_ context.Context, filters usagestats.UsageLogFilters, _ int) ([]usagestats.UserUsageAPIKeyRow, *usagestats.UserUsageAggregate, bool, error) {
	r.filters = append(r.filters, filters)
	groupID := int64(7)
	if filters.GroupIDSet {
		groupID = filters.GroupID
	}
	return []usagestats.UserUsageAPIKeyRow{{GroupID: groupID, APIKeyID: 88, Requests: 2, Cost: 1.5}}, &usagestats.UserUsageAggregate{Requests: 2}, false, nil
}

func TestUsageSummaryServiceForcesUserAndKeepsTotalAcrossGrouping(t *testing.T) {
	repo := &usageSummaryRepoStub{usageBatchLogRepoStub: &usageBatchLogRepoStub{}}
	svc := NewUsageService(repo, nil, nil, nil)
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 2)
	filters := usagestats.UsageLogFilters{UserID: 999, StartTime: &start, EndTime: &end}

	plain, err := svc.GetUserUsageSummary(context.Background(), 42, "UTC", "day", false, filters)
	require.NoError(t, err)
	byKey, err := svc.GetUserUsageSummary(context.Background(), 42, "UTC", "day", true, filters)
	require.NoError(t, err)

	require.Equal(t, plain.Total, byKey.Total)
	require.Equal(t, []bool{false, true}, repo.groupModes)
	require.Equal(t, int64(42), repo.filters[0].UserID)
	require.Equal(t, int64(42), repo.filters[1].UserID)
	require.Equal(t, "Group #7", plain.Items[0].GroupName)
	require.Equal(t, "API Key #88", *byKey.Items[0].APIKeyName)
}

func TestUsageSummaryServiceAPIKeyBreakdownPreservesExplicitGroupZero(t *testing.T) {
	repo := &usageSummaryRepoStub{usageBatchLogRepoStub: &usageBatchLogRepoStub{}}
	svc := NewUsageService(repo, nil, nil, nil)
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 1)
	filters := usagestats.UsageLogFilters{UserID: 999, GroupID: 0, GroupIDSet: true, StartTime: &start, EndTime: &end}

	result, err := svc.GetUserUsageAPIKeyBreakdown(context.Background(), 42, filters)
	require.NoError(t, err)
	require.Equal(t, int64(42), repo.filters[0].UserID)
	require.Zero(t, repo.filters[0].GroupID)
	require.True(t, repo.filters[0].GroupIDSet)
	require.Equal(t, int64(0), result.Items[0].GroupID)
	require.Equal(t, "Ungrouped", result.Items[0].GroupName)
	require.Equal(t, "API Key #88", result.Items[0].APIKeyName)
	require.Equal(t, 1.5, result.Items[0].Cost)
}

func TestUsageSummaryServiceRangeLimits(t *testing.T) {
	repo := &usageSummaryRepoStub{usageBatchLogRepoStub: &usageBatchLogRepoStub{}}
	svc := NewUsageService(repo, nil, nil, nil)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	endHour := start.AddDate(0, 0, 32)
	_, err := svc.GetUserUsageSummary(context.Background(), 42, "UTC", "hour", false, usagestats.UsageLogFilters{StartTime: &start, EndTime: &endHour})
	require.ErrorIs(t, err, ErrUsageSummaryRangeTooLarge)

	endDay := start.AddDate(0, 0, 367)
	_, err = svc.GetUserUsageSummary(context.Background(), 42, "UTC", "day", false, usagestats.UsageLogFilters{StartTime: &start, EndTime: &endDay})
	require.ErrorIs(t, err, ErrUsageSummaryRangeTooLarge)
}
