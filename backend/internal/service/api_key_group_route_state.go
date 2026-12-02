package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"unicode"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	GroupFailureCodeDisabled            = "GROUP_DISABLED"
	GroupFailureCodeNotAllowed          = "GROUP_NOT_ALLOWED"
	GroupFailureCodeInsufficientBalance = "INSUFFICIENT_BALANCE"
	GroupFailureCodeSubscriptionExpired = "SUBSCRIPTION_EXPIRED"
	GroupFailureCodeSubscriptionInvalid = "SUBSCRIPTION_INVALID"
	GroupFailureCodeSubscriptionMissing = "SUBSCRIPTION_NOT_FOUND"
	GroupFailureCodeSubscriptionSuspend = "SUBSCRIPTION_SUSPENDED"
	GroupFailureCodeUsageLimitExceeded  = "USAGE_LIMIT_EXCEEDED"
	GroupFailureCodeNoAvailableAccounts = "NO_AVAILABLE_ACCOUNTS"
	GroupFailureCodeRequestNotSupported = "GROUP_REQUEST_NOT_SUPPORTED"
	GroupFailureCodeServiceUnavailable  = "GROUP_SERVICE_UNAVAILABLE"

	GroupFailurePhaseSelector = "selector"
	GroupFailurePhaseHandler  = "handler"
)

var ErrGroupRequestNotSupported = errors.New("group request not supported")

// These causes preserve compatibility retry behavior while identifying the
// capability that was actually checked.
var ErrGroupModelNotSupported = fmt.Errorf("group model not supported: %w", ErrGroupRequestNotSupported)
var ErrGroupEndpointNotSupported = fmt.Errorf("group endpoint not supported: %w", ErrGroupRequestNotSupported)
var ErrGroupImageNotSupported = fmt.Errorf("group image generation not supported: %w", ErrGroupRequestNotSupported)

func APIKeyGroupCompatibilityMessage(err error) string {
	switch {
	case errors.Is(err, ErrGroupModelNotSupported), ChannelModelRestrictionClientMessage(err) != "":
		return "不支持当前模型"
	case errors.Is(err, ErrGroupEndpointNotSupported):
		return "不支持当前接口"
	case errors.Is(err, ErrGroupImageNotSupported):
		return "不支持当前图片能力"
	}
	if reason, _, ok := OpenAIAccountSelectionFailure(err); ok {
		switch reason {
		case OpenAISelectionFailureReasonEndpointIncompatible:
			return "不支持当前接口"
		case OpenAISelectionFailureReasonModelUnsupported, OpenAISelectionFailureReasonChannelModelRestricted:
			return "不支持当前模型"
		case OpenAISelectionFailureReasonImageCapabilityMismatch:
			return "不支持当前图片能力"
		}
	}
	return "不支持当前接口或模型"
}

// IsAPIKeyGroupRequestCompatibilityError identifies request/interface/model
// incompatibilities that should only make a multi-group candidate ineligible.
// They retain their original skipped semantics for HTTP and billing classification.
func IsAPIKeyGroupRequestCompatibilityError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrGroupRequestNotSupported) || ChannelModelRestrictionClientMessage(err) != "" {
		return true
	}
	if reason, _, ok := OpenAIAccountSelectionFailure(err); ok {
		switch reason {
		case OpenAISelectionFailureReasonEndpointIncompatible,
			OpenAISelectionFailureReasonModelUnsupported,
			OpenAISelectionFailureReasonChannelModelRestricted,
			OpenAISelectionFailureReasonImageCapabilityMismatch:
			return true
		}
	}
	return false
}

type APIKeyGroupFailure struct {
	GroupID   int64  `json:"group_id"`
	GroupName string `json:"group_name"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Phase     string `json:"-"`
	Cause     error  `json:"-"`
}

type APIKeyGroupRouteStatus struct {
	Group             *Group
	SortOrder         int
	EntryIndex        int
	Selection         *APIKeyGroupSelection
	Failure           *APIKeyGroupFailure
	BalanceCovered    bool
	Skipped           bool
	PreselectedBypass bool
}

type APIKeyGroupRouteState struct {
	mu                  sync.RWMutex
	Statuses            []*APIKeyGroupRouteStatus
	selectionEntry      map[*APIKeyGroupSelection]int
	balanceFailureIndex int
}

func NewAPIKeyGroupRouteState(groups []*Group) *APIKeyGroupRouteState {
	state := &APIKeyGroupRouteState{
		selectionEntry:      make(map[*APIKeyGroupSelection]int),
		balanceFailureIndex: -1,
	}
	for entryIndex, group := range groups {
		if group == nil {
			continue
		}
		state.Statuses = append(state.Statuses, &APIKeyGroupRouteStatus{
			Group:      group,
			SortOrder:  entryIndex,
			EntryIndex: entryIndex,
		})
	}
	return state
}

func (s *APIKeyGroupRouteState) SetSelection(selection *APIKeyGroupSelection) {
	if s == nil || selection == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	status := s.uniqueStatusForSelectionLocked(selection)
	if status == nil {
		return
	}
	s.setSelectionLocked(status, selection)
}

func (s *APIKeyGroupRouteState) SetSelectionAt(entryIndex int, selection *APIKeyGroupSelection) {
	if s == nil || selection == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	status := s.statusByEntryIndexLocked(entryIndex)
	if status == nil {
		return
	}
	s.setSelectionLocked(status, selection)
}

func (s *APIKeyGroupRouteState) setSelectionLocked(status *APIKeyGroupRouteStatus, selection *APIKeyGroupSelection) {
	if status == nil || selection == nil {
		return
	}
	if selection.Group != nil {
		status.Group = selection.Group
	}
	status.SortOrder = selection.SortOrder
	status.Selection = selection
	status.Failure = nil
	status.BalanceCovered = false
	status.Skipped = false
	status.PreselectedBypass = false
	s.selectionEntry[selection] = status.EntryIndex
}

func (s *APIKeyGroupRouteState) RecordFailure(entryIndex int, phase, code, message string, cause error) bool {
	return s.recordFailureAt(entryIndex, phase, code, message, cause)
}

// SkipFailure marks a route entry as ineligible for the current request without
// exposing the compatibility reason to the client. This is intentionally
// separate from RecordFailure so real availability and billing failures remain
// visible in the final multi-group summary.
func (s *APIKeyGroupRouteState) SkipFailure(entryIndex int) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	status := s.statusByEntryIndexLocked(entryIndex)
	if status == nil || status.Group == nil || status.Failure != nil {
		return false
	}
	status.BalanceCovered = false
	status.Skipped = true
	return true
}

func (s *APIKeyGroupRouteState) SkipSelectionFailure(selection *APIKeyGroupSelection) bool {
	if s == nil || selection == nil {
		return false
	}
	s.mu.RLock()
	entryIndex, ok := s.selectionEntry[selection]
	s.mu.RUnlock()
	if !ok {
		s.mu.Lock()
		status := s.uniqueStatusForSelectionLocked(selection)
		if status != nil {
			entryIndex = status.EntryIndex
			s.selectionEntry[selection] = entryIndex
			ok = true
		}
		s.mu.Unlock()
	}
	if !ok {
		return false
	}
	return s.SkipFailure(entryIndex)
}

func (s *APIKeyGroupRouteState) RecordSelectionFailure(selection *APIKeyGroupSelection, phase, code, message string, cause error) bool {
	if s == nil || selection == nil {
		return false
	}
	s.mu.RLock()
	entryIndex, ok := s.selectionEntry[selection]
	s.mu.RUnlock()
	if !ok {
		s.mu.Lock()
		status := s.uniqueStatusForSelectionLocked(selection)
		if status != nil {
			entryIndex = status.EntryIndex
			s.selectionEntry[selection] = entryIndex
			ok = true
		}
		s.mu.Unlock()
	}
	if !ok {
		return false
	}
	return s.recordFailureAt(entryIndex, phase, code, message, cause)
}

func (s *APIKeyGroupRouteState) recordFailureAt(entryIndex int, phase, code, message string, cause error) bool {
	if s == nil {
		return false
	}
	code, message = stableAPIKeyGroupFailure(code, message, cause)
	s.mu.Lock()
	defer s.mu.Unlock()
	status := s.statusByEntryIndexLocked(entryIndex)
	if status == nil || status.Group == nil {
		return false
	}
	if code == GroupFailureCodeInsufficientBalance {
		if s.balanceFailureIndex >= 0 && s.balanceFailureIndex != entryIndex {
			status.Failure = nil
			status.BalanceCovered = true
			status.Skipped = false
			return false
		}
		s.balanceFailureIndex = entryIndex
	}
	status.BalanceCovered = false
	status.PreselectedBypass = false
	// Compatibility entries used to be skipped entirely. Making their reason
	// public must not turn a previous 403/429 classification into a 503.
	status.Skipped = IsAPIKeyGroupRequestCompatibilityError(cause)
	status.Failure = &APIKeyGroupFailure{
		GroupID:   status.Group.ID,
		GroupName: strings.TrimSpace(status.Group.Name),
		Code:      code,
		Message:   message,
		Phase:     phase,
		Cause:     cause,
	}
	return true
}

func (s *APIKeyGroupRouteState) RecordFailureFromError(entryIndex int, phase string, err error) bool {
	code, message := ClassifyAPIKeyGroupFailure(err)
	if code == "" {
		return false
	}
	return s.RecordFailure(entryIndex, phase, code, message, err)
}

func (s *APIKeyGroupRouteState) RecordSelectionFailureFromError(selection *APIKeyGroupSelection, phase string, err error) bool {
	code, message := ClassifyAPIKeyGroupFailure(err)
	if code == "" {
		return false
	}
	return s.RecordSelectionFailure(selection, phase, code, message, err)
}

func (s *APIKeyGroupRouteState) CoverPayAsYouGoByBalance(entryIndex int) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.balanceFailureIndex < 0 || s.balanceFailureIndex == entryIndex {
		return false
	}
	status := s.statusByEntryIndexLocked(entryIndex)
	if status == nil || status.Group == nil || status.Group.IsSubscriptionType() {
		return false
	}
	status.Failure = nil
	status.BalanceCovered = true
	return true
}

func (s *APIKeyGroupRouteState) CoverSelectionPayAsYouGoByBalance(selection *APIKeyGroupSelection) bool {
	if s == nil || selection == nil {
		return false
	}
	s.mu.RLock()
	entryIndex, ok := s.selectionEntry[selection]
	s.mu.RUnlock()
	if !ok {
		return false
	}
	return s.CoverPayAsYouGoByBalance(entryIndex)
}

func (s *APIKeyGroupRouteState) HasBalanceFailure() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.balanceFailureIndex >= 0
}

func (s *APIKeyGroupRouteState) Complete() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.Statuses) < 2 {
		return false
	}
	for _, status := range s.Statuses {
		if status == nil || (status.Failure == nil && !status.BalanceCovered && !status.Skipped && !status.PreselectedBypass) {
			return false
		}
	}
	return true
}

func (s *APIKeyGroupRouteState) Failures() []APIKeyGroupFailure {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	failures := make([]APIKeyGroupFailure, 0, len(s.Statuses))
	for _, status := range s.Statuses {
		if status == nil || status.Failure == nil || status.Skipped {
			continue
		}
		failures = append(failures, *status.Failure)
	}
	return failures
}

// PublicFailures is independent of the internal HTTP/billing classification.
// Disabled entries remain processed internally, but expose no name or ID.
func (s *APIKeyGroupRouteState) PublicFailures() []APIKeyGroupFailure {
	failures := make([]APIKeyGroupFailure, 0)
	if s == nil {
		return failures
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	seen := make(map[int64]bool)
	for _, status := range s.Statuses {
		if status == nil || status.Failure == nil || status.Failure.Code == GroupFailureCodeDisabled || seen[status.Failure.GroupID] {
			continue
		}
		seen[status.Failure.GroupID] = true
		failures = append(failures, *status.Failure)
	}
	return failures
}

func (s *APIKeyGroupRouteState) SelectionProcessed(selection *APIKeyGroupSelection) bool {
	if s == nil || selection == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	status := s.uniqueStatusForSelectionLocked(selection)
	return status != nil && (status.Failure != nil || status.BalanceCovered || status.Skipped)
}

func (s *APIKeyGroupRouteState) BypassSelection(selection *APIKeyGroupSelection) {
	if s == nil || selection == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if status := s.uniqueStatusForSelectionLocked(selection); status != nil && status.Failure == nil && !status.BalanceCovered && !status.Skipped {
		status.PreselectedBypass = true
	}
}

// BypassBeforeSelection records dispatch hints, not an availability diagnosis.
// Earlier candidates of the same dispatch family must be tried before calling it.
func (s *APIKeyGroupRouteState) BypassBeforeSelection(selection *APIKeyGroupSelection) {
	if s == nil || selection == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	selected := s.uniqueStatusForSelectionLocked(selection)
	if selected == nil {
		return
	}
	for _, status := range s.Statuses {
		if status != nil && status.EntryIndex < selected.EntryIndex && status.Failure == nil && !status.BalanceCovered && !status.Skipped {
			status.PreselectedBypass = true
		}
	}
	selected.PreselectedBypass = false
}

// Diagnostics includes all actual evaluations, including internal disabled and
// compatibility entries, in configured order. Cause is never serialized.
func (s *APIKeyGroupRouteState) Diagnostics() []APIKeyGroupFailure {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	failures := make([]APIKeyGroupFailure, 0, len(s.Statuses))
	for _, status := range s.Statuses {
		if status != nil && status.Failure != nil {
			failures = append(failures, *status.Failure)
		}
	}
	return failures
}

func (s *APIKeyGroupRouteState) Summary() string {
	return s.SummaryForModel("")
}

func (s *APIKeyGroupRouteState) SummaryForModel(model string) string {
	prefix := "当前请求无可用分组"
	if model = singleLineGroupRouteText(model, 128); model != "" {
		prefix = "模型 " + model + " 无可用分组"
	}
	failures := s.PublicFailures()
	parts := make([]string, 0, len(failures))
	for _, failure := range failures {
		name := singleLineGroupRouteText(failure.GroupName, 0)
		if name == "" {
			parts = append(parts, fmt.Sprintf("分组 #%d %s", failure.GroupID, failure.Message))
			continue
		}
		parts = append(parts, fmt.Sprintf("分组 %s(#%d) %s", name, failure.GroupID, failure.Message))
	}
	if len(parts) == 0 {
		return prefix
	}
	return prefix + ": " + strings.Join(parts, ", ")
}

func singleLineGroupRouteText(value string, maxRunes int) string {
	runes := []rune(strings.TrimSpace(value))
	if maxRunes > 0 && len(runes) > maxRunes {
		runes = append(runes[:maxRunes], '…')
	}
	value = string(runes)
	if strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' }) {
		quoted := strconv.Quote(value)
		return quoted[1 : len(quoted)-1]
	}
	return value
}

// ErrorClassification identifies funding-only exhaustion without changing the
// original route failure codes or HTTP status. Other routing failures retain
// their existing API-error classification, even alongside a funding failure.
func (s *APIKeyGroupRouteState) ErrorClassification() (errorType, code string) {
	if !s.Complete() {
		return "api_error", "api_error"
	}
	balanceFailed, subscriptionFailed := false, false
	for _, failure := range s.Failures() {
		switch failure.Code {
		case GroupFailureCodeDisabled:
		case GroupFailureCodeInsufficientBalance:
			if subscriptionFundingQuotaExhausted(failure.Cause) {
				subscriptionFailed = true
			} else {
				balanceFailed = true
			}
		case GroupFailureCodeUsageLimitExceeded:
			subscriptionFailed = true
		default:
			return "api_error", "api_error"
		}
	}
	if subscriptionFailed {
		return "subscription_error", GroupFailureCodeUsageLimitExceeded
	}
	if balanceFailed {
		return "billing_error", GroupFailureCodeInsufficientBalance
	}
	return "api_error", "api_error"
}

func (s *APIKeyGroupRouteState) HTTPStatus() int {
	failures := s.Failures()
	if len(failures) == 0 && s.Complete() {
		return http.StatusServiceUnavailable
	}
	allLimits := len(failures) > 0
	for _, failure := range failures {
		switch failure.Code {
		case GroupFailureCodeNoAvailableAccounts, GroupFailureCodeServiceUnavailable, GroupFailureCodeRequestNotSupported:
			return http.StatusServiceUnavailable
		case GroupFailureCodeUsageLimitExceeded:
		default:
			allLimits = false
		}
	}
	if allLimits {
		return http.StatusTooManyRequests
	}
	return http.StatusForbidden
}

func (s *APIKeyGroupRouteState) statusByEntryIndexLocked(entryIndex int) *APIKeyGroupRouteStatus {
	for _, status := range s.Statuses {
		if status != nil && status.EntryIndex == entryIndex {
			return status
		}
	}
	return nil
}

func (s *APIKeyGroupRouteState) uniqueStatusForSelectionLocked(selection *APIKeyGroupSelection) *APIKeyGroupRouteStatus {
	if selection == nil || selection.Group == nil {
		return nil
	}
	var exact *APIKeyGroupRouteStatus
	for _, status := range s.Statuses {
		if status == nil || status.Group == nil || status.Group != selection.Group {
			continue
		}
		if exact != nil {
			return nil
		}
		exact = status
	}
	if exact != nil {
		return exact
	}
	var byValue *APIKeyGroupRouteStatus
	for _, status := range s.Statuses {
		if status == nil || status.Group == nil || status.Group.ID != selection.Group.ID || status.SortOrder != selection.SortOrder {
			continue
		}
		if byValue != nil {
			return nil
		}
		byValue = status
	}
	return byValue
}

func ClassifyAPIKeyGroupFailure(err error) (string, string) {
	switch {
	case errors.Is(err, ErrInsufficientBalance):
		if subscriptionFundingQuotaExhausted(err) {
			return GroupFailureCodeInsufficientBalance, "订阅额度已用完"
		}
		return GroupFailureCodeInsufficientBalance, "账户余额不足"
	case IsSubscriptionLimitError(err):
		return GroupFailureCodeUsageLimitExceeded, "订阅额度已用完"
	case errors.Is(err, ErrSubscriptionExpired):
		return GroupFailureCodeSubscriptionExpired, "订阅已过期"
	case errors.Is(err, ErrSubscriptionInvalid):
		return GroupFailureCodeSubscriptionInvalid, "订阅无效或已过期"
	case errors.Is(err, ErrSubscriptionSuspended):
		return GroupFailureCodeSubscriptionSuspend, "订阅已暂停"
	case errors.Is(err, ErrSubscriptionNotFound):
		return GroupFailureCodeSubscriptionMissing, "无有效订阅"
	case IsAPIKeyGroupRequestCompatibilityError(err):
		return GroupFailureCodeRequestNotSupported, APIKeyGroupCompatibilityMessage(err)
	case errors.Is(err, ErrNoAvailableAccounts), errors.Is(err, ErrNoAvailableCompactAccounts):
		return GroupFailureCodeNoAvailableAccounts, "无可用账号"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "", ""
	default:
		return GroupFailureCodeServiceUnavailable, "服务不可用"
	}
}

func subscriptionFundingQuotaExhausted(err error) bool {
	var appErr *infraerrors.ApplicationError
	return errors.Is(err, ErrInsufficientBalance) && errors.As(err, &appErr) &&
		appErr.Metadata[subscriptionQuotaExhaustedMetadataKey] == "true"
}

func stableAPIKeyGroupFailure(code, message string, cause error) (string, string) {
	switch code {
	case GroupFailureCodeDisabled:
		return code, "分组已停用"
	case GroupFailureCodeNotAllowed:
		return code, "当前用户无权使用"
	case GroupFailureCodeInsufficientBalance:
		if subscriptionFundingQuotaExhausted(cause) {
			return code, "订阅额度已用完"
		}
		return code, "账户余额不足"
	case GroupFailureCodeSubscriptionExpired:
		return code, "订阅已过期"
	case GroupFailureCodeSubscriptionInvalid:
		return code, "订阅无效或已过期"
	case GroupFailureCodeSubscriptionSuspend:
		return code, "订阅已暂停"
	case GroupFailureCodeSubscriptionMissing:
		return code, "无有效订阅"
	case GroupFailureCodeUsageLimitExceeded:
		return code, "订阅额度已用完"
	case GroupFailureCodeNoAvailableAccounts:
		return code, "无可用账号"
	case GroupFailureCodeRequestNotSupported:
		return code, APIKeyGroupCompatibilityMessage(cause)
	default:
		return GroupFailureCodeServiceUnavailable, "服务不可用"
	}
}
