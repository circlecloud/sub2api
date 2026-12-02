package service

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// OpenAIIntelligenceService owns an independent, bounded probing lifecycle.
type OpenAIIntelligenceService struct {
	settings     *SettingService
	store        *IntelligenceStore
	tests        *AccountTestService
	accounts     AccountRepository
	rateLimits   *RateLimitService
	roundRunning bool
	lmAutoNext   time.Time
	running      map[intelligenceRunKey]bool
	autoRunning  map[int64]int
	mu           sync.Mutex
	cancel       context.CancelCauseFunc
	wake         chan struct{}
	done         chan struct{}
	serviceCtx   context.Context
	stopped      bool
	taskWG       sync.WaitGroup
	taskCancels  map[string]context.CancelCauseFunc
	observers    map[string]int
}

func NewOpenAIIntelligenceService(settings *SettingService, store *IntelligenceStore, tests *AccountTestService, accounts AccountRepository) *OpenAIIntelligenceService {
	if store != nil {
		store.accounts = accounts
	}
	svc := &OpenAIIntelligenceService{settings: settings, store: store, tests: tests, accounts: accounts, wake: make(chan struct{}, 1)}
	if tests != nil && tests.rateLimitService != nil {
		svc.rateLimits = tests.rateLimitService
		tests.rateLimitService.intelligenceService = svc
	}
	return svc
}
func (s *OpenAIIntelligenceService) Start() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done != nil || s.stopped {
		return
	}
	if s.serviceCtx == nil {
		s.serviceCtx, s.cancel = context.WithCancelCause(context.Background())
	}
	s.done = make(chan struct{})
	go s.run(s.serviceCtx, s.done)
}
func (s *OpenAIIntelligenceService) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.stopped = true
	cancel, done := s.cancel, s.done
	if cancel != nil {
		cancel(errIntelligenceServiceStopped)
	}
	s.mu.Unlock()
	if done != nil {
		<-done
	}
	s.taskWG.Wait()
}
func (s *OpenAIIntelligenceService) NotifyConfigChanged() {
	if s == nil {
		return
	}
	// Accepted tasks retain their snapshots; notifications only wake scheduling.
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *OpenAIIntelligenceService) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		s.runRound(ctx)
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-ticker.C:
		}
	}
}
func loadIntelligenceAccount(ctx context.Context, repo AccountRepository, id int64) (*Account, error) {
	account, err := repo.GetByID(ctx, id)
	if err != nil || account == nil {
		return account, err
	}
	if account.IsBasispointsExcelShadow() {
		parent, err := repo.GetByID(ctx, *account.ParentAccountID)
		if err != nil {
			return nil, err
		}
		return ComposeExcelShadowRuntimeAccount(account, parent)
	}
	return account, nil
}

// Explicit manual probes ignore only the scheduling switch, retaining all health gates.
func intelligenceAccountAvailable(ctx context.Context, account *Account) bool {
	if account != nil && ctx.Value(intelligenceSourceKey{}) == "manual" {
		manualAccount := *account
		manualAccount.Schedulable = true
		return manualAccount.IsSchedulable()
	}
	return account.IsSchedulable()
}

func (s *OpenAIIntelligenceService) runRound(ctx context.Context) {
	ctx = context.WithValue(ctx, intelligenceSourceKey{}, "background")
	if s.settings == nil || s.store == nil || s.store.client == nil || s.tests == nil || s.accounts == nil {
		return
	}
	cfg, err := s.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	if err != nil || !cfg.Enabled {
		return
	}
	s.mu.Lock()
	if s.roundRunning {
		s.mu.Unlock()
		return
	}
	s.roundRunning = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.roundRunning = false; s.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(ctx, intelligenceRoundTimeout+30*time.Second)
	defer cancel()
	detector, err := IntelligenceDetectorByID(cfg.engine())
	if err != nil || detector.PrepareRound(ctx, s, cfg) != nil {
		return
	}
	if cfg.TriggerMode == IntelligenceTriggerCondition {
		return
	}
	accounts, err := s.accounts.ListActive(ctx)
	if err != nil {
		return
	}
	accounts, _ = projectSIWCModels(ctx, s.accounts, s.settings, accounts)
	parentIDs := []int64{}
	seen := map[int64]bool{}
	for i := range accounts {
		a := &accounts[i]
		if a.IsBasispointsExcelShadow() {
			id := *a.ParentAccountID
			if id > 0 && !seen[id] {
				seen[id] = true
				parentIDs = append(parentIDs, id)
			}
		}
	}
	parents := map[int64]*Account{}
	if len(parentIDs) > 0 {
		rows, e := s.accounts.GetByIDs(ctx, parentIDs)
		if e != nil {
			return
		}
		for _, p := range rows {
			if p != nil {
				parents[p.ID] = p
			}
		}
	}
	targets := []IntelligenceAccountTarget{}
	for i := range accounts {
		a := &accounts[i]
		if !a.IsSchedulable() {
			continue
		}
		if a.IsBasispointsExcelShadow() {
			p := parents[*a.ParentAccountID]
			if !intelligenceExcelParentAvailable(ctx, s.tests.openaiGatewayService, p) {
				continue
			}
		}
		resolved, err := detector.ResolveTargets(ctx, s.settings, a, cfg, false, false)
		if err != nil {
			continue
		}
		for _, target := range resolved {
			if target.linked != nil && target.Rule.Model != target.linked.Source {
				continue
			}
			if !target.Account.IsSchedulable() {
				continue
			}
			// Consult independent account/model cooldowns, never our Redis verdict.
			if s.tests.intelligenceAccountRuntimeBlocked(ctx, target.Account, target.Rule.Model, target.RequireCompact) {
				continue
			}
			if target.Conflict {
				slog.Warn("intelligence probe configuration conflict", "account_id", a.ID, "model", target.Target.Model)
				continue
			}
			if target.UnsupportedReason != "" {
				continue
			}
			targets = append(targets, target)
		}
	}
	keys := make([]IntelligenceTarget, len(targets))
	for i, t := range targets {
		keys[i] = t.Target
	}
	previous, err := detector.PreviousMany(ctx, s.store, keys)
	if err != nil {
		return
	}
	var workers sync.WaitGroup
	for i, target := range targets {
		if ctx.Err() != nil {
			break
		}

		if target.linked != nil {
			period, err := s.store.intelligenceLinkedPeriod(ctx, target.Target.AccountID, target.linked.ID)
			if err != nil || period != nil {
				continue
			}
		}
		if target.linked == nil && cfg.TriggerMode != IntelligenceTriggerCondition && previous[i] != nil && time.Since(previous[i].LastAttemptAt) < time.Duration(cfg.IntervalMinutes)*time.Minute {
			continue
		}
		release, ok := s.acquireAutomaticTarget(target.Target, cfg)
		if !ok {
			continue
		}
		workers.Add(1)
		go func(target IntelligenceAccountTarget, previous *IntelligenceModel, release func()) {
			defer workers.Done()
			defer release()
			s.probe(ctx, cfg, target, previous)
		}(target, previous[i], release)
	}
	workers.Wait()
}
func (s *OpenAIIntelligenceService) probe(ctx context.Context, cfg OpenAIIntelligenceDetectionConfig, target IntelligenceAccountTarget, previous *IntelligenceModel) {
	task := newIntelligenceTask(target.Target.AccountID, target.Rule.Model, "background")
	task.setTarget(target)
	ctx = context.WithValue(ctx, intelligenceSourceKey{}, "background")
	ctx = context.WithValue(ctx, intelligenceTaskKey{}, task)
	ctx, timeout := context.WithTimeout(ctx, IntelligenceManualTimeout)
	defer timeout()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	ctx, release, ok := s.acquireIntelligenceRoute(ctx, target.Target)
	if !ok {
		return
	}
	defer release()
	// Re-read after cross-instance admission; the pre-selection snapshot may be stale.
	previous, err := intelligenceDetector(cfg.engine()).Previous(ctx, s.store, target.Target)
	if err != nil || (target.linked == nil && cfg.TriggerMode != IntelligenceTriggerCondition && previous != nil && time.Since(previous.LastAttemptAt) < time.Duration(cfg.IntervalMinutes)*time.Minute) {
		return
	}
	if intelligenceCredentialAdmissionReason(target) != "" {
		return
	}
	if _, admitted, err := s.admitIntelligenceLinkedPeriod(ctx, cfg, target, target.Rule.Model); err != nil || !admitted {
		return
	}
	stop := task.activate(ctx, s, cancel)
	defer stop()
	result, saved, reason := s.executeIntelligence(ctx, target, previous, task.emit)
	_ = task.emit("result", IntelligenceManualResult{result, saved, reason})
	task.complete(context.Cause(ctx))
}
