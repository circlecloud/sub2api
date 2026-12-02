package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type openAIStreamFirstTokenRectifierContextKey struct{}
type openAIStreamRectifierPolicyContextKey struct{}

type openAIStreamFirstTokenRectifierContextValue struct {
	HeaderAttempt         int
	FirstTokenAttempt     int
	ResponseHeaderTimeout time.Duration
	FirstTokenTimeout     time.Duration
}

type OpenAIStreamRectifierPolicy struct {
	Enabled                bool
	ResponseHeaderEnabled  bool
	FirstTokenEnabled      bool
	ResponseHeaderTimeouts []time.Duration
	FirstTokenTimeouts     []time.Duration
	phaseEnabledExplicit   bool
}

func cloneDurationSlice(values []time.Duration) []time.Duration {
	if len(values) == 0 {
		return nil
	}
	cloned := make([]time.Duration, len(values))
	copy(cloned, values)
	return cloned
}

func durationsFromPositiveSeconds(values []int) []time.Duration {
	if len(values) == 0 {
		return nil
	}
	result := make([]time.Duration, 0, len(values))
	for _, value := range values {
		if value <= 0 {
			return nil
		}
		result = append(result, time.Duration(value)*time.Second)
	}
	return result
}

func defaultOpenAIStreamRectifierPolicy() OpenAIStreamRectifierPolicy {
	return OpenAIStreamRectifierPolicy{
		Enabled:                true,
		ResponseHeaderEnabled:  true,
		FirstTokenEnabled:      true,
		phaseEnabledExplicit:   true,
		ResponseHeaderTimeouts: durationsFromPositiveSeconds([]int{8, 10, 12}),
		FirstTokenTimeouts:     durationsFromPositiveSeconds([]int{5, 8, 10}),
	}
}

func (p OpenAIStreamRectifierPolicy) ResponseHeaderTimeoutForAttempt(attempt int) time.Duration {
	return p.TimeoutForPhaseAttempt(OpenAIStreamRectifierPhaseResponseHeader, attempt)
}

func (p OpenAIStreamRectifierPolicy) FirstTokenTimeoutForAttempt(attempt int) time.Duration {
	return p.TimeoutForPhaseAttempt(OpenAIStreamRectifierPhaseFirstToken, attempt)
}

func (p OpenAIStreamRectifierPolicy) TimeoutForPhaseAttempt(phase string, attempt int) time.Duration {
	if attempt <= 0 || !p.PhaseEnabled(phase) {
		return 0
	}
	var values []time.Duration
	switch strings.TrimSpace(strings.ToLower(phase)) {
	case OpenAIStreamRectifierPhaseResponseHeader:
		values = p.ResponseHeaderTimeouts
	default:
		values = p.FirstTokenTimeouts
	}
	if attempt > len(values) {
		return 0
	}
	return values[attempt-1]
}

func (p OpenAIStreamRectifierPolicy) PhaseEnabled(phase string) bool {
	p = normalizeOpenAIStreamRectifierPolicyPhaseDefaults(p)
	if !p.Enabled {
		return false
	}
	switch strings.TrimSpace(strings.ToLower(phase)) {
	case OpenAIStreamRectifierPhaseResponseHeader:
		return p.ResponseHeaderEnabled
	default:
		return p.FirstTokenEnabled
	}
}

func (p OpenAIStreamRectifierPolicy) MaxAttemptsForPhase(phase string) int {
	switch strings.TrimSpace(strings.ToLower(phase)) {
	case OpenAIStreamRectifierPhaseResponseHeader:
		if !p.PhaseEnabled(OpenAIStreamRectifierPhaseResponseHeader) {
			return 0
		}
		return len(p.ResponseHeaderTimeouts)
	case "first_byte":
		return 0
	default:
		if !p.PhaseEnabled(OpenAIStreamRectifierPhaseFirstToken) {
			return 0
		}
		return len(p.FirstTokenTimeouts)
	}
}

func WithOpenAIStreamRectifierPolicy(ctx context.Context, policy OpenAIStreamRectifierPolicy) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	policy.ResponseHeaderTimeouts = cloneDurationSlice(policy.ResponseHeaderTimeouts)
	policy.FirstTokenTimeouts = cloneDurationSlice(policy.FirstTokenTimeouts)
	return context.WithValue(ctx, openAIStreamRectifierPolicyContextKey{}, policy)
}

func getOpenAIStreamRectifierPolicyFromContext(ctx context.Context) (OpenAIStreamRectifierPolicy, bool) {
	if ctx == nil {
		return OpenAIStreamRectifierPolicy{}, false
	}
	policy, ok := ctx.Value(openAIStreamRectifierPolicyContextKey{}).(OpenAIStreamRectifierPolicy)
	if !ok {
		return OpenAIStreamRectifierPolicy{}, false
	}
	policy.ResponseHeaderTimeouts = cloneDurationSlice(policy.ResponseHeaderTimeouts)
	policy.FirstTokenTimeouts = cloneDurationSlice(policy.FirstTokenTimeouts)
	return policy, true
}

func WithOpenAIStreamFirstTokenRectifier(ctx context.Context, headerAttempt, firstTokenAttempt int, responseHeaderTimeout, firstTokenTimeout time.Duration) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if (headerAttempt <= 0 && firstTokenAttempt <= 0) || (responseHeaderTimeout <= 0 && firstTokenTimeout <= 0) {
		return ctx
	}
	if headerAttempt <= 0 {
		headerAttempt = 1
	}
	if firstTokenAttempt <= 0 {
		firstTokenAttempt = 1
	}
	return context.WithValue(ctx, openAIStreamFirstTokenRectifierContextKey{}, openAIStreamFirstTokenRectifierContextValue{
		HeaderAttempt:         headerAttempt,
		FirstTokenAttempt:     firstTokenAttempt,
		ResponseHeaderTimeout: responseHeaderTimeout,
		FirstTokenTimeout:     firstTokenTimeout,
	})
}

func getOpenAIStreamFirstTokenRectifier(ctx context.Context) (openAIStreamFirstTokenRectifierContextValue, bool) {
	if ctx == nil {
		return openAIStreamFirstTokenRectifierContextValue{}, false
	}
	value, ok := ctx.Value(openAIStreamFirstTokenRectifierContextKey{}).(openAIStreamFirstTokenRectifierContextValue)
	if !ok || (value.HeaderAttempt <= 0 && value.FirstTokenAttempt <= 0) || (value.ResponseHeaderTimeout <= 0 && value.FirstTokenTimeout <= 0) {
		return openAIStreamFirstTokenRectifierContextValue{}, false
	}
	return value, true
}

func (s *OpenAIGatewayService) ResolveOpenAIStreamRectifierPolicy(ctx context.Context) OpenAIStreamRectifierPolicy {
	if policy, ok := getOpenAIStreamRectifierPolicyFromContext(ctx); ok {
		return policy
	}
	policy := s.applyOpenAIStreamRectifierAdaptivePolicy(ctx, s.resolveOpenAIStreamRectifierBasePolicy(ctx))
	if policy.Enabled {
		s.appendFallbackAttemptIfNeeded(&policy, ctx)
	}
	return policy
}

// appendFallbackAttemptIfNeeded 在超时序列末尾追加一次兜底 attempt。
// 使用 adaptive settings 的 MaxSeconds 作为兜底超时，仅当它大于序列中最后一个值时追加。
// 这样复杂请求在常规 attempts 全部超时后，还有一次使用最大超时的机会。
func (s *OpenAIGatewayService) appendFallbackAttemptIfNeeded(policy *OpenAIStreamRectifierPolicy, ctx context.Context) {
	settings := DefaultOpenAIStreamRectifierAdaptiveSettings()
	if s != nil && s.settingService != nil {
		settings = s.settingService.GetOpenAIStreamRectifierAdaptiveSettings(ctx)
	}
	if settings.ResponseHeaderMaxSeconds > 0 && len(policy.ResponseHeaderTimeouts) > 0 {
		fallback := time.Duration(settings.ResponseHeaderMaxSeconds) * time.Second
		if last := policy.ResponseHeaderTimeouts[len(policy.ResponseHeaderTimeouts)-1]; fallback > last {
			policy.ResponseHeaderTimeouts = append(policy.ResponseHeaderTimeouts, fallback)
		}
	}
	if settings.FirstTokenMaxSeconds > 0 && len(policy.FirstTokenTimeouts) > 0 {
		fallback := time.Duration(settings.FirstTokenMaxSeconds) * time.Second
		if last := policy.FirstTokenTimeouts[len(policy.FirstTokenTimeouts)-1]; fallback > last {
			policy.FirstTokenTimeouts = append(policy.FirstTokenTimeouts, fallback)
		}
	}
}

func (s *OpenAIGatewayService) resolveOpenAIStreamRectifierBasePolicy(ctx context.Context) OpenAIStreamRectifierPolicy {
	policy := defaultOpenAIStreamRectifierPolicy()
	if s != nil && s.settingService != nil {
		policy.Enabled = s.settingService.IsOpenAIStreamRectifierEnabled(ctx)
		policy.ResponseHeaderEnabled, policy.FirstTokenEnabled = s.settingService.GetOpenAIStreamRectifierPhaseEnabled(ctx)
		policy.phaseEnabledExplicit = true
		responseHeaderTimeouts, firstTokenTimeouts := s.settingService.GetOpenAIStreamRectifierTimeouts(ctx)
		if values := durationsFromPositiveSeconds(responseHeaderTimeouts); len(values) > 0 {
			policy.ResponseHeaderTimeouts = values
		}
		if values := durationsFromPositiveSeconds(firstTokenTimeouts); len(values) > 0 {
			policy.FirstTokenTimeouts = values
		}
		return policy
	}
	if s != nil && s.cfg != nil {
		policy.Enabled = s.cfg.Gateway.OpenAIStreamRectifierEnabled
		policy.ResponseHeaderEnabled = s.cfg.Gateway.OpenAIStreamResponseHeaderRectifierEnabled
		policy.FirstTokenEnabled = s.cfg.Gateway.OpenAIStreamFirstTokenRectifierEnabled
		policy.phaseEnabledExplicit = true
		if values := durationsFromPositiveSeconds(s.cfg.Gateway.OpenAIStreamResponseHeaderRectifierTimeouts); len(values) > 0 {
			policy.ResponseHeaderTimeouts = values
		}
		if values := durationsFromPositiveSeconds(s.cfg.Gateway.OpenAIStreamFirstTokenRectifierTimeouts); len(values) > 0 {
			policy.FirstTokenTimeouts = values
		}
	}
	return policy
}

func (s *OpenAIGatewayService) applyOpenAIStreamRectifierAdaptivePolicy(ctx context.Context, policy OpenAIStreamRectifierPolicy) OpenAIStreamRectifierPolicy {
	if s == nil || s.openAIStreamRectifierAdaptive == nil || !policy.Enabled {
		return policy
	}
	return s.openAIStreamRectifierAdaptive.ResolvePolicy(ctx, policy)
}

func (s *OpenAIGatewayService) PrepareOpenAIStreamFirstTokenRectifierContext(ctx context.Context, stream bool, headerAttempt, firstTokenAttempt int) context.Context {
	if !stream {
		return ctx
	}
	if headerAttempt <= 0 {
		headerAttempt = 1
	}
	if firstTokenAttempt <= 0 {
		firstTokenAttempt = 1
	}
	policy := s.ResolveOpenAIStreamRectifierPolicy(ctx)
	ctx = WithOpenAIStreamRectifierPolicy(ctx, policy)
	if !policy.Enabled {
		return ctx
	}
	responseHeaderTimeout := policy.TimeoutForPhaseAttempt(OpenAIStreamRectifierPhaseResponseHeader, headerAttempt)
	firstTokenTimeout := policy.TimeoutForPhaseAttempt(OpenAIStreamRectifierPhaseFirstToken, firstTokenAttempt)
	if responseHeaderTimeout <= 0 && firstTokenTimeout <= 0 {
		return ctx
	}
	return WithOpenAIStreamFirstTokenRectifier(ctx, headerAttempt, firstTokenAttempt, responseHeaderTimeout, firstTokenTimeout)
}

func (s *OpenAIGatewayService) EnsureOpenAIStreamFirstTokenRectifierContext(ctx context.Context, stream bool, headerAttempt, firstTokenAttempt int) context.Context {
	if !stream {
		return ctx
	}
	if _, ok := getOpenAIStreamFirstTokenRectifier(ctx); ok {
		return ctx
	}
	if headerAttempt <= 0 {
		headerAttempt = 1
	}
	if firstTokenAttempt <= 0 {
		firstTokenAttempt = 1
	}
	return s.PrepareOpenAIStreamFirstTokenRectifierContext(ctx, stream, headerAttempt, firstTokenAttempt)
}

func (s *OpenAIGatewayService) GetOpenAIStreamRectifierAdaptiveStatus(ctx context.Context, scope OpenAIStreamRectifierStatsScope) OpenAIStreamRectifierAdaptiveDecision {
	base := s.resolveOpenAIStreamRectifierBasePolicy(ctx)
	if s == nil || s.openAIStreamRectifierAdaptive == nil {
		return ResolveOpenAIStreamRectifierAdaptiveDecision(base, DefaultOpenAIStreamRectifierAdaptiveSettings(), false, OpenAIStreamRectifierStatsSnapshot{Scope: normalizeOpenAIStreamRectifierAdaptiveScope(scope)}, nil)
	}
	return s.openAIStreamRectifierAdaptive.CurrentDecision(ctx, scope, base)
}

type OpenAIStreamRectifierAdaptiveModelStatusList struct {
	Items     []OpenAIStreamRectifierAdaptiveDecision
	Global    OpenAIStreamRectifierAdaptiveDecision
	Total     int
	UpdatedAt time.Time
}

func (s *OpenAIGatewayService) ListOpenAIStreamRectifierAdaptiveModelStatuses(ctx context.Context, filter OpenAIStreamRectifierModelStatsFilter) (OpenAIStreamRectifierAdaptiveModelStatusList, error) {
	globalScope := OpenAIStreamRectifierGlobalStatsScope()
	global := s.GetOpenAIStreamRectifierAdaptiveStatus(ctx, globalScope)
	result := OpenAIStreamRectifierAdaptiveModelStatusList{Global: global, UpdatedAt: time.Now()}
	if global.UpdatedAt.After(result.UpdatedAt) {
		result.UpdatedAt = global.UpdatedAt
	}
	if s == nil || s.openAIStreamRectifierAdaptive == nil || s.openAIStreamRectifierAdaptive.store == nil {
		return result, nil
	}
	lister, ok := s.openAIStreamRectifierAdaptive.store.(OpenAIStreamRectifierModelStatsLister)
	if !ok {
		return result, nil
	}
	scopes, err := lister.ListOpenAIStreamRectifierModelStatsScopes(ctx, filter)
	if err != nil {
		return result, err
	}
	result.Items = make([]OpenAIStreamRectifierAdaptiveDecision, 0, len(scopes))
	for _, scope := range scopes {
		decision := s.GetOpenAIStreamRectifierAdaptiveStatus(ctx, scope)
		result.Items = append(result.Items, decision)
		if decision.UpdatedAt.After(result.UpdatedAt) {
			result.UpdatedAt = decision.UpdatedAt
		}
	}
	result.Total = len(result.Items)
	return result, nil
}

func (s *OpenAIGatewayService) RecordOpenAIStreamRectifierSample(ctx context.Context, sample OpenAIStreamRectifierStatsSample) error {
	if s == nil || s.openAIStreamRectifierAdaptive == nil {
		return nil
	}
	return s.openAIStreamRectifierAdaptive.RecordSample(ctx, sample)
}

func (s *OpenAIGatewayService) IsOpenAIStreamRectifierEnabled(ctx context.Context) bool {
	if s != nil && s.settingService != nil {
		return s.settingService.IsOpenAIStreamRectifierEnabled(ctx)
	}
	if s != nil && s.cfg != nil {
		return s.cfg.Gateway.OpenAIStreamRectifierEnabled
	}
	return true
}

func openAIStreamRectifierTimeoutForPhase(rectifier openAIStreamFirstTokenRectifierContextValue, phase string) time.Duration {
	switch strings.TrimSpace(strings.ToLower(phase)) {
	case OpenAIStreamRectifierPhaseResponseHeader:
		return rectifier.ResponseHeaderTimeout
	default:
		return rectifier.FirstTokenTimeout
	}
}

func openAIStreamRectifierPhaseActive(rectifier openAIStreamFirstTokenRectifierContextValue, phase string) bool {
	return openAIStreamRectifierTimeoutForPhase(rectifier, phase) > 0
}

func getOpenAIStreamRectifierForPhase(ctx context.Context, phase string) (openAIStreamFirstTokenRectifierContextValue, bool) {
	rectifier, ok := getOpenAIStreamFirstTokenRectifier(ctx)
	if !ok || !openAIStreamRectifierPhaseActive(rectifier, phase) {
		return openAIStreamFirstTokenRectifierContextValue{}, false
	}
	return rectifier, true
}

func openAIStreamRectifierAttemptForPhase(rectifier openAIStreamFirstTokenRectifierContextValue, phase string) int {
	switch strings.TrimSpace(strings.ToLower(phase)) {
	case OpenAIStreamRectifierPhaseResponseHeader:
		return rectifier.HeaderAttempt
	default:
		return rectifier.FirstTokenAttempt
	}
}

func openAIStreamRectifierLogFields(account *Account, rectifier openAIStreamFirstTokenRectifierContextValue, timeout time.Duration, phase string) []zap.Field {
	fields := []zap.Field{
		zap.Int("attempt", openAIStreamRectifierAttemptForPhase(rectifier, phase)),
		zap.Int("header_attempt", rectifier.HeaderAttempt),
		zap.Int("first_token_attempt", rectifier.FirstTokenAttempt),
		zap.Duration("timeout", timeout),
		zap.Int64("timeout_ms", timeout.Milliseconds()),
		zap.String("phase", phase),
	}
	if account == nil {
		return fields
	}
	fields = append(fields, zap.Int64("account_id", account.ID))
	if account.Name != "" {
		fields = append(fields, zap.String("account_name", account.Name))
	}
	return fields
}

func (s *OpenAIGatewayService) logOpenAIStreamFirstTokenRectifierEnabled(ctx context.Context, account *Account, rectifier openAIStreamFirstTokenRectifierContextValue) {
	timeout := rectifier.FirstTokenTimeout
	if timeout <= 0 {
		return
	}
	logger.FromContext(ctx).Info("openai.stream_first_token_rectifier_enabled", openAIStreamRectifierLogFields(account, rectifier, timeout, "first_token")...)
}

func (s *OpenAIGatewayService) logOpenAIStreamResponseHeaderRectifierEnabled(ctx context.Context, account *Account, rectifier openAIStreamFirstTokenRectifierContextValue) {
	timeout := rectifier.ResponseHeaderTimeout
	if timeout <= 0 {
		return
	}
	logger.FromContext(ctx).Info("openai.stream_response_header_rectifier_enabled", openAIStreamRectifierLogFields(account, rectifier, timeout, "response_header")...)
}

func (s *OpenAIGatewayService) newOpenAIStreamResponseHeaderRectifierTimeoutErrorIfActive(ctx context.Context, c *gin.Context, account *Account, err error) (error, bool) {
	if _, ok := AsUpstreamResponseHeaderTimeoutError(err); !ok {
		return nil, false
	}
	rectifier, ok := getOpenAIStreamRectifierForPhase(ctx, OpenAIStreamRectifierPhaseResponseHeader)
	if !ok {
		return nil, false
	}
	return s.newOpenAIStreamFirstTokenRectifierTimeoutError(ctx, c, account, rectifier, OpenAIStreamRectifierPhaseResponseHeader), true
}

func (s *OpenAIGatewayService) logOpenAIStreamFirstTokenRectifierObserved(ctx context.Context, account *Account, rectifier openAIStreamFirstTokenRectifierContextValue, endToEndFirstTokenMs int, streamFirstEventMs int) {
	timeout := rectifier.FirstTokenTimeout
	if timeout <= 0 {
		return
	}
	fields := append(openAIStreamRectifierLogFields(account, rectifier, timeout, "first_token"),
		zap.Int("first_token_ms", endToEndFirstTokenMs),
		zap.Int("stream_first_event_ms", streamFirstEventMs),
		zap.Bool("within_timeout", int64(streamFirstEventMs) <= timeout.Milliseconds()),
	)
	logger.FromContext(ctx).Info("openai.stream_first_token_rectifier_first_token", fields...)
}

func (s *OpenAIGatewayService) ApplyOpenAIStreamResponseHeaderRectifierContext(ctx context.Context, stream bool) context.Context {
	if !stream {
		return ctx
	}
	rectifier, ok := getOpenAIStreamFirstTokenRectifier(ctx)
	if !ok || rectifier.ResponseHeaderTimeout <= 0 {
		return ctx
	}
	return WithHTTPUpstreamResponseHeaderTimeout(ctx, rectifier.ResponseHeaderTimeout)
}

type OpenAIRectifierTimeoutError struct {
	StatusCode        int
	Phase             string
	Attempt           int
	HeaderAttempt     int
	FirstTokenAttempt int
	Timeout           time.Duration
	Message           string
}

func (e *OpenAIRectifierTimeoutError) Error() string {
	if e == nil {
		return "openai rectifier timeout"
	}
	if strings.TrimSpace(e.Message) != "" {
		return e.Message
	}
	phase := strings.TrimSpace(e.Phase)
	if phase == "" {
		phase = "first_token"
	}
	return fmt.Sprintf("openai %s timeout after %s on attempt %d", phase, e.Timeout, e.Attempt)
}

func AsOpenAIRectifierTimeoutError(err error) (*OpenAIRectifierTimeoutError, bool) {
	var target *OpenAIRectifierTimeoutError
	if err == nil || !errors.As(err, &target) || target == nil {
		return nil, false
	}
	return target, true
}

func openAIRectifierTimeoutOpsDetail(timeoutErr *OpenAIRectifierTimeoutError) string {
	if timeoutErr == nil {
		return ""
	}
	return fmt.Sprintf(
		"phase=%s timeout_ms=%d attempt=%d header_attempt=%d first_token_attempt=%d",
		strings.TrimSpace(timeoutErr.Phase),
		timeoutErr.Timeout.Milliseconds(),
		timeoutErr.Attempt,
		timeoutErr.HeaderAttempt,
		timeoutErr.FirstTokenAttempt,
	)
}

func recordOpenAIRectifierTimeoutOpsContext(c *gin.Context, account *Account, timeoutErr *OpenAIRectifierTimeoutError) {
	if c == nil || timeoutErr == nil {
		return
	}
	message := sanitizeUpstreamErrorMessage(timeoutErr.Message)
	detail := openAIRectifierTimeoutOpsDetail(timeoutErr)
	setOpsUpstreamError(c, timeoutErr.StatusCode, message, detail)

	event := OpsUpstreamErrorEvent{
		Platform:           PlatformOpenAI,
		UpstreamStatusCode: timeoutErr.StatusCode,
		Kind:               "request_error:rectifier_timeout",
		Message:            message,
		Detail:             detail,
	}
	if account != nil {
		if account.ID > 0 {
			event.AccountID = account.ID
		}
		event.AccountName = strings.TrimSpace(account.Name)
		if platform := strings.TrimSpace(account.Platform); platform != "" {
			event.Platform = platform
		}
	}
	appendOpsUpstreamError(c, event)
}

func (s *OpenAIGatewayService) newOpenAIStreamFirstTokenRectifierTimeoutError(ctx context.Context, c *gin.Context, account *Account, rectifier openAIStreamFirstTokenRectifierContextValue, phase string) error {
	phase = strings.TrimSpace(strings.ToLower(phase))
	if phase == "" {
		phase = "first_token"
	}
	timeout := openAIStreamRectifierTimeoutForPhase(rectifier, phase)
	if timeout <= 0 {
		timeout = rectifier.FirstTokenTimeout
	}
	attempt := openAIStreamRectifierAttemptForPhase(rectifier, phase)
	message := fmt.Sprintf("OpenAI stream first byte timeout after %ds on first-byte attempt %d", int(timeout/time.Second), attempt)
	if phase == "response_header" {
		message = fmt.Sprintf("OpenAI response header timeout after %ds on header attempt %d", int(timeout/time.Second), attempt)
	}
	timeoutErr := &OpenAIRectifierTimeoutError{
		StatusCode:        http.StatusBadGateway,
		Phase:             phase,
		Attempt:           attempt,
		HeaderAttempt:     rectifier.HeaderAttempt,
		FirstTokenAttempt: rectifier.FirstTokenAttempt,
		Timeout:           timeout,
		Message:           message,
	}
	recordOpenAIRectifierTimeoutOpsContext(c, account, timeoutErr)
	return timeoutErr
}

//nolint:unused // 预留给后续从配置直接构造整流器策略
func openAIStreamRectifierPolicyFromConfig(cfg *config.Config) OpenAIStreamRectifierPolicy {
	policy := defaultOpenAIStreamRectifierPolicy()
	if cfg == nil {
		return policy
	}
	policy.Enabled = cfg.Gateway.OpenAIStreamRectifierEnabled
	policy.ResponseHeaderEnabled = cfg.Gateway.OpenAIStreamResponseHeaderRectifierEnabled
	policy.FirstTokenEnabled = cfg.Gateway.OpenAIStreamFirstTokenRectifierEnabled
	policy.phaseEnabledExplicit = true
	if values := durationsFromPositiveSeconds(cfg.Gateway.OpenAIStreamResponseHeaderRectifierTimeouts); len(values) > 0 {
		policy.ResponseHeaderTimeouts = values
	}
	if values := durationsFromPositiveSeconds(cfg.Gateway.OpenAIStreamFirstTokenRectifierTimeouts); len(values) > 0 {
		policy.FirstTokenTimeouts = values
	}
	return policy
}
