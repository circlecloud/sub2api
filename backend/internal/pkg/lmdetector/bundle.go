package lmdetector

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
)

const (
	bundleSchema   = "lmfpd-data-v1"
	detectorSchema = "shared-detector-v2"
	manifestFile   = "bundle.json"
	detectorFile   = "shared_detector.bin"
	bankFile       = "unified_bank.json"
	sourceFile     = "source.json"
)

type Model struct {
	ID            string `json:"id"`
	DisplayName   string `json:"display_name"`
	Family        string `json:"family"`
	FamilyName    string `json:"family_name"`
	ResponseCount int    `json:"response_count"`
}

type BundleFile struct {
	Parts  []string `json:"parts"`
	Bytes  int64    `json:"bytes"`
	SHA256 string   `json:"sha256"`
}

// Bundle is the complete published manifest. Bytes counts the concatenated
// compressed stream; SHA256 describes the decompressed detector, not each part.
type Bundle struct {
	Schema         string                `json:"schema"`
	DetectorSchema string                `json:"detector_schema"`
	BuiltAt        string                `json:"built_at"`
	Models         []Model               `json:"models"`
	Files          map[string]BundleFile `json:"files"`
}

type Metadata struct {
	Version        string  `json:"version"`
	BuiltAt        string  `json:"built_at"`
	Source         string  `json:"source"`
	SHA256         string  `json:"sha256"`
	ManifestSHA256 string  `json:"manifest_sha256"`
	SDKVersion     string  `json:"sdk_version"`
	EngineCommit   string  `json:"engine_commit"`
	Models         []Model `json:"models"`
}

// Limits apply independently to the manifest, concatenated compressed stream,
// decompressed detector and ZIP container. Zero fields select bounded defaults.
type Limits struct {
	ManifestBytes   int64
	CompressedBytes int64
	DetectorBytes   int64
	ArchiveBytes    int64
	MaxParts        int
	MaxModels       int
}

func defaultLimits() Limits {
	return Limits{ManifestBytes: 2 << 20, CompressedBytes: 64 << 20,
		DetectorBytes: 128 << 20, ArchiveBytes: 160 << 20, MaxParts: 64, MaxModels: 4096}
}

func hashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validHash(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size && value == strings.ToLower(value)
}

func safeRelative(name string) bool {
	if name == "" || strings.ContainsAny(name, "\\%?#:\x00") || strings.HasPrefix(name, "/") || path.Clean(name) != name {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "." || part == ".." || part == "" {
			return false
		}
	}
	return true
}

func readBounded(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("reference file exceeds size limit")
	}
	return data, nil
}

// rejectDuplicateKeys prevents ambiguous manifests/source records from being
// interpreted differently by the downloader, SDK and a future import tool.
func rejectDuplicateKeys(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	var value func() error
	value = func() error {
		token, err := d.Token()
		if err != nil {
			return err
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := make(map[string]bool)
			for d.More() {
				key, err := d.Token()
				if err != nil {
					return err
				}
				name, ok := key.(string)
				if !ok || seen[name] {
					return errors.New("duplicate or invalid JSON key")
				}
				seen[name] = true
				if err := value(); err != nil {
					return err
				}
			}
		case '[':
			for d.More() {
				if err := value(); err != nil {
					return err
				}
			}
		default:
			return errors.New("unexpected JSON delimiter")
		}
		_, err = d.Token()
		return err
	}
	if err := value(); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

func parseBundle(data []byte, limits Limits) (*Bundle, error) {
	if int64(len(data)) > limits.ManifestBytes {
		return nil, errors.New("manifest exceeds size limit")
	}
	if err := rejectDuplicateKeys(data); err != nil {
		return nil, fmt.Errorf("invalid bundle JSON: %w", err)
	}
	var b Bundle
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, fmt.Errorf("invalid bundle: %w", err)
	}
	if b.Schema != bundleSchema || b.DetectorSchema != detectorSchema {
		return nil, errors.New("unsupported reference bundle schema")
	}
	if _, err := time.Parse(time.RFC3339Nano, b.BuiltAt); err != nil {
		return nil, errors.New("invalid bundle built_at")
	}
	if len(b.Models) == 0 || len(b.Models) > limits.MaxModels {
		return nil, errors.New("invalid bundle model count")
	}
	seen := make(map[string]bool, len(b.Models))
	for _, m := range b.Models {
		if strings.TrimSpace(m.ID) == "" || strings.TrimSpace(m.DisplayName) == "" || m.ResponseCount <= 0 || seen[m.ID] {
			return nil, errors.New("invalid or duplicate model metadata")
		}
		seen[m.ID] = true
	}
	f, ok := b.Files[detectorFile]
	if !ok || len(b.Files) != 1 || !validHash(f.SHA256) || f.Bytes <= 0 || f.Bytes > limits.CompressedBytes || len(f.Parts) == 0 || len(f.Parts) > limits.MaxParts {
		return nil, errors.New("invalid detector file metadata")
	}
	seen = make(map[string]bool, len(f.Parts))
	for _, part := range f.Parts {
		if !safeRelative(part) || seen[part] {
			return nil, errors.New("invalid or duplicate detector part path")
		}
		seen[part] = true
	}
	return &b, nil
}

func metadataFor(b *Bundle, manifest []byte, source string) Metadata {
	manifestHash := hashBytes(manifest)
	return Metadata{Version: manifestHash, BuiltAt: b.BuiltAt, Source: source,
		SHA256: b.Files[detectorFile].SHA256, ManifestSHA256: manifestHash,
		SDKVersion: SDKVersion, EngineCommit: EngineCommit, Models: append([]Model(nil), b.Models...)}
}
