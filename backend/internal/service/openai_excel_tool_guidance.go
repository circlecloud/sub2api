package service

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

const excelGuidanceCodeGrammar = `
start: pragma_source | plain_source
pragma_source: PRAGMA_LINE NEWLINE SOURCE
plain_source: SOURCE

PRAGMA_LINE: /[ \t]*\/\/ @exec:[^\r\n]*/
NEWLINE: /\r?\n/
SOURCE: /[\s\S]+/
`

const excelGuidancePatchGrammar = `start: begin_patch hunk+ end_patch
begin_patch: "*** Begin Patch" LF
end_patch: "*** End Patch" LF?

hunk: add_hunk | delete_hunk | update_hunk
add_hunk: "*** Add File: " filename LF add_line+
delete_hunk: "*** Delete File: " filename LF
update_hunk: "*** Update File: " filename LF change_move? change?

filename: /(.+)/
add_line: "+" /(.*)/ LF -> line

change_move: "*** Move to: " filename LF
change: (change_context | change_line)+ eof_line?
change_context: ("@@" | "@@ " /(.+)/) LF
change_line: ("+" | "-" | " ") /(.*)/ LF
eof_line: "*** End of File" LF

%import common.LF
`

const (
	excelGuidancePatchDescription = "The `apply_patch` tool can be used to edit files. This is a FREEFORM tool, so do not wrap the patch in JSON."
	excelGuidancePlanDescription  = "Updates the task plan.\nProvide an optional explanation and a list of plan items, each with a step and status.\nAt most one step can be in_progress at a time."
	excelGuidanceWaitDescription  = "Waits on a yielded `exec` cell and returns new output or completion.\n" +
		"- Use `wait` only after `exec` returns `Script running with cell ID ...`.\n" +
		"- `cell_id` identifies the running `exec` cell to resume.\n" +
		"- `yield_time_ms` controls how long to wait for more output before yielding again. Defaults to 10000 ms.\n" +
		"- `max_tokens` limits how much new output this wait call returns. Defaults to 10000 tokens.\n" +
		"- `terminate: true` stops the running cell; false or omitted waits for output.\n" +
		"- `wait` returns only the new output since the last yield, or the final completion or termination result for that cell.\n" +
		"- If the cell is still running, `wait` may yield again with the same `cell_id`.\n" +
		"- If the cell has already finished, `wait` returns the completed result and closes the cell."
	excelGuidanceInteractiveDescription = "Runs a command in a PTY, returning output or a session ID for ongoing interaction."
	excelGuidanceOneShotDescription     = "Runs a command to completion and returns its output. The process is terminated on timeout or cancellation and cannot be resumed."
	excelGuidanceStdinDescription       = "Writes characters to an existing unified exec session and returns recent output."
	excelGuidanceWindowsDescription     = "Windows safety rules:\n" +
		"- Do not compose destructive filesystem commands across shells. Do not enumerate paths in PowerShell and then pass them to `cmd /c`, batch builtins, or another shell for deletion or moving. Use one shell end-to-end, prefer native PowerShell cmdlets such as `Remove-Item` / `Move-Item` with `-LiteralPath`, and avoid string-built shell commands for file operations.\n" +
		"- Before any recursive delete or move on Windows, verify the resolved absolute target paths stay within the intended workspace or explicitly named target directory. Never issue a recursive delete or move against a computed path if the final target has not been checked.\n" +
		"- When using `Start-Process` to launch a background helper or service, pass `-WindowStyle Hidden` unless the user explicitly asked for a visible interactive window. Use visible windows only for interactive tools the user needs to see or control."
	excelGuidanceExecDescription = "Run JavaScript code to orchestrate/compose tool calls\n" +
		"- Evaluates the provided JavaScript code in a fresh V8 isolate as an async module.\n" +
		"- All nested tools are available on the global `tools` object, for example `await tools.exec_command(...)`. Tool names are exposed as normalized JavaScript identifiers, for example `await tools.mcp__ologs__get_profile(...)`.\n" +
		"- Nested tool methods take either a string or an object as their input argument.\n" +
		"- Nested tools return either an object or a string, based on the description.\n" +
		"- Runs raw JavaScript -- no Node, no file system, no network access, no console.\n" +
		"- Accepts raw JavaScript source text, not JSON, quoted strings, or markdown code fences.\n" +
		"- You may optionally start the tool input with a first-line pragma like `// @exec: {\"yield_time_ms\": 10000, \"max_output_tokens\": 1000}`.\n" +
		"- `yield_time_ms` asks `exec` to yield early if the script is still running. Defaults to {{ default_exec_yield_time_ms }} ms.\n" +
		"- `max_output_tokens` sets the token budget for direct `exec` results. Defaults to 10000 tokens.\n" +
		"- When the JS code is fully evaluated, the isolate's lifetime ends and unawaited promises are silently discarded.\n\n" +
		"- Global helpers:\n" +
		"- `exit()`: Immediately ends the current script successfully (like an early return from the top level).\n" +
		"- `text(value: string | number | boolean | undefined | null)`: Appends a text item. Non-string values are stringified with `JSON.stringify(...)` when possible.\n" +
		"- {{ image_helper }}\n" +
		"- `audio(audioUrlOrItem: string | { audio_url: string } | AudioContent)`: Appends an audio item. `audio_url` should be a base64-encoded `data:` URL. To forward an MCP tool audio block, pass an individual `AudioContent` block from `result.content`, for example `audio(result.content[0])`.\n" +
		"- `generatedImage(result: { image_url: string; output_hint?: string })`: Appends an image-generation result and its optional output hint. HTTP(S) URLs are not supported.\n" +
		"- `store(key: string, value: any)`: stores a serializable value under a string key for later `exec` calls in the same session.\n" +
		"- `load(key: string)`: returns the stored value for a string key, or `undefined` if it is missing.\n" +
		"- `notify(value: string | number | boolean | undefined | null)`: immediately injects an extra `custom_tool_call_output` for the current `exec` call. Values are stringified like `text(...)`.\n" +
		"- `setTimeout(callback: () => void, delayMs?: number)`: schedules a callback to run later and returns a timeout id. Pending timeouts do not keep `exec` alive by themselves; await an explicit promise if you need to wait for one.\n" +
		"- `clearTimeout(timeoutId?: number)`: cancels a timeout created by `setTimeout`.\n" +
		"- `ALL_TOOLS`: metadata for the enabled nested tools as `{ name, description }` entries.\n" +
		"- `yield_control()`: yields the accumulated output to the model immediately while the script keeps running."
	excelGuidanceImageHelper             = "`image(imageUrlOrItem: string | { image_url: string; detail?: \"auto\" | \"low\" | \"high\" | \"original\" | null } | ImageContent, detail?: \"auto\" | \"low\" | \"high\" | \"original\" | null)`: Appends an image item. `image_url` should be a base64-encoded `data:` URL. To forward an MCP tool image, pass an individual `ImageContent` block from `result.content`, for example `image(result.content[0])`. MCP image blocks may request detail with `_meta: { \"codex/imageDetail\": \"original\" }`. When provided, the second `detail` argument overrides any detail embedded in the first argument."
	excelGuidanceLegacyImageHelper       = "`image(imageUrlOrItem: string | { image_url: string } | ImageContent)`: Appends an image item. `image_url` should be a base64-encoded `data:` URL. To forward an MCP tool image, pass an individual `ImageContent` block from `result.content`, for example `image(result.content[0])`."
	excelGuidanceDeferredDescription     = "Some deferred nested tools may be omitted from this description. They are still available on the global `tools` object and listed in `ALL_TOOLS`.\nTo find one, filter `ALL_TOOLS` by `name` and `description`.\n\nTool availability can change between calls."
	excelGuidanceSearchDescription       = "Use `await tools.tool_search({query: \"...\", limit: 8})` for BM25-ranked discovery of deferred tools (up to `limit` matches; 8 by default). It returns `{tools: [{name, description}]}` with callable names and full TypeScript declarations. Print results with `text()` and inspect unfamiliar declarations before calling `tools[result.name](arguments)` in a later execution."
	excelGuidanceOutputDescription       = "Output token budget. Defaults to 10000 tokens; larger requests may be capped by policy."
	excelGuidanceYieldDescription        = "Wait before yielding output. Defaults to 10000 ms; effective range is 250-30000 ms."
	excelGuidanceWindowsYieldDescription = "Maximum time to wait before returning a session ID for a still-running command. Commands that finish sooner return immediately. For ordinary commands, omit this parameter to use the 10000 ms default. Effective range on Windows is 10000-30000 ms."
	excelGuidanceTimeoutDescription      = "Maximum command runtime. Defaults to 10000 ms."
)

var excelGuidanceExecPattern = regexp.MustCompile("^" + strings.NewReplacer(
	regexp.QuoteMeta("{{ default_exec_yield_time_ms }}"), "(?:0|[1-9][0-9]*)",
	regexp.QuoteMeta("{{ image_helper }}"), "(?:"+regexp.QuoteMeta(excelGuidanceImageHelper)+"|"+regexp.QuoteMeta(excelGuidanceLegacyImageHelper)+")",
).Replace(regexp.QuoteMeta(excelGuidanceExecDescription)))

func excelGuidanceObject(properties map[string]any, required ...string) map[string]any {
	items := make([]any, len(required))
	for i, name := range required {
		items[i] = name
	}
	return map[string]any{"type": "object", "properties": properties, "required": items, "additionalProperties": false}
}

func excelGuidanceType(kind string) map[string]any { return map[string]any{"type": kind} }

func excelGuidancePermissionSchema() map[string]any {
	return map[string]any{
		"type": "object", "additionalProperties": false,
		"properties": map[string]any{
			"network": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{"enabled": excelGuidanceType("boolean")}},
			"file_system": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
				"read":  map[string]any{"type": "array", "items": excelGuidanceType("string")},
				"write": map[string]any{"type": "array", "items": excelGuidanceType("string")},
			}},
		},
	}
}

func excelGuidanceFunctionSchema(name string) map[string]any {
	switch name {
	case "wait":
		return excelGuidanceObject(map[string]any{"cell_id": excelGuidanceType("string"), "yield_time_ms": excelGuidanceType("number"), "max_tokens": excelGuidanceType("number"), "terminate": excelGuidanceType("boolean")}, "cell_id")
	case "write_stdin":
		return excelGuidanceObject(map[string]any{"session_id": excelGuidanceType("number"), "chars": excelGuidanceType("string"), "yield_time_ms": excelGuidanceType("number"), "max_output_tokens": excelGuidanceType("number")}, "session_id")
	case "update_plan":
		return excelGuidanceObject(map[string]any{
			"explanation": excelGuidanceType("string"),
			"plan": map[string]any{"type": "array", "items": excelGuidanceObject(map[string]any{
				"step": excelGuidanceType("string"), "status": map[string]any{"type": "string", "enum": []any{"pending", "in_progress", "completed"}},
			}, "step", "status")},
		}, "plan")
	}
	return nil
}

// Documentation is ignored only at schema nodes, never in the property-name map.
func excelGuidanceSchemaShape(value any) any {
	switch value := value.(type) {
	case map[string]any:
		shape := make(map[string]any, len(value))
		for key, item := range value {
			if key == "description" {
				continue
			}
			if properties, ok := item.(map[string]any); key == "properties" && ok {
				fields := make(map[string]any, len(properties))
				for name, schema := range properties {
					fields[name] = excelGuidanceSchemaShape(schema)
				}
				shape[key] = fields
			} else {
				shape[key] = excelGuidanceSchemaShape(item)
			}
		}
		return shape
	case []any:
		shape := make([]any, len(value))
		for i, item := range value {
			shape[i] = excelGuidanceSchemaShape(item)
		}
		return shape
	default:
		return value
	}
}

func excelGuidanceKnownDescriptions(parameters any, expected map[string][]string) bool {
	schema, _ := parameters.(map[string]any)
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		return false
	}
	for name, descriptions := range expected {
		field, present := properties[name]
		if !present {
			continue
		}
		property, _ := field.(map[string]any)
		description, valid := property["description"].(string)
		matched := false
		for _, known := range descriptions {
			matched = matched || description == known
		}
		if !valid || !matched {
			return false
		}
	}
	return true
}

func excelGuidanceShellDescriptions(interactive bool) map[string][]string {
	descriptions := map[string][]string{
		"cmd": {"Shell command to execute."}, "workdir": {"Working directory for the command. Defaults to the turn cwd."},
		"max_output_tokens": {excelGuidanceOutputDescription}, "tty": {"True allocates a PTY for the command; false or omitted uses plain pipes."},
	}
	if interactive {
		descriptions["yield_time_ms"] = []string{excelGuidanceYieldDescription, excelGuidanceWindowsYieldDescription}
	} else {
		descriptions["timeout_ms"] = []string{excelGuidanceTimeoutDescription}
	}
	return descriptions
}

func excelGuidanceStdinDescriptions() map[string][]string {
	return map[string][]string{
		"session_id":        {"Identifier of the running unified exec session."},
		"chars":             {"Bytes to write to stdin. Defaults to empty, which polls without writing."},
		"max_output_tokens": {excelGuidanceOutputDescription},
	}
}

func excelGuidanceShellSchema(parameters any, interactive bool) bool {
	if !excelGuidanceKnownDescriptions(parameters, excelGuidanceShellDescriptions(interactive)) {
		return false
	}
	shape, _ := excelGuidanceSchemaShape(parameters).(map[string]any)
	properties, ok := shape["properties"].(map[string]any)
	if !ok {
		return false
	}
	fields := map[string]any{
		"cmd": excelGuidanceType("string"), "workdir": excelGuidanceType("string"), "shell": excelGuidanceType("string"), "login": excelGuidanceType("boolean"),
		"max_output_tokens": excelGuidanceType("number"), "justification": excelGuidanceType("string"),
		"prefix_rule":         map[string]any{"type": "array", "items": excelGuidanceType("string")},
		"sandbox_permissions": map[string]any{"type": "string", "enum": []any{"use_default", "require_escalated"}},
	}
	if interactive {
		fields["yield_time_ms"] = excelGuidanceType("number")
		if _, ok := properties["tty"]; ok {
			fields["tty"] = excelGuidanceType("boolean")
		}
	} else {
		fields["timeout_ms"] = excelGuidanceType("number")
	}
	if _, ok := properties["environment_id"]; ok {
		fields["environment_id"] = excelGuidanceType("string")
	}
	if _, ok := properties["additional_permissions"]; ok {
		fields["additional_permissions"] = excelGuidancePermissionSchema()
		fields["sandbox_permissions"] = map[string]any{"type": "string", "enum": []any{"use_default", "with_additional_permissions", "require_escalated"}}
	}
	return excelJSONEqual(shape, excelGuidanceObject(fields, "cmd"))
}

func excelGuidanceExecDescriptionMatches(description string) bool {
	match := excelGuidanceExecPattern.FindStringIndex(description)
	if match == nil {
		return false
	}
	suffix := strings.TrimRightFunc(description[match[1]:], unicode.IsSpace)
	for _, known := range []string{excelGuidanceDeferredDescription, excelGuidanceSearchDescription} {
		suffix = strings.TrimPrefix(suffix, "\n\n"+known)
	}
	return suffix == "" || strings.HasPrefix(suffix, "\n\nShared MCP Types:\n```ts\n")
}

func excelGuidanceGrammarMatches(entry map[string]any, definitions ...string) bool {
	format, ok := entry["format"].(map[string]any)
	if !ok || len(format) != 3 || format["type"] != "grammar" || format["syntax"] != "lark" {
		return false
	}
	definition, ok := format["definition"].(string)
	if !ok {
		return false
	}
	for _, known := range definitions {
		if strings.TrimSpace(definition) == strings.TrimSpace(known) {
			return true
		}
	}
	return false
}

func excelGuidancePatchEnvironmentGrammar() string {
	return strings.Replace(excelGuidancePatchGrammar, "start: begin_patch hunk+ end_patch", "start: begin_patch environment_id? hunk+ end_patch\nenvironment_id: \"*** Environment ID: \" filename LF", 1)
}

func excelGuidanceProfile(entry map[string]any, spec excelToolSpec) string {
	// Only the canonical catalog records real namespace membership. Client metadata
	// and flat dotted names must never impersonate a functions namespace leaf.
	if (spec.namespace != "" && spec.namespace != "functions") || entry["name"] != excelQualifiedToolName(spec.name, spec.namespace) || entry["type"] != spec.kind {
		return ""
	}
	description, ok := entry["description"].(string)
	if !ok {
		return ""
	}
	if spec.kind == "custom" {
		switch spec.name {
		case "exec":
			if excelGuidanceExecDescriptionMatches(description) && excelGuidanceGrammarMatches(entry, excelGuidanceCodeGrammar) {
				return "code_exec"
			}
		case "apply_patch":
			if strings.TrimSpace(description) == excelGuidancePatchDescription && excelGuidanceGrammarMatches(entry, excelGuidancePatchGrammar, excelGuidancePatchEnvironmentGrammar()) {
				return "apply_patch"
			}
		}
		return ""
	}
	if spec.kind != "function" {
		return ""
	}
	description = strings.TrimSpace(description)
	shape := excelGuidanceSchemaShape(entry["parameters"])
	switch spec.name {
	case "wait":
		if description == excelGuidanceWaitDescription && excelJSONEqual(shape, excelGuidanceFunctionSchema("wait")) {
			return "code_wait"
		}
	case "write_stdin":
		if description == excelGuidanceStdinDescription && excelJSONEqual(shape, excelGuidanceFunctionSchema("write_stdin")) && excelGuidanceKnownDescriptions(entry["parameters"], excelGuidanceStdinDescriptions()) {
			return "shell_stdin"
		}
	case "update_plan":
		if description == excelGuidancePlanDescription && excelJSONEqual(shape, excelGuidanceFunctionSchema("update_plan")) {
			return "plan"
		}
	case "exec_command":
		if (description == excelGuidanceInteractiveDescription || description == excelGuidanceInteractiveDescription+"\n\n"+excelGuidanceWindowsDescription) && excelGuidanceShellSchema(entry["parameters"], true) {
			return "shell_interactive"
		}
		if (description == excelGuidanceOneShotDescription || description == excelGuidanceOneShotDescription+"\n\n"+excelGuidanceWindowsDescription) && excelGuidanceShellSchema(entry["parameters"], false) {
			return "shell_one_shot"
		}
	}
	return ""
}

func excelGuidanceChoiceMatches(choice map[string]any, key string, spec excelToolSpec) bool {
	if choice == nil {
		return true
	}
	name, named := choice["name"].(string)
	kind, typed := choice["type"].(string)
	if !named || !typed || kind != spec.kind {
		return false
	}
	if namespace, present := choice["namespace"]; present {
		ns, valid := namespace.(string)
		return valid && ns == spec.namespace && name == spec.name
	}
	return name == key
}

func excelHasPermittedCustomTool(catalog excelToolCatalog, choice map[string]any) bool {
	for name, spec := range catalog {
		if spec.kind == "custom" && excelGuidanceChoiceMatches(choice, name, spec) {
			return true
		}
	}
	return false
}

// excelToolGuidance adds optional prose; the catalog remains the sole authority.
func excelToolGuidance(definitions []any, catalog excelToolCatalog, choice map[string]any) string {
	declarations := make(map[string]map[string]any)
	ambiguous := make(map[string]bool)
	for _, value := range definitions {
		entry, ok := value.(map[string]any)
		if !ok {
			continue
		}
		name, ok := entry["name"].(string)
		if !ok {
			continue
		}
		if previous, exists := declarations[name]; exists && !excelJSONEqual(previous, entry) {
			ambiguous[name] = true
		}
		declarations[name] = entry
	}
	profiles := make(map[string]string)
	keys := make([]string, 0, len(declarations))
	for name, entry := range declarations {
		spec, active := catalog[name]
		if !active || ambiguous[name] || !excelGuidanceChoiceMatches(choice, name, spec) {
			continue
		}
		if profile := excelGuidanceProfile(entry, spec); profile != "" {
			profiles[name] = profile
			keys = append(keys, name)
		}
	}
	if len(keys) == 0 {
		return ""
	}
	sort.Strings(keys)
	companion := func(name, wanted string) string {
		for _, candidate := range keys {
			if profiles[candidate] == wanted && catalog[candidate].namespace == catalog[name].namespace {
				return candidate
			}
		}
		return ""
	}
	// Follow-up routing retains each declared tool's applicable call path.
	customCalls := excelHasPermittedCustomTool(catalog, nil)
	hints := make([]string, 0, len(keys))
	for _, name := range keys {
		var hint string
		switch profiles[name] {
		case "code_exec":
			hint = name + ": CUSTOM input is raw JavaScript supplied as the custom tool's input. Each call uses a fresh async V8 isolate without Node, filesystem, network or console; await nested work and explicitly emit results with text(), image() or audio(). Variables do not survive calls; store()/load() retain serializable session data. Preserve the original multiline script and optional first-line // @exec: metadata in the custom input, not extended_summary. Nested tools.* methods belong inside this JavaScript and do not declare top-level tools. Prefer native custom_tool_call when its native channel is available, preserving the declared name/namespace and complete original input. Only when the native custom channel is unavailable, use the selected run_officejs custom fallback. Use exactly one route for the action, never both."
			if wait := companion(name, "code_wait"); wait != "" {
				hint += " Only after a running cell is returned, resume it with " + wait + " using its string cell_id."
			}
		case "code_wait":
			hint = name + ": cell_id is a string identifying a running cell; max_tokens limits returned output. terminate:true stops the cell; omitted or false waits for new output. Repeated polling is valid while running."
			if execute := companion(name, "code_exec"); execute != "" {
				hint += " Use it only after " + execute + " returns a running cell, not to start or replay work."
			}
		case "shell_interactive":
			hint = name + ": send the shell command in cmd and choose workdir explicitly when needed. max_output_tokens budgets returned output; yield_time_ms controls when output is handed back, not the command execution timeout."
			schema, _ := declarations[name]["parameters"].(map[string]any)
			properties, _ := schema["properties"].(map[string]any)
			if _, present := properties["tty"]; present {
				hint += " Request tty only when a PTY is needed."
			}
			if stdin := companion(name, "shell_stdin"); stdin != "" {
				hint += " If a numeric session_id is returned, use " + stdin + " with that ID; empty chars polls without writing."
			}
		case "shell_one_shot":
			hint = name + ": send the shell command in cmd; timeout_ms limits execution runtime and max_output_tokens budgets returned output. This one-shot contract runs to completion and cannot resume a session."
		case "shell_stdin":
			hint = name + ": session_id is numeric; chars sends input and empty chars polls without writing. max_output_tokens budgets returned output. Use only an existing running session and allow real polling while it remains active."
			if execute := companion(name, "shell_interactive"); execute != "" {
				hint += " Use the session_id returned by " + execute + "; polling is not a new command execution."
			}
		case "apply_patch":
			hint = name + ": preserve the complete original patch text, including *** Begin Patch and *** End Patch. It is CUSTOM raw input, not a JSON patch object, arguments.patch, a shell command or a fenced block. Prefer native custom_tool_call when its native channel is available, preserving the declared name/namespace and complete original input. Only when the native custom channel is unavailable, use the selected run_officejs custom fallback. Use exactly one route for the action, never both."
		case "plan":
			hint = name + ": follow the declared plan schema and keep at most one step in_progress."
			if name == "update_plan" {
				hint += " Native update_plan may be used for this declared progress tool; after its result, "
				if customCalls {
					hint += "take the next substantive action using the declared tool's applicable call path."
				} else {
					hint += "take the next substantive action through run_officejs."
				}
			}
		}
		hints = append(hints, hint)
	}
	return "Declared tool contract guidance:\n" + strings.Join(hints, "\n") + "\n"
}

func excelNamespaceContext(declarations any, catalog excelToolCatalog) string {
	type contextKey struct{ name, description string }
	contexts := make(map[contextKey]bool)
	var visit func(any, string, int) bool
	visit = func(raw any, parent string, depth int) bool {
		tools, ok := raw.([]any)
		if !ok || depth > 64 {
			return false
		}
		hasActiveLeaf := false
		for _, value := range tools {
			tool, ok := value.(map[string]any)
			if !ok {
				continue
			}
			name, _ := tool["name"].(string)
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			kind, _ := tool["type"].(string)
			kind = strings.ToLower(strings.TrimSpace(kind))
			key := excelQualifiedToolName(name, parent)
			if kind == "function" || kind == "custom" {
				if spec, active := catalog[key]; active && spec.kind == kind && spec.name == name && spec.namespace == parent {
					hasActiveLeaf = true
				}
			} else if kind == "namespace" && visit(tool["tools"], key, depth+1) {
				hasActiveLeaf = true
				if description, ok := tool["description"].(string); ok && description != "" {
					contexts[contextKey{key, description}] = true
				}
			}
		}
		return hasActiveLeaf
	}
	visit(declarations, "", 0)
	if len(contexts) == 0 {
		return ""
	}
	keys := make([]contextKey, 0, len(contexts))
	for key := range contexts {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].name == keys[j].name {
			return keys[i].description < keys[j].description
		}
		return keys[i].name < keys[j].name
	})
	content := make([]map[string]string, 0, len(keys))
	for _, key := range keys {
		content = append(content, map[string]string{"name": key.name, "description": key.description})
	}
	encoded, err := json.Marshal(content)
	if err != nil {
		return ""
	}
	return "Namespace context (not callable tools):\n" + string(encoded) + "\n"
}
