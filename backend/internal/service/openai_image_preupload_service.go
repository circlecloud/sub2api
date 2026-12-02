package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	openAIImagePreuploadTTL = 24 * time.Hour

	OpenAIImagePreuploadObject      = "image.preupload"
	OpenAIImagePreuploadImageObject = "image.preupload.image"
)

type OpenAIImagePreuploadRequest struct {
	Model   string
	Uploads []OpenAIImagesUpload
	Files   []OpenAIImagesUpload
}

type OpenAIImagePreuploadResponse struct {
	ID        string                          `json:"id"`
	Object    string                          `json:"object"`
	Model     string                          `json:"model"`
	Status    string                          `json:"status"`
	ExpiresAt int64                           `json:"expires_at"`
	Images    []OpenAIImagePreuploadImageInfo `json:"images"`
}

type OpenAIImagePreuploadImageInfo struct {
	ID        string `json:"id"`
	Object    string `json:"object"`
	URL       string `json:"url"`
	Filename  string `json:"filename"`
	MimeType  string `json:"mime_type"`
	SizeBytes int    `json:"size_bytes"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	ExpiresAt int64  `json:"expires_at"`
}

func (s *OpenAIGatewayService) ParseOpenAIImagePreuploadRequest(ctx context.Context, body []byte, contentType string) (*OpenAIImagePreuploadRequest, error) {
	if len(body) == 0 {
		return nil, fmt.Errorf("request body is empty")
	}

	mediaType, _, mediaErr := mime.ParseMediaType(strings.TrimSpace(contentType))
	var (
		req *OpenAIImagePreuploadRequest
		err error
	)
	if mediaErr == nil && strings.EqualFold(mediaType, "multipart/form-data") {
		req, err = parseOpenAIImagePreuploadMultipartRequest(body, contentType)
	} else {
		req, err = s.parseOpenAIImagePreuploadJSONRequest(ctx, body)
	}
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, fmt.Errorf("preupload request is required")
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = "gpt-image-2"
	}
	if err := validateOpenAIImagesModel(model); err != nil {
		return nil, err
	}
	req.Model = model
	if len(req.Uploads) == 0 && len(req.Files) == 0 {
		return nil, fmt.Errorf("images or files are required")
	}
	req.Uploads = normalizeOpenAIImagePreuploadUploads(req.Uploads)
	req.Files = normalizeOpenAIFilePreuploadUploads(req.Files)
	if err := validateOpenAIImagePreuploadByteLimits(req); err != nil {
		return nil, err
	}
	return req, nil
}

func validateOpenAIImagePreuploadByteLimits(req *OpenAIImagePreuploadRequest) error {
	for _, uploads := range [][]OpenAIImagesUpload{req.Uploads, req.Files} {
		for _, upload := range uploads {
			if err := validateOpenAIReferenceInputDataSize(upload.Data); err != nil {
				return err
			}
		}
	}
	return nil
}

func parseOpenAIImagePreuploadMultipartRequest(body []byte, contentType string) (*OpenAIImagePreuploadRequest, error) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, fmt.Errorf("invalid multipart content-type: %w", err)
	}
	boundary := strings.TrimSpace(params["boundary"])
	if boundary == "" {
		return nil, fmt.Errorf("multipart boundary is required")
	}

	req := &OpenAIImagePreuploadRequest{}
	reader := multipart.NewReader(bytes.NewReader(body), boundary)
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

		if fileName != "" {
			data, readErr := readOpenAIImagesMultipartFilePart(name, part)
			partContentType := strings.TrimSpace(part.Header.Get("Content-Type"))
			_ = part.Close()
			if readErr != nil {
				return nil, readErr
			}
			switch classifyOpenAIImagesMultipartReferenceField(name) {
			case "image":
				req.Uploads = append(req.Uploads, OpenAIImagesUpload{
					FieldName:   name,
					FileName:    fileName,
					ContentType: partContentType,
					Data:        data,
				})
			case "file":
				req.Files = append(req.Files, OpenAIImagesUpload{
					FieldName:   name,
					FileName:    fileName,
					ContentType: partContentType,
					Data:        data,
				})
			}
			continue
		}

		data, readErr := readOpenAIImagesMultipartTextPart(name, part)
		_ = part.Close()
		if readErr != nil {
			return nil, readErr
		}
		value := strings.TrimSpace(string(data))
		switch name {
		case "model":
			req.Model = value
		}
	}
	return req, nil
}

func (s *OpenAIGatewayService) parseOpenAIImagePreuploadJSONRequest(ctx context.Context, body []byte) (*OpenAIImagePreuploadRequest, error) {
	var raw struct {
		Model  string `json:"model"`
		Images []struct {
			ImageURL string `json:"image_url"`
			Filename string `json:"filename"`
		} `json:"images"`
		Files []struct {
			FileURL  string `json:"file_url"`
			Content  string `json:"content"`
			Filename string `json:"filename"`
		} `json:"files"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("failed to parse request body: %w", err)
	}
	if len(raw.Images) == 0 && len(raw.Files) == 0 {
		return &OpenAIImagePreuploadRequest{Model: strings.TrimSpace(raw.Model)}, nil
	}

	req := &OpenAIImagePreuploadRequest{Model: strings.TrimSpace(raw.Model)}
	for i, image := range raw.Images {
		imageURL := strings.TrimSpace(image.ImageURL)
		if imageURL == "" {
			return nil, fmt.Errorf("images[%d].image_url is required", i)
		}
		upload, err := s.decodeOpenAIReferenceInput(ctx, openAIReferenceInput{FieldName: "image", Value: imageURL}, i)
		if err != nil {
			return nil, err
		}
		if filename := strings.TrimSpace(image.Filename); filename != "" {
			upload.FileName = filename
		}
		req.Uploads = append(req.Uploads, upload)
	}
	for i, file := range raw.Files {
		fileURL := strings.TrimSpace(file.FileURL)
		content := strings.TrimSpace(file.Content)
		if fileURL == "" && content == "" {
			return nil, fmt.Errorf("files[%d].file_url or files[%d].content is required", i, i)
		}
		var upload OpenAIImagesUpload
		if fileURL != "" {
			var err error
			upload, err = s.decodeOpenAIFileInput(ctx, fileURL, i)
			if err != nil {
				return nil, err
			}
		} else {
			data, err := base64.StdEncoding.DecodeString(content)
			if err != nil {
				return nil, fmt.Errorf("files[%d].content: decode base64: %w", i, err)
			}
			if err := validateOpenAIReferenceTextInputSize(len(data)); err != nil {
				return nil, fmt.Errorf("files[%d].content: %w", i, err)
			}
			upload = OpenAIImagesUpload{
				FieldName:   "file",
				FileName:    "file.txt",
				ContentType: "text/plain; charset=utf-8",
				Data:        data,
			}
		}
		if filename := strings.TrimSpace(file.Filename); filename != "" {
			upload.FileName = filename
		}
		upload.FieldName = "file"
		req.Files = append(req.Files, upload)
	}
	return req, nil
}

func normalizeOpenAIImagePreuploadUploads(uploads []OpenAIImagesUpload) []OpenAIImagesUpload {
	out := make([]OpenAIImagesUpload, 0, len(uploads))
	for i, upload := range uploads {
		normalized := normalizeOpenAIImageBackendUploadMetadata(upload)
		if strings.TrimSpace(normalized.FieldName) == "" {
			normalized.FieldName = "image"
		}
		if strings.TrimSpace(normalized.FileName) == "" {
			normalized.FileName = fmt.Sprintf("image_%d.png", i+1)
		}
		if strings.TrimSpace(normalized.ContentType) == "" {
			normalized.ContentType = "application/octet-stream"
		}
		out = append(out, normalized)
	}
	return out
}

func normalizeOpenAIFilePreuploadUploads(uploads []OpenAIImagesUpload) []OpenAIImagesUpload {
	if len(uploads) == 0 {
		return nil
	}
	out := make([]OpenAIImagesUpload, 0, len(uploads))
	for i, upload := range uploads {
		if strings.TrimSpace(upload.FieldName) == "" {
			upload.FieldName = "file"
		}
		if strings.TrimSpace(upload.FileName) == "" {
			upload.FileName = fmt.Sprintf("file_%d.txt", i+1)
		}
		if strings.TrimSpace(upload.ContentType) == "" {
			upload.ContentType = "text/plain; charset=utf-8"
		}
		out = append(out, upload)
	}
	return out
}

func (s *OpenAIGatewayService) decodeOpenAIFileInput(ctx context.Context, rawURL string, index int) (OpenAIImagesUpload, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return OpenAIImagesUpload{}, fmt.Errorf("decode file input %d: url is empty", index+1)
	}
	if !isHTTPURL(trimmed) {
		return OpenAIImagesUpload{}, fmt.Errorf("decode file input %d: unsupported url scheme", index+1)
	}
	data, contentType, err := s.downloadOpenAIFileInput(ctx, trimmed)
	if err != nil {
		return OpenAIImagesUpload{}, fmt.Errorf("decode file input %d: %w", index+1, err)
	}
	return OpenAIImagesUpload{
		FieldName:   "file",
		FileName:    buildOpenAIFileInputFileName(trimmed, contentType, index),
		ContentType: contentType,
		Data:        data,
	}, nil
}

func (s *OpenAIGatewayService) downloadOpenAIFileInput(ctx context.Context, rawURL string) ([]byte, string, error) {
	if s == nil || s.httpUpstream == nil {
		return nil, "", fmt.Errorf("http upstream is required for remote file inputs")
	}
	upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSpace(rawURL), nil)
	if err != nil {
		return nil, "", err
	}
	upstreamReq.Header.Set("Accept", "text/plain,*/*;q=0.8")
	upstreamReq.Header.Set("User-Agent", openAIImageBackendUserAgent)

	resp, err := s.httpUpstream.Do(upstreamReq, "", 0, 0)
	if err != nil {
		return nil, "", err
	}
	if resp == nil {
		return nil, "", fmt.Errorf("remote file input returned no response")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, "", fmt.Errorf("remote file input returned status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, openAIImageMaxDownloadBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > openAIImageMaxDownloadBytes {
		return nil, "", fmt.Errorf("file input exceeds 20MB limit")
	}
	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if contentType == "" {
		contentType = "text/plain; charset=utf-8"
	}
	return data, contentType, nil
}

func buildOpenAIFileInputFileName(rawURL string, contentType string, index int) string {
	if parsedURL, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
		base := strings.TrimSpace(path.Base(parsedURL.Path))
		if base != "" && base != "." && base != "/" {
			return base
		}
	}
	ext := ".txt"
	if strings.Contains(strings.ToLower(contentType), "csv") {
		ext = ".csv"
	} else if strings.Contains(strings.ToLower(contentType), "markdown") {
		ext = ".md"
	}
	return fmt.Sprintf("file_%d%s", index+1, ext)
}

func (s *OpenAIGatewayService) SelectAccountForOpenAIImagePreupload(ctx context.Context, groupID *int64, sessionHash string, requestedModel string) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	return s.SelectAccountForOpenAIImagePreuploadWithExclusions(ctx, groupID, sessionHash, requestedModel, nil)
}

func (s *OpenAIGatewayService) SelectAccountForOpenAIImagePreuploadWithExclusions(ctx context.Context, groupID *int64, sessionHash string, requestedModel string, excludedIDs map[int64]struct{}) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	scheduler := s.getOpenAIAccountScheduler(ctx)
	fallbackScheduler := scheduler == nil
	if fallbackScheduler {
		scheduler = newDefaultOpenAIAccountScheduler(s, s.openaiAccountStats)
	}

	var stickyAccountID int64
	if strings.TrimSpace(sessionHash) != "" && s.cache != nil {
		if accountID, err := s.getStickySessionAccountID(ctx, groupID, sessionHash); err == nil && accountID > 0 {
			stickyAccountID = accountID
		}
	}

	selection, decision, err := scheduler.Select(ctx, OpenAIAccountScheduleRequest{
		GroupID:                           groupID,
		SessionHash:                       sessionHash,
		StickyAccountID:                   stickyAccountID,
		RequestedModel:                    strings.TrimSpace(requestedModel),
		RequiredTransport:                 OpenAIUpstreamTransportHTTPSSE,
		RequiredCapability:                OpenAIEndpointCapabilityAny,
		RequiredImageCapability:           OpenAIImagesCapabilityBasic,
		RequireOpenAIImagesBackendEnabled: true,
		IgnoreRateLimitForBackendImages:   true,
		SkipGroupMembershipCheck:          s.shouldSkipOpenAIScheduleGroupMembershipCheck(),
		ExcludedIDs:                       excludedIDs,
	})
	if fallbackScheduler {
		err = normalizeOpenAIFallbackNoAvailableError(err)
	}
	return selection, decision, withOpenAIAccountSelectionDecision(err, decision)
}

func (s *OpenAIGatewayService) CreateOpenAIImagePreupload(ctx context.Context, account *Account, owner string, req *OpenAIImagePreuploadRequest) (*OpenAIImagePreuploadResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if req == nil {
		return nil, fmt.Errorf("preupload request is required")
	}
	if len(req.Uploads) == 0 && len(req.Files) == 0 {
		return nil, fmt.Errorf("images or files are required")
	}
	if err := validateOpenAIImagePreuploadByteLimits(req); err != nil {
		return nil, err
	}
	if !isOpenAIBackendImageRouteAccount(account) {
		return nil, fmt.Errorf("openai image preupload requires a backend-routed openai oauth account")
	}
	if err := ensureOpenAIImagesBackendEnabled(account); err != nil {
		return nil, err
	}

	store := s.openAIImagePreuploadStore()
	if store == nil {
		return nil, NewOpenAIImagePreuploadStoreUnavailableError("", ErrOpenAIImagePreuploadStoreUnavailable)
	}

	ttl := openAIImagePreuploadTTL
	expiresAt := time.Now().UTC().Add(ttl)
	accountID := strconv.FormatInt(account.ID, 10)
	sessionID, err := NewOpenAIImagePreuploadSessionID()
	if err != nil {
		return nil, err
	}

	uploads := normalizeOpenAIImagePreuploadUploads(req.Uploads)
	fileUploads := normalizeOpenAIFilePreuploadUploads(req.Files)
	allUploads := make([]OpenAIImagesUpload, 0, len(uploads)+len(fileUploads))
	allUploads = append(allUploads, uploads...)
	allUploads = append(allUploads, fileUploads...)
	refIDs := make([]string, 0, len(allUploads))
	files := make([]OpenAIImagePreuploadFile, 0, len(allUploads))
	for i, upload := range allUploads {
		refID, err := NewOpenAIImagePreuploadFileRefID()
		if err != nil {
			return nil, err
		}
		refIDs = append(refIDs, refID)
		files = append(files, OpenAIImagePreuploadFile{
			RefID:    refID,
			Owner:    strings.TrimSpace(owner),
			Account:  accountID,
			Metadata: openAIImagePreuploadMetadataFromUpload(upload, i),
			Status:   OpenAIImagePreuploadStatusUploading,
			Expires:  expiresAt,
		})
	}

	session := OpenAIImagePreuploadSession{
		ID:      sessionID,
		Owner:   strings.TrimSpace(owner),
		Account: accountID,
		RefIDs:  refIDs,
		Metadata: map[string]any{
			"model":       req.Model,
			"image_count": len(uploads),
			"file_count":  len(fileUploads),
		},
		Status:  OpenAIImagePreuploadStatusUploading,
		Expires: expiresAt,
	}
	if err := store.StoreUploading(ctx, session, files, ttl); err != nil {
		return nil, NewOpenAIImagePreuploadStoreUnavailableError(sessionID, err)
	}

	uploadedImages, err := s.uploadOpenAIImagePreuploadFiles(ctx, account, allUploads)
	if err != nil {
		_ = store.StoreFailed(ctx, sessionID, safeOpenAIImagePreuploadFailureMessage(err), ttl)
		return nil, err
	}
	if len(uploadedImages) != len(refIDs) {
		err := fmt.Errorf("upstream returned %d uploaded images for %d inputs", len(uploadedImages), len(refIDs))
		_ = store.StoreFailed(ctx, sessionID, safeOpenAIImagePreuploadFailureMessage(err), ttl)
		return nil, err
	}

	uploadedFiles := make([]OpenAIImagePreuploadUploadedFile, 0, len(uploadedImages))
	for i, uploaded := range uploadedImages {
		uploadedFiles = append(uploadedFiles, OpenAIImagePreuploadUploadedFile{
			RefID:          refIDs[i],
			UpstreamFileID: strings.TrimSpace(uploaded.FileID),
			Metadata:       openAIImagePreuploadMetadataFromUploaded(uploaded),
		})
	}
	if err := store.StoreReady(ctx, sessionID, uploadedFiles, ttl); err != nil {
		storeErr := NewOpenAIImagePreuploadStoreUnavailableError(sessionID, err)
		_ = store.StoreFailed(ctx, sessionID, safeOpenAIImagePreuploadFailureMessage(storeErr), ttl)
		return nil, storeErr
	}

	return buildOpenAIImagePreuploadResponse(sessionID, req.Model, refIDs, uploadedImages, expiresAt), nil
}

func (s *OpenAIGatewayService) openAIImagePreuploadStore() OpenAIImagePreuploadStore {
	if s == nil || s.cache == nil {
		return nil
	}
	store, ok := s.cache.(OpenAIImagePreuploadStore)
	if !ok {
		return nil
	}
	return store
}

func (s *OpenAIGatewayService) uploadOpenAIImagePreuploadFiles(ctx context.Context, account *Account, uploads []OpenAIImagesUpload) ([]openAIUploadedImage, error) {
	token, _, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, err
	}
	proxyURL, err := s.ResolveAccountProxyURL(ctx, account, openAIChatGPTConversationURL)
	if err != nil {
		return nil, fmt.Errorf("resolve proxy: %w", err)
	}
	client, err := openAIWebBackendAPIClientFactory(proxyURL)
	if err != nil {
		return nil, err
	}
	headers, err := s.buildOpenAIBackendAPIHeaders(ctx, account, token)
	if err != nil {
		return nil, err
	}
	return uploadOpenAIImageFiles(ctx, client, headers, uploads)
}

func openAIImagePreuploadMetadataFromUpload(upload OpenAIImagesUpload, index int) map[string]any {
	filename := coalesceOpenAIFileName(upload.FileName, fmt.Sprintf("image_%d.png", index+1))
	mimeType := strings.TrimSpace(upload.ContentType)
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	return map[string]any{
		"field_name":   strings.TrimSpace(upload.FieldName),
		"filename":     filename,
		"mime_type":    mimeType,
		"size_bytes":   len(upload.Data),
		"width":        upload.Width,
		"height":       upload.Height,
		"source_index": index,
	}
}

func openAIImagePreuploadMetadataFromUploaded(uploaded openAIUploadedImage) map[string]any {
	return map[string]any{
		"field_name": strings.TrimSpace(uploaded.FieldName),
		"filename":   coalesceOpenAIFileName(uploaded.FileName, "image.png"),
		"mime_type":  strings.TrimSpace(uploaded.MimeType),
		"size_bytes": uploaded.FileSize,
		"width":      uploaded.Width,
		"height":     uploaded.Height,
	}
}

func buildOpenAIImagePreuploadResponse(sessionID string, model string, refIDs []string, uploaded []openAIUploadedImage, expiresAt time.Time) *OpenAIImagePreuploadResponse {
	images := make([]OpenAIImagePreuploadImageInfo, 0, len(uploaded))
	for i, file := range uploaded {
		refID := ""
		if i < len(refIDs) {
			refID = refIDs[i]
		}
		url, err := BuildOpenAIImagePreuploadRefURI(refID)
		if err != nil {
			url = OpenAIImagePreuploadRefScheme + strings.TrimSpace(refID)
		}
		images = append(images, OpenAIImagePreuploadImageInfo{
			ID:        refID,
			Object:    OpenAIImagePreuploadImageObject,
			URL:       url,
			Filename:  coalesceOpenAIFileName(file.FileName, fmt.Sprintf("image_%d.png", i+1)),
			MimeType:  strings.TrimSpace(file.MimeType),
			SizeBytes: file.FileSize,
			Width:     file.Width,
			Height:    file.Height,
			ExpiresAt: expiresAt.Unix(),
		})
	}
	return &OpenAIImagePreuploadResponse{
		ID:        sessionID,
		Object:    OpenAIImagePreuploadObject,
		Model:     strings.TrimSpace(model),
		Status:    OpenAIImagePreuploadStatusReady,
		ExpiresAt: expiresAt.Unix(),
		Images:    images,
	}
}

func OpenAIImagePreuploadErrorStatusAndType(err error) (int, string) {
	if err == nil {
		return http.StatusOK, ""
	}
	if OpenAIImagePreuploadErrorKindOf(err) != OpenAIImagePreuploadErrorUnknown || errors.Is(err, ErrOpenAIImagePreuploadNotFound) {
		status := OpenAIImagePreuploadHTTPStatus(err)
		if status >= 500 {
			return status, "api_error"
		}
		return status, "invalid_request_error"
	}
	return http.StatusBadGateway, "api_error"
}
