package service

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"math"
	"math/bits"
	"net/http"

	"github.com/deepteams/webp"
	xdraw "golang.org/x/image/draw"
)

const (
	excelUploadMaxPixels      int64 = 178950000
	excelUploadMaxDimension         = 23168
	excelUploadMaxBytes       int64 = 25 * 1024 * 1024
	excelUploadEncodeAttempts       = 16
	// A finite source decoding rejection threshold, not an OOM guarantee:
	// decoders, scaling and encoding also allocate their own working buffers.
	excelReferenceMaxDecodePixels int64 = 256 * 1024 * 1024
)

// Plan the final canvas before allocating it. Division checks avoid overflowing
// width*height, including for malformed image headers.
func planExcelUploadDimensions(size image.Point) (image.Point, error) {
	if err := validateExcelReferenceDimensions(size.X, size.Y); err != nil {
		return image.Point{}, err
	}
	scale := math.Min(1, math.Min(float64(excelUploadMaxDimension)/float64(size.X), float64(excelUploadMaxDimension)/float64(size.Y)))
	if int64(size.X) > excelUploadMaxPixels/int64(size.Y) {
		scale = math.Min(scale, math.Sqrt(float64(excelUploadMaxPixels)/float64(size.X)/float64(size.Y)))
	}
	return image.Pt(max(1, int(math.Floor(float64(size.X)*scale))), max(1, int(math.Floor(float64(size.Y)*scale)))), nil
}

func excelCollageWebPOptions() *webp.EncoderOptions {
	return &webp.EncoderOptions{Quality: 90}
}

// Check arithmetic before decoding or allocating; this is not a pixel budget.
func validateExcelReferenceDimensions(width, height int) error {
	maxInt := int(^uint(0) >> 1)
	if width <= 0 || height <= 0 || width > maxInt/4/height {
		return fmt.Errorf("Excel reference image dimensions are invalid or overflow image storage")
	}
	return nil
}

func validateExcelSourceDecodeDimensions(width, height int) error {
	if err := validateExcelReferenceDimensions(width, height); err != nil {
		return err
	}
	if int64(width) > excelReferenceMaxDecodePixels/int64(height) {
		return fmt.Errorf("Excel reference image exceeds source decode limit of %d pixels", excelReferenceMaxDecodePixels)
	}
	return nil
}

// Pack in caller order using bottom-left placement. Candidate widths explore
// both compact rows and columns without rotating, cropping or reordering images.
func layoutExcelImageCollage(sizes []image.Point) ([]image.Rectangle, image.Point) {
	maxWidth, sumWidth, sumHeight, area := 1, 0, 0, 0
	maxInt := int(^uint(0) >> 1)
	if len(sizes) == 0 {
		return nil, image.Point{}
	}
	for _, s := range sizes {
		if validateExcelReferenceDimensions(s.X, s.Y) != nil || s.X > maxInt-sumWidth || s.Y > maxInt-sumHeight || s.X*s.Y > maxInt-area {
			return nil, image.Point{}
		}
		maxWidth = max(maxWidth, s.X)
		sumWidth += s.X
		sumHeight += s.Y
		area += s.X * s.Y
	}
	widths := []int{maxWidth, sumWidth, max(maxWidth, int(math.Sqrt(float64(area))))}
	for i := 1; i < 32; i++ {
		widths = append(widths, maxWidth+(sumWidth-maxWidth)/32*i+(sumWidth-maxWidth)%32*i/32)
	}
	var best []image.Rectangle
	var bounds image.Point
	bestScore := math.Inf(1)
	for _, width := range widths {
		placed := make([]image.Rectangle, 0, len(sizes))
		extent := image.Point{}
		for _, s := range sizes {
			xs := []int{0}
			for _, r := range placed {
				xs = append(xs, r.Max.X)
			}
			chosen := image.Rect(0, 0, s.X, s.Y)
			lowest := int(^uint(0) >> 1)
			for _, x := range xs {
				if x+s.X > width {
					continue
				}
				y := 0
				for _, r := range placed {
					if x < r.Max.X && x+s.X > r.Min.X {
						y = max(y, r.Max.Y)
					}
				}
				if y < lowest || (y == lowest && x < chosen.Min.X) {
					lowest = y
					chosen = image.Rect(x, y, x+s.X, y+s.Y)
				}
			}
			placed = append(placed, chosen)
			extent.X = max(extent.X, chosen.Max.X)
			extent.Y = max(extent.Y, chosen.Max.Y)
		}
		aspect := float64(max(extent.X, extent.Y)) / float64(min(extent.X, extent.Y))
		score := float64(extent.X) * float64(extent.Y) * math.Max(1, aspect/2)
		if score < bestScore {
			bestScore = score
			best = placed
			bounds = extent
		}
	}
	return best, bounds
}

// Only execution calls this function. Config-only admission never allocates a
// decoded image. One source is decoded at a time; all image storage stays in RAM.
func composeExcelImageUploads(uploads []OpenAIImagesUpload, maxBytes int64) (result OpenAIImagesUpload, err error) {
	// Go's unrecoverable process OOM remains a runtime boundary; ordinary image
	// allocation/codec panics are returned to the caller rather than escaping.
	defer func() {
		if recovered := recover(); recovered != nil {
			result = OpenAIImagesUpload{}
			err = fmt.Errorf("Excel reference collage allocation or codec failed: %v", recovered)
		}
	}()
	if len(uploads) < 1 || len(uploads) > 32 {
		return OpenAIImagesUpload{}, fmt.Errorf("Excel reference upload requires between 1 and 32 images")
	}
	sizes := make([]image.Point, len(uploads))
	for i, u := range uploads {
		c, _, err := image.DecodeConfig(bytes.NewReader(u.Data))
		if err != nil {
			return OpenAIImagesUpload{}, fmt.Errorf("Excel edit image %d: invalid image header", i+1)
		}
		if err := validateExcelSourceDecodeDimensions(c.Width, c.Height); err != nil {
			return OpenAIImagesUpload{}, fmt.Errorf("Excel edit image %d: %w", i+1, err)
		}
		sizes[i] = image.Pt(c.Width, c.Height)
	}
	rects, bounds := layoutExcelImageCollage(sizes)
	target, err := planExcelUploadDimensions(bounds)
	if err != nil {
		return OpenAIImagesUpload{}, err
	}
	canvas := image.NewRGBA(image.Rectangle{Max: target})
	for i, u := range uploads {
		r := scaleExcelCollageRectangle(rects[i], bounds, target)
		if r.Empty() {
			return OpenAIImagesUpload{}, fmt.Errorf("Excel reference image %d becomes too small after resizing", i+1)
		}
		if err := drawExcelCollageImage(canvas, r, sizes[i], u.Data); err != nil {
			return OpenAIImagesUpload{}, fmt.Errorf("Excel edit image %d: %w", i+1, err)
		}
	}
	data, err := encodeExcelUploadWithinLimit(canvas, maxBytes, encodeExcelUploadImage)
	if err != nil {
		return OpenAIImagesUpload{}, err
	}
	mediaType := http.DetectContentType(data)
	return OpenAIImagesUpload{FieldName: "image", FileName: "references." + excelPictureExtension(mediaType), ContentType: mediaType, Data: data}, nil
}

// Map shared edges identically so the original packing/order remains intact.
func scaleExcelCollageRectangle(rect image.Rectangle, original, target image.Point) image.Rectangle {
	coordinate := func(v, source, destination int) int {
		hi, lo := bits.Mul64(uint64(v), uint64(destination))
		q, _ := bits.Div64(hi, lo, uint64(source))
		return int(q)
	}
	x := func(v int) int { return coordinate(v, original.X, target.X) }
	y := func(v int) int { return coordinate(v, original.Y, target.Y) }
	return image.Rect(x(rect.Min.X), y(rect.Min.Y), x(rect.Max.X), y(rect.Max.Y))
}

func excelUploadUsesJPEG(size image.Point) bool {
	return size.X > webp.MaxDimension || size.Y > webp.MaxDimension
}

func encodeExcelUploadImage(out io.Writer, src image.Image, opts *webp.EncoderOptions) error {
	if !excelUploadUsesJPEG(src.Bounds().Size()) {
		return webp.Encode(out, src, opts)
	}
	// JPEG has no alpha channel. Composite a white background through a view
	// rather than allocating another full-size RGB canvas.
	return jpeg.Encode(out, excelJPEGImage{Image: src}, &jpeg.Options{Quality: int(opts.Quality)})
}

type excelJPEGImage struct{ image.Image }

func (img excelJPEGImage) At(x, y int) color.Color {
	r, g, b, a := img.Image.At(x, y).RGBA()
	white := uint32(65535) - a
	return color.RGBA64{R: uint16(r + white), G: uint16(g + white), B: uint16(b + white), A: 65535}
}

// Always perform one quality-90 encode, even for already-WebP inputs. A byte
// overflow only changes dimensions, never quality. The finite retry budget and
// final length check ensure no oversized payload can reach an upload request.
func encodeExcelUploadWithinLimit(src image.Image, maxBytes int64, encode func(io.Writer, image.Image, *webp.EncoderOptions) error) ([]byte, error) {
	if maxBytes <= 0 || maxBytes > excelUploadMaxBytes {
		maxBytes = excelUploadMaxBytes
	}
	for attempt := 0; attempt < excelUploadEncodeAttempts; attempt++ {
		var out bytes.Buffer
		if err := encode(&out, src, excelCollageWebPOptions()); err != nil {
			return nil, fmt.Errorf("Excel reference image encoding failed: %w", err)
		}
		if int64(out.Len()) <= maxBytes {
			return out.Bytes(), nil
		}
		size := src.Bounds().Size()
		scale := math.Min(0.9, math.Sqrt(float64(maxBytes)/float64(out.Len()))*0.95)
		target := image.Pt(max(1, int(float64(size.X)*scale)), max(1, int(float64(size.Y)*scale)))
		if target == size {
			break
		}
		resized := image.NewRGBA(image.Rectangle{Max: target})
		xdraw.CatmullRom.Scale(resized, resized.Bounds(), src, src.Bounds(), draw.Src, nil)
		src = resized
	}
	return nil, fmt.Errorf("Excel reference image cannot fit upload byte limit %d at quality 90", maxBytes)
}

// GIF decoders return the first frame's rectangle, which can occupy only part
// of the logical screen. A view preserves that offset without a second canvas.
type excelLogicalImage struct {
	image.Image
	screen image.Rectangle
}

func (img excelLogicalImage) Bounds() image.Rectangle { return img.screen }
func (img excelLogicalImage) At(x, y int) color.Color {
	if !image.Pt(x, y).In(img.Image.Bounds()) {
		return color.Transparent
	}
	return img.Image.At(x, y)
}

func drawExcelCollageImage(dst draw.Image, target image.Rectangle, original image.Point, data []byte) error {
	src, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("invalid image data")
	}
	screen := image.Rectangle{Max: original}
	if format == "gif" && src.Bounds().In(screen) {
		src = excelLogicalImage{Image: src, screen: screen}
	} else if src.Bounds().Size() != original {
		return fmt.Errorf("image dimensions differ from decoded header")
	}
	if original == target.Size() {
		draw.Draw(dst, target, src, src.Bounds().Min, draw.Src)
	} else {
		xdraw.CatmullRom.Scale(dst, target, src, src.Bounds(), draw.Src, nil)
	}
	return nil
}

func validateExcelReferenceImageBytes(data []byte) (config image.Config, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("Excel reference image allocation or codec failed: %v", recovered)
		}
	}()
	config, _, err = image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return image.Config{}, err
	}
	if err := validateExcelSourceDecodeDimensions(config.Width, config.Height); err != nil {
		return image.Config{}, err
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return image.Config{}, err
	}
	return config, nil
}
