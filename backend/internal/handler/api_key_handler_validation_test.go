//go:build unit

package handler

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAPIKeyRequestLimitsJSONAndValidation(t *testing.T) {
	for _, raw := range []string{`{}`, `{"concurrency_limit":0,"rpm_limit":2147483647}`} {
		var create CreateAPIKeyRequest
		var update UpdateAPIKeyRequest
		require.NoError(t, json.Unmarshal([]byte(raw), &create))
		require.NoError(t, json.Unmarshal([]byte(raw), &update))
		require.NoError(t, validateAPIKeyCreateRequest(create))
		require.NoError(t, validateAPIKeyUpdateRequest(update))
		if raw == `{}` {
			require.Nil(t, create.ConcurrencyLimit)
			require.Nil(t, create.RPMLimit)
			require.Nil(t, update.ConcurrencyLimit)
			require.Nil(t, update.RPMLimit)
		} else {
			require.Zero(t, *create.ConcurrencyLimit)
			require.Equal(t, 2147483647, *create.RPMLimit)
			require.Zero(t, *update.ConcurrencyLimit)
			require.Equal(t, 2147483647, *update.RPMLimit)
		}
	}
	for _, field := range []string{"concurrency_limit", "rpm_limit"} {
		for _, value := range []string{`null`, `"1"`, `true`, `[]`, `{}`, `1.5`, `1.0`, `1e0`, `-1`, `2147483648`, `9007199254740993`} {
			raw := []byte(fmt.Sprintf(`{"%s":%s}`, field, value))
			var create CreateAPIKeyRequest
			var update UpdateAPIKeyRequest
			if err := json.Unmarshal(raw, &create); err == nil {
				require.Error(t, validateAPIKeyCreateRequest(create), string(raw))
			}
			if err := json.Unmarshal(raw, &update); err == nil {
				require.Error(t, validateAPIKeyUpdateRequest(update), string(raw))
			}
		}
	}
}

func TestValidateAPIKeyCreateRequest(t *testing.T) {
	zero, large, negative, nan, inf := 0.0, 1e100, -1.0, math.NaN(), math.Inf(1)
	positiveDays, zeroDays, negativeDays := 1, 0, -1
	require.NoError(t, validateAPIKeyCreateRequest(CreateAPIKeyRequest{}))
	require.NoError(t, validateAPIKeyCreateRequest(CreateAPIKeyRequest{Quota: &zero, RateLimit5h: &large, ExpiresInDays: &positiveDays}))

	for _, req := range []CreateAPIKeyRequest{
		{Quota: &negative},
		{Quota: &nan},
		{RateLimit5h: &inf},
		{RateLimit1d: &negative},
		{RateLimit7d: &negative},
		{ExpiresInDays: &zeroDays},
		{ExpiresInDays: &negativeDays},
	} {
		require.Error(t, validateAPIKeyCreateRequest(req))
	}
}

func TestValidateAPIKeyUpdateRequest(t *testing.T) {
	zero, large, negative, nan, inf := 0.0, 1e100, -1.0, math.NaN(), math.Inf(-1)
	require.NoError(t, validateAPIKeyUpdateRequest(UpdateAPIKeyRequest{Quota: &zero, RateLimit7d: &large}))

	for _, req := range []UpdateAPIKeyRequest{
		{Quota: &negative},
		{RateLimit5h: &nan},
		{RateLimit1d: &inf},
		{RateLimit7d: &negative},
	} {
		require.Error(t, validateAPIKeyUpdateRequest(req))
	}
}
