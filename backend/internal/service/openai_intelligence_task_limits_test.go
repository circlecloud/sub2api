//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

var intelligenceLimitModels = []string{"gpt-5.4", "gpt-5.6-sol", "gpt-5.6-luna"}

type intelligenceLimitRoute struct {
	account int64
	model   string
}

type intelligenceLimitGate struct {
	proceed chan struct{}
	once    sync.Once
}

type intelligenceLimitSettingsRepo struct {
	*intelligenceTaskSettingsRepo
	reads atomic.Int64
}

func (r *intelligenceLimitSettingsRepo) GetValue(ctx context.Context, key string) (string, error) {
	r.reads.Add(1)
	return r.intelligenceTaskSettingsRepo.GetValue(ctx, key)
}

type intelligenceLimitFixture struct {
	svc      *OpenAIIntelligenceService
	cfg      OpenAIIntelligenceDetectionConfig
	repo     *intelligenceLimitSettingsRepo
	accounts *intelligenceMemoryAccounts
	ctx      context.Context
	cancel   context.CancelCauseFunc
	wg       sync.WaitGroup
	mu       sync.Mutex
	calls    map[intelligenceLimitRoute]int
	gates    map[intelligenceLimitRoute]*intelligenceLimitGate
	failure  atomic.Bool
}

func newIntelligenceLimitFixture(t *testing.T) *intelligenceLimitFixture {
	t.Helper()
	store := intelligenceConfiguredStore(t)
	cfg := intelligenceMatchingConfig(t, store)
	cfg.PolicyActivationRevision = "stable-policy"
	cfg.AutoMaxAccounts, cfg.AutoMaxTasksPerAccount = 4, 2
	cfg.Rules, cfg.ModelMappings = nil, nil
	for _, model := range intelligenceLimitModels {
		cfg.Rules = append(cfg.Rules, OpenAIIntelligenceDetectionRule{Model: model, Mode: IntelligenceModeObserve})
		cfg.ModelMappings = append(cfg.ModelMappings, OpenAIIntelligenceModelMapping{Model: model, ExpectedModelID: "synthetic-a"})
	}
	var err error
	cfg, err = NormalizeOpenAIIntelligenceDetectionConfig(cfg)
	require.NoError(t, err)
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	repo := &intelligenceLimitSettingsRepo{intelligenceTaskSettingsRepo: &intelligenceTaskSettingsRepo{values: map[string]string{
		SettingKeyOpenAIIntelligenceDetection: string(raw), intelligenceEngineSettingsKey(cfg.engine()): string(raw),
	}}}
	settings := NewSettingService(repo, &config.Config{})
	settings.SetIntelligenceStore(store)
	accounts := &intelligenceMemoryAccounts{rows: map[int64]*Account{}}
	for id := int64(91); id <= 112; id++ {
		a := intelligenceSchedulingAccount(id)
		a.Credentials["model_mapping"] = map[string]any{"gpt-5.4": "gpt-5.4", "gpt-5.6-sol": "gpt-5.6-sol", "gpt-5.6-luna": "gpt-5.6-luna"}
		accounts.set(a)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	f := &intelligenceLimitFixture{cfg: cfg, repo: repo, accounts: accounts, ctx: ctx, cancel: cancel, calls: map[intelligenceLimitRoute]int{}, gates: map[intelligenceLimitRoute]*intelligenceLimitGate{}}
	upstream := &intelligenceConcurrentHTTP{do: func(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		var body struct{ Model string }
		if err = json.Unmarshal(raw, &body); err != nil {
			return nil, err
		}
		key := intelligenceLimitRoute{id, body.Model}
		f.mu.Lock()
		f.calls[key]++
		gate := f.gates[key]
		if gate == nil {
			gate = &intelligenceLimitGate{proceed: make(chan struct{})}
			f.gates[key] = gate
		}
		f.mu.Unlock()
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-gate.proceed:
		}
		if f.failure.Load() {
			return nil, errors.New("synthetic upstream failure")
		}
		return newJSONResponse(http.StatusOK, "data: "+intelligenceTestSample("diagnostic-model", intelligenceRoundText())+"\n\n"), nil
	}}
	f.svc = NewOpenAIIntelligenceService(settings, store, &AccountTestService{httpUpstream: upstream}, accounts)
	f.svc.serviceCtx, f.svc.cancel = ctx, cancel
	f.svc.rateLimits = NewRateLimitService(accounts, nil, nil, nil, nil)
	f.svc.rateLimits.intelligenceService = f.svc
	settings.SetOnUpdateCallback(f.svc.NotifyConfigChanged)
	t.Cleanup(func() {
		cancel(errIntelligenceServiceStopped)
		f.svc.Stop()
		f.wg.Wait()
	})
	return f
}

func (f *intelligenceLimitFixture) target(t *testing.T, account int64, model string, cfg OpenAIIntelligenceDetectionConfig) IntelligenceAccountTarget {
	t.Helper()
	a, err := f.accounts.GetByID(f.ctx, account)
	require.NoError(t, err)
	ctx := context.WithValue(f.ctx, intelligenceSourceKey{}, "background")
	targets, err := resolveIntelligenceAccountTargetsWithError(ctx, f.svc.settings, a, cfg, false, false)
	require.NoError(t, err)
	for _, target := range targets {
		if target.Rule.Model == model && !target.RequireCompact && target.UnsupportedReason == "" {
			return target
		}
	}
	t.Fatalf("missing supported target %d/%s", account, model)
	return IntelligenceAccountTarget{}
}

type intelligenceLimitRun struct {
	cancel context.CancelFunc
	done   chan struct{}
	target IntelligenceAccountTarget
}

func (f *intelligenceLimitFixture) launch(t *testing.T, account int64, model string, cfg OpenAIIntelligenceDetectionConfig) (*intelligenceLimitRun, bool) {
	return f.launchContext(t, f.ctx, account, model, cfg)
}

func (f *intelligenceLimitFixture) launchContext(t *testing.T, base context.Context, account int64, model string, cfg OpenAIIntelligenceDetectionConfig) (*intelligenceLimitRun, bool) {
	t.Helper()
	target := f.target(t, account, model, cfg)
	release, ok := f.svc.acquireAutomaticTarget(target.Target, cfg)
	if !ok {
		return nil, false
	}
	ctx, cancel := context.WithCancel(base)
	run := &intelligenceLimitRun{cancel: cancel, done: make(chan struct{}), target: target}
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		defer close(run.done)
		defer cancel()
		defer release()
		f.svc.probe(ctx, cfg, target, nil)
	}()
	return run, true
}

func (f *intelligenceLimitFixture) counts() map[int64]int {
	f.svc.mu.Lock()
	defer f.svc.mu.Unlock()
	return maps.Clone(f.svc.autoRunning)
}

func (f *intelligenceLimitFixture) waitCalls(t *testing.T, account int64, model string, n int) {
	t.Helper()
	require.Eventually(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.calls[intelligenceLimitRoute{account, model}] >= n
	}, 5*time.Second, time.Millisecond)
}

func (f *intelligenceLimitFixture) finish(account int64, model string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := intelligenceLimitRoute{account, model}
	gate := f.gates[key]
	if gate == nil {
		gate = &intelligenceLimitGate{proceed: make(chan struct{})}
		f.gates[key] = gate
	}
	gate.once.Do(func() { close(gate.proceed) })
}

func waitIntelligenceLimitRun(t *testing.T, run *intelligenceLimitRun) {
	t.Helper()
	select {
	case <-run.done:
	case <-time.After(5 * time.Second):
		t.Fatal("intelligence task did not finish")
	}
}

func TestIntelligenceTaskLimitsConfig(t *testing.T) {
	defaults := DefaultOpenAIIntelligenceDetectionConfig()
	require.Equal(t, 4, defaults.AutoMaxAccounts)
	require.Equal(t, 2, defaults.AutoMaxTasksPerAccount)
	for _, raw := range []string{`{}`, `{"auto_max_accounts":0,"auto_max_tasks_per_account":0}`} {
		var cfg OpenAIIntelligenceDetectionConfig
		require.NoError(t, json.Unmarshal([]byte(raw), &cfg))
		got, err := NormalizeOpenAIIntelligenceDetectionConfig(cfg)
		require.NoError(t, err)
		require.Equal(t, 4, got.AutoMaxAccounts)
		require.Equal(t, 2, got.AutoMaxTasksPerAccount)
	}
	for _, limits := range [][2]int{{1, 1}, {64, 20}, {5, 3}} {
		cfg := defaults
		cfg.AutoMaxAccounts, cfg.AutoMaxTasksPerAccount = limits[0], limits[1]
		got, err := NormalizeOpenAIIntelligenceDetectionConfig(cfg)
		require.NoError(t, err)
		require.Equal(t, limits[0], got.AutoMaxAccounts)
		require.Equal(t, limits[1], got.AutoMaxTasksPerAccount)
	}
	for _, raw := range []string{
		`{"auto_max_accounts":-1}`, `{"auto_max_accounts":65}`, `{"auto_max_accounts":1.5}`, `{"auto_max_accounts":"4"}`,
		`{"auto_max_tasks_per_account":-1}`, `{"auto_max_tasks_per_account":21}`, `{"auto_max_tasks_per_account":1.5}`, `{"auto_max_tasks_per_account":"2"}`,
	} {
		t.Run(raw, func(t *testing.T) {
			var cfg OpenAIIntelligenceDetectionConfig
			err := json.Unmarshal([]byte(raw), &cfg)
			if err == nil {
				_, err = NormalizeOpenAIIntelligenceDetectionConfig(cfg)
			}
			require.Error(t, err)
		})
	}
}

func TestIntelligenceTaskLimitsAccountAndModelLifetime(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	model, second, third := intelligenceLimitModels[0], intelligenceLimitModels[1], intelligenceLimitModels[2]
	runs := map[int64]*intelligenceLimitRun{}
	for id := int64(91); id <= 94; id++ {
		run, ok := f.launch(t, id, model, f.cfg)
		require.True(t, ok)
		f.waitCalls(t, id, model, 1)
		runs[id] = run
	}
	require.Equal(t, map[int64]int{91: 1, 92: 1, 93: 1, 94: 1}, f.counts())
	_, ok := f.launch(t, 95, model, f.cfg)
	require.False(t, ok, "a fifth active account must wait")
	secondRun, ok := f.launch(t, 91, second, f.cfg)
	require.True(t, ok, "an active account can use its second model while all account slots are occupied")
	f.waitCalls(t, 91, second, 1)
	_, ok = f.launch(t, 91, third, f.cfg)
	require.False(t, ok)
	_, ok = f.launch(t, 91, model, f.cfg)
	require.False(t, ok, "the target itself stays mutually exclusive")
	runs[91].cancel()
	waitIntelligenceLimitRun(t, runs[91])
	require.Equal(t, 1, f.counts()[91])
	_, ok = f.launch(t, 95, model, f.cfg)
	require.False(t, ok, "one remaining model retains the account slot")
	secondRun.cancel()
	waitIntelligenceLimitRun(t, secondRun)
	require.NotContains(t, f.counts(), int64(91))
	last, ok := f.launch(t, 95, model, f.cfg)
	require.True(t, ok)
	f.waitCalls(t, 95, model, 1)
	f.finish(95, model)
	waitIntelligenceLimitRun(t, last)
	record, err := f.svc.store.testLMRecord(f.ctx, last.target.Target)
	require.NoError(t, err)
	require.NotNil(t, record)
	for id := int64(92); id <= 94; id++ {
		runs[id].cancel()
		waitIntelligenceLimitRun(t, runs[id])
	}
	require.Empty(t, f.counts())
}

func TestIntelligenceTaskLimitsSamplesStayWithinOneModelTask(t *testing.T) {
	for _, parallel := range []bool{false, true} {
		t.Run(fmt.Sprintf("parallel=%t", parallel), func(t *testing.T) {
			f := newIntelligenceLimitFixture(t)
			cfg := f.cfg.Clone()
			cfg.MatchPassRate, cfg.MismatchPassRate = 100, 100
			cfg.ParallelRequests = parallel
			cfg.AutoMaxAccounts, cfg.AutoMaxTasksPerAccount = 1, 1
			run, ok := f.launch(t, 91, intelligenceLimitModels[0], cfg)
			require.True(t, ok)
			requests := 1
			if parallel {
				requests = intelligenceSamples
			}
			f.waitCalls(t, 91, intelligenceLimitModels[0], requests)
			require.Equal(t, map[int64]int{91: 1}, f.counts())
			_, ok = f.launch(t, 91, intelligenceLimitModels[1], cfg)
			require.False(t, ok)
			f.finish(91, intelligenceLimitModels[0])
			waitIntelligenceLimitRun(t, run)
			f.mu.Lock()
			require.Equal(t, intelligenceSamples, f.calls[intelligenceLimitRoute{91, intelligenceLimitModels[0]}])
			f.mu.Unlock()
			require.Empty(t, f.counts())
		})
	}
}

func TestIntelligenceTaskLimitsManualTasksIndependent(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	var automatic []*intelligenceLimitRun
	for id := int64(91); id <= 94; id++ {
		for _, model := range intelligenceLimitModels[:2] {
			run, ok := f.launch(t, id, model, f.cfg)
			require.True(t, ok)
			f.waitCalls(t, id, model, 1)
			automatic = append(automatic, run)
		}
	}
	full := map[int64]int{91: 2, 92: 2, 93: 2, 94: 2}
	require.Equal(t, full, f.counts())
	var manual []*IntelligenceTaskSnapshot
	for id := int64(101); id <= 110; id++ {
		task, reason := f.svc.StartManualTask(f.ctx, id, intelligenceLimitModels[0])
		require.Empty(t, reason)
		require.NotNil(t, task)
		f.waitCalls(t, id, intelligenceLimitModels[0], 1)
		manual = append(manual, task)
	}
	duplicate, reason := f.svc.StartManualTask(f.ctx, 101, intelligenceLimitModels[0])
	require.Empty(t, reason)
	require.Equal(t, manual[0].TaskID, duplicate.TaskID)
	legacyDone := make(chan error, 3)
	for id := int64(101); id <= 103; id++ {
		go func(id int64) { legacyDone <- f.svc.ManualTest(f.ctx, id, intelligenceLimitModels[1], nil) }(id)
		f.waitCalls(t, id, intelligenceLimitModels[1], 1)
	}
	require.Equal(t, full, f.counts(), "thirteen held manual targets leave all automatic counters unchanged")
	_, busy := f.svc.acquireTargetWithReason(automatic[0].target.Target)
	require.Equal(t, "busy", busy)
	for id := int64(101); id <= 110; id++ {
		for _, model := range intelligenceLimitModels[:2] {
			f.finish(id, model)
		}
	}
	for i := 0; i < 3; i++ {
		select {
		case err := <-legacyDone:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("legacy manual task did not finish")
		}
	}
	f.svc.taskWG.Wait()
	for _, task := range manual {
		terminal := waitIntelligenceTask(t, f.svc, task.AccountID, task.TaskID, "completed")
		require.True(t, terminal.Saved)
	}
	require.Equal(t, full, f.counts())
	for _, run := range automatic {
		run.cancel()
		waitIntelligenceLimitRun(t, run)
	}
	require.Empty(t, f.counts())
}

func (f *intelligenceLimitFixture) writeConfig(t *testing.T, cfg OpenAIIntelligenceDetectionConfig) {
	t.Helper()
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, f.repo.SetMultiple(f.ctx, map[string]string{SettingKeyOpenAIIntelligenceDetection: string(raw), intelligenceEngineSettingsKey(cfg.engine()): string(raw)}))
}

func TestIntelligenceTaskLimitsIntervalAndConditionShareAccounts(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	cfg := f.cfg.Clone()
	cfg.Rules = cfg.Rules[:1]
	f.writeConfig(t, cfg)
	for id := int64(91); id <= 93; id++ {
		_, ok := f.launch(t, id, intelligenceLimitModels[0], cfg)
		require.True(t, ok)
		f.waitCalls(t, id, intelligenceLimitModels[0], 1)
	}
	roundDone := make(chan struct{})
	f.wg.Add(1)
	go func() { defer f.wg.Done(); defer close(roundDone); f.svc.runRound(f.ctx) }()
	require.Eventually(t, func() bool { return len(f.counts()) == 4 }, 5*time.Second, time.Millisecond)
	cfg = f.cfg.Clone()
	cfg.TriggerMode = IntelligenceTriggerCondition
	cfg.ConditionRules = []IntelligenceConditionRule{{TempUnschedulableRule: TempUnschedulableRule{ErrorCode: 429, Scope: TempUnschedScopeModel, DurationMinutes: 10}, WindowMinutes: 5, Threshold: 1, OnTrigger: IntelligenceConditionContinue}}
	f.writeConfig(t, cfg)
	limiter := f.svc.rateLimits
	trigger := func(id int64, model string) {
		a, err := f.accounts.GetByID(f.ctx, id)
		require.NoError(t, err)
		limiter.observeIntelligenceCondition(WithIntelligenceConditionRequestModel(f.ctx, model), a, 429, nil, model)
	}
	trigger(91, intelligenceLimitModels[1])
	f.waitCalls(t, 91, intelligenceLimitModels[1], 1)
	require.Equal(t, 2, f.counts()[91])
	before := f.counts()
	inactive := int64(112)
	if before[inactive] > 0 {
		inactive--
	}
	for _, pair := range []intelligenceLimitRoute{{91, intelligenceLimitModels[2]}, {inactive, intelligenceLimitModels[0]}} {
		run := &intelligenceConditionRun{Rule: cfg.ConditionRules[0], RequestModel: pair.model, UpstreamModel: pair.model}
		f.svc.runCondition(f.ctx, pair.account, cfg, run)
		require.Empty(t, run.TaskID, "the shared interval/condition allowance is full")
		trigger(pair.account, pair.model)
		trigger(pair.account, pair.model) // The existing condition window suppresses another attempt.
	}
	require.Equal(t, before, f.counts())
	f.cancel(errIntelligenceCancelled)
	f.svc.taskWG.Wait()
	f.wg.Wait()
	select {
	case <-roundDone:
	default:
		t.Fatal("interval round has not joined its workers")
	}
	require.Empty(t, f.counts())
}

func TestIntelligenceTaskLimitsAliasRouteFailureReleasesSlot(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	a, err := f.accounts.GetByID(f.ctx, 91)
	require.NoError(t, err)
	a.Credentials = cloneMap(a.Credentials)
	a.Credentials["model_mapping"] = map[string]any{intelligenceLimitModels[0]: intelligenceLimitModels[0], intelligenceLimitModels[1]: intelligenceLimitModels[0], intelligenceLimitModels[2]: intelligenceLimitModels[2]}
	f.accounts.set(a)
	first, ok := f.launch(t, 91, intelligenceLimitModels[0], f.cfg)
	require.True(t, ok)
	f.waitCalls(t, 91, intelligenceLimitModels[0], 1)
	alias, ok := f.launch(t, 91, intelligenceLimitModels[1], f.cfg)
	require.True(t, ok, "aliases retain distinct local target identities")
	waitIntelligenceLimitRun(t, alias)
	require.Equal(t, map[int64]int{91: 1}, f.counts())
	next, ok := f.launch(t, 91, intelligenceLimitModels[2], f.cfg)
	require.True(t, ok, "the failed Redis route admission returns its model slot")
	f.waitCalls(t, 91, intelligenceLimitModels[2], 1)
	first.cancel()
	next.cancel()
	waitIntelligenceLimitRun(t, first)
	waitIntelligenceLimitRun(t, next)
	require.Empty(t, f.counts())
}

func TestIntelligenceTaskLimitsConditionEarlyExitsRelease(t *testing.T) {
	for _, failure := range []string{"route-lease", "account-lease", "config-invalidated", "health-precheck"} {
		t.Run(failure, func(t *testing.T) {
			f := newIntelligenceLimitFixture(t)
			cfg := f.cfg.Clone()
			cfg.TriggerMode = IntelligenceTriggerCondition
			cfg.ConditionRules = []IntelligenceConditionRule{{TempUnschedulableRule: TempUnschedulableRule{ErrorCode: 429, Scope: TempUnschedScopeAccount, DurationMinutes: 10}, WindowMinutes: 5, Threshold: 1, OnTrigger: IntelligenceConditionContinue}}
			f.writeConfig(t, cfg)
			target := f.target(t, 91, intelligenceLimitModels[0], cfg)
			switch failure {
			case "route-lease":
				require.NoError(t, f.svc.store.client.Set(f.ctx, intelligenceRouteLeaseKey(target.Target), "other-owner", time.Minute).Err())
			case "account-lease":
				require.NoError(t, f.svc.store.client.Set(f.ctx, fmt.Sprintf("%scondition:account-lease:91", intelligenceLMPrefix), "other-owner", time.Minute).Err())
			case "config-invalidated":
				current := cfg.Clone()
				current.Enabled = false
				f.writeConfig(t, current)
			case "health-precheck":
				a, err := f.accounts.GetByID(f.ctx, 91)
				require.NoError(t, err)
				a.Status = StatusError
				f.accounts.set(a)
			}
			run := &intelligenceConditionRun{Rule: cfg.ConditionRules[0], RequestModel: intelligenceLimitModels[0], UpstreamModel: intelligenceLimitModels[0]}
			f.svc.runCondition(f.ctx, 91, cfg, run)
			require.NotEmpty(t, run.TaskID, "the exit occurs after automatic admission")
			require.Empty(t, f.counts())
			f.svc.mu.Lock()
			require.Empty(t, f.svc.running)
			f.svc.mu.Unlock()
			f.mu.Lock()
			require.Empty(t, f.calls)
			f.mu.Unlock()
		})
	}
}

func TestIntelligenceTaskLimitsCompletionAndStop(t *testing.T) {
	for _, outcome := range []string{"success", "upstream-failure", "cancel", "timeout", "stop"} {
		t.Run(outcome, func(t *testing.T) {
			f := newIntelligenceLimitFixture(t)
			base := f.ctx
			if outcome == "timeout" {
				var cancel context.CancelFunc
				base, cancel = context.WithTimeout(base, 200*time.Millisecond)
				defer cancel()
			}
			run, ok := f.launchContext(t, base, 91, intelligenceLimitModels[0], f.cfg)
			require.True(t, ok)
			f.waitCalls(t, 91, intelligenceLimitModels[0], 1)
			switch outcome {
			case "success":
				f.finish(91, intelligenceLimitModels[0])
			case "upstream-failure":
				f.failure.Store(true)
				f.finish(91, intelligenceLimitModels[0])
			case "cancel":
				run.cancel()
			case "stop":
				manual, reason := f.svc.StartManualTask(f.ctx, 101, intelligenceLimitModels[0])
				require.Empty(t, reason)
				f.waitCalls(t, 101, intelligenceLimitModels[0], 1)
				f.svc.Stop()
				terminal, err := f.svc.IntelligenceTask(context.Background(), 101, manual.TaskID)
				require.NoError(t, err)
				require.Equal(t, "service_stopped", terminal.Reason)
				_, reason = f.svc.StartManualTask(context.Background(), 102, intelligenceLimitModels[0])
				require.Equal(t, "service_unavailable", reason)
				_, admitted := f.svc.acquireAutomaticTarget(run.target.Target, f.cfg)
				require.False(t, admitted)
				_, reason = f.svc.acquireTargetWithReason(run.target.Target)
				require.Equal(t, "service_unavailable", reason)
			}
			waitIntelligenceLimitRun(t, run)
			require.Empty(t, f.counts())
			f.svc.mu.Lock()
			require.Empty(t, f.svc.running)
			f.svc.mu.Unlock()
		})
	}
}

func TestIntelligenceTaskLimitsSnapshotAdmissionAndIdempotentRelease(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	old := f.cfg.Clone()
	old.AutoMaxAccounts, old.AutoMaxTasksPerAccount = 1, 1
	fresh := old.Clone()
	fresh.AutoMaxAccounts, fresh.AutoMaxTasksPerAccount = 2, 2
	f.writeConfig(t, fresh)
	before := f.repo.reads.Load()
	first := IntelligenceTarget{AccountID: 91, RequestModel: "first", Model: "route"}
	release, ok := f.svc.acquireAutomaticTarget(first, old)
	require.True(t, ok)
	other := first
	other.AccountID = 92
	_, ok = f.svc.acquireAutomaticTarget(other, old)
	require.False(t, ok, "a saved setting does not replace an existing caller's snapshot")
	releaseOther, ok := f.svc.acquireAutomaticTarget(other, fresh)
	require.True(t, ok)
	second := first
	second.RequestModel = "second"
	releaseSecond, ok := f.svc.acquireAutomaticTarget(second, fresh)
	require.True(t, ok)
	require.Equal(t, before, f.repo.reads.Load(), "all admissions consume their cfg argument without reading settings")
	var releases sync.WaitGroup
	for i := 0; i < 32; i++ {
		releases.Add(1)
		go func() { defer releases.Done(); release() }()
	}
	releases.Wait()
	require.Equal(t, map[int64]int{91: 1, 92: 1}, f.counts())
	replacement, ok := f.svc.acquireAutomaticTarget(first, fresh)
	require.True(t, ok)
	release() // The old closure must not clear a replacement of the same target.
	require.Equal(t, 2, f.counts()[91])
	_, ok = f.svc.acquireTarget(first)
	require.False(t, ok)
	releaseSecond()
	replacement()
	releaseOther()
	require.Empty(t, f.counts())
}

func TestIntelligenceTaskLimitsChangedConfigKeepsInFlightResults(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	var runs []*intelligenceLimitRun
	for _, pair := range []intelligenceLimitRoute{{91, intelligenceLimitModels[0]}, {91, intelligenceLimitModels[1]}, {92, intelligenceLimitModels[0]}} {
		run, ok := f.launch(t, pair.account, pair.model, f.cfg)
		require.True(t, ok)
		f.waitCalls(t, pair.account, pair.model, 1)
		runs = append(runs, run)
	}
	fingerprint := intelligenceRulesFingerprint(f.cfg)
	digest := f.cfg.RuleDigest(f.cfg.Rules[0])
	save := func(accounts, tasks int) OpenAIIntelligenceDetectionConfig {
		settings, err := f.svc.settings.GetAllSettings(f.ctx)
		require.NoError(t, err)
		settings.OpenAIIntelligenceDetection.AutoMaxAccounts = accounts
		settings.OpenAIIntelligenceDetection.AutoMaxTasksPerAccount = tasks
		require.NoError(t, f.svc.settings.UpdateSettings(f.ctx, settings))
		cfg, err := f.svc.settings.GetOpenAIIntelligenceDetectionConfig(f.ctx)
		require.NoError(t, err)
		require.Equal(t, fingerprint, intelligenceRulesFingerprint(cfg))
		require.Equal(t, digest, cfg.RuleDigest(cfg.Rules[0]))
		require.Equal(t, f.cfg.Revision, cfg.Revision)
		require.Equal(t, f.cfg.PolicyActivationRevision, cfg.PolicyActivationRevision)
		return cfg
	}
	low := save(1, 1)
	require.Equal(t, map[int64]int{91: 2, 92: 1}, f.counts())
	for _, pair := range []intelligenceLimitRoute{{93, intelligenceLimitModels[0]}, {91, intelligenceLimitModels[2]}, {92, intelligenceLimitModels[1]}} {
		_, ok := f.launch(t, pair.account, pair.model, low)
		require.False(t, ok)
	}
	accountLow := save(1, 2)
	extra, ok := f.launch(t, 92, intelligenceLimitModels[1], accountLow)
	require.True(t, ok, "existing accounts retain their model allowance even above the lowered account cap")
	f.waitCalls(t, 92, intelligenceLimitModels[1], 1)
	runs = append(runs, extra)
	high := save(3, 3)
	extra, ok = f.launch(t, 93, intelligenceLimitModels[0], high)
	require.True(t, ok)
	f.waitCalls(t, 93, intelligenceLimitModels[0], 1)
	runs = append(runs, extra)
	_, ok = f.launch(t, 94, intelligenceLimitModels[0], high)
	require.False(t, ok)
	for _, run := range runs {
		f.finish(run.target.Target.AccountID, run.target.Target.Model)
	}
	for _, run := range runs {
		waitIntelligenceLimitRun(t, run)
		record, err := f.svc.store.testLMRecord(f.ctx, run.target.Target)
		require.NoError(t, err)
		require.NotNil(t, record, "a concurrency-only save leaves the accepted result valid")
		require.Equal(t, "completed", record.History[0].Execution.Status)
	}
	require.Empty(t, f.counts())
}

func TestIntelligenceTaskLimitsConcurrentContention(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	var targets []IntelligenceAccountTarget
	for id := int64(91); id <= 102; id++ {
		for _, model := range intelligenceLimitModels {
			targets = append(targets, f.target(t, id, model, f.cfg))
		}
	}
	start := make(chan struct{})
	var contenders sync.WaitGroup
	var admittedMu sync.Mutex
	var admitted []IntelligenceAccountTarget
	for _, target := range targets {
		contenders.Add(1)
		go func(target IntelligenceAccountTarget) {
			defer contenders.Done()
			<-start
			release, ok := f.svc.acquireAutomaticTarget(target.Target, f.cfg)
			if !ok {
				return
			}
			admittedMu.Lock()
			admitted = append(admitted, target)
			admittedMu.Unlock()
			f.wg.Add(1)
			go func() {
				defer f.wg.Done()
				defer release()
				f.svc.probe(f.ctx, f.cfg, target, nil)
			}()
		}(target)
	}
	close(start)
	contenders.Wait()
	counts := f.counts()
	require.Len(t, counts, 4)
	for _, n := range counts {
		require.Equal(t, 2, n)
	}
	require.Len(t, admitted, 8)
	for _, target := range admitted {
		f.waitCalls(t, target.Target.AccountID, target.Target.Model, 1)
	}
	f.cancel(errIntelligenceCancelled)
	f.wg.Wait()
	require.Empty(t, f.counts())
}

// Ensure errors returned before sampling release the same automatic admission.
func TestIntelligenceTaskLimitsRouteStorageFailure(t *testing.T) {
	f := newIntelligenceLimitFixture(t)
	f.svc.store.client = &intelligenceRuntimeClient{UniversalClient: f.svc.store.client, leaseError: true}
	run, ok := f.launch(t, 91, intelligenceLimitModels[0], f.cfg)
	require.True(t, ok)
	waitIntelligenceLimitRun(t, run)
	require.Empty(t, f.counts())
	f.mu.Lock()
	require.Empty(t, f.calls)
	f.mu.Unlock()
}
