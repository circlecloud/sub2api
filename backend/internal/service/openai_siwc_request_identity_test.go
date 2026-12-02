package service

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func siwcRequestIdentityTestSnapshot(accountID int64, epoch string) *OpenAISiwcAuthSnapshot {
	return &OpenAISiwcAuthSnapshot{Account: &Account{ID: accountID}, CredentialEpoch: epoch}
}

func siwcRequestIdentityTestCacheKey(t *testing.T, identity openAISiwcRequestIdentity, raw string) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"model": "siwc-model", "input": "hello", "prompt_cache_key": raw})
	require.NoError(t, err)
	out, err := identity.isolatePromptCacheKey(body)
	require.NoError(t, err)
	return gjson.GetBytes(out, "prompt_cache_key").String()
}

func TestSIWCRequestIdentity_StableAndIsolated(t *testing.T) {
	tests := []struct {
		name                string
		apiKeyID, accountID int64
		epoch, raw          string
	}{
		{name: "base", apiKeyID: 7, accountID: 19, epoch: "epoch", raw: "shared"},
		{name: "API key", apiKeyID: 8, accountID: 19, epoch: "epoch", raw: "shared"},
		{name: "account", apiKeyID: 7, accountID: 20, epoch: "epoch", raw: "shared"},
		{name: "credential epoch", apiKeyID: 7, accountID: 19, epoch: "epoch-next", raw: "shared"},
		{name: "original value", apiKeyID: 7, accountID: 19, epoch: "epoch", raw: "different"},
	}
	cacheKeys, sessionIDs := map[string]bool{}, map[string]bool{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			identity := newOpenAISiwcRequestIdentity(tt.apiKeyID, siwcRequestIdentityTestSnapshot(tt.accountID, tt.epoch))
			cacheKey := siwcRequestIdentityTestCacheKey(t, identity, tt.raw)
			require.Equal(t, cacheKey, siwcRequestIdentityTestCacheKey(t, identity, tt.raw))
			require.Regexp(t, `^[0-9a-f]{64}$`, cacheKey)
			decoded, err := hex.DecodeString(cacheKey)
			require.NoError(t, err)
			require.Len(t, decoded, 32)
			require.False(t, cacheKeys[cacheKey])
			cacheKeys[cacheKey] = true

			headers := http.Header{"session_id": {tt.raw}}
			sessionID := identity.sessionID(headers)
			require.Equal(t, sessionID, identity.sessionID(headers))
			require.Equal(t, sessionID, identity.sessionID(http.Header{"Session-Id": {tt.raw}}))
			require.Regexp(t, `^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`, sessionID)
			parsed, err := uuid.Parse(sessionID)
			require.NoError(t, err)
			require.Equal(t, uuid.RFC4122, parsed.Variant())
			require.EqualValues(t, 4, parsed.Version())
			require.False(t, sessionIDs[sessionID])
			sessionIDs[sessionID] = true
		})
	}
}

func TestSIWCRequestIdentity_VersionedEncodingVector(t *testing.T) {
	identity := newOpenAISiwcRequestIdentity(7, siwcRequestIdentityTestSnapshot(19, "epoch"))
	require.Equal(t, "7dac507b4adc3dd0bf6861bab81898c56eaac1ce73a7e3118227a7e5a558fcba", siwcRequestIdentityTestCacheKey(t, identity, "shared"))
	require.Equal(t, "7bee02aa-3407-4f85-a13c-1d46c2489fc3", identity.sessionID(http.Header{"session_id": {"shared"}}))
}

func TestSIWCRequestIdentity_SegmentBoundariesAndPurpose(t *testing.T) {
	first := newOpenAISiwcRequestIdentity(1, siwcRequestIdentityTestSnapshot(23, "epoch"))
	second := newOpenAISiwcRequestIdentity(12, siwcRequestIdentityTestSnapshot(3, "epoch"))
	require.NotEqual(t, siwcRequestIdentityTestCacheKey(t, first, "same"), siwcRequestIdentityTestCacheKey(t, second, "same"))

	first = newOpenAISiwcRequestIdentity(7, siwcRequestIdentityTestSnapshot(19, "epoch"))
	second = newOpenAISiwcRequestIdentity(7, siwcRequestIdentityTestSnapshot(19, "epoch:part"))
	require.NotEqual(t, siwcRequestIdentityTestCacheKey(t, first, "part:seed"), siwcRequestIdentityTestCacheKey(t, second, "seed"))
	firstDigest, secondDigest := first.digest("prompt_cache_key", "shared"), first.digest("session_id", "shared")
	require.NotEqual(t, firstDigest, secondDigest)
}

func TestSIWCRequestIdentity_MissingIdentityOmitsCallerIdentifiers(t *testing.T) {
	tests := []struct {
		name     string
		apiKeyID int64
		snapshot *OpenAISiwcAuthSnapshot
	}{
		{name: "internal request", snapshot: siwcRequestIdentityTestSnapshot(19, "epoch")},
		{name: "negative API key", apiKeyID: -1, snapshot: siwcRequestIdentityTestSnapshot(19, "epoch")},
		{name: "missing snapshot", apiKeyID: 7},
		{name: "missing account", apiKeyID: 7, snapshot: &OpenAISiwcAuthSnapshot{CredentialEpoch: "epoch"}},
		{name: "zero account", apiKeyID: 7, snapshot: siwcRequestIdentityTestSnapshot(0, "epoch")},
		{name: "negative account", apiKeyID: 7, snapshot: siwcRequestIdentityTestSnapshot(-1, "epoch")},
		{name: "missing epoch", apiKeyID: 7, snapshot: siwcRequestIdentityTestSnapshot(19, "")},
		{name: "blank epoch", apiKeyID: 7, snapshot: siwcRequestIdentityTestSnapshot(19, " \t\n")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			identity := newOpenAISiwcRequestIdentity(tt.apiKeyID, tt.snapshot)
			body := []byte(`{"model":"siwc-model","input":"hello","prompt_cache_key":"caller-cache","store":false,"stream":true}`)
			before := bytes.Clone(body)
			out, err := identity.isolatePromptCacheKey(body)
			require.NoError(t, err)
			require.False(t, gjson.GetBytes(out, "prompt_cache_key").Exists())
			require.Equal(t, "siwc-model", gjson.GetBytes(out, "model").String())
			require.Equal(t, "hello", gjson.GetBytes(out, "input").String())
			require.True(t, gjson.GetBytes(out, "stream").Bool())
			require.Equal(t, "", identity.sessionID(http.Header{"session_id": {"caller-session"}}))
			require.Equal(t, before, body)
		})
	}
}

func TestSIWCRequestIdentity_PromptCacheKeyFields(t *testing.T) {
	identity := newOpenAISiwcRequestIdentity(7, siwcRequestIdentityTestSnapshot(19, "epoch"))
	t.Run("absent", func(t *testing.T) {
		body := []byte(` { "input" : "hello" } `)
		out, err := identity.isolatePromptCacheKey(body)
		require.NoError(t, err)
		require.Equal(t, body, out)
	})
	t.Run("empty", func(t *testing.T) {
		out, err := identity.isolatePromptCacheKey([]byte(`{"prompt_cache_key":"","input":"hello"}`))
		require.NoError(t, err)
		require.False(t, gjson.GetBytes(out, "prompt_cache_key").Exists())
	})
	for _, raw := range []string{" ", "  ", "caller", " caller ", "调用方缓存", "cache\x00key"} {
		t.Run("string "+raw, func(t *testing.T) {
			cacheKey := siwcRequestIdentityTestCacheKey(t, identity, raw)
			require.NotEmpty(t, cacheKey)
			require.NotEqual(t, raw, cacheKey)
		})
	}
	require.NotEqual(t, siwcRequestIdentityTestCacheKey(t, identity, "caller"), siwcRequestIdentityTestCacheKey(t, identity, " caller "))
	for _, raw := range []string{"null", "42", "false", "{}", "[]"} {
		t.Run("non-string "+raw, func(t *testing.T) {
			body := []byte(`{"input":"hello","prompt_cache_key":` + raw + `}`)
			before := bytes.Clone(body)
			for _, candidate := range []openAISiwcRequestIdentity{identity, {}} {
				out, err := candidate.isolatePromptCacheKey(body)
				require.Nil(t, out)
				var protocol *OpenAISiwcProtocolError
				require.ErrorAs(t, err, &protocol)
				require.Equal(t, "prompt_cache_key", protocol.Param)
				require.Equal(t, http.StatusBadRequest, protocol.StatusCode)
			}
			require.Equal(t, before, body)
		})
	}
	t.Run("escaped property", func(t *testing.T) {
		out, err := identity.isolatePromptCacheKey([]byte(`{"prompt\u005fcache_key":"caller"}`))
		require.NoError(t, err)
		require.Equal(t, siwcRequestIdentityTestCacheKey(t, identity, "caller"), gjson.GetBytes(out, "prompt_cache_key").String())
		require.NotContains(t, string(out), "caller")
	})
	t.Run("duplicate JSON property uses the existing decoder's final value", func(t *testing.T) {
		out, err := identity.isolatePromptCacheKey([]byte(`{"prompt_cache_key":"first","prompt\u005fcache_key":"last"}`))
		require.NoError(t, err)
		require.Equal(t, siwcRequestIdentityTestCacheKey(t, identity, "last"), gjson.GetBytes(out, "prompt_cache_key").String())
		require.NotContains(t, string(out), "first")
		require.NotContains(t, string(out), "last")
	})
}

func TestSIWCRequestIdentity_InvalidBody(t *testing.T) {
	identity := newOpenAISiwcRequestIdentity(7, siwcRequestIdentityTestSnapshot(19, "epoch"))
	for _, raw := range []string{"", "null", "[]", `"text"`, "42", "false", `{"prompt_cache_key":`, `{} {}`} {
		t.Run(raw, func(t *testing.T) {
			out, err := identity.isolatePromptCacheKey([]byte(raw))
			require.Nil(t, out)
			var protocol *OpenAISiwcProtocolError
			require.ErrorAs(t, err, &protocol)
			require.Equal(t, "body", protocol.Param)
		})
	}
}

func TestSIWCRequestIdentity_SessionHeaderValidation(t *testing.T) {
	identity := newOpenAISiwcRequestIdentity(7, siwcRequestIdentityTestSnapshot(19, "epoch"))
	tests := []struct {
		name    string
		headers http.Header
		valid   bool
	}{
		{name: "absent"},
		{name: "nil values", headers: http.Header{"session_id": nil}},
		{name: "empty values", headers: http.Header{"Session-Id": {}}},
		{name: "underscore", headers: http.Header{"session_id": {"session"}}, valid: true},
		{name: "hyphen", headers: http.Header{"Session-Id": {"session"}}, valid: true},
		{name: "direct lowercase map", headers: http.Header{"session-id": {"session"}}, valid: true},
		{name: "direct mixed case map", headers: http.Header{"sEsSiOn_Id": {"session"}}, valid: true},
		{name: "one byte", headers: http.Header{"SESSION-ID": {"!"}}, valid: true},
		{name: "256 bytes", headers: http.Header{"session_id": {strings.Repeat("~", 256)}}, valid: true},
		{name: "visible punctuation", headers: http.Header{"Session-Id": {"!,:;~"}}, valid: true},
		{name: "empty alias has no value", headers: http.Header{"session_id": nil, "Session-Id": {"session"}}, valid: true},
		{name: "empty string", headers: http.Header{"session_id": {""}}},
		{name: "257 bytes", headers: http.Header{"session_id": {strings.Repeat("a", 257)}}},
		{name: "leading space", headers: http.Header{"session_id": {" session"}}},
		{name: "trailing space", headers: http.Header{"session_id": {"session "}}},
		{name: "only space", headers: http.Header{"session_id": {" "}}},
		{name: "tab", headers: http.Header{"session_id": {"session\t"}}},
		{name: "CRLF", headers: http.Header{"session_id": {"session\r\nother"}}},
		{name: "NUL", headers: http.Header{"session_id": {"session\x00"}}},
		{name: "DEL", headers: http.Header{"session_id": {"session\x7f"}}},
		{name: "non-ASCII", headers: http.Header{"session_id": {"会话"}}},
		{name: "invalid UTF-8", headers: http.Header{"session_id": {"session\xff"}}},
		{name: "same duplicate values", headers: http.Header{"session_id": {"session", "session"}}},
		{name: "different duplicate values", headers: http.Header{"session_id": {"first", "second"}}},
		{name: "same aliases", headers: http.Header{"session_id": {"session"}, "Session-Id": {"session"}}},
		{name: "conflicting aliases", headers: http.Header{"session_id": {"first"}, "Session-Id": {"second"}}},
		{name: "noncanonical duplicates", headers: http.Header{"Session-Id": {"session"}, "session-id": {"session"}}},
		{name: "mixed-case duplicates", headers: http.Header{"session_id": {"session"}, "SESSION_ID": {"session"}}},
		{name: "empty duplicate value", headers: http.Header{"session_id": {"session", ""}}},
		{name: "unicode header name", headers: http.Header{"ſession-id": {"session"}}},
		{name: "different header", headers: http.Header{"X-Session-Id": {"session"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := tt.headers.Clone()
			got := identity.sessionID(tt.headers)
			if tt.valid {
				_, err := uuid.Parse(got)
				require.NoError(t, err)
			} else {
				require.Empty(t, got)
			}
			require.Equal(t, before, tt.headers)
		})
	}
}

func TestSIWCRequestIdentity_DoesNotMutateInputsOrOtherFields(t *testing.T) {
	identity := newOpenAISiwcRequestIdentity(7, siwcRequestIdentityTestSnapshot(19, "epoch"))
	for _, raw := range []string{
		`{"model":"m","input":[],"prompt_cache_key":"caller","large":900719925474099312345,"nested":{"prompt_cache_key":"nested-original","tools":[{"type":"custom","format":{"type":"text"}}]},"previous_response_id":"resp_same_connection","stream":true}`,
		`{"model":"m","input":[],"large":900719925474099312345}`,
	} {
		body := make([]byte, len(raw), len(raw)+1024)
		copy(body, raw)
		before := bytes.Clone(body)
		out, err := identity.isolatePromptCacheKey(body)
		require.NoError(t, err)
		require.Equal(t, before, body)
		var originalFields, outputFields map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(body, &originalFields))
		require.NoError(t, json.Unmarshal(out, &outputFields))
		delete(originalFields, "prompt_cache_key")
		delete(outputFields, "prompt_cache_key")
		require.Equal(t, originalFields, outputFields)
		out[0] = '['
		require.Equal(t, before, body, "even the unchanged result must not share the caller's buffer")
	}
}

func TestSIWCRequestIdentity_CopiesAuthoritativeSnapshot(t *testing.T) {
	snapshot := siwcRequestIdentityTestSnapshot(19, "epoch")
	identity := newOpenAISiwcRequestIdentity(7, snapshot)
	cacheKey := siwcRequestIdentityTestCacheKey(t, identity, "caller")
	headers := http.Header{"Session-Id": {"caller"}}
	sessionID := identity.sessionID(headers)
	snapshot.Account.ID = 20
	snapshot.CredentialEpoch = "new-epoch"
	require.Equal(t, cacheKey, siwcRequestIdentityTestCacheKey(t, identity, "caller"))
	require.Equal(t, sessionID, identity.sessionID(headers))
	freshIdentity := newOpenAISiwcRequestIdentity(7, snapshot)
	require.NotEqual(t, cacheKey, siwcRequestIdentityTestCacheKey(t, freshIdentity, "caller"))
	require.NotEqual(t, sessionID, freshIdentity.sessionID(headers))
}

func TestSIWCRequestIdentity_AlwaysTransformsOriginalIdentifiers(t *testing.T) {
	identity := newOpenAISiwcRequestIdentity(7, siwcRequestIdentityTestSnapshot(19, "epoch"))
	cacheKey := siwcRequestIdentityTestCacheKey(t, identity, "original")
	sessionID := identity.sessionID(http.Header{"session_id": {"original"}})
	for _, fake := range []string{"siwc:v1:caller", "siwc_cache_v1_" + strings.Repeat("a", 64), cacheKey, sessionID} {
		require.NotEqual(t, fake, siwcRequestIdentityTestCacheKey(t, identity, fake))
		require.NotEqual(t, fake, identity.sessionID(http.Header{"Session-Id": {fake}}))
	}
	require.Equal(t, cacheKey, siwcRequestIdentityTestCacheKey(t, identity, "original"), "retries derive from the original identifier")
	require.Equal(t, sessionID, identity.sessionID(http.Header{"session_id": {"original"}}))
}

func TestSIWCRequestIdentity_PreservesProtocolValidationAndNormalization(t *testing.T) {
	identity := newOpenAISiwcRequestIdentity(7, siwcRequestIdentityTestSnapshot(19, "epoch"))
	body := []byte(`{"model":"m","input":"hello","prompt_cache_key":"caller"}`)
	once, err := NormalizeOpenAISiwcRequest(body, OpenAISiwcResponsesRequest)
	require.NoError(t, err)
	twice, err := NormalizeOpenAISiwcRequest(once, OpenAISiwcResponsesRequest)
	require.NoError(t, err)
	require.Equal(t, "caller", gjson.GetBytes(twice, "prompt_cache_key").String())
	firstIsolated, err := identity.isolatePromptCacheKey(once)
	require.NoError(t, err)
	secondIsolated, err := identity.isolatePromptCacheKey(twice)
	require.NoError(t, err)
	require.JSONEq(t, string(firstIsolated), string(secondIsolated))

	for _, field := range []string{`"previous_response_id":"resp_other"`, `"session_id":"body-session"`, `"temperature":0.1`} {
		out, err := identity.isolatePromptCacheKey([]byte(`{"input":"hello","prompt_cache_key":"caller",` + field + `}`))
		require.NoError(t, err)
		_, err = NormalizeOpenAISiwcRequest(out, OpenAISiwcResponsesRequest)
		require.Error(t, err, "identity isolation must not turn unsupported input into an accepted request")
	}
}
