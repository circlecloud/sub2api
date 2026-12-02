package service

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)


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

func NewProxyResolver(members ProxyPoolMemberRepository) *ProxyResolver {
	return newProxyResolver(members, nil, nil, nil, nil)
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
