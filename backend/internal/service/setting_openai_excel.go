package service

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// OpenAIExcelSettings is a per-request snapshot of Excel channel settings.
type OpenAIExcelSettings struct {
	ConfigUnavailable       bool `json:"-"` // Storage failed before a trusted Excel settings snapshot was available.
	ToolTransport           OpenAIExcelToolTransportConfig
	JSONRawFields           OpenAIExcelJSONRawFieldsConfig
	ToolFilter              OpenAIExcelToolFilterConfig
	ProtocolRepairEnabled   bool
	CaptureTextEnabled      bool
	CaptureImageEnabled     bool
	FastBillingEnabled      bool
	FastBillingModels       []string
	RetryIntervals          []int
	RetryStatusCodes        []int
	RetrySSEErrorCodes      []string
	TempUnschedulableRules  []TempUnschedulableRule
	BlankDeltaThreshold     int
	BlankDeltaAction        string
	FreeModels              []string
	PaidModels              []string
	ContextCompactThreshold int
}

// OpenAIExcelTempUnschedulableRulesInput preserves required JSON fields at the settings boundary.
type OpenAIExcelTempUnschedulableRulesInput []TempUnschedulableRule

func (rules *OpenAIExcelTempUnschedulableRulesInput) UnmarshalJSON(data []byte) error {
	var entries []json.RawMessage
	if err := json.Unmarshal(data, &entries); err != nil {
		return err
	}
	if entries == nil {
		*rules = nil
		return nil
	}
	parsed := make([]TempUnschedulableRule, len(entries))
	for i, entry := range entries {
		var decoded struct {
			TempUnschedulableRule
			ErrorCode *int `json:"error_code"`
		}
		if err := json.Unmarshal(entry, &decoded); err != nil {
			return err
		}
		if decoded.ErrorCode == nil {
			return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel temporary unschedulable rules require an explicit integer error code")
		}
		parsed[i] = decoded.TempUnschedulableRule
		parsed[i].ErrorCode = *decoded.ErrorCode
	}
	*rules = parsed
	return nil
}

func defaultOpenAIExcelSettings() OpenAIExcelSettings {
	return OpenAIExcelSettings{
		ToolTransport:           DefaultOpenAIExcelToolTransportConfig(),
		JSONRawFields:           DefaultOpenAIExcelJSONRawFieldsConfig(),
		ToolFilter:              DefaultOpenAIExcelToolFilterConfig(),
		ProtocolRepairEnabled:   false,
		FastBillingModels:       []string{},
		RetryIntervals:          []int{},
		RetryStatusCodes:        []int{429},
		RetrySSEErrorCodes:      []string{"rate_limit_exceeded"},
		TempUnschedulableRules:  []TempUnschedulableRule{},
		BlankDeltaThreshold:     10,
		BlankDeltaAction:        "complete_tools",
		FreeModels:              []string{"gpt-5.6-luna", "gpt-6-luna"},
		PaidModels:              []string{"gpt-5.6-luna", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-6-astra", "gpt-6-luna", "gpt-6-sol", "gpt-6.1-sol"},
		ContextCompactThreshold: 918000,
	}
}

func (s OpenAIExcelSettings) Validate() error {
	if err := s.ToolTransport.Validate(); err != nil {
		return err
	}
	if err := s.JSONRawFields.Validate(); err != nil {
		return err
	}
	if err := s.ToolFilter.Validate(); err != nil {
		return err
	}
	if s.ContextCompactThreshold < 1 {
		return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel context compact threshold must be a positive integer")
	}
	for _, models := range [][]string{s.FreeModels, s.PaidModels, s.FastBillingModels} {
		for _, model := range models {
			if strings.TrimSpace(model) == "" {
				return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel model names must not be blank")
			}
		}
	}
	if len(s.RetryIntervals) > 10 {
		return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel retry intervals must contain at most 10 entries")
	}
	for _, interval := range s.RetryIntervals {
		if interval < 1 || interval > 300 {
			return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel retry intervals must be between 1 and 300 seconds")
		}
	}
	if len(s.RetryStatusCodes) > 20 {
		return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel retry status codes must contain at most 20 entries")
	}
	for _, code := range s.RetryStatusCodes {
		if code < 400 || code > 599 {
			return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel retry status codes must be between 400 and 599")
		}
	}
	if len(s.RetrySSEErrorCodes) > 20 {
		return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel retry SSE error codes must contain at most 20 entries")
	}
	for _, code := range s.RetrySSEErrorCodes {
		if length := utf8.RuneCountInString(strings.TrimSpace(code)); length < 1 || length > 128 {
			return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel retry SSE error codes must contain between 1 and 128 characters")
		}
	}
	for _, rule := range s.TempUnschedulableRules {
		if rule.ErrorCode < 0 || (rule.ErrorCode != 0 && (rule.ErrorCode < 100 || rule.ErrorCode > 599)) {
			return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel temporary unschedulable error codes must be 0 or between 100 and 599")
		}
		if rule.DurationMinutes <= 0 || int64(rule.DurationMinutes) > (1<<63-1)/int64(time.Minute) {
			return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel temporary unschedulable durations must be positive minutes within the supported duration range")
		}
		if rule.Scope != "" && rule.Scope != TempUnschedScopeAccount && rule.Scope != TempUnschedScopeModel {
			return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel temporary unschedulable scope must be empty, account or model")
		}
	}
	if s.BlankDeltaThreshold < 1 || s.BlankDeltaThreshold > 10000 {
		return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel blank delta threshold must be between 1 and 10000")
	}
	if s.BlankDeltaAction != "error" && s.BlankDeltaAction != "complete_tools" {
		return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel blank delta action must be error or complete_tools")
	}
	return nil
}

// Normalize only after validation: invalid entries must never be silently dropped.
func (s *OpenAIExcelSettings) normalizeRetryConditions() {
	statuses := make([]int, 0, len(s.RetryStatusCodes))
	seenStatuses := make(map[int]struct{}, len(s.RetryStatusCodes))
	for _, code := range s.RetryStatusCodes {
		if _, exists := seenStatuses[code]; !exists {
			seenStatuses[code] = struct{}{}
			statuses = append(statuses, code)
		}
	}
	s.RetryStatusCodes = statuses
	codes := make([]string, 0, len(s.RetrySSEErrorCodes))
	seenCodes := make(map[string]struct{}, len(s.RetrySSEErrorCodes))
	for _, code := range s.RetrySSEErrorCodes {
		code = strings.TrimSpace(code)
		if _, exists := seenCodes[code]; !exists {
			seenCodes[code] = struct{}{}
			codes = append(codes, code)
		}
	}
	s.RetrySSEErrorCodes = codes
}

func cloneOpenAIExcelTempUnschedulableRules(rules []TempUnschedulableRule) []TempUnschedulableRule {
	cloned := make([]TempUnschedulableRule, len(rules))
	for i, rule := range rules {
		cloned[i] = rule
		cloned[i].Keywords = append([]string{}, rule.Keywords...)
	}
	return cloned
}

func openAIExcelSettingsFromSystem(settings *SystemSettings) OpenAIExcelSettings {
	result := defaultOpenAIExcelSettings()
	result.CaptureTextEnabled = settings.OpenAIExcelCaptureTextEnabled
	result.CaptureImageEnabled = settings.OpenAIExcelCaptureImageEnabled
	if settings.OpenAIExcelToolTransport != nil {
		result.ToolTransport = settings.OpenAIExcelToolTransport.Clone()
	}
	if settings.OpenAIExcelJSONRawFields != nil {
		result.JSONRawFields = settings.OpenAIExcelJSONRawFields.Clone()
	}
	if settings.OpenAIExcelToolFilter != nil {
		result.ToolFilter = settings.OpenAIExcelToolFilter.Clone()
	}
	if settings.OpenAIExcelProtocolRepairEnabled != nil {
		result.ProtocolRepairEnabled = *settings.OpenAIExcelProtocolRepairEnabled
	}
	result.TempUnschedulableRules = cloneOpenAIExcelTempUnschedulableRules(settings.OpenAIExcelTempUnschedulableRules)
	result.FastBillingEnabled = settings.OpenAIExcelFastBillingEnabled
	result.FastBillingModels = append([]string{}, settings.OpenAIExcelFastBillingModels...)
	if settings.OpenAIExcelFreeModels != nil {
		result.FreeModels = append([]string{}, settings.OpenAIExcelFreeModels...)
	}
	if settings.OpenAIExcelPaidModels != nil {
		result.PaidModels = append([]string{}, settings.OpenAIExcelPaidModels...)
	}
	if settings.OpenAIExcelContextCompactThreshold != 0 {
		result.ContextCompactThreshold = settings.OpenAIExcelContextCompactThreshold
	}
	if settings.OpenAIExcelRetryIntervals != nil {
		result.RetryIntervals = append([]int{}, settings.OpenAIExcelRetryIntervals...)
	}
	if settings.OpenAIExcelRetryStatusCodes != nil {
		result.RetryStatusCodes = append([]int{}, settings.OpenAIExcelRetryStatusCodes...)
	}
	if settings.OpenAIExcelRetrySSEErrorCodes != nil {
		result.RetrySSEErrorCodes = append([]string{}, settings.OpenAIExcelRetrySSEErrorCodes...)
	}
	if settings.OpenAIExcelBlankDeltaThreshold != 0 {
		result.BlankDeltaThreshold = settings.OpenAIExcelBlankDeltaThreshold
	}
	if settings.OpenAIExcelBlankDeltaAction != "" {
		result.BlankDeltaAction = settings.OpenAIExcelBlankDeltaAction
	}
	return result
}

func parseOpenAIExcelSettings(values map[string]string) OpenAIExcelSettings {
	result := defaultOpenAIExcelSettings()
	result.ProtocolRepairEnabled = values[SettingKeyOpenAIExcelProtocolRepairEnabled] == "true"
	result.CaptureTextEnabled = values[SettingKeyOpenAIExcelCaptureTextEnabled] == "true"
	result.CaptureImageEnabled = values[SettingKeyOpenAIExcelCaptureImageEnabled] == "true"
	result.FastBillingEnabled = values[SettingKeyOpenAIExcelFastBillingEnabled] == "true"
	for key, target := range map[string]*[]string{SettingKeyOpenAIExcelFastBillingModels: &result.FastBillingModels, SettingKeyOpenAIExcelFreeModels: &result.FreeModels, SettingKeyOpenAIExcelPaidModels: &result.PaidModels} {
		var models []string
		if json.Unmarshal([]byte(values[key]), &models) == nil && models != nil {
			*target = normalizeOpenAIModelIDs(models)
		}
	}
	if threshold := parseIntSettingOrDefault(values, SettingKeyOpenAIExcelContextCompactThreshold, result.ContextCompactThreshold); threshold > 0 {
		result.ContextCompactThreshold = threshold
	}
	var intervals []int
	if json.Unmarshal([]byte(values[SettingKeyOpenAIExcelRetryIntervals]), &intervals) == nil && intervals != nil {
		candidate := result
		candidate.RetryIntervals = intervals
		if candidate.Validate() == nil {
			result.RetryIntervals = append([]int{}, intervals...)
		}
	}
	var statuses []int
	if json.Unmarshal([]byte(values[SettingKeyOpenAIExcelRetryStatusCodes]), &statuses) == nil && statuses != nil {
		candidate := result
		candidate.RetryStatusCodes = statuses
		if candidate.Validate() == nil {
			result.RetryStatusCodes = statuses
		}
	}
	var codes []string
	if json.Unmarshal([]byte(values[SettingKeyOpenAIExcelRetrySSEErrorCodes]), &codes) == nil && codes != nil {
		candidate := result
		candidate.RetrySSEErrorCodes = codes
		if candidate.Validate() == nil {
			result.RetrySSEErrorCodes = codes
		}
	}
	var rules OpenAIExcelTempUnschedulableRulesInput
	if json.Unmarshal([]byte(values[SettingKeyOpenAIExcelTempUnschedulableRules]), &rules) == nil && rules != nil {
		candidate := result
		candidate.TempUnschedulableRules = rules
		if candidate.Validate() == nil {
			result.TempUnschedulableRules = cloneOpenAIExcelTempUnschedulableRules(rules)
		}
	}
	result.normalizeRetryConditions()
	threshold := parseIntSettingOrDefault(values, SettingKeyOpenAIExcelBlankDeltaThreshold, result.BlankDeltaThreshold)
	if threshold >= 1 && threshold <= 10000 {
		result.BlankDeltaThreshold = threshold
	}
	if action := values[SettingKeyOpenAIExcelBlankDeltaAction]; action == "error" || action == "complete_tools" {
		result.BlankDeltaAction = action
	}
	// Preserve corrupt protocol configuration for the request boundary to reject.
	result.ToolTransport = parseOpenAIExcelToolTransport(values)
	result.JSONRawFields = parseOpenAIExcelJSONRawFields(values)
	result.ToolFilter = parseOpenAIExcelToolFilter(values)
	return result
}

func appendOpenAIExcelSettingsUpdates(updates map[string]string, settings *SystemSettings) error {
	excel := openAIExcelSettingsFromSystem(settings)
	// A loaded snapshot is not update presence. Ignore its protocol value when
	// validating unrelated settings, including a corrupt value awaiting repair.
	if !settings.OpenAIExcelToolTransportSet {
		excel.ToolTransport = DefaultOpenAIExcelToolTransportConfig()
	}
	if !settings.OpenAIExcelJSONRawFieldsSet {
		excel.JSONRawFields = DefaultOpenAIExcelJSONRawFieldsConfig()
	}
	if !settings.OpenAIExcelToolFilterSet {
		excel.ToolFilter = DefaultOpenAIExcelToolFilterConfig()
	}
	if err := excel.Validate(); err != nil {
		return err
	}
	excel.normalizeRetryConditions()
	if settings.OpenAIExcelToolTransportSet {
		value := excel.ToolTransport.Clone()
		settings.OpenAIExcelToolTransport = &value
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		updates[SettingKeyOpenAIExcelToolTransport] = string(encoded)
	}
	if settings.OpenAIExcelJSONRawFieldsSet {
		value := excel.JSONRawFields.Clone()
		settings.OpenAIExcelJSONRawFields = &value
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		updates[SettingKeyOpenAIExcelJSONRawFields] = string(encoded)
	}
	if settings.OpenAIExcelToolFilterSet {
		value := excel.ToolFilter.Clone()
		value.Names, _ = normalizeOpenAIExcelToolFilterNames(value.Names)
		settings.OpenAIExcelToolFilter = &value
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		updates[SettingKeyOpenAIExcelToolFilter] = string(encoded)
	}
	if settings.OpenAIExcelProtocolRepairEnabled != nil {
		updates[SettingKeyOpenAIExcelProtocolRepairEnabled] = fmtBool(excel.ProtocolRepairEnabled)
	}
	// Loaded/API snapshots carry a non-nil model list, including an empty list.
	// A zero-value service update must leave the existing billing policy intact.
	if settings.OpenAIExcelFastBillingEnabled || settings.OpenAIExcelFastBillingModels != nil {
		updates[SettingKeyOpenAIExcelFastBillingEnabled] = fmtBool(excel.FastBillingEnabled)
	}
	if settings.OpenAIExcelFastBillingModels != nil {
		settings.OpenAIExcelFastBillingModels = normalizeOpenAIModelIDs(excel.FastBillingModels)
		encoded, _ := json.Marshal(settings.OpenAIExcelFastBillingModels)
		updates[SettingKeyOpenAIExcelFastBillingModels] = string(encoded)
	}
	if settings.OpenAIExcelFreeModels != nil {
		settings.OpenAIExcelFreeModels = normalizeOpenAIModelIDs(excel.FreeModels)
		encoded, _ := json.Marshal(settings.OpenAIExcelFreeModels)
		updates[SettingKeyOpenAIExcelFreeModels] = string(encoded)
	}
	if settings.OpenAIExcelPaidModels != nil {
		settings.OpenAIExcelPaidModels = normalizeOpenAIModelIDs(excel.PaidModels)
		encoded, _ := json.Marshal(settings.OpenAIExcelPaidModels)
		updates[SettingKeyOpenAIExcelPaidModels] = string(encoded)
	}
	if settings.OpenAIExcelContextCompactThreshold != 0 {
		updates[SettingKeyOpenAIExcelContextCompactThreshold] = fmtInt(excel.ContextCompactThreshold)
	}
	// Nil means omitted; a non-nil empty slice explicitly clears the policy.
	if settings.OpenAIExcelTempUnschedulableRules != nil {
		settings.OpenAIExcelTempUnschedulableRules = cloneOpenAIExcelTempUnschedulableRules(excel.TempUnschedulableRules)
		encoded, _ := json.Marshal(settings.OpenAIExcelTempUnschedulableRules)
		updates[SettingKeyOpenAIExcelTempUnschedulableRules] = string(encoded)
	}
	if settings.OpenAIExcelRetryIntervals != nil {
		encoded, _ := json.Marshal(excel.RetryIntervals)
		updates[SettingKeyOpenAIExcelRetryIntervals] = string(encoded)
	}
	if settings.OpenAIExcelRetryStatusCodes != nil {
		settings.OpenAIExcelRetryStatusCodes = excel.RetryStatusCodes
		encoded, _ := json.Marshal(excel.RetryStatusCodes)
		updates[SettingKeyOpenAIExcelRetryStatusCodes] = string(encoded)
	}
	if settings.OpenAIExcelRetrySSEErrorCodes != nil {
		settings.OpenAIExcelRetrySSEErrorCodes = excel.RetrySSEErrorCodes
		encoded, _ := json.Marshal(excel.RetrySSEErrorCodes)
		updates[SettingKeyOpenAIExcelRetrySSEErrorCodes] = string(encoded)
	}
	if settings.OpenAIExcelBlankDeltaThreshold != 0 {
		updates[SettingKeyOpenAIExcelBlankDeltaThreshold] = fmtInt(excel.BlankDeltaThreshold)
	}
	if settings.OpenAIExcelBlankDeltaAction != "" {
		updates[SettingKeyOpenAIExcelBlankDeltaAction] = excel.BlankDeltaAction
	}
	return nil
}

// UpdateOpenAIExcelModelList persists one tier without a settings read/modify/write.
func (s *SettingService) UpdateOpenAIExcelModelList(ctx context.Context, tier string, models []string) error {
	key := SettingKeyOpenAIExcelFreeModels
	switch tier {
	case "free":
	case "paid":
		key = SettingKeyOpenAIExcelPaidModels
	default:
		return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "tier must be free or paid")
	}
	if s == nil || s.settingRepo == nil {
		return infraerrors.InternalServer("OPENAI_EXCEL_CONFIG", "Excel settings are not configured")
	}
	if len(models) == 0 {
		return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel model list must not be empty")
	}
	for _, model := range models {
		if !validExcelModelID(model) {
			return infraerrors.BadRequest("OPENAI_EXCEL_INVALID", "Excel model ID is invalid")
		}
	}
	encoded, err := json.Marshal(normalizeOpenAIModelIDs(models))
	if err != nil {
		return err
	}
	if err := s.settingRepo.SetMultiple(ctx, map[string]string{key: string(encoded)}); err != nil {
		return err
	}
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	s.triggerOnUpdate()
	return nil
}

// GetOpenAIExcelCaptureSettings reads the two gates from one gateway snapshot.
func (s *SettingService) GetOpenAIExcelCaptureSettings(ctx context.Context) (textEnabled, imageEnabled bool) {
	if s == nil || s.settingRepo == nil {
		return false, false
	}
	if cached, ok := gatewayForwardingCache.Load().(*cachedGatewayForwardingSettings); ok && cached != nil && time.Now().UnixNano() < cached.expiresAt {
		return cached.openAIExcel.CaptureTextEnabled, cached.openAIExcel.CaptureImageEnabled
	}
	settings := s.getGatewayForwardingSettings(ctx).openAIExcel
	return settings.CaptureTextEnabled, settings.CaptureImageEnabled
}

// Publish the committed keys as the fallback if the next batch read fails.
func (s *SettingService) refreshOpenAIExcelCaptureAfterWrite(previous *SystemSettings, updates map[string]string) {
	textEnabled, hasText := updates[SettingKeyOpenAIExcelCaptureTextEnabled]
	imageEnabled, hasImage := updates[SettingKeyOpenAIExcelCaptureImageEnabled]
	for {
		loaded := gatewayForwardingCache.Load()
		cached, _ := loaded.(*cachedGatewayForwardingSettings)
		next := cachedGatewayForwardingSettings{openAIExcel: defaultOpenAIExcelSettings()}
		if cached != nil {
			next = *cached
		} else {
			next.openAIExcel.ConfigUnavailable = true
			next.openAIExcel.CaptureTextEnabled = previous.OpenAIExcelCaptureTextEnabled
			next.openAIExcel.CaptureImageEnabled = previous.OpenAIExcelCaptureImageEnabled
		}
		next.expiresAt = 0
		if hasText {
			next.openAIExcel.CaptureTextEnabled = textEnabled == "true"
		}
		if hasImage {
			next.openAIExcel.CaptureImageEnabled = imageEnabled == "true"
		}
		if gatewayForwardingCache.CompareAndSwap(loaded, &next) {
			return
		}
	}
}

func (s *SettingService) GetOpenAIExcelSettings(ctx context.Context) OpenAIExcelSettings {
	result := s.getGatewayForwardingSettings(ctx).openAIExcel
	result.ToolTransport = result.ToolTransport.Clone()
	result.JSONRawFields = result.JSONRawFields.Clone()
	result.ToolFilter = result.ToolFilter.Clone()
	result.FastBillingModels = append([]string{}, result.FastBillingModels...)
	result.RetryIntervals = append([]int{}, result.RetryIntervals...)
	result.RetryStatusCodes = append([]int{}, result.RetryStatusCodes...)
	result.RetrySSEErrorCodes = append([]string{}, result.RetrySSEErrorCodes...)
	result.TempUnschedulableRules = cloneOpenAIExcelTempUnschedulableRules(result.TempUnschedulableRules)
	result.FreeModels = append([]string{}, result.FreeModels...)
	result.PaidModels = append([]string{}, result.PaidModels...)
	return result
}
