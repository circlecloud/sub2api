package repository

import (
	"context"
	"errors"
	"time"

	"entgo.io/ent/dialect/sql"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbpredicate "github.com/Wei-Shaw/sub2api/ent/predicate"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func formalAccountPredicate() dbpredicate.Account {
	return func(selector *sql.Selector) {
		selector.Where(sql.ExprP("COALESCE(" + selector.C(dbaccount.FieldCredentials) + " ->> '_siwc_creation_draft', '') = ''"))
	}
}

// The same row lock serializes cancellation with controlled authorization CAS.
// A completed authorization or an unrelated creation session is never deleted.
func (r *accountRepository) CancelOpenAISiwcCreationDraft(ctx context.Context, id int64, ownerKey string) error {
	err := r.WithLockedAccount(ctx, id, func(txCtx context.Context, current *service.Account) error {
		if !service.CanCancelOpenAISiwcCreationDraft(current, ownerKey) {
			return nil
		}
		return r.Delete(txCtx, id)
	})
	if errors.Is(err, service.ErrAccountNotFound) {
		return nil
	}
	return err
}

// CleanupExpiredOpenAISiwcDrafts bounds orphan retention after a browser exits
// before receiving the ID. Authorization sessions expire well before 24 hours.
func (r *accountRepository) CleanupExpiredOpenAISiwcDrafts(ctx context.Context, now time.Time) error {
	cutoff := now.Add(-24 * time.Hour)
	drafts, err := r.client.Account.Query().Where(dbaccount.CreatedAtLT(cutoff), func(s *sql.Selector) {
		s.Where(sql.ExprP("COALESCE(" + s.C(dbaccount.FieldCredentials) + " ->> '_siwc_creation_draft', '') <> ''"))
	}).Order(dbaccount.ByID()).Limit(100).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range drafts {
		err := r.WithLockedAccount(ctx, row.ID, func(txCtx context.Context, current *service.Account) error {
			if !current.IsOpenAISiwc() || current.GetCredential(service.OpenAISiwcCreationDraftKey) == "" || !current.CreatedAt.Before(cutoff) || service.ValidateOpenAISiwcInferenceAccount(current) == nil {
				return nil
			}
			return r.Delete(txCtx, current.ID)
		})
		if err != nil && !errors.Is(err, service.ErrAccountNotFound) {
			return err
		}
	}
	return nil
}
