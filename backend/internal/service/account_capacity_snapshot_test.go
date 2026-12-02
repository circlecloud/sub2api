package service

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAccountCapacitySnapshotContainsOnlyRuntimeCapacityFields(t *testing.T) {
	activeSessions := 2
	currentRPM := 7
	payload, err := json.Marshal(AccountCapacitySnapshot{
		CurrentConcurrency: 3,
		ActiveSessions:     &activeSessions,
		CurrentRPM:         &currentRPM,
	})
	require.NoError(t, err)
	require.JSONEq(t, `{"current_concurrency":3,"active_sessions":2,"current_rpm":7}`, string(payload))
}
