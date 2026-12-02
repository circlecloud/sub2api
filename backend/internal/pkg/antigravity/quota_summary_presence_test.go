//go:build unit

package antigravity

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestQuotaSummaryRemainingFractionPresence(t *testing.T) {
	var summary QuotaSummaryResponse
	require.NoError(t, json.Unmarshal([]byte(`{"groups":[{"buckets":[{"bucketId":"missing"},{"bucketId":"null","remainingFraction":null},{"bucketId":"empty","remainingFraction":0},{"bucketId":"available","remainingFraction":1}]}]}`), &summary))
	buckets := summary.Groups[0].Buckets
	require.Nil(t, buckets[0].RemainingFraction)
	require.Nil(t, buckets[1].RemainingFraction)
	require.NotNil(t, buckets[2].RemainingFraction)
	require.Zero(t, *buckets[2].RemainingFraction)
	require.Equal(t, 1.0, *buckets[3].RemainingFraction)
}
