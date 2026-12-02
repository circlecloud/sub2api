package admin

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

const accountBatchDeletePreviewTTL = 5 * time.Minute

var (
	errAccountBatchDeletePreviewExpired = infraerrors.New(
		http.StatusConflict,
		"ACCOUNT_BATCH_DELETE_PREVIEW_EXPIRED",
		"account delete preview expired; preview again before confirming",
	)
	errAccountBatchDeletePreviewInvalid = infraerrors.New(
		http.StatusConflict,
		"ACCOUNT_BATCH_DELETE_PREVIEW_INVALID",
		"account delete preview is invalid; preview again before confirming",
	)
)

type accountBatchDeleteService interface {
	PreviewAccountBatchDelete(ctx context.Context, target service.AccountBatchDeleteTarget) (*service.AccountBatchDeletePreview, error)
	ConfirmAccountBatchDelete(ctx context.Context, target service.AccountBatchDeleteTarget, expectedTargetHash string) (*service.AccountBatchDeleteResult, error)
}

type accountBatchDeleteFilterRequest struct {
	Filters *BulkUpdateAccountFilters `json:"filters"`
}

func (r accountBatchDeleteFilterRequest) target() (service.AccountBatchDeleteTarget, error) {
	// An omitted or empty filters object means the current account list as a
	// whole. Keep the pointer non-nil so repository filter resolution selects
	// the filter path instead of treating the request as a legacy ID delete.
	filters := r.Filters
	if filters == nil {
		filters = &BulkUpdateAccountFilters{}
	}
	filter, err := toServiceBulkUpdateAccountFilters(filters)
	if err != nil {
		return service.AccountBatchDeleteTarget{}, err
	}
	return service.AccountBatchDeleteTarget{Filters: filter}, nil
}

type accountBatchDeleteSummary struct {
	DirectCount  int64    `json:"direct_count"`
	ShadowCount  int64    `json:"shadow_count"`
	MissingCount int64    `json:"missing_count"`
	Platforms    []string `json:"platforms"`
	Types        []string `json:"types"`
}

type accountBatchDeletePreviewResponse struct {
	FiltersHash    string                                     `json:"filters_hash"`
	PreviewToken   string                                     `json:"preview_token"`
	ConfirmedHash  string                                     `json:"confirmed_hash"`
	ConfirmedCount int64                                      `json:"confirmed_count"`
	AccountIDs     []int64                                    `json:"account_ids"`
	Accounts       []service.AccountBatchDeletePreviewAccount `json:"accounts"`
	MatchedCount   int64                                      `json:"matched_count"`
	Summary        accountBatchDeleteSummary                  `json:"summary"`
	ExpiresAt      time.Time                                  `json:"expires_at"`
}

type accountBatchDeleteConfirmRequest struct {
	AccountIDs     []int64                   `json:"account_ids"`
	Filters        *BulkUpdateAccountFilters `json:"filters"`
	FiltersHash    string                    `json:"filters_hash"`
	PreviewToken   string                    `json:"preview_token"`
	ConfirmedHash  string                    `json:"confirmed_hash"`
	ConfirmedCount int64                     `json:"confirmed_count"`
}

func (r accountBatchDeleteConfirmRequest) filterTarget() (service.AccountBatchDeleteTarget, error) {
	return (accountBatchDeleteFilterRequest{Filters: r.Filters}).target()
}

type accountBatchDeleteTokenClaims struct {
	Version        int    `json:"v"`
	ActorID        int64  `json:"actor_id"`
	FiltersHash    string `json:"filters_hash"`
	ConfirmedHash  string `json:"confirmed_hash"`
	ConfirmedCount int64  `json:"confirmed_count"`
	ExpiresAt      int64  `json:"expires_at"`
}

func (h *AccountHandler) PreviewBatchDelete(c *gin.Context) {
	batchService, ok := h.adminService.(accountBatchDeleteService)
	if !ok {
		response.Error(c, http.StatusNotImplemented, "Account batch delete preview is not supported")
		return
	}
	var req accountBatchDeleteFilterRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	target, err := req.target()
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	preview, err := batchService.PreviewAccountBatchDelete(c.Request.Context(), target)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if preview == nil {
		response.ErrorFrom(c, service.ErrAccountBatchDeleteTargetChanged)
		return
	}
	filtersHash := accountBatchDeleteFiltersHash(target)
	expiresAt := time.Now().UTC().Add(accountBatchDeletePreviewTTL)
	token, err := h.signAccountBatchDeleteToken(accountBatchDeleteTokenClaims{
		Version: 1, ActorID: accountBatchDeleteActorID(c), FiltersHash: filtersHash,
		ConfirmedHash: preview.TargetHash, ConfirmedCount: preview.Count, ExpiresAt: expiresAt.Unix(),
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.JSON(http.StatusOK, accountBatchDeletePreviewResponse{
		FiltersHash: filtersHash, PreviewToken: token, ConfirmedHash: preview.TargetHash,
		ConfirmedCount: preview.Count, AccountIDs: append([]int64{}, preview.TargetIDs...),
		Accounts:     append([]service.AccountBatchDeletePreviewAccount{}, preview.Accounts...),
		MatchedCount: preview.Count,
		Summary: accountBatchDeleteSummary{
			DirectCount: preview.DirectCount, ShadowCount: preview.ShadowCount, MissingCount: preview.MissingCount,
			Platforms: append([]string{}, preview.Platforms...), Types: append([]string{}, preview.Types...),
		},
		ExpiresAt: expiresAt,
	})
}

func (h *AccountHandler) ConfirmBatchDelete(c *gin.Context) {
	var req accountBatchDeleteConfirmRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	h.confirmBatchDelete(c, req)
}

func (h *AccountHandler) confirmBatchDelete(c *gin.Context, req accountBatchDeleteConfirmRequest) {
	batchService, ok := h.adminService.(accountBatchDeleteService)
	if !ok {
		response.Error(c, http.StatusNotImplemented, "Account batch delete is not supported")
		return
	}
	target, err := req.filterTarget()
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	claims, err := h.verifyAccountBatchDeleteToken(req.PreviewToken)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	filtersHash := strings.ToLower(strings.TrimSpace(req.FiltersHash))
	confirmedHash := strings.ToLower(strings.TrimSpace(req.ConfirmedHash))
	if req.ConfirmedCount <= 0 || claims.ConfirmedCount <= 0 {
		response.ErrorFrom(c, infraerrors.BadRequest(
			"ACCOUNT_BATCH_DELETE_EMPTY_TARGET",
			"matched_count must be greater than zero before confirming deletion",
		))
		return
	}
	if claims.ActorID != accountBatchDeleteActorID(c) ||
		!hmac.Equal([]byte(claims.FiltersHash), []byte(filtersHash)) ||
		!hmac.Equal([]byte(claims.FiltersHash), []byte(accountBatchDeleteFiltersHash(target))) ||
		claims.ConfirmedCount != req.ConfirmedCount ||
		!hmac.Equal([]byte(claims.ConfirmedHash), []byte(confirmedHash)) {
		response.ErrorFrom(c, errAccountBatchDeletePreviewInvalid)
		return
	}
	result, err := batchService.ConfirmAccountBatchDelete(c.Request.Context(), target, claims.ConfirmedHash)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if result == nil || result.DeletedCount != claims.ConfirmedCount {
		response.ErrorFrom(c, service.ErrAccountBatchDeleteTargetChanged)
		return
	}
	response.Success(c, gin.H{
		"deleted_count":        result.DeletedCount,
		"failed":               0,
		"direct_deleted_count": result.DirectDeletedCount,
		"shadow_count":         result.ShadowCount,
		"missing_count":        result.MissingCount,
	})
}

func accountBatchDeleteActorID(c *gin.Context) int64 {
	if subject, ok := middleware.GetAuthSubjectFromContext(c); ok {
		return subject.UserID
	}
	return 0
}

func accountBatchDeleteFiltersHash(target service.AccountBatchDeleteTarget) string {
	raw, _ := json.Marshal(struct {
		Filters *service.AccountBulkFilter `json:"filters"`
	}{Filters: target.Filters})
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func (h *AccountHandler) signAccountBatchDeleteToken(claims accountBatchDeleteTokenClaims) (string, error) {
	secret := h.accountBatchDeleteSecret
	if len(secret) < 32 {
		return "", errors.New("account batch delete signing key is not configured")
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(encoded))
	signature := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encoded + "." + signature, nil
}

func (h *AccountHandler) verifyAccountBatchDeleteToken(token string) (*accountBatchDeleteTokenClaims, error) {
	secret := h.accountBatchDeleteSecret
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(secret) < 32 || len(parts) != 2 {
		return nil, errAccountBatchDeletePreviewInvalid
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(parts[0]))
	expectedSignature := mac.Sum(nil)
	providedSignature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(expectedSignature, providedSignature) {
		return nil, errAccountBatchDeletePreviewInvalid
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errAccountBatchDeletePreviewInvalid
	}
	var claims accountBatchDeleteTokenClaims
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Version != 1 ||
		len(claims.FiltersHash) != sha256.Size*2 || len(claims.ConfirmedHash) != sha256.Size*2 ||
		claims.ConfirmedCount < 0 {
		return nil, errAccountBatchDeletePreviewInvalid
	}
	if time.Now().UTC().Unix() >= claims.ExpiresAt {
		return nil, errAccountBatchDeletePreviewExpired
	}
	return &claims, nil
}
