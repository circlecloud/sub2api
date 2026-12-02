package service

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/tidwall/gjson"
)

type openAIImageOutputCounter struct {
	seen            map[string]struct{}
	seenSizes       map[string]string
	seenActualSizes map[string]bool
	seenOrder       []string
	dataSizes       []string
	dataActualSizes []bool
	count           int
	maxDataCount    int
}

func newOpenAIImageOutputCounter() *openAIImageOutputCounter {
	return &openAIImageOutputCounter{
		seen:            make(map[string]struct{}),
		seenSizes:       make(map[string]string),
		seenActualSizes: make(map[string]bool),
	}
}

func (c *openAIImageOutputCounter) Count() int {
	if c == nil {
		return 0
	}
	if c.maxDataCount > c.count {
		return c.maxDataCount
	}
	return c.count
}

func (c *openAIImageOutputCounter) Sizes() []string {
	if c == nil {
		return nil
	}
	sizes := make([]string, 0, len(c.seenOrder))
	hasSize := false
	for _, key := range c.seenOrder {
		size := strings.TrimSpace(c.seenSizes[key])
		sizes = append(sizes, size)
		hasSize = hasSize || size != ""
	}
	if hasSize {
		return sizes
	}
	// Preserve unknown positions in a partially known list, while retaining nil
	// for wholly unknown outputs and the existing data-array fallback contract.
	if firstDisplayImageOutputSize(c.dataSizes) != "" {
		return append([]string(nil), c.dataSizes...)
	}
	return nil
}

func (c *openAIImageOutputCounter) AddJSONResponse(body []byte) {
	if c == nil || len(body) == 0 || !gjson.ValidBytes(body) {
		return
	}
	root := gjson.ParseBytes(body)
	c.addDataArray(root.Get("data"))
	c.addOutputArray(root.Get("output"))
	c.addOutputArray(root.Get("response.output"))
	c.addToolUsageImageCount(root)
}

func (c *openAIImageOutputCounter) AddSSEData(data []byte) {
	if c == nil || len(data) == 0 || strings.TrimSpace(string(data)) == "[DONE]" || !gjson.ValidBytes(data) {
		return
	}
	root := gjson.ParseBytes(data)
	c.addDataArray(root.Get("data"))
	c.addToolUsageImageCount(root)
	eventType := strings.TrimSpace(root.Get("type").String())
	switch eventType {
	case "response.output_item.done":
		c.addImageOutputItem(root.Get("item"))
	case "response.completed", "response.done":
		c.addOutputArray(root.Get("response.output"))
	case "image_generation.completed", "image_edit.completed", "image_generation.partial_succeeded":
		if item := root.Get("item"); item.Exists() {
			c.addImageOutputItem(item)
			return
		}
		if output := root.Get("output"); output.Exists() {
			c.addImageOutputItem(output)
			return
		}
		c.addImageOutputItem(root)
	}
}

func (c *openAIImageOutputCounter) AddSSEBody(body string) {
	if c == nil || strings.TrimSpace(body) == "" {
		return
	}
	forEachOpenAISSEDataPayload(body, c.AddSSEData)
}

func (c *openAIImageOutputCounter) addDataArray(data gjson.Result) {
	if !data.IsArray() {
		return
	}
	items := data.Array()
	imageCount := 0
	for _, item := range items {
		if !item.IsObject() {
			continue
		}
		hasImageOutput := strings.TrimSpace(item.Get("url").String()) != "" ||
			strings.TrimSpace(item.Get("b64_json").String()) != ""
		if !hasImageOutput {
			continue
		}
		if imageCount >= len(c.dataSizes) {
			c.dataSizes = append(c.dataSizes, "")
			c.dataActualSizes = append(c.dataActualSizes, false)
		}
		if size, actual := openAIImageOutputSize(item); size != "" && (c.dataSizes[imageCount] == "" || actual && !c.dataActualSizes[imageCount]) {
			c.dataSizes[imageCount] = size
			c.dataActualSizes[imageCount] = actual
		}
		imageCount++
	}
	if imageCount > c.maxDataCount {
		c.maxDataCount = imageCount
	}
}

func (c *openAIImageOutputCounter) addToolUsageImageCount(root gjson.Result) {
	for _, path := range []string{"tool_usage.image_gen.images", "response.tool_usage.image_gen.images"} {
		value := root.Get(path)
		if !value.Exists() {
			continue
		}
		count := int(value.Int())
		if count > c.maxDataCount {
			c.maxDataCount = count
		}
	}
}

func (c *openAIImageOutputCounter) addOutputArray(output gjson.Result) {
	if !output.IsArray() {
		return
	}
	output.ForEach(func(_, item gjson.Result) bool {
		c.addImageOutputItem(item)
		return true
	})
}

func (c *openAIImageOutputCounter) addImageOutputItem(item gjson.Result) {
	if !item.Exists() || !item.IsObject() {
		return
	}
	itemType := strings.TrimSpace(item.Get("type").String())
	if itemType == "message" {
		c.addImageOutputContent(item.Get("content"))
		return
	}
	if itemType == "output_image" || itemType == "image_url" {
		c.addImageOutputContentPart(item)
		return
	}
	if itemType != "" && itemType != "image_generation_call" && itemType != "image_generation.completed" && itemType != "image_edit.completed" && itemType != "image_generation.partial_succeeded" {
		return
	}
	if strings.Contains(strings.ToLower(item.Raw), "partial_image") {
		return
	}
	result := firstOpenAIImageOutputString(item, "result", "b64_json", "image_url.url", "image_url", "url", "data")
	if result == "" && itemType != "image_generation.completed" {
		return
	}
	c.addImageOutputByResult(item, result)
}

func (c *openAIImageOutputCounter) addImageOutputContent(content gjson.Result) {
	if !content.Exists() {
		return
	}
	if content.IsArray() {
		content.ForEach(func(_, part gjson.Result) bool {
			c.addImageOutputContentPart(part)
			return true
		})
		return
	}
	if content.IsObject() {
		c.addImageOutputContentPart(content)
	}
}

func (c *openAIImageOutputCounter) addImageOutputContentPart(part gjson.Result) {
	if !part.Exists() || !part.IsObject() {
		return
	}
	partType := strings.TrimSpace(part.Get("type").String())
	switch partType {
	case "output_image", "image_url":
		result := firstOpenAIImageOutputString(part, "image_url.url", "image_url", "url", "b64_json", "data", "result")
		if result == "" {
			return
		}
		c.addImageOutputByResult(part, result)
	}
}

func (c *openAIImageOutputCounter) addImageOutputByResult(item gjson.Result, result string) {
	key := firstOpenAIImageOutputString(item, "id", "call_id")
	if key == "" {
		key = hashOpenAIImageOutputResult(result)
	}
	if key == "" {
		return
	}
	size, actual := openAIImageOutputSize(item)
	if _, exists := c.seen[key]; exists {
		if size != "" && (strings.TrimSpace(c.seenSizes[key]) == "" || actual && !c.seenActualSizes[key]) {
			c.seenSizes[key] = size
			c.seenActualSizes[key] = actual
		}
		return
	}
	c.seen[key] = struct{}{}
	c.seenOrder = append(c.seenOrder, key)
	if size != "" {
		c.seenSizes[key] = size
		c.seenActualSizes[key] = actual
	}
	c.count++
}

// openAIImageOutputSize probes only inline image bytes; remote URLs are never fetched.
// The boolean distinguishes decoded pixels from upstream metadata for repeated final events.
func openAIImageOutputSize(item gjson.Result) (string, bool) {
	for _, path := range []string{"b64_json", "result", "image_url.url", "image_url", "url", "data"} {
		value := item.Get(path)
		if value.Type != gjson.String {
			continue
		}
		if size := detectOpenAIImageResultSize(value.String()); size != "" {
			return size, true
		}
	}
	return strings.TrimSpace(item.Get("size").String()), false
}

func firstOpenAIImageOutputString(value gjson.Result, paths ...string) string {
	for _, path := range paths {
		if v := strings.TrimSpace(value.Get(path).String()); v != "" {
			return v
		}
	}
	return ""
}

func hashOpenAIImageOutputResult(result string) string {
	result = strings.TrimSpace(result)
	if result == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(result))
	return hex.EncodeToString(sum[:])
}

func countOpenAIResponseImageOutputsFromJSONBytes(body []byte) int {
	counter := newOpenAIImageOutputCounter()
	counter.AddJSONResponse(body)
	return counter.Count()
}

func collectOpenAIResponseImageOutputSizesFromJSONBytes(body []byte) []string {
	counter := newOpenAIImageOutputCounter()
	counter.AddJSONResponse(body)
	return counter.Sizes()
}

func countOpenAIImageOutputsFromSSEBody(body string) int {
	counter := newOpenAIImageOutputCounter()
	counter.AddSSEBody(body)
	return counter.Count()
}

func collectOpenAIImageOutputSizesFromSSEBody(body string) []string {
	counter := newOpenAIImageOutputCounter()
	counter.AddSSEBody(body)
	return counter.Sizes()
}
