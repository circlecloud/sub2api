package handler

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIGatewayFiles_SuccessForwardsToStandardV1Files(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(93001)
	upstream := &openAIFilesHandlerHTTPUpstream{response: &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"application/json"},
		},
		Body: io.NopCloser(strings.NewReader(`{"id":"file-handler","object":"file","bytes":11,"created_at":1710000000,"filename":"knowledge.txt","purpose":"assistants"}`)),
	}}
	h := newOpenAIFilesHandlerForTest(t, []service.Account{newOpenAIFilesAPIKeyAccount(930011, groupID)}, upstream)
	body, contentType := newOpenAIFilesMultipartBody(t, "assistants", "knowledge.txt", []byte("hello files"))
	w, c := newOpenAIFilesHandlerTestContext(groupID, service.PlatformOpenAI, "/v1/files", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", contentType)

	h.Files(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "file-handler", gjson.Get(w.Body.String(), "id").String())
	require.Equal(t, "file", gjson.Get(w.Body.String(), "object").String())
	require.Equal(t, int64(11), gjson.Get(w.Body.String(), "bytes").Int())
	require.NotNil(t, upstream.request)
	require.Equal(t, "/v1/files", upstream.request.URL.Path)
	requireMultipartFileUploadForwarded(t, upstream.request.Header.Get("Content-Type"), upstream.body, "assistants", "knowledge.txt", []byte("hello files"))
}

func TestOpenAIGatewayFiles_FailsOverToNextBillingGroupAfterUnsupportedGroup(t *testing.T) {
	gin.SetMode(gin.TestMode)

	firstGroup := &service.Group{ID: 93010, Name: "files-primary", Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true}
	secondGroup := &service.Group{ID: 93011, Name: "files-backup", Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true}
	account := newOpenAIFilesAPIKeyAccount(930111, secondGroup.ID)
	upstream := &openAIFilesHandlerHTTPUpstream{response: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"id":"file-billing-group-failover","object":"file","bytes":11,"created_at":1710000000,"filename":"knowledge.txt","purpose":"assistants"}`)),
	}}
	h := newOpenAIFilesHandlerWithConcurrencyForTest(t, []service.Account{account}, upstream, &config.Config{RunMode: config.RunModeSimple}, nil)
	body, contentType := newOpenAIFilesMultipartBody(t, "assistants", "knowledge.txt", []byte("hello files"))
	w, c := newOpenAIFilesHandlerTestContext(firstGroup.ID, service.PlatformAnthropic, "/v1/files", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", contentType)
	user := &service.User{ID: 1, Balance: 100, Concurrency: 1}
	apiKey := &service.APIKey{ID: 9300, User: user, Group: firstGroup, GroupID: &firstGroup.ID, GroupRoute: &service.APIKeyGroupRoute{Groups: []*service.Group{firstGroup, secondGroup}}}
	firstSelection := &service.APIKeyGroupSelection{Group: firstGroup, SortOrder: 10}
	secondSelection := &service.APIKeyGroupSelection{Group: secondGroup, SortOrder: 20}
	state := service.NewAPIKeyGroupRouteState(apiKey.GroupRoute.Groups)
	state.SetSelectionAt(0, firstSelection)
	state.SetSelectionAt(1, secondSelection)
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware.ContextKeyBillingGroupSelection), firstSelection)
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{firstSelection, secondSelection})
	c.Set(string(middleware.ContextKeyBillingGroupRouteState), state)

	h.Files(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, account.ID, upstream.accountID)
	require.Equal(t, "file-billing-group-failover", gjson.Get(w.Body.String(), "id").String())
	require.Empty(t, state.Failures(), "unsupported groups are skipped and not exposed as route failures")
	selection, ok := middleware.GetBillingGroupSelectionFromContext(c)
	require.True(t, ok)
	require.Same(t, secondSelection, selection)
}

func TestOpenAIGatewayFiles_AccountSlotTimeoutExcludesAccountAndSwitches(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(93006)
	accountAID := int64(930061)
	accountBID := int64(930062)
	accountA := newOpenAIFilesAPIKeyAccount(accountAID, groupID)
	accountA.Priority = 0
	accountB := newOpenAIFilesAPIKeyAccount(accountBID, groupID)
	accountB.Priority = 10
	accountB.Credentials["api_key"] = "sk-handler-test-b"

	var (
		attemptMu       sync.Mutex
		accountAttempts []int64
		aWaitFinished   atomic.Bool
		aRetried        atomic.Bool
		waitIncrements  atomic.Int32
		waitDecrements  atomic.Int32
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
	upstream := &openAIFilesHandlerHTTPUpstream{response: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"id":"file-slot-switch","object":"file","bytes":11,"created_at":1710000000,"filename":"knowledge.txt","purpose":"assistants"}`)),
	}}
	h := newOpenAIFilesHandlerWithConcurrencyForTest(t, []service.Account{accountA, accountB}, upstream, cfg, concurrencyCache)
	h.concurrencyHelper = NewConcurrencyHelper(service.NewConcurrencyService(concurrencyCache), SSEPingFormatNone, time.Millisecond)
	h.maxAccountSwitches = 2
	body, contentType := newOpenAIFilesMultipartBody(t, "assistants", "knowledge.txt", []byte("hello files"))
	w, c := newOpenAIFilesHandlerTestContext(groupID, service.PlatformOpenAI, "/v1/files", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", contentType)

	h.Files(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, accountBID, upstream.accountID, "最终上游必须使用账号 B")
	require.False(t, aRetried.Load(), "账号 A 超时后必须通过 failedAccountIDs 从后续选号中排除")
	require.Equal(t, int32(1), waitIncrements.Load(), "账号 A 只应进入一次等待队列")
	require.Equal(t, int32(1), waitDecrements.Load(), "账号 A 超时后必须释放等待计数")
	require.Equal(t, int32(1), atomic.LoadInt32(&concurrencyCache.releaseAccountCalled), "账号 B 的已获取槽位必须在请求结束时释放")

	attemptMu.Lock()
	attempts := append([]int64(nil), accountAttempts...)
	attemptMu.Unlock()
	require.NotEmpty(t, attempts)
	for _, accountID := range attempts {
		require.Equal(t, accountBID, accountID, "账号 A 等待超时后，后续槽位尝试只能落到未排除的账号 B")
	}
	require.Equal(t, 1, int(waitDecrements.Load()), "槽位超时后只应发生一次 A 到 B 的账号切换")
}

func TestShouldReplayOpenAIAccountSlotWaitError_PreservesCurrentSelectionErrors(t *testing.T) {
	repositoryErr := errors.New("repository unavailable")
	tests := []struct {
		name     string
		decision service.OpenAIAccountScheduleDecision
		err      error
		want     bool
	}{
		{
			name: "all excluded replays previous concurrency error",
			decision: service.OpenAIAccountScheduleDecision{
				FailureReason: "all_excluded",
			},
			err:  service.ErrNoAvailableAccounts,
			want: true,
		},
		{
			name: "generic no available replays previous concurrency error",
			err:  service.ErrNoAvailableAccounts,
			want: true,
		},
		{
			name: "repository error remains current",
			err:  repositoryErr,
			want: false,
		},
		{
			name: "scheduler backend error remains current even when joined with no available",
			decision: service.OpenAIAccountScheduleDecision{
				FailureReason: "concurrency_backend_error",
			},
			err:  errors.Join(service.ErrNoAvailableAccounts, repositoryErr),
			want: false,
		},
		{
			name: "typed endpoint capability error remains current",
			decision: service.OpenAIAccountScheduleDecision{
				FailureReason: service.OpenAISelectionFailureReasonEndpointIncompatible,
			},
			err:  service.ErrNoAvailableAccounts,
			want: false,
		},
		{
			name: "typed channel restriction remains current",
			decision: service.OpenAIAccountScheduleDecision{
				FailureReason: service.OpenAISelectionFailureReasonChannelModelRestricted,
			},
			err:  service.ErrNoAvailableAccounts,
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := service.WithOpenAIAccountSelectionDecision(tt.err, tt.decision)
			require.Equal(t, tt.want, shouldReplayOpenAIAccountSlotWaitError(tt.decision, err))
		})
	}
}

func TestOpenAIGatewayFiles_MissingPurposeReturns400(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(93002)
	h := newOpenAIFilesHandlerForTest(t, []service.Account{newOpenAIFilesAPIKeyAccount(930021, groupID)}, nil)
	body, contentType := newOpenAIFilesMultipartBody(t, "", "knowledge.txt", []byte("hello files"))
	w, c := newOpenAIFilesHandlerTestContext(groupID, service.PlatformOpenAI, "/v1/files", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", contentType)

	h.Files(c)

	require.Equalf(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())
	require.Contains(t, w.Body.String(), "purpose")
}

func TestOpenAIGatewayFiles_UpstreamErrorPassesThroughStatusRetryAfterAndJSONBody(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(93004)
	upstreamBody := `{"error":{"message":"rate limited","type":"rate_limit_error","code":"rate_limit"}}`
	upstream := &openAIFilesHandlerHTTPUpstream{response: &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header: http.Header{
			"Content-Type": []string{"application/json"},
			"Retry-After":  []string{"7"},
		},
		Body: io.NopCloser(strings.NewReader(upstreamBody)),
	}}
	h := newOpenAIFilesHandlerForTest(t, []service.Account{newOpenAIFilesAPIKeyAccount(930041, groupID)}, upstream)
	body, contentType := newOpenAIFilesMultipartBody(t, "assistants", "knowledge.txt", []byte("hello files"))
	w, c := newOpenAIFilesHandlerTestContext(groupID, service.PlatformOpenAI, "/v1/files", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", contentType)

	h.Files(c)

	require.Equalf(t, http.StatusTooManyRequests, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "7", w.Header().Get("Retry-After"))
	require.Equal(t, "rate_limit_error", gjson.Get(w.Body.String(), "error.type").String())
	require.Equal(t, "rate limited", gjson.Get(w.Body.String(), "error.message").String())
	require.False(t, gjson.Get(w.Body.String(), "error.type").String() == "api_error")
}

func TestOpenAIGatewayFiles_UpstreamNonJSONErrorPreservesRetryAfterAndFallsBack(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(93005)
	upstream := &openAIFilesHandlerHTTPUpstream{response: &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header: http.Header{
			"Content-Type": []string{"text/plain"},
			"Retry-After":  []string{"7"},
		},
		Body: io.NopCloser(strings.NewReader("too many requests")),
	}}
	h := newOpenAIFilesHandlerForTest(t, []service.Account{newOpenAIFilesAPIKeyAccount(930051, groupID)}, upstream)
	body, contentType := newOpenAIFilesMultipartBody(t, "assistants", "knowledge.txt", []byte("hello files"))
	w, c := newOpenAIFilesHandlerTestContext(groupID, service.PlatformOpenAI, "/v1/files", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", contentType)

	h.Files(c)

	require.Equalf(t, http.StatusTooManyRequests, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "7", w.Header().Get("Retry-After"))
	require.Equal(t, "api_error", gjson.Get(w.Body.String(), "error.type").String())
	require.Contains(t, gjson.Get(w.Body.String(), "error.message").String(), "upstream returned status 429")
	require.NotEqual(t, "too many requests", strings.TrimSpace(w.Body.String()))
}

func TestOpenAIGatewayFiles_NonOpenAIGroupReturns404(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(93003)
	h := newOpenAIFilesHandlerForTest(t, nil, nil)
	body, contentType := newOpenAIFilesMultipartBody(t, "assistants", "knowledge.txt", []byte("hello files"))
	w, c := newOpenAIFilesHandlerTestContext(groupID, service.PlatformAnthropic, "/v1/files", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", contentType)

	h.Files(c)

	require.Equalf(t, http.StatusNotFound, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "Files API is not supported for this platform", gjson.Get(w.Body.String(), "error.message").String())
}

func newOpenAIFilesHandlerForTest(t *testing.T, accounts []service.Account, httpUpstream service.HTTPUpstream) *OpenAIGatewayHandler {
	t.Helper()
	return newOpenAIFilesHandlerWithConcurrencyForTest(t, accounts, httpUpstream, nil, nil)
}

func newOpenAIFilesHandlerWithConcurrencyForTest(t *testing.T, accounts []service.Account, httpUpstream service.HTTPUpstream, cfg *config.Config, concurrencyCache *concurrencyCacheMock) *OpenAIGatewayHandler {
	t.Helper()
	if cfg == nil {
		cfg = &config.Config{}
	}
	if cfg.RunMode == "" {
		cfg.RunMode = config.RunModeSimple
	}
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
		nil,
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

func newOpenAIFilesHandlerTestContext(groupID int64, platform string, path string, body io.Reader) (*httptest.ResponseRecorder, *gin.Context) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, path, body)
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      9300,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group:   &service.Group{ID: groupID, Platform: platform},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
	return w, c
}

func newOpenAIFilesAPIKeyAccount(id int64, groupID int64) service.Account {
	return service.Account{
		ID:          id,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":  "sk-handler-test",
			"base_url": "https://upstream.example/v1",
		},
	}
}

func newOpenAIFilesMultipartBody(t *testing.T, purpose string, filename string, data []byte) ([]byte, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if purpose != "" {
		require.NoError(t, writer.WriteField("purpose", purpose))
	}
	part, err := writer.CreateFormFile("file", filename)
	require.NoError(t, err)
	_, err = part.Write(data)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	return body.Bytes(), writer.FormDataContentType()
}

type openAIFilesHandlerHTTPUpstream struct {
	request   *http.Request
	body      []byte
	accountID int64
	response  *http.Response
	err       error
}

func (u *openAIFilesHandlerHTTPUpstream) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	u.request = req
	u.accountID = accountID
	if req != nil && req.Body != nil {
		u.body, _ = io.ReadAll(req.Body)
	}
	if u.err != nil {
		return nil, u.err
	}
	return u.response, nil
}

func (u *openAIFilesHandlerHTTPUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

func requireMultipartFileUploadForwarded(t *testing.T, contentType string, body []byte, wantPurpose string, wantFilename string, wantData []byte) {
	t.Helper()
	_, params, err := mime.ParseMediaType(contentType)
	require.NoError(t, err)
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	form, err := reader.ReadForm(20 << 20)
	require.NoError(t, err)
	require.Equal(t, []string{wantPurpose}, form.Value["purpose"])
	require.Len(t, form.File["file"], 1)
	require.Equal(t, wantFilename, form.File["file"][0].Filename)
	fh, err := form.File["file"][0].Open()
	require.NoError(t, err)
	defer fh.Close()
	got, err := io.ReadAll(fh)
	require.NoError(t, err)
	require.Equal(t, wantData, got)
}
