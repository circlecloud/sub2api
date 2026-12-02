package service

import (
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

const openAIWebBackendRouteDisabledMessage = "openai web backend route disabled for account"

func ensureOpenAIWebBackendEnabled(account *Account) error {
	if !isOpenAIWebBackendRouteAccount(account) || !account.IsOpenAIWebBackendEnabled() {
		return fmt.Errorf(openAIWebBackendRouteDisabledMessage)
	}
	return nil
}

func ensureOpenAIWebBackendEnabledForOAuthAccount(account *Account) error {
	if account == nil {
		return nil
	}
	return ensureOpenAIWebBackendEnabled(account)
}

func ensureOpenAIImagesBackendEnabled(account *Account) error {
	return ensureOpenAIWebBackendEnabled(account)
}

func ensureOpenAIImagesBackendEnabledForOAuthAccount(account *Account) error {
	return ensureOpenAIWebBackendEnabledForOAuthAccount(account)
}

// IsOpenAIWebBackendSVGTask identifies explicit vector output with a text model.
// It does not turn ordinary text requests into image requests.
func IsOpenAIWebBackendSVGTask(task *OpenAIImageTask) bool {
	return task != nil && strings.EqualFold(strings.TrimSpace(task.OutputFormat), "svg") &&
		task.ExplicitModel && resolveOpenAIImageTaskRequestModel(task) != "" && !openAIImageTaskHasNativeModelIntent(task)
}

func openAIImageTaskHasNativeModelIntent(task *OpenAIImageTask) bool {
	if task == nil {
		return false
	}
	if model := openAIImageResponsesBodyImageTool(task.Body).Get("model"); model.Type == gjson.String && strings.TrimSpace(model.String()) != "" {
		return IsOpenAIImageGenerationModel(model.String()) || IsOpenAIImageGenerationModel(resolveOpenAIImageTaskRequestModel(task))
	}
	return IsOpenAIImageGenerationModel(task.Model) || IsOpenAIImageGenerationModel(resolveOpenAIImageTaskRequestModel(task))
}

func openAIImageTaskUsesSeparateToolModel(task *OpenAIImageTask) bool {
	if task == nil || task.Downstream != OpenAIImageProtocolResponses {
		return false
	}
	model := openAIImageResponsesBodyImageTool(task.Body).Get("model")
	return model.Type == gjson.String && strings.TrimSpace(model.String()) != "" && strings.TrimSpace(model.String()) != strings.TrimSpace(task.Model)
}

func openAIImageTaskHasNativeMappedModel(task *OpenAIImageTask, account *Account) bool {
	return task != nil && account != nil && IsOpenAIImageGenerationModel(account.GetMappedModel(resolveOpenAIImageTaskRequestModel(task)))
}

// IsOpenAIImageSpecialFormatRequest identifies explicit GIF/SVG generation
// options before the selected model or alias is resolved by existing routing.
func IsOpenAIImageSpecialFormatRequest(body []byte) bool {
	if !gjson.ValidBytes(body) {
		return false
	}
	tool := openAIImageResponsesBodyImageTool(body)
	format := gjson.GetBytes(body, "output_format")
	if !format.Exists() {
		format = tool.Get("output_format")
	}
	if format.Type != gjson.String || !isOpenAIImageAnimatedOrVectorFormat(format.String()) {
		return false
	}
	model := gjson.GetBytes(body, "model")
	if toolModel := tool.Get("model"); toolModel.Exists() {
		model = toolModel
	}
	return model.Type == gjson.String && strings.TrimSpace(model.String()) != ""
}

// IsOpenAIWebBackendSVGRequest is deliberately presence-sensitive: only an
// explicit SVG output request may enter image authorization with a text model.
func IsOpenAIWebBackendSVGRequest(body []byte) bool {
	if !gjson.ValidBytes(body) {
		return false
	}
	tool := openAIImageResponsesBodyImageTool(body)
	format := gjson.GetBytes(body, "output_format")
	if !format.Exists() {
		format = tool.Get("output_format")
	}
	model := gjson.GetBytes(body, "model")
	if toolModel := tool.Get("model"); toolModel.Exists() {
		model = toolModel
	}
	return format.Type == gjson.String && strings.EqualFold(strings.TrimSpace(format.String()), "svg") &&
		model.Type == gjson.String && strings.TrimSpace(model.String()) != "" && !IsOpenAIImageGenerationModel(model.String())
}

func openAIImagesRequestSupportsWebFormat(req *OpenAIImagesRequest) bool {
	if req == nil || !isOpenAIImageAnimatedOrVectorFormat(req.OutputFormat) {
		return false
	}
	task, err := OpenAIImagesRequestToTask(req, req.Body)
	if err != nil {
		return false
	}
	_, err = prepareOpenAIImageBackendRoutePlanTask(task)
	return err == nil
}

func validateOpenAIImageBackendFormatTask(task *OpenAIImageTask) error {
	if task == nil {
		return fmt.Errorf("parsed image task is required")
	}
	format := strings.ToLower(strings.TrimSpace(task.OutputFormat))
	// Check original JSON as well as parsed values so explicit null cannot become
	// omission. Native Images retains its own established parsing behavior.
	if !task.Multipart && gjson.ValidBytes(task.Body) {
		tool := openAIImageResponsesBodyImageTool(task.Body)
		if gjson.GetBytes(task.Body, "svg").Exists() || tool.Get("svg").Exists() || gjson.GetBytes(task.Body, "markup").Exists() || tool.Get("markup").Exists() {
			return fmt.Errorf("svg author options and markup require the native Images endpoint")
		}
		for _, name := range []string{"frame_count", "frame_duration_ms", "output_compression", "n"} {
			value := gjson.GetBytes(task.Body, name)
			if toolValue := tool.Get(name); name == "n" && toolValue.Exists() {
				value = toolValue
			} else if !value.Exists() {
				value = toolValue
			}
			if value.Exists() && (value.Type != gjson.Number || value.Float() != float64(value.Int())) {
				return fmt.Errorf("%s must be an integer", name)
			}
		}
	}
	if task.FrameCount != nil || task.FrameDurationMS != nil {
		if format != "gif" {
			return fmt.Errorf("frame_count and frame_duration_ms require output_format=gif")
		}
		if task.FrameCount != nil && (*task.FrameCount < 2 || *task.FrameCount > 120) {
			return fmt.Errorf("frame_count must be between 2 and 120 for WebBackend GIF")
		}
		if task.FrameDurationMS != nil && (*task.FrameDurationMS < 20 || *task.FrameDurationMS > 10000) {
			return fmt.Errorf("frame_duration_ms must be between 20 and 10000 for WebBackend GIF")
		}
	}
	if task.svgPresent || task.SVG != nil || task.MarkupUpload != nil || strings.TrimSpace(task.MarkupImageURL) != "" {
		return fmt.Errorf("svg author options and markup require the native Images endpoint")
	}
	if !isOpenAIImageAnimatedOrVectorFormat(format) {
		return nil
	}
	if task.Background != "" || task.Moderation != "" || task.InputFidelity != "" || task.Complexity != "" {
		return fmt.Errorf("WebBackend GIF/SVG does not support native background, moderation, input_fidelity or complexity controls")
	}
	if task.HasMask || task.MaskUpload != nil || task.MaskImageURL != "" {
		return fmt.Errorf("WebBackend GIF/SVG does not support mask editing")
	}
	if task.OutputCompression != nil && *task.OutputCompression != 100 {
		return fmt.Errorf("WebBackend GIF/SVG accepts only output_compression=100 or omission")
	}
	if task.imageUpscaleOriginal || (task.imageUpscaleOverride != nil && *task.imageUpscaleOverride) {
		return fmt.Errorf("GIF/SVG output does not support image upscaling")
	}
	if format == "svg" && !IsOpenAIWebBackendSVGTask(task) {
		return fmt.Errorf("WebBackend SVG requires an explicit text model or auto")
	}
	return nil
}
