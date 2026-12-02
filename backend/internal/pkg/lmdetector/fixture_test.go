package lmdetector

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"testing"

	"github.com/klauspost/compress/zstd"
)

type fixtureOptions struct {
	Scores       []float32
	Tau          *float64
	MutateHeader func(map[string]any)
}

// Synthetic ranker: no reference answers or third-party training data.
// Defaults preserve the original two-model fixture and temperature of one.
func fixtureBundle(t *testing.T, builtAt string, calibrated bool, options ...fixtureOptions) ([]byte, []byte) {
	t.Helper()
	config := fixtureOptions{Scores: []float32{1, 0}}
	if len(options) > 0 {
		config = options[0]
		if config.Scores == nil {
			config.Scores = []float32{1, 0}
		}
	}
	models := make([]Model, len(config.Scores))
	modelIDs := make([]string, len(models))
	for i := range models {
		modelIDs[i] = "synthetic-" + string(rune('a'+i))
		models[i] = Model{ID: modelIDs[i], DisplayName: "Synthetic " + string(rune('A'+i)),
			Family: "synthetic", FamilyName: "Synthetic", ResponseCount: 3}
	}
	tau := 1.0
	if config.Tau != nil {
		tau = *config.Tau
	}
	var floats []float32
	vector := func(size int, value float32) map[string]int {
		ref := map[string]int{"$f32": len(floats), "n": size}
		for range size {
			floats = append(floats, value)
		}
		return ref
	}
	params := func(size int) map[string]any {
		return map[string]any{"mean": vector(size, 0), "scale": vector(size, 1)}
	}
	vectors := func(size int) []any {
		refs := make([]any, len(models))
		for i := range refs {
			refs[i] = vector(size, 0)
		}
		return refs
	}
	featureBank := func(size int) map[string]any {
		return map[string]any{"feature_mean": vector(size, 0), "feature_scale": vector(size, 1),
			"nuisance_basis": []any{}, "centroids": vectors(size),
			"environment_centroids": []any{vectors(size)}}
	}
	counts := vector(len(models), 3)
	bias := vector(len(models), 0)
	posBias := vector(len(models), 0)
	for i, score := range config.Scores {
		floats[bias["$f32"]+i] = score
		floats[posBias["$f32"]+i] = score
	}
	references := make([]any, len(models))
	for i := range references {
		references[i] = []any{vector(429, 0)}
	}
	baseHash, referenceHash := hashBytes([]byte("synthetic-base")), hashBytes([]byte("synthetic-reference"))
	header := map[string]any{
		"schema": detectorSchema, "base_sha256": baseHash, "source_reference_sha256": referenceHash,
		"bank_built_at": builtAt, "model_ids": modelIDs, "response_counts": counts,
		"ranker": map[string]any{
			"head_params": []any{params(355), params(74)}, "full_params": []any{params(355), params(74)},
			"lda_weights": vectors(429), "lda_bias": bias,
			"references": references,
			"bank":       map[string]any{"hellinger": featureBank(355), "ordered_blocks": featureBank(74)},
			"blend":      map[string]float64{"frequency": .5, "positional": .5},
			"positional": map[string]any{"params": []any{params(355), params(74), params(102), params(220)},
				"weights": vectors(751), "bias": posBias},
		},
	}
	if calibrated {
		header["calibration_sha256"] = hashBytes([]byte("synthetic-calibration"))
		header["calibration"] = map[string]any{"schema": "shared-confidence-v2", "method": "ranking-temperature", "tau": tau,
			"binding": map[string]any{"base_sha256": baseHash, "reference_sha256": referenceHash,
				"model_ids": modelIDs}, "calibration_run": "synthetic-test"}
	}
	if config.MutateHeader != nil {
		config.MutateHeader(header)
	}
	encoded, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	start := (4 + len(encoded) + 3) / 4 * 4
	data := make([]byte, start+4*len(floats))
	binary.LittleEndian.PutUint32(data, uint32(len(encoded)))
	copy(data[4:], encoded)
	for index, value := range floats {
		bits := math.Float32bits(value)
		for plane := range 4 {
			data[start+plane*len(floats)+index] = byte(bits >> (8 * plane))
		}
	}
	compressed := compressFixture(t, data)
	manifest, err := json.Marshal(Bundle{Schema: bundleSchema, DetectorSchema: detectorSchema, BuiltAt: builtAt,
		Models: models,
		Files:  map[string]BundleFile{detectorFile: {Parts: []string{"part.0.zst", "part.1.zst"}, Bytes: int64(len(compressed)), SHA256: hashBytes(data)}}})
	if err != nil {
		t.Fatal(err)
	}
	return manifest, data
}

func compressFixture(t *testing.T, data []byte) []byte {
	t.Helper()
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	return encoder.EncodeAll(data, nil)
}

func zipFixture(t *testing.T, entries [][2]string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, entry := range entries {
		file, err := writer.Create(entry[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte(entry[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func completeZIP(t *testing.T, manifest, detector []byte) []byte {
	return zipFixture(t, [][2]string{{manifestFile, string(manifest)}, {detectorFile, string(detector)}})
}
