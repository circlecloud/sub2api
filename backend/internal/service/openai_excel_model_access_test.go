package service

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

func excelDiscoveryAccount(id int64, kind, plan string) *Account {
	return &Account{ID: id, Name: "Excel", Platform: PlatformOpenAI, Type: kind, Status: StatusActive, Credentials: map[string]any{
		"access_token": "excel-token", "client_id": openai.ExcelWebOAuthClientID, "chatgpt_account_id": "excel-account", "plan_type": plan,
	}}
}

type excelDiscoveryOAuthSource struct {
	name, kind, clientID string
}

func excelDiscoveryOAuthSources() []excelDiscoveryOAuthSource {
	return []excelDiscoveryOAuthSource{
		{"platform", AccountTypeWeb, openai.WebOAuthClientID},
		{"codex", AccountTypeOAuth, openai.ClientID},
		{"chatgpt web", AccountTypeWeb, openai.ChatGPTWebOAuthClientID},
		{"excel", AccountTypeWeb, openai.ExcelWebOAuthClientID},
	}
}

type excelDiscoveryRefreshRepo struct {
	AccountRepository
	account     *Account
	parentIDs   []int64
	updateIDs   []int64
	disabledIDs []int64
	updates     int
}

func (r *excelDiscoveryRefreshRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	r.parentIDs = append(r.parentIDs, id)
	return r.account, nil
}
func (r *excelDiscoveryRefreshRepo) Update(ctx context.Context, account *Account) error {
	if account == nil || r.account == nil || account.ID != r.account.ID {
		return ErrAccountNotFound
	}
	*r.account = *account
	return r.UpdateCredentials(ctx, account.ID, shallowCopyMap(account.Credentials))
}
func (r *excelDiscoveryRefreshRepo) UpdateCredentials(_ context.Context, id int64, credentials map[string]any) error {
	r.updates++
	r.updateIDs = append(r.updateIDs, id)
	r.account.Credentials = credentials
	return nil
}
func (r *excelDiscoveryRefreshRepo) UpdateOpenAIOAuthCredentialsIfUnchanged(ctx context.Context, id int64, expectedType string, expectedCredentials map[string]any, expectedProxyID *int64, credentials map[string]any) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if r.account == nil || r.account.ID != id || r.account.Platform != PlatformOpenAI ||
		r.account.Type != expectedType || r.account.IsCredentialShadow() ||
		!reflect.DeepEqual(r.account.Credentials, expectedCredentials) ||
		!reflect.DeepEqual(r.account.ProxyID, expectedProxyID) {
		return false, nil
	}
	if err := r.UpdateCredentials(ctx, id, shallowCopyMap(credentials)); err != nil {
		return false, err
	}
	return true, nil
}
func (r *excelDiscoveryRefreshRepo) SetError(_ context.Context, id int64, _ string) error {
	r.disabledIDs = append(r.disabledIDs, id)
	return nil
}

func TestExcelDiscoveryRefreshRepositoryCAS(t *testing.T) {
	for _, wrapped := range []bool{false, true} {
		name := "direct"
		if wrapped {
			name = "resource wrapper"
		}
		t.Run(name, func(t *testing.T) {
			parent, shadow, _ := excelResourceAccounts()
			inner := &excelDiscoveryRefreshRepo{account: parent}
			var repo OpenAIOAuthRefreshSuccessRepository = inner
			if wrapped {
				repo = &excelResourceAccountRepo{AccountRepository: inner, parent: parent, route: shadow}
			}
			assertExcelRefreshRepositoryCAS(t, repo, parent, func() int { return inner.updates })
		})
	}
}

func assertExcelRefreshRepositoryCAS(t *testing.T, repo OpenAIOAuthRefreshSuccessRepository, parent *Account, updates func() int) {
	t.Helper()
	expected := shallowCopyMap(parent.Credentials)
	credentials := shallowCopyMap(expected)
	credentials["access_token"] = "cas-refreshed-token"
	conflictingCredentials := shallowCopyMap(expected)
	conflictingCredentials["access_token"] = "other-token"
	conflictingProxyID := int64(99)
	for _, conflict := range []struct {
		name        string
		credentials map[string]any
		proxyID     *int64
	}{
		{"credentials changed", conflictingCredentials, parent.ProxyID},
		{"proxy changed", expected, &conflictingProxyID},
	} {
		t.Run(conflict.name, func(t *testing.T) {
			applied, err := repo.UpdateOpenAIOAuthCredentialsIfUnchanged(context.Background(), parent.ID, parent.Type, conflict.credentials, conflict.proxyID, credentials)
			require.NoError(t, err)
			require.False(t, applied)
			require.Zero(t, updates())
			require.Equal(t, expected, parent.Credentials)
		})
	}
	applied, err := repo.UpdateOpenAIOAuthCredentialsIfUnchanged(context.Background(), parent.ID, parent.Type, expected, parent.ProxyID, credentials)
	require.NoError(t, err)
	require.True(t, applied)
	require.Equal(t, 1, updates())
	require.Equal(t, credentials, parent.Credentials)
	credentials["access_token"] = "caller-mutated-token"
	require.Equal(t, "cas-refreshed-token", parent.GetCredential("access_token"))
}

type excelDiscoveryRefreshExecutor struct {
	calls        int
	cacheAccount *Account
	clientID     string
}

func (*excelDiscoveryRefreshExecutor) CanRefresh(*Account) bool                  { return true }
func (*excelDiscoveryRefreshExecutor) NeedsRefresh(*Account, time.Duration) bool { return true }
func (e *excelDiscoveryRefreshExecutor) CacheKey(account *Account) string {
	e.cacheAccount = account
	e.clientID = account.GetCredential("client_id")
	return "excel-discovery"
}
func (e *excelDiscoveryRefreshExecutor) Refresh(_ context.Context, a *Account) (map[string]any, error) {
	e.calls++
	credentials := shallowCopyMap(a.Credentials)
	credentials["access_token"] = "fresh-token"
	credentials["expires_at"] = time.Now().Add(time.Hour).Format(time.RFC3339)
	return credentials, nil
}

func TestExcelModelDiscoveryUsesTokenProviderRefresh(t *testing.T) {
	account := excelDiscoveryAccount(1, AccountTypeWeb, "free")
	account.Credentials["refresh_token"] = "refresh-token"
	account.Credentials["expires_at"] = time.Now().Add(-time.Minute).Format(time.RFC3339)
	repo := &excelDiscoveryRefreshRepo{account: account}
	executor := &excelDiscoveryRefreshExecutor{}
	provider := NewOpenAITokenProvider(repo, nil, nil)
	provider.SetRefreshAPI(NewOAuthRefreshAPI(repo, nil), executor)
	svc := &AccountTestService{accountRepo: repo, openAITokenProvider: provider, httpUpstream: &codexModelsHTTPUpstreamStub{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		require.Equal(t, "Bearer fresh-token", req.Header.Get("Authorization"))
		return ordinaryModelsUpstreamResponse(`{"allowed":true,"model_catalog":{"models":[]}}`), nil
	}}}
	_, err := svc.FetchExcelModelCatalog(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, 1, executor.calls)
	require.Equal(t, 1, repo.updates)
}

func TestExcelModelDiscoveryShadowSourcesPassOriginalClientToProvider(t *testing.T) {
	// The injected executor observes the existing provider boundary; it does not
	// establish OAuth refresh compatibility between the source clients.
	const allowedCatalog = `{"allowed":true,"restricted_models":["restricted"],"model_catalog":{"models":[{"id":"server-model"},{"id":"restricted"},{"id":"disabled","enabled":false}]}}`
	for _, source := range excelDiscoveryOAuthSources() {
		t.Run(source.name, func(t *testing.T) {
			for _, response := range []struct {
				name, body, wantError string
				status                int
			}{
				{"allowed", allowedCatalog, "", http.StatusOK},
				{"denied", `{"allowed":false,"model_catalog":{"models":[{"id":"server-model"}]}}`, "denied", http.StatusOK},
				{"unauthorized", allowedCatalog, "HTTP 401", http.StatusUnauthorized},
				{"forbidden", allowedCatalog, "HTTP 403", http.StatusForbidden},
				{"missing allowed", `{"model_catalog":{"models":[]}}`, "Invalid Excel model catalog", http.StatusOK},
				{"invalid catalog", `{"allowed":true,"model_catalog":{"models":{}}}`, "Invalid Excel model catalog", http.StatusOK},
			} {
				t.Run(response.name, func(t *testing.T) {
					parent, shadow, _ := excelResourceAccounts()
					parent.Type = source.kind
					parent.Credentials = excelDiscoveryAccount(parent.ID, source.kind, "free").Credentials
					parent.Credentials["client_id"] = source.clientID
					parent.Credentials["chatgpt_account_id"] = "parent-account"
					parent.Credentials["refresh_token"] = "parent-refresh-token"
					parent.Credentials["expires_at"] = time.Now().Add(-time.Minute).Format(time.RFC3339)
					parent.Proxy = &Proxy{Protocol: "http", Host: "parent-proxy", Port: 8000}
					shadow.Proxy = &Proxy{Protocol: "http", Host: "shadow-proxy", Port: 9000}
					shadow.Concurrency = parent.Concurrency + 1
					shadow.Credentials = map[string]any{"access_token": "shadow-token", "client_id": "shadow-client", "chatgpt_account_id": "shadow-account", "model_mapping": map[string]any{"alias": "mapped-model"}}
					shadowCredentials := shallowCopyMap(shadow.Credentials)
					require.True(t, isExcelModelDiscoveryAccount(shadow))

					var serverCalls atomic.Int32
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						serverCalls.Add(1)
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(response.status)
						_, _ = io.WriteString(w, response.body)
					}))
					t.Cleanup(server.Close)
					serverURL, err := url.Parse(server.URL)
					require.NoError(t, err)
					repo := &excelDiscoveryRefreshRepo{account: parent}
					executor := &excelDiscoveryRefreshExecutor{}
					provider := NewOpenAITokenProvider(repo, nil, nil)
					provider.SetRefreshAPI(NewOAuthRefreshAPI(repo, nil), executor)
					svc := &AccountTestService{accountRepo: repo, openAITokenProvider: provider, httpUpstream: &codexModelsHTTPUpstreamStub{do: func(req *http.Request, proxy string, id int64, concurrency int) (*http.Response, error) {
						require.Equal(t, excelModelAccessURL, req.URL.String())
						require.Equal(t, http.MethodGet, req.Method)
						require.Equal(t, "Bearer fresh-token", req.Header.Get("Authorization"))
						require.Equal(t, "parent-account", req.Header.Get("Chatgpt-Account-Id"))
						require.Equal(t, "parent-account", req.Header.Get("X-Openai-Account-Id"))
						require.Equal(t, "http://shadow-proxy:9000", proxy)
						require.Equal(t, parent.ID, id)
						require.Equal(t, parent.Concurrency, concurrency)
						localRequest := req.Clone(req.Context())
						localRequest.URL.Scheme = serverURL.Scheme
						localRequest.URL.Host = serverURL.Host
						return server.Client().Do(localRequest)
					}}}
					catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), shadow)
					if response.wantError == "" {
						require.NoError(t, err)
						require.Equal(t, []string{"server-model"}, catalog.Models)
					} else {
						require.ErrorContains(t, err, response.wantError)
						require.Nil(t, catalog)
					}
					require.Equal(t, int32(1), serverCalls.Load())
					wantParentIDs := []int64{parent.ID, parent.ID}
					if source.kind == AccountTypeOAuth {
						wantParentIDs = append(wantParentIDs, parent.ID) // Reload the durable row after credential CAS.
					}
					require.Equal(t, wantParentIDs, repo.parentIDs)
					require.Equal(t, []int64{parent.ID}, repo.updateIDs)
					require.Equal(t, 1, executor.calls)
					require.Same(t, parent, executor.cacheAccount)
					require.Equal(t, source.clientID, executor.clientID)
					require.Equal(t, source.clientID, parent.GetCredential("client_id"))
					require.Equal(t, source.kind, parent.Type)
					require.Equal(t, shadowCredentials, shadow.Credentials)
				})
			}
		})
	}
}

func TestExcelModelDiscoveryShadowExpiredWithoutRefreshToken(t *testing.T) {
	for _, source := range excelDiscoveryOAuthSources() {
		t.Run(source.name, func(t *testing.T) {
			parent, shadow, _ := excelResourceAccounts()
			parent.Type = source.kind
			parent.Credentials = excelDiscoveryAccount(parent.ID, source.kind, "free").Credentials
			parent.Credentials["client_id"] = source.clientID
			parent.Credentials["expires_at"] = time.Now().Add(-time.Hour).Format(time.RFC3339)
			expiresAt := openAIExpiresAtForProvider(parent)
			require.NotNil(t, expiresAt)
			require.True(t, expiresAt.Before(time.Now()))
			require.Empty(t, openAIRefreshTokenForProvider(parent))
			responses := []struct {
				name, body, wantError string
				status                int
			}{{"local missing refresh", "", "authorization could not be refreshed", 0}}
			if IsOpenAIWebAccount(parent) {
				// The existing Web provider returns the stored token without a
				// refresh token. BPS remains the authority for model access.
				responses = []struct {
					name, body, wantError string
					status                int
				}{
					{"unauthorized", `{"allowed":true,"model_catalog":{"models":[{"id":"server-model"}]}}`, "HTTP 401", http.StatusUnauthorized},
					{"forbidden", `{"allowed":true,"model_catalog":{"models":[{"id":"server-model"}]}}`, "HTTP 403", http.StatusForbidden},
					{"denied", `{"allowed":false,"model_catalog":{"models":[{"id":"server-model"}]}}`, "denied", http.StatusOK},
				}
			}
			for _, response := range responses {
				t.Run(response.name, func(t *testing.T) {
					repo := &excelDiscoveryRefreshRepo{account: parent}
					calls := 0
					svc := &AccountTestService{accountRepo: repo, openAITokenProvider: NewOpenAITokenProvider(repo, nil, nil), httpUpstream: &codexModelsHTTPUpstreamStub{do: func(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
						calls++
						require.Equal(t, parent.ID, id)
						require.Equal(t, "Bearer excel-token", req.Header.Get("Authorization"))
						return &http.Response{StatusCode: response.status, Body: io.NopCloser(strings.NewReader(response.body))}, nil
					}}}
					catalog, err := svc.FetchExcelModelCatalog(context.Background(), shadow)
					require.ErrorContains(t, err, response.wantError)
					require.Nil(t, catalog)
					if response.status == 0 {
						require.Zero(t, calls)
						require.Equal(t, []int64{parent.ID}, repo.disabledIDs)
					} else {
						require.Equal(t, 1, calls)
						require.Empty(t, repo.disabledIDs)
					}
					require.Zero(t, repo.updates)
					require.Equal(t, source.clientID, parent.GetCredential("client_id"))
				})
			}
		})
	}
}

func TestExcelModelDiscoveryNonShadowClientBoundary(t *testing.T) {
	for _, source := range excelDiscoveryOAuthSources() {
		t.Run(source.name, func(t *testing.T) {
			account := excelDiscoveryAccount(1, source.kind, "free")
			account.Credentials["client_id"] = source.clientID
			calls := 0
			svc := &AccountTestService{httpUpstream: &codexModelsHTTPUpstreamStub{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				calls++
				return ordinaryModelsUpstreamResponse(`{"allowed":true,"model_catalog":{"models":[{"id":"server-model"}]}}`), nil
			}}}
			wantExcel := source.clientID == openai.ExcelWebOAuthClientID
			require.Equal(t, wantExcel, isExcelModelDiscoveryAccount(account))
			catalog, err := svc.FetchExcelModelCatalog(context.Background(), account)
			if wantExcel {
				require.NoError(t, err)
				require.Equal(t, []string{"server-model"}, catalog.Models)
				require.Equal(t, 1, calls)
			} else {
				require.ErrorContains(t, err, "Excel authorization is required")
				require.Nil(t, catalog)
				require.Zero(t, calls)
			}
		})
	}
}

func TestExcelModelAccessParsing(t *testing.T) {
	for _, raw := range []string{`{}`, `null`, `{"allowed":null}`, `{"allowed":"true"}`, `{"allowed":true}`, `{"allowed":true,"model_catalog":{"models":null}}`, `{"allowed":true,"model_catalog":{"models":{}}}`, `{"allowed":true,"model_catalog":{"models":[null]}}`, `{"allowed":true,"model_catalog":{"models":[{"id":"a","available":"yes"}]}}`, `{"allowed":true,"model_catalog":{"models":[{"id":"bad id"}]}}`} {
		_, err := parseExcelModelAccess([]byte(raw))
		require.Error(t, err, raw)
	}
	_, err := parseExcelModelAccess([]byte(`{"allowed":false}`))
	require.ErrorContains(t, err, "denied")
	catalog, err := parseExcelModelAccess([]byte(`{"allowed":true,"model_catalog":{"models":[]}}`))
	require.NoError(t, err)
	require.NotNil(t, catalog.Models)
	require.Empty(t, catalog.Models)
	catalog, err = parseExcelModelAccess([]byte(`{"allowed":true,"restricted_models":["top-restricted"],"model_catalog":{"restricted_models":["restricted"],"models":[
 {"id":"future/model-v1","label":" Future Model ","efforts":[{"value":"high"},{"value":"high"},{"value":"xhigh"},{"value":"unknown"}]},
 {"id":"future/model-v1"},{"id":"restricted"},{"id":"top-restricted"},{"id":"unavailable","available":false},{"id":"disabled","enabled":false},
 {"id":"hidden","model_picker_enabled":false},{"id":"policy-disabled","policy":{"state":"disabled"}},{"id":"unconfigured","policy":{"state":"unconfigured"}}, {"id":"second","available":true}
 ]}}`))
	require.NoError(t, err)
	require.Equal(t, []string{"future/model-v1", "second"}, catalog.Models)
	require.Equal(t, "Future Model", catalog.Metadata["future/model-v1"].DisplayName)
	require.Equal(t, []string{"high", "xhigh"}, catalog.Metadata["future/model-v1"].SupportedReasoningLevels)
}

func TestExcelModelDiscoveryRequestAndExplicitSync(t *testing.T) {
	parent, shadow, _ := excelResourceAccounts()
	parent.Credentials = excelDiscoveryAccount(parent.ID, AccountTypeOAuth, "free").Credentials
	parent.Status = "inactive" // An active shadow may use a manually disabled parent.
	parent.Proxy = &Proxy{Protocol: "http", Host: "parent-proxy", Port: 8000}
	shadow.Proxy = &Proxy{Protocol: "http", Host: "shadow-proxy", Port: 9000}
	shadow.Credentials = map[string]any{"access_token": "wrong-token", "model_mapping": map[string]any{"alias": "mapped"}}
	repo := &excelLocalModelCatalogRepo{parent: parent}
	calls := 0
	svc := &AccountTestService{accountRepo: repo, httpUpstream: &codexModelsHTTPUpstreamStub{do: func(req *http.Request, proxy string, id int64, _ int) (*http.Response, error) {
		calls++
		require.Equal(t, excelModelAccessURL, req.URL.String())
		require.Equal(t, "GET", req.Method)
		require.Nil(t, req.Body)
		require.Equal(t, "Bearer excel-token", req.Header.Get("Authorization"))
		require.Equal(t, "excel-account", req.Header.Get("Chatgpt-Account-Id"))
		require.Equal(t, "excel-account", req.Header.Get("X-Openai-Account-Id"))
		require.Equal(t, "chatgpt", req.Header.Get("X-Basispoints-Auth-Mode"))
		require.Equal(t, "application/json", req.Header.Get("Accept"))
		require.Equal(t, "http://shadow-proxy:9000", proxy)
		require.Equal(t, parent.ID, id)
		require.True(t, HTTPUpstreamRedirectsDisabled(req.Context()))
		deadline, ok := req.Context().Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(deadline), excelModelAccessTimeout)
		return ordinaryModelsUpstreamResponse(`{"allowed":true,"model_catalog":{"models":[{"id":"live-model"}]}}`), nil
	}}}
	for i := 0; i < 2; i++ {
		catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), shadow)
		require.NoError(t, err)
		require.Equal(t, []string{"live-model"}, catalog.Models)
	}
	require.Equal(t, 2, calls, "explicit discovery must remain fresh")
	require.Zero(t, repo.updates)
	require.Equal(t, "wrong-token", shadow.GetCredential("access_token"))
	require.Equal(t, map[string]any{"alias": "mapped"}, shadow.Credentials["model_mapping"])
}

func TestExcelModelDiscoveryRequestErrorContextFallback(t *testing.T) {
	ctx := context.Background()
	deadlineCtx, cancelDeadline := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancelDeadline()
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		message string
	}{
		{"deadline", deadlineCtx, "Excel model discovery timeout: context deadline exceeded"},
		{"canceled", canceledCtx, "Excel model discovery request failed: context canceled"},
		{"active", ctx, "Excel model discovery request failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := excelModelDiscoveryRequestError(tc.ctx, nil, "Excel model discovery request failed")
			var syncErr *UpstreamModelSyncError
			require.ErrorAs(t, err, &syncErr)
			require.EqualError(t, err, tc.message)
			require.Equal(t, tc.message, syncErr.SafeMessage())
			require.Equal(t, UpstreamModelSyncErrorUpstream, syncErr.Kind)
		})
	}
}

func TestExcelModelDiscoveryFailures(t *testing.T) {
	requestErr := &url.Error{Op: "Get", URL: "http://test-user:test-password@proxy.invalid/models?trace=sample", Err: &net.OpError{Op: "proxyconnect", Net: "tcp", Err: errors.New("dial tcp 192.0.2.10:8080: connect: connection refused")}}
	readErr := errors.New("reading https://models.invalid/catalog via proxy.invalid: read tcp 192.0.2.20:443: connection reset by peer")
	for _, mode := range []string{"redirect", "error", "read", "oversized", "timeout", "nil"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			body := &excelTestReadCloser{reader: strings.NewReader("response body")}
			if mode == "timeout" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, time.Millisecond)
				defer cancel()
			}
			svc := &AccountTestService{httpUpstream: &codexModelsHTTPUpstreamStub{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				switch mode {
				case "redirect":
					return &http.Response{StatusCode: 302, Body: body}, nil
				case "error":
					return &http.Response{Body: body}, requestErr
				case "read":
					body.reader = excelDiscoveryErrorBody{err: readErr}
					return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
				case "oversized":
					body.reader = strings.NewReader(strings.Repeat("a", int(upstreamModelsBodyLimit)+1))
					return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
				case "timeout":
					<-req.Context().Done()
					return nil, req.Context().Err()
				default:
					return nil, nil
				}
			}}}
			catalog, err := svc.FetchExcelModelCatalog(ctx, excelDiscoveryAccount(1, AccountTypeWeb, "free"))
			require.Nil(t, catalog)
			var syncErr *UpstreamModelSyncError
			require.ErrorAs(t, err, &syncErr)
			require.Equal(t, UpstreamModelSyncErrorUpstream, syncErr.Kind)
			require.Equal(t, err.Error(), syncErr.SafeMessage())
			switch mode {
			case "redirect":
				require.EqualError(t, err, "Excel model discovery returned HTTP 302")
			case "timeout":
				require.EqualError(t, err, "Excel model discovery timeout: context deadline exceeded")
			case "error":
				require.EqualError(t, err, "Excel model discovery request failed: "+requestErr.Error())
			case "read":
				require.EqualError(t, err, "Excel model catalog could not be read: "+readErr.Error())
			case "oversized":
				require.EqualError(t, err, "Excel model catalog exceeds response size limit")
			case "nil":
				require.EqualError(t, err, "Excel model discovery returned no response")
			}
			if mode != "timeout" && mode != "nil" {
				require.True(t, body.closed)
			}
		})
	}
}

type excelDiscoveryErrorBody struct {
	reader *strings.Reader
	err    error
}

func (b excelDiscoveryErrorBody) Read(p []byte) (int, error) {
	if b.reader == nil {
		return 0, b.err
	}
	n, err := b.reader.Read(p)
	if b.reader.Len() == 0 {
		err = b.err
	}
	return n, err
}
func (excelDiscoveryErrorBody) Close() error { return nil }

func TestExcelModelDiscoveryOversizedReadError(t *testing.T) {
	payload := strings.Repeat("a", int(upstreamModelsBodyLimit)+1)
	for _, tc := range []struct {
		reason string
		err    error
	}{
		{"timeout", context.DeadlineExceeded},
		{"canceled", context.Canceled},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			ctx := context.Background()
			reader := strings.NewReader(payload)
			readErr := &url.Error{Op: "GET", URL: "http://test-user:test-password@proxy.invalid/models", Err: tc.err}
			body := &excelTestReadCloser{reader: excelDiscoveryErrorBody{reader: reader, err: readErr}}
			svc := &AccountTestService{httpUpstream: &codexModelsHTTPUpstreamStub{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
			}}}
			catalog, err := svc.FetchExcelModelCatalog(ctx, excelDiscoveryAccount(1, AccountTypeWeb, "free"))
			require.Nil(t, catalog)
			require.NoError(t, ctx.Err())
			require.Zero(t, reader.Len())
			require.True(t, body.closed)
			message := "Excel model catalog could not be read"
			if tc.reason == "timeout" {
				message = "Excel model discovery timeout"
			}
			message += ": " + readErr.Error()
			require.EqualError(t, err, message)
			var syncErr *UpstreamModelSyncError
			require.ErrorAs(t, err, &syncErr)
			require.Equal(t, message, syncErr.SafeMessage())
			require.Nil(t, syncErr.Err)
			require.Nil(t, errors.Unwrap(err))
		})
	}
}

func TestExcelModelDiscoveryNetworkTimeoutDetails(t *testing.T) {
	timeoutErr := &url.Error{Op: "GET", URL: "http://test-user:test-password@proxy.invalid/models", Err: context.DeadlineExceeded}
	for _, bodyTimeout := range []bool{false, true} {
		svc := &AccountTestService{httpUpstream: &codexModelsHTTPUpstreamStub{do: func(*http.Request, string, int64, int) (*http.Response, error) {
			if bodyTimeout {
				return &http.Response{StatusCode: 200, Body: excelDiscoveryErrorBody{err: timeoutErr}}, nil
			}
			return nil, timeoutErr
		}}}
		_, err := svc.FetchExcelModelCatalog(context.Background(), excelDiscoveryAccount(1, AccountTypeWeb, "free"))
		message := "Excel model discovery timeout: " + timeoutErr.Error()
		require.EqualError(t, err, message)
		var syncErr *UpstreamModelSyncError
		require.ErrorAs(t, err, &syncErr)
		require.Equal(t, message, syncErr.SafeMessage())
	}
}

func TestExcelModelDiscoveryRuntimeSafetyDeadline(t *testing.T) {
	parent := excelDiscoveryAccount(1, AccountTypeOAuth, "free")
	gateway := &OpenAIGatewayService{}
	safetyUntil := time.Now().Add(time.Minute)
	quotaUntil := safetyUntil.Add(time.Hour)
	gateway.BlockAccountScheduling(parent, safetyUntil, "oauth_401")
	gateway.BlockAccountScheduling(parent, quotaUntil, "429")
	snapshot := gateway.peekOpenAIAccountRuntimeBlock(parent)
	require.True(t, snapshot.discoveryBlockedAt(time.Now()))
	require.False(t, snapshot.discoveryBlockedAt(safetyUntil))
	require.True(t, snapshot.sharedBlockedAt(safetyUntil))
}

func TestExcelModelDiscoveryBusinessCooldowns(t *testing.T) {
	for _, mode := range []string{"rate limit", "overload", "quota", "persisted threshold", "runtime 429", "runtime 529", "runtime threshold"} {
		t.Run(mode, func(t *testing.T) {
			parent, shadow, _ := excelResourceAccounts()
			parent.Credentials = excelDiscoveryAccount(parent.ID, AccountTypeOAuth, "free").Credentials
			future := time.Now().Add(time.Hour)
			gateway := &OpenAIGatewayService{}
			switch mode {
			case "rate limit":
				parent.RateLimitResetAt = &future
			case "overload":
				parent.OverloadUntil = &future
			case "quota":
				parent.Extra = map[string]any{"auto_pause_5h_threshold": 0.9, "codex_usage_updated_at": time.Now().Format(time.RFC3339), "codex_5h_used_percent": 95.0, "codex_5h_reset_at": future.Format(time.RFC3339)}
			case "persisted threshold":
				parent.TempUnschedulableUntil = &future
				parent.TempUnschedulableReason = BuildAccountSchedulingThresholdReason("quota threshold reached")
			case "runtime 429":
				gateway.BlockAccountScheduling(parent, future, "429")
			case "runtime 529":
				gateway.BlockAccountScheduling(parent, future, "529")
			case "runtime threshold":
				gateway.BlockAccountScheduling(parent, future, "account_scheduling_threshold")
			}
			repo := &excelLocalModelCatalogRepo{parent: parent}
			calls := 0
			svc := &AccountTestService{accountRepo: repo, openaiGatewayService: gateway, httpUpstream: &codexModelsHTTPUpstreamStub{do: func(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
				calls++
				require.Equal(t, http.MethodGet, req.Method)
				require.Equal(t, parent.ID, id)
				return ordinaryModelsUpstreamResponse(`{"allowed":true,"model_catalog":{"models":[{"id":"one"},{"id":"two"}]}}`), nil
			}}}
			catalog, err := svc.FetchExcelModelCatalog(context.Background(), shadow)
			require.NoError(t, err)
			require.Equal(t, []string{"one", "two"}, catalog.Models)
			require.Equal(t, 1, calls)
			require.Zero(t, repo.updates)
			if mode == "persisted threshold" {
				require.Equal(t, &future, parent.TempUnschedulableUntil)
				require.True(t, IsAccountSchedulingThresholdReason(parent.TempUnschedulableReason))
			}
			if strings.HasPrefix(mode, "runtime") {
				require.True(t, gateway.peekOpenAIAccountRuntimeBlock(parent).sharedBlockedAt(time.Now()))
			}
		})
	}
}

func TestExcelModelDiscoverySafetyBlocks(t *testing.T) {
	for _, source := range excelDiscoveryOAuthSources() {
		t.Run(source.name, func(t *testing.T) {
			for _, mode := range []string{"error with quota", "error with threshold", "expired with threshold", "expired", "unknown cooldown", "auth cooldown", "wrong parent", "missing parent", "parent load error", "missing repository", "apikey parent", "other platform parent", "parent shadow", "inactive shadow", "error shadow", "wrong protocol", "missing token", "missing account id", "runtime auth", "runtime unknown", "runtime auth then quota", "runtime quota then auth", "runtime legacy", "runtime legacy then quota", "runtime metadata mismatch"} {
				t.Run(mode, func(t *testing.T) {
					parent, shadow, _ := excelResourceAccounts()
					parent.Type = source.kind
					parent.Credentials = excelDiscoveryAccount(parent.ID, source.kind, "free").Credentials
					parent.Credentials["client_id"] = source.clientID
					repo := &excelLocalModelCatalogRepo{parent: parent}
					future, past := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
					gateway := &OpenAIGatewayService{}
					switch mode {
					case "error with quota":
						parent.Status = StatusError
						parent.RateLimitResetAt = &future
					case "error with threshold":
						parent.Status = StatusError
						parent.TempUnschedulableUntil = &future
						parent.TempUnschedulableReason = BuildAccountSchedulingThresholdReason("quota")
					case "expired with threshold":
						parent.AutoPauseOnExpired = true
						parent.ExpiresAt = &past
						parent.TempUnschedulableUntil = &future
						parent.TempUnschedulableReason = BuildAccountSchedulingThresholdReason("quota")
					case "expired":
						parent.AutoPauseOnExpired = true
						parent.ExpiresAt = &past
					case "unknown cooldown":
						parent.TempUnschedulableUntil = &future
					case "auth cooldown":
						parent.TempUnschedulableUntil = &future
						parent.TempUnschedulableReason = "OAuth 401: token refresh pending"
					case "wrong parent":
						id := parent.ID
						shadow.ParentAccountID = &id
						parent.ID++
					case "missing parent":
						repo.parent = nil
					case "parent load error":
						repo.err = errors.New("parent unavailable")
					case "apikey parent":
						parent.Type = AccountTypeAPIKey
					case "other platform parent":
						parent.Platform = PlatformAnthropic
					case "parent shadow":
						parent.ParentAccountID = &shadow.ID
					case "inactive shadow":
						shadow.Status = StatusDisabled
					case "error shadow":
						shadow.Status = StatusError
					case "wrong protocol":
						shadow.UpstreamProtocol = UpstreamProtocolDefault
					case "missing token":
						delete(parent.Credentials, "access_token")
					case "missing account id":
						delete(parent.Credentials, "chatgpt_account_id")
					case "runtime auth":
						gateway.BlockAccountScheduling(parent, future, "oauth_401")
					case "runtime unknown":
						gateway.BlockAccountScheduling(parent, future, "unknown")
					case "runtime auth then quota":
						gateway.BlockAccountScheduling(parent, future, "oauth_401")
						gateway.BlockAccountScheduling(parent, future.Add(time.Hour), "429")
					case "runtime quota then auth":
						gateway.BlockAccountScheduling(parent, future.Add(time.Hour), "429")
						gateway.BlockAccountScheduling(parent, future, "oauth_401")
					case "runtime legacy":
						gateway.openaiAccountRuntimeBlockUntil.Store(parent.ID, future)
					case "runtime legacy then quota":
						gateway.openaiAccountRuntimeBlockUntil.Store(parent.ID, future)
						gateway.BlockAccountScheduling(parent, future.Add(time.Hour), "429")
					case "runtime metadata mismatch":
						gateway.BlockAccountScheduling(parent, future, "429")
						gateway.openaiAccountRuntimeBlockGeneration.Store(parent.ID, uint64(999))
					}
					calls := 0
					svc := &AccountTestService{accountRepo: repo, openaiGatewayService: gateway, httpUpstream: &codexModelsHTTPUpstreamStub{do: func(*http.Request, string, int64, int) (*http.Response, error) {
						calls++
						return ordinaryModelsUpstreamResponse(`{"allowed":true,"model_catalog":{"models":[]}}`), nil
					}}}
					if mode == "missing repository" {
						svc.accountRepo = nil
					}
					catalog, err := svc.FetchExcelModelCatalog(context.Background(), shadow)
					if mode == "expired with threshold" || mode == "expired" || mode == "unknown cooldown" {
						require.NoError(t, err)
						require.NotNil(t, catalog)
						require.Equal(t, 1, calls, "parent business state does not block model discovery")
						require.Zero(t, repo.updates)
					} else {
						require.Error(t, err)
						require.Nil(t, catalog)
						require.Zero(t, calls, "ineligible credentials must not reach upstream")
					}
				})
			}
		})
	}
}

func TestExcelModelDiscoveryCredentialValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Account)
		ok     bool
	}{
		{"web", func(a *Account) { a.Type = AccountTypeWeb }, true},
		{"oauth", func(a *Account) {}, true},
		{"codex", func(a *Account) { a.Credentials["client_id"] = openai.ClientID }, false},
		{"missing client", func(a *Account) { delete(a.Credentials, "client_id") }, false},
		{"missing id", func(a *Account) { delete(a.Credentials, "chatgpt_account_id") }, false},
		{"missing token", func(a *Account) { delete(a.Credentials, "access_token") }, false},
		{"inactive route", func(a *Account) { a.Status = "inactive" }, false},
		{"apikey", func(a *Account) { a.Type = AccountTypeAPIKey }, false},
		{"shared limit", func(a *Account) { until := time.Now().Add(time.Hour); a.RateLimitResetAt = &until }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := excelDiscoveryAccount(1, AccountTypeOAuth, "free")
			tc.mutate(account)
			_, err := resolveExcelModelCredential(context.Background(), account, nil)
			if tc.ok {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}
