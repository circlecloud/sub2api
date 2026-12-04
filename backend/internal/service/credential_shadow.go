package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

const SIWCShadowParentIdentityCredentialKey = "siwc_parent_identity"

// ValidateSIWCShadowParent checks the account's identity independently of its scheduling and token health.
func ValidateSIWCShadowParent(parent *Account) error {
	_, err := SIWCShadowParentEmail(parent)
	return err
}

var (
	errSIWCInvalidParent          = infraerrors.BadRequest("SIWC_SHADOW_INVALID_PARENT", "SIWC shadow requires a Codex or Web OAuth parent account")
	errSIWCParentIdentityMismatch = infraerrors.BadRequest("SIWC_SHADOW_PARENT_IDENTITY_MISMATCH", "SIWC shadow parent has conflicting authorized emails or upstream account identities")
	errSIWCParentIdentityRequired = infraerrors.BadRequest("SIWC_SHADOW_PARENT_IDENTITY_REQUIRED", "SIWC shadow parent requires a verified email. Reauthorize the Codex or Web account with OpenAI.")
)

func validateSIWCShadowParentKind(parent *Account) error {
	if parent == nil || parent.ID <= 0 || parent.IsShadow() || !parent.IsOpenAIOAuth() ||
		parent.UpstreamProtocolOrDefault() != UpstreamProtocolDefault || parent.QuotaDimensionOrDefault() != QuotaDimensionGlobal ||
		parent.IsOpenAIPersonalAccessToken() || parent.IsOpenAIAgentIdentity() ||
		strings.TrimSpace(parent.GetCredential("client_id")) == openai.ExcelWebOAuthClientID {
		return errSIWCInvalidParent
	}
	marker := parent.Credentials["oauth_flow"]
	rawFlow, isString := marker.(string)
	flow, err := NormalizeOpenAIOAuthFlow(rawFlow)
	if err != nil || flow == UpstreamProtocolSIWC || (marker != nil && !isString) {
		return errSIWCInvalidParent
	}
	return nil
}

// SIWCShadowParentEmail returns the email recorded by the parent's successful authorization.
func SIWCShadowParentEmail(parent *Account) (string, error) {
	if err := validateSIWCShadowParentKind(parent); err != nil {
		return "", err
	}
	email := openAITrustedAuthorizedEmail(parent)
	if !openAIAuthorizedEmailClaimsMatch(parent.Credentials, email) {
		return "", errSIWCParentIdentityMismatch
	}
	if email == "" {
		return "", errSIWCParentIdentityRequired
	}
	return email, nil
}

// SIWCShadowParentIdentity binds a shadow to its parent's approved email and workspace.
func SIWCShadowParentIdentity(parent *Account) (string, error) {
	email, err := SIWCShadowParentEmail(parent)
	if err != nil {
		return "", err
	}
	workspace := strings.TrimSpace(parent.GetCredential("chatgpt_account_id"))
	organization := strings.TrimSpace(parent.GetCredential("organization_id"))
	identity, _ := json.Marshal([...]string{fmt.Sprint(parent.ID), email, workspace, organization})
	sum := sha256.Sum256(identity)
	return hex.EncodeToString(sum[:]), nil
}

// resolveCredentialAccount 解析影子账号到其母账号，用于凭据/Token 透传。
// - 自持凭据的账号：直接返回自身。
// - 继承凭据的账号：通过 repo 获取并校验 OpenAI OAuth 母账号。
// 设计为包级函数（非任何 service 的方法），以便 OpenAIGatewayService / OpenAIQuotaService /
// AccountUsageService 等不同接收者共享同一实现。
func resolveCredentialAccount(ctx context.Context, repo AccountRepository, account *Account) (*Account, error) {
	if !account.IsShadow() || account.IsSIWCShadow() {
		return account, nil
	}
	if !account.IsCredentialShadow() {
		return nil, fmt.Errorf("account %d has an unsupported shadow credential route", account.ID)
	}
	kind := "shadow"
	// Legacy shadows may omit the quota dimension; retain their Spark error wording.
	if account.IsSparkShadow() || (account.QuotaDimension == "" && account.UpstreamProtocolOrDefault() == UpstreamProtocolDefault) {
		kind = "spark shadow"
	} else if account.IsBasispointsExcelShadow() {
		kind = "excel shadow"
	}
	if repo == nil {
		return nil, fmt.Errorf("resolve %s parent %d: account repository unavailable", kind, *account.ParentAccountID)
	}
	parent, err := repo.GetByID(ctx, *account.ParentAccountID)
	if err != nil {
		return nil, fmt.Errorf("resolve %s parent %d: %w", kind, *account.ParentAccountID, err)
	}
	if parent == nil {
		return nil, fmt.Errorf("%s parent %d not found", kind, *account.ParentAccountID)
	}
	// 防御:创建路径已禁二级影子(G6),此处再挡一层——畸形数据/手工 DB 写出的影子→影子链
	// 会让凭据解析停在无凭据的一级影子(只解一层),fail-closed 比静默返回坏母更安全(外审第6轮)。
	if parent.ID != *account.ParentAccountID {
		return nil, fmt.Errorf("%s parent identity mismatch", kind)
	}
	if parent.IsOpenAISiwc() {
		return nil, ErrOpenAISiwcInferenceUnavailable
	}
	if parent.IsShadow() {
		return nil, fmt.Errorf("%s parent %d is itself a shadow", kind, parent.ID)
	}
	if !parent.IsOpenAIOAuth() || (!account.IsBasispointsExcelShadow() && parent.Type != AccountTypeOAuth) {
		return nil, fmt.Errorf("%s parent %d is not OpenAI OAuth", kind, parent.ID)
	}
	return parent, nil
}

// Retained only to identify historical fields in rejection tests.
const webOAuthSnapshotPrefix = "openai_oauth_"

// Web and OAuth share canonical codex_* resource snapshots. Historical fields
// remain untouched and never participate in snapshot reads.
func openAIOAuthSnapshotExtra(account *Account) map[string]any {
	if account == nil {
		return nil
	}
	return account.Extra
}

// excelQuotaSnapshotParentBlockReason validates management access independently
// of inference rate limits. Overload and credential failures remain fail-closed.
func excelQuotaSnapshotParentBlockReason(parent *Account) string {
	if parent == nil {
		return openAIExcelParentUnresolvableReason
	}
	switch {
	case parent.IsOverloaded():
		return openAIExcelParentOverloadedReason
	case parent.Status == StatusError:
		return openAIExcelParentStatusErrorReason
	case !parent.IsCredentialUsableForExcel():
		return openAIExcelParentCredentialReason
	}
	return ""
}

// resolveExcelQuotaSnapshotAccount validates the route and shared credentials
// before querying or persisting a snapshot. Inference rate limits are preserved
// but do not prevent observing quota. A manually disabled parent remains usable.
func resolveExcelQuotaSnapshotAccount(ctx context.Context, repo AccountRepository, account *Account) (*Account, error) {
	if account == nil || !account.IsBasispointsExcelShadow() {
		return account, nil
	}
	if account.Status != StatusActive || !account.IsOpenAIOAuth() {
		return nil, fmt.Errorf("excel quota route is not active OpenAI OAuth")
	}
	parent, err := resolveCredentialAccount(ctx, repo, account)
	if err != nil {
		return nil, err
	}
	if reason := excelQuotaSnapshotParentBlockReason(parent); reason != "" {
		return nil, fmt.Errorf("excel quota resource blocked: %s", reason)
	}
	return parent, nil
}

func (s *OpenAIQuotaService) updateOAuthSnapshot(ctx context.Context, accountID int64, updates map[string]any) error {
	ownerID, err := s.quotaSnapshotAccountID(ctx, accountID)
	if err != nil {
		return err
	}
	owner, err := s.accountRepo.GetByID(ctx, ownerID)
	if err != nil {
		return err
	}
	if owner == nil || owner.ID != ownerID {
		return ErrAccountNotFound
	}
	if !matchesSIWCUsageSourceBinding(ctx, owner) {
		return errSIWCQuotaUnavailable
	}
	return s.accountRepo.UpdateExtra(ctx, ownerID, updates)
}
