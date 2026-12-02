//go:build unit

package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func intelligenceRoundText() string {
	return intelligenceRoundTextForFixture()
}
func intelligenceRoundResponses() []*http.Response {
	out := make([]*http.Response, 3)
	for i := range out {
		out[i] = newJSONResponse(http.StatusOK, "data: "+intelligenceTestSample("diagnostic-model", intelligenceRoundText())+"\n\n")
	}
	return out
}
func intelligenceMatchingConfig(t *testing.T, store *IntelligenceStore) OpenAIIntelligenceDetectionConfig {
	t.Helper()
	cfg := DefaultOpenAIIntelligenceDetectionConfig()
	cfg.Enabled, cfg.GlobalDefaultEnabled = true, true
	cfg.Revision = "epoch"
	cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{{RequestModels: []string{"gpt-5.4"}, TargetModels: []string{}}}
	cfg.Rules = []OpenAIIntelligenceDetectionRule{{Model: "gpt-5.4", Mode: IntelligenceModeEnable}}
	cfg.ModelMappings = []OpenAIIntelligenceModelMapping{{Model: "gpt-5.4", ExpectedModelID: "synthetic-a"}}
	return cfg
}

func TestIntelligenceAPIKeyAdmission(t *testing.T) {
	for _, manual := range []bool{false, true} {
		for _, key := range []string{"  api-only-key  ", "  "} {
			t.Run(fmt.Sprintf("manual=%v/key=%q", manual, key), func(t *testing.T) {
				ctx := context.Background()
				svc, upstream, oldTarget := intelligenceManualFixture(t)
				account, err := svc.accounts.GetByID(ctx, oldTarget.Target.AccountID)
				require.NoError(t, err)
				account.Type = AccountTypeAPIKey
				account.Credentials = map[string]any{"api_key": key, "base_url": "https://probe.example/v1"}
				account.Extra = map[string]any{"openai_responses_mode": "force_responses"}
				svc.accounts.(*intelligenceMemoryAccounts).set(account)
				cfg, err := svc.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
				require.NoError(t, err)
				target := intelligenceSupportedTarget(t, svc.settings, account, cfg)
				if manual {
					require.NoError(t, svc.ManualTest(ctx, account.ID, target.Rule.Model, func(string, any) error { return nil }))
				} else {
					svc.runRound(ctx)
				}
				if strings.TrimSpace(key) == "" {
					require.Empty(t, upstream.requests)
					return
				}
				require.Len(t, upstream.requests, 1)
				record, err := svc.store.testLMRecord(ctx, target.Target)
				require.NoError(t, err)
				require.NotNil(t, record)
				require.Len(t, record.History, 1)
				require.Equal(t, "match", record.History[0].Verdict)
				require.Equal(t, 1, record.History[0].UsedOutputs)
				for _, req := range upstream.requests {
					require.Equal(t, "Bearer api-only-key", req.Header.Get("Authorization"))
				}
			})
		}
	}
}

func TestIntelligenceExcelTextAdmission(t *testing.T) {
	for _, mode := range []string{"normal", "shadow-cooldown", "shadow-temp", "web-429", "codex-quota", "parent-error", "token-expired"} {
		for _, entry := range []string{"manual", "background", "probe"} {
			t.Run(mode+"/"+entry, func(t *testing.T) {
				ctx := context.Background()
				store := intelligenceConfiguredStore(t)
				cfg := intelligenceMatchingConfig(t, store)
				settings, _ := intelligenceTestSettings(t, store, cfg)
				parent, shadow, _ := excelResourceAccounts()
				parent.Credentials["access_token"] = "parent-token"
				parent.Extra = map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "disabled"}}
				shadow.Credentials = map[string]any{"model_mapping": map[string]any{cfg.Rules[0].Model: "Case-Sensitive-Model"}}
				until := time.Now().Add(time.Hour)
				wantReason := ""
				switch mode {
				case "shadow-cooldown":
					shadow.RateLimitResetAt = &until
					wantReason = "account_rate_limited"
				case "shadow-temp":
					shadow.TempUnschedulableUntil = &until
					wantReason = "account_unavailable"
				case "web-429":
					parent.RateLimitResetAt = &until
				case "codex-quota":
					parent.TempUnschedulableUntil = &until
					parent.TempUnschedulableReason = fmt.Sprintf(`{"source":%q,"platform":"openai","window":"5h"}`, AccountSchedulingThresholdReasonSource)
				case "parent-error":
					parent.Status = StatusError
					wantReason = "credentials_unavailable"
				case "token-expired":
					parent.Credentials["expires_at"] = time.Now().Add(-time.Hour).Format(time.RFC3339)
				}
				accounts := &intelligenceMemoryAccounts{rows: map[int64]*Account{parent.ID: parent, shadow.ID: shadow}}
				calls := 0
				upstream := &excelTestHTTP{do: func(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
					calls++
					require.Equal(t, parent.ID, id)
					return newJSONResponse(http.StatusOK, "data: "+intelligenceTestSample("diagnostic-model", intelligenceRoundText())+"\n\n"), nil
				}}
				tests := &AccountTestService{httpUpstream: upstream, accountRepo: accounts, openaiGatewayService: &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: accounts}}}
				svc := NewOpenAIIntelligenceService(settings, store, tests, accounts)
				account, err := loadIntelligenceAccount(ctx, accounts, shadow.ID)
				require.NoError(t, err)
				target := intelligenceSupportedTarget(t, settings, account, cfg)
				var result *LMDetectorResult
				switch entry {
				case "manual":
					var final IntelligenceManualResult
					require.NoError(t, svc.ManualTest(ctx, shadow.ID, target.Rule.Model, func(event string, data any) error {
						if event == "result" {
							final = data.(IntelligenceManualResult)
						}
						return nil
					}))
					result = final.Result.LMDetector
					if wantReason != "" {
						require.Equal(t, wantReason, final.Reason)
					}
				case "background":
					svc.runRound(ctx)
				case "probe":
					round := (lmDetector{}).NewRound(target, time.Now(), "")
					result = tests.executeIntelligenceProbe(ctx, account, target.Target.Model, target.Rule, nil, nil, intelligenceSampleBudget{initial: intelligenceSampleTimeout, extended: intelligenceSampleExtendedTimeout}, round).LMDetector
					if wantReason != "" {
						require.Equal(t, wantReason, result.Execution.Reason)
					}
				}
				if wantReason == "" {
					require.Equal(t, 1, calls)
					if entry == "background" {
						result, err = store.lmLatest(ctx, target.Target)
						require.NoError(t, err)
					}
					require.NotNil(t, result)
					require.Equal(t, "completed", result.Execution.Status)
					require.Equal(t, "match", result.Comparison.Status)
					require.Equal(t, 1, result.Analysis.ValidSamples)
					require.Equal(t, 1, result.Execution.Requests)
				} else {
					require.Zero(t, calls)
				}
			})
		}
	}
}

func TestIntelligenceExcelQuotaStopsSubsequentSamples(t *testing.T) {
	for _, failure := range []string{"shadow-cooldown", "shadow-temp"} {
		t.Run(failure, func(t *testing.T) {
			ctx := context.Background()
			store := intelligenceConfiguredStore(t)
			cfg := intelligenceMatchingConfig(t, store)
			cfg.MatchPassRate, cfg.MismatchPassRate = 100, 100
			settings, _ := intelligenceTestSettings(t, store, cfg)
			parent, shadow, _ := excelResourceAccounts()
			parent.Credentials["access_token"] = "parent-token"
			shadow.Credentials = map[string]any{"model_mapping": map[string]any{cfg.Rules[0].Model: "Case-Sensitive-Model"}}
			accounts := &intelligenceMemoryAccounts{rows: map[int64]*Account{parent.ID: parent, shadow.ID: shadow}}
			calls := 0
			upstream := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				calls++
				until := time.Now().Add(time.Hour)
				current, err := accounts.GetByID(ctx, shadow.ID)
				require.NoError(t, err)
				if failure == "shadow-cooldown" {
					current.RateLimitResetAt = &until
				} else {
					current.TempUnschedulableUntil = &until
				}
				accounts.set(current)
				return newJSONResponse(http.StatusOK, "data: "+intelligenceTestSample("diagnostic-model", intelligenceRoundText())+"\n\n"), nil
			}}
			tests := &AccountTestService{accountRepo: accounts, httpUpstream: upstream, openaiGatewayService: &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: accounts}}}
			svc := NewOpenAIIntelligenceService(settings, store, tests, accounts)
			account, err := loadIntelligenceAccount(ctx, accounts, shadow.ID)
			require.NoError(t, err)
			target := intelligenceSupportedTarget(t, settings, account, cfg)
			seedLMTestCooldown(t, store, target, cfg)
			var final IntelligenceManualResult
			require.NoError(t, svc.ManualTest(ctx, shadow.ID, target.Rule.Model, func(event string, data any) error {
				if event == "result" {
					final = data.(IntelligenceManualResult)
				}
				return nil
			}))
			require.Equal(t, 1, calls)
			require.True(t, final.Saved)
			observed := observeLMProbe(final.Result)
			require.Equal(t, 1, observed.UsedOutputs)
			require.Equal(t, "match", observed.Verdict)
			require.True(t, observed.AffectsBlocking)
			require.Equal(t, "applied", observed.Policy.Reason)
			fresh, err := accounts.GetByID(ctx, shadow.ID)
			require.NoError(t, err)
			if failure == "shadow-cooldown" {
				require.Empty(t, final.Reason)
				require.Empty(t, observed.Reason)
				require.Equal(t, "completed", observed.Execution.Status)
				require.Equal(t, "account_rate_limited", observed.RequestParameters["stop_reason"])
				require.NotNil(t, fresh.RateLimitResetAt)
				require.True(t, fresh.RateLimitResetAt.After(time.Now()))
			} else {
				require.Equal(t, "account_unavailable", final.Reason)
				require.Equal(t, "account_unavailable", observed.Reason)
				require.Equal(t, "failed", observed.Execution.Status)
				require.NotContains(t, observed.RequestParameters, "stop_reason")
				require.NotNil(t, fresh.TempUnschedulableUntil)
				require.True(t, fresh.TempUnschedulableUntil.After(time.Now()))
			}
			require.Nil(t, store.lmCooldown(ctx, target.Target))
			record, err := store.testLMRecord(ctx, target.Target)
			require.NoError(t, err)
			require.NotNil(t, record)
			require.Len(t, record.History, 1)
			require.Equal(t, 1, record.History[0].UsedOutputs)
		})
	}
}

func TestIntelligenceRoundAccountAndModelMatrix(t *testing.T) {
	store := intelligenceConfiguredStore(t)
	base := intelligenceMatchingConfig(t, store)
	for _, enabled := range []bool{false, true} {
		for _, defaultEnabled := range []bool{false, true} {
			for _, accountMode := range []string{"inherit", "enabled", "disabled"} {
				for _, modelMode := range []string{IntelligenceModeObserve, IntelligenceModeEnable, IntelligenceModeDisabled} {
					t.Run(fmt.Sprintf("%v/%v/%s/%s", enabled, defaultEnabled, accountMode, modelMode), func(t *testing.T) {
						cfg := base.Clone()
						cfg.Enabled = enabled
						cfg.GlobalDefaultEnabled = defaultEnabled
						cfg.Revision = fmt.Sprintf("%v-%v-%s-%s", enabled, defaultEnabled, accountMode, modelMode)
						cfg.Rules[0].Mode = modelMode
						settings, _ := intelligenceTestSettings(t, store, cfg)
						account := intelligenceSchedulingAccount(91)
						account.Extra = map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": accountMode}}
						upstream := &queuedHTTPUpstream{responses: intelligenceRoundResponses()}
						accounts := &intelligenceMemoryAccounts{rows: map[int64]*Account{account.ID: account}}
						svc := NewOpenAIIntelligenceService(settings, store, &AccountTestService{httpUpstream: upstream}, accounts)
						svc.runRound(context.Background())
						want := enabled && (accountMode == "enabled" || accountMode == "inherit" && defaultEnabled) && modelMode != IntelligenceModeDisabled
						if want {
							require.Len(t, upstream.requests, 1)
							target := intelligenceSupportedTarget(t, settings, account, cfg)
							result, err := store.lmLatest(context.Background(), target.Target)
							require.NoError(t, err)
							require.NotNil(t, result)
							require.Equal(t, "completed", result.Execution.Status)
							require.Equal(t, "match", result.Comparison.Status)
							require.Equal(t, 1, result.Analysis.ValidSamples)
							require.Equal(t, 1, result.Execution.Requests)
						} else {
							require.Empty(t, upstream.requests)
						}
					})
				}
			}
		}
	}
}

type intelligenceMutatingUpstream struct {
	*queuedHTTPUpstream
	hook func(int)
}

func (u *intelligenceMutatingUpstream) DoWithTLS(req *http.Request, proxy string, id int64, n int, p *tlsfingerprint.Profile) (*http.Response, error) {
	response, err := u.queuedHTTPUpstream.DoWithTLS(req, proxy, id, n, p)
	if u.hook != nil {
		u.hook(len(u.requests))
	}
	return response, err
}

func TestIntelligenceStoppedAccountRequiresManualSource(t *testing.T) {
	svc, upstream, target := intelligenceManualFixture(t)
	ctx := context.Background()
	account, err := svc.accounts.GetByID(ctx, target.Target.AccountID)
	require.NoError(t, err)
	account.Schedulable = false
	svc.accounts.(*intelligenceMemoryAccounts).set(account)
	manualCtx := context.WithValue(ctx, intelligenceSourceKey{}, "manual")
	require.True(t, intelligenceAccountAvailable(manualCtx, account))
	require.False(t, intelligenceAccountAvailable(manualCtx, nil))
	require.False(t, account.Schedulable)
	svc.runRound(ctx)
	require.Empty(t, upstream.requests)
}

func TestIntelligenceExcelParentIdentityFreshness(t *testing.T) {
	ctx := context.Background()
	store := intelligenceConfiguredStore(t)
	cfg := intelligenceAliasConfig(t, store)
	settings, _ := intelligenceTestSettings(t, store, cfg)
	parent, shadow, _ := excelResourceAccounts()
	parent.Credentials["access_token"] = "parent-token"
	shadow.Credentials = map[string]any{"model_mapping": map[string]any{cfg.Rules[0].Model: "Case-Sensitive-Model"}}
	accounts := &intelligenceMemoryAccounts{rows: map[int64]*Account{parent.ID: parent, shadow.ID: shadow}}
	store.accounts = accounts
	account, err := loadIntelligenceAccount(ctx, accounts, shadow.ID)
	require.NoError(t, err)
	target := intelligenceSupportedTarget(t, settings, account, cfg)
	changed := *parent
	changed.Credentials = map[string]any{"access_token": "new-parent-token"}
	accounts.set(&changed)
	current, err := loadIntelligenceAccount(ctx, accounts, shadow.ID)
	require.NoError(t, err)
	next := intelligenceSupportedTarget(t, settings, current, cfg)
	require.NotEqual(t, target.Target.Identity, next.Target.Identity)
}

func TestIntelligenceStopsAtAuthoritativeAccountBoundary(t *testing.T) {
	for _, manual := range []bool{false, true} {
		for _, before := range []bool{false, true} {
			for _, change := range []string{"error", "disabled", "unschedulable", "excel-parent"} {
				t.Run(fmt.Sprintf("manual=%v/before=%v/%s", manual, before, change), func(t *testing.T) {
					ctx := context.Background()
					store := intelligenceConfiguredStore(t)
					cfg := intelligenceMatchingConfig(t, store)
					cfg.MatchPassRate, cfg.MismatchPassRate = 100, 100
					settings, _ := intelligenceTestSettings(t, store, cfg)
					account := intelligenceSchedulingAccount(91)
					rows := map[int64]*Account{account.ID: account}
					var parent *Account
					if change == "excel-parent" {
						parent, account, _ = excelResourceAccounts()
						parent.Credentials["access_token"] = "parent-token"
						parent.Extra = map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "disabled"}}
						account.Credentials = map[string]any{"model_mapping": map[string]any{cfg.Rules[0].Model: "Case-Sensitive-Model"}}
						rows = map[int64]*Account{account.ID: account, parent.ID: parent}
					}
					accounts := &intelligenceMemoryAccounts{rows: rows}
					store.accounts = accounts
					runtime, err := loadIntelligenceAccount(ctx, accounts, account.ID)
					require.NoError(t, err)
					target := intelligenceSupportedTarget(t, settings, runtime, cfg)
					previous := LMDetectorResult{Engine: IntelligenceEngineLMDetector, RoundID: "seed", CheckedAt: time.Now().Add(-time.Hour), RequestModel: target.Rule.Model, UpstreamModel: target.Target.Model, RuleDigest: target.Target.RuleDigest, Execution: LMDetectorExecution{Status: "completed"}, Comparison: LMDetectorComparison{Status: "mismatch"}}
					require.NoError(t, store.saveLM(ctx, target.Target, &previous, store.client.TxPipeline()))
					seedLMTestCooldown(t, store, target, cfg)
					invalidate := func() {
						fresh, err := accounts.GetByID(ctx, account.ID)
						require.NoError(t, err)
						switch change {
						case "error":
							fresh.Status = "error"
						case "disabled":
							fresh.Status = "disabled"
						case "unschedulable":
							fresh.Schedulable = false
						case "excel-parent":
							fresh, err = accounts.GetByID(ctx, parent.ID)
							require.NoError(t, err)
							fresh.Status = "error"
						}
						accounts.set(fresh)
					}
					calls := 0
					stopAfterFirst := true
					upstream := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						calls++
						if calls == 1 && stopAfterFirst {
							invalidate()
						}
						return newJSONResponse(http.StatusOK, "data: "+intelligenceTestSample("diagnostic-model", intelligenceRoundText())+"\n\n"), nil
					}}
					tests := &AccountTestService{httpUpstream: upstream, accountRepo: accounts, openaiGatewayService: &OpenAIGatewayService{rateLimitService: newExcelTestRateLimiter(t, accounts)}}
					svc := NewOpenAIIntelligenceService(settings, store, tests, accounts)
					if before {
						invalidate()
					}
					manualStopped := manual && change == "unschedulable"
					evidenceUsable := manualStopped || !before
					wantOutputs := 1
					if manualStopped {
						wantOutputs = intelligenceSamples
					}
					var final IntelligenceManualResult
					samples, progress := 0, 0
					if manual {
						require.NoError(t, svc.ManualTest(ctx, account.ID, target.Rule.Model, func(name string, data any) error {
							switch name {
							case "result":
								final = data.(IntelligenceManualResult)
							case "sample":
								samples++
							case "progress":
								p := data.(IntelligenceProgress)
								if p.Status != "pending" && p.ReceivedCount == 0 && p.Delta == "" {
									progress++
								}
							}
							return nil
						}))
						require.Equal(t, evidenceUsable, final.Saved)
						require.Equal(t, evidenceUsable, final.Result.LMDetector.Policy.Applied)
						if evidenceUsable {
							require.Equal(t, "match", observeLMProbe(final.Result).Verdict)
							require.Equal(t, wantOutputs, observeLMProbe(final.Result).UsedOutputs)
							require.Equal(t, "applied", final.Result.LMDetector.Policy.Reason)
						} else {
							require.Empty(t, observeLMProbe(final.Result).Verdict)
						}
					} else {
						svc.runRound(ctx)
					}
					want := 1
					if before {
						want = 0
					}
					if manualStopped {
						want = intelligenceSamples
					}
					require.Equal(t, want, calls)
					if manual {
						require.Equal(t, want, samples)
						require.Equal(t, want, progress)
					}
					record, err := store.testLMRecord(ctx, target.Target)
					require.NoError(t, err)
					require.NotNil(t, record)
					require.Equal(t, !evidenceUsable, record.Blocked)
					fresh, err := accounts.GetByID(ctx, account.ID)
					require.NoError(t, err)
					if evidenceUsable {
						require.Len(t, record.History, 2)
						latest := record.History[1]
						require.Equal(t, "match", latest.Verdict)
						require.Equal(t, wantOutputs, latest.UsedOutputs)
						require.Equal(t, want, latest.Execution.Requests)
						require.True(t, latest.Policy.Applied)
						require.Equal(t, "applied", latest.Policy.Reason)
						if manualStopped {
							require.Equal(t, "completed", latest.Execution.Status)
							require.Empty(t, latest.Execution.Reason)
						} else {
							require.Equal(t, "failed", latest.Execution.Status)
							wantReason := "account_unavailable"
							if change == "excel-parent" {
								wantReason = "credentials_unavailable"
							}
							require.Equal(t, wantReason, latest.Execution.Reason)
							if manual {
								require.Equal(t, wantReason, final.Reason)
							}
						}
						require.Nil(t, store.lmCooldown(ctx, target.Target))
					} else {
						require.Len(t, record.History, 1, "unstarted routes preserve previous evidence")
						require.NotNil(t, store.lmCooldown(ctx, target.Target))
					}
					if change == "error" || change == "disabled" {
						require.Equal(t, change, fresh.Status, "evidence must not clear account health")
					} else if change == "unschedulable" {
						require.False(t, fresh.Schedulable)
					} else if change == "excel-parent" {
						freshParent, err := accounts.GetByID(ctx, parent.ID)
						require.NoError(t, err)
						require.Equal(t, "error", freshParent.Status)
					}
					// A recovered account can complete another round with the same detection policy.
					stopAfterFirst = false
					accounts.set(account)
					if parent != nil {
						accounts.set(parent)
					}
					require.NoError(t, svc.ManualTest(ctx, account.ID, target.Rule.Model, nil))
					require.Equal(t, want+intelligenceSamples, calls)
					fresh, err = accounts.GetByID(ctx, account.ID)
					require.NoError(t, err)
					require.Nil(t, store.lmCooldown(ctx, target.Target))
				})
			}
		}
	}
}

func TestIntelligenceManualRechecksHealthAfterProgress(t *testing.T) {
	svc, upstream, target := intelligenceManualFixture(t)
	samples := 0
	var final IntelligenceManualResult
	err := svc.ManualTest(context.Background(), target.Target.AccountID, target.Rule.Model, func(name string, data any) error {
		switch name {
		case "progress":
			account, err := svc.accounts.GetByID(context.Background(), target.Target.AccountID)
			require.NoError(t, err)
			account.Status = "error"
			svc.accounts.(*intelligenceMemoryAccounts).set(account)
		case "sample":
			samples++
		case "result":
			final = data.(IntelligenceManualResult)
		}
		return nil
	})
	require.NoError(t, err)
	require.Empty(t, upstream.requests)
	require.Zero(t, samples, "unissued requests are not samples")
	require.True(t, final.Saved)
	require.Equal(t, "account_unavailable", final.Reason)
	require.Empty(t, observeLMProbe(final.Result).Verdict)
}

type intelligenceTransientUnavailableAccounts struct {
	*intelligenceMemoryAccounts
	failNext bool
}

func (r *intelligenceTransientUnavailableAccounts) GetByID(ctx context.Context, id int64) (*Account, error) {
	if r.failNext {
		r.failNext = false
		return nil, fmt.Errorf("temporarily unavailable")
	}
	return r.intelligenceMemoryAccounts.GetByID(ctx, id)
}

func TestIntelligenceExcelAcceptedRoundUsesConsistentRequestSnapshot(t *testing.T) {
	for _, source := range []string{"manual", "background"} {
		for _, mapping := range []string{"inherited", "explicit"} {
			for _, boundary := range []string{"before_dispatch", "between_samples"} {
				t.Run(source+"/"+mapping+"/"+boundary, func(t *testing.T) {
					ctx := context.Background()
					gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
					t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
					store := intelligenceConfiguredStore(t)
					cfg := intelligenceMatchingConfig(t, store)
					cfg.MatchPassRate, cfg.MismatchPassRate = 100, 100
					settings, settingsRepo := intelligenceTestSettings(t, store, cfg)
					settingsRepo.values[SettingKeyOpenAIExcelContextCompactThreshold] = "12345"
					settingsRepo.values[SettingKeyOpenAIExcelPaidModels] = fmt.Sprintf("[%q]", cfg.Rules[0].Model)
					parent, shadow, _ := excelResourceAccounts()
					parent.Credentials["access_token"] = "parent-token"
					parent.Credentials["chatgpt_account_id"] = "original-parent"
					parent.Credentials["user_agent"] = "original-agent"
					parent.Credentials["plan_type"] = "plus"
					shadow.Credentials = map[string]any{}
					if mapping == "explicit" {
						shadow.Credentials["model_mapping"] = map[string]any{cfg.Rules[0].Model: "Case-Sensitive-Model"}
					}
					accounts := &intelligenceMemoryAccounts{rows: map[int64]*Account{parent.ID: parent, shadow.ID: shadow}}
					tests := &AccountTestService{accountRepo: accounts, openaiGatewayService: &OpenAIGatewayService{settingService: settings, rateLimitService: newExcelTestRateLimiter(t, accounts)}}
					svc := NewOpenAIIntelligenceService(settings, store, tests, accounts)
					target := intelligenceSupportedTarget(t, settings, shadow, cfg)
					mutate := func() {
						fresh := *parent
						fresh.Credentials = map[string]any{"access_token": "refreshed-token", "chatgpt_account_id": "changed-parent", "user_agent": "changed-agent", "plan_type": "free"}
						accounts.set(&fresh)
						if mapping == "explicit" {
							shadow.Credentials["model_mapping"].(map[string]any)[cfg.Rules[0].Model] = "changed-model"
						}
						settingsRepo.values[SettingKeyOpenAIExcelContextCompactThreshold] = "99999"
						settingsRepo.values[SettingKeyOpenAIExcelFreeModels] = `["changed-model"]`
						settingsRepo.values[SettingKeyOpenAIExcelPaidModels] = `["changed-model"]`
						gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
					}
					calls := 0
					tests.httpUpstream = &excelTestHTTP{do: func(request *http.Request, _ string, id int64, concurrency int) (*http.Response, error) {
						calls++
						require.Equal(t, parent.ID, id)
						require.Equal(t, parent.Concurrency, concurrency)
						require.Equal(t, "Bearer parent-token", request.Header.Get("Authorization"))
						require.Equal(t, "original-parent", request.Header.Get("ChatGPT-Account-Id"))
						require.Equal(t, "original-agent", request.Header.Get("User-Agent"))
						raw, err := io.ReadAll(request.Body)
						require.NoError(t, err)
						require.Equal(t, target.Target.Model, gjson.GetBytes(raw, "model").String())
						require.Equal(t, int64(12345), gjson.GetBytes(raw, "context_management.0.compact_threshold").Int())
						if boundary == "between_samples" && calls == 1 {
							mutate()
						}
						return newJSONResponse(http.StatusOK, "data: "+intelligenceTestSample("diagnostic-model", intelligenceRoundText())+"\n\n"), nil
					}}
					if source == "manual" {
						var final IntelligenceManualResult
						require.NoError(t, svc.ManualTest(ctx, shadow.ID, target.Rule.Model, func(event string, data any) error {
							if event == "start" && boundary == "before_dispatch" {
								mutate()
							}
							if event == "result" {
								final = data.(IntelligenceManualResult)
							}
							return nil
						}))
						require.True(t, final.Saved)
						require.Empty(t, final.Reason)
						require.Equal(t, "configuration_changed", final.Result.LMDetector.Policy.Reason)
						require.True(t, intelligenceHasLMTestConclusion(observeLMProbe(final.Result)))
						require.Equal(t, observeLMProbe(final.Result).Category, observeLMProbe(final.Result).Verdict)
					} else {
						if boundary == "before_dispatch" {
							mutate()
						}
						svc.probe(ctx, cfg, target, nil)
					}
					require.Equal(t, intelligenceSamples, calls)
					record, err := store.testLMRecord(ctx, target.Target)
					require.NoError(t, err)
					require.NotNil(t, record)
					require.Equal(t, target.Target.Model, record.History[0].UpstreamModel)
					require.Equal(t, intelligenceSamples, record.History[0].UsedOutputs)
				})
			}
		}
	}
}

func TestIntelligenceRoundUnconfiguredAndLifecycle(t *testing.T) {
	store := intelligenceConfiguredStore(t)
	cfg := intelligenceAliasConfig(t, store)
	settings, _ := intelligenceTestSettings(t, store, cfg)
	accounts := &intelligenceMemoryAccounts{rows: map[int64]*Account{91: intelligenceSchedulingAccount(91)}}
	store.initLMDetector(t.TempDir())
	upstream := &queuedHTTPUpstream{}
	svc := NewOpenAIIntelligenceService(settings, store, &AccountTestService{httpUpstream: upstream}, accounts)
	svc.runRound(context.Background())
	require.Empty(t, upstream.requests)
	require.Zero(t, accounts.lists)
	require.False(t, svc.roundRunning)
	svc.Start()
	svc.NotifyConfigChanged()
	svc.Stop()
	svc.Stop()
	select {
	case <-svc.done:
	default:
		t.Fatal("service did not stop")
	}
}
