export interface TempUnschedRuleForm {
  error_code: string | number | null
  keywords: string
  duration_minutes: number | null
  description: string
  scope?: 'model' | 'account'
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
