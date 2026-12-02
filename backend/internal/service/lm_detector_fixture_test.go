package service

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"math"
	"testing"
)

// A tiny synthetic two-model package exercises the real pinned SDK without any provider calls.
func lmTestZIP(t *testing.T, builtAt string, calibrated bool, modelIDs ...string) []byte {
	t.Helper()
	return lmTestZIPWithRanker(t, builtAt, calibrated, false, modelIDs...)
}

func lmTestZIPWithRanker(t *testing.T, builtAt string, calibrated, variableRanking bool, modelIDs ...string) []byte {
	t.Helper()
	return lmTestZIPWithProbability(t, builtAt, calibrated, variableRanking, 1, modelIDs...)
}

func lmTestZIPWithProbability(t *testing.T, builtAt string, calibrated, variableRanking bool, tau float64, modelIDs ...string) []byte {
	t.Helper()
	weight := float32(0)
	if variableRanking {
		weight = 10
	}
	return lmTestZIPWithWeights(t, builtAt, calibrated, tau, weight, weight, modelIDs...)
}

func lmTestZIPWithWeights(t *testing.T, builtAt string, calibrated bool, tau float64, frequencyWeight, positionalWeight float32, modelIDs ...string) []byte {
	t.Helper()
	if len(modelIDs) != 2 {
		modelIDs = []string{"synthetic-a", "synthetic-b"}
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
	feature := func(size int) map[string]any {
		return map[string]any{"feature_mean": vector(size, 0), "feature_scale": vector(size, 1), "nuisance_basis": []any{}, "centroids": []any{vector(size, 0), vector(size, 0)}, "environment_centroids": []any{[]any{vector(size, 0), vector(size, 0)}}}
	}
	counts, bias, posBias := vector(2, 3), vector(2, 0), vector(2, 0)
	floats[bias["$f32"]] = 1
	floats[posBias["$f32"]] = 1
	ldaWeights := []any{vector(429, 0), vector(429, 0)}
	positionalWeights := []any{vector(751, 0), vector(751, 0)}
	// Independently steer frequency and positional rankings with occurrences of 47.
	floats[ldaWeights[1].(map[string]int)["$f32"]+46] = frequencyWeight
	floats[positionalWeights[1].(map[string]int)["$f32"]+46] = positionalWeight
	base, reference := intelligenceHash([]byte("synthetic-base")), intelligenceHash([]byte("synthetic-reference"))
	header := map[string]any{"schema": "shared-detector-v2", "base_sha256": base, "source_reference_sha256": reference, "bank_built_at": builtAt, "model_ids": modelIDs, "response_counts": counts, "ranker": map[string]any{"head_params": []any{params(355), params(74)}, "full_params": []any{params(355), params(74)}, "lda_weights": ldaWeights, "lda_bias": bias, "references": []any{[]any{vector(429, 0)}, []any{vector(429, 0)}}, "bank": map[string]any{"hellinger": feature(355), "ordered_blocks": feature(74)}, "blend": map[string]float64{"frequency": .5, "positional": .5}, "positional": map[string]any{"params": []any{params(355), params(74), params(102), params(220)}, "weights": positionalWeights, "bias": posBias}}}
	if calibrated {
		header["calibration_sha256"] = intelligenceHash([]byte("synthetic-calibration"))
		header["calibration"] = map[string]any{"schema": "shared-confidence-v2", "method": "ranking-temperature", "tau": tau, "binding": map[string]any{"base_sha256": base, "reference_sha256": reference, "model_ids": modelIDs}, "calibration_run": "synthetic-test"}
	}
	encoded, err := json.Marshal(header)
	require.NoError(t, err)
	start := (4 + len(encoded) + 3) / 4 * 4
	detector := make([]byte, start+4*len(floats))
	binary.LittleEndian.PutUint32(detector, uint32(len(encoded)))
	copy(detector[4:], encoded)
	for index, value := range floats {
		bits := math.Float32bits(value)
		for plane := range 4 {
			detector[start+plane*len(floats)+index] = byte(bits >> (8 * plane))
		}
	}
	manifest, err := json.Marshal(map[string]any{"schema": "lmfpd-data-v1", "detector_schema": "shared-detector-v2", "built_at": builtAt, "models": []map[string]any{{"id": modelIDs[0], "display_name": "Synthetic A", "family": "synthetic", "family_name": "Synthetic", "response_count": 3}, {"id": modelIDs[1], "display_name": "Synthetic B", "family": "synthetic", "family_name": "Synthetic", "response_count": 3}}, "files": map[string]any{"shared_detector.bin": map[string]any{"parts": []string{"part.zst"}, "bytes": 100, "sha256": intelligenceHash(detector)}}})
	require.NoError(t, err)
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, entry := range []struct {
		name string
		data []byte
	}{{"bundle.json", manifest}, {"shared_detector.bin", detector}} {
		file, err := writer.Create(entry.name)
		require.NoError(t, err)
		_, err = file.Write(entry.data)
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	return buffer.Bytes()
}
