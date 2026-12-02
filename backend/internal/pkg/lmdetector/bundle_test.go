package lmdetector

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBundleValidation(t *testing.T) {
	manifest, _ := fixtureBundle(t, "2026-11-17T19:37:59Z", true)
	for _, name := range []string{"schema", "detector-schema", "build", "no-models", "duplicate-model", "model-count", "model-name", "no-file", "extra-file", "hash", "compressed-bytes", "parts", "duplicate-parts", "path", "URL", "encoded-path"} {
		t.Run(name, func(t *testing.T) {
			var bundle Bundle
			if err := json.Unmarshal(manifest, &bundle); err != nil {
				t.Fatal(err)
			}
			file := bundle.Files[detectorFile]
			switch name {
			case "schema":
				bundle.Schema = "unknown"
			case "detector-schema":
				bundle.DetectorSchema = "unknown"
			case "build":
				bundle.BuiltAt = "unknown"
			case "no-models":
				bundle.Models = nil
			case "duplicate-model":
				bundle.Models = append(bundle.Models, bundle.Models[0])
			case "model-count":
				bundle.Models[0].ResponseCount = 0
			case "model-name":
				bundle.Models[0].DisplayName = " "
			case "no-file":
				delete(bundle.Files, detectorFile)
			case "extra-file":
				bundle.Files["extra"] = file
			case "hash":
				file.SHA256 = "bad"
			case "compressed-bytes":
				file.Bytes = 65 << 20
			case "parts":
				file.Parts = nil
			case "duplicate-parts":
				file.Parts = []string{"same.zst", "same.zst"}
			case "path":
				file.Parts = []string{"../outside.zst"}
			case "URL":
				file.Parts = []string{"https://example.com/outside.zst"}
			case "encoded-path":
				file.Parts = []string{"%2e%2e/outside.zst"}
			}
			if name != "no-file" {
				bundle.Files[detectorFile] = file
			}
			data, err := json.Marshal(bundle)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := parseBundle(data, defaultLimits()); err == nil {
				t.Fatal("invalid bundle accepted")
			}
		})
	}
	for _, data := range []string{`{"schema":"lmfpd-data-v1","schema":"other"}`, `{"schema":`, string(manifest) + ` {}`, `{"x":{"a":1,"a":2}}`, `{"x":[{"a":1,"a":2}]}`} {
		if _, err := parseBundle([]byte(data), defaultLimits()); err == nil {
			t.Fatal("ambiguous or invalid JSON accepted")
		}
	}
}

func TestRejectsInvalidNumericalDetectorBeforeActivation(t *testing.T) {
	manifest, data := fixtureBundle(t, "2026-11-17T19:37:59Z", true)
	manager := newTestManager(t)
	original := importFixture(t, manager, manifest, data)
	for _, kind := range []string{"metadata", "head", "float-overflow", "truncated"} {
		t.Run(kind, func(t *testing.T) {
			headerLength := int(binary.LittleEndian.Uint32(data))
			start := (4 + headerLength + 3) / 4 * 4
			var header map[string]any
			if err := json.Unmarshal(data[4:4+headerLength], &header); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "metadata":
				header["bank_built_at"] = "different"
			case "head":
				header["ranker"] = map[string]any{}
			case "float-overflow":
				header["response_counts"] = map[string]int64{"$f32": 1 << 62, "n": 1 << 62}
			}
			encoded, err := json.Marshal(header)
			if err != nil {
				t.Fatal(err)
			}
			newStart := (4 + len(encoded) + 3) / 4 * 4
			malformed := make([]byte, newStart+len(data)-start)
			binary.LittleEndian.PutUint32(malformed, uint32(len(encoded)))
			copy(malformed[4:], encoded)
			copy(malformed[newStart:], data[start:])
			if kind == "truncated" {
				malformed = []byte{255, 255, 255, 255}
			}
			var bundle Bundle
			if err := json.Unmarshal(manifest, &bundle); err != nil {
				t.Fatal(err)
			}
			file := bundle.Files[detectorFile]
			file.SHA256 = hashBytes(malformed)
			bundle.Files[detectorFile] = file
			changed, err := json.Marshal(bundle)
			if err != nil {
				t.Fatal(err)
			}
			archive := completeZIP(t, changed, malformed)
			if _, err := manager.ImportZIP(context.Background(), bytes.NewReader(archive), int64(len(archive))); err == nil {
				t.Fatal("malformed detector activated")
			}
			active, _ := manager.Active()
			if active != original {
				t.Fatal("bad candidate replaced snapshot")
			}
		})
	}
}

func TestLocalVersionRejectsSymlinks(t *testing.T) {
	manifest, data := fixtureBundle(t, "2026-11-17T19:37:59Z", true)
	manager := newTestManager(t)
	snapshot := importFixture(t, manager, manifest, data)
	version := snapshot.Metadata().Version
	file := filepath.Join(manager.root, version, detectorFile)
	outside := filepath.Join(t.TempDir(), "detector")
	if err := os.Rename(file, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, file); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Load(context.Background(), version); err == nil {
		t.Fatal("symlink detector accepted")
	}
	rootLink := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(manager.root, rootLink); err != nil {
		t.Fatal(err)
	}
	if _, err := NewManager(rootLink); err == nil {
		t.Fatal("symlink data root accepted")
	}
	if _, err := NewManager(t.TempDir(), WithSources(strings.Repeat("https://example.com/", 2))); err == nil {
		t.Fatal("invalid source accepted")
	}
}
