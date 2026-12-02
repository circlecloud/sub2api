import type { IntelligenceConditionRule } from '@/types'

export interface TempUnschedRuleForm {
  error_code: string | number | null
  keywords: string
  duration_minutes: number | null
  description: string
  scope?: 'model' | 'account'
  window_minutes?: number | null
  threshold?: number | null
  on_trigger?: 'continue' | 'pause'
}

export const splitTempUnschedKeywords = (value: string) => value.split(/[,;]/).map(item => item.trim()).filter(Boolean)

export function parseTempUnschedErrorCodes(value: TempUnschedRuleForm['error_code']): number[] | null {
  if (value === null) return null
  const parts = String(value).split(',').map(item => item.trim())
  if (parts.some(item => !/^\d+$/.test(item))) return null
  const codes = parts.map(Number)
  if (codes.some(code => !Number.isInteger(code) || (code !== 0 && (code < 100 || code > 599)))) return null
  return [...new Set(codes)]
}

export function isValidTempUnschedRule(rule: TempUnschedRuleForm): boolean {
  const duration = Number(rule.duration_minutes)
  return parseTempUnschedErrorCodes(rule.error_code) !== null && Number.isFinite(duration) && duration >= 1
}

export const defaultIntelligenceConditionForm = (): TempUnschedRuleForm => ({ error_code: 429, keywords: 'Rate limit exceeded', duration_minutes: 30, description: '', scope: 'model', window_minutes: 5, threshold: 10, on_trigger: 'continue' })

export function intelligenceConditionForm(rules: IntelligenceConditionRule[]): TempUnschedRuleForm[] {
  return rules.map(rule => ({ ...rule, keywords: rule.keywords.join(', '), description: rule.description ?? '', scope: rule.scope ?? 'account', on_trigger: rule.on_trigger ?? 'continue' }))
}

export function isValidIntelligenceConditionRule(rule: IntelligenceConditionRule): boolean {
  const integer = (value: number, max: number) => Number.isInteger(value) && value >= 1 && value <= max
  return Number.isInteger(rule.error_code) && rule.error_code >= 400 && rule.error_code <= 599 &&
    integer(rule.duration_minutes, 1440) && integer(rule.window_minutes, 1440) && integer(rule.threshold, 1000) &&
    ['account', 'model'].includes(rule.scope ?? 'account') && ['continue', 'pause'].includes(rule.on_trigger ?? 'continue') &&
    Array.isArray(rule.keywords) && rule.keywords.length <= 20 && rule.keywords.every(keyword => typeof keyword === 'string' && [...keyword.trim()].length <= 200)
}

export function buildIntelligenceConditionRules(rules: TempUnschedRuleForm[]): IntelligenceConditionRule[] | null {
  const expanded = rules.flatMap(rule => {
    const codes = parseTempUnschedErrorCodes(rule.error_code)
    return codes ? codes.map(error_code => ({ error_code, keywords: splitTempUnschedKeywords(rule.keywords), duration_minutes: Number(rule.duration_minutes), scope: rule.scope ?? 'account', window_minutes: Number(rule.window_minutes), threshold: Number(rule.threshold), on_trigger: rule.on_trigger ?? 'continue', ...(rule.description.trim() ? { description: rule.description.trim() } : {}) })) : []
  })
  if (rules.some(rule => parseTempUnschedErrorCodes(rule.error_code) === null) || expanded.length > 20 || !expanded.every(isValidIntelligenceConditionRule)) return null
  return expanded
}

export function buildTempUnschedRules(rules: TempUnschedRuleForm[]) {
  // Reject the complete form rather than silently saving only its valid rows.
  if (!rules.every(isValidTempUnschedRule)) return []
  return rules.flatMap(rule => {
    const codes = parseTempUnschedErrorCodes(rule.error_code)!
    return codes.map(errorCode => ({
      error_code: errorCode,
      keywords: splitTempUnschedKeywords(rule.keywords),
      duration_minutes: Math.trunc(Number(rule.duration_minutes)),
      description: rule.description.trim(),
      scope: rule.scope ?? (errorCode === 401 ? 'account' : 'model')
    }))
  })
}
