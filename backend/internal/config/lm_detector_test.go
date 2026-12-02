package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLMDetectorDataDir(t *testing.T) {
	for _, tc := range []struct {
		name, dataDir, explicitDir, legacyCacheDir, want string
	}{
		{"default", "", "", "", filepath.Join("data", "intelligence-lm-detector")},
		{"DATA_DIR", "/persistent/data", "", "", "/persistent/data/intelligence-lm-detector"},
		{"explicit", "/persistent/data", "/reference/lm", "", "/reference/lm"},
		{"legacy location alias", "/persistent/data", "", "/persistent/bank", "/persistent/intelligence-lm-detector"},
		{"relative location alias", "", "", filepath.Join("data", "bank"), filepath.Join("data", "intelligence-lm-detector")},
		{"explicit overrides alias", "/persistent/data", "/reference/lm", "/legacy/bank", "/reference/lm"},
		{"blank alias", "/persistent/data", "", "  ", "/persistent/data/intelligence-lm-detector"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetViperWithJWTSecret(t)
			t.Setenv("DATA_DIR", tc.dataDir)
			t.Setenv("LM_DETECTOR_DATA_DIR", tc.explicitDir)
			t.Setenv("MODEL_FINGERPRINT_BANK_CACHE_DIR", tc.legacyCacheDir)
			cfg, err := Load()
			require.NoError(t, err)
			require.Equal(t, tc.want, cfg.LMDetector.DataDir)
		})
	}
}

func TestLMDetectorDataDirConfigLocationAlias(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		name := "legacy location alias"
		if explicit {
			name = "explicit directory overrides alias"
		}
		t.Run(name, func(t *testing.T) {
			resetViperWithJWTSecret(t)
			t.Setenv("LM_DETECTOR_DATA_DIR", "")
			t.Setenv("MODEL_FINGERPRINT_BANK_CACHE_DIR", "")
			path := filepath.Join(t.TempDir(), "config.yaml")
			contents := "model_fingerprint_bank:\n  cache_dir: /persistent/bank\n"
			want := "/persistent/intelligence-lm-detector"
			if explicit {
				contents += "lm_detector:\n  data_dir: /reference/lm\n"
				want = "/reference/lm"
			}
			require.NoError(t, os.WriteFile(path, []byte(contents), 0600))
			t.Setenv("CONFIG_FILE", path)
			cfg, err := Load()
			require.NoError(t, err)
			require.Equal(t, want, cfg.LMDetector.DataDir)
		})
	}
}
