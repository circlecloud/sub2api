//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type groupCapacitySnapshotProviderStub struct {
	getSnapshotFn func(ctx context.Context, groupID int64) (GroupCapacityStaticSnapshot, error)
	snapshot      GroupCapacityStaticSnapshot
	err           error
	calls         []int64
}

func (s *groupCapacitySnapshotProviderStub) GetGroupCapacityStaticSnapshot(ctx context.Context, groupID int64) (GroupCapacityStaticSnapshot, error) {
	s.calls = append(s.calls, groupID)
	if s.getSnapshotFn != nil {
		return s.getSnapshotFn(ctx, groupID)
	}
	return s.snapshot, s.err
}

type groupCapacityRuntimeProviderStub struct {
	getUsageFn    func(ctx context.Context, snapshot GroupCapacityStaticSnapshot) (GroupCapacityRuntimeUsage, error)
	usage         GroupCapacityRuntimeUsage
	err           error
	calls         int
	lastSnapshot  GroupCapacityStaticSnapshot
	seenSnapshots []GroupCapacityStaticSnapshot
}

func (s *groupCapacityRuntimeProviderStub) GetGroupCapacityRuntimeUsage(ctx context.Context, snapshot GroupCapacityStaticSnapshot) (GroupCapacityRuntimeUsage, error) {
	s.calls++
	s.lastSnapshot = snapshot
	s.seenSnapshots = append(s.seenSnapshots, snapshot)
	if s.getUsageFn != nil {
		return s.getUsageFn(ctx, snapshot)
	}
	return s.usage, s.err
}

type groupCapacityAccountRepoStub struct {
	AccountRepository
	listSchedulableByGroupIDFn func(ctx context.Context, groupID int64) ([]Account, error)
}

func (s *groupCapacityAccountRepoStub) ListSchedulableByGroupID(ctx context.Context, groupID int64) ([]Account, error) {
	if s.listSchedulableByGroupIDFn != nil {
		return s.listSchedulableByGroupIDFn(ctx, groupID)
	}
	panic("unexpected ListSchedulableByGroupID call")
}

type groupCapacityBatchAccountRepoStub struct {
	groupCapacityAccountRepoStub
	rows      []GroupAccountCapacityRow
	requested []int64
}

func (s *groupCapacityBatchAccountRepoStub) ListSchedulableCapacityByGroupIDs(_ context.Context, groupIDs []int64) ([]GroupAccountCapacityRow, error) {
	s.requested = append([]int64(nil), groupIDs...)
	return append([]GroupAccountCapacityRow(nil), s.rows...), nil
}

type groupCapacityGroupRepoStub struct {
	GroupRepository
	groupIDs     []int64
	listCalls    int
	listActiveFn func(ctx context.Context) ([]Group, error)
}

func (s *groupCapacityGroupRepoStub) ListActiveIDs(context.Context) ([]int64, error) {
	s.listCalls++
	return append([]int64(nil), s.groupIDs...), nil
}

func (s *groupCapacityGroupRepoStub) ListActive(ctx context.Context) ([]Group, error) {
	if s.listActiveFn != nil {
		return s.listActiveFn(ctx)
	}
	groups := make([]Group, 0, len(s.groupIDs))
	for _, groupID := range s.groupIDs {
		groups = append(groups, Group{ID: groupID})
	}
	return groups, nil
}

type groupCapacityConcurrencyCacheStub struct {
	ConcurrencyCache
	counts    map[int64]int
	requested []int64
}

func (s *groupCapacityConcurrencyCacheStub) GetAccountConcurrencyBatch(_ context.Context, accountIDs []int64) (map[int64]int, error) {
	s.requested = append([]int64(nil), accountIDs...)
	out := make(map[int64]int, len(accountIDs))
	for _, id := range accountIDs {
		out[id] = s.counts[id]
	}
	return out, nil
}

type groupCapacitySessionLimitCacheStub struct {
	SessionLimitCache
	counts       map[int64]int
	requested    []int64
	idleTimeouts map[int64]time.Duration
}

func (s *groupCapacitySessionLimitCacheStub) GetActiveSessionCountBatch(_ context.Context, accountIDs []int64, idleTimeouts map[int64]time.Duration) (map[int64]int, error) {
	s.requested = append([]int64(nil), accountIDs...)
	s.idleTimeouts = make(map[int64]time.Duration, len(idleTimeouts))
	for id, timeout := range idleTimeouts {
		s.idleTimeouts[id] = timeout
	}
	out := make(map[int64]int, len(accountIDs))
	for _, id := range accountIDs {
		out[id] = s.counts[id]
	}
	return out, nil
}

type groupCapacityRPMCacheStub struct {
	RPMCache
	counts    map[int64]int
	requested []int64
}

func (s *groupCapacityRPMCacheStub) GetRPMBatch(_ context.Context, accountIDs []int64) (map[int64]int, error) {
	s.requested = append([]int64(nil), accountIDs...)
	out := make(map[int64]int, len(accountIDs))
	for _, id := range accountIDs {
		out[id] = s.counts[id]
	}
	return out, nil
}

func TestGetAllGroupCapacityBatchAggregatesRuntimeAndLimits(t *testing.T) {
	accountRepo := &groupCapacityBatchAccountRepoStub{
		rows: []GroupAccountCapacityRow{
			{
				GroupID:     10,
				AccountID:   1,
				Concurrency: 2,
				Extra: map[string]any{
					"max_sessions":                 3,
					"session_idle_timeout_minutes": 7,
					"base_rpm":                     11,
				},
			},
			{
				GroupID:     20,
				AccountID:   1,
				Concurrency: 2,
				Extra: map[string]any{
					"max_sessions":                 3,
					"session_idle_timeout_minutes": 7,
					"base_rpm":                     11,
				},
			},
			{
				GroupID:     20,
				AccountID:   2,
				Concurrency: 4,
				Extra: map[string]any{
					"max_sessions":                 1,
					"session_idle_timeout_minutes": 9,
					"base_rpm":                     13,
				},
			},
		},
	}
	groupRepo := &groupCapacityGroupRepoStub{groupIDs: []int64{10, 20}}
	concurrencyCache := &groupCapacityConcurrencyCacheStub{counts: map[int64]int{1: 1, 2: 2}}
	sessionCache := &groupCapacitySessionLimitCacheStub{counts: map[int64]int{1: 2, 2: 1}}
	rpmCache := &groupCapacityRPMCacheStub{counts: map[int64]int{1: 5, 2: 7}}
	svc := NewGroupCapacityService(
		accountRepo,
		groupRepo,
		NewConcurrencyService(concurrencyCache),
		sessionCache,
		rpmCache,
	)

	results, err := svc.GetAllGroupCapacity(context.Background())
	require.NoError(t, err)

	require.Equal(t, 1, groupRepo.listCalls)
	require.Equal(t, []int64{10, 20}, accountRepo.requested)
	require.Equal(t, []int64{1, 2}, concurrencyCache.requested)
	require.ElementsMatch(t, []int64{1, 2}, sessionCache.requested)
	require.ElementsMatch(t, []int64{1, 2}, rpmCache.requested)
	require.Equal(t, 7*time.Minute, sessionCache.idleTimeouts[1])
	require.Equal(t, 9*time.Minute, sessionCache.idleTimeouts[2])

	require.Equal(t, []GroupCapacitySummary{
		{
			GroupID:         10,
			ConcurrencyUsed: 1,
			ConcurrencyMax:  2,
			SessionsUsed:    2,
			SessionsMax:     3,
			RPMUsed:         5,
			RPMMax:          11,
		},
		{
			GroupID:         20,
			ConcurrencyUsed: 3,
			ConcurrencyMax:  6,
			SessionsUsed:    3,
			SessionsMax:     4,
			RPMUsed:         12,
			RPMMax:          24,
		},
	}, results)
}

func TestGetAllGroupCapacityBatchKeepsEmptyGroupRows(t *testing.T) {
	accountRepo := &groupCapacityBatchAccountRepoStub{
		rows: []GroupAccountCapacityRow{
			{GroupID: 20, AccountID: 2, Concurrency: 4},
		},
	}
	groupRepo := &groupCapacityGroupRepoStub{groupIDs: []int64{10, 20}}
	svc := NewGroupCapacityService(accountRepo, groupRepo, nil, nil, nil)

	results, err := svc.GetAllGroupCapacity(context.Background())
	require.NoError(t, err)

	require.Equal(t, []GroupCapacitySummary{
		{GroupID: 10},
		{GroupID: 20, ConcurrencyMax: 4},
	}, results)
}

func TestGroupCapacityService_GetGroupCapacity_UsesProvidersFirst(t *testing.T) {
	t.Parallel()

	snapshotProvider := &groupCapacitySnapshotProviderStub{
		snapshot: GroupCapacityStaticSnapshot{
			GroupID:        42,
			ConcurrencyMax: 12,
			SessionsMax:    8,
			RPMMax:         600,
		},
	}
	runtimeProvider := &groupCapacityRuntimeProviderStub{
		usage: GroupCapacityRuntimeUsage{
			GroupID:         42,
			ConcurrencyUsed: 3,
			ActiveSessions:  2,
			CurrentRPM:      90,
		},
	}
	accountRepo := &groupCapacityAccountRepoStub{}

	svc := NewGroupCapacityService(
		accountRepo,
		&groupCapacityGroupRepoStub{},
		nil,
		nil,
		nil,
		WithGroupCapacitySnapshotProvider(snapshotProvider),
		WithGroupCapacityRuntimeProvider(runtimeProvider),
	)

	summary, err := svc.getGroupCapacity(context.Background(), 42)
	require.NoError(t, err)
	require.Equal(t, GroupCapacitySummary{
		ConcurrencyUsed: 3,
		ConcurrencyMax:  12,
		SessionsUsed:    2,
		SessionsMax:     8,
		RPMUsed:         90,
		RPMMax:          600,
	}, summary)
	require.Equal(t, []int64{42}, snapshotProvider.calls)
	require.Equal(t, 1, runtimeProvider.calls)
	require.Equal(t, snapshotProvider.snapshot, runtimeProvider.lastSnapshot)
}

func TestGroupCapacityService_GetGroupCapacity_FallsBackToLegacy(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name             string
		snapshotProvider GroupCapacitySnapshotProvider
		runtimeProvider  GroupCapacityRuntimeProvider
	}{
		{
			name:             "providers missing",
			snapshotProvider: nil,
			runtimeProvider:  nil,
		},
		{
			name:             "snapshot provider unavailable",
			snapshotProvider: &groupCapacitySnapshotProviderStub{err: ErrGroupCapacityProviderUnavailable},
			runtimeProvider:  &groupCapacityRuntimeProviderStub{},
		},
		{
			name: "runtime provider unavailable",
			snapshotProvider: &groupCapacitySnapshotProviderStub{snapshot: GroupCapacityStaticSnapshot{
				GroupID:        7,
				ConcurrencyMax: 99,
				SessionsMax:    99,
				RPMMax:         99,
			}},
			runtimeProvider: &groupCapacityRuntimeProviderStub{err: ErrGroupCapacityProviderUnavailable},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			accountRepo := &groupCapacityAccountRepoStub{
				listSchedulableByGroupIDFn: func(ctx context.Context, groupID int64) ([]Account, error) {
					require.Equal(t, int64(7), groupID)
					return []Account{
						{
							ID:          101,
							Concurrency: 4,
							Extra: map[string]any{
								"max_sessions":                 3,
								"session_idle_timeout_minutes": 10,
								"base_rpm":                     120,
							},
						},
						{
							ID:          102,
							Concurrency: 2,
							Extra: map[string]any{
								"max_sessions":                 1,
								"session_idle_timeout_minutes": 7,
								"base_rpm":                     30,
							},
						},
					}, nil
				},
			}
			concurrencyCache := &groupCapacityConcurrencyCacheStub{counts: map[int64]int{101: 2, 102: 1}}
			sessionCache := &groupCapacitySessionLimitCacheStub{counts: map[int64]int{101: 1, 102: 1}}
			rpmCache := &groupCapacityRPMCacheStub{counts: map[int64]int{101: 80, 102: 15}}

			svc := NewGroupCapacityService(
				accountRepo,
				&groupCapacityGroupRepoStub{},
				NewConcurrencyService(concurrencyCache),
				sessionCache,
				rpmCache,
				WithGroupCapacitySnapshotProvider(tt.snapshotProvider),
				WithGroupCapacityRuntimeProvider(tt.runtimeProvider),
			)

			summary, err := svc.getGroupCapacity(context.Background(), 7)
			require.NoError(t, err)
			require.Equal(t, GroupCapacitySummary{
				ConcurrencyUsed: 3,
				ConcurrencyMax:  6,
				SessionsUsed:    2,
				SessionsMax:     4,
				RPMUsed:         95,
				RPMMax:          150,
			}, summary)
			require.Equal(t, []int64{101, 102}, concurrencyCache.requested)
			require.Equal(t, []int64{101, 102}, sessionCache.requested)
			require.Equal(t, []int64{101, 102}, rpmCache.requested)
			require.Equal(t, map[int64]time.Duration{
				101: 10 * time.Minute,
				102: 7 * time.Minute,
			}, sessionCache.idleTimeouts)
		})
	}
}

func TestGroupCapacityService_GetGroupCapacity_ProviderErrorPropagates(t *testing.T) {
	t.Parallel()

	t.Run("snapshot provider error", func(t *testing.T) {
		t.Parallel()

		expectedErr := context.DeadlineExceeded
		svc := NewGroupCapacityService(
			&groupCapacityAccountRepoStub{},
			&groupCapacityGroupRepoStub{},
			nil,
			nil,
			nil,
			WithGroupCapacitySnapshotProvider(&groupCapacitySnapshotProviderStub{err: expectedErr}),
			WithGroupCapacityRuntimeProvider(&groupCapacityRuntimeProviderStub{}),
		)

		_, err := svc.getGroupCapacity(context.Background(), 42)
		require.ErrorIs(t, err, expectedErr)
	})

	t.Run("runtime provider error", func(t *testing.T) {
		t.Parallel()

		expectedErr := context.Canceled
		snapshotProvider := &groupCapacitySnapshotProviderStub{snapshot: GroupCapacityStaticSnapshot{
			GroupID:        42,
			ConcurrencyMax: 12,
			SessionsMax:    8,
			RPMMax:         600,
		}}
		runtimeProvider := &groupCapacityRuntimeProviderStub{err: expectedErr}
		svc := NewGroupCapacityService(
			&groupCapacityAccountRepoStub{},
			&groupCapacityGroupRepoStub{},
			nil,
			nil,
			nil,
			WithGroupCapacitySnapshotProvider(snapshotProvider),
			WithGroupCapacityRuntimeProvider(runtimeProvider),
		)

		_, err := svc.getGroupCapacity(context.Background(), 42)
		require.ErrorIs(t, err, expectedErr)
		require.Equal(t, 1, runtimeProvider.calls)
	})
}

func TestGroupCapacityService_GetAllGroupCapacity_SkipsErroredGroups(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name             string
		snapshotProvider GroupCapacitySnapshotProvider
		runtimeProvider  GroupCapacityRuntimeProvider
	}{
		{
			name:             "snapshot provider error",
			snapshotProvider: &groupCapacitySnapshotProviderStub{err: context.DeadlineExceeded},
			runtimeProvider:  &groupCapacityRuntimeProviderStub{},
		},
		{
			name: "runtime provider error",
			snapshotProvider: &groupCapacitySnapshotProviderStub{snapshot: GroupCapacityStaticSnapshot{
				GroupID:        42,
				ConcurrencyMax: 12,
				SessionsMax:    8,
				RPMMax:         600,
			}},
			runtimeProvider: &groupCapacityRuntimeProviderStub{err: context.Canceled},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			groupRepo := &groupCapacityGroupRepoStub{groupIDs: []int64{42, 43}}
			snapshotProvider := tt.snapshotProvider
			runtimeProvider := tt.runtimeProvider
			if snapshotProvider == nil {
				snapshotProvider = &groupCapacitySnapshotProviderStub{}
			}
			if runtimeProvider == nil {
				runtimeProvider = &groupCapacityRuntimeProviderStub{}
			}
			if snapshotStub, ok := snapshotProvider.(*groupCapacitySnapshotProviderStub); ok {
				snapshotStub.getSnapshotFn = func(ctx context.Context, groupID int64) (GroupCapacityStaticSnapshot, error) {
					if groupID == 43 {
						return GroupCapacityStaticSnapshot{GroupID: 43, ConcurrencyMax: 2, SessionsMax: 1, RPMMax: 50}, nil
					}
					return snapshotStub.snapshot, snapshotStub.err
				}
			}
			if runtimeStub, ok := runtimeProvider.(*groupCapacityRuntimeProviderStub); ok {
				runtimeStub.getUsageFn = func(ctx context.Context, snapshot GroupCapacityStaticSnapshot) (GroupCapacityRuntimeUsage, error) {
					if snapshot.GroupID == 43 {
						return GroupCapacityRuntimeUsage{GroupID: 43, ConcurrencyUsed: 1, ActiveSessions: 1, CurrentRPM: 20}, nil
					}
					return runtimeStub.usage, runtimeStub.err
				}
			}
			svc := NewGroupCapacityService(
				&groupCapacityAccountRepoStub{},
				groupRepo,
				nil,
				nil,
				nil,
				WithGroupCapacitySnapshotProvider(snapshotProvider),
				WithGroupCapacityRuntimeProvider(runtimeProvider),
			)

			results, err := svc.GetAllGroupCapacity(context.Background())
			require.NoError(t, err)
			require.Equal(t, []GroupCapacitySummary{{
				GroupID:         43,
				ConcurrencyUsed: 1,
				ConcurrencyMax:  2,
				SessionsUsed:    1,
				SessionsMax:     1,
				RPMUsed:         20,
				RPMMax:          50,
			}}, results)
		})
	}
}

func TestGroupCapacityService_GetAllGroupCapacity_AggregatesByGroup(t *testing.T) {
	t.Parallel()

	groupRepo := &groupCapacityGroupRepoStub{groupIDs: []int64{11, 12}}
	snapshotProvider := &groupCapacitySnapshotProviderStub{
		getSnapshotFn: func(ctx context.Context, groupID int64) (GroupCapacityStaticSnapshot, error) {
			switch groupID {
			case 11:
				return GroupCapacityStaticSnapshot{GroupID: 11, ConcurrencyMax: 2, SessionsMax: 3, RPMMax: 100}, nil
			case 12:
				return GroupCapacityStaticSnapshot{GroupID: 12, ConcurrencyMax: 5, SessionsMax: 4, RPMMax: 150}, nil
			default:
				return GroupCapacityStaticSnapshot{}, nil
			}
		},
	}
	runtimeProvider := &groupCapacityRuntimeProviderStub{
		getUsageFn: func(ctx context.Context, snapshot GroupCapacityStaticSnapshot) (GroupCapacityRuntimeUsage, error) {
			switch snapshot.GroupID {
			case 11:
				return GroupCapacityRuntimeUsage{GroupID: 11, ConcurrencyUsed: 1, ActiveSessions: 2, CurrentRPM: 40}, nil
			case 12:
				return GroupCapacityRuntimeUsage{GroupID: 12, ConcurrencyUsed: 3, ActiveSessions: 1, CurrentRPM: 60}, nil
			default:
				return GroupCapacityRuntimeUsage{}, nil
			}
		},
	}

	svc := NewGroupCapacityService(
		&groupCapacityAccountRepoStub{},
		groupRepo,
		nil,
		nil,
		nil,
		WithGroupCapacitySnapshotProvider(snapshotProvider),
		WithGroupCapacityRuntimeProvider(runtimeProvider),
	)

	results, err := svc.GetAllGroupCapacity(context.Background())
	require.NoError(t, err)
	require.Equal(t, []GroupCapacitySummary{
		{
			GroupID:         11,
			ConcurrencyUsed: 1,
			ConcurrencyMax:  2,
			SessionsUsed:    2,
			SessionsMax:     3,
			RPMUsed:         40,
			RPMMax:          100,
		},
		{
			GroupID:         12,
			ConcurrencyUsed: 3,
			ConcurrencyMax:  5,
			SessionsUsed:    1,
			SessionsMax:     4,
			RPMUsed:         60,
			RPMMax:          150,
		},
	}, results)
	require.Equal(t, []int64{11, 12}, snapshotProvider.calls)
	require.Len(t, runtimeProvider.seenSnapshots, 2)
	require.Equal(t, int64(11), runtimeProvider.seenSnapshots[0].GroupID)
	require.Equal(t, int64(12), runtimeProvider.seenSnapshots[1].GroupID)
}
