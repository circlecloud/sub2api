package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/redis/go-redis/v9"
	"io"
	"io/fs"
	"math"

	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/lmdetector"
)

const lmHistoryLimit = 64

// lm-detector exposes native execution, scoring and calibration facts.
type LMDetectorExecution struct {
	Status           string `json:"status"`
	Reason           string `json:"reason"`
	CompletedSamples int    `json:"completed_samples"`
	TotalSamples     int    `json:"total_samples"`
	Requests         int    `json:"requests"`
}
type LMDetectorCandidate struct {
	ModelID     string   `json:"model_id"`
	ModelName   string   `json:"model_name"`
	Rank        int      `json:"rank"`
	Score       float64  `json:"score"`
	Probability *float64 `json:"probability"`
}
type LMDetectorAnalysis struct {
	Status            string                `json:"status"`
	Calibrated        bool                  `json:"calibrated"`
	ValidSamples      int                   `json:"valid_samples"`
	Probability       *float64              `json:"probability"`
	ProbabilityStatus string                `json:"probability_status"`
	Candidates        []LMDetectorCandidate `json:"candidates"`
}
type LMDetectorComparison struct {
	Status         string `json:"status"`
	MismatchAction string `json:"mismatch_action,omitempty"`
}

// Missing actions retain the blocking eligibility of older mismatch results.
func lmMismatchBlocks(result *LMDetectorResult) bool {
	return result.Comparison.Status == "mismatch" && result.Comparison.MismatchAction != "warn"
}

type LMDetectorPolicy struct {
	LinkedCooldownApplied bool       `json:"linked_cooldown_applied,omitempty"`
	LinkedCooldownUntil   *time.Time `json:"linked_cooldown_until,omitempty"`
	Applied               bool       `json:"applied"`
	Reason                string     `json:"reason"`
	CooldownUntil         *time.Time `json:"cooldown_until,omitempty"`
	StorageReason         string     `json:"storage_reason,omitempty"`
}
type LMDetectorSource struct {
	SDKVersion   string `json:"sdk_version"`
	EngineCommit string `json:"engine_commit"`
	BankHash     string `json:"bank_hash"`
	ManifestHash string `json:"manifest_hash"`
	BuiltAt      string `json:"built_at"`
	Source       string `json:"source"`
}
type LMDetectorSample struct {
	IntelligenceSample
	TargetCount int    `json:"target_count"`
	Completion  string `json:"completion"`
}
type LMDetectorResult struct {
	degradedRuleSelected bool
	degradedTargetModels []string
	Engine               string               `json:"engine"`
	EvidenceKey          string               `json:"evidence_key,omitempty"`
	RoundID              string               `json:"round_id"`
	CheckedAt            time.Time            `json:"checked_at"`
	RequestModel         string               `json:"request_model"`
	UpstreamModel        string               `json:"upstream_model"`
	RequireCompact       bool                 `json:"require_compact,omitempty"`
	ResponseModel        string               `json:"response_model"`
	ExpectedModelID      string               `json:"expected_model_id"`
	Prediction           string               `json:"prediction"`
	RuleDigest           string               `json:"rule_digest"`
	Execution            LMDetectorExecution  `json:"execution"`
	Analysis             LMDetectorAnalysis   `json:"analysis"`
	Comparison           LMDetectorComparison `json:"comparison"`
	Policy               LMDetectorPolicy     `json:"policy"`
	Source               LMDetectorSource     `json:"source"`
	Samples              []LMDetectorSample   `json:"samples"`
	Usage                IntelligenceUsage    `json:"usage"`
	TotalCost            *float64             `json:"total_cost"`
	DurationMS           int64                `json:"duration_ms"`
	RequestParameters    map[string]any       `json:"request_parameters"`
}
type lmDetectorBank struct {
	mu      sync.Mutex
	manager *lmdetector.Manager
	initErr error
}

func (s *IntelligenceStore) initLMDetector(root string) {
	manager, err := lmdetector.NewManager(root)
	s.lmBank = &lmDetectorBank{manager: manager, initErr: err}
}
func (s *IntelligenceStore) lmSnapshot(ctx context.Context) (*lmdetector.Snapshot, error) {
	if s == nil || s.client == nil || s.lmBank == nil || s.lmBank.manager == nil {
		return nil, ErrLMDetectorBankNotConfigured
	}
	s.lmBank.mu.Lock()
	defer s.lmBank.mu.Unlock()
	raw, err := s.client.Get(ctx, intelligenceLMPrefix+"bankMetadata").Result()
	if err != nil {
		return nil, ErrLMDetectorBankUnavailable
	}
	var meta lmdetector.Metadata
	if json.Unmarshal([]byte(raw), &meta) != nil || meta.Version == "" {
		return nil, ErrLMDetectorBankUnavailable
	}
	snapshot, err := s.lmBank.manager.Active()
	if err == nil && snapshot.Metadata().Version == meta.Version {
		return snapshot, nil
	}
	return s.lmBank.manager.Load(ctx, meta.Version)
}
func lmHasModel(snapshot *lmdetector.Snapshot, id string) bool {
	if snapshot == nil {
		return false
	}
	for _, model := range snapshot.Metadata().Models {
		if model.ID == id {
			return true
		}
	}
	return false
}
func (s *SettingService) LMDetectorBankStatus(ctx context.Context) LMDetectorBankStatus {
	status := LMDetectorBankStatus{Engine: IntelligenceEngineLMDetector, Models: []string{}, Configured: s != nil && s.intelligenceStore != nil && s.intelligenceStore.lmBank != nil}
	cfg, err := s.GetOpenAIIntelligenceDetectionConfig(ctx)
	if err == nil {
		status.AutoUpdateEnabled = cfg.BankAutoUpdateEnabled
	}
	if s == nil || s.intelligenceStore == nil {
		status.ErrorCode = "bank_unavailable"
		status.Error = "lm-detector reference package is unavailable"
		return status
	}
	snapshot, err := s.intelligenceStore.lmSnapshot(ctx)
	if err != nil {
		status.ErrorCode = "bank_unavailable"
		status.Error = "lm-detector reference package is unavailable"
		return status
	}
	metadata := snapshot.Metadata()
	status.Available = true
	status.Hash = metadata.Version
	status.Source = metadata.Source
	status.Metadata = &metadata
	for _, model := range metadata.Models {
		status.Models = append(status.Models, model.ID)
	}
	return status
}
func (s *SettingService) UpdateLMDetectorBank(ctx context.Context, reader io.ReaderAt, size int64) (LMDetectorBankStatus, error) {
	if s == nil || s.intelligenceStore == nil || s.intelligenceStore.client == nil || s.intelligenceStore.lmBank == nil || s.intelligenceStore.lmBank.manager == nil {
		return LMDetectorBankStatus{}, ErrLMDetectorBankNotConfigured
	}
	if reader != nil && (size <= 0 || size > 128<<20) {
		return s.LMDetectorBankStatus(ctx), ErrLMDetectorBankTooLarge
	}
	bank := s.intelligenceStore.lmBank
	bank.mu.Lock()
	var snapshot *lmdetector.Snapshot
	var err error
	if reader != nil {
		snapshot, err = bank.manager.ImportZIP(ctx, reader, size)
	} else {
		snapshot, err = bank.manager.Download(ctx)
	}
	if err != nil && ctx.Err() == nil {
		var pathErr *fs.PathError
		if !errors.As(err, &pathErr) {
			if reader != nil {
				err = fmt.Errorf("%w: %w", ErrLMDetectorBankInvalidFormat, err)
			} else {
				err = fmt.Errorf("%w: %w", ErrLMDetectorBankDownload, err)
			}
		}
	}
	if err == nil {
		raw, marshalErr := json.Marshal(snapshot.Metadata())
		err = marshalErr
		if err == nil {
			err = s.intelligenceStore.client.Set(ctx, intelligenceLMPrefix+"bankMetadata", raw, 0).Err()
		}
	}
	bank.mu.Unlock()
	if err != nil {
		return s.LMDetectorBankStatus(ctx), err
	}
	return s.LMDetectorBankStatus(ctx), nil
}

func lmResultKey(t IntelligenceTarget) string {
	t.Engine = IntelligenceEngineLMDetector
	return IntelligenceResultKey(t)
}
func lmPolicyResultKey(t IntelligenceTarget) string {
	return lmResultKey(t) + ":policy"
}

// A usable native comparison remains evidence even when execution was interrupted.
func lmPolicyEligible(result *LMDetectorResult) bool {
	return result != nil && result.Analysis.ValidSamples > 0 && result.Analysis.ValidSamples <= intelligenceSamples && (result.Analysis.Status == "partial" || result.Analysis.Status == "scored") && (result.Comparison.Status == "match" || result.Comparison.Status == "mismatch")
}

// Legacy attempts predate the dedicated policy projection. Only their original
// complete, calibrated publication contract proves they ever took effect.
func lmLegacyPolicyPublishable(result *LMDetectorResult) bool {
	return result != nil && result.Execution.Status == "completed" && result.Analysis.ValidSamples == intelligenceSamples && result.Analysis.Status == "scored" && result.Analysis.Calibrated && lmPolicyPublishable(result)
}

func lmPolicyPublishable(result *LMDetectorResult) bool {
	if !lmPolicyEligible(result) {
		return false
	}
	if result.Policy.LinkedCooldownApplied {
		return true
	}
	switch result.Policy.Reason {
	case "", "applied", "observe_only", "condition_healthy", "condition_recovered", "condition_degraded":
		return true
	}
	return false
}

func lmHistoryKey(accountID int64) string {
	return fmt.Sprintf("%shistory:%d", intelligenceLMPrefix, accountID)
}
func lmCooldownKey(t IntelligenceTarget) string {
	return fmt.Sprintf("%scooldown:%d:%s", intelligenceLMPrefix, t.AccountID, intelligenceHash([]byte(t.RequestModel+":"+t.Model)))
}

type lmCooldown struct {
	Until     time.Time `json:"until"`
	Evidence  string    `json:"evidence"`
	RoundID   string    `json:"round_id"`
	CheckedAt time.Time `json:"checked_at"`
}

func (s *IntelligenceStore) lmCooldown(ctx context.Context, t IntelligenceTarget) *lmCooldown {
	cooldown, _ := s.lmReadCooldown(ctx, t)
	return cooldown
}

func (s *IntelligenceStore) lmReadCooldown(ctx context.Context, t IntelligenceTarget) (*lmCooldown, error) {
	if s == nil || s.client == nil {
		return nil, errors.New("lm-detector storage unavailable")
	}
	raw, err := s.client.Get(ctx, lmCooldownKey(t)).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c lmCooldown
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return nil, err
	}
	if c.Evidence == "" || c.Until.IsZero() {
		return nil, errors.New("invalid lm-detector cooldown")
	}
	if c.Evidence != lmResultKey(t) || !time.Now().Before(c.Until) {
		return nil, nil
	}
	return &c, nil
}
func (s *IntelligenceStore) lmHistory(ctx context.Context, accountID int64) ([]LMDetectorResult, error) {
	if s == nil || s.client == nil {
		return nil, errors.New("lm-detector storage unavailable")
	}
	key := lmHistoryKey(accountID)
	raw, err := s.client.LRange(ctx, key, 0, lmHistoryLimit-1).Result()
	if err != nil {
		return nil, err
	}
	cleanup := s.client.Pipeline()
	defer cleanup.Discard()
	now := time.Now()
	results := []LMDetectorResult{}
	for _, item := range raw {
		var result LMDetectorResult
		if len(item) <= intelligenceTaskMaxBytes && json.Unmarshal([]byte(item), &result) == nil && result.Engine == IntelligenceEngineLMDetector {
			if !now.Before(result.CheckedAt.Add(IntelligenceResultTTL)) {
				cleanup.LRem(ctx, key, 0, item)
				continue
			}
			results = append(results, result)
		}
	}
	if cleanup.Len() > 0 {
		_, _ = cleanup.Exec(ctx)
	}
	return results, nil
}
func decodeLMResult(raw string, t IntelligenceTarget) (*LMDetectorResult, error) {
	var result LMDetectorResult
	if len(raw) > intelligenceTaskMaxBytes || json.Unmarshal([]byte(raw), &result) != nil || result.Engine != IntelligenceEngineLMDetector {
		return nil, errors.New("invalid lm-detector result")
	}
	if !time.Now().Before(result.CheckedAt.Add(IntelligenceResultTTL)) {
		return nil, nil
	}
	if result.EvidenceKey != "" && result.EvidenceKey != lmResultKey(t) {
		return nil, nil
	}
	return &result, nil
}

// lmLatest retains the scheduling contract: every saved attempt advances it.
func (s *IntelligenceStore) lmLatest(ctx context.Context, t IntelligenceTarget) (*LMDetectorResult, error) {
	return s.lmReadResult(ctx, t, lmResultKey(t))
}

func (s *IntelligenceStore) lmReadResult(ctx context.Context, t IntelligenceTarget, key string) (*LMDetectorResult, error) {
	raw, err := s.client.Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeLMResult(raw, t)
}

func (s *IntelligenceStore) lmPolicyLatest(ctx context.Context, t IntelligenceTarget) (*LMDetectorResult, error) {
	result, err, _ := s.lmPolicyLatestWithEvidence(ctx, t, func() (*LMDetectorResult, error) { return s.lmLatest(ctx, t) }, func() *lmCooldown { return s.lmCooldown(ctx, t) })
	return result, err
}

// Projection reuses its reads; the final value confirms every required policy source.
func (s *IntelligenceStore) lmPolicyLatestWithEvidence(ctx context.Context, t IntelligenceTarget, attempt func() (*LMDetectorResult, error), cooldown func() *lmCooldown) (*LMDetectorResult, error, bool) {
	result, err := s.lmReadResult(ctx, t, lmPolicyResultKey(t))
	if err != nil {
		return nil, err, false
	}
	if lmPolicyPublishable(result) {
		return result, nil, true
	}
	// Before the first write after upgrading, the target-bound legacy key is
	// authoritative. saveLM preserves its remaining TTL before overwriting it.
	// Availability follows the dedicated policy key; the legacy candidate is optional.
	result, legacyErr := attempt()
	if legacyErr == nil && lmLegacyPolicyPublishable(result) {
		return result, nil, true
	}
	currentCooldown := cooldown()
	if currentCooldown == nil || currentCooldown.RoundID == "" {
		return nil, nil, legacyErr == nil
	}
	history, err := s.lmHistory(ctx, t.AccountID)
	if err != nil {
		return nil, err, false
	}
	for _, candidate := range history {
		if !lmLegacyPolicyPublishable(&candidate) || candidate.RoundID != currentCooldown.RoundID || !candidate.CheckedAt.Equal(currentCooldown.CheckedAt) || candidate.RequestModel != t.RequestModel || candidate.UpstreamModel != t.Model || candidate.RequireCompact != t.Compact || !lmMismatchBlocks(&candidate) {
			continue
		}
		if candidate.EvidenceKey != "" {
			if candidate.EvidenceKey != lmResultKey(t) {
				continue
			}
		} else if candidate.RuleDigest == "" || candidate.RuleDigest != t.RuleDigest || candidate.ExpectedModelID != t.expectedModelID() || candidate.Source.BankHash == "" || candidate.Source.BankHash != t.BankHash {
			continue
		}
		candidate.EvidenceKey = lmResultKey(t)
		return &candidate, nil, true
	}
	return nil, nil, legacyErr == nil
}

// Validate list types before writing. EXEC does not roll back commands that
// precede a runtime error, so evidence persistence must precede policy effects.
const lmSaveScript = `
if ARGV[7] ~= '' and redis.call('GET', KEYS[4]) ~= ARGV[7] then return 0 end
if ARGV[8] ~= '' and redis.call('GET', KEYS[5]) ~= ARGV[8] then return 0 end
local kind = redis.call('TYPE', KEYS[3]).ok
if kind ~= 'none' and kind ~= 'list' then return redis.error_reply('invalid lm-detector history type') end
if ARGV[4] ~= '' and redis.call('GET', KEYS[1]) == ARGV[4] then
  local remaining = redis.call('PTTL', KEYS[1])
  if remaining > 0 then redis.call('SET', KEYS[2], ARGV[4], 'PX', remaining, 'NX') end
end
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
if ARGV[3] == '1' then redis.call('SET', KEYS[2], ARGV[1], 'PX', ARGV[2]) end
redis.call('LPUSH', KEYS[3], ARGV[1])
redis.call('LTRIM', KEYS[3], 0, ARGV[5])
redis.call('PEXPIRE', KEYS[3], ARGV[6])
return 1
`

func (s *IntelligenceStore) saveLM(ctx context.Context, t IntelligenceTarget, result *LMDetectorResult, pipe redis.Pipeliner, publishPolicy ...bool) error {
	result.EvidenceKey = lmResultKey(t)
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if len(raw) > intelligenceTaskMaxBytes {
		return errors.New("lm-detector result exceeds storage limit")
	}
	ttl := time.Until(result.CheckedAt.Add(IntelligenceResultTTL))
	if ttl <= 0 {
		return errors.New("lm-detector result expired")
	}
	legacy := ""
	if previous, readErr := s.client.Get(ctx, lmResultKey(t)).Result(); readErr == nil {
		if parsed, parseErr := decodeLMResult(previous, t); parseErr == nil && lmLegacyPolicyPublishable(parsed) {
			legacy = previous
		}
	} else if !errors.Is(readErr, redis.Nil) {
		return readErr
	}
	publish := lmPolicyPublishable(result) && (len(publishPolicy) == 0 || publishPolicy[0])
	eligible := "0"
	if publish {
		eligible = "1"
	}
	lease, _ := ctx.Value(intelligenceRouteLeaseContextKey{}).(intelligenceRouteLease)
	accountLease, _ := ctx.Value(intelligenceConditionAccountLeaseKey{}).(intelligenceRouteLease)
	saved := pipe.Eval(ctx, lmSaveScript, []string{lmResultKey(t), lmPolicyResultKey(t), lmHistoryKey(t.AccountID), lease.key, accountLease.key}, raw, ttl.Milliseconds(), eligible, legacy, lmHistoryLimit-1, IntelligenceResultTTL.Milliseconds(), lease.owner, accountLease.owner)
	_, err = pipe.Exec(ctx)
	if err == nil && saved.Val() != int64(1) {
		err = errIntelligenceRouteLeaseLost
	}
	if err != nil && s.lmStoredResult(ctx, t, raw, publish) {
		return nil
	}
	return err
}

// A lost EXEC reply is not proof of rollback. Confirm the exact target and round
// in all projections before permitting a later recovery action.
func (s *IntelligenceStore) lmStoredResult(ctx context.Context, t IntelligenceTarget, raw []byte, policy bool) bool {
	keys := []string{lmResultKey(t)}
	if policy {
		keys = append(keys, lmPolicyResultKey(t))
	}
	for _, key := range keys {
		stored, err := s.client.Get(ctx, key).Result()
		if err != nil || stored != string(raw) {
			return false
		}
	}
	history, err := s.client.LRange(ctx, lmHistoryKey(t.AccountID), 0, lmHistoryLimit-1).Result()
	return err == nil && slices.Contains(history, string(raw))
}

const lmUpdatePolicyScript = `
if ARGV[8] ~= '' and redis.call('GET', KEYS[5]) ~= ARGV[8] then return 0 end
if ARGV[9] ~= '' and redis.call('GET', KEYS[6]) ~= ARGV[9] then return 0 end
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 0 end
if ARGV[5] == 'del' and ARGV[10] == '1' then
  local cooldown = redis.call('GET', KEYS[4]) or ''
  if cooldown ~= '' and cooldown ~= ARGV[11] then return 0 end
end
local remaining = redis.call('PTTL', KEYS[1])
if remaining <= 0 then return 0 end
local entries = redis.call('LRANGE', KEYS[3], 0, ARGV[4])
local found = false
for i, entry in ipairs(entries) do if entry == ARGV[1] then found = i - 1; break end end
if found == false then return 0 end
if ARGV[5] == 'set' then
  local ttl = tonumber(ARGV[7])
  if ttl <= 0 then return 0 end
  redis.call('SET', KEYS[4], ARGV[6], 'PX', ttl)
elseif ARGV[5] == 'del' then
  redis.call('DEL', KEYS[4])
end
redis.call('SET', KEYS[1], ARGV[2], 'KEEPTTL')
if ARGV[3] == '1' then redis.call('SET', KEYS[2], ARGV[2], 'PX', remaining) end
redis.call('LSET', KEYS[3], found, ARGV[2])
return 1
`

func (s *IntelligenceStore) updateLMPolicy(ctx context.Context, t IntelligenceTarget, before []byte, result *LMDetectorResult, pipe redis.Pipeliner, publish bool) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	eligible := "0"
	if publish {
		eligible = "1"
	}
	operation, cooldownRaw := "", []byte(nil)
	var cooldownTTL int64
	if result.Policy.Applied && result.Policy.Reason == "applied" || result.Policy.LinkedCooldownApplied || manualIntelligenceRecovery(ctx).blocked() && result.Policy.Applied && result.Comparison.Status == "match" {
		until := result.Policy.CooldownUntil
		if result.Policy.LinkedCooldownApplied {
			until = result.Policy.LinkedCooldownUntil
		}
		operation = "del"
		if until != nil {
			operation = "set"
			cooldownRaw, _ = json.Marshal(lmCooldown{Until: *until, Evidence: lmResultKey(t), RoundID: result.RoundID, CheckedAt: result.CheckedAt})
			cooldownTTL = time.Until(*until).Milliseconds()
		}
	}
	lease, _ := ctx.Value(intelligenceRouteLeaseContextKey{}).(intelligenceRouteLease)
	accountLease, _ := ctx.Value(intelligenceConditionAccountLeaseKey{}).(intelligenceRouteLease)
	guardCooldown, expectedCooldown := "0", ""
	if recovery := manualIntelligenceRecovery(ctx); recovery != nil && recovery.Target == t {
		guardCooldown, expectedCooldown = "1", recovery.Cooldown
	}
	updated := pipe.Eval(ctx, lmUpdatePolicyScript, []string{lmResultKey(t), lmPolicyResultKey(t), lmHistoryKey(t.AccountID), lmCooldownKey(t), lease.key, accountLease.key}, before, raw, eligible, lmHistoryLimit-1, operation, cooldownRaw, cooldownTTL, lease.owner, accountLease.owner, guardCooldown, expectedCooldown)
	_, err = pipe.Exec(ctx)
	if err == nil && updated.Val() != int64(1) {
		err = errors.New("lm-detector result replaced")
	}
	if err != nil && s.lmStoredResult(ctx, t, raw, publish) && s.lmPolicyEffectConfirmed(ctx, t, result) {
		return nil
	}
	return err
}

func (s *IntelligenceStore) lmPolicyEffectConfirmed(ctx context.Context, t IntelligenceTarget, result *LMDetectorResult) bool {
	if (!result.Policy.Applied || result.Policy.Reason != "applied") && !result.Policy.LinkedCooldownApplied && !(manualIntelligenceRecovery(ctx).blocked() && result.Policy.Applied && result.Comparison.Status == "match") {
		return true
	}
	until := result.Policy.CooldownUntil
	if result.Policy.LinkedCooldownApplied {
		until = result.Policy.LinkedCooldownUntil
	}
	raw, err := s.client.Get(ctx, lmCooldownKey(t)).Result()
	if until == nil {
		return errors.Is(err, redis.Nil)
	}
	var cooldown lmCooldown
	return err == nil && json.Unmarshal([]byte(raw), &cooldown) == nil && cooldown.Evidence == lmResultKey(t) && cooldown.RoundID == result.RoundID && cooldown.CheckedAt.Equal(result.CheckedAt) && cooldown.Until.Equal(*until)
}

func (s *SettingService) lmResolvedRule(rule OpenAIIntelligenceDetectionRule, cfg OpenAIIntelligenceDetectionConfig, snapshot *lmdetector.Snapshot) OpenAIIntelligenceDetectionRule {
	cfg = cfg.withSamplingDefaults()
	rule.matchPassRate, rule.mismatchPassRate = cfg.MatchPassRate, cfg.MismatchPassRate
	rule.requestErrorRetryCount, rule.samplingConfigResolved = cfg.RequestErrorRetryCount, true
	rule.expectedResolved = true
	rule.parallelRequests, rule.looseMode = cfg.ParallelRequests, cfg.LooseMode
	rule.degradedRuleSelected, rule.degradedTargetModels = false, nil
	for _, degradedRule := range cfg.DegradedModelRules {
		if slices.Contains(degradedRule.RequestModels, rule.Model) {
			rule.degradedRuleSelected = true
			rule.degradedTargetModels = slices.Clone(degradedRule.TargetModels)
			break
		}
	}
	rule.ExpectedModelID = ""
	for _, mapping := range cfg.ModelMappings {
		if mapping.Model == rule.Model && lmHasModel(snapshot, mapping.ExpectedModelID) {
			rule.ExpectedModelID = mapping.ExpectedModelID
			return rule
		}
	}
	if lmHasModel(snapshot, rule.Model) {
		rule.ExpectedModelID = rule.Model
	} else if snapshot != nil {
		for _, model := range snapshot.Metadata().Models {
			if intelligenceModelName(model.ID) == intelligenceModelName(rule.Model) {
				rule.ExpectedModelID = model.ID
				break
			}
		}
	}
	if rule.ExpectedModelID != "" || snapshot == nil {
		return rule
	}
	separator := strings.LastIndex(rule.Model, "/")
	bare := rule.Model[separator+1:]
	if separator < 0 || bare == "" {
		return rule
	}
	if lmHasModel(snapshot, bare) {
		rule.ExpectedModelID = bare
		return rule
	}
	for _, model := range snapshot.Metadata().Models {
		if intelligenceModelName(model.ID) == intelligenceModelName(bare) {
			if rule.ExpectedModelID != "" && rule.ExpectedModelID != model.ID {
				rule.ExpectedModelID = ""
				return rule
			}
			rule.ExpectedModelID = model.ID
		}
	}
	return rule
}
func resolveLMIntelligenceTargets(ctx context.Context, settings *SettingService, account *Account, cfg OpenAIIntelligenceDetectionConfig, includeDisabled, projection bool) ([]IntelligenceAccountTarget, error) {
	if settings == nil || settings.intelligenceStore == nil {
		return nil, intelligenceBankSnapshotError{ErrLMDetectorBankUnavailable}
	}
	snapshot, err := settings.intelligenceStore.lmSnapshot(ctx)
	if err != nil && !projection {
		return nil, intelligenceBankSnapshotError{err}
	}
	reference := intelligenceTargetReference{available: snapshot != nil, resolve: func(rule OpenAIIntelligenceDetectionRule, cfg OpenAIIntelligenceDetectionConfig) OpenAIIntelligenceDetectionRule {
		return settings.lmResolvedRule(rule, cfg, snapshot)
	}}
	if snapshot != nil {
		reference.hash = snapshot.Metadata().Version
	}
	targets, resolveErr := resolveIntelligenceRoutes(ctx, settings, account, cfg, includeDisabled, projection, reference)
	for i := range targets {
		targets[i].LMBank = snapshot
	}
	return targets, resolveErr
}

type lmHistoryScope struct {
	requestModel, upstreamModel string
	requireCompact              bool
}

// projectLMIntelligenceHistory is a display projection, not the audit history.
// Reverse Redis append order before stable time sorting so equal timestamps keep
// older attempts first. Keep usable comparisons and the latest attempt even when
// their requests ended before every sample completed.
func projectLMIntelligenceHistory(history []LMDetectorResult, scope lmHistoryScope, count int) []LMDetectorResult {
	ordered := make([]LMDetectorResult, 0, len(history))
	seen := map[string]bool{}
	for _, result := range history {
		if result.Engine != IntelligenceEngineLMDetector || result.RequestModel != scope.requestModel || result.UpstreamModel != scope.upstreamModel || result.RequireCompact != scope.requireCompact {
			continue
		}
		if result.RoundID != "" {
			if seen[result.RoundID] {
				continue
			}
			seen[result.RoundID] = true
		}
		ordered = append(ordered, result)
	}
	for i, j := 0, len(ordered)-1; i < j; i, j = i+1, j-1 {
		ordered[i], ordered[j] = ordered[j], ordered[i]
	}
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].CheckedAt.Before(ordered[j].CheckedAt) })
	visible := ordered[:0]
	for i, result := range ordered {
		if lmPolicyEligible(&result) || result.Analysis.Status == "not_model" || result.Execution.Status == "completed" || i == len(ordered)-1 {
			visible = append(visible, result)
		}
	}
	if count < 1 {
		count = 1
	}
	if len(visible) > count {
		visible = visible[len(visible)-count:]
	}
	return visible
}

func buildLMIntelligenceStatuses(ctx context.Context, settings *SettingService, store *IntelligenceStore, accounts []*Account, cfg OpenAIIntelligenceDetectionConfig) map[int64]*IntelligenceStatus {
	out := map[int64]*IntelligenceStatus{}
	for _, account := range accounts {
		if account == nil {
			continue
		}
		view := intelligenceAccountForEngine(account, IntelligenceEngineLMDetector)
		mode, valid := IntelligenceAccountMode(view)
		status := &IntelligenceStatus{Engine: IntelligenceEngineLMDetector, Mode: mode, ModeValid: valid, Enabled: effectiveIntelligenceAccountEnabled(account, cfg), Applicable: IntelligenceAccountApplicable(account), GlobalEnabled: cfg.Enabled, GlobalDefaultEnabled: cfg.GlobalDefaultEnabled, HistoryCount: cfg.HistoryCount, Models: []IntelligenceModel{}, SupportedModels: intelligenceSupportedModels(ctx, settings, account)}
		out[account.ID] = status
		history, historyErr := store.lmHistory(ctx, account.ID)
		status.HistoryAvailable = historyErr == nil
		targets, err := resolveLMIntelligenceTargets(ctx, settings, account, cfg, true, true)
		status.RuntimeAvailable = err == nil
		seen := map[lmHistoryScope]bool{}
		for _, target := range targets {
			m := IntelligenceModel{RequestModel: target.Rule.Model, Model: target.Target.Model, UpstreamModel: target.Target.Model, ExpectedModelID: target.Rule.ExpectedModelID, Mode: target.Rule.EffectiveMode(), RequireCompact: target.RequireCompact, EvidenceKey: lmResultKey(target.Target), PausedReason: target.UnsupportedReason, LMHistory: []LMDetectorResult{}}
			if target.UnsupportedReason == "" {
				if !status.Enabled {
					m.PausedReason = "account_disabled"
				}
				if !cfg.Enabled {
					m.PausedReason = "disabled"
				}
			}
			if target.LMBank == nil {
				status.RuntimeAvailable = false
			}
			restrictionKnown := valid && target.UnsupportedReason == "" && !target.Conflict && (m.Mode == IntelligenceModeEnable || m.Mode == IntelligenceModeObserve || m.Mode == IntelligenceModeDisabled)
			restrictionActive := restrictionKnown && cfg.Enabled && status.Enabled && m.Mode != IntelligenceModeDisabled && !target.RequireCompact && target.Rule.ExpectedModelID != ""
			if target.linked != nil && target.Rule.Model != target.linked.Source {
				restrictionActive = false
			}
			var cooldown *lmCooldown
			var cooldownErr error
			if restrictionActive && target.Enforce && intelligenceTargetBlocksRequest(cfg, target, m.RequestModel, m.UpstreamModel) {
				cooldown, cooldownErr = store.lmReadCooldown(ctx, target.Target)
			}
			attempt, attemptErr := store.lmLatest(ctx, target.Target)
			latest, latestErr, policyKnown := store.lmPolicyLatestWithEvidence(ctx, target.Target, func() (*LMDetectorResult, error) { return attempt, attemptErr }, func() *lmCooldown { return cooldown })
			m.Latest, m.LatestAttempt = latest, attempt
			m.LatestAvailable, m.LatestAttemptAvailable = latestErr == nil, attemptErr == nil
			if latestErr != nil || attemptErr != nil || cooldownErr != nil {
				status.RuntimeAvailable = false
			}
			if m.Latest != nil {
				m.Latest.EvidenceKey = m.EvidenceKey
			}
			if m.LatestAttempt != nil {
				m.LatestAttempt.EvidenceKey = m.EvidenceKey
				m.LastAttemptAt = m.LatestAttempt.CheckedAt
			}
			conditionUntil := store.lmConditionPauseUntil(ctx, account, target.Target)
			pendingRecovery := attempt != nil && attempt.Policy.StorageReason == intelligenceConditionRecoveryUnconfirmed
			m.SchedulingState = "normal"
			switch {
			case conditionUntil != nil || pendingRecovery:
				m.SchedulingState = "blocked"
			case !restrictionKnown:
				m.SchedulingState = "unknown"
			case !restrictionActive:
			case cooldown != nil:
				m.SchedulingState = "blocked"
			case cooldownErr != nil || !policyKnown:
				m.SchedulingState = "unknown"
			case latest != nil && latest.Comparison.Status == "mismatch":
				m.SchedulingState = "observation"
			}
			m.Blocked = m.SchedulingState == "blocked"
			if m.Blocked {
				m.CooldownReason = IntelligenceDegradedCooldownReason
				m.CooldownUntil = conditionUntil
				if cooldown != nil && (m.CooldownUntil == nil || cooldown.Until.After(*m.CooldownUntil)) {
					m.CooldownUntil = &cooldown.Until
				}
			}
			scope := lmHistoryScope{m.RequestModel, m.UpstreamModel, m.RequireCompact}
			m.LMHistory = projectLMIntelligenceHistory(history, scope, cfg.HistoryCount)
			if task := store.lmRunningTask(ctx, target.Target); task != nil {
				m.Running = true
				m.TaskID = task.TaskID
				m.TaskSource = task.Source
				m.TaskRequestModel = task.RequestModel
				m.TaskUpstreamModel = task.UpstreamModel
			}
			status.Models = append(status.Models, m)
			seen[scope] = true
		}
		for _, r := range history {
			key := lmHistoryScope{r.RequestModel, r.UpstreamModel, r.RequireCompact}
			if seen[key] {
				continue
			}
			seen[key] = true
			m := IntelligenceModel{RequestModel: r.RequestModel, Model: r.UpstreamModel, UpstreamModel: r.UpstreamModel, RequireCompact: r.RequireCompact, Mode: IntelligenceModeDisabled, SchedulingState: "unknown", PausedReason: "configuration_changed", LMHistory: projectLMIntelligenceHistory(history, key, cfg.HistoryCount)}
			if len(m.LMHistory) > 0 {
				copy := m.LMHistory[len(m.LMHistory)-1]
				m.LatestAttempt = &copy
				m.LastAttemptAt = copy.CheckedAt
				m.ExpectedModelID = copy.ExpectedModelID
			}
			status.Models = append(status.Models, m)
		}
		projectIntelligenceLinkedSources(ctx, store, account.ID, status, intelligenceLinkedAccountConfig(account, cfg), targets)
	}
	return out
}
func (s *IntelligenceStore) lmRunningTask(ctx context.Context, t IntelligenceTarget) *IntelligenceTaskSnapshot {
	if s == nil || s.client == nil {
		return nil
	}
	raw, err := s.client.Get(ctx, intelligenceRouteLeaseKey(t)).Result()
	var lease intelligenceRouteLeaseValue
	if err != nil || json.Unmarshal([]byte(raw), &lease) != nil || lease.Target.Engine != IntelligenceEngineLMDetector || lease.TaskID == "" || lease.Owner == "" || !sameIntelligenceRunningRoute(lease.Target, t) || !time.Now().Before(lease.ExpiresAt) {
		return nil
	}
	raw, err = s.client.Get(ctx, intelligenceTaskStorageKey(IntelligenceEngineLMDetector, lease.TaskID)).Result()
	var task IntelligenceTaskSnapshot
	if err != nil || len(raw) > intelligenceTaskMaxBytes || json.Unmarshal([]byte(raw), &task) != nil || task.Status != "running" || task.Engine != IntelligenceEngineLMDetector || task.TaskID != lease.TaskID || task.AccountID != t.AccountID || task.UpstreamModel != lease.Target.Model {
		return nil
	}
	return &task
}

func (s *OpenAIIntelligenceService) applyLMCooldown(ctx context.Context, target IntelligenceAccountTarget, result *LMDetectorResult, _ redis.Pipeliner) {
	if conditionRun(ctx) != nil {
		return
	}
	result.Policy = LMDetectorPolicy{Reason: "incomplete_evidence"}
	if !lmPolicyEligible(result) {
		return
	}
	cfg, err := s.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	if err != nil {
		result.Policy.Reason = "configuration_unavailable"
		return
	}
	if cfg.engine() != IntelligenceEngineLMDetector {
		result.Policy.Reason = "version_changed"
		return
	}
	if !cfg.Enabled {
		result.Policy.Reason = "configuration_changed"
		return
	}
	current, err := s.accounts.GetByID(ctx, target.Target.AccountID)
	if err != nil || !effectiveIntelligenceAccountEnabled(current, cfg) {
		result.Policy.Reason = "account_disabled"
		return
	}
	targets, err := resolveLMIntelligenceTargets(ctx, s.settings, current, cfg, true, false)
	if err != nil {
		result.Policy.Reason = "bank_unavailable"
		return
	}
	matched := false
	for _, t := range targets {
		if t.Target == target.Target && (!target.Enforce || t.Enforce) && t.UnsupportedReason == "" && t.Rule.ExpectedModelID != "" {
			matched = true
			break
		}
	}
	if !matched {
		result.Policy.Reason = "configuration_changed"
		return
	}
	if err = s.checkIntelligenceRoute(ctx); err != nil {
		result.Policy.Reason = "execution_unavailable"
		return
	}
	if !target.Enforce || target.Rule.EffectiveMode() != IntelligenceModeEnable {
		result.Policy.Reason = "observe_only"
		return
	}
	switch {
	case lmMismatchBlocks(result):
		until := result.CheckedAt.Add(2 * time.Duration(cfg.IntervalMinutes) * time.Minute)
		ttl := time.Until(until)
		if ttl <= 0 {
			result.Policy.Reason = "evidence_expired"
			return
		}
		result.Policy.CooldownUntil = &until
	case result.Comparison.Status == "match" || result.Comparison.Status == "mismatch" && result.Comparison.MismatchAction == "warn":
		// updateLMPolicy applies the mutation together with the round/owner guard.
	default:
		result.Policy.Reason = "prediction_only"
		return
	}
	result.Policy.Applied = true
	result.Policy.Reason = "applied"
}

func (s *OpenAIIntelligenceService) finishLMResult(ctx context.Context, target IntelligenceAccountTarget, raw IntelligenceResult) (IntelligenceResult, bool, string) {
	result := raw.LMDetector
	if result == nil {
		return raw, false, "analysis_failed"
	}
	result.RuleDigest = target.Target.RuleDigest
	result.RequireCompact = target.RequireCompact
	discarded := result.Execution.Status == "discarded" && result.Execution.Reason == "account_rate_limited" && result.Analysis.ValidSamples == 0
	discardReason := "account_rate_limited"
	if discarded {
		if err := s.discardIntelligenceConditionPause(ctx, target); err != nil {
			result.Policy.StorageReason = "condition_cleanup_unconfirmed"
			discardReason = "condition_cleanup_unconfirmed"
		}
	}
	if err := s.checkIntelligenceRoute(ctx); err != nil {
		return raw, false, intelligenceErrorReason(err)
	}
	if discarded {
		return raw, false, discardReason
	}
	result.Policy = LMDetectorPolicy{Reason: "incomplete_evidence"}
	if lmPolicyEligible(result) {
		result.Policy.Reason = "pending"
	}
	recordOnly, _ := ctx.Value(intelligenceManualRecordOnlyKey{}).(string)
	if recordOnly != "" {
		result.Policy.Reason = recordOnly
	}
	recovery := manualIntelligenceRecovery(ctx)
	if recovery != nil && (recovery.PendingSync || len(recovery.Pauses) > 0 && lmPolicyEligible(result) && result.Comparison.Status == "match") {
		result.Policy.StorageReason = intelligenceConditionRecoveryUnconfirmed
	}
	pipe := s.store.client.TxPipeline()
	defer pipe.Discard()
	if err := s.store.saveLM(ctx, target.Target, result, pipe, false); err != nil {
		result.Policy = LMDetectorPolicy{Reason: "storage_error"}
		return raw, false, "storage_error"
	}
	manualMatch := recovery != nil && recovery.Target == target.Target && lmPolicyEligible(result) && result.Comparison.Status == "match"
	if !lmPolicyEligible(result) || recordOnly != "" && !manualMatch {
		return raw, true, result.Execution.Reason
	}
	before, _ := json.Marshal(result)
	policyPipe := s.store.client.TxPipeline()
	defer policyPipe.Discard()
	if conditionRun(ctx) != nil {
		s.applyConditionResult(ctx, target, result)
	} else if recordOnly == "" {
		s.applyLMCooldown(ctx, target, result, policyPipe)
	}
	if manualMatch {
		s.applyManualIntelligenceRecovery(ctx, target, before, result)
		if recordOnly != "" && result.Policy.Applied {
			result.Policy.Reason = recordOnly
		}
	}
	publish := recordOnly == "" && lmPolicyPublishable(result)
	if err := s.store.updateLMPolicy(ctx, target.Target, before, result, policyPipe, publish); err != nil {
		// The database may have confirmed recovery before a later metadata write
		// failed. Preserve that fact; it is not an execution or evidence failure.
		after, _ := json.Marshal(result)
		if result.Policy.Applied && (conditionRun(ctx) != nil || s.store.lmStoredResult(ctx, target.Target, after, true) && s.store.lmPolicyEffectConfirmed(ctx, target.Target, result)) {
			result.Policy.StorageReason = "policy_metadata_error"
			return raw, true, result.Execution.Reason
		}
		pendingSync := result.Policy.StorageReason == intelligenceConditionRecoveryUnconfirmed
		result.Policy = LMDetectorPolicy{Reason: "policy_unconfirmed"}
		if pendingSync {
			result.Policy.StorageReason = intelligenceConditionRecoveryUnconfirmed
		}
		if manualMatch && result.Execution.Reason == "" {
			return raw, true, "policy_unconfirmed"
		}
		return raw, true, result.Execution.Reason
	}
	if manualMatch && !result.Policy.Applied && result.Execution.Reason == "" {
		switch result.Policy.Reason {
		case "policy_unconfirmed", "policy_error", "pause_replaced", "condition_unavailable":
			return raw, true, result.Policy.Reason
		}
	}
	if result.Policy.Reason == "policy_error" && result.Execution.Reason == "" {
		return raw, true, "policy_error"
	}
	return raw, true, result.Execution.Reason
}
func newLMResult(meta lmdetector.Metadata, rule OpenAIIntelligenceDetectionRule, model string, started time.Time, roundID string) *LMDetectorResult {
	return &LMDetectorResult{degradedRuleSelected: rule.degradedRuleSelected, degradedTargetModels: slices.Clone(rule.degradedTargetModels), Engine: IntelligenceEngineLMDetector, RoundID: roundID, CheckedAt: started.UTC(), RequestModel: rule.Model, UpstreamModel: model, ExpectedModelID: rule.ExpectedModelID, Execution: LMDetectorExecution{Status: "running", TotalSamples: 3}, Analysis: LMDetectorAnalysis{Status: "unscorable", Candidates: []LMDetectorCandidate{}}, Comparison: LMDetectorComparison{Status: "unknown"}, Policy: LMDetectorPolicy{Reason: "incomplete_evidence"}, Source: LMDetectorSource{SDKVersion: meta.SDKVersion, EngineCommit: meta.EngineCommit, BankHash: meta.Version, ManifestHash: meta.ManifestSHA256, BuiltAt: fmt.Sprint(meta.BuiltAt), Source: meta.Source}, Samples: []LMDetectorSample{}, RequestParameters: map[string]any{"stream": true, "sample_order": "sequential", "temperature": nil, "seed": nil, "reasoning_effort": nil}}
}
func lmAnalyze(snapshot *lmdetector.Snapshot, outputs []lmdetector.Output, result *LMDetectorResult) {
	result.Analysis = LMDetectorAnalysis{Status: "unscorable", Candidates: []LMDetectorCandidate{}}
	result.Prediction = ""
	result.Comparison = LMDetectorComparison{Status: "unknown"}
	if snapshot == nil {
		return
	}
	analyzed, err := snapshot.AnalyzeWithProbabilities(outputs)
	if err != nil || analyzed == nil {
		return
	}
	result.Analysis.Status = analyzed.Decision
	result.Analysis.ValidSamples = analyzed.UsedOutputs
	result.Analysis.ProbabilityStatus = analyzed.ProbabilityStatus
	topProbability := lmFiniteProbability(analyzed.Probability)
	result.Analysis.Calibrated = analyzed.Decision == "scored" && analyzed.UsedOutputs == 3 && analyzed.ProbabilityStatus == "reference_calibrated" && analyzed.Calibration != nil && topProbability != nil
	probabilitiesAvailable := result.Analysis.Calibrated || (analyzed.Decision == "partial" && (analyzed.UsedOutputs == 1 || analyzed.UsedOutputs == 2) && analyzed.ProbabilityStatus == lmdetector.ProbabilityStatusPartialEstimated && topProbability != nil)
	result.Prediction = analyzed.Prediction
	if analyzed.Decision == "not_model" {
		result.Prediction = ""
		result.Comparison.Status = "unknown"
		return
	}
	if probabilitiesAvailable {
		result.Analysis.Probability = topProbability
	}
	for i, c := range analyzed.Results {
		p := (*float64)(nil)
		if probabilitiesAvailable {
			p = lmFiniteProbability(c.Probability)
		}
		result.Analysis.Candidates = append(result.Analysis.Candidates, LMDetectorCandidate{ModelID: c.Model, ModelName: c.DisplayName, Rank: i + 1, Score: c.Score, Probability: p})
	}
	result.Comparison.Status = "unknown"
	if result.Prediction != "" {
		result.Comparison.Status = "prediction_only"
		if result.ExpectedModelID != "" {
			result.Comparison.Status = "mismatch"
			if result.Prediction == result.ExpectedModelID {
				result.Comparison.Status = "match"
			} else {
				result.Comparison.MismatchAction = "warn"
				if result.degradedRuleSelected && (len(result.degradedTargetModels) == 0 || slices.Contains(result.degradedTargetModels, result.Prediction)) {
					result.Comparison.MismatchAction = "block"
				}
			}
		}
	}
}
func lmFiniteProbability(p *float64) *float64 {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) || *p < 0 || *p > 1 {
		return nil
	}
	v := *p
	return &v
}
