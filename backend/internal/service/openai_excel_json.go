package service

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// decodeExcelToolJSON additionally rejects duplicate object keys: a late key
// must never change an identity or argument already announced as a preview.
func decodeExcelToolJSON(data []byte, target any) error {
	return decodeExcelToolJSONObserved(data, target, excelDashboardEvidence{}, "", "")
}

func decodeExcelToolJSONObserved(data []byte, target any, evidence excelDashboardEvidence, stage, path string) error {
	if !utf8.Valid(data) {
		err := fmt.Errorf("invalid Excel tool JSON UTF-8")
		evidence.report(stage, path, data, err)
		return err
	}
	p := &excelJSONTokens{observe: evidence.ctx != nil}
	p.feed(string(data))
	p.feed(" ") // Delimit a root scalar without accepting a second value.
	if p.invalid || !p.complete {
		err := fmt.Errorf("invalid Excel tool JSON")
		if evidence.ctx != nil {
			// The incremental parser additionally rejects duplicates and malformed
			// surrogates. For ordinary syntax, keep the standard decoder's error.
			cause := decodeExcelRequestJSON(data, new(any))
			evidence.parserFailure(stage, path, data, p, cause)
		}
		return err
	}
	err := decodeExcelRequestJSON(data, target)
	evidence.report(stage, path, data, err)
	return err
}

var excelTransportAssignment = regexp.MustCompile(`(?s)^(?:(?:const|let|var)[ \t]+)?[A-Za-z_$][A-Za-z0-9_$]*[ \t]*=[ \t]*(.+)$`)

func excelUnwrapTransportJSON(text string) string {
	text = strings.TrimSpace(text)
	fence := strings.Index(text, "```")
	if fence >= 0 && len(text)-fence >= 6 && strings.HasSuffix(text, "```") {
		prefix := strings.TrimSpace(text[:fence])
		safe := true
		if strings.ContainsAny(prefix, "[]") {
			end := strings.IndexByte(prefix, ']')
			if !strings.HasPrefix(prefix, "[") || end < 2 || strings.ContainsAny(prefix[end+1:], "[]") {
				safe = false
			} else {
				label := strings.TrimSpace(prefix[1:end])
				first, _ := utf8.DecodeRuneInString(label)
				if !unicode.IsLetter(first) {
					safe = false
				}
				switch label {
				case "true", "false", "null", "NaN", "Infinity":
					safe = false
				}
			}
		}
		for _, r := range prefix {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("_ \t，。:：-[]", r) {
				safe = false
				break
			}
		}
		if safe && (prefix == "" || strings.Contains(text[:fence], "\n")) {
			inside := text[fence+3 : len(text)-3]
			lower := strings.ToLower(inside)
			for _, language := range []string{"javascript", "json", "js"} {
				if strings.HasPrefix(lower, language) {
					inside = inside[len(language):]
					break
				}
			}
			text = strings.TrimSpace(inside)
		}
	}
	if match := excelTransportAssignment.FindStringSubmatch(text); match != nil {
		text = strings.TrimSpace(match[1])
	}
	if strings.HasSuffix(text, ";") {
		text = strings.TrimSpace(strings.TrimSuffix(text, ";"))
	}
	return text
}

// excelJSONBackslashRepair is inner-JSON compatibility, never outer-envelope
// validation. Each byte is scanned once, with at most five bytes pending for a
// Unicode escape. Quotes and raw controls remain the strict decoder's concern.
type excelJSONBackslashRepair struct {
	inString bool
	pending  string
	scanned  int
}

func (r *excelJSONBackslashRepair) feed(text string) string {
	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); i++ {
		c := text[i]
		r.scanned++
		if r.pending != "" {
			if r.pending == `\` {
				if strings.ContainsRune(`"\/bfnrt`, rune(c)) {
					out.WriteString(r.pending)
					out.WriteByte(c)
					r.pending = ""
					continue
				}
				if c == 'u' {
					r.pending += string(c)
					continue
				}
			} else if strings.ContainsRune("0123456789abcdefABCDEF", rune(c)) {
				r.pending += string(c)
				if len(r.pending) == 6 {
					out.WriteString(r.pending)
					r.pending = ""
				}
				continue
			}
			// The bounded suffix contains only 'u' and hex digits. The current
			// byte may itself be a quote, backslash or control: handle it below.
			out.WriteByte('\\')
			out.WriteString(r.pending)
			r.pending = ""
		}
		if r.inString && c == '\\' {
			r.pending = `\`
		} else {
			out.WriteByte(c)
			if c == '"' {
				r.inString = !r.inString
			}
		}
	}
	return out.String()
}

func (r *excelJSONBackslashRepair) finish() string {
	pending := r.pending
	r.pending = ""
	if pending != "" {
		return `\` + pending
	}
	return ""
}

func excelRepairJSONBackslashes(text string) string {
	var repair excelJSONBackslashRepair
	return repair.feed(text) + repair.finish()
}
func decodeExcelTransportCode(code any, observations ...excelDashboardEvidence) (any, error) {
	var evidence excelDashboardEvidence
	if len(observations) > 0 {
		evidence = observations[0]
	}
	for layer := 0; layer < 4; layer++ {
		switch value := code.(type) {
		case map[string]any, []any:
			return value, nil
		case string:
			var decoded any
			if err := evidence.decodeTool("repair_inner_json", "/code", []byte(value), &decoded); err != nil {
				candidate := excelUnwrapTransportJSON(value)
				unwrappedEvidence := evidence
				if candidate == value {
					unwrappedEvidence = excelDashboardEvidence{}
				}
				if err = unwrappedEvidence.decodeTool("repair_unwrapped_json", "/code", []byte(candidate), &decoded); err != nil {
					// Determine syntax separately so duplicate keys and malformed trailing
					// content cannot accidentally opt in to compatibility repair.
					var check any
					syntaxErr := decodeExcelRequestJSON([]byte(candidate), &check)
					if syntaxErr == nil || !strings.Contains(syntaxErr.Error(), "escape") {
						return nil, excelToolCodeJSONError()
					}
					repaired := excelRepairJSONBackslashes(candidate)
					if repaired == candidate || evidence.decodeTool("repair_escaped_json", "/code", []byte(repaired), &decoded) != nil {
						return nil, excelToolCodeJSONError()
					}
				}
			}
			switch decoded.(type) {
			case map[string]any, []any:
				return decoded, nil
			}
			code = decoded
		default:
			return nil, excelToolError("inner_decode_failed")
		}
	}
	return nil, excelToolError("nested_payload_limit")
}

func excelTransportName(name any) bool {
	return name == "run_officejs" || name == "functions.run_officejs"
}

type excelJSONFrame struct {
	kind    byte
	path    []any
	state   byte // first, key, colon, value, comma
	key     string
	index   int
	seen    map[string]bool
	capture *strings.Builder
}

// A SAX tokenizer. Each input byte is inspected once; snapshots are checked by
// the stream owner, never re-fed. Only selected string values are unescaped;
// selected objects retain their exact spelling, including whitespace/numbers.
type excelJSONTokens struct {
	stack                      []excelJSONFrame
	started, complete, invalid bool
	fatal                      bool // Unicode, duplicate-key and resource errors cannot recover metadata.
	observe                    bool
	problem                    error
	scanned                    int
	fragmentScanned            int
	mode                       byte
	path                       []any
	key, streaming             bool
	token, fragment, raw       strings.Builder
	escape                     string
	high                       rune
	rawPath                    []any
	rawDepth                   int
	onValue                    func([]any, any)
	selectValue                func([]any, byte) bool
	onFragment                 func([]any, string)
	captureValue               func([]any, byte) bool
	onClosed                   func([]any, byte, string, int)
	onError                    func(error)
}

func excelJSONPath(base []any, part any) []any {
	p := make([]any, len(base)+1)
	copy(p, base)
	p[len(base)] = part
	return p
}
func (p *excelJSONTokens) valuePath() []any {
	if len(p.stack) == 0 {
		if p.started {
			p.invalid = true
		}
		p.started = true
		return nil
	}
	f := &p.stack[len(p.stack)-1]
	var path []any
	if f.kind == '{' {
		if f.state != 'v' {
			p.invalid = true
		}
		path = excelJSONPath(f.path, f.key)
	} else {
		if f.state != 'f' && f.state != 'v' {
			p.invalid = true
		}
		path = excelJSONPath(f.path, f.index)
		f.index++
	}
	f.state = ','
	return path
}
func (p *excelJSONTokens) value(path []any, value any) {
	if p.onValue != nil {
		p.onValue(path, value)
	}
}
func (p *excelJSONTokens) appendRune(r rune) {
	if p.streaming {
		p.fragment.WriteRune(r)
	} else {
		p.token.WriteRune(r)
	}
}
func (p *excelJSONTokens) decoded(r rune) {
	if p.high != 0 {
		high := p.high
		p.high = 0
		if r >= 0xdc00 && r <= 0xdfff {
			p.appendRune(utf16.DecodeRune(high, r))
			return
		}
		p.invalid, p.fatal = true, true
		return
	}
	if r >= 0xd800 && r <= 0xdbff {
		p.high = r
	} else if r >= 0xdc00 && r <= 0xdfff {
		p.invalid, p.fatal = true, true
	} else {
		p.appendRune(r)
	}
}
func (p *excelJSONTokens) flushFragment() {
	if p.fragment.Len() > 0 && p.onFragment != nil {
		text := p.fragment.String()
		// Scan only new bytes and the at-most-three-byte incomplete rune from
		// the previous fragment. An internal invalid byte cannot be retained
		// as a growing suffix or decoded differently in a closed candidate.
		end := 0
		for end < len(text) {
			if !utf8.FullRuneInString(text[end:]) {
				p.fragmentScanned += len(text) - end
				if p.mode != 's' {
					p.invalid = true // A closed string cannot finish a partial rune.
				}
				break
			}
			r, size := utf8.DecodeRuneInString(text[end:])
			p.fragmentScanned += size
			if r == utf8.RuneError && size == 1 {
				p.invalid = true
				break
			}
			end += size
		}
		if end > 0 {
			p.onFragment(p.path, text[:end])
		}
		rest := text[end:]
		p.fragment.Reset()
		if !p.invalid {
			p.fragment.WriteString(rest)
		}
	}
}
func (p *excelJSONTokens) flushRaw() {
	if p.raw.Len() > 0 && p.onFragment != nil {
		p.onFragment(p.rawPath, p.raw.String())
		p.raw.Reset()
	}
}
func (p *excelJSONTokens) feed(text string) {
	if p.invalid {
		return
	}
	defer func() {
		if p.invalid {
			// Deliver the valid prefix before the failure, including when both
			// arrived in a single upstream chunk.
			p.flushFragment()
			p.flushRaw()
			if p.onError != nil {
				p.onError(fmt.Errorf("invalid Excel tool JSON"))
			}
		}
	}()
	for i := 0; i < len(text); i++ {
		c := text[i]
		p.scanned++
		for j := range p.stack {
			if p.stack[j].capture != nil {
				p.stack[j].capture.WriteByte(c)
			}
		}
		if p.rawDepth > 0 {
			p.raw.WriteByte(c)
		}
		if p.mode == 's' {
			if p.escape != "" {
				p.escape += string(c)
				if len(p.escape) == 2 && c == 'u' {
					continue
				}
				if strings.HasPrefix(p.escape, `\u`) {
					if !strings.ContainsRune("0123456789abcdefABCDEF", rune(c)) {
						p.invalid = true
						return
					}
					if len(p.escape) < 6 {
						continue
					}
					n, err := strconv.ParseUint(p.escape[2:], 16, 16)
					if err != nil {
						p.invalid = true
						return
					}
					p.decoded(rune(n))
				} else {
					var r rune
					switch c {
					case '"', '\\', '/':
						r = rune(c)
					case 'b':
						r = '\b'
					case 'f':
						r = '\f'
					case 'n':
						r = '\n'
					case 'r':
						r = '\r'
					case 't':
						r = '\t'
					default:
						p.invalid = true
						return
					}
					p.decoded(r)
				}
				p.escape = ""
			} else if c == '\\' {
				p.escape = "\\"
			} else if c == '"' {
				if p.high != 0 {
					if p.observe {
						p.problem = fmt.Errorf("unpaired UTF-16 high surrogate U+%04X", p.high)
					}
					p.invalid, p.fatal = true, true
					return
				}
				p.mode = 0
				if p.key {
					value := p.token.String()
					p.token.Reset()
					f := &p.stack[len(p.stack)-1]
					if f.seen[value] {
						if p.observe {
							p.problem = fmt.Errorf("duplicate JSON object key %q", value)
							p.path = excelJSONPath(f.path, value)
						}
						p.invalid, p.fatal = true, true
						return
					}
					f.seen[value] = true
					f.key = value
					f.state = ':'
				} else {
					p.flushFragment()
					if p.invalid {
						return
					}
					p.value(p.path, p.token.String())
					p.token.Reset()
					if len(p.stack) == 0 {
						p.complete = true
					}
				}
			} else if c < 0x20 {
				p.invalid = true
				return
			} else {
				if p.high != 0 {
					if p.observe {
						p.problem = fmt.Errorf("unpaired UTF-16 high surrogate U+%04X", p.high)
					}
					p.invalid, p.fatal = true, true
					return
				}
				if p.streaming {
					p.fragment.WriteByte(c)
				} else {
					p.token.WriteByte(c)
				}
			}
			continue
		}
		if p.mode == 'n' {
			if !strings.ContainsRune(" \t\r\n,]}", rune(c)) {
				p.token.WriteByte(c)
				continue
			}
			var v any
			if token := p.token.String(); token == "NaN" || token == "Infinity" || token == "-Infinity" {
				if p.observe {
					p.problem = fmt.Errorf("non-finite JSON number %q", token)
				}
				p.invalid, p.fatal = true, true
				return
			}
			if err := decodeExcelRequestJSON([]byte(p.token.String()), &v); err != nil {
				if p.observe {
					p.problem = err
				}
				p.invalid = true
				return
			}
			p.mode = 0
			p.token.Reset()
			p.value(p.path, v)
			if len(p.stack) == 0 {
				p.complete = true
			}
		}
		if strings.ContainsRune(" \t\r\n", rune(c)) {
			continue
		}
		if p.complete {
			p.invalid = true
			return
		}
		switch c {
		case '"':
			p.key = len(p.stack) > 0 && p.stack[len(p.stack)-1].kind == '{' && (p.stack[len(p.stack)-1].state == 'f' || p.stack[len(p.stack)-1].state == 'k')
			if p.key {
				p.path = p.stack[len(p.stack)-1].path
			} else {
				p.path = p.valuePath()
			}
			if p.invalid {
				return
			}
			p.streaming = !p.key && p.selectValue != nil && p.selectValue(p.path, 's')
			p.mode = 's'
		case '{', '[':
			path := p.valuePath()
			if p.invalid {
				return
			}
			if p.rawDepth == 0 && p.selectValue != nil && p.selectValue(path, c) {
				p.rawPath = path
				p.rawDepth = len(p.stack) + 1
				p.raw.WriteByte(c)
			}
			if len(p.stack) >= 128 {
				if p.observe {
					p.problem = fmt.Errorf("JSON nesting exceeds 128 containers")
					p.path = path
				}
				p.invalid, p.fatal = true, true
				return
			}
			frame := excelJSONFrame{kind: c, path: path, state: 'f', seen: map[string]bool{}}
			if p.captureValue != nil && p.captureValue(path, c) {
				frame.capture = &strings.Builder{}
				frame.capture.WriteByte(c)
			}
			p.stack = append(p.stack, frame)
		case '}', ']':
			if len(p.stack) == 0 {
				p.invalid = true
				return
			}
			f := p.stack[len(p.stack)-1]
			if (c == '}' && f.kind != '{') || (c == ']' && f.kind != '[') || (f.state != 'f' && f.state != ',') {
				p.invalid = true
				return
			}
			if p.rawDepth == len(p.stack) {
				p.flushRaw()
				p.rawDepth = 0
				p.rawPath = nil
			}
			p.stack = p.stack[:len(p.stack)-1]
			if len(p.stack) == 0 {
				p.complete = true
			}
			if p.onClosed != nil {
				raw := ""
				if f.capture != nil {
					raw = f.capture.String()
				}
				p.onClosed(f.path, f.kind, raw, f.index)
			}
		case ':':
			if len(p.stack) == 0 || p.stack[len(p.stack)-1].state != ':' {
				p.invalid = true
				return
			}
			p.stack[len(p.stack)-1].state = 'v'
		case ',':
			if len(p.stack) == 0 || p.stack[len(p.stack)-1].state != ',' {
				p.invalid = true
				return
			}
			f := &p.stack[len(p.stack)-1]
			if f.kind == '{' {
				f.state = 'k'
			} else {
				f.state = 'v'
			}
		default:
			p.path = p.valuePath()
			p.mode = 'n'
			p.token.WriteByte(c)
		}
		if p.invalid {
			return
		}
	}
	p.flushFragment()
	p.flushRaw()
}

type excelArgumentKey struct {
	member int
	field  string
}
type excelToolParseError struct {
	err error
}

func (e excelToolParseError) Error() string { return e.err.Error() }
func (e excelToolParseError) Unwrap() error { return e.err }

type excelTransportParser struct {
	rawFields            []string
	jsonRaw              bool
	wireBytes            int
	rawNonce             string
	rawPending           string
	rawFieldIndex        int
	rawCodeClosed        bool
	outer, inner         *excelJSONTokens
	mode                 excelTransportMode
	outerValues          map[string]any
	code                 strings.Builder
	codeString           bool
	rawStarted           bool
	rawPublished         int
	clientBytes          int
	rawPreview           strings.Builder
	names                map[int]string
	arguments            map[excelArgumentKey][]string
	events               []excelTransportEvent
	failed               bool
	jsonRawSlots         map[int]*excelJSONRawStreamSlot
	jsonRawSlot          int
	jsonRawMetadata      map[string]any
	jsonRawMetadataKnown bool
	jsonRawPreview       bool
	readDashboardPayload func() string
}

// member_done is a complete syntactic envelope, not catalog authorization.
// The owner must validate it before publishing a tool completion.
type excelTransportEvent struct {
	kind        string
	member      int
	field       string
	text        string
	envelope    map[string]any
	rawEnvelope *excelRawToolEnvelope
	width       int
	err         error
}

func (p *excelTransportParser) drainEvents() []excelTransportEvent {
	events := p.events
	p.events = nil
	return events
}

func (p *excelTransportParser) feed(text string) {
	p.wireBytes += len(text)
	if p.wireBytes > excelToolOuterMaxBytes {
		p.fail(excelToolError("response_size_limit"))
		return
	}
	p.outer.feed(text)
}

func (p *excelTransportParser) finish() {
	if p.inner.mode == 'n' && !p.inner.invalid {
		p.inner.feed(" ")
	}
	if p.outer.mode == 'n' && !p.outer.invalid {
		p.outer.feed(" ")
	}
	if !p.outer.complete || (p.inner.started && !p.inner.complete && !p.inner.invalid) {
		p.fail(excelToolCodeJSONError())
	}
}

func (p *excelTransportParser) fail(err error) {
	if !p.failed {
		p.failed = true
		p.events = append(p.events, excelTransportEvent{kind: "error", err: excelToolParseError{err: err}})
	}
}

func (p *excelTransportParser) emit(event excelTransportEvent) {
	if !p.failed {
		p.events = append(p.events, event)
	}
}

func (p *excelTransportParser) rawDelta(field, text string) {
	if text == "" {
		return
	}
	limit := excelToolClientMaxBytes
	size := len(text)
	if field == "input" {
		size = len(excelRawFunctionFragment(text))
		if p.rawPublished == 0 {
			size += len(`{"input":""}`)
		}
	} else if p.mode == excelTransportJSONEnvelope {
		// JSON preserves the original object token; final semantic reconstruction
		// is separately bounded after decoding, and the outer wire remains capped.
		limit = excelToolOuterMaxBytes
	}
	p.clientBytes += size
	p.rawPublished += len(text)
	if p.clientBytes > limit {
		p.fail(excelToolError("client_arguments_size_limit"))
		return
	}
	p.rawPreview.WriteString(text)
	key := excelArgumentKey{0, field}
	p.arguments[key] = append(p.arguments[key], text)
	p.emit(excelTransportEvent{kind: "delta", field: field, text: text})
}
