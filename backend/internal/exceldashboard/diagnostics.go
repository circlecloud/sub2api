package exceldashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// WithPendingTool attaches send-specific tool configuration. BeginAttempt confirms the snapshot.
func WithPendingTool(ctx context.Context, tool Tool) context.Context {
	if !Active(ctx) {
		return ctx
	}
	return context.WithValue(ctx, pendingToolKey, snapshotTool(tool))
}

// RecordTool appends evidence of a tool configuration or a specific tool call.
func RecordTool(ctx context.Context, tool Tool) {
	r := fromContext(ctx)
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.active || r.finished {
		return
	}
	if tool.Attempt == 0 {
		tool.Attempt = AttemptNumber(ctx)
	}
	r.addTool(snapshotTool(tool))
}

func snapshotTool(tool Tool) Tool {
	for _, field := range []*any{&tool.ToolChoice, &tool.Catalog, &tool.Bindings, &tool.Raw, &tool.Arguments, &tool.Schema} {
		if *field != nil {
			*field = snapshotValue(*field)
		}
	}
	if tool.Parallel != nil {
		parallel := *tool.Parallel
		tool.Parallel = &parallel
	}
	return tool
}

func (r *recording) addTool(tool Tool) {
	data, err := json.Marshal(tool)
	if err != nil {
		r.addError(Error{Attempt: tool.Attempt, Stage: "record_tool_diagnostic", Err: err})
		return
	}
	r.entry.Tools = append(r.entry.Tools, data)
}

// RecordError appends an error even when the caller is able to recover from it.
func RecordError(ctx context.Context, issue Error) {
	r := fromContext(ctx)
	if r == nil || issue.Err == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.active || r.finished {
		return
	}
	if issue.Attempt == 0 {
		issue.Attempt = AttemptNumber(ctx)
	}
	r.addError(issue)
}

func (r *recording) addError(issue Error) {
	diagnostic := Diagnostic{
		Attempt: issue.Attempt, Stage: issue.Stage, Category: issue.Category, Message: issue.Err.Error(), Chain: errorChain(issue.Err),
		Input: snapshotValue(issue.Input), ToolName: issue.ToolName, CallID: issue.CallID, Path: issue.Path,
		Expected: snapshotValue(issue.Expected), Actual: snapshotValue(issue.Actual), Offset: issue.Offset, Schema: snapshotValue(issue.Schema),
	}
	var syntax *json.SyntaxError
	var mismatch *json.UnmarshalTypeError
	switch {
	case errors.As(issue.Err, &syntax):
		if diagnostic.Offset == 0 {
			diagnostic.Offset = syntax.Offset
		}
	case errors.As(issue.Err, &mismatch):
		if diagnostic.Offset == 0 {
			diagnostic.Offset = mismatch.Offset
		}
		if diagnostic.Path == "" {
			diagnostic.Path = mismatch.Field
		}
		if diagnostic.Expected == nil && mismatch.Type != nil {
			diagnostic.Expected = snapshotValue(mismatch.Type.String())
		}
		if diagnostic.Actual == nil {
			diagnostic.Actual = snapshotValue(mismatch.Value)
		}
	}
	r.entry.Errors = append(r.entry.Errors, diagnostic)
	if r.live != nil {
		r.live.addDiagnostic(diagnostic)
	}
}

// legacyErrorCategory only recognizes stages whose historical call sites have
// an unambiguous response origin. New diagnostics require explicit categories.
func legacyErrorCategory(diagnostic Diagnostic) ErrorCategory {
	switch diagnostic.Stage {
	case "upstream_status", "stream_upstream_error", "stream_upstream_terminal":
		return ErrorCategoryUpstream
	case "stream_inner_json", "stream_outer_json", "stream_outer_field_json", "stream_references_json", "stream_tool",
		"repair_original_operation", "repair_corrected_operation", "repair_accepted_output":
		return ErrorCategoryResponseParse
	case "stream_retry":
		var input string
		raw := diagnostic.Input
		if json.Unmarshal(raw, &input) == nil {
			raw = []byte(input)
		}
		var event struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(raw, &event) == nil {
			switch event.Type {
			case "error", "response.failed", "response.incomplete", "response.cancelled":
				return ErrorCategoryUpstream
			}
		}
	}
	return ErrorCategoryUnknown
}

// Cancellations and timeouts only describe local observation ending. They do not
// prove an upstream response failure. Preserve a separate real error in a joined
// error instead of letting the cancellation erase it.
func hasUpstreamFailure(err error) bool {
	if err == nil || err == context.Canceled || err == context.DeadlineExceeded || err == http.ErrBodyReadAfterClose {
		return false
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range joined.Unwrap() {
			if hasUpstreamFailure(child) {
				return true
			}
		}
		return false
	}
	if child := errors.Unwrap(err); child != nil {
		return hasUpstreamFailure(child)
	}
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

func isBusinessError(diagnostic Diagnostic) bool {
	return diagnostic.Category == ErrorCategoryUpstream || diagnostic.Category == ErrorCategoryResponseParse
}

func errorChain(err error) []string {
	var chain []string
	var appendError func(error)
	appendError = func(cause error) {
		if cause == nil {
			return
		}
		chain = append(chain, cause.Error())
		if joined, ok := cause.(interface{ Unwrap() []error }); ok {
			for _, child := range joined.Unwrap() {
				appendError(child)
			}
			return
		}
		appendError(errors.Unwrap(cause))
	}
	appendError(err)
	return chain
}

func snapshotValue(value any) json.RawMessage {
	if value == nil {
		return nil
	}
	switch raw := value.(type) {
	case []byte:
		value = string(raw)
	case json.RawMessage:
		if !json.Valid(raw) {
			value = string(raw)
		}
	}
	data, err := json.Marshal(value)
	if err != nil {
		data, _ = json.Marshal(fmt.Sprint(value))
	}
	return data
}
