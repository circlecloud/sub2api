package service

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOpenAISessionCapacity(t *testing.T) {
	cfg := DefaultOpenAISessionSchedulingSettings()
	require.NoError(t, cfg.Validate())
	require.Equal(t, OpenAISchedulingDefault, cfg.Mode)
	require.EqualValues(t, 15, cfg.Capacity(10))
	require.EqualValues(t, 4, cfg.Capacity(3))
	require.EqualValues(t, 1, cfg.Capacity(0))
	cfg.CapacityRatio = math.MaxFloat64
	require.EqualValues(t, 1<<53-1, cfg.Capacity(10))
	for _, ratio := range []float64{0, -1, math.Inf(1), math.NaN()} {
		cfg.CapacityRatio = ratio
		require.Error(t, cfg.Validate())
	}
	cfg = DefaultOpenAISessionSchedulingSettings()
	cfg.RenewalSeconds = 0
	require.NoError(t, cfg.Validate())
	cfg.TTLSeconds = 0
	require.Error(t, cfg.Validate())
}

func TestOpenAISessionCandidateOrder(t *testing.T) {
	old, recent := time.Unix(10, 0), time.Unix(20, 0)
	accounts := []*Account{
		{ID: 3, Priority: 1, LastUsedAt: &old},
		{ID: 2, Priority: 1, LastUsedAt: &recent},
		{ID: 4, Priority: 1},
		{ID: 5, Priority: 0, LastUsedAt: &recent},
	}
	ids := func() []int64 {
		result := []int64{}
		for _, a := range accounts {
			result = append(result, a.ID)
		}
		return result
	}
	sortOpenAISessionCandidates(accounts, OpenAISchedulingLoadBalance)
	require.Equal(t, []int64{3, 2, 4, 5}, ids())
	sortOpenAISessionCandidates(accounts, OpenAISchedulingLRU)
	require.Equal(t, []int64{5, 4, 3, 2}, ids())
	sortOpenAISessionCandidates(accounts, OpenAISchedulingSingleFirst)
	require.Equal(t, []int64{5, 2, 3, 4}, ids())
}
