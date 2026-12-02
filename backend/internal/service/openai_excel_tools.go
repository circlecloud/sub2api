package service

import (
	"container/list"
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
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

func cloneExcelTools(tools []any) []any {
	if len(tools) == 0 {
		return []any{}
	}
	return cloneExcelObject(map[string]any{"tools": tools})["tools"].([]any)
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
