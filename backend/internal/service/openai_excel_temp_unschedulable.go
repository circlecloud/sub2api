package service

import "context"

// A present, empty snapshot disables the fallback getter for this request.
type openAIExcelTempUnschedulableRulesContextKey struct{}

func withOpenAIExcelTempUnschedulableRules(ctx context.Context, settings OpenAIExcelSettings) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIExcelTempUnschedulableRulesContextKey{}, cloneOpenAIExcelTempUnschedulableRules(settings.TempUnschedulableRules))
}

const excelLocalTempRuleSource = "openai_excel_local_temp_rule"

type excelLocalTempRuleContextKey struct{}

type excelLocalTempRuleHit struct {
	accountID  int64
	statusCode int
	ruleIndex  int
}

// Match on the actual route, before shared credential/quota handling. A matched
// rule owns this failure even when its cooldown cannot be persisted.
func (s *RateLimitService) tryExcelLocalTempUnschedulable(ctx context.Context, account *Account, status int, body []byte, model string) bool {
	if s == nil || account == nil || !account.IsBasispointsExcelShadow() || status < 400 || status >= 600 {
		return false
	}
	s.observeIntelligenceCondition(ctx, account, status, body, model)
	for _, match := range matchTempUnschedulableRuleSet(s.tempUnschedulableRules(ctx, account), status, body) {
		if match.rule.DurationMinutes <= 0 {
			continue
		}
		if ctx == nil {
			ctx = context.Background()
		}
		localCtx := context.WithValue(ctx, excelLocalTempRuleContextKey{}, excelLocalTempRuleHit{account.ID, status, match.ruleIndex})
		s.triggerTempUnschedulable(localCtx, account, match.rule, match.ruleIndex, status, match.matchedKeyword, body, model)
		return true
	}
	return false
}

func isExcelLocalTempRuleHit(ctx context.Context, account *Account, status, ruleIndex int) bool {
	if ctx == nil || account == nil || !account.IsBasispointsExcelShadow() {
		return false
	}
	hit, ok := ctx.Value(excelLocalTempRuleContextKey{}).(excelLocalTempRuleHit)
	return ok && hit.accountID == account.ID && hit.statusCode == status && hit.ruleIndex == ruleIndex
}

// Only real Excel routes inherit global rules. Enabled, valid local rules are
// an independent policy, even when none of them matches the current error.
func (s *RateLimitService) tempUnschedulableRules(ctx context.Context, account *Account) []TempUnschedulableRule {
	if account == nil {
		return nil
	}
	if account.IsTempUnschedulableEnabled() {
		if rules := account.GetTempUnschedulableRules(); len(rules) > 0 {
			return rules
		}
	}
	if !account.IsBasispointsExcelShadow() {
		return nil
	}
	if ctx != nil {
		if rules, ok := ctx.Value(openAIExcelTempUnschedulableRulesContextKey{}).([]TempUnschedulableRule); ok {
			return rules
		}
	}
	if s == nil || s.settingService == nil {
		return nil
	}
	return s.settingService.GetOpenAIExcelSettings(ctx).TempUnschedulableRules
}
