package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func adobeTestToken(t *testing.T, claims map[string]any) string {
	t.Helper()
	data, err := json.Marshal(claims)
	require.NoError(t, err)
	return "e30." + base64.RawURLEncoding.EncodeToString(data) + ".test"
}

func TestFireFlyAdobeCookieInput(t *testing.T) {
	for _, raw := range []string{"", "Cookie:", "a=b\r\nx=y", "GET / HTTP/1.1", "{}", "a=b; a=c", "a", "a=b; Authorization: token", "a=" + strings.Repeat("x", 32<<10)} {
		_, err := NormalizeFireFlyCookie(raw)
		require.ErrorIs(t, err, ErrFireFlyAdobeInvalidCookie)
	}
	cookie, err := NormalizeFireFlyCookie(" Cookie: sid=abc; ims_sid=xyz ")
	require.NoError(t, err)
	require.Equal(t, "sid=abc; ims_sid=xyz", cookie)
	_, err = NormalizeFireFlyAccountCredentials(map[string]any{"auth_mode": "adobe", "cookie_header": "sid=x", "access_token": "forged"}, true)
	require.Error(t, err)
	_, err = NormalizeFireFlyAccountCredentials(map[string]any{"auth_mode": "adobe", "anonymous_credential_count": 8}, true)
	require.Error(t, err)
	anonymous, err := NormalizeFireFlyAccountCredentials(map[string]any{"auth_mode": "anonymous", "anonymous_credential_count": 8}, true)
	require.NoError(t, err)
	require.Equal(t, int64(8), anonymous["anonymous_credential_count"])
}

func TestFireFlyAdobeTokenContract(t *testing.T) {
	now := time.Now()
	for _, claims := range []map[string]any{
		{"user_id": "person"}, {"user_id": "person", "exp": now.Unix()}, {"user_id": "person", "exp": now.Add(120 * time.Second).Unix()},
		{"user_id": "person", "exp": "9999999999"}, {"exp": now.Add(time.Hour).Unix()},
		{"user_id": "person@GuestID", "exp": now.Add(time.Hour).Unix()},
		{"user_id": "person", "sub": "guest@GuestID", "exp": now.Add(time.Hour).Unix()},
	} {
		_, err := fireFlyAdobeTokenIdentity(adobeTestToken(t, claims), now)
		require.Error(t, err)
	}
	for _, key := range []string{"user_id", "aa_id", "sub"} {
		identity, err := fireFlyAdobeTokenIdentity(adobeTestToken(t, map[string]any{key: "original-id", "exp": now.Add(time.Hour).Unix()}), now)
		require.NoError(t, err)
		require.Equal(t, "original-id", identity.UserID)
	}
}

type adobeRoundTripper func(*http.Request) (*http.Response, error)

func (f adobeRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFireFlyAdobeIMSIsolationAndRotation(t *testing.T) {
	s := NewFireFlyAdobeAuthService(nil, nil, nil)
	token := adobeTestToken(t, map[string]any{"user_id": "person@AdobeID", "exp": time.Now().Add(time.Hour).Unix()})
	var jars []http.CookieJar
	s.newSession = func(proxy string, cfg fireFlyBrowserExecutorConfig, jar http.CookieJar) (fireFlyBrowserSession, error) {
		require.Empty(t, proxy)
		require.Equal(t, []string{fireFlyAdobeIMSURL}, cfg.initialURLs)
		jars = append(jars, jar)
		client := &http.Client{Jar: jar, Transport: adobeRoundTripper(func(req *http.Request) (*http.Response, error) {
			require.Equal(t, fireFlyAdobeIMSURL, req.URL.String())
			require.Equal(t, http.MethodPost, req.Method)
			require.Equal(t, "ims_sid=old; remove=yes", req.Header.Get("Cookie"))
			require.Empty(t, req.Header.Get("Authorization"))
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.NotContains(t, string(body), "guest_allowed")
			require.NotContains(t, string(body), "fingerprint")
			return &http.Response{StatusCode: 200, Header: http.Header{"Set-Cookie": []string{"ims_sid=new; Path=/; Secure", "remove=; Path=/; Max-Age=0", "alien=no; Domain=example.com; Path=/"}}, Body: io.NopCloser(strings.NewReader(`{"access_token":"` + token + `"}`)), Request: req}, nil
		})}
		return &fireFlyBrowserSessionStub{httpClient: client, jar: jar}, nil
	}
	for range 2 {
		creds, err := s.ValidateCookie(context.Background(), "ims_sid=old; remove=yes", nil)
		require.NoError(t, err)
		require.Equal(t, "ims_sid=new", creds["cookie_header"])
		require.Equal(t, "person@AdobeID", creds["adobe_user_id"])
	}
	require.NotSame(t, jars[0], jars[1])
}

func TestFireFlyAdobeIMSRejectsRedirectAndRedactsErrors(t *testing.T) {
	for _, test := range []struct {
		status int
		body   string
		want   error
	}{
		{302, "secret", ErrFireFlyAdobeContract}, {401, "secret", ErrFireFlyAdobeReauth}, {403, "secret", ErrFireFlyAdobeTemporary}, {429, "secret", ErrFireFlyAdobeTemporary}, {500, "secret", ErrFireFlyAdobeTemporary},
		{200, `{"error":"invalid_credentials","error_description":"secret"}`, ErrFireFlyAdobeReauth}, {200, `{"access_token":"secret"}`, ErrFireFlyAdobeContract},
	} {
		s := NewFireFlyAdobeAuthService(nil, nil, nil)
		requests := 0
		s.newSession = func(_ string, _ fireFlyBrowserExecutorConfig, jar http.CookieJar) (fireFlyBrowserSession, error) {
			return &fireFlyBrowserSessionStub{httpClient: &http.Client{Jar: jar, Transport: adobeRoundTripper(func(req *http.Request) (*http.Response, error) {
				requests++
				return &http.Response{StatusCode: test.status, Header: http.Header{"Location": []string{"https://evil.example/"}}, Body: io.NopCloser(strings.NewReader(test.body)), Request: req}, nil
			})}}, nil
		}
		_, err := s.ValidateCookie(context.Background(), "ims_sid=secret", nil)
		require.ErrorIs(t, err, test.want)
		require.NotContains(t, err.Error(), "secret")
		require.Equal(t, 1, requests)
	}
}

type adobeAuthRepo struct {
	AccountRepository
	mu        sync.Mutex
	account   *Account
	casCalls  int
	rejectCAS bool
}

func (r *adobeAuthRepo) GetByID(_ context.Context, _ int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.account == nil {
		return nil, ErrAccountNotFound
	}
	a := *r.account
	a.Credentials = maps.Clone(a.Credentials)
	return &a, nil
}
func (r *adobeAuthRepo) UpdateFireFlyCredentialsIfUnchanged(_ context.Context, _ int64, expected map[string]any, proxy *int64, credentials map[string]any) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.casCalls++
	if r.rejectCAS || r.account == nil || !reflect.DeepEqual(expected, r.account.Credentials) || !sameFireFlyProxy(proxy, r.account.ProxyID) {
		return false, nil
	}
	r.account.Credentials = maps.Clone(credentials)
	return true, nil
}
func adobeTestAccount() *Account {
	return &Account{ID: 17, Platform: PlatformOpenAI, Type: AccountTypeFireFly, Status: "inactive", Credentials: map[string]any{"auth_mode": "adobe", "cookie_header": "ims_sid=old", "auth_status": "valid"}}
}
func adobeTestCredentials() map[string]any {
	return map[string]any{"auth_mode": "adobe", "cookie_header": "ims_sid=rotated", "access_token": "token", "adobe_user_id": "user", "expires_at": "9999999999", "auth_status": "valid"}
}

func TestFireFlyAdobeRefreshSingleflightAndWaiterCancellation(t *testing.T) {
	repo := &adobeAuthRepo{account: adobeTestAccount()}
	s := NewFireFlyAdobeAuthService(repo, nil, nil)
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	s.exchange = func(ctx context.Context, _ string, _ *Proxy) (map[string]any, error) {
		calls.Add(1)
		close(started)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return adobeTestCredentials(), nil
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() { _, err := s.EnsureIdentity(ctx, 17, false); first <- err }()
	<-started
	cancel()
	require.ErrorIs(t, <-first, context.Canceled)
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			identity, err := s.EnsureIdentity(context.Background(), 17, false)
			require.NoError(t, err)
			if identity != nil {
				require.Equal(t, "user", identity.UserID)
			}
		}()
	}
	close(release)
	wg.Wait()
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, 1, repo.casCalls)
	require.Equal(t, "inactive", repo.account.Status)
	// A new service instance reuses persisted identity without IMS.
	restarted := NewFireFlyAdobeAuthService(repo, nil, nil)
	restarted.exchange = func(context.Context, string, *Proxy) (map[string]any, error) {
		t.Fatal("unexpected exchange")
		return nil, nil
	}
	_, err := restarted.EnsureIdentity(context.Background(), 17, false)
	require.NoError(t, err)
}

func TestFireFlyAdobeRefreshCASAndFailureState(t *testing.T) {
	t.Run("replacement wins", func(t *testing.T) {
		repo := &adobeAuthRepo{account: adobeTestAccount()}
		s := NewFireFlyAdobeAuthService(repo, nil, nil)
		s.exchange = func(context.Context, string, *Proxy) (map[string]any, error) {
			repo.mu.Lock()
			repo.account.Credentials = adobeTestCredentials()
			repo.account.Credentials["adobe_user_id"] = "replacement"
			repo.mu.Unlock()
			return adobeTestCredentials(), nil
		}
		identity, err := s.EnsureIdentity(context.Background(), 17, true)
		require.NoError(t, err)
		require.Equal(t, "replacement", identity.UserID)
	})
	for _, authErr := range []error{ErrFireFlyAdobeReauth, ErrFireFlyAdobeTemporary} {
		repo := &adobeAuthRepo{account: adobeTestAccount()}
		s := NewFireFlyAdobeAuthService(repo, nil, nil)
		s.exchange = func(context.Context, string, *Proxy) (map[string]any, error) { return nil, authErr }
		_, err := s.EnsureIdentity(context.Background(), 17, true)
		require.ErrorIs(t, err, authErr)
		require.Equal(t, "ims_sid=old", repo.account.GetCredential("cookie_header"))
		require.Equal(t, "inactive", repo.account.Status)
		if errors.Is(authErr, ErrFireFlyAdobeReauth) {
			require.Equal(t, "needs_reauth", repo.account.GetCredential("auth_status"))
		} else {
			require.Equal(t, 0, repo.casCalls)
		}
	}
}

type adobeLockStub struct {
	acquired bool
	err      error
	owner    string
	key      string
	released bool
}

func (l *adobeLockStub) TryAcquireLeaderLock(_ context.Context, key, owner string, ttl time.Duration) (bool, error) {
	l.owner = owner
	l.key = key
	if ttl <= fireFlyAdobeRefreshTimeout {
		panic("lock TTL must exceed refresh budget")
	}
	return l.acquired, l.err
}
func (l *adobeLockStub) ReleaseLeaderLock(_ context.Context, key, owner string) error {
	if key != l.key || owner != l.owner || owner == "" {
		panic("lock owner mismatch")
	}
	l.released = true
	return nil
}

func TestFireFlyAdobeRefreshLockOwnershipAndFallback(t *testing.T) {
	for _, test := range []struct {
		name         string
		lock         *adobeLockStub
		wantExchange bool
	}{
		{"owner", &adobeLockStub{acquired: true}, true},
		{"unavailable", &adobeLockStub{err: errors.New("Redis unavailable")}, true},
		{"peer owns lock", &adobeLockStub{}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			repo := &adobeAuthRepo{account: adobeTestAccount()}
			s := NewFireFlyAdobeAuthService(repo, nil, test.lock)
			calls := 0
			s.exchange = func(context.Context, string, *Proxy) (map[string]any, error) {
				calls++
				return adobeTestCredentials(), nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			_, err := s.refresh(ctx, 17, true)
			if test.wantExchange {
				require.NoError(t, err)
				require.Equal(t, 1, calls)
			} else {
				require.ErrorIs(t, err, ErrFireFlyAdobeTemporary)
				require.Zero(t, calls)
			}
			require.Equal(t, test.lock.acquired, test.lock.released)
		})
	}
}

func TestFireFlyAdobeCannotAcquireAnonymousSession(t *testing.T) {
	pool := NewFireFlyAnonymousPool()
	_, err := pool.Acquire(adobeTestAccount(), nil)
	require.Error(t, err)
	_, err = pool.AcquireSessionWithProxyURL(context.Background(), adobeTestAccount(), nil, "", func(context.Context, *FireFlyAnonymousDevice, int, string) (*FireFlyAnonymousSession, error) {
		t.Fatal("anonymous mint invoked")
		return nil, nil
	})
	require.Error(t, err)
}
