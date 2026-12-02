import type { OpenAIExcelJSONRawFieldGroups, OpenAIExcelJSONRawFields } from '@/api/admin/settings'

export const excelJSONRawFieldGroups = ['code', 'references', 'extended_summary'] as const
export type ExcelJSONRawFieldGroup = typeof excelJSONRawFieldGroups[number]
export interface ExcelJSONRawMethodRow extends OpenAIExcelJSONRawFieldGroups {
  id: number
  name: string
}

export function defaultExcelJSONRawFields(): OpenAIExcelJSONRawFields {
  return {
    code: ['code', 'content', 'command', 'cmd', 'query', 'pattern'],
    references: [],
    extended_summary: ['explanation', 'description', 'path', 'cwd', 'workdir'],
    methods: {},
  }
}

export function cloneExcelJSONRawGroups(value: OpenAIExcelJSONRawFieldGroups): OpenAIExcelJSONRawFieldGroups {
  return { code: [...value.code], references: [...value.references], extended_summary: [...value.extended_summary] }
}

export function cloneExcelJSONRawFields(value: OpenAIExcelJSONRawFields): OpenAIExcelJSONRawFields {
  return {
    ...cloneExcelJSONRawGroups(value),
    methods: Object.fromEntries(Object.entries(value.methods).map(([name, groups]) => [name, cloneExcelJSONRawGroups(groups)])),
  }
}

const isObject = (value: unknown): value is Record<string, unknown> => value !== null && typeof value === 'object' && !Array.isArray(value)
const hasKeys = (value: Record<string, unknown>, keys: readonly string[]) => Object.keys(value).length === keys.length && keys.every(key => Object.prototype.hasOwnProperty.call(value, key))
const validName = (value: unknown): value is string => typeof value === 'string' && [...value].length > 0 && [...value].length <= 128 &&
  ![...value].some(char => { const point = char.codePointAt(0)!; return point >= 0xd800 && point <= 0xdfff })
const invalid = (key: string): never => { throw new Error(key) }

export function escapeExcelJSONRawName(name: string): string {
  return JSON.stringify(name).replace(/[\p{Cc}\p{Cf}\p{Zl}\p{Zp}\p{Zs}]/gu, char => char === ' ' ? char
    : char.split('').map(unit => `\\u${unit.charCodeAt(0).toString(16).padStart(4, '0')}`).join(''))
}

// Textareas display CR and CRLF as LF. Preserve original line endings outside the edited span.
export function preserveExcelJSONRawLineEndings(previous: string, next: string): string {
  if (!previous.includes('\r')) return next
  const displayed = previous.replace(/\r\n?/g, '\n')
  if (displayed === next) return previous
  let start = 0
  while (start < displayed.length && start < next.length && displayed[start] === next[start]) start++
  let oldEnd = displayed.length
  let newEnd = next.length
  while (oldEnd > start && newEnd > start && displayed[oldEnd - 1] === next[newEnd - 1]) { oldEnd--; newEnd-- }
  function originalOffset(displayOffset: number) {
    let offset = 0
    for (let index = 0; index < displayOffset; index++, offset++) {
      if (previous[offset] === '\r' && previous[offset + 1] === '\n') offset++
    }
    return offset
  }
  return previous.slice(0, originalOffset(start)) + next.slice(start, newEnd) + previous.slice(originalOffset(oldEnd))
}

export function excelJSONRawTagLabel(name: string): string {
  return name.trim() === name && !/["\\]/u.test(name) && !/[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/u.test(name) && !/[^\S ]/u.test(name)
    ? name : escapeExcelJSONRawName(name)
}

// Match the reference configuration contract without trimming or normalizing parameter names.
export function validateExcelJSONRawGroups(value: unknown): OpenAIExcelJSONRawFieldGroups {
  if (!isObject(value) || !hasKeys(value, excelJSONRawFieldGroups)) return invalid('jsonRawInvalidConfig')
  const seen = new Set<string>()
  for (const group of excelJSONRawFieldGroups) {
    const names = value[group]
    if (!Array.isArray(names)) return invalid('jsonRawInvalidConfig')
    if (names.length > 64) return invalid('jsonRawTooManyFields')
    for (const name of names) {
      if (!validName(name) || (group !== 'extended_summary' && name.includes('/'))) return invalid('jsonRawInvalidField')
      if (seen.has(name)) return invalid('jsonRawDuplicateField')
      seen.add(name)
    }
  }
  return cloneExcelJSONRawGroups(value as unknown as OpenAIExcelJSONRawFieldGroups)
}

export function excelJSONRawMethodNameError(name: string, names: string[]): string {
  if (!validName(name) || /[*?]/u.test(name)) return 'jsonRawInvalidMethod'
  return names.filter(other => other.toLowerCase() === name.toLowerCase()).length > 1 ? 'jsonRawDuplicateMethod' : ''
}

export function validateExcelJSONRawFields(value: unknown): OpenAIExcelJSONRawFields {
  if (!isObject(value) || !(hasKeys(value, excelJSONRawFieldGroups) || hasKeys(value, [...excelJSONRawFieldGroups, 'methods']))) return invalid('jsonRawInvalidConfig')
  const groups = validateExcelJSONRawGroups(Object.fromEntries(excelJSONRawFieldGroups.map(group => [group, value[group]])))
  const methods = Object.prototype.hasOwnProperty.call(value, 'methods') ? value.methods : {}
  if (!isObject(methods)) return invalid('jsonRawInvalidConfig')
  const names = Object.keys(methods)
  if (names.length > 32) return invalid('jsonRawTooManyMethods')
  const result: OpenAIExcelJSONRawFields = {
    ...groups,
    methods: Object.fromEntries(Object.entries(methods).map(([name, fields]) => {
      const error = excelJSONRawMethodNameError(name, names)
      if (error) return invalid(error)
      return [name, validateExcelJSONRawGroups(fields)]
    })),
  }
  if (new TextEncoder().encode(JSON.stringify(result)).length > 128 * 1024) return invalid('jsonRawTooLarge')
  return result
}

let methodRowID = 0
export function createExcelJSONRawMethodRow(name = '', groups: OpenAIExcelJSONRawFieldGroups = { code: [], references: [], extended_summary: [] }): ExcelJSONRawMethodRow {
  return { id: ++methodRowID, name, ...cloneExcelJSONRawGroups(groups) }
}

export function excelJSONRawMethodRows(value: OpenAIExcelJSONRawFields): ExcelJSONRawMethodRow[] {
  return Object.entries(value.methods).map(([name, groups]) => createExcelJSONRawMethodRow(name, groups))
}

export function excelJSONRawFieldsFromDraft(groups: OpenAIExcelJSONRawFieldGroups, rows: ExcelJSONRawMethodRow[]): OpenAIExcelJSONRawFields {
  if (rows.length > 32) return invalid('jsonRawTooManyMethods')
  const names = rows.map(row => row.name)
  for (const row of rows) {
    const error = excelJSONRawMethodNameError(row.name, names)
    if (error) return invalid(error)
  }
  return validateExcelJSONRawFields({
    ...cloneExcelJSONRawGroups(groups),
    methods: Object.fromEntries(rows.map(row => [row.name, cloneExcelJSONRawGroups(row)])),
  })
}

export function excelJSONRawFieldsSnapshot(value: OpenAIExcelJSONRawFields): string {
  return JSON.stringify({
    ...cloneExcelJSONRawGroups(value),
    methods: Object.entries(value.methods).sort(([left], [right]) => left < right ? -1 : left > right ? 1 : 0),
  })
}
