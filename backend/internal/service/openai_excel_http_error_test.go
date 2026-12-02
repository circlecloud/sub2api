package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Embedding a nil repository makes any unexpected account mutation fail loudly.
type excelHTTPErrorAccountRepo struct{ AccountRepository }

func (*excelHTTPErrorAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	return &Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive}, nil
}

func TestExcelHTTPClientErrorPolicy(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, committed := range []bool{false, true} {
			for _, policy := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/committed=%t/policy=%t", ingress, committed, policy), func(t *testing.T) {
					c, w := newOpenAIUpstreamErrorTestContext(t)
					if committed {
						c.Header("Content-Type", "text/event-stream")
						_, err := io.WriteString(c.Writer, ": keepalive\n\n")
						require.NoError(t, err)
						c.Writer.Flush()
					}
					if policy {
						rules := &ErrorPassthroughService{}
						rules.setLocalCache([]*model.ErrorPassthroughRule{newNonFailoverPassthroughRule(422, "invalid request", 418, "policy denied")})
						BindErrorPassthroughService(c, rules)
					}
					repo := &excelHTTPErrorAccountRepo{}
					svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil)}
					body := `{"error":{"type":"server_error","code":null,"param":null,"message":"422: Invalid request body. Authorization: Bearer sk-test-secret-excel"}}`
					result, err := svc.handleExcelHTTPClientError(context.Background(), newOpenAIUpstreamErrorResponse(422, body), c, excelTestAccount(), ingress)
					require.Error(t, err)
					require.Nil(t, result, "no usage-bearing success result")
					var failover *UpstreamFailoverError
					require.False(t, errors.As(err, &failover))
					require.True(t, IsResponseCommitted(c))
					require.NotContains(t, w.Body.String(), "sk-test-secret-excel")
					require.NotContains(t, w.Body.String(), "[DONE]")
					if policy {
						require.Contains(t, w.Body.String(), "policy denied")
						require.NotContains(t, w.Body.String(), "Invalid request body")
					} else {
						require.Contains(t, w.Body.String(), "422: Invalid request body.")
						require.Contains(t, w.Body.String(), `"type":"server_error"`)
					}
					if !committed {
						want := 422
						if policy {
							want = 418
						}
						require.Equal(t, want, w.Code)
						if !policy {
							require.True(t, gjson.Get(w.Body.String(), "error.code").Exists())
							require.Equal(t, gjson.Null, gjson.Get(w.Body.String(), "error.code").Type)
							require.True(t, gjson.Get(w.Body.String(), "error.param").Exists())
							require.Equal(t, gjson.Null, gjson.Get(w.Body.String(), "error.param").Type)
						} else {
							require.False(t, gjson.Get(w.Body.String(), "error.param").Exists())
						}
					}
				})
			}
		}
	}
}

type excelHTTPSharedPolicyRepo struct {
	excelHTTPErrorAccountRepo
	rateLimitedIDs   []int64
	overloadedIDs    []int64
	errorIDs         []int64
	extraUpdateIDs   []int64
	excelScopeIDs    []int64
	rateLimitResetAt time.Time
}

func (r *excelHTTPSharedPolicyRepo) SetModelRateLimit(_ context.Context, id int64, scope string, _ time.Time, _ ...string) error {
	if scope != OpenAIExcelTextRateLimitKey {
		panic("unexpected scope: " + scope)
	}
	r.excelScopeIDs = append(r.excelScopeIDs, id)
	return nil
}

func (r *excelHTTPSharedPolicyRepo) SetRateLimited(_ context.Context, id int64, until time.Time) error {
	r.rateLimitedIDs = append(r.rateLimitedIDs, id)
	r.rateLimitResetAt = until
	return nil
}
func (r *excelHTTPSharedPolicyRepo) SetOverloaded(_ context.Context, id int64, _ time.Time) error {
	r.overloadedIDs = append(r.overloadedIDs, id)
	return nil
}
func (r *excelHTTPSharedPolicyRepo) SetError(_ context.Context, id int64, _ string) error {
	r.errorIDs = append(r.errorIDs, id)
	return nil
}
func (r *excelHTTPSharedPolicyRepo) UpdateExtra(_ context.Context, id int64, _ map[string]any) error {
	r.extraUpdateIDs = append(r.extraUpdateIDs, id)
	return nil
}

func TestExcelHTTPErrorSharedPolicy(t *testing.T) {
	cases := []struct {
		name            string
		status          int
		code            string
		quota           bool
		requestScoped   bool
		capacityMessage bool
	}{
		{name: "authentication", status: 401},
		{name: "payment", status: 402},
		{name: "shared-rate-limit", status: 429},
		{name: "shared-overload", status: 529},
		{name: "capacity-429", status: 429, code: "server_is_overloaded", requestScoped: true},
		{name: "capacity-503", status: 503, code: "server_is_overloaded", requestScoped: true},
		{name: "capacity-529", status: 529, code: "server_is_overloaded", requestScoped: true},
		{name: "authentication-over-capacity", status: 401, code: "server_is_overloaded"},
		{name: "payment-over-capacity", status: 402, code: "server_is_overloaded"},
		{name: "quota-over-capacity", status: 429, code: "server_is_overloaded", quota: true},
		{name: "revoked-token-capacity-429", status: 429, code: "token_revoked", capacityMessage: true},
		{name: "revoked-token-capacity-529", status: 529, code: "token_revoked", capacityMessage: true},
		{name: "deactivated-organization-capacity-429", status: 429, code: "organization_deactivated", capacityMessage: true},
		{name: "deactivated-organization-capacity-529", status: 529, code: "organization_deactivated", capacityMessage: true},
	}
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, committed := range []bool{false, true} {
			for _, policy := range []bool{false, true} {
				for _, tc := range cases {
					status := tc.status
					t.Run(fmt.Sprintf("%s/committed=%t/policy=%t/%s", ingress, committed, policy, tc.name), func(t *testing.T) {
						c, w := newOpenAIUpstreamErrorTestContext(t)
						if committed {
							c.Header("Content-Type", "text/event-stream")
							_, err := io.WriteString(c.Writer, ": keepalive\n\n")
							require.NoError(t, err)
							c.Writer.Flush()
						}
						if policy {
							rules := &ErrorPassthroughService{}
							rules.setLocalCache([]*model.ErrorPassthroughRule{newNonFailoverPassthroughRule(status, "request rejected", 418, "policy denied")})
							BindErrorPassthroughService(c, rules)
						}
						repo := &excelHTTPSharedPolicyRepo{}
						svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil)}
						// Match the real constructor: a missing runtime blocker would hide
						// accidental OAuth retry-window suppression of parent persistence.
						svc.rateLimitService.SetAccountRuntimeBlocker(svc)
						account := excelTestAccount()
						account.Credentials["temp_unschedulable_enabled"] = true
						account.Credentials["temp_unschedulable_rules"] = []any{map[string]any{"error_code": status, "keywords": []any{"different local rule"}, "duration_minutes": 1}}
						message := "request rejected Authorization: Bearer sk-excel-private-token"
						if tc.capacityMessage {
							message = "The server is overloaded. Please try again later. " + message
						}
						body := fmt.Sprintf(`{"error":{"type":"server_error","code":%q,"message":%q}}`, tc.code, message)
						resp := newOpenAIUpstreamErrorResponse(status, body)
						if tc.quota {
							resp.Header.Set("x-codex-primary-used-percent", "100")
							resp.Header.Set("x-codex-primary-reset-after-seconds", "600")
						}
						parent := &Account{ID: *account.ParentAccountID, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
						result, err := svc.handleExcelHTTPError(context.Background(), resp, c, account, parent, "gpt-5.6-sol", ingress)
						require.Error(t, err)
						require.Nil(t, result, "an HTTP failure never yields billable usage")
						require.Equal(t, status, c.GetInt(OpsUpstreamStatusCodeKey))
						var failover *UpstreamFailoverError
						auth429 := status == 429 && (tc.code == "token_revoked" || tc.code == "organization_deactivated")
						canFailover := !policy && (status == 401 || status == 402 || auth429)
						require.Equal(t, canFailover && !committed, errors.As(err, &failover))
						require.Equal(t, !policy && status == 529 && !tc.requestScoped, svc.peekOpenAIAccountRuntimeBlock(account).blocked)
						require.Empty(t, repo.extraUpdateIDs, "Excel reset feedback must not update Web quota facts")
						if !policy && status == 429 && !auth429 {
							require.Empty(t, repo.excelScopeIDs)
							require.True(t, repo.rateLimitResetAt.After(time.Now()))
							require.Equal(t, []int64{account.ID}, repo.rateLimitedIDs)
							require.False(t, svc.peekOpenAIAccountRuntimeBlock(parent).blocked)
						} else if policy || tc.requestScoped {
							require.Empty(t, repo.rateLimitedIDs)
							require.Empty(t, repo.overloadedIDs)
							require.Empty(t, repo.errorIDs)
							require.False(t, svc.peekOpenAIAccountRuntimeBlock(parent).blocked)
						} else {
							switch status {
							case 401:
								require.Equal(t, []int64{*account.ParentAccountID}, repo.errorIDs)
							case 402:
								require.Equal(t, []int64{*account.ParentAccountID}, repo.errorIDs)
							case 429:
								require.Equal(t, []int64{*account.ParentAccountID}, repo.errorIDs)
							case 529:
								require.Equal(t, []int64{account.ID}, repo.overloadedIDs)
								require.False(t, svc.peekOpenAIAccountRuntimeBlock(parent).blocked)
							}
						}
						if canFailover && !committed {
							require.False(t, c.Writer.Written())
							require.False(t, IsResponseCommitted(c))
							return
						}
						wantStatus := status
						if policy {
							wantStatus = 418
							require.Contains(t, w.Body.String(), "policy denied")
							require.NotContains(t, w.Body.String(), "request rejected")
						}
						require.True(t, IsResponseCommitted(c))
						require.NotContains(t, w.Body.String(), "sk-excel-private-token")
						require.NotContains(t, w.Body.String(), "[DONE]")
						if committed {
							require.Equal(t, http.StatusOK, w.Code)
							require.Equal(t, 1, strings.Count(w.Body.String(), "data: "))
							if ingress == "responses" {
								require.Contains(t, w.Body.String(), "event: response.failed\n")
							} else if ingress == "messages" {
								require.Contains(t, w.Body.String(), "event: error\n")
							}
							ops := GetOpsStreamErrors(c)
							require.Len(t, ops, 1)
							require.Equal(t, status, ops[0].UpstreamStatus)
							require.Equal(t, wantStatus, ops[0].IntendedStatus)
						} else {
							require.Equal(t, wantStatus, w.Code)
							require.True(t, gjson.Valid(w.Body.String()))
						}
					})
				}
			}
		}
	}
}

func TestExcelHTTPErrorExcludedStatusUsesSink(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		c, w := newOpenAIUpstreamErrorTestContext(t)
		c.Header("Content-Type", "text/event-stream")
		c.Writer.Flush()
		account := excelTestAccount()
		account.Type = AccountTypeAPIKey
		account.Credentials["custom_error_codes_enabled"] = true
		account.Credentials["custom_error_codes"] = []any{float64(401)}
		require.False(t, account.ShouldHandleErrorCode(429))
		repo := &excelHTTPErrorAccountRepo{}
		svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil)}
		_, err := svc.handleExcelHTTPError(context.Background(), newOpenAIUpstreamErrorResponse(429, `{"error":{"message":"Workbook locked."}}`), c, account, nil, "gpt-5.6-sol", ingress)
		require.Error(t, err)
		require.True(t, IsResponseCommitted(c))
		require.Equal(t, 1, strings.Count(w.Body.String(), "data: "))
		require.Contains(t, w.Body.String(), "Workbook locked.")
		ops := GetOpsStreamErrors(c)
		require.Len(t, ops, 1)
		require.Equal(t, 429, ops[0].UpstreamStatus)
		require.Equal(t, 429, ops[0].IntendedStatus)
	}
}

func TestExcelHTTPDefaultSinkCompatibility(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, status := range []int{401, 402, 429, 529} {
			t.Run(fmt.Sprintf("%s/status=%d", ingress, status), func(t *testing.T) {
				body := `{"error":{"type":"server_error","message":"request rejected"}}`
				native, nativeWire := newOpenAIUpstreamErrorTestContext(t)
				excel, excelWire := newOpenAIUpstreamErrorTestContext(t)
				svc := &OpenAIGatewayService{}
				account := excelTestAccount()
				var nativeErr error
				switch ingress {
				case "responses":
					_, nativeErr = svc.handleErrorResponse(context.Background(), newOpenAIUpstreamErrorResponse(status, body), native, account, nil)
				case "chat":
					_, nativeErr = svc.handleChatCompletionsErrorResponse(newOpenAIUpstreamErrorResponse(status, body), native, account)
				default:
					_, nativeErr = svc.handleAnthropicErrorResponse(newOpenAIUpstreamErrorResponse(status, body), native, account)
				}
				_, excelErr := svc.handleExcelHTTPError(context.Background(), newOpenAIUpstreamErrorResponse(status, body), excel, account, nil, "gpt-5.6-sol", ingress)
				require.Error(t, nativeErr)
				require.Error(t, excelErr)
				require.Equal(t, status, excelWire.Code)
				require.True(t, gjson.Valid(nativeWire.Body.String()))
				require.True(t, gjson.Valid(excelWire.Body.String()))
				require.Equal(t, "server_error", gjson.Get(excelWire.Body.String(), "error.type").String())
				require.Contains(t, excelWire.Body.String(), "request rejected")
				require.True(t, IsResponseCommitted(excel))
			})
		}
	}
}

func TestExcelHTTPSharedSinkMarksOnlySuccessfulWrite(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, committed := range []bool{false, true} {
			for _, short := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/committed=%t/short=%t", ingress, committed, short), func(t *testing.T) {
					c, w := newOpenAIUpstreamErrorTestContext(t)
					if committed {
						c.Header("Content-Type", "text/event-stream")
						c.Writer.Flush()
					}
					c.Writer = excelHTTPFailingWriter{ResponseWriter: c.Writer, short: short}
					svc := &OpenAIGatewayService{}
					_, err := svc.handleExcelHTTPError(context.Background(), newOpenAIUpstreamErrorResponse(429, `{"error":{"message":"slow down"}}`), c, excelTestAccount(), nil, "gpt-5.6-sol", ingress)
					require.Error(t, err)
					if short {
						require.ErrorIs(t, err, io.ErrShortWrite)
					} else {
						require.ErrorIs(t, err, io.ErrClosedPipe)
					}
					require.False(t, IsResponseCommitted(c))
					require.Empty(t, w.Body.String())
					require.Len(t, c.Errors, 1)
					require.Empty(t, GetOpsStreamErrors(c))
				})
			}
		}
	}
}

type excelHTTPFailingWriter struct {
	gin.ResponseWriter
	short bool
}

func (w excelHTTPFailingWriter) Write(p []byte) (int, error) {
	if w.short {
		return 0, nil
	}
	return 0, io.ErrClosedPipe
}

func TestExcelHTTPErrorMarksOnlySuccessfulWrite(t *testing.T) {
	for _, committed := range []bool{false, true} {
		for _, short := range []bool{false, true} {
			c, w := newOpenAIUpstreamErrorTestContext(t)
			if committed {
				c.Header("Content-Type", "text/event-stream")
				c.Writer.Flush()
			}
			c.Writer = excelHTTPFailingWriter{ResponseWriter: c.Writer, short: short}
			err := writeExcelHTTPError(c, "responses", 422, "invalid_request_error", "422: Invalid request body.", nil)
			require.Error(t, err)
			require.False(t, IsResponseCommitted(c))
			require.Len(t, c.Errors, 1)
			require.Empty(t, w.Body.String())
		}
	}
}

func TestExcelHTTPErrorAvoidsMixedOrDuplicateResponses(t *testing.T) {
	c, w := newOpenAIUpstreamErrorTestContext(t)
	c.JSON(400, gin.H{"error": gin.H{"message": "existing"}})
	before := w.Body.String()
	require.Error(t, writeExcelHTTPError(c, "responses", 422, "server_error", "422: Invalid request body.", nil))
	require.Equal(t, before, w.Body.String())
	require.False(t, IsResponseCommitted(c), "do not claim an error write that never happened")
	c, w = newOpenAIUpstreamErrorTestContext(t)
	c.Header("Content-Type", "text/event-stream")
	c.Writer.Flush()
	require.NoError(t, writeExcelHTTPError(c, "responses", 422, "server_error", "422: Invalid request body.", nil))
	before = w.Body.String()
	require.NoError(t, writeExcelHTTPError(c, "responses", 502, "upstream_error", "fallback", nil))
	require.Equal(t, before, w.Body.String())
}

func TestExcelHTTPErrorRedactsDiagnostics(t *testing.T) {
	message := `422: Invalid request body. /srv/private/request.json C:\private\request.json https://internal.example/path?access_token=test-secret-value Authorization: Bearer test-bearer-secret sk-test-raw-secret client_secret=test-client-secret refresh_token=test-refresh-secret`
	clean := sanitizeExcelHTTPErrorText(message)
	require.Contains(t, clean, "422: Invalid request body.")
	for _, secret := range []string{"/srv/private", "C:\\private", "internal.example", "test-secret-value", "test-bearer-secret", "sk-test-raw-secret", "test-client-secret", "test-refresh-secret"} {
		require.NotContains(t, clean, secret)
	}
	require.Equal(t, "422: Invalid request body.", sanitizeExcelHTTPErrorText("422: Invalid request body."))
}

func TestExcelHTTPErrorStopsWrappedKeepalive(t *testing.T) {
	c, w := newOpenAIUpstreamErrorTestContext(t)
	// Establish the actual writer wrapper without depending on timer scheduling.
	stop := startOpenAISSEKeepalive(c, time.Minute)
	defer stop()
	k, ok := c.Get(openAICompactSSEKeepaliveKey)
	require.True(t, ok)
	keepalive := k.(*openAICompactSSEKeepalive)
	require.True(t, keepalive.beat())
	require.NoError(t, writeExcelHTTPError(c, "responses", 422, "invalid_request_error", "422: Invalid request body.", nil))
	require.False(t, keepalive.beat())
	require.True(t, IsResponseCommitted(c))
	require.Equal(t, 1, strings.Count(w.Body.String(), "event: response.failed"))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Result().Header.Get("Content-Type"), "text/event-stream")
	require.Contains(t, w.Body.String(), "422: Invalid request body.")
}
