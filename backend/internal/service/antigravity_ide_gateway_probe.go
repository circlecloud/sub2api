package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// TestConnectionWithPrompt shares validated test input and business policy while
// preserving the IDE credentials, transport, model admission and retry boundary.
func (s *AntigravityIDEGatewayService) TestConnectionWithPrompt(ctx context.Context, account *Account, modelID, prompt string, opts ...AccountTestOptions) (*TestConnectionResult, error) {
	if account == nil {
		return nil, errors.New("IDE account is required")
	}
	options := firstAccountTestOptions(opts)
	modelID = antigravityIDEConnectionTestModel(modelID)
	mapped, err := resolveAntigravityIDECallModel(account, modelID, options.antigravityIDERoute)
	if err != nil {
		return nil, err
	}
	prepared, err := prepareAntigravityTestRequest(mapped, prompt, options, shouldUseAntigravityGeminiTestRequest(modelID, mapped))
	if err != nil {
		return nil, err
	}
	if len(prepared.input.Images) > 0 || len(prepared.input.TextFiles) > 0 {
		ctx = context.WithValue(ctx, antigravityTestAttachmentsKey{}, true)
	}
	var policy antigravityide.ConnectionTestPolicy
	if err := json.Unmarshal(prepared.request, &policy); err != nil {
		return nil, err
	}
	writer := &antigravityIDEProbeWriter{headers: make(http.Header)}
	c, _ := gin.CreateTestContext(writer)
	c.Request, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
	result := &TestConnectionResult{MappedModel: mapped}
	call := antigravityIDECall{
		protocol: antigravityIDEGemini, body: prepared.request, originalBody: prepared.request,
		model: modelID, start: time.Now(), testPolicy: &policy, testOptions: options, testResult: result, resolvedRoute: options.antigravityIDERoute,
	}
	if !strings.HasPrefix(mapped, "gemini-") || prepared.imageModel {
		input := *prepared.input
		if prepared.imageModel && strings.TrimSpace(input.Prompt) == "" {
			input.Prompt = defaultGeminiImageTestPrompt
		}
		payload := map[string]any{
			"model": modelID, "max_tokens": accountTestOutputTokens(options, antigravityTestMaxOutputTokens),
			"messages": []any{map[string]any{"role": "user", "content": input.AnthropicContent(antigravityTestPrompt(prompt))}},
		}
		call.protocol = antigravityIDEMessages
		call.body, err = json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		call.originalBody = call.body
	}
	forwarded, err := s.forward(ctx, c, account, call)
	if err != nil {
		var responseErr *antigravityTestResponseError
		if errors.As(err, &responseErr) {
			return nil, fmt.Errorf("%s: %w", responseErr.message, err)
		}
		return nil, err
	}
	return validateAntigravityIDEProbeResult(result, forwarded, prepared.imageModel)
}

// Detection's selected physical ID carries the route; thinking parameters may
// only be forced from matching trusted metadata, not guessed from unknown IDs.
func applyAntigravityIDEDetectionThinking(call antigravityIDECall, descriptor *antigravityide.ModelDescriptor) {
	route := call.resolvedRoute
	if route == nil || call.testPolicy == nil || call.testPolicy.GenerationConfig == nil {
		return
	}
	level := ""
	if known, ok := antigravityide.StaticModelDescriptor(route.physicalModel); ok && known.ThinkingLevel != "" {
		level = known.ThinkingLevel
	} else if descriptor != nil && antigravityide.NormalizeModelID(descriptor.PhysicalModel) == route.physicalModel {
		level = strings.ToUpper(strings.TrimSpace(descriptor.ThinkingLevel))
	}
	if level != "" {
		call.testPolicy.GenerationConfig.ThinkingConfig = &antigravityide.GeminiThinkingConfig{IncludeThoughts: true, ThinkingLevel: level}
	}
}

func validateAntigravityIDEProbeResult(result *TestConnectionResult, forwarded *ForwardResult, imageModel bool) (*TestConnectionResult, error) {
	if imageModel && (forwarded == nil || forwarded.ImageCount <= 0 || len(result.Images) == 0) {
		return nil, errors.New("No images returned from API")
	}
	if strings.TrimSpace(result.Text) == "" && len(result.Images) == 0 {
		return nil, errors.New("上游未返回可见文本或图片")
	}
	return result, nil
}

// Probe evidence follows the shared image/* contract independently of parsing;
// ordinary gateway image accounting retains its own supported MIME policy.
func antigravityIDEProbeImageCount(raw []byte) int {
	count := 0
	for _, part := range gjson.GetBytes(raw, "candidates.0.content.parts").Array() {
		if part.Get("thought").Type == gjson.True {
			continue
		}
		mime := part.Get("inlineData.mimeType").String()
		data := part.Get("inlineData.data")
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(mime)), "image/") && data.Type == gjson.String && data.String() != "" {
			count++
		}
	}
	return count
}

type antigravityIDEProbeWriter struct {
	bytes.Buffer
	headers http.Header
}

func (w *antigravityIDEProbeWriter) Header() http.Header { return w.headers }
func (w *antigravityIDEProbeWriter) WriteHeader(int)     {}
func (w *antigravityIDEProbeWriter) Write(data []byte) (int, error) {
	if w.Len()+len(data) > 64<<20 {
		return 0, ErrUpstreamResponseBodyTooLarge
	}
	return w.Buffer.Write(data)
}
