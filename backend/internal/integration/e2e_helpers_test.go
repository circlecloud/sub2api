//go:build e2e

package integration

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func validateE2EBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("BASE_URL must explicitly point to an isolated E2E test service")
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return "", errors.New("BASE_URL must be an absolute HTTP or HTTPS URL")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" ||
		(parsed.Path != "" && parsed.Path != "/") {
		return "", errors.New("BASE_URL must contain only the test service origin, without credentials, path, query or fragment")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

type e2eResponse struct {
	Code    *int            `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// requestE2E checks the HTTP and JSON envelope without logging response credentials.
func requestE2E(t *testing.T, method, path string, payload any, token string, wantStatus int) e2eResponse {
	t.Helper()

	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("%s %s: could not encode request JSON", method, path)
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(method, baseURL+path, body)
	if err != nil {
		t.Fatalf("%s %s: could not create request", method, path)
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: request failed: %v", method, path, err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			t.Errorf("%s %s: could not close response body: %v", method, path, err)
		}
	}()
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s %s: expected HTTP %d, got %d", method, path, wantStatus, resp.StatusCode)
	}
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		t.Fatalf("%s %s: expected application/json response", method, path)
	}

	const maxResponseBytes = 1 << 20
	encoded, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		t.Fatalf("%s %s: could not read response body: %v", method, path, err)
	}
	if len(encoded) > maxResponseBytes {
		t.Fatalf("%s %s: response exceeded %d bytes", method, path, maxResponseBytes)
	}
	var result e2eResponse
	if err := json.Unmarshal(encoded, &result); err != nil {
		t.Fatalf("%s %s: invalid JSON response envelope", method, path)
	}
	wantCode := 0
	if wantStatus != http.StatusOK {
		wantCode = wantStatus
	}
	if result.Code == nil || *result.Code != wantCode || strings.TrimSpace(result.Message) == "" {
		t.Fatalf("%s %s: invalid response code or message", method, path)
	}
	return result
}

func requestE2EJSON(t *testing.T, method, path string, payload any, token string, target any) {
	t.Helper()
	result := requestE2E(t, method, path, payload, token, http.StatusOK)
	data := bytes.TrimSpace(result.Data)
	if len(data) == 0 || (data[0] != '{' && data[0] != '[') {
		t.Fatalf("%s %s: response data must be a JSON object or array", method, path)
	}
	if err := json.Unmarshal(data, target); err != nil {
		t.Fatalf("%s %s: response data has an invalid structure", method, path)
	}
}

// JWT structure and claims are checked here; /auth/me verifies the signature on the server.
func assertE2EJWT(t *testing.T, token string, user e2eUser) {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatal("access_token must be a signed JWT")
	}
	headerJSON, headerErr := base64.RawURLEncoding.DecodeString(parts[0])
	claimsJSON, claimsErr := base64.RawURLEncoding.DecodeString(parts[1])
	signature, signatureErr := base64.RawURLEncoding.DecodeString(parts[2])
	if headerErr != nil || claimsErr != nil || signatureErr != nil || len(signature) != 32 {
		t.Fatal("access_token contains invalid JWT segments")
	}
	var header struct {
		Algorithm string `json:"alg"`
		Type      string `json:"typ"`
	}
	if err := json.Unmarshal(headerJSON, &header); err != nil || header.Algorithm != "HS256" || header.Type != "JWT" {
		t.Fatal("access_token has an invalid JWT header")
	}
	var claims struct {
		UserID    int64  `json:"user_id"`
		Email     string `json:"email"`
		Role      string `json:"role"`
		ExpiresAt int64  `json:"exp"`
		IssuedAt  int64  `json:"iat"`
		NotBefore int64  `json:"nbf"`
	}
	if err := json.Unmarshal(claimsJSON, &claims); err != nil {
		t.Fatal("access_token has invalid JWT claims")
	}
	if claims.UserID != user.ID || claims.Email != user.Email || claims.Role != user.Role {
		t.Fatal("access_token identity does not match the test user")
	}
	now := time.Now().Unix()
	if claims.ExpiresAt <= now || claims.IssuedAt <= 0 || claims.IssuedAt > now+30 ||
		claims.ExpiresAt <= claims.IssuedAt || claims.NotBefore <= 0 || claims.NotBefore > now+30 {
		t.Fatal("access_token has invalid JWT validity timestamps")
	}
}
