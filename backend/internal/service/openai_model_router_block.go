package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const SettingKeyOpenAIModelRouterBlock = "openai_model_router_block"
const ModelRouterBlockedErrorType = "invalid_response"
const ModelRouterBlockedErrorCode = "model_router"
const maxModelRouterBlockCooldownMinutes = 1440

// OpenAIModelRouterBlockCooldownReason is enforced for every OpenAI account type.
const OpenAIModelRouterBlockCooldownReason = "openai_model_router_block"

type OpenAIModelRouterBlockRule struct {
	RequestModel    string `json:"request_model"`
	ResponseModel   string `json:"response_model"`
	CooldownMinutes int    `json:"cooldown_minutes"`
}

func (r *OpenAIModelRouterBlockRule) UnmarshalJSON(data []byte) error {
	var wire struct {
		RequestModel    string          `json:"request_model"`
		ResponseModel   string          `json:"response_model"`
		CooldownMinutes json.RawMessage `json:"cooldown_minutes"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		return err
	}
	next := OpenAIModelRouterBlockRule{RequestModel: wire.RequestModel, ResponseModel: wire.ResponseModel}
	if len(wire.CooldownMinutes) > 0 {
		var minutes *int
		if err := json.Unmarshal(wire.CooldownMinutes, &minutes); err != nil || minutes == nil || *minutes < 0 || *minutes > maxModelRouterBlockCooldownMinutes {
			return fmt.Errorf("cooldown_minutes must be an integer between 0 and %d", maxModelRouterBlockCooldownMinutes)
		}
		next.CooldownMinutes = *minutes
	}
	*r = next
	return nil
}

type OpenAIModelRouterBlockConfig struct {
	Enabled    bool                         `json:"enabled"`
	Rules      []OpenAIModelRouterBlockRule `json:"rules"`
	parseError error
}

func (c OpenAIModelRouterBlockConfig) MarshalJSON() ([]byte, error) {
	type wireConfig OpenAIModelRouterBlockConfig
	return json.Marshal(wireConfig(c.Clone()))
}

// UnmarshalJSON requires a complete object, including an explicit rules array.
func (c *OpenAIModelRouterBlockConfig) UnmarshalJSON(data []byte) error {
	var wire struct {
		Enabled *bool                         `json:"enabled"`
		Rules   *[]OpenAIModelRouterBlockRule `json:"rules"`
	}
	if !utf8.Valid(data) {
		return fmt.Errorf("%s: invalid UTF-8", SettingKeyOpenAIModelRouterBlock)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		return fmt.Errorf("%s: %w", SettingKeyOpenAIModelRouterBlock, err)
	}
	if wire.Enabled == nil || wire.Rules == nil {
		return fmt.Errorf("%s: enabled and rules are required and must not be null", SettingKeyOpenAIModelRouterBlock)
	}
	next := OpenAIModelRouterBlockConfig{Enabled: *wire.Enabled, Rules: *wire.Rules}
	if err := next.Validate(); err != nil {
		return err
	}
	*c = next
	return nil
}

func (c OpenAIModelRouterBlockConfig) Clone() OpenAIModelRouterBlockConfig {
	c.Rules = append([]OpenAIModelRouterBlockRule{}, c.Rules...)
	return c
}

func (c OpenAIModelRouterBlockConfig) Validate() error {
	if c.parseError != nil {
		return c.parseError
	}
	if len(c.Rules) > 100 {
		return fmt.Errorf("%s: at most 100 rules allowed", SettingKeyOpenAIModelRouterBlock)
	}
	seen := make(map[modelRouterBlockPair]struct{}, len(c.Rules))
	for i, rule := range c.Rules {
		if rule.CooldownMinutes < 0 || rule.CooldownMinutes > maxModelRouterBlockCooldownMinutes {
			return fmt.Errorf("%s: rule %d cooldown_minutes must be between 0 and %d", SettingKeyOpenAIModelRouterBlock, i+1, maxModelRouterBlockCooldownMinutes)
		}
		pair := modelRouterBlockPair{rule.RequestModel, rule.ResponseModel}
		for _, model := range []string{rule.RequestModel, rule.ResponseModel} {
			if len(model) < 1 || len(model) > 256 || !utf8.ValidString(model) || strings.TrimSpace(model) != model || strings.ContainsFunc(model, unicode.IsControl) {
				return fmt.Errorf("%s: rule %d model must contain 1-256 UTF-8 bytes without edge whitespace or control characters", SettingKeyOpenAIModelRouterBlock, i+1)
			}
		}
		if _, ok := seen[pair]; ok {
			return fmt.Errorf("%s: duplicate rule %d", SettingKeyOpenAIModelRouterBlock, i+1)
		}
		seen[pair] = struct{}{}
	}
	return nil
}

// ModelRouterBlockSnapshot owns a private immutable set. Retain it for one request/turn.
type modelRouterBlockPair struct{ requestModel, responseModel string }

type ModelRouterBlockSnapshot struct {
	pairs map[modelRouterBlockPair]time.Duration
}

func CompileOpenAIModelRouterBlock(config OpenAIModelRouterBlockConfig) (*ModelRouterBlockSnapshot, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	snapshot := &ModelRouterBlockSnapshot{}
	if config.Enabled {
		snapshot.pairs = make(map[modelRouterBlockPair]time.Duration, len(config.Rules))
		for _, rule := range config.Clone().Rules {
			cooldown := time.Duration(rule.CooldownMinutes) * time.Minute
			snapshot.pairs[modelRouterBlockPair{rule.RequestModel, rule.ResponseModel}] = cooldown
		}
	}
	return snapshot, nil
}

// Matches compares the final outbound request model with the original upstream
// response model. Call only for OpenAI upstreams, before rewriting model fields.
func (s *ModelRouterBlockSnapshot) Matches(requestModel, responseModel string) bool {
	if s == nil || requestModel == "" || responseModel == "" {
		return false
	}
	_, ok := s.pairs[modelRouterBlockPair{requestModel, responseModel}]
	return ok
}

func (s *ModelRouterBlockSnapshot) Check(requestModel, responseModel, requestID, responseID string) error {
	if !s.Matches(requestModel, responseModel) {
		return nil
	}
	return &ModelRouterBlockedError{RequestModel: requestModel, ResponseModel: responseModel, RequestID: requestID, ResponseID: responseID, cooldown: s.pairs[modelRouterBlockPair{requestModel, responseModel}]}
}

type ModelRouterBlockedError struct {
	RequestModel  string
	ResponseModel string
	RequestID     string
	ResponseID    string
	cooldown      time.Duration
}

func (e *ModelRouterBlockedError) Error() string {
	return fmt.Sprintf("请求模型 %s 被上游路由至 %s，命中模型路由阻断规则。为避免使用非预期模型，本次请求已终止。", e.RequestModel, e.ResponseModel)
}

// ExtractOpenAIRawResponseModel reads only the caller-selected protocol location.
// responseEvent=true selects response.model (Responses SSE/WS); false selects
// model (Responses JSON, Chat chunks/JSON, Embeddings, Images JSON).
// Pass a complete decoded SSE data payload, not the SSE framing. No normalization
// or recursive lookup is performed; image tool/output models are never consulted.
func ExtractOpenAIRawResponseModel(payload []byte, responseEvent bool) (string, bool) {
	var object map[string]json.RawMessage
	if json.Unmarshal(payload, &object) != nil {
		return "", false
	}
	if responseEvent {
		var nested map[string]json.RawMessage
		if json.Unmarshal(object["response"], &nested) != nil {
			return "", false
		}
		object = nested
	}
	var model string
	if json.Unmarshal(object["model"], &model) != nil || model == "" {
		return "", false
	}
	return model, true
}
