package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"github.com/tidwall/gjson"
)

// These diagnostics are written alongside the four wire captures. The adapter
// keeps the public errors and the business decisions that depend on them intact.
type excelDashboardEvidence struct {
	ctx      context.Context
	attempt  int
	name     string
	callID   string
	schema   any
	preview  bool
	category exceldashboard.ErrorCategory
}

func excelDashboardObserve(ctx context.Context) excelDashboardEvidence {
	if exceldashboard.Active(ctx) {
		return excelDashboardEvidence{ctx: ctx, attempt: exceldashboard.AttemptNumber(ctx)}
	}
	return excelDashboardEvidence{}
}

func excelDashboardCompletedClientEvent(data, event string) bool {
	if event != "" && strings.TrimSpace(event) != "response.completed" || !gjson.Valid(data) {
		return false
	}
	payload := gjson.Parse(data)
	kind := payload.Get("type").String()
	if kind != "response.completed" && (kind != "" || strings.TrimSpace(event) != "response.completed") {
		return false
	}
	response := payload.Get("response")
	return response.IsObject() && response.Get("status").String() == "completed" &&
		payload.Get("error").Type == gjson.Null && response.Get("error").Type == gjson.Null
}

// Keep this exception local to the Excel Responses return diagnostic. Unknown
// leaves, cycles and mixed error trees remain observable errors.
func excelDashboardOnlyCanceled(err error) bool {
	pending := []error{err}
	leaves := 0
	for visited := 0; len(pending) > 0 && visited < 128; visited++ {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if current == nil {
			return false
		}
		if current == context.Canceled {
			leaves++
			continue
		}
		switch wrapped := current.(type) {
		case interface{ Unwrap() []error }:
			children := wrapped.Unwrap()
			if len(children) == 0 || len(children) > 128-len(pending) {
				return false
			}
			pending = append(pending, children...)
		case interface{ Unwrap() error }:
			pending = append(pending, wrapped.Unwrap())
		default:
			return false
		}
	}
	return len(pending) == 0 && leaves > 0
}

func excelDashboardRecordForwardError(ctx context.Context, err error) {
	if ctx.Err() == context.Canceled && exceldashboard.ClientResponseCompleted(ctx) && excelDashboardOnlyCanceled(err) {
		return
	}
	recordExcelDashboardError(ctx, "responses_forward", err)
}

func (d excelDashboardEvidence) completed() {
	if d.ctx != nil {
		exceldashboard.MarkResponseCompleted(d.ctx, d.attempt)
	}
}

func (d excelDashboardEvidence) diagnostic() excelDashboardEvidence {
	d.category = exceldashboard.ErrorCategoryUnknown
	return d
}

func (d excelDashboardEvidence) upstream() excelDashboardEvidence {
	d.category = exceldashboard.ErrorCategoryUpstream
	return d
}

func (d excelDashboardEvidence) responseParse() excelDashboardEvidence {
	d.category = exceldashboard.ErrorCategoryResponseParse
	return d
}

func (d excelDashboardEvidence) withCall(name string, item map[string]any, schema any) excelDashboardEvidence {
	d.name = name
	d.callID, _ = item["call_id"].(string)
	d.schema = schema
	return d
}

func (d excelDashboardEvidence) report(stage, path string, input any, err error) {
	d.issue(stage, path, input, nil, nil, 0, err)
}

func (d excelDashboardEvidence) issue(stage, path string, input, expected, actual any, offset int64, err error) {
	if d.ctx == nil || err == nil {
		return
	}
	exceldashboard.RecordError(d.ctx, exceldashboard.Error{Attempt: d.attempt, Category: d.category, Stage: stage, Err: err, Input: input,
		ToolName: d.name, CallID: d.callID, Path: path, Expected: expected, Actual: actual, Offset: offset, Schema: d.schema})
}

func (d excelDashboardEvidence) snapshot(protocol ExcelToolProtocol, raw, arguments any) {
	if d.ctx != nil {
		exceldashboard.RecordTool(d.ctx, exceldashboard.Tool{Attempt: d.attempt, Name: d.name, CallID: d.callID,
			Protocol: string(protocol), Raw: raw, Arguments: arguments, Schema: d.schema})
	}
}

func (d excelDashboardEvidence) decodeRequest(stage string, data []byte, target any) error {
	err := decodeExcelRequestJSON(data, target)
	d.report(stage, "", data, err)
	return err
}

func (d excelDashboardEvidence) decodeTool(stage, path string, data []byte, target any) error {
	return decodeExcelToolJSONObserved(data, target, d, stage, path)
}

func (d excelDashboardEvidence) schemaFailure(stage string, input any, err error) {
	if d.ctx == nil || err == nil {
		return
	}
	// The compiler's metaschema wrapper exposes its cause without Unwrap.
	d.report(stage, "", input, err)
	var compilerErr *jsonschema.SchemaValidationError
	if errors.As(err, &compilerErr) {
		err = compilerErr.Err
	}
	var validation *jsonschema.ValidationError
	if !errors.As(err, &validation) {
		return
	}
	fields := d
	fields.schema = nil // The summary above owns the full input and schema.
	var visit func(*jsonschema.ValidationError)
	visit = func(issue *jsonschema.ValidationError) {
		group := false
		switch issue.ErrorKind.(type) {
		case *kind.Schema, *kind.Group:
			group = len(issue.Causes) > 0
		}
		if !group {
			path := excelDashboardJSONPointer(issue.InstanceLocation)
			actual := excelDashboardJSONValue(input, issue.InstanceLocation)
			var expected any
			entry := *issue
			entry.Causes = nil
			keyword := issue.ErrorKind.KeywordPath()
			if location, ok := strings.CutPrefix(issue.SchemaURL, excelToolSchemaURL+"#"); ok {
				if fragment, e := url.PathUnescape(location); e == nil {
					schemaPath := excelDashboardPointerParts(fragment)
					expected = excelDashboardJSONValue(d.schema, append(schemaPath, keyword...))
				}
			}
			switch value := issue.ErrorKind.(type) {
			case *kind.Type:
				expected = value.Want
			case *kind.Enum:
				expected = value.Want
			case *kind.Const:
				expected = value.Want
			case *kind.Required:
				for _, name := range value.Missing {
					fields.issue(stage+"_field", path+"/"+excelDashboardPointerEscape.Replace(name), nil, "required", nil, 0, &entry)
				}
				return
			}
			switch actual.(type) {
			case map[string]any, []any:
				actual = nil // The path identifies the container in the input snapshot.
			case nil:
				actual = json.RawMessage("null")
			}
			fields.issue(stage+"_field", path, nil, expected, actual, 0, &entry)
		}
		for _, cause := range issue.Causes {
			visit(cause)
		}
	}
	visit(validation)
}

var excelDashboardPointerEscape = strings.NewReplacer("~", "~0", "/", "~1")
var excelDashboardPointerUnescape = strings.NewReplacer("~1", "/", "~0", "~")

func excelDashboardJSONPointer(parts []string) string {
	var pointer strings.Builder
	for _, part := range parts {
		pointer.WriteByte('/')
		pointer.WriteString(excelDashboardPointerEscape.Replace(part))
	}
	return pointer.String()
}

func excelDashboardPointerParts(pointer string) []string {
	if !strings.HasPrefix(pointer, "/") {
		return nil
	}
	parts := strings.Split(pointer[1:], "/")
	for i := range parts {
		parts[i] = excelDashboardPointerUnescape.Replace(parts[i])
	}
	return parts
}

func excelDashboardJSONValue(value any, path []string) any {
	for _, part := range path {
		switch object := value.(type) {
		case map[string]any:
			value = object[part]
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(object) {
				return nil
			}
			value = object[i]
		default:
			return nil
		}
	}
	return value
}

func excelDashboardNativePayload(item map[string]any) any {
	if item["type"] == "custom_tool_call" {
		return item["input"]
	}
	return item["arguments"]
}

func (opts excelToolOptions) dashboardCall(native map[string]any, name string) excelDashboardEvidence {
	if opts.dashboard.ctx == nil {
		return excelDashboardEvidence{}
	}
	if !excelOutputNameValid(name) {
		name = excelCallQualifiedName(native)
	}
	return opts.dashboard.withCall(name, native, opts.schemas[name])
}

func (opts excelToolOptions) dashboardTransportCall(native map[string]any) excelDashboardEvidence {
	var name string
	if opts.dashboard.ctx != nil {
		// A valid marker may identify the target even when a later field fails.
		// This lookup is evidence only; the actual decoder still owns selection.
		raw, _ := native["arguments"].(string)
		summary := gjson.Get(raw, "summary").String()
		switch opts.Protocol {
		case ExcelToolProtocolJSON:
			name = gjson.Get(gjson.Get(raw, "code").String(), "name").String()
		case ExcelToolProtocolRAW:
			_, name, _, _, _ = excelParseRAWMarker(summary, "")
		case ExcelToolProtocolJSONRaw:
			_, name, _, _ = excelParseJSONRawMarker(summary)
		}
	}
	return opts.dashboardCall(native, name)
}

// Bind the receiver to the HTTP response that supplied its bytes. Reconnects
// and corrections can finish while other goroutines are still shutting down.
type excelDashboardAttemptBody struct {
	io.ReadCloser
	ctx    context.Context
	number int
}

func (b *excelDashboardAttemptBody) Close() error {
	finish := exceldashboard.BeginResponseClose(b.ctx, b.number)
	defer finish()
	return b.ReadCloser.Close()
}

func excelDashboardResponseBody(response *http.Response, body io.ReadCloser) io.ReadCloser {
	if response.Request != nil {
		if number := exceldashboard.AttemptNumber(response.Request.Context()); number > 0 {
			return &excelDashboardAttemptBody{ReadCloser: body, ctx: response.Request.Context(), number: number}
		}
	}
	return body
}

func (d excelDashboardEvidence) forBody(body io.ReadCloser) excelDashboardEvidence {
	d = d.responseParse()
	if repair, ok := body.(*excelRepairResponseBody); ok {
		body = repair.ReadCloser
	}
	if wrapped, ok := body.(*excelDashboardAttemptBody); ok {
		d.attempt = wrapped.number
	}
	return d
}

type excelDashboardPrompt = exceldashboard.Tool

func excelDashboardToolPrompt(ctx context.Context, prepared *excelPreparedTools, parts ...string) *excelDashboardPrompt {
	if !exceldashboard.Active(ctx) {
		return nil
	}
	var selected []string
	for _, part := range parts {
		if part != "" {
			selected = append(selected, part)
		}
	}
	policy := prepared.options.policy
	var choice any = policy.choice
	if specific := policy.guidanceChoice(); specific != nil {
		choice = specific
	}
	parallel := policy.parallel
	prompt := &excelDashboardPrompt{Protocol: string(prepared.Protocol), ToolChoice: choice, Parallel: &parallel,
		Catalog: excelSelectedToolDefinitions(prepared), Prompt: strings.Join(selected, "\n\n")}
	if len(prepared.tools) > 0 && prepared.Protocol == ExcelToolProtocolJSONRaw {
		prompt.Bindings = excelJSONRawCloneBindings(prepared.jsonRawBindings)
	}
	return prompt
}

type excelDashboardRepairPromptKey struct{}

func excelDashboardWithRepairPrompt(ctx context.Context, body []byte, earlier string) (context.Context, string) {
	if !exceldashboard.Active(ctx) {
		return ctx, ""
	}
	input := gjson.GetBytes(body, "input").Array()
	for i := len(input) - 1; i >= 0; i-- {
		item := input[i]
		switch item.Get("type").String() {
		case "compaction_trigger", "context_management":
			continue
		}
		instruction := item.Get("content.0.text").String()
		if earlier != "" {
			instruction = earlier + "\n\n" + instruction
		}
		return context.WithValue(ctx, excelDashboardRepairPromptKey{}, instruction), instruction
	}
	return ctx, earlier
}

func excelDashboardPendingPrompt(ctx context.Context, prompt *exceldashboard.Tool) context.Context {
	if prompt == nil {
		return ctx
	}
	pending := *prompt
	if correction, _ := ctx.Value(excelDashboardRepairPromptKey{}).(string); correction != "" {
		pending.Prompt += "\n\n" + correction
	}
	return exceldashboard.WithPendingTool(ctx, pending)
}

func (p *excelTransportParser) dashboardPayload() string {
	if p.readDashboardPayload != nil {
		return p.readDashboardPayload()
	}
	return ""
}

func (p *excelTransportParser) dashboardEvidence(opts excelToolOptions) excelDashboardEvidence {
	d := opts.dashboard
	if name := p.names[0]; name != "" {
		d.name, d.schema = name, opts.schemas[name]
	}
	return d
}

func (p *excelTransportParser) observeJSONFailure(opts excelToolOptions, stage, prefix, text string, parser *excelJSONTokens, err error) {
	if opts.dashboard.ctx != nil {
		if cause := decodeExcelRequestJSON([]byte(text), new(any)); cause != nil {
			err = cause
		}
		p.dashboardEvidence(opts).parserFailure(stage, prefix, text, parser, err)
	}
}

func (d excelDashboardEvidence) parserFailure(stage, prefix string, input any, parser *excelJSONTokens, err error) {
	if d.ctx == nil {
		return
	}
	var tokenSyntax *json.SyntaxError
	if parser.problem != nil && (err == nil || !errors.As(parser.problem, &tokenSyntax)) {
		err = parser.problem
	}
	if err == nil {
		err = fmt.Errorf("incomplete Excel tool JSON: %w", io.ErrUnexpectedEOF)
	}
	parts := make([]string, 0, len(parser.path))
	for _, part := range parser.path {
		parts = append(parts, fmt.Sprint(part))
	}
	offset := int64(parser.scanned)
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		offset = syntax.Offset
	} else if text, ok := input.(string); ok {
		offset = min(offset, int64(len(text)))
	} else if data, ok := input.([]byte); ok {
		offset = min(offset, int64(len(data)))
	}
	d.issue(stage, prefix+excelDashboardJSONPointer(parts), input, nil, nil, offset, err)
}
