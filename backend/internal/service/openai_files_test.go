package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestParseOpenAIFileUploadRequest_MultipartSuccess(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("purpose", "assistants"))
	part, err := writer.CreateFormFile("file", "knowledge.txt")
	require.NoError(t, err)
	_, err = part.Write([]byte("hello files"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	req, err := ParseOpenAIFileUploadRequest(body.Bytes(), writer.FormDataContentType())

	require.NoError(t, err)
	require.NotNil(t, req)
	require.Equal(t, "knowledge.txt", req.FileName)
	require.Equal(t, "application/octet-stream", req.ContentType)
	require.Equal(t, []byte("hello files"), req.Data)
	require.Equal(t, "assistants", req.Purpose)
}

func TestParseOpenAIFileUploadRequest_AcceptsFileLargerThanImagePartLimit(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("purpose", "assistants"))
	part, err := writer.CreateFormFile("file", "large.jsonl")
	require.NoError(t, err)
	_, err = io.Copy(part, io.LimitReader(zeroReader{}, int64(openAIImageMaxUploadPartSize+1)))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	req, err := ParseOpenAIFileUploadRequest(body.Bytes(), writer.FormDataContentType())

	require.NoError(t, err)
	require.NotNil(t, req)
	require.Equal(t, "large.jsonl", req.FileName)
	require.Len(t, req.Data, openAIImageMaxUploadPartSize+1)
	require.Equal(t, "assistants", req.Purpose)
}

func TestReadOpenAIFileUploadMultipartPartWithLimitRejectsLimitPlusOne(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormField("file")
	require.NoError(t, err)
	_, err = part.Write([]byte("12345"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	reader := multipart.NewReader(bytes.NewReader(body.Bytes()), writer.Boundary())
	readPart, err := reader.NextPart()
	require.NoError(t, err)

	data, err := readOpenAIFileUploadMultipartPartWithLimit("file", readPart, 4, "4B")

	require.Nil(t, data)
	require.Error(t, err)
	require.ErrorContains(t, err, "exceeds 4B limit")
}

func TestParseOpenAIFileUploadRequest_RejectsDuplicateFileParts(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("purpose", "assistants"))
	first, err := writer.CreateFormFile("file", "first.txt")
	require.NoError(t, err)
	_, err = first.Write([]byte("first"))
	require.NoError(t, err)
	second, err := writer.CreateFormFile("file", "second.txt")
	require.NoError(t, err)
	_, err = second.Write([]byte("second"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	req, err := ParseOpenAIFileUploadRequest(body.Bytes(), writer.FormDataContentType())

	require.Nil(t, req)
	require.Error(t, err)
	require.ErrorContains(t, err, "duplicate")
	require.ErrorContains(t, err, "file")
}

func TestParseOpenAIFileUploadRequest_RejectsDuplicatePurposeParts(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("purpose", "assistants"))
	require.NoError(t, writer.WriteField("purpose", "batch"))
	part, err := writer.CreateFormFile("file", "knowledge.txt")
	require.NoError(t, err)
	_, err = part.Write([]byte("hello files"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	req, err := ParseOpenAIFileUploadRequest(body.Bytes(), writer.FormDataContentType())

	require.Nil(t, req)
	require.Error(t, err)
	require.Regexp(t, `(?i)(duplicate|multiple).*purpose|purpose.*(duplicate|multiple)`, err.Error())
}

func TestParseOpenAIFileUploadRequest_Errors(t *testing.T) {
	t.Run("non multipart", func(t *testing.T) {
		_, err := ParseOpenAIFileUploadRequest([]byte(`{"purpose":"assistants"}`), "application/json")
		require.Error(t, err)
	})

	t.Run("missing file", func(t *testing.T) {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		require.NoError(t, writer.WriteField("purpose", "assistants"))
		require.NoError(t, writer.Close())

		_, err := ParseOpenAIFileUploadRequest(body.Bytes(), writer.FormDataContentType())
		require.ErrorContains(t, err, "file")
	})

	t.Run("missing purpose", func(t *testing.T) {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, err := writer.CreateFormFile("file", "knowledge.txt")
		require.NoError(t, err)
		_, err = part.Write([]byte("hello files"))
		require.NoError(t, err)
		require.NoError(t, writer.Close())

		_, err = ParseOpenAIFileUploadRequest(body.Bytes(), writer.FormDataContentType())
		require.ErrorContains(t, err, "purpose")
	})
}

func TestSelectAccountForOpenAIFileUpload_UsesStandardOpenAIScheduleRequest(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	groupID := int64(93004)
	scheduler := &openAIFileUploadSchedulerRecorder{
		selection: &AccountSelectionResult{Account: &Account{ID: 930041, Platform: PlatformOpenAI}},
	}
	svc := &OpenAIGatewayService{
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: openAIWebBackendSettingRepoStub{}}},
		openaiScheduler:  scheduler,
	}

	selection, _, err := svc.SelectAccountForOpenAIFileUpload(context.Background(), &groupID)

	require.NoError(t, err)
	require.NotNil(t, selection)
	reqs := scheduler.Requests()
	require.Len(t, reqs, 1)
	require.Equal(t, &groupID, reqs[0].GroupID)
	require.Equal(t, OpenAIUpstreamTransportHTTPSSE, reqs[0].RequiredTransport)
	require.Equal(t, OpenAIEndpointCapabilityFiles, reqs[0].RequiredCapability)
	require.Equal(t, PlatformOpenAI, reqs[0].RequiredAccountPlatform)
	require.False(t, reqs[0].RequireOpenAIWebBackendEnabled)
	require.False(t, reqs[0].RequireOpenAIWebFileUploadAvailable)
}

func TestSelectAccountForOpenAIFileUpload_DefaultSchedulerPreservesTypedNoAvailableChain(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	ctx := context.Background()
	groupID := int64(93006)
	fireFly := Account{
		ID:          930061,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
	}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{fireFly}},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountForOpenAIFileUpload(ctx, &groupID)

	require.Nil(t, selection)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	var selectionErr *OpenAIAccountSelectionError
	require.ErrorAs(t, err, &selectionErr)
	require.Equal(t, decision.FailureReason, selectionErr.Reason)
	require.Equal(t, decision.FailureDetail, selectionErr.Detail)
}

func TestOpenAIEndpointCapabilityFilesRejectsFireFlyAndPreservesRegularOpenAIAccounts(t *testing.T) {
	fireFly := &Account{Platform: PlatformOpenAI, Type: AccountTypeFireFly}
	apiKey := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	oauth := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}

	require.False(t, fireFly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityFiles))
	require.False(t, fireFly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
	require.False(t, fireFly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponses))
	require.False(t, fireFly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesCompact))
	require.False(t, fireFly.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesWebSocket))
	require.True(t, apiKey.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityFiles))
	require.True(t, oauth.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityFiles))
}

func TestOpenAIFileUploadDefaultSchedulerSkipsFireFly(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	ctx := context.Background()
	groupID := int64(93006)
	fireFly := Account{
		ID:          930061,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    100,
		GroupIDs:    []int64{groupID},
	}
	apiKey := Account{
		ID:          930062,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-test"},
	}
	svc := &OpenAIGatewayService{
		accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{fireFly, apiKey}},
		cfg:         &config.Config{},
	}

	selection, _, err := svc.SelectAccountForOpenAIFileUpload(ctx, &groupID)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, apiKey.ID, selection.Account.ID)
}

func TestOpenAIFileUploadDefaultSchedulerSelectsAPIKeyWhenWebFileUploadExhausted(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	ctx := context.Background()
	groupID := int64(93005)
	apiKey := Account{
		ID:          930051,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-test"},
	}
	exhaustedWeb := Account{
		ID:          930052,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    10,
		GroupIDs:    []int64{groupID},
		Extra: map[string]any{
			"chatgpt_limits_file_upload_remaining": 0.0,
			"chatgpt_limits_file_upload_reset_at":  "2099-01-01T00:00:00Z",
		},
	}
	svc := &OpenAIGatewayService{
		accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{apiKey, exhaustedWeb}},
		cfg:         &config.Config{},
	}

	selection, _, err := svc.SelectAccountForOpenAIFileUpload(ctx, &groupID)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, apiKey.ID, selection.Account.ID)
}

func TestForwardOpenAIFileUpload_UpstreamErrorPreservesStatusHeadersBodyAndMessage(t *testing.T) {
	upstreamBody := `{"error":{"message":"rate limited","type":"rate_limit_error","code":"rate_limit"}}`
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header: http.Header{
			"Content-Type": []string{"application/json"},
			"Retry-After":  []string{"7"},
		},
		Body: io.NopCloser(strings.NewReader(upstreamBody)),
	}}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
	account := &Account{
		ID:       43,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key": "sk-test",
		},
	}

	resp, err := svc.ForwardOpenAIFileUpload(context.Background(), account, &OpenAIFileUploadRequest{
		FileName:    "knowledge.txt",
		ContentType: "text/plain",
		Data:        []byte("hello files"),
		Purpose:     "assistants",
	})

	require.Nil(t, resp)
	var upstreamErr *OpenAIFileUploadUpstreamError
	require.ErrorAs(t, err, &upstreamErr)
	require.Equal(t, http.StatusTooManyRequests, upstreamErr.StatusCode)
	errValue := reflect.ValueOf(upstreamErr).Elem()
	headerField := errValue.FieldByName("Header")
	require.True(t, headerField.IsValid(), "OpenAIFileUploadUpstreamError must preserve upstream headers")
	header, ok := headerField.Interface().(http.Header)
	require.True(t, ok, "Header field must be http.Header")
	require.Equal(t, "7", header.Get("Retry-After"))
	bodyField := errValue.FieldByName("ResponseBody")
	require.True(t, bodyField.IsValid(), "OpenAIFileUploadUpstreamError must preserve upstream response body")
	responseBody, ok := bodyField.Interface().([]byte)
	require.True(t, ok, "ResponseBody field must be []byte")
	require.JSONEq(t, upstreamBody, string(responseBody))
	require.Equal(t, "rate limited", upstreamErr.Message)
}

func TestForwardOpenAIFileUpload_UpstreamErrorLimitsLargeResponseBody(t *testing.T) {
	const upstreamErrorBodyLimit = 64 << 10
	largeMessage := strings.Repeat("x", upstreamErrorBodyLimit*2)
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusBadGateway,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"` + largeMessage + `","type":"server_error"}}`)),
	}}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
	account := &Account{
		ID:       44,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key": "sk-test",
		},
	}

	resp, err := svc.ForwardOpenAIFileUpload(context.Background(), account, &OpenAIFileUploadRequest{
		FileName:    "knowledge.txt",
		ContentType: "text/plain",
		Data:        []byte("hello files"),
		Purpose:     "assistants",
	})

	require.Nil(t, resp)
	var upstreamErr *OpenAIFileUploadUpstreamError
	require.ErrorAs(t, err, &upstreamErr)
	require.LessOrEqual(t, len(upstreamErr.ResponseBody), upstreamErrorBodyLimit)
}

func TestForwardOpenAIFileUpload_ForwardsMultipartToStandardV1Files(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"application/json"},
		},
		Body: io.NopCloser(strings.NewReader(`{"id":"file-abc","object":"file","bytes":11,"created_at":1710000000,"filename":"knowledge.txt","purpose":"assistants"}`)),
	}}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
	account := &Account{
		ID:       42,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "sk-test",
			"base_url": "https://upstream.example/v1",
		},
	}

	resp, err := svc.ForwardOpenAIFileUpload(context.Background(), account, &OpenAIFileUploadRequest{
		FileName:    "knowledge.txt",
		ContentType: "text/plain",
		Data:        []byte("hello files"),
		Purpose:     "assistants",
	})

	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Equal(t, "file-abc", resp.ID)
	require.Equal(t, "file", resp.Object)
	require.Equal(t, int64(11), resp.Bytes)
	require.Equal(t, int64(1710000000), resp.CreatedAt)
	require.Equal(t, "knowledge.txt", resp.Filename)
	require.Equal(t, "assistants", resp.Purpose)
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, http.MethodPost, upstream.lastReq.Method)
	require.Equal(t, "https://upstream.example/v1/files", upstream.lastReq.URL.String())
	require.Equal(t, "Bearer sk-test", upstream.lastReq.Header.Get("Authorization"))
	require.Contains(t, upstream.lastReq.Header.Get("Content-Type"), "multipart/form-data")

	reader := multipart.NewReader(bytes.NewReader(upstream.lastBody), strings.TrimPrefix(strings.Split(upstream.lastReq.Header.Get("Content-Type"), "boundary=")[1], "\""))
	form, err := reader.ReadForm(20 << 20)
	require.NoError(t, err)
	require.Equal(t, []string{"assistants"}, form.Value["purpose"])
	require.Len(t, form.File["file"], 1)
	require.Equal(t, "knowledge.txt", form.File["file"][0].Filename)
	fh, err := form.File["file"][0].Open()
	require.NoError(t, err)
	defer fh.Close()
	fileBytes, err := io.ReadAll(fh)
	require.NoError(t, err)
	require.Equal(t, []byte("hello files"), fileBytes)
}

type openAIFileUploadSchedulerRecorder struct {
	mu        sync.Mutex
	requests  []OpenAIAccountScheduleRequest
	selection *AccountSelectionResult
	decision  OpenAIAccountScheduleDecision
	err       error
}

func (s *openAIFileUploadSchedulerRecorder) Select(ctx context.Context, req OpenAIAccountScheduleRequest) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	s.mu.Unlock()
	if s.err != nil {
		return nil, s.decision, s.err
	}
	if s.selection == nil {
		return nil, s.decision, errors.New("missing selection")
	}
	return s.selection, s.decision, nil
}

func (s *openAIFileUploadSchedulerRecorder) Requests() []OpenAIAccountScheduleRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]OpenAIAccountScheduleRequest, len(s.requests))
	copy(out, s.requests)
	return out
}

func (s *openAIFileUploadSchedulerRecorder) ReportResult(accountID int64, success bool, firstTokenMs *int) {
}
func (s *openAIFileUploadSchedulerRecorder) ReportSwitch() {}
func (s *openAIFileUploadSchedulerRecorder) SnapshotMetrics() OpenAIAccountSchedulerMetricsSnapshot {
	return OpenAIAccountSchedulerMetricsSnapshot{}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}
