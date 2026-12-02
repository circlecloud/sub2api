//go:build unit

package service

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/stretchr/testify/require"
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
