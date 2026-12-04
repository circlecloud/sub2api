package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var errSIWCQuotaUnavailable = infraerrors.Conflict("OPENAI_SIWC_PARENT_QUOTA_UNAVAILABLE", "The bound parent account's quota is unavailable")

// resolveSIWCQuotaParent follows the explicit binding and checks it before reading
// any snapshot or obtaining upstream credentials.
func resolveSIWCQuotaParent(ctx context.Context, repo AccountRepository, child *Account, action string) (*Account, error) {
	if err := scopedAccountAccess(ctx, repo, child, action, false); err != nil {
		return nil, err
	}
	if repo == nil || !child.IsSIWCShadow() {
		return nil, errSIWCQuotaUnavailable
	}
	parentID := child.ResourceAccountID()
	parents, batched := ctx.Value(siwcUsageBatchParentsKey{}).(map[int64]*Account)
	parent := parents[parentID]
	if !batched || (action != "accounts.usage.read" && action != "accounts.stats.read") {
		var err error
		parent, err = repo.GetByID(ctx, parentID)
		if err != nil && !errors.Is(err, ErrAccountNotFound) {
			return nil, fmt.Errorf("load SIWC quota parent: %w", err)
		}
	}
	if err := scopedAccountAccess(ctx, repo, parent, action, false); err != nil {
		return nil, err
	}
	if !SIWCQuotaParentMatches(child, parent) {
		return nil, errSIWCQuotaUnavailable
	}
	return parent, nil
}

// SIWCQuotaParentMatches reports whether the current parent still matches the approved binding.
func SIWCQuotaParentMatches(child, parent *Account) bool {
	if !child.IsSIWCShadow() || parent == nil || parent.ID != child.ResourceAccountID() {
		return false
	}
	identity, err := SIWCShadowParentIdentity(parent)
	return err == nil && identity != "" && identity == child.GetCredential(SIWCShadowParentIdentityCredentialKey)
}

// SIWCQuotaParentUsable reports whether a verified binding allows an active quota refresh.
func SIWCQuotaParentUsable(child, parent *Account) bool {
	return SIWCQuotaParentMatches(child, parent) && (child.Status == "" || child.Status == StatusActive) &&
		siwcQuotaParentCanRefresh(parent)
}

func siwcQuotaParentCanRefresh(parent *Account) bool {
	return parent != nil && (parent.Status == "" || parent.Status == StatusActive) && excelQuotaSnapshotParentBlockReason(parent) == ""
}

func (s *AccountUsageService) getSIWCUsage(ctx context.Context, account *Account, force, cachedOnly bool) (*UsageInfo, error) {
	const action = "accounts.usage.read"
	unavailable := func() *UsageInfo {
		usage := &UsageInfo{Source: "passive", SIWCParentUnavailable: true}
		if force {
			usage.ErrorCode, usage.Error = errorCodeQuotaRefreshFailed, errSIWCQuotaUnavailable.Message
		}
		return usage
	}
	parent, err := resolveSIWCQuotaParent(ctx, s.accountRepo, account, action)
	if errors.Is(err, errSIWCQuotaUnavailable) {
		return unavailable(), nil
	}
	if err != nil {
		return nil, err
	}
	var usage *UsageInfo
	canRefresh := (account.Status == "" || account.Status == StatusActive) && siwcQuotaParentCanRefresh(parent)
	if cachedOnly || !canRefresh {
		usage, err = s.getCachedUsageForAccount(ctx, parent)
	} else {
		readCtx := WithSIWCUsageSourceBinding(ctx, account)
		if adminaccess.RestrictedFromContext(ctx) != nil {
			readCtx = context.WithValue(readCtx, siwcQuotaParentIdentityKey{}, account.GetCredential(SIWCShadowParentIdentityCredentialKey))
		}
		if IsOpenAIWebAccount(parent) {
			usage = s.getOpenAIWebUsage(readCtx, parent, force)
		} else {
			usage, err = s.getOpenAIUsage(readCtx, parent, force)
			if err != nil {
				return nil, err
			}
		}
		if _, batched := ctx.Value(siwcUsageBatchParentsKey{}).(map[int64]*Account); !batched {
			// Batch reads recheck current bindings together before returning results.
			account, err = s.accountRepo.GetByID(ctx, account.ID)
			if errors.Is(err, ErrAccountNotFound) || (err == nil && !account.IsSIWCShadow()) {
				return unavailable(), nil
			}
			if err != nil {
				return nil, err
			}
			currentParent, err := resolveSIWCQuotaParent(ctx, s.accountRepo, account, action)
			if err == nil && (currentParent.ID != parent.ID || !matchesSIWCUsageSourceBinding(readCtx, currentParent)) {
				err = errSIWCQuotaUnavailable
			}
			parent = currentParent
			if errors.Is(err, errSIWCQuotaUnavailable) {
				return unavailable(), nil
			}
			if err != nil {
				return nil, err
			}
		}
	}
	if err != nil || usage == nil {
		return usage, err
	}

	result := &UsageInfo{
		FiveHour: usage.FiveHour, SevenDay: usage.SevenDay, PlusPriority: usage.PlusPriority,
		Source: usage.Source, UpdateMethod: usage.UpdateMethod, UpdatedAt: usage.UpdatedAt,
		OpenAIImageGen: usage.OpenAIImageGen, OpenAIFileUpload: usage.OpenAIFileUpload,
		OpenAIChatGPTInitUpdatedAt: usage.OpenAIChatGPTInitUpdatedAt, MediaUsage: usage.MediaUsage,
		OpenAICreditsSnapshot: usage.OpenAICreditsSnapshot,
		Error:                 usage.Error, ErrorCode: usage.ErrorCode,
	}
	if force && !canRefresh {
		result.Error, result.ErrorCode = errSIWCQuotaUnavailable.Message, errorCodeQuotaRefreshFailed
	}
	s.redactSIWCUsage(ctx, account, parent, result)
	return result, nil
}

func (s *AccountUsageService) redactSIWCUsage(ctx context.Context, child, parent *Account, usage *UsageInfo) {
	both := func(action string) bool {
		return scopedAccountAccess(ctx, s.accountRepo, child, action, false) == nil &&
			scopedAccountAccess(ctx, s.accountRepo, parent, action, false) == nil
	}
	if !both("openai.quota.read") {
		usage.OpenAICreditsSnapshot = nil
	}
	if both("accounts.stats.read") {
		return
	}
	usage.MediaUsage = nil
	window := func(progress *UsageProgress) *UsageProgress {
		if progress == nil {
			return nil
		}
		copy := *progress
		copy.WindowStats = nil
		copy.Prediction = nil
		return &copy
	}
	usage.FiveHour, usage.SevenDay, usage.PlusPriority = window(usage.FiveHour), window(usage.SevenDay), window(usage.PlusPriority)
	usage.OpenAIImageGen, usage.OpenAIFileUpload = window(usage.OpenAIImageGen), window(usage.OpenAIFileUpload)
}

type siwcUsageSourceBindingKey struct{}

// WithSIWCUsageSourceBinding pins a verified usage source across resource service calls.
func WithSIWCUsageSourceBinding(ctx context.Context, child *Account) context.Context {
	return context.WithValue(ctx, siwcUsageSourceBindingKey{}, child.GetCredential(SIWCShadowParentIdentityCredentialKey))
}

func isSIWCUsageSourceRequest(ctx context.Context) bool {
	return ctx.Value(siwcUsageSourceBindingKey{}) != nil
}

func matchesSIWCUsageSourceBinding(ctx context.Context, parent *Account) bool {
	expected, ok := ctx.Value(siwcUsageSourceBindingKey{}).(string)
	if !ok {
		return true
	}
	identity, err := SIWCShadowParentIdentity(parent)
	return err == nil && expected == identity
}

func (s *AccountUsageService) readSharedOpenAIResourceUsage(ctx context.Context, parent *Account, force bool) (*UsageInfo, error) {
	usage, err := s.getOpenAIUsage(ctx, parent, force)
	if usage == nil {
		return nil, err
	}
	copy := *usage
	if copy.FiveHour != nil && copy.FiveHour.UtilizationUnknown {
		copy.FiveHour = nil
	}
	if copy.SevenDay != nil && copy.SevenDay.UtilizationUnknown {
		copy.SevenDay = nil
	}
	return &copy, err
}

type siwcUsageBatchParentsKey struct{}
type openAIUsageBatchKey struct{}

type openAIUsageBatchRead struct {
	mu      sync.Mutex
	results map[string]openAIUsageResult
}

type openAIUsageResult struct {
	usage *UsageInfo
	err   error
}

func openAIUsageBatchReads(ctx context.Context) map[int64]*openAIUsageBatchRead {
	reads, _ := ctx.Value(openAIUsageBatchKey{}).(map[int64]*openAIUsageBatchRead)
	return reads
}

func openAIQuotaWorkspaceMissing(account *Account) bool {
	return strings.TrimSpace(account.GetCredential("chatgpt_account_id")) == "" &&
		strings.TrimSpace(account.GetCredential("organization_id")) == ""
}

func openAIQuotaFlightScope(ctx context.Context) string {
	if principal := adminaccess.RestrictedFromContext(ctx); principal != nil {
		return fmt.Sprintf("%p", principal)
	}
	return ""
}

func (s *AccountUsageService) getOpenAIUsage(ctx context.Context, account *Account, force bool) (*UsageInfo, error) {
	identity, err := SIWCShadowParentIdentity(account)
	if err != nil || identity == "" {
		return s.readOpenAIUsage(ctx, account, force)
	}
	expected, _ := ctx.Value(siwcQuotaParentIdentityKey{}).(string)
	allowMissingWorkspace := expected != "" && openAIQuotaWorkspaceMissing(account)
	key := fmt.Sprintf("%d:%s:%t:%s:%t", account.ID, identity, force, openAIQuotaFlightScope(ctx), allowMissingWorkspace)
	read := func() (*UsageInfo, error) {
		if s.cache == nil {
			return s.readOpenAIUsage(ctx, account, force)
		}
		value, err, _ := s.cache.openAIUsageFlight.Do(key, func() (any, error) {
			return s.readOpenAIUsage(ctx, account, force)
		})
		if err != nil {
			return nil, err
		}
		return value.(*UsageInfo), nil
	}
	batch := openAIUsageBatchReads(ctx)[account.ID]
	if batch == nil {
		return read()
	}
	batch.mu.Lock()
	defer batch.mu.Unlock()
	result, ok := batch.results[key]
	if !ok {
		result.usage, result.err = read()
		batch.results[key] = result
	}
	return result.usage, result.err
}
