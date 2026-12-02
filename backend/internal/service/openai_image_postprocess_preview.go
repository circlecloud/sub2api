package service

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Buffered protocol bridges emit previews before image processing. Responses
// previews wait for final item identities so out-of-order events keep their image.
type openAIImagePreviewEmitter struct {
	c            *gin.Context
	task         *OpenAIImageTask
	mu           *sync.Mutex
	pw           *OpenAIResponsesImageProgressWriter
	pending      map[string][]OpenAIImageArtifact
	pendingBytes int64
	pendingLimit int64
	pendingItems int

	nextPartial  map[int]int
	itemIDs      map[int]string
	complete     map[int]map[[32]byte]bool
	disconnected bool
}

func newOpenAIImagePreviewEmitter(c *gin.Context, task *OpenAIImageTask, readLimit ...int64) *openAIImagePreviewEmitter {
	limit := resolveUpstreamResponseReadLimit(nil)
	if len(readLimit) > 0 && readLimit[0] > 0 {
		limit = readLimit[0]
	}
	e := &openAIImagePreviewEmitter{c: c, task: task, mu: &sync.Mutex{}, pending: map[string][]OpenAIImageArtifact{}, pendingLimit: limit, pendingItems: max(1, task.N), nextPartial: map[int]int{}, itemIDs: map[int]string{}, complete: map[int]map[[32]byte]bool{}}
	if task.Downstream == OpenAIImageProtocolResponses {
		e.pw = OpenAIResponsesImageProgressWriterFromContext(c.Request.Context())
		if e.pw != nil {
			e.mu = &e.pw.mu
		}
	}
	return e
}

func (e *openAIImagePreviewEmitter) startKeepalive(interval time.Duration) func() {
	if interval <= 0 {
		return func() {}
	}
	done := make(chan struct{})
	var once sync.Once
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				e.mu.Lock()
				if !e.disconnected {
					// Start a valid SSE response before the first heartbeat.
					e.headers()
					if _, err := io.WriteString(e.c.Writer, ":\n\n"); err != nil {
						e.disconnect()
					} else {
						e.c.Writer.Flush()
					}
				}
				e.mu.Unlock()
			}
		}
	}()
	return func() { once.Do(func() { close(done); wg.Wait() }) }
}

func (e *openAIImagePreviewEmitter) emitUpscaleStage(started bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.disconnected {
		return
	}
	e.headers()
	kind := "image_upscale.finished"
	if started {
		kind = "image_upscale.started"
	}
	p := e.task.imagePostProcessor
	if err := writeOpenAIResponsesImageSSEEvent(e.c, kind, map[string]any{"type": kind, "target_width": p.width, "target_height": p.height}); err != nil {
		e.disconnect()
	}
}

func (e *openAIImagePreviewEmitter) disconnect() {
	e.disconnected = true
	e.task.imagePostProcessor.Cancel()
}

func (e *openAIImagePreviewEmitter) headers() {
	if !e.c.Writer.Written() {
		e.c.Header("Content-Type", "text/event-stream")
		e.c.Header("Cache-Control", "no-cache")
		e.c.Header("X-Accel-Buffering", "no")
		e.c.Status(http.StatusOK)
	}
}

func openAIImageArtifactStreamIndex(task *OpenAIImageTask, artifact OpenAIImageArtifact, fallback int) int {
	if task != nil && task.Downstream == OpenAIImageProtocolImages && artifact.sourceOutputIndex != nil {
		return *artifact.sourceOutputIndex
	}
	return fallback
}

func (e *openAIImagePreviewEmitter) emit(artifact OpenAIImageArtifact, index int, full bool) {
	if e == nil || e.task.partialImageLimit() == 0 {
		return
	}
	if full {
		index = openAIImageArtifactStreamIndex(e.task, artifact, index)
	}
	encoded, err := extractOpenAIImageArtifactBase64(artifact)
	if err != nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.disconnected {
		return
	}
	limit := e.task.partialImageLimit()
	if !full && limit > 0 && e.task.imagePostProcessor != nil {
		limit-- // Preserve the complete-original preview slot.
	}
	if limit >= 0 && e.nextPartial[index] >= limit {
		return
	}
	if full {
		key := sha256.Sum256([]byte(encoded))
		if e.complete[index][key] {
			return
		}
		if e.complete[index] == nil {
			e.complete[index] = map[[32]byte]bool{}
		}
		e.complete[index][key] = true
	}
	e.headers()
	kind := openAIImagesStreamPrefix(e.task.ToImagesRequest()) + ".partial_image"
	field := "b64_json"
	outputIndex := index
	payload := map[string]any{}
	if e.task.Downstream == OpenAIImageProtocolResponses {
		kind = "response.image_generation_call.partial_image"
		field = "partial_image_b64"
		if e.pw != nil {
			if err := e.pw.ensureCreatedLocked(); err != nil {
				e.disconnect()
				return
			}
			if index == 0 {
				if err := e.pw.ensureImageGenerationItemLocked(); err != nil {
					e.disconnect()
					return
				}
				e.itemIDs[index] = e.pw.imageItemID
			}
			outputIndex++
		}
		if e.itemIDs[index] == "" {
			e.itemIDs[index] = "ig_" + strings.ReplaceAll(uuid.NewString(), "-", "")
			if err := writeOpenAIResponsesImageSSEEvent(e.c, "response.output_item.added", map[string]any{"type": "response.output_item.added", "output_index": outputIndex, "item": map[string]any{"id": e.itemIDs[index], "type": "image_generation_call", "status": "in_progress", "result": ""}}); err != nil {
				e.disconnect()
				return
			}
		}
		payload["item_id"] = e.itemIDs[index]
	}
	payload["type"], payload[field], payload["output_index"], payload["partial_image_index"] = kind, encoded, outputIndex, e.nextPartial[index]
	e.nextPartial[index]++
	if format := resolveOpenAIImageArtifactOutputFormat(e.task, artifact); format != "" {
		payload["output_format"] = format
	}
	if err := writeOpenAIResponsesImageSSEEvent(e.c, kind, payload); err != nil {
		e.disconnect()
	}
}

func openAIImagePreviewIdentity(itemID string, outputIndex *int) string {
	if itemID != "" {
		return "item:" + itemID
	}
	if outputIndex != nil {
		return fmt.Sprintf("index:%d", *outputIndex)
	}
	return ""
}

// bindFinalImages preserves final array order. Images keeps unique upstream
// indices; Responses exposes final output positions. Item IDs disambiguate
// missing or reused indices without assigning images by preview arrival order.
func (e *openAIImagePreviewEmitter) bindFinalImages(images []OpenAIImageArtifact) {
	if e == nil {
		return
	}
	e.mu.Lock()
	pending := e.pending
	e.pending = nil
	e.pendingBytes = 0
	e.mu.Unlock()
	indexCounts := make(map[int]int)
	for _, image := range images {
		if image.sourceOutputIndex != nil {
			indexCounts[*image.sourceOutputIndex]++
		}
	}
	usedIndices := make(map[int]bool)
	if e.task.Downstream == OpenAIImageProtocolImages {
		for index, count := range indexCounts {
			if count == 1 {
				usedIndices[index] = true
			}
		}
	}
	for index, image := range images {
		streamIndex := index
		if e.task.Downstream == OpenAIImageProtocolImages {
			if image.sourceOutputIndex != nil && indexCounts[*image.sourceOutputIndex] == 1 {
				streamIndex = *image.sourceOutputIndex
			} else {
				for usedIndices[streamIndex] {
					streamIndex++
				}
				usedIndices[streamIndex] = true
			}
			images[index].sourceOutputIndex = &streamIndex
		}
		key := openAIImagePreviewIdentity(image.sourceItemID, image.sourceOutputIndex)
		if image.sourceItemID == "" && image.sourceOutputIndex != nil && indexCounts[*image.sourceOutputIndex] == 1 {
			// Some upstreams omit IDs in the final snapshot. Use an index only
			// when exactly one preview identity claims it.
			candidate, matches := "", 0
			for pendingKey, previews := range pending {
				if len(previews) > 0 && previews[0].sourceOutputIndex != nil && *previews[0].sourceOutputIndex == *image.sourceOutputIndex {
					candidate, matches = pendingKey, matches+1
				}
			}
			if matches == 1 {
				key = candidate
			}
		}
		for _, preview := range pending[key] {
			e.emit(preview, streamIndex, false)
		}
		delete(pending, key)
		// An ID-less preview can be matched by index only when it is unique.
		if image.sourceItemID != "" && image.sourceOutputIndex != nil && indexCounts[*image.sourceOutputIndex] == 1 {
			key = openAIImagePreviewIdentity("", image.sourceOutputIndex)
			for _, preview := range pending[key] {
				e.emit(preview, streamIndex, false)
			}
			delete(pending, key)
		}
	}
}

func (e *openAIImagePreviewEmitter) observe(data string) {
	if e == nil || !gjson.Valid(data) {
		return
	}
	value := gjson.Parse(data)
	kind := value.Get("type").String()
	index, hasIndex := boundedJSONNonNegativeInt(value.Get("output_index"))
	switch kind {
	case "response.image_generation_call.partial_image", "image_generation.partial_image", "image_edit.partial_image":
		encoded := value.Get("partial_image_b64").String()
		if kind != "response.image_generation_call.partial_image" {
			encoded = value.Get("b64_json").String()
			if e.task.Downstream == OpenAIImageProtocolImages && strings.TrimSpace(value.Get("item_id").String()) == "" {
				e.emit(OpenAIImageArtifact{B64JSON: encoded, OutputFormat: value.Get("output_format").String()}, index, false)
				return
			}
		}
		limit := e.task.partialImageLimit()
		if e.task.imagePostProcessor != nil && limit > 0 {
			limit--
		}
		if limit == 0 {
			return
		}
		var outputIndex *int
		if hasIndex {
			outputIndex = &index
		}
		itemID := strings.TrimSpace(value.Get("item_id").String())
		key := openAIImagePreviewIdentity(itemID, outputIndex)
		if key == "" {
			return // An anonymous preview cannot safely be assigned to a final image.
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.pending == nil || e.disconnected || (limit >= 0 && len(e.pending[key]) >= limit) {
			return
		}
		// Bound retention even if a broken upstream keeps inventing item IDs.
		// gjson strings can retain the whole event backing string.
		if int64(len(data)) > e.pendingLimit-e.pendingBytes || (len(e.pending[key]) == 0 && len(e.pending) >= e.pendingItems) {
			return
		}
		e.pendingBytes += int64(len(data))
		e.pending[key] = append(e.pending[key], OpenAIImageArtifact{sourceItemID: itemID, sourceOutputIndex: outputIndex, B64JSON: encoded, OutputFormat: value.Get("output_format").String()})
	}
}

func (e *openAIImagePreviewEmitter) rewriteFinalBody(body []byte) []byte {
	if e == nil {
		return body
	}
	for index, id := range e.itemIDs {
		if updated, err := sjson.SetBytes(body, fmt.Sprintf("output.%d.id", index), id); err == nil {
			body = updated
		}
	}
	return body
}

type openAIImagePreviewReader struct {
	io.ReadCloser
	emitter *openAIImagePreviewEmitter
	pending []byte
}

func (r *openAIImagePreviewReader) Read(dst []byte) (int, error) {
	n, err := r.ReadCloser.Read(dst)
	r.pending = append(r.pending, dst[:n]...)
	for {
		end := bytes.IndexByte(r.pending, '\n')
		if end < 0 {
			break
		}
		line := string(r.pending[:end])
		r.pending = r.pending[end+1:]
		if data, ok := extractOpenAISSEDataLine(line); ok {
			r.emitter.observe(data)
		}
	}
	if int64(len(r.pending)) > r.emitter.pendingLimit {
		r.pending = nil
	}
	if err != nil && len(r.pending) > 0 {
		if data, ok := extractOpenAISSEDataLine(string(r.pending)); ok {
			r.emitter.observe(data)
		}
		r.pending = nil
	}
	return n, err
}
