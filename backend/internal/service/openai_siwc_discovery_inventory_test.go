package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type siwcDiscoveryInventoryRepo struct {
	*siwcModelRepo
	byGroup   map[int64][]Account
	sourceErr error
}

func (r *siwcDiscoveryInventoryRepo) ListSchedulableByGroupID(_ context.Context, id int64) ([]Account, error) {
	out := make([]Account, 0)
	for _, account := range r.byGroup[id] {
		if account.Status == StatusActive && account.Schedulable {
			out = append(out, account)
		}
	}
	return out, nil
}
func (r *siwcDiscoveryInventoryRepo) ListSchedulable(ctx context.Context) ([]Account, error) {
	out := make([]Account, 0)
	for id := range r.byGroup {
		accounts, _ := r.ListSchedulableByGroupID(ctx, id)
		out = append(out, accounts...)
	}
	return out, nil
}
func (r *siwcDiscoveryInventoryRepo) ListByGroup(_ context.Context, id int64) ([]Account, error) {
	return r.byGroup[id], nil
}
func (r *siwcDiscoveryInventoryRepo) ListModelAvailabilityCandidates(_ context.Context, id *int64, _ []string, _ bool) ([]Account, error) {
	if id != nil {
		return r.byGroup[*id], nil
	}
	return nil, nil
}
func (r *siwcDiscoveryInventoryRepo) HasOpenAISiwcModelInventorySource(_ context.Context, id *int64) (bool, error) {
	if r.sourceErr != nil {
		return false, r.sourceErr
	}
	for groupID, accounts := range r.byGroup {
		if id != nil && groupID != *id {
			continue
		}
		for i := range accounts {
			if accounts[i].IsOpenAISiwc() {
				return true, nil
			}
		}
	}
	return false, nil
}

func siwcPublishedDiscoveryAccount(id int64, models []string) *Account {
	account := siwcInferenceAccount(id)
	metadata := make(map[string]UpstreamModelMetadata)
	for _, slug := range models {
		metadata[slug] = UpstreamModelMetadata{ID: slug, DisplayName: "Display " + slug}
	}
	account.Extra = map[string]any{OpenAISiwcModelCatalogExtraKey: OpenAISiwcModelCatalogSnapshot{Version: 1, CredentialEpoch: OpenAISiwcCredentialEpoch(account), SyncedAt: time.Now().UTC().Format(time.RFC3339), Models: models, Metadata: metadata}}
	return account
}

func TestSIWCGatewayInventoryUsesExactAccountCatalogAndSourceOrder(t *testing.T) {
	account := siwcPublishedDiscoveryAccount(1, []string{"z-visible", "a-visible"})
	gateway, baseRepo, _ := newSIWCModelGateway(t, account)
	repo := &siwcDiscoveryInventoryRepo{siwcModelRepo: baseRepo, byGroup: map[int64][]Account{11: {*account}}}
	gateway.accountRepo = repo
	local := &GatewayService{accountRepo: repo}
	groupID := int64(11)
	for _, discovery := range []bool{false, true} {
		var loadErr error
		models := local.getModelsInventory(context.Background(), &groupID, PlatformOpenAI, &loadErr, discovery, nil)
		require.NoError(t, loadErr)
		require.Equal(t, []string{"z-visible", "a-visible"}, models)
	}
	account.Credentials["model_mapping"] = map[string]any{"z-alias": "z-visible", "a-alias": "a-visible", "forged": "not-visible"}
	repo.byGroup[11] = []Account{*account}
	models, err := local.GetDiscoveryModelsWithError(context.Background(), &groupID, PlatformOpenAI)
	require.NoError(t, err)
	require.Equal(t, []string{"z-alias", "a-alias"}, models)
	group := &Group{ID: 11, Platform: PlatformOpenAI, ModelAllowlist: GroupModelAllowlist{Enabled: true, Models: []string{"a-alias", "forged"}}}
	manifest, configured, err := gateway.BuildGroupConfiguredCodexModelsManifest(context.Background(), group, "")
	require.NoError(t, err)
	require.True(t, configured)
	var response struct {
		Models []map[string]any `json:"models"`
	}
	require.NoError(t, json.Unmarshal(manifest.Body, &response))
	require.Len(t, response.Models, 1)
	require.Equal(t, "a-alias", response.Models[0]["slug"])
	require.Equal(t, "Display a-visible", response.Models[0]["display_name"])
}

func TestSIWCGatewayInventoryEmptyUnknownRevokedAndDisabledFailClosed(t *testing.T) {
	for _, state := range []string{"empty", "missing", "expired", "revoked", "disabled"} {
		t.Run(state, func(t *testing.T) {
			account := siwcPublishedDiscoveryAccount(1, []string{"z-visible"})
			switch state {
			case "empty":
				account = siwcPublishedDiscoveryAccount(1, []string{})
			case "missing":
				account.Extra = nil
			case "expired":
				snapshot := account.Extra[OpenAISiwcModelCatalogExtraKey].(OpenAISiwcModelCatalogSnapshot)
				snapshot.SyncedAt = time.Now().Add(-7 * time.Hour).UTC().Format(time.RFC3339)
				account.Extra[OpenAISiwcModelCatalogExtraKey] = snapshot
			case "revoked":
				account.Credentials["siwc_authorization_status"] = "revoked"
			case "disabled":
				account.Schedulable = false
			}
			_, base, _ := newSIWCModelGateway(t, account)
			repo := &siwcDiscoveryInventoryRepo{siwcModelRepo: base, byGroup: map[int64][]Account{11: {*account}}}
			local := &GatewayService{accountRepo: repo}
			groupID := int64(11)
			models, err := local.GetDiscoveryModelsWithError(context.Background(), &groupID, PlatformOpenAI)
			require.NoError(t, err)
			require.NotNil(t, models)
			require.Empty(t, models)
		})
	}
}

func TestSIWCInventorySourceIsolationAndReadFailure(t *testing.T) {
	account := siwcPublishedDiscoveryAccount(1, []string{"private-other-group"})
	account.Schedulable = false
	_, base, _ := newSIWCModelGateway(t, account)
	repo := &siwcDiscoveryInventoryRepo{siwcModelRepo: base, byGroup: map[int64][]Account{22: {*account}}}
	local := &GatewayService{accountRepo: repo}
	groupID := int64(11)
	models, err := local.GetDiscoveryModelsWithError(context.Background(), &groupID, PlatformOpenAI)
	require.NoError(t, err)
	require.Nil(t, models, "another group's SIWC source cannot change the ordinary no-account fallback")
	repo.sourceErr = errors.New("synthetic source query failure")
	models, err = local.GetDiscoveryModelsWithError(context.Background(), &groupID, PlatformOpenAI)
	require.ErrorIs(t, err, repo.sourceErr)
	require.Nil(t, models)
}

// This typed fixture mirrors the required ModelInfo wire fields from the
// official Codex protocol, plus explicit conservative overrides for defaults
// which would otherwise enable client instructions or image attachments.
type siwcRequiredClientModelFixture struct {
	Slug                     string  `json:"slug"`
	DisplayName              string  `json:"display_name"`
	Description              *string `json:"description"`
	SupportedReasoningLevels []struct {
		Effort      string `json:"effort"`
		Description string `json:"description"`
	} `json:"supported_reasoning_levels"`
	ShellType                         string `json:"shell_type"`
	Visibility                        string `json:"visibility"`
	SupportedInAPI                    bool   `json:"supported_in_api"`
	Priority                          int    `json:"priority"`
	IncludeSkillsUsageInstructions    bool   `json:"include_skills_usage_instructions"`
	IncludePluginUsageInstructions    bool   `json:"include_plugin_usage_instructions"`
	IncludeAppsUsageInstructions      bool   `json:"include_apps_usage_instructions"`
	SupportsReasoningSummaryParameter bool   `json:"supports_reasoning_summary_parameter"`
	SupportVerbosity                  bool   `json:"support_verbosity"`
	TruncationPolicy                  struct {
		Mode  string `json:"mode"`
		Limit int64  `json:"limit"`
	} `json:"truncation_policy"`
	ExperimentalSupportedTools []string `json:"experimental_supported_tools"`
	InputModalities            []string `json:"input_modalities"`
	NodeREPLDisabled           bool     `json:"node_repl_disabled"`
}

func TestSIWCClientManifestUsesConservativeRequiredSchemaWithoutGuessedCapabilities(t *testing.T) {
	account := siwcPublishedDiscoveryAccount(1, []string{"gpt-5.5", "z-visible"})
	gateway, base, upstream := newSIWCModelGateway(t, account)
	gateway.accountRepo = &siwcDiscoveryInventoryRepo{siwcModelRepo: base, byGroup: map[int64][]Account{11: {*account}}}
	requests := 0
	upstream.do = func(*http.Request, string, int64, int) (*http.Response, error) {
		requests++
		return nil, errors.New("published discovery must not use transport")
	}
	response, err := gateway.FetchSIWCClientModelsManifest(context.Background(), account, &Group{ID: 11, Platform: PlatformOpenAI})
	require.NoError(t, err)
	var strict struct {
		Models []siwcRequiredClientModelFixture `json:"models"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(response.Body)))
	decoder.DisallowUnknownFields()
	require.NoError(t, decoder.Decode(&strict))
	require.Len(t, strict.Models, 2)
	require.Equal(t, "gpt-5.5", strict.Models[0].Slug)
	require.Equal(t, "Display gpt-5.5", strict.Models[0].DisplayName)
	require.Equal(t, "list", strict.Models[0].Visibility)
	require.True(t, strict.Models[0].SupportedInAPI)
	var manifest struct {
		Models []map[string]json.RawMessage `json:"models"`
	}
	require.NoError(t, json.Unmarshal(response.Body, &manifest))
	require.Len(t, manifest.Models, 2)
	for _, model := range manifest.Models {
		for _, field := range []string{"slug", "display_name", "supported_reasoning_levels", "shell_type", "visibility", "supported_in_api", "priority", "support_verbosity", "truncation_policy", "experimental_supported_tools"} {
			require.Contains(t, model, field)
		}
		for _, field := range []string{"context_window", "max_context_window", "auto_compact_token_limit", "supports_websockets", "default_reasoning_level", "model_messages"} {
			require.NotContains(t, model, field)
		}
		require.JSONEq(t, `[]`, string(model["supported_reasoning_levels"]))
		require.JSONEq(t, `"disabled"`, string(model["shell_type"]))
		require.JSONEq(t, `true`, string(model["supported_in_api"]))
		require.JSONEq(t, `false`, string(model["supports_reasoning_summary_parameter"]))
		require.JSONEq(t, `{"mode":"bytes","limit":10000}`, string(model["truncation_policy"]))
		require.JSONEq(t, `["text"]`, string(model["input_modalities"]))
	}
	require.Zero(t, requests)
}
