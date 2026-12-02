package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/sjson"
)

func BuildOpenAIImageImagesEgressBody(task *OpenAIImageTask, result *OpenAIImageResult) ([]byte, error) {
	items, err := buildOpenAIImageImagesOutputItems(task, result)
	if err != nil {
		return nil, err
	}
	body, _, err := buildOpenAIImageImagesResponseBodyFromItems(items)
	if err == nil && result.CreatedAt > 0 {
		body, err = sjson.SetBytes(body, "created", result.CreatedAt)
	}
	if err == nil && result.UpstreamProtocol == OpenAIImageProtocolBackend {
		body, err = sjson.SetBytes(body, "usage", buildOpenAIResponsesImageUsagePayload(result.Usage, 0))
	}
	return body, err
}

func WriteOpenAIImageImagesEgress(c *gin.Context, task *OpenAIImageTask, result *OpenAIImageResult) error {
	if c == nil {
		return fmt.Errorf("missing request context")
	}
	if task == nil {
		return fmt.Errorf("openai image task is required")
	}
	if result == nil {
		return fmt.Errorf("openai image result is required")
	}

	if !task.Stream {
		body, err := BuildOpenAIImageImagesEgressBody(task, result)
		if err != nil {
			return err
		}
		if result.UpstreamProtocol == OpenAIImageProtocolExcel {
			c.Header("Content-Type", "application/json; charset=utf-8")
			c.Status(http.StatusOK)
			n, err := c.Writer.Write(body)
			if err == nil && n != len(body) {
				err = fmt.Errorf("Excel image response short write")
			}
			return err
		}
		c.Data(http.StatusOK, "application/json; charset=utf-8", body)
		return nil
	}

	if err := validateOpenAIImageEgressResult(result); err != nil {
		return err
	}
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return fmt.Errorf("streaming is not supported by response writer")
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	eventName := openAIImagesStreamPrefix(task.ToImagesRequest()) + ".completed"
	usageRaw := buildOpenAIImageStreamUsagePayload(len(result.Images))
	if result.UpstreamProtocol == OpenAIImageProtocolBackend {
		usageRaw, _ = json.Marshal(buildOpenAIResponsesImageUsagePayload(result.Usage, 0))
	}
	service := &OpenAIGatewayService{}
	for index, artifact := range result.Images {
		b64, err := extractOpenAIImageArtifactBase64(artifact)
		if err != nil {
			return fmt.Errorf("image artifact %d %w", index, err)
		}
		outputFormat := resolveOpenAIImageArtifactOutputFormat(task, artifact)
		url, err := openAIImageImagesArtifactURL(task, artifact, b64)
		if err != nil {
			return fmt.Errorf("image artifact %d %w", index, err)
		}
		payload, err := buildOpenAIImagesStreamCompletedPayload(eventName, openAIResponsesImageResult{
			Result:       b64,
			URL:          url,
			OutputFormat: outputFormat,
			Background:   strings.TrimSpace(task.Background),
			Quality:      strings.TrimSpace(task.Quality),
			Size:         openAIImageArtifactDeliverySize(task, artifact),
			Model:        resolveOpenAIImageResultModel(result),
		}, task.ResponseFormat, 0, usageRaw)
		if err != nil {
			return fmt.Errorf("image artifact %d %w", index, err)
		}
		if artifact.FrameCount > 0 {
			payload, _ = sjson.SetBytes(payload, "frame_count", artifact.FrameCount)
			payload, _ = sjson.SetBytes(payload, "frame_durations_ms", artifact.FrameDurationsMS)
		}
		payload, err = sjson.SetBytes(payload, "output_index", openAIImageArtifactStreamIndex(task, artifact, index))
		if err != nil {
			return fmt.Errorf("image artifact %d output index: %w", index, err)
		}
		if err := service.writeOpenAIImagesStreamEvent(c, flusher, eventName, payload); err != nil {
			return err
		}
	}
	if _, err := c.Writer.Write([]byte("data: [DONE]\n\n")); err != nil {
		return err
	}
	c.Writer.Flush()
	return nil
}

func buildOpenAIImageImagesOutputItems(task *OpenAIImageTask, result *OpenAIImageResult) ([]openAIImageOutputItem, error) {
	if task == nil {
		return nil, fmt.Errorf("openai image task is required")
	}
	if err := validateOpenAIImageEgressResult(result); err != nil {
		return nil, err
	}
	responseFormat := strings.ToLower(strings.TrimSpace(task.ResponseFormat))
	if responseFormat == "" {
		responseFormat = "b64_json"
	}

	items := make([]openAIImageOutputItem, 0, len(result.Images))
	for index, artifact := range result.Images {
		item := openAIImageOutputItem{
			RevisedPrompt:    strings.TrimSpace(artifact.RevisedPrompt),
			OutputFormat:     resolveOpenAIImageArtifactOutputFormat(task, artifact),
			FrameCount:       artifact.FrameCount,
			FrameDurationsMS: append([]int(nil), artifact.FrameDurationsMS...),
		}
		switch responseFormat {
		case "url":
			if result.UpstreamProtocol == OpenAIImageProtocolExcel && !isHTTPURL(artifact.PublicURL) {
				return nil, fmt.Errorf("Excel image URL output was not materialized")
			}
			url, err := openAIImageImagesArtifactURL(task, artifact, "")
			if err != nil {
				return nil, fmt.Errorf("image artifact %d %w", index, err)
			}
			item.URL = url
		default:
			b64, err := extractOpenAIImageArtifactBase64(artifact)
			if err != nil {
				return nil, fmt.Errorf("image artifact %d %w", index, err)
			}
			item.B64JSON = b64
		}
		items = append(items, item)
	}
	return items, nil
}

func openAIImageImagesArtifactURL(task *OpenAIImageTask, artifact OpenAIImageArtifact, fallbackBase64 string) (string, error) {
	if url := strings.TrimSpace(artifact.PublicURL); isHTTPURL(url) {
		return url, nil
	}
	if url := strings.TrimSpace(artifact.URL); isHTTPURL(url) {
		return url, nil
	}
	b64 := strings.TrimSpace(fallbackBase64)
	if b64 == "" {
		var err error
		b64, err = extractOpenAIImageArtifactBase64(artifact)
		if err != nil {
			return "", err
		}
	}
	return "data:" + resolveOpenAIImageArtifactMIMEType(task, artifact) + ";base64," + b64, nil
}

func buildOpenAIImageStreamUsagePayload(imageCount int) []byte {
	if imageCount <= 0 {
		return nil
	}
	payload, err := json.Marshal(map[string]int{"images": imageCount})
	if err != nil {
		return nil
	}
	return payload
}
