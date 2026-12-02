package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"strings"
	"sync"
)

// Metadata stays in the admin request context, never in public image protocols.
type accountTestImageMetadataKey struct{}

type accountTestImageMetadata struct {
	mu     sync.Mutex
	images map[[32]byte]accountTestImageInfo
}

type accountTestImageInfo struct {
	role     string
	pairID   string
	byteSize int64
}

func accountTestImageKey(value string) [32]byte {
	if strings.HasPrefix(value, "data:") {
		value = stripOpenAIImageDataURLBase64Payload(value)
	}
	return sha256.Sum256([]byte(value))
}

func accountTestImageEncodedSize(encoded string) int64 {
	n, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded)))
	if err != nil {
		return 0
	}
	return n
}

func withAccountTestImageByteSize(event TestEvent) TestEvent {
	if event.Type == "image" && event.ByteSize == 0 && strings.HasPrefix(event.ImageURL, "data:") && strings.Contains(event.ImageURL, ";base64,") {
		event.ByteSize = accountTestImageEncodedSize(stripOpenAIImageDataURLBase64Payload(event.ImageURL))
	}
	return event
}

func recordAccountTestImageMetadata(ctx context.Context, artifact OpenAIImageArtifact, pair [32]byte, role string) {
	if ctx == nil {
		return
	}
	metadata, _ := ctx.Value(accountTestImageMetadataKey{}).(*accountTestImageMetadata)
	if metadata == nil {
		return
	}
	encoded, _ := extractOpenAIImageArtifactBase64(artifact)
	info := accountTestImageInfo{role: role, pairID: hex.EncodeToString(pair[:]), byteSize: accountTestImageEncodedSize(encoded)}
	metadata.mu.Lock()
	defer metadata.mu.Unlock()
	if metadata.images == nil {
		metadata.images = make(map[[32]byte]accountTestImageInfo)
	}
	for _, value := range []string{encoded, artifact.URL, artifact.PublicURL} {
		if value == "" {
			continue
		}
		key := accountTestImageKey(value)
		if previous, exists := metadata.images[key]; exists && (previous.pairID != info.pairID || previous.role != info.role) {
			// Identical payloads can belong to different generated images. Keep their
			// byte count but omit ambiguous pairing rather than guessing by arrival.
			metadata.images[key] = accountTestImageInfo{byteSize: info.byteSize}
		} else {
			metadata.images[key] = info
		}
	}
}

// Bind storage URLs to the already-observed artifact, without downloading them.
func bindAccountTestImageDeliveryMetadata(ctx context.Context, images []OpenAIImageArtifact) {
	metadata, _ := ctx.Value(accountTestImageMetadataKey{}).(*accountTestImageMetadata)
	if metadata == nil {
		return
	}
	for _, artifact := range images {
		encoded, _ := extractOpenAIImageArtifactBase64(artifact)
		if encoded == "" {
			continue
		}
		metadata.mu.Lock()
		info, ok := metadata.images[accountTestImageKey(encoded)]
		if !ok {
			info.byteSize = accountTestImageEncodedSize(encoded)
		}
		if metadata.images == nil {
			metadata.images = make(map[[32]byte]accountTestImageInfo)
		}
		for _, url := range []string{artifact.URL, artifact.PublicURL} {
			if url == "" {
				continue
			}
			key := accountTestImageKey(url)
			if previous, exists := metadata.images[key]; exists && (previous.pairID != info.pairID || previous.role != info.role) {
				metadata.images[key] = accountTestImageInfo{byteSize: info.byteSize}
			} else {
				metadata.images[key] = info
			}
		}
		metadata.mu.Unlock()
	}
}

func (m *accountTestImageMetadata) enrich(event TestEvent) TestEvent {
	if m == nil || event.Type != "image" {
		return event
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if info, ok := m.images[accountTestImageKey(event.ImageURL)]; ok {
		event.ImageRole, event.ImagePairID = info.role, info.pairID
		if info.byteSize > 0 {
			event.ByteSize = info.byteSize
		}
	}
	return event
}
