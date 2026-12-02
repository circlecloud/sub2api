package service

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Test upstreams encode semantic calls using the protocol selected by the actual
// outbound request, choosing a call-local RAW nonce when framing is required.
func excelFixtureProtocolOptions(t *testing.T, req *http.Request) excelToolOptions {
	t.Helper()
	var reader io.ReadCloser
	var err error
	if req.GetBody != nil {
		reader, err = req.GetBody()
	} else {
		var body []byte
		body, err = io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
		reader = io.NopCloser(bytes.NewReader(body))
	}
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	body, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	var request map[string]any
	if err := decodeExcelToolJSON(body, &request); err != nil {
		t.Fatal(err)
	}
	opts := excelToolOptions{Protocol: ExcelToolProtocolJSON}
	input, _ := request["input"].([]any)
	for _, value := range input {
		item, _ := value.(map[string]any)
		content, _ := item["content"].([]any)
		for _, part := range content {
			textPart, _ := part.(map[string]any)
			text, _ := textPart["text"].(string)
			if strings.Contains(text, "JSON RAW protocol:") {
				opts.Protocol, opts.JSONRawFields = ExcelToolProtocolJSONRaw, DefaultOpenAIExcelJSONRawFieldsConfig()
			} else if strings.Contains(text, "RAW protocol:") {
				opts.Protocol = ExcelToolProtocolRAW
			}
			if strings.HasPrefix(text, excelRAWRuntimePrefix) {
				nonce := strings.SplitN(strings.TrimPrefix(text, excelRAWRuntimePrefix), ";", 2)[0]
				if !excelNonceValid(nonce) {
					t.Fatal("invalid outbound runtime nonce")
				}
				opts.Protocol, opts.RequestNonce = ExcelToolProtocolRAW, nonce
			}
		}
	}
	return opts
}

func excelFixtureProtocolCall(t *testing.T, req *http.Request, native, envelope map[string]any) map[string]any {
	t.Helper()
	opts := excelFixtureProtocolOptions(t, req)
	name, _ := envelope["name"].(string)
	kind, payload := "function", envelope["arguments"]
	if input, exists := envelope["input"]; exists {
		kind, payload = "custom", input
	}
	if text, ok := payload.(string); ok && kind == "function" {
		if err := decodeExcelToolJSON([]byte(text), &payload); err != nil {
			t.Fatal(err)
		}
	}
	nonce := excelHistoryNonce(native["call_id"].(string))
	arguments, err := excelEncodeToolOuter(opts.Protocol, nonce, name, kind, payload, opts.JSONRawFields)
	if err != nil {
		t.Fatal(err)
	}
	call := cloneExcelObject(native)
	call["arguments"] = arguments
	return call
}

func excelFixtureProtocolOutput(t *testing.T, req *http.Request, output []any) []any {
	t.Helper()
	converted := make([]any, 0, len(output))
	for _, value := range output {
		native, ok := value.(map[string]any)
		if !ok || native["type"] != "function_call" || !excelTransportName(excelCallQualifiedName(native)) {
			converted = append(converted, value)
			continue
		}
		var outer map[string]any
		if err := decodeExcelToolJSON([]byte(native["arguments"].(string)), &outer); err != nil {
			t.Fatal(err)
		}
		var envelope map[string]any
		code, ok := outer["code"].(string)
		if !ok {
			t.Fatal("fixture code must contain serialized tool calls")
		}
		if err := decodeExcelToolJSON([]byte(code), &envelope); err != nil {
			t.Fatal(err)
		}
		converted = append(converted, excelFixtureProtocolCall(t, req, native, envelope))
	}
	return converted
}

func excelFixturePromptCatalog(tools []any, protocol ExcelToolProtocol) []any {
	definitions := cloneExcelTools(tools)
	for _, value := range definitions {
		value.(map[string]any)["transport"] = map[string]any{"mode": string(protocol)}
	}
	return definitions
}

func excelFixtureProtocolDoneFrames(t *testing.T, native map[string]any, index int) string {
	t.Helper()
	return excelFrame(t, map[string]any{"type": "response.function_call_arguments.done", "output_index": index, "item_id": native["id"], "arguments": native["arguments"]}) + excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": index, "item": native})
}

func excelFixtureDecodeHistory(t *testing.T, call map[string]any, protocol ExcelToolProtocol) map[string]any {
	t.Helper()
	id, _ := call["call_id"].(string)
	value, err := excelDecodeToolOuter(call, excelToolOptions{Protocol: protocol, RequestNonce: excelHistoryNonce(id)})
	if err != nil {
		t.Fatal(err)
	}
	if raw, ok := value.(*excelRawToolEnvelope); ok {
		return raw.envelope
	}
	return value.(map[string]any)
}
