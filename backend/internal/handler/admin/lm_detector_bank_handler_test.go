package admin

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/lmdetector"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func lmBankHandlerFixture(t *testing.T) (*LMDetectorBankHandler, *service.SettingService, string, *redis.Client) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	root := filepath.Join(t.TempDir(), "reference")
	cfg := &config.Config{LMDetector: config.LMDetectorConfig{DataDir: root}}
	settings := service.NewSettingService(newSettingHandlerRepoStub(nil), cfg)
	store := service.ProvideIntelligenceStore(client)
	settings.SetIntelligenceStore(store)
	probe := service.ProvideOpenAIIntelligenceService(settings, store, nil, nil, nil, cfg)
	probe.Stop()
	return NewLMDetectorBankHandler(settings), settings, root, client
}

// The reference contains a real shared-detector-v2 binary, loaded by the pinned SDK.
func lmBankReferenceZIP(t *testing.T, source string) []byte {
	t.Helper()
	var floats []float32
	vector := func(size int, value float32) map[string]int {
		ref := map[string]int{"$f32": len(floats), "n": size}
		for range size {
			floats = append(floats, value)
		}
		return ref
	}
	params := func(size int) map[string]any {
		return map[string]any{"mean": vector(size, 0), "scale": vector(size, 1)}
	}
	feature := func(size int) map[string]any {
		return map[string]any{"feature_mean": vector(size, 0), "feature_scale": vector(size, 1), "nuisance_basis": []any{}, "centroids": []any{vector(size, 0), vector(size, 0)}, "environment_centroids": []any{[]any{vector(size, 0), vector(size, 0)}}}
	}
	hash := func(data []byte) string {
		sum := sha256.Sum256(data)
		return hex.EncodeToString(sum[:])
	}
	const builtAt = "2026-11-17T19:37:59Z"
	models := []string{"synthetic-a", "synthetic-b"}
	header, err := json.Marshal(map[string]any{
		"schema": "shared-detector-v2", "base_sha256": hash([]byte("base")), "source_reference_sha256": hash([]byte("reference")), "bank_built_at": builtAt,
		"model_ids": models, "response_counts": vector(2, 3),
		"ranker": map[string]any{
			"head_params": []any{params(355), params(74)}, "full_params": []any{params(355), params(74)},
			"lda_weights": []any{vector(429, 0), vector(429, 0)}, "lda_bias": vector(2, 0),
			"references": []any{[]any{vector(429, 0)}, []any{vector(429, 0)}},
			"bank":       map[string]any{"hellinger": feature(355), "ordered_blocks": feature(74)},
			"blend":      map[string]float64{"frequency": .5, "positional": .5},
			"positional": map[string]any{"params": []any{params(355), params(74), params(102), params(220)}, "weights": []any{vector(751, 0), vector(751, 0)}, "bias": vector(2, 0)},
		},
	})
	require.NoError(t, err)
	start := (4 + len(header) + 3) / 4 * 4
	detector := make([]byte, start+4*len(floats))
	binary.LittleEndian.PutUint32(detector, uint32(len(header)))
	copy(detector[4:], header)
	for index, value := range floats {
		bits := math.Float32bits(value)
		for plane := range 4 {
			detector[start+plane*len(floats)+index] = byte(bits >> (8 * plane))
		}
	}
	manifest, err := json.Marshal(lmdetector.Bundle{
		Schema: "lmfpd-data-v1", DetectorSchema: "shared-detector-v2", BuiltAt: builtAt,
		Models: []lmdetector.Model{
			{ID: models[0], DisplayName: "Synthetic A", Family: "synthetic", FamilyName: "Synthetic", ResponseCount: 3},
			{ID: models[1], DisplayName: "Synthetic B", Family: "synthetic", FamilyName: "Synthetic", ResponseCount: 3},
		},
		Files: map[string]lmdetector.BundleFile{"shared_detector.bin": {Parts: []string{"part.zst"}, Bytes: 100, SHA256: hash(detector)}},
	})
	require.NoError(t, err)
	entries := []struct {
		name string
		data []byte
	}{{"bundle.json", manifest}, {"shared_detector.bin", detector}}
	if source != "" {
		provenance, err := json.Marshal(map[string]string{"source": source})
		require.NoError(t, err)
		entries = append(entries, struct {
			name string
			data []byte
		}{"source.json", provenance})
	}
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, entry := range entries {
		file, err := writer.Create(entry.name)
		require.NoError(t, err)
		_, err = file.Write(entry.data)
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	return buffer.Bytes()
}

func lmBankTraversalZIP(t *testing.T, archive []byte) []byte {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	var body bytes.Buffer
	writer := zip.NewWriter(&body)
	for _, entry := range reader.File {
		name := entry.Name
		if name == "bundle.json" {
			name = "../secret-bundle.json"
		}
		file, err := writer.Create(name)
		require.NoError(t, err)
		input, err := entry.Open()
		require.NoError(t, err)
		_, err = io.Copy(file, input)
		require.NoError(t, input.Close())
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	return body.Bytes()
}

func lmBankUpload(t *testing.T, archive []byte, query string, extraFile, extraValue bool) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	file, err := writer.CreateFormFile("file", "reference.zip")
	require.NoError(t, err)
	_, err = file.Write(archive)
	require.NoError(t, err)
	if extraFile {
		_, err = writer.CreateFormFile("file", "another.zip")
		require.NoError(t, err)
	}
	if extraValue {
		require.NoError(t, writer.WriteField("url", "https://untrusted.example.test/secret"))
	}
	require.NoError(t, writer.Close())
	req := httptest.NewRequest(http.MethodPost, "/bank/import"+query, &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

func lmBankServe(h *LMDetectorBankHandler, req *http.Request) *httptest.ResponseRecorder {
	r := gin.New()
	r.GET("/bank", h.Status)
	r.POST("/bank", h.Update)
	r.POST("/bank/import", h.Import)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestLMDetectorBankHandlerImport(t *testing.T) {
	archive := lmBankReferenceZIP(t, "")
	for _, tc := range []struct {
		name    string
		request func(*testing.T) *http.Request
		want    int
	}{
		{"valid", func(t *testing.T) *http.Request { return lmBankUpload(t, archive, "", false, false) }, http.StatusOK},
		{"invalid ZIP", func(t *testing.T) *http.Request {
			return lmBankUpload(t, []byte("secret invalid ZIP"), "", false, false)
		}, http.StatusBadRequest},
		{"path traversal", func(t *testing.T) *http.Request {
			return lmBankUpload(t, lmBankTraversalZIP(t, archive), "", false, false)
		}, http.StatusBadRequest},
		{"empty file", func(t *testing.T) *http.Request { return lmBankUpload(t, nil, "", false, false) }, http.StatusRequestEntityTooLarge},
		{"query", func(t *testing.T) *http.Request { return lmBankUpload(t, archive, "?path=/secret", false, false) }, http.StatusBadRequest},
		{"duplicate file", func(t *testing.T) *http.Request { return lmBankUpload(t, archive, "", true, false) }, http.StatusBadRequest},
		{"extra field", func(t *testing.T) *http.Request { return lmBankUpload(t, archive, "", false, true) }, http.StatusBadRequest},
		{"JSON", func(t *testing.T) *http.Request {
			req := httptest.NewRequest(http.MethodPost, "/bank/import", strings.NewReader(`{"schema":"test"}`))
			req.Header.Set("Content-Type", "application/json")
			return req
		}, http.StatusUnsupportedMediaType},
		{"raw ZIP", func(t *testing.T) *http.Request {
			req := httptest.NewRequest(http.MethodPost, "/bank/import", bytes.NewReader(archive))
			req.Header.Set("Content-Type", "application/zip")
			return req
		}, http.StatusUnsupportedMediaType},
		{"invalid multipart", func(t *testing.T) *http.Request {
			req := httptest.NewRequest(http.MethodPost, "/bank/import", strings.NewReader("broken"))
			req.Header.Set("Content-Type", "multipart/form-data; boundary=missing")
			return req
		}, http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, settings, _, _ := lmBankHandlerFixture(t)
			w := lmBankServe(h, tc.request(t))
			require.Equal(t, tc.want, w.Code, w.Body.String())
			require.NotContains(t, w.Body.String(), "secret")
			if tc.name == "invalid ZIP" {
				require.Contains(t, w.Body.String(), `"reason":"bank_invalid_format"`)
			}
			status := settings.LMDetectorBankStatus(context.Background())
			require.Equal(t, tc.want == http.StatusOK, status.Available)
			if status.Available {
				require.Equal(t, []string{"synthetic-a", "synthetic-b"}, status.Models)
				require.NotEmpty(t, status.Hash)
				require.Contains(t, w.Body.String(), `"engine":"lm-detector"`)
			}
		})
	}
}

type lmBankZeroReader struct{}

func (lmBankZeroReader) Read(data []byte) (int, error) {
	clear(data)
	return len(data), nil
}

func TestLMDetectorBankHandlerImportSizeLimit(t *testing.T) {
	h, settings, _, _ := lmBankHandlerFixture(t)
	var prefix bytes.Buffer
	writer := multipart.NewWriter(&prefix)
	_, err := writer.CreateFormFile("file", "reference.zip")
	require.NoError(t, err)
	// Stream the oversized file to exercise multipart limits without a 128 MiB allocation.
	suffix := "\r\n--" + writer.Boundary() + "--\r\n"
	body := io.MultiReader(&prefix, io.LimitReader(lmBankZeroReader{}, lmZIPMaxBytes+1), strings.NewReader(suffix))
	req := httptest.NewRequest(http.MethodPost, "/bank/import", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	w := lmBankServe(h, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
	require.False(t, settings.LMDetectorBankStatus(context.Background()).Available)
}

func TestLMDetectorBankHandlerUntrustedImportRetainsReference(t *testing.T) {
	h, settings, root, client := lmBankHandlerFixture(t)
	requests := make(chan struct{}, 1)
	untrusted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case requests <- struct{}{}:
		default:
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer untrusted.Close()
	source := strings.Replace(untrusted.URL, "http://", "http://user:secret@", 1) + "/private-secret?token=secret"
	archive := lmBankReferenceZIP(t, source)
	w := lmBankServe(h, lmBankUpload(t, archive, "", false, false))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "secret")
	require.NotContains(t, w.Body.String(), untrusted.URL)
	require.Empty(t, requests, "imported provenance must never become a download URL")
	before := settings.LMDetectorBankStatus(context.Background())
	require.True(t, before.Available)
	for _, req := range []*http.Request{
		lmBankUpload(t, []byte("secret broken ZIP"), "", false, false),
		lmBankUpload(t, archive, "?source_url=https://untrusted.example.test", false, false),
	} {
		w := lmBankServe(h, req)
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.NotContains(t, w.Body.String(), "secret")
		after := settings.LMDetectorBankStatus(context.Background())
		require.True(t, after.Available)
		require.Equal(t, before.Hash, after.Hash)
	}
	// A second independently constructed manager restores the published version.
	settings = service.NewSettingService(newSettingHandlerRepoStub(nil), &config.Config{})
	store := service.ProvideIntelligenceStore(client)
	settings.SetIntelligenceStore(store)
	probe := service.ProvideOpenAIIntelligenceService(settings, store, nil, nil, nil, &config.Config{LMDetector: config.LMDetectorConfig{DataDir: root}})
	probe.Stop()
	restored := settings.LMDetectorBankStatus(context.Background())
	require.True(t, restored.Available)
	require.Equal(t, before.Hash, restored.Hash)
	require.Equal(t, before.Models, restored.Models)
}

func TestLMDetectorBankHandlerStorageError(t *testing.T) {
	h, _, root, _ := lmBankHandlerFixture(t)
	require.NoError(t, os.Remove(root))
	require.NoError(t, os.WriteFile(root, []byte("secret"), 0600))
	w := lmBankServe(h, lmBankUpload(t, lmBankReferenceZIP(t, ""), "", false, false))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), `"reason":"bank_storage_unavailable"`)
	require.NotContains(t, w.Body.String(), root)
	require.NotContains(t, w.Body.String(), "secret")
}

func TestLMDetectorBankHandlerStatus(t *testing.T) {
	h, _, _, _ := lmBankHandlerFixture(t)
	w := lmBankServe(h, httptest.NewRequest(http.MethodGet, "/bank", nil))
	require.Equal(t, http.StatusOK, w.Code)
	for _, field := range []string{"engine", "models", "hash", "available", "configured", "last_checked_at", "last_updated_at", "source", "error", "update_error", "update_error_code", "auto_update_enabled"} {
		require.Contains(t, w.Body.String(), `"`+field+`"`)
	}
	require.Contains(t, w.Body.String(), `"models":[]`)
	require.Contains(t, w.Body.String(), `"configured":true`)
	require.Contains(t, w.Body.String(), `"available":false`)
}

func TestLMDetectorBankHandlerUpdate(t *testing.T) {
	for _, tc := range []struct {
		name, body, query string
		want              int
	}{
		{"empty", "", "", http.StatusBadGateway}, {"object", "{}", "", http.StatusBadGateway},
		{"url", `{"url":"https://untrusted.example.test"}`, "", http.StatusBadRequest},
		{"source", `{"source_url":"https://untrusted.example.test"}`, "", http.StatusBadRequest},
		{"query", "", "?url=https://untrusted.example.test", http.StatusBadRequest},
		{"extra", "{} {}", "", http.StatusBadRequest}, {"oversize", strings.Repeat("x", 2048), "", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A configured handler without reference storage proves empty updates reach
			// the service while caller-controlled download parameters do not.
			h := NewLMDetectorBankHandler(service.NewSettingService(newSettingHandlerRepoStub(nil), &config.Config{}))
			w := lmBankServe(h, httptest.NewRequest(http.MethodPost, "/bank"+tc.query, strings.NewReader(tc.body)))
			require.Equal(t, tc.want, w.Code, w.Body.String())
			if tc.want == http.StatusBadGateway {
				require.Contains(t, w.Body.String(), `"reason":"bank_unavailable"`)
			}
			require.NotContains(t, w.Body.String(), "untrusted.example.test")
		})
	}
}

func TestLMDetectorBankHandlerUpdateCancellationRetainsReference(t *testing.T) {
	h, settings, _, _ := lmBankHandlerFixture(t)
	w := lmBankServe(h, lmBankUpload(t, lmBankReferenceZIP(t, ""), "", false, false))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	before := settings.LMDetectorBankStatus(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w = lmBankServe(h, httptest.NewRequest(http.MethodPost, "/bank", nil).WithContext(ctx))
	require.Equal(t, http.StatusBadGateway, w.Code)
	require.Contains(t, w.Body.String(), `"reason":"bank_update_failed"`)
	require.NotContains(t, w.Body.String(), "context canceled")
	after := settings.LMDetectorBankStatus(context.Background())
	require.True(t, after.Available)
	require.Equal(t, before.Hash, after.Hash)
}

func TestLMDetectorBankPublicSourceAndSafeCodes(t *testing.T) {
	metadata := &lmdetector.Metadata{Source: "zip-import:https://user:secret@example.test/private?token=secret"}
	sanitized := publicBankStatus(service.LMDetectorBankStatus{Source: metadata.Source, Metadata: metadata})
	require.Equal(t, "upload", sanitized.Source)
	require.Equal(t, "upload", sanitized.Metadata.Source)
	require.Contains(t, metadata.Source, "secret", "public projection must not mutate reference metadata")
	for _, source := range []string{"upload", "zip-import"} {
		require.Equal(t, "upload", publicBankStatus(service.LMDetectorBankStatus{Source: source}).Source)
	}
	require.Equal(t, "https://example.test", publicBankStatus(service.LMDetectorBankStatus{Source: "https://user:secret@example.test/private-secret-path?token=secret"}).Source)
	for _, tc := range []struct {
		err  error
		code string
	}{
		{service.ErrLMDetectorBankInvalidFormat, "bank_invalid_format"},
		{service.ErrLMDetectorBankTooLarge, "bank_too_large"},
		{service.ErrLMDetectorBankDownload, "bank_download_failed"},
		{&os.PathError{Op: "open", Path: "/secret", Err: os.ErrPermission}, "bank_storage_unavailable"},
		{service.ErrLMDetectorBankNotConfigured, "bank_unavailable"},
		{service.ErrLMDetectorBankUnavailable, "bank_unavailable"},
		{errors.New("password=secret"), "bank_update_failed"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			err := fmt.Errorf("secret context: %w", tc.err)
			require.Equal(t, tc.code, service.LMDetectorBankErrorCode(err))
			status := publicBankStatus(service.LMDetectorBankStatus{Available: true, Configured: true, Hash: "retained", Error: err.Error(), ErrorCode: tc.code, UpdateError: err.Error(), UpdateErrorCode: tc.code})
			require.True(t, status.Available)
			require.Equal(t, "retained", status.Hash)
			require.Equal(t, tc.code, status.ErrorCode)
			require.NotContains(t, status.Error, "secret")
			require.Equal(t, tc.code, status.UpdateErrorCode)
			require.NotContains(t, status.UpdateError, "secret")
		})
	}
	status := publicBankStatus(service.LMDetectorBankStatus{Error: "secret", ErrorCode: "secret", UpdateError: "secret path", UpdateErrorCode: "secret"})
	require.Equal(t, "bank_update_failed", status.ErrorCode)
	require.Equal(t, "bank_update_failed", status.UpdateErrorCode)
	status = publicBankStatus(service.LMDetectorBankStatus{ErrorCode: "bank_download_failed", UpdateErrorCode: "bank_download_failed"})
	require.Empty(t, status.ErrorCode)
	require.Empty(t, status.UpdateErrorCode)
}

func TestLMDetectorBankHandlerUnavailable(t *testing.T) {
	for _, h := range []*LMDetectorBankHandler{nil, NewLMDetectorBankHandler(nil)} {
		for _, req := range []*http.Request{
			httptest.NewRequest(http.MethodGet, "/bank", nil),
			httptest.NewRequest(http.MethodPost, "/bank", nil),
			lmBankUpload(t, []byte("ZIP"), "", false, false),
		} {
			w := lmBankServe(h, req)
			require.Equal(t, http.StatusServiceUnavailable, w.Code)
			require.Contains(t, w.Body.String(), `"reason":"bank_unavailable"`)
		}
	}
}
