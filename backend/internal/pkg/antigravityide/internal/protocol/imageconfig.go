// Adapted from narrafork-unified-gateway internal/shared/protocol/imageconfig.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.

package protocol

import (
	"encoding/json"
	"fmt"
)

// Image resolution controls are an extension all three protocols carry, so the
// spellings accepted here are protocol-level. Which aspect ratios and resolutions
// an upstream actually supports is not, and stays behind Hooks.ValidateImageConfig.
//
// Each function below has a free form taking (upstreamName, validateImageConfig)
// plus a thin Decoder method. The free form is not a convenience: a channel's own
// hook implementation sometimes needs this decoding, and routing it back through
// its Decoder value would be an initialization cycle. Keeping one implementation
// with two entry points is what prevents the two paths from drifting.

// DecodeImageConfigExtensions reads the explicit extensions accepted across all
// three APIs: aspect_ratio/aspectRatio, image_size/imageSize,
// image_config/imageConfig and generation_config/generationConfig.image_config/
// imageConfig. Conflicting spellings are errors. Responses image tools
// additionally accept the standard size enum; it maps to an explicit
// aspect/resolution pair. Encoders later supply their own resolution default only
// when no explicit resolution survives decoding.
func (d *Decoder) DecodeImageConfigExtensions(obj map[string]json.RawMessage, imageTool bool) (*ImageConfig, error) {
	return DecodeImageConfigExtensions(obj, imageTool, d.hooks.UpstreamName, d.hooks.ValidateImageConfig)
}

// DecodeImageConfigExtensions is the decoder-free form. upstreamName and
// validateImageConfig may be zero, giving a neutral subject and no value checking.
func DecodeImageConfigExtensions(obj map[string]json.RawMessage, imageTool bool, upstreamName string, validateImageConfig func(*ImageConfig) error) (*ImageConfig, error) {
	var result *ImageConfig
	set := func(aspect, size string) error {
		if result == nil {
			result = &ImageConfig{}
		}
		return MergeImageConfig(result, &ImageConfig{AspectRatio: aspect, ImageSize: size})
	}
	for _, key := range []string{"aspect_ratio", "aspectRatio", "image_size", "imageSize"} {
		if _, exists := obj[key]; !exists {
			continue
		}
		value, ok := StringField(obj, key)
		if !ok || value == "" {
			return nil, fmt.Errorf("%s must be a non-empty string", key)
		}
		var err error
		if key == "aspect_ratio" || key == "aspectRatio" {
			err = set(value, "")
		} else {
			err = set("", value)
		}
		if err != nil {
			return nil, err
		}
	}
	for _, key := range []string{"image_config", "imageConfig"} {
		if raw, exists := obj[key]; exists {
			inner, err := DecodeObject(raw)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
			if err := ValidateImageConfigObjectKeys(inner, upstreamName); err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
			config, err := DecodeImageConfigExtensions(inner, false, upstreamName, validateImageConfig)
			if err != nil {
				return nil, err
			}
			if result == nil {
				result = &ImageConfig{}
			}
			if err := MergeImageConfig(result, config); err != nil {
				return nil, err
			}
		}
	}
	for _, key := range []string{"generation_config", "generationConfig"} {
		if raw, exists := obj[key]; exists {
			inner, err := DecodeObject(raw)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
			if imageTool {
				if err := ValidateGenerationConfigObjectKeys(inner, false, upstreamName); err != nil {
					return nil, fmt.Errorf("%s: %w", key, err)
				}
			}
			config, err := DecodeImageConfigExtensions(inner, false, upstreamName, validateImageConfig)
			if err != nil {
				return nil, err
			}
			if config != nil {
				if result == nil {
					result = &ImageConfig{}
				}
				if err := MergeImageConfig(result, config); err != nil {
					return nil, err
				}
			}
		}
	}
	if imageTool {
		if err := validateImageToolObjectKeys(obj, upstreamName); err != nil {
			return nil, err
		}
		if _, exists := obj["size"]; exists {
			size, ok := StringField(obj, "size")
			if !ok {
				return nil, fmt.Errorf("image tool size must be a string")
			}
			aspect, imageSize := "", ""
			switch size {
			case "auto":
			case "1024x1024":
				aspect, imageSize = "1:1", "1K"
			case "1536x1024":
				aspect, imageSize = "3:2", "2K"
			case "1024x1536":
				aspect, imageSize = "2:3", "2K"
			default:
				return nil, fmt.Errorf("unsupported image tool size %q", size)
			}
			if err := set(aspect, imageSize); err != nil {
				return nil, err
			}
		}
	}
	if result != nil && validateImageConfig != nil {
		if err := validateImageConfig(result); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// ValidateGenerationConfigObjectKeys rejects generation parameters that have no
// image wire representation. allowGeneric permits the ordinary sampling controls,
// which a wrapped generation_config may legitimately carry outside an image tool.
func (d *Decoder) ValidateGenerationConfigObjectKeys(obj map[string]json.RawMessage, allowGeneric bool) error {
	return ValidateGenerationConfigObjectKeys(obj, allowGeneric, d.hooks.UpstreamName)
}

// ValidateGenerationConfigObjectKeys is the decoder-free form.
func ValidateGenerationConfigObjectKeys(obj map[string]json.RawMessage, allowGeneric bool, upstreamName string) error {
	for key := range obj {
		switch key {
		case "aspect_ratio", "aspectRatio", "image_size", "imageSize", "image_config", "imageConfig":
			continue
		case "max_tokens", "maxTokens", "max_completion_tokens", "maxCompletionTokens", "max_output_tokens", "maxOutputTokens",
			"temperature", "top_p", "topP", "top_k", "topK", "stop", "stop_sequences", "stopSequences":
			if allowGeneric {
				continue
			}
		}
		return fmt.Errorf("generation configuration parameter %s is not supported by %s image generation", key, orDefaultUpstreamName(upstreamName))
	}
	return nil
}

func validateImageToolObjectKeys(obj map[string]json.RawMessage, upstreamName string) error {
	allowed := map[string]struct{}{
		"type": {}, "size": {},
		"aspect_ratio": {}, "aspectRatio": {}, "image_size": {}, "imageSize": {},
		"image_config": {}, "imageConfig": {}, "generation_config": {}, "generationConfig": {},
	}
	for key := range obj {
		if _, ok := allowed[key]; !ok {
			return fmt.Errorf("image tool parameter %s is not supported by %s", key, orDefaultUpstreamName(upstreamName))
		}
	}
	return nil
}

// ValidateImageConfigObjectKeys rejects keys inside a nested image_config object.
func ValidateImageConfigObjectKeys(obj map[string]json.RawMessage, upstreamName string) error {
	for key := range obj {
		switch key {
		case "aspect_ratio", "aspectRatio", "image_size", "imageSize":
		default:
			return fmt.Errorf("image configuration parameter %s is not supported by %s", key, orDefaultUpstreamName(upstreamName))
		}
	}
	return nil
}

// MergeImageConfig folds src into dst, rejecting conflicting values rather than
// letting one spelling silently win over another.
func MergeImageConfig(dst, src *ImageConfig) error {
	if src == nil {
		return nil
	}
	if src.AspectRatio != "" {
		if dst.AspectRatio != "" && dst.AspectRatio != src.AspectRatio {
			return fmt.Errorf("conflicting image aspect ratios")
		}
		dst.AspectRatio = src.AspectRatio
	}
	if src.ImageSize != "" {
		if dst.ImageSize != "" && dst.ImageSize != src.ImageSize {
			return fmt.Errorf("conflicting image sizes")
		}
		dst.ImageSize = src.ImageSize
	}
	return nil
}
