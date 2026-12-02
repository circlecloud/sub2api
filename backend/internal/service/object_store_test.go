package service

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestS3CompatibleConfig_JSONAndAliasCompatibility(t *testing.T) {
	proxyID := int64(42)
	generic := &S3CompatibleConfig{
		Bucket:          "my-bucket",
		AccessKeyID:     "AKID",
		SecretAccessKey: "secret",
		ProxyID:         &proxyID,
		ProxyURL:        "http://proxy.local:8080",
	}

	var legacy *BackupS3Config = generic
	require.Same(t, generic, legacy)
	require.NotNil(t, legacy.ProxyID)
	require.Equal(t, proxyID, *legacy.ProxyID)
	require.Equal(t, "http://proxy.local:8080", legacy.ProxyURL)

	data, err := json.Marshal(generic)
	require.NoError(t, err)
	require.Contains(t, string(data), `"proxy_id":42`)
	require.NotContains(t, string(data), "proxy_url")
	require.NotContains(t, string(data), "proxy.local")

	var decoded BackupS3Config
	require.NoError(t, json.Unmarshal(data, &decoded))
	require.NotNil(t, decoded.ProxyID)
	require.Equal(t, proxyID, *decoded.ProxyID)
	require.Empty(t, decoded.ProxyURL)
}
