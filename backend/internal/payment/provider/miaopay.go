package provider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/payment"
)

const (
	defaultMiaoPayAPIBase  = "https://pay.c5mc.cn/api"
	miaoPayHTTPTimeout     = 10 * time.Second
	maxMiaoPayResponseSize = 1 << 20
	miaoPayRefundedStatus  = 3
	miaoPayRefundCodeType  = "订单退款"
	miaoPayRefundCodeSent  = "verification code sent"
)

// MiaoPay implements payment.Provider for the MiaoPay gateway.
type MiaoPay struct {
	instanceID string
	config     map[string]string
	httpClient *http.Client
}

// NewMiaoPay creates a new MiaoPay provider instance.
// config keys: appId, secretKey, apiBase, notifyUrl
func NewMiaoPay(instanceID string, config map[string]string) (*MiaoPay, error) {
	normalized := make(map[string]string, len(config)+1)
	for k, v := range config {
		normalized[k] = strings.TrimSpace(v)
	}
	for _, k := range []string{"appId", "secretKey", "notifyUrl"} {
		if normalized[k] == "" {
			return nil, fmt.Errorf("miaopay config missing required key: %s", k)
		}
	}
	if normalized["apiBase"] == "" {
		normalized["apiBase"] = defaultMiaoPayAPIBase
	}
	return &MiaoPay{
		instanceID: instanceID,
		config:     normalized,
		httpClient: &http.Client{Timeout: miaoPayHTTPTimeout},
	}, nil
}

func (m *MiaoPay) Name() string        { return "MiaoPay" }
func (m *MiaoPay) ProviderKey() string { return payment.TypeMiaoPay }
func (m *MiaoPay) SupportedTypes() []payment.PaymentType {
	return []payment.PaymentType{payment.TypeMiaoPay}
}

func (m *MiaoPay) MerchantIdentityMetadata() map[string]string {
	if m == nil {
		return nil
	}
	appID := strings.TrimSpace(m.config["appId"])
	if appID == "" {
		return nil
	}
	return map[string]string{"appid": appID}
}

func (m *MiaoPay) CreatePayment(ctx context.Context, req payment.CreatePaymentRequest) (*payment.CreatePaymentResponse, error) {
	notifyURL := strings.TrimSpace(req.NotifyURL)
	if notifyURL == "" {
		notifyURL = strings.TrimSpace(m.config["notifyUrl"])
	}
	if notifyURL == "" {
		return nil, fmt.Errorf("miaopay notifyUrl is required")
	}

	payload := m.signedPayload(map[string]string{
		"subject":    strings.TrimSpace(req.Subject),
		"amount":     strings.TrimSpace(req.Amount),
		"outOrderId": strings.TrimSpace(req.OrderID),
		"notifyUrl":  notifyURL,
	})
	if username := firstNonEmpty(strings.TrimSpace(req.UserName), strings.TrimSpace(req.UserEmail)); username != "" {
		payload["username"] = username
	}
	if uuid := strings.TrimSpace(req.UserEmail); uuid != "" {
		payload["uuid"] = uuid
	}
	payload["sign"] = miaoPaySign(payload, m.config["secretKey"])

	resp, err := m.postJSON(ctx, "/create", payload)
	if err != nil {
		return nil, fmt.Errorf("miaopay create: %w", err)
	}
	body := miaoPayBusinessPayload(resp)

	tradeNo := firstNonEmpty(
		miaoPayLookupStringValue(body, "order_id", "trade_no", "transaction_id"),
		miaoPayLookupStringValue(resp, "order_id", "trade_no", "transaction_id"),
	)
	payURL := firstNonEmpty(
		miaoPayLookupStringValue(body, "url", "pay_url", "payurl", "payment_url", "cashier_url", "checkout_url", "h5_url"),
		miaoPayLookupStringValue(resp, "url", "pay_url", "payurl", "payment_url", "cashier_url", "checkout_url", "h5_url"),
	)
	if tradeNo == "" {
		return nil, fmt.Errorf("miaopay create: missing order_id in response")
	}
	if payURL == "" {
		return nil, fmt.Errorf("miaopay create: missing url in response")
	}

	return &payment.CreatePaymentResponse{
		TradeNo: tradeNo,
		PayURL:  payURL,
		QRCode:  payURL,
	}, nil
}

func (m *MiaoPay) QueryOrder(ctx context.Context, tradeNo string) (*payment.QueryOrderResponse, error) {
	queryRef := strings.TrimSpace(tradeNo)
	payload := m.signedPayload(map[string]string{"id": queryRef})
	payload["sign"] = miaoPaySign(payload, m.config["secretKey"])

	resp, err := m.postJSON(ctx, "/query", payload)
	if err != nil {
		return nil, fmt.Errorf("miaopay query: %w", err)
	}
	body := miaoPayBusinessPayload(resp)

	metadata := m.MerchantIdentityMetadata()
	metadata = miaoPayMergeMetadata(metadata, map[string]string{
		"appid":         firstNonEmpty(miaoPayLookupStringValue(body, "appid", "app_id"), miaoPayLookupStringValue(resp, "appid", "app_id")),
		"status":        miaoPayLookupStringValue(body, "status"),
		"refund_status": miaoPayLookupStringValue(body, "refund_status"),
		"pay_channel":   firstNonEmpty(miaoPayLookupStringValue(body, "pay_channel", "payChannel"), miaoPayLookupStringValue(resp, "pay_channel", "payChannel")),
		"order_id":      miaoPayLookupStringValue(body, "order_id", "trade_no", "transaction_id"),
	})

	return &payment.QueryOrderResponse{
		TradeNo:  firstNonEmpty(miaoPayLookupStringValue(body, "order_id", "trade_no", "transaction_id"), queryRef),
		Status:   miaoPayProviderQueryStatus(body),
		Amount:   miaoPayLookupFloatValue(body, "amount", "money", "price", "pay_amount"),
		PaidAt:   miaoPayLookupStringValue(body, "paid_at", "pay_time", "success_time", "finish_time"),
		Metadata: metadata,
	}, nil
}

func (m *MiaoPay) VerifyNotification(_ context.Context, rawBody string, _ map[string]string) (*payment.PaymentNotification, error) {
	root, err := miaoPayDecodeJSONMap(rawBody)
	if err != nil {
		return nil, fmt.Errorf("miaopay parse notification: %w", err)
	}
	sign := strings.TrimSpace(miaoPayLookupStringValue(root, "sign"))
	if sign == "" {
		return nil, fmt.Errorf("miaopay notification missing sign")
	}
	if !miaoPayVerifyNotificationSign(root, m.config["secretKey"], sign) {
		return nil, fmt.Errorf("miaopay notification invalid signature")
	}

	body := miaoPayBusinessPayload(root)
	orderID := strings.TrimSpace(firstNonEmpty(
		miaoPayLookupStringValue(body, "out_order_id", "outOrderId"),
		miaoPayLookupStringValue(root, "out_order_id", "outOrderId"),
	))
	if orderID == "" {
		return nil, fmt.Errorf("miaopay notification missing out_order_id")
	}
	tradeNo := strings.TrimSpace(firstNonEmpty(
		miaoPayLookupStringValue(body, "order_id", "trade_no", "transaction_id"),
		miaoPayLookupStringValue(root, "order_id", "trade_no", "transaction_id"),
		orderID,
	))

	metadata := m.MerchantIdentityMetadata()
	metadata = miaoPayMergeMetadata(metadata, map[string]string{
		"appid":         firstNonEmpty(miaoPayLookupStringValue(body, "appid", "app_id"), miaoPayLookupStringValue(root, "appid", "app_id")),
		"status":        miaoPayLookupStringValue(body, "status"),
		"refund_status": miaoPayLookupStringValue(body, "refund_status"),
		"pay_channel":   firstNonEmpty(miaoPayLookupStringValue(body, "pay_channel", "payChannel"), miaoPayLookupStringValue(root, "pay_channel", "payChannel")),
		"order_id":      miaoPayLookupStringValue(body, "order_id", "trade_no", "transaction_id"),
	})

	providerStatus := miaoPayProviderWebhookStatus(body)
	return &payment.PaymentNotification{
		TradeNo:  tradeNo,
		OrderID:  orderID,
		Amount:   miaoPayLookupFloatValue(body, "amount", "money", "price", "pay_amount"),
		Status:   miaoPayNotificationStatus(providerStatus),
		RawData:  rawBody,
		Metadata: metadata,
	}, nil
}

func (m *MiaoPay) GenerateRefundCode(ctx context.Context, tradeNo string) (string, error) {
	refundID := strings.TrimSpace(tradeNo)
	if refundID == "" {
		return "", fmt.Errorf("miaopay refund id is required")
	}

	payload := m.signedPayload(map[string]string{
		"id":   refundID,
		"type": miaoPayRefundCodeType,
	})
	payload["sign"] = miaoPaySign(payload, m.config["secretKey"])

	resp, err := m.postJSON(ctx, "/generateCode", payload)
	if err != nil {
		return "", fmt.Errorf("miaopay generate refund code: %w", err)
	}
	body := miaoPayBusinessPayload(resp)
	message := firstNonEmpty(
		miaoPayLookupStringValue(body, "msg", "message"),
		miaoPayLookupStringValue(resp, "msg", "message"),
		miaoPayRefundCodeSent,
	)
	return message, nil
}

func (m *MiaoPay) Refund(ctx context.Context, req payment.RefundRequest) (*payment.RefundResponse, error) {
	refundID := firstNonEmpty(strings.TrimSpace(req.TradeNo), strings.TrimSpace(req.OrderID))
	if refundID == "" {
		return nil, fmt.Errorf("miaopay refund id is required")
	}
	amount := strings.TrimSpace(req.Amount)
	if amount == "" {
		return nil, fmt.Errorf("miaopay refund amount is required")
	}
	code := strings.TrimSpace(req.Code)
	if code == "" {
		return nil, fmt.Errorf("miaopay refund code is required")
	}

	payload := m.signedPayload(map[string]string{
		"id":     refundID,
		"amount": amount,
		"code":   code,
	})
	if reason := strings.TrimSpace(req.Reason); reason != "" {
		payload["reason"] = reason
	}
	payload["sign"] = miaoPaySign(payload, m.config["secretKey"])
	if _, err := m.postJSON(ctx, "/refund", payload); err != nil {
		return nil, fmt.Errorf("miaopay refund: %w", err)
	}
	return &payment.RefundResponse{RefundID: refundID, Status: payment.ProviderStatusSuccess}, nil
}

func (m *MiaoPay) CancelPayment(ctx context.Context, tradeNo string) error {
	payload := m.signedPayload(map[string]string{"id": strings.TrimSpace(tradeNo)})
	payload["sign"] = miaoPaySign(payload, m.config["secretKey"])
	if _, err := m.postJSON(ctx, "/close", payload); err != nil {
		return fmt.Errorf("miaopay close: %w", err)
	}
	return nil
}

func (m *MiaoPay) signedPayload(extra map[string]string) map[string]string {
	payload := map[string]string{
		"appid":     strings.TrimSpace(m.config["appId"]),
		"timestamp": strconv.FormatInt(time.Now().Unix(), 10),
		"nonce":     miaoPayNonce(),
	}
	for k, v := range extra {
		payload[k] = strings.TrimSpace(v)
	}
	return payload
}

func miaoPayNonce() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err == nil {
		return hex.EncodeToString(buf)
	}
	sum := md5.Sum([]byte(strconv.FormatInt(time.Now().UnixNano(), 10)))
	return hex.EncodeToString(sum[:])
}

func (m *MiaoPay) postJSON(ctx context.Context, path string, payload map[string]string) (map[string]any, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	endpoint := strings.TrimRight(strings.TrimSpace(m.config["apiBase"]), "/") + path
	if endpoint == path {
		endpoint = defaultMiaoPayAPIBase + path
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxMiaoPayResponseSize))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	parsed, err := miaoPayDecodeJSONMap(string(respBody))
	if err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	if err := miaoPayCheckAPIError(parsed); err != nil {
		return nil, err
	}
	return parsed, nil
}

func miaoPayBusinessPayload(root map[string]any) map[string]any {
	if root == nil {
		return nil
	}
	if data, ok := root["data"].(map[string]any); ok {
		return data
	}
	return root
}

func miaoPayDecodeJSONMap(raw string) (map[string]any, error) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var payload map[string]any
	if err := decoder.Decode(&payload); err != nil {
		return nil, err
	}
	if payload == nil {
		return nil, fmt.Errorf("empty json object")
	}
	return payload, nil
}

func miaoPayCheckAPIError(resp map[string]any) error {
	code := miaoPayLookupIntValue(resp, "code")
	status := miaoPayLookupIntValue(resp, "status")
	message := strings.TrimSpace(firstNonEmpty(
		miaoPayLookupStringValue(resp, "msg", "message", "error"),
		miaoPayLookupStringValue(miaoPayBusinessPayload(resp), "msg", "message", "error"),
	))

	isSuccessMessage := false
	if message != "" {
		lowered := strings.ToLower(message)
		isSuccessMessage = lowered == "ok" || lowered == "success" || message == "成功" || strings.Contains(lowered, "success")
	}

	switch {
	case code >= 400 || status >= 400:
		if message == "" {
			message = "request failed"
		}
		return fmt.Errorf("%s", message)
	case code >= 200 && code < 300:
		return nil
	case status >= 200 && status < 300:
		return nil
	case code == 1 || status == 1:
		return nil
	case isSuccessMessage:
		return nil
	case code != 0 || status != 0:
		if message == "" {
			message = "request failed"
		}
		return fmt.Errorf("%s", message)
	case message != "":
		return fmt.Errorf("%s", message)
	default:
		return fmt.Errorf("invalid miaopay response")
	}
}

func miaoPayProviderQueryStatus(body map[string]any) string {
	if miaoPayLookupIntValue(body, "refund_status") == miaoPayRefundedStatus {
		return payment.ProviderStatusRefunded
	}
	switch miaoPayLookupIntValue(body, "status") {
	case 2, 3, 4, 5:
		return payment.ProviderStatusPaid
	case 0, 1:
		return payment.ProviderStatusPending
	default:
		return payment.ProviderStatusPending
	}
}

func miaoPayProviderWebhookStatus(body map[string]any) string {
	if miaoPayLookupIntValue(body, "refund_status") == miaoPayRefundedStatus {
		return payment.ProviderStatusRefunded
	}
	switch miaoPayLookupIntValue(body, "status") {
	case 2, 3, 4, 5:
		return payment.ProviderStatusSuccess
	case 0, 1:
		return payment.ProviderStatusPending
	default:
		return payment.ProviderStatusFailed
	}
}

func miaoPayNotificationStatus(providerStatus string) string {
	switch providerStatus {
	case payment.ProviderStatusPaid, payment.ProviderStatusSuccess:
		return payment.NotificationStatusSuccess
	case payment.ProviderStatusPending:
		return payment.ProviderStatusPending
	case payment.ProviderStatusRefunded:
		return payment.ProviderStatusRefunded
	default:
		return payment.ProviderStatusFailed
	}
}

func miaoPayVerifyNotificationSign(root map[string]any, secret, sign string) bool {
	candidates := []map[string]any{root}
	if data, ok := root["data"].(map[string]any); ok {
		candidates = append(candidates, data)
	}
	for _, candidate := range candidates {
		if miaoPayVerifySign(miaoPayScalarStringMap(candidate), secret, sign) {
			return true
		}
	}
	return false
}

func miaoPayMergeMetadata(base map[string]string, extra map[string]string) map[string]string {
	for key, value := range extra {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if base == nil {
			base = map[string]string{}
		}
		base[key] = value
	}
	return base
}

func miaoPaySign(params map[string]string, secret string) string {
	keys := make([]string, 0, len(params))
	for key := range params {
		if strings.EqualFold(key, "sign") {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var builder strings.Builder
	for idx, key := range keys {
		if idx > 0 {
			_ = builder.WriteByte('&')
		}
		_, _ = builder.WriteString(key)
		_ = builder.WriteByte('=')
		_, _ = builder.WriteString(params[key])
	}
	if builder.Len() > 0 {
		_ = builder.WriteByte('&')
	}
	_, _ = builder.WriteString("key=")
	_, _ = builder.WriteString(strings.TrimSpace(secret))

	hash := md5.Sum([]byte(builder.String()))
	return strings.ToUpper(hex.EncodeToString(hash[:]))
}

func miaoPayVerifySign(params map[string]string, secret, sign string) bool {
	expected := miaoPaySign(params, secret)
	return hmac.Equal([]byte(expected), []byte(strings.ToUpper(strings.TrimSpace(sign))))
}

func miaoPayScalarStringMap(payload map[string]any) map[string]string {
	result := make(map[string]string, len(payload))
	for key, value := range payload {
		if strings.EqualFold(key, "sign") {
			continue
		}
		if scalar, ok := miaoPayScalarString(value); ok {
			result[key] = scalar
		}
	}
	return result
}

func miaoPayScalarString(value any) (string, bool) {
	switch typed := value.(type) {
	case nil:
		return "", false
	case string:
		return typed, true
	case json.Number:
		return typed.String(), true
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(typed), 'f', -1, 64), true
	case int:
		return strconv.Itoa(typed), true
	case int64:
		return strconv.FormatInt(typed, 10), true
	case int32:
		return strconv.FormatInt(int64(typed), 10), true
	case bool:
		if typed {
			return "true", true
		}
		return "false", true
	default:
		return "", false
	}
}

func miaoPayLookupStringValue(value any, keys ...string) string {
	found, ok := miaoPayLookupAnyValue(value, keys...)
	if !ok {
		return ""
	}
	if scalar, ok := miaoPayScalarString(found); ok {
		return strings.TrimSpace(scalar)
	}
	return ""
}

func miaoPayLookupIntValue(value any, keys ...string) int {
	found, ok := miaoPayLookupAnyValue(value, keys...)
	if !ok {
		return 0
	}
	switch typed := found.(type) {
	case json.Number:
		n, err := typed.Int64()
		if err == nil {
			return int(n)
		}
		f, err := typed.Float64()
		if err == nil {
			return int(f)
		}
	case float64:
		return int(typed)
	case float32:
		return int(typed)
	case int:
		return typed
	case int64:
		return int(typed)
	case int32:
		return int(typed)
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(typed))
		if err == nil {
			return n
		}
	}
	return 0
}

func miaoPayLookupFloatValue(value any, keys ...string) float64 {
	found, ok := miaoPayLookupAnyValue(value, keys...)
	if !ok {
		return 0
	}
	switch typed := found.(type) {
	case json.Number:
		f, err := typed.Float64()
		if err == nil {
			return f
		}
	case float64:
		return typed
	case float32:
		return float64(typed)
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case int32:
		return float64(typed)
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err == nil {
			return f
		}
	}
	return 0
}

func miaoPayLookupAnyValue(value any, keys ...string) (any, bool) {
	for _, key := range keys {
		if key == "" {
			continue
		}
		if found, ok := miaoPayLookupAny(value, key); ok {
			return found, true
		}
	}
	return nil, false
}

func miaoPayLookupAny(value any, key string) (any, bool) {
	switch typed := value.(type) {
	case map[string]any:
		for currentKey, currentValue := range typed {
			if strings.EqualFold(currentKey, key) {
				return currentValue, true
			}
		}
		for _, currentValue := range typed {
			if found, ok := miaoPayLookupAny(currentValue, key); ok {
				return found, true
			}
		}
	case []any:
		for _, item := range typed {
			if found, ok := miaoPayLookupAny(item, key); ok {
				return found, true
			}
		}
	}
	return nil, false
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

var (
	_ payment.Provider                 = (*MiaoPay)(nil)
	_ payment.CancelableProvider       = (*MiaoPay)(nil)
	_ payment.MerchantIdentityProvider = (*MiaoPay)(nil)
)
