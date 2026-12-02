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
