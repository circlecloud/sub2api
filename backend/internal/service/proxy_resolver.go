package service

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

const defaultProxyPoolAvailableCacheTTL = 2 * time.Second


type proxyPoolAvailableCacheEntry struct {
	members  []ProxyPoolMember
	loadedAt time.Time
}

type ProxyPoolCandidateSource interface {
	ReadyMembers(ctx context.Context, proxy *Proxy, now time.Time) ([]ProxyPoolMember, error)
	ReportMemberFailure(poolID, memberID int64, disabledUntil time.Time)
	ReportMemberSuccess(poolID, memberID int64)
}

type ProxyPoolCandidateStatsSource interface {
	Stats(proxy *Proxy, now time.Time) ProxyPoolCandidateStats
}


type ResolveProxyInput struct {
	Proxy      *Proxy
	Account    *Account
	AccountID  int64
	TargetURL  string
	TargetHost string
}

type ResolvedProxy struct {
	ProxyID    int64
	AccountID  int64
	MemberID   *int64
	ProxyURL   string
	Scheme     string
	TargetHost string
	IsPool     bool
	IsDirect   bool

	requestDone     <-chan struct{}
	requestID       string
	leaseToken      string
	assignment      bool
	assignmentScope ProxyPoolAssignmentScope
}

func (r *ResolvedProxy) URL() string {
	if r == nil || r.IsDirect {
		return ""
	}
	return r.ProxyURL
}

type proxyResolutionRecord struct {
	resolved ResolvedProxy
	updated  time.Time
}

type ProxyPoolFailoverInput struct {
	Account     *Account
	TargetURL   string
	MaxTries    int
	BeforeRetry func(ctx context.Context, err error, retry int) error
	Do          func(ctx context.Context) error
}

type proxyPoolStatusCodeError interface {
	ProxyPoolStatusCode() int
}

type proxyPoolNetworkError interface {
	ProxyPoolNetworkError() bool
}

type proxyPoolRetryAfterError interface {
	ProxyPoolRetryAfter() time.Duration
}

type proxyPoolResponseHeaderError interface {
	ProxyPoolResponseHeaders() http.Header
}

type proxyPoolMemberKey struct {
	poolID   int64
	memberID int64
}

type proxyPoolAttemptTracker struct {
	telemetry *ProxyPoolTelemetry
	mu        sync.Mutex
	leases    []proxyPoolMemberKey
}

type proxyPoolAttemptTrackerContextKey struct{}

func NewProxyResolver(members ProxyPoolMemberRepository) *ProxyResolver {
	return newProxyResolver(members, nil, nil, nil, nil)
}


func (r *ProxyResolver) Stop() {
	if r == nil {
		return
	}
	if r.initCancel != nil {
		r.initCancel()
	}
	if r.ownedCandidate != nil {
		r.ownedCandidate.Stop()
	}
	if r.observabilityWriter != nil {
		r.observabilityWriter.stop()
	}
}

func (r *ProxyResolver) Telemetry() *ProxyPoolTelemetry {
	if r == nil {
		return nil
	}
	return r.telemetry
}

func (r *ProxyResolver) WithCandidateSource(source ProxyPoolCandidateSource) *ProxyResolver {
	if r == nil {
		return nil
	}
	r.candidates = source
	if r.assignment != nil {
		r.assignment.WithCandidateSource(source)
	}
	return r
}


func (r *ProxyResolver) RunWithProxyPoolFailover(ctx context.Context, input ProxyPoolFailoverInput) error {
	if input.Do == nil {
		return nil
	}
	account := input.Account
	if r == nil || account == nil || account.Proxy == nil || !account.Proxy.IsPool() {
		return input.Do(ctx)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if rootDone := ctx.Done(); rootDone != nil {
		ctx = withProxyPoolRequestDone(ctx, rootDone)
	} else {
		// Failover without an inbound cancellation channel still needs a stable
		// request lifecycle so selection records and Redis leases can be released.
		leaseCtx, leaseCancel := context.WithCancel(ctx)
		defer leaseCancel()
		ctx = withProxyPoolRequestDone(leaseCtx, leaseCtx.Done())
	}
	maxTries := input.MaxTries
	if maxTries <= 0 {
		maxTries = proxyPoolMaxDistinctTries(account.Proxy)
	}
	if maxTries <= 0 {
		maxTries = 1
	}
	var lastErr error
	for attempt := 0; attempt < maxTries; attempt++ {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		attemptBaseCtx, cancelAttempt := context.WithCancel(ctx)
		tracker := &proxyPoolAttemptTracker{telemetry: r.telemetry}
		attemptCtx := context.WithValue(attemptBaseCtx, proxyPoolAttemptTrackerContextKey{}, tracker)
		err := input.Do(attemptCtx)
		tracker.releaseAll()
		if err == nil {
			cancelAttempt()
			return nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			r.discardAttemptResolutionForContext(attemptCtx, account, input.TargetURL)
			cancelAttempt()
			return ctxErr
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			r.discardAttemptResolutionForContext(attemptCtx, account, input.TargetURL)
			cancelAttempt()
			return err
		}
		if errors.Is(err, ErrProxyPoolAssignedMembersExhausted) {
			r.discardAttemptResolutionForContext(attemptCtx, account, input.TargetURL)
			cancelAttempt()
			if lastErr != nil && proxyPoolErrorOnlyAssignedMembersExhausted(err) {
				return lastErr
			}
			return err
		}
		lastErr = err
		statusCode, switchable := proxyPoolSwitchStatusForError(account.Proxy, err)
		if !switchable {
			cancelAttempt()
			return err
		}
		r.reportUpstreamErrorForContext(attemptCtx, account, input.TargetURL, statusCode, err, true)
		cancelAttempt()
		if attempt+1 >= maxTries {
			return err
		}
		if input.BeforeRetry != nil {
			if callbackErr := input.BeforeRetry(ctx, err, attempt+1); callbackErr != nil {
				return callbackErr
			}
		}
	}
	return lastErr
}

func proxyPoolMaxDistinctTries(proxy *Proxy) int {
	if proxy == nil || proxy.PoolFailThreshold <= 0 {
		return DefaultProxyPoolFailThreshold
	}
	return proxy.PoolFailThreshold
}

func proxyPoolSwitchStatusForError(proxy *Proxy, err error) (int, bool) {
	if err == nil || proxy == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return 0, false
	}
	if statusCode, ok := proxyPoolErrorStatusCode(err); ok {
		return statusCode, proxy.IsPoolSwitchStatus(statusCode)
	}
	if proxyPoolErrorIsNetwork(err) {
		return 0, true
	}
	return 0, false
}

func proxyPoolErrorStatusCode(err error) (int, bool) {
	var statusErr proxyPoolStatusCodeError
	if errors.As(err, &statusErr) && statusErr != nil {
		statusCode := statusErr.ProxyPoolStatusCode()
		return statusCode, statusCode > 0
	}
	return 0, false
}

func proxyPoolErrorIsNetwork(err error) bool {
	return proxyPoolNetworkErrorFromError(err)
}

func proxyPoolNetworkErrorFromError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var marked proxyPoolNetworkError
	if errors.As(err, &marked) && marked != nil {
		return marked.ProxyPoolNetworkError()
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

func proxyPoolRetryAfter(err error) time.Duration {
	var retryErr proxyPoolRetryAfterError
	if errors.As(err, &retryErr) && retryErr != nil {
		return retryErr.ProxyPoolRetryAfter()
	}
	return 0
}

func proxyPoolResponseHeaders(err error) http.Header {
	var headerErr proxyPoolResponseHeaderError
	if errors.As(err, &headerErr) && headerErr != nil {
		return headerErr.ProxyPoolResponseHeaders()
	}
	return nil
}

func (t *proxyPoolAttemptTracker) addLease(poolID, memberID int64, now time.Time) {
	if t == nil || t.telemetry == nil || poolID == 0 || memberID == 0 {
		return
	}
	t.telemetry.BeginUse(poolID, memberID, now)
	t.mu.Lock()
	t.leases = append(t.leases, proxyPoolMemberKey{poolID: poolID, memberID: memberID})
	t.mu.Unlock()
}

func (t *proxyPoolAttemptTracker) releaseAll() {
	if t == nil || t.telemetry == nil {
		return
	}
	t.mu.Lock()
	leases := append([]proxyPoolMemberKey(nil), t.leases...)
	t.leases = nil
	t.mu.Unlock()
	for _, lease := range leases {
		t.telemetry.EndUse(lease.poolID, lease.memberID)
	}
}

func retryAfterRawFromHeader(header http.Header) string {
	return firstHeaderValue(header, "Retry-After")
}

func firstHeaderValue(header http.Header, key string) string {
	if len(header) == 0 {
		return ""
	}
	if value := strings.TrimSpace(header.Get(key)); value != "" {
		return value
	}
	for headerKey, values := range header {
		if !strings.EqualFold(headerKey, key) || len(values) == 0 {
			continue
		}
		return strings.TrimSpace(values[0])
	}
	return ""
}

func retryAfterSecondsFromDuration(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int(d.Round(time.Second) / time.Second)
}

func retryAfterDurationFromHeader(header http.Header) time.Duration {
	value := firstHeaderValue(header, "Retry-After")
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil {
		return time.Until(when)
	}
	return 0
}


func logProxyPoolSwitchCompleted(entry ProxyPoolSwitchLogEntry) {
	fields := []zap.Field{
		zap.String("component", "service.proxy_pool"),
		zap.Int64("pool_id", entry.PoolID),
		zap.Int64("account_id", entry.AccountID),
		zap.Int64("from_member_id", entry.FromMemberID),
		zap.Int64("to_member_id", entry.ToMemberID),
		zap.Int("status_code", entry.StatusCode),
		zap.String("event_type", entry.EventType),
		zap.String("reason", entry.Reason),
		zap.String("target_url", entry.TargetURL),
		zap.String("target_host", entry.TargetHost),
		zap.String("retry_after_raw", entry.RetryAfterRaw),
		zap.Int("retry_after_seconds", entry.RetryAfterSeconds),
	}
	if !entry.DisabledUntil.IsZero() {
		fields = append(fields, zap.Time("disabled_until", entry.DisabledUntil))
	}
	if entry.Error != "" {
		fields = append(fields, zap.String("error", entry.Error))
	}
	logger.L().Named("service.proxy_pool").Info("代理池成员切换", fields...)
}

func logProxyPoolSwitchSelectionMissing(account *Account, targetURL string, statusCode int, err error) {
	if account == nil || account.Proxy == nil {
		return
	}
	fields := []zap.Field{
		zap.String("component", "service.proxy_pool"),
		zap.Int64("pool_id", account.Proxy.ID),
		zap.Int64("account_id", account.ID),
		zap.Int("status_code", statusCode),
		zap.String("target_url", safeProxyPoolTargetURL(targetURL)),
	}
	if parsed, parseErr := url.Parse(targetURL); parseErr == nil && parsed != nil {
		fields = append(fields, zap.String("target_host", parsed.Host))
	}
	if err != nil {
		fields = append(fields, zap.String("error", err.Error()))
	}
	logger.L().Named("service.proxy_pool").Warn("代理池切换跳过：缺少本次代理成员选择记录", fields...)
}

func (r *ProxyResolver) ReportUpstreamStatus(account *Account, statusCode int) {
	r.ReportUpstreamStatusForTarget(account, "", statusCode)
}

func (r *ProxyResolver) ReportUpstreamStatusForTarget(account *Account, targetURL string, statusCode int) {
	r.reportUpstreamErrorForResolved(account, nil, targetURL, statusCode, nil, false, true)
}

func (r *ProxyResolver) ReportUpstreamStatusForContext(ctx context.Context, account *Account, targetURL string, statusCode int) {
	resolved := r.consumeAccountContextResolution(ctx, account, targetURL)
	r.reportUpstreamErrorForResolved(account, resolved, targetURL, statusCode, nil, false, false)
}

func (r *ProxyResolver) ReportResolvedUpstreamStatus(account *Account, resolved *ResolvedProxy, targetURL string, statusCode int) {
	r.discardContextResolution(resolved)
	r.reportUpstreamErrorForResolved(account, resolved, targetURL, statusCode, nil, false, false)
}

func (r *ProxyResolver) ReportUpstreamStatusForTargetAndRecordFailure(account *Account, targetURL string, statusCode int) {
	r.reportUpstreamErrorForResolved(account, nil, targetURL, statusCode, nil, true, true)
}

func (r *ProxyResolver) ReportUpstreamErrorForTargetAndRecordFailure(account *Account, targetURL string, statusCode int, err error) {
	r.reportUpstreamErrorForResolved(account, nil, targetURL, statusCode, err, true, true)
}

func (r *ProxyResolver) reportUpstreamErrorForContext(ctx context.Context, account *Account, targetURL string, statusCode int, err error, forceRecordFailure bool) {
	resolved := r.consumeAccountContextResolution(ctx, account, targetURL)
	r.reportUpstreamErrorForResolved(account, resolved, targetURL, statusCode, err, forceRecordFailure, false)
}

func (r *ProxyResolver) consumeAccountContextResolution(ctx context.Context, account *Account, targetURL string) *ResolvedProxy {
	if r == nil || account == nil || account.Proxy == nil {
		return nil
	}
	return r.consumeContextResolution(ctx, account.ID, account.Proxy.ID, targetURL)
}

func (r *ProxyResolver) discardAttemptResolutionForContext(ctx context.Context, account *Account, targetURL string) {
	resolved := r.consumeAccountContextResolution(ctx, account, targetURL)
	if resolved == nil || resolved.MemberID == nil || r == nil {
		return
	}
	if selector := r.ensureSelector(); selector != nil {
		selector.ConsumeSelection(resolved.AccountID, resolved.ProxyID, *resolved.MemberID)
	}
}


func proxyPoolSwitchLogReason(statusCode int) string {
	if statusCode > 0 {
		return "status"
	}
	return "network"
}

func proxyPoolSwitchEventType(statusCode int) string {
	if statusCode == http.StatusTooManyRequests {
		return ProxyPoolEventRateLimitSwitch
	}
	if statusCode > 0 {
		return ProxyPoolEventStatusSwitch
	}
	return ProxyPoolEventNetworkSwitch
}

func proxyPoolErrorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}


func (r *ProxyResolver) ReportUpstreamErrorForTarget(account *Account, targetURL string, err error) {
	if statusCode := proxyPoolUpstreamStatusCodeFromError(err); statusCode > 0 {
		r.reportUpstreamErrorForResolved(account, nil, targetURL, statusCode, err, false, true)
	}
}

func (r *ProxyResolver) ReportUpstreamErrorForContext(ctx context.Context, account *Account, targetURL string, err error) {
	if statusCode := proxyPoolUpstreamStatusCodeFromError(err); statusCode > 0 {
		r.reportUpstreamErrorForContext(ctx, account, targetURL, statusCode, err, false)
	}
}

func (r *ProxyResolver) ReportTransportFailureForContext(ctx context.Context, account *Account, targetURL string, err error) {
	if r == nil || r.selector == nil || account == nil || account.Proxy == nil || !account.Proxy.IsPool() || err == nil {
		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	resolved := r.consumeContextResolution(ctx, account.ID, account.Proxy.ID, targetURL)
	if _, found := resolvedProxyPoolMember(resolved, account.ID, account.Proxy.ID); !found {
		return
	}
	r.reportUpstreamErrorForResolved(account, resolved, targetURL, 0, err, false, false)
}

func (r *ProxyResolver) ReportResolvedUpstreamError(account *Account, resolved *ResolvedProxy, targetURL string, err error) {
	r.discardContextResolution(resolved)
	if statusCode := proxyPoolUpstreamStatusCodeFromError(err); statusCode > 0 {
		r.reportUpstreamErrorForResolved(account, resolved, targetURL, statusCode, err, false, false)
		return
	}
	if resolved != nil {
		if memberID, ok := resolvedProxyPoolMember(resolved, resolved.AccountID, resolved.ProxyID); ok && r != nil {
			if proxyPoolErrorIsNetwork(err) && account != nil && account.Proxy != nil {
				r.setConnectivityState(account.Proxy, memberID, ProxyPoolMemberConnectivityState{
					Status: ProxyPoolMemberConnectivityUnreachable, Error: proxyPoolErrorString(err), CheckedAt: time.Now(),
				})
			}
			if r.selector != nil {
				r.selector.ConsumeSelection(resolved.AccountID, resolved.ProxyID, memberID)
			}
		}
	}
}

func resolvedProxyPoolMember(resolved *ResolvedProxy, accountID, poolID int64) (int64, bool) {
	if resolved == nil || !resolved.IsPool || resolved.MemberID == nil || resolved.ProxyID != poolID {
		return 0, false
	}
	if resolved.AccountID != 0 && accountID != 0 && resolved.AccountID != accountID {
		return 0, false
	}
	return *resolved.MemberID, *resolved.MemberID != 0
}

func targetHostFromURL(targetURL string) string {
	if parsed, err := url.Parse(targetURL); err == nil && parsed != nil {
		return parsed.Host
	}
	return ""
}

func (r *ProxyResolver) recordContextResolution(ctx context.Context, resolved *ResolvedProxy) {
	if r == nil || resolved == nil || !resolved.IsPool || resolved.MemberID == nil || ctx == nil {
		return
	}
	requestDone := resolved.requestDone
	if requestDone == nil {
		requestDone = proxyPoolRequestDone(ctx)
	}
	if requestDone == nil {
		return
	}
	now := time.Now()
	r.resolutionMu.Lock()
	defer r.resolutionMu.Unlock()
	if r.contextResolutions == nil {
		r.contextResolutions = make(map[<-chan struct{}][]proxyResolutionRecord)
	}
	if r.lastResolutionSweep.IsZero() || now.Sub(r.lastResolutionSweep) >= time.Minute {
		for key, records := range r.contextResolutions {
			select {
			case <-key:
				delete(r.contextResolutions, key)
				continue
			default:
			}
			records = unexpiredProxyResolutionRecords(records, now)
			if len(records) == 0 {
				delete(r.contextResolutions, key)
				continue
			}
			r.contextResolutions[key] = records
		}
		r.lastResolutionSweep = now
	}
	r.contextResolutions[requestDone] = append(r.contextResolutions[requestDone], proxyResolutionRecord{resolved: *resolved, updated: now})
}

func (r *ProxyResolver) consumeContextResolution(ctx context.Context, accountID, poolID int64, targetURL string) *ResolvedProxy {
	if r == nil || ctx == nil || proxyPoolRequestDone(ctx) == nil {
		return nil
	}
	requestDone := proxyPoolRequestDone(ctx)
	targetHost := targetHostFromURL(targetURL)
	now := time.Now()
	r.resolutionMu.Lock()
	defer r.resolutionMu.Unlock()
	records := unexpiredProxyResolutionRecords(r.contextResolutions[requestDone], now)
	if len(records) == 0 {
		delete(r.contextResolutions, requestDone)
		return nil
	}
	match := -1
	for i := len(records) - 1; i >= 0; i-- {
		resolved := records[i].resolved
		if accountID != 0 && resolved.AccountID != accountID {
			continue
		}
		if poolID != 0 && resolved.ProxyID != poolID {
			continue
		}
		if targetHost != "" && resolved.TargetHost != "" && !strings.EqualFold(resolved.TargetHost, targetHost) {
			continue
		}
		match = i
		break
	}
	if match < 0 {
		r.contextResolutions[requestDone] = records
		return nil
	}
	resolved := records[match].resolved
	records = append(records[:match], records[match+1:]...)
	if len(records) == 0 {
		delete(r.contextResolutions, requestDone)
	} else {
		r.contextResolutions[requestDone] = records
	}
	return &resolved
}

func (r *ProxyResolver) discardContextResolution(resolved *ResolvedProxy) {
	if r == nil || resolved == nil || resolved.requestDone == nil || resolved.MemberID == nil {
		return
	}
	r.resolutionMu.Lock()
	defer r.resolutionMu.Unlock()
	records := unexpiredProxyResolutionRecords(r.contextResolutions[resolved.requestDone], time.Now())
	for i := len(records) - 1; i >= 0; i-- {
		candidate := records[i].resolved
		if candidate.AccountID != resolved.AccountID || candidate.ProxyID != resolved.ProxyID || candidate.MemberID == nil || *candidate.MemberID != *resolved.MemberID {
			continue
		}
		records = append(records[:i], records[i+1:]...)
		break
	}
	if len(records) == 0 {
		delete(r.contextResolutions, resolved.requestDone)
		return
	}
	r.contextResolutions[resolved.requestDone] = records
}

func unexpiredProxyResolutionRecords(records []proxyResolutionRecord, now time.Time) []proxyResolutionRecord {
	if len(records) == 0 {
		return nil
	}
	out := records[:0]
	for _, record := range records {
		if now.Sub(record.updated) <= DefaultProxyPoolAssignmentTTL {
			out = append(out, record)
		}
	}
	return out
}

func proxyPoolUpstreamStatusCodeFromError(err error) int {
	if err == nil {
		return 0
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{"status=", "status ", "http "} {
		searchFrom := 0
		for searchFrom < len(message) {
			index := strings.Index(message[searchFrom:], marker)
			if index < 0 {
				break
			}
			start := searchFrom + index + len(marker)
			end := start
			for end < len(message) && message[end] >= '0' && message[end] <= '9' {
				end++
			}
			if end > start {
				if statusCode, parseErr := strconv.Atoi(message[start:end]); parseErr == nil && statusCode >= 100 && statusCode <= 599 {
					return statusCode
				}
			}
			searchFrom = start
		}
	}
	return 0
}

func (r *ProxyResolver) ReportAccountSuccess(ctx context.Context, accountID int64) {
	if r == nil || accountID == 0 {
		return
	}
	if resolved := r.consumeContextResolution(ctx, accountID, 0, ""); resolved != nil {
		r.ReportResolvedSuccess(ctx, resolved)
		return
	}
	if ctx != nil && ctx.Done() != nil {
		return
	}
	selector := r.ensureSelector()
	if selector == nil {
		return
	}
	poolID, memberID, found := selector.ConsumeLastSelection(accountID)
	if !found {
		return
	}
	r.recordProxyPoolMemberSuccess(ctx, poolID, memberID)
}

func (r *ProxyResolver) ReportResolvedSuccess(ctx context.Context, resolved *ResolvedProxy) {
	if r == nil || r.selector == nil || resolved == nil || !resolved.IsPool || resolved.MemberID == nil {
		return
	}
	r.discardContextResolution(resolved)
	if resolved.AccountID != 0 {
		r.selector.ConsumeSelection(resolved.AccountID, resolved.ProxyID, *resolved.MemberID)
	}
	r.recordProxyPoolMemberSuccess(ctx, resolved.ProxyID, *resolved.MemberID)
}


func (r *ProxyResolver) ResolveAccountProxy(ctx context.Context, account *Account, targetURL string) (*ResolvedProxy, error) {
	if account == nil || account.Proxy == nil {
		return nil, nil
	}
	return r.Resolve(ctx, ResolveProxyInput{
		Proxy:      account.Proxy,
		Account:    account,
		AccountID:  account.ID,
		TargetURL:  targetURL,
		TargetHost: targetHostFromURL(targetURL),
	})
}

func (r *ProxyResolver) ResolveURL(ctx context.Context, account *Account, targetURL string) (string, error) {
	resolved, err := r.ResolveAccountProxy(ctx, account, targetURL)
	if err != nil || resolved == nil || resolved.IsDirect {
		return "", err
	}
	return resolved.ProxyURL, nil
}

func (r *ProxyResolver) ResolveURLWithLease(ctx context.Context, account *Account, targetURL string) (string, func(), error) {
	releaseNoop := func() {}
	resolved, err := r.ResolveAccountProxy(ctx, account, targetURL)
	if err != nil {
		return "", releaseNoop, err
	}
	if resolved == nil || resolved.IsDirect {
		return "", releaseNoop, nil
	}
	if !resolved.IsPool || resolved.MemberID == nil || r == nil || r.telemetry == nil {
		return resolved.ProxyURL, releaseNoop, nil
	}
	if ctx != nil {
		if tracker, _ := ctx.Value(proxyPoolAttemptTrackerContextKey{}).(*proxyPoolAttemptTracker); tracker != nil {
			return resolved.ProxyURL, releaseNoop, nil
		}
	}
	r.telemetry.BeginUse(resolved.ProxyID, *resolved.MemberID, time.Now())
	var once sync.Once
	release := func() {
		once.Do(func() {
			r.telemetry.EndUse(resolved.ProxyID, *resolved.MemberID)
		})
	}
	return resolved.ProxyURL, release, nil
}

func (r *ProxyResolver) ensureSelector() *ProxyPoolSelector {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.selector == nil {
		r.selector = NewProxyPoolSelector()
	}
	return r.selector
}

func (r *ProxyResolver) availableMembers(ctx context.Context, proxy *Proxy, now time.Time) ([]ProxyPoolMember, error) {
	if r == nil || proxy == nil {
		return nil, ErrNoProxyPoolMembersAvailable
	}
	proxy = proxyPoolCandidateProxySnapshot(proxy)
	_, legacySource := r.candidates.(proxyPoolLegacyAssignmentCandidateSource)
	if r.candidates == nil {
		_, candidateRepository := r.members.(ProxyPoolMemberCandidateRepository)
		legacySource = !candidateRepository
	}
	if proxy.PoolCandidateEnabled && !legacySource {
		if r.candidates == nil {
			return nil, ErrProxyPoolCandidateDisabled
		}
		members, err := r.candidates.ReadyMembers(ctx, proxy, now)
		if err != nil {
			return nil, err
		}
		if len(members) == 0 {
			return nil, ErrNoProxyPoolMembersAvailable
		}
		return members, nil
	}
	if r.members == nil {
		return nil, ErrNoProxyPoolMembersAvailable
	}
	poolID := proxy.ID
	ttl := r.cacheTTL
	if ttl <= 0 {
		ttl = defaultProxyPoolAvailableCacheTTL
	}
	r.mu.Lock()
	if r.cache == nil {
		r.cache = make(map[int64]proxyPoolAvailableCacheEntry)
	}
	if entry, ok := r.cache[poolID]; ok && now.Sub(entry.loadedAt) <= ttl {
		members := filterAvailableMembers(cloneProxyPoolMembers(entry.members), now)
		if len(members) > 0 {
			r.mu.Unlock()
			return members, nil
		}
	}
	r.mu.Unlock()

	members, err := r.members.ListAvailableMembers(ctx, poolID, now)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.cache[poolID] = proxyPoolAvailableCacheEntry{members: cloneProxyPoolMembers(members), loadedAt: now}
	r.mu.Unlock()
	return members, nil
}

func (r *ProxyResolver) markCachedMemberDisabled(poolID, memberID int64, disabledUntil time.Time) {
	if r == nil || poolID == 0 || memberID == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.cache[poolID]
	if !ok {
		return
	}
	for i := range entry.members {
		if entry.members[i].ID == memberID {
			entry.members[i].DisabledUntil = &disabledUntil
			break
		}
	}
	r.cache[poolID] = entry
}

func (r *ProxyResolver) markCachedMemberEnabled(poolID, memberID int64) {
	if r == nil || poolID == 0 || memberID == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.cache[poolID]
	if !ok {
		return
	}
	for i := range entry.members {
		if entry.members[i].ID == memberID {
			entry.members[i].DisabledUntil = nil
			entry.members[i].ConsecutiveFailures = 0
			break
		}
	}
	r.cache[poolID] = entry
}

func cloneProxyPoolMembers(members []ProxyPoolMember) []ProxyPoolMember {
	if len(members) == 0 {
		return nil
	}
	out := make([]ProxyPoolMember, len(members))
	copy(out, members)
	return out
}

func ResolveAccountProxy(ctx context.Context, resolver *ProxyResolver, account *Account, targetURL string) (*ResolvedProxy, error) {
	if account == nil || account.Proxy == nil {
		return nil, nil
	}
	if account.Proxy.IsPool() {
		if resolver == nil {
			return nil, ErrNoProxyPoolMembersAvailable
		}
		return resolver.ResolveAccountProxy(ctx, account, targetURL)
	}
	resolved := &ResolvedProxy{
		ProxyID:    account.Proxy.ID,
		AccountID:  account.ID,
		ProxyURL:   account.Proxy.URL(),
		Scheme:     strings.ToLower(strings.TrimSpace(account.Proxy.Protocol)),
		TargetHost: targetHostFromURL(targetURL),
		IsDirect:   account.Proxy.IsDirect(),
	}
	return resolved, nil
}

func ResolveAccountProxyURL(ctx context.Context, resolver *ProxyResolver, account *Account, targetURL string) (string, error) {
	resolved, err := ResolveAccountProxy(ctx, resolver, account, targetURL)
	if err != nil || resolved == nil || resolved.IsDirect {
		return "", err
	}
	return resolved.ProxyURL, nil
}
