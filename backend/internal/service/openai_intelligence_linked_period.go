package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/redis/go-redis/v9"
)

// The period records admission and a reference, not detection evidence or a lock.
// Its key deliberately excludes all editable configuration and credential data.
type IntelligenceLinkedPeriod struct {
	GroupID             string    `json:"group_id"`
	TaskID              string    `json:"task_id"`
	Source              string    `json:"source"`
	TriggerRequestModel string    `json:"trigger_request_model"`
	RequestModel        string    `json:"request_model"`
	UpstreamModel       string    `json:"upstream_model"`
	Status              string    `json:"status"`
	Reason              string    `json:"reason,omitempty"`
	StartedAt           time.Time `json:"started_at"`
	NextAllowedAt       time.Time `json:"next_allowed_at"`
	ConfigValid         bool      `json:"config_valid"`
	identity            string
	target              IntelligenceTarget
	mode                string
}

type intelligenceLinkedPeriodRecord struct {
	IntelligenceLinkedPeriod
	Target   IntelligenceTarget `json:"target"`
	LeaseKey string             `json:"lease_key"`
	Mode     string             `json:"mode"`
}

func intelligenceLinkedPeriodKey(accountID int64, groupID string) string {
	return fmt.Sprintf("%slinked-period:%d:%s", intelligenceLMPrefix, accountID, intelligenceHash([]byte(groupID)))
}

func (s *IntelligenceStore) intelligenceLinkedPeriod(ctx context.Context, accountID int64, groupID string) (*IntelligenceLinkedPeriod, error) {
	if s == nil || s.client == nil {
		return nil, errors.New("intelligence Redis unavailable")
	}
	raw, err := s.client.Get(ctx, intelligenceLinkedPeriodKey(accountID, groupID)).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var record intelligenceLinkedPeriodRecord
	if err = json.Unmarshal([]byte(raw), &record); err != nil {
		return nil, err
	}
	if record.Status == "running" {
		leaseRaw, leaseErr := s.client.Get(ctx, intelligenceRouteLeaseKey(record.Target)).Result()
		if leaseErr != nil && !errors.Is(leaseErr, redis.Nil) {
			return nil, leaseErr
		}
		var lease intelligenceRouteLeaseValue
		if leaseErr != nil || json.Unmarshal([]byte(leaseRaw), &lease) != nil || lease.TaskID != record.TaskID || lease.Target != record.Target || !time.Now().Before(lease.ExpiresAt) {
			// A terminal task may have been published before its period update
			// failed. Keep that native outcome when the route is released.
			status, reason := "failed", "execution_unavailable"
			taskRaw, taskErr := s.client.Get(ctx, intelligenceTaskStorageKey(IntelligenceEngineLMDetector, record.TaskID)).Result()
			if taskErr != nil && !errors.Is(taskErr, redis.Nil) {
				return nil, taskErr
			}
			var task IntelligenceTaskSnapshot
			if taskErr == nil && len(taskRaw) <= intelligenceTaskMaxBytes && json.Unmarshal([]byte(taskRaw), &task) == nil && task.TaskID == record.TaskID && task.AccountID == accountID && task.LinkedGroupID == groupID && task.RequestModel == record.RequestModel && task.UpstreamModel == record.UpstreamModel && task.Source == record.Source && (task.Status == "completed" || task.Status == "failed" || task.Status == "cancelled") {
				status, reason = task.Status, task.Reason
			}
			// Registration follows route admission, so an unpublished task still
			// has a real lease. Losing it ends execution, never the used period.
			updated, updateErr := s.client.Eval(ctx, `
local raw = redis.call('GET', KEYS[1])
if not raw then return '' end
local record = cjson.decode(raw)
if record.task_id == ARGV[1] and record.status == 'running' then
  record.status = ARGV[2]
  record.reason = ARGV[3]
  raw = cjson.encode(record)
  redis.call('SET', KEYS[1], raw, 'KEEPTTL')
end
return raw`, []string{intelligenceLinkedPeriodKey(accountID, groupID)}, record.TaskID, status, reason).Text()
			if updateErr != nil {
				return nil, updateErr
			}
			if updated == "" {
				return nil, nil
			}
			if err := json.Unmarshal([]byte(updated), &record); err != nil {
				return nil, err
			}
		}
	}
	if !time.Now().Before(record.NextAllowedAt) && record.Status != "running" {
		return nil, nil
	}
	record.identity = lmResultKey(record.Target)
	record.target, record.mode = record.Target, record.Mode
	return &record.IntelligenceLinkedPeriod, nil
}

const intelligenceLinkedAdmitScript = `
local previous = redis.call('GET', KEYS[1])
if previous then
  local current = cjson.decode(previous)
  local cooldown_active = ARGV[7] ~= '' and redis.call('GET', KEYS[4]) == ARGV[7]
  local manual_recheck = ARGV[6] ~= '' and current.task_id == ARGV[6] and current.status ~= 'running' and (cooldown_active or ARGV[8] == '1')
  if tonumber(current.next_allowed_unix_ms or 0) > tonumber(ARGV[1]) and not manual_recheck then return 0 end
  if current.status == 'running' and current.lease_key then
    local lease = redis.call('GET', current.lease_key)
    if lease and cjson.decode(lease).task_id == current.task_id then return 0 end
  end
end
if redis.call('GET', KEYS[2]) ~= ARGV[4] then return -1 end
if ARGV[5] ~= '' and redis.call('GET', KEYS[3]) ~= ARGV[5] then return -1 end
redis.call('SET', KEYS[1], ARGV[2], 'PX', ARGV[3])
return 1
`

func (s *OpenAIIntelligenceService) admitIntelligenceLinkedPeriod(ctx context.Context, cfg OpenAIIntelligenceDetectionConfig, target IntelligenceAccountTarget, trigger string) (*IntelligenceLinkedPeriod, bool, error) {
	if target.linked == nil {
		return nil, true, nil
	}
	if !intelligenceLinkedAccountAllowed(target.Account, cfg) {
		return nil, false, intelligenceRunError("configuration_changed")
	}
	if target.Rule.Model != target.linked.Source || target.Target.RequestModel != target.linked.Source || !slices.Contains(target.linked.Members, target.linked.Source) {
		return nil, false, intelligenceRunError("unsupported_model")
	}
	task, _ := ctx.Value(intelligenceTaskKey{}).(*intelligenceTask)
	if task == nil {
		return nil, false, errors.New("linked detection requires a task")
	}
	now := time.Now()
	minutes := cfg.IntervalMinutes
	if minutes < 1 {
		minutes = 20
	}
	period := IntelligenceLinkedPeriod{GroupID: target.linked.ID, TaskID: task.snapshot.TaskID, Source: task.snapshot.Source, TriggerRequestModel: trigger, RequestModel: target.Rule.Model, UpstreamModel: target.Target.Model, Status: "running", StartedAt: now, NextAllowedAt: now.Add(time.Duration(minutes) * time.Minute), ConfigValid: true, identity: lmResultKey(target.Target)}
	record := struct {
		intelligenceLinkedPeriodRecord
		NextAllowedUnixMS int64 `json:"next_allowed_unix_ms"`
	}{intelligenceLinkedPeriodRecord{period, target.Target, intelligenceRouteLeaseKey(target.Target), target.Rule.EffectiveMode()}, period.NextAllowedAt.UnixMilli()}
	raw, err := json.Marshal(record)
	if err != nil {
		return nil, false, err
	}
	lease, _ := ctx.Value(intelligenceRouteLeaseContextKey{}).(intelligenceRouteLease)
	accountLease, _ := ctx.Value(intelligenceConditionAccountLeaseKey{}).(intelligenceRouteLease)
	if lease.key == "" || lease.owner == "" {
		return nil, false, errIntelligenceRouteLeaseLost
	}
	key := intelligenceLinkedPeriodKey(target.Target.AccountID, target.linked.ID)
	recheckTask, recheckCooldown, recheckPause := "", "", "0"
	if recovery := manualIntelligenceRecovery(ctx); recovery.blocked() && recovery.Target == target.Target {
		cooldownActive, pauseActive, err := s.activeManualIntelligenceRecovery(ctx, recovery)
		if err != nil {
			return nil, false, err
		}
		if cooldownActive || pauseActive {
			recheckTask = recovery.PeriodTaskID
		}
		if cooldownActive {
			recheckCooldown = recovery.Cooldown
		}
		if pauseActive {
			recheckPause = "1"
		}
	}
	admitted, err := s.store.client.Eval(ctx, intelligenceLinkedAdmitScript, []string{key, lease.key, accountLease.key, lmCooldownKey(target.Target)}, now.UnixMilli(), raw, time.Until(period.NextAllowedAt).Milliseconds()+intelligenceRouteLeaseTTL.Milliseconds(), lease.owner, accountLease.owner, recheckTask, recheckCooldown, recheckPause).Int()
	if err != nil || admitted != 1 {
		// A committed registration may have lost its reply. Sampling is allowed
		// only after reading back this exact task and rechecking lease ownership.
		current, readErr := s.store.intelligenceLinkedPeriod(context.WithoutCancel(ctx), target.Target.AccountID, target.linked.ID)
		if readErr != nil {
			return nil, false, readErr
		}
		if current == nil {
			return nil, false, err
		}
		if current.TaskID != task.snapshot.TaskID || current.identity != period.identity {
			return current, false, nil
		}
		if err = s.checkIntelligenceRoute(ctx); err != nil {
			return nil, false, err
		}
		period = *current
	}
	task.mu.Lock()
	task.snapshot.LinkedGroupID = period.GroupID
	task.snapshot.TriggerRequestModel = trigger
	task.snapshot.LinkedRequestModel = trigger
	task.snapshot.NextAllowedAt = &period.NextAllowedAt
	task.mu.Unlock()
	return &period, true, nil
}

func intelligenceLinkedPeriodSnapshot(accountID int64, period *IntelligenceLinkedPeriod) *IntelligenceTaskSnapshot {
	return &IntelligenceTaskSnapshot{Engine: IntelligenceEngineLMDetector, Version: 1, Total: intelligenceSamples, TaskID: period.TaskID, AccountID: accountID, RequestModel: period.RequestModel, UpstreamModel: period.UpstreamModel, ExpectedModelID: period.target.expectedModelID(), Mode: period.mode, Source: period.Source, Status: period.Status, Reason: period.Reason, StartedAt: period.StartedAt, UpdatedAt: period.StartedAt, Samples: []IntelligenceTaskSample{}, SnapshotExpired: true, Reused: true, LinkedGroupID: period.GroupID, TriggerRequestModel: period.TriggerRequestModel, NextAllowedAt: &period.NextAllowedAt}
}

func (s *OpenAIIntelligenceService) linkedPeriodTask(ctx context.Context, accountID int64, requested string, period *IntelligenceLinkedPeriod) (*IntelligenceTaskSnapshot, error) {
	snapshot, err := s.intelligenceTaskForEngine(ctx, accountID, period.TaskID, IntelligenceEngineLMDetector)
	if err != nil && !errors.Is(err, ErrIntelligenceTaskNotFound) && !errors.Is(err, ErrIntelligenceExecution) {
		return nil, err
	}
	if err != nil {
		snapshot = intelligenceLinkedPeriodSnapshot(accountID, period)
	}
	if snapshot.LinkedGroupID != period.GroupID || snapshot.RequestModel != period.RequestModel || snapshot.UpstreamModel != period.UpstreamModel || snapshot.Source != period.Source {
		return nil, ErrIntelligenceObservation
	}
	snapshot.LinkedGroupID = period.GroupID
	snapshot.TriggerRequestModel = period.TriggerRequestModel
	snapshot.LinkedRequestModel = requested
	snapshot.NextAllowedAt = &period.NextAllowedAt
	snapshot.Reused = true
	return snapshot, nil
}

func (s *OpenAIIntelligenceService) reuseIntelligenceLinkedPeriod(ctx context.Context, target IntelligenceAccountTarget, requested string) (bool, error) {
	if target.linked == nil {
		return false, nil
	}
	return s.reuseIntelligenceLinkedGroup(ctx, target.Target.AccountID, target.linked.ID, requested)
}

func (s *OpenAIIntelligenceService) reuseIntelligenceLinkedGroup(ctx context.Context, accountID int64, groupID, requested string) (bool, error) {
	cfg, err := s.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	if err != nil {
		return false, err
	}
	account, err := s.accounts.GetByID(ctx, accountID)
	if err != nil {
		return false, err
	}
	if !intelligenceLinkedAccountAllowed(account, cfg) {
		return false, nil
	}
	period, err := s.store.intelligenceLinkedPeriod(ctx, accountID, groupID)
	if err != nil || period == nil {
		return false, err
	}
	if recovery := manualIntelligenceRecovery(ctx); recovery.blocked() && recovery.Target.AccountID == accountID && period.identity == lmResultKey(recovery.Target) && period.Status != "running" {
		cooldownActive, pauseActive, err := s.activeManualIntelligenceRecovery(ctx, recovery)
		if err != nil {
			return false, err
		}
		if cooldownActive || pauseActive {
			recovery.PeriodTaskID = period.TaskID
			return false, nil
		}
	}
	snapshot, err := s.linkedPeriodTask(ctx, accountID, requested, period)
	if err != nil {
		return false, err
	}
	if recovery := manualIntelligenceRecovery(ctx); recovery != nil && !recovery.blocked() && recovery.PendingSync && period.identity == lmResultKey(recovery.Target) && period.Source == "manual" {
		// The native saved result outlives the short task display snapshot.
		// Reusing its period retries only projections from current PG.
		_ = s.retryManualIntelligenceRecovery(ctx, recovery.Target)
	}
	if task, _ := ctx.Value(intelligenceTaskKey{}).(*intelligenceTask); task != nil {
		task.mu.Lock()
		task.reused = snapshot
		task.mu.Unlock()
	}
	return true, nil
}

func (s *OpenAIIntelligenceService) linkedReuseSnapshot(ctx context.Context) *IntelligenceTaskSnapshot {
	if task, _ := ctx.Value(intelligenceTaskKey{}).(*intelligenceTask); task != nil {
		task.mu.Lock()
		defer task.mu.Unlock()
		return task.reused
	}
	return nil
}

func (s *OpenAIIntelligenceService) discardIntelligenceLinkedPeriod(ctx context.Context, target IntelligenceTarget, taskID string) error {
	if target.LinkedGroupID == "" || taskID == "" {
		return nil
	}
	return s.store.client.Eval(ctx, `
local raw = redis.call('GET', KEYS[1])
if not raw then return 0 end
local record = cjson.decode(raw)
if record.task_id ~= ARGV[1] then return 0 end
return redis.call('DEL', KEYS[1])`, []string{intelligenceLinkedPeriodKey(target.AccountID, target.LinkedGroupID)}, taskID).Err()
}

func (s *OpenAIIntelligenceService) publishIntelligenceLinkedPeriod(ctx context.Context, target IntelligenceTarget, snapshot *IntelligenceTaskSnapshot) {
	if snapshot.LinkedGroupID == "" {
		return
	}
	// Keep the registration expiry and its original configuration identity.
	_ = s.store.client.Eval(ctx, `
local raw = redis.call('GET', KEYS[1])
if not raw then return 0 end
local record = cjson.decode(raw)
if record.task_id ~= ARGV[1] then return 0 end
record.status = ARGV[2]
record.reason = ARGV[3]
redis.call('SET', KEYS[1], cjson.encode(record), 'KEEPTTL')
return 1`, []string{intelligenceLinkedPeriodKey(target.AccountID, snapshot.LinkedGroupID)}, snapshot.TaskID, snapshot.Status, snapshot.Reason).Err()
}
