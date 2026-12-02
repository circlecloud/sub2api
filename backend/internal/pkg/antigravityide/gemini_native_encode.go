// Adapted from narrafork-unified-gateway internal/antigravity/agcore/gemini_native_encode.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"bytes"
	"encoding/json"
	"strings"
)

// rawV1InternalRequest is the native envelope: the same header fields as
// V1InternalRequest (filled by v1InternalEnvelopeFor) with the inner request
// kept as an ordered raw object so unknown client fields survive.
type rawV1InternalRequest struct {
	Project     string          `json:"project"`
	RequestID   string          `json:"requestId,omitempty"`
	UserAgent   string          `json:"userAgent"`
	RequestType string          `json:"requestType,omitempty"`
	Model       string          `json:"model"`
	Request     json.RawMessage `json:"request"`
}

// EncodeNativeGeminiRequest builds the upstream v1internal body for a native
// Gemini request. plan must carry the credential-scoped project, trace ids and
// physical model exactly as doSingleProxy prepares them for the canonical path.
func EncodeNativeGeminiRequest(req *NativeGeminiRequest, plan V1InternalPlan, opts TransformOptions, descriptor *ModelDescriptor) ([]byte, error) {
	return encodeNativeGeminiRequestWithConnectionTestPolicy(req, plan, opts, descriptor, nil)
}

func encodeNativeGeminiRequestWithConnectionTestPolicy(req *NativeGeminiRequest, plan V1InternalPlan, opts TransformOptions, descriptor *ModelDescriptor, policy *ConnectionTestPolicy) ([]byte, error) {
	if err := validatePlanIdentity(plan); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, nativeErr("request is empty")
	}
	model := physicalModelForEncoding(req.Model, plan.Model)
	if model == "" {
		return nil, nativeErr("model is required")
	}
	if IsImageModel(model) {
		return nil, nativeErr("image models are not available on the Gemini endpoint; use /v1/responses")
	}
	if descriptor != nil && normalizeModelID(descriptor.PhysicalModel) != "" &&
		normalizeModelID(descriptor.PhysicalModel) != normalizeModelID(model) {
		descriptor = nil
	}
	fields := make(map[string]json.RawMessage, len(req.Fields)+4)
	for k, v := range req.Fields {
		fields[k] = v
	}

	contents, err := nativeReplayContents(fields["contents"], model)
	if err != nil {
		return nil, err
	}
	fields["contents"] = contents

	if err := validateConnectionTestPolicy(policy, model, IntentAgent, descriptor); err != nil {
		return nil, err
	}
	if err := nativeApplyGenerationConfig(fields, model, descriptor, policy); err != nil {
		return nil, err
	}
	if err := nativeApplyTools(fields); err != nil {
		return nil, err
	}
	if err := nativeApplySystemInstruction(fields, model, plan, opts); err != nil {
		return nil, err
	}
	if policy != nil {
		// Validate and clean ordinary declarations above, but do not invent the
		// empty-tools/NONE shape for a prepared test with no function tools.
		var tools []GeminiToolDeclaration
		if err := json.Unmarshal(fields["tools"], &tools); err != nil {
			return nil, err
		}
		if len(tools) == 1 && len(tools[0].FunctionDeclarations) == 0 {
			delete(fields, "tools")
		}
		delete(fields, "systemInstruction")
		if policy.SystemInstruction != nil {
			fields["systemInstruction"] = nativeJSON(connectionTestSystem(policy.SystemInstruction))
		}
		delete(fields, "toolConfig")
		if policy.ToolConfig != nil {
			fields["toolConfig"] = nativeJSON(policy.ToolConfig)
		}
	}

	if sid := strings.TrimSpace(plan.SessionID); sid != "" {
		fields["sessionId"] = nativeJSON(sid)
	}
	labels := agentRequestLabels(plan, model, descriptor)
	if len(labels) > 0 {
		fields["labels"] = nativeJSON(labels)
	}

	inner, err := marshalOrderedObject(fields, nativeInnerKeyOrder)
	if err != nil {
		return nil, err
	}
	header := v1InternalEnvelopeFor(plan, string(IntentAgent), model, strings.TrimSpace(plan.RequestID))
	return json.Marshal(rawV1InternalRequest{
		Project: header.Project, RequestID: header.RequestID, UserAgent: header.UserAgent,
		RequestType: header.RequestType, Model: header.Model, Request: inner,
	})
}

// nativeInnerKeyOrder is the captured inner key order (AGCAP-20261104 agent):
// contents, systemInstruction, generationConfig, sessionId, tools, labels. Keys
// NUG does not know follow in sorted order so the output is deterministic.
var nativeInnerKeyOrder = []string{"contents", "systemInstruction", "generationConfig", "sessionId", "tools", "toolConfig", "labels"}

func nativeJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func marshalOrderedObject(fields map[string]json.RawMessage, order []string) (json.RawMessage, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	written := map[string]bool{}
	first := true
	write := func(key string, value json.RawMessage) error {
		if !first {
			buf.WriteByte(',')
		}
		first = false
		k, err := json.Marshal(key)
		if err != nil {
			return err
		}
		buf.Write(k)
		buf.WriteByte(':')
		var compact bytes.Buffer
		if err := json.Compact(&compact, value); err != nil {
			return nativeErr("a request field is not valid JSON")
		}
		buf.Write(compact.Bytes())
		written[key] = true
		return nil
	}
	for _, key := range order {
		if v, ok := fields[key]; ok {
			if err := write(key, v); err != nil {
				return nil, err
			}
		}
	}
	rest := make([]string, 0, len(fields))
	for key := range fields {
		if !written[key] {
			rest = append(rest, key)
		}
	}
	sortStrings(rest)
	for _, key := range rest {
		if err := write(key, fields[key]); err != nil {
			return nil, err
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
