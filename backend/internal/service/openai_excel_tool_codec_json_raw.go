package service

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	excelJSONRawMarkerPrefix = "excel2api.probe.json/"
	excelToolOuterMaxBytes   = 8 * 1024 * 1024
	excelToolClientMaxBytes  = 1024 * 1024
)

// JSON RAW has a different wire order from RAW and JSON.
type excelJSONRawToolOuter struct {
	Summary         string `json:"summary"`
	Code            string `json:"code"`
	ExtendedSummary string `json:"extended_summary"`
	References      []any  `json:"references"`
	Destructive     bool   `json:"destructive"`
}

func excelPreparedJSONRawFields(prepared *excelPreparedTools) OpenAIExcelJSONRawFieldsConfig {
	fields := prepared.options.JSONRawFields
	if fields.Code == nil && fields.References == nil && fields.ExtendedSummary == nil && fields.Methods == nil {
		return DefaultOpenAIExcelJSONRawFieldsConfig()
	}
	return fields.Clone()
}

// excelJSONRawFieldBinding fixes transport slots before arguments are encoded.
// A nil CodeField distinguishes metadata-only tools from an empty-name code slot.
type excelJSONRawFieldBinding struct {
	ToolName        string   `json:"tool_name"`
	ToolType        string   `json:"tool_type"`
	CodeField       *string  `json:"code_field"`
	ReferenceFields []string `json:"reference_fields"`
	MetadataFields  []string `json:"metadata_fields"`
	MetadataOnly    bool     `json:"metadata_only"`
}

func excelJSONRawHasComplexSchema(schema any, objectRoot, rootOneOf bool) bool {
	switch value := schema.(type) {
	case []any:
		for _, child := range value {
			if excelJSONRawHasComplexSchema(child, false, false) {
				return true
			}
		}
	case map[string]any:
		for key, child := range value {
			switch key {
			case "$ref", "$dynamicRef", "$recursiveRef", "$defs", "definitions", "allOf", "anyOf", "not", "if", "then", "else", "dependencies", "dependentRequired", "dependentSchemas", "patternProperties", "unevaluatedProperties":
				return true
			case "oneOf":
				if !rootOneOf {
					return true
				}
				for _, branch := range child.([]any) {
					if excelJSONRawHasComplexSchema(branch, true, false) {
						return true
					}
				}
				continue
			case "default", "examples", "enum", "const":
				continue
			case "properties":
				if definitions, ok := child.(map[string]any); ok {
					if !objectRoot {
						for _, definition := range definitions {
							if excelJSONRawHasComplexSchema(definition, false, false) {
								return true
							}
						}
					}
					continue
				}
			}
			if excelJSONRawHasComplexSchema(child, false, false) {
				return true
			}
		}
	}
	return false
}

func excelJSONRawDirectProperties(schema any) map[string]any {
	object, ok := schema.(map[string]any)
	if !ok || object["type"] != "object" {
		return nil
	}
	properties, ok := object["properties"].(map[string]any)
	if !ok {
		return nil
	}
	_, hasOneOf := object["oneOf"]
	if hasOneOf {
		branches, ok := object["oneOf"].([]any)
		if !ok || len(branches) == 0 {
			return nil
		}
		for _, value := range append([]any{object}, branches...) {
			branch, ok := value.(map[string]any)
			if !ok || branch["type"] != "object" || branch["additionalProperties"] != false {
				return nil
			}
			branchProperties, ok := branch["properties"].(map[string]any)
			if !ok {
				return nil
			}
			if required, exists := branch["required"]; exists {
				fields, valid := excelJSONRawSchemaStrings(required)
				if !valid {
					return nil
				}
				seen := map[string]bool{}
				for _, field := range fields {
					if _, exists := branchProperties[field]; !exists || seen[field] {
						return nil
					}
					seen[field] = true
				}
			}
			for field, definition := range branchProperties {
				rootDefinition, exists := properties[field]
				left, leftErr := json.Marshal(definition)
				right, rightErr := json.Marshal(rootDefinition)
				if !exists || leftErr != nil || rightErr != nil || string(left) != string(right) {
					return nil
				}
			}
		}
	}
	if excelJSONRawHasComplexSchema(object, true, hasOneOf) {
		return nil
	}
	return properties
}

func excelJSONRawSchemaStrings(value any) ([]string, bool) {
	switch value := value.(type) {
	case []string:
		return value, true
	case []any:
		fields := make([]string, 0, len(value))
		for _, item := range value {
			field, ok := item.(string)
			if !ok {
				return nil, false
			}
			fields = append(fields, field)
		}
		return fields, true
	default:
		return nil, false
	}
}

func excelJSONRawBindTool(tool map[string]any, config OpenAIExcelJSONRawFieldsConfig) excelJSONRawFieldBinding {
	name, _ := tool["name"].(string)
	kind, _ := tool["type"].(string)
	binding := excelJSONRawFieldBinding{ToolName: name, ToolType: kind, ReferenceFields: []string{}, MetadataFields: []string{}, MetadataOnly: true}
	schema, _ := tool["parameters"].(map[string]any)
	declared, _ := schema["properties"].(map[string]any)
	for field := range declared {
		binding.MetadataFields = append(binding.MetadataFields, field)
	}
	sort.Strings(binding.MetadataFields)
	properties := excelJSONRawDirectProperties(schema)
	if kind != "function" || properties == nil {
		return binding
	}
	stringsSet := map[string]bool{}
	var stringsList []string
	for field, value := range properties {
		definition, ok := value.(map[string]any)
		if !ok || strings.Contains(field, "/") {
			continue
		}
		fieldType, direct := definition["type"].(string)
		types, single := excelJSONRawSchemaStrings(definition["type"])
		if (direct && fieldType == "string" || single && len(types) == 1 && types[0] == "string") && !excelJSONRawHasComplexSchema(definition, false, false) {
			stringsSet[field] = true
			stringsList = append(stringsList, field)
		}
	}
	if len(stringsList) == 0 {
		return binding
	}
	sort.Strings(stringsList)
	required := map[string]bool{}
	if value, exists := schema["required"]; exists {
		fields, valid := excelJSONRawSchemaStrings(value)
		if !valid {
			return binding
		}
		for _, field := range fields {
			if stringsSet[field] {
				required[field] = true
			}
		}
	}
	groups := config.Resolve(name)
	var codeCandidates, references []string
	grouped := map[string]bool{}
	for _, field := range groups.Code {
		if stringsSet[field] {
			codeCandidates = append(codeCandidates, field)
		}
	}
	for _, field := range groups.References {
		if stringsSet[field] {
			references = append(references, field)
			grouped[field] = true
		}
	}
	for _, field := range groups.ExtendedSummary {
		grouped[field] = true
	}
	codeField, selected := "", false
	if len(codeCandidates) > 0 {
		codeField, selected = codeCandidates[0], true
	} else if len(required) == 1 {
		for field := range required {
			codeField, selected = field, true
		}
	} else if len(required) > 1 {
		for _, field := range stringsList {
			if required[field] && !grouped[field] {
				codeField, selected = field, true
				break
			}
		}
	}
	if !selected {
		switch {
		case len(codeCandidates) > 0:
			codeField = codeCandidates[0]
		case len(references) > 0:
			codeField = references[0]
		default:
			codeField = stringsList[0]
		}
	}
	binding.CodeField, binding.MetadataOnly = &codeField, false
	transported := map[string]bool{codeField: true}
	for _, field := range references {
		if field != codeField {
			binding.ReferenceFields = append(binding.ReferenceFields, field)
			transported[field] = true
		}
	}
	metadataFields := binding.MetadataFields
	binding.MetadataFields = []string{}
	for _, field := range metadataFields {
		if !transported[field] {
			binding.MetadataFields = append(binding.MetadataFields, field)
		}
	}
	return binding
}

func excelJSONRawBindings(tools []any, config OpenAIExcelJSONRawFieldsConfig) map[string]excelJSONRawFieldBinding {
	bindings := make(map[string]excelJSONRawFieldBinding, len(tools))
	for _, value := range tools {
		tool, _ := value.(map[string]any)
		binding := excelJSONRawBindTool(tool, config)
		bindings[binding.ToolName] = binding
	}
	return bindings
}

func excelJSONRawCloneBindings(bindings map[string]excelJSONRawFieldBinding) map[string]excelJSONRawFieldBinding {
	if bindings == nil {
		return nil
	}
	cloned := make(map[string]excelJSONRawFieldBinding, len(bindings))
	for name, binding := range bindings {
		cloned[name] = binding.clone()
	}
	return cloned
}

func (binding excelJSONRawFieldBinding) clone() excelJSONRawFieldBinding {
	if binding.CodeField != nil {
		field := *binding.CodeField
		binding.CodeField = &field
	}
	binding.ReferenceFields = append([]string{}, binding.ReferenceFields...)
	binding.MetadataFields = append([]string{}, binding.MetadataFields...)
	return binding
}

func excelPreparedJSONRawBinding(prepared *excelPreparedTools, name, kind string) excelJSONRawFieldBinding {
	bindings := prepared.jsonRawBindings
	if bindings == nil {
		// Low-level callers may construct prepared tools without selecting a protocol.
		bindings = excelJSONRawBindings(prepared.tools, excelPreparedJSONRawFields(prepared))
	}
	if binding, ok := bindings[name]; ok && binding.ToolName == name && binding.ToolType == kind {
		return binding
	}
	return excelJSONRawFieldBinding{ToolName: name, ToolType: kind, ReferenceFields: []string{}, MetadataFields: []string{}, MetadataOnly: true}
}

func excelEncodeToolOuterPrepared(prepared *excelPreparedTools, nonce, name, kind string, payload any) (string, error) {
	config := excelPreparedJSONRawFields(prepared)
	if prepared.Protocol == ExcelToolProtocolJSONRaw {
		return excelEncodeJSONRawToolOuter(name, kind, payload, config, excelPreparedJSONRawBinding(prepared, name, kind))
	}
	return excelEncodeToolOuter(prepared.Protocol, nonce, name, kind, payload, config)
}

// Maps have no insertion order. The unbound compatibility path uses sorted map
// keys, while an original argument token supplies its actual top-level key order.
func excelJSONRawArguments(payload any) (map[string]any, []string, error) {
	var arguments map[string]any
	var order []string
	if text, ok := payload.(string); ok {
		if decodeExcelToolJSON([]byte(text), &arguments) != nil || arguments == nil {
			return nil, nil, excelToolError("arguments_object_type")
		}
		parser := &excelJSONTokens{onValue: func(path []any, _ any) {
			if len(path) == 1 {
				order = append(order, path[0].(string))
			}
		}, onClosed: func(path []any, _ byte, _ string, _ int) {
			if len(path) == 1 {
				order = append(order, path[0].(string))
			}
		}}
		parser.feed(text)
	} else {
		var ok bool
		arguments, ok = payload.(map[string]any)
		if !ok || arguments == nil {
			return nil, nil, excelToolError("arguments_object_type")
		}
		for key := range arguments {
			order = append(order, key)
		}
		sort.Strings(order)
	}
	return arguments, order, nil
}

func excelJSONRawArgumentFields(arguments map[string]any, order []string, groups OpenAIExcelJSONRawFieldGroups) []string {
	codeSet, referenceSet := map[string]bool{}, map[string]bool{}
	for _, field := range groups.Code {
		codeSet[field] = true
	}
	for _, field := range groups.References {
		referenceSet[field] = true
	}
	var candidates, references, ordinary []string
	for _, field := range groups.Code {
		if _, ok := arguments[field].(string); ok {
			candidates = append(candidates, field)
		}
	}
	for _, field := range groups.References {
		if _, ok := arguments[field].(string); ok {
			references = append(references, field)
		}
	}
	for _, field := range order {
		if _, ok := arguments[field].(string); ok && !codeSet[field] && !referenceSet[field] && !strings.Contains(field, "/") {
			ordinary = append(ordinary, field)
		}
	}
	if len(candidates) == 0 && len(references) == 0 && len(ordinary) == 0 {
		return []string{}
	}
	first := ""
	if len(candidates) > 0 {
		first = candidates[0]
	} else if len(references) > 0 {
		first = references[0]
	} else {
		first = ordinary[0]
	}
	fields := []string{first}
	for _, field := range references {
		if field != first {
			fields = append(fields, field)
		}
	}
	return fields
}

func excelEncodeJSONRawToolOuter(name, kind string, payload any, config OpenAIExcelJSONRawFieldsConfig, bindings ...excelJSONRawFieldBinding) (string, error) {
	if !excelRawNameValid(name) || kind != "function" && kind != "custom" {
		return "", excelToolError("json_raw_marker_invalid")
	}
	if err := config.Validate(); err != nil {
		return "", err
	}
	outer := excelJSONRawToolOuter{Summary: excelJSONRawMarkerPrefix + kind + "/" + name, ExtendedSummary: "{}", References: []any{}}
	if kind == "custom" {
		input, ok := payload.(string)
		if !ok || !utf8.ValidString(input) {
			return "", excelToolError("custom_input_type")
		}
		outer.Code = input
	} else {
		arguments, order, err := excelJSONRawArguments(payload)
		if err != nil {
			return "", err
		}
		var fields []string
		if len(bindings) == 0 {
			fields = excelJSONRawArgumentFields(arguments, order, config.Resolve(name))
		} else if binding := bindings[0]; binding.ToolName == name && binding.ToolType == kind && !binding.MetadataOnly {
			if binding.CodeField == nil {
				return "", excelToolError("json_raw_fields_invalid")
			}
			bound := append([]string{*binding.CodeField}, binding.ReferenceFields...)
			seen := map[string]bool{}
			_, valid := arguments[*binding.CodeField].(string)
			for _, field := range bound {
				if seen[field] || strings.Contains(field, "/") {
					return "", excelToolError("json_raw_fields_invalid")
				}
				seen[field] = true
				if value, exists := arguments[field]; exists {
					if _, ok := value.(string); !ok {
						valid = false
					}
				}
			}
			// Missing code or a provided non-string slot preserves every value in
			// metadata. Missing optional references compress names and values together.
			if valid {
				for _, field := range bound {
					if _, exists := arguments[field]; exists {
						fields = append(fields, field)
					}
				}
			}
		}
		metadata := cloneExcelObject(arguments)
		for index, field := range fields {
			outer.Summary += "/" + field
			if index == 0 {
				outer.Code = arguments[field].(string)
			} else {
				outer.References = append(outer.References, arguments[field])
			}
			delete(metadata, field)
		}
		if excelValidateToolProtocolNumbers(arguments) != nil {
			return "", excelToolError("invalid_json_number")
		}
		encoded, err := json.Marshal(metadata)
		if err != nil {
			return "", err
		}
		outer.ExtendedSummary = string(encoded)
	}
	encoded, err := json.Marshal(outer)
	if len(encoded) > excelToolOuterMaxBytes {
		return "", excelToolError("response_size_limit")
	}
	return string(encoded), err
}

func excelParseJSONRawMarker(summary string) (mode excelTransportMode, name string, fields []string, err error) {
	if len(summary) > excelToolOuterMaxBytes || !strings.HasPrefix(summary, excelJSONRawMarkerPrefix) {
		return "", "", nil, excelToolError("json_raw_marker_invalid")
	}
	parts := strings.Split(strings.TrimPrefix(summary, excelJSONRawMarkerPrefix), "/")
	if len(parts) < 2 || !excelRawNameValid(parts[1]) {
		return "", "", nil, excelToolError("json_raw_marker_invalid")
	}
	switch parts[0] {
	case "custom":
		if len(parts) != 2 {
			return "", "", nil, excelToolError("json_raw_marker_invalid")
		}
		mode = excelTransportCustom
	case "function":
		mode, fields = excelTransportRAWFunction, parts[2:]
		seen := map[string]bool{}
		for _, field := range fields {
			if seen[field] {
				return "", "", nil, excelToolError("json_raw_fields_invalid")
			}
			seen[field] = true
		}
	default:
		return "", "", nil, excelToolError("json_raw_marker_invalid")
	}
	return mode, parts[1], fields, nil
}

// Resolve authorization separately from the marker's immutable wire spelling.
// Every declared type participates in bare-leaf ambiguity checks.
func excelResolveJSONRawTool(name string, mode excelTransportMode, catalog excelToolCatalog, options ...excelToolOptions) (string, excelToolSpec, error) {
	if spec, exact := catalog[name]; exact {
		return name, spec, nil
	}
	if mode == excelTransportCustom && !strings.Contains(name, ".") {
		key := ""
		var spec excelToolSpec
		for candidate, tool := range catalog {
			if tool.namespace == "" || tool.name == "" || tool.namespace+"."+tool.name != candidate {
				if tool.name == name || strings.HasSuffix(candidate, "."+name) {
					return "", excelToolSpec{}, excelToolError("catalog_mismatch")
				}
				continue
			}
			if tool.name != name {
				continue
			}
			if key != "" {
				return "", excelToolSpec{}, excelToolError("catalog_mismatch")
			}
			key, spec = candidate, tool
		}
		if key != "" {
			return key, spec, nil
		}
	}
	if excelTransportName(name) {
		return "", excelToolSpec{}, excelToolError("nested_batch_transport")
	}
	if len(options) > 0 {
		kind := "function"
		if mode == excelTransportCustom {
			kind = "custom"
		}
		spec, err := excelResolveOutputTool(name, kind, catalog, options[0])
		return name, spec, err
	}
	return "", excelToolSpec{}, excelUnknownWrapper(name)
}

// Only syntactic function metadata errors discard metadata. The lexer retains
// fatal categories separately so duplicate keys, Unicode and limits never recover.
func excelParseJSONRawMetadata(text string, custom bool, observations ...excelDashboardEvidence) (map[string]any, bool, error) {
	var evidence excelDashboardEvidence
	if len(observations) > 0 {
		evidence = observations[0]
	}
	if !utf8.ValidString(text) || strings.HasPrefix(text, "\ufeff") || len(text) > excelToolOuterMaxBytes {
		err := excelToolError("json_raw_metadata_invalid")
		evidence.report("json_raw_metadata", "/extended_summary", text, err)
		return nil, false, err
	}
	var numberErr error
	numberBudget := 65536
	parser := &excelJSONTokens{observe: evidence.ctx != nil, onValue: func(_ []any, value any) {
		if number, ok := value.(json.Number); ok {
			if err := excelValidateToolProtocolNumbers(number); err != nil {
				numberErr = err
			}
			raw := number.String()
			numberBudget -= len(raw)
			if at := strings.IndexAny(raw, "eE"); at >= 0 {
				exponent, err := strconv.Atoi(raw[at+1:])
				if err != nil || exponent > 4096 || exponent < -4096 {
					numberErr = excelToolError("invalid_json_number")
				} else if exponent < 0 {
					numberBudget += exponent
				} else {
					numberBudget -= exponent
				}
			}
			if numberBudget < 0 {
				numberErr = excelToolError("invalid_json_number")
			}
		}
	}}
	parser.feed(text)
	parser.feed(" ")
	if parser.fatal || parser.high != 0 || numberErr != nil {
		evidence.parserFailure("json_raw_metadata", "/extended_summary", text, parser, numberErr)
		return nil, false, excelToolError("json_raw_metadata_invalid")
	}
	if parser.invalid || !parser.complete {
		if evidence.ctx != nil {
			cause := decodeExcelRequestJSON([]byte(text), new(any))
			evidence.parserFailure("json_raw_metadata", "/extended_summary", text, parser, cause)
		}
		if custom {
			return nil, false, excelToolError("json_raw_metadata_invalid")
		}
		return map[string]any{}, true, nil
	}
	var metadata map[string]any
	if evidence.decodeTool("json_raw_metadata", "/extended_summary", []byte(text), &metadata) != nil {
		return nil, false, excelToolError("json_raw_metadata_invalid")
	}
	_, hasStringTitle := metadata["title"].(string)
	if metadata == nil || custom && len(metadata) != 0 && (len(metadata) != 1 || !hasStringTitle) {
		err := excelToolError("json_raw_metadata_invalid")
		evidence.report("json_raw_metadata", "/extended_summary", text, err)
		return nil, false, err
	}
	if custom {
		// The optional title is descriptive. The custom payload comes from code alone.
		return nil, false, nil
	}
	return metadata, false, nil
}

func excelDecodeJSONRawToolOuter(outer map[string]any, opts excelToolOptions) (any, error) {
	mode, name, fields, err := excelParseJSONRawMarker(outer["summary"].(string))
	if err != nil {
		opts.dashboard.report("json_raw_marker", "/summary", outer["summary"], err)
		return nil, err
	}
	evidence := opts.dashboard
	evidence.name, evidence.schema = name, opts.schemas[name]
	references := outer["references"].([]any)
	for _, reference := range references {
		if _, ok := reference.(string); !ok {
			return nil, excelToolError("json_raw_references_invalid")
		}
	}
	metadata, fallback, err := excelParseJSONRawMetadata(outer["extended_summary"].(string), mode == excelTransportCustom, evidence)
	if err != nil {
		return nil, err
	}
	code := outer["code"].(string)
	incomplete := len(fields) > len(references)+1
	envelope := map[string]any{"name": name}
	if mode == excelTransportCustom {
		envelope["input"] = code
	} else {
		if len(fields) == 0 && code != "" {
			return nil, excelToolError("json_raw_code_invalid")
		}
		arguments := map[string]any{}
		actual := 0
		for index, field := range fields {
			value, present := metadata[field]
			if index == 0 {
				if code != "" || !present {
					value = code
				}
			} else if !present {
				if index > len(references) {
					if !fallback {
						return nil, excelToolError("json_raw_field_count")
					}
					break
				}
				value = references[index-1]
			}
			arguments[field] = value
			actual++
		}
		fields = fields[:actual]
		for key, value := range metadata {
			if _, present := arguments[key]; !present {
				arguments[key] = value
			}
		}
		envelope["arguments"] = arguments
	}
	return &excelRawToolEnvelope{mode: mode, name: name, fields: fields, envelope: envelope, metadataFallback: fallback, incomplete: incomplete}, nil
}

// Numeric wire validation is separate from schema validation. Preserve original
// JSON tokens, but reject decimals that the reference decoder cannot round-trip.
func excelValidateToolProtocolNumbers(value any) error {
	if err := validateExcelToolNumberBudget(value); err != nil {
		return err
	}
	var visit func(any) error
	visit = func(value any) error {
		switch v := value.(type) {
		case json.Number:
			if !strings.ContainsAny(v.String(), ".eE") {
				return nil
			}
			if len(v.String()) > 1024 {
				return excelToolError("invalid_json_number")
			}
			number, err := strconv.ParseFloat(v.String(), 64)
			if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
				return excelToolError("invalid_json_number")
			}
			before, validBefore := excelJSONNumber(v)
			after, validAfter := excelJSONNumber(json.Number(strconv.FormatFloat(number, 'g', -1, 64)))
			if !validBefore || !validAfter || before.Cmp(after) != 0 {
				return excelToolError("numeric_precision_unsupported")
			}
		case float64:
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return excelToolError("invalid_json_number")
			}
		case float32:
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				return excelToolError("invalid_json_number")
			}
		case map[string]any:
			for _, child := range v {
				if err := visit(child); err != nil {
					return err
				}
			}
		case []any:
			for _, child := range v {
				if err := visit(child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return visit(value)
}
