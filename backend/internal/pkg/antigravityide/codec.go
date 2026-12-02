package antigravityide

// PhysicalModelID applies only the aliases selected in the fixed source registry.
// Account/operator mappings belong to the service; unknown IDs are left intact.
func PhysicalModelID(model string) string {
	model = NormalizeModelID(model)
	if model == "gemini-3.8-flash" {
		return "gemini-3.8-flash-high"
	}
	return model
}

// NormalizePlan fills identifiers once, before any transport retry. Callers may
// supply account/session-scoped IDs and labels; those values are never replaced.
func NormalizePlan(plan V1InternalPlan) V1InternalPlan {
	plan.normalizationErr = nil
	plan.Model = PhysicalModelID(plan.Model)
	if plan.Intent == "" {
		switch plan.RequestType {
		case "web_search":
			plan.Intent = IntentWebSearch
		case "image_gen":
			plan.Intent = IntentImageGen
		case "checkpoint":
			plan.Intent = IntentCheckpoint
		default:
			if IsImageModel(plan.Model) {
				plan.Intent = IntentImageGen
			} else {
				plan.Intent = IntentAgent
			}
		}
	}
	if plan.RequestType == "" {
		plan.RequestType = string(plan.Intent)
	}
	if plan.UserAgent == "" {
		plan.UserAgent = "antigravity"
	}
	if plan.Intent == IntentWebSearch {
		plan.Model = webSearchFallbackModel
		plan.RequestID = ""
		return plan
	}
	if plan.Intent == IntentImageGen {
		if plan.RequestID == "" {
			plan.RequestID = buildImageGenRequestID()
		}
		return plan
	}
	if plan.SessionID == "" {
		plan.SessionID = defaultPlanSessionID(plan.Project)
	}
	if plan.Intent == IntentCheckpoint {
		if plan.RequestID == "" {
			plan.RequestID = buildAgentRequestID("checkpoint", "")
		}
		return plan
	}
	return normalizeAgentPlanIdentity(plan)
}

// PrepareMessages decodes Messages, resolves the source request intent, and
// returns both the wire body and its transport plan. Reuse both across retries.
func PrepareMessages(body []byte, plan V1InternalPlan, descriptors ...*ModelDescriptor) ([]byte, V1InternalPlan, error) {
	request, err := DecodeClientRequestAsForModel(ProtocolAnthropic, body, plan.Model)
	if err != nil {
		return nil, plan, err
	}
	if plan.Model == "" {
		plan.Model = PhysicalModelID(request.Model)
	}
	if plan.Intent == "" {
		plan.Intent = request.RequestIntent()
	}
	plan = NormalizePlan(plan)
	encoded, err := EncodeV1InternalRequest(request, plan, descriptors...)
	return encoded, plan, err
}
func EncodeMessages(body []byte, plan V1InternalPlan, descriptors ...*ModelDescriptor) ([]byte, error) {
	encoded, _, err := PrepareMessages(body, plan, descriptors...)
	return encoded, err
}

// PrepareGemini preserves native Gemini extension fields while applying the same
// IDE envelope, registry thinking, schema and signature-replay rules as Messages.
func PrepareGemini(body []byte, plan V1InternalPlan, descriptors ...*ModelDescriptor) ([]byte, V1InternalPlan, error) {
	return PrepareGeminiWithConnectionTestPolicy(body, plan, nil, descriptors...)
}

// PrepareGeminiWithConnectionTestPolicy applies trusted prepared test fields
// before generation planning. A nil policy uses ordinary native encoding.
func PrepareGeminiWithConnectionTestPolicy(body []byte, plan V1InternalPlan, policy *ConnectionTestPolicy, descriptors ...*ModelDescriptor) ([]byte, V1InternalPlan, error) {
	request, err := DecodeNativeGeminiRequest(body, plan.Model)
	if err != nil {
		return nil, plan, err
	}
	if plan.Model == "" {
		plan.Model = PhysicalModelID(request.Model)
	}
	plan = NormalizePlan(plan)
	if plan.Intent != IntentAgent {
		return nil, plan, nativeErr("native Gemini requests require agent intent")
	}
	encoded, err := encodeNativeGeminiRequestWithConnectionTestPolicy(request, plan, TransformOptions{}, matchingModelDescriptor(plan.Model, descriptors), policy)
	return encoded, plan, err
}
func EncodeGemini(body []byte, plan V1InternalPlan, descriptors ...*ModelDescriptor) ([]byte, error) {
	encoded, _, err := PrepareGemini(body, plan, descriptors...)
	return encoded, err
}

// AggregateGemini combines decoded upstream SSE frames into one native response.
// Usage is a sequence of cumulative snapshots, never a sum of token counters.
// Missing terminal metadata is an error, even when partial content was received.
// An optional true terminal argument carries an explicit [DONE] already checked
// by the caller's streaming processor; content and error checks still apply.
func AggregateGemini(frames []*V1InternalResponse, terminal ...bool) (*GeminiResponse, *ClaudeUsage, error) {
	state := &responseState{}
	result := &GeminiResponse{}
	candidates := map[int]int{}
	for _, frame := range frames {
		if frame == nil {
			continue
		}
		accepted := state.observe(frame)
		if state.Err() != nil {
			return nil, state.UsageSnapshot(), state.Err()
		}
		inner := &frame.Response
		result.extraFields = mergeResponseExtraFields(result.extraFields, inner.extraFields)
		if id := firstNonEmpty(frame.ResponseID, inner.ResponseID); id != "" {
			result.ResponseID = id
		}
		if version := firstNonEmpty(inner.ModelVersion, frame.ModelVersion); version != "" {
			result.ModelVersion = version
		}
		if inner.PromptFeedback != nil {
			result.PromptFeedback = inner.PromptFeedback
		}
		if !accepted {
			continue
		}
		for _, candidate := range inner.Candidates {
			position, ok := candidates[candidate.Index]
			if !ok {
				position = len(result.Candidates)
				candidates[candidate.Index] = position
				result.Candidates = append(result.Candidates, GeminiCandidate{Index: candidate.Index})
			}
			target := &result.Candidates[position]
			target.extraFields = mergeResponseExtraFields(target.extraFields, candidate.extraFields)
			if candidate.FinishReason != "" {
				target.FinishReason = candidate.FinishReason
			}
			if candidate.GroundingMetadata != nil {
				state.captureGrounding(&target.GroundingMetadata, candidate.GroundingMetadata)
			}
			if candidate.Content != nil {
				if target.Content == nil {
					target.Content = &GeminiContent{Role: candidate.Content.Role}
				}
				target.Content.extraFields = mergeResponseExtraFields(target.Content.extraFields, candidate.Content.extraFields)
				for _, part := range candidate.Content.Parts {
					target.Content.Parts = appendAggregatePart(target.Content.Parts, part)
				}
			}
		}
	}
	if len(terminal) > 0 && terminal[0] {
		state.terminal = true
	}
	if err := state.ValidateTerminal(); err != nil {
		return nil, state.UsageSnapshot(), err
	}
	usage := state.usage
	result.UsageMetadata = &usage
	return result, state.UsageSnapshot(), nil
}

func appendAggregatePart(parts []GeminiPart, part GeminiPart) []GeminiPart {
	if len(parts) > 0 && part.Text != "" && part.FunctionCall == nil && part.FunctionResponse == nil && part.InlineData == nil {
		last := &parts[len(parts)-1]
		if last.FunctionCall == nil && last.FunctionResponse == nil && last.InlineData == nil && last.Thought == part.Thought && last.ThoughtSignature == "" && part.ThoughtSignature == "" && len(last.extraFields) == 0 && len(part.extraFields) == 0 {
			last.Text += part.Text
			return parts
		}
	}
	return append(parts, part)
}
