package service

import (
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
)

func buildOrderCreatedAuditDetail(req CreateOrderRequest, order *dbent.PaymentOrder, user *User, plan *dbent.SubscriptionPlan, existingSub *UserSubscription) map[string]any {
	detail := map[string]any{
		"payment_type":   strings.TrimSpace(req.PaymentType),
		"order_type":     strings.TrimSpace(req.OrderType),
		"payment_source": NormalizePaymentSource(req.PaymentSource),
	}
	if order != nil {
		detail["pay_amount"] = order.PayAmount
	}

	if plan != nil || strings.TrimSpace(req.OrderType) == payment.OrderTypeSubscription {
		detail["purchase_type"] = payment.OrderTypeSubscription
		if planID := paymentOrderPlanID(order, plan); planID > 0 {
			detail["plan_id"] = planID
		}
		if plan != nil {
			detail["plan_name"] = strings.TrimSpace(plan.Name)
		}
		if groupID := paymentOrderSubscriptionGroupID(order, plan); groupID > 0 {
			detail["group_id"] = groupID
		}
		if validityDays := paymentOrderValidityDays(order, plan); validityDays > 0 {
			detail["validity_days"] = validityDays
		}
		if order != nil {
			detail["plan_amount"] = order.Amount
		}
		if existingSub != nil {
			detail["subscription_days_before"] = existingSub.DaysRemaining()
			detail["subscription_expires_at_before"] = existingSub.ExpiresAt.UTC().Format(time.RFC3339)
		}
		return detail
	}

	detail["purchase_type"] = payment.OrderTypeBalance
	detail["recharge_amount"] = req.Amount
	if user != nil {
		detail["balance_before"] = user.Balance
	}
	if order != nil {
		detail["credited_amount"] = order.Amount
	}
	return detail
}

func buildOrderPaidAuditDetail(providerKey, tradeNo string, paid float64, metadata map[string]string) map[string]any {
	detail := map[string]any{
		"trade_no":    strings.TrimSpace(tradeNo),
		"paid_amount": paid,
	}
	if strings.EqualFold(strings.TrimSpace(providerKey), payment.TypeMiaoPay) {
		if payChannel := strings.TrimSpace(metadata["pay_channel"]); payChannel != "" {
			detail["pay_channel"] = payChannel
			if label := miaoPayPayChannelLabel(payChannel); label != "" {
				detail["pay_channel_label"] = label
			}
		}
	}
	return detail
}

func buildRechargeSuccessAuditDetail(order *dbent.PaymentOrder, balanceBefore, balanceAfter float64, recovered bool) map[string]any {
	detail := map[string]any{
		"balance_before": balanceBefore,
		"balance_after":  balanceAfter,
	}
	if order != nil {
		detail["recharge_code"] = strings.TrimSpace(order.RechargeCode)
		detail["credited_amount"] = order.Amount
		detail["pay_amount"] = order.PayAmount
	}
	if recovered {
		detail["recovered_from_existing_redeem"] = true
	}
	return detail
}

func buildSubscriptionSuccessAuditDetail(order *dbent.PaymentOrder, beforeSub, afterSub *UserSubscription) map[string]any {
	detail := map[string]any{}
	if order != nil {
		if order.PlanID != nil && *order.PlanID > 0 {
			detail["plan_id"] = *order.PlanID
		}
		if order.SubscriptionGroupID != nil && *order.SubscriptionGroupID > 0 {
			detail["group_id"] = *order.SubscriptionGroupID
		}
		if order.SubscriptionDays != nil && *order.SubscriptionDays > 0 {
			detail["validity_days"] = *order.SubscriptionDays
		}
	}
	if beforeSub != nil {
		detail["subscription_days_before"] = beforeSub.DaysRemaining()
		detail["subscription_expires_at_before"] = beforeSub.ExpiresAt.UTC().Format(time.RFC3339)
	} else {
		detail["subscription_days_before"] = 0
	}
	if afterSub != nil {
		detail["subscription_days_after"] = afterSub.DaysRemaining()
		detail["subscription_expires_at_after"] = afterSub.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return detail
}

func miaoPayPayChannelLabel(payChannel string) string {
	switch strings.TrimSpace(payChannel) {
	case "1":
		return "支付宝"
	case "2":
		return "微信"
	default:
		return ""
	}
}

func paymentOrderPlanID(order *dbent.PaymentOrder, plan *dbent.SubscriptionPlan) int64 {
	if order != nil && order.PlanID != nil && *order.PlanID > 0 {
		return *order.PlanID
	}
	if plan != nil {
		return plan.ID
	}
	return 0
}

func paymentOrderSubscriptionGroupID(order *dbent.PaymentOrder, plan *dbent.SubscriptionPlan) int64 {
	if order != nil && order.SubscriptionGroupID != nil && *order.SubscriptionGroupID > 0 {
		return *order.SubscriptionGroupID
	}
	if plan != nil {
		return plan.GroupID
	}
	return 0
}

func paymentOrderValidityDays(order *dbent.PaymentOrder, plan *dbent.SubscriptionPlan) int {
	if order != nil && order.SubscriptionDays != nil && *order.SubscriptionDays > 0 {
		return *order.SubscriptionDays
	}
	if plan != nil && plan.ValidityDays > 0 {
		return plan.ValidityDays
	}
	return 0
}
