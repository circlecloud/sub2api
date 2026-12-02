package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

func TestSIWCCreationDraftRequiresAuthoritativeAuthorization(t *testing.T) {
	for _, method := range []string{"manual", "refresh_token"} {
		for _, failure := range []string{"exchange", "scope", "identity"} {
			t.Run(method+"/"+failure, func(t *testing.T) {
				svc, repo, client, _ := siwcTestService(t)
				draft := repo.accounts[10]
				owner := strings.Repeat("a", 64)
				require.NoError(t, EnsureOpenAISiwcCreationDraft(draft, owner))
				require.Equal(t, OpenAISiwcDraftOwnerHash(owner), draft.GetCredential(OpenAISiwcCreationDraftKey))
				require.NotEqual(t, owner, draft.GetCredential(OpenAISiwcCreationDraftKey))
				if failure == "exchange" {
					client.exchangeErr = errors.New("synthetic exchange failure")
					client.refreshErr = client.exchangeErr
				}
				if failure == "scope" {
					client.token.Scope = "openid email"
				}
				if failure == "identity" {
					client.verifyErr = errors.New("synthetic unverified identity")
				}
				complete := func() (*Account, error) {
					if method == "manual" {
						_, input := siwcTestStart(t, svc, 10)
						return svc.CompleteSIWCAuthorization(context.Background(), input)
					}
					return svc.ImportSIWCRefreshToken(context.Background(), OpenAISIWCRefreshInput{AccountID: 10, RefreshToken: "synthetic-refresh", ClientID: "app_synthetic_registered"})
				}
				failed, err := complete()
				if failure == "scope" {
					require.NoError(t, err)
					require.Error(t, ValidateOpenAISiwcInferenceAccount(failed))
				} else {
					require.Error(t, err)
				}
				retained, err := repo.GetByID(context.Background(), 10)
				require.NoError(t, err)
				require.NotEmpty(t, retained.GetCredential(OpenAISiwcCreationDraftKey))
				require.True(t, CanCancelOpenAISiwcCreationDraft(retained, owner))
				require.False(t, CanCancelOpenAISiwcCreationDraft(retained, strings.Repeat("b", 64)))
				client.exchangeErr, client.refreshErr, client.verifyErr = nil, nil, nil
				client.token.Scope = openai.SIWCScopes
				authorized, err := complete()
				require.NoError(t, err)
				require.NoError(t, ValidateOpenAISiwcInferenceAccount(authorized))
				require.Empty(t, authorized.GetCredential(OpenAISiwcCreationDraftKey))
				require.False(t, authorized.Schedulable, "creation must retain the existing scheduling contract")
				require.False(t, CanCancelOpenAISiwcCreationDraft(authorized, owner))
			})
		}
	}
}

func TestSIWCCreationDraftFinalizationRejectsStatusAndPreservesExistingAccounts(t *testing.T) {
	current := &Account{ID: 10, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"oauth_flow": "siwc"}}
	require.NoError(t, EnsureOpenAISiwcCreationDraft(current, ""))
	original := current.GetCredential(OpenAISiwcCreationDraftKey)
	for _, credentials := range []map[string]any{{"oauth_flow": "siwc"}, {"oauth_flow": "siwc", "siwc_authorization_status": "authorized", "access_token": "synthetic", OpenAISiwcCreationDraftKey: "forged"}} {
		result := FinalizeOpenAISiwcCreationDraft(current, credentials)
		require.Equal(t, original, result[OpenAISiwcCreationDraftKey])
	}
	existing := *current
	existing.Credentials = map[string]any{"oauth_flow": "siwc", "siwc_authorization_status": "revoked"}
	require.NotContains(t, FinalizeOpenAISiwcCreationDraft(&existing, current.Credentials), OpenAISiwcCreationDraftKey)
	require.False(t, CanCancelOpenAISiwcCreationDraft(&existing, strings.Repeat("a", 64)))
	require.Equal(t, original, current.GetCredential(OpenAISiwcCreationDraftKey))
}

func TestSIWCCreationDraftAuditRedaction(t *testing.T) {
	require.NotContains(t, RedactAuditBody([]byte(`{"siwc_draft_token":"synthetic-private-owner","credentials":{"_siwc_creation_draft":"synthetic-owner-hash"}}`), "application/json"), "synthetic")
}

type siwcDraftExpiryRepo struct {
	AccountRepository
	steps      []string
	cleanupErr error
}

func (r *siwcDraftExpiryRepo) AutoPauseExpiredAccounts(ctx context.Context, _ time.Time) (int64, error) {
	r.steps = append(r.steps, "pause")
	return 1, ctx.Err()
}
func (r *siwcDraftExpiryRepo) CleanupExpiredOpenAISiwcDrafts(ctx context.Context, _ time.Time) error {
	r.steps = append(r.steps, "drafts")
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.cleanupErr
}
func TestSIWCCreationDraftCleanupPreservesExistingExpiryMaintenance(t *testing.T) {
	repo := &siwcDraftExpiryRepo{cleanupErr: errors.New("synthetic cleanup failure")}
	svc := NewAccountExpiryService(repo, time.Minute)
	svc.runOnce()
	svc.runOnce()
	require.Equal(t, []string{"pause", "drafts", "pause", "drafts"}, repo.steps)
}
