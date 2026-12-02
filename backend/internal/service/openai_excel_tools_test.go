package service

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
	"time"
)

func excelTestToolInstructions(protocol ExcelToolProtocol, raw any, parallel ...bool) (string, excelToolCatalog, error) {
	tools, catalog, err := excelCanonicalTools(raw)
	if err != nil {
		return "", nil, err
	}
	prepared := &excelPreparedTools{Protocol: protocol, tools: tools, catalog: catalog}
	text, err := excelToolInstructionsPrepared(prepared, raw, nil, len(parallel) == 0 || parallel[0])
	return text, catalog, err
}

func excelTestToolProtocolReminder(protocol ExcelToolProtocol, raw any, parallel bool) (string, error) {
	tools, catalog, err := excelCanonicalTools(raw)
	if err != nil {
		return "", err
	}
	return excelToolProtocolReminderPrepared(&excelPreparedTools{Protocol: protocol, tools: tools, catalog: catalog}, parallel)
}

func excelTestJSONOptions(t *testing.T, raw map[string]any) excelToolOptions {
	t.Helper()
	prepared, err := prepareExcelTools(raw, ExcelToolProtocolJSON)
	require.NoError(t, err)
	prepared.options.Protocol = ExcelToolProtocolJSON
	return prepared.options
}

func excelTestDecodeJSONCall(native map[string]any, catalog excelToolCatalog) (map[string]any, error) {
	calls, _, err := decodeExcelToolBatch(native, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON})
	if err != nil {
		return nil, err
	}
	return calls[0], nil
}

func excelTestCompiledOptions(t *testing.T, opts excelToolOptions) excelToolOptions {
	t.Helper()
	tools := make([]any, 0, len(opts.schemas))
	for name, schema := range opts.schemas {
		tools = append(tools, map[string]any{"name": name, "type": "function", "parameters": schema})
	}
	compiled, err := compileExcelToolSchemas(tools)
	require.NoError(t, err)
	opts.compiledSchemas = compiled
	return opts
}

func excelTestSchemaMatches(t *testing.T, value, schema any) bool {
	t.Helper()
	compiled, err := compileExcelToolSchemas([]any{map[string]any{"name": "test", "type": "function", "parameters": schema}})
	require.NoError(t, err)
	return validateExcelToolArguments("test", value, compiled) == nil
}

func excelTestCatalog(kinds map[string]string) excelToolCatalog {
	catalog := excelToolCatalog{}
	for name, kind := range kinds {
		catalog[name] = excelToolSpec{kind: kind, name: name}
	}
	return catalog
}

func excelTestNamespaceTools(namespace string, tools ...any) []any {
	return []any{map[string]any{"type": "namespace", "name": namespace, "description": "synthetic directory", "tools": tools}}
}

func TestExcelStableItemIdentityAndOpaqueCallIDs(t *testing.T) {
	tools := excelTestNamespaceTools("tools", map[string]any{"type": "custom", "name": "patch"}, map[string]any{"type": "function", "name": "python"})
	prepared, err := prepareExcelTools(map[string]any{"tools": tools}, ExcelToolProtocolRAW)
	require.NoError(t, err)
	prepared.options.Protocol, prepared.options.RequestNonce = ExcelToolProtocolRAW, strings.Repeat("a", 32)
	for _, invalidID := range []any{nil, "", json.Number("1"), map[string]any{"unexpected": true}, []any{"unexpected"}} {
		for _, kind := range []string{"custom", "function"} {
			name, payload, prefix := "tools.python", any(map[string]any{"code": "raw"}), "fc_"
			if kind == "custom" {
				name, payload, prefix = "tools.patch", "raw", "ctc_"
			}
			encoded, err := excelEncodeToolOuter(prepared.options.Protocol, prepared.options.RequestNonce, name, kind, payload)
			require.NoError(t, err)
			native := map[string]any{"type": "function_call", "name": "run_officejs", "id": invalidID, "call_id": "opaque-中文-\\\"", "arguments": encoded, "status": "completed"}
			before := excelJSON(t, native)
			out, _, _, err := prepareExcelOutput([]any{native}, prepared.catalog, prepared.options)
			require.NoError(t, err)
			call := out[0].(map[string]any)
			require.Equal(t, native["call_id"], call["call_id"])
			require.Equal(t, prefix+excelDigest(native["call_id"])[:32], call["id"])
			require.Equal(t, before, excelJSON(t, native))
			delete(native, "id")
			missing, _, _, err := prepareExcelOutput([]any{native}, prepared.catalog, prepared.options)
			require.NoError(t, err)
			require.Equal(t, call["id"], missing[0].(map[string]any)["id"])
		}
	}
	catalog := excelTestCatalog(map[string]string{"lookup": "function", "patch": "custom"})
	a := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{}})
	delete(a, "id")
	b := cloneExcelObject(a)
	b["call_id"] = "second-call"
	out, _, _, err := prepareExcelOutput([]any{a, b}, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
	require.NoError(t, err)
	require.NotEqual(t, out[0].(map[string]any)["id"], out[1].(map[string]any)["id"])
	for _, pair := range [][]any{
		{a, map[string]any{"type": "message", "id": out[0].(map[string]any)["id"]}},
		{map[string]any{"type": "message", "id": out[0].(map[string]any)["id"]}, a},
	} {
		_, _, _, err := prepareExcelOutput(pair, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
		require.Error(t, err)
	}
	for _, callID := range []any{nil, "", []any{}, map[string]any{}} {
		a["call_id"] = callID
		require.NotPanics(t, func() {
			_, _, _, err := prepareExcelOutput([]any{a}, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			require.ErrorContains(t, err, "invalid_native_identity")
		})
	}
	direct := map[string]any{"type": "custom_tool_call", "name": "patch", "call_id": "direct-custom", "input": "raw"}
	call, err := decodeExcelDirectCall(direct, catalog)
	require.NoError(t, err)
	require.NotContains(t, call, "id")
	require.Equal(t, direct, call)
	jsonCustom := excelNativeCall(t, map[string]any{"name": "patch", "input": "raw"})
	delete(jsonCustom, "id")
	call, err = excelTestDecodeJSONCall(jsonCustom, catalog)
	require.NoError(t, err)
	require.Equal(t, "ctc_"+excelDigest("call_native")[:32], call["id"])
	jsonCustom["id"] = "native-id"
	call, err = excelTestDecodeJSONCall(jsonCustom, catalog)
	require.NoError(t, err)
	require.Equal(t, "ctc_call_native", call["id"])
	require.True(t, excelNativeIdentityEqual(map[string]any{"x": []any{json.Number("1")}}, map[string]any{"x": []any{json.Number("1")}}))
	require.False(t, excelNativeIdentityEqual(json.Number("1"), float64(1)))
	require.False(t, excelNativeIdentityEqual(nil, ""))
}

func TestExcelUnknownWrapperDiagnosticHasLocalProvenance(t *testing.T) {
	catalog := excelTestCatalog(map[string]string{"lookup": "function"})
	_, _, err := decodeExcelToolBatch(excelNativeCall(t, map[string]any{"name": "unknown_tool", "arguments": map[string]any{}}), catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON})
	var unknown excelUnknownToolWrapperError
	require.ErrorAs(t, err, &unknown)
	require.Equal(t, "unknown_tool", unknown.Target)
	var local excelToolValidationError
	require.ErrorAs(t, err, &local)
	require.Equal(t, "catalog_mismatch", local.reason)
	require.NotContains(t, err.Error(), "unknown_tool")
	for _, native := range []map[string]any{
		{"type": "function_call", "name": "unknown_tool", "call_id": "native", "arguments": "{}"},
		{"type": "custom_tool_call", "name": "unknown_tool", "call_id": "native", "id": "item_native", "input": "synthetic"},
		excelNativeCall(t, map[string]any{"name": "lookup", "tool": "unknown_tool", "arguments": map[string]any{}}),
	} {
		_, _, err := decodeExcelToolBatch(native, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON})
		require.Error(t, err)
		_, typed := err.(excelUnknownToolWrapperError)
		require.False(t, typed)
	}
}

func TestExcelDynamicToolDirectoryConsistency(t *testing.T) {
	declaration := func(version int) []any {
		return excelTestNamespaceTools("functions", map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object", "properties": map[string]any{"version": map[string]any{"const": version}}}})
	}
	for _, top := range []bool{false, true} {
		t.Run(fmt.Sprintf("top=%v", top), func(t *testing.T) {
			message := map[string]any{"role": "user", "content": "synthetic prompt"}
			raw := map[string]any{"tools": []any{}, "input": []any{
				map[string]any{"type": "additional_tools", "id": "directory_1", "tools": declaration(1)},
				message,
				map[string]any{"type": "tool_search_output", "call_id": "search_2", "tools": declaration(1)},
				map[string]any{"type": "additional_tools", "tools": []any{}},
			}}
			wantVersion := 1
			if top {
				raw["tools"] = declaration(1)
			}
			identity := cloneExcelObject(raw)["input"]
			opts := excelTestJSONOptions(t, raw)
			require.NoError(t, excelCollectRequestTools(raw))
			require.Equal(t, []any{message}, raw["input"])
			require.Len(t, identity, 4)
			canonical, catalog, err := excelCanonicalTools(raw["tools"])
			require.NoError(t, err)
			require.Equal(t, excelToolSpec{kind: "function", name: "lookup", namespace: "functions"}, catalog["functions.lookup"])
			require.Len(t, canonical, 1)
			parameters := canonical[0].(map[string]any)["parameters"]
			require.True(t, excelTestSchemaMatches(t, map[string]any{"version": wantVersion}, parameters))
			require.False(t, excelTestSchemaMatches(t, map[string]any{"version": 0}, parameters))
			require.True(t, excelJSONEqual(raw["tools"], opts.declared))
			require.Equal(t, "namespace", opts.declared[0].(map[string]any)["type"])
			require.Equal(t, "synthetic directory", opts.declared[0].(map[string]any)["description"])
			require.Equal(t, parameters, opts.schemas["functions.lookup"])
			before := excelJSON(t, raw)
			require.NoError(t, excelCollectRequestTools(raw))
			require.JSONEq(t, string(before), string(excelJSON(t, raw)))
		})
	}
}

func TestExcelDynamicToolDirectoryPreservesPartialNamespaceAndManagedProjection(t *testing.T) {
	schema := map[string]any{"type": "object", "properties": map[string]any{"large": map[string]any{"const": json.Number("9007199254740993")}}}
	old := excelTestNamespaceTools("functions", map[string]any{"type": "custom", "name": "exec", "description": "current declaration"}, map[string]any{"type": "namespace", "name": "nested", "description": "nested description", "tools": []any{map[string]any{"type": "function", "name": "lookup", "inputSchema": schema}}})
	updated := excelTestNamespaceTools("functions", map[string]any{"type": "custom", "name": "exec", "description": "current declaration"})
	managed := map[string]any{"type": "web_search", "name": "functions.exec"}
	message := map[string]any{"type": "message", "role": "user", "content": "synthetic prompt"}
	call := map[string]any{"type": "custom_tool_call", "name": "old.exec", "id": "old_item", "call_id": "old_call", "input": "synthetic history"}
	result := map[string]any{"type": "custom_tool_call_output", "call_id": "old_call", "output": "synthetic result"}
	raw := map[string]any{"tools": []any{managed}, "input": []any{map[string]any{"type": "additional_tools", "tools": old}, message, call, map[string]any{"type": "tool_search_output", "tools": updated}, result}}
	require.NoError(t, excelCollectRequestTools(raw))
	require.Equal(t, []any{message, call, result}, raw["input"])
	declared := cloneExcelTools(raw["tools"].([]any))
	require.Equal(t, managed, raw["tools"].([]any)[2])
	first := raw["tools"].([]any)[0].(map[string]any)["tools"].([]any)
	require.Len(t, first, 1)
	nested := first[0].(map[string]any)
	require.Equal(t, "nested description", nested["description"])
	require.Contains(t, nested["tools"].([]any)[0].(map[string]any), "inputSchema")
	degradeExcelUnsupportedTools(context.Background(), excelTestAccount(), raw)
	_, catalog, err := excelCanonicalTools(raw["tools"])
	require.NoError(t, err)
	require.Len(t, catalog, 2)
	require.Equal(t, excelToolSpec{kind: "custom", name: "exec", namespace: "functions"}, catalog["functions.exec"])
	require.Equal(t, excelToolSpec{kind: "function", name: "lookup", namespace: "functions.nested"}, catalog["functions.nested.lookup"])
	opts := excelTestJSONOptions(t, raw)
	opts.declared = declared
	require.True(t, excelJSONEqual(schema, opts.schemas["functions.nested.lookup"]))
	response := map[string]any{"tools": []any{"upstream"}}
	opts.restoreExcelEnvelope(response)
	require.True(t, excelJSONEqual(declared, response["tools"]))
}

func TestExcelDynamicToolDirectoryValidation(t *testing.T) {
	conflict := []any{map[string]any{"type": "custom", "name": "exec"}, map[string]any{"type": "function", "name": "exec"}}
	for _, tools := range []any{nil, "not-an-array", []any{nil}, excelTestNamespaceTools("functions", map[string]any{"type": "custom"}), conflict} {
		for _, carrier := range []string{"additional_tools", "tool_search_output"} {
			raw := map[string]any{"tools": excelTestNamespaceTools("functions", map[string]any{"type": "custom", "name": "exec"}), "input": []any{map[string]any{"type": carrier, "tools": tools}}}
			require.Error(t, excelCollectRequestTools(raw))
		}
	}
	raw := map[string]any{"tools": conflict, "input": []any{map[string]any{"type": "additional_tools", "tools": []any{}}}}
	require.Error(t, excelCollectRequestTools(raw))
	business := []any{
		map[string]any{"type": "message", "tools": conflict, "additional_tools": map[string]any{"tools": conflict}},
		map[string]any{"type": "custom_tool_call_output", "call_id": "old", "output": map[string]any{"tools": conflict}},
	}
	raw = map[string]any{"input": business}
	require.NoError(t, excelCollectRequestTools(raw))
	require.NotContains(t, raw, "tools")
	require.Equal(t, business, raw["input"])
}

func TestExcelDirectNativeToolResolution(t *testing.T) {
	for _, kind := range []string{"function", "custom"} {
		t.Run(kind, func(t *testing.T) {
			leaf := map[string]any{"type": kind, "name": "exec", "parameters": map[string]any{"type": "object", "required": []any{"large"}, "properties": map[string]any{"large": map[string]any{"const": json.Number("9007199254740993")}}}}
			tools := excelTestNamespaceTools("functions", leaf)
			_, catalog, err := excelCanonicalTools(tools)
			require.NoError(t, err)
			opts := excelTestJSONOptions(t, map[string]any{"tools": tools})
			field, callType, text := "arguments", "function_call", `{"large":9007199254740993, "unicode":"合成\\n"}`
			if kind == "custom" {
				field, callType, text = "input", "custom_tool_call", "synthetic\n合成\\n9007199254740993"
			}
			base := map[string]any{"type": callType, "name": "exec", "id": "native_item", "call_id": "native_call", field: text}
			for _, identity := range []map[string]any{
				{"name": "exec"}, {"name": "functions.exec"}, {"name": "exec", "namespace": "functions"}, {"name": "codex_client__functions.exec"},
			} {
				native := cloneExcelObject(base)
				for key, value := range identity {
					native[key] = value
				}
				before := cloneExcelObject(native)
				if kind == "custom" && strings.HasPrefix(identity["name"].(string), "codex_client__") {
					require.False(t, excelToolOutputAllowed(native, catalog, opts))
					_, err := decodeExcelToolMember(native, nil, catalog, opts, 0, false)
					require.Error(t, err)
					continue
				}
				require.True(t, excelToolOutputAllowed(native, catalog, opts))
				call, err := decodeExcelToolMember(native, nil, catalog, opts, 0, false)
				require.NoError(t, err)
				if kind == "custom" {
					require.Equal(t, before, call)
					continue
				}
				require.Equal(t, "functions.exec", excelCallQualifiedName(call))
				require.Equal(t, text, call[field])
				require.Equal(t, native["id"], call["id"])
				require.Equal(t, native["call_id"], call["call_id"])
				require.Equal(t, before, native)
				require.Equal(t, "functions", call["namespace"])
				require.Equal(t, "exec", call["name"])
			}
			for _, identity := range []map[string]any{
				{"name": "other.exec"}, {"name": "missing"}, {"name": "exec", "namespace": "other"}, {"name": "exec", "namespace": "codex_client__functions"}, {"name": "exec", "namespace": nil}, {"name": "exec", "namespace": ""}, {"name": "exec", "namespace": 7}, {"name": "exec", "namespace": " functions"}, {"name": "run_officejs"},
			} {
				native := cloneExcelObject(base)
				for key, value := range identity {
					native[key] = value
				}
				_, err := decodeExcelToolMember(native, nil, catalog, opts, 0, false)
				if kind == "custom" && identity["name"] == "exec" && identity["namespace"] == nil {
					require.NoError(t, err)
					continue
				}
				require.Error(t, err)
				if native["name"] != "run_officejs" {
					require.False(t, excelToolOutputAllowed(native, catalog, opts))
				}
			}
			wrongType := cloneExcelObject(base)
			wrongType["type"] = map[string]string{"function": "custom_tool_call", "custom": "function_call"}[kind]
			require.False(t, excelToolOutputAllowed(wrongType, catalog, opts))
			_, err = decodeExcelDirectCall(wrongType, catalog)
			require.ErrorContains(t, err, "call_type_mismatch")
			if kind == "function" {
				wrongSchema := cloneExcelObject(base)
				wrongSchema[field] = `{"large":9007199254740992}`
				_, err = decodeExcelToolMember(wrongSchema, nil, catalog, opts, 0, false)
				require.ErrorContains(t, err, "schema_mismatch")
			}
			ambiguous := append(cloneExcelTools(tools), excelTestNamespaceTools("other", map[string]any{"type": "custom", "name": "exec"})...)
			_, ambiguousCatalog, err := excelCanonicalTools(ambiguous)
			require.NoError(t, err)
			require.False(t, excelToolOutputAllowed(base, ambiguousCatalog, opts))
			_, err = decodeExcelDirectCall(base, ambiguousCatalog)
			require.ErrorContains(t, err, "catalog_mismatch")
			require.Len(t, catalog, 1)
			envelope := map[string]any{"name": "exec", field: text}
			if kind == "function" {
				envelope[field] = map[string]any{"large": json.Number("9007199254740993"), "unicode": "合成\\n"}
			}
			transport := excelNativeCall(t, envelope)
			_, err = excelTestDecodeJSONCall(transport, catalog)
			require.ErrorContains(t, err, "catalog_mismatch")
		})
	}
}

func TestExcelCustomTransportStructuredIdentity(t *testing.T) {
	tools := excelTestNamespaceTools("functions", map[string]any{"type": "custom", "name": "exec"})
	_, catalog, err := excelCanonicalTools(tools)
	require.NoError(t, err)
	opts := excelTestJSONOptions(t, map[string]any{"tools": tools})
	const input = "synthetic\n合成\\n9007199254740993"

	t.Run("qualified_transport_and_post_validation", func(t *testing.T) {
		native := excelNativeCall(t, map[string]any{"name": "functions.exec", "input": input})
		call, err := excelTestDecodeJSONCall(native, catalog)
		require.NoError(t, err)
		require.Equal(t, "custom_tool_call", call["type"])
		require.Equal(t, "exec", call["name"])
		require.Equal(t, "functions", call["namespace"])
		require.Equal(t, "functions.exec", excelCallQualifiedName(call))
		require.Equal(t, input, call["input"])
		require.Equal(t, native["call_id"], call["call_id"])
		require.Equal(t, "ctc_"+native["call_id"].(string), call["id"])
		require.True(t, excelToolOutputAllowed(call, catalog, opts))
		output, records, offsets, err := prepareExcelOutput([]any{call}, catalog, opts)
		require.NoError(t, err)
		require.Equal(t, []any{call}, output)
		require.Equal(t, []int{0}, offsets)
		require.Equal(t, call, records[call["call_id"].(string)]["client"])
	})
	t.Run("bare_transport_rejected", func(t *testing.T) {
		_, err := excelTestDecodeJSONCall(excelNativeCall(t, map[string]any{"name": "exec", "input": input}), catalog)
		require.ErrorContains(t, err, "catalog_mismatch")
	})
	t.Run("ambiguous_or_wrong_namespace_rejected", func(t *testing.T) {
		ambiguous := append(cloneExcelTools(tools), excelTestNamespaceTools("other", map[string]any{"type": "custom", "name": "exec"})...)
		_, catalog, err := excelCanonicalTools(ambiguous)
		require.NoError(t, err)
		opts := excelTestJSONOptions(t, map[string]any{"tools": ambiguous})
		for _, namespace := range []string{"functions", "other"} {
			direct := map[string]any{"type": "custom_tool_call", "name": "exec", "namespace": namespace, "id": "native", "call_id": "call", "status": "completed", "input": input}
			transport := excelNativeCall(t, map[string]any{"name": namespace + ".exec", "input": input})
			for _, native := range []map[string]any{direct, transport} {
				output, _, _, err := prepareExcelOutput([]any{native}, catalog, opts)
				require.NoError(t, err)
				require.Len(t, output, 1)
				call := output[0].(map[string]any)
				require.Equal(t, "exec", call["name"])
				require.Equal(t, namespace, call["namespace"])
				require.Equal(t, namespace+".exec", excelCallQualifiedName(call))
				require.True(t, excelToolOutputAllowed(call, catalog, opts))
			}
		}
		for _, identity := range []map[string]any{{"name": "exec"}, {"name": "exec", "namespace": "missing"}} {
			native := map[string]any{"type": "custom_tool_call", "id": "native", "call_id": "call", "status": "completed", "input": input}
			for key, value := range identity {
				native[key] = value
			}
			require.False(t, excelToolOutputAllowed(native, catalog, opts))
			_, err := decodeExcelDirectCall(native, catalog)
			require.ErrorContains(t, err, "catalog_mismatch")
		}
		for _, name := range []string{"exec", "missing.exec"} {
			_, err := excelTestDecodeJSONCall(excelNativeCall(t, map[string]any{"name": name, "input": input}), catalog)
			require.ErrorContains(t, err, "catalog_mismatch")
		}
	})
}

func TestExcelCustomToolIdentityMatrix(t *testing.T) {
	for _, tc := range []struct{ name, namespace string }{
		{name: "exec", namespace: "functions"},
		{name: "exec", namespace: "other"},
		{name: "exec"},
		{name: "functions.exec"},
		{name: "literal.exec"},
	} {
		for _, transported := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/namespace=%s/transport=%t", tc.name, tc.namespace, transported), func(t *testing.T) {
				tools := []any{map[string]any{"type": "custom", "name": tc.name, "description": "synthetic custom tool", "format": map[string]any{"type": "text"}}}
				if tc.namespace != "" {
					tools = excelTestNamespaceTools(tc.namespace, tools...)
				}
				_, catalog, err := excelCanonicalTools(tools)
				require.NoError(t, err)
				key := excelQualifiedToolName(tc.name, tc.namespace)
				require.Equal(t, excelToolSpec{kind: "custom", name: tc.name, namespace: tc.namespace}, catalog[key])
				const input = "synthetic\r\n合成\\n\t\"quoted\""
				native := map[string]any{"type": "custom_tool_call", "name": tc.name, "id": "native_item", "call_id": "native_call", "status": "completed", "input": input}
				if tc.namespace != "" {
					native["namespace"] = tc.namespace
				}
				if transported {
					native = excelNativeCall(t, map[string]any{"name": key, "input": input})
				}
				opts := excelTestJSONOptions(t, map[string]any{"tools": tools})
				output, _, _, err := prepareExcelOutput([]any{native}, catalog, opts)
				require.NoError(t, err)
				require.Len(t, output, 1)
				call := output[0].(map[string]any)
				require.Equal(t, tc.name, call["name"])
				if tc.namespace == "" {
					require.NotContains(t, call, "namespace")
				} else {
					require.Equal(t, tc.namespace, call["namespace"])
				}
				require.Equal(t, key, excelCallQualifiedName(call))
				require.Equal(t, input, call["input"])
				require.Equal(t, native["call_id"], call["call_id"])
				wantID := native["id"]
				if transported {
					wantID = "ctc_" + native["call_id"].(string)
				}
				require.Equal(t, wantID, call["id"])
				require.True(t, excelToolOutputAllowed(call, catalog, opts))
				validated, _, _, err := prepareExcelOutput(output, catalog, opts)
				require.NoError(t, err)
				require.Equal(t, output, validated)
				disabled := excelTestJSONOptions(t, map[string]any{"tools": tools, "tool_choice": "none"})
				for _, item := range []map[string]any{native, call} {
					require.False(t, excelToolOutputAllowed(item, catalog, disabled))
					_, _, _, err := prepareExcelOutput([]any{item}, catalog, disabled)
					require.ErrorContains(t, err, "unauthorized")
				}
			})
		}
	}
}

func TestExcelToolPublicationNameValidation(t *testing.T) {
	const namespace = "functions.nested"
	for _, tc := range []struct {
		name  string
		valid bool
	}{
		{"exec_-A09", true},
		{strings.Repeat("A", 300), true},
		{"functions.exec", true},
		{"with space", true},
		{"path/exec", true},
		{"执行", true},
		{"line\nexec", true},
		{" leading", false},
		{"trailing ", false},
		{string([]byte{0xff}), false},
		{"", false},
	} {
		t.Run(fmt.Sprintf("characters/%q", tc.name), func(t *testing.T) {
			native := map[string]any{"id": "native", "call_id": "call"}
			call := map[string]any{"name": "unchanged", "namespace": "unchanged", "call_id": "unchanged"}
			before := cloneExcelObject(call)
			err := excelApplyCallIdentity(native, call, excelToolSpec{kind: "function", name: tc.name, namespace: namespace}, false, false)
			if !tc.valid {
				require.ErrorContains(t, err, "invalid_tool_name")
				require.Equal(t, before, call)
				detail, retry := excelToolFailure(err)
				require.Equal(t, "invalid_prompt", detail["code"])
				require.NotContains(t, string(excelJSON(t, detail)), "invalid_tool_name")
				require.False(t, retry)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.name, call["name"])
			require.Equal(t, namespace, call["namespace"])
			require.Equal(t, namespace+"."+tc.name, excelCallQualifiedName(call))
			require.Equal(t, native["id"], call["id"])
			require.Equal(t, native["call_id"], call["call_id"])
		})
	}
	const name = "functions.exec"
	for _, kind := range []string{"function", "custom"} {
		for _, route := range []string{"direct", "transport"} {
			t.Run(fmt.Sprintf("entry/%s/%s", kind, route), func(t *testing.T) {
				tools := excelTestNamespaceTools(namespace, map[string]any{"type": kind, "name": name})
				_, catalog, err := excelCanonicalTools(tools)
				require.NoError(t, err)
				key := namespace + "." + name
				field, typ, text := "arguments", "function_call", ` {"n":9007199254740993,"text":"合成\\n"} `
				if kind == "custom" {
					field, typ, text = "input", "custom_tool_call", "raw\r\n合成\\n\t"
				}
				native := map[string]any{"type": typ, "name": name, "namespace": namespace, "id": "native_item", "call_id": "native_call", "status": "completed", field: text}
				if route != "direct" {
					envelope := map[string]any{"name": key, field: text}
					if kind == "function" {
						envelope[field] = map[string]any{"n": json.Number("9007199254740993"), "text": "合成\\n"}
					}
					native = excelNativeCall(t, envelope)
				}
				before := cloneExcelObject(native)
				opts := excelTestJSONOptions(t, map[string]any{"tools": tools, "parallel_tool_calls": true})
				output, _, _, err := prepareExcelOutput([]any{native}, catalog, opts)
				require.Equal(t, before, native)
				require.Equal(t, excelToolSpec{kind: kind, name: name, namespace: namespace}, catalog[key])
				require.NoError(t, err)
				require.Len(t, output, 1)
				call := output[0].(map[string]any)
				require.Equal(t, name, call["name"])
				require.Equal(t, namespace, call["namespace"])
				require.Equal(t, native["call_id"], call["call_id"])
				if kind == "custom" {
					require.Equal(t, text, call["input"])
					if route == "direct" {
						require.Equal(t, []any{before}, output)
					}
				} else {
					require.JSONEq(t, text, call["arguments"].(string))
				}
			})
		}
	}
}

func TestExcelHistoryAliasRequiresCurrentCatalogEvidence(t *testing.T) {
	history := map[string]any{"type": "function_call", "name": "codex_client__lookup", "namespace": "historic", "call_id": "opaque-history", "arguments": "{}"}
	for _, tc := range []struct {
		names []string
		want  string
	}{
		{nil, "historic.codex_client__lookup"},
		{[]string{"other"}, "historic.codex_client__lookup"},
		{[]string{"lookup"}, "historic.lookup"},
		{[]string{"lookup", "codex_client__lookup"}, "historic.codex_client__lookup"},
	} {
		tools := make([]any, 0, len(tc.names))
		for _, name := range tc.names {
			tools = append(tools, map[string]any{"type": "function", "name": name})
		}
		_, catalog, err := excelCanonicalTools(excelTestNamespaceTools("historic", tools...))
		require.NoError(t, err)
		native, _, _, err := excelRebuildHistoryCallPrepared(history, t.Name(), &excelPreparedTools{Protocol: ExcelToolProtocolJSON}, catalog)
		require.NoError(t, err)
		outer := excelObject(t, []byte(native["arguments"].(string)))
		inner := excelObject(t, []byte(outer["code"].(string)))
		require.Equal(t, tc.want, inner["name"])
	}
}

func TestExcelHistoryKeepsLiteralToolNames(t *testing.T) {
	for _, kind := range []string{"function", "custom"} {
		field, typ := "arguments", "function_call"
		if kind == "custom" {
			field, typ = "input", "custom_tool_call"
		}
		history := map[string]any{"type": typ, "name": "literal.exec", "call_id": "historical_call", "status": "completed", field: `{ "raw":"合成\\n" }`}
		before := cloneExcelObject(history)
		out, err := replayExcelInputPrepared([]any{history, map[string]any{"type": typ + "_output", "call_id": "historical_call", "output": "recorded"}}, t.Name()+"/"+kind, &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
		require.NoError(t, err)
		require.Equal(t, before, history)
		require.Len(t, out, 2)
		native := out[0].(map[string]any)
		outer := excelObject(t, []byte(native["arguments"].(string)))
		inner := excelObject(t, []byte(outer["code"].(string)))
		require.Equal(t, "literal.exec", inner["name"])
		require.NotContains(t, inner, "namespace")
		require.Equal(t, "historical_call", native["call_id"])
		require.Equal(t, "historical_call", out[1].(map[string]any)["call_id"])
	}
}

func TestExcelDirectNativeLiteralAndPrefixedNamespace(t *testing.T) {
	literal := []any{map[string]any{"type": "custom", "name": "literal.exec"}}
	_, catalog, err := excelCanonicalTools(literal)
	require.NoError(t, err)
	bare := map[string]any{"type": "custom_tool_call", "name": "exec", "id": "native", "call_id": "call", "input": "synthetic"}
	_, err = decodeExcelDirectCall(bare, catalog)
	require.ErrorContains(t, err, "catalog_mismatch")
	require.False(t, excelToolOutputAllowed(bare, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON}))
	qualified := cloneExcelObject(bare)
	qualified["name"] = "literal.exec"
	call, err := decodeExcelDirectCall(qualified, catalog)
	require.NoError(t, err)
	require.Equal(t, qualified, call)
	_, catalog, err = excelCanonicalTools(append(literal, excelTestNamespaceTools("functions", map[string]any{"type": "custom", "name": "exec"})...))
	require.NoError(t, err)
	call, err = decodeExcelDirectCall(bare, catalog)
	require.NoError(t, err)
	require.Equal(t, bare, call)
	prefixed := excelTestNamespaceTools("codex_client__functions", map[string]any{"type": "custom", "name": "exec"})
	_, catalog, err = excelCanonicalTools(prefixed)
	require.NoError(t, err)
	explicit := cloneExcelObject(bare)
	explicit["namespace"] = "codex_client__functions"
	call, err = decodeExcelDirectCall(explicit, catalog)
	require.NoError(t, err)
	require.Equal(t, "exec", call["name"])
	require.Equal(t, "codex_client__functions", call["namespace"])
}

func TestExcelDirectNativeExactNamePriority(t *testing.T) {
	tools := append(excelTestNamespaceTools("functions", map[string]any{"type": "custom", "name": "exec"}), map[string]any{"type": "function", "name": "exec"}, map[string]any{"type": "custom", "name": "codex_client__exec"})
	_, catalog, err := excelCanonicalTools(tools)
	require.NoError(t, err)
	for _, name := range []string{"exec", "codex_client__exec"} {
		native := map[string]any{"type": "function_call", "name": name, "id": "native", "call_id": "call", "arguments": "{}"}
		if name == "codex_client__exec" {
			native["type"], native["input"] = "custom_tool_call", "exact"
		}
		call, err := decodeExcelDirectCall(native, catalog)
		require.NoError(t, err)
		require.Equal(t, name, call["name"])
	}
	_, err = decodeExcelDirectCall(map[string]any{"type": "custom_tool_call", "name": "exec", "id": "native", "call_id": "call", "input": "wrong kind"}, catalog)
	require.ErrorContains(t, err, "call_type_mismatch")
}

func TestExcelNativeSearchAuthorization(t *testing.T) {
	for _, tools := range []any{nil, []any{}, []any{map[string]any{"type": "function", "name": "lookup"}}} {
		for _, choice := range []any{nil, "none", " NONE ", map[string]any{"type": "none"}} {
			raw := map[string]any{"tools": tools, "tool_choice": choice}
			_, catalog, err := excelCanonicalTools(tools)
			require.NoError(t, err)
			opts := excelTestJSONOptions(t, raw)
			require.Equal(t, choice == nil, excelToolOutputAllowed(map[string]any{"type": "web_search_call"}, catalog, opts))
			for _, kind := range []string{"function_call", "custom_tool_call"} {
				for _, name := range []string{"web_search", "web_search_call", "web_search_preview"} {
					require.False(t, excelToolOutputAllowed(map[string]any{"type": kind, "name": name}, catalog, opts))
				}
			}
		}
	}
	for _, kind := range []string{"function", "custom"} {
		itemType := "function_call"
		if kind == "custom" {
			itemType = "custom_tool_call"
		}
		require.True(t, excelToolOutputAllowed(map[string]any{"type": itemType, "name": "web_search"}, excelTestCatalog(map[string]string{"web_search": kind}), excelToolOptions{Protocol: ExcelToolProtocolJSON}))
	}
}

func TestExcelResponseToolsProjectionSnapshot(t *testing.T) {
	tools := []any{map[string]any{"type": "namespace", "name": "ns", "tools": []any{map[string]any{"type": "custom", "name": "script", "format": map[string]any{"type": "text"}}}}, map[string]any{"type": "web_search"}}
	want := cloneExcelTools(tools)
	opts := excelTestJSONOptions(t, map[string]any{"tools": tools, "tool_choice": "none"})
	tools[0].(map[string]any)["name"] = "mutated request"
	for _, present := range []bool{false, true} {
		response := map[string]any{"metadata": map[string]any{"tools": []any{"business"}}}
		if present {
			response["tools"] = []any{"upstream"}
		}
		opts.restoreExcelEnvelope(response)
		if present {
			require.Equal(t, want, response["tools"])
		} else {
			require.NotContains(t, response, "tools")
		}
		require.Equal(t, []any{"business"}, response["metadata"].(map[string]any)["tools"])
	}
	first := map[string]any{"tools": nil}
	opts.restoreExcelEnvelope(first)
	first["tools"].([]any)[0].(map[string]any)["tools"].([]any)[0].(map[string]any)["format"].(map[string]any)["type"] = "changed"
	second := map[string]any{"tools": nil}
	opts.restoreExcelEnvelope(second)
	require.Equal(t, want, second["tools"])
	excelTestJSONOptions(t, map[string]any{}).restoreExcelEnvelope(second)
	require.Equal(t, []any{}, second["tools"])
}

func TestExcelSchemaConstExactAndCombinedConstraints(t *testing.T) {
	constant := json.Number("9007199254740993")
	for _, typ := range []any{"integer", []any{"integer", "null"}} {
		schema := map[string]any{"type": typ, "const": constant, "enum": []any{constant, json.Number("9007199254740992")}}
		require.True(t, excelTestSchemaMatches(t, json.Number("9007199254740993.0"), schema))
		require.False(t, excelTestSchemaMatches(t, json.Number("9007199254740992"), schema))
		require.False(t, excelTestSchemaMatches(t, nil, schema))
		require.False(t, excelTestSchemaMatches(t, "9007199254740993", schema))
		schema["enum"] = []any{json.Number("9007199254740992")}
		require.False(t, excelTestSchemaMatches(t, constant, schema))
	}
	require.True(t, excelTestSchemaMatches(t, nil, map[string]any{"const": nil}))
	require.False(t, excelTestSchemaMatches(t, false, map[string]any{"const": nil}))
	require.False(t, excelTestSchemaMatches(t, true, map[string]any{"type": "boolean", "const": false}))
}

func TestExcelSchedulingPreservesStrictSerialConst(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		tools := []any{map[string]any{"type": "function", "name": "Bash", "parameters": map[string]any{"type": "object", "properties": map[string]any{"parallel": map[string]any{"type": "boolean"}, "strict_serial": map[string]any{"type": "boolean", "const": allowed}}}}}
		prompt, _, err := excelTestToolInstructions(ExcelToolProtocolJSON, tools, true)
		require.NoError(t, err)
		reminder, err := excelTestToolProtocolReminder(ExcelToolProtocolJSON, tools, true)
		require.NoError(t, err)
		for _, text := range []string{prompt, reminder} {
			require.Contains(t, text, "The client decides execution order and concurrency.")
			require.NotContains(t, text, "arguments.parallel=true")
			require.NotContains(t, text, "strict_serial=true always wins")
		}
	}
}

func TestExcelMemberTransportTypeMatchesTerminal(t *testing.T) {
	catalog := excelTestCatalog(map[string]string{"lookup": "function"})
	envelope := map[string]any{"name": "lookup", "arguments": map[string]any{}}
	for _, typ := range []any{"custom_tool_call", "message", "", nil, "function_call"} {
		native := excelNativeCall(t, envelope)
		native["type"] = typ
		member, memberErr := decodeExcelToolMember(native, envelope, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON}, 0, false)
		calls, _, terminalErr := decodeExcelToolBatch(native, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON})
		if typ == "function_call" {
			require.NoError(t, memberErr)
			require.NoError(t, terminalErr)
			require.Equal(t, calls[0], member)
		} else {
			require.Error(t, memberErr)
			require.Error(t, terminalErr)
		}
	}
}

func TestExcelMemberValidationMatchesTerminal(t *testing.T) {
	for _, kind := range []string{"function", "custom"} {
		for _, name := range []string{"lookup", "update_plan"} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				catalog := excelTestCatalog(map[string]string{name: kind})
				arguments := map[string]any{"n": json.Number("9007199254740993"), "e": json.Number("1e+09")}
				envelope := map[string]any{"name": name, "arguments": arguments}
				if kind == "custom" {
					delete(envelope, "arguments")
					envelope["input"] = "raw\n\\text"
				}
				native := excelNativeCall(t, envelope)
				opts := excelToolOptions{Protocol: ExcelToolProtocolJSON}
				calls, batch, err := decodeExcelToolBatch(native, catalog, opts)
				require.NoError(t, err)
				require.False(t, batch)
				member, err := decodeExcelToolMember(native, envelope, catalog, opts, 0, false)
				require.NoError(t, err)
				require.Equal(t, calls[0], member)
				if kind == "function" {
					require.JSONEq(t, string(excelJSON(t, arguments)), member["arguments"].(string))
				} else {
					require.Equal(t, envelope["input"], member["input"])
				}
			})
		}
	}
	catalog := excelTestCatalog(map[string]string{"lookup": "function"})
	valid := map[string]any{"name": "lookup", "arguments": map[string]any{"n": json.Number("9007199254740993")}}
	native := excelNativeCall(t, valid)
	opts := excelTestCompiledOptions(t, excelToolOptions{Protocol: ExcelToolProtocolJSON, schemas: map[string]any{"lookup": map[string]any{"type": "object", "required": []any{"n"}, "properties": map[string]any{"n": map[string]any{"const": json.Number("9007199254740993")}}}}})
	_, err := decodeExcelToolMember(native, valid, catalog, opts, 0, false)
	require.NoError(t, err)
	for _, invalid := range []any{map[string]any{"name": "lookup", "arguments": map[string]any{"n": json.Number("9007199254740992")}}, map[string]any{"name": "lookup", "arguments": map[string]any{}, "extra": true}, map[string]any{"name": "unknown", "arguments": map[string]any{}}} {
		_, err := decodeExcelToolMember(native, invalid, catalog, opts, 0, false)
		require.Error(t, err)
		_, _, err = decodeExcelToolBatch(excelNativeCall(t, invalid), catalog, opts)
		require.Error(t, err)
	}
}

func TestExcelNativeMemberIdentityMatchesTerminal(t *testing.T) {
	for _, name := range []string{"lookup", "update_plan", "codex_client__update_plan"} {
		for _, kind := range []string{"function", "custom"} {
			key := strings.TrimPrefix(name, "codex_client__")
			catalog := excelTestCatalog(map[string]string{key: kind})
			native := map[string]any{"type": "function_call", "name": name, "id": "fc_native", "call_id": "call_native", "arguments": ` {"plan":[{"step":"inspect","status":"pending"}],"n":9007199254740993} `}
			if kind == "custom" {
				native["type"] = "custom_tool_call"
				delete(native, "arguments")
				native["input"] = "raw\n\\input"
			}
			member, err := decodeExcelToolMember(native, nil, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON}, 0, false)
			if kind == "custom" && name != key {
				// Native custom calls resolve only exact declared identities; the
				// codex_client__ alias applies to function calls.
				require.ErrorContains(t, err, "catalog_mismatch")
				continue
			}
			require.NoError(t, err)
			calls, batch, err := decodeExcelToolBatch(native, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			require.NoError(t, err)
			require.False(t, batch)
			require.Equal(t, calls[0], member)
			require.Equal(t, native["call_id"], member["call_id"])
			if key != "update_plan" && kind == "function" {
				require.Equal(t, native["arguments"], member["arguments"])
			}
		}
	}
}

func TestExcelNamespaceBashSchedulingAliases(t *testing.T) {
	for _, alias := range []string{"parameters", "inputSchema", "input_schema"} {
		t.Run(alias, func(t *testing.T) {
			tools := []any{map[string]any{"type": "namespace", "name": "ops", "tools": []any{map[string]any{"type": "function", "name": "Bash", alias: map[string]any{"type": "object", "properties": map[string]any{"parallel": map[string]any{"type": "boolean"}, "strict_serial": map[string]any{"type": "boolean"}}}}}}}
			prompt, _, err := excelTestToolInstructions(ExcelToolProtocolJSON, tools, true)
			require.NoError(t, err)
			reminder, err := excelTestToolProtocolReminder(ExcelToolProtocolJSON, tools, true)
			require.NoError(t, err)
			for _, text := range []string{prompt, reminder} {
				require.Contains(t, text, "The client decides execution order and concurrency.")
				require.NotContains(t, text, "For ops.Bash")
			}
			require.Contains(t, prompt, "as separate run_officejs calls")
		})
	}
	for _, raw := range []any{nil, []any{}} {
		text, err := excelTestToolProtocolReminder(ExcelToolProtocolJSON, raw, true)
		require.NoError(t, err)
		require.Empty(t, text)
	}
}

func TestExcelCanonicalNamespaceCatalog(t *testing.T) {
	leaf := map[string]any{"type": "function", "name": "lookup", "input_schema": map[string]any{"type": "object"}}
	ns := map[string]any{"type": "namespace", "name": "tools", "tools": []any{leaf, leaf, map[string]any{"type": "custom", "name": "patch"}}}
	a := []any{ns, map[string]any{"type": "function", "name": "alpha"}}
	b := []any{a[1], ns, ns}
	pa, catalog, err := excelTestToolInstructions(ExcelToolProtocolJSON, a, true)
	require.NoError(t, err)
	pb, _, err := excelTestToolInstructions(ExcelToolProtocolJSON, b, true)
	require.NoError(t, err)
	require.Equal(t, pa, pb)
	require.Len(t, catalog, 3)
	call, err := excelTestDecodeJSONCall(excelNativeCall(t, map[string]any{"name": "tools.lookup", "arguments": map[string]any{"n": json.Number("9007199254740993")}}), catalog)
	require.NoError(t, err)
	require.Equal(t, "lookup", call["name"])
	require.Equal(t, "tools", call["namespace"])
	require.Contains(t, call["arguments"], "9007199254740993")
	custom, err := excelTestDecodeJSONCall(excelNativeCall(t, map[string]any{"name": "tools.patch", "input": "raw\npatch"}), catalog)
	require.NoError(t, err)
	require.Equal(t, "patch", custom["name"])
	require.Equal(t, "tools", custom["namespace"])
	_, _, err = excelTestToolInstructions(ExcelToolProtocolJSON, []any{ns, map[string]any{"type": "function", "name": "tools.lookup", "input_schema": leaf["input_schema"]}})
	require.ErrorContains(t, err, "conflicting")
	_, _, err = excelTestToolInstructions(ExcelToolProtocolJSON, []any{leaf, map[string]any{"type": "custom", "name": "lookup"}})
	require.ErrorContains(t, err, "conflicting")
	opts := excelTestJSONOptions(t, map[string]any{"tools": a})
	require.Equal(t, leaf["input_schema"], opts.schemas["tools.lookup"])
}

func TestExcelNamespaceTransportLeafAndEquivalentNumbers(t *testing.T) {
	tools := []any{map[string]any{"type": "namespace", "name": "ops", "tools": []any{map[string]any{"type": "function", "name": "run_officejs"}}}}
	_, catalog, err := excelTestToolInstructions(ExcelToolProtocolJSON, tools)
	require.NoError(t, err)
	native := map[string]any{"type": "function_call", "name": "run_officejs", "namespace": "ops", "id": "fc_ops", "call_id": "call_ops", "arguments": "{}", "status": "completed"}
	call, err := excelTestDecodeJSONCall(native, catalog)
	require.NoError(t, err)
	require.Equal(t, "run_officejs", call["name"])
	require.Equal(t, "ops", call["namespace"])
	batchNative := excelNativeCall(t, map[string]any{"name": "ops.run_officejs", "arguments": map[string]any{}})
	batch, isBatch, err := decodeExcelToolBatch(batchNative, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
	require.NoError(t, err)
	require.False(t, isBatch)
	require.Equal(t, "ops", batch[0]["namespace"])
	require.Equal(t, "run_officejs", batch[0]["name"])
	previews := newExcelToolPreviews(catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON})
	snapshot := "{}"
	require.NoError(t, previews.observe(0, native, "", &snapshot, true))
	events := previews.events()
	require.NotEmpty(t, events)
	require.Equal(t, "ops", events[0]["item"].(map[string]any)["namespace"])
	a := map[string]any{"type": "function", "name": "n", "parameters": map[string]any{"enum": []any{json.Number("1")}}}
	b := map[string]any{"type": "function", "name": "n", "parameters": map[string]any{"enum": []any{json.Number("1.0")}}}
	one, _, err := excelTestToolInstructions(ExcelToolProtocolJSON, []any{a, b})
	require.NoError(t, err)
	two, _, err := excelTestToolInstructions(ExcelToolProtocolJSON, []any{b, a})
	require.NoError(t, err)
	require.Equal(t, one, two)
}

func TestExcelPlanNativeCorrelationIdentity(t *testing.T) {
	catalog := excelTestCatalog(map[string]string{"update_plan": "function"})
	native := map[string]any{"type": "function_call", "id": "fc_plan", "call_id": "call_plan", "name": "update_plan", "arguments": `{"summary":"work","plan":[]}`}
	direct, err := decodeExcelDirectCall(native, catalog)
	require.NoError(t, err)
	require.Equal(t, native["call_id"], direct["call_id"])
	transport, err := excelTestDecodeJSONCall(excelNativeCall(t, map[string]any{"name": "update_plan", "arguments": map[string]any{"plan": []any{}}}), catalog)
	require.NoError(t, err)
	require.Equal(t, "call_native", transport["call_id"])
	custom, err := excelTestDecodeJSONCall(excelNativeCall(t, map[string]any{"name": "update_plan", "input": "raw"}), excelTestCatalog(map[string]string{"update_plan": "custom"}))
	require.NoError(t, err)
	require.Equal(t, "call_native", custom["call_id"])
}

func TestExcelNativeCustomWireIdentityAndHistory(t *testing.T) {
	tools := append(excelTestNamespaceTools("functions", map[string]any{"type": "custom", "name": "exec"}), map[string]any{"type": "custom", "name": "run_officejs"})
	_, catalog, err := excelCanonicalTools(tools)
	require.NoError(t, err)
	opts := excelTestJSONOptions(t, map[string]any{"tools": tools, "parallel_tool_calls": true})
	for _, identity := range []map[string]any{
		{"name": "exec"},
		{"name": "functions.exec", "namespace": nil, "id": nil, "status": nil},
		{"name": "functions.exec", "namespace": "functions", "id": "ctc_original", "status": "completed"},
		{"name": "run_officejs", "id": "ctc_transport_named", "status": "completed"},
	} {
		t.Run(fmt.Sprint(identity["name"], "/", identity["namespace"], "/", identity["id"]), func(t *testing.T) {
			native := map[string]any{"type": "custom_tool_call", "call_id": "original_call", "input": "opaque\r\n合成\\n", "arguments": nil, "extension": map[string]any{"nested": []any{nil, "retained"}}}
			for key, value := range identity {
				native[key] = value
			}
			before := cloneExcelObject(native)
			output, records, _, err := prepareExcelOutput([]any{native}, catalog, opts)
			require.NoError(t, err)
			require.Equal(t, []any{before}, output)
			require.Equal(t, before, records["original_call"]["native"])
			require.Equal(t, before, records["original_call"]["client"])
			call := output[0].(map[string]any)
			call["extension"].(map[string]any)["nested"] = "changed"
			require.Equal(t, before, native, "native custom is deeply cloned")
			history, err := replayExcelInputPrepared([]any{native, map[string]any{"type": "custom_tool_call_output", "call_id": "original_call", "output": "recorded"}}, t.Name(), &excelPreparedTools{Protocol: ExcelToolProtocolJSON, catalog: catalog}, catalog)
			require.NoError(t, err)
			wrapped := history[0].(map[string]any)
			require.Equal(t, "function_call", wrapped["type"])
			require.Equal(t, "original_call", wrapped["call_id"])
			outer := excelObject(t, []byte(wrapped["arguments"].(string)))
			inner := excelObject(t, []byte(outer["code"].(string)))
			want := "functions.exec"
			if native["name"] == "run_officejs" {
				want = "run_officejs"
			}
			require.Equal(t, want, inner["name"])
			require.Equal(t, native["input"], inner["input"])
			require.Equal(t, "original_call", history[1].(map[string]any)["call_id"])
		})
	}
	bare := map[string]any{"type": "custom_tool_call", "name": "exec", "call_id": "cached_bare", "status": "completed", "input": "cached opaque"}
	_, records, _, err := prepareExcelOutput([]any{bare}, catalog, opts)
	require.NoError(t, err)
	finish, err := excelToolReplay.beginBatch(t.Name()+"/cache", records)
	require.NoError(t, err)
	finish(true)
	replayed, err := replayExcelInputPrepared([]any{map[string]any{"type": "custom_tool_call_output", "call_id": "cached_bare", "output": "cached result"}}, t.Name()+"/cache", &excelPreparedTools{Protocol: ExcelToolProtocolJSONRaw})
	require.NoError(t, err)
	cachedOuter := excelObject(t, []byte(replayed[0].(map[string]any)["arguments"].(string)))
	require.Equal(t, excelJSONRawMarkerPrefix+"custom/functions.exec", cachedOuter["summary"])
	alias := map[string]any{"type": "custom_tool_call", "name": "codex_client__functions.exec", "call_id": "alias", "input": "opaque"}
	_, err = decodeExcelDirectCall(alias, catalog)
	require.Error(t, err)
	function := excelTestDirectCall("lookup", "function_status", "{}")
	delete(function, "status")
	_, _, _, err = prepareExcelOutput([]any{function}, excelTestCatalog(map[string]string{"lookup": "function"}), opts)
	require.ErrorContains(t, err, "incomplete_tool_call")
	wrappedStatus := excelNativeCall(t, map[string]any{"name": "functions.exec", "input": "opaque"})
	wrappedStatus["status"] = nil
	_, _, _, err = prepareExcelOutput([]any{wrappedStatus}, catalog, opts)
	require.ErrorContains(t, err, "incomplete_tool_call")
	for _, id := range []any{"", false, " padded "} {
		invalid := map[string]any{"type": "custom_tool_call", "name": "exec", "call_id": "call", "id": id, "input": "opaque"}
		_, err := decodeExcelDirectCall(invalid, catalog)
		require.ErrorContains(t, err, "invalid_native_identity")
	}
	custom := map[string]any{"type": "custom_tool_call", "name": "run_officejs", "call_id": "duplicate", "status": "completed", "input": "opaque"}
	require.False(t, excelSelectedTransportCall(custom, opts))
	_, _, _, err = prepareExcelOutput([]any{custom, cloneExcelObject(custom)}, catalog, opts)
	require.ErrorContains(t, err, "duplicate_call_identity")
}

func excelTestDirectCall(name, callID, arguments string) map[string]any {
	return map[string]any{"type": "function_call", "name": name, "id": "fc_" + callID, "call_id": callID, "status": "completed", "arguments": arguments}
}

func excelNativeCall(t *testing.T, envelope any) map[string]any {
	return map[string]any{"type": "function_call", "id": "fc_native", "call_id": "call_native", "name": "run_officejs", "status": "completed", "arguments": `{"summary":"lookup","code":` + string(excelJSON(t, string(excelJSON(t, envelope)))) + `,"extended_summary":"Client tool arguments","destructive":false,"references":[]}`}
}

func TestExcelParallelSchedulingFollowsCatalogSchema(t *testing.T) {
	for _, tc := range []struct {
		name     string
		toolName string
		toolType string
		parallel any
		barrier  any
	}{
		{name: "no_bash", toolName: "lookup"},
		{name: "no_parallel", toolName: "Bash", barrier: map[string]any{"type": "boolean"}},
		{name: "custom_bash", toolName: "Bash", toolType: "custom", parallel: map[string]any{"type": "boolean"}},
		{name: "wrong_type", toolName: "Bash", parallel: map[string]any{"type": "string"}},
		{name: "const_false", toolName: "Bash", parallel: map[string]any{"type": "boolean", "const": false}},
		{name: "const_string", toolName: "Bash", parallel: map[string]any{"type": "boolean", "const": "true"}},
		{name: "enum_no_true", toolName: "Bash", parallel: map[string]any{"type": "boolean", "enum": []any{false, 1, "true"}}},
		{name: "enum_malformed", toolName: "Bash", parallel: map[string]any{"type": "boolean", "enum": true}},
		{name: "const_true_enum_false", toolName: "Bash", parallel: map[string]any{"type": "boolean", "const": true, "enum": []any{false}}},
		{name: "boolean", toolName: "Bash", parallel: map[string]any{"type": "boolean"}},
		{name: "const_true", toolName: "Bash", parallel: map[string]any{"type": "boolean", "const": true}},
		{name: "enum_true", toolName: "Bash", parallel: map[string]any{"type": "boolean", "enum": []any{false, true}}},
		{name: "wrong_barrier_type", toolName: "Bash", parallel: map[string]any{"type": "boolean"}, barrier: map[string]any{"type": "string"}},
		{name: "boolean_barrier", toolName: "Bash", parallel: map[string]any{"type": "boolean"}, barrier: map[string]any{"type": "boolean"}},
	} {
		for _, key := range []string{"parameters", "inputSchema", "input_schema"} {
			t.Run(tc.name+"/"+key, func(t *testing.T) {
				properties := map[string]any{}
				if tc.parallel != nil {
					properties["parallel"] = tc.parallel
				}
				if tc.barrier != nil {
					properties["strict_serial"] = tc.barrier
				}
				typ := tc.toolType
				if typ == "" {
					typ = "function"
				}
				tools := []any{map[string]any{"name": tc.toolName, "type": typ, key: map[string]any{"type": "object", "properties": properties}}}
				for _, enabled := range []bool{false, true} {
					prompt, _, err := excelTestToolInstructions(ExcelToolProtocolJSON, tools, enabled)
					require.NoError(t, err)
					require.NotContains(t, prompt, "must explicitly set arguments.parallel=true")
					require.NotContains(t, prompt, "strict_serial=true always wins")
					catalogJSON := strings.Split(prompt, "Available client tools: ")[1]
					var definitions []map[string]any
					require.NoError(t, json.Unmarshal([]byte(catalogJSON), &definitions))
					require.JSONEq(t, string(excelJSON(t, tools[0].(map[string]any)[key])), string(excelJSON(t, definitions[0]["parameters"])))
				}
			})
		}
	}
}

func TestExcelDefaultTransportPermissionPreservesClientScheduling(t *testing.T) {
	description := "Client policy: independent tasks use parallel=true; strict_serial is a serialization barrier."
	tools := []any{map[string]any{"type": "function", "name": "Bash", "description": description, "parameters": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{"command": map[string]any{"type": "string"}, "parallel": map[string]any{"type": "boolean"}, "strict_serial": map[string]any{"type": "boolean"}}}}}
	before := excelJSON(t, tools)
	prompt, catalog, err := excelTestToolInstructions(ExcelToolProtocolJSON, tools)
	require.NoError(t, err)
	require.Contains(t, prompt, description)
	reminder, err := excelTestToolProtocolReminder(ExcelToolProtocolJSON, tools, true)
	require.NoError(t, err)
	for _, injected := range []string{strings.Split(prompt, "Available client tools: ")[0], reminder} {
		require.Contains(t, injected, "The client decides execution order and concurrency.")
		for _, policy := range []string{"Only batch independent", "serialization barrier", "arguments.parallel=true", "strict_serial=true"} {
			require.NotContains(t, injected, policy)
		}
	}
	require.Equal(t, before, excelJSON(t, tools))
	for _, parallel := range []bool{false, true} {
		arguments := map[string]any{"command": "pwd", "parallel": parallel, "strict_serial": true}
		native := excelNativeCall(t, map[string]any{"name": "Bash", "arguments": arguments})
		calls, _, err := decodeExcelToolBatch(native, catalog, excelTestJSONOptions(t, map[string]any{"tools": tools}))
		require.NoError(t, err)
		require.Len(t, calls, 1)
		require.JSONEq(t, string(excelJSON(t, arguments)), calls[0]["arguments"].(string))
		_, _, err = decodeExcelToolBatch(native, catalog, excelTestJSONOptions(t, map[string]any{"tools": tools, "parallel_tool_calls": false}))
		require.NoError(t, err)
	}
}

func TestExcelToolEnvelope(t *testing.T) {
	catalog := excelTestCatalog(map[string]string{"lookup": "function", "patch": "custom"})
	for _, name := range []string{"run_officejs", "functions.run_officejs"} {
		native := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "test"}})
		native["name"] = name
		out, err := excelTestDecodeJSONCall(native, catalog)
		require.NoError(t, err)
		require.Equal(t, "lookup", out["name"])
		require.Equal(t, `{"q":"test"}`, out["arguments"])
		require.Equal(t, "call_native", out["call_id"])
	}
	raw := "*** Begin Patch\n*** End Patch"
	custom, err := excelTestDecodeJSONCall(excelNativeCall(t, map[string]any{"name": "patch", "input": raw}), catalog)
	require.NoError(t, err)
	require.Equal(t, "custom_tool_call", custom["type"])
	require.Equal(t, raw, custom["input"])
	for _, envelope := range []any{[]any{map[string]any{"name": "lookup"}}, map[string]any{"name": "unknown", "arguments": map[string]any{}}, map[string]any{"name": "lookup", "arguments": []any{}}, map[string]any{"name": "patch", "input": map[string]any{}}, map[string]any{"name": "lookup", "arguments": map[string]any{}, "extra": true}} {
		_, err := excelTestDecodeJSONCall(excelNativeCall(t, envelope), catalog)
		require.Error(t, err)
	}
	javascript := excelNativeCall(t, map[string]any{})
	javascript["arguments"] = string(excelJSON(t, map[string]any{"code": "return await Excel.run()"}))
	_, err = excelTestDecodeJSONCall(javascript, catalog)
	require.Error(t, err)
	for _, namespace := range []string{"absent", "", "functions"} {
		t.Run("catalog_selection/namespace="+namespace, func(t *testing.T) {
			tools := []any{map[string]any{"type": "function", "name": "list_skills", "description": "Skill inventory; skills.list is documentation only.", "parameters": map[string]any{"type": "object", "required": []any{"limit"}, "properties": map[string]any{"limit": map[string]any{"const": 1}}}}}
			want := "list_skills"
			if namespace == "absent" {
				tools = []any{map[string]any{"type": "function", "name": "lookup"}}
				want = ""
			} else if namespace != "" {
				tools = excelTestNamespaceTools(namespace, tools...)
				want = namespace + ".list_skills"
			}
			before := excelJSON(t, tools)
			canonical, catalog, err := excelCanonicalTools(tools)
			require.NoError(t, err)
			body, err := normalizeExcelResponsesBody(context.Background(), excelTestAccount(), excelJSON(t, map[string]any{"model": "gpt-5.6-sol", "input": "list available skills", "tools": tools}), nil, false)
			require.NoError(t, err)
			input := excelObject(t, body)["input"].([]any)
			prompt := input[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
			_, directory, found := strings.Cut(prompt, "Available client tools: ")
			require.True(t, found)
			require.JSONEq(t, string(excelJSON(t, excelFixturePromptCatalog(canonical, ExcelToolProtocolRAW))), directory)
			require.Equal(t, before, excelJSON(t, tools))
			for _, name := range []string{"list_skills", "skills.list", "functions.list_skills"} {
				native := excelNativeCall(t, map[string]any{"name": name, "arguments": map[string]any{"limit": 1}})
				output, _, _, err := prepareExcelOutput([]any{native}, catalog, excelTestJSONOptions(t, map[string]any{"tools": tools}))
				if name != want {
					require.ErrorContains(t, err, "catalog_mismatch")
					continue
				}
				require.NoError(t, err)
				require.Len(t, output, 1)
				call := output[0].(map[string]any)
				require.Equal(t, "list_skills", call["name"])
				if namespace == "" {
					require.NotContains(t, call, "namespace")
				} else {
					require.Equal(t, namespace, call["namespace"])
				}
				require.Equal(t, want, excelCallQualifiedName(call))
				require.JSONEq(t, `{"limit":1}`, call["arguments"].(string))
				require.Equal(t, native["call_id"], call["call_id"])
			}
		})
	}
}

func TestExcelReplayIsolationAndFiltering(t *testing.T) {
	scope := t.Name() + time.Now().String()
	native := excelNativeCall(t, map[string]any{"name": "patch", "input": "patch data"})
	excelToolReplay.put(scope, "call_native", map[string]any{"native": native, "client": map[string]any{"type": "custom_tool_call", "name": "patch", "call_id": "call_native", "input": "patch data"}})
	result := map[string]any{"type": "custom_tool_call_output", "call_id": "call_native", "output": "ok"}
	replay, err := replayExcelInputPrepared([]any{map[string]any{"type": "reasoning"}, map[string]any{"type": "item_reference", "id": "ref"}, result}, scope, &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
	require.NoError(t, err)
	require.Len(t, replay, 2)
	require.Equal(t, "run_officejs", replay[0].(map[string]any)["name"])
	require.Equal(t, "function_call_output", replay[1].(map[string]any)["type"])
	require.Equal(t, "custom_tool_call_output", result["type"])
	_, err = replayExcelInputPrepared([]any{result}, scope+":other-parent", &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
	require.ErrorContains(t, err, "rebuild context")
	reasoning := map[string]any{"type": "reasoning", "encrypted_content": "encrypted"}
	replay, err = replayExcelInputPrepared([]any{reasoning}, scope, &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
	require.NoError(t, err)
	require.Len(t, replay, 1)
}

func TestExcelParallelCallsValidationAndReplay(t *testing.T) {
	for _, namespace := range []string{"", "functions"} {
		t.Run("namespace="+namespace, func(t *testing.T) {
			scope := t.Name()
			tools := []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object", "required": []any{"q"}, "properties": map[string]any{"q": map[string]any{"type": "string"}}, "additionalProperties": false}}, map[string]any{"type": "custom", "name": "patch"}}
			if namespace != "" {
				tools = excelTestNamespaceTools(namespace, tools...)
			}
			_, catalog, err := excelCanonicalTools(tools)
			require.NoError(t, err)
			opts := excelTestJSONOptions(t, map[string]any{"tools": tools, "parallel_tool_calls": true})
			lookup, patch := excelQualifiedToolName("lookup", namespace), excelQualifiedToolName("patch", namespace)
			first := excelNativeCall(t, map[string]any{"name": lookup, "arguments": map[string]any{"q": "ok"}})
			second := excelNativeCall(t, map[string]any{"name": patch, "input": "raw\ninput"})
			second["id"], second["call_id"] = "fc_second", "call_second"
			natives := []any{first, second}
			mapped, records, _, err := prepareExcelOutput(natives, catalog, opts)
			require.NoError(t, err)
			require.Len(t, mapped, 2)
			a, b := mapped[0].(map[string]any), mapped[1].(map[string]any)
			for index, call := range []map[string]any{a, b} {
				require.Equal(t, []string{"lookup", "patch"}[index], call["name"])
				if namespace == "" {
					require.NotContains(t, call, "namespace")
				} else {
					require.Equal(t, namespace, call["namespace"])
				}
				require.Equal(t, natives[index].(map[string]any)["call_id"], call["call_id"])
				require.True(t, excelToolOutputAllowed(call, catalog, opts))
			}
			require.NotEqual(t, a["id"], b["id"])
			again, _, _, err := prepareExcelOutput(natives, catalog, opts)
			require.NoError(t, err)
			require.Equal(t, mapped, again)
			require.NoError(t, excelToolReplay.putBatch(scope, records))
			ra := map[string]any{"type": "function_call_output", "id": "result-a", "call_id": a["call_id"], "output": "A"}
			rb := map[string]any{"type": "custom_tool_call_output", "id": "result-b", "call_id": b["call_id"], "output": "B"}
			prepared := &excelPreparedTools{Protocol: ExcelToolProtocolJSON, catalog: catalog}
			duplicate := cloneExcelObject(ra)
			duplicate["id"] = "later-result-a"
			input := []any{b, a, rb, ra, duplicate}
			before := excelJSON(t, input)
			replayed, err := replayExcelInputPrepared(input, scope, prepared)
			require.NoError(t, err)
			require.Len(t, replayed, 4)
			require.Equal(t, b["call_id"], replayed[0].(map[string]any)["call_id"])
			require.Equal(t, a["call_id"], replayed[1].(map[string]any)["call_id"])
			require.Equal(t, "B", replayed[2].(map[string]any)["output"])
			require.Equal(t, "A", replayed[3].(map[string]any)["output"])
			require.Equal(t, rb["id"], replayed[2].(map[string]any)["id"])
			require.Equal(t, ra["id"], replayed[3].(map[string]any)["id"])
			require.Equal(t, b["call_id"], replayed[2].(map[string]any)["call_id"])
			require.Equal(t, a["call_id"], replayed[3].(map[string]any)["call_id"])
			require.Equal(t, before, excelJSON(t, input))
			pending, err := replayExcelInputPrepared([]any{b, a}, scope, prepared)
			require.NoError(t, err)
			require.Equal(t, replayed[:2], pending)
			cached, err := replayExcelInputPrepared([]any{rb, ra}, scope, prepared)
			require.NoError(t, err)
			require.Len(t, cached, 4)
			require.Equal(t, "B", cached[1].(map[string]any)["output"])
			require.Equal(t, "A", cached[3].(map[string]any)["output"])
			require.Equal(t, rb["id"], cached[1].(map[string]any)["id"])
			require.Equal(t, ra["id"], cached[3].(map[string]any)["id"])
			conflict := cloneExcelObject(ra)
			conflict["output"] = "different"
			wrongType := cloneExcelObject(rb)
			wrongType["type"] = "function_call_output"
			wrongCall := cloneExcelObject(a)
			wrongCall["arguments"] = "{}"
			unknown := cloneExcelObject(rb)
			unknown["call_id"] = "other_call"
			for _, bad := range [][]any{{ra, rb, conflict}, {ra, wrongType}, {a, wrongCall, ra, rb}, {ra, unknown}} {
				_, err := replayExcelInputPrepared(bad, scope, prepared)
				require.Error(t, err)
			}
			stateless, err := replayExcelInputPrepared(input, scope+"/other", prepared)
			require.NoError(t, err)
			require.Equal(t, replayed, stateless)
			for _, bad := range []any{map[string]any{"name": "unknown", "arguments": map[string]any{}}, map[string]any{"name": lookup, "arguments": map[string]any{"q": false}}} {
				_, _, _, err := prepareExcelOutput([]any{first, excelNativeCall(t, bad)}, catalog, opts)
				require.Error(t, err)
			}
			_, _, _, err = prepareExcelOutput(natives, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			require.Error(t, err)
			_, _, _, err = prepareExcelOutput([]any{first, first}, catalog, opts)
			require.Error(t, err)
		})
	}
}

func TestExcelReplayDuplicateResultIdentity(t *testing.T) {
	for _, kind := range []string{"function", "custom"} {
		t.Run(kind, func(t *testing.T) {
			call := map[string]any{"type": "function_call", "name": "tool", "call_id": "duplicate-call", "arguments": `{}`}
			if kind == "custom" {
				call["type"], call["input"] = "custom_tool_call", "raw"
				delete(call, "arguments")
			}
			first := map[string]any{"type": call["type"].(string) + "_output", "call_id": call["call_id"], "output": "recorded"}
			prepared := &excelPreparedTools{Protocol: ExcelToolProtocolJSON}
			for _, identity := range []string{"missing", "present", "null"} {
				t.Run(identity, func(t *testing.T) {
					first := cloneExcelObject(first)
					if identity == "present" {
						// A client result may already reuse the stable call item ID.
						first["id"] = excelFunctionOutputItemID(call["call_id"].(string))
					} else if identity == "null" {
						first["id"] = nil
					}
					duplicate := cloneExcelObject(first)
					duplicate["id"] = "later-result"
					input := []any{call, first, duplicate}
					before := excelJSON(t, input)
					out, err := replayExcelInputPrepared(input, t.Name(), prepared)
					require.NoError(t, err)
					require.Len(t, out, 2)
					expected := cloneExcelObject(first)
					expected["type"] = "function_call_output"
					require.Equal(t, expected, out[1], "first result identity and content must be retained")
					require.Equal(t, before, excelJSON(t, input))
				})
			}
			for _, conflict := range []string{"output", "type", "error"} {
				t.Run("conflict/"+conflict, func(t *testing.T) {
					changed := cloneExcelObject(first)
					changed["id"] = "later-result"
					switch conflict {
					case "output":
						changed["output"] = "different"
					case "type":
						changed["type"] = "custom_tool_call_output"
						if kind == "custom" {
							changed["type"] = "function_call_output"
						}
					case "error":
						changed["is_error"] = true
					}
					_, err := replayExcelInputPrepared([]any{call, first, changed}, t.Name(), prepared)
					require.ErrorContains(t, err, "conflicting duplicate tool result")
				})
			}
		})
	}
}

func TestExcelAtomicReplayCommitAndExpiredBatch(t *testing.T) {
	cache := newExcelReplayCache(3, time.Hour)
	cache.put("scope", "existing", map[string]any{"v": "old"})
	err := cache.putBatch("scope", map[string]map[string]any{"new": {"v": "new"}, "existing": {"v": "changed"}})
	require.Error(t, err)
	_, ok := cache.get("scope", "new")
	require.False(t, ok)
	scope := t.Name() + time.Now().String()
	native := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{}})
	mapped, records, _, err := prepareExcelOutput([]any{native}, excelTestCatalog(map[string]string{"lookup": "function"}), excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
	require.NoError(t, err)
	require.NoError(t, excelToolReplay.putBatch(scope, records))
	id := mapped[0].(map[string]any)["call_id"].(string)
	excelToolReplay.Lock()
	element := excelToolReplay.entries[scope+":"+id]
	entry := element.Value.(excelReplayEntry)
	entry.expires = time.Now().Add(-time.Second)
	element.Value = entry
	excelToolReplay.Unlock()
	_, err = replayExcelInputPrepared([]any{map[string]any{"type": "function_call_output", "call_id": id, "output": "ok"}}, scope, &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
	require.ErrorContains(t, err, "expired")
	long := excelFunctionOutputItemID(string(make([]byte, 200)))
	require.Len(t, long, 64)
	require.Equal(t, long, excelFunctionOutputItemID(string(make([]byte, 200))))
}

func TestExcelToolNumbersRemainExact(t *testing.T) {
	arguments := map[string]any{"n": json.Number("9007199254740993"), "nested": []any{json.Number("9007199254740993")}}
	catalog := excelTestCatalog(map[string]string{"lookup": "function"})
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON} {
		t.Run(string(protocol), func(t *testing.T) {
			nonce := strings.Repeat("a", 32)
			text, err := excelEncodeToolOuter(protocol, nonce, "lookup", "function", arguments)
			require.NoError(t, err)
			native := excelNativeCall(t, nil)
			native["arguments"] = text
			opts := excelTestCompiledOptions(t, excelToolOptions{Protocol: protocol, RequestNonce: nonce, schemas: map[string]any{"lookup": map[string]any{"type": "object", "properties": map[string]any{"n": map[string]any{"type": "integer"}}}}})
			mapped, records, _, err := prepareExcelOutput([]any{native}, catalog, opts)
			require.NoError(t, err)
			call := mapped[0].(map[string]any)
			require.Equal(t, 2, strings.Count(call["arguments"].(string), "9007199254740993"))
			scope := t.Name()
			require.NoError(t, excelToolReplay.putBatch(scope, records))
			input := []any{call, map[string]any{"type": "function_call_output", "call_id": call["call_id"], "output": "ok"}}
			prepared := &excelPreparedTools{Protocol: protocol, catalog: catalog}
			replayed, err := replayExcelInputPrepared(input, scope, prepared)
			require.NoError(t, err)
			require.Equal(t, call["call_id"], replayed[0].(map[string]any)["call_id"])
			require.Contains(t, replayed[0].(map[string]any)["arguments"], "9007199254740993")
			uncached, err := replayExcelInputPrepared(input, scope+"/empty", prepared)
			require.NoError(t, err)
			require.Equal(t, replayed, uncached)
			historyOpts := opts
			historyOpts.RequestNonce = excelHistoryNonce(call["call_id"].(string))
			decoded, _, err := decodeExcelToolBatch(uncached[0].(map[string]any), catalog, historyOpts)
			require.NoError(t, err)
			require.True(t, excelToolOperationEqual(call, decoded[0]))
		})
	}
	cloned := cloneExcelObject(map[string]any{"n": json.Number("9007199254740993")})
	require.Equal(t, json.Number("9007199254740993"), cloned["n"])
}

func TestExcelReplayRetainsMultimodalParts(t *testing.T) {
	scope := t.Name()
	first := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{}})
	second := cloneExcelObject(first)
	second["id"], second["call_id"] = "fc_second", "call_second"
	calls, records, _, err := prepareExcelOutput([]any{first, second}, excelTestCatalog(map[string]string{"lookup": "function"}), excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
	require.NoError(t, err)
	require.NoError(t, excelToolReplay.putBatch(scope, records))
	a, b := calls[0].(map[string]any), calls[1].(map[string]any)
	image := map[string]any{"type": "input_image", "file_id": "file-image", "detail": "high"}
	file := map[string]any{"type": "input_file", "file_id": "file-document"}
	ra := map[string]any{"type": "function_call_output", "id": "image-result", "call_id": a["call_id"], "output": []any{map[string]any{"type": "input_text", "text": "image explanation"}, image}}
	rb := map[string]any{"type": "function_call_output", "id": nil, "call_id": b["call_id"], "output": []any{file, map[string]any{"type": "input_text", "text": "file explanation"}}}
	middle := map[string]any{"type": "message", "role": "user", "content": "context between results"}
	duplicate := cloneExcelObject(ra)
	duplicate["id"] = "later-image-result"
	input := []any{a, b, rb, middle, ra, duplicate}
	before := excelJSON(t, input)
	visible, err := replayExcelInputPrepared(input, scope, &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
	require.NoError(t, err)
	require.Len(t, visible, 5)
	require.Equal(t, rb, visible[2])
	require.Equal(t, ra, visible[4])
	replayed, err := replayExcelInputPrepared([]any{rb, middle, ra, duplicate}, scope, &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
	require.NoError(t, err)
	require.Len(t, replayed, 5)
	require.Equal(t, b["call_id"], replayed[0].(map[string]any)["call_id"])
	require.Equal(t, rb, replayed[1])
	require.Equal(t, "message", replayed[2].(map[string]any)["type"])
	require.Equal(t, a["call_id"], replayed[3].(map[string]any)["call_id"])
	require.Equal(t, ra, replayed[4])
	require.Equal(t, before, excelJSON(t, input))
}

func TestExcelExplicitHistoryStatelessPrefixes(t *testing.T) {
	a := map[string]any{"type": "function_call", "name": "lookup", "namespace": "tools", "call_id": "visible_a", "arguments": `{"n":9007199254740993,"s":"中\n\\path"}`}
	b := map[string]any{"type": "custom_tool_call", "name": "patch", "call_id": "visible_b", "input": "raw\npatch"}
	ra := map[string]any{"type": "function_call_output", "call_id": "visible_a", "output": ""}
	rb := map[string]any{"type": "custom_tool_call_output", "call_id": "visible_b", "output": "failed"}
	previous := []any{}
	for i, items := range [][]any{{a, b}, {a, b, ra}, {a, b, ra, rb}, {a, b, ra, rb, a, rb}} {
		out, err := replayExcelInputPrepared(items, fmt.Sprintf("%s-new-process-%d", t.Name(), i), &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
		require.NoError(t, err)
		require.Equal(t, previous, out[:len(previous)])
		require.Equal(t, "visible_a", out[0].(map[string]any)["call_id"])
		require.Contains(t, out[0].(map[string]any)["arguments"], "9007199254740993")
		previous = out
	}
	require.Len(t, previous, 4)
	changed := cloneExcelObject(a)
	changed["arguments"] = `{"n":1}`
	for _, items := range [][]any{{ra}, {ra, a}, {a, changed}, {a, ra, map[string]any{"type": "function_call_output", "call_id": "visible_a", "output": "different"}}} {
		_, err := replayExcelInputPrepared(items, t.Name(), &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
		require.Error(t, err)
	}
	for _, code := range []string{`{`, `[]`, `{"name":"tool"}`, `{"name":"tool","arguments":{"n":1,"n":2}}`, `{"name":"tool","arguments":{"p":"C:\work"}}`} {
		_, err := replayExcelInputPrepared([]any{excelNativeCall(t, map[string]any{})}, t.Name(), &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
		require.Error(t, err)
		native := excelNativeCall(t, map[string]any{})
		native["arguments"] = string(excelJSON(t, map[string]any{"code": code}))
		_, err = replayExcelInputPrepared([]any{native}, t.Name(), &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
		require.Error(t, err)
	}
}

func TestExcelPlanHistoryOpaqueCorrelationAndReplay(t *testing.T) {
	for _, kind := range []string{"function", "custom"} {
		for _, id := range []string{"ordinary-plan", "call_bridge_v2_m_unknown"} {
			call := map[string]any{"type": "function_call", "name": "update_plan", "arguments": `{"plan":[]}`, "call_id": id}
			if kind == "custom" {
				call["type"], call["input"] = "custom_tool_call", "raw"
				delete(call, "arguments")
			}
			for _, value := range []any{"Plan updated", "", `{"status":"error"}`, []any{}} {
				output := map[string]any{"type": call["type"].(string) + "_output", "call_id": id, "output": value}
				out, err := replayExcelInputPrepared([]any{call, output}, t.Name(), &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
				require.NoError(t, err)
				require.Equal(t, value, out[1].(map[string]any)["output"])
				require.Equal(t, "run_officejs", out[0].(map[string]any)["name"])
			}
		}
	}
	catalog := excelTestCatalog(map[string]string{"update_plan": "function"})
	native := map[string]any{"type": "function_call", "name": "update_plan", "call_id": "native-plan", "id": "fc_plan", "status": "completed", "arguments": `{"summary":"work","plan":[{"description":"inspect","status":"doing"}]}`}
	out, records, _, err := prepareExcelOutput([]any{native}, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON})
	require.NoError(t, err)
	require.NoError(t, excelToolReplay.putBatch(t.Name(), records))
	call := out[0].(map[string]any)
	replayed, err := replayExcelInputPrepared([]any{call}, t.Name(), &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
	require.NoError(t, err)
	require.Equal(t, native["call_id"], replayed[0].(map[string]any)["call_id"])
	rebuilt := excelFixtureDecodeHistory(t, replayed[0].(map[string]any), ExcelToolProtocolJSON)
	require.JSONEq(t, call["arguments"].(string), rebuilt["arguments"].(string))
	changed := cloneExcelObject(call)
	changed["arguments"] = `{"plan":[]}`
	replayed, err = replayExcelInputPrepared([]any{changed}, t.Name(), &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
	require.NoError(t, err)
	require.Equal(t, "run_officejs", replayed[0].(map[string]any)["name"])
}

func TestExcelReplayCacheCapacityAndTTL(t *testing.T) {
	cache := newExcelReplayCache(1, time.Hour)
	cache.put("scope", "a", map[string]any{"name": "a"})
	cache.put("scope", "b", map[string]any{"name": "b"})
	_, ok := cache.get("scope", "a")
	require.False(t, ok)
	_, ok = cache.get("scope", "b")
	require.True(t, ok)
	expired := newExcelReplayCache(1, -time.Second)
	expired.put("scope", "a", map[string]any{})
	_, ok = expired.get("scope", "a")
	require.False(t, ok)
}
