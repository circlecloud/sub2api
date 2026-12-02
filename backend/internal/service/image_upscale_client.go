package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"math"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/deepteams/webp"
	xdraw "golang.org/x/image/draw"
)

const (
	imageUpscaleMaxRequest  = 12 << 20
	imageUpscaleMaxResponse = 80 << 20
	imageUpscaleMaxPixels   = 4096 * 4096
)

// imageUpscaleStageObserverContextKey lets direct streaming protocols emit their
// own lifecycle events without introducing a second response/item identity.
// The observer runs synchronously around local preprocessing, HTTP and decoding.
type imageUpscaleStageObserverContextKey struct{}

// ImageUpscaleError contains only safe diagnostics, never dispatcher bodies or URLs.
type ImageUpscaleError struct {
	Code       string
	StatusCode int
	RetryAfter string
	Summary    string
}

func (e *ImageUpscaleError) Error() string {
	return fmt.Sprintf("image upscale %s (status %d)", e.Code, e.StatusCode)
}

func imageUpscaleHTTPClient() *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSHandshakeTimeout: 5 * time.Second, DisableKeepAlives: true, DisableCompression: true,
		MaxResponseHeaderBytes: 64 << 10,
	}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// imageUpscaleRequestProbe belongs to one generation request, not to a service
// or URL. Settings are captured locally before generation; network I/O is lazy.
type imageUpscaleRequestProbe struct {
	settings    *ImageUpscaleSettings
	localErr    error
	textRestore bool
	once        sync.Once
	err         error
}

type imageUpscaleRequestProbeContextKey struct{}

func imageUpscaleRuntimeCredentials(ctx context.Context, service *ImageUpscaleService) (*ImageUpscaleSettings, error) {
	if probe, ok := ctx.Value(imageUpscaleRequestProbeContextKey{}).(*imageUpscaleRequestProbe); ok {
		return probe.settings, probe.localErr
	}
	return service.credentials(ctx)
}

func probeImageUpscaleBeforePost(ctx context.Context) error {
	probe, ok := ctx.Value(imageUpscaleRequestProbeContextKey{}).(*imageUpscaleRequestProbe)
	if !ok {
		// Direct service callers keep their existing authenticated POST contract.
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	probe.once.Do(func() {
		if probe.localErr != nil {
			probe.err = probe.localErr
			return
		}
		// One clock covers both optional GETs and is never renewed before POST.
		probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		client := imageUpscaleHTTPClient()
		defer client.CloseIdleConnections()
		remaining := 64 << 10
		document, err := readImageUpscaleProbe(probeCtx, client, probe.settings, "/readyz", &remaining)
		if err != nil {
			probe.err = err
			return
		}
		// A legacy readiness 404 is unknown. Text restoration may still have an
		// explicit capability in the optional dashboard endpoint.
		complete, err := inspectImageUpscaleProbe(document, probe.textRestore)
		if err != nil || !probe.textRestore || complete {
			probe.err = err
			return
		}
		document, err = readImageUpscaleProbe(probeCtx, client, probe.settings, "/api/dashboard/config", &remaining)
		if err == nil && document != nil {
			_, err = inspectImageUpscaleProbe(document, true)
		}
		probe.err = err
	})
	// A short probe timeout permits fallback; cancellation of the execution does not.
	if err := ctx.Err(); err != nil {
		return err
	}
	return probe.err
}

func readImageUpscaleProbe(ctx context.Context, client *http.Client, cfg *ImageUpscaleSettings, path string, remaining *int) (map[string]json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.ServiceURL+path, nil)
	if err != nil {
		return nil, &ImageUpscaleError{Code: "probe_request"}
	}
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-cache, no-store")
	req.Header.Set("Pragma", "no-cache")
	resp, err := client.Do(req)
	if err != nil {
		return nil, imageUpscaleProbeTransportError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		return nil, &ImageUpscaleError{Code: "probe_http_" + strconv.Itoa(resp.StatusCode), StatusCode: resp.StatusCode}
	}
	// Both GETs, including legacy 404 bodies, consume one request-local budget.
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(*remaining)+1))
	if err != nil {
		return nil, imageUpscaleProbeTransportError(ctx, err)
	}
	if len(data) > *remaining {
		return nil, &ImageUpscaleError{Code: "probe_response_limit"}
	}
	*remaining -= len(data)
	if err := ctx.Err(); err != nil {
		return nil, imageUpscaleProbeTransportError(ctx, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	var document map[string]json.RawMessage
	if json.Unmarshal(data, &document) != nil || document == nil {
		return nil, &ImageUpscaleError{Code: "probe_response"}
	}
	if err := ctx.Err(); err != nil {
		return nil, imageUpscaleProbeTransportError(ctx, err)
	}
	return document, nil
}

func imageUpscaleProbeTransportError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return &ImageUpscaleError{Code: "probe_timeout"}
	}
	if networkErr, ok := err.(net.Error); ok && networkErr.Timeout() {
		return &ImageUpscaleError{Code: "probe_timeout"}
	}
	return &ImageUpscaleError{Code: "probe_network"}
}

// Missing optional fields remain unknown for old services. Present fields must
// have their advertised types, and an explicit negative must never dispatch.
func inspectImageUpscaleProbe(document map[string]json.RawMessage, textRestore bool) (bool, error) {
	for _, field := range []string{"ready", "ok", "healthy"} {
		if value, exists := document[field]; exists {
			var ready bool
			if bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, &ready) != nil {
				return false, &ImageUpscaleError{Code: "probe_response"}
			}
			if !ready {
				return false, &ImageUpscaleError{Code: "probe_not_ready"}
			}
		}
	}
	if !textRestore {
		return true, nil
	}
	for _, field := range []string{"recommended_client_seconds", "text_restore_recommended_client_seconds"} {
		if value, exists := document[field]; exists {
			var seconds float64
			if json.Unmarshal(value, &seconds) != nil || seconds <= 0 || math.IsInf(seconds, 0) || math.IsNaN(seconds) {
				return false, &ImageUpscaleError{Code: "probe_response"}
			}
			// Advice is diagnostic only: it does not extend the execution deadline.
		}
	}
	value, exists := document["text_restore"]
	if !exists {
		return false, nil
	}
	var capability map[string]json.RawMessage
	if json.Unmarshal(value, &capability) != nil || capability == nil {
		return false, &ImageUpscaleError{Code: "probe_response"}
	}
	complete := true
	if value, exists := capability["protocol"]; exists {
		var protocol string
		if json.Unmarshal(value, &protocol) != nil || protocol != "flat-text-restore-v1" {
			return false, &ImageUpscaleError{Code: "probe_text_restore_protocol"}
		}
	} else {
		complete = false
	}
	for _, field := range []string{"available", "ready"} {
		if value, exists := capability[field]; exists {
			var ready bool
			if bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, &ready) != nil {
				return false, &ImageUpscaleError{Code: "probe_response"}
			}
			if !ready {
				return false, &ImageUpscaleError{Code: "probe_text_restore_not_ready"}
			}
		} else {
			complete = false
		}
	}
	return complete, nil
}

// verifyImageUpscaleAuthentication never falls back to health checks, retries,
// follows redirects, or exposes remote bodies, URLs and credentials in errors.
func verifyImageUpscaleAuthentication(ctx context.Context, serviceURL, token string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, serviceURL+"/v1/auth/verify", nil)
	if err != nil {
		return infraerrors.BadRequest("IMAGE_UPSCALE_INVALID_URL", "cannot construct image upscale authentication request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-cache, no-store")
	req.Header.Set("Pragma", "no-cache")
	client := imageUpscaleHTTPClient()
	client.Timeout = 10 * time.Second
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return imageUpscaleAuthenticationTransportError(ctx, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return infraerrors.BadRequest("IMAGE_UPSCALE_AUTH_FAILED", "image upscale authentication failed; check the API key")
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return infraerrors.BadRequest("IMAGE_UPSCALE_AUTH_UNAVAILABLE", "image upscale authentication endpoint is unavailable; deploy GET /v1/auth/verify before saving")
	default:
		return infraerrors.BadRequest("IMAGE_UPSCALE_AUTH_STATUS", "image upscale authentication service returned an unexpected HTTP status; configuration was not saved")
	}
	const maxBody = 64 << 10
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return imageUpscaleAuthenticationTransportError(ctx, err)
	}
	if len(body) > maxBody {
		return infraerrors.BadRequest("IMAGE_UPSCALE_AUTH_RESPONSE", "image upscale authentication response is too large")
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(body, &result) != nil {
		return infraerrors.BadRequest("IMAGE_UPSCALE_AUTH_RESPONSE", "image upscale authentication returned an invalid JSON response")
	}
	var valid bool
	if value, exists := result["valid"]; exists && json.Unmarshal(value, &valid) != nil {
		return infraerrors.BadRequest("IMAGE_UPSCALE_AUTH_RESPONSE", "image upscale authentication returned an invalid valid field")
	}
	if !valid {
		return infraerrors.BadRequest("IMAGE_UPSCALE_AUTH_FAILED", "image upscale authentication did not confirm a valid API key")
	}
	return nil
}

func imageUpscaleAuthenticationTransportError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return infraerrors.BadRequest("IMAGE_UPSCALE_AUTH_TIMEOUT", "image upscale authentication timed out or was cancelled; configuration was not saved")
	}
	if networkErr, ok := err.(net.Error); ok && networkErr.Timeout() {
		return infraerrors.BadRequest("IMAGE_UPSCALE_AUTH_TIMEOUT", "image upscale authentication timed out; configuration was not saved")
	}
	return infraerrors.BadRequest("IMAGE_UPSCALE_AUTH_NETWORK", "cannot reach image upscale authentication service; configuration was not saved")
}

// Upscale accepts an already validated static image. Its deadline is measured
// from entry and cancels HTTP I/O. Synchronous resize/codec operations check the
// context between stages; they cannot be interrupted mid-operation and may finish
// after the deadline. Expired results are discarded before delivery.
func (s *ImageUpscaleService) Upscale(ctx context.Context, src image.Image, targetWidth, targetHeight int, quality ...string) (image.Image, error) {
	return s.UpscaleSize(ctx, src, fmt.Sprintf("%dx%d", targetWidth, targetHeight), quality...)
}

// UpscaleSize preserves dispatcher aspect-ratio targets independently of local input resizing.
func (s *ImageUpscaleService) UpscaleSize(ctx context.Context, src image.Image, size string, quality ...string) (image.Image, error) {
	modelQuality := ""
	if len(quality) > 0 {
		modelQuality = quality[0]
	}
	return s.upscaleSizeWithOptions(ctx, src, ImageUpscaleOptions{Size: size, Quality: modelQuality})
}

func (s *ImageUpscaleService) upscaleSizeWithOptions(ctx context.Context, src image.Image, options ImageUpscaleOptions) (image.Image, error) {
	size, err := NormalizeImageUpscaleSize(options.Size)
	if err != nil || size == "" {
		return nil, &ImageUpscaleError{Code: "invalid_dimensions"}
	}
	options.Size = size
	options, err = NormalizeImageUpscaleOptions(options)
	if err != nil {
		return nil, err
	}
	targetWidth, targetHeight, exact := openAIImageUpscaleTarget(size)
	started := time.Now()
	ctx, maxCancel := context.WithTimeout(ctx, 1200*time.Second)
	defer maxCancel()
	cfg, err := imageUpscaleRuntimeCredentials(ctx, s)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithDeadline(ctx, started.Add(time.Duration(cfg.TimeoutSeconds)*time.Second))
	defer cancel()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if src == nil {
		return nil, &ImageUpscaleError{Code: "invalid_dimensions"}
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 1 || h < 1 || int64(w) > imageUpscaleMaxPixels/int64(h) {
		return nil, &ImageUpscaleError{Code: "input_pixels"}
	}
	scale := math.Min(1, math.Min(2048/float64(w), 2048/float64(h)))
	scale = math.Min(scale, math.Sqrt(2097152/float64(w)/float64(h)))
	if edge := imageUpscaleTierEdge(size); options.TextRestore == "auto" && edge > 0 && max(w, h) >= edge {
		// Restoration still runs at an already satisfied tier without shrinking its source.
		scale = 1
	}
	sw, sh := max(1, int(math.Floor(float64(w)*scale))), max(1, int(math.Floor(float64(h)*scale)))
	if (exact && math.Min(float64(targetWidth)/float64(sw), float64(targetHeight)/float64(sh)) > 4) || float64(imageUpscaleTierEdge(size))/float64(max(sw, sh)) > 4 {
		return nil, &ImageUpscaleError{Code: "scale_limit"}
	}
	if observer, ok := ctx.Value(imageUpscaleStageObserverContextKey{}).(func(bool)); ok && observer != nil {
		observer(true)
		defer observer(false)
	} else {
		progress := newImageProgressReporter(ctx)
		if err := progress.startStage("正在优化图片…"); err != nil {
			return nil, err
		}
		defer progress.Completed()
	}
	if sw != w || sh != h {
		resized := image.NewNRGBA(image.Rect(0, 0, sw, sh))
		xdraw.CatmullRom.Scale(resized, resized.Bounds(), src, b, xdraw.Src, nil)
		src = resized
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	var encoded bytes.Buffer
	if err = webp.Encode(&encoded, src, &webp.EncoderOptions{Quality: 90, AlphaQuality: 100}); err != nil {
		return nil, &ImageUpscaleError{Code: "encode"}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	body, contentType, err := imageUpscaleMultipartOptions(encoded.Bytes(), "image/webp", options)
	if err != nil {
		return nil, err
	}
	data, err := requestImageUpscale(ctx, cfg, body, contentType, "image/webp", started, options)
	if err != nil {
		return nil, err
	}
	if !staticImageUpscaleWebP(data) {
		return nil, &ImageUpscaleError{Code: "response_animation"}
	}
	conf, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "webp" || conf.Width < 1 || conf.Height < 1 || int64(conf.Width)*int64(conf.Height) > imageUpscaleMaxPixels || (exact && (conf.Width != targetWidth || conf.Height != targetHeight)) || (!exact && (conf.Width > 4096 || conf.Height > 4096)) || (imageUpscaleTierEdge(size) > 0 && max(conf.Width, conf.Height) < imageUpscaleTierEdge(size)) {
		return nil, &ImageUpscaleError{Code: "response_dimensions"}
	}
	decoded, format, err := image.Decode(bytes.NewReader(data))
	if err != nil || format != "webp" || decoded.Bounds().Dx() != conf.Width || decoded.Bounds().Dy() != conf.Height {
		return nil, &ImageUpscaleError{Code: "response_decode"}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return decoded, nil
}

func imageUpscaleMultipart(encoded []byte, width, height int, quality ...string) (*bytes.Buffer, string, error) {
	return imageUpscaleMultipartSize(encoded, fmt.Sprintf("%dx%d", width, height), quality...)
}

func imageUpscaleMultipartSize(encoded []byte, size string, quality ...string) (*bytes.Buffer, string, error) {
	modelQuality := ""
	if len(quality) > 0 {
		modelQuality = quality[0]
	}
	return imageUpscaleMultipartOptions(encoded, "image/webp", ImageUpscaleOptions{Size: size, Quality: modelQuality})
}

func imageUpscaleMultipartOptions(encoded []byte, inputMIME string, options ImageUpscaleOptions) (*bytes.Buffer, string, error) {
	options, err := NormalizeImageUpscaleOptions(options)
	if err != nil {
		return nil, "", err
	}
	if options.Size == "" {
		return nil, "", &ImageUpscaleError{Code: "invalid_dimensions"}
	}
	if inputMIME != "image/png" && inputMIME != "image/jpeg" && inputMIME != "image/webp" {
		return nil, "", &ImageUpscaleError{Code: "input_mime"}
	}
	if len(encoded) > imageUpscaleMaxRequest {
		return nil, "", &ImageUpscaleError{Code: "request_limit"}
	}
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="image"; filename="image.%s"`, strings.TrimPrefix(inputMIME, "image/")))
	hdr.Set("Content-Type", inputMIME)
	part, err := writer.CreatePart(hdr)
	if err != nil {
		return nil, "", err
	}
	if _, err = part.Write(encoded); err != nil {
		return nil, "", err
	}
	for _, field := range [][2]string{
		{"size", options.Size}, {"quality", options.Quality},
		{"output_format", options.OutputFormat}, {"output_compression", strconv.Itoa(*options.OutputCompression)},
		{"background", options.Background},
	} {
		if err = writer.WriteField(field[0], field[1]); err != nil {
			return nil, "", err
		}
	}
	if options.Model != "" {
		if err = writer.WriteField("model", options.Model); err != nil {
			return nil, "", err
		}
	}
	if options.TextRestore == "auto" {
		if err = writer.WriteField("text_restore", options.TextRestore); err != nil {
			return nil, "", err
		}
	}
	if err = writer.Close(); err != nil {
		return nil, "", err
	}
	if body.Len() > imageUpscaleMaxRequest {
		return nil, "", &ImageUpscaleError{Code: "request_limit"}
	}
	return body, writer.FormDataContentType(), nil
}

// Parse RIFF chunks rather than searching compressed payload bytes for ANIM.
func staticImageUpscaleWebP(data []byte) bool {
	return staticImageUpscaleWebPWithinPixels(data, imageUpscaleMaxPixels)
}

func staticImageUpscaleWebPWithinPixels(data []byte, maxPixels int64) bool {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" || uint64(binary.LittleEndian.Uint32(data[4:8]))+8 != uint64(len(data)) {
		return false
	}
	frames := 0
	var dimensions image.Point
	checkSize := func(w, h int) bool {
		if w < 1 || h < 1 || int64(w) > maxPixels/int64(h) {
			return false
		}
		size := image.Pt(w, h)
		if dimensions != (image.Point{}) && dimensions != size {
			return false
		}
		dimensions = size
		return true
	}
	for off := 12; off < len(data); {
		if len(data)-off < 8 {
			return false
		}
		n := int64(binary.LittleEndian.Uint32(data[off+4 : off+8]))
		kind := string(data[off : off+4])
		start := off + 8
		if n > int64(len(data)-start) {
			return false
		}
		payload := data[start : start+int(n)]
		switch kind {
		case "ANIM", "ANMF":
			return false
		case "VP8X":
			if n != 10 || payload[0]&2 != 0 {
				return false
			}
			w := 1 + int(payload[4]) + int(payload[5])<<8 + int(payload[6])<<16
			h := 1 + int(payload[7]) + int(payload[8])<<8 + int(payload[9])<<16
			if !checkSize(w, h) {
				return false
			}
		case "VP8 ":
			frames++
			if n < 10 || payload[0]&1 != 0 || !bytes.Equal(payload[3:6], []byte{0x9d, 0x01, 0x2a}) {
				return false
			}
			if !checkSize(int(binary.LittleEndian.Uint16(payload[6:8])&0x3fff), int(binary.LittleEndian.Uint16(payload[8:10])&0x3fff)) {
				return false
			}
		case "VP8L":
			frames++
			if n < 5 || payload[0] != 0x2f {
				return false
			}
			bits := binary.LittleEndian.Uint32(payload[1:5])
			if !checkSize(1+int(bits&0x3fff), 1+int((bits>>14)&0x3fff)) {
				return false
			}
		}
		if frames > 1 {
			return false
		}
		off = start + int(n) + (int(n) & 1)
		if off > len(data) {
			return false
		}
	}
	return frames == 1
}

func imageUpscaleHTTPError(resp *http.Response) *ImageUpscaleError {
	// Only retain a bounded machine code, never untrusted free-form error text.
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var obj struct {
		Code  string `json:"code"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(data, &obj)
	code := obj.Code
	if code == "" {
		code = obj.Error.Code
	}
	safe := func(s string) string {
		if len(s) > 64 {
			return ""
		}
		for _, r := range s {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
				return ""
			}
		}
		return s
	}
	retry := ""
	if v := resp.Header.Get("Retry-After"); len(v) <= 64 {
		if _, err := strconv.ParseUint(v, 10, 32); err == nil {
			retry = v
		} else if _, err = http.ParseTime(v); err == nil {
			retry = v
		}
	}
	return &ImageUpscaleError{Code: "http_" + strconv.Itoa(resp.StatusCode), StatusCode: resp.StatusCode, RetryAfter: retry, Summary: safe(code)}
}

type ImageUpscaleHealth struct {
	Check      string          `json:"check"`
	OK         bool            `json:"ok"`
	StatusCode int             `json:"status_code"`
	Body       map[string]bool `json:"body"`
}

func (s *ImageUpscaleService) Health(ctx context.Context, check string) (*ImageUpscaleHealth, error) {
	if check != "healthz" && check != "readyz" {
		return nil, &ImageUpscaleError{Code: "invalid_check"}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cfg, err := s.credentials(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(cfg.ServiceURL, "/")+"/"+check, nil)
	if err != nil {
		return nil, &ImageUpscaleError{Code: "request"}
	}
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	client := imageUpscaleHTTPClient()
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return nil, &ImageUpscaleError{Code: "network"}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(data) > 4096 {
		return nil, &ImageUpscaleError{Code: "health_response"}
	}
	out := &ImageUpscaleHealth{Check: check, OK: resp.StatusCode == 200, StatusCode: resp.StatusCode, Body: map[string]bool{}}
	var raw map[string]json.RawMessage
	if json.Unmarshal(data, &raw) == nil {
		for _, key := range []string{"ok", "healthy", "ready"} {
			var v bool
			if value, ok := raw[key]; ok && json.Unmarshal(value, &v) == nil {
				out.Body[key] = v
			}
		}
	}
	if ok, exists := out.Body["ok"]; exists && !ok {
		out.OK = false
	}
	state := "healthy"
	if check == "readyz" {
		state = "ready"
	}
	if ready, exists := out.Body[state]; exists && !ready {
		out.OK = false
	}
	return out, nil
}
