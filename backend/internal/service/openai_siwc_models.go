package service

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"unicode"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// These keys are retained to protect the legacy extra fields on existing rows.
const OpenAISiwcModelCatalogExtraKey = "openai_siwc_model_catalog"
const OpenAISiwcModelCatalogRevisionExtraKey = "openai_siwc_model_catalog_revision"

func validOpenAISiwcModelSlug(slug string) bool {
	return slug != "" && len(slug) <= 256 && slug == strings.TrimSpace(slug) && !strings.ContainsAny(slug, "*?\\") && strings.IndexFunc(slug, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

// SIWCModelAvailableDescriptorsForPlan retains all mapping keys in the admin
// editor. Its caller supplies the plan of the authorized parent account.
func SIWCModelAvailableDescriptorsForPlan(ctx context.Context, settings *SettingService, account *Account, plan string) []AvailableModelDescriptor {
	return availableModelDescriptorsFromMapping(account.GetModelMapping(), SIWCModelCandidateDescriptorsForPlan(ctx, settings, plan))
}

func SIWCModelAvailableSignatureForPlan(account *Account, plan string) string {
	return "siwc|plan=" + siwcModelListTierForPlan(plan) + "|mapping=" + stableAccountModelMappingSignature(account.GetModelMapping())
}

// SIWCModelCandidateDescriptorsForPlan returns the targets available to the editor.
func SIWCModelCandidateDescriptorsForPlan(ctx context.Context, settings *SettingService, plan string) []AvailableModelDescriptor {
	return siwcModelDescriptors(settings.SIWCModelIDsForPlan(ctx, plan))
}

func siwcModelDescriptors(ids []string) []AvailableModelDescriptor {
	items := make([]AvailableModelDescriptor, 0, len(ids))
	for _, id := range ids {
		items = append(items, AvailableModelDescriptor{ID: id, Type: "model", DisplayName: id})
	}
	return items
}

func siwcPublicModelIDs(mapping map[string]string, upstream []string) []string {
	if len(mapping) == 0 {
		return slices.Clone(upstream)
	}
	aliases := make(map[string][]string)
	keys := make([]string, 0, len(mapping))
	for alias := range mapping {
		if validOpenAISiwcModelSlug(alias) {
			keys = append(keys, alias)
		}
	}
	sort.Strings(keys)
	for _, alias := range keys {
		target := mapping[alias]
		if target != alias {
			aliases[target] = append(aliases[target], alias)
		}
	}
	models := make([]string, 0, len(upstream))
	for _, model := range upstream {
		if target, matched := resolveRequestedModelInMapping(mapping, model); matched && target == model {
			models = append(models, model)
		}
		models = append(models, aliases[model]...)
	}
	return models
}

func siwcMappedModel(mapping map[string]string, upstream []string, requested string) (string, error) {
	target := strings.TrimSpace(requested)
	matched := true
	if len(mapping) > 0 {
		target, matched = resolveRequestedModelInMapping(mapping, target)
	}
	if matched && target != "" && slices.Contains(upstream, target) {
		return target, nil
	}
	return "", siwcBadRequest("MODEL_NOT_AVAILABLE", "model is outside this SIWC account's configured models")
}

func siwcModelParent(ctx context.Context, repo AccountRepository, account *Account) (*Account, error) {
	if err := ValidateOpenAISiwcInferenceAccount(account); err != nil {
		return nil, err
	}
	parent, err := repo.GetByID(ctx, *account.ParentAccountID)
	if err != nil && !errors.Is(err, ErrAccountNotFound) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, infraerrors.ServiceUnavailable("OPENAI_SIWC_PARENT_IDENTITY_UNAVAILABLE", "SIWC parent account identity could not be verified").WithCause(err)
	}
	if err := validateSIWCModelParent(account, parent); err != nil {
		return nil, err
	}
	return parent, nil
}

func validateSIWCModelParent(account, parent *Account) error {
	if parent == nil || parent.ID != *account.ParentAccountID {
		return siwcBadRequest("PARENT_IDENTITY_MISMATCH", "SIWC parent account identity is unavailable")
	}
	identity, err := SIWCShadowParentIdentity(parent)
	if err != nil || identity != account.GetCredential(SIWCShadowParentIdentityCredentialKey) {
		return siwcBadRequest("PARENT_IDENTITY_MISMATCH", "SIWC parent account identity changed; complete SIWC authorization again")
	}
	return nil
}

func resolveSIWCModelAccount(ctx context.Context, repo AccountRepository, account *Account) (*Account, *Account, error) {
	if repo == nil || !account.IsSIWCShadow() {
		return nil, nil, siwcBadRequest("ACCOUNT_MISMATCH", "a SIWC account and repository are required")
	}
	fresh, err := repo.GetByID(ctx, account.ID)
	if err != nil {
		return nil, nil, err
	}
	if fresh == nil || fresh.ID != account.ID {
		return nil, nil, siwcBadRequest("ACCOUNT_MISMATCH", "SIWC account is unavailable")
	}
	parent, err := siwcModelParent(ctx, repo, fresh)
	return fresh, parent, err
}

// ResolveSIWCModelIDs resolves public model IDs for an authorized SIWC account
// using current repository records. Listing never refreshes either credential.
func ResolveSIWCModelIDs(ctx context.Context, repo AccountRepository, settings *SettingService, account *Account) ([]string, error) {
	fresh, parent, err := resolveSIWCModelAccount(ctx, repo, account)
	if err != nil {
		return nil, err
	}
	return siwcPublicModelIDs(fresh.GetModelMapping(), settings.SIWCModelIDsForPlan(ctx, parent.GetOpenAIPlanType())), nil
}

// SIWC model information on Account is request-local. It contains only model
// IDs and uses the authoritative child's configured mapping.
type siwcModelProjection struct {
	upstream     []string
	mapping      map[string]string
	admissionErr error
	pinnedUsable bool
	schedulable  bool
}

func siwcConfiguredModelIDs(account *Account) []string {
	if account == nil || account.siwcModelProjection == nil {
		return nil
	}
	projection := account.siwcModelProjection
	return siwcPublicModelIDs(projection.mapping, projection.upstream)
}

func siwcInventoryModelIDs(account *Account) []string {
	if account.siwcModelProjection == nil || !account.siwcModelProjection.schedulable {
		return nil
	}
	return siwcConfiguredModelIDs(account)
}

func openAISiwcConfiguredModelSupported(account *Account, model string) bool {
	if account == nil || account.siwcModelProjection == nil {
		return false
	}
	projection := account.siwcModelProjection
	_, err := siwcMappedModel(projection.mapping, projection.upstream, model)
	return err == nil
}

func projectSIWCModels(ctx context.Context, repo AccountRepository, settings *SettingService, accounts []Account) ([]Account, error) {
	var ids []int64
	for i := range accounts {
		if accounts[i].IsSIWCShadow() && accounts[i].siwcModelProjection == nil {
			ids = append(ids, accounts[i].ID, *accounts[i].ParentAccountID)
		}
	}
	if len(ids) == 0 || repo == nil {
		return accounts, nil
	}
	rows, err := repo.GetByIDs(ctx, NormalizePositiveInt64IDs(ids))
	byID := make(map[int64]*Account, len(rows))
	for _, row := range rows {
		if row != nil {
			byID[row.ID] = row
		}
	}
	ctx = settings.WithSIWCModelListSnapshot(ctx)
	projected := slices.Clone(accounts)
	for i := range projected {
		account := &projected[i]
		if !account.IsSIWCShadow() || account.siwcModelProjection != nil {
			continue
		}
		projection := &siwcModelProjection{admissionErr: err}
		account.siwcModelProjection = projection
		if err != nil {
			continue
		}
		fresh := byID[account.ID]
		projection.admissionErr = ValidateOpenAISiwcInferenceAccount(fresh)
		if projection.admissionErr != nil {
			continue
		}
		if *fresh.ParentAccountID != *account.ParentAccountID {
			projection.admissionErr = siwcBadRequest("PARENT_IDENTITY_MISMATCH", "SIWC parent account identity changed")
			continue
		}
		parent := byID[*fresh.ParentAccountID]
		projection.admissionErr = validateSIWCModelParent(fresh, parent)
		if projection.admissionErr != nil {
			continue
		}
		account.siwcModelProjection = newSIWCModelProjection(ctx, settings, fresh, parent)
	}
	return projected, err
}

func newSIWCModelProjection(ctx context.Context, settings *SettingService, child, parent *Account) *siwcModelProjection {
	// Retain only a local mapping copy, never either account's bearer.
	copy := *child
	return &siwcModelProjection{
		upstream:     settings.SIWCModelIDsForPlan(ctx, parent.GetOpenAIPlanType()),
		mapping:      copy.GetModelMapping(),
		pinnedUsable: isPinnedCodexModelsAccountUsable(child),
		schedulable:  child.IsSchedulable(),
	}
}

// Read both tiers before the final credential check so a slow settings read
// cannot hold an already validated bearer while it is rotated or revoked.
func withLoadedSIWCModelSettings(ctx context.Context, settings *SettingService) context.Context {
	ctx = settings.WithSIWCModelListSnapshot(ctx)
	settings.openAISIWCModelListSettingsForRequest(ctx)
	return ctx
}

func (s *OpenAIGatewayService) validateSIWCDispatchModel(ctx context.Context, fresh, parent *Account, requested string) (string, error) {
	return siwcMappedModel(fresh.GetModelMapping(), s.settingService.SIWCModelIDsForPlan(ctx, parent.GetOpenAIPlanType()), requested)
}
