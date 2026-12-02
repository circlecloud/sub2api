package service

import (
	"encoding/json"
	"strings"
)

// The selected parser emits only identities and payload prefixes. Outer validation
// authorizes a member, while the stream owner authorizes done at successful terminal.
func newExcelTransportParserWithOptions(opts excelToolOptions) *excelTransportParser {
	if opts.Protocol == ExcelToolProtocolJSONRaw {
		return newExcelJSONRawTransportParser(opts)
	}
	p := &excelTransportParser{jsonRaw: opts.Protocol == ExcelToolProtocolJSONRaw, names: map[int]string{}, arguments: map[excelArgumentKey][]string{}, outerValues: map[string]any{}}
	if opts.Protocol == ExcelToolProtocolJSON {
		p.mode = excelTransportJSONEnvelope
	}
	p.inner = &excelJSONTokens{observe: opts.dashboard.ctx != nil, onValue: func(path []any, value any) {
		if len(path) == 1 && path[0] == "name" {
			if name, ok := value.(string); ok {
				p.names[0] = name
				p.emit(excelTransportEvent{kind: "name", text: name})
			}
		}
	}, selectValue: func(path []any, kind byte) bool {
		return len(path) == 1 && (path[0] == "arguments" && kind == '{' || path[0] == "input" && kind == 's')
	}, onFragment: func(path []any, text string) {
		p.rawDelta(path[0].(string), text)
	}, onError: func(err error) {
		p.observeJSONFailure(opts, "stream_inner_json", "/code", p.code.String(), p.inner, err)
		p.fail(excelToolCodeJSONError())
	}}
	var rawSummary, rawMetadata strings.Builder
	rawPayloadBytes := 0
	p.outer = &excelJSONTokens{observe: opts.dashboard.ctx != nil, captureValue: func(path []any, kind byte) bool { return len(path) == 1 && (kind == '[' || kind == '{') }, selectValue: func(path []any, kind byte) bool {
		if len(path) != 1 || kind != 's' {
			return false
		}
		if opts.Protocol == ExcelToolProtocolRAW && (path[0] == "summary" || path[0] == "extended_summary") {
			return true
		}
		if path[0] != "code" {
			return false
		}
		p.codeString = true
		p.selectedStartRAW()
		return true
	}, onFragment: func(path []any, text string) {
		if opts.Protocol == ExcelToolProtocolRAW {
			if path[0] == "summary" {
				rawSummary.WriteString(text)
				if rawSummary.Len() > excelToolClientMaxBytes {
					p.fail(excelToolError("raw_size_limit"))
				}
				return
			}
			rawPayloadBytes += len(text)
			if rawPayloadBytes > excelToolClientMaxBytes {
				p.fail(excelToolError("raw_size_limit"))
				return
			}
			if path[0] == "extended_summary" {
				rawMetadata.WriteString(text)
				return
			}
		}
		p.code.WriteString(text)
		if p.mode == excelTransportJSONEnvelope {
			p.inner.feed(text)
		} else if p.mode != "" {
			p.selectedRAWFragment(text, false)
		}
	}, onValue: func(path []any, value any) {
		if len(path) != 1 {
			return
		}
		key, ok := path[0].(string)
		if !ok {
			return
		}
		if _, text := value.(string); text && opts.Protocol == ExcelToolProtocolRAW {
			if key == "summary" {
				value = rawSummary.String()
			} else if key == "extended_summary" {
				value = rawMetadata.String()
			}
		}
		p.outerValues[key] = value
		if key == "code" && p.codeString {
			p.rawCodeClosed = true
			if p.codeString && p.mode != "" && p.mode != excelTransportJSONEnvelope {
				p.selectedRAWFragment("", true)
			}
		}
		if key != "summary" {
			return
		}
		summary, ok := value.(string)
		if !ok {
			p.fail(excelToolError("outer_types_invalid"))
			return
		}
		if opts.Protocol == ExcelToolProtocolJSON {
			if excelSummaryHasRAWMarker(summary) {
				p.fail(excelToolError("transport_protocol_mismatch"))
				return
			}
			return
		}
		mode, name, nonce, fields, err := excelParseRAWMarker(summary, "")
		if err != nil {
			p.fail(err)
			return
		}
		p.mode, p.rawNonce, p.rawFields = mode, nonce, fields
		p.names[0] = name
		p.emit(excelTransportEvent{kind: "name", text: name})
		p.selectedStartRAW()
		if p.codeString {
			p.selectedRAWFragment(p.code.String(), p.rawCodeClosed)
		}
	}, onClosed: func(path []any, kind byte, raw string, _ int) {
		if p.failed {
			return
		}
		if len(path) == 1 && (kind == '[' || kind == '{') {
			key, ok := path[0].(string)
			if !ok {
				p.fail(excelToolError("outer_object_type"))
				return
			}
			var value any
			if p.dashboardEvidence(opts).decodeTool("stream_outer_field_json", "/"+key, []byte(raw), &value) != nil {
				p.fail(excelToolError("outer_types_invalid"))
				return
			}
			p.outerValues[key] = value
		}
		if len(path) == 1 && path[0] == "code" {
			p.rawCodeClosed = true
			if p.codeString && p.mode != "" && p.mode != excelTransportJSONEnvelope {
				p.selectedRAWFragment("", true)
			}
			return
		}
		if len(path) != 0 {
			return
		}
		if kind != '{' {
			p.fail(excelToolError("outer_object_type"))
			return
		}
		if p.codeString {
			p.outerValues["code"] = p.code.String()
		}
		envelope, err := excelDecodeToolOuterValues(p.outerValues, opts)
		if err != nil {
			p.fail(err)
			return
		}
		if raw, ok := envelope.(*excelRawToolEnvelope); ok {
			if raw.mode == excelTransportRAWFunction {
				arguments, err := excelRAWClientArguments(raw.envelope["arguments"].(map[string]any), raw.fields)
				if err != nil {
					p.fail(err)
					return
				}
				prefix := p.rawPreview.String()
				if !strings.HasPrefix(arguments, prefix) || p.rawPublished > len(arguments) {
					p.fail(excelToolError("streamed_arguments_mismatch"))
					return
				}
				p.rawDelta("arguments", arguments[p.rawPublished:])
			}
			p.emit(excelTransportEvent{kind: "member_done", rawEnvelope: raw})
		} else {
			p.emit(excelTransportEvent{kind: "member_done", envelope: envelope.(map[string]any)})
		}
		p.emit(excelTransportEvent{kind: "width", width: 1})
	}, onError: func(err error) {
		p.observeJSONFailure(opts, "stream_outer_json", "/arguments", p.dashboardPayload(), p.outer, err)
		p.fail(excelToolError("outer_invalid_json"))
	}}
	return p
}

func (p *excelTransportParser) selectedStartRAW() {
	if p.rawStarted || !p.codeString || p.mode == "" || p.mode == excelTransportJSONEnvelope {
		return
	}
	p.rawStarted = true
	if p.mode == excelTransportRAWFunction {
		p.rawDelta("arguments", "{")
		if len(p.rawFields) > 0 {
			key, _ := json.Marshal(p.rawFields[0])
			p.rawDelta("arguments", string(key)+`:"`)
		}
	}
}

func (p *excelTransportParser) selectedRAWFragment(text string, final bool) {
	if p.failed {
		return
	}
	if p.mode == excelTransportCustom {
		p.rawDelta("input", text)
		return
	}
	if len(p.rawFields) == 0 {
		if text != "" {
			p.fail(excelToolError("raw_empty_code"))
		}
		return
	}
	// RAW single-field text has no boundary, even with a literal delimiter.
	if len(p.rawFields) == 1 {
		p.rawDelta("arguments", excelRawFunctionFragment(text))
		if final {
			p.rawDelta("arguments", `"`)
		}
		return
	}
	p.rawPending += text
	delimiter := excelRAWDelimiter(p.rawNonce)
	for {
		at := strings.Index(p.rawPending, delimiter)
		if at < 0 {
			break
		}
		p.rawDelta("arguments", excelRawFunctionFragment(p.rawPending[:at]))
		p.rawPending = p.rawPending[at+len(delimiter):]
		p.rawFieldIndex++
		if p.rawFieldIndex >= len(p.rawFields) {
			p.fail(excelToolError("raw_separator_count"))
			return
		}
		key, _ := json.Marshal(p.rawFields[p.rawFieldIndex])
		p.rawDelta("arguments", `",`+string(key)+`:"`)
	}
	keep := 0
	if !final {
		max := len(delimiter) - 1
		if len(p.rawPending) < max {
			max = len(p.rawPending)
		}
		for size := max; size > 0; size-- {
			if strings.HasSuffix(p.rawPending, delimiter[:size]) {
				keep = size
				break
			}
		}
	}
	end := len(p.rawPending) - keep
	p.rawDelta("arguments", excelRawFunctionFragment(p.rawPending[:end]))
	p.rawPending = p.rawPending[end:]
	if final {
		// A missing trailing field is provisional until full schema validation.
		p.rawDelta("arguments", `"`)
	}
}

type excelJSONRawStreamSlot struct {
	value          strings.Builder
	closed, opened bool
	emitted        int
}

func excelJSONRawSlot(path []any) (int, bool) {
	if len(path) == 1 && path[0] == "code" {
		return 0, true
	}
	if len(path) == 2 && path[0] == "references" {
		index, ok := path[1].(int)
		return index + 1, ok
	}
	return 0, false
}

func excelJSONRawBindingMatches(binding excelJSONRawFieldBinding, name string, mode excelTransportMode, fields []string) bool {
	if binding.ToolName != name {
		return false
	}
	if mode == excelTransportCustom {
		return binding.ToolType == "custom"
	}
	if binding.ToolType != "function" {
		return false
	}
	if len(fields) == 0 {
		return true // Complete metadata is validated against the declared schema.
	}
	if binding.MetadataOnly || binding.CodeField == nil || fields[0] != *binding.CodeField {
		return false
	}
	next := 1
	for _, field := range binding.ReferenceFields {
		if next < len(fields) && fields[next] == field {
			next++
		}
	}
	return next == len(fields)
}

func newExcelJSONRawTransportParser(opts excelToolOptions) *excelTransportParser {
	bindings := excelJSONRawCloneBindings(opts.jsonRawBindings)
	p := &excelTransportParser{jsonRaw: true, names: map[int]string{}, arguments: map[excelArgumentKey][]string{}, outerValues: map[string]any{}, jsonRawSlots: map[int]*excelJSONRawStreamSlot{}, inner: &excelJSONTokens{}}
	metadataEvidence := opts.dashboard
	parseMetadata := func(text string) {
		metadata, _, err := excelParseJSONRawMetadata(text, p.mode == excelTransportCustom, metadataEvidence)
		if err != nil {
			p.fail(err)
			return
		}
		p.jsonRawMetadata, p.jsonRawMetadataKnown = metadata, true
	}
	p.outer = &excelJSONTokens{
		observe:      opts.dashboard.ctx != nil,
		captureValue: func(path []any, kind byte) bool { return len(path) == 1 && (kind == '[' || kind == '{') },
		selectValue: func(path []any, kind byte) bool {
			index, slot := excelJSONRawSlot(path)
			if !slot || kind != 's' {
				return false
			}
			p.jsonRawSlots[index] = &excelJSONRawStreamSlot{}
			return true
		},
		onFragment: func(path []any, text string) {
			index, ok := excelJSONRawSlot(path)
			if ok {
				p.jsonRawSlots[index].value.WriteString(text)
				p.drainJSONRawSlots()
			}
		},
		onValue: func(path []any, value any) {
			if index, slot := excelJSONRawSlot(path); slot {
				state := p.jsonRawSlots[index]
				if state == nil {
					code := "json_raw_references_invalid"
					if index == 0 {
						code = "outer_types_invalid"
					}
					p.fail(excelToolError(code))
					return
				}
				state.closed = true
				if index == 0 {
					p.outerValues["code"] = state.value.String()
				}
				p.drainJSONRawSlots()
				return
			}
			if len(path) != 1 {
				p.fail(excelToolError("json_raw_references_invalid"))
				return
			}
			key, ok := path[0].(string)
			if !ok {
				p.fail(excelToolError("outer_fields_invalid"))
				return
			}
			p.outerValues[key] = value
			switch key {
			case "extended_summary":
				text, ok := value.(string)
				if !ok {
					p.fail(excelToolError("outer_types_invalid"))
					return
				}
				if p.mode != "" {
					parseMetadata(text)
				}
			case "summary":
				text, ok := value.(string)
				if !ok {
					p.fail(excelToolError("outer_types_invalid"))
					return
				}
				mode, name, fields, err := excelParseJSONRawMarker(text)
				if err != nil {
					p.fail(err)
					return
				}
				p.mode, p.rawFields, p.names[0] = mode, fields, name
				metadataEvidence = p.dashboardEvidence(opts)
				// If metadata arrived first, validate it using the mode from the marker.
				if metadata, ok := p.outerValues["extended_summary"].(string); ok {
					parseMetadata(metadata)
					if p.failed {
						return
					}
				}
				binding, declared := bindings[name]
				p.jsonRawPreview = declared && excelJSONRawBindingMatches(binding, name, mode, fields)
				// The owner resolves this internal identity before publishing anything.
				// Keep the marker spelling even when payload previews stay buffered.
				p.emit(excelTransportEvent{kind: "name", text: name})
			case "destructive":
				if _, ok := value.(bool); !ok {
					p.fail(excelToolError("outer_types_invalid"))
				}
			default:
				p.fail(excelToolError("outer_fields_invalid"))
			}
			p.drainJSONRawSlots()
		},
		onClosed: func(path []any, kind byte, raw string, _ int) {
			if p.failed {
				return
			}
			if len(path) == 1 {
				if path[0] != "references" || kind != '[' {
					p.fail(excelToolError("outer_types_invalid"))
					return
				}
				var refs []any
				if p.dashboardEvidence(opts).decodeTool("stream_references_json", "/references", []byte(raw), &refs) != nil {
					p.fail(excelToolError("json_raw_references_invalid"))
					return
				}
				for _, value := range refs {
					if _, ok := value.(string); !ok {
						p.fail(excelToolError("json_raw_references_invalid"))
						return
					}
				}
				p.outerValues["references"] = refs
				return
			}
			if len(path) != 0 || kind != '{' {
				p.fail(excelToolError("outer_types_invalid"))
				return
			}
			decoded, err := excelDecodeToolOuterValues(p.outerValues, opts)
			if err != nil {
				p.fail(err)
				return
			}
			envelope := decoded.(*excelRawToolEnvelope)
			if p.jsonRawPreview {
				field, final := "input", ""
				if p.mode == excelTransportCustom {
					final = envelope.envelope["input"].(string)
				} else {
					field = "arguments"
					final, err = excelRAWClientArguments(envelope.envelope["arguments"].(map[string]any), envelope.fields)
				}
				if err != nil || !strings.HasPrefix(final, p.rawPreview.String()) {
					p.fail(excelToolError("streamed_arguments_mismatch"))
					return
				}
				p.rawDelta(field, final[p.rawPublished:])
			}
			p.emit(excelTransportEvent{kind: "member_done", rawEnvelope: envelope})
			p.emit(excelTransportEvent{kind: "width", width: 1})
		},
		onError: func(err error) {
			p.observeJSONFailure(opts, "stream_outer_json", "/arguments", p.dashboardPayload(), p.outer, err)
			p.fail(excelToolError("outer_invalid_json"))
		},
	}
	return p
}

func (p *excelTransportParser) drainJSONRawSlots() {
	if p.failed || !p.jsonRawPreview {
		return
	}
	if p.mode == excelTransportCustom {
		if slot := p.jsonRawSlots[0]; slot != nil {
			text := slot.value.String()
			p.rawDelta("input", text[slot.emitted:])
			slot.emitted = len(text)
		}
		return
	}
	for p.jsonRawSlot < len(p.rawFields) {
		index := p.jsonRawSlot
		field := p.rawFields[index]
		slot := p.jsonRawSlots[index]
		emptyCode := index == 0 && slot != nil && !slot.opened && slot.value.Len() == 0
		if index > 0 && !p.jsonRawMetadataKnown || emptyCode && (!slot.closed || !p.jsonRawMetadataKnown) {
			return
		}
		prefix := ","
		if !p.rawStarted {
			prefix = "{"
		}
		key, _ := json.Marshal(field)
		if value, present := p.jsonRawMetadata[field]; present && (index > 0 || emptyCode) {
			encoded, err := json.Marshal(value)
			if err != nil {
				p.fail(excelToolError("json_raw_metadata_invalid"))
				return
			}
			p.rawDelta("arguments", prefix+string(key)+":"+string(encoded))
			p.rawStarted = true
			p.jsonRawSlot++
			continue
		}
		if slot == nil {
			return
		}
		if !slot.opened {
			p.rawDelta("arguments", prefix+string(key)+`:"`)
			p.rawStarted, slot.opened = true, true
		}
		text := slot.value.String()
		p.rawDelta("arguments", excelRawFunctionFragment(text[slot.emitted:]))
		slot.emitted = len(text)
		if !slot.closed {
			return
		}
		p.rawDelta("arguments", `"`)
		p.jsonRawSlot++
	}
}
