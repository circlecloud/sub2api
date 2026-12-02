//go:build unit

package service

import (
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

func TestBuildOrderCreatedAuditDetailForBalance(t *testing.T) {
	t.Parallel()

	detail := buildOrderCreatedAuditDetail(
		CreateOrderRequest{
			Amount:        12.34,
			PaymentType:   payment.TypeAlipay,
			PaymentSource: "user_checkout",
			OrderType:     payment.OrderTypeBalance,
		},
		&dbent.PaymentOrder{Amount: 15.67, PayAmount: 12.96, OrderType: payment.OrderTypeBalance},
		&User{Balance: 88.8},
		nil,
		nil,
	)

	require.Equal(t, "balance", detail["purchase_type"])
	require.Equal(t, 88.8, detail["balance_before"])
	require.Equal(t, 12.34, detail["recharge_amount"])
	require.Equal(t, 15.67, detail["credited_amount"])
	require.Equal(t, 12.96, detail["pay_amount"])
	require.Equal(t, payment.TypeAlipay, detail["payment_type"])
	require.Equal(t, payment.OrderTypeBalance, detail["order_type"])
	require.Equal(t, "user_checkout", detail["payment_source"])
}

func TestBuildOrderCreatedAuditDetailForSubscription(t *testing.T) {
	t.Parallel()

	groupID := int64(7)
	planID := int64(11)
	validityDays := 30
	beforeExpiresAt := time.Now().Add(9 * 24 * time.Hour).UTC().Truncate(time.Second)
	detail := buildOrderCreatedAuditDetail(
		CreateOrderRequest{
			PaymentType: payment.TypeMiaoPay,
			OrderType:   payment.OrderTypeSubscription,
		},
		&dbent.PaymentOrder{
			Amount:              19.9,
			PayAmount:           19.9,
			OrderType:           payment.OrderTypeSubscription,
			PlanID:              &planID,
			SubscriptionGroupID: &groupID,
			SubscriptionDays:    &validityDays,
		},
		&User{Balance: 3.2},
		&dbent.SubscriptionPlan{ID: planID, Name: "Pro 月卡", GroupID: groupID, Price: 19.9},
		&UserSubscription{GroupID: groupID, ExpiresAt: beforeExpiresAt, Status: SubscriptionStatusActive},
	)

	require.Equal(t, "subscription", detail["purchase_type"])
	require.Equal(t, planID, detail["plan_id"])
	require.Equal(t, "Pro 月卡", detail["plan_name"])
	require.Equal(t, groupID, detail["group_id"])
	require.Equal(t, validityDays, detail["validity_days"])
	require.Equal(t, 19.9, detail["plan_amount"])
	require.Equal(t, 19.9, detail["pay_amount"])
	require.Equal(t, payment.TypeMiaoPay, detail["payment_type"])
	require.Equal(t, payment.OrderTypeSubscription, detail["order_type"])
	require.Contains(t, detail, "subscription_days_before")
	require.Contains(t, detail, "subscription_expires_at_before")
}

func TestBuildOrderPaidAuditDetailIncludesMiaoPayChannel(t *testing.T) {
	t.Parallel()

	detail := buildOrderPaidAuditDetail(payment.TypeMiaoPay, "trade-123", 18.88, map[string]string{"pay_channel": "2"})

	require.Equal(t, "trade-123", detail["trade_no"])
	require.Equal(t, 18.88, detail["paid_amount"])
	require.Equal(t, "2", detail["pay_channel"])
	require.Equal(t, "微信", detail["pay_channel_label"])
}

func TestBuildRechargeSuccessAuditDetail(t *testing.T) {
	t.Parallel()

	detail := buildRechargeSuccessAuditDetail(&dbent.PaymentOrder{RechargeCode: "PAY-1-2", Amount: 25, PayAmount: 20}, 100, 125, false)

	require.Equal(t, "PAY-1-2", detail["recharge_code"])
	require.Equal(t, 25.0, detail["credited_amount"])
	require.Equal(t, 20.0, detail["pay_amount"])
	require.Equal(t, 100.0, detail["balance_before"])
	require.Equal(t, 125.0, detail["balance_after"])
}

func TestBuildSubscriptionSuccessAuditDetail(t *testing.T) {
	t.Parallel()

	groupID := int64(8)
	planID := int64(22)
	validityDays := 60
	beforeExpiresAt := time.Now().Add(5 * 24 * time.Hour).UTC().Truncate(time.Second)
	afterExpiresAt := time.Now().Add(65 * 24 * time.Hour).UTC().Truncate(time.Second)

	detail := buildSubscriptionSuccessAuditDetail(
		&dbent.PaymentOrder{PlanID: &planID, SubscriptionGroupID: &groupID, SubscriptionDays: &validityDays},
		&UserSubscription{GroupID: groupID, ExpiresAt: beforeExpiresAt, Status: SubscriptionStatusActive},
		&UserSubscription{GroupID: groupID, ExpiresAt: afterExpiresAt, Status: SubscriptionStatusActive},
	)

	require.Equal(t, groupID, detail["group_id"])
	require.Equal(t, planID, detail["plan_id"])
	require.Equal(t, validityDays, detail["validity_days"])
	require.Contains(t, detail, "subscription_days_before")
	require.Contains(t, detail, "subscription_days_after")
	require.Contains(t, detail, "subscription_expires_at_before")
	require.Contains(t, detail, "subscription_expires_at_after")
}
