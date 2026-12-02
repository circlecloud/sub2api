package service

import (
	"fmt"
)

// ImageUpscaleOptions carries request-scoped dispatcher parameters, excluding the image.
// A nil compression selects the gateway default; an explicit zero stays zero.
type ImageUpscaleOptions struct {
	Size              string
	Quality           string
	Model             string
	TextRestore       string
	OutputFormat      string
	OutputCompression *int
	Background        string
}

// NormalizeImageUpscaleOptions applies gateway defaults independently of service defaults.
// Request adapters must reject explicitly empty fields before calling this function.
func NormalizeImageUpscaleOptions(options ImageUpscaleOptions) (ImageUpscaleOptions, error) {
	var err error
	options.Size, err = NormalizeImageUpscaleSize(options.Size)
	if err != nil {
		return options, err
	}
	options.Quality, err = NormalizeImageUpscaleQuality(options.Quality)
	if err != nil {
		return options, err
	}
	switch options.Model {
	case "", "auto", "realesr-general-x4v3", "RealESRGAN_x2plus", "RealESRGAN_x4plus", "RealESRNet_x4plus":
	default:
		return options, fmt.Errorf("invalid image_upscale_model: expected auto, realesr-general-x4v3, RealESRGAN_x2plus, RealESRGAN_x4plus or RealESRNet_x4plus")
	}
	if options.TextRestore == "" {
		options.TextRestore = "off"
	}
	switch options.TextRestore {
	case "off", "auto":
	default:
		return options, fmt.Errorf("invalid image_upscale_text_restore: expected off or auto")
	}
	if options.OutputFormat == "" {
		options.OutputFormat = "webp"
	}
	switch options.OutputFormat {
	case "png", "jpeg", "webp":
	default:
		return options, fmt.Errorf("image upscale output_format must be png, jpeg or webp")
	}
	compression := 90
	if options.OutputCompression != nil {
		compression = *options.OutputCompression
	}
	if compression < 0 || compression > 100 {
		return options, fmt.Errorf("image upscale output_compression must be between 0 and 100")
	}
	options.OutputCompression = &compression
	if options.Background == "" {
		options.Background = "auto"
	}
	switch options.Background {
	case "auto", "opaque", "transparent":
	default:
		return options, fmt.Errorf("image upscale background must be auto, opaque or transparent")
	}
	if options.OutputFormat == "jpeg" && options.Background == "transparent" {
		return options, fmt.Errorf("image upscale jpeg output cannot use transparent background")
	}
	return options, nil
}

// ImageUpscaleBytesResult preserves the complete encoded dispatcher response.
type ImageUpscaleBytesResult struct {
	Data   []byte
	MIME   string
	Width  int
	Height int
}
