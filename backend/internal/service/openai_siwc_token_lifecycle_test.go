package service

import (
	"context"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

func TestSIWCExpectedSnapshotOnlyAcceptsItsControlledRotation(t *testing.T) {
	s, repo, client, cache := siwcTestService(t)
	_, input := siwcTestStart(t, s, 10)
	_, err := s.CompleteSIWCAuthorization(context.Background(), input)
	require.NoError(t, err)
	repo.accounts[10].Credentials["expires_at"] = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	accepted, err := repo.GetByID(context.Background(), 10)
	require.NoError(t, err)
	provider := NewOpenAITokenProvider(repo, cache, s)
	provider.SetRefreshAPI(s.siwcRefreshAPI, NewOpenAITokenRefresher(s, repo))
	client.token.AccessToken = "synthetic-controlled-rotation"
	snapshot, err := provider.GetSIWCAuthSnapshotForExpected(context.Background(), accepted)
	require.NoError(t, err)
	require.Equal(t, "synthetic-controlled-rotation", snapshot.AccessToken)
	require.NotEqual(t, OpenAISiwcCredentialEpoch(accepted), snapshot.CredentialEpoch)
	_, err = provider.GetSIWCAuthSnapshotForExpected(context.Background(), accepted)
	require.Equal(t, "OPENAI_SIWC_CREDENTIAL_CHANGED", infraerrors.Reason(err))
	require.Equal(t, int32(1), client.refreshCalls.Load())
	// Also exercise the expected-epoch guard inside the owned refresh lock,
	// independently of the initial provider read.
	ctx := context.WithValue(context.Background(), siwcExpectedCredentialEpochContextKey{}, OpenAISiwcCredentialEpoch(accepted))
	_, err = s.siwcRefreshAPI.RefreshIfNeeded(ctx, accepted, &forcedSIWCRefresher{OpenAITokenRefresher: NewOpenAITokenRefresher(s, repo)}, 0)
	require.Equal(t, "OPENAI_SIWC_CREDENTIAL_CHANGED", infraerrors.Reason(err))
	require.Equal(t, int32(1), client.refreshCalls.Load())
}

func TestSIWCCancelledRotationPersistsNewCredentialWithoutReturningOldToken(t *testing.T) {
	s, repo, client, cache := siwcTestService(t)
	_, input := siwcTestStart(t, s, 10)
	_, err := s.CompleteSIWCAuthorization(context.Background(), input)
	require.NoError(t, err)
	repo.accounts[10].Credentials["expires_at"] = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	accepted, err := repo.GetByID(context.Background(), 10)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client.refreshFn = func(string, string) (*openai.TokenResponse, error) {
		cancel()
		return &openai.TokenResponse{AccessToken: "synthetic-durable-rotation", RefreshToken: "synthetic-durable-refresh", ExpiresIn: 3600, TokenType: "Bearer"}, nil
	}
	provider := NewOpenAITokenProvider(repo, cache, s)
	provider.SetRefreshAPI(s.siwcRefreshAPI, NewOpenAITokenRefresher(s, repo))
	token, err := provider.GetAccessToken(ctx, accepted)
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, token)
	durable, err := repo.GetByID(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, "synthetic-durable-rotation", durable.GetCredential("access_token"))
	require.NotEqual(t, OpenAISiwcCredentialEpoch(accepted), OpenAISiwcCredentialEpoch(durable))
}

func TestSIWCTokenCacheCannotOverrideAuthoritativeBearer(t *testing.T) {
	account := siwcInferenceAccount(1)
	repo := &siwcTestAccountRepo{accounts: siwcRuntimeTestAccounts(account)}
	key := OpenAITokenCacheKey(account)
	cache := &siwcTestTokenCache{tokens: map[string]string{key: "synthetic-poisoned-cache"}}
	token, err := NewOpenAITokenProvider(repo, cache, nil).GetAccessToken(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, "synthetic-access-1", token)
	cached, err := cache.GetAccessToken(context.Background(), key)
	require.NoError(t, err)
	require.Equal(t, token, cached)
	require.Equal(t, 1, cache.deletes)
}

func TestSIWCTokenProviderTemporaryAndTerminalRefreshNeverFallBack(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		s, repo, client, cache := siwcTestService(t)
		_, input := siwcTestStart(t, s, 10)
		_, err := s.CompleteSIWCAuthorization(context.Background(), input)
		require.NoError(t, err)
		repo.accounts[10].Schedulable = true
		repo.accounts[10].Credentials["expires_at"] = time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
		account, err := repo.GetByID(context.Background(), 10)
		require.NoError(t, err)
		if terminal {
			client.refreshErr = &openai.SIWCOAuthError{Status: 400, Code: "invalid_grant"}
		} else {
			client.refreshErr = &openai.SIWCOAuthError{Status: 503, Code: "temporarily_unavailable"}
		}
		provider := NewOpenAITokenProvider(repo, cache, s)
		provider.SetRefreshAPI(s.siwcRefreshAPI, NewOpenAITokenRefresher(s, repo))
		token, err := provider.GetAccessToken(context.Background(), account)
		require.Error(t, err)
		require.Empty(t, token)
		durable, err := repo.GetByID(context.Background(), 10)
		require.NoError(t, err)
		require.True(t, durable.Schedulable)
		if terminal {
			require.Empty(t, durable.GetCredential("access_token"))
			require.Equal(t, "reauthorization_required", durable.GetCredential("siwc_authorization_status"))
			require.False(t, durable.IsSchedulable())
		} else {
			require.Equal(t, account.GetCredential("access_token"), durable.GetCredential("access_token"))
			require.Equal(t, "authorized", durable.GetCredential("siwc_authorization_status"))
		}
	}
}
