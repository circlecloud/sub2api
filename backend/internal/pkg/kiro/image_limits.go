package kiro

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"

	webpenc "github.com/deepteams/webp"
	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

// kiroMaxImageDimension is the upstream limit on either image dimension for
// many-image requests ("At least one of the image dimensions exceed max allowed
// size for many-image requests: 3000 pixels", reason IMAGE_DIMENSION_EXCEEDED).
const kiroMaxImageDimension = 3000

const kiroResizedJPEGQuality = 90

// kiroMaxDecodePixels bounds the decoded pixel count of a source image so a
// small, highly compressed file declaring huge dimensions cannot force a
// multi-gigabyte allocation during full decode.
const kiroMaxDecodePixels = 16 * 1024 * 1024

// kiroImageResizeSlots limits concurrent decode/scale/encode work.
var kiroImageResizeSlots = make(chan struct{}, 2)

// kiroImageResizeHook runs inside the resize slot; tests use it to observe
// concurrency. It is nil in production.
var kiroImageResizeHook func()

// Resized WebP encoding options match the other WebP encoders in the project.
const (
	kiroResizedWebPQuality      = 90
	kiroResizedWebPAlphaQuality = 100
)

// limitKiroImageDimensions proportionally downscales a base64 image whose
// longer side exceeds kiroMaxImageDimension. Images within the limit, unknown
// formats and undecodable data are returned unchanged. JPEG stays JPEG, PNG
// stays PNG, WebP stays WebP (falling back to PNG if WebP encoding fails) and
// GIF (first frame) is re-encoded as PNG. The returned format reflects the
// encoding actually used.
func limitKiroImageDimensions(format, data string) (string, string) {
	decodeConfig, decode := kiroImageCodec(format)
	if decodeConfig == nil {
		return format, data
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return format, data
	}
	cfg, err := decodeConfig(bytes.NewReader(raw))
	if err != nil || (cfg.Width <= kiroMaxImageDimension && cfg.Height <= kiroMaxImageDimension) {
		return format, data
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width) > kiroMaxDecodePixels/int64(cfg.Height) {
		return format, data
	}
	// The translator has no request context, so the slot is acquired blocking.
	kiroImageResizeSlots <- struct{}{}
	defer func() { <-kiroImageResizeSlots }()
	if kiroImageResizeHook != nil {
		kiroImageResizeHook()
	}
	return resizeKiroImage(format, data, raw, decode)
}

// resizeKiroImage decodes, scales and re-encodes raw. Allocation or codec
// panics are recovered and the original image is returned unchanged.
func resizeKiroImage(format, data string, raw []byte, decode func(r *bytes.Reader) (image.Image, error)) (outFormat, outData string) {
	defer func() {
		if recover() != nil {
			outFormat, outData = format, data
		}
	}()
	src, err := decode(bytes.NewReader(raw))
	if err != nil {
		return format, data
	}
	b := src.Bounds()
	w, h := kiroScaledDimensions(b.Dx(), b.Dy())
	if w <= 0 || h <= 0 {
		return format, data
	}

	var dst draw.Image
	if format == "jpeg" {
		dst = image.NewRGBA(image.Rect(0, 0, w, h))
	} else {
		dst = image.NewNRGBA(image.Rect(0, 0, w, h))
	}
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)

	var buf bytes.Buffer
	switch format {
	case "jpeg":
		if jpeg.Encode(&buf, dst, &jpeg.Options{Quality: kiroResizedJPEGQuality}) == nil {
			return "jpeg", base64.StdEncoding.EncodeToString(buf.Bytes())
		}
		return format, data
	case "webp":
		err = webpenc.Encode(&buf, dst, &webpenc.EncoderOptions{Quality: kiroResizedWebPQuality, AlphaQuality: kiroResizedWebPAlphaQuality})
		if err == nil {
			return "webp", base64.StdEncoding.EncodeToString(buf.Bytes())
		}
		buf.Reset()
	}
	if png.Encode(&buf, dst) != nil {
		return format, data
	}
	return "png", base64.StdEncoding.EncodeToString(buf.Bytes())
}

func kiroImageCodec(format string) (func(r *bytes.Reader) (image.Config, error), func(r *bytes.Reader) (image.Image, error)) {
	switch format {
	case "png":
		return func(r *bytes.Reader) (image.Config, error) { return png.DecodeConfig(r) },
			func(r *bytes.Reader) (image.Image, error) { return png.Decode(r) }
	case "jpeg":
		return func(r *bytes.Reader) (image.Config, error) { return jpeg.DecodeConfig(r) },
			func(r *bytes.Reader) (image.Image, error) { return jpeg.Decode(r) }
	case "gif":
		// gif.Decode returns the first frame.
		return func(r *bytes.Reader) (image.Config, error) { return gif.DecodeConfig(r) },
			func(r *bytes.Reader) (image.Image, error) { return gif.Decode(r) }
	case "webp":
		return func(r *bytes.Reader) (image.Config, error) { return webp.DecodeConfig(r) },
			func(r *bytes.Reader) (image.Image, error) { return webp.Decode(r) }
	}
	return nil, nil
}

// kiroScaledDimensions keeps the aspect ratio and makes the longer side
// exactly kiroMaxImageDimension.
func kiroScaledDimensions(w, h int) (int, int) {
	if w >= h {
		nh := (h*kiroMaxImageDimension + w/2) / w
		if nh < 1 {
			nh = 1
		}
		return kiroMaxImageDimension, nh
	}
	nw := (w*kiroMaxImageDimension + h/2) / h
	if nw < 1 {
		nw = 1
	}
	return nw, kiroMaxImageDimension
}
