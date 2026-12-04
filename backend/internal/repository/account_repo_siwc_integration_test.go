//go:build integration

package repository

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSIWCCredentialCASPostgres(t *testing.T) {
	ctx := context.Background()
	f := newSIWCPostgresHarness(t)
	group := f.newGroup(t)
	input := f.newCreateInput(t)
	input.GroupIDs = []int64{group.ID}
	initial := f.createAuthorizedAccount(t, input)
	before := countSIWCPostgresRows(t)

	rotated := maps.Clone(initial.Credentials)
	rotated["access_token"] = "synthetic-rotated-access"
	rotated["refresh_token"] = "synthetic-rotated-refresh"
	rotated["_token_version"] = initial.GetCredentialAsInt64("_token_version") + 1
	applied, err := f.repo.UpdateOpenAISIWCCredentialsIfUnchanged(ctx, initial.ID, initial.Credentials, initial.ProxyID, rotated)
	require.NoError(t, err)
	require.True(t, applied)

	stale := maps.Clone(initial.Credentials)
	stale["access_token"] = "synthetic-stale-access"
	applied, err = f.repo.UpdateOpenAISIWCCredentialsIfUnchanged(ctx, initial.ID, initial.Credentials, initial.ProxyID, stale)
	require.NoError(t, err)
	require.False(t, applied)

	current, err := f.repo.GetByID(ctx, initial.ID)
	require.NoError(t, err)
	require.JSONEq(t, siwcTestJSON(t, rotated), siwcTestJSON(t, current.Credentials))
	require.NoError(t, service.ValidateOpenAISiwcInferenceAccount(current))
	requireSIWCPostgresOutboxEvent(t, initial.ID, 2, service.SchedulerOutboxEventAccountChanged)
	before.outbox++
	require.Equal(t, before, countSIWCPostgresRows(t))
}

func TestSIWCClientIDOwnershipPostgres(t *testing.T) {
	ctx := context.Background()
	f := newSIWCPostgresHarness(t)
	owner := f.createAuthorizedAccount(t, f.newCreateInput(t))
	f.upstream.clientID = "app_synthetic_" + uuid.NewString()
	competing := f.createAuthorizedAccount(t, f.newCreateInput(t))
	before := countSIWCPostgresRows(t)

	clientID := owner.GetCredential("client_id")
	require.NotEqual(t, clientID, competing.GetCredential("client_id"))
	otherOwner, err := f.repo.HasOtherOpenAIClientID(ctx, owner.ID, clientID)
	require.NoError(t, err)
	require.False(t, otherOwner)
	otherOwner, err = f.repo.HasOtherOpenAISiwcClientID(ctx, competing.ID, clientID)
	require.NoError(t, err)
	require.True(t, otherOwner)

	replacement := maps.Clone(competing.Credentials)
	replacement["client_id"] = clientID
	applied, err := f.repo.UpdateOpenAISIWCCredentialsIfUnchanged(ctx, competing.ID, competing.Credentials, competing.ProxyID, replacement)
	require.Equal(t, "OPENAI_SIWC_CLIENT_ID_IN_USE", infraerrors.Reason(err))
	require.False(t, applied)

	current, err := f.repo.GetByID(ctx, competing.ID)
	require.NoError(t, err)
	require.Equal(t, competing.Credentials, current.Credentials)
	require.Equal(t, before, countSIWCPostgresRows(t))
}

func TestCompleteSIWCReauthorizationPostgres(t *testing.T) {
	ctx := context.Background()
	f := newSIWCPostgresHarness(t)
	group := f.newGroup(t)
	proxy := f.newProxy(t)
	input := f.newCreateInput(t)
	input.ProxyID = &proxy.ID
	input.GroupIDs = []int64{group.ID}
	f.upstream.proxyURL = proxy.URL()
	initial := f.createAuthorizedAccount(t, input)
	before := countSIWCPostgresRows(t)

	f.upstream.token.AccessToken = "synthetic-reauthorized-access"
	f.upstream.token.RefreshToken = "synthetic-reauthorized-refresh"
	f.upstream.token.IDToken = "synthetic-reauthorized-id"
	assertOriginalCredentials := func(ctx context.Context) error {
		current, err := f.repo.GetByID(ctx, initial.ID)
		require.NoError(t, err)
		require.Equal(t, initial.Credentials, current.Credentials)
		require.Equal(t, before, countSIWCPostgresRows(t))
		return nil
	}
	f.upstream.duringExchange = assertOriginalCredentials
	f.upstream.duringVerification = assertOriginalCredentials
	callback := f.start(t, service.OpenAIAuthURLInput{AccountID: initial.ID}, "")
	cacheKey := service.OpenAITokenCacheKey(initial)
	require.NoError(t, f.cache.SetAccessToken(ctx, cacheKey, initial.GetCredential("access_token"), time.Minute))
	t.Cleanup(func() { require.NoError(t, integrationRedis.Del(ctx, oauthTokenKeyPrefix+cacheKey).Err()) })
	cached, err := f.cache.GetAccessToken(ctx, cacheKey)
	require.NoError(t, err)
	require.Equal(t, initial.GetCredential("access_token"), cached)

	result, err := f.oauth.CompleteSIWCAuthorization(ctx, callback)
	require.NoError(t, err)
	require.Equal(t, initial.ID, result.ID)

	current, err := f.repo.GetByID(ctx, initial.ID)
	require.NoError(t, err)
	require.Equal(t, current.Credentials, result.Credentials)
	require.Equal(t, initial.ProxyID, current.ProxyID)
	require.Equal(t, initial.GroupIDs, current.GroupIDs)
	require.Len(t, initial.AccountGroups, 1)
	require.Len(t, current.AccountGroups, 1)
	require.Equal(t, initial.AccountGroups[0].Priority, current.AccountGroups[0].Priority)
	require.Equal(t, initial.GetCredential("client_id"), current.GetCredential("client_id"))
	require.Equal(t, initial.GetCredential("ext_agent_host_id"), current.GetCredential("ext_agent_host_id"))
	require.Equal(t, f.upstream.token.AccessToken, current.GetCredential("access_token"))
	require.Equal(t, f.upstream.token.RefreshToken, current.GetCredential("refresh_token"))
	require.Equal(t, f.upstream.token.IDToken, current.GetCredential("id_token"))
	require.Greater(t, current.GetCredentialAsInt64("_token_version"), initial.GetCredentialAsInt64("_token_version"))
	require.True(t, current.Schedulable)
	require.NoError(t, service.ValidateOpenAISiwcInferenceAccount(current))
	cacheExists, err := integrationRedis.Exists(ctx, oauthTokenKeyPrefix+cacheKey).Result()
	require.NoError(t, err)
	require.Zero(t, cacheExists)
	require.NotEqual(t, cacheKey, service.OpenAITokenCacheKey(current))
	require.EqualValues(t, 2, f.upstream.exchanges.Load())
	require.EqualValues(t, 2, f.upstream.verifications.Load())
	requireSIWCPostgresOutboxEvent(t, initial.ID, 2, service.SchedulerOutboxEventAccountChanged)
	before.outbox++
	require.Equal(t, before, countSIWCPostgresRows(t))
}

func TestSIWCReauthorizationPreservesOperationalStatePostgres(t *testing.T) {
	for _, tc := range []struct {
		name, previousAuthorization, status, errorMessage string
		schedulable, rateLimited, wantSchedulable         bool
		scope, callbackError, wantError                   string
	}{
		{
			name: "reauthorization required", previousAuthorization: "reauthorization_required",
			status: service.StatusActive, schedulable: true, wantSchedulable: true,
		},
		{
			name: "revoked", previousAuthorization: "revoked",
			status: service.StatusActive, schedulable: true, wantSchedulable: true,
		},
		{
			name: "insufficient scopes", previousAuthorization: "reauthorization_required",
			status: service.StatusActive, schedulable: true,
			scope: "openid profile email offline_access", wantError: "OPENAI_SIWC_SCOPE_INSUFFICIENT",
		},
		{
			name: "authorization denied", previousAuthorization: "revoked",
			status: service.StatusActive, schedulable: true,
			callbackError: "access_denied", wantError: "OPENAI_SIWC_INVALID_CALLBACK",
		},
		{
			name: "manual disablement", previousAuthorization: "revoked",
			status: service.StatusDisabled, schedulable: true,
		},
		{
			name: "scheduling switched off", previousAuthorization: "reauthorization_required",
			status: service.StatusActive,
		},
		{
			name: "unrelated account error", previousAuthorization: "revoked",
			status: service.StatusError, schedulable: true, errorMessage: "synthetic unrelated account error",
		},
		{
			name: "normal rate limit", previousAuthorization: "reauthorization_required",
			status: service.StatusActive, schedulable: true, rateLimited: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := newSIWCPostgresHarness(t)
			initial := f.createAuthorizedAccount(t, f.newCreateInput(t))
			credentials := maps.Clone(initial.Credentials)
			for _, key := range []string{"access_token", "refresh_token", "id_token", "expires_at", "expires_in", "scope", "granted_scopes", "token_type"} {
				delete(credentials, key)
			}
			credentials["siwc_authorization_status"] = tc.previousAuthorization
			update := f.client.Account.UpdateOneID(initial.ID).SetCredentials(credentials).
				SetStatus(tc.status).SetErrorMessage(tc.errorMessage).SetSchedulable(tc.schedulable)
			if tc.rateLimited {
				now := time.Now().UTC().Truncate(time.Second)
				update.SetRateLimitedAt(now).SetRateLimitResetAt(now.Add(time.Hour))
			}
			_, err := update.Save(ctx)
			require.NoError(t, err)
			before, err := f.repo.GetByID(ctx, initial.ID)
			require.NoError(t, err)
			require.False(t, before.IsSchedulable())

			if tc.scope != "" {
				f.upstream.token.Scope = tc.scope
			}
			callback := f.start(t, service.OpenAIAuthURLInput{AccountID: before.ID}, tc.callbackError)
			result, authErr := f.oauth.CompleteSIWCAuthorization(ctx, callback)
			after, err := f.repo.GetByID(ctx, before.ID)
			require.NoError(t, err)
			if tc.wantError == "" {
				require.NoError(t, authErr)
				require.NotNil(t, result)
				require.Equal(t, before.ID, result.ID)
				require.Equal(t, after.Credentials, result.Credentials)
				require.Equal(t, "authorized", after.GetCredential("siwc_authorization_status"))
			} else {
				require.Equal(t, tc.wantError, infraerrors.Reason(authErr))
				require.Nil(t, result)
				require.Equal(t, before.Credentials, after.Credentials)
			}
			require.Equal(t, before.GetCredential("client_id"), after.GetCredential("client_id"))
			require.Equal(t, tc.wantError == "", service.ProjectOpenAISiwcAuthoritativeEligibility(after).Eligible)
			require.Equal(t, before.Status, after.Status)
			require.Equal(t, before.Schedulable, after.Schedulable)
			require.Equal(t, before.ErrorMessage, after.ErrorMessage)
			require.Equal(t, before.RateLimitedAt, after.RateLimitedAt)
			require.Equal(t, before.RateLimitResetAt, after.RateLimitResetAt)
			require.Equal(t, tc.wantSchedulable, after.IsSchedulable())
		})
	}
}

func TestCreateSIWCAccountAfterAuthorizationPostgres(t *testing.T) {
	ctx := context.Background()
	f := newSIWCPostgresHarness(t)
	firstGroup, secondGroup := f.newGroup(t), f.newGroup(t)
	proxy := f.newProxy(t)
	input := f.newCreateInput(t)
	notes, rate, load, autoPause := "synthetic notes", 1.25, 85, false
	expires := time.Now().Add(24 * time.Hour).Unix()
	input.Notes, input.RateMultiplier, input.LoadFactor = &notes, &rate, &load
	input.AutoPauseOnExpired, input.ExpiresAt = &autoPause, &expires
	input.ProxyID = &proxy.ID
	input.GroupIDs = []int64{secondGroup.ID, firstGroup.ID}
	input.Concurrency, input.Priority = 7, 23
	f.upstream.proxyURL = proxy.URL()
	before := countSIWCPostgresRows(t)

	assertNoRowsYet := func(context.Context) error {
		require.Equal(t, before, countSIWCPostgresRows(t))
		return nil
	}
	f.upstream.duringExchange = assertNoRowsYet
	f.upstream.duringVerification = assertNoRowsYet
	callback := f.start(t, service.OpenAIAuthURLInput{CreateShadow: input}, "")
	require.Equal(t, before, countSIWCPostgresRows(t))
	require.Zero(t, f.upstream.exchanges.Load())
	require.Zero(t, f.upstream.verifications.Load())

	result, err := f.oauth.CompleteSIWCAuthorization(ctx, callback)
	require.NoError(t, err)
	require.Positive(t, result.ID)
	current, err := f.repo.GetByID(ctx, result.ID)
	require.NoError(t, err)
	require.Equal(t, input.Name, current.Name)
	require.Equal(t, input.Notes, current.Notes)
	require.Equal(t, input.ProxyID, current.ProxyID)
	require.Equal(t, input.Concurrency, current.Concurrency)
	require.Equal(t, input.Priority, current.Priority)
	require.Equal(t, input.RateMultiplier, current.RateMultiplier)
	require.Equal(t, input.LoadFactor, current.LoadFactor)
	require.NotNil(t, current.ExpiresAt)
	require.Equal(t, expires, current.ExpiresAt.Unix())
	require.False(t, current.AutoPauseOnExpired)
	require.Equal(t, service.StatusActive, current.Status)
	require.True(t, current.Schedulable)
	require.ElementsMatch(t, input.GroupIDs, current.GroupIDs)
	priorities := make(map[int64]int, len(current.AccountGroups))
	for _, group := range current.AccountGroups {
		priorities[group.GroupID] = group.Priority
	}
	require.Equal(t, map[int64]int{secondGroup.ID: 1, firstGroup.ID: 2}, priorities)
	require.JSONEq(t, siwcTestJSON(t, result.Credentials), siwcTestJSON(t, current.Credentials))
	require.Equal(t, f.upstream.clientID, current.GetCredential("client_id"))
	require.Equal(t, f.upstream.token.AccessToken, current.GetCredential("access_token"))
	require.Equal(t, f.upstream.token.RefreshToken, current.GetCredential("refresh_token"))
	require.Equal(t, f.upstream.token.IDToken, current.GetCredential("id_token"))
	require.Equal(t, "synthetic-subject", current.GetCredential("verified_subject"))
	require.Positive(t, current.GetCredentialAsInt64("_token_version"))
	require.NoError(t, service.ValidateOpenAISiwcInferenceAccount(current))
	scheduled, err := f.repo.ListSchedulableByGroupID(ctx, secondGroup.ID)
	require.NoError(t, err)
	require.Len(t, scheduled, 1)
	require.Equal(t, current.ID, scheduled[0].ID)
	requireSIWCPostgresOutboxEvent(t, current.ID, 1, service.SchedulerOutboxEventAccountChanged)
	var outboxGroupIDs string
	err = integrationDB.QueryRowContext(ctx, `SELECT payload -> 'group_ids' FROM scheduler_outbox WHERE account_id = $1`, current.ID).Scan(&outboxGroupIDs)
	require.NoError(t, err)
	require.JSONEq(t, siwcTestJSON(t, input.GroupIDs), outboxGroupIDs)

	expected := before
	expected.accounts++
	expected.bindings += 2
	expected.outbox++
	require.Equal(t, expected, countSIWCPostgresRows(t))
	result, err = f.oauth.CompleteSIWCAuthorization(ctx, callback)
	require.Nil(t, result)
	require.Equal(t, "OPENAI_SIWC_INVALID_SESSION", infraerrors.Reason(err))
	require.EqualValues(t, 1, f.upstream.exchanges.Load())
	require.EqualValues(t, 1, f.upstream.verifications.Load())
	_, err = f.admin.DuplicateAccount(ctx, current.ID, "admin:20", "synthetic-duplicate")
	require.ErrorIs(t, err, service.ErrOpenAISiwcCreationAuthorizationRequired)
	require.Equal(t, expected, countSIWCPostgresRows(t))
}

func TestCreateSIWCAccountAuthorizationFailuresPostgres(t *testing.T) {
	for _, tt := range []struct {
		name          string
		callbackErr   string
		exchangeErr   error
		invalidScopes bool
		verifyErr     error
		wantReason    string
		wantExchange  int32
		wantVerify    int32
	}{
		{name: "cancelled", callbackErr: "access_denied", wantReason: "OPENAI_SIWC_INVALID_CALLBACK"},
		{name: "error callback", callbackErr: "server_error", wantReason: "OPENAI_SIWC_INVALID_CALLBACK"},
		{name: "code rejected", exchangeErr: &openai.SIWCOAuthError{Status: 400, Code: "invalid_grant"}, wantReason: "OPENAI_SIWC_OAUTH_ERROR", wantExchange: 1},
		{name: "insufficient scopes", invalidScopes: true, wantReason: "OPENAI_SIWC_SCOPE_INSUFFICIENT", wantExchange: 1, wantVerify: 1},
		{name: "identity rejected", verifyErr: errors.New("synthetic signature check failure"), wantReason: "OPENAI_SIWC_INVALID_IDENTITY", wantExchange: 1, wantVerify: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			f := newSIWCPostgresHarness(t)
			input := f.newCreateInput(t)
			input.GroupIDs = []int64{f.newGroup(t).ID}
			before := countSIWCPostgresRows(t)
			f.upstream.exchangeErr = tt.exchangeErr
			f.upstream.verificationErr = tt.verifyErr
			if tt.invalidScopes {
				f.upstream.token.Scope = "openid profile email"
			}
			callback := f.start(t, service.OpenAIAuthURLInput{CreateShadow: input}, tt.callbackErr)
			require.Equal(t, before, countSIWCPostgresRows(t))

			account, err := f.oauth.CompleteSIWCAuthorization(ctx, callback)
			require.Error(t, err)
			require.Nil(t, account)
			require.Equal(t, tt.wantReason, infraerrors.Reason(err))
			require.Equal(t, tt.wantExchange, f.upstream.exchanges.Load())
			require.Equal(t, tt.wantVerify, f.upstream.verifications.Load())
			require.Equal(t, before, countSIWCPostgresRows(t))
		})
	}
}

func TestCreateSIWCAccountAfterAutomaticAuthorizationPostgres(t *testing.T) {
	for _, tc := range []struct {
		name, email string
		matched     bool
	}{
		{name: "verified login", email: "siwc@example.com", matched: true},
		{name: "wrong login identity", email: "different@example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := newSIWCPostgresHarness(t)
			group := f.newGroup(t)
			input := f.newCreateInput(t)
			input.GroupIDs = []int64{group.ID}
			before := countSIWCPostgresRows(t)
			callback := f.start(t, service.OpenAIAuthURLInput{CreateShadow: input}, "")
			callback.LoginCredentials = map[string]any{
				"email": tc.email, "password": "synthetic-password", "totp_secret": "synthetic-totp-secret",
				"login_method": service.OpenAILoginMethodPasswordTOTP,
			}
			require.Equal(t, before, countSIWCPostgresRows(t))

			result, err := f.oauth.CompleteSIWCAuthorization(ctx, callback)
			require.EqualValues(t, 1, f.upstream.verifications.Load())
			if !tc.matched {
				require.Nil(t, result)
				require.Equal(t, "OPENAI_SIWC_IDENTITY_MISMATCH", infraerrors.Reason(err))
				require.Equal(t, before, countSIWCPostgresRows(t))
				return
			}
			require.NoError(t, err)
			current, err := f.repo.GetByID(ctx, result.ID)
			require.NoError(t, err)
			for key, value := range callback.LoginCredentials {
				require.Equal(t, value, current.GetCredential(key), key)
			}
			require.Equal(t, tc.email, current.GetCredential("authorized_email"))
			require.NoError(t, service.ValidateOpenAISiwcInferenceAccount(current))
			expected := before
			expected.accounts++
			expected.bindings++
			expected.outbox++
			require.Equal(t, expected, countSIWCPostgresRows(t))
		})
	}
}

func TestCreateSIWCAccountByRefreshTokenPostgres(t *testing.T) {
	for _, tc := range []struct {
		name, wantReason string
		missingIDToken   bool
	}{
		{name: "verified identity"},
		{name: "missing upstream identity", missingIDToken: true, wantReason: "OPENAI_SIWC_MANUAL_AUTH_REQUIRED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := newSIWCPostgresHarness(t)
			group := f.newGroup(t)
			input := f.newCreateInput(t)
			input.GroupIDs = []int64{group.ID}
			before := countSIWCPostgresRows(t)
			f.upstream.duringVerification = func(context.Context) error {
				require.Equal(t, before, countSIWCPostgresRows(t))
				return nil
			}
			if tc.missingIDToken {
				f.upstream.token.IDToken = ""
			}

			result, err := f.oauth.ImportSIWCRefreshToken(ctx, service.OpenAISIWCRefreshInput{
				AdminID: 20, CreateShadow: input, ClientID: f.upstream.clientID,
				RefreshToken: "synthetic-imported-refresh",
			})
			require.EqualValues(t, 1, f.upstream.refreshes.Load())
			if tc.wantReason != "" {
				require.Equal(t, tc.wantReason, infraerrors.Reason(err))
				require.Nil(t, result)
				require.Zero(t, f.upstream.verifications.Load())
				require.Equal(t, before, countSIWCPostgresRows(t))
				return
			}
			require.NoError(t, err)
			require.EqualValues(t, 1, f.upstream.verifications.Load())
			current, err := f.repo.GetByID(ctx, result.ID)
			require.NoError(t, err)
			require.Equal(t, []int64{group.ID}, current.GroupIDs)
			require.Equal(t, f.upstream.token.RefreshToken, current.GetCredential("refresh_token"))
			require.Equal(t, f.upstream.token.IDToken, current.GetCredential("id_token"))
			require.NoError(t, service.ValidateOpenAISiwcInferenceAccount(current))
			expected := before
			expected.accounts++
			expected.bindings++
			expected.outbox++
			require.Equal(t, expected, countSIWCPostgresRows(t))
		})
	}
}

func TestCreateSIWCAccountCompetesForClientIDPostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	f := newSIWCPostgresHarness(t)
	group := f.newGroup(t)
	first, second := f.newCreateInput(t), f.newCreateInput(t)
	first.GroupIDs, second.GroupIDs = []int64{group.ID}, []int64{group.ID}
	before := countSIWCPostgresRows(t)
	firstCallback := f.start(t, service.OpenAIAuthURLInput{CreateShadow: first}, "")
	secondCallback := f.start(t, service.OpenAIAuthURLInput{CreateShadow: second}, "")
	require.Equal(t, before, countSIWCPostgresRows(t))

	started, release := make(chan struct{}, 2), make(chan struct{})
	f.upstream.duringVerification = func(ctx context.Context) error {
		started <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	type outcome struct {
		account *service.Account
		err     error
	}
	results := make(chan outcome, 2)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	for _, callback := range []*service.OpenAIExchangeCodeInput{firstCallback, secondCallback} {
		workers.Go(func() {
			account, err := f.oauth.CompleteSIWCAuthorization(ctx, callback)
			results <- outcome{account, err}
		})
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("one session must reach identity verification")
	}
	require.Equal(t, before, countSIWCPostgresRows(t))
	close(release)

	firstResult, secondResult := <-results, <-results
	if firstResult.err != nil {
		firstResult, secondResult = secondResult, firstResult
	}
	require.NoError(t, firstResult.err)
	require.NotNil(t, firstResult.account)
	require.Contains(t, []string{first.Name, second.Name}, firstResult.account.Name)
	require.Nil(t, secondResult.account)
	require.Equal(t, "OPENAI_SIWC_CLIENT_ID_IN_USE", infraerrors.Reason(secondResult.err))
	require.EqualValues(t, 1, f.upstream.exchanges.Load())
	require.EqualValues(t, 1, f.upstream.verifications.Load())

	expected := before
	expected.accounts++
	expected.bindings++
	expected.outbox++
	require.Equal(t, expected, countSIWCPostgresRows(t))
	for _, callback := range []*service.OpenAIExchangeCodeInput{firstCallback, secondCallback} {
		account, err := f.oauth.CompleteSIWCAuthorization(ctx, callback)
		require.Nil(t, account)
		require.Equal(t, "OPENAI_SIWC_INVALID_SESSION", infraerrors.Reason(err))
	}
	require.Equal(t, expected, countSIWCPostgresRows(t))
}

func TestCreateSIWCShadowConcurrentSameParentPostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	first, second := newSIWCPostgresHarness(t), newSIWCPostgresHarness(t)
	input := first.newCreateInput(t)
	group := first.newGroup(t)
	require.NoError(t, first.repo.BindGroups(ctx, input.ParentAccountID, []int64{group.ID}))
	before := countSIWCPostgresRows(t)
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	verify := func(ctx context.Context) error {
		entered <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	first.upstream.duringVerification, second.upstream.duringVerification = verify, verify
	firstCallback := first.start(t, service.OpenAIAuthURLInput{CreateShadow: input}, "")
	secondCallback := second.start(t, service.OpenAIAuthURLInput{CreateShadow: input}, "")
	type outcome struct {
		account *service.Account
		err     error
	}
	results := make(chan outcome, 2)
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	for index, harness := range []*siwcPostgresHarness{first, second} {
		callback := []*service.OpenAIExchangeCodeInput{firstCallback, secondCallback}[index]
		workers.Go(func() {
			account, err := harness.oauth.CompleteSIWCAuthorization(ctx, callback)
			results <- outcome{account, err}
		})
	}
	for range 2 {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("both registrations must reach identity verification")
		}
	}
	require.Equal(t, before, countSIWCPostgresRows(t))
	close(release)
	winner, loser := <-results, <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	require.NoError(t, winner.err)
	require.Equal(t, &input.ParentAccountID, winner.account.ParentAccountID)
	require.Equal(t, []int64{group.ID}, winner.account.GroupIDs)
	require.Equal(t, "OPENAI_SIWC_SHADOW_ALREADY_EXISTS", infraerrors.Reason(loser.err))
	require.Nil(t, loser.account)
	before.accounts++
	before.bindings++
	before.outbox++
	require.Equal(t, before, countSIWCPostgresRows(t))
}

func TestCreateSIWCShadowDeletedParentPostgres(t *testing.T) {
	ctx := context.Background()
	f := newSIWCPostgresHarness(t)
	input := f.newCreateInput(t)
	callback := f.start(t, service.OpenAIAuthURLInput{CreateShadow: input}, "")
	f.upstream.duringVerification = func(context.Context) error {
		return f.repo.Delete(ctx, input.ParentAccountID)
	}
	account, err := f.oauth.CompleteSIWCAuthorization(ctx, callback)
	require.ErrorIs(t, err, service.ErrAccountNotFound)
	require.Nil(t, account)
	var children int
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT count(*) FROM accounts WHERE parent_account_id = $1`, input.ParentAccountID).Scan(&children))
	require.Zero(t, children)
}

func TestSIWCReauthorizationRebindsChangedParentPostgres(t *testing.T) {
	ctx := context.Background()
	f := newSIWCPostgresHarness(t)
	config := f.newCreateInput(t)
	child := f.createAuthorizedAccount(t, config)
	old := f.start(t, service.OpenAIAuthURLInput{AccountID: child.ID}, "")
	parent, err := f.repo.GetByID(ctx, config.ParentAccountID)
	require.NoError(t, err)
	parent.Credentials["chatgpt_account_id"] = "rebound-workspace"
	service.RecordOpenAIAuthorizedIdentity(parent.Credentials, "rebound@example.com")
	require.NoError(t, f.repo.Update(ctx, parent))
	fingerprint, err := service.SIWCShadowParentIdentity(parent)
	require.NoError(t, err)
	require.NotEqual(t, child.GetCredential(service.SIWCShadowParentIdentityCredentialKey), fingerprint)

	_, err = f.oauth.RefreshSIWCAccount(ctx, child.ID)
	require.Equal(t, "OPENAI_SIWC_PARENT_CHANGED", infraerrors.Reason(err))
	require.Zero(t, f.upstream.refreshes.Load())
	result, err := f.oauth.CompleteSIWCAuthorization(ctx, old)
	require.Equal(t, "OPENAI_SIWC_PARENT_CHANGED", infraerrors.Reason(err))
	require.Nil(t, result)
	require.EqualValues(t, 1, f.upstream.exchanges.Load())
	unchanged := maps.Clone(child.Credentials)
	rotated := maps.Clone(unchanged)
	rotated[service.SIWCShadowParentIdentityCredentialKey] = fingerprint
	applied, err := f.repo.UpdateOpenAISIWCCredentialsIfUnchanged(ctx, child.ID, unchanged, child.ProxyID, rotated)
	require.Equal(t, "OPENAI_SIWC_PARENT_CHANGED", infraerrors.Reason(err))
	require.False(t, applied)

	wrongEmail := f.start(t, service.OpenAIAuthURLInput{AccountID: child.ID}, "")
	result, err = f.oauth.CompleteSIWCAuthorization(ctx, wrongEmail)
	require.Equal(t, "OPENAI_SIWC_IDENTITY_MISMATCH", infraerrors.Reason(err))
	require.Nil(t, result)
	stored, err := f.repo.GetByID(ctx, child.ID)
	require.NoError(t, err)
	require.Equal(t, unchanged, stored.Credentials)

	f.upstream.email, f.upstream.subject = "rebound@example.com", "rebound-subject"
	fresh := f.start(t, service.OpenAIAuthURLInput{AccountID: child.ID}, "")
	result, err = f.oauth.CompleteSIWCAuthorization(ctx, fresh)
	require.NoError(t, err)
	require.Equal(t, child.ID, result.ID)
	require.Equal(t, fingerprint, result.GetCredential(service.SIWCShadowParentIdentityCredentialKey))
	require.Equal(t, "rebound@example.com", result.GetCredential("authorized_email"))
	require.Equal(t, "rebound-subject", result.GetCredential("verified_subject"))
}

func TestSIWCRevocationAfterParentChangePostgres(t *testing.T) {
	ctx := context.Background()
	f := newSIWCPostgresHarness(t)
	input := f.newCreateInput(t)
	child := f.createAuthorizedAccount(t, input)
	parent, err := f.repo.GetByID(ctx, input.ParentAccountID)
	require.NoError(t, err)
	service.RecordOpenAIAuthorizedIdentity(parent.Credentials, "updated@example.com")
	require.NoError(t, f.repo.Update(ctx, parent))

	result, err := f.oauth.RevokeSIWCAccount(ctx, child.ID)
	require.NoError(t, err)
	require.EqualValues(t, 1, f.upstream.revokes.Load())
	require.Equal(t, child.ID, result.ID)
	require.Equal(t, "revoked", result.GetCredential("siwc_authorization_status"))
	require.Equal(t, child.GetCredential("client_id"), result.GetCredential("client_id"))
	require.Equal(t, child.GetCredential(service.SIWCShadowParentIdentityCredentialKey), result.GetCredential(service.SIWCShadowParentIdentityCredentialKey))
	for _, field := range []string{"access_token", "refresh_token", "id_token", "expires_at", "expires_in", "scope", "granted_scopes", "token_type"} {
		require.NotContains(t, result.Credentials, field)
	}
	require.Greater(t, result.GetCredentialAsInt64("_token_version"), child.GetCredentialAsInt64("_token_version"))
	require.Error(t, service.ValidateOpenAISiwcInferenceAccount(result))
}

func TestSIWCRevocationAfterConcurrentDeletionPostgres(t *testing.T) {
	ctx := context.Background()
	f := newSIWCPostgresHarness(t)
	child := f.createAuthorizedAccount(t, f.newCreateInput(t))
	f.upstream.duringRevoke = func(context.Context) error {
		return f.repo.Delete(ctx, child.ID)
	}
	result, err := f.oauth.RevokeSIWCAccount(ctx, child.ID)
	require.NoError(t, err)
	require.Nil(t, result)
	require.EqualValues(t, 1, f.upstream.revokes.Load())
	_, err = f.repo.GetByID(ctx, child.ID)
	require.ErrorIs(t, err, service.ErrAccountNotFound)
}

func TestCreateSIWCAccountRollsBackPostgres(t *testing.T) {
	for _, table := range []string{"account_groups", "scheduler_outbox"} {
		t.Run(table, func(t *testing.T) {
			ctx := context.Background()
			f := newSIWCPostgresHarness(t)
			input := f.newCreateInput(t)
			input.GroupIDs = []int64{f.newGroup(t).ID}
			before := countSIWCPostgresRows(t)
			callback := f.start(t, service.OpenAIAuthURLInput{CreateShadow: input}, "")
			require.Equal(t, before, countSIWCPostgresRows(t))

			// A database failure here happens after the transaction has tried to create the account.
			// Verify the binding already exists inside the transaction when the outbox insert fails.
			precondition := ""
			if table == "scheduler_outbox" {
				precondition = `IF NOT EXISTS (SELECT 1 FROM account_groups WHERE account_id = NEW.account_id) THEN
					RAISE EXCEPTION 'SIWC test expected a pending account group before writing the outbox' USING ERRCODE = '40001'; END IF;`
			}
			_, err := integrationDB.ExecContext(ctx, fmt.Sprintf(`CREATE FUNCTION siwc_test_fail_create() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN %s RAISE EXCEPTION 'synthetic SIWC %s failure'; END $$;
				CREATE TRIGGER siwc_test_fail_create BEFORE INSERT ON %s FOR EACH ROW EXECUTE FUNCTION siwc_test_fail_create()`, precondition, table, table))
			require.NoError(t, err)
			t.Cleanup(func() {
				_, err := integrationDB.ExecContext(ctx, fmt.Sprintf(`DROP TRIGGER siwc_test_fail_create ON %s; DROP FUNCTION siwc_test_fail_create()`, table))
				require.NoError(t, err)
			})

			account, err := f.oauth.CompleteSIWCAuthorization(ctx, callback)
			require.Error(t, err)
			failure := infraerrors.FromError(err)
			require.Equal(t, "OPENAI_SIWC_CREDENTIAL_SAVE_FAILED", failure.Reason)
			require.Equal(t, "credentials", failure.Metadata["stage"])
			require.Equal(t, "P0001", failure.Metadata["sqlstate"])
			require.Nil(t, account)
			require.EqualValues(t, 1, f.upstream.verifications.Load())
			require.Equal(t, before, countSIWCPostgresRows(t))
			_, err = f.oauth.CompleteSIWCAuthorization(ctx, callback)
			require.Equal(t, "OPENAI_SIWC_INVALID_SESSION", infraerrors.Reason(err))
			require.Equal(t, before, countSIWCPostgresRows(t))
		})
	}
}

type siwcPostgresHarness struct {
	client   *dbent.Client
	repo     *accountRepository
	admin    service.AdminService
	oauth    *service.OpenAIOAuthService
	cache    service.GeminiTokenCache
	upstream *siwcPostgresOAuthClient
}

func newSIWCPostgresHarness(t *testing.T) *siwcPostgresHarness {
	t.Helper()
	client := testEntClient(t)
	repo := newAccountRepositoryWithSQL(client, integrationDB, nil)
	proxyRepo := NewProxyRepository(client, integrationDB)
	groupRepo := NewAdminGroupRepository(client, integrationDB)
	admin := service.NewAdminService(
		nil, nil, groupRepo, repo, proxyRepo,
		nil, nil, nil, nil, nil,
		nil, nil, nil, nil, nil,
		client, nil, nil, nil, nil,
		nil, nil, nil, nil, nil, nil, nil,
	)
	cache := NewGeminiTokenCache(integrationRedis)
	settings := NewSettingRepository(client)
	oauth := service.NewOpenAIOAuthService(proxyRepo, nil)
	t.Cleanup(oauth.Stop)
	oauth.SetSIWCDependencies(repo, settings, cache, service.NewOAuthRefreshAPI(repo, cache))
	oauth.SetSIWCAccountCreator(admin)
	upstream := &siwcPostgresOAuthClient{
		t: t, clientID: "app_synthetic_" + uuid.NewString(),
		token: openai.TokenResponse{
			AccessToken: "synthetic-access", RefreshToken: "synthetic-refresh", IDToken: "synthetic-id",
			ExpiresIn: 3600, TokenType: "Bearer", Scope: openai.SIWCScopes,
		},
	}
	oauth.SetSIWCClient(upstream)
	return &siwcPostgresHarness{client, repo, admin, oauth, cache, upstream}
}

func (f *siwcPostgresHarness) newCreateInput(t *testing.T) *service.SIWCCreateShadowInput {
	t.Helper()
	name := "synthetic-siwc-account-" + uuid.NewString()
	parent := &service.Account{Name: name + "-parent", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive,
		Credentials: map[string]any{"access_token": "synthetic-parent-access", "chatgpt_account_id": "synthetic-parent-workspace"}}
	service.RecordOpenAIAuthorizedIdentity(parent.Credentials, "siwc@example.com")
	require.NoError(t, f.repo.Create(context.Background(), parent))
	cleanupSIWCPostgresAccount(t, parent.Name)
	cleanupSIWCPostgresAccount(t, name)
	return &service.SIWCCreateShadowInput{ParentAccountID: parent.ID, Name: name, Concurrency: 1, Priority: 30}
}

func (f *siwcPostgresHarness) newGroup(t *testing.T) *service.Group {
	t.Helper()
	group := mustCreateGroup(t, f.client, &service.Group{Name: "synthetic-siwc-" + uuid.NewString(), Platform: service.PlatformOpenAI})
	t.Cleanup(func() { require.NoError(t, f.client.Group.DeleteOneID(group.ID).Exec(context.Background())) })
	return group
}

func (f *siwcPostgresHarness) newProxy(t *testing.T) *service.Proxy {
	t.Helper()
	proxy := mustCreateProxy(t, f.client, &service.Proxy{Name: "synthetic-siwc-proxy-" + uuid.NewString()})
	t.Cleanup(func() { require.NoError(t, f.client.Proxy.DeleteOneID(proxy.ID).Exec(context.Background())) })
	return proxy
}

func (f *siwcPostgresHarness) start(t *testing.T, input service.OpenAIAuthURLInput, callbackErr string) *service.OpenAIExchangeCodeInput {
	t.Helper()
	input.OAuthFlow, input.AdminID = openai.SIWCFlow, 20
	start, err := f.oauth.GenerateAuthURLForContext(context.Background(), input)
	require.NoError(t, err)
	authURL, err := url.Parse(start.AuthURL)
	require.NoError(t, err)
	authQuery := authURL.Query()
	expectedClientID := f.upstream.clientID
	if input.CreateShadow != nil {
		expectedClientID = openai.SIWCDynamicClientID
	}
	require.Equal(t, expectedClientID, authQuery.Get("client_id"))
	state := authQuery.Get("state")
	require.NotEmpty(t, state)
	query := url.Values{"state": {state}}
	if callbackErr != "" {
		query.Set("error", callbackErr)
	} else {
		query.Set("code", "synthetic-code-"+uuid.NewString())
		query.Set("client_id", f.upstream.clientID)
	}
	return &service.OpenAIExchangeCodeInput{
		OAuthFlow: openai.SIWCFlow, AccountID: input.AccountID, AdminID: input.AdminID, SessionID: start.SessionID,
		CallbackURL: openai.SIWCRedirectURI + "?" + query.Encode(),
	}
}

func (f *siwcPostgresHarness) createAuthorizedAccount(t *testing.T, input *service.SIWCCreateShadowInput) *service.Account {
	t.Helper()
	ctx := context.Background()
	callback := f.start(t, service.OpenAIAuthURLInput{CreateShadow: input}, "")
	created, err := f.oauth.CompleteSIWCAuthorization(ctx, callback)
	require.NoError(t, err)
	require.NotNil(t, created)
	require.Positive(t, created.ID)
	account, err := f.repo.GetByID(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, f.upstream.clientID, account.GetCredential("client_id"))
	require.NoError(t, service.ValidateOpenAISiwcInferenceAccount(account))
	return account
}

func cleanupSIWCPostgresAccount(t *testing.T, name string) {
	t.Helper()
	t.Cleanup(func() {
		ctx := context.Background()
		_, err := integrationDB.ExecContext(ctx, `DELETE FROM scheduler_outbox WHERE account_id IN (SELECT id FROM accounts WHERE name = $1)`, name)
		require.NoError(t, err)
		_, err = integrationDB.ExecContext(ctx, `DELETE FROM accounts WHERE name = $1`, name)
		require.NoError(t, err)
	})
}

type siwcPostgresRowCounts struct {
	accounts, deletedAccounts, bindings, outbox int
}

func countSIWCPostgresRows(t *testing.T) siwcPostgresRowCounts {
	t.Helper()
	var counts siwcPostgresRowCounts
	err := integrationDB.QueryRowContext(context.Background(), `SELECT
		(SELECT COUNT(*) FROM accounts), (SELECT COUNT(*) FROM accounts WHERE deleted_at IS NOT NULL),
		(SELECT COUNT(*) FROM account_groups), (SELECT COUNT(*) FROM scheduler_outbox)`).
		Scan(&counts.accounts, &counts.deletedAccounts, &counts.bindings, &counts.outbox)
	require.NoError(t, err)
	return counts
}

func requireSIWCPostgresOutboxEvent(t *testing.T, accountID int64, wantCount int, event string) {
	t.Helper()
	var count int
	require.NoError(t, integrationDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM scheduler_outbox WHERE account_id = $1 AND event_type = $2`, accountID, event).Scan(&count))
	require.Equal(t, wantCount, count)
}

type siwcPostgresOAuthClient struct {
	service.SIWCOAuthClient
	t                                   *testing.T
	clientID, proxyURL, email, subject  string
	token                               openai.TokenResponse
	exchanges, verifications, refreshes atomic.Int32
	revokes                             atomic.Int32
	exchangeErr, verificationErr        error
	duringExchange                      func(context.Context) error
	duringVerification                  func(context.Context) error
	duringRevoke                        func(context.Context) error
}

func (c *siwcPostgresOAuthClient) Exchange(ctx context.Context, code, verifier, redirectURI, clientID, proxyURL string) (*openai.TokenResponse, error) {
	c.exchanges.Add(1)
	assert.NotEmpty(c.t, code)
	assert.NotEmpty(c.t, verifier)
	assert.Equal(c.t, c.clientID, clientID)
	assert.Equal(c.t, c.proxyURL, proxyURL)
	assert.Equal(c.t, openai.SIWCRedirectURI, redirectURI)
	if c.duringExchange != nil {
		if err := c.duringExchange(ctx); err != nil {
			return nil, err
		}
	}
	return &c.token, c.exchangeErr
}

func (c *siwcPostgresOAuthClient) Refresh(_ context.Context, refreshToken, clientID, proxyURL string) (*openai.TokenResponse, error) {
	c.refreshes.Add(1)
	assert.Equal(c.t, "synthetic-imported-refresh", refreshToken)
	assert.Equal(c.t, c.clientID, clientID)
	assert.Equal(c.t, c.proxyURL, proxyURL)
	return &c.token, nil
}

func (c *siwcPostgresOAuthClient) Revoke(ctx context.Context, token, clientID, proxyURL string) error {
	c.revokes.Add(1)
	assert.Equal(c.t, c.token.RefreshToken, token)
	assert.Equal(c.t, c.clientID, clientID)
	assert.Equal(c.t, c.proxyURL, proxyURL)
	if c.duringRevoke != nil {
		return c.duringRevoke(ctx)
	}
	return nil
}

func (c *siwcPostgresOAuthClient) VerifyIDToken(ctx context.Context, token, clientID, nonce, proxyURL string) (*openai.SIWCIdentity, error) {
	c.verifications.Add(1)
	assert.Equal(c.t, c.proxyURL, proxyURL)
	assert.Equal(c.t, c.clientID, clientID)
	assert.Equal(c.t, c.token.IDToken, token)
	if c.refreshes.Load() > 0 {
		assert.Empty(c.t, nonce)
	} else {
		assert.NotEmpty(c.t, nonce)
	}
	if c.duringVerification != nil {
		if err := c.duringVerification(ctx); err != nil {
			return nil, err
		}
	}
	email, subject := c.email, c.subject
	if email == "" {
		email = "siwc@example.com"
	}
	if subject == "" {
		subject = "synthetic-subject"
	}
	return &openai.SIWCIdentity{
		RegisteredClaims: jwt.RegisteredClaims{Issuer: openai.SIWCIssuer, Subject: subject},
		Email:            email,
		EmailVerified:    true,
	}, c.verificationErr
}
