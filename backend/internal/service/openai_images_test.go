package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type failingOpenAIImageWriter struct {
	gin.ResponseWriter
	failAfter int
	writes    int
}

type openAIImagesReadErrorBody struct {
	err error
}

func (b *openAIImagesReadErrorBody) Read([]byte) (int, error) { return 0, b.err }
func (b *openAIImagesReadErrorBody) Close() error             { return nil }

func (w *failingOpenAIImageWriter) Write(p []byte) (int, error) {
	if w.writes >= w.failAfter {
		return 0, errors.New("write failed: client disconnected")
	}
	w.writes++
	return w.ResponseWriter.Write(p)
}

const openAIImagesTestPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+iA0QAAAAASUVORK5CYII="

type openAIImagesMultipartTestField struct {
	name  string
	value string
}

type openAIImagesMultipartTestFile struct {
	fieldName   string
	fileName    string
	contentType string
	data        []byte
}

func buildOpenAIImagesMultipartTestBody(t *testing.T, fields map[string]string, files []openAIImagesMultipartTestFile) ([]byte, string) {
	orderedFields := make([]openAIImagesMultipartTestField, 0, len(fields))
	for name, value := range fields {
		orderedFields = append(orderedFields, openAIImagesMultipartTestField{name: name, value: value})
	}
	return buildOpenAIImagesMultipartTestBodyOrdered(t, orderedFields, files)
}

func buildOpenAIImagesMultipartTestBodyOrdered(t *testing.T, fields []openAIImagesMultipartTestField, files []openAIImagesMultipartTestFile) ([]byte, string) {
	t.Helper()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, field := range fields {
		require.NoError(t, writer.WriteField(field.name, field.value))
	}
	for _, file := range files {
		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition", `form-data; name="`+file.fieldName+`"; filename="`+file.fileName+`"`)
		header.Set("Content-Type", file.contentType)
		part, err := writer.CreatePart(header)
		require.NoError(t, err)
		_, err = part.Write(file.data)
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	return body.Bytes(), writer.FormDataContentType()
}

func TestOpenAIImagesRequestInputMediaCounts_DeduplicatesImagesAndFiles(t *testing.T) {
	req := &OpenAIImagesRequest{
		InputImageURLs: []string{"https://example.com/a.png", "https://example.com/a.png"},
		Uploads: []OpenAIImagesUpload{
			{FieldName: "image", FileName: "a.png", ContentType: "image/png", Data: []byte("aaa")},
			{FieldName: "image", FileName: "a.png", ContentType: "image/png", Data: []byte("aaa")},
		},
		referenceInputs: []openAIReferenceInput{
			{FieldName: "image", RefID: "img-ref-1"},
			{FieldName: "image", RefID: "img-ref-1"},
			{FieldName: "file", RefID: "file-ref-1", FileName: "spec.pdf"},
			{FieldName: "file", Value: "https://example.com/doc.pdf", FileName: "doc.pdf"},
		},
	}

	images, files := req.InputMediaCounts()
	require.Equal(t, 3, images)
	require.Equal(t, 2, files)
}

func TestOpenAIImagesRequestInputMediaCounts_CountsMaskInputs(t *testing.T) {
	data, err := base64.StdEncoding.DecodeString(openAIImagesTestPNGBase64)
	require.NoError(t, err)

	t.Run("mask url counts as input image", func(t *testing.T) {
		req := &OpenAIImagesRequest{
			Endpoint:       openAIImagesEditsEndpoint,
			InputImageURLs: []string{"https://example.com/source.png"},
			MaskImageURL:   "https://example.com/mask.png",
		}

		images, files := req.InputMediaCounts()
		require.Equal(t, 2, images)
		require.Equal(t, 0, files)
	})

	t.Run("mask upload counts and empty mask does not", func(t *testing.T) {
		req := &OpenAIImagesRequest{
			Endpoint:   openAIImagesEditsEndpoint,
			Uploads:    []OpenAIImagesUpload{{FieldName: "image", FileName: "source.png", ContentType: "image/png", Data: data}},
			MaskUpload: &OpenAIImagesUpload{FieldName: "mask", FileName: "mask.png", ContentType: "image/png", Data: data},
		}

		images, files := req.InputMediaCounts()
		require.Equal(t, 2, images)
		require.Equal(t, 0, files)

		req.MaskUpload = &OpenAIImagesUpload{FieldName: "mask", FileName: "empty.png", ContentType: "image/png"}
		images, files = req.InputMediaCounts()
		require.Equal(t, 1, images)
		require.Equal(t, 0, files)
	})
}

func TestOpenAIImagesRequestInputMediaCounts_DeduplicatesAcrossSources(t *testing.T) {
	data, err := base64.StdEncoding.DecodeString(openAIImagesTestPNGBase64)
	require.NoError(t, err)
	req := &OpenAIImagesRequest{
		InputImageURLs: []string{
			"data:image/png;base64," + openAIImagesTestPNGBase64,
			"https://example.com/ref.png",
		},
		Uploads: []OpenAIImagesUpload{
			{FieldName: "image", FileName: "ref.png", ContentType: "image/png", Data: data},
			{FieldName: "image", FileName: "other.png", ContentType: "image/png", Data: []byte("other")},
		},
		referenceInputs: []openAIReferenceInput{
			{FieldName: "image", Value: "data:image/png;base64," + openAIImagesTestPNGBase64},
			{FieldName: "image", Upload: &OpenAIImagesUpload{FieldName: "image", FileName: "ref-copy.png", ContentType: "image/png", Data: data}},
			{FieldName: "image", Value: "https://example.com/ref.png"},
			{FieldName: "file", Value: "https://example.com/spec.pdf", FileName: "spec.pdf"},
			{FieldName: "file", Value: "https://example.com/spec.pdf", FileName: "spec-copy.pdf"},
			{FieldName: "file", Upload: &OpenAIImagesUpload{FieldName: "file", FileName: "spec.pdf", ContentType: "application/pdf", Data: []byte("pdf")}},
			{FieldName: "file", Upload: &OpenAIImagesUpload{FieldName: "file", FileName: "spec-copy.pdf", ContentType: "application/pdf", Data: []byte("pdf")}},
		},
	}

	images, files := req.InputMediaCounts()
	require.Equal(t, 3, images)
	require.Equal(t, 2, files)
}

func collectOpenAIImagesUploadFieldNames(uploads []OpenAIImagesUpload) []string {
	fields := make([]string, 0, len(uploads))
	for _, upload := range uploads {
		fields = append(fields, upload.FieldName)
	}
	return fields
}

func collectOpenAIReferenceInputFieldNames(inputs []openAIReferenceInput) []string {
	fields := make([]string, 0, len(inputs))
	for _, input := range inputs {
		fields = append(fields, input.FieldName)
	}
	return fields
}

func marshalOpenAIImagesTestJSON(t *testing.T, value any) []byte {
	t.Helper()
	body, err := json.Marshal(value)
	require.NoError(t, err)
	return body
}

func newOpenAIImageTestHTTPResponse(req *http.Request, status int, header http.Header, body []byte) *http.Response {
	if header == nil {
		header = make(http.Header)
	}
	if len(body) > 0 && header.Get("Content-Type") == "" {
		header.Set("Content-Type", "application/json")
	}
	return &http.Response{
		StatusCode: status,
		Header:     header,
		Body:       io.NopCloser(bytes.NewReader(body)),
		Request:    req,
	}
}

func newOpenAIImageTestReqClient(t *testing.T, handler func(req *http.Request) (*http.Response, error)) *req.Client {
	t.Helper()
	client := req.C()
	client.GetTransport().WrapRoundTripFunc(func(_ http.RoundTripper) req.HttpRoundTripFunc {
		return func(request *http.Request) (*http.Response, error) {
			return handler(request)
		}
	})
	return client
}

type openAIImagesTrackingReadCloser struct {
	reader *bytes.Reader
	read   int
	closed bool
}

func newOpenAIImagesTrackingReadCloser(body string) *openAIImagesTrackingReadCloser {
	payload := []byte(body)
	return &openAIImagesTrackingReadCloser{reader: bytes.NewReader(payload)}
}

func (r *openAIImagesTrackingReadCloser) Read(p []byte) (int, error) {
	if r == nil || r.reader == nil {
		return 0, io.EOF
	}
	n, err := r.reader.Read(p)
	r.read += n
	return n, err
}

func (r *openAIImagesTrackingReadCloser) Close() error {
	if r == nil {
		return nil
	}
	r.closed = true
	return nil
}

func newOpenAIImagesTrackedHTTPResponse(req *http.Request, status int, body *openAIImagesTrackingReadCloser) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       body,
		Request:    req,
	}
}

func newOpenAIImageBackendSuccessClient(t *testing.T, conversationSSE ...[]byte) (*req.Client, *atomic.Int32) {
	t.Helper()

	var calls atomic.Int32
	var mu sync.Mutex
	var userMessageID string
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		switch req.URL.String() {
		case openAIChatGPTStartURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
		case openAIChatGPTChatRequirementsURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
		case openAIChatGPTConversationInitURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
		case openAIChatGPTConversationPrepareURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
		case openAIChatGPTConversationURL:
			require.NotEmpty(t, req.Header.Get("X-Oai-Turn-Trace-Id"))
			seed := openAIImageBackendTestRequestUserID(t, req)
			mu.Lock()
			userMessageID = seed
			mu.Unlock()
			body := openAIImageBackendTestConversationSSE(true, "conv_backend", seed)
			if len(conversationSSE) > 0 {
				// Only this fixture's explicit placeholder is resolved. Arbitrary
				// missing or foreign parents in custom SSE remain invalid.
				body = bytes.ReplaceAll(conversationSSE[0], []byte(openAIImageBackendTestUserPlaceholder), []byte(seed))
			}
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, body), nil
		case "https://chatgpt.com/backend-api/conversation/conv_backend":
			mu.Lock()
			seed := userMessageID
			mu.Unlock()
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, openAIImageBackendTestConversationDetail("conv_backend", seed)), nil
		case openAIChatGPTFilesURL + "/output-image/download":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/generated.png"}`)), nil
		case "https://files.oaiusercontent.com/generated.png":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
		default:
			t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
			return nil, fmt.Errorf("unexpected request")
		}
	})
	return client, &calls
}

// withOpenAIImagesBackendAPIClientFactory is legacy compatibility only.
// New Web Backend tests should override withOpenAIWebBackendAPIClientFactory instead.
func withOpenAIImagesBackendAPIClientFactory(t *testing.T, factory func(proxyURL string) (*req.Client, error)) {
	t.Helper()
	oldFactory := openAIImagesBackendAPIClientFactory
	openAIImagesBackendAPIClientFactory = factory
	t.Cleanup(func() {
		openAIImagesBackendAPIClientFactory = oldFactory
	})
}

type openAIImageLoginPollRateLimitRepoStub struct {
	AccountRepository
	rateLimitCalls      atomic.Int32
	modelRateLimitCalls atomic.Int32
	sessionWindowCalls  atomic.Int32
	tempUnschedCalls    atomic.Int32
	updateExtraCalls    atomic.Int32
}

func (r *openAIImageLoginPollRateLimitRepoStub) SetRateLimited(_ context.Context, _ int64, _ time.Time) error {
	r.rateLimitCalls.Add(1)
	return nil
}

func (r *openAIImageLoginPollRateLimitRepoStub) SetModelRateLimit(_ context.Context, _ int64, _ string, _ time.Time, _ ...string) error {
	r.modelRateLimitCalls.Add(1)
	return nil
}

func (r *openAIImageLoginPollRateLimitRepoStub) UpdateSessionWindow(_ context.Context, _ int64, _, _ *time.Time, _ string) error {
	r.sessionWindowCalls.Add(1)
	return nil
}

func (r *openAIImageLoginPollRateLimitRepoStub) SetTempUnschedulable(_ context.Context, _ int64, _ time.Time, _ string) error {
	r.tempUnschedCalls.Add(1)
	return nil
}

func (r *openAIImageLoginPollRateLimitRepoStub) UpdateExtra(_ context.Context, _ int64, _ map[string]any) error {
	r.updateExtraCalls.Add(1)
	return nil
}

func TestOpenAIImageBackendLifecycleDefaults_MatchGpt2APIPollWindow(t *testing.T) {
	require.Equal(t, 300*time.Second, openAIImageConversationPollTimeout)
	require.Equal(t, 10*time.Second, openAIImageConversationInitialPollDelay)
	require.Equal(t, 10*time.Second, openAIImageConversationPollInterval)
}

func withOpenAIImageConversationPollTimings(t *testing.T, interval time.Duration, rawDelay time.Duration, timeout time.Duration) {
	t.Helper()
	oldInitialDelay := openAIImageConversationInitialPollDelay
	oldInterval := openAIImageConversationPollInterval
	oldRetryBackoffBase := openAIImageConversationRetryBackoffBase
	oldRawDelay := openAIImageConversationRawFallbackDelay
	oldTimeout := openAIImageConversationPollTimeout
	openAIImageConversationInitialPollDelay = 0
	openAIImageConversationPollInterval = interval
	openAIImageConversationRetryBackoffBase = interval
	openAIImageConversationRawFallbackDelay = rawDelay
	openAIImageConversationPollTimeout = timeout
	t.Cleanup(func() {
		openAIImageConversationInitialPollDelay = oldInitialDelay
		openAIImageConversationPollInterval = oldInterval
		openAIImageConversationRetryBackoffBase = oldRetryBackoffBase
		openAIImageConversationRawFallbackDelay = oldRawDelay
		openAIImageConversationPollTimeout = oldTimeout
	})
}

func TestOpenAIGatewayServiceParseOpenAIImagesRequest_JSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat","size":"1024x1024","quality":"high","stream":true}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	require.NotNil(t, parsed)
	require.Equal(t, "/v1/images/generations", parsed.Endpoint)
	require.Equal(t, "gpt-image-2", parsed.Model)
	require.Equal(t, "draw a cat", parsed.Prompt)
	require.True(t, parsed.Stream)
	require.Equal(t, "1024x1024", parsed.Size)
	require.Equal(t, "1K", parsed.SizeTier)
	require.Equal(t, OpenAIImagesCapabilityNative, parsed.RequiredCapability)
	require.False(t, parsed.Multipart)
}

func TestOpenAIGatewayServiceParseOpenAIImagesRequest_NormalizesBareBase64AndRejectsUnknownScheme(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &OpenAIGatewayService{}

	t.Run("bare base64 image", func(t *testing.T) {
		body := []byte(`{"model":"gpt-image-2","prompt":"edit","image":"` + openAIImagesTestPNGBase64 + `"}`)
		req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = req

		parsed, err := svc.ParseOpenAIImagesRequest(c, body)
		require.NoError(t, err)
		require.Equal(t, []string{"data:image/png;base64," + openAIImagesTestPNGBase64}, parsed.InputImageURLs)
		require.Len(t, parsed.referenceInputs, 1)
		require.Equal(t, parsed.InputImageURLs[0], parsed.referenceInputs[0].Value)
	})

	t.Run("unknown scheme", func(t *testing.T) {
		body := []byte(`{"model":"gpt-image-2","prompt":"edit","image":"javascript:alert(1)"}`)
		req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = req

		_, err := svc.ParseOpenAIImagesRequest(c, body)
		require.ErrorContains(t, err, "unsupported image reference scheme")
	})

	t.Run("empty image and mask values", func(t *testing.T) {
		for _, body := range [][]byte{
			[]byte(`{"model":"gpt-image-2","prompt":"edit","image":{"image_url":""}}`),
			[]byte(`{"model":"gpt-image-2","prompt":"edit","image":"https://example.com/source.png","mask":""}`),
		} {
			req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = req

			_, err := svc.ParseOpenAIImagesRequest(c, body)
			require.Error(t, err)
		}
	})
}

func TestOpenAIGatewayServiceParseOpenAIImagesRequest_ExplicitModelWithoutNativeOptionsRemainsBasic(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("model", "gpt-image-2"))
	require.NoError(t, writer.WriteField("prompt", "replace background"))
	require.NoError(t, writer.WriteField("size", "1536x1024"))
	part, err := writer.CreateFormFile("image", "source.png")
	require.NoError(t, err)
	_, err = part.Write([]byte("fake-image-bytes"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body.Bytes()))
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body.Bytes())
	require.NoError(t, err)
	require.NotNil(t, parsed)
	require.Equal(t, "/v1/images/edits", parsed.Endpoint)
	require.True(t, parsed.Multipart)
	require.Equal(t, "gpt-image-2", parsed.Model)
	require.Equal(t, "replace background", parsed.Prompt)
	require.Equal(t, "1536x1024", parsed.Size)
	require.Equal(t, "2K", parsed.SizeTier)
	require.Len(t, parsed.Uploads, 1)
	require.Equal(t, OpenAIImagesCapabilityNative, parsed.RequiredCapability)
}

func TestOpenAIImagesRequestModerationBody_JSONEditIncludesInputImageURLs(t *testing.T) {
	parsed := &OpenAIImagesRequest{
		Endpoint:       openAIImagesEditsEndpoint,
		Prompt:         "replace background",
		InputImageURLs: []string{"https://example.com/source.png"},
		MaskImageURL:   "https://example.com/mask.png",
	}

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIImages, parsed.ModerationBody())

	require.Equal(t, "replace background", input.Text)
	require.Equal(t, []string{"https://example.com/source.png", "https://example.com/mask.png"}, input.Images)
}

func TestOpenAIImagesRequestModerationBody_MultipartEditIncludesUploadsInMemory(t *testing.T) {
	parsed := &OpenAIImagesRequest{
		Endpoint: openAIImagesEditsEndpoint,
		Prompt:   "replace background",
		Uploads: []OpenAIImagesUpload{{
			FieldName:   "image",
			FileName:    "source.png",
			ContentType: "image/png",
			Data:        []byte("fake-image-bytes"),
		}},
		MaskUpload: &OpenAIImagesUpload{
			FieldName:   "mask",
			FileName:    "mask.png",
			ContentType: "image/png",
			Data:        []byte("fake-mask-bytes"),
		},
	}

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIImages, parsed.ModerationBody())

	require.Equal(t, "replace background", input.Text)
	require.Equal(t, []string{
		"data:image/png;base64,ZmFrZS1pbWFnZS1ieXRlcw==",
		"data:image/png;base64,ZmFrZS1tYXNrLWJ5dGVz",
	}, input.Images)

	log := (&ContentModerationService{}).buildLog(ContentModerationCheckInput{}, defaultContentModerationConfig(), ContentModerationActionAllow, false, "", 0, nil, input.ExcerptText(), nil, nil, "")
	require.Equal(t, "replace background", log.InputExcerpt)
	require.NotContains(t, log.InputExcerpt, "ZmFrZS")
}

func TestOpenAIGatewayServiceParseOpenAIImagesRequest_NormalizesOfficialAndCustomSizes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		size     string
		wantTier string
	}{
		{size: "1024x1024", wantTier: "1K"},
		{size: "1536x1024", wantTier: "2K"},
		{size: "1024x1536", wantTier: "2K"},
		{size: "2048x2048", wantTier: "2K"},
		{size: "2048x1152", wantTier: "2K"},
		{size: "3840x2160", wantTier: "4K"},
		{size: "2160x3840", wantTier: "4K"},
		{size: "1024X768", wantTier: "1K"},
		{size: "1280x768", wantTier: "2K"},
		{size: "2560x1440", wantTier: "4K"},
		{size: "2560x1600", wantTier: "4K"},
		{size: "auto", wantTier: "2K"},
	}

	svc := &OpenAIGatewayService{}
	for _, tt := range tests {
		t.Run(tt.size, func(t *testing.T) {
			body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat","size":"` + tt.size + `"}`)

			req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = req

			parsed, err := svc.ParseOpenAIImagesRequest(c, body)
			require.NoError(t, err)
			require.NotNil(t, parsed)
			require.Equal(t, tt.size, parsed.Size)
			require.Equal(t, tt.wantTier, parsed.SizeTier)
		})
	}
}

func TestOpenAIGatewayServiceParseOpenAIImagesRequest_UnknownSizesDoNotBlockPassthrough(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		size     string
		wantTier string
	}{
		{size: "2048x1153", wantTier: "2K"},
		{size: "4096x1024", wantTier: "4K"},
		{size: "3840x1024", wantTier: "4K"},
		{size: "512x512", wantTier: "1K"},
		{size: "invalid", wantTier: "2K"},
		{size: "999999999999999999999999999x2", wantTier: "2K"},
	}

	svc := &OpenAIGatewayService{}
	for _, tt := range tests {
		t.Run(tt.size, func(t *testing.T) {
			body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat","size":"` + tt.size + `"}`)

			req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = req

			parsed, err := svc.ParseOpenAIImagesRequest(c, body)
			require.NoError(t, err)
			require.NotNil(t, parsed)
			require.Equal(t, tt.size, parsed.Size)
			require.Equal(t, tt.wantTier, parsed.SizeTier)
		})
	}
}

func TestOpenAIGatewayServiceParseOpenAIImagesRequest_LegacyImageModelUnknownSizePassthrough(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-1.5","prompt":"draw a cat","size":"2048x1152"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	require.NotNil(t, parsed)
	require.Equal(t, "2048x1152", parsed.Size)
	require.Equal(t, "2K", parsed.SizeTier)
}

func TestOpenAIGatewayServiceParseOpenAIImagesRequest_MultipartEditWithMaskAndNativeOptions(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("model", "gpt-image-2"))
	require.NoError(t, writer.WriteField("prompt", "replace foreground"))
	require.NoError(t, writer.WriteField("output_format", "png"))
	require.NoError(t, writer.WriteField("input_fidelity", "high"))
	require.NoError(t, writer.WriteField("output_compression", "80"))
	require.NoError(t, writer.WriteField("partial_images", "2"))

	imageHeader := make(textproto.MIMEHeader)
	imageHeader.Set("Content-Disposition", `form-data; name="image"; filename="source.png"`)
	imageHeader.Set("Content-Type", "image/png")
	imagePart, err := writer.CreatePart(imageHeader)
	require.NoError(t, err)
	_, err = imagePart.Write([]byte("source-image-bytes"))
	require.NoError(t, err)

	maskHeader := make(textproto.MIMEHeader)
	maskHeader.Set("Content-Disposition", `form-data; name="mask"; filename="mask.png"`)
	maskHeader.Set("Content-Type", "image/png")
	maskPart, err := writer.CreatePart(maskHeader)
	require.NoError(t, err)
	_, err = maskPart.Write([]byte("mask-image-bytes"))
	require.NoError(t, err)

	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body.Bytes()))
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body.Bytes())
	require.NoError(t, err)
	require.NotNil(t, parsed)
	require.Len(t, parsed.Uploads, 1)
	require.NotNil(t, parsed.MaskUpload)
	require.True(t, parsed.HasMask)
	require.Equal(t, "png", parsed.OutputFormat)
	require.Equal(t, "high", parsed.InputFidelity)
	require.NotNil(t, parsed.OutputCompression)
	require.Equal(t, 80, *parsed.OutputCompression)
	require.NotNil(t, parsed.PartialImages)
	require.Equal(t, 2, *parsed.PartialImages)
	require.Equal(t, OpenAIImagesCapabilityNative, parsed.RequiredCapability)
}

func TestOpenAIGatewayServiceParseOpenAIImagesRequest_PromptOnlyDefaultsRemainBasic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"prompt":"draw a cat"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	require.NotNil(t, parsed)
	require.Equal(t, "gpt-image-2", parsed.Model)
	require.False(t, parsed.ExplicitModel)
	require.Equal(t, OpenAIImagesCapabilityBasic, parsed.RequiredCapability)
}

func TestOpenAIGatewayServiceParseOpenAIImagesRequest_JSONEditURLsWithoutNativeOptionsRemainBasic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{
		"model":"gpt-image-2",
		"prompt":"replace the background",
		"images":[{"image_url":"https://example.com/source.png"}],
		"mask":{"image_url":"https://example.com/mask.png"}
	}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	require.NotNil(t, parsed)
	require.Equal(t, []string{"https://example.com/source.png"}, parsed.InputImageURLs)
	require.Equal(t, "https://example.com/mask.png", parsed.MaskImageURL)
	require.True(t, parsed.HasMask)
	require.False(t, parsed.HasNativeOptions)
	require.Equal(t, OpenAIImagesCapabilityBasic, parsed.RequiredCapability)
}

func TestOpenAIGatewayServiceParseOpenAIImagesRequest_ResponseFormatURLRemainsBasic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"prompt":"draw a cat","response_format":"url"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	require.NotNil(t, parsed)
	require.Equal(t, "url", parsed.ResponseFormat)
	require.Equal(t, OpenAIImagesCapabilityBasic, parsed.RequiredCapability)
}

func TestOpenAIGatewayServiceParseOpenAIImagesRequest_ExplicitSizeRequiresNativeCapability(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"prompt":"draw a cat","size":"1024x1024"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	require.NotNil(t, parsed)
	require.Equal(t, OpenAIImagesCapabilityNative, parsed.RequiredCapability)
}

func TestOpenAIGatewayServiceApplyOpenAIImagesGroupRoutingPolicy_FreeOnlyPartialImagesDowngradesAndStripsOption(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat","partial_images":2}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{accountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:          1,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"plan_type": "free"},
		Extra: map[string]any{
			openAIOAuthWebBackendEnabledExtraKey: true,
		},
		GroupIDs: []int64{3},
	}}}}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	require.Equal(t, OpenAIImagesCapabilityNative, parsed.RequiredCapability)
	require.NotNil(t, parsed.PartialImages)

	groupID := int64(3)
	downgraded, changed, err := svc.ApplyOpenAIImagesGroupRoutingPolicy(context.Background(), &groupID, parsed)
	require.NoError(t, err)
	require.True(t, changed)
	require.Same(t, parsed, downgraded)
	require.Equal(t, OpenAIImagesCapabilityBasic, downgraded.RequiredCapability)
	require.Nil(t, downgraded.PartialImages)
	require.False(t, downgraded.HasNativeOptions)
}

func TestBuildOpenAIImageImagesMinimalJSONBody_DowngradedBackendRequestStripsPartialImages(t *testing.T) {
	partialImages := 2
	parsed := &OpenAIImagesRequest{
		Model:              "gpt-image-2",
		Prompt:             "draw a cat",
		N:                  1,
		PartialImages:      &partialImages,
		HasNativeOptions:   true,
		RequiredCapability: OpenAIImagesCapabilityNative,
	}
	downgradeOpenAIImagesRequestForBackend(parsed)

	body, contentType, err := buildOpenAIImageImagesMinimalJSONBody(parsed, "gpt-image-2")
	require.NoError(t, err)
	require.Equal(t, "application/json", contentType)
	require.False(t, gjson.GetBytes(body, "partial_images").Exists())
	require.Equal(t, "gpt-image-2", gjson.GetBytes(body, "model").String())
	require.Equal(t, "draw a cat", gjson.GetBytes(body, "prompt").String())
}

func TestOpenAIGatewayServiceApplyOpenAIImagesGroupRoutingPolicy_FreeOnlySizeQualityStyleDowngradesToBasic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const originalPrompt = `生成海报文字“你好世界”`
	body := []byte(`{"model":"gpt-image-2","prompt":"生成海报文字“你好世界”","size":"1536x1024","quality":"high","style":"vivid"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{accountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:          1,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"plan_type": "free"},
		Extra: map[string]any{
			openAIOAuthWebBackendEnabledExtraKey: true,
		},
		GroupIDs: []int64{3},
	}}}}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	require.Equal(t, OpenAIImagesCapabilityNative, parsed.RequiredCapability)

	groupID := int64(3)
	downgraded, changed, err := svc.ApplyOpenAIImagesGroupRoutingPolicy(context.Background(), &groupID, parsed)
	require.NoError(t, err)
	require.True(t, changed)
	require.Same(t, parsed, downgraded)
	require.Equal(t, OpenAIImagesCapabilityBasic, downgraded.RequiredCapability)
	require.Contains(t, downgraded.Prompt, "clean readable Chinese text")
	require.Equal(t, originalPrompt, openAIImagesOAuthBackendPrompt(downgraded))

	conversationRequest := buildOpenAIImageConversationRequest(downgraded, "parent-msg", nil, "auto")
	conversationBody := marshalOpenAIImagesTestJSON(t, conversationRequest)
	require.Equal(t, originalPrompt, gjson.GetBytes(conversationBody, "messages.0.content.parts.0").String())

	selection, _, err := svc.SelectAccountWithSchedulerForImages(context.Background(), &groupID, "sticky", downgraded.Model, nil, downgraded.RequiredCapability)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(1), selection.Account.ID)
}

func TestOpenAIGatewayServiceParseOpenAIImagesRequest_RejectsNonImageModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-5.4","prompt":"draw a cat"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.Nil(t, parsed)
	require.ErrorContains(t, err, `images endpoint requires an image model, got "gpt-5.4"`)
}

func TestOpenAIGatewayServiceParseOpenAIImagesRequest_AllowsGrokImageModels(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, model := range []string{"grok-imagine", "grok-imagine-image", "grok-imagine-image-quality", "grok-imagine-edit"} {
		t.Run(model, func(t *testing.T) {
			body := []byte(fmt.Sprintf(`{"model":%q,"prompt":"draw a cat","response_format":"b64_json"}`, model))
			req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = req

			svc := &OpenAIGatewayService{}
			parsed, err := svc.ParseOpenAIImagesRequest(c, body)
			require.NoError(t, err)
			require.NotNil(t, parsed)
			require.Equal(t, model, parsed.Model)
			require.Equal(t, OpenAIImagesCapabilityNative, parsed.RequiredCapability)
		})
	}
}

func TestOpenAIGatewayServiceParseOpenAIImagesRequest_JSONEditURLs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{
		"model":"gpt-image-2",
		"prompt":"replace the background",
		"images":[{"image_url":"https://example.com/source.png"}],
		"mask":{"image_url":"https://example.com/mask.png"},
		"input_fidelity":"high",
		"output_compression":90,
		"partial_images":2,
		"response_format":"url"
	}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	require.NotNil(t, parsed)
	require.Equal(t, []string{"https://example.com/source.png"}, parsed.InputImageURLs)
	require.Equal(t, "https://example.com/mask.png", parsed.MaskImageURL)
	require.Equal(t, "high", parsed.InputFidelity)
	require.NotNil(t, parsed.OutputCompression)
	require.Equal(t, 90, *parsed.OutputCompression)
	require.NotNil(t, parsed.PartialImages)
	require.Equal(t, 2, *parsed.PartialImages)
	require.True(t, parsed.HasMask)
	require.Equal(t, OpenAIImagesCapabilityNative, parsed.RequiredCapability)
}

func TestOpenAIGatewayServiceParseOpenAIImagesRequest_JSONEmptyMaskIsRejected(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{
		"model":"gpt-image-2",
		"prompt":"replace the background",
		"images":[{"image_url":"https://example.com/source.png"}],
		"mask":{}
	}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	_, err := svc.ParseOpenAIImagesRequest(c, body)
	require.ErrorContains(t, err, "mask must contain image_url")
}

func TestParseOpenAIImagesMultipartRequest_AcceptsImagesAliases(t *testing.T) {
	body, contentType := buildOpenAIImagesMultipartTestBody(t,
		map[string]string{
			"images":   "https://example.com/remote.png",
			"images[]": "data:image/png;base64," + openAIImagesTestPNGBase64,
		},
		[]openAIImagesMultipartTestFile{
			{fieldName: "image", fileName: "image.png", contentType: "image/png", data: []byte("image-bytes")},
			{fieldName: "image[]", fileName: "image-array.png", contentType: "image/png", data: []byte("image-array-bytes")},
		},
	)

	parsed := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint, ContentType: contentType, Multipart: true, N: 1}
	err := parseOpenAIImagesMultipartRequest(body, contentType, parsed)
	require.NoError(t, err)
	require.Equal(t, []string{"image", "image[]"}, collectOpenAIImagesUploadFieldNames(parsed.Uploads))
	require.ElementsMatch(t, []string{
		"https://example.com/remote.png",
		"data:image/png;base64," + openAIImagesTestPNGBase64,
	}, parsed.InputImageURLs)
}

func TestParseOpenAIImagesMultipartRequest_AcceptsImageNumberedAliases(t *testing.T) {
	body, contentType := buildOpenAIImagesMultipartTestBody(t,
		map[string]string{
			"image_2": openAIImagesTestPNGBase64,
		},
		[]openAIImagesMultipartTestFile{
			{fieldName: "image_1", fileName: "image-1.png", contentType: "image/png", data: []byte("image-1")},
		},
	)

	parsed := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint, ContentType: contentType, Multipart: true, N: 1}
	err := parseOpenAIImagesMultipartRequest(body, contentType, parsed)
	require.NoError(t, err)
	require.Equal(t, []string{"image_1"}, collectOpenAIImagesUploadFieldNames(parsed.Uploads))
	require.Equal(t, []string{openAIImagesTestPNGBase64}, parsed.InputImageURLs)
}

func TestParseOpenAIImagesMultipartRequest_AcceptsLargeBase64TextReferencePart(t *testing.T) {
	decoded := bytes.Repeat([]byte{0}, (openAIImageMaxUploadPartSize*3/4)+1)
	encoded := base64.StdEncoding.EncodeToString(decoded)
	require.Greater(t, len(encoded), openAIImageMaxUploadPartSize)
	require.LessOrEqual(t, len(encoded), maxOpenAIImagesMultipartReferenceTextPartSize())

	body, contentType := buildOpenAIImagesMultipartTestBody(t,
		map[string]string{
			"image": encoded,
		},
		nil,
	)

	parsed := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint, ContentType: contentType, Multipart: true, N: 1}
	err := parseOpenAIImagesMultipartRequest(body, contentType, parsed)
	require.NoError(t, err)
	require.Len(t, parsed.InputImageURLs, 1)
	require.Equal(t, len(encoded), len(parsed.InputImageURLs[0]))
}

func TestParseOpenAIImagesMultipartRequest_AllowsMoreThanFourReferencesIncludingMask(t *testing.T) {
	body, contentType := buildOpenAIImagesMultipartTestBodyOrdered(t,
		[]openAIImagesMultipartTestField{
			{name: "image", value: "https://example.com/1.png"},
			{name: "image[]", value: "https://example.com/2.png"},
			{name: "images", value: "https://example.com/3.png"},
			{name: "image_4", value: "https://example.com/4.png"},
			{name: "mask", value: "https://example.com/mask.png"},
		},
		nil,
	)

	parsed := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint, ContentType: contentType, Multipart: true, N: 1}
	err := parseOpenAIImagesMultipartRequest(body, contentType, parsed)
	require.NoError(t, err)
	inputs, err := collectOpenAIReferenceInputs(parsed)
	require.NoError(t, err)
	require.Len(t, inputs, 5)
}

func TestCollectOpenAIReferenceInputs_PreservesMultipartReferenceOrder(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("image", "https://example.com/source.png"))
	fileHeader := make(textproto.MIMEHeader)
	fileHeader.Set("Content-Disposition", `form-data; name="images[]"; filename="source-2.png"`)
	fileHeader.Set("Content-Type", "image/png")
	filePart, err := writer.CreatePart(fileHeader)
	require.NoError(t, err)
	_, err = filePart.Write([]byte("source-2"))
	require.NoError(t, err)
	require.NoError(t, writer.WriteField("mask", "data:image/png;base64,"+openAIImagesTestPNGBase64))
	require.NoError(t, writer.Close())

	contentType := writer.FormDataContentType()
	parsed := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint, ContentType: contentType, Multipart: true, N: 1}
	err = parseOpenAIImagesMultipartRequest(body.Bytes(), contentType, parsed)
	require.NoError(t, err)

	inputs, err := collectOpenAIReferenceInputs(parsed)
	require.NoError(t, err)
	require.Equal(t, []string{"image", "images[]", "mask"}, collectOpenAIReferenceInputFieldNames(inputs))
	require.Equal(t, "https://example.com/source.png", inputs[0].Value)
	require.NotNil(t, inputs[1].Upload)
	require.Equal(t, "source-2.png", inputs[1].Upload.FileName)
	require.Equal(t, "data:image/png;base64,"+openAIImagesTestPNGBase64, inputs[2].Value)
}

func TestCollectOpenAIReferenceInputs_PreservesJSONReferenceOrder(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{
		"mask":{"image_url":"https://example.com/mask.png"},
		"images":[
			{"image_url":"https://example.com/source-1.png"},
			{"image_url":"https://example.com/source-2.png"}
		],
		"prompt":"replace the background"
	}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	inputs, err := collectOpenAIReferenceInputs(parsed)
	require.NoError(t, err)
	require.Equal(t, []string{"mask", "image", "image"}, collectOpenAIReferenceInputFieldNames(inputs))
	require.Equal(t, "https://example.com/mask.png", inputs[0].Value)
	require.Equal(t, "https://example.com/source-1.png", inputs[1].Value)
	require.Equal(t, "https://example.com/source-2.png", inputs[2].Value)
}

func TestParseOpenAIImagesMultipartRequest_CollectsMaskForBackendReferences(t *testing.T) {
	body, contentType := buildOpenAIImagesMultipartTestBodyOrdered(t,
		[]openAIImagesMultipartTestField{
			{name: "image", value: "https://example.com/source.png"},
			{name: "mask", value: "data:image/png;base64," + openAIImagesTestPNGBase64},
		},
		nil,
	)

	parsed := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint, ContentType: contentType, Multipart: true, N: 1}
	err := parseOpenAIImagesMultipartRequest(body, contentType, parsed)
	require.NoError(t, err)
	require.Equal(t, []string{"https://example.com/source.png"}, parsed.InputImageURLs)
	require.Equal(t, "data:image/png;base64,"+openAIImagesTestPNGBase64, parsed.MaskImageURL)
	require.True(t, parsed.HasMask)

	inputs, err := collectOpenAIReferenceInputs(parsed)
	require.NoError(t, err)
	require.Equal(t, []string{"image", "mask"}, collectOpenAIReferenceInputFieldNames(inputs))
	require.Equal(t, "https://example.com/source.png", inputs[0].Value)
	require.Equal(t, "data:image/png;base64,"+openAIImagesTestPNGBase64, inputs[1].Value)
}

func TestParseOpenAIImagesMultipartRequest_EmptyMaskFileIsRejected(t *testing.T) {
	body, contentType := buildOpenAIImagesMultipartTestBody(t,
		map[string]string{
			"image": "https://example.com/source.png",
		},
		[]openAIImagesMultipartTestFile{
			{fieldName: "mask", fileName: "mask.png", contentType: "image/png", data: nil},
		},
	)

	parsed := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint, ContentType: contentType, Multipart: true, N: 1}
	err := parseOpenAIImagesMultipartRequest(body, contentType, parsed)
	require.ErrorContains(t, err, "mask image reference must not be empty")
}

func TestDecodeOpenAIReferenceInputs_HTTPURL(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"image/png"},
		},
		Body: io.NopCloser(bytes.NewReader([]byte("remote-image-bytes"))),
	}}
	svc := &OpenAIGatewayService{httpUpstream: upstream}

	uploads, err := svc.decodeOpenAIReferenceInputs(context.Background(), []openAIReferenceInput{{
		FieldName: "image",
		Value:     "https://example.com/assets/source.png",
	}})
	require.NoError(t, err)
	require.Len(t, uploads, 1)
	require.Equal(t, "image", uploads[0].FieldName)
	require.Equal(t, "source.png", uploads[0].FileName)
	require.Equal(t, "image/png", uploads[0].ContentType)
	require.Equal(t, []byte("remote-image-bytes"), uploads[0].Data)
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, "https://example.com/assets/source.png", upstream.lastReq.URL.String())
}

func TestDecodeOpenAIReferenceInputs_HTTPURLEmitsDownloadProgress(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
	ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
	c.Request = req.WithContext(ctx)

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"image/jpeg"},
		},
		Body: io.NopCloser(bytes.NewReader([]byte("remote-image-bytes"))),
	}}
	svc := &OpenAIGatewayService{httpUpstream: upstream}

	uploads, err := svc.decodeOpenAIReferenceInputs(ctx, []openAIReferenceInput{{
		FieldName: "image",
		Value:     "https://example.com/assets/source.jpg",
	}})
	require.NoError(t, err)
	require.Len(t, uploads, 1)

	events := parseOpenAIImageTestSSEEvents(rec.Body.String())
	require.NotEmpty(t, events)
	require.Contains(t, rec.Body.String(), "正在下载 source.jpg")
}

func TestUploadOpenAIImageFiles_ProgressIncludesUploadFileName(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
	ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
	c.Request = req.WithContext(ctx)

	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case openAIChatGPTFilesURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"file_id":"uploaded-file","upload_url":"https://upload.example.com/uploaded-file"}`)), nil
		case "https://upload.example.com/uploaded-file":
			return newOpenAIImageTestHTTPResponse(req, http.StatusCreated, nil, nil), nil
		case openAIChatGPTFilesURL + "/uploaded-file/uploaded":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
		default:
			return nil, fmt.Errorf("unexpected upload request: %s %s", req.Method, req.URL.String())
		}
	})

	uploaded, err := uploadOpenAIImageFiles(ctx, client, http.Header{"User-Agent": []string{"test-agent"}}, []OpenAIImagesUpload{{
		FieldName:   "file",
		FileName:    "商品信息.txt",
		ContentType: "text/plain",
		Data:        []byte("hello"),
	}})
	require.NoError(t, err)
	require.Len(t, uploaded, 1)
	require.Contains(t, rec.Body.String(), "正在上传 商品信息.txt")
}

func TestDecodeOpenAIReferenceInputs_DataURL(t *testing.T) {
	svc := &OpenAIGatewayService{}

	uploads, err := svc.decodeOpenAIReferenceInputs(context.Background(), []openAIReferenceInput{{
		FieldName: "image",
		Value:     "data:image/png;base64," + openAIImagesTestPNGBase64,
	}})
	require.NoError(t, err)
	require.Len(t, uploads, 1)
	require.Equal(t, "image", uploads[0].FieldName)
	require.Equal(t, "image/png", uploads[0].ContentType)
	require.NotEmpty(t, uploads[0].FileName)
	require.NotEmpty(t, uploads[0].Data)
}

func TestDecodeOpenAIReferenceInputs_FileDataURLAllowsTextPlain(t *testing.T) {
	svc := &OpenAIGatewayService{}

	uploads, err := svc.decodeOpenAIReferenceInputs(context.Background(), []openAIReferenceInput{{
		FieldName: "file",
		Value:     "data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte("hello file")),
	}})
	require.NoError(t, err)
	require.Len(t, uploads, 1)
	require.Equal(t, "file", uploads[0].FieldName)
	require.Equal(t, "reference_1.txt", uploads[0].FileName)
	require.Equal(t, "text/plain", uploads[0].ContentType)
	require.Equal(t, []byte("hello file"), uploads[0].Data)
}

func TestDecodeOpenAIReferenceInputs_Base64(t *testing.T) {
	svc := &OpenAIGatewayService{}

	uploads, err := svc.decodeOpenAIReferenceInputs(context.Background(), []openAIReferenceInput{{
		FieldName: "image",
		Value:     openAIImagesTestPNGBase64,
	}})
	require.NoError(t, err)
	require.Len(t, uploads, 1)
	require.Equal(t, "image", uploads[0].FieldName)
	require.Equal(t, "image/png", uploads[0].ContentType)
	require.NotEmpty(t, uploads[0].FileName)
	require.NotEmpty(t, uploads[0].Data)
}

func TestCollectOpenAIImagePointers_RecognizesDirectAssets(t *testing.T) {
	items := collectOpenAIImagePointers([]byte(`{
		"revised_prompt": "cat astronaut",
		"parts": [
			{"b64_json":"QUJD"},
			{"download_url":"https://files.oaiusercontent.com/image.png?sig=1"},
			{"asset_pointer":"file-service://file_123"}
		]
	}`))

	require.Len(t, items, 3)
	var sawBase64, sawURL, sawPointer bool
	for _, item := range items {
		if item.B64JSON == "QUJD" {
			sawBase64 = true
			require.Equal(t, "cat astronaut", item.Prompt)
		}
		if item.DownloadURL == "https://files.oaiusercontent.com/image.png?sig=1" {
			sawURL = true
		}
		if item.Pointer == "file-service://file_123" {
			sawPointer = true
		}
	}
	require.True(t, sawBase64)
	require.True(t, sawURL)
	require.True(t, sawPointer)
}

func TestFilterOpenAIImagePointerInfosByInputFileIDs_RemovesUploadedInputsAndKeepsOutputs(t *testing.T) {
	items := []openAIImagePointerInfo{
		{Pointer: "file-service://input-file", Prompt: "input"},
		{Pointer: "sediment://input-mask"},
		{Pointer: "file-service://output-file", Prompt: "refined cat"},
		{DownloadURL: "https://files.oaiusercontent.com/output.png", Prompt: "refined cat"},
	}

	filtered := filterOpenAIImagePointerInfosByInputFileIDs(items, map[string]struct{}{
		"input-file": {},
		"input-mask": {},
	})
	require.Len(t, filtered, 2)
	require.Equal(t, "file-service://output-file", filtered[0].Pointer)
	require.Equal(t, "refined cat", filtered[0].Prompt)
	require.Equal(t, "https://files.oaiusercontent.com/output.png", filtered[1].DownloadURL)
	require.Equal(t, "refined cat", filtered[1].Prompt)
}

func TestUploadOpenAIImageFiles_UploadsReferencesConcurrentlyAndPreservesOrder(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	firstSlotStarted := make(chan struct{})
	secondSlotStarted := make(chan struct{})
	releaseFirstSlot := make(chan struct{})
	var firstSlotOnce sync.Once
	var secondSlotOnce sync.Once
	var releaseFirstSlotOnce sync.Once
	signalFirstSlotStarted := func() {
		firstSlotOnce.Do(func() { close(firstSlotStarted) })
	}
	signalSecondSlotStarted := func() {
		secondSlotOnce.Do(func() { close(secondSlotStarted) })
	}
	releaseFirstSlotRequest := func() {
		releaseFirstSlotOnce.Do(func() { close(releaseFirstSlot) })
	}

	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodPost && req.URL.String() == openAIChatGPTFilesURL:
			body, err := io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
			fileName := gjson.GetBytes(body, "file_name").String()
			switch fileName {
			case "first.png":
				signalFirstSlotStarted()
				select {
				case <-releaseFirstSlot:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"file_id":"file-first","upload_url":"https://upload.example.com/file-first"}`)), nil
			case "second.png":
				signalSecondSlotStarted()
				releaseFirstSlotRequest()
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"file_id":"file-second","upload_url":"https://upload.example.com/file-second"}`)), nil
			default:
				return nil, fmt.Errorf("unexpected upload slot file_name: %q", fileName)
			}
		case req.Method == http.MethodPut && req.URL.String() == "https://upload.example.com/file-first":
			return newOpenAIImageTestHTTPResponse(req, http.StatusCreated, nil, []byte(`{"ok":true}`)), nil
		case req.Method == http.MethodPut && req.URL.String() == "https://upload.example.com/file-second":
			return newOpenAIImageTestHTTPResponse(req, http.StatusCreated, nil, []byte(`{"ok":true}`)), nil
		case req.Method == http.MethodPost && req.URL.String() == openAIChatGPTFilesURL+"/file-first/uploaded":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
		case req.Method == http.MethodPost && req.URL.String() == openAIChatGPTFilesURL+"/file-second/uploaded":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
		default:
			return nil, fmt.Errorf("unexpected upload request: %s %s", req.Method, req.URL.String())
		}
	})

	type uploadResult struct {
		uploaded []openAIUploadedImage
		err      error
	}
	resultCh := make(chan uploadResult, 1)
	go func() {
		uploaded, err := uploadOpenAIImageFiles(ctx, client, http.Header{"User-Agent": []string{"test-agent"}}, []OpenAIImagesUpload{
			{
				FieldName:   "image",
				FileName:    "first.png",
				ContentType: "image/png",
				Data:        []byte("first image bytes"),
				Width:       1,
				Height:      1,
			},
			{
				FieldName:   "image",
				FileName:    "second.png",
				ContentType: "image/png",
				Data:        []byte("second image bytes"),
				Width:       1,
				Height:      1,
			},
		})
		resultCh <- uploadResult{uploaded: uploaded, err: err}
	}()

	select {
	case <-firstSlotStarted:
	case <-time.After(time.Second):
		releaseFirstSlotRequest()
		t.Fatal("first upload slot request did not start before timeout")
	}

	select {
	case <-secondSlotStarted:
	case <-time.After(500 * time.Millisecond):
		releaseFirstSlotRequest()
		select {
		case result := <-resultCh:
			require.NoError(t, result.err)
		case <-time.After(time.Second):
			cancel()
		}
		t.Fatal("second upload slot request did not start before timeout")
	}

	releaseFirstSlotRequest()
	var result uploadResult
	select {
	case result = <-resultCh:
	case <-time.After(time.Second):
		cancel()
		t.Fatal("upload did not finish before timeout")
	}
	require.NoError(t, result.err)
	require.Len(t, result.uploaded, 2)
	require.Equal(t, "file-first", result.uploaded[0].FileID)
	require.Equal(t, "file-second", result.uploaded[1].FileID)
}

func TestUploadOpenAIImageFiles_DoesNotEmitProgressForQueuedUploadsAfterCancel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	baseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)

	allInitialUploadsStarted := make(chan struct{})
	var allInitialUploadsStartedOnce sync.Once
	var initialUploadStarts atomic.Int32
	var queuedCreateCalls atomic.Int32
	markInitialUploadStarted := func() {
		if initialUploadStarts.Add(1) == int32(openAIImageUploadConcurrencyLimit) {
			allInitialUploadsStartedOnce.Do(func() { close(allInitialUploadsStarted) })
		}
	}

	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPost || req.URL.String() != openAIChatGPTFilesURL {
			return nil, fmt.Errorf("unexpected upload slot request: %s %s", req.Method, req.URL.String())
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		switch fileName := gjson.GetBytes(body, "file_name").String(); fileName {
		case "cancel-trigger.png":
			markInitialUploadStarted()
			select {
			case <-allInitialUploadsStarted:
				return newOpenAIImageTestHTTPResponse(req, http.StatusBadRequest, nil, []byte(`{"detail":"cancel trigger failed"}`)), nil
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		case "blocked-2.png", "blocked-3.png", "blocked-4.png":
			markInitialUploadStarted()
			<-req.Context().Done()
			return nil, req.Context().Err()
		case "queued-after-cancel.png":
			queuedCreateCalls.Add(1)
			return nil, fmt.Errorf("queued upload should not start an HTTP request")
		default:
			return nil, fmt.Errorf("unexpected upload slot file_name: %q", fileName)
		}
	})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
	ctx := WithOpenAIResponsesImageProgressWriter(baseCtx, writer)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

	uploaded, err := uploadOpenAIImageFiles(ctx, client, http.Header{"User-Agent": []string{"test-agent"}}, []OpenAIImagesUpload{
		{FieldName: "image", FileName: "cancel-trigger.png", ContentType: "image/png", Data: []byte("first image bytes"), Width: 1, Height: 1},
		{FieldName: "image", FileName: "blocked-2.png", ContentType: "image/png", Data: []byte("second image bytes"), Width: 1, Height: 1},
		{FieldName: "image", FileName: "blocked-3.png", ContentType: "image/png", Data: []byte("third image bytes"), Width: 1, Height: 1},
		{FieldName: "image", FileName: "blocked-4.png", ContentType: "image/png", Data: []byte("fourth image bytes"), Width: 1, Height: 1},
		{FieldName: "image", FileName: "queued-after-cancel.png", ContentType: "image/png", Data: []byte("queued image bytes"), Width: 1, Height: 1},
	})
	require.Nil(t, uploaded)
	require.Error(t, err)
	require.Zero(t, queuedCreateCalls.Load())

	body := rec.Body.String()
	for _, fileName := range []string{"cancel-trigger.png", "blocked-2.png", "blocked-3.png", "blocked-4.png"} {
		require.Contains(t, body, "正在上传 "+fileName, "expected uploading_input reasoning delta for initially running file %s in %s", fileName, body)
	}
	require.NotContains(t, body, "正在上传 queued-after-cancel.png", "queued upload emitted uploading_input reasoning delta after cancellation: %s", body)
}

func TestUploadOpenAIImageFiles_RetriesTransientFailuresAcrossAllSteps(t *testing.T) {
	var createCalls, uploadCalls, uploadedCalls int
	createTransientBody := newOpenAIImagesTrackingReadCloser(`{"detail":"slot overloaded"}`)
	uploadTransientBody := newOpenAIImagesTrackingReadCloser(`{"detail":"slow down"}`)
	uploadedTransientBody := newOpenAIImagesTrackingReadCloser(`{"detail":"too many requests"}`)
	uploadSuccessBody := newOpenAIImagesTrackingReadCloser(`{"ok":true}`)

	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodPost && req.URL.String() == openAIChatGPTFilesURL:
			createCalls++
			switch createCalls {
			case 1:
				return nil, errors.New("dial tcp: reset")
			case 2:
				return newOpenAIImagesTrackedHTTPResponse(req, http.StatusInternalServerError, createTransientBody), nil
			case 3:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"file_id":"input-file","upload_url":"https://upload.example.com/input-file"}`)), nil
			default:
				t.Fatalf("unexpected create upload slot call: %d", createCalls)
				return nil, fmt.Errorf("unexpected create upload slot call")
			}
		case req.Method == http.MethodPut && req.URL.String() == "https://upload.example.com/input-file":
			uploadCalls++
			switch uploadCalls {
			case 1:
				return newOpenAIImagesTrackedHTTPResponse(req, http.StatusRequestTimeout, uploadTransientBody), nil
			case 2:
				return &http.Response{StatusCode: http.StatusCreated, Header: http.Header{}, Body: uploadSuccessBody, Request: req}, nil
			default:
				t.Fatalf("unexpected upload bytes call: %d", uploadCalls)
				return nil, fmt.Errorf("unexpected upload bytes call")
			}
		case req.Method == http.MethodPost && req.URL.String() == openAIChatGPTFilesURL+"/input-file/uploaded":
			uploadedCalls++
			switch uploadedCalls {
			case 1:
				return newOpenAIImagesTrackedHTTPResponse(req, http.StatusTooManyRequests, uploadedTransientBody), nil
			case 2:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
			default:
				t.Fatalf("unexpected mark uploaded call: %d", uploadedCalls)
				return nil, fmt.Errorf("unexpected mark uploaded call")
			}
		default:
			t.Fatalf("unexpected upload request: %s %s", req.Method, req.URL.String())
			return nil, fmt.Errorf("unexpected upload request")
		}
	})

	uploaded, err := uploadOpenAIImageFiles(context.Background(), client, http.Header{"User-Agent": []string{"test-agent"}}, []OpenAIImagesUpload{{
		FieldName:   "image",
		FileName:    "input.png",
		ContentType: "image/png",
		Data:        []byte("PNGDATA"),
		Width:       1,
		Height:      1,
	}})
	require.NoError(t, err)
	require.Len(t, uploaded, 1)
	require.Equal(t, "input-file", uploaded[0].FileID)
	require.Equal(t, 3, createCalls)
	require.Equal(t, 2, uploadCalls)
	require.Equal(t, 2, uploadedCalls)
	require.True(t, createTransientBody.closed)
	require.True(t, uploadTransientBody.closed)
	require.True(t, uploadedTransientBody.closed)
	require.True(t, uploadSuccessBody.closed)
	require.Greater(t, createTransientBody.read, 0)
	require.Greater(t, uploadTransientBody.read, 0)
	require.Greater(t, uploadedTransientBody.read, 0)
	require.Greater(t, uploadSuccessBody.read, 0)
}

func TestUploadOpenAIImageFiles_StopsAfterThreeTransientFailures(t *testing.T) {
	var createCalls int
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodPost, req.Method)
		require.Equal(t, openAIChatGPTFilesURL, req.URL.String())
		createCalls++
		return newOpenAIImageTestHTTPResponse(req, http.StatusBadGateway, nil, []byte(`{"detail":"upstream unavailable"}`)), nil
	})

	uploaded, err := uploadOpenAIImageFiles(context.Background(), client, http.Header{}, []OpenAIImagesUpload{{Data: []byte("PNGDATA")}})
	require.Nil(t, uploaded)
	require.ErrorContains(t, err, "upstream unavailable")
	require.Equal(t, 3, createCalls)
}

func TestUploadOpenAIImageFiles_DoesNotRetryNonTransientFailures(t *testing.T) {
	var createCalls int
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodPost, req.Method)
		require.Equal(t, openAIChatGPTFilesURL, req.URL.String())
		createCalls++
		return newOpenAIImageTestHTTPResponse(req, http.StatusBadRequest, nil, []byte(`{"detail":"invalid image"}`)), nil
	})

	uploaded, err := uploadOpenAIImageFiles(context.Background(), client, http.Header{}, []OpenAIImagesUpload{{Data: []byte("PNGDATA")}})
	require.Nil(t, uploaded)
	require.ErrorContains(t, err, "invalid image")
	require.Equal(t, 1, createCalls)
}

func TestPollOpenAIImageConversation_PrefersToolOutputsAndFiltersInputPointers(t *testing.T) {
	withOpenAIImageConversationPollTimings(t, time.Millisecond, 50*time.Millisecond, 100*time.Millisecond)

	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodGet, req.Method)
		require.Equal(t, "https://chatgpt.com/backend-api/conversation/conv_tool", req.URL.String())
		body := []byte(`{
			"id":"conv_tool","current_node":"tool_1",
			"mapping": {
				"user_1":{"message":{"id":"user_1","author":{"role":"user"}}},
				"tool_1": {
					"parent":"user_1",
					"message": {
						"id":"tool_1","parent_id":"user_1",
						"author": {"role": "tool"},
						"metadata": {"async_task_type": "image_gen", "image_gen_title": "refined cat"},
						"content": {
							"content_type": "multimodal_text",
							"parts": [
								{"asset_pointer": "file-service://input-file"},
								{"asset_pointer": "sediment://input-mask"},
								{"asset_pointer": "file-service://output-file"}
							]
						},
						"create_time": 1
					}
				}
			},
			"raw": "sediment://raw-preview"
		}`)
		return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, body), nil
	})

	pointers, err := pollOpenAIImageConversation(context.Background(), client, http.Header{}, "conv_tool", map[string]struct{}{
		"input-file": {},
		"input-mask": {},
	}, openAIImageBackendConversationScope{UserMessageID: "user_1"})
	require.NoError(t, err)
	require.Len(t, pointers, 1)
	require.Equal(t, "file-service://output-file", pointers[0].Pointer)
	require.Equal(t, "refined cat", pointers[0].Prompt)
}

func TestPollOpenAIImageConversation_DelaysRawPointerFallbackAndFiltersInputPointers(t *testing.T) {
	withOpenAIImageConversationPollTimings(t, time.Millisecond, 2*time.Millisecond, 40*time.Millisecond)

	var calls atomic.Int32
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		require.Equal(t, http.MethodGet, req.Method)
		body := []byte(`{
			"id":"conv_raw","current_node":"tool_1",
			"mapping":{
				"user_1":{"message":{"id":"user_1","author":{"role":"user"}}},
				"tool_1":{"parent":"user_1","message":{"id":"tool_1","parent_id":"user_1","author":{"role":"assistant"},"channel":"final","recipient":"all","content":{"content_type":"multimodal_text","parts":[{"asset_pointer":"file-service://input-file"},{"asset_pointer":"sediment://input-mask"},{"asset_pointer":"sediment://output-attachment"}]}}}
			},
			"raw": "file-service://unscoped-fake"
		}`)
		return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, body), nil
	})

	pointers, err := pollOpenAIImageConversation(context.Background(), client, http.Header{}, "conv_raw", map[string]struct{}{
		"input-file": {},
		"input-mask": {},
	}, openAIImageBackendConversationScope{UserMessageID: "user_1"})
	require.NoError(t, err)
	require.GreaterOrEqual(t, calls.Load(), int32(2))
	require.Len(t, pointers, 1)
	require.Equal(t, "sediment://output-attachment", pointers[0].Pointer)
}

func TestPollOpenAIImageConversation_RetriesTransientRateLimit(t *testing.T) {
	withOpenAIImageConversationPollTimings(t, time.Millisecond, 50*time.Millisecond, 100*time.Millisecond)

	var calls atomic.Int32
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		attempt := calls.Add(1)
		require.Equal(t, http.MethodGet, req.Method)
		require.Equal(t, "https://chatgpt.com/backend-api/conversation/conv_retry_429", req.URL.String())
		if attempt == 1 {
			return newOpenAIImageTestHTTPResponse(req, http.StatusTooManyRequests, http.Header{
				"Retry-After":  []string{"0"},
				"X-Request-Id": []string{"req-poll-429"},
			}, []byte(`{"detail":"conversation document not ready"}`)), nil
		}
		body := []byte(`{
			"id":"conv_retry_429","current_node":"tool_1",
			"mapping": {
				"user_1":{"message":{"id":"user_1","author":{"role":"user"}}},
				"tool_1": {
					"parent":"user_1",
					"message": {
						"id":"tool_1","parent_id":"user_1",
						"author": {"role": "tool"},
						"metadata": {"async_task_type": "image_gen", "image_gen_title": "retry cat"},
						"content": {
							"content_type": "multimodal_text",
							"parts": [{"asset_pointer": "file-service://output-after-retry"}]
						},
						"create_time": 1
					}
				}
			}
		}`)
		return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, body), nil
	})

	pointers, err := pollOpenAIImageConversation(context.Background(), client, http.Header{}, "conv_retry_429", nil, openAIImageBackendConversationScope{UserMessageID: "user_1"})
	require.NoError(t, err)
	require.Equal(t, int32(2), calls.Load())
	require.Len(t, pointers, 1)
	require.Equal(t, "file-service://output-after-retry", pointers[0].Pointer)
	require.Equal(t, "retry cat", pointers[0].Prompt)
}

func TestOpenAIImageConversationRetrySleep_UsesBackoffAboveConfiguredFloor(t *testing.T) {
	timing := openAIImageBackendTimingOptionsFromConfig(OpenAIImageBackendConfig{
		PollTimeoutSeconds:     300,
		PollMinIntervalSeconds: 10,
	})
	require.Equal(t, time.Second, timing.RetryBackoffBase)
	require.Equal(t, 10*time.Second, openAIImageConversationRetrySleep(1, nil, timing))
	require.Equal(t, 16*time.Second, openAIImageConversationRetrySleep(4, nil, timing))
}

func TestOpenAIImageConversationRetrySleep_FloorsRetryAfterToMinInterval(t *testing.T) {
	minInterval := 5 * time.Millisecond
	past := time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat)
	for _, tc := range []struct {
		name    string
		headers http.Header
	}{
		{name: "zero", headers: http.Header{"Retry-After": []string{"0"}}},
		{name: "negative", headers: http.Header{"Retry-After": []string{"-1"}}},
		{name: "past date", headers: http.Header{"Retry-After": []string{past}}},
		{name: "below minimum", headers: http.Header{"Retry-After": []string{"0.001"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sleepFor := openAIImageConversationRetrySleep(1, tc.headers, openAIImageBackendTimingOptions{PollMinInterval: minInterval})
			require.GreaterOrEqual(t, sleepFor, minInterval)
		})
	}
}

func TestPollOpenAIImageConversation_UsesConfiguredTimingOptions(t *testing.T) {
	var calls atomic.Int32
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"mapping":{}}`)), nil
	})

	started := time.Now()
	pointers, err := pollOpenAIImageConversation(context.Background(), client, http.Header{}, "conv_configured_timing", nil, openAIImageBackendTimingOptions{
		PollTimeout:     100 * time.Millisecond,
		PollMinInterval: 5 * time.Millisecond,
	}, openAIUpstreamErrorBodyReadLimit, openAIImageBackendConversationScope{UserMessageID: "user_1"})
	elapsed := time.Since(started)

	require.Nil(t, pointers)
	require.ErrorContains(t, err, "timed out waiting for image output")
	require.GreaterOrEqual(t, calls.Load(), int32(2))
	require.Less(t, elapsed, 250*time.Millisecond)
}

func TestBuildOpenAIImageConversationRequest_UsesReferenceBridgeForJSONEdits(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{
		"model":"gpt-image-2",
		"prompt":"replace the background",
		"images":[
			{"image_url":"data:image/png;base64,` + openAIImagesTestPNGBase64 + `"},
			{"image_url":"data:image/png;base64,` + openAIImagesTestPNGBase64 + `"}
		],
		"mask":{"image_url":"data:image/png;base64,` + openAIImagesTestPNGBase64 + `"}
	}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	inputs, err := collectOpenAIReferenceInputs(parsed)
	require.NoError(t, err)
	require.Equal(t, []string{"image", "image", "mask"}, collectOpenAIReferenceInputFieldNames(inputs))

	decodedUploads, err := svc.decodeOpenAIReferenceInputs(context.Background(), inputs)
	require.NoError(t, err)
	require.Len(t, decodedUploads, 3)
	require.Equal(t, []string{"image", "image", "mask"}, collectOpenAIImagesUploadFieldNames(decodedUploads))

	uploaded := make([]openAIUploadedImage, 0, len(decodedUploads))
	for i, upload := range decodedUploads {
		uploaded = append(uploaded, openAIUploadedImage{
			FieldName: upload.FieldName,
			FileID:    fmt.Sprintf("file_%d", i+1),
			FileName:  upload.FileName,
			FileSize:  len(upload.Data),
			MimeType:  upload.ContentType,
		})
	}

	conversationRequest := buildOpenAIImageConversationRequest(parsed, "parent-msg", uploaded, "auto")
	conversationBody := marshalOpenAIImagesTestJSON(t, conversationRequest)
	require.Equal(t, "multimodal_text", gjson.GetBytes(conversationBody, "messages.0.content.content_type").String())
	require.Equal(t, "file-service://file_1", gjson.GetBytes(conversationBody, "messages.0.content.parts.0.asset_pointer").String())
	require.Equal(t, "file-service://file_2", gjson.GetBytes(conversationBody, "messages.0.content.parts.1.asset_pointer").String())
	require.Equal(t, "file-service://file_3", gjson.GetBytes(conversationBody, "messages.0.content.parts.2.asset_pointer").String())
	require.Equal(t, "replace the background", gjson.GetBytes(conversationBody, "messages.0.content.parts.3").String())
	require.Len(t, gjson.GetBytes(conversationBody, "messages.0.metadata.attachments").Array(), 3)
}

func TestBuildOpenAIImageConversationRequest_PreservesTextHeavyPromptVerbatim(t *testing.T) {
	const originalPrompt = `生成海报，标题写“你好世界”`
	parsed := &OpenAIImagesRequest{Prompt: originalPrompt}

	conversationRequest := buildOpenAIImageConversationRequest(parsed, "parent-msg", nil, "auto")
	conversationBody := marshalOpenAIImagesTestJSON(t, conversationRequest)
	prompt := gjson.GetBytes(conversationBody, "messages.0.content.parts.0").String()

	require.Equal(t, originalPrompt, prompt)
	require.NotContains(t, prompt, strings.TrimSpace(openAIImageClaritySuffix))
}

func TestOpenAIGatewayServiceForwardOpenAIImagesOAuthBackend_ReturnsDownloadedImage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	withOpenAIImageConversationPollTimings(t, time.Millisecond, 50*time.Millisecond, 150*time.Millisecond)
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat"}`)

	httpReq := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httpReq

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	client, _ := newOpenAIImageBackendSuccessClient(t, openAIImageBackendTestConversationSSE(false, "conv_backend"))
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return client, nil
	})

	account := &Account{
		ID:       100,
		Name:     "openai-oauth-free",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "token-123",
		},
		Extra: map[string]any{
			"openai_device_id":  "device-123",
			"openai_session_id": "session-123",
		},
	}

	result, err := svc.forwardOpenAIImagesOAuthBackend(context.Background(), c, account, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, "gpt-image-2", result.Model)
	require.Equal(t, "/backend-api/f/conversation", result.UpstreamEndpoint)
	require.Equal(t, openAIImageBackendTestPNGBase64, gjson.Get(rec.Body.String(), "data.0.b64_json").String())
	require.Equal(t, "draw a cat", gjson.Get(rec.Body.String(), "data.0.revised_prompt").String())
}

func TestIsOpenAIImageConversationPollStatusError_ExcludesConversationDownloads(t *testing.T) {
	require.True(t, isOpenAIImageConversationPollStatusError(&openAIImageStatusError{
		StatusCode: http.StatusTooManyRequests,
		URL:        "https://chatgpt.com/backend-api/conversation/conv-poll?tree=true",
		Message:    "conversation document not ready",
	}))
	require.False(t, isOpenAIImageConversationPollStatusError(&openAIImageStatusError{
		StatusCode: http.StatusTooManyRequests,
		URL:        "https://chatgpt.com/backend-api/conversation/conv-poll/attachment/output/download",
		Message:    "download rate limited",
	}))
}

func TestOpenAIGatewayServiceForwardOpenAIImagesOAuthBackend_FailoverRetryReuploadsCachedRemoteReference(t *testing.T) {
	gin.SetMode(gin.TestMode)
	withOpenAIImageConversationPollTimings(t, time.Millisecond, 50*time.Millisecond, 150*time.Millisecond)

	remoteImageBytes, err := base64.StdEncoding.DecodeString(openAIImagesTestPNGBase64)
	require.NoError(t, err)
	var remoteDownloads atomic.Int32
	referenceServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/reference.png", r.URL.Path)
		remoteDownloads.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(remoteImageBytes)
	}))
	t.Cleanup(referenceServer.Close)

	body := []byte(fmt.Sprintf(`{"model":"gpt-image-2","prompt":"edit this image","images":[{"image_url":%q}]}`, referenceServer.URL+"/reference.png"))
	httpReq := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httpReq

	svc := &OpenAIGatewayService{httpUpstream: openAIImageMaterializeTestHTTPUpstream{client: referenceServer.Client()}}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	var uploadSlotCreates atomic.Int32
	var conversationCalls atomic.Int32
	var chatRequirementsCalls atomic.Int32
	var conversationPrepareCalls atomic.Int32
	var firstConversationBody []byte
	var secondConversationBody []byte
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.String() == openAIChatGPTStartURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
		case req.URL.String() == openAIChatGPTChatRequirementsURL:
			chatRequirementsCalls.Add(1)
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
		case req.URL.String() == openAIChatGPTConversationPrepareURL:
			conversationPrepareCalls.Add(1)
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
		case req.Method == http.MethodPost && req.URL.String() == openAIChatGPTFilesURL:
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, "reference.png", gjson.GetBytes(body, "file_name").String())
			require.Equal(t, int64(len(remoteImageBytes)), gjson.GetBytes(body, "file_size").Int())
			attempt := uploadSlotCreates.Add(1)
			fileID := fmt.Sprintf("input-file-%d", attempt)
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(fmt.Sprintf(`{"file_id":%q,"upload_url":"https://upload.example.com/%s"}`, fileID, fileID))), nil
		case req.Method == http.MethodPut && strings.HasPrefix(req.URL.String(), "https://upload.example.com/input-file-"):
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, remoteImageBytes, body)
			return newOpenAIImageTestHTTPResponse(req, http.StatusCreated, nil, nil), nil
		case req.Method == http.MethodPost && strings.HasPrefix(req.URL.String(), openAIChatGPTFilesURL+"/input-file-") && strings.HasSuffix(req.URL.String(), "/uploaded"):
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
		case req.Method == http.MethodPost && req.URL.String() == openAIChatGPTConversationURL:
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			attempt := conversationCalls.Add(1)
			switch attempt {
			case 1:
				firstConversationBody = append([]byte(nil), body...)
				return newOpenAIImageTestHTTPResponse(req, http.StatusTooManyRequests, http.Header{"X-Request-Id": []string{"req-failover-1"}}, []byte(`{"detail":"rate limited"}`)), nil
			case 2:
				secondConversationBody = append([]byte(nil), body...)
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, openAIImageBackendTestConversationSSE(false, "conv_failover_retry", gjson.GetBytes(body, "messages.0.id").String())), nil
			default:
				return nil, fmt.Errorf("unexpected conversation call: %d", attempt)
			}
		case req.URL.String() == openAIChatGPTFilesURL+"/output-image/download":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/generated-failover.png"}`)), nil
		case req.URL.String() == "https://files.oaiusercontent.com/generated-failover.png":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
		default:
			t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
			return nil, fmt.Errorf("unexpected request")
		}
	})
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return client, nil
	})

	firstAccount := &Account{
		ID:          110,
		Name:        "openai-oauth-first",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "token-first"},
		Extra:       map[string]any{"openai_device_id": "device-first", "openai_session_id": "session-first"},
	}
	secondAccount := &Account{
		ID:          111,
		Name:        "openai-oauth-second",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "token-second"},
		Extra:       map[string]any{"openai_device_id": "device-second", "openai_session_id": "session-second"},
	}

	firstResult, err := svc.forwardOpenAIImagesOAuthBackend(context.Background(), c, firstAccount, parsed, "")
	require.Error(t, err)
	require.Nil(t, firstResult)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)

	secondResult, err := svc.forwardOpenAIImagesOAuthBackend(context.Background(), c, secondAccount, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, secondResult)
	require.Equal(t, 1, secondResult.ImageCount)
	require.Equal(t, openAIImageBackendTestPNGBase64, gjson.Get(rec.Body.String(), "data.0.b64_json").String())

	require.Equal(t, int32(1), remoteDownloads.Load())
	require.Equal(t, int32(2), chatRequirementsCalls.Load())
	require.Equal(t, int32(2), conversationPrepareCalls.Load())
	require.Equal(t, int32(2), uploadSlotCreates.Load())
	require.Equal(t, int32(2), conversationCalls.Load())
	require.Equal(t, "file-service://input-file-1", gjson.GetBytes(firstConversationBody, "messages.0.content.parts.0.asset_pointer").String())
	require.Equal(t, "input-file-1", gjson.GetBytes(firstConversationBody, "messages.0.metadata.attachments.0.upstream_file_id").String())
	require.Equal(t, "file-service://input-file-2", gjson.GetBytes(secondConversationBody, "messages.0.content.parts.0.asset_pointer").String())
	require.Equal(t, "input-file-2", gjson.GetBytes(secondConversationBody, "messages.0.metadata.attachments.0.upstream_file_id").String())
	require.NotContains(t, string(firstConversationBody), "input-file-2")
	require.NotContains(t, string(secondConversationBody), "input-file-1")
}

func TestOpenAIGatewayServiceForwardOpenAIImagesOAuthBackend_LoginReferenceFreshInitBypassesGenericThrottleBeforeUpload(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{"model":"gpt-image-2","prompt":"edit this image","images":[{"image_url":"data:image/png;base64,` + openAIImagesTestPNGBase64 + `"}]}`)
	httpReq := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httpReq

	accountID := int64(102)
	throttle := newAccountWriteThrottle(time.Hour)
	require.True(t, throttle.Allow(accountID, time.Now()))
	svc := &OpenAIGatewayService{chatgptInitProbeThrottle: throttle}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	var initCalls atomic.Int32
	var prepareCalls atomic.Int32
	var uploadSlotCalls atomic.Int32
	reset := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	initBody := marshalOpenAIImagesTestJSON(t, map[string]any{
		"type": "conversation_detail_metadata",
		"blocked_features": []any{map[string]any{
			"name": "file_upload", "resets_after": reset, "title": "upload quota exhausted",
		}},
		"limits_progress": []any{map[string]any{"feature_name": "file_upload", "remaining": 0, "reset_after": reset}},
	})
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case openAIChatGPTStartURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
		case openAIChatGPTChatRequirementsURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
		case openAIChatGPTConversationInitURL:
			initCalls.Add(1)
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, initBody), nil
		case openAIChatGPTConversationPrepareURL:
			prepareCalls.Add(1)
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
		case openAIChatGPTFilesURL:
			uploadSlotCalls.Add(1)
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"file_id":"input-file","upload_url":"https://upload.example.com/input-file"}`)), nil
		case "https://upload.example.com/input-file":
			return newOpenAIImageTestHTTPResponse(req, http.StatusCreated, nil, nil), nil
		case openAIChatGPTFilesURL + "/input-file/uploaded":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
		case openAIChatGPTConversationURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, []byte("data: {\"v\":{\"conversation_id\":\"conv_reference_fresh\"}}\n\n"+"data: [DONE]\n\n")), nil
		default:
			t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
			return nil, fmt.Errorf("unexpected request")
		}
	})
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return client, nil
	})

	account := &Account{
		ID:       accountID,
		Name:     "web-free",
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"access_token": "token-123",
		},
		Extra: map[string]any{
			"openai_device_id":  "device-123",
			"openai_session_id": "session-123",
		},
	}

	result, err := svc.forwardOpenAIImagesOAuthBackend(context.Background(), c, account, parsed, "")
	require.Error(t, err)
	require.Nil(t, result)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
	require.False(t, failoverErr.HasPendingOpenAIImageCooldown(), "backend synthetic quota failover must not carry an upstream cooldown effect")
	require.Equal(t, int32(1), initCalls.Load())
	require.Equal(t, int32(0), prepareCalls.Load())
	require.Equal(t, int32(0), uploadSlotCalls.Load())
}

func TestOpenAIGatewayServiceForwardOpenAIImagesOAuthBackend_LoginDirectSuccessCooldown(t *testing.T) {
	testOpenAIImagesOAuthBackendLoginPoll429(t, false)
}

func testOpenAIImagesOAuthBackendLoginPoll429(t *testing.T, pollConversation bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	withOpenAIImageConversationPollTimings(t, time.Millisecond, 50*time.Millisecond, 150*time.Millisecond)

	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat"}`)
	httpReq := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httpReq

	repo := &openAIImageLoginPollRateLimitRepoStub{}
	throttle := newAccountWriteThrottle(time.Hour)
	accountID := int64(102)
	require.True(t, throttle.Allow(accountID, time.Now()))
	svc := &OpenAIGatewayService{accountRepo: repo, chatgptInitProbeThrottle: throttle}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	var pollCalls atomic.Int32
	var conversationUserID string
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case openAIChatGPTStartURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
		case openAIChatGPTChatRequirementsURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
		case openAIChatGPTConversationPrepareURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
		case openAIChatGPTConversationURL:
			conversationUserID = openAIImageBackendTestRequestUserID(t, req)
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, openAIImageBackendTestConversationSSE(pollConversation, "conv_login_poll_429", conversationUserID)), nil
		case "https://chatgpt.com/backend-api/conversation/conv_login_poll_429":
			require.True(t, pollConversation, "direct success must not poll the conversation")
			attempt := pollCalls.Add(1)
			if attempt == 1 {
				return newOpenAIImageTestHTTPResponse(req, http.StatusTooManyRequests, http.Header{
					"Retry-After":  []string{"0"},
					"X-Request-Id": []string{"req-login-poll-429"},
				}, []byte(`{"detail":"conversation document not ready"}`)), nil
			}
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, openAIImageBackendTestConversationDetail(strings.TrimPrefix(req.URL.Path, "/backend-api/conversation/"), conversationUserID)), nil
		case openAIChatGPTFilesURL + "/output-image/download":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/generated-login-poll.png"}`)), nil
		case "https://files.oaiusercontent.com/generated-login-poll.png":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
		default:
			t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
			return nil, fmt.Errorf("unexpected request")
		}
	})
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return client, nil
	})

	account := &Account{
		ID:       accountID,
		Name:     "web-free",
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"access_token": "token-123",
		},
		Extra: map[string]any{
			"openai_device_id":  "device-123",
			"openai_session_id": "session-123",
		},
	}

	result, err := svc.forwardOpenAIImagesOAuthBackend(context.Background(), c, account, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	if pollConversation {
		require.Equal(t, int32(2), pollCalls.Load())
	} else {
		require.Zero(t, pollCalls.Load())
	}
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, openAIImageBackendTestPNGBase64, gjson.Get(rec.Body.String(), "data.0.b64_json").String())
	require.Equal(t, int32(0), repo.rateLimitCalls.Load())
	// The request-start login image cooldown is expected; the poll 429 must not add generic limits.
	require.Equal(t, int32(1), repo.modelRateLimitCalls.Load())
	require.Equal(t, int32(0), repo.sessionWindowCalls.Load())
}

func TestOpenAIGatewayServiceWrapOpenAIImageBackendError_Poll429SkipsGenericRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

	repo := &openAIImageLoginPollRateLimitRepoStub{}
	svc := &OpenAIGatewayService{
		accountRepo:      repo,
		rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil),
	}
	account := &Account{
		ID:          105,
		Name:        "web-poll-429-fail",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Credentials: map[string]any{"access_token": "token-123"},
		Extra:       map[string]any{"openai_device_id": "device-123", "openai_session_id": "session-123"},
	}
	statusErr := &openAIImageStatusError{
		StatusCode:      http.StatusTooManyRequests,
		Message:         "openai image conversation poll failed: conversation document not ready",
		ResponseBody:    []byte(`{"detail":"conversation document not ready"}`),
		ResponseHeaders: http.Header{"Retry-After": []string{"0"}, "X-Request-Id": []string{"req-poll-429-fail"}},
		RequestID:       "req-poll-429-fail",
		URL:             "https://chatgpt.com/backend-api/conversation/conv_poll_429_fail",
		Phase:           "conversation_poll",
	}

	err := svc.wrapOpenAIImageBackendError(context.Background(), c, account, statusErr)
	require.Error(t, err)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
	require.Equal(t, statusErr.ResponseBody, failoverErr.ResponseBody)
	require.Equal(t, statusErr.RequestID, failoverErr.ResponseHeaders.Get("x-request-id"))
	require.Equal(t, statusErr.URL, failoverErr.ResponseHeaders.Get(openAIImageDiagnosticUpstreamURLHeader))
	require.Equal(t, statusErr.Phase, failoverErr.ResponseHeaders.Get(openAIImageDiagnosticUpstreamPhaseHeader))
	require.Equal(t, int32(0), repo.rateLimitCalls.Load())
	require.Equal(t, int32(0), repo.modelRateLimitCalls.Load())
	require.Equal(t, int32(0), repo.sessionWindowCalls.Load())
	require.Equal(t, int32(0), repo.tempUnschedCalls.Load())
	require.Equal(t, int32(0), repo.updateExtraCalls.Load())
}

func TestOpenAIGatewayServiceWrapOpenAIImageBackendError_NonPoll429UsesGenericLimiter(t *testing.T) {
	for _, limiterEnabled := range []bool{false, true} {
		for _, phase := range []string{"chat_requirements", "prepare", "conversation", "files_download"} {
			t.Run(fmt.Sprintf("limiter=%v/%s", limiterEnabled, phase), func(t *testing.T) {
				repo := &openAIImageLoginPollRateLimitRepoStub{}
				svc := &OpenAIGatewayService{accountRepo: repo}
				if limiterEnabled {
					svc.rateLimitService = NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
				}
				account := &Account{ID: 106, Name: "web-rate-limit", Platform: PlatformOpenAI, Type: AccountTypeWeb}
				// The pre-existing request-start cooldown is independent of this
				// HTTP rejection and must not be extended to an inferred quota window.
				svc.markOpenAIImageBackendLoginRequestCooldown(context.Background(), account)
				limits := account.Extra[modelRateLimitsKey].(map[string]any)
				before := limits[openAIImageGenerationRateLimitKey].(map[string]any)["rate_limit_reset_at"]
				baselineModelCalls := repo.modelRateLimitCalls.Load()
				require.Equal(t, int32(1), baselineModelCalls)
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
				statusErr := &openAIImageStatusError{
					Origin: GatewayFailureOriginUpstream, StatusCode: http.StatusTooManyRequests,
					Message: "upstream request frequency limit", ResponseBody: []byte(`{"error":{"message":"upstream request frequency limit"}}`),
					ResponseHeaders: http.Header{"Retry-After": []string{"1"}, "X-Request-Id": []string{"ordinary-429"}},
					URL:             openAIChatGPTConversationURL, Phase: phase,
				}
				err := svc.wrapOpenAIImageBackendError(context.Background(), c, account, statusErr)
				var failover *UpstreamFailoverError
				require.ErrorAs(t, err, &failover)
				require.Equal(t, GatewayFailureOriginUpstream, failover.Origin)
				require.Equal(t, http.StatusTooManyRequests, failover.StatusCode)
				require.Equal(t, statusErr.ResponseBody, failover.ResponseBody)
				require.Equal(t, "ordinary-429", failover.ResponseHeaders.Get("x-request-id"))
				require.Equal(t, baselineModelCalls, repo.modelRateLimitCalls.Load())
				limits = account.Extra[modelRateLimitsKey].(map[string]any)
				require.Equal(t, before, limits[openAIImageGenerationRateLimitKey].(map[string]any)["rate_limit_reset_at"])
				if limiterEnabled {
					require.Equal(t, int32(1), repo.rateLimitCalls.Load())
				} else {
					require.Zero(t, repo.rateLimitCalls.Load())
				}
			})
		}
	}
}

func TestOpenAIGatewayServiceWrapOpenAIImageBackendError_StreamQuotaPreservesDetails(t *testing.T) {
	repo := &chatgptInitProbeRepoStub{}
	svc := &OpenAIGatewayService{accountRepo: repo}
	account := &Account{ID: 107, Platform: PlatformOpenAI, Type: AccountTypeWeb}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	progress := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
	ctx := WithOpenAIResponsesImageProgressWriter(c.Request.Context(), progress)
	reset := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second)
	quota := &openAIImageBackendRateLimitError{ResetsAt: reset}
	cause := fmt.Errorf("backend conversation stream: %w", quota)
	err := svc.wrapOpenAIImageBackendError(ctx, c, account, cause)
	var failover *UpstreamFailoverError
	require.ErrorAs(t, err, &failover)
	require.Equal(t, GatewayFailureOriginUpstream, failover.Origin)
	require.Equal(t, http.StatusTooManyRequests, failover.StatusCode)
	require.Equal(t, "conversation_stream", failover.Phase)
	require.Equal(t, GatewayFailureReason("image_generation_quota"), failover.Reason)
	require.Same(t, cause, failover.Cause)
	require.Contains(t, failover.ClientMessage, "免费生图上限")
	require.Contains(t, failover.ClientMessage, "reset="+reset.Format(time.RFC3339))
	require.Contains(t, recorder.Body.String(), failover.ClientMessage)
	require.Empty(t, failover.ResponseBody)
	require.Empty(t, failover.ResponseHeaders)
	require.Equal(t, int32(1), atomic.LoadInt32(&repo.modelCalls))
	require.Equal(t, openAIImageGenerationRateLimitKey, repo.modelScope)
	require.Equal(t, reset.Add(10*time.Minute), repo.modelUntil)
}

func TestOpenAIGatewayServiceForwardOpenAIImagesOAuthBackend_DrainsAfterClientDisconnect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	withOpenAIImageConversationPollTimings(t, time.Millisecond, 50*time.Millisecond, 150*time.Millisecond)
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat","stream":true}`)

	parentCtx, cancel := context.WithCancel(context.Background())
	cancel()

	httpReq := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body)).WithContext(parentCtx)
	httpReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httpReq

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	var conversationUserID string
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		if err := req.Context().Err(); err != nil {
			return nil, err
		}
		switch req.URL.String() {
		case openAIChatGPTStartURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
		case openAIChatGPTChatRequirementsURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
		case openAIChatGPTConversationPrepareURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
		case openAIChatGPTConversationURL:
			conversationUserID = openAIImageBackendTestRequestUserID(t, req)
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, openAIImageBackendTestConversationSSE(false, "conv_backend_detached", conversationUserID)), nil
		case "https://chatgpt.com/backend-api/conversation/conv_backend_detached":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, openAIImageBackendTestConversationDetail(strings.TrimPrefix(req.URL.Path, "/backend-api/conversation/"), conversationUserID)), nil
		case openAIChatGPTFilesURL + "/output-image/download":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/generated-detached.png"}`)), nil
		case "https://files.oaiusercontent.com/generated-detached.png":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
		default:
			t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
			return nil, fmt.Errorf("unexpected request")
		}
	})
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return client, nil
	})

	account := &Account{
		ID:       101,
		Name:     "openai-oauth-free",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "token-123",
		},
		Extra: map[string]any{
			"openai_device_id":  "device-123",
			"openai_session_id": "session-123",
		},
	}

	result, err := svc.forwardOpenAIImagesOAuthBackend(parentCtx, c, account, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.Stream)
	require.Equal(t, 1, result.ImageCount)
	require.Zero(t, result.Usage.ImageOutputTokens)
	require.Equal(t, openAIImageBackendTestPNGBase64, gjson.Get(rec.Body.String(), "data.0.b64_json").String())
}

func TestOpenAIImageBackendModelMapping_OAuthBackendUsesChannelMappedModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	withOpenAIImageConversationPollTimings(t, time.Millisecond, 50*time.Millisecond, 150*time.Millisecond)
	repo := newOpenAIImageBackendModelMappingRepoStub()
	repo.values[SettingKeyOpenAIImageBackendModelMappingConfig] = `{"default_model":"auto","model_mapping":{"gpt-image-2":"gpt-5.4"}}`

	var prepareModel string
	var conversationModel string
	var conversationUserID string
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case openAIChatGPTStartURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
		case openAIChatGPTChatRequirementsURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
		case openAIChatGPTConversationPrepareURL:
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			prepareModel = gjson.GetBytes(body, "model").String()
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
		case openAIChatGPTConversationURL:
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			conversationModel = gjson.GetBytes(body, "model").String()
			conversationUserID = gjson.GetBytes(body, "messages.0.id").String()
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, openAIImageBackendTestConversationSSE(false, "conv_backend_channel_mapped", conversationUserID)), nil
		case "https://chatgpt.com/backend-api/conversation/conv_backend_channel_mapped":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, openAIImageBackendTestConversationDetail(strings.TrimPrefix(req.URL.Path, "/backend-api/conversation/"), conversationUserID)), nil
		case openAIChatGPTFilesURL + "/output-image/download":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/generated-channel-mapped.png"}`)), nil
		case "https://files.oaiusercontent.com/generated-channel-mapped.png":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
		default:
			t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
			return nil, fmt.Errorf("unexpected request")
		}
	})
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return client, nil
	})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

	svc := &OpenAIGatewayService{settingService: NewSettingService(repo, &config.Config{})}
	account := &Account{
		ID:       100,
		Name:     "openai-oauth-free",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "token-123",
		},
		Extra: map[string]any{
			"openai_device_id":  "device-123",
			"openai_session_id": "session-123",
		},
	}
	parsed := &OpenAIImagesRequest{
		Endpoint:           openAIImagesGenerationsEndpoint,
		Model:              "gpt-image-2-original",
		Prompt:             "draw a cat",
		N:                  1,
		ResponseFormat:     "b64_json",
		RequiredCapability: OpenAIImagesCapabilityBasic,
	}

	result, err := svc.forwardOpenAIImagesOAuthBackend(context.Background(), c, account, parsed, "gpt-image-2")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "gpt-image-2-original", result.Model)
	require.Equal(t, "gpt-5.4", prepareModel)
	require.Equal(t, "gpt-5.4", conversationModel)
	require.Equal(t, "gpt-5.4", result.UpstreamModel)
	require.Equal(t, openAIImageBackendTestPNGBase64, gjson.Get(rec.Body.String(), "data.0.b64_json").String())
}

func TestOpenAIGatewayServiceForwardImages_APIKeyUsesImagesAPIEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat","quality":"high"}`)

	httpReq := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httpReq

	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	upstream := &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Request-Id": []string{"req_img_api_123"},
			},
			Body: io.NopCloser(strings.NewReader(`{"created":1710000000,"data":[{"b64_json":"aGVsbG8=","revised_prompt":"draw a cat"}],"usage":{"input_tokens":3,"output_tokens":5,"output_tokens_details":{"image_tokens":1}}}`)),
		},
	}
	svc.httpUpstream = upstream

	account := &Account{
		ID:       99,
		Name:     "openai-api-key",
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key": "sk-test",
		},
	}

	result, err := svc.forwardOpenAIImagesAPIKey(context.Background(), c, account, body, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.NotNil(t, result.ReasoningEffort)
	require.Equal(t, "high", *result.ReasoningEffort)
	require.Equal(t, parsed.Endpoint, result.UpstreamEndpoint)
	require.Equal(t, openAIImagesGenerationsURL, upstream.lastReq.URL.String())
	require.Equal(t, "aGVsbG8=", gjson.Get(rec.Body.String(), "data.0.b64_json").String())
}

func TestOpenAIGatewayServiceForwardImages_WebUsesBackendRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat"}`)

	httpReq := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httpReq

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	upstream := &httpUpstreamRecorder{err: fmt.Errorf("responses route should not be used")}
	svc.httpUpstream = upstream

	client, backendCalls := newOpenAIImageBackendSuccessClient(t, openAIImageBackendTestConversationSSE(false, "conv_backend"))
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return client, nil
	})

	account := &Account{
		ID:       101,
		Name:     "openai-web",
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"access_token": "token-123",
			"plan_type":    "free",
		},
		Extra: map[string]any{
			"openai_device_id":  "device-123",
			"openai_session_id": "session-123",
		},
	}
	require.Equal(t, OpenAIImagesOAuthRouteBackend, account.ResolveOpenAIImagesOAuthRoute())

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, "gpt-image-2", result.Model)
	require.Equal(t, "auto", result.UpstreamModel)
	require.Equal(t, "/backend-api/f/conversation", result.UpstreamEndpoint)
	require.GreaterOrEqual(t, backendCalls.Load(), int32(1))
	require.Nil(t, upstream.lastReq)
	require.Equal(t, openAIImageBackendTestPNGBase64, gjson.Get(rec.Body.String(), "data.0.b64_json").String())
	require.Equal(t, "draw a cat", gjson.Get(rec.Body.String(), "data.0.revised_prompt").String())
}

func TestOpenAIGatewayServiceBuildOpenAIBackendAPIHeaders_IncludesExtendedFingerprint(t *testing.T) {
	svc := &OpenAIGatewayService{}
	account := &Account{
		ID:       102,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"chatgpt_account_id": "acct-backend",
		},
		Extra: map[string]any{
			"openai_device_id":  "device-backend",
			"openai_session_id": "session-backend",
		},
	}

	headers, err := svc.buildOpenAIBackendAPIHeaders(context.Background(), account, "token-backend")
	require.NoError(t, err)
	require.Equal(t, "Bearer token-backend", headers.Get("Authorization"))
	require.Equal(t, "device-backend", headers.Get("oai-device-id"))
	require.Equal(t, "session-backend", headers.Get("oai-session-id"))
	require.Equal(t, "acct-backend", headers.Get("chatgpt-account-id"))
	require.NotEmpty(t, headers.Get("Accept-Language"))
	require.Equal(t, "no-cache", headers.Get("Cache-Control"))
	require.Equal(t, "no-cache", headers.Get("Pragma"))
	require.NotEmpty(t, headers.Get("Priority"))
	require.NotEmpty(t, headers.Get("Sec-Ch-Ua"))
	require.NotEmpty(t, headers.Get("Sec-Ch-Ua-Platform"))
	require.NotEmpty(t, headers.Get("oai-language"))
	require.NotEmpty(t, headers.Get("oai-client-version"))
	require.NotEmpty(t, headers.Get("oai-client-build-number"))
}

func TestOpenAIGatewayServiceBuildOpenAIBackendAPIHeaders_MergesOpenAILoginCookies(t *testing.T) {
	svc := &OpenAIGatewayService{}
	account := &Account{
		ID:       103,
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"login_method": "email_otp",
			"session": map[string]any{
				"cookie_header": "__Secure-next-auth.session-token=session-login; other=1",
			},
		},
		Extra: map[string]any{
			"openai_device_id": "device-login",
		},
	}

	headers, err := svc.buildOpenAIBackendAPIHeaders(context.Background(), account, "token-login")
	require.NoError(t, err)
	require.Equal(t, "Bearer token-login", headers.Get("Authorization"))
	require.Equal(t, "oai-did=device-login; __Secure-next-auth.session-token=session-login; other=1", headers.Get("Cookie"))
}

func TestNewOpenAIBackendAPIClient_UsesUTLSAndForcesHTTP1(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, 1, r.ProtoMajor)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()

	client, err := newOpenAIBackendAPIClient("")
	require.NoError(t, err)
	client.EnableInsecureSkipVerify()

	transportValue := reflect.ValueOf(client.GetTransport()).Elem()
	optionsValue := transportValue.FieldByName("Options")
	require.True(t, optionsValue.IsValid())
	tlsHandshakeValue := optionsValue.FieldByName("TLSHandshakeContext")
	require.True(t, tlsHandshakeValue.IsValid())
	require.False(t, tlsHandshakeValue.IsNil(), "uTLS handshake should be configured")
	forceHTTPVersionValue := transportValue.FieldByName("forceHttpVersion")
	require.True(t, forceHTTPVersionValue.IsValid())
	require.Equal(t, "1.1", forceHTTPVersionValue.String())

	resp, err := client.R().Get(server.URL)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestOpenAIGatewayServiceForwardImages_OAuthFreeSkipsPollingWhenSSEAlreadyHasImmediateImage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat"}`)

	httpReq := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httpReq

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case openAIChatGPTStartURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
		case openAIChatGPTChatRequirementsURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
		case openAIChatGPTConversationPrepareURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
		case openAIChatGPTConversationURL:
			seed := openAIImageBackendTestRequestUserID(t, req)
			stream := fmt.Sprintf(`data: {"conversation_id":"conv_immediate","message":{"id":"tool_1","parent_id":%q,"author":{"role":"tool"},"content":{"content_type":"multimodal_text","revised_prompt":"draw a cat","parts":[{"download_url":"https://files.oaiusercontent.com/immediate.png"}]}}}`+"\n\ndata: [DONE]\n\n", seed)
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, []byte(stream)), nil
		case "https://files.oaiusercontent.com/immediate.png":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
		case "https://chatgpt.com/backend-api/conversation/conv_immediate":
			t.Fatalf("unexpected backend poll request: %s", req.URL.String())
			return nil, fmt.Errorf("unexpected poll request")
		default:
			t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
			return nil, fmt.Errorf("unexpected request")
		}
	})
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		return client, nil
	})

	account := &Account{
		ID:       103,
		Name:     "openai-oauth-free-immediate",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "token-123",
			"plan_type":    "free",
		},
		Extra: map[string]any{
			"openai_device_id":  "device-123",
			"openai_session_id": "session-123",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "auto", result.UpstreamModel)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, openAIImageBackendTestPNGBase64, gjson.Get(rec.Body.String(), "data.0.b64_json").String())
	require.Equal(t, "draw a cat", gjson.Get(rec.Body.String(), "data.0.revised_prompt").String())
}

func TestOpenAIGatewayServiceForwardOpenAIImagesOAuthBackend_SkipsPollWhenSSERawPointersSatisfyExpectedCount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newOpenAIImageBackendConfigRepoStub(map[string]string{
		SettingKeyOpenAIImageBackendConfig: `{"prompt_max_length":1024,"poll_timeout_seconds":30,"poll_min_interval_seconds":1}`,
	})
	body := []byte(`{"model":"gpt-image-2","prompt":"draw two cats","n":2}`)

	httpReq := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httpReq

	svc := &OpenAIGatewayService{settingService: NewSettingService(repo, &config.Config{})}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case openAIChatGPTStartURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
		case openAIChatGPTChatRequirementsURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
		case openAIChatGPTConversationPrepareURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
		case openAIChatGPTConversationURL:
			seed := openAIImageBackendTestRequestUserID(t, req)
			stream := fmt.Sprintf(`data: {"conversation_id":"conv_raw_satisfied","message":{"id":"tool_1","parent_id":%q,"author":{"role":"tool"},"content":{"content_type":"multimodal_text","revised_prompt":"draw two cats","parts":[{"asset_pointer":"file-service://raw-one"},{"asset_pointer":"file-service://raw-two"},{"asset_pointer":"file-service://raw-one"}]}}}`+"\n\ndata: [DONE]\n\n", seed)
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, []byte(stream)), nil
		case "https://chatgpt.com/backend-api/conversation/conv_raw_satisfied":
			t.Fatalf("unexpected conversation poll request: %s", req.URL.String())
			return nil, fmt.Errorf("unexpected poll request")
		case openAIChatGPTFilesURL + "/raw-one/download":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/raw-one.png"}`)), nil
		case openAIChatGPTFilesURL + "/raw-two/download":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/raw-two.png"}`)), nil
		case "https://files.oaiusercontent.com/raw-one.png", "https://files.oaiusercontent.com/raw-two.png":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
		default:
			t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
			return nil, fmt.Errorf("unexpected request")
		}
	})
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) { return client, nil })

	account := &Account{
		ID:          104,
		Name:        "openai-oauth-raw-satisfied",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "token-123"},
		Extra:       map[string]any{"openai_device_id": "device-123", "openai_session_id": "session-123"},
	}

	result, err := svc.forwardOpenAIImagesOAuthBackend(context.Background(), c, account, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 2, result.ImageCount)
}

func TestResolveOpenAIImageBytes_RetriesDownloadURLResolveTransientErrors(t *testing.T) {
	for _, tc := range []struct {
		name      string
		firstResp func(req *http.Request) (*http.Response, error)
	}{
		{
			name: "rate limit",
			firstResp: func(req *http.Request) (*http.Response, error) {
				return newOpenAIImageTestHTTPResponse(req, http.StatusTooManyRequests, http.Header{"Retry-After": []string{"0"}}, []byte(`{"detail":"not ready"}`)), nil
			},
		},
		{
			name: "server error",
			firstResp: func(req *http.Request) (*http.Response, error) {
				return newOpenAIImageTestHTTPResponse(req, http.StatusBadGateway, nil, []byte(`{"detail":"bad gateway"}`)), nil
			},
		},
		{
			name: "network error",
			firstResp: func(req *http.Request) (*http.Response, error) {
				return nil, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var resolveCalls atomic.Int32
			client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
				switch req.URL.String() {
				case openAIChatGPTFilesURL + "/output-retry/download":
					if resolveCalls.Add(1) == 1 {
						return tc.firstResp(req)
					}
					return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/retried.png"}`)), nil
				case "https://files.oaiusercontent.com/retried.png":
					return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
				default:
					t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
					return nil, fmt.Errorf("unexpected request")
				}
			})

			data, err := resolveOpenAIImageBytes(context.Background(), client, http.Header{}, "conv_retry_download", openAIImagePointerInfo{Pointer: "file-service://output-retry"}, openAIUpstreamErrorBodyReadLimit, openAIImageBackendTimingOptions{PollTimeout: 30 * time.Millisecond, PollMinInterval: time.Millisecond, RetryBackoffBase: time.Millisecond})
			require.NoError(t, err)
			require.Equal(t, openAIImageBackendTestPNG(t), data)
			require.Equal(t, int32(2), resolveCalls.Load())
		})
	}
}

func TestResolveOpenAIImageBytes_RetriesExistingDownloadURLTransientErrors(t *testing.T) {
	for _, tc := range []struct {
		name        string
		downloadURL string
		firstResp   func(req *http.Request) (*http.Response, error)
	}{
		{
			name:        "rate limit",
			downloadURL: "https://files.oaiusercontent.com/existing-download.png",
			firstResp: func(req *http.Request) (*http.Response, error) {
				return newOpenAIImageTestHTTPResponse(req, http.StatusTooManyRequests, http.Header{"Retry-After": []string{"0"}}, []byte(`{"detail":"not ready"}`)), nil
			},
		},
		{
			name:        "server error",
			downloadURL: "https://files.oaiusercontent.com/existing-download.png",
			firstResp: func(req *http.Request) (*http.Response, error) {
				return newOpenAIImageTestHTTPResponse(req, http.StatusBadGateway, nil, []byte(`{"detail":"bad gateway"}`)), nil
			},
		},
		{
			name:        "network error",
			downloadURL: "https://files.oaiusercontent.com/existing-download.png",
			firstResp: func(req *http.Request) (*http.Response, error) {
				return nil, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}
			},
		},
		{
			name:        "conversation attachment not found",
			downloadURL: "https://chatgpt.com/backend-api/conversation/conv_retry_existing_download/attachment/output/download",
			firstResp: func(req *http.Request) (*http.Response, error) {
				return newOpenAIImageTestHTTPResponse(req, http.StatusNotFound, nil, []byte(`{"error":{"message":"conversation_not_found"}}`)), nil
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var downloadCalls atomic.Int32
			client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
				require.Equal(t, tc.downloadURL, req.URL.String())
				if downloadCalls.Add(1) == 1 {
					return tc.firstResp(req)
				}
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
			})

			data, err := resolveOpenAIImageBytes(context.Background(), client, http.Header{}, "conv_retry_existing_download", openAIImagePointerInfo{DownloadURL: tc.downloadURL}, openAIUpstreamErrorBodyReadLimit, openAIImageBackendTimingOptions{PollTimeout: 30 * time.Millisecond, PollMinInterval: time.Millisecond, RetryBackoffBase: time.Millisecond})
			require.NoError(t, err)
			require.Equal(t, openAIImageBackendTestPNG(t), data)
			require.Equal(t, int32(2), downloadCalls.Load())
		})
	}
}

func TestResolveOpenAIImageBytes_PrefersInlineBase64(t *testing.T) {
	data, err := resolveOpenAIImageBytes(context.Background(), nil, nil, "", openAIImagePointerInfo{
		B64JSON: "data:image/png;base64,QUJD",
	}, openAIUpstreamErrorBodyReadLimit)
	require.NoError(t, err)
	require.Equal(t, []byte("ABC"), data)
}

func TestNewOpenAIImageStatusError_UsesProvidedReadLimit(t *testing.T) {
	padding := strings.Repeat("x", int(openAIUpstreamErrorBodyReadLimit)+1024)
	body := fmt.Sprintf(`{"error":{"padding":"%s","message":"diagnostic-marker"}}`, padding)
	resp := &req.Response{Response: &http.Response{
		StatusCode: http.StatusBadGateway,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(body)),
	}}

	err := newOpenAIImageStatusError(resp, "download image bytes failed", int64(len(body)))
	require.Error(t, err)
	require.Equal(t, "diagnostic-marker", err.Error())

	var statusErr *openAIImageStatusError
	require.ErrorAs(t, err, &statusErr)
	require.Len(t, statusErr.ResponseBody, len(body))
}

func TestNewOpenAIImageStatusError_SetsURLAndPhase(t *testing.T) {
	reqURL := "https://example.com/openai/images"
	reqURLParsed, parseErr := url.Parse(reqURL)
	require.NoError(t, parseErr)
	resp := &req.Response{Response: &http.Response{
		StatusCode: http.StatusBadGateway,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader("")),
	}, Request: &req.Request{URL: reqURLParsed}}

	err := newOpenAIImageStatusError(resp, "chat-requirements failed", 64)
	require.Error(t, err)

	var statusErr *openAIImageStatusError
	require.ErrorAs(t, err, &statusErr)
	require.Equal(t, reqURL, statusErr.URL)

	phaseField := reflect.ValueOf(statusErr).Elem().FieldByName("Phase")
	require.True(t, phaseField.IsValid(), "expected openAIImageStatusError to record phase")
	require.Equal(t, "chat_requirements", phaseField.String())
}

func TestNewOpenAIImageSyntheticStatusError_SetsPhase(t *testing.T) {
	testCases := []struct {
		name      string
		message   string
		wantPhase string
	}{
		{name: "unsupported arkose", message: "unsupported arkose", wantPhase: "chat_requirements"},
		{name: "bootstrap failed", message: "bootstrap failed", wantPhase: "bootstrap"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := newOpenAIImageSyntheticStatusError(GatewayFailureOriginLocal, http.StatusBadGateway, tc.message, "https://example.com/openai/images")
			var statusErr *openAIImageStatusError
			require.ErrorAs(t, err, &statusErr)
			require.Equal(t, "https://example.com/openai/images", statusErr.URL)

			phaseField := reflect.ValueOf(statusErr).Elem().FieldByName("Phase")
			require.True(t, phaseField.IsValid(), "expected openAIImageStatusError to record phase")
			require.Equal(t, tc.wantPhase, phaseField.String())
		})
	}
}

func TestOpenAIUpstreamErrorBodyReadLimitForConfig_RespectsDiagnosticLimit(t *testing.T) {
	cfg := &config.Config{Gateway: config.GatewayConfig{
		LogUpstreamErrorBody:         true,
		LogUpstreamErrorBodyMaxBytes: int(openAIUpstreamErrorBodyReadLimit) + 1024,
	}}

	require.Equal(t, int64(cfg.Gateway.LogUpstreamErrorBodyMaxBytes), openAIUpstreamErrorBodyReadLimitForConfig(cfg))
}

func TestAccountSupportsOpenAIImageCapability_RespectsOpenAIPlanType(t *testing.T) {
	testCases := []struct {
		name           string
		account        *Account
		wantBasic      bool
		wantNative     bool
		wantPlanType   string
		wantPaidPlan   bool
		wantOAuthRoute OpenAIImagesOAuthRoute
	}{
		{
			name: "oauth free basic only",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Credentials: map[string]any{
					"plan_type": " free ",
				},
			},
			wantBasic:      true,
			wantNative:     false,
			wantPlanType:   "free",
			wantPaidPlan:   false,
			wantOAuthRoute: OpenAIImagesOAuthRouteBackend,
		},
		{
			name: "oauth plus supports native",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Credentials: map[string]any{
					"plan_type": " Plus ",
				},
			},
			wantBasic:      true,
			wantNative:     true,
			wantPlanType:   "plus",
			wantPaidPlan:   true,
			wantOAuthRoute: OpenAIImagesOAuthRouteResponses,
		},
		{
			name: "oauth k12 supports native",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Credentials: map[string]any{
					"plan_type": " K12 ",
				},
			},
			wantBasic:      true,
			wantNative:     true,
			wantPlanType:   "k12",
			wantPaidPlan:   true,
			wantOAuthRoute: OpenAIImagesOAuthRouteResponses,
		},
		{
			name: "oauth chatgpt plan type fallback pro supports native",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Credentials: map[string]any{
					"chatgpt_plan_type": " Pro ",
				},
			},
			wantBasic:      true,
			wantNative:     true,
			wantPlanType:   "pro",
			wantPaidPlan:   true,
			wantOAuthRoute: OpenAIImagesOAuthRouteResponses,
		},
		{
			name: "oauth chatgptpro alias supports native",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Credentials: map[string]any{
					"plan_type": "chatgptpro",
				},
			},
			wantBasic:      true,
			wantNative:     true,
			wantPlanType:   "chatgptpro",
			wantPaidPlan:   true,
			wantOAuthRoute: OpenAIImagesOAuthRouteResponses,
		},
		{
			name: "oauth prolite supports native",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Credentials: map[string]any{
					"plan_type": " ProLite ",
				},
			},
			wantBasic:      true,
			wantNative:     true,
			wantPlanType:   "prolite",
			wantPaidPlan:   true,
			wantOAuthRoute: OpenAIImagesOAuthRouteResponses,
		},
		{
			name: "oauth chatgptprolite supports native",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Credentials: map[string]any{
					"plan_type": "chatgptprolite",
				},
			},
			wantBasic:      true,
			wantNative:     true,
			wantPlanType:   "chatgptprolite",
			wantPaidPlan:   true,
			wantOAuthRoute: OpenAIImagesOAuthRouteResponses,
		},
		{
			name: "oauth team supports native",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Credentials: map[string]any{
					"plan_type": "team",
				},
			},
			wantBasic:      true,
			wantNative:     true,
			wantPlanType:   "team",
			wantPaidPlan:   true,
			wantOAuthRoute: OpenAIImagesOAuthRouteResponses,
		},
		{
			name: "oauth business prolite supports native",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Credentials: map[string]any{
					"plan_type": " SELF_SERVE_BUSINESS_PROLITE ",
				},
			},
			wantBasic:      true,
			wantNative:     true,
			wantPlanType:   "self_serve_business_prolite",
			wantPaidPlan:   true,
			wantOAuthRoute: OpenAIImagesOAuthRouteResponses,
		},
		{
			name: "oauth business pro supports native",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Credentials: map[string]any{
					"plan_type": "self_serve_business_pro",
				},
			},
			wantBasic:      true,
			wantNative:     true,
			wantPlanType:   "self_serve_business_pro",
			wantPaidPlan:   true,
			wantOAuthRoute: OpenAIImagesOAuthRouteResponses,
		},
		{
			name: "oauth unknown falls back to basic only",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Credentials: map[string]any{
					"plan_type": " mystery-tier ",
				},
			},
			wantBasic:      true,
			wantNative:     false,
			wantPlanType:   "mystery-tier",
			wantPaidPlan:   false,
			wantOAuthRoute: OpenAIImagesOAuthRouteBackend,
		},
		{
			name: "oauth empty falls back to basic only",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
			},
			wantBasic:      true,
			wantNative:     false,
			wantPlanType:   "",
			wantPaidPlan:   false,
			wantOAuthRoute: OpenAIImagesOAuthRouteBackend,
		},
		{
			name: "openai login backend basic only",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeWeb,
			},
			wantBasic:      true,
			wantNative:     false,
			wantPlanType:   "",
			wantPaidPlan:   false,
			wantOAuthRoute: OpenAIImagesOAuthRouteBackend,
		},
		{
			name: "api key still supports native",
			account: &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeAPIKey,
				Credentials: map[string]any{
					"plan_type": "plus",
				},
			},
			wantBasic:      true,
			wantNative:     true,
			wantPlanType:   "",
			wantPaidPlan:   false,
			wantOAuthRoute: OpenAIImagesOAuthRoute(""),
		},
		{
			name: "non openai account unsupported",
			account: &Account{
				Platform: PlatformAnthropic,
				Type:     AccountTypeOAuth,
				Credentials: map[string]any{
					"plan_type": "pro",
				},
			},
			wantBasic:      false,
			wantNative:     false,
			wantPlanType:   "",
			wantPaidPlan:   false,
			wantOAuthRoute: OpenAIImagesOAuthRoute(""),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.wantPlanType, tc.account.GetOpenAIPlanType())
			require.Equal(t, tc.wantPaidPlan, tc.account.IsOpenAIOAuthPaidImagePlan())
			require.Equal(t, tc.wantOAuthRoute, tc.account.ResolveOpenAIImagesOAuthRoute())
			require.Equal(t, tc.wantBasic, tc.account.SupportsOpenAIImageCapability(OpenAIImagesCapabilityBasic))
			require.Equal(t, tc.wantNative, tc.account.SupportsOpenAIImageCapability(OpenAIImagesCapabilityNative))
		})
	}
}

func TestAccountSupportsOpenAIImageCapability_SetupTokenSupportsNative(t *testing.T) {
	account := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeSetupToken,
	}

	require.True(t, account.SupportsOpenAIImageCapability(OpenAIImagesCapabilityBasic))
	require.True(t, account.SupportsOpenAIImageCapability(OpenAIImagesCapabilityNative))
	require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityEmbeddings))
}

func TestAccountSupportsOpenAIImageCapability_EmptyRequirementDoesNotRejectGrok(t *testing.T) {
	account := &Account{
		Platform: PlatformGrok,
		Type:     AccountTypeOAuth,
	}

	require.True(t, account.SupportsOpenAIImageCapability(""))
	require.False(t, account.SupportsOpenAIImageCapability(OpenAIImagesCapabilityBasic))
}

func TestAccountSupportsOpenAIEndpointCapability(t *testing.T) {
	t.Run("OpenAI APIKey 默认兼容 chat、embeddings 和 alpha search", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
		}

		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityEmbeddings))
		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityAlphaSearch))
	})

	t.Run("OpenAI OAuth 默认仅兼容 chat", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
		}

		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityAlphaSearch))
		require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityEmbeddings))
	})

	t.Run("alpha search 允许 OpenAI OAuth/PAT 与 APIKey 账号，拒绝 Grok", func(t *testing.T) {
		// OAuth/PAT 走 chatgpt.com Codex 端点，APIKey 走 {base_url}/v1/alpha/search，
		// 两类都能承接独立搜索（APIKey 被排除曾导致纯 APIKey 分组搜索失效的回归）。
		apiKey := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
		}
		oauth := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
		}
		grok := &Account{
			Platform: PlatformGrok,
			Type:     AccountTypeAPIKey,
		}

		require.True(t, apiKey.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityAlphaSearch))
		require.True(t, oauth.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityAlphaSearch))
		require.False(t, grok.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityAlphaSearch))
	})

	t.Run("显式列表支持同时声明 chat 和 embeddings", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"openai_capabilities": []any{"chat_completions", "embeddings"},
			},
		}

		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityEmbeddings))
	})

	t.Run("显式列表只声明 chat 时不支持 embeddings", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"openai_capabilities": []any{"chat_completions"},
			},
		}

		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
		// chat 能力隐含放行 alpha search（OAuth/APIKey 语义一致）。
		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityAlphaSearch))
		require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityEmbeddings))
	})

	t.Run("OAuth 显式列表沿用 chat 能力放行 alpha search", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Credentials: map[string]any{
				"openai_capabilities": []any{"chat_completions"},
			},
		}

		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityAlphaSearch))
	})

	t.Run("显式列表只声明 chat 时仍支持 responses 兼容兜底", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"openai_capabilities": []any{"chat_completions"},
			},
		}

		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponses))
	})

	t.Run("显式 map 支持单独关闭 chat 并开启 embeddings", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"openai_capabilities": map[string]any{
					"chat_completions": false,
					"embeddings":       true,
				},
			},
		}

		require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityEmbeddings))
	})

	t.Run("空 openai_capabilities（{}）与未配置一致，不排除 OAuth 文本调度", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Credentials: map[string]any{
				"openai_capabilities": map[string]any{},
			},
		}

		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponses))
	})

	t.Run("空 openai_capabilities（[]any）与未配置一致，不排除 OAuth 文本调度", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Credentials: map[string]any{
				"openai_capabilities": []any{},
			},
		}

		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
	})

	t.Run("空 openai_capabilities（[]string）与未配置一致，不排除 OAuth 文本调度", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Credentials: map[string]any{
				"openai_capabilities": []string{},
			},
		}

		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
	})

	t.Run("非空但全 false 的 map 仍按显式禁用处理，不默认放行", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Credentials: map[string]any{
				"openai_capabilities": map[string]any{"chat_completions": false},
			},
		}

		require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
	})

	t.Run("类型异常（字符串）仍视为已配置但不含能力，不默认放行", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Credentials: map[string]any{
				"openai_capabilities": "chat_completions",
			},
		}

		require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
	})

	t.Run("未知能力不应默认放行", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
		}

		require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapability("unknown")))
	})

	t.Run("responses 能力：未探测的 APIKey 默认放行", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
		}

		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative))
	})

	t.Run("responses 能力：探测确认不支持的 APIKey 被排除", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Extra:    map[string]any{"openai_responses_supported": false},
		}

		require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative))
		// 非生图路径仍可选中（只要求 chat_completions）。
		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
	})

	t.Run("responses 能力：探测确认支持的 APIKey 放行", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Extra:    map[string]any{"openai_responses_supported": true},
		}

		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative))
	})

	t.Run("responses 能力：force_chat_completions 覆盖排除 APIKey", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Extra:    map[string]any{"openai_responses_mode": "force_chat_completions"},
		}

		require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative))
	})

	t.Run("responses 能力：OAuth 账号不受探测标记影响", func(t *testing.T) {
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Extra:    map[string]any{"openai_responses_supported": false},
		}

		require.True(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative))
	})

	t.Run("responses 能力：仍需通过 chat_completions 配置集校验", func(t *testing.T) {
		// 未探测（默认支持 responses），但显式能力集未声明 chat_completions。
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"openai_capabilities": []any{"embeddings"},
			},
		}

		require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative))
	})
}

func TestBuildOpenAIImagesURL_HandlesVersionedBaseURL(t *testing.T) {
	require.Equal(t,
		"https://image-upstream.example/v1/images/generations",
		buildOpenAIImagesURL("https://image-upstream.example/v1", openAIImagesGenerationsEndpoint),
	)
	require.Equal(t,
		"https://open.bigmodel.cn/api/paas/v4/images/generations",
		buildOpenAIImagesURL("https://open.bigmodel.cn/api/paas/v4", openAIImagesGenerationsEndpoint),
	)
	require.Equal(t,
		"https://image-upstream.example/v1/images/edits",
		buildOpenAIImagesURL("https://image-upstream.example/v1/", openAIImagesEditsEndpoint),
	)
	require.Equal(t,
		"https://image-upstream.example/v1/images/generations",
		buildOpenAIImagesURL("https://image-upstream.example", openAIImagesGenerationsEndpoint),
	)
	require.Equal(t,
		"https://image-upstream.example/v1/images/generations",
		buildOpenAIImagesURL("https://image-upstream.example/v1/images/generations", openAIImagesGenerationsEndpoint),
	)
}

type openAIImagesSSEEvent struct {
	Name string
	Data string
}

func parseOpenAIImagesSSEEvents(body string) []openAIImagesSSEEvent {
	chunks := strings.Split(body, "\n\n")
	events := make([]openAIImagesSSEEvent, 0, len(chunks))
	for _, chunk := range chunks {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" {
			continue
		}
		var event openAIImagesSSEEvent
		for _, line := range strings.Split(chunk, "\n") {
			switch {
			case strings.HasPrefix(line, "event: "):
				event.Name = strings.TrimSpace(strings.TrimPrefix(line, "event: "))
			case strings.HasPrefix(line, "data: "):
				event.Data = strings.TrimSpace(strings.TrimPrefix(line, "data: "))
			}
		}
		if event.Name != "" || event.Data != "" {
			events = append(events, event)
		}
	}
	return events
}

func findOpenAIImagesSSEEvent(events []openAIImagesSSEEvent, name string) (openAIImagesSSEEvent, bool) {
	for _, event := range events {
		if event.Name == name {
			return event, true
		}
	}
	return openAIImagesSSEEvent{}, false
}

func TestOpenAIGatewayServiceForwardImages_OAuthPassesNAndReturnsAllImages(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-1","prompt":"draw a cat","size":"1024x1024","quality":"high","n":3}`)

	httpReq := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httpReq
	c.Set("api_key", &APIKey{ID: 42})

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	upstream := &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_img_123"},
			},
			Body: io.NopCloser(strings.NewReader(
				"data: {\"type\":\"response.completed\",\"response\":{\"created_at\":1710000000,\"usage\":{\"input_tokens\":11,\"output_tokens\":22,\"input_tokens_details\":{\"cached_tokens\":3},\"output_tokens_details\":{\"image_tokens\":7}},\"tool_usage\":{\"image_gen\":{\"input_tokens\":46,\"output_tokens\":2459,\"output_tokens_details\":{\"image_tokens\":2459},\"images\":3}},\"output\":[{\"type\":\"image_generation_call\",\"result\":\"aW1hZ2UtMQ==\",\"revised_prompt\":\"draw a cat 1\",\"output_format\":\"png\",\"quality\":\"high\",\"size\":\"1024x1024\"},{\"type\":\"image_generation_call\",\"result\":\"aW1hZ2UtMg==\",\"revised_prompt\":\"draw a cat 2\",\"output_format\":\"png\",\"quality\":\"high\",\"size\":\"1024x1024\"},{\"type\":\"image_generation_call\",\"result\":\"aW1hZ2UtMw==\",\"revised_prompt\":\"draw a cat 3\",\"output_format\":\"png\",\"quality\":\"high\",\"size\":\"1024x1024\"}]}}\n\n" +
					"data: [DONE]\n\n",
			)),
		},
	}
	svc.httpUpstream = upstream

	var backendFactoryCalls atomic.Int32
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		backendFactoryCalls.Add(1)
		return nil, fmt.Errorf("backend route should not be used")
	})

	account := &Account{
		ID:       1,
		Name:     "openai-oauth",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token":       "token-123",
			"plan_type":          "plus",
			"chatgpt_account_id": "acct-123",
		},
	}
	require.Equal(t, OpenAIImagesOAuthRouteResponses, account.ResolveOpenAIImagesOAuthRoute())

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.NotNil(t, result.ReasoningEffort)
	require.Equal(t, "high", *result.ReasoningEffort)
	require.Equal(t, "gpt-image-1", result.Model)
	require.Equal(t, "gpt-image-1", result.UpstreamModel)
	require.Equal(t, "/backend-api/codex/responses", result.UpstreamEndpoint)
	require.Equal(t, 3, result.ImageCount)
	require.Equal(t, 46, result.Usage.InputTokens)
	require.Equal(t, 2459, result.Usage.OutputTokens)
	require.Equal(t, 2459, result.Usage.ImageOutputTokens)

	require.Zero(t, backendFactoryCalls.Load())
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, chatgptCodexURL, upstream.lastReq.URL.String())
	require.Equal(t, "chatgpt.com", upstream.lastReq.Host)
	require.Equal(t, HTTPUpstreamProfileOpenAI, HTTPUpstreamProfileFromContext(upstream.lastReq.Context()))
	require.Equal(t, "application/json", upstream.lastReq.Header.Get("Content-Type"))
	require.Equal(t, "text/event-stream", upstream.lastReq.Header.Get("Accept"))
	require.Equal(t, "acct-123", upstream.lastReq.Header.Get("chatgpt-account-id"))
	require.Equal(t, "responses=experimental", upstream.lastReq.Header.Get("OpenAI-Beta"))

	require.Equal(t, openAIImagesResponsesMainModel, gjson.GetBytes(upstream.lastBody, "model").String())
	require.True(t, gjson.GetBytes(upstream.lastBody, "stream").Bool())
	require.Equal(t, "image_generation", gjson.GetBytes(upstream.lastBody, "tools.0.type").String())
	require.Equal(t, "generate", gjson.GetBytes(upstream.lastBody, "tools.0.action").String())
	require.Equal(t, "gpt-image-1", gjson.GetBytes(upstream.lastBody, "tools.0.model").String())
	require.Equal(t, "1024x1024", gjson.GetBytes(upstream.lastBody, "tools.0.size").String())
	require.Equal(t, "high", gjson.GetBytes(upstream.lastBody, "tools.0.quality").String())
	require.Equal(t, int64(3), gjson.GetBytes(upstream.lastBody, "tools.0.n").Int())
	require.Equal(t, "draw a cat", gjson.GetBytes(upstream.lastBody, "input.0.content.0.text").String())

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "gpt-image-1", gjson.Get(rec.Body.String(), "model").String())
	require.Len(t, gjson.Get(rec.Body.String(), "data").Array(), 3)
	require.Equal(t, "aW1hZ2UtMQ==", gjson.Get(rec.Body.String(), "data.0.b64_json").String())
	require.Equal(t, "aW1hZ2UtMg==", gjson.Get(rec.Body.String(), "data.1.b64_json").String())
	require.Equal(t, "aW1hZ2UtMw==", gjson.Get(rec.Body.String(), "data.2.b64_json").String())
	require.Equal(t, "draw a cat 1", gjson.Get(rec.Body.String(), "data.0.revised_prompt").String())
	require.Equal(t, "draw a cat 3", gjson.Get(rec.Body.String(), "data.2.revised_prompt").String())
}

func TestParseImageUsageSnapshot_CacheWriteTTL(t *testing.T) {
	const split = `{"cache_write_tokens":10,"cache_write_tokens_details":{"ttl_30m_tokens":3,"ttl_12h_tokens":7}}`
	tests := []struct {
		name, first, next string
		want              [3]int
	}{
		{"equal total gains TTL", `{"cache_write_tokens":10}`, split, [3]int{10, 3, 7}},
		{"equal total replaces TTL", split, `{"cache_write_tokens":10,"cache_write_tokens_details":{"ttl_30m_tokens":7,"ttl_12h_tokens":3}}`, [3]int{10, 7, 3}},
		{"explicit zero clears TTL", split, `{"cache_write_tokens":0}`, [3]int{0, 0, 0}},
		{"smaller total replaces TTL", split, `{"cache_write_tokens":4,"cache_write_tokens_details":{"ttl_30m_tokens":1,"ttl_12h_tokens":3}}`, [3]int{4, 1, 3}},
		{"declared total without TTL clears split", split, `{"cache_write_tokens":10}`, [3]int{10, 0, 0}},
		{"invalid TTL clears split", split, `{"cache_write_tokens":10,"cache_write_tokens_details":{"ttl_30m_tokens":2,"ttl_12h_tokens":9}}`, [3]int{10, 0, 0}},
		{"missing write preserves snapshot", split, `{}`, [3]int{10, 3, 7}},
		{"TTL without write preserves snapshot", split, `{"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":10}}`, [3]int{10, 3, 7}},
		{"invalid write preserves snapshot", split, `{"cache_write_tokens":"0"}`, [3]int{10, 3, 7}},
	}
	for _, event := range []string{"image_generation.completed", "response.in_progress", "response.completed"} {
		for _, tt := range tests {
			t.Run(event+"/"+tt.name, func(t *testing.T) {
				svc := &OpenAIGatewayService{}
				var usage OpenAIUsage
				var presence openAIImageUsagePresence
				for i, details := range []string{tt.first, tt.next, `{}`} {
					raw := fmt.Sprintf(`{"input_tokens":100,"input_tokens_details":%s,"output_tokens":20,"output_tokens_details":{"image_tokens":20}}`, details)
					payload := fmt.Sprintf(`{"type":%q,"usage":%s}`, event, raw)
					if strings.HasPrefix(event, "response.") {
						payload = fmt.Sprintf(`{"type":%q,"response":{"usage":%s}}`, event, raw)
					}
					svc.parseImageUsageSnapshot([]byte(payload), &usage, &presence)
					require.Equal(t, 100, usage.InputTokens)
					require.Equal(t, 20, usage.OutputTokens)
					require.True(t, presence.cacheWrite)
					if i > 0 {
						require.Equal(t, tt.want, [3]int{usage.CacheCreationInputTokens, usage.CacheCreation30mInputTokens, usage.CacheCreation12hInputTokens}, "snapshot %d", i)
					}
				}
			})
		}
	}
}

func TestParseOpenAIImagesSSEUsageBytes_CacheWriteTTL(t *testing.T) {
	tests := []struct {
		name, details           string
		cacheWrite, short, long int
	}{
		{"30m", `{"ttl_30m_tokens":10,"ttl_12h_tokens":0}`, 10, 10, 0},
		{"12h", `{"ttl_30m_tokens":0,"ttl_12h_tokens":10}`, 10, 0, 10},
		{"mixed", `{"ttl_30m_tokens":3,"ttl_12h_tokens":7}`, 10, 3, 7},
		{"zero", `{"ttl_30m_tokens":0,"ttl_12h_tokens":0}`, 0, 0, 0},
		{"missing", ``, 10, 0, 0},
		{"null", `null`, 10, 0, 0},
		{"partial", `{"ttl_12h_tokens":10}`, 10, 0, 0},
		{"non-numeric", `{"ttl_30m_tokens":"0","ttl_12h_tokens":"10"}`, 10, 0, 0},
		{"negative", `{"ttl_30m_tokens":-1,"ttl_12h_tokens":11}`, 10, 0, 0},
		{"fractional", `{"ttl_30m_tokens":0.5,"ttl_12h_tokens":9.5}`, 10, 0, 0},
		{"underreported", `{"ttl_30m_tokens":0,"ttl_12h_tokens":9}`, 10, 0, 0},
		{"overreported", `{"ttl_30m_tokens":9,"ttl_12h_tokens":9}`, 10, 0, 0},
	}
	for _, tt := range tests {
		for _, route := range []string{"images_sse", "image_snapshot"} {
			t.Run(tt.name+"/"+route, func(t *testing.T) {
				details := ""
				if tt.details != "" {
					details = `,"cache_write_tokens_details":` + tt.details
				}
				tool := fmt.Sprintf(`{"input_tokens":46,"input_tokens_details":{"image_tokens":6,"cached_tokens":4,"cached_tokens_details":{"image_tokens":2},"cache_write_tokens":%d%s},"output_tokens":20,"output_tokens_details":{"image_tokens":18}}`, tt.cacheWrite, details)
				payload := []byte(`{"type":"response.completed","response":{"usage":{"input_tokens":3,"output_tokens":4},"tool_usage":{"image_gen":` + tool + `}}}`)
				usage := OpenAIUsage{InputTokens: 999, CacheCreationInputTokens: 99, CacheCreation12hInputTokens: 99}
				svc := &OpenAIGatewayService{}
				if route == "images_sse" {
					svc.parseOpenAIImagesSSEUsageBytes(payload, &usage)
				} else {
					svc.parseImageUsageSnapshot(payload, &usage, &openAIImageUsagePresence{})
				}
				require.Equal(t, OpenAIUsage{
					InputTokens: 46, TextInputTokens: 40, ImageInputTokens: 6,
					OutputTokens: 20, TextOutputTokens: 2, ImageOutputTokens: 18,
					CacheReadInputTokens: 4, ImageCacheReadTokens: 2,
					CacheCreationInputTokens:    tt.cacheWrite,
					CacheCreation30mInputTokens: tt.short,
					CacheCreation12hInputTokens: tt.long,
				}, usage)
			})
		}
	}
}

func TestParseOpenAIImagesSSEUsageBytes_ToolUsagePrecedenceAndFallback(t *testing.T) {
	svc := &OpenAIGatewayService{}
	fallback := OpenAIUsage{InputTokens: 3, OutputTokens: 4, TextInputTokens: 3, TextOutputTokens: 2, ImageOutputTokens: 2}
	tests := []struct {
		name      string
		toolUsage string
		want      OpenAIUsage
	}{
		{
			name:      "valid tool usage takes atomic precedence",
			toolUsage: `{"input_tokens":4.6e1,"output_tokens":2459e0,"output_tokens_details":{"image_tokens":24590e-1}}`,
			want:      OpenAIUsage{InputTokens: 46, OutputTokens: 2459, TextInputTokens: 46, ImageOutputTokens: 2459},
		},
		{
			name:      "image input is clamped before text accounting",
			toolUsage: `{"input_tokens":46,"input_tokens_details":{"image_tokens":47},"output_tokens":2459,"output_tokens_details":{"image_tokens":2459}}`,
			want:      OpenAIUsage{InputTokens: 46, ImageInputTokens: 46, OutputTokens: 2459, ImageOutputTokens: 2459},
		},
		{name: "absent", want: fallback},
		{name: "malformed field", toolUsage: `{"input_tokens":"46","output_tokens":2459,"output_tokens_details":{"image_tokens":2459}}`, want: fallback},
		{name: "fractional field", toolUsage: `{"input_tokens":46,"output_tokens":2459.5,"output_tokens_details":{"image_tokens":2459}}`, want: fallback},
		{name: "negative field", toolUsage: `{"input_tokens":46,"output_tokens":2459,"output_tokens_details":{"image_tokens":-1}}`, want: fallback},
		{name: "image output exceeds total output", toolUsage: `{"input_tokens":46,"output_tokens":2458,"output_tokens_details":{"image_tokens":2459}}`, want: fallback},
		{name: "overflow field", toolUsage: `{"input_tokens":46,"output_tokens":9223372036854775808,"output_tokens_details":{"image_tokens":2459}}`, want: fallback},
		{name: "incomplete object", toolUsage: `{"input_tokens":46,"output_tokens":2459}`, want: fallback},
		{name: "hostile huge exponent", toolUsage: `{"input_tokens":1e1000000000,"output_tokens":2459,"output_tokens_details":{"image_tokens":2459}}`, want: fallback},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			toolUsageField := ""
			if tt.toolUsage != "" {
				toolUsageField = `,"tool_usage":{"image_gen":` + tt.toolUsage + `}`
			}
			payload := []byte(`{"type":"response.completed","response":{"usage":{"input_tokens":3,"output_tokens":4,"output_tokens_details":{"image_tokens":2}}` + toolUsageField + `}}`)
			var got OpenAIUsage
			svc.parseOpenAIImagesSSEUsageBytes(payload, &got)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestParseOpenAIImagesSSEUsageBytes_MalformedCompletedDoesNotOverrideUsage(t *testing.T) {
	svc := &OpenAIGatewayService{}
	var usage OpenAIUsage

	svc.parseOpenAIImagesSSEUsageBytes([]byte(`{"type":"response.output_item.done","item":{"type":"image_generation_call","result":"aW1hZ2U="}}`), &usage)
	svc.parseOpenAIImagesSSEUsageBytes([]byte(`{"type":"response.completed","response":{"usage":{"input_tokens":3,"output_tokens":4,"output_tokens_details":{"image_tokens":2}}}}`), &usage)
	svc.parseOpenAIImagesSSEUsageBytes([]byte(`{"type":"response.completed","response":{"tool_usage":{"image_gen":{"input_tokens":46,"output_tokens":2459,"output_tokens_details":{"image_tokens":2459}}}}} trailing`), &usage)

	require.Equal(t, OpenAIUsage{InputTokens: 3, OutputTokens: 4, TextInputTokens: 3, TextOutputTokens: 2, ImageOutputTokens: 2}, usage)
}

func TestBoundedJSONNonNegativeInt(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want int
		ok   bool
	}{
		{name: "scale reduction before accumulation", raw: `10000000000000000000e-19`, want: 1, ok: true},
		{name: "decimal scale reduction", raw: `10000000000000000000.0e-19`, want: 1, ok: true},
		{name: "fractional after scale reduction", raw: `10000000000000000001e-19`, ok: false},
		{name: "overflow after scale reduction", raw: `92233720368547758080e-1`, ok: false},
		{name: "zero with negative exponent", raw: `0e-100`, want: 0, ok: true},
		{name: "zero beyond exponent bound", raw: `0e101`, want: 0, ok: true},
		{name: "zero padded decimal beyond exponent bound", raw: `0.000000e+000000000000000000000000000000000000000000000000101`, want: 0, ok: true},
		{name: "zero padded exponent", raw: `1e0000`, want: 1, ok: true},
		{name: "negative zero syntax", raw: `-0e101`, ok: false},
		{name: "hostile exponent", raw: `1e-1000`, ok: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := boundedJSONNonNegativeInt(gjson.Parse(tt.raw))
			require.Equal(t, tt.ok, ok)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestOpenAIGatewayServiceForwardImages_OAuthUpstreamHTTPErrorSurfacesRealError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-1","prompt":"draw a cat","response_format":"b64_json"}`)

	// The non-failover upstream error path is shared by /generations and /edits;
	// use /generations here so the request parses without an uploaded image.
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	c.Set("api_key", &APIKey{ID: 42})

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	svc.httpUpstream = &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusBadRequest,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Request-Id": []string{"req_img_badreq"},
			},
			Body: io.NopCloser(strings.NewReader(
				`{"error":{"message":"Invalid value for 'size': expected one of 1024x1024, 1536x1024.","type":"invalid_request_error","param":"size","code":"unknown_parameter"}}`,
			)),
		},
	}

	account := &Account{
		ID:       1,
		Name:     "openai-oauth",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "token-123",
			"plan_type":    "plus",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")
	require.Nil(t, result)

	var upstreamErr *OpenAIImagesUpstreamError
	require.ErrorAs(t, err, &upstreamErr)
	require.Equal(t, http.StatusBadRequest, upstreamErr.StatusCode)
	require.Equal(t, "invalid_request_error", upstreamErr.ErrorType)
	require.Equal(t, "unknown_parameter", upstreamErr.Code)

	// The client must receive the actual upstream status code and message instead
	// of a generic 502 "Upstream request failed".
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "invalid_request_error", gjson.Get(rec.Body.String(), "error.type").String())
	require.Equal(t, "unknown_parameter", gjson.Get(rec.Body.String(), "error.code").String())
	require.Equal(t, "size", gjson.Get(rec.Body.String(), "error.param").String())
	require.Contains(t, gjson.Get(rec.Body.String(), "error.message").String(), "Invalid value for 'size'")
}

func TestOpenAIGatewayServiceForwardImages_OAuthNonStreamModerationBlockedReturnsClientError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-1","prompt":"draw blocked image","response_format":"b64_json"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	c.Set("api_key", &APIKey{ID: 42})

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	svc.httpUpstream = &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_img_blocked"},
			},
			Body: io.NopCloser(strings.NewReader(
				"data: {\"type\":\"response.created\",\"response\":{\"created_at\":1710000020}}\n\n" +
					"data: {\"type\":\"error\",\"error\":{\"type\":\"image_generation_user_error\",\"code\":\"moderation_blocked\",\"message\":\"Your request was rejected by the safety system. safety_violations=[sexual].\"}}\n\n" +
					"data: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_blocked\",\"status\":\"failed\",\"error\":{\"type\":\"image_generation_user_error\",\"code\":\"moderation_blocked\",\"message\":\"Your request was rejected by the safety system. safety_violations=[sexual].\"}}}\n\n",
			)),
		},
	}

	account := &Account{
		ID:       1,
		Name:     "openai-oauth",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token":       "token-123",
			"plan_type":          "plus",
			"chatgpt_account_id": "acct-123",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")
	require.Nil(t, result)
	var upstreamErr *OpenAIImagesUpstreamError
	require.ErrorAs(t, err, &upstreamErr)
	require.Equal(t, http.StatusBadRequest, upstreamErr.StatusCode)
	require.Equal(t, "moderation_blocked", upstreamErr.Code)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "image_generation_user_error", gjson.Get(rec.Body.String(), "error.type").String())
	require.Equal(t, "moderation_blocked", gjson.Get(rec.Body.String(), "error.code").String())
	require.Contains(t, gjson.Get(rec.Body.String(), "error.message").String(), "safety system")
}

func TestOpenAIGatewayServiceForwardImages_OAuthNonStreamServerErrorReturnsFailoverBeforeFlush(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-1","prompt":"draw a cat","response_format":"b64_json"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{
		httpUpstream: &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type": []string{"text/event-stream"},
					"X-Request-Id": []string{"req_img_server_error"},
				},
				Body: io.NopCloser(strings.NewReader(
					"data: {\"type\":\"response.created\",\"response\":{\"created_at\":1710000021}}\n\n" +
						"data: {\"type\":\"error\",\"error\":{\"type\":\"server_error\",\"code\":\"server_error\",\"message\":\"The image service is temporarily unavailable.\"}}\n\n",
				)),
			},
		},
	}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	account := &Account{
		ID:       21,
		Name:     "openai-oauth-server-error",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token":       "token-123",
			"plan_type":          "plus",
			"chatgpt_account_id": "acct-123",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")

	require.Nil(t, result)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
	require.Contains(t, string(failoverErr.ResponseBody), "temporarily unavailable")
	require.False(t, c.Writer.Written())
	require.Empty(t, rec.Body.String())

	rawEvents, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := rawEvents.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 1)
	require.Equal(t, "failover", events[0].Kind)
	require.Equal(t, account.ID, events[0].AccountID)
	require.Equal(t, http.StatusBadGateway, events[0].UpstreamStatusCode)
}

func TestOpenAIGatewayServiceForwardImages_OAuth429CarriesSameAccountRetryWindow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-1","prompt":"draw a cat","response_format":"b64_json"}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     http.Header{"Retry-After": []string{"1"}, "X-Request-Id": []string{"req_img_oauth_429"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"rate limited"}}`)),
	}}}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	account := &Account{ID: 22, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "token-123", "plan_type": "plus"}}
	startedAt := time.Now()

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")

	require.Nil(t, result)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.True(t, failoverErr.RetryableOnSameAccount)
	require.Equal(t, time.Second, failoverErr.SameAccountRetryDelay)
	require.WithinDuration(t, startedAt.Add(openAIOAuth429RetryWindow), failoverErr.SameAccountRetryDeadline, time.Second)
}

func TestOpenAIImagesOAuthBodyReadTransportErrorFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"X-Request-Id": []string{"req_h2_read_failure"},
			"X-Upstream":   []string{"preserved"},
		},
		Body: &openAIImagesReadErrorBody{err: errors.New("stream error: stream ID 11; INTERNAL_ERROR; received from peer")},
	}
	account := &Account{ID: 5400, Name: "openai-oauth", Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	svc := &OpenAIGatewayService{}

	_, _, _, readErr := svc.handleOpenAIImagesOAuthNonStreamingResponse(context.Background(), resp, c, account, "b64_json", "gpt-image-2")
	require.Error(t, readErr)
	err := svc.handleOpenAIImagesOAuthResponseError(context.Background(), c, account, "gpt-image-2", "https://api.openai.com/v1/responses", resp, OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c), readErr)

	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
	require.JSONEq(t, `{"error":{"type":"upstream_error","code":"upstream_http2_stream_error","message":"Upstream HTTP/2 stream failed"}}`, string(failoverErr.ResponseBody))
	require.Equal(t, "req_h2_read_failure", failoverErr.ResponseHeaders.Get("x-request-id"))
	require.Equal(t, "preserved", failoverErr.ResponseHeaders.Get("x-upstream"))
	resp.Header.Set("X-Upstream", "mutated")
	require.Equal(t, "preserved", failoverErr.ResponseHeaders.Get("x-upstream"))

	rawEvents, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := rawEvents.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 1)
	require.Equal(t, "failover", events[0].Kind)
	require.Equal(t, "req_h2_read_failure", events[0].UpstreamRequestID)
	require.Equal(t, "Upstream HTTP/2 stream failed", events[0].Message)
}

func TestOpenAIGatewayServiceForwardImages_OAuthStreamServerErrorBeforeFlushKeepsFailoverEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat","stream":true,"response_format":"b64_json"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{
		httpUpstream: &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type": []string{"text/event-stream"},
					"X-Request-Id": []string{"req_img_server_error_before_partial"},
				},
				Body: io.NopCloser(strings.NewReader(
					"data: {\"type\":\"error\",\"error\":{\"type\":\"server_error\",\"code\":\"server_error\",\"message\":\"The image service is temporarily unavailable.\"}}\n\n",
				)),
			},
		},
	}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	account := &Account{
		ID:       23,
		Name:     "openai-oauth-stream-server-error",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token":       "token-123",
			"plan_type":          "plus",
			"chatgpt_account_id": "acct-123",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")

	require.Nil(t, result)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
	require.False(t, c.Writer.Written())
	require.Empty(t, rec.Body.String())

	rawEvents, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := rawEvents.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 1)
	require.Equal(t, "failover", events[0].Kind)
	require.Equal(t, account.ID, events[0].AccountID)
	require.Equal(t, http.StatusBadGateway, events[0].UpstreamStatusCode)
}

func TestOpenAIImagesOAuthBodyReadErrorsNotMisclassified(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{name: "context canceled", err: context.Canceled},
		{name: "response too large", err: fmt.Errorf("%w: limit=1", ErrUpstreamResponseBodyTooLarge)},
		{name: "semantic error", err: &OpenAIImagesUpstreamError{StatusCode: http.StatusBadRequest, ErrorType: "invalid_request_error", Code: "invalid_value", Message: "bad image request"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)}
			err := tt.err
			if tt.name != "semantic error" && shouldClassifyOpenAIUpstreamStreamReadError(err, c.Request.Context()) {
				err = newOpenAIUpstreamStreamReadError(err)
			}

			got := (&OpenAIGatewayService{}).handleOpenAIImagesOAuthResponseError(context.Background(), c, &Account{Platform: PlatformOpenAI}, "gpt-image-2", "", resp, OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c), err)
			var failoverErr *UpstreamFailoverError
			require.False(t, errors.As(got, &failoverErr))
			require.ErrorIs(t, got, tt.err)
		})
	}
}

func TestOpenAIImagesOAuthTransportErrorAfterDownstreamWriteDoesNotFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	before := OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c)
	_, writeErr := c.Writer.Write([]byte("downstream image bytes"))
	require.NoError(t, writeErr)
	classifiedErr := newOpenAIUpstreamStreamReadError(errors.New("unexpected EOF"))
	account := &Account{ID: 5401, Name: "openai-oauth", Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	resp := &http.Response{Header: http.Header{"X-Request-Id": []string{"req_after_write"}}}

	err := (&OpenAIGatewayService{}).handleOpenAIImagesOAuthResponseError(context.Background(), c, account, "gpt-image-2", "", resp, before, classifiedErr)

	var failoverErr *UpstreamFailoverError
	require.False(t, errors.As(err, &failoverErr))
	require.ErrorIs(t, err, classifiedErr)
	rawEvents, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := rawEvents.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 1)
	require.Equal(t, "retry_exhausted_failover", events[0].Kind)
}

func TestShouldClassifyOpenAIUpstreamStreamReadErrorTransportStrings(t *testing.T) {
	for _, message := range []string{"unexpected EOF", "connection reset by peer", "broken pipe", "use of closed network connection"} {
		t.Run(message, func(t *testing.T) {
			require.True(t, shouldClassifyOpenAIUpstreamStreamReadError(errors.New(message)))
		})
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	require.False(t, shouldClassifyOpenAIUpstreamStreamReadError(errors.New("unexpected EOF"), canceledCtx))
}

func TestOpenAIGatewayServiceForwardImages_OAuthStreamServerErrorAfterFlushDoesNotFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-1","prompt":"draw a cat","stream":true,"response_format":"b64_json"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{
		httpUpstream: &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type": []string{"text/event-stream"},
					"X-Request-Id": []string{"req_img_server_error_after_partial"},
				},
				Body: io.NopCloser(strings.NewReader(
					"data: {\"type\":\"response.image_generation_call.partial_image\",\"partial_image_b64\":\"cGFydGlhbA==\",\"partial_image_index\":0,\"output_format\":\"png\"}\n\n" +
						"data: {\"type\":\"error\",\"error\":{\"type\":\"server_error\",\"code\":\"server_error\",\"message\":\"The image service failed after partial output.\"}}\n\n",
				)),
			},
		},
	}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	account := &Account{
		ID:       22,
		Name:     "openai-oauth-partial-server-error",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token":       "token-123",
			"plan_type":          "plus",
			"chatgpt_account_id": "acct-123",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")

	require.Nil(t, result)
	var failoverErr *UpstreamFailoverError
	require.False(t, errors.As(err, &failoverErr))
	var upstreamErr *OpenAIImagesUpstreamError
	require.ErrorAs(t, err, &upstreamErr)
	require.True(t, IsOpenAIImagesRetryableUpstreamError(upstreamErr))
	require.True(t, c.Writer.Written())
	require.Contains(t, rec.Body.String(), "event: image_generation.partial_image")
	require.Contains(t, rec.Body.String(), "event: error")
	require.Contains(t, rec.Body.String(), "failed after partial output")

	rawEvents, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := rawEvents.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 1)
	require.Equal(t, "retry_exhausted_failover", events[0].Kind)
	require.Equal(t, account.ID, events[0].AccountID)
}

func TestOpenAIImagesSSEClientErrorsAreNotRetryable(t *testing.T) {
	tests := []struct {
		name       string
		payload    string
		wantStatus int
	}{
		{
			name:       "invalid request",
			payload:    `{"type":"error","error":{"type":"invalid_request_error","code":"invalid_value","message":"bad size"}}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "content policy",
			payload:    `{"type":"error","error":{"type":"image_generation_user_error","code":"content_policy_violation","message":"blocked"}}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "rate limit remains distinct from server error",
			payload:    `{"type":"error","error":{"type":"rate_limit_exceeded","code":"rate_limit_exceeded","message":"try again"}}`,
			wantStatus: http.StatusTooManyRequests,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			upstreamErr := openAIImagesUpstreamErrorFromSSEPayload([]byte(tt.payload))
			require.NotNil(t, upstreamErr)
			require.Equal(t, tt.wantStatus, upstreamErr.StatusCode)
			require.False(t, IsOpenAIImagesRetryableUpstreamError(upstreamErr))
		})
	}
}

func TestOpenAIGatewayServiceForwardImages_OAuthStreamingResponsesErrorRecordsFinalUpstreamError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat","stream":true}`)

	httpReq := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httpReq

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	require.True(t, parsed.Stream)

	upstream := &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_oauth_stream_error"},
			},
			Body: io.NopCloser(strings.NewReader(
				"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_oauth_error\",\"model\":\"gpt-image-2\",\"status\":\"in_progress\"}}\n\n" +
					"event: error\n" +
					"data: {\"error\":{\"message\":\"first oauth image stream error\",\"type\":\"upstream_error\"}}\n\n" +
					"event: error\n" +
					"data: {\"error\":{\"message\":\"unexpected EOF\",\"type\":\"upstream_error\"}}\n\n" +
					"data: [DONE]\n\n",
			)),
		},
	}
	svc.httpUpstream = upstream

	account := &Account{
		ID:       1,
		Name:     "openai-oauth",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token":       "token-123",
			"plan_type":          "plus",
			"chatgpt_account_id": "acct-123",
		},
	}
	require.Equal(t, OpenAIImagesOAuthRouteResponses, account.ResolveOpenAIImagesOAuthRoute())

	result, err := svc.ForwardImages(withOpenAIImagesForceResponses(context.Background()), c, account, body, parsed, "")
	require.Nil(t, result)
	require.ErrorContains(t, err, "unexpected EOF")
	require.NotContains(t, err.Error(), "first oauth image stream error")
	require.Contains(t, rec.Body.String(), "unexpected EOF")

	v, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := v.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 1)
	require.Equal(t, "unexpected EOF", events[0].Message)
	require.Equal(t, http.StatusOK, events[0].UpstreamStatusCode)
	require.Equal(t, "req_oauth_stream_error", events[0].UpstreamRequestID)
	require.Empty(t, events[0].UpstreamResponseBody)
}

func TestOpenAIGatewayServiceForwardImages_APIKeyGenerationUsesConfiguredV1BaseURL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat","response_format":"b64_json"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{
		cfg: &config.Config{},
		httpUpstream: &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type": []string{"application/json"},
					"X-Request-Id": []string{"req_img_apikey"},
				},
				Body: io.NopCloser(strings.NewReader(`{"created":1710000007,"data":[{"b64_json":"aGVsbG8=","revised_prompt":"draw a cat"}]}`)),
			},
		},
	}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	account := &Account{
		ID:       6,
		Name:     "openai-apikey",
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "test-api-key",
			"base_url": "https://image-upstream.example/v1",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, "gpt-image-2", result.Model)
	require.Equal(t, "gpt-image-2", result.UpstreamModel)

	upstream, ok := svc.httpUpstream.(*httpUpstreamRecorder)
	require.True(t, ok)
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, "https://image-upstream.example/v1/images/generations", upstream.lastReq.URL.String())
	require.Equal(t, "Bearer test-api-key", upstream.lastReq.Header.Get("Authorization"))
	require.Equal(t, "application/json", upstream.lastReq.Header.Get("Content-Type"))
	require.Equal(t, "gpt-image-2", gjson.GetBytes(upstream.lastBody, "model").String())
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "aGVsbG8=", gjson.Get(rec.Body.String(), "data.0.b64_json").String())
}

func TestOpenAIGatewayServiceForwardImages_APIKeyAccessStateUsesTypedFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-1","prompt":"draw a cat"}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	upstreamBody := []byte(`{"error":{"code":"organization_suspended","message":"Organization has been suspended"}}`)
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusForbidden,
		Header: http.Header{
			"Content-Type": []string{"application/json"},
			"X-Request-Id": []string{"req_images_access_state"},
		},
		Body: io.NopCloser(bytes.NewReader(upstreamBody)),
	}}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	account := &Account{
		ID:       51,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key": "sk-test",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")

	require.Nil(t, result)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusForbidden, failoverErr.StatusCode)
	require.Equal(t, GatewayFailureStageAccountAuth, failoverErr.Stage)
	require.Equal(t, GatewayFailureScopeAccount, failoverErr.Scope)
	require.Equal(t, OpenAIUpstreamAccessStateReason, failoverErr.Reason)
	require.Equal(t, NextAccountRetry, failoverErr.NextAccountAction)
	require.Equal(t, http.StatusBadGateway, failoverErr.ClientStatusCode)
	require.Equal(t, openAIUpstreamAccessUnavailableClientMessage, failoverErr.ClientMessage)
	require.False(t, failoverErr.RetryableOnSameAccount)
	require.Equal(t, "req_images_access_state", failoverErr.ResponseHeaders.Get("x-request-id"))
	require.False(t, c.Writer.Written())
}

func TestOpenAIGatewayServiceForwardImages_APIKeyRequestTimeoutReturnsFailoverBeforeWrite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, upstreamBody := range []string{
		`{"error":{"code":"upstream_unavailable","message":"Upstream request failed","type":"adobe_upstream"}}`,
		`{"error":{"message":"Model is overloaded, please retry later","type":"rate_limit_error"}}`,
		`{"error":{"message":"adobe throttled: status 429 retry-after=21.48s envoy=false {\"error_code\":\"rate_limited\",\"message\":\"Too many requests. Please try again later.\"}","type":"rate_limit_error"}}`,
	} {
		t.Run(extractUpstreamErrorMessage([]byte(upstreamBody)), func(t *testing.T) {
			body := []byte(`{"model":"gpt-image-1","prompt":"draw a cat"}`)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusRequestTimeout,
				Header: http.Header{
					"Content-Type": {"application/json"},
				},
				Body: io.NopCloser(strings.NewReader(upstreamBody)),
			}}
			svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
			parsed, err := svc.ParseOpenAIImagesRequest(c, body)
			require.NoError(t, err)
			account := &Account{
				ID: 51, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "sk-test"},
			}

			result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")

			require.Nil(t, result)
			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr)
			require.Equal(t, http.StatusRequestTimeout, failoverErr.StatusCode)
			require.Equal(t, upstreamBody, string(failoverErr.ResponseBody))
			require.False(t, failoverErr.RetryableOnSameAccount)
			require.False(t, IsResponseCommitted(c))
			require.False(t, c.Writer.Written())
			require.Empty(t, rec.Body.String())
		})
	}
}

func TestOpenAIGatewayServiceForwardImages_APIKeyStreamJSONResponseBillsImage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat","stream":true,"response_format":"b64_json"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{
		cfg: &config.Config{},
		httpUpstream: &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type": []string{"application/json"},
					"X-Request-Id": []string{"req_img_stream_json"},
				},
				Body: io.NopCloser(strings.NewReader(`{"created":1710000008,"usage":{"input_tokens":12,"output_tokens":21,"output_tokens_details":{"image_tokens":9}},"data":[{"b64_json":"aGVsbG8=","revised_prompt":"draw a cat"}]}`)),
			},
		},
	}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	account := &Account{
		ID:       7,
		Name:     "openai-apikey",
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "test-api-key",
			"base_url": "https://image-upstream.example/v1",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.Stream)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, 12, result.Usage.InputTokens)
	require.Equal(t, 21, result.Usage.OutputTokens)
	require.Equal(t, 9, result.Usage.ImageOutputTokens)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "aGVsbG8=", gjson.Get(rec.Body.String(), "data.0.b64_json").String())
}

func TestOpenAIGatewayServiceForwardImages_APIKeyStreamRawJSONEventStreamFallbackBillsImage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat","stream":true,"response_format":"b64_json"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{
		cfg: &config.Config{},
		httpUpstream: &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type": []string{"text/event-stream"},
					"X-Request-Id": []string{"req_img_stream_json_mislabeled"},
				},
				Body: io.NopCloser(strings.NewReader(`{"created":1710000009,"usage":{"input_tokens":10,"output_tokens":18,"output_tokens_details":{"image_tokens":8}},"data":[{"b64_json":"ZmluYWw="}]}`)),
			},
		},
	}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	account := &Account{
		ID:       8,
		Name:     "openai-apikey",
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "test-api-key",
			"base_url": "https://image-upstream.example/v1",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.Stream)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, 10, result.Usage.InputTokens)
	require.Equal(t, 18, result.Usage.OutputTokens)
	require.Equal(t, 8, result.Usage.ImageOutputTokens)
	require.Equal(t, "ZmluYWw=", gjson.Get(rec.Body.String(), "data.0.b64_json").String())
}

func TestOpenAIGatewayServiceForwardImages_APIKeyStreamMultilineSSEDataBillsImage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat","stream":true,"response_format":"b64_json"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{
		cfg: &config.Config{},
		httpUpstream: &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type": []string{"text/event-stream"},
					"X-Request-Id": []string{"req_img_stream_multiline"},
				},
				Body: io.NopCloser(strings.NewReader(
					"data: {\"type\":\"image_generation.completed\",\n" +
						"data: \"usage\":{\"input_tokens\":10,\"output_tokens\":18,\"output_tokens_details\":{\"image_tokens\":8}},\n" +
						"data: \"b64_json\":\"ZmluYWw=\",\"output_format\":\"png\"}\n\n" +
						"data: [DONE]\n\n",
				)),
			},
		},
	}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	account := &Account{
		ID:       8,
		Name:     "openai-apikey",
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key": "test-api-key",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.Stream)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, 10, result.Usage.InputTokens)
	require.Equal(t, 18, result.Usage.OutputTokens)
	require.Equal(t, 8, result.Usage.ImageOutputTokens)
}

func TestExtractOpenAIImagesBillableCountFromJSONBytes_CompletedEvent(t *testing.T) {
	body := []byte(`{"type":"image_generation.completed","b64_json":"ZmluYWw=","usage":{"input_tokens":10,"output_tokens":18}}`)

	require.Equal(t, 1, extractOpenAIImagesBillableCountFromJSONBytes(body))
}

func TestOpenAIGatewayServiceForwardImages_APIKeyEditUsesConfiguredV1BaseURL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("model", "gpt-image-2"))
	require.NoError(t, writer.WriteField("prompt", "replace background"))
	imagePart, err := writer.CreateFormFile("image", "source.png")
	require.NoError(t, err)
	_, err = imagePart.Write([]byte("png-image-content"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body.Bytes()))
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{
		cfg: &config.Config{},
		httpUpstream: &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type": []string{"application/json"},
					"X-Request-Id": []string{"req_img_edit_apikey"},
				},
				Body: io.NopCloser(strings.NewReader(`{"created":1710000008,"data":[{"b64_json":"ZWRpdGVk","revised_prompt":"replace background"}]}`)),
			},
		},
	}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body.Bytes())
	require.NoError(t, err)

	account := &Account{
		ID:       7,
		Name:     "openai-apikey",
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "test-api-key",
			"base_url": "https://image-upstream.example/v1/",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body.Bytes(), parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1, result.ImageCount)

	upstream, ok := svc.httpUpstream.(*httpUpstreamRecorder)
	require.True(t, ok)
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, "https://image-upstream.example/v1/images/edits", upstream.lastReq.URL.String())
	require.Equal(t, "Bearer test-api-key", upstream.lastReq.Header.Get("Authorization"))
	require.Contains(t, upstream.lastReq.Header.Get("Content-Type"), "multipart/form-data")
	require.Contains(t, string(upstream.lastBody), `name="model"`)
	require.Contains(t, string(upstream.lastBody), "gpt-image-2")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "ZWRpdGVk", gjson.Get(rec.Body.String(), "data.0.b64_json").String())
}

func TestOpenAIGatewayServiceForwardImages_OAuthStreamingTransformsEvents(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-1","prompt":"draw a cat","stream":true,"response_format":"url"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	upstream := &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_img_stream"},
			},
			Body: io.NopCloser(strings.NewReader(
				"data: {\"type\":\"response.created\",\"response\":{\"created_at\":1710000001,\"tools\":[{\"type\":\"image_generation\",\"model\":\"gpt-image-1\",\"background\":\"auto\",\"output_format\":\"png\",\"quality\":\"high\",\"size\":\"1024x1024\"}]}}\n\n" +
					"data: {\"type\":\"response.image_generation_call.partial_image\",\"partial_image_b64\":\"cGFydGlhbA==\",\"partial_image_index\":0,\"output_format\":\"png\",\"background\":\"auto\"}\n\n" +
					"data: {\"type\":\"response.completed\",\"response\":{\"created_at\":1710000001,\"usage\":{\"input_tokens\":5,\"output_tokens\":9,\"output_tokens_details\":{\"image_tokens\":4}},\"tool_usage\":{\"image_gen\":{\"input_tokens\":46,\"output_tokens\":2459,\"output_tokens_details\":{\"image_tokens\":2459},\"images\":1}},\"tools\":[{\"type\":\"image_generation\",\"model\":\"gpt-image-1\",\"background\":\"auto\",\"output_format\":\"png\",\"quality\":\"high\",\"size\":\"1024x1024\"}],\"output\":[{\"type\":\"image_generation_call\",\"result\":\"ZmluYWw=\",\"output_format\":\"png\"}]}}\n\n" +
					"data: [DONE]\n\n",
			)),
		},
	}
	svc.httpUpstream = upstream

	account := &Account{
		ID:       2,
		Name:     "openai-oauth",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "token-123",
			"plan_type":    "plus",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.Stream)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, OpenAIUsage{InputTokens: 46, OutputTokens: 2459, TextInputTokens: 46, ImageOutputTokens: 2459}, result.Usage)
	events := parseOpenAIImagesSSEEvents(rec.Body.String())
	partial, ok := findOpenAIImagesSSEEvent(events, "image_generation.partial_image")
	require.True(t, ok)
	require.Equal(t, "image_generation.partial_image", gjson.Get(partial.Data, "type").String())
	require.Equal(t, int64(1710000001), gjson.Get(partial.Data, "created_at").Int())
	require.Equal(t, "cGFydGlhbA==", gjson.Get(partial.Data, "b64_json").String())
	require.Equal(t, "data:image/png;base64,cGFydGlhbA==", gjson.Get(partial.Data, "url").String())
	require.Equal(t, "gpt-image-1", gjson.Get(partial.Data, "model").String())
	require.Equal(t, "png", gjson.Get(partial.Data, "output_format").String())
	require.Equal(t, "high", gjson.Get(partial.Data, "quality").String())
	require.Equal(t, "1024x1024", gjson.Get(partial.Data, "size").String())
	require.Equal(t, "auto", gjson.Get(partial.Data, "background").String())

	completed, ok := findOpenAIImagesSSEEvent(events, "image_generation.completed")
	require.True(t, ok)
	require.Equal(t, "image_generation.completed", gjson.Get(completed.Data, "type").String())
	require.Equal(t, int64(1710000001), gjson.Get(completed.Data, "created_at").Int())
	require.Equal(t, "ZmluYWw=", gjson.Get(completed.Data, "b64_json").String())
	require.Equal(t, "data:image/png;base64,ZmluYWw=", gjson.Get(completed.Data, "url").String())
	require.Equal(t, "gpt-image-1", gjson.Get(completed.Data, "model").String())
	require.Equal(t, "png", gjson.Get(completed.Data, "output_format").String())
	require.Equal(t, "high", gjson.Get(completed.Data, "quality").String())
	require.Equal(t, "1024x1024", gjson.Get(completed.Data, "size").String())
	require.Equal(t, "auto", gjson.Get(completed.Data, "background").String())
	require.JSONEq(t, `{"input_tokens":46,"output_tokens":2459,"output_tokens_details":{"image_tokens":2459},"images":1}`, gjson.Get(completed.Data, "usage").Raw)
	require.False(t, gjson.Get(completed.Data, "revised_prompt").Exists())
}

func TestOpenAIGatewayServiceForwardImages_APIKeyStreamingDrainsAfterClientDisconnect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat","stream":true}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	c.Writer = &failingOpenAIImageWriter{ResponseWriter: c.Writer, failAfter: 1}

	svc := &OpenAIGatewayService{
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				ImageStreamDataIntervalTimeout: 1,
				ImageStreamKeepaliveInterval:   0,
			},
		},
		httpUpstream: &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type": []string{"text/event-stream"},
					"X-Request-Id": []string{"req_img_stream_disconnect_apikey"},
				},
				Body: io.NopCloser(strings.NewReader(
					"data: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"cGFydGlhbA==\"}\n\n" +
						"data: {\"type\":\"image_generation.completed\",\"usage\":{\"input_tokens\":3,\"output_tokens\":4,\"output_tokens_details\":{\"image_tokens\":2}},\"b64_json\":\"ZmluYWw=\",\"output_format\":\"png\"}\n\n" +
						"data: [DONE]\n\n",
				)),
			},
		},
	}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	account := &Account{
		ID:       8,
		Name:     "openai-apikey",
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key": "test-api-key",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, 3, result.Usage.InputTokens)
	require.Equal(t, 4, result.Usage.OutputTokens)
	require.Equal(t, 2, result.Usage.ImageOutputTokens)
}

func TestOpenAIGatewayServiceForwardImages_OAuthEditsMultipartUsesResponsesAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("model", "gpt-image-1"))
	require.NoError(t, writer.WriteField("prompt", "replace background with aurora"))
	require.NoError(t, writer.WriteField("input_fidelity", "high"))
	require.NoError(t, writer.WriteField("output_format", "webp"))
	require.NoError(t, writer.WriteField("quality", "high"))

	imageHeader := make(textproto.MIMEHeader)
	imageHeader.Set("Content-Disposition", `form-data; name="image"; filename="source.png"`)
	imageHeader.Set("Content-Type", "image/png")
	imagePart, err := writer.CreatePart(imageHeader)
	require.NoError(t, err)
	_, err = imagePart.Write([]byte("png-image-content"))
	require.NoError(t, err)

	maskHeader := make(textproto.MIMEHeader)
	maskHeader.Set("Content-Disposition", `form-data; name="mask"; filename="mask.png"`)
	maskHeader.Set("Content-Type", "image/png")
	maskPart, err := writer.CreatePart(maskHeader)
	require.NoError(t, err)
	_, err = maskPart.Write([]byte("png-mask-content"))
	require.NoError(t, err)

	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body.Bytes()))
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	c.Set("api_key", &APIKey{ID: 100})

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body.Bytes())
	require.NoError(t, err)

	upstream := &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_img_edit_123"},
			},
			Body: io.NopCloser(strings.NewReader(
				"data: {\"type\":\"response.completed\",\"response\":{\"created_at\":1710000002,\"usage\":{\"input_tokens\":13,\"output_tokens\":21,\"output_tokens_details\":{\"image_tokens\":8}},\"tool_usage\":{\"image_gen\":{\"images\":1}},\"output\":[{\"type\":\"image_generation_call\",\"result\":\"ZWRpdGVk\",\"revised_prompt\":\"replace background with aurora\",\"output_format\":\"webp\",\"quality\":\"high\"}]}}\n\n" +
					"data: [DONE]\n\n",
			)),
		},
	}
	svc.httpUpstream = upstream

	account := &Account{
		ID:       3,
		Name:     "openai-oauth",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "token-123",
			"plan_type":    "plus",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body.Bytes(), parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, "gpt-image-1", gjson.GetBytes(upstream.lastBody, "tools.0.model").String())
	require.Equal(t, "edit", gjson.GetBytes(upstream.lastBody, "tools.0.action").String())
	require.False(t, gjson.GetBytes(upstream.lastBody, "tools.0.input_fidelity").Exists())
	require.Equal(t, "webp", gjson.GetBytes(upstream.lastBody, "tools.0.output_format").String())
	require.True(t, strings.HasPrefix(gjson.GetBytes(upstream.lastBody, "input.0.content.1.image_url").String(), "data:image/png;base64,"))
	require.True(t, strings.HasPrefix(gjson.GetBytes(upstream.lastBody, "tools.0.input_image_mask.image_url").String(), "data:image/png;base64,"))
	require.Equal(t, "replace background with aurora", gjson.GetBytes(upstream.lastBody, "input.0.content.0.text").String())
	require.Equal(t, "ZWRpdGVk", gjson.Get(rec.Body.String(), "data.0.b64_json").String())
	require.Equal(t, "replace background with aurora", gjson.Get(rec.Body.String(), "data.0.revised_prompt").String())
}

func TestOpenAIGatewayServiceForwardImages_OAuthEditsStreamingTransformsEvents(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{
		"model":"gpt-image-1",
		"prompt":"replace background with aurora",
		"images":[{"image_url":"https://example.com/source.png"}],
		"mask":{"image_url":"https://example.com/mask.png"},
		"stream":true,
		"response_format":"url"
	}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	upstream := &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
			},
			Body: io.NopCloser(strings.NewReader(
				"data: {\"type\":\"response.created\",\"response\":{\"created_at\":1710000003,\"tools\":[{\"type\":\"image_generation\",\"model\":\"gpt-image-1\",\"background\":\"transparent\",\"output_format\":\"webp\",\"quality\":\"high\",\"size\":\"1024x1024\"}]}}\n\n" +
					"data: {\"type\":\"response.image_generation_call.partial_image\",\"partial_image_b64\":\"cGFydGlhbA==\",\"partial_image_index\":0,\"output_format\":\"webp\",\"background\":\"transparent\"}\n\n" +
					"data: {\"type\":\"response.completed\",\"response\":{\"created_at\":1710000003,\"usage\":{\"input_tokens\":7,\"output_tokens\":10,\"output_tokens_details\":{\"image_tokens\":5}},\"tool_usage\":{\"image_gen\":{\"images\":1}},\"tools\":[{\"type\":\"image_generation\",\"model\":\"gpt-image-1\",\"background\":\"transparent\",\"output_format\":\"webp\",\"quality\":\"high\",\"size\":\"1024x1024\"}],\"output\":[{\"type\":\"image_generation_call\",\"result\":\"ZWRpdGVk\",\"revised_prompt\":\"replace background with aurora\",\"output_format\":\"webp\"}]}}\n\n" +
					"data: [DONE]\n\n",
			)),
		},
	}
	svc.httpUpstream = upstream

	account := &Account{
		ID:       4,
		Name:     "openai-oauth",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "token-123",
			"plan_type":    "plus",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, "edit", gjson.GetBytes(upstream.lastBody, "tools.0.action").String())
	require.Equal(t, "https://example.com/source.png", gjson.GetBytes(upstream.lastBody, "input.0.content.1.image_url").String())
	require.Equal(t, "https://example.com/mask.png", gjson.GetBytes(upstream.lastBody, "tools.0.input_image_mask.image_url").String())
	events := parseOpenAIImagesSSEEvents(rec.Body.String())
	partial, ok := findOpenAIImagesSSEEvent(events, "image_edit.partial_image")
	require.True(t, ok)
	require.Equal(t, "image_edit.partial_image", gjson.Get(partial.Data, "type").String())
	require.Equal(t, int64(1710000003), gjson.Get(partial.Data, "created_at").Int())
	require.Equal(t, "cGFydGlhbA==", gjson.Get(partial.Data, "b64_json").String())
	require.Equal(t, "data:image/webp;base64,cGFydGlhbA==", gjson.Get(partial.Data, "url").String())
	require.Equal(t, "gpt-image-1", gjson.Get(partial.Data, "model").String())
	require.Equal(t, "webp", gjson.Get(partial.Data, "output_format").String())
	require.Equal(t, "high", gjson.Get(partial.Data, "quality").String())
	require.Equal(t, "1024x1024", gjson.Get(partial.Data, "size").String())
	require.Equal(t, "transparent", gjson.Get(partial.Data, "background").String())

	completed, ok := findOpenAIImagesSSEEvent(events, "image_edit.completed")
	require.True(t, ok)
	require.Equal(t, "image_edit.completed", gjson.Get(completed.Data, "type").String())
	require.Equal(t, int64(1710000003), gjson.Get(completed.Data, "created_at").Int())
	require.Equal(t, "ZWRpdGVk", gjson.Get(completed.Data, "b64_json").String())
	require.Equal(t, "data:image/webp;base64,ZWRpdGVk", gjson.Get(completed.Data, "url").String())
	require.Equal(t, "gpt-image-1", gjson.Get(completed.Data, "model").String())
	require.Equal(t, "webp", gjson.Get(completed.Data, "output_format").String())
	require.Equal(t, "high", gjson.Get(completed.Data, "quality").String())
	require.Equal(t, "1024x1024", gjson.Get(completed.Data, "size").String())
	require.Equal(t, "transparent", gjson.Get(completed.Data, "background").String())
	require.JSONEq(t, `{"images":1}`, gjson.Get(completed.Data, "usage").Raw)
	require.False(t, gjson.Get(completed.Data, "revised_prompt").Exists())
}

func TestBuildOpenAIImagesResponsesRequest_PassesThroughNForMultiImageModels(t *testing.T) {
	parsed := &OpenAIImagesRequest{
		Endpoint: openAIImagesGenerationsEndpoint,
		Model:    "gpt-image-2",
		Prompt:   "draw a cat",
		N:        2,
	}

	body, err := buildOpenAIImagesResponsesRequest(parsed, "gpt-image-2", openAIImagesResponsesMainModel)
	require.NoError(t, err)
	require.NotNil(t, body)
	require.Equal(t, int64(2), gjson.GetBytes(body, "tools.0.n").Int())
	require.Equal(t, "gpt-image-2", gjson.GetBytes(body, "tools.0.model").String())
	require.Equal(t, "draw a cat", gjson.GetBytes(body, "input.0.content.0.text").String())
}

func TestBuildOpenAIImagesResponsesRequest_ForcesImageToolChoice(t *testing.T) {
	parsed := &OpenAIImagesRequest{
		Endpoint: openAIImagesGenerationsEndpoint,
		Model:    "gpt-image-2",
		Prompt:   "draw a cat",
	}

	body, err := buildOpenAIImagesResponsesRequest(parsed, "gpt-image-2", openAIImagesResponsesMainModel)
	require.NoError(t, err)
	require.NotNil(t, body)
	require.Equal(t, "image_generation", gjson.GetBytes(body, "tool_choice.type").String())
	require.Equal(t, "image_generation", gjson.GetBytes(body, "tools.0.type").String())
	require.Equal(t, "gpt-image-2", gjson.GetBytes(body, "tools.0.model").String())
}

func TestBuildOpenAIImagesResponsesRequest_DoesNotPassNForDallE3(t *testing.T) {
	parsed := &OpenAIImagesRequest{
		Endpoint: openAIImagesGenerationsEndpoint,
		Model:    "dall-e-3",
		Prompt:   "draw a cat",
		N:        2,
	}

	body, err := buildOpenAIImagesResponsesRequest(parsed, "dall-e-3", "")
	require.NoError(t, err)
	require.NotNil(t, body)
	require.False(t, gjson.GetBytes(body, "tools.0.n").Exists())
	require.Equal(t, "dall-e-3", gjson.GetBytes(body, "tools.0.model").String())
}

func TestBuildOpenAIImagesResponsesRequest_StripsInputFidelity(t *testing.T) {
	parsed := &OpenAIImagesRequest{
		Endpoint:      openAIImagesEditsEndpoint,
		Model:         "gpt-image-2",
		Prompt:        "replace background",
		InputFidelity: "high",
		InputImageURLs: []string{
			"https://example.com/source.png",
		},
	}

	body, err := buildOpenAIImagesResponsesRequest(parsed, "gpt-image-2", openAIImagesResponsesMainModel)
	require.NoError(t, err)
	require.NotNil(t, body)
	require.False(t, gjson.GetBytes(body, "tools.0.input_fidelity").Exists())
	require.Equal(t, "edit", gjson.GetBytes(body, "tools.0.action").String())
}

func TestBuildOpenAIImagesResponsesRequest_RequiresVerbatimUserPrompt(t *testing.T) {
	prompt := "画一个蓝色马克杯，杯身只写“SkelOT”，保持大小写；白色背景，不要增加其他文字。"
	parsed := &OpenAIImagesRequest{
		Endpoint: openAIImagesGenerationsEndpoint,
		Model:    "gpt-image-2",
		Prompt:   prompt,
		N:        1,
	}

	body, err := buildOpenAIImagesResponsesRequest(parsed, "gpt-image-2", openAIImagesResponsesMainModel)
	require.NoError(t, err)
	require.Equal(t, openAIImagesVerbatimPromptInstructions, gjson.GetBytes(body, "instructions").String())
	require.Equal(t, prompt, gjson.GetBytes(body, "input.0.content.0.text").String())
}

func TestCollectOpenAIImagesFromResponsesBody_FallsBackToOutputItemDone(t *testing.T) {
	body := []byte(
		"data: {\"type\":\"response.created\",\"response\":{\"created_at\":1710000004}}\n\n" +
			"data: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"ig_123\",\"type\":\"image_generation_call\",\"result\":\"aGVsbG8=\",\"revised_prompt\":\"draw a cat\",\"output_format\":\"png\",\"quality\":\"high\"}}\n\n" +
			"data: {\"type\":\"response.completed\",\"response\":{\"created_at\":1710000004,\"tool_usage\":{\"image_gen\":{\"images\":1}},\"output\":[]}}\n\n" +
			"data: [DONE]\n\n",
	)

	results, createdAt, usageRaw, firstMeta, foundFinal, err := collectOpenAIImagesFromResponsesBody(body)
	require.NoError(t, err)
	require.True(t, foundFinal)
	require.Equal(t, int64(1710000004), createdAt)
	require.Len(t, results, 1)
	require.Equal(t, "aGVsbG8=", results[0].Result)
	require.Equal(t, "draw a cat", results[0].RevisedPrompt)
	require.Equal(t, "png", firstMeta.OutputFormat)
	require.JSONEq(t, `{"images":1}`, string(usageRaw))
}

func TestCollectOpenAIImagesFromResponsesBody_MultilineSSE(t *testing.T) {
	body := []byte(
		"data: {\"type\":\"response.completed\",\n" +
			"data: \"response\":{\"created_at\":1710000010,\"usage\":{\"input_tokens\":5,\"output_tokens\":9,\"output_tokens_details\":{\"image_tokens\":4}},\"tool_usage\":{\"image_gen\":{\"images\":1}},\"output\":[{\"type\":\"image_generation_call\",\"result\":\"ZmluYWw=\",\"output_format\":\"png\"}]}}\n\n" +
			"data: [DONE]\n\n",
	)

	results, createdAt, usageRaw, firstMeta, foundFinal, err := collectOpenAIImagesFromResponsesBody(body)
	require.NoError(t, err)
	require.True(t, foundFinal)
	require.Equal(t, int64(1710000010), createdAt)
	require.Len(t, results, 1)
	require.Equal(t, "ZmluYWw=", results[0].Result)
	require.Equal(t, "png", firstMeta.OutputFormat)
	require.JSONEq(t, `{"images":1}`, string(usageRaw))
}

func TestOpenAIGatewayServiceForwardImages_OAuthStreamingHandlesOutputItemDoneFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-1","prompt":"draw a cat","stream":true,"response_format":"url"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	upstream := &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_img_stream_output_item_done"},
			},
			Body: io.NopCloser(strings.NewReader(
				"data: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"ig_123\",\"type\":\"image_generation_call\",\"result\":\"ZmluYWw=\",\"revised_prompt\":\"draw a cat\",\"output_format\":\"png\"}}\n\n" +
					"data: {\"type\":\"response.completed\",\"response\":{\"created_at\":1710000005,\"usage\":{\"input_tokens\":5,\"output_tokens\":9,\"output_tokens_details\":{\"image_tokens\":4}},\"tool_usage\":{\"image_gen\":{\"images\":1}},\"output\":[]}}\n\n" +
					"data: [DONE]\n\n",
			)),
		},
	}
	svc.httpUpstream = upstream

	account := &Account{
		ID:       5,
		Name:     "openai-oauth",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "token-123",
			"plan_type":    "plus",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.Stream)
	require.Equal(t, 1, result.ImageCount)
	events := parseOpenAIImagesSSEEvents(rec.Body.String())
	completed, ok := findOpenAIImagesSSEEvent(events, "image_generation.completed")
	require.True(t, ok)
	require.Equal(t, "image_generation.completed", gjson.Get(completed.Data, "type").String())
	require.Equal(t, int64(1710000005), gjson.Get(completed.Data, "created_at").Int())
	require.Equal(t, "ZmluYWw=", gjson.Get(completed.Data, "b64_json").String())
	require.Equal(t, "data:image/png;base64,ZmluYWw=", gjson.Get(completed.Data, "url").String())
	require.Equal(t, "gpt-image-1", gjson.Get(completed.Data, "model").String())
	require.JSONEq(t, `{"images":1}`, gjson.Get(completed.Data, "usage").Raw)
	require.NotContains(t, rec.Body.String(), "event: error")
}

func TestOpenAIGatewayServiceForwardImages_OAuthStreamingHandlesMultilineSSE(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-1","prompt":"draw a cat","stream":true,"response_format":"b64_json"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	svc.httpUpstream = &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_img_stream_multiline_oauth"},
			},
			Body: io.NopCloser(strings.NewReader(
				"data: {\"type\":\"response.completed\",\n" +
					"data: \"response\":{\"created_at\":1710000011,\"usage\":{\"input_tokens\":6,\"output_tokens\":10,\"output_tokens_details\":{\"image_tokens\":5}},\"tool_usage\":{\"image_gen\":{\"images\":1}},\"output\":[{\"type\":\"image_generation_call\",\"result\":\"TXVsdGlsaW5l\",\"output_format\":\"png\"}]}}\n\n" +
					"data: [DONE]\n\n",
			)),
		},
	}

	account := &Account{
		ID:       11,
		Name:     "openai-oauth",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "token-123",
			"plan_type":    "plus",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.Stream)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, 6, result.Usage.InputTokens)
	require.Equal(t, 10, result.Usage.OutputTokens)
	require.Equal(t, 5, result.Usage.ImageOutputTokens)
	events := parseOpenAIImageTestSSEEvents(rec.Body.String())
	completed, ok := findOpenAIImageTestSSEEvent(events, "image_generation.completed")
	require.True(t, ok)
	require.Equal(t, "TXVsdGlsaW5l", gjson.Get(completed.Data, "b64_json").String())
	require.JSONEq(t, `{"images":1}`, gjson.Get(completed.Data, "usage").Raw)
	require.NotContains(t, rec.Body.String(), "event: error")
}

func TestOpenAIGatewayServiceForwardImages_OAuthStreamingDrainsAfterClientDisconnect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-image-1","prompt":"draw a cat","stream":true,"response_format":"url"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	c.Writer = &failingOpenAIImageWriter{ResponseWriter: c.Writer, failAfter: 1}

	svc := &OpenAIGatewayService{
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				ImageStreamDataIntervalTimeout: 1,
				ImageStreamKeepaliveInterval:   0,
			},
		},
	}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	upstream := &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_img_stream_disconnect_oauth"},
			},
			Body: io.NopCloser(strings.NewReader(
				"data: {\"type\":\"response.image_generation_call.partial_image\",\"partial_image_b64\":\"cGFydGlhbA==\",\"partial_image_index\":0,\"output_format\":\"png\"}\n\n" +
					"data: {\"type\":\"response.completed\",\"response\":{\"created_at\":1710000009,\"usage\":{\"input_tokens\":5,\"output_tokens\":9,\"output_tokens_details\":{\"image_tokens\":4}},\"tool_usage\":{\"image_gen\":{\"images\":1}},\"output\":[{\"type\":\"image_generation_call\",\"result\":\"ZmluYWw=\",\"output_format\":\"png\"}]}}\n\n" +
					"data: [DONE]\n\n",
			)),
		},
	}
	svc.httpUpstream = upstream

	account := &Account{
		ID:       9,
		Name:     "openai-oauth",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "token-123",
			"plan_type":    "plus",
		},
	}

	result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.Stream)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, 5, result.Usage.InputTokens)
	require.Equal(t, 9, result.Usage.OutputTokens)
	require.Equal(t, 4, result.Usage.ImageOutputTokens)
}

func TestMergeOpenAIUsage_AllowsExplicitZeroBreakdownOverride(t *testing.T) {
	usage := OpenAIUsage{InputTokens: 5, OutputTokens: 5, TextInputTokens: 5, TextOutputTokens: 5}

	mergeOpenAIUsage(&usage, []byte(`{"usage":{"output_tokens":10,"output_tokens_details":{"text_tokens":0,"image_tokens":10}}}`))

	require.Equal(t, 5, usage.InputTokens)
	require.Equal(t, 10, usage.OutputTokens)
	require.Equal(t, 5, usage.TextInputTokens)
	require.Equal(t, 0, usage.TextOutputTokens)
	require.Equal(t, 10, usage.ImageOutputTokens)
}
