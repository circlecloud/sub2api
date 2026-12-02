package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Every call returns a fresh declaration so integration tests can safely mutate it.
func excelGuidanceTestTool(name string) map[string]any {
	tool := map[string]any{"type": "function", "name": name}
	switch name {
	case "exec":
		tool["type"] = "custom"
		tool["description"] = strings.NewReplacer("{{ default_exec_yield_time_ms }}", "10000", "{{ image_helper }}", excelGuidanceImageHelper).Replace(excelGuidanceExecDescription)
		tool["format"] = map[string]any{"type": "grammar", "syntax": "lark", "definition": excelGuidanceCodeGrammar}
	case "apply_patch":
		tool["type"], tool["description"] = "custom", excelGuidancePatchDescription
		tool["format"] = map[string]any{"type": "grammar", "syntax": "lark", "definition": excelGuidancePatchGrammar}
	case "wait":
		tool["description"], tool["parameters"] = excelGuidanceWaitDescription, excelGuidanceFunctionSchema(name)
	case "write_stdin":
		tool["description"], tool["parameters"] = excelGuidanceStdinDescription, excelGuidanceFunctionSchema(name)
		properties := tool["parameters"].(map[string]any)["properties"].(map[string]any)
		for field, descriptions := range excelGuidanceStdinDescriptions() {
			properties[field].(map[string]any)["description"] = descriptions[0]
		}
	case "update_plan":
		tool["description"], tool["parameters"] = excelGuidancePlanDescription, excelGuidanceFunctionSchema(name)
	case "exec_command":
		tool["description"] = excelGuidanceInteractiveDescription
		properties := map[string]any{
			"cmd": map[string]any{"type": "string"}, "workdir": map[string]any{"type": "string"}, "shell": map[string]any{"type": "string"},
			"login": map[string]any{"type": "boolean"}, "max_output_tokens": map[string]any{"type": "number"}, "justification": map[string]any{"type": "string"},
			"prefix_rule":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"sandbox_permissions": map[string]any{"type": "string", "enum": []any{"use_default", "require_escalated"}},
			"yield_time_ms":       map[string]any{"type": "number"}, "tty": map[string]any{"type": "boolean"},
		}
		for field, descriptions := range excelGuidanceShellDescriptions(true) {
			properties[field].(map[string]any)["description"] = descriptions[0]
		}
		tool["parameters"] = excelGuidanceObject(properties, "cmd")
	default:
		panic("unknown guidance test tool: " + name)
	}
	return tool
}

func excelGuidanceTestNamespace(name, description string, tools ...any) map[string]any {
	return map[string]any{"type": "namespace", "name": name, "description": description, "tools": tools}
}

func excelGuidanceTestBuild(t *testing.T, tools []any, choice map[string]any) string {
	t.Helper()
	definitions, catalog, err := excelCanonicalTools(tools)
	require.NoError(t, err)
	before, err := json.Marshal(tools)
	require.NoError(t, err)
	guidance := excelToolGuidance(definitions, catalog, choice)
	after, err := json.Marshal(tools)
	require.NoError(t, err)
	require.Equal(t, string(before), string(after), "guidance must preserve tool declarations")
	return guidance
}

func TestExcelToolGuidanceKnownContracts(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"exec", "CUSTOM input is raw JavaScript"}, {"wait", "cell_id is a string"},
		{"exec_command", "yield_time_ms controls"}, {"write_stdin", "session_id is numeric"},
		{"apply_patch", "*** Begin Patch and *** End Patch"}, {"update_plan", "at most one step in_progress"},
	} {
		for _, namespace := range []string{"", "functions"} {
			t.Run(excelQualifiedToolName(tc.name, namespace), func(t *testing.T) {
				tools := []any{excelGuidanceTestTool(tc.name)}
				if namespace != "" {
					tools = []any{excelGuidanceTestNamespace(namespace, "Declared callable tools.", tools...)}
				}
				guidance := excelGuidanceTestBuild(t, tools, nil)
				require.Contains(t, guidance, "Declared tool contract guidance:\n"+excelQualifiedToolName(tc.name, namespace)+": ")
				require.Contains(t, guidance, tc.want)
				if tc.name == "exec" || tc.name == "apply_patch" {
					require.Contains(t, guidance, "Prefer native custom_tool_call when its native channel is available")
					require.Contains(t, guidance, "Only when the native custom channel is unavailable, use the selected run_officejs custom fallback")
				}
				if tc.name == "exec" {
					for _, rule := range []string{"raw JavaScript supplied as the custom tool's input", "await nested work", "text(), image() or audio()", "original multiline script and optional first-line // @exec: metadata", "not extended_summary"} {
						require.Contains(t, guidance, rule)
					}
				}
				if tc.name == "update_plan" {
					require.Equal(t, namespace == "", strings.Contains(guidance, "Native update_plan"))
				}
			})
		}
	}
	first, second := excelGuidanceTestTool("exec_command"), excelGuidanceTestTool("exec_command")
	first["parameters"].(map[string]any)["properties"].(map[string]any)["cmd"].(map[string]any)["type"] = "number"
	require.NotEqual(t, first, second, "test fixtures must not share mutable schemas")
}

func TestExcelToolGuidanceKnownVariants(t *testing.T) {
	for _, tc := range []struct {
		name, tool, want string
		mutate           func(map[string]any)
	}{
		{"exec_zero_legacy_image", "exec", "fresh async V8 isolate", func(tool map[string]any) {
			tool["description"] = strings.NewReplacer("{{ default_exec_yield_time_ms }}", "0", "{{ image_helper }}", excelGuidanceLegacyImageHelper).Replace(excelGuidanceExecDescription)
		}},
		{"exec_dynamic_and_deferred", "exec", "store()/load()", func(tool map[string]any) {
			tool["description"] = strings.NewReplacer("{{ default_exec_yield_time_ms }}", "123456", "{{ image_helper }}", excelGuidanceImageHelper).Replace(excelGuidanceExecDescription) + "\n\n" + excelGuidanceDeferredDescription + "\n\n" + excelGuidanceSearchDescription + "\n\nShared MCP Types:\n```ts\nnamespace tools { tool_search(): void }\n```\n"
		}},
		{"exec_search_suffix", "exec", "explicitly emit results", func(tool map[string]any) {
			tool["description"] = tool["description"].(string) + "\n\n" + excelGuidanceSearchDescription
		}},
		{"patch_environment", "apply_patch", "complete original patch text", func(tool map[string]any) {
			tool["format"].(map[string]any)["definition"] = " \n" + excelGuidancePatchEnvironmentGrammar() + "\t"
			tool["description"] = "\n" + excelGuidancePatchDescription + "\n"
		}},
		{"wait_documentation", "wait", "Repeated polling is valid", func(tool map[string]any) {
			schema := tool["parameters"].(map[string]any)
			schema["description"] = "Schema documentation."
			schema["properties"].(map[string]any)["cell_id"].(map[string]any)["description"] = "Running cell."
		}},
		{"shell_windows", "exec_command", "Request tty", func(tool map[string]any) {
			tool["description"] = excelGuidanceInteractiveDescription + "\n\n" + excelGuidanceWindowsDescription
			tool["parameters"].(map[string]any)["properties"].(map[string]any)["yield_time_ms"].(map[string]any)["description"] = excelGuidanceWindowsYieldDescription
		}},
		{"shell_permissions_environment", "exec_command", "yield_time_ms controls", func(tool map[string]any) {
			properties := tool["parameters"].(map[string]any)["properties"].(map[string]any)
			properties["additional_permissions"] = excelGuidancePermissionSchema()
			properties["sandbox_permissions"].(map[string]any)["enum"] = []any{"use_default", "with_additional_permissions", "require_escalated"}
			properties["environment_id"] = map[string]any{"type": "string"}
		}},
		{"shell_one_shot", "exec_command", "timeout_ms limits execution runtime", excelGuidanceTestOneShot},
		{"shell_one_shot_windows_permissions", "exec_command", "cannot resume a session", func(tool map[string]any) {
			excelGuidanceTestOneShot(tool)
			tool["description"] = excelGuidanceOneShotDescription + "\n\n" + excelGuidanceWindowsDescription
			properties := tool["parameters"].(map[string]any)["properties"].(map[string]any)
			properties["environment_id"] = map[string]any{"type": "string"}
			properties["additional_permissions"] = excelGuidancePermissionSchema()
			properties["sandbox_permissions"].(map[string]any)["enum"] = []any{"use_default", "with_additional_permissions", "require_escalated"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := excelGuidanceTestTool(tc.tool)
			tc.mutate(tool)
			require.Contains(t, excelGuidanceTestBuild(t, []any{tool}, nil), tc.want)
		})
	}
	withoutTTY := excelGuidanceTestTool("exec_command")
	delete(withoutTTY["parameters"].(map[string]any)["properties"].(map[string]any), "tty")
	guidance := excelGuidanceTestBuild(t, []any{withoutTTY}, nil)
	require.Contains(t, guidance, "yield_time_ms controls")
	require.NotContains(t, guidance, "Request tty")
}

func excelGuidanceTestOneShot(tool map[string]any) {
	tool["description"] = excelGuidanceOneShotDescription
	properties := tool["parameters"].(map[string]any)["properties"].(map[string]any)
	delete(properties, "yield_time_ms")
	delete(properties, "tty")
	properties["timeout_ms"] = map[string]any{"type": "number", "description": excelGuidanceTimeoutDescription}
}

func TestExcelToolGuidanceRejectsUnknownContracts(t *testing.T) {
	for _, name := range []string{"exec", "wait", "exec_command", "write_stdin", "apply_patch", "update_plan"} {
		t.Run(name+"_description", func(t *testing.T) {
			tool := excelGuidanceTestTool(name)
			tool["description"] = tool["description"].(string) + "\nUnknown contract revision."
			require.Empty(t, excelGuidanceTestBuild(t, []any{tool}, nil))
		})
	}
	for _, tc := range []struct {
		name, tool string
		mutate     func(map[string]any)
	}{
		{"wrong_type", "exec", func(tool map[string]any) { tool["type"] = "function" }},
		{"exec_leading_zero", "exec", func(tool map[string]any) {
			tool["description"] = strings.Replace(tool["description"].(string), "Defaults to 10000 ms.", "Defaults to 01000 ms.", 1)
		}},
		{"exec_unknown_image_helper", "exec", func(tool map[string]any) {
			tool["description"] = strings.Replace(tool["description"].(string), excelGuidanceImageHelper, "image(): unknown", 1)
		}},
		{"grammar_changed", "apply_patch", func(tool map[string]any) { tool["format"].(map[string]any)["definition"] = "start: /.+/" }},
		{"grammar_extra_constraint", "exec", func(tool map[string]any) { tool["format"].(map[string]any)["constraint"] = true }},
		{"grammar_syntax", "exec", func(tool map[string]any) { tool["format"].(map[string]any)["syntax"] = "regex" }},
		{"wait_numeric_cell", "wait", func(tool map[string]any) {
			tool["parameters"].(map[string]any)["properties"].(map[string]any)["cell_id"].(map[string]any)["type"] = "number"
		}},
		{"unknown_schema_constraint", "wait", func(tool map[string]any) { tool["parameters"].(map[string]any)["minProperties"] = 1 }},
		{"unknown_property_constraint", "wait", func(tool map[string]any) {
			tool["parameters"].(map[string]any)["properties"].(map[string]any)["max_tokens"].(map[string]any)["minimum"] = 0
		}},
		{"description_property", "wait", func(tool map[string]any) {
			tool["parameters"].(map[string]any)["properties"].(map[string]any)["description"] = map[string]any{"type": "string", "description": "A real input property."}
		}},
		{"false_is_not_zero", "wait", func(tool map[string]any) { tool["parameters"].(map[string]any)["additionalProperties"] = 0 }},
		{"shell_missing_doc", "exec_command", func(tool map[string]any) {
			delete(tool["parameters"].(map[string]any)["properties"].(map[string]any)["cmd"].(map[string]any), "description")
		}},
		{"shell_unknown_doc", "exec_command", func(tool map[string]any) {
			tool["parameters"].(map[string]any)["properties"].(map[string]any)["yield_time_ms"].(map[string]any)["description"] = "Time to kill the command."
		}},
		{"stdin_missing_doc", "write_stdin", func(tool map[string]any) {
			delete(tool["parameters"].(map[string]any)["properties"].(map[string]any)["session_id"].(map[string]any), "description")
		}},
		{"stdin_string_session", "write_stdin", func(tool map[string]any) {
			tool["parameters"].(map[string]any)["properties"].(map[string]any)["session_id"].(map[string]any)["type"] = "string"
		}},
		{"permissions_missing_enum_revision", "exec_command", func(tool map[string]any) {
			tool["parameters"].(map[string]any)["properties"].(map[string]any)["additional_permissions"] = excelGuidancePermissionSchema()
		}},
		{"plan_extra_status", "update_plan", func(tool map[string]any) {
			tool["parameters"].(map[string]any)["properties"].(map[string]any)["plan"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["status"].(map[string]any)["enum"] = []any{"pending", "in_progress", "completed", "unknown"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := excelGuidanceTestTool(tc.tool)
			tc.mutate(tool)
			require.Empty(t, excelGuidanceTestBuild(t, []any{tool}, nil))
		})
	}
}

func TestExcelToolGuidanceIdentityAndPairing(t *testing.T) {
	for _, tc := range []struct {
		name  string
		tools []any
		want  bool
	}{
		{"bare_pair", []any{excelGuidanceTestTool("exec"), excelGuidanceTestTool("wait")}, true},
		{"functions_pair", []any{excelGuidanceTestNamespace("functions", "", excelGuidanceTestTool("exec"), excelGuidanceTestTool("wait"))}, true},
		{"cross_namespace", []any{excelGuidanceTestTool("exec"), excelGuidanceTestNamespace("functions", "", excelGuidanceTestTool("wait"))}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			guidance := excelGuidanceTestBuild(t, tc.tools, nil)
			require.Equal(t, tc.want, strings.Contains(guidance, "Only after a running cell is returned, resume it with"))
			require.Equal(t, tc.want, strings.Contains(guidance, "not to start or replay work"))
		})
	}
	for _, tc := range []struct {
		name  string
		tools []any
	}{
		{"flat_dotted", []any{func() any {
			tool := excelGuidanceTestTool("exec")
			tool["name"], tool["namespace"], tool["tool"] = "functions.exec", "functions", "exec"
			return tool
		}()}},
		{"vendor_namespace", []any{excelGuidanceTestNamespace("vendor", "", excelGuidanceTestTool("exec"))}},
		{"nested_functions", []any{excelGuidanceTestNamespace("vendor", "", excelGuidanceTestNamespace("functions", "", excelGuidanceTestTool("exec")))}},
	} {
		t.Run(tc.name, func(t *testing.T) { require.Empty(t, excelGuidanceTestBuild(t, tc.tools, nil)) })
	}
	metadata := excelGuidanceTestTool("exec")
	metadata["namespace"], metadata["tool"] = "vendor", "unrelated"
	require.Contains(t, excelGuidanceTestBuild(t, []any{excelGuidanceTestNamespace("functions", "", metadata)}, nil), "functions.exec: CUSTOM input")
	for _, ns := range []string{"", "functions"} {
		shell, stdin := excelGuidanceTestTool("exec_command"), excelGuidanceTestTool("write_stdin")
		tools := []any{shell, stdin}
		if ns != "" {
			tools = []any{excelGuidanceTestNamespace(ns, "", tools...)}
		}
		guidance := excelGuidanceTestBuild(t, tools, nil)
		require.Contains(t, guidance, "use "+excelQualifiedToolName("write_stdin", ns)+" with that ID")
		require.Contains(t, guidance, "session_id returned by "+excelQualifiedToolName("exec_command", ns))
	}
	crossShell := excelGuidanceTestBuild(t, []any{excelGuidanceTestTool("exec_command"), excelGuidanceTestNamespace("functions", "", excelGuidanceTestTool("write_stdin"))}, nil)
	require.NotContains(t, crossShell, "session_id returned by")
	require.NotContains(t, crossShell, "with that ID")
	oneShot := excelGuidanceTestTool("exec_command")
	excelGuidanceTestOneShot(oneShot)
	require.NotContains(t, excelGuidanceTestBuild(t, []any{oneShot, excelGuidanceTestTool("write_stdin")}, nil), "session_id returned by")
}

func TestExcelToolGuidanceChoiceAndStableDeduplication(t *testing.T) {
	tools := []any{excelGuidanceTestTool("exec"), excelGuidanceTestTool("wait"), excelGuidanceTestNamespace("functions", "", excelGuidanceTestTool("exec"), excelGuidanceTestTool("wait"))}
	definitions, catalog, err := excelCanonicalTools(tools)
	require.NoError(t, err)
	for _, tc := range []struct {
		name   string
		choice map[string]any
		key    string
	}{
		{"bare", map[string]any{"type": "custom", "name": "exec"}, "exec"},
		{"qualified", map[string]any{"type": "custom", "name": "functions.exec"}, "functions.exec"},
		{"namespace", map[string]any{"type": "custom", "name": "exec", "namespace": "functions"}, "functions.exec"},
		{"empty_namespace", map[string]any{"type": "custom", "name": "exec", "namespace": ""}, "exec"},
		{"empty", map[string]any{}, ""},
		{"unknown", map[string]any{"unknown": "exec"}, ""},
		{"wrong_type", map[string]any{"type": "function", "name": "exec"}, ""},
		{"wrong_namespace", map[string]any{"type": "custom", "name": "exec", "namespace": "vendor"}, ""},
		{"invalid_namespace", map[string]any{"type": "custom", "name": "exec", "namespace": false}, ""},
		{"non_exact_name", map[string]any{"type": "custom", "name": " exec "}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			guidance := excelToolGuidance(definitions, catalog, tc.choice)
			if tc.key == "" {
				require.Empty(t, guidance)
			} else {
				require.True(t, strings.HasPrefix(guidance, "Declared tool contract guidance:\n"+tc.key+": "))
				require.NotContains(t, guidance, "resume it with")
				require.Len(t, strings.Split(strings.TrimSpace(guidance), "\n"), 2)
			}
			require.Len(t, catalog, 4, "choice only narrows prose")
		})
	}
	baseline := excelToolGuidance(definitions, catalog, nil)
	reversed := append([]any(nil), definitions...)
	for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
		reversed[i], reversed[j] = reversed[j], reversed[i]
	}
	require.Equal(t, baseline, excelToolGuidance(append(reversed, definitions...), catalog, nil))
	unknown := excelGuidanceTestTool("exec")
	unknown["description"] = "A different contract."
	ambiguous := excelToolGuidance(append(append([]any(nil), definitions...), unknown), catalog, nil)
	require.NotContains(t, ambiguous, "\nexec: ")
	require.NotContains(t, ambiguous, "only after exec returns")
	require.Empty(t, excelToolGuidance(definitions, nil, nil))
}

func TestExcelNamespaceContextActiveAncestorsAndMetadata(t *testing.T) {
	leaf := excelGuidanceTestTool("wait")
	declarations := []any{
		excelGuidanceTestNamespace("workspace", "Workspace description", excelGuidanceTestNamespace("nested", "Nested description", leaf)),
		excelGuidanceTestNamespace("workspace", "Alternative workspace description", excelGuidanceTestNamespace("nested", "Nested description", leaf)),
		excelGuidanceTestNamespace("empty", "No authorized callable descendants"),
		excelGuidanceTestNamespace("unknown", "Methods mentioned here do not authorize tools", map[string]any{"type": "function", "name": "missing"}),
		excelGuidanceTestNamespace("wrong_kind", "Inactive kind", map[string]any{"type": "custom", "name": "wait"}),
	}
	_, catalog, err := excelCanonicalTools(declarations[:2])
	require.NoError(t, err)
	catalog["wrong_kind.wait"] = excelToolSpec{kind: "function", name: "wait", namespace: "wrong_kind"}
	context := excelNamespaceContext(declarations, catalog)
	require.True(t, strings.HasPrefix(context, "Namespace context (not callable tools):\n"))
	var entries []map[string]string
	require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(context, "Namespace context (not callable tools):\n")), &entries))
	require.Equal(t, []map[string]string{
		{"name": "workspace", "description": "Alternative workspace description"},
		{"name": "workspace", "description": "Workspace description"},
		{"name": "workspace.nested", "description": "Nested description"},
	}, entries)
	for i, j := 0, len(declarations)-1; i < j; i, j = i+1, j-1 {
		declarations[i], declarations[j] = declarations[j], declarations[i]
	}
	require.Equal(t, context, excelNamespaceContext(declarations, catalog))
	require.Empty(t, excelNamespaceContext(declarations, nil))
	require.Empty(t, excelNamespaceContext("not declarations", catalog))
	flatCatalog := excelToolCatalog{"functions.wait": {kind: "function", name: "functions.wait"}}
	require.Empty(t, excelNamespaceContext([]any{excelGuidanceTestNamespace("functions", "Cannot infer membership from a dotted key", excelGuidanceTestTool("wait"))}, flatCatalog))
}

func TestExcelToolGuidanceSchemaShapePreservesPropertiesAndJSONTypes(t *testing.T) {
	input := map[string]any{
		"description": "Documentation", "additionalProperties": false,
		"properties": map[string]any{"description": map[string]any{"type": "string", "description": "Property documentation", "minLength": 0}},
	}
	shape := excelGuidanceSchemaShape(input)
	require.True(t, excelJSONEqual(shape, map[string]any{
		"additionalProperties": false, "properties": map[string]any{"description": map[string]any{"type": "string", "minLength": 0}},
	}))
	require.False(t, excelJSONEqual(shape, map[string]any{
		"additionalProperties": 0, "properties": map[string]any{"description": map[string]any{"type": "string", "minLength": 0}},
	}))
	require.Contains(t, input, "description", "shape comparison must not mutate the declaration")
}
