package lmdetector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

func parseSource(source string) (*url.URL, error) {
	u, err := url.Parse(source)
	if err != nil || u.Opaque != "" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || !strings.HasSuffix(u.Path, "/") {
		return nil, errors.New("invalid reference source URL")
	}
	ip := net.ParseIP(u.Hostname())
	loopback := ip != nil && ip.IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return nil, errors.New("reference sources require HTTPS")
	}
	if u.Path != "/" && !safeRelative(strings.Trim(u.Path, "/")) {
		return nil, errors.New("invalid reference source path")
	}
	return u, nil
}

func allowedURL(base, target *url.URL) bool {
	if target == nil || target.Scheme != base.Scheme || !strings.EqualFold(target.Host, base.Host) || target.User != nil || target.Opaque != "" || target.RawQuery != "" || target.ForceQuery || target.Fragment != "" || target.RawPath != "" {
		return false
	}
	if !strings.HasPrefix(target.Path, base.Path) {
		return false
	}
	relative := strings.TrimPrefix(target.Path, base.Path)
	return safeRelative(relative)
}

func (m *Manager) fetch(ctx context.Context, base *url.URL, name string) (*http.Response, error) {
	if !safeRelative(name) {
		return nil, errors.New("invalid reference file path")
	}
	target := *base
	target.Path = path.Join(base.Path, name)
	if !allowedURL(base, &target) {
		return nil, errors.New("reference URL is outside source")
	}
	client := *m.client
	if client.Timeout <= 0 || client.Timeout > 90*time.Second {
		client.Timeout = 90 * time.Second
	}
	previousRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 || !allowedURL(base, req.URL) {
			return errors.New("reference redirect is outside source or exceeds limit")
		}
		if previousRedirect != nil {
			return previousRedirect(req, via)
		}
		return nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept-Encoding", "identity")
	request.Header.Set("User-Agent", "sub2api-lmdetector/"+SDKVersion)
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("reference download returned HTTP %d", response.StatusCode)
	}
	if encoding := response.Header.Get("Content-Encoding"); encoding != "" && encoding != "identity" {
		response.Body.Close()
		return nil, errors.New("unexpected reference content encoding")
	}
	return response, nil
}

// Download tries trusted publication roots in order. All parts form ONE zstd
// stream; no part's filename is treated as an individual checksum.
func (m *Manager) Download(ctx context.Context) (*Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	m.update.Lock()
	defer m.update.Unlock()
	var failures []error
	for _, source := range m.sources {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		snapshot, err := m.downloadFrom(ctx, source)
		if err == nil {
			return snapshot, nil
		}
		failures = append(failures, fmt.Errorf("%s: %w", source.String(), err))
	}
	return nil, fmt.Errorf("no usable reference bundle: %w", errors.Join(failures...))
}

func (m *Manager) downloadFrom(ctx context.Context, source *url.URL) (*Snapshot, error) {
	response, err := m.fetch(ctx, source, manifestFile)
	if err != nil {
		return nil, err
	}
	manifest, err := readBounded(response.Body, m.limits.ManifestBytes)
	response.Body.Close()
	if err != nil {
		return nil, err
	}
	bundle, err := parseBundle(manifest, m.limits)
	if err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(m.root, ".download-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	compressedPath := filepath.Join(stage, "detector.zst")
	compressed, err := os.OpenFile(compressedPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	defer compressed.Close()
	file := bundle.Files[detectorFile]
	var total int64
	for _, part := range file.Parts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		response, err := m.fetch(ctx, source, "chunks/"+part)
		if err != nil {
			return nil, err
		}
		remaining := file.Bytes - total
		if response.ContentLength > remaining {
			response.Body.Close()
			return nil, errors.New("compressed detector exceeds declared bytes")
		}
		copied, copyErr := io.Copy(compressed, io.LimitReader(response.Body, remaining+1))
		response.Body.Close()
		if copyErr != nil {
			return nil, copyErr
		}
		total += copied
		if total > file.Bytes {
			return nil, errors.New("compressed detector exceeds declared bytes")
		}
	}
	if total != file.Bytes {
		return nil, errors.New("compressed detector bytes mismatch")
	}
	if _, err := compressed.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	decoder, err := zstd.NewReader(compressed, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(uint64(max(m.limits.DetectorBytes, 1<<20))))
	if err != nil {
		return nil, fmt.Errorf("open zstd detector: %w", err)
	}
	defer decoder.Close()
	if err := m.writeDetector(ctx, stage, decoder, file.SHA256); err != nil {
		return nil, err
	}
	if err := compressed.Close(); err != nil {
		return nil, err
	}
	if err := os.Remove(compressedPath); err != nil {
		return nil, err
	}
	return m.install(ctx, stage, bundle, manifest, source.String())
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}

func (m *Manager) writeDetector(ctx context.Context, stage string, reader io.Reader, expected string) error {
	file, err := os.OpenFile(filepath.Join(stage, detectorFile), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	copied, copyErr := io.Copy(io.MultiWriter(file, hash), io.LimitReader(contextReader{ctx: ctx, reader: reader}, m.limits.DetectorBytes+1))
	closeErr := file.Close()
	if copyErr != nil {
		return fmt.Errorf("read detector: %w", copyErr)
	}
	if closeErr != nil {
		return closeErr
	}
	if copied == 0 || copied > m.limits.DetectorBytes {
		return errors.New("decompressed detector exceeds size limit or is empty")
	}
	if hex.EncodeToString(hash.Sum(nil)) != expected {
		return errors.New("detector SHA256 mismatch")
	}
	return ctx.Err()
}
