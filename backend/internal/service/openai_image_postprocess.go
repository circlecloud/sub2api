package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/deepteams/webp"
	xdraw "golang.org/x/image/draw"
)

// SetOpenAIImageUpscalePolicy binds the effective request group, not account groups.
// Optional parameters are quality then target size; neither enables postprocessing.
func (task *OpenAIImageTask) SetOpenAIImageUpscalePolicy(groupID *int64, header string, parameterHeaders ...string) error {
	if task == nil {
		return nil
	}
	quality := ""
	if len(parameterHeaders) > 0 {
		quality = parameterHeaders[0]
	}
	normalizedQuality, err := NormalizeImageUpscaleQuality(quality)
	if err != nil {
		return err
	}
	size := ""
	if len(parameterHeaders) > 1 {
		size, err = NormalizeImageUpscaleSize(parameterHeaders[1])
		if err != nil {
			return err
		}
		task.imageUpscaleSize = size
	}
	task.imageUpscaleQuality = normalizedQuality
	task.imageUpscaleGroupID = cloneOpenAIImageInt64Ptr(groupID)
	task.imageUpscaleOverride = nil
	switch header {
	case "":
	case "true":
		value := true
		task.imageUpscaleOverride = &value
	case "false":
		value := false
		task.imageUpscaleOverride = &value
	default:
		return fmt.Errorf("invalid image_upscale: expected true or false")
	}
	return nil
}

// SetOpenAIImageUpscaleOptions applies encoding independently of enablement.
func (task *OpenAIImageTask) SetOpenAIImageUpscaleOptions(original bool, options ImageUpscaleOptions, explicitEncoding bool) error {
	if !original && explicitEncoding {
		return fmt.Errorf("image_upscale_original must be true for explicit output encoding parameters")
	}
	normalized, err := NormalizeImageUpscaleOptions(options)
	if err != nil {
		return err
	}
	if task != nil {
		task.imageUpscaleOriginal = original
		task.imageUpscaleOptions = normalized
		task.imageUpscaleOptions.OutputCompression = cloneOpenAIImageIntPtr(normalized.OutputCompression)
	}
	return nil
}

// IsOpenAIImageUpscaleHeader identifies gateway-only policy headers.
func IsOpenAIImageUpscaleHeader(key string) bool {
	switch strings.ToLower(key) {
	case "x-image-upscale", "x-image-upscale-model", "x-image-upscale-quality", "x-image-upscale-size", "x-image-upscale-original", "x-image-upscale-output-format", "x-image-upscale-output-compression", "x-image-upscale-background", "x-image-upscale-text-restore":
		return true
	}
	return false
}

// SetOpenAIImageUpscalePolicyHeaders validates presence before generation starts.
func (task *OpenAIImageTask) SetOpenAIImageUpscalePolicyHeaders(groupID *int64, headers http.Header) error {
	values := make(map[string]string)
	for key, entries := range headers {
		if !IsOpenAIImageUpscaleHeader(key) {
			continue
		}
		key = strings.ToLower(key)
		_, duplicate := values[key]
		if duplicate || len(entries) != 1 || entries[0] == "" || strings.TrimSpace(entries[0]) != entries[0] {
			return fmt.Errorf("invalid %s: expected a single nonempty value", strings.ReplaceAll(strings.TrimPrefix(key, "x-"), "-", "_"))
		}
		values[key] = entries[0]
	}
	if err := task.SetOpenAIImageUpscalePolicy(groupID, values["x-image-upscale"], values["x-image-upscale-quality"], values["x-image-upscale-size"]); err != nil {
		return err
	}
	original := false
	if value, exists := values["x-image-upscale-original"]; exists {
		if value != "true" && value != "false" {
			return fmt.Errorf("invalid image_upscale_original: expected true or false")
		}
		original = value == "true"
	}
	options := ImageUpscaleOptions{Quality: values["x-image-upscale-quality"], Size: values["x-image-upscale-size"], Model: values["x-image-upscale-model"], TextRestore: values["x-image-upscale-text-restore"], OutputFormat: values["x-image-upscale-output-format"], Background: values["x-image-upscale-background"]}
	if value, exists := values["x-image-upscale-output-compression"]; exists {
		compression, err := strconv.Atoi(value)
		if err != nil || strconv.Itoa(compression) != value {
			return fmt.Errorf("invalid image_upscale_output_compression: expected integer 0..100")
		}
		options.OutputCompression = &compression
	}
	_, formatSet := values["x-image-upscale-output-format"]
	_, compressionSet := values["x-image-upscale-output-compression"]
	_, backgroundSet := values["x-image-upscale-background"]
	return task.SetOpenAIImageUpscaleOptions(original, options, formatSet || compressionSet || backgroundSet)
}

// NormalizeImageUpscaleQuality is independent of image generation and encoding quality.
func NormalizeImageUpscaleQuality(quality string) (string, error) {
	quality = strings.TrimSpace(quality)
	if quality == "" {
		quality = "auto"
	}
	switch quality {
	case "auto", "low", "medium", "high":
		return quality, nil
	default:
		return "", fmt.Errorf("invalid image_upscale_quality: expected auto, low, medium or high")
	}
}

// NormalizeImageUpscaleSize preserves omission for legacy request-size inference.
func NormalizeImageUpscaleSize(size string) (string, error) {
	size = strings.ReplaceAll(strings.TrimSpace(size), "*", "x")
	if size == "" || size == "auto" || imageUpscaleTierEdge(size) > 0 {
		return size, nil
	}
	w, h, ok := openAIImageUpscaleTarget(size)
	if !ok {
		return "", fmt.Errorf("invalid image_upscale_size: expected auto, 1k, 2k, 4k or WIDTHxHEIGHT within 1..4096")
	}
	return fmt.Sprintf("%dx%d", w, h), nil
}

func (s *OpenAIGatewayService) SetImageUpscaleService(upscale *ImageUpscaleService) {
	if s != nil {
		s.imageUpscaleService = upscale
	}
}

type openAIImagePostProcessor struct {
	ctx           context.Context
	cancel        context.CancelFunc
	width, height int
	targetSize    string
	format        string
	compression   *int
	upscale       func(context.Context, image.Image, int, int) (image.Image, error)
	original      bool
	textRestore   bool
	upscaleBytes  func(context.Context, []byte) (*ImageUpscaleBytesResult, error)
	fetch         func(context.Context, string) (string, error)
	mu            sync.Mutex
	cache         map[[32]byte]OpenAIImageArtifact
	previewCache  map[[32]byte]OpenAIImageArtifact
	preview       *openAIImagePreviewEmitter
	terminalMu    sync.Mutex
	terminalErr   error
}

func imageUpscaleTierEdge(size string) int {
	switch strings.TrimSpace(size) {
	case "1k":
		return 1024
	case "2k":
		return 2048
	case "4k":
		return 4096
	default:
		return 0
	}
}

func openAIImageUpscaleTarget(size string) (int, int, bool) {
	parts := strings.Split(strings.ReplaceAll(strings.TrimSpace(size), "*", "x"), "x")
	if len(parts) != 2 {
		return 0, 0, false
	}
	w, e1 := strconv.Atoi(parts[0])
	h, e2 := strconv.Atoi(parts[1])
	return w, h, e1 == nil && e2 == nil && w > 0 && h > 0 && w <= 4096 && h <= 4096
}

// Resolve auto against the actual generated image before dispatcher input resizing.
// Explicit upscale sizes remain independent from the generation request.
func resolveOpenAIImageAutoUpscaleSize(size, requested string, width, height int) string {
	if size != "auto" || width <= 0 || height <= 0 {
		return size
	}
	if w, h, ok := openAIImageUpscaleTarget(requested); ok {
		ratioDelta := int64(width)*int64(h) - int64(height)*int64(w)
		if ratioDelta < 0 {
			ratioDelta = -ratioDelta
		}
		// Aspect-preserving generation may round either source dimension to an
		// integer pixel. Tolerate at most one source pixel, never a short dimension.
		if width < w || height < h || ratioDelta > int64(max(w, h)) {
			return fmt.Sprintf("%dx%d", w, h)
		}
	} else if edge := imageUpscaleTierEdge(requested); edge > 0 && max(width, height) < edge {
		return strings.TrimSpace(requested)
	}
	return size
}

func (s *OpenAIGatewayService) prepareOpenAIImagePostProcessor(ctx context.Context, account *Account, task *OpenAIImageTask) error {
	if task == nil {
		return nil
	}
	task.imagePostProcessor = nil
	if format := strings.ToLower(strings.TrimSpace(task.OutputFormat)); format == "gif" || format == "svg" {
		return nil
	}
	textRestore := task.imageUpscaleOptions.TextRestore == "auto"
	size := task.imageUpscaleSize
	if size == "" {
		size = task.imageInputSize()
	}
	if size == "" && textRestore {
		size = "auto"
	}
	w, h, ok := openAIImageUpscaleTarget(size)
	if !ok && imageUpscaleTierEdge(size) == 0 && !(size == "auto" && (task.imageUpscaleSize != "" || task.imageUpscaleOriginal || textRestore)) {
		if textRestore {
			return fmt.Errorf("image_upscale_text_restore auto requires a usable image upscale size")
		}
		return nil
	}
	enabled := imageUpscaleTierEdge(task.imageInputSize()) > 0
	if task.imageUpscaleOverride != nil {
		enabled = *task.imageUpscaleOverride
	} else if s.imageUpscaleService != nil && task.imageUpscaleGroupID != nil {
		settings, err := s.imageUpscaleService.Get(ctx)
		if err == nil && settings != nil {
			for _, id := range settings.EnabledGroupIDs {
				if id == *task.imageUpscaleGroupID {
					enabled = true
					break
				}
			}
		}
	}
	if !enabled {
		if textRestore {
			return fmt.Errorf("image_upscale_text_restore auto requires enabled image upscaling")
		}
		return nil
	}
	// Capture and validate only local configuration here. The request may still
	// generate successfully when optional remote postprocessing is unavailable.
	if s.imageUpscaleService != nil {
		settings, localErr := s.imageUpscaleService.credentials(ctx)
		if err := ctx.Err(); err != nil {
			return err
		}
		ctx = context.WithValue(ctx, imageUpscaleRequestProbeContextKey{}, &imageUpscaleRequestProbe{
			settings: settings, localErr: localErr, textRestore: textRestore,
		})
	}
	processorCtx, cancel := context.WithCancel(ctx)
	processor := &openAIImagePostProcessor{ctx: processorCtx, cancel: cancel, width: w, height: h, targetSize: size, format: task.OutputFormat, compression: cloneOpenAIImageIntPtr(task.OutputCompression), cache: make(map[[32]byte]OpenAIImageArtifact)}
	processor.original = task.imageUpscaleOriginal
	processor.textRestore = textRestore
	if s.imageUpscaleService != nil {
		requestedSize := task.imageInputSize()
		options := task.imageUpscaleOptions
		options.Size, options.Quality = size, task.imageUpscaleQuality
		processor.upscaleBytes = func(ctx context.Context, data []byte) (*ImageUpscaleBytesResult, error) {
			resolved := options
			if size == "auto" {
				if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
					resolved.Size = resolveOpenAIImageAutoUpscaleSize(size, requestedSize, cfg.Width, cfg.Height)
				}
			}
			return s.imageUpscaleService.UpscaleBytes(ctx, data, resolved)
		}
		processor.upscale = func(ctx context.Context, src image.Image, width, height int) (image.Image, error) {
			resolved := resolveOpenAIImageAutoUpscaleSize(size, requestedSize, src.Bounds().Dx(), src.Bounds().Dy())
			return s.imageUpscaleService.upscaleSizeWithOptions(ctx, src, ImageUpscaleOptions{Size: resolved, Quality: options.Quality, Model: options.Model, TextRestore: options.TextRestore})
		}
	}
	processor.fetch = func(ctx context.Context, url string) (string, error) {
		return s.fetchOpenAIImageURLBase64(ctx, account, url)
	}
	task.imagePostProcessor = processor
	return nil
}

// Process caches the final decision, including fallback, so repeated terminal
// representations never dispatch another upscale request. Usage belongs to the
// generated image and is deliberately not modified here.
func (p *openAIImagePostProcessor) Cancel() {
	if p != nil && p.cancel != nil {
		p.cancel()
	}
}

// Err reports failures that cannot be satisfied by retaining the source image.
// Optional probe, dispatcher and output-processing failures are not terminal.
func (p *openAIImagePostProcessor) Err() error {
	if p == nil {
		return nil
	}
	if p.ctx != nil {
		if err := p.ctx.Err(); err != nil {
			return err
		}
	}
	p.terminalMu.Lock()
	defer p.terminalMu.Unlock()
	return p.terminalErr
}

func (p *openAIImagePostProcessor) rejectOriginal(code string) error {
	if err := p.ctx.Err(); err != nil {
		return err
	}
	p.terminalMu.Lock()
	defer p.terminalMu.Unlock()
	if p.terminalErr == nil {
		p.terminalErr = &ImageUpscaleError{Code: "original_" + code}
	}
	return p.terminalErr
}

func (p *openAIImagePostProcessor) Process(original OpenAIImageArtifact) OpenAIImageArtifact {
	return p.ProcessWithPreview(original, nil)
}

func (p *openAIImagePostProcessor) ProcessWithPreview(original OpenAIImageArtifact, preview func(OpenAIImageArtifact)) OpenAIImageArtifact {
	if p == nil {
		return original
	}
	key := sha256.Sum256([]byte(original.B64JSON + "\x00" + original.URL))
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Err() != nil {
		return original
	}
	if cached, ok := p.cache[key]; ok {
		if source, exists := p.previewCache[key]; exists && preview != nil {
			source.sourceItemID, source.sourceOutputIndex = original.sourceItemID, original.sourceOutputIndex
			preview(source)
		}
		cached.sourceItemID, cached.sourceOutputIndex = original.sourceItemID, original.sourceOutputIndex
		cached.RevisedPrompt = original.RevisedPrompt
		return cached
	}
	var sourceEncoded string
	result, err := p.process(original, func(source OpenAIImageArtifact) {
		sourceEncoded = source.B64JSON
		recordAccountTestImageMetadata(p.ctx, source, key, "original")
		if p.previewCache == nil {
			p.previewCache = make(map[[32]byte]OpenAIImageArtifact)
		}
		p.previewCache[key] = source
		if preview != nil {
			preview(source)
		}
	})
	if err != nil {
		code, status := "local_processing", 0
		var upstreamErr *ImageUpscaleError
		if errors.As(err, &upstreamErr) {
			code, status = upstreamErr.Code, upstreamErr.StatusCode
		}
		slog.WarnContext(p.ctx, "image postprocessing retained original", "code", code, "status", status, "target_size", p.targetSize, "target_width", p.width, "target_height", p.height, "cancelled", p.ctx.Err() != nil)
	}
	if err == nil && sourceEncoded != "" && result.B64JSON != sourceEncoded {
		recordAccountTestImageMetadata(p.ctx, result, key, "upscaled")
	}
	if p.cache == nil {
		p.cache = make(map[[32]byte]OpenAIImageArtifact)
	}
	p.cache[key] = result
	return result
}

func (p *openAIImagePostProcessor) process(original OpenAIImageArtifact, preview func(OpenAIImageArtifact)) (OpenAIImageArtifact, error) {
	if err := p.ctx.Err(); err != nil {
		return original, err
	}
	encoded, _ := extractOpenAIImageArtifactBase64(original)
	if encoded == "" && original.URL != "" && p.fetch != nil {
		var err error
		encoded, err = p.fetch(p.ctx, original.URL)
		if err != nil {
			return original, p.rejectOriginal("fetch")
		}
	}
	if encoded == "" {
		return original, p.rejectOriginal("missing")
	}
	maxBytes := imageUpscaleMaxResponse
	if p.original {
		maxBytes = imageUpscaleMaxRequest
	}
	if len(encoded) > maxBytes*4/3+4 {
		return original, p.rejectOriginal("limit")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return original, p.rejectOriginal("base64")
	}
	if len(data) > maxBytes {
		return original, p.rejectOriginal("limit")
	}
	cfg, sourceFormat, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return original, p.rejectOriginal("decode")
	}
	// Bound dimensions before any complete pixel decode, including original-byte
	// mode. The dispatcher input and the fallback obey the same 16 MP safety cap.
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 16384 || cfg.Height > 16384 || int64(cfg.Width)*int64(cfg.Height) > imageUpscaleMaxPixels {
		return original, p.rejectOriginal("pixels")
	}
	if sourceFormat != "png" && sourceFormat != "jpeg" && sourceFormat != "webp" {
		return original, p.rejectOriginal("format")
	}
	// Animated WebP and APNG are not static dispatcher inputs.
	if sourceFormat == "webp" && !staticImageUpscaleWebP(data) {
		return original, p.rejectOriginal("animation")
	}
	if sourceFormat == "png" && !staticOpenAIProcessedPNG(data) {
		return original, p.rejectOriginal("animation")
	}
	if err := p.ctx.Err(); err != nil {
		return original, err
	}
	decoded, decodedFormat, err := image.Decode(bytes.NewReader(data))
	if err != nil || decodedFormat != sourceFormat || decoded == nil || decoded.Bounds().Dx() != cfg.Width || decoded.Bounds().Dy() != cfg.Height {
		return original, p.rejectOriginal("decode")
	}
	// Keep verified downloaded bytes available for inline fallback as well as URL
	// delivery; dispatcher failure must not turn a usable original into an error.
	if original.B64JSON == "" {
		original.B64JSON = encoded
	}
	// Delivery describes verified bytes, never an untrusted upstream declaration.
	// Width/Height remain untouched because they carry upstream accounting facts.
	original.OutputFormat = sourceFormat
	original.MIMEType = "image/" + sourceFormat
	if err := p.ctx.Err(); err != nil {
		return original, err
	}
	if p.original {
		if preview != nil {
			preview(original)
			if err := p.ctx.Err(); err != nil {
				return original, err
			}
		}
		if p.upscaleBytes == nil {
			return original, fmt.Errorf("image upscale service unavailable")
		}
		output, err := p.upscaleBytes(p.ctx, data)
		if err != nil {
			return original, err
		}
		if err := p.ctx.Err(); err != nil {
			return original, err
		}
		if output == nil || len(output.Data) == 0 {
			return original, fmt.Errorf("empty image upscale output")
		}
		result := original
		result.B64JSON = base64.StdEncoding.EncodeToString(output.Data)
		result.URL, result.PublicURL = "", ""
		result.MIMEType = output.MIME
		result.OutputFormat = strings.TrimPrefix(output.MIME, "image/")
		result.outputSize = fmt.Sprintf("%dx%d", output.Width, output.Height)
		return result, nil
	}
	if !p.textRestore {
		if edge := imageUpscaleTierEdge(p.targetSize); edge > 0 && max(cfg.Width, cfg.Height) >= edge {
			return original, nil
		}
		if cfg.Width == p.width && cfg.Height == p.height {
			return original, nil
		}
	}
	if preview != nil {
		preview(original)
		if err := p.ctx.Err(); err != nil {
			return original, err
		}
	}
	var output image.Image
	if !p.textRestore && p.width > 0 && p.height > 0 && p.width <= cfg.Width && p.height <= cfg.Height {
		progress := newImageProgressReporter(p.ctx)
		if err := progress.startStage("正在调整图片尺寸"); err != nil {
			return original, err
		}
		output = fitOpenAIImageCanvas(decoded, p.width, p.height)
		if err := progress.Completed(); err != nil {
			return original, err
		}
	} else {
		if p.upscale == nil {
			return original, fmt.Errorf("image upscale service unavailable")
		}
		output, err = p.upscale(p.ctx, decoded, p.width, p.height)
		if err != nil {
			return original, err
		}
	}
	if err := p.ctx.Err(); err != nil {
		return original, err
	}
	if output == nil || (p.width > 0 && (output.Bounds().Dx() != p.width || output.Bounds().Dy() != p.height)) {
		return original, fmt.Errorf("image upscale output dimensions mismatch")
	}
	format := strings.ToLower(strings.TrimSpace(p.format))
	if format == "" {
		format = sourceFormat
	}
	if format == "jpg" {
		format = "jpeg"
	}
	payload, err := encodeOpenAIProcessedImage(output, format, p.compression)
	if err != nil {
		return original, err
	}
	result := original
	result.B64JSON = base64.StdEncoding.EncodeToString(payload)
	result.URL, result.PublicURL = "", ""
	result.MIMEType, result.OutputFormat = "image/"+format, format
	result.outputSize = fmt.Sprintf("%dx%d", output.Bounds().Dx(), output.Bounds().Dy())
	// Width/Height are upstream token-accounting metadata, not delivery metadata.
	return result, nil
}

func staticOpenAIProcessedPNG(data []byte) bool {
	if len(data) < 8 {
		return false
	}
	for offset := 8; offset < len(data); {
		if len(data)-offset < 12 {
			return false
		}
		length := uint64(binary.BigEndian.Uint32(data[offset : offset+4]))
		if length+12 > uint64(len(data)-offset) {
			return false
		}
		if string(data[offset+4:offset+8]) == "acTL" {
			return false
		}
		offset += int(length) + 12
	}
	return true
}

func fitOpenAIImageCanvas(src image.Image, width, height int) image.Image {
	bounds := src.Bounds()
	w, h := width, height
	if int64(width)*int64(bounds.Dy()) <= int64(height)*int64(bounds.Dx()) {
		h = max(1, int(int64(bounds.Dy())*int64(width)/int64(bounds.Dx())))
	} else {
		w = max(1, int(int64(bounds.Dx())*int64(height)/int64(bounds.Dy())))
	}
	dst := image.NewNRGBA(image.Rect(0, 0, width, height))
	target := image.Rect((width-w)/2, (height-h)/2, (width-w)/2+w, (height-h)/2+h)
	xdraw.CatmullRom.Scale(dst, target, src, bounds, draw.Src, nil)
	return dst
}

func openAIImageArtifactDeliverySize(task *OpenAIImageTask, artifact OpenAIImageArtifact) string {
	if size := strings.TrimSpace(artifact.outputSize); size != "" {
		return size
	}
	if size := detectOpenAIImageResultSize(artifact.B64JSON); size != "" {
		return size
	}
	if task != nil {
		return strings.TrimSpace(task.Size)
	}
	return ""
}

func encodeOpenAIProcessedImage(src image.Image, format string, compression *int) ([]byte, error) {
	quality := 100
	if compression != nil {
		quality = *compression
	}
	if quality < 0 || quality > 100 {
		return nil, fmt.Errorf("invalid image compression")
	}
	var out bytes.Buffer
	var err error
	switch format {
	case "png":
		err = png.Encode(&out, src)
	case "jpeg":
		canvas := image.NewRGBA(src.Bounds())
		draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
		draw.Draw(canvas, canvas.Bounds(), src, src.Bounds().Min, draw.Over)
		err = jpeg.Encode(&out, canvas, &jpeg.Options{Quality: max(quality, 1)})
	case "webp":
		err = webp.Encode(&out, src, &webp.EncoderOptions{Quality: float32(quality), AlphaQuality: 100})
	default:
		err = fmt.Errorf("unsupported image output format")
	}
	return out.Bytes(), err
}
