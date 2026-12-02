package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	fireFlyAnonymousCredentialCountKey           = "anonymous_credential_count"
	fireFlyAnonymousDefaultCount                 = 8
	fireFlyAnonymousMaxCount                     = 128
	fireFlyAnonymousDefaultTTLSeconds            = 45
	fireFlyAnonymousSessionMaxUses               = 2
	fireFlyAnonymousTokenExpirySkew              = 30 * time.Second
	fireFlyAnonymousDefaultProxyCooldownDuration = time.Minute
	fireFlyAnonymousWarmupRefillTimeout          = 30 * time.Second
	fireFlyAnonymousKnownProxyURLTTL             = time.Hour
)

const (
	FireFlySessionPoolModeAccount     = "account"
	FireFlySessionPoolModeGlobalProxy = "global_proxy"
)

// FireFlyAnonymousDevice is a locally cached anonymous browser/device identity
// tuple for the native FireFly anonymous flow.
type FireFlyAnonymousDevice struct {
	FP                 string
	ARP                string
	ForterID           string
	UsesRemaining      int
	MintedAt           time.Time
	ExpiresAt          time.Time
	ProxyURL           string
	LastLeaseAccountID int64

	browserExecutor  fireFlyHTTPExecutor
	browserCloseOnce sync.Once
}

type FireFlyAnonymousSession struct {
	Device             *FireFlyAnonymousDevice
	Token              *FireFlyToken
	AccessToken        string
	GuestID            string
	MintedAt           time.Time
	ExpiresAt          time.Time
	ProxyURL           string
	CookieHeader       string
	CacheHit           bool
	LastLeaseAccountID int64
}

type FireFlyAnonymousSessionReleaseOptions struct {
	Err         error
	Mode        string
	SkipConsume bool
}

type FireFlyAnonymousPoolStats struct {
	ReadySessions           int
	ReadyDevices            int
	SessionMintFlights      int
	WarmupFlights           int
	ReadySessionsByProxyURL map[string]int
	ReadyDevicesByProxyURL  map[string]int
	ReadySessionsByAccount  map[int64]int
	ReadyDevicesByAccount   map[int64]int
	CooldownProxyURLs       map[string]time.Time
}

type FireFlyAnonymousWarmPoolOptions struct {
	PoolMode        string
	Enabled         bool
	TargetReady     int
	LowWatermark    int
	PerProxyTarget  int
	RefillBatchSize int
	DeviceTTL       time.Duration
	ProxyCooldown   time.Duration
}

type FireFlyAnonymousSessionMinter func(ctx context.Context, device *FireFlyAnonymousDevice, usesRemaining int, proxyURL string) (*FireFlyAnonymousSession, error)

type fireFlyAnonymousPoolKey string

// FireFlyAnonymousPool keeps short-lived anonymous credentials bucketed by
// account by default. Account buckets preserve the logical browser session and
// rebind its transport when a later lease resolves a different proxy. When
// explicitly requested, global_proxy buckets remain isolated by proxy URL.
// UsesRemaining is maintained by feature-auth-profile quota sync or by the mint
// initial value.
type FireFlyAnonymousPool struct {
	mu                 sync.Mutex
	accounts           map[fireFlyAnonymousPoolKey][]*FireFlyAnonymousDevice
	sessions           map[fireFlyAnonymousPoolKey][]*FireFlyAnonymousSession
	sessionMintFlights map[string]*fireFlyAnonymousSessionMintFlight
	warmupFlights      map[string]int
	proxyCooldownUntil map[fireFlyAnonymousPoolKey]time.Time
	knownProxyURLs     map[string]time.Time
}

func NewFireFlyAnonymousPool() *FireFlyAnonymousPool {
	return &FireFlyAnonymousPool{
		accounts:           make(map[fireFlyAnonymousPoolKey][]*FireFlyAnonymousDevice),
		sessions:           make(map[fireFlyAnonymousPoolKey][]*FireFlyAnonymousSession),
		sessionMintFlights: make(map[string]*fireFlyAnonymousSessionMintFlight),
		warmupFlights:      make(map[string]int),
		proxyCooldownUntil: make(map[fireFlyAnonymousPoolKey]time.Time),
		knownProxyURLs:     make(map[string]time.Time),
	}
}

// TargetReadyCount returns the desired ready device count configured on an
// account. It accepts numeric and string credential values, defaults to 8, and
// caps to the account credential upper bound of 128.
func (p *FireFlyAnonymousPool) TargetReadyCount(account *Account) int {
	return fireFlyAnonymousTargetReadyCount(account)
}

// NormalizeFireFlyAccountCredentials validates client input; Adobe tokens are server-issued.
func NormalizeFireFlyAccountCredentials(credentials map[string]any, applyDefault bool) (map[string]any, error) {
	if mode, present := credentials["auth_mode"]; present {
		if mode == FireFlyAuthModeAdobe {
			if len(credentials) != 2 {
				return nil, fireFlyCredentialsInvalidError()
			}
			raw, ok := credentials["cookie_header"].(string)
			if !ok {
				return nil, ErrFireFlyAdobeInvalidCookie
			}
			cookie, err := NormalizeFireFlyCookie(raw)
			if err != nil {
				return nil, err
			}
			return map[string]any{"auth_mode": FireFlyAuthModeAdobe, "cookie_header": cookie}, nil
		}
		if mode != FireFlyAuthModeAnonymous {
			return nil, fireFlyCredentialsInvalidError()
		}
		anonymous := make(map[string]any, len(credentials)-1)
		for key, value := range credentials {
			if key != "auth_mode" {
				anonymous[key] = value
			}
		}
		normalized, err := NormalizeFireFlyAccountCredentials(anonymous, applyDefault)
		if err != nil {
			return nil, err
		}
		if normalized == nil {
			normalized = map[string]any{}
		}
		normalized["auth_mode"] = FireFlyAuthModeAnonymous
		return normalized, nil
	}
	if len(credentials) == 0 {
		if applyDefault {
			return map[string]any{fireFlyAnonymousCredentialCountKey: int64(fireFlyAnonymousDefaultCount)}, nil
		}
		return credentials, nil
	}
	if len(credentials) != 1 {
		return nil, fireFlyCredentialsInvalidError()
	}
	raw, ok := credentials[fireFlyAnonymousCredentialCountKey]
	if !ok {
		return nil, fireFlyCredentialsInvalidError()
	}
	count, ok := fireFlyAnonymousCredentialCount(raw)
	if !ok || count < 1 || count > fireFlyAnonymousMaxCount {
		return nil, fireFlyCredentialsInvalidError()
	}
	return map[string]any{fireFlyAnonymousCredentialCountKey: int64(count)}, nil
}

func fireFlyCredentialsInvalidError() error {
	return infraerrors.BadRequest(
		"FIREFLY_CREDENTIALS_INVALID",
		"invalid firefly credentials: anonymous mode requires anonymous_credential_count (1-128); adobe mode requires cookie_header",
	)
}

func (p *FireFlyAnonymousPool) Stats(now time.Time) FireFlyAnonymousPoolStats {
	stats := FireFlyAnonymousPoolStats{
		ReadySessionsByProxyURL: make(map[string]int),
		ReadyDevicesByProxyURL:  make(map[string]int),
		ReadySessionsByAccount:  make(map[int64]int),
		ReadyDevicesByAccount:   make(map[int64]int),
		CooldownProxyURLs:       make(map[string]time.Time),
	}
	if p == nil {
		return stats
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureAccountsLocked()
	p.ensureSessionsLocked()
	p.ensureSessionMintFlightsLocked()
	p.ensureWarmupFlightsLocked()
	p.ensureProxyCooldownLocked()
	p.pruneUnusableLocked(now)

	for key, until := range p.proxyCooldownUntil {
		if !p.proxyInCooldownLocked(key, now) {
			continue
		}
		_, proxyURL, isAccount := fireFlyAnonymousStatsKeyParts(key)
		if isAccount {
			continue
		}
		stats.CooldownProxyURLs[proxyURL] = until
	}

	for key, sessions := range p.sessions {
		for _, session := range sessions {
			if !fireFlyAnonymousSessionUsable(session, now) {
				continue
			}
			stats.ReadySessions++
			accountID, proxyURL, isAccount := fireFlyAnonymousStatsKeyParts(key)
			if isAccount {
				stats.ReadySessionsByAccount[accountID]++
				continue
			}
			stats.ReadySessionsByProxyURL[proxyURL]++
		}
	}
	for key, devices := range p.accounts {
		for _, device := range devices {
			if !fireFlyAnonymousDeviceUsableAt(device, now) {
				continue
			}
			stats.ReadyDevices++
			accountID, proxyURL, isAccount := fireFlyAnonymousStatsKeyParts(key)
			if isAccount {
				stats.ReadyDevicesByAccount[accountID]++
				continue
			}
			stats.ReadyDevicesByProxyURL[proxyURL]++
		}
	}
	stats.SessionMintFlights = len(p.sessionMintFlights)
	stats.WarmupFlights = len(p.warmupFlights)
	return stats
}

func (p *FireFlyAnonymousPool) ReadySessionCount(now time.Time) int {
	return p.Stats(now).ReadySessions
}

func (p *FireFlyAnonymousPool) ReadySessionCountForProxyURL(proxyURL string, now time.Time) int {
	return p.Stats(now).ReadySessionsByProxyURL[normalizeFireFlyAnonymousProxyURL(proxyURL)]
}

func (p *FireFlyAnonymousPool) KnownProxyURLs(now time.Time) []string {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureKnownProxyURLsLocked()
	p.pruneKnownProxyURLsLocked(now)
	proxyURLs := make([]string, 0, len(p.knownProxyURLs))
	seen := make(map[string]struct{}, len(p.knownProxyURLs))
	for proxyURL := range p.knownProxyURLs {
		proxyURL = normalizeFireFlyAnonymousProxyURL(proxyURL)
		if _, ok := seen[proxyURL]; ok {
			continue
		}
		seen[proxyURL] = struct{}{}
		proxyURLs = append(proxyURLs, proxyURL)
	}
	sort.Strings(proxyURLs)
	return proxyURLs
}

func (p *FireFlyAnonymousPool) MarkProxyCooldown(proxyURL string, until time.Time) {
	if p == nil {
		return
	}
	proxyURL = normalizeFireFlyAnonymousProxyURL(proxyURL)
	key := fireFlyAnonymousProxyPoolKey(proxyURL)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.recordKnownProxyURLLocked(proxyURL, time.Now())
	p.ensureProxyCooldownLocked()
	if until.IsZero() {
		delete(p.proxyCooldownUntil, key)
		return
	}
	if existing, ok := p.proxyCooldownUntil[key]; ok && existing.After(until) {
		return
	}
	p.proxyCooldownUntil[key] = until
}

func (p *FireFlyAnonymousPool) ProxyCooldownUntil(proxyURL string) time.Time {
	if p == nil {
		return time.Time{}
	}
	proxyURL = normalizeFireFlyAnonymousProxyURL(proxyURL)
	key := fireFlyAnonymousProxyPoolKey(proxyURL)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureProxyCooldownLocked()
	if !p.proxyInCooldownLocked(key, time.Now()) {
		return time.Time{}
	}
	return p.proxyCooldownUntil[key]
}

func (p *FireFlyAnonymousPool) MaybeRefillSessionsAsync(ctx context.Context, proxyURL string, opts FireFlyAnonymousWarmPoolOptions, mintSession FireFlyAnonymousSessionMinter) {
	p.MaybeRefillAssignedSessionsAsync(ctx, []string{proxyURL}, proxyURL, opts, mintSession)
}

func (p *FireFlyAnonymousPool) MaybeRefillAssignedSessionsAsync(ctx context.Context, assignedProxyURLs []string, currentProxyURL string, opts FireFlyAnonymousWarmPoolOptions, mintSession FireFlyAnonymousSessionMinter) {
	if p == nil || !opts.Enabled || normalizeFireFlySessionPoolMode(opts.PoolMode) != FireFlySessionPoolModeGlobalProxy || mintSession == nil {
		return
	}

	proxyURLs := make([]string, 0, len(assignedProxyURLs)+1)
	seen := make(map[string]struct{}, len(assignedProxyURLs)+1)
	appendProxyURL := func(proxyURL string) {
		proxyURL = normalizeFireFlyAnonymousProxyURL(proxyURL)
		if _, ok := seen[proxyURL]; ok {
			return
		}
		seen[proxyURL] = struct{}{}
		proxyURLs = append(proxyURLs, proxyURL)
	}
	appendProxyURL(currentProxyURL)
	for _, proxyURL := range assignedProxyURLs {
		appendProxyURL(proxyURL)
	}

	targetReady := max(opts.TargetReady, 0)
	lowWatermark := max(opts.LowWatermark, 0)
	perProxyTarget := opts.PerProxyTarget
	if perProxyTarget < 1 {
		perProxyTarget = targetReady
	}
	batchSize := max(opts.RefillBatchSize, 1)
	type candidate struct {
		proxyURL string
		ready    int
	}
	type schedule struct {
		proxyURL string
		count    int
	}

	now := time.Now()
	p.mu.Lock()
	p.ensureSessionsLocked()
	p.ensureWarmupFlightsLocked()
	p.ensureProxyCooldownLocked()
	p.pruneUnusableLocked(now)
	for _, proxyURL := range proxyURLs {
		p.recordKnownProxyURLLocked(proxyURL, now)
	}
	readyByProxyURL := make(map[string]int, len(proxyURLs))
	totalReady := 0
	for key, sessions := range p.sessions {
		_, proxyURL, isAccount := fireFlyAnonymousStatsKeyParts(key)
		if isAccount {
			continue
		}
		for _, session := range sessions {
			if fireFlyAnonymousSessionUsable(session, now) {
				totalReady++
				readyByProxyURL[proxyURL]++
			}
		}
	}
	totalInFlight := 0
	for _, count := range p.warmupFlights {
		totalInFlight += count
	}
	remaining := targetReady - totalReady - totalInFlight
	candidates := make([]candidate, 0, len(proxyURLs))
	if perProxyTarget > 0 {
		for _, proxyURL := range proxyURLs {
			if p.proxyInCooldownLocked(fireFlyAnonymousProxyPoolKey(proxyURL), now) {
				continue
			}
			if _, inFlight := p.warmupFlights[proxyURL]; inFlight {
				continue
			}
			ready := readyByProxyURL[proxyURL]
			if ready < perProxyTarget {
				candidates = append(candidates, candidate{proxyURL: proxyURL, ready: ready})
			}
		}
	}
	if totalReady >= lowWatermark && len(candidates) == 0 {
		p.mu.Unlock()
		return
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].ready < candidates[j].ready
	})

	schedules := make([]schedule, len(candidates))
	for remaining > 0 {
		coldest := -1
		for i, candidate := range candidates {
			reserved := schedules[i].count
			if reserved >= batchSize || candidate.ready+reserved >= perProxyTarget {
				continue
			}
			if coldest < 0 || candidate.ready+reserved < candidates[coldest].ready+schedules[coldest].count {
				coldest = i
			}
		}
		if coldest < 0 {
			break
		}
		schedules[coldest] = schedule{
			proxyURL: candidates[coldest].proxyURL,
			count:    schedules[coldest].count + 1,
		}
		remaining--
	}
	activeSchedules := schedules[:0]
	for _, schedule := range schedules {
		if schedule.count == 0 {
			continue
		}
		p.warmupFlights[schedule.proxyURL] = schedule.count
		activeSchedules = append(activeSchedules, schedule)
	}
	schedules = activeSchedules
	p.mu.Unlock()

	for _, schedule := range schedules {
		go p.refillSessions(ctx, fireFlyAnonymousProxyPoolKey(schedule.proxyURL), schedule.proxyURL, schedule.count, opts, mintSession)
	}
}

// Acquire returns a reusable non-expired device for the account or mints a new
// one. Get is provided as an alias for adapter call sites that prefer that name.
func (p *FireFlyAnonymousPool) Acquire(account *Account, settings *FireFlySettings) (*FireFlyAnonymousDevice, error) {
	proxyURL := ""
	if account != nil && account.ProxyID != nil && account.Proxy != nil {
		if account.Proxy.IsPool() {
			return nil, ErrNoProxyPoolMembersAvailable
		}
		proxyURL = account.Proxy.URL()
	}
	return p.AcquireWithProxyURL(account, settings, proxyURL)
}

// AcquireWithProxy pins one resolved proxy for the returned lease. In account
// mode, a later lease may reuse the identity after its browser transport has
// been rebound; no active request changes proxy in place.
func (p *FireFlyAnonymousPool) AcquireWithProxy(account *Account, settings *FireFlySettings, proxyURL string) (*FireFlyAnonymousDevice, error) {
	return p.AcquireWithProxyURL(account, settings, proxyURL)
}

func (p *FireFlyAnonymousPool) AcquireWithProxyURL(account *Account, settings *FireFlySettings, proxyURL string) (*FireFlyAnonymousDevice, error) {
	return p.AcquireWithOptions(account, settings, proxyURL, FireFlySessionPoolModeAccount)
}

func (p *FireFlyAnonymousPool) AcquireWithOptions(account *Account, settings *FireFlySettings, proxyURL string, mode string) (*FireFlyAnonymousDevice, error) {
	return p.acquire(account, settings, proxyURL, mode)
}

func (p *FireFlyAnonymousPool) AcquireSessionWithProxyURL(ctx context.Context, account *Account, settings *FireFlySettings, proxyURL string, mintSession FireFlyAnonymousSessionMinter) (*FireFlyAnonymousSession, error) {
	return p.AcquireSessionWithOptions(ctx, account, settings, proxyURL, FireFlySessionPoolModeAccount, mintSession)
}

// RebindSessionProxyURL changes only the active session's proxy transport. The
// logical session, token, cookies, device identity, quota, and expiry are kept.
func (p *FireFlyAnonymousPool) RebindSessionProxyURL(session *FireFlyAnonymousSession, proxyURL string) error {
	if p == nil {
		return errors.New("firefly anonymous pool is required")
	}
	if session == nil || session.Device == nil {
		return errors.New("firefly anonymous session is required")
	}
	proxyURL = normalizeFireFlyAnonymousProxyURL(proxyURL)
	if fireFlyAnonymousSessionExecutor(session) == nil {
		// Legacy sessions have no persistent browser transport; keep their logical
		// identity and update the fixed proxy used by the request transport.
		session.ProxyURL = proxyURL
		session.Device.ProxyURL = proxyURL
	} else if err := rebindFireFlyAnonymousSessionProxyURL(session, proxyURL); err != nil {
		return newFireFlyTransportError(fmt.Errorf("rebind firefly browser session proxy: %w", err))
	}
	p.mu.Lock()
	p.recordKnownProxyURLLocked(proxyURL, time.Now())
	p.mu.Unlock()
	return nil
}

func (p *FireFlyAnonymousPool) AcquireSessionWithOptions(ctx context.Context, account *Account, settings *FireFlySettings, proxyURL string, mode string, mintSession FireFlyAnonymousSessionMinter) (*FireFlyAnonymousSession, error) {
	if account.IsFireFlyAdobe() {
		return nil, ErrFireFlyAdobeConfiguration
	}
	if p == nil {
		p = NewFireFlyAnonymousPool()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	accountID := fireFlyAnonymousAccountID(account)
	now := time.Now()
	ttl := fireFlyAnonymousDeviceTTL(settings)
	proxyURL = normalizeFireFlyAnonymousProxyURL(proxyURL)
	key := fireFlyAnonymousPoolKeyForMode(mode, accountID, proxyURL)
	capacity := fireFlyAnonymousTargetReadyCount(account)
	p.mu.Lock()
	p.recordKnownProxyURLLocked(proxyURL, now)
	p.ensureSessionsLocked()
	selected := p.takeReusableSessionLocked(key, now)
	p.mu.Unlock()
	if selected != nil {
		if err := rebindFireFlyAnonymousSessionProxyURL(selected, proxyURL); err != nil {
			p.discardLeasedDevice(key, selected.Device)
			return nil, newFireFlyTransportError(fmt.Errorf("rebind firefly browser session proxy: %w", err))
		}
		markFireFlyAnonymousSessionLeaseAccount(selected, accountID)
		setFireFlyAnonymousDeviceExpiry(selected.Device, now, ttl)
		return selected, nil
	}
	p.mu.Lock()
	device := p.takeReusableDeviceLocked(key, now, ttl)
	p.mu.Unlock()
	if device != nil {
		if err := rebindFireFlyAnonymousDeviceProxyURL(device, proxyURL); err != nil {
			p.discardLeasedDevice(key, device)
			return nil, newFireFlyTransportError(fmt.Errorf("rebind firefly browser device proxy: %w", err))
		}
		markFireFlyAnonymousDeviceLeaseAccount(device, accountID)
		setFireFlyAnonymousDeviceExpiry(device, now, ttl)
		session, err := mintSession(ctx, device, device.UsesRemaining, proxyURL)
		if err != nil {
			p.markProxyCooldownOnSessionMintError(proxyURL, err)
			p.mu.Lock()
			if isFireFlyAnonymousSessionInvalidError(err) {
				p.removeDeviceLocked(key, device)
				p.removeSessionsForDeviceLocked(key, device)
				p.closeDeviceIfUnreferencedLocked(device)
			} else {
				p.ensureDeviceLocked(key, device)
			}
			p.mu.Unlock()
			return nil, err
		}
		setFireFlyAnonymousSessionDeviceExpiry(session, now, ttl)
		markFireFlyAnonymousSessionLeaseAccount(session, accountID)
		return session, nil
	}
	session, err := p.acquireSessionMintFlight(ctx, key, capacity, proxyURL, ttl, mintSession)
	if session != nil {
		setFireFlyAnonymousSessionDeviceExpiry(session, now, ttl)
		markFireFlyAnonymousSessionLeaseAccount(session, accountID)
	}
	return session, err
}

func (p *FireFlyAnonymousPool) ReleaseSession(accountID int64, session *FireFlyAnonymousSession, err error) {
	p.ReleaseSessionWithReleaseOptions(accountID, session, FireFlyAnonymousSessionReleaseOptions{Err: err, Mode: FireFlySessionPoolModeAccount})
}

func (p *FireFlyAnonymousPool) ReleaseSessionWithOptions(accountID int64, session *FireFlyAnonymousSession, err error, mode string) {
	p.ReleaseSessionWithReleaseOptions(accountID, session, FireFlyAnonymousSessionReleaseOptions{Err: err, Mode: mode})
}

func (p *FireFlyAnonymousPool) ReleaseSessionWithReleaseOptions(accountID int64, session *FireFlyAnonymousSession, options FireFlyAnonymousSessionReleaseOptions) {
	if p == nil || session == nil {
		return
	}
	proxyURL := normalizeFireFlyAnonymousProxyURL(session.ProxyURL)
	key := fireFlyAnonymousPoolKeyForMode(options.Mode, accountID, proxyURL)
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.recordKnownProxyURLLocked(proxyURL, now)
	discard := fireFlyAnonymousDeviceShouldDiscard(options.Err)
	consume := !options.SkipConsume && fireFlyAnonymousDeviceShouldConsume(options.Err)
	if consume && session.Device != nil && session.Device.UsesRemaining > 0 {
		session.Device.UsesRemaining--
	}
	if session.Device == nil || session.Device.UsesRemaining <= 0 || !fireFlyAnonymousSessionAcquireCandidate(session, now) {
		discard = true
	}
	if discard {
		p.removeSessionLocked(key, session)
		p.removeDeviceLocked(key, session.Device)
		p.closeDeviceIfUnreferencedLocked(session.Device)
		return
	}
	markFireFlyAnonymousSessionLeaseAccount(session, accountID)
	p.ensureSessionLocked(key, session)
	p.ensureDeviceLocked(key, session.Device)
}

func (p *FireFlyAnonymousPool) acquire(account *Account, settings *FireFlySettings, proxyURL string, mode string) (*FireFlyAnonymousDevice, error) {
	if account.IsFireFlyAdobe() {
		return nil, ErrFireFlyAdobeConfiguration
	}
	if p == nil {
		p = NewFireFlyAnonymousPool()
	}
	accountID := fireFlyAnonymousAccountID(account)
	now := time.Now()
	ttl := fireFlyAnonymousDeviceTTL(settings)
	proxyURL = normalizeFireFlyAnonymousProxyURL(proxyURL)
	key := fireFlyAnonymousPoolKeyForMode(mode, accountID, proxyURL)
	capacity := fireFlyAnonymousTargetReadyCount(account)

	p.mu.Lock()
	p.recordKnownProxyURLLocked(proxyURL, now)
	p.ensureSessionsLocked()
	var selected *FireFlyAnonymousDevice
	if session := p.takeReusableSessionLocked(key, now); session != nil {
		selected = session.Device
	}
	if selected == nil {
		p.ensureAccountsLocked()
		selected = p.takeReusableDeviceLocked(key, now, ttl)
	}
	p.mu.Unlock()
	if selected != nil {
		if err := rebindFireFlyAnonymousDeviceProxyURL(selected, proxyURL); err != nil {
			p.discardLeasedDevice(key, selected)
			return nil, newFireFlyTransportError(fmt.Errorf("rebind firefly browser device proxy: %w", err))
		}
		markFireFlyAnonymousDeviceLeaseAccount(selected, accountID)
		setFireFlyAnonymousDeviceExpiry(selected, now, ttl)
		return selected, nil
	}

	device, err := p.raceMintDevices(key, capacity, proxyURL, ttl, settings)
	if device != nil {
		setFireFlyAnonymousDeviceExpiry(device, now, ttl)
		markFireFlyAnonymousDeviceLeaseAccount(device, accountID)
	}
	return device, err
}

func (p *FireFlyAnonymousPool) Get(account *Account, settings *FireFlySettings) (*FireFlyAnonymousDevice, error) {
	return p.Acquire(account, settings)
}

type fireFlyAnonymousMintResult struct {
	device *FireFlyAnonymousDevice
	err    error
}

type fireFlyAnonymousSessionMintResult struct {
	session *FireFlyAnonymousSession
	err     error
}

type fireFlyAnonymousSessionMintFlight struct {
	done    chan struct{}
	session *FireFlyAnonymousSession
	err     error
}

func (p *FireFlyAnonymousPool) refillSessions(_ context.Context, key fireFlyAnonymousPoolKey, proxyURL string, count int, opts FireFlyAnonymousWarmPoolOptions, mintSession FireFlyAnonymousSessionMinter) {
	defer func() {
		p.mu.Lock()
		p.ensureWarmupFlightsLocked()
		delete(p.warmupFlights, proxyURL)
		p.mu.Unlock()
	}()
	if count < 1 || mintSession == nil {
		return
	}
	targetReady := opts.TargetReady
	if targetReady < 0 {
		targetReady = 0
	}
	perProxyTarget := opts.PerProxyTarget
	if perProxyTarget < 1 {
		perProxyTarget = targetReady
	}
	deviceTTL := opts.DeviceTTL
	if deviceTTL <= 0 {
		deviceTTL = time.Duration(fireFlyAnonymousDefaultTTLSeconds) * time.Second
	}
	baseCtx := withFireFlyFixedProxyURL(context.Background(), proxyURL)
	refillCtx, cancel := context.WithTimeout(baseCtx, fireFlyAnonymousWarmupRefillTimeout)
	defer cancel()
	for i := 0; i < count; i++ {
		select {
		case <-refillCtx.Done():
			return
		default:
		}
		p.mu.Lock()
		p.ensureWarmupFlightsLocked()
		p.ensureSessionsLocked()
		p.pruneUnusableLocked(time.Now())
		totalReady, proxyReady := p.globalProxyReadySessionCountsLocked(key)
		totalInFlight := 0
		for _, reserved := range p.warmupFlights {
			totalInFlight += reserved
		}
		reserved := p.warmupFlights[proxyURL]
		canMint := reserved > 0 && totalReady+totalInFlight <= targetReady && proxyReady+reserved <= perProxyTarget
		p.mu.Unlock()
		if !canMint {
			return
		}

		session, err := mintSession(refillCtx, nil, fireFlyAnonymousSessionMaxUses, proxyURL)
		if err != nil {
			p.markProxyCooldownOnSessionMintErrorWithDuration(proxyURL, err, opts.ProxyCooldown)
			return
		}
		p.mu.Lock()
		p.ensureWarmupFlightsLocked()
		if remaining := p.warmupFlights[proxyURL]; remaining > 0 {
			p.warmupFlights[proxyURL] = remaining - 1
		}
		if session != nil {
			bindFireFlyAnonymousSessionProxyURL(session, proxyURL)
			setFireFlyAnonymousSessionDeviceExpiry(session, time.Now(), deviceTTL)
			p.ensureSessionsLocked()
			p.pruneUnusableLocked(time.Now())
			totalReady, proxyReady = p.globalProxyReadySessionCountsLocked(key)
			if totalReady < targetReady && proxyReady < perProxyTarget {
				p.ensureSessionLocked(key, session)
			} else if session.Device != nil {
				p.closeDeviceIfUnreferencedLocked(session.Device)
			}
		}
		p.mu.Unlock()
	}
}

func (p *FireFlyAnonymousPool) acquireSessionMintFlight(ctx context.Context, key fireFlyAnonymousPoolKey, capacity int, proxyURL string, ttl time.Duration, mintSession FireFlyAnonymousSessionMinter) (*FireFlyAnonymousSession, error) {
	if mintSession == nil {
		return nil, errors.New("firefly anonymous session minter is required")
	}
	for {
		p.mu.Lock()
		p.ensureSessionMintFlightsLocked()
		flight := p.sessionMintFlights[proxyURL]
		if flight == nil {
			flight = &fireFlyAnonymousSessionMintFlight{done: make(chan struct{})}
			p.sessionMintFlights[proxyURL] = flight
			p.mu.Unlock()

			session, err := p.raceMintSessions(ctx, key, capacity, proxyURL, ttl, mintSession)
			p.markProxyCooldownOnSessionMintError(proxyURL, err)

			p.mu.Lock()
			flight.session = session
			flight.err = err
			if p.sessionMintFlights[proxyURL] == flight {
				delete(p.sessionMintFlights, proxyURL)
			}
			close(flight.done)
			p.mu.Unlock()
			return session, err
		}
		p.mu.Unlock()

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-flight.done:
		}

		p.mu.Lock()
		selected := p.takeReusableSessionLocked(key, time.Now())
		p.mu.Unlock()
		if selected != nil {
			if err := rebindFireFlyAnonymousSessionProxyURL(selected, proxyURL); err != nil {
				p.discardLeasedDevice(key, selected.Device)
				return nil, newFireFlyTransportError(fmt.Errorf("rebind firefly browser session proxy: %w", err))
			}
			return selected, nil
		}
		if flight.err != nil {
			if (errors.Is(flight.err, context.Canceled) || errors.Is(flight.err, context.DeadlineExceeded)) && ctx.Err() == nil {
				continue
			}
			return nil, flight.err
		}
	}
}

func (p *FireFlyAnonymousPool) raceMintSessions(ctx context.Context, key fireFlyAnonymousPoolKey, capacity int, proxyURL string, ttl time.Duration, mintSession FireFlyAnonymousSessionMinter) (*FireFlyAnonymousSession, error) {
	workers := fireFlyAnonymousMintConcurrency(capacity)
	results := make(chan fireFlyAnonymousSessionMintResult, workers)
	for i := 0; i < workers; i++ {
		go func() {
			session, err := mintSession(ctx, nil, fireFlyAnonymousSessionMaxUses, proxyURL)
			if err != nil {
				results <- fireFlyAnonymousSessionMintResult{err: err}
				return
			}
			results <- fireFlyAnonymousSessionMintResult{session: session}
		}()
	}
	var firstErr error
	for i := 0; i < workers; i++ {
		result := <-results
		if result.err != nil || result.session == nil {
			if firstErr == nil {
				firstErr = result.err
			}
			continue
		}
		p.cacheSessionMintRemainders(key, results, workers-i-1, ttl)
		return result.session, nil
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return nil, errors.New("firefly anonymous session mint returned no session")
}

func (p *FireFlyAnonymousPool) cacheSessionMintRemainders(key fireFlyAnonymousPoolKey, results <-chan fireFlyAnonymousSessionMintResult, remaining int, ttl time.Duration) {
	for i := 0; i < remaining; i++ {
		result := <-results
		if result.err != nil || result.session == nil {
			continue
		}
		setFireFlyAnonymousSessionDeviceExpiry(result.session, time.Now(), ttl)
		p.mu.Lock()
		p.ensureSessionLocked(key, result.session)
		p.mu.Unlock()
	}
}

func (p *FireFlyAnonymousPool) raceMintDevices(key fireFlyAnonymousPoolKey, capacity int, proxyURL string, ttl time.Duration, settings *FireFlySettings) (*FireFlyAnonymousDevice, error) {
	workers := fireFlyAnonymousMintConcurrency(capacity)
	resolved := resolveFireFlyClientSettings(settings)
	hooks := snapshotFireFlyRuntimeHooks()
	results := make(chan fireFlyAnonymousMintResult, workers)
	for i := 0; i < workers; i++ {
		go func() {
			device, err := generateFireFlyBFPDeviceWithHooks(capacity, proxyURL, resolved, hooks)
			results <- fireFlyAnonymousMintResult{device: device, err: err}
		}()
	}

	var firstErr error
	for i := 0; i < workers; i++ {
		result := <-results
		if result.err != nil || result.device == nil {
			if firstErr == nil {
				firstErr = result.err
			}
			continue
		}
		go p.cacheMintRemainders(key, results, workers-i-1, ttl)
		return result.device, nil
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return nil, errors.New("firefly anonymous device mint returned no device")
}

func (p *FireFlyAnonymousPool) cacheMintRemainders(key fireFlyAnonymousPoolKey, results <-chan fireFlyAnonymousMintResult, remaining int, ttl time.Duration) {
	for i := 0; i < remaining; i++ {
		result := <-results
		if result.err != nil || result.device == nil {
			continue
		}
		setFireFlyAnonymousDeviceExpiry(result.device, time.Now(), ttl)
		p.mu.Lock()
		p.ensureDeviceLocked(key, result.device)
		p.mu.Unlock()
	}
}

// Release records the result of a device use. Successful submits and
// taste_exhausted consume one use; invalid_usage discards the device; ordinary
// runtime/transport errors keep the device unchanged for retry/reuse.
func (p *FireFlyAnonymousPool) Release(accountID int64, device *FireFlyAnonymousDevice, err error) {
	p.ReleaseWithOptions(accountID, device, err, FireFlySessionPoolModeAccount)
}

func (p *FireFlyAnonymousPool) ReleaseWithOptions(accountID int64, device *FireFlyAnonymousDevice, err error, mode string) {
	if p == nil || device == nil {
		return
	}
	proxyURL := normalizeFireFlyAnonymousProxyURL(device.ProxyURL)
	key := fireFlyAnonymousPoolKeyForMode(mode, accountID, proxyURL)
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()

	discard := fireFlyAnonymousDeviceShouldDiscard(err)
	consume := fireFlyAnonymousDeviceShouldConsume(err)
	if consume && device.UsesRemaining > 0 {
		device.UsesRemaining--
	}
	if device.UsesRemaining <= 0 || !fireFlyAnonymousDeviceUsableAt(device, now) {
		discard = true
	}
	if discard {
		p.removeDeviceLocked(key, device)
		p.closeDeviceIfUnreferencedLocked(device)
		return
	}
	markFireFlyAnonymousDeviceLeaseAccount(device, accountID)
	p.ensureDeviceLocked(key, device)
}

func (p *FireFlyAnonymousPool) Report(accountID int64, device *FireFlyAnonymousDevice, err error) {
	p.Release(accountID, device, err)
}

func (p *FireFlyAnonymousPool) ensureAccountsLocked() {
	if p.accounts == nil {
		p.accounts = make(map[fireFlyAnonymousPoolKey][]*FireFlyAnonymousDevice)
	}
}

func (p *FireFlyAnonymousPool) ensureSessionsLocked() {
	if p.sessions == nil {
		p.sessions = make(map[fireFlyAnonymousPoolKey][]*FireFlyAnonymousSession)
	}
}

func (p *FireFlyAnonymousPool) ensureSessionMintFlightsLocked() {
	if p.sessionMintFlights == nil {
		p.sessionMintFlights = make(map[string]*fireFlyAnonymousSessionMintFlight)
	}
}

func (p *FireFlyAnonymousPool) ensureWarmupFlightsLocked() {
	if p.warmupFlights == nil {
		p.warmupFlights = make(map[string]int)
	}
}

func (p *FireFlyAnonymousPool) ensureProxyCooldownLocked() {
	if p.proxyCooldownUntil == nil {
		p.proxyCooldownUntil = make(map[fireFlyAnonymousPoolKey]time.Time)
	}
}

func (p *FireFlyAnonymousPool) ensureKnownProxyURLsLocked() {
	if p.knownProxyURLs == nil {
		p.knownProxyURLs = make(map[string]time.Time)
	}
}

func (p *FireFlyAnonymousPool) recordKnownProxyURLLocked(proxyURL string, now time.Time) {
	p.ensureKnownProxyURLsLocked()
	if now.IsZero() {
		now = time.Now()
	}
	p.pruneKnownProxyURLsLocked(now)
	p.knownProxyURLs[normalizeFireFlyAnonymousProxyURL(proxyURL)] = now
}

func (p *FireFlyAnonymousPool) pruneKnownProxyURLsLocked(now time.Time) {
	if now.IsZero() {
		now = time.Now()
	}
	for proxyURL, lastSeen := range p.knownProxyURLs {
		if lastSeen.IsZero() || now.Sub(lastSeen) >= fireFlyAnonymousKnownProxyURLTTL {
			delete(p.knownProxyURLs, proxyURL)
		}
	}
}

func (p *FireFlyAnonymousPool) proxyInCooldownLocked(key fireFlyAnonymousPoolKey, now time.Time) bool {
	p.ensureProxyCooldownLocked()
	until, ok := p.proxyCooldownUntil[key]
	if !ok || until.IsZero() {
		return false
	}
	if !now.Before(until) {
		delete(p.proxyCooldownUntil, key)
		return false
	}
	return true
}

func (p *FireFlyAnonymousPool) pruneUnusableLocked(now time.Time) {
	dropped := make(map[*FireFlyAnonymousDevice]struct{})
	for key, sessions := range p.sessions {
		candidates := sessions[:0]
		for _, session := range sessions {
			if fireFlyAnonymousSessionAcquireCandidate(session, now) {
				candidates = append(candidates, session)
				continue
			}
			if session != nil && session.Device != nil {
				dropped[session.Device] = struct{}{}
			}
		}
		for i := len(candidates); i < len(sessions); i++ {
			sessions[i] = nil
		}
		if len(candidates) == 0 {
			delete(p.sessions, key)
			continue
		}
		p.sessions[key] = candidates
	}
	for key, devices := range p.accounts {
		ready := devices[:0]
		for _, device := range devices {
			if fireFlyAnonymousDeviceUsableAt(device, now) {
				ready = append(ready, device)
				continue
			}
			if device != nil {
				dropped[device] = struct{}{}
			}
		}
		for i := len(ready); i < len(devices); i++ {
			devices[i] = nil
		}
		if len(ready) == 0 {
			delete(p.accounts, key)
			continue
		}
		p.accounts[key] = ready
	}
	for device := range dropped {
		p.closeDeviceIfUnreferencedLocked(device)
	}
}

func (p *FireFlyAnonymousPool) globalProxyReadySessionCountsLocked(proxyKey fireFlyAnonymousPoolKey) (int, int) {
	totalReady := 0
	proxyReady := 0
	now := time.Now()
	for key, sessions := range p.sessions {
		_, _, isAccount := fireFlyAnonymousStatsKeyParts(key)
		if isAccount {
			continue
		}
		for _, session := range sessions {
			if !fireFlyAnonymousSessionUsable(session, now) {
				continue
			}
			totalReady++
			if key == proxyKey {
				proxyReady++
			}
		}
	}
	return totalReady, proxyReady
}

func (p *FireFlyAnonymousPool) takeReusableSessionLocked(key fireFlyAnonymousPoolKey, now time.Time) *FireFlyAnonymousSession {
	sessions := p.sessions[key]
	kept := sessions[:0]
	dropped := make(map[*FireFlyAnonymousDevice]struct{})
	var selected *FireFlyAnonymousSession
	for _, session := range sessions {
		if session == nil || session.Device == nil {
			continue
		}
		if !fireFlyAnonymousSessionAcquireCandidate(session, now) {
			dropped[session.Device] = struct{}{}
			continue
		}
		if selected == nil {
			session.CacheHit = true
			selected = session
			p.removeDeviceLocked(key, session.Device)
			continue
		}
		kept = append(kept, session)
	}
	for i := len(kept); i < len(sessions); i++ {
		sessions[i] = nil
	}
	if len(kept) == 0 {
		delete(p.sessions, key)
	} else {
		p.sessions[key] = kept
	}
	for device := range dropped {
		p.closeDeviceIfUnreferencedLocked(device)
	}
	return selected
}

func (p *FireFlyAnonymousPool) ensureSessionLocked(key fireFlyAnonymousPoolKey, session *FireFlyAnonymousSession) {
	p.ensureSessionsLocked()
	sessions := p.sessions[key]
	for _, existing := range sessions {
		if existing == session {
			return
		}
	}
	p.sessions[key] = append(sessions, session)
}

func (p *FireFlyAnonymousPool) removeSessionLocked(key fireFlyAnonymousPoolKey, session *FireFlyAnonymousSession) {
	sessions := p.sessions[key]
	if len(sessions) == 0 {
		return
	}
	kept := sessions[:0]
	for _, existing := range sessions {
		if existing != session {
			kept = append(kept, existing)
		}
	}
	for i := len(kept); i < len(sessions); i++ {
		sessions[i] = nil
	}
	if len(kept) == 0 {
		delete(p.sessions, key)
		return
	}
	p.sessions[key] = kept
}

func (p *FireFlyAnonymousPool) removeSessionsForDeviceLocked(key fireFlyAnonymousPoolKey, device *FireFlyAnonymousDevice) {
	if device == nil {
		return
	}
	sessions := p.sessions[key]
	if len(sessions) == 0 {
		return
	}
	kept := sessions[:0]
	for _, session := range sessions {
		if session != nil && session.Device != device {
			kept = append(kept, session)
		}
	}
	for i := len(kept); i < len(sessions); i++ {
		sessions[i] = nil
	}
	if len(kept) == 0 {
		delete(p.sessions, key)
		return
	}
	p.sessions[key] = kept
}

func (p *FireFlyAnonymousPool) takeReusableDeviceLocked(key fireFlyAnonymousPoolKey, now time.Time, ttl time.Duration) *FireFlyAnonymousDevice {
	devices := p.accounts[key]
	kept := devices[:0]
	dropped := make([]*FireFlyAnonymousDevice, 0)
	var selected *FireFlyAnonymousDevice
	for _, device := range devices {
		if !fireFlyAnonymousDeviceUsable(device, now, ttl) {
			if device != nil {
				dropped = append(dropped, device)
			}
			continue
		}
		if selected == nil {
			selected = device
			continue
		}
		kept = append(kept, device)
	}
	for i := len(kept); i < len(devices); i++ {
		devices[i] = nil
	}
	if len(kept) == 0 {
		delete(p.accounts, key)
	} else {
		p.accounts[key] = kept
	}
	for _, device := range dropped {
		p.closeDeviceIfUnreferencedLocked(device)
	}
	return selected
}

func (p *FireFlyAnonymousPool) ensureDeviceLocked(key fireFlyAnonymousPoolKey, device *FireFlyAnonymousDevice) {
	p.ensureAccountsLocked()
	devices := p.accounts[key]
	for _, existing := range devices {
		if existing == device {
			return
		}
	}
	p.accounts[key] = append(devices, device)
}

func (p *FireFlyAnonymousPool) removeDeviceLocked(key fireFlyAnonymousPoolKey, device *FireFlyAnonymousDevice) {
	devices := p.accounts[key]
	if len(devices) == 0 {
		return
	}
	kept := devices[:0]
	for _, existing := range devices {
		if existing != device {
			kept = append(kept, existing)
		}
	}
	for i := len(kept); i < len(devices); i++ {
		devices[i] = nil
	}
	if len(kept) == 0 {
		delete(p.accounts, key)
		return
	}
	p.accounts[key] = kept
}

func (p *FireFlyAnonymousPool) discardLeasedDevice(key fireFlyAnonymousPoolKey, device *FireFlyAnonymousDevice) {
	if p == nil || device == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.removeSessionsForDeviceLocked(key, device)
	p.removeDeviceLocked(key, device)
	p.closeDeviceIfUnreferencedLocked(device)
}

func (p *FireFlyAnonymousPool) closeDeviceIfUnreferencedLocked(device *FireFlyAnonymousDevice) {
	if device == nil {
		return
	}
	for _, devices := range p.accounts {
		for _, existing := range devices {
			if existing == device {
				return
			}
		}
	}
	for _, sessions := range p.sessions {
		for _, session := range sessions {
			if session != nil && session.Device == device {
				return
			}
		}
	}
	device.closeBrowserExecutor()
}

func normalizeFireFlySessionPoolMode(mode string) string {
	switch strings.TrimSpace(strings.ToLower(mode)) {
	case FireFlySessionPoolModeGlobalProxy:
		return FireFlySessionPoolModeGlobalProxy
	default:
		return FireFlySessionPoolModeAccount
	}
}

func normalizeFireFlyAnonymousProxyURL(proxyURL string) string {
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL == "direct" {
		return ""
	}
	return proxyURL
}

func fireFlyAnonymousAccountPoolKey(accountID int64) fireFlyAnonymousPoolKey {
	return fireFlyAnonymousPoolKey(fmt.Sprintf("account:%d", accountID))
}

func fireFlyAnonymousProxyPoolKey(proxyURL string) fireFlyAnonymousPoolKey {
	proxyURL = normalizeFireFlyAnonymousProxyURL(proxyURL)
	if proxyURL == "" {
		return "direct"
	}
	return fireFlyAnonymousPoolKey("proxy:" + proxyURL)
}

func fireFlyAnonymousPoolKeyForMode(mode string, accountID int64, proxyURL string) fireFlyAnonymousPoolKey {
	if normalizeFireFlySessionPoolMode(mode) == FireFlySessionPoolModeGlobalProxy {
		return fireFlyAnonymousProxyPoolKey(proxyURL)
	}
	return fireFlyAnonymousAccountPoolKey(accountID)
}

func fireFlyAnonymousStatsKeyParts(key fireFlyAnonymousPoolKey) (int64, string, bool) {
	value := string(key)
	if accountIDText, ok := strings.CutPrefix(value, "account:"); ok {
		accountID, err := strconv.ParseInt(accountIDText, 10, 64)
		if err != nil {
			return 0, "", true
		}
		return accountID, "", true
	}
	if proxyURL, ok := strings.CutPrefix(value, "proxy:"); ok {
		return 0, normalizeFireFlyAnonymousProxyURL(proxyURL), false
	}
	if value == "direct" {
		return 0, "", false
	}
	return 0, normalizeFireFlyAnonymousProxyURL(value), false
}

func fireFlyAnonymousAccountID(account *Account) int64 {
	if account == nil {
		return 0
	}
	return account.ID
}

func fireFlyAnonymousDeviceTTL(settings *FireFlySettings) time.Duration {
	seconds := fireFlyAnonymousDefaultTTLSeconds
	if settings != nil && settings.DeviceTTLSeconds > 0 {
		seconds = settings.DeviceTTLSeconds
	}
	return time.Duration(seconds) * time.Second
}

func fireFlyAnonymousMintConcurrency(capacity int) int {
	if capacity < 1 {
		capacity = fireFlyAnonymousDefaultCount
	}
	workers := capacity / 2
	if workers < 1 {
		workers = 1
	}
	return workers
}

func fireFlyAnonymousTargetReadyCount(account *Account) int {
	if account == nil || account.Credentials == nil {
		return fireFlyAnonymousDefaultCount
	}
	value, ok := account.Credentials[fireFlyAnonymousCredentialCountKey]
	if !ok {
		return fireFlyAnonymousDefaultCount
	}
	count, ok := fireFlyAnonymousCredentialCount(value)
	if !ok {
		return fireFlyAnonymousDefaultCount
	}
	if count < 1 {
		return fireFlyAnonymousDefaultCount
	}
	if count > fireFlyAnonymousMaxCount {
		return fireFlyAnonymousMaxCount
	}
	return count
}

func fireFlyAnonymousCredentialCount(value any) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, true
	case int8:
		return int(v), true
	case int16:
		return int(v), true
	case int32:
		return int(v), true
	case int64:
		if v > math.MaxInt || v < math.MinInt {
			return 0, false
		}
		return int(v), true
	case uint:
		if uint64(v) > uint64(math.MaxInt) {
			return 0, false
		}
		return int(v), true
	case uint8:
		return int(v), true
	case uint16:
		return int(v), true
	case uint32:
		if uint64(v) > uint64(math.MaxInt) {
			return 0, false
		}
		return int(v), true
	case uint64:
		if v > uint64(math.MaxInt) {
			return 0, false
		}
		return int(v), true
	case float32:
		f := float64(v)
		if f != math.Trunc(f) || f > float64(math.MaxInt) || f < float64(math.MinInt) {
			return 0, false
		}
		return int(f), true
	case float64:
		if v != math.Trunc(v) || v > float64(math.MaxInt) || v < float64(math.MinInt) {
			return 0, false
		}
		return int(v), true
	case json.Number:
		parsed, err := v.Int64()
		if err != nil || v.String() != strconv.FormatInt(parsed, 10) || parsed > math.MaxInt || parsed < math.MinInt {
			return 0, false
		}
		return int(parsed), true
	case string:
		trimmed := strings.TrimSpace(v)
		parsed, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil || trimmed != strconv.FormatInt(parsed, 10) || parsed > math.MaxInt || parsed < math.MinInt {
			return 0, false
		}
		return int(parsed), true
	default:
		return 0, false
	}
}

func (d *FireFlyAnonymousDevice) closeBrowserExecutor() {
	if d == nil {
		return
	}
	d.browserCloseOnce.Do(func() {
		if d.browserExecutor != nil {
			d.browserExecutor.CloseIdleConnections()
		}
	})
}

func fireFlyAnonymousSessionExecutor(session *FireFlyAnonymousSession) fireFlyHTTPExecutor {
	if session == nil || session.Device == nil {
		return nil
	}
	return session.Device.browserExecutor
}

type fireFlyProxyRebinder interface {
	RebindProxy(proxyURL string) error
}

func rebindFireFlyAnonymousDeviceProxyURL(device *FireFlyAnonymousDevice, proxyURL string) error {
	if device == nil {
		return errors.New("firefly anonymous device is required")
	}
	proxyURL = normalizeFireFlyAnonymousProxyURL(proxyURL)
	if device.browserExecutor == nil {
		// Legacy device-only entries have no persistent browser transport. Their
		// subsequent IMS mint still receives the newly resolved fixed proxy.
		device.ProxyURL = proxyURL
		return nil
	}
	if rebinder, ok := device.browserExecutor.(fireFlyProxyRebinder); ok {
		if err := rebinder.RebindProxy(proxyURL); err != nil {
			return err
		}
		device.ProxyURL = proxyURL
		return nil
	}
	if normalizeFireFlyAnonymousProxyURL(device.ProxyURL) != proxyURL {
		return errors.New("firefly browser executor does not support proxy rebinding")
	}
	return nil
}

func rebindFireFlyAnonymousSessionProxyURL(session *FireFlyAnonymousSession, proxyURL string) error {
	if session == nil || session.Device == nil {
		return errors.New("firefly anonymous session device is required")
	}
	proxyURL = normalizeFireFlyAnonymousProxyURL(proxyURL)
	if session.Device.browserExecutor == nil && (normalizeFireFlyAnonymousProxyURL(session.ProxyURL) != proxyURL || normalizeFireFlyAnonymousProxyURL(session.Device.ProxyURL) != proxyURL) {
		return errors.New("firefly browser executor is required for session proxy rebinding")
	}
	if err := rebindFireFlyAnonymousDeviceProxyURL(session.Device, proxyURL); err != nil {
		return err
	}
	session.ProxyURL = proxyURL
	return nil
}

func bindFireFlyAnonymousDeviceProxyURL(device *FireFlyAnonymousDevice, proxyURL string) {
	if device != nil {
		device.ProxyURL = normalizeFireFlyAnonymousProxyURL(proxyURL)
	}
}

func setFireFlyAnonymousDeviceExpiry(device *FireFlyAnonymousDevice, now time.Time, ttl time.Duration) {
	if device == nil || ttl <= 0 {
		return
	}
	if device.MintedAt.IsZero() {
		device.MintedAt = now
	}
	expiresAt := device.MintedAt.Add(ttl)
	if device.ExpiresAt.IsZero() || expiresAt.Before(device.ExpiresAt) {
		device.ExpiresAt = expiresAt
	}
}

func setFireFlyAnonymousSessionDeviceExpiry(session *FireFlyAnonymousSession, now time.Time, ttl time.Duration) {
	if session == nil {
		return
	}
	setFireFlyAnonymousDeviceExpiry(session.Device, now, ttl)
}

func bindFireFlyAnonymousSessionProxyURL(session *FireFlyAnonymousSession, proxyURL string) {
	if session == nil {
		return
	}
	session.ProxyURL = normalizeFireFlyAnonymousProxyURL(proxyURL)
	bindFireFlyAnonymousDeviceProxyURL(session.Device, proxyURL)
}

func markFireFlyAnonymousDeviceLeaseAccount(device *FireFlyAnonymousDevice, accountID int64) {
	if device != nil {
		device.LastLeaseAccountID = accountID
	}
}

func markFireFlyAnonymousSessionLeaseAccount(session *FireFlyAnonymousSession, accountID int64) {
	if session == nil {
		return
	}
	session.LastLeaseAccountID = accountID
	markFireFlyAnonymousDeviceLeaseAccount(session.Device, accountID)
}

func newFireFlyAnonymousSession(device *FireFlyAnonymousDevice, token *FireFlyToken, proxyURL string) (*FireFlyAnonymousSession, error) {
	if device == nil {
		return nil, errors.New("firefly anonymous session device is required")
	}
	if token == nil || strings.TrimSpace(token.AccessToken) == "" {
		return nil, errors.New("firefly anonymous session token is required")
	}
	expiresAt := token.ExpiresAt
	if expiresAt.IsZero() && token.ExpiresIn > 0 {
		expiresAt = time.Now().Add(token.ExpiresIn)
	}
	if expiresAt.IsZero() {
		return nil, errors.New("firefly anonymous session token expiry is required")
	}
	proxyURL = normalizeFireFlyAnonymousProxyURL(proxyURL)
	device.ProxyURL = proxyURL
	if device.UsesRemaining <= 0 {
		device.UsesRemaining = fireFlyAnonymousSessionMaxUses
	}
	guestID := strings.TrimSpace(firstNonEmpty(token.GuestID, device.ForterID))
	return &FireFlyAnonymousSession{
		Device:       device,
		Token:        token,
		AccessToken:  strings.TrimSpace(token.AccessToken),
		GuestID:      guestID,
		MintedAt:     time.Now(),
		ExpiresAt:    expiresAt,
		ProxyURL:     proxyURL,
		CookieHeader: strings.TrimSpace(token.CookieHeader),
	}, nil
}

func fireFlyAnonymousSessionUsable(session *FireFlyAnonymousSession, now time.Time) bool {
	if session == nil || strings.TrimSpace(session.AccessToken) == "" {
		return false
	}
	if !fireFlyAnonymousDeviceUsableAt(session.Device, now) {
		return false
	}
	if session.ExpiresAt.IsZero() || !now.Add(fireFlyAnonymousTokenExpirySkew).Before(session.ExpiresAt) {
		return false
	}
	return true
}

func fireFlyAnonymousSessionAcquireCandidate(session *FireFlyAnonymousSession, now time.Time) bool {
	if fireFlyAnonymousSessionUsable(session, now) {
		return true
	}
	return session != nil &&
		!session.ExpiresAt.IsZero() &&
		fireFlyAnonymousDeviceUsableAt(session.Device, now) &&
		strings.TrimSpace(session.AccessToken) != "" &&
		strings.TrimSpace(session.CookieHeader) != ""
}

func fireFlyAnonymousDeviceUsableIgnoringTTL(device *FireFlyAnonymousDevice) bool {
	if device == nil || device.UsesRemaining <= 0 {
		return false
	}
	return strings.TrimSpace(device.FP) != "" && strings.TrimSpace(device.ARP) != "" && strings.TrimSpace(device.ForterID) != ""
}

func fireFlyAnonymousDeviceUsable(device *FireFlyAnonymousDevice, now time.Time, ttl time.Duration) bool {
	if !fireFlyAnonymousDeviceUsableIgnoringTTL(device) || device.MintedAt.IsZero() || ttl <= 0 {
		return false
	}
	if !device.ExpiresAt.IsZero() && !now.Before(device.ExpiresAt) {
		return false
	}
	return now.Before(device.MintedAt.Add(ttl))
}

func fireFlyAnonymousDeviceUsableAt(device *FireFlyAnonymousDevice, now time.Time) bool {
	if !fireFlyAnonymousDeviceUsableIgnoringTTL(device) {
		return false
	}
	if !device.ExpiresAt.IsZero() {
		return now.Before(device.ExpiresAt)
	}
	return !device.MintedAt.IsZero() && now.Sub(device.MintedAt) < fireFlyAnonymousDeviceTTL(nil)
}

func (p *FireFlyAnonymousPool) markProxyCooldownOnSessionMintError(proxyURL string, err error) {
	p.markProxyCooldownOnSessionMintErrorWithDuration(proxyURL, err, fireFlyAnonymousDefaultProxyCooldownDuration)
}

func (p *FireFlyAnonymousPool) markProxyCooldownOnSessionMintErrorWithDuration(proxyURL string, err error, cooldown time.Duration) {
	if p == nil || err == nil {
		return
	}
	var fireflyErr *FireFlyImageUpstreamError
	if !errors.As(err, &fireflyErr) || fireflyErr == nil || fireflyErr.StatusCode != http.StatusTooManyRequests {
		return
	}
	if cooldown <= 0 {
		cooldown = fireFlyAnonymousDefaultProxyCooldownDuration
	}
	p.MarkProxyCooldown(proxyURL, time.Now().Add(cooldown))
}

func fireFlyAnonymousDeviceShouldConsume(err error) bool {
	if err == nil {
		return true
	}
	var fireflyErr *FireFlyImageUpstreamError
	if errors.As(err, &fireflyErr) && fireflyErr != nil {
		return fireflyErr.Category == FireFlyErrorTasteExhausted
	}
	return false
}

func fireFlyAnonymousDeviceShouldDiscard(err error) bool {
	var fireflyErr *FireFlyImageUpstreamError
	if errors.As(err, &fireflyErr) && fireflyErr != nil {
		return fireflyErr.Category == FireFlyErrorInvalidUsage || fireflyErr.Category == FireFlyErrorUnauthorized
	}
	return false
}
