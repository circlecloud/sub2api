package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func writeOpenAIImageBackendExecutionFailure(c *gin.Context, parsed *OpenAIImagesRequest, execution *openAIImageBackendExecutionResult, downstream OpenAIImageProtocol, cause error) error {
	if execution == nil {
		return cause
	}
	result, err := openAIImageResultFromBackendExecution(execution)
	if err != nil {
		return cause
	}
	task, err := OpenAIImagesRequestToTask(parsed, nil)
	if err != nil {
		return cause
	}
	task.Downstream = downstream
	if err := writeOpenAIImageBackendFailureEgress(c, task, result, downstream, cause); err != nil {
		return err
	}
	return cause
}

// Failed image attempts can still contain verified assets and measured tokens.
// Serialize them once, without a successful terminal or another HTTP header.
func writeOpenAIImageBackendFailureEgress(c *gin.Context, task *OpenAIImageTask, result *OpenAIImageResult, downstream OpenAIImageProtocol, cause error) error {
	if c == nil || task == nil || result == nil {
		return fmt.Errorf("missing image failure output context")
	}
	if OpenAIImageStreamErrorCommunicated(c) {
		return nil
	}
	public := openAIImageBackendTerminalError(nil, cause)
	errorFields := map[string]any{"type": public.ErrorType, "code": public.Code, "message": public.Message}
	var body []byte
	var err error
	if len(result.Images) > 0 {
		switch downstream {
		case OpenAIImageProtocolImages:
			body, err = BuildOpenAIImageImagesEgressBody(task, result)
		case OpenAIImageProtocolResponses:
			body, err = BuildOpenAIImageResponsesEgressBody(result, task)
		case OpenAIImageProtocolChatCompletions:
			body, err = BuildOpenAIImageChatCompletionsEgressBody(task, result)
		default:
			return fmt.Errorf("unsupported image failure downstream")
		}
	} else if downstream == OpenAIImageProtocolResponses {
		body, err = buildOpenAIResponsesNoImageFailedBody(result.ResponseID, resolveOpenAIImageResultModel(result), public.Message, result.Usage)
	} else {
		body = []byte(`{}`)
	}
	if err != nil {
		return err
	}
	body, err = sjson.SetBytes(body, "error", errorFields)
	if err != nil {
		return err
	}
	body, _ = sjson.SetBytes(body, "status", "failed")
	body, _ = sjson.SetBytes(body, "usage", buildOpenAIResponsesImageUsagePayload(result.Usage, 0))
	if downstream == OpenAIImageProtocolChatCompletions {
		body, _ = sjson.SetBytes(body, "usage", buildOpenAIImageChatCompletionsUsage(result))
		if len(result.Images) > 0 {
			body, _ = sjson.SetBytes(body, "choices.0.finish_reason", "error")
		}
	}
	if !task.Stream {
		if c.Writer.Written() {
			_, err = c.Writer.Write(body)
		} else {
			c.Data(public.StatusCode, "application/json; charset=utf-8", body)
		}
		if err == nil {
			MarkOpenAIImageStreamErrorCommunicated(c)
		}
		return err
	}
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
	if !c.Writer.Written() {
		c.Status(http.StatusOK)
	}
	if downstream == OpenAIImageProtocolResponses {
		if err = writeOpenAIResponsesImageSSEFailed(c, body); err == nil {
			MarkOpenAIImageStreamErrorCommunicated(c)
		}
		return err
	}
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return fmt.Errorf("streaming is not supported by response writer")
	}
	if len(result.Images) > 0 {
		if downstream == OpenAIImageProtocolImages {
			event := openAIImagesStreamPrefix(task.ToImagesRequest()) + ".completed"
			usage, _ := json.Marshal(buildOpenAIResponsesImageUsagePayload(result.Usage, 0))
			for index, artifact := range result.Images {
				b64, extractErr := extractOpenAIImageArtifactBase64(artifact)
				if extractErr != nil {
					return extractErr
				}
				url, extractErr := openAIImageImagesArtifactURL(task, artifact, b64)
				if extractErr != nil {
					return extractErr
				}
				payload, buildErr := buildOpenAIImagesStreamCompletedPayload(event, openAIResponsesImageResult{Result: b64, URL: url, OutputFormat: resolveOpenAIImageArtifactOutputFormat(task, artifact), Model: resolveOpenAIImageResultModel(result)}, task.ResponseFormat, 0, usage)
				if buildErr != nil {
					return buildErr
				}
				payload, _ = sjson.SetBytes(payload, "output_index", index)
				if err = (&OpenAIGatewayService{}).writeOpenAIImagesStreamEvent(c, flusher, event, payload); err != nil {
					return err
				}
			}
		} else {
			content := gjson.GetBytes(body, "choices.0.message.content").String()
			if err = writeOpenAIImageChatCompletionsSSEPayload(c, flusher, map[string]any{"id": gjson.GetBytes(body, "id").String(), "object": "chat.completion.chunk", "model": resolveOpenAIImageResultModel(result), "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": content}, "finish_reason": nil}}}); err != nil {
				return err
			}
		}
	}
	failure, _ := json.Marshal(map[string]any{"type": "error", "error": errorFields, "usage": json.RawMessage(gjson.GetBytes(body, "usage").Raw)})
	if err = (&OpenAIGatewayService{}).writeOpenAIImagesStreamEvent(c, flusher, "error", failure); err != nil {
		return err
	}
	_, err = io.WriteString(c.Writer, "data: [DONE]\n\n")
	if err == nil {
		MarkOpenAIImageStreamErrorCommunicated(c)
	}
	flusher.Flush()
	return err
}
