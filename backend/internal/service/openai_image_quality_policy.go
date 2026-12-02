package service

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	openAIImageQualityTopLevel = "quality"
	openAIImageQualityTool     = "tool.quality"
)

// RequestedReasoningEffort returns the selected inbound image quality or
// compatibility effort, before group policy and provider adaptation.
func (task *OpenAIImageTask) RequestedReasoningEffort() *string {
	if task == nil {
		return nil
	}
	return optionalTrimmedStringPtr(valueOfOpenAIImageString(task.originalQuality))
}

func valueOfOpenAIImageString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func isGPTImageQualityPolicyTask(task *OpenAIImageTask) bool {
	return task != nil && (IsGPTImageGenerationModel(task.Model) || IsGPTImageGenerationModel(task.RequestModel))
}

func captureOpenAIImageQualityInput(task *OpenAIImageTask) error {
	if task == nil || task.originalQuality != nil || !isGPTImageQualityPolicyTask(task) {
		return nil
	}
	var value, source string
	if task.Multipart || isOpenAITextMultipart(task.ContentType) {
		fields, err := openAIImageQualityMultipartFields(task.Body, task.ContentType)
		if err != nil {
			return err
		}
		for _, path := range []string{"quality", "reasoning.effort", "reasoning_effort"} {
			candidate := strings.TrimSpace(fields[path])
			if candidate != "" && (path == "quality" || isOpenAIImageCompatibilityEffort(candidate)) {
				value, source = candidate, path
				break
			}
		}
	} else {
		for _, candidate := range []struct {
			field  gjson.Result
			source string
		}{
			{gjson.GetBytes(task.Body, "quality"), openAIImageQualityTopLevel},
			{openAIImageResponsesBodyImageTool(task.Body).Get("quality"), openAIImageQualityTool},
			{gjson.GetBytes(task.Body, "reasoning.effort"), "reasoning.effort"},
			{gjson.GetBytes(task.Body, "reasoning_effort"), "reasoning_effort"},
		} {
			if candidate.field.Type != gjson.String {
				continue
			}
			trimmed := strings.TrimSpace(candidate.field.String())
			if trimmed == "" || (strings.HasPrefix(candidate.source, "reasoning") && !isOpenAIImageCompatibilityEffort(trimmed)) {
				continue
			}
			value, source = trimmed, candidate.source
			break
		}
	}
	// Programmatically constructed tasks can omit a serialized request body.
	if source == "" && strings.TrimSpace(task.Quality) != "" {
		value, source = strings.TrimSpace(task.Quality), openAIImageQualityTopLevel
	}
	task.originalQuality, task.originalQualitySource = &value, source
	task.qualityOriginalNativeOptions = task.HasNativeOptions
	if task.ReasoningEffortRequestModel == "" {
		task.ReasoningEffortRequestModel = strings.TrimSpace(task.Model)
	}
	task.qualityPolicyValue = value
	return nil
}

func isOpenAIImageCompatibilityEffort(value string) bool {
	_, known := reasoningEffortRank(value)
	return known || strings.EqualFold(value, "none") || strings.EqualFold(value, "auto")
}

// ApplyOpenAIImageTaskReasoningEffortPolicy is called before billing admission.
// Each call starts with the immutable inbound value, so group switches recompute
// policy without chaining mappings from a previous group or account attempt.
func ApplyOpenAIImageTaskReasoningEffortPolicy(task *OpenAIImageTask, maxEffort string, mappings []ReasoningEffortMapping, overLimit string) error {
	if task == nil {
		return fmt.Errorf("openai image task is required")
	}
	if IsOpenAIWebBackendSVGTask(task) && !task.Multipart {
		body, changed, err := ApplyOpenAIReasoningEffortPolicy(task.Body, maxEffort, mappings, overLimit)
		if err != nil {
			return err
		}
		if changed {
			task.Body = body
			task.bodyHash = hashOpenAIImageBody(body)
		}
		return nil
	}
	if !isGPTImageQualityPolicyTask(task) {
		return nil
	}
	if err := captureOpenAIImageQualityInput(task); err != nil {
		return err
	}
	original := valueOfOpenAIImageString(task.originalQuality)
	effective, changed := original, false
	// Automatic and omitted quality are not the mapping source `none`, and
	// cannot express a ceiling on the provider's automatic selection.
	if original != "" && !strings.EqualFold(original, "auto") {
		requestModel := strings.TrimSpace(task.ReasoningEffortRequestModel)
		if requestModel == "" {
			requestModel = resolveOpenAIImageTaskRequestModel(task)
		}
		var err error
		effective, changed, err = applyReasoningEffortValuePolicy(original, requestModel, maxEffort, mappings, overLimit)
		if err != nil {
			return err
		}
	}
	task.qualityPolicyValue, task.qualityPolicyChanged = effective, changed
	task.Quality = openAIImageTaskPolicyQuality(task)
	// Group routing may already have adapted this Images request to the
	// backend-only protocol. Preserve that admission decision while retaining
	// the raw input and policy result for accounting and later native adapters.
	if task.hasPromptBeforeClaritySuffix {
		task.Quality = ""
	}
	task.HasNativeOptions = task.qualityOriginalNativeOptions
	task.normalize()
	task.ImagesCapability = task.ToImagesRequest().RequiredCapability
	if task.hasPromptBeforeClaritySuffix {
		task.ImagesCapability = OpenAIImagesCapabilityBasic
	}
	return syncOpenAIImageTaskQualityBody(task)
}

func openAIImageTaskPolicyQuality(task *OpenAIImageTask) string {
	native := task.originalQualitySource == openAIImageQualityTopLevel || task.originalQualitySource == openAIImageQualityTool
	if native && !task.qualityPolicyChanged {
		return strings.TrimSpace(task.qualityPolicyValue)
	}
	return openAIImagePolicyQuality(task.qualityPolicyValue)
}

func openAIImagePolicyQuality(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "none":
		return ""
	case "minimal":
		return "low"
	default:
		return strings.TrimSpace(value)
	}
}

// PrepareOpenAIImageTaskQualityForUpstream applies only provider capability
// conversion, never group mappings. The returned task is local to one attempt.
func PrepareOpenAIImageTaskQualityForUpstream(task *OpenAIImageTask, model string, protocol OpenAIImageProtocol) (*OpenAIImageTask, error) {
	if task == nil {
		return nil, fmt.Errorf("openai image task is required")
	}
	prepared := cloneOpenAIImageTask(task)
	if !isGPTImageQualityPolicyTask(task) {
		return prepared, nil
	}
	if err := captureOpenAIImageQualityInput(prepared); err != nil {
		return nil, err
	}
	prepared.Quality = openAIImageTaskPolicyQuality(prepared)
	native := prepared.originalQualitySource == openAIImageQualityTopLevel || prepared.originalQualitySource == openAIImageQualityTool
	// An unchanged native quality still belongs to the established adapter.
	// Compatibility efforts and policy outputs must fit the final provider.
	if !native || prepared.qualityPolicyChanged {
		switch strings.ToLower(prepared.Quality) {
		case "xhigh", "max":
			if !openAIImageUpstreamSupportsExtendedQuality(model, protocol) {
				prepared.Quality = "high"
			}
		}
	}
	if err := syncOpenAIImageTaskQualityBody(prepared); err != nil {
		return nil, err
	}
	return prepared, nil
}

func openAIImageUpstreamSupportsExtendedQuality(model string, protocol OpenAIImageProtocol) bool {
	if protocol != OpenAIImageProtocolImages && protocol != OpenAIImageProtocolResponses && protocol != OpenAIImageProtocolChatCompletions {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "gpt-image-2.5-sunburst", "gpt-image-2.5-sunburst-2026-09-08",
		"gpt-image-2.5-flare", "gpt-image-2.5-flare-2026-09-08":
		return true
	default:
		return false
	}
}

func syncOpenAIImageTaskQualityBody(task *OpenAIImageTask) error {
	if len(task.Body) == 0 {
		return nil
	}
	body, contentType, err := rewriteOpenAIImageQualityBody(task.Body, task.ContentType, task.Quality, task.Downstream == OpenAIImageProtocolResponses)
	if err != nil {
		return err
	}
	task.Body, task.ContentType = body, contentType
	return nil
}

func rewriteOpenAIImageQualityBody(body []byte, contentType, quality string, responses bool) ([]byte, string, error) {
	if isOpenAITextMultipart(contentType) {
		return rewriteOpenAIImageQualityMultipart(body, contentType, quality)
	}
	if !gjson.ValidBytes(body) {
		return body, contentType, nil
	}
	paths := []string{"reasoning.effort", "reasoning_effort"}
	qualityPaths := []string{"quality"}
	if responses {
		var toolPaths []string
		for index, tool := range gjson.GetBytes(body, "tools").Array() {
			if strings.TrimSpace(tool.Get("type").String()) == "image_generation" {
				toolPaths = append(toolPaths, fmt.Sprintf("tools.%d.quality", index))
			}
		}
		if len(toolPaths) > 0 {
			qualityPaths = toolPaths
			paths = append(paths, "quality")
		}
	}
	var err error
	for _, path := range paths {
		body, err = sjson.DeleteBytes(body, path)
		if err != nil {
			return nil, "", err
		}
	}
	if reasoning := gjson.GetBytes(body, "reasoning"); reasoning.IsObject() && len(reasoning.Map()) == 0 {
		body, err = sjson.DeleteBytes(body, "reasoning")
		if err != nil {
			return nil, "", err
		}
	}
	for _, path := range qualityPaths {
		if quality == "" {
			body, err = sjson.DeleteBytes(body, path)
		} else {
			body, err = sjson.SetBytes(body, path, quality)
		}
		if err != nil {
			return nil, "", err
		}
	}
	return body, contentType, nil
}

func openAIImageQualityMultipartFields(body []byte, contentType string) (map[string]string, error) {
	fields := make(map[string]string)
	if len(body) == 0 {
		return fields, nil
	}
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, err
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch part.FormName() {
		case "quality", "reasoning.effort", "reasoning_effort", "reasoning":
			if part.FileName() == "" {
				value, readErr := io.ReadAll(io.LimitReader(part, 4096))
				if readErr != nil {
					return nil, readErr
				}
				if part.FormName() == "reasoning" {
					if effort := gjson.GetBytes(value, "effort"); effort.Type == gjson.String {
						fields["reasoning.effort"] = effort.String()
					}
				} else {
					fields[part.FormName()] = string(value)
				}
			}
		}
		_ = part.Close()
	}
	return fields, nil
}

func rewriteOpenAIImageQualityMultipart(body []byte, contentType, quality string) ([]byte, string, error) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, "", err
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var output bytes.Buffer
	writer := multipart.NewWriter(&output)
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", err
		}
		name := part.FormName()
		if part.FileName() == "" && (name == "quality" || name == "reasoning.effort" || name == "reasoning_effort") {
			_ = part.Close()
			continue
		}
		if part.FileName() == "" && name == "reasoning" {
			value, readErr := io.ReadAll(part)
			_ = part.Close()
			if readErr != nil {
				return nil, "", readErr
			}
			if gjson.ValidBytes(value) && gjson.ParseBytes(value).IsObject() {
				value, err = sjson.DeleteBytes(value, "effort")
				if err != nil {
					return nil, "", err
				}
				if len(gjson.ParseBytes(value).Map()) == 0 {
					continue
				}
			}
			if err := writer.WriteField(name, string(value)); err != nil {
				return nil, "", err
			}
			continue
		}
		dest, err := writer.CreatePart(part.Header)
		if err == nil {
			_, err = io.Copy(dest, part)
		}
		_ = part.Close()
		if err != nil {
			return nil, "", err
		}
	}
	if quality != "" {
		if err := writer.WriteField("quality", quality); err != nil {
			return nil, "", err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return output.Bytes(), writer.FormDataContentType(), nil
}
