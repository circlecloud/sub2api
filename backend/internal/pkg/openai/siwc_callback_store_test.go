package openai

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSIWCSessionCallbackValidationPreservesAttempt(t *testing.T) {
	store := NewSessionStore()
	defer store.Stop()
	session := siwcTestSession()
	session.CreatedAt = time.Now().Add(-9 * time.Minute)
	session.CandidateClientIDs = []string{"app_synthetic_registered"}
	store.Set("synthetic-callback", session)
	invalid := SIWCRedirectURI + "?state=wrong-state&code=synthetic-code&client_id=app_synthetic_registered"
	consumed, callback, err := store.ConsumeSIWC("synthetic-callback", 10, 20, invalid, nil)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrSIWCInvalidSession)
	require.Nil(t, consumed)
	require.Nil(t, callback)
	retained, ok := store.Get("synthetic-callback")
	require.True(t, ok)
	require.Equal(t, session.CreatedAt, retained.CreatedAt)
	require.Equal(t, session.State, retained.State)
	valid := SIWCRedirectURI + "?state=synthetic-state&code=synthetic-code&client_id=app_synthetic_registered"
	consumed, callback, err = store.ConsumeSIWC("synthetic-callback", 10, 20, valid, nil)
	require.NoError(t, err)
	require.Equal(t, "synthetic-code", callback.Code)
	require.Equal(t, "app_synthetic_registered", callback.ClientID)
	require.Equal(t, session.CreatedAt, consumed.CreatedAt)
	consumed.CandidateClientIDs[0] = "app_mutated"
	require.Equal(t, "app_synthetic_registered", retained.CandidateClientIDs[0])
	_, _, err = store.ConsumeSIWC("synthetic-callback", 10, 20, valid, nil)
	require.ErrorIs(t, err, ErrSIWCInvalidSession)
}

func TestSIWCCreateSessionsAreIndependentAndBoundToAdministrator(t *testing.T) {
	store := NewSessionStore()
	defer store.Stop()
	first, second, third := siwcTestSession(), siwcTestSession(), siwcTestSession()
	first.AccountID, second.AccountID, third.AccountID = 0, 0, 0
	first.AdminID, second.AdminID, third.AdminID = 20, 20, 21
	first.SIWCCreateShadow = json.RawMessage(`{"name":"first"}`)
	second.SIWCCreateShadow = json.RawMessage(`{"name":"second"}`)
	third.SIWCCreateShadow = json.RawMessage(`{"name":"third"}`)
	store.Set("first", first)
	store.Set("second", second)
	store.Set("third", third)
	first.SIWCCreateShadow[0] = '['
	stored, ok := store.Get("first")
	require.True(t, ok)
	require.JSONEq(t, `{"name":"first"}`, string(stored.SIWCCreateShadow))
	stored.SIWCCreateShadow[0] = '['
	valid := SIWCRedirectURI + "?state=synthetic-state&code=synthetic-code&client_id=app_synthetic_registered"
	_, _, err := store.ConsumeSIWC("first", 10, 20, valid, nil)
	require.ErrorIs(t, err, ErrSIWCInvalidSession)
	_, _, err = store.ConsumeSIWC("first", 0, 21, valid, nil)
	require.ErrorIs(t, err, ErrSIWCInvalidSession)
	for _, item := range []struct {
		id      string
		adminID int64
	}{{"first", 20}, {"second", 20}, {"third", 21}} {
		consumed, _, err := store.ConsumeSIWC(item.id, 0, item.adminID, valid, nil)
		require.NoError(t, err)
		require.JSONEq(t, `{"name":"`+item.id+`"}`, string(consumed.SIWCCreateShadow))
		_, _, err = store.ConsumeSIWC(item.id, 0, item.adminID, valid, nil)
		require.ErrorIs(t, err, ErrSIWCInvalidSession)
	}
	unbound := siwcTestSession()
	unbound.AccountID = 0
	store.Set("unbound", unbound)
	_, _, err = store.ConsumeSIWC("unbound", 0, 20, valid, nil)
	require.ErrorIs(t, err, ErrSIWCInvalidSession)
}

func TestSIWCSessionCallbackReplacementRace(t *testing.T) {
	store := NewSessionStore()
	defer store.Stop()
	valid := SIWCRedirectURI + "?state=synthetic-state&code=synthetic-code&client_id=app_synthetic_registered"
	for i := 0; i < 100; i++ {
		store.Set("synthetic-old", siwcTestSession())
		start := make(chan struct{})
		consumed := make(chan error, 1)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, _, err := store.ConsumeSIWC("synthetic-old", 10, 20, valid, nil)
			consumed <- err
		}()
		go func() {
			defer wg.Done()
			<-start
			store.Set("synthetic-new", siwcTestSession())
		}()
		close(start)
		wg.Wait()
		if err := <-consumed; err != nil {
			require.ErrorIs(t, err, ErrSIWCInvalidSession)
		}
		_, ok := store.Get("synthetic-old")
		require.False(t, ok)
		_, _, err := store.ConsumeSIWC("synthetic-new", 10, 20, valid, nil)
		require.NoError(t, err, "a consumed old attempt cannot remove its replacement")
	}
}

func TestSIWCSessionCallbackExpiredAndForeignAttemptsAreIndistinguishable(t *testing.T) {
	store := NewSessionStore()
	defer store.Stop()
	expired := siwcTestSession()
	expired.CreatedAt = time.Now().Add(-SIWCSessionTTL - time.Second)
	store.Set("synthetic-expired", expired)
	valid := SIWCRedirectURI + "?state=synthetic-state&code=synthetic-code&client_id=app_synthetic_registered"
	_, _, err := store.ConsumeSIWC("synthetic-expired", 10, 20, valid, nil)
	require.ErrorIs(t, err, ErrSIWCInvalidSession)
	for _, tc := range []struct {
		id                 string
		accountID, adminID int64
	}{
		{"synthetic-missing", 10, 20},
		{"synthetic-owned", 11, 20},
		{"synthetic-owned", 10, 21},
	} {
		store.Set("synthetic-owned", siwcTestSession())
		_, _, otherErr := store.ConsumeSIWC(tc.id, tc.accountID, tc.adminID, "malformed callback", nil)
		require.ErrorIs(t, otherErr, ErrSIWCInvalidSession)
		require.EqualError(t, otherErr, err.Error())
		_, ok := store.Get("synthetic-owned")
		require.True(t, ok)
	}
}

func siwcCopyContractSession(createdAt time.Time) *OAuthSession {
	session := siwcTestSession()
	session.CreatedAt = createdAt
	session.CandidateClientIDs = []string{"app_synthetic_registered"}
	proxyID := int64(7)
	session.AccountProxyID = &proxyID
	session.CredentialsSnapshot = map[string]any{
		"client_id":        "app_synthetic_registered",
		"_token_version":   int64(42),
		"json_number":      json.Number("7"),
		"model_mapping":    map[string]string{"alias": "synthetic-model"},
		"header_overrides": map[string]any{"x-synthetic": "original"},
		"granted_scopes":   []string{"openid"},
		"protocol_rules":   []any{map[string]any{"protocols": []any{"responses"}}},
		"nil_map":          map[string]any(nil),
		"nil_slice":        []string(nil),
	}
	return session
}

func mutateSIWCCopyContractSession(session *OAuthSession) {
	session.State = "mutated-state"
	session.AccountID = 999
	session.AdminID = 999
	session.CreatedAt = time.Time{}
	session.OAuthFlow = "codex"
	session.RedirectURI = "https://synthetic.invalid/callback"
	session.CandidateClientIDs[0] = "app_mutated"
	*session.AccountProxyID = 999
	session.CredentialsSnapshot["client_id"] = "app_mutated"
	session.CredentialsSnapshot["_token_version"] = int64(999)
	session.CredentialsSnapshot["model_mapping"].(map[string]string)["alias"] = "mutated-model"
	session.CredentialsSnapshot["header_overrides"].(map[string]any)["x-synthetic"] = "mutated"
	session.CredentialsSnapshot["granted_scopes"].([]string)[0] = "mutated-scope"
	session.CredentialsSnapshot["protocol_rules"].([]any)[0].(map[string]any)["protocols"].([]any)[0] = "mutated-protocol"
}

func TestSIWCSessionCopiesKeepStoredAttemptIndependent(t *testing.T) {
	valid := SIWCRedirectURI + "?state=synthetic-state&code=synthetic-code&client_id=app_synthetic_registered"
	for _, boundary := range []string{"Set", "Get", "Consume"} {
		t.Run(boundary, func(t *testing.T) {
			store := NewSessionStore()
			defer store.Stop()
			createdAt := time.Now()
			original := siwcCopyContractSession(createdAt)
			expected := siwcCopyContractSession(createdAt)
			store.Set("synthetic-copy", original)
			switch boundary {
			case "Set":
				mutateSIWCCopyContractSession(original)
				stored, ok := store.Get("synthetic-copy")
				require.True(t, ok)
				require.Equal(t, expected, stored)
				consumed, _, err := store.ConsumeSIWC("synthetic-copy", 10, 20, valid, nil)
				require.NoError(t, err)
				require.Equal(t, expected, consumed)
			case "Get":
				read, ok := store.Get("synthetic-copy")
				require.True(t, ok)
				mutateSIWCCopyContractSession(read)
				stored, ok := store.Get("synthetic-copy")
				require.True(t, ok)
				require.Equal(t, expected, stored)
				require.Equal(t, expected, original)
			case "Consume":
				read, ok := store.Get("synthetic-copy")
				require.True(t, ok)
				consumed, _, err := store.ConsumeSIWC("synthetic-copy", 10, 20, valid, nil)
				require.NoError(t, err)
				mutateSIWCCopyContractSession(consumed)
				require.Equal(t, expected, original)
				require.Equal(t, expected, read)
			}
		})
	}
}

func TestSIWCSessionCopiesAllowConcurrentCallerChanges(t *testing.T) {
	store := NewSessionStore()
	defer store.Stop()
	createdAt := time.Now()
	original := siwcCopyContractSession(createdAt)
	store.Set("synthetic-copy", original)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		mutateSIWCCopyContractSession(original)
	}()
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 16; n++ {
				if read, ok := store.Get("synthetic-copy"); ok {
					mutateSIWCCopyContractSession(read)
				}
			}
		}()
	}
	wg.Wait()
	valid := SIWCRedirectURI + "?state=synthetic-state&code=synthetic-code&client_id=app_synthetic_registered"
	consumed, _, err := store.ConsumeSIWC("synthetic-copy", 10, 20, valid, nil)
	require.NoError(t, err)
	require.Equal(t, siwcCopyContractSession(createdAt), consumed)
}

func TestSIWCSessionCopiesPreserveLegacyGetSemantics(t *testing.T) {
	store := NewSessionStore()
	defer store.Stop()
	legacy := siwcCopyContractSession(time.Now())
	legacy.OAuthFlow = "codex"
	store.Set("synthetic-legacy", legacy)
	first, ok := store.Get("synthetic-legacy")
	require.True(t, ok)
	first.State = "legacy-updated-state"
	second, ok := store.Get("synthetic-legacy")
	require.True(t, ok)
	require.Same(t, first, second)
	require.Equal(t, "legacy-updated-state", second.State)
}
