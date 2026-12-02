package service

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"unicode/utf8"
)

// Only scalar request properties belong in diagnostics. No request body, URL,
// prompt, account object, credentials or arbitrary provider errors are copied.
type OpenAIImageRequirementSummary struct {
	Size               string              `json:"size,omitempty"`
	RequestSizeTier    string              `json:"request_size_tier,omitempty"`
	OutputFormat       string              `json:"output_format,omitempty"`
	Background         string              `json:"background,omitempty"`
	ExplicitSize       bool                `json:"explicit_size"`
	ExplicitCount      bool                `json:"explicit_count"`
	Downstream         OpenAIImageProtocol `json:"downstream"`
	Stream             bool                `json:"stream"`
	Progressive        bool                `json:"progressive"`
	Count              int                 `json:"count"`
	PromptCharacters   int                 `json:"prompt_characters"`
	Attachments        int                 `json:"attachments"`
	KnownBytes         int64               `json:"known_bytes"`
	UnknownAttachments int                 `json:"unknown_attachments"`
	ImageInputs        int                 `json:"image_inputs"`
	FileInputs         int                 `json:"file_inputs"`
	Mask               bool                `json:"mask"`
	AccountBound       bool                `json:"account_bound"`
}

type OpenAIImageRouteDiagnostic struct {
	Protocol            OpenAIImageProtocol      `json:"protocol"`
	Capability          OpenAIEndpointCapability `json:"endpoint_capability,omitempty"`
	Reason              string                   `json:"reason,omitempty"`
	RequestSizeTier     string                   `json:"request_size_tier,omitempty"`
	GenerationSizeTier  string                   `json:"generation_size_tier,omitempty"`
	GenerationSizeKnown bool                     `json:"generation_size_known"`
	SizeProfile         string                   `json:"size_profile,omitempty"`
	SizeStage           string                   `json:"size_stage,omitempty"`
}

type OpenAIImageAccountDiagnostic struct {
	Routes                 []OpenAIImageRouteDiagnostic    `json:"routes,omitempty"`
	AccountID              int64                           `json:"account_id"`
	Priority               int                             `json:"priority"`
	Position               int                             `json:"position"`
	Outcome                string                          `json:"outcome"`
	Protocol               OpenAIImageProtocol             `json:"protocol,omitempty"`
	Capability             OpenAIEndpointCapability        `json:"endpoint_capability,omitempty"`
	Reason                 string                          `json:"reason,omitempty"`
	Adaptations            []ExcelImageParameterAdaptation `json:"adaptations,omitempty"`
	GenerationSizeTier     string                          `json:"generation_size_tier,omitempty"`
	GenerationSizeKnown    bool                            `json:"generation_size_known"`
	SizeProfile            string                          `json:"size_profile,omitempty"`
	HighestAllowedSizeTier string                          `json:"highest_allowed_size_tier,omitempty"`
	SizeBucket             string                          `json:"size_bucket,omitempty"`
	SizeFallbackReason     string                          `json:"size_fallback_reason,omitempty"`
}

type OpenAIImageSchedulingDiagnostics struct {
	Version         int                            `json:"version"`
	Request         OpenAIImageRequirementSummary  `json:"request"`
	Total           int                            `json:"total"`
	Compatible      int                            `json:"compatible"`
	Reasons         map[string]int                 `json:"reasons"`
	Accounts        []OpenAIImageAccountDiagnostic `json:"accounts,omitempty"`
	Attempts        []OpenAIImageAccountDiagnostic `json:"attempts,omitempty"`
	AttemptsTotal   int                            `json:"attempts_total"`
	Omitted         int                            `json:"omitted"`
	AttemptsOmitted int                            `json:"attempts_omitted"`
	Truncated       bool                           `json:"truncated"`
}
type openAIImageDiagnosticCollector struct {
	mu   sync.Mutex
	data OpenAIImageSchedulingDiagnostics
	seen map[int64]struct{}

	lastAccountID int64
	lastPlan      OpenAIImageRoutePlan
	lastRoutes    []OpenAIImageRouteDiagnostic
}

func (collector *openAIImageDiagnosticCollector) evaluated(account *Account, plan OpenAIImageRoutePlan, routes []OpenAIImageRouteDiagnostic) {
	if collector == nil || account == nil {
		return
	}
	collector.mu.Lock()
	defer collector.mu.Unlock()
	collector.lastAccountID, collector.lastPlan = account.ID, plan
	collector.lastRoutes = routes
}

type openAIImageDiagnosticContextKey struct{}

func WithOpenAIImageSchedulingDiagnostics(ctx context.Context, task *OpenAIImageTask) context.Context {
	if imageDiagnosticCollector(ctx) != nil || task == nil {
		return ctx
	}
	summary := OpenAIImageRequirementSummary{Downstream: task.Downstream, Stream: task.Stream, Progressive: task.PartialImages != nil && *task.PartialImages > 0, Count: task.N, PromptCharacters: utf8.RuneCountInString(task.Prompt), Mask: task.HasMask, AccountBound: task.OpenAIImagePreuploadBinding() != nil}
	safeOption := func(value string, allowed ...string) string {
		if value == "" {
			return ""
		}
		for _, option := range allowed {
			if value == option {
				return value
			}
		}
		return "other"
	}
	summary.RequestSizeTier, _ = classifyOpenAIImageRoutingTier(task.imageInputSize())
	summary.Size = safeOption(task.imageInputSize(), "1k", "2k", "4k", "1K", "2K", "4K", "auto", "1024x1024", "1536x1024", "1024x1536", "2048x2048", "4096x4096", "1280x720", "720x1280")
	if _, err := normalizeExcelImageSize(task.imageInputSize()); err == nil {
		summary.Size = task.imageInputSize()
	}
	summary.OutputFormat = safeOption(task.OutputFormat, "png", "jpeg", "webp")
	summary.Background = safeOption(task.Background, "auto", "opaque", "transparent")
	summary.ExplicitSize, summary.ExplicitCount = task.ExplicitSize, task.ExplicitN
	if inputs, err := collectOpenAIReferenceInputs(task.ToImagesRequest()); err == nil {
		summary.Attachments = len(inputs)
		for _, input := range inputs {
			if classifyOpenAIImagesMultipartReferenceField(input.FieldName) == "file" {
				summary.FileInputs++
			} else {
				summary.ImageInputs++
			}
			if input.Upload != nil {
				summary.KnownBytes += int64(len(input.Upload.Data))
			} else if file, known := fireFlyKnownReferenceFile(input); known {
				summary.KnownBytes += int64(len(file.Data))
			} else {
				summary.UnknownAttachments++
			}
		}
	}
	return context.WithValue(ctx, openAIImageDiagnosticContextKey{}, &openAIImageDiagnosticCollector{data: OpenAIImageSchedulingDiagnostics{Version: 1, Request: summary, Reasons: make(map[string]int)}, seen: make(map[int64]struct{})})
}

func imageDiagnosticCollector(ctx context.Context) *openAIImageDiagnosticCollector {
	if ctx == nil {
		return nil
	}
	collector, _ := ctx.Value(openAIImageDiagnosticContextKey{}).(*openAIImageDiagnosticCollector)
	return collector
}

func (collector *openAIImageDiagnosticCollector) account(account *Account, reason string, plan OpenAIImageRoutePlan, task *OpenAIImageTask) {
	if collector == nil || account == nil {
		return
	}
	// Bucket ordering and request-local wait scans are not hard exclusions.
	// Leave the account available for its later real compatibility evaluation.
	switch reason {
	case "image_size_bucket_mismatch", "image_size_scan_excluded", "image_size_preference_mismatch":
		return
	}
	collector.mu.Lock()
	defer collector.mu.Unlock()
	data := &collector.data
	if _, seen := collector.seen[account.ID]; seen {
		return
	}
	if len(collector.seen) < 4096 {
		collector.seen[account.ID] = struct{}{}
	}
	data.Total++
	if collector.lastAccountID == account.ID {
		plan = collector.lastPlan
	}
	outcome := "compatible"
	if reason != "" {
		outcome = "excluded"
		// Scheduler reasons are stable code identifiers; never accept free text.
		if len(reason) > 80 || strings.ContainsAny(reason, " \n\r\t:/") {
			reason = "image_route_incompatible"
		}
		if _, exists := data.Reasons[reason]; exists || len(data.Reasons) < 32 {
			data.Reasons[reason]++
		} else {
			data.Reasons["other"]++
		}
	} else {
		data.Compatible++
	}
	if len(data.Accounts) >= 24 {
		data.Omitted++
		data.Truncated = true
		return
	}
	entry := OpenAIImageAccountDiagnostic{AccountID: account.ID, Priority: account.Priority, Position: data.Total, Outcome: outcome, Protocol: plan.Upstream, Capability: plan.EndpointCapability, Reason: reason, GenerationSizeTier: plan.ImageGenerationSizeTier, GenerationSizeKnown: plan.ImageGenerationSizeTier != "", SizeProfile: plan.ImageSizeProfile, HighestAllowedSizeTier: openAIImageSizeTierOrder[openAIImageHighestAllowedRank(account)]}
	if collector.lastAccountID == account.ID {
		entry.Routes = append([]OpenAIImageRouteDiagnostic(nil), collector.lastRoutes...)
	}
	if reason == "" && account.IsBasispointsExcelShadow() && task != nil {
		entry.Adaptations, _ = adaptExcelImageParameters(cloneOpenAIImageTask(task))
	}
	data.Accounts = append(data.Accounts, entry)
}

func RecordOpenAIImageSchedulingAttempt(ctx context.Context, account *Account, plan OpenAIImageRoutePlan, outcome string) {
	collector := imageDiagnosticCollector(ctx)
	if collector == nil || account == nil {
		return
	}
	switch outcome {
	case "candidate", "selected", "waiting", "acquired", "wait_failed", "upstream_failed", "completed":
	default:
		return
	}
	collector.mu.Lock()
	defer collector.mu.Unlock()
	data := &collector.data
	data.AttemptsTotal++
	if len(data.Attempts) >= 16 {
		data.Attempts = data.Attempts[1:]
		data.AttemptsOmitted++
		data.Truncated = true
	}
	entry := OpenAIImageAccountDiagnostic{AccountID: account.ID, Priority: account.Priority, Position: data.AttemptsTotal, Outcome: outcome, Protocol: plan.Upstream, Capability: plan.EndpointCapability, GenerationSizeTier: plan.ImageGenerationSizeTier, GenerationSizeKnown: plan.ImageGenerationSizeTier != "", SizeProfile: plan.ImageSizeProfile, HighestAllowedSizeTier: openAIImageSizeTierOrder[openAIImageHighestAllowedRank(account)]}
	if pass, _ := ctx.Value(openAIImageSizePassCtxKey{}).(*openAIImageSizePass); pass != nil && pass.explicit {
		entry.SizeBucket = openAIImageSizeTierOrder[pass.rank]
		if len(pass.queuedIDs) > 0 {
			entry.SizeFallbackReason = "lower_bucket_or_candidate_busy"
		}
	}
	data.Attempts = append(data.Attempts, entry)
}

func OpenAIImageSchedulingDiagnosticSnapshot(ctx context.Context) *OpenAIImageSchedulingDiagnostics {
	collector := imageDiagnosticCollector(ctx)
	if collector == nil {
		return nil
	}
	collector.mu.Lock()
	defer collector.mu.Unlock()
	copy := collector.data
	copy.Accounts = append([]OpenAIImageAccountDiagnostic(nil), copy.Accounts...)
	copy.Attempts = append([]OpenAIImageAccountDiagnostic(nil), copy.Attempts...)
	copy.Reasons = make(map[string]int, len(collector.data.Reasons))
	for reason, count := range collector.data.Reasons {
		copy.Reasons[reason] = count
	}
	return &copy
}

// MergeOpsOpenAIAccountSelectFailure applies the queue's real byte budget before
// generic sanitization, retaining summary counts and the final attempt first.
func MergeOpsOpenAIAccountSelectFailure(body string, failure *OpsOpenAIAccountSelectFailure) string {
	if failure == nil {
		return body
	}
	copy := *failure
	copy.FailureDetail = SanitizeOpsErrorTextForQueue(copy.FailureDetail, 512)
	copy.Error = SanitizeOpsErrorTextForQueue(copy.Error, 512)
	copy.GroupRouteFailures = append([]APIKeyGroupFailure(nil), failure.GroupRouteFailures...)
	for i := range copy.GroupRouteFailures {
		copy.GroupRouteFailures[i].GroupName = SanitizeOpsErrorTextForQueue(copy.GroupRouteFailures[i].GroupName, 512)
	}
	if failure.ImageScheduling != nil {
		diagnostic := *failure.ImageScheduling
		diagnostic.Accounts = append([]OpenAIImageAccountDiagnostic(nil), diagnostic.Accounts...)
		diagnostic.Attempts = append([]OpenAIImageAccountDiagnostic(nil), diagnostic.Attempts...)
		copy.ImageScheduling = &diagnostic
	}
	body = strings.TrimSpace(body)
	merge := func() string {
		encoded, _ := json.Marshal(&copy)
		if body == "" {
			return string(encoded)
		}
		var object map[string]any
		if json.Unmarshal([]byte(body), &object) == nil && object != nil {
			object["openai_account_select_failure"] = json.RawMessage(encoded)
			merged, _ := json.Marshal(object)
			return string(merged)
		}
		return body + "\n\nopenai_account_select_failure=" + string(encoded)
	}
	for {
		merged := merge()
		if len(merged) <= OpsErrorLogQueueBodyMaxBytes {
			return merged
		}
		diagnostic := copy.ImageScheduling
		if diagnostic != nil && len(diagnostic.Accounts) > 0 {
			diagnostic.Accounts = diagnostic.Accounts[:len(diagnostic.Accounts)-1]
			diagnostic.Omitted++
			diagnostic.Truncated = true
			continue
		}
		if diagnostic != nil && len(diagnostic.Attempts) > 1 {
			diagnostic.Attempts = diagnostic.Attempts[1:]
			diagnostic.AttemptsOmitted++
			diagnostic.Truncated = true
			continue
		}
		if len(copy.GroupRouteFailures) > 1 {
			copy.GroupRouteFailures = copy.GroupRouteFailures[:len(copy.GroupRouteFailures)-1]
			copy.GroupRouteFailuresOmitted++
			continue
		}
		// Preserve a bounded readable original error when its body alone is huge.
		if len(body) > 1024 {
			original := SanitizeOpsErrorTextForQueue(body, 1024)
			encoded, _ := json.Marshal(map[string]any{"original_error": original, "original_error_truncated": true})
			body = string(encoded)
			continue
		}
		return merged
	}
}
