// Adapted from narrafork-unified-gateway internal/shared/protocol/jsonutil.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.

package protocol

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// The helpers in this file are the strict JSON primitives every decoder uses.
// They are exported because channels keep their own upstream encoders, which
// need the same "no silent coercion" behaviour when reading a wire body back.

// DecodeObject decodes exactly one JSON object, rejecting an empty body, a
// non-object top-level value and trailing JSON. Accepting trailing data would let
// two different bodies decode to the same request.
func DecodeObject(raw []byte) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty body", ErrInvalidClientJSON)
	}
	var obj map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&obj); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidClientJSON, err)
	}
	if obj == nil {
		return nil, fmt.Errorf("%w: top-level value must be an object", ErrInvalidClientJSON)
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return nil, fmt.Errorf("%w: trailing JSON", ErrInvalidClientJSON)
	} else if !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: trailing JSON: %v", ErrInvalidClientJSON, err)
	}
	return obj, nil
}

// ValidateJSONValue reports whether raw is exactly one well-formed JSON value.
// Tool arguments and tool output are forwarded verbatim, so they are validated
// rather than re-encoded.
func ValidateJSONValue(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return errors.New("trailing JSON")
	} else if !errors.Is(err, io.EOF) {
		return err
	}
	if value == nil && string(trimmed) != "null" {
		return errors.New("invalid JSON value")
	}
	return nil
}

// StringField returns a string field, reporting false for a missing field and for
// a present field of another type. The two cases are distinguished by the caller.
func StringField(obj map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := obj[key]
	if !ok {
		return "", false
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return "", false
	}
	return value, true
}

// OptionalBool returns (value, present, error) so an absent field stays
// distinguishable from an explicit false.
func OptionalBool(obj map[string]json.RawMessage, key string) (bool, bool, error) {
	raw, ok := obj[key]
	if !ok {
		return false, false, nil
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, true, fmt.Errorf("%s must be boolean: %w", key, err)
	}
	return value, true, nil
}

// UnmarshalType decodes into dst and names the field on failure.
func UnmarshalType(raw json.RawMessage, dst any, field string) error {
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("%s has invalid type: %w", field, err)
	}
	return nil
}

// DecodeMap requires a JSON object; a null or non-object value is an error
// rather than a nil map that would later look like an absent schema.
func DecodeMap(raw json.RawMessage, dst *map[string]any, field string) error {
	if err := json.Unmarshal(raw, dst); err != nil || *dst == nil {
		if err == nil {
			err = errors.New("must be an object")
		}
		return fmt.Errorf("%s: %w", field, err)
	}
	return nil
}

// DecodeInt requires a single integral JSON number. A float, a numeric string or
// trailing data is rejected instead of being truncated.
func DecodeInt(raw json.RawMessage, dst *int, field string) error {
	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return fmt.Errorf("%s must be an integer: %w", field, err)
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return fmt.Errorf("%s must be an integer", field)
	} else if !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s must be an integer: %w", field, err)
	}
	n, ok := v.(json.Number)
	if !ok {
		return fmt.Errorf("%s must be an integer", field)
	}
	i64, err := n.Int64()
	if err != nil {
		return fmt.Errorf("%s must be an integer: %w", field, err)
	}
	*dst = int(i64)
	return nil
}

// CloneRaw copies raw JSON so the IR does not alias the caller's buffer.
func CloneRaw(raw []byte) json.RawMessage {
	return append(json.RawMessage(nil), raw...)
}

// ValidateBase64 checks standard-encoding base64 payloads.
func ValidateBase64(data string) error {
	if _, err := base64.StdEncoding.DecodeString(data); err != nil {
		return err
	}
	return nil
}

// UniqueRawField returns the single present spelling among keys, or an error when
// two spellings of the same control are supplied at once.
func UniqueRawField(obj map[string]json.RawMessage, keys ...string) (json.RawMessage, string, bool, error) {
	var selected json.RawMessage
	var selectedKey string
	for _, key := range keys {
		raw, exists := obj[key]
		if !exists {
			continue
		}
		if selectedKey != "" {
			return nil, "", false, fmt.Errorf("%s conflicts with %s", selectedKey, key)
		}
		selected = raw
		selectedKey = key
	}
	return selected, selectedKey, selectedKey != "", nil
}

// HasAnyRawField reports whether any of keys is present.
func HasAnyRawField(obj map[string]json.RawMessage, keys ...string) bool {
	for _, key := range keys {
		if _, exists := obj[key]; exists {
			return true
		}
	}
	return false
}

// ParseDataURI requires an explicit MIME and base64 encoding. Guessing an image
// MIME here would misclassify document/audio data and evade media-kind checks.
func ParseDataURI(uri string) (mimeType, data string) {
	if !strings.HasPrefix(uri, "data:") {
		return "", ""
	}
	meta, payload, ok := strings.Cut(uri[5:], ",")
	if !ok || !strings.HasSuffix(meta, ";base64") {
		return "", ""
	}
	mimeType = strings.TrimSuffix(meta, ";base64")
	if mimeType == "" {
		return "", ""
	}
	return mimeType, payload
}
