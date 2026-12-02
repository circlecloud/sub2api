//go:build unit

package service

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/stretchr/testify/require"
)

func TestBuildQuotaGroupsMissingRatiosAndBucketMetadata(t *testing.T) {
	var summary antigravity.QuotaSummaryResponse
	require.NoError(t, json.Unmarshal([]byte(`{"groups":[
		{"displayName":"unknown","buckets":[{"bucketId":"gemini-weekly","window":"weekly"},{"bucketId":"gemini-5h","window":"5h","remainingFraction":null}]},
		{"displayName":"Argon","buckets":[{"bucketId":"gemini-argon-weekly","window":"weekly","remainingFraction":0,"resetTime":"2026-11-11T15:52:48Z"},{"bucketId":"gemini-argon-5h","window":"5h","remainingFraction":1}]},
		{"displayName":"future","buckets":[{"bucketId":"future-monthly","window":"monthly","remainingFraction":0.5}]}
	]}`), &summary))
	groups := buildAntigravityQuotaGroups(&summary)
	require.Len(t, groups, 2, "all-unknown groups cannot hide model fallback")
	require.Equal(t, "gemini-argon", groups[0].Key)
	require.Equal(t, "gemini-argon-5h", groups[0].Windows[0].BucketID)
	require.Equal(t, 300, *groups[0].Windows[0].WindowMinutes)
	require.Zero(t, groups[0].Windows[0].Utilization)
	require.Equal(t, "gemini-argon-weekly", groups[0].Windows[1].BucketID)
	require.Equal(t, 10080, *groups[0].Windows[1].WindowMinutes)
	require.Equal(t, 100.0, groups[0].Windows[1].Utilization)
	require.Nil(t, groups[0].Windows[1].UtilizationSampledAt, "building display data alone is not a real upstream observation")
	require.Nil(t, groups[1].Windows[0].WindowMinutes)
}
