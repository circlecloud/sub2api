package repository

import (
	"context"
	"strings"

	entsql "entgo.io/ent/dialect/sql"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Match the Unicode whitespace recognized by strings.TrimSpace.
const openAILoginIdentityWhitespace = "\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"

// FindOpenAILoginIdentity finds a main account by its account type and both
// upstream identity IDs, including its existing configuration and groups.
func (r *accountRepository) FindOpenAILoginIdentity(ctx context.Context, accountType, chatGPTAccountID, chatGPTUserID string) (*service.Account, error) {
	accountType = strings.TrimSpace(accountType)
	chatGPTAccountID = strings.TrimSpace(chatGPTAccountID)
	chatGPTUserID = strings.TrimSpace(chatGPTUserID)
	if (accountType != service.AccountTypeWeb && accountType != service.AccountTypeOAuth) || chatGPTAccountID == "" || chatGPTUserID == "" {
		return nil, nil
	}

	accounts, err := clientFromContext(ctx, r.client).Account.Query().Where(
		dbaccount.PlatformEQ(service.PlatformOpenAI),
		dbaccount.TypeEQ(accountType),
		dbaccount.ParentAccountIDIsNil(),
		dbaccount.DeletedAtIsNil(),
		func(s *entsql.Selector) {
			column := s.C(dbaccount.FieldCredentials)
			for _, identity := range [][2]string{{"chatgpt_account_id", chatGPTAccountID}, {"chatgpt_user_id", chatGPTUserID}} {
				s.Where(entsql.P(func(b *entsql.Builder) {
					b.WriteString("jsonb_typeof(" + column + " -> ").Arg(identity[0]).
						WriteString(") = 'string' AND BTRIM(" + column + " ->> ").Arg(identity[0]).
						WriteString(", ").Arg(openAILoginIdentityWhitespace).WriteString(") = ").Arg(identity[1])
				}))
			}
		},
	).All(ctx)
	if err != nil {
		return nil, err
	}
	candidates := accounts[:0]
	for _, account := range accounts {
		current := accountEntityToService(account)
		if !current.IsOpenAIPersonalAccessToken() && !current.IsOpenAIAgentIdentity() {
			candidates = append(candidates, account)
		}
	}
	accounts = candidates
	if len(accounts) == 0 {
		return nil, nil
	}
	if len(accounts) > 1 {
		return nil, infraerrors.New(409, "OPENAI_LOGIN_IDENTITY_CONFLICT", "Multiple accounts match this OpenAI login identity; resolve the account conflict before retrying")
	}
	converted, err := r.accountsToService(ctx, accounts)
	if err != nil {
		return nil, err
	}
	return &converted[0], nil
}
