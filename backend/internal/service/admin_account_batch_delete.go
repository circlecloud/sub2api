package service

import (
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var (
	ErrAccountBatchDeleteTargetChanged = infraerrors.New(
		http.StatusConflict,
		"ACCOUNT_BATCH_DELETE_TARGET_CHANGED",
		"account delete targets changed; preview again before confirming",
	)
)

// AccountBatchDeleteTarget identifies accounts either explicitly or through the
// same filter contract used by account list and bulk-update operations.
type AccountBatchDeleteTarget struct {
	AccountIDs []int64
	Filters    *AccountBulkFilter
}

type AccountBatchDeletePreviewAccount struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	Platform         string `json:"platform"`
	Type             string `json:"type"`
	ParentAccountID  *int64 `json:"parent_account_id,omitempty"`
	IsShadow         bool   `json:"is_shadow"`
	UpstreamProtocol string `json:"upstream_protocol,omitempty"`
}

// AccountBatchDeletePreview contains the final target set after linked shadow
// accounts have been added. Internal ID slices are omitted from the repository
// response and mapped to the explicit preview contract by the HTTP handler.
type AccountBatchDeletePreview struct {
	Count        int64                              `json:"count"`
	DirectCount  int64                              `json:"direct_count"`
	ShadowCount  int64                              `json:"shadow_count"`
	MissingCount int64                              `json:"missing_count"`
	Platforms    []string                           `json:"platforms"`
	Types        []string                           `json:"types"`
	TargetHash   string                             `json:"target_hash"`
	Accounts     []AccountBatchDeletePreviewAccount `json:"accounts"`
	TargetIDs    []int64                            `json:"-"`
	DirectIDs    []int64                            `json:"-"`
	MissingIDs   []int64                            `json:"-"`
}

type AccountBatchDeleteResult struct {
	DeletedCount          int64      `json:"deleted_count"`
	DeletedIDs            []int64    `json:"-"`
	DirectDeletedCount    int64      `json:"direct_deleted_count"`
	DirectDeletedIDs      []int64    `json:"-"`
	MissingCount          int64      `json:"missing_count"`
	MissingIDs            []int64    `json:"-"`
	ShadowCount           int64      `json:"shadow_count"`
	AffectedGroupIDs      []int64    `json:"-"`
	ChannelPricingChanged bool       `json:"-"`
	DeletedAccounts       []*Account `json:"-"`
}

type accountBatchDeleteRepository interface {
	PreviewBatchDeleteTargets(ctx context.Context, target AccountBatchDeleteTarget) (*AccountBatchDeletePreview, error)
	DeleteBatchAccounts(ctx context.Context, target AccountBatchDeleteTarget, expectedTargetHash string) (*AccountBatchDeleteResult, error)
}

func (s *adminServiceImpl) PreviewAccountBatchDelete(ctx context.Context, target AccountBatchDeleteTarget) (*AccountBatchDeletePreview, error) {
	repo, ok := s.accountRepo.(accountBatchDeleteRepository)
	if !ok {
		return nil, errors.New("account batch delete preview is not supported")
	}
	return repo.PreviewBatchDeleteTargets(ctx, normalizeAccountBatchDeleteTarget(target))
}

func normalizeAccountBatchDeleteTarget(target AccountBatchDeleteTarget) AccountBatchDeleteTarget {
	target.AccountIDs = NormalizePositiveInt64IDs(target.AccountIDs)
	if target.Filters != nil {
		filters := *target.Filters
		target.Filters = &filters
	}
	return target
}

func NormalizePositiveInt64IDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func AccountBatchDeleteTargetHash(ids []int64) string {
	ids = NormalizePositiveInt64IDs(ids)
	var payload strings.Builder
	for i, id := range ids {
		if i > 0 {
			payload.WriteByte(',')
		}
		payload.WriteString(strconv.FormatInt(id, 10))
	}
	digest := sha256.Sum256([]byte(payload.String()))
	return hex.EncodeToString(digest[:])
}
