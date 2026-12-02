//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type googleQuotaBucketAccountReaderStub struct {
	account *Account
	err     error
	calls   int
}

func (s *googleQuotaBucketAccountReaderStub) GetAccount(_ context.Context, _ int64) (*Account, error) {
	s.calls++
	return s.account, s.err
}

type googleQuotaBucketTokenFunc func(context.Context, *Account) (string, error)

func (f googleQuotaBucketTokenFunc) GetAccessToken(ctx context.Context, account *Account) (string, error) {
	return f(ctx, account)
}

func googleQuotaBucketTestAccount() *Account {
	return &Account{ID: 42, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusActive,
		Credentials: map[string]any{"access_token": "source-token", "project_id": "project", "plan_type": "unknown-plan"},
		Extra:       map[string]any{"saved": "metadata"},
	}
}

func googleQuotaBucketTestService(account *Account) *GoogleQuotaBucketService {
	return NewGoogleQuotaBucketService(&googleQuotaBucketAccountReaderStub{account: account}, googleQuotaBucketTokenFunc(func(context.Context, *Account) (string, error) {
		return "fresh-token", nil
	}), nil)
}

func TestGoogleQuotaBucketServiceFetch_UsesUsageSummaryEndpointAndPreservesEveryBucket(t *testing.T) {
	var productionCalls, dailyCalls atomic.Int32
	production := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		productionCalls.Add(1)
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/v1internal:retrieveUserQuotaSummary", r.URL.Path)
		require.Equal(t, "Bearer fresh-token", r.Header.Get("Authorization"))
		var payload map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		require.Equal(t, map[string]string{"project": "project"}, payload)
		_, _ = w.Write([]byte(`{"groups":[
			{"displayName":"Gemini Models","description":"Shared quota\nAcross Gemini models","buckets":[{"bucketId":"gemini-weekly","displayName":"Gemini weekly","window":"weekly","remainingFraction":0.4},{"bucketId":"gemini-5h","window":"5h","remainingFraction":0.8}]},
			{"displayName":"Claude and GPT Models","buckets":[{"bucketId":"3p-weekly","window":"weekly","remainingFraction":0.2},{"bucketId":"3p-5h","window":"5h","remainingFraction":0.7}]},
			{"displayName":"Argon","buckets":[{"bucketId":"gemini-argon-wtu-weekly","displayName":"Argon weekly","window":"weekly","remainingFraction":null}]}
		]}`))
	}))
	defer production.Close()
	daily := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		dailyCalls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer daily.Close()
	oldBaseURLs := antigravity.BaseURLs
	antigravity.BaseURLs = []string{production.URL, daily.URL}
	t.Cleanup(func() { antigravity.BaseURLs = oldBaseURLs })
	t.Setenv(antigravityForwardBaseURLEnv, "daily")

	account := googleQuotaBucketTestAccount()
	before, err := json.Marshal(account)
	require.NoError(t, err)
	svc := googleQuotaBucketTestService(account)
	result, err := svc.Fetch(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, int32(1), productionCalls.Load(), "only the quota summary is requested")
	require.Zero(t, dailyCalls.Load(), "quota discovery follows usage endpoints, not generation order")
	require.Equal(t, []GoogleQuotaBucket{
		{GroupKey: "gemini", Window: "weekly", BucketID: "gemini-weekly", DisplayName: "Gemini weekly", GroupName: "Gemini Models", GroupDescription: "Shared quota\nAcross Gemini models", Mappable: true},
		{GroupKey: "gemini", Window: "5h", BucketID: "gemini-5h", GroupName: "Gemini Models", GroupDescription: "Shared quota\nAcross Gemini models", Mappable: true},
		{GroupKey: "3p", Window: "weekly", BucketID: "3p-weekly", GroupName: "Claude and GPT Models", Mappable: true},
		{GroupKey: "3p", Window: "5h", BucketID: "3p-5h", GroupName: "Claude and GPT Models", Mappable: true},
		{GroupKey: "gemini-argon-wtu", Window: "weekly", BucketID: "gemini-argon-wtu-weekly", DisplayName: "Argon weekly", GroupName: "Argon", Mappable: true},
	}, result.Buckets)
	after, err := json.Marshal(account)
	require.NoError(t, err)
	require.Equal(t, string(before), string(after), "discovery does not save account metadata, credentials or usage")
}

func TestGoogleQuotaBucketServiceFetch_ValidatesSourceAccountBeforeTokenOrUpstream(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Account)
	}{
		{"API key", func(a *Account) { a.Type = AccountTypeAPIKey }},
		{"upstream", func(a *Account) { a.Type = AccountTypeUpstream }},
		{"other platform", func(a *Account) { a.Platform = PlatformGemini }},
		{"inactive", func(a *Account) { a.Status = "inactive" }},
		{"no credentials", func(a *Account) { a.Credentials = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := googleQuotaBucketTestAccount()
			tc.mutate(account)
			svc := NewGoogleQuotaBucketService(&googleQuotaBucketAccountReaderStub{account: account}, googleQuotaBucketTokenFunc(func(context.Context, *Account) (string, error) {
				t.Fatal("invalid source must not request a token")
				return "", nil
			}), nil)
			svc.fetchSummary = func(context.Context, string, string, string) (*antigravity.QuotaSummaryResponse, error) {
				t.Fatal("invalid source must not request upstream")
				return nil, nil
			}
			result, err := svc.Fetch(context.Background(), account.ID)
			require.Nil(t, result)
			require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
		})
	}
	reader := &googleQuotaBucketAccountReaderStub{err: errors.New("private repository error")}
	svc := NewGoogleQuotaBucketService(reader, googleQuotaBucketTokenFunc(func(context.Context, *Account) (string, error) { return "", nil }), nil)
	_, err := svc.Fetch(nil, 0)
	require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
	require.Zero(t, reader.calls)
	_, err = svc.Fetch(nil, 42)
	require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
	require.NotContains(t, err.Error(), "private repository")
}

func TestGoogleQuotaBucketServiceFetch_ProxyDeadlineAndEmptySummary(t *testing.T) {
	account := googleQuotaBucketTestAccount()
	account.Credentials = map[string]any{"refresh_token": "refresh", "project_id": "project"}
	account.Proxy = &Proxy{ID: 9, Protocol: "http", Host: "proxy.test", Port: 8080}
	svc := googleQuotaBucketTestService(account)
	svc.fetchSummary = func(ctx context.Context, proxyURL, token, projectID string) (*antigravity.QuotaSummaryResponse, error) {
		require.Equal(t, "http://proxy.test:8080", proxyURL)
		require.Equal(t, "fresh-token", token)
		require.Equal(t, "project", projectID)
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		require.Positive(t, time.Until(deadline))
		require.LessOrEqual(t, time.Until(deadline), googleQuotaBucketFetchTimeout)
		return &antigravity.QuotaSummaryResponse{}, nil
	}
	result, err := svc.Fetch(nil, account.ID)
	require.NoError(t, err)
	require.Equal(t, &GoogleQuotaBucketFetchResult{Buckets: []GoogleQuotaBucket{}}, result)
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	require.JSONEq(t, `{"buckets":[]}`, string(raw))
}

func TestGoogleQuotaBucketsFromSummary_UnknownWindowsDuplicateSourcesAndConflicts(t *testing.T) {
	summary := &antigravity.QuotaSummaryResponse{Groups: []antigravity.QuotaSummaryGroup{
		{DisplayName: "Future", Buckets: []antigravity.QuotaSummaryBucket{
			{BucketID: " Future-Argon-CUSTOM-14D ", Window: " CUSTOM-14D "},
			{BucketID: "future-argon-custom-14d", Window: "custom-14d"},
		}},
		{DisplayName: "Conflicting", Buckets: []antigravity.QuotaSummaryBucket{
			{BucketID: "gemini-weekly", Window: "weekly"},
			{BucketID: "3p-5h", Window: "5h"},
		}},
	}}
	result := googleQuotaBucketsFromSummary(summary)
	require.Len(t, result.Buckets, 4, "all original bucket IDs are retained")
	for _, bucket := range result.Buckets[:2] {
		require.True(t, bucket.Mappable)
		require.Equal(t, "future-argon", bucket.GroupKey)
		require.Equal(t, "custom-14d", bucket.Window)
	}
	require.Equal(t, " Future-Argon-CUSTOM-14D ", result.Buckets[0].BucketID)
	for i, bucket := range result.Buckets[2:] {
		require.False(t, bucket.Mappable)
		require.Empty(t, bucket.GroupKey)
		require.NotEmpty(t, bucket.Warning)
		require.Equal(t, summary.Groups[1].Buckets[i].BucketID, bucket.BucketID)
		require.Equal(t, summary.Groups[1].Buckets[i].Window, bucket.Window)
	}
}

func TestGoogleQuotaBucketServiceFetch_SafeErrorsAndBoundedResponse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"upstream rejection", http.StatusUnauthorized, "secret-token private upstream body"},
		{"invalid JSON", http.StatusOK, "secret-token malformed response"},
		{"oversized summary", http.StatusOK, strings.Repeat("x", (1<<20)+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			oldBaseURLs := antigravity.BaseURLs
			antigravity.BaseURLs = []string{server.URL}
			t.Cleanup(func() { antigravity.BaseURLs = oldBaseURLs })
			result, err := googleQuotaBucketTestService(googleQuotaBucketTestAccount()).Fetch(context.Background(), 42)
			require.Nil(t, result)
			require.Equal(t, http.StatusBadGateway, infraerrors.Code(err))
			require.Equal(t, "Failed to retrieve Antigravity quota buckets", infraerrors.Message(err))
			require.NotContains(t, err.Error(), "secret-token")
			require.NotContains(t, err.Error(), server.URL)
			require.Nil(t, errors.Unwrap(err), "unsafe upstream errors must not leak through causes")
		})
	}
	svc := googleQuotaBucketTestService(googleQuotaBucketTestAccount())
	svc.tokens = googleQuotaBucketTokenFunc(func(context.Context, *Account) (string, error) { return "", errors.New("secret-token token provider") })
	_, err := svc.Fetch(context.Background(), 42)
	require.NotContains(t, err.Error(), "secret-token")
	require.Equal(t, http.StatusBadGateway, infraerrors.Code(err))
}
