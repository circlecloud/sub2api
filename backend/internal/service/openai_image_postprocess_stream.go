package service

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
)

// openAIImageStreamPostProcessor only retains image decisions, never text output.
// It replaces every terminal representation with the same final artifact.
type openAIImageStreamPostProcessor struct {
	task    *OpenAIImageTask
	storage OpenAIChatImageMaterializer
	images  map[string]OpenAIImageArtifact
	seen    map[string]map[[32]byte]bool
	ids     map[int]string
	partial map[string]int
	sent    map[string]int
	// Native Images streaming historically includes inline bytes alongside URLs.
	preserveNativeBase64 bool
}

func newOpenAIImageStreamPostProcessor(task *OpenAIImageTask, storage OpenAIChatImageMaterializer) *openAIImageStreamPostProcessor {
	if task == nil || (task.imagePostProcessor == nil && task.Downstream != OpenAIImageProtocolResponses && task.Downstream != OpenAIImageProtocolImages) {
		return nil
	}
	return &openAIImageStreamPostProcessor{task: task, storage: storage, images: map[string]OpenAIImageArtifact{}, seen: map[string]map[[32]byte]bool{}, ids: map[int]string{}, partial: map[string]int{}, sent: map[string]int{}}
}

func (p *openAIImageStreamPostProcessor) key(id string, index int) string {
	if id != "" {
		if p.ids[index] == "" {
			fallback := fmt.Sprintf("output:%d", index)
			p.sent[id] += p.sent[fallback]
			if p.partial[fallback] > p.partial[id] {
				p.partial[id] = p.partial[fallback]
			}
			if len(p.seen[fallback]) > 0 {
				if p.seen[id] == nil {
					p.seen[id] = map[[32]byte]bool{}
				}
				for fingerprint := range p.seen[fallback] {
					p.seen[id][fingerprint] = true
				}
				delete(p.seen, fallback)
			}
			delete(p.sent, fallback)
			delete(p.partial, fallback)
		}
		p.ids[index] = id
		return id
	}
	if known := p.ids[index]; known != "" {
		return known
	}
	return fmt.Sprintf("output:%d", index)
}

func (p *openAIImageStreamPostProcessor) Rewrite(data string, emit func(string) error) string {
	if p == nil {
		return data
	}
	var event map[string]any
	if json.Unmarshal([]byte(data), &event) != nil {
		return data
	}
	kind, _ := event["type"].(string)
	index := imageStreamInteger(event["output_index"])
	id, _ := event["item_id"].(string)
	if id == "" {
		id, _ = event["id"].(string)
	}
	if id == "" {
		id, _ = event["call_id"].(string)
	}
	if item, ok := event["item"].(map[string]any); ok {
		if itemID, _ := item["id"].(string); itemID != "" {
			id = itemID
		}
	}
	if _, indexed := event["output_index"]; !indexed && id != "" {
		index = -1
		for knownIndex, knownID := range p.ids {
			if knownID == id {
				index = knownIndex
				break
			}
		}
		if index < 0 {
			index = 0
			for p.ids[index] != "" {
				index++
			}
		}
	}
	key := p.key(id, index)
	if kind == "response.image_generation_call.partial_image" || kind == "image_generation.partial_image" || kind == "image_edit.partial_image" {
		if !p.allowUpstreamPreview(key) {
			return ""
		}
		fingerprint := sha256.Sum256([]byte(fmt.Sprint(event["partial_image_index"], "\x00", event["partial_image_b64"], event["b64_json"])))
		if p.seen[key][fingerprint] {
			return ""
		}
		if p.seen[key] == nil {
			p.seen[key] = map[[32]byte]bool{}
		}
		p.seen[key][fingerprint] = true
		event["partial_image_index"] = p.partial[key]
		p.sent[key]++
		p.partial[key]++
		encoded, err := json.Marshal(event)
		if err != nil {
			return ""
		}
		return string(encoded)
	}
	if p.task.imagePostProcessor == nil {
		return data
	}
	changed := false
	switch kind {
	case "response.output_item.added":
		if item, ok := event["item"].(map[string]any); ok && isOpenAIImagePostprocessItemType(item["type"]) {
			// Added is progress, never a validated final asset. Some upstreams
			// include a completed snapshot early; defer its bytes until done.
			for _, field := range []string{"result", "b64_json", "url", "image_url", "image_base64", "partial_image_b64"} {
				if _, exists := item[field]; exists {
					delete(item, field)
					changed = true
				}
			}
			if item["status"] == "completed" {
				item["status"] = "in_progress"
				changed = true
			}
		}
	case "response.output_item.done":
		if item, ok := event["item"].(map[string]any); ok && isOpenAIImagePostprocessItemType(item["type"]) {
			changed = p.rewriteImage(item, key, id, index, true, emit)
		}
	case "response.image_generation_call.completed":
		changed = p.rewriteImage(event, key, id, index, true, emit)
	case "response.completed", "response.done":
		if response, ok := event["response"].(map[string]any); ok {
			if output, ok := response["output"].([]any); ok {
				for i, value := range output {
					item, ok := value.(map[string]any)
					if !ok || !isOpenAIImagePostprocessItemType(item["type"]) {
						continue
					}
					itemID, _ := item["id"].(string)
					if p.rewriteImage(item, p.key(itemID, i), itemID, i, true, emit) {
						changed = true
					}
				}
			}
		}
	default:
		if (strings.HasPrefix(kind, "image_generation.") || strings.HasPrefix(kind, "image_edit.")) && strings.HasSuffix(kind, ".completed") {
			if _, hasIndex := event["output_index"]; !hasIndex && id == "" {
				key = fmt.Sprintf("native:%x", sha256.Sum256([]byte(fmt.Sprint(event["b64_json"], event["url"]))))
				p.partial[key] = p.partial["output:0"]
				p.sent[key] = p.sent["output:0"]
			}
			changed = p.rewriteImage(event, key, id, index, false, emit)
		}
	}
	if !changed {
		return data
	}
	encoded, err := json.Marshal(event)
	if err != nil {
		return data
	}
	return string(encoded)
}

func isOpenAIImagePostprocessItemType(value any) bool {
	return value == "image_generation_call" || value == "image_generation"
}

func imageStreamInteger(value any) int {
	if number, ok := value.(float64); ok {
		return int(number)
	}
	return 0
}

func (p *openAIImageStreamPostProcessor) allowUpstreamPreview(key string) bool {
	limit := p.task.partialImageLimit()
	if limit > 0 && p.task.imagePostProcessor != nil {
		limit-- // Reserve one slot for the complete original before processing.
	}
	return limit < 0 || p.sent[key] < limit
}

func (p *openAIImageStreamPostProcessor) allowPreview(key string) bool {
	limit := p.task.partialImageLimit()
	return limit < 0 || p.sent[key] < limit
}

func (p *openAIImageStreamPostProcessor) rewriteImage(item map[string]any, key, id string, index int, responses bool, emit func(string) error) bool {
	field := "b64_json"
	if responses {
		field = "result"
	}
	encoded, _ := item[field].(string)
	if encoded == "" && responses {
		if alternate, _ := item["b64_json"].(string); alternate != "" {
			field, encoded = "b64_json", alternate
		}
	}
	url, _ := item["url"].(string)
	if encoded == "" && url == "" {
		return false
	}
	final, exists := p.images[key]
	if !exists {
		format, _ := item["output_format"].(string)
		original := OpenAIImageArtifact{B64JSON: encoded, URL: url, OutputFormat: format}
		previewSent := false
		emitPreview := func(original OpenAIImageArtifact) {
			if previewSent || !p.allowPreview(key) {
				return
			}
			format := original.OutputFormat
			if preview, _ := extractOpenAIImageArtifactBase64(original); preview != "" && emit != nil {
				previewType := "image_generation.partial_image"
				previewField := "b64_json"
				if responses {
					previewType = "response.image_generation_call.partial_image"
					previewField = "partial_image_b64"
				} else if kind, _ := item["type"].(string); strings.HasPrefix(kind, "image_edit.") {
					previewType = "image_edit.partial_image"
				}
				event := map[string]any{"type": previewType, "output_index": index, "partial_image_index": p.partial[key], previewField: preview}
				if id != "" {
					event["item_id"] = id
				}
				if format != "" {
					event["output_format"] = format
				}
				payload, err := json.Marshal(event)
				if err == nil {
					_ = emit(string(payload))
				}
				p.partial[key]++
				p.sent[key]++
				previewSent = true
			}
		}
		final = p.task.imagePostProcessor.ProcessWithPreview(original, emitPreview)
		if p.task.imagePostProcessor.Err() != nil {
			return false
		}
		if shouldMaterializeOpenAIImageForObjectStorage(p.task.Downstream, p.task) && p.storage != nil {
			result := &OpenAIImageResult{Images: []OpenAIImageArtifact{final}}
			if p.storage.MaterializeChatImages(p.task.imagePostProcessor.ctx, p.task, result) == nil && len(result.Images) == 1 {
				final = result.Images[0]
			}
		}
		if p.task.imagePostProcessor != nil {
			bindAccountTestImageDeliveryMetadata(p.task.imagePostProcessor.ctx, []OpenAIImageArtifact{final})
		}
	}
	p.images[key] = final
	if strings.EqualFold(p.task.ResponseFormat, "url") {
		if outputURL, err := extractOpenAIImageArtifactURL(p.task, final); err == nil {
			item["url"] = outputURL
			delete(item, "result")
			delete(item, "b64_json")
			if p.preserveNativeBase64 && !responses {
				if encoded, err := extractOpenAIImageArtifactBase64(final); err == nil {
					item["b64_json"] = encoded
				}
			}
		}
	} else {
		if encoded, err := extractOpenAIImageArtifactBase64(final); err == nil {
			item[field] = encoded
			for _, alias := range []string{"result", "b64_json"} {
				if _, present := item[alias]; present {
					item[alias] = encoded
				}
			}
			delete(item, "url")
		}
	}
	if format := resolveOpenAIImageArtifactOutputFormat(p.task, final); format != "" {
		item["output_format"] = format
	}
	for _, field := range []string{"mime_type", "content_type"} {
		if _, present := item[field]; present {
			item[field] = resolveOpenAIImageArtifactMIMEType(p.task, final)
		}
	}
	if size := openAIImageArtifactDeliverySize(p.task, final); size != "" {
		item["size"] = size
		if width, height, ok := openAIImageUpscaleTarget(size); ok {
			if _, present := item["width"]; present {
				item["width"] = width
			}
			if _, present := item["height"]; present {
				item["height"] = height
			}
		}
	}
	return true
}
