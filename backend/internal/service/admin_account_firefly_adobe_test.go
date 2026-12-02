package service

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/stretchr/testify/require"
)

type adobeAdminRepo struct {
	adobeAuthRepo
	creates   int
	edits     int
	failWrite bool
	conflict  bool
}

func (r *adobeAdminRepo) CreateWithAccountGroups(_ context.Context, a *Account, groups []AccountGroup) error {
	r.creates++
	if r.failWrite {
		return errors.New("database unavailable")
	}
	a.ID = 17
	a.AccountGroups = groups
	r.account = a
	return nil
}
func (r *adobeAdminRepo) UpdateFireFlyAccountIfUnchanged(_ context.Context, expected, updated *Account, groups *[]int64) (bool, error) {
	r.edits++
	if r.failWrite {
		return false, errors.New("database unavailable")
	}
	if r.conflict {
		return false, nil
	}
	r.account = updated
	return true, nil
}

func TestFireFlyAdobeCreateValidationBeforePersistence(t *testing.T) {
	for _, authErr := range []error{nil, ErrFireFlyAdobeReauth} {
		repo := &adobeAdminRepo{}
		auth := NewFireFlyAdobeAuthService(repo, nil, nil)
		auth.exchange = func(context.Context, string, *Proxy) (map[string]any, error) {
			require.Equal(t, 0, repo.creates)
			if authErr != nil {
				return nil, authErr
			}
			return adobeTestCredentials(), nil
		}
		admin := &adminServiceImpl{accountRepo: repo, accountDuplicateRepo: repo, fireFlyAdobeAuth: auth}
		a, err := admin.CreateAccount(context.Background(), &CreateAccountInput{Name: "Adobe", Platform: PlatformOpenAI, Type: AccountTypeFireFly, Credentials: map[string]any{"auth_mode": "adobe", "cookie_header": "sid=test"}, SkipDefaultGroupBind: true})
		if authErr != nil {
			require.ErrorIs(t, err, authErr)
			require.Equal(t, 0, repo.creates)
			require.Nil(t, repo.account)
		} else {
			require.NoError(t, err)
			require.Equal(t, 1, repo.creates)
			require.True(t, a.Schedulable)
			require.True(t, a.AutoPauseOnExpired)
			require.Equal(t, StatusActive, a.Status)
			require.Nil(t, a.ExpiresAt)
			require.Equal(t, "token", a.GetCredential("access_token"))
		}
	}
}

func TestFireFlyAdobeEditPreservesIdentityAndRejectsEmptyCookie(t *testing.T) {
	for _, credentials := range []map[string]any{nil, {}, {"auth_mode": "adobe"}, {"cookie_header": ""}, {"auth_mode": "anonymous"}, {"access_token": "forged"}} {
		repo := &adobeAdminRepo{adobeAuthRepo: adobeAuthRepo{account: adobeTestAccount()}}
		repo.account.Name = "Original"
		original := maps.Clone(repo.account.Credentials)
		auth := NewFireFlyAdobeAuthService(repo, nil, nil)
		auth.exchange = func(context.Context, string, *Proxy) (map[string]any, error) {
			t.Fatal("ordinary edits must not contact IMS")
			return nil, nil
		}
		admin := &adminServiceImpl{accountRepo: repo, fireFlyAdobeAuth: auth}
		_, err := admin.UpdateAccount(context.Background(), 17, &UpdateAccountInput{Name: "Edited", Credentials: credentials})
		if _, has := credentials["cookie_header"]; has || credentials["auth_mode"] == "anonymous" || credentials["access_token"] != nil {
			require.Error(t, err)
			require.Equal(t, 0, repo.edits)
			require.Equal(t, "Original", repo.account.Name)
		} else {
			require.NoError(t, err)
			require.Equal(t, 1, repo.edits)
			require.Equal(t, "Edited", repo.account.Name)
		}
		require.Equal(t, original, repo.account.Credentials)
	}
}

func TestFireFlyAdobeReplacementFailurePreservesEntireAccount(t *testing.T) {
	for _, scenario := range []string{"auth", "write", "conflict", "success"} {
		t.Run(scenario, func(t *testing.T) {
			repo := &adobeAdminRepo{adobeAuthRepo: adobeAuthRepo{account: adobeTestAccount()}, failWrite: scenario == "write", conflict: scenario == "conflict"}
			repo.account.Name = "Original"
			repo.account.Extra = map[string]any{"preserved": true}
			auth := NewFireFlyAdobeAuthService(repo, nil, nil)
			auth.exchange = func(context.Context, string, *Proxy) (map[string]any, error) {
				if scenario == "auth" {
					return nil, ErrFireFlyAdobeReauth
				}
				return adobeTestCredentials(), nil
			}
			admin := &adminServiceImpl{accountRepo: repo, fireFlyAdobeAuth: auth}
			_, err := admin.UpdateAccount(context.Background(), 17, &UpdateAccountInput{Name: "Edited", Credentials: map[string]any{"cookie_header": "sid=new"}})
			if scenario == "success" {
				require.NoError(t, err)
				require.Equal(t, "Edited", repo.account.Name)
				require.Equal(t, "token", repo.account.GetCredential("access_token"))
			} else {
				require.Error(t, err)
				require.Equal(t, "Original", repo.account.Name)
				require.Equal(t, "ims_sid=old", repo.account.GetCredential("cookie_header"))
				require.Equal(t, map[string]any{"preserved": true}, repo.account.Extra)
			}
		})
	}
}
