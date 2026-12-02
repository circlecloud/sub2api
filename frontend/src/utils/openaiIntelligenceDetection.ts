import type { OpenAIIntelligenceAttachment, OpenAIIntelligenceDegradedModelRule, OpenAIIntelligenceDetectionConfig, OpenAIIntelligenceLinkedModelRule } from '@/api/admin/settings'
import { REASONING_EFFORT_LEVELS } from '@/constants/channel'
import { intelligenceEngine } from './intelligenceEngine'
import { isValidIntelligenceConditionRule } from './tempUnschedRules'
import { canUseAccountInference } from './openaiSiwc'
import type { OpenAISiwcEligibility } from '@/types'

export type IntelligenceAccountMode = 'inherit' | 'enabled' | 'disabled'
export interface IntelligenceAccountRule { model: string; mode: 'observe' | 'enable' | 'disabled' }
export interface IntelligenceAccountConfig { mode: IntelligenceAccountMode; rules?: IntelligenceAccountRule[] | null; activation_revision?: string }
export function intelligenceAccountMode(config?: { mode?: unknown } | null): IntelligenceAccountMode {
  if (config?.mode === undefined || config.mode === 'inherit') return 'inherit'
  return config.mode === 'enabled' ? 'enabled' : 'disabled'
}
export function intelligenceAccountPayload(config?: { mode?: unknown; rules?: IntelligenceAccountRule[] | null } | null): IntelligenceAccountConfig {
  return { mode: intelligenceAccountMode(config), ...(config?.rules !== undefined ? { rules: config.rules === null ? null : config.rules.map(rule => ({ model: intelligenceInputModel(rule.model), mode: rule.mode })).filter((rule, index, all) => all.findIndex(item => item.model === rule.model) === index) } : {}) }
}
export function validateIntelligenceAccount(config?: IntelligenceAccountConfig | null): string | null {
  if (config?.rules == null) return null
  return validateIntelligenceDetection({ ...defaultIntelligenceDetection(), enabled: true, rules: config.rules })
}
export function isIntelligenceEligible(account?: { platform: string; type: string; credentials?: Record<string, unknown>; openai_siwc_eligibility?: OpenAISiwcEligibility; parent_account_id?: number | null; upstream_protocol?: string; quota_dimension?: string | null } | null) {
  return canUseAccountInference(account)
}
export function intelligenceAccountEffective(config: { mode?: unknown } | null | undefined, master: boolean, globalDefault: boolean) {
  const mode = intelligenceAccountMode(config)
  return master && (mode === 'enabled' || (mode === 'inherit' && globalDefault))
}

const openAIReasoningSuffixes = new Set<string>([...REASONING_EFFORT_LEVELS, 'extrahigh'])

/** Defined Gemini variants and OpenAI compatibility suffixes; real model names stay intact. */
export function intelligenceModelName(model: string) {
  const name = model.trim().toLowerCase().replace(/^models\//, '')
  const gemini = name.replace(/^(gemini-.+)-(minimal|low|medium|high|xhigh|max|tiered)$/, '$1')
  if (gemini !== name) return gemini
  const id = name.split('/').at(-1) || name
  const parts = /^(gpt-.+?)[-_ ]+([a-z]+)$/.exec(id)
  if (!parts || !openAIReasoningSuffixes.has(parts[2]!)) return name
  const base = parts[1]!
  // Max is a genuine name in older Codex models, not a reasoning suffix.
  if (parts[2] === 'max' && !/^gpt-(?:5\.6(?:-(?:sol|terra|luna))?|6(?:\.[12])?(?:-(?:astra|sol|terra|luna))?)$/.test(base.replace(/[_ ]+/g, '-'))) return name
  return name.slice(0, name.length - id.length) + base
}

export function intelligenceInputModel(model: string) {
  const value = model.trim()
  return /^(models\/)?gemini-/i.test(value) || /^gpt-/i.test(value.split('/').at(-1) || '') ? intelligenceModelName(value) : value
}

export function intelligenceModelOptions(models: string[]) {
  return [...new Set(models.map(intelligenceInputModel).filter(Boolean))]
}

export function intelligenceExpectedFingerprint(model: string, bankModels: string[], mappings: OpenAIIntelligenceDetectionConfig['model_mappings'] = []) {
  const explicit = mappings.find(mapping => mapping.model === model && bankModels.includes(mapping.expected_model_id))?.expected_model_id
  const matched = explicit || bankModels.find(candidate => candidate === model) || bankModels.find(candidate => intelligenceModelName(candidate) === intelligenceModelName(model))
  if (matched) return matched
  const separator = model.lastIndexOf('/')
  const bare = model.slice(separator + 1)
  if (separator < 0 || !bare) return ''
  if (bankModels.includes(bare)) return bare
  const candidates = new Set(bankModels.filter(candidate => intelligenceModelName(candidate) === intelligenceModelName(bare)))
  return candidates.size === 1 ? [...candidates][0]! : ''
}

export const intelligenceUnavailableModelClass = 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-400'

export const intelligenceAttachmentAccept = 'image/png,image/jpeg,image/webp,application/pdf,text/plain,.txt'
const allowedTypes = new Set(['image/png', 'image/jpeg', 'image/webp', 'application/pdf', 'text/plain'])
const bytes = (value: string) => new TextEncoder().encode(value).length

/** Request models follow probe input normalization; fingerprint targets remain exact IDs. */
export function intelligenceDegradedModelRules(rules: OpenAIIntelligenceDegradedModelRule[] = []): OpenAIIntelligenceDegradedModelRule[] {
  return rules.map(rule => ({
    request_models: intelligenceModelOptions(rule.request_models),
    target_models: [...new Set(rule.target_models.map(model => model.trim()).filter(Boolean))],
  }))
}

export function intelligenceLinkedModels(models: string[]): string[] {
  return [...new Set(models.map(model => model.trim()).filter(Boolean))]
}

export function intelligenceLinkedModelRules(rules: OpenAIIntelligenceLinkedModelRule[] = []): OpenAIIntelligenceLinkedModelRule[] {
  return rules.map(rule => {
    const models = intelligenceLinkedModels(rule.request_models)
    return { id: rule.id.trim(), request_models: models, blocked_request_models: [...models] }
  })
}

export function defaultIntelligenceDetection(): OpenAIIntelligenceDetectionConfig {
  return { engine: 'lm-detector', enabled: false, global_default_enabled: false, bank_auto_update_enabled: false, parallel_requests: false, loose_mode: false, match_pass_rate: 60, mismatch_pass_rate: 95, request_error_retry_count: 1, auto_max_accounts: 4, auto_max_tasks_per_account: 2, interval_minutes: 20, trigger_mode: 'interval', condition_rules: [], history_count: 5, rules: [], model_mappings: [], degraded_model_rules: [], linked_model_rules: [], linked_model_rules_oauth_only: true }
}

/** Missing modes belong to legacy blocking rules; unknown values remain invalid. */
export function normalizeIntelligenceMode(mode: unknown): unknown {
  return mode === undefined || mode === '' ? 'enable' : mode
}

export function normalizeIntelligenceDetection(config: OpenAIIntelligenceDetectionConfig): OpenAIIntelligenceDetectionConfig {
  intelligenceEngine(config.engine)
  return {
    engine: 'lm-detector',
    ...(config.revision !== undefined ? { revision: config.revision } : {}),
    enabled: config.enabled,
    global_default_enabled: config.global_default_enabled === true,
    bank_auto_update_enabled: config.bank_auto_update_enabled === true,
    parallel_requests: config.parallel_requests === true,
    loose_mode: config.loose_mode === true,
    match_pass_rate: config.match_pass_rate === undefined ? 60 : config.match_pass_rate,
    mismatch_pass_rate: config.mismatch_pass_rate === undefined ? 95 : config.mismatch_pass_rate,
    request_error_retry_count: config.request_error_retry_count === undefined ? 1 : config.request_error_retry_count,
    auto_max_accounts: config.auto_max_accounts === 0 ? 4 : config.auto_max_accounts ?? 4,
    auto_max_tasks_per_account: config.auto_max_tasks_per_account === 0 ? 2 : config.auto_max_tasks_per_account ?? 2,
    interval_minutes: config.interval_minutes,
    history_count: config.history_count,
    degraded_model_rules: intelligenceDegradedModelRules(config.degraded_model_rules),
    linked_model_rules: intelligenceLinkedModelRules(config.linked_model_rules),
    linked_model_rules_oauth_only: config.linked_model_rules_oauth_only === undefined ? true : config.linked_model_rules_oauth_only,
    trigger_mode: config.trigger_mode ?? 'interval',
    condition_rules: (config.condition_rules ?? []).map(rule => ({ ...rule, keywords: [...rule.keywords], scope: rule.scope ?? 'account', on_trigger: rule.on_trigger ?? 'continue' })),
    model_mappings: (config.model_mappings ?? []).map(mapping => ({ ...mapping, model: intelligenceInputModel(mapping.model) })),
    rules: (config.rules ?? []).map(rule => ({
      ...rule,
      model: intelligenceInputModel(rule.model),
      mode: normalizeIntelligenceMode(rule.mode) as typeof rule.mode,
      attachments: (rule.attachments ?? []).map(attachment => ({ ...attachment })),
    })).filter((rule, index, all) => all.findIndex(item => item.model === rule.model) === index),
  }
}

export function intelligenceDetectionPayload(config: OpenAIIntelligenceDetectionConfig): OpenAIIntelligenceDetectionConfig {
  intelligenceEngine(config.engine)
  return {
    engine: 'lm-detector',
    ...(config.revision !== undefined ? { revision: config.revision } : {}),
    enabled: config.enabled,
    global_default_enabled: config.global_default_enabled === true,
    bank_auto_update_enabled: config.bank_auto_update_enabled === true,
    parallel_requests: config.parallel_requests === true,
    loose_mode: config.loose_mode === true,
    match_pass_rate: config.match_pass_rate === undefined ? 60 : config.match_pass_rate,
    mismatch_pass_rate: config.mismatch_pass_rate === undefined ? 95 : config.mismatch_pass_rate,
    request_error_retry_count: config.request_error_retry_count === undefined ? 1 : config.request_error_retry_count,
    auto_max_accounts: config.auto_max_accounts,
    auto_max_tasks_per_account: config.auto_max_tasks_per_account,
    degraded_model_rules: intelligenceDegradedModelRules(config.degraded_model_rules),
    linked_model_rules: intelligenceLinkedModelRules(config.linked_model_rules),
    linked_model_rules_oauth_only: config.linked_model_rules_oauth_only === undefined ? true : config.linked_model_rules_oauth_only,
    interval_minutes: config.interval_minutes,
    trigger_mode: config.trigger_mode ?? 'interval',
    condition_rules: (config.condition_rules ?? []).map(rule => ({ error_code: rule.error_code, keywords: rule.keywords.map(keyword => keyword.trim()).filter(Boolean), scope: rule.scope ?? 'account', duration_minutes: rule.duration_minutes, window_minutes: rule.window_minutes, threshold: rule.threshold, on_trigger: rule.on_trigger ?? 'continue', ...(rule.description?.trim() ? { description: rule.description.trim() } : {}) })),
    history_count: config.history_count,
    model_mappings: (config.model_mappings ?? []).map(mapping => ({ model: intelligenceInputModel(mapping.model), expected_model_id: mapping.expected_model_id.trim() })),
    rules: normalizeIntelligenceDetection(config).rules.map(rule => ({ model: intelligenceInputModel(rule.model), mode: normalizeIntelligenceMode(rule.mode) as typeof rule.mode })),
  }
}

/** Returns a translation suffix; the backend independently validates every attachment. */
export function validateIntelligenceDetection(config: OpenAIIntelligenceDetectionConfig, bankModels?: string[]): string | null {
  if (config.engine !== 'lm-detector') return 'invalidEngine'
  const matchPassRate = config.match_pass_rate === undefined ? 60 : config.match_pass_rate
  if (typeof matchPassRate !== 'number' || !Number.isFinite(matchPassRate) || matchPassRate < 0 || matchPassRate > 100) return 'invalidMatchPassRate'
  const mismatchPassRate = config.mismatch_pass_rate === undefined ? 95 : config.mismatch_pass_rate
  if (typeof mismatchPassRate !== 'number' || !Number.isFinite(mismatchPassRate) || mismatchPassRate < 0 || mismatchPassRate > 100) return 'invalidMismatchPassRate'
  const retryCount = config.request_error_retry_count === undefined ? 1 : config.request_error_retry_count
  if (typeof retryCount !== 'number' || !Number.isSafeInteger(retryCount) || retryCount < 0 || retryCount > Math.floor(Number.MAX_SAFE_INTEGER / 3) - 1) return 'invalidRequestErrorRetryCount'
  const autoMaxAccounts = config.auto_max_accounts
  if (typeof autoMaxAccounts !== 'number' || !Number.isInteger(autoMaxAccounts) || autoMaxAccounts < 1 || autoMaxAccounts > 64) return 'invalidAutoMaxAccounts'
  const autoMaxTasksPerAccount = config.auto_max_tasks_per_account
  if (typeof autoMaxTasksPerAccount !== 'number' || !Number.isInteger(autoMaxTasksPerAccount) || autoMaxTasksPerAccount < 1 || autoMaxTasksPerAccount > 20) return 'invalidAutoMaxTasksPerAccount'
  const degradedRules = intelligenceDegradedModelRules(config.degraded_model_rules)
  if (degradedRules.length > 20) return 'invalidDegradedRules'
  const degradedRequests = new Set<string>()
  for (const rule of degradedRules) {
    if (!rule.request_models.length) return 'invalidDegradedRequest'
    if ([rule.request_models, rule.target_models].some(models => models.length > 20 || models.some(model => bytes(model) > 256))) return 'invalidDegradedRules'
    for (const model of rule.request_models) {
      if (degradedRequests.has(model)) return 'duplicateDegradedRequest'
      degradedRequests.add(model)
    }
  }
  if (config.linked_model_rules_oauth_only !== undefined && typeof config.linked_model_rules_oauth_only !== 'boolean') return 'invalidLinkedOAuthOnly'
  const linkedRules = intelligenceLinkedModelRules(config.linked_model_rules)
  if (linkedRules.length > 20) return 'invalidLinkedRules'
  const linkedIds = new Set<string>()
  const linkedRequests = new Set<string>()
  for (const rule of linkedRules) {
    if (!rule.id || bytes(rule.id) > 128 || linkedIds.has(rule.id)) return 'invalidLinkedRules'
    linkedIds.add(rule.id)
    if (!rule.request_models.length) return 'invalidLinkedModels'
    if (rule.request_models.length > 20 || rule.request_models.some(model => bytes(model) > 256)) return 'invalidLinkedRules'
    if (!config.rules.some(item => intelligenceInputModel(item.model) === rule.request_models[0])) return 'invalidLinkedSource'
    for (const model of rule.request_models) {
      if (linkedRequests.has(model)) return 'duplicateLinkedRequest'
      linkedRequests.add(model)
    }
  }
  const trigger = config.trigger_mode ?? 'interval'
  if (!['interval', 'condition'].includes(trigger)) return 'invalidTriggerMode'
  const conditions = config.condition_rules ?? []
  if (conditions.length > 20 || (config.enabled && trigger === 'condition' && !conditions.length) || !conditions.every(isValidIntelligenceConditionRule)) return 'invalidConditions'
  if (!Number.isInteger(config.interval_minutes) || config.interval_minutes < 1 || config.interval_minutes > 1440) return 'invalidInterval'
  if (!Number.isInteger(config.history_count) || config.history_count < 1 || config.history_count > 10) return 'invalidHistory'
  if (config.rules.length > 20 || (config.enabled && !config.rules.length)) return 'invalidRules'
  const mappedModels = new Set<string>()
  for (const mapping of config.model_mappings ?? []) {
    const model = mapping.model.trim()
    const expected = mapping.expected_model_id.trim()
    if (!model || bytes(model) > 256 || mappedModels.has(model)) return 'invalidMappingModel'
    if (!expected || bytes(expected) > 256 || (bankModels && !bankModels.includes(expected))) return 'invalidMappingTarget'
    mappedModels.add(model)
  }
  const models = new Set<string>()
  for (const rule of config.rules) {
    if (!['observe', 'enable', 'disabled'].includes(String(normalizeIntelligenceMode(rule.mode)))) return 'invalidMode'
    const model = rule.model.trim()
    if (!model || bytes(model) > 256 || models.has(model)) return 'invalidModel'
    models.add(model)
  }
  return null
}

export async function readIntelligenceAttachment(file: File): Promise<OpenAIIntelligenceAttachment> {
  const mime = file.type || (/\.txt$/i.test(file.name) ? 'text/plain' : '')
  if (!allowedTypes.has(mime) || file.size < 1 || file.size > 2 * 1024 * 1024) throw new Error('invalidAttachments')
  const data = await new Promise<string>((resolve, reject) => {
    const reader = new FileReader()
    reader.onerror = () => reject(new Error('readFailed'))
    reader.onload = () => resolve(String(reader.result).split(',')[1] || '')
    reader.readAsDataURL(file)
  })
  const binary = atob(data)
  const content = Uint8Array.from(binary, char => char.charCodeAt(0))
  const starts = (...signature: number[]) => signature.every((byte, index) => content[index] === byte)
  if ((mime === 'image/png' && !starts(137, 80, 78, 71, 13, 10, 26, 10)) ||
      (mime === 'image/jpeg' && !starts(255, 216, 255)) ||
      (mime === 'image/webp' && !(starts(82, 73, 70, 70) && binary.slice(8, 12) === 'WEBP')) ||
      (mime === 'application/pdf' && !binary.startsWith('%PDF-'))) throw new Error('invalidAttachments')
  if (mime === 'text/plain') {
    try {
      if (new TextDecoder('utf-8', { fatal: true }).decode(content).includes('\0')) throw new Error()
    } catch { throw new Error('invalidAttachments') }
  }
  return { filename: file.name, mime_type: mime, size: file.size, data_base64: data }
}
