package service

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

// Reuse the lifecycle repository's detached reads and JSONB-style bulk merge.
type shadowHeaderRepo struct {
	*excelLifecycleRepo
	writes    int
	fullLoads int
}

func (r *shadowHeaderRepo) BulkUpdate(ctx context.Context, ids []int64, update AccountBulkUpdate) (int64, error) {
	r.writes++
	return r.excelLifecycleRepo.BulkUpdate(ctx, ids, update)
}
func (r *shadowHeaderRepo) GetByIDs(ctx context.Context, ids []int64) ([]*Account, error) {
	r.fullLoads++
	return r.excelLifecycleRepo.GetByIDs(ctx, ids)
}
func (r *shadowHeaderRepo) ResolveBulkUpdateTargets(_ context.Context, _ AccountBulkFilter) ([]BulkAccountTargetRef, error) {
	// Filter projections deliberately omit parent identity, as the SQL resolver does.
	return []BulkAccountTargetRef{{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth}, {ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth}}, nil
}

func newShadowHeaderFixture(t *testing.T, kind string) (*shadowHeaderRepo, *adminServiceImpl, *Account, *Account) {
	t.Helper()
	ctx := context.Background()
	repo := &shadowHeaderRepo{excelLifecycleRepo: newExcelLifecycleRepo()}
	parent := &Account{Name: "parent", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Credentials: map[string]any{
		"access_token": "parent-token", "refresh_token": "parent-refresh", "chatgpt_account_id": "parent-org",
		credKeyHeaderOverrideEnabled: true, credKeyHeaderOverrides: map[string]any{"x-parent-only": "parent", "x-local": "parent"},
	}}
	require.NoError(t, repo.Create(ctx, parent))
	svc := &adminServiceImpl{accountRepo: repo, cfg: &config.Config{}}
	shadow, err := svc.CreateShadow(ctx, parent.ID, ShadowOptions{ShadowType: kind})
	require.NoError(t, err)
	require.NotContains(t, shadow.Credentials, credKeyHeaderOverrides)
	return repo, svc, parent, shadow
}

func TestShadowHeaderOverrideUpdate(t *testing.T) {
	for _, kind := range []string{"spark", "excel"} {
		t.Run(kind, func(t *testing.T) {
			repo, svc, parent, shadow := newShadowHeaderFixture(t, kind)
			ctx := context.Background()
			originalParent := maps.Clone(parent.Credentials)
			creds := maps.Clone(shadow.Credentials)
			creds["compact_model_mapping"] = map[string]any{"compact": "target"}
			creds[credKeyHeaderOverrideEnabled] = true
			creds[credKeyHeaderOverrides] = map[string]any{" X-Local ": " shadow ", " X-Local:gpt-5.6-sol ": " scoped "}
			updated, err := svc.UpdateAccount(ctx, shadow.ID, &UpdateAccountInput{Credentials: creds})
			require.NoError(t, err)
			require.Equal(t, map[string]any{"x-local": "shadow", "x-local:gpt-5.6-sol": "scoped"}, updated.Credentials[credKeyHeaderOverrides])
			require.Equal(t, shadow.Credentials["model_mapping"], updated.Credentials["model_mapping"])
			require.Equal(t, creds["compact_model_mapping"], updated.Credentials["compact_model_mapping"])
			require.Equal(t, updated.Credentials, repo.accounts[shadow.ID].Credentials)
			// A metadata-only update leaves the local configuration intact.
			updated, err = svc.UpdateAccount(ctx, shadow.ID, &UpdateAccountInput{Name: "renamed"})
			require.NoError(t, err)
			require.Equal(t, creds, updated.Credentials)
			creds[credKeyHeaderOverrideEnabled] = false
			updated, err = svc.UpdateAccount(ctx, shadow.ID, &UpdateAccountInput{Credentials: creds})
			require.NoError(t, err)
			header := make(http.Header)
			updated.ApplyHeaderOverrides(ctx, header, "gpt-5.6-sol")
			require.Empty(t, header)
			require.NotEmpty(t, updated.Credentials[credKeyHeaderOverrides])
			creds[credKeyHeaderOverrides] = map[string]any{}
			updated, err = svc.UpdateAccount(ctx, shadow.ID, &UpdateAccountInput{Credentials: creds})
			require.NoError(t, err)
			require.Empty(t, updated.Credentials[credKeyHeaderOverrides])
			require.Equal(t, shadow.Credentials["model_mapping"], updated.Credentials["model_mapping"])
			updated, err = svc.UpdateAccount(ctx, shadow.ID, &UpdateAccountInput{Credentials: map[string]any{}})
			require.NoError(t, err)
			if kind == "excel" {
				expected := map[string]any{"compact_model_mapping": map[string]any{"compact": "target"}}
				require.Equal(t, expected, updated.Credentials)
				require.Equal(t, expected, repo.accounts[shadow.ID].Credentials)
			} else {
				require.Empty(t, updated.Credentials)
				require.Empty(t, repo.accounts[shadow.ID].Credentials)
			}
			require.NotContains(t, updated.Credentials, credKeyHeaderOverrideEnabled)
			require.NotContains(t, updated.Credentials, credKeyHeaderOverrides)
			require.Equal(t, originalParent, repo.accounts[parent.ID].Credentials)
		})
	}
}

func TestShadowHeaderOverrideValidation(t *testing.T) {
	for _, kind := range []string{"spark", "excel"} {
		for _, tc := range []struct {
			name        string
			credentials map[string]any
			reason      string
		}{
			{"flag type", map[string]any{credKeyHeaderOverrideEnabled: "true"}, "INVALID_HEADER_OVERRIDE"},
			{"map type", map[string]any{credKeyHeaderOverrides: "invalid"}, "INVALID_HEADER_OVERRIDE"},
			{"authorization", map[string]any{credKeyHeaderOverrides: map[string]any{"Authorization": "Bearer bad"}}, "INVALID_HEADER_OVERRIDE"},
			{"cookie", map[string]any{credKeyHeaderOverrides: map[string]any{"Cookie": "secret"}}, "INVALID_HEADER_OVERRIDE"},
			{"account identity", map[string]any{credKeyHeaderOverrides: map[string]any{"ChatGPT-Account-ID": "other"}}, "INVALID_HEADER_OVERRIDE"},
			{"invalid name", map[string]any{credKeyHeaderOverrides: map[string]any{"bad name": "value"}}, "INVALID_HEADER_OVERRIDE"},
			{"newline", map[string]any{credKeyHeaderOverrides: map[string]any{"x-local": "a\r\nb"}}, "INVALID_HEADER_OVERRIDE"},
			{"duplicate", map[string]any{credKeyHeaderOverrides: map[string]any{"X-Local": "a", "x-local": "b"}}, "INVALID_HEADER_OVERRIDE"},
			{"access token", map[string]any{"access_token": "bad"}, "SPARK_SHADOW_NO_CREDENTIALS"},
			{"refresh token", map[string]any{"refresh_token": "bad"}, "SPARK_SHADOW_NO_CREDENTIALS"},
			{"api key", map[string]any{"api_key": "bad"}, "SPARK_SHADOW_NO_CREDENTIALS"},
			{"unknown key", map[string]any{"base_url": "https://example.com"}, "SPARK_SHADOW_NO_CREDENTIALS"},
		} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				repo, svc, parent, shadow := newShadowHeaderFixture(t, kind)
				original := maps.Clone(shadow.Credentials)
				_, err := svc.UpdateAccount(context.Background(), shadow.ID, &UpdateAccountInput{Credentials: maps.Clone(tc.credentials)})
				require.Equal(t, tc.reason, infraerrors.Reason(err))
				require.Equal(t, original, repo.accounts[shadow.ID].Credentials)
				for _, filters := range []bool{false, true} {
					input := &BulkUpdateAccountsInput{AccountIDs: []int64{parent.ID, shadow.ID}, Credentials: maps.Clone(tc.credentials)}
					if filters {
						input.AccountIDs = nil
						input.Filters = &AccountBulkFilter{Platform: PlatformOpenAI}
					}
					_, err = svc.BulkUpdateAccounts(context.Background(), input)
					require.Equal(t, tc.reason, infraerrors.Reason(err))
				}
				require.Zero(t, repo.writes)
				require.Equal(t, original, repo.accounts[shadow.ID].Credentials)
				require.Equal(t, parent.Credentials, repo.accounts[parent.ID].Credentials)
			})
		}
	}
}

func TestShadowHeaderOverrideBulkUpdate(t *testing.T) {
	for _, kind := range []string{"spark", "excel"} {
		for _, mode := range []string{"shadow", "mixed", "filters"} {
			t.Run(kind+"/"+mode, func(t *testing.T) {
				repo, svc, parent, shadow := newShadowHeaderFixture(t, kind)
				originalMapping := shadow.Credentials["model_mapping"]
				compactMapping := map[string]any{"compact": "target"}
				repo.accounts[shadow.ID].Credentials["compact_model_mapping"] = compactMapping
				for _, patch := range []map[string]any{
					{credKeyHeaderOverrideEnabled: true, credKeyHeaderOverrides: map[string]any{" X-Local ": " bulk "}},
					{credKeyHeaderOverrideEnabled: false},
					{credKeyHeaderOverrides: map[string]any{}},
				} {
					ids := []int64{shadow.ID}
					if mode == "mixed" {
						ids = []int64{parent.ID, shadow.ID}
					}
					input := &BulkUpdateAccountsInput{AccountIDs: ids, Credentials: patch}
					if mode == "filters" {
						input.AccountIDs = nil
						input.Filters = &AccountBulkFilter{Platform: PlatformOpenAI}
					}
					result, err := svc.BulkUpdateAccounts(context.Background(), input)
					require.NoError(t, err)
					require.NotZero(t, result.Success)
					for key, value := range patch {
						require.Equal(t, value, repo.accounts[shadow.ID].Credentials[key])
					}
					require.Equal(t, originalMapping, repo.accounts[shadow.ID].Credentials["model_mapping"])
					require.Equal(t, compactMapping, repo.accounts[shadow.ID].Credentials["compact_model_mapping"])
					if _, changed := patch[credKeyHeaderOverrides]; !changed {
						require.Equal(t, map[string]any{"x-local": "bulk"}, repo.accounts[shadow.ID].Credentials[credKeyHeaderOverrides])
					}
					require.NotContains(t, repo.accounts[shadow.ID].Credentials, "access_token")
					require.Equal(t, "parent-token", repo.accounts[parent.ID].Credentials["access_token"])
					if mode == "shadow" {
						require.Equal(t, parent.Credentials, repo.accounts[parent.ID].Credentials)
					}
				}
				require.Equal(t, 3, repo.fullLoads)
			})
		}
	}
}

// Observe headers after the real HTTP/WS transport, including non-canonical wire keys.
func observeShadowRequestHeaders(t *testing.T, request *http.Request, wsHeaders http.Header) http.Header {
	t.Helper()
	received := make(chan http.Header, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- r.Header.Clone()
		if wsHeaders != nil {
			conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	if wsHeaders != nil {
		dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
		conn, _, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), wsHeaders)
		require.NoError(t, err)
		require.NoError(t, conn.Close())
	} else {
		local, err := http.NewRequest(request.Method, server.URL, request.Body)
		require.NoError(t, err)
		local.Header = request.Header.Clone()
		client := server.Client()
		client.Timeout = 5 * time.Second
		response, err := client.Do(local)
		require.NoError(t, err)
		require.NoError(t, response.Body.Close())
	}
	return <-received
}

func TestShadowHeaderOverrideUpstreamRequests(t *testing.T) {
	for _, kind := range []string{"spark", "excel"} {
		t.Run(kind, func(t *testing.T) {
			repo, admin, parent, shadow := newShadowHeaderFixture(t, kind)
			svc := &OpenAIGatewayService{accountRepo: repo, cfg: &config.Config{}}
			if kind == "excel" {
				svc.rateLimitService = &RateLimitService{accountRepo: repo}
			}
			ctx := context.Background()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			for _, state := range []string{"unconfigured", "enabled", "disabled", "cleared"} {
				creds := maps.Clone(shadow.Credentials)
				if state != "unconfigured" {
					creds[credKeyHeaderOverrideEnabled] = state != "disabled"
					creds[credKeyHeaderOverrides] = map[string]any{" X-Local ": "shadow", "X-Local:gpt-5.6-sol": "scoped"}
					if state == "cleared" {
						creds[credKeyHeaderOverrides] = map[string]any{}
					}
					var err error
					shadow, err = admin.UpdateAccount(ctx, shadow.ID, &UpdateAccountInput{Credentials: creds})
					require.NoError(t, err)
				}
				// Compact scheduling candidates omit headers; the authoritative recheck
				// must restore this shadow's own configuration, never the parent's.
				candidate := *shadow
				candidate.Credentials = map[string]any{"model_mapping": shadow.Credentials["model_mapping"]}
				hydrated, err := svc.finalRecheckOpenAIAccountWithError(ctx, &candidate)
				require.NoError(t, err)
				require.NotNil(t, hydrated)
				require.Equal(t, shadow.Credentials, hydrated.Credentials)
				shadow = hydrated
				credentialAccount, err := resolveCredentialAccount(ctx, repo, shadow)
				require.NoError(t, err)
				token := credentialAccount.GetCredential("access_token")
				request, err := svc.buildUpstreamRequest(ctx, c, shadow, []byte(`{"model":"gpt-5.6-sol"}`), token, true, "", false)
				require.NoError(t, err)
				headers := []http.Header{observeShadowRequestHeaders(t, request, nil)}
				if kind == "spark" {
					ws, _, err := svc.buildOpenAIWSHeaders(ctx, c, shadow, token, OpenAIWSProtocolDecision{Transport: OpenAIUpstreamTransportResponsesWebsocketV2}, false, "", "", "", "gpt-5.6-sol", "")
					require.NoError(t, err)
					headers = append(headers, observeShadowRequestHeaders(t, nil, ws))
				} else {
					require.Equal(t, basispointsExcelResponsesURL, request.URL.String())
					require.Equal(t, "parent-org", request.Header.Get("X-OpenAI-Account-ID"))
				}
				for _, h := range headers {
					want := ""
					if state == "enabled" {
						want = "scoped"
					}
					require.Equal(t, want, h.Get("X-Local"), state)
					require.Empty(t, h.Get("X-Parent-Only"), state)
					require.Equal(t, "Bearer parent-token", h.Get("Authorization"))
					require.Equal(t, "parent-org", h.Get("ChatGPT-Account-ID"))
				}
			}
			if kind == "excel" {
				require.True(t, shadow.IsSchedulableForModelWithContext(ctx, "gpt-5.6-sol"))
				until := time.Now().Add(time.Hour)
				repo.accounts[shadow.ID].RateLimitResetAt = &until
				hydrated, err := svc.finalRecheckOpenAIAccountWithError(ctx, shadow)
				require.NoError(t, err)
				require.NotNil(t, hydrated)
				require.Equal(t, &until, hydrated.RateLimitResetAt, "hydration preserves the shadow's own cooldown")
				require.False(t, hydrated.IsSchedulableForModelWithContext(ctx, "gpt-5.6-sol"), "ordinary shadow cooldown rejects scheduling after hydration")
			}
			parentRequest, err := svc.buildUpstreamRequest(ctx, c, parent, []byte(`{"model":"gpt-5.6-sol"}`), "parent-token", true, "", false)
			require.NoError(t, err)
			parentHeaders := observeShadowRequestHeaders(t, parentRequest, nil)
			require.Equal(t, "parent", parentHeaders.Get("X-Local"))
			require.Equal(t, "parent", parentHeaders.Get("X-Parent-Only"))
			require.Equal(t, parent.Credentials, repo.accounts[parent.ID].Credentials)
			// Background token persistence cannot overwrite a shadow's local configuration.
			original := maps.Clone(shadow.Credentials)
			require.NoError(t, persistAccountCredentials(ctx, repo, shadow, parent.Credentials))
			require.Equal(t, original, repo.accounts[shadow.ID].Credentials)
		})
	}
}
