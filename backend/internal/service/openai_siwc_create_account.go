package service

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var ErrOpenAISiwcCreationAuthorizationRequired = siwcBadRequest("AUTHORIZATION_REQUIRED", "create SIWC shadows through individual authorization")

// SIWCCreateShadowInput contains the route settings for a new authorized child.
type SIWCCreateShadowInput struct {
	ParentAccountID         int64                   `json:"parent_account_id"`
	Name                    string                  `json:"name"`
	Notes                   *string                 `json:"notes"`
	ProxyID                 *int64                  `json:"proxy_id"`
	ProxyPoolConfig         *AccountProxyPoolConfig `json:"proxy_pool_config"`
	Concurrency             int                     `json:"concurrency"`
	Priority                int                     `json:"priority"`
	RateMultiplier          *float64                `json:"rate_multiplier"`
	LoadFactor              *int                    `json:"load_factor"`
	GroupIDs                []int64                 `json:"group_ids"`
	ExpiresAt               *int64                  `json:"expires_at"`
	AutoPauseOnExpired      *bool                   `json:"auto_pause_on_expired"`
	ConfirmMixedChannelRisk bool                    `json:"confirm_mixed_channel_risk"`
}

func (input *SIWCCreateShadowInput) validate() error {
	if input == nil || input.ParentAccountID <= 0 {
		return siwcBadRequest("PARENT_REQUIRED", "parent_account_id is required to create a SIWC shadow")
	}
	if utf8.RuneCountInString(strings.TrimSpace(input.Name)) > maxAccountNameRunes {
		return siwcBadRequest("CREATE_SHADOW_INVALID", "account name must be at most 100 characters")
	}
	if input.ProxyID != nil && *input.ProxyID <= 0 {
		return siwcBadRequest("CREATE_SHADOW_INVALID", "proxy_id must be positive")
	}
	if err := ValidateAccountProxyPoolConfig(input.ProxyPoolConfig); err != nil {
		return err
	}
	if input.RateMultiplier != nil && (*input.RateMultiplier < 0 || math.IsNaN(*input.RateMultiplier) || math.IsInf(*input.RateMultiplier, 0)) {
		return siwcBadRequest("CREATE_SHADOW_INVALID", "rate_multiplier must be finite and >= 0")
	}
	if input.LoadFactor != nil && *input.LoadFactor > 10000 {
		return siwcBadRequest("CREATE_SHADOW_INVALID", "load_factor must be <= 10000")
	}
	groups := make(map[int64]struct{}, len(input.GroupIDs))
	for _, groupID := range input.GroupIDs {
		if groupID <= 0 {
			return ErrGroupNotFound
		}
		if _, exists := groups[groupID]; exists {
			return siwcBadRequest("CREATE_SHADOW_INVALID", "group_ids must be unique")
		}
		groups[groupID] = struct{}{}
	}
	return nil
}

type siwcAccountCreator interface {
	createVerifiedSIWCShadow(context.Context, *SIWCCreateShadowInput, siwcParentBinding, map[string]any) (*Account, error)
}

// SetSIWCAccountCreator wires the admin account configuration and transaction service.
func (s *OpenAIOAuthService) SetSIWCAccountCreator(admin AdminService) {
	s.siwcAccountCreator, _ = admin.(siwcAccountCreator)
}

func (s *OpenAIOAuthService) createVerifiedSIWCShadow(ctx context.Context, input *SIWCCreateShadowInput, binding siwcParentBinding, credentials map[string]any) (*Account, error) {
	if s.siwcAccountCreator == nil {
		return nil, siwcBadRequest("NOT_CONFIGURED", "SIWC shadow creation is unavailable")
	}
	return s.siwcAccountCreator.createVerifiedSIWCShadow(ctx, input, binding, credentials)
}

type verifiedSIWCShadowCreateKey struct{}

type siwcShadowCreatePermit struct {
	child       *Account
	binding     siwcParentBinding
	credentials map[string]any
}

// ValidateOpenAISiwcAccountCreation rejects SIWC through ordinary repository creation.
func ValidateOpenAISiwcAccountCreation(_ context.Context, account *Account) error {
	if account == nil {
		return ErrAccountNilInput
	}
	flow, _ := NormalizeOpenAIOAuthFlow(account.GetCredential("oauth_flow"))
	if account.UpstreamProtocol == UpstreamProtocolSIWC || (account.Platform == PlatformOpenAI && flow == "siwc") {
		return ErrOpenAISiwcCreationAuthorizationRequired
	}
	return nil
}

// ValidateSIWCShadowCreatePermit checks the authorized child against the locked parent.
func ValidateSIWCShadowCreatePermit(ctx context.Context, child *Account, parentIdentity string) error {
	permit, ok := ctx.Value(verifiedSIWCShadowCreateKey{}).(siwcShadowCreatePermit)
	if !ok || child == nil || child != permit.child || child.ID != 0 || !child.IsSIWCShadow() ||
		*child.ParentAccountID != permit.binding.id || !sameSIWCCredentials(child.Credentials, permit.credentials) {
		return ErrOpenAISiwcCreationAuthorizationRequired
	}
	if parentIdentity == "" || parentIdentity != permit.binding.identity {
		return errSIWCParentChanged
	}
	return nil
}

func siwcAccountCreationError(err error) error {
	switch infraerrors.Reason(err) {
	case "OPENAI_SIWC_SHADOW_ALREADY_EXISTS", "SIWC_SHADOW_INVALID_PARENT", "SIWC_SHADOW_PARENT_IDENTITY_REQUIRED",
		"SIWC_SHADOW_PARENT_IDENTITY_MISMATCH", "OPENAI_SIWC_PARENT_CHANGED":
		return err
	}
	if errors.Is(err, ErrGroupNotFound) || errors.Is(err, ErrAccountNotFound) {
		return err
	}
	if infraerrors.Reason(err) == "OPENAI_SIWC_CLIENT_ID_IN_USE" {
		return siwcBadRequest("CLIENT_ID_IN_USE", "this client ID belongs to another account")
	}
	storageErr := siwcCredentialStorageError(http.StatusServiceUnavailable, "CREDENTIAL_SAVE_FAILED", "SIWC shadow creation could not be confirmed", err)
	return siwcAuthorizationSaveError(storageErr)
}

func (s *adminServiceImpl) createVerifiedSIWCShadow(ctx context.Context, input *SIWCCreateShadowInput, binding siwcParentBinding, credentials map[string]any) (*Account, error) {
	if err := input.validate(); err != nil {
		return nil, err
	}
	creator, ok := s.accountRepo.(interface {
		CreateShadowWithAccountGroups(context.Context, int64, *Account, []AccountGroup) error
	})
	if !ok {
		return nil, siwcBadRequest("NOT_CONFIGURED", "SIWC shadow creation is unavailable")
	}
	parent, currentBinding, err := readSIWCParentBinding(ctx, s.accountRepo, input.ParentAccountID)
	if err != nil {
		return nil, err
	}
	if binding != currentBinding {
		return nil, errSIWCParentChanged
	}
	groupIDs := input.GroupIDs
	if len(groupIDs) == 0 {
		groupIDs = parent.GroupIDs
	}
	if len(groupIDs) == 0 && s.groupRepo != nil {
		groups, err := s.groupRepo.ListActiveByPlatform(ctx, PlatformOpenAI)
		if err != nil {
			return nil, err
		}
		for _, group := range groups {
			if group.Name == PlatformOpenAI+"-default" {
				groupIDs = []int64{group.ID}
				break
			}
		}
	}
	if len(groupIDs) > 0 {
		if err := s.validateGroupIDsExist(ctx, groupIDs); err != nil {
			return nil, err
		}
		if !input.ConfirmMixedChannelRisk {
			if err := s.checkMixedChannelRisk(ctx, 0, PlatformOpenAI, groupIDs); err != nil {
				return nil, err
			}
		}
	}
	if err := s.ValidateAccountGroupBindings(ctx, groupIDs); err != nil {
		return nil, err
	}
	var proxy *Proxy
	if input.ProxyID != nil {
		if s.proxyRepo == nil {
			return nil, siwcBadRequest("PROXY_NOT_FOUND", "selected proxy is unavailable")
		}
		proxy, err = s.proxyRepo.GetByID(ctx, *input.ProxyID)
		if err != nil {
			return nil, err
		}
		if proxy == nil || !proxy.IsActive() || proxy.IsExpired(time.Now()) {
			return nil, siwcBadRequest("PROXY_NOT_FOUND", "selected proxy is unavailable")
		}
	}
	extra, proxyPool, err := NormalizeAccountProxyPoolConfigExtra(nil, input.ProxyPoolConfig)
	if err != nil {
		return nil, err
	}
	if err := ValidateAccountProxyPoolCombination(proxyPool, proxy); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		const suffix = " (SIWC)"
		parentName := []rune(strings.TrimSpace(parent.Name))
		if limit := maxAccountNameRunes - len(suffix); len(parentName) > limit {
			parentName = parentName[:limit]
		}
		name = strings.TrimSpace(string(parentName) + suffix)
	}
	concurrency, priority := input.Concurrency, input.Priority
	if concurrency <= 0 {
		concurrency = 1
	}
	if priority <= 0 {
		priority = 50
	}
	if normalizeOpenAILoginEmail(stringValue(credentials["authorized_email"])) != binding.email {
		return nil, siwcBadRequest("IDENTITY_MISMATCH", "the verified SIWC email does not match the parent authorization")
	}
	password, hasPassword := credentials["password"]
	credentials = SanitizeStoredCredentials(PlatformOpenAI, shallowCopyMap(credentials))
	if hasPassword {
		credentials["password"] = password
	}
	credentials[SIWCShadowParentIdentityCredentialKey] = binding.identity
	credentials["_token_version"] = time.Now().UnixMilli()
	child, err := buildAccountWithValidatedCredentials(&CreateAccountInput{
		Name: name, Notes: input.Notes, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Credentials: credentials, ProxyID: input.ProxyID, Concurrency: concurrency, Priority: priority,
		RateMultiplier: input.RateMultiplier, LoadFactor: input.LoadFactor,
		ExpiresAt: input.ExpiresAt, AutoPauseOnExpired: input.AutoPauseOnExpired,
	}, extra)
	if err != nil {
		return nil, err
	}
	child.ParentAccountID = &binding.id
	child.QuotaDimension = QuotaDimensionGlobal
	child.UpstreamProtocol = UpstreamProtocolSIWC
	child.Proxy = proxy
	if err := ValidateOpenAISiwcInferenceAccount(child); err != nil {
		return nil, err
	}
	credentialSnapshot, err := cloneAccountJSONMap(child.Credentials)
	if err != nil {
		return nil, siwcAccountCreationError(err)
	}
	permit := siwcShadowCreatePermit{child: child, binding: binding, credentials: credentialSnapshot}
	if err := creator.CreateShadowWithAccountGroups(context.WithValue(ctx, verifiedSIWCShadowCreateKey{}, permit), parent.ID, child, orderedAccountGroups(groupIDs)); err != nil {
		return nil, siwcAccountCreationError(err)
	}
	child.GroupIDs = append([]int64(nil), groupIDs...)
	AfterAccountCommit(ctx, func(commitCtx context.Context) {
		s.ensureAccountProxyPoolAssignmentBestEffort(commitCtx, "create_siwc_shadow", child)
	})
	return child, nil
}
