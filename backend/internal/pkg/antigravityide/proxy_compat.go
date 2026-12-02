// Adapted from narrafork-unified-gateway internal/antigravity/agcore/proxy_compat.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"encoding/json"
	"fmt"
)

func encodeCanonicalProxyRequest(req *CanonicalRequest, plan V1InternalPlan, opts TransformOptions, descriptor *ModelDescriptor) ([]byte, error) {
	if req == nil {
		return nil, fmt.Errorf("canonical request is nil")
	}
	copyReq := *req
	copyReq.System = append([]CanonicalPart(nil), req.System...)
	copyReq.Messages = append([]CanonicalMessage(nil), req.Messages...)
	copyReq.Tools = append([]CanonicalTool(nil), req.Tools...)
	physicalModel := physicalModelForEncoding(copyReq.Model, plan.Model)
	if opts.EnableIdentityPatch || opts.EnableMCPXML {
		compatOpts := opts
		if IsImageModel(physicalModel) {

			compatOpts.EnableMCPXML = false
			tools := copyReq.Tools
			copyReq.Tools = nil
			applyLegacySystemCompatibility(&copyReq, plan.Model, compatOpts)
			copyReq.Tools = tools
		} else {
			applyLegacySystemCompatibility(&copyReq, plan.Model, compatOpts)
		}
	}
	v1, err := planV1InternalRequest(&copyReq, plan, descriptor, opts)
	if err != nil {
		return nil, err
	}
	return json.Marshal(v1)
}

func encodeCanonicalRequest(req *CanonicalRequest, plan V1InternalPlan) ([]byte, error) {
	return encodeCanonicalProxyRequest(req, plan, TransformOptions{}, nil)
}

// MinimalAgentProbeRequest builds the smallest agent conversation that the
// ordinary encoder accepts, for callers that need to observe how the upstream
// reacts to a credential rather than to obtain a completion.
//
// It lives beside the production encoder, and is deliberately NOT a second
// request builder: the caller passes the result to EncodeCredentialRequest, the
// same function the proxy uses. A probe whose wire shape differs from real
// traffic can be accepted or refused for reasons real traffic never hits, which
// makes its verdict meaningless — that is exactly how the first version of the
// account-verification probe failed in production.
//
// maxOutputTokens is the caller's answer allowance. Note that a very small value
// is not merely a cheaper request, it is a DIFFERENT one:
// buildCanonicalAgentGenerationConfig refuses any Claude/GPT-OSS model whose
// registry thinking budget is >= the requested max, so max=1 encodes fine for
// Gemini and fails outright for those families. Callers that must work across
// families either pass 0 (use the model's own limit) or restrict themselves to a
// family the value is valid for.
const preserveExactMaxOutputMetadataKey = "_nug_preserve_exact_max_output"

// HasPreserveExactMaxOutput reports whether req opts out of thinking-pool
// maxOutputTokens expansion.
func HasPreserveExactMaxOutput(req CanonicalRequest) bool {
	if len(req.Metadata) == 0 {
		return false
	}
	raw, ok := req.Metadata[preserveExactMaxOutputMetadataKey]
	if !ok {
		return false
	}
	var preserve bool
	return json.Unmarshal(raw, &preserve) == nil && preserve
}

// Legacy prompt compatibility is opt-in. Even when enabled, caller-provided
// system parts are retained and ordinary tools are never replaced.
func applyLegacySystemCompatibility(req *CanonicalRequest, model string, opts TransformOptions) {
	if req == nil {
		return
	}
	blocks := make([]SystemBlock, 0, len(req.System))
	for _, part := range req.System {
		if part.Kind == PartText && part.Text != "" {
			blocks = append(blocks, SystemBlock{Type: "text", Text: part.Text})
		}
	}
	raw, _ := json.Marshal(blocks)
	legacyTools := make([]ClaudeTool, 0, len(req.Tools))
	for _, tool := range req.Tools {
		legacyTools = append(legacyTools, ClaudeTool{Name: tool.Name, Type: tool.Type})
	}
	instruction := buildSystemInstruction(raw, model, opts, legacyTools)
	if instruction == nil {
		return
	}
	parts := make([]CanonicalPart, 0, len(instruction.Parts))
	for _, part := range instruction.Parts {
		if part.Text != "" {
			parts = append(parts, CanonicalPart{Kind: PartText, Text: part.Text})
		}
	}
	req.System = parts
}
