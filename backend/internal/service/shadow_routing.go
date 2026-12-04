package service

// parentHealthyForShadow checks the shared parent credentials and protocol-specific resource health.
//
// 自持凭据的账号直接返回 true，包括 SIWC 影子。
// lookup 将母账号 ID 解析为当前 Account（来自调度快照 map 或 repo）。
//
// 关键语义(F1 决策 A + 外审 D):母账号须仍是 OpenAI OAuth(fail-closed——否则透传凭据解析必失败,
// 影子不应进调度候选),且凭据「可用」。IsCredentialUsableForShadow 检查:账号 active、OAuth token
// 未过期、且**未处于 TempUnschedulableUntil 冷却期**——对 OpenAI 账号该字段由 401/token 刷新耗尽/
// transport·proxy 故障写入,代表共享凭据或传输坏死,故**连坐**影子。
//
// Spark **刻意排除** global 维度的 RateLimitResetAt/OverloadUntil 与母账号手动 Schedulable 开关:
// 母账号 global 429 不得连坐 spark 影子,否则会重新耦合影子架构本应解耦的两条 429 道。
// 母账号未找到(nil)、非 OpenAI OAuth、或凭据不可用时影子被挡。
//
// Excel 只复用合法母账号凭据，业务调度状态属于影子自身。
func parentHealthyForShadow(account *Account, lookup func(int64) *Account) bool {
	if !account.IsShadow() || account.IsSIWCShadow() {
		return true
	}
	if !account.IsCredentialShadow() {
		return false
	}
	parent := lookup(*account.ParentAccountID)
	if parent == nil || !parent.IsOpenAIOAuth() {
		return false
	}
	if account.IsBasispointsExcelShadow() {
		return parent.ID == *account.ParentAccountID && parent.IsCredentialUsableForExcel()
	}
	return parent.IsCredentialUsableForShadow()
}

// Excel credential/resource diagnostics are shared by inference and management.
const (
	openAIExcelParentUnresolvableReason = "excel_parent_unresolvable"
	openAIExcelParentRateLimitedReason  = "excel_parent_rate_limited"
	openAIExcelParentOverloadedReason   = "excel_parent_overloaded"
	openAIExcelParentCredentialReason   = "excel_parent_credential_unusable"
	openAIExcelParentStatusErrorReason  = "excel_parent_status_error"
	openAIExcelParentQuotaPauseReason   = "excel_parent_quota_auto_pause"
	openAIExcelResourcesFallbackReason  = "excel_resources_unavailable"
)

// orExcelResourceReason keeps filter statistics attributable if a future
// rejection path forgets to name its reason.
func orExcelResourceReason(reason string) string {
	if reason == "" {
		return openAIExcelResourcesFallbackReason
	}
	return reason
}

// excelShadowParentBlockReason validates the shared credential source only.
func excelShadowParentBlockReason(parent *Account) string {
	if parent == nil {
		return openAIExcelParentUnresolvableReason
	}
	switch {
	case parent.Status == StatusError:
		return openAIExcelParentStatusErrorReason
	case !parent.IsCredentialUsableForExcel():
		return openAIExcelParentCredentialReason
	}
	return ""
}

// excelShadowModelIDs retains historical catalog metadata and identity fixtures.
// Runtime defaults come from the independently configured free/paid model lists.
func excelShadowModelIDs() []string {
	return []string{"gpt-5.6-sol", "gpt-5.6-luna", "gpt-5.6-terra", "gpt-6-astra", "gpt-6-sol", "gpt-6-luna"}
}

// defaultExcelShadowModelMapping builds the historical identity mapping used by
// compatibility fixtures. New accounts inherit the configured model lists.
func defaultExcelShadowModelMapping() map[string]any {
	models := excelShadowModelIDs()
	mapping := make(map[string]any, len(models))
	for _, model := range models {
		mapping[model] = model
	}
	return mapping
}

// sparkModelVariants 返回所有归一到 spark 的模型 ID（当前仅 base：spark 无 effort 变体）。
// 从 codexModelMap 派生，使集合与别名表单一来源、不漂移；若上游将来新增 spark 变体，
// 在 codexModelMap 注册后此处自动跟随。
func sparkModelVariants() []string {
	out := make([]string, 0, 1)
	for alias, target := range codexModelMap {
		if target == "gpt-5.3-codex-spark" {
			out = append(out, alias)
		}
	}
	return out
}

// defaultSparkShadowModelMapping 返回 spark 影子账号的默认 model_mapping。
//
// 恒等映射（key 映射到自身）把「只接 spark」限制落在 key 白名单上，模型零改写、
// 与空 mapping 透传行为一致。当前 spark 仅 base 一个模型（无 effort 变体）。
func defaultSparkShadowModelMapping() map[string]any {
	variants := sparkModelVariants()
	mapping := make(map[string]any, len(variants))
	for _, m := range variants {
		mapping[m] = m
	}
	return mapping
}
