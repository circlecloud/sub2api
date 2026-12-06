package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// migrateOpenAIResponsesInstructions moves instructions into the reusable input
// prefix for configured final upstream models. Call only for OpenAI Responses;
// the returned wire copy must not replace the source body used by retries.
func migrateOpenAIResponsesInstructions(body []byte, fallbackModel string, models []string) ([]byte, error) {
	if !json.Valid(body) {
		return nil, fmt.Errorf("migrate responses instructions: invalid JSON")
	}
	if len(models) == 0 {
		return body, nil
	}
	root := parseRawJSONView(body)
	if !root.IsObject() {
		return body, nil
	}
	model := fallbackModel
	if value := root.Get("model"); value.Exists() {
		if value.Type != gjson.String || strings.TrimSpace(value.Str) == "" {
			return body, nil
		}
		model = value.Str
	}
	if !openAIResponsesInstructionsUseDeveloperPrefix(model, models) {
		return body, nil
	}
	if eventType := root.Get("type"); eventType.Exists() && (eventType.Type != gjson.String || eventType.Str != "response.create") {
		return body, nil
	}
	instructions := root.Get("instructions")
	input := root.Get("input")
	if instructions.Type != gjson.String || strings.TrimSpace(instructions.Str) == "" || (!input.IsArray() && input.Type != gjson.String) {
		return body, nil
	}

	// Reuse raw values rather than decoding arbitrary request fields through
	// float64. In particular tool arguments, unknown fields and large IDs retain
	// their original numeric spelling.
	prefix := `{"role":"developer","content":` + instructions.Raw + `}`
	var migratedInput string
	if input.IsArray() {
		items := strings.TrimSpace(input.Raw[1 : len(input.Raw)-1])
		migratedInput = "[" + prefix
		if items != "" {
			migratedInput += "," + items
		}
		migratedInput += "]"
	} else {
		migratedInput = "[" + prefix + `,{"role":"user","content":` + input.Raw + `}]`
	}
	migrated, err := sjson.SetRawBytes(body, "input", []byte(migratedInput))
	if err != nil {
		return nil, fmt.Errorf("migrate responses instructions input: %w", err)
	}
	migrated, err = sjson.DeleteBytes(migrated, "instructions")
	if err != nil {
		return nil, fmt.Errorf("migrate responses instructions field: %w", err)
	}
	return migrated, nil
}

// normalizeOpenAIResponsesRejectedFieldRetryBodyWithInstructions applies indexed
// repairs against wire input, then restores the source representation. A migrated
// prefix shifts upstream input indexes but must never enter the retry source.
func normalizeOpenAIResponsesRejectedFieldRetryBodyWithInstructions(status int, body, wire, responseBody []byte) ([]byte, string, bool, error) {
	instructions := gjson.GetBytes(body, "instructions")
	prefix := gjson.GetBytes(wire, "input.0")
	migrated := instructions.Type == gjson.String && strings.TrimSpace(instructions.Str) != "" &&
		!gjson.GetBytes(wire, "instructions").Exists() && prefix.Get("role").Str == "developer" &&
		prefix.Get("content").Type == gjson.String && prefix.Get("content").Str == instructions.Str
	if !migrated {
		return normalizeOpenAIResponsesRejectedFieldRetryBody(status, body, responseBody)
	}
	retry, reason, changed, err := normalizeOpenAIResponsesRejectedFieldRetryBody(status, wire, responseBody)
	if err != nil || !changed {
		return retry, reason, changed, err
	}
	if gjson.GetBytes(retry, "input.0").Raw != gjson.GetBytes(wire, "input.0").Raw {
		return nil, "", false, fmt.Errorf("restore responses instructions retry prefix: generated developer message changed")
	}
	retry, err = sjson.DeleteBytes(retry, "input.0")
	if err != nil {
		return nil, "", false, fmt.Errorf("restore responses instructions retry input: %w", err)
	}
	// Preserve string input when the upstream repair did not change it.
	if input := gjson.GetBytes(body, "input"); input.Type == gjson.String {
		items := gjson.GetBytes(retry, "input").Array()
		if len(items) == 1 && items[0].Raw == gjson.GetBytes(wire, "input.1").Raw {
			retry, err = sjson.SetRawBytes(retry, "input", []byte(input.Raw))
			if err != nil {
				return nil, "", false, fmt.Errorf("restore responses instructions retry string input: %w", err)
			}
		}
	}
	retry, err = sjson.SetRawBytes(retry, "instructions", []byte(instructions.Raw))
	if err != nil {
		return nil, "", false, fmt.Errorf("restore responses instructions retry field: %w", err)
	}
	return retry, reason, true, nil
}

func normalizeOpenAIResponsesRejectedFieldHTTPRetryBody(status int, body, responseBody []byte, request *http.Request) ([]byte, string, bool, error) {
	if request == nil || request.GetBody == nil || !gjson.GetBytes(body, "instructions").Exists() {
		return normalizeOpenAIResponsesRejectedFieldRetryBody(status, body, responseBody)
	}
	reader, err := request.GetBody()
	if err != nil {
		return nil, "", false, fmt.Errorf("read responses retry wire body: %w", err)
	}
	defer reader.Close()
	wire, err := io.ReadAll(reader)
	if err != nil {
		return nil, "", false, fmt.Errorf("read responses retry wire body: %w", err)
	}
	return normalizeOpenAIResponsesRejectedFieldRetryBodyWithInstructions(status, body, wire, responseBody)
}

func openAIResponsesInstructionsUseDeveloperPrefix(model string, models []string) bool {
	for _, configured := range models {
		if model == configured {
			return true
		}
	}
	return false
}
