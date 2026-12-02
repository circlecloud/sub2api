package lmdetector

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func newTestManager(t *testing.T, options ...Option) *Manager {
	t.Helper()
	manager, err := NewManager(t.TempDir(), options...)
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

func importFixture(t *testing.T, manager *Manager, manifest, binary []byte) *Snapshot {
	t.Helper()
	archive := completeZIP(t, manifest, binary)
	snapshot, err := manager.ImportZIP(context.Background(), bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func TestImportLoadAndImmutableSnapshots(t *testing.T) {
	ctx := context.Background()
	manager := newTestManager(t)
	if _, err := manager.Active(); !errors.Is(err, ErrNotReady) {
		t.Fatal(err)
	}
	manifest, binary := fixtureBundle(t, "2026-11-17T19:37:59Z", true)
	first := importFixture(t, manager, manifest, binary)
	reused := importFixture(t, manager, manifest, binary)
	if reused.Metadata().Version != first.Metadata().Version {
		t.Fatal("identical package did not reuse immutable version")
	}
	metadata := first.Metadata()
	if metadata.Version != hashBytes(manifest) || metadata.ManifestSHA256 != metadata.Version || metadata.SHA256 != hashBytes(binary) || metadata.Source != "zip-import" || metadata.SDKVersion != SDKVersion || metadata.EngineCommit != EngineCommit {
		t.Fatalf("metadata: %+v", metadata)
	}
	metadata.Models[0].ID = "mutated"
	if first.Metadata().Models[0].ID != "synthetic-a" {
		t.Fatal("snapshot metadata is mutable")
	}
	manifest2, binary2 := fixtureBundle(t, "2026-11-18T19:37:59Z", true)
	second := importFixture(t, manager, manifest2, binary2)
	if first.Metadata().BuiltAt == second.Metadata().BuiltAt {
		t.Fatal("old snapshot changed")
	}
	if _, err := first.Analyze([]Output{modelLikeOutput()}); err != nil {
		t.Fatal(err)
	}
	for _, badVersion := range []string{"../outside", "https://example.com/data/", strings.Repeat("0", 64)} {
		if _, err := manager.Load(ctx, badVersion); err == nil {
			t.Fatal("invalid/missing local version accepted")
		}
		active, _ := manager.Active()
		if active != second {
			t.Fatal("failed load replaced usable snapshot")
		}
	}
	restored, err := NewManager(manager.root)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := restored.Load(ctx, first.Metadata().Version)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Metadata().BuiltAt != first.Metadata().BuiltAt {
		t.Fatal("wrong restored version")
	}
	if _, err := restored.Metadata(); err != nil {
		t.Fatal(err)
	}
	// A disk tamper cannot replace the already loaded, usable detector.
	if err := os.WriteFile(filepath.Join(manager.root, second.Metadata().Version, detectorFile), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Load(ctx, second.Metadata().Version); err == nil {
		t.Fatal("tampered local detector accepted")
	}
	active, _ := manager.Active()
	if active != second {
		t.Fatal("tampered load replaced snapshot")
	}
}

func TestSameVersionActivationUpdatesSource(t *testing.T) {
	for _, firstDownload := range []bool{false, true} {
		name := "zip-to-download"
		if firstDownload {
			name = "download-to-zip"
		}
		t.Run(name, func(t *testing.T) {
			manifest, binary := fixtureBundle(t, "2026-11-17T19:37:59Z", true)
			compressed := compressFixture(t, binary)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/data/bundle.json":
					_, _ = w.Write(manifest)
				case "/data/chunks/part.0.zst":
					_, _ = w.Write(compressed[:7])
				case "/data/chunks/part.1.zst":
					_, _ = w.Write(compressed[7:])
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			downloadSource := server.URL + "/data/"
			manager := newTestManager(t, WithSources(downloadSource))
			activate := func(download bool) *Snapshot {
				t.Helper()
				if !download {
					return importFixture(t, manager, manifest, binary)
				}
				snapshot, err := manager.Download(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				return snapshot
			}
			first := activate(firstDownload)
			firstSource, secondSource := "zip-import", downloadSource
			if firstDownload {
				firstSource, secondSource = downloadSource, "zip-import"
			}
			versionDir := filepath.Join(manager.root, first.Metadata().Version)
			before := make(map[string]os.FileInfo)
			for _, file := range []string{manifestFile, detectorFile, bankFile, sourceFile} {
				info, err := os.Stat(filepath.Join(versionDir, file))
				if err != nil {
					t.Fatal(err)
				}
				before[file] = info
			}
			second := activate(!firstDownload)
			if second == first || second.Metadata().Version != first.Metadata().Version || second.Metadata().Source != secondSource {
				t.Fatalf("incorrect current activation metadata: %+v", second.Metadata())
			}
			if first.Metadata().Source != firstSource {
				t.Fatal("reactivation changed the existing snapshot's source")
			}
			active, err := manager.Active()
			if err != nil || active != second {
				t.Fatalf("current snapshot: %v", err)
			}
			for file, prior := range before {
				after, err := os.Stat(filepath.Join(versionDir, file))
				if err != nil {
					t.Fatal(err)
				}
				if file == sourceFile {
					if os.SameFile(prior, after) {
						t.Fatal("source record was not atomically replaced")
					}
				} else if !os.SameFile(prior, after) {
					t.Fatalf("verified content was replaced: %s", file)
				}
			}
			recordedData, err := os.ReadFile(filepath.Join(versionDir, sourceFile))
			if err != nil {
				t.Fatal(err)
			}
			var recorded Metadata
			if err := json.Unmarshal(recordedData, &recorded); err != nil {
				t.Fatal(err)
			}
			if recorded.Source != secondSource {
				t.Fatal("source record does not match current activation")
			}
			restarted, err := NewManager(manager.root)
			if err != nil {
				t.Fatal(err)
			}
			restored, err := restarted.Load(context.Background(), second.Metadata().Version)
			if err != nil {
				t.Fatal(err)
			}
			if restored.Metadata().Source != secondSource || first.Metadata().Source != firstSource {
				t.Fatal("restart did not preserve each snapshot's activation source")
			}
			for _, snapshot := range []*Snapshot{first, second, restored} {
				if _, err := snapshot.Analyze([]Output{modelLikeOutput()}); err != nil {
					t.Fatal(err)
				}
				analysis, err := snapshot.AnalyzeWithProbabilities([]Output{modelLikeOutput()})
				if err != nil || !snapshot.probabilityTauValid || snapshot.probabilityTau != 1 ||
					analysis.ProbabilityStatus != ProbabilityStatusPartialEstimated || analysis.Probability == nil {
					t.Fatalf("activation source change lost probability temperature: %+v, %v", analysis, err)
				}
			}
		})
	}
}

func TestDownloadPartsAndFailureRetention(t *testing.T) {
	manifest, binary := fixtureBundle(t, "2026-11-17T19:37:59Z", true)
	compressed := compressFixture(t, binary)
	var mu sync.Mutex
	var paths []string
	badHash := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		paths = append(paths, r.URL.Path)
		if r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("compressed HTTP transfer requested")
		}
		switch r.URL.Path {
		case "/data/bundle.json":
			data := manifest
			if badHash {
				var bundle Bundle
				if err := json.Unmarshal(manifest, &bundle); err != nil {
					t.Error(err)
				}
				file := bundle.Files[detectorFile]
				file.SHA256 = strings.Repeat("0", 64)
				bundle.Files[detectorFile] = file
				data, _ = json.Marshal(bundle)
			}
			_, _ = w.Write(data)
		case "/data/chunks/part.0.zst":
			_, _ = w.Write(compressed[:7]) // Split inside the zstd frame.
		case "/data/chunks/part.1.zst":
			_, _ = w.Write(compressed[7:])
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	manager := newTestManager(t, WithSources(server.URL+"/data/"), WithHTTPClient(server.Client()))
	snapshot, err := manager.Download(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Metadata().Source != server.URL+"/data/" {
		t.Fatal(snapshot.Metadata().Source)
	}
	mu.Lock()
	if strings.Join(paths, ",") != "/data/bundle.json,/data/chunks/part.0.zst,/data/chunks/part.1.zst" {
		t.Fatal(paths)
	}
	badHash = true
	mu.Unlock()
	if _, err := manager.Download(context.Background()); err == nil {
		t.Fatal("bad hash accepted")
	}
	active, _ := manager.Active()
	if active != snapshot {
		t.Fatal("download failure replaced snapshot")
	}
	entries, err := os.ReadDir(manager.root)
	if err != nil || len(entries) != 1 || entries[0].Name() != snapshot.Metadata().Version {
		t.Fatalf("staging cleanup: %v %v", entries, err)
	}
}

func TestDownloadBoundsAndRedirects(t *testing.T) {
	manifest, binary := fixtureBundle(t, "2026-11-17T19:37:59Z", true)
	compressed := compressFixture(t, binary)
	for _, test := range []string{"compressed-short", "compressed-long", "expanded-limit", "wrong-encoding", "redirect-path", "redirect-host", "redirect-loop", "manifest-limit"} {
		t.Run(test, func(t *testing.T) {
			var server *httptest.Server
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "bundle.json") {
					switch test {
					case "wrong-encoding":
						w.Header().Set("Content-Encoding", "gzip")
					case "redirect-path":
						http.Redirect(w, r, "/outside/bundle.json", 302)
						return
					case "redirect-host":
						http.Redirect(w, r, "https://example.com/data/bundle.json", 302)
						return
					case "redirect-loop":
						http.Redirect(w, r, server.URL+"/data/bundle.json", 302)
						return
					}
					_, _ = w.Write(manifest)
					return
				}
				data := compressed
				if test == "compressed-short" {
					data = data[:len(data)-1]
				}
				if test == "compressed-long" {
					data = append(append([]byte(nil), data...), 0)
				}
				if strings.Contains(r.URL.Path, "part.0") {
					_, _ = w.Write(data)
				}
			}))
			defer server.Close()
			limits := Limits{}
			if test == "expanded-limit" {
				limits.DetectorBytes = int64(len(binary) - 1)
			}
			if test == "manifest-limit" {
				limits.ManifestBytes = int64(len(manifest) - 1)
			}
			manager := newTestManager(t, WithSources(server.URL+"/data/"), WithLimits(limits))
			if _, err := manager.Download(context.Background()); err == nil {
				t.Fatal("unsafe download accepted")
			}
			if _, err := manager.Active(); !errors.Is(err, ErrNotReady) {
				t.Fatal(err)
			}
		})
	}
}

func TestImportRejectsUnsafeArchives(t *testing.T) {
	manifest, binary := fixtureBundle(t, "2026-11-17T19:37:59Z", true)
	valid := [][2]string{{manifestFile, string(manifest)}, {detectorFile, string(binary)}}
	for _, test := range []struct {
		name    string
		entries [][2]string
	}{
		{"traversal", [][2]string{{"../bundle.json", string(manifest)}, {detectorFile, string(binary)}}},
		{"absolute", [][2]string{{"/bundle.json", string(manifest)}, {detectorFile, string(binary)}}},
		{"backslash", [][2]string{{"a\\bundle.json", string(manifest)}, {detectorFile, string(binary)}}},
		{"duplicate", append(append([][2]string(nil), valid...), [2]string{manifestFile, string(manifest)})},
		{"missing-manifest", [][2]string{{bankFile, string(manifest)}, {detectorFile, string(binary)}}},
		{"hash", [][2]string{{manifestFile, string(manifest)}, {detectorFile, "wrong"}}},
		{"bank", append(append([][2]string(nil), valid...), [2]string{bankFile, `{"built_at":"bad","models":[]}`})},
		{"source", append(append([][2]string(nil), valid...), [2]string{sourceFile, `{"source":"one","source":"two"}`})},
		{"unknown", append(append([][2]string(nil), valid...), [2]string{"extra.txt", "extra"})},
	} {
		t.Run(test.name, func(t *testing.T) {
			manager := newTestManager(t)
			data := zipFixture(t, test.entries)
			if _, err := manager.ImportZIP(context.Background(), bytes.NewReader(data), int64(len(data))); err == nil {
				t.Fatal("unsafe ZIP accepted")
			}
		})
	}
	archive := completeZIP(t, manifest, binary)
	for _, limits := range []Limits{{ArchiveBytes: int64(len(archive) - 1)}, {DetectorBytes: int64(len(binary) - 1)}, {ManifestBytes: int64(len(manifest) - 1)}} {
		manager := newTestManager(t, WithLimits(limits))
		if _, err := manager.ImportZIP(context.Background(), bytes.NewReader(archive), int64(len(archive))); err == nil {
			t.Fatal("oversized ZIP accepted")
		}
	}
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	header := &zip.FileHeader{Name: manifestFile, Method: zip.Store}
	header.SetMode(os.ModeSymlink | 0777)
	file, _ := writer.CreateHeader(header)
	_, _ = file.Write(manifest)
	file, _ = writer.Create(detectorFile)
	_, _ = file.Write(binary)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	manager := newTestManager(t)
	if _, err := manager.ImportZIP(context.Background(), bytes.NewReader(buffer.Bytes()), int64(buffer.Len())); err == nil {
		t.Fatal("symlink ZIP accepted")
	}
}

func TestZIPDirectoryAllocationBounds(t *testing.T) {
	manifest, data := fixtureBundle(t, "2026-11-17T19:37:59Z", true)
	valid := completeZIP(t, manifest, data)
	for _, kind := range []string{"file-count", "central-size", "disk", "record-count", "truncated"} {
		t.Run(kind, func(t *testing.T) {
			archive := append([]byte(nil), valid...)
			if kind == "record-count" {
				archive = zipFixture(t, [][2]string{{manifestFile, string(manifest)}, {detectorFile, string(data)}, {"one", ""}, {"two", ""}, {"three", ""}})
			}
			end := len(archive) - 22
			switch kind {
			case "file-count":
				binary.LittleEndian.PutUint16(archive[end+10:end+12], 65535)
			case "central-size":
				binary.LittleEndian.PutUint32(archive[end+12:end+16], 2<<20)
			case "disk":
				binary.LittleEndian.PutUint16(archive[end+4:end+6], 1)
			case "record-count":
				binary.LittleEndian.PutUint16(archive[end+8:end+10], 2)
				binary.LittleEndian.PutUint16(archive[end+10:end+12], 2)
			case "truncated":
				archive = archive[:len(archive)-10]
			}
			manager := newTestManager(t)
			if _, err := manager.ImportZIP(context.Background(), bytes.NewReader(archive), int64(len(archive))); err == nil {
				t.Fatal("invalid central directory accepted")
			}
		})
	}
}

func TestSourcesAndCancelledOperations(t *testing.T) {
	for _, source := range []string{"http://example.com/data/", "https://user:secret@example.com/data/", "https://example.com/data/?token=x", "https://example.com/data/../outside/", "https://example.com/data/%2f../", "https://example.com/data/\\outside/", "https://example.com/data/://outside/"} {
		if _, err := NewManager(t.TempDir(), WithSources(source)); err == nil {
			t.Fatalf("unsafe source accepted: %s", source)
		}
	}
	manager := newTestManager(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := manager.Download(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := manager.ImportZIP(ctx, bytes.NewReader(nil), 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestProbabilityTemperatureSnapshotLifecycle(t *testing.T) {
	manager := newTestManager(t)
	outputs := []Output{modelLikeOutput()}
	var snapshots []*Snapshot
	var baselines []*Analysis
	for _, tau := range []float64{1, 4} {
		manifest, data := fixtureBundle(t, "2026-11-17T19:37:59Z", true,
			fixtureOptions{Scores: []float32{2, 1, 0}, Tau: &tau})
		first := importFixture(t, manager, manifest, data)
		reused := importFixture(t, manager, manifest, data)
		if first == reused || first.Metadata().Version != reused.Metadata().Version {
			t.Fatal("identical bundle did not create an immutable activation snapshot")
		}
		restarted, err := NewManager(manager.root)
		if err != nil {
			t.Fatal(err)
		}
		restored, err := restarted.Load(context.Background(), first.Metadata().Version)
		if err != nil {
			t.Fatal(err)
		}
		var baseline *Analysis
		for _, snapshot := range []*Snapshot{first, reused, restored} {
			if !snapshot.probabilityTauValid || snapshot.probabilityTau != tau {
				t.Fatalf("snapshot lost bound temperature: %v, %v", snapshot.probabilityTau, snapshot.probabilityTauValid)
			}
			analysis, err := snapshot.AnalyzeWithProbabilities(outputs)
			if err != nil || analysis.ProbabilityStatus != ProbabilityStatusPartialEstimated || analysis.Probability == nil {
				t.Fatalf("snapshot lost partial estimates: %+v, %v", analysis, err)
			}
			if baseline != nil && !reflect.DeepEqual(baseline, analysis) {
				t.Fatal("import, reactivation and restart estimates differ")
			}
			baseline = analysis
		}
		snapshots, baselines = append(snapshots, first), append(baselines, baseline)
	}
	if snapshots[0].Metadata().Version == snapshots[1].Metadata().Version ||
		*baselines[0].Probability >= *baselines[1].Probability {
		t.Fatal("replacement temperature did not alter its own version's estimates")
	}
	for i, snapshot := range snapshots {
		analysis, err := snapshot.AnalyzeWithProbabilities(outputs)
		if err != nil || !reflect.DeepEqual(analysis, baselines[i]) {
			t.Fatal("reference replacement mutated an existing snapshot")
		}
		loaded, err := manager.Load(context.Background(), snapshot.Metadata().Version)
		if err != nil {
			t.Fatal(err)
		}
		analysis, err = loaded.AnalyzeWithProbabilities(outputs)
		if err != nil || !reflect.DeepEqual(analysis, baselines[i]) {
			t.Fatal("reactivating a stored version used a different temperature")
		}
	}
}

func TestInvalidProbabilityTemperatureRetainsSDKCapability(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"missing calibration", func(h map[string]any) { delete(h, "calibration") }},
		{"schema", func(h map[string]any) { h["calibration"].(map[string]any)["schema"] = "other" }},
		{"method", func(h map[string]any) { h["calibration"].(map[string]any)["method"] = "other" }},
		{"missing temperature", func(h map[string]any) { delete(h["calibration"].(map[string]any), "tau") }},
		{"zero temperature", func(h map[string]any) { h["calibration"].(map[string]any)["tau"] = 0 }},
		{"below minimum", func(h map[string]any) { h["calibration"].(map[string]any)["tau"] = math.Nextafter(.001, 0) }},
		{"above maximum", func(h map[string]any) { h["calibration"].(map[string]any)["tau"] = math.Nextafter(1000, math.Inf(1)) }},
		{"base binding", func(h map[string]any) {
			h["calibration"].(map[string]any)["binding"].(map[string]any)["base_sha256"] = hashBytes([]byte("other"))
		}},
		{"reference binding", func(h map[string]any) {
			h["calibration"].(map[string]any)["binding"].(map[string]any)["reference_sha256"] = hashBytes([]byte("other"))
		}},
		{"model binding", func(h map[string]any) {
			h["calibration"].(map[string]any)["binding"].(map[string]any)["model_ids"] = []string{"synthetic-b", "synthetic-a", "synthetic-c"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifest, data := fixtureBundle(t, "2026-11-17T19:37:59Z", true,
				fixtureOptions{Scores: []float32{2, 1, 0}, MutateHeader: tc.mutate})
			manager := newTestManager(t)
			first := importFixture(t, manager, manifest, data)
			reused := importFixture(t, manager, manifest, data)
			restarted, err := NewManager(manager.root)
			if err != nil {
				t.Fatal(err)
			}
			restored, err := restarted.Load(context.Background(), first.Metadata().Version)
			if err != nil {
				t.Fatal(err)
			}
			for _, snapshot := range []*Snapshot{first, reused, restored} {
				if snapshot.probabilityTauValid {
					t.Fatal("invalid calibration supplied a partial temperature")
				}
				for count := 1; count <= 3; count++ {
					outputs := make([]Output, count)
					for i := range outputs {
						outputs[i] = modelLikeOutput()
					}
					raw, err := snapshot.Analyze(outputs)
					if err != nil {
						t.Fatal(err)
					}
					analysis, err := snapshot.AnalyzeWithProbabilities(outputs)
					if err != nil || !reflect.DeepEqual(raw, analysis) || analysis.ProbabilityStatus != "unavailable" ||
						analysis.Probability != nil || analysis.Calibration != nil || len(analysis.Results) != 3 {
						t.Fatalf("uncalibrated SDK capability changed: %+v, %v", analysis, err)
					}
				}
			}
		})
	}
}
