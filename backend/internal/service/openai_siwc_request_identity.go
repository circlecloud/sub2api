package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

const openAISiwcRequestIdentityNamespace = "openai-siwc-request-identity:v1"

type openAISiwcOriginalPromptCacheKeyContextKey struct{}
type openAISiwcTrustedSessionContextKey struct{}

type openAISiwcOriginalPromptCacheKey struct {
	value json.RawMessage
}

type openAISiwcTrustedSession struct {
	accountID int64
	value     string
}

// Preserve the original JSON value, including absence and invalid types, before
// protocol converters discard unknown fields. A derived session hint is not a
// caller-declared prompt cache key and must not be substituted here.
func readOpenAISiwcOriginalPromptCacheKey(body []byte) (openAISiwcOriginalPromptCacheKey, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return openAISiwcOriginalPromptCacheKey{}, siwcParameterError("body", "SIWC requires a JSON object request")
	}
	return openAISiwcOriginalPromptCacheKey{value: fields["prompt_cache_key"]}, nil
}

func withOpenAISiwcOriginalPromptCacheKey(ctx context.Context, body []byte) (context.Context, error) {
	original, err := readOpenAISiwcOriginalPromptCacheKey(body)
	if err != nil {
		return nil, err
	}
	return context.WithValue(ctx, openAISiwcOriginalPromptCacheKeyContextKey{}, original), nil
}

func applyOpenAISiwcTrustedSession(ctx context.Context, headers http.Header) {
	if session, ok := ctx.Value(openAISiwcTrustedSessionContextKey{}).(openAISiwcTrustedSession); ok && session.value != "" {
		headers.Set("Session-Id", session.value)
	}
}

// Rebuild the final transport whitelist; a late header override cannot mint or
// replace a session, even if its value already looks like a generated UUID.
func rebuildOpenAISiwcUpstreamHeaders(request *http.Request, accountID int64) (*http.Request, error) {
	token, bearer := strings.CutPrefix(request.Header.Get("Authorization"), "Bearer ")
	if !bearer {
		token = ""
	}
	headers, err := BuildOpenAISiwcHeaders(token, request.Header)
	if err != nil {
		return nil, err
	}
	if session, ok := request.Context().Value(openAISiwcTrustedSessionContextKey{}).(openAISiwcTrustedSession); ok && session.accountID == accountID {
		applyOpenAISiwcTrustedSession(request.Context(), headers)
	}
	clean := request.Clone(request.Context())
	clean.Header = headers
	return clean, nil
}

// openAISiwcRequestIdentity copies the authenticated identity, without retaining
// a mutable account or bearer. HTTP attempts must use their authoritative auth
// snapshot; a WebSocket connection keeps the identity selected for its handshake.
type openAISiwcRequestIdentity struct {
	apiKeyID        int64
	accountID       int64
	credentialEpoch string
}

// newOpenAISiwcRequestIdentity takes an authenticated API key ID, never a client
// supplied identifier. A missing identity disables caller cache/session markers,
// but does not prevent otherwise valid internal inference requests.
func newOpenAISiwcRequestIdentity(apiKeyID int64, snapshot *OpenAISiwcAuthSnapshot) openAISiwcRequestIdentity {
	identity := openAISiwcRequestIdentity{apiKeyID: apiKeyID}
	if snapshot != nil && snapshot.Account != nil {
		identity.accountID = snapshot.Account.ID
		identity.credentialEpoch = snapshot.CredentialEpoch
	}
	return identity
}

func (identity openAISiwcRequestIdentity) complete() bool {
	return identity.apiKeyID > 0 && identity.accountID > 0 && strings.TrimSpace(identity.credentialEpoch) != ""
}

// isolatePromptCacheKey changes only the top-level caller cache marker. It must
// run after protocol validation/conversion, with the original cache key explicitly
// preserved by converters. Each retry starts from the original marker: this is
// deliberately not idempotent and no caller-controlled prefix is trusted.
func (identity openAISiwcRequestIdentity) isolatePromptCacheKey(body []byte) ([]byte, error) {
	return identity.isolatePromptCacheKeyWithOriginal(body, nil)
}

func (identity openAISiwcRequestIdentity) isolateHTTPPromptCacheKey(ctx context.Context, body []byte) ([]byte, error) {
	if original, ok := ctx.Value(openAISiwcOriginalPromptCacheKeyContextKey{}).(openAISiwcOriginalPromptCacheKey); ok {
		return identity.isolatePromptCacheKeyWithOriginal(body, &original)
	}
	return identity.isolatePromptCacheKey(body)
}

func (identity openAISiwcRequestIdentity) isolatePromptCacheKeyWithOriginal(body []byte, original *openAISiwcOriginalPromptCacheKey) ([]byte, error) {
	// RawMessage preserves unrelated numbers and nested protocol fields without
	// float conversion. Like the protocol decoder, duplicate JSON members use
	// the final value, including when a property name uses JSON escapes.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return nil, siwcParameterError("body", "SIWC requires a JSON object request")
	}
	if original != nil {
		delete(fields, "prompt_cache_key")
		if original.value != nil {
			fields["prompt_cache_key"] = original.value
		}
	}
	value, exists := fields["prompt_cache_key"]
	if !exists {
		if original != nil {
			return json.Marshal(fields)
		}
		return bytes.Clone(body), nil
	}
	var raw string
	// Unmarshal(null, &string) succeeds, so require the string token explicitly.
	if len(value) == 0 || value[0] != '"' || json.Unmarshal(value, &raw) != nil {
		return nil, siwcParameterError("prompt_cache_key", "prompt_cache_key must be a string")
	}
	if raw == "" || !identity.complete() {
		delete(fields, "prompt_cache_key")
	} else {
		digest := identity.digest("prompt_cache_key", raw)
		encoded, err := json.Marshal(hex.EncodeToString(digest[:]))
		if err != nil {
			return nil, err
		}
		fields["prompt_cache_key"] = encoded
	}
	return json.Marshal(fields)
}

// sessionID returns only a service-generated value for the outbound whitelist;
// it never copies or mutates inbound headers. Both aliases together must contain
// exactly one value, including headers inserted through noncanonical map keys.
func (identity openAISiwcRequestIdentity) sessionID(inbound http.Header) string {
	if !identity.complete() {
		return ""
	}
	count, raw := 0, ""
	for name, values := range inbound {
		// Length also excludes Unicode case-fold lookalikes of an ASCII header.
		if len(name) != len("session_id") || (!strings.EqualFold(name, "session_id") && !strings.EqualFold(name, "Session-Id")) {
			continue
		}
		count += len(values)
		if count > 1 {
			return ""
		}
		if len(values) == 1 {
			raw = values[0]
		}
	}
	if count != 1 || len(raw) == 0 || len(raw) > 256 {
		return ""
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '!' || raw[i] > '~' {
			return ""
		}
	}
	// Match the deterministic UUID layout used by generateSessionUUID, with an
	// already namespaced SHA-256 digest rather than an untrusted caller value.
	digest := identity.digest("session_id", raw)
	var id uuid.UUID
	copy(id[:], digest[:16])
	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80
	return id.String()
}

func (identity openAISiwcRequestIdentity) digest(purpose, raw string) [sha256.Size]byte {
	hash := sha256.New()
	// Every segment uses an unsigned 64-bit big-endian byte length. Delimiters
	// inside epochs or caller values therefore cannot cross identity boundaries.
	for _, part := range []string{
		openAISiwcRequestIdentityNamespace,
		strconv.FormatInt(identity.apiKeyID, 10),
		strconv.FormatInt(identity.accountID, 10),
		identity.credentialEpoch,
		purpose,
		raw,
	} {
		var length [8]byte
		binary.BigEndian.PutUint64(length[:], uint64(len(part)))
		hash.Write(length[:])
		hash.Write([]byte(part))
	}
	var digest [sha256.Size]byte
	hash.Sum(digest[:0])
	return digest
}
