package service

import (
	"fmt"
	"sort"
	"strings"
)

// Hidden rounds and public streams share the selected codec and preview owner.
// This observer adds stage evidence while leaving native tools and text private.
type excelSelectedToolObserver struct {
	previews        *excelToolPreviews
	customEvents    map[int][]map[string]any
	opts            excelToolOptions
	items           map[int]*excelHiddenItem
	identities      map[int]*excelHiddenItem
	unassociated    map[int]bool
	unassociatedIDs map[string]bool
	deltas          map[int]bool
	argumentsDone   map[int]string
	finished        map[int]bool
	targets         []int
	mapped          map[int]int
	announced       map[int]bool
	sent            map[int]int
	lifecycle       []map[string]any
	fixedResponse   map[string]any
	lifecycleSent   bool
	err             error
}

func newExcelSelectedToolObserver(catalog excelToolCatalog, opts excelToolOptions, targets []int, fixedResponse map[string]any) *excelSelectedToolObserver {
	return &excelSelectedToolObserver{previews: newExcelToolPreviews(catalog, opts), customEvents: map[int][]map[string]any{}, opts: opts, items: map[int]*excelHiddenItem{}, identities: map[int]*excelHiddenItem{}, unassociated: map[int]bool{}, unassociatedIDs: map[string]bool{}, deltas: map[int]bool{}, argumentsDone: map[int]string{}, finished: map[int]bool{}, targets: targets, mapped: map[int]int{}, announced: map[int]bool{}, sent: map[int]int{}, fixedResponse: fixedResponse}
}

func (o *excelSelectedToolObserver) target(index int) error {
	if _, exists := o.mapped[index]; exists {
		return nil
	}
	if o.targets == nil {
		o.mapped[index] = index
		return nil
	}
	ordinal := 0
	for source := 0; source <= index; source++ {
		hint := o.identities[source]
		if hint == nil {
			return nil
		}
		typ, _ := hint.added["type"].(string)
		if typ == "" {
			return nil
		}
		if typ != "function_call" && typ != "custom_tool_call" {
			continue
		}
		name, _ := hint.added["name"].(string)
		if name == "" {
			return nil
		}
		if source == index {
			if ordinal >= len(o.targets) {
				return excelProtocolRepairFailure("count")
			}
			o.mapped[index] = o.targets[ordinal]
			return nil
		}
		ordinal++
	}
	return nil
}

func excelSelectedPreviewResponse(response map[string]any, opts excelToolOptions) map[string]any {
	preview := make(map[string]any, len(response))
	for key, value := range response {
		switch key {
		case "output", "usage", "error", "incomplete_details":
			continue
		}
		preview[key] = value
	}
	preview["status"], preview["output"] = "in_progress", []any{}
	opts.restoreExcelEnvelope(preview)
	return preview
}

func (o *excelSelectedToolObserver) rememberIdentity(index int, item map[string]any) {
	identity := map[string]any{}
	for _, key := range []string{"id", "call_id", "name", "namespace", "type"} {
		if value, exists := item[key]; exists {
			identity[key] = value
		}
	}
	o.identities[index] = &excelHiddenItem{added: identity}
}

func (o *excelSelectedToolObserver) observe(event map[string]any) ([]map[string]any, error) {
	if o.err != nil {
		return nil, o.err
	}
	_, err := o.observeEvent(event)
	events, prefixErr := o.prefixEvents()
	if err == nil {
		err = prefixErr
	}
	if err != nil {
		o.err = err
	}
	return events, err
}

func (o *excelSelectedToolObserver) observeEvent(event map[string]any) ([]map[string]any, error) {
	typ, _ := event["type"].(string)
	if typ == "response.created" || typ == "response.in_progress" {
		if response, ok := event["response"].(map[string]any); ok {
			if output, ok := response["output"].([]any); ok {
				if len(output) > excelHiddenMaxItems {
					return nil, fmt.Errorf("Excel hidden output item limit exceeded")
				}
				for index, value := range output {
					if item, ok := value.(map[string]any); ok {
						o.rememberIdentity(index, item)
					}
				}
			}
		}
		if response, ok := event["response"].(map[string]any); ok && o.fixedResponse == nil {
			response = excelSelectedPreviewResponse(response, o.opts)
			event := map[string]any{"type": typ, "response": response}
			replaced := false
			for index, prior := range o.lifecycle {
				if prior["type"] == typ {
					o.lifecycle[index] = event
					replaced = true
					break
				}
			}
			if !replaced {
				o.lifecycle = append(o.lifecycle, event)
			}
		}
		return nil, nil
	}
	if typ == "response.completed" {
		response, _ := event["response"].(map[string]any)
		output, _ := response["output"].([]any)
		if len(output) > excelHiddenMaxItems {
			return nil, fmt.Errorf("Excel hidden output item limit exceeded")
		}
		for index, value := range output {
			if item, ok := value.(map[string]any); ok {
				o.rememberIdentity(index, item)
			}
		}
		if err := o.previews.validateNativeCustomTerminal(output); err != nil {
			return nil, err
		}
		for index, value := range output {
			item, _ := value.(map[string]any)
			if item["type"] == "custom_tool_call" {
				id, _ := item["id"].(string)
				if o.unassociated[index] || o.unassociatedIDs[id] {
					return nil, excelToolError("incomplete_tool_call")
				}
			}
		}
		for index, state := range o.items {
			if !excelSelectedTransportCall(state.added, o.opts) {
				continue
			}
			if _, done := o.argumentsDone[index]; !done || !o.deltas[index] || !o.finished[index] || index >= len(output) {
				return nil, excelToolError("incomplete_tool_call")
			}
		}
		for index, value := range output {
			item, _ := value.(map[string]any)
			if !excelSelectedTransportCall(item, o.opts) {
				continue
			}
			id, _ := item["id"].(string)
			if o.unassociated[index] || o.unassociatedIDs[id] {
				return nil, excelToolError("incomplete_tool_call")
			}
			if err := o.target(index); err != nil {
				return nil, err
			}
			arguments, ok := item["arguments"].(string)
			if !ok {
				return nil, excelToolError("arguments_type")
			}
			if len(arguments) > excelHiddenMaxItemBytes {
				return nil, fmt.Errorf("Excel hidden item byte limit exceeded")
			}
			if state := o.items[index]; state != nil && state.added != nil {
				if arguments != o.argumentsDone[index] {
					return nil, excelToolError("streamed_arguments_mismatch")
				}
			}
			if err := o.previews.observe(index, item, "", &arguments, true); err != nil {
				return nil, err
			}
		}
		if o.previews.err != nil {
			return nil, o.previews.err
		}
		// A terminal-only snapshot is validated by the full round before publishing.
		return nil, nil
	}
	item, _ := event["item"].(map[string]any)
	toolArguments := strings.HasPrefix(typ, "response.function_call_arguments.") || strings.HasPrefix(typ, "response.custom_tool_call_input.")
	if typ != "response.output_item.added" && typ != "response.output_item.done" && !toolArguments {
		return nil, nil
	}
	index, err := excelHiddenIndex(event, o.identities)
	if err != nil {
		if toolArguments {
			if id, ok := event["item_id"].(string); ok && id != "" {
				o.unassociatedIDs[id] = true
			}
			return nil, nil
		}
		if !excelSelectedTransportCall(item, o.opts) && item["type"] != "custom_tool_call" {
			return nil, nil
		}
		return nil, err
	}
	if item != nil {
		o.rememberIdentity(index, item)
	}
	previewState := o.previews.states[index]
	if item["type"] == "custom_tool_call" || previewState != nil && previewState.custom != nil {
		if _, indexed := event["output_index"]; !indexed {
			return nil, excelToolError("invalid_native_identity")
		}
		id, _ := item["id"].(string)
		if o.unassociated[index] || o.unassociatedIDs[id] {
			return nil, excelToolError("incomplete_tool_call")
		}
		if err := o.target(index); err != nil {
			return nil, err
		}
		if err := o.previews.observeNativeCustom(index, event); err != nil {
			return nil, err
		}
		o.collectPreviewEvents()
		return nil, o.previews.err
	}
	state := o.items[index]
	if toolArguments && state == nil {
		hint := o.identities[index]
		if hint == nil || excelSelectedTransportCall(hint.added, o.opts) || hint.added["type"] == "custom_tool_call" {
			o.unassociated[index] = true
		}
		return nil, nil
	}
	if !excelSelectedTransportCall(item, o.opts) && (state == nil || !excelSelectedTransportCall(state.added, o.opts)) {
		if typ == "response.output_item.added" || typ == "response.output_item.done" {
			o.previews.seen[index] = true
			if typ == "response.output_item.done" {
				o.previews.closed[index] = true
			}
			o.collectPreviewEvents()
		}
		return nil, o.previews.err
	}
	if state == nil {
		state = &excelHiddenItem{}
		o.items[index] = state
	}
	if err := o.target(index); err != nil {
		return nil, err
	}
	switch typ {
	case "response.output_item.added":
		id, _ := item["id"].(string)
		if o.unassociated[index] || o.unassociatedIDs[id] {
			return nil, excelToolError("incomplete_tool_call")
		}
		if state.added != nil {
			return nil, excelToolError("duplicate_tool_stage")
		}
		if value, exists := item["arguments"]; exists {
			if text, ok := value.(string); !ok || text != "" {
				return nil, excelToolError("streamed_arguments_mismatch")
			}
		}
		state.added = cloneExcelObject(item)
		empty := ""
		if err := o.previews.observe(index, item, "", &empty, false); err != nil {
			return nil, err
		}
	case "response.function_call_arguments.delta":
		if state.added == nil || o.finished[index] {
			return nil, excelToolError("incomplete_tool_call")
		}
		if _, done := o.argumentsDone[index]; done {
			return nil, excelToolError("duplicate_tool_stage")
		}
		if id, exists := event["item_id"]; exists && !excelNativeIdentityEqual(id, state.added["id"]) {
			return nil, excelToolError("streamed_identity_mismatch")
		}
		fragment, ok := event["delta"].(string)
		if !ok {
			return nil, excelToolError("arguments_type")
		}
		if preview := o.previews.states[index]; preview != nil && len(fragment) > excelHiddenMaxItemBytes-preview.raw.Len() {
			return nil, fmt.Errorf("Excel hidden item byte limit exceeded")
		}
		o.deltas[index] = true
		if err := o.previews.observe(index, nil, fragment, nil, false); err != nil {
			return nil, err
		}
	case "response.function_call_arguments.done":
		if _, done := o.argumentsDone[index]; done || o.finished[index] {
			return nil, excelToolError("duplicate_tool_stage")
		}
		arguments, ok := event["arguments"].(string)
		if !ok {
			return nil, excelToolError("arguments_type")
		}
		preview := o.previews.states[index]
		if !o.deltas[index] || preview == nil || preview.raw.String() != arguments {
			return nil, excelToolError("streamed_arguments_mismatch")
		}
		if id, exists := event["item_id"]; exists && !excelNativeIdentityEqual(id, state.added["id"]) {
			return nil, excelToolError("streamed_identity_mismatch")
		}
		o.argumentsDone[index] = arguments
	case "response.output_item.done":
		if o.finished[index] {
			return nil, excelToolError("duplicate_tool_stage")
		}
		arguments, ok := item["arguments"].(string)
		if !ok {
			return nil, excelToolError("arguments_type")
		}
		if done, exists := o.argumentsDone[index]; !exists || done != arguments {
			return nil, excelToolError("streamed_arguments_mismatch")
		}
		if err := o.previews.observe(index, item, "", &arguments, true); err != nil {
			return nil, err
		}
		o.finished[index] = true
	}
	o.collectPreviewEvents()
	return nil, o.previews.err
}

func (o *excelSelectedToolObserver) collectPreviewEvents() {
	for _, event := range o.previews.events() {
		index := int(excelNumber(event["output_index"]))
		if state := o.previews.states[index]; state != nil && state.custom != nil {
			o.customEvents[index] = append(o.customEvents[index], event)
		}
	}
}

// Reuse the bounded preview text until an output slot is known. No prefix is
// associated with a guessed ordinal when native calls arrive out of order.
func (o *excelSelectedToolObserver) prefixEvents() ([]map[string]any, error) {
	indices := make([]int, 0, len(o.previews.states))
	for index := range o.previews.states {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	var events []map[string]any
	for _, index := range indices {
		state := o.previews.states[index]
		if !o.previews.terminalValidated && !excelToolDeclared(state.names[0], o.previews.catalog) {
			continue
		}
		if len(state.calls) == 0 {
			continue
		}
		if err := o.target(index); err != nil {
			return events, err
		}
		target, ready := o.mapped[index]
		if !ready {
			continue
		}
		preview := state.calls[0]
		if state.custom != nil {
			for _, raw := range o.customEvents[index] {
				event := cloneExcelObject(raw)
				event["output_index"] = target
				events = append(events, event)
				if event["type"] == "response.output_item.added" {
					o.announced[index] = true
				}
			}
			delete(o.customEvents, index)
			continue
		}
		if !o.announced[index] {
			events = append(events, map[string]any{"type": "response.output_item.added", "output_index": target, "item": cloneExcelObject(preview.item)})
			o.announced[index] = true
		}
		text := preview.text.String()
		if o.sent[index] > len(text) {
			return events, excelToolError("streamed_arguments_mismatch")
		}
		if o.sent[index] < len(text) {
			_, prefix := excelCallField(preview.item)
			events = append(events, map[string]any{"type": prefix + ".delta", "item_id": preview.item["id"], "output_index": target, "delta": text[o.sent[index]:]})
			o.sent[index] = len(text)
		}
	}
	if len(events) > 0 && !o.lifecycleSent {
		base := map[string]any{"object": "response"}
		for _, event := range o.lifecycle {
			if response, ok := event["response"].(map[string]any); ok {
				base = response
			}
		}
		if o.fixedResponse != nil {
			base = o.fixedResponse
		}
		start := excelSelectedPreviewResponse(base, o.opts)
		events = append([]map[string]any{{"type": "response.created", "response": cloneExcelObject(start)}, {"type": "response.in_progress", "response": start}}, events...)
		o.lifecycleSent = true
		o.lifecycle = nil
	}
	return events, nil
}

func (o *excelSelectedToolObserver) remap() error {
	states := map[int]*excelToolPreviewState{}
	for index, state := range o.previews.states {
		target, ok := o.mapped[index]
		if !ok {
			return excelToolError("streamed_identity_mismatch")
		}
		if _, exists := states[target]; exists {
			return excelToolError("streamed_identity_mismatch")
		}
		for _, preview := range state.calls {
			preview.index = target
		}
		states[target] = state
	}
	o.previews.states = states
	return nil
}
