package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type modelRouterCooldownWrite struct {
	accountID int64
	model     string
	resetAt   time.Time
	reason    string
}

type modelRouterCooldownRepo struct {
	AccountRepository
	mu         sync.Mutex
	writes     []modelRouterCooldownWrite
	err        error
	contextErr error
	bounded    bool
}

func (r *modelRouterCooldownRepo) SetModelRateLimit(ctx context.Context, id int64, model string, resetAt time.Time, reason ...string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.contextErr = ctx.Err()
	deadline, ok := ctx.Deadline()
	r.bounded = ok && time.Until(deadline) <= 3*time.Second
	r.writes = append(r.writes, modelRouterCooldownWrite{id, model, resetAt, reason[0]})
	return r.err
}

func TestModelRouterCooldownConfig(t *testing.T) {
	var config OpenAIModelRouterBlockConfig
	require.NoError(t, json.Unmarshal([]byte(`{"enabled":true,"rules":[{"request_model":"a","response_model":"b"}]}`), &config))
	require.Zero(t, config.Rules[0].CooldownMinutes)
	for _, minutes := range []string{"null", "-1", "1441", "1.5", `"10"`} {
		require.Error(t, json.Unmarshal([]byte(fmt.Sprintf(`{"enabled":true,"rules":[{"request_model":"a","response_model":"b","cooldown_minutes":%s}]}`, minutes)), &config))
	}
	for _, minutes := range []int{0, 1, 10, 1440} {
		require.NoError(t, json.Unmarshal([]byte(fmt.Sprintf(`{"enabled":true,"rules":[{"request_model":"a","response_model":"b","cooldown_minutes":%d}]}`, minutes)), &config))
		snapshot, err := CompileOpenAIModelRouterBlock(config)
		require.NoError(t, err)
		require.Equal(t, time.Duration(minutes)*time.Minute, snapshot.Check("a", "b", "", "").(*ModelRouterBlockedError).cooldown)
		config.Rules[0].CooldownMinutes++
		require.Equal(t, time.Duration(minutes)*time.Minute, snapshot.Check("a", "b", "", "").(*ModelRouterBlockedError).cooldown, "snapshot is immutable")
	}
}

func TestModelRouterCooldownUsesOnlyMatchedRule(t *testing.T) {
	for _, firstMinutes := range []int{0, 7} {
		config := routerBlockTestConfig()
		config.Rules[0].CooldownMinutes = firstMinutes
		config.Rules[1].CooldownMinutes = 31
		snapshot, err := CompileOpenAIModelRouterBlock(config)
		require.NoError(t, err)
		for i, rule := range config.Rules {
			repo := &modelRouterCooldownRepo{}
			svc := &OpenAIGatewayService{accountRepo: repo}
			account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
			blocked := snapshot.Check(rule.RequestModel, rule.ResponseModel, "", "")
			require.True(t, IsModelRouterBlocked(blocked))
			svc.newModelRouterBlockCooldown(context.Background(), account, snapshot, rule.RequestModel)(blocked)
			if i == 0 && firstMinutes == 0 {
				require.Empty(t, repo.writes, "a disabled match must not inherit another rule's cooldown")
			} else {
				require.Len(t, repo.writes, 1)
				require.WithinDuration(t, time.Now().Add(time.Duration(rule.CooldownMinutes)*time.Minute), repo.writes[0].resetAt, time.Second)
			}
		}
	}
	config := routerBlockTestConfig()
	config.Rules = append(config.Rules, config.Rules[0])
	config.Rules[2].CooldownMinutes = 31
	require.Error(t, config.Validate(), "duplicate model pairs remain invalid regardless of cooldown")
}

func TestModelRouterCooldownConfirmedAttempt(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			repo := &modelRouterCooldownRepo{}
			svc := &OpenAIGatewayService{accountRepo: repo}
			config := routerBlockTestConfig()
			config.Rules[0].CooldownMinutes = 0
			if enabled {
				config.Rules[0].CooldownMinutes = 10
			}
			snapshot, err := CompileOpenAIModelRouterBlock(config)
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			account := &Account{ID: 42, Platform: PlatformOpenAI, Credentials: map[string]any{"model_mapping": map[string]any{"alias": "gpt-6-astra", "gpt-6-astra": "double-mapped"}}}
			confirm := svc.newModelRouterBlockCooldown(ctx, account, snapshot, account.GetMappedModel("alias"))
			confirm(errors.New("unrelated"))
			blocked := snapshot.Check("gpt-6-astra", "gpt-5.6-luna", "", "")
			require.Empty(t, repo.writes, "pure checks do not write")
			confirm(blocked)
			confirm(blocked)
			if !enabled {
				require.Empty(t, repo.writes)
				return
			}
			require.Len(t, repo.writes, 1)
			require.NoError(t, repo.contextErr)
			require.True(t, repo.bounded)
			require.Equal(t, int64(42), repo.writes[0].accountID)
			require.Equal(t, "gpt-6-astra", repo.writes[0].model)
			require.Equal(t, OpenAIModelRouterBlockCooldownReason, repo.writes[0].reason)
			require.WithinDuration(t, time.Now().Add(10*time.Minute), repo.writes[0].resetAt, time.Second)
			// A separate turn owns its own deduplication state.
			svc.newModelRouterBlockCooldown(ctx, account, snapshot, "gpt-6-astra")(blocked)
			require.Len(t, repo.writes, 2)
		})
	}
}

func TestModelRouterCooldownRetainsSchedulingKeyBeforeProtocolNormalization(t *testing.T) {
	repo := &modelRouterCooldownRepo{}
	svc := &OpenAIGatewayService{accountRepo: repo}
	account := &Account{ID: 1, Platform: PlatformOpenAI, Credentials: map[string]any{"model_mapping": map[string]any{"alias": "scheduled-model", "scheduled-model": "double-mapped"}}}
	ctx := withModelRouterSchedulingModel(context.Background(), account, "alias")
	ctx = withModelRouterSchedulingModel(ctx, account, "protocol-normalized")
	blocked := &ModelRouterBlockedError{RequestModel: "protocol-normalized", ResponseModel: "downgraded", cooldown: time.Minute}
	svc.newModelRouterBlockCooldown(ctx, account, &ModelRouterBlockSnapshot{}, "protocol-normalized")(blocked)
	require.Equal(t, "scheduled-model", repo.writes[0].model)
	other := &Account{ID: 2, Platform: PlatformOpenAI}
	ctx = withModelRouterSchedulingModel(ctx, other, "other-model")
	svc.newModelRouterBlockCooldown(ctx, other, &ModelRouterBlockSnapshot{}, "outbound")(blocked)
	require.Equal(t, "other-model", repo.writes[1].model)
}

func TestModelRouterCooldownPreservesLongerDeadlineAndOriginalError(t *testing.T) {
	repo := &modelRouterCooldownRepo{err: errors.New("write failed")}
	svc := &OpenAIGatewayService{accountRepo: repo}
	account := &Account{ID: 1, Platform: PlatformOpenAI}
	later := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	setAccountModelRateLimitSnapshot(account, "requested", later, "existing", time.Now())
	err := &ModelRouterBlockedError{RequestModel: "requested", ResponseModel: "downgraded", cooldown: time.Minute}
	svc.newModelRouterBlockCooldown(context.Background(), account, &ModelRouterBlockSnapshot{}, "requested")(err)
	require.Equal(t, later, repo.writes[0].resetAt)
	require.True(t, IsModelRouterBlocked(err))
}

func TestModelRouterCooldownSchedulingIsolation(t *testing.T) {
	for _, accountType := range []string{AccountTypeAPIKey, AccountTypeOAuth} {
		t.Run(accountType, func(t *testing.T) {
			account := &Account{ID: 1, Platform: PlatformOpenAI, Type: accountType, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"pool_mode": true, "model_mapping": map[string]any{"alias": "requested", "requested": "another"}}}
			setAccountModelRateLimitSnapshot(account, "requested", time.Now().Add(time.Minute), OpenAIModelRouterBlockCooldownReason, time.Now())
			require.True(t, account.isModelRateLimitedWithContext(context.Background(), "alias"))
			require.False(t, isOpenAIAccountModelRateLimitCompatible(context.Background(), account, OpenAIAccountScheduleRequest{RequestedModel: "alias"}))
			require.Greater(t, account.GetModelRateLimitRemainingTime("alias"), time.Duration(0))
			require.False(t, account.isModelRateLimitedWithContext(context.Background(), "other"))
			require.False(t, account.isModelRateLimitedWithContext(context.Background(), "downgraded"))
			otherAccount := &Account{ID: 2, Platform: PlatformOpenAI, Type: accountType}
			require.False(t, otherAccount.isModelRateLimitedWithContext(context.Background(), "alias"))
			setAccountModelRateLimitSnapshot(account, "requested", time.Now().Add(-time.Second), OpenAIModelRouterBlockCooldownReason, time.Now())
			require.False(t, account.isModelRateLimitedWithContext(context.Background(), "alias"))
			require.Zero(t, account.GetModelRateLimitRemainingTime("alias"))
			setAccountModelRateLimitSnapshot(account, "requested", time.Now().Add(time.Minute), "existing_transient_reason", time.Now())
			require.Equal(t, accountType != AccountTypeAPIKey, account.isModelRateLimitedWithContext(context.Background(), "alias"), "existing pool exemption is unchanged")
		})
	}
}

func TestModelRouterCooldownHTTPJSONAndSSE(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		for _, body := range []string{`{"model":"gpt-5.6-luna"}`, "data: {\"type\":\"response.created\",\"response\":{\"model\":\"gpt-5.6-luna\"}}\n\n"} {
			t.Run(fmt.Sprintf("%t/%s", enabled, body[:5]), func(t *testing.T) {
				repo := &modelRouterCooldownRepo{}
				svc := &OpenAIGatewayService{accountRepo: repo}
				config := routerBlockTestConfig()
				config.Rules[0].CooldownMinutes = 0
				if enabled {
					config.Rules[0].CooldownMinutes = 10
				}
				snapshot, err := CompileOpenAIModelRouterBlock(config)
				require.NoError(t, err)
				req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"gpt-6-astra"}`))
				resp := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
				svc.guardOpenAIModelRouterResponse(req, resp, &Account{ID: 1, Platform: PlatformOpenAI}, snapshot, "gpt-6-astra")
				_, err = io.ReadAll(resp.Body)
				require.True(t, IsModelRouterBlocked(err))
				_, repeatedErr := io.ReadAll(resp.Body)
				require.Same(t, err, repeatedErr)
				if enabled {
					require.Len(t, repo.writes, 1)
					require.Equal(t, "gpt-6-astra", repo.writes[0].model)
				} else {
					require.Empty(t, repo.writes)
				}
			})
		}
	}
}
