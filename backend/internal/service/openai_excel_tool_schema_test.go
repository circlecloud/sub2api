package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExcelDraft2020ToolSchemaKeywords(t *testing.T) {
	for _, tc := range []struct{ name, schema, valid, invalid string }{
		{"numbers", `{"properties":{"x":{"type":"number","exclusiveMinimum":1,"maximum":3,"multipleOf":0.25}}}`, `{"x":1.25}`, `{"x":1.3}`},
		{"exact_integer", `{"properties":{"x":{"type":"integer","minimum":9007199254740993,"maximum":9007199254740993}}}`, `{"x":9007199254740993}`, `{"x":9007199254740992}`},
		{"strings", `{"properties":{"x":{"type":"string","minLength":2,"maxLength":3,"pattern":"^中"}}}`, `{"x":"中文"}`, `{"x":"文中"}`},
		{"arrays", `{"properties":{"x":{"type":"array","minItems":2,"maxItems":3,"uniqueItems":true,"prefixItems":[{"const":"first"}],"items":{"type":"integer"},"contains":{"const":2},"minContains":1,"maxContains":1}}}`, `{"x":["first",2]}`, `{"x":["first",2,2]}`},
		{"allOf_anyOf_not", `{"properties":{"x":{"allOf":[{"type":"integer"},{"anyOf":[{"const":2},{"const":4}]}],"not":{"const":4}}}}`, `{"x":2}`, `{"x":4}`},
		{"oneOf", `{"properties":{"x":{"oneOf":[{"type":"number"},{"type":"integer"}]}}}`, `{"x":1.5}`, `{"x":1}`},
		{"conditional", `{"if":{"properties":{"kind":{"const":"a"}},"required":["kind"]},"then":{"required":["a"]},"else":{"required":["b"]}}`, `{"kind":"a","a":1}`, `{"kind":"a","b":1}`},
		{"dependencies", `{"dependentRequired":{"a":["b"]},"dependentSchemas":{"b":{"required":["c"]}}}`, `{"a":1,"b":2,"c":3}`, `{"a":1,"b":2}`},
		{"property_names_patterns", `{"propertyNames":{"pattern":"^[a-z]+$"},"patternProperties":{"^x":{"type":"integer"}},"additionalProperties":{"type":"string"}}`, `{"xval":2,"other":"ok"}`, `{"xval":"wrong"}`},
		{"unevaluated", `{"allOf":[{"properties":{"x":{"type":"integer"}}}],"unevaluatedProperties":false}`, `{"x":2}`, `{"x":2,"other":1}`},
		{"boolean_nested", `{"properties":{"x":true,"blocked":false}}`, `{"x":{"anything":true}}`, `{"blocked":null}`},
		{"local_ref", `{"$defs":{"positive":{"type":"integer","minimum":1}},"properties":{"x":{"$ref":"#/$defs/positive"}}}`, `{"x":2}`, `{"x":0}`},
		{"anchor", `{"$defs":{"positive":{"$anchor":"positive","type":"integer","minimum":1}},"properties":{"x":{"$ref":"#positive"}}}`, `{"x":2}`, `{"x":0}`},
		{"embedded_resource", `{"$defs":{"positive":{"$id":"positive.json","type":"integer","minimum":1}},"properties":{"x":{"$ref":"positive.json"}}}`, `{"x":2}`, `{"x":0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var schema, valid, invalid any
			require.NoError(t, decodeExcelToolJSON([]byte(tc.schema), &schema))
			require.NoError(t, decodeExcelToolJSON([]byte(tc.valid), &valid))
			require.NoError(t, decodeExcelToolJSON([]byte(tc.invalid), &invalid))
			compiled, err := compileExcelToolSchemas([]any{map[string]any{"type": "function", "name": "test", "parameters": schema}})
			require.NoError(t, err)
			require.NoError(t, validateExcelToolArguments("test", valid, compiled))
			require.ErrorContains(t, validateExcelToolArguments("test", invalid, compiled), "schema_mismatch")
		})
	}
	// The compiler defaults intentionally leave format as annotation.
	require.True(t, excelTestSchemaMatches(t, map[string]any{"x": "not-an-email"}, map[string]any{"properties": map[string]any{"x": map[string]any{"type": "string", "format": "email"}}}))
}

func TestExcelToolSchemaExternalResourcesAndSafeDiagnostics(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	for _, schema := range []any{
		true, false, []any{}, "object",
		map[string]any{"type": "private-invalid-type"},
		map[string]any{"$ref": server.URL + "/private-schema"},
		map[string]any{"$ref": "file:///private-schema"},
		map[string]any{"$schema": server.URL + "/private-dialect"},
		map[string]any{"description": strings.Repeat("x", 1<<20)},
		map[string]any{"maximum": json.Number("1e4097")},
	} {
		_, err := prepareExcelTools(map[string]any{"tools": []any{map[string]any{"type": "function", "name": "test", "parameters": schema}}})
		require.ErrorContains(t, err, "schema_invalid")
		require.NotContains(t, err.Error(), "private")
		require.NotContains(t, err.Error(), server.URL)
	}
	require.Zero(t, requests.Load())
	for _, schema := range []any{nil, map[string]any{}} {
		_, err := prepareExcelTools(map[string]any{"tools": []any{map[string]any{"type": "function", "name": "test", "parameters": schema}}})
		require.NoError(t, err)
	}
	// An explicit older dialect remains the compiler's authority.
	compiled, err := compileExcelToolSchemas([]any{map[string]any{"type": "function", "name": "test", "parameters": map[string]any{"$schema": "http://json-schema.org/draft-07/schema#", "properties": map[string]any{"x": map[string]any{"const": 1}}}}})
	require.NoError(t, err)
	require.Error(t, validateExcelToolArguments("test", map[string]any{"x": 2}, compiled))
}

func TestExcelJSONRawRootOneOfRetainsSchemaValidation(t *testing.T) {
	var tool map[string]any
	require.NoError(t, decodeExcelToolJSON([]byte(`{"type":"function","name":"choose","parameters":{"type":"object","properties":{"body":{"type":"string"},"count":{"type":"integer"}},"additionalProperties":false,"oneOf":[{"type":"object","properties":{"body":{"type":"string"}},"required":["body"],"additionalProperties":false},{"type":"object","properties":{"count":{"type":"integer"}},"required":["count"],"additionalProperties":false}]}}`), &tool))
	binding := excelJSONRawBindTool(tool, DefaultOpenAIExcelJSONRawFieldsConfig())
	require.False(t, binding.MetadataOnly)
	require.Equal(t, "body", *binding.CodeField)
	compiled, err := compileExcelToolSchemas([]any{tool})
	require.NoError(t, err)
	for _, payload := range []map[string]any{{"body": "full"}, {"count": json.Number("7")}} {
		wire, err := excelEncodeJSONRawToolOuter("choose", "function", payload, DefaultOpenAIExcelJSONRawFieldsConfig(), binding)
		require.NoError(t, err)
		decoded, err := excelDecodeToolOuter(map[string]any{"arguments": wire}, excelToolOptions{Protocol: ExcelToolProtocolJSONRaw})
		require.NoError(t, err)
		require.NoError(t, validateExcelToolArguments("choose", decoded.(*excelRawToolEnvelope).envelope["arguments"], compiled))
	}
	for _, payload := range []map[string]any{{}, {"body": "full", "count": 7}, {"body": 7}, {"count": 1.5}} {
		require.ErrorContains(t, validateExcelToolArguments("choose", payload, compiled), "schema_mismatch")
	}
}

func TestExcelToolNumberValidationBudgets(t *testing.T) {
	for _, value := range []any{
		json.Number("1e4097"), json.Number("1e-4097"), json.Number(strings.Repeat("9", 4097)),
		[]any{json.Number("1e99999999999999999999")},
	} {
		require.Error(t, validateExcelToolNumberBudget(value))
	}
	var deep any = nil
	for range 129 {
		deep = []any{deep}
	}
	require.Error(t, validateExcelToolNumberBudget(deep))
	many := make([]any, 0, 17)
	for range 17 {
		many = append(many, json.Number("1e4096"))
	}
	require.Error(t, validateExcelToolNumberBudget(many))
	for _, value := range []any{json.Number("1e4096"), json.Number("1e-4096"), json.Number(strings.Repeat("9", 4096)), json.Number("9007199254740993")} {
		require.NoError(t, validateExcelToolNumberBudget(value))
	}
}

func TestExcelPreparedToolsCompileFinalDirectoryAndReuseSchemas(t *testing.T) {
	old := []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "invalid-obsolete-schema"}}}
	final := []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object", "properties": map[string]any{"n": map[string]any{"minimum": 2}}}}}
	conflict := map[string]any{"tools": final, "input": []any{map[string]any{"type": "additional_tools", "tools": old}}}
	_, err := prepareExcelTools(conflict)
	require.ErrorContains(t, err, "conflicting duplicate Excel tool")
	raw := map[string]any{"tools": final, "input": []any{map[string]any{"type": "additional_tools", "tools": cloneExcelTools(final)}}}
	before := excelJSON(t, raw)
	prepared, err := prepareExcelTools(raw)
	require.NoError(t, err)
	require.Equal(t, before, excelJSON(t, raw))
	require.Len(t, prepared.options.compiledSchemas, 1)
	schema := prepared.options.compiledSchemas["lookup"]
	_, catalog, err := excelCanonicalTools(final)
	require.NoError(t, err)
	require.Equal(t, catalog, prepared.catalog)
	prepared.options.Protocol = ExcelToolProtocolJSON
	for range 3 {
		_, _, err := decodeExcelToolBatch(excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"n": 1}}), prepared.catalog, prepared.options)
		require.ErrorContains(t, err, "schema_mismatch")
		require.Same(t, schema, prepared.options.compiledSchemas["lookup"])
	}
}

func TestExcelPreparedToolsPreserveManagedToolDegradation(t *testing.T) {
	declarations := []any{nil, map[string]any{"type": "web_search", "parameters": false}, map[string]any{"type": "FUNCTION", "name": "ignored", "parameters": false}, map[string]any{"parameters": false}}
	prepared, err := prepareExcelTools(map[string]any{"tools": declarations})
	require.NoError(t, err)
	require.Empty(t, prepared.catalog)
	require.Empty(t, prepared.options.compiledSchemas)
	require.Equal(t, declarations, prepared.declarations)
}

func TestExcelCompleteArgumentsSchemaAcrossTransports(t *testing.T) {
	tools := []any{map[string]any{"type": "function", "name": "script", "parameters": map[string]any{"type": "object", "required": []any{"code", "timeout"}, "properties": map[string]any{"code": map[string]any{"type": "string", "minLength": 2}, "timeout": map[string]any{"type": "integer", "minimum": 1}}, "additionalProperties": false}}}
	prepared, err := prepareExcelTools(map[string]any{"tools": tools}, ExcelToolProtocolJSON)
	require.NoError(t, err)
	for _, args := range []map[string]any{{"code": "x", "timeout": 2}, {"code": "raw", "timeout": 0}, {"code": "raw"}} {
		for _, transport := range []string{"raw", "json", "direct"} {
			opts := prepared.options
			opts.Protocol, opts.RequestNonce = ExcelToolProtocolJSON, strings.Repeat("a", 32)
			native := map[string]any{"type": "function_call", "name": "script", "call_id": "native-direct", "status": "completed", "arguments": string(excelJSON(t, args))}
			if transport != "direct" {
				opts.Protocol = ExcelToolProtocol(transport)
				encoded, err := excelEncodeToolOuter(opts.Protocol, opts.RequestNonce, "script", "function", args)
				require.NoError(t, err)
				native["name"], native["arguments"] = "run_officejs", encoded
			}
			_, _, err := decodeExcelToolBatch(native, prepared.catalog, opts)
			require.ErrorContains(t, err, "schema_mismatch")
		}
	}
}
