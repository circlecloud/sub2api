//go:build e2e

package integration

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

type e2eUser struct {
	ID     int64  `json:"id"`
	Email  string `json:"email"`
	Role   string `json:"role"`
	Status string `json:"status"`
}

type e2eAuthResponse struct {
	AccessToken string   `json:"access_token"`
	TokenType   string   `json:"token_type"`
	User        *e2eUser `json:"user"`
}

type e2eTestAccount struct {
	user        e2eUser
	accessToken string
}

type e2eAPIKey struct {
	ID      int64  `json:"id"`
	UserID  int64  `json:"user_id"`
	GroupID int64  `json:"group_id"`
	Key     string `json:"key"`
	Name    string `json:"name"`
	Status  string `json:"status"`
}

// TestUserRegistrationAndLogin verifies authentication using its own fresh user.
func TestUserRegistrationAndLogin(t *testing.T) {
	account := registerAndLoginE2EUser(t)
	assertE2ECurrentUser(t, account.accessToken, account.user)
}

// TestAPIKeyLifecycle verifies local key management and usage with an independent user.
// Real upstream requests are covered separately by the credential-gated gateway tests.
func TestAPIKeyLifecycle(t *testing.T) {
	account := registerAndLoginE2EUser(t)
	assertE2ECurrentUser(t, account.accessToken, account.user)

	groupID := availableE2EGroupID(t, account.accessToken)
	keyName := fmt.Sprintf("e2e-test-key-%d", account.user.ID)
	var created e2eAPIKey
	requestE2EJSON(t, http.MethodPost, "/api/v1/keys", map[string]any{
		"name": keyName, "group_id": groupID,
	}, account.accessToken, &created)
	if created.ID <= 0 {
		t.Fatal("created API key must have a positive ID")
	}
	if created.UserID != account.user.ID || created.Name != keyName {
		t.Fatal("created API key must belong to this test user and request")
	}

	keyPath := fmt.Sprintf("/api/v1/keys/%d", created.ID)
	t.Cleanup(func() {
		var deleted struct {
			Message string `json:"message"`
		}
		requestE2EJSON(t, http.MethodDelete, keyPath, nil, account.accessToken, &deleted)
		if strings.TrimSpace(deleted.Message) == "" {
			t.Error("API key deletion response must confirm the deletion")
		}
		requestE2E(t, http.MethodGet, keyPath, nil, account.accessToken, http.StatusNotFound)
	})

	if created.GroupID != groupID || created.Status != "active" {
		t.Fatal("created API key must be active and bound to the selected group")
	}
	// Generated keys contain a configurable prefix and 32 random bytes encoded as hex.
	if len(created.Key) <= 64 || created.Key != strings.TrimSpace(created.Key) {
		t.Fatal("created API key must contain its complete generated value")
	}
	if suffix, err := hex.DecodeString(created.Key[len(created.Key)-64:]); err != nil || len(suffix) != 32 {
		t.Fatal("created API key has an invalid generated value")
	}

	var stored e2eAPIKey
	requestE2EJSON(t, http.MethodGet, keyPath, nil, account.accessToken, &stored)
	if stored != created {
		t.Fatal("retrieved API key does not match the key created by this test")
	}

	var stats map[string]json.RawMessage
	requestE2EJSON(t, http.MethodGet, "/api/v1/usage/dashboard/stats", nil, account.accessToken, &stats)
	assertE2EUsageStats(t, stats)
}

func registerAndLoginE2EUser(t *testing.T) e2eTestAccount {
	t.Helper()
	var suffix [16]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("could not generate a unique test user: %v", err)
	}
	email := fmt.Sprintf("e2e-%x@test.local", suffix)
	credentials := map[string]string{
		"email":    email,
		"password": "E2eTest@12345",
	}

	var registered e2eAuthResponse
	requestE2EJSON(t, http.MethodPost, "/api/v1/auth/register", credentials, "", &registered)
	assertE2EAuth(t, registered, email, 0)
	assertE2ECurrentUser(t, registered.AccessToken, *registered.User)

	var loggedIn e2eAuthResponse
	requestE2EJSON(t, http.MethodPost, "/api/v1/auth/login", credentials, "", &loggedIn)
	assertE2EAuth(t, loggedIn, email, registered.User.ID)
	return e2eTestAccount{user: *loggedIn.User, accessToken: loggedIn.AccessToken}
}

func assertE2EAuth(t *testing.T, result e2eAuthResponse, email string, userID int64) {
	t.Helper()
	if result.User == nil || result.User.ID <= 0 || result.User.Email != email ||
		result.User.Role != "user" || result.User.Status != "active" {
		t.Fatal("authentication response must identify the active test user")
	}
	if userID > 0 && result.User.ID != userID {
		t.Fatal("login must return the newly registered test user's ID")
	}
	if result.TokenType != "Bearer" || strings.TrimSpace(result.AccessToken) == "" {
		t.Fatal("authentication response must include a Bearer access_token")
	}
	assertE2EJWT(t, result.AccessToken, *result.User)
}

func assertE2ECurrentUser(t *testing.T, token string, expected e2eUser) {
	t.Helper()
	var current e2eUser
	requestE2EJSON(t, http.MethodGet, "/api/v1/auth/me", nil, token, &current)
	if current != expected {
		t.Fatal("authenticated user identity does not match the newly registered test user")
	}
}

func availableE2EGroupID(t *testing.T, token string) int64 {
	t.Helper()
	var groups []struct {
		ID               int64  `json:"id"`
		Status           string `json:"status"`
		SubscriptionType string `json:"subscription_type"`
		IsExclusive      *bool  `json:"is_exclusive"`
	}
	requestE2EJSON(t, http.MethodGet, "/api/v1/groups/available", nil, token, &groups)
	for _, group := range groups {
		if group.ID <= 0 || group.Status != "active" || group.IsExclusive == nil {
			t.Fatal("available groups must have positive IDs, active status and an exclusivity flag")
		}
		if group.SubscriptionType == "standard" && !*group.IsExclusive {
			return group.ID
		}
	}
	t.Fatal("isolated test service must provide an active public standard group for new users")
	return 0
}

func assertE2EUsageStats(t *testing.T, stats map[string]json.RawMessage) {
	t.Helper()
	integerFields := []string{
		"total_api_keys", "active_api_keys",
		"total_requests", "total_input_tokens", "total_output_tokens",
		"total_cache_creation_tokens", "total_cache_read_tokens", "total_tokens",
		"today_requests", "today_input_tokens", "today_output_tokens",
		"today_cache_creation_tokens", "today_cache_read_tokens", "today_tokens",
		"rpm", "tpm",
	}
	for _, field := range integerFields {
		var value *int64
		if err := json.Unmarshal(stats[field], &value); err != nil || value == nil || *value < 0 {
			t.Fatalf("usage statistics field %q must be a non-negative integer", field)
		}
		if (field == "total_api_keys" || field == "active_api_keys") && *value != 1 {
			t.Fatalf("usage statistics field %q must count this test user's one active API key", field)
		}
	}
	for _, field := range []string{"total_cost", "total_actual_cost", "today_cost", "today_actual_cost", "average_duration_ms"} {
		var value *float64
		if err := json.Unmarshal(stats[field], &value); err != nil || value == nil || *value < 0 {
			t.Fatalf("usage statistics field %q must be a non-negative number", field)
		}
	}
}
