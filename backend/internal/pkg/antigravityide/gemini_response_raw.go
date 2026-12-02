package antigravityide

import "encoding/json"

// responseExtraFields keeps unmodeled native fields as raw JSON, rather than
// routing them through float64 or silently dropping new provider metadata.
func responseExtraFields(object responseObject, known ...string) map[string]json.RawMessage {
	var result map[string]json.RawMessage
	for key, value := range object.values {
		owned := false
		for _, name := range known {
			if key == name {
				owned = true
				break
			}
		}
		if owned {
			continue
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			object.fail()
			continue
		}
		if result == nil {
			result = make(map[string]json.RawMessage)
		}
		result[key] = encoded
	}
	return result
}

func mergeResponseExtraFields(previous, next map[string]json.RawMessage) map[string]json.RawMessage {
	if len(previous)+len(next) == 0 {
		return nil
	}
	result := make(map[string]json.RawMessage, len(previous)+len(next))
	for key, value := range previous {
		result[key] = value
	}
	for key, value := range next {
		// Provider nulls are absent updates; they do not clear an earlier
		// non-null native field. Explicit numeric zero remains an update.
		if isNullJSON(value) {
			continue
		}
		result[key] = value
	}
	return result
}

func marshalResponseWithExtras(value any, extra map[string]json.RawMessage, rawWins bool) ([]byte, error) {
	encoded, err := json.Marshal(value)
	if err != nil || len(extra) == 0 {
		return encoded, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		return nil, err
	}
	for key, value := range extra {
		if _, known := fields[key]; !known || rawWins {
			fields[key] = value
		}
	}
	return json.Marshal(fields)
}

func mergeTokenDetailSnapshots(previous, next []GeminiTokenDetail) []GeminiTokenDetail {
	if next == nil {
		return nil
	}
	result := append([]GeminiTokenDetail{}, next...)
	previousExtras := make(map[string]map[string]json.RawMessage, len(previous))
	for _, detail := range previous {
		previousExtras[detail.Modality] = detail.extraFields
	}
	for index := range result {
		result[index].extraFields = mergeResponseExtraFields(previousExtras[result[index].Modality], result[index].extraFields)
	}
	return result
}

func (value GeminiTokenDetail) MarshalJSON() ([]byte, error) {
	type plain GeminiTokenDetail
	return marshalResponseWithExtras(plain(value), value.extraFields, false)
}

func (value GeminiResponse) MarshalJSON() ([]byte, error) {
	type plain GeminiResponse
	return marshalResponseWithExtras(plain(value), value.extraFields, false)
}
func (value GeminiCandidate) MarshalJSON() ([]byte, error) {
	type plain GeminiCandidate
	return marshalResponseWithExtras(plain(value), value.extraFields, false)
}
func (value GeminiContent) MarshalJSON() ([]byte, error) {
	type plain GeminiContent
	return marshalResponseWithExtras(plain(value), value.extraFields, false)
}
func (value GeminiPart) MarshalJSON() ([]byte, error) {
	type plain GeminiPart
	// The normalized signature is available to Messages conversion, while
	// native output retains the provider's original functionCall placement.
	if value.signatureInCall {
		value.ThoughtSignature = ""
	}
	return marshalResponseWithExtras(plain(value), value.extraFields, false)
}
func (value GeminiInlineData) MarshalJSON() ([]byte, error) {
	type plain GeminiInlineData
	return marshalResponseWithExtras(plain(value), value.extraFields, false)
}
func (value GeminiFunctionCall) MarshalJSON() ([]byte, error) {
	type plain GeminiFunctionCall
	return marshalResponseWithExtras(plain(value), value.extraFields, false)
}
func (value GeminiFunctionResponse) MarshalJSON() ([]byte, error) {
	type plain GeminiFunctionResponse
	return marshalResponseWithExtras(plain(value), value.extraFields, false)
}
func (value GeminiPromptFeedback) MarshalJSON() ([]byte, error) {
	type plain GeminiPromptFeedback
	return marshalResponseWithExtras(plain(value), value.extraFields, false)
}

// Grounding metadata is a native provider object. Its raw fields also preserve
// nested citation/search extensions the Messages renderer does not understand.
func (value GeminiGroundingMetadata) MarshalJSON() ([]byte, error) {
	type plain GeminiGroundingMetadata
	return marshalResponseWithExtras(plain(value), value.extraFields, true)
}
