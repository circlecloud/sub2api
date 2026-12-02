package dto

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAPIKeyMapperModelAllowlistLoadingAndCopy(t *testing.T) {
	key := &service.APIKey{ID: 1}
	raw, err := json.Marshal(APIKeyFromService(key))
	require.NoError(t, err)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &fields))
	require.NotContains(t, fields, "model_allowlist", "shallow usage log keys must not expose unloaded configuration")
	key.ModelAllowlist = &service.APIKeyModelAllowlist{}
	raw, err = json.Marshal(APIKeyFromService(key))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &fields))
	require.JSONEq(t, `{"enabled":false,"models":[]}`, string(fields["model_allowlist"]))
	key.ModelAllowlist = &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"gpt-x"}}
	out := APIKeyFromService(key)
	require.Equal(t, key.ModelAllowlist, out.ModelAllowlist)
	out.ModelAllowlist.Models[0] = "changed"
	require.Equal(t, "gpt-x", key.ModelAllowlist.Models[0])
}
