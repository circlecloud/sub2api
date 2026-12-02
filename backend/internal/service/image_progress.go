package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"time"
)

type imageProgressReporter struct {
	writer                   *OpenAIResponsesImageProgressWriter
	progressOnly             bool
	waitingResultSent        bool
	inputUploadCompletedSent bool
	currentStageStartedAt    time.Time
	currentStageText         string
	referenceUploadStartedAt time.Time
	emittedStages            map[string]struct{}
}

func newImageProgressReporter(ctx context.Context) *imageProgressReporter {
	return &imageProgressReporter{writer: OpenAIResponsesImageProgressWriterFromContext(ctx)}
}

func (p *imageProgressReporter) Enabled() bool {
	return p != nil && p.writer != nil
}

func (p *imageProgressReporter) AppendRouteMetadata(metadata map[string]any) {
	if !p.Enabled() {
		return
	}
	p.writer.AppendRouteMetadata(metadata)
}

func (p *imageProgressReporter) emit(message string) error {
	return p.emitDelta(message, true)
}

func (p *imageProgressReporter) emitDelta(message string, closePart bool) error {
	if !p.Enabled() {
		return nil
	}
	if p.progressOnly {
		return p.writer.EmitImageProgressDelta(sanitizeFireFlyProgressMessage(message), closePart)
	}
	return p.writer.EmitReasoningDelta(sanitizeFireFlyProgressMessage(message), closePart)
}

func sanitizeFireFlyProgressMessage(message string) string {
	return strings.NewReplacer("FireFly", "上游", "firefly", "上游").Replace(message)
}

func (p *imageProgressReporter) startStage(message string) error {
	return p.startStageAt(message, time.Time{})
}

func (p *imageProgressReporter) startStageAt(message string, at time.Time) error {
	if !p.Enabled() {
		return nil
	}
	message = strings.TrimSpace(message)
	if _, emitted := p.emittedStages[message]; emitted {
		return nil
	}
	if at.IsZero() {
		if err := p.completeCurrentStage(); err != nil {
			return err
		}
	} else if err := p.completeCurrentStageAt(at); err != nil {
		return err
	}
	if p.emittedStages == nil {
		p.emittedStages = make(map[string]struct{})
	}
	p.emittedStages[message] = struct{}{}
	p.currentStageText = message
	if at.IsZero() {
		at = time.Now()
	}
	p.currentStageStartedAt = at
	return p.emitDelta(message, false)
}

func (p *imageProgressReporter) completeCurrentStage() error {
	return p.completeCurrentStageAt(time.Now())
}

func (p *imageProgressReporter) completeCurrentStageAt(at time.Time) error {
	if !p.Enabled() || p.currentStageStartedAt.IsZero() {
		return nil
	}
	duration := at.Sub(p.currentStageStartedAt)
	if duration < 0 {
		duration = 0
	}
	p.currentStageStartedAt = time.Time{}
	p.currentStageText = ""
	return p.emitDelta(fmt.Sprintf(" 耗时: %dms", duration.Milliseconds()), true)
}

// StageRetryFailed closes the current stage with a safe failure reason and
// allows the same stage to be emitted again on the next attempt.
func (p *imageProgressReporter) StageRetryFailed(waitingForResult bool, err error) error {
	return p.stageRetryFailedAt(waitingForResult, err, time.Now())
}

func (p *imageProgressReporter) stageRetryFailedAt(waitingForResult bool, err error, at time.Time) error {
	if !p.Enabled() || err == nil || strings.TrimSpace(p.currentStageText) == "" {
		return nil
	}
	duration := time.Duration(0)
	if !p.currentStageStartedAt.IsZero() {
		duration = at.Sub(p.currentStageStartedAt)
		if duration < 0 {
			duration = 0
		}
	}
	message := fmt.Sprintf(" 失败：%s 耗时: %dms", imageProgressSafeErrorReason(err), duration.Milliseconds())
	if err := p.emitDelta(message, true); err != nil {
		return err
	}
	delete(p.emittedStages, p.currentStageText)
	p.currentStageText = ""
	p.currentStageStartedAt = time.Time{}
	if waitingForResult {
		p.waitingResultSent = false
	}
	return nil
}

func (p *imageProgressReporter) AcquiringSession() error {
	return p.startStage("正在获取匿名会话…")
}

func (p *imageProgressReporter) ProcessingTextReferences() error {
	return p.startStage("处理文本参考文件中...")
}

func (p *imageProgressReporter) BuildingRequest() error {
	return p.startStage("构建生成请求…")
}

func (p *imageProgressReporter) SubmittingTask() error {
	return p.startStage("正在提交生成任务…")
}

// traceGeneration observes transport boundaries without assuming that a fake
// HTTPUpstream implements httptrace. Call finish immediately after Do returns.
// Only these callbacks may write during Do; finish fences even late callbacks
// from the upstream's hard-header-timeout wrapper before the caller resumes.
func (p *imageProgressReporter) traceGeneration(req *http.Request, excelTiming ...*excelImageAttemptTiming) (*http.Request, func() error, error) {
	if len(excelTiming) > 0 && excelTiming[0] != nil {
		return p.traceExcelGeneration(req, excelTiming[0])
	}
	if p.Enabled() {
		delete(p.emittedStages, "正在请求上游…")
		delete(p.emittedStages, "正在等待响应…")
		delete(p.emittedStages, "正在读取响应…")
	}
	if err := p.startStage("正在请求上游…"); err != nil {
		return req, nil, err
	}
	if !p.Enabled() {
		return req, func() error { return nil }, nil
	}
	p.currentStageStartedAt = time.Time{} // Connection setup is not body upload.
	if !p.progressOnly {
		if err := p.writer.EnsureImageGenerationStarted(); err != nil {
			return req, nil, err
		}
	}
	var mu sync.Mutex
	var finished, uploading, observedHeaders bool
	var progressErr error
	trace := &httptrace.ClientTrace{
		GetConn: func(string) {
			at := time.Now()
			mu.Lock()
			defer mu.Unlock()
			if !finished && progressErr == nil && observedHeaders && !uploading {
				// A reconnect ends the previous wait, not the next upload.
				progressErr = p.completeCurrentStageAt(at)
			}
		},
		WroteHeaders: func() {
			at := time.Now()
			mu.Lock()
			defer mu.Unlock()
			if finished || progressErr != nil {
				return
			}
			if observedHeaders {
				// A transport retry has its own upload/wait stages. Never let
				// stage deduplication merge a new upload into the previous wait.
				if uploading {
					p.currentStageStartedAt = time.Time{}
					progressErr = p.emitDelta("（上传完成时间不可用）", true)
				} else {
					progressErr = p.completeCurrentStageAt(at)
				}
				if progressErr != nil {
					return
				}
				delete(p.emittedStages, "正在请求上游…")
				progressErr = p.startStage("正在请求上游…")
			}
			observedHeaders, uploading = true, true
			p.currentStageStartedAt = at
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			at := time.Now()
			mu.Lock()
			defer mu.Unlock()
			if finished || progressErr != nil || !uploading {
				return
			}
			uploading = false
			if info.Err != nil {
				// The failed write is an observed end, not successful submission.
				progressErr = p.stageRetryFailedAt(false, info.Err, at)
				return
			}
			progressErr = p.completeCurrentStageAt(at)
			if progressErr == nil {
				delete(p.emittedStages, "正在等待响应…")
				progressErr = p.startStage("正在等待响应…")
				p.currentStageStartedAt = at
			}
		},
	}
	finish := func() error {
		at := time.Now()
		mu.Lock()
		defer mu.Unlock()
		finished = true
		if progressErr != nil {
			return progressErr
		}
		if !observedHeaders || uploading {
			// No observed upload end: never substitute the Do return timestamp.
			p.currentStageText = ""
			p.currentStageStartedAt = time.Time{}
			return p.emitDelta("（传输计时不可用）", true)
		}
		return p.completeCurrentStageAt(at)
	}
	return req.WithContext(httptrace.WithClientTrace(req.Context(), trace)), finish, nil
}

// imageProgressBody counts only time spent inside the underlying Read calls,
// excluding JSON parsing, image decoding, previews, and other local CPU work.
type imageProgressBody struct {
	io.ReadCloser
	duration time.Duration
}

func (r *imageProgressBody) Read(b []byte) (int, error) {
	start := time.Now()
	n, err := r.ReadCloser.Read(b)
	r.duration += time.Since(start)
	return n, err
}

func (p *imageProgressReporter) finishReading(body *imageProgressBody) error {
	if !p.Enabled() {
		return nil
	}
	at := time.Now()
	p.currentStageStartedAt = at.Add(-body.duration)
	return p.completeCurrentStageAt(at)
}

func (p *imageProgressReporter) WaitingResult() error {
	if p == nil || p.waitingResultSent {
		return nil
	}
	if err := p.startStage("正在等待生成结果…"); err != nil {
		return err
	}
	if p.Enabled() && !p.progressOnly {
		if err := p.writer.EnsureImageGenerationStarted(); err != nil {
			return err
		}
	}
	p.waitingResultSent = true
	return nil
}

func (p *imageProgressReporter) ReusingReferenceBlobs() error {
	return p.startStage("复用已上传的参考图")
}

func (p *imageProgressReporter) ProxySwitching(current, total int) error {
	return p.emit(fmt.Sprintf("正在切换代理 IP，第 %d/%d 次重试", current, total))
}

func (p *imageProgressReporter) DownloadingInput(label string) error {
	return p.startStage(fmt.Sprintf("正在下载 %s", strings.TrimSpace(label)))
}

func (p *imageProgressReporter) ConvertingInputToWebP(label string) error {
	return p.startStage(fmt.Sprintf("正在将 %s 转换为 WebP", strings.TrimSpace(label)))
}

func (p *imageProgressReporter) UploadingInput(label string) error {
	if p.Enabled() && p.referenceUploadStartedAt.IsZero() {
		p.referenceUploadStartedAt = time.Now()
	}
	return p.startStage(fmt.Sprintf("正在上传 %s", strings.TrimSpace(label)))
}

func (p *imageProgressReporter) InputUploadCompleted() error {
	if !p.Enabled() || p.inputUploadCompletedSent {
		return nil
	}
	if err := p.completeCurrentStage(); err != nil {
		return err
	}
	duration := time.Duration(0)
	if !p.referenceUploadStartedAt.IsZero() {
		duration = time.Since(p.referenceUploadStartedAt)
		if duration < 0 {
			duration = 0
		}
	}
	p.referenceUploadStartedAt = time.Time{}
	p.inputUploadCompletedSent = true
	if err := p.emitDelta("参考图上传完成", false); err != nil {
		return err
	}
	return p.emitDelta(fmt.Sprintf(" 耗时: %dms", duration.Milliseconds()), true)
}

func (p *imageProgressReporter) DownloadingResult(index int) error {
	return p.startStage(fmt.Sprintf("下载第 %d 张结果图", index))
}

func (p *imageProgressReporter) Completed() error {
	return p.completeCurrentStage()
}

func (p *imageProgressReporter) StageFailed(waitingForResult bool, err error) error {
	if !p.Enabled() || err == nil {
		return nil
	}
	duration := time.Duration(0)
	if !p.currentStageStartedAt.IsZero() {
		duration = time.Since(p.currentStageStartedAt)
		if duration < 0 {
			duration = 0
		}
	}
	p.currentStageStartedAt = time.Time{}
	return p.emitDelta(imageProgressFailureSummary(waitingForResult, err, duration), true)
}

func imageProgressFailureSummary(waitingForResult bool, err error, duration time.Duration) string {
	durationSuffix := fmt.Sprintf(" 耗时: %dms", duration.Milliseconds())
	if waitingForResult && fireFlyProgressErrorIsPollTimeout(err) {
		return " 等待超时" + durationSuffix
	}
	return fmt.Sprintf(" 失败：%s%s", imageProgressSafeErrorReason(err), durationSuffix)
}

func imageProgressSafeErrorReason(err error) string {
	if err == nil {
		return "未知错误"
	}
	if errors.Is(err, errFireFlyIMSTokenResponseMissingAccessToken) {
		return fireFlyIMSTokenMissingAccessTokenClientMessage
	}
	if isFireFlyReferenceUploadTimeoutError(err) {
		return "请求超时"
	}
	if errors.Is(err, context.Canceled) {
		return "请求已取消"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "请求超时"
	}
	var fireflyErr *FireFlyImageUpstreamError
	if errors.As(err, &fireflyErr) && fireflyErr != nil {
		return fireFlyImageProgressSafeUpstreamReason(fireflyErr)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "网络请求超时"
	}
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, "429") || strings.Contains(lower, "too many requests") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "rate_limit"):
		return "上游限流 429"
	case fireFlyProgressErrorIsPollTimeout(err):
		return "等待超时"
	case strings.Contains(lower, "unauthorized") || strings.Contains(lower, "forbidden"):
		return "上游鉴权失败"
	case strings.Contains(lower, "context deadline exceeded"):
		return "请求超时"
	case strings.Contains(lower, "context canceled"):
		return "请求已取消"
	default:
		return "上游请求失败"
	}
}

func fireFlyProgressErrorIsPollTimeout(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "poll result timed out") || strings.Contains(lower, "poll timed out") || strings.Contains(lower, "等待超时")
}
