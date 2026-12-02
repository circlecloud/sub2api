package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"

	"github.com/tidwall/gjson"
)

const (
	fireFlyReadLimit                             = 8 << 20
	fireFlyImageLimit                            = 64 << 20
	fireFlyPollPending                           = "pending"
	fireFlyDownloadArtifactMaxRounds             = 5
	fireFlyDownloadArtifactMaxRedirects          = 5
	fireFlySubmitMaxAttempts                     = 1
	fireFlyPollRequestMaxAttempts                = 2
	fireFlySubmitTimeout                         = 2 * time.Minute
	fireFlyBrowserSessionTimeout                 = fireFlySubmitTimeout + 30*time.Second
	fireFlyPollRequestTimeout                    = 30 * time.Second
	fireFlyDownloadArtifactResponseHeaderTimeout = 30 * time.Second
	fireFlyAssignedProxyQueryTimeout             = 30 * time.Second
	fireFlyDefaultTokenTTL                       = 30 * time.Minute
	fireFlyBKSShardSuffixLength                  = 7
	fireFlyBrowserFullVersionFallback            = "151.0.0.0"
	fireFlyBrowserMajorVersionFallback           = "151"
)

var (
	fireFlyFeatureAuthProfilePayload    = []byte(`{"features":[{"featureId":"firefly_3p:external:gpt_image_2","occurrences":1,"params":{"quality":"medium"}}]}`)
	fireFlyBrowserVersionPattern        = regexp.MustCompile(`\b(?:Chrome|Chromium)/([0-9]+(?:\.[0-9]+)*)`)
	fireFlyErrorURLPattern              = regexp.MustCompile(`(?i)(?:https?|socks5h?|ftp)://[^\s"'<>]+`)
	fireFlyErrorIPv4SocketPattern       = regexp.MustCompile(`\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}:[0-9]+\b`)
	fireFlyErrorIPv6SocketPattern       = regexp.MustCompile(`\[[0-9a-fA-F:.%]+\]:[0-9]+`)
	fireFlyErrorBareIPv4Pattern         = regexp.MustCompile(`\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b`)
	fireFlyErrorBareIPv6Pattern         = regexp.MustCompile(`(?i)(?:\[[0-9a-f:.%]+\]|\b[0-9a-f]{0,4}(?::[0-9a-f]{0,4}){2,7}\b)`)
	fireFlyErrorNetOpSocketPattern      = regexp.MustCompile(`(?i)\b(read|write|dial)\s+tcp\s+(?:\[[0-9a-fA-F:.%]+\]|[0-9.]+):[0-9]+->(?:\[[0-9a-fA-F:.%]+\]|[0-9.]+):[0-9]+:\s*`)
	fireFlyErrorTCPArrowPattern         = regexp.MustCompile(`(?i)\btcp\s+(?:\[[0-9a-fA-F:.%]+\]|[0-9.]+):[0-9]+->(?:\[[0-9a-fA-F:.%]+\]|[0-9.]+):[0-9]+`)
	fireFlyErrorQuotedPathPattern       = regexp.MustCompile(`["']/[A-Za-z0-9._~!$&()*+,;=:@%/-]+(?:\?[^"'\s]*)?["']`)
	fireFlyErrorAbsolutePathPattern     = regexp.MustCompile(`(^|\s)/[A-Za-z0-9._~!$&()*+,;=:@%/-]+`)
	fireFlyErrorWindowsPathPattern      = regexp.MustCompile(`(?i)\b[A-Z]:\\(?:[^\\\s]+\\)*[^\s:]+`)
	fireFlyErrorProxyEndpointPattern    = regexp.MustCompile(`(?i)(\bproxy(?:connect)?(?:\s+tcp)?\s*:?\s*)(?:[^\s@]+@)?(?:\[[0-9a-fA-F:.%]+\]|[A-Za-z0-9.-]+):[0-9]+`)
	fireFlyErrorHostSocketPattern       = regexp.MustCompile(`\b(?:localhost|(?:[A-Za-z0-9-]+\.)+[A-Za-z0-9-]+):[0-9]+\b`)
	fireFlyErrorBearerPattern           = regexp.MustCompile(`(?i)\bBearer\s+[^\s,;]+`)
	fireFlyErrorSecretAssignmentPattern = regexp.MustCompile(`(?i)("?(?:authorization|access[_ -]?token|refresh[_ -]?token|token|password|passwd|api[_ -]?key|apikey|cookie|set[-_ ]cookie|(?:x[-_ ])?arp(?:[-_ ]session[-_ ]id)?|fp|fingerprint(?:[-_ ]request[-_ ]id)?|forter(?:id|[-_ ]id|[-_ ]token)?)"?\s*[:=]\s*)(?:Bearer\s+)?(?:"[^"]*"|'[^']*'|[^\s,;}]+)`)
	fireFlyErrorUserInfoPattern         = regexp.MustCompile(`\b[^\s/@:]+:[^\s/@]+@(?:(?:[A-Za-z0-9-]+\.)+[A-Za-z0-9-]+|localhost|(?:[0-9]{1,3}\.){3}[0-9]{1,3}|\[[0-9a-fA-F:.%]+\])(?::[0-9]+)?`)
)

type fireFlyBrowserVersion struct {
	Full  string
	Major string
}

type fireFlyFixedProxyURLContextKey struct{}
type fireFlyIgnoreFixedProxyURLContextKey struct{}
type fireFlyRetryProgressCallbackContextKey struct{}
type fireFlyRetryProgressCallback func(err error, retry, total int) error
type fireFlyProxyUpdateCallbackContextKey struct{}
type fireFlyProxyUpdateCallback func(proxyURL string) error

type fireFlyDownloadArtifactResponseHeaderTimeoutContextKey struct{}

func withFireFlyIgnoreFixedProxyURL(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, fireFlyIgnoreFixedProxyURLContextKey{}, true)
}

func fireFlyIgnoreFixedProxyURL(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	ignored, _ := ctx.Value(fireFlyIgnoreFixedProxyURLContextKey{}).(bool)
	return ignored
}

func withFireFlyRetryProgressCallback(ctx context.Context, callback fireFlyRetryProgressCallback) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if callback == nil {
		return ctx
	}
	return context.WithValue(ctx, fireFlyRetryProgressCallbackContextKey{}, callback)
}

func fireFlyRetryProgressCallbackFromContext(ctx context.Context) fireFlyRetryProgressCallback {
	if ctx == nil {
		return nil
	}
	callback, _ := ctx.Value(fireFlyRetryProgressCallbackContextKey{}).(fireFlyRetryProgressCallback)
	return callback
}

func withFireFlyProxyUpdateCallback(ctx context.Context, callback fireFlyProxyUpdateCallback) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if callback == nil {
		return ctx
	}
	return context.WithValue(ctx, fireFlyProxyUpdateCallbackContextKey{}, callback)
}

func fireFlyProxyUpdateCallbackFromContext(ctx context.Context) fireFlyProxyUpdateCallback {
	if ctx == nil {
		return nil
	}
	callback, _ := ctx.Value(fireFlyProxyUpdateCallbackContextKey{}).(fireFlyProxyUpdateCallback)
	return callback
}

func withFireFlyFixedProxyURL(ctx context.Context, proxyURL string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, fireFlyFixedProxyURLContextKey{}, strings.TrimSpace(proxyURL))
}

func fireFlyFixedProxyURL(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	proxyURL, ok := ctx.Value(fireFlyFixedProxyURLContextKey{}).(string)
	return strings.TrimSpace(proxyURL), ok
}

func withFireFlyDownloadArtifactResponseHeaderTimeout(ctx context.Context, timeout time.Duration) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		return ctx
	}
	return context.WithValue(ctx, fireFlyDownloadArtifactResponseHeaderTimeoutContextKey{}, timeout)
}

func fireFlyDownloadArtifactResponseHeaderTimeoutForContext(ctx context.Context) time.Duration {
	if ctx != nil {
		if timeout, ok := ctx.Value(fireFlyDownloadArtifactResponseHeaderTimeoutContextKey{}).(time.Duration); ok && timeout > 0 {
			return timeout
		}
	}
	return fireFlyDownloadArtifactResponseHeaderTimeout
}

type FireFlyImageClient struct {
	httpUpstream  HTTPUpstream
	proxyResolver *ProxyResolver
}

type FireFlyRequestMeta struct {
	ProxyURL           string
	OverrideStatusLink string
}

type fireFlyFeatureAuthQuotaResult struct {
	Valid            bool
	ProvisionedQuota float64
	ConsumedQuota    float64
	RemainingQuota   float64
	CanGenerate      bool
	ResourceType     string
}

func NewFireFlyImageClient(httpUpstream HTTPUpstream, proxyResolvers ...*ProxyResolver) *FireFlyImageClient {
	var proxyResolver *ProxyResolver
	if len(proxyResolvers) > 0 {
		proxyResolver = proxyResolvers[0]
	}
	return &FireFlyImageClient{httpUpstream: httpUpstream, proxyResolver: proxyResolver}
}

func (c *FireFlyImageClient) WithProxyResolver(resolver *ProxyResolver) *FireFlyImageClient {
	if c == nil {
		return nil
	}
	clone := *c
	clone.proxyResolver = resolver
	return &clone
}

func fireFlyAnonymousWarmPoolOptions(settings *FireFlySettings) FireFlyAnonymousWarmPoolOptions {
	resolved := resolveFireFlyClientSettings(settings)
	if normalizeFireFlySessionPoolMode(resolved.SessionPoolMode) != FireFlySessionPoolModeGlobalProxy || !resolved.SessionWarmPoolEnabled {
		return FireFlyAnonymousWarmPoolOptions{PoolMode: FireFlySessionPoolModeAccount}
	}
	return FireFlyAnonymousWarmPoolOptions{
		PoolMode:        resolved.SessionPoolMode,
		Enabled:         true,
		TargetReady:     resolved.SessionWarmPoolTargetReady,
		LowWatermark:    resolved.SessionWarmPoolLowWatermark,
		PerProxyTarget:  resolved.SessionWarmPoolPerProxyTarget,
		RefillBatchSize: resolved.SessionWarmPoolRefillBatchSize,
		DeviceTTL:       fireFlyAnonymousDeviceTTL(resolved),
		ProxyCooldown:   time.Duration(resolved.SessionWarmPoolProxyCooldownSeconds) * time.Second,
	}
}

func (c *FireFlyImageClient) anonymousSessionMinter(account *Account, settings *FireFlySettings) FireFlyAnonymousSessionMinter {
	if c == nil {
		return nil
	}
	resolved := resolveFireFlyClientSettings(settings)
	sessionClient := NewFireFlyAnonymousSessionClient(c.httpUpstream).WithUpstreamContext(account, c.proxyResolver)
	return func(ctx context.Context, device *FireFlyAnonymousDevice, usesRemaining int, proxyURL string) (*FireFlyAnonymousSession, error) {
		if device == nil {
			return sessionClient.MintSession(ctx, usesRemaining, proxyURL, resolved)
		}
		token, err := sessionClient.mintToken(ctx, device.browserExecutor, http.DefaultClient, device.FP, resolved)
		if err != nil {
			return nil, err
		}
		return newFireFlyAnonymousSession(device, token, proxyURL)
	}
}

func (c *FireFlyImageClient) refillAnonymousSessionsAsync(ctx context.Context, pool *FireFlyAnonymousPool, account *Account, settings *FireFlySettings, currentProxyURL string) {
	if c == nil || pool == nil || account == nil || account.IsFireFlyAdobe() {
		return
	}
	options := fireFlyAnonymousWarmPoolOptions(settings)
	if !options.Enabled {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	currentProxyURL = strings.TrimSpace(currentProxyURL)
	accountCopy := *account
	if account.Proxy != nil {
		proxyCopy := *account.Proxy
		accountCopy.Proxy = &proxyCopy
	}
	minter := c.anonymousSessionMinter(&accountCopy, settings)
	_, assignedPool := accountCopy.EffectiveProxyPoolConfig()
	if !assignedPool || c.proxyResolver == nil {
		pool.MaybeRefillSessionsAsync(withFireFlyFixedProxyURL(ctx, currentProxyURL), currentProxyURL, options, minter)
		return
	}

	queryCtx := context.WithoutCancel(ctx)
	go func() {
		queryCtx, cancel := context.WithTimeout(queryCtx, fireFlyAssignedProxyQueryTimeout)
		defer cancel()
		proxyURLs, err := c.proxyResolver.AccountAssignedProxyURLs(queryCtx, &accountCopy)
		if err != nil {
			proxyURLs = []string{currentProxyURL}
		}
		pool.MaybeRefillAssignedSessionsAsync(withFireFlyFixedProxyURL(queryCtx, currentProxyURL), proxyURLs, currentProxyURL, options, minter)
	}()
}

func (c *FireFlyImageClient) AcquireSession(ctx context.Context, pool *FireFlyAnonymousPool, account *Account, settings *FireFlySettings, proxyURL string) (*FireFlyAnonymousSession, error) {
	return c.acquireSession(ctx, pool, account, settings, proxyURL, false, nil)
}

func (c *FireFlyImageClient) AcquireFreshSession(ctx context.Context, pool *FireFlyAnonymousPool, account *Account, settings *FireFlySettings, proxyURL string) (*FireFlyAnonymousSession, error) {
	return c.acquireSession(ctx, pool, account, settings, proxyURL, true, nil)
}

func (c *FireFlyImageClient) AcquireFreshSessionWithDevice(ctx context.Context, pool *FireFlyAnonymousPool, account *Account, settings *FireFlySettings, proxyURL string, device *FireFlyAnonymousDevice) (*FireFlyAnonymousSession, error) {
	return c.acquireSession(ctx, pool, account, settings, proxyURL, true, device)
}

func (c *FireFlyImageClient) acquireSession(ctx context.Context, pool *FireFlyAnonymousPool, account *Account, settings *FireFlySettings, proxyURL string, forceFresh bool, freshDevice *FireFlyAnonymousDevice) (*FireFlyAnonymousSession, error) {
	// Adobe identities must be acquired through FireFlyAdobeAuthService, never minted anonymously.
	if account.IsFireFlyAdobe() {
		return nil, ErrFireFlyAdobeConfiguration
	}
	if c == nil {
		return nil, fmt.Errorf("firefly image client is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, fireFlyBFPTimeout)
		defer cancel()
	}
	ctx = WithHTTPUpstreamResponseHeaderTimeout(ctx, fireFlyBFPTimeout)
	if pool == nil {
		pool = NewFireFlyAnonymousPool()
	}
	resolved := resolveFireFlyClientSettings(settings)
	poolMode := normalizeFireFlySessionPoolMode(resolved.SessionPoolMode)
	sessionMinter := c.anonymousSessionMinter(account, resolved)
	refillDuringAcquire := fireFlyImageRequestRetryStateFromContext(ctx) == nil
	var refillOnce sync.Once
	refillWarmPool := func(ctx context.Context, proxyURL string) {
		if !refillDuringAcquire {
			return
		}
		refillOnce.Do(func() {
			c.refillAnonymousSessionsAsync(ctx, pool, account, resolved, proxyURL)
		})
	}
	mint := func(ctx context.Context, proxyURL string) (*FireFlyAnonymousSession, error) {
		if !forceFresh {
			refillWarmPool(ctx, proxyURL)
		}
		var session *FireFlyAnonymousSession
		var err error
		if forceFresh {
			if freshDevice != nil {
				usesRemaining := freshDevice.UsesRemaining
				if usesRemaining < 1 {
					usesRemaining = fireFlyAnonymousSessionMaxUses
				}
				sessionClient := NewFireFlyAnonymousSessionClient(c.httpUpstream).WithUpstreamContext(account, c.proxyResolver)
				session, err = sessionClient.MintSessionWithDeviceIdentity(ctx, freshDevice, usesRemaining, proxyURL, resolved)
			} else {
				session, err = sessionMinter(ctx, nil, fireFlyAnonymousSessionMaxUses, proxyURL)
			}
		} else {
			session, err = pool.AcquireSessionWithOptions(ctx, account, resolved, proxyURL, poolMode, sessionMinter)
		}
		if err != nil && isFireFlyImageTransientDeviceAcquireError(err) {
			return nil, fireFlyBFPProxyPoolNetworkError{err: err}
		}
		var fireflyErr *FireFlyImageUpstreamError
		if err != nil && errors.As(err, &fireflyErr) && fireflyErr != nil && fireflyErr.StatusCode == http.StatusTooManyRequests {
			return nil, fireFlySessionProxyPoolStatusError{err: err, statusCode: fireflyErr.StatusCode}
		}
		if err != nil {
			return nil, err
		}
		if session != nil && session.CacheHit {
			validateResult, probeErr := c.validateFireFlyCachedSession(ctx, account, session, proxyURL, resolved)
			if probeErr != nil {
				if !isFireFlyProbeTokenInvalidError(probeErr) {
					pool.ReleaseSessionWithOptions(fireFlyAnonymousAccountID(account), session, probeErr, poolMode)
					return nil, probeErr
				}
				refreshed := false
				if strings.TrimSpace(session.CookieHeader) != "" {
					refreshErr := c.refreshFireFlyCachedSession(ctx, account, session, proxyURL, resolved)
					if refreshErr != nil {
						probeErr = fmt.Errorf("firefly cached session is invalid: %w", refreshErr)
						session.ExpiresAt = time.Time{}
						pool.ReleaseSessionWithOptions(fireFlyAnonymousAccountID(account), session, probeErr, poolMode)
						if !isFireFlyProbeTokenInvalidError(refreshErr) || forceFresh {
							return nil, probeErr
						}
					} else {
						refreshed = true
						validateResult = fireFlySessionValidateResult{Valid: true}
					}
				} else {
					session.ExpiresAt = time.Time{}
					pool.ReleaseSessionWithOptions(fireFlyAnonymousAccountID(account), session, probeErr, poolMode)
					if forceFresh {
						return nil, probeErr
					}
				}
				if !refreshed {
					fresh, freshErr := sessionMinter(ctx, nil, fireFlyAnonymousSessionMaxUses, proxyURL)
					if freshErr != nil {
						return nil, freshErr
					}
					return fresh, nil
				}
			}
			if validateResult.RefreshableExpired || !validateResult.Valid {
				if strings.TrimSpace(session.CookieHeader) != "" {
					refreshErr := c.refreshFireFlyCachedSession(ctx, account, session, proxyURL, resolved)
					if refreshErr != nil {
						probeErr := fmt.Errorf("firefly cached session is invalid: %w", refreshErr)
						session.ExpiresAt = time.Time{}
						pool.ReleaseSessionWithOptions(fireFlyAnonymousAccountID(account), session, probeErr, poolMode)
						if isFireFlyProbeTokenInvalidError(refreshErr) && !forceFresh {
							fresh, freshErr := sessionMinter(ctx, nil, fireFlyAnonymousSessionMaxUses, proxyURL)
							if freshErr != nil {
								return nil, freshErr
							}
							return fresh, nil
						}
						return nil, probeErr
					}
				} else {
					probeErr := fmt.Errorf("firefly cached session is invalid")
					session.ExpiresAt = time.Time{}
					pool.ReleaseSessionWithOptions(fireFlyAnonymousAccountID(account), session, probeErr, poolMode)
					if !forceFresh {
						fresh, freshErr := sessionMinter(ctx, nil, fireFlyAnonymousSessionMaxUses, proxyURL)
						if freshErr != nil {
							return nil, freshErr
						}
						return fresh, nil
					}
					return nil, probeErr
				}
			}
		}
		if !forceFresh && session != nil {
			refillWarmPool(ctx, proxyURL)
		}
		return session, nil
	}
	if fixedProxyURL, proxyFixed := fireFlyFixedProxyURL(ctx); proxyFixed {
		return mint(ctx, fixedProxyURL)
	}
	if c.proxyResolver != nil && account != nil && account.Proxy != nil && account.Proxy.IsPool() {
		var session *FireFlyAnonymousSession
		err := c.proxyResolver.RunWithProxyPoolFailover(ctx, ProxyPoolFailoverInput{Account: account, TargetURL: resolved.IMSTokenURL, Do: func(attemptCtx context.Context) error {
			attemptProxyURL, err := fireFlyResolveAccountProxyURL(attemptCtx, c.proxyResolver, account, resolved.IMSTokenURL)
			if err != nil {
				return fmt.Errorf("resolve firefly proxy: %w", err)
			}
			attemptCtx = withFireFlyFixedProxyURL(attemptCtx, attemptProxyURL)
			attemptSession, err := mint(attemptCtx, attemptProxyURL)
			if err != nil {

				return err
			}
			session = attemptSession
			return nil
		}})
		if err != nil {
			return nil, err
		}
		return session, nil
	}
	return mint(withFireFlyFixedProxyURL(ctx, proxyURL), proxyURL)
}

func (c *FireFlyImageClient) UploadImage(ctx context.Context, account *Account, token, arp string, data []byte, contentType string, settings *FireFlySettings) (*FireFlyUploadImageResponse, error) {
	if err := c.validate(ctx, account); err != nil {
		return nil, err
	}
	resolved := resolveFireFlyClientSettings(settings)
	endpointURL, err := ResolveFireFlyEndpointURL(resolved.BaseURL, resolved.UploadImagePath)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	setFireFlyCommonHeaders(req.Header, resolved)
	req.Header.Set("Content-Type", normalizeFireFlyReferenceImageMIME(contentType, data))
	setFireFlyImageIdentityHeaders(req.Header, account, token, arp, resolved)
	body, err := c.doJSON(req, account, nil)
	if err != nil {
		return nil, err
	}
	var out FireFlyUploadImageResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("parse firefly upload response: %w", err)
	}
	out.Raw = append(out.Raw[:0], body...)
	if out.ID == "" {
		out.ID = out.BlobID
	}
	if out.ID == "" && len(out.Images) > 0 {
		out.ID = strings.TrimSpace(out.Images[0].ID)
	}
	return &out, nil
}

func (c *FireFlyImageClient) Submit(ctx context.Context, account *Account, token, guestID, arp string, reqPayload *FireFlyGenerateRequest, settings *FireFlySettings) (*FireFlySubmitResponse, error) {
	out, _, err := c.SubmitWithMeta(ctx, account, token, guestID, arp, reqPayload, settings)
	return out, err
}

func (c *FireFlyImageClient) SubmitWithMeta(ctx context.Context, account *Account, token, guestID, arp string, reqPayload *FireFlyGenerateRequest, settings *FireFlySettings) (*FireFlySubmitResponse, FireFlyRequestMeta, error) {
	if err := c.validate(ctx, account); err != nil {
		return nil, FireFlyRequestMeta{}, err
	}
	if reqPayload == nil {
		return nil, FireFlyRequestMeta{}, fmt.Errorf("firefly generate request is required")
	}
	resolved := resolveFireFlyClientSettings(settings)
	endpointURL, err := ResolveFireFlyEndpointURL(resolved.BaseURL, resolved.GeneratePath)
	if err != nil {
		return nil, FireFlyRequestMeta{}, err
	}
	payload := *reqPayload
	if account.IsFireFlyAdobe() {
		if payload.N > 1 {
			return nil, FireFlyRequestMeta{}, fmt.Errorf("Adobe login supports one image per request")
		}
		if payload.GenerationMetadata == nil {
			payload.GenerationMetadata = &FireFlyGenerationMetadata{Module: "text2image", Submodule: "ff-image-generate"}
		}
	}
	if payload.N <= 0 {
		payload.N = 1
	}
	if payload.Size.Width <= 0 || payload.Size.Height <= 0 {
		payload.Size = FireFlyGenerateSize{Width: 1024, Height: 1024}
	}
	if len(payload.Seeds) == 0 {
		payload.Seeds = fireFlyGenerateSeeds(payload.N)
	}
	if payload.ModelSpecificPayload == nil {
		payload.ModelSpecificPayload = map[string]any{}
	}
	if payload.GenerationMetadata == nil {
		payload.GenerationMetadata = &FireFlyGenerationMetadata{Module: "text2image", Submodule: "ff-image-editor"}
	}
	if strings.TrimSpace(payload.ModelID) == "" {
		payload.ModelID = strings.TrimSpace(resolved.DefaultModelID)
	}
	if strings.TrimSpace(payload.ModelVersion) == "" && strings.TrimSpace(resolved.DefaultModelVersion) != "" {
		payload.ModelVersion = strings.TrimSpace(resolved.DefaultModelVersion)
	}
	if payload.ModelID == "gpt-image" && payload.GenerationSettings == nil {
		payload.GenerationSettings = &FireFlyGenerationSettings{DetailLevel: 3}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, FireFlyRequestMeta{}, fmt.Errorf("marshal firefly generate request: %w", err)
	}
	var meta FireFlyRequestMeta
	var lastErr error
	for attempt := 0; attempt < fireFlySubmitMaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, meta, err
		}
		submitCtx, submitCancel := context.WithTimeout(ctx, fireFlySubmitTimeout)
		submitCtx = WithHTTPUpstreamResponseHeaderTimeout(submitCtx, fireFlySubmitTimeout)
		httpReq, err := http.NewRequestWithContext(submitCtx, http.MethodPost, endpointURL, bytes.NewReader(body))
		if err != nil {
			submitCancel()
			return nil, meta, err
		}
		setFireFlyCommonHeaders(httpReq.Header, resolved)
		httpReq.Header.Set("Content-Type", "application/json")
		setFireFlyImageIdentityHeaders(httpReq.Header, account, token, arp, resolved)
		httpReq.Header.Set("X-Nonce", fireFlyNonce(guestID, payload.Prompt))
		if account.IsFireFlyAdobe() {
			httpReq.Header.Set("X-Nonce", fireFlyAdobeNonce(guestID, payload.Prompt))
			httpReq.Header.Del("X-Arp-Session-Id")
		}
		respBody, err := c.doJSONWithMeta(httpReq, account, nil, &meta)
		submitCancel()
		if err != nil {
			lastErr = err
			if !account.IsFireFlyAdobe() && attempt+1 < fireFlySubmitMaxAttempts && isFireFlySubmitRetryableError(err) {
				continue
			}
			return nil, meta, err
		}
		var out FireFlySubmitResponse
		if err := json.Unmarshal(respBody, &out); err != nil {
			return nil, meta, fmt.Errorf("parse firefly submit response: %w", err)
		}
		out.Raw = append(out.Raw[:0], respBody...)
		return &out, meta, nil
	}
	return nil, meta, lastErr
}

func fireFlyPollResultRequestURL(resultURL string) string {
	trimmed := strings.TrimSpace(resultURL)
	if trimmed == "" {
		return resultURL
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Scheme == "" || parsed.Host == "" {
		return resultURL
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Host))
	if !strings.HasPrefix(host, "firefly-") || !strings.HasSuffix(host, ".adobe.io") {
		return resultURL
	}
	if !strings.HasPrefix(parsed.EscapedPath(), "/jobs/result/") {
		return resultURL
	}
	suffix := strings.TrimSuffix(strings.TrimPrefix(host, "firefly-"), ".adobe.io")
	if suffix == "" {
		return resultURL
	}
	bksSuffix := suffix
	if len(bksSuffix) > fireFlyBKSShardSuffixLength {
		bksSuffix = bksSuffix[:fireFlyBKSShardSuffixLength]
	}
	out := url.URL{
		Scheme:  parsed.Scheme,
		Host:    "bks-" + bksSuffix + ".adobe.io",
		Path:    "/v2" + parsed.Path,
		RawPath: "/v2" + parsed.EscapedPath(),
	}
	query := out.Query()
	query.Set("host", parsed.Host+"/")
	out.RawQuery = query.Encode()
	return out.String()
}

func isFireFlySubmitRetryableError(err error) bool {
	if err == nil {
		return false
	}
	if _, ok := AsUpstreamResponseHeaderTimeoutError(err); ok {
		return false
	}
	if isFireFlyTimeoutError(err) {
		return true
	}
	var transportErr *fireFlyTransportError
	if errors.As(err, &transportErr) {
		return true
	}
	return fireFlyErrorIsRetryable(err)
}

func isFireFlyPollRequestRetryableError(err error) bool {
	if err == nil {
		return false
	}
	if _, ok := AsUpstreamResponseHeaderTimeoutError(err); ok {
		return false
	}
	if isFireFlyTimeoutError(err) {
		return true
	}
	var transportErr *fireFlyTransportError
	return errors.As(err, &transportErr)
}

func (c *FireFlyImageClient) PollResult(ctx context.Context, account *Account, token, guestID, prompt, resultURL string, settings *FireFlySettings) ([]string, error) {
	return c.pollResultWithRetry(ctx, account, token, guestID, prompt, resultURL, settings, nil)
}

func (c *FireFlyImageClient) PollResultWithRetry(ctx context.Context, account *Account, token, guestID, prompt, resultURL string, settings *FireFlySettings, onRetry fireFlyRetryProgressCallback) ([]string, error) {
	return c.pollResultWithRetry(ctx, account, token, guestID, prompt, resultURL, settings, onRetry)
}

func (c *FireFlyImageClient) pollResultWithRetry(ctx context.Context, account *Account, token, guestID, prompt, resultURL string, settings *FireFlySettings, onRetry fireFlyRetryProgressCallback) ([]string, error) {
	if err := c.validate(ctx, account); err != nil {
		return nil, err
	}
	resolved := resolveFireFlyClientSettings(settings)
	attempts := resolved.PollAttempts
	if attempts <= 0 {
		attempts = defaultFireFlyPollAttempts
	}
	interval := time.Duration(resolved.PollIntervalSeconds) * time.Second
	pollURL := strings.TrimSpace(resultURL)
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 && interval > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(interval):
			}
		}
		var body []byte
		var err error
		for requestAttempt := 0; requestAttempt < fireFlyPollRequestMaxAttempts; requestAttempt++ {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			pollCtx, pollCancel := context.WithTimeout(ctx, fireFlyPollRequestTimeout)
			pollCtx = WithHTTPUpstreamResponseHeaderTimeout(pollCtx, fireFlyPollRequestTimeout)
			httpReq, reqErr := http.NewRequestWithContext(pollCtx, http.MethodGet, pollURL, nil)
			if reqErr != nil {
				pollCancel()
				return nil, reqErr
			}
			setFireFlyCommonHeaders(httpReq.Header, resolved)
			setFireFlyImageIdentityHeaders(httpReq.Header, account, token, "", resolved)
			if !account.IsFireFlyAdobe() {
				httpReq.Header.Set("X-Nonce", fireFlyNonce(guestID, prompt))
			}
			body, err = c.doJSON(httpReq, account, nil)
			pollCancel()
			if err == nil {
				break
			}
			lastErr = err
			if requestAttempt+1 < fireFlyPollRequestMaxAttempts && isFireFlyPollRequestRetryableError(err) {
				continue
			}
			break
		}
		if err != nil {
			if (isFireFlyPollRequestRetryableError(err) || fireFlyErrorIsRetryable(err)) && attempt+1 < attempts {
				if onRetry != nil {
					if callbackErr := onRetry(err, attempt+1, attempts-1); callbackErr != nil {
						return nil, callbackErr
					}
				}
				continue
			}
			return nil, err
		}
		var poll FireFlyPollResponse
		if err := json.Unmarshal(body, &poll); err != nil {
			return nil, fmt.Errorf("parse firefly poll response: %w", err)
		}
		if code := firstNonEmpty(poll.ErrorCode, poll.Code, poll.Error.Code); code != "" {
			return nil, fireFlyPollError(http.StatusOK, code, firstNonEmpty(poll.Message, poll.Error.Message), body)
		}
		status := strings.ToLower(strings.TrimSpace(poll.Status))
		if fireFlyPollResponseStillInProgress(&poll) {
			continue
		}
		if urls := fireFlyPollPresignedURLs(&poll); len(urls) > 0 {
			return urls, nil
		}
		switch status {
		case "succeeded", "success", "done", "completed":
			return nil, fmt.Errorf("firefly poll response missing presignedUrl")
		case "failed", "error":
			return nil, fireFlyPollError(http.StatusOK, firstNonEmpty(poll.ErrorCode, poll.Code, poll.Error.Code), firstNonEmpty(poll.Message, poll.Error.Message), body)
		case "", "running", "processing", "queued", fireFlyPollPending, "in_progress":
			continue
		default:
			continue
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("firefly poll result timed out after %d attempts", attempts)
}

func (c *FireFlyImageClient) Download(ctx context.Context, account *Account, presignedURL string, settings *FireFlySettings) ([]byte, error) {
	body, _, err := c.DownloadArtifact(ctx, account, presignedURL, settings)
	return body, err
}

func (c *FireFlyImageClient) DownloadArtifact(ctx context.Context, account *Account, presignedURL string, settings *FireFlySettings) ([]byte, http.Header, error) {
	resolved := resolveFireFlyClientSettings(settings)
	return c.downloadArtifact(ctx, account, presignedURL, resolved.ResultDownloadRetries, resolved)
}

func (c *FireFlyImageClient) DownloadReferenceArtifact(ctx context.Context, account *Account, referenceURL string, settings *FireFlySettings) ([]byte, http.Header, error) {
	resolved := resolveFireFlyClientSettings(settings)
	return c.downloadArtifact(ctx, account, referenceURL, resolved.ReferenceDownloadRetries, resolved)
}

func (c *FireFlyImageClient) downloadArtifact(ctx context.Context, account *Account, artifactURL string, rounds int, settings *FireFlySettings) ([]byte, http.Header, error) {
	if err := c.validate(ctx, account); err != nil {
		return nil, nil, err
	}
	if rounds < 1 {
		rounds = 1
	}
	if rounds > 10 {
		rounds = 10
	}
	proxyURL, proxyResolved := fireFlyFixedProxyURL(ctx)
	var resolvedProxy *ResolvedProxy
	var lastHeader http.Header
	var lastErr error
	for round := 0; round < rounds; round++ {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, lastHeader, ctxErr
		}
		body, header, err := c.downloadArtifactOnce(ctx, account, artifactURL, "", settings)
		if err == nil {
			return body, header, nil
		}
		lastHeader, lastErr = header, err
		if ctxErr := fireFlyDownloadArtifactContextError(ctx, lastErr); ctxErr != nil {
			return nil, lastHeader, ctxErr
		}
		if !fireFlyDownloadArtifactErrorIsRetryable(lastErr) {
			return nil, lastHeader, markFireFlyDownloadArtifactError(lastErr)
		}

		if !proxyResolved {
			resolvedProxy, err = fireFlyResolveAccountProxy(ctx, c.proxyResolver, account, artifactURL)
			proxyResolved = true
			if err != nil {
				return nil, lastHeader, markFireFlyDownloadArtifactError(fmt.Errorf("resolve firefly artifact proxy: %w", err))
			}
			proxyURL = resolvedProxy.URL()
		}
		if strings.TrimSpace(proxyURL) == "" {
			continue
		}

		body, header, err = c.downloadArtifactOnce(ctx, account, artifactURL, proxyURL, settings)
		if resolvedProxy != nil {
			c.reportProxyResult(ctx, account, artifactURL, resolvedProxy, err)
		}
		if err == nil {
			return body, header, nil
		}
		lastHeader, lastErr = header, err
		if ctxErr := fireFlyDownloadArtifactContextError(ctx, lastErr); ctxErr != nil {
			return nil, lastHeader, ctxErr
		}
		if !fireFlyDownloadArtifactErrorIsRetryable(lastErr) {
			return nil, lastHeader, markFireFlyDownloadArtifactError(lastErr)
		}
	}
	return nil, lastHeader, markFireFlyDownloadArtifactError(lastErr)
}

func (c *FireFlyImageClient) downloadArtifactOnce(ctx context.Context, account *Account, presignedURL, proxyURL string, settings *FireFlySettings) ([]byte, http.Header, error) {
	currentURL := strings.TrimSpace(presignedURL)
	responseHeaderTimeout := fireFlyDownloadArtifactResponseHeaderTimeoutForContext(ctx)
	for redirects := 0; ; {
		requestCtx := WithHTTPUpstreamRedirectsDisabled(ctx)
		requestCtx = WithHTTPUpstreamResponseHeaderTimeout(requestCtx, responseHeaderTimeout)
		req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, currentURL, nil)
		if err != nil {
			return nil, nil, fmt.Errorf("create firefly download request: %w", sanitizeFireFlyDownloadURLError(err))
		}
		if err := validateFireFlyBrowserRequest(req); err != nil {
			return nil, nil, fmt.Errorf("invalid firefly download url: %w", err)
		}
		setFireFlyCommonHeaders(req.Header, settings)
		resp, err := c.doDownloadHTTPRequest(req, account, proxyURL)
		if err != nil {
			closeFireFlyResponseBody(resp)
			return nil, cloneFireFlyResponseHeader(resp), newFireFlyDownloadTransportError(err)
		}
		if resp == nil {
			return nil, nil, fmt.Errorf("upstream request failed: empty response")
		}
		responseHeader := cloneHTTPHeader(resp.Header)
		if resp.StatusCode >= http.StatusMultipleChoices && resp.StatusCode < http.StatusBadRequest {
			location := strings.TrimSpace(resp.Header.Get("Location"))
			_ = resp.Body.Close()
			if location == "" {
				return nil, responseHeader, fmt.Errorf("firefly download redirect status %d missing Location", resp.StatusCode)
			}
			if redirects >= fireFlyDownloadArtifactMaxRedirects {
				return nil, responseHeader, fmt.Errorf("firefly download exceeded %d redirects", fireFlyDownloadArtifactMaxRedirects)
			}
			nextURL, err := resolveFireFlyDownloadRedirectURL(req.URL, location)
			if err != nil {
				return nil, responseHeader, err
			}
			currentURL = nextURL
			redirects++
			continue
		}
		body, readErr := readFireFlyLimitedResponse(resp.Body, fireFlyImageLimit)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, responseHeader, readErr
		}
		if resp.StatusCode >= http.StatusBadRequest {
			return nil, responseHeader, fireFlyImageUpstreamError(resp.StatusCode, resp.Header, body)
		}
		return body, responseHeader, nil
	}
}

func resolveFireFlyDownloadRedirectURL(baseURL *url.URL, location string) (string, error) {
	if baseURL == nil {
		return "", fmt.Errorf("firefly download redirect base url is required")
	}
	locationURL, err := url.Parse(strings.TrimSpace(location))
	if err != nil {
		return "", fmt.Errorf("parse firefly download redirect: %w", sanitizeFireFlyDownloadURLError(err))
	}
	nextURL := baseURL.ResolveReference(locationURL)
	redirectReq := &http.Request{URL: nextURL}
	if err := validateFireFlyBrowserRequest(redirectReq); err != nil {
		return "", fmt.Errorf("invalid firefly download redirect: %w", err)
	}
	return nextURL.String(), nil
}

func (c *FireFlyImageClient) validate(ctx context.Context, account *Account) error {
	if c == nil || c.httpUpstream == nil {
		return fmt.Errorf("firefly image upstream transport is not configured")
	}
	if ctx == nil {
		return fmt.Errorf("firefly image context is required")
	}
	if account == nil {
		return fmt.Errorf("firefly image account is required")
	}
	return nil
}

func (c *FireFlyImageClient) doHTTPRequest(req *http.Request, account *Account, proxyURL string) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("firefly request is required")
	}
	req = beginFireFlyHTTPRequest(req)
	rememberAccountTestDiagnosticProxy(req, proxyURL)
	if executor := fireFlyHTTPExecutorFromContext(req.Context()); executor != nil {
		resp, err := observeAccountTestExchange(req, func() (*http.Response, error) { return executor.Do(req) })
		return wrapFireFlyAttemptResponseBody(req.Context(), resp), err
	}
	if c == nil || c.httpUpstream == nil {
		return nil, fmt.Errorf("firefly image upstream transport is not configured")
	}
	accountID := int64(0)
	accountConcurrency := 0
	if account != nil {
		accountID = account.ID
		accountConcurrency = account.Concurrency
	}
	resp, err := observeAccountTestExchange(req, func() (*http.Response, error) {
		return c.httpUpstream.Do(req, proxyURL, accountID, accountConcurrency)
	})
	return wrapFireFlyAttemptResponseBody(req.Context(), resp), err
}

func (c *FireFlyImageClient) doDownloadHTTPRequest(req *http.Request, account *Account, proxyURL string) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("firefly request is required")
	}
	req = beginFireFlyHTTPRequest(req)
	if executor := fireFlyHTTPExecutorFromContext(req.Context()); executor != nil {
		plainExecutor, ok := executor.(fireFlyPlainHTTPExecutor)
		if !ok {
			return nil, fmt.Errorf("firefly plain download executor is required")
		}
		rememberAccountTestDiagnosticProxy(req, proxyURL)
		resp, err := observeAccountTestExchange(req, func() (*http.Response, error) { return plainExecutor.DoPlain(req, proxyURL) })
		return wrapFireFlyAttemptResponseBody(req.Context(), resp), err
	}
	return c.doHTTPRequest(req, account, proxyURL)
}

func fireFlyResolveAccountProxy(ctx context.Context, resolver *ProxyResolver, account *Account, targetURL string) (*ResolvedProxy, error) {
	if account == nil || account.Proxy == nil {
		return &ResolvedProxy{IsDirect: true}, nil
	}
	return ResolveAccountProxy(ctx, resolver, account, targetURL)
}

func fireFlyResolveAccountProxyURL(ctx context.Context, resolver *ProxyResolver, account *Account, targetURL string) (string, error) {
	if fixedProxyURL, proxyFixed := fireFlyFixedProxyURL(ctx); proxyFixed {
		return fixedProxyURL, nil
	}
	resolvedProxy, err := fireFlyResolveAccountProxy(ctx, resolver, account, targetURL)
	if err != nil {
		return "", err
	}
	return resolvedProxy.URL(), nil
}

func (c *FireFlyImageClient) doJSON(req *http.Request, account *Account, readLimit *int64) ([]byte, error) {
	return c.doJSONWithMeta(req, account, readLimit, nil)
}

func (c *FireFlyImageClient) doJSONWithMeta(req *http.Request, account *Account, readLimit *int64, meta *FireFlyRequestMeta) ([]byte, error) {
	if req == nil {
		return nil, fmt.Errorf("firefly request is required")
	}
	limit := int64(fireFlyReadLimit)
	if readLimit != nil && *readLimit > 0 {
		limit = *readLimit
	}
	var body []byte
	retryCallback := fireFlyRetryProgressCallbackFromContext(req.Context())
	ignoreFixedProxy := fireFlyIgnoreFixedProxyURL(req.Context())
	_, requestProxyFixed := fireFlyFixedProxyURL(req.Context())
	proxyPoolFailover := c.proxyResolver != nil && account != nil && account.Proxy != nil && account.Proxy.IsPool() && (ignoreFixedProxy || !requestProxyFixed)
	var previousProxyURL string
	var pendingRetry struct {
		err   error
		retry int
		total int
	}
	do := func(ctx context.Context) error {
		attemptReq, err := cloneFireFlyRequestWithContext(req, ctx)
		if err != nil {
			return err
		}
		proxyURL, proxyFixed := fireFlyFixedProxyURL(ctx)
		if ignoreFixedProxy {
			proxyFixed = false
			proxyURL = ""
		}
		var resolvedProxy *ResolvedProxy
		if !proxyFixed {
			resolvedProxy, err = fireFlyResolveAccountProxy(ctx, c.proxyResolver, account, req.URL.String())
			if err != nil {
				return fmt.Errorf("resolve firefly proxy: %w", err)
			}
			proxyURL = resolvedProxy.URL()
		}
		if callback := fireFlyProxyUpdateCallbackFromContext(ctx); callback != nil && !proxyFixed {
			if callbackErr := callback(strings.TrimSpace(proxyURL)); callbackErr != nil {
				return callbackErr
			}
		}
		if pendingRetry.err != nil && strings.TrimSpace(proxyURL) != previousProxyURL {
			if retryCallback != nil {
				if callbackErr := retryCallback(pendingRetry.err, pendingRetry.retry, pendingRetry.total); callbackErr != nil {
					return callbackErr
				}
			}
			pendingRetry.err = nil
		}
		previousProxyURL = strings.TrimSpace(proxyURL)
		if meta != nil {
			meta.ProxyURL = strings.TrimSpace(proxyURL)
		}
		attemptBody, header, err := c.doJSONOnceWithHeader(attemptReq, account, proxyURL, limit)
		if !proxyFixed && !proxyPoolFailover {
			c.reportProxyResult(ctx, account, req.URL.String(), resolvedProxy, err)
		}
		if err != nil {
			return err
		}
		if meta != nil {
			meta.OverrideStatusLink = strings.TrimSpace(header.Get("X-Override-Status-Link"))
		}
		body = attemptBody
		return nil
	}
	if _, proxyFixed := fireFlyFixedProxyURL(req.Context()); proxyFixed && !ignoreFixedProxy {
		if err := do(req.Context()); err != nil {
			return nil, err
		}
		return body, nil
	}
	if proxyPoolFailover {
		err := c.proxyResolver.RunWithProxyPoolFailover(req.Context(), ProxyPoolFailoverInput{
			Account:   account,
			TargetURL: req.URL.String(),
			BeforeRetry: func(ctx context.Context, err error, retry int) error {
				pendingRetry.err = err
				pendingRetry.retry = retry
				pendingRetry.total = proxyPoolMaxDistinctTries(account.Proxy) - 1
				return nil
			},
			Do: do,
		})
		if err != nil {
			return nil, err
		}
		return body, nil
	}
	if err := do(req.Context()); err != nil {
		return nil, err
	}
	return body, nil
}

func cloneFireFlyRequestWithContext(req *http.Request, ctx context.Context) (*http.Request, error) {
	if req == nil {
		return nil, fmt.Errorf("firefly request is required")
	}
	clone := req.Clone(ctx)
	if req.Body != nil {
		if req.GetBody == nil {
			return nil, fmt.Errorf("firefly request body is not replayable")
		}
		body, err := req.GetBody()
		if err != nil {
			return nil, err
		}
		clone.Body = body
		clone.GetBody = req.GetBody
	}
	return clone, nil
}

type fireFlySessionValidateResult struct {
	Valid              bool
	RefreshableExpired bool
}

func fireFlyIMSValidateTokenExpiryState(body []byte, now time.Time) (bool, bool) {
	if len(body) == 0 {
		return false, false
	}
	threshold := now.Add(fireFlyAnonymousTokenExpirySkew)
	seenExpiry := false
	refreshableExpired := false
	if expiresAt := gjson.GetBytes(body, "expires_at"); expiresAt.Exists() {
		seenExpiry = true
		expiresAtMillis, ok := fireFlyGJSONInt64(expiresAt)
		if !ok || expiresAtMillis <= 0 || !threshold.Before(time.UnixMilli(expiresAtMillis)) {
			refreshableExpired = true
		}
	}
	if tokenExp := gjson.GetBytes(body, "token.exp"); tokenExp.Exists() {
		seenExpiry = true
		tokenExpSeconds, ok := fireFlyGJSONInt64(tokenExp)
		if !ok || tokenExpSeconds <= 0 || !threshold.Before(time.Unix(tokenExpSeconds, 0)) {
			refreshableExpired = true
		}
	}
	return seenExpiry && !refreshableExpired, refreshableExpired
}

func fireFlyGJSONInt64(value gjson.Result) (int64, bool) {
	if !value.Exists() {
		return 0, false
	}
	if value.Type == gjson.String {
		parsed, err := strconv.ParseInt(strings.TrimSpace(value.String()), 10, 64)
		return parsed, err == nil
	}
	if value.Type == gjson.Number {
		return value.Int(), true
	}
	return 0, false
}

func (c *FireFlyImageClient) validateFireFlyCachedSession(ctx context.Context, account *Account, session *FireFlyAnonymousSession, proxyURL string, settings *FireFlySettings) (fireFlySessionValidateResult, error) {
	if c == nil || c.httpUpstream == nil {
		return fireFlySessionValidateResult{}, fmt.Errorf("firefly image client upstream is required")
	}
	if session == nil || strings.TrimSpace(session.AccessToken) == "" {
		return fireFlySessionValidateResult{}, fmt.Errorf("firefly session access token is required")
	}
	ctx = withFireFlyHTTPExecutor(ctx, fireFlyAnonymousSessionExecutor(session))
	resolved := resolveFireFlyClientSettings(settings)
	req, err := newFireFlyIMSValidateTokenRequest(ctx, session.AccessToken, session.CookieHeader, resolved)
	if err != nil {
		return fireFlySessionValidateResult{}, err
	}
	accountID := int64(0)
	accountConcurrency := 0
	if account != nil {
		accountID = account.ID
		accountConcurrency = account.Concurrency
	}
	body, err := c.doJSONOnce(req, &Account{ID: accountID, Concurrency: accountConcurrency}, proxyURL, fireFlyReadLimit)
	if err != nil {
		return fireFlySessionValidateResult{}, err
	}
	imsValid := gjson.GetBytes(body, "valid").Bool()
	expiryValid, refreshableExpired := fireFlyIMSValidateTokenExpiryState(body, time.Now())
	return fireFlySessionValidateResult{Valid: imsValid && expiryValid, RefreshableExpired: imsValid && refreshableExpired && strings.TrimSpace(session.CookieHeader) != ""}, nil
}

func (c *FireFlyImageClient) refreshFireFlyCachedSession(ctx context.Context, account *Account, session *FireFlyAnonymousSession, proxyURL string, settings *FireFlySettings) error {
	if c == nil || c.httpUpstream == nil {
		return fmt.Errorf("firefly image client upstream is required")
	}
	if session == nil {
		return fmt.Errorf("firefly cached session is required")
	}
	ctx = withFireFlyHTTPExecutor(ctx, fireFlyAnonymousSessionExecutor(session))
	cookieHeader := strings.TrimSpace(session.CookieHeader)
	if cookieHeader == "" {
		return fmt.Errorf("firefly cached session cookie is required")
	}
	resolved := resolveFireFlyClientSettings(settings)
	req, err := newFireFlyIMSCheckTokenRefreshRequest(ctx, cookieHeader, resolved)
	if err != nil {
		return err
	}
	accountID := int64(0)
	accountConcurrency := 0
	if account != nil {
		accountID = account.ID
		accountConcurrency = account.Concurrency
	}
	resp, err := c.doHTTPRequest(req, &Account{ID: accountID, Concurrency: accountConcurrency}, proxyURL)
	if err != nil {
		closeFireFlyResponseBody(resp)
		return newFireFlyTransportError(err)
	}
	if resp == nil {
		return fmt.Errorf("upstream request failed: empty response")
	}
	body, readErr := readFireFlyLimitedResponse(resp.Body, fireFlyReadLimit)
	_ = resp.Body.Close()
	if readErr != nil {
		return readErr
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return fireFlyImageUpstreamError(resp.StatusCode, resp.Header, body)
	}
	var out FireFlyTokenResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return fmt.Errorf("parse firefly token response: %w", err)
	}
	accessToken := strings.TrimSpace(out.AccessToken)
	if accessToken == "" {
		return errFireFlyIMSTokenResponseMissingAccessToken
	}
	now := time.Now()
	expiresAt := fireFlyTokenResponseExpiresAt(body, now)
	if expiresAt.IsZero() {
		return fmt.Errorf("firefly token response missing expiry")
	}
	token := &FireFlyToken{
		AccessToken:  accessToken,
		GuestID:      strings.TrimSpace(out.GuestID),
		ExpiresAt:    expiresAt,
		CookieHeader: mergeFireFlyCookieHeader(cookieHeader, resp.Cookies()),
	}
	if token.GuestID == "" && session.Device != nil {
		token.GuestID = strings.TrimSpace(session.Device.ForterID)
	}
	candidate := *session
	updateFireFlySessionToken(&candidate, token)
	if !fireFlyAnonymousSessionUsable(&candidate, now) {
		return fmt.Errorf("firefly refreshed cached session is not usable")
	}
	updateFireFlySessionToken(session, token)
	return nil
}

func fireFlyTokenResponseExpiresAt(body []byte, now time.Time) time.Time {
	if result := gjson.GetBytes(body, "expires_in"); result.Exists() {
		seconds := result.Int()
		if seconds > 0 {
			return now.Add(time.Duration(seconds) * time.Second)
		}
	}
	if result := gjson.GetBytes(body, "expires_at"); result.Exists() {
		millis, ok := fireFlyGJSONInt64(result)
		if ok && millis > 0 {
			return time.UnixMilli(millis)
		}
	}
	if result := gjson.GetBytes(body, "token.exp"); result.Exists() {
		seconds, ok := fireFlyGJSONInt64(result)
		if ok && seconds > 0 {
			return time.Unix(seconds, 0)
		}
	}
	return time.Time{}
}

func updateFireFlySessionToken(session *FireFlyAnonymousSession, token *FireFlyToken) {
	if session == nil || token == nil {
		return
	}
	session.Token = token
	session.AccessToken = strings.TrimSpace(token.AccessToken)
	session.GuestID = strings.TrimSpace(firstNonEmpty(token.GuestID, session.GuestID))
	session.ExpiresAt = token.ExpiresAt
	session.CookieHeader = strings.TrimSpace(token.CookieHeader)
}

func (c *FireFlyImageClient) probeFireFlyFeatureAuthProfile(ctx context.Context, account *Account, session *FireFlyAnonymousSession, proxyURL string, settings *FireFlySettings) error {
	_, err := c.queryFireFlyFeatureAuthProfile(ctx, account, session, proxyURL, settings)
	return err
}

func (c *FireFlyImageClient) queryFireFlyFeatureAuthProfile(ctx context.Context, account *Account, session *FireFlyAnonymousSession, proxyURL string, settings *FireFlySettings) (fireFlyFeatureAuthQuotaResult, error) {
	if c == nil || c.httpUpstream == nil {
		return fireFlyFeatureAuthQuotaResult{}, fmt.Errorf("firefly image client upstream is required")
	}
	if session == nil || strings.TrimSpace(session.AccessToken) == "" {
		return fireFlyFeatureAuthQuotaResult{}, fmt.Errorf("firefly session access token is required")
	}
	ctx = withFireFlyHTTPExecutor(ctx, fireFlyAnonymousSessionExecutor(session))
	resolved := resolveFireFlyClientSettings(settings)
	req, err := newFireFlyFeatureAuthProfileRequest(ctx, session.AccessToken, resolved)
	if err != nil {
		return fireFlyFeatureAuthQuotaResult{}, err
	}
	accountID := int64(0)
	accountConcurrency := 0
	if account != nil {
		accountID = account.ID
		accountConcurrency = account.Concurrency
	}
	body, err := c.doJSONOnce(req, &Account{ID: accountID, Concurrency: accountConcurrency}, proxyURL, fireFlyReadLimit)
	if err != nil {
		return fireFlyFeatureAuthQuotaResult{}, err
	}
	result, ok := parseFireFlyFeatureAuthQuota(body)
	if !ok {
		return fireFlyFeatureAuthQuotaResult{}, fmt.Errorf("firefly feature auth quota not found for resourceType firefly_complimentary_generations")
	}
	return result, nil
}

func parseFireFlyFeatureAuthQuota(body []byte) (fireFlyFeatureAuthQuotaResult, bool) {
	var payload any
	if err := json.Unmarshal(body, &payload); err != nil {
		return fireFlyFeatureAuthQuotaResult{}, false
	}
	return findFireFlyFeatureAuthQuota(payload)
}

func findFireFlyFeatureAuthQuota(value any) (fireFlyFeatureAuthQuotaResult, bool) {
	switch typed := value.(type) {
	case map[string]any:
		if result, ok := fireFlyFeatureAuthQuotaFromObject(typed); ok {
			return result, true
		}
		for _, nested := range typed {
			if result, ok := findFireFlyFeatureAuthQuota(nested); ok {
				return result, true
			}
		}
	case []any:
		for _, nested := range typed {
			if result, ok := findFireFlyFeatureAuthQuota(nested); ok {
				return result, true
			}
		}
	}
	return fireFlyFeatureAuthQuotaResult{}, false
}

func fireFlyFeatureAuthQuotaFromObject(obj map[string]any) (fireFlyFeatureAuthQuotaResult, bool) {
	resourceType := fireFlyFeatureAuthResourceType(obj)
	if resourceType != "firefly_complimentary_generations" {
		return fireFlyFeatureAuthQuotaResult{}, false
	}
	quotaObj, ok := fireFlyFeatureAuthObjectField(obj, "effectiveQuotas")
	if !ok {
		return fireFlyFeatureAuthQuotaResult{}, false
	}
	provisioned, okProvisioned := fireFlyFeatureAuthNumberField(quotaObj, "provisionedQuota")
	consumed, okConsumed := fireFlyFeatureAuthNumberField(quotaObj, "consumedQuota")
	if !okProvisioned || !okConsumed {
		return fireFlyFeatureAuthQuotaResult{}, false
	}
	remaining := provisioned - consumed
	return fireFlyFeatureAuthQuotaResult{
		Valid:            true,
		ProvisionedQuota: provisioned,
		ConsumedQuota:    consumed,
		RemainingQuota:   remaining,
		CanGenerate:      remaining > 0,
		ResourceType:     resourceType,
	}, true
}

func fireFlyFeatureAuthResourceType(obj map[string]any) string {
	if resourceType, ok := fireFlyFeatureAuthStringField(obj, "resourceType"); ok {
		return resourceType
	}
	selectedResource, ok := fireFlyFeatureAuthObjectField(obj, "selectedResource")
	if !ok {
		return ""
	}
	resourceType, _ := fireFlyFeatureAuthStringField(selectedResource, "resourceType")
	return resourceType
}

func fireFlyFeatureAuthObjectField(obj map[string]any, name string) (map[string]any, bool) {
	value, ok := obj[name]
	if !ok {
		return nil, false
	}
	nested, ok := value.(map[string]any)
	return nested, ok
}

func fireFlyFeatureAuthStringField(obj map[string]any, name string) (string, bool) {
	value, ok := obj[name]
	if !ok {
		return "", false
	}
	text, ok := value.(string)
	if !ok {
		return "", false
	}
	text = strings.TrimSpace(text)
	return text, text != ""
}

func fireFlyFeatureAuthNumberField(obj map[string]any, name string) (float64, bool) {
	value, ok := obj[name]
	if !ok {
		return 0, false
	}
	switch typed := value.(type) {
	case float64:
		return typed, true
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		return parsed, err == nil
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

func (c *FireFlyImageClient) doJSONOnce(req *http.Request, account *Account, proxyURL string, limit int64) ([]byte, error) {
	body, _, err := c.doJSONOnceWithHeader(req, account, proxyURL, limit)
	return body, err
}

func (c *FireFlyImageClient) doJSONOnceWithHeader(req *http.Request, account *Account, proxyURL string, limit int64) ([]byte, http.Header, error) {
	resp, err := c.doHTTPRequest(req, account, proxyURL)
	if err != nil {
		closeFireFlyResponseBody(resp)
		return nil, cloneFireFlyResponseHeader(resp), newFireFlyTransportError(err)
	}
	if resp == nil {
		return nil, nil, fmt.Errorf("upstream request failed: empty response")
	}
	header := cloneHTTPHeader(resp.Header)
	body, readErr := readFireFlyLimitedResponse(resp.Body, limit)
	_ = resp.Body.Close()
	if readErr != nil {
		return nil, header, readErr
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, header, fireFlyImageUpstreamError(resp.StatusCode, resp.Header, body)
	}
	return body, header, nil
}

func (c *FireFlyImageClient) reportProxyResult(ctx context.Context, account *Account, targetURL string, resolvedProxy *ResolvedProxy, err error) {
	if c == nil || c.proxyResolver == nil || resolvedProxy == nil || !resolvedProxy.IsPool {
		return
	}
	if err == nil {
		c.proxyResolver.ReportResolvedSuccess(ctx, resolvedProxy)
		return
	}
	if ctx == nil || ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	var upstreamErr *FireFlyImageUpstreamError
	if errors.As(err, &upstreamErr) && upstreamErr != nil && upstreamErr.StatusCode > 0 {
		if account != nil && account.Proxy != nil && account.Proxy.IsPoolSwitchStatus(upstreamErr.StatusCode) {
			c.proxyResolver.ReportResolvedUpstreamStatus(account, resolvedProxy, targetURL, upstreamErr.StatusCode)
			return
		}
		c.proxyResolver.ReportResolvedSuccess(ctx, resolvedProxy)
		return
	}
	c.proxyResolver.discardContextResolution(resolvedProxy)
	c.proxyResolver.reportUpstreamErrorForResolved(account, resolvedProxy, targetURL, 0, err, false, false)
}

type fireFlySessionProxyPoolStatusError struct {
	err        error
	statusCode int
}

func (e fireFlySessionProxyPoolStatusError) Error() string {
	if e.err == nil {
		return http.StatusText(e.statusCode)
	}
	return e.err.Error()
}

func (e fireFlySessionProxyPoolStatusError) Unwrap() error { return e.err }

func (e fireFlySessionProxyPoolStatusError) ProxyPoolStatusCode() int { return e.statusCode }

type fireFlyBFPProxyPoolNetworkError struct {
	err error
}

func (e fireFlyBFPProxyPoolNetworkError) Error() string {
	if e.err == nil {
		return "firefly bfp network error"
	}
	return e.err.Error()
}

func (e fireFlyBFPProxyPoolNetworkError) Unwrap() error { return e.err }

func (e fireFlyBFPProxyPoolNetworkError) ProxyPoolNetworkError() bool { return e.err != nil }

type fireFlyDownloadArtifactError struct {
	err error
}

func (e *fireFlyDownloadArtifactError) Error() string {
	if e == nil || e.err == nil {
		return "firefly artifact download failed"
	}
	return e.err.Error()
}

func (e *fireFlyDownloadArtifactError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

func (e *fireFlyDownloadArtifactError) ProxyPoolStatusCode() int { return 0 }

func (e *fireFlyDownloadArtifactError) ProxyPoolNetworkError() bool { return false }

func markFireFlyDownloadArtifactError(err error) error {
	if err == nil {
		return nil
	}
	var marked *fireFlyDownloadArtifactError
	if errors.As(err, &marked) {
		return err
	}
	return &fireFlyDownloadArtifactError{err: err}
}

func isFireFlyDownloadArtifactError(err error) bool {
	var marked *fireFlyDownloadArtifactError
	return errors.As(err, &marked)
}

type fireFlyTransportError struct {
	message string
	cause   error
}

func newFireFlyTransportError(cause error) error {
	if cause == nil {
		return nil
	}
	message := sanitizeFireFlyImageUpstreamError(cause)
	if message == "" {
		message = "network transport failed"
	}
	return &fireFlyTransportError{
		message: "upstream request failed: " + message,
		cause:   cause,
	}
}

func newFireFlyDownloadTransportError(cause error) error {
	if cause == nil {
		return nil
	}
	return newFireFlyTransportError(sanitizeFireFlyDownloadURLError(cause))
}

func sanitizeFireFlyDownloadURLError(cause error) error {
	var requestErr *url.Error
	if !errors.As(cause, &requestErr) || requestErr == nil {
		return cause
	}
	return &url.Error{
		Op:  requestErr.Op,
		URL: redactFireFlyDownloadURL(requestErr.URL),
		Err: requestErr.Err,
	}
}

func redactFireFlyDownloadURL(rawURL string) string {
	redacted := strings.TrimSpace(rawURL)
	if separator := strings.IndexAny(redacted, "?#"); separator >= 0 {
		redacted = redacted[:separator]
	}
	parsed, err := url.Parse(redacted)
	if err != nil || parsed == nil {
		return redactFireFlyDownloadURLUserInfo(redacted)
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	return parsed.String()
}

func redactFireFlyDownloadURLUserInfo(rawURL string) string {
	schemeEnd := strings.Index(rawURL, "://")
	if schemeEnd < 0 {
		return rawURL
	}
	authorityStart := schemeEnd + len("://")
	authorityEnd := len(rawURL)
	if pathStart := strings.IndexByte(rawURL[authorityStart:], '/'); pathStart >= 0 {
		authorityEnd = authorityStart + pathStart
	}
	userinfoEnd := strings.LastIndexByte(rawURL[authorityStart:authorityEnd], '@')
	if userinfoEnd < 0 {
		return rawURL
	}
	return rawURL[:authorityStart] + rawURL[authorityStart+userinfoEnd+1:]
}

func (e *fireFlyTransportError) Error() string {
	if e == nil {
		return ""
	}
	return e.message
}

func (e *fireFlyTransportError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func (e *fireFlyTransportError) ProxyPoolNetworkError() bool {
	return e != nil
}

func closeFireFlyResponseBody(resp *http.Response) {
	if resp == nil || resp.Body == nil {
		return
	}
	_ = resp.Body.Close()
}

func cloneFireFlyResponseHeader(resp *http.Response) http.Header {
	if resp == nil {
		return nil
	}
	return cloneHTTPHeader(resp.Header)
}

func readFireFlyLimitedResponse(r io.Reader, limit int64) ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("firefly response body is required")
	}
	if limit <= 0 {
		limit = fireFlyReadLimit
	}
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("firefly response too large: limit %d bytes", limit)
	}
	return body, nil
}

func resolveFireFlyClientSettings(settings *FireFlySettings) *FireFlySettings {
	base := defaultFireFlySettings()
	if settings == nil {
		return base
	}
	if value := strings.TrimSpace(settings.BaseURL); value != "" {
		base.BaseURL = value
	}
	if value := strings.TrimSpace(settings.IMSTokenURL); value != "" {
		base.IMSTokenURL = value
	}
	if value := strings.TrimSpace(settings.ClientID); value != "" {
		base.ClientID = value
	}
	if value := strings.TrimSpace(settings.Origin); value != "" {
		base.Origin = value
	}
	if value := strings.TrimSpace(settings.Referer); value != "" {
		base.Referer = value
	}
	if value := strings.TrimSpace(settings.UserAgent); value != "" {
		base.UserAgent = value
	}
	if value := strings.TrimSpace(settings.TokenScope); value != "" {
		base.TokenScope = value
	}
	if value := strings.TrimSpace(settings.FeatureAuthProfileURL); value != "" {
		base.FeatureAuthProfileURL = value
	}
	if value := strings.TrimSpace(settings.IMSValidateTokenURL); value != "" {
		base.IMSValidateTokenURL = value
	}
	if value := strings.TrimSpace(settings.GeneratePath); value != "" {
		base.GeneratePath = value
	}
	if value := strings.TrimSpace(settings.UploadImagePath); value != "" {
		base.UploadImagePath = value
	}
	if settings.PollAttempts > 0 {
		base.PollAttempts = settings.PollAttempts
	}
	if settings.PollIntervalSeconds >= 0 {
		base.PollIntervalSeconds = settings.PollIntervalSeconds
	}
	if settings.DeviceTTLSeconds > 0 {
		base.DeviceTTLSeconds = settings.DeviceTTLSeconds
	}
	if value := strings.TrimSpace(settings.DefaultModelID); value != "" {
		base.DefaultModelID = value
	}
	if value := strings.TrimSpace(settings.DefaultModelVersion); value != "" || settings.DefaultModelVersion == "" {
		base.DefaultModelVersion = value
	}
	base.SessionPoolMode = normalizeFireFlySessionPoolMode(settings.SessionPoolMode)
	base.SessionWarmPoolEnabled = settings.SessionWarmPoolEnabled
	if settings.SessionWarmPoolTargetReady >= 0 {
		base.SessionWarmPoolTargetReady = settings.SessionWarmPoolTargetReady
	}
	if settings.SessionWarmPoolLowWatermark >= 0 {
		base.SessionWarmPoolLowWatermark = settings.SessionWarmPoolLowWatermark
	}
	if settings.SessionWarmPoolPerProxyTarget > 0 {
		base.SessionWarmPoolPerProxyTarget = settings.SessionWarmPoolPerProxyTarget
	}
	if settings.SessionWarmPoolRefillBatchSize > 0 {
		base.SessionWarmPoolRefillBatchSize = settings.SessionWarmPoolRefillBatchSize
	}
	if settings.SessionWarmPoolRefillIntervalSeconds > 0 {
		base.SessionWarmPoolRefillIntervalSeconds = settings.SessionWarmPoolRefillIntervalSeconds
	}
	if settings.SessionWarmPoolProxyCooldownSeconds > 0 {
		base.SessionWarmPoolProxyCooldownSeconds = settings.SessionWarmPoolProxyCooldownSeconds
	}
	if settings.Session429Switches >= 0 && settings.Session429Switches <= 10 {
		base.Session429Switches = settings.Session429Switches
	}
	if settings.ReferenceDownloadRetries > 0 && settings.ReferenceDownloadRetries <= 10 {
		base.ReferenceDownloadRetries = settings.ReferenceDownloadRetries
	}
	if settings.ResultDownloadRetries > 0 && settings.ResultDownloadRetries <= 10 {
		base.ResultDownloadRetries = settings.ResultDownloadRetries
	}
	if mappings := normalizeFireFlyModelMappings(settings.ModelMappings); len(mappings) > 0 {
		base.ModelMappings = mappings
	}
	return base
}

func fireFlyEndpointURL(baseURL, endpoint string) string {
	resolved, err := ResolveFireFlyEndpointURL(baseURL, endpoint)
	if err != nil {
		return strings.TrimSpace(endpoint)
	}
	return resolved
}

func fireFlyEndpointPath(endpoint string) string {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed == nil || parsed.Path == "" {
		return "/"
	}
	if !strings.HasPrefix(parsed.Path, "/") {
		return "/" + strings.TrimLeft(parsed.Path, "/")
	}
	return parsed.Path
}

func fireFlyBrowserVersionFromUserAgent(userAgent string) fireFlyBrowserVersion {
	version := fireFlyBrowserVersion{
		Full:  fireFlyBrowserFullVersionFallback,
		Major: fireFlyBrowserMajorVersionFallback,
	}
	matches := fireFlyBrowserVersionPattern.FindStringSubmatch(strings.TrimSpace(userAgent))
	if len(matches) < 2 {
		return version
	}
	full := strings.TrimSpace(matches[1])
	major, _, _ := strings.Cut(full, ".")
	if full == "" || major == "" {
		return version
	}
	version.Full = full
	version.Major = major
	return version
}

func fireFlySecCHUA(userAgent string) string {
	version := fireFlyBrowserVersionFromUserAgent(userAgent)
	return fmt.Sprintf(`"Chromium";v="%s", "Google Chrome";v="%s", "Not_A Brand";v="99"`, version.Major, version.Major)
}

func setFireFlyCommonHeaders(header http.Header, settings *FireFlySettings) {
	resolved := resolveFireFlyClientSettings(settings)
	header.Set("User-Agent", resolved.UserAgent)
	header.Set("Origin", resolved.Origin)
	header.Set("Referer", resolved.Referer)
	header.Set("Accept", "*/*")
}

func setFireFlyImageIdentityHeaders(header http.Header, account *Account, token, arp string, settings *FireFlySettings) {
	setFireFlyAuthHeaders(header, token, arp, settings)
	if account.IsFireFlyAdobe() {
		header.Set("X-Api-Key", "clio-playground-web")
		header.Del("X-Arp-Session-Id")
		header.Del("Cookie")
	}
}

func setFireFlyAuthHeaders(header http.Header, token, arp string, settings *FireFlySettings) {
	resolved := resolveFireFlyClientSettings(settings)
	header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	header.Set("X-Api-Key", resolved.ClientID)
	if strings.TrimSpace(arp) != "" {
		header.Set("X-Arp-Session-Id", strings.TrimSpace(arp))
	}
}

func newFireFlyIMSValidateTokenRequest(ctx context.Context, token, cookieHeader string, settings *FireFlySettings) (*http.Request, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	resolved := resolveFireFlyClientSettings(settings)
	form := url.Values{}
	form.Set("type", "at")
	form.Set("client_id", resolved.ClientID)
	form.Set("token", strings.TrimSpace(token))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, resolved.IMSValidateTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	setFireFlyIMSBrowserFormHeaders(req.Header, "cross-site", resolved)
	if cookieHeader = strings.TrimSpace(cookieHeader); cookieHeader != "" {
		req.Header.Set("Cookie", cookieHeader)
	}
	return req, nil
}

func newFireFlyIMSCheckTokenRefreshRequest(ctx context.Context, cookieHeader string, settings *FireFlySettings) (*http.Request, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	resolved := resolveFireFlyClientSettings(settings)
	form := url.Values{}
	form.Set("client_id", resolved.ClientID)
	form.Set("scope", resolved.TokenScope)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, resolved.IMSTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	setFireFlyIMSBrowserFormHeaders(req.Header, "same-site", resolved)
	req.Header.Set("Cookie", strings.TrimSpace(cookieHeader))
	return req, nil
}

func setFireFlyIMSBrowserFormHeaders(header http.Header, fetchSite string, settings *FireFlySettings) {
	resolved := resolveFireFlyClientSettings(settings)
	header.Set("Accept", "*/*")
	header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8,en-GB;q=0.7,en-US;q=0.6")
	header.Set("Content-Type", "application/x-www-form-urlencoded;charset=UTF-8")
	header.Set("Origin", resolved.Origin)
	header.Set("Referer", resolved.Referer)
	header.Set("Sec-Fetch-Dest", "empty")
	header.Set("Sec-Fetch-Mode", "cors")
	header.Set("Sec-Fetch-Site", fetchSite)
	header.Set("Sec-Ch-Ua", fireFlySecCHUA(resolved.UserAgent))
	header.Set("Sec-Ch-Ua-Mobile", "?0")
	header.Set("Sec-Ch-Ua-Platform", `"Windows"`)
	header.Set("User-Agent", resolved.UserAgent)
}

func newFireFlyFeatureAuthProfileRequest(ctx context.Context, token string, settings *FireFlySettings) (*http.Request, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	resolved := resolveFireFlyClientSettings(settings)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, resolved.FeatureAuthProfileURL, bytes.NewReader(fireFlyFeatureAuthProfilePayload))
	if err != nil {
		return nil, err
	}
	setFireFlyCommonHeaders(req.Header, resolved)
	setFireFlyAuthHeaders(req.Header, token, "", resolved)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Pragma", "no-cache")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8,en-GB;q=0.7,en-US;q=0.6")
	req.Header.Set("X-Request-Id", fmt.Sprintf("firefly-probe-%d", time.Now().UnixNano()))
	return req, nil
}

func isFireFlyAdobeAuthenticationError(err error) bool {
	if cause := fireFlyImageSubmitTerminalCause(err); cause != nil {
		err = cause
	}
	var upstream *FireFlyImageUpstreamError
	if !errors.As(err, &upstream) {
		return false
	}
	if upstream.StatusCode == http.StatusUnauthorized {
		return true
	}
	if upstream.StatusCode == http.StatusForbidden {
		switch strings.ToLower(strings.TrimSpace(upstream.Code)) {
		case "unauthorized", "unauthenticated", "invalid_token", "token_expired", "invalid_access_token":
			return true
		}
	}
	return false
}

// Match JavaScript slice(0, 256) and TextEncoder's replacement of a lone surrogate.
func fireFlyAdobeNonce(userID, prompt string) string {
	units := utf16.Encode([]rune(prompt))
	if len(units) > 256 {
		units = units[:256]
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(userID+"-"+string(utf16.Decode(units)))))
}

func fireFlyNonce(guestID, prompt string) string {
	runes := []rune(prompt)
	if len(runes) > 256 {
		runes = runes[:256]
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(guestID) + "-" + string(runes)))
	return fmt.Sprintf("%x", sum)
}

func fireFlyPollResponseStillInProgress(resp *FireFlyPollResponse) bool {
	if resp == nil {
		return false
	}
	status := strings.ToLower(strings.TrimSpace(resp.Status))
	switch status {
	case "in_progress", "running", "processing", "queued", fireFlyPollPending:
		return true
	case "succeeded", "success", "done", "completed", "failed", "error":
		return false
	}
	if resp.Progress != nil {
		return true
	}
	if strings.TrimSpace(resp.Links.Result.Href) != "" || strings.TrimSpace(resp.Links.Cancel.Href) != "" {
		return true
	}
	return false
}

func fireFlyPollPresignedURLs(resp *FireFlyPollResponse) []string {
	if resp == nil {
		return nil
	}
	outputs := resp.Outputs
	if len(outputs) == 0 && resp.Result != nil {
		outputs = resp.Result.Outputs
	}
	urls := make([]string, 0, len(outputs))
	for _, output := range outputs {
		if value := strings.TrimSpace(firstNonEmpty(output.PresignedURL, output.URL, output.Image.PresignedURL, output.Image.URL)); value != "" {
			urls = append(urls, value)
		}
	}
	return urls
}

func fireFlyPollError(statusCode int, code, message string, body []byte) error {
	if statusCode <= 0 {
		statusCode = http.StatusBadRequest
	}
	payload := FireFlyImageErrorResponse{ErrorCode: code, Code: code, Message: message, Error: FireFlyImageError{Code: code, Message: message}}
	if len(body) == 0 {
		body, _ = json.Marshal(payload)
	}
	return fireFlyImageUpstreamError(statusCode, nil, body)
}

func fireFlyImageUpstreamError(statusCode int, header http.Header, body []byte) *FireFlyImageUpstreamError {
	category, code, message := classifyFireFlyError(statusCode, body)
	upstreamErr := openAIImagesUpstreamErrorFromHTTP(statusCode, header, body)
	effectiveStatus := statusCode
	if category == FireFlyErrorContentPolicyViolation {
		effectiveStatus = http.StatusBadRequest
		upstreamErr.StatusCode = effectiveStatus
		upstreamErr.ErrorType = "invalid_request_error"
		upstreamErr.Code = "content_policy_violation"
		if strings.TrimSpace(message) != "" {
			upstreamErr.Message = message
		}
	}
	retryable := category != FireFlyErrorContentPolicyViolation && (category == FireFlyErrorRuntime || statusCode >= http.StatusInternalServerError)
	return &FireFlyImageUpstreamError{
		StatusCode: effectiveStatus,
		Header:     cloneHTTPHeader(header),
		Body:       append([]byte(nil), body...),
		Cause:      upstreamErr,
		Category:   category,
		Code:       code,
		Message:    message,
		Retryable:  retryable,
		Failover:   retryable,
	}
}

// FireFlyImageUpstreamError preserves FireFly HTTP error details in the common
// OpenAI Images upstream error shape so handler failover and client error
// formatting can reuse the existing images pipeline.
type FireFlyImageUpstreamError struct {
	StatusCode int
	Header     http.Header
	Body       []byte
	Cause      *OpenAIImagesUpstreamError
	Category   FireFlyErrorCategory
	Code       string
	Message    string
	Retryable  bool
	Failover   bool
}

func (e *FireFlyImageUpstreamError) Error() string {
	if e == nil {
		return "firefly image upstream error"
	}
	parts := []string{"firefly image upstream error"}
	if e.StatusCode > 0 {
		parts = append(parts, fmt.Sprintf("status %d", e.StatusCode))
	}
	if e.Category != "" && e.Category != FireFlyErrorUnknown {
		parts = append(parts, string(e.Category))
	}
	if strings.TrimSpace(e.Code) != "" {
		parts = append(parts, strings.TrimSpace(e.Code))
	}
	if strings.TrimSpace(e.Message) != "" {
		parts = append(parts, strings.TrimSpace(e.Message))
	} else if e.Cause != nil {
		parts = append(parts, e.Cause.Error())
	}
	return strings.Join(parts, ": ")
}

func (e *FireFlyImageUpstreamError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *FireFlyImageUpstreamError) ProxyPoolStatusCode() int {
	if e == nil {
		return 0
	}
	return e.StatusCode
}

func (e *FireFlyImageUpstreamError) ProxyPoolRetryAfter() time.Duration {
	if e == nil {
		return 0
	}
	return retryAfterDurationFromHeader(e.Header)
}

func (e *FireFlyImageUpstreamError) ProxyPoolResponseHeaders() http.Header {
	if e == nil {
		return nil
	}
	return e.Header
}

func fireFlyErrorBodyString(body []byte, paths ...string) string {
	for _, path := range paths {
		result := gjson.GetBytes(body, path)
		if !result.Exists() || result.Type != gjson.String {
			continue
		}
		value := strings.TrimSpace(result.String())
		if value != "" {
			return value
		}
	}
	return ""
}

func isFireFlySessionAuthInvalidError(err error) bool {
	var fireflyErr *FireFlyImageUpstreamError
	if err == nil || !errors.As(err, &fireflyErr) || fireflyErr == nil {
		return false
	}
	if fireflyErr.StatusCode != http.StatusUnauthorized {
		return false
	}
	if fireflyErr.Category == FireFlyErrorUnauthorized {
		return true
	}
	text := strings.ToLower(strings.TrimSpace(strings.Join([]string{
		fireflyErr.Code,
		fireflyErr.Message,
		string(fireflyErr.Body),
		fireflyErr.Error(),
	}, " ")))
	return strings.Contains(text, "oauth token is not valid") ||
		strings.Contains(text, "token is not valid") ||
		strings.Contains(text, "unauthorized")
}

func isFireFlyProbeTokenInvalidError(err error) bool {
	var fireflyErr *FireFlyImageUpstreamError
	if err == nil || !errors.As(err, &fireflyErr) || fireflyErr == nil {
		return false
	}
	if fireflyErr.StatusCode != http.StatusUnauthorized && fireflyErr.StatusCode != http.StatusBadRequest {
		return false
	}
	text := strings.ToLower(strings.TrimSpace(strings.Join([]string{
		fireflyErr.Code,
		fireflyErr.Message,
		string(fireflyErr.Body),
		fireflyErr.Error(),
	}, " ")))
	return strings.Contains(text, "errinvalidoauthtoken") ||
		strings.Contains(text, "invalid_token") ||
		strings.Contains(text, "invalid token") ||
		strings.Contains(text, "invalid oauth token") ||
		strings.Contains(text, "oauth token is not valid") ||
		strings.Contains(text, "token is not valid") ||
		strings.Contains(text, "401013")
}

func fireFlySafetyServiceIsUnavailable(codeLower, messageLower string) bool {
	return (codeLower == "safety_error" || strings.Contains(messageLower, "safety service")) &&
		(strings.Contains(messageLower, "unavailable") || strings.Contains(messageLower, "temporarily unavailable"))
}

func fireFlyErrorIsContentPolicyViolation(statusCode int, codeLower, messageLower string) bool {
	switch strings.TrimSpace(codeLower) {
	case "image_unsafe", "content_policy_violation":
		return true
	case "safety_error":
		return statusCode < http.StatusInternalServerError &&
			!strings.Contains(messageLower, "unavailable") &&
			!strings.Contains(messageLower, "temporarily unavailable")
	case "runtime_error", "unauthorized", "quota_exceeded", "rate_limit_exceeded", "invalid_usage", "taste_exhausted":
		return false
	}
	switch strings.TrimSpace(messageLower) {
	case "unsafe image", "unsafe images", "unsafe content":
		return true
	}
	return strings.Contains(messageLower, "image_unsafe") ||
		strings.Contains(messageLower, "generated images appear to be unsafe") ||
		strings.Contains(messageLower, "generated image appears to be unsafe") ||
		strings.Contains(messageLower, "image was deemed unsafe") ||
		strings.Contains(messageLower, "images were deemed unsafe") ||
		strings.Contains(messageLower, "content policy violation") ||
		strings.Contains(messageLower, "rejected by content policy") ||
		strings.Contains(messageLower, "blocked by content policy") ||
		strings.Contains(messageLower, "violates our content policy")
}

func classifyFireFlyError(statusCode int, body []byte) (FireFlyErrorCategory, string, string) {
	var payload FireFlyImageErrorResponse
	_ = json.Unmarshal(body, &payload)
	code := firstNonEmpty(payload.ErrorCode, payload.Code, payload.Error.Code, payload.Error.Type, fireFlyErrorBodyString(body, "error_code", "code", "error.code", "error.type", "error.error_code", "errors.0.code", "errors.0.type", "errors.0.error_code", "error.errors.0.code", "error.errors.0.type", "detail.code", "detail.error.code", "details.0.code", "reason"))
	message := firstNonEmpty(payload.Message, payload.Error.Message, fireFlyErrorBodyString(body, "error_description", "message", "error.message", "detail.message", "detail.error.message", "details.0.message", "error.detail.message", "error.details.0.message", "errors.0.message", "errors.0.detail", "errors.0.description", "error.errors.0.message", "error.errors.0.detail", "error_description", "detail", "error.detail", "title", "error.title", "reason", "error"))
	codeLower := strings.ToLower(strings.TrimSpace(code))
	messageLower := strings.ToLower(strings.TrimSpace(message))
	switch {
	case codeLower == "taste_exhausted" || strings.Contains(messageLower, "taste_exhausted"):
		return FireFlyErrorTasteExhausted, code, message
	case codeLower == "invalid_usage" || strings.Contains(messageLower, "invalid_usage"):
		return FireFlyErrorInvalidUsage, code, message
	case statusCode == http.StatusUnauthorized || codeLower == "unauthorized" || strings.Contains(messageLower, "unauthorized"):
		if code == "" {
			code = "unauthorized"
		}
		return FireFlyErrorUnauthorized, code, message
	case codeLower == "quota_exceeded" || codeLower == "rate_limit_exceeded" || statusCode == http.StatusTooManyRequests:
		return FireFlyErrorQuotaExceeded, code, message
	case fireFlyErrorIsContentPolicyViolation(statusCode, codeLower, messageLower):
		return FireFlyErrorContentPolicyViolation, "content_policy_violation", message
	case codeLower == "runtime_error" || fireFlySafetyServiceIsUnavailable(codeLower, messageLower) || statusCode >= http.StatusInternalServerError:
		if code == "" && statusCode >= http.StatusInternalServerError {
			code = "runtime_error"
		}
		return FireFlyErrorRuntime, code, message
	case statusCode == http.StatusBadRequest:
		return FireFlyErrorBadRequest, code, message
	default:
		return FireFlyErrorUnknown, code, message
	}
}

func fireFlyErrorIsRetryable(err error) bool {
	var fireflyErr *FireFlyImageUpstreamError
	if err == nil || !errors.As(err, &fireflyErr) || fireflyErr == nil {
		return false
	}
	return fireflyErr.Retryable
}

func fireFlyDownloadArtifactErrorIsRetryable(err error) bool {
	if err == nil {
		return false
	}
	if _, ok := AsUpstreamResponseHeaderTimeoutError(err); ok {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if fireFlyErrorIsRetryable(err) {
		return true
	}
	var transportErr *fireFlyTransportError
	if errors.As(err, &transportErr) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && (netErr.Timeout() || netErr.Temporary()) {
		return true
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "connection reset") ||
		strings.Contains(message, "unexpected eof") ||
		strings.Contains(message, "broken pipe")
}

func fireFlyDownloadArtifactContextError(ctx context.Context, err error) error {
	if _, ok := AsUpstreamResponseHeaderTimeoutError(err); ok {
		return nil
	}
	if ctx != nil {
		return ctx.Err()
	}
	return nil
}

func fireFlyAccountProxyURL(account *Account) string {
	if account == nil || account.ProxyID == nil || account.Proxy == nil {
		return ""
	}
	return account.Proxy.URL()
}

func sanitizeFireFlyImageUpstreamError(err error) string {
	if err == nil {
		return ""
	}
	var transportErr *fireFlyTransportError
	if errors.As(err, &transportErr) && transportErr != nil && transportErr.message != "" {
		return transportErr.message
	}
	var upstreamErr *FireFlyImageUpstreamError
	if errors.As(err, &upstreamErr) && upstreamErr != nil {
		message := strings.TrimSpace(upstreamErr.Message)
		if message == "" && upstreamErr.Cause != nil {
			message = strings.TrimSpace(upstreamErr.Cause.Message)
		}
		if message == "" {
			message = http.StatusText(upstreamErr.StatusCode)
		}
		return sanitizeFireFlyImageUpstreamErrorMessage(message)
	}
	if message, ok := fireFlyTypedTLSErrorMessage(err); ok {
		return message
	}
	var requestErr *url.Error
	if errors.As(err, &requestErr) && requestErr != nil {
		return joinFireFlyErrorOperation(requestErr.Op, sanitizeFireFlyImageUpstreamErrorCause(requestErr.Err))
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr != nil {
		return sanitizeFireFlyDNSError(dnsErr)
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr != nil {
		return sanitizeFireFlyImageUpstreamErrorMessage(opErr.Error())
	}
	var syscallErr *os.SyscallError
	if errors.As(err, &syscallErr) && syscallErr != nil {
		return joinFireFlyErrorOperation(syscallErr.Syscall, sanitizeFireFlyImageUpstreamErrorMessage(syscallErr.Err.Error()))
	}
	return sanitizeFireFlyImageUpstreamErrorMessage(err.Error())
}

func sanitizeFireFlyImageUpstreamErrorCause(err error) string {
	if err == nil {
		return ""
	}
	if message, ok := fireFlyTypedTLSErrorMessage(err); ok {
		return message
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr != nil {
		return sanitizeFireFlyDNSError(dnsErr)
	}
	return sanitizeFireFlyImageUpstreamErrorMessage(err.Error())
}

func sanitizeFireFlyDNSError(err *net.DNSError) string {
	if err == nil {
		return "DNS lookup failed"
	}
	detail := sanitizeFireFlyImageUpstreamErrorMessage(err.Err)
	if err.IsTimeout || err.IsTemporary {
		return joinFireFlyErrorOperation("DNS lookup", firstNonEmpty(detail, "temporary failure"))
	}
	return joinFireFlyErrorOperation("DNS lookup", firstNonEmpty(detail, "failed"))
}

func fireFlyTypedTLSErrorMessage(err error) (string, bool) {
	var certVerificationErr *tls.CertificateVerificationError
	if errors.As(err, &certVerificationErr) {
		return "TLS certificate verification failed", true
	}
	var hostnameErr x509.HostnameError
	if errors.As(err, &hostnameErr) {
		return "TLS certificate hostname verification failed", true
	}
	var unknownAuthorityErr x509.UnknownAuthorityError
	if errors.As(err, &unknownAuthorityErr) {
		return "TLS certificate authority verification failed", true
	}
	var certificateInvalidErr x509.CertificateInvalidError
	if errors.As(err, &certificateInvalidErr) {
		return "TLS certificate validation failed", true
	}
	var recordHeaderErr tls.RecordHeaderError
	if errors.As(err, &recordHeaderErr) {
		return "TLS protocol error", true
	}
	return "", false
}

func joinFireFlyErrorOperation(operation, detail string) string {
	operation = strings.TrimSpace(operation)
	detail = strings.TrimSpace(detail)
	if operation == "" {
		return detail
	}
	if detail == "" {
		return operation
	}
	return operation + ": " + detail
}

func sanitizeFireFlyImageUpstreamErrorMessage(message string) string {
	message = strings.TrimSpace(sanitizeUpstreamErrorMessage(message))
	if message == "" {
		return ""
	}
	message = fireFlyErrorBearerPattern.ReplaceAllString(message, "Bearer [redacted]")
	message = fireFlyErrorSecretAssignmentPattern.ReplaceAllString(message, `$1[redacted]`)
	message = fireFlyErrorNetOpSocketPattern.ReplaceAllString(message, `$1: `)
	message = fireFlyErrorURLPattern.ReplaceAllString(message, "[redacted URL]")
	message = fireFlyErrorUserInfoPattern.ReplaceAllString(message, "[redacted userinfo]")
	message = fireFlyErrorProxyEndpointPattern.ReplaceAllString(message, `$1[redacted endpoint]`)
	message = fireFlyErrorTCPArrowPattern.ReplaceAllString(message, "tcp [redacted address]")
	message = fireFlyErrorIPv6SocketPattern.ReplaceAllString(message, "[redacted address]")
	message = fireFlyErrorIPv4SocketPattern.ReplaceAllString(message, "[redacted address]")
	message = redactFireFlyBareIPv6Addresses(message)
	message = fireFlyErrorBareIPv4Pattern.ReplaceAllString(message, "[redacted address]")
	message = fireFlyErrorQuotedPathPattern.ReplaceAllString(message, `"[redacted path]"`)
	message = fireFlyErrorAbsolutePathPattern.ReplaceAllString(message, `$1[redacted path]`)
	message = fireFlyErrorWindowsPathPattern.ReplaceAllString(message, "[redacted path]")
	message = fireFlyErrorHostSocketPattern.ReplaceAllString(message, "[redacted address]")
	return strings.Join(strings.Fields(message), " ")
}

func redactFireFlyBareIPv6Addresses(message string) string {
	return fireFlyErrorBareIPv6Pattern.ReplaceAllStringFunc(message, func(candidate string) string {
		address := strings.Trim(candidate, "[]")
		if zoneIndex := strings.LastIndexByte(address, '%'); zoneIndex >= 0 {
			address = address[:zoneIndex]
		}
		if net.ParseIP(address) == nil {
			return candidate
		}
		return "[redacted address]"
	})
}

func redactURLUserInfoInString(message string) string {
	fields := strings.Fields(message)
	for i, field := range fields {
		trimmed := strings.TrimRight(field, ",;.)]}")
		if !strings.Contains(trimmed, "://") || !strings.Contains(trimmed, "@") {
			continue
		}
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed == nil || parsed.User == nil {
			continue
		}
		redacted := *parsed
		_, hasPassword := parsed.User.Password()
		redacted.User = nil
		replacement := "://***@"
		if hasPassword {
			replacement = "://***:***@"
		}
		fields[i] = strings.Replace(field, trimmed, strings.Replace(redacted.String(), "://", replacement, 1), 1)
	}
	return strings.Join(fields, " ")
}

func isFireFlyRouteSubmitRetryableError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if _, ok := AsUpstreamResponseHeaderTimeoutError(err); ok {
		return false
	}
	var upstreamErr *FireFlyImageUpstreamError
	if errors.As(err, &upstreamErr) && upstreamErr != nil {
		return upstreamErr.StatusCode >= http.StatusInternalServerError && upstreamErr.StatusCode <= 599
	}
	if !isFireFlySafeSubmitEstablishmentError(err) {
		return false
	}
	var certVerificationErr *tls.CertificateVerificationError
	var hostnameErr x509.HostnameError
	var unknownAuthorityErr x509.UnknownAuthorityError
	var certificateInvalidErr x509.CertificateInvalidError
	var recordHeaderErr tls.RecordHeaderError
	if errors.As(err, &certVerificationErr) || errors.As(err, &hostnameErr) || errors.As(err, &unknownAuthorityErr) || errors.As(err, &certificateInvalidErr) || errors.As(err, &recordHeaderErr) {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr != nil {
		return dnsErr.IsTimeout || dnsErr.IsTemporary
	}
	message := strings.ToLower(strings.TrimSpace(err.Error()))
	if strings.Contains(message, "proxy authentication") || strings.Contains(message, "proxy auth") || strings.Contains(message, "407 proxy") || strings.Contains(message, "invalid proxy") || strings.Contains(message, "unsupported proxy") {
		return false
	}
	if strings.Contains(message, "tls handshake") || strings.Contains(message, "handshake") {
		return strings.Contains(message, "connection reset") || strings.Contains(message, "reset by peer") || strings.Contains(message, "timeout") || strings.Contains(message, "timed out") || strings.Contains(message, "connection refused")
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr != nil {
		op := strings.ToLower(strings.TrimSpace(opErr.Op))
		if op != "dial" && op != "connect" {
			return false
		}
		if opErr.Timeout() {
			return true
		}
		var errno syscall.Errno
		if errors.As(opErr, &errno) {
			switch errno {
			case syscall.ECONNRESET, syscall.ECONNABORTED, syscall.ECONNREFUSED, syscall.ENETRESET, syscall.ENETUNREACH, syscall.EHOSTUNREACH:
				return true
			}
		}
	}
	return (strings.Contains(message, "dial") || strings.Contains(message, "connect")) &&
		(strings.Contains(message, "timeout") || strings.Contains(message, "timed out") || strings.Contains(message, "connection refused") || strings.Contains(message, "network is unreachable") || strings.Contains(message, "no route to host"))
}

func isFireFlySafeSubmitEstablishmentError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return false
	}
	if _, ok := AsUpstreamResponseHeaderTimeoutError(err); ok {
		return false
	}
	var upstreamErr *FireFlyImageUpstreamError
	if errors.As(err, &upstreamErr) && upstreamErr != nil {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr != nil {
		return true
	}
	var certVerificationErr *tls.CertificateVerificationError
	var hostnameErr x509.HostnameError
	var unknownAuthorityErr x509.UnknownAuthorityError
	var certificateInvalidErr x509.CertificateInvalidError
	var recordHeaderErr tls.RecordHeaderError
	if errors.As(err, &certVerificationErr) || errors.As(err, &hostnameErr) || errors.As(err, &unknownAuthorityErr) || errors.As(err, &certificateInvalidErr) || errors.As(err, &recordHeaderErr) {
		return true
	}
	var requestErr *url.Error
	if errors.As(err, &requestErr) && requestErr != nil {
		op := strings.ToLower(strings.TrimSpace(requestErr.Op))
		if strings.Contains(op, "parse") || strings.Contains(op, "validat") {
			return false
		}
		if strings.Contains(op, "proxy") {
			return true
		}
	}
	message := strings.ToLower(strings.TrimSpace(err.Error()))
	if strings.Contains(message, "tls handshake") || strings.Contains(message, "handshake") {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr != nil {
		op := strings.ToLower(strings.TrimSpace(opErr.Op))
		return op == "dial" || op == "connect"
	}
	return strings.Contains(message, "dial tcp") || strings.Contains(message, "dial udp") || strings.Contains(message, "proxyconnect")
}
