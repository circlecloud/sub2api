package service

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

const excelAttachmentsURL = "https://bps.openai.com/basispoints/api/attachments"

// excelPictureOptions carries request-local state across attempts. The gateway
// owns the original input, identityInput and the Responses retry/first-byte gate.
type excelPictureOptions struct {
	Fresh      map[string]struct{}
	OmitReason string
}

// Reasons are deliberately fixed classifications, never upstream bodies, tokens,
// proxy URLs, file IDs or image data. The gateway exposes/logs these warnings.
type excelPictureDegradation struct {
	Kind       string
	Reason     string
	StatusCode int
}

type excelPictureResult struct {
	Body     map[string]any
	FileIDs  map[string]struct{}
	Uploaded map[string]struct{}
	Reused   map[string]struct{}
	Fresh    map[string]struct{}
	Degraded []excelPictureDegradation
}

func (r *excelPictureResult) HasPictures() bool {
	return r != nil && len(r.FileIDs) > 0
}

type excelPictureKey struct {
	parentID int64
	digest   [sha256.Size]byte
}

type excelPictureCacheEntry struct {
	key    excelPictureKey
	fileID string
}

type excelPictureUploadError struct {
	kind        string
	status      int
	unavailable bool
}

func (e *excelPictureUploadError) Error() string { return e.kind }

type excelPictureFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	fileID  string
	err     error
}

// Cache entries contain only parent ID, digest and file ID. Image bytes live
// only for the request/in-flight upload; nothing is fetched from arbitrary URLs.
type excelPictures struct {
	cfg     config.ExcelConfig
	mu      sync.Mutex
	cache   map[excelPictureKey]*list.Element
	lru     *list.List
	flights map[excelPictureKey]*excelPictureFlight
}

func newExcelPictures(cfg config.ExcelConfig) *excelPictures {
	return &excelPictures{cfg: cfg, cache: make(map[excelPictureKey]*list.Element), lru: list.New(), flights: make(map[excelPictureKey]*excelPictureFlight)}
}

// NextRetry is a decision helper, not a network retry. The gateway must call it
// only after closing the rejected Responses body and before emitting any bytes.
// HTTP status is authoritative: a 422 with type=server_error is still a 422.
func (p *excelPictures) NextRetry(parentID int64, sent *excelPictureResult, statusCode, retryCount int, bytesSent bool) (excelPictureOptions, bool) {
	if bytesSent || retryCount < 0 || retryCount >= p.cfg.PictureRetryLimit || (statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity) || !sent.HasPictures() {
		return excelPictureOptions{}, false
	}
	// A 400/422 can reject unrelated request fields. Keep degradation local
	// to this retry chain; every new request uploads or reuses cached files.
	opts := excelPictureOptions{Fresh: copyExcelPictureSet(sent.Fresh)}
	p.mu.Lock()
	defer p.mu.Unlock()
	// Cached files may have expired: refresh them once when budget permits.
	// Fresh/existing files already rejected by Responses degrade visibly.
	// Reserve the last allowed attempt for that degradation.
	if len(sent.Reused) > 0 && retryCount < p.cfg.PictureRetryLimit-1 {
		p.forgetLocked(parentID, sent.Reused)
	} else {
		p.forgetLocked(parentID, sent.FileIDs)
		opts.OmitReason = "upstream_rejected_image"
	}
	return opts, true
}

func (p *excelPictures) forgetLocked(parentID int64, ids map[string]struct{}) {
	for key, element := range p.cache {
		if key.parentID != parentID {
			continue
		}
		if _, ok := ids[element.Value.(excelPictureCacheEntry).fileID]; ok {
			p.lru.Remove(element)
			delete(p.cache, key)
		}
	}
}

func copyExcelPictureSet(source map[string]struct{}) map[string]struct{} {
	out := make(map[string]struct{}, len(source))
	for value := range source {
		out[value] = struct{}{}
	}
	return out
}

type excelPictureWalk struct {
	ctx      context.Context
	parentID int64
	headers  http.Header
	do       func(*http.Request) (*http.Response, error)
	opts     excelPictureOptions
	result   *excelPictureResult
	kind     string
	count    int
	down     *excelPictureUploadError
	// Request-local reuse also works when the process LRU is disabled.
	local map[excelPictureKey]string
}

// Rewrite clones JSON containers and never mutates the caller's original input.
// do MUST use the same parent credentials, Excel-local proxy and resource transport
// as Responses. It must honor req.Context and never redirect or fall back to direct.
func (p *excelPictures) Rewrite(ctx context.Context, originalBody map[string]any, parentID int64, headers http.Header, do func(*http.Request) (*http.Response, error), opts excelPictureOptions) (*excelPictureResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := p.cfg.Validate(); err != nil {
		return nil, err
	}
	result := &excelPictureResult{Body: make(map[string]any, len(originalBody)), FileIDs: make(map[string]struct{}), Uploaded: make(map[string]struct{}), Reused: make(map[string]struct{}), Fresh: copyExcelPictureSet(opts.Fresh)}
	for key, value := range originalBody {
		result.Body[key] = value
	}
	items, ok := originalBody["input"].([]any)
	if !ok {
		return result, nil
	}
	walk := &excelPictureWalk{ctx: ctx, parentID: parentID, headers: headers, do: do, opts: opts, result: result, local: make(map[excelPictureKey]string)}
	rewritten := make([]any, 0, len(items))
	for _, item := range items {
		walk.kind = "message"
		if object, ok := item.(map[string]any); ok {
			if kind, ok := object["type"].(string); ok && kind != "" {
				walk.kind = kind
			}
		}
		value, err := p.walk(item, walk)
		if err != nil {
			return nil, err
		}
		rewritten = append(rewritten, value)
	}
	result.Body["input"] = rewritten
	return result, nil
}

func (p *excelPictures) walk(value any, walk *excelPictureWalk) (any, error) {
	if err := walk.ctx.Err(); err != nil {
		return nil, err
	}
	switch value := value.(type) {
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			v, err := p.walk(item, walk)
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	case map[string]any:
		if value["type"] == "input_image" {
			return p.picture(value, walk)
		}
		out := make(map[string]any, len(value))
		for key, item := range value {
			v, err := p.walk(item, walk)
			if err != nil {
				return nil, err
			}
			out[key] = v
		}
		return out, nil
	default:
		return value, nil
	}
}

func (p *excelPictures) omitted(walk *excelPictureWalk, reason string, status int) map[string]any {
	walk.result.Degraded = append(walk.result.Degraded, excelPictureDegradation{Kind: walk.kind, Reason: reason, StatusCode: status})
	return map[string]any{"type": "input_text", "text": "[image content omitted: " + reason + "]"}
}

func (p *excelPictures) picture(part map[string]any, walk *excelPictureWalk) (any, error) {
	walk.count++
	if walk.count > p.cfg.MaxImagesPerRequest {
		return p.omitted(walk, "image_count_limit", 0), nil
	}
	if walk.opts.OmitReason != "" {
		return p.omitted(walk, "upstream_rejected_image", 0), nil
	}
	if walk.parentID <= 0 {
		return nil, errors.New("Excel pictures require a positive parent account ID")
	}
	url, hasURL := part["image_url"].(string)
	fileID, _ := part["file_id"].(string)
	if !hasURL && strings.TrimSpace(fileID) != "" {
		walk.result.FileIDs[fileID] = struct{}{}
		return cloneExcelPicturePart(part), nil
	}
	if !hasURL || !strings.HasPrefix(url, "data:") {
		return p.omitted(walk, "unsupported_image_source", 0), nil
	}
	mediaType, data, reason := decodeExcelPicture(url, p.cfg.MaxImageBytes)
	if reason != "" {
		return p.omitted(walk, reason, 0), nil
	}
	if !p.cfg.AttachmentUploadEnabled {
		return p.omitted(walk, "attachment_upload_disabled", 0), nil
	}
	key := excelPictureKey{parentID: walk.parentID, digest: sha256.Sum256(data)}
	fileID, ok := walk.local[key]
	if !ok {
		var fresh bool
		var err error
		if walk.down != nil {
			return p.omitted(walk, walk.down.kind, walk.down.status), nil
		}
		fileID, fresh, err = p.fileID(walk.ctx, key, mediaType, data, walk.headers, walk.do)
		if err != nil {
			if walk.ctx.Err() != nil {
				return nil, walk.ctx.Err()
			}
			var uploadError *excelPictureUploadError
			if !errors.As(err, &uploadError) {
				uploadError = &excelPictureUploadError{kind: "upload_unavailable", unavailable: true}
			}
			if uploadError.unavailable {
				walk.down = uploadError
			}
			return p.omitted(walk, uploadError.kind, uploadError.status), nil
		}
		if fresh {
			walk.result.Uploaded[fileID] = struct{}{}
			walk.result.Fresh[fileID] = struct{}{}
		}
		walk.local[key] = fileID
	}
	if _, fresh := walk.result.Fresh[fileID]; !fresh {
		walk.result.Reused[fileID] = struct{}{}
	}
	walk.result.FileIDs[fileID] = struct{}{}
	out := cloneExcelPicturePart(part)
	delete(out, "image_url")
	out["file_id"] = fileID
	if _, ok := out["detail"]; !ok {
		out["detail"] = "auto"
	}
	return out, nil
}

func cloneExcelPicturePart(part map[string]any) map[string]any {
	out := make(map[string]any, len(part))
	for key, value := range part {
		out[key] = value
	}
	return out
}

func decodeExcelPicture(url string, limit int64) (string, []byte, string) {
	return decodeExcelPictureWithLimit(url, limit, true)
}

func decodeExcelReferencePicture(url string) (string, []byte, string) {
	return decodeExcelPictureWithLimit(url, 0, false)
}

func decodeExcelPictureWithLimit(url string, limit int64, enforceLimit bool) (string, []byte, string) {
	header, payload, ok := strings.Cut(url, ",")
	if !ok || !strings.HasSuffix(header, ";base64") {
		return "", nil, "invalid_image_data"
	}
	mediaType := strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
	if excelPictureExtension(mediaType) == "" {
		return "", nil, "unsupported_image_mime"
	}
	// Check encoded size before allocating the decoded image. Reject whitespace
	// explicitly: encoding/base64 otherwise silently accepts CR/LF.
	if enforceLimit && int64(len(payload)) > ((limit+2)/3)*4 {
		return "", nil, "image_byte_limit"
	}
	if strings.ContainsAny(payload, "\r\n\t ") {
		return "", nil, "invalid_image_data"
	}
	data, err := base64.StdEncoding.Strict().DecodeString(payload)
	if err != nil || len(data) == 0 {
		return "", nil, "invalid_image_data"
	}
	if enforceLimit && int64(len(data)) > limit {
		return "", nil, "image_byte_limit"
	}
	if http.DetectContentType(data) != mediaType {
		return "", nil, "image_mime_mismatch"
	}
	return mediaType, data, ""
}

func excelPictureExtension(mediaType string) string {
	switch mediaType {
	case "image/png":
		return "png"
	case "image/jpeg":
		return "jpg"
	case "image/gif":
		return "gif"
	case "image/webp":
		return "webp"
	default:
		return ""
	}
}

func (p *excelPictures) fileID(ctx context.Context, key excelPictureKey, mediaType string, data []byte, headers http.Header, do func(*http.Request) (*http.Response, error)) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	p.mu.Lock()
	if element, ok := p.cache[key]; ok {
		p.lru.MoveToFront(element)
		id := element.Value.(excelPictureCacheEntry).fileID
		p.mu.Unlock()
		return id, false, nil
	}
	flight, ok := p.flights[key]
	if !ok {
		// One canceled caller must not abort uploads still needed by other callers.
		// The last waiter cancels the shared upload; it also has an independent cap.
		uploadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Duration(p.cfg.UploadTimeoutSeconds)*time.Second)
		flight = &excelPictureFlight{done: make(chan struct{}), cancel: cancel}
		p.flights[key] = flight
		go p.finishUpload(uploadCtx, key, flight, mediaType, data, headers.Clone(), do)
	}
	flight.waiters++
	p.mu.Unlock()
	select {
	case <-ctx.Done():
		p.mu.Lock()
		flight.waiters--
		if flight.waiters == 0 {
			if p.flights[key] == flight {
				delete(p.flights, key)
			}
			flight.cancel()
		}
		p.mu.Unlock()
		return "", false, ctx.Err()
	case <-flight.done:
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		return flight.fileID, true, flight.err
	}
}

func (p *excelPictures) finishUpload(ctx context.Context, key excelPictureKey, flight *excelPictureFlight, mediaType string, data []byte, headers http.Header, do func(*http.Request) (*http.Response, error)) {
	defer flight.cancel()
	fileID, err := uploadExcelPicture(ctx, mediaType, data, key.digest, headers, do)
	p.mu.Lock()
	defer p.mu.Unlock()
	flight.fileID, flight.err = fileID, err
	if p.flights[key] == flight {
		delete(p.flights, key)
		if err == nil && ctx.Err() == nil && p.cfg.UploadCacheSize > 0 {
			p.cache[key] = p.lru.PushFront(excelPictureCacheEntry{key: key, fileID: fileID})
			for p.lru.Len() > p.cfg.UploadCacheSize {
				last := p.lru.Back()
				delete(p.cache, last.Value.(excelPictureCacheEntry).key)
				p.lru.Remove(last)
			}
		}
	}
	close(flight.done)
}

func uploadExcelPicture(ctx context.Context, mediaType string, data []byte, digest [sha256.Size]byte, headers http.Header, do func(*http.Request) (*http.Response, error)) (string, error) {
	name := "picture-" + hex.EncodeToString(digest[:6]) + "." + excelPictureExtension(mediaType)
	return uploadExcelAttachment(ctx, name, mediaType, data, headers, do)
}

func uploadExcelAttachment(ctx context.Context, name, mediaType string, data []byte, headers http.Header, do func(*http.Request) (*http.Response, error)) (string, error) {
	if do == nil {
		return "", &excelPictureUploadError{kind: "upload_unavailable", unavailable: true}
	}
	if strings.HasPrefix(strings.ToLower(mediaType), "image/") {
		prepared, err := composeExcelImageUploads([]OpenAIImagesUpload{{ContentType: mediaType, Data: data}}, excelUploadMaxBytes)
		if err != nil {
			return "", &excelPictureUploadError{kind: "upload_encoding_failed"}
		}
		if dot := strings.LastIndex(name, "."); dot >= 0 {
			name = name[:dot]
		}
		name += "." + excelPictureExtension(prepared.ContentType)
		mediaType, data = prepared.ContentType, prepared.Data
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	partHeaders := make(textproto.MIMEHeader)
	// Multipart quoted-string escaping preserves filenames containing quotes or backslashes.
	escapedName := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name)
	partHeaders.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, escapedName))
	partHeaders.Set("Content-Type", mediaType)
	part, err := writer.CreatePart(partHeaders)
	if err != nil {
		return "", &excelPictureUploadError{kind: "upload_encoding_failed"}
	}
	if _, err = part.Write(data); err != nil {
		return "", &excelPictureUploadError{kind: "upload_encoding_failed"}
	}
	if err = writer.Close(); err != nil {
		return "", &excelPictureUploadError{kind: "upload_encoding_failed"}
	}
	ctx = WithHTTPUpstreamRedirectsDisabled(WithHTTPUpstreamProfile(ctx, HTTPUpstreamProfileOpenAI))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, excelAttachmentsURL, &body)
	if err != nil {
		return "", &excelPictureUploadError{kind: "upload_encoding_failed"}
	}
	// Filter case-insensitively, including headers constructed as raw map keys.
	for key, values := range headers {
		if strings.EqualFold(key, "content-length") || strings.EqualFold(key, "content-type") || strings.EqualFold(key, "accept") {
			continue
		}
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := do(req)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		kind := "upload_transport_error"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			kind = "upload_timeout"
		}
		return "", &excelPictureUploadError{kind: kind, unavailable: true}
	}
	if resp == nil || resp.Body == nil {
		return "", &excelPictureUploadError{kind: "upload_invalid_response", unavailable: true}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		kind, unavailable := "upload_http_error", false
		switch resp.StatusCode {
		case 401, 403:
			kind, unavailable = "upload_auth_error", true
		case 407:
			kind, unavailable = "upload_proxy_auth_error", true
		case 429:
			kind, unavailable = "upload_rate_limited", true
		default:
			if resp.StatusCode >= 500 {
				unavailable = true
			}
			if resp.StatusCode >= 300 && resp.StatusCode < 400 {
				kind, unavailable = "upload_redirect_rejected", true
			}
		}
		return "", &excelPictureUploadError{kind: kind, status: resp.StatusCode, unavailable: unavailable}
	}
	const maxResponseBytes = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if ctx.Err() != nil {
		return "", &excelPictureUploadError{kind: "upload_timeout", unavailable: true}
	}
	if err != nil {
		return "", &excelPictureUploadError{kind: "upload_transport_error", unavailable: true}
	}
	if len(raw) > maxResponseBytes {
		return "", &excelPictureUploadError{kind: "upload_invalid_response"}
	}
	var payload struct {
		FileID string `json:"openai_file_id"`
	}
	if json.Unmarshal(raw, &payload) != nil || strings.TrimSpace(payload.FileID) == "" || len(payload.FileID) > 1024 {
		return "", &excelPictureUploadError{kind: "upload_invalid_response"}
	}
	return strings.TrimSpace(payload.FileID), nil
}
