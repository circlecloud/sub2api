package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	intelligenceTaskMaxBytes    = 2 * 1024 * 1024
	intelligenceTaskSampleBytes = 256 * 1024
	intelligenceTaskRunningTTL  = 15 * time.Minute
	intelligenceTaskTerminalTTL = 5 * time.Minute
	intelligenceTaskDiscardTTL  = time.Minute
)

type intelligenceSourceKey struct{}
type intelligenceTaskKey struct{}

type intelligenceRunError string

func (e intelligenceRunError) Error() string { return string(e) }

const (
	errIntelligenceServiceStopped intelligenceRunError = "service_stopped"
	errIntelligenceCancelled      intelligenceRunError = "cancelled"
)

func intelligenceErrorReason(err error) string {
	var reason intelligenceRunError
	switch {
	case errors.As(err, &reason):
		return string(reason)
	case errors.Is(err, errIntelligenceRouteLeaseLost):
		return "lease_lost"
	case errors.Is(err, errIntelligenceRouteLeaseCheck):
		return "lease_check_failed"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		// A bare cancellation does not prove that a user requested the stop.
		return "unknown"
	}
}

func intelligenceContextReason(ctx context.Context) string {
	return intelligenceErrorReason(context.Cause(ctx))
}

// IntelligenceTaskSnapshot is a full replacement document, never a delta log.
// Only public target identity is included; route ownership stays server-side.
type IntelligenceTaskSnapshot struct {
	LinkedGroupID       string                    `json:"linked_group_id,omitempty"`
	TriggerRequestModel string                    `json:"trigger_request_model,omitempty"`
	LinkedRequestModel  string                    `json:"linked_request_model,omitempty"`
	NextAllowedAt       *time.Time                `json:"next_allowed_at,omitempty"`
	Reused              bool                      `json:"reused,omitempty"`
	SnapshotExpired     bool                      `json:"snapshot_expired,omitempty"`
	Engine              string                    `json:"engine"`
	MappingWarning      string                    `json:"mapping_warning,omitempty"`
	TaskID              string                    `json:"task_id"`
	Version             uint64                    `json:"version"`
	Source              string                    `json:"source"`
	AccountID           int64                     `json:"account_id"`
	RequestModel        string                    `json:"request_model"`
	UpstreamModel       string                    `json:"upstream_model"`
	ExpectedModelID     string                    `json:"expected_model_id"`
	Mode                string                    `json:"mode"`
	Total               int                       `json:"total"`
	Status              string                    `json:"status"`
	Samples             []IntelligenceTaskSample  `json:"samples"`
	Result              *IntelligenceManualResult `json:"result,omitempty"`
	Saved               bool                      `json:"saved"`
	Discarded           bool                      `json:"discarded,omitempty"`
	Reason              string                    `json:"reason"`
	Truncated           bool                      `json:"truncated"`
	StartedAt           time.Time                 `json:"started_at"`
	UpdatedAt           time.Time                 `json:"updated_at"`
}

func (s *IntelligenceTaskSnapshot) UnmarshalJSON(raw []byte) error {
	type plain IntelligenceTaskSnapshot
	var snapshot plain
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return err
	}
	if snapshot.Engine != IntelligenceEngineLMDetector {
		return errors.New("unsupported intelligence task engine")
	}
	*s = IntelligenceTaskSnapshot(snapshot)
	return nil
}

type IntelligenceTaskSample struct {
	IntelligenceSample
	Truncated bool `json:"truncated,omitempty"`
}

type intelligenceTask struct {
	mu                 sync.Mutex
	publishMu          sync.Mutex
	publishedVersion   uint64
	discardPublished   bool
	nativeResultStatus string
	nativeResultReason string
	snapshot           IntelligenceTaskSnapshot
	target             IntelligenceTarget
	reused             *IntelligenceTaskSnapshot
	active             bool
	ready              chan struct{}
	readyOnce          sync.Once
	finished           chan struct{}
}

func newIntelligenceTask(accountID int64, model, source string) *intelligenceTask {
	now := time.Now()
	return &intelligenceTask{snapshot: IntelligenceTaskSnapshot{Engine: IntelligenceEngineLMDetector, TaskID: uuid.NewString(), Version: 1, Source: source, AccountID: accountID, RequestModel: model, ExpectedModelID: model, Total: intelligenceSamples, Status: "running", Samples: []IntelligenceTaskSample{}, StartedAt: now, UpdatedAt: now}, ready: make(chan struct{}), finished: make(chan struct{})}
}
func intelligenceTaskKeyName(id string) string {
	return intelligenceTaskStorageKey(IntelligenceEngineLMDetector, id)
}
func intelligenceTaskCancelKey(id string) string { return intelligenceTaskKeyName(id) + ":cancel" }
func (t *intelligenceTask) setTarget(target IntelligenceAccountTarget) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.target = target.Target
	t.snapshot.Engine = target.Target.Engine
	if t.snapshot.Engine == "" {
		t.snapshot.Engine = IntelligenceEngineLMDetector
	}
	t.snapshot.RequestModel = target.Rule.Model
	t.snapshot.LinkedGroupID = target.Target.LinkedGroupID
	t.snapshot.UpstreamModel = target.Target.Model
	t.snapshot.ExpectedModelID = target.Rule.ExpectedModelID
	t.snapshot.MappingWarning = target.Rule.mappingWarning
	t.snapshot.Mode = target.Rule.EffectiveMode()
}
func taskText(s string, limit int) (string, bool) {
	if len(s) <= limit {
		return s, false
	}
	s = s[:max(0, limit)]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return strings.Clone(s), true
}

func taskManualResultForDisplay(value IntelligenceManualResult) IntelligenceManualResult {
	value.Reason, _ = taskText(value.Reason, 512)
	if value.Result.LMDetector != nil {
		native := *value.Result.LMDetector
		native.Execution.Reason, _ = taskText(native.Execution.Reason, 512)
		native.Samples = append([]LMDetectorSample(nil), native.Samples...)
		for i := range native.Samples {
			native.Samples[i].Reason, _ = taskText(native.Samples[i].Reason, 512)
		}
		value.Result.LMDetector = &native
	}
	return value
}

func taskLimitSnapshotReasons(snapshot *IntelligenceTaskSnapshot) {
	snapshot.Reason, _ = taskText(snapshot.Reason, 512)
	for i := range snapshot.Samples {
		snapshot.Samples[i].Reason, _ = taskText(snapshot.Samples[i].Reason, 512)
	}
	if snapshot.Result != nil {
		value := taskManualResultForDisplay(*snapshot.Result)
		snapshot.Result = &value
	}
}

func (t *intelligenceTask) discardLocked(reason string) {
	t.snapshot.Discarded = true
	t.snapshot.Status = "completed"
	t.snapshot.Saved = false
	t.snapshot.Reason, _ = taskText(reason, 512)
	t.snapshot.Result = nil
	t.snapshot.Samples = []IntelligenceTaskSample{}
	t.snapshot.Truncated = false
	t.snapshot.NextAllowedAt = nil
	t.nativeResultStatus, t.nativeResultReason = "completed", ""
	t.snapshot.Version++
	t.snapshot.UpdatedAt = time.Now()
}

// emit copies all incoming values while the probe still owns them. It does no IO.
func (t *intelligenceTask) emit(event string, data any) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.snapshot.Discarded {
		return nil
	}
	switch event {
	case "start":
		// Admission readiness is signalled after the initial cache write attempt.
	case "progress", "sample":
		var sample IntelligenceSample
		switch value := data.(type) {
		case IntelligenceProgress:
			if value.Index < 1 || value.Index > value.Total || value.Total < intelligenceSamples || value.Total > intelligenceMaxAttempts {
				return nil
			}
			if value.Total > t.snapshot.Total {
				t.snapshot.Total = value.Total
			}
			sample = IntelligenceSample{Index: value.Index, Prompt: value.Prompt, Answer: value.Delta, Status: "running", ExpectedCount: value.ExpectedCount, ReceivedCount: value.ReceivedCount}
			if value.Status != "" {
				sample.Status = value.Status
			}
		case *IntelligenceProgress:
			if value.Index < 1 || value.Index > value.Total || value.Total < intelligenceSamples || value.Total > intelligenceMaxAttempts {
				return nil
			}
			if value.Total > t.snapshot.Total {
				t.snapshot.Total = value.Total
			}
			sample = IntelligenceSample{Index: value.Index, Prompt: value.Prompt, Answer: value.Delta, Status: "running", ExpectedCount: value.ExpectedCount, ReceivedCount: value.ReceivedCount}
			if value.Status != "" {
				sample.Status = value.Status
			}
		case IntelligenceSample:
			sample = value
		case *IntelligenceSample:
			sample = *value
		default:
			return nil
		}
		if sample.Index < 1 || sample.Index > intelligenceMaxAttempts {
			return nil
		}
		for len(t.snapshot.Samples) < sample.Index {
			t.snapshot.Samples = append(t.snapshot.Samples, IntelligenceTaskSample{IntelligenceSample: IntelligenceSample{Index: len(t.snapshot.Samples) + 1}})
		}
		old := t.snapshot.Samples[sample.Index-1]
		if event == "progress" && (t.snapshot.Source != "manual" || sample.Answer != "" || sample.ReceivedCount > 0) {
			sample.Answer = old.Answer + sample.Answer
		}
		prompt, pcut := taskText(sample.Prompt, 16*1024)
		answer, acut := taskText(sample.Answer, intelligenceTaskSampleBytes-len(prompt))
		sample.Prompt, sample.Answer = prompt, answer
		sample.Reason, _ = taskText(sample.Reason, 512)
		cut := old.Truncated || pcut || acut
		t.snapshot.Samples[sample.Index-1] = IntelligenceTaskSample{IntelligenceSample: sample, Truncated: cut}
		t.snapshot.Truncated = t.snapshot.Truncated || cut
	case "result":
		var display IntelligenceManualResult
		if value, ok := data.(IntelligenceManualResult); ok {
			display = taskManualResultForDisplay(value)
			t.snapshot.Saved = display.Saved
			t.snapshot.Reason = display.Reason
			if native := display.Result.LMDetector; native != nil {
				if native.Execution.Status == "discarded" {
					t.discardLocked(display.Reason)
					return nil
				}
				t.snapshot.Result = nil
				t.nativeResultStatus, t.nativeResultReason = "", ""
				switch native.Execution.Status {
				case "completed", "failed", "cancelled":
					t.nativeResultStatus = display.Result.terminalStatus(display.Reason)
					if native.Execution.Status != "completed" {
						t.nativeResultReason = native.Execution.Reason
					}
				}
			}
		}
		// JSON round-trip detaches diagnostic slices and optional cost pointers.
		var displayData any = data
		if _, ok := data.(IntelligenceManualResult); ok {
			displayData = display
		}
		raw, err := json.Marshal(displayData)
		if len(raw) >= 128*1024 {
			t.snapshot.Truncated = true
			if value, ok := displayData.(IntelligenceManualResult); ok {
				if value.Result.LMDetector != nil {
					native := *value.Result.LMDetector
					native.Samples = nil
					native.Execution.Reason, _ = taskText(native.Execution.Reason, 512)
					value.Result.LMDetector = &native
					raw, err = json.Marshal(value)
					if err == nil && len(raw) >= 128*1024 {
						native.Analysis.Candidates = nil
						value.Result.LMDetector = &native
					}
				}
				displayData = value
				raw, err = json.Marshal(displayData)
			}
		}
		if err == nil && len(raw) < 128*1024 {
			var value IntelligenceManualResult
			if json.Unmarshal(raw, &value) == nil {
				value = taskManualResultForDisplay(value)
				t.snapshot.Result = &value
				t.snapshot.Saved = value.Saved
				t.snapshot.Reason, _ = taskText(value.Reason, 512)
			}
		}
	case "done":
		raw, _ := json.Marshal(data)
		var result struct {
			Saved     bool   `json:"saved"`
			Reason    string `json:"reason"`
			Discarded bool   `json:"discarded"`
		}
		_ = json.Unmarshal(raw, &result)
		if result.Discarded {
			t.discardLocked(result.Reason)
			return nil
		}
		result.Reason, _ = taskText(result.Reason, 512)
		t.snapshot.Saved, t.snapshot.Reason = result.Saved, result.Reason
	}
	t.snapshot.Version++
	t.snapshot.UpdatedAt = time.Now()
	return nil
}
func (t *intelligenceTask) copy() *IntelligenceTaskSnapshot {
	t.mu.Lock()
	snapshot := t.snapshot
	snapshot.Samples = append([]IntelligenceTaskSample{}, t.snapshot.Samples...)

	if t.snapshot.Result != nil {
		raw, _ := json.Marshal(t.snapshot.Result)
		var result IntelligenceManualResult
		_ = json.Unmarshal(raw, &result)
		snapshot.Result = &result
	}
	t.mu.Unlock()
	taskLimitSnapshotReasons(&snapshot)
	// Bound every public copy, including the POST's first local snapshot.
	for {
		raw, err := json.Marshal(snapshot)
		if err == nil && len(raw) <= intelligenceTaskMaxBytes {
			break
		}
		snapshot.Truncated = true
		changed := false
		for i := range snapshot.Samples {
			sample := &snapshot.Samples[i]
			limit := len(sample.Answer) / 2
			if len(sample.Answer) > 0 && limit == len(sample.Answer) {
				limit--
			}
			answer, cut := taskText(sample.Answer, limit)
			if cut || answer != sample.Answer {
				sample.Answer = answer
				sample.Truncated = true
				changed = true
			}
		}
		if changed {
			continue
		}
		if snapshot.Result != nil {
			snapshot.Result = nil
			continue
		}
		if len(snapshot.Samples) > 0 {
			snapshot.Samples = nil
			continue
		}
		// All unbounded display payloads are gone; retain terminal metadata and
		// leave the bounded snapshot even if an unexpected marshal error remains.
		snapshot.MappingWarning, _ = taskText(snapshot.MappingWarning, 512)
		snapshot.RequestModel, _ = taskText(snapshot.RequestModel, 512)
		snapshot.UpstreamModel, _ = taskText(snapshot.UpstreamModel, 512)
		snapshot.ExpectedModelID, _ = taskText(snapshot.ExpectedModelID, 512)
		snapshot.Source, _ = taskText(snapshot.Source, 512)
		break
	}
	return &snapshot
}
func (t *intelligenceTask) complete(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.snapshot.Status != "running" {
		return
	}
	if t.snapshot.Result != nil {
		t.snapshot.Status = t.snapshot.Result.Result.terminalStatus(t.snapshot.Reason)
		if t.snapshot.Reason == "" && t.snapshot.Status != "completed" {
			t.snapshot.Reason = t.snapshot.Result.Result.reason()
		}
	} else if t.nativeResultStatus != "" {
		t.snapshot.Status = t.nativeResultStatus
		if t.snapshot.Status == "completed" && t.snapshot.Reason != "" {
			t.snapshot.Status = "failed"
			if t.snapshot.Reason == "cancelled" {
				t.snapshot.Status = "cancelled"
			}
		}
		if t.snapshot.Reason == "" && t.snapshot.Status != "completed" {
			t.snapshot.Reason = t.nativeResultReason
		}
	} else {
		if t.snapshot.Reason == "" && err != nil {
			t.snapshot.Reason = intelligenceErrorReason(err)
		}
		t.snapshot.Status = "failed"
		if t.snapshot.Reason == "cancelled" {
			t.snapshot.Status = "cancelled"
		}
	}
	t.snapshot.Version++
	t.snapshot.UpdatedAt = time.Now()
}

// publish runs on the observation worker and during final flush after paid work.
// Failures never propagate into sampling or result persistence.
func (t *intelligenceTask) publish(s *OpenAIIntelligenceService) {
	t.publishMu.Lock()
	defer t.publishMu.Unlock()
	snapshot := t.copy()
	if snapshot.Discarded {
		t.publishDiscarded(s, snapshot)
		return
	}
	if t.discardPublished || snapshot.Version == t.publishedVersion {
		return
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return
	}
	if len(raw) > intelligenceTaskMaxBytes {
		return
	}
	ttl := intelligenceTaskRunningTTL
	if snapshot.Status != "running" {
		ttl = intelligenceTaskTerminalTTL
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	s.publishIntelligenceLinkedPeriod(ctx, t.target, snapshot)
	if s.store.client.Set(ctx, intelligenceTaskStorageKey(snapshot.Engine, snapshot.TaskID), raw, ttl).Err() == nil {
		t.publishedVersion = snapshot.Version
	}
}

type intelligenceTaskDiscardReceipt struct {
	LinkedGroupID       string    `json:"linked_group_id,omitempty"`
	LinkedRequestModel  string    `json:"linked_request_model,omitempty"`
	TriggerRequestModel string    `json:"trigger_request_model,omitempty"`
	Engine              string    `json:"engine"`
	TaskID              string    `json:"task_id"`
	Version             uint64    `json:"version"`
	Source              string    `json:"source"`
	AccountID           int64     `json:"account_id"`
	RequestModel        string    `json:"request_model"`
	UpstreamModel       string    `json:"upstream_model"`
	Status              string    `json:"status"`
	Discarded           bool      `json:"discarded"`
	StartedAt           time.Time `json:"started_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// publishDiscarded holds publishMu. Write the receipt before removing the
// snapshot so concurrent polling and SSE readers always have a terminal value.
func (t *intelligenceTask) publishDiscarded(s *OpenAIIntelligenceService, snapshot *IntelligenceTaskSnapshot) {
	if t.discardPublished {
		return
	}
	receipt := intelligenceTaskDiscardReceipt{
		LinkedGroupID: snapshot.LinkedGroupID, LinkedRequestModel: snapshot.LinkedRequestModel, TriggerRequestModel: snapshot.TriggerRequestModel,
		Engine: snapshot.Engine, TaskID: snapshot.TaskID, Version: snapshot.Version,
		Source: snapshot.Source, AccountID: snapshot.AccountID,
		RequestModel: snapshot.RequestModel, UpstreamModel: snapshot.UpstreamModel,
		Status: "completed", Discarded: true, StartedAt: snapshot.StartedAt, UpdatedAt: snapshot.UpdatedAt,
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	key := intelligenceTaskStorageKey(snapshot.Engine, snapshot.TaskID)
	if s.store.client.Set(ctx, key+":discarded", raw, intelligenceTaskDiscardTTL).Err() != nil {
		return
	}
	if s.store.client.Eval(ctx, `
local raw = redis.call('GET', KEYS[1])
if raw then
  local ok, task = pcall(cjson.decode, raw)
  if not ok or task.task_id ~= ARGV[1] then return 0 end
  redis.call('DEL', KEYS[1])
end
redis.call('DEL', KEYS[2])
return 1`, []string{key, key + ":cancel"}, snapshot.TaskID).Err() != nil {
		return
	}
	if s.discardIntelligenceLinkedPeriod(ctx, t.target, snapshot.TaskID) != nil {
		return
	}
	t.publishedVersion = snapshot.Version
	t.discardPublished = true
}

// Two bounded workers per admitted task: observation cannot delay cancellation,
// and neither worker is coupled to HTTP readers. Both are joined before return.
func (t *intelligenceTask) activate(ctx context.Context, s *OpenAIIntelligenceService, cancel context.CancelCauseFunc) func() {
	t.mu.Lock()
	t.active = true
	t.mu.Unlock()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		t.publish(s)
		t.readyOnce.Do(func() { close(t.ready) })
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				t.publish(s)
				return
			case <-ticker.C:
				t.publish(s)
			}
		}
	}()
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if s.settings != nil {
					cfg, err := s.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
					engine := t.snapshot.Engine
					if engine == "" {
						engine = IntelligenceEngineLMDetector
					}
					if err == nil && cfg.engine() != engine {
						cancel(intelligenceRunError("version_changed"))
						return
					}
				}
				check, c := context.WithTimeout(ctx, 250*time.Millisecond)
				requested, err := s.store.client.Exists(check, intelligenceTaskStorageKey(t.snapshot.Engine, t.snapshot.TaskID)+":cancel").Result()
				c()
				if err == nil && requested > 0 {
					cancel(errIntelligenceCancelled)
					return
				}
				if err := s.checkIntelligenceRoute(ctx); err != nil {
					cancel(err)
					return
				}
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { t.complete(context.Cause(ctx)); close(stop); wg.Wait() }) }
}

// StartManualTask starts work under the service context. The request only waits
// for admission and may disconnect at any point.
func (s *OpenAIIntelligenceService) StartManualTask(ctx context.Context, accountID int64, model string, upstream ...string) (*IntelligenceTaskSnapshot, string) {
	if s == nil || s.store == nil || s.store.client == nil {
		return nil, "service_unavailable"
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil, "service_unavailable"
	}
	if s.serviceCtx == nil {
		s.serviceCtx, s.cancel = context.WithCancelCause(context.Background())
	}
	task := newIntelligenceTask(accountID, model, "manual")
	run, timeout := context.WithTimeout(s.serviceCtx, IntelligenceManualTimeout)
	run, cancel := context.WithCancelCause(run)
	run = context.WithValue(run, intelligenceTaskKey{}, task)
	if len(upstream) > 0 {
		run = context.WithValue(run, intelligenceRequestedRouteKey{}, upstream[0])
	}
	if s.taskCancels == nil {
		s.taskCancels = make(map[string]context.CancelCauseFunc)
	}
	s.taskCancels[task.snapshot.TaskID] = cancel
	s.taskWG.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.taskWG.Done()
		defer timeout()
		defer cancel(nil)
		defer func() {
			s.mu.Lock()
			delete(s.taskCancels, task.snapshot.TaskID)
			s.mu.Unlock()
			close(task.finished)
		}()
		err := s.ManualTest(run, accountID, model, task.emit)
		task.complete(err)
		task.mu.Lock()
		active, discarded := task.active, task.snapshot.Discarded
		task.mu.Unlock()
		if active || discarded {
			task.publish(s)
		}
	}()
	select {
	case <-ctx.Done():
		return nil, "observation_unavailable"
	case <-task.ready:
		return task.copy(), ""
	case <-task.finished:
	}
	task.mu.Lock()
	active, target, reused := task.active, task.target, task.reused
	task.mu.Unlock()
	if reused != nil {
		return reused, ""
	}
	if active {
		return task.copy(), ""
	}
	snapshot := task.copy()
	if snapshot.Discarded {
		return snapshot, ""
	}
	if snapshot.Reason == "busy" {
		if current := s.runningTask(ctx, target); current != nil {
			if target.LinkedGroupID != "" {
				current.Reused = true
				current.LinkedRequestModel = model
			}
			return current, ""
		}
	}
	if snapshot.Reason == "" {
		snapshot.Reason = "service_unavailable"
	}
	return nil, snapshot.Reason
}
func (s *OpenAIIntelligenceService) runningTask(ctx context.Context, target IntelligenceTarget) *IntelligenceTaskSnapshot {
	// Occupancy follows the route lease, while its task retains the admitted
	// configuration. A new observer joins that same execution after an edit.
	check, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, err := s.store.client.Get(check, intelligenceRouteLeaseKey(target)).Result()
	var lease intelligenceRouteLeaseValue
	if err != nil || json.Unmarshal([]byte(raw), &lease) != nil || lease.Target.AccountID != target.AccountID || lease.Target.Model != target.Model || (target.LinkedGroupID != "" || lease.Target.LinkedGroupID != "") && lease.Target != target {
		return nil
	}
	task, err := s.IntelligenceTask(ctx, target.AccountID, lease.TaskID)
	if err != nil {
		return nil
	}
	return task
}

var ErrIntelligenceTaskNotFound = errors.New("task_not_found")
var ErrIntelligenceObservation = errors.New("observation_unavailable")
var ErrIntelligenceExecution = errors.New("execution_unavailable")
var ErrIntelligenceObservers = errors.New("observer_limit")

func (s *OpenAIIntelligenceService) IntelligenceTask(ctx context.Context, accountID int64, id string) (*IntelligenceTaskSnapshot, error) {
	if _, err := uuid.Parse(id); err != nil {
		return nil, ErrIntelligenceTaskNotFound
	}
	if s == nil || s.store == nil || s.store.client == nil {
		return nil, ErrIntelligenceObservation
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cfg := DefaultOpenAIIntelligenceDetectionConfig()
	if s.settings != nil {
		var err error
		cfg, err = s.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
		if err != nil {
			return nil, ErrIntelligenceObservation
		}
	}
	snapshot, err := s.intelligenceTaskForEngine(ctx, accountID, id, cfg.engine())
	if errors.Is(err, ErrIntelligenceTaskNotFound) || errors.Is(err, ErrIntelligenceExecution) {
		if s.accounts == nil {
			return snapshot, err
		}
		account, accountErr := s.accounts.GetByID(ctx, accountID)
		if accountErr != nil || !intelligenceLinkedAccountAllowed(account, cfg) {
			return snapshot, err
		}
		for _, group := range cfg.LinkedModelRules {
			period, periodErr := s.store.intelligenceLinkedPeriod(ctx, accountID, group.ID)
			if periodErr != nil {
				return nil, ErrIntelligenceObservation
			}
			if period != nil && period.TaskID == id {
				return intelligenceLinkedPeriodSnapshot(accountID, period), nil
			}
		}
	}
	return snapshot, err
}

func (s *OpenAIIntelligenceService) intelligenceTaskForEngine(ctx context.Context, accountID int64, id, engine string) (*IntelligenceTaskSnapshot, error) {
	key := intelligenceTaskStorageKey(engine, id)
	raw, err := s.store.client.Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return s.intelligenceDiscardedTask(ctx, accountID, id, engine)
	}
	if err != nil {
		return nil, ErrIntelligenceObservation
	}
	var task IntelligenceTaskSnapshot
	if len(raw) > intelligenceTaskMaxBytes || json.Unmarshal([]byte(raw), &task) != nil || task.TaskID != id || task.AccountID != accountID {
		return nil, ErrIntelligenceTaskNotFound
	}
	if task.Status == "running" {
		raw, err = s.store.client.Get(ctx, intelligenceRouteLeaseKey(IntelligenceTarget{Engine: task.Engine, AccountID: accountID, Model: task.UpstreamModel})).Result()
		if err != nil && !errors.Is(err, redis.Nil) {
			return nil, ErrIntelligenceObservation
		}
		var lease intelligenceRouteLeaseValue
		if err != nil || json.Unmarshal([]byte(raw), &lease) != nil || lease.TaskID != id || !time.Now().Before(lease.ExpiresAt) {
			// Completion is published before lease release. Re-read once to close
			// the snapshot-read / terminal-publish / lease-release interleaving.
			latest, readErr := s.store.client.Get(ctx, key).Result()
			var terminal IntelligenceTaskSnapshot
			if readErr == nil && len(latest) <= intelligenceTaskMaxBytes && json.Unmarshal([]byte(latest), &terminal) == nil && terminal.TaskID == id && terminal.AccountID == accountID && terminal.Status != "running" {
				return &terminal, nil
			}
			if discarded, receiptErr := s.intelligenceDiscardedTask(ctx, accountID, id, engine); !errors.Is(receiptErr, ErrIntelligenceTaskNotFound) {
				return discarded, receiptErr
			}
			return nil, ErrIntelligenceExecution
		}
	}
	return &task, nil
}

func (s *OpenAIIntelligenceService) intelligenceDiscardedTask(ctx context.Context, accountID int64, id, engine string) (*IntelligenceTaskSnapshot, error) {
	raw, err := s.store.client.Get(ctx, intelligenceTaskStorageKey(engine, id)+":discarded").Result()
	if errors.Is(err, redis.Nil) {
		return nil, ErrIntelligenceTaskNotFound
	}
	if err != nil {
		return nil, ErrIntelligenceObservation
	}
	var task IntelligenceTaskSnapshot
	if len(raw) > intelligenceTaskMaxBytes || json.Unmarshal([]byte(raw), &task) != nil || task.TaskID != id || task.AccountID != accountID || task.Status != "completed" || !task.Discarded {
		return nil, ErrIntelligenceTaskNotFound
	}
	task.Result = nil
	task.Samples = []IntelligenceTaskSample{}
	task.Saved = false
	return &task, nil
}

func (s *OpenAIIntelligenceService) CancelIntelligenceTask(ctx context.Context, accountID int64, id string) error {
	task, err := s.IntelligenceTask(ctx, accountID, id)
	if err != nil {
		return err
	}
	if task.Status != "running" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if s.store.client.Set(ctx, intelligenceTaskStorageKey(task.Engine, id)+":cancel", "1", intelligenceTaskRunningTTL).Err() != nil {
		return ErrIntelligenceObservation
	}
	s.mu.Lock()
	cancelTask := s.taskCancels[id]
	s.mu.Unlock()
	if cancelTask != nil {
		cancelTask(errIntelligenceCancelled)
	}
	return nil
}
func (s *OpenAIIntelligenceService) ObserveIntelligenceTask(id string) (func(), error) {
	if s == nil {
		return nil, ErrIntelligenceObservation
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.observers == nil {
		s.observers = make(map[string]int)
	}
	if s.observers[id] >= 8 {
		return nil, ErrIntelligenceObservers
	}
	s.observers[id]++
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.observers[id]--
			if s.observers[id] == 0 {
				delete(s.observers, id)
			}
		})
	}, nil
}

// Cancellation is rechecked at persistence, not just on the control ticker.
// A failed observation-key lookup does not invalidate otherwise valid evidence.
func (s *OpenAIIntelligenceService) intelligenceTaskCancelled(ctx context.Context) bool {
	task, _ := ctx.Value(intelligenceTaskKey{}).(*intelligenceTask)
	if task == nil {
		return false
	}
	check, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	requested, err := s.store.client.Exists(check, intelligenceTaskStorageKey(task.snapshot.Engine, task.snapshot.TaskID)+":cancel").Result()
	return err == nil && requested > 0
}

// Only explicit account/model rate-limit windows establish a 429 stop. Detection
// policies and generic runtime blocks retain their own admission semantics.
func intelligenceAccountRateLimited(ctx context.Context, account *Account, requestModel string) bool {
	if account == nil {
		return false
	}
	if account.IsRateLimited() {
		return true
	}
	if requestModel == "" {
		return false
	}
	for _, key := range account.modelRateLimitKeysForRequest(ctx, requestModel) {
		if !account.isModelRouterBlockCooldown(key) && !isIntelligenceConditionReason(account.modelRateLimitReason(key)) && account.isRateLimitActiveForKey(key) {
			return true
		}
	}
	return false
}

func intelligenceAccountAvailabilityReason(ctx context.Context, account *Account) string {
	if account == nil {
		return "account_unavailable"
	}
	health := *account
	health.RateLimitResetAt = nil
	if !intelligenceAccountAvailable(ctx, &health) {
		return "account_unavailable"
	}
	if account.IsRateLimited() {
		return "account_rate_limited"
	}
	return ""
}

// Execution checks are independent of editable detection/routing configuration.
// The current account contributes health only; request identity stays pinned.
func (s *OpenAIIntelligenceService) intelligenceExecutionGuard(ctx context.Context, target IntelligenceAccountTarget) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if s.intelligenceTaskCancelled(ctx) {
		return errIntelligenceCancelled
	}
	cfg, err := s.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	if err != nil {
		return intelligenceRunError("configuration_unavailable")
	}
	engine := target.Target.Engine
	if engine == "" {
		engine = IntelligenceEngineLMDetector
	}
	if cfg.engine() != engine {
		return intelligenceRunError("version_changed")
	}
	if err := s.checkIntelligenceRoute(ctx); err != nil {
		return err
	}
	account, err := s.accounts.GetByID(ctx, target.Target.AccountID)
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if conditionRun(ctx) != nil && (!cfg.Enabled || cfg.TriggerMode != IntelligenceTriggerCondition || !effectiveIntelligenceAccountEnabled(account, cfg)) {
		return intelligenceRunError("account_disabled")
	}
	account = s.conditionHealthAccount(ctx, account)
	if err != nil || account == nil {
		return intelligenceRunError("account_unavailable")
	}
	availabilityReason := intelligenceAccountAvailabilityReason(ctx, account)
	if availabilityReason != "" && availabilityReason != "account_rate_limited" {
		return intelligenceRunError(availabilityReason)
	}
	health := *account
	health.Credentials = target.Account.Credentials
	health.ParentAccountID = target.Account.ParentAccountID
	health.UpstreamProtocol = target.Account.UpstreamProtocol
	health.modelMappingCache, health.headerOverrideCache = nil, nil
	health.modelMappingCacheReady, health.headerOverrideCacheReady = false, false
	if intelligenceAccountRateLimited(ctx, &health, target.Rule.Model) {
		return intelligenceRunError("account_rate_limited")
	}
	if conditionRun(ctx) != nil && health.isModelRateLimitedWithContext(ctx, target.Rule.Model) {
		return intelligenceRunError("account_unavailable")
	}
	if s.tests.intelligenceAccountRuntimeBlocked(ctx, &health, target.Rule.Model, target.RequireCompact) {
		return intelligenceRunError("account_unavailable")
	}
	return nil
}

func (s *OpenAIIntelligenceService) executeIntelligence(ctx context.Context, target IntelligenceAccountTarget, previous *IntelligenceModel, emit IntelligenceEventSink) (IntelligenceResult, bool, string) {
	var admissionErr error
	if target.Account != nil && target.Account.IsOpenAISiwc() {
		admissionErr = s.intelligenceExecutionGuard(ctx, target)
		if admissionErr == nil {
			proxyCtx, release, err := beginSIWCProxyRequest(ctx, s.tests.proxyResolver, nil, target.Account)
			if err != nil {
				return intelligenceRejectedResult(target.Target.Engine, target.Rule.Model, "proxy_unavailable"), false, "proxy_unavailable"
			}
			defer release()
			ctx = proxyCtx
			prepared, err := s.prepareSIWCIntelligenceTarget(ctx, target)
			if err != nil {
				reason := intelligenceErrorReason(err)
				return intelligenceRejectedResult(target.Target.Engine, target.Rule.Model, reason), false, reason
			}
			target = prepared
			if task, _ := ctx.Value(intelligenceTaskKey{}).(*intelligenceTask); task != nil {
				// Observation publishes the same identity used by the guard and save.
				task.publishMu.Lock()
				task.setTarget(target)
				task.publishMu.Unlock()
			}
		}
	}
	if target.request != nil {
		ctx = context.WithValue(ctx, intelligenceRequestSnapshotKey{}, target.request)
	}
	detector := intelligenceDetector(target.Target.Engine)
	if detector == nil {
		return IntelligenceResult{}, false, "unknown_engine"
	}
	started, roundID := time.Now(), uuid.NewString()
	round := detector.NewRound(target, started, roundID)
	var result IntelligenceResult
	if admissionErr != nil {
		// Preflight health failures use the original failed-round lifecycle,
		// including cancellation, owner/lease checks and zero-sample 429 discard.
		result = round.Finish(intelligenceErrorReason(admissionErr), intelligenceRoundStats{RoundID: roundID, CheckedAt: time.Now().UTC()})
	} else {
		result = s.tests.executeIntelligenceProbe(ctx, target.Account, target.Target.Model, target.Rule, emit, func(check context.Context) error {
			return s.intelligenceExecutionGuard(check, target)
		}, intelligenceSampleBudget{initial: intelligenceSampleTimeout, extended: intelligenceSampleExtendedTimeout}, round)
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	requested := s.intelligenceTaskCancelled(saveCtx)
	if ctx.Err() != nil && intelligenceContextReason(ctx) != "unknown" {
		result = detector.Interrupt(result, intelligenceContextReason(ctx))
	} else if requested {
		result = detector.Interrupt(result, "cancelled")
	}
	return detector.Persist(saveCtx, s, target, previous, result)
}
