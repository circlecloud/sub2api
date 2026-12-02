//go:build unit

package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

func TestAdminService_OpenAIPrivacy_AccountTypes(t *testing.T) {
	t.Parallel()

	for _, force := range []bool{false, true} {
		operation := "ensure"
		if force {
			operation = "force"
		}
		for _, accountType := range []string{AccountTypeOAuth, AccountTypeWeb, AccountTypeAPIKey} {
			for _, scenario := range []string{"openai", "other_platform", "shadow", "missing_token", "already_set"} {
				t.Run(operation+"/"+accountType+"/"+scenario, func(t *testing.T) {
					calls := 0
					svc := &adminServiceImpl{
						accountRepo: &mockAccountRepoForGemini{},
						privacyClientFactory: func(string) (*req.Client, error) {
							calls++
							return nil, errors.New("factory failed")
						},
					}
					account := &Account{
						ID: 101, Platform: PlatformOpenAI, Type: accountType,
						Credentials: map[string]any{"access_token": "token-1"},
					}
					switch scenario {
					case "other_platform":
						account.Platform = PlatformAntigravity
					case "shadow":
						parentID := int64(1)
						account.ParentAccountID = &parentID
					case "missing_token":
						account.Credentials = nil
					case "already_set":
						account.Extra = map[string]any{"privacy_mode": PrivacyModeTrainingOff}
					}

					var got string
					if force {
						got = svc.ForceOpenAIPrivacy(context.Background(), account)
					} else {
						got = svc.EnsureOpenAIPrivacy(context.Background(), account)
					}
					wantCall := accountType != AccountTypeAPIKey && (scenario == "openai" || (force && scenario == "already_set"))
					if wantCall {
						require.Equal(t, 1, calls)
						require.Equal(t, PrivacyModeFailed, got)
						if force {
							require.Equal(t, PrivacyModeFailed, account.Extra["privacy_mode"])
						}
					} else {
						require.Zero(t, calls)
						require.Empty(t, got)
					}
				})
			}
		}
	}
}

func TestAdminService_EnsureOpenAIPrivacy_RetriesNonSuccessModes(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{PrivacyModeFailed, PrivacyModeCFBlocked} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			privacyCalls := 0
			svc := &adminServiceImpl{
				accountRepo: &mockAccountRepoForGemini{},
				privacyClientFactory: func(proxyURL string) (*req.Client, error) {
					privacyCalls++
					return nil, errors.New("factory failed")
				},
			}

			account := &Account{
				ID:       101,
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Credentials: map[string]any{
					"access_token": "token-1",
				},
				Extra: map[string]any{
					"privacy_mode": mode,
				},
			}

			got := svc.EnsureOpenAIPrivacy(context.Background(), account)

			require.Equal(t, PrivacyModeFailed, got)
			require.Equal(t, 1, privacyCalls)
		})
	}
}

func TestTokenRefreshService_ensureOpenAIPrivacy_RetriesNonSuccessModes(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{
		TokenRefresh: config.TokenRefreshConfig{
			MaxRetries:          1,
			RetryBackoffSeconds: 0,
		},
	}

	for _, mode := range []string{PrivacyModeFailed, PrivacyModeCFBlocked} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			service := NewTokenRefreshService(&tokenRefreshAccountRepo{}, nil, nil, nil, nil, nil, nil, nil, cfg, nil, nil, nil)
			privacyCalls := 0
			service.SetPrivacyDeps(func(proxyURL string) (*req.Client, error) {
				privacyCalls++
				return nil, errors.New("factory failed")
			}, nil)

			account := &Account{
				ID:       202,
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Credentials: map[string]any{
					"access_token": "token-2",
				},
				Extra: map[string]any{
					"privacy_mode": mode,
				},
			}

			service.ensureOpenAIPrivacy(context.Background(), account)

			require.Equal(t, 1, privacyCalls)
		})
	}
}
