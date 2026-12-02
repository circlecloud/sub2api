package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	fireFlyAdobeCreditsURL        = "https://firefly.adobe.io/v1/credits/balance"
	fireFlyAdobeCreditsTimeout    = 10 * time.Second
	fireFlyAdobeUsageTimeout      = 20 * time.Second
	fireFlyAdobeUsageBatchTimeout = 25 * time.Second
	fireFlyAdobeCreditsTTL        = 3 * time.Minute
	fireFlyAdobeCreditsErrorTTL   = time.Minute
)

// FireFlyAdobeUsage is a safe projection, never an upstream response or identity.
type FireFlyAdobeUsage struct {
	Total          *int64                   `json:"total"`
	Used           *int64                   `json:"used"`
	Available      *int64                   `json:"available"`
	UsedPercent    *float64                 `json:"used_percent"`
	PlanCap        *string                  `json:"plan_cap"`
	CreditPools    []FireFlyAdobeCreditPool `json:"credit_pools"`
	AvailableUntil *time.Time               `json:"available_until"`
	ResetsAt       *time.Time               `json:"resets_at"`
	UpdatedAt      *time.Time               `json:"updated_at"`
	AttemptedAt    *time.Time               `json:"attempted_at"`
	Stale          bool                     `json:"stale"`
	ErrorCode      string                   `json:"error_code,omitempty"`
	Error          string                   `json:"error,omitempty"`
	NeedsReauth    bool                     `json:"needs_reauth"`
}

type FireFlyAdobeCreditPool struct {
	Name      string `json:"name"`
	Total     *int64 `json:"total"`
	Used      *int64 `json:"used"`
	Available *int64 `json:"available"`
}

type fireFlyAdobeCreditsEntry struct {
	version string
	usage   *FireFlyAdobeUsage
}

type FireFlyAdobeCreditsService struct {
	auth    *FireFlyAdobeAuthService
	client  *FireFlyImageClient
	mu      sync.Mutex
	cache   map[int64]fireFlyAdobeCreditsEntry
	epoch   map[int64]uint64
	flights singleflight.Group
	now     func() time.Time
	fetch   func(context.Context, *Account, *FireFlyAdobeIdentity) (*FireFlyAdobeUsage, error)
}

func NewFireFlyAdobeCreditsService(auth *FireFlyAdobeAuthService, upstream HTTPUpstream, resolver *ProxyResolver) *FireFlyAdobeCreditsService {
	s := &FireFlyAdobeCreditsService{auth: auth, client: NewFireFlyImageClient(upstream, resolver), cache: make(map[int64]fireFlyAdobeCreditsEntry), epoch: make(map[int64]uint64), now: time.Now}
	s.fetch = s.fetchBalance
	if auth != nil {
		auth.invalidate = s.InvalidateAccount
	}
	return s
}

func fireFlyAdobeUsageVersion(a *Account) string {
	if a == nil {
		return ""
	}
	// Token renewals alone do not change the identity version. Proxy configuration does.
	data, _ := json.Marshal([]any{a.ID, a.Platform, a.Type, a.GetCredential("auth_mode"), a.GetCredential("cookie_header"), a.GetCredential("adobe_user_id"), a.ProxyID, a.Proxy})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func cloneFireFlyAdobeUsage(in *FireFlyAdobeUsage) *FireFlyAdobeUsage {
	if in == nil {
		return &FireFlyAdobeUsage{Stale: true, CreditPools: []FireFlyAdobeCreditPool{}}
	}
	data, _ := json.Marshal(in)
	var out FireFlyAdobeUsage
	_ = json.Unmarshal(data, &out)
	return &out
}

func (s *FireFlyAdobeCreditsService) InvalidateAccount(id int64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.cache, id)
	s.epoch[id]++
}

func (s *FireFlyAdobeCreditsService) MarkStale(id int64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.epoch[id]++
	entry, ok := s.cache[id]
	if ok {
		entry.usage = cloneFireFlyAdobeUsage(entry.usage)
		entry.usage.Stale = true
		s.cache[id] = entry
	}
}

func (s *FireFlyAdobeCreditsService) snapshot(a *Account) *FireFlyAdobeUsage {
	if s == nil {
		return cloneFireFlyAdobeUsage(nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.cache[a.ID]
	if !ok || entry.version != fireFlyAdobeUsageVersion(a) {
		delete(s.cache, a.ID)
		return cloneFireFlyAdobeUsage(nil)
	}
	out := cloneFireFlyAdobeUsage(entry.usage)
	if out.UpdatedAt == nil || s.now().Sub(*out.UpdatedAt) >= fireFlyAdobeCreditsTTL {
		out.Stale = true
	}
	return out
}

func (s *FireFlyAdobeCreditsService) Get(ctx context.Context, a *Account, active, force bool) *UsageInfo {
	source := "passive"
	if active {
		source = "active"
	}
	wrap := func(u *FireFlyAdobeUsage) *UsageInfo {
		return &UsageInfo{Source: source, UpdatedAt: u.UpdatedAt, FireFlyAdobe: u, Error: u.Error, ErrorCode: u.ErrorCode, NeedsReauth: u.NeedsReauth}
	}
	old := s.snapshot(a)
	if !active || s == nil {
		return wrap(old)
	}
	reusable := func(u *FireFlyAdobeUsage) bool {
		if force {
			return false
		}
		if u.ErrorCode != "" && u.AttemptedAt != nil && s.now().Sub(*u.AttemptedAt) < fireFlyAdobeCreditsErrorTTL {
			return true
		}
		return !u.Stale && u.UpdatedAt != nil && s.now().Sub(*u.UpdatedAt) < fireFlyAdobeCreditsTTL
	}
	if reusable(old) {
		return wrap(old)
	}
	version := fireFlyAdobeUsageVersion(a)
	flight := s.flights.DoChan(fmt.Sprintf("%d:%s", a.ID, version), func() (any, error) {
		if cached := s.snapshot(a); reusable(cached) {
			return cached, nil
		}
		s.mu.Lock()
		epoch := s.epoch[a.ID]
		s.mu.Unlock()
		shared, cancel := context.WithTimeout(context.WithoutCancel(ctx), fireFlyAdobeUsageTimeout)
		defer cancel()
		current, err := s.auth.accounts.GetByID(shared, a.ID)
		if err != nil || !current.IsFireFlyAdobe() || fireFlyAdobeUsageVersion(current) != version {
			return nil, ErrFireFlyAdobeConflict
		}
		identity, err := s.auth.EnsureIdentity(shared, a.ID, false)
		if err == nil {
			// Refresh can rotate the Cookie; bind the fetch to the resulting persisted identity.
			current, err = s.auth.accounts.GetByID(shared, a.ID)
			if err == nil && (!current.IsFireFlyAdobe() || current.GetCredential("adobe_user_id") != identity.UserID) {
				err = ErrFireFlyAdobeConflict
			}
		}
		var result *FireFlyAdobeUsage
		if err == nil {
			result, err = s.fetch(shared, current, identity)
			if isFireFlyAdobeAuthenticationError(err) {
				fresh, refreshErr := s.auth.EnsureIdentity(shared, a.ID, true)
				if refreshErr != nil {
					err = refreshErr
				} else if fresh.UserID != identity.UserID {
					err = ErrFireFlyAdobeConflict
				} else {
					current, err = s.auth.accounts.GetByID(shared, a.ID)
					if err == nil {
						result, err = s.fetch(shared, current, fresh)
					}
				}
			}
		}
		if errors.Is(err, ErrFireFlyAdobeConflict) {
			return nil, ErrFireFlyAdobeConflict
		}
		now := s.now().UTC()
		if err != nil {
			result = s.snapshot(currentOrFallback(current, a))
			result.Stale = true
			result.ErrorCode, result.Error = "FIREFLY_ADOBE_USAGE_UNAVAILABLE", "Adobe credits temporarily unavailable"
			if errors.Is(err, ErrFireFlyAdobeReauth) {
				result.NeedsReauth = true
				result.ErrorCode = "FIREFLY_ADOBE_REAUTH_REQUIRED"
				result.Error = "Adobe login must be renewed"
			}
		} else {
			result.UpdatedAt = &now
			result.Stale = false
		}
		result.AttemptedAt = &now
		// Verification must survive the shared upstream deadline, but remains bounded.
		verify, cancelVerify := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancelVerify()
		latest, checkErr := s.auth.accounts.GetByID(verify, a.ID)
		if checkErr != nil || !latest.IsFireFlyAdobe() || fireFlyAdobeUsageVersion(latest) != fireFlyAdobeUsageVersion(currentOrFallback(current, a)) {
			return nil, ErrFireFlyAdobeConflict
		}
		s.mu.Lock()
		if s.epoch[a.ID] != epoch {
			s.mu.Unlock()
			return nil, ErrFireFlyAdobeConflict
		}
		s.cache[a.ID] = fireFlyAdobeCreditsEntry{version: fireFlyAdobeUsageVersion(latest), usage: cloneFireFlyAdobeUsage(result)}
		s.mu.Unlock()
		return result, nil
	})
	select {
	case <-ctx.Done():
		old.Stale = true
		old.ErrorCode = "FIREFLY_ADOBE_USAGE_TIMEOUT"
		old.Error = "Adobe credits query timed out"
		return wrap(old)
	case result := <-flight:
		if result.Err == nil {
			return wrap(cloneFireFlyAdobeUsage(result.Val.(*FireFlyAdobeUsage)))
		}
		// Identity changes must not return a previous user's credits.
		empty := cloneFireFlyAdobeUsage(nil)
		empty.ErrorCode = "FIREFLY_ADOBE_USAGE_UNAVAILABLE"
		empty.Error = "Adobe credits temporarily unavailable"
		return wrap(empty)
	}
}

func currentOrFallback(current, fallback *Account) *Account {
	if current != nil {
		return current
	}
	return fallback
}

func (s *FireFlyAdobeCreditsService) fetchBalance(ctx context.Context, a *Account, identity *FireFlyAdobeIdentity) (*FireFlyAdobeUsage, error) {
	ctx, cancel := context.WithTimeout(ctx, fireFlyAdobeCreditsTimeout)
	defer cancel()
	proxyURL, err := fireFlyResolveAccountProxyURL(ctx, s.client.proxyResolver, a, fireFlyAdobeCreditsURL)
	if err != nil {
		return nil, ErrFireFlyAdobeConfiguration
	}
	executor, err := snapshotFireFlyRuntimeHooks().browserExecutorFactory(proxyURL, nil, fireFlyOutboundValidator(s.client.httpUpstream))
	if err != nil {
		return nil, ErrFireFlyAdobeTemporary
	}
	defer executor.CloseIdleConnections()
	if browser, ok := executor.(*fireFlyBrowserExecutor); ok {
		browser.cookieFree = true
	}
	ctx = withFireFlyHTTPExecutor(withFireFlyFixedProxyURL(ctx, proxyURL), executor)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fireFlyAdobeCreditsURL, nil)
	if err != nil {
		return nil, ErrFireFlyAdobeContract
	}
	setFireFlyCommonHeaders(req.Header, nil)
	req.Header.Set("Authorization", "Bearer "+identity.AccessToken)
	req.Header.Set("X-Api-Key", "SunbreakWebUI1")
	id := strings.TrimSpace(identity.UserID)
	if len(id) == 24 {
		if _, err := hex.DecodeString(id); err == nil {
			id = strings.ToUpper(id) + "@AdobeID"
		}
	}
	req.Header.Set("X-Account-Id", id)
	req.Header.Set("Accept", "application/json")
	limit := int64(1 << 20)
	body, err := s.client.doJSON(req, a, &limit)
	if err != nil {
		return nil, err
	}
	return parseFireFlyAdobeCredits(body)
}

func parseFireFlyAdobeCredits(body []byte) (*FireFlyAdobeUsage, error) {
	type quota struct {
		Total     *int64 `json:"total"`
		Used      *int64 `json:"used"`
		Available *int64 `json:"available"`
	}
	var payload struct {
		Total *struct {
			Quota          quota           `json:"quota"`
			PlanCap        json.RawMessage `json:"planCap"`
			AvailableUntil json.RawMessage `json:"availableUntil"`
		} `json:"total"`
		Credits map[string]struct {
			Quota quota `json:"quota"`
		} `json:"credits"`
	}
	if json.Unmarshal(body, &payload) != nil || payload.Total == nil {
		return nil, ErrFireFlyAdobeContract
	}
	valid := func(q quota) bool {
		for _, value := range []*int64{q.Total, q.Used, q.Available} {
			if value != nil && (*value < 0 || *value > 9007199254740991) {
				return false
			}
		}
		return true
	}
	if !valid(payload.Total.Quota) {
		return nil, ErrFireFlyAdobeContract
	}
	out := &FireFlyAdobeUsage{Total: payload.Total.Quota.Total, Used: payload.Total.Quota.Used, Available: payload.Total.Quota.Available, CreditPools: []FireFlyAdobeCreditPool{}}
	var label string
	if json.Unmarshal(payload.Total.PlanCap, &label) == nil && label != "" {
		out.PlanCap = &label
	}
	if out.Total != nil && *out.Total > 0 && out.Used != nil {
		percent := float64(*out.Used) / float64(*out.Total) * 100
		out.UsedPercent = &percent
	}
	// Only proven RFC3339 timestamps are projected; no guessed units or reset dates.
	var date string
	if json.Unmarshal(payload.Total.AvailableUntil, &date) == nil {
		if value, err := time.Parse(time.RFC3339, date); err == nil {
			value = value.UTC()
			out.AvailableUntil = &value
		}
	}
	keys := make([]string, 0, len(payload.Credits))
	for key := range payload.Credits {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		q := payload.Credits[key].Quota
		if !valid(q) {
			return nil, ErrFireFlyAdobeContract
		}
		out.CreditPools = append(out.CreditPools, FireFlyAdobeCreditPool{Name: key, Total: q.Total, Used: q.Used, Available: q.Available})
	}
	return out, nil
}
