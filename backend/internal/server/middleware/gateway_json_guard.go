package middleware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/jsonvalidation"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// GatewayJSONPolicy describes the actual input contract of a registered route.
// Headers cannot opt a JSON route out of validation.
type GatewayJSONPolicy struct {
	Kind      string
	TextLimit bool
}

const gatewayJSONValidationKey = "gateway_json_validation"

type gatewayJSONValidation struct {
	digest      [sha256.Size]byte
	kind        string
	contentType string
}

var gatewayJSONPolicies = gatewayJSONRoutePolicies()

func gatewayJSONRoutePolicies() map[string]GatewayJSONPolicy {
	policies := make(map[string]GatewayJSONPolicy)
	add := func(method, path, kind string, text bool) {
		policies[method+" "+path] = GatewayJSONPolicy{Kind: kind, TextLimit: text}
	}
	for _, prefix := range []string{"", "/v1"} {
		for _, path := range []string{"/messages", "/messages/count_tokens", "/responses", "/responses/*subpath", "/chat/completions"} {
			add(http.MethodPost, prefix+path, "lenient", false)
		}
		for _, path := range []string{"/embeddings", "/alpha/search"} {
			add(http.MethodPost, prefix+path, "strict", true)
		}
		for _, path := range []string{"/images/generations", "/images/edits", "/images/generations/async", "/images/edits/async", "/images/preuploads", "/videos", "/videos/generations", "/videos/edits", "/videos/extensions"} {
			add(http.MethodPost, prefix+path, "media", false)
		}
		for _, path := range []string{"/tts", "/stt", "/custom-voices"} {
			add(http.MethodPost, prefix+path, "voice", false)
		}
		add(http.MethodPatch, prefix+"/custom-voices/:voice_id", "voice", false)
		for _, path := range []string{"/web_search", "/x_search"} {
			add(http.MethodPost, prefix+path, "strict", false)
		}
	}
	add(http.MethodPost, "/v1/systemone", "lenient", true)
	for _, path := range []string{"/v1/search", "/v1/ppt/generations", "/v1/psd/generations", "/v1/images/batches"} {
		add(http.MethodPost, path, "strict", false)
	}
	add(http.MethodPost, "/v1/files", "skip", false)
	add(http.MethodPost, "/v1/images/batches/:id/cancel", "skip", false)
	for _, path := range []string{"/v1/live", "/backend-api/codex/realtime/calls"} {
		add(http.MethodPost, path, "live", false)
	}
	for _, path := range []string{"/responses", "/responses/*subpath"} {
		add(http.MethodPost, "/backend-api/codex"+path, "lenient", false)
	}
	add(http.MethodPost, "/backend-api/codex/alpha/search", "strict", true)
	for _, path := range []string{"/messages", "/messages/count_tokens"} {
		add(http.MethodPost, "/antigravity/v1"+path, "lenient", false)
	}
	for _, prefix := range []string{"/v1beta", "/antigravity/v1beta"} {
		add(http.MethodPost, prefix+"/models/*modelAction", "strict", false)
	}
	add(http.MethodPost, "/v1beta/cachedContents", "strict", false)
	add(http.MethodPatch, "/v1beta/cachedContents/:cacheID", "strict", false)
	for _, prefix := range []string{"/api/v3", "/v3", "/v1", ""} {
		add(http.MethodPost, prefix+"/contents/generations/tasks", "strict", false)
	}
	return policies
}

// GatewayJSONRoutePolicy uses the matched route template, not a URL suffix.
// The bool lets route-registration tests detect a new unclassified write route.
func GatewayJSONRoutePolicy(method, fullPath string) (GatewayJSONPolicy, bool) {
	if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions || method == http.MethodDelete {
		return GatewayJSONPolicy{Kind: "skip"}, true
	}
	policy, ok := gatewayJSONPolicies[method+" "+fullPath]
	return policy, ok
}

// GatewayJSONBodyGuard runs after authentication and before any model reader.
// Text-only route limits must be installed here: their handler-level middleware
// would otherwise run after allowlist/composite pre-reading has cached the body.
func GatewayJSONBodyGuard(maxBodyBytes, textBodyBytes int64, excelCandidate ...func(context.Context, int64) bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		policy, ok := GatewayJSONRoutePolicy(c.Request.Method, c.FullPath())
		if !ok || policy.Kind == "skip" {
			c.Next()
			return
		}
		limit := maxBodyBytes
		if policy.TextLimit {
			limit = textBodyBytes
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		}
		ctx := c.Request.Context()
		observeExcel := len(excelCandidate) > 0 && excelCandidate[0] != nil && exceldashboard.Enabled(ctx)
		if observeExcel {
			c.Set(excelDashboardCandidateCheckKey, excelCandidate[0])
			contentType := c.GetHeader("Content-Type")
			encoding := c.GetHeader("Content-Encoding")
			c.Request = c.Request.WithContext(httputil.WithRequestWireBodyObserver(ctx, func(body []byte) {
				exceldashboard.SetClientRequestWire(ctx, body, contentType, encoding)
			}))
		}
		var body []byte
		var err error
		if policy.Kind == "lenient" {
			body, err = readGatewayLenientJSONBody(c.Request, maxBodyBytes)
		} else {
			body, err = httputil.ReadRequestBodyWithPrealloc(c.Request)
		}
		if observeExcel {
			c.Request = c.Request.WithContext(ctx)
			c.Set(excelDashboardIngressKindKey, excelDashboardIngressKind(c, body))
			if err != nil {
				recordExcelDashboardBodyReadError(c, err)
			}
		}
		if err == nil {
			err = validateGatewayJSONBytes(c, body, policy.Kind)
		}
		if err != nil {
			AbortWithGatewayJSONError(c, err)
			return
		}
		recordExcelDashboardRequestMetadata(c, body)
		c.Request.Body = httputil.NewPrereadBody(body)
		c.Next()
	}
}

func recordExcelDashboardRequestMetadata(c *gin.Context, body []byte) {
	ctx := c.Request.Context()
	if !exceldashboard.Enabled(ctx) {
		return
	}
	route := c.FullPath()
	model := requestmodel.FromBodyForRoute(route, c.GetHeader("Content-Type"), body)
	var stream *bool
	if !isGatewayMultipart(c.GetHeader("Content-Type"), body) && requestmodel.LooksLikeJSON(body) {
		openAIRoute := strings.TrimPrefix(strings.TrimPrefix(route, "/backend-api/codex"), "/v1")
		switch openAIRoute {
		case "/responses", "/responses/*subpath", "/chat/completions", "/embeddings", "/images/generations", "/images/edits":
			value := gjson.GetBytes(body, "stream")
			if !value.Exists() {
				defaultStream := false
				stream = &defaultStream
			} else if value.Type == gjson.True || value.Type == gjson.False {
				known := value.Bool()
				stream = &known
			}
		}
	}
	exceldashboard.SetRequestMetadata(ctx, model, stream)
}

type gatewayJSONReadCounter struct {
	io.ReadCloser
	n int64
}

func (r *gatewayJSONReadCounter) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	r.n += int64(n)
	return n, err
}

func readGatewayLenientJSONBody(req *http.Request, maxNormalizedBytes int64) ([]byte, error) {
	encoding := strings.ToLower(strings.TrimSpace(req.Header.Get("Content-Encoding")))
	var originalLength int64
	var counter *gatewayJSONReadCounter
	if preread, ok := req.Body.(*httputil.PrereadBody); ok {
		originalLength = int64(len(preread.Bytes()))
	} else if req.Body != nil {
		counter = &gatewayJSONReadCounter{ReadCloser: req.Body}
		req.Body = counter
	}
	body, err := httputil.ReadLenientJSONRequestBodyWithPrealloc(req, maxNormalizedBytes)
	if err != nil {
		return nil, err
	}
	if counter != nil {
		originalLength = counter.n
	}
	if encoding != "" && encoding != "identity" {
		// Decompression already removed encoding/length headers and recorded
		// the decoded length before control-byte/BOM normalization.
		originalLength = req.ContentLength
	}
	if int64(len(body)) != originalLength {
		req.ContentLength = int64(len(body))
		if req.Header.Get("Content-Length") != "" {
			req.Header.Set("Content-Length", strconv.Itoa(len(body)))
		}
	}
	return body, nil
}

// GatewayRequestFieldConflictError carries the upstream field diagnostic without
// writing a response, so direct parsers and replay helpers keep one error owner.
type GatewayRequestFieldConflictError struct {
	Field string
}

func (e *GatewayRequestFieldConflictError) Error() string {
	return fmt.Sprintf("Request body declares field %.64q more than once", e.Field)
}

// ValidateGatewayRequestFields checks original bytes after syntax/resource
// validation and before parsing or rewriting can discard ambiguous fields.
// The ordinary HTTP chain retains its separate allowlist-before-fields order.
func ValidateGatewayRequestFields(c *gin.Context, body []byte) error {
	field, conflict := requestmodel.ConflictingField(c.GetHeader("Content-Type"), body)
	if !conflict {
		return nil
	}
	MarkIngressRejected(c, IngressRejectConflictingRequestFields)
	return &GatewayRequestFieldConflictError{Field: field}
}

// ValidateGatewayJSONBody checks the exact bytes about to be inspected or
// replayed. A digest-bound cache survives harmless PrereadBody resets but not a
// rewritten/replaced body, including in-place mutations of the same slice.
// The caller supplies already-normalized bytes for an existing lenient route.
func ValidateGatewayJSONBody(c *gin.Context, body []byte) error {
	policy, ok := GatewayJSONRoutePolicy(c.Request.Method, c.FullPath())
	if !ok {
		// Direct helper calls may not have a Gin route template; preserve
		// multipart input while still validating every JSON-looking body.
		policy.Kind = "media"
	}
	if policy.Kind == "skip" {
		return nil
	}
	return validateGatewayJSONBytes(c, body, policy.Kind)
}

func validateGatewayJSONBytes(c *gin.Context, body []byte, kind string) error {
	if err := c.Request.Context().Err(); err != nil {
		return err
	}
	// Leave empty-input errors and optional empty bodies to each handler.
	if len(body) == 0 {
		return nil
	}
	digest := sha256.Sum256(body)
	contentType := ""
	if kind == "media" || kind == "voice" || kind == "live" {
		contentType = c.GetHeader("Content-Type")
	}
	value, _ := c.Get(gatewayJSONValidationKey)
	validatedBodies, _ := value.([]gatewayJSONValidation)
	for _, validated := range validatedBodies {
		if validated.kind == kind && validated.contentType == contentType && validated.digest == digest {
			return nil
		}
	}
	var err error
	if kind == "live" && isGatewayMultipart(c.GetHeader("Content-Type"), body) {
		err = validateLiveMultipartSession(c, body)
	} else if (kind == "media" || kind == "voice") && isGatewayMultipart(c.GetHeader("Content-Type"), body) {
		// Media form fields and uploaded files are not standalone JSON.
	} else if kind == "voice" && !gatewayVoiceBodyIsJSON(c.GetHeader("Content-Type"), body) {
		// Voice forwarding also accepts raw audio bytes.
	} else {
		err = jsonvalidation.Validate(excelDashboardSyntaxContext(c), body)
	}
	if err == nil {
		validated := gatewayJSONValidation{digest: digest, kind: kind, contentType: contentType}
		// Keep the original validated input across Composite rewrites/replay.
		// Bound metadata growth and evict only later representations.
		if len(validatedBodies) < 8 {
			validatedBodies = append(validatedBodies, validated)
		} else {
			copy(validatedBodies[1:], validatedBodies[2:])
			validatedBodies[len(validatedBodies)-1] = validated
		}
		c.Set(gatewayJSONValidationKey, validatedBodies)
	}
	return err
}

func gatewayVoiceBodyIsJSON(contentType string, body []byte) bool {
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if strings.EqualFold(mediaType, "application/json") || strings.HasSuffix(strings.ToLower(mediaType), "+json") {
		return true
	}
	mediaType = strings.ToLower(mediaType)
	if mediaType == "application/octet-stream" || strings.HasPrefix(mediaType, "audio/") {
		// These dual-format routes accept arbitrary raw samples. A complete
		// JSON value still uses the shared syntax/resource validator; every
		// other payload retains its original binary protocol semantics.
		return gjson.ValidBytes(body)
	}
	return true
}

func isGatewayMultipart(contentType string, body []byte) bool {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.EqualFold(mediaType, "multipart/form-data") || params["boundary"] == "" {
		return false
	}
	// MIME permits a preamble and either CRLF or LF before its first boundary.
	// Match a complete delimiter line without parsing/copying file contents.
	// A JSON object with only a forged multipart header has no delimiter line.
	marker := []byte("--" + params["boundary"])
	for len(body) > 0 {
		end := bytes.IndexByte(body, '\n')
		if end < 0 {
			end = len(body)
		}
		line := bytes.TrimRight(body[:end], "\r \t")
		if bytes.Equal(line, marker) || (bytes.HasPrefix(line, marker) && bytes.Equal(line[len(marker):], []byte("--"))) {
			return true
		}
		if end == len(body) {
			break
		}
		body = body[end+1:]
	}
	return false
}

func validateLiveMultipartSession(c *gin.Context, body []byte) error {
	_, params, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil {
		return jsonvalidation.ErrInvalidJSON
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return jsonvalidation.ErrInvalidJSON
		}
		if part.FormName() != "session" || part.FileName() != "" {
			continue
		}
		// Only the session field is copied, using a short-lived budget scope.
		ctx, release := httputil.WithRequestBodyMemoryScope(c.Request.Context())
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", part)
		if err != nil {
			release()
			return err
		}
		session, err := httputil.ReadRequestBodyWithPrealloc(req)
		if err == nil {
			err = jsonvalidation.Validate(ctx, session)
		}
		release()
		if err != nil {
			return err
		}
	}
}

// ValidateLiveRequestJSON also protects direct handler use outside gateway
// routing. Multipart bytes and SDP are restored unchanged before form binding.
func ValidateLiveRequestJSON(c *gin.Context) error {
	body, err := httputil.ReadRequestBodyWithPrealloc(c.Request)
	if err != nil {
		return err
	}
	if err = validateGatewayJSONBytes(c, body, "live"); err != nil {
		return err
	}
	c.Request.Body = httputil.NewPrereadBody(body)
	return nil
}

// AbortWithGatewayJSONError preserves existing resource/read classifications;
// JSON errors use the ingress protocol and never expose request contents.
func AbortWithGatewayJSONError(c *gin.Context, err error) {
	RecordExcelDashboardIngressError(c, err)
	if RejectRequestBodyReadError(c, "middleware.gateway_json", err) {
		return
	}
	var fieldErr *GatewayRequestFieldConflictError
	if errors.As(err, &fieldErr) {
		writeGatewayInvalidRequest(c, http.StatusBadRequest, fieldErr.Error())
		c.Abort()
		return
	}
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		AbortWithRequestBodyReadFailure(c, "middleware.gateway_json", err)
		return
	}
	if errors.Is(err, jsonvalidation.ErrInvalidJSON) || errors.Is(err, jsonvalidation.ErrDepthExceeded) || errors.Is(err, jsonvalidation.ErrResourceLimit) {
		path := c.FullPath()
		if strings.Contains(path, "/v1beta/") {
			GoogleErrorWriter(c, http.StatusBadRequest, err.Error())
		} else if strings.Contains(path, "/messages") {
			c.JSON(http.StatusBadRequest, gin.H{"type": "error", "error": gin.H{"type": "invalid_request_error", "message": err.Error()}})
		} else {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"type": "invalid_request_error", "message": err.Error()}})
		}
		c.Abort()
		return
	}
	AbortWithRequestBodyReadFailure(c, "middleware.gateway_json", err)
}
