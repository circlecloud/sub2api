package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	openAIChatImageRemoteMaxRedirects          = 3
	openAIChatImageRemoteHTTPTimeoutDefault    = 30 * time.Second
	openAIChatImageObjectStorageCleanupTimeout = 5 * time.Second
)

type openAIChatImageRemoteURLTargetValidatorFunc func(ctx context.Context, target *url.URL) error

type openAIChatImageRemoteHTTPClientFactoryFunc func(timeout time.Duration) *http.Client

type openAIChatImageObjectStorageURLResolver func(ctx context.Context, store ObjectStore, objectKey string) (string, error)

type openAIChatImageUploadedArtifact struct {
	artifact  *OpenAIImageArtifact
	objectKey string
}

var (
	openAIChatImageRemoteBlockedCIDRs = mustParseCIDRs([]string{
		"127.0.0.0/8",
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"169.254.0.0/16",
		"100.64.0.0/10",
		"0.0.0.0/8",
		"::1/128",
		"fc00::/7",
		"fe80::/10",
		"::/128",
	})
	openAIChatImageRemoteDialer = &net.Dialer{
		Timeout:   monitorDialTimeout,
		KeepAlive: monitorDialKeepAlive,
	}
	openAIChatImageRemoteURLTargetValidator openAIChatImageRemoteURLTargetValidatorFunc = validateOpenAIChatImageRemoteURLTarget
	openAIChatImageRemoteHTTPClientFactory  openAIChatImageRemoteHTTPClientFactoryFunc  = newOpenAIChatImageRemoteHTTPClient
)

// ValidateImageURLReady checks local configuration without uploading or downloading.
func (s *OpenAIChatImageObjectStorageService) ValidateImageURLReady(ctx context.Context) error {
	if s == nil || s.settingRepo == nil || s.storeFactory == nil {
		return fmt.Errorf("image object storage is not configured")
	}
	cfg, _, err := s.loadConfig(ctx)
	if err != nil {
		return err
	}
	if cfg == nil || !cfg.Enabled {
		return fmt.Errorf("image object storage is disabled")
	}
	resolved, err := s.resolveOpenAIChatImageObjectStorageConfigProxy(ctx, cfg)
	if err != nil {
		return err
	}
	if !toOpenAIChatImageObjectStorageS3Config(*resolved).IsConfigured() {
		return fmt.Errorf("image object storage configuration is incomplete")
	}
	return nil
}

func (s *OpenAIChatImageObjectStorageService) MaterializeChatImages(
	ctx context.Context,
	task *OpenAIImageTask,
	result *OpenAIImageResult,
) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if s.settingRepo == nil {
		return fmt.Errorf("setting repository is not configured")
	}

	cfg, _, err := s.loadConfig(ctx)
	if err != nil {
		return err
	}
	if cfg == nil || !cfg.Enabled {
		return nil
	}
	if task == nil {
		return fmt.Errorf("openai image task is required")
	}
	if err := validateOpenAIImageEgressResult(result); err != nil {
		return err
	}

	requestID := normalizeOpenAIChatImageObjectStorageKeySegment(result.RequestID)
	var (
		store      ObjectStore
		storeErr   error
		storeReady bool
	)
	getStore := func(storeCtx context.Context) (ObjectStore, error) {
		if storeReady {
			return store, storeErr
		}
		if s.storeFactory == nil {
			storeErr = fmt.Errorf("object store factory is not configured")
			storeReady = true
			return nil, storeErr
		}
		resolvedCfg, err := s.resolveOpenAIChatImageObjectStorageConfigProxy(storeCtx, cfg)
		if err != nil {
			storeErr = err
			storeReady = true
			return nil, storeErr
		}
		storeCfg := toOpenAIChatImageObjectStorageS3Config(*resolvedCfg)
		if !storeCfg.IsConfigured() {
			storeErr = fmt.Errorf("incomplete object storage config: bucket, access_key_id, secret_access_key are required")
			storeReady = true
			return nil, storeErr
		}
		store, storeErr = s.storeFactory(storeCtx, storeCfg)
		storeReady = true
		return store, storeErr
	}

	uploadedArtifacts := make([]openAIChatImageUploadedArtifact, 0, len(result.Images))
	for index := range result.Images {
		artifact := &result.Images[index]
		if strings.TrimSpace(artifact.PublicURL) != "" {
			continue
		}
		objectKey, err := s.materializeChatImageArtifact(ctx, cfg, task, artifact, requestID, index, getStore)
		if err != nil {
			if cfg.FallbackToDataURL {
				continue
			}
			rollbackErr := rollbackOpenAIChatImageUploadedArtifacts(store, uploadedArtifacts)
			if rollbackErr != nil {
				err = errors.Join(err, rollbackErr)
			}
			return fmt.Errorf("materialize chat image %d: %w", index, err)
		}
		if strings.TrimSpace(objectKey) != "" {
			uploadedArtifacts = append(uploadedArtifacts, openAIChatImageUploadedArtifact{artifact: artifact, objectKey: objectKey})
		}
	}
	return nil
}

func (s *OpenAIChatImageObjectStorageService) materializeChatImageArtifact(
	ctx context.Context,
	cfg *OpenAIChatImageObjectStorageConfig,
	task *OpenAIImageTask,
	artifact *OpenAIImageArtifact,
	requestID string,
	index int,
	getStore func(context.Context) (ObjectStore, error),
) (string, error) {
	if artifact == nil {
		return "", fmt.Errorf("openai image artifact is required")
	}

	remoteURL := strings.TrimSpace(artifact.URL)
	if isHTTPURL(remoteURL) && !cfg.MirrorRemoteURL {
		artifact.PublicURL = remoteURL
		return "", nil
	}

	uploadCtx, cancel := openAIChatImageObjectStorageUploadContext(ctx, cfg.UploadTimeoutSeconds)
	defer cancel()

	var (
		data        []byte
		contentType string
	)
	switch {
	case isHTTPURL(remoteURL):
		decoded, mimeType, err := downloadOpenAIChatImageRemoteURL(uploadCtx, remoteURL, cfg.MaxBytes)
		if err != nil {
			return "", err
		}
		data = decoded
		contentType = mimeType
	case isOpenAIImageDataURL(remoteURL):
		decoded, mimeType, err := decodeOpenAIChatImageDataURL(remoteURL, cfg.MaxBytes)
		if err != nil {
			return "", err
		}
		data = decoded
		contentType = mimeType
	case isOpenAIImageDataURL(strings.TrimSpace(artifact.B64JSON)):
		decoded, mimeType, err := decodeOpenAIChatImageDataURL(artifact.B64JSON, cfg.MaxBytes)
		if err != nil {
			return "", err
		}
		data = decoded
		contentType = mimeType
	default:
		b64 := normalizeOpenAIImageArtifactBase64Payload(artifact.B64JSON)
		if b64 == "" {
			b64 = normalizeOpenAIImageArtifactBase64Payload(artifact.URL)
		}
		if b64 == "" {
			return "", fmt.Errorf("image artifact is missing materializable payload")
		}
		decoded, err := decodeOpenAIChatImageBase64(b64, cfg.MaxBytes)
		if err != nil {
			return "", err
		}
		data = decoded
	}
	return s.uploadMaterializedChatImage(uploadCtx, cfg, task, artifact, requestID, index, data, contentType, getStore)
}

func (s *OpenAIChatImageObjectStorageService) uploadMaterializedChatImage(
	ctx context.Context,
	cfg *OpenAIChatImageObjectStorageConfig,
	task *OpenAIImageTask,
	artifact *OpenAIImageArtifact,
	requestID string,
	index int,
	data []byte,
	contentType string,
	getStore func(context.Context) (ObjectStore, error),
) (string, error) {
	urlResolver, err := prepareOpenAIChatImageObjectStorageURLResolver(cfg)
	if err != nil {
		return "", err
	}
	contentType, err = resolveOpenAIChatImageObjectStorageContentType(task, artifact, contentType, data)
	if err != nil {
		return "", err
	}
	ext := resolveOpenAIChatImageObjectStorageExtension(task, artifact, contentType)
	key := buildOpenAIChatImageObjectStorageMaterializeKey(cfg.Prefix, requestID, index, ext, time.Now().UTC())
	store, err := getStore(ctx)
	if err != nil {
		return "", err
	}
	if _, err := store.Upload(ctx, key, bytes.NewReader(data), contentType); err != nil {
		return "", err
	}
	publicURL, err := urlResolver(ctx, store, key)
	if err != nil {
		return "", cleanupOpenAIChatImageObjectStorageUploadedObject(store, key, err)
	}
	artifact.PublicURL = publicURL
	return key, nil
}

func openAIChatImageObjectStorageUploadContext(ctx context.Context, timeoutSeconds int) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeoutSeconds <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
}

func prepareOpenAIChatImageObjectStorageURLResolver(cfg *OpenAIChatImageObjectStorageConfig) (openAIChatImageObjectStorageURLResolver, error) {
	if cfg == nil {
		return nil, fmt.Errorf("openai chat image object storage config is required")
	}
	switch normalizeOpenAIChatImageObjectStorageURLStrategy(cfg.URLStrategy) {
	case "public_url":
		baseURL, err := normalizeOpenAIChatImageObjectStoragePublicBaseURL(cfg.PublicBaseURL)
		if err != nil {
			return nil, err
		}
		return func(_ context.Context, _ ObjectStore, objectKey string) (string, error) {
			return buildOpenAIChatImageObjectStoragePublicURL(baseURL, cfg.Bucket, cfg.ForcePathStyle, objectKey), nil
		}, nil
	case "presigned_url":
		return func(ctx context.Context, store ObjectStore, objectKey string) (string, error) {
			if store == nil {
				return "", fmt.Errorf("object store is not configured")
			}
			return store.PresignURL(ctx, objectKey, time.Duration(cfg.PresignTTLSeconds)*time.Second)
		}, nil
	default:
		return nil, fmt.Errorf("unsupported object storage url strategy: %q", cfg.URLStrategy)
	}
}

func buildOpenAIChatImageObjectStoragePublicURL(baseURL string, bucket string, forcePathStyle bool, objectKey string) string {
	trimmedKey := strings.TrimLeft(objectKey, "/")
	if forcePathStyle {
		trimmedBucket := strings.Trim(strings.TrimSpace(bucket), "/")
		if trimmedBucket != "" {
			return baseURL + "/" + trimmedBucket + "/" + trimmedKey
		}
	}
	return baseURL + "/" + trimmedKey
}

func cleanupOpenAIChatImageObjectStorageUploadedObject(store ObjectStore, objectKey string, cause error) error {
	if store == nil || strings.TrimSpace(objectKey) == "" {
		return cause
	}
	cleanupCtx, cancel := context.WithTimeout(context.Background(), openAIChatImageObjectStorageCleanupTimeout)
	defer cancel()
	deleteErr := store.Delete(cleanupCtx, objectKey)
	if shouldIgnoreOpenAIChatImageObjectStorageDeleteError(deleteErr) {
		return cause
	}
	if cause == nil {
		return deleteErr
	}
	return errors.Join(cause, fmt.Errorf("cleanup uploaded object: %w", deleteErr))
}

func rollbackOpenAIChatImageUploadedArtifacts(store ObjectStore, uploaded []openAIChatImageUploadedArtifact) error {
	if store == nil || len(uploaded) == 0 {
		return nil
	}
	var rollbackErr error
	for i := len(uploaded) - 1; i >= 0; i-- {
		item := uploaded[i]
		if item.artifact != nil {
			item.artifact.PublicURL = ""
		}
		rollbackErr = errors.Join(rollbackErr, cleanupOpenAIChatImageObjectStorageUploadedObject(store, item.objectKey, nil))
	}
	return rollbackErr
}

func downloadOpenAIChatImageRemoteURL(ctx context.Context, rawURL string, maxBytes int64) ([]byte, string, error) {
	currentURL, err := parseOpenAIChatImageRemoteURL(rawURL)
	if err != nil {
		return nil, "", err
	}
	client := openAIChatImageRemoteHTTPClientFactory(resolveOpenAIChatImageRemoteHTTPTimeout(ctx))
	redirects := 0
	for {
		if err := openAIChatImageRemoteURLTargetValidator(ctx, currentURL); err != nil {
			return nil, "", err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, currentURL.String(), nil)
		if err != nil {
			return nil, "", fmt.Errorf("build remote image request: %w", err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, "", fmt.Errorf("download remote image: %w", err)
		}
		if isOpenAIChatImageRemoteRedirectStatus(resp.StatusCode) {
			location := strings.TrimSpace(resp.Header.Get("Location"))
			_ = resp.Body.Close()
			if location == "" {
				return nil, "", fmt.Errorf("download remote image: redirect missing location")
			}
			if redirects >= openAIChatImageRemoteMaxRedirects {
				return nil, "", fmt.Errorf("download remote image: too many redirects")
			}
			nextURL, err := currentURL.Parse(location)
			if err != nil {
				return nil, "", fmt.Errorf("download remote image: invalid redirect location: %w", err)
			}
			currentURL = nextURL
			redirects++
			continue
		}
		if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
			_ = resp.Body.Close()
			return nil, "", fmt.Errorf("download remote image: unexpected status %d", resp.StatusCode)
		}
		if err := validateOpenAIChatImageObjectStorageSize(resp.ContentLength, maxBytes); err != nil {
			_ = resp.Body.Close()
			return nil, "", err
		}
		data, err := readOpenAIChatImageObjectStorageBody(resp.Body, maxBytes)
		closeErr := resp.Body.Close()
		if err != nil {
			return nil, "", err
		}
		if closeErr != nil {
			return nil, "", fmt.Errorf("download remote image: close response body: %w", closeErr)
		}
		contentType, err := normalizeOpenAIReferenceContentType(resp.Header.Get("Content-Type"), data, true)
		if err != nil {
			return nil, "", err
		}
		return data, contentType, nil
	}
}

func parseOpenAIChatImageRemoteURL(rawURL string) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid remote image url: %w", err)
	}
	if parsed == nil || !isHTTPURL(trimmed) || strings.TrimSpace(parsed.Hostname()) == "" {
		return nil, fmt.Errorf("remote image url must be http(s) with a host")
	}
	return parsed, nil
}

func newOpenAIChatImageRemoteHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = openAIChatImageRemoteHTTPTimeoutDefault
	}
	transport := &http.Transport{
		DialContext:           openAIChatImageSafeDialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func resolveOpenAIChatImageRemoteHTTPTimeout(ctx context.Context) time.Duration {
	if ctx == nil {
		return openAIChatImageRemoteHTTPTimeoutDefault
	}
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining > 0 {
			return remaining
		}
		return time.Millisecond
	}
	return openAIChatImageRemoteHTTPTimeoutDefault
}

func validateOpenAIChatImageRemoteURLTarget(ctx context.Context, target *url.URL) error {
	if target == nil {
		return fmt.Errorf("remote image url is required")
	}
	hostname := strings.TrimSpace(target.Hostname())
	if hostname == "" {
		return fmt.Errorf("remote image url host is required")
	}
	if !isHTTPURL(target.String()) {
		return fmt.Errorf("remote image url must use http or https")
	}
	if ip := net.ParseIP(hostname); ip != nil {
		if !isAllowedOpenAIChatImageRemoteIP(ip) {
			return fmt.Errorf("remote image url host %q resolves to disallowed address", hostname)
		}
		return nil
	}
	if isBlockedHostname(hostname) {
		return fmt.Errorf("remote image url host %q resolves to disallowed address", hostname)
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, hostname)
	if err != nil {
		return fmt.Errorf("resolve remote image host %q: %w", hostname, err)
	}
	if len(addresses) == 0 {
		return fmt.Errorf("resolve remote image host %q: no addresses", hostname)
	}
	for _, address := range addresses {
		if !isAllowedOpenAIChatImageRemoteIP(address.IP) {
			return fmt.Errorf("remote image url host %q resolves to disallowed address", hostname)
		}
	}
	return nil
}

func openAIChatImageSafeDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); ip != nil {
		if !isAllowedOpenAIChatImageRemoteIP(ip) {
			return nil, &net.AddrError{Err: "blocked by SSRF policy", Addr: address}
		}
		return openAIChatImageRemoteDialer.DialContext(ctx, network, address)
	}
	if isBlockedHostname(host) {
		return nil, &net.AddrError{Err: "blocked by SSRF policy", Addr: address}
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(addresses) == 0 {
		return nil, &net.AddrError{Err: "no addresses for host", Addr: host}
	}
	var lastErr error
	for _, address := range addresses {
		if !isAllowedOpenAIChatImageRemoteIP(address.IP) {
			lastErr = &net.AddrError{Err: "blocked by SSRF policy", Addr: address.IP.String()}
			continue
		}
		conn, err := openAIChatImageRemoteDialer.DialContext(ctx, network, net.JoinHostPort(address.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = &net.AddrError{Err: "no usable addresses", Addr: host}
	}
	return nil, lastErr
}

func isAllowedOpenAIChatImageRemoteIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return false
	}
	for _, cidr := range openAIChatImageRemoteBlockedCIDRs {
		if cidr.Contains(ip) {
			return false
		}
	}
	return true
}

func isOpenAIChatImageRemoteRedirectStatus(statusCode int) bool {
	switch statusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

func decodeOpenAIChatImageDataURL(raw string, maxBytes int64) ([]byte, string, error) {
	trimmed := strings.TrimSpace(raw)
	comma := strings.Index(trimmed, ",")
	if comma <= 0 || comma == len(trimmed)-1 {
		return nil, "", fmt.Errorf("invalid data url image payload")
	}
	mediaType := strings.TrimSpace(strings.TrimPrefix(trimmed[:comma], "data:"))
	if !strings.Contains(strings.ToLower(mediaType), ";base64") {
		return nil, "", fmt.Errorf("data url image payload must be base64 encoded")
	}
	contentType := mediaType
	if semi := strings.Index(contentType, ";"); semi >= 0 {
		contentType = strings.TrimSpace(contentType[:semi])
	}
	if contentType == "" {
		return nil, "", fmt.Errorf("invalid data url image payload")
	}
	encoded := normalizeOpenAIImageBase64(trimmed[comma+1:])
	if encoded == "" {
		return nil, "", fmt.Errorf("invalid data url image payload")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, "", fmt.Errorf("decode data url image payload: %w", err)
	}
	if err := validateOpenAIChatImageObjectStorageSize(int64(len(data)), maxBytes); err != nil {
		return nil, "", err
	}
	contentType, err = normalizeOpenAIReferenceContentType(contentType, data, true)
	if err != nil {
		return nil, "", err
	}
	return data, contentType, nil
}

func decodeOpenAIChatImageBase64(raw string, maxBytes int64) ([]byte, error) {
	normalized := normalizeOpenAIImageBase64(raw)
	if normalized == "" {
		return nil, fmt.Errorf("invalid base64 image payload")
	}
	data, err := base64.StdEncoding.DecodeString(normalized)
	if err != nil {
		return nil, fmt.Errorf("decode base64 image payload: %w", err)
	}
	if err := validateOpenAIChatImageObjectStorageSize(int64(len(data)), maxBytes); err != nil {
		return nil, err
	}
	return data, nil
}

func readOpenAIChatImageObjectStorageBody(body io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return io.ReadAll(body)
	}
	data, err := io.ReadAll(io.LimitReader(body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("image payload exceeds max_bytes (%d)", maxBytes)
	}
	return data, nil
}

func validateOpenAIChatImageObjectStorageSize(size int64, maxBytes int64) error {
	if maxBytes <= 0 || size <= 0 {
		return nil
	}
	if size > maxBytes {
		return fmt.Errorf("image payload exceeds max_bytes (%d)", maxBytes)
	}
	return nil
}

func resolveOpenAIChatImageObjectStorageContentType(
	task *OpenAIImageTask,
	artifact *OpenAIImageArtifact,
	preferred string,
	data []byte,
) (string, error) {
	contentType := strings.TrimSpace(preferred)
	if contentType == "" && artifact != nil {
		contentType = resolveOpenAIImageArtifactMIMEType(task, *artifact)
	}
	if contentType == "" {
		contentType = openAIImageOutputMIMEType("")
	}
	return normalizeOpenAIReferenceContentType(contentType, data, true)
}

func resolveOpenAIChatImageObjectStorageExtension(task *OpenAIImageTask, artifact *OpenAIImageArtifact, contentType string) string {
	format := openAIImageOutputFormatFromMimeType(contentType)
	if format == "" && artifact != nil {
		format = resolveOpenAIImageArtifactOutputFormat(task, *artifact)
	}
	return normalizeOpenAIChatImageObjectStorageExtension(format)
}

func normalizeOpenAIChatImageObjectStorageExtension(value string) string {
	switch strings.ToLower(strings.TrimPrefix(strings.TrimSpace(value), ".")) {
	case "jpg", "jpeg":
		return "jpg"
	case "webp":
		return "webp"
	case "gif":
		return "gif"
	case "png":
		return "png"
	default:
		return "png"
	}
}

func buildOpenAIChatImageObjectStorageMaterializeKey(prefix string, requestID string, index int, ext string, now time.Time) string {
	segment := normalizeOpenAIChatImageObjectStorageKeySegment(requestID)
	ext = normalizeOpenAIChatImageObjectStorageExtension(ext)
	return buildOpenAIChatImageObjectStorageKey(
		prefix,
		fmt.Sprintf("%04d", now.Year()),
		fmt.Sprintf("%02d", int(now.Month())),
		fmt.Sprintf("%02d", now.Day()),
		segment,
		fmt.Sprintf("%d.%s", index, ext),
	)
}

func normalizeOpenAIChatImageObjectStorageKeySegment(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return uuid.NewString()
	}
	var builder strings.Builder
	for _, r := range trimmed {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			builder.WriteRune(r)
		default:
			builder.WriteByte('-')
		}
	}
	normalized := strings.Trim(builder.String(), "-")
	if normalized == "" || strings.Trim(normalized, ".") == "" {
		return uuid.NewString()
	}
	return normalized
}

func resolveOpenAIChatImageObjectStoragePublicURL(
	ctx context.Context,
	cfg *OpenAIChatImageObjectStorageConfig,
	store ObjectStore,
	objectKey string,
) (string, error) {
	resolver, err := prepareOpenAIChatImageObjectStorageURLResolver(cfg)
	if err != nil {
		return "", err
	}
	return resolver(ctx, store, objectKey)
}
