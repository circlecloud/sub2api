//go:build unit

package provider

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

func TestNewMiaoPay(t *testing.T) {
	t.Parallel()

	validConfig := map[string]string{
		"appId":     "app-test",
		"secretKey": "secret-test",
		"notifyUrl": "https://merchant.example.com/miaopay/notify",
	}

	withOverride := func(overrides map[string]string) map[string]string {
		cfg := make(map[string]string, len(validConfig)+len(overrides))
		for key, value := range validConfig {
			cfg[key] = value
		}
		for key, value := range overrides {
			cfg[key] = value
		}
		return cfg
	}

	tests := []struct {
		name      string
		config    map[string]string
		wantErr   bool
		errSubstr string
		wantBase  string
	}{
		{
			name:     "valid config uses default api base",
			config:   validConfig,
			wantBase: defaultMiaoPayAPIBase,
		},
		{
			name:      "missing appId",
			config:    withOverride(map[string]string{"appId": ""}),
			wantErr:   true,
			errSubstr: "appId",
		},
		{
			name:      "missing secretKey",
			config:    withOverride(map[string]string{"secretKey": ""}),
			wantErr:   true,
			errSubstr: "secretKey",
		},
		{
			name:      "missing notifyUrl",
			config:    withOverride(map[string]string{"notifyUrl": ""}),
			wantErr:   true,
			errSubstr: "notifyUrl",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			provider, err := NewMiaoPay("miaopay-instance", tt.config)
			if tt.wantErr {
				require.Error(t, err)
				require.Contains(t, err.Error(), tt.errSubstr)
				return
			}

			require.NoError(t, err)
			require.NotNil(t, provider)
			require.Equal(t, "miaopay-instance", provider.instanceID)
			require.Equal(t, tt.wantBase, provider.config["apiBase"])
		})
	}
}

func TestMiaoPaySignUsesSortedUppercaseMD5(t *testing.T) {
	t.Parallel()

	sign := miaoPaySign(map[string]string{
		"timestamp":  "1700000000",
		"outOrderId": "sub2_1",
		"appid":      "app_123",
		"nonce":      "abcdef1234567890abcdef1234567890",
		"sign":       "ignored",
	}, "secret")

	require.Equal(t, "2246780DA549AEA4DFA65BC50193DF5E", sign)
}

func TestMiaoPayMerchantIdentityMetadata(t *testing.T) {
	t.Parallel()

	provider, err := NewMiaoPay("miaopay-instance", map[string]string{
		"appId":     "app-test",
		"secretKey": "secret-test",
		"notifyUrl": "https://merchant.example.com/miaopay/notify",
	})
	require.NoError(t, err)

	metadata := provider.MerchantIdentityMetadata()
	require.Equal(t, "app-test", metadata["appid"])
}

func TestMiaoPayCreatePaymentPostsSignedJSON(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/create", r.URL.Path)
		require.Contains(t, r.Header.Get("Content-Type"), "application/json")
		require.Contains(t, r.Header.Get("Content-Type"), "charset=utf-8")

		payload := decodeMiaoPayRequestBody(t, r.Body)
		require.Equal(t, "app-test", miaoPayLookupStringValue(payload, "appid"))
		require.Equal(t, "sub2_create_123", miaoPayLookupStringValue(payload, "outOrderId"))
		require.Equal(t, "88.00", miaoPayLookupStringValue(payload, "amount"))
		require.Equal(t, "Balance recharge", miaoPayLookupStringValue(payload, "subject"))
		require.Equal(t, "https://merchant.example.com/miaopay/notify", miaoPayLookupStringValue(payload, "notifyUrl"))
		require.Equal(t, "miaopay-user", miaoPayLookupStringValue(payload, "username"))
		require.Equal(t, "miaopay-user@example.com", miaoPayLookupStringValue(payload, "uuid"))
		require.Empty(t, miaoPayLookupStringValue(payload, "return_url", "returnUrl"))
		assertMiaoPayNonce(t, miaoPayLookupStringValue(payload, "nonce"))

		params := miaoPayScalarStringMap(payload)
		require.True(t, miaoPayVerifySign(params, "secret-test", miaoPayLookupStringValue(payload, "sign")))

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200,"msg":"ok","data":{"order_id":"miao_upstream_create_123","amount":"88.00","url":"https://checkout.example.com/pay/sub2_create_123"}}`))
	}))
	defer server.Close()

	provider, err := NewMiaoPay("miaopay-instance", map[string]string{
		"appId":     "app-test",
		"secretKey": "secret-test",
		"notifyUrl": "https://merchant.example.com/miaopay/notify",
		"apiBase":   server.URL,
	})
	require.NoError(t, err)

	createReq := payment.CreatePaymentRequest{
		OrderID:   "sub2_create_123",
		Amount:    "88.00",
		Subject:   "Balance recharge",
		ReturnURL: "https://app.example.com/payment/result",
	}
	setCreatePaymentRequestStringField(&createReq, "UserName", "miaopay-user")
	setCreatePaymentRequestStringField(&createReq, "UserEmail", "miaopay-user@example.com")

	resp, err := provider.CreatePayment(context.Background(), createReq)
	require.NoError(t, err)
	require.Equal(t, "miao_upstream_create_123", resp.TradeNo)
	require.Equal(t, "https://checkout.example.com/pay/sub2_create_123", resp.PayURL)
	require.Equal(t, "https://checkout.example.com/pay/sub2_create_123", resp.QRCode)
}

func TestMiaoPayCreatePaymentFallsBackToEmailForUsername(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/create", r.URL.Path)

		payload := decodeMiaoPayRequestBody(t, r.Body)
		require.Equal(t, "fallback@example.com", miaoPayLookupStringValue(payload, "username"))
		require.Equal(t, "fallback@example.com", miaoPayLookupStringValue(payload, "uuid"))

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200,"msg":"ok","data":{"order_id":"miao_upstream_create_fallback","amount":"18.00","url":"https://checkout.example.com/pay/sub2_create_fallback"}}`))
	}))
	defer server.Close()

	provider, err := NewMiaoPay("miaopay-instance", map[string]string{
		"appId":     "app-test",
		"secretKey": "secret-test",
		"notifyUrl": "https://merchant.example.com/miaopay/notify",
		"apiBase":   server.URL,
	})
	require.NoError(t, err)

	createReq := payment.CreatePaymentRequest{
		OrderID: "sub2_create_fallback",
		Amount:  "18.00",
		Subject: "Subscription renew",
	}
	setCreatePaymentRequestStringField(&createReq, "UserName", "")
	setCreatePaymentRequestStringField(&createReq, "UserEmail", "fallback@example.com")

	resp, err := provider.CreatePayment(context.Background(), createReq)
	require.NoError(t, err)
	require.Equal(t, "miao_upstream_create_fallback", resp.TradeNo)
	require.Equal(t, "https://checkout.example.com/pay/sub2_create_fallback", resp.PayURL)
}

func TestMiaoPayQueryOrderMapsRefundedStatus(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/query", r.URL.Path)
		payload := decodeMiaoPayRequestBody(t, r.Body)
		require.Equal(t, "sub2_query_123", miaoPayLookupStringValue(payload, "id"))
		assertMiaoPayNonce(t, miaoPayLookupStringValue(payload, "nonce"))
		require.True(t, miaoPayVerifySign(miaoPayScalarStringMap(payload), "secret-test", miaoPayLookupStringValue(payload, "sign")))

		_, _ = w.Write([]byte(`{"code":200,"status":200,"msg":"ok","data":{"appid":"app-from-upstream","status":2,"refund_status":3,"pay_channel":"2","amount":"66.66","paid_at":"2026-04-23T08:00:00Z","order_id":"upstream-order-1"}}`))
	}))
	defer server.Close()

	provider, err := NewMiaoPay("miaopay-instance", map[string]string{
		"appId":     "app-test",
		"secretKey": "secret-test",
		"notifyUrl": "https://merchant.example.com/miaopay/notify",
		"apiBase":   server.URL,
	})
	require.NoError(t, err)

	resp, err := provider.QueryOrder(context.Background(), "sub2_query_123")
	require.NoError(t, err)
	require.Equal(t, "upstream-order-1", resp.TradeNo)
	require.Equal(t, payment.ProviderStatusRefunded, resp.Status)
	require.Equal(t, 66.66, resp.Amount)
	require.Equal(t, "2026-04-23T08:00:00Z", resp.PaidAt)
	require.Equal(t, "app-from-upstream", resp.Metadata["appid"])
	require.Equal(t, "3", resp.Metadata["refund_status"])
	require.Equal(t, "2", resp.Metadata["pay_channel"])
	require.Equal(t, "upstream-order-1", resp.Metadata["order_id"])
}

func TestMiaoPayVerifyNotificationMapsTradeNoAndOrderID(t *testing.T) {
	t.Parallel()

	provider, err := NewMiaoPay("miaopay-instance", map[string]string{
		"appId":     "app-test",
		"secretKey": "secret-test",
		"notifyUrl": "https://merchant.example.com/miaopay/notify",
	})
	require.NoError(t, err)

	data := map[string]string{
		"appid":         "app-from-upstream",
		"order_id":      "miao-upstream-123",
		"out_order_id":  "sub2_notify_123",
		"status":        "2",
		"refund_status": "0",
		"pay_channel":   "1",
		"amount":        "18.88",
	}
	raw, err := json.Marshal(map[string]any{
		"appid":         data["appid"],
		"order_id":      data["order_id"],
		"out_order_id":  data["out_order_id"],
		"status":        data["status"],
		"refund_status": data["refund_status"],
		"pay_channel":   data["pay_channel"],
		"amount":        data["amount"],
		"sign":          miaoPaySign(data, "secret-test"),
	})
	require.NoError(t, err)

	notification, err := provider.VerifyNotification(context.Background(), string(raw), nil)
	require.NoError(t, err)
	require.Equal(t, "sub2_notify_123", notification.OrderID)
	require.Equal(t, "miao-upstream-123", notification.TradeNo)
	require.Equal(t, 18.88, notification.Amount)
	require.Equal(t, payment.NotificationStatusSuccess, notification.Status)
	require.Equal(t, "app-from-upstream", notification.Metadata["appid"])
	require.Equal(t, "2", notification.Metadata["status"])
	require.Equal(t, "0", notification.Metadata["refund_status"])
	require.Equal(t, "1", notification.Metadata["pay_channel"])
	require.Equal(t, "miao-upstream-123", notification.Metadata["order_id"])
}

func TestMiaoPayVerifyNotificationRejectsInvalidSign(t *testing.T) {
	t.Parallel()

	provider, err := NewMiaoPay("miaopay-instance", map[string]string{
		"appId":     "app-test",
		"secretKey": "secret-test",
		"notifyUrl": "https://merchant.example.com/miaopay/notify",
	})
	require.NoError(t, err)

	raw := `{"order_id":"miao-upstream-invalid","out_order_id":"sub2_invalid_sign","status":2,"amount":"9.99","sign":"BAD"}`
	_, err = provider.VerifyNotification(context.Background(), raw, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid signature")
}

func TestMiaoPayCancelPayment(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/close", r.URL.Path)
		payload := decodeMiaoPayRequestBody(t, r.Body)
		require.Equal(t, "sub2_close_123", miaoPayLookupStringValue(payload, "id"))
		assertMiaoPayNonce(t, miaoPayLookupStringValue(payload, "nonce"))
		require.True(t, miaoPayVerifySign(miaoPayScalarStringMap(payload), "secret-test", miaoPayLookupStringValue(payload, "sign")))
		_, _ = w.Write([]byte(`{"code":200,"msg":"ok"}`))
	}))
	defer server.Close()

	provider, err := NewMiaoPay("miaopay-instance", map[string]string{
		"appId":     "app-test",
		"secretKey": "secret-test",
		"notifyUrl": "https://merchant.example.com/miaopay/notify",
		"apiBase":   server.URL,
	})
	require.NoError(t, err)

	require.NoError(t, provider.CancelPayment(context.Background(), "sub2_close_123"))
}

func TestMiaoPayGenerateRefundCodePostsSignedJSON(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/generateCode", r.URL.Path)
		require.Contains(t, r.Header.Get("Content-Type"), "application/json")
		payload := decodeMiaoPayRequestBody(t, r.Body)
		require.Equal(t, "miao-refund-order-123", miaoPayLookupStringValue(payload, "id"))
		require.Equal(t, "订单退款", miaoPayLookupStringValue(payload, "type"))
		assertMiaoPayNonce(t, miaoPayLookupStringValue(payload, "nonce"))
		require.True(t, miaoPayVerifySign(miaoPayScalarStringMap(payload), "secret-test", miaoPayLookupStringValue(payload, "sign")))
		_, _ = w.Write([]byte(`{"code":200,"msg":"verification code sent"}`))
	}))
	defer server.Close()

	provider, err := NewMiaoPay("miaopay-instance", map[string]string{
		"appId":     "app-test",
		"secretKey": "secret-test",
		"notifyUrl": "https://merchant.example.com/miaopay/notify",
		"apiBase":   server.URL,
	})
	require.NoError(t, err)

	msg, err := provider.GenerateRefundCode(context.Background(), "miao-refund-order-123")
	require.NoError(t, err)
	require.Equal(t, "verification code sent", msg)
}

func TestMiaoPayRefundRequiresVerificationCode(t *testing.T) {
	t.Parallel()

	provider, err := NewMiaoPay("miaopay-instance", map[string]string{
		"appId":     "app-test",
		"secretKey": "secret-test",
		"notifyUrl": "https://merchant.example.com/miaopay/notify",
	})
	require.NoError(t, err)

	resp, err := provider.Refund(context.Background(), payment.RefundRequest{
		TradeNo: "miao-refund-order-123",
		Amount:  "18.88",
		Reason:  "admin refund",
	})
	require.Nil(t, resp)
	require.Error(t, err)
	require.Contains(t, strings.ToLower(err.Error()), "code")
}

func TestMiaoPayRefundRejectsAmbiguousSuccessEnvelope(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/refund", r.URL.Path)
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer server.Close()

	provider, err := NewMiaoPay("miaopay-instance", map[string]string{
		"appId":     "app-test",
		"secretKey": "secret-test",
		"notifyUrl": "https://merchant.example.com/miaopay/notify",
		"apiBase":   server.URL,
	})
	require.NoError(t, err)

	resp, err := provider.Refund(context.Background(), payment.RefundRequest{
		TradeNo: "miao-refund-order-123",
		Amount:  "18.88",
		Code:    "654321",
		Reason:  "admin refund",
	})
	require.Nil(t, resp)
	require.Error(t, err)
	require.Contains(t, strings.ToLower(err.Error()), "invalid")
}

func TestMiaoPayRefundPostsVerificationCode(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/refund", r.URL.Path)
		payload := decodeMiaoPayRequestBody(t, r.Body)
		require.Equal(t, "miao-refund-order-123", miaoPayLookupStringValue(payload, "id"))
		require.Equal(t, "654321", miaoPayLookupStringValue(payload, "code"))
		require.Equal(t, "admin refund", miaoPayLookupStringValue(payload, "reason"))
		require.Equal(t, 18.88, miaoPayLookupFloatValue(payload, "amount"))
		assertMiaoPayNonce(t, miaoPayLookupStringValue(payload, "nonce"))
		require.True(t, miaoPayVerifySign(miaoPayScalarStringMap(payload), "secret-test", miaoPayLookupStringValue(payload, "sign")))
		_, _ = w.Write([]byte(`{"code":200,"msg":"ok","data":{"refund_id":"refund-123"}}`))
	}))
	defer server.Close()

	provider, err := NewMiaoPay("miaopay-instance", map[string]string{
		"appId":     "app-test",
		"secretKey": "secret-test",
		"notifyUrl": "https://merchant.example.com/miaopay/notify",
		"apiBase":   server.URL,
	})
	require.NoError(t, err)

	resp, err := provider.Refund(context.Background(), payment.RefundRequest{
		TradeNo: "miao-refund-order-123",
		OrderID: "sub2_refund_123",
		Amount:  "18.88",
		Code:    "654321",
		Reason:  "admin refund",
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Equal(t, "miao-refund-order-123", resp.RefundID)
	require.Equal(t, payment.ProviderStatusSuccess, resp.Status)
}

func decodeMiaoPayRequestBody(t *testing.T, body io.Reader) map[string]any {
	t.Helper()

	raw, err := io.ReadAll(body)
	require.NoError(t, err)
	payload, err := miaoPayDecodeJSONMap(string(raw))
	require.NoError(t, err)
	return payload
}

func assertMiaoPayNonce(t *testing.T, nonce string) {
	t.Helper()

	require.Len(t, nonce, 32)
	_, err := hex.DecodeString(nonce)
	require.NoError(t, err)
}

func setCreatePaymentRequestStringField(req *payment.CreatePaymentRequest, fieldName, value string) {
	if req == nil {
		return
	}
	field := reflect.ValueOf(req).Elem().FieldByName(fieldName)
	if !field.IsValid() || !field.CanSet() || field.Kind() != reflect.String {
		return
	}
	field.SetString(value)
}
