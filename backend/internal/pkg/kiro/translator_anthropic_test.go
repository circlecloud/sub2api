package kiro

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	webpenc "github.com/deepteams/webp"
)

func mustRaw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal raw: %v", err)
	}
	return b
}

func TestTranslateAnthropicRequestBuildsKiroPayload(t *testing.T) {
	temp := 0.2
	topP := 0.9
	imageData := "aGVsbG8="
	req := AnthropicRequest{
		Model:       "claude-sonnet-4-6",
		System:      mustRaw(t, []map[string]string{{"type": "text", "text": "You are concise."}}),
		MaxTokens:   4096,
		Temperature: &temp,
		TopP:        &topP,
		Tools: []AnthropicTool{{
			Name:        "read_file",
			Description: "Read a file",
			InputSchema: mustRaw(t, map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}}),
		}},
		Messages: []AnthropicMessage{
			{Role: "user", Content: mustRaw(t, "old question")},
			{Role: "assistant", Content: mustRaw(t, []map[string]any{
				{"type": "text", "text": "I will call tool."},
				{"type": "tool_use", "id": "toolu_1", "name": "read_file", "input": map[string]any{"path": "go.mod"}},
			})},
			{Role: "user", Content: mustRaw(t, []map[string]any{
				{"type": "tool_result", "tool_use_id": "toolu_1", "content": "module github.com/example/project"},
				{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": imageData}},
				{"type": "text", "text": "current question"},
			})},
		},
	}

	payload, err := TranslateAnthropicRequest(req, "claude-sonnet-4.6")
	if err != nil {
		t.Fatalf("TranslateAnthropicRequest returned error: %v", err)
	}

	current := payload.ConversationState.CurrentMessage.UserInputMessage
	if current.ModelID != "claude-sonnet-4.6" {
		t.Fatalf("current model ID = %q", current.ModelID)
	}
	if !strings.HasPrefix(current.Content, "You are concise.\n\n") || !strings.Contains(current.Content, "current question") {
		t.Fatalf("system prompt was not merged into current message prefix: %q", current.Content)
	}
	if len(current.Images) != 1 || current.Images[0].Format != "png" || current.Images[0].Source.Bytes != imageData {
		t.Fatalf("unexpected image conversion: %+v", current.Images)
	}
	if current.UserInputMessageContext == nil {
		t.Fatalf("expected user input message context")
	}
	if got := len(current.UserInputMessageContext.Tools); got != 1 {
		t.Fatalf("tools length = %d, want 1", got)
	}
	if current.UserInputMessageContext.Tools[0].ToolSpecification.Name != "read_file" {
		t.Fatalf("unexpected tool name: %+v", current.UserInputMessageContext.Tools[0])
	}
	if got := len(current.UserInputMessageContext.ToolResults); got != 1 {
		t.Fatalf("tool results length = %d, want 1", got)
	}
	if current.UserInputMessageContext.ToolResults[0].ToolUseID != "toolu_1" || current.UserInputMessageContext.ToolResults[0].Content[0].Text != "module github.com/example/project" {
		t.Fatalf("unexpected tool result: %+v", current.UserInputMessageContext.ToolResults[0])
	}

	if len(payload.ConversationState.History) != 2 {
		t.Fatalf("history length = %d, want 2", len(payload.ConversationState.History))
	}
	if payload.ConversationState.History[0].UserInputMessage == nil || payload.ConversationState.History[0].UserInputMessage.Content != "old question" {
		t.Fatalf("unexpected first history message: %+v", payload.ConversationState.History[0])
	}
	assistant := payload.ConversationState.History[1].AssistantResponseMessage
	if assistant == nil || assistant.Content != "I will call tool." {
		t.Fatalf("unexpected assistant history: %+v", payload.ConversationState.History[1])
	}
	if len(assistant.ToolUses) != 1 || assistant.ToolUses[0].ToolUseID != "toolu_1" || assistant.ToolUses[0].Input["path"] != "go.mod" {
		t.Fatalf("unexpected assistant tool uses: %+v", assistant.ToolUses)
	}
	if payload.InferenceConfig == nil || payload.InferenceConfig.MaxTokens != 4096 || payload.InferenceConfig.Temperature != temp || payload.InferenceConfig.TopP != topP {
		t.Fatalf("unexpected inference config: %+v", payload.InferenceConfig)
	}
}

func TestTranslateAnthropicRequestMergesAdjacentHistoryMessages(t *testing.T) {
	req := AnthropicRequest{
		Model: "claude-sonnet-4-6",
		Messages: []AnthropicMessage{
			{Role: "user", Content: mustRaw(t, "first")},
			{Role: "user", Content: mustRaw(t, "second")},
			{Role: "assistant", Content: mustRaw(t, "answer")},
			{Role: "user", Content: mustRaw(t, "current")},
		},
	}

	payload, err := TranslateAnthropicRequest(req, "claude-sonnet-4.6")
	if err != nil {
		t.Fatalf("TranslateAnthropicRequest returned error: %v", err)
	}
	if len(payload.ConversationState.History) != 2 {
		t.Fatalf("history length = %d, want merged user + assistant: %+v", len(payload.ConversationState.History), payload.ConversationState.History)
	}
	first := payload.ConversationState.History[0].UserInputMessage
	if first == nil || first.Content != "first\n\nsecond" {
		t.Fatalf("unexpected merged user history: %+v", payload.ConversationState.History[0])
	}
	assistant := payload.ConversationState.History[1].AssistantResponseMessage
	if assistant == nil || assistant.Content != "answer" {
		t.Fatalf("unexpected assistant history: %+v", payload.ConversationState.History[1])
	}
	if got := payload.ConversationState.CurrentMessage.UserInputMessage.Content; got != "current" {
		t.Fatalf("current content = %q", got)
	}
}

func TestTranslateAnthropicRequestUsesStableConversationID(t *testing.T) {
	req := AnthropicRequest{
		Model: "claude-sonnet-4-6",
		Messages: []AnthropicMessage{
			{Role: "user", Content: mustRaw(t, "hello")},
		},
	}

	first, err := TranslateAnthropicRequest(req, "claude-sonnet-4.6")
	if err != nil {
		t.Fatalf("TranslateAnthropicRequest returned error: %v", err)
	}
	second, err := TranslateAnthropicRequest(req, "claude-sonnet-4.6")
	if err != nil {
		t.Fatalf("TranslateAnthropicRequest returned error: %v", err)
	}
	if first.ConversationState.ConversationID == "" {
		t.Fatalf("conversation id is empty")
	}
	if first.ConversationState.ConversationID != second.ConversationState.ConversationID {
		t.Fatalf("conversation id should be stable for identical request: %q != %q", first.ConversationState.ConversationID, second.ConversationState.ConversationID)
	}

	changed := req
	changed.Messages = []AnthropicMessage{{Role: "user", Content: mustRaw(t, "hello again")}}
	third, err := TranslateAnthropicRequest(changed, "claude-sonnet-4.6")
	if err != nil {
		t.Fatalf("TranslateAnthropicRequest returned error: %v", err)
	}
	if third.ConversationState.ConversationID == first.ConversationState.ConversationID {
		t.Fatalf("conversation id should change when request anchor changes: %q", third.ConversationState.ConversationID)
	}
}

func TestTranslateAnthropicRequestUsesLastUserAsCurrentWhenAssistantTrails(t *testing.T) {
	req := AnthropicRequest{
		Model: "claude-sonnet-4-6",
		Messages: []AnthropicMessage{
			{Role: "user", Content: mustRaw(t, "old question")},
			{Role: "user", Content: mustRaw(t, "current question")},
			{Role: "assistant", Content: mustRaw(t, []map[string]any{
				{"type": "tool_use", "id": "toolu_tail", "name": "read_file", "input": map[string]any{"path": "go.mod"}},
			})},
		},
	}

	payload, err := TranslateAnthropicRequest(req, "claude-sonnet-4.6")
	if err != nil {
		t.Fatalf("TranslateAnthropicRequest returned error: %v", err)
	}

	current := payload.ConversationState.CurrentMessage.UserInputMessage
	if current.Content != "current question" {
		t.Fatalf("current content = %q, want last user message", current.Content)
	}
	if len(payload.ConversationState.History) != 1 {
		t.Fatalf("history length = %d, want orphan trailing assistant removed", len(payload.ConversationState.History))
	}
	if payload.ConversationState.History[0].UserInputMessage == nil || payload.ConversationState.History[0].UserInputMessage.Content != "old question" {
		t.Fatalf("unexpected first history message: %+v", payload.ConversationState.History[0])
	}
}

func TestTranslateAnthropicRequestDoesNotInjectTextForEmptyUserMessage(t *testing.T) {
	req := AnthropicRequest{
		Model:    "claude-sonnet-4-6",
		Messages: []AnthropicMessage{{Role: "user", Content: mustRaw(t, "")}},
	}

	payload, err := TranslateAnthropicRequest(req, "claude-sonnet-4.6")
	if err != nil {
		t.Fatalf("TranslateAnthropicRequest returned error: %v", err)
	}

	current := payload.ConversationState.CurrentMessage.UserInputMessage
	if current.Content != "" {
		t.Fatalf("current content = %q, want no synthetic text", current.Content)
	}
	if len(current.Images) != 0 {
		t.Fatalf("current images length = %d, want 0", len(current.Images))
	}
	if current.UserInputMessageContext != nil && len(current.UserInputMessageContext.ToolResults) != 0 {
		t.Fatalf("current tool results = %+v, want none", current.UserInputMessageContext.ToolResults)
	}
}

func TestTranslateAnthropicRequestDoesNotInjectTextForEmptyUserBlocks(t *testing.T) {
	req := AnthropicRequest{
		Model: "claude-sonnet-4-6",
		Messages: []AnthropicMessage{{Role: "user", Content: mustRaw(t, []map[string]any{
			{"type": "text", "text": ""},
		})}},
	}

	payload, err := TranslateAnthropicRequest(req, "claude-sonnet-4.6")
	if err != nil {
		t.Fatalf("TranslateAnthropicRequest returned error: %v", err)
	}

	current := payload.ConversationState.CurrentMessage.UserInputMessage
	if current.Content != "" {
		t.Fatalf("current content = %q, want no synthetic text", current.Content)
	}
	if len(current.Images) != 0 {
		t.Fatalf("current images length = %d, want 0", len(current.Images))
	}
	if current.UserInputMessageContext != nil && len(current.UserInputMessageContext.ToolResults) != 0 {
		t.Fatalf("current tool results = %+v, want none", current.UserInputMessageContext.ToolResults)
	}
}

func TestTranslateAnthropicRequestDropsOrphanToolResult(t *testing.T) {
	req := AnthropicRequest{
		Model: "claude-sonnet-4-6",
		Messages: []AnthropicMessage{{Role: "user", Content: mustRaw(t, []map[string]any{
			{"type": "tool_result", "tool_use_id": "toolu_1", "content": "tool output"},
		})}},
	}

	payload, err := TranslateAnthropicRequest(req, "claude-sonnet-4.6")
	if err != nil {
		t.Fatalf("TranslateAnthropicRequest returned error: %v", err)
	}

	current := payload.ConversationState.CurrentMessage.UserInputMessage
	if current.Content != "" {
		t.Fatalf("current content = %q, want no synthetic text", current.Content)
	}
	if current.UserInputMessageContext != nil && len(current.UserInputMessageContext.ToolResults) != 0 {
		t.Fatalf("unexpected orphan tool result: %+v", current.UserInputMessageContext.ToolResults)
	}
}

func TestTranslateAnthropicRequestDropsUnansweredAssistantOnlyToolUse(t *testing.T) {
	req := AnthropicRequest{
		Model: "claude-sonnet-4-6",
		Messages: []AnthropicMessage{
			{Role: "user", Content: mustRaw(t, "current question")},
			{Role: "assistant", Content: mustRaw(t, []map[string]any{
				{"type": "tool_use", "id": "toolu_1", "name": "read_file", "input": map[string]any{"path": "go.mod"}},
			})},
		},
	}

	payload, err := TranslateAnthropicRequest(req, "claude-sonnet-4.6")
	if err != nil {
		t.Fatalf("TranslateAnthropicRequest returned error: %v", err)
	}

	if got := payload.ConversationState.CurrentMessage.UserInputMessage.Content; got != "current question" {
		t.Fatalf("current content = %q", got)
	}
	if len(payload.ConversationState.History) != 0 {
		t.Fatalf("history length = %d, want unanswered tool_use removed: %+v", len(payload.ConversationState.History), payload.ConversationState.History)
	}
}

func TestTranslateAnthropicRequestRejectsMissingCurrentUserMessage(t *testing.T) {
	_, err := TranslateAnthropicRequest(AnthropicRequest{
		Messages: []AnthropicMessage{{Role: "assistant", Content: mustRaw(t, "hello")}},
	}, "claude-sonnet-4.6")
	if err == nil {
		t.Fatalf("expected error")
	}
}

func kiroTestImageBase64(t *testing.T, format string, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x += 7 {
		img.Set(x, x%h, color.RGBA{R: 200, G: 30, B: 90, A: 255})
	}
	var buf bytes.Buffer
	var err error
	switch format {
	case "jpeg":
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 60})
	case "webp":
		err = webpenc.Encode(&buf, img, &webpenc.EncoderOptions{Quality: 90, AlphaQuality: 100})
	default:
		err = png.Encode(&buf, img)
	}
	if err != nil {
		t.Fatalf("encode %s: %v", format, err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func kiroTestImageSize(t *testing.T, data string) (int, int) {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		t.Fatalf("decode base64: %v", err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode config: %v", err)
	}
	return cfg.Width, cfg.Height
}

func TestLimitKiroImageDimensions(t *testing.T) {
	cases := []struct {
		name       string
		format     string
		w, h       int
		wantFormat string
		wantW      int
		wantH      int
	}{
		{name: "wide png", format: "png", w: 4000, h: 1000, wantFormat: "png", wantW: 3000, wantH: 750},
		{name: "square jpeg", format: "jpeg", w: 3500, h: 3500, wantFormat: "jpeg", wantW: 3000, wantH: 3000},
		{name: "tall png", format: "png", w: 1000, h: 3300, wantFormat: "png", wantW: 909, wantH: 3000},
		{name: "wide webp", format: "webp", w: 3200, h: 800, wantFormat: "webp", wantW: 3000, wantH: 750},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := kiroTestImageBase64(t, tc.format, tc.w, tc.h)
			gotFormat, gotData := limitKiroImageDimensions(tc.format, data)
			if gotFormat != tc.wantFormat {
				t.Fatalf("format = %q, want %q", gotFormat, tc.wantFormat)
			}
			if tc.wantFormat == "webp" {
				raw, err := base64.StdEncoding.DecodeString(gotData)
				if err != nil {
					t.Fatalf("decode base64: %v", err)
				}
				if _, err := webpenc.Decode(bytes.NewReader(raw)); err != nil {
					t.Fatalf("decode resized webp: %v", err)
				}
			}
			w, h := kiroTestImageSize(t, gotData)
			if absInt(w-tc.wantW) > 1 || absInt(h-tc.wantH) > 1 {
				t.Fatalf("size = %dx%d, want %dx%d", w, h, tc.wantW, tc.wantH)
			}
		})
	}

	small := kiroTestImageBase64(t, "png", 2000, 1500)
	if f, d := limitKiroImageDimensions("png", small); f != "png" || d != small {
		t.Fatalf("image within limit must be unchanged")
	}
	smallWebP := kiroTestImageBase64(t, "webp", 1200, 800)
	if f, d := limitKiroImageDimensions("webp", smallWebP); f != "webp" || d != smallWebP {
		t.Fatalf("webp image within limit must be unchanged")
	}
	edge := kiroTestImageBase64(t, "jpeg", 3000, 10)
	if f, d := limitKiroImageDimensions("jpeg", edge); f != "jpeg" || d != edge {
		t.Fatalf("image at limit must be unchanged")
	}
	for _, tc := range []struct{ format, data string }{
		{"webp", base64.StdEncoding.EncodeToString([]byte("not a webp"))},
		{"png", "!!!not-base64!!!"},
		{"bmp", kiroTestImageBase64(t, "png", 4000, 10)},
	} {
		if f, d := limitKiroImageDimensions(tc.format, tc.data); f != tc.format || d != tc.data {
			t.Fatalf("undecodable/unknown %s image must be unchanged", tc.format)
		}
	}
}

// kiroTestDeclaredPNG builds a tiny PNG whose IHDR declares w×h pixels but
// carries no pixel data, so only DecodeConfig can succeed on it.
func kiroTestDeclaredPNG(w, h uint32) string {
	var buf bytes.Buffer
	buf.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(typ string, data []byte) {
		_ = binary.Write(&buf, binary.BigEndian, uint32(len(data)))
		body := append([]byte(typ), data...)
		buf.Write(body)
		_ = binary.Write(&buf, binary.BigEndian, crc32.ChecksumIEEE(body))
	}
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // RGBA
	chunk("IHDR", ihdr)
	chunk("IEND", nil)
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestLimitKiroImageDimensionsRejectsOversizedPixelCount(t *testing.T) {
	var entered atomic.Int32
	kiroImageResizeHook = func() { entered.Add(1) }
	defer func() { kiroImageResizeHook = nil }()

	for _, size := range [][2]uint32{{5000, 5000}, {100000, 200}, {60000, 60000}} {
		data := kiroTestDeclaredPNG(size[0], size[1])
		raw, _ := base64.StdEncoding.DecodeString(data)
		cfg, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width != int(size[0]) || cfg.Height != int(size[1]) {
			t.Fatalf("test png config = %+v, %v", cfg, err)
		}
		if f, d := limitKiroImageDimensions("png", data); f != "png" || d != data {
			t.Fatalf("%dx%d image over pixel limit must be unchanged", size[0], size[1])
		}
	}
	if n := entered.Load(); n != 0 {
		t.Fatalf("oversized images entered full decode %d times", n)
	}
}

func TestLimitKiroImageDimensionsBoundsConcurrentResizes(t *testing.T) {
	var active, peak, entered atomic.Int32
	kiroImageResizeHook = func() {
		entered.Add(1)
		n := active.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		active.Add(-1)
	}
	defer func() { kiroImageResizeHook = nil }()

	data := kiroTestImageBase64(t, "png", 3100, 10)
	const workers = 6
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if f, d := limitKiroImageDimensions("png", data); f != "png" || d == data {
				t.Errorf("image over dimension limit must be resized")
			}
		}()
	}
	wg.Wait()
	if n := entered.Load(); n != workers {
		t.Fatalf("resize entered %d times, want %d", n, workers)
	}
	if p := peak.Load(); p > int32(cap(kiroImageResizeSlots)) || p < 1 {
		t.Fatalf("peak concurrent resizes = %d, want 1..%d", p, cap(kiroImageResizeSlots))
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func kiroTestImageBlock(mediaType, data string) map[string]any {
	return map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": mediaType, "data": data}}
}

func kiroTestToolTurn(id string) AnthropicMessage {
	return AnthropicMessage{Role: "assistant", Content: json.RawMessage(`[{"type":"tool_use","id":"` + id + `","name":"read","input":{}}]`)}
}

func kiroTestPayloadImages(payload *KiroPayload) []KiroImage {
	var all []KiroImage
	for _, h := range payload.ConversationState.History {
		if h.UserInputMessage != nil {
			all = append(all, h.UserInputMessage.Images...)
		}
	}
	return append(all, payload.ConversationState.CurrentMessage.UserInputMessage.Images...)
}

func TestTranslateAnthropicRequestToolResultImages(t *testing.T) {
	oversized := kiroTestImageBase64(t, "png", 4000, 100)
	req := AnthropicRequest{
		Model: "claude-sonnet-4.6",
		Messages: []AnthropicMessage{
			{Role: "user", Content: mustRaw(t, []any{map[string]any{"type": "text", "text": "start"}, kiroTestImageBlock("image/jpg", "dXNlcg==")})},
			kiroTestToolTurn("toolu_h"),
			{Role: "user", Content: mustRaw(t, []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_h", "content": []any{
				map[string]any{"type": "text", "text": "a"},
				kiroTestImageBlock("image/webp", "aGlzdDE="),
				map[string]any{"type": "text", "text": "b"},
				kiroTestImageBlock("", "aGlzdDI="),
			}}})},
			kiroTestToolTurn("toolu_c"),
			{Role: "user", Content: mustRaw(t, []any{
				map[string]any{"type": "tool_result", "tool_use_id": "toolu_c", "content": []any{kiroTestImageBlock("image/png", oversized)}},
				map[string]any{"type": "text", "text": "now"},
			})},
		},
	}
	userImage := KiroImage{Format: "jpeg", Source: KiroImageSource{Bytes: "dXNlcg=="}}
	hist := []KiroImage{{Format: "webp", Source: KiroImageSource{Bytes: "aGlzdDE="}}, {Format: "png", Source: KiroImageSource{Bytes: "aGlzdDI="}}}
	currentImage := KiroImage{Format: "png", Source: KiroImageSource{Bytes: oversized}}

	cases := []struct {
		name           string
		opts           TranslateOptions
		historyContent string
		historyImages  []KiroImage
	}{
		{name: "nug default", opts: TranslateOptions{}, historyContent: "[Image omitted from tool result]\n[Image omitted from tool result]"},
		{name: "nug ignores downscale", opts: TranslateOptions{DownscaleManyImages: true}, historyContent: "[Image omitted from tool result]\n[Image omitted from tool result]"},
		{name: "keep history", opts: TranslateOptions{KeepHistoryImages: true, DownscaleManyImages: true}, historyImages: hist},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := TranslateAnthropicRequestWithOptions(req, "claude-sonnet-4.6", tc.opts)
			if err != nil {
				t.Fatalf("translate: %v", err)
			}
			history := payload.ConversationState.History
			if len(history) != 4 || history[0].UserInputMessage == nil || history[2].UserInputMessage == nil {
				t.Fatalf("unexpected history shape: %+v", history)
			}
			first := history[0].UserInputMessage
			if first.Content != "start" || len(first.Images) != 1 || first.Images[0] != userImage {
				t.Fatalf("user image not kept: %+v", first)
			}
			histUser := history[2].UserInputMessage
			if histUser.Content != tc.historyContent {
				t.Fatalf("history content = %q, want %q", histUser.Content, tc.historyContent)
			}
			if len(histUser.Images) != len(tc.historyImages) {
				t.Fatalf("history images = %+v, want %+v", histUser.Images, tc.historyImages)
			}
			for i := range tc.historyImages {
				if histUser.Images[i] != tc.historyImages[i] {
					t.Fatalf("history image %d = %+v, want %+v", i, histUser.Images[i], tc.historyImages[i])
				}
			}
			results := histUser.UserInputMessageContext.ToolResults
			if len(results) != 1 || len(results[0].Content) != 1 || results[0].Content[0].Text != "a\nb" {
				t.Fatalf("history tool result = %+v", results)
			}
			current := payload.ConversationState.CurrentMessage.UserInputMessage
			if current.Content != "now" || len(current.Images) != 1 || current.Images[0] != currentImage {
				t.Fatalf("current image must be lifted unchanged: content=%q images=%d", current.Content, len(current.Images))
			}
			results = current.UserInputMessageContext.ToolResults
			if len(results) != 1 || len(results[0].Content) != 1 || results[0].Content[0].Text != "" {
				t.Fatalf("current tool result must keep an empty text entry: %+v", results)
			}
		})
	}
}

func TestTranslateAnthropicRequestStringToolResultContent(t *testing.T) {
	req := AnthropicRequest{Messages: []AnthropicMessage{
		kiroTestToolTurn("toolu_1"),
		{Role: "user", Content: mustRaw(t, []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": "plain"}})},
	}}
	payload, err := TranslateAnthropicRequest(req, "claude-sonnet-4.6")
	if err != nil {
		t.Fatalf("translate: %v", err)
	}
	current := payload.ConversationState.CurrentMessage.UserInputMessage
	if got := current.UserInputMessageContext.ToolResults; len(got) != 1 || got[0].Content[0].Text != "plain" || len(current.Images) != 0 {
		t.Fatalf("unexpected string tool result: %+v", current)
	}
}

func TestTranslateAnthropicRequestDownscalesManyImages(t *testing.T) {
	oversized := kiroTestImageBase64(t, "png", 4000, 100)
	small := kiroTestImageBase64(t, "png", 2, 2)
	build := func(total int) AnthropicRequest {
		toolImages := []any{kiroTestImageBlock("image/png", oversized)}
		userBlocks := []any{map[string]any{"type": "text", "text": "look"}}
		for i := 1; i < total; i++ {
			userBlocks = append(userBlocks, kiroTestImageBlock("image/png", small))
		}
		return AnthropicRequest{Messages: []AnthropicMessage{
			kiroTestToolTurn("toolu_1"),
			{Role: "user", Content: mustRaw(t, []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": toolImages}})},
			{Role: "assistant", Content: mustRaw(t, "ok")},
			{Role: "user", Content: mustRaw(t, userBlocks)},
		}}
	}
	cases := []struct {
		name       string
		total      int
		opts       TranslateOptions
		downscaled bool
	}{
		{name: "21 images downscale on", total: 21, opts: TranslateOptions{KeepHistoryImages: true, DownscaleManyImages: true}, downscaled: true},
		{name: "20 images downscale on", total: 20, opts: TranslateOptions{KeepHistoryImages: true, DownscaleManyImages: true}},
		{name: "21 images downscale off", total: 21, opts: TranslateOptions{KeepHistoryImages: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := TranslateAnthropicRequestWithOptions(build(tc.total), "claude-sonnet-4.6", tc.opts)
			if err != nil {
				t.Fatalf("translate: %v", err)
			}
			all := kiroTestPayloadImages(payload)
			if len(all) != tc.total {
				t.Fatalf("image count = %d, want %d", len(all), tc.total)
			}
			if !tc.downscaled {
				if all[0].Source.Bytes != oversized {
					t.Fatalf("history tool image must be forwarded unchanged")
				}
				return
			}
			if w, h := kiroTestImageSize(t, all[0].Source.Bytes); w != kiroMaxImageDimension || h != 75 {
				t.Fatalf("downscaled size = %dx%d, want 3000x75", w, h)
			}
			if all[1].Source.Bytes != small {
				t.Fatalf("images within the limit must stay unchanged")
			}
		})
	}
}

func TestFoldToolResultTrailingImages(t *testing.T) {
	img := kiroTestImageBlock("image/png", "aW1n")
	cases := []struct {
		name    string
		content any
		want    string
	}{
		{
			name:    "image after tool_result moves into it",
			content: []any{map[string]any{"type": "tool_result", "tool_use_id": "a", "content": "out"}, img},
			want:    `[{"type":"tool_result","tool_use_id":"a","content":[{"type":"text","text":"out"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"aW1n"}}]}]`,
		},
		{
			name: "each image joins the closest preceding tool_result",
			content: []any{
				map[string]any{"type": "tool_result", "tool_use_id": "a", "content": "(empty)"}, img,
				map[string]any{"type": "tool_result", "tool_use_id": "b", "content": []any{map[string]any{"type": "text", "text": "x"}}}, img,
			},
			want: `[{"type":"tool_result","tool_use_id":"a","content":[{"type":"text","text":"(empty)"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"aW1n"}}]},{"type":"tool_result","tool_use_id":"b","content":[{"type":"text","text":"x"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"aW1n"}}]}]`,
		},
		{
			name:    "user text keeps images as user images",
			content: []any{map[string]any{"type": "tool_result", "tool_use_id": "a", "content": "out"}, map[string]any{"type": "text", "text": "see"}, img},
		},
		{
			name:    "image without preceding tool_result stays",
			content: []any{img, map[string]any{"type": "tool_result", "tool_use_id": "a", "content": "out"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			original := mustRaw(t, tc.content)
			req := &AnthropicRequest{Messages: []AnthropicMessage{{Role: "user", Content: original}}}
			FoldToolResultTrailingImages(req)
			want := string(original)
			if tc.want != "" {
				want = tc.want
			}
			var got, expected any
			_ = json.Unmarshal(req.Messages[0].Content, &got)
			_ = json.Unmarshal([]byte(want), &expected)
			if !jsonEqual(got, expected) {
				t.Fatalf("content = %s, want %s", req.Messages[0].Content, want)
			}
		})
	}
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}
