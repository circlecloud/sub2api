package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestExcelImageParentBusinessStateIsolation(t *testing.T) {
	future := time.Now().Add(time.Hour)
	tests := []struct {
		name      string
		configure func(*Account, *Account, *OpenAIGatewayService)
		blocked   bool
	}{
		{"parent_429", func(p, e *Account, s *OpenAIGatewayService) {
			p.RateLimitResetAt = &future
			s.BlockAccountScheduling(p, future, "429")
		}, false},
		{"parent_text_auto_pause", func(p, e *Account, s *OpenAIGatewayService) {
			p.Extra = map[string]any{"auto_pause_5h_threshold": 0.9, "codex_usage_updated_at": time.Now().Format(time.RFC3339), "codex_5h_used_percent": 95.0, "codex_5h_reset_at": future.Format(time.RFC3339)}
		}, false},
		{"parent_image_quota", func(p, e *Account, s *OpenAIGatewayService) {
			setAccountModelRateLimitSnapshot(p, openAIImageGenerationRateLimitKey, future, openAIImageRateLimitReason, time.Now())
		}, false},
		{"parent_model_quota", func(p, e *Account, s *OpenAIGatewayService) {
			setAccountModelRateLimitSnapshot(p, "gpt-image-2", future, "", time.Now())
		}, false},
		{"parent_429_rule", func(p, e *Account, s *OpenAIGatewayService) {
			raw, _ := json.Marshal(TempUnschedState{StatusCode: 429, RuleIndex: 0, MatchedKeyword: "quota", TriggeredAtUnix: time.Now().Unix(), UntilUnix: future.Unix()})
			p.TempUnschedulableUntil = &future
			p.TempUnschedulableReason = string(raw)
		}, false},
		{"shadow_image_model_cooldown", func(p, e *Account, s *OpenAIGatewayService) {
			setAccountModelRateLimitSnapshot(e, openAIImageGenerationRateLimitKey, future, openAIImageRateLimitReason, time.Now())
		}, false},
		{"shadow_legacy_image_quota", func(p, e *Account, s *OpenAIGatewayService) {
			setAccountModelRateLimitSnapshot(e, "openai:excel_image_quota", future, openAIImageRateLimitReason, time.Now())
		}, false},
		{"parent_auth", func(p, e *Account, s *OpenAIGatewayService) { p.Status = StatusError }, true},
		{"parent_runtime_auth_then_429", func(p, e *Account, s *OpenAIGatewayService) {
			s.BlockAccountScheduling(p, time.Now().Add(time.Minute), "401")
			s.BlockAccountScheduling(p, future, "429")
		}, false},
		{"parent_runtime_429_then_auth", func(p, e *Account, s *OpenAIGatewayService) {
			s.BlockAccountScheduling(p, future, "429")
			s.BlockAccountScheduling(p, time.Now().Add(time.Minute), "401")
		}, false},
		{"parent_text_threshold", func(p, e *Account, s *OpenAIGatewayService) {
			p.TempUnschedulableUntil = &future
			p.TempUnschedulableReason = BuildDetailedAccountSchedulingThresholdReason(AccountSchedulingThresholdReasonInput{Platform: PlatformOpenAI, Window: "5h", ThresholdPercent: 90, UsedPercent: 95, Until: future})
			s.BlockAccountScheduling(p, future, AccountSchedulingThresholdReasonSource)
		}, false},
		{"parent_unknown_threshold", func(p, e *Account, s *OpenAIGatewayService) {
			p.TempUnschedulableUntil = &future
			p.TempUnschedulableReason = BuildAccountSchedulingThresholdReason("unknown quota")
		}, false},
		{"parent_unknown_pause", func(p, e *Account, s *OpenAIGatewayService) {
			p.TempUnschedulableUntil = &future
			p.TempUnschedulableReason = "unknown"
		}, false},
		{"parent_overload", func(p, e *Account, s *OpenAIGatewayService) { p.OverloadUntil = &future }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent, excel, _ := excelResourceAccounts()
			excel.Credentials = excelImageAccountFixture().Credentials
			repo := &excelResourceAccountRepo{parent: parent, route: excel}
			svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), cfg: &config.Config{}}
			tt.configure(parent, excel, svc)
			ctx := WithExcelImageAdmissionTask(context.Background(), excelImageTaskFixture())
			selected, _, err := svc.resolveOpenAIExcelSchedulingAccountWithReason(ctx, excel)
			require.NoError(t, err)
			_, forwarded, forwardErr := svc.resolveExcelForwardAccount(ctx, excel)
			if tt.blocked {
				require.Nil(t, selected)
				require.Error(t, forwardErr)
				return
			}
			require.NotNil(t, selected)
			require.NoError(t, forwardErr)
			modelLimited := tt.name == "shadow_image_model_cooldown"
			require.Equal(t, modelLimited, selected.isModelRateLimitedWithContext(ctx, "gpt-image-2"))
			require.Equal(t, modelLimited, forwarded.isModelRateLimitedWithContext(ctx, "gpt-image-2"))
			require.Equal(t, parent.ID, forwarded.ResourceAccountID())
			require.Equal(t, excel.ID, selected.SchedulingAccountID())
			if tt.name == "parent_429" || tt.name == "parent_text_auto_pause" {
				svc.rateLimitService = newExcelTestRateLimiter(t, repo)
				text, _, err := svc.resolveOpenAIExcelSchedulingAccountWithReason(context.Background(), excel)
				require.NoError(t, err)
				require.NotNil(t, text)
				if tt.name == "parent_429" {
					require.Equal(t, &future, parent.RateLimitResetAt)
				}
			}
		})
	}
}

func TestExcelImageSchedulerParent429BothProtocols(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
			t.Run(string(protocol)+map[bool]string{true: "_advanced", false: "_legacy"}[advanced], func(t *testing.T) {
				resetOpenAIAdvancedSchedulerSettingCacheForTest()
				t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
				parent, excel, _ := excelResourceAccounts()
				until := time.Now().Add(time.Hour)
				parent.RateLimitResetAt = &until
				gid := int64(91900)
				excel.GroupIDs = []int64{gid}
				excel.Credentials = excelImageAccountFixture().Credentials
				repo := &schedulerTestOpenAIAccountRepo{accounts: []Account{*parent, *excel}}
				slots := &excelSharedSlotCache{active: map[int64]int{}}
				svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), cfg: &config.Config{}, cache: &schedulerTestGatewayCache{sessionBindings: map[string]int64{}}, concurrencyService: NewConcurrencyService(slots)}
				if advanced {
					svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
				}
				svc.BlockAccountScheduling(parent, until, "429")
				task := excelImageTaskFixture()
				task.Downstream = protocol
				selected, _, plan, err := svc.SelectAccountWithSchedulerForImageTask(context.Background(), &gid, "", "gpt-image-2", nil, NewOpenAIImageSchedulingRequirements(task, "", false, nil))
				require.NoError(t, err)
				require.Equal(t, excel.ID, selected.Account.ID)
				require.Equal(t, OpenAIImageProtocolExcel, plan.Upstream)
				selected.ReleaseFunc()
				ctx := WithExcelImageAdmissionTask(context.Background(), task)
				require.NotNil(t, svc.resolveFreshSchedulableOpenAIAccountBeforeProfit(ctx, selected.Account, PlatformOpenAI, "gpt-image-2", false, OpenAIEndpointCapabilityAny))
				require.NotNil(t, svc.recheckSelectedOpenAIAccountFromDBBeforeProfit(ctx, selected.Account, &gid, PlatformOpenAI, "gpt-image-2", false, OpenAIEndpointCapabilityAny))
				repo.accounts[1].RateLimitResetAt = &until
				require.Nil(t, svc.recheckSelectedOpenAIAccountFromDBBeforeProfit(ctx, selected.Account, &gid, PlatformOpenAI, "gpt-image-2", false, OpenAIEndpointCapabilityAny), "authoritative recheck observes the shadow's ordinary cooldown")
			})
		}
	}
}

func TestExcelImageForwardAndAccountTestsWithParent429(t *testing.T) {
	for _, mode := range []string{"forward", AccountTestModeImage, AccountTestModeImageResponses} {
		t.Run(mode, func(t *testing.T) {
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
				require.Equal(t, int64(41), id)
				require.Equal(t, "Bearer parent-token", req.Header.Get("Authorization"))
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":1,"output_tokens":2}`)))}, nil
			}}
			gateway := excelImageServiceFixture(transport)
			parent := gateway.accountRepo.(*excelTestRepo).parent
			until := time.Now().Add(time.Hour)
			parent.RateLimitResetAt = &until
			setAccountModelRateLimitSnapshot(parent, openAIImageGenerationRateLimitKey, until, openAIImageRateLimitReason, time.Now())
			gateway.BlockAccountScheduling(parent, until, "429")
			c, _ := excelTestContext("")
			if mode == "forward" {
				_, err := gateway.forwardExcelImages(c.Request.Context(), c, excelImageAccountFixture(), excelImageTaskFixture(), "")
				require.NoError(t, err)
			} else {
				service := &AccountTestService{accountRepo: gateway.accountRepo, openaiGatewayService: gateway}
				require.NoError(t, service.testExcelAccountConnection(c, excelImageAccountFixture(), "gpt-image-2", "draw", mode))
			}
			require.Equal(t, 1, transport.calls)
			require.Equal(t, &until, parent.RateLimitResetAt)
		})
	}
}

func TestExcelImage429DoesNotWriteCooldown(t *testing.T) {
	parent, route, _ := excelResourceAccounts()
	repo := &excelResourceAccountRepo{parent: parent, route: route}
	rate := newExcelTestRateLimiter(t, repo)
	ctx := WithExcelImageAdmissionTask(context.Background(), excelImageTaskFixture())
	rate.handleExcelUpstreamError(ctx, route, parent, http.StatusTooManyRequests, http.Header{"Retry-After": {"120"}}, []byte(`{"error":{"code":"usage_limit_reached","message":"quota exhausted"}}`), "gpt-image-2")
	require.Empty(t, repo.rateLimited)
	require.Empty(t, repo.modelLimited)
	require.Empty(t, repo.extraUpdated)
	require.Nil(t, route.RateLimitResetAt)
	require.Nil(t, parent.RateLimitResetAt)
}

func TestExcelImageUsesShadowOrdinarySchedulingState(t *testing.T) {
	parent, route, _ := excelResourceAccounts()
	until := time.Now().Add(time.Hour)
	parent.RateLimitResetAt, route.RateLimitResetAt = &until, &until
	sibling := *route
	sibling.ID++
	sibling.RateLimitResetAt = nil
	repo := &excelTextRecoveryRepo{accounts: map[int64]*Account{parent.ID: parent, route.ID: route, sibling.ID: &sibling}}
	gateway := &OpenAIGatewayService{accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo)}
	ctx := WithExcelImageAdmissionTask(context.Background(), excelImageTaskFixture())
	selected, _, err := gateway.resolveOpenAIExcelSchedulingAccountWithReason(ctx, route)
	require.NoError(t, err)
	require.False(t, selected.IsSchedulable())
	_, _, err = gateway.resolveExcelForwardAccount(ctx, route)
	require.Error(t, err)
	selected, _, err = gateway.resolveOpenAIExcelSchedulingAccountWithReason(ctx, &sibling)
	require.NoError(t, err)
	require.True(t, selected.IsSchedulable(), "a sibling does not inherit shadow or parent business cooldowns")
}

func TestExcelImageSuccessfulProbeRecoversShadowState(t *testing.T) {
	for _, mode := range []string{AccountTestModeImage, AccountTestModeImageResponses} {
		t.Run(mode, func(t *testing.T) {
			parent, route, _ := excelResourceAccounts()
			parent.Credentials = excelTestParent().Credentials
			route.Credentials = excelImageAccountFixture().Credentials
			until := time.Now().Add(time.Hour)
			parent.RateLimitResetAt = &until
			parent.Extra = excelTextQuotaSharedSnapshot(100, until)
			route.TempUnschedulableUntil = &until
			repo := &excelTextRecoveryRepo{accounts: map[int64]*Account{parent.ID: parent, route.ID: route}}
			limiter := newExcelTestRateLimiter(t, repo)
			transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":1,"output_tokens":2}`)))}, nil
			}}
			gateway := excelImageServiceFixture(transport)
			gateway.accountRepo, gateway.rateLimitService = repo, limiter
			tester := &AccountTestService{accountRepo: repo, rateLimitService: limiter, openaiGatewayService: gateway}
			c, _ := excelTestContext("")
			require.NoError(t, tester.testExcelAccountConnection(c, route, "gpt-image-2", "draw", mode))
			require.Equal(t, 1, transport.calls)
			result, err := limiter.RecoverAccountAfterSuccessfulTest(context.Background(), route.ID)
			require.NoError(t, err)
			require.True(t, result.ClearedRateLimit)
			require.Nil(t, route.TempUnschedulableUntil)
			require.Equal(t, &until, parent.RateLimitResetAt)
		})
	}
}

func TestExcelImageSchedulerMixedPoolAndIndependentSlots(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		name := "legacy"
		if advanced {
			name = "advanced"
		}
		t.Run(name, func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
			parent, shadow, _ := excelResourceAccounts()
			gid := int64(91900)
			parent.Schedulable = false
			parent.GroupIDs = []int64{gid}
			shadow.GroupIDs = []int64{gid}
			shadow.Credentials = excelImageAccountFixture().Credentials
			shadow.Priority = -100
			other := Account{ID: 91009, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 3, Priority: 10, GroupIDs: []int64{gid}, Credentials: map[string]any{"api_key": "fixture-only", "model_mapping": map[string]any{"gpt-image-2": "gpt-image-2"}}}
			repo := &schedulerTestOpenAIAccountRepo{accounts: []Account{*parent, *shadow, other}}
			slots := &excelSharedSlotCache{active: map[int64]int{}}
			svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), cfg: &config.Config{}, cache: &schedulerTestGatewayCache{sessionBindings: map[string]int64{}}, concurrencyService: NewConcurrencyService(slots)}
			if advanced {
				svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
			}
			selectTask := func(task *OpenAIImageTask, excluded map[int64]struct{}) (*AccountSelectionResult, error) {
				ctx := WithExcelImageAdmissionTask(WithOpenAIImagesEndpoint(WithOpenAIImageGenerationIntent(context.Background())), task)
				result, _, err := svc.SelectAccountWithSchedulerForImagesEndpoint(ctx, &gid, "", "gpt-image-2", excluded, OpenAIEndpointCapabilityImagesGenerations, OpenAIImagesCapabilityNative)
				return result, err
			}
			selected, err := selectTask(excelImageTaskFixture(), map[int64]struct{}{other.ID: {}})
			require.NoError(t, err)
			require.Equal(t, shadow.ID, selected.Account.ID)
			require.True(t, selected.Acquired)
			require.Equal(t, 1, slots.active[shadow.ID])
			require.Zero(t, slots.active[parent.ID])
			selected.ReleaseFunc()
			require.Zero(t, slots.active[shadow.ID])
			require.Zero(t, slots.active[parent.ID])
		})
	}
}
