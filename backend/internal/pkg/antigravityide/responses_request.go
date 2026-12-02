// Adapted from narrafork-unified-gateway internal/antigravity/agcore/responses_request.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"fmt"
	"time"

	"github.com/google/uuid"
)

const ImageGenRequestType = "image_gen"

// defaultImageSize is the requested product default, not a captured upstream
// client fact. The encoder supplies it only when the caller omitted resolution.
const defaultImageSize = "4K"

func buildImageGenRequestID() string {
	return fmt.Sprintf("%s/%d/%s/%d", ImageGenRequestType, time.Now().UnixMilli(), uuid.New().String(), 1)
}

func validateImageConfig(config *GeminiImageConfig) error {
	if config == nil {
		return nil
	}
	switch config.AspectRatio {
	case "", "1:1", "1:4", "1:8", "2:3", "3:2", "3:4", "4:1", "4:3", "4:5", "5:4", "8:1", "9:16", "16:9", "21:9":
	default:
		return fmt.Errorf("unsupported image aspect ratio %q", config.AspectRatio)
	}
	switch config.ImageSize {
	case "", "1K", "2K", "4K":
	default:
		return fmt.Errorf("unsupported image size %q", config.ImageSize)
	}
	return nil
}
