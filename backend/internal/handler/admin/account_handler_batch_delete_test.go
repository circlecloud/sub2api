package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type batchDeleteAdminService struct {
	*stubAdminService

	mu               sync.Mutex
	active           int
	maxActive        int
	deletedIDs       []int64
	deleteErrorsByID map[int64]error
	accountsByID     map[int64]*service.Account
}

func (s *batchDeleteAdminService) GetAccountsByIDs(_ context.Context, ids []int64) ([]*service.Account, error) {
	accounts := make([]*service.Account, 0, len(ids))
	for _, id := range ids {
		if s.accountsByID != nil {
			if account, ok := s.accountsByID[id]; ok {
				accounts = append(accounts, account)
			}
			continue
		}
		accounts = append(accounts, &service.Account{ID: id})
	}
	return accounts, nil
}

func (s *batchDeleteAdminService) DeleteAccount(ctx context.Context, id int64) error {
	s.mu.Lock()
	s.active++
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	s.mu.Unlock()

	select {
	case <-ctx.Done():
		s.mu.Lock()
		s.active--
		s.mu.Unlock()
		return ctx.Err()
	case <-time.After(10 * time.Millisecond):
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.active--
	s.deletedIDs = append(s.deletedIDs, id)
	return s.deleteErrorsByID[id]
}

func setupAccountBatchDeleteRouter(adminSvc *batchDeleteAdminService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router.POST("/api/v1/admin/accounts/batch-delete", handler.BatchDelete)
	return router
}

func TestAccountHandlerBatchDeleteReturnsStablePerAccountResults(t *testing.T) {
	adminSvc := &batchDeleteAdminService{
		stubAdminService: newStubAdminService(),
		deleteErrorsByID: map[int64]error{
			3: errors.New("delete failed"),
		},
	}
	router := setupAccountBatchDeleteRouter(adminSvc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/admin/accounts/batch-delete",
		bytes.NewBufferString(`{"account_ids":[5,4,3,2,1,2,0,-1]}`),
	)
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var payload struct {
		Data struct {
			Total      int     `json:"total"`
			Success    int     `json:"success"`
			Failed     int     `json:"failed"`
			SuccessIDs []int64 `json:"success_ids"`
			FailedIDs  []int64 `json:"failed_ids"`
			Errors     []struct {
				AccountID int64  `json:"account_id"`
				Error     string `json:"error"`
			} `json:"errors"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	require.Equal(t, 5, payload.Data.Total)
	require.Equal(t, 4, payload.Data.Success)
	require.Equal(t, 1, payload.Data.Failed)
	require.Equal(t, []int64{1, 2, 4, 5}, payload.Data.SuccessIDs)
	require.Equal(t, []int64{3}, payload.Data.FailedIDs)
	require.Equal(t, int64(3), payload.Data.Errors[0].AccountID)
	require.Equal(t, "delete failed", payload.Data.Errors[0].Error)
	require.LessOrEqual(t, adminSvc.maxActive, 5)
	require.Greater(t, adminSvc.maxActive, 1)
}

func TestAccountHandlerBatchDeleteDoesNotRaceSelectedShadowWithParent(t *testing.T) {
	parentID := int64(1)
	adminSvc := &batchDeleteAdminService{
		stubAdminService: newStubAdminService(),
		accountsByID: map[int64]*service.Account{
			1: {ID: 1},
			2: {ID: 2, ParentAccountID: &parentID},
			3: {ID: 3},
		},
	}
	router := setupAccountBatchDeleteRouter(adminSvc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/admin/accounts/batch-delete",
		bytes.NewBufferString(`{"account_ids":[1,2,3]}`),
	)
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var payload struct {
		Data struct {
			SuccessIDs []int64 `json:"success_ids"`
			FailedIDs  []int64 `json:"failed_ids"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	require.Equal(t, []int64{1, 2, 3}, payload.Data.SuccessIDs)
	require.Empty(t, payload.Data.FailedIDs)
	require.ElementsMatch(t, []int64{1, 3}, adminSvc.deletedIDs)
}

func TestAccountHandlerBatchDeleteRejectsEmptyNormalizedIDs(t *testing.T) {
	adminSvc := &batchDeleteAdminService{
		stubAdminService: newStubAdminService(),
	}
	router := setupAccountBatchDeleteRouter(adminSvc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/admin/accounts/batch-delete",
		bytes.NewBufferString(`{"account_ids":[0,-1]}`),
	)
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
}

type atomicBatchDeleteAdminService struct {
	*stubAdminService
	previewResult *service.AccountBatchDeletePreview
	previewErr    error
	confirmResult *service.AccountBatchDeleteResult
	confirmErr    error
	previewTarget service.AccountBatchDeleteTarget
	confirmTarget service.AccountBatchDeleteTarget
	confirmHash   string
	confirmCalls  int
}

func (s *atomicBatchDeleteAdminService) PreviewAccountBatchDelete(_ context.Context, target service.AccountBatchDeleteTarget) (*service.AccountBatchDeletePreview, error) {
	s.previewTarget = target
	return s.previewResult, s.previewErr
}

func (s *atomicBatchDeleteAdminService) ConfirmAccountBatchDelete(_ context.Context, target service.AccountBatchDeleteTarget, expectedTargetHash string) (*service.AccountBatchDeleteResult, error) {
	s.confirmCalls++
	s.confirmTarget = target
	s.confirmHash = expectedTargetHash
	return s.confirmResult, s.confirmErr
}

func setupAccountAtomicBatchDeleteRouter(adminSvc *atomicBatchDeleteAdminService, actorID int64) (*gin.Engine, *AccountHandler) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: actorID})
		c.Next()
	})
	handler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	handler.SetAccountBatchDeleteSecret(strings.Repeat("s", 32))
	router.POST("/api/v1/admin/accounts/batch-delete/preview", handler.PreviewBatchDelete)
	router.POST("/api/v1/admin/accounts/batch-delete/confirm", handler.ConfirmBatchDelete)
	router.POST("/api/v1/admin/accounts/batch-delete", handler.BatchDelete)
	return router, handler
}

func TestAccountHandlerBatchDeletePreviewAndConfirmBindActorSelectorAndHash(t *testing.T) {
	targetHash := service.AccountBatchDeleteTargetHash([]int64{7, 8, 9})
	adminSvc := &atomicBatchDeleteAdminService{
		stubAdminService: newStubAdminService(),
		previewResult: &service.AccountBatchDeletePreview{
			Count: 3, DirectCount: 2, ShadowCount: 1, Platforms: []string{service.PlatformOpenAI},
			Types: []string{service.AccountTypeOAuth}, TargetHash: targetHash, TargetIDs: []int64{7, 8, 9},
			Accounts: []service.AccountBatchDeletePreviewAccount{
				{ID: 7, Name: "parent", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth},
				{ID: 8, Name: "second", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth},
				{ID: 9, Name: "shadow", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, IsShadow: true},
			},
		},
		confirmResult: &service.AccountBatchDeleteResult{DeletedCount: 3, DirectDeletedCount: 2, ShadowCount: 1},
	}
	router, _ := setupAccountAtomicBatchDeleteRouter(adminSvc, 42)

	previewRecorder := httptest.NewRecorder()
	previewRequest := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/batch-delete/preview", bytes.NewBufferString(`{"filters":{"platform":"openai","search":"target","openai_plan_type":" CHATGPTPRO "}}`))
	previewRequest.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(previewRecorder, previewRequest)
	require.Equal(t, http.StatusOK, previewRecorder.Code)
	var preview accountBatchDeletePreviewResponse
	require.NoError(t, json.Unmarshal(previewRecorder.Body.Bytes(), &preview))
	require.Equal(t, int64(3), preview.MatchedCount)
	require.Equal(t, int64(3), preview.ConfirmedCount)
	require.Equal(t, int64(2), preview.Summary.DirectCount)
	require.Equal(t, int64(1), preview.Summary.ShadowCount)
	require.Equal(t, targetHash, preview.ConfirmedHash)
	require.Len(t, preview.FiltersHash, 64)
	require.Equal(t, []int64{7, 8, 9}, preview.AccountIDs)
	require.Len(t, preview.Accounts, 3)
	require.NotEmpty(t, preview.PreviewToken)
	require.True(t, preview.ExpiresAt.After(time.Now()))
	require.NotNil(t, adminSvc.previewTarget.Filters)
	require.Equal(t, service.PlatformOpenAI, adminSvc.previewTarget.Filters.Platform)
	require.Equal(t, "target", adminSvc.previewTarget.Filters.Search)
	require.Equal(t, "pro", adminSvc.previewTarget.Filters.OpenAIPlanType)

	confirmBody, err := json.Marshal(map[string]any{
		"filters":         map[string]any{"platform": "openai", "search": "target", "openai_plan_type": "pro"},
		"filters_hash":    preview.FiltersHash,
		"preview_token":   preview.PreviewToken,
		"confirmed_hash":  preview.ConfirmedHash,
		"confirmed_count": preview.ConfirmedCount,
	})
	require.NoError(t, err)
	confirmRecorder := httptest.NewRecorder()
	confirmRequest := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/batch-delete", bytes.NewReader(confirmBody))
	confirmRequest.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(confirmRecorder, confirmRequest)
	require.Equal(t, http.StatusOK, confirmRecorder.Code)
	var confirmPayload struct {
		Data struct {
			DeletedCount int64 `json:"deleted_count"`
			Failed       int   `json:"failed"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(confirmRecorder.Body.Bytes(), &confirmPayload))
	require.Equal(t, int64(3), confirmPayload.Data.DeletedCount)
	require.Zero(t, confirmPayload.Data.Failed)
	require.Equal(t, 1, adminSvc.confirmCalls)
	require.Equal(t, targetHash, adminSvc.confirmHash)
	require.NotNil(t, adminSvc.confirmTarget.Filters)
	require.Equal(t, service.PlatformOpenAI, adminSvc.confirmTarget.Filters.Platform)
	require.Equal(t, adminSvc.previewTarget.Filters, adminSvc.confirmTarget.Filters)

	for _, plan := range []string{"", "free"} {
		tamperedBody, err := json.Marshal(map[string]any{
			"filters":      map[string]any{"platform": "openai", "search": "target", "openai_plan_type": plan},
			"filters_hash": preview.FiltersHash, "preview_token": preview.PreviewToken,
			"confirmed_hash": preview.ConfirmedHash, "confirmed_count": preview.ConfirmedCount,
		})
		require.NoError(t, err)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/batch-delete", bytes.NewReader(tamperedBody))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusConflict, rec.Code)
		require.Contains(t, rec.Body.String(), "ACCOUNT_BATCH_DELETE_PREVIEW_INVALID")
		require.Equal(t, 1, adminSvc.confirmCalls, "changing or dropping the plan must not reach deletion")
	}
}

func TestAccountHandlerBatchDeletePreviewAllowsEmptyFiltersAndRejectsZeroMatchConfirm(t *testing.T) {
	emptyHash := service.AccountBatchDeleteTargetHash(nil)
	adminSvc := &atomicBatchDeleteAdminService{
		stubAdminService: newStubAdminService(),
		previewResult: &service.AccountBatchDeletePreview{
			Count: 0, DirectCount: 0, ShadowCount: 0, TargetHash: emptyHash,
			TargetIDs: []int64{}, Accounts: []service.AccountBatchDeletePreviewAccount{},
		},
	}
	router, _ := setupAccountAtomicBatchDeleteRouter(adminSvc, 42)
	previewRecorder := httptest.NewRecorder()
	previewRequest := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/batch-delete/preview", bytes.NewBufferString(`{"filters":{}}`))
	previewRequest.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(previewRecorder, previewRequest)
	require.Equal(t, http.StatusOK, previewRecorder.Code)
	var preview accountBatchDeletePreviewResponse
	require.NoError(t, json.Unmarshal(previewRecorder.Body.Bytes(), &preview))
	require.Zero(t, preview.MatchedCount)
	require.Zero(t, preview.ConfirmedCount)
	require.Empty(t, preview.AccountIDs)
	require.Empty(t, preview.Accounts)
	require.NotEmpty(t, preview.PreviewToken)
	require.NotNil(t, adminSvc.previewTarget.Filters)

	body, err := json.Marshal(map[string]any{
		"filters": map[string]any{}, "filters_hash": preview.FiltersHash,
		"preview_token":  preview.PreviewToken,
		"confirmed_hash": preview.ConfirmedHash, "confirmed_count": 0,
	})
	require.NoError(t, err)
	confirmRecorder := httptest.NewRecorder()
	confirmRequest := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/batch-delete", bytes.NewReader(body))
	confirmRequest.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(confirmRecorder, confirmRequest)
	require.Equal(t, http.StatusBadRequest, confirmRecorder.Code)
	require.Contains(t, confirmRecorder.Body.String(), "ACCOUNT_BATCH_DELETE_EMPTY_TARGET")
	require.Zero(t, adminSvc.confirmCalls)
}

func TestAccountHandlerBatchDeleteConfirmRejectsTamperedExpiredAndDifferentActorTokens(t *testing.T) {
	targetHash := service.AccountBatchDeleteTargetHash([]int64{7})
	adminSvc := &atomicBatchDeleteAdminService{
		stubAdminService: newStubAdminService(),
		confirmResult:    &service.AccountBatchDeleteResult{DeletedCount: 1, DirectDeletedCount: 1},
	}
	router, handler := setupAccountAtomicBatchDeleteRouter(adminSvc, 42)
	target := service.AccountBatchDeleteTarget{Filters: &service.AccountBulkFilter{Platform: service.PlatformOpenAI}}
	filtersHash := accountBatchDeleteFiltersHash(target)
	validToken, err := handler.signAccountBatchDeleteToken(accountBatchDeleteTokenClaims{
		Version: 1, ActorID: 42, FiltersHash: filtersHash,
		ConfirmedHash: targetHash, ConfirmedCount: 1, ExpiresAt: time.Now().Add(time.Minute).Unix(),
	})
	require.NoError(t, err)
	expiredToken, err := handler.signAccountBatchDeleteToken(accountBatchDeleteTokenClaims{
		Version: 1, ActorID: 42, FiltersHash: filtersHash,
		ConfirmedHash: targetHash, ConfirmedCount: 1, ExpiresAt: time.Now().Add(-time.Minute).Unix(),
	})
	require.NoError(t, err)

	tests := []struct {
		name        string
		token       string
		filtersHash string
		targetHash  string
		wantReason  string
	}{
		{name: "tampered signature", token: validToken + "x", targetHash: targetHash, wantReason: "ACCOUNT_BATCH_DELETE_PREVIEW_INVALID"},
		{name: "expired", token: expiredToken, targetHash: targetHash, wantReason: "ACCOUNT_BATCH_DELETE_PREVIEW_EXPIRED"},
		{name: "filters hash mismatch", token: validToken, filtersHash: strings.Repeat("0", 64), targetHash: targetHash, wantReason: "ACCOUNT_BATCH_DELETE_PREVIEW_INVALID"},
		{name: "target hash mismatch", token: validToken, targetHash: strings.Repeat("0", 64), wantReason: "ACCOUNT_BATCH_DELETE_PREVIEW_INVALID"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requestFiltersHash := test.filtersHash
			if requestFiltersHash == "" {
				requestFiltersHash = filtersHash
			}
			body, marshalErr := json.Marshal(map[string]any{
				"filters": map[string]any{"platform": "openai"}, "filters_hash": requestFiltersHash,
				"preview_token": test.token, "confirmed_hash": test.targetHash, "confirmed_count": 1,
			})
			require.NoError(t, marshalErr)
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/batch-delete/confirm", bytes.NewReader(body))
			request.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(recorder, request)
			require.Equal(t, http.StatusConflict, recorder.Code)
			require.Contains(t, recorder.Body.String(), test.wantReason)
		})
	}

	otherActorRouter, _ := setupAccountAtomicBatchDeleteRouter(adminSvc, 99)
	body, err := json.Marshal(map[string]any{
		"filters": map[string]any{"platform": "openai"}, "filters_hash": filtersHash,
		"preview_token": validToken, "confirmed_hash": targetHash, "confirmed_count": 1,
	})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/batch-delete/confirm", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	otherActorRouter.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusConflict, recorder.Code)
	require.Contains(t, recorder.Body.String(), "ACCOUNT_BATCH_DELETE_PREVIEW_INVALID")
	require.Zero(t, adminSvc.confirmCalls)
}

func TestAccountHandlerLegacyBatchDeleteDoesNotUseFilterTransactionCapability(t *testing.T) {
	adminSvc := &atomicBatchDeleteAdminService{stubAdminService: newStubAdminService()}
	router, _ := setupAccountAtomicBatchDeleteRouter(adminSvc, 42)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/batch-delete", bytes.NewBufferString(`{"account_ids":[9,7,7]}`))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusOK, recorder.Code)
	var payload struct {
		Data struct {
			Total      int     `json:"total"`
			Success    int     `json:"success"`
			Failed     int     `json:"failed"`
			SuccessIDs []int64 `json:"success_ids"`
			FailedIDs  []int64 `json:"failed_ids"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload))
	require.Equal(t, 2, payload.Data.Total)
	require.Equal(t, 2, payload.Data.Success)
	require.Zero(t, payload.Data.Failed)
	require.Equal(t, []int64{7, 9}, payload.Data.SuccessIDs)
	require.Empty(t, payload.Data.FailedIDs)
	require.Zero(t, adminSvc.confirmCalls)
	require.Nil(t, adminSvc.previewTarget.Filters)
}
