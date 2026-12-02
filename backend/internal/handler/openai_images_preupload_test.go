package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestSelectForcedOpenAIImageAccount_MissingServiceReturnsTypedDecisionError(t *testing.T) {
	var h *OpenAIGatewayHandler

	selection, decision, err := h.selectForcedOpenAIImageAccount(context.Background(), nil, 42)

	require.Nil(t, selection)
	require.ErrorIs(t, err, service.ErrNoAvailableAccounts)
	var selectionErr *service.OpenAIAccountSelectionError
	require.ErrorAs(t, err, &selectionErr)
	require.Equal(t, decision.FailureReason, selectionErr.Reason)
	require.Equal(t, decision.FailureDetail, selectionErr.Detail)
}

func TestOpenAIImagesPreupload_MultipartSuccessStoresReadyRefs(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := newOpenAIImagesPreuploadMemoryCache()
	uploadedBodies := make(chan []byte, 1)
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
		return newOpenAIImagePreuploadUploadClientForHandlerTest(t, false, uploadedBodies), nil
	})

	groupID := int64(92001)
	account := newOpenAIImagesPreuploadBackendAccount(920011, groupID, true)
	h := newOpenAIImagesPreuploadHandlerForTest(t, []service.Account{account}, store, nil)

	pngBytes := newOpenAIImagesPreuploadPNG(t)
	body, contentType := newOpenAIImagesPreuploadMultipartBody(t, pngBytes)
	w, c := newOpenAIImagesPreuploadHandlerTestContext(groupID, service.PlatformOpenAI, "/v1/images/preuploads", body)
	c.Request.Header.Set("Content-Type", contentType)

	h.ImagesPreuploads(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, pngBytes, <-uploadedBodies)
	require.True(t, strings.HasPrefix(gjson.Get(w.Body.String(), "id").String(), "ipu_"))
	require.Equal(t, "image.preupload", gjson.Get(w.Body.String(), "object").String())
	require.Equal(t, "gpt-image-2", gjson.Get(w.Body.String(), "model").String())
	require.Equal(t, "ready", gjson.Get(w.Body.String(), "status").String())
	require.Greater(t, gjson.Get(w.Body.String(), "expires_at").Int(), time.Now().Unix())

	imageID := gjson.Get(w.Body.String(), "images.0.id").String()
	require.True(t, strings.HasPrefix(imageID, "imgref_"))
	require.Equal(t, "image.preupload.image", gjson.Get(w.Body.String(), "images.0.object").String())
	require.Equal(t, "sub2api-image-ref://"+imageID, gjson.Get(w.Body.String(), "images.0.url").String())
	require.Equal(t, "cat.png", gjson.Get(w.Body.String(), "images.0.filename").String())
	require.Equal(t, "image/png", gjson.Get(w.Body.String(), "images.0.mime_type").String())
	require.Equal(t, int64(len(pngBytes)), gjson.Get(w.Body.String(), "images.0.size_bytes").Int())
	require.Equal(t, int64(1), gjson.Get(w.Body.String(), "images.0.width").Int())
	require.Equal(t, int64(1), gjson.Get(w.Body.String(), "images.0.height").Int())
	require.False(t, gjson.Get(w.Body.String(), "images.0.account_id").Exists())
	require.False(t, gjson.Get(w.Body.String(), "images.0.upstream_file_id").Exists())

	file, ok := store.file(imageID)
	require.True(t, ok)
	require.Equal(t, service.OpenAIImagePreuploadStatusReady, file.Status)
	require.Equal(t, "file-preupload-1", file.UpstreamFileID)
	require.Empty(t, file.Metadata["bytes"])
	require.Empty(t, file.Metadata["base64"])
	require.NotContains(t, file.Metadata, "image_url")
}

func TestOpenAIImagesPreupload_AccountSlotTimeoutExcludesAccountAndSwitches(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(92014)
	accountAID := int64(920141)
	accountBID := int64(920142)
	accountA := newOpenAIImagesPreuploadBackendAccount(accountAID, groupID, true)
	accountA.Priority = 0
	accountA.Credentials["access_token"] = "slot-a-token"
	accountB := newOpenAIImagesPreuploadBackendAccount(accountBID, groupID, true)
	accountB.Priority = 10
	accountB.Credentials["access_token"] = "slot-b-token"

	var (
		attemptMu       sync.Mutex
		accountAttempts []int64
		aWaitFinished   atomic.Bool
		aRetried        atomic.Bool
		waitIncrements  atomic.Int32
		waitDecrements  atomic.Int32
		sawAccountA     atomic.Bool
		sawAccountB     atomic.Bool
	)
	concurrencyCache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			if accountID == accountAID && aWaitFinished.Load() {
				aRetried.Store(true)
			}
			attemptMu.Lock()
			accountAttempts = append(accountAttempts, accountID)
			attemptMu.Unlock()
			return accountID == accountBID, nil
		},
		incrementAccountWaitCountFn: func(ctx context.Context, accountID int64, maxWait int) (bool, error) {
			require.Equal(t, accountAID, accountID)
			if aWaitFinished.Load() {
				aRetried.Store(true)
			}
			waitIncrements.Add(1)
			return true, nil
		},
		decrementAccountWaitCountFn: func(ctx context.Context, accountID int64) error {
			require.Equal(t, accountAID, accountID)
			waitDecrements.Add(1)
			aWaitFinished.Store(true)
			return nil
		},
		getAccountsLoadBatchFn: func(ctx context.Context, accounts []service.AccountWithConcurrency) (map[int64]*service.AccountLoadInfo, error) {
			if aWaitFinished.Load() {
				return map[int64]*service.AccountLoadInfo{
					accountBID: {AccountID: accountBID, CurrentConcurrency: 0, WaitingCount: 0, LoadRate: 0},
				}, nil
			}
			return map[int64]*service.AccountLoadInfo{
				accountAID: {AccountID: accountAID, CurrentConcurrency: 1, WaitingCount: 0, LoadRate: 100},
				accountBID: {AccountID: accountBID, CurrentConcurrency: 1, WaitingCount: 0, LoadRate: 100},
			}, nil
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = true
	cfg.Gateway.Scheduling.FallbackWaitTimeout = 5 * time.Millisecond
	cfg.Gateway.Scheduling.FallbackMaxWaiting = 10
	cfg.Gateway.OpenAIWS.LBTopK = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 1
	store := newOpenAIImagesPreuploadMemoryCache()
	uploadedBodies := make(chan []byte, 1)
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
		return newOpenAIImagePreuploadUploadClientWithObserverForHandlerTest(t, false, uploadedBodies, func(request *http.Request) {
			if request.URL.String() != "https://chatgpt.com/backend-api/files" {
				return
			}
			authorization := request.Header.Get("Authorization")
			sawAccountA.Store(strings.Contains(authorization, "slot-a-token"))
			sawAccountB.Store(strings.Contains(authorization, "slot-b-token"))
		}), nil
	})
	h := newOpenAIImagesPreuploadHandlerWithConcurrencyForTest(t, []service.Account{accountA, accountB}, store, nil, cfg, concurrencyCache)
	h.concurrencyHelper = NewConcurrencyHelper(service.NewConcurrencyService(concurrencyCache), SSEPingFormatNone, time.Millisecond)
	h.maxAccountSwitches = 2
	payload := newOpenAIImagesPreuploadJSONPayload(t)
	w, c := newOpenAIImagesPreuploadHandlerTestContext(groupID, service.PlatformOpenAI, "/v1/images/preuploads", strings.NewReader(payload))

	h.ImagesPreuploads(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.NotEmpty(t, <-uploadedBodies)
	require.False(t, aRetried.Load(), "账号 A 超时后必须通过 failedAccountIDs 从后续选号中排除")
	require.False(t, sawAccountA.Load(), "上游预上传不得使用已超时的账号 A")
	require.True(t, sawAccountB.Load(), "最终上游预上传必须使用账号 B")
	require.Equal(t, int32(1), waitIncrements.Load(), "账号 A 只应进入一次等待队列")
	require.Equal(t, int32(1), waitDecrements.Load(), "账号 A 超时后必须释放等待计数")
	require.Equal(t, int32(1), atomic.LoadInt32(&concurrencyCache.releaseAccountCalled), "账号 B 的已获取槽位必须在请求结束时释放")
	require.Equal(t, strconv.FormatInt(accountBID, 10), store.onlySession(t).Account, "预上传会话必须归属最终账号 B")

	attemptMu.Lock()
	attempts := append([]int64(nil), accountAttempts...)
	attemptMu.Unlock()
	require.NotEmpty(t, attempts)
	for _, accountID := range attempts {
		require.Equal(t, accountBID, accountID, "账号 A 等待超时后，后续槽位尝试只能落到未排除的账号 B")
	}
	require.Equal(t, 1, int(waitDecrements.Load()), "槽位超时后只应发生一次 A 到 B 的账号切换")
}

func TestOpenAIImagesPreupload_JSONDataURLSuccessStoresReadyRefs(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := newOpenAIImagesPreuploadMemoryCache()
	uploadedBodies := make(chan []byte, 1)
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
		return newOpenAIImagePreuploadUploadClientForHandlerTest(t, false, uploadedBodies), nil
	})

	groupID := int64(92002)
	account := newOpenAIImagesPreuploadBackendAccount(920021, groupID, true)
	h := newOpenAIImagesPreuploadHandlerForTest(t, []service.Account{account}, store, nil)

	pngBytes := newOpenAIImagesPreuploadPNG(t)
	payload := `{"model":"gpt-image-2","images":[{"image_url":"data:image/png;base64,` + base64.StdEncoding.EncodeToString(pngBytes) + `"}]}`
	w, c := newOpenAIImagesPreuploadHandlerTestContext(groupID, service.PlatformOpenAI, "/images/preuploads", strings.NewReader(payload))

	h.ImagesPreuploads(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, pngBytes, <-uploadedBodies)
	require.Equal(t, "image.preupload", gjson.Get(w.Body.String(), "object").String())
	imageID := gjson.Get(w.Body.String(), "images.0.id").String()
	require.True(t, strings.HasPrefix(imageID, "imgref_"))
	file, ok := store.file(imageID)
	require.True(t, ok)
	require.Equal(t, service.OpenAIImagePreuploadStatusReady, file.Status)
	require.Equal(t, "file-preupload-1", file.UpstreamFileID)
}

func TestOpenAIImagesPreupload_NoBackendEnabledOAuthAccountReturns503(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := newOpenAIImagesPreuploadMemoryCache()
	groupID := int64(92003)
	h := newOpenAIImagesPreuploadHandlerForTest(t, nil, store, nil)
	payload := newOpenAIImagesPreuploadJSONPayload(t)
	w, c := newOpenAIImagesPreuploadHandlerTestContext(groupID, service.PlatformOpenAI, "/v1/images/preuploads", strings.NewReader(payload))

	h.ImagesPreuploads(c)

	require.Equalf(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())
	require.Contains(t, w.Body.String(), "No available")
}

func TestOpenAIImagesPreupload_UserQueueFullBeforeAccountSelection(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := newOpenAIImagesPreuploadMemoryCache()
	groupID := int64(92013)
	h := newOpenAIImagesPreuploadHandlerForTest(t, nil, store, nil)
	queueFullCache := &helperConcurrencyCacheStub{userSeq: []bool{false}, waitQueueFull: true}
	h.concurrencyHelper = NewConcurrencyHelper(service.NewConcurrencyService(queueFullCache), SSEPingFormatNone, time.Second)
	payload := newOpenAIImagesPreuploadJSONPayload(t)
	w, c := newOpenAIImagesPreuploadHandlerTestContext(groupID, service.PlatformOpenAI, "/v1/images/preuploads", strings.NewReader(payload))

	h.ImagesPreuploads(c)

	require.Equalf(t, http.StatusTooManyRequests, w.Code, "body=%s", w.Body.String())
	require.Contains(t, w.Body.String(), "Too many pending requests")
	require.Contains(t, w.Body.String(), "user wait queue full")
	require.Empty(t, store.sessions)
}

func TestOpenAIImagesPreupload_BackendDisabledOAuthAccountIsRejected(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := newOpenAIImagesPreuploadMemoryCache()
	groupID := int64(92004)
	account := newOpenAIImagesPreuploadBackendAccount(920041, groupID, false)
	h := newOpenAIImagesPreuploadHandlerForTest(t, []service.Account{account}, store, nil)
	payload := newOpenAIImagesPreuploadJSONPayload(t)
	w, c := newOpenAIImagesPreuploadHandlerTestContext(groupID, service.PlatformOpenAI, "/v1/images/preuploads", strings.NewReader(payload))

	h.ImagesPreuploads(c)

	require.Equalf(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())
	require.Contains(t, w.Body.String(), "No available")
	require.Empty(t, store.sessions)
}

func TestOpenAIImagesPreupload_CodexRateLimitedBackendOAuthStillSelected(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := newOpenAIImagesPreuploadMemoryCache()
	uploadedBodies := make(chan []byte, 1)
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
		return newOpenAIImagePreuploadUploadClientForHandlerTest(t, false, uploadedBodies), nil
	})

	groupID := int64(92005)
	account := newOpenAIImagesPreuploadBackendAccount(920051, groupID, true)
	now := time.Now()
	resetAt := now.Add(time.Hour)
	account.RateLimitedAt = &now
	account.RateLimitResetAt = &resetAt
	h := newOpenAIImagesPreuploadHandlerForTest(t, []service.Account{account}, store, nil)
	payload := newOpenAIImagesPreuploadJSONPayload(t)
	w, c := newOpenAIImagesPreuploadHandlerTestContext(groupID, service.PlatformOpenAI, "/v1/images/preuploads", strings.NewReader(payload))

	h.ImagesPreuploads(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.NotEmpty(t, <-uploadedBodies)
}

func TestOpenAIImagesPreupload_UpstreamUploadFailureMarksStoreFailed(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := newOpenAIImagesPreuploadMemoryCache()
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
		return newOpenAIImagePreuploadUploadClientForHandlerTest(t, true, nil), nil
	})

	groupID := int64(92006)
	account := newOpenAIImagesPreuploadBackendAccount(920061, groupID, true)
	h := newOpenAIImagesPreuploadHandlerForTest(t, []service.Account{account}, store, nil)
	pngBytes := newOpenAIImagesPreuploadPNG(t)
	encodedImage := base64.StdEncoding.EncodeToString(pngBytes)
	dataURL := "data:image/png;base64," + encodedImage
	payload := `{"model":"gpt-image-2","images":[{"image_url":"` + dataURL + `"}]}`
	w, c := newOpenAIImagesPreuploadHandlerTestContext(groupID, service.PlatformOpenAI, "/v1/images/preuploads", strings.NewReader(payload))

	h.ImagesPreuploads(c)

	require.Equalf(t, http.StatusBadGateway, w.Code, "body=%s", w.Body.String())
	session := store.onlySession(t)
	require.Equal(t, service.OpenAIImagePreuploadStatusFailed, session.Status)
	require.NotEmpty(t, session.ErrorMessage)
	file, ok := store.file(session.RefIDs[0])
	require.True(t, ok)
	require.Equal(t, service.OpenAIImagePreuploadStatusFailed, file.Status)
	require.Empty(t, file.UpstreamFileID)

}

func TestOpenAIImagesPreupload_StoreUnavailableReturns503(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(92007)
	account := newOpenAIImagesPreuploadBackendAccount(920071, groupID, true)
	cache := &openAIImagesPreuploadGatewayOnlyCache{}
	h := newOpenAIImagesPreuploadHandlerForTest(t, []service.Account{account}, cache, nil)
	payload := newOpenAIImagesPreuploadJSONPayload(t)
	w, c := newOpenAIImagesPreuploadHandlerTestContext(groupID, service.PlatformOpenAI, "/v1/images/preuploads", strings.NewReader(payload))

	h.ImagesPreuploads(c)

	require.Equalf(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())
	require.Contains(t, w.Body.String(), "Preuploaded image store is temporarily unavailable")
}

func TestOpenAIImagesPreupload_StoreUploadingErrorReturnsSanitized503(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(92010)
	account := newOpenAIImagesPreuploadBackendAccount(920101, groupID, true)
	cache := &openAIImagesPreuploadStoreUploadingErrorCache{err: errors.New("redis: dial tcp 10.0.0.7:6379: connect: network secret-token")}
	h := newOpenAIImagesPreuploadHandlerForTest(t, []service.Account{account}, cache, nil)
	payload := newOpenAIImagesPreuploadJSONPayload(t)
	w, c := newOpenAIImagesPreuploadHandlerTestContext(groupID, service.PlatformOpenAI, "/v1/images/preuploads", strings.NewReader(payload))

	h.ImagesPreuploads(c)

	require.Equalf(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())
	require.Contains(t, w.Body.String(), "Preuploaded image store is temporarily unavailable")
	require.NotContains(t, w.Body.String(), "redis:")
	require.NotContains(t, w.Body.String(), "10.0.0.7")
	require.NotContains(t, w.Body.String(), "secret-token")
}

func TestOpenAIImagesPreupload_StoreReadyErrorBestEffortStoreFailedSanitized(t *testing.T) {
	gin.SetMode(gin.TestMode)

	uploadedBodies := make(chan []byte, 1)
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
		return newOpenAIImagePreuploadUploadClientForHandlerTest(t, false, uploadedBodies), nil
	})

	groupID := int64(92011)
	account := newOpenAIImagesPreuploadBackendAccount(920111, groupID, true)
	cache := &openAIImagesPreuploadStoreReadyErrorCache{
		openAIImagesPreuploadMemoryCache: newOpenAIImagesPreuploadMemoryCache(),
		err:                              errors.New("redis: dial tcp 10.0.0.8:6379: i/o timeout internal-secret"),
	}
	h := newOpenAIImagesPreuploadHandlerForTest(t, []service.Account{account}, cache, nil)
	payload := newOpenAIImagesPreuploadJSONPayload(t)
	w, c := newOpenAIImagesPreuploadHandlerTestContext(groupID, service.PlatformOpenAI, "/v1/images/preuploads", strings.NewReader(payload))

	h.ImagesPreuploads(c)

	require.Equalf(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())
	require.NotContains(t, w.Body.String(), "redis:")
	require.NotContains(t, w.Body.String(), "10.0.0.8")
	require.NotContains(t, w.Body.String(), "internal-secret")
	require.NotEmpty(t, <-uploadedBodies)
	require.True(t, cache.failedCalled, "StoreReady failure must best-effort mark session failed")
	require.NotContains(t, cache.failedMessage, "redis:")
	require.NotContains(t, cache.failedMessage, "10.0.0.8")
	require.NotContains(t, cache.failedMessage, "internal-secret")
	session := cache.onlySession(t)
	require.Equal(t, service.OpenAIImagePreuploadStatusFailed, session.Status)
	require.Equal(t, cache.failedMessage, session.ErrorMessage)
}

func TestOpenAIImagesPreuploadBindingStoreErrorReturnsSanitizedHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(92012)
	cache := &openAIImagesPreuploadBindingStoreErrorCache{err: errors.New("redis: dial tcp 10.0.0.9:6379: connect: binding-secret")}
	h := newOpenAIImagesPreuploadHandlerForTest(t, nil, cache, nil)
	body := `{"model":"gpt-image-2","prompt":"edit it","image":"sub2api-image-ref://imgref_binding_store_error"}`
	w, c := newOpenAIImagesPreuploadHandlerTestContext(groupID, service.PlatformOpenAI, "/openai/v1/images/edits", strings.NewReader(body))

	h.Images(c)

	require.Equalf(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())
	require.Contains(t, w.Body.String(), "Preuploaded image store is temporarily unavailable")
	require.NotContains(t, w.Body.String(), "redis:")
	require.NotContains(t, w.Body.String(), "10.0.0.9")
	require.NotContains(t, w.Body.String(), "binding-secret")
}

func TestOpenAIImagesPreupload_NonOpenAIGroupReturns404(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := newOpenAIImagesPreuploadMemoryCache()
	groupID := int64(92008)
	h := newOpenAIImagesPreuploadHandlerForTest(t, nil, store, nil)
	payload := newOpenAIImagesPreuploadJSONPayload(t)
	w, c := newOpenAIImagesPreuploadHandlerTestContext(groupID, service.PlatformAnthropic, "/v1/images/preuploads", strings.NewReader(payload))

	h.ImagesPreuploads(c)

	require.Equalf(t, http.StatusNotFound, w.Code, "body=%s", w.Body.String())
}

func newOpenAIImagesPreuploadHandlerForTest(t *testing.T, accounts []service.Account, gatewayCache service.GatewayCache, httpUpstream service.HTTPUpstream) *OpenAIGatewayHandler {
	t.Helper()
	return newOpenAIImagesPreuploadHandlerWithConcurrencyForTest(t, accounts, gatewayCache, httpUpstream, nil, nil)
}

func newOpenAIImagesPreuploadHandlerWithConcurrencyForTest(t *testing.T, accounts []service.Account, gatewayCache service.GatewayCache, httpUpstream service.HTTPUpstream, cfg *config.Config, concurrencyCache *concurrencyCacheMock) *OpenAIGatewayHandler {
	t.Helper()
	if cfg == nil {
		cfg = &config.Config{}
	}
	cfg.RunMode = config.RunModeSimple
	if concurrencyCache == nil {
		concurrencyCache = &concurrencyCacheMock{
			acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
				return true, nil
			},
			acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
				return true, nil
			},
		}
	}
	concurrencyService := service.NewConcurrencyService(concurrencyCache)
	billingCacheService := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
	gatewayService := service.NewOpenAIGatewayService(
		openAIHandlerAccountRepoStub{accounts: accounts},
		nil,
		nil,
		nil,
		nil,
		nil,
		gatewayCache,
		cfg,
		nil,
		concurrencyService,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheService,
		httpUpstream,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)
	return NewOpenAIGatewayHandler(gatewayService, nil, concurrencyService, billingCacheService, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
}

func newOpenAIImagesPreuploadHandlerTestContext(groupID int64, platform string, path string, body io.Reader) (*httptest.ResponseRecorder, *gin.Context) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, path, body)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      9200,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group:   &service.Group{ID: groupID, Platform: platform, AllowImageGeneration: true},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
	return w, c
}

func newOpenAIImagesPreuploadBackendAccount(id int64, groupID int64, backendEnabled bool) service.Account {
	extra := map[string]any{
		"openai_device_id":  "device-preupload",
		"openai_session_id": "session-preupload",
	}
	if backendEnabled {
		extra["openai_oauth_web_backend_enabled"] = true
	}
	return service.Account{
		ID:          id,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"access_token": "test-token",
			"plan_type":    "free",
		},
		Extra: extra,
	}
}

func newOpenAIImagesPreuploadJSONPayload(t *testing.T) string {
	t.Helper()
	pngBytes := newOpenAIImagesPreuploadPNG(t)
	return `{"model":"gpt-image-2","images":[{"image_url":"data:image/png;base64,` + base64.StdEncoding.EncodeToString(pngBytes) + `"}]}`
}

func newOpenAIImagesPreuploadPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 0xff, A: 0xff})
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func newOpenAIImagesPreuploadMultipartBody(t *testing.T, pngBytes []byte) (io.Reader, string) {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	require.NoError(t, writer.WriteField("model", "gpt-image-2"))
	part, err := writer.CreateFormFile("image", "cat.png")
	require.NoError(t, err)
	_, err = part.Write(pngBytes)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	return bytes.NewReader(buf.Bytes()), writer.FormDataContentType()
}

func newOpenAIImagePreuploadUploadClientForHandlerTest(t *testing.T, fail bool, uploadedBodies chan<- []byte) *req.Client {
	t.Helper()
	return newOpenAIImagePreuploadUploadClientWithObserverForHandlerTest(t, fail, uploadedBodies, nil)
}

func newOpenAIImagePreuploadUploadClientWithObserverForHandlerTest(t *testing.T, fail bool, uploadedBodies chan<- []byte, observe func(*http.Request)) *req.Client {
	t.Helper()
	return newOpenAIImageTestReqClientForHandlerTest(t, func(request *http.Request) (*http.Response, error) {
		if observe != nil {
			observe(request)
		}
		if request.URL.String() == "https://chatgpt.com/backend-api/files" && request.Method == http.MethodPost {
			if fail {
				return newOpenAIImageTestHTTPResponseForHandlerTest(request, http.StatusInternalServerError, nil, []byte(`{"error":"upload unavailable"}`)), nil
			}
			return newOpenAIImageTestHTTPResponseForHandlerTest(request, http.StatusOK, nil, []byte(`{"file_id":"file-preupload-1","upload_url":"https://blob.example.com/upload/preupload-1"}`)), nil
		}
		if request.URL.String() == "https://blob.example.com/upload/preupload-1" && request.Method == http.MethodPut {
			body, err := io.ReadAll(request.Body)
			require.NoError(t, err)
			if uploadedBodies != nil {
				uploadedBodies <- body
			}
			return newOpenAIImageTestHTTPResponseForHandlerTest(request, http.StatusCreated, nil, nil), nil
		}
		if request.URL.String() == "https://chatgpt.com/backend-api/files/file-preupload-1/uploaded" && request.Method == http.MethodPost {
			return newOpenAIImageTestHTTPResponseForHandlerTest(request, http.StatusOK, nil, []byte(`{}`)), nil
		}
		t.Fatalf("unexpected preupload backend request: %s %s", request.Method, request.URL.String())
		return nil, context.Canceled
	})
}

type openAIImagesPreuploadGatewayOnlyCache struct{}

func (openAIImagesPreuploadGatewayOnlyCache) GetSessionAccountID(ctx context.Context, groupID int64, sessionHash string) (int64, error) {
	return 0, errors.New("sticky session not found")
}
func (openAIImagesPreuploadGatewayOnlyCache) SetSessionAccountID(ctx context.Context, groupID int64, sessionHash string, accountID int64, ttl time.Duration) error {
	return nil
}
func (openAIImagesPreuploadGatewayOnlyCache) RefreshSessionTTL(ctx context.Context, groupID int64, sessionHash string, ttl time.Duration) error {
	return nil
}
func (openAIImagesPreuploadGatewayOnlyCache) DeleteSessionAccountID(ctx context.Context, groupID int64, sessionHash string) error {
	return nil
}
func (openAIImagesPreuploadGatewayOnlyCache) SetGrokVideoPendingBilling(context.Context, string, []byte, time.Duration) error {
	return nil
}
func (openAIImagesPreuploadGatewayOnlyCache) GetGrokVideoPendingBilling(context.Context, string) ([]byte, error) {
	return nil, nil
}
func (openAIImagesPreuploadGatewayOnlyCache) ClaimGrokVideoBilled(context.Context, string, time.Duration) (bool, error) {
	return true, nil
}
func (openAIImagesPreuploadGatewayOnlyCache) ReleaseGrokVideoBilled(context.Context, string) error {
	return nil
}
func (openAIImagesPreuploadGatewayOnlyCache) SetReasoningContent(context.Context, string, string, time.Duration) error {
	return nil
}
func (openAIImagesPreuploadGatewayOnlyCache) GetReasoningContent(context.Context, string) (string, error) {
	return "", service.ErrReasoningContentNotFound
}

type openAIImagesPreuploadStoreUploadingErrorCache struct {
	openAIImagesPreuploadGatewayOnlyCache
	err error
}

func (c *openAIImagesPreuploadStoreUploadingErrorCache) StoreUploading(context.Context, service.OpenAIImagePreuploadSession, []service.OpenAIImagePreuploadFile, time.Duration) error {
	return c.err
}

func (c *openAIImagesPreuploadStoreUploadingErrorCache) StoreReady(context.Context, string, []service.OpenAIImagePreuploadUploadedFile, time.Duration) error {
	panic("unexpected StoreReady call")
}

func (c *openAIImagesPreuploadStoreUploadingErrorCache) StoreFailed(context.Context, string, string, time.Duration) error {
	panic("unexpected StoreFailed call")
}

func (c *openAIImagesPreuploadStoreUploadingErrorCache) GetFilesByRefIDs(context.Context, []string) ([]service.OpenAIImagePreuploadFile, error) {
	panic("unexpected GetFilesByRefIDs call")
}

type openAIImagesPreuploadBindingStoreErrorCache struct {
	openAIImagesPreuploadGatewayOnlyCache
	err error
}

func (c *openAIImagesPreuploadBindingStoreErrorCache) StoreUploading(context.Context, service.OpenAIImagePreuploadSession, []service.OpenAIImagePreuploadFile, time.Duration) error {
	panic("unexpected StoreUploading call")
}

func (c *openAIImagesPreuploadBindingStoreErrorCache) StoreReady(context.Context, string, []service.OpenAIImagePreuploadUploadedFile, time.Duration) error {
	panic("unexpected StoreReady call")
}

func (c *openAIImagesPreuploadBindingStoreErrorCache) StoreFailed(context.Context, string, string, time.Duration) error {
	panic("unexpected StoreFailed call")
}

func (c *openAIImagesPreuploadBindingStoreErrorCache) GetFilesByRefIDs(context.Context, []string) ([]service.OpenAIImagePreuploadFile, error) {
	return nil, c.err
}

type openAIImagesPreuploadStoreReadyErrorCache struct {
	*openAIImagesPreuploadMemoryCache
	err           error
	failedCalled  bool
	failedMessage string
}

func (c *openAIImagesPreuploadStoreReadyErrorCache) StoreReady(context.Context, string, []service.OpenAIImagePreuploadUploadedFile, time.Duration) error {
	return c.err
}

func (c *openAIImagesPreuploadStoreReadyErrorCache) StoreFailed(ctx context.Context, sessionID string, errMsg string, ttl time.Duration) error {
	c.failedCalled = true
	c.failedMessage = errMsg
	return c.openAIImagesPreuploadMemoryCache.StoreFailed(ctx, sessionID, errMsg, ttl)
}

type openAIImagesPreuploadMemoryCache struct {
	openAIImagesPreuploadGatewayOnlyCache

	mu       sync.Mutex
	sessions map[string]service.OpenAIImagePreuploadSession
	files    map[string]service.OpenAIImagePreuploadFile
}

func newOpenAIImagesPreuploadMemoryCache() *openAIImagesPreuploadMemoryCache {
	return &openAIImagesPreuploadMemoryCache{
		sessions: make(map[string]service.OpenAIImagePreuploadSession),
		files:    make(map[string]service.OpenAIImagePreuploadFile),
	}
}

func (m *openAIImagesPreuploadMemoryCache) StoreUploading(ctx context.Context, session service.OpenAIImagePreuploadSession, files []service.OpenAIImagePreuploadFile, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if session.Expires.IsZero() {
		session.Expires = time.Now().UTC().Add(ttl)
	}
	m.sessions[session.ID] = session
	for _, file := range files {
		if file.Expires.IsZero() {
			file.Expires = session.Expires
		}
		m.files[file.RefID] = file
	}
	return nil
}

func (m *openAIImagesPreuploadMemoryCache) StoreReady(ctx context.Context, sessionID string, uploaded []service.OpenAIImagePreuploadUploadedFile, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	session := m.sessions[sessionID]
	session.Status = service.OpenAIImagePreuploadStatusReady
	if session.Expires.IsZero() {
		session.Expires = time.Now().UTC().Add(ttl)
	}
	m.sessions[sessionID] = session
	for _, uploadedFile := range uploaded {
		file := m.files[uploadedFile.RefID]
		file.Status = service.OpenAIImagePreuploadStatusReady
		file.UpstreamFileID = uploadedFile.UpstreamFileID
		file.Metadata = uploadedFile.Metadata
		if file.Expires.IsZero() {
			file.Expires = session.Expires
		}
		m.files[uploadedFile.RefID] = file
	}
	return nil
}

func (m *openAIImagesPreuploadMemoryCache) StoreFailed(ctx context.Context, sessionID string, errMsg string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	session := m.sessions[sessionID]
	session.Status = service.OpenAIImagePreuploadStatusFailed
	session.ErrorMessage = errMsg
	m.sessions[sessionID] = session
	for _, refID := range session.RefIDs {
		file := m.files[refID]
		file.Status = service.OpenAIImagePreuploadStatusFailed
		file.ErrorMessage = errMsg
		m.files[refID] = file
	}
	return nil
}

func (m *openAIImagesPreuploadMemoryCache) GetSession(ctx context.Context, sessionID string) (*service.OpenAIImagePreuploadSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	session, ok := m.sessions[sessionID]
	if !ok {
		return nil, service.ErrOpenAIImagePreuploadNotFound
	}
	return &session, nil
}

func (m *openAIImagesPreuploadMemoryCache) GetFile(ctx context.Context, refID string) (*service.OpenAIImagePreuploadFile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	file, ok := m.files[refID]
	if !ok {
		return nil, service.ErrOpenAIImagePreuploadNotFound
	}
	return &file, nil
}

func (m *openAIImagesPreuploadMemoryCache) GetFilesByRefIDs(ctx context.Context, refIDs []string) ([]service.OpenAIImagePreuploadFile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	files := make([]service.OpenAIImagePreuploadFile, 0, len(refIDs))
	for _, refID := range refIDs {
		file, ok := m.files[refID]
		if !ok {
			return nil, service.ErrOpenAIImagePreuploadNotFound
		}
		files = append(files, file)
	}
	return files, nil
}

func (m *openAIImagesPreuploadMemoryCache) file(refID string) (service.OpenAIImagePreuploadFile, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	file, ok := m.files[refID]
	return file, ok
}

func (m *openAIImagesPreuploadMemoryCache) onlySession(t *testing.T) service.OpenAIImagePreuploadSession {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	require.Len(t, m.sessions, 1)
	for _, session := range m.sessions {
		return session
	}
	return service.OpenAIImagePreuploadSession{}
}
