//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The shared LM fixture uses isolated in-memory storage and local HTTP transport.
func siwcIntelligenceLifecycleFixture(t *testing.T) (*OpenAIIntelligenceService, *siwcProbeTestRepo, *siwcProbeTestHTTP, IntelligenceAccountTarget, *siwcProbeRefreshExecutor, *siwcProbeOwnedCache) {
	t.Helper()
	owner, _, base := lmTestFixture(t)
	account := siwcProbeTestAccount(base.Account.ID)
	account.Schedulable = true
	account.Credentials["expires_at"] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	account.Credentials["model_mapping"] = map[string]any{base.Rule.Model: "siwc-text"}
	require.NoError(t, owner.settings.settingRepo.SetMultiple(t.Context(), map[string]string{
		SettingKeyOpenAISIWCFreeModelIDs: `["siwc-text"]`,
		SettingKeyOpenAISIWCPaidModelIDs: `["siwc-text"]`,
	}))
	repo := newSIWCProbeTestRepo(account)
	service, upstream := newSIWCProbeTestService(t, repo, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer fixture-rotated-token", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, siwcProbeTestSample(intelligenceRoundTextForFixture()))
	})
	service.settingService = owner.settings
	service.openaiGatewayService.settingService = owner.settings
	cache := &siwcProbeOwnedCache{}
	executor := &siwcProbeRefreshExecutor{}
	service.openAITokenProvider.refreshAPI = NewOAuthRefreshAPI(repo, cache)
	service.openAITokenProvider.executor = executor
	owner.accounts, owner.tests, owner.store.accounts = repo, service, repo
	cfg, err := owner.settings.GetOpenAIIntelligenceDetectionConfig(t.Context())
	require.NoError(t, err)
	targets, err := resolveLMIntelligenceTargets(t.Context(), owner.settings, account, cfg, true, false)
	require.NoError(t, err)
	for _, target := range targets {
		if !target.RequireCompact && target.Rule.Model == base.Rule.Model {
			require.Empty(t, target.UnsupportedReason)
			return owner, repo, upstream, target, executor, cache
		}
	}
	t.Fatal("missing SIWC lifecycle target")
	return nil, nil, nil, IntelligenceAccountTarget{}, nil, nil
}

func TestSIWCIntelligenceControlledRefreshPinsEvidenceBeforeRound(t *testing.T) {
	owner, repo, upstream, target, executor, _ := siwcIntelligenceLifecycleFixture(t)
	oldIdentity := target.Target.Identity
	lease := intelligenceRouteLease{key: "fixture-siwc-lifecycle-lease", owner: "fixture-siwc-lifecycle-owner"}
	require.NoError(t, owner.store.client.Set(t.Context(), lease.key, lease.owner, intelligenceRouteLeaseTTL).Err())
	task := newIntelligenceTask(target.Account.ID, target.Rule.Model, "manual")
	task.setTarget(target)
	ctx := context.WithValue(t.Context(), intelligenceSourceKey{}, "manual")
	ctx = context.WithValue(ctx, intelligenceRouteLeaseContextKey{}, lease)
	ctx = context.WithValue(ctx, intelligenceTaskKey{}, task)
	result, saved, reason := owner.executeIntelligence(ctx, target, nil, nil)
	require.Empty(t, reason)
	require.True(t, saved)
	require.NotNil(t, result.LMDetector)
	require.Equal(t, "completed", result.LMDetector.Execution.Status)
	require.Contains(t, []string{"match", "mismatch"}, result.LMDetector.Comparison.Status)
	require.True(t, result.LMDetector.Policy.Applied)
	require.EqualValues(t, 1, executor.calls.Load())
	require.NotEmpty(t, upstream.inferenceRequests())
	fresh, err := repo.GetByID(t.Context(), target.Account.ID)
	require.NoError(t, err)
	task.mu.Lock()
	preparedIdentity := task.target.Identity
	preparedTarget := task.target
	task.mu.Unlock()
	require.NotEqual(t, oldIdentity, preparedIdentity)
	require.Equal(t, intelligenceAccountIdentity(fresh), preparedIdentity)
	expected := target.Target
	expected.Identity = preparedIdentity
	require.Equal(t, expected, preparedTarget, "only the proven refreshed credential identity may change")
	stored, err := owner.store.testLMRecord(t.Context(), preparedTarget)
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.Len(t, stored.History, 1)
	old, err := owner.store.testLMRecord(t.Context(), target.Target)
	require.NoError(t, err)
	require.Nil(t, old)
}

func TestSIWCIntelligencePreparationRejectsReauthorizationOrConfigurationChange(t *testing.T) {
	for _, change := range []string{"reauthorization", "mapping", "rules"} {
		t.Run(change, func(t *testing.T) {
			owner, repo, upstream, target, executor, _ := siwcIntelligenceLifecycleFixture(t)
			switch change {
			case "reauthorization":
				repo.mutate(target.Account.ID, func(a *Account) {
					a.Credentials["access_token"] = "fixture-external-reauthorized-token"
					a.Credentials["refresh_token"] = "fixture-external-refresh-token"
				})
			case "mapping":
				repo.mutate(target.Account.ID, func(a *Account) { a.Credentials["model_mapping"] = map[string]any{target.Rule.Model: "other-model"} })
			case "rules":
				cfg, err := owner.settings.GetOpenAIIntelligenceDetectionConfig(t.Context())
				require.NoError(t, err)
				cfg.Revision = "fixture-new-config"
				intelligenceSaveTestConfig(t, owner.settings.settingRepo.(*intelligenceSettingsRepository).modelRouterBlockRepo, cfg)
			}
			_, err := owner.prepareSIWCIntelligenceTarget(t.Context(), target)
			require.EqualError(t, err, "target_changed")
			require.Zero(t, executor.calls.Load())
			require.Empty(t, upstream.inferenceRequests())
		})
	}
}

func TestSIWCIntelligencePreparationRejectsReauthorizationBeforeOwnedLock(t *testing.T) {
	owner, repo, upstream, target, executor, cache := siwcIntelligenceLifecycleFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	cache.onAcquire = func() { close(entered); <-release }
	finished := make(chan error, 1)
	go func() { _, err := owner.prepareSIWCIntelligenceTarget(t.Context(), target); finished <- err }()
	<-entered
	repo.mutate(target.Account.ID, func(a *Account) {
		a.Credentials["access_token"] = "fixture-concurrent-reauthorization"
		a.Credentials["refresh_token"] = "fixture-concurrent-refresh"
	})
	close(release)
	require.EqualError(t, <-finished, "target_changed")
	require.Zero(t, executor.calls.Load())
	require.Empty(t, upstream.inferenceRequests())
}

func TestSIWCAccountTestDefaultSelectionRequiresConfiguredModel(t *testing.T) {
	for name, paidModels := range map[string]string{
		"empty":     `[]`,
		"malformed": `{"ids":["legacy-model"]}`,
		"different": `["configured-model"]`,
	} {
		t.Run(name, func(t *testing.T) {
			account := siwcProbeTestAccount(721)
			account.Credentials["model_mapping"] = map[string]any{"legacy-alias": "legacy-model"}
			account.Extra = map[string]any{"openai_siwc_model_catalog": map[string]any{"models": []string{"legacy-model"}}}
			repo := newSIWCProbeTestRepo(account)
			repo.mutate(*account.ParentAccountID, func(parent *Account) { parent.Credentials["plan_type"] = "plus" })
			service, upstream := newSIWCProbeTestService(t, repo, func(w http.ResponseWriter, r *http.Request) {
				t.Error("unconfigured model reached inference")
				w.WriteHeader(http.StatusInternalServerError)
			})
			require.NoError(t, service.settingService.settingRepo.SetMultiple(t.Context(), map[string]string{
				SettingKeyOpenAIPaidModelIDs:     `["legacy-model"]`,
				SettingKeyOpenAISIWCPaidModelIDs: paidModels,
			}))
			models, err := service.FetchOpenAIAccountModels(t.Context(), account)
			require.NoError(t, err)
			require.Empty(t, models)
			body, err := runSIWCProbeAccountTest(service, t.Context(), account.ID, "", AccountTestModeDefault)
			require.Error(t, err)
			require.Contains(t, body, "OPENAI_SIWC_MODEL_UNAVAILABLE")
			require.Empty(t, upstream.inferenceRequests())
		})
	}
}
