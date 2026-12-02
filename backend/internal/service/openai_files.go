package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
)

const (
	openAIFilesURL                              = "https://api.openai.com/v1/files"
	openAIFileUploadMaxPartSize                 = 512 << 20
	openAIFileUploadMaxTextPartSize             = 1 << 20
	openAIFileUploadUpstreamErrorBodyLimitBytes = 64 << 10
)

type OpenAIFileUploadRequest struct {
	FileName    string
	ContentType string
	Data        []byte
	Purpose     string
}

type OpenAIFileObjectResponse struct {
	ID        string `json:"id"`
	Object    string `json:"object"`
	Bytes     int64  `json:"bytes"`
	CreatedAt int64  `json:"created_at"`
	Filename  string `json:"filename"`
	Purpose   string `json:"purpose"`
}

func ParseOpenAIFileUploadRequest(body []byte, contentType string) (*OpenAIFileUploadRequest, error) {
	if len(body) == 0 {
		return nil, fmt.Errorf("request body is empty")
	}
	mediaType, params, err := mime.ParseMediaType(strings.TrimSpace(contentType))
	if err != nil {
		return nil, fmt.Errorf("invalid multipart content-type: %w", err)
	}
	if !strings.EqualFold(mediaType, "multipart/form-data") {
		return nil, fmt.Errorf("content-type must be multipart/form-data")
	}
	boundary := strings.TrimSpace(params["boundary"])
	if boundary == "" {
		return nil, fmt.Errorf("multipart boundary is required")
	}

	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	req := &OpenAIFileUploadRequest{}
	seenFile := false
	seenPurpose := false
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read multipart body: %w", err)
		}
		name := strings.TrimSpace(part.FormName())
		fileName := strings.TrimSpace(part.FileName())
		if name == "" {
			_ = part.Close()
			continue
		}
		if name == "file" && fileName != "" {
			if seenFile {
				_ = part.Close()
				return nil, fmt.Errorf("duplicate file multipart field is not allowed")
			}
			seenFile = true
			data, readErr := readOpenAIFileUploadMultipartFilePart(name, part)
			req.FileName = fileName
			req.ContentType = strings.TrimSpace(part.Header.Get("Content-Type"))
			req.Data = data
			_ = part.Close()
			if readErr != nil {
				return nil, readErr
			}
			continue
		}
		if name == "purpose" && fileName == "" {
			if seenPurpose {
				_ = part.Close()
				return nil, fmt.Errorf("duplicate purpose multipart field is not allowed")
			}
			seenPurpose = true
			data, readErr := readOpenAIFileUploadMultipartTextPart(name, part)
			_ = part.Close()
			if readErr != nil {
				return nil, readErr
			}
			req.Purpose = strings.TrimSpace(string(data))
			continue
		}
		_ = part.Close()
	}
	if strings.TrimSpace(req.FileName) == "" || len(req.Data) == 0 {
		return nil, fmt.Errorf("file is required")
	}
	if strings.TrimSpace(req.Purpose) == "" {
		return nil, fmt.Errorf("purpose is required")
	}
	if strings.TrimSpace(req.ContentType) == "" {
		req.ContentType = "application/octet-stream"
	}
	return req, nil
}

func readOpenAIFileUploadMultipartFilePart(name string, part *multipart.Part) ([]byte, error) {
	// Files uploads use OpenAI's 512MB single-file limit and are still bounded by
	// the gateway request body limit before this in-memory parser is reached.
	return readOpenAIFileUploadMultipartPartWithLimit(name, part, openAIFileUploadMaxPartSize, "512MB")
}

func readOpenAIFileUploadMultipartTextPart(name string, part *multipart.Part) ([]byte, error) {
	return readOpenAIFileUploadMultipartPartWithLimit(name, part, openAIFileUploadMaxTextPartSize, "1MB")
}

func readOpenAIFileUploadMultipartPartWithLimit(name string, part *multipart.Part, limit int, limitLabel string) ([]byte, error) {
	if part == nil {
		return nil, fmt.Errorf("multipart field %s is missing", strings.TrimSpace(name))
	}
	data, err := io.ReadAll(io.LimitReader(part, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("read multipart field %s: %w", strings.TrimSpace(name), err)
	}
	if len(data) > limit {
		return nil, fmt.Errorf("multipart field %s exceeds %s limit", strings.TrimSpace(name), strings.TrimSpace(limitLabel))
	}
	return data, nil
}

func (s *OpenAIGatewayService) SelectAccountForOpenAIFileUpload(ctx context.Context, groupID *int64) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	return s.SelectAccountForOpenAIFileUploadWithExclusions(ctx, groupID, nil)
}

func (s *OpenAIGatewayService) SelectAccountForOpenAIFileUploadWithExclusions(ctx context.Context, groupID *int64, excludedIDs map[int64]struct{}) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	scheduler := s.getOpenAIAccountScheduler(ctx)
	fallbackScheduler := scheduler == nil
	if fallbackScheduler {
		scheduler = newDefaultOpenAIAccountScheduler(s, s.openaiAccountStats)
	}
	selection, decision, err := scheduler.Select(ctx, OpenAIAccountScheduleRequest{
		GroupID:                  groupID,
		RequiredTransport:        OpenAIUpstreamTransportHTTPSSE,
		RequiredCapability:       OpenAIEndpointCapabilityFiles,
		RequiredAccountPlatform:  PlatformOpenAI,
		SkipGroupMembershipCheck: s.shouldSkipOpenAIScheduleGroupMembershipCheck(),
		ExcludedIDs:              excludedIDs,
	})
	if fallbackScheduler && err != nil && errors.Is(err, ErrNoAvailableAccounts) {
		err = normalizeOpenAIFallbackNoAvailableError(err)
	}
	return selection, decision, withOpenAIAccountSelectionDecision(err, decision)
}

func (s *OpenAIGatewayService) ForwardOpenAIFileUpload(ctx context.Context, account *Account, req *OpenAIFileUploadRequest) (*OpenAIFileObjectResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if account == nil {
		return nil, fmt.Errorf("account is required")
	}
	if req == nil {
		return nil, fmt.Errorf("file upload request is required")
	}
	if strings.TrimSpace(req.FileName) == "" || len(req.Data) == 0 {
		return nil, fmt.Errorf("file is required")
	}
	if strings.TrimSpace(req.Purpose) == "" {
		return nil, fmt.Errorf("purpose is required")
	}
	token, _, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, err
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("purpose", strings.TrimSpace(req.Purpose)); err != nil {
		return nil, fmt.Errorf("write purpose field: %w", err)
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, escapeMultipartQuote(req.FileName)))
	if ct := strings.TrimSpace(req.ContentType); ct != "" {
		h.Set("Content-Type", ct)
	} else {
		h.Set("Content-Type", "application/octet-stream")
	}
	part, err := writer.CreatePart(h)
	if err != nil {
		return nil, fmt.Errorf("create file field: %w", err)
	}
	if _, err := part.Write(req.Data); err != nil {
		return nil, fmt.Errorf("write file field: %w", err)
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("close multipart body: %w", err)
	}

	targetURL := openAIFilesURL
	baseURL := account.GetOpenAIBaseURL()
	if baseURL != "" {
		validatedURL, err := s.validateUpstreamBaseURL(baseURL)
		if err != nil {
			return nil, fmt.Errorf("invalid base_url: %w", err)
		}
		targetURL = buildOpenAIEndpointURL(validatedURL, "/v1/files")
	}

	upstreamCtx, releaseUpstreamCtx := detachUpstreamContext(ctx)
	upstreamReq, err := http.NewRequestWithContext(upstreamCtx, http.MethodPost, targetURL, bytes.NewReader(body.Bytes()))
	releaseUpstreamCtx()
	if err != nil {
		return nil, fmt.Errorf("build upstream request: %w", err)
	}
	upstreamReq = upstreamReq.WithContext(WithHTTPUpstreamProfile(upstreamReq.Context(), HTTPUpstreamProfileOpenAI))
	upstreamReq.Header.Set("Authorization", "Bearer "+token)
	upstreamReq.Header.Set("Accept", "application/json")
	upstreamReq.Header.Set("Content-Type", writer.FormDataContentType())
	if customUA := account.GetOpenAIUserAgent(); customUA != "" {
		upstreamReq.Header.Set("User-Agent", customUA)
	}

	proxyURL := ""
	if account.Proxy != nil {
		proxyURL, err = s.resolveOpenAIRequestProxyURL(ctx, account, upstreamReq)
		if err != nil {
			return nil, fmt.Errorf("resolve proxy: %w", err)
		}
	}
	if s == nil || s.httpUpstream == nil {
		return nil, fmt.Errorf("http upstream is not configured")
	}
	resp, err := s.doOpenAIImageResponsesUpstream(upstreamReq, proxyURL, account)
	if err != nil {
		return nil, fmt.Errorf("upstream request failed: %w", err)
	}
	if resp == nil {
		return nil, fmt.Errorf("upstream returned no response")
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := readOpenAIFileUploadUpstreamResponseBody(resp)
	if err != nil {
		return nil, fmt.Errorf("read upstream response: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		message := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
		if message == "" {
			message = fmt.Sprintf("upstream returned status %d", resp.StatusCode)
		}
		return nil, &OpenAIFileUploadUpstreamError{
			StatusCode:   resp.StatusCode,
			Header:       resp.Header.Clone(),
			ResponseBody: append([]byte(nil), respBody...),
			Message:      sanitizeUpstreamErrorMessage(message),
		}
	}
	var out OpenAIFileObjectResponse
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, fmt.Errorf("parse upstream response: %w", err)
	}
	return &out, nil
}

type OpenAIFileUploadUpstreamError struct {
	StatusCode   int
	Header       http.Header
	ResponseBody []byte
	Message      string
}

func (e *OpenAIFileUploadUpstreamError) Error() string {
	if e == nil {
		return "upstream files upload failed"
	}
	return e.Message
}

func readOpenAIFileUploadUpstreamResponseBody(resp *http.Response) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, nil
	}
	limit := int64(openAIFileUploadUpstreamErrorBodyLimitBytes)
	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		return io.ReadAll(resp.Body)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

func escapeMultipartQuote(s string) string {
	replacer := strings.NewReplacer("\\", "\\\\", "\"", "\\\"")
	return replacer.Replace(s)
}
