import type { OpenAIExcelToolFilter } from '@/api/admin/settings'

export function defaultExcelToolFilter(): OpenAIExcelToolFilter {
  return { mode: 'whitelist', names: [] }
}

export function cloneExcelToolFilter(value: OpenAIExcelToolFilter): OpenAIExcelToolFilter {
  return { mode: value.mode, names: [...value.names] }
}

// Python str.strip() whitespace; JS trim() differs for U+0085, U+001C–001F and BOM.
// eslint-disable-next-line no-control-regex -- Python explicitly strips these ASCII whitespace controls.
const surroundingWhitespace = /^[\u0009-\u000d\u001c-\u0020\u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]+|[\u0009-\u000d\u001c-\u0020\u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]+$/gu
const trimName = (name: string) => name.replace(surroundingWhitespace, '')
const invalid = (key: string): never => { throw new Error(key) }

export function validateExcelToolFilter(value: unknown): OpenAIExcelToolFilter {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return invalid('toolFilterInvalidConfig')
  const config = value as Record<string, unknown>
  if (!['whitelist', 'blacklist', 'off'].includes(config.mode as string) || !Array.isArray(config.names)) {
    return invalid('toolFilterInvalidConfig')
  }
  const names: string[] = []
  const seen = new Set<string>()
  for (const entry of config.names) {
    if (typeof entry !== 'string') return invalid('toolFilterInvalidName')
    const name = trimName(entry)
    // Reject only certain invalid ASCII forms locally. Unicode identifier rules are
    // authoritative on the server and can be newer than the browser's Unicode data.
    if (!name || /^[.\-0-9]/u.test(name) || /[^\w.\-\u0080-\u{10ffff}]/u.test(name) ||
      [...name].some(char => { const point = char.codePointAt(0)!; return point >= 0xd800 && point <= 0xdfff })) {
      return invalid('toolFilterInvalidName')
    }
    if (!seen.has(name)) { seen.add(name); names.push(name) }
  }
  return { mode: config.mode as OpenAIExcelToolFilter['mode'], names }
}

export function excelToolFilterFromDraft(mode: OpenAIExcelToolFilter['mode'], namesText: string): OpenAIExcelToolFilter {
  return validateExcelToolFilter({ mode, names: namesText.split(/\r\n?|\n/u).filter(name => trimName(name) !== '') })
}

export function excelToolFilterNeedsConfirmation(value: OpenAIExcelToolFilter): boolean {
  return value.mode === 'off' || (value.mode === 'blacklist' && value.names.length === 0)
}
