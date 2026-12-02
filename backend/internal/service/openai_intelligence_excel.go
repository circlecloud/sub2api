package service

import (
	"context"
	"encoding/json"
)

// intelligenceExcelPayload uses the public model key so the production adapter
// performs exactly one model mapping, including inherited Excel defaults.
func intelligenceExcelPayload(ctx context.Context, account *Account, model string, rule OpenAIIntelligenceDetectionRule, settings OpenAIExcelSettings) ([]byte, error) {
	payload, err := intelligencePayload(model, rule)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return normalizeExcelResponsesBody(ctx, account, raw, nil, true, settings)
}
