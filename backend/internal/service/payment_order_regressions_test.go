package service

import (
	"testing"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

func TestPaymentOrderQueryReferenceUsesOutTradeNoForMiaoPayRegression(t *testing.T) {
	t.Parallel()

	order := &dbent.PaymentOrder{
		PaymentType:    payment.TypeMiaoPay,
		OutTradeNo:     "sub2_miaopay_order_42",
		PaymentTradeNo: "miaopay-upstream-transaction-42",
	}

	require.Equal(t, "sub2_miaopay_order_42", paymentOrderQueryReference(order, nil))
}

func TestHasPendingOrderProtectedConfigChangeRejectsMiaoPayAPIBaseRegression(t *testing.T) {
	t.Parallel()

	currentConfig := map[string]string{
		"appId":     "miaopay-app-test",
		"secretKey": "miaopay-secret-test",
		"apiBase":   "https://miaopay-api.example.com",
	}
	nextConfig := map[string]string{
		"appId":     "miaopay-app-test",
		"secretKey": "miaopay-secret-test",
		"apiBase":   "https://miaopay-api-v2.example.com",
	}

	require.True(t, hasPendingOrderProtectedConfigChange(payment.TypeMiaoPay, currentConfig, nextConfig))
}
