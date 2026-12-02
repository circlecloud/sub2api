package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type fireFlyHookHTTPUpstream struct {
	base     HTTPUpstream
	beforeDo func(req *http.Request, proxyURL string)
}

type fireFlyRebindFailureExecutor struct {
	upstream  *httpUpstreamRecorder
	proxyURL  string
	requests  atomic.Int64
	rebindErr error
}

type countingProxyPoolAssignmentCache struct {
	*adminAccountProxyPoolCache
	acquireCalls atomic.Int64
}

func (e *fireFlyRebindFailureExecutor) Do(req *http.Request) (*http.Response, error) {
	e.requests.Add(1)
	return e.upstream.Do(req, e.proxyURL, 0, 0)
}

func (e *fireFlyRebindFailureExecutor) CloseIdleConnections() {}

func (e *fireFlyRebindFailureExecutor) RebindProxy(proxyURL string) error {
	if e.requests.Load() > 0 && e.rebindErr != nil {
		return e.rebindErr
	}
	e.proxyURL = strings.TrimSpace(proxyURL)
	return nil
}

type fireFlyFailingGinWriter struct {
	gin.ResponseWriter
}

func (w *fireFlyFailingGinWriter) Write([]byte) (int, error) {
	return 0, errors.New("firefly test write failed")
}

func (w *fireFlyFailingGinWriter) WriteString(string) (int, error) {
	return 0, errors.New("firefly test write failed")
}

func (u *fireFlyHookHTTPUpstream) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	if u.beforeDo != nil {
		u.beforeDo(req, proxyURL)
	}
	return u.base.Do(req, proxyURL, accountID, accountConcurrency)
}

func (u *fireFlyHookHTTPUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	if u.beforeDo != nil {
		u.beforeDo(req, proxyURL)
	}
	return u.base.DoWithTLS(req, proxyURL, accountID, accountConcurrency, profile)
}

func TestFireFlyAttemptTimingUsesSessionAndSubmissionSuccess(t *testing.T) {
	timing := newFireFlyAttemptTiming(time.Now().Add(-20*time.Millisecond), true)
	ctx := withFireFlyAttemptTiming(context.Background(), timing)

	markFireFlyAttemptSessionSuccess(ctx)
	markFireFlyAttemptSubmissionAccepted(ctx)
	markFireFlyAttemptStreamEvent(ctx, []byte(`{"type":"response.output_item.added"}`))
	require.Nil(t, timing.tracker)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.test/result", nil)
	require.NoError(t, err)
	req = beginFireFlyHTTPRequest(req)
	resp := wrapFireFlyAttemptResponseBody(req.Context(), &http.Response{Body: io.NopCloser(strings.NewReader(`{"result":true}`))})
	_, err = io.ReadAll(resp.Body)
	require.NoError(t, err)
	result := &OpenAIImageResult{}
	applyFireFlyAttemptTimingToImageResult(result, timing)
	require.NotNil(t, result.FirstByteMs)
	require.Nil(t, result.FirstTokenMs)
	require.Nil(t, result.StreamFirstEventMs)
}

func TestFireFlyAttemptTimingFinalRequestOwnership(t *testing.T) {
	timing := newFireFlyAttemptTiming(time.Now().Add(-time.Hour), true)
	ctx := withFireFlyAttemptTiming(context.Background(), timing)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.test/image", nil)
	require.NoError(t, err)
	first := beginFireFlyHTTPRequest(req)
	firstTracker := timing.tracker
	second := beginFireFlyHTTPRequest(req)
	require.NotSame(t, firstTracker, timing.tracker)
	resp := wrapFireFlyAttemptResponseBody(second.Context(), &http.Response{Body: io.NopCloser(strings.NewReader("image"))})
	_, err = io.ReadAll(resp.Body)
	require.NoError(t, err)
	finalTracker := timing.tracker
	finishFireFlyAttemptTiming(ctx)
	_ = beginFireFlyHTTPRequest(first)
	require.Same(t, finalTracker, timing.tracker)
	result := &OpenAIImageResult{}
	applyFireFlyAttemptTimingToImageResult(result, timing)
	require.Equal(t, finalTracker.Duration(), result.Duration)
	require.Nil(t, result.FirstTokenMs)
	for _, data := range []string{"", "[DONE]", ": ping", `{"type":"response.created"}`} {
		require.False(t, fireFlyMeaningfulSSEData([]byte(data)))
	}
	// Preserve the original image predicate rather than generic business E.
	require.True(t, fireFlyMeaningfulSSEData([]byte(`{"type":"response.completed"}`)))
}

func TestFireFlyAttemptTimingResetIsolatesRetries(t *testing.T) {
	timing := newFireFlyAttemptTiming(time.Now().Add(-20*time.Millisecond), false)
	ctx := withFireFlyAttemptTiming(context.Background(), timing)
	markFireFlyAttemptSessionSuccess(ctx)
	markFireFlyAttemptSubmissionAccepted(ctx)
	resetFireFlyAttemptTiming(ctx)
	require.Nil(t, timing.tracker)
	require.Less(t, time.Since(timing.startedAt), 20*time.Millisecond)
	markFireFlyAttemptSessionSuccess(ctx)
	result := &OpenAIImageResult{}
	applyFireFlyAttemptTimingToImageResult(result, timing)
	require.Nil(t, result.FirstByteMs)
	require.Nil(t, result.FirstTokenMs)
	require.Nil(t, result.StreamFirstEventMs)
}

func TestFireFlyImageArtifactCapturesDownloadedDimensions(t *testing.T) {
	data := testPNGBytes(t, 321, 123)
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"image/png"}},
		Body:       io.NopCloser(bytes.NewReader(data)),
	}}
	artifact, ok, err := fireFlyImageArtifactFromPresignedURL(
		context.Background(),
		NewFireFlyImageClient(upstream),
		testFireFlyImageAccount(),
		"https://cdn.example.test/result.png",
		&OpenAIImageTask{ResponseFormat: "b64_json"},
		nil,
	)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 321, artifact.Width)
	require.Equal(t, 123, artifact.Height)
}

func TestValidateFireFlyImageRequestSupportedAllowsTextFileReferences(t *testing.T) {
	for _, tc := range []struct {
		name        string
		contentType string
		fileName    string
		content     string
	}{
		{name: "plain text", contentType: "text/plain", fileName: "spec.txt", content: "spec"},
		{name: "json", contentType: "application/json", fileName: "spec.json", content: `{"title":"spec"}`},
		{name: "html", contentType: "text/html", fileName: "spec.html", content: "<html><body>spec</body></html>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateFireFlyImageRequestSupported(&OpenAIImagesRequest{
				Model:  "gpt-image-2",
				Prompt: "draw from spec",
				referenceInputs: []openAIReferenceInput{{
					FieldName: "file",
					Value:     "data:" + tc.contentType + ";base64," + base64.StdEncoding.EncodeToString([]byte(tc.content)),
					FileName:  tc.fileName,
				}},
			})

			require.NoError(t, err)
		})
	}
}

func TestValidateFireFlyImageRequestSupportedRejectsPreuploadImageReferences(t *testing.T) {
	err := validateFireFlyImageRequestSupported(&OpenAIImagesRequest{
		Model:           "gpt-image-2",
		Prompt:          "edit",
		referenceInputs: []openAIReferenceInput{{FieldName: "image", RefID: "imgref_123"}},
	})
	require.ErrorContains(t, err, "does not support pre-upload image references")
}

func TestValidateFireFlyImageRequestSupportedRejectsNonTextFileReferences(t *testing.T) {
	err := validateFireFlyImageRequestSupported(&OpenAIImagesRequest{
		Model:  "gpt-image-2",
		Prompt: "draw from binary spec",
		referenceInputs: []openAIReferenceInput{{
			FieldName: "file",
			Upload: &OpenAIImagesUpload{
				FieldName:   "file",
				FileName:    "spec.pdf",
				ContentType: "application/pdf",
				Data:        []byte("%PDF-binary"),
			},
		}},
	})

	require.ErrorContains(t, err, "text file references")
}

func TestCollectFireFlyNativeReferenceInputsDeduplicatesResponsesImageURLs(t *testing.T) {
	imageURLs := []string{
		"https://example.com/source-1.jpg",
		"https://example.com/source-2.jpg",
		"https://example.com/source-3.jpg",
	}
	referenceInputs := make([]openAIReferenceInput, 0, len(imageURLs))
	for _, imageURL := range imageURLs {
		referenceInputs = append(referenceInputs, openAIReferenceInput{FieldName: "image", Value: imageURL})
	}

	refs := collectFireFlyNativeReferenceInputs(&OpenAIImagesRequest{
		InputImageURLs:  imageURLs,
		referenceInputs: referenceInputs,
	})

	require.Len(t, refs, len(imageURLs))
	for i, imageURL := range imageURLs {
		require.Equal(t, imageURL, refs[i].URL)
	}
}

func TestForwardOpenAIImageToFireFlyInputSizeCapture(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	for _, size := range []string{"", "auto", "1024x1024"} {
		for _, knownOutput := range []bool{false, true} {
			t.Run(fmt.Sprintf("input=%s/knownOutput=%v", size, knownOutput), func(t *testing.T) {
				artifact := "image-without-dimensions"
				if knownOutput {
					var encoded bytes.Buffer
					require.NoError(t, png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 48, 32))))
					artifact = encoded.String()
				}
				upstream := &httpUpstreamRecorder{responses: []*http.Response{
					fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
					fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/size"}}}`),
					fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/image.png"}]}`),
					fireFlyImageHTTPResponse(http.StatusOK, artifact),
				}}
				svc := testFireFlyImageService(upstream, "https://firefly-native.test")
				account := testFireFlyImageAccount()
				svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, testFireFlyAnonymousDevice())
				result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, &OpenAIImageTask{
					Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw a cat",
					Endpoint: openAIImagesGenerationsEndpoint, ResponseFormat: "b64_json", N: 1,
					Size: "1024x1024", originalSize: &size,
				}, "")
				require.NoError(t, err)
				require.Equal(t, size, result.ImageInputSize)
				require.True(t, result.imageInputSizeCaptured)
				require.Equal(t, 1, result.ImageCount)
				if knownOutput {
					require.Equal(t, []string{"48x32"}, result.ImageOutputSizes)
				} else {
					require.Empty(t, result.ImageOutputSizes)
				}
			})
		}
	}
}

func TestForwardOpenAIImageToFireFly(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	t.Run("responses stream emits progress before upstream mint", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/progress"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/progress.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `progress-image`),
		}}
		device := testFireFlyAnonymousDevice()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		repo := svc.settingService.settingRepo.(*fireFlyTestSettingRepo)
		repo.setValue(SettingKeyFireFlyPollAttempts, "2")
		account := testFireFlyImageAccount()
		account.Name = "firefly-progress-account"
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
		ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
		c.Request = req.WithContext(ctx)

		result, err := svc.ForwardOpenAIImageToFireFly(ctx, account, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a firefly progress cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
			Stream:         true,
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.True(t, writer.HasSemanticOutput())
		require.NotEmpty(t, upstream.requests)
		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		require.GreaterOrEqual(t, len(events), 4)
		require.Equal(t, "response.created", events[0].Name)
		require.Equal(t, "gpt-image-2", gjson.Get(events[0].Data, "response.model").String())
		metadata := gjson.Get(events[0].Data, "response.metadata")
		require.Equal(t, string(OpenAIImageProtocolFireFly), metadata.Get("route").String())
		require.Equal(t, "firefly-progress-account", metadata.Get("account").String())
		require.Equal(t, account.ID, metadata.Get("account_id").Int())
		require.Equal(t, "/v2/3p-images/generate-async", metadata.Get("upstream").String())
		for _, event := range events {
			if strings.Contains(event.Name, "reasoning_summary") || event.Name == "response.output_item.done" {
				require.NotContains(t, event.Data, "FireFly")
				require.NotContains(t, event.Data, "firefly")
			}
		}
		require.Equal(t, "response.output_item.added", events[1].Name)
		require.Equal(t, "reasoning", gjson.Get(events[1].Data, "item.type").String())
		require.Equal(t, "response.reasoning_summary_part.added", events[2].Name)
		require.Equal(t, "response.reasoning_summary_text.delta", events[3].Name)
		require.Equal(t, "正在获取匿名会话…", gjson.Get(events[3].Data, "delta").String())
		body := rec.Body.String()
		requireSSEProgressOrder(t, body,
			"正在获取匿名会话…",
			"耗时: ",
			"正在提交生成任务…",
			"耗时: ",
			"正在等待生成结果…",
			"耗时: ",
			"下载第 1 张结果图",
			"耗时: ",
		)
		require.NotContains(t, body, "上一阶段")
	})

	t.Run("responses stream token rate limit emits safe reasoning progress", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":"rate_limited","error_description":"IMS token endpoint quota exceeded"}`)}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
		ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

		result, err := svc.ForwardOpenAIImageToFireFly(c.Request.Context(), account, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a rate limited cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
			Stream:         true,
		}, "")

		require.Nil(t, result)
		require.Error(t, err)
		body := rec.Body.String()
		requireSSEProgressOrder(t, body, "正在获取匿名会话…", " 失败：上游限流 429", "IMS token endpoint quota exceeded")
		require.NotContains(t, body, "event: error")
		require.NotContains(t, body, "response.error")
		require.NotContains(t, body, "Authorization")
		require.NotContains(t, body, "ims-token")
	})

	t.Run("responses stream submit rate limit emits upstream message", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on submit"}}`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
		ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

		result, err := svc.ForwardOpenAIImageToFireFly(c.Request.Context(), account, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a submit rate limited cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
			Stream:         true,
		}, "")

		require.Nil(t, result)
		require.Error(t, err)
		body := rec.Body.String()
		requireSSEProgressOrder(t, body, "正在提交生成任务…", " 失败：上游限流 429")
		require.NotContains(t, body, "rate limited on submit")
		require.NotContains(t, body, "event: error")
		require.NotContains(t, body, "response.error")
		require.NotContains(t, body, "Authorization")
		require.NotContains(t, body, "ims-token")
	})

	t.Run("responses stream submit rate limit extracts nested error list message", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"errors":[{"code":"rate_limit_exceeded","message":"submit quota exceeded"}],"statusUrl":"https://firefly.example.test/jobs/1"}`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
		ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

		result, err := svc.ForwardOpenAIImageToFireFly(c.Request.Context(), account, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a nested submit rate limited cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
			Stream:         true,
		}, "")

		require.Nil(t, result)
		require.Error(t, err)
		body := rec.Body.String()
		requireSSEProgressOrder(t, body, "正在提交生成任务…", " 失败：上游请求失败")
		require.NotContains(t, body, "submit quota exceeded")
		require.NotContains(t, body, "https://firefly.example.test")
		require.NotContains(t, body, "event: error")
		require.NotContains(t, body, "response.error")
		require.NotContains(t, body, "Authorization")
		require.NotContains(t, body, "ims-token")
	})

	t.Run("responses stream poll timeout emits safe reasoning progress once", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/timeout"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"running"}`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
		ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

		result, err := svc.ForwardOpenAIImageToFireFly(c.Request.Context(), account, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a slow cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
			Stream:         true,
		}, "")

		require.Nil(t, result)
		require.Error(t, err)
		body := rec.Body.String()
		waitingResultCount := 0
		for _, event := range parseOpenAIImageTestSSEEvents(body) {
			if event.Name != "response.reasoning_summary_text.delta" || gjson.Get(event.Data, "delta").String() != "正在等待生成结果…" {
				continue
			}
			requireOpenAIImageReasoningDeltaOfficialFields(t, event)
			waitingResultCount++
		}
		require.Equal(t, 1, waitingResultCount)
		require.Contains(t, body, "正在等待生成结果…")
		require.Contains(t, body, "等待超时 耗时: ")
		require.NotContains(t, body, "event: error")
		require.NotContains(t, body, "response.error")
	})

	t.Run("responses stream poll body error emits safe reasoning progress", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/rate-limit"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"failed","error":{"code":"rate_limit_exceeded","message":"Too many requests while polling"}}`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
		ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

		result, err := svc.ForwardOpenAIImageToFireFly(c.Request.Context(), account, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a poll rate limited cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
			Stream:         true,
		}, "")

		require.Nil(t, result)
		require.Error(t, err)
		body := rec.Body.String()
		requireSSEProgressOrder(t, body, "正在等待生成结果…", " 失败：上游限流 429")
		require.True(t, strings.Contains(body, "rate_limit_exceeded") || strings.Contains(body, "Too many requests"), "expected safe upstream poll error details in SSE body:\n%s", body)
		require.NotContains(t, body, "event: error")
		require.NotContains(t, body, "response.error")
		require.NotContains(t, body, `"error":{"code"`)
		require.NotContains(t, body, "Authorization")
		require.NotContains(t, body, "ims-token")
	})

	t.Run("responses stream device acquire failure emits safe duration progress", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		t.Cleanup(setFireFlyBFPDeviceMinterForTest(func(ctx context.Context, usesRemaining int, proxyURL string, _ *FireFlySettings) (*FireFlyAnonymousDevice, error) {
			return nil, fmt.Errorf("Authorization Bearer secret-token ARP arp-secret FP fp-secret ForterID forter-secret proxy http://user:pass@127.0.0.1:8080 body {secret}")
		}))

		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(&httpUpstreamRecorder{}, "https://firefly-native.test")
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
		ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

		result, err := svc.ForwardOpenAIImageToFireFly(c.Request.Context(), account, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a device acquire failure cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
			Stream:         true,
		}, "")

		require.Nil(t, result)
		require.Error(t, err)
		body := rec.Body.String()
		require.Contains(t, body, "失败：上游请求失败 耗时: ")
		require.Contains(t, body, "\n")
		require.NotContains(t, body, "（耗时")
		require.NotContains(t, body, "FireFly 获取设备 ID 失败")
		require.NotContains(t, body, "获取授权 Token")
		require.NotContains(t, body, "event: error")
		require.NotContains(t, body, "response.error")
		require.NotContains(t, body, "Authorization")
		require.NotContains(t, body, "Bearer")
		require.NotContains(t, body, "secret-token")
		require.NotContains(t, body, "arp-secret")
		require.NotContains(t, body, "fp-secret")
		require.NotContains(t, body, "forter-secret")
		require.NotContains(t, body, "http://user:pass@127.0.0.1:8080")
		require.NotContains(t, body, "{secret}")
	})

	t.Run("responses stream cached reference blobs are reused for the new session", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		png := testFireFlyPNGBytes(t)
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/session-bound"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/session-bound.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `session-bound-image`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		writer := NewOpenAIResponsesImageProgressWriter(c, "imagen-4")
		ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
		task := &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "imagen-4",
			Prompt:         "reuse uploaded reference blob",
			Endpoint:       openAIImagesEditsEndpoint,
			InputImageURLs: []string{"data:image/png;base64," + base64.StdEncoding.EncodeToString(png)},
			ResponseFormat: "b64_json",
			N:              1,
			Stream:         true,
			fireFlyReferenceBlobs: []FireFlyReferenceBlob{{
				ID:    "blob-session-bound",
				Usage: "subject",
			}},
		}
		task.fireFlyReferenceBlobsKey = fireFlyReferenceBlobsCacheKey(collectFireFlyNativeReferenceInputs(task.ToImagesRequest()))

		result, err := svc.ForwardOpenAIImageToFireFly(c.Request.Context(), account, task, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Len(t, result.Images, 1)
		require.Equal(t, "c2Vzc2lvbi1ib3VuZC1pbWFnZQ==", result.Images[0].B64JSON)
		body := rec.Body.String()
		requireSSEProgressOrder(t, body,
			"复用已上传的参考图",
			"正在提交生成任务…",
			"正在等待生成结果…",
			"下载第 1 张结果图",
		)
		require.NotContains(t, body, "正在上传")
		require.Len(t, upstream.requests, 5)
		require.Equal(t, "/v2/3p-images/generate-async", upstream.requests[1].URL.Path)
		require.Equal(t, "blob-session-bound", gjson.GetBytes(upstream.bodies[1], "referenceBlobs.0.id").String())
		require.Equal(t, "https://poll.example.test/result/session-bound", upstream.requests[2].URL.String())
		require.Equal(t, "https://cdn.example.test/session-bound.jpg", upstream.requests[3].URL.String())
		require.Equal(t, "/v1/feature-auth-profile", upstream.requests[4].URL.Path)
		require.Equal(t, []FireFlyReferenceBlob{{ID: "blob-session-bound", Usage: "subject"}}, task.fireFlyReferenceBlobs)
		require.Len(t, task.fireFlyReferenceBytes, 1)
		require.Equal(t, png, task.fireFlyReferenceBytes[0].Data)
	})

	t.Run("responses stream reference upload completed duration starts before first upload", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		baseUpstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-delayed","mediaType":"image/png"}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/delayed-upload"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/delayed-upload.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `delayed-upload-image`),
		}}
		upstream := &delayedFireFlyUploadUpstream{httpUpstreamRecorder: baseUpstream, delay: 50 * time.Millisecond}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		writer := NewOpenAIResponsesImageProgressWriter(c, "imagen-4")
		ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
		encoded := base64.StdEncoding.EncodeToString(testFireFlyPNGBytes(t))
		task, err := ParseOpenAIResponsesImageTask([]byte(`{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"input_image","image_url":"` + encoded + `"},{"type":"input_text","text":"upload reference with timing"}]}]}`))
		require.NoError(t, err)
		require.Equal(t, "data:image/png;base64,"+encoded, task.InputImageURLs[0])
		task.ResponseFormat = "b64_json"
		task.Stream = true

		result, err := svc.ForwardOpenAIImageToFireFly(c.Request.Context(), account, task, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		requireSSEProgressDurationAfterAtLeast(t, rec.Body.String(), "参考图上传完成", 40*time.Millisecond)
	})

	t.Run("reference upload retries timeout attempts per image", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		baseUpstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-after-retry","mediaType":"image/png"}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/upload-retry"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/upload-retry.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `upload-retry-image`),
		}}
		upstream := &retryingFireFlyUploadUpstream{httpUpstreamRecorder: baseUpstream, failUploads: 3}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		writer := NewOpenAIResponsesImageProgressWriter(c, "imagen-4")
		ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

		result, err := svc.ForwardOpenAIImageToFireFly(ctx, account, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "imagen-4",
			Prompt:         "upload reference with retry",
			Endpoint:       openAIImagesEditsEndpoint,
			InputImageURLs: []string{"data:image/png;base64," + base64.StdEncoding.EncodeToString(testFireFlyPNGBytes(t))},
			ResponseFormat: "b64_json",
			N:              1,
			Stream:         true,
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, 4, upstream.uploadCalls)
		retryMessages := make([]string, 0, 3)
		for _, event := range parseOpenAIImageTestSSEEvents(rec.Body.String()) {
			if event.Name != "response.reasoning_summary_text.delta" {
				continue
			}
			delta := gjson.Get(event.Data, "delta").String()
			if !strings.Contains(delta, "参考图上传超时，正在重试") {
				continue
			}
			requireOpenAIImageReasoningDeltaOfficialFields(t, event)
			retryMessages = append(retryMessages, delta)
		}
		require.Equal(t, []string{
			"第 1 张参考图上传超时，正在重试第 2/4 次",
			"第 1 张参考图上传超时，正在重试第 3/4 次",
			"第 1 张参考图上传超时，正在重试第 4/4 次",
		}, retryMessages)
		requireSSEProgressOrder(t, rec.Body.String(), retryMessages...)
	})

	t.Run("submit timeout stops after single attempt when outcome is unknown", func(t *testing.T) {
		baseUpstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
		}}
		upstream := &retryingFireFlySubmitUpstream{httpUpstreamRecorder: baseUpstream, failSubmits: 1}
		device := testFireFlyAnonymousDevice()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		account := testFireFlyImageAccount()
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.Nil(t, result)
		require.Error(t, err)
		require.Equal(t, 1, upstream.submitCalls)

		routedErr := svc.mapOpenAIImageByRouteUpstreamError(context.Background(), nil, account, OpenAIImageProtocolFireFly, "gpt-image-2", err)
		var failoverErr *UpstreamFailoverError
		require.False(t, errors.As(routedErr, &failoverErr), "an unknown submit outcome must not fail over and risk a duplicate generation")
		var unknownErr *fireFlyImageSubmitOutcomeUnknownError
		require.ErrorAs(t, routedErr, &unknownErr)
		require.ErrorIs(t, routedErr, context.DeadlineExceeded)
	})

	t.Run("submit and poll requests use bounded timeout", func(t *testing.T) {
		baseUpstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/bounded"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/bounded.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `bounded-image`),
		}}
		upstream := &fireFlySubmitPollDeadlineUpstream{httpUpstreamRecorder: baseUpstream}
		device := testFireFlyAnonymousDevice()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		account := testFireFlyImageAccount()
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Len(t, upstream.submitTimeouts, 1)
		require.Len(t, upstream.pollTimeouts, 1)
		require.Equal(t, 2*time.Minute, upstream.submitTimeouts[0])
		require.Equal(t, 30*time.Second, upstream.pollTimeouts[0])
		require.Len(t, upstream.submitDeadlineDurations, 1)
		require.Len(t, upstream.pollDeadlineDurations, 1)
		require.Greater(t, upstream.submitDeadlineDurations[0], 119*time.Second)
		require.LessOrEqual(t, upstream.submitDeadlineDurations[0], 2*time.Minute)
		require.Greater(t, upstream.pollDeadlineDurations[0], 29*time.Second)
		require.LessOrEqual(t, upstream.pollDeadlineDurations[0], 30*time.Second)
	})

	t.Run("poll retries once before consuming next poll attempt", func(t *testing.T) {
		baseUpstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/poll-retry"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/poll-retry.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `poll-retry-image`),
		}}
		upstream := &retryingFireFlyPollUpstream{httpUpstreamRecorder: baseUpstream, failPolls: 2}
		device := testFireFlyAnonymousDevice()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		repo := svc.settingService.settingRepo.(*fireFlyTestSettingRepo)
		repo.setValue(SettingKeyFireFlyPollAttempts, "2")
		account := testFireFlyImageAccount()
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, 3, upstream.pollCalls)
	})

	t.Run("override status link header drives poll url", func(t *testing.T) {
		submitResp := fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://firefly-wrong999999.adobe.io/jobs/result/wrong-id"}}}`)
		submitResp.Header.Set("x-override-status-link", "https://bks-real.adobe.io/v2/jobs/result/abc?host=firefly-real.adobe.io%2F")
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			submitResp,
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/override.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `override-image`),
			fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
		}}
		device := testFireFlyAnonymousDevice()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		account := testFireFlyImageAccount()
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Len(t, upstream.requests, 5)
		require.Equal(t, "https://bks-real.adobe.io/v2/jobs/result/abc?host=firefly-real.adobe.io%2F", upstream.requests[2].URL.String())
		require.Equal(t, "/v1/feature-auth-profile", upstream.requests[4].URL.Path)
	})

	t.Run("override status link falls back to body links result href", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"resultUrl":"https://firefly-wrong999999.adobe.io/jobs/result/wrong-id","links":{"result":{"href":"https://bks-body.adobe.io/v2/jobs/result/body-id?host=firefly-body.adobe.io%2F"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/body-fallback.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `body-fallback-image`),
			fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
		}}
		device := testFireFlyAnonymousDevice()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		account := testFireFlyImageAccount()
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Len(t, upstream.requests, 5)
		require.Equal(t, "https://bks-body.adobe.io/v2/jobs/result/body-id?host=firefly-body.adobe.io%2F", upstream.requests[2].URL.String())
		require.Equal(t, "/v1/feature-auth-profile", upstream.requests[4].URL.Path)
	})

	t.Run("generation uses native anonymous mint submit poll download flow", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/1"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/generated-a.jpg"},{"presignedUrl":"https://cdn.example.test/generated-b.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `generated-a`),
			fireFlyImageHTTPResponse(http.StatusOK, `generated-b`),
		}}
		device := testFireFlyAnonymousDevice()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		account := testFireFlyImageAccount()
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)
		compression := 77

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, &OpenAIImageTask{
			Downstream:        OpenAIImageProtocolImages,
			Model:             "gpt-image-2",
			Prompt:            "draw a cat",
			Endpoint:          openAIImagesGenerationsEndpoint,
			Size:              "1024x1024",
			N:                 2,
			ResponseFormat:    "b64_json",
			Quality:           "high",
			Background:        "transparent",
			OutputFormat:      "jpeg",
			OutputCompression: &compression,
			Style:             "vivid",
			InputFidelity:     "high",
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Len(t, result.Images, 2)
		require.Equal(t, "Z2VuZXJhdGVkLWE=", result.Images[0].B64JSON)
		require.Equal(t, "Z2VuZXJhdGVkLWI=", result.Images[1].B64JSON)
		require.Equal(t, OpenAIImageProtocolFireFly, result.UpstreamProtocol)
		require.Equal(t, defaultFireFlyGeneratePath, result.UpstreamEndpoint)
		require.Equal(t, "gpt-image-2", result.UpstreamModel)
		require.Equal(t, "gpt-image-2", result.Model)
		require.Equal(t, 2, result.ImageCount)
		require.Len(t, upstream.requests, 6)
		require.Equal(t, defaultFireFlyIMSTokenURL, upstream.requests[0].URL.String())
		require.Equal(t, "/v2/3p-images/generate-async", upstream.requests[1].URL.Path)
		require.Equal(t, "https://poll.example.test/result/1", upstream.requests[2].URL.String())
		require.Equal(t, "https://cdn.example.test/generated-a.jpg", upstream.requests[3].URL.String())
		require.Equal(t, "https://cdn.example.test/generated-b.jpg", upstream.requests[4].URL.String())
		require.Equal(t, "/v1/feature-auth-profile", upstream.requests[5].URL.Path)
		for _, req := range upstream.requests {
			require.NotContains(t, req.URL.Path, "/v1/images/generations")
			require.NotContains(t, req.URL.Path, "/v1/images/edits")
		}
		form, err := url.ParseQuery(string(upstream.bodies[0]))
		require.NoError(t, err)
		require.Equal(t, device.FP, form.Get("fingerprint_request_id"))
		require.Equal(t, "Bearer ims-token", upstream.requests[1].Header.Get("Authorization"))
		require.Equal(t, device.ARP, upstream.requests[1].Header.Get("X-Arp-Session-Id"))
		expectedNonce := fmt.Sprintf("%x", sha256.Sum256([]byte(device.ForterID+"-draw a cat")))
		require.Equal(t, expectedNonce, upstream.requests[1].Header.Get("X-Nonce"))
		body := upstream.bodies[1]
		require.Equal(t, "draw a cat", gjson.GetBytes(body, "prompt").String())
		require.Equal(t, int64(1024), gjson.GetBytes(body, "size.width").Int())
		require.Equal(t, int64(1024), gjson.GetBytes(body, "size.height").Int())
		require.Equal(t, int64(2), gjson.GetBytes(body, "n").Int())
		require.Equal(t, int64(190654), gjson.GetBytes(body, "seeds.0").Int())
		require.Equal(t, int64(190655), gjson.GetBytes(body, "seeds.1").Int())
		require.Equal(t, "text2image", gjson.GetBytes(body, "generationMetadata.module").String())
		require.Equal(t, "ff-image-editor", gjson.GetBytes(body, "generationMetadata.submodule").String())
		require.Equal(t, int64(3), gjson.GetBytes(body, "generationSettings.detailLevel").Int())
		require.Equal(t, "gpt-image", gjson.GetBytes(body, "modelId").String())
		require.Equal(t, "2", gjson.GetBytes(body, "modelVersion").String())
		require.Equal(t, "high", gjson.GetBytes(body, "modelSpecificPayload.quality").String())
		require.Equal(t, "transparent", gjson.GetBytes(body, "modelSpecificPayload.background").String())
		require.Equal(t, "jpeg", gjson.GetBytes(body, "modelSpecificPayload.output_format").String())
		require.False(t, gjson.GetBytes(body, "modelSpecificPayload.output_compression").Exists())
		require.False(t, gjson.GetBytes(body, "modelSpecificPayload.style").Exists())
		require.False(t, gjson.GetBytes(body, "modelSpecificPayload.input_fidelity").Exists())
		require.False(t, gjson.GetBytes(body, "referenceBlobs").Exists())
		require.Equal(t, 1, device.UsesRemaining, "quota sync failed open, so legacy release consumed one anonymous use")
	})

	t.Run("resolves proxy pool member", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/pool"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/generated-pool.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `generated-pool`),
		}}
		resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
			{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		}})
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.proxyResolver = resolver
		account := testFireFlyImageAccount()
		account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount}
		account.ProxyID = &account.Proxy.ID

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Empty(t, resolver.Telemetry().Logs(42, 1), "successful submit should not record proxy-pool cooldown/failure")
		require.Equal(t, []string{
			"http://pool-firefly.example:8080",
			"http://pool-firefly.example:8080",
			"http://pool-firefly.example:8080",
			"",
			"http://pool-firefly.example:8080",
		}, upstream.proxyURLs)
		stored, err := svc.fireFlyAnonymousPool.AcquireWithProxyURL(account, &FireFlySettings{DeviceTTLSeconds: 45}, "http://pool-firefly.example:8080")
		require.NoError(t, err)
		require.Equal(t, "http://pool-firefly.example:8080", stored.ProxyURL)
	})

	t.Run("custom model mapping resolves upstream model and version", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/custom"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/custom.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `custom-image`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)
		repo := svc.settingService.settingRepo.(*fireFlyTestSettingRepo)
		repo.setValue(SettingKeyFireFlyModelMappings, `[{"model_id":"custom-down","upstream_model_id":"custom-upstream","upstream_model_version":"v9"}]`)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolImages,
			Model:          "custom-down",
			Prompt:         "draw a custom cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			Size:           "1024x1024",
			N:              1,
			ResponseFormat: "b64_json",
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, "custom-down", result.UpstreamModel)
		require.Len(t, upstream.requests, 5)
		require.Equal(t, "/v1/feature-auth-profile", upstream.requests[4].URL.Path)
		body := upstream.bodies[1]
		require.Equal(t, "custom-upstream", gjson.GetBytes(body, "modelId").String())
		require.Equal(t, "v9", gjson.GetBytes(body, "modelVersion").String())
	})

	t.Run("mint token 5xx preserves upstream details and keeps single-use anonymous device reusable", func(t *testing.T) {
		const responseBody = `{"error_code":"runtime_error","message":"token endpoint failed"}`
		tokenFailure := fireFlyImageHTTPResponse(http.StatusInternalServerError, responseBody)
		tokenFailure.Header.Set("X-Request-Id", "ims-request-500")
		tokenFailure.Header.Set("Retry-After", "7")
		upstream := &httpUpstreamRecorder{resp: tokenFailure}
		device := testFireFlyAnonymousDevice()
		device.UsesRemaining = 1
		account := testFireFlyImageAccount()
		account.Credentials[fireFlyAnonymousCredentialCountKey] = 1
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.Nil(t, result)
		require.Error(t, err)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusInternalServerError, failoverErr.StatusCode)
		require.Equal(t, responseBody, string(failoverErr.ResponseBody))
		require.Equal(t, "ims-request-500", failoverErr.ResponseHeaders.Get("X-Request-Id"))
		require.Equal(t, "7", failoverErr.ResponseHeaders.Get("Retry-After"))
		var fireflyErr *FireFlyImageUpstreamError
		require.ErrorAs(t, err, &fireflyErr)
		require.Same(t, fireflyErr, failoverErr.Cause)
		require.Equal(t, http.StatusInternalServerError, fireflyErr.StatusCode)
		require.Equal(t, "runtime_error", fireflyErr.Code)
		require.Equal(t, "token endpoint failed", fireflyErr.Message)
		require.NotNil(t, fireflyErr.Cause)
		require.Equal(t, http.StatusInternalServerError, fireflyErr.Cause.StatusCode)
		require.Equal(t, "token endpoint failed", fireflyErr.Cause.Message)
		require.Len(t, upstream.requests, 1)
		require.Equal(t, 1, device.UsesRemaining)
		reused, acquireErr := svc.fireFlyAnonymousPool.Acquire(account, &FireFlySettings{DeviceTTLSeconds: 45})
		require.NoError(t, acquireErr)
		require.Same(t, device, reused, "token failures happen before submit and must not consume the anonymous device")
		require.Equal(t, 1, reused.UsesRemaining)
	})

	t.Run("statusless session acquire failures remain bad gateway", func(t *testing.T) {
		for _, acquireErr := range []error{
			errors.New("dial tcp: connection refused"),
			fmt.Errorf("resolve firefly proxy: %w", ErrNoProxyPoolMembersAvailable),
		} {
			err := openAIImageFireFlySessionAcquireFailoverError(acquireErr)
			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr)
			require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
			require.Empty(t, failoverErr.ResponseHeaders)
			var cause *OpenAIImagesUpstreamError
			require.ErrorAs(t, err, &cause)
			require.Equal(t, http.StatusBadGateway, cause.StatusCode)
			require.Equal(t, "firefly_session_acquire_failed", cause.Code)
			require.Equal(t, acquireErr.Error(), cause.Message)
		}
	})

	t.Run("text file references are appended to prompt without uploading reference blobs", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/text-file"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/text-file.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `text-file-image`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)
		fileData := "line one\nline two"

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw from spec",
			Endpoint:   openAIImagesGenerationsEndpoint,
			referenceInputs: []openAIReferenceInput{{
				FieldName: "file",
				Value:     "data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte(fileData)),
				FileName:  "spec.txt",
			}},
			ResponseFormat: "b64_json",
			N:              1,
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, 1, result.ImageCount)
		require.Equal(t, 0, result.ImageInputCount)
		require.Equal(t, 1, result.FileInputCount)
		require.Len(t, upstream.requests, 5)
		require.Equal(t, "/v2/3p-images/generate-async", upstream.requests[1].URL.Path)
		require.Equal(t, "/v1/feature-auth-profile", upstream.requests[4].URL.Path)
		prompt := gjson.GetBytes(upstream.bodies[1], "prompt").String()
		require.Equal(t, "draw from spec\n\n附加文件 spec.txt\nline one\nline two", prompt)
		require.False(t, gjson.GetBytes(upstream.bodies[1], "referenceBlobs").Exists())
	})

	t.Run("remote text file uses session browser executor and cookie jar", func(t *testing.T) {
		const remoteTextURL = "https://files.example.test/references/spec.txt"
		const redirectedTextURL = "https://files.example.test/references/final.txt"
		var submitBody []byte
		executor := newFireFlyRecordingExecutor(t, func(req *http.Request) (*http.Response, error) {
			switch {
			case req.URL.Hostname() == "adobeid-na1.services.adobe.com" && req.URL.Path == "/ims/check/v6/token":
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				form, err := url.ParseQuery(string(body))
				require.NoError(t, err)
				if form.Get("fingerprint_request_id") == "" {
					require.Empty(t, req.URL.Query().Get("jslVersion"))
					return fireFlyBFPTestResponse(req, http.StatusBadRequest, `{"error":"invalid_credentials"}`, "ims_preflight=ready; Domain=adobeid-na1.services.adobe.com; Path=/; Secure"), nil
				}
				require.Equal(t, "v2-v0.54.0-3-g58cfcb7", req.URL.Query().Get("jslVersion"))
				require.Contains(t, req.Header.Get("Cookie"), "ims_preflight=ready")
				return fireFlyBFPTestResponse(req, http.StatusOK, `{"access_token":"ims-browser","guestId":"guest-browser","expires_in":3600}`), nil
			case req.URL.String() == remoteTextURL:
				require.Equal(t, "browser_session=same-jar", req.Header.Get("Cookie"))
				resp := fireFlyBFPTestResponse(req, http.StatusFound, "redirect")
				resp.Header.Set("Location", "final.txt")
				return resp, nil
			case req.URL.String() == redirectedTextURL:
				require.Equal(t, "browser_session=same-jar", req.Header.Get("Cookie"))
				resp := fireFlyBFPTestResponse(req, http.StatusOK, "remote line one\nremote line two")
				resp.Header.Set("Content-Type", "text/plain; charset=utf-8")
				return resp, nil
			case req.URL.Path == "/v2/3p-images/generate-async":
				var err error
				submitBody, err = io.ReadAll(req.Body)
				require.NoError(t, err)
				return fireFlyBFPTestResponse(req, http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/browser-text"}}}`), nil
			case req.URL.String() == "https://poll.example.test/result/browser-text":
				return fireFlyBFPTestResponse(req, http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/browser-text.jpg"}]}`), nil
			case req.URL.String() == "https://cdn.example.test/browser-text.jpg":
				return fireFlyBFPTestResponse(req, http.StatusOK, "browser-text-image"), nil
			case req.URL.Path == "/v1/feature-auth-profile":
				return fireFlyBFPTestResponse(req, http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)), nil
			default:
				t.Fatalf("unexpected FireFly browser request: %s", req.URL.String())
				return nil, nil
			}
		})
		executor.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		remoteURL, err := url.Parse(remoteTextURL)
		require.NoError(t, err)
		executor.CookieJar().SetCookies(remoteURL, []*http.Cookie{{Name: "browser_session", Value: "same-jar", Path: "/", Secure: true}})

		upstream := &httpUpstreamRecorder{err: errors.New("shared HTTP upstream must not handle browser-session requests")}
		account := testFireFlyImageAccount()
		device := testFireFlyAnonymousDevice()
		device.browserExecutor = executor
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw from remote spec",
			Endpoint:   openAIImagesGenerationsEndpoint,
			referenceInputs: []openAIReferenceInput{{
				FieldName: "file",
				Value:     remoteTextURL,
				FileName:  "spec.txt",
			}},
			ResponseFormat: "b64_json",
			N:              1,
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Empty(t, upstream.requests)
		require.Len(t, executor.requests, 8)
		require.Equal(t, "draw from remote spec\n\n附加文件 spec.txt\nremote line one\nremote line two", gjson.GetBytes(submitBody, "prompt").String())
	})

	t.Run("text file references over old 64KB limit rely on prompt limit", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)
		oversizedPromptText := strings.Repeat("a", 64*1024+1)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw from oversized spec",
			Endpoint:   openAIImagesGenerationsEndpoint,
			referenceInputs: []openAIReferenceInput{{
				FieldName: "file",
				Value:     "data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte(oversizedPromptText)),
				FileName:  "large.txt",
			}},
			ResponseFormat: "b64_json",
			N:              1,
		}, "")

		require.Nil(t, result)
		require.ErrorContains(t, err, "prompt exceeds")
		require.NotContains(t, err.Error(), "64KB")
		require.Len(t, upstream.requests, 1)
	})

	t.Run("prompt over 32000 after text files is rejected before submit", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     strings.Repeat("猫", fireFlyPromptMaxCharacters-10),
			Endpoint:   openAIImagesGenerationsEndpoint,
			referenceInputs: []openAIReferenceInput{{
				FieldName: "file",
				Upload: &OpenAIImagesUpload{
					FieldName:   "file",
					FileName:    "spec.txt",
					ContentType: "text/plain",
					Data:        []byte("this pushes prompt over the local limit"),
				},
			}},
			ResponseFormat: "b64_json",
			N:              1,
		}, "")

		require.Nil(t, result)
		require.ErrorContains(t, err, "FireFly image prompt exceeds")
		require.NotContains(t, err.Error(), "String should have at most")
		require.Len(t, upstream.requests, 1)
	})

	t.Run("json file references are appended to prompt", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/json-file"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/json-file.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `json-file-image`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw from JSON",
			Endpoint:   openAIImagesGenerationsEndpoint,
			referenceInputs: []openAIReferenceInput{{
				FieldName: "file",
				Upload: &OpenAIImagesUpload{
					FieldName:   "file",
					FileName:    "config.json",
					ContentType: "application/json",
					Data:        []byte(`{"style":"watercolor"}`),
				},
			}},
			ResponseFormat: "b64_json",
			N:              1,
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		prompt := gjson.GetBytes(upstream.bodies[1], "prompt").String()
		require.Equal(t, "draw from JSON\n\n附加文件 config.json\n{\"style\":\"watercolor\"}", prompt)
		require.Equal(t, 1, result.FileInputCount)
	})

	t.Run("reference upload failure keeps single-use anonymous device reusable", func(t *testing.T) {
		png := testFireFlyPNGBytes(t)
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusInternalServerError, `{"error_code":"runtime_error","message":"upload failed before submit"}`),
			fireFlyImageHTTPResponse(http.StatusInternalServerError, `{"error_code":"runtime_error","message":"upload failed before submit"}`),
			fireFlyImageHTTPResponse(http.StatusInternalServerError, `{"error_code":"runtime_error","message":"upload failed before submit"}`),
			fireFlyImageHTTPResponse(http.StatusInternalServerError, `{"error_code":"runtime_error","message":"upload failed before submit"}`),
		}}
		device := testFireFlyAnonymousDevice()
		device.UsesRemaining = 1
		account := testFireFlyImageAccount()
		account.Credentials[fireFlyAnonymousCredentialCountKey] = 1
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, &OpenAIImageTask{
			Downstream: OpenAIImageProtocolImages,
			Model:      "imagen-4",
			Prompt:     "use reference before submit",
			Endpoint:   openAIImagesEditsEndpoint,
			InputImageURLs: []string{
				"data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
			},
			Uploads:        []OpenAIImagesUpload{{FieldName: "image", FileName: "upload.png", ContentType: "image/png", Data: png}},
			ResponseFormat: "b64_json",
			N:              1,
		}, "")

		require.Nil(t, result)
		require.Error(t, err)
		require.Len(t, upstream.requests, 1+fireFlyReferenceUploadMaxAttempts)
		for _, request := range upstream.requests[1:] {
			require.Equal(t, "/v2/storage/image", request.URL.Path)
		}
		require.Equal(t, 1, device.UsesRemaining, "reference upload failures happen before submit and must not consume the anonymous session")
		reused, acquireErr := svc.fireFlyAnonymousPool.Acquire(account, &FireFlySettings{DeviceTTLSeconds: 45})
		require.NoError(t, acquireErr)
		require.Same(t, device, reused, "the same single-use device must remain reusable after a pre-submit upload failure")
		require.Equal(t, 1, reused.UsesRemaining)
	})

	t.Run("blank prompt build failure after token mint keeps single-use anonymous device reusable", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`)}
		device := testFireFlyAnonymousDevice()
		device.UsesRemaining = 1
		account := testFireFlyImageAccount()
		account.Credentials[fireFlyAnonymousCredentialCountKey] = 1
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolImages,
			Model:          "gpt-image-2",
			Prompt:         "   ",
			Endpoint:       openAIImagesGenerationsEndpoint,
			Size:           "1024x1024",
			N:              1,
			ResponseFormat: "b64_json",
		}, "")

		require.Nil(t, result)
		require.ErrorContains(t, err, "prompt is required")
		require.Len(t, upstream.requests, 1)
		require.Equal(t, 1, device.UsesRemaining, "request build failures after token mint happen before submit and must not consume the anonymous session")
		reused, acquireErr := svc.fireFlyAnonymousPool.Acquire(account, &FireFlySettings{DeviceTTLSeconds: 45})
		require.NoError(t, acquireErr)
		require.Same(t, device, reused, "the same single-use device must remain reusable after a pre-submit request build failure")
		require.Equal(t, 1, reused.UsesRemaining)
	})

	t.Run("submit success followed by poll failure consumes single-use anonymous device", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/fails"}}}`),
			fireFlyImageHTTPResponse(http.StatusInternalServerError, `{"error_code":"runtime_error","message":"poll failed after submit"}`),
		}}
		device := testFireFlyAnonymousDevice()
		device.UsesRemaining = 1
		account := testFireFlyImageAccount()
		account.Credentials[fireFlyAnonymousCredentialCountKey] = 1
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.Nil(t, result)
		require.Error(t, err)
		require.Len(t, upstream.requests, 3)
		require.Equal(t, "https://poll.example.test/result/fails", upstream.requests[2].URL.String())
		require.Zero(t, device.UsesRemaining, "a confirmed submit must consume the single legacy use even when polling fails")
		stats := svc.fireFlyAnonymousPool.Stats(time.Now())
		require.Zero(t, stats.ReadySessions)
		require.Zero(t, stats.ReadyDevices)
	})

	t.Run("submit success followed by poll invalid credential error discards multi-use anonymous device without resubmitting", func(t *testing.T) {
		cases := []struct {
			name   string
			status int
			body   string
		}{
			{
				name:   "unauthorized",
				status: http.StatusUnauthorized,
				body:   `{"error":{"message":"unauthorized"}}`,
			},
			{
				name:   "invalid usage",
				status: http.StatusForbidden,
				body:   `{"error":{"code":"invalid_usage","message":"invalid_usage"}}`,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				responses := []*http.Response{
					fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-a","expires_in":3600}`),
					fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/discard-a"}}}`),
					fireFlyImageHTTPResponse(tc.status, tc.body),
					fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-unexpected-extra-route","expires_in":3600}`),
				}
				device := testFireFlyAnonymousDevice()
				device.UsesRemaining = 2
				account := testFireFlyImageAccount()
				account.Credentials[fireFlyAnonymousCredentialCountKey] = 2
				pool := testFireFlyAnonymousPool(account.ID, device)
				upstream := &httpUpstreamRecorder{responses: responses}
				svc := testFireFlyImageService(upstream, "https://firefly-native.test")
				svc.fireFlyAnonymousPool = pool

				result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

				require.Nil(t, result)
				require.Error(t, err)
				require.Len(t, upstream.requests, 3, "a poll failure after accepted submit must not submit a duplicate generation")
				require.Equal(t, "https://poll.example.test/result/discard-a", upstream.requests[2].URL.String())
				require.Len(t, upstream.responses, 1, "the unused token response proves no second route submission was attempted")
				stats := pool.Stats(time.Now())
				require.Zero(t, stats.ReadySessions, "invalid credential poll errors must not return an unusable session to the pool")
				require.Zero(t, stats.ReadyDevices, "invalid credential poll errors must discard the multi-use device")
				key := fireFlyAnonymousAccountPoolKey(account.ID)
				require.Empty(t, pool.sessions[key])
				require.Empty(t, pool.accounts[key])
			})
		}
	})

	t.Run("submit success followed by download failure consumes single-use anonymous device", func(t *testing.T) {
		responses := []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/download-fails"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/broken.jpg"}]}`),
		}
		for i := 0; i < fireFlyDownloadArtifactMaxRounds*2; i++ {
			responses = append(responses, fireFlyImageHTTPResponse(http.StatusBadGateway, `{"message":"download failed after submit"}`))
		}
		upstream := &httpUpstreamRecorder{responses: responses}
		device := testFireFlyAnonymousDevice()
		device.UsesRemaining = 1
		account := testFireFlyImageAccount()
		account.Credentials[fireFlyAnonymousCredentialCountKey] = 1
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.Nil(t, result)
		require.Error(t, err)
		const downloadRequestStart = 3
		expectedRequestCount := downloadRequestStart + fireFlyDownloadArtifactMaxRounds*2
		require.Len(t, upstream.requests, expectedRequestCount)
		for i := downloadRequestStart; i < expectedRequestCount; i++ {
			require.Equal(t, "https://cdn.example.test/broken.jpg", upstream.requests[i].URL.String())
			wantProxyURL := ""
			if (i-downloadRequestStart)%2 == 1 {
				wantProxyURL = account.Proxy.URL()
			}
			require.Equal(t, wantProxyURL, upstream.proxyURLs[i])
		}
		require.Zero(t, device.UsesRemaining, "a confirmed submit must consume the single legacy use even when result download fails")
		stats := svc.fireFlyAnonymousPool.Stats(time.Now())
		require.Zero(t, stats.ReadySessions)
		require.Zero(t, stats.ReadyDevices)
	})

	t.Run("download artifact retries transient failure before returning image", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/download-retry"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/retry.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusBadGateway, `{"message":"temporary artifact failure"}`),
			fireFlyImageHTTPResponse(http.StatusOK, `retry-image`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		account.ProxyID = nil
		account.Proxy = nil
		proxyRepo := &proxyResolverMemberRepoStub{err: errors.New("proxy pool must not be consulted for direct FireFly account")}
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.proxyResolver = NewProxyResolver(proxyRepo)
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Len(t, result.Images, 1)
		require.Equal(t, "cmV0cnktaW1hZ2U=", result.Images[0].B64JSON)
		require.Len(t, upstream.requests, 6)
		require.Equal(t, "https://cdn.example.test/retry.jpg", upstream.requests[3].URL.String())
		require.Equal(t, "https://cdn.example.test/retry.jpg", upstream.requests[4].URL.String())
		require.Equal(t, "/v1/feature-auth-profile", upstream.requests[5].URL.Path)
		require.Zero(t, proxyRepo.listCalls)
		requireFireFlyProxyURLs(t, upstream.proxyURLs, "")
	})

	t.Run("download artifact does not retry non retryable client error", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/download-403"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/forbidden.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusForbidden, `{"message":"artifact forbidden"}`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.Nil(t, result)
		require.Error(t, err)
		require.Len(t, upstream.requests, 4)
		require.Equal(t, "https://cdn.example.test/forbidden.jpg", upstream.requests[3].URL.String())
		require.Empty(t, upstream.proxyURLs[3])
	})

	t.Run("download artifact stops when proxy returns non retryable client error", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/proxy-403"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/proxy-forbidden.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusBadGateway, `{"message":"temporary session proxy failure"}`),
			fireFlyImageHTTPResponse(http.StatusForbidden, `{"message":"session proxy forbidden"}`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.Nil(t, result)
		require.Error(t, err)
		require.Len(t, upstream.requests, 5)
		require.Equal(t, "https://cdn.example.test/proxy-forbidden.jpg", upstream.requests[3].URL.String())
		require.Equal(t, "https://cdn.example.test/proxy-forbidden.jpg", upstream.requests[4].URL.String())
		require.Equal(t, []string{"", account.Proxy.URL()}, upstream.proxyURLs[3:5])
	})

	t.Run("edit uploads reference image and submits referenceBlobs", func(t *testing.T) {
		jpeg := testFireFlyJPEGBytes(t)
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			&http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"image/jpeg"}}, Body: io.NopCloser(strings.NewReader(string(jpeg)))},
			fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-1","mediaType":"image/jpeg"}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/2"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/edited.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `edited-bytes`),
		}}
		device := testFireFlyAnonymousDevice()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test/v1")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(testFireFlyImageAccount().ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), testFireFlyImageAccount(), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolImages,
			Model:          "flux-kontext-pro",
			Prompt:         "edit this image",
			Endpoint:       openAIImagesEditsEndpoint,
			InputImageURLs: []string{"https://example.com/source.jpg"},
			Size:           "1024x1024",
			N:              1,
			ResponseFormat: "b64_json",
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Len(t, result.Images, 1)
		require.Equal(t, "ZWRpdGVkLWJ5dGVz", result.Images[0].B64JSON)
		require.Len(t, upstream.requests, 7)
		require.Equal(t, defaultFireFlyIMSTokenURL, upstream.requests[0].URL.String())
		require.Equal(t, "https://example.com/source.jpg", upstream.requests[1].URL.String())
		require.Equal(t, "/v1/v2/storage/image", upstream.requests[2].URL.Path)
		require.Equal(t, "image/jpeg", upstream.requests[2].Header.Get("Content-Type"))
		requireFireFlyJPEGBytes(t, upstream.bodies[1])
		require.Equal(t, "/v1/v2/3p-images/generate-async", upstream.requests[3].URL.Path)
		require.Equal(t, "https://poll.example.test/result/2", upstream.requests[4].URL.String())
		require.Equal(t, "https://cdn.example.test/edited.jpg", upstream.requests[5].URL.String())
		require.Equal(t, "/v1/feature-auth-profile", upstream.requests[6].URL.Path)
		require.Equal(t, "blob-1", gjson.GetBytes(upstream.bodies[2], "referenceBlobs.0.id").String())
		require.Equal(t, "subject", gjson.GetBytes(upstream.bodies[2], "referenceBlobs.0.usage").String())
		require.False(t, gjson.GetBytes(upstream.bodies[2], "referenceBlobs.0.blobId").Exists())
		require.False(t, gjson.GetBytes(upstream.bodies[2], "referenceBlobs.0.mediaType").Exists())
		require.Equal(t, "flux", gjson.GetBytes(upstream.bodies[2], "modelId").String())
		require.Equal(t, "fluxKontextPro", gjson.GetBytes(upstream.bodies[2], "modelVersion").String())
	})

	t.Run("data url and multipart uploads preserve supported reference image formats", func(t *testing.T) {
		pngData := testFireFlyPNGBytes(t)
		jpegUpload := testFireFlyJPEGBytes(t)
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-data","mediaType":"image/png"}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-upload","mediaType":"image/jpeg"}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/3"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/out.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `out-bytes`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, &OpenAIImageTask{
			Downstream: OpenAIImageProtocolImages,
			Model:      "imagen-4",
			Prompt:     "use references",
			Endpoint:   openAIImagesEditsEndpoint,
			InputImageURLs: []string{
				"data:image/png;base64," + base64.StdEncoding.EncodeToString(pngData),
			},
			Uploads:        []OpenAIImagesUpload{{FieldName: "image", FileName: "upload.jpg", ContentType: "image/jpeg", Data: jpegUpload}},
			ResponseFormat: "url",
			N:              1,
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Len(t, result.Images, 1)
		require.Equal(t, "data:image/jpeg;base64,b3V0LWJ5dGVz", result.Images[0].URL)
		require.Len(t, upstream.requests, 7)
		require.Equal(t, "/v2/storage/image", upstream.requests[1].URL.Path)
		require.Equal(t, "image/png", upstream.requests[1].Header.Get("Content-Type"))
		require.Equal(t, pngData, upstream.bodies[1])
		require.Equal(t, "/v2/storage/image", upstream.requests[2].URL.Path)
		require.Equal(t, "image/jpeg", upstream.requests[2].Header.Get("Content-Type"))
		require.Equal(t, jpegUpload, upstream.bodies[2])
		require.Equal(t, "blob-data", gjson.GetBytes(upstream.bodies[3], "referenceBlobs.0.id").String())
		require.Equal(t, "subject", gjson.GetBytes(upstream.bodies[3], "referenceBlobs.0.usage").String())
		require.Equal(t, "blob-upload", gjson.GetBytes(upstream.bodies[3], "referenceBlobs.1.id").String())
		require.Equal(t, "subject", gjson.GetBytes(upstream.bodies[3], "referenceBlobs.1.usage").String())
		require.Equal(t, "imagen", gjson.GetBytes(upstream.bodies[3], "modelId").String())
		require.Equal(t, "4.0-generate-preview", gjson.GetBytes(upstream.bodies[3], "modelVersion").String())
		require.Equal(t, "/v1/feature-auth-profile", upstream.requests[6].URL.Path)
	})

	t.Run("remote reference image 404 reports invalid image url before submit", func(t *testing.T) {
		imageURL := "https://example.com/missing-reference.jpg"
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusNotFound, `{}`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolImages,
			Model:          "imagen-4",
			Prompt:         "use missing reference",
			Endpoint:       openAIImagesEditsEndpoint,
			InputImageURLs: []string{imageURL},
			ResponseFormat: "b64_json",
			N:              1,
		}, "")

		require.Nil(t, result)
		require.Error(t, err)
		var fireflyErr *FireFlyImageUpstreamError
		require.ErrorAs(t, err, &fireflyErr)
		require.Equal(t, http.StatusBadRequest, fireflyErr.StatusCode)
		require.NotNil(t, fireflyErr.Cause)
		require.Equal(t, "invalid_request_error", fireflyErr.Cause.ErrorType)
		require.Equal(t, "invalid_image_url", fireflyErr.Cause.Code)
		require.Equal(t, fmt.Sprintf("Invalid image URL: %s returned status code 404", imageURL), fireflyErr.Cause.Message)
		require.Len(t, upstream.requests, 2, "should stop after token mint and reference download, before FireFly upload/submit")
		require.Equal(t, imageURL, upstream.requests[1].URL.String())
	})

	t.Run("remote jpg URL with gif bytes uploads converted webp reference", func(t *testing.T) {
		gifData := testFireFlyGIFBytes(t, color.RGBA{B: 255, A: 255})
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			&http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"image/jpeg"}}, Body: io.NopCloser(bytes.NewReader(gifData))},
			fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-gif","mediaType":"image/webp"}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/gif"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/out.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `out-bytes`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		writer := NewOpenAIResponsesImageProgressWriter(c, "imagen-4")
		ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

		result, err := svc.ForwardOpenAIImageToFireFly(c.Request.Context(), account, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolImages,
			Model:          "imagen-4",
			Prompt:         "use disguised gif reference",
			Endpoint:       openAIImagesEditsEndpoint,
			InputImageURLs: []string{"https://example.com/source.jpg"},
			ResponseFormat: "b64_json",
			N:              1,
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		events := parseOpenAIImageTestSSEEvents(rec.Body.String())
		foundConversionProgress := false
		for _, event := range events {
			if event.Name != "response.reasoning_summary_text.delta" {
				continue
			}
			delta := gjson.Get(event.Data, "delta").String()
			if strings.Contains(delta, "转换") && strings.Contains(delta, "WebP") {
				foundConversionProgress = true
				requireOpenAIImageReasoningDeltaOfficialFields(t, event)
			}
		}
		require.True(t, foundConversionProgress, "expected a downstream conversion progress message when GIF input is converted")
		require.Len(t, upstream.requests, 7)
		require.Equal(t, "https://example.com/source.jpg", upstream.requests[1].URL.String())
		require.Equal(t, "/v2/storage/image", upstream.requests[2].URL.Path)
		require.Equal(t, "image/webp", upstream.requests[2].Header.Get("Content-Type"))
		require.NotEqual(t, gifData, upstream.bodies[1])
		require.False(t, bytes.HasPrefix(upstream.bodies[1], []byte("GIF89a")))
		require.False(t, bytes.HasPrefix(upstream.bodies[1], []byte("GIF87a")))
		require.True(t, bytes.HasPrefix(upstream.bodies[1], []byte("RIFF")))
		require.Equal(t, []byte("WEBP"), upstream.bodies[1][8:12])
		require.Equal(t, "blob-gif", gjson.GetBytes(upstream.bodies[2], "referenceBlobs.0.id").String())
		require.Equal(t, "/v1/feature-auth-profile", upstream.requests[6].URL.Path)
	})

	t.Run("remote webp reference upload preserves bytes without decoding", func(t *testing.T) {
		webp := []byte("RIFF\x10\x00\x00\x00WEBPVP8 ")
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			&http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"image/webp; charset=binary"}}, Body: io.NopCloser(strings.NewReader(string(webp)))},
			fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-remote","mediaType":"image/webp"}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/remote"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/out.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `out-bytes`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolImages,
			Model:          "imagen-4",
			Prompt:         "use remote reference",
			Endpoint:       openAIImagesEditsEndpoint,
			InputImageURLs: []string{"https://example.com/source.webp"},
			ResponseFormat: "b64_json",
			N:              1,
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Len(t, upstream.requests, 7)
		require.Equal(t, "https://example.com/source.webp", upstream.requests[1].URL.String())
		require.Equal(t, "/v2/storage/image", upstream.requests[2].URL.Path)
		require.Equal(t, "image/webp", upstream.requests[2].Header.Get("Content-Type"))
		require.Equal(t, webp, upstream.bodies[1])
		require.Equal(t, "blob-remote", gjson.GetBytes(upstream.bodies[2], "referenceBlobs.0.id").String())
		require.Equal(t, "/v1/feature-auth-profile", upstream.requests[6].URL.Path)
	})

	t.Run("error response includes message and code and releases device by category", func(t *testing.T) {
		const upstreamMessage = "The generated images appear to be unsafe. Try modifying the prompts or the seeds."
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/unsafe"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"failed","error_code":"upstream_error","message":"`+upstreamMessage+`"}`),
		}}
		device := testFireFlyAnonymousDevice()
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.Nil(t, result)
		require.Error(t, err)
		routedErr := svc.mapOpenAIImageByRouteUpstreamError(context.Background(), nil, account, OpenAIImageProtocolFireFly, "gpt-image-2", err)
		var failoverErr *UpstreamFailoverError
		require.False(t, errors.As(routedErr, &failoverErr))
		var upstreamErr *OpenAIImagesUpstreamError
		require.ErrorAs(t, routedErr, &upstreamErr)
		require.Equal(t, http.StatusBadRequest, upstreamErr.StatusCode)
		require.Equal(t, "invalid_request_error", upstreamErr.ErrorType)
		require.Equal(t, "content_policy_violation", upstreamErr.Code)
		require.Equal(t, upstreamMessage, upstreamErr.Message)
		require.Equal(t, 1, device.UsesRemaining, "accepted generation consumes one anonymous-device use")
	})

	t.Run("transport error redacts proxy username and password", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{err: fmt.Errorf("proxyconnect tcp: proxy http://user:pass@127.0.0.1:8080 refused")}
		device := testFireFlyAnonymousDevice()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(testFireFlyImageAccount().ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), testFireFlyImageAccount(), fireFlyGenerationTask(), "")

		require.Nil(t, result)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "user:pass")
		require.NotContains(t, err.Error(), "user@")
		require.NotContains(t, err.Error(), "user:")
		require.NotContains(t, err.Error(), ":pass")
		require.NotContains(t, err.Error(), "pass@")
		require.NotContains(t, err.Error(), "127.0.0.1:8080")
		require.Contains(t, err.Error(), "[redacted URL]")
	})

	t.Run("mask-only edit is rejected before upstream because FireFly does not support masks", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token"}`)}
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), testFireFlyImageAccount(), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolImages,
			Model:          "gpt-image-2",
			Prompt:         "edit with mask",
			Endpoint:       openAIImagesEditsEndpoint,
			MaskImageURL:   "https://example.com/mask.png",
			ResponseFormat: "b64_json",
			N:              1,
		}, "")

		require.Nil(t, result)
		require.ErrorContains(t, err, "mask")
		require.ErrorContains(t, err, "unsupported")
		require.Nil(t, upstream.lastReq)
	})

	t.Run("reference edit with mask is rejected before upstream because mask semantics would be lost", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token"}`)}
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), testFireFlyImageAccount(), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolImages,
			Model:          "gpt-image-2",
			Prompt:         "edit with reference and mask",
			Endpoint:       openAIImagesEditsEndpoint,
			InputImageURLs: []string{"https://example.com/source.png"},
			MaskUpload:     &OpenAIImagesUpload{FileName: "mask.png", ContentType: "image/png", Data: []byte("mask")},
			ResponseFormat: "b64_json",
			N:              1,
		}, "")

		require.Nil(t, result)
		require.ErrorContains(t, err, "mask")
		require.ErrorContains(t, err, "unsupported")
		require.Nil(t, upstream.lastReq)
	})

	t.Run("auto quality and background are omitted from model specific payload", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/auto"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/auto.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `generated`),
		}}
		account := testFireFlyImageAccount()
		device := testFireFlyAnonymousDevice()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolImages,
			Model:          "gpt-image-2",
			Prompt:         "draw auto",
			Endpoint:       openAIImagesGenerationsEndpoint,
			Quality:        "auto",
			Background:     "auto",
			OutputFormat:   "png",
			ResponseFormat: "b64_json",
			N:              1,
		}, "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.False(t, gjson.GetBytes(upstream.bodies[1], "modelSpecificPayload.quality").Exists())
		require.False(t, gjson.GetBytes(upstream.bodies[1], "modelSpecificPayload.background").Exists())
		require.Equal(t, "png", gjson.GetBytes(upstream.bodies[1], "modelSpecificPayload.output_format").String())
	})

	t.Run("unknown mapped FireFly model falls back to default settings", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/default"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/default.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `generated`),
		}}
		account := testFireFlyImageAccount()
		account.Credentials["model_mapping"] = map[string]any{"gpt-image-2": "unknown-firefly-model"}
		device := testFireFlyAnonymousDevice()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, "gpt-image-2", result.UpstreamModel)
		require.Equal(t, "gpt-image", gjson.GetBytes(upstream.bodies[1], "modelId").String())
		require.Equal(t, "2", gjson.GetBytes(upstream.bodies[1], "modelVersion").String())
	})
}

func TestForwardOpenAIImageToFireFlyRejectsEmptyReferencesWithoutCompactingBlobs(t *testing.T) {
	valid := "data:image/png;base64," + base64.StdEncoding.EncodeToString(testFireFlyPNGBytes(t))
	tests := []struct {
		name        string
		references  []string
		responses   []*http.Response
		emptyIndex  int
		wantUploads int
		wantPrefix  []FireFlyReferenceBlob
	}{
		{
			name:       "empty first reference",
			references: []string{"", valid},
			responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			},
			emptyIndex: 1,
		},
		{
			name:       "empty second HTTP response",
			references: []string{valid, "https://example.com/empty-reference.png"},
			responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-first","mediaType":"image/png"}`),
				{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"image/png"}}, Body: io.NopCloser(strings.NewReader(""))},
			},
			emptyIndex:  2,
			wantUploads: 1,
			wantPrefix:  []FireFlyReferenceBlob{{ID: "blob-first", Usage: "subject"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			upstream := &httpUpstreamRecorder{responses: tt.responses}
			account := testFireFlyImageAccount()
			svc := testFireFlyImageService(upstream, "https://firefly-native.test")
			svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, testFireFlyAnonymousDevice())
			task := &OpenAIImageTask{
				Downstream: OpenAIImageProtocolImages, Model: "imagen-4", Prompt: "reject empty reference",
				Endpoint: openAIImagesEditsEndpoint, InputImageURLs: tt.references, ResponseFormat: "b64_json", N: 1,
			}
			if tt.name == "empty first reference" {
				task.InputImageURLs = nil
				task.referenceInputs = []openAIReferenceInput{{FieldName: "image", Value: ""}, {FieldName: "image", Value: valid}}
			}

			result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, task, "")

			require.Nil(t, result)
			require.ErrorContains(t, err, fmt.Sprintf("firefly reference image %d is empty", tt.emptyIndex))
			require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
				return req.URL.Path == "/v2/storage/image"
			}), tt.wantUploads)
			require.Empty(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
				return req.URL.Path == "/v2/3p-images/generate-async"
			}))
			require.Equal(t, tt.wantPrefix, task.fireFlyReferenceBlobs)
			references := collectFireFlyNativeReferenceInputs(task.ToImagesRequest())
			require.Equal(t, tt.wantPrefix, reusableFireFlyReferenceBlobPrefix(task, references))
			require.Nil(t, reusableFireFlyReferenceBlobs(task, references))
			if tt.wantUploads == 0 {
				require.Empty(t, task.fireFlyReferenceBytes)
			} else {
				require.Len(t, task.fireFlyReferenceBytes, len(tt.references))
				require.NotEmpty(t, task.fireFlyReferenceBytes[0].Data)
				require.Empty(t, task.fireFlyReferenceBytes[1].Data)
			}
			require.Empty(t, upstream.responses)
		})
	}
}

func TestFireFlyReferenceBlobCacheBindsContentAndOrder(t *testing.T) {
	dataURL := func(data string) string {
		return "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(data))
	}
	first, second := dataURL("first-reference"), dataURL("second-reference")
	references := []fireFlyNativeReferenceInput{{URL: first}, {URL: second}}
	blobs := []FireFlyReferenceBlob{{ID: "blob-first", Usage: "subject"}, {ID: "blob-second", Usage: "subject"}}
	task := &OpenAIImageTask{}
	cacheFireFlyReferenceBlobPrefix(task, references, blobs)

	tests := []struct {
		name       string
		references []fireFlyNativeReferenceInput
		want       []FireFlyReferenceBlob
	}{
		{name: "same input", references: references, want: blobs},
		{name: "changed content", references: []fireFlyNativeReferenceInput{{URL: dataURL("changed-reference")}, {URL: second}}},
		{name: "changed order", references: []fireFlyNativeReferenceInput{{URL: second}, {URL: first}}},
		{name: "empty input", references: []fireFlyNativeReferenceInput{{URL: "data:image/png;base64,"}, {URL: second}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, reusableFireFlyReferenceBlobPrefix(task, tt.references))
			require.Equal(t, tt.want, reusableFireFlyReferenceBlobs(task, tt.references))
		})
	}

	cloned := cloneOpenAIImageTask(task)
	require.Equal(t, task.fireFlyReferenceBlobsKey, cloned.fireFlyReferenceBlobsKey)
	require.Equal(t, blobs, reusableFireFlyReferenceBlobs(cloned, references))
	upload := func(data string) []fireFlyNativeReferenceInput {
		return []fireFlyNativeReferenceInput{{Upload: &OpenAIImagesUpload{FieldName: "image", ContentType: "image/png", Data: []byte(data)}}}
	}
	require.NotEqual(t, fireFlyReferenceBlobsCacheKey(upload("a")), fireFlyReferenceBlobsCacheKey(upload("b")))
}

func TestUploadFireFlyReferenceImageWithRetryTimeoutSemantics(t *testing.T) {
	upload := func(ctx context.Context, upstream HTTPUpstream, onRetry func(error, int, int) error) error {
		_, err := uploadFireFlyReferenceImageWithRetry(ctx, NewFireFlyImageClient(upstream), testFireFlyImageAccount(), "ims-token", "arp-test", []byte("reference-image"), "image/png", resolveFireFlyClientSettings(&FireFlySettings{BaseURL: "https://firefly-native.test"}), func(context.Context, time.Duration) error { return nil }, onRetry)
		return err
	}

	t.Run("child timeouts exhaust retries", func(t *testing.T) {
		upstream := &retryingFireFlyUploadUpstream{httpUpstreamRecorder: &httpUpstreamRecorder{}, failUploads: fireFlyReferenceUploadMaxAttempts}
		var retries [][2]int
		err := upload(context.Background(), upstream, func(_ error, next, total int) error {
			retries = append(retries, [2]int{next, total})
			return nil
		})

		var timeoutErr *fireFlyReferenceUploadTimeoutError
		require.ErrorAs(t, err, &timeoutErr)
		require.Equal(t, [][2]int{{2, 4}, {3, 4}, {4, 4}}, retries)
		require.False(t, errors.Is(err, context.DeadlineExceeded))
		require.True(t, proxyPoolNetworkErrorFromError(err))
	})

	for _, tt := range []struct {
		name       string
		newContext func() (context.Context, context.CancelFunc)
		configure  func(*parentEndingFireFlyUploadUpstream, context.CancelFunc)
		wantErr    error
	}{
		{"parent canceled", func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) }, func(upstream *parentEndingFireFlyUploadUpstream, cancel context.CancelFunc) {
			upstream.cancelParent = cancel
		}, context.Canceled},
		{"parent deadline", func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 20*time.Millisecond)
		}, func(upstream *parentEndingFireFlyUploadUpstream, _ context.CancelFunc) { upstream.waitForParent = true }, context.DeadlineExceeded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := tt.newContext()
			defer cancel()
			upstream := &parentEndingFireFlyUploadUpstream{httpUpstreamRecorder: &httpUpstreamRecorder{}}
			tt.configure(upstream, cancel)

			err := upload(ctx, upstream, func(error, int, int) error {
				t.Fatal("parent context error must stop retries")
				return nil
			})

			require.ErrorIs(t, err, tt.wantErr)
			require.Equal(t, 1, upstream.uploadCalls)
			require.False(t, isFireFlyReferenceUploadTimeoutError(err))
		})
	}
}

func TestUploadFireFlyReferenceImageWithRetryHTTPStatusSemantics(t *testing.T) {
	upload := func(upstream HTTPUpstream, onRetry func(error, int, int) error) (*FireFlyUploadImageResponse, error) {
		return uploadFireFlyReferenceImageWithRetry(context.Background(), NewFireFlyImageClient(upstream), testFireFlyImageAccount(), "ims-token", "arp-test", []byte("reference-image"), "image/png", resolveFireFlyClientSettings(&FireFlySettings{BaseURL: "https://firefly-native.test"}), func(context.Context, time.Duration) error { return nil }, onRetry)
	}

	t.Run("service unavailable retries then succeeds", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusServiceUnavailable, `{"error_code":"runtime_error","message":"temporarily unavailable"}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-after-503","mediaType":"image/png"}`),
		}}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		progress := &imageProgressReporter{writer: NewOpenAIResponsesImageProgressWriter(c, "imagen-4")}
		var retries [][2]int

		result, err := upload(upstream, func(retryErr error, next, total int) error {
			retries = append(retries, [2]int{next, total})
			return progress.UploadingInputRetry(1, next, total, retryErr)
		})

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, "blob-after-503", result.ID)
		require.Equal(t, [][2]int{{2, fireFlyReferenceUploadMaxAttempts}}, retries)
		require.Contains(t, rec.Body.String(), "第 1 张参考图上传失败（上游服务异常 503），正在重试第 2/4 次")
		require.Len(t, upstream.requests, 2)
	})

	t.Run("service unavailable exhausts retry limit", func(t *testing.T) {
		responses := make([]*http.Response, fireFlyReferenceUploadMaxAttempts)
		for i := range responses {
			responses[i] = fireFlyImageHTTPResponse(http.StatusServiceUnavailable, `{"error_code":"runtime_error","message":"temporarily unavailable"}`)
		}
		upstream := &httpUpstreamRecorder{responses: responses}
		var retries [][2]int

		result, err := upload(upstream, func(_ error, next, total int) error {
			retries = append(retries, [2]int{next, total})
			return nil
		})

		require.Nil(t, result)
		var upstreamErr *FireFlyImageUpstreamError
		require.ErrorAs(t, err, &upstreamErr)
		require.Equal(t, http.StatusServiceUnavailable, upstreamErr.StatusCode)
		require.Equal(t, [][2]int{{2, 4}, {3, 4}, {4, 4}}, retries)
		require.Len(t, upstream.requests, fireFlyReferenceUploadMaxAttempts)
	})

	t.Run("permanent client error is not retried", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusBadRequest, `{"error_code":"bad_request","message":"invalid image"}`),
		}}

		result, err := upload(upstream, func(error, int, int) error {
			t.Fatal("permanent 4xx upload error must not retry")
			return nil
		})

		require.Nil(t, result)
		var upstreamErr *FireFlyImageUpstreamError
		require.ErrorAs(t, err, &upstreamErr)
		require.Equal(t, http.StatusBadRequest, upstreamErr.StatusCode)
		require.Len(t, upstream.requests, 1)
	})
}

func TestUploadFireFlyReferenceImageWithRetryBackoffSemantics(t *testing.T) {
	upload := func(ctx context.Context, upstream HTTPUpstream, wait fireFlyReferenceUploadWaitFunc) (*FireFlyUploadImageResponse, error) {
		return uploadFireFlyReferenceImageWithRetry(ctx, NewFireFlyImageClient(upstream), testFireFlyImageAccount(), "ims-token", "arp-test", []byte("reference-image"), "image/png", resolveFireFlyClientSettings(&FireFlySettings{BaseURL: "https://firefly-native.test"}), wait, nil)
	}

	t.Run("retry after takes precedence", func(t *testing.T) {
		retryResponse := fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error_code":"rate_limited","message":"retry later"}`)
		retryResponse.Header.Set("Retry-After", "3")
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			retryResponse,
			fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-after-429","mediaType":"image/png"}`),
		}}
		var delays []time.Duration

		result, err := upload(context.Background(), upstream, func(ctx context.Context, delay time.Duration) error {
			require.NoError(t, ctx.Err())
			delays = append(delays, delay)
			return nil
		})

		require.NoError(t, err)
		require.Equal(t, "blob-after-429", result.ID)
		require.Equal(t, []time.Duration{3 * time.Second}, delays)
		require.Len(t, upstream.requests, 2)
	})

	t.Run("fallback uses bounded exponential backoff", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusServiceUnavailable, `{"message":"retry one"}`),
			fireFlyImageHTTPResponse(http.StatusServiceUnavailable, `{"message":"retry two"}`),
			fireFlyImageHTTPResponse(http.StatusServiceUnavailable, `{"message":"retry three"}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-after-backoff","mediaType":"image/png"}`),
		}}
		var delays []time.Duration

		result, err := upload(context.Background(), upstream, func(_ context.Context, delay time.Duration) error {
			delays = append(delays, delay)
			return nil
		})

		require.NoError(t, err)
		require.Equal(t, "blob-after-backoff", result.ID)
		require.Equal(t, []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond}, delays)
		require.Len(t, upstream.requests, fireFlyReferenceUploadMaxAttempts)
	})

	t.Run("parent cancellation interrupts retry after wait", func(t *testing.T) {
		retryResponse := fireFlyImageHTTPResponse(http.StatusServiceUnavailable, `{"message":"retry later"}`)
		retryResponse.Header.Set("Retry-After", "5")
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			retryResponse,
			fireFlyImageHTTPResponse(http.StatusOK, `{"id":"must-not-upload","mediaType":"image/png"}`),
		}}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		waitStarted := make(chan time.Duration, 1)
		type uploadResult struct {
			response *FireFlyUploadImageResponse
			err      error
		}
		resultCh := make(chan uploadResult, 1)

		go func() {
			result, err := upload(ctx, upstream, func(ctx context.Context, delay time.Duration) error {
				waitStarted <- delay
				return waitForFireFlyReferenceUploadRetry(ctx, delay)
			})
			resultCh <- uploadResult{response: result, err: err}
		}()

		select {
		case delay := <-waitStarted:
			require.Equal(t, 5*time.Second, delay)
		case <-time.After(time.Second):
			t.Fatal("retry wait did not start")
		}
		cancel()
		select {
		case result := <-resultCh:
			require.Nil(t, result.response)
			require.ErrorIs(t, result.err, context.Canceled)
		case <-time.After(time.Second):
			t.Fatal("retry wait did not stop after parent cancellation")
		}
		require.Len(t, upstream.requests, 1)
	})
}

func TestFireFlyReferenceUploadRetryableStatusClassification(t *testing.T) {
	for _, status := range []int{http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusServiceUnavailable, 599} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			require.True(t, isFireFlyReferenceUploadRetryableError(&FireFlyImageUpstreamError{StatusCode: status}))
		})
	}
	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, 499, 600} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			require.False(t, isFireFlyReferenceUploadRetryableError(&FireFlyImageUpstreamError{StatusCode: status}))
		})
	}
}

func TestFireFlyReferenceCacheSurvivesAccountFailover(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	const firstAccountID, secondAccountID = int64(701), int64(702)
	tests := []struct {
		name          string
		mode          string
		references    []string
		wantDownloads []int64
		wantUploads   []int64
		wantSubmits   []int64
		wantSubmitIDs [][]string
		wantBlobs     []FireFlyReferenceBlob
	}{
		{
			name: "complete blobs", mode: "complete", references: []string{"https://example.com/reference-full.jpg"},
			wantDownloads: []int64{firstAccountID}, wantUploads: []int64{firstAccountID}, wantSubmits: []int64{firstAccountID, secondAccountID},
			wantSubmitIDs: [][]string{{"blob-full"}, {"blob-full"}}, wantBlobs: []FireFlyReferenceBlob{{ID: "blob-full", Usage: "subject"}},
		},
		{
			name: "downloaded bytes", mode: "bytes", references: []string{"https://example.com/reference-bytes.jpg"},
			wantDownloads: []int64{firstAccountID}, wantUploads: []int64{firstAccountID, firstAccountID, firstAccountID, firstAccountID, secondAccountID}, wantSubmits: []int64{secondAccountID},
			wantSubmitIDs: [][]string{{"blob-bytes"}}, wantBlobs: []FireFlyReferenceBlob{{ID: "blob-bytes", Usage: "subject"}},
		},
		{
			name: "completed prefix", mode: "prefix", references: []string{"https://example.com/reference-prefix.jpg", "https://example.com/reference-tail.jpg"},
			wantDownloads: []int64{firstAccountID, firstAccountID}, wantUploads: []int64{firstAccountID, firstAccountID, secondAccountID}, wantSubmits: []int64{secondAccountID},
			wantSubmitIDs: [][]string{{"blob-prefix", "blob-tail"}}, wantBlobs: []FireFlyReferenceBlob{{ID: "blob-prefix", Usage: "subject"}, {ID: "blob-tail", Usage: "subject"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			upstream := newFireFlyReferenceFailoverUpstream(tt.mode, firstAccountID, testFireFlyJPEGBytes(t))
			svc := testFireFlyImageService(upstream, "https://firefly-native.test")
			firstAccount, secondAccount := testFireFlyImageAccount(), testFireFlyImageAccount()
			firstAccount.ID, firstAccount.Name = firstAccountID, "firefly-failover-a"
			secondAccount.ID, secondAccount.Name = secondAccountID, "firefly-failover-b"
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Model: "imagen-4", Prompt: "reference failover", Endpoint: openAIImagesEditsEndpoint, InputImageURLs: tt.references, ResponseFormat: "b64_json", N: 1}
			ctx := WithOpenAIImageRequestRetryState(context.Background())

			firstResult, firstErr := svc.ForwardOpenAIImageToFireFly(ctx, firstAccount, task, "")
			require.Nil(t, firstResult)
			mappedErr := svc.mapOpenAIImageByRouteUpstreamError(ctx, nil, firstAccount, OpenAIImageProtocolFireFly, task.Model, firstErr)
			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, mappedErr, &failoverErr)
			require.True(t, failoverErr.SafeToFailoverAfterWrite)

			secondResult, secondErr := svc.ForwardOpenAIImageToFireFly(ctx, secondAccount, task, "")
			require.NoError(t, secondErr)
			require.NotNil(t, secondResult)
			require.Equal(t, tt.wantDownloads, upstream.referenceDownloadAccountIDs)
			require.Equal(t, tt.wantUploads, upstream.uploadAccountIDs)
			require.Equal(t, tt.wantSubmits, upstream.submitAccountIDs)
			require.Equal(t, tt.wantSubmitIDs, upstream.submitReferenceBlobIDs())
			require.Equal(t, tt.wantBlobs, task.fireFlyReferenceBlobs)
		})
	}
}

func TestForwardOpenAIImageToFireFlySubmitRouteRetry(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)

	t.Run("transient network error retries once with identical submit inputs", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{
			errors: []error{nil, &url.Error{
				Op:  "Post",
				URL: "https://user:secret@firefly-native.test/private/generate?token=secret",
				Err: fmt.Errorf("TLS handshake failed: %w", syscall.ECONNRESET),
			}, nil, nil, nil, nil},
			responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","guestId":"guest-one","expires_in":3600}`),
				fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/network-retry"}}}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/network-retry.jpg"}]}`),
				fireFlyImageHTTPResponse(http.StatusOK, `network-retry-image`),
				fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
			},
		}
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, testFireFlyAnonymousDevice())

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.NoError(t, err)
		require.NotNil(t, result)
		submits := fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
			return req.URL.Path == "/v2/3p-images/generate-async"
		})
		require.Len(t, submits, 2)
		require.Equal(t, submits[0].Header, submits[1].Header)
		require.Equal(t, fireFlyRecordedRequestBody(t, submits[0]), fireFlyRecordedRequestBody(t, submits[1]))
		submitProxyURLs := fireFlyRecordedProxyURLsMatching(upstream, func(req *http.Request) bool {
			return req.URL.Path == "/v2/3p-images/generate-async"
		})
		require.Equal(t, []string{account.Proxy.URL(), account.Proxy.URL()}, submitProxyURLs)
	})

	t.Run("server error retries once and preserves override metadata", func(t *testing.T) {
		accepted := fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/wrong"}}}`)
		accepted.Header.Set("X-Override-Status-Link", "https://poll.example.test/result/override-after-retry")
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","guestId":"guest-two","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusBadGateway, `{"message":"temporary generation outage"}`),
			accepted,
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/server-retry.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `server-retry-image`),
			fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
		}}
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, testFireFlyAnonymousDevice())

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
			return req.URL.Path == "/v2/3p-images/generate-async"
		}), 2)
		require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
			return req.URL.String() == "https://poll.example.test/result/override-after-retry"
		}), 1)
	})

	t.Run("second service unavailable is terminal and identifies HTTP 503", func(t *testing.T) {
		firstUnavailable := fireFlyImageHTTPResponse(http.StatusServiceUnavailable, `{"message":"generation unavailable one"}`)
		secondUnavailable := fireFlyImageHTTPResponse(http.StatusServiceUnavailable, `{"message":"generation unavailable two"}`)
		secondUnavailable.Header.Set("Retry-After", "11")
		secondUnavailable.Header.Set("X-Request-Id", "req-submit-503")
		secondUnavailable.Header.Set("Set-Cookie", "secret=must-not-pass")
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","guestId":"guest-terminal","expires_in":3600}`),
			firstUnavailable,
			secondUnavailable,
		}}
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, testFireFlyAnonymousDevice())

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.Nil(t, result)
		require.Error(t, err)
		require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
			return req.URL.Path == "/v2/3p-images/generate-async"
		}), 2)
		message, ok := FireFlyImageTerminalClientMessage(err)
		require.True(t, ok)
		require.Equal(t, "HTTP 503: generation unavailable two", message)
		terminalDetail, ok := FireFlyImageSubmitTerminalErrorDetail(err)
		require.True(t, ok)
		require.Equal(t, http.StatusServiceUnavailable, terminalDetail.FireFlyImageTerminalStatusCode())
		require.Equal(t, "11", terminalDetail.FireFlyImageTerminalResponseHeaders().Get("Retry-After"))
		require.Equal(t, "req-submit-503", terminalDetail.FireFlyImageTerminalResponseHeaders().Get("X-Request-Id"))
		require.Empty(t, terminalDetail.FireFlyImageTerminalResponseHeaders().Get("Set-Cookie"))
		var cause *FireFlyImageUpstreamError
		require.ErrorAs(t, fireFlyImageSubmitTerminalCause(err), &cause)
		require.Equal(t, http.StatusServiceUnavailable, cause.StatusCode)
		var hiddenCause *FireFlyImageUpstreamError
		require.False(t, errors.As(err, &hiddenCause), "terminal cause must not pass through standard Unwrap")
		gin.SetMode(gin.TestMode)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		routedErr := svc.mapOpenAIImageByRouteUpstreamError(context.Background(), c, account, OpenAIImageProtocolFireFly, "gpt-image-2", err)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, routedErr, &failoverErr)
		require.Equal(t, http.StatusServiceUnavailable, failoverErr.StatusCode)
		require.True(t, failoverErr.SafeToFailoverAfterWrite)
		require.False(t, failoverErr.RetryableOnSameAccount, "submit already exhausted its same-account retry")
		require.Equal(t, "HTTP 503: generation unavailable two", failoverErr.ClientMessage)
		require.Equal(t, "11", failoverErr.ResponseHeaders.Get("Retry-After"))
		require.Equal(t, "req-submit-503", failoverErr.ResponseHeaders.Get("X-Request-Id"))
	})

	t.Run("client error is terminal after one submit without route failover", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","guestId":"guest-three","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on submit"}}`),
		}}
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, testFireFlyAnonymousDevice())

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.Nil(t, result)
		require.Error(t, err)
		require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
			return req.URL.Path == "/v2/3p-images/generate-async"
		}), 1)
		message, ok := FireFlyImageTerminalClientMessage(err)
		require.True(t, ok)
		require.Equal(t, "rate limited on submit", message)
		var terminalErr *fireFlyImageSubmitTerminalError
		require.ErrorAs(t, err, &terminalErr)
		require.Equal(t, 0, terminalErr.ProxyPoolStatusCode())
		require.False(t, terminalErr.ProxyPoolNetworkError())
		var cause *FireFlyImageUpstreamError
		require.ErrorAs(t, fireFlyImageSubmitTerminalCause(err), &cause)
		require.Equal(t, http.StatusTooManyRequests, cause.StatusCode)
		routedErr := svc.mapOpenAIImageByRouteUpstreamError(context.Background(), nil, account, OpenAIImageProtocolFireFly, "gpt-image-2", err)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, routedErr, &failoverErr)
		require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
		require.True(t, failoverErr.SafeToFailoverAfterWrite)
		require.False(t, failoverErr.RetryableOnSameAccount)
		require.Equal(t, "rate limited on submit", failoverErr.ClientMessage)
	})

	t.Run("terminal TLS reset remains network-marked without leaking hidden cause", func(t *testing.T) {
		rawErr := &url.Error{
			Op:  "Post",
			URL: "https://submit-user:submit-pass@firefly-native.test/private/generate?token=submit-secret",
			Err: fmt.Errorf("TLS handshake via proxy http://proxy-user:proxy-pass@127.0.0.1:8080 failed: %w", syscall.ECONNRESET),
		}
		upstream := &httpUpstreamRecorder{
			errors: []error{nil, rawErr, rawErr},
			responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","guestId":"guest-redacted","expires_in":3600}`),
			},
		}
		account := testFireFlyImageAccount()
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, testFireFlyAnonymousDevice())

		result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

		require.Nil(t, result)
		require.Error(t, err)
		var terminalErr *fireFlyImageSubmitTerminalError
		require.ErrorAs(t, err, &terminalErr)
		require.True(t, terminalErr.ProxyPoolNetworkError())
		require.True(t, proxyPoolNetworkErrorFromError(err))
		require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
			return req.URL.Path == "/v2/3p-images/generate-async"
		}), 2)
		for _, secret := range []string{"submit-user", "submit-pass", "submit-secret", "proxy-user", "proxy-pass", "127.0.0.1:8080"} {
			require.NotContains(t, err.Error(), secret)
		}
		require.Contains(t, err.Error(), "TLS handshake")
		var leakedRequestErr *url.Error
		require.False(t, errors.As(err, &leakedRequestErr), "hidden terminal cause must not pass through standard Unwrap")
		var hiddenRequestErr *url.Error
		require.ErrorAs(t, fireFlyImageSubmitTerminalCause(err), &hiddenRequestErr)
		require.Equal(t, rawErr.URL, hiddenRequestErr.URL)
	})
}

func TestForwardOpenAIImageToFireFlySubmitTLSResetSwitchesAssignedMember(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	resetErr := &url.Error{
		Op:  "Post",
		URL: "https://firefly-native.test/v2/3p-images/generate-async",
		Err: fmt.Errorf("TLS handshake failed: %w", syscall.ECONNRESET),
	}
	upstream := &httpUpstreamRecorder{
		errors: []error{nil, resetErr, resetErr, nil, nil, nil, nil},
		responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-assigned","guestId":"guest-assigned","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/assigned-reset"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/assigned-reset.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `assigned-reset-image`),
			fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
		},
	}
	members := []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}
	repo := &proxyResolverMemberRepoStub{members: members}
	assignmentCache := &countingProxyPoolAssignmentCache{adminAccountProxyPoolCache: newAdminAccountProxyPoolCache()}
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = NewProxyResolverWithAssignmentCache(repo, nil, assignmentCache)
	account := testFireFlyImageAccount()
	account.Extra = map[string]any{AccountProxyPoolConfigExtraKey: map[string]any{"count": 2, "concurrency": 1}}
	account.Proxy = &Proxy{
		ID:                         42,
		Protocol:                   ProxyProtocolPool,
		PoolStrategy:               PoolStrategyStickyAccount,
		PoolSwitchOnStatus:         true,
		PoolFailThreshold:          2,
		PoolRecoverySeconds:        60,
		PoolCandidateEnabled:       false,
		PoolCandidateEnabledSet:    true,
		PoolAllowSharedAccounts:    true,
		PoolAllowSharedAccountsSet: true,
	}
	account.ProxyID = &account.Proxy.ID
	ctx := context.WithValue(context.Background(), ctxkey.RequestID, "firefly-submit-tls-reset-assignment")

	result, err := svc.ForwardOpenAIImageToFireFly(ctx, account, fireFlyGenerationTask(), "")

	require.NoError(t, err)
	require.NotNil(t, result)
	submits := fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.Path == "/v2/3p-images/generate-async"
	})
	require.Len(t, submits, 3)
	require.Equal(t, fireFlyRecordedRequestBody(t, submits[0]), fireFlyRecordedRequestBody(t, submits[1]))
	require.Equal(t, fireFlyRecordedRequestBody(t, submits[0]), fireFlyRecordedRequestBody(t, submits[2]))
	submitProxyURLs := fireFlyRecordedProxyURLsMatching(upstream, func(req *http.Request) bool {
		return req.URL.Path == "/v2/3p-images/generate-async"
	})
	require.Len(t, submitProxyURLs, 3)
	require.Equal(t, members[0].NormalizedURL, submitProxyURLs[0], "first assigned attempt must use member A")
	require.Equal(t, members[0].NormalizedURL, submitProxyURLs[1], "same-member submit retry must stay on member A")
	require.Equal(t, members[1].NormalizedURL, submitProxyURLs[2], "terminal TLS establishment failure must switch to member B")
	require.Len(t, repo.failures, 1)
	require.Zero(t, repo.failures[0].StatusCode)
	require.Equal(t, fireFlyProxyPoolMemberIDForURL(t, members, submitProxyURLs[0]), repo.failures[0].MemberID)
	require.Equal(t, int64(2), assignmentCache.acquireCalls.Load())
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.String() == defaultFireFlyIMSTokenURL
	}), 1, "member failover must reuse the original FireFly session")
}

func TestForwardOpenAIImageToFireFlySubmitUnknownOutcomesDoNotSwitchAssignedMember(t *testing.T) {
	tests := []struct {
		name           string
		submitErr      error
		submitResponse *http.Response
		assertError    func(*testing.T, error)
	}{
		{
			name:      "context deadline",
			submitErr: context.DeadlineExceeded,
			assertError: func(t *testing.T, err error) {
				var unknownErr *fireFlyImageSubmitOutcomeUnknownError
				require.ErrorAs(t, err, &unknownErr)
				require.ErrorIs(t, err, context.DeadlineExceeded)
			},
		},
		{
			name:      "response header timeout",
			submitErr: &UpstreamResponseHeaderTimeoutError{Timeout: 30 * time.Second, Err: context.DeadlineExceeded},
			assertError: func(t *testing.T, err error) {
				_, ok := AsUpstreamResponseHeaderTimeoutError(err)
				require.True(t, ok)
			},
		},
		{
			name:      "EOF",
			submitErr: io.EOF,
			assertError: func(t *testing.T, err error) {
				var unknownErr *fireFlyImageSubmitOutcomeUnknownError
				require.ErrorAs(t, err, &unknownErr)
				require.ErrorIs(t, err, io.EOF)
			},
		},
		{
			name:      "unexpected EOF",
			submitErr: io.ErrUnexpectedEOF,
			assertError: func(t *testing.T, err error) {
				var unknownErr *fireFlyImageSubmitOutcomeUnknownError
				require.ErrorAs(t, err, &unknownErr)
				require.ErrorIs(t, err, io.ErrUnexpectedEOF)
			},
		},
		{
			name:           "ordinary client error",
			submitResponse: fireFlyImageHTTPResponse(http.StatusBadRequest, `{"error":{"message":"invalid request"}}`),
			assertError: func(t *testing.T, err error) {
				var terminalErr *fireFlyImageSubmitTerminalError
				require.ErrorAs(t, err, &terminalErr)
				require.False(t, terminalErr.ProxyPoolNetworkError())
				var cause *FireFlyImageUpstreamError
				require.ErrorAs(t, fireFlyImageSubmitTerminalCause(err), &cause)
				require.Equal(t, http.StatusBadRequest, cause.StatusCode)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			withTestFireFlyBFPDeviceMinter(t)
			responses := []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-unknown","guestId":"guest-unknown","expires_in":3600}`),
			}
			errorsByRequest := []error{nil}
			if tc.submitResponse != nil {
				responses = append(responses, tc.submitResponse)
				errorsByRequest = append(errorsByRequest, nil)
			} else {
				errorsByRequest = append(errorsByRequest, tc.submitErr)
			}
			responses = append(responses, fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/must-not-replay"}}}`))
			upstream := &httpUpstreamRecorder{responses: responses, errors: errorsByRequest}
			members := []ProxyPoolMember{
				{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
				{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
			}
			repo := &proxyResolverMemberRepoStub{members: members}
			assignmentCache := &countingProxyPoolAssignmentCache{adminAccountProxyPoolCache: newAdminAccountProxyPoolCache()}
			svc := testFireFlyImageService(upstream, "https://firefly-native.test")
			svc.proxyResolver = NewProxyResolverWithAssignmentCache(repo, nil, assignmentCache)
			account := testFireFlyImageAccount()
			account.Extra = map[string]any{AccountProxyPoolConfigExtraKey: map[string]any{"count": 2, "concurrency": 1}}
			account.Proxy = &Proxy{
				ID:                         42,
				Protocol:                   ProxyProtocolPool,
				PoolStrategy:               PoolStrategyStickyAccount,
				PoolSwitchOnStatus:         true,
				PoolFailThreshold:          2,
				PoolRecoverySeconds:        60,
				PoolCandidateEnabled:       false,
				PoolCandidateEnabledSet:    true,
				PoolAllowSharedAccounts:    true,
				PoolAllowSharedAccountsSet: true,
			}
			account.ProxyID = &account.Proxy.ID
			ctx := context.WithValue(context.Background(), ctxkey.RequestID, "firefly-submit-no-switch-"+strings.ReplaceAll(tc.name, " ", "-"))

			result, err := svc.ForwardOpenAIImageToFireFly(ctx, account, fireFlyGenerationTask(), "")

			require.Nil(t, result)
			require.Error(t, err)
			tc.assertError(t, err)
			submits := fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
				return req.URL.Path == "/v2/3p-images/generate-async"
			})
			require.Len(t, submits, 1, "unknown or terminal client outcome must not replay submit")
			submitProxyURLs := fireFlyRecordedProxyURLsMatching(upstream, func(req *http.Request) bool {
				return req.URL.Path == "/v2/3p-images/generate-async"
			})
			require.Len(t, submitProxyURLs, 1)
			require.Contains(t, []string{members[0].NormalizedURL, members[1].NormalizedURL}, submitProxyURLs[0])
			require.Empty(t, repo.failures, "non-replayable submit outcome must not mark or switch the assigned member")
			require.Equal(t, int64(1), assignmentCache.acquireCalls.Load())
			require.Len(t, upstream.responses, 1, "sentinel success response proves no cross-member replay occurred")
		})
	}
}

func TestIsFireFlySessionAuthInvalidError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"oauth token invalid", fireFlyImageUpstreamError(http.StatusUnauthorized, nil, []byte(`{"error":{"message":"Oauth token is not valid"}}`)), true},
		{"plain unauthorized", fireFlyImageUpstreamError(http.StatusUnauthorized, nil, []byte(`{"error":{"message":"unauthorized"}}`)), true},
		{"rate limit", fireFlyImageUpstreamError(http.StatusTooManyRequests, nil, []byte(`{"error":{"message":"slow down"}}`)), false},
		{"bad request", fireFlyImageUpstreamError(http.StatusBadRequest, nil, []byte(`{"error":{"message":"bad prompt"}}`)), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, isFireFlySessionAuthInvalidError(tt.err))
		})
	}
}

func TestForwardOpenAIImageToFireFlyRetriesFreshSessionOnOauthTokenInvalid401(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	png := testFireFlyPNGBytes(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":4102444800000,"token":{"exp":"4102444800"}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-session-a","mediaType":"image/png"}`),
		fireFlyImageHTTPResponse(http.StatusUnauthorized, `{"error":{"message":"Oauth token is not valid"}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-b","guestId":"guest-b","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/session-retry"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"completed","outputs":[{"presignedUrl":"https://cdn.example.test/session-retry.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `session-retry-image`),
		fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
	}}
	account := testFireFlyImageAccount()
	account.Credentials[fireFlyAnonymousCredentialCountKey] = 1
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	initialSession := testFireFlyWarmPoolSession(t, "token-a", account.Proxy.URL())
	svc.fireFlyAnonymousPool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{initialSession}
	task := fireFlyGenerationTask()
	task.Endpoint = openAIImagesEditsEndpoint
	task.InputImageURLs = []string{"data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, task, "")

	require.Nil(t, result)
	require.Error(t, err)
	var upstreamErr *FireFlyImageUpstreamError
	require.ErrorAs(t, fireFlyImageSubmitTerminalCause(err), &upstreamErr)
	require.Equal(t, http.StatusUnauthorized, upstreamErr.StatusCode)
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.Path == "/v2/storage/image"
	}), 1)
	require.Empty(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.String() == defaultFireFlyIMSTokenURL
	}), "submit 401 must not mint a fresh session")
	submits := fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.Path == "/v2/3p-images/generate-async"
	})
	require.Len(t, submits, 1)
	require.Equal(t, "Bearer ims-token-a", submits[0].Header.Get("Authorization"))
	require.Equal(t, "blob-session-a", gjson.GetBytes(fireFlyRecordedRequestBody(t, submits[0]), "referenceBlobs.0.id").String())
	require.Equal(t, []FireFlyReferenceBlob{{ID: "blob-session-a", Usage: "subject"}}, task.fireFlyReferenceBlobs)
	stats := svc.fireFlyAnonymousPool.Stats(time.Now())
	require.Zero(t, stats.ReadySessions)
	require.Zero(t, stats.ReadyDevices)
	require.Len(t, upstream.responses, 5, "submit 401 must stop before fresh-session responses")
}

func TestForwardOpenAIImageToFireFlySubmit429ReturnsSessionWithoutConsumingOrRetrying(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":4102444800000,"token":{"exp":"4102444800"}}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on submit"}}`),
	}}
	account := testFireFlyImageAccount()
	device := testFireFlyAnonymousDevice()
	session, sessionErr := newFireFlyAnonymousSession(device, &FireFlyToken{AccessToken: "ims-cached-submit-429", GuestID: "guest-cached-submit-429", ExpiresAt: time.Now().Add(time.Hour)}, device.ProxyURL)
	require.NoError(t, sessionErr)
	session.CacheHit = true
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.fireFlyAnonymousPool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{session}

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.Nil(t, result)
	require.Error(t, err)
	var terminalErr *fireFlyImageSubmitTerminalError
	require.ErrorAs(t, err, &terminalErr)
	var fireflyErr *FireFlyImageUpstreamError
	require.ErrorAs(t, fireFlyImageSubmitTerminalCause(err), &fireflyErr)
	require.Equal(t, http.StatusTooManyRequests, fireflyErr.StatusCode)
	require.False(t, isFireFlySessionAuthInvalidError(fireFlyImageSubmitTerminalCause(err)), "submit 429 must not be treated as invalid auth")
	require.Len(t, upstream.requests, 2, "submit 429 must not force a fresh-session retry")
	require.Equal(t, "/ims/validate_token/v1", upstream.requests[0].URL.Path)
	require.Equal(t, "/v2/3p-images/generate-async", upstream.requests[1].URL.Path)
	require.Equal(t, "Bearer ims-cached-submit-429", upstream.requests[1].Header.Get("Authorization"))
	stats := svc.fireFlyAnonymousPool.Stats(time.Now())
	require.Equal(t, 1, stats.ReadySessions)
	require.Equal(t, 1, stats.ReadyDevices)
	require.Equal(t, 1, stats.ReadySessionsByAccount[account.ID])
	require.Equal(t, 1, stats.ReadyDevicesByAccount[account.ID])
	require.Equal(t, fireFlyAnonymousSessionMaxUses, device.UsesRemaining, "submit 429 happens before FireFly accepts the job and must not consume the session")
}

func TestForwardOpenAIImageToFireFlySubmit429FixedRoutesDoNotSwitchSession(t *testing.T) {
	for _, tc := range []struct {
		name   string
		direct bool
	}{
		{name: "direct", direct: true},
		{name: "fixed proxy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withTestFireFlyBFPDeviceMinter(t)
			upstream := &httpUpstreamRecorder{responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-a","guestId":"guest-a","expires_in":3600}`),
				fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on submit a"}}`),
				fireFlyImageHTTPResponse(http.StatusBadRequest, `{"error":"preflight expected"}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-b","guestId":"guest-b","expires_in":3600}`),
				fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on submit b"}}`),
				fireFlyImageHTTPResponse(http.StatusBadRequest, `{"error":"preflight expected"}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-c","guestId":"guest-c","expires_in":3600}`),
				fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on submit c"}}`),
				fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/must-not-run"}}}`),
			}}
			account := testFireFlyImageAccount()
			if tc.direct {
				account.ProxyID = nil
				account.Proxy = nil
			}
			svc := testFireFlyImageService(upstream, "https://firefly-native.test")
			repo := svc.settingService.settingRepo.(*fireFlyTestSettingRepo)
			repo.setValue(SettingKeyFireFly429SessionSwitches, "2")
			withTestFireFlyFreshSessionHTTPUpstream(t, upstream, account)

			result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

			require.Nil(t, result)
			require.Error(t, err)
			var terminalErr *fireFlyImageSubmitTerminalError
			require.ErrorAs(t, err, &terminalErr)
			var terminalCause *FireFlyImageUpstreamError
			require.ErrorAs(t, fireFlyImageSubmitTerminalCause(err), &terminalCause)
			require.Equal(t, http.StatusTooManyRequests, terminalCause.StatusCode)
			require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
				return req.URL.String() == defaultFireFlyIMSTokenURL
			}), 1)
			submitRequests := fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
				return req.URL.Path == "/v2/3p-images/generate-async"
			})
			require.Len(t, submitRequests, 1)
			require.Equal(t, "Bearer ims-token-a", submitRequests[0].Header.Get("Authorization"))
			require.Len(t, upstream.responses, 7, "submit 429 must stop before fresh-session responses")
		})
	}
}

func TestForwardOpenAIImageToFireFlySubmit429PoolDoesNotSwitchSessionOrReuploadReferences(t *testing.T) {
	for _, mode := range []string{FireFlySessionPoolModeAccount, FireFlySessionPoolModeGlobalProxy} {
		t.Run(mode, func(t *testing.T) {
			withTestFireFlyBFPDeviceMinter(t)
			png := testFireFlyPNGBytes(t)
			upstream := &httpUpstreamRecorder{responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-a","guestId":"guest-a","expires_in":3600}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-session-a","mediaType":"image/png"}`),
				fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on first submit"}}`),
				fireFlyImageHTTPResponse(http.StatusBadRequest, `{"error":"preflight expected"}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-b","guestId":"guest-b","expires_in":3600}`),
				fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/fresh-session"}}}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/fresh-session.jpg"}]}`),
				fireFlyImageHTTPResponse(http.StatusOK, `fresh-session-image`),
				fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
			}}
			repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
				{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
				{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
			}}
			account := testFireFlyImageAccount()
			account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60}
			account.ProxyID = &account.Proxy.ID
			svc := testFireFlyImageService(upstream, "https://firefly-native.test")
			svc.proxyResolver = NewProxyResolver(repo)
			settingsRepo := svc.settingService.settingRepo.(*fireFlyTestSettingRepo)
			settingsRepo.setValue(SettingKeyFireFlySessionPoolMode, mode)
			settingsRepo.setValue(SettingKeyFireFly429SessionSwitches, "1")
			withTestFireFlyFreshSessionHTTPUpstream(t, upstream, account)
			task := fireFlyGenerationTask()
			task.Endpoint = openAIImagesEditsEndpoint
			task.InputImageURLs = []string{"data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}

			result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, task, "")

			require.Nil(t, result)
			require.Error(t, err)
			var upstreamErr *FireFlyImageUpstreamError
			require.ErrorAs(t, fireFlyImageSubmitTerminalCause(err), &upstreamErr)
			require.Equal(t, http.StatusTooManyRequests, upstreamErr.StatusCode)
			require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
				return req.URL.Path == "/v2/storage/image"
			}), 1)
			uploadRequests := fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
				return req.URL.Path == "/v2/storage/image"
			})
			require.Len(t, uploadRequests, 1)
			require.Equal(t, "Bearer ims-token-a", uploadRequests[0].Header.Get("Authorization"))
			submitRequests := fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
				return req.URL.Path == "/v2/3p-images/generate-async"
			})
			require.Len(t, submitRequests, 1)
			require.Equal(t, "blob-session-a", gjson.GetBytes(fireFlyRecordedRequestBody(t, submitRequests[0]), "referenceBlobs.0.id").String())
			require.Equal(t, []FireFlyReferenceBlob{{ID: "blob-session-a", Usage: "subject"}}, task.fireFlyReferenceBlobs)
			require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
				return req.URL.String() == defaultFireFlyIMSTokenURL
			}), 1, "submit 429 must not mint a fresh session")
			require.Empty(t, repo.failures, "terminal submit 429 must not switch proxy members")
			require.Len(t, upstream.responses, 6, "submit 429 must stop before fresh-session responses")
		})
	}
}

func TestForwardOpenAIImageToFireFlySubmit429PoolWithoutDifferentMemberStillStops(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	const proxyURL = "http://pool-firefly-only.example:8080"
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-a","guestId":"guest-a","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on first submit"}}`),
		fireFlyImageHTTPResponse(http.StatusBadRequest, `{"error":"preflight expected"}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-b","guestId":"guest-b","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/same-proxy-fresh-session"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/same-proxy-fresh-session.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `same-proxy-fresh-session-image`),
		fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
	}}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: proxyURL, Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60}
	account.ProxyID = &account.Proxy.ID
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = NewProxyResolver(repo)
	settingsRepo := svc.settingService.settingRepo.(*fireFlyTestSettingRepo)
	settingsRepo.setValue(SettingKeyFireFly429SessionSwitches, "1")
	withTestFireFlyFreshSessionHTTPUpstream(t, upstream, account)

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.Nil(t, result)
	require.Error(t, err)
	var terminalErr *fireFlyImageSubmitTerminalError
	require.ErrorAs(t, err, &terminalErr)
	var terminalCause *FireFlyImageUpstreamError
	require.ErrorAs(t, fireFlyImageSubmitTerminalCause(err), &terminalCause)
	require.Equal(t, http.StatusTooManyRequests, terminalCause.StatusCode)
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.String() == defaultFireFlyIMSTokenURL
	}), 1, "submit 429 must not mint a fresh session")
	submitRequests := fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.Path == "/v2/3p-images/generate-async"
	})
	require.Len(t, submitRequests, 1)
	require.Equal(t, "Bearer ims-token-a", submitRequests[0].Header.Get("Authorization"))
	require.Equal(t, proxyURL, upstream.proxyURLs[0])
	require.Equal(t, proxyURL, upstream.proxyURLs[1])
	require.Empty(t, repo.failures)
	require.Len(t, upstream.responses, 6, "submit 429 must stop before fresh-session responses")
}

func TestForwardOpenAIImageToFireFlySubmit429DoesNotEnterFreshMintOrOuterProxyRetry(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":4102444800000,"token":{"exp":"4102444800"}}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on submit"}}`),
		fireFlyImageHTTPResponse(http.StatusBadRequest, `{"error":"preflight expected"}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"fresh mint rate limited"}}`),
		fireFlyImageHTTPResponse(http.StatusBadRequest, `{"error":"preflight expected"}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-fresh","guestId":"guest-fresh","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/fresh-outer-retry"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/fresh-outer-retry.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `fresh-outer-retry-image`),
		fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
	}}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 24, ProxyID: 42, NormalizedURL: "http://pool-firefly-c.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolSwitchStatusCodes: []int{http.StatusTooManyRequests}, PoolFailThreshold: 3, PoolRecoverySeconds: 60}
	account.ProxyID = &account.Proxy.ID
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = NewProxyResolver(repo)
	settingsRepo := svc.settingService.settingRepo.(*fireFlyTestSettingRepo)
	settingsRepo.setValue(SettingKeyFireFly429SessionSwitches, "1")
	withTestFireFlyFreshSessionHTTPUpstream(t, upstream, account)
	warmSessionA := testFireFlyWarmPoolSession(t, "outer-a", "http://pool-firefly-a.example:8080")
	warmSessionB := testFireFlyWarmPoolSession(t, "outer-b", "http://pool-firefly-a.example:8080")
	svc.fireFlyAnonymousPool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{warmSessionA, warmSessionB}

	result, err := svc.ForwardOpenAIImageToFireFly(WithOpenAIImageRequestRetryState(context.Background()), account, fireFlyGenerationTask(), "")

	require.Nil(t, result)
	require.Error(t, err)
	var terminalCause *FireFlyImageUpstreamError
	require.ErrorAs(t, fireFlyImageSubmitTerminalCause(err), &terminalCause)
	require.Equal(t, http.StatusTooManyRequests, terminalCause.StatusCode)
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.Path == "/ims/validate_token/v1"
	}), 1)
	require.Empty(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.String() == defaultFireFlyIMSTokenURL
	}), "submit 429 must not mint a fresh session")
	submitRequests := fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.Path == "/v2/3p-images/generate-async"
	})
	require.Len(t, submitRequests, 1)
	require.Equal(t, "Bearer ims-outer-a", submitRequests[0].Header.Get("Authorization"))
	require.Empty(t, repo.failures)
	readySessions := svc.fireFlyAnonymousPool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)]
	require.Len(t, readySessions, 2)
	require.Contains(t, readySessions, warmSessionA)
	require.Contains(t, readySessions, warmSessionB)
	require.Len(t, upstream.responses, 8, "submit 429 must stop before fresh mint or outer proxy retry")

}

func TestForwardOpenAIImageToFireFlySubmit429PoolBudgetIsRequestScoped(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-a","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited a"}}`),
		fireFlyImageHTTPResponse(http.StatusBadRequest, `{"error":"preflight expected"}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-b","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited b"}}`),
		fireFlyImageHTTPResponse(http.StatusBadRequest, `{"error":"preflight expected"}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-c","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited c"}}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/must-not-run"}}}`),
	}}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 24, ProxyID: 42, NormalizedURL: "http://pool-firefly-c.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 3, PoolRecoverySeconds: 60}
	account.ProxyID = &account.Proxy.ID
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = NewProxyResolver(repo)
	settingsRepo := svc.settingService.settingRepo.(*fireFlyTestSettingRepo)
	settingsRepo.setValue(SettingKeyFireFly429SessionSwitches, "2")
	withTestFireFlyFreshSessionHTTPUpstream(t, upstream, account)

	ctx := WithOpenAIImageRequestRetryState(context.Background())
	result, err := svc.ForwardOpenAIImageToFireFly(ctx, account, fireFlyGenerationTask(), "")

	require.Nil(t, result)
	require.Error(t, err)
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.Path == "/v2/3p-images/generate-async"
	}), 1, "submit 429 must terminate without session switching")
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.String() == defaultFireFlyIMSTokenURL
	}), 1)
	require.Len(t, upstream.responses, 7)
	require.True(t, isFireFlyImageRouteTerminalError(err))
	remaining, used, freshRequired := fireFlyImageRequestRetryStateFromContext(ctx).session429Snapshot()
	require.Equal(t, 2, remaining)
	require.Zero(t, used)
	require.False(t, freshRequired)
	var terminalCause *FireFlyImageUpstreamError
	require.ErrorAs(t, fireFlyImageSubmitTerminalCause(err), &terminalCause)
	require.Equal(t, http.StatusTooManyRequests, terminalCause.StatusCode)
	routedErr := svc.mapOpenAIImageByRouteUpstreamError(context.Background(), nil, account, OpenAIImageProtocolFireFly, "gpt-image-2", err)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, routedErr, &failoverErr)
	require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
	require.True(t, failoverErr.SafeToFailoverAfterWrite)
	require.False(t, failoverErr.RetryableOnSameAccount, "submit must not re-enter proxy or account same-account retry")
}

func TestForwardOpenAIImageToFireFlySubmit429BudgetAndFreshRequirementSurviveAccountFailover(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-a","guestId":"guest-a","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on account a"}}`),
		fireFlyImageHTTPResponse(http.StatusBadRequest, `{"error":"preflight expected"}`),
		fireFlyImageHTTPResponse(http.StatusInternalServerError, `{"error":{"message":"fresh mint failed on account a"}}`),
		fireFlyImageHTTPResponse(http.StatusBadRequest, `{"error":"preflight expected"}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-b","guestId":"guest-b","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on account b"}}`),
	}}
	firstAccount := testFireFlyImageAccount()
	secondAccount := testFireFlyImageAccount()
	secondAccount.ID = firstAccount.ID + 1
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	settingsRepo := svc.settingService.settingRepo.(*fireFlyTestSettingRepo)
	settingsRepo.setValue(SettingKeyFireFly429SessionSwitches, "1")
	withTestFireFlyFreshSessionHTTPUpstream(t, upstream, firstAccount)
	warmSession := testFireFlyWarmPoolSession(t, "account-b-warm", secondAccount.Proxy.URL())
	svc.fireFlyAnonymousPool.sessions[fireFlyAnonymousAccountPoolKey(secondAccount.ID)] = []*FireFlyAnonymousSession{warmSession}
	ctx := WithOpenAIImageRequestRetryState(context.Background())

	firstResult, firstErr := svc.ForwardOpenAIImageToFireFly(ctx, firstAccount, fireFlyGenerationTask(), "")
	require.Nil(t, firstResult)
	require.Error(t, firstErr)
	var terminalCause *FireFlyImageUpstreamError
	require.ErrorAs(t, fireFlyImageSubmitTerminalCause(firstErr), &terminalCause)
	require.Equal(t, http.StatusTooManyRequests, terminalCause.StatusCode)
	remaining, used, freshRequired := fireFlyImageRequestRetryStateFromContext(ctx).session429Snapshot()
	require.Equal(t, 1, remaining, "terminal submit 429 must preserve the configured request state")
	require.Zero(t, used)
	require.False(t, freshRequired)
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.String() == defaultFireFlyIMSTokenURL
	}), 1)
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.Path == "/v2/3p-images/generate-async"
	}), 1)
	require.Contains(t, svc.fireFlyAnonymousPool.sessions[fireFlyAnonymousAccountPoolKey(secondAccount.ID)], warmSession, "terminal submit failure must not touch another account's session")
}

func TestForwardOpenAIImageToFireFlyPoll429DoesNotAcquireFreshSession(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/rate-limited"}}}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"poll rate limited"}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"unused","expires_in":3600}`),
	}}
	account := testFireFlyImageAccount()
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	repo := svc.settingService.settingRepo.(*fireFlyTestSettingRepo)
	repo.setValue(SettingKeyFireFly429SessionSwitches, "3")

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.Nil(t, result)
	require.Error(t, err)
	require.True(t, isFireFlyImageSubmissionAcceptedError(err))
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.String() == defaultFireFlyIMSTokenURL
	}), 1)
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.Path == "/v2/3p-images/generate-async"
	}), 1)
	require.Len(t, upstream.responses, 1)
}

func TestForwardOpenAIImageToFireFlyAcceptedTypedHeaderTimeoutMapsToBadGateway(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	const timeout = 30 * time.Second
	timeoutErr := &UpstreamResponseHeaderTimeoutError{Timeout: timeout, Err: context.DeadlineExceeded}
	errorsByRequest := []error{nil, nil, nil, timeoutErr}
	upstream := &httpUpstreamRecorder{
		responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/typed-timeout"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/typed-timeout.jpg"}]}`),
		},
		errors: errorsByRequest,
	}
	account := testFireFlyImageAccount()
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.Nil(t, result)
	require.Error(t, err)
	require.True(t, isFireFlyImageSubmissionAcceptedError(err))
	require.True(t, isFireFlyDownloadArtifactError(err))
	var upstreamErr *OpenAIImagesUpstreamError
	require.ErrorAs(t, err, &upstreamErr)
	require.Equal(t, http.StatusBadGateway, upstreamErr.StatusCode)
	typedErr, stillTyped := AsUpstreamResponseHeaderTimeoutError(err)
	require.True(t, stillTyped, "accepted typed timeout cause must remain available through Unwrap")
	require.Same(t, timeoutErr, typedErr)
	routedErr := svc.mapOpenAIImageByRouteUpstreamError(context.Background(), nil, account, OpenAIImageProtocolFireFly, "gpt-image-2", err)
	require.ErrorAs(t, routedErr, &upstreamErr)
	require.Equal(t, http.StatusBadGateway, upstreamErr.StatusCode)
	var failoverErr *UpstreamFailoverError
	require.False(t, errors.As(routedErr, &failoverErr), "an accepted generation must not fail over after a typed timeout")
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.Path == "/v2/3p-images/generate-async"
	}), 1)
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.Host == "cdn.example.test"
	}), 1, "typed response-header timeout must not retry the accepted result download")
}

func TestFireFlyRemoteReferenceTypedHeaderTimeoutsMapToBadGatewayWithoutRetry(t *testing.T) {
	const timeout = 30 * time.Second
	for _, tc := range []struct {
		name string
		run  func(*OpenAIGatewayService, context.Context, *Account, *FireFlySettings) error
	}{
		{
			name: "text reference",
			run: func(svc *OpenAIGatewayService, ctx context.Context, account *Account, settings *FireFlySettings) error {
				_, err := svc.fireFlyTextFileReference(ctx, account, fireFlyNativeReferenceInput{
					URL:      "https://cdn.example.test/reference.txt",
					FileName: "reference.txt",
				}, 1, settings)
				return err
			},
		},
		{
			name: "image reference",
			run: func(svc *OpenAIGatewayService, ctx context.Context, account *Account, settings *FireFlySettings) error {
				_, err := svc.fireFlyReferenceBytes(ctx, account, fireFlyNativeReferenceInput{URL: "https://cdn.example.test/reference.png"}, settings)
				return err
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			timeoutErr := &UpstreamResponseHeaderTimeoutError{Timeout: timeout, Err: context.DeadlineExceeded}
			upstream := &httpUpstreamRecorder{errors: []error{timeoutErr}}
			svc := testFireFlyImageService(upstream, "https://firefly-native.test")
			account := testFireFlyImageAccount()
			account.ProxyID = nil
			account.Proxy = nil

			err := tc.run(svc, context.Background(), account, &FireFlySettings{ReferenceDownloadRetries: 5})

			require.Error(t, err)
			var upstreamErr *OpenAIImagesUpstreamError
			require.ErrorAs(t, err, &upstreamErr)
			require.Equal(t, http.StatusBadGateway, upstreamErr.StatusCode)
			require.Equal(t, "upstream_error", upstreamErr.ErrorType)
			require.Equal(t, "upstream_timeout", upstreamErr.Code)
			typedErr, ok := AsUpstreamResponseHeaderTimeoutError(err)
			require.True(t, ok)
			require.Same(t, timeoutErr, typedErr)
			var failoverErr *UpstreamFailoverError
			require.False(t, errors.As(svc.mapOpenAIImageByRouteUpstreamError(context.Background(), nil, account, OpenAIImageProtocolFireFly, "gpt-image-2", err), &failoverErr))
			require.Len(t, upstream.requests, 1, "typed response-header timeout must not retry the reference download")
		})
	}
}

func TestFireFlyTypedHeaderTimeoutReturnsRealParentContextCancellation(t *testing.T) {
	timeoutErr := &UpstreamResponseHeaderTimeoutError{Timeout: 30 * time.Second, Err: context.DeadlineExceeded}
	svc := &OpenAIGatewayService{}

	liveMappedErr := svc.mapOpenAIImageByRouteUpstreamError(context.Background(), nil, nil, OpenAIImageProtocolFireFly, "gpt-image-2", timeoutErr)
	var upstreamErr *OpenAIImagesUpstreamError
	require.ErrorAs(t, liveMappedErr, &upstreamErr)
	require.Equal(t, http.StatusBadGateway, upstreamErr.StatusCode)
	typedErr, ok := AsUpstreamResponseHeaderTimeoutError(liveMappedErr)
	require.True(t, ok)
	require.Same(t, timeoutErr, typedErr)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	mappedErr := openAIImagesResponseHeaderTimeoutError(ctx, "must not be used", timeoutErr)
	require.ErrorIs(t, mappedErr, context.Canceled)
	require.False(t, errors.As(mappedErr, &upstreamErr))

	routedErr := svc.mapOpenAIImageByRouteUpstreamError(ctx, nil, nil, OpenAIImageProtocolFireFly, "gpt-image-2", timeoutErr)
	require.ErrorIs(t, routedErr, context.Canceled)
	require.False(t, errors.As(routedErr, &upstreamErr))

	acceptedErr := markFireFlyImageSubmissionAcceptedError(ctx, timeoutErr)
	require.ErrorIs(t, acceptedErr, context.Canceled)
	require.False(t, isFireFlyImageSubmissionAcceptedError(acceptedErr))
}

func TestForwardOpenAIImageToFireFlyCachedSessionRefreshMissingAccessTokenPreservesResponseBeforeFailover(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":0,"token":{"exp":"0"}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"guestId":"guest-refresh-missing","expires_in":3600}`),
	}}
	account := testFireFlyImageAccount()
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	poolKey := fireFlyAnonymousAccountPoolKey(account.ID)
	session := testFireFlyWarmPoolSession(t, "refresh-missing", "http://user:pass@127.0.0.1:8080")
	session.CacheHit = true
	oldToken := session.Token
	oldAccessToken := session.AccessToken
	oldGuestID := session.GuestID
	oldExpiresAt := session.ExpiresAt
	oldCookieHeader := session.CookieHeader
	svc.fireFlyAnonymousPool.sessions[poolKey] = []*FireFlyAnonymousSession{session}

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.Nil(t, result)
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
	require.Equal(t, http.StatusBadGateway, failoverErr.ClientStatusCode)
	require.Equal(t, fireFlyIMSTokenMissingAccessTokenClientMessage, failoverErr.ClientMessage)
	require.False(t, failoverErr.RetryableOnSameAccount)
	require.ErrorContains(t, err, fireFlyIMSTokenMissingAccessTokenClientMessage)
	require.NotContains(t, err.Error(), "firefly cached session is invalid")
	require.NotContains(t, err.Error(), "guest-refresh-missing")
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "/ims/validate_token/v1", upstream.requests[0].URL.Path)
	require.Equal(t, defaultFireFlyIMSTokenURL, upstream.requests[1].URL.String())
	require.Same(t, oldToken, session.Token)
	require.Equal(t, oldAccessToken, session.AccessToken)
	require.Equal(t, oldGuestID, session.GuestID)
	require.NotEqual(t, oldExpiresAt, session.ExpiresAt)
	require.True(t, session.ExpiresAt.IsZero(), "failed cached refresh should invalidate the pooled session without applying partial token data")
	require.Equal(t, oldCookieHeader, session.CookieHeader)
	stats := svc.fireFlyAnonymousPool.Stats(time.Now())
	require.Zero(t, stats.ReadySessions, "refresh missing access_token must discard the cached anonymous session")
	require.Zero(t, stats.ReadyDevices, "refresh missing access_token must discard the cached anonymous device")
	require.Empty(t, svc.fireFlyAnonymousPool.sessions[poolKey])
	require.Empty(t, svc.fireFlyAnonymousPool.accounts[poolKey])
}

func TestForwardOpenAIImageToFireFlyCachedSession401FailsOverToNextSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode string
	}{
		{name: "account pool", mode: FireFlySessionPoolModeAccount},
		{name: "global proxy pool", mode: FireFlySessionPoolModeGlobalProxy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withTestFireFlyBFPDeviceMinter(t)
			upstream := &httpUpstreamRecorder{responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":4102444800000,"token":{"exp":"4102444800"}}`),
				fireFlyImageHTTPResponse(http.StatusUnauthorized, `{"error":{"message":"Oauth token is not valid"}}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":4102444800000,"token":{"exp":"4102444800"}}`),
				fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/cached-failover"}}}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/cached-failover.jpg"}]}`),
				fireFlyImageHTTPResponse(http.StatusOK, `cached-failover-image`),
				fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
			}}
			account := testFireFlyImageAccount()
			svc := testFireFlyImageService(upstream, "https://firefly-native.test")
			repo := svc.settingService.settingRepo.(*fireFlyTestSettingRepo)
			repo.setValue(SettingKeyFireFlySessionPoolMode, tc.mode)
			proxyURL := "http://user:pass@127.0.0.1:8080"
			poolKey := fireFlyAnonymousAccountPoolKey(account.ID)
			if tc.mode == FireFlySessionPoolModeGlobalProxy {
				poolKey = fireFlyAnonymousProxyPoolKey(proxyURL)
			}
			for _, id := range []string{"cached-a", "cached-b", "cached-c"} {
				svc.fireFlyAnonymousPool.sessions[poolKey] = append(svc.fireFlyAnonymousPool.sessions[poolKey], testFireFlyWarmPoolSession(t, id, proxyURL))
			}

			result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

			require.Nil(t, result)
			require.Error(t, err)
			var terminalCause *FireFlyImageUpstreamError
			require.ErrorAs(t, fireFlyImageSubmitTerminalCause(err), &terminalCause)
			require.Equal(t, http.StatusUnauthorized, terminalCause.StatusCode)
			require.Len(t, upstream.requests, 2)
			require.Equal(t, "/ims/validate_token/v1", upstream.requests[0].URL.Path)
			require.Equal(t, "Bearer ims-cached-a", upstream.requests[1].Header.Get("Authorization"))
			remainingTokens := make([]string, 0, len(svc.fireFlyAnonymousPool.sessions[poolKey]))
			for _, remaining := range svc.fireFlyAnonymousPool.sessions[poolKey] {
				remainingTokens = append(remainingTokens, remaining.AccessToken)
			}
			require.ElementsMatch(t, []string{"ims-cached-b", "ims-cached-c"}, remainingTokens, "invalid current session must be evicted without taking another session")
			require.Len(t, upstream.responses, 5, "submit 401 must stop before another validation, mint, or submit")
		})
	}
}

func TestForwardOpenAIImageToFireFlyCachedSession401StopsAfterTwoRouteAttempts(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode string
	}{
		{name: "account pool", mode: FireFlySessionPoolModeAccount},
		{name: "global proxy pool", mode: FireFlySessionPoolModeGlobalProxy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withTestFireFlyBFPDeviceMinter(t)
			upstream := &httpUpstreamRecorder{responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":4102444800000,"token":{"exp":"4102444800"}}`),
				fireFlyImageHTTPResponse(http.StatusUnauthorized, `{"error":{"message":"Oauth token is not valid"}}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":4102444800000,"token":{"exp":"4102444800"}}`),
				fireFlyImageHTTPResponse(http.StatusUnauthorized, `{"error":{"message":"Oauth token is not valid"}}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-unexpected-fresh","guestId":"guest-unexpected-fresh","expires_in":3600}`),
			}}
			account := testFireFlyImageAccount()
			svc := testFireFlyImageService(upstream, "https://firefly-native.test")
			repo := svc.settingService.settingRepo.(*fireFlyTestSettingRepo)
			repo.setValue(SettingKeyFireFlySessionPoolMode, tc.mode)
			proxyURL := "http://user:pass@127.0.0.1:8080"
			poolKey := fireFlyAnonymousAccountPoolKey(account.ID)
			if tc.mode == FireFlySessionPoolModeGlobalProxy {
				poolKey = fireFlyAnonymousProxyPoolKey(proxyURL)
			}
			for _, id := range []string{"cached-a", "cached-b", "cached-c"} {
				svc.fireFlyAnonymousPool.sessions[poolKey] = append(svc.fireFlyAnonymousPool.sessions[poolKey], testFireFlyWarmPoolSession(t, id, proxyURL))
			}

			result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

			require.Nil(t, result)
			require.Error(t, err)
			terminalCause := fireFlyImageSubmitTerminalCause(err)
			require.True(t, isFireFlySessionAuthInvalidError(terminalCause))
			require.Len(t, upstream.requests, 2)
			require.Equal(t, "/ims/validate_token/v1", upstream.requests[0].URL.Path)
			require.Equal(t, "Bearer ims-cached-a", upstream.requests[1].Header.Get("Authorization"))
			require.Len(t, upstream.responses, 3, "route must stop before taking another cached session or minting a fresh session")
			require.Len(t, svc.fireFlyAnonymousPool.sessions[poolKey], 2)
			remainingTokens := []string{svc.fireFlyAnonymousPool.sessions[poolKey][0].AccessToken, svc.fireFlyAnonymousPool.sessions[poolKey][1].AccessToken}
			require.ElementsMatch(t, []string{"ims-cached-b", "ims-cached-c"}, remainingTokens)
		})
	}
}

func TestOpenAIGatewayFireFlyGlobalProxyPrefersReadyAssignedMember(t *testing.T) {
	members := adminAccountProxyPoolMembers(9, 2)
	members[0].NormalizedURL = "http://firefly-cold.example:8080"
	members[1].NormalizedURL = "http://firefly-hot.example:8080"
	cache := newAdminAccountProxyPoolCache()
	resolver := NewProxyResolverWithAssignmentCache(&adminAccountProxyPoolMemberRepo{members: members}, nil, cache)
	settingsRepo := newFireFlyTestSettingRepo()
	settingsRepo.setValue(SettingKeyFireFlySessionPoolMode, FireFlySessionPoolModeGlobalProxy)
	pool := NewFireFlyAnonymousPool()
	pool.sessions[fireFlyAnonymousProxyPoolKey(members[1].NormalizedURL)] = []*FireFlyAnonymousSession{
		testFireFlyWarmPoolSession(t, "gateway-hot", members[1].NormalizedURL),
	}
	svc := &OpenAIGatewayService{
		proxyResolver:        resolver,
		settingService:       newFireFlyTestSettingService(settingsRepo),
		fireFlyAnonymousPool: pool,
	}
	account := adminAccountProxyPoolAccount(42, 9, 2)
	account.Platform = PlatformOpenAI
	account.Type = AccountTypeFireFly

	t.Run("immediate admission", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), ctxkey.RequestID, "firefly-immediate-hot")
		selection, err := svc.newSelectionResult(ctx, account, true, nil, nil)
		require.NoError(t, err)
		require.True(t, selection.Acquired)
		require.NotNil(t, selection.ReleaseFunc)
		state, err := cache.GetRequest(ctx, 9, 42, "firefly-immediate-hot")
		require.NoError(t, err)
		require.NotNil(t, state)
		require.Equal(t, members[1].ID, state.MemberID)
		cached, err := pool.AcquireSessionWithOptions(ctx, account, nil, members[1].NormalizedURL, FireFlySessionPoolModeGlobalProxy, func(context.Context, *FireFlyAnonymousDevice, int, string) (*FireFlyAnonymousSession, error) {
			t.Fatal("ready proxy bucket should not mint a new session")
			return nil, nil
		})
		require.NoError(t, err)
		require.True(t, cached.CacheHit)
		pool.ReleaseSessionWithReleaseOptions(account.ID, cached, FireFlyAnonymousSessionReleaseOptions{Mode: FireFlySessionPoolModeGlobalProxy, SkipConsume: true})
		selection.ReleaseFunc()
	})

	t.Run("queued proxy slot", func(t *testing.T) {
		selection, err := svc.newSelectionResult(context.Background(), account, false, nil, &AccountWaitPlan{AccountID: account.ID})
		require.NoError(t, err)
		require.False(t, selection.Acquired)
		require.NotNil(t, selection.WaitPlan)
		require.NotNil(t, selection.WaitPlan.AcquireProxySlot)
		ctx := context.WithValue(context.Background(), ctxkey.RequestID, "firefly-queued-hot")
		acquired, release, err := selection.WaitPlan.AcquireProxySlot(ctx)
		require.NoError(t, err)
		require.True(t, acquired)
		require.NotNil(t, release)
		state, err := cache.GetRequest(ctx, 9, 42, "firefly-queued-hot")
		require.NoError(t, err)
		require.NotNil(t, state)
		require.Equal(t, members[1].ID, state.MemberID)
		release()
	})
}

func TestOpenAIGatewayFireFlyHotHintNoopOutsideGlobalProxy(t *testing.T) {
	members := adminAccountProxyPoolMembers(9, 2)
	members[0].NormalizedURL = "http://firefly-default.example:8080"
	members[1].NormalizedURL = "http://firefly-hot-account-mode.example:8080"
	cache := newAdminAccountProxyPoolCache()
	resolver := NewProxyResolverWithAssignmentCache(&adminAccountProxyPoolMemberRepo{members: members}, nil, cache)
	settingsRepo := newFireFlyTestSettingRepo()
	settingsRepo.setValue(SettingKeyFireFlySessionPoolMode, FireFlySessionPoolModeAccount)
	pool := NewFireFlyAnonymousPool()
	pool.sessions[fireFlyAnonymousProxyPoolKey(members[1].NormalizedURL)] = []*FireFlyAnonymousSession{
		testFireFlyWarmPoolSession(t, "gateway-account-mode", members[1].NormalizedURL),
	}
	svc := &OpenAIGatewayService{
		proxyResolver:        resolver,
		settingService:       newFireFlyTestSettingService(settingsRepo),
		fireFlyAnonymousPool: pool,
	}
	account := adminAccountProxyPoolAccount(42, 9, 2)
	account.Platform = PlatformOpenAI
	account.Type = AccountTypeFireFly
	ctx := context.WithValue(context.Background(), ctxkey.RequestID, "firefly-account-mode")

	selection, err := svc.newSelectionResult(ctx, account, true, nil, nil)

	require.NoError(t, err)
	require.True(t, selection.Acquired)
	state, err := cache.GetRequest(ctx, 9, 42, "firefly-account-mode")
	require.NoError(t, err)
	require.NotNil(t, state)
	require.Equal(t, members[0].ID, state.MemberID)
	selection.ReleaseFunc()
}

func TestFireFlyAcquireSessionWarmPoolRefillsOnlyCurrentAndAssignedProxyURLs(t *testing.T) {
	members := adminAccountProxyPoolMembers(9, 3)
	members[0].NormalizedURL = "http://firefly-current.example:8080"
	members[1].NormalizedURL = "http://firefly-assigned.example:8080"
	members[2].NormalizedURL = "http://firefly-unassigned.example:8080"
	cache := newAdminAccountProxyPoolCache()
	cache.members[[2]int64{9, 42}] = []int64{members[0].ID, members[1].ID}
	resolver := NewProxyResolverWithAssignmentCache(&adminAccountProxyPoolMemberRepo{members: members}, nil, cache)
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":4102444800000,"token":{"exp":"4102444800"}}`)}
	client := NewFireFlyImageClient(upstream, resolver)
	pool := NewFireFlyAnonymousPool()
	pool.sessions[fireFlyAnonymousProxyPoolKey(members[0].NormalizedURL)] = []*FireFlyAnonymousSession{
		testFireFlyWarmPoolSession(t, "assigned-refill", members[0].NormalizedURL),
	}
	account := adminAccountProxyPoolAccount(42, 9, 2)
	account.Platform = PlatformOpenAI
	account.Type = AccountTypeFireFly
	settings := &FireFlySettings{
		SessionPoolMode:                FireFlySessionPoolModeGlobalProxy,
		SessionWarmPoolEnabled:         true,
		SessionWarmPoolTargetReady:     0,
		SessionWarmPoolLowWatermark:    0,
		SessionWarmPoolPerProxyTarget:  1,
		SessionWarmPoolRefillBatchSize: 1,
	}
	ctx := withFireFlyFixedProxyURL(context.Background(), members[0].NormalizedURL)

	session, err := client.AcquireSession(ctx, pool, account, settings, members[0].NormalizedURL)

	require.NoError(t, err)
	require.NotNil(t, session)
	require.Eventually(t, func() bool { return cache.getAccountMembersCallCount() == 1 }, time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool {
		known := pool.KnownProxyURLs(time.Now())
		return len(known) == 2 && slices.Contains(known, members[0].NormalizedURL) && slices.Contains(known, members[1].NormalizedURL)
	}, time.Second, 10*time.Millisecond)
	require.NotContains(t, pool.KnownProxyURLs(time.Now()), members[2].NormalizedURL)
}

func TestFireFlyAcquireSessionAccountModeSkipsAssignedProxyURLQuery(t *testing.T) {
	members := adminAccountProxyPoolMembers(9, 2)
	members[0].NormalizedURL = "http://firefly-account-current.example:8080"
	members[1].NormalizedURL = "http://firefly-account-assigned.example:8080"
	cache := newAdminAccountProxyPoolCache()
	cache.members[[2]int64{9, 42}] = []int64{members[0].ID, members[1].ID}
	resolver := NewProxyResolverWithAssignmentCache(&adminAccountProxyPoolMemberRepo{members: members}, nil, cache)
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":4102444800000,"token":{"exp":"4102444800"}}`)}
	client := NewFireFlyImageClient(upstream, resolver)
	pool := NewFireFlyAnonymousPool()
	pool.sessions[fireFlyAnonymousAccountPoolKey(42)] = []*FireFlyAnonymousSession{
		testFireFlyWarmPoolSession(t, "account-mode-no-assigned-refill", members[0].NormalizedURL),
	}
	account := adminAccountProxyPoolAccount(42, 9, 2)
	account.Platform = PlatformOpenAI
	account.Type = AccountTypeFireFly
	settings := &FireFlySettings{
		SessionPoolMode:                FireFlySessionPoolModeAccount,
		SessionWarmPoolEnabled:         true,
		SessionWarmPoolTargetReady:     1,
		SessionWarmPoolLowWatermark:    1,
		SessionWarmPoolPerProxyTarget:  1,
		SessionWarmPoolRefillBatchSize: 1,
	}
	ctx := withFireFlyFixedProxyURL(context.Background(), members[0].NormalizedURL)

	session, err := client.AcquireSession(ctx, pool, account, settings, members[0].NormalizedURL)

	require.NoError(t, err)
	require.NotNil(t, session)
	require.Equal(t, 0, cache.getAccountMembersCallCount())
	require.NotContains(t, pool.KnownProxyURLs(time.Now()), members[1].NormalizedURL)
}

func TestFireFlyAcquireSessionAssignedProxyURLQueryFailureIsFailOpen(t *testing.T) {
	members := adminAccountProxyPoolMembers(9, 1)
	members[0].NormalizedURL = "http://firefly-query-fail.example:8080"
	cache := newAdminAccountProxyPoolCache()
	cache.getMembersErr = errors.New("assigned proxy URLs unavailable")
	resolver := NewProxyResolverWithAssignmentCache(&adminAccountProxyPoolMemberRepo{members: members}, nil, cache)
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":4102444800000,"token":{"exp":"4102444800"}}`)}
	client := NewFireFlyImageClient(upstream, resolver)
	pool := NewFireFlyAnonymousPool()
	pool.sessions[fireFlyAnonymousProxyPoolKey(members[0].NormalizedURL)] = []*FireFlyAnonymousSession{
		testFireFlyWarmPoolSession(t, "assigned-refill-fail-open", members[0].NormalizedURL),
	}
	account := adminAccountProxyPoolAccount(42, 9, 2)
	account.Platform = PlatformOpenAI
	account.Type = AccountTypeFireFly
	settings := &FireFlySettings{
		SessionPoolMode:                FireFlySessionPoolModeGlobalProxy,
		SessionWarmPoolEnabled:         true,
		SessionWarmPoolTargetReady:     0,
		SessionWarmPoolLowWatermark:    0,
		SessionWarmPoolPerProxyTarget:  1,
		SessionWarmPoolRefillBatchSize: 1,
	}
	ctx := withFireFlyFixedProxyURL(context.Background(), members[0].NormalizedURL)

	session, err := client.AcquireSession(ctx, pool, account, settings, members[0].NormalizedURL)

	require.NoError(t, err)
	require.NotNil(t, session)
	require.Eventually(t, func() bool { return cache.getAccountMembersCallCount() == 1 }, time.Second, 10*time.Millisecond)
	require.Equal(t, []string{members[0].NormalizedURL}, pool.KnownProxyURLs(time.Now()))
}

func TestForwardOpenAIImageToFireFlyWarmPoolRefillFillsProxyBucketToTarget(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &fireFlyWarmPoolLifecycleUpstream{
		responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":4102444800000,"token":{"exp":"4102444800"}}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/warm"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/warm.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `warm-image`),
		},
	}
	defer upstream.releaseWarmup()
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	repo := svc.settingService.settingRepo.(*fireFlyTestSettingRepo)
	repo.setValue(SettingKeyFireFlySessionPoolMode, FireFlySessionPoolModeGlobalProxy)
	repo.setValue(SettingKeyFireFlySessionWarmPoolEnabled, "true")
	repo.setValue(SettingKeyFireFlySessionWarmPoolTargetReady, "4")
	repo.setValue(SettingKeyFireFlySessionWarmPoolLowWatermark, "4")
	repo.setValue(SettingKeyFireFlySessionWarmPoolPerProxyTarget, "4")
	repo.setValue(SettingKeyFireFlySessionWarmPoolRefillBatchSize, "3")
	account := testFireFlyImageAccount()
	proxyURL := "http://user:pass@127.0.0.1:8080"
	readySession := testFireFlyWarmPoolSession(t, "ready", proxyURL)
	svc.fireFlyAnonymousPool.sessions[fireFlyAnonymousProxyPoolKey(proxyURL)] = []*FireFlyAnonymousSession{readySession}

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, upstream.waitWarmupStarted(time.Second), "request should trigger async warm refill")
	require.NotNil(t, result, "main request must complete while warmup is still blocked")
	upstream.releaseWarmup()
	require.Eventually(t, func() bool {
		stats := svc.fireFlyAnonymousPool.Stats(time.Now())
		return stats.ReadySessionsByProxyURL[proxyURL] == 4 && stats.WarmupFlights == 0
	}, time.Second, 10*time.Millisecond)
	require.Equal(t, 4, svc.fireFlyAnonymousPool.Stats(time.Now()).ReadySessionsByProxyURL[proxyURL])
}

func TestForwardOpenAIImageToFireFlyWarmPoolDisabledGlobalProxyDoesNotRefill(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &fireFlyWarmPoolLifecycleUpstream{
		responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":4102444800000,"token":{"exp":"4102444800"}}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/warm-disabled"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/warm-disabled.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `warm-disabled-image`),
		},
	}
	defer upstream.releaseWarmup()
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	repo := svc.settingService.settingRepo.(*fireFlyTestSettingRepo)
	repo.setValue(SettingKeyFireFlySessionPoolMode, FireFlySessionPoolModeGlobalProxy)
	repo.setValue(SettingKeyFireFlySessionWarmPoolEnabled, "false")
	repo.setValue(SettingKeyFireFlySessionWarmPoolTargetReady, "4")
	repo.setValue(SettingKeyFireFlySessionWarmPoolLowWatermark, "4")
	repo.setValue(SettingKeyFireFlySessionWarmPoolPerProxyTarget, "4")
	repo.setValue(SettingKeyFireFlySessionWarmPoolRefillBatchSize, "3")
	account := testFireFlyImageAccount()
	proxyURL := "http://user:pass@127.0.0.1:8080"
	readySession := testFireFlyWarmPoolSession(t, "ready-disabled", proxyURL)
	svc.fireFlyAnonymousPool.sessions[fireFlyAnonymousProxyPoolKey(proxyURL)] = []*FireFlyAnonymousSession{readySession}

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Never(t, func() bool { return upstream.warmupStarted() }, 100*time.Millisecond, 10*time.Millisecond)
	stats := svc.fireFlyAnonymousPool.Stats(time.Now())
	require.Zero(t, stats.WarmupFlights)
	require.Equal(t, 1, stats.ReadySessionsByProxyURL[proxyURL])
	require.NotEqual(t, 4, stats.ReadySessionsByProxyURL[proxyURL], "disabled warm pool must not refill proxy bucket to target")
	for _, req := range upstream.requestsSnapshot() {
		require.False(t, req.URL.Hostname() == "adobeid-na1.services.adobe.com" && req.URL.Path == "/ims/check/v6/token", "ready session should satisfy the main request without background minting")
	}
}

func TestForwardOpenAIImageToFireFlyWarmPoolAccountModeDoesNotRefill(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &fireFlyWarmPoolLifecycleUpstream{
		requestTokenResponses: 1,
		responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-request","guestId":"guest-request","expires_in":7200}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/warm-account"}}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/warm-account.jpg"}]}`),
			fireFlyImageHTTPResponse(http.StatusOK, `warm-account-image`),
		},
	}
	defer upstream.releaseWarmup()
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	repo := svc.settingService.settingRepo.(*fireFlyTestSettingRepo)
	repo.setValue(SettingKeyFireFlySessionPoolMode, FireFlySessionPoolModeAccount)
	repo.setValue(SettingKeyFireFlySessionWarmPoolEnabled, "true")
	repo.setValue(SettingKeyFireFlySessionWarmPoolTargetReady, "3")
	repo.setValue(SettingKeyFireFlySessionWarmPoolLowWatermark, "3")
	repo.setValue(SettingKeyFireFlySessionWarmPoolPerProxyTarget, "3")
	repo.setValue(SettingKeyFireFlySessionWarmPoolRefillBatchSize, "3")
	account := testFireFlyImageAccount()

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Never(t, func() bool { return upstream.warmupStarted() }, 100*time.Millisecond, 10*time.Millisecond)
	stats := svc.fireFlyAnonymousPool.Stats(time.Now())
	require.Zero(t, stats.WarmupFlights)
	require.Empty(t, stats.ReadySessionsByProxyURL)
	require.Equal(t, 1, stats.ReadySessionsByAccount[account.ID])
}

func TestForwardOpenAIImageToFireFlyQuotaSyncReusesCachedAnonymousSessionToken(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	firstToken := fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-a","guestId":"guest-a","expires_in":3600}`)
	firstToken.Header.Add("Set-Cookie", "gds=sess-a; Path=/; HttpOnly")
	firstSubmit := fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/first-body"}}}`)
	firstSubmit.Header.Set("x-override-status-link", "https://poll.example.test/result/first-header")
	secondSubmit := fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/second-body"}}}`)
	secondSubmit.Header.Set("x-override-status-link", "https://poll.example.test/result/second-header")
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		firstToken,
		firstSubmit,
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/first.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `first-image`),
		fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
		fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":4102444800000,"token":{"exp":"4102444800"}}`),
		secondSubmit,
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/second.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `second-image`),
		fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(2, 5)),
	}}
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	account := testFireFlyImageAccount()
	account.Credentials[fireFlyAnonymousCredentialCountKey] = 5
	device := testFireFlyAnonymousDevice()
	device.UsesRemaining = 5
	svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

	first, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")
	require.NoError(t, err)
	require.NotNil(t, first)
	require.Equal(t, 4, svc.fireFlyAnonymousPool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)][0].Device.UsesRemaining)

	second, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")
	require.NoError(t, err)
	require.NotNil(t, second)

	require.Len(t, upstream.requests, 10)
	require.Equal(t, defaultFireFlyIMSTokenURL, upstream.requests[0].URL.String())
	require.Equal(t, "/v2/3p-images/generate-async", upstream.requests[1].URL.Path)
	require.Equal(t, "https://poll.example.test/result/first-header", upstream.requests[2].URL.String())
	require.Equal(t, "https://cdn.example.test/first.jpg", upstream.requests[3].URL.String())
	require.Equal(t, "/v1/feature-auth-profile", upstream.requests[4].URL.Path)
	require.Equal(t, "/ims/validate_token/v1", upstream.requests[5].URL.Path)
	require.Equal(t, "/v2/3p-images/generate-async", upstream.requests[6].URL.Path)
	require.Equal(t, "https://poll.example.test/result/second-header", upstream.requests[7].URL.String())
	require.Equal(t, "https://cdn.example.test/second.jpg", upstream.requests[8].URL.String())
	require.Equal(t, "/v1/feature-auth-profile", upstream.requests[9].URL.Path)
	require.Equal(t, "Bearer ims-token-a", upstream.requests[6].Header.Get("Authorization"), "second request should reuse cached session token instead of minting a new token")
	require.Equal(t, 3, svc.fireFlyAnonymousPool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)][0].Device.UsesRemaining)
}

func TestForwardOpenAIImageToFireFlyQuotaExhaustedDropsAnonymousSession(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	submitResp := fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/quota-empty-body"}}}`)
	submitResp.Header.Set("x-override-status-link", "https://poll.example.test/result/quota-empty-header")
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","guestId":"guest-quota-empty","expires_in":3600}`),
		submitResp,
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/quota-empty.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `quota-empty-image`),
		fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(5, 5)),
	}}
	device := testFireFlyAnonymousDevice()
	device.UsesRemaining = 5
	account := testFireFlyImageAccount()
	account.Credentials[fireFlyAnonymousCredentialCountKey] = 5
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, device)

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Len(t, upstream.requests, 5)
	require.Equal(t, "https://poll.example.test/result/quota-empty-header", upstream.requests[2].URL.String())
	require.Equal(t, "/v1/feature-auth-profile", upstream.requests[4].URL.Path)
	require.Zero(t, device.UsesRemaining)
	stats := svc.fireFlyAnonymousPool.Stats(time.Now())
	require.Zero(t, stats.ReadySessions)
	require.Zero(t, stats.ReadyDevices)
}

func TestForwardOpenAIImageToFireFlyQuotaSyncFailureFallsBackToLegacyConsume(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	for _, tc := range []struct {
		name      string
		quotaResp *http.Response
	}{
		{name: "feature auth profile 5xx", quotaResp: fireFlyImageHTTPResponse(http.StatusInternalServerError, `{"error":"quota unavailable"}`)},
		{name: "feature auth profile malformed body", quotaResp: fireFlyImageHTTPResponse(http.StatusOK, `{"features":[{"selectedResource":{"resourceType":"other"}}]}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			submitResp := fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/quota-fallback-body"}}}`)
			submitResp.Header.Set("x-override-status-link", "https://poll.example.test/result/quota-fallback-header")
			upstream := &httpUpstreamRecorder{responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":4102444800000,"token":{"exp":"4102444800"}}`),
				submitResp,
				fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/quota-fallback.jpg"}]}`),
				fireFlyImageHTTPResponse(http.StatusOK, `quota-fallback-image`),
				tc.quotaResp,
			}}
			account := testFireFlyImageAccount()
			account.Credentials[fireFlyAnonymousCredentialCountKey] = 5
			device := testFireFlyAnonymousDevice()
			device.UsesRemaining = 5
			session, sessionErr := newFireFlyAnonymousSession(device, &FireFlyToken{
				AccessToken:  "ims-cached-quota-fallback",
				GuestID:      "guest-quota-fallback",
				ExpiresAt:    time.Now().Add(time.Hour),
				CookieHeader: "gds=quota-fallback",
			}, device.ProxyURL)
			require.NoError(t, sessionErr)
			device.UsesRemaining = 5
			markFireFlyAnonymousSessionLeaseAccount(session, account.ID)
			svc := testFireFlyImageService(upstream, "https://firefly-native.test")
			svc.fireFlyAnonymousPool = NewFireFlyAnonymousPool()
			svc.fireFlyAnonymousPool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{session}

			result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

			require.NoError(t, err)
			require.NotNil(t, result)
			require.Len(t, upstream.requests, 5)
			require.Equal(t, "/ims/validate_token/v1", upstream.requests[0].URL.Path)
			require.Empty(t, upstream.requests[0].Header.Get("Authorization"))
			require.Equal(t, "/v2/3p-images/generate-async", upstream.requests[1].URL.Path)
			require.Equal(t, "Bearer ims-cached-quota-fallback", upstream.requests[1].Header.Get("Authorization"))
			require.Equal(t, "https://poll.example.test/result/quota-fallback-header", upstream.requests[2].URL.String())
			require.Equal(t, "/v1/feature-auth-profile", upstream.requests[4].URL.Path)
			require.Equal(t, 4, device.UsesRemaining, "quota query failure should fail open but conservatively consume one legacy use from the cached quota-synced budget")
			stats := svc.fireFlyAnonymousPool.Stats(time.Now())
			require.Equal(t, 1, stats.ReadySessions)
			require.Equal(t, 1, stats.ReadyDevices)
			require.Equal(t, 4, svc.fireFlyAnonymousPool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)][0].Device.UsesRemaining)
		})
	}
}

func TestForwardOpenAIImageToFireFlyResolvesProxyPoolMember(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/pool"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/generated-pool.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `generated-pool`),
	}}
	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}})
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = resolver
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount}
	account.ProxyID = &account.Proxy.ID

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, []string{
		"http://pool-firefly.example:8080",
		"http://pool-firefly.example:8080",
		"http://pool-firefly.example:8080",
		"",
		"http://pool-firefly.example:8080",
	}, upstream.proxyURLs)
	stored, err := svc.fireFlyAnonymousPool.AcquireWithProxyURL(account, &FireFlySettings{DeviceTTLSeconds: 45}, "http://pool-firefly.example:8080")
	require.NoError(t, err)
	require.Equal(t, "http://pool-firefly.example:8080", stored.ProxyURL)
}

func TestForwardOpenAIImageToFireFlyProxyPoolSwitchesAfterReferenceUploadTimeoutExhaustion(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	baseUpstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-after-proxy-switch","mediaType":"image/png"}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/upload-proxy-switch"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/upload-proxy-switch.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `upload-proxy-switch-image`),
	}}
	upstream := &retryingFireFlyUploadUpstream{
		httpUpstreamRecorder: baseUpstream,
		failUploads:          fireFlyReferenceUploadMaxAttempts,
	}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = NewProxyResolver(repo)
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolFailThreshold: 2, PoolRecoverySeconds: 60}
	account.ProxyID = &account.Proxy.ID

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, &OpenAIImageTask{
		Downstream:     OpenAIImageProtocolImages,
		Model:          "imagen-4",
		Prompt:         "upload reference after proxy switch",
		Endpoint:       openAIImagesEditsEndpoint,
		InputImageURLs: []string{"data:image/png;base64," + base64.StdEncoding.EncodeToString(testFireFlyPNGBytes(t))},
		ResponseFormat: "b64_json",
		N:              1,
	}, "")

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, fireFlyReferenceUploadMaxAttempts+1, upstream.uploadCalls)
	require.Len(t, upstream.uploadProxyURLs, fireFlyReferenceUploadMaxAttempts+1)
	firstProxyURL := upstream.uploadProxyURLs[0]
	for _, proxyURL := range upstream.uploadProxyURLs[:fireFlyReferenceUploadMaxAttempts] {
		require.Equal(t, firstProxyURL, proxyURL)
	}
	require.NotEqual(t, firstProxyURL, upstream.uploadProxyURLs[fireFlyReferenceUploadMaxAttempts])
	require.Len(t, repo.failures, 1)
	require.Len(t, fireFlyRecordedRequestsMatching(baseUpstream, func(req *http.Request) bool {
		return req.URL.Path == "/v2/3p-images/generate-async"
	}), 1, "reference upload proxy failover must not replay the generation submit")
}

func TestForwardOpenAIImageToFireFlyArtifactFailureDoesNotReplayFiveRoundsAcrossProxyPool(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	responses := []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/artifact-pool-failure"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/artifact-pool-failure.jpg"}]}`),
	}
	for i := 0; i < fireFlyDownloadArtifactMaxRounds*2; i++ {
		responses = append(responses, fireFlyImageHTTPResponse(http.StatusBadGateway, `{"message":"artifact unavailable"}`))
	}
	upstream := &httpUpstreamRecorder{responses: responses}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = resolver
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolFailThreshold: 2}
	account.ProxyID = &account.Proxy.ID

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.Nil(t, result)
	require.Error(t, err)
	require.True(t, isFireFlyDownloadArtifactError(err))
	const downloadRequestStart = 3
	require.Len(t, upstream.requests, downloadRequestStart+fireFlyDownloadArtifactMaxRounds*2)
	firstProxyURL := upstream.proxyURLs[0]
	require.NotEmpty(t, firstProxyURL)
	requireFireFlyProxyURLs(t, upstream.proxyURLs[:downloadRequestStart], firstProxyURL)
	for i, got := range upstream.proxyURLs[downloadRequestStart:] {
		want := ""
		if i%2 == 1 {
			want = firstProxyURL
		}
		require.Equal(t, want, got)
	}
	require.Equal(t, 1, repo.listCalls, "outer proxy pool must resolve only the original route member")
	require.Empty(t, repo.failures, "artifact marker must prevent outer proxy-pool failover")
	require.Empty(t, repo.successes, "failed artifact download must not report the proxy attempt as successful")
}

func TestForwardOpenAIImageToFireFlyProxyPoolSwitchesBFPCaptureNetworkError(t *testing.T) {
	var bfpProxyMu sync.Mutex
	var bfpProxyURLs []string
	var bfpCalls atomic.Int64
	t.Cleanup(setFireFlyBFPDeviceMinterForTest(func(ctx context.Context, usesRemaining int, proxyURL string, _ *FireFlySettings) (*FireFlyAnonymousDevice, error) {
		_ = ctx
		bfpProxyMu.Lock()
		bfpProxyURLs = append(bfpProxyURLs, proxyURL)
		bfpProxyMu.Unlock()
		if bfpCalls.Add(1) == 1 {
			return nil, fmt.Errorf("firefly bfp capture: %w", &url.Error{Op: "Post", URL: fireFlyBFPEndpoint, Err: io.ErrUnexpectedEOF})
		}
		now := time.Now()
		return &FireFlyAnonymousDevice{FP: "fp-b", ARP: buildFireFlyARPWithSID("forter-b", "", "00000000-0000-4000-8000-00000000000b"), ForterID: "forter-b", UsesRemaining: usesRemaining, MintedAt: now, ProxyURL: strings.TrimSpace(proxyURL)}, nil
	}))
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-b","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/bfp-switch"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/generated-bfp-switch.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `generated-bfp-switch`),
	}}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = resolver
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60}
	account.ProxyID = &account.Proxy.ID

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.NoError(t, err)
	require.NotNil(t, result)
	bfpProxyMu.Lock()
	capturedBFPProxyURLs := append([]string(nil), bfpProxyURLs...)
	bfpProxyMu.Unlock()
	require.Len(t, capturedBFPProxyURLs, 2)
	require.ElementsMatch(t, []string{"http://pool-firefly-a.example:8080", "http://pool-firefly-b.example:8080"}, capturedBFPProxyURLs)
	require.NotEqual(t, capturedBFPProxyURLs[0], capturedBFPProxyURLs[1], "network failure must switch to the other pool member")
	require.Len(t, repo.failures, 1)
	require.Equal(t, fireFlyProxyPoolMemberIDForURL(t, repo.members, capturedBFPProxyURLs[0]), repo.failures[0].MemberID)
}

func TestForwardOpenAIImageToFireFlyProxyPoolSwitchesToken429WhenProxyIDMissing(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"Quota for IP was exceeded."}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-b","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/pool-token-b"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/generated-token-pool.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `generated-token-pool`),
	}}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = resolver
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolFailThreshold: 3, PoolRecoverySeconds: 60}
	account.ProxyID = nil

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Len(t, repo.failures, 1)
	require.Len(t, resolver.Telemetry().Logs(42, 10), 1)
	require.Len(t, upstream.proxyURLs, 6)
	firstProxyURL, secondProxyURL := upstream.proxyURLs[0], upstream.proxyURLs[1]
	require.ElementsMatch(t, []string{"http://pool-firefly-a.example:8080", "http://pool-firefly-b.example:8080"}, []string{firstProxyURL, secondProxyURL})
	require.NotEqual(t, firstProxyURL, secondProxyURL)
	require.Equal(t, fireFlyProxyPoolMemberIDForURL(t, repo.members, firstProxyURL), repo.failures[0].MemberID)
	require.Equal(t, http.StatusTooManyRequests, repo.failures[0].StatusCode)
	require.Equal(t, []string{secondProxyURL, secondProxyURL, secondProxyURL, "", secondProxyURL}, upstream.proxyURLs[1:])
}

func TestForwardOpenAIImageToFireFlyProxyPoolSwitchesToken429BeforeAccountFailover(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited while minting token"}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-b","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/pool-token-b"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/generated-token-pool.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `generated-token-pool`),
	}}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = resolver
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60}
	account.ProxyID = &account.Proxy.ID

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Len(t, repo.failures, 1)
	require.Equal(t, http.StatusTooManyRequests, repo.failures[0].StatusCode)
	require.Len(t, upstream.proxyURLs, 6)
	firstProxyURL, secondProxyURL := upstream.proxyURLs[0], upstream.proxyURLs[1]
	require.ElementsMatch(t, []string{"http://pool-firefly-a.example:8080", "http://pool-firefly-b.example:8080"}, []string{firstProxyURL, secondProxyURL})
	require.NotEqual(t, firstProxyURL, secondProxyURL)
	require.Equal(t, fireFlyProxyPoolMemberIDForURL(t, repo.members, firstProxyURL), repo.failures[0].MemberID)
	require.Equal(t, []string{secondProxyURL, secondProxyURL, secondProxyURL, "", secondProxyURL}, upstream.proxyURLs[1:])
	require.Equal(t, defaultFireFlyIMSTokenURL, upstream.requests[0].URL.String())
	require.Equal(t, defaultFireFlyIMSTokenURL, upstream.requests[1].URL.String())
	require.Equal(t, "/v1/feature-auth-profile", upstream.requests[5].URL.Path)
}

func TestForwardOpenAIImageToFireFlyProxyPoolRebindsSameSessionOnStage429(t *testing.T) {
	png := testFireFlyPNGBytes(t)
	tests := []struct {
		name           string
		task           *OpenAIImageTask
		responses      []*http.Response
		stageMatch     func(*http.Request) bool
		stageRequests  int
		terminalSubmit bool
		assert         func(*testing.T, *httpUpstreamRecorder, *OpenAIImageTask)
	}{
		{
			name: "upload",
			task: func() *OpenAIImageTask {
				task := fireFlyGenerationTask()
				task.Endpoint = openAIImagesEditsEndpoint
				imageURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
				secondPNG := append(append([]byte(nil), png...), 0)
				secondImageURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(secondPNG)
				task.InputImageURLs = []string{imageURL, secondImageURL}
				return task
			}(),
			responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-stage","guestId":"guest-stage","expires_in":3600}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-completed","mediaType":"image/png"}`),
				fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited while uploading"}}`),
				fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited while uploading"}}`),
				fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited while uploading"}}`),
				fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited while uploading"}}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-retried","mediaType":"image/png"}`),
				fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/upload-stage"}}}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/upload-stage.jpg"}]}`),
				fireFlyImageHTTPResponse(http.StatusOK, `upload-stage-image`),
				fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
			},
			stageMatch:    func(req *http.Request) bool { return req.URL.Path == "/v2/storage/image" },
			stageRequests: 6,
			assert: func(t *testing.T, upstream *httpUpstreamRecorder, task *OpenAIImageTask) {
				wantBlobs := []FireFlyReferenceBlob{{ID: "blob-completed", Usage: "subject"}, {ID: "blob-retried", Usage: "subject"}}
				require.Equal(t, wantBlobs, task.fireFlyReferenceBlobs, "completed reference uploads must survive the proxy switch")
				uploadProxyURLs := fireFlyRecordedProxyURLsMatching(upstream, func(req *http.Request) bool { return req.URL.Path == "/v2/storage/image" })
				require.Len(t, uploadProxyURLs, 6)
				for _, proxyURL := range uploadProxyURLs[:5] {
					require.Equal(t, uploadProxyURLs[0], proxyURL, "the completed reference and four retries must reuse the outer proxy")
				}
				require.NotEqual(t, uploadProxyURLs[0], uploadProxyURLs[5])
				submitRequests := fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool { return req.URL.Path == "/v2/3p-images/generate-async" })
				require.Len(t, submitRequests, 1)
				require.Equal(t, "blob-completed", gjson.GetBytes(fireFlyRecordedRequestBody(t, submitRequests[0]), "referenceBlobs.0.id").String())
				require.Equal(t, "blob-retried", gjson.GetBytes(fireFlyRecordedRequestBody(t, submitRequests[0]), "referenceBlobs.1.id").String())
			},
		},
		{
			name: "submit",
			task: fireFlyGenerationTask(),
			responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-stage","guestId":"guest-stage","expires_in":3600}`),
				fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited while submitting"}}`),
				fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/submit-stage"}}}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/submit-stage.jpg"}]}`),
				fireFlyImageHTTPResponse(http.StatusOK, `submit-stage-image`),
				fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
			},
			stageMatch:     func(req *http.Request) bool { return req.URL.Path == "/v2/3p-images/generate-async" },
			terminalSubmit: true,
		},
		{
			name: "poll",
			task: fireFlyGenerationTask(),
			responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-stage","guestId":"guest-stage","expires_in":3600}`),
				fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/poll-stage"}}}`),
				fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited while polling"}}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/poll-stage.jpg"}]}`),
				fireFlyImageHTTPResponse(http.StatusOK, `poll-stage-image`),
				fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
			},
			stageMatch: func(req *http.Request) bool { return req.URL.String() == "https://poll.example.test/result/poll-stage" },
			assert: func(t *testing.T, upstream *httpUpstreamRecorder, _ *OpenAIImageTask) {
				pollRequests := fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool { return req.URL.String() == "https://poll.example.test/result/poll-stage" })
				require.Len(t, pollRequests, 2, "poll retry must reuse the accepted result URL")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			withTestFireFlyBFPDeviceMinter(t)
			upstream := &httpUpstreamRecorder{responses: tc.responses}
			repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
				{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
				{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
				{ID: 24, ProxyID: 42, NormalizedURL: "http://pool-firefly-c.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
			}}
			resolver := NewProxyResolver(repo)
			svc := testFireFlyImageService(upstream, "https://firefly-native.test")
			svc.proxyResolver = resolver
			account := testFireFlyImageAccount()
			account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolFailThreshold: 3, PoolRecoverySeconds: 60}
			account.ProxyID = &account.Proxy.ID
			task := cloneOpenAIImageTask(tc.task)
			task.Downstream = OpenAIImageProtocolResponses
			task.Stream = true
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			writer := NewOpenAIResponsesImageProgressWriter(c, task.Model)
			ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

			result, err := svc.ForwardOpenAIImageToFireFly(c.Request.Context(), account, task, "")

			if tc.terminalSubmit {
				require.Nil(t, result)
				require.Error(t, err)
				var terminalCause *FireFlyImageUpstreamError
				require.ErrorAs(t, fireFlyImageSubmitTerminalCause(err), &terminalCause)
				require.Equal(t, http.StatusTooManyRequests, terminalCause.StatusCode)
				requireFireFlyProxySwitchProgress(t, rec.Body.String(), nil, false)
				require.Empty(t, repo.failures)
				stageRequests := fireFlyRecordedRequestsMatching(upstream, tc.stageMatch)
				require.Len(t, stageRequests, 1)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, result)
			require.NoError(t, WriteOpenAIImageResponsesEgress(c, task, result))
			requireFireFlyProxySwitchProgress(t, rec.Body.String(), [][2]int{{1, 2}}, true)
			require.Len(t, repo.failures, 1)
			require.Equal(t, http.StatusTooManyRequests, repo.failures[0].StatusCode)
			stageRequestCount := tc.stageRequests
			if stageRequestCount == 0 {
				stageRequestCount = 2
			}
			stageRequests := fireFlyRecordedRequestsMatching(upstream, tc.stageMatch)
			require.Len(t, stageRequests, stageRequestCount)
			stageProxyURLs := fireFlyRecordedProxyURLsMatching(upstream, tc.stageMatch)
			require.Len(t, stageProxyURLs, stageRequestCount)
			require.NotEqual(t, stageProxyURLs[len(stageProxyURLs)-2], stageProxyURLs[len(stageProxyURLs)-1], "429 must switch to another configured pool member")
			tokenRequests := fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool { return req.URL.String() == defaultFireFlyIMSTokenURL })
			require.Len(t, tokenRequests, 1, "proxy switching must reuse the original FireFly session")
			for _, req := range upstream.requests {
				if authorization := req.Header.Get("Authorization"); authorization != "" {
					require.Equal(t, "Bearer ims-stage", authorization)
				}
			}
			releasedSessions := svc.fireFlyAnonymousPool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)]
			require.Len(t, releasedSessions, 1)
			finalStageProxyURL := stageProxyURLs[len(stageProxyURLs)-1]
			require.Equal(t, finalStageProxyURL, releasedSessions[0].ProxyURL, "final release must use the rebound proxy")
			require.Equal(t, finalStageProxyURL, releasedSessions[0].Device.ProxyURL)
			require.Equal(t, "ims-stage", releasedSessions[0].AccessToken)
			if tc.assert != nil {
				tc.assert(t, upstream, task)
			}
		})
	}
}

func TestForwardOpenAIImageToFireFlyResponsesReferenceUpload429EmitsIndependentSSEParts(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-upload-429","guestId":"guest-upload-429","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited while uploading"}}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited while uploading"}}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited while uploading"}}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited while uploading"}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-upload-429","mediaType":"image/png"}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/upload-429"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/upload-429.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `upload-429-image`),
		fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
	}}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 24, ProxyID: 42, NormalizedURL: "http://pool-firefly-global-only.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	assignmentCache := &countingProxyPoolAssignmentCache{adminAccountProxyPoolCache: newAdminAccountProxyPoolCache()}
	resolver := NewProxyResolverWithAssignmentCache(repo, nil, assignmentCache)
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = resolver
	account := testFireFlyImageAccount()
	account.Extra = map[string]any{AccountProxyPoolConfigExtraKey: map[string]any{"count": 2, "concurrency": 1}}
	account.Proxy = &Proxy{
		ID:                         42,
		Protocol:                   ProxyProtocolPool,
		PoolStrategy:               PoolStrategyStickyAccount,
		PoolSwitchOnStatus:         true,
		PoolFailThreshold:          2,
		PoolRecoverySeconds:        60,
		PoolCandidateEnabled:       false,
		PoolCandidateEnabledSet:    true,
		PoolAllowSharedAccounts:    true,
		PoolAllowSharedAccountsSet: true,
	}
	account.ProxyID = &account.Proxy.ID
	task := fireFlyGenerationTask()
	task.Downstream = OpenAIImageProtocolResponses
	task.Stream = true
	task.Endpoint = openAIImagesEditsEndpoint
	task.InputImageURLs = []string{"data:image/png;base64," + base64.StdEncoding.EncodeToString(testFireFlyPNGBytes(t))}

	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	writer := NewOpenAIResponsesImageProgressWriter(c, task.Model)
	requestCtx := context.WithValue(context.Background(), ctxkey.RequestID, "firefly-reference-upload-assignment")
	ctx := WithOpenAIResponsesImageProgressWriter(requestCtx, writer)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

	result, err := svc.ForwardOpenAIImageToFireFly(c.Request.Context(), account, task, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.NoError(t, WriteOpenAIImageResponsesEgress(c, task, result))

	parts := make([]string, 0)
	for _, event := range parseOpenAIImageTestSSEEvents(rec.Body.String()) {
		if event.Name == "response.reasoning_summary_part.done" {
			parts = append(parts, gjson.Get(event.Data, "part.text").String())
		}
	}
	findPart := func(start int, pattern string) int {
		for i := start; i < len(parts); i++ {
			if regexp.MustCompile(pattern).MatchString(parts[i]) {
				return i
			}
		}
		return -1
	}
	failed := -1
	for i, part := range parts {
		if strings.Contains(part, "失败：") && strings.Contains(part, "429") {
			failed = i
			break
		}
	}
	require.NotEqual(t, -1, failed, "SSE summary parts:\n%q", parts)
	switchPart := findPart(failed+1, `^正在切换代理 IP，第 1/1 次重试$`)
	require.NotEqual(t, -1, switchPart, "SSE summary parts:\n%v", parts)
	retried := findPart(switchPart+1, `^正在上传 第 1 张参考图 耗时: [0-9]+ms$`)
	require.NotEqual(t, -1, retried, "SSE summary parts:\n%v", parts)
	completed := findPart(retried+1, `^参考图上传完成 耗时: [0-9]+ms$`)
	require.NotEqual(t, -1, completed, "SSE summary parts:\n%v", parts)
	require.NotContains(t, parts[failed], "正在切换代理 IP")
	require.NotContains(t, parts[failed], "正在上传 参考图 1 耗时")
	require.NotContains(t, parts[switchPart], "耗时:")
	require.NotContains(t, rec.Body.String(), "PROXY_POOL_ASSIGNED_MEMBERS_EXHAUSTED")
	require.Len(t, repo.failures, 1)
	require.Equal(t, http.StatusTooManyRequests, repo.failures[0].StatusCode)
	require.Equal(t, int64(2), assignmentCache.acquireCalls.Load(), "only the two outer proxy attempts may acquire request-scoped members")
	uploadProxyURLs := fireFlyRecordedProxyURLsMatching(upstream, func(req *http.Request) bool { return req.URL.Path == "/v2/storage/image" })
	require.Len(t, uploadProxyURLs, fireFlyReferenceUploadMaxAttempts+1)
	for _, proxyURL := range uploadProxyURLs[:fireFlyReferenceUploadMaxAttempts] {
		require.Equal(t, uploadProxyURLs[0], proxyURL, "bounded retries must reuse the outer assigned proxy")
	}
	require.NotEqual(t, uploadProxyURLs[0], uploadProxyURLs[fireFlyReferenceUploadMaxAttempts])
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool {
		return req.URL.Path == "/v2/3p-images/generate-async"
	}), 1, "proxy failover after upload exhaustion must submit only once")
}

func TestForwardOpenAIImageToFireFlyResponsesReferenceUploadUsesSessionExecutor(t *testing.T) {
	gin.SetMode(gin.TestMode)
	account := testFireFlyImageAccount()
	proxyURL := account.Proxy.URL()
	var uploadCalls int
	executor := newFireFlyRecordingExecutor(t, func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Path == "/ims/validate_token/v1":
			return fireFlyBFPTestResponse(req, http.StatusOK, `{"valid":true,"expires_at":4102444800000,"token":{"exp":"4102444800"}}`), nil
		case req.URL.Path == "/v2/storage/image":
			uploadCalls++
			return fireFlyBFPTestResponse(req, http.StatusOK, `{"id":"blob-session-executor","mediaType":"image/png"}`), nil
		case req.URL.Path == "/v2/3p-images/generate-async":
			return fireFlyBFPTestResponse(req, http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/session-executor"}}}`), nil
		case req.URL.String() == "https://poll.example.test/result/session-executor":
			return fireFlyBFPTestResponse(req, http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/session-executor.jpg"}]}`), nil
		case req.URL.String() == "https://cdn.example.test/session-executor.jpg":
			return fireFlyBFPTestResponse(req, http.StatusOK, "session-executor-image"), nil
		case req.URL.Path == "/v1/feature-auth-profile":
			return fireFlyBFPTestResponse(req, http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)), nil
		default:
			t.Fatalf("unexpected FireFly session executor request: %s", req.URL.String())
			return nil, nil
		}
	})
	device := testFireFlyAnonymousDevice()
	device.ProxyURL = proxyURL
	device.browserExecutor = executor
	session, err := newFireFlyAnonymousSession(device, &FireFlyToken{
		AccessToken: "ims-session-executor",
		GuestID:     "guest-session-executor",
		ExpiresAt:   time.Now().Add(time.Hour),
	}, proxyURL)
	require.NoError(t, err)
	markFireFlyAnonymousSessionLeaseAccount(session, account.ID)
	pool := NewFireFlyAnonymousPool()
	pool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{session}
	sharedUpstream := &httpUpstreamRecorder{err: errors.New("shared HTTP upstream must not handle session upload requests")}
	svc := testFireFlyImageService(sharedUpstream, "https://firefly-native.test")
	svc.fireFlyAnonymousPool = pool
	task := fireFlyGenerationTask()
	task.Downstream = OpenAIImageProtocolResponses
	task.Stream = true
	task.Endpoint = openAIImagesEditsEndpoint
	task.InputImageURLs = []string{"data:image/png;base64," + base64.StdEncoding.EncodeToString(testFireFlyPNGBytes(t))}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	writer := NewOpenAIResponsesImageProgressWriter(c, task.Model)
	ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

	result, err := svc.ForwardOpenAIImageToFireFly(c.Request.Context(), account, task, "")

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1, uploadCalls)
	require.Empty(t, sharedUpstream.requests, "Responses reference upload must stay on the session executor")
	uploadRequests := fireFlyRecordedRequestsMatching(&httpUpstreamRecorder{requests: executor.requests}, func(req *http.Request) bool {
		return req.URL.Path == "/v2/storage/image"
	})
	require.Len(t, uploadRequests, 1)
}

func TestForwardOpenAIImageToFireFlyProxySwitchProgressCountsRetries(t *testing.T) {
	gin.SetMode(gin.TestMode)
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-progress-count","guestId":"guest-progress-count","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on submit 1"}}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on submit 2"}}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/progress-count"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/progress-count.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `progress-count-image`),
		fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
	}}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 24, ProxyID: 42, NormalizedURL: "http://pool-firefly-c.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = resolver
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 3, PoolRecoverySeconds: 60}
	account.ProxyID = &account.Proxy.ID
	task := fireFlyGenerationTask()
	task.Downstream = OpenAIImageProtocolResponses
	task.Stream = true
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	writer := NewOpenAIResponsesImageProgressWriter(c, task.Model)
	ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

	result, err := svc.ForwardOpenAIImageToFireFly(c.Request.Context(), account, task, "")

	require.Nil(t, result)
	require.Error(t, err)
	var terminalCause *FireFlyImageUpstreamError
	require.ErrorAs(t, fireFlyImageSubmitTerminalCause(err), &terminalCause)
	require.Equal(t, http.StatusTooManyRequests, terminalCause.StatusCode)
	requireFireFlyProxySwitchProgress(t, rec.Body.String(), nil, false)
	require.Empty(t, repo.failures)
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool { return req.URL.Path == "/v2/3p-images/generate-async" }), 1)
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool { return req.URL.String() == defaultFireFlyIMSTokenURL }), 1)
}

func TestForwardOpenAIImageToFireFlyProxySwitchProgressSuppressed(t *testing.T) {
	responseSuccess := func(name string) []*http.Response {
		return []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, fmt.Sprintf(`{"access_token":"ims-%s","guestId":"guest-%s","expires_in":3600}`, name, name)),
			fireFlyImageHTTPResponse(http.StatusAccepted, fmt.Sprintf(`{"links":{"result":{"href":"https://poll.example.test/result/%s"}}}`, name)),
			fireFlyImageHTTPResponse(http.StatusOK, fmt.Sprintf(`{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/%s.jpg"}]}`, name)),
			fireFlyImageHTTPResponse(http.StatusOK, name+"-image"),
			fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
		}
	}
	responseSubmitSwitch := func(name string) []*http.Response {
		return []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, fmt.Sprintf(`{"access_token":"ims-%s","guestId":"guest-%s","expires_in":3600}`, name, name)),
			fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited while submitting"}}`),
			fireFlyImageHTTPResponse(http.StatusAccepted, fmt.Sprintf(`{"links":{"result":{"href":"https://poll.example.test/result/%s"}}}`, name)),
			fireFlyImageHTTPResponse(http.StatusOK, fmt.Sprintf(`{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/%s.jpg"}]}`, name)),
			fireFlyImageHTTPResponse(http.StatusOK, name+"-image"),
			fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
		}
	}
	poolMembers := func(urls ...string) []ProxyPoolMember {
		members := make([]ProxyPoolMember, 0, len(urls))
		for index, proxyURL := range urls {
			members = append(members, ProxyPoolMember{ID: int64(22 + index), ProxyID: 42, NormalizedURL: proxyURL, Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true})
		}
		return members
	}
	tests := []struct {
		name      string
		task      *OpenAIImageTask
		responses []*http.Response
		members   []ProxyPoolMember
		proxy     *Proxy
		wantErr   bool
	}{
		{
			name: "initial attempt succeeds",
			task: func() *OpenAIImageTask {
				task := fireFlyGenerationTask()
				task.Downstream = OpenAIImageProtocolResponses
				task.Stream = true
				return task
			}(),
			responses: responseSuccess("initial-success"),
			members: poolMembers(
				"http://pool-firefly-a.example:8080",
				"http://pool-firefly-b.example:8080",
				"http://pool-firefly-c.example:8080",
			),
			proxy: &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 3, PoolRecoverySeconds: 60},
		},
		{
			name: "responses non stream",
			task: func() *OpenAIImageTask {
				task := fireFlyGenerationTask()
				task.Downstream = OpenAIImageProtocolResponses
				return task
			}(),
			responses: responseSubmitSwitch("responses-non-stream"),
			members: poolMembers(
				"http://pool-firefly-a.example:8080",
				"http://pool-firefly-b.example:8080",
			),
			proxy:   &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60},
			wantErr: true,
		},
		{
			name: "images downstream",
			task: func() *OpenAIImageTask {
				task := fireFlyGenerationTask()
				task.Stream = true
				return task
			}(),
			responses: responseSubmitSwitch("images-downstream"),
			members: poolMembers(
				"http://pool-firefly-a.example:8080",
				"http://pool-firefly-b.example:8080",
			),
			proxy:   &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60},
			wantErr: true,
		},
		{
			name: "no backup member",
			task: func() *OpenAIImageTask {
				task := fireFlyGenerationTask()
				task.Downstream = OpenAIImageProtocolResponses
				task.Stream = true
				return task
			}(),
			responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-no-backup","guestId":"guest-no-backup","expires_in":3600}`),
				fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited without backup"}}`),
			},
			members: poolMembers("http://pool-firefly-only.example:8080"),
			proxy:   &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60},
			wantErr: true,
		},
		{
			name: "same proxy url",
			task: func() *OpenAIImageTask {
				task := fireFlyGenerationTask()
				task.Downstream = OpenAIImageProtocolResponses
				task.Stream = true
				return task
			}(),
			responses: responseSubmitSwitch("same-proxy"),
			members: poolMembers(
				"http://pool-firefly-same.example:8080",
				"http://pool-firefly-same.example:8080",
			),
			proxy:   &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60},
			wantErr: true,
		},
		{
			name: "unconfigured 429",
			task: func() *OpenAIImageTask {
				task := fireFlyGenerationTask()
				task.Downstream = OpenAIImageProtocolResponses
				task.Stream = true
				return task
			}(),
			responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-unconfigured","guestId":"guest-unconfigured","expires_in":3600}`),
				fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"unconfigured rate limit"}}`),
			},
			members: poolMembers(
				"http://pool-firefly-a.example:8080",
				"http://pool-firefly-b.example:8080",
			),
			proxy:   &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolSwitchStatusCodes: []int{http.StatusBadGateway}, PoolFailThreshold: 2, PoolRecoverySeconds: 60},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			withTestFireFlyBFPDeviceMinter(t)
			upstream := &httpUpstreamRecorder{responses: tc.responses}
			repo := &proxyResolverMemberRepoStub{members: tc.members}
			svc := testFireFlyImageService(upstream, "https://firefly-native.test")
			svc.proxyResolver = NewProxyResolver(repo)
			account := testFireFlyImageAccount()
			account.Proxy = tc.proxy
			account.ProxyID = &account.Proxy.ID
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			writer := NewOpenAIResponsesImageProgressWriter(c, tc.task.Model)
			ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

			result, err := svc.ForwardOpenAIImageToFireFly(c.Request.Context(), account, tc.task, "")

			if tc.wantErr {
				require.Error(t, err)
				require.Nil(t, result)
			} else {
				require.NoError(t, err)
				require.NotNil(t, result)
			}
			requireFireFlyProxySwitchProgress(t, rec.Body.String(), nil, false)
		})
	}

	t.Run("session rebind fails", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited before failed rebind"}}`),
		}}
		executor := &fireFlyRebindFailureExecutor{
			upstream:  upstream,
			proxyURL:  "http://pool-firefly-a.example:8080",
			rebindErr: errors.New("forced session rebind failure"),
		}
		account := testFireFlyImageAccount()
		account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 2, PoolRecoverySeconds: 60}
		account.ProxyID = &account.Proxy.ID
		repo := &proxyResolverMemberRepoStub{members: poolMembers(
			"http://pool-firefly-a.example:8080",
			"http://pool-firefly-b.example:8080",
		)}
		svc := testFireFlyImageService(upstream, "https://firefly-native.test")
		svc.proxyResolver = NewProxyResolver(repo)
		device := &FireFlyAnonymousDevice{
			FP:              "fp-rebind-progress",
			ARP:             "arp-rebind-progress",
			ForterID:        "guest-rebind-progress",
			UsesRemaining:   fireFlyAnonymousSessionMaxUses,
			MintedAt:        time.Now(),
			ProxyURL:        executor.proxyURL,
			browserExecutor: executor,
		}
		session, err := newFireFlyAnonymousSession(device, &FireFlyToken{
			AccessToken: "ims-rebind-progress",
			GuestID:     "guest-rebind-progress",
			ExpiresAt:   time.Now().Add(time.Hour),
		}, executor.proxyURL)
		require.NoError(t, err)
		markFireFlyAnonymousSessionLeaseAccount(session, account.ID)
		pool := NewFireFlyAnonymousPool()
		pool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{session}
		svc.fireFlyAnonymousPool = pool
		task := fireFlyGenerationTask()
		task.Downstream = OpenAIImageProtocolResponses
		task.Stream = true
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		writer := NewOpenAIResponsesImageProgressWriter(c, task.Model)
		ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

		result, err := svc.ForwardOpenAIImageToFireFly(c.Request.Context(), account, task, "")

		require.Error(t, err)
		require.Nil(t, result)
		require.ErrorContains(t, err, "forced session rebind failure")
		require.Equal(t, int64(1), executor.requests.Load())
		requireFireFlyProxySwitchProgress(t, rec.Body.String(), nil, false)
	})
}

func TestForwardOpenAIImageToFireFlyProxyPoolSubmitUsesFixedSessionProxy(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-a","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on submit"}}`),
	}}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = resolver
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolSwitchStatusCodes: []int{http.StatusBadGateway}, PoolFailThreshold: 1, PoolRecoverySeconds: 60}
	account.ProxyID = &account.Proxy.ID

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.Nil(t, result)
	require.Error(t, err)
	require.Len(t, upstream.proxyURLs, 2)
	sessionProxyURL := upstream.proxyURLs[0]
	require.Contains(t, []string{"http://pool-firefly-a.example:8080", "http://pool-firefly-b.example:8080"}, sessionProxyURL)
	requireFireFlyProxyURLs(t, upstream.proxyURLs, sessionProxyURL)
	require.Empty(t, repo.failures, "an unconfigured submit status must not mark or switch the fixed session proxy")
	var fireflyErr *FireFlyImageUpstreamError
	require.ErrorAs(t, fireFlyImageSubmitTerminalCause(err), &fireflyErr)
	require.JSONEq(t, `{"error":{"message":"rate limited on submit"}}`, string(fireflyErr.Body), "terminal submit 429 should preserve upstream error body for explicit handling")
	stats := svc.fireFlyAnonymousPool.Stats(time.Now())
	require.Empty(t, stats.CooldownProxyURLs)
	require.Equal(t, 1, stats.ReadySessions, "submit 429 must return the session to the pool")
	require.Equal(t, 1, stats.ReadyDevices, "submit 429 must keep the anonymous device reusable")
	require.Equal(t, 1, stats.ReadySessionsByAccount[account.ID], "submit 429 must not discard/cooldown the session proxy bucket")
	require.Equal(t, 1, stats.ReadyDevicesByAccount[account.ID])
	require.Equal(t, fireFlyAnonymousSessionMaxUses, svc.fireFlyAnonymousPool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)][0].Device.UsesRemaining, "submit 429 must not consume the anonymous session")
}

func TestForwardOpenAIImageToFireFlyProxyPoolSubmitFailureDoesNotConsumeUnrelatedSelection(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	baseUpstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-a","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on submit"}}`),
	}}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolSwitchStatusCodes: []int{http.StatusBadGateway}, PoolFailThreshold: 1, PoolRecoverySeconds: 60}
	account.ProxyID = &account.Proxy.ID
	var injected atomic.Bool
	upstream := &fireFlyHookHTTPUpstream{base: baseUpstream, beforeDo: func(req *http.Request, proxyURL string) {
		if req == nil || req.URL.Path != "/v2/3p-images/generate-async" || !injected.CompareAndSwap(false, true) {
			return
		}
		_, resolveErr := resolver.ResolveURL(context.Background(), account, req.URL.String())
		require.NoError(t, resolveErr)
	}}
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = resolver

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.Nil(t, result)
	require.Error(t, err)
	require.Len(t, baseUpstream.proxyURLs, 2)
	sessionProxyURL := baseUpstream.proxyURLs[0]
	require.Contains(t, []string{"http://pool-firefly-a.example:8080", "http://pool-firefly-b.example:8080"}, sessionProxyURL)
	requireFireFlyProxyURLs(t, baseUpstream.proxyURLs, sessionProxyURL)
	require.Empty(t, repo.failures, "the terminal submit 429 must not consume or report the unrelated resolver selection")
	require.Empty(t, repo.successes, "a terminal submit failure must not report the fixed route as successful")
}

func TestForwardOpenAIImageToFireFlyProxyPoolSubmit429ReportsWhenSubmitProxyMatchesSessionProxy(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token-a","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on submit"}}`),
	}}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = resolver
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 1, PoolRecoverySeconds: 60}
	account.ProxyID = &account.Proxy.ID

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.Nil(t, result)
	require.Error(t, err)
	require.Len(t, upstream.proxyURLs, 2)
	require.Equal(t, "http://pool-firefly-a.example:8080", upstream.proxyURLs[0], "session mint should use proxy A")
	require.Equal(t, "http://pool-firefly-a.example:8080", upstream.proxyURLs[1], "submit should report the current submit proxy even when it matches session proxy")
	require.Empty(t, repo.failures, "terminal submit 429 must not report or switch the proxy member")
	require.Empty(t, resolver.Telemetry().Logs(42, 10), "terminal submit 429 must not record proxy-pool failure telemetry")
	stats := svc.fireFlyAnonymousPool.Stats(time.Now())
	require.Empty(t, stats.CooldownProxyURLs)
	require.Equal(t, 1, stats.ReadySessions, "submit 429 must return the session to the pool")
	require.Equal(t, 1, stats.ReadyDevices, "submit 429 must keep the anonymous device reusable")
	require.Equal(t, 1, stats.ReadySessionsByAccount[account.ID], "submit 429 must not discard/cooldown the session proxy bucket")
	require.Equal(t, 1, stats.ReadyDevicesByAccount[account.ID])
	require.Equal(t, fireFlyAnonymousSessionMaxUses, svc.fireFlyAnonymousPool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)][0].Device.UsesRemaining, "submit 429 must not consume the anonymous session")
}

func TestForwardOpenAIImageToFireFlyLogicalRouteBudgetCountsPoolFailoverOnce(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-threshold","guestId":"guest-threshold","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on submit 1"}}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on submit 2"}}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited on submit 3"}}`),
	}}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 24, ProxyID: 42, NormalizedURL: "http://pool-firefly-c.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = resolver
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 3, PoolRecoverySeconds: 60}
	account.ProxyID = &account.Proxy.ID
	ctx, budget := ensureOpenAIImageRouteAttemptBudget(context.Background(), nil, fireFlyImageRouteMaxAttempts)

	result, err := svc.ForwardOpenAIImageToFireFly(ctx, account, fireFlyGenerationTask(), "")

	require.Nil(t, result)
	require.Error(t, err)
	var fireflyErr *FireFlyImageUpstreamError
	require.ErrorAs(t, fireFlyImageSubmitTerminalCause(err), &fireflyErr)
	require.Equal(t, http.StatusTooManyRequests, fireflyErr.StatusCode)
	submitMatch := func(req *http.Request) bool { return req.URL.Path == "/v2/3p-images/generate-async" }
	submitRequests := fireFlyRecordedRequestsMatching(upstream, submitMatch)
	require.Len(t, submitRequests, 1, "terminal submit 429 must not enter proxy-pool failover")
	submitProxyURLs := fireFlyRecordedProxyURLsMatching(upstream, submitMatch)
	require.Len(t, submitProxyURLs, 1)
	require.Empty(t, repo.failures)
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool { return req.URL.String() == defaultFireFlyIMSTokenURL }), 1)
	require.Equal(t, "Bearer ims-threshold", submitRequests[0].Header.Get("Authorization"))
	releasedSessions := svc.fireFlyAnonymousPool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)]
	require.Len(t, releasedSessions, 1)
	require.Equal(t, submitProxyURLs[0], releasedSessions[0].ProxyURL)
	require.Equal(t, fireFlyAnonymousSessionMaxUses, releasedSessions[0].Device.UsesRemaining)
	require.Equal(t, 1, budget.remaining, "one logical account/upstream call must consume exactly one route attempt")

	nextUpstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusBadGateway, `{"error":{"message":"next logical route failed"}}`),
	}}
	nextSvc := testFireFlyImageService(nextUpstream, "https://firefly-native.test")
	nextAccount := testFireFlyImageAccount()
	nextAccount.ID = account.ID + 1

	nextResult, nextErr := nextSvc.ForwardOpenAIImageToFireFly(ctx, nextAccount, fireFlyGenerationTask(), "")

	require.Nil(t, nextResult)
	require.Error(t, nextErr)
	require.Len(t, nextUpstream.requests, 1, "the next logical route must be allowed to use the remaining budget slot")
	require.Equal(t, 0, budget.remaining)

	exhaustedResult, exhaustedErr := nextSvc.ForwardOpenAIImageToFireFly(ctx, nextAccount, fireFlyGenerationTask(), "")

	require.Nil(t, exhaustedResult)
	var budgetErr *fireFlyImageRouteBudgetExhaustedError
	require.ErrorAs(t, exhaustedErr, &budgetErr)
	require.Len(t, nextUpstream.requests, 1, "an exhausted logical route budget must reject before any upstream or proxy-pool attempt")
}

func TestForwardOpenAIImageToFireFlyProxyPoolSubmitUnknownDoesNotReplay(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{
		responses: []*http.Response{fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-unknown","guestId":"guest-unknown","expires_in":3600}`)},
		errors:    []error{nil, io.ErrUnexpectedEOF},
	}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 24, ProxyID: 42, NormalizedURL: "http://pool-firefly-c.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = resolver
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolSwitchOnStatus: true, PoolFailThreshold: 3, PoolRecoverySeconds: 60}
	account.ProxyID = &account.Proxy.ID

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.Nil(t, result)
	var unknownErr *fireFlyImageSubmitOutcomeUnknownError
	require.ErrorAs(t, err, &unknownErr)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool { return req.URL.Path == "/v2/3p-images/generate-async" }), 1, "unknown submit outcome must never be replayed")
	require.Empty(t, repo.failures, "an unknown submit outcome is terminal, not a proxy-switch signal")
	require.Len(t, fireFlyRecordedRequestsMatching(upstream, func(req *http.Request) bool { return req.URL.String() == defaultFireFlyIMSTokenURL }), 1)
}

func TestForwardOpenAIImageToFireFlyProxyPoolDoesNotSwitchUnconfigured429(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited"}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
	}}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	svc := testFireFlyImageService(upstream, "https://firefly-native.test")
	svc.proxyResolver = resolver
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true, PoolSwitchStatusCodes: []int{502}, PoolFailThreshold: 2, PoolRecoverySeconds: 60}
	account.ProxyID = &account.Proxy.ID

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.Nil(t, result)
	require.Error(t, err)
	require.Empty(t, repo.failures)
	require.Len(t, upstream.proxyURLs, 1)
	require.Contains(t, []string{"http://pool-firefly-a.example:8080", "http://pool-firefly-b.example:8080"}, upstream.proxyURLs[0])
}

func TestFireFlyEndpointPathReturnsUsagePathOnly(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		want     string
	}{
		{name: "absolute URL with path and query", endpoint: "https://generate.example.test/v2/generate?mode=async#result", want: "/v2/generate"},
		{name: "absolute URL without path", endpoint: "https://generate.example.test?mode=async", want: "/"},
		{name: "relative endpoint query", endpoint: "/v2/generate?mode=async", want: "/v2/generate"},
		{name: "empty endpoint", endpoint: "", want: "/"},
		{name: "invalid endpoint", endpoint: "://bad endpoint?host=leak", want: "/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := fireFlyEndpointPath(tt.endpoint)
			require.Equal(t, tt.want, got)
			require.NotContains(t, got, "generate.example.test")
			require.NotContains(t, got, "?")
			require.NotContains(t, got, "#")
		})
	}
}

func TestFireFlyImageClient_DownloadArtifact(t *testing.T) {
	t.Run("uses direct route before fixed session proxy", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `fixed-proxy-image`)}
		client := NewFireFlyImageClient(upstream)
		ctx := withFireFlyFixedProxyURL(context.Background(), " http://fixed-session.example:8080 ")
		settings := &FireFlySettings{
			Origin:    "https://fixed-origin.example.test",
			Referer:   "https://fixed-referer.example.test/editor",
			UserAgent: "fixed-download-agent Chrome/127.0.6533.89",
		}

		body, header, err := client.DownloadArtifact(ctx, testFireFlyImageAccount(), "https://cdn.example.test/fixed-proxy.jpg", settings)

		require.NoError(t, err)
		require.NotNil(t, header)
		require.Equal(t, []byte("fixed-proxy-image"), body)
		require.Equal(t, []string{""}, upstream.proxyURLs)
		require.Len(t, upstream.requests, 1)
		require.Equal(t, "https://fixed-origin.example.test", upstream.requests[0].Header.Get("Origin"))
		require.Equal(t, "https://fixed-referer.example.test/editor", upstream.requests[0].Header.Get("Referer"))
		require.Equal(t, "fixed-download-agent Chrome/127.0.6533.89", upstream.requests[0].Header.Get("User-Agent"))
	})

	t.Run("follows controlled absolute and relative redirects", func(t *testing.T) {
		firstRedirect := fireFlyImageHTTPResponse(http.StatusFound, "first redirect")
		firstRedirect.Header.Set("Location", "https://redirect.example.test/path/nested/step")
		secondRedirect := fireFlyImageHTTPResponse(http.StatusFound, "second redirect")
		secondRedirect.Header.Set("Location", "../final.jpg")
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			firstRedirect,
			secondRedirect,
			fireFlyImageHTTPResponse(http.StatusOK, "redirected-image"),
		}}
		client := NewFireFlyImageClient(upstream)
		ctx := withFireFlyFixedProxyURL(context.Background(), "http://fixed-redirect.example:8080")

		body, _, err := client.DownloadArtifact(ctx, testFireFlyImageAccount(), "https://cdn.example.test/start.jpg", nil)

		require.NoError(t, err)
		require.Equal(t, []byte("redirected-image"), body)
		require.Len(t, upstream.requests, 3)
		require.Equal(t, []string{
			"https://cdn.example.test/start.jpg",
			"https://redirect.example.test/path/nested/step",
			"https://redirect.example.test/path/final.jpg",
		}, []string{
			upstream.requests[0].URL.String(),
			upstream.requests[1].URL.String(),
			upstream.requests[2].URL.String(),
		})
		requireFireFlyProxyURLs(t, upstream.proxyURLs, "")
		for _, req := range upstream.requests {
			require.True(t, HTTPUpstreamRedirectsDisabled(req.Context()))
			timeout, ok := HTTPUpstreamResponseHeaderTimeoutFromContext(req.Context())
			require.True(t, ok)
			require.Equal(t, fireFlyDownloadArtifactResponseHeaderTimeout, timeout)
		}
	})

	t.Run("rejects invalid redirects", func(t *testing.T) {
		tests := []struct {
			name     string
			location string
			wantErr  string
		}{
			{name: "missing location", wantErr: "missing Location"},
			{name: "userinfo", location: "https://user:pass@redirect.example.test/final.jpg", wantErr: "userinfo"},
			{name: "non http scheme", location: "file:///tmp/final.jpg", wantErr: "http or https"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				redirect := fireFlyImageHTTPResponse(http.StatusFound, "redirect")
				if tt.location != "" {
					redirect.Header.Set("Location", tt.location)
				}
				upstream := &httpUpstreamRecorder{responses: []*http.Response{redirect}}
				client := NewFireFlyImageClient(upstream)

				body, _, err := client.DownloadArtifact(context.Background(), testFireFlyImageAccount(), "https://cdn.example.test/start.jpg", nil)

				require.Nil(t, body)
				require.ErrorContains(t, err, tt.wantErr)
				require.Len(t, upstream.requests, 1)
			})
		}
	})

	t.Run("rejects redirect limit overflow", func(t *testing.T) {
		responses := make([]*http.Response, 0, fireFlyDownloadArtifactMaxRedirects+1)
		for i := 0; i <= fireFlyDownloadArtifactMaxRedirects; i++ {
			redirect := fireFlyImageHTTPResponse(http.StatusFound, "redirect")
			redirect.Header.Set("Location", fmt.Sprintf("/hop-%d", i+1))
			responses = append(responses, redirect)
		}
		upstream := &httpUpstreamRecorder{responses: responses}
		client := NewFireFlyImageClient(upstream)

		body, _, err := client.DownloadArtifact(context.Background(), testFireFlyImageAccount(), "https://cdn.example.test/start.jpg", nil)

		require.Nil(t, body)
		require.ErrorContains(t, err, fmt.Sprintf("exceeded %d redirects", fireFlyDownloadArtifactMaxRedirects))
		require.Len(t, upstream.requests, fireFlyDownloadArtifactMaxRedirects+1)
	})

	t.Run("retries temporary body read error with one settings snapshot", func(t *testing.T) {
		settings := &FireFlySettings{
			Origin:    "https://download-origin.example.test",
			Referer:   "https://download-referer.example.test/editor?source=retry",
			UserAgent: "download-agent Chrome/127.0.6533.89",
		}
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			{
				StatusCode: http.StatusOK,
				Header:     http.Header{},
				Body: temporaryReadCloser{
					beforeRead: func() {
						settings.Origin = "https://mutated-origin.example.test"
						settings.Referer = "https://mutated-referer.example.test/"
						settings.UserAgent = "mutated-agent"
					},
					err: fireFlyTestNetError{message: "temporary read timeout", timeout: true, temporary: true},
				},
			},
			fireFlyImageHTTPResponse(http.StatusOK, `retry-read-image`),
		}}
		account := testFireFlyImageAccount()
		account.ProxyID = nil
		account.Proxy = nil
		client := NewFireFlyImageClient(upstream)

		body, header, err := client.DownloadArtifact(context.Background(), account, "https://cdn.example.test/read-timeout.jpg", settings)

		require.NoError(t, err)
		require.NotNil(t, header)
		require.Equal(t, []byte("retry-read-image"), body)
		require.Len(t, upstream.requests, 2)
		for _, req := range upstream.requests {
			require.Equal(t, "https://cdn.example.test/read-timeout.jpg", req.URL.String())
			require.Equal(t, "https://download-origin.example.test", req.Header.Get("Origin"))
			require.Equal(t, "https://download-referer.example.test/editor?source=retry", req.Header.Get("Referer"))
			require.Equal(t, "download-agent Chrome/127.0.6533.89", req.Header.Get("User-Agent"))
		}
	})

	t.Run("does not retry context canceled transport error", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{errors: []error{context.Canceled}, responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `should-not-be-used`),
		}}
		client := NewFireFlyImageClient(upstream)

		body, header, err := client.DownloadArtifact(context.Background(), testFireFlyImageAccount(), "https://cdn.example.test/canceled.jpg", nil)

		require.Nil(t, body)
		require.Nil(t, header)
		require.ErrorIs(t, err, context.Canceled)
		require.Len(t, upstream.requests, 1)
		require.Equal(t, "https://cdn.example.test/canceled.jpg", upstream.requests[0].URL.String())
		require.Equal(t, "", upstream.proxyURLs[0])
	})

	t.Run("does not retry deadline exceeded transport error", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{errors: []error{context.DeadlineExceeded}, responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `should-not-be-used`),
		}}
		client := NewFireFlyImageClient(upstream)

		body, header, err := client.DownloadArtifact(context.Background(), testFireFlyImageAccount(), "https://cdn.example.test/deadline.jpg", nil)

		require.Nil(t, body)
		require.Nil(t, header)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Len(t, upstream.requests, 1)
		require.Equal(t, "https://cdn.example.test/deadline.jpg", upstream.requests[0].URL.String())
		require.Equal(t, "", upstream.proxyURLs[0])
	})

	t.Run("typed header timeout is terminal and preserves its cause", func(t *testing.T) {
		const proxyURL = "http://fixed-download.example:8080"
		const timeout = 5 * time.Millisecond
		timeoutErr := &UpstreamResponseHeaderTimeoutError{Timeout: timeout, Err: context.DeadlineExceeded}
		upstream := &httpUpstreamRecorder{errors: []error{timeoutErr}}
		client := NewFireFlyImageClient(upstream)
		ctx := withFireFlyFixedProxyURL(context.Background(), proxyURL)
		ctx = withFireFlyDownloadArtifactResponseHeaderTimeout(ctx, timeout)

		body, header, err := client.DownloadArtifact(ctx, testFireFlyImageAccount(), "https://cdn.example.test/header-timeout.jpg", nil)

		require.Nil(t, body)
		require.Nil(t, header)
		require.Error(t, err)
		require.True(t, isFireFlyDownloadArtifactError(err))
		gotTimeout, ok := AsUpstreamResponseHeaderTimeoutError(err)
		require.True(t, ok)
		require.Same(t, timeoutErr, gotTimeout)
		require.Len(t, upstream.requests, 1, "typed timeout must not retry directly or fail over to the fixed proxy")
		require.Empty(t, upstream.proxyURLs[0])
		requestTimeout, requestHasTimeout := HTTPUpstreamResponseHeaderTimeoutFromContext(upstream.requests[0].Context())
		require.True(t, requestHasTimeout)
		require.Equal(t, timeout, requestTimeout)
	})

	t.Run("uses proxy only after retryable direct failure", func(t *testing.T) {
		const proxyURL = "http://fixed-fallback.example:8080"
		upstream := &httpUpstreamRecorder{
			errors:    []error{fireFlyTestNetError{message: "direct reset", temporary: true}, nil},
			responses: []*http.Response{fireFlyImageHTTPResponse(http.StatusOK, "proxy-image")},
		}
		client := NewFireFlyImageClient(upstream)
		ctx := withFireFlyFixedProxyURL(context.Background(), proxyURL)

		body, _, err := client.DownloadArtifact(ctx, testFireFlyImageAccount(), "https://cdn.example.test/proxy-fallback.jpg", nil)

		require.NoError(t, err)
		require.Equal(t, []byte("proxy-image"), body)
		require.Equal(t, []string{"", proxyURL}, upstream.proxyURLs)
	})

	t.Run("without proxy sends only five direct requests", func(t *testing.T) {
		account := testFireFlyImageAccount()
		account.ProxyID = nil
		account.Proxy = nil
		upstream := &httpUpstreamRecorder{err: fireFlyTestNetError{message: "direct unavailable", temporary: true}}
		client := NewFireFlyImageClient(upstream)

		_, _, err := client.DownloadArtifact(context.Background(), account, "https://cdn.example.test/direct-only.jpg", nil)

		require.Error(t, err)
		require.Len(t, upstream.requests, fireFlyDownloadArtifactMaxRounds)
		requireFireFlyProxyURLs(t, upstream.proxyURLs, "")
	})

	t.Run("fixed empty proxy never resolves account proxy", func(t *testing.T) {
		repo := &proxyResolverMemberRepoStub{err: errors.New("resolver must not be called")}
		resolver := NewProxyResolver(repo)
		account := testFireFlyImageAccount()
		account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin}
		account.ProxyID = &account.Proxy.ID
		upstream := &httpUpstreamRecorder{err: fireFlyTestNetError{message: "direct unavailable", temporary: true}}
		client := NewFireFlyImageClient(upstream, resolver)
		ctx := withFireFlyFixedProxyURL(context.Background(), "")

		_, _, err := client.DownloadArtifact(ctx, account, "https://cdn.example.test/fixed-direct.jpg", nil)

		require.Error(t, err)
		require.Zero(t, repo.listCalls)
		require.Len(t, upstream.requests, fireFlyDownloadArtifactMaxRounds)
		requireFireFlyProxyURLs(t, upstream.proxyURLs, "")
	})

	t.Run("nonfixed proxy pool resolves once and reuses one member", func(t *testing.T) {
		const proxyURL = "http://pool-download.example:8080"
		repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
			{ID: 22, ProxyID: 42, NormalizedURL: proxyURL, Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		}}
		resolver := NewProxyResolver(repo)
		account := testFireFlyImageAccount()
		account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin}
		account.ProxyID = &account.Proxy.ID
		upstream := &httpUpstreamRecorder{err: fireFlyTestNetError{message: "artifact unavailable", temporary: true}}
		client := NewFireFlyImageClient(upstream, resolver)

		_, _, err := client.DownloadArtifact(context.Background(), account, "https://cdn.example.test/pool-fixed-member.jpg", nil)

		require.Error(t, err)
		require.Equal(t, 1, repo.listCalls)
		require.Len(t, upstream.requests, fireFlyDownloadArtifactMaxRounds*2)
		for i, got := range upstream.proxyURLs {
			want := ""
			if i%2 == 1 {
				want = proxyURL
			}
			require.Equal(t, want, got)
		}
	})

	t.Run("direct proxy pool member does not duplicate direct request", func(t *testing.T) {
		repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
			{ID: 22, ProxyID: 42, NormalizedURL: "direct://", Scheme: ProxyProtocolDirect, Status: ProxyPoolMemberStatusActive, Enabled: true},
		}}
		resolver := NewProxyResolver(repo)
		account := testFireFlyImageAccount()
		account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin}
		account.ProxyID = &account.Proxy.ID
		upstream := &httpUpstreamRecorder{err: fireFlyTestNetError{message: "direct unavailable", temporary: true}}
		client := NewFireFlyImageClient(upstream, resolver)

		_, _, err := client.DownloadArtifact(context.Background(), account, "https://cdn.example.test/pool-direct.jpg", nil)

		require.Error(t, err)
		require.Equal(t, 1, repo.listCalls)
		require.Len(t, upstream.requests, fireFlyDownloadArtifactMaxRounds)
		requireFireFlyProxyURLs(t, upstream.proxyURLs, "")
	})

	t.Run("slow body succeeds after response header timeout window", func(t *testing.T) {
		const timeout = 5 * time.Millisecond
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       &delayedFireFlyReadCloser{delay: 20 * time.Millisecond, body: []byte("slow-body-image")},
		}}
		client := NewFireFlyImageClient(upstream)
		ctx := withFireFlyDownloadArtifactResponseHeaderTimeout(context.Background(), timeout)

		body, _, err := client.DownloadArtifact(ctx, testFireFlyImageAccount(), "https://cdn.example.test/slow-body.jpg", nil)

		require.NoError(t, err)
		require.Equal(t, []byte("slow-body-image"), body)
		require.Len(t, upstream.requests, 1)
	})

	t.Run("reference and result configured rounds support one two and five", func(t *testing.T) {
		account := testFireFlyImageAccount()
		account.ProxyID = nil
		account.Proxy = nil
		for _, rounds := range []int{1, 2, 5} {
			t.Run(fmt.Sprintf("reference_%d", rounds), func(t *testing.T) {
				upstream := &httpUpstreamRecorder{err: fireFlyTestNetError{message: "reference unavailable", temporary: true}}
				client := NewFireFlyImageClient(upstream)
				_, _, err := client.DownloadReferenceArtifact(context.Background(), account, "https://cdn.example.test/reference.jpg", &FireFlySettings{ReferenceDownloadRetries: rounds})
				require.Error(t, err)
				require.Len(t, upstream.requests, rounds)
				requireFireFlyProxyURLs(t, upstream.proxyURLs, "")
			})
			t.Run(fmt.Sprintf("result_%d", rounds), func(t *testing.T) {
				upstream := &httpUpstreamRecorder{err: fireFlyTestNetError{message: "result unavailable", temporary: true}}
				client := NewFireFlyImageClient(upstream)
				_, _, err := client.DownloadArtifact(context.Background(), account, "https://cdn.example.test/result.jpg", &FireFlySettings{ResultDownloadRetries: rounds})
				require.Error(t, err)
				require.Len(t, upstream.requests, rounds)
				requireFireFlyProxyURLs(t, upstream.proxyURLs, "")
			})
		}
	})

	t.Run("download snapshots retry rounds before the first request", func(t *testing.T) {
		settings := &FireFlySettings{ResultDownloadRetries: 2}
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			{
				StatusCode: http.StatusOK,
				Header:     http.Header{},
				Body: temporaryReadCloser{
					beforeRead: func() { settings.ResultDownloadRetries = 10 },
					err:        fireFlyTestNetError{message: "first body timeout", temporary: true},
				},
			},
			{
				StatusCode: http.StatusOK,
				Header:     http.Header{},
				Body: temporaryReadCloser{
					err: fireFlyTestNetError{message: "second body timeout", temporary: true},
				},
			},
		}}
		account := testFireFlyImageAccount()
		account.ProxyID = nil
		account.Proxy = nil
		client := NewFireFlyImageClient(upstream)

		_, _, err := client.DownloadArtifact(context.Background(), account, "https://cdn.example.test/snapshot.jpg", settings)

		require.Error(t, err)
		require.Equal(t, 10, settings.ResultDownloadRetries)
		require.Len(t, upstream.requests, 2)
	})

	t.Run("reference and result retry rounds are isolated", func(t *testing.T) {
		const proxyURL = "http://fixed-isolated-download.example:8080"
		settings := &FireFlySettings{
			ReferenceDownloadRetries: 2,
			ResultDownloadRetries:    4,
		}
		ctx := withFireFlyFixedProxyURL(context.Background(), proxyURL)
		account := testFireFlyImageAccount()

		referenceUpstream := &httpUpstreamRecorder{err: fireFlyTestNetError{message: "reference unavailable", temporary: true}}
		referenceClient := NewFireFlyImageClient(referenceUpstream)
		_, _, referenceErr := referenceClient.DownloadReferenceArtifact(ctx, account, "https://cdn.example.test/reference.jpg", settings)
		require.Error(t, referenceErr)
		require.Len(t, referenceUpstream.requests, settings.ReferenceDownloadRetries*2)
		for i, got := range referenceUpstream.proxyURLs {
			if i%2 == 0 {
				require.Empty(t, got)
			} else {
				require.Equal(t, proxyURL, got)
			}
		}

		resultUpstream := &httpUpstreamRecorder{err: fireFlyTestNetError{message: "result unavailable", temporary: true}}
		resultClient := NewFireFlyImageClient(resultUpstream)
		_, _, resultErr := resultClient.DownloadArtifact(ctx, account, "https://cdn.example.test/result.jpg", settings)
		require.Error(t, resultErr)
		require.Len(t, resultUpstream.requests, settings.ResultDownloadRetries*2)
		for i, got := range resultUpstream.proxyURLs {
			if i%2 == 0 {
				require.Empty(t, got)
			} else {
				require.Equal(t, proxyURL, got)
			}
		}
	})

	t.Run("parent cancellation during body read stops immediately", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body: temporaryReadCloser{
				beforeRead: cancel,
				err:        context.Canceled,
			},
		}}
		client := NewFireFlyImageClient(upstream)

		_, _, err := client.DownloadArtifact(ctx, testFireFlyImageAccount(), "https://cdn.example.test/cancel-body.jpg", nil)

		require.ErrorIs(t, err, context.Canceled)
		require.Len(t, upstream.requests, 1)
	})
}

func TestFireFlyNativeModelMappingKeepsGPTImageVersions(t *testing.T) {
	tests := []struct {
		model       string
		wantID      string
		wantVersion string
	}{
		{model: "gpt-image-2", wantID: "gpt-image", wantVersion: "2"},
		{model: "gpt-image-1.5", wantID: "gpt-image", wantVersion: "1.5"},
		{model: "gpt-image-1", wantID: "gpt-image", wantVersion: "1"},
	}

	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			mapping, ok := fireFlyNativeModelMapping(tt.model)
			require.True(t, ok)
			require.Equal(t, tt.wantID, mapping.ID)
			require.Equal(t, tt.wantVersion, mapping.Version)
		})
	}
}

type delayedFireFlyReadCloser struct {
	delay time.Duration
	body  []byte
	off   int
}

func (r *delayedFireFlyReadCloser) Read(dst []byte) (int, error) {
	if r.off >= len(r.body) {
		return 0, io.EOF
	}
	if r.delay > 0 {
		time.Sleep(r.delay)
		r.delay = 0
	}
	n := copy(dst, r.body[r.off:])
	r.off += n
	return n, nil
}

func (r *delayedFireFlyReadCloser) Close() error { return nil }

type temporaryReadCloser struct {
	beforeRead func()
	err        error
}

func (r temporaryReadCloser) Read(_ []byte) (int, error) {
	if r.beforeRead != nil {
		r.beforeRead()
	}
	return 0, r.err
}

func (r temporaryReadCloser) Close() error {
	return nil
}

type fireFlyTestNetError struct {
	message   string
	timeout   bool
	temporary bool
}

func (e fireFlyTestNetError) Error() string {
	return e.message
}

func (e fireFlyTestNetError) Timeout() bool {
	return e.timeout
}

func (e fireFlyTestNetError) Temporary() bool {
	return e.temporary
}

func TestFireFlyReferenceImageUploadPreservesUndecodableSupportedBytes(t *testing.T) {
	input := []byte("\xff\xd8\xffnot-a-real-jpeg")

	data, contentType, err := fireFlyReferenceImageUpload(input, "image/jpeg")

	require.NoError(t, err)
	require.Equal(t, input, data)
	require.Equal(t, "image/jpeg", contentType)
}

func TestFireFlyReferenceImageUploadDoesNotTrustGIFContentTypeForNonGIFBytes(t *testing.T) {
	input := testFireFlyJPEGBytes(t)

	data, contentType, err := fireFlyReferenceImageUpload(input, "image/gif")

	require.NoError(t, err)
	require.Equal(t, input, data)
	require.Equal(t, "image/jpeg", contentType)
}

func TestFireFlyReferenceImageUploadConvertsGIFToWebP(t *testing.T) {
	for _, tc := range []struct {
		name        string
		contentType string
		data        []byte
	}{
		{name: "gif89a magic bytes", contentType: "image/jpeg", data: testFireFlyGIFBytes(t, color.RGBA{R: 255, A: 255})},
		{name: "gif87a magic bytes", contentType: "image/jpeg", data: testFireFlyGIF87aBytes(t)},
		{name: "gif content type", contentType: "image/gif; charset=binary", data: testFireFlyGIFBytes(t, color.RGBA{G: 255, A: 255})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, contentType, err := fireFlyReferenceImageUpload(tc.data, tc.contentType)

			require.NoError(t, err)
			require.Equal(t, "image/webp", contentType)
			require.NotEqual(t, tc.data, data)
			require.True(t, bytes.HasPrefix(data, []byte("RIFF")))
			require.Equal(t, []byte("WEBP"), data[8:12])
			require.False(t, bytes.HasPrefix(data, []byte("GIF89a")))
			require.False(t, bytes.HasPrefix(data, []byte("GIF87a")))
		})
	}
}

func TestFireFlyImageClientBuildsNativeEndpointURL(t *testing.T) {
	base, err := url.Parse("https://firefly-gateway.test/v1")
	require.NoError(t, err)

	got := fireFlyEndpointURL(base.String(), defaultFireFlyGeneratePath)
	require.Equal(t, "https://firefly-gateway.test/v1/v2/3p-images/generate-async", got)
}

func TestFireFlyImageArtifactsFromPresignedURLsDetectsOutputMIME(t *testing.T) {
	cases := []struct {
		name           string
		body           []byte
		contentType    string
		requestFormat  string
		responseFormat string

		wantOutputFormat string
		wantMIMEType     string
	}{
		{
			name:             "png content type",
			body:             []byte("not-magic-but-header-is-visible"),
			contentType:      "image/png; charset=binary",
			requestFormat:    "jpeg",
			responseFormat:   "b64_json",
			wantOutputFormat: "png",
			wantMIMEType:     "image/png",
		},
		{
			name:             "jpeg magic bytes",
			body:             []byte("\xff\xd8\xffjpeg-bytes"),
			responseFormat:   "b64_json",
			wantOutputFormat: "jpeg",
			wantMIMEType:     "image/jpeg",
		},
		{
			name:             "png magic bytes",
			body:             []byte("\x89PNG\r\n\x1a\npng-bytes"),
			responseFormat:   "b64_json",
			wantOutputFormat: "png",
			wantMIMEType:     "image/png",
		},
		{
			name:             "webp magic bytes",
			body:             []byte("RIFF\x10\x00\x00\x00WEBPVP8 "),
			responseFormat:   "url",
			wantOutputFormat: "webp",
			wantMIMEType:     "image/webp",
		},
		{
			name:             "unknown bytes fallback jpeg",
			body:             []byte("unknown-image-bytes"),
			responseFormat:   "b64_json",
			wantOutputFormat: "jpeg",
			wantMIMEType:     "image/jpeg",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			header := http.Header{}
			if tc.contentType != "" {
				header.Set("Content-Type", tc.contentType)
			}
			upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(string(tc.body)))}}
			client := NewFireFlyImageClient(upstream)

			artifacts, err := fireFlyImageArtifactsFromPresignedURLs(context.Background(), client, testFireFlyImageAccount(), []string{"https://cdn.example.test/out"}, &OpenAIImageTask{OutputFormat: tc.requestFormat, ResponseFormat: tc.responseFormat}, nil, nil)

			require.NoError(t, err)
			require.Len(t, artifacts, 1)
			require.Equal(t, tc.wantOutputFormat, artifacts[0].OutputFormat)
			require.Equal(t, tc.wantMIMEType, artifacts[0].MIMEType)
			if tc.responseFormat == "url" {
				require.True(t, strings.HasPrefix(artifacts[0].URL, "data:"+tc.wantMIMEType+";base64,"))
			} else {
				require.NotEmpty(t, artifacts[0].B64JSON)
			}
		})
	}
}

func testFireFlyPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func testFireFlyJPEGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{G: 255, A: 255})
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}))
	return buf.Bytes()
}

func testFireFlyGIFBytes(t *testing.T, c color.Color) []byte {
	t.Helper()
	img := image.NewPaletted(image.Rect(0, 0, 1, 1), []color.Color{c})
	var buf bytes.Buffer
	require.NoError(t, gif.Encode(&buf, img, nil))
	return buf.Bytes()
}

func testFireFlyGIF87aBytes(t *testing.T) []byte {
	t.Helper()
	data := testFireFlyGIFBytes(t, color.RGBA{R: 255, G: 255, A: 255})
	require.True(t, bytes.HasPrefix(data, []byte("GIF89a")))
	data = append([]byte(nil), data...)
	copy(data[:6], []byte("GIF87a"))
	return data
}

func requireFireFlyJPEGBytes(t *testing.T, data []byte) {
	t.Helper()
	require.True(t, bytes.HasPrefix(data, []byte("\xff\xd8\xff")))
	_, format, err := image.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	require.Equal(t, "jpeg", format)
}

func fireFlyGenerationTask() *OpenAIImageTask {
	return &OpenAIImageTask{
		Downstream:     OpenAIImageProtocolImages,
		Model:          "gpt-image-2",
		Prompt:         "draw a cat",
		Endpoint:       openAIImagesGenerationsEndpoint,
		Size:           "1024x1024",
		N:              1,
		ResponseFormat: "b64_json",
	}
}

func requireFireFlyProxySwitchProgress(t *testing.T, body string, retries [][2]int, completed bool) {
	t.Helper()
	for _, customEvent := range []string{
		"response.image_generation.progress",
		"image_generation.progress",
		"image_edit.progress",
		"chat.completion.progress",
	} {
		require.NotContains(t, body, customEvent)
	}

	events := parseOpenAIImageTestSSEEvents(body)
	switchEvents := make([]openAIImageTestSSEEvent, 0, len(retries))
	createdCount := 0
	reasoningDoneCount := 0
	reasoningOutputDoneCount := 0
	imageOutputDoneCount := 0
	completedCount := 0
	reasoningItemID := ""
	createdResponseID := ""
	createdAt := int64(0)
	completedResponseID := ""
	completedAt := int64(0)
	for _, event := range events {
		switch event.Name {
		case "response.created":
			createdCount++
			createdResponseID = gjson.Get(event.Data, "response.id").String()
			createdAt = gjson.Get(event.Data, "response.created_at").Int()
		case "response.output_item.added":
			if gjson.Get(event.Data, "item.type").String() == "reasoning" {
				reasoningItemID = gjson.Get(event.Data, "item.id").String()
				require.Equal(t, int64(0), gjson.Get(event.Data, "output_index").Int())
			}
		case "response.reasoning_summary_text.delta":
			if strings.Contains(gjson.Get(event.Data, "delta").String(), "正在切换代理 IP") {
				switchEvents = append(switchEvents, event)
			}
		case "response.reasoning_summary_text.done":
			reasoningDoneCount++
		case "response.output_item.done":
			switch gjson.Get(event.Data, "item.type").String() {
			case "reasoning":
				reasoningOutputDoneCount++
				require.Equal(t, int64(0), gjson.Get(event.Data, "output_index").Int())
			case "image_generation_call":
				imageOutputDoneCount++
				require.GreaterOrEqual(t, gjson.Get(event.Data, "output_index").Int(), int64(1))
			}
		case "response.completed":
			completedCount++
			completedResponseID = gjson.Get(event.Data, "response.id").String()
			completedAt = gjson.Get(event.Data, "response.created_at").Int()
		}
	}

	require.Len(t, switchEvents, len(retries))
	for index, retry := range retries {
		event := switchEvents[index]
		message := fmt.Sprintf("正在切换代理 IP，第 %d/%d 次重试", retry[0], retry[1])
		requireOpenAIImageReasoningDeltaOfficialFields(t, event)
		require.Equal(t, event.Name, gjson.Get(event.Data, "type").String())
		require.Equal(t, reasoningItemID, gjson.Get(event.Data, "item_id").String())
		require.Equal(t, int64(0), gjson.Get(event.Data, "output_index").Int())
		require.True(t, gjson.Get(event.Data, "summary_index").Exists())
		require.Equal(t, message, gjson.Get(event.Data, "delta").String())
		require.NotContains(t, gjson.Get(event.Data, "delta").String(), "\r")
		require.NotContains(t, gjson.Get(event.Data, "delta").String(), "\n")
	}

	if !completed {
		return
	}
	require.Equal(t, 1, createdCount)
	require.NotEmpty(t, reasoningItemID)
	require.GreaterOrEqual(t, reasoningDoneCount, 1)
	require.Equal(t, 1, reasoningOutputDoneCount)
	require.GreaterOrEqual(t, imageOutputDoneCount, 1)
	require.Equal(t, 1, completedCount)
	require.NotEmpty(t, createdResponseID)
	require.Equal(t, createdResponseID, completedResponseID)
	require.Equal(t, createdAt, completedAt)
	require.NotEmpty(t, events)
	require.Equal(t, "[DONE]", events[len(events)-1].Data)
}

func requireSSEProgressOrder(t *testing.T, body string, messages ...string) {
	t.Helper()
	last := -1
	for _, message := range messages {
		index := strings.Index(body[last+1:], message)
		require.NotEqualf(t, -1, index, "missing progress message %q after offset %d in SSE body:\n%s", message, last, body)
		last += index + 1
	}
}

func requireSSEProgressDurationAfterAtLeast(t *testing.T, body, message string, min time.Duration) {
	t.Helper()
	index := strings.Index(body, message)
	require.NotEqualf(t, -1, index, "missing progress message %q in SSE body:\n%s", message, body)
	match := regexp.MustCompile(`耗时: (\d+)ms`).FindStringSubmatch(body[index+len(message):])
	require.Lenf(t, match, 2, "missing duration after progress message %q in SSE body:\n%s", message, body)
	duration, err := time.ParseDuration(match[1] + "ms")
	require.NoError(t, err)
	require.GreaterOrEqualf(t, duration, min, "duration after %q should include the whole upload phase", message)
}

type delayedFireFlyUploadUpstream struct {
	*httpUpstreamRecorder
	delay time.Duration
}

func (u *delayedFireFlyUploadUpstream) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	if req != nil && req.URL != nil && strings.Contains(req.URL.Path, "/storage/image") && u.delay > 0 {
		time.Sleep(u.delay)
	}
	return u.httpUpstreamRecorder.Do(req, proxyURL, accountID, accountConcurrency)
}

type retryingFireFlySubmitUpstream struct {
	*httpUpstreamRecorder
	failSubmits int
	submitCalls int
}

func (u *retryingFireFlySubmitUpstream) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	if req != nil && req.URL != nil && strings.Contains(req.URL.Path, "/generate-async") {
		u.submitCalls++
		if u.submitCalls <= u.failSubmits {
			return nil, context.DeadlineExceeded
		}
	}
	return u.httpUpstreamRecorder.Do(req, proxyURL, accountID, accountConcurrency)
}

type retryingFireFlyPollUpstream struct {
	*httpUpstreamRecorder
	failPolls int
	pollCalls int
}

func (u *retryingFireFlyPollUpstream) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	if req != nil && req.URL != nil && strings.Contains(req.URL.String(), "/result/poll-retry") {
		u.pollCalls++
		if u.pollCalls <= u.failPolls {
			return nil, context.DeadlineExceeded
		}
	}
	return u.httpUpstreamRecorder.Do(req, proxyURL, accountID, accountConcurrency)
}

type fireFlySubmitPollDeadlineUpstream struct {
	*httpUpstreamRecorder
	submitTimeouts          []time.Duration
	submitDeadlineDurations []time.Duration
	pollTimeouts            []time.Duration
	pollDeadlineDurations   []time.Duration
}

func (u *fireFlySubmitPollDeadlineUpstream) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	if req != nil && req.URL != nil {
		timeout, _ := HTTPUpstreamResponseHeaderTimeoutFromContext(req.Context())
		deadline, hasDeadline := req.Context().Deadline()
		switch {
		case strings.Contains(req.URL.Path, "/generate-async"):
			u.submitTimeouts = append(u.submitTimeouts, timeout)
			if hasDeadline {
				u.submitDeadlineDurations = append(u.submitDeadlineDurations, time.Until(deadline))
			}
		case strings.Contains(req.URL.String(), "/result/bounded"):
			u.pollTimeouts = append(u.pollTimeouts, timeout)
			if hasDeadline {
				u.pollDeadlineDurations = append(u.pollDeadlineDurations, time.Until(deadline))
			}
		}
	}
	return u.httpUpstreamRecorder.Do(req, proxyURL, accountID, accountConcurrency)
}

type parentEndingFireFlyUploadUpstream struct {
	*httpUpstreamRecorder
	cancelParent  context.CancelFunc
	waitForParent bool
	uploadCalls   int
}

func (u *parentEndingFireFlyUploadUpstream) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	if req != nil && req.URL != nil && strings.Contains(req.URL.Path, "/storage/image") {
		u.uploadCalls++
		if u.cancelParent != nil {
			u.cancelParent()
		}
		if u.waitForParent {
			<-req.Context().Done()
			return nil, req.Context().Err()
		}
		return nil, context.DeadlineExceeded
	}
	return u.httpUpstreamRecorder.Do(req, proxyURL, accountID, accountConcurrency)
}

type fireFlyReferenceFailoverUpstream struct {
	mu                          sync.Mutex
	mode                        string
	firstAccountID              int64
	referenceJPEG               []byte
	uploadCallsByAccount        map[int64]int
	referenceDownloadAccountIDs []int64
	uploadAccountIDs            []int64
	submitAccountIDs            []int64
	submitBodies                [][]byte
}

func newFireFlyReferenceFailoverUpstream(mode string, firstAccountID int64, referenceJPEG []byte) *fireFlyReferenceFailoverUpstream {
	return &fireFlyReferenceFailoverUpstream{mode: mode, firstAccountID: firstAccountID, referenceJPEG: referenceJPEG, uploadCallsByAccount: map[int64]int{}}
}

func (u *fireFlyReferenceFailoverUpstream) Do(req *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	response := func(status int, contentType, body string) (*http.Response, error) {
		resp := fireFlyImageHTTPResponse(status, body)
		resp.Header.Set("Content-Type", contentType)
		resp.Request = req
		return resp, nil
	}
	if req == nil || req.URL == nil {
		return response(http.StatusBadRequest, "application/json", `{"error":"missing request"}`)
	}
	if req.Body != nil {
		body, _ := io.ReadAll(req.Body)
		_ = req.Body.Close()
		req.Body = io.NopCloser(bytes.NewReader(body))
		if strings.Contains(req.URL.Path, "/generate-async") {
			u.submitBodies = append(u.submitBodies, body)
		}
	}

	switch {
	case strings.Contains(req.URL.Path, "/v1/feature-auth-profile"):
		return response(http.StatusOK, "application/json", fireFlyFeatureAuthQuotaResponse(1, 5))
	case strings.Contains(req.URL.Host, "example.com"):
		u.referenceDownloadAccountIDs = append(u.referenceDownloadAccountIDs, accountID)
		return response(http.StatusOK, "image/jpeg", string(u.referenceJPEG))
	case strings.Contains(req.URL.Path, "/storage/image"):
		u.uploadAccountIDs = append(u.uploadAccountIDs, accountID)
		u.uploadCallsByAccount[accountID]++
		if u.mode == "bytes" && accountID == u.firstAccountID {
			return nil, context.DeadlineExceeded
		}
		if u.mode == "prefix" && accountID == u.firstAccountID && u.uploadCallsByAccount[accountID] > 1 {
			return response(http.StatusUnauthorized, "application/json", `{"error":{"message":"Oauth token is not valid"}}`)
		}
		blobID := "blob-full"
		if u.mode == "bytes" {
			blobID = "blob-bytes"
		} else if u.mode == "prefix" {
			blobID = "blob-prefix"
			if accountID != u.firstAccountID {
				blobID = "blob-tail"
			}
		}
		return response(http.StatusOK, "application/json", fmt.Sprintf(`{"id":%q,"mediaType":"image/jpeg"}`, blobID))
	case strings.Contains(req.URL.Path, "/generate-async"):
		u.submitAccountIDs = append(u.submitAccountIDs, accountID)
		if u.mode == "complete" && accountID == u.firstAccountID {
			return response(http.StatusTooManyRequests, "application/json", `{"error":{"message":"submit rate limited"}}`)
		}
		return response(http.StatusAccepted, "application/json", `{"links":{"result":{"href":"https://poll.example.test/result/reference-failover"}}}`)
	case req.URL.Host == "poll.example.test":
		return response(http.StatusOK, "application/json", `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/reference-failover.jpg"}]}`)
	case req.URL.Host == "cdn.example.test":
		return response(http.StatusOK, "image/jpeg", "reference-failover-result")
	default:
		return response(http.StatusOK, "application/json", fmt.Sprintf(`{"access_token":"ims-token-%d","guestId":"guest-%d","expires_in":3600}`, accountID, accountID))
	}
}

func (u *fireFlyReferenceFailoverUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

func (u *fireFlyReferenceFailoverUpstream) submitReferenceBlobIDs() [][]string {
	u.mu.Lock()
	defer u.mu.Unlock()
	ids := make([][]string, 0, len(u.submitBodies))
	for _, body := range u.submitBodies {
		values := gjson.GetBytes(body, "referenceBlobs.#.id").Array()
		row := make([]string, len(values))
		for i, value := range values {
			row[i] = value.String()
		}
		ids = append(ids, row)
	}
	return ids
}

type retryingFireFlyUploadUpstream struct {
	*httpUpstreamRecorder
	failUploads     int
	uploadCalls     int
	uploadProxyURLs []string
}

func (u *retryingFireFlyUploadUpstream) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	if req != nil && req.URL != nil && strings.Contains(req.URL.Path, "/storage/image") {
		u.uploadCalls++
		u.uploadProxyURLs = append(u.uploadProxyURLs, proxyURL)
		if u.uploadCalls <= u.failUploads {
			return nil, context.DeadlineExceeded
		}
	}
	return u.httpUpstreamRecorder.Do(req, proxyURL, accountID, accountConcurrency)
}

func fireFlyImageHTTPResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header: http.Header{
			"Content-Type": []string{"application/json"},
			"X-Request-Id": []string{"req_firefly"},
		},
		Body: io.NopCloser(strings.NewReader(body)),
	}
}

type fireFly401AccountRepoStub struct {
	AccountRepository
	errorCalls     int
	tempCalls      int
	rateLimitCalls int
}

func (r *fireFly401AccountRepoStub) SetError(ctx context.Context, id int64, errorMsg string) error {
	r.errorCalls++
	return nil
}

func (r *fireFly401AccountRepoStub) SetTempUnschedulable(ctx context.Context, id int64, until time.Time, reason string) error {
	r.tempCalls++
	return nil
}

func (r *fireFly401AccountRepoStub) SetRateLimited(ctx context.Context, id int64, resetAt time.Time) error {
	r.rateLimitCalls++
	return nil
}

func TestMapOpenAIImageByRouteUpstreamErrorFireFlyReferenceUploadTimeout(t *testing.T) {
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{
		ID:                    42,
		Protocol:              ProxyProtocolPool,
		PoolStrategy:          PoolStrategyStickyAccount,
		PoolSwitchOnStatus:    true,
		PoolSwitchStatusCodes: []int{http.StatusBadGateway},
	}
	account.ProxyID = &account.Proxy.ID
	repo := &fireFly401AccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	uploadErr := &fireFlyReferenceUploadTimeoutError{}

	t.Run("safe failover while route budget remains", func(t *testing.T) {
		ctx := WithOpenAIImageRequestRetryState(context.Background())
		require.True(t, consumeOpenAIImageRouteAttempt(ctx))

		err := svc.mapOpenAIImageByRouteUpstreamError(ctx, nil, account, OpenAIImageProtocolFireFly, "gpt-image-2", uploadErr)

		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
		require.True(t, failoverErr.RetryableOnSameAccount)
		require.True(t, failoverErr.ProxyPoolTransportFailure)
		require.True(t, failoverErr.SafeToFailoverAfterWrite)
		require.Equal(t, "firefly_reference_upload_timeout", gjson.GetBytes(failoverErr.ResponseBody, "error.code").String())
		require.False(t, errors.Is(err, context.DeadlineExceeded))
		require.Zero(t, repo.errorCalls)
		require.Zero(t, repo.tempCalls)
		require.Zero(t, repo.rateLimitCalls)
		_, blocked := svc.openaiAccountRuntimeBlockUntil.Load(account.ID)
		require.False(t, blocked)
	})

	t.Run("terminal upstream error after route budget is exhausted", func(t *testing.T) {
		ctx := WithOpenAIImageRequestRetryState(context.Background())
		require.True(t, consumeOpenAIImageRouteAttempt(ctx))
		require.True(t, consumeOpenAIImageRouteAttempt(ctx))

		err := svc.mapOpenAIImageByRouteUpstreamError(ctx, nil, account, OpenAIImageProtocolFireFly, "gpt-image-2", uploadErr)

		var failoverErr *UpstreamFailoverError
		require.False(t, errors.As(err, &failoverErr))
		var upstreamErr *OpenAIImagesUpstreamError
		require.ErrorAs(t, err, &upstreamErr)
		require.Equal(t, http.StatusBadGateway, upstreamErr.StatusCode)
		require.Equal(t, "firefly_reference_upload_timeout", upstreamErr.Code)
	})
}

func TestMapOpenAIImageByRouteUpstreamErrorFireFlyBFPCaptureEOFFailover(t *testing.T) {
	account := testFireFlyImageAccount()
	svc := &OpenAIGatewayService{}
	captureErr := fmt.Errorf("firefly bfp capture: %w", &url.Error{Op: "Post", URL: "https://idg.adobe.com/v1/api/bfp_capture", Err: io.EOF})

	err := svc.mapOpenAIImageByRouteUpstreamError(context.Background(), nil, account, OpenAIImageProtocolFireFly, "gpt-image-2", captureErr)

	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
	require.False(t, failoverErr.RetryableOnSameAccount)
	require.Contains(t, string(failoverErr.ResponseBody), "firefly bfp capture")
}

func TestMapOpenAIImageByRouteUpstreamErrorFireFly401DoesNotDisableAccount(t *testing.T) {
	repo := &fireFly401AccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	account := testFireFlyImageAccount()
	fireflyErr := fireFlyImageUpstreamError(http.StatusUnauthorized, http.Header{"X-Request-Id": []string{"rid-firefly-401"}}, []byte(`{"error":{"message":"Oauth token is not valid"}}`))

	err := svc.mapOpenAIImageByRouteUpstreamError(context.Background(), nil, account, OpenAIImageProtocolFireFly, "gpt-image-2", fireflyErr)

	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusUnauthorized, failoverErr.StatusCode)
	require.Zero(t, repo.errorCalls)
	require.Zero(t, repo.tempCalls)
	_, blocked := svc.openaiAccountRuntimeBlockUntil.Load(account.ID)
	require.False(t, blocked)
}

func TestMapOpenAIImageByRouteUpstreamErrorFireFly429DoesNotRateLimitAccount(t *testing.T) {
	repo := &fireFly401AccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	account := testFireFlyImageAccount()
	fireflyErr := fireFlyImageUpstreamError(http.StatusTooManyRequests, http.Header{"X-Request-Id": []string{"rid-firefly-429"}}, []byte(`{"error":{"type":"rate_limit_error","message":"IP rate limited"}}`))

	err := svc.mapOpenAIImageByRouteUpstreamError(context.Background(), nil, account, OpenAIImageProtocolFireFly, "gpt-image-2", fireflyErr)

	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
	require.Zero(t, repo.errorCalls)
	require.Zero(t, repo.tempCalls)
	require.Zero(t, repo.rateLimitCalls)
	_, blocked := svc.openaiAccountRuntimeBlockUntil.Load(account.ID)
	require.False(t, blocked)
}

func TestMapOpenAIImageByRouteUpstreamErrorFireFly429RecordsSubmitBodyInOpsEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	account := testFireFlyImageAccount()
	svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{
		LogUpstreamErrorBody:         true,
		LogUpstreamErrorBodyMaxBytes: 256,
	}}}
	fireflyErr := fireFlyImageUpstreamError(http.StatusTooManyRequests, http.Header{"X-Request-Id": []string{"rid-firefly-429"}}, []byte(`{"error":{"type":"rate_limit_error","message":"IP rate limited","detail":"proxy pool ip exhausted"}}`))

	err := svc.mapOpenAIImageByRouteUpstreamError(context.Background(), c, account, OpenAIImageProtocolFireFly, "gpt-image-2", fireflyErr)

	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	rawEvents, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := rawEvents.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 1)
	require.Equal(t, http.StatusTooManyRequests, events[0].UpstreamStatusCode)
	require.Equal(t, "rid-firefly-429", events[0].UpstreamRequestID)
	require.Contains(t, events[0].Detail, "IP rate limited")
	require.Contains(t, events[0].Detail, "proxy pool ip exhausted")
}

func TestMapOpenAIImageByRouteUpstreamErrorFireFlyProxyPoolRetryableOnSameAccount(t *testing.T) {
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount, PoolSwitchOnStatus: true}
	account.ProxyID = &account.Proxy.ID
	svc := &OpenAIGatewayService{}
	fireflyErr := fireFlyImageUpstreamError(http.StatusTooManyRequests, http.Header{"X-Request-Id": []string{"rid-firefly"}}, []byte(`{"error":{"type":"rate_limit_error","message":"slow down"}}`))

	err := svc.mapOpenAIImageByRouteUpstreamError(context.Background(), nil, account, OpenAIImageProtocolFireFly, "gpt-image-2", fireflyErr)

	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
	require.True(t, failoverErr.RetryableOnSameAccount)
	require.Contains(t, string(failoverErr.ResponseBody), "slow down")
	require.Contains(t, failoverErr.Error(), "slow down")
	require.Contains(t, failoverErr.Error(), "rate_limit_error")
}

type fireFlyWarmPoolLifecycleUpstream struct {
	mu                    sync.Mutex
	cond                  *sync.Cond
	requests              []*http.Request
	proxyURLs             []string
	responses             []*http.Response
	requestTokenResponses int
	warmupCalls           int
	warmupRelease         chan struct{}
	released              bool
}

func (u *fireFlyWarmPoolLifecycleUpstream) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	u.mu.Lock()
	if u.cond == nil {
		u.cond = sync.NewCond(&u.mu)
	}
	u.requests = append(u.requests, req)
	u.proxyURLs = append(u.proxyURLs, proxyURL)
	isToken := req != nil && req.URL != nil && req.URL.Hostname() == "adobeid-na1.services.adobe.com" && req.URL.Path == "/ims/check/v6/token"
	isWarmup := isToken && u.requestTokenResponses <= 0
	if isToken && u.requestTokenResponses > 0 {
		u.requestTokenResponses--
		isWarmup = false
	}
	if !isWarmup && len(u.responses) > 0 {
		resp := u.responses[0]
		u.responses = u.responses[1:]
		u.mu.Unlock()
		return resp, nil
	}
	if u.warmupRelease == nil {
		u.warmupRelease = make(chan struct{})
	}
	u.warmupCalls++
	release := u.warmupRelease
	n := u.warmupCalls
	u.cond.Broadcast()
	u.mu.Unlock()

	<-release
	return fireFlyImageHTTPResponse(http.StatusOK, fmt.Sprintf(`{"access_token":"ims-warm-%d","guestId":"guest-warm-%d","expires_in":3600}`, n, n)), nil
}

func (u *fireFlyWarmPoolLifecycleUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

func testFireFlyWarmPoolSession(t *testing.T, id, proxyURL string) *FireFlyAnonymousSession {
	t.Helper()
	session, err := newFireFlyAnonymousSession(&FireFlyAnonymousDevice{FP: "fp-" + id, ARP: "arp-" + id, ForterID: "guest-" + id, UsesRemaining: fireFlyAnonymousSessionMaxUses, MintedAt: time.Now(), ProxyURL: proxyURL}, &FireFlyToken{AccessToken: "ims-" + id, GuestID: "guest-" + id, ExpiresAt: time.Now().Add(2 * time.Hour), CookieHeader: "gds=" + id}, proxyURL)
	require.NoError(t, err)
	return session
}

func (u *fireFlyWarmPoolLifecycleUpstream) waitWarmupStarted(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	u.mu.Lock()
	if u.cond == nil {
		u.cond = sync.NewCond(&u.mu)
	}
	defer u.mu.Unlock()
	for u.warmupCalls == 0 {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		timer := time.AfterFunc(remaining, func() {
			u.mu.Lock()
			u.cond.Broadcast()
			u.mu.Unlock()
		})
		u.cond.Wait()
		timer.Stop()
	}
	return true
}

func (u *fireFlyWarmPoolLifecycleUpstream) warmupStarted() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.warmupCalls > 0
}

func (u *fireFlyWarmPoolLifecycleUpstream) requestsSnapshot() []*http.Request {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]*http.Request(nil), u.requests...)
}

func (u *fireFlyWarmPoolLifecycleUpstream) releaseWarmup() {
	u.mu.Lock()
	if u.released {
		u.mu.Unlock()
		return
	}
	u.released = true
	if u.warmupRelease == nil {
		u.warmupRelease = make(chan struct{})
	}
	close(u.warmupRelease)
	u.mu.Unlock()
}

func fireFlyFeatureAuthQuotaResponse(consumed, provisioned int) string {
	return fmt.Sprintf(`{"features":[{"selectedResource":{"resourceType":"firefly_complimentary_generations"},"effectiveQuotas":{"consumedQuota":%d,"provisionedQuota":%d}}]}`, consumed, provisioned)
}

func fireFlyRecordedRequestsMatching(upstream *httpUpstreamRecorder, match func(*http.Request) bool) []*http.Request {
	if upstream == nil || match == nil {
		return nil
	}
	requests := make([]*http.Request, 0)
	for _, req := range upstream.requests {
		if req != nil && req.URL != nil && match(req) {
			requests = append(requests, req)
		}
	}
	return requests
}

func fireFlyRecordedProxyURLsMatching(upstream *httpUpstreamRecorder, match func(*http.Request) bool) []string {
	if upstream == nil || match == nil {
		return nil
	}
	proxyURLs := make([]string, 0)
	for index, req := range upstream.requests {
		if req != nil && req.URL != nil && match(req) && index < len(upstream.proxyURLs) {
			proxyURLs = append(proxyURLs, upstream.proxyURLs[index])
		}
	}
	return proxyURLs
}

func fireFlyRecordedRequestBody(t *testing.T, req *http.Request) []byte {
	t.Helper()
	if req == nil || req.Body == nil {
		return nil
	}
	body, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	req.Body = io.NopCloser(bytes.NewReader(body))
	return body
}

func requireFireFlyProxyURLs(t *testing.T, proxyURLs []string, want string) {
	t.Helper()
	for i, proxyURL := range proxyURLs {
		require.Equalf(t, want, proxyURL, "request %d must preserve the FireFly session proxy", i)
	}
}

func fireFlyProxyPoolMemberIDForURL(t *testing.T, members []ProxyPoolMember, proxyURL string) int64 {
	t.Helper()
	for _, member := range members {
		if member.NormalizedURL == proxyURL {
			return member.ID
		}
	}
	require.FailNow(t, "proxy URL is not a configured pool member", "proxy_url=%q", proxyURL)
	return 0
}

func withTestFireFlyFreshSessionHTTPUpstream(t *testing.T, upstream *httpUpstreamRecorder, account *Account) {
	t.Helper()
	require.NotNil(t, upstream)
	require.NotNil(t, account)
	t.Cleanup(setFireFlyRuntimeHooksForTest(fireFlyRuntimeHookOverrides{
		browserExecutorFactory: func(proxyURL string, _ *FireFlySettings, _ fireFlyOutboundRequestValidator) (fireFlyHTTPExecutor, error) {
			return newFireFlyRecordingExecutor(t, func(req *http.Request) (*http.Response, error) {
				return upstream.Do(req, proxyURL, account.ID, account.Concurrency)
			}), nil
		},
	}))
}

func testFireFlyImageService(upstream HTTPUpstream, baseURL string) *OpenAIGatewayService {
	repo := newFireFlyTestSettingRepo()
	repo.setValue(SettingKeyFireFlyBaseURL, baseURL)
	repo.setValue(SettingKeyFireFlyPollAttempts, "1")
	repo.setValue(SettingKeyFireFlyPollIntervalSeconds, "1")
	return &OpenAIGatewayService{
		httpUpstream:               upstream,
		fireFlyImageClient:         NewFireFlyImageClient(upstream),
		fireFlyAnonymousPool:       NewFireFlyAnonymousPool(),
		fireFlyReferenceUploadWait: func(context.Context, time.Duration) error { return nil },
		settingService:             newFireFlyTestSettingService(repo),
	}
}

func testFireFlyImageAccount() *Account {
	proxyID := int64(42)
	return &Account{
		ID:          7,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Credentials: map[string]any{"anonymous_credential_count": 2},
		ProxyID:     &proxyID,
		Proxy: &Proxy{
			Protocol: ProxyProtocolHTTP,
			Host:     "127.0.0.1",
			Port:     8080,
			Username: "user",
			Password: "pass",
		},
		Concurrency: 3,
	}
}

func testFireFlyAnonymousDevice() *FireFlyAnonymousDevice {
	return &FireFlyAnonymousDevice{
		FP:            "fp-test",
		ARP:           "arp-test",
		ForterID:      "guest-test",
		UsesRemaining: 2,
		MintedAt:      time.Now(),
		ProxyURL:      "http://user:pass@127.0.0.1:8080",
	}
}

func testFireFlyAnonymousPool(accountID int64, device *FireFlyAnonymousDevice) *FireFlyAnonymousPool {
	pool := NewFireFlyAnonymousPool()
	markFireFlyAnonymousDeviceLeaseAccount(device, accountID)
	pool.accounts[fireFlyAnonymousAccountPoolKey(accountID)] = []*FireFlyAnonymousDevice{device}
	return pool
}
