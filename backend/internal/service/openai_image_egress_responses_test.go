package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type writeSignalResponseWriter struct {
	gin.ResponseWriter
	written chan struct{}
}

func (w *writeSignalResponseWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	select {
	case w.written <- struct{}{}:
	default:
	}
	return n, err
}

type blockingImageHeartbeatWriter struct {
	gin.ResponseWriter
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	writes  atomic.Int32
}

func (w *blockingImageHeartbeatWriter) Write(data []byte) (int, error) {
	if string(data) == ":\n\n" {
		w.writes.Add(1)
		w.once.Do(func() { close(w.entered) })
		<-w.release
	}
	return w.ResponseWriter.Write(data)
}

func TestOpenAIResponsesImageProgressKeepaliveStopJoinsBlockedWrite(t *testing.T) {
	for _, cancelContext := range []bool{false, true} {
		name := "stop"
		if cancelContext {
			name = "context canceled"
		}
		t.Run(name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
			blocked := &blockingImageHeartbeatWriter{ResponseWriter: c.Writer, entered: make(chan struct{}), release: make(chan struct{})}
			c.Writer = blocked
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(blocked.release) }) }
			defer release()
			writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
			stop := writer.StartKeepalive(time.Millisecond)
			select {
			case <-blocked.entered:
			case <-time.After(time.Second):
				t.Fatal("heartbeat did not enter the writer")
			}
			if cancelContext {
				cancel()
			}
			started := make(chan struct{}, 2)
			stopped := make(chan struct{}, 2)
			for i := 0; i < 2; i++ {
				go func() {
					started <- struct{}{}
					stop()
					stopped <- struct{}{}
				}()
			}
			<-started
			<-started
			select {
			case <-stopped:
				t.Fatal("stop returned while heartbeat Write was still blocked")
			case <-time.After(30 * time.Millisecond):
			}
			release()
			for i := 0; i < 2; i++ {
				select {
				case <-stopped:
				case <-time.After(time.Second):
					t.Fatal("stop failed to join the heartbeat after releasing Write")
				}
			}
			stop() // Repeated stops also complete after cancellation.
			require.Equal(t, int32(1), blocked.writes.Load())
			_, err := c.Writer.Write([]byte("event: response.completed\n\n"))
			require.NoError(t, err)
			require.Equal(t, ":\n\nevent: response.completed\n\n", recorder.Body.String())
		})
	}
}

func TestOpenAIResponsesImageProgressKeepaliveCanceledBeforeStart(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
	writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
	stop := writer.StartKeepalive(time.Nanosecond)
	stop()
	stop()
	require.Empty(t, recorder.Body.String())
}

func TestOpenAIResponsesImageProgressWriterAccumulatesDeltasInOnePart(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")

	require.NoError(t, writer.EmitReasoningDelta("正在上传参考图 1", false))
	require.NoError(t, writer.EmitReasoningDelta(" 耗时: 1200ms\r\n", true))
	events := parseOpenAIImageTestSSEEvents(rec.Body.String())
	require.Len(t, events, 7)
	require.Equal(t, "response.reasoning_summary_part.added", events[2].Name)
	requireOpenAIImageReasoningDeltaOfficialFields(t, events[3])
	requireOpenAIImageReasoningDeltaOfficialFields(t, events[4])
	require.Equal(t, "正在上传参考图 1", gjson.Get(events[3].Data, "delta").String())
	require.Equal(t, " 耗时: 1200ms", gjson.Get(events[4].Data, "delta").String())
	require.Equal(t, int64(0), gjson.Get(events[3].Data, "summary_index").Int())
	require.Equal(t, int64(0), gjson.Get(events[4].Data, "summary_index").Int())
	require.NotContains(t, gjson.Get(events[4].Data, "delta").String(), "\r")
	require.NotContains(t, gjson.Get(events[4].Data, "delta").String(), "\n")
	require.Equal(t, "response.reasoning_summary_text.done", events[5].Name)
	require.Equal(t, "正在上传参考图 1 耗时: 1200ms", gjson.Get(events[5].Data, "text").String())
	require.Equal(t, "response.reasoning_summary_part.done", events[6].Name)
	require.Equal(t, "正在上传参考图 1 耗时: 1200ms", gjson.Get(events[6].Data, "part.text").String())

	require.NoError(t, writer.EmitReasoningDelta("等待生成结果", false))
	require.NoError(t, writer.CloseReasoning())
	events = parseOpenAIImageTestSSEEvents(rec.Body.String())
	require.Equal(t, "response.reasoning_summary_part.added", events[7].Name)
	require.Equal(t, int64(1), gjson.Get(events[8].Data, "summary_index").Int())
	require.Equal(t, "response.reasoning_summary_text.done", events[9].Name)
	require.Equal(t, "等待生成结果", gjson.Get(events[9].Data, "text").String())
	require.Equal(t, "response.reasoning_summary_part.done", events[10].Name)
	require.Equal(t, "response.output_item.done", events[11].Name)
	require.Equal(t, "正在上传参考图 1 耗时: 1200ms", gjson.Get(events[11].Data, "item.summary.0.text").String())
	require.Equal(t, "等待生成结果", gjson.Get(events[11].Data, "item.summary.1.text").String())
}

func TestOpenAIResponsesImageProgressWriterAppliesReasoningUsageIdempotently(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")

	require.NoError(t, writer.EmitReasoningDelta("正在上传参考图", false))
	require.NoError(t, writer.EmitReasoningDelta(" 耗时: 12ms", true))
	usage := OpenAIUsage{OutputTokens: 7, ThinkingTokens: 2}
	codec, err := openAIInputTokensCodecForModel("gpt-image-2")
	require.NoError(t, err)
	progressTokens, err := codec.Count("正在上传参考图 耗时: 12ms")
	require.NoError(t, err)

	require.NoError(t, writer.ApplyReasoningUsage(&usage))
	require.Equal(t, 7+progressTokens, usage.OutputTokens)
	require.Equal(t, 2+progressTokens, usage.ThinkingTokens)

	require.NoError(t, writer.ApplyReasoningUsage(&usage))
	require.Equal(t, 7+progressTokens, usage.OutputTokens)
	require.Equal(t, 2+progressTokens, usage.ThinkingTokens)

	require.NoError(t, writer.EmitSuccess())
	require.NoError(t, writer.EmitSuccess())
	events := parseOpenAIImageTestSSEEvents(rec.Body.String())
	successText := ""
	successCount := 0
	for _, event := range events {
		if event.Name != "response.reasoning_summary_text.delta" {
			continue
		}
		delta := gjson.Get(event.Data, "delta").String()
		if strings.HasPrefix(delta, "图片生成成功 耗时 ") {
			successText = delta
			successCount++
		}
	}
	require.Equal(t, 1, successCount)
	require.NotEmpty(t, successText)
	allTokens, err := codec.Count("正在上传参考图 耗时: 12ms" + successText)
	require.NoError(t, err)
	require.NoError(t, writer.ApplyReasoningUsage(&usage))
	require.Equal(t, 7+allTokens, usage.OutputTokens)
	require.Equal(t, 2+allTokens, usage.ThinkingTokens)
}

func TestFireFlyImageProgressReporterCompletesEachStageInOnePart(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
	ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
	reporter := newImageProgressReporter(ctx)

	require.NoError(t, reporter.AcquiringSession())
	require.NoError(t, reporter.ProcessingTextReferences())
	require.NoError(t, reporter.Completed())
	require.NoError(t, writer.CloseReasoning())

	events := parseOpenAIImageTestSSEEvents(rec.Body.String())
	var reasoningDone openAIImageTestSSEEvent
	for _, event := range events {
		if event.Name == "response.output_item.done" && gjson.Get(event.Data, "item.type").String() == "reasoning" {
			reasoningDone = event
			break
		}
	}
	require.NotEmpty(t, reasoningDone.Data)
	require.Len(t, gjson.Get(reasoningDone.Data, "item.summary").Array(), 2)
	require.Regexp(t, `^正在获取匿名会话… 耗时: \d+ms$`, gjson.Get(reasoningDone.Data, "item.summary.0.text").String())
	require.Regexp(t, `^处理文本参考文件中\.\.\. 耗时: \d+ms$`, gjson.Get(reasoningDone.Data, "item.summary.1.text").String())
}

func TestFireFlyImageProgressReporterRetryClosesPartAndAllowsSameStageAgain(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
	ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
	reporter := newImageProgressReporter(ctx)

	require.NoError(t, reporter.UploadingInput("参考图 1"))
	require.NoError(t, reporter.StageRetryFailed(false, fireFlyImageUpstreamError(http.StatusTooManyRequests, nil, []byte(`{"error":{"message":"rate limited while uploading"}}`))))
	require.NoError(t, reporter.ProxySwitching(1, 2))
	require.NoError(t, reporter.UploadingInput("参考图 1"))
	require.NoError(t, reporter.InputUploadCompleted())
	require.NoError(t, writer.CloseReasoning())

	events := parseOpenAIImageTestSSEEvents(rec.Body.String())
	var partDone []openAIImageTestSSEEvent
	for _, event := range events {
		if event.Name == "response.reasoning_summary_part.done" {
			partDone = append(partDone, event)
		}
	}
	require.Len(t, partDone, 4)
	partTexts := make([]string, 0, len(partDone))
	for _, event := range partDone {
		partTexts = append(partTexts, gjson.Get(event.Data, "part.text").String())
	}
	require.Regexp(t, `^正在上传 参考图 1 失败：上游限流 429(?:：.*)? 耗时: [0-9]+ms$`, partTexts[0])
	require.Equal(t, "正在切换代理 IP，第 1/2 次重试", partTexts[1])
	require.Regexp(t, `^正在上传 参考图 1 耗时: [0-9]+ms$`, partTexts[2])
	require.Regexp(t, `^参考图上传完成 耗时: [0-9]+ms$`, partTexts[3])
	require.NotContains(t, partTexts[0], "正在切换代理 IP")
	require.NotContains(t, partTexts[0], "正在上传 参考图 1 耗时", "失败 part 不得与成功耗时粘连")
	require.NotContains(t, partTexts[1], "耗时:")
}

func TestFireFlyImageProgressReporterUsesExplicitLifecycleSignals(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
	ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
	reporter := newImageProgressReporter(ctx)

	require.NoError(t, reporter.WaitingResult())
	require.NoError(t, reporter.StageFailed(true, errors.New("poll result timed out")))

	events := parseOpenAIImageTestSSEEvents(rec.Body.String())
	foundImageItem := false
	foundTimeout := false
	for _, event := range events {
		switch event.Name {
		case "response.output_item.added":
			if gjson.Get(event.Data, "item.type").String() == "image_generation_call" {
				foundImageItem = true
			}
		case "response.reasoning_summary_text.delta":
			requireOpenAIImageReasoningDeltaOfficialFields(t, event)
			if strings.Contains(gjson.Get(event.Data, "delta").String(), "等待超时 耗时:") {
				foundTimeout = true
			}
		}
	}
	require.True(t, foundImageItem)
	require.True(t, foundTimeout)
}

func TestBuildOpenAIImageResponsesEgressBody(t *testing.T) {
	t.Run("builds responses body from canonical image result", func(t *testing.T) {
		result := &OpenAIImageResult{
			Images: []OpenAIImageArtifact{
				{
					B64JSON:       "aGVsbG8=",
					RevisedPrompt: "draw a cat",
					OutputFormat:  "png",
				},
				{
					URL:           "data:image/webp;base64,d29ybGQ=",
					RevisedPrompt: "draw a dog",
					OutputFormat:  "webp",
				},
				{
					B64JSON:       "data:image/jpeg;base64,ZGF0YQ==",
					RevisedPrompt: "draw a bird",
				},
			},
			Usage: OpenAIUsage{
				InputTokens:  3,
				OutputTokens: 5,
			},
			Model:         "gpt-image-2",
			UpstreamModel: "gpt-image-9",
		}

		body, err := BuildOpenAIImageResponsesEgressBody(result)
		require.NoError(t, err)
		require.True(t, gjson.ValidBytes(body))
		require.Equal(t, "response", gjson.GetBytes(body, "object").String())
		require.Equal(t, "completed", gjson.GetBytes(body, "status").String())
		require.Equal(t, "gpt-image-2", gjson.GetBytes(body, "model").String())
		require.Len(t, gjson.GetBytes(body, "output").Array(), 3)
		require.Equal(t, "image_generation_call", gjson.GetBytes(body, "output.0.type").String())
		require.Equal(t, "completed", gjson.GetBytes(body, "output.0.status").String())
		require.Equal(t, "aGVsbG8=", gjson.GetBytes(body, "output.0.result").String())
		require.Equal(t, "draw a cat", gjson.GetBytes(body, "output.0.revised_prompt").String())
		require.Equal(t, "png", gjson.GetBytes(body, "output.0.output_format").String())
		require.Equal(t, "d29ybGQ=", gjson.GetBytes(body, "output.1.result").String())
		require.Equal(t, "draw a dog", gjson.GetBytes(body, "output.1.revised_prompt").String())
		require.Equal(t, "webp", gjson.GetBytes(body, "output.1.output_format").String())
		require.Equal(t, "ZGF0YQ==", gjson.GetBytes(body, "output.2.result").String())
		require.Equal(t, "draw a bird", gjson.GetBytes(body, "output.2.revised_prompt").String())
		require.Equal(t, "jpg", gjson.GetBytes(body, "output.2.output_format").String())
		require.Equal(t, int64(3), gjson.GetBytes(body, "usage.input_tokens").Int())
		require.Equal(t, int64(5), gjson.GetBytes(body, "usage.output_tokens").Int())
		require.Equal(t, int64(8), gjson.GetBytes(body, "usage.total_tokens").Int())
		require.Equal(t, int64(3), gjson.GetBytes(body, "usage.output_tokens_details.image_tokens").Int())
	})

	t.Run("rejects empty or non convertible results", func(t *testing.T) {
		_, err := BuildOpenAIImageResponsesEgressBody(nil)
		require.ErrorContains(t, err, "result")

		_, err = BuildOpenAIImageResponsesEgressBody(&OpenAIImageResult{})
		require.ErrorContains(t, err, "images")

		_, err = BuildOpenAIImageResponsesEgressBody(&OpenAIImageResult{
			Images: []OpenAIImageArtifact{{URL: "https://example.com/image.png"}},
		})
		require.ErrorContains(t, err, "base64")

		_, err = BuildOpenAIImageResponsesEgressBody(&OpenAIImageResult{
			Images: []OpenAIImageArtifact{{URL: "ftp://example.com/image.png"}},
		})
		require.ErrorContains(t, err, "base64")
	})

	t.Run("response_format url emits artifact public url without base64", func(t *testing.T) {
		result := &OpenAIImageResult{
			Images: []OpenAIImageArtifact{{
				B64JSON:       "aGVsbG8=",
				URL:           "https://origin.example.com/image.png",
				PublicURL:     "https://cdn.example.com/image.png",
				RevisedPrompt: "draw a cat",
				OutputFormat:  "png",
			}},
			Model: "gpt-image-2",
		}

		body, err := BuildOpenAIImageResponsesEgressBody(result, &OpenAIImageTask{ResponseFormat: "url"})
		require.NoError(t, err)
		require.Equal(t, "https://cdn.example.com/image.png", gjson.GetBytes(body, "output.0.url").String())
		require.False(t, gjson.GetBytes(body, "output.0.result").Exists())
		require.False(t, gjson.GetBytes(body, "output.0.b64_json").Exists())
	})

	t.Run("response_format url falls back to artifact url and accepts remote only artifact", func(t *testing.T) {
		result := &OpenAIImageResult{
			Images: []OpenAIImageArtifact{{
				URL:           "https://files.example.com/generated.png",
				RevisedPrompt: "draw a cat",
			}},
			Model: "gpt-image-2",
		}

		body, err := BuildOpenAIImageResponsesEgressBody(result, &OpenAIImageTask{ResponseFormat: "url"})
		require.NoError(t, err)
		require.Equal(t, "https://files.example.com/generated.png", gjson.GetBytes(body, "output.0.url").String())
		require.False(t, gjson.GetBytes(body, "output.0.result").Exists())
		require.False(t, gjson.GetBytes(body, "output.0.b64_json").Exists())
	})

	t.Run("response_format url falls back to data url when artifact has only base64", func(t *testing.T) {
		result := &OpenAIImageResult{
			Images: []OpenAIImageArtifact{{
				B64JSON:      "aGVsbG8=",
				OutputFormat: "png",
			}},
			Model: "gpt-image-2",
		}

		body, err := BuildOpenAIImageResponsesEgressBody(result, &OpenAIImageTask{ResponseFormat: "url"})
		require.NoError(t, err)
		require.Equal(t, "data:image/png;base64,aGVsbG8=", gjson.GetBytes(body, "output.0.url").String())
		require.False(t, gjson.GetBytes(body, "output.0.result").Exists())
		require.False(t, gjson.GetBytes(body, "output.0.b64_json").Exists())
	})
}

func TestWriteOpenAIImageResponsesEgress(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("writes json response for non streaming task", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)

		task := &OpenAIImageTask{Stream: false}
		result := &OpenAIImageResult{
			Model: "gpt-image-2",
			Images: []OpenAIImageArtifact{{
				B64JSON:       "aGVsbG8=",
				RevisedPrompt: "draw a cat",
				OutputFormat:  "png",
			}},
		}

		err := WriteOpenAIImageResponsesEgress(c, task, result)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "application/json; charset=utf-8", rec.Header().Get("Content-Type"))
		require.Equal(t, "response", gjson.Get(rec.Body.String(), "object").String())
		require.Equal(t, "aGVsbG8=", gjson.Get(rec.Body.String(), "output.0.result").String())
	})

	t.Run("writes responses sse sequence for streaming task", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)

		task := &OpenAIImageTask{Stream: true}
		result := &OpenAIImageResult{
			Model:         "gpt-image-2",
			UpstreamModel: "gpt-image-9",
			Images: []OpenAIImageArtifact{{
				B64JSON:       "aGVsbG8=",
				RevisedPrompt: "draw a cat",
				OutputFormat:  "png",
			}},
		}

		err := WriteOpenAIImageResponsesEgress(c, task, result)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))
		require.Equal(t, "keep-alive", rec.Header().Get("Connection"))
		require.Equal(t, "no", rec.Header().Get("X-Accel-Buffering"))
		require.True(t, rec.Flushed)

		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		require.Len(t, events, 5)
		require.Equal(t, "response.created", events[0].Name)
		require.Equal(t, "response.created", gjson.Get(events[0].Data, "type").String())
		require.Equal(t, "gpt-image-2", gjson.Get(events[0].Data, "response.model").String())
		require.Equal(t, "response.output_item.added", events[1].Name)
		require.Equal(t, "response.output_item.added", gjson.Get(events[1].Data, "type").String())
		require.Equal(t, int64(0), gjson.Get(events[1].Data, "output_index").Int())
		require.Equal(t, "image_generation_call", gjson.Get(events[1].Data, "item.type").String())
		require.Equal(t, "in_progress", gjson.Get(events[1].Data, "item.status").String())
		require.Equal(t, "", gjson.Get(events[1].Data, "item.result").String())
		startedImageID := gjson.Get(events[1].Data, "item.id").String()
		require.NotEmpty(t, startedImageID)
		require.Equal(t, "response.output_item.done", events[2].Name)
		require.Equal(t, "image_generation_call", gjson.Get(events[2].Data, "item.type").String())
		require.Equal(t, startedImageID, gjson.Get(events[2].Data, "item.id").String())
		require.Equal(t, "aGVsbG8=", gjson.Get(events[2].Data, "item.result").String())
		require.Equal(t, "response.completed", events[3].Name)
		require.Equal(t, "response.completed", gjson.Get(events[3].Data, "type").String())
		require.Equal(t, "gpt-image-2", gjson.Get(events[3].Data, "response.model").String())
		require.Len(t, gjson.Get(events[3].Data, "response.output").Array(), 0)
		require.Equal(t, 1, strings.Count(rec.Body.String(), "aGVsbG8="))
		require.Equal(t, "[DONE]", events[4].Data)
	})

	t.Run("writes json response with url output for non streaming url task", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)

		task := &OpenAIImageTask{Stream: false, ResponseFormat: "url"}
		result := &OpenAIImageResult{
			Model: "gpt-image-2",
			Images: []OpenAIImageArtifact{{
				B64JSON:   "aGVsbG8=",
				PublicURL: "https://cdn.example.com/nonstream.png",
			}},
		}

		err := WriteOpenAIImageResponsesEgress(c, task, result)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "https://cdn.example.com/nonstream.png", gjson.Get(rec.Body.String(), "output.0.url").String())
		require.False(t, gjson.Get(rec.Body.String(), "output.0.result").Exists())
		require.False(t, gjson.Get(rec.Body.String(), "output.0.b64_json").Exists())
	})

	t.Run("writes responses sse sequence with url output for streaming url task", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)

		task := &OpenAIImageTask{Stream: true, ResponseFormat: "url"}
		result := &OpenAIImageResult{
			Model: "gpt-image-2",
			Images: []OpenAIImageArtifact{{
				URL: "https://files.example.com/stream.png",
			}},
		}

		err := WriteOpenAIImageResponsesEgress(c, task, result)
		require.NoError(t, err)
		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		require.Len(t, events, 5)
		require.Equal(t, "response.output_item.added", events[1].Name)
		require.False(t, gjson.Get(events[1].Data, "item.url").Exists())
		require.False(t, gjson.Get(events[1].Data, "item.result").Exists())
		require.Equal(t, "response.output_item.done", events[2].Name)
		require.Equal(t, "https://files.example.com/stream.png", gjson.Get(events[2].Data, "item.url").String())
		require.False(t, gjson.Get(events[2].Data, "item.result").Exists())
		require.False(t, gjson.Get(events[2].Data, "item.b64_json").Exists())
		require.Equal(t, "[DONE]", events[4].Data)
	})

	t.Run("streaming assistant text fallback keeps completed output", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)

		task := &OpenAIImageTask{Stream: true}
		result := &OpenAIImageResult{
			Model:              "gpt-image-2",
			AssistantText:      "visible fallback",
			AssistantMessageID: "msg_fallback",
			Usage: OpenAIUsage{
				InputTokens:  2,
				OutputTokens: 3,
			},
		}

		err := WriteOpenAIImageResponsesEgress(c, task, result)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))

		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		require.Len(t, events, 5)
		require.Equal(t, "response.created", events[0].Name)
		require.Equal(t, "response.output_item.added", events[1].Name)
		require.Equal(t, "response.output_item.done", events[2].Name)
		require.Equal(t, "msg_fallback", gjson.Get(events[2].Data, "item.id").String())
		require.Equal(t, "message", gjson.Get(events[2].Data, "item.type").String())
		require.Equal(t, "visible fallback", gjson.Get(events[2].Data, "item.content.0.text").String())
		require.Equal(t, "response.completed", events[3].Name)
		require.Len(t, gjson.Get(events[3].Data, "response.output").Array(), 1)
		require.Equal(t, "msg_fallback", gjson.Get(events[3].Data, "response.output.0.id").String())
		require.Equal(t, "visible fallback", gjson.Get(events[3].Data, "response.output.0.content.0.text").String())
		require.Equal(t, int64(2), gjson.Get(events[3].Data, "response.usage.input_tokens").Int())
		require.Equal(t, int64(3), gjson.Get(events[3].Data, "response.usage.output_tokens").Int())
		require.Equal(t, "[DONE]", events[4].Data)
	})

	t.Run("streaming billable oauth no-image result emits failed terminal", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)

		err := WriteOpenAIImageResponsesEgress(c, &OpenAIImageTask{Stream: true}, &OpenAIImageResult{
			Model:           "gpt-image-2",
			ResponseID:      "resp_oauth_no_image",
			AssistantText:   "I could not generate that image.",
			BillableFailure: true,
			Usage: OpenAIUsage{
				InputTokens:  5,
				OutputTokens: 7,
			},
		})
		require.NoError(t, err)

		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		require.Len(t, events, 3)
		require.Equal(t, "response.created", events[0].Name)
		require.Equal(t, "response.failed", events[1].Name)
		require.Equal(t, "failed", gjson.Get(events[1].Data, "response.status").String())
		require.Equal(t, "resp_oauth_no_image", gjson.Get(events[1].Data, "response.id").String())
		require.Equal(t, "no_image_generated", gjson.Get(events[1].Data, "response.error.code").String())
		require.Equal(t, "[DONE]", events[2].Data)
		require.NotContains(t, rec.Body.String(), "response.completed")
		require.NotContains(t, rec.Body.String(), "succeeded")
	})

	t.Run("streaming backend buffered no-image result emits failed terminal", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)

		err := WriteOpenAIImageResponsesEgress(c, &OpenAIImageTask{Stream: true}, &OpenAIImageResult{
			Model:            "gpt-image-2",
			ResponseID:       "resp_backend_no_image",
			AssistantText:    "The backend did not return an image.",
			UpstreamProtocol: OpenAIImageProtocolBackend,
		})
		require.NoError(t, err)

		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		require.Len(t, events, 3)
		require.Equal(t, "response.created", events[0].Name)
		require.Equal(t, "response.failed", events[1].Name)
		require.Equal(t, "failed", gjson.Get(events[1].Data, "response.status").String())
		require.Equal(t, "no_image_generated", gjson.Get(events[1].Data, "response.error.code").String())
		require.Equal(t, "[DONE]", events[2].Data)
		require.NotContains(t, rec.Body.String(), "response.completed")
		require.NotContains(t, rec.Body.String(), "succeeded")
	})

	t.Run("streaming backend no-image failure with progress writer never emits success", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		request := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		progress := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
		c.Request = request.WithContext(WithOpenAIResponsesImageProgressWriter(request.Context(), progress))
		require.NoError(t, progress.EmitReasoning("生成图片中"))

		result := &OpenAIImageResult{
			Model:            "gpt-image-2",
			AssistantText:    "The backend did not return an image.",
			UpstreamProtocol: OpenAIImageProtocolBackend,
		}
		err := WriteOpenAIImageResponsesEgress(c, &OpenAIImageTask{Stream: true}, result)
		require.NoError(t, err)

		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		require.NotEmpty(t, events)
		require.Equal(t, "response.failed", events[len(events)-2].Name)
		require.Equal(t, "[DONE]", events[len(events)-1].Data)
		require.Equal(t, "failed", gjson.Get(events[len(events)-2].Data, "response.status").String())
		require.Equal(t, progress.ResponseID(), gjson.Get(events[len(events)-2].Data, "response.id").String())
		reasoningTokens, err := progress.ReasoningTokenCount()
		require.NoError(t, err)
		require.Positive(t, reasoningTokens)
		require.Zero(t, result.Usage.OutputTokens)
		require.Zero(t, result.Usage.ThinkingTokens)
		require.Zero(t, gjson.Get(events[len(events)-2].Data, "response.usage.output_tokens").Int())
		require.Zero(t, gjson.Get(events[len(events)-2].Data, "response.usage.output_tokens_details.reasoning_tokens").Int())
		require.NotContains(t, rec.Body.String(), "response.completed")
		require.NotContains(t, rec.Body.String(), "succeeded")
	})

	t.Run("streaming image items handle multiple outputs and usage fallback", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)

		task := &OpenAIImageTask{Stream: true}
		result := &OpenAIImageResult{
			Model: "gpt-image-2",
			Images: []OpenAIImageArtifact{
				{
					B64JSON:       "Zmlyc3Q=",
					RevisedPrompt: "draw first",
					OutputFormat:  "png",
				},
				{
					URL:           "data:image/webp;base64,c2Vjb25k",
					RevisedPrompt: "draw second",
					OutputFormat:  "webp",
				},
			},
			Usage: OpenAIUsage{
				InputTokens:  3,
				OutputTokens: 7,
			},
		}

		err := WriteOpenAIImageResponsesEgress(c, task, result)
		require.NoError(t, err)

		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		require.Len(t, events, 7)
		require.Equal(t, "response.created", events[0].Name)
		require.Equal(t, "response.output_item.added", events[1].Name)
		require.Equal(t, int64(0), gjson.Get(events[1].Data, "output_index").Int())
		firstID := gjson.Get(events[1].Data, "item.id").String()
		require.NotEmpty(t, firstID)
		require.Equal(t, "", gjson.Get(events[1].Data, "item.result").String())
		require.Equal(t, "response.output_item.done", events[2].Name)
		require.Equal(t, int64(0), gjson.Get(events[2].Data, "output_index").Int())
		require.Equal(t, firstID, gjson.Get(events[2].Data, "item.id").String())
		require.Equal(t, "Zmlyc3Q=", gjson.Get(events[2].Data, "item.result").String())
		require.Equal(t, "png", gjson.Get(events[2].Data, "item.output_format").String())
		require.Equal(t, "response.output_item.added", events[3].Name)
		require.Equal(t, int64(1), gjson.Get(events[3].Data, "output_index").Int())
		secondID := gjson.Get(events[3].Data, "item.id").String()
		require.NotEmpty(t, secondID)
		require.NotEqual(t, firstID, secondID)
		require.Equal(t, "", gjson.Get(events[3].Data, "item.result").String())
		require.Equal(t, "response.output_item.done", events[4].Name)
		require.Equal(t, int64(1), gjson.Get(events[4].Data, "output_index").Int())
		require.Equal(t, secondID, gjson.Get(events[4].Data, "item.id").String())
		require.Equal(t, "c2Vjb25k", gjson.Get(events[4].Data, "item.result").String())
		require.Equal(t, "webp", gjson.Get(events[4].Data, "item.output_format").String())
		require.Equal(t, "response.completed", events[5].Name)
		require.Len(t, gjson.Get(events[5].Data, "response.output").Array(), 0)
		require.Equal(t, int64(3), gjson.Get(events[5].Data, "response.usage.input_tokens").Int())
		require.Equal(t, int64(7), gjson.Get(events[5].Data, "response.usage.output_tokens").Int())
		require.Equal(t, int64(2), gjson.Get(events[5].Data, "response.usage.output_tokens_details.image_tokens").Int())
		require.Equal(t, 1, strings.Count(rec.Body.String(), "Zmlyc3Q="))
		require.Equal(t, 1, strings.Count(rec.Body.String(), "c2Vjb25k"))
		require.Equal(t, "[DONE]", events[6].Data)
	})

	t.Run("progress writer emits sse comment keepalive", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		written := make(chan struct{}, 1)
		c.Writer = &writeSignalResponseWriter{ResponseWriter: c.Writer, written: written}
		req, cancel := context.WithCancel(context.Background())
		defer cancel()
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(req)
		writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")

		stop := writer.StartKeepalive(2 * time.Millisecond)
		select {
		case <-written:
		case <-time.After(200 * time.Millisecond):
			t.Fatal("keepalive was not written")
		}
		stop()
	})

	t.Run("progress writer emits reasoning summary events", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
		c.Request = req.WithContext(WithOpenAIResponsesImageProgressWriter(context.Background(), writer))

		err := writer.EmitReasoning("上传第 1 张参考图")
		require.NoError(t, err)

		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		require.Len(t, events, 6)
		require.Equal(t, "response.created", events[0].Name)
		require.Equal(t, "response.output_item.added", events[1].Name)
		reasoningItemID := gjson.Get(events[1].Data, "item.id").String()
		require.NotEmpty(t, reasoningItemID)
		require.Equal(t, "response.reasoning_summary_part.added", events[2].Name)
		requireOpenAIImageReasoningDeltaOfficialFields(t, events[3])
		require.Equal(t, reasoningItemID, gjson.Get(events[3].Data, "item_id").String())
		require.Equal(t, int64(0), gjson.Get(events[3].Data, "summary_index").Int())
		require.Equal(t, "上传第 1 张参考图", gjson.Get(events[3].Data, "delta").String())
		require.NotContains(t, gjson.Get(events[3].Data, "delta").String(), "\r")
		require.NotContains(t, gjson.Get(events[3].Data, "delta").String(), "\n")
		require.Equal(t, "response.reasoning_summary_text.done", events[4].Name)
		require.Equal(t, "上传第 1 张参考图", gjson.Get(events[4].Data, "text").String())
		require.Equal(t, "response.reasoning_summary_part.done", events[5].Name)
		require.Equal(t, "上传第 1 张参考图", gjson.Get(events[5].Data, "part.text").String())
		require.True(t, writer.HasSemanticOutput())
	})

	t.Run("streaming egress reuses progress response envelope without duplicate created", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
		c.Request = req.WithContext(WithOpenAIResponsesImageProgressWriter(context.Background(), writer))
		require.NoError(t, writer.EmitReasoning("准备生成图片"))
		require.NoError(t, writer.EmitReasoning("生成图片中"))
		require.NoError(t, writer.EnsureImageGenerationStarted())

		task := &OpenAIImageTask{Stream: true}
		result := &OpenAIImageResult{
			Model:         "gpt-image-2",
			UpstreamModel: "gpt-image-9",
			Images: []OpenAIImageArtifact{{
				B64JSON:       "aGVsbG8=",
				RevisedPrompt: "draw a cat",
				OutputFormat:  "png",
			}},
		}

		err := WriteOpenAIImageResponsesEgress(c, task, result)
		require.NoError(t, err)

		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		require.Len(t, events, 19)
		createdCount := 0
		for _, event := range events {
			if event.Name == "response.created" {
				createdCount++
			}
		}
		require.Equal(t, 1, createdCount)
		require.Equal(t, "gpt-image-2", gjson.Get(events[0].Data, "response.model").String())
		require.Equal(t, "response.output_item.added", events[1].Name)
		reasoningItemID := gjson.Get(events[1].Data, "item.id").String()
		require.NotEmpty(t, reasoningItemID)
		require.Equal(t, "response.reasoning_summary_part.added", events[2].Name)
		requireOpenAIImageReasoningDeltaOfficialFields(t, events[3])
		require.Equal(t, "准备生成图片", gjson.Get(events[3].Data, "delta").String())
		require.Equal(t, "response.reasoning_summary_text.done", events[4].Name)
		require.Equal(t, "response.reasoning_summary_part.done", events[5].Name)
		require.Equal(t, "response.reasoning_summary_part.added", events[6].Name)
		requireOpenAIImageReasoningDeltaOfficialFields(t, events[7])
		require.Equal(t, "生成图片中", gjson.Get(events[7].Data, "delta").String())
		require.Equal(t, "response.reasoning_summary_text.done", events[8].Name)
		require.Equal(t, "response.reasoning_summary_part.done", events[9].Name)
		require.Equal(t, "response.output_item.added", events[10].Name)
		startedImageID := gjson.Get(events[10].Data, "item.id").String()
		require.NotEmpty(t, startedImageID)
		require.Equal(t, "response.reasoning_summary_part.added", events[11].Name)
		requireOpenAIImageReasoningDeltaOfficialFields(t, events[12])
		finalProgress := gjson.Get(events[12].Data, "delta").String()
		require.Regexp(t, `^图片生成成功 耗时 \d+ms$`, finalProgress)
		require.Equal(t, "response.reasoning_summary_text.done", events[13].Name)
		require.Equal(t, finalProgress, gjson.Get(events[13].Data, "text").String())
		require.Equal(t, "response.reasoning_summary_part.done", events[14].Name)
		require.Equal(t, "response.output_item.done", events[15].Name)
		require.Equal(t, "reasoning", gjson.Get(events[15].Data, "item.type").String())
		require.Equal(t, "准备生成图片", gjson.Get(events[15].Data, "item.summary.0.text").String())
		require.Equal(t, "生成图片中", gjson.Get(events[15].Data, "item.summary.1.text").String())
		require.Equal(t, finalProgress, gjson.Get(events[15].Data, "item.summary.2.text").String())
		require.Equal(t, "response.output_item.done", events[16].Name)
		require.Equal(t, startedImageID, gjson.Get(events[16].Data, "item.id").String())
		require.Equal(t, "aGVsbG8=", gjson.Get(events[16].Data, "item.result").String())
		require.Equal(t, "response.completed", events[17].Name)
		require.Equal(t, "gpt-image-2", gjson.Get(events[17].Data, "response.model").String())
		codec, err := openAIInputTokensCodecForModel("gpt-image-2")
		require.NoError(t, err)
		reasoningTokens, err := codec.Count("准备生成图片" + "生成图片中" + finalProgress)
		require.NoError(t, err)
		require.Equal(t, int64(reasoningTokens), gjson.Get(events[17].Data, "response.usage.output_tokens").Int())
		require.Equal(t, int64(reasoningTokens), gjson.Get(events[17].Data, "response.usage.output_tokens_details.reasoning_tokens").Int())
		require.Equal(t, reasoningTokens, result.Usage.OutputTokens)
		require.Equal(t, reasoningTokens, result.Usage.ThinkingTokens)
		require.Equal(t, "[DONE]", events[18].Data)
		require.Equal(t, 1, strings.Count(rec.Body.String(), "aGVsbG8="))
		require.Equal(t, gjson.Get(events[0].Data, "response.id").String(), gjson.Get(events[17].Data, "response.id").String())
		require.Equal(t, gjson.Get(events[0].Data, "response.created_at").Int(), gjson.Get(events[17].Data, "response.created_at").Int())
	})

	t.Run("tokenizer failure preserves completed stream with zero reasoning increment", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
		writer.reasoningTokenCounter = func(string, string) (int, error) {
			return 0, errors.New("tokenizer unavailable")
		}
		c.Request = req.WithContext(WithOpenAIResponsesImageProgressWriter(req.Context(), writer))
		require.NoError(t, writer.EmitReasoning("生成图片中"))

		result := &OpenAIImageResult{
			Model: "gpt-image-2",
			Images: []OpenAIImageArtifact{{
				B64JSON: "aGVsbG8=",
			}},
			Usage: OpenAIUsage{
				OutputTokens:   11,
				ThinkingTokens: 3,
			},
		}

		require.NoError(t, WriteOpenAIImageResponsesEgress(c, &OpenAIImageTask{Stream: true}, result))

		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		require.GreaterOrEqual(t, len(events), 2)
		require.Equal(t, "response.completed", events[len(events)-2].Name)
		require.Equal(t, "[DONE]", events[len(events)-1].Data)
		require.Equal(t, int64(11), gjson.Get(events[len(events)-2].Data, "response.usage.output_tokens").Int())
		require.Equal(t, int64(3), gjson.Get(events[len(events)-2].Data, "response.usage.output_tokens_details.reasoning_tokens").Int())
		require.Equal(t, 11, result.Usage.OutputTokens)
		require.Equal(t, 3, result.Usage.ThinkingTokens)
		require.NotEmpty(t, c.Errors)
		require.ErrorContains(t, c.Errors.Last(), "tokenizer unavailable")
	})

	t.Run("rejects remote-url-only artifacts for streaming task", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)

		task := &OpenAIImageTask{Stream: true}
		result := &OpenAIImageResult{
			Images: []OpenAIImageArtifact{{
				URL: "ftp://example.com/image.png",
			}},
		}

		err := WriteOpenAIImageResponsesEgress(c, task, result)
		require.ErrorContains(t, err, "base64")
		require.Empty(t, rec.Body.String())
	})

	t.Run("rejects nil inputs", func(t *testing.T) {
		result := &OpenAIImageResult{Images: []OpenAIImageArtifact{{B64JSON: "aGVsbG8="}}}
		err := WriteOpenAIImageResponsesEgress(nil, &OpenAIImageTask{}, result)
		require.ErrorContains(t, err, "context")

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)

		err = WriteOpenAIImageResponsesEgress(c, nil, result)
		require.ErrorContains(t, err, "task")

		err = WriteOpenAIImageResponsesEgress(c, &OpenAIImageTask{}, nil)
		require.ErrorContains(t, err, "result")
	})
}
