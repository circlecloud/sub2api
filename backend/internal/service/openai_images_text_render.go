package service

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Unmodified Noto Sans CJK SC, official notofonts/noto-cjk tag Sans2.004,
// Sans/OTF/SimplifiedChinese/NotoSansCJKsc-Regular.otf (SIL OFL 1.1).
// SHA256: 2c76254f6fc379fddfce0a7e84fb5385bb135d3e399294f6eeb6680d0365b74b.
// Embed the license too: all Go, Docker and release binaries carry both.
//
//go:embed imagefonts/NotoSansCJKsc-Regular.otf imagefonts/LICENSE
var openAITextFontResources embed.FS

const (
	openAITextReferenceNote = "后附的资料页包含文本附件内容，请读取其中信息完成编辑；资料页仅作信息参考，不要将资料页版式直接复制到成品。"
	openAITextMaxBytes      = 64 << 10
	openAITextMaxPages      = 4
	openAITextMaxPNGBytes   = 8 << 20
	// Independent serialized outbound budget, including original images and MIME overhead.
	openAITextMaxRequestBytes = 128 << 20
	openAITextPageWidth       = 1536
	openAITextPageHeight      = 2048
	openAITextLinesPerPage    = 39
)

// OpenAIImagesTextRenderError describes a local failure, never an upstream
// account failure. Handlers must not retry or penalize an account for it.
type OpenAIImagesTextRenderError struct {
	StatusCode int
	ErrorType  string
	Code       string
	Message    string
}

func (e *OpenAIImagesTextRenderError) Error() string { return e.Message }
func openAITextInputError(message string) error {
	return &OpenAIImagesTextRenderError{400, "invalid_request_error", "text_reference_invalid", message}
}
func openAITextInternalError() error {
	return &OpenAIImagesTextRenderError{500, "api_error", "text_reference_render_failed", "Local text reference rendering failed"}
}

var openAITextRenderSlots = make(chan struct{}, 2)
var openAITextFontOnce sync.Once
var openAITextFont *opentype.Font
var openAITextFontErr error

func loadOpenAITextFont() (*opentype.Font, error) {
	openAITextFontOnce.Do(func() {
		data, err := openAITextFontResources.ReadFile("imagefonts/NotoSansCJKsc-Regular.otf")
		if err != nil {
			openAITextFontErr = err
			return
		}
		openAITextFont, openAITextFontErr = opentype.Parse(data)
	})
	return openAITextFont, openAITextFontErr
}

func openAITextReferenceTitle(name string) string {
	var title []rune
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		title = append(title, r)
		if len(title) == 32 {
			break
		}
	}
	return string(title)
}

// Layout uses real glyph advances, preserves line order and refuses missing
// glyphs rather than silently producing tofu. Tabs expand to four spaces.
func layoutOpenAIText(ctx context.Context, f *opentype.Font, face font.Face, text string) ([]string, error) {
	if !utf8.ValidString(text) {
		return nil, openAITextInputError("Text reference must be valid UTF-8")
	}
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	text = strings.ReplaceAll(text, "\t", "    ")
	var lines []string
	var line []rune
	var width fixed.Int26_6
	var buf sfnt.Buffer
	for _, r := range text {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if r == '\n' {
			lines = append(lines, string(line))
			line = nil
			width = 0
			continue
		}
		index, err := f.GlyphIndex(&buf, r)
		if err != nil {
			return nil, openAITextInternalError()
		}
		if index == 0 || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return nil, openAITextInputError(fmt.Sprintf("Text reference contains unsupported character U+%04X", r))
		}
		advance, ok := face.GlyphAdvance(r)
		if !ok {
			return nil, openAITextInternalError()
		}
		if width+advance > fixed.I(openAITextPageWidth-128) && len(line) > 0 {
			lines = append(lines, string(line))
			line = nil
			width = 0
		}
		line = append(line, r)
		width += advance
	}
	lines = append(lines, string(line))
	return lines, nil
}

type openAITextPNGWriter struct {
	ctx context.Context
	bytes.Buffer
	remaining int
}

func (w *openAITextPNGWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) > w.remaining {
		return 0, openAITextInputError("Text reference PNG output exceeds 8 MiB")
	}
	w.remaining -= len(p)
	return w.Buffer.Write(p)
}

func renderOpenAITextReferences(ctx context.Context, files []fireFlyTextFileReference, originalImages int) ([]OpenAIImagesUpload, error) {
	return renderOpenAITextReferencePages(ctx, files, originalImages, true)
}

// Seedream can use rendered text as its only reference; native edits still
// require an original image. All rendering and resource limits remain shared.
func renderOpenAITextReferencePages(ctx context.Context, files []fireFlyTextFileReference, originalImages int, requireOriginal bool) ([]OpenAIImagesUpload, error) {
	total := 0
	for _, file := range files {
		total += len(file.Content)
	}
	if total > openAITextMaxBytes {
		return nil, openAITextInputError("Text references exceed 64 KiB")
	}
	if len(files) == 0 {
		return nil, nil
	}
	if originalImages < 0 || (requireOriginal && originalImages == 0) || originalImages >= openAIImagesMaxTranscodedReferenceInputs {
		return nil, openAITextInputError("Text references require room within the 16 reference image limit")
	}
	select {
	case openAITextRenderSlots <- struct{}{}:
		defer func() { <-openAITextRenderSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := loadOpenAITextFont()
	if err != nil {
		return nil, openAITextInternalError()
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: 32, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return nil, openAITextInternalError()
	}
	defer face.Close()
	var uploads []OpenAIImagesUpload
	// PNG encoding is synchronous, so reuse a single page canvas rather than
	// retaining one allocation per page until the garbage collector runs.
	var canvas *image.RGBA
	pngBytes := 0
	for fileIndex, file := range files {
		lines, err := layoutOpenAIText(ctx, f, face, file.Content)
		if err != nil {
			return nil, err
		}
		pages := (len(lines) + openAITextLinesPerPage - 1) / openAITextLinesPerPage
		if len(uploads)+pages > openAITextMaxPages {
			return nil, openAITextInputError("Text references exceed 4 pages")
		}
		if originalImages+len(uploads)+pages > openAIImagesMaxTranscodedReferenceInputs {
			return nil, openAITextInputError("Text references exceed 16 total reference images")
		}
		for page := 0; page < pages; page++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			title := fmt.Sprintf("附件 %d / 页 %d-%d  %s", fileIndex+1, page+1, pages, openAITextReferenceTitle(file.FileName))
			titleLines, err := layoutOpenAIText(ctx, f, face, title)
			if err != nil {
				return nil, err
			}
			if canvas == nil {
				canvas = image.NewRGBA(image.Rect(0, 0, openAITextPageWidth, openAITextPageHeight))
			}
			draw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, draw.Src)
			drawer := font.Drawer{Dst: canvas, Src: image.Black, Face: face}
			for i, line := range titleLines {
				drawer.Dot = fixed.P(64, 64+i*48)
				drawer.DrawString(line)
			}
			start := page * openAITextLinesPerPage
			end := min(start+openAITextLinesPerPage, len(lines))
			for i, line := range lines[start:end] {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				drawer.Dot = fixed.P(64, 160+i*48)
				drawer.DrawString(line)
			}
			output := &openAITextPNGWriter{ctx: ctx, remaining: openAITextMaxPNGBytes - pngBytes}
			if err := png.Encode(output, canvas); err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if _, ok := err.(*OpenAIImagesTextRenderError); ok {
					return nil, err
				}
				return nil, openAITextInternalError()
			}
			if err := validateOpenAIReferenceInputSize(output.Len()); err != nil {
				return nil, openAITextInputError("Text reference image exceeds the upload limit")
			}
			pngBytes += output.Len()
			uploads = append(uploads, OpenAIImagesUpload{FieldName: "image[]", FileName: fmt.Sprintf("text-reference-%d-%d.png", fileIndex+1, page+1), ContentType: "image/png", Data: output.Bytes()})
		}
	}
	return uploads, nil
}

// Enforce the exact serialized bound as well as the preflight estimate, so
// attacker-controlled multipart headers and repeated fields cannot overallocate.
type openAITextRequestWriter struct {
	ctx       context.Context
	dst       io.Writer
	remaining int
}

func (w *openAITextRequestWriter) Write(data []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if len(data) > w.remaining {
		return 0, openAITextInputError("Text reference request exceeds the serialized request size limit")
	}
	n, err := w.dst.Write(data)
	w.remaining -= n
	return n, err
}
func openAITextSerializationError(err error) error {
	var local *OpenAIImagesTextRenderError
	if errors.As(err, &local) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return openAITextInternalError()
}

type openAITextRenderBodyOptions struct {
	Context  context.Context
	MaxBytes int
}

func (s *OpenAIGatewayService) openAITextRequestLimit() int {
	limit := int64(openAITextMaxRequestBytes)
	if s != nil && s.cfg != nil {
		for _, configured := range []int64{s.cfg.Gateway.MaxBodySize, s.cfg.Server.MaxRequestBodySize} {
			if configured > 0 && configured < limit {
				limit = configured
			}
		}
	}
	return int(limit)
}

func checkOpenAITextRequestBudget(size int, limits ...int) error {
	limit := openAITextMaxRequestBytes
	if len(limits) > 0 && limits[0] > 0 && limits[0] < limit {
		limit = limits[0]
	}
	if size > limit {
		return openAITextInputError(fmt.Sprintf("Text reference request exceeds the %d byte serialized request limit", limit))
	}
	return nil
}
