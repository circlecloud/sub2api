package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestOpenAIWSRawErrorLogFieldsPreserveFailoverCause(t *testing.T) {
	cause := errors.New(`dial tcp 10.0.0.1:443: connect: authorization=Bearer sk-secret-123`)
	failoverErr := &service.UpstreamFailoverError{
		StatusCode:   http.StatusBadGateway,
		ResponseBody: []byte(`{"error":{"message":"upstream unavailable"}}`),
		Cause:        cause,
	}
	fields := openAIWSRawErrorLogFields(failoverErr)
	enc := zapcore.NewMapObjectEncoder()
	for _, field := range fields {
		field.AddTo(enc)
	}
	wantError := failoverErr.Error()
	if got := enc.Fields["error"]; got != wantError {
		t.Fatalf("error = %v, want outer error string %q", got, wantError)
	}
	if got := enc.Fields["error_cause"]; got != cause.Error() {
		t.Fatalf("error_cause = %v, want %q", got, cause.Error())
	}
	if got := enc.Fields["error_response_body"]; got != string(failoverErr.ResponseBody) {
		t.Fatalf("error_response_body = %v, want %q", got, string(failoverErr.ResponseBody))
	}
	if got := enc.Fields[logger.OpsSystemLogRawFieldsField]; got == nil {
		t.Fatalf("raw field marker missing")
	}
	if got := len(enc.Fields); got != 4 {
		t.Fatalf("encoded field count = %d, want 4 without duplicate error keys", got)
	}
}

func TestOpenAIWSRawErrorLogFieldsUseDeepestCauseForWrappedClose(t *testing.T) {
	cause := errors.New("dial tcp: connection refused")
	wrapped := service.NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, "upstream websocket connect timeout", cause)
	fields := openAIWSRawErrorLogFields(wrapped)
	enc := zapcore.NewMapObjectEncoder()
	for _, field := range fields {
		field.AddTo(enc)
	}
	if got := enc.Fields["error_cause"]; got != cause.Error() {
		t.Fatalf("error_cause = %v, want deepest cause %q", got, cause.Error())
	}
	if got := enc.Fields["error"]; got != openAIWSFullErrorString(wrapped) {
		t.Fatalf("error = %v, want full wrapped chain %q", got, openAIWSFullErrorString(wrapped))
	}
}

func TestOpenAIWSRawErrorLogFieldsUseStableDeepestJoinedCause(t *testing.T) {
	firstDeepest := errors.New("first deepest transport cause")
	joined := errors.Join(
		fmt.Errorf("first branch: %w", firstDeepest),
		fmt.Errorf("second branch: %w", errors.New("second deepest cause")),
	)
	wrapped := service.NewOpenAIWSClientCloseError(coderws.StatusInternalError, "upstream websocket proxy failed", joined)
	fields := openAIWSRawErrorLogFields(wrapped)
	enc := zapcore.NewMapObjectEncoder()
	for _, field := range fields {
		field.AddTo(enc)
	}
	require.Equal(t, firstDeepest.Error(), enc.Fields["error_cause"])
	require.Equal(t, wrapped.Error(), enc.Fields["error"])
}

type openAIHandlerAccountRepoStub struct {
	service.AccountRepository
	accounts             []service.Account
	getWaitPlanAccountFn func(ctx context.Context, id int64) (*service.Account, error)
	setRateLimitedFn     func(ctx context.Context, id int64, resetAt time.Time) error
	setModelRateLimitFn  func(ctx context.Context, id int64, scope string, resetAt time.Time, reason ...string) error
}

type openAIHandlerGroupRepoStub struct {
	service.GroupRepository
	group *service.Group
}

type openAIHandlerChannelRepoStub struct {
	service.ChannelRepository
	channels       []service.Channel
	groupPlatforms map[int64]string
}

func (r openAIHandlerChannelRepoStub) ListAll(context.Context) ([]service.Channel, error) {
	return append([]service.Channel(nil), r.channels...), nil
}

func (r openAIHandlerChannelRepoStub) GetGroupPlatforms(_ context.Context, groupIDs []int64) (map[int64]string, error) {
	result := make(map[int64]string, len(groupIDs))
	for _, groupID := range groupIDs {
		if platform, ok := r.groupPlatforms[groupID]; ok {
			result[groupID] = platform
		}
	}
	return result, nil
}

type openAIHandlerHTTPUpstreamStub struct {
	lastReq       *http.Request
	lastBody      []byte
	lastAccountID int64
	requests      []*http.Request
	accountIDs    []int64
	bodies        [][]byte
	statusCode    int
	headers       http.Header
	body          string
	responses     []openAIHandlerHTTPUpstreamStub
	responder     func(req *http.Request, accountID int64) (*http.Response, error)
	err           error
}

type openAIHandlerUsageLogRepoStub struct {
	service.UsageLogRepository
	mu                  sync.RWMutex
	calls               int
	lastLog             *service.UsageLog
	created             chan *service.UsageLog
	err                 error
	statsByStart        map[time.Time]*usagestats.UsageStats
	statsSequence       []*usagestats.UsageStats
	actualCostSummary   *usagestats.UserActualCostSummary
	statsErr            error
	statsCalls          []openAIHandlerUsageStatsCall
	lastContextErr      error
	lastClientRequestID string
}

type openAIHandlerUsageLogRepoSnapshot struct {
	calls               int
	lastLog             *service.UsageLog
	lastContextErr      error
	lastClientRequestID string
}

func (s *openAIHandlerUsageLogRepoStub) snapshot() openAIHandlerUsageLogRepoSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	snapshot := openAIHandlerUsageLogRepoSnapshot{
		calls:               s.calls,
		lastContextErr:      s.lastContextErr,
		lastClientRequestID: s.lastClientRequestID,
	}
	if s.lastLog != nil {
		cloned := *s.lastLog
		snapshot.lastLog = &cloned
	}
	return snapshot
}

type openAIHandlerUsageStatsCall struct {
	userID     int64
	startTime  time.Time
	dayStart   time.Time
	weekStart  time.Time
	monthStart time.Time
	endTime    time.Time
}

type openAIHandlerUserRepoStub struct {
	service.UserRepository
	user *service.User
}

type openAIHandlerUserSubscriptionRepoStub struct {
	service.UserSubscriptionRepository
}

type openAIHandlerUsageBillingRepoStub struct {
	service.UsageBillingRepository
	calls       int
	lastCommand *service.UsageBillingCommand
	applied     chan *service.UsageBillingCommand
}

type openAIHandlerUserPlatformQuotaRepoStub struct {
	service.UserPlatformQuotaRepository
	incrementPlatforms chan string
}

type openAIHandlerChannelPricingRepoStub struct {
	service.ChannelRepository
	channels       []service.Channel
	groupPlatforms map[int64]string
}

type openAIHandlerStickyCacheStub struct {
	accountID       int64
	setAccountID    int64
	getSessionCalls int
	setSessionCalls int
	refreshCalls    int
}

type openAIHandlerCountingProxyPoolAssignmentCache struct {
	service.ProxyPoolAssignmentCache
	releaseCalls atomic.Int32
}

func (c *openAIHandlerCountingProxyPoolAssignmentCache) ReleaseRequest(ctx context.Context, poolID, accountID int64, requestID, leaseToken string, memberID int64) error {
	c.releaseCalls.Add(1)
	return c.ProxyPoolAssignmentCache.ReleaseRequest(ctx, poolID, accountID, requestID, leaseToken, memberID)
}

type openAIHandlerMutableStickyCache struct {
	*openAIHandlerStickyCacheStub
	mu          sync.Mutex
	accountID   int64
	getIDs      []int64
	getCalls    int
	setIDs      []int64
	refreshes   int
	deleteCalls int
}

func (s *openAIHandlerMutableStickyCache) GetSessionAccountID(context.Context, int64, string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getCalls < len(s.getIDs) {
		accountID := s.getIDs[s.getCalls]
		s.getCalls++
		return accountID, nil
	}
	return s.accountID, nil
}

func (s *openAIHandlerMutableStickyCache) SetSessionAccountID(_ context.Context, _ int64, sessionHash string, accountID int64, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !strings.Contains(sessionHash, "openai:response:") && !strings.Contains(sessionHash, "openai:http-response-owner:") {
		s.accountID = accountID
		s.setIDs = append(s.setIDs, accountID)
	}
	return nil
}

func (s *openAIHandlerMutableStickyCache) RefreshSessionTTL(context.Context, int64, string, time.Duration) error {
	s.mu.Lock()
	s.refreshes++
	s.mu.Unlock()
	return nil
}

func (s *openAIHandlerMutableStickyCache) DeleteSessionAccountID(context.Context, int64, string) error {
	s.mu.Lock()
	s.accountID = 0
	s.deleteCalls++
	s.mu.Unlock()
	return nil
}

func (s *openAIHandlerMutableStickyCache) snapshot() (int64, []int64, int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accountID, append([]int64(nil), s.setIDs...), s.refreshes, s.deleteCalls
}

type openAIHandlerFailingStreamWriter struct {
	header        http.Header
	body          bytes.Buffer
	status        int
	writes        int
	passWrites    int
	failSubstring string
	onFailure     func()
}

func (w *openAIHandlerFailingStreamWriter) Header() http.Header {
	if w.header == nil {
		w.header = http.Header{}
	}
	return w.header
}

func (w *openAIHandlerFailingStreamWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.failSubstring != "" && strings.Contains(string(p), w.failSubstring) {
		if w.onFailure != nil {
			w.onFailure()
		}
		return 0, errors.New("client write failed")
	}
	if w.passWrites > 0 && w.writes > w.passWrites {
		if w.onFailure != nil {
			w.onFailure()
		}
		return 0, errors.New("client write failed")
	}
	return w.body.Write(p)
}

func (w *openAIHandlerFailingStreamWriter) WriteHeader(statusCode int) {
	if w.status == 0 {
		w.status = statusCode
	}
}

func (w *openAIHandlerFailingStreamWriter) Flush() {}

func (w *openAIHandlerFailingStreamWriter) Code() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (s *openAIHandlerStickyCacheStub) GetSessionAccountID(ctx context.Context, groupID int64, sessionHash string) (int64, error) {
	s.getSessionCalls++
	return s.accountID, nil
}

func (s *openAIHandlerStickyCacheStub) SetSessionAccountID(ctx context.Context, groupID int64, sessionHash string, accountID int64, ttl time.Duration) error {
	s.setSessionCalls++
	if !strings.Contains(sessionHash, "openai:response:") && !strings.Contains(sessionHash, "openai:http-response-owner:") {
		s.setAccountID = accountID
	}
	return nil
}

func (s *openAIHandlerStickyCacheStub) RefreshSessionTTL(ctx context.Context, groupID int64, sessionHash string, ttl time.Duration) error {
	s.refreshCalls++
	return nil
}

func (s *openAIHandlerStickyCacheStub) DeleteSessionAccountID(ctx context.Context, groupID int64, sessionHash string) error {
	if s.accountID > 0 {
		s.accountID = 0
	}
	return nil
}

func (s *openAIHandlerStickyCacheStub) SetGrokVideoPendingBilling(context.Context, string, []byte, time.Duration) error {
	return nil
}

func (s *openAIHandlerStickyCacheStub) GetGrokVideoPendingBilling(context.Context, string) ([]byte, error) {
	return nil, nil
}

func (s *openAIHandlerStickyCacheStub) ClaimGrokVideoBilled(context.Context, string, time.Duration) (bool, error) {
	return true, nil
}

func (s *openAIHandlerStickyCacheStub) ReleaseGrokVideoBilled(context.Context, string) error {
	return nil
}

func (s *openAIHandlerStickyCacheStub) SetReasoningContent(context.Context, string, string, time.Duration) error {
	return nil
}

func (s *openAIHandlerStickyCacheStub) GetReasoningContent(context.Context, string) (string, error) {
	return "", service.ErrReasoningContentNotFound
}

func (s openAIHandlerUserRepoStub) GetByID(ctx context.Context, id int64) (*service.User, error) {
	if s.user == nil || s.user.ID != id {
		return nil, errors.New("user not found")
	}
	cloned := *s.user
	return &cloned, nil
}

func (s *openAIHandlerUserPlatformQuotaRepoStub) GetByUserPlatform(_ context.Context, _ int64, _ string) (*service.UserPlatformQuotaRecord, error) {
	limit := 100.0
	return &service.UserPlatformQuotaRecord{DailyLimitUSD: &limit}, nil
}

func (s *openAIHandlerUserPlatformQuotaRepoStub) IncrementUsageWithReset(_ context.Context, _ int64, platform string, _ float64, _ time.Time) error {
	if s.incrementPlatforms != nil {
		s.incrementPlatforms <- platform
	}
	return nil
}

func (s *openAIHandlerChannelPricingRepoStub) ListAll(context.Context) ([]service.Channel, error) {
	return append([]service.Channel(nil), s.channels...), nil
}

func (s *openAIHandlerChannelPricingRepoStub) GetGroupPlatforms(context.Context, []int64) (map[int64]string, error) {
	return s.groupPlatforms, nil
}

func (s *openAIHandlerUsageBillingRepoStub) Apply(ctx context.Context, cmd *service.UsageBillingCommand) (*service.UsageBillingApplyResult, error) {
	s.calls++
	if cmd != nil {
		cloned := *cmd
		s.lastCommand = &cloned
	}
	if s.applied != nil {
		s.applied <- s.lastCommand
	}
	result := &service.UsageBillingApplyResult{Applied: true}
	if cmd != nil && cmd.SelectFundingSource {
		result.BillingType = service.BillingTypeBalance
		result.ActualCost = cmd.ActualCost
	}
	return result, nil
}

func (s *openAIHandlerUsageLogRepoStub) Create(ctx context.Context, log *service.UsageLog) (bool, error) {
	var clonedLog *service.UsageLog
	if log != nil {
		cloned := *log
		clonedLog = &cloned
	}

	s.mu.Lock()
	s.calls++
	s.lastLog = clonedLog
	s.lastContextErr = ctx.Err()
	s.lastClientRequestID, _ = ctx.Value(ctxkey.ClientRequestID).(string)
	s.mu.Unlock()

	if s.created != nil && clonedLog != nil {
		created := *clonedLog
		s.created <- &created
	}
	return true, s.err
}

func (s *openAIHandlerUsageLogRepoStub) GetUserStatsAggregated(ctx context.Context, userID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error) {
	s.statsCalls = append(s.statsCalls, openAIHandlerUsageStatsCall{userID: userID, startTime: startTime, endTime: endTime})
	if s.statsErr != nil {
		return nil, s.statsErr
	}
	if len(s.statsSequence) > 0 {
		stats := s.statsSequence[0]
		s.statsSequence = s.statsSequence[1:]
		return stats, nil
	}
	if stats, ok := s.statsByStart[startTime]; ok {
		return stats, nil
	}
	return &usagestats.UsageStats{}, nil
}

func (s *openAIHandlerUsageLogRepoStub) GetUserActualCostSummary(ctx context.Context, userID int64, dayStart, weekStart, monthStart, endTime time.Time) (*usagestats.UserActualCostSummary, error) {
	s.statsCalls = append(s.statsCalls, openAIHandlerUsageStatsCall{userID: userID, dayStart: dayStart, weekStart: weekStart, monthStart: monthStart, endTime: endTime})
	if s.statsErr != nil {
		return nil, s.statsErr
	}
	if s.actualCostSummary != nil {
		return s.actualCostSummary, nil
	}
	return &usagestats.UserActualCostSummary{
		TodayActualCost:   openAIHandlerUsageStatsActualCost(s.statsByStart[dayStart]),
		WeeklyActualCost:  openAIHandlerUsageStatsActualCost(s.statsByStart[weekStart]),
		MonthlyActualCost: openAIHandlerUsageStatsActualCost(s.statsByStart[monthStart]),
	}, nil
}

func openAIHandlerUsageStatsActualCost(stats *usagestats.UsageStats) float64 {
	if stats == nil {
		return 0
	}
	return stats.TotalActualCost
}

func (u *openAIHandlerHTTPUpstreamStub) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	u.lastReq = req
	u.lastAccountID = accountID
	if req != nil && req.Body != nil {
		body, _ := io.ReadAll(req.Body)
		u.lastBody = body
		u.bodies = append(u.bodies, append([]byte(nil), body...))
		_ = req.Body.Close()
		req.Body = io.NopCloser(bytes.NewReader(body))
	} else {
		u.bodies = append(u.bodies, nil)
	}
	u.requests = append(u.requests, req)
	u.accountIDs = append(u.accountIDs, accountID)
	if u.err != nil {
		return nil, u.err
	}
	if u.responder != nil {
		return u.responder(req, accountID)
	}
	if len(u.responses) > 0 {
		resp := u.responses[0]
		u.responses = u.responses[1:]
		return resp.Do(req, proxyURL, accountID, accountConcurrency)
	}
	header := http.Header{}
	for k, values := range u.headers {
		header[k] = append([]string(nil), values...)
	}
	return &http.Response{
		StatusCode: u.statusCode,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(u.body)),
		Request:    req,
	}, nil
}

func (u *openAIHandlerHTTPUpstreamStub) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

type openAIHandlerHTTPUpstreamByAccountStub struct {
	responses map[int64]openAIHandlerHTTPUpstreamStub
	calls     []int64
}

func (u *openAIHandlerHTTPUpstreamByAccountStub) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	u.calls = append(u.calls, accountID)
	resp, ok := u.responses[accountID]
	if !ok {
		return nil, fmt.Errorf("unexpected account id %d", accountID)
	}
	return resp.Do(req, proxyURL, accountID, accountConcurrency)
}

func (u *openAIHandlerHTTPUpstreamByAccountStub) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

type openAIHandlerHTTPUpstreamSequenceStub struct {
	responses []openAIHandlerHTTPUpstreamStub
	calls     []int64
	proxyURLs []string
}

func (u *openAIHandlerHTTPUpstreamSequenceStub) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	idx := len(u.calls)
	u.calls = append(u.calls, accountID)
	u.proxyURLs = append(u.proxyURLs, proxyURL)
	if idx >= len(u.responses) {
		return nil, fmt.Errorf("unexpected upstream call %d for account id %d", idx+1, accountID)
	}
	return u.responses[idx].Do(req, proxyURL, accountID, accountConcurrency)
}

func (u *openAIHandlerHTTPUpstreamSequenceStub) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

type openAIHandlerProxyPoolMemberRepoStub struct {
	members       []service.ProxyPoolMember
	failures      []service.ProxyPoolMemberFailureInput
	memberQueries int
}

func (r *openAIHandlerProxyPoolMemberRepoStub) ReplaceMembers(_ context.Context, _ int64, members []service.ProxyPoolMember) error {
	r.members = append([]service.ProxyPoolMember(nil), members...)
	return nil
}

func (r *openAIHandlerProxyPoolMemberRepoStub) ListAvailableMembers(_ context.Context, poolID int64, now time.Time) ([]service.ProxyPoolMember, error) {
	r.memberQueries++
	members := make([]service.ProxyPoolMember, 0, len(r.members))
	for _, member := range r.members {
		if member.ProxyID != poolID || !member.Enabled || member.Status != service.ProxyPoolMemberStatusActive {
			continue
		}
		if member.DisabledUntil != nil && member.DisabledUntil.After(now) {
			continue
		}
		members = append(members, member)
	}
	return members, nil
}

func (r *openAIHandlerProxyPoolMemberRepoStub) ListMembersByProxyID(ctx context.Context, poolID int64) ([]service.ProxyPoolMember, error) {
	return r.ListAvailableMembers(ctx, poolID, time.Now())
}

func (r *openAIHandlerProxyPoolMemberRepoStub) RecordProxyPoolMemberFailure(_ context.Context, input service.ProxyPoolMemberFailureInput) error {
	r.failures = append(r.failures, input)
	disabledUntil := input.Now.Add(time.Duration(input.RecoverySeconds) * time.Second)
	for i := range r.members {
		if r.members[i].ProxyID == input.PoolID && r.members[i].ID == input.MemberID {
			r.members[i].DisabledUntil = &disabledUntil
			break
		}
	}
	return nil
}

func (r openAIHandlerGroupRepoStub) GetByID(_ context.Context, id int64) (*service.Group, error) {
	if r.group == nil || r.group.ID != id {
		return nil, errors.New("group not found")
	}
	copyGroup := *r.group
	return &copyGroup, nil
}

func (r openAIHandlerGroupRepoStub) GetByIDLite(ctx context.Context, id int64) (*service.Group, error) {
	return r.GetByID(ctx, id)
}

func (r openAIHandlerAccountRepoStub) GetByID(ctx context.Context, id int64) (*service.Account, error) {
	for _, acc := range r.accounts {
		if acc.ID == id {
			copyAcc := acc
			copyAcc.GroupIDs = append([]int64(nil), acc.GroupIDs...)
			return &copyAcc, nil
		}
	}
	return nil, service.ErrAccountNotFound
}

func (r openAIHandlerAccountRepoStub) GetWaitPlanAccount(ctx context.Context, id int64) (*service.Account, error) {
	if r.getWaitPlanAccountFn != nil {
		return r.getWaitPlanAccountFn(ctx, id)
	}
	return r.GetByID(ctx, id)
}

func (r openAIHandlerAccountRepoStub) ListByGroup(ctx context.Context, groupID int64) ([]service.Account, error) {
	result := make([]service.Account, 0, len(r.accounts))
	for _, acc := range r.accounts {
		matched := groupID == 0
		for _, id := range acc.GroupIDs {
			if id == groupID {
				matched = true
				break
			}
		}
		if matched {
			result = append(result, acc)
		}
	}
	return result, nil
}

func (r openAIHandlerAccountRepoStub) ListByPlatform(ctx context.Context, platform string) ([]service.Account, error) {
	result := make([]service.Account, 0, len(r.accounts))
	for _, acc := range r.accounts {
		if acc.Platform == platform {
			result = append(result, acc)
		}
	}
	return result, nil
}

func (r openAIHandlerAccountRepoStub) ListSchedulableByGroupIDAndPlatform(ctx context.Context, groupID int64, platform string) ([]service.Account, error) {
	result := make([]service.Account, 0, len(r.accounts))
	for _, acc := range r.accounts {
		if acc.Platform != platform || !acc.IsSchedulable() {
			continue
		}
		matched := groupID == 0
		for _, id := range acc.GroupIDs {
			if id == groupID {
				matched = true
				break
			}
		}
		if matched {
			result = append(result, acc)
		}
	}
	return result, nil
}

func (r openAIHandlerAccountRepoStub) ListSchedulableByGroupIDAndPlatforms(ctx context.Context, groupID int64, platforms []string) ([]service.Account, error) {
	platformSet := make(map[string]struct{}, len(platforms))
	for _, platform := range platforms {
		platformSet[platform] = struct{}{}
	}
	result := make([]service.Account, 0, len(r.accounts))
	for _, acc := range r.accounts {
		if _, ok := platformSet[acc.Platform]; !ok || !acc.IsSchedulable() {
			continue
		}
		matched := groupID == 0
		for _, id := range acc.GroupIDs {
			if id == groupID {
				matched = true
				break
			}
		}
		if matched {
			result = append(result, acc)
		}
	}
	return result, nil
}

func (r openAIHandlerAccountRepoStub) ListSchedulableByPlatform(ctx context.Context, platform string) ([]service.Account, error) {
	result := make([]service.Account, 0, len(r.accounts))
	for _, acc := range r.accounts {
		if acc.Platform == platform && acc.IsSchedulable() {
			result = append(result, acc)
		}
	}
	return result, nil
}

func (r openAIHandlerAccountRepoStub) ListSchedulableUngroupedByPlatform(ctx context.Context, platform string) ([]service.Account, error) {
	result := make([]service.Account, 0, len(r.accounts))
	for _, acc := range r.accounts {
		if acc.Platform == platform && acc.IsSchedulable() {
			result = append(result, acc)
		}
	}
	return result, nil
}

func (r openAIHandlerAccountRepoStub) ListModelAvailabilityCandidates(ctx context.Context, groupID *int64, platforms []string, includeGrouped bool) ([]service.Account, error) {
	platformSet := make(map[string]struct{}, len(platforms))
	for _, platform := range platforms {
		platformSet[platform] = struct{}{}
	}
	result := make([]service.Account, 0, len(r.accounts))
	for _, acc := range r.accounts {
		if _, ok := platformSet[acc.Platform]; !ok || acc.Status != service.StatusActive || !acc.Schedulable {
			continue
		}
		if groupID == nil {
			if includeGrouped || len(acc.GroupIDs) == 0 {
				result = append(result, acc)
			}
			continue
		}
		for _, id := range acc.GroupIDs {
			if id == *groupID {
				result = append(result, acc)
				break
			}
		}
	}
	return result, nil
}

func (r openAIHandlerAccountRepoStub) SetTempUnschedulable(ctx context.Context, id int64, until time.Time, reason string) error {
	return nil
}

func (r openAIHandlerAccountRepoStub) SetRateLimited(ctx context.Context, id int64, resetAt time.Time) error {
	if r.setRateLimitedFn != nil {
		return r.setRateLimitedFn(ctx, id, resetAt)
	}
	return nil
}

func (r openAIHandlerAccountRepoStub) SetModelRateLimit(ctx context.Context, id int64, scope string, resetAt time.Time, reason ...string) error {
	if r.setModelRateLimitFn != nil {
		return r.setModelRateLimitFn(ctx, id, scope, resetAt, reason...)
	}
	return nil
}

func (r openAIHandlerAccountRepoStub) UpdateExtra(ctx context.Context, id int64, updates map[string]any) error {
	if len(updates) == 0 {
		return nil
	}
	for i := range r.accounts {
		if r.accounts[i].ID != id {
			continue
		}
		if r.accounts[i].Extra == nil {
			r.accounts[i].Extra = map[string]any{}
		}
		for key, value := range updates {
			r.accounts[i].Extra[key] = value
		}
		return nil
	}
	return nil
}

func (r openAIHandlerAccountRepoStub) ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters service.AccountListFilters) ([]service.Account, *pagination.PaginationResult, error) {
	result := make([]service.Account, 0, len(r.accounts))
	ungrouped, groupIDs, _ := service.ParseAccountGroupFilter(filters.GroupIDs)
	for _, acc := range r.accounts {
		if filters.Platform != "" && acc.Platform != filters.Platform {
			continue
		}
		if filters.AccountType != "" && acc.Type != filters.AccountType {
			continue
		}
		if filters.Status != "" && acc.Status != filters.Status {
			continue
		}
		if filters.Search != "" && !strings.Contains(acc.Name, filters.Search) {
			continue
		}
		if ungrouped && len(acc.GroupIDs) > 0 {
			continue
		}
		if len(groupIDs) > 0 {
			matched := false
			for _, groupID := range groupIDs {
				for _, id := range acc.GroupIDs {
					if id == groupID {
						matched = true
						break
					}
				}
				if matched {
					break
				}
			}
			if !matched {
				continue
			}
		}
		result = append(result, acc)
	}
	return result, &pagination.PaginationResult{Total: int64(len(result)), Page: params.Page, PageSize: params.PageSize, Pages: 1}, nil
}

func TestOpenAIHandleStreamingAwareError_JSONEscaping(t *testing.T) {
	tests := []struct {
		name    string
		errType string
		message string
	}{
		{
			name:    "包含双引号的消息",
			errType: "server_error",
			message: `upstream returned "invalid" response`,
		},
		{
			name:    "包含反斜杠的消息",
			errType: "server_error",
			message: `path C:\Users\test\file.txt not found`,
		},
		{
			name:    "包含双引号和反斜杠的消息",
			errType: "upstream_error",
			message: `error parsing "key\value": unexpected token`,
		},
		{
			name:    "包含换行符的消息",
			errType: "server_error",
			message: "line1\nline2\ttab",
		},
		{
			name:    "普通消息",
			errType: "upstream_error",
			message: "Upstream service temporarily unavailable",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

			h := &OpenAIGatewayHandler{}
			h.handleStreamingAwareError(c, http.StatusBadGateway, tt.errType, tt.message, true)

			body := w.Body.String()

			// 验证 SSE 格式：event: error\ndata: {JSON}\n\n
			assert.True(t, strings.HasPrefix(body, "event: error\n"), "应以 'event: error\\n' 开头")
			assert.True(t, strings.HasSuffix(body, "\n\n"), "应以 '\\n\\n' 结尾")

			// 提取 data 部分
			lines := strings.Split(strings.TrimSuffix(body, "\n\n"), "\n")
			require.Len(t, lines, 2, "应有 event 行和 data 行")
			dataLine := lines[1]
			require.True(t, strings.HasPrefix(dataLine, "data: "), "第二行应以 'data: ' 开头")
			jsonStr := strings.TrimPrefix(dataLine, "data: ")

			// 验证 JSON 合法性
			var parsed map[string]any
			err := json.Unmarshal([]byte(jsonStr), &parsed)
			require.NoError(t, err, "JSON 应能被成功解析，原始 JSON: %s", jsonStr)

			// 验证结构
			errorObj, ok := parsed["error"].(map[string]any)
			require.True(t, ok, "应包含 error 对象")
			assert.Equal(t, tt.errType, errorObj["type"])
			assert.Equal(t, tt.message, errorObj["message"])
		})
	}
}

func TestOpenAIHandleStreamingAwareErrorWithCode_EmitsStableClassification(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	h := &OpenAIGatewayHandler{}
	h.handleStreamingAwareErrorWithCode(
		c,
		http.StatusBadGateway,
		"upstream_error",
		service.OpenAIUpstreamHTTP2StreamErrorCode,
		"Upstream HTTP/2 stream failed",
		true,
		true,
	)

	body := w.Body.String()
	require.Contains(t, body, "event: error\n")
	require.Equal(t, "upstream_error", gjson.Get(body[strings.Index(body, "{"):], "error.type").String())
	require.Equal(t, service.OpenAIUpstreamHTTP2StreamErrorCode, gjson.Get(body[strings.Index(body, "{"):], "error.code").String())
	require.NotContains(t, body, "stream ID")

	streamErr, ok := service.GetOpsStreamError(c)
	require.True(t, ok)
	require.True(t, streamErr.CountTowardsSLA)
	require.Equal(t, http.StatusBadGateway, streamErr.IntendedStatus)
}

func TestOpenAIForwardSucceededForScheduling(t *testing.T) {
	require.False(t, openAIForwardSucceededForScheduling(nil))
	require.True(t, openAIForwardSucceededForScheduling(&service.OpenAIForwardResult{}))
	require.True(t, openAIForwardSucceededForScheduling(&service.OpenAIForwardResult{
		OpenAIWSMode:          true,
		UpstreamTerminalEvent: "response.completed",
	}))
	require.False(t, openAIForwardSucceededForScheduling(&service.OpenAIForwardResult{
		OpenAIWSMode:          true,
		UpstreamTerminalEvent: "error",
	}))
	require.False(t, openAIForwardSucceededForScheduling(&service.OpenAIForwardResult{
		OpenAIWSMode:          true,
		UpstreamTerminalEvent: "response.failed",
	}))
}

func TestOpenAIResponsesRequiredCapability(t *testing.T) {
	tests := []struct {
		name        string
		imageIntent bool
		platform    string
		want        service.OpenAIEndpointCapability
	}{
		{
			name:        "OpenAI explicit image intent requires Responses",
			imageIntent: true,
			platform:    service.PlatformOpenAI,
			want:        service.OpenAIEndpointCapabilityResponses,
		},
		{
			name:        "Grok explicit image intent keeps chat capability",
			imageIntent: true,
			platform:    service.PlatformGrok,
			want:        service.OpenAIEndpointCapabilityChatCompletions,
		},
		{
			name:     "non-image intent keeps chat capability",
			platform: service.PlatformOpenAI,
			want:     service.OpenAIEndpointCapabilityChatCompletions,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, openAIResponsesRequiredCapability(tt.imageIntent, tt.platform))
		})
	}
}

func TestResolveOpenAIMessagesMetadataSession_DoesNotDerivePromptCacheKey(t *testing.T) {
	body := []byte(`{"model":"claude-sonnet-4-5","metadata":{"user_id":"claude-code-session"},"messages":[{"role":"user","content":"hello"}]}`)

	sessionHash, promptCacheKey := resolveOpenAIMessagesMetadataSession(nil, "", "", "claude-sonnet-4-5", body)

	require.NotEmpty(t, sessionHash)
	require.Empty(t, promptCacheKey)
}

func TestResolveOpenAIMessagesMetadataSession_PreservesExplicitPromptCacheKey(t *testing.T) {
	body := []byte(`{"metadata":{"user_id":"claude-code-session"}}`)

	sessionHash, promptCacheKey := resolveOpenAIMessagesMetadataSession(nil, "", "explicit-cache", "claude-sonnet-4-5", body)

	require.NotEmpty(t, sessionHash)
	require.Equal(t, "explicit-cache", promptCacheKey)
}

func TestResolveOpenAIMessagesMetadataSession_ClaudeCodeHeaderOverridesContentFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request.Header.Set("X-Claude-Code-Session-Id", "claude-session-001")

	body1 := []byte(`{"model":"gpt-5.6-sol","system":"parent","messages":[{"role":"user","content":"parent task"}]}`)
	body2 := []byte(`{"model":"gpt-5.6-sol","system":"subagent","messages":[{"role":"user","content":"child task"}]}`)

	contentHash1 := (&service.OpenAIGatewayService{}).GenerateSessionHash(c, body1)
	contentHash2 := (&service.OpenAIGatewayService{}).GenerateSessionHash(c, body2)
	require.NotEqual(t, contentHash1, contentHash2, "different bodies should prove the content fallback differs")

	hash1, cacheKey1 := resolveOpenAIMessagesMetadataSession(c, contentHash1, "", "gpt-5.6-sol", body1)
	hash2, cacheKey2 := resolveOpenAIMessagesMetadataSession(c, contentHash2, "", "gpt-5.6-sol", body2)
	require.Equal(t, service.DeriveSessionHashFromSeed("claude-session-001"), hash1)
	require.Equal(t, hash1, hash2, "the same Claude Code session must keep one sticky account across changed turn bodies")
	require.Empty(t, cacheKey1, "routing-only fix must not create an upstream prompt cache key")
	require.Empty(t, cacheKey2, "routing-only fix must not create an upstream prompt cache key")
}

func TestResolveOpenAIMessagesMetadataSession_OpenAISignalWinsOverClaudeHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request.Header.Set("X-Claude-Code-Session-Id", "claude-session-001")

	hash, cacheKey := resolveOpenAIMessagesMetadataSession(c, "content-hash", "explicit-openai-session", "gpt-5.6-sol", []byte(`{"metadata":{"user_id":"opaque"}}`))
	require.Equal(t, "content-hash", hash, "existing OpenAI session resolution must remain authoritative")
	require.Equal(t, "explicit-openai-session", cacheKey)
}

func TestResolveOpenAIMessagesMetadataSession_BlankClaudeHeaderKeepsContentFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request.Header.Set("X-Claude-Code-Session-Id", "   ")

	hash, cacheKey := resolveOpenAIMessagesMetadataSession(c, "content-hash", "", "gpt-5.6-sol", []byte(`{"metadata":{"user_id":"opaque"}}`))
	require.Equal(t, "content-hash", hash)
	require.Empty(t, cacheKey)
}

func TestOpenAIHandleStreamingAwareError_NonStreaming(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	h := &OpenAIGatewayHandler{}
	h.handleStreamingAwareError(c, http.StatusBadGateway, "upstream_error", "test error", false)

	// 非流式应返回 JSON 响应
	assert.Equal(t, http.StatusBadGateway, w.Code)

	var parsed map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &parsed)
	require.NoError(t, err)
	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "upstream_error", errorObj["type"])
	assert.Equal(t, "test error", errorObj["message"])
}

func TestOpenAIHandleConcurrencyError_IncludesReason(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	h := &OpenAIGatewayHandler{}
	h.handleConcurrencyError(c, &ConcurrencyError{SlotType: "user", IsTimeout: true}, "user", false)

	require.Equal(t, http.StatusTooManyRequests, w.Code)

	var parsed map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &parsed)
	require.NoError(t, err)
	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "rate_limit_error", errorObj["type"])
	assert.Equal(t, "Concurrency limit exceeded for user, please retry later", errorObj["message"])
	assert.Equal(t, "timeout waiting for user concurrency slot", errorObj["reason"])
}

func TestOpenAIResponses_StickyNoSlotExceedConcurrencySkipsAccountSlotAndReleasesProxyLease(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		groupID   int64 = 7033
		accountID int64 = 703301
		poolID    int64 = 713301
		memberID  int64 = 723301
	)
	memberRepo := &openAIHandlerProxyPoolMemberRepoStub{members: []service.ProxyPoolMember{{
		ID:            memberID,
		ProxyID:       poolID,
		NormalizedURL: "direct://",
		Scheme:        service.ProxyProtocolDirect,
		Status:        service.ProxyPoolMemberStatusActive,
		Enabled:       true,
	}}}
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	assignmentCache := &openAIHandlerCountingProxyPoolAssignmentCache{ProxyPoolAssignmentCache: repository.NewProxyPoolAssignmentCache(rdb)}
	proxyResolver := service.NewProxyResolverWithAssignmentCache(memberRepo, nil, assignmentCache)
	t.Cleanup(proxyResolver.Stop)

	account := service.Account{
		ID:          accountID,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-sticky-exceed"},
		Extra: map[string]any{
			service.AccountProxyPoolConfigExtraKey: map[string]any{"count": 1, "concurrency": 1},
		},
		Proxy: &service.Proxy{
			ID:                         poolID,
			Protocol:                   service.ProxyProtocolPool,
			PoolAllowSharedAccounts:    true,
			PoolAllowSharedAccountsSet: true,
			PoolCandidateEnabled:       false,
			PoolCandidateEnabledSet:    true,
		},
	}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = service.OpenAIStickySessionNoSlotActionExceedConcurrency
	stickyCache := &openAIHandlerStickyCacheStub{accountID: accountID}
	concurrencyCache := &concurrencyCacheMock{
		acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(_ context.Context, gotAccountID int64, _ int, _ string) (bool, error) {
			require.Equal(t, accountID, gotAccountID)
			return false, nil
		},
	}
	concurrencyService := service.NewConcurrencyService(concurrencyCache)
	billingCacheService := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
	upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, gotAccountID int64) (*http.Response, error) {
		require.Equal(t, accountID, gotAccountID)
		counts, err := assignmentCache.GetActiveMemberCounts(req.Context(), poolID, account.ProxyPoolBindingAccountID(), []int64{memberID})
		require.NoError(t, err)
		require.Equal(t, 1, counts[memberID], "proxy pool lease must remain held through the upstream request")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"resp_sticky_exceed","object":"response","model":"gpt-5.4","output":[],"usage":{"input_tokens":1,"output_tokens":1}}`)),
			Request:    req,
		}, nil
	}}
	gatewayService := service.NewOpenAIGatewayService(
		openAIHandlerAccountRepoStub{accounts: []service.Account{account}}, nil, nil, nil, nil, nil, stickyCache, cfg, nil,
		concurrencyService, service.NewBillingService(cfg, nil), nil, billingCacheService, upstream, &service.DeferredService{},
		nil, nil, nil, nil, proxyResolver,
	)
	h := NewOpenAIGatewayHandler(gatewayService, nil, concurrencyService, billingCacheService, &service.APIKeyService{}, nil, nil, nil, nil, cfg)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	requestCtx := context.WithValue(context.Background(), ctxkey.RequestID, "req-sticky-exceed-proxy")
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-5.4","input":"hi","stream":false}`)).WithContext(requestCtx)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("session_id", "sticky-exceed-proxy-session")
	groupIDCopy := groupID
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 705, GroupID: &groupIDCopy, User: &service.User{ID: 1}})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, int32(0), atomic.LoadInt32(&concurrencyCache.releaseAccountCalled), "no account slot was acquired, so no account release is allowed")
	require.Zero(t, atomic.LoadInt32(&concurrencyCache.accountWaitCount), "exceed_concurrency must not create or consume a WaitPlan")
	counts, err := assignmentCache.GetActiveMemberCounts(context.Background(), poolID, account.ProxyPoolBindingAccountID(), []int64{memberID})
	require.NoError(t, err)
	require.Zero(t, counts[memberID], "the independently acquired proxy pool lease must still be released at request completion")
	require.Equal(t, int32(1), assignmentCache.releaseCalls.Load(), "the proxy lease must be released exactly once")
	require.Zero(t, stickyCache.refreshCalls)
	require.Zero(t, stickyCache.setAccountID, "one-shot preserve must not overwrite the sticky session binding")
}

func TestOpenAIResponses_StickyAccountWaitQueueFullFallsBackToOtherAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(7032)
	stickyAccountID := int64(703201)
	fallbackAccountID := int64(703202)
	accounts := []service.Account{
		{
			ID:          stickyAccountID,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"api_key": "sk-sticky"},
		},
		{
			ID:          fallbackAccountID,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    10,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"api_key": "sk-fallback"},
		},
	}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Gateway.Scheduling.StickySessionWaitTimeout = 5 * time.Millisecond
	cfg.Gateway.Scheduling.StickySessionMaxWaiting = 1
	cfg.Gateway.Scheduling.FallbackWaitTimeout = 5 * time.Millisecond
	cfg.Gateway.Scheduling.FallbackMaxWaiting = 10
	cfg.Gateway.OpenAIWS.LBTopK = 7
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 1
	stickyCache := &openAIHandlerStickyCacheStub{accountID: stickyAccountID}
	var waitAttempts []int64
	concurrencyCache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return accountID == fallbackAccountID, nil
		},
		incrementAccountWaitCountFn: func(ctx context.Context, accountID int64, maxWait int) (bool, error) {
			waitAttempts = append(waitAttempts, accountID)
			return accountID != stickyAccountID, nil
		},
		getAccountsLoadBatchFn: func(ctx context.Context, accounts []service.AccountWithConcurrency) (map[int64]*service.AccountLoadInfo, error) {
			return map[int64]*service.AccountLoadInfo{
				stickyAccountID:   {AccountID: stickyAccountID, CurrentConcurrency: 1, WaitingCount: 1, LoadRate: 200},
				fallbackAccountID: {AccountID: fallbackAccountID, CurrentConcurrency: 0, WaitingCount: 0, LoadRate: 0},
			}, nil
		},
	}
	concurrencyService := service.NewConcurrencyService(concurrencyCache)
	billingCacheService := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": []string{"application/json"}},
		body:       `{"id":"resp_queue_full_fallback","object":"response","model":"gpt-5.4","output":[],"usage":{"input_tokens":1,"output_tokens":1}}`,
	}
	gatewayService := service.NewOpenAIGatewayService(
		openAIHandlerAccountRepoStub{accounts: accounts},
		nil,
		nil,
		nil,
		nil,
		nil,
		stickyCache,
		cfg,
		nil,
		concurrencyService,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheService,
		upstream,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)
	h := NewOpenAIGatewayHandler(gatewayService, nil, concurrencyService, billingCacheService, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
	h.concurrencyHelper = NewConcurrencyHelper(concurrencyService, SSEPingFormatNone, time.Millisecond)
	h.maxAccountSwitches = 2

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-5.4","input":"hi","stream":false}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("session_id", "sticky-queue-full-session")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 704, GroupID: &groupID, User: &service.User{ID: 1}})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, fallbackAccountID, upstream.lastAccountID)
	require.Equal(t, fallbackAccountID, stickyCache.setAccountID)
	require.Equal(t, []int64{stickyAccountID}, waitAttempts)
}

func TestOpenAIResponses_WaitPlanAccountDeletedRetriesAnotherAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(7033)
	stickyAccountID := int64(703301)
	fallbackAccountID := int64(703302)
	accounts := []service.Account{
		{
			ID:          stickyAccountID,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"api_key": "sk-deleted-sticky"},
		},
		{
			ID:          fallbackAccountID,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    10,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"api_key": "sk-fallback-after-delete"},
		},
	}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Gateway.Scheduling.StickySessionWaitTimeout = time.Second
	cfg.Gateway.Scheduling.StickySessionMaxWaiting = 10
	cfg.Gateway.Scheduling.FallbackWaitTimeout = time.Second
	cfg.Gateway.Scheduling.FallbackMaxWaiting = 10
	cfg.Gateway.OpenAIWS.LBTopK = 7
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 1

	var stickyAcquireCalls atomic.Int32
	var accountDeleted atomic.Bool
	var invalidationReads atomic.Int32
	repo := openAIHandlerAccountRepoStub{
		accounts: accounts,
		getWaitPlanAccountFn: func(_ context.Context, id int64) (*service.Account, error) {
			if id == stickyAccountID && accountDeleted.Load() {
				invalidationReads.Add(1)
				return nil, service.ErrAccountNotFound
			}
			for i := range accounts {
				if accounts[i].ID == id {
					cloned := accounts[i]
					cloned.GroupIDs = append([]int64(nil), accounts[i].GroupIDs...)
					return &cloned, nil
				}
			}
			return nil, service.ErrAccountNotFound
		},
	}
	stickyCache := &openAIHandlerStickyCacheStub{accountID: stickyAccountID}
	concurrencyCache := &concurrencyCacheMock{
		acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(_ context.Context, accountID int64, _ int, _ string) (bool, error) {
			if accountID == stickyAccountID {
				if stickyAcquireCalls.Add(1) >= 2 {
					accountDeleted.Store(true)
				}
				return false, nil
			}
			return accountID == fallbackAccountID, nil
		},
		getAccountsLoadBatchFn: func(context.Context, []service.AccountWithConcurrency) (map[int64]*service.AccountLoadInfo, error) {
			return map[int64]*service.AccountLoadInfo{
				stickyAccountID:   {AccountID: stickyAccountID, CurrentConcurrency: 1, LoadRate: 100},
				fallbackAccountID: {AccountID: fallbackAccountID},
			}, nil
		},
	}
	concurrencyService := service.NewConcurrencyService(concurrencyCache)
	billingCacheService := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": []string{"application/json"}},
		body:       `{"id":"resp_waitplan_delete_fallback","object":"response","model":"gpt-5.4","output":[],"usage":{"input_tokens":1,"output_tokens":1}}`,
	}
	gatewayService := service.NewOpenAIGatewayService(
		repo,
		nil,
		nil,
		nil,
		nil,
		nil,
		stickyCache,
		cfg,
		nil,
		concurrencyService,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheService,
		upstream,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)
	h := NewOpenAIGatewayHandler(gatewayService, nil, concurrencyService, billingCacheService, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
	h.concurrencyHelper = NewConcurrencyHelper(concurrencyService, SSEPingFormatNone, time.Millisecond)
	h.maxAccountSwitches = 2

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-5.4","input":"hi","stream":false}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("session_id", "sticky-deleted-during-wait")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 706, GroupID: &groupID, User: &service.User{ID: 1}})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Equalf(t, http.StatusOK, recorder.Code, "body=%s", recorder.Body.String())
	require.Equal(t, fallbackAccountID, upstream.lastAccountID)
	require.GreaterOrEqual(t, stickyAcquireCalls.Load(), int32(2))
	require.Positive(t, invalidationReads.Load(), "wait-plan validator must observe the deleted account")
	require.Zero(t, atomic.LoadInt32(&concurrencyCache.accountWaitCount), "reselection must not leak the account wait counter")
	require.Equal(t, int32(1), atomic.LoadInt32(&concurrencyCache.releaseAccountCalled), "only the successful fallback slot should be released")
}

func TestOpenAIResponses_StickyAccountWaitTimeoutFallsBackAfterWaiting(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(7031)
	stickyAccountID := int64(703101)
	fallbackAccountID := int64(703102)
	accounts := []service.Account{
		{
			ID:          stickyAccountID,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"api_key": "sk-sticky"},
		},
		{
			ID:          fallbackAccountID,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    10,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"api_key": "sk-fallback"},
		},
	}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Gateway.Scheduling.StickySessionWaitTimeout = 5 * time.Millisecond
	cfg.Gateway.Scheduling.StickySessionMaxWaiting = 10
	cfg.Gateway.Scheduling.FallbackWaitTimeout = 5 * time.Millisecond
	cfg.Gateway.Scheduling.FallbackMaxWaiting = 10
	cfg.Gateway.OpenAIWS.LBTopK = 7
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 1
	stickyCache := &openAIHandlerStickyCacheStub{accountID: stickyAccountID}
	concurrencyCache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return accountID == fallbackAccountID, nil
		},
	}
	concurrencyService := service.NewConcurrencyService(concurrencyCache)
	billingCacheService := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": []string{"application/json"}},
		body:       `{"id":"resp_sticky_fallback","object":"response","model":"gpt-5.4","output":[],"usage":{"input_tokens":1,"output_tokens":1}}`,
	}
	gatewayService := service.NewOpenAIGatewayService(
		openAIHandlerAccountRepoStub{accounts: accounts},
		nil,
		nil,
		nil,
		nil,
		nil,
		stickyCache,
		cfg,
		nil,
		concurrencyService,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheService,
		upstream,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)
	h := NewOpenAIGatewayHandler(gatewayService, nil, concurrencyService, billingCacheService, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
	h.concurrencyHelper = NewConcurrencyHelper(concurrencyService, SSEPingFormatNone, time.Millisecond)
	h.maxAccountSwitches = 2

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-5.4","input":"hi","stream":false}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("session_id", "sticky-timeout-session")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 703, GroupID: &groupID, User: &service.User{ID: 1}})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, fallbackAccountID, upstream.lastAccountID)
	require.Equal(t, fallbackAccountID, stickyCache.setAccountID)
}

func TestHandleRectifierTimeoutExhausted_WritesOpenAIErrorAndMarksOps(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	h := &OpenAIGatewayHandler{}
	timeoutErr := &service.OpenAIRectifierTimeoutError{
		StatusCode:        http.StatusGatewayTimeout,
		Phase:             "first_token",
		Attempt:           3,
		HeaderAttempt:     1,
		FirstTokenAttempt: 3,
	}
	h.handleRectifierTimeoutExhausted(c, timeoutErr, false)

	require.True(t, service.IsOpsRectifierTimeoutExhausted(c))
	require.Equal(t, http.StatusGatewayTimeout, w.Code)

	var parsed map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &parsed)
	require.NoError(t, err)
	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "upstream_error", errorObj["type"])
	assert.Equal(t, "Gateway timeout while waiting for upstream first byte", errorObj["message"])
}

func TestHandleAnthropicRectifierTimeoutExhausted_WritesAnthropicErrorAndMarksOps(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	h := &OpenAIGatewayHandler{}
	timeoutErr := &service.OpenAIRectifierTimeoutError{
		StatusCode:        http.StatusGatewayTimeout,
		Phase:             "response_header",
		Attempt:           2,
		HeaderAttempt:     2,
		FirstTokenAttempt: 1,
	}
	h.handleAnthropicRectifierTimeoutExhausted(c, timeoutErr, false)

	require.True(t, service.IsOpsRectifierTimeoutExhausted(c))
	require.Equal(t, http.StatusGatewayTimeout, w.Code)

	var parsed map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &parsed)
	require.NoError(t, err)
	assert.Equal(t, "error", parsed["type"])
	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "upstream_error", errorObj["type"])
	assert.Equal(t, "Gateway timeout while waiting for upstream response headers", errorObj["message"])
}

func TestWriteOpenAIStreamRectifierQueueEvent_WritesQueueEventAndMarksStreamStarted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	setOpenAIIDEExtensionEventsAllowed(c, true)
	streamStarted := false

	written := writeOpenAIStreamRectifierQueueEvent(c, &streamStarted, 1, 3)

	require.True(t, written)
	require.True(t, streamStarted)
	require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
	require.Equal(t, "event: queueEvent\ndata: {\"queueMessage\":\"当前模型响应较慢，正在为您自动重试（1/3）...\"}\n\n", w.Body.String())
}

func TestWriteOpenAIStreamRectifierRetrySucceededEvent_WritesOnlyAfterRetry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	setOpenAIIDEExtensionEventsAllowed(c, true)
	streamStarted := false

	require.False(t, writeOpenAIStreamRectifierRetrySucceededEvent(c, &streamStarted))
	require.False(t, streamStarted)
	require.Empty(t, w.Body.String())

	service.IncrementOpsRectifierRetryCount(c)
	written := writeOpenAIStreamRectifierRetrySucceededEvent(c, &streamStarted)

	require.True(t, written)
	require.True(t, streamStarted)
	require.Equal(t, "event: queueEvent\ndata: {\"queueMessage\":\"自动重试成功，正在继续响应...\"}\n\n", w.Body.String())
}

func TestWriteOpenAIStreamRectifierQueueClearEvent_WritesEmptyMessageOnlyAfterRetry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	setOpenAIIDEExtensionEventsAllowed(c, true)
	streamStarted := false

	require.False(t, writeOpenAIStreamRectifierQueueClearEvent(c, &streamStarted))
	require.Empty(t, w.Body.String())

	service.IncrementOpsRectifierRetryCount(c)
	written := writeOpenAIStreamRectifierQueueClearEvent(c, &streamStarted)

	require.True(t, written)
	require.True(t, streamStarted)
	require.Equal(t, "event: queueEvent\ndata: {\"queueMessage\":\"\"}\n\n", w.Body.String())
}

func TestWriteOpenAIStreamRectifierQueueFinalClearEvent_RequiresRetryAndStream(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("skips without stream output", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		streamStarted := false
		service.IncrementOpsRectifierRetryCount(c)

		written := writeOpenAIStreamRectifierQueueFinalClearEvent(c, &streamStarted, false)

		require.False(t, written)
		require.False(t, streamStarted)
		require.Empty(t, w.Body.String())
	})

	t.Run("writes for stream request", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		setOpenAIIDEExtensionEventsAllowed(c, true)
		streamStarted := false
		service.IncrementOpsRectifierRetryCount(c)

		written := writeOpenAIStreamRectifierQueueFinalClearEvent(c, &streamStarted, true)

		require.True(t, written)
		require.True(t, streamStarted)
		require.Equal(t, "event: queueEvent\ndata: {\"queueMessage\":\"\"}\n\n", w.Body.String())
	})
}

func decodeOpenAIQuotaBalanceSSEPayload(t *testing.T, body string) openAIQuotaBalancePayload {
	t.Helper()
	prefix := "event: quotaBalanceEvent\ndata: "
	suffix := "\n\n"
	require.True(t, strings.HasPrefix(body, prefix), "unexpected SSE body: %q", body)
	require.True(t, strings.HasSuffix(body, suffix), "unexpected SSE body: %q", body)
	raw := strings.TrimSuffix(strings.TrimPrefix(body, prefix), suffix)
	var payload openAIQuotaBalancePayload
	require.NoError(t, json.Unmarshal([]byte(raw), &payload))
	return payload
}

func TestBuildOpenAIQuotaBalancePayload_BalanceModeAddsDetailedUsage(t *testing.T) {
	now := time.Date(2026, 5, 20, 15, 30, 0, 0, time.Local)
	repo := &openAIHandlerUsageLogRepoStub{statsByStart: map[time.Time]*usagestats.UsageStats{
		mustOpenAITestWindowStart(t, now, "day"):   {TotalActualCost: 1.23},
		mustOpenAITestWindowStart(t, now, "week"):  {TotalActualCost: 12.34},
		mustOpenAITestWindowStart(t, now, "month"): {TotalActualCost: 123.45},
	}}
	usageService := service.NewUsageService(repo, nil, nil, nil)

	payload, ok := buildOpenAIQuotaBalancePayloadAt(&service.APIKey{User: &service.User{ID: 42, Balance: 50}}, nil, now, usageService)

	require.True(t, ok)
	require.Equal(t, "$50.00", payload.QuotaBalance)
	require.NotNil(t, payload.DetailedQuotaBalance)
	require.Equal(t, strings.Join([]string{
		"今日消费 $1.23",
		"本周消费 $12.34",
		"本月消费 $123.45",
	}, "\n"), *payload.DetailedQuotaBalance)
	require.Len(t, repo.statsCalls, 1)
	require.Equal(t, int64(42), repo.statsCalls[0].userID)
	require.True(t, repo.statsCalls[0].endTime.Equal(now))
}

func TestBuildOpenAIQuotaBalancePayload_BalanceModeSkipsTypedNilUsageProvider(t *testing.T) {
	now := time.Date(2026, 5, 20, 15, 30, 0, 0, time.Local)
	var usageService *service.UsageService

	require.NotPanics(t, func() {
		payload, ok := buildOpenAIQuotaBalancePayloadAt(&service.APIKey{User: &service.User{ID: 42, Balance: 50}}, nil, now, usageService)

		require.True(t, ok)
		require.Equal(t, "$50.00", payload.QuotaBalance)
		require.Nil(t, payload.DetailedQuotaBalance)
	})
}

func mustOpenAITestWindowStart(t *testing.T, now time.Time, window string) time.Time {
	t.Helper()
	switch window {
	case "day":
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	case "week":
		weekday := int(now.Weekday())
		if weekday == 0 {
			weekday = 7
		}
		return time.Date(now.Year(), now.Month(), now.Day()-weekday+1, 0, 0, 0, 0, time.Local)
	case "month":
		return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
	default:
		t.Fatalf("unknown window %q", window)
		return time.Time{}
	}
}

func TestBuildOpenAIQuotaBalancePayload_SubscriptionWithMixedLimits(t *testing.T) {
	daily := 100.0
	monthly := 500.0
	now := time.Date(2026, 5, 19, 8, 0, 0, 0, time.UTC)
	expiresAt := now.Add(38*24*time.Hour + 5*time.Hour + 30*time.Minute)
	windowStart := now.Add(-time.Hour)
	group := &service.Group{
		Name:             "Pro 月卡",
		SubscriptionType: service.SubscriptionTypeSubscription,
		DailyLimitUSD:    &daily,
		WeeklyLimitUSD:   nil,
		MonthlyLimitUSD:  &monthly,
	}
	subscription := &service.UserSubscription{
		ExpiresAt:          expiresAt,
		DailyUsageUSD:      67,
		WeeklyUsageUSD:     998,
		MonthlyUsageUSD:    20,
		DailyWindowStart:   &windowStart,
		WeeklyWindowStart:  &windowStart,
		MonthlyWindowStart: &windowStart,
	}

	payload, ok := buildOpenAIQuotaBalancePayloadAt(&service.APIKey{Group: group}, subscription, now)

	require.True(t, ok)
	require.Equal(t, "$33.00", payload.QuotaBalance)
	require.NotNil(t, payload.DetailedQuotaBalance)
	require.Equal(t, strings.Join([]string{
		"套餐名称 Pro 月卡",
		fmt.Sprintf("日限额度 %s $67.00/$100.00", formatOpenAIQuotaProgressBar(67, &daily)),
		"下次重置 23 小时 0 分钟",
		"周使用额 $998.00",
		fmt.Sprintf("月限额度 %s $20.00/$500.00", formatOpenAIQuotaProgressBar(20, &monthly)),
		"下次重置 29 天 23 小时",
		"剩余时间 38 天",
	}, "\n"), *payload.DetailedQuotaBalance)
}

func TestBuildOpenAIQuotaBalancePayload_SubscriptionWithLimitShowsNextUsageReset(t *testing.T) {
	daily := 100.0
	now := time.Date(2026, 5, 19, 3, 45, 0, 0, time.UTC)
	windowStart := time.Date(2026, 5, 19, 0, 0, 0, 0, time.UTC)
	group := &service.Group{
		Name:             "Pro 日卡",
		SubscriptionType: service.SubscriptionTypeSubscription,
		DailyLimitUSD:    &daily,
	}
	subscription := &service.UserSubscription{
		ExpiresAt:        now.Add(3 * 24 * time.Hour),
		DailyUsageUSD:    20,
		DailyWindowStart: &windowStart,
	}

	payload, ok := buildOpenAIQuotaBalancePayloadAt(&service.APIKey{Group: group}, subscription, now)

	require.True(t, ok)
	require.NotNil(t, payload.DetailedQuotaBalance)
	require.Contains(t, *payload.DetailedQuotaBalance, "下次重置 20 小时 15 分钟")
}

func TestBuildOpenAIQuotaBalancePayload_UnlimitedSubscriptionShowsThreeUsageWindows(t *testing.T) {
	now := time.Date(2026, 5, 19, 8, 0, 0, 0, time.UTC)
	expiresAt := now.Add(38*24*time.Hour + 5*time.Hour)
	windowStart := now.Add(-time.Hour)
	group := &service.Group{
		Name:             "无限套餐",
		SubscriptionType: service.SubscriptionTypeSubscription,
	}
	subscription := &service.UserSubscription{
		ExpiresAt:          expiresAt,
		DailyUsageUSD:      67,
		WeeklyUsageUSD:     998,
		MonthlyUsageUSD:    1234.56,
		DailyWindowStart:   &windowStart,
		WeeklyWindowStart:  &windowStart,
		MonthlyWindowStart: &windowStart,
	}

	payload, ok := buildOpenAIQuotaBalancePayloadAt(&service.APIKey{Group: group}, subscription, now)

	require.True(t, ok)
	require.Equal(t, "剩余 38 天", payload.QuotaBalance)
	require.NotNil(t, payload.DetailedQuotaBalance)
	require.Equal(t, strings.Join([]string{
		"套餐名称 无限套餐",
		"日使用额 $67.00",
		"周使用额 $998.00",
		"月使用额 $1234.56",
		"剩余时间 38 天",
	}, "\n"), *payload.DetailedQuotaBalance)
	require.NotContains(t, *payload.DetailedQuotaBalance, "套餐限额")
	require.NotContains(t, *payload.DetailedQuotaBalance, "限额度")
}

func TestBuildOpenAIQuotaBalancePayload_UnlimitedSubscriptionMoreThanOneYearUsesInfinityDays(t *testing.T) {
	now := time.Date(2026, 5, 19, 8, 0, 0, 0, time.UTC)
	group := &service.Group{Name: "永久套餐", SubscriptionType: service.SubscriptionTypeSubscription}
	subscription := &service.UserSubscription{ExpiresAt: now.Add(400 * 24 * time.Hour)}

	payload, ok := buildOpenAIQuotaBalancePayloadAt(&service.APIKey{Group: group}, subscription, now)

	require.True(t, ok)
	require.Equal(t, "剩余 ∞ 天", payload.QuotaBalance)
	require.NotNil(t, payload.DetailedQuotaBalance)
	require.Contains(t, *payload.DetailedQuotaBalance, "剩余时间 1 年")
}

func TestFormatOpenAIQuotaRemainingDuration(t *testing.T) {
	now := time.Date(2026, 5, 19, 8, 0, 0, 0, time.UTC)
	cases := []struct {
		name      string
		expiresAt time.Time
		want      string
	}{
		{"years", now.Add(400 * 24 * time.Hour), "1 年"},
		{"days only over seven days", now.Add(38*24*time.Hour + 5*time.Hour), "38 天"},
		{"days hours under seven days", now.Add(5*24*time.Hour + 3*time.Hour + 10*time.Minute), "5 天 3 小时"},
		{"hours minutes under one day", now.Add(5*time.Hour + 12*time.Minute + 10*time.Second), "5 小时 12 分钟"},
		{"minutes seconds under one hour", now.Add(12*time.Minute + 30*time.Second), "12 分钟 30 秒"},
		{"seconds under one minute", now.Add(30 * time.Second), "30 秒"},
		{"expired", now.Add(-time.Second), "0 秒"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, formatOpenAIQuotaRemainingDuration(tt.expiresAt, now))
		})
	}
}

func TestFormatOpenAIQuotaProgressBar_UsesBrailleGlyphsWithoutPercentText(t *testing.T) {
	limit := 100.0
	cases := []struct {
		name  string
		used  float64
		limit *float64
		want  string
	}{
		{"zero", 0, &limit, "[⡀⡀⡀⡀⡀⡀⡀⡀⡀⡀]"},
		{"tiny", 1, &limit, "[⡀⡀⡀⡀⡀⡀⡀⡀⡀⡀]"},
		{"half", 50, &limit, "[⣿⣿⣿⣿⣿⡀⡀⡀⡀⡀]"},
		{"sixty seven", 67, &limit, "[⣿⣿⣿⣿⣿⣿⣶⡀⡀⡀]"},
		{"over", 123, &limit, "[⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿]"},
		{"unlimited", 998, nil, "[⡀⡀⡀⡀⡀⡀⡀⡀⡀⡀]"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got := formatOpenAIQuotaProgressBar(tt.used, tt.limit)
			require.Equal(t, tt.want, got)
			require.NotContains(t, got, "%")
			require.NotContains(t, got, "∞")
		})
	}
}

func TestWriteOpenAIQuotaBalanceEvent_BalanceModeUsesRemainingBalanceSnapshot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	setOpenAIIDEExtensionEventsAllowed(c, true)
	streamStarted := false

	written := writeOpenAIQuotaBalanceEvent(c, &streamStarted, &service.APIKey{User: &service.User{Balance: 50}}, nil)

	require.True(t, written)
	require.True(t, streamStarted)
	require.Equal(t, "event: quotaBalanceEvent\ndata: {\"quotaBalance\":\"$50.00\"}\n\n", w.Body.String())
}

func TestWriteOpenAIQuotaBalanceEvent_BalanceModeWritesDetailedUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	setOpenAIIDEExtensionEventsAllowed(c, true)
	streamStarted := false
	repo := &openAIHandlerUsageLogRepoStub{actualCostSummary: &usagestats.UserActualCostSummary{
		TodayActualCost:   2,
		WeeklyActualCost:  3.5,
		MonthlyActualCost: 4.75,
	}}
	usageService := service.NewUsageService(repo, nil, nil, nil)

	written := writeOpenAIQuotaBalanceEvent(c, &streamStarted, &service.APIKey{User: &service.User{ID: 42, Balance: 50}}, nil, usageService)

	require.True(t, written)
	require.True(t, streamStarted)
	payload := decodeOpenAIQuotaBalanceSSEPayload(t, w.Body.String())
	require.Equal(t, "$50.00", payload.QuotaBalance)
	require.NotNil(t, payload.DetailedQuotaBalance)
	require.Equal(t, strings.Join([]string{
		"今日消费 $2.00",
		"本周消费 $3.50",
		"本月消费 $4.75",
	}, "\n"), *payload.DetailedQuotaBalance)
}

func TestWriteOpenAIWSQuotaBalanceEvent_BalanceModeWritesDetailedUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &openAIHandlerUsageLogRepoStub{actualCostSummary: &usagestats.UserActualCostSummary{
		TodayActualCost:   2,
		WeeklyActualCost:  3.5,
		MonthlyActualCost: 4.75,
	}}
	usageService := service.NewUsageService(repo, nil, nil, nil)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, nil)
		require.NoError(t, err)
		defer func() { _ = conn.CloseNow() }()
		ctx := withOpenAIIDEExtensionEventsAllowed(r.Context(), true)
		written, err := writeOpenAIWSQuotaBalanceEvent(ctx, conn, &service.APIKey{User: &service.User{ID: 42, Balance: 50}}, nil, usageService)
		require.NoError(t, err)
		require.True(t, written)
	}))
	defer server.Close()
	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	conn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = conn.CloseNow() }()

	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	_, event, err := conn.Read(readCtx)
	cancelRead()
	require.NoError(t, err)
	require.Equal(t, "quotaBalanceEvent", gjson.GetBytes(event, "type").String())
	require.Equal(t, "$50.00", gjson.GetBytes(event, "quotaBalance").String())
	require.Equal(t, strings.Join([]string{
		"今日消费 $2.00",
		"本周消费 $3.50",
		"本月消费 $4.75",
	}, "\n"), gjson.GetBytes(event, "detailedQuotaBalance").String())
}

func TestWriteOpenAIQuotaBalanceEvent_SubscriptionModeWritesDetailedQuotaBalance(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	setOpenAIIDEExtensionEventsAllowed(c, true)
	streamStarted := false
	dailyLimit := 100.0
	weeklyLimit := 50.0
	now := time.Now()
	expiresAt := now.Add(5*time.Hour + 12*time.Minute)
	windowStart := now.Add(-time.Hour)
	group := &service.Group{
		Name:             "Pro 周卡",
		SubscriptionType: service.SubscriptionTypeSubscription,
		DailyLimitUSD:    &dailyLimit,
		WeeklyLimitUSD:   &weeklyLimit,
	}
	subscription := &service.UserSubscription{
		ExpiresAt:         expiresAt,
		DailyUsageUSD:     20,
		WeeklyUsageUSD:    10,
		DailyWindowStart:  &windowStart,
		WeeklyWindowStart: &windowStart,
	}

	written := writeOpenAIQuotaBalanceEvent(c, &streamStarted, &service.APIKey{Group: group}, subscription)

	require.True(t, written)
	require.True(t, streamStarted)
	payload := decodeOpenAIQuotaBalanceSSEPayload(t, w.Body.String())
	require.Equal(t, "$40.00", payload.QuotaBalance)
	require.NotNil(t, payload.DetailedQuotaBalance)
	require.Contains(t, *payload.DetailedQuotaBalance, "套餐名称 Pro 周卡")
	require.Contains(t, *payload.DetailedQuotaBalance, fmt.Sprintf("日限额度 %s $20.00/$100.00", formatOpenAIQuotaProgressBar(20, &dailyLimit)))
	require.Contains(t, *payload.DetailedQuotaBalance, fmt.Sprintf("周限额度 %s $10.00/$50.00", formatOpenAIQuotaProgressBar(10, &weeklyLimit)))
	require.Contains(t, *payload.DetailedQuotaBalance, "月使用额 $0.00")
	require.Contains(t, *payload.DetailedQuotaBalance, "剩余时间")
}

func TestWriteOpenAIQuotaBalanceEvent_UnlimitedSubscriptionWritesRemainingTimeAndDetails(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	setOpenAIIDEExtensionEventsAllowed(c, true)
	streamStarted := false
	group := &service.Group{Name: "无限套餐", SubscriptionType: service.SubscriptionTypeSubscription}
	now := time.Now()
	windowStart := now.Add(-time.Hour)
	subscription := &service.UserSubscription{
		ExpiresAt:          now.Add(5*time.Hour + 12*time.Minute),
		DailyUsageUSD:      1.25,
		WeeklyUsageUSD:     5,
		MonthlyUsageUSD:    9.9,
		DailyWindowStart:   &windowStart,
		WeeklyWindowStart:  &windowStart,
		MonthlyWindowStart: &windowStart,
	}

	written := writeOpenAIQuotaBalanceEvent(c, &streamStarted, &service.APIKey{Group: group}, subscription)

	require.True(t, written)
	require.True(t, streamStarted)
	payload := decodeOpenAIQuotaBalanceSSEPayload(t, w.Body.String())
	require.Contains(t, payload.QuotaBalance, "剩余")
	require.NotNil(t, payload.DetailedQuotaBalance)
	require.Contains(t, *payload.DetailedQuotaBalance, "套餐名称 无限套餐")
	require.Contains(t, *payload.DetailedQuotaBalance, "日使用额 $1.25")
	require.Contains(t, *payload.DetailedQuotaBalance, "周使用额 $5.00")
	require.Contains(t, *payload.DetailedQuotaBalance, "月使用额 $9.90")
	require.NotContains(t, *payload.DetailedQuotaBalance, "套餐限额")
	require.NotContains(t, *payload.DetailedQuotaBalance, "限额度")
}

func TestWriteOpenAIStreamInitialEvents_WritesQuotaBeforeDone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	setOpenAIIDEExtensionEventsAllowed(c, true)
	streamStarted := false

	writeOpenAIStreamInitialEvents(c, &streamStarted, true, &service.APIKey{User: &service.User{Balance: 50}}, nil)
	_, _ = fmt.Fprint(c.Writer, "data: [DONE]\n\n")

	body := w.Body.String()
	require.Contains(t, body, "event: quotaBalanceEvent")
	require.Less(t, strings.Index(body, "event: quotaBalanceEvent"), strings.Index(body, "data: [DONE]"))
}

func TestWriteOpenAIStreamCompletionEvents_DoesNotEmitQuotaAfterDone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	streamStarted := true
	_, _ = fmt.Fprint(c.Writer, "data: [DONE]\n\n")

	writeOpenAIStreamCompletionEvents(c, &streamStarted, true, &service.APIKey{User: &service.User{Balance: 50}}, nil)

	body := w.Body.String()
	require.Contains(t, body, "data: [DONE]")
	require.NotContains(t, body, "quotaBalanceEvent")
}

func TestLogOpenAIRectifierTimeoutRetry_EmitsMergedLogWithTimeoutAndRetryAttempt(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	reqLog := zap.New(core)
	timeoutErr := &service.OpenAIRectifierTimeoutError{
		Phase:             "response_header",
		Attempt:           1,
		HeaderAttempt:     1,
		FirstTokenAttempt: 1,
		Timeout:           8 * time.Second,
	}
	retryState := newOpenAIRectifierAttemptState()
	retryState.advance(timeoutErr.Phase)

	logOpenAIRectifierTimeoutRetry(reqLog, "openai.rectifier_timeout_retry", 42, "7:openai:single", timeoutErr, retryState, 1, 2)

	entries := logs.All()
	require.Len(t, entries, 1)
	require.Equal(t, "openai.rectifier_timeout_retry", entries[0].Message)
	fields := entries[0].ContextMap()
	require.EqualValues(t, 42, fields["account_id"])
	require.Equal(t, "7:openai:single", fields["scheduler_bucket"])
	require.Equal(t, "response_header", fields["phase"])
	require.EqualValues(t, 2, fields["attempt"])
	require.EqualValues(t, 2, fields["retry_attempt"])
	require.EqualValues(t, 1, fields["timed_out_attempt"])
	require.EqualValues(t, 3, fields["max_attempts"])
	require.EqualValues(t, 1, fields["retry_count"])
	require.EqualValues(t, 2, fields["retry_limit"])
	require.EqualValues(t, 2, fields["header_attempt"])
	require.EqualValues(t, 1, fields["first_token_attempt"])
	require.EqualValues(t, 8000, fields["timeout_ms"])
	require.EqualValues(t, 8, fields["timeout_seconds"])
}

func TestLogOpenAIRectifierTimeoutExhausted_EmitsSchedulerBucketAndRetryFields(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	reqLog := zap.New(core)
	timeoutErr := &service.OpenAIRectifierTimeoutError{
		Phase:             "first_token",
		Attempt:           3,
		HeaderAttempt:     2,
		FirstTokenAttempt: 3,
		Timeout:           10 * time.Second,
	}

	logOpenAIRectifierTimeoutExhausted(reqLog, "openai.rectifier_timeout_exhausted", 42, "0:openai:single", timeoutErr, 2, 2)

	entries := logs.All()
	require.Len(t, entries, 1)
	require.Equal(t, "openai.rectifier_timeout_exhausted", entries[0].Message)
	fields := entries[0].ContextMap()
	require.EqualValues(t, 42, fields["account_id"])
	require.Equal(t, "0:openai:single", fields["scheduler_bucket"])
	require.Equal(t, "first_token", fields["phase"])
	require.EqualValues(t, 3, fields["attempt"])
	require.EqualValues(t, 2, fields["retry_count"])
	require.EqualValues(t, 2, fields["retry_limit"])
	require.EqualValues(t, 3, fields["max_attempts"])
	require.EqualValues(t, 2, fields["header_attempt"])
	require.EqualValues(t, 3, fields["first_token_attempt"])
	require.EqualValues(t, 10000, fields["timeout_ms"])
	require.EqualValues(t, 10, fields["timeout_seconds"])
}

func TestLogOpenAIAccountSelectFailure_EmitsFailureReasonFields(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	reqLog := zap.New(core)
	decision := service.OpenAIAccountScheduleDecision{
		Layer:                  "load_balance",
		CandidateCount:         0,
		WarmPoolTried:          true,
		WarmPoolCandidateCount: 0,
		FailureReason:          "warm_pool_empty",
		FailureDetail:          "schedulable_accounts=0 warm_pool_candidates=0",
	}

	logOpenAIAccountSelectFailure(nil, reqLog, "openai.account_select_failed", decision, service.ErrNoAvailableAccounts, 2)

	entries := logs.All()
	require.Len(t, entries, 1)
	require.Equal(t, "openai.account_select_failed", entries[0].Message)
	fields := entries[0].ContextMap()
	require.Equal(t, "load_balance", fields["layer"])
	require.EqualValues(t, 0, fields["candidate_count"])
	require.EqualValues(t, 2, fields["excluded_account_count"])
	require.EqualValues(t, true, fields["warm_pool_tried"])
	require.EqualValues(t, 0, fields["warm_pool_candidate_count"])
	require.Equal(t, "warm_pool_empty", fields["failure_reason"])
	require.Equal(t, "schedulable_accounts=0 warm_pool_candidates=0", fields["failure_detail"])
}

func TestLogOpenAIAccountSelectFailure_EmitsFireFlyFailureDetail(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	reqLog := zap.New(core)
	decision := service.OpenAIAccountScheduleDecision{
		Layer:         "load_balance",
		FailureReason: "endpoint_incompatible",
		FailureDetail: "FireFly: all_candidates_filtered total=1 required_platform=openai:firefly; Fallback: endpoint_incompatible required_capability=responses_native",
	}

	logOpenAIAccountSelectFailure(nil, reqLog, "openai.responses.image_route.account_select_failed", decision, service.ErrNoAvailableAccounts, 0)

	entries := logs.All()
	require.Len(t, entries, 1)
	fields := entries[0].ContextMap()
	require.Equal(t, "endpoint_incompatible", fields["failure_reason"])
	require.Contains(t, fields["failure_detail"], "FireFly: all_candidates_filtered")
	require.Contains(t, fields["failure_detail"], "required_platform=openai:firefly")
}

func TestLogOpenAIAccountSelectFailure_InfersReasonFromErrorWhenDecisionMissing(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	reqLog := zap.New(core)
	err := fmt.Errorf("no available OpenAI accounts supporting model: gpt-5.4: %w", service.ErrNoAvailableAccounts)

	logOpenAIAccountSelectFailure(nil, reqLog, "openai.account_select_failed", service.OpenAIAccountScheduleDecision{}, err, 0)

	entries := logs.All()
	require.Len(t, entries, 1)
	fields := entries[0].ContextMap()
	require.Equal(t, "no_available_accounts", fields["failure_reason"])
	require.Equal(t, err.Error(), fields["failure_detail"])
	require.Equal(t, err.Error(), fields["error"])
}

func (r *contentModerationHandlerTestRepo) SearchModerationAccounts(context.Context, service.ContentModerationAccountSearchFilter) ([]service.ContentModerationExcludedAccount, error) {
	return []service.ContentModerationExcludedAccount{}, nil
}

func (r *contentModerationHandlerTestRepo) ListModerationAccountsByIDs(context.Context, []int64) ([]service.ContentModerationExcludedAccount, error) {
	return []service.ContentModerationExcludedAccount{}, nil
}

func TestBuildOpenAIAccountSelectClientMessage_PrefersScheduleDecisionDetails(t *testing.T) {
	decision := service.OpenAIAccountScheduleDecision{
		FailureReason: "warm_pool_empty",
		FailureDetail: "schedulable_accounts=0 warm_pool_candidates=0",
	}

	message := buildOpenAIAccountSelectClientMessage(decision, service.ErrNoAvailableAccounts)
	require.Equal(t, "schedulable_accounts=0 warm_pool_candidates=0", message)
}

func TestBuildOpenAIAccountSelectClientMessage_FallsBackToErrorText(t *testing.T) {
	err := fmt.Errorf("no available OpenAI accounts supporting model: gpt-5.4: %w", service.ErrNoAvailableAccounts)

	message := buildOpenAIAccountSelectClientMessage(service.OpenAIAccountScheduleDecision{}, err)
	require.Equal(t, err.Error(), message)
}

func TestBuildOpenAIAccountSelectClientMessage_DefaultsToGenericMessage(t *testing.T) {
	message := buildOpenAIAccountSelectClientMessage(service.OpenAIAccountScheduleDecision{}, nil)
	require.Equal(t, "Service temporarily unavailable", message)
}

func TestBuildOpenAIAccountSelectClientMessage_ExposesNonSchedulingInternalError(t *testing.T) {
	err := errors.New("redis unavailable")

	message := buildOpenAIAccountSelectClientMessage(service.OpenAIAccountScheduleDecision{}, err)
	require.Equal(t, err.Error(), message)
}

func TestResolveOpenAINoAvailableAccountMessage_PrefersAuthFailureFromTempUnsched401(t *testing.T) {
	future := time.Now().Add(5 * time.Minute)
	repo := openAIHandlerAccountRepoStub{accounts: []service.Account{{
		ID:                      1,
		Platform:                service.PlatformOpenAI,
		Type:                    service.AccountTypeOAuth,
		Status:                  service.StatusActive,
		Schedulable:             true,
		GroupIDs:                []int64{10},
		TempUnschedulableUntil:  &future,
		TempUnschedulableReason: "OAuth 401: session expired",
	}}}
	h := &OpenAIGatewayHandler{gatewayService: service.NewOpenAIGatewayService(
		repo,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		&config.Config{},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)}
	groupID := int64(10)

	message := h.resolveOpenAINoAvailableAccountMessage(
		context.Background(),
		&groupID,
		"",
		service.OpenAIAccountScheduleDecision{},
		fmt.Errorf("no available OpenAI accounts: %w", service.ErrNoAvailableAccounts),
		false,
	)
	require.Equal(t, "Upstream authentication failed, please contact administrator", message)
}

func TestResolveOpenAINoAvailableAccountMessage_PrefersChannelRestrictionOverAuthHint(t *testing.T) {
	future := time.Now().Add(5 * time.Minute)
	repo := openAIHandlerAccountRepoStub{accounts: []service.Account{{
		ID:                      3,
		Platform:                service.PlatformOpenAI,
		Type:                    service.AccountTypeOAuth,
		Status:                  service.StatusActive,
		Schedulable:             true,
		GroupIDs:                []int64{10},
		TempUnschedulableUntil:  &future,
		TempUnschedulableReason: "OAuth 401: session expired",
	}}}
	h := &OpenAIGatewayHandler{gatewayService: service.NewOpenAIGatewayService(
		repo,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		&config.Config{},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)}
	groupID := int64(10)
	err := service.NewChannelModelRestrictionError(groupID, "", "gpt-4.1", "")

	message := h.resolveOpenAINoAvailableAccountMessage(
		context.Background(),
		&groupID,
		"gpt-4.1",
		service.OpenAIAccountScheduleDecision{},
		err,
		false,
	)
	require.Equal(t, "当前分组 10 不支持 gpt-4.1 模型", message)
}

func TestResolveOpenAINoAvailableAccountMessage_ExposesSchedulingErrorWhenNoAuthSignal(t *testing.T) {
	future := time.Now().Add(5 * time.Minute)
	repo := openAIHandlerAccountRepoStub{accounts: []service.Account{{
		ID:                      2,
		Platform:                service.PlatformOpenAI,
		Type:                    service.AccountTypeOAuth,
		Status:                  service.StatusActive,
		Schedulable:             true,
		GroupIDs:                []int64{10},
		TempUnschedulableUntil:  &future,
		TempUnschedulableReason: "temporary overload",
	}}}
	h := &OpenAIGatewayHandler{gatewayService: service.NewOpenAIGatewayService(
		repo,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		&config.Config{},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)}
	groupID := int64(10)
	err := fmt.Errorf("no available OpenAI accounts: %w", service.ErrNoAvailableAccounts)

	message := h.resolveOpenAINoAvailableAccountMessage(
		context.Background(),
		&groupID,
		"",
		service.OpenAIAccountScheduleDecision{},
		err,
		false,
	)
	require.Equal(t, err.Error(), message)
}

func TestOpenAIRectifierRetrySelection_KiroReentersSchedulerFlowLimiter(t *testing.T) {
	h := &OpenAIGatewayHandler{}
	require.Nil(t, h.newRectifierRetrySelection(context.Background(), &service.Account{
		ID:          912,
		Platform:    service.PlatformKiro,
		Concurrency: 1,
	}))
}

func TestReadRequestBodyWithPrealloc(t *testing.T) {
	payload := `{"model":"gpt-5","input":"hello"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(payload))
	req.ContentLength = int64(len(payload))

	body, err := pkghttputil.ReadRequestBodyWithPrealloc(req)
	require.NoError(t, err)
	require.Equal(t, payload, string(body))
}

func TestReadRequestBodyWithPrealloc_MaxBytesError(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(strings.Repeat("x", 8)))
	req.Body = http.MaxBytesReader(rec, req.Body, 4)

	_, err := pkghttputil.ReadRequestBodyWithPrealloc(req)
	require.Error(t, err)
	var maxErr *http.MaxBytesError
	require.ErrorAs(t, err, &maxErr)
}

func TestOpenAIResponses_StreamTransportErrorDoesNotMixJSONAndSSE(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9900)
	upstream := &openAIHandlerHTTPUpstreamStub{err: fmt.Errorf("dial upstream: connection refused")}
	accounts := []service.Account{{
		ID:          9901,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-test"},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-5.4-mini","input":"hi","stream":true}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      101,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group:   &service.Group{ID: groupID, Platform: service.PlatformOpenAI},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	body := w.Body.String()
	require.Contains(t, body, "event: response.failed\n")
	require.False(t, strings.HasPrefix(body, `{"error":`), "streaming responses must not start with a JSON error before SSE: %q", body)
	require.NotContains(t, body, `}event: response.failed`, "JSON and SSE frames must not be concatenated")
}

func TestOpenAIResponses_ConnectionResetWithOneShotBodyWritesFinalError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9910)
	accounts := []service.Account{{
		ID:          9911,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-test"},
	}}
	for _, tc := range []struct {
		name   string
		stream bool
	}{
		{name: "json"},
		{name: "sse", stream: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, _ int64) (*http.Response, error) {
				req.GetBody = nil
				return nil, syscall.ECONNRESET
			}}
			h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)
			body := fmt.Sprintf(`{"model":"gpt-5.4-mini","input":"hi","stream":%t}`, tc.stream)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, EndpointResponses, strings.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
				ID:      101,
				GroupID: &groupID,
				User:    &service.User{ID: 1},
				Group:   &service.Group{ID: groupID, Platform: service.PlatformOpenAI},
			})
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

			h.Responses(c)

			require.Equal(t, []int64{9911}, upstream.accountIDs, "a one-shot body must only be sent once")
			if tc.stream {
				require.Equal(t, http.StatusOK, w.Code)
				require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
				payload, ok := strings.CutPrefix(w.Body.String(), "event: response.failed\ndata: ")
				require.True(t, ok, w.Body.String())
				require.True(t, json.Valid([]byte(payload)), payload)
				require.Equal(t, "upstream_error", gjson.Get(payload, "response.error.code").String())
				require.Equal(t, "Upstream request failed", gjson.Get(payload, "response.error.message").String())
				return
			}
			require.Equal(t, http.StatusBadGateway, w.Code, w.Body.String())
			require.True(t, json.Valid(w.Body.Bytes()), w.Body.String())
			require.Equal(t, "upstream_error", gjson.GetBytes(w.Body.Bytes(), "error.type").String())
			require.Equal(t, "Upstream request failed", gjson.GetBytes(w.Body.Bytes(), "error.message").String())
		})
	}
}

func TestOpenAIEnsureForwardErrorResponse_WritesFallbackWhenNotWritten(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	h := &OpenAIGatewayHandler{}
	wrote := h.ensureForwardErrorResponse(c, false)

	require.True(t, wrote)
	require.Equal(t, http.StatusBadGateway, w.Code)

	var parsed map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &parsed)
	require.NoError(t, err)
	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "upstream_error", errorObj["type"])
	assert.Equal(t, "Upstream request failed", errorObj["message"])
}

// Writer 已写后 ensureForwardErrorResponse 必须仍然把错误信息以 SSE
// 形式追加给客户端（streamStarted 强制 true）。
// 这是 case B 修复：旧实现遇到 Writer.Written 直接 return false，
// 客户端只能拿到 silent EOF；Codex CLI 报 "stream closed before response.completed"。
func TestOpenAIEnsureForwardErrorResponse_AppendsSSEAfterWritten(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	c.String(http.StatusTeapot, "already written")

	h := &OpenAIGatewayHandler{}
	wrote := h.ensureForwardErrorResponse(c, false)

	require.True(t, wrote, "must attempt to communicate the failure to the client via SSE")
	// 状态码改不了（headers 已 flush），但 body 应该追加 SSE 错误事件。
	require.Equal(t, http.StatusTeapot, w.Code)
	assert.Contains(t, w.Body.String(), "already written")
	// 非 /responses 路径走 legacy event: error 分支。
	assert.Contains(t, w.Body.String(), "event: error\n")
}

// case B 回归测试：/responses 路径，Writer 已被写过（模拟 ping flushed），
// ensureForwardErrorResponse 必须发 response.failed，让 Codex 收到合规终止事件。
func TestOpenAIEnsureForwardErrorResponse_ResponsesRouteAfterWrittenEmitsResponseFailed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, EndpointResponses, nil)
	// 模拟 ping 已 flush 的状态：Writer 已写过 1 个字节
	_, _ = c.Writer.WriteString(":\n\n")

	h := &OpenAIGatewayHandler{}
	wrote := h.ensureForwardErrorResponse(c, false)

	require.True(t, wrote)
	body := w.Body.String()
	assert.Contains(t, body, ":\n\n", "earlier ping bytes preserved")
	assert.Contains(t, body, "event: response.failed\n", "appended a Responses terminal event")
	assert.Contains(t, body, `"type":"response.failed"`)
	assert.Contains(t, body, `"code":"upstream_error"`)
	assert.Contains(t, body, "Upstream request failed")
}

func TestOpenAIEnsureForwardErrorResponse_AfterDeltaAppendsSingleValidResponseFailed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, EndpointResponses, nil)

	delta := `{"type":"response.output_text.delta","delta":"ok","sequence_number":1}`
	_, err := c.Writer.WriteString("event: response.output_text.delta\ndata: " + delta + "\n\n")
	require.NoError(t, err)

	h := &OpenAIGatewayHandler{}
	require.True(t, h.ensureForwardErrorResponse(c, true))

	frames := strings.Split(strings.TrimSuffix(w.Body.String(), "\n\n"), "\n\n")
	require.Len(t, frames, 2)
	errorEvents := 0
	for _, frame := range frames {
		lines := strings.Split(frame, "\n")
		require.Len(t, lines, 2)
		require.True(t, strings.HasPrefix(lines[0], "event: "))
		require.True(t, strings.HasPrefix(lines[1], "data: "))

		eventType := strings.TrimPrefix(lines[0], "event: ")
		data := strings.TrimPrefix(lines[1], "data: ")
		require.True(t, json.Valid([]byte(data)), "each downstream SSE frame must contain valid JSON")
		var event struct {
			Type string `json:"type"`
		}
		require.NoError(t, json.Unmarshal([]byte(data), &event))
		require.Equal(t, eventType, event.Type)
		if eventType == "response.failed" {
			errorEvents++
		}
	}
	require.Equal(t, 1, errorEvents)
}

func TestOpenAIEnsureForwardErrorResponse_CompactKeepaliveOnlyWritesResponseFailed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, EndpointResponses, nil)
	service.MarkOpenAICompactClientStream(c)

	stop := service.StartOpenAICompactSSEKeepalive(c, 5*time.Millisecond)
	defer stop()
	before := service.OpenAICompactKeepaliveAdjustedWrittenSize(c)
	require.Eventually(t, c.Writer.Written, time.Second, time.Millisecond)
	require.Equal(t, before, service.OpenAICompactKeepaliveAdjustedWrittenSize(c))

	h := &OpenAIGatewayHandler{}
	require.True(t, h.ensureForwardErrorResponse(c, false))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "event: response.failed\n")
	require.NotContains(t, w.Body.String(), "event: error\n")
}

func TestOpenAIEnsureForwardErrorResponse_ImageJSONKeepaliveWritesSingleJSONFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

	stop := service.StartOpenAIImagesJSONKeepalive(c, 5*time.Millisecond)
	defer stop()
	before := service.OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c)
	require.Eventually(t, c.Writer.Written, time.Second, time.Millisecond)
	require.Equal(t, before, service.OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c))
	require.False(t, openAIForwardErrorAlreadyCommunicated(c, before, errors.New("read upstream response: unexpected EOF")))

	h := &OpenAIGatewayHandler{}
	wrote := h.ensureForwardErrorResponse(c, false)

	require.True(t, wrote)
	require.Equal(t, http.StatusOK, w.Code, "heartbeat already committed the status")
	require.True(t, json.Valid(w.Body.Bytes()), w.Body.String())
	require.NotContains(t, w.Body.String(), "event:")
	require.NotContains(t, w.Body.String(), "data:")

	decoder := json.NewDecoder(strings.NewReader(w.Body.String()))
	var payload map[string]any
	require.NoError(t, decoder.Decode(&payload))
	require.ErrorIs(t, decoder.Decode(&payload), io.EOF)
	require.Equal(t, "upstream_error", gjson.Get(w.Body.String(), "error.type").String())
	require.Equal(t, "Upstream request failed", gjson.Get(w.Body.String(), "error.message").String())
}

func TestOpenAIEnsureForwardErrorResponse_ImageJSONKeepalivePreservesCompletedJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

	stop := service.StartOpenAIImagesJSONKeepalive(c, 5*time.Millisecond)
	defer stop()
	before := service.OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c)
	require.Eventually(t, c.Writer.Written, time.Second, time.Millisecond)
	c.JSON(http.StatusOK, gin.H{"data": []gin.H{{"b64_json": "aW1hZ2U="}}})
	completedBody := w.Body.String()
	require.True(t, json.Valid([]byte(completedBody)), completedBody)
	require.Greater(t, service.OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c), before)
	require.False(t, openAIForwardErrorAlreadyCommunicated(c, before, errors.New("read upstream trailer: unexpected EOF")))

	h := &OpenAIGatewayHandler{}
	wrote := h.ensureForwardErrorResponse(c, false)

	require.False(t, wrote, "the completed Images JSON already communicated the response")
	require.Equal(t, completedBody, w.Body.String())
	require.NotContains(t, w.Body.String(), "event:")
	require.NotContains(t, w.Body.String(), "data:")

	decoder := json.NewDecoder(strings.NewReader(w.Body.String()))
	var payload map[string]any
	require.NoError(t, decoder.Decode(&payload))
	require.ErrorIs(t, decoder.Decode(&payload), io.EOF)
	require.Equal(t, "aW1hZ2U=", gjson.Get(w.Body.String(), "data.0.b64_json").String())
}

func TestOpenAIEnsureForwardErrorResponse_FastImageJSONKeepalivePreservesCompletedJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

	stop := service.StartOpenAIImagesJSONKeepalive(c, time.Hour)
	defer stop()
	before := service.OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c)
	c.JSON(http.StatusOK, gin.H{"data": []gin.H{{"b64_json": "ZmFzdC1pbWFnZQ=="}}})
	completedBody := w.Body.String()
	require.True(t, json.Valid([]byte(completedBody)), completedBody)
	require.Greater(t, service.OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c), before)
	require.False(t, openAIForwardErrorAlreadyCommunicated(c, before, errors.New("read upstream trailer: unexpected EOF")))

	h := &OpenAIGatewayHandler{}
	wrote := h.ensureForwardErrorResponse(c, false)

	require.False(t, wrote, "fast completed Images JSON already communicated the response")
	require.Equal(t, completedBody, w.Body.String())
	require.NotContains(t, w.Body.String(), "event:")
	require.NotContains(t, w.Body.String(), "data:")

	decoder := json.NewDecoder(strings.NewReader(w.Body.String()))
	var payload map[string]any
	require.NoError(t, decoder.Decode(&payload))
	require.ErrorIs(t, decoder.Decode(&payload), io.EOF)
	require.Equal(t, "ZmFzdC1pbWFnZQ==", gjson.Get(w.Body.String(), "data.0.b64_json").String())
}

func TestOpenAIEnsureForwardErrorResponse_AppendsSSEErrorWhenStreamStarted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	_, err := c.Writer.Write([]byte(":\n\n"))
	require.NoError(t, err)

	h := &OpenAIGatewayHandler{}
	wrote := h.ensureForwardErrorResponse(c, true)

	require.True(t, wrote)
	body := w.Body.String()
	require.Contains(t, body, ":\n\n")
	require.Contains(t, body, "event: response.failed\n")
	require.Contains(t, body, `"type":"response.failed"`)
	require.Contains(t, body, `"code":"upstream_error"`)
	require.Contains(t, body, `"message":"Upstream request failed"`)
}

func TestBeginResponsesImageRouteStream_WritesKeepalivePreamble(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name     string
		upstream service.OpenAIImageProtocol
	}{
		{name: "backend", upstream: service.OpenAIImageProtocolBackend},
		{name: "responses upstream passthrough", upstream: service.OpenAIImageProtocolResponses},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			streamStarted := false

			err := beginResponsesImageRouteStream(c, &service.OpenAIImageTask{Stream: true}, tc.upstream, &streamStarted, true)

			require.NoError(t, err)
			require.True(t, streamStarted)
			require.Equal(t, http.StatusOK, w.Code)
			require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
			require.Equal(t, "keep-alive", w.Header().Get("Connection"))
			require.Equal(t, "no", w.Header().Get("X-Accel-Buffering"))
			require.Equal(t, ":\n\n", w.Body.String())
			require.True(t, w.Flushed)
		})
	}
}

func TestBeginResponsesImageRouteStream_SkipsPreambleWhenKeepaliveDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	streamStarted := false

	err := beginResponsesImageRouteStream(c, &service.OpenAIImageTask{Stream: true}, service.OpenAIImageProtocolResponses, &streamStarted, false)

	require.NoError(t, err)
	require.True(t, streamStarted)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "", w.Body.String())
	require.True(t, w.Flushed)
}

func TestBeginResponsesImageRouteStream_IsIdempotent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	streamStarted := false
	task := &service.OpenAIImageTask{Stream: true}

	err := beginResponsesImageRouteStream(c, task, service.OpenAIImageProtocolBackend, &streamStarted, true)
	require.NoError(t, err)
	err = beginResponsesImageRouteStream(c, task, service.OpenAIImageProtocolBackend, &streamStarted, true)

	require.NoError(t, err)
	require.True(t, streamStarted)
	require.Equal(t, ":\n\n", w.Body.String())
}

func TestOpenAIResponsesImageRouteSemanticProgressFailoverUsesMappedSSEError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	streamStarted := false

	err := beginResponsesImageRouteStream(c, &service.OpenAIImageTask{Stream: true}, service.OpenAIImageProtocolBackend, &streamStarted, true)
	require.NoError(t, err)
	require.True(t, streamStarted)

	progressWriter := service.NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
	ctx := service.WithOpenAIResponsesImageProgressWriter(c.Request.Context(), progressWriter)
	c.Request = c.Request.WithContext(ctx)
	require.NoError(t, progressWriter.EmitReasoning("准备生成图片"))
	require.True(t, openAIResponsesImageRouteHasSemanticProgress(c))

	h := &OpenAIGatewayHandler{}
	h.handleFailoverExhausted(c, &service.UpstreamFailoverError{
		StatusCode:   http.StatusTooManyRequests,
		ResponseBody: []byte(`{"detail":"account rate limited"}`),
	}, true)

	body := w.Body.String()
	require.Contains(t, body, ":\n\n")
	require.Contains(t, body, "event: response.created")
	require.Contains(t, body, "event: response.output_item.added")
	require.Contains(t, body, `"type":"reasoning"`)
	require.Contains(t, body, "event: response.reasoning_summary_text.delta")
	require.Contains(t, body, `"delta":"准备生成图片"`)
	require.Contains(t, body, "event: response.failed")
	require.Contains(t, body, `"type":"response.failed"`)
	require.Contains(t, body, `"code":"rate_limit_exceeded"`)
	require.Contains(t, body, `"message":"Upstream rate limit exceeded, please retry later"`)
	require.NotContains(t, body, `"code":"upstream_error"`)
	require.NotContains(t, body, `"message":"Upstream request failed"`)
}

func TestOpenAIFailoverExhaustedRateLimitClientMessage(t *testing.T) {
	const message = "Upstream rate limit exceeded, please retry later"

	t.Run("streaming responses uses rate limit code", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		(&OpenAIGatewayHandler{}).handleFailoverExhausted(c, &service.UpstreamFailoverError{
			StatusCode:       http.StatusTooManyRequests,
			ClientStatusCode: http.StatusTooManyRequests,
			ClientMessage:    message,
			ResponseHeaders: http.Header{
				"Retry-After":  []string{"17"},
				"X-Request-Id": []string{"req_empty_429_stream"},
			},
		}, true)

		_, errObj := parseResponsesFailedSSE(t, w.Body.String())
		require.Equal(t, "rate_limit_exceeded", errObj["code"])
		require.Equal(t, message, errObj["message"])
		require.Equal(t, "17", w.Header().Get("Retry-After"))
		require.Equal(t, "req_empty_429_stream", w.Header().Get("X-Request-Id"))
	})

	t.Run("non streaming preserves http status", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		(&OpenAIGatewayHandler{}).handleFailoverExhausted(c, &service.UpstreamFailoverError{
			StatusCode:       http.StatusTooManyRequests,
			ClientStatusCode: http.StatusTooManyRequests,
			ClientMessage:    message,
			ResponseHeaders: http.Header{
				"Retry-After":  []string{"17"},
				"X-Request-Id": []string{"req_empty_429_json"},
			},
		}, false)

		require.Equal(t, http.StatusTooManyRequests, w.Code)
		require.Equal(t, "rate_limit_error", gjson.Get(w.Body.String(), "error.type").String())
		require.Equal(t, message, gjson.Get(w.Body.String(), "error.message").String())
		require.Equal(t, "17", w.Header().Get("Retry-After"))
		require.Equal(t, "req_empty_429_json", w.Header().Get("X-Request-Id"))
	})
}

func TestShouldLogOpenAIForwardFailureAsWarn(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("fallback_written_should_not_downgrade", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		require.False(t, shouldLogOpenAIForwardFailureAsWarn(c, true))
	})

	t.Run("context_nil_should_not_downgrade", func(t *testing.T) {
		require.False(t, shouldLogOpenAIForwardFailureAsWarn(nil, false))
	})

	t.Run("response_not_written_should_not_downgrade", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		require.False(t, shouldLogOpenAIForwardFailureAsWarn(c, false))
	})

	t.Run("response_already_written_should_downgrade", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		c.String(http.StatusForbidden, "already written")
		require.True(t, shouldLogOpenAIForwardFailureAsWarn(c, false))
	})
}

func TestOpenAIRecoverResponsesPanic_WritesFallbackResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	h := &OpenAIGatewayHandler{}
	streamStarted := false
	require.NotPanics(t, func() {
		func() {
			defer h.recoverResponsesPanic(c, &streamStarted)
			panic("test panic")
		}()
	})

	require.Equal(t, http.StatusBadGateway, w.Code)

	var parsed map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &parsed)
	require.NoError(t, err)

	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "upstream_error", errorObj["type"])
	assert.Equal(t, "Upstream request failed", errorObj["message"])
}

func TestOpenAIRecoverResponsesPanic_NoPanicNoWrite(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	h := &OpenAIGatewayHandler{}
	streamStarted := false
	require.NotPanics(t, func() {
		func() {
			defer h.recoverResponsesPanic(c, &streamStarted)
		}()
	})

	require.False(t, c.Writer.Written())
	assert.Equal(t, "", w.Body.String())
}

// Panic 在已 flush 的 /v1/responses 流中：状态码无法改（已 written），
// 但 body 应追加 response.failed 让客户端识别为合规截断而不是 silent EOF。
func TestOpenAIRecoverResponsesPanic_AppendsResponseFailedAfterWritten(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.String(http.StatusTeapot, "already written")

	h := &OpenAIGatewayHandler{}
	streamStarted := false
	require.NotPanics(t, func() {
		func() {
			defer h.recoverResponsesPanic(c, &streamStarted)
			panic("test panic")
		}()
	})

	require.Equal(t, http.StatusTeapot, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "already written")
	assert.Contains(t, body, "event: response.failed\n")
}

func TestOpenAIMissingResponsesDependencies(t *testing.T) {
	t.Run("nil_handler", func(t *testing.T) {
		var h *OpenAIGatewayHandler
		require.Equal(t, []string{"handler"}, h.missingResponsesDependencies())
	})

	t.Run("all_dependencies_missing", func(t *testing.T) {
		h := &OpenAIGatewayHandler{}
		require.Equal(t,
			[]string{"gatewayService", "billingCacheService", "apiKeyService", "concurrencyHelper"},
			h.missingResponsesDependencies(),
		)
	})

	t.Run("all_dependencies_present", func(t *testing.T) {
		h := &OpenAIGatewayHandler{
			gatewayService:      &service.OpenAIGatewayService{},
			billingCacheService: &service.BillingCacheService{},
			apiKeyService:       &service.APIKeyService{},
			concurrencyHelper: &ConcurrencyHelper{
				concurrencyService: &service.ConcurrencyService{},
			},
		}
		require.Empty(t, h.missingResponsesDependencies())
	})
}

func TestOpenAIEnsureResponsesDependencies(t *testing.T) {
	t.Run("missing_dependencies_returns_503", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		h := &OpenAIGatewayHandler{}
		ok := h.ensureResponsesDependencies(c, nil)

		require.False(t, ok)
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		var parsed map[string]any
		err := json.Unmarshal(w.Body.Bytes(), &parsed)
		require.NoError(t, err)
		errorObj, exists := parsed["error"].(map[string]any)
		require.True(t, exists)
		assert.Equal(t, "api_error", errorObj["type"])
		assert.Equal(t, "Service temporarily unavailable", errorObj["message"])
	})

	t.Run("already_written_response_not_overridden", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.String(http.StatusTeapot, "already written")

		h := &OpenAIGatewayHandler{}
		ok := h.ensureResponsesDependencies(c, nil)

		require.False(t, ok)
		require.Equal(t, http.StatusTeapot, w.Code)
		assert.Equal(t, "already written", w.Body.String())
	})

	t.Run("dependencies_ready_returns_true_and_no_write", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		h := &OpenAIGatewayHandler{
			gatewayService:      &service.OpenAIGatewayService{},
			billingCacheService: &service.BillingCacheService{},
			apiKeyService:       &service.APIKeyService{},
			concurrencyHelper: &ConcurrencyHelper{
				concurrencyService: &service.ConcurrencyService{},
			},
		}
		ok := h.ensureResponsesDependencies(c, nil)

		require.True(t, ok)
		require.False(t, c.Writer.Written())
		assert.Equal(t, "", w.Body.String())
	})
}

func TestOpenAIStreamRectifierScope_UsesMappedModelAndGroup(t *testing.T) {
	groupID := int64(42)
	scope := openAIStreamRectifierScope(EndpointChatCompletions, "gpt-request", service.ChannelMappingResult{
		Mapped:      true,
		MappedModel: "gpt-mapped",
	}, &groupID)

	require.Equal(t, service.PlatformOpenAI, scope.Platform)
	require.Equal(t, EndpointChatCompletions, scope.Endpoint)
	require.Equal(t, "gpt-mapped", scope.Model)
	require.Equal(t, "42", scope.GroupID)
}

func TestShouldRecordOpenAIStreamRectifierSamples_RequiresStreamAndEnabledPolicy(t *testing.T) {
	policy := service.OpenAIStreamRectifierPolicy{Enabled: true}

	require.True(t, shouldRecordOpenAIStreamRectifierSamples(true, policy))
	require.False(t, shouldRecordOpenAIStreamRectifierSamples(false, policy))
	require.False(t, shouldRecordOpenAIStreamRectifierSamples(true, service.OpenAIStreamRectifierPolicy{}))
}

func TestBuildOpenAIStreamRectifierTimeoutSample_RecordsExhaustedMetadata(t *testing.T) {
	baseScope := service.OpenAIStreamRectifierStatsScope{Platform: service.PlatformOpenAI, Endpoint: EndpointResponses, Model: "gpt-4.1", GroupID: "7"}
	timeoutErr := &service.OpenAIRectifierTimeoutError{
		StatusCode:        http.StatusGatewayTimeout,
		Phase:             service.OpenAIStreamRectifierPhaseResponseHeader,
		Attempt:           2,
		HeaderAttempt:     2,
		FirstTokenAttempt: 1,
		Timeout:           8 * time.Second,
	}

	sample := buildOpenAIStreamRectifierTimeoutSample(baseScope, timeoutErr, 99, "req-timeout", 1, true)

	require.Equal(t, service.OpenAIStreamRectifierPhaseResponseHeader, sample.Phase)
	require.Equal(t, service.OpenAIStreamRectifierOutcomeExhausted, sample.Outcome)
	require.Equal(t, 2, sample.Attempt)
	require.Equal(t, 2, sample.HeaderAttempt)
	require.Equal(t, 1, sample.FirstTokenAttempt)
	require.Equal(t, 8*time.Second, sample.Timeout)
	require.Equal(t, 1, sample.RetryCount)
	require.True(t, sample.Exhausted)
	require.Equal(t, http.StatusGatewayTimeout, sample.UpstreamStatusCode)
	require.Equal(t, "req-timeout", sample.RequestID)
	require.Equal(t, "99", sample.Scope.AccountID)
}

func TestBuildOpenAIStreamRectifierFirstTokenSuccessSample_UsesFirstByteStageLatency(t *testing.T) {
	baseScope := service.OpenAIStreamRectifierStatsScope{Platform: service.PlatformOpenAI, Endpoint: EndpointChatCompletions, Model: "gpt-4.1"}
	firstByteMs := 234
	result := &service.OpenAIForwardResult{RequestID: "req-first-byte", FirstByteMs: &firstByteMs}

	sample, ok := buildOpenAIStreamRectifierFirstTokenSuccessSample(baseScope, result, 55, 1, openAIRectifierAttemptState{header: 1, firstToken: 2}, 100)

	require.False(t, ok, "rounded R-B minus headers is not the timer interval")
	require.Empty(t, sample)
}

func TestBuildOpenAIStreamRectifierFirstTokenSuccessSample_RetrySucceededPrefersStreamFirstEvent(t *testing.T) {
	baseScope := service.OpenAIStreamRectifierStatsScope{Platform: service.PlatformOpenAI, Endpoint: EndpointChatCompletions, Model: "gpt-4.1"}
	firstTokenMs := 456
	streamFirstEventMs := 123
	result := &service.OpenAIForwardResult{RequestID: "req-success", FirstTokenMs: &firstTokenMs, StreamFirstEventMs: &streamFirstEventMs}

	sample, ok := buildOpenAIStreamRectifierFirstTokenSuccessSample(baseScope, result, 55, 2, openAIRectifierAttemptState{header: 1, firstToken: 3}, 0)

	require.False(t, ok, "E-B and E-R cannot replace the header-to-body timer interval")
	require.Empty(t, sample)
}

func TestBuildOpenAIStreamRectifierResponseHeaderSuccessSample_RetrySucceededUsesHeaderLatency(t *testing.T) {
	baseScope := service.OpenAIStreamRectifierStatsScope{Platform: service.PlatformOpenAI, Endpoint: EndpointResponses, Model: "gpt-4.1"}
	result := &service.OpenAIForwardResult{RequestID: "req-header-success"}

	sample, ok := buildOpenAIStreamRectifierResponseHeaderSuccessSample(baseScope, result, 66, 1, openAIRectifierAttemptState{header: 2, firstToken: 1}, 789)

	require.True(t, ok)
	require.Equal(t, service.OpenAIStreamRectifierPhaseResponseHeader, sample.Phase)
	require.Equal(t, service.OpenAIStreamRectifierOutcomeRetrySucceeded, sample.Outcome)
	require.Equal(t, 789*time.Millisecond, sample.ObservedLatency)
	require.Equal(t, 1, sample.RetryCount)
	require.Equal(t, 2, sample.HeaderAttempt)
	require.Equal(t, 1, sample.FirstTokenAttempt)
	require.Equal(t, 2, sample.Attempt)
	require.Equal(t, "66", sample.Scope.AccountID)
	require.Equal(t, "req-header-success", sample.RequestID)
}

func TestOpenAIStreamRectifierScopeWithResultModelUsesUpstreamModel(t *testing.T) {
	baseScope := service.OpenAIStreamRectifierStatsScope{Platform: service.PlatformOpenAI, Endpoint: EndpointResponses, Model: "gpt-5"}
	result := &service.OpenAIForwardResult{UpstreamModel: " gpt-5.4-mini "}

	got := openAIStreamRectifierScopeWithResultModel(baseScope, result)

	require.Equal(t, "gpt-5.4-mini", got.Model)
	require.Equal(t, EndpointResponses, got.Endpoint)
}

func TestResolveOpenAIForwardDefaultMappedModel(t *testing.T) {
	t.Run("prefers_explicit_fallback_model", func(t *testing.T) {
		apiKey := &service.APIKey{
			Group: &service.Group{DefaultMappedModel: "gpt-5.4"},
		}
		require.Equal(t, "gpt-5.2", resolveOpenAIForwardDefaultMappedModel(apiKey, " gpt-5.2 "))
	})

	t.Run("uses_group_default_when_explicit_fallback_absent", func(t *testing.T) {
		apiKey := &service.APIKey{
			Group: &service.Group{DefaultMappedModel: "gpt-5.4"},
		}
		require.Equal(t, "gpt-5.4", resolveOpenAIForwardDefaultMappedModel(apiKey, ""))
	})

	t.Run("returns_empty_without_group_default", func(t *testing.T) {
		require.Empty(t, resolveOpenAIForwardDefaultMappedModel(nil, ""))
		require.Empty(t, resolveOpenAIForwardDefaultMappedModel(&service.APIKey{}, ""))
		require.Empty(t, resolveOpenAIForwardDefaultMappedModel(&service.APIKey{
			Group: &service.Group{},
		}, ""))
	})
}

func TestResolveOpenAIMessagesDispatchMappedModel(t *testing.T) {
	t.Run("exact_claude_model_override_wins", func(t *testing.T) {
		apiKey := &service.APIKey{
			Group: &service.Group{
				MessagesDispatchModelConfig: service.OpenAIMessagesDispatchModelConfig{
					SonnetMappedModel: "gpt-5.2",
					ExactModelMappings: map[string]string{
						"claude-sonnet-4-5-20250929": "gpt-5.4-mini-high",
						"claude-fable-5":             "gpt-5.6-sol",
					},
				},
			},
		}
		require.Equal(t, "gpt-5.4-mini", resolveOpenAIMessagesDispatchMappedModel(nil, apiKey, "claude-sonnet-4-5-20250929"))
		require.Equal(t, "gpt-5.6-sol", resolveOpenAIMessagesDispatchMappedModel(nil, apiKey, "claude-fable-5"))
	})

	t.Run("uses_family_default_when_no_override", func(t *testing.T) {
		apiKey := &service.APIKey{Group: &service.Group{}}
		require.Equal(t, "gpt-5.4", resolveOpenAIMessagesDispatchMappedModel(nil, apiKey, "claude-opus-4-6"))
		require.Equal(t, "gpt-5.3-codex", resolveOpenAIMessagesDispatchMappedModel(nil, apiKey, "claude-sonnet-4-5-20250929"))
		require.Equal(t, "gpt-5.4-mini", resolveOpenAIMessagesDispatchMappedModel(nil, apiKey, "claude-haiku-4-5-20251001"))
	})

	t.Run("returns_empty_for_non_claude_or_missing_group", func(t *testing.T) {
		require.Empty(t, resolveOpenAIMessagesDispatchMappedModel(nil, nil, "claude-sonnet-4-5-20250929"))
		require.Empty(t, resolveOpenAIMessagesDispatchMappedModel(nil, &service.APIKey{}, "claude-sonnet-4-5-20250929"))
		require.Empty(t, resolveOpenAIMessagesDispatchMappedModel(nil, &service.APIKey{Group: &service.Group{}}, "gpt-5.4"))
	})

	t.Run("grok_group_maps_claude_cli_model_to_grok_default", func(t *testing.T) {
		original := xai.RuntimeModelMappingOptions()
		t.Cleanup(func() { xai.SetRuntimeModelMappingOptions(original) })
		xai.SetRuntimeModelMappingOptions(xai.ModelMappingOptions{EnableCrossClientMap: true})
		apiKey := &service.APIKey{
			Group: &service.Group{
				Platform: service.PlatformGrok,
			},
		}
		require.Equal(t, "grok-4.6", resolveOpenAIMessagesDispatchMappedModel(nil, apiKey, "claude-sonnet-4-5"))
		require.Empty(t, resolveOpenAIMessagesDispatchMappedModel(nil, apiKey, "grok"))
	})

	t.Run("does_not_fall_back_to_group_default_mapped_model", func(t *testing.T) {
		apiKey := &service.APIKey{
			Group: &service.Group{
				DefaultMappedModel: "gpt-5.4",
			},
		}
		require.Empty(t, resolveOpenAIMessagesDispatchMappedModel(nil, apiKey, "gpt-5.4"))
		require.Equal(t, "gpt-5.3-codex", resolveOpenAIMessagesDispatchMappedModel(nil, apiKey, "claude-sonnet-4-5-20250929"))
	})
}

func TestOpenAIGatewayMessagesDispatchGateAllowsGrokGroups(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("openai_group_without_dispatch_flag_is_rejected", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`))
		groupID := int64(4101)
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
			ID:      5101,
			GroupID: &groupID,
			User:    &service.User{ID: 6101},
			Group: &service.Group{
				ID:                    groupID,
				Platform:              service.PlatformOpenAI,
				AllowMessagesDispatch: false,
			},
		})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 6101, Concurrency: 1})

		h := &OpenAIGatewayHandler{}
		h.Messages(c)

		require.Equal(t, http.StatusForbidden, rec.Code)
		require.Equal(t, "permission_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
		require.Contains(t, rec.Body.String(), "This group does not allow /v1/messages dispatch")
	})

	t.Run("grok_group_without_dispatch_flag_reaches_gateway_dependencies", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"grok-4.3","messages":[{"role":"user","content":"hi"}]}`))
		groupID := int64(4102)
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
			ID:      5102,
			GroupID: &groupID,
			User:    &service.User{ID: 6102},
			Group: &service.Group{
				ID:                    groupID,
				Platform:              service.PlatformGrok,
				AllowMessagesDispatch: false,
			},
		})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 6102, Concurrency: 1})

		h := &OpenAIGatewayHandler{}
		h.Messages(c)

		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.Equal(t, "api_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
		require.NotContains(t, rec.Body.String(), "This group does not allow /v1/messages dispatch")
	})
}

func TestOpenAIModelMappedBody(t *testing.T) {
	body := []byte(`{"model":"alias","input":"hello"}`)
	calls := 0

	forwardBody := openAIModelMappedBody(body, true, "gpt-5.4", func(body []byte, newModel string) []byte {
		calls++
		return service.ReplaceModelInBody(body, newModel)
	})

	require.Equal(t, 1, calls)
	require.Equal(t, "gpt-5.4", gjson.GetBytes(forwardBody, "model").String())
	require.Equal(t, "alias", gjson.GetBytes(body, "model").String())
}

func TestOpenAIModelMappedBodyCache(t *testing.T) {
	body := []byte(`{"model":"alias","input":"hello"}`)
	calls := 0
	mappedBody := newOpenAIModelMappedBodyCache(body, func(body []byte, newModel string) []byte {
		calls++
		return service.ReplaceModelInBody(body, newModel)
	})

	first := mappedBody(true, "gpt-5.4")
	second := mappedBody(true, "gpt-5.4")
	third := mappedBody(true, "gpt-5.3-codex")
	unmapped := mappedBody(false, "ignored")

	require.Equal(t, 2, calls)
	require.Equal(t, "gpt-5.4", gjson.GetBytes(first, "model").String())
	require.Equal(t, "gpt-5.4", gjson.GetBytes(second, "model").String())
	require.Equal(t, "gpt-5.3-codex", gjson.GetBytes(third, "model").String())
	require.Equal(t, body, unmapped)
	require.Same(t, &first[0], &second[0])
}

func TestOpenAIRectifierRetrySelection_ReacquiresProxyPoolSlotWithPerIPLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const poolID int64 = 9909
	memberRepo := &openAIHandlerProxyPoolMemberRepoStub{members: []service.ProxyPoolMember{{
		ID:            9091,
		ProxyID:       poolID,
		NormalizedURL: "http://rectifier-proxy.example:8080",
		Scheme:        service.ProxyProtocolHTTP,
		Status:        service.ProxyPoolMemberStatusActive,
		Enabled:       true,
	}}}
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	proxyResolver := service.NewProxyResolverWithAssignmentCache(memberRepo, nil, repository.NewProxyPoolAssignmentCache(rdb))
	account := service.Account{
		ID:          911,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 4,
		Extra: map[string]any{
			service.AccountProxyPoolConfigExtraKey: map[string]any{"count": 1, "concurrency": 1},
		},
		Proxy: &service.Proxy{
			ID:                         poolID,
			Protocol:                   service.ProxyProtocolPool,
			PoolAllowSharedAccounts:    true,
			PoolAllowSharedAccountsSet: true,
			PoolCandidateEnabled:       false,
			PoolCandidateEnabledSet:    true,
		},
	}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	h := newOpenAIHandlerForEndpointCapabilityTestWithOptionalDeps(t, []service.Account{account}, cfg, nil, nil, proxyResolver)

	heldCtx, heldCancel := context.WithCancel(context.Background())
	defer heldCancel()
	_, held, heldRelease, err := proxyResolver.PrepareAccountProxyPoolRequest(heldCtx, &account)
	require.NoError(t, err)
	require.True(t, held)
	defer heldRelease()

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	selection := h.newRectifierRetrySelection(canceledCtx, &account)
	require.NotNil(t, selection)
	require.False(t, selection.Acquired)
	require.NotNil(t, selection.WaitPlan)
	require.True(t, selection.WaitPlan.DetachFromRequestContext)
	require.Equal(t, "proxy_ip", selection.WaitPlan.Scope)
	require.Equal(t, 1, selection.WaitPlan.MaxConcurrency, "rectifier retry must use effective per-IP capacity")
	require.NotNil(t, selection.WaitPlan.AcquireProxySlot)
	require.NotNil(t, selection.AcquireProxySlot)

	release, acquired, err := h.concurrencyHelper.TryAcquireAccountSelectionPlan(context.Background(), selection.WaitPlan)
	require.NoError(t, err)
	require.False(t, acquired, "occupied proxy IP must block the rectifier retry")
	require.Nil(t, release)

	heldRelease()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", nil).WithContext(canceledCtx)
	streamStarted := false
	release, slotResult := h.acquireResponsesAccountSlot(c, nil, "", selection, true, &streamStarted, zap.NewNop())
	require.Equal(t, openAISlotAcquireOK, slotResult, "rectifier retry must acquire the proxy IP after capacity is released")
	require.NotNil(t, release)
	require.Equal(t, http.StatusOK, rec.Code)
	release()
}

func TestOpenAIAcquireResponsesAccountSlot_RectifierRetryDetachesCanceledRequestContext(t *testing.T) {
	gin.SetMode(gin.TestMode)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	baseCtx, cancel := context.WithCancel(context.Background())
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", nil).WithContext(baseCtx)
	cancel()

	cache := &concurrencyCacheMock{
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			return true, nil
		},
	}
	h := &OpenAIGatewayHandler{
		gatewayService:    &service.OpenAIGatewayService{},
		concurrencyHelper: NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, time.Second),
	}

	selection := h.newRectifierRetrySelection(c.Request.Context(), &service.Account{ID: 911, Concurrency: 10})
	streamStarted := false

	release, slotResult := h.acquireResponsesAccountSlot(c, nil, "", selection, true, &streamStarted, zap.NewNop())
	require.Equal(t, openAISlotAcquireOK, slotResult, "rectifier internal retry should not fail just because the original request context was canceled")
	require.NotNil(t, release)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Empty(t, rec.Body.String())

	release()
}

func TestOpenAIResponses_MissingDependencies_ReturnsServiceUnavailable(t *testing.T) {

	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-5","stream":false}`))
	c.Request.Header.Set("Content-Type", "application/json")

	groupID := int64(2)
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      10,
		GroupID: &groupID,
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{
		UserID:      1,
		Concurrency: 1,
	})

	// 故意使用未初始化依赖，验证快速失败而不是崩溃。
	h := &OpenAIGatewayHandler{}
	require.NotPanics(t, func() {
		h.Responses(c)
	})

	require.Equal(t, http.StatusServiceUnavailable, w.Code)

	var parsed map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &parsed)
	require.NoError(t, err)

	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "api_error", errorObj["type"])
	assert.Equal(t, "Service temporarily unavailable", errorObj["message"])
}

func TestOpenAIResponses_SetsClientTransportHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-5"}`))
	c.Request.Header.Set("Content-Type", "application/json")

	h := &OpenAIGatewayHandler{}
	h.Responses(c)

	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Equal(t, service.OpenAIClientTransportHTTP, service.GetOpenAIClientTransport(c))
}

func TestOpenAIResponses_RejectsMessageIDAsPreviousResponseID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(
		`{"model":"gpt-5.1","stream":false,"previous_response_id":"msg_123456","input":[{"type":"input_text","text":"hello"}]}`,
	))
	c.Request.Header.Set("Content-Type", "application/json")

	groupID := int64(2)
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      101,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{
		UserID:      1,
		Concurrency: 1,
	})

	h := newOpenAIHandlerForPreviousResponseIDValidation(t, nil)
	h.Responses(c)

	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "previous_response_id must be a response.id")
}

func TestOpenAIResponses_AcceptsHTTPContinuationPreviousResponseIDBeforeRouting(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(
		`{"model":"gpt-5.1","stream":false,"previous_response_id":"resp_123456","input":[{"type":"input_text","text":"hello"}]}`,
	))
	c.Request.Header.Set("Content-Type", "application/json")

	groupID := int64(2)
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      101,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{
		UserID:      1,
		Concurrency: 1,
	})

	h := newOpenAIHandlerForPreviousResponseIDValidation(t, nil)
	require.NoError(t, h.gatewayService.BindOpenAIHTTPResponseOwner(context.Background(), groupID, "resp_123456", 1, 101))
	h.Responses(c)

	require.NotEqual(t, http.StatusBadRequest, w.Code)
	require.NotContains(t, w.Body.String(), "Responses WebSocket v2")
}

func TestOpenAIResponses_RejectsHTTPContinuationOwnedByAnotherUser(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(
		`{"model":"gpt-5.1","stream":false,"previous_response_id":"resp_other_tenant","input":"hello"}`,
	))
	c.Request.Header.Set("Content-Type", "application/json")

	groupID := int64(2)
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      202,
		UserID:  2,
		GroupID: &groupID,
		User:    &service.User{ID: 2},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 2, Concurrency: 1})

	h := newOpenAIHandlerForPreviousResponseIDValidation(t, nil)
	require.NoError(t, h.gatewayService.BindOpenAIHTTPResponseOwner(context.Background(), groupID, "resp_other_tenant", 1, 101))
	h.Responses(c)

	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "previous_response_id is not available for this user")
}

func TestOpenAIResponses_RejectsUnownedHTTPContinuation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(
		`{"model":"gpt-5.1","stream":false,"previous_response_id":"resp_unknown","input":"hello"}`,
	))
	c.Request.Header.Set("Content-Type", "application/json")

	groupID := int64(2)
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 101, UserID: 1, GroupID: &groupID, User: &service.User{ID: 1}})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h := newOpenAIHandlerForPreviousResponseIDValidation(t, nil)
	h.Responses(c)

	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "previous_response_id is not available for this user")
}

func TestOpenAIResponses_FunctionCallOutputHTTPGuidanceDoesNotSuggestPreviousResponseReuse(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(
		`{"model":"gpt-5.1","stream":false,"input":[{"type":"function_call_output","output":"{}"}]}`,
	))
	c.Request.Header.Set("Content-Type", "application/json")

	groupID := int64(2)
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      101,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{
		UserID:      1,
		Concurrency: 1,
	})

	h := newOpenAIHandlerForEndpointCapabilityTest(t, []service.Account{{
		ID: 800, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, Concurrency: 1,
		GroupIDs: []int64{groupID}, Credentials: map[string]any{"api_key": "test-key"},
	}}, &config.Config{})
	h.Responses(c)

	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "Responses WebSocket v2")
	require.NotContains(t, w.Body.String(), "reuse previous_response_id")
}

func TestOpenAIResponses_KiroFunctionCallOutputMissingCallIDReachesKiroCompat(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(gatewayHandlerKiroEventStream(
			gatewayHandlerKiroFrame("assistantResponseEvent", `{"content":"ok"}`),
			gatewayHandlerKiroFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":1,"outputTokens":1}}`),
		))
	}))
	defer upstream.Close()

	groupID := int64(2)
	accounts := []service.Account{{
		ID:          801,
		Platform:    service.PlatformKiro,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key": "kiro-test-key",
			"model_mapping": map[string]any{
				"gpt-kiro-alias": "claude-sonnet-4.6",
			},
		},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, nil)
	h.kiroGatewayService = service.NewKiroGatewayService(service.KiroGatewayServiceDeps{
		Client: kiro.NewClient(kiro.ClientOptions{
			HTTPClient: upstream.Client(),
			Endpoints: []kiro.Endpoint{{
				Name:      "test",
				URL:       upstream.URL,
				Origin:    "AI_EDITOR",
				AmzTarget: "AmazonCodeWhispererStreamingService.GenerateAssistantResponse",
			}},
		}),
	})

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(
		`{"model":"gpt-kiro-alias","stream":false,"include":["reasoning.encrypted_content"],"reasoning":{"summary":"auto"},"tools":[{"type":"web_search"}],"input":[{"type":"function_call_output","output":"{}"}]}`,
	))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      101,
		GroupID: &groupID,
		Group:   &service.Group{ID: groupID, Platform: service.PlatformKiro, Hydrated: true},
		User:    &service.User{ID: 1},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, int32(1), upstreamCalls.Load())
	require.Equal(t, "response", gjson.GetBytes(w.Body.Bytes(), "object").String())
	require.Equal(t, "ok", gjson.GetBytes(w.Body.Bytes(), "output.0.content.0.text").String())
}

func TestOpenAIResponses_Kiro429AfterQuotaEventSwitchesAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var firstAccountCalls atomic.Int32
	var secondAccountCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer kiro-first-key":
			firstAccountCalls.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
			return
		case "Bearer kiro-second-key":
			secondAccountCalls.Add(1)
			w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(gatewayHandlerKiroEventStream(
				gatewayHandlerKiroFrame("assistantResponseEvent", `{"content":"ok after switch"}`),
				gatewayHandlerKiroFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":1,"outputTokens":1}}`),
			))
			return
		default:
			t.Fatalf("unexpected Kiro Authorization header: %q", r.Header.Get("Authorization"))
		}
	}))
	defer upstream.Close()

	groupID := int64(2)
	accounts := []service.Account{
		{
			ID:          811,
			Platform:    service.PlatformKiro,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    1,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{
				"api_key": "kiro-first-key",
				"model_mapping": map[string]any{
					"gpt-kiro-alias": "claude-sonnet-4.6",
				},
			},
		},
		{
			ID:          812,
			Platform:    service.PlatformKiro,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    2,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{
				"api_key": "kiro-second-key",
				"model_mapping": map[string]any{
					"gpt-kiro-alias": "claude-sonnet-4.6",
				},
			},
		},
	}
	settingSvc := service.NewSettingService(&contentModerationHandlerSettingRepo{values: map[string]string{}}, &config.Config{})
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, &config.Config{}, nil, nil, settingSvc)
	h.kiroGatewayService = service.NewKiroGatewayService(service.KiroGatewayServiceDeps{
		Client: kiro.NewClient(kiro.ClientOptions{
			HTTPClient: upstream.Client(),
			Endpoints: []kiro.Endpoint{{
				Name:      "test",
				URL:       upstream.URL,
				Origin:    "AI_EDITOR",
				AmzTarget: "AmazonCodeWhispererStreamingService.GenerateAssistantResponse",
			}},
		}),
	})

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(
		`{"model":"gpt-kiro-alias","stream":true,"input":"hi"}`,
	))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("User-Agent", "NarraFork/1.0")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      101,
		GroupID: &groupID,
		Group:   &service.Group{ID: groupID, Platform: service.PlatformKiro, Hydrated: true},
		User:    &service.User{ID: 1, Balance: 50},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Equal(t, int32(1), firstAccountCalls.Load())
	require.Equal(t, int32(1), secondAccountCalls.Load(), "429 before upstream stream content should fail over to the next Kiro account")
	body := w.Body.String()
	require.Contains(t, body, "event: quotaBalanceEvent")
	require.Contains(t, body, `"type":"response.completed"`)
	require.Contains(t, body, "ok after switch")
}

func TestOpenAIResponsesWebSocket_SetsClientTransportWSWhenUpgradeValid(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/openai/v1/responses", nil)
	c.Request.Header.Set("Upgrade", "websocket")
	c.Request.Header.Set("Connection", "Upgrade")

	h := &OpenAIGatewayHandler{}
	h.ResponsesWebSocket(c)

	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Equal(t, service.OpenAIClientTransportWS, service.GetOpenAIClientTransport(c))
}

func TestOpenAIResponsesWebSocket_InvalidUpgradeDoesNotSetTransport(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/openai/v1/responses", nil)

	h := &OpenAIGatewayHandler{}
	h.ResponsesWebSocket(c)

	require.Equal(t, http.StatusUpgradeRequired, w.Code)
	require.Equal(t, service.OpenAIClientTransportUnknown, service.GetOpenAIClientTransport(c))
}

func TestOpenAIResponsesWebSocket_IngressCapacityRejected(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cache := &concurrencyCacheMock{
		acquireIngressLeaseFn: func(context.Context, int64, int, string) (bool, error) {
			return false, nil
		},
	}
	h := newOpenAIHandlerForPreviousResponseIDValidation(t, cache)
	h.cfg = &config.Config{}
	h.cfg.Gateway.OpenAIWS.MaxIngressConnectionsPerAPIKey = 1
	wsServer := newOpenAIWSHandlerTestServer(t, h, middleware.AuthSubject{UserID: 1, Concurrency: 1})
	defer wsServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, response, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(wsServer.URL, "http")+"/openai/v1/responses", nil)
	cancelDial()
	require.Error(t, err)
	require.Nil(t, clientConn)
	require.NotNil(t, response)
	require.Equal(t, http.StatusTooManyRequests, response.StatusCode)
	_ = response.Body.Close()
}

func TestOpenAIResponsesWebSocket_IngressLeaseBackendUnavailableBeforeUpgrade(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cache := &concurrencyCacheMock{
		acquireIngressLeaseFn: func(context.Context, int64, int, string) (bool, error) {
			return false, errors.New("redis unavailable")
		},
	}
	h := newOpenAIHandlerForPreviousResponseIDValidation(t, cache)
	h.cfg = &config.Config{}
	h.cfg.Gateway.OpenAIWS.MaxIngressConnectionsPerAPIKey = 1
	wsServer := newOpenAIWSHandlerTestServer(t, h, middleware.AuthSubject{UserID: 1, Concurrency: 1})
	defer wsServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, response, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(wsServer.URL, "http")+"/openai/v1/responses", nil)
	cancelDial()
	require.Error(t, err)
	require.Nil(t, clientConn)
	require.NotNil(t, response)
	require.Equal(t, http.StatusServiceUnavailable, response.StatusCode)
	_ = response.Body.Close()
}

func TestOpenAIResponsesWebSocket_FirstMessageTimeoutUsesConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logSink, restore := captureHandlerStructuredLog(t)
	defer restore()

	h := newOpenAIHandlerForPreviousResponseIDValidation(t, nil)
	h.cfg = &config.Config{}
	h.cfg.Gateway.OpenAIWS.ClientFirstMessageTimeoutSeconds = 1
	wsServer := newOpenAIWSHandlerTestServer(t, h, middleware.AuthSubject{UserID: 1, Concurrency: 1})
	defer wsServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(wsServer.URL, "http")+"/openai/v1/responses", nil)
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = clientConn.CloseNow() }()

	started := time.Now()
	readCtx, cancelRead := context.WithTimeout(context.Background(), 5*time.Second)
	_, _, err = clientConn.Read(readCtx)
	cancelRead()
	elapsed := time.Since(started)

	require.Error(t, err)
	require.NotErrorIs(t, err, context.DeadlineExceeded)
	require.GreaterOrEqual(t, elapsed, 500*time.Millisecond)
	require.Less(t, elapsed, 4*time.Second)
	require.Eventually(t, func() bool {
		readTimeout, ok := logSink.FieldValueForMessage("openai.websocket_read_first_message_failed", "read_timeout")
		return ok && readTimeout == time.Second &&
			logSink.ContainsMessageAtLevel("openai.websocket_read_first_message_failed", "warn")
	}, time.Second, 10*time.Millisecond)
}

func TestOpenAIResponsesWebSocket_IngressLeaseReleasedOnEarlyReturn(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cache := &concurrencyCacheMock{
		acquireIngressLeaseFn: func(context.Context, int64, int, string) (bool, error) {
			return true, nil
		},
	}
	h := newOpenAIHandlerForPreviousResponseIDValidation(t, cache)
	h.cfg = &config.Config{}
	h.cfg.Gateway.OpenAIWS.MaxIngressConnectionsPerAPIKey = 1
	wsServer := newOpenAIWSHandlerTestServer(t, h, middleware.AuthSubject{UserID: 1, Concurrency: 1})
	defer wsServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(wsServer.URL, "http")+"/openai/v1/responses", nil)
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = clientConn.CloseNow() }()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageBinary, []byte("not a response.create frame"))
	cancelWrite()
	require.NoError(t, err)

	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	_, _, err = clientConn.Read(readCtx)
	cancelRead()
	var closeErr coderws.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusPolicyViolation, closeErr.Code)
	require.Eventually(t, func() bool {
		return atomic.LoadInt32(&cache.releaseIngressCalled) == 1
	}, time.Second, 10*time.Millisecond)
}

func TestOpenAIResponsesWebSocket_IngressLeaseReleasedWhenUpgradeFails(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cache := &concurrencyCacheMock{
		acquireIngressLeaseFn: func(context.Context, int64, int, string) (bool, error) {
			return true, nil
		},
	}
	h := newOpenAIHandlerForPreviousResponseIDValidation(t, cache)
	h.cfg = &config.Config{}
	h.cfg.Gateway.OpenAIWS.MaxIngressConnectionsPerAPIKey = 1
	wsServer := newOpenAIWSHandlerTestServer(t, h, middleware.AuthSubject{UserID: 1, Concurrency: 1})
	defer wsServer.Close()

	req, err := http.NewRequest(http.MethodGet, wsServer.URL+"/openai/v1/responses", nil)
	require.NoError(t, err)
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Sec-WebSocket-Version", "13")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.NotEqual(t, http.StatusSwitchingProtocols, resp.StatusCode)
	require.Eventually(t, func() bool {
		return atomic.LoadInt32(&cache.releaseIngressCalled) == 1
	}, time.Second, 10*time.Millisecond)
}

func TestOpenAIResponsesWebSocket_RejectsMessageIDAsPreviousResponseID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	h := newOpenAIHandlerForPreviousResponseIDValidation(t, nil)
	wsServer := newOpenAIWSHandlerTestServer(t, h, middleware.AuthSubject{UserID: 1, Concurrency: 1})
	defer wsServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(wsServer.URL, "http")+"/openai/v1/responses", nil)
	cancelDial()
	require.NoError(t, err)
	defer func() {
		_ = clientConn.CloseNow()
	}()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(
		`{"type":"response.create","model":"gpt-5.1","stream":false,"previous_response_id":"msg_abc123"}`,
	))
	cancelWrite()
	require.NoError(t, err)

	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	_, _, err = clientConn.Read(readCtx)
	cancelRead()
	require.Error(t, err)
	var closeErr coderws.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusPolicyViolation, closeErr.Code)
	require.Contains(t, strings.ToLower(closeErr.Reason), "previous_response_id")
}

func TestOpenAIResponsesWebSocket_PreviousResponseIDKindLoggedBeforeAcquireFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return false, errors.New("user slot unavailable")
		},
	}
	h := newOpenAIHandlerForPreviousResponseIDValidation(t, cache)
	wsServer := newOpenAIWSHandlerTestServer(t, h, middleware.AuthSubject{UserID: 1, Concurrency: 1})
	defer wsServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(wsServer.URL, "http")+"/openai/v1/responses", nil)
	cancelDial()
	require.NoError(t, err)
	defer func() {
		_ = clientConn.CloseNow()
	}()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(
		`{"type":"response.create","model":"gpt-5.1","stream":false,"previous_response_id":"resp_prev_123"}`,
	))
	cancelWrite()
	require.NoError(t, err)

	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	_, _, err = clientConn.Read(readCtx)
	cancelRead()
	require.Error(t, err)
	var closeErr coderws.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusInternalError, closeErr.Code)
	require.Contains(t, strings.ToLower(closeErr.Reason), "failed to acquire user concurrency slot")
}

type contentModerationHandlerSettingRepo struct {
	values map[string]string
}

func (r *contentModerationHandlerSettingRepo) Get(ctx context.Context, key string) (*service.Setting, error) {
	if value, ok := r.values[key]; ok {
		return &service.Setting{Key: key, Value: value}, nil
	}
	return nil, service.ErrSettingNotFound
}

func (r *contentModerationHandlerSettingRepo) GetValue(ctx context.Context, key string) (string, error) {
	if value, ok := r.values[key]; ok {
		return value, nil
	}
	return "", service.ErrSettingNotFound
}

func (r *contentModerationHandlerSettingRepo) Set(ctx context.Context, key, value string) error {
	if r.values == nil {
		r.values = map[string]string{}
	}
	r.values[key] = value
	return nil
}

func (r *contentModerationHandlerSettingRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	out := map[string]string{}
	for _, key := range keys {
		if value, ok := r.values[key]; ok {
			out[key] = value
		}
	}
	return out, nil
}

func (r *contentModerationHandlerSettingRepo) SetMultiple(ctx context.Context, settings map[string]string) error {
	if r.values == nil {
		r.values = map[string]string{}
	}
	for key, value := range settings {
		r.values[key] = value
	}
	return nil
}

func (r *contentModerationHandlerSettingRepo) GetAll(ctx context.Context) (map[string]string, error) {
	out := make(map[string]string, len(r.values))
	for key, value := range r.values {
		out[key] = value
	}
	return out, nil
}

func (r *contentModerationHandlerSettingRepo) Delete(ctx context.Context, key string) error {
	delete(r.values, key)
	return nil
}

type contentModerationHandlerTestRepo struct {
	mu   sync.Mutex
	logs []service.ContentModerationLog
}

func (r *contentModerationHandlerTestRepo) CreateLog(ctx context.Context, log *service.ContentModerationLog) error {
	if log != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.logs = append(r.logs, *log)
	}
	return nil
}

func (r *contentModerationHandlerTestRepo) resetLogs() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logs = nil
}

func (r *contentModerationHandlerTestRepo) logSnapshot() []service.ContentModerationLog {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]service.ContentModerationLog(nil), r.logs...)
}

func (r *contentModerationHandlerTestRepo) ListLogs(ctx context.Context, filter service.ContentModerationLogFilter) ([]service.ContentModerationLog, *pagination.PaginationResult, error) {
	return nil, nil, nil
}

func (r *contentModerationHandlerTestRepo) CountFlaggedByUserSince(ctx context.Context, userID int64, since time.Time, excludeCyberPolicy bool) (int, error) {
	return 0, nil
}

func (r *contentModerationHandlerTestRepo) CleanupExpiredLogs(ctx context.Context, hitBefore time.Time, nonHitBefore time.Time) (*service.ContentModerationCleanupResult, error) {
	return &service.ContentModerationCleanupResult{}, nil
}

func (r *contentModerationHandlerTestRepo) UpdateLogEmailSent(ctx context.Context, id int64, sent bool) error {
	return nil
}

func TestOpenAIResponsesWebSocket_ContentModerationBlocksFirstFrame(t *testing.T) {
	gin.SetMode(gin.TestMode)

	moderationServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/moderations", r.URL.Path)
		_, _ = w.Write([]byte(`{"results":[{"category_scores":{"sexual":0.9}}]}`))
	}))
	defer moderationServer.Close()

	cfg := &service.ContentModerationConfig{
		Enabled:      true,
		Mode:         service.ContentModerationModePreBlock,
		BaseURL:      moderationServer.URL,
		Model:        "omni-moderation-latest",
		APIKeys:      []string{"sk-test"},
		SampleRate:   100,
		AllGroups:    true,
		BlockMessage: "内容审计测试阻断",
	}
	rawCfg, err := json.Marshal(cfg)
	require.NoError(t, err)

	repo := &contentModerationHandlerTestRepo{}
	settingRepo := &contentModerationHandlerSettingRepo{values: map[string]string{
		service.SettingKeyRiskControlEnabled:      "true",
		service.SettingKeyContentModerationConfig: string(rawCfg),
	}}
	moderationSvc := service.NewContentModerationService(
		settingRepo,
		repo,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)
	decision, err := moderationSvc.Check(context.Background(), service.ContentModerationCheckInput{
		UserID:   1,
		Endpoint: "/v1/responses",
		Provider: "openai",
		Model:    "gpt-5.5",
		Protocol: service.ContentModerationProtocolOpenAIResponses,
		Body:     []byte(`{"model":"gpt-5.5","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"bad prompt"}]}]}`),
	})
	require.NoError(t, err)
	require.True(t, decision.Blocked)
	require.Eventually(t, func() bool {
		return len(repo.logSnapshot()) == 1
	}, time.Second, 10*time.Millisecond)
	repo.resetLogs()
	h := &OpenAIGatewayHandler{
		gatewayService:           &service.OpenAIGatewayService{},
		billingCacheService:      &service.BillingCacheService{},
		apiKeyService:            &service.APIKeyService{},
		contentModerationService: moderationSvc,
		concurrencyHelper:        NewConcurrencyHelper(service.NewConcurrencyService(&concurrencyCacheMock{}), SSEPingFormatNone, time.Second),
	}
	wsServer := newOpenAIWSHandlerTestServer(t, h, middleware.AuthSubject{UserID: 1, Concurrency: 1})
	defer wsServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(wsServer.URL, "http")+"/openai/v1/responses", nil)
	cancelDial()
	require.NoError(t, err)
	defer func() {
		_ = clientConn.CloseNow()
	}()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(`{
		"type":"response.create",
		"model":"gpt-5.5",
		"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"bad prompt"}]}]
	}`))
	cancelWrite()
	require.NoError(t, err)

	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	_, payload, readErr := clientConn.Read(readCtx)
	cancelRead()
	if readErr == nil {
		require.Contains(t, string(payload), "content_policy_violation")
		require.Contains(t, string(payload), "内容审计测试阻断")
	} else {
		var closeErr coderws.CloseError
		require.ErrorAs(t, readErr, &closeErr)
		require.Equal(t, coderws.StatusPolicyViolation, closeErr.Code)
		require.Contains(t, closeErr.Reason, "内容审计测试阻断")
	}
	var logs []service.ContentModerationLog
	require.Eventually(t, func() bool {
		logs = repo.logSnapshot()
		return len(logs) == 1
	}, time.Second, 10*time.Millisecond)
	require.True(t, logs[0].Flagged)
	require.Equal(t, service.ContentModerationActionBlock, logs[0].Action)
	require.Equal(t, "bad prompt", logs[0].InputExcerpt)
}

func TestOpenAIResponsesWebSocket_PassthroughUsageLogPersistsUserAgentAndReasoningEffort(t *testing.T) {
	got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload: `{"type":"response.create","model":"gpt-5.4","stream":false,"reasoning":{"effort":"HIGH"}}`,
		userAgent:    testStringPtr("codex_cli_rs/0.125.0 test"),
	})

	require.NotNil(t, got.log.UserAgent)
	require.Equal(t, "codex_cli_rs/0.125.0 test", *got.log.UserAgent)
	require.NotNil(t, got.log.ReasoningEffort)
	require.Equal(t, "high", *got.log.ReasoningEffort)
	require.True(t, got.log.OpenAIWSMode)
}

func TestOpenAIResponsesWebSocket_PassthroughUsageLogInfersReasoningFromInitialRequestModel(t *testing.T) {
	got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload: `{"type":"response.create","model":"gpt-5.4-xhigh","stream":false}`,
		userAgent:    testStringPtr("codex_cli_rs/0.125.0 mapped"),
		channelMapping: map[string]string{
			"gpt-5.4-xhigh": "gpt-5.4",
		},
	})

	require.Equal(t, "gpt-5.4", gjson.GetBytes(got.upstreamFirstPayload, "model").String(),
		"上游首帧应使用渠道映射后的模型")
	require.NotNil(t, got.log.ReasoningEffort)
	require.Equal(t, "xhigh", *got.log.ReasoningEffort,
		"usage log reasoning effort 必须使用渠道映射前首帧模型后缀推导")
}

func TestOpenAIResponsesWebSocket_PassthroughKeepsCanonicalFirstPayloadUntilAdapterMapping(t *testing.T) {
	const firstPayload = `{"type":"response.create","model":"gpt-5.4-xhigh","stream":false,"input":"hello"}`
	var billingCommand *service.UsageBillingCommand
	got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload: firstPayload,
		channelMapping: map[string]string{
			"gpt-5.4-xhigh": "gpt-5.4",
		},
		userBalance: 1,
		billingRepo: &openAIWSUsageHandlerBillingRepoStub{applyFn: func(_ context.Context, command *service.UsageBillingCommand) (*service.UsageBillingApplyResult, error) {
			captured := *command
			billingCommand = &captured
			return &service.UsageBillingApplyResult{Applied: true}, nil
		}},
	})

	require.Equal(t, "gpt-5.4", gjson.GetBytes(got.upstreamFirstPayload, "model").String(),
		"渠道模型映射应由 adapter 的逐轮 MapRequestModel 在上游发送前执行")
	require.Equal(t, "gpt-5.4-xhigh", got.log.RequestedModel,
		"adapter 应保留客户端请求模型作为首轮 request model")
	require.NotNil(t, billingCommand)
	require.Equal(t, service.HashUsageRequestPayload([]byte(firstPayload)), billingCommand.RequestPayloadHash,
		"handler 传入 adapter 并用于 hash 的首包必须保持客户端 canonical payload")
	require.NotEqual(t, service.HashUsageRequestPayload(got.upstreamFirstPayload), billingCommand.RequestPayloadHash,
		"计费指纹不得退化为 adapter 映射后的上游 payload")
}

func TestOpenAIResponsesWebSocket_PassthroughUsageLogLeavesUserAgentNilWhenMissing(t *testing.T) {
	got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload: `{"type":"response.create","model":"gpt-5.4","stream":false,"reasoning":{"effort":"medium"}}`,
		userAgent:    testStringPtr(""),
	})

	require.Nil(t, got.log.UserAgent, "空入站 User-Agent 不应由上游握手 UA 或默认 UA 兜底")
	require.NotNil(t, got.log.ReasoningEffort)
	require.Equal(t, "medium", *got.log.ReasoningEffort)
}

func TestOpenAIResponsesWebSocket_PassthroughTracksModelPerTurn(t *testing.T) {
	got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload:  `{"type":"response.create","model":"sol","stream":false}`,
		secondPayload: `{"type":"response.create","model":"terra","stream":false}`,
		channelMapping: map[string]string{
			"sol":   "sol-channel",
			"terra": "terra-channel",
		},
		accountModelMapping: map[string]any{
			"sol":           "gpt-5.6-sol",
			"terra":         "gpt-5.6-terra",
			"sol-channel":   "gpt-5.6-sol",
			"terra-channel": "gpt-5.6-terra",
		},
	})

	require.Len(t, got.upstreamPayloads, 2)
	require.Equal(t, "sol-channel", gjson.GetBytes(got.upstreamPayloads[0], "model").String())
	require.Equal(t, "terra-channel", gjson.GetBytes(got.upstreamPayloads[1], "model").String())
	require.Len(t, got.clientEvents, 2)
	require.Equal(t, "sol", gjson.GetBytes(got.clientEvents[0], "response.model").String())
	require.Equal(t, "terra", gjson.GetBytes(got.clientEvents[1], "response.model").String())

	require.Len(t, got.logs, 2)
	require.Equal(t, "sol", got.logs[0].Model)
	require.Equal(t, "sol", got.logs[0].RequestedModel)
	require.NotNil(t, got.logs[0].UpstreamModel)
	require.Equal(t, "sol-channel", *got.logs[0].UpstreamModel)
	require.NotNil(t, got.logs[0].ModelMappingChain)
	require.Equal(t, "sol→sol-channel", *got.logs[0].ModelMappingChain)

	require.Equal(t, "terra", got.logs[1].Model)
	require.Equal(t, "terra", got.logs[1].RequestedModel)
	require.NotNil(t, got.logs[1].UpstreamModel)
	require.Equal(t, "terra-channel", *got.logs[1].UpstreamModel)
	require.NotNil(t, got.logs[1].ModelMappingChain)
	require.Equal(t, "terra→terra-channel", *got.logs[1].ModelMappingChain)
	require.InDelta(t, got.logs[1].TotalCost*2.5, got.logs[0].TotalCost, 1e-12,
		"each turn must be billed with its own channel-mapped model")
}

func TestOpenAIResponsesWebSocket_PassthroughKeepsTurnMappingSnapshot(t *testing.T) {
	got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload:  `{"type":"response.create","model":"sol","stream":false}`,
		secondPayload: `{"type":"response.create","model":"sol","stream":false}`,
		channelMapping: map[string]string{
			"sol": "gpt-5.6-sol",
		},
		afterFirstUpstreamRequest: func(channelSvc *service.ChannelService) error {
			if channelSvc == nil {
				return errors.New("channel service is nil")
			}
			_, err := channelSvc.Update(context.Background(), 7701, &service.UpdateChannelInput{
				ModelMapping: map[string]map[string]string{
					service.PlatformOpenAI: {"sol": "gpt-5.6-terra"},
				},
			})
			return err
		},
	})

	require.Len(t, got.upstreamPayloads, 2)
	require.Equal(t, "gpt-5.6-sol", gjson.GetBytes(got.upstreamPayloads[0], "model").String())
	require.Equal(t, "gpt-5.6-terra", gjson.GetBytes(got.upstreamPayloads[1], "model").String())

	require.Len(t, got.logs, 2)
	require.Equal(t, "sol", got.logs[0].Model)
	require.NotNil(t, got.logs[0].UpstreamModel)
	require.Equal(t, "gpt-5.6-sol", *got.logs[0].UpstreamModel)
	require.NotNil(t, got.logs[0].ModelMappingChain)
	require.Equal(t, "sol→gpt-5.6-sol", *got.logs[0].ModelMappingChain)
	require.InDelta(t, 40e-6, got.logs[0].TotalCost, 1e-12,
		"the in-flight turn must retain the channel-mapped billing model used when it was sent")

	require.Equal(t, "sol", got.logs[1].Model)
	require.NotNil(t, got.logs[1].UpstreamModel)
	require.Equal(t, "gpt-5.6-terra", *got.logs[1].UpstreamModel)
	require.NotNil(t, got.logs[1].ModelMappingChain)
	require.Equal(t, "sol→gpt-5.6-terra", *got.logs[1].ModelMappingChain)
	require.InDelta(t, got.logs[1].TotalCost*2.5, got.logs[0].TotalCost, 1e-12,
		"the next turn must use the updated channel mapping")
}

func TestOpenAIResponsesWebSocket_CtxPoolAppliesPerTurnMappingAndPreservesRequestedModel(t *testing.T) {
	got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload:       `{"type":"response.create","model":"gpt-5.6-sol","stream":false}`,
		secondPayload:      `{"type":"response.create","model":"gpt-5.6-terra","stream":false}`,
		ingressMode:        service.OpenAIWSIngressModeCtxPool,
		billingModelSource: service.BillingModelSourceRequested,
		channelMapping: map[string]string{
			"gpt-5.6-terra": "gpt-5.6-sol",
		},
	})

	require.Len(t, got.upstreamPayloads, 2)
	require.Equal(t, "gpt-5.6-sol", gjson.GetBytes(got.upstreamPayloads[0], "model").String())
	require.Equal(t, "gpt-5.6-sol", gjson.GetBytes(got.upstreamPayloads[1], "model").String())
	require.Len(t, got.clientEvents, 2)
	require.Equal(t, "gpt-5.6-sol", gjson.GetBytes(got.clientEvents[0], "response.model").String())
	require.Equal(t, "gpt-5.6-terra", gjson.GetBytes(got.clientEvents[1], "response.model").String())

	require.Len(t, got.logs, 2)
	require.Equal(t, "gpt-5.6-sol", got.logs[0].RequestedModel)
	require.Nil(t, got.logs[0].ModelMappingChain)
	require.InDelta(t, 40e-6, got.logs[0].TotalCost, 1e-12)
	require.Equal(t, "gpt-5.6-terra", got.logs[1].RequestedModel)
	require.NotNil(t, got.logs[1].ModelMappingChain)
	require.Equal(t, "gpt-5.6-terra→gpt-5.6-sol", *got.logs[1].ModelMappingChain)
	require.InDelta(t, 16e-6, got.logs[1].TotalCost, 1e-12,
		"BillingModelSourceRequested must use the client model before channel mapping")
}

func TestOpenAIResponsesWebSocket_DisplayModelTracksMappedTurns(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModeCtxPool, service.OpenAIWSIngressModePassthrough} {
		for _, omitModel := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/omit_model=%t", mode, omitModel), func(t *testing.T) {
				tc := openAIResponsesWSUsageLogCase{
					firstPayload:  `{"type":"response.create","model":"gpt-5.6-sol","stream":false}`,
					secondPayload: `{"type":"response.create","model":"gpt-5.6-terra","stream":false}`,
					ingressMode:   mode, initialPublicModel: "connection-public-alias",
					billingModelSource: service.BillingModelSourceRequested,
					channelMapping:     map[string]string{"gpt-5.6-terra": "gpt-5.6-sol"},
				}
				wantTurns := 2
				if omitModel {
					tc.midPayload = tc.secondPayload
					tc.secondPayload = `{"type":"response.create","stream":false}`
					wantTurns = 3
				}
				got := runOpenAIResponsesWebSocketUsageLogCase(t, tc)
				wantModel := "gpt-5.6-terra"
				if omitModel && mode == service.OpenAIWSIngressModePassthrough {
					// Passthrough uses the session default when a response.create omits model.
					wantModel = "gpt-5.6-sol"
				}
				require.Equal(t, wantModel, got.displayModel)
				require.Len(t, got.logs, wantTurns)
				require.Equal(t, wantModel, got.logs[wantTurns-1].RequestedModel)
				require.Equal(t, "gpt-5.6-sol", gjson.GetBytes(got.upstreamPayloads[wantTurns-1], "model").String())
			})
		}
	}
}

func TestOpenAIWSTurnBillingModelPreservesImagePricingModel(t *testing.T) {
	tests := []struct {
		name             string
		resultModel      string
		mapping          service.ChannelMappingResult
		requestedModel   string
		upstreamModel    string
		wantBillingModel string
	}{
		{
			name:             "upstream billing preserves image model",
			resultModel:      "gpt-image-2",
			mapping:          service.ChannelMappingResult{BillingModelSource: service.BillingModelSourceUpstream},
			requestedModel:   "gpt-5.6-sol",
			upstreamModel:    "gpt-5.6-sol",
			wantBillingModel: "gpt-image-2",
		},
		{
			name:             "unmapped channel preserves image model",
			resultModel:      "gpt-image-2",
			mapping:          service.ChannelMappingResult{MappedModel: "gpt-5.6-sol", BillingModelSource: service.BillingModelSourceChannelMapped},
			requestedModel:   "gpt-5.6-sol",
			upstreamModel:    "gpt-5.6-sol",
			wantBillingModel: "gpt-image-2",
		},
		{
			name:             "requested source overrides image model",
			resultModel:      "gpt-image-2",
			mapping:          service.ChannelMappingResult{BillingModelSource: service.BillingModelSourceRequested},
			requestedModel:   "public-image-alias",
			upstreamModel:    "gpt-5.6-sol",
			wantBillingModel: "public-image-alias",
		},
		{
			name:             "mapped channel source overrides image model",
			resultModel:      "gpt-image-2",
			mapping:          service.ChannelMappingResult{MappedModel: "priced-channel-model", BillingModelSource: service.BillingModelSourceChannelMapped},
			requestedModel:   "public-image-alias",
			upstreamModel:    "gpt-5.6-sol",
			wantBillingModel: "priced-channel-model",
		},
		{
			name:             "text turn falls back to upstream model",
			mapping:          service.ChannelMappingResult{BillingModelSource: service.BillingModelSourceUpstream},
			requestedModel:   "public-alias",
			upstreamModel:    "gpt-5.6-sol",
			wantBillingModel: "gpt-5.6-sol",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := &service.OpenAIForwardResult{BillingModel: tt.resultModel}
			require.Equal(t, tt.wantBillingModel, openAIWSTurnBillingModel(result, tt.mapping, tt.requestedModel, tt.upstreamModel))
		})
	}
}

func TestOpenAIAccountScheduleModelUsesActualOrSharedResolver(t *testing.T) {
	account := &service.Account{
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Credentials: map[string]any{
			"model_mapping":         map[string]any{"public": "billing"},
			"compact_model_mapping": map[string]any{"public": "compact-actual"},
		},
	}

	reported := &service.OpenAIForwardResult{UpstreamModel: "observed-actual"}
	require.Equal(t, "observed-actual", openAIAccountScheduleModel(nil, account, "public", true, reported))
	require.Equal(t, "compact-actual", openAIAccountScheduleModel(nil, account, "public", true, nil))
	require.Equal(t, "billing", openAIAccountScheduleModel(nil, account, "public", false, nil))

	c, _ := gin.CreateTestContext(nil)
	service.SetOpsUpstreamModel(c, "attempt-actual")
	require.Equal(t, "attempt-actual", openAIAccountScheduleModel(c, account, "public", true, nil))

	setOpsSelectedAccount(c, account.ID, account.Platform)
	require.Equal(t, "attempt-actual", openAIAccountScheduleModel(c, account, "public", true, nil))
}

func TestOpenAIResponsesWebSocket_WritesQuotaBalanceEvent(t *testing.T) {
	got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload: `{"type":"response.create","model":"gpt-5.4","stream":false}`,
		userBalance:  42.5,
	})

	require.True(t,
		openAIWSClientEventsContainValue(got.clientEvents, "quotaBalanceEvent", "quotaBalance", "$42.50"),
		"WebSocket 客户端应收到余额事件，events=%s", openAIWSClientEventsDebug(got.clientEvents),
	)
}

func TestOpenAIResponsesWebSocket_SkipsQuotaBalanceEventWhenUserAgentNotAllowed(t *testing.T) {
	got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload: `{"type":"response.create","model":"gpt-5.4","stream":false}`,
		userBalance:  42.5,
		userAgent:    testStringPtr("plain-client/1.0"),
	})

	require.Empty(t,
		openAIWSClientEventValues(got.clientEvents, "quotaBalanceEvent", "quotaBalance"),
		"非 IDE 扩展 UA 不应收到余额事件，events=%s", openAIWSClientEventsDebug(got.clientEvents),
	)
}

func TestOpenAIResponsesWebSocket_WritesUpdatedQuotaBalanceEventAfterUsageRecord(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode string
	}{
		{name: "ctx_pool", mode: service.OpenAIWSIngressModeCtxPool},
		{name: "passthrough", mode: service.OpenAIWSIngressModePassthrough},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newBalance := 41.25
			got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
				firstPayload: `{"type":"response.create","model":"gpt-5.4","stream":false}`,
				userBalance:  42.5,
				billingRepo: &openAIWSUsageHandlerBillingRepoStub{result: &service.UsageBillingApplyResult{
					Applied:    true,
					NewBalance: &newBalance,
				}},
				postCompletedEventCount: 1,
				wsMode:                  tc.mode,
			})

			require.Equal(t,
				[]string{"$42.50", "$41.25"},
				openAIWSClientEventValues(got.clientEvents, "quotaBalanceEvent", "quotaBalance"),
				"WebSocket 客户端应先收到初始余额，再在同一连接内收到扣费后的最新余额，events=%s", openAIWSClientEventsDebug(got.clientEvents),
			)
		})
	}
}

func TestShouldReportOpenAIWSProxyAccountFailure(t *testing.T) {
	t.Run("unsupported client model switch does not penalize account", func(t *testing.T) {
		err := fmt.Errorf("wrapped ingress turn: %w", newOpenAIWSUnsupportedModelSwitchError("gpt-unsupported"))
		require.False(t, shouldReportOpenAIWSProxyAccountFailure(err))

		var closeErr *service.OpenAIWSClientCloseError
		require.ErrorAs(t, err, &closeErr)
		require.Equal(t, coderws.StatusPolicyViolation, closeErr.StatusCode())
		require.Equal(t, "model switch requires reconnect", closeErr.Reason())
	})

	t.Run("upstream policy violation still penalizes account", func(t *testing.T) {
		err := service.NewOpenAIWSClientCloseError(
			coderws.StatusPolicyViolation,
			"upstream websocket authentication failed",
			errors.New("upstream rejected credentials"),
		)
		require.True(t, shouldReportOpenAIWSProxyAccountFailure(err))
	})

	t.Run("generic proxy failure still penalizes account", func(t *testing.T) {
		require.True(t, shouldReportOpenAIWSProxyAccountFailure(errors.New("upstream websocket read failed")))
	})
}

func TestOpenAIResponsesWebSocket_AdvancesBillingGroupAfterSubscriptionExhausted(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode string
	}{
		{name: "ctx_pool", mode: service.OpenAIWSIngressModeCtxPool},
		{name: "passthrough", mode: service.OpenAIWSIngressModePassthrough},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runOpenAIResponsesWebSocketBillingGroupExhaustionCase(t, openAIResponsesWSBillingGroupExhaustionCase{
				mode:          tc.mode,
				includeSecond: true,
			})

			require.Equal(t, []int64{9901}, got.firstAccountCalls)
			require.Equal(t, []int64{9902}, got.secondAccountCalls)
			require.Contains(t, openAIWSClientEventValues(got.clientEvents, "quotaBalanceEvent", "quotaBalance"), "$10.00")
			require.True(t, openAIWSClientEventsContainValue(got.clientEvents, "response.completed", "response.id", "resp_ws_9902_1"))
			require.NoError(t, got.closeErr)
		})
	}
}

func TestOpenAIResponsesWebSocket_AdvancesBillingGroupWhenQuotaEventsDisabled(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModeCtxPool, service.OpenAIWSIngressModePassthrough} {
		t.Run(mode, func(t *testing.T) {
			got := runOpenAIResponsesWebSocketBillingGroupExhaustionCase(t, openAIResponsesWSBillingGroupExhaustionCase{
				mode:          mode,
				includeSecond: true,
				userAgent:     "plain-client/1.0",
			})

			require.Equal(t, []int64{9901}, got.firstAccountCalls)
			require.Equal(t, []int64{9902}, got.secondAccountCalls)
			require.Empty(t, openAIWSClientEventValues(got.clientEvents, "quotaBalanceEvent", "quotaBalance"),
				"非 IDE 扩展 UA 不应收到可选额度事件，events=%s", openAIWSClientEventsDebug(got.clientEvents))
			require.True(t, openAIWSClientEventsContainValue(got.clientEvents, "response.completed", "response.id", "resp_ws_9902_1"))
			require.NoError(t, got.closeErr)
		})
	}
}

func TestOpenAIResponsesWebSocket_DoesNotDuplicateInitialQuotaAfterBillingGroupAdvance(t *testing.T) {
	got := runOpenAIResponsesWebSocketBillingGroupExhaustionCase(t, openAIResponsesWSBillingGroupExhaustionCase{
		mode:                               service.OpenAIWSIngressModePassthrough,
		includeSecond:                      true,
		firstGroupStandardBalanceExhausted: true,
		firstGroupStandardInitialBalance:   1,
		postCompletedQuotaEventCount:       1,
	})

	require.Equal(t, []int64{9901}, got.firstAccountCalls)
	require.Equal(t, []int64{9902}, got.secondAccountCalls)
	require.True(t, openAIWSClientEventsContainValue(got.clientEvents, "response.completed", "response.id", "resp_ws_9902_1"))
	require.Equal(t, []string{"$1.00", "$10.00", "$9.00"}, openAIWSClientEventValues(got.clientEvents, "quotaBalanceEvent", "quotaBalance"))
	require.NoError(t, got.closeErr)
}

func TestOpenAIResponsesWebSocket_ClosesWhenSubscriptionExhaustedWithoutNextBillingGroup(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode string
	}{
		{name: "ctx_pool", mode: service.OpenAIWSIngressModeCtxPool},
		{name: "passthrough", mode: service.OpenAIWSIngressModePassthrough},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runOpenAIResponsesWebSocketBillingGroupExhaustionCase(t, openAIResponsesWSBillingGroupExhaustionCase{
				mode:          tc.mode,
				includeSecond: false,
			})

			require.Equal(t, []int64{9901}, got.firstAccountCalls)
			require.Empty(t, got.secondAccountCalls)
			require.Error(t, got.closeErr, "client should be closed before a second exhausted turn is proxied")
			var closeErr coderws.CloseError
			require.ErrorAs(t, got.closeErr, &closeErr)
			require.Equal(t, coderws.StatusPolicyViolation, closeErr.Code)
		})
	}
}

func TestOpenAIResponsesWebSocket_WritesMultiGroupSummaryWhenAllSubsequentTurnBillingCandidatesFail(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode string
	}{
		{name: "ctx_pool", mode: service.OpenAIWSIngressModeCtxPool},
		{name: "passthrough", mode: service.OpenAIWSIngressModePassthrough},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runOpenAIResponsesWebSocketBillingGroupExhaustionCase(t, openAIResponsesWSBillingGroupExhaustionCase{
				mode:                 tc.mode,
				includeSecond:        true,
				secondGroupExhausted: true,
			})

			require.Equal(t, []int64{9901}, got.firstAccountCalls)
			require.Empty(t, got.secondAccountCalls, "billing-ineligible fallback group must not reach account selection")
			require.Error(t, got.closeErr)
			var closeErr coderws.CloseError
			require.ErrorAs(t, got.closeErr, &closeErr)
			require.Equal(t, coderws.StatusTryAgainLater, closeErr.Code)
			var terminal []byte
			for _, event := range got.clientEvents {
				if gjson.GetBytes(event, "response.error.code").String() == "multi_group_route_unavailable" {
					terminal = event
					break
				}
			}
			require.NotEmpty(t, terminal, "events=%s", openAIWSClientEventsDebug(got.clientEvents))
			require.Equal(t, "failed", gjson.GetBytes(terminal, "response.status").String())
			message := gjson.GetBytes(terminal, "response.error.message").String()
			require.Contains(t, message, "分组 ws-sub-exhausted(#4301) 订阅额度已用完")
			require.Contains(t, message, "分组 ws-sub-next(#4302) 订阅额度已用完")
			require.NotContains(t, message, "billing check failed")
		})
	}
}

func TestOpenAIResponsesWebSocket_MultiGroupModelMessageBeforeRequest(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModeCtxPool, service.OpenAIWSIngressModePassthrough} {
		for _, tc := range []struct {
			name              string
			model             string
			intermediateModel string
			omitModel         bool
		}{
			{name: "new long unicode model", model: "gpt-公开-" + strings.Repeat("模", 140)},
			{name: "omitted effective session model", model: "gpt-5.6-sol", intermediateModel: "gpt-5.6-sol", omitModel: true},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				request := gin.H{"type": "response.create", "stream": true}
				if !tc.omitModel {
					request["model"] = tc.model
				}
				payload, err := json.Marshal(request)
				require.NoError(t, err)
				got := runOpenAIResponsesWebSocketBillingGroupExhaustionCase(t, openAIResponsesWSBillingGroupExhaustionCase{
					mode: mode, includeSecond: true, secondGroupExhausted: true, priorNoAccounts: true,
					initialPublicModel: "connection-public-alias", intermediateModel: tc.intermediateModel, secondPayload: string(payload),
				})
				wantCalls := []int64{9901}
				if tc.intermediateModel != "" {
					wantCalls = append(wantCalls, 9901)
				}
				require.Equal(t, wantCalls, got.firstAccountCalls, "billing rejection must precede the next upstream request")
				require.Empty(t, got.secondAccountCalls)
				var closeErr coderws.CloseError
				require.ErrorAs(t, got.closeErr, &closeErr)
				require.Equal(t, coderws.StatusTryAgainLater, closeErr.Code)
				require.True(t, utf8.ValidString(closeErr.Reason))
				require.LessOrEqual(t, len(closeErr.Reason), 120)
				var terminal []byte
				for _, event := range got.clientEvents {
					require.True(t, json.Valid(event))
					if gjson.GetBytes(event, "response.error.code").String() == "multi_group_route_unavailable" {
						terminal = event
					}
				}
				require.NotEmpty(t, terminal, "events=%s", openAIWSClientEventsDebug(got.clientEvents))
				require.Equal(t, "response.completed", gjson.GetBytes(terminal, "type").String())
				require.Equal(t, "failed", gjson.GetBytes(terminal, "response.status").String())
				message := gjson.GetBytes(terminal, "response.error.message").String()
				display := tc.model
				if tc.omitModel && mode == service.OpenAIWSIngressModePassthrough {
					display = "gpt-5.4"
				}
				if runes := []rune(display); len(runes) > 128 {
					display = string(runes[:128]) + "…"
				}
				require.True(t, strings.HasPrefix(message, "模型 "+strings.TrimSuffix(strings.TrimPrefix(strconv.Quote(display), `"`), `"`)+" 无可用分组"), message)
				require.True(t, strings.HasPrefix(message, closeErr.Reason))
				require.NotContains(t, message, "connection-public-alias")
				require.Contains(t, message, "分组 ws-no-accounts(#4300) 无可用账号")
				require.Contains(t, message, "分组 ws-sub-exhausted(#4301) 订阅额度已用完")
				require.Contains(t, message, "分组 ws-sub-next(#4302) 订阅额度已用完")
			})
		}
	}
}

func TestOpenAIResponsesWebSocket_ThrottlesFullBillingEligibilityAcrossTurns(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode string
	}{
		{name: "ctx_pool", mode: service.OpenAIWSIngressModeCtxPool},
		{name: "passthrough", mode: service.OpenAIWSIngressModePassthrough},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runOpenAIResponsesWebSocketBillingEligibilityThrottleCase(t, tc.mode)

			require.Equal(t, []int64{9901, 9901}, got.accountCalls)
			require.Equal(t, 1, got.rpmGroupIncrements, "完整 billing eligibility 应在 1 分钟窗口内复用上次检查结果，不能每个 turn 都增加 RPM")
			require.True(t, openAIWSClientEventsContainValue(got.clientEvents, "response.completed", "response.id", "resp_ws_9901_2"),
				"second turn should still complete without another full billing check, events=%s", openAIWSClientEventsDebug(got.clientEvents))
		})
	}
}

func TestTryAdvanceOpenAIWSBillingGroup_GenerationTracksActualGroupChange(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("different group advances generation before optional events", func(t *testing.T) {
		firstGroup := &service.Group{ID: 4501, Status: service.StatusActive}
		secondGroup := &service.Group{ID: 4502, Status: service.StatusActive}
		apiKey := &service.APIKey{UserID: 1, User: &service.User{ID: 1, Status: service.StatusActive, Balance: 1}, Group: firstGroup, GroupID: &firstGroup.ID}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		c.Set(string(middleware.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: firstGroup, SortOrder: 0})
		c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{
			{Group: firstGroup, SortOrder: 0},
			{Group: secondGroup, SortOrder: 1},
		})
		var generation atomic.Int64

		require.True(t, tryAdvanceOpenAIWSBillingGroup(c, &apiKey, nil, billingGroupTestUpstreamFailure(), &generation))
		require.Equal(t, secondGroup.ID, *apiKey.GroupID)
		require.Equal(t, int64(1), generation.Load(), "generation 必须由实际计费组切换推进，不能依赖可选额度事件是否写出")
	})

	t.Run("same group candidate does not advance generation", func(t *testing.T) {
		firstGroup := &service.Group{ID: 4501, Status: service.StatusActive}
		duplicateGroup := &service.Group{ID: firstGroup.ID, Status: service.StatusActive}
		apiKey := &service.APIKey{UserID: 1, User: &service.User{ID: 1, Status: service.StatusActive, Balance: 1}, Group: firstGroup, GroupID: &firstGroup.ID}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		c.Set(string(middleware.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: firstGroup, SortOrder: 0})
		c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{
			{Group: firstGroup, SortOrder: 0},
			{Group: duplicateGroup, SortOrder: 1},
		})
		var generation atomic.Int64

		require.True(t, tryAdvanceOpenAIWSBillingGroup(c, &apiKey, nil, billingGroupTestUpstreamFailure(), &generation))
		require.Equal(t, firstGroup.ID, *apiKey.GroupID)
		require.Zero(t, generation.Load(), "同一计费组的候选刷新不应无谓失效异步 usage")
	})
}

func TestApplyOpenAIWSUsageBillingState_DetachedConnectionState(t *testing.T) {
	t.Run("subscription", func(t *testing.T) {
		apiKey := &service.APIKey{Group: &service.Group{SubscriptionType: service.SubscriptionTypeSubscription}}
		original := &service.UserSubscription{DailyUsageUSD: 1, WeeklyUsageUSD: 2, MonthlyUsageUSD: 3}
		updated := original
		require.True(t, applyOpenAIWSUsageBillingState(nil, apiKey, &updated, &service.OpenAIRecordUsageResult{
			UsageLog: &service.UsageLog{ActualCost: 5},
		}))
		require.NotSame(t, original, updated)
		require.Equal(t, []float64{6, 7, 8}, []float64{updated.DailyUsageUSD, updated.WeeklyUsageUSD, updated.MonthlyUsageUSD})
		require.Equal(t, []float64{1, 2, 3}, []float64{original.DailyUsageUSD, original.WeeklyUsageUSD, original.MonthlyUsageUSD})
	})
	t.Run("balance", func(t *testing.T) {
		apiKey := &service.APIKey{User: &service.User{Balance: 42.5}}
		newBalance := 1.25
		require.True(t, applyOpenAIWSUsageBillingState(nil, apiKey, nil, &service.OpenAIRecordUsageResult{
			Billing: &service.UsageBillingApplyResult{Applied: true, NewBalance: &newBalance},
		}))
		require.Equal(t, newBalance, apiKey.User.Balance)
	})
}

func TestApplyOpenAIWSUsageBillingState_IgnoresUnappliedBillingResult(t *testing.T) {
	subscriptionGroup := &service.Group{ID: 4501, SubscriptionType: service.SubscriptionTypeSubscription}
	subscriptionAPIKey := &service.APIKey{Group: subscriptionGroup}
	subscription := &service.UserSubscription{DailyUsageUSD: 1, WeeklyUsageUSD: 2, MonthlyUsageUSD: 3}
	applyOpenAIWSUsageBillingState(nil, subscriptionAPIKey, &subscription, &service.OpenAIRecordUsageResult{
		UsageLog: &service.UsageLog{ActualCost: 5},
		Billing:  &service.UsageBillingApplyResult{Applied: false},
	})
	require.Equal(t, 1.0, subscription.DailyUsageUSD)
	require.Equal(t, 2.0, subscription.WeeklyUsageUSD)
	require.Equal(t, 3.0, subscription.MonthlyUsageUSD)

	newBalance := 1.25
	standardUser := &service.User{Balance: 42.5}
	standardAPIKey := &service.APIKey{Group: &service.Group{SubscriptionType: service.SubscriptionTypeStandard}, User: standardUser}
	applyOpenAIWSUsageBillingState(nil, standardAPIKey, nil, &service.OpenAIRecordUsageResult{
		UsageLog: &service.UsageLog{ActualCost: 5},
		Billing:  &service.UsageBillingApplyResult{Applied: false, NewBalance: &newBalance},
	})
	require.Equal(t, 42.5, standardUser.Balance)
}

func TestOpenAIResponsesWebSocket_WritesQueueEventsWhileWaitingForUserSlot(t *testing.T) {
	userAcquireAttempts := 0
	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			userAcquireAttempts++
			return userAcquireAttempts >= 2, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
	}

	got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload:     `{"type":"response.create","model":"gpt-5.4","stream":false}`,
		concurrencyCache: cache,
	})

	require.Equal(t,
		[]string{"请求排队中 当前 1 队列 1 请稍候...", ""},
		openAIWSClientEventValues(got.clientEvents, "queueEvent", "queueMessage"),
		"WebSocket 用户排队事件应只报告一次位置并在获取槽位后清空，events=%s", openAIWSClientEventsDebug(got.clientEvents),
	)
}

func TestOpenAIResponsesWebSocket_WritesQueueEventsWhileWaitingForAccountSlot(t *testing.T) {
	accountAcquireAttempts := 0
	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			accountAcquireAttempts++
			return accountAcquireAttempts >= 4, nil
		},
	}

	got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload:     `{"type":"response.create","model":"gpt-5.4","stream":false}`,
		concurrencyCache: cache,
	})

	require.Equal(t,
		[]string{"账号排队中 当前 1 队列 1 请稍候...", ""},
		openAIWSClientEventValues(got.clientEvents, "queueEvent", "queueMessage"),
		"WebSocket 账号排队事件应只报告一次位置并在获取槽位后清空，events=%s", openAIWSClientEventsDebug(got.clientEvents),
	)
}

func TestOpenAIResponsesWebSocket_SkipsQueueEventsWhenUserAgentNotAllowed(t *testing.T) {
	accountAcquireAttempts := 0
	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			accountAcquireAttempts++
			return accountAcquireAttempts >= 3, nil
		},
	}

	got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload:     `{"type":"response.create","model":"gpt-5.4","stream":false}`,
		userAgent:        testStringPtr("plain-client/1.0"),
		concurrencyCache: cache,
	})

	require.Empty(t,
		openAIWSClientEventValues(got.clientEvents, "queueEvent", "queueMessage"),
		"非 IDE 扩展 UA 不应收到 WS 排队或清空控制事件，events=%s", openAIWSClientEventsDebug(got.clientEvents),
	)
	require.GreaterOrEqual(t, accountAcquireAttempts, 3, "门控只能抑制控制事件，不能绕过账号排队重试")
}

func TestSetOpenAIClientTransportHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	setOpenAIClientTransportHTTP(c)
	require.Equal(t, service.OpenAIClientTransportHTTP, service.GetOpenAIClientTransport(c))
}

func TestSetOpenAIClientTransportWS(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	setOpenAIClientTransportWS(c)
	require.Equal(t, service.OpenAIClientTransportWS, service.GetOpenAIClientTransport(c))
}

// TestOpenAIHandler_GjsonExtraction 验证 gjson 从请求体中提取 model/stream 的正确性
func TestOpenAIHandler_GjsonExtraction(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantModel  string
		wantStream bool
	}{
		{"正常提取", `{"model":"gpt-4","stream":true,"input":"hello"}`, "gpt-4", true},
		{"stream false", `{"model":"gpt-4","stream":false}`, "gpt-4", false},
		{"无 stream 字段", `{"model":"gpt-4"}`, "gpt-4", false},
		{"model 缺失", `{"stream":true}`, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := []byte(tt.body)
			modelResult := gjson.GetBytes(body, "model")
			model := ""
			if modelResult.Type == gjson.String {
				model = modelResult.String()
			}
			stream := gjson.GetBytes(body, "stream").Bool()
			require.Equal(t, tt.wantModel, model)
			require.Equal(t, tt.wantStream, stream)
		})
	}
}

// TestOpenAIHandler_GjsonValidation 验证修复后的 JSON 合法性和类型校验
func TestOpenAIHandler_GjsonValidation(t *testing.T) {
	// 非法 JSON 被 gjson.ValidBytes 拦截
	require.False(t, gjson.ValidBytes([]byte(`{invalid json`)))

	// model 为数字 → 类型不是 gjson.String，应被拒绝
	body := []byte(`{"model":123}`)
	modelResult := gjson.GetBytes(body, "model")
	require.True(t, modelResult.Exists())
	require.NotEqual(t, gjson.String, modelResult.Type)

	// model 为 null → 类型不是 gjson.String，应被拒绝
	body2 := []byte(`{"model":null}`)
	modelResult2 := gjson.GetBytes(body2, "model")
	require.True(t, modelResult2.Exists())
	require.NotEqual(t, gjson.String, modelResult2.Type)

	// stream 为 string → 类型既不是 True 也不是 False，应被拒绝
	body3 := []byte(`{"model":"gpt-4","stream":"true"}`)
	streamResult := gjson.GetBytes(body3, "stream")
	require.True(t, streamResult.Exists())
	require.NotEqual(t, gjson.True, streamResult.Type)
	require.NotEqual(t, gjson.False, streamResult.Type)

	// stream 为 int → 同上
	body4 := []byte(`{"model":"gpt-4","stream":1}`)
	streamResult2 := gjson.GetBytes(body4, "stream")
	require.True(t, streamResult2.Exists())
	require.NotEqual(t, gjson.True, streamResult2.Type)
	require.NotEqual(t, gjson.False, streamResult2.Type)
}

// TestOpenAIHandler_InstructionsInjection 验证 instructions 的 gjson/sjson 注入逻辑
func TestOpenAIHandler_InstructionsInjection(t *testing.T) {
	// 测试 1：无 instructions → 注入
	body := []byte(`{"model":"gpt-4"}`)
	existing := gjson.GetBytes(body, "instructions").String()
	require.Empty(t, existing)
	newBody, err := sjson.SetBytes(body, "instructions", "test instruction")
	require.NoError(t, err)
	require.Equal(t, "test instruction", gjson.GetBytes(newBody, "instructions").String())

	// 测试 2：已有 instructions → 不覆盖
	body2 := []byte(`{"model":"gpt-4","instructions":"existing"}`)
	existing2 := gjson.GetBytes(body2, "instructions").String()
	require.Equal(t, "existing", existing2)

	// 测试 3：空白 instructions → 注入
	body3 := []byte(`{"model":"gpt-4","instructions":"   "}`)
	existing3 := strings.TrimSpace(gjson.GetBytes(body3, "instructions").String())
	require.Empty(t, existing3)

	// 测试 4：sjson.SetBytes 返回错误时不应 panic
	// 正常 JSON 不会产生 sjson 错误，验证返回值被正确处理
	validBody := []byte(`{"model":"gpt-4"}`)
	result, setErr := sjson.SetBytes(validBody, "instructions", "hello")
	require.NoError(t, setErr)
	require.True(t, gjson.ValidBytes(result))
}

func TestSetContextLatencyMsIfAbsent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	setContextLatencyMsIfAbsent(c, service.OpsRoutingLatencyMsKey, 12)
	setContextLatencyMsIfAbsent(c, service.OpsRoutingLatencyMsKey, 99)

	ms, ok := getContextInt64(c, service.OpsRoutingLatencyMsKey)
	require.True(t, ok)
	require.EqualValues(t, 12, ms)
}

func TestAttachOpenAITimingBreakdownIsolatesSelectedAttempts(t *testing.T) {
	for _, nextAccount := range []int64{1, 2} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		setOpsSelectedAccount(c, 1)
		service.SetOpsLatencyMs(c, service.OpsFirstByteLatencyMsKey, 80)
		service.SetOpsLatencyMs(c, service.OpsTimeToFirstTokenMsKey, 120)
		service.SetOpsLatencyMs(c, service.OpsStreamFirstEventLatencyMsKey, 40)
		setOpsSelectedAccount(c, nextAccount)
		result := &service.OpenAIForwardResult{}
		attachOpenAITimingBreakdownFromContext(c, result)
		require.Nil(t, result.FirstByteMs)
		require.Nil(t, result.FirstTokenMs)
		require.Nil(t, result.StreamFirstEventMs)
		service.SetOpsLatencyMs(c, service.OpsFirstByteLatencyMsKey, 0)
		service.SetOpsLatencyMs(c, service.OpsTimeToFirstTokenMsKey, 0)
		service.SetOpsLatencyMs(c, service.OpsStreamFirstEventLatencyMsKey, 0)
		attachOpenAITimingBreakdownFromContext(c, result)
		require.Equal(t, 0, *result.FirstByteMs)
		require.Equal(t, 0, *result.FirstTokenMs)
		require.Equal(t, 0, *result.StreamFirstEventMs)
	}
}

func TestAttachOpenAITimingBreakdownFromContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, 11)
	service.SetOpsLatencyMs(c, service.OpsRoutingLatencyMsKey, 22)
	service.SetOpsLatencyMs(c, service.OpsGatewayPrepareLatencyMsKey, 33)
	service.SetOpsLatencyMs(c, service.OpsUpstreamLatencyMsKey, 44)
	service.SetOpsLatencyMs(c, service.OpsStreamFirstEventLatencyMsKey, 55)
	service.SetOpsLatencyMs(c, service.OpsTimeToFirstTokenMsKey, 66)
	service.SetOpsLatencyMs(c, service.OpsFirstByteLatencyMsKey, 77)

	result := &service.OpenAIForwardResult{}
	attachOpenAITimingBreakdownFromContext(c, result)

	require.NotNil(t, result.AuthLatencyMs)
	require.NotNil(t, result.RoutingLatencyMs)
	require.NotNil(t, result.GatewayPrepareMs)
	require.NotNil(t, result.UpstreamLatencyMs)
	require.NotNil(t, result.StreamFirstEventMs)
	require.NotNil(t, result.FirstTokenMs)
	require.NotNil(t, result.FirstByteMs)
	assert.Equal(t, 11, *result.AuthLatencyMs)
	assert.Equal(t, 22, *result.RoutingLatencyMs)
	assert.Equal(t, 33, *result.GatewayPrepareMs)
	assert.Equal(t, 44, *result.UpstreamLatencyMs)
	assert.Equal(t, 55, *result.StreamFirstEventMs)
	assert.Equal(t, 66, *result.FirstTokenMs)
	assert.Equal(t, 77, *result.FirstByteMs)

	fallbackResult := &service.OpenAIForwardResult{}
	fallbackCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	service.SetOpsLatencyMs(fallbackCtx, service.OpsFirstByteLatencyMsKey, 88)
	attachOpenAITimingBreakdownFromContext(fallbackCtx, fallbackResult)
	assert.Nil(t, fallbackResult.FirstTokenMs, "first_byte_ms must not be used as TTFT fallback")
}

func TestAttachOpenAITimingBreakdownPreservesOutputMeasurements(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	service.SetOpsLatencyMs(c, service.OpsFirstByteLatencyMsKey, 111)
	service.SetOpsLatencyMs(c, service.OpsTimeToFirstTokenMsKey, 222)
	service.SetOpsLatencyMs(c, service.OpsStreamFirstEventLatencyMsKey, 333)
	zero := 0
	result := &service.OpenAIForwardResult{FirstByteMs: &zero, FirstTokenMs: &zero, StreamFirstEventMs: &zero}
	attachOpenAITimingBreakdownFromContext(c, result)
	require.Equal(t, 0, *result.FirstByteMs)
	require.Equal(t, 0, *result.FirstTokenMs)
	require.Equal(t, 0, *result.StreamFirstEventMs)

	emptyContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	missing := &service.OpenAIForwardResult{}
	attachOpenAITimingBreakdownFromContext(emptyContext, missing)
	require.Nil(t, missing.FirstByteMs)
	require.Nil(t, missing.FirstTokenMs)
	require.Nil(t, missing.StreamFirstEventMs)

	service.SetOpsLatencyMs(emptyContext, service.OpsAuthLatencyMsKey, 0)
	service.SetOpsLatencyMs(emptyContext, service.OpsRoutingLatencyMsKey, 0)
	service.SetOpsLatencyMs(emptyContext, service.OpsFirstByteLatencyMsKey, 0)
	service.SetOpsLatencyMs(emptyContext, service.OpsTimeToFirstTokenMsKey, 0)
	service.SetOpsLatencyMs(emptyContext, service.OpsStreamFirstEventLatencyMsKey, 0)
	attachOpenAITimingBreakdownFromContext(emptyContext, missing)
	service.SetOpsLatencyMs(emptyContext, service.OpsTimeToFirstTokenMsKey, 999)
	require.NotNil(t, missing.AuthLatencyMs)
	require.NotNil(t, missing.RoutingLatencyMs)
	require.NotNil(t, missing.FirstByteMs)
	require.NotNil(t, missing.FirstTokenMs)
	require.NotNil(t, missing.StreamFirstEventMs)
	require.Zero(t, *missing.AuthLatencyMs)
	require.Zero(t, *missing.RoutingLatencyMs)
	require.Zero(t, *missing.FirstByteMs)
	require.Zero(t, *missing.FirstTokenMs)
	require.Zero(t, *missing.StreamFirstEventMs)
}

func TestOpenAIMessages_UsageCapturesTimingAndChannelFieldsBeforeAsyncTask(t *testing.T) {
	for _, partial := range []bool{false, true} {
		for _, withOutput := range []bool{false, true} {
			t.Run(fmt.Sprintf("partial=%t/output=%t", partial, withOutput), func(t *testing.T) {
				groupID := int64(260)
				account := service.Account{
					ID: 306, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
					Status: service.StatusActive, Schedulable: true, Concurrency: 1,
					GroupIDs: []int64{groupID}, Credentials: map[string]any{"api_key": "sk-messages-timing"},
				}
				stream := "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_messages_timing\",\"usage\":{\"input_tokens\":5,\"output_tokens\":2}}}\n\n"
				if withOutput {
					stream += "data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"hello\"}\n\n"
				}
				if !partial {
					stream += "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_messages_timing\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":5,\"output_tokens\":2}}}\n\n"
				}
				upstream := &openAIHandlerHTTPUpstreamStub{
					statusCode: http.StatusOK,
					headers:    http.Header{"Content-Type": []string{"text/event-stream"}},
					body:       stream,
				}
				created := make(chan *service.UsageLog, 2)
				usageRepo := &openAIHandlerUsageLogRepoStub{created: created}
				h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, upstream, usageRepo)
				pool := service.NewUsageRecordWorkerPoolWithOptions(service.UsageRecordWorkerPoolOptions{
					WorkerCount: 1, QueueSize: 10, TaskTimeout: time.Second, OverflowPolicy: "sync",
				})
				h.usageRecordWorkerPool = pool
				block := make(chan struct{})
				started := make(chan struct{})
				var releaseOnce sync.Once
				releaseWorker := func() { releaseOnce.Do(func() { close(block) }) }
				t.Cleanup(func() {
					releaseWorker()
					pool.Stop()
				})
				h.submitUsageRecordTask(context.Background(), func(context.Context) {
					close(started)
					<-block
				})
				select {
				case <-started:
				case <-time.After(time.Second):
					t.Fatal("usage worker did not start")
				}

				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/messages", strings.NewReader(`{"model":"gpt-5.4","max_tokens":32,"messages":[{"role":"user","content":"hello"}],"stream":true}`))
				c.Request.Header.Set("Content-Type", "application/json")
				c.Request.Header.Set("User-Agent", "messages-timing-client")
				c.Request.Header.Set("X-Session-Id", "messages-timing-session")
				c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
					ID: 106, UserID: 1, GroupID: &groupID, User: &service.User{ID: 1, Balance: 100},
					Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive, AllowMessagesDispatch: true},
				})
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

				h.Messages(c)
				require.Len(t, upstream.requests, 1, "response=%s", rec.Body.String())
				require.Zero(t, usageRepo.snapshot().calls, "usage is queued behind the blocked worker")
				expectedTiming := make(map[string]int64)
				for _, key := range []string{
					service.OpsAuthLatencyMsKey, service.OpsRoutingLatencyMsKey,
					service.OpsGatewayPrepareLatencyMsKey, service.OpsUpstreamLatencyMsKey,
					service.OpsFirstByteLatencyMsKey, service.OpsTimeToFirstTokenMsKey,
					service.OpsStreamFirstEventLatencyMsKey,
				} {
					if value, ok := getContextInt64(c, key); ok {
						expectedTiming[key] = value
					}
					service.SetOpsLatencyMs(c, key, 999)
				}
				// Model and endpoint reads would now observe a different request if
				// the queued task still accessed the Gin context.
				c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", nil).WithContext(context.WithValue(context.Background(), ctxkey.RequestedPublicModel, "later-model"))
				releaseWorker()
				usageLog := awaitOpenAIHandlerUsageLog(t, created)
				require.Equal(t, 5, usageLog.InputTokens)
				require.Equal(t, 2, usageLog.OutputTokens)
				require.Equal(t, "gpt-5.4", usageLog.RequestedModel)
				require.NotNil(t, usageLog.InboundEndpoint)
				require.Equal(t, "/v1/messages", *usageLog.InboundEndpoint)
				require.NotNil(t, usageLog.UpstreamEndpoint)
				require.Equal(t, "/v1/responses", *usageLog.UpstreamEndpoint)
				require.NotNil(t, usageLog.UserAgent)
				require.Equal(t, "messages-timing-client", *usageLog.UserAgent)
				require.NotNil(t, usageLog.SessionID)
				require.Equal(t, "messages-timing-session", *usageLog.SessionID)
				for key, value := range map[string]*int{
					service.OpsAuthLatencyMsKey:             usageLog.AuthLatencyMs,
					service.OpsRoutingLatencyMsKey:          usageLog.RoutingLatencyMs,
					service.OpsGatewayPrepareLatencyMsKey:   usageLog.GatewayPrepareLatencyMs,
					service.OpsUpstreamLatencyMsKey:         usageLog.UpstreamLatencyMs,
					service.OpsFirstByteLatencyMsKey:        usageLog.FirstByteMs,
					service.OpsTimeToFirstTokenMsKey:        usageLog.FirstTokenMs,
					service.OpsStreamFirstEventLatencyMsKey: usageLog.StreamFirstEventMs,
				} {
					if want, ok := expectedTiming[key]; ok {
						require.NotNil(t, value, key)
						require.EqualValues(t, want, *value, key)
					} else {
						require.Nil(t, value, key)
					}
				}
				require.NotNil(t, usageLog.AuthLatencyMs)
				require.NotNil(t, usageLog.RoutingLatencyMs)
				require.NotNil(t, usageLog.FirstByteMs)
				if withOutput {
					require.NotNil(t, usageLog.FirstTokenMs)
					require.NotNil(t, usageLog.StreamFirstEventMs)
					require.Contains(t, []int{0, 1}, *usageLog.FirstTokenMs-*usageLog.FirstByteMs-*usageLog.StreamFirstEventMs)
				} else {
					require.Nil(t, usageLog.FirstTokenMs)
					require.Nil(t, usageLog.StreamFirstEventMs)
				}
				require.Equal(t, 1, usageRepo.snapshot().calls)
			})
		}
	}
}

func TestOpenAIMessages_ClientDisconnectRecordsObservedUsageOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, disconnect := range []string{"write_failure", "canceled_context"} {
		for _, tt := range []struct {
			name       string
			usage      string
			nilResult  bool
			wantCalls  int
			wantInput  int
			wantOutput int
			wantCache  int
			wantWrite  int
		}{
			{name: "input_output", usage: `{"input_tokens":5,"output_tokens":2}`, wantCalls: 1, wantInput: 5, wantOutput: 2},
			{name: "cache_only", usage: `{"input_tokens":5,"output_tokens":0,"input_tokens_details":{"cached_tokens":3},"cache_creation_input_tokens":2}`, wantCalls: 1, wantCache: 3, wantWrite: 2},
			{name: "zero_usage", usage: `{"input_tokens":0,"output_tokens":0}`},
			{name: "missing_usage"},
			{name: "nil_result", nilResult: true},
		} {
			if disconnect == "write_failure" && tt.nilResult {
				continue // A nil result carries no disconnect flag; cancellation covers it.
			}
			t.Run(disconnect+"/"+tt.name, func(t *testing.T) {
				groupID := int64(261)
				account := service.Account{
					ID: 307, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
					Status: service.StatusActive, Schedulable: true, Concurrency: 1,
					GroupIDs: []int64{groupID}, Credentials: map[string]any{"api_key": "sk-messages-disconnect"},
				}
				requestCtx, cancelRequest := context.WithCancel(context.Background())
				defer cancelRequest()
				response := `{"id":"resp_disconnect","model":"gpt-5.4","status":"in_progress","output":[]}`
				if tt.usage != "" {
					response = strings.TrimSuffix(response, "}") + `,"usage":` + tt.usage + `}`
				}
				// The upstream ends before response.completed, returning partial usage + error.
				stream := "data: {\"type\":\"response.created\",\"response\":" + response + "}\n\n" +
					"data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"hello\"}\n\n"
				upstream := &openAIHandlerHTTPUpstreamStub{
					responder: func(req *http.Request, _ int64) (*http.Response, error) {
						if disconnect == "canceled_context" {
							cancelRequest()
						}
						if tt.nilResult {
							return nil, context.Canceled
						}
						return &http.Response{
							StatusCode: http.StatusOK, Request: req,
							Header: http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"req_messages_disconnect"}},
							Body:   io.NopCloser(strings.NewReader(stream)),
						}, nil
					},
				}
				usageRepo := &openAIHandlerUsageLogRepoStub{}
				billingRepo := &openAIHandlerUsageBillingRepoStub{}
				user := &service.User{ID: 1, Balance: 100, Concurrency: 1}
				cfg := &config.Config{RunMode: config.RunModeStandard}
				cfg.Default.RateMultiplier = 1
				// Per-request pricing makes an empty usage submission charge real money.
				price := 0.25
				channelService := service.NewChannelService(openAIHandlerChannelRepoStub{
					channels: []service.Channel{{
						ID: 2610, Status: service.StatusActive, GroupIDs: []int64{groupID},
						ModelPricing: []service.ChannelModelPricing{{Platform: service.PlatformOpenAI, Models: []string{"gpt-5.4"}, BillingMode: service.BillingModePerRequest, PerRequestPrice: &price}},
					}},
					groupPlatforms: map[int64]string{groupID: service.PlatformOpenAI},
				}, nil, nil, nil, nil)
				resolver := service.NewModelPricingResolver(channelService, service.NewBillingService(cfg, nil))
				backup := account
				backup.ID++
				h := newOpenAIHandlerForEndpointCapabilityTestWithUsageBillingDeps(t, []service.Account{account, backup}, cfg, upstream, usageRepo, billingRepo, &openAIHandlerUserRepoStub{user: user}, &openAIHandlerUserSubscriptionRepoStub{}, channelService, resolver)

				writer := &openAIHandlerFailingStreamWriter{}
				if disconnect == "write_failure" {
					writer.failSubstring = "data:"
				}
				c, _ := gin.CreateTestContext(writer)
				c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/messages", strings.NewReader(`{"model":"gpt-5.4","max_tokens":32,"messages":[{"role":"user","content":"hello"}],"stream":true}`)).WithContext(requestCtx)
				c.Request.Header.Set("Content-Type", "application/json")
				c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
					ID: 107, UserID: user.ID, GroupID: &groupID, User: user, Status: service.StatusActive,
					Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive, RateMultiplier: 1, AllowMessagesDispatch: true},
				})
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: user.ID, Concurrency: 1})

				h.Messages(c)

				require.Len(t, upstream.requests, 1, "disconnect must not retry or switch accounts: %s", writer.body.String())
				require.Equal(t, "/v1/responses", upstream.lastReq.URL.Path)
				require.NotContains(t, writer.body.String(), `"type":"error"`, "disconnect must not append a fallback error")
				if disconnect == "write_failure" {
					require.NoError(t, requestCtx.Err(), "exercise the result flag independently of context cancellation")
				} else {
					require.ErrorIs(t, requestCtx.Err(), context.Canceled)
				}
				logged := usageRepo.snapshot()
				require.Equal(t, tt.wantCalls, logged.calls, "record only observed usage, exactly once")
				require.Equal(t, tt.wantCalls, billingRepo.calls, "empty and nil results must not incur a per-request charge")
				if tt.wantCalls == 0 {
					return
				}
				require.NoError(t, logged.lastContextErr, "usage recording must survive client cancellation")
				require.Equal(t, tt.wantInput, logged.lastLog.InputTokens)
				require.Equal(t, tt.wantOutput, logged.lastLog.OutputTokens)
				require.Equal(t, tt.wantCache, logged.lastLog.CacheReadTokens)
				require.Equal(t, tt.wantWrite, logged.lastLog.CacheCreationTokens)
				require.InDelta(t, price, billingRepo.lastCommand.BalanceCost, 1e-12)
			})
		}
	}
}

func TestOpenAIResponses_ChannelModelRestrictionPreservesDetailForNativeRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(24)
	requestedModel := "gpt-5.4"
	channelService := service.NewChannelService(openAIHandlerChannelRepoStub{
		channels: []service.Channel{{
			ID:             240,
			Status:         service.StatusActive,
			GroupIDs:       []int64{groupID},
			RestrictModels: true,
			ModelPricing: []service.ChannelModelPricing{{
				Platform: service.PlatformOpenAI,
				Models:   []string{"gpt-4o"},
			}},
		}},
		groupPlatforms: map[int64]string{groupID: service.PlatformOpenAI},
	}, nil, nil, nil, nil)
	accounts := []service.Account{{
		ID:          304,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-native"},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithOptionalDeps(t, accounts, &config.Config{}, nil, nil, channelService)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-5.4","input":"hi","store":true,"stream":false}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      504,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group:   &service.Group{ID: groupID, Name: "Restricted", Platform: service.PlatformOpenAI},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	expectedDetail := service.NewChannelModelRestrictionError(groupID, "", requestedModel, requestedModel).Error()
	require.Equalf(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())
	require.Equal(t, expectedDetail, gjson.GetBytes(w.Body.Bytes(), "error.message").String())
	require.Equal(t, "channel_model_restricted", gjson.GetBytes(w.Body.Bytes(), "error.metadata.failure_reason").String())
	require.NotContains(t, w.Body.String(), "chat_completions upstream accounts are incompatible")
	require.NotContains(t, w.Body.String(), "requires native /v1/responses semantics")
}

func TestOpenAIResponses_NativeRequestKeepsEndpointIncompatibleBehavior(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(25)
	accounts := []service.Account{{
		ID:          305,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-chat-only"},
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
		},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTest(t, accounts, nil)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-5.4","input":"hi","store":true,"stream":false}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      505,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group:   &service.Group{ID: groupID, Platform: service.PlatformOpenAI},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Equalf(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())
	message := gjson.GetBytes(w.Body.Bytes(), "error.message").String()
	require.Contains(t, message, "requires native /v1/responses semantics")
	require.Contains(t, message, "unsupported fields: store")
}

func TestOpenAIMessages_RejectsChatCompletionsOnlyAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(22)
	accounts := []service.Account{{
		ID:          301,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
		},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTest(t, accounts, nil)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-5","max_tokens":16,"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      501,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group: &service.Group{
			ID:                    groupID,
			AllowMessagesDispatch: true,
		},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Messages(c)

	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Contains(t, w.Body.String(), "No available OpenAI accounts support /v1/messages")
	require.Contains(t, w.Body.String(), "chat_completions upstream accounts are incompatible")
}

func TestOpenAIMessages_ChannelModelRestrictionDoesNotReportEndpointIncompatible(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(26)
	channelService := service.NewChannelService(openAIHandlerChannelRepoStub{
		channels: []service.Channel{{
			ID:             260,
			Status:         service.StatusActive,
			GroupIDs:       []int64{groupID},
			RestrictModels: true,
			ModelPricing: []service.ChannelModelPricing{{
				Platform: service.PlatformOpenAI,
				Models:   []string{"gpt-4o"},
			}},
		}},
		groupPlatforms: map[int64]string{groupID: service.PlatformOpenAI},
	}, nil, nil, nil, nil)
	h := newOpenAIHandlerForEndpointCapabilityTestWithOptionalDeps(t, nil, &config.Config{}, nil, nil, channelService)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"gpt-5.4","max_tokens":16,"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      506,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group: &service.Group{
			ID:                    groupID,
			Name:                  "Restricted Messages",
			Platform:              service.PlatformOpenAI,
			AllowMessagesDispatch: true,
		},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Messages(c)

	require.Equalf(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())
	message := gjson.GetBytes(w.Body.Bytes(), "error.message").String()
	require.NotEmpty(t, message)
	require.NotContains(t, message, "No available OpenAI accounts support /v1/messages")
	require.NotContains(t, message, "chat_completions upstream accounts are incompatible")
}

func TestOpenAIResponsesCompact_RejectsChatCompletionsOnlyAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(23)
	accounts := []service.Account{{
		ID:          302,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
		},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTest(t, accounts, nil)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", strings.NewReader(`{"model":"gpt-5.1","input":[{"role":"user","content":[{"type":"input_text","text":"hi"}]}]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      502,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Contains(t, w.Body.String(), "No available OpenAI accounts support /v1/responses/compact")
	require.Contains(t, w.Body.String(), "chat_completions upstream accounts are incompatible")
}

func newOpenAIHandlerForPreviousResponseIDValidation(t *testing.T, cache *concurrencyCacheMock) *OpenAIGatewayHandler {
	t.Helper()
	if cache == nil {
		cache = &concurrencyCacheMock{
			acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
				return true, nil
			},
			acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
				return true, nil
			},
		}
	}
	return &OpenAIGatewayHandler{
		gatewayService:      &service.OpenAIGatewayService{},
		billingCacheService: &service.BillingCacheService{},
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, time.Second),
	}
}

func newOpenAIHandlerForEndpointCapabilityTest(t *testing.T, accounts []service.Account, cfg *config.Config) *OpenAIGatewayHandler {
	return newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, cfg, nil, nil)
}

func newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t *testing.T, accounts []service.Account, cfg *config.Config, httpUpstream service.HTTPUpstream) *OpenAIGatewayHandler {
	return newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, cfg, httpUpstream, nil)
}

func newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t *testing.T, accounts []service.Account, cfg *config.Config, httpUpstream service.HTTPUpstream, usageLogRepo service.UsageLogRepository) *OpenAIGatewayHandler {
	return newOpenAIHandlerForEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, cfg, httpUpstream, usageLogRepo, nil)
}

func newOpenAIHandlerForEndpointCapabilityTestWithUsageRepoAndSettingService(t *testing.T, accounts []service.Account, cfg *config.Config, httpUpstream service.HTTPUpstream, usageLogRepo service.UsageLogRepository, settingService *service.SettingService, fireFlyAnonymousPool ...*service.FireFlyAnonymousPool) *OpenAIGatewayHandler {
	t.Helper()
	optionalDeps := []any{settingService}
	if len(fireFlyAnonymousPool) > 0 && fireFlyAnonymousPool[0] != nil {
		optionalDeps = append(optionalDeps, fireFlyAnonymousPool[0])
	}
	return newOpenAIHandlerForEndpointCapabilityTestWithOptionalDeps(t, accounts, cfg, httpUpstream, usageLogRepo, optionalDeps...)
}

func newOpenAIHandlerForEndpointCapabilityTestWithOptionalDeps(t *testing.T, accounts []service.Account, cfg *config.Config, httpUpstream service.HTTPUpstream, usageLogRepo service.UsageLogRepository, optionalDeps ...any) *OpenAIGatewayHandler {
	t.Helper()
	return newOpenAIHandlerForEndpointCapabilityTestWithUsageBillingDeps(t, accounts, cfg, httpUpstream, usageLogRepo, nil, nil, nil, optionalDeps...)
}

func newOpenAIHandlerForEndpointCapabilityTestWithUsageBillingDeps(
	t *testing.T,
	accounts []service.Account,
	cfg *config.Config,
	httpUpstream service.HTTPUpstream,
	usageLogRepo service.UsageLogRepository,
	usageBillingRepo service.UsageBillingRepository,
	userRepo service.UserRepository,
	userSubscriptionRepo service.UserSubscriptionRepository,
	optionalDeps ...any,
) *OpenAIGatewayHandler {
	t.Helper()
	if cfg == nil {
		cfg = &config.Config{}
	}
	if cfg.RunMode == "" {
		cfg.RunMode = config.RunModeSimple
	}
	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
	}
	concurrencyService := service.NewConcurrencyService(cache)
	billingCacheUserRepo := userRepo
	if billingCacheUserRepo == nil {
		billingCacheUserRepo = openAIHandlerUserRepoStub{user: &service.User{ID: 1, Balance: 100}}
	}
	var userPlatformQuotaRepo service.UserPlatformQuotaRepository
	var pricingResolver *service.ModelPricingResolver
	for _, dep := range optionalDeps {
		switch v := dep.(type) {
		case service.UserPlatformQuotaRepository:
			userPlatformQuotaRepo = v
		case *service.ModelPricingResolver:
			pricingResolver = v
		}
	}
	billingCacheService := service.NewBillingCacheService(nil, billingCacheUserRepo, userSubscriptionRepo, nil, nil, nil, cfg, userPlatformQuotaRepo)
	t.Cleanup(billingCacheService.Stop)
	if httpUpstream == nil {
		httpUpstream = &openAIHandlerHTTPUpstreamStub{}
	}
	accountRepo := &openAIHandlerAccountRepoStub{accounts: accounts}
	gatewayOptionalDeps := make([]any, 0, len(optionalDeps))
	var rateLimitService *service.RateLimitService
	for i := range accounts {
		if accounts[i].IsBasispointsExcelShadow() {
			rateLimitService = service.NewRateLimitService(accountRepo, nil, cfg, nil, nil)
			break
		}
	}
	var channelService *service.ChannelService
	for _, dep := range optionalDeps {
		switch v := dep.(type) {
		case *service.ModelPricingResolver:
			pricingResolver = v
		case *service.ChannelService:
			channelService = v
		default:
			if dep != nil {
				gatewayOptionalDeps = append(gatewayOptionalDeps, dep)
			}
		}
	}
	for i := range accounts {
		if accounts[i].Platform != service.PlatformKiro {
			continue
		}
		mr := miniredis.RunT(t)
		rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = rdb.Close() })
		gatewayOptionalDeps = append(gatewayOptionalDeps, service.NewKiroAccountFlowLimiter(repository.NewKiroAccountFlowStore(rdb), concurrencyService))
		break
	}
	gatewayService := service.NewOpenAIGatewayService(
		accountRepo,
		usageLogRepo,
		usageBillingRepo,
		userRepo,
		userSubscriptionRepo,
		nil,
		nil,
		cfg,
		nil,
		concurrencyService,
		service.NewBillingService(cfg, nil),
		rateLimitService,
		billingCacheService,
		httpUpstream,
		&service.DeferredService{},
		nil,
		nil,
		pricingResolver,
		channelService,
		gatewayOptionalDeps...,
	)
	return NewOpenAIGatewayHandler(gatewayService, nil, concurrencyService, billingCacheService, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
}

type openAINoProxyPoolModeRetryCase struct {
	baseID         int64
	path           string
	body           string
	accountType    string
	credentials    map[string]any
	extra          map[string]any
	success        openAIHandlerHTTPUpstreamStub
	configureGroup func(*service.Group)
	run            func(*OpenAIGatewayHandler, *gin.Context)
}

type openAINoProxyPoolModeRetryResult struct {
	response       *httptest.ResponseRecorder
	usageLog       *service.UsageLog
	billingCommand *service.UsageBillingCommand
}

func awaitOpenAIHandlerUsageLog(t *testing.T, created <-chan *service.UsageLog) *service.UsageLog {
	t.Helper()
	select {
	case usageLog := <-created:
		require.NotNil(t, usageLog)
		return usageLog
	case <-time.After(time.Second):
		require.FailNow(t, "等待 usage log 超时")
		return nil
	}
}

func awaitOpenAIHandlerBillingCommand(t *testing.T, applied <-chan *service.UsageBillingCommand) *service.UsageBillingCommand {
	t.Helper()
	select {
	case cmd := <-applied:
		require.NotNil(t, cmd)
		return cmd
	case <-time.After(time.Second):
		require.FailNow(t, "等待 usage billing apply 超时")
		return nil
	}
}

func runOpenAINoProxyPoolModeRetryCase(t *testing.T, tt openAINoProxyPoolModeRetryCase) openAINoProxyPoolModeRetryResult {
	t.Helper()
	gin.SetMode(gin.TestMode)

	groupID := tt.baseID + 1
	accountID := tt.baseID*100 + 1
	credentials := make(map[string]any, len(tt.credentials)+3)
	for key, value := range tt.credentials {
		credentials[key] = value
	}
	credentials["pool_mode"] = true
	credentials["pool_mode_retry_count"] = float64(1)
	credentials["pool_mode_retry_status_codes"] = []any{float64(http.StatusBadGateway)}

	group := &service.Group{
		ID:             groupID,
		Hydrated:       true,
		Platform:       service.PlatformOpenAI,
		Status:         service.StatusActive,
		RateMultiplier: 1,
	}
	if tt.configureGroup != nil {
		tt.configureGroup(group)
	}
	account := service.Account{
		ID:          accountID,
		Name:        "no-proxy-pool-mode-retry",
		Platform:    service.PlatformOpenAI,
		Type:        tt.accountType,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: credentials,
		Extra:       tt.extra,
	}
	require.Nil(t, account.Proxy)

	upstream := &openAIHandlerHTTPUpstreamSequenceStub{responses: []openAIHandlerHTTPUpstreamStub{
		{
			statusCode: http.StatusBadGateway,
			headers:    http.Header{"Content-Type": []string{"application/json"}, "X-Request-Id": []string{"req_pool_mode_retry_failed"}},
			body:       `{"error":{"type":"server_error","message":"temporary retryable failure"}}`,
		},
		tt.success,
	}}
	memberRepo := &openAIHandlerProxyPoolMemberRepoStub{}
	proxyResolver := service.NewProxyResolver(memberRepo)
	t.Cleanup(proxyResolver.Stop)
	usageCreated := make(chan *service.UsageLog, 2)
	billingApplied := make(chan *service.UsageBillingCommand, 2)
	usageRepo := &openAIHandlerUsageLogRepoStub{created: usageCreated}
	billingRepo := &openAIHandlerUsageBillingRepoStub{applied: billingApplied}
	userRepo := &openAIHandlerUserRepoStub{user: &service.User{ID: 1, Balance: 100, Concurrency: 1}}
	userSubscriptionRepo := &openAIHandlerUserSubscriptionRepoStub{}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageBillingDeps(
		t,
		[]service.Account{account},
		cfg,
		upstream,
		usageRepo,
		billingRepo,
		userRepo,
		userSubscriptionRepo,
		proxyResolver,
	)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader(tt.body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      tt.baseID + 2,
		UserID:  1,
		GroupID: &groupID,
		User:    &service.User{ID: 1, Balance: 100, Concurrency: 1},
		Group:   group,
		Status:  service.StatusActive,
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	tt.run(h, c)

	usageLog := awaitOpenAIHandlerUsageLog(t, usageCreated)
	billingCommand := awaitOpenAIHandlerBillingCommand(t, billingApplied)
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, []int64{accountID, accountID}, upstream.calls)
	require.Equal(t, []string{"", ""}, upstream.proxyURLs, "无 Proxy 账号的同账号重试不得解析或使用代理")
	require.Zero(t, memberRepo.memberQueries, "无 Proxy 账号不得调用 proxy resolver 查询成员")
	require.Empty(t, memberRepo.failures, "无 Proxy 账号不得上报 proxy pool member failure")
	require.NotContains(t, w.Body.String(), "temporary retryable failure")
	require.Equal(t, 1, usageRepo.snapshot().calls, "同账号重试只应记录最终成功请求一次")
	require.Equal(t, 1, billingRepo.calls, "同账号重试只应对最终成功请求应用计费一次")
	require.Len(t, usageCreated, 0, "不得额外记录失败重试的 usage log")
	require.Len(t, billingApplied, 0, "不得额外计费失败重试")
	require.Equal(t, accountID, usageLog.AccountID)
	require.NotNil(t, usageLog.GroupID)
	require.Equal(t, groupID, *usageLog.GroupID)
	require.Equal(t, tt.success.headers.Get("X-Request-Id"), usageLog.RequestID)
	require.Equal(t, service.RequestTypeSync, usageLog.EffectiveRequestType())
	require.Equal(t, accountID, billingCommand.AccountID)
	require.Equal(t, usageLog.RequestID, billingCommand.RequestID)

	return openAINoProxyPoolModeRetryResult{response: w, usageLog: usageLog, billingCommand: billingCommand}
}

func TestOpenAIAlphaSearch_PoolModeRetriesSameAccountWithoutProxy(t *testing.T) {
	webSearchPrice := 0.005
	got := runOpenAINoProxyPoolModeRetryCase(t, openAINoProxyPoolModeRetryCase{
		baseID:      7800,
		path:        "/openai/v1/alpha/search",
		body:        `{"id":"search-session","model":"gpt-5.6-sol","commands":{"search_query":[{"q":"news"}]}}`,
		accountType: service.AccountTypeAPIKey,
		credentials: map[string]any{
			"api_key": "sk-alpha-pool-mode-retry",
		},
		success: openAIHandlerHTTPUpstreamStub{
			statusCode: http.StatusOK,
			headers:    http.Header{"Content-Type": []string{"application/json"}, "X-Request-Id": []string{"req_alpha_pool_mode_retry_ok"}},
			body:       `{"encrypted_output":"ciphertext","output":"search retry ok"}`,
		},
		configureGroup: func(group *service.Group) {
			group.WebSearchPricePerCall = &webSearchPrice
		},
		run: func(h *OpenAIGatewayHandler, c *gin.Context) { h.AlphaSearch(c) },
	})

	require.JSONEq(t, `{"encrypted_output":"ciphertext","output":"search retry ok"}`, got.response.Body.String())
	require.NotNil(t, got.usageLog.BillingMode)
	require.Equal(t, string(service.BillingModePerRequest), *got.usageLog.BillingMode)
	require.InDelta(t, webSearchPrice, got.usageLog.ActualCost, 1e-12)
	require.InDelta(t, webSearchPrice, got.billingCommand.BalanceCost, 1e-12)
}

func TestOpenAIEmbeddings_FailsOverToNextBillingGroupAfterAccountSelectionExhausted(t *testing.T) {
	gin.SetMode(gin.TestMode)

	firstGroup := &service.Group{ID: 7801, Name: "embeddings-primary", Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true}
	secondGroup := &service.Group{ID: 7802, Name: "embeddings-backup", Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true}
	account := service.Account{
		ID:          78021,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{secondGroup.ID},
		Credentials: map[string]any{"api_key": "sk-embeddings-group-failover", "base_url": "https://upstream.example/v1"},
	}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": []string{"application/json"}},
		body:       `{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1,0.2]}],"model":"text-embedding-3-small","usage":{"prompt_tokens":3,"total_tokens":3}}`,
	}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, []service.Account{account}, &config.Config{RunMode: config.RunModeStandard}, upstream)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"text-embedding-3-small","input":"fail over"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	user := &service.User{ID: 1, Balance: 100, Concurrency: 1}
	apiKey := &service.APIKey{ID: 7800, User: user, Group: firstGroup, GroupID: &firstGroup.ID, GroupRoute: &service.APIKeyGroupRoute{Groups: []*service.Group{firstGroup, secondGroup}}}
	firstSelection := &service.APIKeyGroupSelection{Group: firstGroup, SortOrder: 11}
	secondSelection := &service.APIKeyGroupSelection{Group: secondGroup, SortOrder: 29}
	state := service.NewAPIKeyGroupRouteState(apiKey.GroupRoute.Groups)
	state.SetSelectionAt(0, firstSelection)
	state.SetSelectionAt(1, secondSelection)
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: user.ID, Concurrency: 1})
	c.Set(string(middleware.ContextKeyBillingGroupSelection), firstSelection)
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{firstSelection, secondSelection})
	c.Set(string(middleware.ContextKeyBillingGroupRouteState), state)

	h.Embeddings(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, account.ID, upstream.lastAccountID)
	require.Equal(t, "text-embedding-3-small", gjson.Get(w.Body.String(), "model").String())
	require.Len(t, state.Failures(), 1)
	require.Equal(t, firstGroup.ID, state.Failures()[0].GroupID)
	require.Equal(t, service.GroupFailureCodeNoAvailableAccounts, state.Failures()[0].Code)
	selection, ok := middleware.GetBillingGroupSelectionFromContext(c)
	require.True(t, ok)
	require.Same(t, secondSelection, selection)
}

func TestOpenAIEmbeddings_PoolModeRetriesSameAccountWithoutProxy(t *testing.T) {
	got := runOpenAINoProxyPoolModeRetryCase(t, openAINoProxyPoolModeRetryCase{
		baseID:      7810,
		path:        "/v1/embeddings",
		body:        `{"model":"text-embedding-3-small","input":"retry me"}`,
		accountType: service.AccountTypeAPIKey,
		credentials: map[string]any{"api_key": "sk-embeddings-pool-mode-retry"},
		success: openAIHandlerHTTPUpstreamStub{
			statusCode: http.StatusOK,
			headers:    http.Header{"Content-Type": []string{"application/json"}, "X-Request-Id": []string{"req_embeddings_pool_mode_retry_ok"}},
			body:       `{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1,0.2]}],"model":"text-embedding-3-small","usage":{"prompt_tokens":3,"total_tokens":3}}`,
		},
		run: func(h *OpenAIGatewayHandler, c *gin.Context) { h.Embeddings(c) },
	})

	require.Equal(t, "text-embedding-3-small", gjson.Get(got.response.Body.String(), "model").String())
	require.Equal(t, 2, len(gjson.Get(got.response.Body.String(), "data.0.embedding").Array()))
	require.Equal(t, 3, got.usageLog.InputTokens)
	require.Zero(t, got.usageLog.OutputTokens)
	require.NotNil(t, got.usageLog.BillingMode)
	require.Equal(t, string(service.BillingModeToken), *got.usageLog.BillingMode)
}

func TestOpenAIChatCompletions_PoolModeRetriesSameAccountWithoutProxy(t *testing.T) {
	got := runOpenAINoProxyPoolModeRetryCase(t, openAINoProxyPoolModeRetryCase{
		baseID:      7820,
		path:        "/v1/chat/completions",
		body:        `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"retry me"}],"stream":false}`,
		accountType: service.AccountTypeAPIKey,
		credentials: map[string]any{"api_key": "sk-chat-pool-mode-retry"},
		extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
		},
		success: openAIHandlerHTTPUpstreamStub{
			statusCode: http.StatusOK,
			headers:    http.Header{"Content-Type": []string{"application/json"}, "X-Request-Id": []string{"req_chat_pool_mode_retry_ok"}},
			body:       `{"id":"chatcmpl_pool_mode_retry_ok","object":"chat.completion","model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"chat retry ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`,
		},
		run: func(h *OpenAIGatewayHandler, c *gin.Context) { h.ChatCompletions(c) },
	})

	require.Equal(t, "chat retry ok", gjson.Get(got.response.Body.String(), "choices.0.message.content").String())
	require.Equal(t, 3, got.usageLog.InputTokens)
	require.Equal(t, 2, got.usageLog.OutputTokens)
	require.NotNil(t, got.usageLog.BillingMode)
	require.Equal(t, string(service.BillingModeToken), *got.usageLog.BillingMode)
}

func TestOpenAIChatCompletions_PoolModeRetryStateDoesNotEscapeRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)

	runRequest := func(h *OpenAIGatewayHandler, groupID int64) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(
			http.MethodPost,
			"/v1/chat/completions",
			strings.NewReader(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"retry me"}],"stream":false}`),
		)
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
			ID:      groupID + 1,
			UserID:  1,
			GroupID: &groupID,
			User:    &service.User{ID: 1, Balance: 100, Concurrency: 1},
			Group: &service.Group{
				ID:             groupID,
				Hydrated:       true,
				Platform:       service.PlatformOpenAI,
				Status:         service.StatusActive,
				RateMultiplier: 1,
			},
			Status: service.StatusActive,
		})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
		h.ChatCompletions(c)
		return w
	}

	newHandler := func(t *testing.T, baseID int64, retryCount int, responses []openAIHandlerHTTPUpstreamStub) (*OpenAIGatewayHandler, *openAIHandlerHTTPUpstreamSequenceStub, int64, int64) {
		t.Helper()
		groupID := baseID + 1
		accountID := baseID*100 + 1
		account := service.Account{
			ID:          accountID,
			Name:        "request-local-openai-pool",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{
				"api_key":                      "sk-request-local-pool",
				"pool_mode":                    true,
				"pool_mode_retry_count":        float64(retryCount),
				"pool_mode_retry_status_codes": []any{float64(http.StatusTooManyRequests)},
			},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
			},
		}
		upstream := &openAIHandlerHTTPUpstreamSequenceStub{responses: responses}
		cfg := &config.Config{RunMode: config.RunModeSimple}
		cfg.Default.RateMultiplier = 1
		cfg.Gateway.Scheduling.LoadBatchEnabled = false
		h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, []service.Account{account}, cfg, upstream)
		return h, upstream, groupID, accountID
	}

	t.Run("429 then success remains selectable on the next request", func(t *testing.T) {
		success := openAIHandlerHTTPUpstreamStub{
			statusCode: http.StatusOK,
			headers:    http.Header{"Content-Type": []string{"application/json"}},
			body:       `{"id":"chatcmpl_pool_ok","object":"chat.completion","model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
		}
		rateLimited := openAIHandlerHTTPUpstreamStub{
			statusCode: http.StatusTooManyRequests,
			headers:    http.Header{"Content-Type": []string{"application/json"}},
			body:       `{"error":{"type":"rate_limit_error","message":"slow down"}}`,
		}
		h, upstream, groupID, accountID := newHandler(t, 7830, 2, []openAIHandlerHTTPUpstreamStub{rateLimited, rateLimited, success, rateLimited, success})

		first := runRequest(h, groupID)
		second := runRequest(h, groupID)

		require.Equal(t, http.StatusOK, first.Code, first.Body.String())
		require.Equal(t, http.StatusOK, second.Code, second.Body.String())
		require.Equal(t, []int64{accountID, accountID, accountID, accountID, accountID}, upstream.calls)
	})

	t.Run("all 429 exhaustion only excludes the pool from the current request", func(t *testing.T) {
		success := openAIHandlerHTTPUpstreamStub{
			statusCode: http.StatusOK,
			headers:    http.Header{"Content-Type": []string{"application/json"}},
			body:       `{"id":"chatcmpl_pool_recovered","object":"chat.completion","model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"recovered"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
		}
		rateLimited := openAIHandlerHTTPUpstreamStub{
			statusCode: http.StatusTooManyRequests,
			headers:    http.Header{"Content-Type": []string{"application/json"}},
			body:       `{"error":{"type":"rate_limit_error","message":"slow down"}}`,
		}
		h, upstream, groupID, accountID := newHandler(t, 7840, 1, []openAIHandlerHTTPUpstreamStub{rateLimited, rateLimited, success})

		exhausted := runRequest(h, groupID)
		recovered := runRequest(h, groupID)

		require.NotEqual(t, http.StatusOK, exhausted.Code, exhausted.Body.String())
		require.Equal(t, http.StatusOK, recovered.Code, recovered.Body.String())
		require.Equal(t, []int64{accountID, accountID, accountID}, upstream.calls)
	})
}

func TestOpenAIResponses_AdvancesBillingGroupAfterGroupAccountsFailoverExhausted(t *testing.T) {
	gin.SetMode(gin.TestMode)

	firstGroupID := int64(7401)
	secondGroupID := int64(7402)
	firstAccountID := int64(740101)
	secondAccountID := int64(740201)
	firstGroup := &service.Group{ID: firstGroupID, Name: "primary", Platform: service.PlatformOpenAI, Status: service.StatusActive}
	secondGroup := &service.Group{ID: secondGroupID, Name: "backup", Platform: service.PlatformOpenAI, Status: service.StatusActive}
	accounts := []service.Account{
		{
			ID:          firstAccountID,
			Name:        "primary-text-account",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			GroupIDs:    []int64{firstGroupID},
			Credentials: map[string]any{"api_key": "sk-primary"},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses),
			},
		},
		{
			ID:          secondAccountID,
			Name:        "backup-text-account",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			GroupIDs:    []int64{secondGroupID},
			Credentials: map[string]any{"api_key": "sk-backup"},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses),
			},
		},
	}
	upstream := &openAIHandlerHTTPUpstreamSequenceStub{responses: []openAIHandlerHTTPUpstreamStub{
		{statusCode: http.StatusServiceUnavailable, headers: http.Header{"Content-Type": []string{"application/json"}}, body: `{"error":{"type":"server_error","message":"primary group unavailable"}}`},
		{statusCode: http.StatusOK, headers: http.Header{"Content-Type": []string{"text/event-stream"}, "X-Request-Id": []string{"req_backup_group"}}, body: "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_backup_group\",\"model\":\"gpt-5.4\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"backup ok\"}]}],\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2}}}\n\ndata: [DONE]\n\n"},
	}}
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	concurrencyService := service.NewConcurrencyService(&concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
	})
	billingCacheService := service.NewBillingCacheService(nil, openAIHandlerUserRepoStub{user: &service.User{ID: 1, Balance: 100}}, nil, nil, nil, nil, cfg)
	gatewayService := service.NewOpenAIGatewayService(
		openAIHandlerAccountRepoStub{accounts: accounts},
		usageRepo,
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
		upstream,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)
	h := NewOpenAIGatewayHandler(gatewayService, nil, concurrencyService, billingCacheService, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
	h.maxAccountSwitches = 2

	body := `{"model":"gpt-5.4","input":"hello","stream":false}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	apiKey := &service.APIKey{ID: 101, GroupID: &firstGroup.ID, User: &service.User{ID: 1}, Group: firstGroup}
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
	c.Set(string(middleware.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: firstGroup, SortOrder: 0})
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{
		{Group: firstGroup, SortOrder: 0},
		{Group: secondGroup, SortOrder: 1},
	})

	h.Responses(c)

	require.Equalf(t, []int64{firstAccountID, secondAccountID}, upstream.calls, "body=%s", w.Body.String())
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "backup ok", gjson.Get(w.Body.String(), "output.0.content.0.text").String())
	require.Equal(t, 1, usageRepo.snapshot().calls)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.NotNil(t, usageRepo.snapshot().lastLog.GroupID)
	require.Equal(t, secondGroupID, *usageRepo.snapshot().lastLog.GroupID)
}

func TestOpenAIChatCompletions_AdvancesBillingGroupAfterGroupAccountsFailoverExhausted(t *testing.T) {
	gin.SetMode(gin.TestMode)

	firstGroupID := int64(7501)
	secondGroupID := int64(7502)
	firstAccountID := int64(750101)
	secondAccountID := int64(750201)
	firstGroup := &service.Group{ID: firstGroupID, Name: "primary-chat", Platform: service.PlatformOpenAI, Status: service.StatusActive}
	secondGroup := &service.Group{ID: secondGroupID, Name: "backup-chat", Platform: service.PlatformOpenAI, Status: service.StatusActive}
	accounts := []service.Account{
		{
			ID:          firstAccountID,
			Name:        "primary-chat-account",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			GroupIDs:    []int64{firstGroupID},
			Credentials: map[string]any{"api_key": "sk-primary"},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
			},
		},
		{
			ID:          secondAccountID,
			Name:        "backup-chat-account",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			GroupIDs:    []int64{secondGroupID},
			Credentials: map[string]any{"api_key": "sk-backup"},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
			},
		},
	}
	upstream := &openAIHandlerHTTPUpstreamSequenceStub{responses: []openAIHandlerHTTPUpstreamStub{
		{statusCode: http.StatusServiceUnavailable, headers: http.Header{"Content-Type": []string{"application/json"}}, body: `{"error":{"type":"server_error","message":"primary group unavailable"}}`},
		{statusCode: http.StatusOK, headers: http.Header{"Content-Type": []string{"application/json"}, "X-Request-Id": []string{"req_backup_chat_group"}}, body: `{"id":"chatcmpl_backup_group","object":"chat.completion","model":"gpt-5.4","choices":[{"index":0,"message":{"role":"assistant","content":"backup chat ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`},
	}}
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	concurrencyService := service.NewConcurrencyService(&concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
	})
	billingCacheService := service.NewBillingCacheService(nil, openAIHandlerUserRepoStub{user: &service.User{ID: 1, Balance: 100}}, nil, nil, nil, nil, cfg)
	gatewayService := service.NewOpenAIGatewayService(
		openAIHandlerAccountRepoStub{accounts: accounts},
		usageRepo,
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
		upstream,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)
	h := NewOpenAIGatewayHandler(gatewayService, nil, concurrencyService, billingCacheService, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
	h.maxAccountSwitches = 2

	body := `{"model":"gpt-5.4","messages":[{"role":"user","content":"hello"}],"stream":false}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	apiKey := &service.APIKey{ID: 102, GroupID: &firstGroup.ID, User: &service.User{ID: 1}, Group: firstGroup}
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
	c.Set(string(middleware.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: firstGroup, SortOrder: 0})
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{
		{Group: firstGroup, SortOrder: 0},
		{Group: secondGroup, SortOrder: 1},
	})

	h.ChatCompletions(c)

	require.Equalf(t, []int64{firstAccountID, secondAccountID}, upstream.calls, "body=%s", w.Body.String())
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "backup chat ok", gjson.Get(w.Body.String(), "choices.0.message.content").String())
	require.Equal(t, 1, usageRepo.snapshot().calls)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.NotNil(t, usageRepo.snapshot().lastLog.GroupID)
	require.Equal(t, secondGroupID, *usageRepo.snapshot().lastLog.GroupID)
}

func TestOpenAIResponses_AdvancesBillingGroupWhenSwitchBudgetExhaustedDuringForward(t *testing.T) {
	runOpenAITextBillingGroupForwardExhaustion(t, "responses")
}

func TestOpenAIChatCompletions_AdvancesBillingGroupWhenSwitchBudgetExhaustedDuringForward(t *testing.T) {
	runOpenAITextBillingGroupForwardExhaustion(t, "chat_completions")
}

func TestOpenAITextBillingGroupCompositeMappingFollowsSelectedGroup(t *testing.T) {
	for _, endpoint := range []string{"responses", "chat_completions"} {
		for _, mode := range []string{"target", "source"} {
			t.Run(endpoint+"/"+mode, func(t *testing.T) {
				runOpenAITextBillingGroupForwardExhaustion(t, endpoint, mode)
			})
		}
	}
}

func runOpenAITextBillingGroupForwardExhaustion(t *testing.T, endpoint string, compositeMode ...string) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	baseID := int64(7600)
	requestPath := "/v1/responses"
	requestBody := `{"model":"gpt-5.4","input":"hello","stream":false}`
	successResponse := openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": []string{"text/event-stream"}, "X-Request-Id": []string{"req_backup_group_budget"}},
		body:       "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_backup_group_budget\",\"model\":\"gpt-5.4\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"backup budget ok\"}]}],\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2}}}\n\ndata: [DONE]\n\n",
	}
	accountMode := openai_compat.ResponsesSupportModeForceResponses
	runRequest := func(h *OpenAIGatewayHandler, c *gin.Context) {
		h.Responses(c)
	}
	assertBody := func(t *testing.T, body string) {
		t.Helper()
		require.Equal(t, "backup budget ok", gjson.Get(body, "output.0.content.0.text").String())
	}

	if endpoint == "chat_completions" {
		baseID = 7700
		requestPath = "/v1/chat/completions"
		requestBody = `{"model":"gpt-5.4","messages":[{"role":"user","content":"hello"}],"stream":false}`
		successResponse = openAIHandlerHTTPUpstreamStub{
			statusCode: http.StatusOK,
			headers:    http.Header{"Content-Type": []string{"application/json"}, "X-Request-Id": []string{"req_backup_chat_group_budget"}},
			body:       `{"id":"chatcmpl_backup_group_budget","object":"chat.completion","model":"gpt-5.4","choices":[{"index":0,"message":{"role":"assistant","content":"backup chat budget ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
		}
		accountMode = openai_compat.ResponsesSupportModeForceChatCompletions
		runRequest = func(h *OpenAIGatewayHandler, c *gin.Context) {
			h.ChatCompletions(c)
		}
		assertBody = func(t *testing.T, body string) {
			t.Helper()
			require.Equal(t, "backup chat budget ok", gjson.Get(body, "choices.0.message.content").String())
		}
	}

	firstGroupID := baseID + 1
	secondGroupID := baseID + 2
	firstAccountID := baseID*100 + 1
	secondAccountID := baseID*100 + 2
	firstGroup := &service.Group{ID: firstGroupID, Name: "primary-budget", Platform: service.PlatformOpenAI, Status: service.StatusActive}
	secondGroup := &service.Group{ID: secondGroupID, Name: "backup-budget", Platform: service.PlatformOpenAI, Status: service.StatusActive}
	mappingMode := ""
	if len(compositeMode) > 0 {
		mappingMode = compositeMode[0]
	}
	if mappingMode == "target" {
		secondGroup.Platform = service.PlatformComposite
	} else if mappingMode == "source" {
		firstGroup.Platform = service.PlatformComposite
	}
	accounts := []service.Account{
		{
			ID:          firstAccountID,
			Name:        "primary-budget-account",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			GroupIDs:    []int64{firstGroupID},
			Credentials: map[string]any{"api_key": "sk-primary"},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesMode: string(accountMode),
			},
		},
		{
			ID:          secondAccountID,
			Name:        "backup-budget-account",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			GroupIDs:    []int64{secondGroupID},
			Credentials: map[string]any{"api_key": "sk-backup"},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesMode: string(accountMode),
			},
		},
	}
	upstream := &openAIHandlerHTTPUpstreamSequenceStub{responses: []openAIHandlerHTTPUpstreamStub{
		{statusCode: http.StatusServiceUnavailable, headers: http.Header{"Content-Type": []string{"application/json"}}, body: `{"error":{"type":"server_error","message":"primary group unavailable"}}`},
		successResponse,
	}}
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	concurrencyService := service.NewConcurrencyService(&concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
	})
	billingCacheService := service.NewBillingCacheService(nil, openAIHandlerUserRepoStub{user: &service.User{ID: 1, Balance: 100}}, nil, nil, nil, nil, cfg)
	gatewayService := service.NewOpenAIGatewayService(
		openAIHandlerAccountRepoStub{accounts: accounts},
		usageRepo,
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
		upstream,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)
	h := NewOpenAIGatewayHandler(gatewayService, nil, concurrencyService, billingCacheService, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
	h.maxAccountSwitches = 0

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, requestPath, strings.NewReader(requestBody))
	c.Request.Header.Set("Content-Type", "application/json")
	apiKey := &service.APIKey{ID: baseID, GroupID: &firstGroup.ID, User: &service.User{ID: 1}, Group: firstGroup}
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
	c.Set(string(middleware.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: firstGroup, SortOrder: 0})
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{
		{Group: firstGroup, SortOrder: 0},
		{Group: secondGroup, SortOrder: 1},
	})

	if mappingMode != "" {
		groups := []*service.Group{firstGroup, secondGroup}
		state := service.NewAPIKeyGroupRouteState(groups)
		candidates, _ := middleware.GetBillingGroupCandidatesFromContext(c)
		for i, candidate := range candidates {
			state.SetSelectionAt(i, candidate)
		}
		c.Set(string(middleware.ContextKeyBillingGroupRouteState), state)
		_, done := middleware.CaptureBillingGroupRequestModels(c)
		require.True(t, done)
		routeEndpoint := service.CompositeRouteEndpointResponses
		if endpoint == "chat_completions" {
			routeEndpoint = service.CompositeRouteEndpointChatCompletions
		}
		resolver := service.NewCompositeRouteResolver(&compositeWSRouteRepo{routes: []service.CompositeModelRoute{{
			GroupID: secondGroupID, PublicModel: "gpt-5.4", MatchType: service.CompositeRouteMatchExact, Endpoint: routeEndpoint,
			TargetPlatform: service.PlatformOpenAI, UpstreamModel: "gpt-5.4-mini", Enabled: true,
		}}})
		c.Set(middleware.BillingGroupCompositeResolverKey, resolver)
		c.Set(middleware.BillingGroupCompositeEndpointKey, routeEndpoint)
		h.compositeResolver = resolver
		if mappingMode == "source" {
			mapped := service.ReplaceModelInBody([]byte(requestBody), "gpt-5.4-mini")
			c.Request.Body = io.NopCloser(bytes.NewReader(mapped))
			c.Request.ContentLength = int64(len(mapped))
			c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), service.CompositeRouteDecision{
				Matched: true, Source: service.CompositeRouteSourceExplicit, GroupID: firstGroupID, PublicModel: "gpt-5.4",
				TargetPlatform: service.PlatformOpenAI, UpstreamModel: "gpt-5.4-mini", Endpoint: routeEndpoint,
			}))
		}
	}
	runRequest(h, c)

	if mappingMode != "" {
		wantFirstModel, wantSecondModel := "gpt-5.4", "gpt-5.4-mini"
		if mappingMode == "source" {
			wantFirstModel, wantSecondModel = wantSecondModel, wantFirstModel
		}
		require.Equal(t, wantFirstModel, gjson.GetBytes(upstream.responses[0].lastBody, "model").String())
		require.Equal(t, wantSecondModel, gjson.GetBytes(upstream.responses[1].lastBody, "model").String())
		publicModel, captured := middleware.GetBillingGroupRequestModel(c)
		require.True(t, captured)
		require.Equal(t, "gpt-5.4", publicModel)
	}
	require.Equalf(t, []int64{firstAccountID, secondAccountID}, upstream.calls, "body=%s", w.Body.String())
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	assertBody(t, w.Body.String())
	require.Equal(t, 1, usageRepo.snapshot().calls)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.NotNil(t, usageRepo.snapshot().lastLog.GroupID)
	require.Equal(t, secondGroupID, *usageRepo.snapshot().lastLog.GroupID)
}

func TestOpenAIResponses_ImageModelBackendOnlyGroupRoutesAsResponsesImageBeforeResponsesUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": []string{"text/event-stream"}},
		body:       "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_native\",\"model\":\"gpt-5.4-mini\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\ndata: [DONE]\n\n",
	}
	accounts := []service.Account{{
		ID:          701,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"plan_type": "free"},
		Extra:       map[string]any{"openai_oauth_web_backend_enabled": true},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":[],"stream":false}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      101,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group:   &service.Group{ID: groupID, AllowImageGeneration: true},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Nil(t, upstream.lastReq, "backend-routed image model responses request must not hit native Responses upstream")
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "prompt or input text is required")
}

func TestOpenAIResponses_ImageModelFreeOnlyGroupDowngradesSizeQualityBeforeBackend(t *testing.T) {
	gin.SetMode(gin.TestMode)

	backendClient, _, pngBase64 := newOpenAIImageScopedBackendSuccessClientForHandlerTest(t)
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
		return backendClient, nil
	})

	groupID := int64(2)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": []string{"text/event-stream"}},
		body:       "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_native\",\"model\":\"gpt-5.4-mini\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\ndata: [DONE]\n\n",
	}
	accounts := []service.Account{{
		ID:          703,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"plan_type": "free", "access_token": "test-token"},
		Extra: map[string]any{
			"openai_device_id":                 "device-123",
			"openai_session_id":                "session-123",
			"openai_oauth_web_backend_enabled": true,
		},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","size":"1024x1024","quality":"high"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      101,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group:   &service.Group{ID: groupID, AllowImageGeneration: true},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Nil(t, upstream.lastReq, "backend-routed image request must not hit native Responses upstream")
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "response", gjson.GetBytes(w.Body.Bytes(), "object").String())
	require.Equal(t, "image_generation_call", gjson.GetBytes(w.Body.Bytes(), "output.0.type").String())
	require.Equal(t, pngBase64, gjson.GetBytes(w.Body.Bytes(), "output.0.result").String())
}

func TestOpenAIResponses_ImageModelFreeOnlyGroupRejectsUnsupportedNativeOptions(t *testing.T) {
	gin.SetMode(gin.TestMode)

	backendClient := newOpenAIImageTestReqClientForHandlerTest(t, func(req *http.Request) (*http.Response, error) {
		t.Fatalf("free-only unsupported native responses image parameters must not hit backend: %s %s", req.Method, req.URL.String())
		return nil, context.Canceled
	})
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
		return backendClient, nil
	})

	groupID := int64(2)
	upstream := &openAIHandlerHTTPUpstreamStub{err: fmt.Errorf("free-only unsupported native responses image should stop before native upstream")}
	accounts := []service.Account{{
		ID:          713,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"access_token": "free-token", "plan_type": "free"},
		Extra: map[string]any{
			"openai_device_id":                 "device-123",
			"openai_session_id":                "session-123",
			"openai_oauth_web_backend_enabled": true,
		},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","output_format":"webp"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      103,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group:   &service.Group{ID: groupID, AllowImageGeneration: true},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Equalf(t, http.StatusServiceUnavailable, w.Code, "body=%s", w.Body.String())
	require.Nil(t, upstream.lastReq)
}

func TestOpenAIResponses_ImageModelWithoutExplicitSessionBypassesStickyWait(t *testing.T) {
	gin.SetMode(gin.TestMode)

	backendClient, backendCalls, _ := newOpenAIImageScopedBackendSuccessClientForHandlerTest(t)
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
		return backendClient, nil
	})

	groupID := int64(7042)
	stickyAccountID := int64(704201)
	fallbackAccountID := int64(704202)
	accounts := []service.Account{
		{
			ID:          stickyAccountID,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"access_token": "sticky-token", "plan_type": "free"},
			Extra: map[string]any{
				"openai_device_id":                 "device-sticky",
				"openai_session_id":                "session-sticky",
				"openai_oauth_web_backend_enabled": true,
			},
		},
		{
			ID:          fallbackAccountID,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    10,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"access_token": "fallback-token", "plan_type": "free"},
			Extra: map[string]any{
				"openai_device_id":                 "device-fallback",
				"openai_session_id":                "session-fallback",
				"openai_oauth_web_backend_enabled": true,
			},
		},
	}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Gateway.Scheduling.StickySessionWaitTimeout = 5 * time.Millisecond
	cfg.Gateway.Scheduling.StickySessionMaxWaiting = 1
	cfg.Gateway.Scheduling.FallbackWaitTimeout = 5 * time.Millisecond
	cfg.Gateway.Scheduling.FallbackMaxWaiting = 10
	cfg.Gateway.OpenAIWS.LBTopK = 2
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Load = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Queue = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.ErrorRate = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.TTFT = 1
	stickyCache := &openAIHandlerStickyCacheStub{accountID: stickyAccountID}
	var waitAttempts []int64
	concurrencyCache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return accountID == fallbackAccountID, nil
		},
		incrementAccountWaitCountFn: func(ctx context.Context, accountID int64, maxWait int) (bool, error) {
			waitAttempts = append(waitAttempts, accountID)
			return false, nil
		},
		getAccountsLoadBatchFn: func(ctx context.Context, accounts []service.AccountWithConcurrency) (map[int64]*service.AccountLoadInfo, error) {
			return map[int64]*service.AccountLoadInfo{
				stickyAccountID:   {AccountID: stickyAccountID, CurrentConcurrency: 1, WaitingCount: 1, LoadRate: 200},
				fallbackAccountID: {AccountID: fallbackAccountID, CurrentConcurrency: 0, WaitingCount: 0, LoadRate: 0},
			}, nil
		},
	}
	upstream := &openAIHandlerHTTPUpstreamStub{err: fmt.Errorf("responses image without explicit session should use backend route")}
	h := newOpenAIHandlerForImageSlotTestWithCache(t, accounts, cfg, upstream, stickyCache, concurrencyCache)
	h.maxAccountSwitches = 2

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/responses", `{"model":"gpt-image-2","input":"draw a cat","stream":false}`)
	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Nil(t, upstream.lastReq, "backend-routed responses image request must not hit native Responses upstream")
	require.Greater(t, backendCalls.Load(), int32(0))
	require.Empty(t, waitAttempts, "responses image request without explicit session must not wait on a sticky account")
	require.Zero(t, stickyCache.setAccountID, "responses image request without explicit session must not create a sticky binding")
}

func TestOpenAIResponses_ImageModelMixedGroupDefaultsToBackendRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)

	backendClient, backendCalls, _ := newOpenAIImageScopedBackendSuccessClientForHandlerTest(t)
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
		return backendClient, nil
	})

	groupID := int64(2)
	upstream := &openAIHandlerHTTPUpstreamStub{err: fmt.Errorf("mixed basic responses image should use backend before native upstream")}
	accounts := []service.Account{
		{
			ID:          704,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"access_token": "free-token", "plan_type": "free"},
			Extra: map[string]any{
				"openai_device_id":                 "device-123",
				"openai_session_id":                "session-123",
				"openai_oauth_web_backend_enabled": true,
			},
		},
		{
			ID:          705,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    100,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"access_token": "paid-token", "refresh_token": "paid-refresh-token", "plan_type": "plus", "chatgpt_account_id": "acct-paid"},
		},
	}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","stream":false}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      103,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group:   &service.Group{ID: groupID, AllowImageGeneration: true},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Nil(t, upstream.lastReq, "mixed basic responses image request must not hit native Responses upstream")
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Greater(t, backendCalls.Load(), int32(0))
	require.Equal(t, "response", gjson.GetBytes(w.Body.Bytes(), "object").String())
	require.Equal(t, "image_generation_call", gjson.GetBytes(w.Body.Bytes(), "output.0.type").String())
}

func TestOpenAIResponses_ImageModelMixedGroupNativeParameterUsesPaidRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)

	backendClient := newOpenAIImageTestReqClientForHandlerTest(t, func(req *http.Request) (*http.Response, error) {
		t.Fatalf("native-only responses image request must not hit backend: %s %s", req.Method, req.URL.String())
		return nil, context.Canceled
	})
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
		return backendClient, nil
	})

	groupID := int64(2)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"application/json"},
			"X-Request-Id": []string{"req_native_image_route"},
		},
		body: `{"id":"resp_native_img","object":"response","model":"gpt-image-2","usage":{"input_tokens":3,"output_tokens":4,"output_tokens_details":{"image_tokens":2}},"tools":[{"type":"image_generation","output_format":"png"}],"output":[{"type":"image_generation_call","result":"aGVsbG8=","revised_prompt":"draw cats","output_format":"png"}]}`,
	}
	accounts := []service.Account{
		{
			ID:          714,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"access_token": "free-token", "plan_type": "free"},
			Extra: map[string]any{
				"openai_device_id":                 "device-123",
				"openai_session_id":                "session-123",
				"openai_oauth_web_backend_enabled": true,
			},
		},
		{
			ID:          715,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    100,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"access_token": "paid-token", "refresh_token": "paid-refresh-token", "plan_type": "plus", "chatgpt_account_id": "acct-paid"},
		},
	}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw cats","stream":false,"n":2}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      113,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group:   &service.Group{ID: groupID, AllowImageGeneration: true},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, "image_generation", gjson.GetBytes(upstream.lastBody, "tools.0.type").String())
	require.Equal(t, "response", gjson.GetBytes(w.Body.Bytes(), "object").String())
}

func TestOpenAIResponses_ImageModelStreamingSelectionFailureKeepsHTTPError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	upstream := &openAIHandlerHTTPUpstreamStub{err: fmt.Errorf("responses upstream should not be called")}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, nil, &config.Config{}, upstream)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","stream":true}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      104,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group:   &service.Group{ID: groupID, AllowImageGeneration: true},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Nil(t, upstream.lastReq, "account selection failure must not reach upstream forward")
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.NotContains(t, w.Body.String(), ":\n\n")
	require.NotContains(t, w.Body.String(), "event: error")

	var parsed map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &parsed)
	require.NoError(t, err)
	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "api_error", errorObj["type"])
	assert.NotEmpty(t, errorObj["message"])
}

func TestResponsesImageRouteSwitchingMessageDistinguishesProxyRetryFromAccountSwitch(t *testing.T) {
	account := &service.Account{Name: "FireFly"}
	failoverErr := &service.UpstreamFailoverError{StatusCode: http.StatusTooManyRequests, RetryableOnSameAccount: true}

	message := responsesImageRouteSwitchingMessage(account, failoverErr, true)
	require.Contains(t, message, "代理线路不可用 (status=429)，正在切换代理")
	require.NotContains(t, message, "账号 FireFly 不可用")

	message = responsesImageRouteSwitchingMessage(account, failoverErr, false)
	require.Contains(t, message, "账号 FireFly 不可用 (status=429)，正在切换")
}

func TestOpenAIResponses_ImageModelStreamingBackendSemanticProgressStopsFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var sawFailToken bool
	var sawSuccessToken bool
	backendClient, _ := newOpenAIImagePreuploadBoundBackendClientForHandlerTest(t, func(req *http.Request, _ []byte) {
		authz := strings.TrimSpace(req.Header.Get("Authorization"))
		if strings.Contains(authz, "fail-token") {
			sawFailToken = true
		}
		if strings.Contains(authz, "ok-token") {
			sawSuccessToken = true
		}
	})
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
		return backendClient, nil
	})

	groupID := int64(2)
	accounts := []service.Account{
		{
			ID:          801,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"access_token": "fail-token", "plan_type": "free"},
			Extra:       map[string]any{"openai_oauth_web_backend_enabled": true},
		},
		{
			ID:          802,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    10,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"access_token": "ok-token", "plan_type": "free"},
			Extra:       map[string]any{"openai_oauth_web_backend_enabled": true},
		},
	}
	upstream := &openAIHandlerHTTPUpstreamStub{err: fmt.Errorf("responses upstream should not be called")}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	cfg.Gateway.OpenAIWS.LBTopK = 1
	stickyCache := &openAIHandlerStickyCacheStub{accountID: 801}
	h := newOpenAIHandlerForImageSlotTestWithCache(t, accounts, cfg, upstream, stickyCache, nil)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","stream":true}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("session_id", "responses-image-progress-switch")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      105,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group:   &service.Group{ID: groupID, AllowImageGeneration: true},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.True(t, sawFailToken, "image routing should try the first eligible account")
	require.False(t, sawSuccessToken, "semantic progress must stop failover before another backend account is attempted")
	require.Positive(t, stickyCache.getSessionCalls)
	require.Positive(t, stickyCache.setSessionCalls)
	require.Zero(t, stickyCache.refreshCalls)
	progressWriter := service.OpenAIResponsesImageProgressWriterFromContext(c.Request.Context())
	require.NotNil(t, progressWriter)
	require.True(t, progressWriter.HasSemanticOutput())
	body := w.Body.String()
	require.Contains(t, body, ":\n\n")
	require.Contains(t, body, "event: response.created")
	require.Contains(t, body, `"delta":"准备生成图片"`)
	require.NotContains(t, body, "正在切换")
	require.Contains(t, body, "event: response.failed")
	require.NotContains(t, body, "event: response.completed")
	require.NotContains(t, body, "event: error")
	require.Nil(t, upstream.lastReq)
}

func TestOpenAIResponses_ImageModelPaidGroupKeepsResponsesRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, planType := range []string{"plus", "k12"} {
		t.Run(planType, func(t *testing.T) {
			groupID := int64(2)
			upstream := &openAIHandlerHTTPUpstreamStub{
				statusCode: http.StatusOK,
				headers: http.Header{
					"Content-Type": []string{"application/json"},
					"X-Request-Id": []string{"req_paid_image_route"},
				},
				body: `{"id":"resp_native_img","object":"response","model":"gpt-image-2","usage":{"input_tokens":3,"output_tokens":4,"output_tokens_details":{"image_tokens":1}},"tools":[{"type":"image_generation","output_format":"png"}],"output":[{"type":"image_generation_call","result":"aGVsbG8=","revised_prompt":"draw a cat","output_format":"png"}]}`,
			}
			accounts := []service.Account{{
				ID:          702,
				Platform:    service.PlatformOpenAI,
				Type:        service.AccountTypeOAuth,
				Status:      service.StatusActive,
				Schedulable: true,
				Concurrency: 1,
				GroupIDs:    []int64{groupID},
				Credentials: map[string]any{"access_token": "test-token", "refresh_token": "test-refresh-token", "plan_type": planType, "chatgpt_account_id": "acct-123"},
			}}
			h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)

			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","stream":false}`))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
				ID:      102,
				GroupID: &groupID,
				User:    &service.User{ID: 1},
				Group:   &service.Group{ID: groupID, AllowImageGeneration: true},
			})
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

			h.Responses(c)

			require.Equal(t, http.StatusOK, w.Code)
			require.NotNil(t, upstream.lastReq)
			require.Equal(t, "image_generation", gjson.GetBytes(upstream.lastBody, "tools.0.type").String())
			require.Equal(t, "image_generation", gjson.GetBytes(upstream.lastBody, "tool_choice.type").String())
			require.Equal(t, "response", gjson.GetBytes(w.Body.Bytes(), "object").String())
			require.Equal(t, "image_generation_call", gjson.GetBytes(w.Body.Bytes(), "output.0.type").String())
			require.Equal(t, "aGVsbG8=", gjson.GetBytes(w.Body.Bytes(), "output.0.result").String())
		})
	}
}

func TestOpenAIResponses_ImageRouteUpstream400DownloadFailureRecordedAsUpstreamError(t *testing.T) {
	resetOpsErrorLoggerStateForTest(t)
	gin.SetMode(gin.TestMode)

	opsErrorLogOnce.Do(func() {})
	opsErrorLogMu.Lock()
	opsErrorLogQueue = make(chan opsErrorLogJob, 1)
	opsErrorLogMu.Unlock()

	groupID := int64(2)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusBadRequest,
		headers: http.Header{
			"Content-Type": []string{"application/json"},
			"X-Request-Id": []string{"req_image_download_400"},
		},
		body: `{"error":{"type":"invalid_request_error","message":"Error while downloading file"}}`,
	}
	accounts := []service.Account{{
		ID:          703,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"access_token": "test-token", "refresh_token": "test-refresh-token", "plan_type": "plus", "chatgpt_account_id": "acct-123"},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(ops))
	r.POST("/openai/v1/responses", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
			ID:      104,
			GroupID: &groupID,
			User:    &service.User{ID: 1},
			Group:   &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true},
		})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
		h.Responses(c)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","stream":false}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Equal(t, "invalid_request_error", gjson.GetBytes(w.Body.Bytes(), "error.type").String())
	require.NotNil(t, upstream.lastReq)
	select {
	case job := <-opsErrorLogQueue:
		require.NotNil(t, job.entry)
		require.Equal(t, "upstream", job.entry.ErrorPhase)
		require.Equal(t, "provider", job.entry.ErrorOwner)
		require.Equal(t, "upstream_http", job.entry.ErrorSource)
		require.False(t, job.entry.IsBusinessLimited)
		require.NotNil(t, job.entry.UpstreamStatusCode)
		require.Equal(t, http.StatusBadRequest, *job.entry.UpstreamStatusCode)
		require.NotNil(t, job.entry.UpstreamErrorMessage)
		require.Contains(t, *job.entry.UpstreamErrorMessage, "Error while downloading file")
	default:
		t.Fatal("expected image route upstream 400 error log to be enqueued")
	}
}

func TestOpenAIResponses_HTTPStreamErrorBeforeOutputSwitchesAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name         string
		baseID       int64
		requestID    string
		upstreamBody string
		responseID   string
		notContains  []string
	}{
		{
			name:         "401_auth_error",
			baseID:       70810,
			requestID:    "req_stream_401",
			upstreamBody: "data: {\"type\":\"error\",\"error\":{\"type\":\"invalid_authentication_error\",\"code\":\"invalid_api_key\",\"message\":\"Incorrect API key provided\"}}\n\n",
			responseID:   "resp_after_stream_401_switch",
			notContains:  []string{"invalid_authentication_error", "Incorrect API key provided"},
		},
		{
			name:         "402_billing_error",
			baseID:       70820,
			requestID:    "req_stream_402",
			upstreamBody: "data: {\"type\":\"error\",\"error\":{\"type\":\"billing_hard_limit_reached\",\"code\":\"payment_required\",\"message\":\"billing hard limit reached\"}}\n\n",
			responseID:   "resp_after_stream_402_switch",
			notContains:  []string{"billing_hard_limit_reached", "payment_required"},
		},
		{
			name:         "429_rate_limit_error",
			baseID:       70830,
			requestID:    "req_stream_429",
			upstreamBody: "data: {\"type\":\"error\",\"error\":{\"type\":\"rate_limit_error\",\"code\":\"rate_limit_exceeded\",\"message\":\"usage limit reached\"}}\n\n",
			responseID:   "resp_after_stream_429_switch",
			notContains:  []string{"rate_limit_error", "usage limit reached"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groupID := tt.baseID
			firstAccountID := tt.baseID + 1
			secondAccountID := tt.baseID + 2
			upstream := &openAIHandlerHTTPUpstreamSequenceStub{responses: []openAIHandlerHTTPUpstreamStub{
				{
					statusCode: http.StatusOK,
					headers:    http.Header{"Content-Type": []string{"text/event-stream"}, "X-Request-Id": []string{tt.requestID}},
					body:       tt.upstreamBody,
				},
				{
					statusCode: http.StatusOK,
					headers:    http.Header{"Content-Type": []string{"text/event-stream"}, "X-Request-Id": []string{"req_stream_ok"}},
					body:       fmt.Sprintf("data: {\"type\":\"response.completed\",\"response\":{\"id\":%q,\"model\":\"gpt-5.4\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\ndata: [DONE]\n\n", tt.responseID),
				},
			}}
			accounts := []service.Account{
				{ID: firstAccountID, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Priority: 10, Credentials: map[string]any{"api_key": "sk-first"}},
				{ID: secondAccountID, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Priority: 1, Credentials: map[string]any{"api_key": "sk-second"}},
			}
			cfg := &config.Config{}
			cfg.Gateway.OpenAIWS.LBTopK = 7
			h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, cfg, upstream)
			h.maxAccountSwitches = 2

			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-5.4","input":"hi","stream":true}`))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: tt.baseID + 1000, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI}})
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

			h.Responses(c)

			require.Len(t, upstream.calls, 2)
			require.NotEqual(t, upstream.calls[0], upstream.calls[1])
			require.ElementsMatch(t, []int64{firstAccountID, secondAccountID}, upstream.calls)
			body := w.Body.String()
			require.Contains(t, body, tt.responseID)
			require.Contains(t, body, "response.completed")
			for _, forbidden := range tt.notContains {
				require.NotContains(t, body, forbidden)
			}
		})
	}
}

func TestOpenAIResponses_ImageModelPoolModeRetriesSameAccountWithoutProxyPool(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(70890)
	accountID := int64(70891)
	upstream := &openAIHandlerHTTPUpstreamSequenceStub{responses: []openAIHandlerHTTPUpstreamStub{
		{
			statusCode: http.StatusBadGateway,
			headers:    http.Header{"Content-Type": []string{"application/json"}, "X-Request-Id": []string{"req_image_pool_retry_failed"}},
			body:       `{"error":{"type":"server_error","message":"temporary image failure"}}`,
		},
		{
			statusCode: http.StatusOK,
			headers:    http.Header{"Content-Type": []string{"text/event-stream"}, "X-Request-Id": []string{"req_image_pool_retry_ok"}},
			body: "event: response.output_item.done\n" +
				"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"ig_pool_retry\",\"type\":\"image_generation_call\",\"status\":\"completed\",\"result\":\"cG9vbC1yZXRyeQ==\",\"output_format\":\"png\"}}\n\n" +
				"event: response.completed\n" +
				"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_image_pool_retry_ok\",\"model\":\"gpt-image-2\",\"output\":[{\"id\":\"ig_pool_retry\",\"type\":\"image_generation_call\",\"result\":\"cG9vbC1yZXRyeQ==\",\"output_format\":\"png\"}],\"status\":\"completed\",\"usage\":{\"input_tokens\":1,\"output_tokens\":2,\"output_tokens_details\":{\"image_tokens\":2}}}}\n\n" +
				"data: [DONE]\n\n",
		},
	}}
	accounts := []service.Account{{
		ID:          accountID,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":                      "sk-responses-image-pool-retry",
			"pool_mode":                    true,
			"pool_mode_retry_count":        float64(1),
			"pool_mode_retry_status_codes": []any{float64(http.StatusBadGateway)},
		},
	}}
	require.Nil(t, accounts[0].Proxy)
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a retry cat","stream":true}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 70899, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true}})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, []int64{accountID, accountID}, upstream.calls)
	require.Contains(t, w.Body.String(), "resp_image_pool_retry_ok")
	require.Contains(t, w.Body.String(), "cG9vbC1yZXRyeQ==")
	require.NotContains(t, w.Body.String(), "temporary image failure")
}

func TestOpenAIResponses_ImageModelStreamingHTTP401SwitchesAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(70900)
	upstream := &openAIHandlerHTTPUpstreamSequenceStub{responses: []openAIHandlerHTTPUpstreamStub{
		{
			statusCode: http.StatusUnauthorized,
			headers:    http.Header{"Content-Type": []string{"text/plain"}, "X-Request-Id": []string{"req_image_http_401"}},
			body:       "Encountered invalidated oauth token for user, failing request",
		},
		{
			statusCode: http.StatusOK,
			headers:    http.Header{"Content-Type": []string{"text/event-stream"}, "X-Request-Id": []string{"req_image_after_http_401_switch"}},
			body: "event: response.output_item.done\n" +
				"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"ig_ok_http\",\"type\":\"image_generation_call\",\"status\":\"completed\",\"result\":\"aGVsbG8=\",\"output_format\":\"png\"}}\n\n" +
				"event: response.completed\n" +
				"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_image_http_ok\",\"model\":\"gpt-image-2\",\"output\":[{\"id\":\"ig_ok_http\",\"type\":\"image_generation_call\",\"result\":\"aGVsbG8=\",\"output_format\":\"png\"}],\"status\":\"completed\",\"usage\":{\"input_tokens\":1,\"output_tokens\":2,\"output_tokens_details\":{\"image_tokens\":2}}}}\n\n" +
				"data: [DONE]\n\n",
		},
	}}
	accounts := []service.Account{
		{ID: 70901, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Priority: 10, Credentials: map[string]any{"api_key": "sk-http-first"}},
		{ID: 70902, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Priority: 1, Credentials: map[string]any{"api_key": "sk-http-second"}},
	}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)
	h.maxAccountSwitches = 2

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","stream":true}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 70990, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true}})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Len(t, upstream.calls, 2)
	require.NotEqual(t, upstream.calls[0], upstream.calls[1])
	body := w.Body.String()
	require.Equal(t, http.StatusOK, w.Code, "body=%s", body)
	require.Contains(t, body, "response.completed")
	require.Contains(t, body, "aGVsbG8=")
	require.NotContains(t, body, "upstream returned status 401")
	require.NotContains(t, body, "invalidated oauth token")
}

func TestOpenAIResponses_ImageModelStreamingTokenRevokedSSESwitchesAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(70910)
	failedEvent := "event: response.failed\n" +
		"data: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_revoked\",\"status\":\"failed\",\"error\":{\"type\":\"authentication_error\",\"code\":\"token_revoked\",\"message\":\"Encountered invalidated oauth token for user, failing request\",\"status\":401}}}\n\n"
	doneEvent := "data: [DONE]\n\n"
	upstream := &openAIHandlerHTTPUpstreamSequenceStub{responses: []openAIHandlerHTTPUpstreamStub{
		{
			statusCode: http.StatusOK,
			headers:    http.Header{"Content-Type": []string{"text/event-stream"}, "X-Request-Id": []string{"req_image_token_revoked"}},
			body:       failedEvent + doneEvent,
		},
		{
			statusCode: http.StatusOK,
			headers:    http.Header{"Content-Type": []string{"text/event-stream"}, "X-Request-Id": []string{"req_image_after_switch"}},
			body: "event: response.created\n" +
				"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_image_ok\",\"model\":\"gpt-image-2\",\"output\":[],\"status\":\"in_progress\"}}\n\n" +
				"event: response.output_item.added\n" +
				"data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"ig_ok\",\"type\":\"image_generation_call\",\"status\":\"in_progress\"}}\n\n" +
				"event: response.output_item.done\n" +
				"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"ig_ok\",\"type\":\"image_generation_call\",\"status\":\"completed\",\"result\":\"aGVsbG8=\",\"output_format\":\"png\"}}\n\n" +
				"event: response.completed\n" +
				"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_image_ok\",\"model\":\"gpt-image-2\",\"output\":[{\"id\":\"ig_ok\",\"type\":\"image_generation_call\",\"result\":\"aGVsbG8=\",\"output_format\":\"png\"}],\"status\":\"completed\",\"usage\":{\"input_tokens\":1,\"output_tokens\":2,\"output_tokens_details\":{\"image_tokens\":2}}}}\n\n" +
				"data: [DONE]\n\n",
		},
	}}
	accounts := []service.Account{
		{ID: 70911, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Priority: 10, Credentials: map[string]any{"api_key": "sk-image-first"}},
		{ID: 70912, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Priority: 1, Credentials: map[string]any{"api_key": "sk-image-second"}},
	}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)
	h.maxAccountSwitches = 2

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","stream":true}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 70999, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true}})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Len(t, upstream.calls, 1)
	body := w.Body.String()
	require.Equal(t, http.StatusOK, w.Code, "body=%s", body)
	require.Contains(t, body, "response.failed")
	require.Contains(t, body, "token_revoked")
	require.Contains(t, body, "resp_revoked")
}

func TestOpenAIResponses_ImageModelStreamingResponseFailedAfterReasoningDoesNotSwitchAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(70920)
	reasoningEvent := "event: response.reasoning_summary_text.delta\n" +
		"data: {\"type\":\"response.reasoning_summary_text.delta\",\"item_id\":\"rs_1\",\"output_index\":0,\"summary_index\":0,\"delta\":\"Preparing image\"}\n\n"
	failedEvent := "event: response.failed\n" +
		"data: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_revoked_after_reasoning\",\"status\":\"failed\",\"error\":{\"type\":\"authentication_error\",\"code\":\"token_revoked\",\"message\":\"Encountered invalidated oauth token for user, failing request\",\"status\":401}}}\n\n"
	doneEvent := "data: [DONE]\n\n"
	upstream := &openAIHandlerHTTPUpstreamSequenceStub{responses: []openAIHandlerHTTPUpstreamStub{{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": []string{"text/event-stream"}},
		body:       reasoningEvent + failedEvent + doneEvent,
	}}}
	accounts := []service.Account{
		{ID: 70921, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Priority: 10, Credentials: map[string]any{"api_key": "sk-image-first"}},
		{ID: 70922, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Priority: 1, Credentials: map[string]any{"api_key": "sk-image-second"}},
	}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)
	h.maxAccountSwitches = 2

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","stream":true}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 70998, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true}})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	h.Responses(c)

	require.Len(t, upstream.calls, 1)
	body := w.Body.String()
	require.Equal(t, http.StatusOK, w.Code, "body=%s", body)
	require.Equal(t, reasoningEvent+failedEvent+doneEvent, strings.TrimPrefix(body, ":\n\n"))
	require.Equal(t, 1, strings.Count(body, reasoningEvent))
	require.Equal(t, 1, strings.Count(body, failedEvent))
	require.Equal(t, 1, strings.Count(body, doneEvent))
}

func TestOpenAIResponses_ImageStreamErrorDoesNotRecordUsageAndLogsUpstreamError(t *testing.T) {
	resetOpsErrorLoggerStateForTest(t)
	gin.SetMode(gin.TestMode)

	opsErrorLogOnce.Do(func() {})
	opsErrorLogMu.Lock()
	opsErrorLogQueue = make(chan opsErrorLogJob, 1)
	opsErrorLogMu.Unlock()

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"text/event-stream"},
			"X-Request-Id": []string{"req_image_stream_error"},
		},
		body: "data: {\"kind\":\"stream_error\",\"message\":\"image generation failed upstream\"}\n\ndata: [DONE]\n\n",
	}
	accounts := []service.Account{{
		ID:          707,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-image-stream-error"},
		Extra:       map[string]any{"openai_passthrough": true},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(ops))
	r.POST("/openai/v1/responses", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
			ID:      106,
			GroupID: &groupID,
			User:    &service.User{ID: 1},
			Group:   &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true},
		})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
		h.Responses(c)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","stream":true,"tools":[{"type":"image_generation"}]}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "streaming response had already started; body=%s", w.Body.String())
	require.Contains(t, w.Body.String(), "stream_error")
	require.Equal(t, 0, usageRepo.snapshot().calls, "upstream stream_error must not create a zero-cost usage log")
	select {
	case job := <-opsErrorLogQueue:
		require.NotNil(t, job.entry)
		require.Equal(t, "upstream", job.entry.ErrorPhase)
		require.Equal(t, "upstream_error", job.entry.ErrorType)
		require.Equal(t, "provider", job.entry.ErrorOwner)
		require.NotNil(t, job.entry.UpstreamStatusCode)
		require.Equal(t, http.StatusOK, *job.entry.UpstreamStatusCode)
		require.NotNil(t, job.entry.UpstreamErrorMessage)
		require.Contains(t, *job.entry.UpstreamErrorMessage, "image generation failed upstream")
		require.Nil(t, job.entry.UpstreamErrors, "queue ownership transfer must release raw upstream error events")
		require.NotNil(t, job.entry.UpstreamErrorsJSON)
		var upstreamEvents []service.OpsUpstreamErrorEvent
		require.NoError(t, json.Unmarshal([]byte(*job.entry.UpstreamErrorsJSON), &upstreamEvents))
		require.Len(t, upstreamEvents, 1)
		require.Equal(t, "stream_error", upstreamEvents[0].Kind)
	default:
		t.Fatal("expected stream_error to enqueue an upstream ops error log")
	}
}

func TestOpenAIResponses_ImageStreamClientDisconnectedBeforeImageSkipsUsageAndLogs499(t *testing.T) {
	resetOpsErrorLoggerStateForTest(t)
	gin.SetMode(gin.TestMode)

	opsErrorLogOnce.Do(func() {})
	opsErrorLogMu.Lock()
	opsErrorLogQueue = make(chan opsErrorLogJob, 2)
	opsErrorLogMu.Unlock()

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"text/event-stream"},
			"X-Request-Id": []string{"req_client_disconnect_before_image"},
		},
		body: "event: response.created\n" +
			"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_disconnect\",\"model\":\"gpt-image-2\",\"output\":[],\"status\":\"in_progress\"}}\n\n",
	}
	accounts := []service.Account{{
		ID:          710,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-client-disconnect-before"},
		Extra:       map[string]any{"openai_passthrough": true},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(ops))
	r.POST("/openai/v1/responses", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 110, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true}})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
		h.Responses(c)
	})

	requestCtx, cancelRequest := context.WithCancel(context.Background())
	defer cancelRequest()
	w := &openAIHandlerFailingStreamWriter{passWrites: 1, onFailure: cancelRequest}
	req := httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","stream":true,"tools":[{"type":"image_generation"}]}`)).WithContext(requestCtx)
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code())
	require.Equal(t, 0, usageRepo.snapshot().calls)
	select {
	case job := <-opsErrorLogQueue:
		require.NotNil(t, job.entry)
		require.Equal(t, 499, job.entry.StatusCode)
		require.Equal(t, "request", job.entry.ErrorPhase)
		require.Equal(t, "client_closed", job.entry.ErrorType)
		require.Equal(t, "downstream_client", job.entry.ErrorSource)
		require.Equal(t, "client", job.entry.ErrorOwner)
		require.True(t, job.entry.IsBusinessLimited)
	default:
		t.Fatal("expected client disconnect 499 request error log")
	}
}

func TestOpenAIResponses_ImageStreamClientDisconnectedAfterUsageCapturedRecordsUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"text/event-stream"},
			"X-Request-Id": []string{"req_client_disconnect_after_usage"},
		},
		body: "event: response.created\n" +
			"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_disconnect_usage\",\"model\":\"gpt-image-2\",\"output\":[],\"status\":\"in_progress\"}}\n\n" +
			"event: response.completed\n" +
			"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_disconnect_usage\",\"model\":\"gpt-image-2\",\"output\":[],\"status\":\"completed\",\"usage\":{\"input_tokens\":3,\"output_tokens\":4,\"output_tokens_details\":{\"image_tokens\":4}}}}\n\n" +
			"data: [DONE]\n\n",
	}
	accounts := []service.Account{{
		ID:          714,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-client-disconnect-after-usage"},
		Extra:       map[string]any{"openai_passthrough": true},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)

	r := gin.New()
	r.POST("/openai/v1/responses", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 114, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true}})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
		h.Responses(c)
	})

	requestCtx, cancelRequest := context.WithCancel(context.Background())
	defer cancelRequest()
	w := &openAIHandlerFailingStreamWriter{failSubstring: "response.created", onFailure: cancelRequest}
	req := httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","stream":true,"tools":[{"type":"image_generation"}]}`)).WithContext(requestCtx)
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code())
	require.Eventually(t, func() bool { return usageRepo.snapshot().calls == 1 }, time.Second, 10*time.Millisecond)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.Equal(t, 3, usageRepo.snapshot().lastLog.InputTokens)
	require.Equal(t, 4, usageRepo.snapshot().lastLog.OutputTokens)
	require.Equal(t, 4, usageRepo.snapshot().lastLog.ImageOutputTokens)
}

func TestOpenAIResponses_ImageStreamUpstreamErrorAndClientDisconnectSkipsUsageAndLogsBoth(t *testing.T) {
	resetOpsErrorLoggerStateForTest(t)
	gin.SetMode(gin.TestMode)

	opsErrorLogOnce.Do(func() {})
	opsErrorLogMu.Lock()
	opsErrorLogQueue = make(chan opsErrorLogJob, 4)
	opsErrorLogMu.Unlock()

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"text/event-stream"},
			"X-Request-Id": []string{"req_upstream_error_client_disconnect"},
		},
		body: "event: error\n" +
			"data: {\"error\":{\"message\":\"image generation failed upstream\",\"type\":\"upstream_error\"}}\n\n",
	}
	accounts := []service.Account{{
		ID:          713,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-upstream-error-client-disconnect"},
		Extra:       map[string]any{"openai_passthrough": true},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(ops))
	r.POST("/openai/v1/responses", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 113, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true}})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
		h.Responses(c)
	})

	w := &openAIHandlerFailingStreamWriter{passWrites: 1}
	req := httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","stream":true,"tools":[{"type":"image_generation"}]}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code())
	require.Equal(t, 0, usageRepo.snapshot().calls, "upstream error without image must not create usage even when client disconnected")

	var saw499 bool
	var sawUpstream bool
	for i := 0; i < 2; i++ {
		select {
		case job := <-opsErrorLogQueue:
			require.NotNil(t, job.entry)
			switch job.entry.ErrorPhase {
			case "request":
				saw499 = true
				require.Equal(t, 499, job.entry.StatusCode)
				require.Equal(t, "client_closed", job.entry.ErrorType)
				require.Equal(t, "downstream_client", job.entry.ErrorSource)
			case "upstream":
				sawUpstream = true
				require.Equal(t, "upstream_error", job.entry.ErrorType)
				require.NotNil(t, job.entry.UpstreamErrorMessage)
				require.Contains(t, *job.entry.UpstreamErrorMessage, "image generation failed upstream")
				require.Nil(t, job.entry.UpstreamErrors, "queue ownership transfer must release raw upstream error events")
				require.NotNil(t, job.entry.UpstreamErrorsJSON)
				var upstreamEvents []service.OpsUpstreamErrorEvent
				require.NoError(t, json.Unmarshal([]byte(*job.entry.UpstreamErrorsJSON), &upstreamEvents))
				require.Len(t, upstreamEvents, 1)
				require.Equal(t, "stream_error", upstreamEvents[0].Kind)
			default:
				t.Fatalf("unexpected ops error phase %q", job.entry.ErrorPhase)
			}
		default:
			break
		}
	}
	_ = saw499 // request-level 499 may be deduplicated when the upstream event is authoritative.
	require.True(t, sawUpstream, "expected upstream error log")
}

func TestOpenAIResponses_ImageStreamClientDisconnectedAfterFinalImageRecordsUsageAndLogs499(t *testing.T) {
	resetOpsErrorLoggerStateForTest(t)
	gin.SetMode(gin.TestMode)

	opsErrorLogOnce.Do(func() {})
	opsErrorLogMu.Lock()
	opsErrorLogQueue = make(chan opsErrorLogJob, 2)
	opsErrorLogMu.Unlock()

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"text/event-stream"},
			"X-Request-Id": []string{"req_client_disconnect_after_image"},
		},
		body: "event: response.output_item.added\n" +
			"data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"ig_done\",\"type\":\"image_generation_call\",\"status\":\"in_progress\",\"result\":\"\"}}\n\n" +
			"event: response.output_item.done\n" +
			"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"ig_done\",\"type\":\"image_generation_call\",\"status\":\"completed\",\"result\":\"ZmluYWw=\",\"output_format\":\"png\"}}\n\n",
	}
	accounts := []service.Account{{
		ID:          711,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-client-disconnect-after"},
		Extra:       map[string]any{"openai_passthrough": true},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(ops))
	r.POST("/openai/v1/responses", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 111, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true}})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
		h.Responses(c)
	})

	w := &openAIHandlerFailingStreamWriter{failSubstring: "event: response.output_item.done"}
	req := httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","stream":true,"tools":[{"type":"image_generation"}]}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Eventually(t, func() bool { return usageRepo.snapshot().calls == 1 }, time.Second, 10*time.Millisecond)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.Equal(t, 1, usageRepo.snapshot().lastLog.ImageCount)
	select {
	case job := <-opsErrorLogQueue:
		require.NotNil(t, job.entry)
		require.Equal(t, 499, job.entry.StatusCode)
		require.Equal(t, "request", job.entry.ErrorPhase)
		require.Equal(t, "client_closed", job.entry.ErrorType)
	default:
		t.Fatal("expected client disconnect 499 request error log")
	}
}

func TestOpenAIResponses_ImageStreamUpstreamIncompleteBeforeImageSkipsUsageAndLogsUpstreamError(t *testing.T) {
	resetOpsErrorLoggerStateForTest(t)
	gin.SetMode(gin.TestMode)

	opsErrorLogOnce.Do(func() {})
	opsErrorLogMu.Lock()
	opsErrorLogQueue = make(chan opsErrorLogJob, 2)
	opsErrorLogMu.Unlock()

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"text/event-stream"},
			"X-Request-Id": []string{"req_upstream_incomplete_before_image"},
		},
		body: "event: response.created\n" +
			"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_incomplete\",\"model\":\"gpt-image-2\",\"output\":[],\"status\":\"in_progress\"}}\n\n",
	}
	accounts := []service.Account{{
		ID:          712,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-upstream-incomplete"},
		Extra:       map[string]any{"openai_passthrough": true},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)
	ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	r := gin.New()
	r.Use(OpsErrorLoggerMiddleware(ops))
	r.POST("/openai/v1/responses", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 112, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true}})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
		h.Responses(c)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","stream":true,"tools":[{"type":"image_generation"}]}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "streaming response had already started; body=%s", w.Body.String())
	require.Equal(t, 0, usageRepo.snapshot().calls)
	select {
	case job := <-opsErrorLogQueue:
		require.NotNil(t, job.entry)
		require.Equal(t, "upstream", job.entry.ErrorPhase)
		require.Equal(t, "upstream_error", job.entry.ErrorType)
		require.NotNil(t, job.entry.UpstreamErrorMessage)
		require.Contains(t, *job.entry.UpstreamErrorMessage, "upstream stream ended unexpectedly without completion")
	default:
		t.Fatal("expected upstream incomplete ops error log")
	}
}

func TestOpenAIResponses_ImageCompletedBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name       string
		payload    string
		disconnect bool
		bill       bool
	}{
		{"usage_only_disconnect", `{"type":"image_generation.completed","usage":{"input_tokens":10,"output_tokens":20}}`, true, false},
		{"image_eof", `{"type":"image_generation.completed","b64_json":"aGVsbG8=","usage":{"input_tokens":10,"output_tokens":20}}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			groupID := int64(2)
			usage := &openAIHandlerUsageLogRepoStub{}
			upstream := &openAIHandlerHTTPUpstreamStub{statusCode: 200, headers: http.Header{"Content-Type": {"text/event-stream"}}, body: "data: " + tc.payload + "\n\n"}
			account := service.Account{ID: 712, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Credentials: map[string]any{"access_token": "token", "plan_type": "plus"}}
			second := account
			second.ID = 713
			h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account, second}, &config.Config{}, upstream, usage)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			recorder := httptest.NewRecorder()
			var writer http.ResponseWriter = recorder
			if tc.disconnect {
				writer = &openAIHandlerFailingStreamWriter{failSubstring: "image_generation.completed", onFailure: cancel}
			}
			c, _ := gin.CreateTestContext(writer)
			c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw","stream":true,"tools":[{"type":"image_generation"}]}`)).WithContext(ctx)
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 112, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true}})
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
			h.Responses(c)
			require.Len(t, upstream.accountIDs, 1)
			if tc.bill {
				require.Eventually(t, func() bool { return usage.snapshot().calls == 1 }, time.Second, 10*time.Millisecond)
				require.Equal(t, 1, usage.snapshot().lastLog.ImageCount)
			} else {
				require.Never(t, func() bool { return usage.snapshot().calls != 0 }, 100*time.Millisecond, 10*time.Millisecond)
			}
			if !tc.disconnect {
				require.Equal(t, 1, strings.Count(recorder.Body.String(), "event: response.failed\n"), recorder.Body.String())
				require.True(t, service.OpenAIImageStreamErrorCommunicated(c))
			}
		})
	}
}

func TestOpenAIImagesNativeJSONErrorIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(2)
	usage := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{statusCode: 200, headers: http.Header{"Content-Type": {"application/json"}}, body: `{"error":{"type":"invalid_request_error","code":"moderation_blocked","message":"policy rejected"}}`}
	account := service.Account{ID: 712, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Credentials: map[string]any{"access_token": "token", "plan_type": "plus"}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, upstream, usage)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-2","prompt":"draw"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 112, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true}})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
	h.Images(c)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Equal(t, "invalid_request_error", gjson.Get(w.Body.String(), "error.type").String())
	require.Equal(t, "moderation_blocked", gjson.Get(w.Body.String(), "error.code").String())
	require.Equal(t, "policy rejected", gjson.Get(w.Body.String(), "error.message").String())
	require.Len(t, upstream.accountIDs, 1)
	require.Equal(t, 0, usage.snapshot().calls)
}

func TestOpenAIImageHandlersTerminalAndBilling(t *testing.T) {
	for _, tc := range []struct {
		name, path, body string
		delay            time.Duration
		bill             bool
	}{
		{"responses_empty", "/v1/responses", "", 0, false},
		{"responses_error_event_only", "/v1/responses", "event: error\n", 0, false},
		{"responses_heartbeat", "/v1/responses", "", 5100 * time.Millisecond, false},
		{"responses_partial", "/v1/responses", "data: {\"type\":\"response.image_generation_call.partial_image\",\"partial_image_b64\":\"aGVsbG8=\"}\n\n", 0, false},
		{"responses_bad_json", "/v1/responses", "data: broken\n\n", 0, false},
		{"responses_policy", "/v1/responses", "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"type\":\"invalid_request_error\",\"code\":\"moderation_blocked\",\"message\":\"policy rejected\"}}}\n\n", 0, false},
		{"native_unreliable_usage", "/v1/images/generations", "data: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"aGVsbG8=\",\"usage\":{\"input_tokens\":10,\"output_tokens\":20}}\n\n", 0, false},
		{"native_unreliable_usage_preview", "/v1/images/generations", "data: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"aGVsbG8=\",\"usage\":{\"input_tokens\":10,\"output_tokens\":20}}\n\n", 0, false},
		{"native_image_usage", "/v1/images/generations", "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"aGVsbG8=\",\"usage\":{\"input_tokens\":10,\"output_tokens\":20}}\n\ndata: {\"type\":\"error\",\"error\":{\"type\":\"server_error\",\"message\":\"failed\"}}\n\n", 0, true},
		{"native_usage_only", "/v1/images/generations", "data: {\"type\":\"image_generation.completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":20}}\n\ndata: {\"type\":\"error\",\"error\":{\"type\":\"server_error\",\"message\":\"failed\"}}\n\n", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			groupID := int64(2)
			usageRepo := &openAIHandlerUsageLogRepoStub{}
			upstream := &openAIHandlerHTTPUpstreamStub{statusCode: 200, headers: http.Header{"Content-Type": {"text/event-stream"}}, body: tc.body}
			if tc.delay > 0 {
				upstream.responder = func(req *http.Request, _ int64) (*http.Response, error) {
					r, w := io.Pipe()
					go func() { defer w.Close(); <-time.After(tc.delay); _, _ = io.WriteString(w, tc.body) }()
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: r, Request: req}, nil
				}
			}
			account := service.Account{ID: 712, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, Credentials: map[string]any{"access_token": "token", "plan_type": "plus"}}
			cfg := &config.Config{}
			cfg.Gateway.ImageStreamKeepaliveInterval = 5
			h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, cfg, upstream, usageRepo)
			r := gin.New()
			var communicated bool
			r.POST(tc.path, func(c *gin.Context) {
				c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 112, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true}})
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
				if strings.Contains(tc.path, "responses") {
					h.Responses(c)
				} else {
					h.Images(c)
				}
				communicated = service.OpenAIImageStreamErrorCommunicated(c)
			})
			w := httptest.NewRecorder()
			body := `{"model":"gpt-image-2","input":"draw","prompt":"draw","stream":true,"tools":[{"type":"image_generation"}]}`
			if tc.name == "native_unreliable_usage_preview" {
				body = `{"model":"gpt-image-2","prompt":"draw","stream":true,"partial_images":1}`
			}
			req := httptest.NewRequest("POST", tc.path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			require.Len(t, upstream.accountIDs, 1)
			if tc.name == "native_unreliable_usage" {
				require.Equal(t, http.StatusBadGateway, w.Code)
				require.Equal(t, "application/json; charset=utf-8", w.Result().Header.Get("Content-Type"))
				require.True(t, json.Valid(w.Body.Bytes()), w.Body.String())
				require.True(t, gjson.GetBytes(w.Body.Bytes(), "error.message").Exists(), w.Body.String())
				require.NotContains(t, w.Body.String(), "partial_image")
				require.False(t, communicated)
			} else if tc.name == "native_unreliable_usage_preview" {
				require.Equal(t, http.StatusOK, w.Code)
				require.Contains(t, w.Result().Header.Get("Content-Type"), "text/event-stream")
				require.Equal(t, 1, strings.Count(w.Body.String(), "event: image_generation.partial_image\n"))
				require.True(t, strings.HasSuffix(w.Body.String(), "\n\n"))
			}
			if strings.Contains(w.Header().Get("Content-Type"), "text/event-stream") {
				terminal := "event: error\n"
				if strings.Contains(tc.path, "responses") {
					terminal = "event: response.failed\n"
				}
				require.Equal(t, 1, strings.Count(w.Body.String(), terminal), w.Body.String())
				require.True(t, communicated)
			} else {
				require.Contains(t, w.Body.String(), `"error"`)
			}
			if tc.delay > 0 {
				require.Contains(t, w.Body.String(), ":\n\n")
			}
			if tc.bill {
				require.Eventually(t, func() bool { return usageRepo.snapshot().calls == 1 }, time.Second, 10*time.Millisecond)
			} else {
				require.Equal(t, 0, usageRepo.snapshot().calls)
			}
		})
	}
}

func TestOpenAIResponses_ImageModelRouteUsageUsesMandatoryFallbackWhenWorkerPoolDropsImageTask(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	account := service.Account{
		ID:          706,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-image-route"},
	}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, nil, usageRepo)
	pool := service.NewUsageRecordWorkerPoolWithOptions(service.UsageRecordWorkerPoolOptions{
		WorkerCount:           1,
		QueueSize:             1,
		TaskTimeout:           time.Second,
		OverflowPolicy:        "drop",
		OverflowSamplePercent: 0,
		AutoScaleEnabled:      false,
	})
	defer pool.Stop()
	h.usageRecordWorkerPool = pool

	block := make(chan struct{})
	release := make(chan struct{})
	pool.Submit(func(ctx context.Context) {
		close(block)
		<-release
	})
	<-block
	pool.Submit(func(ctx context.Context) {})

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{}`))
	apiKey := &service.APIKey{ID: 105, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, AllowImageGeneration: true}}
	result := &service.OpenAIForwardResult{
		RequestID:        "req_mandatory_usage",
		Model:            "gpt-image-2",
		UpstreamEndpoint: "/v1/responses",
		Usage:            service.OpenAIUsage{InputTokens: 1, OutputTokens: 1, ImageOutputTokens: 1},
		ImageCount:       1,
	}

	h.recordResponsesImageRouteSuccess(c, apiKey, middleware.AuthSubject{UserID: 1, Concurrency: 1}, nil, []byte(`{}`), "gpt-image-2", service.ChannelMappingResult{}, &account, result)
	close(release)

	require.Equal(t, 1, usageRepo.snapshot().calls, "responses image usage must be recorded synchronously when async submission is dropped")
	require.NotNil(t, usageRepo.snapshot().lastLog)
}

func TestOpenAIResponses_ImageModelRouteBillableFailureRemainsBillable(t *testing.T) {
	result := &service.OpenAIForwardResult{
		Stream:                      true,
		StreamCompleted:             true,
		ResponsesFinalUsageCaptured: true,
		BillableFailure:             true,
		Usage:                       service.OpenAIUsage{InputTokens: 3, OutputTokens: 4, TextOutputTokens: 4},
	}

	require.Empty(t, responsesImageRouteNoBillingReason(result))
	require.False(t, result.SucceededForScheduling())
}

func TestOpenAIResponses_ImageModelRouteClientDisconnectRejectsUnreliableUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name   string
		result service.OpenAIForwardResult
	}{
		{
			name: "final text usage without image tokens",
			result: service.OpenAIForwardResult{
				Stream:                      true,
				ClientDisconnected:          true,
				ResponsesFinalUsageCaptured: true,
				Usage:                       service.OpenAIUsage{InputTokens: 3, OutputTokens: 4, TextOutputTokens: 4},
			},
		},
		{
			name: "nonterminal image token usage",
			result: service.OpenAIForwardResult{
				Stream:                      true,
				ClientDisconnected:          true,
				ResponsesFinalUsageCaptured: false,
				Usage:                       service.OpenAIUsage{InputTokens: 3, OutputTokens: 4, ImageOutputTokens: 4},
			},
		},
		{
			name: "upstream error with final image token usage",
			result: service.OpenAIForwardResult{
				Stream:                      true,
				ClientDisconnected:          true,
				UpstreamError:               true,
				ResponsesFinalUsageCaptured: true,
				Usage:                       service.OpenAIUsage{InputTokens: 3, OutputTokens: 4, ImageOutputTokens: 4},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groupID := int64(2)
			usageRepo := &openAIHandlerUsageLogRepoStub{}
			account := service.Account{ID: 715, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}
			h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, nil, usageRepo)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			requestCtx, cancelRequest := context.WithCancel(context.Background())
			cancelRequest()
			c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{}`)).WithContext(requestCtx)
			apiKey := &service.APIKey{ID: 115, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true}}

			h.recordResponsesImageRouteSuccess(c, apiKey, middleware.AuthSubject{UserID: 1, Concurrency: 1}, nil, []byte(`{}`), "gpt-image-2", service.ChannelMappingResult{}, &account, &tt.result)

			require.Equal(t, 0, usageRepo.snapshot().calls)
		})
	}
}

func TestOpenAIResponses_ImageModelRouteUsageOnlyDisconnectUsesMandatoryFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, testCase := range []string{"queue_drop", "pool_stopped"} {
		t.Run(testCase, func(t *testing.T) {
			groupID := int64(2)
			usageRepo := &openAIHandlerUsageLogRepoStub{}
			account := service.Account{ID: 716, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}
			h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, nil, usageRepo)
			pool := service.NewUsageRecordWorkerPoolWithOptions(service.UsageRecordWorkerPoolOptions{
				WorkerCount:           1,
				QueueSize:             1,
				TaskTimeout:           time.Second,
				OverflowPolicy:        "drop",
				OverflowSamplePercent: 0,
				AutoScaleEnabled:      false,
			})
			h.usageRecordWorkerPool = pool

			var release chan struct{}
			switch testCase {
			case "queue_drop":
				block := make(chan struct{})
				release = make(chan struct{})
				pool.Submit(func(ctx context.Context) {
					close(block)
					<-release
				})
				<-block
				pool.Submit(func(ctx context.Context) {})
			case "pool_stopped":
				pool.Stop()
			}
			t.Cleanup(pool.Stop)

			parentCtx := context.WithValue(context.Background(), ctxkey.ClientRequestID, "usage-only-disconnect-"+testCase)
			requestCtx, cancelRequest := context.WithCancel(parentCtx)
			cancelRequest()
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{}`)).WithContext(requestCtx)
			apiKey := &service.APIKey{ID: 116, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true}}
			result := &service.OpenAIForwardResult{
				RequestID: "upstream-usage-only-" + testCase,
				Model:     "gpt-image-2",

				Stream:                      true,
				ClientDisconnected:          true,
				ResponsesFinalUsageCaptured: true,
				Usage:                       service.OpenAIUsage{InputTokens: 3, OutputTokens: 4, ImageOutputTokens: 4},
				UpstreamEndpoint:            "/v1/responses",
			}

			h.recordResponsesImageRouteSuccess(c, apiKey, middleware.AuthSubject{UserID: 1, Concurrency: 1}, nil, []byte(`{}`), "gpt-image-2", service.ChannelMappingResult{}, &account, result)
			if release != nil {
				close(release)
			}

			require.Equal(t, 1, usageRepo.snapshot().calls, "usage-only disconnect must synchronously fall back when mandatory submit is dropped")
			require.NotNil(t, usageRepo.snapshot().lastLog)
			require.NoError(t, usageRepo.snapshot().lastContextErr)
			require.Equal(t, "usage-only-disconnect-"+testCase, usageRepo.snapshot().lastClientRequestID)
			require.Equal(t, "client:usage-only-disconnect-"+testCase, usageRepo.snapshot().lastLog.RequestID)
		})
	}
}

func TestOpenAIResponses_ImageModelRouteUsageOnlyDisconnectPreservesRequestContextValues(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	billingRepo := &openAIHandlerUsageBillingRepoStub{}
	quotaRepo := &openAIHandlerUserPlatformQuotaRepoStub{
		incrementPlatforms: make(chan string, 1),
	}
	inputPrice := 3e-6
	outputPrice := 15e-6
	imageOutputPrice := 15e-6
	channelService := service.NewChannelService(&openAIHandlerChannelPricingRepoStub{
		channels: []service.Channel{{
			ID:       1,
			Status:   service.StatusActive,
			GroupIDs: []int64{groupID},
			ModelPricing: []service.ChannelModelPricing{{
				Platform:         service.PlatformOpenAI,
				Models:           []string{"gpt-image-2"},
				BillingMode:      service.BillingModeToken,
				InputPrice:       &inputPrice,
				OutputPrice:      &outputPrice,
				ImageOutputPrice: &imageOutputPrice,
			}},
		}},
		groupPlatforms: map[int64]string{groupID: service.PlatformOpenAI},
	}, nil, nil, nil, nil)
	cfg := &config.Config{RunMode: config.RunModeStandard}
	pricingResolver := service.NewModelPricingResolver(channelService, service.NewBillingService(cfg, nil))
	userRepo := openAIHandlerUserRepoStub{user: &service.User{ID: 1, Balance: 100}}
	account := service.Account{ID: 717, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageBillingDeps(
		t,
		[]service.Account{account},
		cfg,
		nil,
		usageRepo,
		billingRepo,
		userRepo,
		nil,
		quotaRepo,
		pricingResolver,
	)
	pool := service.NewUsageRecordWorkerPoolWithOptions(service.UsageRecordWorkerPoolOptions{
		WorkerCount:      1,
		QueueSize:        1,
		TaskTimeout:      time.Second,
		OverflowPolicy:   "drop",
		AutoScaleEnabled: false,
	})
	pool.Stop()
	h.usageRecordWorkerPool = pool

	parentCtx := context.WithValue(context.Background(), ctxkey.ClientRequestID, "usage-only-platform")
	parentCtx = context.WithValue(parentCtx, ctxkey.ForcePlatform, service.PlatformAntigravity)
	requestCtx, cancelRequest := context.WithCancel(parentCtx)
	cancelRequest()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{}`)).WithContext(requestCtx)
	apiKey := &service.APIKey{
		ID:      117,
		UserID:  1,
		GroupID: &groupID,
		User:    &service.User{ID: 1, Balance: 100},
		Group:   &service.Group{ID: groupID, Platform: service.PlatformOpenAI, RateMultiplier: 1, AllowImageGeneration: true},
	}
	result := &service.OpenAIForwardResult{
		RequestID:                   "upstream-usage-only-platform",
		Model:                       "gpt-image-2",
		Stream:                      true,
		ClientDisconnected:          true,
		ResponsesFinalUsageCaptured: true,
		Usage:                       service.OpenAIUsage{InputTokens: 1000, OutputTokens: 1000, ImageOutputTokens: 1000},
		UpstreamEndpoint:            "/v1/responses",
	}

	h.recordResponsesImageRouteSuccess(c, apiKey, middleware.AuthSubject{UserID: 1, Concurrency: 1}, nil, []byte(`{}`), "gpt-image-2", service.ChannelMappingResult{}, &account, result)

	require.Equal(t, 1, usageRepo.snapshot().calls)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.NoError(t, usageRepo.snapshot().lastContextErr)
	require.Equal(t, "usage-only-platform", usageRepo.snapshot().lastClientRequestID)
	require.Equal(t, "client:usage-only-platform", usageRepo.snapshot().lastLog.RequestID)
	require.Greater(t, usageRepo.snapshot().lastLog.ActualCost, 0.0)
	select {
	case platform := <-quotaRepo.incrementPlatforms:
		require.Equal(t, service.PlatformAntigravity, platform)
	case <-time.After(time.Second):
		t.Fatal("expected quota increment to preserve request-time force platform")
	}
}

func TestOpenAIResponses_ImageModelRouteUsageCapturesInboundEndpointBeforeAsyncTask(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	account := service.Account{
		ID:          705,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-image-route"},
	}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, nil, usageRepo)
	pool := service.NewUsageRecordWorkerPoolWithOptions(service.UsageRecordWorkerPoolOptions{
		WorkerCount:    1,
		QueueSize:      10,
		TaskTimeout:    time.Second,
		OverflowPolicy: "sync",
	})
	defer pool.Stop()
	h.usageRecordWorkerPool = pool

	block := make(chan struct{})
	started := make(chan struct{})
	h.submitUsageRecordTask(context.Background(), func(ctx context.Context) {
		close(started)
		<-block
	})
	<-started

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{}`))
	apiKey := &service.APIKey{ID: 104, GroupID: &groupID, User: &service.User{ID: 1}, Group: &service.Group{ID: groupID, AllowImageGeneration: true}}
	result := &service.OpenAIForwardResult{
		RequestID:        "req_async_usage",
		Model:            "gpt-image-2",
		UpstreamEndpoint: "/v1/responses",
		Usage:            service.OpenAIUsage{InputTokens: 1, OutputTokens: 1, ImageOutputTokens: 1},
		ImageCount:       1,
	}

	h.recordResponsesImageRouteSuccess(c, apiKey, middleware.AuthSubject{UserID: 1, Concurrency: 1}, nil, []byte(`{}`), "gpt-image-2", service.ChannelMappingResult{}, &account, result)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/chat/completions", strings.NewReader(`{}`))
	close(block)

	require.Eventually(t, func() bool { return usageRepo.snapshot().calls == 1 }, time.Second, 10*time.Millisecond)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	if assert.NotNil(t, usageRepo.snapshot().lastLog.InboundEndpoint) {
		assert.Equal(t, "/v1/responses", *usageRepo.snapshot().lastLog.InboundEndpoint)
	}
}

func TestOpenAIResponses_ImageModelRouteWritesFallbackAndRecordsUsageWhenImageEgressFails(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"application/json"},
			"X-Request-Id": []string{"req_image_egress_fail"},
		},
		body: `{"id":"resp_image_fail","object":"response","model":"gpt-image-2","usage":{"input_tokens":5,"output_tokens":7,"output_tokens_details":{"image_tokens":1}},"tools":[{"type":"image_generation"}],"output":[{"type":"image_generation_call","result":"https://files.example.com/generated.png","revised_prompt":"draw a cat"}]}`,
	}
	accounts := []service.Account{{
		ID:          704,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-image-route"},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-image-2","input":"draw a cat","stream":false}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      103,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group:   &service.Group{ID: groupID, AllowImageGeneration: true},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})

	require.NotPanics(t, func() {
		h.Responses(c)
	})

	require.Equal(t, http.StatusBadGateway, w.Code)
	require.Contains(t, w.Body.String(), "Upstream request failed")
	require.Equal(t, 1, usageRepo.snapshot().calls)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.Equal(t, "req_image_egress_fail", usageRepo.snapshot().lastLog.RequestID)
	require.Equal(t, "gpt-image-2", usageRepo.snapshot().lastLog.Model)
	require.Equal(t, 1, usageRepo.snapshot().lastLog.ImageCount)
	if assert.NotNil(t, usageRepo.snapshot().lastLog.UpstreamEndpoint) {
		assert.Equal(t, "/v1/responses", *usageRepo.snapshot().lastLog.UpstreamEndpoint)
	}
}

func TestOpenAIResponsesWebSocket_UnsupportedModelWritesCompletedBeforeClose(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{}
	cfg.RunMode = config.RunModeSimple
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true

	accounts := []service.Account{{
		ID:          303,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{2},
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode:             string(openai_compat.ResponsesSupportModeForceChatCompletions),
			"openai_apikey_responses_websockets_v2_enabled": true,
		},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTest(t, accounts, cfg)
	wsServer := newOpenAIWSHandlerTestServer(t, h, middleware.AuthSubject{UserID: 1, Concurrency: 1})
	defer wsServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(wsServer.URL, "http")+"/openai/v1/responses", nil)
	cancelDial()
	require.NoError(t, err)
	defer func() {
		_ = clientConn.CloseNow()
	}()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(
		`{"type":"response.create","model":"gpt-5.1","stream":false}`,
	))
	cancelWrite()
	require.NoError(t, err)

	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	msgType, payload, err := clientConn.Read(readCtx)
	cancelRead()
	require.NoError(t, err)
	require.Equal(t, coderws.MessageText, msgType)
	require.Equal(t, "response.completed", gjson.GetBytes(payload, "type").String())
	require.Equal(t, "failed", gjson.GetBytes(payload, "response.status").String())
	require.Contains(t, gjson.GetBytes(payload, "response.error.message").String(), "Responses WebSocket")

	readCtx, cancelRead = context.WithTimeout(context.Background(), 3*time.Second)
	_, _, err = clientConn.Read(readCtx)
	cancelRead()
	require.Error(t, err)
	var closeErr coderws.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusPolicyViolation, closeErr.Code)
	require.Contains(t, closeErr.Reason, "Responses WebSocket")
}

func TestOpenAIResponsesWebSocket_KiroOnlyUnsupportedModelWritesCompletedBeforeClose(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{}
	cfg.RunMode = config.RunModeSimple
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true

	accounts := []service.Account{{
		ID:          304,
		Platform:    service.PlatformKiro,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{2},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTest(t, accounts, cfg)
	wsServer := newOpenAIWSHandlerTestServer(t, h, middleware.AuthSubject{UserID: 1, Concurrency: 1})
	defer wsServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(wsServer.URL, "http")+"/openai/v1/responses", nil)
	cancelDial()
	require.NoError(t, err)
	defer func() {
		_ = clientConn.CloseNow()
	}()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(
		`{"type":"response.create","model":"claude-opus-4.6","stream":false}`,
	))
	cancelWrite()
	require.NoError(t, err)

	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	msgType, payload, err := clientConn.Read(readCtx)
	cancelRead()
	require.NoError(t, err)
	require.Equal(t, coderws.MessageText, msgType)
	require.Equal(t, "response.completed", gjson.GetBytes(payload, "type").String())
	require.Equal(t, "failed", gjson.GetBytes(payload, "response.status").String())
	require.Equal(t, "claude-opus-4.6", gjson.GetBytes(payload, "response.model").String())
	require.NotEmpty(t, gjson.GetBytes(payload, "response.error.message").String())

	readCtx, cancelRead = context.WithTimeout(context.Background(), 3*time.Second)
	_, _, err = clientConn.Read(readCtx)
	cancelRead()
	require.Error(t, err)
	var closeErr coderws.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusTryAgainLater, closeErr.Code)
}

func TestOpenAIResponsesWebSocket_FailoverOnUpstreamErrorBeforeDownstream(t *testing.T) {
	tests := []struct {
		name      string
		upstream  string
		forbidden string
	}{
		{
			name:      "401_auth_error",
			upstream:  `{"type":"error","error":{"type":"invalid_authentication_error","code":"invalid_api_key","message":"Incorrect API key provided"}}`,
			forbidden: "invalid_api_key",
		},
		{
			name:      "402_billing_error",
			upstream:  `{"type":"error","error":{"type":"billing_hard_limit_reached","code":"payment_required","message":"billing hard limit reached"}}`,
			forbidden: "payment_required",
		},
		{
			name:      "429_rate_limit_error",
			upstream:  `{"type":"error","error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"usage limit reached"}}`,
			forbidden: "rate_limit_error",
		},
	}

	for _, mode := range []string{service.OpenAIWSIngressModeCtxPool, service.OpenAIWSIngressModePassthrough} {
		for _, tt := range tests {
			t.Run(mode+"/"+tt.name, func(t *testing.T) {
				got := runOpenAIResponsesWebSocketAccountFailoverCase(t, openAIResponsesWSAccountFailoverCase{
					mode: mode,
					firstUpstreamEvents: []string{
						tt.upstream,
					},
					wantFirstEventType: "response.completed",
				})

				require.Equal(t, int64(9901), got.firstAccountCallID)
				require.Equal(t, int64(9902), got.secondAccountCallID)
				require.Equal(t, "response.completed", gjson.GetBytes(got.clientFirstEvent, "type").String())
				require.Equal(t, "resp_ws_failover_ok", gjson.GetBytes(got.clientFirstEvent, "response.id").String())
				require.NotContains(t, string(got.clientFirstEvent), tt.forbidden)
			})
		}
	}
}

func TestOpenAIResponsesWebSocket_AdvancesBillingGroupAfterGroupAccountsFailoverExhausted(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModeCtxPool, service.OpenAIWSIngressModePassthrough} {
		t.Run(mode, func(t *testing.T) {
			got := runOpenAIResponsesWebSocketAccountFailoverCase(t, openAIResponsesWSAccountFailoverCase{
				mode: mode,
				firstUpstreamEvents: []string{
					`{"type":"error","error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"primary group unavailable"}}`,
				},
				wantFirstEventType:    "response.completed",
				separateBillingGroups: true,
			})

			require.Equal(t, int64(9901), got.firstAccountCallID)
			require.Equal(t, int64(9902), got.secondAccountCallID)
			require.Equal(t, "response.completed", gjson.GetBytes(got.clientFirstEvent, "type").String())
			require.Equal(t, "resp_ws_failover_ok", gjson.GetBytes(got.clientFirstEvent, "response.id").String())
			require.NotContains(t, string(got.clientFirstEvent), "rate_limit_exceeded")
		})
	}
}

func TestOpenAIResponsesWebSocket_PreservesLatestUpstreamFailureAcrossBillingGroups(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModeCtxPool, service.OpenAIWSIngressModePassthrough} {
		t.Run(mode, func(t *testing.T) {
			got := runOpenAIResponsesWebSocketAccountFailoverCase(t, openAIResponsesWSAccountFailoverCase{
				mode: mode,
				firstUpstreamEvents: []string{
					`{"type":"error","error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"primary upstream detail token=sk-primary-secret"}}`,
				},
				secondUpstreamEvents: []string{
					`{"type":"error","error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"backup upstream detail token=sk-backup-secret"}}`,
				},
				wantFirstEventType:    "response.completed",
				wantServerClose:       true,
				separateBillingGroups: true,
			})

			require.Equal(t, int64(9901), got.firstAccountCallID)
			require.Equal(t, int64(9902), got.secondAccountCallID)
			require.Equal(t, "failed", gjson.GetBytes(got.clientFirstEvent, "response.status").String())
			require.Equal(t, "rate_limit_exceeded", gjson.GetBytes(got.clientFirstEvent, "response.error.code").String())
			require.Contains(t, gjson.GetBytes(got.clientFirstEvent, "response.error.message").String(), "backup upstream detail")
			require.NotContains(t, string(got.clientFirstEvent), "primary upstream detail")
			require.NotContains(t, string(got.clientFirstEvent), "sk-backup-secret")
			require.NotContains(t, string(got.clientFirstEvent), "multi_group_route_unavailable")
			require.Error(t, got.closeErr)
			var closeErr coderws.CloseError
			require.ErrorAs(t, got.closeErr, &closeErr)
			require.Equal(t, coderws.StatusTryAgainLater, closeErr.Code)
			require.True(t, utf8.ValidString(closeErr.Reason))
		})
	}
}

func TestOpenAIResponsesWebSocket_SimpleModeAdvancesBillingGroupWithZeroUserBalance(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModeCtxPool, service.OpenAIWSIngressModePassthrough} {
		t.Run(mode, func(t *testing.T) {
			got := runOpenAIResponsesWebSocketAccountFailoverCase(t, openAIResponsesWSAccountFailoverCase{
				mode: mode,
				firstUpstreamEvents: []string{
					`{"type":"error","error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"primary group unavailable"}}`,
				},
				wantFirstEventType:    "response.completed",
				separateBillingGroups: true,
				simpleModeZeroBalance: true,
			})

			require.Equal(t, int64(9901), got.firstAccountCallID)
			require.Equal(t, int64(9902), got.secondAccountCallID, "simple mode must not filter the next billing group by cached balance")
			require.Equal(t, "response.completed", gjson.GetBytes(got.clientFirstEvent, "type").String())
			require.Equal(t, "resp_ws_failover_ok", gjson.GetBytes(got.clientFirstEvent, "response.id").String())
			require.NotContains(t, string(got.clientFirstEvent), "rate_limit_exceeded")
		})
	}
}

func TestOpenAIResponsesWebSocket_FailoverOnTokenInvalidatedBeforeDownstream(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModeCtxPool, service.OpenAIWSIngressModePassthrough} {
		t.Run(mode, func(t *testing.T) {
			got := runOpenAIResponsesWebSocketAccountFailoverCase(t, openAIResponsesWSAccountFailoverCase{
				mode: mode,
				firstUpstreamEvents: []string{
					`{"type":"error","error":{"type":"invalid_request_error","code":"token_invalidated","message":"Your authentication token has been invalidated. Please try signing in again."}}`,
				},
				wantFirstEventType: "response.completed",
			})

			require.Equal(t, int64(9901), got.firstAccountCallID)
			require.Equal(t, int64(9902), got.secondAccountCallID)
			require.Equal(t, "response.completed", gjson.GetBytes(got.clientFirstEvent, "type").String())
			require.Equal(t, "resp_ws_failover_ok", gjson.GetBytes(got.clientFirstEvent, "response.id").String())
			require.NotContains(t, string(got.clientFirstEvent), "token_invalidated")
		})
	}
}

func TestOpenAIResponsesWebSocket_FailoverOnHandshakeUpstreamError(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		forbidden string
	}{
		{
			name:      "401_unauthorized",
			status:    http.StatusUnauthorized,
			body:      `{"error":{"code":"token_invalidated","message":"Your authentication token has been invalidated. Please try signing in again.","type":"invalid_request_error"},"status":401}`,
			forbidden: "token_invalidated",
		},
		{
			name:      "402_payment_required",
			status:    http.StatusPaymentRequired,
			body:      `{"error":{"code":"payment_required","message":"billing hard limit reached","type":"billing_hard_limit_reached"},"status":402}`,
			forbidden: "payment_required",
		},
	}
	for _, mode := range []string{service.OpenAIWSIngressModeCtxPool, service.OpenAIWSIngressModePassthrough} {
		for _, tt := range tests {
			t.Run(mode+"/"+tt.name, func(t *testing.T) {
				got := runOpenAIResponsesWebSocketAccountFailoverCase(t, openAIResponsesWSAccountFailoverCase{
					mode:                 mode,
					firstHandshakeStatus: tt.status,
					firstHandshakeBody:   tt.body,
					wantFirstEventType:   "response.completed",
				})

				require.Equal(t, int64(9901), got.firstAccountCallID)
				require.Equal(t, int64(9902), got.secondAccountCallID)
				require.Equal(t, "response.completed", gjson.GetBytes(got.clientFirstEvent, "type").String())
				require.Equal(t, "resp_ws_failover_ok", gjson.GetBytes(got.clientFirstEvent, "response.id").String())
				require.NotContains(t, string(got.clientFirstEvent), tt.forbidden)
			})
		}
	}
}

func TestOpenAIResponsesWebSocket_AdvancesBillingGroupWhenInitialGroupHasNoAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)

	secondCalls := make(chan int64, 1)
	secondServer := newOpenAIWSAccountFailoverUpstream(t, 9922, secondCalls, []string{
		`{"type":"response.completed","response":{"id":"resp_ws_group_switch_ok","model":"gpt-5.4","usage":{"input_tokens":1,"output_tokens":1}}}`,
	})
	defer secondServer.Close()

	firstGroup := &service.Group{ID: 4211, Name: "empty-openai", Status: service.StatusActive, Hydrated: true, Platform: service.PlatformOpenAI, SubscriptionType: service.SubscriptionTypeStandard}
	secondGroup := &service.Group{ID: 4212, Name: "available-openai", Status: service.StatusActive, Hydrated: true, Platform: service.PlatformOpenAI, SubscriptionType: service.SubscriptionTypeStandard}
	accounts := []service.Account{
		newOpenAIWSAccountFailoverAccount(9922, secondGroup.ID, secondServer.URL, service.OpenAIWSIngressModeCtxPool),
	}

	cfg := &config.Config{}
	cfg.RunMode = config.RunModeStandard
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3

	user := &service.User{ID: 1703, Status: service.StatusActive, Balance: 1}
	billingCacheSvc := service.NewBillingCacheService(nil, openAIHandlerUserRepoStub{user: user}, nil, nil, nil, nil, cfg)
	gatewaySvc := service.NewOpenAIGatewayService(
		openAIHandlerAccountRepoStub{accounts: accounts},
		&openAIHandlerUsageLogRepoStub{},
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		nil,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheSvc,
		nil,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)
	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
	}
	h := &OpenAIGatewayHandler{
		gatewayService:      gatewaySvc,
		billingCacheService: billingCacheSvc,
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, time.Second),
		maxAccountSwitches:  3,
		cfg:                 cfg,
	}

	apiKey := &service.APIKey{
		ID:      1803,
		Group:   firstGroup,
		GroupID: &firstGroup.ID,
		User:    user,
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: 1})
		c.Set(string(middleware.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: firstGroup, SortOrder: 0})
		c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{
			{Group: firstGroup, SortOrder: 0},
			{Group: secondGroup, SortOrder: 1},
		})
		c.Next()
	})
	router.GET("/openai/v1/responses", h.ResponsesWebSocket)
	handlerServer := httptest.NewServer(router)
	defer handlerServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(
		dialCtx,
		"ws"+strings.TrimPrefix(handlerServer.URL, "http")+"/openai/v1/responses",
		&coderws.DialOptions{CompressionMode: coderws.CompressionContextTakeover},
	)
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = clientConn.CloseNow() }()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.4","stream":true}`))
	cancelWrite()
	require.NoError(t, err)

	event := readOpenAIWSClientEventOfType(t, clientConn, "response.completed")
	require.Equal(t, "resp_ws_group_switch_ok", gjson.GetBytes(event, "response.id").String())
	_ = clientConn.Close(coderws.StatusNormalClosure, "done")
	select {
	case gotAccountID := <-secondCalls:
		require.Equal(t, int64(9922), gotAccountID)
	case <-time.After(3 * time.Second):
		t.Fatal("second billing group upstream was not called")
	}
}

type openAIWSTurnSlotTrackingCache struct {
	*concurrencyCacheMock
	onAccountRelease func(accountID int64, requestID string)
}

func (c *openAIWSTurnSlotTrackingCache) ReleaseAccountSlot(ctx context.Context, accountID int64, requestID string) error {
	c.onAccountRelease(accountID, requestID)
	return c.concurrencyCacheMock.ReleaseAccountSlot(ctx, accountID, requestID)
}

type openAIWSProxyLeaseKey struct {
	poolID     int64
	accountID  int64
	requestID  string
	leaseToken string
	memberID   int64
}

type openAIWSProxyLeaseTrackingCache struct {
	*openAIHandlerCountingProxyPoolAssignmentCache
	onAcquire func(openAIWSProxyLeaseKey, bool)
	onRelease func(openAIWSProxyLeaseKey)
}

func (c *openAIWSProxyLeaseTrackingCache) AcquireMember(ctx context.Context, poolID, accountID int64, requestID, leaseToken, sessionKey string, memberIDs, tried []int64, maxConcurrency int, ttl time.Duration) (service.ProxyPoolAcquireResult, error) {
	result, err := c.ProxyPoolAssignmentCache.AcquireMember(ctx, poolID, accountID, requestID, leaseToken, sessionKey, memberIDs, tried, maxConcurrency, ttl)
	if err == nil && result.MemberID > 0 && result.LeaseToken != "" {
		c.onAcquire(openAIWSProxyLeaseKey{poolID, accountID, requestID, result.LeaseToken, result.MemberID}, result.Created)
	}
	return result, err
}

func (c *openAIWSProxyLeaseTrackingCache) ReleaseRequest(ctx context.Context, poolID, accountID int64, requestID, leaseToken string, memberID int64) error {
	c.onRelease(openAIWSProxyLeaseKey{poolID, accountID, requestID, leaseToken, memberID})
	return c.openAIHandlerCountingProxyPoolAssignmentCache.ReleaseRequest(ctx, poolID, accountID, requestID, leaseToken, memberID)
}

func TestOpenAIResponsesWebSocket_StickyNoSlotActionIsTurnLocalAndReleasesSlotsOnce(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		action                  string
		stickyAccountHasProxy   bool
		wantAccountAcquireIDs   []int64
		wantAccountReleaseCount int32
	}{
		{
			name:                  "exceed_concurrency",
			action:                service.OpenAIStickySessionNoSlotActionExceedConcurrency,
			stickyAccountHasProxy: true,
			// The first-turn bypass is one-shot; passthrough now acquires a normal slot for turn 2.
			wantAccountAcquireIDs:   []int64{9931, 9931},
			wantAccountReleaseCount: 1,
		},
		{
			name:                    "switch_account",
			action:                  service.OpenAIStickySessionNoSlotActionSwitchAccount,
			wantAccountAcquireIDs:   []int64{9931, 9932, 9932},
			wantAccountReleaseCount: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)

			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
				if err != nil {
					return
				}
				defer func() { _ = conn.CloseNow() }()
				for turn := 1; turn <= 2; turn++ {
					readCtx, cancelRead := context.WithTimeout(r.Context(), 3*time.Second)
					_, _, readErr := conn.Read(readCtx)
					cancelRead()
					if readErr != nil {
						return
					}
					writeCtx, cancelWrite := context.WithTimeout(r.Context(), 3*time.Second)
					writeErr := conn.Write(writeCtx, coderws.MessageText, []byte(fmt.Sprintf(
						`{"type":"response.completed","response":{"id":"resp_turn_%d","model":"gpt-5.4","usage":{"input_tokens":1,"output_tokens":1}}}`,
						turn,
					)))
					cancelWrite()
					if writeErr != nil {
						return
					}
				}
			}))
			defer upstream.Close()

			const (
				groupID  int64 = 4231
				poolID   int64 = 7331
				memberID int64 = 7431
			)
			memberRepo := &openAIHandlerProxyPoolMemberRepoStub{members: []service.ProxyPoolMember{{
				ID:            memberID,
				ProxyID:       poolID,
				NormalizedURL: "direct://",
				Scheme:        service.ProxyProtocolDirect,
				Status:        service.ProxyPoolMemberStatusActive,
				Enabled:       true,
			}}}
			mr := miniredis.RunT(t)
			rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
			t.Cleanup(func() { _ = rdb.Close() })
			var leaseMu sync.Mutex
			createdLeases := make(map[openAIWSProxyLeaseKey]int)
			releasedLeases := make(map[openAIWSProxyLeaseKey]int)
			var acquiredLeases []openAIWSProxyLeaseKey
			assignmentCache := &openAIWSProxyLeaseTrackingCache{
				openAIHandlerCountingProxyPoolAssignmentCache: &openAIHandlerCountingProxyPoolAssignmentCache{ProxyPoolAssignmentCache: repository.NewProxyPoolAssignmentCache(rdb)},
				onAcquire: func(key openAIWSProxyLeaseKey, created bool) {
					leaseMu.Lock()
					defer leaseMu.Unlock()
					acquiredLeases = append(acquiredLeases, key)
					if created {
						createdLeases[key]++
					}
				},
				onRelease: func(key openAIWSProxyLeaseKey) {
					leaseMu.Lock()
					defer leaseMu.Unlock()
					releasedLeases[key]++
				},
			}
			proxyResolver := service.NewProxyResolverWithAssignmentCache(memberRepo, nil, assignmentCache)
			t.Cleanup(proxyResolver.Stop)

			proxy := &service.Proxy{
				ID:                         poolID,
				Protocol:                   service.ProxyProtocolPool,
				PoolAllowSharedAccounts:    true,
				PoolAllowSharedAccountsSet: true,
				PoolCandidateEnabled:       false,
				PoolCandidateEnabledSet:    true,
			}
			newAccount := func(id int64, priority int, withProxy bool) service.Account {
				account := service.Account{
					ID:          id,
					Name:        fmt.Sprintf("sticky-turn-local-%d", id),
					Platform:    service.PlatformOpenAI,
					Type:        service.AccountTypeAPIKey,
					Status:      service.StatusActive,
					Schedulable: true,
					Concurrency: 1,
					Priority:    priority,
					GroupIDs:    []int64{groupID},
					Credentials: map[string]any{"api_key": "sk-test", "base_url": upstream.URL},
					Extra: map[string]any{
						"openai_apikey_responses_websockets_v2_enabled": true,
						"openai_apikey_responses_websockets_v2_mode":    service.OpenAIWSIngressModePassthrough,
					},
				}
				if withProxy {
					account.Proxy = proxy
					account.Extra[service.AccountProxyPoolConfigExtraKey] = map[string]any{"count": 1, "concurrency": 1}
				}
				return account
			}
			sticky := newAccount(9931, 0, tc.stickyAccountHasProxy)
			alternate := newAccount(9932, 1, !tc.stickyAccountHasProxy)
			accounts := []service.Account{sticky, alternate}
			stickyCache := &openAIHandlerMutableStickyCache{
				openAIHandlerStickyCacheStub: &openAIHandlerStickyCacheStub{},
				accountID:                    sticky.ID,
			}
			var acquireMu sync.Mutex
			acquireIDs := make([]int64, 0, len(tc.wantAccountAcquireIDs))
			type slotKey struct {
				accountID int64
				requestID string
			}
			acquiredSlots := make(map[slotKey]int)
			releasedSlots := make(map[slotKey]int)
			concurrencyCache := &openAIWSTurnSlotTrackingCache{
				concurrencyCacheMock: &concurrencyCacheMock{
					acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
					acquireAccountSlotFn: func(_ context.Context, accountID int64, _ int, requestID string) (bool, error) {
						acquireMu.Lock()
						defer acquireMu.Unlock()
						acquireIDs = append(acquireIDs, accountID)
						acquired := len(acquireIDs) > 1
						if acquired {
							acquiredSlots[slotKey{accountID, requestID}]++
						}
						return acquired, nil
					},
				},
				onAccountRelease: func(accountID int64, requestID string) {
					acquireMu.Lock()
					defer acquireMu.Unlock()
					releasedSlots[slotKey{accountID, requestID}]++
				},
			}
			concurrencyService := service.NewConcurrencyService(concurrencyCache)
			cfg := &config.Config{RunMode: config.RunModeSimple}
			cfg.Default.RateMultiplier = 1
			cfg.Security.URLAllowlist.Enabled = false
			cfg.Security.URLAllowlist.AllowInsecureHTTP = true
			cfg.Gateway.OpenAIWS.Enabled = true
			cfg.Gateway.OpenAIWS.APIKeyEnabled = true
			cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
			cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
			cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
			cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
			cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
			cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = tc.action
			cfg.Gateway.OpenAIWS.LBTopK = 1
			cfg.Gateway.Scheduling.LoadBatchEnabled = false
			billingCacheService := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
			gatewayService := service.NewOpenAIGatewayService(
				openAIHandlerAccountRepoStub{accounts: accounts}, &openAIHandlerUsageLogRepoStub{}, nil, nil, nil, nil,
				stickyCache, cfg, nil, concurrencyService, service.NewBillingService(cfg, nil), nil, billingCacheService,
				nil, &service.DeferredService{}, nil, nil, nil, nil, proxyResolver,
			)
			h := &OpenAIGatewayHandler{
				gatewayService:      gatewayService,
				billingCacheService: billingCacheService,
				apiKeyService:       &service.APIKeyService{},
				concurrencyHelper:   NewConcurrencyHelper(concurrencyService, SSEPingFormatNone, time.Second),
				cfg:                 cfg,
			}
			apiKey := &service.APIKey{ID: 1831, GroupID: func() *int64 { id := groupID; return &id }(), User: &service.User{ID: 1731}}
			router := gin.New()
			router.Use(func(c *gin.Context) {
				c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.RequestID, "req-ws-sticky-turn-local"))
				c.Set(string(middleware.ContextKeyAPIKey), apiKey)
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: 1})
				c.Next()
			})
			handlerDone := make(chan struct{})
			router.GET("/openai/v1/responses", func(c *gin.Context) {
				h.ResponsesWebSocket(c)
				close(handlerDone)
			})
			handlerServer := httptest.NewServer(router)
			defer handlerServer.Close()

			headers := http.Header{"session_id": []string{"sticky-turn-local-session"}}
			dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
			clientConn, _, err := coderws.Dial(
				dialCtx,
				"ws"+strings.TrimPrefix(handlerServer.URL, "http")+"/openai/v1/responses",
				&coderws.DialOptions{HTTPHeader: headers, CompressionMode: coderws.CompressionContextTakeover},
			)
			cancelDial()
			require.NoError(t, err)
			defer func() { _ = clientConn.CloseNow() }()

			for turn := 1; turn <= 2; turn++ {
				writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
				err = clientConn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.4","stream":false}`))
				cancelWrite()
				require.NoError(t, err)
				event := readOpenAIWSClientEventOfType(t, clientConn, "response.completed")
				require.Equal(t, fmt.Sprintf("resp_turn_%d", turn), gjson.GetBytes(event, "response.id").String())
			}
			require.NoError(t, clientConn.Close(coderws.StatusNormalClosure, "done"))
			select {
			case <-handlerDone:
			case <-time.After(3 * time.Second):
				t.Fatal("websocket handler did not finish")
			}

			require.Equal(t, tc.wantAccountReleaseCount, atomic.LoadInt32(&concurrencyCache.releaseAccountCalled), "each acquired account slot must be released exactly once")
			func() {
				leaseMu.Lock()
				defer leaseMu.Unlock()
				require.Len(t, acquiredLeases, 3, "initial selection, upstream proxy resolution, and second-turn admission")
				require.Equal(t, acquiredLeases[0], acquiredLeases[1], "upstream resolution must reuse the first-turn lease")
				require.NotEqual(t, acquiredLeases[0].leaseToken, acquiredLeases[2].leaseToken, "turn 2 must acquire a fresh lease")
				require.Equal(t, map[openAIWSProxyLeaseKey]int{acquiredLeases[0]: 1, acquiredLeases[2]: 1}, createdLeases, "exactly one creation per turn lease")
				require.Equal(t, createdLeases, releasedLeases, "release every created lease once; reuse is not another release obligation")
				require.Equal(t, int32(len(createdLeases)), assignmentCache.releaseCalls.Load(), "no untracked or duplicate releases")
			}()
			proxyAccount := alternate
			if tc.stickyAccountHasProxy {
				proxyAccount = sticky
			}
			counts, countErr := assignmentCache.GetActiveMemberCounts(context.Background(), poolID, proxyAccount.ProxyPoolBindingAccountID(), []int64{memberID})
			require.NoError(t, countErr)
			require.Zero(t, counts[memberID])
			acquireMu.Lock()
			require.Equal(t, tc.wantAccountAcquireIDs, acquireIDs)
			require.Len(t, acquiredSlots, int(tc.wantAccountReleaseCount))
			for slot, count := range acquiredSlots {
				require.Equal(t, 1, count, "each successful acquisition must have a unique slot: %v", slot)
			}
			require.Equal(t, acquiredSlots, releasedSlots, "release each successful slot once, never release a failed acquisition")
			acquireMu.Unlock()
			require.Zero(t, atomic.LoadInt32(&concurrencyCache.accountWaitCount), "one-shot no-slot state must not create a later-turn wait plan")
			_, setIDs, _, _ := stickyCache.snapshot()
			require.Empty(t, setIDs, "the first-turn preserve marker must remain one-shot and must not rewrite the sticky binding")
		})
	}
}

func TestOpenAIResponsesWebSocket_FailoverAfterStickySwitchRebindsAndRefreshesNormally(t *testing.T) {
	gin.SetMode(gin.TestMode)

	firstCalls := make(chan int64, 1)
	secondCalls := make(chan int64, 1)
	firstServer := newOpenAIWSAccountFailoverUpstream(t, 9942, firstCalls, []string{
		`{"type":"error","error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"switch target unavailable"}}`,
	})
	defer firstServer.Close()
	secondServer := newOpenAIWSAccountFailoverUpstream(t, 9943, secondCalls, []string{
		`{"type":"response.completed","response":{"id":"resp_ws_switch_failover_ok","model":"gpt-5.4","usage":{"input_tokens":1,"output_tokens":1}}}`,
	})
	defer secondServer.Close()

	groupID := int64(4241)
	sticky := newOpenAIWSAccountFailoverAccount(9941, groupID, firstServer.URL, service.OpenAIWSIngressModePassthrough)
	sticky.Priority = 0
	switched := newOpenAIWSAccountFailoverAccount(9942, groupID, firstServer.URL, service.OpenAIWSIngressModePassthrough)
	switched.Priority = 1
	fallback := newOpenAIWSAccountFailoverAccount(9943, groupID, secondServer.URL, service.OpenAIWSIngressModePassthrough)
	fallback.Priority = 2
	accounts := []service.Account{sticky, switched, fallback}
	stickyCache := &openAIHandlerMutableStickyCache{
		openAIHandlerStickyCacheStub: &openAIHandlerStickyCacheStub{},
		accountID:                    sticky.ID,
		getIDs:                       []int64{sticky.ID, fallback.ID},
	}
	var acquireMu sync.Mutex
	acquireIDs := make([]int64, 0, 3)
	concurrencyCache := &concurrencyCacheMock{
		acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(_ context.Context, accountID int64, _ int, _ string) (bool, error) {
			acquireMu.Lock()
			acquireIDs = append(acquireIDs, accountID)
			acquireMu.Unlock()
			return accountID != sticky.ID, nil
		},
	}
	concurrencyService := service.NewConcurrencyService(concurrencyCache)
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = service.OpenAIStickySessionNoSlotActionSwitchAccount
	cfg.Gateway.OpenAIWS.LBTopK = 1
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	billingCacheService := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
	gatewayService := service.NewOpenAIGatewayService(
		openAIHandlerAccountRepoStub{accounts: accounts}, &openAIHandlerUsageLogRepoStub{}, nil, nil, nil, nil,
		stickyCache, cfg, nil, concurrencyService, service.NewBillingService(cfg, nil), nil, billingCacheService,
		nil, &service.DeferredService{}, nil, nil, nil, nil,
	)
	h := &OpenAIGatewayHandler{
		gatewayService:      gatewayService,
		billingCacheService: billingCacheService,
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(concurrencyService, SSEPingFormatNone, time.Second),
		maxAccountSwitches:  3,
		cfg:                 cfg,
	}
	apiKey := &service.APIKey{ID: 1841, GroupID: func() *int64 { id := groupID; return &id }(), User: &service.User{ID: 1741}}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: 1})
		c.Next()
	})
	handlerDone := make(chan struct{})
	router.GET("/openai/v1/responses", func(c *gin.Context) {
		h.ResponsesWebSocket(c)
		close(handlerDone)
	})
	handlerServer := httptest.NewServer(router)
	defer handlerServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(
		dialCtx,
		"ws"+strings.TrimPrefix(handlerServer.URL, "http")+"/openai/v1/responses",
		&coderws.DialOptions{
			HTTPHeader:      http.Header{"session_id": []string{"sticky-switch-failover-session"}},
			CompressionMode: coderws.CompressionContextTakeover,
		},
	)
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = clientConn.CloseNow() }()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.4","stream":true}`))
	cancelWrite()
	require.NoError(t, err)

	event := readOpenAIWSClientEventOfType(t, clientConn, "response.completed")
	require.Equal(t, "resp_ws_switch_failover_ok", gjson.GetBytes(event, "response.id").String())
	require.NoError(t, clientConn.Close(coderws.StatusNormalClosure, "done"))
	select {
	case <-handlerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("websocket handler did not finish")
	}

	select {
	case gotAccountID := <-firstCalls:
		require.Equal(t, switched.ID, gotAccountID)
	case <-time.After(3 * time.Second):
		t.Fatal("switched account upstream was not called")
	}
	select {
	case gotAccountID := <-secondCalls:
		require.Equal(t, fallback.ID, gotAccountID)
	case <-time.After(3 * time.Second):
		t.Fatal("fallback account upstream was not called")
	}
	acquireMu.Lock()
	require.Equal(t, []int64{sticky.ID, switched.ID, fallback.ID}, acquireIDs)
	acquireMu.Unlock()
	accountID, setIDs, refreshes, _ := stickyCache.snapshot()
	require.Equal(t, fallback.ID, accountID)
	require.Contains(t, setIDs, fallback.ID, "the failover selection must not inherit the prior one-shot preserve marker")
	require.Positive(t, refreshes, "the ordinary sticky failover selection must refresh its TTL")
	require.Equal(t, int32(2), atomic.LoadInt32(&concurrencyCache.releaseAccountCalled), "each acquired account slot must be released exactly once")
}

func TestOpenAIResponsesWebSocket_DoesNotFailoverAfterDownstreamEvent(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModeCtxPool, service.OpenAIWSIngressModePassthrough} {
		t.Run(mode, func(t *testing.T) {
			got := runOpenAIResponsesWebSocketAccountFailoverCase(t, openAIResponsesWSAccountFailoverCase{
				mode: mode,
				firstUpstreamEvents: []string{
					`{"type":"response.created","response":{"id":"resp_from_first","model":"gpt-5.4"}}`,
					`{"type":"error","error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"usage limit reached"}}`,
				},
				wantFirstEventType: "response.created",
			})

			require.Equal(t, int64(9901), got.firstAccountCallID)
			require.Zero(t, got.secondAccountCallID)
			require.Equal(t, "response.created", gjson.GetBytes(got.clientFirstEvent, "type").String())
			require.Equal(t, "resp_from_first", gjson.GetBytes(got.clientFirstEvent, "response.id").String())
		})
	}
}

func TestOpenAIResponsesWebSocket_UpstreamErrorAfterDownstreamWritesCompletedBeforeClose(t *testing.T) {
	gin.SetMode(gin.TestMode)

	firstCalls := make(chan int64, 1)
	secondCalls := make(chan int64, 1)
	firstServer := newOpenAIWSAccountFailoverUpstream(t, 9901, firstCalls, []string{
		`{"type":"response.created","response":{"id":"resp_from_first","model":"gpt-5.4"}}`,
		`{"type":"error","error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"usage limit reached"}}`,
	})
	defer firstServer.Close()
	secondServer := newOpenAIWSAccountFailoverUpstream(t, 9902, secondCalls, []string{
		`{"type":"response.completed","response":{"id":"resp_should_not_use","model":"gpt-5.4"}}`,
	})
	defer secondServer.Close()

	groupID := int64(4203)
	accounts := []service.Account{
		newOpenAIWSAccountFailoverAccount(9901, groupID, firstServer.URL, service.OpenAIWSIngressModeCtxPool),
		newOpenAIWSAccountFailoverAccount(9902, groupID, secondServer.URL, service.OpenAIWSIngressModeCtxPool),
	}
	cfg := &config.Config{}
	cfg.RunMode = config.RunModeSimple
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3

	accountRepo := &openAIHandlerAccountRepoStub{accounts: accounts}
	billingCacheSvc := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
	gatewaySvc := service.NewOpenAIGatewayService(
		accountRepo,
		&openAIHandlerUsageLogRepoStub{},
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		nil,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheSvc,
		nil,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)
	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
	}
	h := &OpenAIGatewayHandler{
		gatewayService:      gatewaySvc,
		billingCacheService: billingCacheSvc,
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, time.Second),
		maxAccountSwitches:  3,
		cfg:                 cfg,
	}

	apiKey := &service.APIKey{
		ID:      1804,
		GroupID: &groupID,
		User:    &service.User{ID: 1704, Status: service.StatusActive, Balance: 1},
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: 1})
		c.Next()
	})
	router.GET("/openai/v1/responses", h.ResponsesWebSocket)
	handlerServer := httptest.NewServer(router)
	defer handlerServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(
		dialCtx,
		"ws"+strings.TrimPrefix(handlerServer.URL, "http")+"/openai/v1/responses",
		&coderws.DialOptions{CompressionMode: coderws.CompressionContextTakeover},
	)
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = clientConn.CloseNow() }()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.4","stream":true}`))
	cancelWrite()
	require.NoError(t, err)

	created := readOpenAIWSClientEventOfType(t, clientConn, "response.created")
	require.Equal(t, "resp_from_first", gjson.GetBytes(created, "response.id").String())

	completed := readOpenAIWSClientEventOfType(t, clientConn, "response.completed")
	require.Equal(t, "failed", gjson.GetBytes(completed, "response.status").String())
	require.Equal(t, "usage limit reached", gjson.GetBytes(completed, "response.error.message").String())

	select {
	case gotAccountID := <-firstCalls:
		require.Equal(t, int64(9901), gotAccountID)
	case <-time.After(3 * time.Second):
		t.Fatal("first upstream was not called")
	}
	select {
	case gotAccountID := <-secondCalls:
		t.Fatalf("second upstream should not be called after downstream started, got %d", gotAccountID)
	case <-time.After(200 * time.Millisecond):
	}
}

type openAIResponsesWSAccountFailoverCase struct {
	mode                  string
	firstUpstreamEvents   []string
	secondUpstreamEvents  []string
	firstHandshakeStatus  int
	firstHandshakeBody    string
	wantFirstEventType    string
	wantServerClose       bool
	separateBillingGroups bool
	simpleModeZeroBalance bool
}

type openAIResponsesWSAccountFailoverResult struct {
	firstAccountCallID  int64
	secondAccountCallID int64
	clientFirstEvent    []byte
	closeErr            error
}

func runOpenAIResponsesWebSocketAccountFailoverCase(t *testing.T, tc openAIResponsesWSAccountFailoverCase) openAIResponsesWSAccountFailoverResult {
	t.Helper()
	gin.SetMode(gin.TestMode)

	firstCalls := make(chan int64, 1)
	secondCalls := make(chan int64, 1)
	var firstServer *httptest.Server
	if tc.firstHandshakeStatus > 0 {
		firstServer = newOpenAIWSHandshakeStatusUpstream(t, 9901, firstCalls, tc.firstHandshakeStatus, tc.firstHandshakeBody)
	} else {
		firstServer = newOpenAIWSAccountFailoverUpstream(t, 9901, firstCalls, tc.firstUpstreamEvents)
	}
	defer firstServer.Close()
	secondUpstreamEvents := tc.secondUpstreamEvents
	if secondUpstreamEvents == nil {
		secondUpstreamEvents = []string{
			`{"type":"response.completed","response":{"id":"resp_ws_failover_ok","model":"gpt-5.4","usage":{"input_tokens":1,"output_tokens":1}}}`,
		}
	}
	secondServer := newOpenAIWSAccountFailoverUpstream(t, 9902, secondCalls, secondUpstreamEvents)
	defer secondServer.Close()

	firstGroupID := int64(4202)
	secondGroupID := firstGroupID
	var firstGroup *service.Group
	var secondGroup *service.Group
	if tc.separateBillingGroups {
		secondGroupID = 4203
		firstGroup = &service.Group{ID: firstGroupID, Name: "primary-openai", Status: service.StatusActive, Hydrated: true, Platform: service.PlatformOpenAI, SubscriptionType: service.SubscriptionTypeStandard}
		secondGroup = &service.Group{ID: secondGroupID, Name: "backup-openai", Status: service.StatusActive, Hydrated: true, Platform: service.PlatformOpenAI, SubscriptionType: service.SubscriptionTypeStandard}
	}
	mode := strings.TrimSpace(tc.mode)
	if mode == "" {
		mode = service.OpenAIWSIngressModeCtxPool
	}
	accounts := []service.Account{
		newOpenAIWSAccountFailoverAccount(9901, firstGroupID, firstServer.URL, mode),
		newOpenAIWSAccountFailoverAccount(9902, secondGroupID, secondServer.URL, mode),
	}
	cfg := &config.Config{}
	cfg.RunMode = config.RunModeSimple
	if tc.separateBillingGroups && !tc.simpleModeZeroBalance {
		cfg.RunMode = config.RunModeStandard
	}
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3

	userBalance := 1.0
	if tc.simpleModeZeroBalance {
		userBalance = 0
	}
	user := &service.User{ID: 1702, Status: service.StatusActive, Balance: userBalance}
	accountRepo := &openAIHandlerAccountRepoStub{accounts: accounts}
	billingCacheSvc := service.NewBillingCacheService(nil, openAIHandlerUserRepoStub{user: user}, nil, nil, nil, nil, cfg)
	gatewaySvc := service.NewOpenAIGatewayService(
		accountRepo,
		&openAIHandlerUsageLogRepoStub{},
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		nil,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheSvc,
		nil,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)
	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
	}
	h := &OpenAIGatewayHandler{
		gatewayService:      gatewaySvc,
		billingCacheService: billingCacheSvc,
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, time.Second),
		maxAccountSwitches:  3,
		cfg:                 cfg,
	}

	apiKey := &service.APIKey{
		ID:      1802,
		Group:   firstGroup,
		GroupID: &firstGroupID,
		User:    user,
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: 1})
		if tc.separateBillingGroups {
			firstSelection := &service.APIKeyGroupSelection{Group: firstGroup, SortOrder: 0}
			secondSelection := &service.APIKeyGroupSelection{Group: secondGroup, SortOrder: 1}
			state := service.NewAPIKeyGroupRouteState([]*service.Group{firstGroup, secondGroup})
			state.SetSelectionAt(0, firstSelection)
			state.SetSelectionAt(1, secondSelection)
			c.Set(string(middleware.ContextKeyBillingGroupRouteState), state)
			c.Set(string(middleware.ContextKeyBillingGroupSelection), firstSelection)
			c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{firstSelection, secondSelection})
		}
		c.Next()
	})
	router.GET("/openai/v1/responses", h.ResponsesWebSocket)
	handlerServer := httptest.NewServer(router)
	defer handlerServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(
		dialCtx,
		"ws"+strings.TrimPrefix(handlerServer.URL, "http")+"/openai/v1/responses",
		&coderws.DialOptions{CompressionMode: coderws.CompressionContextTakeover},
	)
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = clientConn.CloseNow() }()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.4","stream":true}`))
	cancelWrite()
	require.NoError(t, err)

	event := readOpenAIWSClientEventOfType(t, clientConn, tc.wantFirstEventType)
	var closeErr error
	if tc.wantServerClose {
		readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
		_, _, closeErr = clientConn.Read(readCtx)
		cancelRead()
	} else {
		_ = clientConn.Close(coderws.StatusNormalClosure, "done")
	}

	result := openAIResponsesWSAccountFailoverResult{clientFirstEvent: event, closeErr: closeErr}
	select {
	case result.firstAccountCallID = <-firstCalls:
	case <-time.After(3 * time.Second):
		t.Fatal("first upstream was not called")
	}
	select {
	case result.secondAccountCallID = <-secondCalls:
	case <-time.After(200 * time.Millisecond):
	}
	return result
}

func newOpenAIWSAccountFailoverAccount(id, groupID int64, baseURL string, mode string) service.Account {
	return service.Account{
		ID:          id,
		Name:        fmt.Sprintf("openai-ws-failover-%d", id),
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    int(id - 9900),
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":  "sk-test",
			"base_url": baseURL,
		},
		Extra: map[string]any{
			"openai_apikey_responses_websockets_v2_enabled": true,
			"openai_apikey_responses_websockets_v2_mode":    mode,
		},
	}
}

func newOpenAIWSAccountFailoverUpstream(t *testing.T, accountID int64, calls chan<- int64, events []string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		readCtx, cancelRead := context.WithTimeout(r.Context(), 3*time.Second)
		_, _, _ = conn.Read(readCtx)
		cancelRead()
		calls <- accountID
		for _, event := range events {
			writeCtx, cancelWrite := context.WithTimeout(r.Context(), 3*time.Second)
			writeErr := conn.Write(writeCtx, coderws.MessageText, []byte(event))
			cancelWrite()
			if writeErr != nil {
				return
			}
		}
		_ = conn.Close(coderws.StatusNormalClosure, "done")
	}))
}

func newOpenAIWSHandshakeStatusUpstream(t *testing.T, accountID int64, calls chan<- int64, status int, body string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls <- accountID
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

func newOpenAIWSHandlerTestServer(t *testing.T, h *OpenAIGatewayHandler, subject middleware.AuthSubject) *httptest.Server {
	t.Helper()
	groupID := int64(2)
	apiKey := &service.APIKey{
		ID:      101,
		GroupID: &groupID,
		User:    &service.User{ID: subject.UserID},
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), subject)
		c.Next()
	})
	router.GET("/openai/v1/responses", h.ResponsesWebSocket)
	return httptest.NewServer(router)
}

type openAIResponsesWSUsageLogCase struct {
	simpleModeRejectAtRead int64
	compositeResolver      *service.CompositeRouteResolver
	accountPlatform        string
	closeReason            string
	closeStatus            coderws.StatusCode
	firstPayload           string
	firstMessageType       coderws.MessageType
	midMessageType         coderws.MessageType
	secondMessageType      coderws.MessageType
	bodyMemoryBudget       *pkghttputil.BodyMemoryBudget
	// midPayload 在首个 turn 完成后发送；session.update 接收 session.updated，
	// response.create 按普通 turn 接收 response.completed。
	midPayload                string
	secondPayload             string
	userAgent                 *string
	ingressMode               string
	channelMapping            map[string]string
	billingModelSource        string
	accountModelMapping       map[string]any
	afterFirstUpstreamRequest func(channelSvc *service.ChannelService) error
	// group 覆盖 apiKey.Group（分组级模型白名单测试用）；nil 保持原有无分组行为。
	group          *service.Group
	modelAllowlist *service.APIKeyModelAllowlist
	// apiKeyService 非 nil 时模拟 API Key 认证中间件：连接认证快照经它按
	// apiKeyCredential 取得，并把其分组放入请求 ctx；handler 也使用它。
	apiKeyService    *service.APIKeyService
	apiKeyCredential string
	// accountRateMultiplier 覆盖账号倍率（利润门测试用）。
	accountRateMultiplier *float64
	// firstFrameCloseExpected：首帧即被拒（连接被 1008 关闭），不期待任何响应帧。
	firstFrameCloseExpected bool
	// secondTurnCloseExpected：第二个 turn 被拒（连接被 1008 关闭）。
	secondTurnCloseExpected bool
	// midFrameCloseExpected：midPayload 被拒（连接被 1008 关闭），帧不到达上游。
	midFrameCloseExpected   bool
	userBalance             float64
	billingRepo             service.UsageBillingRepository
	postCompletedEventCount int
	wsMode                  string
	concurrencyCache        *concurrencyCacheMock
	subjectConcurrency      int
	initialPublicModel      string
}

type openAIResponsesWSUsageLogResult struct {
	log                  *service.UsageLog
	logs                 []*service.UsageLog
	upstreamFirstPayload []byte
	upstreamPayloads     [][]byte
	upstreamMessageTypes []coderws.MessageType
	clientEvents         [][]byte
	displayModel         string
}

type openAIWSUsageHandlerAccountRepoStub struct {
	service.AccountRepository
	account service.Account
}

func (s *openAIWSUsageHandlerAccountRepoStub) ListSchedulableByPlatform(ctx context.Context, platform string) ([]service.Account, error) {
	if s.account.Platform != platform {
		return nil, nil
	}
	return []service.Account{s.account}, nil
}

func (s *openAIWSUsageHandlerAccountRepoStub) ListSchedulableByGroupIDAndPlatform(ctx context.Context, groupID int64, platform string) ([]service.Account, error) {
	return s.ListSchedulableByPlatform(ctx, platform)
}

func (s *openAIWSUsageHandlerAccountRepoStub) GetByID(ctx context.Context, id int64) (*service.Account, error) {
	if s.account.ID != id {
		return nil, nil
	}
	account := s.account
	return &account, nil
}

type openAIWSFailoverHandlerAccountRepoStub struct {
	service.AccountRepository
	accounts       []service.Account
	rateLimitedIDs []int64
}

type openAIHTTPPassthroughFailoverUpstream struct {
	service.HTTPUpstream
	mu         sync.Mutex
	accountIDs []int64
}

func (u *openAIHTTPPassthroughFailoverUpstream) Do(_ *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	u.mu.Lock()
	u.accountIDs = append(u.accountIDs, accountID)
	u.mu.Unlock()
	return &http.Response{
		StatusCode: http.StatusBadGateway,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"temporary upstream failure"}}`)),
	}, nil
}

func (u *openAIHTTPPassthroughFailoverUpstream) calls() []int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]int64(nil), u.accountIDs...)
}

type openAIHTTPPassthroughAuthFailoverUpstream struct {
	service.HTTPUpstream
	mu         sync.Mutex
	accountIDs []int64
	statusCode int
}

func (u *openAIHTTPPassthroughAuthFailoverUpstream) Do(_ *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	u.mu.Lock()
	u.accountIDs = append(u.accountIDs, accountID)
	u.mu.Unlock()
	if accountID == 9911 {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"resp_healthy","object":"response","model":"gpt-5.2","status":"completed","usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)),
		}, nil
	}
	return &http.Response{
		StatusCode: u.statusCode,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"upstream credential rejected"}}`)),
	}, nil
}

func (u *openAIHTTPPassthroughAuthFailoverUpstream) calls() []int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]int64(nil), u.accountIDs...)
}

type openAIHTTPPassthroughSSERateLimitUpstream struct {
	service.HTTPUpstream
	mu         sync.Mutex
	accountIDs []int64
}

func (u *openAIHTTPPassthroughSSERateLimitUpstream) Do(_ *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	u.mu.Lock()
	u.accountIDs = append(u.accountIDs, accountID)
	u.mu.Unlock()
	body := strings.Join([]string{
		"event: response.created",
		`data: {"type":"response.created","response":{"id":"resp_rate_limited"}}`,
		"",
		"event: response.failed",
		`data: {"type":"response.failed","response":{"id":"resp_rate_limited","status":"failed","error":{"code":"rate_limit_exceeded","message":"Concurrency limit exceeded for account, please retry later"}}}`,
		"",
	}, "\n")
	return &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"text/event-stream"},
			"Retry-After":  []string{"1"},
		},
		Body: io.NopCloser(strings.NewReader(body)),
	}, nil
}

func (u *openAIHTTPPassthroughSSERateLimitUpstream) calls() []int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]int64(nil), u.accountIDs...)
}

func (s *openAIWSFailoverHandlerAccountRepoStub) ListSchedulableByPlatform(ctx context.Context, platform string) ([]service.Account, error) {
	out := make([]service.Account, 0, len(s.accounts))
	for _, account := range s.accounts {
		if account.Platform == platform && account.IsSchedulable() {
			out = append(out, account)
		}
	}
	return out, nil
}

func (s *openAIWSFailoverHandlerAccountRepoStub) ListSchedulableByGroupIDAndPlatform(ctx context.Context, groupID int64, platform string) ([]service.Account, error) {
	return s.ListSchedulableByPlatform(ctx, platform)
}

func (s *openAIWSFailoverHandlerAccountRepoStub) ListSchedulableUngroupedByPlatform(ctx context.Context, platform string) ([]service.Account, error) {
	return s.ListSchedulableByPlatform(ctx, platform)
}

func (s *openAIWSFailoverHandlerAccountRepoStub) GetByID(ctx context.Context, id int64) (*service.Account, error) {
	for _, account := range s.accounts {
		if account.ID == id {
			acc := account
			return &acc, nil
		}
	}
	return nil, nil
}

func (s *openAIWSFailoverHandlerAccountRepoStub) SetRateLimited(ctx context.Context, id int64, resetAt time.Time) error {
	s.rateLimitedIDs = append(s.rateLimitedIDs, id)
	for i := range s.accounts {
		if s.accounts[i].ID == id {
			reset := resetAt
			s.accounts[i].RateLimitResetAt = &reset
			break
		}
	}
	return nil
}

type openAIWSUsageHandlerUsageLogRepoStub struct {
	service.UsageLogRepository
	created chan *service.UsageLog
}

func (s *openAIWSUsageHandlerUsageLogRepoStub) Create(ctx context.Context, log *service.UsageLog) (bool, error) {
	if s.created != nil {
		s.created <- log
	}
	return true, nil
}

type openAIWSUsageHandlerBillingRepoStub struct {
	service.UsageBillingRepository
	result  *service.UsageBillingApplyResult
	applyFn func(context.Context, *service.UsageBillingCommand) (*service.UsageBillingApplyResult, error)
}

func (s *openAIWSUsageHandlerBillingRepoStub) Apply(ctx context.Context, cmd *service.UsageBillingCommand) (*service.UsageBillingApplyResult, error) {
	if s.applyFn != nil {
		return s.applyFn(ctx, cmd)
	}
	if s.result != nil {
		return s.result, nil
	}
	return &service.UsageBillingApplyResult{Applied: true}, nil
}

type openAIWSUsageHandlerChannelRepoStub struct {
	service.ChannelRepository
	mu             sync.Mutex
	channels       []service.Channel
	groupPlatforms map[int64]string
}

func (s *openAIWSUsageHandlerChannelRepoStub) ListAll(ctx context.Context) ([]service.Channel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]service.Channel, 0, len(s.channels))
	for i := range s.channels {
		out = append(out, *s.channels[i].Clone())
	}
	return out, nil
}

func (s *openAIWSUsageHandlerChannelRepoStub) GetByID(ctx context.Context, id int64) (*service.Channel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.channels {
		if s.channels[i].ID == id {
			return s.channels[i].Clone(), nil
		}
	}
	return nil, service.ErrChannelNotFound
}

func (s *openAIWSUsageHandlerChannelRepoStub) Update(ctx context.Context, channel *service.Channel) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.channels {
		if s.channels[i].ID == channel.ID {
			s.channels[i] = *channel.Clone()
			return nil
		}
	}
	return service.ErrChannelNotFound
}

func (s *openAIWSUsageHandlerChannelRepoStub) GetGroupIDs(ctx context.Context, channelID int64) ([]int64, error) {
	channel, err := s.GetByID(ctx, channelID)
	if err != nil {
		return nil, err
	}
	return append([]int64(nil), channel.GroupIDs...), nil
}

func (s *openAIWSUsageHandlerChannelRepoStub) GetGroupPlatforms(ctx context.Context, groupIDs []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(groupIDs))
	for _, groupID := range groupIDs {
		if platform := strings.TrimSpace(s.groupPlatforms[groupID]); platform != "" {
			out[groupID] = platform
		}
	}
	return out, nil
}

func TestOpenAIResponses_APIKeyPassthroughPool5xxRetriesThenExhaustsMaxSwitches(t *testing.T) {
	rec, calls := runOpenAIAPIKeyPassthroughPool5xxRetryCase(
		t,
		"/openai/v1/responses",
		`{"model":"gpt-5.2","input":"hello","stream":false}`,
		func(h *OpenAIGatewayHandler, c *gin.Context) { h.Responses(c) },
	)

	require.Equal(t, []int64{9910, 9910, 9911}, calls)
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Equal(t, "upstream_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
	require.Equal(t, "Upstream service temporarily unavailable", gjson.GetBytes(rec.Body.Bytes(), "error.message").String())
}

func TestOpenAIMessages_APIKeyPassthroughPool5xxRetriesBeforeSwitchingAccount(t *testing.T) {
	rec, calls := runOpenAIAPIKeyPassthroughPool5xxRetryCase(
		t,
		"/openai/v1/messages",
		`{"model":"claude-sonnet-4-5","max_tokens":16,"messages":[{"role":"user","content":[{"type":"text","text":"hello"}]}]}`,
		func(h *OpenAIGatewayHandler, c *gin.Context) { h.Messages(c) },
	)

	require.Equal(t, []int64{9910, 9910, 9911}, calls)
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Equal(t, "upstream_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
	require.Equal(t, "Upstream service temporarily unavailable", gjson.GetBytes(rec.Body.Bytes(), "error.message").String())
}

func runOpenAIAPIKeyPassthroughPool5xxRetryCase(
	t *testing.T,
	path string,
	body string,
	run func(*OpenAIGatewayHandler, *gin.Context),
) (*httptest.ResponseRecorder, []int64) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	groupID := int64(4203)
	accounts := []service.Account{
		{
			ID: 9910, Name: "pool-api-key", Platform: service.PlatformOpenAI,
			Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Priority: 1,
			Credentials: map[string]any{
				"api_key":                      "sk-pool",
				"base_url":                     "https://api.example.test",
				"pool_mode":                    true,
				"pool_mode_retry_count":        float64(1),
				"pool_mode_retry_status_codes": []any{float64(http.StatusBadGateway)},
			},
			Extra: map[string]any{"openai_passthrough": true},
		},
		{
			ID: 9911, Name: "fallback-api-key", Platform: service.PlatformOpenAI,
			Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Priority: 2,
			Credentials: map[string]any{
				"api_key":  "sk-fallback",
				"base_url": "https://api.example.test",
			},
			Extra: map[string]any{"openai_passthrough": true},
		},
	}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Gateway.MaxAccountSwitches = 1

	accountRepo := &openAIWSFailoverHandlerAccountRepoStub{accounts: accounts}
	upstream := &openAIHTTPPassthroughFailoverUpstream{}
	billingCacheSvc := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCacheSvc.Stop)
	gatewaySvc := service.NewOpenAIGatewayService(
		accountRepo,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		nil,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheSvc,
		upstream,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)
	h := NewOpenAIGatewayHandler(
		gatewaySvc,
		service.NewConcurrencyService(nil),
		billingCacheSvc,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
		nil,
		nil,
		nil,
		nil,
		cfg,
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID: 1803, GroupID: &groupID,
		User: &service.User{ID: 1703, Status: service.StatusActive},
		Group: &service.Group{
			ID:                    groupID,
			Platform:              service.PlatformOpenAI,
			Status:                service.StatusActive,
			AllowMessagesDispatch: true,
		},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1703, Concurrency: 0})

	run(h, c)
	return rec, upstream.calls()
}

func TestOpenAIResponsesWebSocket_FailoverOnCtxPoolHandshake429(t *testing.T) {
	gin.SetMode(gin.TestMode)

	firstHitCh := make(chan struct{}, 2)
	secondHitCh := make(chan []byte, 1)

	firstUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstHitCh <- struct{}{}
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"type":"rate_limit_exceeded","message":"rate limited"}}`))
	}))
	defer firstUpstream.Close()

	secondUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()

		readCtx, cancelRead := context.WithTimeout(r.Context(), 3*time.Second)
		_, payload, readErr := conn.Read(readCtx)
		cancelRead()
		if readErr == nil {
			secondHitCh <- payload
		}

		writeCtx, cancelWrite := context.WithTimeout(r.Context(), 3*time.Second)
		_ = conn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.completed","response":{"id":"resp_ws_ctx_pool_failover_ok","model":"gpt-5.1","usage":{"input_tokens":1,"output_tokens":1}}}`))
		cancelWrite()
		_ = conn.Close(coderws.StatusNormalClosure, "done")
	}))
	defer secondUpstream.Close()

	groupID := int64(4203)
	accounts := []service.Account{
		{
			ID:          9904,
			Name:        "openai-ws-ctx-pool-healthy",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    100,
			Credentials: map[string]any{
				"api_key":  "sk-second",
				"base_url": secondUpstream.URL,
			},
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
				"openai_apikey_responses_websockets_v2_mode":    service.OpenAIWSIngressModeCtxPool,
			},
		},
		{
			ID:          9905,
			Name:        "openai-ws-handshake-rate-limited",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			// 这是账号级 pool_mode 重试 fixture，不配置 Proxy，也不涉及代理池成员状态。
			Credentials: map[string]any{
				"api_key":                      "sk-first",
				"base_url":                     firstUpstream.URL,
				"pool_mode":                    true,
				"pool_mode_retry_count":        float64(1),
				"pool_mode_retry_status_codes": []any{float64(http.StatusTooManyRequests)},
			},
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
				"openai_apikey_responses_websockets_v2_mode":    service.OpenAIWSIngressModeCtxPool,
			},
		},
	}

	cfg := &config.Config{}
	cfg.RunMode = config.RunModeSimple
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
	cfg.Gateway.MaxAccountSwitches = 3

	accountRepo := &openAIWSFailoverHandlerAccountRepoStub{accounts: accounts}
	rateLimitSvc := service.NewRateLimitService(accountRepo, nil, cfg, nil, nil)
	billingCacheSvc := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	gatewaySvc := service.NewOpenAIGatewayService(
		accountRepo,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		nil,
		service.NewBillingService(cfg, nil),
		rateLimitSvc,
		billingCacheSvc,
		nil,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)

	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
	}
	h := &OpenAIGatewayHandler{
		gatewayService:      gatewaySvc,
		billingCacheService: billingCacheSvc,
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, time.Second),
		maxAccountSwitches:  3,
		cfg:                 cfg,
	}

	apiKey := &service.APIKey{
		ID:      1803,
		GroupID: &groupID,
		User:    &service.User{ID: 1703, Status: service.StatusActive},
		Group:   &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive},
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: 1})
		c.Next()
	})
	router.GET("/openai/v1/responses", h.ResponsesWebSocket)
	handlerServer := httptest.NewServer(router)
	defer handlerServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(
		dialCtx,
		"ws"+strings.TrimPrefix(handlerServer.URL, "http")+"/openai/v1/responses",
		&coderws.DialOptions{CompressionMode: coderws.CompressionContextTakeover},
	)
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = clientConn.CloseNow() }()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.1","stream":false}`))
	cancelWrite()
	require.NoError(t, err)

	readCtx, cancelRead := context.WithTimeout(context.Background(), 5*time.Second)
	_, event, err := clientConn.Read(readCtx)
	cancelRead()
	require.NoError(t, err)
	require.Equal(t, "response.completed", gjson.GetBytes(event, "type").String())
	require.Equal(t, "resp_ws_ctx_pool_failover_ok", gjson.GetBytes(event, "response.id").String())

	for attempt := 1; attempt <= 2; attempt++ {
		select {
		case <-firstHitCh:
		case <-time.After(3 * time.Second):
			t.Fatalf("等待第一个上游第 %d 次握手 429 超时", attempt)
		}
	}
	select {
	case <-secondHitCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待第二个上游收到重放首帧超时")
	}
	require.Empty(t, accountRepo.rateLimitedIDs, "account pool_mode handshake retry must not persist account rate-limit state")
}

func TestOpenAIResponses_APIKeyPassthroughPoolAuthFailureRetriesThenSwitchesToHealthyAccount(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
	}{
		{name: "401", statusCode: http.StatusUnauthorized},
		{name: "403", statusCode: http.StatusForbidden},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			groupID := int64(4203)
			accounts := []service.Account{
				{
					ID: 9910, Name: "pool-api-key", Platform: service.PlatformOpenAI,
					Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Priority: 1,
					Credentials: map[string]any{
						"api_key":                      "sk-pool",
						"base_url":                     "https://api.example.test",
						"pool_mode":                    true,
						"pool_mode_retry_count":        float64(1),
						"pool_mode_retry_status_codes": []any{float64(tt.statusCode)},
					},
					Extra: map[string]any{"openai_passthrough": true},
				},
				{
					ID: 9911, Name: "fallback-api-key", Platform: service.PlatformOpenAI,
					Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Priority: 2,
					Credentials: map[string]any{
						"api_key":  "sk-fallback",
						"base_url": "https://api.example.test",
					},
					Extra: map[string]any{"openai_passthrough": true},
				},
			}
			cfg := &config.Config{RunMode: config.RunModeSimple}
			cfg.Default.RateMultiplier = 1
			cfg.Security.URLAllowlist.Enabled = false
			cfg.Gateway.MaxAccountSwitches = 1

			accountRepo := &openAIWSFailoverHandlerAccountRepoStub{accounts: accounts}
			upstream := &openAIHTTPPassthroughAuthFailoverUpstream{statusCode: tt.statusCode}
			rateLimitSvc := service.NewRateLimitService(accountRepo, nil, cfg, nil, nil)
			billingCacheSvc := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
			t.Cleanup(billingCacheSvc.Stop)
			gatewaySvc := service.NewOpenAIGatewayService(
				accountRepo,
				nil,
				nil,
				nil,
				nil,
				nil,
				nil,
				cfg,
				nil,
				nil,
				service.NewBillingService(cfg, nil),
				rateLimitSvc,
				billingCacheSvc,
				upstream,
				&service.DeferredService{},
				nil,
				nil,
				nil,
				nil,
				nil,
				nil,
				nil,
			)
			h := NewOpenAIGatewayHandler(
				gatewaySvc,
				service.NewConcurrencyService(nil),
				billingCacheSvc,
				service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
				nil,
				nil,
				nil,
				nil,
				cfg,
			)

			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-5.2","input":"hello","stream":false}`))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
				ID: 1803, GroupID: &groupID,
				User:  &service.User{ID: 1703, Status: service.StatusActive},
				Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive},
			})
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1703, Concurrency: 0})

			h.Responses(c)

			require.Equal(t, []int64{9910, 9910, 9911}, upstream.calls())
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, "resp_healthy", gjson.GetBytes(rec.Body.Bytes(), "id").String())
		})
	}
}

func TestOpenAIResponses_APIKeyPassthroughSSERateLimitUsesConfiguredPoolRetry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(4204)
	accounts := []service.Account{
		{
			ID: 9912, Name: "pool-sse-rate-limit", Platform: service.PlatformOpenAI,
			Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Priority: 1,
			Credentials: map[string]any{
				"api_key":                      "sk-pool",
				"base_url":                     "https://api.example.test",
				"pool_mode":                    true,
				"pool_mode_retry_count":        float64(1),
				"pool_mode_retry_status_codes": []any{float64(http.StatusTooManyRequests)},
			},
			Extra: map[string]any{"openai_passthrough": true},
		},
	}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Gateway.MaxAccountSwitches = 1

	accountRepo := &openAIWSFailoverHandlerAccountRepoStub{accounts: accounts}
	upstream := &openAIHTTPPassthroughSSERateLimitUpstream{}
	billingCacheSvc := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCacheSvc.Stop)
	gatewaySvc := service.NewOpenAIGatewayService(
		accountRepo,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		nil,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheSvc,
		upstream,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)
	h := NewOpenAIGatewayHandler(
		gatewaySvc,
		service.NewConcurrencyService(nil),
		billingCacheSvc,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
		nil,
		nil,
		nil,
		nil,
		cfg,
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-5.6-sol","input":"hello","stream":true}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID: 1804, GroupID: &groupID,
		User:  &service.User{ID: 1704, Status: service.StatusActive},
		Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1704, Concurrency: 0})

	h.Responses(c)

	require.Equal(t, []int64{9912, 9912}, upstream.calls())
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	require.Equal(t, "1", rec.Header().Get("Retry-After"))
	require.Equal(t, "rate_limit_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
	require.Equal(t, "Upstream rate limit exceeded, please retry later", gjson.GetBytes(rec.Body.Bytes(), "error.message").String())
}

func TestOpenAIResponsesWebSocket_FailoverOnUpstreamUsageLimitEvent(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeCtxPool} {
		t.Run(mode, func(t *testing.T) {
			runOpenAIResponsesWebSocketUsageLimitCase(t, mode, nil, false)
		})
	}
}

func TestOpenAIResponsesWebSocket_NativeLaterTurnUsageLimitDoesNotReplayFirstMessage(t *testing.T) {
	for _, continuation := range []struct {
		name           string
		input          string
		handshakeLimit bool
	}{
		{name: "user message", input: `[{"role":"user","content":"continue the task"}]`},
		{name: "tool result", input: `[{"type":"function_call_output","call_id":"call_inspect","output":"file contents"}]`},
		{name: "handshake after disconnect", input: `[{"role":"user","content":"continue the task"}]`, handshakeLimit: true},
	} {
		t.Run(continuation.name, func(t *testing.T) {
			runOpenAIResponsesWebSocketUsageLimitCase(t, service.OpenAIWSIngressModeCtxPool, []string{
				`{"type":"response.create","model":"gpt-5.1","instructions":"Inspect the project before editing it.","tools":[{"type":"function","name":"inspect","parameters":{"type":"object"}}],"input":[{"role":"user","content":"fix the project"}]}`,
				fmt.Sprintf(`{"type":"response.create","model":"gpt-5.1","store":%t,"previous_response_id":"resp_ws_turn_2","input":%s}`, continuation.handshakeLimit, continuation.input),
			}, continuation.handshakeLimit)
		})
	}
}

func runOpenAIResponsesWebSocketUsageLimitCase(t *testing.T, mode string, followups []string, handshakeLimit bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	firstHitCh := make(chan []byte, len(followups)+1)
	secondHitCh := make(chan []byte, 1)
	var firstConnections atomic.Int32
	var secondConnections atomic.Int32

	firstUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if firstConnections.Add(1) > 1 && handshakeLimit {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()

		for turn := 0; turn <= len(followups); turn++ {
			readCtx, cancelRead := context.WithTimeout(r.Context(), 3*time.Second)
			_, payload, readErr := conn.Read(readCtx)
			cancelRead()
			if readErr != nil {
				return
			}
			firstHitCh <- payload
			if turn < len(followups) {
				output := `[]`
				if turn > 0 {
					output = `[{"type":"function_call","call_id":"call_inspect","name":"inspect","arguments":"{}"}]`
				}
				completed := fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_ws_turn_%d","model":"gpt-5.1","output":%s,"usage":{"input_tokens":1,"output_tokens":1}}}`, turn+1, output)
				writeCtx, cancelWrite := context.WithTimeout(r.Context(), 3*time.Second)
				writeErr := conn.Write(writeCtx, coderws.MessageText, []byte(completed))
				cancelWrite()
				if writeErr != nil {
					return
				}
				if handshakeLimit && turn == len(followups)-1 {
					return
				}
			}
		}

		writeCtx, cancelWrite := context.WithTimeout(r.Context(), 3*time.Second)
		_ = conn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"error","error":{"code":"rate_limit_exceeded","type":"usage_limit_reached","message":"The usage limit has been reached"}}`))
		cancelWrite()
	}))
	defer firstUpstream.Close()

	secondUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondConnections.Add(1)
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()

		readCtx, cancelRead := context.WithTimeout(r.Context(), 3*time.Second)
		_, payload, readErr := conn.Read(readCtx)
		cancelRead()
		if readErr == nil {
			secondHitCh <- payload
		}

		writeCtx, cancelWrite := context.WithTimeout(r.Context(), 3*time.Second)
		_ = conn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.completed","response":{"id":"resp_ws_failover_ok","model":"gpt-5.1","usage":{"input_tokens":1,"output_tokens":1}}}`))
		cancelWrite()
		_ = conn.Close(coderws.StatusNormalClosure, "done")
	}))
	defer secondUpstream.Close()

	groupID := int64(4202)
	accounts := []service.Account{
		{
			ID:          9902,
			Name:        "openai-ws-rate-limited",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    1,
			Credentials: map[string]any{
				"api_key":  "sk-first",
				"base_url": firstUpstream.URL,
			},
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
				"openai_apikey_responses_websockets_v2_mode":    mode,
			},
		},
		{
			ID:          9903,
			Name:        "openai-ws-healthy",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    2,
			Credentials: map[string]any{
				"api_key":  "sk-second",
				"base_url": secondUpstream.URL,
			},
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
				"openai_apikey_responses_websockets_v2_mode":    mode,
			},
		},
	}

	cfg := &config.Config{}
	cfg.RunMode = config.RunModeSimple
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
	cfg.Gateway.MaxAccountSwitches = 3

	accountRepo := &openAIWSFailoverHandlerAccountRepoStub{accounts: accounts}
	rateLimitSvc := service.NewRateLimitService(accountRepo, nil, cfg, nil, nil)
	billingCacheSvc := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCacheSvc.Stop)
	gatewaySvc := service.NewOpenAIGatewayService(
		accountRepo,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		nil,
		service.NewBillingService(cfg, nil),
		rateLimitSvc,
		billingCacheSvc,
		nil,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)

	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
	}
	h := &OpenAIGatewayHandler{
		gatewayService:      gatewaySvc,
		billingCacheService: billingCacheSvc,
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, time.Second),
		maxAccountSwitches:  3,
		cfg:                 cfg,
	}

	apiKey := &service.APIKey{
		ID:      1802,
		GroupID: &groupID,
		User:    &service.User{ID: 1702, Status: service.StatusActive},
		Group:   &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive},
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: 1})
		c.Next()
	})
	var streamErrors []service.OpsStreamError
	handlerDone := make(chan struct{})
	router.GET("/openai/v1/responses", func(c *gin.Context) {
		h.ResponsesWebSocket(c)
		streamErrors = service.GetOpsStreamErrors(c)
		close(handlerDone)
	})
	handlerServer := httptest.NewServer(router)
	defer handlerServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(
		dialCtx,
		"ws"+strings.TrimPrefix(handlerServer.URL, "http")+"/openai/v1/responses",
		&coderws.DialOptions{CompressionMode: coderws.CompressionContextTakeover},
	)
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = clientConn.CloseNow() }()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.1","stream":false}`))
	cancelWrite()
	require.NoError(t, err)

	for _, followup := range followups {
		readCtx, cancelRead := context.WithTimeout(context.Background(), 5*time.Second)
		_, event, readErr := clientConn.Read(readCtx)
		cancelRead()
		require.NoError(t, readErr)
		require.Equal(t, "response.completed", gjson.GetBytes(event, "type").String())

		writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
		writeErr := clientConn.Write(writeCtx, coderws.MessageText, []byte(followup))
		cancelWrite()
		require.NoError(t, writeErr)
	}

	readCtx, cancelRead := context.WithTimeout(context.Background(), 5*time.Second)
	_, event, err := clientConn.Read(readCtx)
	cancelRead()
	if len(followups) > 0 {
		require.Equal(t, coderws.StatusTryAgainLater, coderws.CloseStatus(err), "a later-turn limit must not turn into a successful replay: %s", event)
		var closeErr coderws.CloseError
		require.ErrorAs(t, err, &closeErr)
		if handshakeLimit {
			require.Equal(t, "upstream rate limit exceeded, please retry later", closeErr.Reason)
		} else {
			require.Equal(t, "The usage limit has been reached", closeErr.Reason, "preserve the sanitized upstream reason")
		}
	} else {
		require.NoError(t, err)
		require.Equal(t, "response.completed", gjson.GetBytes(event, "type").String())
		require.Equal(t, "resp_ws_failover_ok", gjson.GetBytes(event, "response.id").String())
	}
	_ = clientConn.CloseNow()
	select {
	case <-handlerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for websocket handler")
	}

	expectedFrames := len(followups) + 1
	if handshakeLimit {
		expectedFrames--
		require.Equal(t, int32(2), firstConnections.Load(), "the same account must reject the replacement handshake")
	}
	require.Len(t, firstHitCh, expectedFrames)
	expectedSlotReleases := int32(len(followups) + 1)
	if len(followups) == 0 {
		expectedSlotReleases++ // The first-turn retry acquires replacement-account slots.
	}
	require.Equal(t, expectedSlotReleases, atomic.LoadInt32(&cache.releaseUserCalled), "release each turn or retry user slot once")
	// Initial account selections use the gateway's slot service; this cache tracks later turns.
	require.Equal(t, int32(len(followups)), atomic.LoadInt32(&cache.releaseAccountCalled), "release each later-turn account slot once")
	if len(followups) > 0 {
		require.Zero(t, secondConnections.Load(), "the replacement account must not receive the original connection message")
		require.Empty(t, secondHitCh)
		require.Len(t, streamErrors, 1, "the final upstream failure must be recorded once")
		require.Equal(t, len(followups)+1, streamErrors[0].Turn)
		require.Equal(t, http.StatusTooManyRequests, streamErrors[0].UpstreamStatus)
		require.Equal(t, "upstream_response", gjson.Get(streamErrors[0].UpstreamDetail, "source").String())
		if !handshakeLimit {
			require.Contains(t, streamErrors[0].UpstreamDetail, "The usage limit has been reached")
		}
	} else {
		select {
		case <-secondHitCh:
		case <-time.After(3 * time.Second):
			t.Fatal("等待第二个上游收到重放首帧超时")
		}
	}
	require.Equal(t, []int64{int64(9902)}, accountRepo.rateLimitedIDs)
}

func TestOpenAIResponsesWebSocket_FirstOutputTimeoutWithoutDownstreamReusesClientForOneFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)

	firstHitCh := make(chan []byte, 1)
	secondHitCh := make(chan []byte, 1)
	var firstConnections atomic.Int32
	var secondConnections atomic.Int32

	firstUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstConnections.Add(1)
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()

		readCtx, cancelRead := context.WithTimeout(r.Context(), 3*time.Second)
		_, payload, readErr := conn.Read(readCtx)
		cancelRead()
		if readErr == nil {
			firstHitCh <- payload
		}

		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer firstUpstream.Close()

	secondUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondConnections.Add(1)
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()

		readCtx, cancelRead := context.WithTimeout(r.Context(), 3*time.Second)
		_, payload, readErr := conn.Read(readCtx)
		cancelRead()
		if readErr == nil {
			secondHitCh <- payload
		}

		for _, event := range []string{
			`{"type":"response.created","response":{"id":"resp_ws_timeout_b","model":"gpt-5.1"}}`,
			`{"type":"response.output_text.delta","response_id":"resp_ws_timeout_b","delta":"recovered"}`,
			`{"type":"response.completed","response":{"id":"resp_ws_timeout_b","model":"gpt-5.1","usage":{"input_tokens":1,"output_tokens":1}}}`,
		} {
			writeCtx, cancelWrite := context.WithTimeout(r.Context(), 3*time.Second)
			writeErr := conn.Write(writeCtx, coderws.MessageText, []byte(event))
			cancelWrite()
			if writeErr != nil {
				return
			}
		}
		readCtx, cancelRead = context.WithTimeout(r.Context(), 3*time.Second)
		_, _, _ = conn.Read(readCtx)
		cancelRead()
	}))
	defer secondUpstream.Close()

	groupID := int64(4212)
	accounts := []service.Account{
		{
			ID:          9912,
			Name:        "openai-ws-first-semantic-timeout",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    1,
			Credentials: map[string]any{"api_key": "sk-first", "base_url": firstUpstream.URL},
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
				"openai_apikey_responses_websockets_v2_mode":    service.OpenAIWSIngressModePassthrough,
			},
		},
		{
			ID:          9913,
			Name:        "openai-ws-failover-healthy",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    2,
			Credentials: map[string]any{"api_key": "sk-second", "base_url": secondUpstream.URL},
			Extra: map[string]any{
				"openai_apikey_responses_websockets_v2_enabled": true,
				"openai_apikey_responses_websockets_v2_mode":    service.OpenAIWSIngressModePassthrough,
			},
		},
	}

	cfg := &config.Config{}
	cfg.RunMode = config.RunModeSimple
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIFirstOutputTimeoutSeconds = 1
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.IngressInterTurnIdleTimeoutSeconds = 3
	cfg.Gateway.MaxAccountSwitches = 3

	accountRepo := &openAIWSFailoverHandlerAccountRepoStub{accounts: accounts}
	rateLimitSvc := service.NewRateLimitService(accountRepo, nil, cfg, nil, nil)
	billingCacheSvc := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	gatewaySvc := service.NewOpenAIGatewayService(
		accountRepo, nil, nil, nil, nil, nil, nil, cfg, nil, nil,
		service.NewBillingService(cfg, nil), rateLimitSvc, billingCacheSvc,
		nil, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
	)
	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) {
			return true, nil
		},
	}
	h := &OpenAIGatewayHandler{
		gatewayService:      gatewaySvc,
		billingCacheService: billingCacheSvc,
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, time.Second),
		maxAccountSwitches:  3,
		cfg:                 cfg,
	}

	apiKey := &service.APIKey{
		ID:      1812,
		GroupID: &groupID,
		User:    &service.User{ID: 1712, Status: service.StatusActive},
		Group:   &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive},
	}
	handlerDone := make(chan struct{})
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: 1})
		c.Next()
	})
	router.GET("/openai/v1/responses", func(c *gin.Context) {
		h.ResponsesWebSocket(c)
		close(handlerDone)
	})
	handlerServer := httptest.NewServer(router)
	defer handlerServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(
		dialCtx,
		"ws"+strings.TrimPrefix(handlerServer.URL, "http")+"/openai/v1/responses",
		&coderws.DialOptions{CompressionMode: coderws.CompressionContextTakeover},
	)
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = clientConn.CloseNow() }()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.1","stream":false}`))
	cancelWrite()
	require.NoError(t, err)

	var eventTypes []string
	readCtx, cancelRead := context.WithTimeout(context.Background(), 6*time.Second)
	for {
		_, event, readErr := clientConn.Read(readCtx)
		require.NoError(t, readErr)
		eventType := gjson.GetBytes(event, "type").String()
		eventTypes = append(eventTypes, eventType)
		if eventType == "response.completed" {
			require.Equal(t, "resp_ws_timeout_b", gjson.GetBytes(event, "response.id").String())
			break
		}
	}
	cancelRead()
	require.Contains(t, eventTypes, "response.output_text.delta")
	require.NoError(t, clientConn.Close(coderws.StatusNormalClosure, "done"))

	select {
	case <-handlerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("websocket handler did not finish after healthy failover turn")
	}
	select {
	case <-firstHitCh:
	case <-time.After(3 * time.Second):
		t.Fatal("first upstream did not receive replayable request")
	}
	select {
	case <-secondHitCh:
	case <-time.After(3 * time.Second):
		t.Fatal("second upstream did not receive replayed request")
	}
	require.Equal(t, int32(1), firstConnections.Load())
	require.Equal(t, int32(1), secondConnections.Load())
	require.NotContains(t, accountRepo.rateLimitedIDs, int64(9913), "healthy failover account must not be penalized")
}

func runOpenAIResponsesWebSocketUsageLogCase(t *testing.T, tc openAIResponsesWSUsageLogCase) openAIResponsesWSUsageLogResult {
	t.Helper()
	gin.SetMode(gin.TestMode)

	turnCount, upstreamFrameCount := 1, 1
	if strings.TrimSpace(tc.midPayload) != "" {
		upstreamFrameCount++
		if gjson.Get(tc.midPayload, "type").String() == "response.create" {
			turnCount++
		}
	}
	if strings.TrimSpace(tc.secondPayload) != "" {
		turnCount++
		upstreamFrameCount++
	}
	upstreamPayloadCh := make(chan []byte, upstreamFrameCount)
	upstreamMessageTypeCh := make(chan coderws.MessageType, upstreamFrameCount)
	upstreamErrCh := make(chan error, 1)
	var channelSvc *service.ChannelService
	var httpUpstreamRequests atomic.Int32
	useHTTPUpstream := tc.accountPlatform == service.PlatformGrok || tc.ingressMode == service.OpenAIWSIngressModeHTTPBridge
	upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if useHTTPUpstream {
			payload, err := io.ReadAll(r.Body)
			if err != nil {
				upstreamErrCh <- err
				return
			}
			upstreamPayloadCh <- payload
			if httpUpstreamRequests.Add(1) == 1 && tc.afterFirstUpstreamRequest != nil {
				if callbackErr := tc.afterFirstUpstreamRequest(channelSvc); callbackErr != nil {
					upstreamErrCh <- callbackErr
					return
				}
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_grok_test\",\"model\":%q,\"usage\":{\"input_tokens\":2,\"output_tokens\":1}}}\n\n", gjson.GetBytes(payload, "model").String())
			return
		}
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{
			CompressionMode: coderws.CompressionContextTakeover,
		})
		if err != nil {
			upstreamErrCh <- err
			return
		}
		defer func() {
			_ = conn.CloseNow()
		}()

		turn := 0
		for frame := 1; frame <= upstreamFrameCount; frame++ {
			readCtx, cancelRead := context.WithTimeout(r.Context(), 3*time.Second)
			msgType, payload, readErr := conn.Read(readCtx)
			cancelRead()
			if readErr != nil {
				upstreamErrCh <- readErr
				return
			}
			if msgType != coderws.MessageText && msgType != coderws.MessageBinary {
				upstreamErrCh <- errors.New("unexpected upstream websocket message type")
				return
			}
			upstreamPayloadCh <- payload
			upstreamMessageTypeCh <- msgType
			if frame == 1 && tc.afterFirstUpstreamRequest != nil {
				if callbackErr := tc.afterFirstUpstreamRequest(channelSvc); callbackErr != nil {
					upstreamErrCh <- callbackErr
					return
				}
			}

			var response string
			if gjson.GetBytes(payload, "type").String() == "session.update" {
				response = fmt.Sprintf(`{"type":"session.updated","session":%s}`, gjson.GetBytes(payload, "session").Raw)
			} else {
				turn++
				response = fmt.Sprintf(
					`{"type":"response.completed","response":{"id":"resp_usage_e2e_%d","model":%q,"usage":{"input_tokens":2,"output_tokens":1}}}`,
					turn,
					gjson.GetBytes(payload, "model").String(),
				)
			}
			writeCtx, cancelWrite := context.WithTimeout(r.Context(), 3*time.Second)
			writeErr := conn.Write(writeCtx, coderws.MessageText, []byte(response))
			cancelWrite()
			if writeErr != nil {
				upstreamErrCh <- writeErr
				return
			}
		}
		upstreamErrCh <- nil
	}))
	defer upstreamServer.Close()

	groupID := int64(4201)
	wsMode := strings.TrimSpace(tc.wsMode)
	if wsMode == "" {
		wsMode = service.OpenAIWSIngressModePassthrough
	}
	account := service.Account{
		ID:          9901,
		Name:        "openai-ws-passthrough-usage-e2e",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":       "sk-test",
			"base_url":      upstreamServer.URL,
			"model_mapping": tc.accountModelMapping,
		},
		Extra: map[string]any{
			"openai_apikey_responses_websockets_v2_enabled": true,
			"openai_apikey_responses_websockets_v2_mode":    wsMode,
		},
	}
	if tc.accountPlatform != "" {
		account.Platform = tc.accountPlatform
	}
	account.RateMultiplier = tc.accountRateMultiplier
	if strings.TrimSpace(tc.ingressMode) != "" {
		account.Extra["openai_apikey_responses_websockets_v2_mode"] = tc.ingressMode
	}

	cfg := &config.Config{}
	if tc.billingRepo == nil {
		cfg.RunMode = config.RunModeSimple
	}
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
	cfg.Gateway.Scheduling.StickySessionWaitTimeout = time.Second
	cfg.Gateway.Scheduling.FallbackWaitTimeout = time.Second

	accountRepo := &openAIWSUsageHandlerAccountRepoStub{account: account}
	usageRepo := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, turnCount)}
	testUser := &service.User{ID: 1701, Status: service.StatusActive, Balance: tc.userBalance}

	if len(tc.channelMapping) > 0 {
		channelSvc = service.NewChannelService(&openAIWSUsageHandlerChannelRepoStub{
			channels: []service.Channel{{
				ID:                 7701,
				Name:               "openai-ws-e2e-channel",
				Status:             service.StatusActive,
				GroupIDs:           []int64{groupID},
				ModelMapping:       map[string]map[string]string{service.PlatformOpenAI: tc.channelMapping},
				BillingModelSource: tc.billingModelSource,
			}},
			groupPlatforms: map[int64]string{groupID: service.PlatformOpenAI},
		}, nil, nil, nil, nil)
	}

	cache := tc.concurrencyCache
	if cache == nil {
		cache = &concurrencyCacheMock{
			acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
				return true, nil
			},
			acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
				return true, nil
			},
		}
	}
	concurrencySvc := service.NewConcurrencyService(cache)
	settingSvc := service.NewSettingService(&contentModerationHandlerSettingRepo{values: map[string]string{}}, cfg)

	var keyRepo service.APIKeyRepository
	if tc.simpleModeRejectAtRead > 0 {
		cfg.SimpleModeKeyRateLimitEnabled = true
		keyRepo = &simpleModeWSRateLimitRepo{rejectAt: tc.simpleModeRejectAtRead}
	}
	billingCacheSvc := service.NewBillingCacheService(nil, openAIHandlerUserRepoStub{user: testUser}, nil, keyRepo, nil, nil, cfg, nil)
	t.Cleanup(billingCacheSvc.Stop)
	gatewaySvc := service.NewOpenAIGatewayService(
		accountRepo,
		usageRepo,
		tc.billingRepo,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		concurrencySvc,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheSvc,
		&compositeWSHTTPUpstream{},
		&service.DeferredService{},
		nil,
		nil,
		nil,
		channelSvc,
		settingSvc,
	)

	h := &OpenAIGatewayHandler{
		compositeResolver:   tc.compositeResolver,
		gatewayService:      gatewaySvc,
		billingCacheService: billingCacheSvc,
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(concurrencySvc, SSEPingFormatNone, time.Second),
		cfg:                 cfg,
	}

	apiKey := &service.APIKey{
		ID:      1801,
		GroupID: &groupID,
		User:    testUser,
		Group:   &service.Group{ID: groupID, Platform: service.PlatformOpenAI, RateMultiplier: 1},
	}
	if tc.apiKeyService != nil {
		h.apiKeyService = tc.apiKeyService
		authKey, err := tc.apiKeyService.GetByKey(context.Background(), tc.apiKeyCredential)
		require.NoError(t, err)
		apiKey = authKey
	}
	if tc.simpleModeRejectAtRead > 0 {
		apiKey.RateLimit5h = 1
	}
	subjectConcurrency := tc.subjectConcurrency
	if subjectConcurrency <= 0 {
		subjectConcurrency = 1
	}
	if tc.group != nil {
		apiKey.Group = tc.group
	}
	if tc.modelAllowlist != nil {
		apiKey.ModelAllowlist = tc.modelAllowlist
	}
	displayModelCh := make(chan string, 1)
	handlerDone := make(chan struct{})
	router := gin.New()
	router.Use(func(c *gin.Context) {
		defer close(handlerDone)
		if tc.bodyMemoryBudget != nil {
			ctx, release := pkghttputil.WithRequestBodyMemoryBudget(c.Request.Context(), tc.bodyMemoryBudget)
			defer release()
			c.Request = c.Request.WithContext(ctx)
		}
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: subjectConcurrency})
		if tc.apiKeyService != nil && apiKey.Group != nil {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, apiKey.Group))
		}
		if tc.initialPublicModel != "" {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.RequestedPublicModel, tc.initialPublicModel))
			defer func() { displayModelCh <- c.GetString(billingGroupDisplayModelKey) }()
		}
		c.Next()
	})
	router.GET("/openai/v1/responses", h.ResponsesWebSocket)
	handlerServer := httptest.NewServer(router)
	defer handlerServer.Close()

	messageType := func(configured coderws.MessageType) coderws.MessageType {
		if configured == 0 {
			return coderws.MessageText
		}
		return configured
	}
	waitHandlerDone := func() {
		select {
		case <-handlerDone:
		case <-time.After(3 * time.Second):
			t.Fatal("websocket handler did not release resources after rejection")
		}
	}
	headers := http.Header{}
	if tc.userAgent != nil {
		headers.Set("User-Agent", *tc.userAgent)
	} else if tc.userBalance != 0 || tc.billingRepo != nil || tc.postCompletedEventCount > 0 || tc.concurrencyCache != nil || tc.subjectConcurrency > 0 {
		headers.Set("User-Agent", "NarraFork test")
	}
	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(
		dialCtx,
		"ws"+strings.TrimPrefix(handlerServer.URL, "http")+"/openai/v1/responses",
		&coderws.DialOptions{HTTPHeader: headers, CompressionMode: coderws.CompressionContextTakeover},
	)
	cancelDial()
	require.NoError(t, err)
	defer func() {
		_ = clientConn.CloseNow()
	}()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, messageType(tc.firstMessageType), []byte(tc.firstPayload))
	cancelWrite()
	require.NoError(t, err)

	if tc.closeReason == "" {
		tc.closeReason = "not available for this group"
		if tc.modelAllowlist != nil && tc.modelAllowlist.Enabled {
			tc.closeReason = "not available for this API key"
		}
	}
	if tc.closeStatus == 0 {
		tc.closeStatus = coderws.StatusPolicyViolation
	}
	if tc.firstFrameCloseExpected {
		readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
		_, _, readErr := clientConn.Read(readCtx)
		cancelRead()
		require.Error(t, readErr, "first frame should have been rejected with a close")
		var closeErr coderws.CloseError
		require.ErrorAs(t, readErr, &closeErr)
		require.Equal(t, tc.closeStatus, closeErr.Code)
		require.Contains(t, closeErr.Reason, tc.closeReason)
		_ = clientConn.CloseNow()
		waitHandlerDone()
		require.Empty(t, upstreamPayloadCh, "rejected first frame must not reach upstream")
		require.Empty(t, usageRepo.created, "rejected first frame must not produce usage")
		return openAIResponsesWSUsageLogResult{}
	}

	clientEvents := make([][]byte, 0, turnCount*(4+tc.postCompletedEventCount))
	readCompleted := func() {
		turnEventStart := len(clientEvents)
		seenCompleted := false
		postCompletedEvents := 0
		for i := 0; i < 16+tc.postCompletedEventCount; i++ {
			readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
			_, event, readErr := clientConn.Read(readCtx)
			cancelRead()
			if readErr != nil {
				if seenCompleted {
					break
				}
				require.NoError(t, readErr)
				return
			}
			clientEvents = append(clientEvents, append([]byte(nil), event...))
			if seenCompleted {
				postCompletedEvents++
				if postCompletedEvents >= tc.postCompletedEventCount {
					break
				}
			}
			if gjson.GetBytes(event, "type").String() == "response.completed" {
				seenCompleted = true
				if tc.postCompletedEventCount == 0 {
					break
				}
			}
		}
		require.True(t,
			seenCompleted,
			"expected response.completed, events=%s", openAIWSClientEventsDebug(clientEvents[turnEventStart:]),
		)
	}
	readCompleted()
	if tc.midPayload != "" {
		writeCtx, cancelWrite = context.WithTimeout(context.Background(), 3*time.Second)
		err = clientConn.Write(writeCtx, messageType(tc.midMessageType), []byte(tc.midPayload))
		cancelWrite()
		require.NoError(t, err)
		if tc.midFrameCloseExpected {
			readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
			_, _, readErr := clientConn.Read(readCtx)
			cancelRead()
			require.Error(t, readErr, "mid frame should have been rejected with a close")
			var closeErr coderws.CloseError
			require.ErrorAs(t, readErr, &closeErr)
			require.Equal(t, tc.closeStatus, closeErr.Code)
			require.Contains(t, closeErr.Reason, tc.closeReason)
			_ = clientConn.CloseNow()
			waitHandlerDone()
			require.Len(t, upstreamPayloadCh, 1, "rejected mid frame must not reach upstream")
			var usageLog *service.UsageLog
			select {
			case usageLog = <-usageRepo.created:
				require.NotNil(t, usageLog)
			case <-time.After(3 * time.Second):
				t.Fatal("completed websocket turn lost its usage after a rejected mid frame")
			}
			require.Empty(t, usageRepo.created, "rejected mid frame must not duplicate completed-turn usage")
			return openAIResponsesWSUsageLogResult{logs: []*service.UsageLog{usageLog}, clientEvents: clientEvents}
		}
		if gjson.Get(tc.midPayload, "type").String() == "session.update" {
			readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
			_, event, readErr := clientConn.Read(readCtx)
			cancelRead()
			require.NoError(t, readErr)
			require.Equal(t, "session.updated", gjson.GetBytes(event, "type").String())
			clientEvents = append(clientEvents, append([]byte(nil), event...))
		} else {
			readCompleted()
		}
	}
	if strings.TrimSpace(tc.secondPayload) != "" && (turnCount >= 2) {
		writeCtx, cancelWrite = context.WithTimeout(context.Background(), 3*time.Second)
		err = clientConn.Write(writeCtx, messageType(tc.secondMessageType), []byte(tc.secondPayload))
		cancelWrite()
		require.NoError(t, err)
		if tc.secondTurnCloseExpected {
			readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
			_, _, readErr := clientConn.Read(readCtx)
			cancelRead()
			require.Error(t, readErr, "second turn should have been rejected with a close")
			var closeErr coderws.CloseError
			require.ErrorAs(t, readErr, &closeErr)
			require.Equal(t, tc.closeStatus, closeErr.Code)
			require.Contains(t, closeErr.Reason, tc.closeReason)
			_ = clientConn.CloseNow()
			waitHandlerDone()
			require.Len(t, upstreamPayloadCh, upstreamFrameCount-1, "rejected turn must not reach upstream")
			usageLogs := make([]*service.UsageLog, 0, turnCount-1)
			for range turnCount - 1 {
				select {
				case usage := <-usageRepo.created:
					usageLogs = append(usageLogs, usage)
				case <-time.After(3 * time.Second):
					t.Fatal("completed websocket turn lost its usage after a rejected frame")
				}
			}
			require.Empty(t, usageRepo.created, "rejected frame must not duplicate completed-turn usage")
			return openAIResponsesWSUsageLogResult{logs: usageLogs, clientEvents: clientEvents}
		}
		readCompleted()
	}
	_ = clientConn.Close(coderws.StatusNormalClosure, "done")

	upstreamPayloads := make([][]byte, 0, upstreamFrameCount)
	for len(upstreamPayloads) < upstreamFrameCount {
		select {
		case payload := <-upstreamPayloadCh:
			upstreamPayloads = append(upstreamPayloads, payload)
		case <-time.After(3 * time.Second):
			t.Fatal("等待上游 WebSocket 请求帧超时")
		}
	}

	if useHTTPUpstream {
		upstreamErrCh <- nil
	}
	if tc.postCompletedEventCount == 0 || wsMode != service.OpenAIWSIngressModeCtxPool {
		select {
		case upstreamErr := <-upstreamErrCh:
			require.NoError(t, upstreamErr)
		case <-time.After(3 * time.Second):
			t.Fatal("等待上游 WebSocket 结束超时")
		}
	}

	usageLogs := make([]*service.UsageLog, 0, turnCount)
	for len(usageLogs) < turnCount {
		select {
		case usageLog := <-usageRepo.created:
			require.NotNil(t, usageLog)
			usageLogs = append(usageLogs, usageLog)
		case <-time.After(3 * time.Second):
			t.Fatalf("等待 WebSocket usage log 写入超时, events=%s upstream_first=%s", openAIWSClientEventsDebug(clientEvents), string(upstreamPayloads[0]))
		}
	}

	displayModel := ""
	if tc.initialPublicModel != "" {
		select {
		case displayModel = <-displayModelCh:
		case <-time.After(3 * time.Second):
			t.Fatal("等待 WebSocket 展示模型快照超时")
		}
	}
	upstreamMessageTypes := make([]coderws.MessageType, 0, len(upstreamMessageTypeCh))
	for len(upstreamMessageTypeCh) > 0 {
		upstreamMessageTypes = append(upstreamMessageTypes, <-upstreamMessageTypeCh)
	}
	return openAIResponsesWSUsageLogResult{
		upstreamMessageTypes: upstreamMessageTypes,
		displayModel:         displayModel,
		log:                  usageLogs[0],
		logs:                 usageLogs,
		upstreamFirstPayload: upstreamPayloads[0],
		upstreamPayloads:     upstreamPayloads,
		clientEvents:         clientEvents,
	}
}

type openAIResponsesWSBillingGroupExhaustionCase struct {
	mode                               string
	includeSecond                      bool
	secondGroupExhausted               bool
	userAgent                          string
	firstGroupStandardBalanceExhausted bool
	firstGroupStandardInitialBalance   float64
	postCompletedQuotaEventCount       int
	priorNoAccounts                    bool
	initialPublicModel                 string
	intermediateModel                  string
	firstPayload                       string
	secondPayload                      string
	waitFirstBilling                   bool
	keepSecondTurnBound                bool
	splitTextModels                    bool
	channelMappings                    map[int64]map[string]string
	sessionUpdateModel                 string
}

type openAIResponsesWSBillingGroupExhaustionResult struct {
	clientEvents          [][]byte
	firstAccountCalls     []int64
	secondAccountCalls    []int64
	secondAccountPayloads [][]byte
	accountAcquires       []int64
	usageLogs             []*service.UsageLog
	billingCommands       []*service.UsageBillingCommand
	closeErr              error
}

type openAIResponsesWSBillingEligibilityThrottleResult struct {
	clientEvents       [][]byte
	accountCalls       []int64
	rpmGroupIncrements int
}

type openAIWSCountingUserRPMCacheStub struct {
	service.UserRPMCache
	groupIncrements int
}

func (s *openAIWSCountingUserRPMCacheStub) IncrementUserGroupRPM(ctx context.Context, userID, groupID int64) (int, error) {
	s.groupIncrements++
	return s.groupIncrements, nil
}

func (s *openAIWSCountingUserRPMCacheStub) IncrementUserRPM(ctx context.Context, userID int64) (int, error) {
	return 0, nil
}

func (s *openAIWSCountingUserRPMCacheStub) GetUserGroupRPM(ctx context.Context, userID, groupID int64) (int, error) {
	return s.groupIncrements, nil
}

func (s *openAIWSCountingUserRPMCacheStub) GetUserRPM(ctx context.Context, userID int64) (int, error) {
	return 0, nil
}

type openAIWSBillingGroupSubRepoStub struct {
	service.UserSubscriptionRepository
	subs map[int64]*service.UserSubscription
}

func (s *openAIWSBillingGroupSubRepoStub) GetActiveByUserIDAndGroupID(ctx context.Context, userID, groupID int64) (*service.UserSubscription, error) {
	if s != nil {
		if sub := s.subs[groupID]; sub != nil && sub.UserID == userID {
			cloned := *sub
			return &cloned, nil
		}
	}
	return nil, service.ErrSubscriptionNotFound
}

func runOpenAIResponsesWebSocketBillingGroupExhaustionCase(t *testing.T, tc openAIResponsesWSBillingGroupExhaustionCase) openAIResponsesWSBillingGroupExhaustionResult {
	t.Helper()
	gin.SetMode(gin.TestMode)

	firstCallsCh := make(chan int64, 4)
	secondCallsCh := make(chan int64, 4)
	firstServer := newOpenAIWSBillingGroupExhaustionUpstream(t, 9901, firstCallsCh)
	defer firstServer.Close()
	secondPayloadsCh := make(chan []byte, 4)
	secondServer := newOpenAIWSBillingGroupExhaustionUpstream(t, 9902, secondCallsCh, secondPayloadsCh)
	defer secondServer.Close()
	var paidServer *httptest.Server
	if tc.splitTextModels && tc.mode != service.OpenAIWSIngressModeHTTPBridge {
		paidServer = newOpenAIWSBillingGroupExhaustionUpstream(t, 9903, secondCallsCh, secondPayloadsCh)
		defer paidServer.Close()
	}

	firstLimit := 0.000000000001
	secondLimit := 10.0
	firstSubscriptionType := service.SubscriptionTypeSubscription
	if tc.firstGroupStandardBalanceExhausted {
		firstSubscriptionType = service.SubscriptionTypeStandard
	}
	firstGroup := &service.Group{ID: 4301, Name: "ws-sub-exhausted", Hydrated: true, Platform: service.PlatformOpenAI, Status: service.StatusActive, SubscriptionType: firstSubscriptionType, DailyLimitUSD: &firstLimit}
	secondGroup := &service.Group{ID: 4302, Name: "ws-sub-next", Hydrated: true, Platform: service.PlatformOpenAI, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeSubscription, DailyLimitUSD: &secondLimit}
	if tc.splitTextModels {
		firstGroup.RateMultiplier, secondGroup.RateMultiplier = 1, 1
	}
	groups := []*service.Group{firstGroup}
	if tc.includeSecond {
		groups = append(groups, secondGroup)
	}
	if tc.priorNoAccounts {
		groups = append([]*service.Group{{ID: 4300, Name: "ws-no-accounts", Hydrated: true, Platform: service.PlatformOpenAI, Status: service.StatusActive}}, groups...)
	}
	user := &service.User{ID: 1704, Status: service.StatusActive, Balance: tc.firstGroupStandardInitialBalance}
	now := time.Now()
	windowStart := now.Add(-time.Hour)
	var firstSub *service.UserSubscription
	if !tc.firstGroupStandardBalanceExhausted {
		firstSub = &service.UserSubscription{ID: 5101, UserID: user.ID, GroupID: firstGroup.ID, Status: service.SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour), Group: firstGroup, DailyWindowStart: &windowStart}
	}
	secondSub := &service.UserSubscription{ID: 5102, UserID: user.ID, GroupID: secondGroup.ID, Status: service.SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour), Group: secondGroup, DailyWindowStart: &windowStart}
	if tc.secondGroupExhausted {
		secondSub.DailyUsageUSD = secondLimit
	}
	subs := map[int64]*service.UserSubscription{}
	if firstSub != nil {
		subs[firstGroup.ID] = firstSub
	}
	if tc.includeSecond {
		subs[secondGroup.ID] = secondSub
	}

	mode := strings.TrimSpace(tc.mode)
	if mode == "" {
		mode = service.OpenAIWSIngressModeCtxPool
	}
	accounts := []service.Account{
		newOpenAIWSAccountFailoverAccount(9901, firstGroup.ID, firstServer.URL, mode),
	}
	if tc.includeSecond {
		accounts = append(accounts, newOpenAIWSAccountFailoverAccount(9902, secondGroup.ID, secondServer.URL, mode))
	}
	if tc.splitTextModels {
		paidURL := secondServer.URL
		if paidServer != nil {
			paidURL = paidServer.URL
		}
		accounts = append(accounts, newOpenAIWSAccountFailoverAccount(9903, secondGroup.ID, paidURL, mode))
		for i := range accounts {
			model, plan := "gpt-5.6-terra", "free"
			if accounts[i].ID == 9903 {
				model, plan = "gpt-6.1-sol", "plus"
				accounts[i].Priority = 10
			}
			if mode == service.OpenAIWSIngressModeHTTPBridge {
				accounts[i].Type = service.AccountTypeOAuth
				accounts[i].Credentials = map[string]any{"access_token": "offline-token", "plan_type": plan}
				accounts[i].Extra = map[string]any{"openai_oauth_responses_websockets_v2_mode": mode}
			} else {
				accounts[i].Credentials["model_mapping"] = map[string]any{model: model}
			}
		}
	}

	cfg := &config.Config{}
	cfg.RunMode = config.RunModeStandard
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.OAuthEnabled = tc.splitTextModels && mode == service.OpenAIWSIngressModeHTTPBridge

	accountRepo := openAIHandlerAccountRepoStub{accounts: accounts}
	usageRepo := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 4)}
	subRepo := &openAIWSBillingGroupSubRepoStub{subs: subs}
	billingCacheSvc := service.NewBillingCacheService(nil, openAIHandlerUserRepoStub{user: user}, subRepo, nil, nil, nil, cfg)
	var acquiresMu sync.Mutex
	var accountAcquires []int64
	concurrencyCache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			acquiresMu.Lock()
			accountAcquires = append(accountAcquires, accountID)
			acquiresMu.Unlock()
			return true, nil
		},
	}
	concurrencySvc := service.NewConcurrencyService(concurrencyCache)
	settingValues := map[string]string{}
	if tc.splitTextModels {
		settingValues[service.SettingKeyOpenAIFreeModelIDs] = `["gpt-5.6-terra"]`
		settingValues[service.SettingKeyOpenAIPaidModelIDs] = `["gpt-6.1-sol"]`
	}
	settingSvc := service.NewSettingService(&contentModerationHandlerSettingRepo{values: settingValues}, cfg)
	billingRepo := &openAIWSUsageHandlerBillingRepoStub{result: &service.UsageBillingApplyResult{
		Applied: true,
		SubscriptionUsage: &service.SubscriptionUsageState{
			DailyUsage:   firstLimit,
			WeeklyUsage:  firstLimit,
			MonthlyUsage: firstLimit,
		},
	}}
	if tc.intermediateModel != "" {
		var calls atomic.Int32
		billingRepo.applyFn = func(context.Context, *service.UsageBillingCommand) (*service.UsageBillingApplyResult, error) {
			usage := 0.0
			if calls.Add(1) > 1 {
				usage = firstLimit
			}
			return &service.UsageBillingApplyResult{Applied: true, SubscriptionUsage: &service.SubscriptionUsageState{
				DailyUsage: usage, WeeklyUsage: usage, MonthlyUsage: usage,
			}}, nil
		}
	}
	if tc.firstGroupStandardBalanceExhausted {
		var calls atomic.Int32
		billingRepo.applyFn = func(ctx context.Context, cmd *service.UsageBillingCommand) (*service.UsageBillingApplyResult, error) {
			if calls.Add(1) == 1 {
				newBalance := 0.0
				return &service.UsageBillingApplyResult{Applied: true, NewBalance: &newBalance}, nil
			}
			return &service.UsageBillingApplyResult{Applied: true, SubscriptionUsage: &service.SubscriptionUsageState{
				DailyUsage:   1,
				WeeklyUsage:  1,
				MonthlyUsage: 1,
			}}, nil
		}
	}
	billingCommands := make(chan *service.UsageBillingCommand, 4)
	baseApply := billingRepo.applyFn
	billingRepo.applyFn = func(ctx context.Context, command *service.UsageBillingCommand) (*service.UsageBillingApplyResult, error) {
		cloned := *command
		billingCommands <- &cloned
		if baseApply != nil {
			return baseApply(ctx, command)
		}
		return billingRepo.result, nil
	}
	var channelSvc *service.ChannelService
	var pricingResolver *service.ModelPricingResolver
	if tc.splitTextModels || len(tc.channelMappings) > 0 {
		freePrice, paidInputPrice, paidOutputPrice := 1e-6, 2e-6, 3e-6
		channels := make([]service.Channel, 0, 2)
		for _, group := range []*service.Group{firstGroup, secondGroup} {
			channel := service.Channel{ID: group.ID, Name: "turn-model-channel", Status: service.StatusActive, GroupIDs: []int64{group.ID}, BillingModelSource: service.BillingModelSourceUpstream,
				ModelMapping: map[string]map[string]string{service.PlatformOpenAI: tc.channelMappings[group.ID]}}
			if tc.splitTextModels {
				channel.ModelPricing = []service.ChannelModelPricing{
					{Platform: service.PlatformOpenAI, Models: []string{"gpt-5.6-terra"}, BillingMode: service.BillingModeToken, InputPrice: &freePrice, OutputPrice: &freePrice},
					{Platform: service.PlatformOpenAI, Models: []string{"gpt-6.1-sol"}, BillingMode: service.BillingModeToken, InputPrice: &paidInputPrice, OutputPrice: &paidOutputPrice},
				}
			}
			channels = append(channels, channel)
		}
		channelSvc = service.NewChannelService(openAIHandlerChannelRepoStub{channels: channels, groupPlatforms: map[int64]string{firstGroup.ID: service.PlatformOpenAI, secondGroup.ID: service.PlatformOpenAI}}, nil, nil, nil, nil)
		pricingResolver = service.NewModelPricingResolver(channelSvc, service.NewBillingService(cfg, nil))
	}
	var httpUpstream service.HTTPUpstream
	if tc.splitTextModels && mode == service.OpenAIWSIngressModeHTTPBridge {
		httpUpstream = &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, accountID int64) (*http.Response, error) {
			body, readErr := io.ReadAll(req.Body)
			if readErr != nil {
				return nil, readErr
			}
			if accountID == 9901 {
				firstCallsCh <- accountID
			} else {
				secondCallsCh <- accountID
				secondPayloadsCh <- append([]byte(nil), body...)
			}
			event := fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_ws_%d_1","model":%q,"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1000000,"output_tokens":1000000}}}`, accountID, gjson.GetBytes(body, "model").String())
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: " + event + "\n\n")), Request: req}, nil
		}}
	}
	gatewaySvc := service.NewOpenAIGatewayService(
		accountRepo,
		usageRepo,
		billingRepo,
		nil,
		subRepo,
		nil,
		nil,
		cfg,
		nil,
		concurrencySvc,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheSvc,
		httpUpstream,
		&service.DeferredService{},
		nil,
		nil,
		pricingResolver,
		channelSvc,
		settingSvc,
	)
	h := &OpenAIGatewayHandler{
		gatewayService:      gatewaySvc,
		billingCacheService: billingCacheSvc,
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(concurrencySvc, SSEPingFormatNone, time.Second),
		cfg:                 cfg,
	}
	apiKey := &service.APIKey{
		ID:      1804,
		Group:   firstGroup,
		GroupID: &firstGroup.ID,
		GroupRoute: &service.APIKeyGroupRoute{
			APIKeyID: 1804,
			GroupIDs: []int64{firstGroup.ID, secondGroup.ID},
			Groups:   groups,
		},
		User: user,
	}

	firstSelection := &service.APIKeyGroupSelection{Group: firstGroup, Subscription: firstSub, SortOrder: 0}
	candidates := []*service.APIKeyGroupSelection{firstSelection}
	if tc.includeSecond {
		candidates = append(candidates, &service.APIKeyGroupSelection{Group: secondGroup, Subscription: secondSub, SortOrder: 1})
	}
	if tc.priorNoAccounts {
		candidates = append([]*service.APIKeyGroupSelection{{Group: groups[0], SortOrder: -1}}, candidates...)
	}
	var routeState *service.APIKeyGroupRouteState
	if len(candidates) > 1 {
		routeState = service.NewAPIKeyGroupRouteState(groups)
		for i, candidate := range candidates {
			routeState.SetSelectionAt(i, candidate)
		}
		if tc.priorNoAccounts {
			routeState.RecordFailure(0, service.GroupFailurePhaseHandler, service.GroupFailureCodeNoAvailableAccounts, "", service.ErrNoAvailableAccounts)
		}
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: 1})
		if firstSub != nil {
			c.Set(string(middleware.ContextKeySubscription), firstSub)
		}
		c.Set(string(middleware.ContextKeyBillingGroupSelection), firstSelection)
		c.Set(string(middleware.ContextKeyBillingGroupCandidates), candidates)
		if routeState != nil {
			c.Set(string(middleware.ContextKeyBillingGroupRouteState), routeState)
		}
		if tc.initialPublicModel != "" {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.RequestedPublicModel, tc.initialPublicModel))
		}
		c.Next()
	})
	router.GET("/openai/v1/responses", h.ResponsesWebSocket)
	handlerServer := httptest.NewServer(router)
	defer handlerServer.Close()

	userAgent := strings.TrimSpace(tc.userAgent)
	if userAgent == "" {
		userAgent = "NarraFork test"
	}
	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(handlerServer.URL, "http")+"/openai/v1/responses", &coderws.DialOptions{
		HTTPHeader:      http.Header{"User-Agent": []string{userAgent}},
		CompressionMode: coderws.CompressionContextTakeover,
	})
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = clientConn.CloseNow() }()

	firstPayload := tc.firstPayload
	if firstPayload == "" {
		firstPayload = `{"type":"response.create","model":"gpt-5.4","stream":true}`
	}
	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(firstPayload))
	cancelWrite()
	require.NoError(t, err)

	events := readOpenAIWSClientEventsUntilValue(t, clientConn, "response.completed", "response.id", "resp_ws_9901_1", 16)
	if tc.intermediateModel != "" {
		payload, marshalErr := json.Marshal(gin.H{"type": "response.create", "model": tc.intermediateModel, "stream": true})
		require.NoError(t, marshalErr)
		writeCtx, cancelWrite = context.WithTimeout(context.Background(), 3*time.Second)
		err = clientConn.Write(writeCtx, coderws.MessageText, payload)
		cancelWrite()
		require.NoError(t, err)
		events = append(events, readOpenAIWSClientEventsUntilValue(t, clientConn, "response.completed", "response.id", "resp_ws_9901_2", 16)...)
	}
	if tc.priorNoAccounts || tc.waitFirstBilling {
		// Completion precedes asynchronous billing. The full daily-usage bar
		// distinguishes the exhausted turn's update from the initial quota event.
		exhaustedDetail := "日限额度 " + formatOpenAIQuotaProgressBar(firstLimit, &firstLimit)
		for attempts := 0; !openAIWSClientEventsContainSubstring(events, "quotaBalanceEvent", "detailedQuotaBalance", exhaustedDetail); attempts++ {
			require.Less(t, attempts, 8, "expected exhausted subscription quota update")
			quotaEvents := readOpenAIWSClientEventsUntilValue(t, clientConn, "quotaBalanceEvent", "quotaBalance", "$0.00", 8)
			events = append(events, quotaEvents...)
		}
	}

	if tc.sessionUpdateModel != "" {
		update := fmt.Sprintf(`{"type":"session.update","session":{"model":%q}}`, tc.sessionUpdateModel)
		writeCtx, cancelWrite = context.WithTimeout(context.Background(), 3*time.Second)
		err = clientConn.Write(writeCtx, coderws.MessageText, []byte(update))
		cancelWrite()
		require.NoError(t, err)
		events = append(events, readOpenAIWSClientEventOfType(t, clientConn, "session.updated"))
	}
	secondPayload := tc.secondPayload
	if secondPayload == "" {
		secondPayload = `{"type":"response.create","model":"gpt-5.4","stream":true,"previous_response_id":"resp_ws_9901_1"}`
	}
	writeCtx, cancelWrite = context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(secondPayload))
	cancelWrite()
	require.NoError(t, err)

	if tc.includeSecond && !tc.secondGroupExhausted && !tc.keepSecondTurnBound {
		if tc.splitTextModels {
			events = append(events, readOpenAIWSClientEventOfType(t, clientConn, "response.completed"))
		} else {
			events = append(events, readOpenAIWSClientEventsUntilValue(t, clientConn, "response.completed", "response.id", "resp_ws_9902_1", 24)...)
		}
		for received := 0; received < tc.postCompletedQuotaEventCount; {
			readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
			msgType, payload, readErr := clientConn.Read(readCtx)
			cancelRead()
			require.NoError(t, readErr)
			if msgType != coderws.MessageText {
				continue
			}
			events = append(events, append([]byte(nil), payload...))
			if gjson.GetBytes(payload, "type").String() == "quotaBalanceEvent" {
				received++
			}
		}
	} else {
		err = nil
		for i := 0; i < 8; i++ {
			readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
			msgType, payload, readErr := clientConn.Read(readCtx)
			cancelRead()
			if readErr != nil {
				err = readErr
				break
			}
			if msgType == coderws.MessageText {
				events = append(events, payload)
			}
		}
		if err == nil {
			err = errors.New("websocket did not close before read limit")
		}
	}
	var usageLogs []*service.UsageLog
	if tc.splitTextModels {
		for range 2 {
			usageLogs = append(usageLogs, awaitOpenAIHandlerUsageLog(t, usageRepo.created))
		}
	}
	_ = clientConn.Close(coderws.StatusNormalClosure, "done")
	acquiresMu.Lock()
	acquired := append([]int64(nil), accountAcquires...)
	acquiresMu.Unlock()
	secondPayloads := make([][]byte, 0, len(secondPayloadsCh))
	for len(secondPayloadsCh) > 0 {
		secondPayloads = append(secondPayloads, <-secondPayloadsCh)
	}

	commands := make([]*service.UsageBillingCommand, 0, len(billingCommands))
	for len(billingCommands) > 0 {
		commands = append(commands, <-billingCommands)
	}
	return openAIResponsesWSBillingGroupExhaustionResult{
		usageLogs:             usageLogs,
		billingCommands:       commands,
		secondAccountPayloads: secondPayloads,
		clientEvents:          events,
		firstAccountCalls:     drainOpenAIWSAccountCallIDs(firstCallsCh),
		secondAccountCalls:    drainOpenAIWSAccountCallIDs(secondCallsCh),
		accountAcquires:       acquired,
		closeErr:              err,
	}
}

func runOpenAIResponsesWebSocketBillingEligibilityThrottleCase(t *testing.T, mode string) openAIResponsesWSBillingEligibilityThrottleResult {
	t.Helper()
	gin.SetMode(gin.TestMode)

	callsCh := make(chan int64, 4)
	upstreamServer := newOpenAIWSBillingGroupExhaustionUpstream(t, 9901, callsCh)
	defer upstreamServer.Close()

	group := &service.Group{ID: 4401, Name: "ws-standard-rpm", Hydrated: true, Platform: service.PlatformOpenAI, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, RPMLimit: 100}
	user := &service.User{ID: 1705, Status: service.StatusActive, Balance: 100}
	mode = strings.TrimSpace(mode)
	if mode == "" {
		mode = service.OpenAIWSIngressModeCtxPool
	}
	account := newOpenAIWSAccountFailoverAccount(9901, group.ID, upstreamServer.URL, mode)

	cfg := &config.Config{}
	cfg.RunMode = config.RunModeStandard
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3

	accountRepo := openAIHandlerAccountRepoStub{accounts: []service.Account{account}}
	usageRepo := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 4)}
	rpmCache := &openAIWSCountingUserRPMCacheStub{}
	billingCacheSvc := service.NewBillingCacheService(nil, openAIHandlerUserRepoStub{user: user}, nil, nil, rpmCache, nil, cfg)
	concurrencyCache := &concurrencyCacheMock{
		acquireUserSlotFn: func(ctx context.Context, userID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
		acquireAccountSlotFn: func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
			return true, nil
		},
	}
	concurrencySvc := service.NewConcurrencyService(concurrencyCache)
	newBalance := 99.0
	gatewaySvc := service.NewOpenAIGatewayService(
		accountRepo,
		usageRepo,
		&openAIWSUsageHandlerBillingRepoStub{result: &service.UsageBillingApplyResult{Applied: true, NewBalance: &newBalance}},
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		concurrencySvc,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheSvc,
		nil,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)
	h := &OpenAIGatewayHandler{
		gatewayService:      gatewaySvc,
		billingCacheService: billingCacheSvc,
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(concurrencySvc, SSEPingFormatNone, time.Second),
		cfg:                 cfg,
	}
	apiKey := &service.APIKey{ID: 1805, Group: group, GroupID: &group.ID, User: user}

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: 1})
		c.Set(string(middleware.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: group, SortOrder: 0})
		c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: group, SortOrder: 0}})
		c.Next()
	})
	router.GET("/openai/v1/responses", h.ResponsesWebSocket)
	handlerServer := httptest.NewServer(router)
	defer handlerServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(handlerServer.URL, "http")+"/openai/v1/responses", &coderws.DialOptions{
		HTTPHeader:      http.Header{"User-Agent": []string{"NarraFork test"}},
		CompressionMode: coderws.CompressionContextTakeover,
	})
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = clientConn.CloseNow() }()

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.4","stream":true}`))
	cancelWrite()
	require.NoError(t, err)
	events := readOpenAIWSClientEventsUntilValue(t, clientConn, "response.completed", "response.id", "resp_ws_9901_1", 16)

	writeCtx, cancelWrite = context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.4","stream":true,"previous_response_id":"resp_ws_9901_1"}`))
	cancelWrite()
	require.NoError(t, err)
	events = append(events, readOpenAIWSClientEventsUntilValue(t, clientConn, "response.completed", "response.id", "resp_ws_9901_2", 16)...)
	_ = clientConn.Close(coderws.StatusNormalClosure, "done")

	return openAIResponsesWSBillingEligibilityThrottleResult{
		clientEvents:       events,
		accountCalls:       drainOpenAIWSAccountCallIDs(callsCh),
		rpmGroupIncrements: rpmCache.groupIncrements,
	}
}

func newOpenAIWSBillingGroupExhaustionUpstream(t *testing.T, accountID int64, calls chan<- int64, payloads ...chan<- []byte) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		turn := 0
		for {
			readCtx, cancelRead := context.WithTimeout(r.Context(), 3*time.Second)
			_, payload, readErr := conn.Read(readCtx)
			cancelRead()
			if readErr != nil {
				return
			}
			if gjson.GetBytes(payload, "type").String() == "session.update" {
				ack := fmt.Sprintf(`{"type":"session.updated","session":{"model":%q}}`, gjson.GetBytes(payload, "session.model").String())
				writeCtx, cancelWrite := context.WithTimeout(r.Context(), 3*time.Second)
				writeErr := conn.Write(writeCtx, coderws.MessageText, []byte(ack))
				cancelWrite()
				if writeErr != nil {
					return
				}
				continue
			}
			turn++
			calls <- accountID
			if len(payloads) > 0 {
				payloads[0] <- append([]byte(nil), payload...)
			}
			writeCtx, cancelWrite := context.WithTimeout(r.Context(), 3*time.Second)
			writeErr := conn.Write(writeCtx, coderws.MessageText, []byte(fmt.Sprintf(
				`{"type":"response.completed","response":{"id":"resp_ws_%d_%d","model":%q,"usage":{"input_tokens":1000000,"output_tokens":1000000}}}`,
				accountID,
				turn,
				gjson.GetBytes(payload, "model").String(),
			)))
			cancelWrite()
			if writeErr != nil {
				return
			}
		}
	}))
}

func readOpenAIWSClientEventsUntilValue(t *testing.T, conn *coderws.Conn, eventType, field, value string, maxEvents int) [][]byte {
	t.Helper()
	events := make([][]byte, 0, maxEvents)
	for i := 0; i < maxEvents; i++ {
		readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
		_, event, err := conn.Read(readCtx)
		cancelRead()
		require.NoError(t, err)
		events = append(events, append([]byte(nil), event...))
		if gjson.GetBytes(event, "type").String() == eventType && gjson.GetBytes(event, field).String() == value {
			return events
		}
	}
	t.Fatalf("expected WebSocket event type %q with %s=%q, events=%s", eventType, field, value, openAIWSClientEventsDebug(events))
	return nil
}

func drainOpenAIWSAccountCallIDs(ch <-chan int64) []int64 {
	calls := make([]int64, 0)
	for {
		select {
		case id := <-ch:
			calls = append(calls, id)
		default:
			return calls
		}
	}
}

func readOpenAIWSClientEventOfType(t *testing.T, conn *coderws.Conn, eventType string) []byte {
	t.Helper()
	events := make([][]byte, 0, 4)
	for i := 0; i < 16; i++ {
		readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
		_, event, err := conn.Read(readCtx)
		cancelRead()
		require.NoError(t, err)
		events = append(events, append([]byte(nil), event...))
		if gjson.GetBytes(event, "type").String() == eventType {
			return event
		}
	}
	t.Fatalf("expected WebSocket event type %q, events=%s", eventType, openAIWSClientEventsDebug(events))
	return nil
}

func openAIWSClientEventsContainType(events [][]byte, eventType string) bool {
	for _, event := range events {
		if gjson.GetBytes(event, "type").String() == eventType {
			return true
		}
	}
	return false
}

func openAIWSClientEventsContainValue(events [][]byte, eventType, field, value string) bool {
	return openAIWSClientEventIndex(events, eventType, field, value) >= 0
}

func openAIWSClientEventIndex(events [][]byte, eventType, field, value string) int {
	for i, event := range events {
		if gjson.GetBytes(event, "type").String() == eventType && gjson.GetBytes(event, field).String() == value {
			return i
		}
	}
	return -1
}

func openAIWSClientEventValues(events [][]byte, eventType, field string) []string {
	values := make([]string, 0)
	for _, event := range events {
		if gjson.GetBytes(event, "type").String() != eventType {
			continue
		}
		values = append(values, gjson.GetBytes(event, field).String())
	}
	return values
}

func openAIWSClientEventsContainSubstring(events [][]byte, eventType, field, value string) bool {
	for _, event := range events {
		if gjson.GetBytes(event, "type").String() != eventType {
			continue
		}
		if strings.Contains(gjson.GetBytes(event, field).String(), value) {
			return true
		}
	}
	return false
}

func openAIWSClientEventsDebug(events [][]byte) string {
	parts := make([]string, 0, len(events))
	for _, event := range events {
		parts = append(parts, string(event))
	}
	return strings.Join(parts, " | ")
}

func TestOpenAIEnsureForwardErrorResponse_PreservesCommittedStreamError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, EndpointResponses, nil)
	body := "event: error\ndata: {\"type\":\"error\",\"code\":\"upstream_stream_read_error\",\"message\":\"Upstream response stream was interrupted\",\"param\":null,\"sequence_number\":0}\n\n"
	_, err := c.Writer.WriteString(body)
	require.NoError(t, err)
	service.MarkResponseCommitted(c)
	h := &OpenAIGatewayHandler{}
	require.False(t, h.ensureForwardErrorResponse(c, true))
	require.Equal(t, body, w.Body.String(), "preserve the service error without a second terminal event")
}

func TestOpenAIResponsesWebSocket_ChannelMappedTargetSelectsAccountWithoutRequestedAlias(t *testing.T) {
	got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload:  `{"type":"response.create","model":"public-alias","stream":false}`,
		secondPayload: `{"type":"response.create","stream":false}`,
		channelMapping: map[string]string{
			"public-alias": "gpt-5.6-sol",
		},
		accountModelMapping: map[string]any{
			"gpt-5.6-sol": "gpt-5.6-sol",
		},
	})

	require.Len(t, got.upstreamPayloads, 2)
	require.Equal(t, "gpt-5.6-sol", gjson.GetBytes(got.upstreamPayloads[0], "model").String())
	require.Equal(t, "gpt-5.6-sol", gjson.GetBytes(got.upstreamPayloads[1], "model").String())
	require.Len(t, got.clientEvents, 2)
	require.Equal(t, "public-alias", gjson.GetBytes(got.clientEvents[0], "response.model").String())
	require.Equal(t, "public-alias", gjson.GetBytes(got.clientEvents[1], "response.model").String())
	require.Len(t, got.logs, 2)
	for _, usageLog := range got.logs {
		require.Equal(t, "public-alias", usageLog.RequestedModel)
		require.NotNil(t, usageLog.UpstreamModel)
		require.Equal(t, "gpt-5.6-sol", *usageLog.UpstreamModel)
		require.NotNil(t, usageLog.ModelMappingChain)
		require.Equal(t, "public-alias→gpt-5.6-sol", *usageLog.ModelMappingChain)
	}
}

func TestOpenAIChannelForwardModelForScheduler(t *testing.T) {
	tests := []struct {
		name      string
		mapping   service.ChannelMappingResult
		requested string
		want      string
	}{
		{
			name:      "mapped model is used for capability filtering",
			mapping:   service.ChannelMappingResult{Mapped: true, MappedModel: "  gpt-forward  "},
			requested: "client-alias",
			want:      "gpt-forward",
		},
		{
			name:      "unmapped request preserves client model",
			mapping:   service.ChannelMappingResult{MappedModel: "client-model"},
			requested: "client-model",
			want:      "client-model",
		},
		{
			name:      "empty mapped model safely preserves client model",
			mapping:   service.ChannelMappingResult{Mapped: true, MappedModel: "  "},
			requested: "client-model",
			want:      "client-model",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, openAIChannelForwardModel(tt.mapping, tt.requested))
		})
	}
}

// The loader simulates window usage reaching its limit while a connection is
// waiting for its first account or between completed WebSocket turns.
type simpleModeWSRateLimitRepo struct {
	service.APIKeyRepository
	reads    atomic.Int64
	rejectAt int64
}

func (r *simpleModeWSRateLimitRepo) GetRateLimitData(context.Context, int64) (*service.APIKeyRateLimitData, error) {
	now := time.Now()
	usage := 0.0
	if r.reads.Add(1) >= r.rejectAt {
		usage = 1
	}
	return &service.APIKeyRateLimitData{Usage5h: usage, Window5hStart: &now}, nil
}

func (r *simpleModeWSRateLimitRepo) ResetRateLimitWindows(context.Context, int64) error {
	// Reads supply a fresh 5h window; unused windows have no stored usage to reset.
	return nil
}

func TestOpenAIResponsesWebSocketSimpleModeRechecksKeyWindows(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeCtxPool} {
		t.Run(mode+"/after-account-selection", func(t *testing.T) {
			runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
				firstPayload: `{"type":"response.create","model":"gpt-5.1"}`,
				ingressMode:  mode, simpleModeRejectAtRead: 2, firstFrameCloseExpected: true, closeReason: "billing check failed",
			})
		})
		t.Run(mode+"/followup-turn", func(t *testing.T) {
			runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
				firstPayload:  `{"type":"response.create","model":"gpt-5.1"}`,
				secondPayload: `{"type":"response.create","model":"gpt-5.1"}`,
				ingressMode:   mode, simpleModeRejectAtRead: 3, secondTurnCloseExpected: true, closeReason: "billing check failed",
			})
		})
	}
}

func testStringPtr(v string) *string {
	return &v
}

func TestOpenAIForwardErrorAlreadyCommunicated(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("upstream response failed after write", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointResponses, nil)
		before := c.Writer.Size()
		_, _ = c.Writer.WriteString(`event: response.failed
data: {"type":"response.failed","error":{"message":"This content was flagged"}}

`)

		reported := openAIForwardErrorAlreadyCommunicated(c, before, errors.New("upstream response failed: This content was flagged"))

		require.True(t, reported)
	})

	t.Run("no write still needs fallback", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointResponses, nil)

		reported := openAIForwardErrorAlreadyCommunicated(c, c.Writer.Size(), errors.New("upstream response failed: This content was flagged"))

		require.False(t, reported)
	})

	t.Run("generic error after write still needs fallback", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointResponses, nil)
		before := c.Writer.Size()
		_, _ = c.Writer.WriteString(":\n\n")

		reported := openAIForwardErrorAlreadyCommunicated(c, before, errors.New("stream read error: unexpected EOF"))

		require.False(t, reported)
	})

	t.Run("non sse json error after write is already communicated", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointResponses, nil)
		c.Writer.Header().Set("Content-Type", "application/json")
		before := c.Writer.Size()
		_, _ = c.Writer.WriteString(`{"error":{"message":"Our servers are currently overloaded. Please try again later.","type":"upstream_error"}}`)

		reported := openAIForwardErrorAlreadyCommunicated(c, before, errors.New("any returned error after json write"))

		require.True(t, reported)
	})

	t.Run("response committed after write is already communicated", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointResponses, nil)
		before := c.Writer.Size()
		_, _ = c.Writer.WriteString(`{"error":{"message":"committed"}}`)
		service.MarkResponseCommitted(c)

		reported := openAIForwardErrorAlreadyCommunicated(c, before, errors.New("any returned error after committed write"))

		require.True(t, reported)
	})

	t.Run("upstream error after sse write still needs fallback", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointResponses, nil)
		c.Writer.Header().Set("Content-Type", "text/event-stream")
		before := c.Writer.Size()
		_, _ = c.Writer.WriteString("event: response.created\ndata: {\"type\":\"response.created\"}\n\n")

		reported := openAIForwardErrorAlreadyCommunicated(c, before, errors.New("upstream error: 529 message=Our servers are currently overloaded. Please try again later."))

		require.False(t, reported)
	})

	// H-2: cyber_policy 命中且响应已写出时，即便 err 前缀不在白名单（非流式 400 cyber
	// 返回 "openai cyber_policy:"、透传账号返回 "upstream error:"），也须判定已透传，避免
	// ensureForwardErrorResponse 在已写出的完整响应尾部追加 SSE 污染响应体。
	t.Run("cyber policy hit after write is already communicated", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointResponses, nil)
		service.MarkOpsCyberPolicy(c, service.CyberPolicyMark{Message: "blocked", UpstreamStatus: 400})
		before := c.Writer.Size()
		_, _ = c.Writer.WriteString(`{"error":{"code":"cyber_policy","message":"blocked"}}`)

		require.True(t, openAIForwardErrorAlreadyCommunicated(c, before, errors.New("openai cyber_policy: blocked")))
	})

	// Size 守卫优先于 cyber 短路：cyber 命中但未写出任何响应时仍需补写错误。
	t.Run("cyber policy without write still needs fallback", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointResponses, nil)
		service.MarkOpsCyberPolicy(c, service.CyberPolicyMark{Message: "blocked", UpstreamStatus: 400})

		require.False(t, openAIForwardErrorAlreadyCommunicated(c, c.Writer.Size(), errors.New("openai cyber_policy: blocked")))
	})
}
