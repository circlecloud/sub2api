package service

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

const excelRAWRuntimePrefix = "Client RAW transport runtime. nonce="

const excelCustomNativeCallInstructions = "For a custom tool, only a declaration in the current catalog and permission from tool_choice authorize a call. When its native channel is available, prefer an actual native custom_tool_call, using the tool's declared name and namespace identity and the complete original string input matching its declared format. Treat input as opaque; never parse, split, normalize or execute it. A native custom call needs no run_officejs wrapper. If the native custom channel is unavailable, use run_officejs with the selected transport's custom fallback encoding below. These are alternative routes for the same action: use exactly one, never both. Make an actual tool call; never print call-shaped JSON in ordinary assistant text as a substitute. "

const excelJSONRawFixedBindingInstructions = "Use each tool's json_raw_binding fixed from its schema and this request's field configuration, never from argument key order or actual values. The code_field is fixed; never replace it with another argument. reference_fields are in configuration-list order. If bound code is absent or any provided bound slot is not a string, use empty code, no field suffix, empty references and ALL arguments in metadata. Omit absent optional references from both the summary suffix and references array, keeping the remaining names and values in the same fixed order. Preserve empty strings, empty field names and exact Unicode values. For metadata_only tools, use empty code, no field suffix, empty references and ALL arguments in metadata. Keep slash-bearing field names and all unselected arguments in flat metadata without renaming, splitting or changing nested values. Never add absent optional arguments or defaults. "

func excelToolRuntimeInstructions(_ *excelPreparedTools) string {
	// Nonces belong to individual calls. Request instructions remain deterministic.
	return ""
}

func excelSelectedProtocolInstructions(prepared *excelPreparedTools, parallel bool) string {
	order := "summary, code, extended_summary, destructive, references"
	if prepared.Protocol == ExcelToolProtocolJSONRaw {
		order = "summary, code, extended_summary, references, destructive"
	}
	customCalls := excelHasPermittedCustomTool(prepared.catalog, nil)
	text := "Use the native run_officejs transport for declared client function tools and custom fallback calls; it carries one client call and does not execute Office code. "
	if customCalls {
		text += excelCustomNativeCallInstructions
	}
	text += "For run_officejs calls, emit outer fields in this fixed order: " + order + ". summary, code and extended_summary are strings; destructive is a boolean and references an array. Preserve exact full catalog names including namespace, actual argument values and declared schema. functions.run_officejs is only a display alias of the outer native transport; preserve every exact inner catalog name, including its functions. namespace prefix. A custom tool's format or grammar (including Lark) constrains only that input string, never the outer transport. const declarations, await expressions and Promise.all inside custom input remain opaque client data, not an extra tool or an executable transport wrapper. When a declared client tool supports the requested action, call it using its exact catalog name and schema. "
	if parallel {
		text += "Multiple client tool calls are allowed in this response. "
		if customCalls {
			text += "Return all necessary, ready, independent calls together as separate tool calls, including calls to the same tool with different independent arguments. Prefer native custom_tool_call for permitted custom tools when available, and use run_officejs for function calls and custom fallback calls. Use only one route per action, never duplicate it across routes. The parallel_tool_calls setting applies to the total across native custom and run_officejs routes. "
		} else {
			text += "Return all necessary, ready, independent calls together as separate run_officejs calls, including calls to the same tool with different independent arguments. "
		}
		text += "Each run_officejs call must wrap exactly one client tool call; never put multiple tool calls in one envelope, array, or batch. Wait for earlier results before issuing dependent calls. The client decides execution order and concurrency. "
	} else {
		text += "Return at most one client tool call. "
		if customCalls {
			text += "Count native custom and run_officejs calls together toward this limit; use only one route for the action, never both. "
		}
	}
	if prepared.Protocol == ExcelToolProtocolRAW {
		text += "RAW protocol: function summary is excel2api.probe.raw/function/NONCE/FULL_CLIENT_NAME/FIELD1/FIELD2/... using a fresh lowercase 32-hex nonce chosen separately for each call. List ALL actually present top-level string arguments except description, in deterministic key order. Field names are exact, including Unicode, spaces and empty names; '/' cannot occur in a field name. Zero fields have no suffix; a single empty field adds a trailing '/'. code joins these strings in that same order with <<<NONCE>>> between fields, preserving empty strings, Unicode, quotes, backslashes and newlines with only outer JSON escaping. With zero string fields code is empty. extended_summary is a JSON string encoding description and all remaining non-string arguments; nested strings stay nested. Never duplicate fields or invent omitted optional fields. For custom fallback calls only, summary is exactly excel2api.probe.raw/custom/NONCE/FULL_CLIENT_NAME with no fields; code is the complete opaque original input and extended_summary is the string {}. For multiple fields the delimiter must not occur inside a field value. Single-field code is opaque. Historical calls use the first 32 lowercase hex characters of SHA-256 over UTF-8(excel2api.probe.raw/history/v1: + call_id). "
	} else if prepared.Protocol == ExcelToolProtocolJSONRaw {
		text += "JSON RAW protocol: function summary is excel2api.probe.json/function/FULL_CLIENT_NAME followed by '/' and each transported field. " + excelJSONRawFixedBindingInstructions + "When bound slots are used, list code_field first, then the present reference_fields; code contains the code field's complete exact string and references contains the matching reference strings. extended_summary is a JSON object string containing all remaining arguments. For compatibility with existing calls, only an exactly empty code uses its metadata value when that key exists, preserving its JSON type; otherwise use code, including whitespace-only strings. For later fields, use metadata key presence, then the original fixed reference index. For custom fallback calls only, summary is excel2api.probe.json/custom/FULL_CLIENT_NAME with no field suffix; code is the complete opaque input, extended_summary is the string {}, and references is empty. Do not use RAW nonce markers or a JSON inner-call envelope. "
		text += excelJSONRawToolRoutingHints(prepared)
	} else {
		text += `JSON protocol: summary and extended_summary are ordinary descriptions. code is a JSON string encoding exactly one object: {"name":"FULL_CLIENT_NAME","arguments":{...}} for function tools, or {"name":"FULL_CLIENT_NAME","input":"ORIGINAL_INPUT"} for custom fallback calls only. Emit name before arguments/input. Function arguments must be an object; custom input is an opaque string, even if it looks like JSON. Do not use arrays, aggregate wrappers, string arguments, RAW markers or nested transports. Serialize inner and outer JSON separately; preserve whitespace, Unicode, quotes and backslashes in string values. Serialize twice: serialize the inner call, then the outer arguments using that JSON text as code. Do not hand-build JSON by concatenating payload text. Shell quoting does not change JSON quoting. A single quote (') needs no JSON escape; write it literally. Double quotes inside shell single quotes still need JSON escaping. JSON has no \x.. or \' escapes; never use \x.. or \' escapes. Raw LF, CR, TAB, and NUL inside inner JSON strings are invalid; line breaks between JSON tokens are allowed. A legal outer envelope alone is insufficient: decoding its code must yield valid inner JSON. `
	}
	if prepared.Protocol == ExcelToolProtocolJSON || prepared.Protocol == ExcelToolProtocolRAW {
		text += "For every new JSON or RAW call, outer run_officejs.references=[]; do not put workbook annotations, citations or parameter values in references. "
	} else {
		text += "Only bound client reference strings belong in outer run_officejs.references, in their displayed order; do not add workbook annotations or citations. There is no three-reference limit. "
	}
	if len(prepared.tools) > 0 {
		tool := prepared.tools[0].(map[string]any)
		for _, value := range prepared.tools {
			candidate := value.(map[string]any)
			if candidate["type"] == "custom" {
				tool = candidate
				break
			}
		}
		name, kind := tool["name"].(string), tool["type"].(string)
		var payload any = map[string]any{"TEXT_FIELD": "first line\nsecond \"quoted\" line; sh -c 'echo \"$HOME\"'; C:\\work; literal \\n"}
		if kind == "custom" {
			payload = "<INPUT_MATCHING_THIS_TOOL_FORMAT>"
		} else if prepared.Protocol == ExcelToolProtocolJSONRaw {
			binding := excelPreparedJSONRawBinding(prepared, name, kind)
			if !binding.MetadataOnly && binding.CodeField != nil {
				arguments := map[string]any{*binding.CodeField: payload.(map[string]any)["TEXT_FIELD"]}
				for _, field := range binding.ReferenceFields {
					arguments[field] = "<REFERENCE_VALUE>"
				}
				payload = arguments
			}
		}
		if example, err := excelEncodeToolOuterPrepared(prepared, strings.Repeat("0", 32), name, kind, payload); err == nil {
			if kind == "custom" {
				text += "Custom fallback example (only when the native custom channel is unavailable).\n"
			}
			text += "Structure illustration only; replace placeholder fields/input using the selected catalog schema. Encoding descriptions are not an instruction to execute a serializer or call an extra tool. The placeholder is not executable and does not claim to satisfy this tool's grammar.\n"
			if prepared.Protocol == ExcelToolProtocolJSON {
				var outer excelToolOuter
				if json.Unmarshal([]byte(example), &outer) == nil {
					text += "Inner JSON: " + outer.Code + "\n"
				}
			}
			text += "Outer arguments JSON: " + example + "\n"
		}
	}
	return text
}

func excelJSONRawToolRoutingHints(prepared *excelPreparedTools) string {
	var hints strings.Builder
	for _, value := range prepared.tools {
		tool, _ := value.(map[string]any)
		if tool["type"] != "function" {
			continue
		}
		name, _ := tool["name"].(string)
		encodedName, _ := json.Marshal(name)
		fixed := excelPreparedJSONRawBinding(prepared, name, "function")
		binding, _ := json.Marshal(fixed)
		hints.WriteString("Tool " + string(encodedName) + ": fixed JSON RAW binding " + string(binding) + ". Use these exact slots for this request's calls and history. Never add absent optional arguments or defaults.\n")
		schema, _ := tool["parameters"].(map[string]any)
		properties, _ := schema["properties"].(map[string]any)
		requiredFields, _ := excelJSONRawSchemaStrings(schema["required"])
		for _, key := range []string{"$ref", "$dynamicRef", "$recursiveRef"} {
			if _, referenced := schema[key]; referenced {
				properties, requiredFields = nil, nil
				break
			}
		}
		required := map[string]bool{}
		for _, field := range requiredFields {
			required[field] = true
		}
		constraints := func(field string) string {
			text := ""
			if required[field] {
				text = " Required."
			}
			definition, _ := properties[field].(map[string]any)
			if !excelJSONRawHasComplexSchema(definition, false, false) {
				if values, ok := definition["enum"].([]any); ok && len(values) > 0 {
					if encoded, err := json.Marshal(values); err == nil {
						text += " Allowed values: " + string(encoded) + "."
					}
				}
			}
			return text
		}
		writeField := func(field, target, suffix string) {
			encoded, _ := json.Marshal(field)
			hints.WriteString("Client argument " + string(encoded) + " -> " + target + "." + suffix + constraints(field) + "\n")
		}
		transported := map[string]bool{}
		if !fixed.MetadataOnly && fixed.CodeField != nil {
			transported[*fixed.CodeField] = true
			writeField(*fixed.CodeField, "outer run_officejs.code", " Copy the complete original string unchanged.")
			optionalBefore := false
			for index, field := range fixed.ReferenceFields {
				target := "outer run_officejs.references[" + strconv.Itoa(index) + "]"
				suffix := " Copy the complete original string unchanged."
				if optionalBefore {
					target = "outer run_officejs.references[k]"
					suffix += " k is the number of supplied preceding bound reference fields."
				}
				if !required[field] {
					suffix += " Include only if supplied."
					optionalBefore = true
				}
				writeField(field, target, suffix)
				transported[field] = true
			}
		}
		metadata := map[string]bool{}
		for field := range properties {
			if !transported[field] {
				metadata[field] = true
			}
		}
		for field := range required {
			if !transported[field] {
				metadata[field] = true
			}
		}
		fields := make([]string, 0, len(metadata))
		for field := range metadata {
			fields = append(fields, field)
		}
		sort.Strings(fields)
		for _, field := range fields {
			encoded, _ := json.Marshal(field)
			writeField(field, "the "+string(encoded)+" key of the JSON object encoded in outer run_officejs.extended_summary", " Preserve its original JSON type and value.")
		}
		baseSummary := excelJSONRawMarkerPrefix + "function/" + name
		metadataIntro := "Use"
		if !fixed.MetadataOnly && fixed.CodeField != nil {
			codeField, _ := json.Marshal(*fixed.CodeField)
			codeSummary := baseSummary + "/" + *fixed.CodeField
			encodedSummary, _ := json.Marshal(codeSummary)
			codePresent := "When client argument " + string(codeField) + " is present (including an empty string), "
			if len(fixed.ReferenceFields) == 0 {
				hints.WriteString(codePresent + "outer run_officejs.summary must be exactly " + string(encodedSummary) + ".\nouter run_officejs.references=[].\n")
			} else {
				referenceFields, _ := json.Marshal(fixed.ReferenceFields)
				fullSummary, _ := json.Marshal(codeSummary + "/" + strings.Join(fixed.ReferenceFields, "/"))
				hints.WriteString(codePresent + "start outer run_officejs.summary with exactly " + string(encodedSummary) + ". " +
					"Append '/' and the exact field name for each supplied bound reference string (including empty strings), in this order " + string(referenceFields) + ". " +
					"Match outer run_officejs.references to those suffixes, with no placeholders. " +
					"If the bound code and all listed references are supplied in schema-valid client arguments, outer run_officejs.summary must be exactly " + string(fullSummary) + ".\n")
			}
			if required[*fixed.CodeField] {
				continue
			}
			metadataIntro = "Only if the complete original schema permits valid client arguments without " + string(codeField) + " and that argument is omitted, use"
		}
		encodedSummary, _ := json.Marshal(baseSummary)
		hints.WriteString(metadataIntro + " the all-metadata layout with outer run_officejs.summary exactly " + string(encodedSummary) +
			", outer run_officejs.code=\"\", and outer run_officejs.references=[]. " +
			"Put every supplied client argument in the JSON object encoded in outer run_officejs.extended_summary.\n")
	}
	return hints.String()
}

// Keep the displayed catalog and recorded catalog derived from the same final
// definitions without adding transport annotations to the business declarations.
func excelSelectedToolDefinitions(prepared *excelPreparedTools) []any {
	definitions := cloneExcelTools(prepared.tools)
	for _, value := range definitions {
		tool := value.(map[string]any)
		tool["transport"] = map[string]any{"mode": string(prepared.Protocol)}
		if prepared.Protocol == ExcelToolProtocolJSONRaw && tool["type"] == "function" {
			name := tool["name"].(string)
			tool["json_raw_fields"] = excelPreparedJSONRawFields(prepared).Resolve(name)
			tool["json_raw_binding"] = excelPreparedJSONRawBinding(prepared, name, "function").clone()
		}
	}
	return definitions
}

func excelSelectedToolInstructions(prepared *excelPreparedTools, raw any, choice map[string]any, parallel bool) (string, error) {
	encoded, err := json.Marshal(excelSelectedToolDefinitions(prepared))
	if err != nil {
		return "", err
	}
	return "This request comes from an external API client, not a live Excel workbook. Native Office, workbook and connector tools are unavailable. The caller executes client tools and returns results. " + excelToolAuthorityInstructions + excelSelectedProtocolInstructions(prepared, parallel) + excelToolGuidance(prepared.tools, prepared.catalog, choice) + excelNamespaceContext(raw, prepared.catalog) + "Available client tools: " + string(encoded), nil
}
