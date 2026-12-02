package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAntigravityPredictionIntervalSQL(t *testing.T) {
	matcher := sqlmock.QueryMatcherFunc(func(expected, actual string) error {
		if err := (accountDisplayCostQueryMatcher{}).Match(expected, actual); err != nil {
			return err
		}
		for _, part := range []string{
			"ul.account_id = $1 AND ul.created_at >= $2 AND ul.created_at < $3",
			"LOWER(BTRIM(COALESCE(ul.upstream_model, ''))) LIKE 'gemini-4-argon%' THEN 'argon'",
			"LIKE 'gemini-%' THEN 'gemini'", "LIKE 'claude-%'", "LIKE 'gpt-%'", "ELSE 'unknown'",
			"COUNT(*) FILTER (WHERE ul.quota_family = $4)",
			"ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens",
			"COALESCE(ul.account_stats_cost, ul.total_cost) * COALESCE(ul.account_rate_multiplier, 1)",
			"SUM(ul.total_cost) FILTER (WHERE ul.quota_family = $4)",
			"COUNT(*) FILTER (WHERE ul.quota_family = 'unknown')",
			"COUNT(*) FILTER (WHERE ul.quota_family = 'argon')",
		} {
			if !strings.Contains(actual, part) {
				return fmt.Errorf("missing SQL clause: %s", part)
			}
		}
		if strings.Index(actual, "gemini-4-argon%") > strings.Index(actual, "gemini-%") {
			return errors.New("Argon must be classified before Gemini")
		}
		for _, forbidden := range []string{"ul.model", "requested_model", "BETWEEN", "ul.created_at <=", "NOW()"} {
			if strings.Contains(actual, forbidden) {
				return fmt.Errorf("unexpected SQL fallback/boundary: %s", forbidden)
			}
		}
		return nil
	})
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	defer db.Close()
	repo := newUsageLogRepositoryWithSQL(nil, db)
	ctx := context.Background()
	start := time.Date(2026, 11, 1, 0, 0, 0, 123456789, time.UTC)
	end := start.Add(time.Hour + time.Nanosecond)
	columns := []string{"requests", "tokens", "cost", "standard_cost", "user_cost", "unknown", "argon"}
	for _, tc := range []struct {
		name           string
		family         service.AntigravityUsageFamily
		independent    bool
		unknown, argon int64
		available      bool
	}{
		{"gemini independent", service.AntigravityUsageGemini, true, 0, 2, true},
		{"argon independent", service.AntigravityUsageArgon, true, 0, 2, true},
		{"third party independent", service.AntigravityUsageThirdParty, true, 0, 2, true},
		{"gemini without argon usage", service.AntigravityUsageGemini, false, 0, 0, true},
		{"unassigned argon", service.AntigravityUsageGemini, false, 0, 2, false},
		{"third party isolated", service.AntigravityUsageThirdParty, false, 0, 2, true},
		{"unknown actual upstream", service.AntigravityUsageGemini, true, 1, 0, false},
		{"empty actual upstream", service.AntigravityUsageArgon, true, 1, 0, false},
		{"unknown third party", service.AntigravityUsageThirdParty, true, 1, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock.ExpectQuery("antigravity interval").WithArgs(int64(71), start, end, string(tc.family)).WillReturnRows(sqlmock.NewRows(columns).AddRow(3, 300, 6, 3, 1.5, tc.unknown, tc.argon))
			stats, err := repo.GetAntigravityUsagePredictionInterval(ctx, 71, start, end, tc.family, tc.independent)
			require.NoError(t, err)
			if !tc.available {
				require.Nil(t, stats)
				return
			}
			require.EqualValues(t, 3, stats.Requests)
			require.EqualValues(t, 300, stats.Tokens)
			require.Equal(t, 6.0, stats.Cost)
			require.Equal(t, 3.0, stats.StandardCost)
			require.Equal(t, 1.5, stats.UserCost)
		})
	}
	mock.ExpectQuery("antigravity interval").WithArgs(int64(71), start, end, "argon").WillReturnRows(sqlmock.NewRows(columns).AddRow(0, 0, 0, 0, 0, 0, 0))
	empty, err := repo.GetAntigravityUsagePredictionInterval(ctx, 71, start, end, service.AntigravityUsageArgon, true)
	require.NoError(t, err)
	require.NotNil(t, empty)
	require.Zero(t, empty.Requests)
	mock.ExpectQuery("antigravity interval").WithArgs(int64(71), start, end, "argon").WillReturnError(errors.New("database unavailable"))
	stats, err := repo.GetAntigravityUsagePredictionInterval(ctx, 71, start, end, service.AntigravityUsageArgon, true)
	require.Error(t, err)
	require.Nil(t, stats)
	stats, err = repo.GetAntigravityUsagePredictionInterval(ctx, 71, start, end, "future", true)
	require.NoError(t, err)
	require.Nil(t, stats)
	resetAt := start.Add(5 * time.Hour)
	sampledAt := resetAt.Add(-time.Hour - time.Nanosecond)
	fiveHourStart := resetAt.Add(-5 * time.Hour)
	mock.ExpectQuery("antigravity 5h interval").WithArgs(int64(71), fiveHourStart, sampledAt, "gemini").WillReturnRows(sqlmock.NewRows(columns).AddRow(5, 500, 10, 5, 2.5, 0, 0))
	fiveHour, err := repo.GetAntigravityUsagePredictionInterval(ctx, 71, fiveHourStart, sampledAt, service.AntigravityUsageGemini, false)
	require.NoError(t, err)
	require.EqualValues(t, 5, fiveHour.Requests)
	for _, interval := range [][2]time.Time{{start, start}, {end, start}, {time.Time{}, end}} {
		_, err = repo.GetAntigravityUsagePredictionInterval(ctx, 71, interval[0], interval[1], service.AntigravityUsageGemini, true)
		require.Error(t, err)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}
