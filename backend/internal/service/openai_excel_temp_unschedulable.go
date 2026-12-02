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
