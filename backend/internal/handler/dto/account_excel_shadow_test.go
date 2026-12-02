package dto

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountExcelQuotaLegacyScopeOmitted(t *testing.T) {
	pid := int64(10)
	for _, parentID := range []*int64{nil, &pid} {
		limit := map[string]any{"rate_limit_reset_at": "2099-01-01T00:00:00Z"}
		limits := map[string]any{
			"openai:excel_text":        limit,
			"openai:image_generation":  limit,
			"openai:excel_image_quota": limit,
			"own-model":                limit,
		}
		account := &service.Account{ID: 11, ParentAccountID: parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, UpstreamProtocol: service.UpstreamProtocolExcel, Extra: map[string]any{"model_rate_limits": limits}}
		originalExtra, err := json.Marshal(account.Extra)
		require.NoError(t, err)
		for _, mapped := range []*Account{AccountFromService(account), AccountFromServiceShallow(account)} {
			require.NotContains(t, mapped.Extra["model_rate_limits"], "openai:excel_text")
			require.Contains(t, mapped.Extra["model_rate_limits"], "own-model")
			require.NotContains(t, mapped.Extra["model_rate_limits"], "openai:excel_image_quota")
			require.Contains(t, mapped.Extra["model_rate_limits"], "openai:image_generation", "ordinary account model scopes are preserved for shadows and parents")
			raw, err := json.Marshal(mapped)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "excel_text_quota")
		}
		unchangedExtra, err := json.Marshal(account.Extra)
		require.NoError(t, err)
		require.JSONEq(t, string(originalExtra), string(unchangedExtra), "response projection must not mutate persisted extra")
	}
}

func TestAccountExcelShadowProtocolDTO(t *testing.T) {
	pid := int64(10)
	for _, protocol := range []string{"", service.UpstreamProtocolDefault, service.UpstreamProtocolExcel} {
		account := &service.Account{ID: 11, ParentAccountID: &pid, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, UpstreamProtocol: protocol}
		detail := AccountFromServiceShallow(account)
		require.Equal(t, account.UpstreamProtocolOrDefault(), detail.UpstreamProtocol)
		list := AccountListItemFromAccount(detail)
		require.Equal(t, detail.UpstreamProtocol, list.UpstreamProtocol)
		for _, value := range []any{detail, list} {
			raw, err := json.Marshal(value)
			require.NoError(t, err)
			var decoded map[string]any
			require.NoError(t, json.Unmarshal(raw, &decoded))
			require.Equal(t, account.UpstreamProtocolOrDefault(), decoded["upstream_protocol"])
			require.Equal(t, float64(pid), decoded["parent_account_id"])
		}
	}
}
