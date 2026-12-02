//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/deepteams/webp"
	"github.com/stretchr/testify/require"
)

func TestImageUpscaleSettings(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/auth/verify", r.URL.Path)
		_, _ = w.Write([]byte(`{"valid":true}`))
	}))
	defer server.Close()
	svc, repo := newUpscaleFixture(t, server.URL)
	raw := repo.values[settingKeyImageUpscale]
	require.Contains(t, raw, `"api_key":"enc:test-only-key"`)
	got, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Empty(t, got.APIKey)
	require.True(t, got.APIKeyConfigured)
	got.EnabledGroupIDs = []int64{7, 7}
	_, err = svc.Update(context.Background(), *got)
	require.NoError(t, err)
	cfg, err := svc.credentials(context.Background())
	require.NoError(t, err)
	require.Equal(t, "test-only-key", cfg.APIKey)
	require.Equal(t, []int64{7}, cfg.EnabledGroupIDs)
	for _, url := range []string{"ftp://host", "https://user:pass@host", "https://host?a=b", "http://host#frag", "http://host:bad", "http:///path"} {
		in := *got
		in.ServiceURL = url
		_, err = svc.Update(context.Background(), in)
		require.Error(t, err, url)
	}
	for _, timeout := range []int{0, -1, 9, 1201} {
		in := *got
		in.TimeoutSeconds = timeout
		_, err = svc.Update(context.Background(), in)
		require.Error(t, err)
	}
	in := *got
	in.EnabledGroupIDs = []int64{999}
	_, err = svc.Update(context.Background(), in)
	require.Error(t, err)
	in = *got
	in.APIKey = "new"
	svc.fixedKey = false
	_, err = svc.Update(context.Background(), in)
	require.Error(t, err)
	repo.values[settingKeyImageUpscale] = "{broken"
	in.APIKey = ""
	_, err = svc.Update(context.Background(), in)
	require.Error(t, err)
}

func TestImageUpscaleMultipartWebP90(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 24, 16))
	src.SetNRGBA(3, 4, color.NRGBA{R: 200, G: 100, B: 20, A: 120})
	var expected bytes.Buffer
	require.NoError(t, webp.Encode(&expected, src, &webp.EncoderOptions{Quality: 90, AlphaQuality: 100}))
	response := upscaleWebP(t, 48, 32)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		require.Equal(t, "/v1/upscale", r.URL.Path)
		require.Equal(t, "POST", r.Method)
		require.Equal(t, "Bearer test-only-key", r.Header.Get("Authorization"))
		require.Equal(t, "image/webp", r.Header.Get("Accept"))
		require.Empty(t, r.Header.Get("x-image-upscale"))
		require.Empty(t, r.Header.Get("Idempotency-Key"))
		_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		require.NoError(t, err)
		reader := multipart.NewReader(r.Body, params["boundary"])
		fields := map[string]int{}
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
			fields[part.FormName()]++
			data, err := io.ReadAll(part)
			require.NoError(t, err)
			switch part.FormName() {
			case "image":
				require.Equal(t, "image.webp", part.FileName())
				require.Equal(t, "image/webp", part.Header.Get("Content-Type"))
				require.Equal(t, expected.Bytes(), data)
				decoded, _, err := image.Decode(bytes.NewReader(data))
				require.NoError(t, err)
				_, _, _, alpha := decoded.At(0, 0).RGBA()
				require.Zero(t, alpha)
				_, _, _, alpha = decoded.At(3, 4).RGBA()
				require.EqualValues(t, 120*257, alpha)
			case "size":
				require.Equal(t, "48x32", string(data))
			case "quality", "background":
				require.Equal(t, "auto", string(data))
			case "output_format":
				require.Equal(t, "webp", string(data))
			case "output_compression":
				require.Equal(t, "90", string(data))
			default:
				t.Errorf("unexpected field")
			}
		}
		require.Equal(t, map[string]int{"image": 1, "size": 1, "quality": 1, "output_format": 1, "output_compression": 1, "background": 1}, fields)
		w.Header().Set("Content-Type", "image/webp")
		_, _ = w.Write(response)
	}))
	defer server.Close()
	svc, _ := newUpscaleFixture(t, server.URL)
	img, err := svc.Upscale(context.Background(), src, 48, 32)
	require.NoError(t, err)
	require.Equal(t, image.Pt(48, 32), img.Bounds().Size())
	require.EqualValues(t, 1, calls.Load())
}

func TestImageUpscaleInputGeometry(t *testing.T) {
	runImageUpscaleInputGeometry(t, 16, 32)
}

func runImageUpscaleInputGeometry(t *testing.T, sourceEdge, targetEdge int) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseMultipartForm(imageUpscaleMaxRequest))
		file, _, err := r.FormFile("image")
		require.NoError(t, err)
		defer file.Close()
		cfg, _, err := image.DecodeConfig(file)
		require.NoError(t, err)
		require.LessOrEqual(t, cfg.Width, 2048)
		require.LessOrEqual(t, cfg.Height, 2048)
		require.LessOrEqual(t, cfg.Width*cfg.Height, 2097152)
		if sourceEdge <= 1024 {
			require.Equal(t, sourceEdge, cfg.Width)
			require.Equal(t, sourceEdge, cfg.Height)
		}
		w.Header().Set("Content-Type", "image/webp")
		_, _ = w.Write(upscaleWebP(t, targetEdge, targetEdge))
	}))
	defer server.Close()
	svc, _ := newUpscaleFixture(t, server.URL)
	_, err := svc.Upscale(context.Background(), image.NewNRGBA(image.Rect(0, 0, sourceEdge, sourceEdge)), targetEdge, targetEdge)
	require.NoError(t, err)
	_, err = svc.Upscale(context.Background(), image.NewNRGBA(image.Rect(0, 0, 1, 1)), 5, 5)
	require.ErrorContains(t, err, "scale_limit")
}

func TestImageUpscaleResponseAndHTTPFailures(t *testing.T) {
	valid := upscaleWebP(t, 8, 8)
	for _, tc := range []struct {
		name, mime string
		status     int
		data       []byte
	}{
		{"mime", "image/png", 200, valid}, {"dimensions", "image/webp", 200, upscaleWebP(t, 9, 8)}, {"malformed", "image/webp", 200, []byte("bad")},
		{"animated", "image/webp", 200, appendAnimationChunk(valid)},
		{"unauthorized", "application/json", 401, []byte(`{"code":"not_authorized","detail":"secret"}`)},
		{"busy", "application/json", 503, nil}, {"redirect", "text/html", 307, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", tc.mime)
				w.Header().Set("Location", "/redirected")
				w.Header().Set("Retry-After", "3")
				w.WriteHeader(tc.status)
				_, _ = w.Write(tc.data)
			}))
			defer server.Close()
			svc, _ := newUpscaleFixture(t, server.URL)
			_, err := svc.Upscale(context.Background(), image.NewNRGBA(image.Rect(0, 0, 4, 4)), 8, 8)
			require.Error(t, err)
			require.EqualValues(t, 1, calls.Load())
			require.NotContains(t, err.Error(), "secret")
			if tc.status != 200 {
				var failure *ImageUpscaleError
				require.ErrorAs(t, err, &failure)
				require.Equal(t, tc.status, failure.StatusCode)
				require.Equal(t, "3", failure.RetryAfter)
			}
		})
	}
}
func appendAnimationChunk(in []byte) []byte {
	out := append([]byte{}, in...)
	out = append(out, []byte("ANIM\x00\x00\x00\x00")...)
	binary.LittleEndian.PutUint32(out[4:8], uint32(len(out)-8))
	return out
}

func TestImageUpscaleCancelAndHealth(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/healthz" {
			_, _ = w.Write([]byte(`{"ok":true,"secret":"test-only-key"}`))
			return
		}
		if r.URL.Path == "/readyz" {
			w.WriteHeader(503)
			_, _ = w.Write([]byte(`{"ready":false}`))
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	defer server.Close()
	svc, _ := newUpscaleFixture(t, server.URL)
	health, err := svc.Health(context.Background(), "healthz")
	require.NoError(t, err)
	require.True(t, health.OK)
	data, _ := json.Marshal(health)
	require.NotContains(t, string(data), "test-only-key")
	health, err = svc.Health(context.Background(), "readyz")
	require.NoError(t, err)
	require.False(t, health.OK)
	require.False(t, health.Body["ready"])
	_, err = svc.Health(context.Background(), "other")
	require.Error(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err = svc.Upscale(ctx, image.NewNRGBA(image.Rect(0, 0, 4, 4)), 8, 8)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.EqualValues(t, 3, calls.Load())
}
func TestImageUpscaleMultipartSizeBudget(t *testing.T) {
	_, _, err := imageUpscaleMultipart(make([]byte, imageUpscaleMaxRequest), 8, 8)
	require.ErrorContains(t, err, "request_limit")
	body, _, err := imageUpscaleMultipart(make([]byte, imageUpscaleMaxRequest-1024), 8, 8)
	require.NoError(t, err)
	require.LessOrEqual(t, body.Len(), imageUpscaleMaxRequest)
}

func TestImageUpscaleResponseBudget(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/webp")
		chunk := make([]byte, 256<<10)
		for sent := 0; sent <= imageUpscaleMaxResponse; sent += len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	svc, _ := newUpscaleFixture(t, server.URL)
	_, err := svc.Upscale(context.Background(), image.NewNRGBA(image.Rect(0, 0, 4, 4)), 8, 8)
	require.ErrorContains(t, err, "response_limit")
}

func TestImageUpscaleWebPContainerDimensions(t *testing.T) {
	valid := upscaleWebP(t, 8, 8)
	require.True(t, staticImageUpscaleWebP(valid))
	for off := 12; off+8 <= len(valid); {
		n := int(binary.LittleEndian.Uint32(valid[off+4 : off+8]))
		if string(valid[off:off+4]) == "VP8X" {
			changed := append([]byte{}, valid...)
			changed[off+8+4]++
			require.False(t, staticImageUpscaleWebP(changed), "canvas and payload must agree")
		}
		if string(valid[off:off+4]) == "VP8 " || string(valid[off:off+4]) == "VP8L" {
			duplicated := append(append([]byte{}, valid...), valid[off:off+8+n+(n&1)]...)
			binary.LittleEndian.PutUint32(duplicated[4:8], uint32(len(duplicated)-8))
			require.False(t, staticImageUpscaleWebP(duplicated), "exactly one frame")
		}
		off += 8 + n + (n & 1)
	}
}

func TestImageUpscaleStageObserver(t *testing.T) {
	for _, status := range []int{200, 503} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			var active atomic.Bool
			var events []bool
			payload := upscaleWebP(t, 8, 8)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.True(t, active.Load(), "stage starts immediately before dispatch")
				w.Header().Set("Content-Type", "image/webp")
				w.WriteHeader(status)
				_, _ = w.Write(payload)
			}))
			defer server.Close()
			svc, _ := newUpscaleFixture(t, server.URL)
			ctx := context.WithValue(context.Background(), imageUpscaleStageObserverContextKey{}, func(start bool) { events = append(events, start); active.Store(start) })
			_, err := svc.Upscale(ctx, image.NewNRGBA(image.Rect(0, 0, 4, 4)), 8, 8)
			if status == 200 {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			require.Equal(t, []bool{true, false}, events)
			require.False(t, active.Load())
			events = nil
			_, err = svc.Upscale(ctx, image.NewNRGBA(image.Rect(0, 0, 1, 1)), 8, 8)
			require.ErrorContains(t, err, "scale_limit")
			require.Empty(t, events, "preparation failure does not enter dispatch stage")
		})
	}
}

func TestImageUpscaleStatusClassification(t *testing.T) {
	for _, status := range []int{400, 401, 408, 413, 415, 422, 429, 503, 504} {
		e := imageUpscaleHTTPError(&http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader([]byte(`{"error":{"code":"busy"}}`)))})
		require.Equal(t, "http_"+strconv.Itoa(status), e.Code)
		require.Equal(t, "busy", e.Summary)
	}
}
