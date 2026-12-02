package service

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

const IntelligenceResultTTL = 14 * 24 * time.Hour

type IntelligenceUsage struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	TotalTokens  int64 `json:"total_tokens"`
}

type IntelligenceModel struct {
	LinkedSources          []IntelligenceLinkedSource `json:"linked_sources,omitempty"`
	LMHistory              []LMDetectorResult         `json:"history"`
	Latest                 *LMDetectorResult          `json:"latest,omitempty"`
	LatestAttempt          *LMDetectorResult          `json:"latest_attempt,omitempty"`
	LatestAvailable        bool                       `json:"latest_available"`
	LatestAttemptAvailable bool                       `json:"latest_attempt_available"`
	EvidenceKey            string                     `json:"evidence_key,omitempty"`
	UpstreamModel          string                     `json:"upstream_model,omitempty"`
	MappingWarning         string                     `json:"mapping_warning,omitempty"`
	TaskID                 string                     `json:"task_id,omitempty"`
	TaskSource             string                     `json:"task_source,omitempty"`
	TaskRequestModel       string                     `json:"task_request_model,omitempty"`
	TaskUpstreamModel      string                     `json:"task_upstream_model,omitempty"`
	Running                bool                       `json:"running"`
	RunningUntil           *time.Time                 `json:"running_until,omitempty"`
	Mode                   string                     `json:"mode,omitempty"`
	RequireCompact         bool                       `json:"require_compact"`
	ExpectedModelID        string                     `json:"expected_model_id,omitempty"`
	RequestModel           string                     `json:"request_model,omitempty"`
	Model                  string                     `json:"model"`
	SchedulingState        string                     `json:"scheduling_state"`
	Blocked                bool                       `json:"blocked"`
	CooldownUntil          *time.Time                 `json:"cooldown_until,omitempty"`
	CooldownReason         string                     `json:"cooldown_reason,omitempty"`
	LastAttemptAt          time.Time                  `json:"last_attempt_at,omitzero"`
	PausedReason           string                     `json:"paused_reason,omitempty"`
}

type IntelligenceStatus struct {
	Engine               string              `json:"engine"`
	HistoryAvailable     bool                `json:"history_available"`
	RuntimeAvailable     bool                `json:"runtime_available"`
	Mode                 string              `json:"mode"`
	ModeValid            bool                `json:"mode_valid"`
	GlobalEnabled        bool                `json:"global_enabled"`
	GlobalDefaultEnabled bool                `json:"global_default_enabled"`
	Enabled              bool                `json:"enabled"`
	Applicable           bool                `json:"applicable"`
	HistoryCount         int                 `json:"history_count"`
	Models               []IntelligenceModel `json:"models"`
	// Request-side IDs/patterns let clients retain archive facts without reviving
	// capabilities removed while the archive is unavailable.
	SupportedModels []string `json:"supported_models"`
}
type IntelligenceTarget struct {
	Engine        string `json:",omitempty"`
	LinkedGroupID string `json:",omitempty"`
	// Empty overrides retain the serialized identity of same-name evidence.
	ExpectedModelID           string `json:",omitempty"`
	PredictionOnly            bool   `json:",omitempty"`
	RequestModel              string
	AccountID                 int64
	Model                     string
	RuleDigest                string
	GlobalVersion             string
	AccountActivationRevision string
	BankHash                  string
	BankActivationRevision    string
	Identity                  string
	Compact                   bool
}
type IntelligenceStore struct {
	lmBank   *lmDetectorBank
	client   redis.UniversalClient
	accounts AccountRepository
}

func NewIntelligenceStore(client redis.UniversalClient) *IntelligenceStore {
	return &IntelligenceStore{client: client}
}
func IntelligenceResultKey(t IntelligenceTarget) string {
	if t.Engine == "" {
		t.Engine = IntelligenceEngineLMDetector
	}
	namespace, _ := json.Marshal(t)
	return fmt.Sprintf("%sresult:%d:%s", intelligencePrefix(t.Engine), t.AccountID, intelligenceHash(namespace))
}

func (t IntelligenceTarget) expectedModelID() string {
	if t.PredictionOnly {
		return ""
	}
	if t.ExpectedModelID != "" {
		return t.ExpectedModelID
	}
	return t.RequestModel
}
