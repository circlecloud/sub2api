package repository

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestFindOpenAILoginIdentityRequiresBothIDsAndLoginType(t *testing.T) {
	repo := &accountRepository{}
	for _, tc := range []struct{ accountType, accountID, userID string }{
		{service.AccountTypeAPIKey, "account", "user"},
		{"", "account", "user"},
		{service.AccountTypeOAuth, "", "user"},
		{service.AccountTypeWeb, " \t\u3000", "user"},
		{service.AccountTypeOAuth, "account", ""},
		{service.AccountTypeWeb, "account", " \n\u00a0"},
	} {
		account, err := repo.FindOpenAILoginIdentity(context.Background(), tc.accountType, tc.accountID, tc.userID)
		require.NoError(t, err)
		require.Nil(t, account)
	}
}
