package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func TestRetryFulfillment_SubscriptionAppliedButCompletionFailed_DoesNotExtendAgain(t *testing.T) {
	ctx := context.Background()
	client := newPaymentFulfillmentSubscriptionRetryTestClient(t)

	user, err := client.User.Create().
		SetEmail("subscription-retry@example.com").
		SetPasswordHash("hash").
		SetUsername("subscription-retry-user").
		Save(ctx)
	require.NoError(t, err)

	const groupID int64 = 7001
	const validityDays = 30
	paidAt := time.Now().Add(-time.Minute)
	order, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetAmount(19.9).
		SetPayAmount(19.9).
		SetFeeRate(0).
		SetRechargeCode("SUBSCRIPTION-RETRY-COMPLETE-FAILURE").
		SetOutTradeNo("sub2_subscription_retry_complete_failure").
		SetPaymentType(payment.TypeAlipay).
		SetPaymentTradeNo("").
		SetOrderType(payment.OrderTypeSubscription).
		SetSubscriptionGroupID(groupID).
		SetSubscriptionDays(validityDays).
		SetStatus(OrderStatusPaid).
		SetPaidAt(paidAt).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		Save(ctx)
	require.NoError(t, err)

	completedUpdateFailures := 0
	client.PaymentOrder.Use(func(next dbent.Mutator) dbent.Mutator {
		return dbent.MutateFunc(func(ctx context.Context, m dbent.Mutation) (dbent.Value, error) {
			mutation, ok := m.(*dbent.PaymentOrderMutation)
			if !ok {
				return next.Mutate(ctx, m)
			}
			status, ok := mutation.Status()
			if ok && status == OrderStatusCompleted && completedUpdateFailures == 0 {
				completedUpdateFailures++
				return nil, errors.New("injected completed update failure")
			}
			return next.Mutate(ctx, m)
		})
	})

	subRepo := newSubscriptionUserSubRepoStub()
	groupRepo := &subscriptionGroupRepoStub{group: &Group{
		ID:               groupID,
		Status:           payment.EntityStatusActive,
		SubscriptionType: SubscriptionTypeSubscription,
	}}
	subscriptionSvc := NewSubscriptionService(groupRepo, subRepo, nil, client, nil)
	svc := &PaymentService{
		entClient:       client,
		groupRepo:       groupRepo,
		subscriptionSvc: subscriptionSvc,
		providersLoaded: true,
	}

	err = svc.ExecuteSubscriptionFulfillment(ctx, order.ID)
	require.Error(t, err)
	require.ErrorContains(t, err, "mark completed")
	require.Equal(t, 1, completedUpdateFailures)

	failedOrder, err := client.PaymentOrder.Get(ctx, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusFailed, failedOrder.Status)
	require.False(t, svc.hasAuditLog(ctx, order.ID, "SUBSCRIPTION_SUCCESS"),
		"the first success audit is intentionally absent because completeOrder failed before audit write")

	orderNote := fmt.Sprintf("payment order %d", order.ID)
	subAfterFirstRun, err := subRepo.GetByUserIDAndGroupID(ctx, user.ID, groupID)
	require.NoError(t, err)
	require.Equal(t, orderNote, subAfterFirstRun.Notes)
	firstExpiresAt := subAfterFirstRun.ExpiresAt

	err = svc.RetryFulfillment(ctx, order.ID)
	require.NoError(t, err)

	retriedOrder, err := client.PaymentOrder.Get(ctx, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, retriedOrder.Status)
	require.True(t, svc.hasAuditLog(ctx, order.ID, "SUBSCRIPTION_SUCCESS"))

	subAfterRetry, err := subRepo.GetByUserIDAndGroupID(ctx, user.ID, groupID)
	require.NoError(t, err)
	require.Equal(t, firstExpiresAt, subAfterRetry.ExpiresAt,
		"RetryFulfillment must complete the order without extending a subscription already tagged with the same payment order")
	require.Equal(t, 1, paymentFulfillmentExactNoteLineCount(subAfterRetry.Notes, orderNote))
}

func TestSubscriptionNotesContainExactLine(t *testing.T) {
	require.True(t, subscriptionNotesContainExactLine("manual note\npayment order 12\nother", "payment order 12"))
	require.True(t, subscriptionNotesContainExactLine("manual note\r\npayment order 12\r\nother", "payment order 12"))
	require.False(t, subscriptionNotesContainExactLine("payment order 123", "payment order 12"))
	require.False(t, subscriptionNotesContainExactLine("prefix payment order 12", "payment order 12"))
	require.False(t, subscriptionNotesContainExactLine("payment order 12 suffix", "payment order 12"))
}

func newPaymentFulfillmentSubscriptionRetryTestClient(t *testing.T) *dbent.Client {
	t.Helper()

	db, err := sql.Open("sqlite", "file:payment_fulfillment_subscription_retry?mode=memory&cache=shared&_fk=1")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func (s *subscriptionUserSubRepoStub) ExtendExpiry(_ context.Context, subscriptionID int64, newExpiresAt time.Time) error {
	sub := s.byID[subscriptionID]
	if sub == nil {
		return ErrSubscriptionNotFound
	}
	sub.ExpiresAt = newExpiresAt
	sub.UpdatedAt = time.Now()
	return nil
}

func (s *subscriptionUserSubRepoStub) UpdateStatus(_ context.Context, subscriptionID int64, status string) error {
	sub := s.byID[subscriptionID]
	if sub == nil {
		return ErrSubscriptionNotFound
	}
	sub.Status = status
	sub.UpdatedAt = time.Now()
	return nil
}

func (s *subscriptionUserSubRepoStub) UpdateNotes(_ context.Context, subscriptionID int64, notes string) error {
	sub := s.byID[subscriptionID]
	if sub == nil {
		return ErrSubscriptionNotFound
	}
	sub.Notes = notes
	sub.UpdatedAt = time.Now()
	return nil
}

func paymentFulfillmentExactNoteLineCount(notes, line string) int {
	if line == "" {
		return 0
	}
	count := 0
	for _, part := range strings.Split(strings.ReplaceAll(notes, "\r\n", "\n"), "\n") {
		if strings.TrimSuffix(part, "\r") == line {
			count++
		}
	}
	return count
}
