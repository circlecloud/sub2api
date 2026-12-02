// Adapted from narrafork-unified-gateway internal/antigravity/agcore/gemini_native_rewrite.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"encoding/json"
	"strings"
)

// nativeReplayContents applies the canonical signature replay rules to native
// contents without re-encoding parts NUG does not touch:
//
//   - user (non-model) turns: thoughtSignature removed from every part — it is
//     only minted on model output;
//   - model turns: an unsigned thought part is dropped when it carries no text,
//     or when the turn has no real signature at all (cross-family history);
//   - Gemini target: the FIRST functionCall of a model turn with no really
//     signed call gets geminiUnsignedToolCallToken, else upstream 400s.
//
// A model "turn" is a maximal run of consecutive model contents, matching
// assistantTurnsWithRealSignature on the canonical side.
func nativeReplayContents(raw json.RawMessage, model string) (json.RawMessage, error) {
	var contents []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &contents); err != nil {
		return nil, nativeErr("contents must be an array of objects")
	}
	targetGemini := isGeminiPhysicalModel(model)

	type part = map[string]json.RawMessage
	parsed := make([][]part, len(contents))
	roles := make([]string, len(contents))
	for i, content := range contents {
		if content == nil {
			return nil, nativeErr("contents[%d] must be an object", i)
		}
		_ = json.Unmarshal(content["role"], &roles[i])
		roles[i] = strings.TrimSpace(roles[i])
		if err := json.Unmarshal(content["parts"], &parsed[i]); err != nil {
			return nil, nativeErr("contents[%d].parts must be an array of objects", i)
		}
	}

	turn := make([]int, len(contents))
	turnSigned := map[int]bool{}
	turnCallSigned := map[int]bool{}
	id := -1
	for i := range contents {
		if roles[i] == "model" {
			if i == 0 || roles[i-1] != "model" {
				id++
			}
			turn[i] = id
			for _, p := range parsed[i] {
				sig := partString(p, "thoughtSignature")
				if isRealThoughtSignature(sig) {
					turnSigned[id] = true
					if _, call := p["functionCall"]; call {
						turnCallSigned[id] = true
					}
				}
			}
		} else {
			turn[i] = -1
		}
	}

	callSeen := map[int]bool{}
	for i := range contents {
		model := roles[i] == "model"
		out := make([]part, 0, len(parsed[i]))
		for _, p := range parsed[i] {
			if p == nil {
				continue
			}
			sig := partString(p, "thoughtSignature")
			if !model {
				delete(p, "thoughtSignature")
				out = append(out, p)
				continue
			}
			thought := partBool(p, "thought")
			keep := targetGemini && turnSigned[turn[i]]
			if dropUnsignedThought(thought, sig, partString(p, "text"), keep) {
				continue
			}
			if _, call := p["functionCall"]; call {
				first := !callSeen[turn[i]]
				callSeen[turn[i]] = true
				if next := replayedCallSignature(sig, targetGemini, first, turnCallSigned[turn[i]]); next != sig {
					p["thoughtSignature"] = nativeJSON(next)
				}
			}
			out = append(out, p)
		}
		if len(out) == 0 {
			if model {

				contents[i] = nil
				continue
			}
			return nil, nativeErr("contents[%d] has no replayable parts", i)
		}
		contents[i]["parts"] = nativeJSON(out)
	}
	kept := make([]map[string]json.RawMessage, 0, len(contents))
	keptParts := make([][]part, 0, len(contents))
	toolRole := geminiToolResultRole(model)
	for i, c := range contents {
		if c == nil {
			continue
		}
		var ps []part
		_ = json.Unmarshal(c["parts"], &ps)

		if roles[i] != "model" && allPartsHave(ps, "functionResponse") {
			c["role"] = nativeJSON(toolRole)
		}

		if n := len(kept); n > 0 && string(kept[n-1]["role"]) == string(c["role"]) {
			prev := keptParts[n-1]
			if (allPartsHave(prev, "functionCall") && allPartsHave(ps, "functionCall")) ||
				(allPartsHave(prev, "functionResponse") && allPartsHave(ps, "functionResponse")) {
				merged := append(append([]part{}, prev...), ps...)
				keptParts[n-1] = merged
				kept[n-1]["parts"] = nativeJSON(merged)
				continue
			}
		}
		kept = append(kept, c)
		keptParts = append(keptParts, ps)
	}
	if len(kept) == 0 {
		return nil, nativeErr("contents has no replayable parts")
	}
	return json.Marshal(kept)
}

// allPartsHave reports whether every part carries key and nothing that would
// make it a mixed part (text/thought/inlineData alongside a call or response).
func allPartsHave(parts []map[string]json.RawMessage, key string) bool {
	if len(parts) == 0 {
		return false
	}
	for _, p := range parts {
		if _, ok := p[key]; !ok {
			return false
		}
		for _, other := range []string{"text", "inlineData", "functionCall", "functionResponse"} {
			if other == key {
				continue
			}
			if _, ok := p[other]; ok {
				return false
			}
		}
		if partBool(p, "thought") {
			return false
		}
	}
	return true
}

func partString(p map[string]json.RawMessage, key string) string {
	var s string
	if raw, ok := p[key]; ok {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

func partBool(p map[string]json.RawMessage, key string) bool {
	var b bool
	if raw, ok := p[key]; ok {
		_ = json.Unmarshal(raw, &b)
	}
	return b
}

// nativeApplyGenerationConfig rewrites the NUG-owned keys of generationConfig
// and forwards the rest (responseMimeType, responseSchema, seed, ...) verbatim.
//
// Ordinary requests discard client thinkingConfig and plan the caller's answer
// allowance from registry policy. A trusted connection-test policy instead
// supplies the complete validated configuration before that planning step.
func nativeApplyGenerationConfig(fields map[string]json.RawMessage, model string, descriptor *ModelDescriptor, policy *ConnectionTestPolicy) error {
	config := map[string]json.RawMessage{}
	if raw, ok := fields["generationConfig"]; ok && !isNullJSON(raw) {
		if err := json.Unmarshal(raw, &config); err != nil || config == nil {
			return nativeErr("generationConfig must be an object")
		}
	}
	delete(config, "thinkingConfig")
	requested := 0
	if raw, ok := config["maxOutputTokens"]; ok {
		if err := json.Unmarshal(raw, &requested); err != nil || requested < 0 {
			return nativeErr("generationConfig.maxOutputTokens must be a non-negative integer")
		}
	}
	_, hasTemp := config["temperature"]
	_, hasTopP := config["topP"]
	_, hasTopK := config["topK"]
	sampling := hasTemp || hasTopP || hasTopK

	if policy != nil {
		if IsGeminiReasoningModel(model) && sampling {
			return nativeErr("sampling controls are not supported by this reasoning model")
		}
		fields["generationConfig"] = nativeJSON(policy.GenerationConfig)
		return nil
	}
	if isGeminiPhysicalModel(model) {
		plan, err := planGeminiGenerationWithExact(model, requested, descriptor, false)
		if err != nil {
			return err
		}
		if IsGeminiReasoningModel(model) && sampling {
			return nativeErr("sampling controls are not supported by this reasoning model")
		}
		config["maxOutputTokens"] = nativeJSON(plan.maxOutputTokens)
		if plan.thinkingConfig != nil {
			config["thinkingConfig"] = nativeJSON(plan.thinkingConfig)
		}
	} else {

		c := CanonicalRequest{Model: model, MaxOutputTokens: requested}
		built, err := buildCanonicalAgentGenerationConfig(c, model, descriptor)
		if err != nil {
			return err
		}
		if IsGeminiReasoningModel(model) && sampling {
			return nativeErr("sampling controls are not supported by this reasoning model")
		}
		config["maxOutputTokens"] = nativeJSON(built.MaxOutputTokens)
		if built.ThinkingConfig != nil {
			config["thinkingConfig"] = nativeJSON(built.ThinkingConfig)
		}
	}
	encoded, err := marshalOrderedObject(config, []string{"maxOutputTokens", "temperature", "topP", "topK", "stopSequences", "thinkingConfig"})
	if err != nil {
		return err
	}
	fields["generationConfig"] = encoded
	return nil
}

// nativeApplyTools cleans every declaration schema and splits declarations one
// per tools element (the official shape). No declarations → the empty-tools
// shape with mode NONE, exactly as canonicalToGemini. toolConfig AUTO is the
// default and dropped (the official client never sends it); other modes stay.
func nativeApplyTools(fields map[string]json.RawMessage) error {
	var decls []map[string]any
	if raw, ok := fields["tools"]; ok && !isNullJSON(raw) {
		var tools []struct {
			FunctionDeclarations []map[string]any `json:"functionDeclarations"`
		}
		if err := json.Unmarshal(raw, &tools); err != nil {
			return nativeErr("tools must be an array of objects")
		}
		for _, t := range tools {
			decls = append(decls, t.FunctionDeclarations...)
		}
	}
	mode := ""
	if raw, ok := fields["toolConfig"]; ok && !isNullJSON(raw) {
		var tc struct {
			FunctionCallingConfig struct {
				Mode string `json:"mode"`
			} `json:"functionCallingConfig"`
		}
		if err := json.Unmarshal(raw, &tc); err != nil {
			return nativeErr("toolConfig must be an object")
		}
		mode = strings.ToUpper(strings.TrimSpace(tc.FunctionCallingConfig.Mode))
		if mode != "" && !validFunctionCallingMode(mode) {
			return nativeErr("toolConfig.functionCallingConfig.mode is invalid")
		}
	}
	if len(decls) == 0 {
		tools, config := noFunctionToolsShape()
		fields["tools"] = nativeJSON(tools)
		fields["toolConfig"] = nativeJSON(config)
		return nil
	}
	out := make([]map[string]any, 0, len(decls))
	for i, decl := range decls {
		name, _ := decl["name"].(string)
		if strings.TrimSpace(name) == "" {
			return nativeErr("functionDeclarations[%d].name is required", i)
		}
		for _, key := range []string{"parameters", "parametersJsonSchema"} {
			if schema, ok := decl[key].(map[string]any); ok {
				DeepCleanUndefined(schema)
				decl[key] = CleanJSONSchema(schema)
			}
		}
		out = append(out, map[string]any{"functionDeclarations": []map[string]any{decl}})
	}
	fields["tools"] = nativeJSON(out)
	if mode == "" || mode == "AUTO" {
		delete(fields, "toolConfig")
	}
	return nil
}

// nativeApplySystemInstruction merges the caller's systemInstruction text and
// prefixes the official prompt (unless disabled). Non-text system parts are not
// representable in the official one-part shape and are rejected.
func nativeApplySystemInstruction(fields map[string]json.RawMessage, model string, plan V1InternalPlan, opts TransformOptions) error {
	inner := GeminiRequest{}
	if raw, ok := fields["systemInstruction"]; ok && !isNullJSON(raw) {
		var si struct {
			Parts []map[string]json.RawMessage `json:"parts"`
		}
		if err := json.Unmarshal(raw, &si); err != nil {
			return nativeErr("systemInstruction must be a content object")
		}
		content := &GeminiContent{Role: "user"}
		for i, p := range si.Parts {
			for key := range p {
				if key != "text" {
					return nativeErr("systemInstruction part %d: only text parts are supported", i)
				}
			}
			if text := partString(p, "text"); text != "" {
				content.Parts = append(content.Parts, GeminiPart{Text: text})
			}
		}
		if len(content.Parts) > 0 {
			inner.SystemInstruction = content
		}
	}

	mergeSystemInstructionParts(&inner)
	if inner.SystemInstruction == nil {
		delete(fields, "systemInstruction")
		return nil
	}
	fields["systemInstruction"] = nativeJSON(inner.SystemInstruction)
	return nil
}
