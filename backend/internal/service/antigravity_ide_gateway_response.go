package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type antigravityIDERead struct {
	frame *antigravityide.SSEFrame
	json  []byte
	err   error
}

func (s *AntigravityIDEGatewayService) consume(ctx context.Context, c *gin.Context, resp *http.Response, call antigravityIDECall, result *ForwardResult) error {
	var cfg *config.Config
	if s.settingService != nil {
		cfg = s.settingService.cfg
	}
	frameLimit := antigravityide.DefaultMaxSSEFrameBytes
	if cfg != nil && cfg.Gateway.SSEEventMaxBytes > 0 {
		frameLimit = int(cfg.Gateway.SSEEventMaxBytes)
	}
	idle := 2 * time.Minute
	if cfg != nil {
		idle = time.Duration(cfg.Gateway.StreamDataIntervalTimeout) * time.Second
		if strings.Contains(strings.ToLower(result.UpstreamModel), "image") {
			idle = time.Duration(cfg.Gateway.ImageStreamDataIntervalTimeout) * time.Second
		}
	}
	if call.finite {
		idle = 0
	}
	tracker := NewFirstByteTracker(call.start)
	resp.Body = tracker.WrapReadCloser(resp.Body)
	defer func() { result.FirstByteMs = tracker.Value() }()
	reads := make(chan antigravityIDERead, 1)
	done := make(chan struct{})
	defer close(done)
	defer resp.Body.Close()
	go func() {
		send := func(event antigravityIDERead) bool {
			select {
			case reads <- event:
				return true
			case <-done:
				return false
			}
		}
		if !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
			body, err := readUpstreamResponseBodyLimited(resp.Body, resolveUpstreamResponseReadLimit(cfg))
			if !send(antigravityIDERead{json: body, err: err}) {
				return
			}
			send(antigravityIDERead{err: io.EOF})
			return
		}
		var reader io.Reader = resp.Body
		var limited *io.LimitedReader
		if !call.stream {
			limited = &io.LimitedReader{R: reader, N: resolveUpstreamResponseReadLimit(cfg) + 1}
			reader = limited
		}
		sse := antigravityide.NewSSEReader(reader, frameLimit)
		if call.testPolicy != nil {
			sse = antigravityide.NewConnectionTestSSEReader(reader, frameLimit)
		}
		for {
			frame, err := sse.ReadFrame()
			if limited != nil && limited.N <= 0 {
				err = ErrUpstreamResponseBodyTooLarge
			}
			if !send(antigravityIDERead{frame: frame, err: err}) || err != nil {
				return
			}
		}
	}()
	messages := antigravityide.NewStreamingProcessor(call.model)
	native := antigravityide.NewGeminiPassthroughProcessor()
	collector := antigravityide.NewNonStreamingProcessor()
	var collected *antigravityide.ClaudeResponse
	var nativeFrames []*antigravityide.V1InternalResponse
	adapter := newAntigravityIDEStreamAdapter(call.protocol, call.model, call.includeUsage)
	var pending bytes.Buffer
	var testResponse bytes.Buffer
	var testImageCount int
	meaningful := false
	var timer *time.Timer
	var timeout <-chan time.Time
	if idle > 0 {
		timer = time.NewTimer(idle)
		timeout = timer.C
		defer timer.Stop()
	}
	write := func(data []byte) error {
		if len(data) == 0 {
			return nil
		}
		if ctx.Err() != nil {
			result.ClientDisconnect = antigravityIDEClientCanceled(ctx, c)
			return ctx.Err()
		}
		if !c.Writer.Written() {
			c.Header("Content-Type", "text/event-stream")
			c.Header("Cache-Control", "no-cache")
			c.Header("X-Accel-Buffering", "no")
			c.Status(http.StatusOK)
		}
		n, err := c.Writer.Write(data)
		if err == nil && n != len(data) {
			err = io.ErrShortWrite
		}
		if err != nil {
			result.ClientDisconnect = true
			return err
		}
		c.Writer.Flush()
		return nil
	}
	usage := func() {
		var u *antigravityide.ClaudeUsage
		if call.protocol == antigravityIDEGemini {
			u = native.UsageSnapshot()
		} else if call.stream {
			u = messages.UsageSnapshot()
		} else {
			u = collector.UsageSnapshot()
		}
		if u != nil {
			result.Usage = ClaudeUsage{
				InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
				CacheCreationInputTokens: u.CacheCreationInputTokens, CacheReadInputTokens: u.CacheReadInputTokens,
				ImageOutputTokens: u.ImageOutputTokens, ThinkingTokens: u.ThinkingTokens,
			}
			// Grounding queries do not establish billable tool executions.
		}
	}
	defer usage()
	fail := func(err error) error {
		if call.stream && c.Writer.Written() && !result.ClientDisconnect && ctx.Err() == nil {
			// Once committed, report an in-band error and never ask the outer
			// scheduler to replay this request on another account.
			_ = write(antigravityIDEStreamError(call.protocol))
		}
		return err
	}
	for {
		select {
		case <-ctx.Done():
			result.ClientDisconnect = antigravityIDEClientCanceled(ctx, c)
			return ctx.Err()
		case <-timeout:
			return fail(errors.New("IDE upstream stream data interval timeout"))
		case event := <-reads:
			if event.err != nil {
				if !errors.Is(event.err, io.EOF) {
					return fail(event.err)
				}
				if call.testPolicy != nil {
					parsed, err := extractAntigravityTestResult(testResponse.Bytes(), call.testResult.MappedModel, call.testOptions)
					if err != nil {
						var responseErr *antigravityTestResponseError
						if errors.As(err, &responseErr) && responseErr.code == "invalid_response" {
							return errors.Join(err, antigravityide.ErrInvalidUpstreamResponse)
						}
						return err
					}
					*call.testResult = *parsed
					result.ImageCount = testImageCount
					return nil
				}
				if call.protocol == antigravityIDEGemini {
					if err := native.ValidateTerminal(); err != nil {
						return fail(err)
					}
				} else if call.stream {
					if err := messages.ValidateTerminal(); err != nil {
						return fail(err)
					}
				} else if err := collector.ValidateTerminal(); err != nil {
					return fail(err)
				}
				if call.stream {
					if call.protocol != antigravityIDEGemini {
						final, finalUsage := messages.Finish()
						converted, err := adapter.emit(final, finalUsage)
						if err != nil {
							return fail(err)
						}
						pending.Write(converted)
					}
					pending.Write(adapter.finish(messages.UsageSnapshot()))
					return write(pending.Bytes())
				}
				if call.protocol == antigravityIDEGemini {
					response, _, err := antigravityide.AggregateGemini(nativeFrames, native.TerminalSeen())
					if err != nil {
						return err
					}
					return antigravityIDEWriteJSON(c, response)
				}
				if collected == nil {
					return errors.New("empty IDE response")
				}
				collected.Model = call.model
				return antigravityIDEWriteCollected(c, call.protocol, collected, call.model)
			}
			if timer != nil {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(idle)
			}
			if call.testPolicy != nil {
				raw := event.json
				errorEvent := event.frame != nil && strings.EqualFold(strings.TrimSpace(event.frame.Event), "error")
				if event.frame != nil {
					if event.frame.Done && !errorEvent {
						continue
					}
					raw = []byte(event.frame.Data)
				}
				validJSON := json.Valid(raw)
				if !validJSON && !errorEvent {
					return errors.Join(&antigravityTestResponseError{code: "invalid_response", message: "上游响应包含无效或截断的 JSON"}, antigravityide.ErrInvalidUpstreamResponse)
				}
				// Preserve protocol RPC classification before the shared probe parser.
				if validJSON {
					for _, path := range []string{"error", "response.error"} {
						if rpc := gjson.GetBytes(raw, path); rpc.Exists() && rpc.Type != gjson.Null {
							_, err := antigravityide.DecodeV1InternalResponse(raw)
							if err != nil {
								return err
							}
						}
					}
				}
				if errorEvent {
					return &antigravityTestResponseError{code: "upstream_error", message: "上游响应包含错误事件"}
				}
				_ = json.Compact(&testResponse, raw)
				_ = testResponse.WriteByte('\n')
				if inner := gjson.GetBytes(raw, "response"); inner.IsObject() {
					raw = []byte(inner.Raw)
				}
				testImageCount = max(testImageCount, antigravityIDEProbeImageCount(raw))
				continue
			}
			var decoded *antigravityide.V1InternalResponse
			var err error
			if event.frame != nil {
				if event.frame.Done {
					if call.protocol == antigravityIDEGemini {
						native.ProcessLine(event.frame.ProcessLine())
					} else if call.stream {
						messages.ProcessLine(event.frame.ProcessLine())
					} else {
						collected, err = collector.ProcessLine(event.frame.ProcessLine(), call.model)
						if err != nil {
							return fail(err)
						}
					}
					continue
				}
				decoded, err = antigravityide.DecodeV1InternalResponse([]byte(event.frame.Data))
			} else {
				decoded, err = antigravityide.DecodeV1InternalResponse(event.json)
			}
			if err != nil {
				return fail(err)
			}
			if result.StreamFirstEventMs == nil {
				latency := int(time.Since(call.start).Milliseconds())
				result.StreamFirstEventMs = &latency
			}
			if result.RequestID == "" {
				result.RequestID = decoded.Response.ResponseID
				if result.RequestID == "" {
					result.RequestID = decoded.ResponseID
				}
			}
			if version := decoded.Response.ModelVersion; version != "" {
				if result.UpstreamResponseModel == "" {
					result.UpstreamResponseModel = version
				} else if result.UpstreamResponseModel != version {
					result.UpstreamResponseModelConflict = true
				}
			}
			rawResponse := event.json
			if event.frame != nil {
				rawResponse = []byte(event.frame.Data)
			}
			if inner := gjson.GetBytes(rawResponse, "response"); inner.IsObject() {
				rawResponse = []byte(inner.Raw)
			}
			observeGeminiImageOutputs(c, rawResponse)
			frameHasContent := false
			for _, candidate := range decoded.Response.Candidates {
				if candidate.Content == nil {
					continue
				}
				for _, part := range candidate.Content.Parts {
					if part.Text != "" || part.FunctionCall != nil || part.InlineData != nil || part.ThoughtSignature != "" {
						frameHasContent = true
					}
				}
			}
			if frameHasContent {
				meaningful = true
				if result.FirstTokenMs == nil {
					latency := int(time.Since(call.start).Milliseconds())
					result.FirstTokenMs = &latency
				}
			}
			var output []byte
			switch {
			case call.protocol == antigravityIDEGemini:
				line := "data: "
				if event.frame != nil {
					line = event.frame.ProcessLine()
				} else {
					line += string(event.json)
				}
				output = native.ProcessLine(line)
				if native.Err() != nil {
					return fail(native.Err())
				}
				if !call.stream {
					nativeFrames = append(nativeFrames, decoded)
				}
			case call.stream:
				output = messages.ProcessResponse(decoded)
				if messages.Err() != nil {
					return fail(messages.Err())
				}
				output, err = adapter.emit(output, messages.UsageSnapshot())
				if err != nil {
					return fail(err)
				}
			default:
				collected, err = collector.ProcessResponse(decoded, call.model)
				if err != nil {
					return fail(err)
				}
			}
			if call.stream {
				if pending.Len()+len(output) > frameLimit && !meaningful {
					return fail(errors.New("IDE pre-content stream buffer exceeded"))
				}
				pending.Write(output)
				if meaningful {
					if err := write(pending.Bytes()); err != nil {
						return err
					}
					pending.Reset()
				}
			}
		}
	}
}

func antigravityIDEClientCanceled(ctx context.Context, c *gin.Context) bool {
	if errors.Is(ctx.Err(), context.Canceled) {
		return true
	}
	return c != nil && c.Request != nil && c.Request.Context().Err() != nil
}

func antigravityIDEWriteJSON(c *gin.Context, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	c.Header("Content-Type", "application/json")
	n, err := c.Writer.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	return err
}

func antigravityIDEWriteCollected(c *gin.Context, protocol antigravityIDEProtocol, response *antigravityide.ClaudeResponse, model string) error {
	if protocol == antigravityIDEMessages {
		return antigravityIDEWriteJSON(c, response)
	}
	data, err := json.Marshal(response)
	if err != nil {
		return err
	}
	var anthropic apicompat.AnthropicResponse
	if err := json.Unmarshal(data, &anthropic); err != nil {
		return err
	}
	responses := apicompat.AnthropicToResponsesResponseWithOptions(&anthropic, apicompat.AnthropicToResponsesResponseOptions{PreserveContentOrder: true})
	responses.Usage = antigravityIDEResponsesUsage(responses.Usage, &response.Usage)
	if protocol == antigravityIDEChat {
		return antigravityIDEWriteJSON(c, apicompat.ResponsesToChatCompletions(responses, model))
	}
	return antigravityIDEWriteJSON(c, antigravityIDEResponsesWire(responses))
}

// The IDE processor has already merged sparse metadata, including explicit zeroes.
// Copy its authoritative snapshot instead of merging the Anthropic wire usage,
// which also omits the internal thinking-token accounting.
func antigravityIDEResponsesUsage(previous *apicompat.ResponsesUsage, snapshot *antigravityide.ClaudeUsage) *apicompat.ResponsesUsage {
	var usage apicompat.ResponsesUsage
	if previous != nil {
		usage = *previous
	}
	usage.InputTokens = snapshot.InputTokens + snapshot.CacheReadInputTokens + snapshot.CacheCreationInputTokens
	usage.OutputTokens = snapshot.OutputTokens // Already includes thinking tokens.
	usage.TotalTokens = usage.InputTokens + usage.OutputTokens
	usage.CacheCreationInputTokens = snapshot.CacheCreationInputTokens
	inputDetails := apicompat.ResponsesInputTokensDetails{}
	if usage.InputTokensDetails != nil {
		inputDetails = *usage.InputTokensDetails
	}
	inputDetails.CachedTokens = snapshot.CacheReadInputTokens
	usage.InputTokensDetails = &inputDetails
	outputDetails := apicompat.ResponsesOutputTokensDetails{}
	if usage.OutputTokensDetails != nil {
		outputDetails = *usage.OutputTokensDetails
	}
	outputDetails.ReasoningTokens = snapshot.ThinkingTokens
	usage.OutputTokensDetails = &outputDetails
	return &usage
}

// Keep explicit zero details local to IDE Responses without changing the shared
// compatibility types or dropping any response/usage extension fields.
func antigravityIDEResponsesWire(response *apicompat.ResponsesResponse) any {
	type inputDetails struct {
		*apicompat.ResponsesInputTokensDetails
		CachedTokens int `json:"cached_tokens"`
	}
	type outputDetails struct {
		*apicompat.ResponsesOutputTokensDetails
		ReasoningTokens int `json:"reasoning_tokens"`
	}
	type usage struct {
		*apicompat.ResponsesUsage
		InputTokensDetails  inputDetails  `json:"input_tokens_details"`
		OutputTokensDetails outputDetails `json:"output_tokens_details"`
	}
	return struct {
		*apicompat.ResponsesResponse
		Usage usage `json:"usage"`
	}{response, usage{
		ResponsesUsage:      response.Usage,
		InputTokensDetails:  inputDetails{response.Usage.InputTokensDetails, response.Usage.InputTokensDetails.CachedTokens},
		OutputTokensDetails: outputDetails{response.Usage.OutputTokensDetails, response.Usage.OutputTokensDetails.ReasoningTokens},
	}}
}

type antigravityIDEStreamAdapter struct {
	protocol  antigravityIDEProtocol
	responses *apicompat.AnthropicEventToResponsesState
	chat      *apicompat.ResponsesEventToChatState
}

func newAntigravityIDEStreamAdapter(protocol antigravityIDEProtocol, model string, includeUsage bool) *antigravityIDEStreamAdapter {
	a := &antigravityIDEStreamAdapter{protocol: protocol}
	if protocol == antigravityIDEChat || protocol == antigravityIDEResponses {
		a.responses = apicompat.NewAnthropicEventToResponsesState()
		a.responses.Model = model
	}
	if protocol == antigravityIDEChat {
		a.chat = apicompat.NewResponsesEventToChatState()
		a.chat.Model, a.chat.IncludeUsage = model, includeUsage
	}
	return a
}

func (a *antigravityIDEStreamAdapter) emit(data []byte, usage *antigravityide.ClaudeUsage) ([]byte, error) {
	if a.responses == nil {
		return data, nil
	}
	var output bytes.Buffer
	reader := antigravityide.NewSSEReader(bytes.NewReader(data), antigravityide.DefaultMaxSSEFrameBytes)
	for {
		frame, err := reader.ReadFrame()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		var event apicompat.AnthropicStreamEvent
		if err := json.Unmarshal([]byte(frame.Data), &event); err != nil {
			return nil, err
		}
		for _, responseEvent := range apicompat.AnthropicEventToResponsesEvents(&event, a.responses) {
			output.Write(a.emitResponses(responseEvent, usage))
		}
	}
	return output.Bytes(), nil
}

func (a *antigravityIDEStreamAdapter) emitResponses(event apicompat.ResponsesStreamEvent, usage *antigravityide.ClaudeUsage) []byte {
	if event.Response != nil && event.Response.Usage != nil && usage != nil {
		response := *event.Response
		response.Usage = antigravityIDEResponsesUsage(response.Usage, usage)
		event.Response = &response
	}
	var output bytes.Buffer
	if a.chat == nil {
		if event.Response != nil && event.Response.Usage != nil && usage != nil {
			// Terminal events use the default event wire shape; keep the custom
			// item/delta marshaler for every other event.
			type eventAlias apicompat.ResponsesStreamEvent
			data, _ := json.Marshal(struct {
				eventAlias
				Response any `json:"response"`
			}{eventAlias(event), antigravityIDEResponsesWire(event.Response)})
			return []byte(fmt.Sprintf("event: %s\ndata: %s\n\n", event.Type, data))
		}
		data, _ := apicompat.ResponsesEventToSSE(event)
		return []byte(data)
	}
	for _, chunk := range apicompat.ResponsesEventToChatChunks(&event, a.chat) {
		data, _ := apicompat.ChatChunkToSSE(chunk)
		output.WriteString(data)
	}
	return output.Bytes()
}

func (a *antigravityIDEStreamAdapter) finish(usage *antigravityide.ClaudeUsage) []byte {
	var output bytes.Buffer
	if a.responses != nil {
		for _, event := range apicompat.FinalizeAnthropicResponsesStream(a.responses) {
			output.Write(a.emitResponses(event, usage))
		}
	}
	if a.chat != nil {
		for _, chunk := range apicompat.FinalizeResponsesChatStream(a.chat) {
			data, _ := apicompat.ChatChunkToSSE(chunk)
			output.WriteString(data)
		}
		output.WriteString("data: [DONE]\n\n")
	}
	return output.Bytes()
}

func antigravityIDEStreamError(protocol antigravityIDEProtocol) []byte {
	data := `{"error":{"type":"upstream_error","message":"IDE upstream stream interrupted"}}`
	if protocol == antigravityIDEChat || protocol == antigravityIDEGemini {
		return []byte("data: " + data + "\n\n")
	}
	return []byte(fmt.Sprintf("event: error\ndata: %s\n\n", data))
}
