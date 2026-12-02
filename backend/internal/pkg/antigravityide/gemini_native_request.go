// Adapted from narrafork-unified-gateway internal/antigravity/agcore/gemini_native_request.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrNativeGeminiRequest classifies client errors in the native body (HTTP 400).
var ErrNativeGeminiRequest = errors.New("invalid gemini request")

func nativeErr(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrNativeGeminiRequest}, args...)...)
}

// NativeGeminiRequest is a decoded native body. Fields holds every top-level key
// the client sent except the ones NUG owns.
type NativeGeminiRequest struct {
	Model  string
	Fields map[string]json.RawMessage
}

// nativeDroppedKeys are removed outright. model/stream are gateway-injected;
// sessionId/labels are credential-scoped trace identity; safetySettings is never
// sent by the official client.
var nativeDroppedKeys = []string{"model", "stream", "sessionId", "labels", "safetySettings"}

// DecodeNativeGeminiRequest parses and validates a native Gemini body. physical
// model is the resolved upstream model; only agent-shaped text requests are
// accepted on this wire.
func DecodeNativeGeminiRequest(body []byte, physicalModel string) (*NativeGeminiRequest, error) {
	obj, err := decodeStrictJSONObject(body)
	if err != nil {
		return nil, nativeErr("body must be a JSON object")
	}
	if _, wrapped := obj["request"]; wrapped {
		return nil, nativeErr("send a GenerateContentRequest, not a v1internal envelope")
	}
	if err := validateGeminiRequestObject(obj); err != nil {
		return nil, nativeErr("%s", sanitizeNativeValidation(err))
	}
	if IsImageModel(physicalModel) {
		return nil, nativeErr("image models are not available on the Gemini endpoint; use /v1/responses")
	}
	if err := rejectNativeBuiltinTools(obj["tools"]); err != nil {
		return nil, err
	}
	model := ""
	if raw, ok := obj["model"]; ok {
		_ = json.Unmarshal(raw, &model)
	}
	for _, key := range nativeDroppedKeys {
		delete(obj, key)
	}
	return &NativeGeminiRequest{Model: strings.TrimSpace(model), Fields: obj}, nil
}

// sanitizeNativeValidation keeps only the structural part of a validator error.
// The validator interpolates field names it found, never client values beyond a
// part index, so the message is safe to persist; strip the wrapped JSON error.
func sanitizeNativeValidation(err error) string {
	msg := err.Error()

	if strings.Contains(msg, "unknown part field") {
		if i := strings.Index(msg, ": unknown part field"); i >= 0 {
			return msg[:i] + ": unsupported part field"
		}
		return "unsupported part field"
	}
	if i := strings.Index(msg, ": json:"); i >= 0 {
		msg = msg[:i]
	}
	if errors.Is(err, ErrInvalidClientJSON) {
		return "malformed contents"
	}
	return msg
}

// rejectNativeBuiltinTools refuses built-in tools this executor cannot run in an
// agent request (search/code execution/url context). Search has its own
// operation on /v1/messages and /v1/responses.
func rejectNativeBuiltinTools(raw json.RawMessage) error {
	if len(raw) == 0 || isNullJSON(raw) {
		return nil
	}
	var tools []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &tools); err != nil {
		return nativeErr("tools must be an array of objects")
	}
	for i, tool := range tools {
		for key := range tool {
			switch key {
			case "functionDeclarations":
			case "googleSearch", "googleSearchRetrieval", "codeExecution", "urlContext", "retrieval", "enterpriseWebSearch":

				return nativeErr("tools[%d].%s is not supported on the Gemini endpoint", i, key)
			default:

				return nativeErr("tools[%d] has an unsupported tool type", i)
			}
		}
	}
	return nil
}

func isNullJSON(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) == 0 || bytes.Equal(t, []byte("null"))
}
