package lmdetector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// Official fixtures are read from an opt-in local checkout/cache, never fetched
// by tests or copied into the product's reference data.
func TestOfficialConformance(t *testing.T) {
	fixtureDir, dataDir := os.Getenv("LM_DETECTOR_CONFORMANCE_DIR"), os.Getenv("LM_DETECTOR_DATA_DIR")
	if fixtureDir == "" || dataDir == "" {
		t.Skip("set LM_DETECTOR_CONFORMANCE_DIR and LM_DETECTOR_DATA_DIR for official offline conformance")
	}
	read := func(dir, name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	manifest, binary := read(dataDir, manifestFile), read(dataDir, detectorFile)
	manager := newTestManager(t)
	archive := completeZIP(t, manifest, binary)
	snapshot, err := manager.ImportZIP(context.Background(), bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	var parses []struct {
		Text    string `json:"text"`
		Numbers []int  `json:"numbers"`
	}
	if err := json.Unmarshal(read(fixtureDir, "parse.json"), &parses); err != nil {
		t.Fatal(err)
	}
	for index, item := range parses {
		t.Run(fmt.Sprintf("parse-%d", index), func(t *testing.T) {
			if actual := ParseNumbers(item.Text); !reflect.DeepEqual(item.Numbers, actual) {
				t.Fatalf("expected %v got %v", item.Numbers, actual)
			}
		})
	}
	var fixtures struct {
		Data struct {
			BuiltAt string `json:"built_at"`
		} `json:"data"`
		Cases []struct {
			Name     string   `json:"name"`
			Strict   bool     `json:"strict"`
			Outputs  []Output `json:"outputs"`
			Expected any      `json:"expected"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(read(fixtureDir, "analyze.json"), &fixtures); err != nil {
		t.Fatal(err)
	}
	if fixtures.Data.BuiltAt != snapshot.Metadata().BuiltAt {
		t.Fatalf("fixture requires build %s, loaded %s", fixtures.Data.BuiltAt, snapshot.Metadata().BuiltAt)
	}
	for _, item := range fixtures.Cases {
		t.Run(item.Name, func(t *testing.T) {
			actual, err := snapshot.Analyze(item.Outputs)
			// The application intentionally always uses non-strict scoring; the
			// strict-only fixture checks the pinned SDK's own contract separately.
			if item.Strict {
				actual, err = snapshot.detector.Analyze(item.Outputs, true)
			}
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(actual)
			if err != nil {
				t.Fatal(err)
			}
			var value any
			if err := json.Unmarshal(encoded, &value); err != nil {
				t.Fatal(err)
			}
			compareConformance(t, "$", item.Expected, value)
		})
	}
}

// This opt-in smoke test contacts only the configured public data publishers.
func TestOfficialBundleDownload(t *testing.T) {
	if os.Getenv("LM_DETECTOR_OFFICIAL_DOWNLOAD") != "1" {
		t.Skip("set LM_DETECTOR_OFFICIAL_DOWNLOAD=1 to verify public bundle download")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	manager := newTestManager(t)
	snapshot, err := manager.Download(ctx)
	if err != nil {
		t.Fatal(err)
	}
	metadata := snapshot.Metadata()
	if len(metadata.Models) == 0 || metadata.BuiltAt == "" || !validHash(metadata.SHA256) {
		t.Fatal("incomplete downloaded metadata")
	}
	t.Logf("models=%d built_at=%s sha256=%s source=%s", len(metadata.Models), metadata.BuiltAt, metadata.SHA256, metadata.Source)
}

func compareConformance(t *testing.T, path string, expected, actual any) {
	t.Helper()
	switch value := expected.(type) {
	case float64:
		got, ok := actual.(float64)
		if !ok || math.Abs(value-got) > 1e-9*math.Max(1, math.Max(math.Abs(value), math.Abs(got))) {
			t.Fatalf("%s: expected %v got %v", path, expected, actual)
		}
	case []any:
		got, ok := actual.([]any)
		if !ok || len(value) != len(got) {
			t.Fatalf("%s: array mismatch", path)
		}
		for index, item := range value {
			compareConformance(t, fmt.Sprintf("%s[%d]", path, index), item, got[index])
		}
	case map[string]any:
		got, ok := actual.(map[string]any)
		if !ok || len(value) != len(got) {
			t.Fatalf("%s: object mismatch", path)
		}
		for key, item := range value {
			gotValue, ok := got[key]
			if !ok {
				t.Fatalf("%s.%s is missing", path, key)
			}
			compareConformance(t, path+"."+key, item, gotValue)
		}
	default:
		if !reflect.DeepEqual(expected, actual) {
			t.Fatalf("%s: expected %v got %v", path, expected, actual)
		}
	}
}
