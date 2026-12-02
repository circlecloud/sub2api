package service

import (
	"container/list"
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type excelToolSpec struct {
	kind      string
	name      string
	namespace string
}

type excelToolCatalog map[string]excelToolSpec

func excelQualifiedToolName(name, namespace string) string {
	if namespace != "" {
		return namespace + "." + name
	}
	return name
}

// One canonical callable-leaf view drives protocol text, schemas and identities.
func excelCanonicalTools(raw any) ([]any, excelToolCatalog, error) {
	catalog := excelToolCatalog{}
	definitions := map[string]map[string]any{}
	var walk func(any, string, int) error
	walk = func(raw any, namespace string, depth int) error {
		if depth > 64 {
			return fmt.Errorf("Excel tool namespace is too deep")
		}
		tools, ok := raw.([]any)
		if !ok {
			return fmt.Errorf("Excel tools must be an array")
		}
		for _, value := range tools {
			tool, ok := value.(map[string]any)
			if !ok {
				return fmt.Errorf("invalid Excel tool definition")
			}
			name, _ := tool["name"].(string)
			typ, _ := tool["type"].(string)
			name, typ = strings.TrimSpace(name), strings.ToLower(strings.TrimSpace(typ))
			key := excelQualifiedToolName(name, namespace)
			if name == "" {
				return fmt.Errorf("invalid Excel tool name")
			}
			if typ == "namespace" {
				if err := walk(tool["tools"], key, depth+1); err != nil {
					return err
				}
				continue
			}
			if (typ != "function" && typ != "custom") || typ == "function" && excelTransportName(key) {
				return fmt.Errorf("unsupported Excel tool %q (%s)", key, typ)
			}
			definition := cloneExcelObject(tool)
			definition["name"], definition["type"] = key, typ
			for _, alias := range []string{"inputSchema", "input_schema"} {
				if schema := definition[alias]; schema != nil {
					if old := definition["parameters"]; old != nil && !excelJSONEqual(old, schema) {
						return fmt.Errorf("conflicting Excel tool schema %q", key)
					}
					definition["parameters"] = schema
				}
				delete(definition, alias)
			}
			spec := excelToolSpec{kind: typ, name: name, namespace: namespace}
			if old, exists := catalog[key]; exists {
				if old != spec || !excelJSONEqual(definitions[key], definition) {
					return fmt.Errorf("conflicting duplicate Excel tool %q", key)
				}
				// Equal JSON numbers may have different spellings: select a stable
				// catalog representative independent of declaration order.
				previous, err := json.Marshal(definitions[key])
				if err != nil {
					return err
				}
				candidate, err := json.Marshal(definition)
				if err != nil {
					return err
				}
				if string(previous) <= string(candidate) {
					continue
				}
			}
			catalog[key], definitions[key] = spec, definition
		}
		return nil
	}
	if raw != nil {
		if err := walk(raw, "", 0); err != nil {
			return nil, nil, err
		}
	}
	keys := make([]string, 0, len(catalog))
	for key := range catalog {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	tools := make([]any, 0, len(keys))
	for _, key := range keys {
		tools = append(tools, definitions[key])
	}
	return tools, catalog, nil
}

// excelCollectRequestTools validates all explicit directory carriers together.
// Matching declarations are emitted once; conflicting definitions fail before IO.
func excelCollectRequestTools(raw map[string]any) error {
	items, inputArray := raw["input"].([]any)
	_, toolsPresent := raw["tools"]
	batches := make([][]any, 0)
	input := make([]any, 0, len(items))
	for _, value := range items {
		item, _ := value.(map[string]any)
		if item["type"] != "additional_tools" && item["type"] != "tool_search_output" {
			input = append(input, value)
			continue
		}
		tools, valid := item["tools"].([]any)
		if !valid {
			return fmt.Errorf("Excel dynamic tools must be an array")
		}
		batches = append(batches, tools)
	}
	top, ok := raw["tools"].([]any)
	if raw["tools"] != nil && !ok {
		return fmt.Errorf("Excel tools must be an array")
	}
	// Top-level managed tools retain their public projection and are degraded
	// by the existing upstream policy, independently of callable precedence.
	topCallable := make([]any, 0, len(top))
	for _, value := range top {
		tool, _ := value.(map[string]any)
		switch tool["type"] {
		case "function", "custom", "namespace", "":
			topCallable = append(topCallable, value)
		}
	}
	batches = append(batches, topCallable)
	owners := map[string]int{}
	definitions := map[string]any{}
	specs := excelToolCatalog{}
	for batch, tools := range batches {
		canonical, catalog, err := excelCanonicalTools(tools)
		if err != nil {
			return err
		}
		for _, value := range canonical {
			definition := value.(map[string]any)
			key := definition["name"].(string)
			if previous, exists := definitions[key]; exists {
				if specs[key] != catalog[key] || !excelJSONEqual(previous, definition) {
					return fmt.Errorf("conflicting duplicate Excel tool %q", key)
				}
			}
			definitions[key], specs[key], owners[key] = definition, catalog[key], batch
		}
	}
	emitted := map[string]bool{}
	batches[len(batches)-1] = top
	var selectTools func([]any, string, int) []any
	selectTools = func(tools []any, namespace string, batch int) []any {
		selected := make([]any, 0, len(tools))
		for _, value := range tools {
			tool, _ := value.(map[string]any)
			name, _ := tool["name"].(string)
			key := excelQualifiedToolName(strings.TrimSpace(name), namespace)
			typ, _ := tool["type"].(string)
			if batch == len(batches)-1 && typ != "function" && typ != "custom" && typ != "namespace" {
				selected = append(selected, value)
				continue
			}
			if strings.ToLower(strings.TrimSpace(typ)) == "namespace" {
				children, _ := tool["tools"].([]any)
				kept := selectTools(children, key, batch)
				if len(kept) > 0 || len(children) == 0 {
					copy := cloneExcelObject(tool)
					copy["tools"] = kept
					selected = append(selected, copy)
				}
				continue
			}
			owner, callable := owners[key]
			if ((callable && owner == batch) || (!callable && batch == len(batches)-1)) && !emitted[key] {
				selected = append(selected, value)
				emitted[key] = true
			}
		}
		return selected
	}
	tools := make([]any, 0)
	for batch, declarations := range batches {
		tools = append(tools, selectTools(declarations, "", batch)...)
	}
	if toolsPresent || len(batches) > 1 {
		raw["tools"] = tools
	}
	if inputArray {
		raw["input"] = input
	}
	return nil
}

const excelInternalTransportNarrationInstructions = "Bridge transport instructions are internal encoding rules for actual tool calls only. Do not narrate, copy, derive or teach their details in generated visible reasoning or analysis text, assistant prose, progress or plan updates, tool-business explanation/description arguments, summaries, compaction or handoff notes. This includes protocol rules, markers, per-call framing values, envelope schemas, slot allocation, precedence and backend routing configuration, including instructions for another model to reproduce them. Handoffs retain only user goals, real client-tool calls and business facts, results and next steps. A successor follows its current request's tool declarations and instructions, never transport rules inherited from historical narration. Continue emitting the required actual outer tool-call wire normally for run_officejs routes, or the actual native custom call for its route; this is not a ban on tool use. Do not claim unexecuted actions succeeded or expose an outer wrapper as a client call. Preserve user-provided code and data unchanged even when they contain similar terms. This restriction covers only bridge explanations you generate, not legitimate user tasks discussing protocols or JSON. "

const excelToolAuthorityInstructions = " Native web search may be used when available; its web_search_call results do not require a client declaration. tool_choice:none still prohibits all tool calls. The current request's tool catalog is the sole authority for new client calls. Select each inner tool name exactly from the current request's available client-tool catalog and use its declared schema. For run_officejs transport, use the exact catalog key. Native custom calls keep the declared name and namespace identity; a transport catalog key does not rename a client declaration. Preserve the complete name, including any namespace; do not guess names from task purposes, remembered tools or examples. If no declared tool supports the requested action and this request permits a text response, explain the capability gap in ordinary assistant text without claiming an unexecuted action succeeded. This fallback does not override tool_choice or required-tool constraints. Use a suitable current catalog tool for shell, filesystem, workspace or repository access when one is available. Historical calls do not authorize tools in this turn. Do not repeat completed actions merely because they appear in history. Polling still-running tasks and repeating work after state changes or at the user's request are valid. Methods or operations mentioned inside a tool description are not separate top-level tools; invoke only exact catalog names and schema fields. " + excelInternalTransportNarrationInstructions

func excelToolInstructionsPrepared(prepared *excelPreparedTools, raw any, choice map[string]any, parallel bool) (string, error) {
	policy := prepared.options.policy
	if policy != nil {
		parallel = policy.parallel
		choice = policy.guidanceChoice()
	}
	var text string
	var err error
	if len(prepared.catalog) == 0 {
		text = "This request comes from an external API client, not a live Excel workbook. No client tools are available. Native Excel, Office, workbook and connector tools are unavailable. Answer using the supplied conversation and native web search when available." + excelToolAuthorityInstructions
	} else {
		text, err = excelSelectedToolInstructions(prepared, raw, choice, parallel)
	}
	return policy.instructions() + text, err
}

func excelToolProtocolReminderPrepared(prepared *excelPreparedTools, parallel bool) (string, error) {
	if len(prepared.catalog) == 0 {
		return "", nil
	}
	return "Reminder: " + excelToolAuthorityInstructions + excelSelectedProtocolInstructions(prepared, parallel), nil
}

func excelAllowsMultipleToolCalls(raw map[string]any) bool {
	value, exists := raw["parallel_tool_calls"]
	allowed, _ := value.(bool)
	return !exists || allowed
}

// degradeExcelUnsupportedTools keeps the real tool chain for everything Excel
// can actually carry (function and custom tools, including parallel batches) and
// drops only the upstream-native tool types that have no Excel representation —
// web_search, file_search and tool_search. Callable namespaces remain intact.
//
// Dropping them is what lets a native-Responses-semantics request run here at
// all instead of being refused. The client loses those tools: the model cannot
// call them, so an answer that depended on one may be incomplete. Each drop is
// logged and reported through the response-header marker.
func degradeExcelUnsupportedTools(ctx context.Context, account *Account, raw map[string]any) {
	tools, ok := raw["tools"].([]any)
	if !ok || len(tools) == 0 {
		return
	}
	kept := make([]any, 0, len(tools))
	dropped := false
	for _, value := range tools {
		tool, isObject := value.(map[string]any)
		if !isObject {
			dropped = true
			continue
		}
		switch typ, _ := tool["type"].(string); typ {
		case "function", "custom", "namespace":
			kept = append(kept, value)
		case "":
			// An Anthropic-shaped tool without an explicit type is a function.
			if name, _ := tool["name"].(string); name != "" {
				kept = append(kept, value)
				continue
			}
			dropped = true
		default:
			dropped = true
		}
	}
	if !dropped {
		return
	}
	if len(kept) == 0 {
		recordExcelDegradation(ctx, account, raw, "tools", "tools")
		return
	}
	raw["tools"] = kept
	recordExcelDegradation(ctx, account, nil, "", "tools")
}

func cloneExcelObject(in map[string]any) map[string]any {
	b, _ := json.Marshal(in)
	var out map[string]any
	_ = decodeExcelRequestJSON(b, &out)
	return out
}

func decodeExcelTransportMember(native map[string]any, value any, catalog excelToolCatalog, batch bool, options ...excelToolOptions) (map[string]any, error) {
	// Match the terminal envelope's native type constraint without requiring
	// arguments for later members or the outer transport to have finished.
	if native["type"] != "function_call" || !excelTransportName(excelCallQualifiedName(native)) {
		return nil, excelToolError("outer_call_type")
	}
	mode := excelTransportJSONEnvelope
	envelope, ok := value.(map[string]any)
	var name string
	if raw, marked := value.(*excelRawToolEnvelope); marked {
		mode, name, envelope, ok = raw.mode, raw.name, raw.envelope, true
	} else if ok {
		name, _ = envelope["name"].(string)
	}
	if !ok {
		return nil, excelToolError("batch_item_type")
	}
	opts := excelToolOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	spec, declared := catalog[name]
	if excelTransportName(name) && (!declared || spec.kind != "custom") {
		return nil, excelToolError("nested_batch_transport")
	}
	typ := "function"
	if _, exists := envelope["input"]; exists {
		typ = "custom"
	}
	var resolveErr error
	spec, resolveErr = excelResolveOutputTool(name, typ, catalog, opts)
	if resolveErr != nil {
		return nil, resolveErr
	}
	if raw, marked := value.(*excelRawToolEnvelope); marked && !declared && (raw.metadataFallback || raw.incomplete) {
		return nil, excelToolError("undeclared_tool_recovery")
	}
	if mode != excelTransportJSONEnvelope && (batch || mode == excelTransportRAWFunction && spec.kind != "function" || mode == excelTransportCustom && spec.kind != "custom") {
		return nil, excelToolError("raw_transport_mismatch")
	}
	callID, _ := native["call_id"].(string)
	id, _ := native["id"].(string)
	if callID == "" {
		return nil, excelToolError("invalid_native_identity")
	}
	out := map[string]any{"id": id, "call_id": callID, "name": name, "status": "completed"}
	switch typ {
	case "function":
		v, exists := envelope["arguments"]
		if !exists || len(envelope) != 2 {
			return nil, excelToolError("arguments_type")
		}
		if text, ok := v.(string); ok {
			if opts.dashboardCall(native, name).decodeTool("inner_arguments_json", "/arguments", []byte(text), &v) != nil {
				return nil, excelToolError("inner_invalid_json")
			}
		}
		arguments, ok := v.(map[string]any)
		if !ok {
			return nil, excelToolError("arguments_object_type")
		}
		out["type"] = "function_call"
		if mode == excelTransportRAWFunction {
			raw := value.(*excelRawToolEnvelope)
			text, err := excelRAWClientArguments(arguments, raw.fields)
			if err != nil {
				return nil, err
			}
			out["arguments"] = text
		} else {
			b, err := json.Marshal(v)
			if err != nil {
				return nil, fmt.Errorf("invalid client tool arguments: %w", err)
			}
			out["arguments"] = string(b)
			if text, ok := envelope["arguments"].(string); ok {
				out["arguments"] = text
			}
		}
	case "custom":
		input, ok := envelope["input"].(string)
		if !ok || len(envelope) != 2 {
			return nil, excelToolError("custom_input_type")
		}
		out["type"] = "custom_tool_call"
		out["input"] = input
	default:
		return nil, excelToolError("call_type_mismatch")
	}
	if err := excelApplyCallIdentity(native, out, spec, true, batch, mode); err != nil {
		return nil, err
	}
	return out, nil
}

// Client identity never mutates or substitutes for the native correlation data.
func excelClientItemID(native map[string]any, custom bool) string {
	if id, ok := native["id"].(string); ok && id != "" {
		return id
	}
	prefix := "fc_"
	if custom {
		prefix = "ctc_"
	}
	callID, _ := native["call_id"].(string)
	return prefix + excelDigest(callID)[:32]
}

func excelNativeIdentityEqual(a, b any) bool { return reflect.DeepEqual(a, b) }

func excelApplyCallIdentity(native, call map[string]any, spec excelToolSpec, transported, batch bool, modes ...excelTransportMode) error {
	if spec.name == "" {
		return excelToolError("invalid_tool_name")
	}
	if !excelOutputNameValid(spec.name) || spec.namespace != "" && !excelOutputNameValid(spec.namespace) {
		return excelToolError("invalid_tool_name")
	}
	call["name"] = spec.name
	delete(call, "namespace")
	if spec.namespace != "" {
		call["namespace"] = spec.namespace
	}
	callID, ok := native["call_id"].(string)
	if !ok || callID == "" {
		return excelToolError("invalid_native_identity")
	}
	call["id"], call["call_id"] = excelClientItemID(native, spec.kind == "custom"), callID
	mode := excelTransportJSONEnvelope
	if len(modes) > 0 && modes[0] != "" {
		mode = modes[0]
	}
	if mode != excelTransportJSONEnvelope {
		if !transported || batch || native["type"] != "function_call" || !excelTransportName(excelCallQualifiedName(native)) || mode == excelTransportCustom && spec.kind != "custom" || mode == excelTransportRAWFunction && spec.kind != "function" {
			return excelToolError("raw_transport_mismatch")
		}
		if spec.kind == "custom" {
			call["id"] = "ctc_" + excelDigest(callID)[:32]
		}
	} else if transported && spec.kind == "custom" {
		if id, ok := native["id"].(string); ok && id != "" {
			call["id"] = "ctc_" + callID
		}
	}
	return nil
}

func excelCallQualifiedName(call map[string]any) string {
	name, _ := call["name"].(string)
	namespace, _ := call["namespace"].(string)
	return excelQualifiedToolName(name, namespace)
}

// excelResolveDirectTool permits a bare native leaf only when the entire
// request catalog identifies it uniquely. Type never disambiguates a name.
// Transport envelopes deliberately keep their stricter qualified-name rules.
func excelResolveDirectTool(native map[string]any, catalog excelToolCatalog, options ...excelToolOptions) (string, excelToolSpec, error) {
	if native["type"] == "custom_tool_call" {
		return excelResolveNativeCustomTool(native, catalog, options...)
	}
	opts := excelToolOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	name, valid := native["name"].(string)
	if !valid || name == "" || strings.TrimSpace(name) != name {
		return "", excelToolSpec{}, excelToolError("catalog_mismatch")
	}
	namespace, explicit := native["namespace"]
	if explicit {
		value, ok := namespace.(string)
		if !ok || value == "" || strings.TrimSpace(value) != value {
			return "", excelToolSpec{}, excelToolError("catalog_mismatch")
		}
		name = excelQualifiedToolName(name, value)
	}
	if excelTransportName(name) {
		return "", excelToolSpec{}, excelToolError("catalog_mismatch")
	}
	spec, found := catalog[name]
	if !found && !explicit {
		compatible := strings.TrimPrefix(name, "codex_client__")
		if !excelTransportName(compatible) {
			spec, found = catalog[compatible]
			if found {
				name = compatible
			}
		}
		if !found && !strings.Contains(name, ".") && !excelTransportName(compatible) {
			for key, candidate := range catalog {
				if candidate.namespace == "" || candidate.name != compatible {
					continue
				}
				if found {
					return "", excelToolSpec{}, excelToolError("catalog_mismatch")
				}
				name, spec, found = key, candidate, true
			}
		}
	}
	if !found {
		var err error
		spec, err = excelResolveOutputTool(name, "function", catalog, opts)
		if err != nil {
			if _, wrapped := err.(excelUnknownToolWrapperError); wrapped {
				err = excelToolError("catalog_mismatch")
			}
			return "", excelToolSpec{}, err
		}
		if explicit {
			spec.name, _ = native["name"].(string)
			spec.namespace, _ = namespace.(string)
		}
	}
	if native["type"] != "function_call" || spec.kind != "function" {
		return "", excelToolSpec{}, excelToolError("call_type_mismatch")
	}
	if err := opts.validateChoice(name, spec.kind); err != nil {
		return "", excelToolSpec{}, err
	}
	return name, spec, nil
}

// Native custom authorization never substitutes relay aliases or rewrites wire identity.
func excelResolveNativeCustomTool(native map[string]any, catalog excelToolCatalog, options ...excelToolOptions) (string, excelToolSpec, error) {
	opts := excelToolOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	name, ok := native["name"].(string)
	if !ok || name == "" || strings.TrimSpace(name) != name {
		return "", excelToolSpec{}, excelToolError("catalog_mismatch")
	}
	namespace := ""
	if value := native["namespace"]; value != nil {
		var valid bool
		namespace, valid = value.(string)
		if !valid || namespace == "" || strings.TrimSpace(namespace) != namespace {
			return "", excelToolSpec{}, excelToolError("catalog_mismatch")
		}
	}
	key := name
	spec, found := catalog[key]
	if namespace != "" {
		if !found || spec.namespace != namespace {
			key = excelQualifiedToolName(name, namespace)
			spec, found = catalog[key]
		}
		if found && spec.namespace != namespace {
			return "", excelToolSpec{}, excelToolError("catalog_mismatch")
		}
	} else if !found && !strings.Contains(name, ".") {
		for candidate, tool := range catalog {
			if tool.name != name {
				continue
			}
			if found {
				return "", excelToolSpec{}, excelToolError("catalog_mismatch")
			}
			key, spec, found = candidate, tool, true
		}
	}
	if !found {
		var err error
		spec, err = excelResolveOutputTool(key, "custom", catalog, opts)
		if err != nil {
			if _, wrapped := err.(excelUnknownToolWrapperError); wrapped {
				err = excelToolError("catalog_mismatch")
			}
			return "", excelToolSpec{}, err
		}
	}
	if native["type"] != "custom_tool_call" || spec.kind != "custom" {
		return "", excelToolSpec{}, excelToolError("call_type_mismatch")
	}
	if err := opts.validateChoice(key, spec.kind); err != nil {
		return "", excelToolSpec{}, err
	}
	return key, spec, nil
}

func excelValidateNativeCustomIdentity(native map[string]any, requireItemID bool) error {
	callID, ok := native["call_id"].(string)
	if !ok || callID == "" || strings.TrimSpace(callID) != callID {
		return excelToolError("invalid_native_identity")
	}
	if value := native["id"]; value != nil || requireItemID {
		id, ok := value.(string)
		if !ok || id == "" || strings.TrimSpace(id) != id {
			return excelToolError("invalid_native_identity")
		}
	}
	return nil
}

func decodeExcelDirectCall(native map[string]any, catalog excelToolCatalog, options ...excelToolOptions) (map[string]any, error) {
	name, spec, err := excelResolveDirectTool(native, catalog, options...)
	if err != nil {
		return nil, err
	}
	typ := spec.kind
	expected := "function_call"
	field := "arguments"
	if typ == "custom" {
		expected = "custom_tool_call"
		field = "input"
	} else if typ != "function" {
		return nil, excelToolError("call_type_mismatch")
	}
	if native["type"] != expected {
		return nil, excelToolError("call_type_mismatch")
	}
	id, _ := native["id"].(string)
	callID, _ := native["call_id"].(string)
	if callID == "" {
		return nil, excelToolError("invalid_native_identity")
	}
	text, ok := native[field].(string)
	if !ok {
		if field == "input" {
			return nil, excelToolError("custom_input_type")
		}
		return nil, excelToolError("arguments_type")
	}
	if typ == "custom" {
		if err := excelValidateNativeCustomIdentity(native, false); err != nil {
			return nil, err
		}
		return cloneExcelObject(native), nil
	}
	if field == "arguments" {
		var value any
		var opts excelToolOptions
		if len(options) > 0 {
			opts = options[0]
		}
		if opts.dashboardCall(native, name).decodeTool("direct_arguments_json", "/arguments", []byte(text), &value) != nil {
			return nil, excelToolError("arguments_invalid_json")
		}
		arguments, ok := value.(map[string]any)
		if !ok {
			return nil, excelToolError("arguments_object_type")
		}
		if _, declared := catalog[name]; declared && name == "update_plan" && native["name"] == "update_plan" {
			encoded, err := json.Marshal(excelNormalizePlan(arguments))
			if err != nil {
				return nil, err
			}
			text = string(encoded)
		}
	}
	out := map[string]any{"type": expected, "id": id, "call_id": callID, "name": name, "status": "completed", field: text}
	if err := excelApplyCallIdentity(native, out, spec, false, false); err != nil {
		return nil, err
	}
	return out, nil
}
func excelNormalizePlan(arguments map[string]any) map[string]any {
	plan, ok := arguments["plan"].([]any)
	if !ok {
		return arguments
	}
	normalized := make([]any, 0, len(plan))
	for _, raw := range plan {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		var step string
		hasStep := false
		for _, key := range []string{"step", "description", "title"} {
			if value, ok := item[key].(string); ok {
				step = value
				hasStep = true
				break
			}
		}
		status, ok := item["status"].(string)
		if !ok || !hasStep {
			continue
		}
		key := strings.NewReplacer("-", "_", " ", "_").Replace(strings.ToLower(strings.TrimSpace(status)))
		switch key {
		case "pending", "not_started", "todo", "planned", "queued", "blocked":
			status = "pending"
		case "in_progress", "active", "started", "doing", "current":
			status = "in_progress"
		case "completed", "complete", "done", "finished":
			status = "completed"
		}
		normalized = append(normalized, map[string]any{"step": step, "status": status})
	}
	result := map[string]any{"plan": normalized}
	explanation, ok := arguments["explanation"].(string)
	if !ok {
		explanation, _ = arguments["summary"].(string)
	}
	if explanation != "" {
		result["explanation"] = explanation
	}
	return result
}

// excelToolOptions is per-request; schema and parallel permissions never enter global state.
type excelToolOptions struct {
	Protocol      ExcelToolProtocol
	JSONRawFields OpenAIExcelJSONRawFieldsConfig
	RequestNonce  string
	runtime       *excelStreamRuntime
	parallel      bool
	toolsDisabled bool
	// Buffered adapters consume SSE internally; those writes are not public delivery.
	suppressFailedToolRetention bool
	// Messages content_block_stop authorizes execution, so publish tools only
	// after the Excel terminal and whole-batch checks have succeeded.
	deferToolPreviews bool
	schemas           map[string]any
	compiledSchemas   excelCompiledToolSchemas
	declared          []any
	policy            *excelToolPolicy
	history           bool
	jsonRawBindings   map[string]excelJSONRawFieldBinding
	redaction         *excelErrorRedactor
	dashboard         excelDashboardEvidence
	blockUpstreamIDE  bool
}

// restoreExcelEnvelope keeps the response envelope describing the caller's own
// tool catalog. The upstream echoes its internal native tool surface, which is
// neither callable by this client nor small enough to forward.
func (opts excelToolOptions) restoreExcelEnvelope(response map[string]any) {
	if response == nil {
		return
	}
	if _, exists := response["tools"]; !exists {
		return
	}
	response["tools"] = cloneExcelTools(opts.declared)
}

// Restore the request-owned catalog, retaining whether the envelope carried tools.
// Optional delivered-native snapshots preserve trusted custom failure outputs.
// Raw passthrough envelopes never use this boundary.
func (opts excelToolOptions) publicExcelEnvelope(event map[string]any, deliveredNativeCustom ...map[int]map[string]any) map[string]any {
	response, _ := event["response"].(map[string]any)
	_, hadTools := response["tools"]
	public := excelPublicResponseEnvelope(event, true)
	if restored, ok := public["response"].(map[string]any); ok {
		if hadTools {
			restored["tools"] = cloneExcelTools(opts.declared)
		}
		switch public["type"] {
		case "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
			if len(deliveredNativeCustom) == 0 {
				break
			}
			output, _ := restored["output"].([]any)
			for index, value := range output {
				item, _ := value.(map[string]any)
				if item["type"] != "custom_tool_call" {
					continue
				}
				for _, delivered := range deliveredNativeCustom[0] {
					if delivered["type"] == "custom_tool_call" && delivered["id"] == item["id"] && delivered["call_id"] == item["call_id"] {
						// Callers supply only native custom item.done snapshots whose
						// delivery succeeded. The failure envelope stays allowlisted.
						output[index] = cloneExcelObject(delivered)
						break
					}
				}
			}
		}
	}
	return opts.redaction.publicEnvelope(public)
}

func cloneExcelTools(tools []any) []any {
	if len(tools) == 0 {
		return []any{}
	}
	return cloneExcelObject(map[string]any{"tools": tools})["tools"].([]any)
}

type excelPreparedTools struct {
	Protocol         ExcelToolProtocol
	RequestNonce     string
	protocolSelected bool
	policyFrozen     bool
	normalizedDigest [32]byte
	dashboardPrompt  *excelDashboardPrompt
	declarations     []any
	tools            []any
	catalog          excelToolCatalog
	options          excelToolOptions
	jsonRawBindings  map[string]excelJSONRawFieldBinding
}

func prepareExcelTools(raw map[string]any, protocols ...ExcelToolProtocol) (*excelPreparedTools, error) {
	return prepareExcelToolsObserved(raw, excelDashboardEvidence{}, protocols...)
}

func prepareExcelToolsObserved(raw map[string]any, evidence excelDashboardEvidence, protocols ...ExcelToolProtocol) (*excelPreparedTools, error) {
	declarations := map[string]any{"tools": raw["tools"], "input": raw["input"]}
	if err := excelCollectRequestTools(declarations); err != nil {
		evidence.report("tool_declaration", "/tools", declarations, err)
		return nil, err
	}
	tools, ok := declarations["tools"].([]any)
	if declarations["tools"] != nil && !ok {
		err := fmt.Errorf("Excel tools must be an array")
		evidence.issue("tool_declaration", "/tools", declarations["tools"], "array", declarations["tools"], 0, err)
		return nil, err
	}
	callable := make([]any, 0, len(tools))
	for _, value := range tools {
		tool, ok := value.(map[string]any)
		if !ok {
			continue // Match the existing unsupported-tool degradation policy.
		}
		typ, _ := tool["type"].(string)
		switch typ {
		case "function", "custom", "namespace":
			callable = append(callable, value)
		case "":
			if name, _ := tool["name"].(string); name != "" {
				callable = append(callable, value)
			}
		}
	}
	canonical, catalog, err := excelCanonicalTools(callable)
	if err != nil {
		evidence.report("tool_declaration", "/tools", callable, err)
		return nil, err
	}
	compiled, err := compileExcelToolSchemas(canonical, evidence)
	if err != nil {
		return nil, err
	}
	policy, err := newExcelToolPolicy(raw)
	if err != nil {
		evidence.report("tool_choice", "/tool_choice", raw["tool_choice"], err)
		return nil, err
	}
	if err := policy.resolveDeclaredChoice(catalog); err != nil {
		evidence.report("tool_choice", "/tool_choice", raw["tool_choice"], err)
		return nil, err
	}
	opts := excelToolOptions{parallel: policy.parallel, toolsDisabled: policy.choice == "none", policy: policy, schemas: map[string]any{}, compiledSchemas: compiled, declared: cloneExcelTools(tools), dashboard: evidence}
	for _, value := range canonical {
		tool := value.(map[string]any)
		name, _ := tool["name"].(string)
		if schema := tool["parameters"]; schema != nil {
			opts.schemas[name] = schema
		}
	}
	protocol := ExcelToolProtocolRAW
	if len(protocols) > 0 {
		protocol = protocols[0]
	}
	return &excelPreparedTools{Protocol: protocol, declarations: opts.declared, tools: canonical, catalog: catalog, options: opts}, nil
}

// excelJSONNumber compares numeric values exactly, without rounding large IDs
// through float64. Only JSON numeric types are accepted, never numeric strings.
func excelJSONNumber(value any) (*big.Rat, bool) {
	var text string
	switch v := value.(type) {
	case json.Number:
		text = string(v)
	case float64, float32, int, int32, int64, uint, uint32, uint64:
		encoded, err := json.Marshal(v)
		if err != nil {
			return nil, false
		}
		text = string(encoded)
	default:
		return nil, false
	}
	// Bound exponent expansion; callers must fail closed rather than allocate
	// unbounded integers for hostile exponent spellings.
	if len(text) > 4096 {
		return nil, false
	}
	if i := strings.IndexAny(text, "eE"); i >= 0 {
		exponent := new(big.Int)
		if _, ok := exponent.SetString(text[i+1:], 10); !ok || !exponent.IsInt64() || exponent.Int64() > 10000 || exponent.Int64() < -10000 {
			return nil, false
		}
	}
	number, ok := new(big.Rat).SetString(text)
	return number, ok
}

func excelJSONEqual(a, b any) bool {
	if x, ok := excelJSONNumber(a); ok {
		y, ok := excelJSONNumber(b)
		return ok && x.Cmp(y) == 0
	}
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			w, ok := y[k]
			if !ok || !excelJSONEqual(v, w) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i, v := range x {
			if !excelJSONEqual(v, y[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(a, b)
	}
}

// decodeExcelToolMember shares complete-member validation and stable identity between
// streaming delivery and terminal decoding. It never commits replay-cache state.
// Direct native calls ignore envelope; transported calls require the complete member.
func decodeExcelToolMember(native map[string]any, envelope any, catalog excelToolCatalog, opts excelToolOptions, member int, batch bool) (_ map[string]any, resultErr error) {
	var name string
	switch value := envelope.(type) {
	case *excelRawToolEnvelope:
		name = value.name
	case map[string]any:
		name, _ = value["name"].(string)
	}
	evidence := opts.dashboardCall(native, name)
	var reconstructed any
	stage := "tool_selection"
	defer func() {
		if resultErr != nil && stage != "schema_validate" {
			evidence.report(stage, "/arguments", excelDashboardNativePayload(native), resultErr)
		}
		if resultErr != nil || !evidence.preview {
			evidence.snapshot(opts.Protocol, excelDashboardNativePayload(native), reconstructed)
		}
	}()
	if member < 0 {
		return nil, excelToolError("batch_item_type")
	}
	if batch && !opts.parallel {
		return nil, excelToolError("parallel_not_enabled")
	}
	var call map[string]any
	var err error
	if excelSelectedTransportCall(native, opts) {
		if raw, ok := envelope.(*excelRawToolEnvelope); ok && opts.Protocol == ExcelToolProtocolJSONRaw {
			key, _, resolveErr := excelResolveJSONRawTool(raw.name, raw.mode, catalog, opts)
			if resolveErr != nil {
				return nil, resolveErr
			}
			evidence = opts.dashboardCall(native, key)
			resolved := *raw
			resolved.name = key
			resolved.envelope = cloneExcelObject(raw.envelope)
			resolved.envelope["name"] = key
			envelope = &resolved
		}
		call, err = decodeExcelTransportMember(native, envelope, catalog, batch, opts)
	} else {
		if batch {
			return nil, excelToolError("nested_batch_transport")
		}
		call, err = decodeExcelDirectCall(native, catalog, opts)
	}
	if err != nil {
		return nil, err
	}
	name = excelCallQualifiedName(call)
	evidence = opts.dashboardCall(native, name)
	if call["type"] == "custom_tool_call" && !excelSelectedTransportCall(native, opts) {
		if resolved, _, resolveErr := excelResolveNativeCustomTool(native, catalog, opts); resolveErr == nil {
			evidence = opts.dashboardCall(native, resolved)
		}
	}
	reconstructed = excelDashboardNativePayload(call)
	var rebuilt any
	if call["type"] == "function_call" {
		stage = "restored_arguments_json"
		if err := evidence.decodeTool(stage, "/arguments", []byte(call["arguments"].(string)), &rebuilt); err != nil {
			return nil, err
		}
		stage = "schema_validate"
		if err := validateExcelToolArguments(name, rebuilt, opts.compiledSchemas, evidence); err != nil {
			return nil, err
		}
	} else {
		rebuilt = map[string]any{"input": call["input"]}
	}
	// Count the reconstructed JSON, including Go's HTML and line-separator
	// escapes, rather than raw text or the preserved JSON-envelope token spelling.
	stage = "restored_arguments_size"
	encoded, encodeErr := json.Marshal(rebuilt)
	if encodeErr != nil || len(encoded) > excelToolClientMaxBytes {
		evidence.issue(stage, "/arguments", reconstructed, excelToolClientMaxBytes, len(encoded), 0, encodeErr)
		return nil, excelToolError("client_arguments_size_limit")
	}
	return call, nil
}

func decodeExcelToolBatch(native map[string]any, catalog excelToolCatalog, opts excelToolOptions) ([]map[string]any, bool, error) {
	if !excelSelectedTransportCall(native, opts) {
		call, err := decodeExcelToolMember(native, nil, catalog, opts, 0, false)
		if err != nil {
			return nil, false, err
		}
		return []map[string]any{call}, false, nil
	}
	value, err := excelDecodeToolOuter(native, opts)
	if err != nil {
		evidence := opts.dashboardTransportCall(native)
		evidence.report("tool_transport", "/arguments", excelDashboardNativePayload(native), err)
		evidence.snapshot(opts.Protocol, excelDashboardNativePayload(native), nil)
		return nil, false, err
	}
	call, err := decodeExcelToolMember(native, value, catalog, opts, 0, false)
	if err != nil {
		return nil, false, err
	}
	return []map[string]any{call}, false, nil
}

// Cache writes are validated as a unit, including collisions with live identities.
func (cache *excelReplayCache) putBatch(scope string, records map[string]map[string]any) error {
	finish, err := cache.beginBatch(scope, records)
	if err != nil {
		return err
	}
	finish(true)
	return nil
}

// Pending records reserve identities without exposing new replay state. A new
// reservation consumes no committed capacity; an existing committed record stays
// at its LRU position and remains subject to ordinary eviction while reserved.
// Completion refreshes recency. Rollback only restores a still-resident previous
// record and never reverses another request's legitimate eviction decisions.
func (cache *excelReplayCache) beginBatch(scope string, records map[string]map[string]any) (func(bool), error) {
	cache.Lock()
	defer cache.Unlock()
	if len(records) > cache.capacity {
		return nil, fmt.Errorf("Excel tool batch exceeds replay capacity")
	}
	now := time.Now()
	for id, record := range records {
		if old := cache.entries[scope+":"+id]; old != nil {
			entry := old.Value.(excelReplayEntry)
			if entry.pending {
				return nil, fmt.Errorf("Excel replay identity is being committed")
			}
			if now.Before(entry.expires) && !reflect.DeepEqual(entry.native, cloneExcelObject(record)) {
				return nil, fmt.Errorf("Excel conflicting replay identity")
			}
		}
	}
	owned := map[string]*list.Element{}
	for id, record := range records {
		key := scope + ":" + id
		element := cache.entries[key]
		entry := excelReplayEntry{key: key, native: cloneExcelObject(record), expires: now.Add(cache.ttl), pending: true}
		if element != nil {
			previous := element.Value.(excelReplayEntry)
			entry.previous = &previous
			element.Value = entry // Reserving an identity is not an LRU access.
		} else {
			element = cache.lru.PushFront(entry)
			cache.entries[key] = element
		}
		owned[key] = element
	}
	var once sync.Once
	return func(success bool) {
		once.Do(func() {
			cache.Lock()
			defer cache.Unlock()
			for key, element := range owned {
				if cache.entries[key] != element {
					continue
				}
				entry := element.Value.(excelReplayEntry)
				if success {
					entry.pending = false
					entry.previous = nil
					element.Value = entry
					cache.lru.MoveToFront(element)
					continue
				}
				if entry.previous != nil {
					element.Value = *entry.previous // Preserve its committed recency.
				} else {
					cache.lru.Remove(element)
					delete(cache.entries, key)
				}
			}
			cache.pruneLocked()
		})
	}, nil
}
func (cache *excelReplayCache) pruneLocked() {
	committed := 0
	for element := cache.lru.Front(); element != nil; element = element.Next() {
		entry := element.Value.(excelReplayEntry)
		if !entry.pending || entry.previous != nil {
			committed++
		}
	}
	for element := cache.lru.Back(); element != nil && committed > cache.capacity; {
		previous := element.Prev()
		entry := element.Value.(excelReplayEntry)
		if !entry.pending {
			delete(cache.entries, entry.key)
			cache.lru.Remove(element)
			committed--
		} else if entry.previous != nil {
			// Evict the committed view without stealing the reservation. Its
			// owner may still commit, but rollback must not resurrect this view.
			entry.previous = nil
			element.Value = entry
			committed--
		}
		element = previous
	}
}

// Only these output items are passive; unknown upstream tools fail closed.
func excelToolOutput(item map[string]any) bool {
	if item == nil {
		return false
	}
	switch item["type"] {
	case "message", "reasoning", "output_text", "text", "refusal":
		return false
	default:
		return true
	}
}

func excelToolsDisabled(raw map[string]any) bool {
	choice := raw["tool_choice"]
	if object, ok := choice.(map[string]any); ok {
		choice = object["type"]
	}
	text, _ := choice.(string)
	return strings.EqualFold(strings.TrimSpace(text), "none")
}

func excelToolOutputAllowed(item map[string]any, catalog excelToolCatalog, opts excelToolOptions) bool {
	if !excelToolOutput(item) {
		return true
	}
	if opts.toolsDisabled {
		return false
	}
	// Native search is upstream-executed; same-named client calls still need authorization.
	if item["type"] == "web_search_call" {
		return opts.validateChoice("web_search", "web_search_call") == nil
	}
	if item["type"] != "function_call" && item["type"] != "custom_tool_call" {
		return false
	}
	if item["type"] == "custom_tool_call" {
		_, _, err := excelResolveNativeCustomTool(item, catalog, opts)
		return err == nil
	}
	if namespace, exists := item["namespace"]; exists {
		text, valid := namespace.(string)
		if !valid || text == "" || strings.TrimSpace(text) != text {
			return false
		}
	}
	if excelTransportName(excelCallQualifiedName(item)) {
		return true // The existing parser validates each enclosed member.
	}
	_, _, err := excelResolveDirectTool(item, catalog, opts)
	return err == nil
}

// Tool-specific events must not bypass item authorization by arriving first.
func excelToolEvent(typ string) bool {
	if !strings.HasPrefix(typ, "response.") {
		return false
	}
	for _, prefix := range []string{"response.output_text.", "response.text.", "response.refusal.", "response.reasoning.", "response.reasoning_", "response.content_part."} {
		if strings.HasPrefix(typ, prefix) {
			return false
		}
	}
	switch typ {
	case "response.created", "response.in_progress", "response.completed", "response.failed", "response.incomplete", "response.cancelled", "response.queued", "response.usage", "response.output_item.added", "response.output_item.done":
		return false
	}
	return !excelOrdinaryExtensionEvent(typ)
}

// prepareExcelOutput performs no cache mutation and publishes no executable items.
func prepareExcelOutput(output []any, catalog excelToolCatalog, opts excelToolOptions) ([]any, map[string]map[string]any, []int, error) {
	out := make([]any, 0, len(output))
	records := map[string]map[string]any{}
	offsets := make([]int, len(output))
	ids, callIDs := map[string]bool{}, map[string]bool{}
	nativeCount := 0
	for i, raw := range output {
		offsets[i] = len(out)
		item, ok := raw.(map[string]any)
		if !ok {
			return nil, nil, nil, fmt.Errorf("invalid Excel output item")
		}
		if !excelToolOutputAllowed(item, catalog, opts) {
			err := fmt.Errorf("Excel returned an unauthorized tool output")
			evidence := opts.dashboardCall(item, "")
			evidence.report("tool_permission", "", item, err)
			evidence.snapshot(opts.Protocol, excelDashboardNativePayload(item), nil)
			return nil, nil, nil, err
		}
		id, _ := item["id"].(string)
		if id != "" {
			if ids[id] {
				return nil, nil, nil, fmt.Errorf("duplicate Excel item identity")
			}
			ids[id] = true
		}
		if excelToolOutput(item) {
			nativeCount++
			if nativeCount > 1 && !opts.parallel {
				err := excelToolError("multiple_calls")
				opts.dashboardCall(item, "").issue("tool_parallel", "", item, 1, nativeCount, 0, err)
				return nil, nil, nil, err
			}
		}
		if item["type"] != "function_call" && item["type"] != "custom_tool_call" {
			out = append(out, item)
			if item["type"] == "reasoning" {
				if enc, _ := item["encrypted_content"].(string); enc != "" {
					records["reasoning:"+excelDigest(enc)] = item
				}
			}
			continue
		}
		if status := item["status"]; status != "completed" && (item["type"] != "custom_tool_call" || status != nil) {
			err := excelToolError("incomplete_tool_call")
			opts.dashboardCall(item, "").issue("tool_status", "/status", item, "completed", status, 0, err)
			return nil, nil, nil, err
		}
		nativeID, _ := item["call_id"].(string)
		if callIDs[nativeID] {
			return nil, nil, nil, excelToolError("duplicate_call_identity")
		}
		callIDs[nativeID] = true
		calls, batch, err := decodeExcelToolBatch(item, catalog, opts)
		if err != nil {
			return nil, nil, nil, err
		}
		children := make([]any, 0, len(calls))
		for _, call := range calls {
			children = append(children, call["call_id"])
		}
		for _, call := range calls {
			childID := call["call_id"].(string)
			clientID, _ := call["id"].(string)
			if clientID != "" {
				if ids[clientID] && (batch || clientID != id) {
					return nil, nil, nil, excelToolError("duplicate_call_identity")
				}
				ids[clientID] = true
			}
			if batch {
				if callIDs[childID] {
					return nil, nil, nil, excelToolError("duplicate_call_identity")
				}
				callIDs[childID] = true
			}
			records[childID] = map[string]any{"native": item, "client": call, "children": children, "batch": batch}
			if item["type"] == "custom_tool_call" {
				key, _, _ := excelResolveNativeCustomTool(item, catalog, opts)
				records[childID]["tool_key"] = key
			}
			out = append(out, call)
		}
	}
	if err := opts.validateBatch(out); err != nil {
		opts.dashboard.report("tool_choice", "/output", out, err)
		return nil, nil, nil, err
	}
	return out, records, offsets, nil
}

type excelReplayEntry struct {
	key      string
	native   map[string]any
	expires  time.Time
	pending  bool
	previous *excelReplayEntry
}
type excelReplayCache struct {
	sync.Mutex
	entries  map[string]*list.Element
	lru      *list.List
	capacity int
	ttl      time.Duration
}

func newExcelReplayCache(capacity int, ttl time.Duration) *excelReplayCache {
	return &excelReplayCache{entries: make(map[string]*list.Element), lru: list.New(), capacity: capacity, ttl: ttl}
}

var excelToolReplay = newExcelReplayCache(4096, 30*time.Minute)

func (cache *excelReplayCache) put(scope, id string, native map[string]any) {
	cache.Lock()
	defer cache.Unlock()
	key := scope + ":" + id
	if old := cache.entries[key]; old != nil {
		cache.lru.Remove(old)
	}
	cache.entries[key] = cache.lru.PushFront(excelReplayEntry{key: key, native: cloneExcelObject(native), expires: time.Now().Add(cache.ttl)})
	cache.pruneLocked()
}
func (cache *excelReplayCache) get(scope, id string) (map[string]any, bool) {
	cache.Lock()
	defer cache.Unlock()
	key := scope + ":" + id
	e := cache.entries[key]
	if e == nil {
		return nil, false
	}
	entry := e.Value.(excelReplayEntry)
	if entry.pending {
		if entry.previous == nil || time.Now().After(entry.previous.expires) {
			return nil, false
		}
		cache.lru.MoveToFront(e)
		return cloneExcelObject(entry.previous.native), true
	}
	if time.Now().After(entry.expires) {
		delete(cache.entries, key)
		cache.lru.Remove(e)
		return nil, false
	}
	cache.lru.MoveToFront(e)
	return cloneExcelObject(entry.native), true
}

// excelFunctionOutputItemID identifies the result item, not the native call.
// Deriving it from the restored call ID keeps repeated replay representations stable.
func excelFunctionOutputItemID(callID string) string {
	if len(callID) <= 61 {
		return "fc_" + callID
	}
	return "fc_" + excelDigest(callID)[:61]
}

// Preserve the established results JSON for text-only batches. Multimodal
// results use the Responses output content array already accepted for a single
// tool. The manifest retains every text part and replaces each media part with
// a content-part reference; the actual media appears exactly once, preceded by
// its child identity and original part offset. No synthetic user turn is added.
func excelBatchReplayOutput(ordered []any) (any, error) {
	manifest := make([]any, 0, len(ordered))
	var media []any
	for _, raw := range ordered {
		result := cloneExcelObject(raw.(map[string]any))
		value := result["output"]
		// MCP results may be JSON text wrapping a content array. Decode only
		// this explicit shape, and retain the original text if no media is lifted.
		if text, ok := value.(string); ok {
			var wrapped map[string]any
			if decodeExcelToolJSON([]byte(text), &wrapped) == nil {
				if _, ok := wrapped["content"].([]any); ok {
					value = wrapped
				}
			}
		}
		before := len(media)
		converted, err := excelLiftBatchMedia(value, result["call_id"], nil, &media)
		if err != nil {
			return nil, err
		}
		if len(media) != before {
			result["output"] = converted
		}
		manifest = append(manifest, result)
	}
	encoded, err := json.Marshal(map[string]any{"results": manifest})
	if err != nil {
		return nil, err
	}
	if len(media) == 0 {
		return string(encoded), nil
	}
	return append([]any{map[string]any{"type": "input_text", "text": string(encoded)}}, media...), nil
}

func excelLiftBatchMedia(value any, callID any, path []any, media *[]any) (any, error) {
	switch item := value.(type) {
	case []any:
		for i, part := range item {
			converted, err := excelLiftBatchMedia(part, callID, excelJSONPath(path, i), media)
			if err != nil {
				return nil, err
			}
			item[i] = converted
		}
	case map[string]any:
		part := item
		if item["type"] == "image" {
			mime, _ := item["mimeType"].(string)
			data, _ := item["data"].(string)
			if strings.HasPrefix(mime, "image/") && data != "" {
				part = map[string]any{"type": "input_image", "image_url": "data:" + mime + ";base64," + data}
			}
		}
		if part["type"] == "input_image" || part["type"] == "input_file" {
			marker, err := json.Marshal(map[string]any{"call_id": callID, "output_path": path})
			if err != nil {
				return nil, err
			}
			*media = append(*media, map[string]any{"type": "input_text", "text": string(marker)}, part)
			return map[string]any{"type": part["type"], "content_part": len(*media)}, nil
		}
		// Traverse recognized content wrappers, not arbitrary user result objects.
		if content, ok := item["content"].([]any); ok {
			converted, err := excelLiftBatchMedia(content, callID, excelJSONPath(path, "content"), media)
			if err != nil {
				return nil, err
			}
			item["content"] = converted
		}
	}
	return value, nil
}

// Compare operations independently of native/client identities. Function JSON is
// semantic; custom input remains byte-exact. This helper never writes replay.
func excelToolOperationEqual(a, b map[string]any) bool {
	if !excelNativeIdentityEqual(a["type"], b["type"]) || excelCallQualifiedName(a) != excelCallQualifiedName(b) {
		return false
	}
	if a["type"] == "custom_tool_call" {
		x, xok := a["input"].(string)
		y, yok := b["input"].(string)
		return xok && yok && x == y
	}
	if a["type"] != "function_call" {
		return false
	}
	x, xok := a["arguments"].(string)
	y, yok := b["arguments"].(string)
	if !xok || !yok {
		return false
	}
	var left, right any
	return decodeExcelToolJSON([]byte(x), &left) == nil && decodeExcelToolJSON([]byte(y), &right) == nil && excelJSONEqual(left, right)
}

var excelBridgeHistoryID = regexp.MustCompile(`^call_bridge_v(?:1_([nt])|2_([cfmr]))_[0-9a-f]{32}$`)

func excelRestoreNativeHistoryPlan(arguments map[string]any) (string, error) {
	plan, ok := arguments["plan"].([]any)
	if !ok {
		return "", fmt.Errorf("invalid Excel native plan history")
	}
	nativePlan := make([]any, 0, len(plan))
	for i, value := range plan {
		step, ok := value.(map[string]any)
		if !ok {
			return "", fmt.Errorf("invalid Excel native plan history")
		}
		description, valid := step["step"].(string)
		if !valid {
			description, valid = step["description"].(string)
		}
		if _, ok := step["status"].(string); !ok || !valid {
			return "", fmt.Errorf("invalid Excel native plan history")
		}
		projected := map[string]any{"id": fmt.Sprintf("step%d", i+1), "result": ""}
		for key, value := range step {
			if key != "step" {
				projected[key] = value
			}
		}
		projected["description"] = description
		nativePlan = append(nativePlan, projected)
	}
	native := cloneExcelObject(arguments)
	delete(native, "explanation")
	summary, _ := arguments["explanation"].(string)
	if summary == "" {
		summary, _ = arguments["summary"].(string)
	}
	if summary == "" {
		summary = "Update task plan"
	}
	native["plan"], native["summary"] = nativePlan, summary
	encoded, err := json.Marshal(native)
	return string(encoded), err
}

func excelRebuildHistoryCallPrepared(item map[string]any, scope string, prepared *excelPreparedTools, catalogs ...excelToolCatalog) (map[string]any, map[string]any, string, error) {
	if item["type"] != "function_call" && item["type"] != "custom_tool_call" {
		return nil, nil, "", fmt.Errorf("invalid Excel history call type")
	}
	id, _ := item["call_id"].(string)
	name, _ := item["name"].(string)
	namespace, validNamespace := item["namespace"].(string)
	if value, exists := item["namespace"]; exists && !(value == nil && item["type"] == "custom_tool_call") && (value == nil || !validNamespace || namespace != strings.TrimSpace(namespace)) {
		return nil, nil, "", fmt.Errorf("invalid Excel history namespace")
	}
	if id == "" || strings.TrimSpace(id) != id || name == "" || strings.TrimSpace(name) != name {
		return nil, nil, "", fmt.Errorf("invalid Excel history call identity")
	}
	if status, exists := item["status"]; exists && status != "completed" && !(item["type"] == "custom_tool_call" && status == nil) {
		return nil, nil, "", fmt.Errorf("incomplete Excel history call")
	}
	var catalog excelToolCatalog
	if len(catalogs) > 0 {
		catalog = catalogs[0]
	}
	key := excelQualifiedToolName(name, namespace)
	if item["type"] == "custom_tool_call" {
		if resolved, _, err := excelResolveNativeCustomTool(item, catalog); err == nil {
			key = resolved
		} else if namespace != "" && strings.HasPrefix(name, namespace+".") {
			key = name
		}
	} else if _, exact := catalog[key]; !exact {
		compatible := excelQualifiedToolName(strings.TrimPrefix(name, "codex_client__"), namespace)
		if _, declared := catalog[compatible]; declared {
			key = compatible
		}
	}
	envelope := map[string]any{"name": key}
	client := map[string]any{"type": item["type"], "name": name, "call_id": id}
	if namespace != "" {
		client["namespace"] = namespace
	}
	var arguments map[string]any
	if item["type"] == "function_call" {
		payload := item["arguments"]
		if text, ok := payload.(string); ok {
			if err := prepared.options.dashboardCall(item, key).decodeTool("history_arguments_json", "/arguments", []byte(text), &payload); err != nil {
				return nil, nil, "", err
			}
		}
		var ok bool
		arguments, ok = payload.(map[string]any)
		if !ok || arguments == nil {
			return nil, nil, "", fmt.Errorf("invalid Excel history arguments")
		}
		encoded, err := json.Marshal(arguments)
		if err != nil {
			return nil, nil, "", err
		}
		client["arguments"], envelope["arguments"] = string(encoded), arguments
	} else {
		input, ok := item["input"].(string)
		if !ok {
			return nil, nil, "", fmt.Errorf("invalid Excel custom history input")
		}
		client = cloneExcelObject(item)
		client["input"], envelope["input"] = input, input
	}
	if item["type"] == "function_call" && excelTransportName(key) {
		return nil, nil, "", fmt.Errorf("invalid Excel history client tool identity")
	}
	kind, payload := "function", envelope["arguments"]
	if item["type"] == "custom_tool_call" {
		kind, payload = "custom", envelope["input"]
	}
	// Scope-local cache evidence has priority over portable source markers.
	if _, exists := excelToolReplay.get(scope, id); !exists {
		if marked := excelBridgeHistoryID.FindStringSubmatch(id); marked != nil {
			mode := marked[1]
			if mode == "" {
				mode = marked[2]
			}
			if mode == "n" || mode == "t" {
				if key != "update_plan" || mode == "n" && kind != "function" {
					return nil, nil, "", fmt.Errorf("invalid Excel history origin")
				}
			} else if mode == "c" && kind != "custom" || mode != "c" && kind != "function" {
				return nil, nil, "", fmt.Errorf("invalid Excel history origin")
			}
			if mode == "n" {
				encoded, err := excelRestoreNativeHistoryPlan(arguments)
				if err != nil {
					return nil, nil, "", err
				}
				native := map[string]any{"type": "function_call", "name": "update_plan", "call_id": id, "id": excelFunctionOutputItemID(id), "status": "completed", "arguments": encoded}
				return native, client, "bridge_native", nil
			}
		}
	}
	encoded, err := excelEncodeToolOuterPrepared(prepared, excelHistoryNonce(id), key, kind, payload)
	if err != nil {
		return nil, nil, "", err
	}
	native := map[string]any{"type": "function_call", "name": "run_officejs", "call_id": id, "id": excelFunctionOutputItemID(id), "status": "completed", "arguments": encoded}
	return native, client, "visible", nil
}

func replayExcelInputPrepared(items []any, scope string, prepared *excelPreparedTools, catalogs ...excelToolCatalog) ([]any, error) {
	// Visible history is self-contained. Never consult another scope for opaque state.
	records := map[string]map[string]any{}
	allCalls := map[string]bool{}
	for _, value := range items {
		if item, ok := value.(map[string]any); ok && (item["type"] == "function_call" || item["type"] == "custom_tool_call") {
			id, _ := item["call_id"].(string)
			allCalls[id] = true
		}
	}
	clean := make([]any, 0, len(items))
	outputs := map[string]map[string]any{}
	for _, value := range items {
		item, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Excel input item must be an object")
		}
		item = cloneExcelObject(item)
		delete(item, "internal_chat_message_metadata_passthrough")
		typ, _ := item["type"].(string)
		id, _ := item["call_id"].(string)
		if typ == "function_call" || typ == "custom_tool_call" {
			native, client, origin, err := excelRebuildHistoryCallPrepared(item, scope, prepared, catalogs...)
			if err != nil {
				prepared.options.dashboardCall(item, "").report("tool_history_call", "", item, err)
				return nil, err
			}
			if previous := records[id]; previous != nil {
				if !excelJSONEqual(previous["client"], client) {
					return nil, fmt.Errorf("Excel conflicting duplicate tool call")
				}
				continue
			}
			records[id] = map[string]any{"native": native, "client": client, "origin": origin}
			if cached, exists := excelToolReplay.get(scope, id); exists && excelReplayNativePlan(cached, client) {
				records[id]["native_plan"] = true
			}
			item = client
		} else if typ == "function_call_output" || typ == "custom_tool_call_output" {
			if id == "" || (allCalls[id] && records[id] == nil) {
				return nil, fmt.Errorf("orphan Excel tool history output")
			}
			output, exists := item["output"]
			if !exists {
				return nil, fmt.Errorf("Excel tool result has no output")
			}
			switch output.(type) {
			case string, []any:
			default:
				return nil, fmt.Errorf("invalid Excel tool history output")
			}
			itemID, hasItemID := item["id"]
			failed := item["_excel_tool_result_error"] == true || item["is_error"] == true
			item = map[string]any{"type": typ, "call_id": id, "output": output}
			if failed {
				item["_excel_tool_result_error"] = true
			}
			if previous := outputs[id]; previous != nil {
				if !excelJSONEqual(previous, item) {
					return nil, fmt.Errorf("Excel conflicting duplicate tool result")
				}
				continue
			}
			outputs[id] = item
			item = cloneExcelObject(item)
			if hasItemID {
				item["id"] = itemID
			}
		}
		clean = append(clean, item)
	}
	for id, record := range records {
		if record["origin"] == "bridge_native" && outputs[id] == nil {
			return nil, fmt.Errorf("incomplete Excel native history")
		}
	}
	return replayExcelRecords(clean, scope, records, prepared)
}

func excelReplayNativePlan(record, client map[string]any) bool {
	native, _ := record["native"].(map[string]any)
	recorded, _ := record["client"].(map[string]any)
	return native["type"] == "function_call" && excelCallQualifiedName(native) == "update_plan" && recorded != nil && excelToolOperationEqual(client, recorded)
}

func excelHasCustomToolResultID(value any) bool {
	id, ok := value.(string)
	return ok && len(id) > len("ctco_") && strings.HasPrefix(id, "ctco_")
}

func replayExcelRecords(items []any, scope string, records map[string]map[string]any, prepared *excelPreparedTools) ([]any, error) {
	// Snapshot scope-local records and validate all outputs before replay.
	results := map[string]map[string]any{}
	groups := map[string]map[string]any{}
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Excel input item must be an object")
		}
		typ, _ := item["type"].(string)
		if typ != "function_call" && typ != "custom_tool_call" && typ != "function_call_output" && typ != "custom_tool_call_output" {
			continue
		}
		id, _ := item["call_id"].(string)
		record, exists := records[id]
		if !exists {
			var ok bool
			record, ok = excelToolReplay.get(scope, id)
			if !ok {
				return nil, fmt.Errorf("Excel tool replay identity missing or expired; rebuild context")
			}
			client, ok := record["client"].(map[string]any)
			if !ok {
				return nil, fmt.Errorf("Excel replay call semantics missing; rebuild context")
			}
			native, rebuilt, _, err := excelRebuildHistoryCallPrepared(client, scope, prepared, prepared.catalog)
			if err != nil {
				return nil, err
			}
			if key, ok := record["tool_key"].(string); ok && key != "" && client["type"] == "custom_tool_call" {
				encoded, err := excelEncodeToolOuterPrepared(prepared, excelHistoryNonce(id), key, "custom", client["input"])
				if err != nil {
					return nil, err
				}
				native["arguments"] = encoded
			}
			original := record
			record = map[string]any{"native": native, "client": rebuilt}
			if excelReplayNativePlan(original, rebuilt) {
				record["native_plan"] = true
			}
			// Preserve cache transaction completeness independently of this
			// request's one-client-call wire representation.
			if original["batch"] == true {
				record["replay_group"] = original
			}
			records[id] = record
		}
		native, wrapped := record["native"].(map[string]any)
		if wrapped {
			client, _ := record["client"].(map[string]any)
			expected, _ := client["type"].(string)
			if strings.HasSuffix(typ, "_output") {
				expected += "_output"
			}
			if typ != expected {
				return nil, fmt.Errorf("Excel replay tool type mismatch")
			}
			if !strings.HasSuffix(typ, "_output") {
				for _, key := range []string{"name", "namespace", "arguments", "input"} {
					if !reflect.DeepEqual(item[key], client[key]) {
						return nil, fmt.Errorf("Excel replay call content mismatch")
					}
				}
				if value, exists := item["id"]; exists && !excelNativeIdentityEqual(value, client["id"]) {
					return nil, fmt.Errorf("Excel replay item identity mismatch")
				}
			}
			if record["batch"] == true {
				groups[native["call_id"].(string)] = record
			}
			if group, ok := record["replay_group"].(map[string]any); ok {
				groupNative, _ := group["native"].(map[string]any)
				groups[groupNative["call_id"].(string)] = group
			}
		}
		if strings.HasSuffix(typ, "_output") {
			if _, exists := item["output"]; !exists {
				return nil, fmt.Errorf("Excel tool result has no output")
			}
			if old, exists := results[id]; exists && !reflect.DeepEqual(old, item) {
				return nil, fmt.Errorf("Excel conflicting duplicate tool result")
			}
			results[id] = item
		}
	}
	for _, group := range groups {
		children, _ := group["children"].([]any)
		for _, child := range children {
			if explicit := records[child.(string)]; explicit != nil && explicit["origin"] != nil {
				return nil, fmt.Errorf("Excel mixed legacy batch requires complete visible calls")
			}
			if results[child.(string)] == nil {
				return nil, fmt.Errorf("Excel incomplete transport batch")
			}
		}
	}
	out := make([]any, 0, len(items))
	emitted := map[string]bool{}
	emittedResults := map[string]bool{}
	seenResults := map[string]bool{}
	remaining := map[string]int{}
	for id, group := range groups {
		children, _ := group["children"].([]any)
		remaining[id] = len(children)
	}
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Excel input item must be an object")
		}
		item = cloneExcelObject(item)
		typ, _ := item["type"].(string)
		switch typ {
		case "item_reference":
			continue
		case "reasoning":
			encrypted, _ := item["encrypted_content"].(string)
			if encrypted == "" {
				continue
			}
			// Explicit encrypted history is portable; the upstream validates its ciphertext.
			item = map[string]any{"type": "reasoning", "summary": []any{}, "encrypted_content": encrypted}
		case "function_call", "custom_tool_call", "function_call_output", "custom_tool_call_output":
			callID, _ := item["call_id"].(string)
			record := records[callID]
			native, wrapped := record["native"].(map[string]any)
			if !wrapped {
				native = record
			}
			nativeID, _ := native["call_id"].(string)
			if !emitted[nativeID] {
				out = append(out, cloneExcelObject(native))
				emitted[nativeID] = true
			}
			if typ == "function_call" || typ == "custom_tool_call" {
				continue
			}
			if emittedResults[nativeID] {
				continue
			}
			if record["batch"] == true {
				if !seenResults[callID] {
					seenResults[callID] = true
					remaining[nativeID]--
				}
				if remaining[nativeID] != 0 {
					continue
				}
				children, _ := record["children"].([]any)
				ordered := make([]any, 0, len(children))
				for _, child := range children {
					id := child.(string)
					ordered = append(ordered, map[string]any{"call_id": id, "output": results[id]["output"]})
				}
				output, err := excelBatchReplayOutput(ordered)
				if err != nil {
					return nil, err
				}
				item = map[string]any{"output": output}
			}
			emittedResults[nativeID] = true
			item["type"] = "function_call_output"
			// A paired client result keeps its custom wire type when its ID
			// identifies a custom output. Aggregated results carry no item ID.
			if native["type"] == "custom_tool_call" || typ == "custom_tool_call_output" && excelHasCustomToolResultID(item["id"]) {
				item["type"] = "custom_tool_call_output"
			}
			item["call_id"] = nativeID
			knownNativePlan := native["type"] == "function_call" && excelCallQualifiedName(native) == "update_plan" || record["native_plan"] == true
			if text, ok := item["output"].(string); ok && text == "Plan updated" && knownNativePlan && item["_excel_tool_result_error"] != true {
				item["output"] = `{"status":"ok"}`
			}
			if item["_excel_tool_result_error"] == true {
				// Responses has no portable is_error field: carry failure explicitly
				// in the result data while retaining the caller's original content.
				encoded, err := json.Marshal(map[string]any{"is_error": true, "output": item["output"]})
				if err != nil {
					return nil, err
				}
				item["output"] = string(encoded)
			}
			delete(item, "_excel_tool_result_error")
			delete(item, "is_error")
		}
		if item["type"] == nil && item["role"] != nil {
			item["type"] = "message"
		}
		if item["type"] == "message" {
			if text, ok := item["content"].(string); ok {
				contentType := "input_text"
				if item["role"] == "assistant" {
					contentType = "output_text"
				}
				item["content"] = []any{map[string]any{"type": contentType, "text": text}}
			}
		}
		out = append(out, item)
	}
	return out, nil
}
