package service

import (
	"bytes"
	"context"
	"image"
	"io"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"strconv"
	"time"
)

// Original input retains the existing 16 MP safety bound. A 2x response may
// contain four times as many pixels, including a legitimate 8192x8192 image.
const imageUpscaleMaxOriginalResponsePixels = 4 * imageUpscaleMaxPixels

// UpscaleBytes uploads and returns the exact encoded files. Decoding is used
// solely to validate bounded image payloads; pixels are never re-encoded or delivered.
func (s *ImageUpscaleService) UpscaleBytes(ctx context.Context, data []byte, options ImageUpscaleOptions) (*ImageUpscaleBytesResult, error) {
	started := time.Now()
	options, err := NormalizeImageUpscaleOptions(options)
	if err != nil {
		return nil, err
	}
	if options.Size == "" {
		return nil, &ImageUpscaleError{Code: "invalid_dimensions"}
	}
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
	if len(data) > imageUpscaleMaxRequest {
		return nil, &ImageUpscaleError{Code: "request_limit"}
	}
	source, err := inspectImageUpscaleBytes(data, imageUpscaleMaxPixels, "input")
	if err != nil {
		return nil, err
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
	body, contentType, err := imageUpscaleMultipartOptions(data, source.MIME, options)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	response, err := requestImageUpscale(ctx, cfg, body, contentType, "image/"+options.OutputFormat, started, options)
	if err != nil {
		return nil, err
	}
	result, err := inspectImageUpscaleBytes(response, imageUpscaleMaxOriginalResponsePixels, "response")
	if err != nil {
		return nil, err
	}
	if result.MIME != "image/"+options.OutputFormat {
		return nil, &ImageUpscaleError{Code: "response_mime"}
	}
	if !validImageUpscaleOriginalDimensions(options.Size, source.Width, source.Height, result.Width, result.Height) {
		return nil, &ImageUpscaleError{Code: "response_dimensions"}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func validImageUpscaleOriginalDimensions(size string, sw, sh, w, h int) bool {
	if w < 1 || h < 1 || int64(w) > imageUpscaleMaxOriginalResponsePixels/int64(h) {
		return false
	}
	if size == "auto" {
		return w == sw*2 && h == sh*2
	}
	if edge := imageUpscaleTierEdge(size); edge > 0 {
		// Tiers do not shrink a source that is already at or above the target edge.
		if max(sw, sh) >= edge {
			return w == sw && h == sh
		}
		if max(w, h) != edge || w < sw || h < sh {
			return false
		}
		// Permit the service's integer rounding of the proportional short edge.
		return math.Abs(float64(w)*float64(sh)-float64(h)*float64(sw)) <= float64(max(sw, sh))
	}
	tw, th, exact := openAIImageUpscaleTarget(size)
	return exact && w == tw && h == th
}

func inspectImageUpscaleBytes(data []byte, maxPixels int64, stage string) (*ImageUpscaleBytesResult, error) {
	format := ""
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte("\x89PNG\r\n\x1a\n")):
		format = "png"
		if !staticOpenAIProcessedPNG(data) {
			return nil, &ImageUpscaleError{Code: stage + "_animation"}
		}
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		format = "jpeg"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		format = "webp"
		if !staticImageUpscaleWebPWithinPixels(data, maxPixels) {
			return nil, &ImageUpscaleError{Code: stage + "_animation"}
		}
	default:
		return nil, &ImageUpscaleError{Code: stage + "_mime"}
	}
	config, decodedFormat, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || decodedFormat != format {
		return nil, &ImageUpscaleError{Code: stage + "_decode"}
	}
	if config.Width < 1 || config.Height < 1 || int64(config.Width) > maxPixels/int64(config.Height) {
		return nil, &ImageUpscaleError{Code: stage + "_pixels"}
	}
	// DecodeConfig only checks headers. Validate the complete compressed payload
	// after the pixel bound, then discard the decoded image and retain original bytes.
	decoded, decodedFormat, err := image.Decode(bytes.NewReader(data))
	if err != nil || decodedFormat != format || decoded.Bounds().Dx() != config.Width || decoded.Bounds().Dy() != config.Height {
		return nil, &ImageUpscaleError{Code: stage + "_decode"}
	}
	return &ImageUpscaleBytesResult{Data: data, MIME: "image/" + format, Width: config.Width, Height: config.Height}, nil
}

// requestImageUpscale is shared by both transfer modes: bounded body, independent
// credentials, no redirects, and no replayable POST or automatic retry.
func requestImageUpscale(ctx context.Context, cfg *ImageUpscaleSettings, body *bytes.Buffer, contentType, outputMIME string, started time.Time, options ImageUpscaleOptions) ([]byte, error) {
	if err := probeImageUpscaleBeforePost(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.ServiceURL+"/v1/upscale", body)
	if err != nil {
		return nil, &ImageUpscaleError{Code: "request"}
	}
	req.GetBody = nil
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	req.Header.Set("Accept", outputMIME)
	req.Header.Set("Content-Type", contentType)
	client := imageUpscaleHTTPClient()
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &ImageUpscaleError{Code: "network"}
	}
	defer resp.Body.Close()
	defer func() {
		attrs := []any{"status", resp.StatusCode, "total_ms", time.Since(started).Milliseconds()}
		if seconds, parseErr := strconv.ParseFloat(resp.Header.Get("X-Inference-Seconds"), 64); parseErr == nil && seconds >= 0 && !math.IsInf(seconds, 0) && !math.IsNaN(seconds) {
			attrs = append(attrs, "worker_inference_seconds", seconds)
		}
		if resp.StatusCode == http.StatusOK {
			switch status := resp.Header.Get("X-Text-Restore-Status"); status {
			case "off", "completed", "skipped":
				attrs = append(attrs, "text_restore_status", status)
			}
			for _, statistic := range [][2]string{{"X-Text-Restore-Rendered", "text_restore_rendered"}, {"X-Text-Restore-Skipped", "text_restore_skipped"}} {
				if count, parseErr := strconv.ParseUint(resp.Header.Get(statistic[0]), 10, 64); parseErr == nil {
					attrs = append(attrs, statistic[1], count)
				}
			}
		}
		slog.DebugContext(ctx, "image upscale dispatcher completed", attrs...)
	}()
	if resp.StatusCode != http.StatusOK {
		return nil, imageUpscaleHTTPError(resp)
	}
	if options.TextRestore == "auto" {
		switch resp.Header.Get("X-Text-Restore-Status") {
		case "completed", "skipped":
		default:
			return nil, &ImageUpscaleError{Code: "text_restore_status", StatusCode: resp.StatusCode}
		}
	}
	mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mt != outputMIME {
		return nil, &ImageUpscaleError{Code: "response_mime"}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, imageUpscaleMaxResponse+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &ImageUpscaleError{Code: "response_read"}
	}
	if len(data) > imageUpscaleMaxResponse {
		return nil, &ImageUpscaleError{Code: "response_limit"}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return data, nil
}
