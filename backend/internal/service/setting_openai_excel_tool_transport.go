package service

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// ExcelToolProtocol selects the tool argument encoding for one Excel request.
type ExcelToolProtocol string

const (
	ExcelToolProtocolRAW     ExcelToolProtocol = "raw"
	ExcelToolProtocolJSON    ExcelToolProtocol = "json"
	ExcelToolProtocolJSONRaw ExcelToolProtocol = "json_raw"
)

// OpenAIExcelToolTransportConfig is replaced as a whole at the settings boundary.
type OpenAIExcelToolTransportConfig struct {
	Default ExcelToolProtocol            `json:"default"`
	Models  map[string]ExcelToolProtocol `json:"models"`
	invalid bool
}

func DefaultOpenAIExcelToolTransportConfig() OpenAIExcelToolTransportConfig {
	return OpenAIExcelToolTransportConfig{Default: ExcelToolProtocolRAW, Models: map[string]ExcelToolProtocol{}}
}

func (c OpenAIExcelToolTransportConfig) Clone() OpenAIExcelToolTransportConfig {
	if c.Models != nil {
		models := make(map[string]ExcelToolProtocol, len(c.Models))
		for model, protocol := range c.Models {
			models[model] = protocol
		}
		c.Models = models
	}
	return c
}

// Resolve uses the complete upstream model ID without rewriting it. Validate first.
func (c OpenAIExcelToolTransportConfig) Resolve(model string) ExcelToolProtocol {
	if protocol, ok := c.Models[model]; ok {
		return protocol
	}
	return c.Default
}

func (c OpenAIExcelToolTransportConfig) Validate() error {
	if c.invalid {
		return infraerrors.InternalServer("OPENAI_EXCEL_CONFIG", "Stored Excel tool transport configuration is invalid")
	}
	invalid := infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel tool transport requires default and models with raw, json or json_raw protocols and exact nonblank model IDs")
	validProtocol := func(protocol ExcelToolProtocol) bool {
		return protocol == ExcelToolProtocolRAW || protocol == ExcelToolProtocolJSON || protocol == ExcelToolProtocolJSONRaw
	}
	if !validProtocol(c.Default) || c.Models == nil {
		return invalid
	}
	for model, protocol := range c.Models {
		if model == "" || !utf8.ValidString(model) || strings.TrimSpace(model) != model || strings.ContainsFunc(model, unicode.IsControl) || !validProtocol(protocol) {
			return invalid
		}
	}
	return nil
}

// UnmarshalJSON rejects missing fields, unknown fields and duplicate keys before
// decoding values, preserving exact model IDs rather than normalizing them.
func (c *OpenAIExcelToolTransportConfig) UnmarshalJSON(data []byte) error {
	fields, err := decodeExcelToolTransportObject(data)
	if err != nil {
		return err
	}
	if len(fields) != 2 || fields["default"] == nil || fields["models"] == nil {
		return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel tool transport requires exactly default and models")
	}
	var result OpenAIExcelToolTransportConfig
	if err := json.Unmarshal(fields["default"], &result.Default); err != nil {
		return err
	}
	models, err := decodeExcelToolTransportObject(fields["models"])
	if err != nil {
		return err
	}
	result.Models = make(map[string]ExcelToolProtocol, len(models))
	for model, raw := range models {
		var protocol ExcelToolProtocol
		if err := json.Unmarshal(raw, &protocol); err != nil {
			return err
		}
		result.Models[model] = protocol
	}
	if err := result.Validate(); err != nil {
		return err
	}
	*c = result
	return nil
}

func decodeExcelToolTransportObject(data []byte) (map[string]json.RawMessage, error) {
	invalid := infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel tool transport must contain JSON objects without duplicate keys")
	if !utf8.Valid(data) {
		return nil, invalid
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if token != json.Delim('{') {
		return nil, invalid
	}
	result := make(map[string]json.RawMessage)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, ok := token.(string)
		if !ok {
			return nil, invalid
		}
		if _, duplicate := result[key]; duplicate {
			return nil, invalid
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		result[key] = value
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, invalid
	}
	return result, nil
}

// OpenAIExcelToolTransportInput preserves omission, reset and replacement.
// Config is nil only when the API field was omitted; null becomes the default.
type OpenAIExcelToolTransportInput struct {
	Config *OpenAIExcelToolTransportConfig
}

func (input *OpenAIExcelToolTransportInput) UnmarshalJSON(data []byte) error {
	if input.Config != nil {
		return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel tool transport update must not contain duplicate keys")
	}
	config := DefaultOpenAIExcelToolTransportConfig()
	if !bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		if err := json.Unmarshal(data, &config); err != nil {
			return err
		}
	}
	input.Config = &config
	return nil
}

func parseOpenAIExcelToolTransport(values map[string]string) OpenAIExcelToolTransportConfig {
	raw, exists := values[SettingKeyOpenAIExcelToolTransport]
	if !exists {
		return DefaultOpenAIExcelToolTransportConfig()
	}
	var config OpenAIExcelToolTransportConfig
	if json.Unmarshal([]byte(raw), &config) != nil {
		return OpenAIExcelToolTransportConfig{invalid: true}
	}
	return config
}
