package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

const siwcBackgroundProxyTimeout = 2 * time.Minute

type siwcProxyContextKey struct{}

type siwcRequestProxy struct {
	account   *Account
	resolved  *ResolvedProxy
	resolver  *ProxyResolver
	proxyRepo ProxyRepository
}

func siwcProxyChanged() error {
	return siwcBadRequest("PROXY_CHANGED", "SIWC proxy configuration or request lease changed; start a new request")
}

func siwcProxyBindingID(account *Account) int64 {
	if account.ProxyID != nil {
		return *account.ProxyID
	}
	if account.Proxy != nil {
		return account.Proxy.ID
	}
	return 0
}

// A logical request owns its route before token refresh can send any traffic.
// Preserve the scheduler's request identity across nested timeouts and locks.
func beginSIWCProxyRequest(ctx context.Context, resolver *ProxyResolver, proxyRepo ProxyRepository, account *Account) (context.Context, func(), error) {
	noop := func() {}
	if account == nil || !account.IsOpenAISiwc() {
		return ctx, noop, nil
	}
	if _, selected := siwcAuthorizationProxyURLFromContext(ctx, account.ID); selected {
		return ctx, noop, nil
	}
	if pinned, _ := ctx.Value(siwcProxyContextKey{}).(*siwcRequestProxy); pinned != nil {
		if _, err := pinned.url(ctx, account); err != nil {
			return ctx, noop, err
		}
		return ctx, noop, nil
	}
	route := *account
	if route.ProxyID != nil && proxyRepo != nil {
		proxy, err := proxyRepo.GetByID(ctx, *route.ProxyID)
		if err != nil {
			return ctx, noop, err
		}
		route.Proxy = proxy
	}
	if route.ProxyID != nil && (route.Proxy == nil || route.Proxy.ID != *route.ProxyID) {
		return ctx, noop, siwcProxyChanged()
	}
	if route.Proxy != nil {
		proxy := *route.Proxy
		route.Proxy = &proxy
	}
	cancel := func() {}
	if route.Proxy != nil && route.Proxy.IsPool() {
		ctx = siwcWebSocketProxyLeaseContext(ctx, account)
		done := proxyPoolRequestDone(ctx)
		if ctx.Done() == nil {
			ctx, cancel = context.WithTimeout(ctx, siwcBackgroundProxyTimeout)
		} else {
			ctx, cancel = context.WithCancel(ctx)
		}
		if done == nil {
			done = ctx.Done()
		}
		ctx = withProxyPoolRequestDone(ctx, done)
	}
	resolved, err := ResolveAccountProxy(ctx, resolver, &route, OpenAISiwcResponsesURL)
	if err != nil {
		cancel()
		return ctx, noop, err
	}
	pinned := &siwcRequestProxy{account: &route, resolved: resolved, resolver: resolver, proxyRepo: proxyRepo}
	ctx = context.WithValue(ctx, siwcProxyContextKey{}, pinned)
	var once sync.Once
	release := func() { once.Do(func() { pinned.release(ctx, resolved); cancel() }) }
	return ctx, release, nil
}

func (p *siwcRequestProxy) release(ctx context.Context, resolved *ResolvedProxy) {
	if p.resolver != nil && p.resolver.assignment != nil && resolved != nil && resolved.assignment && resolved.MemberID != nil {
		p.resolver.assignment.ReleaseRequestForAccount(ctx, resolved.ProxyID, p.account.ProxyPoolBindingAccountID(), resolved.leaseToken, *resolved.MemberID)
	}
}

func (p *siwcRequestProxy) url(ctx context.Context, account *Account) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if account == nil || account.ID != p.account.ID || siwcProxyBindingID(account) != siwcProxyBindingID(p.account) {
		return "", siwcProxyChanged()
	}
	if account.ProxyID != nil && account.Proxy == nil {
		if p.proxyRepo == nil {
			return "", siwcProxyChanged()
		}
		proxy, err := p.proxyRepo.GetByID(ctx, *account.ProxyID)
		if err != nil {
			return "", err
		}
		if proxy == nil {
			return "", siwcProxyChanged()
		}
		route := *account
		route.Proxy = proxy
		account = &route
	}
	if account.Proxy != nil && p.account.Proxy != nil {
		cfg, pool := account.EffectiveProxyPoolConfig()
		original, originalPool := p.account.EffectiveProxyPoolConfig()
		if account.Proxy.Protocol != p.account.Proxy.Protocol || account.Proxy.URL() != p.account.Proxy.URL() || pool != originalPool || cfg != original {
			return "", siwcProxyChanged()
		}
	}
	resolved := p.resolved
	if resolved != nil && resolved.IsPool && !resolved.assignment {
		members, err := p.resolver.availableMembers(ctx, p.account.Proxy, time.Now())
		if err != nil {
			return "", err
		}
		member := proxyPoolAssignmentMember(members, *resolved.MemberID)
		if member == nil || member.NormalizedURL != resolved.ProxyURL {
			return "", siwcProxyChanged()
		}
	}
	if resolved != nil && resolved.assignment {
		// Reuse the existing assignment checks, including pool member removal and
		// account binding changes. A replacement lease cannot change this request's exit.
		fresh, err := ResolveAccountProxy(ctx, p.resolver, p.account, OpenAISiwcResponsesURL)
		if err != nil {
			return "", err
		}
		if fresh == nil || fresh.MemberID == nil || resolved.MemberID == nil || *fresh.MemberID != *resolved.MemberID || fresh.leaseToken != resolved.leaseToken || fresh.URL() != resolved.URL() {
			p.release(ctx, fresh)
			return "", siwcProxyChanged()
		}
	}
	return resolved.URL(), nil
}

func resolveSIWCProxyURL(ctx context.Context, resolver *ProxyResolver, account *Account, target string) (string, error) {
	if proxy, selected := siwcAuthorizationProxyURLFromContext(ctx, account.ID); selected {
		return proxy, nil
	}
	if pinned, _ := ctx.Value(siwcProxyContextKey{}).(*siwcRequestProxy); pinned != nil {
		return pinned.url(ctx, account)
	}
	if account.ProxyID != nil && account.Proxy == nil {
		return "", siwcProxyChanged()
	}
	return ResolveAccountProxyURL(ctx, resolver, account, target)
}

func (s *OpenAIGatewayService) prepareSIWCProxyRequest(ctx context.Context, account *Account) (context.Context, func(), error) {
	if account == nil || !account.IsOpenAISiwc() {
		return ctx, func() {}, nil
	}
	if s.accountRepo != nil {
		fresh, err := s.accountRepo.GetByID(ctx, account.ID)
		if err != nil {
			return ctx, func() {}, err
		}
		account = fresh
	}
	_, alreadyPinned := ctx.Value(siwcProxyContextKey{}).(*siwcRequestProxy)
	proxyCtx, release, err := beginSIWCProxyRequest(ctx, s.proxyResolver, nil, account)
	if err != nil {
		return proxyCtx, release, err
	}
	pinned, _ := proxyCtx.Value(siwcProxyContextKey{}).(*siwcRequestProxy)
	if !alreadyPinned && pinned != nil && pinned.resolved != nil && pinned.resolved.IsPool && s.accountRepo != nil {
		latest, readErr := s.accountRepo.GetByID(proxyCtx, account.ID)
		if readErr == nil {
			readErr = ValidateOpenAISiwcInferenceAccount(latest)
		}
		if readErr == nil && OpenAISiwcCredentialEpoch(latest) != OpenAISiwcCredentialEpoch(account) {
			readErr = siwcBadRequest("CREDENTIAL_CHANGED", "SIWC credentials changed during proxy admission")
		}
		if readErr == nil {
			_, readErr = pinned.url(proxyCtx, latest)
		}
		if readErr != nil {
			release()
			return proxyCtx, func() {}, readErr
		}
	}
	return proxyCtx, release, nil
}

func (r *OpenAITokenRefresher) prepareSIWCProxyRequest(ctx context.Context, account *Account) (context.Context, func(), error) {
	if r == nil || r.openaiOAuthService == nil {
		return ctx, func() {}, nil
	}
	return beginSIWCProxyRequest(ctx, r.openaiOAuthService.proxyResolver, r.openaiOAuthService.proxyRepo, account)
}

type siwcProxyRequestPreparer interface {
	prepareSIWCProxyRequest(context.Context, *Account) (context.Context, func(), error)
}

func prepareSIWCExecutorProxyRequest(ctx context.Context, executor OAuthRefreshExecutor, account *Account) (context.Context, func(), error) {
	if preparer, ok := executor.(siwcProxyRequestPreparer); ok {
		return preparer.prepareSIWCProxyRequest(ctx, account)
	}
	return ctx, func() {}, nil
}

func (e *rateLimitedOAuthRefreshExecutor) prepareSIWCProxyRequest(ctx context.Context, account *Account) (context.Context, func(), error) {
	return prepareSIWCExecutorProxyRequest(ctx, e.OAuthRefreshExecutor, account)
}

func (e *forcedOAuthRecoveryRefresher) prepareSIWCProxyRequest(ctx context.Context, account *Account) (context.Context, func(), error) {
	return prepareSIWCExecutorProxyRequest(ctx, e.OAuthRefreshExecutor, account)
}

func (s *OpenAIGatewayService) prepareSIWCHTTPProxyRequest(ctx context.Context, account *Account) (context.Context, func(), error) {
	if account != nil && account.IsOpenAISiwc() && s.openAITokenProvider == nil {
		return ctx, func() {}, errors.New("SIWC token provider is unavailable")
	}
	return s.prepareSIWCProxyRequest(ctx, account)
}

const siwcRefreshFinalizationTimeout = 10 * time.Second

type siwcRefreshFinalizationContextKey struct{}
type siwcRefreshFinalization struct {
	ctx          context.Context
	cancel       context.CancelFunc
	releaseLease func()
}

func (f *siwcRefreshFinalization) retainProxy(ctx context.Context) error {
	pinned, _ := ctx.Value(siwcProxyContextKey{}).(*siwcRequestProxy)
	if pinned == nil || pinned.resolved == nil || !pinned.resolved.assignment || f.releaseLease != nil {
		return nil
	}
	resolved := pinned.resolved
	release, err := pinned.resolver.assignment.retainRequestLease(ctx, proxyPoolRequestLeaseKey{resolved.assignmentScope, resolved.ProxyID, pinned.account.ProxyPoolBindingAccountID(), resolved.requestID, resolved.leaseToken, *resolved.MemberID})
	if err != nil {
		return err
	}
	f.releaseLease = release
	return nil
}

func (f *siwcRefreshFinalization) begin(ctx context.Context) context.Context {
	if f.ctx == nil {
		f.ctx, f.cancel = context.WithTimeout(context.WithoutCancel(ctx), siwcRefreshFinalizationTimeout)
	}
	return f.ctx
}

func (f *siwcRefreshFinalization) close() {
	if f.cancel != nil {
		f.cancel()
	}
	if f.releaseLease != nil {
		f.releaseLease()
		f.releaseLease = nil
	}
}

// Scheduling releases account slots per turn; a SIWC socket keeps its proxy
// assignment until its physical connection has closed.
type siwcWSProxyLeaseContextKey struct{}
type siwcWSProxyLease struct {
	release func()
	adopted bool
}

type siwcWSProxyLeases struct {
	mu       sync.Mutex
	releases map[string]*siwcWSProxyLease
	done     chan struct{}
	closed   bool
}

func WithSIWCWebSocketProxyLifecycle(ctx context.Context) (context.Context, func()) {
	leases := &siwcWSProxyLeases{releases: make(map[string]*siwcWSProxyLease), done: make(chan struct{})}
	return context.WithValue(ctx, siwcWSProxyLeaseContextKey{}, leases), func() {
		leases.mu.Lock()
		defer leases.mu.Unlock()
		if leases.closed {
			return
		}
		leases.closed = true
		for key, lease := range leases.releases {
			lease.release()
			delete(leases.releases, key)
		}
		close(leases.done)
	}
}

func siwcWebSocketProxyLeaseContext(ctx context.Context, account *Account) context.Context {
	if ctx != nil && account != nil && account.IsOpenAISiwc() {
		if leases, _ := ctx.Value(siwcWSProxyLeaseContextKey{}).(*siwcWSProxyLeases); leases != nil {
			// Keep pending sessions and existing scheduler bindings under their
			// original request ID when extending cancellation to the socket close.
			if requestID := proxyPoolRequestID(ctx); requestID != "" {
				ctx = context.WithValue(ctx, ctxkey.RequestID, requestID)
			}
			return withProxyPoolRequestDone(ctx, leases.done)
		}
	}
	return ctx
}

func retainSIWCWebSocketProxyLease(ctx context.Context, account *Account, token string, release func()) func() {
	if ctx == nil || account == nil || !account.IsOpenAISiwc() {
		return release
	}
	leases, _ := ctx.Value(siwcWSProxyLeaseContextKey{}).(*siwcWSProxyLeases)
	if leases == nil {
		return release
	}
	leases.mu.Lock()
	if leases.closed {
		leases.mu.Unlock()
		return release
	}
	key := fmt.Sprintf("%d:%s", account.ID, token)
	lease := leases.releases[key]
	if lease == nil {
		lease = &siwcWSProxyLease{release: release}
		leases.releases[key] = lease
	}
	leases.mu.Unlock()
	return func() {
		leases.mu.Lock()
		defer leases.mu.Unlock()
		if lease.adopted && !leases.closed {
			return
		}
		delete(leases.releases, key)
		lease.release()
	}
}

// Only the final admitted candidate can transfer its slot to an upstream dial.
// Rejected candidates keep their ordinary immediate release behavior.
func adoptSIWCWebSocketProxyLease(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	pinned, _ := ctx.Value(siwcProxyContextKey{}).(*siwcRequestProxy)
	leases, _ := ctx.Value(siwcWSProxyLeaseContextKey{}).(*siwcWSProxyLeases)
	if pinned == nil || pinned.resolved == nil || !pinned.resolved.assignment || leases == nil {
		return nil
	}
	resolved := pinned.resolved
	key := fmt.Sprintf("%d:%s", pinned.account.ID, resolved.leaseToken)
	leases.mu.Lock()
	defer leases.mu.Unlock()
	if leases.closed {
		return siwcProxyChanged()
	}
	owner := proxyPoolRequestLeaseKey{resolved.assignmentScope, resolved.ProxyID, pinned.account.ProxyPoolBindingAccountID(), resolved.requestID, resolved.leaseToken, *resolved.MemberID}
	if _, active := pinned.resolver.assignment.requestLeases.Load(owner); !active {
		return siwcProxyChanged()
	}
	lease := leases.releases[key]
	if lease == nil {
		lease = &siwcWSProxyLease{release: func() { pinned.release(ctx, resolved) }}
		leases.releases[key] = lease
	}
	lease.adopted = true
	return nil
}

func abandonSIWCWebSocketProxyLease(ctx context.Context) {
	pinned, _ := ctx.Value(siwcProxyContextKey{}).(*siwcRequestProxy)
	leases, _ := ctx.Value(siwcWSProxyLeaseContextKey{}).(*siwcWSProxyLeases)
	if pinned == nil || pinned.resolved == nil || leases == nil {
		return
	}
	key := fmt.Sprintf("%d:%s", pinned.account.ID, pinned.resolved.leaseToken)
	leases.mu.Lock()
	defer leases.mu.Unlock()
	if lease := leases.releases[key]; lease != nil {
		lease.adopted = false
		delete(leases.releases, key)
		lease.release()
	}
}
