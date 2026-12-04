package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

const adminTokenCacheInvalidateTimeout = 2 * time.Second

// Private Codex/account operations remain isolated from SIWC credentials.
var ErrOpenAISiwcInferenceUnavailable = infraerrors.BadRequest("OPENAI_SIWC_INFERENCE_UNAVAILABLE", "this OpenAI operation is unavailable for Sign in with ChatGPT accounts")

// OpenAISiwcClientIDOwnerReader checks registration ownership across every
// undeleted OpenAI account, including disabled and errored accounts.
type OpenAISiwcClientIDOwnerReader interface {
	HasOtherOpenAIClientID(context.Context, int64, string) (bool, error)
}

// ValidateOpenAISiwcClientIDOwnership includes accounts of every status and must
// run inside the caller's serialized registration transaction; querying alone
// cannot prevent simultaneous claims.
func ValidateOpenAISiwcClientIDOwnership(ctx context.Context, repo AccountRepository, accountID int64, clientID string) error {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" || clientID == "dynamic_agent_client" {
		return infraerrors.BadRequest("OPENAI_SIWC_CLIENT_ID_INVALID", "an issued client ID is required")
	}
	if repo == nil {
		return errors.New("SIWC account repository is unavailable")
	}
	conflict := infraerrors.BadRequest("OPENAI_SIWC_CLIENT_ID_IN_USE", "this client ID belongs to another account")
	if reader, ok := repo.(OpenAISiwcClientIDOwnerReader); ok {
		owned, err := reader.HasOtherOpenAIClientID(ctx, accountID, clientID)
		if err != nil {
			return fmt.Errorf("check SIWC client ownership: %w", err)
		}
		if owned {
			return conflict
		}
		return nil
	}
	accounts, err := repo.ListAllWithFilters(ctx, AccountListFilters{Platform: PlatformOpenAI})
	if err != nil {
		return fmt.Errorf("check SIWC client ownership: %w", err)
	}
	for _, account := range accounts {
		if account.ID != accountID && strings.TrimSpace(account.GetCredential("client_id")) == clientID {
			return conflict
		}
	}
	return nil
}

// IsOpenAISiwcConfigurationCredential identifies the only SIWC credential keys
// ordinary edits may change. Persistence retains every other key from the locked row.
func IsOpenAISiwcConfigurationCredential(key string) bool {
	switch key {
	case "model_mapping", "compact_model_mapping", "header_overrides", "protocol_rules":
		return true
	default:
		return false
	}
}

// NormalizeOpenAIOAuthFlow canonicalizes the ASCII protocol markers. Unicode
// case-fold equivalents are not protocol names; whitespace follows Go TrimSpace.
func NormalizeOpenAIOAuthFlow(flow string) (string, error) {
	flow = strings.TrimSpace(flow)
	for _, char := range flow {
		if char > 127 {
			return "", infraerrors.BadRequest("OPENAI_OAUTH_FLOW_INVALID", "oauth_flow must be codex or siwc")
		}
	}
	flow = strings.ToLower(flow)
	switch flow {
	case "", "codex", "siwc":
		return flow, nil
	default:
		return "", infraerrors.BadRequest("OPENAI_OAUTH_FLOW_INVALID", "oauth_flow must be codex or siwc")
	}
}

// validateOpenAISiwcCredentialEdit keeps registration, tokens and verified
// identity exclusively in the controlled SIWC authorization persistence path.
func validateOpenAISiwcCredentialEdit(current *Account, platform, accountType string, incoming map[string]any, replace bool) error {
	if platform != PlatformOpenAI {
		marker, _ := incoming["oauth_flow"].(string)
		if flow, _ := NormalizeOpenAIOAuthFlow(marker); flow == UpstreamProtocolSIWC {
			return infraerrors.BadRequest("OPENAI_SIWC_ACCOUNT_INVALID", "SIWC requires an OpenAI OAuth account")
		}
		return nil
	}
	marker, hasMarker := incoming["oauth_flow"]
	flow := ""
	if hasMarker {
		var ok bool
		flow, ok = marker.(string)
		if !ok {
			return infraerrors.BadRequest("OPENAI_OAUTH_FLOW_INVALID", "oauth_flow must be a string")
		}
	} else if current != nil {
		flow = current.GetCredential("oauth_flow")
	}
	flow, err := NormalizeOpenAIOAuthFlow(flow)
	if err != nil {
		return err
	}
	if hasMarker {
		incoming["oauth_flow"] = flow
	}
	isSIWC := current.IsOpenAISiwc()
	if _, hasBinding := incoming[SIWCShadowParentIdentityCredentialKey]; hasBinding && !isSIWC {
		return infraerrors.BadRequest("OPENAI_SIWC_CREDENTIALS_MANAGED", "SIWC parent binding is managed by authorization")
	}
	if isSIWC && (accountType != AccountTypeOAuth || (hasMarker && flow != "siwc")) {
		return infraerrors.BadRequest("OPENAI_SIWC_FLOW_IMMUTABLE", "SIWC account authorization flow is immutable")
	}
	if flow == "siwc" {
		if platform != PlatformOpenAI || accountType != AccountTypeOAuth {
			return infraerrors.BadRequest("OPENAI_SIWC_ACCOUNT_INVALID", "SIWC requires an OpenAI OAuth account")
		}
		if current == nil {
			return ErrOpenAISiwcCreationAuthorizationRequired
		}
		if !isSIWC {
			return infraerrors.BadRequest("OPENAI_SIWC_FLOW_IMMUTABLE", "create a separate SIWC account for this authorization flow")
		}
	}
	if !isSIWC {
		return validateOpenAIAuthorizedIdentityEdit(current, incoming)
	}
	if current != nil && replace {
		return infraerrors.BadRequest("OPENAI_SIWC_CREDENTIALS_MANAGED", "SIWC credentials are managed by authorization")
	}
	for key, value := range incoming {
		if key == "oauth_flow" || IsOpenAISiwcConfigurationCredential(key) {
			continue
		}
		if current != nil {
			if existing, exists := current.Credentials[key]; exists && reflect.DeepEqual(value, existing) {
				continue
			}
		}
		return infraerrors.BadRequest("OPENAI_SIWC_CREDENTIALS_MANAGED", "SIWC registration, credentials and identity must be updated through authorization")
	}
	return nil
}

type bulkUpdateResolvedTargetsContextKey struct{}

type accountBulkFilterUpdater interface {
	BulkUpdateByFilter(ctx context.Context, filter AccountBulkFilter, updates AccountBulkUpdate) (int64, error)
}

type accountBatchGroupBinder interface {
	BindGroupsBatch(ctx context.Context, accountIDs []int64, groupIDs []int64) error
}

// Account management implementations
func (s *adminServiceImpl) ListAccounts(ctx context.Context, page, pageSize int, filters AccountListFilters, sortBy, sortOrder string) ([]Account, int64, error) {
	_, groupIDs, err := ParseAccountGroupFilter(filters.GroupIDs)
	if err != nil {
		return nil, 0, err
	}
	if err := s.ValidateAccountGroupBindings(ctx, groupIDs); err != nil {
		return nil, 0, err
	}
	params := pagination.PaginationParams{Page: page, PageSize: pageSize, SortBy: sortBy, SortOrder: sortOrder}
	accounts, result, err := s.accountRepo.ListWithFilters(ctx, params, filters)
	if err != nil {
		return nil, 0, err
	}
	return accounts, result.Total, nil
}

func (s *adminServiceImpl) ListAccountsForSchedulerScoreFilter(ctx context.Context, filters AccountListFilters) ([]Account, error) {
	if s == nil || s.accountRepo == nil {
		return nil, nil
	}
	return s.accountRepo.ListAllWithFilters(ctx, filters)
}

func (s *adminServiceImpl) ListOpenAISchedulableAccountsForSchedulerScore(ctx context.Context, groupID *int64) ([]Account, error) {
	if s == nil || s.accountRepo == nil {
		return nil, nil
	}
	if groupID != nil {
		return s.accountRepo.ListSchedulableByGroupIDAndPlatform(ctx, *groupID, PlatformOpenAI)
	}
	return s.accountRepo.ListSchedulableUngroupedByPlatform(ctx, PlatformOpenAI)
}

func (s *adminServiceImpl) GetAccount(ctx context.Context, id int64) (*Account, error) {
	return s.accountRepo.GetByID(ctx, id)
}

func (s *adminServiceImpl) GetAccountsByIDs(ctx context.Context, ids []int64) ([]*Account, error) {
	if len(ids) == 0 {
		return []*Account{}, nil
	}

	accounts, err := s.accountRepo.GetByIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("failed to get accounts by IDs: %w", err)
	}

	return accounts, nil
}

// ListSIWCShadowsByParents supplies the account list and detail projections.
func (s *adminServiceImpl) ListSIWCShadowsByParents(ctx context.Context, parentIDs []int64) ([]*Account, error) {
	repo, ok := s.accountRepo.(interface {
		ListSIWCShadowsByParents(context.Context, []int64) ([]*Account, error)
	})
	if !ok {
		return nil, nil
	}
	return repo.ListSIWCShadowsByParents(ctx, parentIDs)
}

const maxAccountNameRunes = 100
const duplicateAccountOperationIDExtraKey = "duplicate_operation_id"

func duplicateAccountName(sourceName string) string {
	const suffix = " (Copy)"
	nameRunes := []rune(strings.TrimSpace(sourceName))
	maxBaseRunes := maxAccountNameRunes - len([]rune(suffix))
	if len(nameRunes) > maxBaseRunes {
		nameRunes = nameRunes[:maxBaseRunes]
	}
	return string(nameRunes) + suffix
}

func cloneAccountJSONMap(value map[string]any) (map[string]any, error) {
	if value == nil {
		return nil, nil
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	cloned := make(map[string]any, len(value))
	if err := json.Unmarshal(payload, &cloned); err != nil {
		return nil, err
	}
	return cloned, nil
}

var duplicateAccountDiscardedExtraKeys = map[string]struct{}{
	// A retry identity belongs to the operation that created one copy, not to later copies.
	duplicateAccountOperationIDExtraKey: {},
	// Keep the copy's local name until its administrator opts into group sync.
	UpstreamBillingGroupSyncEnabledExtraKey: {},
	// External sync identity belongs to one local account only.
	"crs_account_id": {},
	"crs_kind":       {},
	"crs_synced_at":  {},
	// Local quota usage and derived window timestamps must start fresh.
	"quota_used":            {},
	"quota_daily_used":      {},
	"quota_weekly_used":     {},
	"quota_daily_start":     {},
	"quota_weekly_start":    {},
	"quota_daily_reset_at":  {},
	"quota_weekly_reset_at": {},
	// Provider observations, capability probes, and transient scheduling state.
	"model_rate_limits":                      {},
	"session_window_utilization":             {},
	"passive_usage_7d_utilization":           {},
	"passive_usage_7d_reset":                 {},
	"passive_usage_7d_oi_utilization":        {},
	"passive_usage_7d_oi_reset":              {},
	"passive_usage_sampled_at":               {},
	"grok_usage_snapshot":                    {},
	"grok_billing_snapshot":                  {},
	"openai_responses_supported":             {},
	"openai_compact_supported":               {},
	"openai_compact_checked_at":              {},
	"openai_compact_last_status":             {},
	"openai_compact_last_error":              {},
	"antigravity_credits_overages":           {},
	"antigravity_force_token_refresh":        {},
	"antigravity_force_token_refresh_at":     {},
	"antigravity_force_token_refresh_reason": {},
	"drive_storage_limit":                    {},
	"drive_storage_usage":                    {},
	"drive_tier_updated_at":                  {},
	// Codex fingerprint convergence uses a per-account random seed, never copied from another account.
	codexFingerprintSeedExtraKey:           {},
	"codex_primary_used_percent":           {},
	"codex_primary_reset_after_seconds":    {},
	"codex_primary_window_minutes":         {},
	"codex_secondary_used_percent":         {},
	"codex_secondary_reset_after_seconds":  {},
	"codex_secondary_window_minutes":       {},
	"codex_primary_over_secondary_percent": {},
	"codex_usage_updated_at":               {},
	"codex_5h_used_percent":                {},
	"codex_5h_reset_after_seconds":         {},
	"codex_5h_window_minutes":              {},
	"codex_5h_reset_at":                    {},
	"codex_7d_used_percent":                {},
	"codex_7d_reset_after_seconds":         {},
	"codex_7d_window_minutes":              {},
	"codex_7d_reset_at":                    {},
}

func duplicateAccountExtra(value map[string]any) (map[string]any, error) {
	cloned, err := cloneAccountJSONMap(PortableIntelligenceAccountExtra(value))
	if err != nil {
		return nil, err
	}
	for key := range duplicateAccountDiscardedExtraKeys {
		delete(cloned, key)
	}
	for _, key := range []string{IntelligenceDetectionLMDetectorConfigExtraKey} {
		if config, ok := cloned[key].(map[string]any); ok {
			delete(config, "activation_revision")
		}
	}
	return cloned, nil
}

func canDuplicateAccountType(accountType string) bool {
	switch accountType {
	case AccountTypeAPIKey, AccountTypeUpstream, AccountTypeBedrock, AccountTypeServiceAccount:
		return true
	default:
		return false
	}
}

func duplicateAccountGroups(source *Account) ([]AccountGroup, []int64) {
	if len(source.AccountGroups) > 0 {
		groups := make([]AccountGroup, 0, len(source.AccountGroups))
		groupIDs := make([]int64, 0, len(source.AccountGroups))
		for _, sourceGroup := range source.AccountGroups {
			groups = append(groups, AccountGroup{GroupID: sourceGroup.GroupID, Priority: sourceGroup.Priority})
			groupIDs = append(groupIDs, sourceGroup.GroupID)
		}
		return groups, groupIDs
	}

	groups := make([]AccountGroup, 0, len(source.GroupIDs))
	groupIDs := append([]int64(nil), source.GroupIDs...)
	for i, groupID := range groupIDs {
		groups = append(groups, AccountGroup{GroupID: groupID, Priority: i + 1})
	}
	return groups, groupIDs
}

func duplicateAccountOperationID(sourceID int64, actorScope, operationKey string) string {
	operationKey = strings.TrimSpace(operationKey)
	if operationKey == "" {
		return ""
	}
	actorScope = strings.TrimSpace(actorScope)
	if actorScope == "" {
		actorScope = "admin:0"
	}
	payload := "admin.accounts.duplicate\x00" + actorScope + "\x00" + strconv.FormatInt(sourceID, 10) + "\x00" + operationKey
	digest := sha256.Sum256([]byte(payload))
	return fmt.Sprintf("%x", digest)
}

func (s *adminServiceImpl) findDuplicateByOperationID(ctx context.Context, operationID string) (*Account, error) {
	if operationID == "" {
		return nil, nil
	}
	accounts, err := s.accountRepo.FindByExtraField(ctx, duplicateAccountOperationIDExtraKey, operationID)
	if err != nil {
		return nil, fmt.Errorf("find duplicate account operation: %w", err)
	}
	if len(accounts) == 0 {
		return nil, nil
	}
	account := accounts[0]
	return &account, nil
}

// RecoverDuplicateAccount performs a read-only lookup for an already committed duplicate.
// It is used when the idempotency coordinator cannot confirm whether response persistence
// succeeded, and deliberately never repeats the create side effect.
func (s *adminServiceImpl) RecoverDuplicateAccount(ctx context.Context, id int64, actorScope, operationKey string) (*Account, error) {
	return s.findDuplicateByOperationID(ctx, duplicateAccountOperationID(id, actorScope, operationKey))
}

func cloneAccountValuePointer[T any](value *T) *T {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

// DuplicateAccount creates a paused account from source configuration without carrying first-class
// runtime state. Credentials and extra configuration are deep-copied so normalization of the new
// account cannot mutate the in-memory source. Linked credential shadows are excluded because they
// intentionally do not own credentials and must be created through CreateShadow.
func (s *adminServiceImpl) DuplicateAccount(ctx context.Context, id int64, actorScope, operationKey string) (*Account, error) {
	operationID := duplicateAccountOperationID(id, actorScope, operationKey)
	existing, err := s.RecoverDuplicateAccount(ctx, id, actorScope, operationKey)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}

	source, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if hasRestrictedShadowSettings(source) {
		return nil, infraerrors.BadRequest(
			"ACCOUNT_DUPLICATE_SHADOW_UNSUPPORTED",
			"linked credential shadow accounts cannot be duplicated; duplicate the parent account instead",
		)
	}
	if source.IsOpenAISiwc() {
		return nil, ErrOpenAISiwcCreationAuthorizationRequired
	}
	if source.IsFireFlyAdobe() || !canDuplicateAccountType(source.Type) {
		return nil, infraerrors.BadRequest(
			"ACCOUNT_DUPLICATE_CREDENTIAL_TYPE_UNSUPPORTED",
			"accounts with rotating or unsupported credential types cannot be duplicated",
		)
	}

	credentials, err := cloneAccountJSONMap(FilterLegacyHeaderOverrideCredentials(source.Credentials))
	if err != nil {
		return nil, fmt.Errorf("clone account credentials: %w", err)
	}
	extra, err := duplicateAccountExtra(source.Extra)
	if err != nil {
		return nil, fmt.Errorf("clone account extra configuration: %w", err)
	}
	if operationID != "" {
		if extra == nil {
			extra = make(map[string]any, 1)
		}
		extra[duplicateAccountOperationIDExtraKey] = operationID
	}

	var expiresAt *int64
	if source.ExpiresAt != nil {
		unix := source.ExpiresAt.Unix()
		expiresAt = &unix
	}
	autoPauseOnExpired := source.AutoPauseOnExpired
	groups, groupIDs := duplicateAccountGroups(source)
	if err := s.ValidateAccountGroupBindings(ctx, groupIDs); err != nil {
		return nil, err
	}
	proxyID := source.ProxyID
	if source.ProxyFallbackOriginID != nil {
		// Proxy fallback is transient runtime state; duplicate the configured origin.
		proxyID = source.ProxyFallbackOriginID
	}
	input := &CreateAccountInput{
		Name:                  duplicateAccountName(source.Name),
		Notes:                 cloneAccountValuePointer(source.Notes),
		Platform:              source.Platform,
		Type:                  source.Type,
		Credentials:           credentials,
		Extra:                 extra,
		ProxyID:               cloneAccountValuePointer(proxyID),
		Concurrency:           source.Concurrency,
		Priority:              source.Priority,
		RateMultiplier:        cloneAccountValuePointer(source.RateMultiplier),
		LoadFactor:            cloneAccountValuePointer(source.LoadFactor),
		GroupIDs:              groupIDs,
		ExpiresAt:             expiresAt,
		AutoPauseOnExpired:    &autoPauseOnExpired,
		SkipDefaultGroupBind:  true,
		SkipMixedChannelCheck: true,
	}
	accountExtra, err := normalizeOpenAILongContextBillingExtra(input.Platform, input.Extra)
	if err != nil {
		return nil, fmt.Errorf("normalize duplicate account extra: %w", err)
	}
	if err := NormalizeHeaderOverrideCredentials(input.Credentials); err != nil {
		return nil, err
	}
	if err := ValidateHeaderOverrideVariableUsage(input.Type, input.Credentials); err != nil {
		return nil, err
	}
	if err := NormalizeProtocolRulesCredentials(input.Credentials); err != nil {
		return nil, err
	}
	duplicate, err := buildAccountForCreate(input, accountExtra)
	if err != nil {
		return nil, err
	}
	// A copied credential must be reviewed before it can share live traffic with its source.
	duplicate.Schedulable = false
	if s.accountDuplicateRepo == nil {
		return nil, errors.New("account duplicate repository is not configured")
	}
	if err := s.accountDuplicateRepo.CreateWithAccountGroups(ctx, duplicate, groups); err != nil {
		return nil, fmt.Errorf("create duplicate account: %w", err)
	}
	for i := range groups {
		groups[i].AccountID = duplicate.ID
	}
	duplicate.AccountGroups = groups
	duplicate.GroupIDs = groupIDs
	return duplicate, nil
}

func normalizeAccountConcurrency(platform, accountType string, concurrency int) int {
	if platform == PlatformGrok && accountType == AccountTypeOAuth {
		if concurrency <= 0 {
			return 1
		}
	}
	return concurrency
}

// ValidateOpenAILongContextBillingExtra validates the OpenAI account billing flag when present.
func ValidateOpenAILongContextBillingExtra(platform string, extra map[string]any) error {
	if platform != PlatformOpenAI {
		return nil
	}
	raw, exists := extra[openAILongContextBillingEnabledKey]
	if !exists {
		return nil
	}
	if _, ok := raw.(bool); !ok {
		return infraerrors.BadRequest(
			"OPENAI_LONG_CONTEXT_BILLING_INVALID",
			"openai_long_context_billing_enabled must be a boolean",
		)
	}
	return nil
}

func normalizeOpenAILongContextBillingExtra(platform string, extra map[string]any) (map[string]any, error) {
	if platform != PlatformOpenAI {
		return extra, nil
	}
	if err := ValidateOpenAILongContextBillingExtra(platform, extra); err != nil {
		return nil, err
	}

	normalized := maps.Clone(extra)
	if normalized == nil {
		normalized = make(map[string]any, 1)
	}
	_, exists := normalized[openAILongContextBillingEnabledKey]
	if !exists {
		normalized[openAILongContextBillingEnabledKey] = false
	}
	return normalized, nil
}

func normalizeOpenAILongContextBillingUpdateExtra(account *Account, input *UpdateAccountInput) (map[string]any, error) {
	normalized, err := normalizeOpenAILongContextBillingExtra(account.Platform, input.Extra)
	if err != nil || account.Platform != PlatformOpenAI {
		return normalized, err
	}

	_, provided := input.Extra[openAILongContextBillingEnabledKey]
	current, hasCurrent := account.Extra[openAILongContextBillingEnabledKey].(bool)
	if !provided {
		if hasCurrent {
			normalized[openAILongContextBillingEnabledKey] = current
		}
	}
	return normalized, nil
}

// Grok media eligibility helpers live in account_grok_media_eligibility.go.

// ValidateOpenAIImagesEditsTextAsImageExtra rejects malformed new writes and unsupported opt-ins.
func ValidateOpenAIImagesEditsTextAsImageExtra(platform, accountType string, extra map[string]any) error {
	raw, exists := extra[openAIImagesEditsTextAsImageKey]
	if !exists {
		return nil
	}
	enabled, ok := raw.(bool)
	if !ok {
		return infraerrors.BadRequest("OPENAI_IMAGES_EDITS_TEXT_AS_IMAGE_INVALID", "openai_images_edits_text_as_image must be a boolean")
	}
	if enabled && (platform != PlatformOpenAI || accountType != AccountTypeAPIKey) {
		return infraerrors.BadRequest("OPENAI_IMAGES_EDITS_TEXT_AS_IMAGE_UNSUPPORTED", "openai_images_edits_text_as_image can only be enabled for OpenAI API key accounts")
	}
	return nil
}

// ValidateOpenAIImagesEditsTextAsImageAccount validates a complete account configuration.
func ValidateOpenAIImagesEditsTextAsImageAccount(account *Account) error {
	if err := ValidateOpenAIImagesEditsTextAsImageExtra(account.Platform, account.Type, account.Extra); err != nil {
		return err
	}
	if enabled, _ := account.Extra[openAIImagesEditsTextAsImageKey].(bool); enabled && !account.SupportsOpenAIImagesEditsTextAsImage() {
		return infraerrors.BadRequest("OPENAI_IMAGES_EDITS_TEXT_AS_IMAGE_UNSUPPORTED", "openai_images_edits_text_as_image requires Images Edits, Seedream or native Responses capability (including Responses mode and support settings)")
	}
	return nil
}

// normalizeImagesEditsTextAsImageUpdate checks the final state, but only treats
// the actual patch as an explicit opt-in. Never mutate a caller's shared map.
func normalizeImagesEditsTextAsImageUpdate(account *Account, requested map[string]any) error {
	if err := ValidateOpenAIImagesEditsTextAsImageExtra(account.Platform, account.Type, requested); err != nil {
		return err
	}
	if enabled, _ := requested[openAIImagesEditsTextAsImageKey].(bool); enabled {
		return ValidateOpenAIImagesEditsTextAsImageAccount(account)
	}
	if enabled, _ := account.Extra[openAIImagesEditsTextAsImageKey].(bool); enabled && !account.SupportsOpenAIImagesEditsTextAsImage() {
		account.Extra = maps.Clone(account.Extra)
		account.Extra[openAIImagesEditsTextAsImageKey] = false
	}
	return nil
}

// ResolveOpenAIAccountCreateName defaults a blank new OpenAI account name to its known email.
// Existing accounts must not use this helper when refreshing credentials.
func ResolveOpenAIAccountCreateName(platform, name string, credentials, extra map[string]any) string {
	if platform != PlatformOpenAI || strings.TrimSpace(name) != "" {
		return name
	}
	for _, source := range []map[string]any{credentials, extra} {
		for _, key := range []string{"email", "client_email"} {
			if email, ok := source[key].(string); ok && strings.TrimSpace(email) != "" {
				return strings.TrimSpace(email)
			}
		}
	}
	return name
}

func buildAccountForCreate(input *CreateAccountInput, accountExtra map[string]any) (*Account, error) {
	if err := validateOpenAISiwcCredentialEdit(nil, input.Platform, input.Type, input.Credentials, false); err != nil {
		return nil, err
	}
	return buildAccountWithValidatedCredentials(input, accountExtra)
}

func buildAccountWithValidatedCredentials(input *CreateAccountInput, accountExtra map[string]any) (*Account, error) {
	if err := ValidateAntigravityRequestMode(input.Platform, input.Type, accountExtra); err != nil {
		return nil, err
	}
	if input.Platform == PlatformTypeSafe && input.Type != AccountTypeAPIKey {
		return nil, errors.New("typesafe accounts only support apikey credentials")
	}
	if err := validateSeedreamAccountCredentials(&Account{Platform: input.Platform, Type: input.Type, Credentials: input.Credentials}, input.Credentials); err != nil {
		return nil, err
	}
	accountExtra = IntelligenceAccountCanonicalView(&Account{Extra: accountExtra}).Extra
	accountExtra, err := normalizeIntelligenceAccountPolicyExtra(nil, accountExtra, accountExtra)
	if err != nil {
		return nil, err
	}
	if err := ValidateOpenAIImagesEditsTextAsImageAccount(&Account{Platform: input.Platform, Type: input.Type, Credentials: input.Credentials, Extra: accountExtra}); err != nil {
		return nil, err
	}
	// Probe/session state is system-managed. Only explicit account settings can enable it.
	delete(accountExtra, UpstreamBillingProbeEnabledExtraKey)
	delete(accountExtra, UpstreamBillingRateSyncEnabledExtraKey)
	delete(accountExtra, UpstreamBillingGroupSyncEnabledExtraKey)
	delete(accountExtra, UpstreamBillingProbeExtraKey)
	delete(accountExtra, OllamaCloudUsageSessionExtraKey)
	delete(accountExtra, OllamaCloudUsageAutoRefreshExtraKey)
	delete(accountExtra, OllamaCloudUsageSnapshotExtraKey)
	delete(accountExtra, OpenCodeGoUsageAutoRefreshExtraKey)
	delete(accountExtra, OpenCodeGoUsageSnapshotExtraKey)
	accountExtra = prepareCodexFingerprintExtraForCreate(input.Platform, input.Type, accountExtra)
	account := &Account{
		Name:        ResolveOpenAIAccountCreateName(input.Platform, input.Name, input.Credentials, accountExtra),
		Notes:       normalizeAccountNotes(input.Notes),
		Platform:    input.Platform,
		Type:        input.Type,
		Credentials: input.Credentials,
		Extra:       accountExtra,
		ProxyID:     input.ProxyID,
		Concurrency: normalizeAccountConcurrency(input.Platform, input.Type, input.Concurrency),
		Priority:    input.Priority,
		Status:      StatusActive,
		Schedulable: true,
	}
	if err := ValidateOpenAIAllowCreditsExtra(account, account.Extra); err != nil {
		return nil, err
	}
	groupSync := input.GroupSyncEnabled != nil && *input.GroupSyncEnabled
	if groupSync && input.ProbeEnabled != nil && !*input.ProbeEnabled {
		return nil, ErrUpstreamBillingGroupSyncRequiresProbe
	}
	if groupSync || (input.ProbeEnabled != nil && *input.ProbeEnabled) {
		if !isUpstreamBillingProbeAccount(account) {
			return nil, ErrUpstreamBillingProbeAccountInvalid
		}
		if account.Extra == nil {
			account.Extra = make(map[string]any)
		}
		account.Extra[UpstreamBillingProbeEnabledExtraKey] = true
		if groupSync {
			account.Extra[UpstreamBillingGroupSyncEnabledExtraKey] = true
		}
	}
	if IsOpenAIWebAccount(account) && strings.TrimSpace(account.GetCredential("access_token")) == "" {
		account.Schedulable = false
	}
	// 预计算固定时间重置的下次重置时间
	if account.Extra != nil {
		if err := ValidateQuotaResetConfig(account.Extra); err != nil {
			return nil, err
		}
		ComputeQuotaResetAt(account.Extra)
		NormalizeFixedQuotaWindows(account.Extra)
	}
	if input.ExpiresAt != nil && *input.ExpiresAt > 0 {
		expiresAt := time.Unix(*input.ExpiresAt, 0)
		account.ExpiresAt = &expiresAt
	}
	if input.AutoPauseOnExpired != nil {
		account.AutoPauseOnExpired = *input.AutoPauseOnExpired
	} else {
		account.AutoPauseOnExpired = true
	}
	if input.RateMultiplier != nil {
		if *input.RateMultiplier < 0 {
			return nil, errors.New("rate_multiplier must be >= 0")
		}
		account.RateMultiplier = input.RateMultiplier
	}
	if input.LoadFactor != nil && *input.LoadFactor > 0 {
		if *input.LoadFactor > 10000 {
			return nil, errors.New("load_factor must be <= 10000")
		}
		account.LoadFactor = input.LoadFactor
	}
	return account, nil
}

func orderedAccountGroups(groupIDs []int64) []AccountGroup {
	groups := make([]AccountGroup, 0, len(groupIDs))
	for i, groupID := range groupIDs {
		groups = append(groups, AccountGroup{GroupID: groupID, Priority: i + 1})
	}
	return groups
}

func (s *adminServiceImpl) ensureAccountProxyPoolAssignmentBestEffort(ctx context.Context, operation string, account *Account) {
	if s == nil || s.proxyResolver == nil || account == nil {
		return
	}
	if _, handled := account.EffectiveProxyPoolConfig(); !handled {
		return
	}
	if _, err := s.proxyResolver.EnsureAccountProxyPoolAssignment(ctx, account); err != nil {
		proxyID := int64(0)
		if account.Proxy != nil {
			proxyID = account.Proxy.ID
		}
		slog.Warn("admin account proxy pool assignment ensure failed",
			"operation", operation,
			"account_id", account.ID,
			"binding_account_id", account.ProxyPoolBindingAccountID(),
			"proxy_id", proxyID,
			"error", err,
		)
	}
}

func (s *adminServiceImpl) CreateAccount(ctx context.Context, input *CreateAccountInput) (*Account, error) {
	if input == nil {
		return nil, ErrAccountNilInput
	}
	if err := validateOpenAISiwcCredentialEdit(nil, input.Platform, input.Type, input.Credentials, false); err != nil {
		return nil, err
	}
	return s.createAccount(ctx, input)
}

func (s *adminServiceImpl) createAccount(ctx context.Context, input *CreateAccountInput) (*Account, error) {
	if input.Type == AccountTypeFireFly {
		if input.Platform != PlatformOpenAI {
			return nil, infraerrors.BadRequest("FIREFLY_PLATFORM_UNSUPPORTED", "firefly accounts require openai platform")
		}
		credentials, err := NormalizeFireFlyAccountCredentials(input.Credentials, true)
		if err != nil {
			return nil, err
		}
		input.Credentials = credentials
	}
	accountExtra, err := normalizeOpenAILongContextBillingExtra(input.Platform, input.Extra)
	if err != nil {
		return nil, err
	}
	accountExtra, err = normalizeGrokMediaEligibilityExtra(input.Platform, accountExtra)
	if err != nil {
		return nil, err
	}
	accountExtra, err = normalizeOpenAIAutoResetCreditExtra(input.Platform, input.Type, false, accountExtra)
	if err != nil {
		return nil, err
	}
	accountExtra, proxyPoolCfg, err := NormalizeAccountProxyPoolConfigExtra(accountExtra, input.ProxyPoolConfig)
	if err != nil {
		return nil, err
	}
	var selectedProxy *Proxy
	if input.ProxyID != nil && *input.ProxyID > 0 && s.proxyRepo != nil {
		selectedProxy, err = s.proxyRepo.GetByID(ctx, *input.ProxyID)
		if err != nil {
			return nil, err
		}
	}
	if err := ValidateAccountProxyPoolCombination(proxyPoolCfg, selectedProxy); err != nil {
		return nil, err
	}

	// 绑定分组
	groupIDs := input.GroupIDs
	// 如果没有指定分组,自动绑定对应平台的默认分组
	if len(groupIDs) == 0 && !input.SkipDefaultGroupBind && s.groupRepo != nil {
		defaultGroupName := input.Platform + "-default"
		groups, err := s.groupRepo.ListActiveByPlatform(ctx, input.Platform)
		if err == nil {
			for _, g := range groups {
				if g.Name == defaultGroupName {
					groupIDs = []int64{g.ID}
					break
				}
			}
		}
	}

	// 检查混合渠道风险（除非用户已确认）
	if len(groupIDs) > 0 && !input.SkipMixedChannelCheck {
		if err := s.checkMixedChannelRisk(ctx, 0, input.Platform, groupIDs); err != nil {
			return nil, err
		}
	}

	// 校验并规范化请求头覆写配置（header 名小写化、格式检查）
	if err := NormalizeHeaderOverrideCredentials(input.Credentials); err != nil {
		return nil, err
	}
	if err := ValidateHeaderOverrideVariableUsage(input.Type, input.Credentials); err != nil {
		return nil, err
	}
	if err := NormalizeProtocolRulesCredentials(input.Credentials); err != nil {
		return nil, err
	}
	input.Credentials = sanitizeAccountCredentials(input.Credentials, supportsStoredOpenAILogin(&Account{
		Platform: input.Platform, Type: input.Type, Credentials: input.Credentials,
	}))

	account, err := buildAccountWithValidatedCredentials(input, accountExtra)
	if err != nil {
		return nil, err
	}
	applyOpenAIAuthorizedIdentityGrant(ctx, account, input.Credentials)
	if err := s.ValidateAccountGroupBindings(ctx, groupIDs); err != nil {
		return nil, err
	}
	account.Proxy = selectedProxy
	if account.IsFireFlyAdobe() {
		if input.ProxyID != nil && *input.ProxyID > 0 && selectedProxy == nil {
			return nil, ErrFireFlyAdobeConfiguration
		}
		if err := s.validateGroupIDsExist(ctx, groupIDs); err != nil {
			return nil, err
		}
		credentials, authErr := s.fireFlyAdobeAuth.ValidateCookie(ctx, account.GetCredential("cookie_header"), selectedProxy)
		if authErr != nil {
			return nil, authErr
		}
		account.Credentials = credentials
		account.AutoPauseOnExpired = true
		if s.accountDuplicateRepo == nil {
			return nil, ErrFireFlyAdobeConfiguration
		}
		if err := s.accountDuplicateRepo.CreateWithAccountGroups(ctx, account, orderedAccountGroups(groupIDs)); err != nil {
			return nil, err
		}
		s.ensureAccountProxyPoolAssignmentBestEffort(ctx, "create", account)
		return s.accountRepo.GetByID(ctx, account.ID)
	}
	if err := s.accountRepo.Create(ctx, account); err != nil {
		return nil, err
	}

	// 绑定分组
	if len(groupIDs) > 0 {
		if err := s.accountRepo.BindGroups(ctx, account.ID, groupIDs); err != nil {
			return nil, err
		}
	}

	AfterAccountCommit(ctx, func(commitCtx context.Context) {
		s.ensureAccountProxyPoolAssignmentBestEffort(commitCtx, "create", account)

		// OAuth 账号：创建后异步设置隐私。
		// 使用 Ensure（幂等）而非 Force：新建账号 Extra 为空时效果相同，但更安全。
		if account.Type == AccountTypeOAuth && !account.IsOpenAISiwc() {
			switch account.Platform {
			case PlatformOpenAI:
				go func() {
					defer func() {
						if r := recover(); r != nil {
							slog.Error("create_account_openai_privacy_panic", "account_id", account.ID, "recover", r)
						}
					}()
					s.EnsureOpenAIPrivacy(context.Background(), account)
				}()
			case PlatformAntigravity:
				go func() {
					defer func() {
						if r := recover(); r != nil {
							slog.Error("create_account_antigravity_privacy_panic", "account_id", account.ID, "recover", r)
						}
					}()
					s.EnsureAntigravityPrivacy(context.Background(), account)
				}()
			}
		}
	})

	return account, nil
}

func (s *adminServiceImpl) UpdateAccount(ctx context.Context, id int64, input *UpdateAccountInput) (*Account, error) {
	if input == nil {
		return nil, errors.New("input is required")
	}
	inputCopy := *input
	input = &inputCopy
	if err := NormalizeHeaderOverrideCredentials(input.Credentials); err != nil {
		return nil, err
	}
	account, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if account.Platform == PlatformTypeSafe && input.Type != "" && input.Type != AccountTypeAPIKey {
		return nil, errors.New("typesafe accounts only support apikey credentials")
	}
	if hasRestrictedShadowSettings(account) && ((input.Extra != nil && !isAllowedExcelShadowExtra(account, input.Extra)) || (input.ProxyPoolConfig != nil && !isExcelProxyEditable(account))) {
		return nil, infraerrors.Newf(http.StatusBadRequest, "SPARK_SHADOW_EXTRA_INHERITED",
			"spark shadow account %d extra and proxy pool config are inherited from its parent", account.ID)
	}
	requestedIntelligenceExtra := maps.Clone(input.Extra)
	if err := validateIntelligenceAccountPolicyPatch(requestedIntelligenceExtra); err != nil {
		return nil, err
	}
	previousEndpointCredentials := maps.Clone(account.Credentials)
	var expectedOpenAICredentials map[string]any
	if supportsStoredOpenAILogin(account) && !input.ReplaceCredentials {
		expectedOpenAICredentials = cloneOpenAIWebCredentials(account.Credentials)
	}
	targetType := account.Type
	if input.Type != "" {
		targetType = input.Type
	}
	if err := validateOpenAISiwcCredentialEdit(account, account.Platform, targetType, input.Credentials, input.ReplaceCredentials); err != nil {
		return nil, err
	}
	modeExtra := account.Extra
	if input.Extra != nil {
		modeExtra = input.Extra
	}
	if err := ValidateAntigravityRequestMode(account.Platform, targetType, modeExtra); err != nil {
		return nil, err
	}
	targetIsFireFly := targetType == AccountTypeFireFly
	if targetIsFireFly && input.Credentials["auth_mode"] == FireFlyAuthModeAdobe && !account.IsFireFlyAdobe() {
		return nil, infraerrors.BadRequest("FIREFLY_AUTH_MODE_IMMUTABLE", "Firefly authentication mode is immutable")
	}
	var fireFlyExpected *Account
	replaceAdobeCookie := false
	if account.Type == AccountTypeFireFly {
		if targetType != account.Type {
			return nil, infraerrors.BadRequest("FIREFLY_AUTH_MODE_IMMUTABLE", "Firefly authentication mode is immutable")
		}
		mode := account.GetCredential("auth_mode")
		if mode == "" {
			mode = FireFlyAuthModeAnonymous
		}
		if incoming, ok := input.Credentials["auth_mode"]; ok && incoming != mode {
			return nil, infraerrors.BadRequest("FIREFLY_AUTH_MODE_IMMUTABLE", "Firefly authentication mode is immutable")
		}
	}
	if account.IsFireFlyAdobe() {
		snapshot := *account
		snapshot.Credentials = maps.Clone(account.Credentials)
		fireFlyExpected = &snapshot
		detached := *account
		detached.Credentials = maps.Clone(account.Credentials)
		detached.Extra = maps.Clone(account.Extra)
		account = &detached
		if input.Credentials != nil {
			for key := range input.Credentials {
				if key != "auth_mode" && key != "cookie_header" {
					return nil, fireFlyCredentialsInvalidError()
				}
			}
			if cookie, exists := input.Credentials["cookie_header"]; exists {
				raw, ok := cookie.(string)
				if !ok {
					return nil, ErrFireFlyAdobeInvalidCookie
				}
				normalized, e := NormalizeFireFlyCookie(raw)
				if e != nil {
					return nil, e
				}
				input.Credentials = map[string]any{"auth_mode": FireFlyAuthModeAdobe, "cookie_header": normalized}
				replaceAdobeCookie = true
			} else {
				input.Credentials = nil
			}
		}
	}
	if targetIsFireFly {
		if account.Platform != PlatformOpenAI {
			return nil, infraerrors.BadRequest("FIREFLY_PLATFORM_UNSUPPORTED", "firefly accounts require openai platform")
		}
		if input.Credentials != nil || account.Type != AccountTypeFireFly {
			credentials, normalizeErr := NormalizeFireFlyAccountCredentials(input.Credentials, true)
			if normalizeErr != nil {
				return nil, normalizeErr
			}
			input.Credentials = credentials
		}
	}
	previousProxyPoolBindingID := account.ProxyPoolBindingAccountID()
	previousProxyID := int64(0)
	if account.ProxyID != nil {
		previousProxyID = *account.ProxyID
	}
	previousProxyPoolCfg, previousProxyPoolConfigured := account.GetProxyPoolConfig()
	requestedTextAsImageExtra := maps.Clone(input.Extra)
	if input.ProxyPoolConfig != nil && input.Extra == nil && !isExcelProxyEditable(account) {
		input.Extra = maps.Clone(account.Extra)
		if input.Extra == nil {
			input.Extra = make(map[string]any)
		}
	}
	var (
		normalizedExtra map[string]any
		proxyPoolCfg    *AccountProxyPoolConfig
	)
	if isExcelProxyEditable(account) && input.ProxyPoolConfig != nil {
		proxyPoolCfg = input.ProxyPoolConfig
		normalizedExtra, err = MergeAccountProxyPoolConfig(account.Extra, proxyPoolCfg)
		if err != nil {
			return nil, err
		}
	}
	if input.Extra != nil {
		normalizedExtra, err = normalizeOpenAILongContextBillingUpdateExtra(account, input)
		if err != nil {
			return nil, err
		}
		normalizedExtra, err = normalizeGrokMediaEligibilityUpdateExtra(account, input, normalizedExtra)
		if err != nil {
			return nil, err
		}
		effectiveType := account.Type
		if input.Type != "" {
			effectiveType = input.Type
		}
		normalizedExtra, err = normalizeOpenAIAutoResetCreditExtra(account.Platform, effectiveType, account.IsShadow(), normalizedExtra)
		if err != nil {
			return nil, err
		}
		normalizedExtra, proxyPoolCfg, err = NormalizeAccountProxyPoolConfigExtra(normalizedExtra, input.ProxyPoolConfig)
		if err != nil {
			return nil, err
		}
	}
	if input.Extra != nil {
		if account.IsBasispointsExcelShadow() {
			localExtra := maps.Clone(account.Extra)
			if localExtra == nil {
				localExtra = make(map[string]any)
			}
			maps.Copy(localExtra, normalizedExtra)
			if input.ProxyPoolConfig != nil && input.ProxyPoolConfig.Count == 0 {
				delete(localExtra, AccountProxyPoolConfigExtraKey)
			}
			normalizedExtra = localExtra
		}
		normalizedExtra, err = normalizeIntelligenceAccountPolicyExtra(account, normalizedExtra, requestedIntelligenceExtra)
		if err != nil {
			return nil, err
		}
	}
	previousProbeIdentity := upstreamBillingProbeIdentity(account)
	previousOllamaUsageIdentity := ollamaCloudUsageIdentity(account)
	previousOpenCodeUsageIdentity := openCodeGoUsageIdentity(account)
	// 安全/身份不变量(影子账号):通用更新路径被 edit/re-auth/refresh/batch 共用,
	// 必须在此守住,否则仅在创建时的保证可被这些路径绕过。
	if hasRestrictedShadowSettings(account) {
		// 影子仅持有白名单本地配置，认证凭据只在母账号。
		if !isAllowedShadowCredentialsUpdate(account, input.Credentials) {
			return nil, infraerrors.Newf(http.StatusBadRequest, "SPARK_SHADOW_NO_CREDENTIALS",
				"shadow accounts do not hold auth credentials; only supported route-local configuration can be updated")
		}
		// 影子 type 不可变——很多上游逻辑按 account.Type 分支(OAuth transform / ChatGPT
		// header 注入 / WS OAuth 决策),改成 apikey 会让 spark 影子被选中后按错误协议转发(外审 G7)。
		if input.Type != "" && input.Type != account.Type {
			return nil, infraerrors.Newf(http.StatusBadRequest, "SPARK_SHADOW_IMMUTABLE_TYPE",
				"shadow account type cannot be changed; it must remain an OpenAI OAuth shadow")
		}
	} else if input.Type != "" && input.Type != account.Type && input.Type != AccountTypeOAuth {
		// 母账号守卫(外审 D/P1):有 spark 影子的账号不能把 type 改出 OpenAI OAuth——影子读透母
		// 凭据,母变成 apikey/setup_token 会让影子被调度后按错协议失败(resolveCredentialAccount
		// 必报错)。须先删影子再改 type。
		shadows, serr := s.accountRepo.ListShadowsByParent(ctx, id)
		if serr != nil {
			return nil, serr
		}
		if len(shadows) > 0 {
			return nil, infraerrors.New(http.StatusBadRequest, "SPARK_SHADOW_PARENT_IMMUTABLE_TYPE",
				"cannot change account type while it has a shadow; delete the shadow first")
		}
	}
	account.Credentials = FilterLegacyHeaderOverrideCredentials(account.Credentials)
	wasOveragesEnabled := account.IsOveragesEnabled()

	if input.Name != "" {
		account.Name = input.Name
	}
	if input.Type != "" {
		account.Type = input.Type
	}
	if input.Notes != nil {
		account.Notes = normalizeAccountNotes(input.Notes)
	}
	if hasRestrictedShadowSettings(account) && input.Credentials != nil {
		if err := NormalizeHeaderOverrideCredentials(input.Credentials); err != nil {
			return nil, err
		}
		account.Credentials = sanitizeShadowCredentials(account, input.Credentials)
	} else if targetIsFireFly && input.Credentials != nil {
		// FireFly 只允许匿名凭证数量，必须整对象替换，不能沿用通用敏感字段保留语义。
		account.Credentials = maps.Clone(input.Credentials)
	} else if input.ReplaceCredentials {
		account.Credentials = maps.Clone(input.Credentials)
	} else if len(input.Credentials) > 0 {
		if account.IsOpenAISiwc() {
			account.Credentials = MergeCredentials(account.Credentials, input.Credentials)
		} else if account.Platform == PlatformOpenAI && targetType == AccountTypeWeb {
			// OpenAI Web 编辑页只拥有 model_mapping。邮箱、mailbox/provider 标识和
			// 会话凭据都不展示，因此必须按增量合并，不能把未提交的隐藏字段删除。
			account.Credentials = MergeOpenAIWebCredentialEdit(account.Credentials, maps.Clone(input.Credentials))
		} else {
			// 敏感子键采用"incoming 没提供就保留"的合并语义：前端响应已脱敏，
			// 全对象 PUT 编辑时不会再带回 token，避免覆盖时清空已有凭证。
			account.Credentials = MergePreservingSensitiveCreds(account.Credentials, input.Credentials)
		}
		// 校验并规范化请求头覆写配置（header 名小写化、格式检查）
		if err := NormalizeHeaderOverrideCredentials(account.Credentials); err != nil {
			return nil, err
		}
		if err := NormalizeProtocolRulesCredentials(account.Credentials); err != nil {
			return nil, err
		}
		if supportsStoredOpenAILogin(account) {
			mergeStoredOpenAILoginInputs(previousEndpointCredentials, input.Credentials, account.Credentials)
		}
		account.Credentials = sanitizeAccountCredentials(account.Credentials, supportsStoredOpenAILogin(account))
	}
	if supportsStoredOpenAILogin(account) && input.Credentials != nil {
		if !input.ReplaceCredentials {
			preserveOpenAIAuthorizedIdentity(previousEndpointCredentials, account.Credentials, input.Credentials)
		}
		applyOpenAIAuthorizedIdentityGrant(ctx, account, input.Credentials)
	}
	// 放在 credentials 分支之外：只改账号类型（不带 credentials）的更新同样要拦，
	// 否则 api_key 账号改成 OAuth 后会把带变量的覆写值留在 OAuth 账号上。
	if err := ValidateHeaderOverrideVariableUsage(account.Type, account.Credentials); err != nil {
		return nil, err
	}
	// Extra 使用 map：需要区分“未提供(nil)”与“显式清空({})”。
	// 关闭配额限制时前端会删除 quota_* 键并提交 extra:{}，此时也必须落库。
	requestedProbeEnabledUpdate := input.ProbeEnabled
	requestedRateSyncEnabledUpdate := input.RateSyncEnabled
	groupSyncUpdate := input.GroupSyncEnabled
	if isExcelProxyEditable(account) && input.ProxyPoolConfig != nil {
		account.Extra = normalizedExtra
	}
	if input.Extra != nil {
		requestedProbeEnabled, hasRequestedProbeEnabled := normalizedExtra[UpstreamBillingProbeEnabledExtraKey]
		if hasRequestedProbeEnabled {
			enabled, ok := requestedProbeEnabled.(bool)
			if !ok {
				return nil, infraerrors.BadRequest("INVALID_UPSTREAM_BILLING_PROBE_ENABLED", "upstream_billing_probe_enabled must be a boolean")
			}
			if requestedProbeEnabledUpdate != nil && *requestedProbeEnabledUpdate != enabled {
				return nil, infraerrors.BadRequest("CONFLICTING_UPSTREAM_BILLING_PROBE_ENABLED", "conflicting upstream_billing_probe_enabled values")
			}
			requestedProbeEnabledUpdate = &enabled
		}
		delete(normalizedExtra, UpstreamBillingProbeEnabledExtraKey)
		delete(normalizedExtra, UpstreamBillingRateSyncEnabledExtraKey)
		delete(normalizedExtra, UpstreamBillingGroupSyncEnabledExtraKey)
		delete(normalizedExtra, UpstreamBillingProbeExtraKey)
		delete(normalizedExtra, OllamaCloudUsageSessionExtraKey)
		delete(normalizedExtra, OllamaCloudUsageAutoRefreshExtraKey)
		delete(normalizedExtra, OllamaCloudUsageSnapshotExtraKey)
		delete(normalizedExtra, OpenCodeGoUsageAutoRefreshExtraKey)
		delete(normalizedExtra, OpenCodeGoUsageSnapshotExtraKey)
		// 目录观察和能力 metadata 只由同步写入。表单里的旧值或注入值不能进入本次更新。
		delete(normalizedExtra, grokObservedModelsExtraKey)
		delete(normalizedExtra, UpstreamModelMetadataExtraKey)
		delete(normalizedExtra, AntigravityModelCapabilitiesExtraKey)
		delete(normalizedExtra, OpenAISiwcModelCatalogExtraKey)
		delete(normalizedExtra, OpenAISiwcModelCatalogRevisionExtraKey)
		// 保留配额用量和专用服务受管字段，防止普通账号编辑意外覆盖。
		for _, key := range []string{
			"quota_used",
			"quota_daily_used",
			"quota_daily_start",
			"quota_weekly_used",
			"quota_weekly_start",
			grokBillingExtraKey,
			grokObservedModelsExtraKey,
			UpstreamModelMetadataExtraKey,
			AntigravityModelCapabilitiesExtraKey,
			OpenAISiwcModelCatalogExtraKey,
			OpenAISiwcModelCatalogRevisionExtraKey,
			UpstreamBillingProbeEnabledExtraKey,
			UpstreamBillingRateSyncEnabledExtraKey,
			UpstreamBillingGroupSyncEnabledExtraKey,
			UpstreamBillingProbeExtraKey,
			OllamaCloudUsageSessionExtraKey,
			OllamaCloudUsageAutoRefreshExtraKey,
			OllamaCloudUsageSnapshotExtraKey,
			OpenAIAutoResetCreditStateExtraKey,
			OpenCodeGoUsageAutoRefreshExtraKey,
			OpenCodeGoUsageSnapshotExtraKey,
		} {
			if v, ok := account.Extra[key]; ok {
				normalizedExtra[key] = v
			}
		}
		normalizedExtra = prepareCodexFingerprintExtraForUpdate(account, normalizedExtra)
		account.Extra = normalizedExtra
		if account.Platform == PlatformAntigravity && wasOveragesEnabled && !account.IsOveragesEnabled() {
			delete(account.Extra, "antigravity_credits_overages") // 清理旧版 overages 运行态
			// 清除 AICredits 限流 key
			if rawLimits, ok := account.Extra[modelRateLimitsKey].(map[string]any); ok {
				delete(rawLimits, creditsExhaustedKey)
			}
		}
		if account.Platform == PlatformAntigravity && !wasOveragesEnabled && account.IsOveragesEnabled() {
			delete(account.Extra, modelRateLimitsKey)
			delete(account.Extra, "antigravity_credits_overages") // 清理旧版 overages 运行态
		}
		// 校验并预计算固定时间重置的下次重置时间
		if err := ValidateQuotaResetConfig(account.Extra); err != nil {
			return nil, err
		}
		ComputeQuotaResetAt(account.Extra)
		NormalizeFixedQuotaWindows(account.Extra)
	}
	if input.Extra == nil {
		account.Extra = prepareCodexFingerprintExtraForUpdate(account, account.Extra)
	}
	if err := validateSeedreamAccountCredentials(account, input.Credentials, previousEndpointCredentials); err != nil {
		return nil, err
	}
	if err := normalizeImagesEditsTextAsImageUpdate(account, requestedTextAsImageExtra); err != nil {
		return nil, err
	}
	if groupSyncUpdate != nil && *groupSyncUpdate {
		if requestedProbeEnabledUpdate != nil && !*requestedProbeEnabledUpdate {
			return nil, ErrUpstreamBillingGroupSyncRequiresProbe
		}
		requestedProbeEnabledUpdate = groupSyncUpdate
	}
	if requestedRateSyncEnabledUpdate != nil && *requestedRateSyncEnabledUpdate {
		if requestedProbeEnabledUpdate != nil && !*requestedProbeEnabledUpdate {
			return nil, infraerrors.BadRequest(
				"UPSTREAM_BILLING_RATE_SYNC_REQUIRES_PROBE",
				"upstream billing rate sync requires upstream billing probe",
			)
		}
		enabled := true
		requestedProbeEnabledUpdate = &enabled
	}
	if requestedProbeEnabledUpdate != nil && !*requestedProbeEnabledUpdate {
		disabled := false
		requestedRateSyncEnabledUpdate = &disabled
		groupSyncUpdate = &disabled
	}
	if (requestedProbeEnabledUpdate != nil && *requestedProbeEnabledUpdate) ||
		(requestedRateSyncEnabledUpdate != nil && *requestedRateSyncEnabledUpdate) {
		if !isUpstreamBillingProbeAccount(account) {
			return nil, ErrUpstreamBillingProbeAccountInvalid
		}
	}
	if account.Extra == nil && (requestedProbeEnabledUpdate != nil || requestedRateSyncEnabledUpdate != nil || groupSyncUpdate != nil) {
		account.Extra = make(map[string]any)
	}
	if requestedProbeEnabledUpdate != nil {
		account.Extra[UpstreamBillingProbeEnabledExtraKey] = *requestedProbeEnabledUpdate
	}
	if requestedRateSyncEnabledUpdate != nil {
		account.Extra[UpstreamBillingRateSyncEnabledExtraKey] = *requestedRateSyncEnabledUpdate
	}
	if groupSyncUpdate != nil {
		account.Extra[UpstreamBillingGroupSyncEnabledExtraKey] = *groupSyncUpdate
	}
	// Excel owns business routing; other credential shadows remain parent-managed.
	if input.ProxyID != nil && (!hasRestrictedShadowSettings(account) || isExcelProxyEditable(account)) {
		if *input.ProxyID < 0 {
			return nil, infraerrors.BadRequest("PROXY_ID_INVALID", "proxy_id must be zero or positive")
		}
		// 0 表示清除代理（前端发送 0 而不是 null 来表达清除意图）
		if *input.ProxyID == 0 {
			account.ProxyID = nil
		} else {
			account.ProxyID = input.ProxyID
		}
		account.Proxy = nil // 清除关联对象，防止 GORM Save 时根据 Proxy.ID 覆盖 ProxyID
	}
	if proxyPoolCfg == nil {
		if cfg, configured := account.GetProxyPoolConfig(); configured {
			proxyPoolCfg = &cfg
		}
	}
	var selectedProxy *Proxy
	if account.ProxyID != nil && *account.ProxyID > 0 {
		if account.Proxy != nil && account.Proxy.ID == *account.ProxyID {
			selectedProxy = account.Proxy
		} else if s.proxyRepo != nil {
			selectedProxy, err = s.proxyRepo.GetByID(ctx, *account.ProxyID)
			if err != nil {
				return nil, err
			}
		}
	}
	if err := ValidateAccountProxyPoolCombination(proxyPoolCfg, selectedProxy); err != nil {
		return nil, err
	}
	if account.IsBasispointsExcelShadow() && input.ProxyID != nil && *input.ProxyID > 0 && selectedProxy == nil {
		return nil, infraerrors.BadRequest("PROXY_NOT_FOUND", "selected proxy is unavailable")
	}
	account.Proxy = selectedProxy
	if !reflect.DeepEqual(previousProbeIdentity, upstreamBillingProbeIdentity(account)) && account.Extra != nil {
		delete(account.Extra, UpstreamBillingProbeExtraKey)
		if !isUpstreamBillingProbeAccount(account) {
			delete(account.Extra, UpstreamBillingProbeEnabledExtraKey)
			delete(account.Extra, UpstreamBillingRateSyncEnabledExtraKey)
			delete(account.Extra, UpstreamBillingGroupSyncEnabledExtraKey)
		}
	}
	if account.Extra != nil {
		if !IsOllamaCloudUsageAccount(account) {
			delete(account.Extra, OllamaCloudUsageSessionExtraKey)
			delete(account.Extra, OllamaCloudUsageAutoRefreshExtraKey)
			delete(account.Extra, OllamaCloudUsageSnapshotExtraKey)
		} else if !reflect.DeepEqual(previousOllamaUsageIdentity, ollamaCloudUsageIdentity(account)) {
			delete(account.Extra, OllamaCloudUsageSessionExtraKey)
			delete(account.Extra, OllamaCloudUsageAutoRefreshExtraKey)
			delete(account.Extra, OllamaCloudUsageSnapshotExtraKey)
		}
	}
	// OpenCode Go 受管键：身份改变或不再 eligible 时随本次写入清除，防止跨组污染。
	// （代理变化只失效快照而保留开关，由 repository 合并层在锁定的 DB 行上裁决。）
	if account.Extra != nil {
		if !IsOpenCodeGoUsageAccount(account) {
			delete(account.Extra, OpenCodeGoUsageAutoRefreshExtraKey)
			delete(account.Extra, OpenCodeGoUsageSnapshotExtraKey)
		} else if !reflect.DeepEqual(previousOpenCodeUsageIdentity, openCodeGoUsageIdentity(account)) {
			delete(account.Extra, OpenCodeGoUsageAutoRefreshExtraKey)
			delete(account.Extra, OpenCodeGoUsageSnapshotExtraKey)
		}
	}
	// 只在指针非 nil 时更新 Concurrency（支持设置为 0）
	if input.Concurrency != nil {
		account.Concurrency = normalizeAccountConcurrency(account.Platform, account.Type, *input.Concurrency)
	}
	// 只在指针非 nil 时更新 Priority（支持设置为 0）
	if input.Priority != nil {
		account.Priority = *input.Priority
	}
	if input.RateMultiplier != nil {
		if *input.RateMultiplier < 0 {
			return nil, errors.New("rate_multiplier must be >= 0")
		}
		// 同步开启时倍率归上游所有，手工值活不过下一次成功探测（表现为"改了又自己
		// 变回去"），与批量路径一样直接拒绝。判断的是本次请求生效后的状态：上面
		// 已把请求携带的两个开关落进 account.Extra，所以"同一请求关闭同步 + 改倍率"
		// （用户显式收回所有权）会走到这里时读到 false，正常放行。
		if upstreamBillingRateSyncEnabled(account) {
			return nil, ErrUpstreamBillingRateSyncConflict
		}
		account.RateMultiplier = input.RateMultiplier
	}
	if input.LoadFactor != nil {
		if *input.LoadFactor <= 0 {
			account.LoadFactor = nil // 0 或负数表示清除
		} else if *input.LoadFactor > 10000 {
			return nil, errors.New("load_factor must be <= 10000")
		} else {
			account.LoadFactor = input.LoadFactor
		}
	}
	if input.Status != "" {
		account.Status = input.Status
	}
	if input.ExpiresAt != nil {
		if *input.ExpiresAt <= 0 {
			account.ExpiresAt = nil
		} else {
			expiresAt := time.Unix(*input.ExpiresAt, 0)
			account.ExpiresAt = &expiresAt
		}
	}
	if input.AutoPauseOnExpired != nil {
		account.AutoPauseOnExpired = *input.AutoPauseOnExpired
	}

	if err := ValidateOpenAIAllowCreditsExtra(account, account.Extra); err != nil {
		return nil, err
	}

	// 先验证分组是否存在（在任何写操作之前）
	if input.GroupIDs != nil {
		if err := s.validateGroupIDsExist(ctx, *input.GroupIDs); err != nil {
			return nil, err
		}
		if err := s.ValidateAccountGroupBindings(ctx, *input.GroupIDs); err != nil {
			return nil, err
		}

		// 检查混合渠道风险（除非用户已确认）
		if !input.SkipMixedChannelCheck {
			if err := s.checkMixedChannelRisk(ctx, account.ID, account.Platform, *input.GroupIDs); err != nil {
				return nil, err
			}
		}
	}

	if fireFlyExpected != nil {
		if !replaceAdobeCookie {
			account.Credentials = maps.Clone(fireFlyExpected.Credentials)
		}
		if replaceAdobeCookie {
			credentials, e := s.fireFlyAdobeAuth.ValidateCookie(ctx, account.GetCredential("cookie_header"), selectedProxy)
			if e != nil {
				return nil, e
			}
			account.Credentials = credentials
		}
		repo, ok := s.accountRepo.(FireFlyAdobeAccountUpdateRepository)
		if !ok {
			return nil, ErrFireFlyAdobeConfiguration
		}
		applied, e := repo.UpdateFireFlyAccountIfUnchanged(ctx, fireFlyExpected, account, input.GroupIDs)
		if e != nil {
			return nil, e
		}
		if !applied {
			return nil, ErrFireFlyAdobeConflict
		}
		if s.proxyResolver != nil && input.ProxyID != nil {
			s.proxyResolver.ClearAccountProxyPoolAssignment(ctx, previousProxyPoolBindingID)
		}
		if replaceAdobeCookie || !sameFireFlyProxy(fireFlyExpected.ProxyID, account.ProxyID) {
			s.fireFlyAdobeAuth.InvalidateAccount(id)
		}
		return s.accountRepo.GetByID(ctx, id)
	}
	billingSettingsAppliedAtomically := false
	updater := s.accountBillingRepo
	if updater == nil {
		// Unit tests and narrow internal callers may construct adminServiceImpl
		// directly; production wiring requires this capability through
		// AdminAccountRepository.
		updater, _ = s.accountRepo.(AccountBillingSettingsRepository)
	}
	if updater != nil {
		if err := updater.UpdateWithAccountBillingSettings(
			ctx, account, AccountBillingSettingsUpdate{
				ProbeEnabled: requestedProbeEnabledUpdate, RateSyncEnabled: requestedRateSyncEnabledUpdate,
				GroupSyncEnabled: groupSyncUpdate, RateMultiplier: input.RateMultiplier,
				SetName: input.Name != "", SetNotes: input.Notes != nil,
				ExpectedOpenAICredentials: expectedOpenAICredentials,
			},
		); err != nil {
			return nil, err
		}
		billingSettingsAppliedAtomically = true
	}
	if !billingSettingsAppliedAtomically {
		if err := s.accountRepo.Update(ctx, account); err != nil {
			return nil, err
		}
		if (requestedProbeEnabledUpdate != nil || requestedRateSyncEnabledUpdate != nil || groupSyncUpdate != nil) &&
			isUpstreamBillingProbeAccount(account) {
			settings := make(map[string]any, 3)
			if requestedProbeEnabledUpdate != nil {
				settings[UpstreamBillingProbeEnabledExtraKey] = *requestedProbeEnabledUpdate
			}
			if requestedRateSyncEnabledUpdate != nil {
				settings[UpstreamBillingRateSyncEnabledExtraKey] = *requestedRateSyncEnabledUpdate
			}
			if groupSyncUpdate != nil {
				settings[UpstreamBillingGroupSyncEnabledExtraKey] = *groupSyncUpdate
			}
			if err := s.accountRepo.UpdateExtra(ctx, account.ID, settings); err != nil {
				return nil, err
			}
		}
	}

	// Parent proxy changes propagate only to Spark; Excel routing stays local.
	// Updating a child never propagates its selection to the parent or siblings.
	if input.ProxyID != nil && !hasRestrictedShadowSettings(account) {
		if err := s.propagateProxyToShadows(ctx, id, account.ProxyID); err != nil {
			return nil, err
		}
	}
	currentProxyPoolCfg, currentProxyPoolConfigured := account.GetProxyPoolConfig()
	proxyPoolConfigChanged := previousProxyPoolConfigured != currentProxyPoolConfigured ||
		(previousProxyPoolConfigured && currentProxyPoolConfigured && previousProxyPoolCfg != currentProxyPoolCfg)
	currentProxyID := int64(0)
	if account.ProxyID != nil {
		currentProxyID = *account.ProxyID
	}
	if proxyPoolConfigChanged && !hasRestrictedShadowSettings(account) {
		if err := s.propagateProxyPoolConfigToShadows(ctx, id, currentProxyPoolCfg, currentProxyPoolConfigured); err != nil {
			return nil, err
		}
	}
	proxyPoolAssignmentChanged := input.ProxyPoolConfig != nil || proxyPoolConfigChanged || previousProxyID != currentProxyID
	if s.proxyResolver != nil && proxyPoolAssignmentChanged {
		s.proxyResolver.ClearAccountProxyPoolAssignment(ctx, previousProxyPoolBindingID)
	}

	// 绑定分组
	if input.GroupIDs != nil {
		if err := s.accountRepo.BindGroups(ctx, account.ID, *input.GroupIDs); err != nil {
			return nil, err
		}
	}

	// 事务内避免通过基础 repository client 发起事务外重查；调用方会在提交后读取。
	if dbent.TxFromContext(ctx) != nil {
		return account, nil
	}
	// 重新查询以确保返回完整数据（包括正确的 Proxy 关联对象）
	updated, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if proxyPoolAssignmentChanged {
		s.ensureAccountProxyPoolAssignmentBestEffort(ctx, "update", updated)
	}
	return updated, nil
}

type lockedAccountTransactionRepository interface {
	WithLockedAccount(context.Context, int64, func(context.Context, *Account) error) error
}

func nextManualTokenVersion(credentials map[string]any) int64 {
	current := (&Account{Credentials: credentials}).GetCredentialAsInt64("_token_version")
	next := time.Now().UnixMilli()
	if next <= current {
		return current + 1
	}
	return next
}

func replaceOpenAIAuthenticationCredentials(credentials map[string]any, mode OpenAICredentialMode) map[string]any {
	if credentials == nil || mode == "" {
		return credentials
	}

	deleteKeys := func(keys ...string) {
		for _, key := range keys {
			delete(credentials, key)
		}
	}
	deleteAgentIdentity := func() {
		deleteKeys("agent_runtime_id", "agent_private_key", "task_id")
	}
	deleteSession := func() {
		deleteKeys(
			"refresh_token", "id_token", "expires_at", "expires_in", "client_id",
			"session", "cookie_header", "cookies", "password", "login_method",
			"mail_provider_id", "mailbox_id", "updated_at",
		)
	}

	switch mode {
	case OpenAICredentialModeSession:
		deleteAgentIdentity()
		deleteKeys(openAIAuthModeCredentialKey, openAIAuthModeLegacyCredentialKey)
	case OpenAICredentialModeAgentIdentity:
		deleteSession()
		deleteKeys("access_token", openAIAuthModeLegacyCredentialKey, "token_type")
		credentials[openAIAuthModeCredentialKey] = OpenAIAuthModeAgentIdentity
	case OpenAICredentialModePAT:
		deleteSession()
		deleteAgentIdentity()
		credentials[openAIAuthModeCredentialKey] = OpenAIAuthModePersonalAccessToken
		credentials = NormalizeOpenAIPersonalAccessTokenCredentials(nil, nil, credentials)
	}
	return credentials
}

func markAccountErrorStateCleared(account *Account) {
	if account == nil {
		return
	}
	account.Status = StatusActive
	account.ErrorMessage = ""
	if !account.IsOpenAISiwc() {
		account.Schedulable = true
	}
	account.RateLimitedAt = nil
	account.RateLimitResetAt = nil
	account.OverloadUntil = nil
	account.TempUnschedulableUntil = nil
	account.TempUnschedulableReason = ""
	if account.Extra != nil {
		delete(account.Extra, "antigravity_quota_scopes")
		delete(account.Extra, modelRateLimitsKey)
	}
}

// UpdateAccountAndClearError locks the latest account row, revalidates its
// identity, incrementally merges credentials/extra, and clears all persistent
// error state in one transaction. Runtime blocker cleanup happens only after
// commit.
func (s *adminServiceImpl) UpdateAccountAndClearError(ctx context.Context, id int64, input *UpdateAccountInput) (*Account, error) {
	if input == nil {
		return nil, errors.New("input is required")
	}
	lockedRepo, ok := s.accountRepo.(lockedAccountTransactionRepository)
	if !ok {
		return nil, errors.New("account repository does not support locked updates")
	}

	if err := NormalizeHeaderOverrideCredentials(input.Credentials); err != nil {
		return nil, err
	}
	var committedSnapshot *Account
	err := lockedRepo.WithLockedAccount(ctx, id, func(txCtx context.Context, current *Account) error {
		if err := validateLockedReauthorizationAccount(current, input.RequiredPlatform, input.AllowedCurrentTypes); err != nil {
			return err
		}

		updateInput := *input
		// Imported Web access tokens must never inherit a refresh token issued to
		// another client. Compare against the locked row, not the handler snapshot.
		importedClient := stringCredential(input.Credentials, "client_id")
		webGrant := input.OpenAICredentialMode == OpenAICredentialModeSession && IsOpenAIWebAccount(current) &&
			(importedClient != "" || stringCredential(input.Credentials, "access_token") != "")
		refresh := stringCredential(input.Credentials, "refresh_token")
		sameIdentity := !openAILoginMetadataIdentityChanged(current.Credentials, stringCredential(input.Credentials, "email"),
			stringCredential(input.Credentials, "chatgpt_account_id"), stringCredential(input.Credentials, "chatgpt_user_id"))
		if webGrant && importedClient == "" {
			importedClient = OpenAIWebClientIDFromAccount(current)
		}
		if webGrant && refresh == "" && sameIdentity && importedClient == OpenAIWebClientIDFromAccount(current) && !OpenAIWebRefreshTokenKnownInvalid(current) {
			refresh = OpenAIWebRefreshTokenFromAccount(current)
		}
		updateInput.Credentials = MergeCredentials(FilterLegacyHeaderOverrideCredentials(current.Credentials), maps.Clone(input.Credentials))
		if supportsStoredOpenAILogin(current) && input.OpenAICredentialMode == OpenAICredentialModeSession {
			mergeStoredOpenAILoginInputs(current.Credentials, input.Credentials, updateInput.Credentials)
		}
		if webGrant {
			updateInput.Credentials = cloneOpenAIWebCredentials(updateInput.Credentials)
			if !sameIdentity && input.Credentials["session"] == nil {
				for _, key := range []string{"session", "cookie_header", "cookies", "session_token", "id_token"} {
					if _, supplied := input.Credentials[key]; !supplied {
						delete(updateInput.Credentials, key)
					}
				}
			}
			updateInput.Credentials["client_id"] = importedClient
			if refresh == "" {
				clearOpenAIWebRefreshCredentials(updateInput.Credentials)
			} else {
				setOpenAIWebRefreshCredentials(updateInput.Credentials, refresh, importedClient)
			}
		}
		for _, key := range input.CredentialKeysToDelete {
			delete(updateInput.Credentials, key)
		}
		updateInput.Credentials = replaceOpenAIAuthenticationCredentials(updateInput.Credentials, input.OpenAICredentialMode)
		if input.OpenAICredentialMode == "" {
			updateInput.Credentials = NormalizeOpenAIPersonalAccessTokenCredentials(current, nil, updateInput.Credentials)
		}
		// Manual/directed credential replacement participates in the same version
		// protocol as OAuth refreshes. The row lock makes this monotonic even when
		// several administrators reauthorize the same account concurrently.
		updateInput.Credentials["_token_version"] = nextManualTokenVersion(current.Credentials)
		updateInput.ReplaceCredentials = true

		cleanedExtra := maps.Clone(current.Extra)
		if cleanedExtra == nil {
			cleanedExtra = make(map[string]any)
		}
		for key, value := range input.Extra {
			cleanedExtra[key] = value
		}
		delete(cleanedExtra, "antigravity_quota_scopes")
		delete(cleanedExtra, modelRateLimitsKey)
		updateInput.Extra = cleanedExtra

		updated, err := s.UpdateAccount(txCtx, id, &updateInput)
		if err != nil {
			return err
		}
		if err := s.clearAccountErrorState(txCtx, id); err != nil {
			return err
		}
		markAccountErrorStateCleared(updated)
		committedSnapshot = updated
		return nil
	})
	if err != nil {
		return nil, err
	}
	if committedSnapshot == nil {
		return nil, errors.New("account update committed without a snapshot")
	}

	if s.runtimeBlocker != nil {
		s.runtimeBlocker.ClearAccountSchedulingBlock(id)
	}
	if s.tokenCacheInvalidator != nil && (committedSnapshot.IsOAuth() || IsOpenAIWebAccount(committedSnapshot)) {
		baseCtx := context.Background()
		if ctx != nil {
			baseCtx = context.WithoutCancel(ctx)
		}
		invalidateCtx, cancel := context.WithTimeout(baseCtx, adminTokenCacheInvalidateTimeout)
		defer cancel()
		if invalidateErr := s.tokenCacheInvalidator.InvalidateToken(invalidateCtx, committedSnapshot); invalidateErr != nil {
			slog.Warn("admin_account_reauthorization.invalidate_token_failed", "account_id", id, "error", invalidateErr)
		}
	}
	return committedSnapshot, nil
}

func validateLockedReauthorizationAccount(account *Account, requiredPlatform string, allowedTypes []string) error {
	if account == nil {
		return ErrAccountNotFound
	}
	if account.IsOpenAISiwc() {
		return infraerrors.BadRequest("OPENAI_SIWC_CREDENTIALS_MANAGED", "use SIWC authorization to update this account")
	}
	if requiredPlatform != "" && account.Platform != requiredPlatform {
		return infraerrors.BadRequest("ACCOUNT_REAUTH_TARGET_CHANGED", "account platform changed before credentials were updated")
	}
	if len(allowedTypes) == 0 {
		return nil
	}
	for _, allowedType := range allowedTypes {
		if account.Type == allowedType {
			return nil
		}
	}
	return infraerrors.BadRequest("ACCOUNT_REAUTH_TARGET_CHANGED", "account type changed before credentials were updated")
}

func (s *adminServiceImpl) clearAccountErrorState(ctx context.Context, id int64) error {
	if err := s.accountRepo.ClearError(ctx, id); err != nil {
		return err
	}
	if err := s.accountRepo.ClearRateLimit(ctx, id); err != nil {
		return err
	}
	if err := s.accountRepo.ClearAntigravityQuotaScopes(ctx, id); err != nil {
		return err
	}
	if err := s.accountRepo.ClearModelRateLimits(ctx, id); err != nil {
		return err
	}
	return s.accountRepo.ClearTempUnschedulable(ctx, id)
}

// UpdateAccountExtra 仅对 Extra JSONB 做 key 级合并，避免覆盖其它运行态键
// （如 model_rate_limits / passive_usage_* 等）。
func (s *adminServiceImpl) UpdateAccountExtra(ctx context.Context, id int64, updates map[string]any) error {
	account, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if !matchesSIWCUsageSourceBinding(ctx, account) {
		return errSIWCQuotaUnavailable
	}
	if err := ValidateAntigravityRequestMode(account.Platform, account.Type, updates); err != nil {
		return err
	}
	if hasRestrictedShadowSettings(account) && len(updates) > 0 && !isAllowedExcelShadowExtra(account, updates) {
		return infraerrors.Newf(http.StatusBadRequest, "SPARK_SHADOW_EXTRA_INHERITED",
			"spark shadow account %d extra is inherited from its parent", account.ID)
	}
	_, lmDetectorSelected := updates[IntelligenceDetectionLMDetectorConfigExtraKey]
	if lmDetectorSelected {
		updates, err = normalizeIntelligenceAccountPolicyExtra(account, updates, updates)
		if err != nil {
			return err
		}
	}
	if err := ValidateOpenAIImagesEditsTextAsImageExtra(account.Platform, account.Type, updates); err != nil {
		return err
	}
	updates = sanitizedCodexFingerprintExtraUpdates(updates)
	updates = stripOpenAIAutoResetCreditManagedExtra(updates, true)
	delete(updates, UpstreamBillingProbeEnabledExtraKey)
	delete(updates, UpstreamBillingRateSyncEnabledExtraKey)
	delete(updates, UpstreamBillingGroupSyncEnabledExtraKey)
	delete(updates, UpstreamBillingProbeExtraKey)
	delete(updates, OllamaCloudUsageSessionExtraKey)
	delete(updates, OllamaCloudUsageAutoRefreshExtraKey)
	delete(updates, OllamaCloudUsageSnapshotExtraKey)
	delete(updates, OpenCodeGoUsageAutoRefreshExtraKey)
	delete(updates, OpenCodeGoUsageSnapshotExtraKey)
	if _, exists := updates[openAILongContextBillingEnabledKey]; exists {
		account, err := s.accountRepo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if err := ValidateOpenAILongContextBillingExtra(account.Platform, updates); err != nil {
			return err
		}
	}
	proxyPoolConfigChanged := false
	if raw, exists := updates[AccountProxyPoolConfigExtraKey]; exists {
		account, err := s.accountRepo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		var cfg *AccountProxyPoolConfig
		if raw != nil {
			tempExtra := maps.Clone(account.Extra)
			if tempExtra == nil {
				tempExtra = make(map[string]any)
			}
			tempExtra[AccountProxyPoolConfigExtraKey] = raw
			parsed, ok := AccountProxyPoolConfigFromExtra(tempExtra)
			if !ok {
				return infraerrors.BadRequest("PROXY_POOL_BINDING_COUNT_INVALID", "proxy_pool_config is invalid")
			}
			cfg = &parsed
			updates[AccountProxyPoolConfigExtraKey] = map[string]any{"count": parsed.Count, "concurrency": parsed.Concurrency}
		}
		if err := ValidateAccountProxyPoolConfig(cfg); err != nil {
			return err
		}
		if err := ValidateAccountProxyPoolCombination(cfg, account.Proxy); err != nil {
			return err
		}
		proxyPoolConfigChanged = true
	}
	finalAccount := *account
	finalAccount.Extra = maps.Clone(account.Extra)
	if finalAccount.Extra == nil {
		finalAccount.Extra = make(map[string]any)
	}
	maps.Copy(finalAccount.Extra, updates)
	if err := ValidateOpenAIAllowCreditsExtra(&finalAccount, updates); err != nil {
		return err
	}
	if err := normalizeImagesEditsTextAsImageUpdate(&finalAccount, updates); err != nil {
		return err
	}
	if enabled, _ := account.Extra[openAIImagesEditsTextAsImageKey].(bool); enabled && !finalAccount.SupportsOpenAIImagesEditsTextAsImage() {
		updates = maps.Clone(updates)
		if updates == nil {
			updates = make(map[string]any)
		}
		updates[openAIImagesEditsTextAsImageKey] = false
	}
	if len(updates) == 0 {
		return nil
	}
	if err := s.accountRepo.UpdateExtra(ctx, id, updates); err != nil {
		return err
	}
	if proxyPoolConfigChanged && s.proxyResolver != nil {
		s.proxyResolver.ClearAccountProxyPoolAssignment(ctx, id)
	}
	return nil
}

// BulkUpdateAccounts updates multiple accounts in one request.
// It merges ordinary credentials/extra keys, while normalized FireFly credentials replace the whole object.
func (s *adminServiceImpl) BulkUpdateAccounts(ctx context.Context, input *BulkUpdateAccountsInput) (*BulkUpdateAccountsResult, error) {
	if input == nil {
		return nil, errors.New("input is required")
	}
	// Guard the caller's Extra, not the typed proxy patch synthesized below.
	callerExtra := maps.Clone(input.Extra)
	if err := ValidateAntigravityRequestMode(PlatformAntigravity, AccountTypeOAuth, callerExtra); err != nil {
		return nil, err
	}
	if err := validateIntelligenceAccountPolicyPatch(callerExtra); err != nil {
		return nil, err
	}
	_, intelligencePolicySelected := callerExtra[IntelligenceDetectionLMDetectorConfigExtraKey]
	inputCopy := *input
	input = &inputCopy
	input.Extra = maps.Clone(input.Extra)
	if err := ValidateAccountProxyPoolConfig(input.ProxyPoolConfig); err != nil {
		return nil, err
	}
	if input.ProxyID != nil && *input.ProxyID < 0 {
		return nil, infraerrors.BadRequest("PROXY_ID_INVALID", "proxy_id must be zero or positive")
	}
	if input.ProxyPoolConfig != nil {
		if input.Extra == nil {
			input.Extra = make(map[string]any)
		}
		if input.ProxyPoolConfig.Count == 0 {
			input.Extra[AccountProxyPoolConfigExtraKey] = nil
		} else {
			input.Extra[AccountProxyPoolConfigExtraKey] = map[string]any{
				"count":       input.ProxyPoolConfig.Count,
				"concurrency": input.ProxyPoolConfig.Concurrency,
			}
		}
	}

	// Managed probe/session state may only enter through dedicated typed endpoints.
	input.Extra = sanitizedCodexFingerprintExtraUpdates(input.Extra)
	input.Extra = stripOpenAIAutoResetCreditManagedExtra(input.Extra, true)
	delete(input.Extra, UpstreamBillingProbeEnabledExtraKey)
	delete(input.Extra, UpstreamBillingRateSyncEnabledExtraKey)
	delete(input.Extra, UpstreamBillingGroupSyncEnabledExtraKey)
	delete(input.Extra, UpstreamBillingProbeExtraKey)
	delete(input.Extra, OllamaCloudUsageSessionExtraKey)
	delete(input.Extra, OllamaCloudUsageAutoRefreshExtraKey)
	delete(input.Extra, OllamaCloudUsageSnapshotExtraKey)
	delete(input.Extra, OpenCodeGoUsageAutoRefreshExtraKey)
	delete(input.Extra, OpenCodeGoUsageSnapshotExtraKey)
	delete(input.Extra, OpenAISiwcModelCatalogExtraKey)
	delete(input.Extra, OpenAISiwcModelCatalogRevisionExtraKey)

	usingIDs := len(input.AccountIDs) > 0
	usingFilters := input.Filters != nil
	if usingIDs == usingFilters {
		return nil, errors.New("exactly one of account_ids or filters must be provided")
	}
	if isFilterOnlySchedulableBulkUpdate(input) && !*input.Schedulable {
		if updater, ok := s.accountRepo.(accountBulkFilterUpdater); ok {
			repoUpdates := AccountBulkUpdate{Schedulable: input.Schedulable}
			rows, err := updater.BulkUpdateByFilter(ctx, *input.Filters, repoUpdates)
			if err != nil {
				return nil, err
			}
			return &BulkUpdateAccountsResult{Success: int(rows)}, nil
		}
	}
	if usingFilters {
		targets, err := s.ResolveBulkUpdateTargets(ctx, *input.Filters)
		if err != nil {
			return nil, err
		}
		input.AccountIDs = input.AccountIDs[:0]
		cachedAccounts := make([]*Account, 0, len(targets))
		for _, target := range targets {
			if target.ID <= 0 {
				continue
			}
			input.AccountIDs = append(input.AccountIDs, target.ID)
			cachedAccounts = append(cachedAccounts, &Account{ID: target.ID, Platform: target.Platform, Type: target.Type})
		}
		ctx = context.WithValue(ctx, bulkUpdateResolvedTargetsContextKey{}, cachedAccounts)
	}

	result := &BulkUpdateAccountsResult{
		SuccessIDs: make([]int64, 0, len(input.AccountIDs)),
		FailedIDs:  make([]int64, 0, len(input.AccountIDs)),
		Results:    make([]BulkUpdateAccountResult, 0, len(input.AccountIDs)),
	}

	if len(input.AccountIDs) == 0 {
		return result, nil
	}
	if input.GroupIDs != nil {
		if err := s.validateGroupIDsExist(ctx, *input.GroupIDs); err != nil {
			return nil, err
		}
		if err := s.ValidateAccountGroupBindings(ctx, *input.GroupIDs); err != nil {
			return nil, err
		}
	}
	openAISettings, err := normalizeBulkOpenAISettings(input)
	if err != nil {
		return nil, err
	}

	needMixedChannelCheck := input.GroupIDs != nil && len(*input.GroupIDs) > 0 && !input.SkipMixedChannelCheck
	_, hasLongContextBillingUpdate := input.Extra[openAILongContextBillingEnabledKey]
	_, hasTextAsImageUpdate := input.Extra[openAIImagesEditsTextAsImageKey]

	// 预取所有目标账号，供凭据守卫/代理守卫/混合渠道检查共用，避免多次 DB 查询。
	// 过滤器解析结果只有 ID/platform/type；凭据或代理更新必须重新加载完整账号，
	// 否则无法识别 ParentAccountID，可能绕过 Spark Shadow 的凭据与代理继承守卫。
	var cachedTargets []*Account
	requiresFullTargets := len(input.Credentials) > 0 ||
		(input.Schedulable != nil && *input.Schedulable) ||
		input.Concurrency != nil || input.LoadFactor != nil ||
		input.ProxyID != nil ||
		input.ProxyPoolConfig != nil ||
		(input.GroupIDs != nil && len(*input.GroupIDs) > 0) ||
		hasLongContextBillingUpdate || hasTextAsImageUpdate || callerExtra != nil || len(input.Extra) > 0 ||
		openAISettings.any() ||
		input.ProbeEnabled != nil ||
		input.RateMultiplier != nil
	if !requiresFullTargets {
		if resolved, _ := ctx.Value(bulkUpdateResolvedTargetsContextKey{}).([]*Account); len(resolved) > 0 {
			cachedTargets = resolved
		}
	}
	if requiresFullTargets {
		loaded, err := s.accountRepo.GetByIDs(ctx, input.AccountIDs)
		if err != nil {
			return nil, err
		}
		cachedTargets = loaded
	}
	if _, selected := input.Extra[AntigravityRequestModeExtraKey]; selected {
		for _, account := range cachedTargets {
			if account != nil {
				if err := ValidateAntigravityRequestMode(account.Platform, account.Type, input.Extra); err != nil {
					return nil, err
				}
			}
		}
	}
	targetsByID := make(map[int64]*Account, len(cachedTargets))
	for _, account := range cachedTargets {
		if account != nil {
			targetsByID[account.ID] = account
		}
	}
	if input.Schedulable != nil && *input.Schedulable {
		eligibleIDs := make([]int64, 0, len(input.AccountIDs))
		eligibleTargets := make([]*Account, 0, len(cachedTargets))
		for _, id := range input.AccountIDs {
			account := targetsByID[id]
			var admissionErr error
			if account == nil {
				admissionErr = ErrAccountNotFound
			} else if account.IsOpenAISiwc() {
				admissionErr = ValidateOpenAISiwcInferenceAccount(account)
			}
			if admissionErr != nil {
				result.Failed++
				result.FailedIDs = append(result.FailedIDs, id)
				result.Results = append(result.Results, BulkUpdateAccountResult{AccountID: id, Error: admissionErr.Error()})
				delete(targetsByID, id)
				continue
			}
			eligibleIDs = append(eligibleIDs, id)
			eligibleTargets = append(eligibleTargets, account)
		}
		input.AccountIDs, cachedTargets = eligibleIDs, eligibleTargets
		if len(input.AccountIDs) == 0 {
			return result, nil
		}
	}
	if _, selected := input.Extra[OpenAIAllowCreditsExtraKey]; selected {
		for _, id := range input.AccountIDs {
			account := targetsByID[id]
			if account == nil {
				return nil, ErrAccountNotFound
			}
			if err := ValidateOpenAIAllowCreditsExtra(account, input.Extra); err != nil {
				return nil, err
			}
		}
	}
	if hasTextAsImageUpdate {
		for _, id := range input.AccountIDs {
			account := targetsByID[id]
			if account == nil {
				return nil, ErrAccountNotFound
			}
			if err := ValidateOpenAIImagesEditsTextAsImageExtra(account.Platform, account.Type, input.Extra); err != nil {
				return nil, err
			}
		}
	}
	if openAISettings.any() {
		inheritedCount, err := validateBulkOpenAISettingsTargets(input, openAISettings, targetsByID)
		if err != nil {
			return nil, err
		}
		result.LongContextInheritedCount = inheritedCount
	}
	if input.ProbeEnabled != nil {
		for _, accountID := range input.AccountIDs {
			account, ok := targetsByID[accountID]
			if !ok {
				return nil, ErrAccountNotFound
			}
			if !isUpstreamBillingProbeAccount(account) {
				return nil, ErrUpstreamBillingProbeAccountInvalid
			}
		}
	}
	if len(input.Credentials) > 0 || input.Concurrency != nil {
		if err := validateBulkAccountCapabilities(input, targetsByID); err != nil {
			return nil, err
		}
	}
	shadowLongContextOnly := hasLongContextBillingUpdate && len(input.Extra) == 1 && input.ProbeEnabled == nil && input.ProxyPoolConfig == nil
	if callerExtra != nil || input.Extra != nil || input.ProbeEnabled != nil || input.ProxyPoolConfig != nil {
		for _, acc := range cachedTargets {
			if acc != nil && isExcelProxyEditable(acc) && (callerExtra == nil || isAllowedExcelShadowExtra(acc, callerExtra)) && input.ProbeEnabled == nil {
				continue // Excel accepts route-local policy and typed proxy settings.
			}
			if hasRestrictedShadowSettings(acc) && (!shadowLongContextOnly || acc.IsBasispointsExcelShadow()) {
				return nil, infraerrors.Newf(http.StatusBadRequest, "SPARK_SHADOW_EXTRA_INHERITED",
					"spark shadow account %d extra and proxy pool config are inherited from its parent", acc.ID)
			}
		}
	}

	// 影子账号仅允许白名单本地配置，认证凭据仍由母账号管理，与单账号更新守卫对齐。
	// 覆盖显式 IDs 与 filter 解析出的 IDs(此处 AccountIDs 已解析完成)。
	replaceFireFlyCredentials := false
	patchOpenAILoginInputs := false
	if len(input.Credentials) > 0 {
		hasFireFlyTarget := false
		hasNonFireFlyTarget := false
		hasIncompatibleLoginTarget := false
		for _, acc := range cachedTargets {
			if acc == nil {
				continue
			}
			if err := validateOpenAISiwcCredentialEdit(acc, acc.Platform, acc.Type, input.Credentials, false); err != nil {
				return nil, err
			}
			if hasRestrictedShadowSettings(acc) && !isAllowedShadowCredentialsUpdate(acc, input.Credentials) {
				return nil, infraerrors.Newf(http.StatusBadRequest, "SPARK_SHADOW_NO_CREDENTIALS",
					"shadow account %d only accepts supported route-local configuration; manage auth credentials on the parent account", acc.ID)
			}
			if supportsStoredOpenAILogin(acc) {
				for _, key := range []string{"email", "password", "totp_secret", "chatgpt_user_id"} {
					if _, submitted := storedOpenAILoginField(input.Credentials, key); submitted {
						patchOpenAILoginInputs = true
						break
					}
				}
			} else {
				hasIncompatibleLoginTarget = true
			}
			if acc.Type != AccountTypeFireFly {
				hasNonFireFlyTarget = true
				continue
			}
			hasFireFlyTarget = true
			if acc.IsFireFlyAdobe() || input.Credentials["auth_mode"] == FireFlyAuthModeAdobe {
				return nil, fireFlyCredentialsInvalidError()
			}
			if acc.Platform != PlatformOpenAI {
				return nil, infraerrors.BadRequest("FIREFLY_PLATFORM_UNSUPPORTED", "firefly accounts require openai platform")
			}
		}
		if hasFireFlyTarget && hasNonFireFlyTarget {
			return nil, infraerrors.BadRequest("FIREFLY_CREDENTIALS_MIXED_TARGETS", "firefly credential updates cannot include non-firefly accounts")
		}
		if patchOpenAILoginInputs && hasIncompatibleLoginTarget {
			return nil, infraerrors.BadRequest("OPENAI_LOGIN_CREDENTIALS_MIXED_TARGETS", "OpenAI login credential updates require OpenAI Web or OAuth accounts")
		}
		if hasFireFlyTarget {
			credentials, normalizeErr := NormalizeFireFlyAccountCredentials(input.Credentials, false)
			if normalizeErr != nil {
				return nil, normalizeErr
			}
			input.Credentials = credentials
			replaceFireFlyCredentials = true
		}
	}

	// Ordinary accounts and valid Excel routes can share a proxy update.
	// Resolve every target; Spark and unknown shadows stay parent-managed.
	if input.ProxyID != nil || input.ProxyPoolConfig != nil {
		for _, id := range input.AccountIDs {
			acc := targetsByID[id]
			if acc == nil {
				return nil, ErrAccountNotFound
			}
			if hasRestrictedShadowSettings(acc) && !isExcelProxyEditable(acc) {
				return nil, infraerrors.Newf(http.StatusBadRequest, "SPARK_SHADOW_PROXY_INHERITED",
					"shadow account %d proxy is inherited from its parent", acc.ID)
			}
		}
	}
	var bulkProxy *Proxy
	if input.ProxyID != nil && *input.ProxyID > 0 && s.proxyRepo != nil {
		bulkProxy, err = s.proxyRepo.GetByID(ctx, *input.ProxyID)
		if err != nil {
			return nil, err
		}
	}
	for _, acc := range cachedTargets {
		if acc == nil {
			continue
		}
		if acc.IsBasispointsExcelShadow() && input.ProxyID != nil && *input.ProxyID > 0 && bulkProxy == nil {
			return nil, infraerrors.BadRequest("PROXY_NOT_FOUND", "selected proxy is unavailable")
		}
		cfg := input.ProxyPoolConfig
		if cfg == nil {
			if existing, configured := acc.GetProxyPoolConfig(); configured {
				copied := existing
				cfg = &copied
			}
		}
		proxy := acc.Proxy
		if input.ProxyID != nil {
			proxy = bulkProxy
		}
		if err := ValidateAccountProxyPoolCombination(cfg, proxy); err != nil {
			return nil, err
		}
	}

	// 预加载账号平台信息（混合渠道检查需要）。
	platformByID := map[int64]string{}
	if needMixedChannelCheck {
		for _, account := range cachedTargets {
			if account != nil {
				platformByID[account.ID] = account.Platform
			}
		}
	}

	// 预检查混合渠道风险：在任何写操作之前，若发现风险立即返回错误。
	if needMixedChannelCheck {
		seenPlatforms := map[string]struct{}{}
		for _, account := range cachedTargets {
			if account == nil {
				continue
			}
			if p := getAccountPlatform(account.Platform); p != "" {
				seenPlatforms[p] = struct{}{}
			}
		}
		if len(seenPlatforms) > 1 {
			groupID := (*input.GroupIDs)[0]
			groupName := fmt.Sprintf("Group %d", groupID)
			if group, _ := s.groupRepo.GetByID(ctx, groupID); group != nil {
				groupName = group.Name
			}
			return nil, &MixedChannelError{GroupID: groupID, GroupName: groupName}
		}
		for _, accountID := range input.AccountIDs {
			platform := platformByID[accountID]
			if platform == "" {
				continue
			}
			if err := s.checkMixedChannelRisk(ctx, accountID, platform, *input.GroupIDs); err != nil {
				return nil, err
			}
		}
	}

	if input.RateMultiplier != nil {
		if *input.RateMultiplier < 0 {
			return nil, errors.New("rate_multiplier must be >= 0")
		}
		syncEnabledCount := 0
		for _, account := range cachedTargets {
			if account == nil || account.Extra == nil {
				continue
			}
			enabled, _ := account.Extra[UpstreamBillingRateSyncEnabledExtraKey].(bool)
			if enabled {
				syncEnabledCount++
			}
		}
		if syncEnabledCount > 0 {
			return nil, ErrUpstreamBillingRateSyncBulkConflict.WithMetadata(map[string]string{
				"count": strconv.Itoa(syncEnabledCount),
			})
		}
	}

	// 校验并规范化请求头覆写配置（批量路径为 JSONB 顶层 key 合并，直接校验增量即可）
	if err := NormalizeHeaderOverrideCredentials(input.Credentials); err != nil {
		return nil, err
	}
	for _, account := range cachedTargets {
		if account == nil {
			continue
		}
		if err := ValidateHeaderOverrideVariableUsage(account.Type, input.Credentials); err != nil {
			return nil, err
		}
	}
	if err := NormalizeProtocolRulesCredentials(input.Credentials); err != nil {
		return nil, err
	}
	if patchOpenAILoginInputs {
		credentials := maps.Clone(input.Credentials)
		mergeStoredOpenAILoginInputs(nil, input.Credentials, credentials)
		input.Credentials = credentials
	}
	input.Credentials = sanitizeAccountCredentials(input.Credentials, patchOpenAILoginInputs)

	// Prepare bulk updates for columns and JSONB fields.
	repoUpdates := AccountBulkUpdate{
		ExpiresAt:                  input.ExpiresAt,
		AutoPauseOnExpired:         input.AutoPauseOnExpired,
		Credentials:                input.Credentials,
		ReplaceCredentials:         replaceFireFlyCredentials,
		PatchOpenAILoginInputs:     patchOpenAILoginInputs,
		Extra:                      input.Extra,
		ProbeEnabled:               input.ProbeEnabled,
		SkipExtraForShadows:        shadowLongContextOnly,
		EnsureCodexFingerprintSeed: ShouldEnsureCodexFingerprintSeedForExtraUpdates(input.Extra),
	}
	if input.ProbeEnabled != nil {
		if repoUpdates.Extra == nil {
			repoUpdates.Extra = make(map[string]any)
		}
		repoUpdates.Extra[UpstreamBillingProbeEnabledExtraKey] = *input.ProbeEnabled
		if !*input.ProbeEnabled {
			repoUpdates.Extra[UpstreamBillingRateSyncEnabledExtraKey] = false
			repoUpdates.Extra[UpstreamBillingGroupSyncEnabledExtraKey] = false
		}
	}
	if updatesUpstreamBillingProbeIdentity(input.Credentials) || input.ProxyID != nil {
		if repoUpdates.Extra == nil {
			repoUpdates.Extra = make(map[string]any)
		}
		// JSON null makes every reader treat the old snapshot as absent and lets the
		// next enabled runner cycle probe the new upstream identity immediately.
		repoUpdates.Extra[UpstreamBillingProbeExtraKey] = nil
	}
	if input.Name != "" {
		repoUpdates.Name = &input.Name
	}
	if input.ProxyID != nil {
		repoUpdates.ProxyID = input.ProxyID
	}
	if input.Concurrency != nil {
		repoUpdates.Concurrency = input.Concurrency
	}
	if input.Priority != nil {
		repoUpdates.Priority = input.Priority
	}
	if input.RateMultiplier != nil {
		repoUpdates.RateMultiplier = input.RateMultiplier
	}
	if input.LoadFactor != nil {
		if *input.LoadFactor <= 0 {
			repoUpdates.LoadFactor = input.LoadFactor // Preserve the explicit clear sentinel for the repository.
		} else if *input.LoadFactor > 10000 {
			return nil, errors.New("load_factor must be <= 10000")
		} else {
			repoUpdates.LoadFactor = input.LoadFactor
		}
	}
	if input.Status != "" {
		repoUpdates.Status = &input.Status
	}
	if input.Schedulable != nil {
		repoUpdates.Schedulable = input.Schedulable
	}
	if input.ExpiresAt != nil {
		repoUpdates.ExpiresAt = input.ExpiresAt
	}
	if input.AutoPauseOnExpired != nil {
		repoUpdates.AutoPauseOnExpired = input.AutoPauseOnExpired
	}

	// Validate every final JSONB merge before any write. Split only targets whose
	// inherited opt-in must be cleared; eligible targets retain keep semantics.
	var textAsImageCleanupIDs, unchangedTextAsImageIDs []int64
	finalAccounts := make(map[int64]*Account)
	for _, id := range input.AccountIDs {
		account := targetsByID[id]
		if account == nil {
			if intelligencePolicySelected {
				return nil, errors.New("intelligence policy updates require every selected account to exist")
			}
			unchangedTextAsImageIDs = append(unchangedTextAsImageIDs, id)
			continue
		}
		finalAccount := *account
		finalAccount.Credentials = maps.Clone(account.Credentials)
		if finalAccount.Credentials == nil || repoUpdates.ReplaceCredentials {
			finalAccount.Credentials = make(map[string]any)
		}
		maps.Copy(finalAccount.Credentials, repoUpdates.Credentials)
		if repoUpdates.PatchOpenAILoginInputs {
			mergeStoredOpenAILoginInputs(account.Credentials, repoUpdates.Credentials, finalAccount.Credentials)
		}
		finalAccount.Extra = maps.Clone(account.Extra)
		if finalAccount.Extra == nil {
			finalAccount.Extra = make(map[string]any)
		}
		maps.Copy(finalAccount.Extra, repoUpdates.Extra)
		if intelligencePolicySelected {
			finalAccount.Extra, err = normalizeIntelligenceAccountPolicyExtra(account, finalAccount.Extra, callerExtra)
			if err != nil {
				return nil, err
			}
		}
		if repoUpdates.ProxyID != nil {
			finalAccount.ProxyID = repoUpdates.ProxyID
			if *repoUpdates.ProxyID == 0 {
				finalAccount.ProxyID = nil
			}
		}
		if repoUpdates.Status != nil {
			finalAccount.Status = *repoUpdates.Status
		}
		finalAccounts[id] = &finalAccount
		if err := validateSeedreamAccountCredentials(&finalAccount, input.Credentials); err != nil {
			return nil, err
		}
		if err := normalizeImagesEditsTextAsImageUpdate(&finalAccount, input.Extra); err != nil {
			return nil, err
		}
		if enabled, _ := account.Extra[openAIImagesEditsTextAsImageKey].(bool); enabled && !finalAccount.SupportsOpenAIImagesEditsTextAsImage() {
			textAsImageCleanupIDs = append(textAsImageCleanupIDs, id)
		} else {
			unchangedTextAsImageIDs = append(unchangedTextAsImageIDs, id)
		}
	}
	// Account-specific intelligence policies are validated before persistence.
	applyBulkUpdates := func(ids []int64, updates AccountBulkUpdate) error {
		if !intelligencePolicySelected {
			_, err := s.accountRepo.BulkUpdate(ctx, ids, updates)
			return err
		}
		for _, id := range ids {
			personal := updates
			personal.Extra = maps.Clone(updates.Extra)
			if personal.Extra == nil {
				personal.Extra = make(map[string]any)
			}
			if account := finalAccounts[id]; account != nil {
				if intelligencePolicySelected {
					for _, key := range []string{IntelligenceDetectionLMDetectorConfigExtraKey} {
						if _, selected := callerExtra[key]; selected {
							personal.Extra[key] = account.Extra[key]
						}
					}
				}
			}
			if _, err := s.accountRepo.BulkUpdate(ctx, []int64{id}, personal); err != nil {
				return err
			}
		}
		return nil
	}
	if len(unchangedTextAsImageIDs) > 0 {
		if err := applyBulkUpdates(unchangedTextAsImageIDs, repoUpdates); err != nil {
			return nil, err
		}
	}
	if len(textAsImageCleanupIDs) > 0 {
		cleanupUpdates := repoUpdates
		cleanupUpdates.Extra = maps.Clone(repoUpdates.Extra)
		if cleanupUpdates.Extra == nil {
			cleanupUpdates.Extra = make(map[string]any)
		}
		cleanupUpdates.Extra[openAIImagesEditsTextAsImageKey] = false
		if err := applyBulkUpdates(textAsImageCleanupIDs, cleanupUpdates); err != nil {
			return nil, err
		}
	}

	// 将 proxy 变更传播到每个目标账号的所有影子账号
	if repoUpdates.ProxyID != nil {
		var effectiveProxyID *int64
		if *repoUpdates.ProxyID != 0 {
			effectiveProxyID = repoUpdates.ProxyID
		}
		for _, accountID := range input.AccountIDs {
			if err := s.propagateProxyToShadows(ctx, accountID, effectiveProxyID); err != nil {
				return nil, err
			}
		}
	}
	if input.ProxyPoolConfig != nil {
		configured := input.ProxyPoolConfig.Count > 0
		for _, accountID := range input.AccountIDs {
			if err := s.propagateProxyPoolConfigToShadows(ctx, accountID, *input.ProxyPoolConfig, configured); err != nil {
				return nil, err
			}
		}
	}
	proxyPoolAssignmentChanged := input.ProxyID != nil || input.ProxyPoolConfig != nil
	if s.proxyResolver != nil && proxyPoolAssignmentChanged {
		clearedBindingIDs := make(map[int64]struct{}, len(cachedTargets))
		for _, account := range cachedTargets {
			if account == nil {
				continue
			}
			bindingAccountID := account.ProxyPoolBindingAccountID()
			if bindingAccountID == 0 {
				continue
			}
			if _, cleared := clearedBindingIDs[bindingAccountID]; cleared {
				continue
			}
			s.proxyResolver.ClearAccountProxyPoolAssignment(ctx, bindingAccountID)
			clearedBindingIDs[bindingAccountID] = struct{}{}
		}
	}

	if input.GroupIDs != nil {
		if binder, ok := s.accountRepo.(accountBatchGroupBinder); ok {
			if err := binder.BindGroupsBatch(ctx, input.AccountIDs, *input.GroupIDs); err != nil {
				return nil, err
			}
		} else {
			for _, accountID := range input.AccountIDs {
				if err := s.accountRepo.BindGroups(ctx, accountID, *input.GroupIDs); err != nil {
					return nil, err
				}
			}
		}
	}

	if s.proxyResolver != nil && proxyPoolAssignmentChanged {
		updatedAccounts, getErr := s.accountRepo.GetByIDs(ctx, input.AccountIDs)
		if getErr != nil {
			slog.Warn("admin account proxy pool assignment reload failed",
				"operation", "bulk_update",
				"account_ids", input.AccountIDs,
				"error", getErr,
			)
		} else {
			for _, account := range updatedAccounts {
				s.ensureAccountProxyPoolAssignmentBestEffort(ctx, "bulk_update", account)
			}
		}
	}

	// Build per-account result entries after successful writes.
	for _, accountID := range input.AccountIDs {
		entry := BulkUpdateAccountResult{AccountID: accountID}
		entry.Success = true
		result.Success++
		result.SuccessIDs = append(result.SuccessIDs, accountID)
		result.Results = append(result.Results, entry)
	}

	return result, nil
}

func updatesUpstreamBillingProbeIdentity(credentials map[string]any) bool {
	for _, key := range []string{"api_key", "base_url", credKeyHeaderOverrideEnabled, credKeyHeaderOverrides} {
		if _, ok := credentials[key]; ok {
			return true
		}
	}
	return false
}

func upstreamBillingProbeIdentity(account *Account) map[string]any {
	if account == nil {
		return nil
	}
	identity := map[string]any{"platform": account.Platform, "type": account.Type, "proxy_id": nil}
	if account.ProxyID != nil {
		identity["proxy_id"] = *account.ProxyID
	}
	for _, key := range []string{"api_key", "base_url", credKeyHeaderOverrideEnabled, credKeyHeaderOverrides} {
		if value, ok := account.Credentials[key]; ok {
			identity[key] = value
		}
	}
	return identity
}

func isFilterOnlySchedulableBulkUpdate(input *BulkUpdateAccountsInput) bool {
	if input == nil || input.Filters == nil || len(input.AccountIDs) > 0 || input.Schedulable == nil || input.GroupIDs != nil {
		return false
	}
	return input.Name == "" &&
		input.ProxyID == nil &&
		input.ProxyPoolConfig == nil &&
		input.Concurrency == nil &&
		input.Priority == nil &&
		input.RateMultiplier == nil &&
		input.LoadFactor == nil &&
		input.Status == "" &&
		input.ExpiresAt == nil &&
		input.AutoPauseOnExpired == nil &&
		len(input.Credentials) == 0 &&
		len(input.Extra) == 0
}

func (s *adminServiceImpl) resolveBulkUpdateTargetIDs(ctx context.Context, filters *BulkUpdateAccountFilters) ([]int64, error) {
	if filters == nil {
		return nil, nil
	}
	targets, err := s.ResolveBulkUpdateTargets(ctx, *filters)
	if err != nil {
		return nil, err
	}
	accountIDs := make([]int64, 0, len(targets))
	for _, target := range targets {
		if target.ID > 0 {
			accountIDs = append(accountIDs, target.ID)
		}
	}
	return accountIDs, nil
}

func (s *adminServiceImpl) DeleteAccount(ctx context.Context, id int64) error {
	// 级联删除所有影子账号（先删影子，再删母账号）
	shadows, err := s.accountRepo.ListShadowsByParent(ctx, id)
	if err != nil {
		return fmt.Errorf("list shadows for cascade delete: %w", err)
	}
	for _, shadow := range shadows {
		if err := s.accountRepo.Delete(ctx, shadow.ID); err != nil {
			return fmt.Errorf("cascade delete shadow %d: %w", shadow.ID, err)
		}
	}
	if err := s.accountRepo.Delete(ctx, id); err != nil {
		return err
	}
	s.fireFlyAdobeAuth.InvalidateAccount(id)
	if s.proxyResolver != nil {
		s.proxyResolver.ClearAccountProxyPoolAssignment(ctx, id)
	}
	return nil
}

func (s *adminServiceImpl) RefreshAccountCredentials(ctx context.Context, id int64) (*Account, error) {
	account, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if account.IsFireFlyAdobe() {
		if _, err := s.fireFlyAdobeAuth.EnsureIdentity(ctx, id, true); err != nil {
			return nil, err
		}
		return s.accountRepo.GetByID(ctx, id)
	}
	// TODO: Implement refresh logic
	return account, nil
}

func (s *adminServiceImpl) ClearAccountError(ctx context.Context, id int64) (*Account, error) {
	current, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if current == nil {
		return nil, ErrAccountNotFound
	}
	if err := s.accountRepo.ClearError(ctx, id); err != nil {
		return nil, err
	}
	if err := s.accountRepo.ClearRateLimit(ctx, id); err != nil {
		return nil, err
	}
	if err := s.accountRepo.ClearAntigravityQuotaScopes(ctx, id); err != nil {
		return nil, err
	}
	if err := s.accountRepo.ClearModelRateLimits(ctx, id); err != nil {
		return nil, err
	}
	if err := s.accountRepo.ClearTempUnschedulable(ctx, id); err != nil {
		return nil, err
	}
	account, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	AfterAccountCommit(ctx, func(context.Context) {
		if s.runtimeBlocker != nil {
			s.runtimeBlocker.ClearAccountSchedulingBlock(id)
		}
	})
	return account, nil
}

func (s *adminServiceImpl) SetAccountError(ctx context.Context, id int64, errorMsg string) error {
	return s.accountRepo.SetError(ctx, id, errorMsg)
}

func (s *adminServiceImpl) SetAccountSchedulable(ctx context.Context, id int64, schedulable bool) (*Account, error) {
	if schedulable {
		account, err := s.accountRepo.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		if account.IsOpenAISiwc() {
			if err := ValidateOpenAISiwcInferenceAccount(account); err != nil {
				return nil, err
			}
		}
	}
	if err := s.accountRepo.SetSchedulable(ctx, id, schedulable); err != nil {
		return nil, err
	}
	updated, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func (s *adminServiceImpl) RevertAccountProxyFallback(ctx context.Context, id int64) error {
	if err := s.accountRepo.RevertProxyFallback(ctx, id); err != nil {
		return err
	}
	// 加载回退后的账号以获取实际 ProxyID，再传播到影子账号
	account, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return fmt.Errorf("get account after proxy revert: %w", err)
	}
	return s.propagateProxyToShadows(ctx, id, account.ProxyID)
}

// checkMixedChannelRisk 检查分组中是否存在混合渠道（Antigravity + Anthropic）
// 如果存在混合，返回错误提示用户确认
func (s *adminServiceImpl) checkMixedChannelRisk(ctx context.Context, currentAccountID int64, currentAccountPlatform string, groupIDs []int64) error {
	// 判断当前账号的渠道类型（基于 platform 字段，而不是 type 字段）
	currentPlatform := getAccountPlatform(currentAccountPlatform)
	if currentPlatform == "" {
		// 不是 Antigravity 或 Anthropic，无需检查
		return nil
	}

	// 检查每个分组中的其他账号
	for _, groupID := range groupIDs {
		accounts, err := s.accountRepo.ListByGroup(ctx, groupID)
		if err != nil {
			return fmt.Errorf("get accounts in group %d: %w", groupID, err)
		}

		// 检查是否存在不同渠道的账号
		for _, account := range accounts {
			if currentAccountID > 0 && account.ID == currentAccountID {
				continue // 跳过当前账号
			}

			otherPlatform := getAccountPlatform(account.Platform)
			if otherPlatform == "" {
				continue // 不是 Antigravity 或 Anthropic，跳过
			}

			// 检测混合渠道
			if currentPlatform != otherPlatform {
				group, _ := s.groupRepo.GetByID(ctx, groupID)
				groupName := fmt.Sprintf("Group %d", groupID)
				if group != nil {
					groupName = group.Name
				}

				return &MixedChannelError{
					GroupID:         groupID,
					GroupName:       groupName,
					CurrentPlatform: currentPlatform,
					OtherPlatform:   otherPlatform,
				}
			}
		}
	}

	return nil
}

func (s *adminServiceImpl) validateGroupIDsExist(ctx context.Context, groupIDs []int64) error {
	if len(groupIDs) == 0 {
		return nil
	}
	if s.groupRepo == nil {
		return errors.New("group repository not configured")
	}

	if batchReader, ok := s.groupRepo.(groupExistenceBatchReader); ok {
		existsByID, err := batchReader.ExistsByIDs(ctx, groupIDs)
		if err != nil {
			return fmt.Errorf("check groups exists: %w", err)
		}
		for _, groupID := range groupIDs {
			if groupID <= 0 || !existsByID[groupID] {
				return fmt.Errorf("get group: %w", ErrGroupNotFound)
			}
		}
		return nil
	}

	for _, groupID := range groupIDs {
		if _, err := s.groupRepo.GetByID(ctx, groupID); err != nil {
			return fmt.Errorf("get group: %w", err)
		}
	}
	return nil
}

// ValidateAccountGroupBindings is the shared fail-closed policy boundary for
// every account path that accepts explicit group bindings.
func (s *adminServiceImpl) ValidateAccountGroupBindings(ctx context.Context, groupIDs []int64) error {
	if len(groupIDs) == 0 || s.cfg == nil || s.cfg.RunMode != config.RunModeSimple {
		return nil
	}
	if s.groupRepo == nil {
		return errors.New("group repository not configured")
	}
	seen := make(map[int64]struct{}, len(groupIDs))
	for _, groupID := range groupIDs {
		if groupID <= 0 {
			return fmt.Errorf("get group: %w", ErrGroupNotFound)
		}
		if _, ok := seen[groupID]; ok {
			continue
		}
		seen[groupID] = struct{}{}
		group, err := s.groupRepo.GetByIDLite(ctx, groupID)
		if err != nil {
			return fmt.Errorf("get group: %w", err)
		}
		if !IsGroupBindableInSimpleMode(group) {
			return infraerrors.BadRequest("SIMPLE_MODE_GROUP_NOT_BINDABLE", "composite groups cannot be bound in simple mode")
		}
	}
	return nil
}

// CheckMixedChannelRisk checks whether target groups contain mixed channels for the current account platform.
func (s *adminServiceImpl) CheckMixedChannelRisk(ctx context.Context, currentAccountID int64, currentAccountPlatform string, groupIDs []int64) error {
	return s.checkMixedChannelRisk(ctx, currentAccountID, currentAccountPlatform, groupIDs)
}

// getAccountPlatform 根据账号 platform 判断混合渠道检查用的平台标识
func getAccountPlatform(accountPlatform string) string {
	switch strings.ToLower(strings.TrimSpace(accountPlatform)) {
	case PlatformAntigravity:
		return "Antigravity"
	case PlatformAnthropic, "claude":
		return "Anthropic"
	default:
		return ""
	}
}

// MixedChannelError 混合渠道错误
type MixedChannelError struct {
	GroupID         int64
	GroupName       string
	CurrentPlatform string
	OtherPlatform   string
}

func (e *MixedChannelError) Error() string {
	return fmt.Sprintf("mixed_channel_warning: Group '%s' contains both %s and %s accounts. Using mixed channels in the same context may cause thinking block signature validation issues, which will fallback to non-thinking mode for historical messages.",
		e.GroupName, e.CurrentPlatform, e.OtherPlatform)
}

func (s *adminServiceImpl) ResetAccountQuota(ctx context.Context, id int64) error {
	account, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	// spark 影子账号不持自有配额(凭据透传母账号、spark 用量走独立 codex_* 维度由 QueryUsage 维护),
	// 通用 quota 重置对其无意义且语义不一致——明确 400 拒绝(与 OpenAI reset-credit 对影子一致)(外审第7轮 P2)。
	if account.IsCredentialShadow() {
		return infraerrors.New(http.StatusBadRequest, "SPARK_SHADOW_NO_QUOTA_RESET",
			"cannot reset quota for a spark shadow account; manage it on the parent account")
	}
	return s.accountRepo.ResetQuotaUsedAndClearRateLimitCooldown(ctx, id)
}

// EnsureOpenAIPrivacy 检查 OpenAI OAuth/Web 账号是否已设置 privacy_mode，
// 未设置则调用 disableOpenAITraining 并持久化到 Extra，返回设置的 mode 值。
func (s *adminServiceImpl) EnsureOpenAIPrivacy(ctx context.Context, account *Account) string {
	// 影子账号不持凭据，隐私设置由母账号管理，直接跳过。
	if account == nil || account.IsOpenAISiwc() || account.IsCredentialShadow() {
		return ""
	}
	if account.Platform != PlatformOpenAI || (account.Type != AccountTypeOAuth && !IsOpenAIWebAccount(account)) {
		return ""
	}
	if s.privacyClientFactory == nil {
		return ""
	}
	if shouldSkipOpenAIPrivacyEnsure(account.Extra) {
		return ""
	}

	token, _ := account.Credentials["access_token"].(string)
	if token == "" {
		return ""
	}

	proxyURL, proxyErr := ResolveAccountProxyURL(ctx, s.proxyResolver, account, "https://api.openai.com")
	if proxyErr != nil {
		logger.LegacyPrintf("service.admin", "resolve_openai_privacy_proxy_failed: account_id=%d err=%v", account.ID, proxyErr)
		return ""
	}

	mode := disableOpenAITraining(ctx, s.privacyClientFactory, token, proxyURL)
	if mode == "" {
		return ""
	}

	_ = s.accountRepo.UpdateExtra(ctx, account.ID, map[string]any{"privacy_mode": mode})
	return mode
}

// ForceOpenAIPrivacy 强制重新设置 OpenAI OAuth/Web 账号隐私，无论当前状态。
func (s *adminServiceImpl) ForceOpenAIPrivacy(ctx context.Context, account *Account) string {
	// 影子账号不持凭据,隐私由母账号管理,直接跳过(与 EnsureOpenAIPrivacy 一致——外审第4轮)。
	if account == nil || account.IsOpenAISiwc() || account.IsCredentialShadow() {
		return ""
	}
	if account.Platform != PlatformOpenAI || (account.Type != AccountTypeOAuth && !IsOpenAIWebAccount(account)) {
		return ""
	}
	if s.privacyClientFactory == nil {
		return ""
	}

	token, _ := account.Credentials["access_token"].(string)
	if token == "" {
		return ""
	}

	proxyURL, proxyErr := ResolveAccountProxyURL(ctx, s.proxyResolver, account, "https://api.openai.com")
	if proxyErr != nil {
		logger.LegacyPrintf("service.admin", "resolve_openai_privacy_proxy_failed: account_id=%d err=%v", account.ID, proxyErr)
		return ""
	}

	mode := disableOpenAITraining(ctx, s.privacyClientFactory, token, proxyURL)
	if mode == "" {
		return ""
	}

	if err := s.accountRepo.UpdateExtra(ctx, account.ID, map[string]any{"privacy_mode": mode}); err != nil {
		logger.LegacyPrintf("service.admin", "force_update_openai_privacy_mode_failed: account_id=%d err=%v", account.ID, err)
		return mode
	}
	if account.Extra == nil {
		account.Extra = make(map[string]any)
	}
	account.Extra["privacy_mode"] = mode
	return mode
}

// EnsureAntigravityPrivacy 检查 Antigravity OAuth 账号隐私状态。
// 仅当 privacy_mode 已成功设置（"privacy_set"）时跳过；
// 未设置或之前失败（"privacy_set_failed"）均会重试。
func (s *adminServiceImpl) EnsureAntigravityPrivacy(ctx context.Context, account *Account) string {
	if account.Platform != PlatformAntigravity || account.Type != AccountTypeOAuth {
		return ""
	}
	if account.Extra != nil {
		if existing, ok := account.Extra["privacy_mode"].(string); ok && existing == AntigravityPrivacySet {
			return existing
		}
	}

	token, _ := account.Credentials["access_token"].(string)
	if token == "" {
		return ""
	}

	projectID, _ := account.Credentials["project_id"].(string)

	proxyURL, proxyErr := ResolveAccountProxyURL(ctx, s.proxyResolver, account, antigravity.CloudCodeBaseURL)
	if proxyErr != nil {
		logger.LegacyPrintf("service.admin", "resolve_antigravity_privacy_proxy_failed: account_id=%d err=%v", account.ID, proxyErr)
		return ""
	}

	mode := setAntigravityAccountPrivacy(ctx, account, token, projectID, proxyURL, s.antigravityIDEManagement)
	if mode == "" {
		return ""
	}

	if err := s.accountRepo.UpdateExtra(ctx, account.ID, map[string]any{"privacy_mode": mode}); err != nil {
		logger.LegacyPrintf("service.admin", "update_antigravity_privacy_mode_failed: account_id=%d err=%v", account.ID, err)
		return mode
	}
	applyAntigravityPrivacyMode(account, mode)
	return mode
}

// ForceAntigravityPrivacy 强制重新设置 Antigravity OAuth 账号隐私，无论当前状态。
func (s *adminServiceImpl) ForceAntigravityPrivacy(ctx context.Context, account *Account) string {
	if account.Platform != PlatformAntigravity || account.Type != AccountTypeOAuth {
		return ""
	}

	token, _ := account.Credentials["access_token"].(string)
	if token == "" {
		return ""
	}

	projectID, _ := account.Credentials["project_id"].(string)

	proxyURL, proxyErr := ResolveAccountProxyURL(ctx, s.proxyResolver, account, antigravity.CloudCodeBaseURL)
	if proxyErr != nil {
		logger.LegacyPrintf("service.admin", "resolve_antigravity_privacy_proxy_failed: account_id=%d err=%v", account.ID, proxyErr)
		return ""
	}

	mode := setAntigravityAccountPrivacy(ctx, account, token, projectID, proxyURL, s.antigravityIDEManagement)
	if mode == "" {
		return ""
	}

	if err := s.accountRepo.UpdateExtra(ctx, account.ID, map[string]any{"privacy_mode": mode}); err != nil {
		logger.LegacyPrintf("service.admin", "force_update_antigravity_privacy_mode_failed: account_id=%d err=%v", account.ID, err)
		return mode
	}
	applyAntigravityPrivacyMode(account, mode)
	return mode
}
