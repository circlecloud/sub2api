package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"unicode/utf8"
)

const excelTransportRAWFunction excelTransportMode = "RAW_FUNCTION"
const excelRAWMarkerPrefix = "excel2api.probe.raw/"

// Ordered protocol structs deliberately do not share the sorting of user objects.
type excelToolOuter struct {
	Summary         string `json:"summary"`
	Code            string `json:"code"`
	ExtendedSummary string `json:"extended_summary"`
	Destructive     bool   `json:"destructive"`
	References      []any  `json:"references"`
}

func excelHistoryNonce(callID string) string {
	sum := sha256.Sum256([]byte("excel2api.probe.raw/history/v1:" + callID))
	return hex.EncodeToString(sum[:16])
}

func excelNonceValid(nonce string) bool {
	if len(nonce) != 32 {
		return false
	}
	for _, c := range nonce {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (p *excelPreparedTools) selectProtocol(config OpenAIExcelToolTransportConfig, model string, fields ...OpenAIExcelJSONRawFieldsConfig) error {
	if p.protocolSelected {
		return nil
	}
	if err := config.Validate(); err != nil {
		return err
	}
	fieldConfig := DefaultOpenAIExcelJSONRawFieldsConfig()
	if len(fields) > 0 {
		fieldConfig = fields[0].Clone()
	}
	if err := fieldConfig.Validate(); err != nil {
		return err
	}
	p.Protocol = config.Resolve(model)
	p.options.Protocol = p.Protocol
	p.options.JSONRawFields = fieldConfig
	if (p.Protocol == ExcelToolProtocolRAW || p.Protocol == ExcelToolProtocolJSONRaw) && !p.options.toolsDisabled {
		for name := range p.catalog {
			if !excelRawNameValid(name) {
				return excelToolError("raw_marker_name")
			}
		}
	}
	if p.Protocol == ExcelToolProtocolJSONRaw {
		p.jsonRawBindings = excelJSONRawBindings(p.tools, fieldConfig)
		p.options.jsonRawBindings = excelJSONRawCloneBindings(p.jsonRawBindings)
	}
	p.protocolSelected = true
	return nil
}

func excelSummaryHasRAWMarker(summary string) bool {
	for _, prefix := range []string{excelRAWMarkerPrefix, excelJSONRawMarkerPrefix, "excel2api.custom/", "excel2api.function_code/", "excel2api.function_cmd/", "excel2api.function/"} {
		if strings.HasPrefix(summary, prefix) {
			return true
		}
	}
	return false
}

func excelSelectedTransportCall(native map[string]any, opts excelToolOptions) bool {
	return native["type"] == "function_call" && excelTransportName(excelCallQualifiedName(native))
}

func excelRAWDelimiter(nonce string) string { return "<<<" + nonce + ">>>" }

func excelParseRAWMarker(summary string, expectedNonce string) (mode excelTransportMode, name, nonce string, fields []string, err error) {
	fail := func() (excelTransportMode, string, string, []string, error) {
		return "", "", "", nil, excelToolError("raw_marker_invalid")
	}
	if len(summary) > excelToolClientMaxBytes {
		return "", "", "", nil, excelToolError("raw_size_limit")
	}
	if !strings.HasPrefix(summary, excelRAWMarkerPrefix) {
		return fail()
	}
	parts := strings.Split(strings.TrimPrefix(summary, excelRAWMarkerPrefix), "/")
	if len(parts) < 3 || !excelRawNameValid(parts[2]) {
		return fail()
	}
	switch parts[0] {
	case "custom":
		if len(parts) != 3 {
			return fail()
		}
		mode = excelTransportCustom
	case "function":
		mode = excelTransportRAWFunction
		fields = parts[3:]
		seen := map[string]bool{}
		for _, field := range fields {
			if seen[field] {
				return fail()
			}
			seen[field] = true
		}
	default:
		return fail()
	}
	// Single-field function code is opaque; no delimiter or nonce validation applies.
	if mode != excelTransportRAWFunction || len(fields) != 1 {
		if !excelNonceValid(parts[1]) || expectedNonce != "" && parts[1] != expectedNonce {
			return fail()
		}
	}
	return mode, parts[2], parts[1], fields, nil
}

func excelEncodeToolOuter(protocol ExcelToolProtocol, nonce, name, kind string, payload any, fields ...OpenAIExcelJSONRawFieldsConfig) (string, error) {
	if name == "" || !utf8.ValidString(name) {
		return "", excelToolError("invalid_tool_name")
	}
	if kind == "custom" {
		if input, ok := payload.(string); !ok || !utf8.ValidString(input) {
			return "", excelToolError("custom_input_type")
		}
	}
	if protocol == ExcelToolProtocolJSONRaw {
		config := DefaultOpenAIExcelJSONRawFieldsConfig()
		if len(fields) > 0 {
			config = fields[0].Clone()
		}
		return excelEncodeJSONRawToolOuter(name, kind, payload, config)
	}
	if arguments, ok := payload.(map[string]any); ok && kind == "function" {
		if err := excelValidateToolProtocolNumbers(arguments); err != nil {
			return "", err
		}
	}
	outer := excelToolOuter{Summary: "Call the declared client tool.", ExtendedSummary: "Forward the original client payload.", References: []any{}}
	if kind != "function" && kind != "custom" {
		return "", excelToolError("call_type_mismatch")
	}
	if protocol == ExcelToolProtocolJSON {
		var inner []byte
		var err error
		if kind == "function" {
			arguments, ok := payload.(map[string]any)
			if !ok {
				return "", excelToolError("arguments_object_type")
			}
			inner, err = json.Marshal(struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}{name, arguments})
		} else {
			input, ok := payload.(string)
			if !ok {
				return "", excelToolError("custom_input_type")
			}
			inner, err = json.Marshal(struct {
				Name  string `json:"name"`
				Input string `json:"input"`
			}{name, input})
		}
		if err != nil {
			return "", err
		}
		outer.Code = string(inner)
	} else if protocol == ExcelToolProtocolRAW {
		if !excelNonceValid(nonce) || !excelRawNameValid(name) {
			return "", excelToolError("raw_marker_invalid")
		}
		outer.Summary = excelRAWMarkerPrefix + kind + "/" + nonce + "/" + name
		outer.ExtendedSummary = "{}"
		if kind == "custom" {
			input, ok := payload.(string)
			if !ok {
				return "", excelToolError("custom_input_type")
			}
			outer.Code = input
		} else {
			arguments, ok := payload.(map[string]any)
			if !ok {
				return "", excelToolError("arguments_object_type")
			}
			fields := []string{}
			metadata := map[string]any{}
			for key, value := range arguments {
				if _, text := value.(string); key != "description" && text {
					if strings.Contains(key, "/") {
						return "", excelToolError("raw_marker_fields")
					}
					fields = append(fields, key)
				} else {
					metadata[key] = value
				}
			}
			sort.Strings(fields)
			parts := make([]string, 0, len(fields))
			for _, field := range fields {
				outer.Summary += "/" + field
				parts = append(parts, arguments[field].(string))
			}
			if len(fields) > 1 {
				for _, part := range parts {
					if strings.Contains(part, excelRAWDelimiter(nonce)) {
						return "", excelToolError("raw_history_separator_collision")
					}
				}
			}
			outer.Code = strings.Join(parts, excelRAWDelimiter(nonce))
			encoded, err := json.Marshal(metadata)
			if err != nil {
				return "", err
			}
			outer.ExtendedSummary = string(encoded)
		}
	} else {
		return "", excelToolError("transport_protocol")
	}
	encoded, err := json.Marshal(outer)
	return string(encoded), err
}

func excelDecodeToolOuter(native map[string]any, opts excelToolOptions) (any, error) {
	text, ok := native["arguments"].(string)
	if !ok {
		return nil, excelToolError("outer_arguments_type")
	}
	if len(text) > excelToolOuterMaxBytes {
		return nil, excelToolError("response_size_limit")
	}
	opts.dashboard = opts.dashboardCall(native, "")
	var outer map[string]any
	if opts.dashboard.decodeTool("outer_arguments_json", "/arguments", []byte(text), &outer) != nil {
		return nil, excelToolError("outer_invalid_json")
	}
	return excelDecodeToolOuterValues(outer, opts)
}

func excelDecodeToolOuterValues(outer map[string]any, opts excelToolOptions) (any, error) {
	if err := excelValidateToolProtocolNumbers(outer); err != nil {
		opts.dashboard.report("outer_number_budget", "/arguments", outer, err)
		switch opts.Protocol {
		case ExcelToolProtocolRAW:
			return nil, excelToolError("raw_metadata_invalid_json")
		case ExcelToolProtocolJSONRaw:
			return nil, excelToolError("json_raw_metadata_invalid")
		default:
			return nil, excelToolError("inner_invalid_json")
		}
	}
	if len(outer) != 5 {
		return nil, excelToolError("outer_fields_invalid")
	}
	for _, key := range []string{"summary", "code", "extended_summary"} {
		if _, ok := outer[key].(string); !ok {
			return nil, excelToolError("outer_types_invalid")
		}
	}
	if _, ok := outer["destructive"].(bool); !ok {
		return nil, excelToolError("outer_types_invalid")
	}
	if _, ok := outer["references"].([]any); !ok {
		return nil, excelToolError("outer_types_invalid")
	}
	summary, code, metadata := outer["summary"].(string), outer["code"].(string), outer["extended_summary"].(string)
	if opts.Protocol == ExcelToolProtocolJSONRaw {
		return excelDecodeJSONRawToolOuter(outer, opts)
	}
	if opts.Protocol == ExcelToolProtocolRAW {
		if len(code)+len(metadata) > excelToolClientMaxBytes {
			return nil, excelToolError("raw_size_limit")
		}
		mode, name, nonce, fields, err := excelParseRAWMarker(summary, "")
		if err != nil {
			opts.dashboard.report("raw_marker", "/summary", summary, err)
			return nil, err
		}
		evidence := opts.dashboard
		evidence.name, evidence.schema = name, opts.schemas[name]
		var metadataValue any
		if evidence.decodeTool("raw_metadata_json", "/extended_summary", []byte(metadata), &metadataValue) != nil {
			return nil, excelToolError("raw_metadata_invalid_json")
		}
		rest, object := metadataValue.(map[string]any)
		if !object || rest == nil {
			return nil, excelToolError("raw_metadata_object_type")
		}
		if err := excelValidateToolProtocolNumbers(rest); err != nil {
			evidence.report("raw_metadata_number_budget", "/extended_summary", metadata, err)
			return nil, excelToolError("raw_metadata_invalid_json")
		}
		envelope := map[string]any{"name": name}
		incomplete := false
		if mode == excelTransportCustom {
			if len(rest) != 0 {
				return nil, excelToolError("raw_metadata_invalid")
			}
			envelope["input"] = code
		} else {
			for key, value := range rest {
				if _, text := value.(string); key != "description" && text {
					return nil, excelToolError("raw_metadata_string")
				}
			}
			parts := []string{}
			if len(fields) == 0 {
				if code != "" {
					return nil, excelToolError("raw_empty_code")
				}
			} else if len(fields) == 1 {
				parts = []string{code}
			} else {
				parts = strings.Split(code, excelRAWDelimiter(nonce))
				if len(parts) > len(fields) {
					return nil, excelToolError("raw_separator_count")
				}
			}
			for _, field := range fields {
				if _, exists := rest[field]; exists {
					return nil, excelToolError("raw_duplicate_payload")
				}
			}
			incomplete = len(parts) != len(fields)
			fields = fields[:len(parts)]
			for i, field := range fields {
				rest[field] = parts[i]
			}
			envelope["arguments"] = rest
		}
		return &excelRawToolEnvelope{mode: mode, name: name, envelope: envelope, fields: fields, incomplete: incomplete}, nil
	}
	if opts.Protocol != ExcelToolProtocolJSON || excelSummaryHasRAWMarker(summary) {
		return nil, excelToolError("transport_protocol_mismatch")
	}
	var inner map[string]any
	if opts.dashboard.decodeTool("inner_code_json", "/code", []byte(code), &inner) != nil || len(inner) != 2 {
		return nil, excelToolError("inner_fields_invalid")
	}
	if err := excelValidateToolProtocolNumbers(inner); err != nil {
		opts.dashboard.report("inner_number_budget", "/code", code, err)
		return nil, excelToolError("inner_invalid_json")
	}
	name, ok := inner["name"].(string)
	if !ok || name == "" {
		return nil, excelToolError("invalid_tool_name")
	}
	if arguments, exists := inner["arguments"]; exists {
		if _, ok := arguments.(map[string]any); !ok {
			err := excelToolError("arguments_object_type")
			evidence := opts.dashboard
			evidence.name, evidence.schema = name, opts.schemas[name]
			evidence.issue("inner_arguments_shape", "/code/arguments", code, "object", arguments, 0, err)
			return nil, err
		}
		// Preserve the original JSON object token bytes, not a reserialized map.
		var tokens []string
		parser := &excelJSONTokens{selectValue: func(path []any, kind byte) bool { return len(path) == 1 && path[0] == "arguments" && kind == '{' }, onFragment: func(_ []any, text string) { tokens = append(tokens, text) }}
		parser.feed(code)
		inner["arguments"] = strings.Join(tokens, "")
	} else if _, ok := inner["input"].(string); !ok {
		return nil, excelToolError("custom_input_type")
	}
	return inner, nil
}

// RAW client arguments put transported fields first, matching incremental previews.
func excelRAWClientArguments(arguments map[string]any, fields []string) (string, error) {
	var b strings.Builder
	b.WriteByte('{')
	written := false
	rest := cloneExcelObject(arguments)
	for _, field := range fields {
		if written {
			b.WriteByte(',')
		}
		written = true
		key, _ := json.Marshal(field)
		value, err := json.Marshal(arguments[field])
		if err != nil {
			return "", err
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(value)
		delete(rest, field)
	}
	encoded, err := json.Marshal(rest)
	if err != nil {
		return "", err
	}
	if len(rest) > 0 {
		if written {
			b.WriteByte(',')
		}
		b.Write(encoded[1 : len(encoded)-1])
	}
	b.WriteByte('}')
	return b.String(), nil
}
