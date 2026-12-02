package service

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func buildOpenAIImageCodexUpstreamPayload(task *OpenAIImageTask, parsed *OpenAIImagesRequest, model string) ([]byte, string, error) {
	body, target, err := buildOpenAIImagesOAuthPayload(parsed, model)
	if err != nil {
		return nil, "", err
	}
	body, _, err = rewriteOpenAIImageUpstreamPartialBudget(task, body, "application/json", !usesCodexDirectImages(model))
	return body, target, err
}

// Responses GIF/SVG bridges buffer one native result while downstream SSE
// remains available. Public Images requests retain their existing wire contract.
func stripOpenAIImageNativeStreamingOptions(body []byte, contentType string) ([]byte, string, error) {
	if !isOpenAITextMultipart(contentType) {
		var err error
		for _, field := range []string{"stream", "partial_images"} {
			body, err = sjson.DeleteBytes(body, field)
			if err != nil {
				return nil, "", err
			}
		}
		return body, contentType, nil
	}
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
		if part.FileName() == "" && (part.FormName() == "stream" || part.FormName() == "partial_images") {
			_ = part.Close()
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
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return output.Bytes(), writer.FormDataContentType(), nil
}

// Derive the upstream allowance from the immutable downstream budget on every
// attempt. The remaining slot carries the original image before postprocessing.
func rewriteOpenAIImageUpstreamPartialBudget(task *OpenAIImageTask, body []byte, contentType string, responses bool) ([]byte, string, error) {
	if task != nil && isOpenAIImageAnimatedOrVectorFormat(task.OutputFormat) {
		if task.Downstream == OpenAIImageProtocolResponses {
			return stripOpenAIImageNativeStreamingOptions(body, contentType)
		}
		return body, contentType, nil
	}
	if task == nil || (task.imagePostProcessor == nil && task.imageUpstreamPartialImages == nil) || task.partialImageLimit() < 0 {
		return body, contentType, nil
	}
	budget := task.partialImageLimit()
	limit := budget
	if limit > 0 {
		limit--
	}
	if task.imageUpstreamPartialImages != nil {
		limit = max(0, *task.imageUpstreamPartialImages)
	}
	if responses {
		for index, tool := range gjson.GetBytes(body, "tools").Array() {
			if strings.TrimSpace(tool.Get("type").String()) != "image_generation" || (!tool.Get("partial_images").Exists() && budget == 0) {
				continue
			}
			var err error
			body, err = sjson.SetBytes(body, fmt.Sprintf("tools.%d.partial_images", index), limit)
			if err != nil {
				return nil, "", err
			}
		}
		return body, contentType, nil
	}
	if !isOpenAITextMultipart(contentType) {
		if !gjson.GetBytes(body, "partial_images").Exists() && budget == 0 {
			return body, contentType, nil
		}
		rewritten, err := sjson.SetBytes(body, "partial_images", limit)
		return rewritten, contentType, err
	}
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, "", err
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var output bytes.Buffer
	writer := multipart.NewWriter(&output)
	found := false
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", err
		}
		if part.FormName() == "partial_images" && part.FileName() == "" {
			found = true
			err = writer.WriteField("partial_images", strconv.Itoa(limit))
		} else {
			var dest io.Writer
			dest, err = writer.CreatePart(part.Header)
			if err == nil {
				_, err = io.Copy(dest, part)
			}
		}
		_ = part.Close()
		if err != nil {
			return nil, "", err
		}
	}
	if !found && budget > 0 {
		if err := writer.WriteField("partial_images", strconv.Itoa(limit)); err != nil {
			return nil, "", err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return output.Bytes(), writer.FormDataContentType(), nil
}
