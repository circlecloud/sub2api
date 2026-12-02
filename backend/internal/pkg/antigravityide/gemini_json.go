// Adapted from narrafork-unified-gateway internal/antigravity/agcore/gemini_json.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// GeminiJSONKind describes the JSON shape seen on a v1internal endpoint.
type GeminiJSONKind string

const (
	GeminiJSONUnknown            GeminiJSONKind = "unknown"
	GeminiJSONV1InternalRequest  GeminiJSONKind = "v1internal_request"
	GeminiJSONV1InternalResponse GeminiJSONKind = "v1internal_response"
	GeminiJSONDirectResponse     GeminiJSONKind = "gemini_response"
	GeminiJSONUsageOnly          GeminiJSONKind = "usage_only"
	GeminiJSONError              GeminiJSONKind = "error"
)

// DecodeV1InternalResponse accepts wrapped, direct and usage-only responses.
// A single JSON parse feeds structural validation and normalization; a direct
// response never gets mistaken for a successfully unmarshaled empty wrapper.
// Google RPC errors are returned as *UpstreamError (use errors.As). If content
// validation fails after a valid usage snapshot was decoded, both a partial
// response and an error are returned so callers can retain accounting.
func DecodeV1InternalResponse(body []byte) (*V1InternalResponse, error) {
	obj, err := decodeResponseJSONObject(body)
	if err != nil {
		return nil, err
	}
	return normalizeResponseObject(obj)
}

func validateGeminiRequestObject(obj map[string]json.RawMessage) error {
	contentsRaw, ok := obj["contents"]
	if !ok {
		return fmt.Errorf("request.contents is required")
	}
	var contents []json.RawMessage
	if err := json.Unmarshal(contentsRaw, &contents); err != nil {
		return fmt.Errorf("request.contents must be an array: %w", err)
	}
	for i, rawContent := range contents {
		content, err := decodeStrictJSONObject(rawContent)
		if err != nil {
			return fmt.Errorf("content %d: %w", i, err)
		}
		if err := validateGeminiParts(content["parts"], fmt.Sprintf("content %d", i)); err != nil {
			return err
		}
	}
	if raw, ok := obj["systemInstruction"]; ok {
		instruction, err := decodeStrictJSONObject(raw)
		if err != nil {
			return fmt.Errorf("systemInstruction: %w", err)
		}
		if err := validateGeminiParts(instruction["parts"], "systemInstruction"); err != nil {
			return err
		}
	}
	return nil
}

func validateGeminiParts(raw json.RawMessage, where string) error {
	if len(raw) == 0 {
		return fmt.Errorf("%s.parts is required", where)
	}
	var parts []json.RawMessage
	if err := json.Unmarshal(raw, &parts); err != nil {
		return fmt.Errorf("%s.parts must be an array: %w", where, err)
	}
	for i, rawPart := range parts {
		part, err := decodeStrictJSONObject(rawPart)
		if err != nil {
			return fmt.Errorf("%s part %d: %w", where, i, err)
		}
		if err := validateGeminiPart(part, fmt.Sprintf("%s part %d", where, i)); err != nil {
			return err
		}
	}
	return nil
}

func validateGeminiPart(part map[string]json.RawMessage, where string) error {
	known := map[string]bool{
		"text": true, "thought": true, "thoughtSignature": true,
		"inlineData": true, "functionCall": true, "functionResponse": true,
	}
	for key := range part {
		if !known[key] {
			return fmt.Errorf("%s: unknown part field %q", where, key)
		}
	}
	if len(part) == 0 {
		return fmt.Errorf("%s: empty part", where)
	}
	if raw, ok := part["text"]; ok {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return fmt.Errorf("%s text: %w", where, err)
		}
	}
	if raw, ok := part["thought"]; ok {
		var thought bool
		if err := json.Unmarshal(raw, &thought); err != nil {
			return fmt.Errorf("%s thought: %w", where, err)
		}
	}
	if raw, ok := part["thoughtSignature"]; ok {
		var signature string
		if err := json.Unmarshal(raw, &signature); err != nil {
			return fmt.Errorf("%s thoughtSignature: %w", where, err)
		}
	}
	if raw, ok := part["inlineData"]; ok {
		inline, err := decodeStrictJSONObject(raw)
		if err != nil {
			return fmt.Errorf("%s inlineData: %w", where, err)
		}
		mime, mimeOK := stringField(inline, "mimeType")
		data, dataOK := stringField(inline, "data")
		if !mimeOK || mime == "" || !dataOK || data == "" {
			return fmt.Errorf("%s inlineData requires mimeType and data", where)
		}
		if err := validateBase64(data); err != nil {
			return fmt.Errorf("%s inlineData data: %w", where, err)
		}
	}
	if raw, ok := part["functionCall"]; ok {
		call, err := decodeStrictJSONObject(raw)
		if err != nil {
			return fmt.Errorf("%s functionCall: %w", where, err)
		}
		name, nameOK := stringField(call, "name")
		if !nameOK || name == "" {
			return fmt.Errorf("%s functionCall name is required", where)
		}
		if _, ok := call["args"]; !ok {
			return fmt.Errorf("%s functionCall args is required", where)
		}
		if idRaw, ok := call["id"]; ok {
			var id string
			if err := json.Unmarshal(idRaw, &id); err != nil {
				return fmt.Errorf("%s functionCall id: %w", where, err)
			}
		}
	}
	if raw, ok := part["functionResponse"]; ok {
		response, err := decodeStrictJSONObject(raw)
		if err != nil {
			return fmt.Errorf("%s functionResponse: %w", where, err)
		}
		name, nameOK := stringField(response, "name")
		if !nameOK || name == "" {
			return fmt.Errorf("%s functionResponse name is required", where)
		}
		if idRaw, ok := response["id"]; ok {
			var id string
			if err := json.Unmarshal(idRaw, &id); err != nil {
				return fmt.Errorf("%s functionResponse id: %w", where, err)
			}
		}
		payloadRaw, ok := response["response"]
		if !ok {
			return fmt.Errorf("%s functionResponse response is required", where)
		}
		payload, err := decodeStrictJSONObject(payloadRaw)
		if err != nil {
			return fmt.Errorf("%s functionResponse response: %w", where, err)
		}
		if nested, ok := payload["parts"]; ok {
			if err := validateGeminiParts(nested, where+" functionResponse"); err != nil {
				return err
			}
		}
	}
	return nil
}

func decodeStrictJSONObject(body []byte) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty body", ErrInvalidClientJSON)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	var obj map[string]json.RawMessage
	if err := dec.Decode(&obj); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidClientJSON, err)
	}
	if obj == nil {
		return nil, fmt.Errorf("%w: top-level value must be object", ErrInvalidClientJSON)
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return nil, fmt.Errorf("%w: trailing JSON", ErrInvalidClientJSON)
	} else if !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: trailing JSON: %v", ErrInvalidClientJSON, err)
	}
	return obj, nil
}
