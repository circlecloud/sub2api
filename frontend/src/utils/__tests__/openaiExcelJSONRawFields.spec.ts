import { describe, expect, it } from 'vitest'
import {
  cloneExcelJSONRawFields,
  createExcelJSONRawMethodRow,
  defaultExcelJSONRawFields,
  excelJSONRawFieldsFromDraft,
  excelJSONRawFieldsSnapshot,
  excelJSONRawMethodRows,
  escapeExcelJSONRawName,
  excelJSONRawTagLabel,
  preserveExcelJSONRawLineEndings,
  validateExcelJSONRawFields,
} from '../openaiExcelJSONRawFields'

const emptyGroups = () => ({ code: [], references: [], extended_summary: [] })

describe('JSON RAW field configuration', () => {
  it('creates independent complete defaults and deep clones method groups', () => {
    const defaults = defaultExcelJSONRawFields()
    expect(defaults).toEqual({
      code: ['code', 'content', 'command', 'cmd', 'query', 'pattern'], references: [],
      extended_summary: ['explanation', 'description', 'path', 'cwd', 'workdir'], methods: {},
    })
    defaults.code.pop()
    expect(defaultExcelJSONRawFields().code).toHaveLength(6)
    defaults.methods.Run = { code: ['Source'], references: [], extended_summary: [] }
    const clone = cloneExcelJSONRawFields(defaults)
    clone.methods.Run!.code.push('Body')
    clone.references.push('Reference')
    expect(defaults.methods.Run!.code).toEqual(['Source'])
    expect(defaults.references).toEqual([])
  })

  it('preserves exact case, spaces, Unicode and empty groups without merging method overrides', () => {
    const fields = { code: ['Code', 'code', ' '], references: [], extended_summary: ['meta/path'], methods: { 'Excel.Run': emptyGroups(), Run: { code: ['𠮷'.repeat(128)], references: [], extended_summary: [] } } }
    expect(validateExcelJSONRawFields(fields)).toEqual(fields)
    const row = createExcelJSONRawMethodRow('Excel.Run')
    expect(excelJSONRawFieldsFromDraft(defaultExcelJSONRawFields(), [row]).methods).toEqual({ 'Excel.Run': emptyGroups() })
    expect(validateExcelJSONRawFields(emptyGroups()).methods).toEqual({})
    const special = createExcelJSONRawMethodRow('__proto__', { code: ['source'], references: [], extended_summary: [] })
    expect(Object.keys(excelJSONRawFieldsFromDraft(emptyGroups(), [special]).methods)).toEqual(['__proto__'])
  })

  it('preserves legacy special names when ordinary draft rows are serialized', () => {
    const groups = { code: ['line\r\ncode', 'literal\\n', ' surrounding '], references: ['\t'], extended_summary: ['"quoted"'] }
    const fields = { ...groups, methods: { ['Excel.\r\nRun\t']: { ...emptyGroups(), code: ['\u200b'] } } }
    const rows = excelJSONRawMethodRows(fields)
    expect(excelJSONRawFieldsFromDraft(fields, rows)).toEqual(fields)
    expect(rows[0]?.name).toBe('Excel.\r\nRun\t')
  })

  it.each([
    { previous: 'Excel.\r\nRun\t', next: 'Excel.\nExecute\t', expected: 'Excel.\r\nExecute\t' },
    { previous: 'Excel.\r\nRun\rTail', next: 'Sheet.\nRun\nTail', expected: 'Sheet.\r\nRun\rTail' },
    { previous: 'A\r\nB\rC\nD', next: 'A\nB2\nC\nD', expected: 'A\r\nB2\rC\nD' },
    { previous: 'A\r\nB', next: 'A\nnew\nB', expected: 'A\r\nnew\nB' },
    { previous: 'A\rB', next: 'A\nB+', expected: 'A\rB+' },
    { previous: 'A\r\nB\rC', next: 'A\nB\nC', expected: 'A\r\nB\rC' },
    { previous: 'A\r\nB', next: 'AB', expected: 'AB' },
    { previous: 'A\r\nB', next: 'A B', expected: 'A B' },
    { previous: '𠮷\r\nRun', next: '𠮷\nExecute', expected: '𠮷\r\nExecute' },
    { previous: 'Excel.Run', next: 'Excel.Execute', expected: 'Excel.Execute' },
  ])('preserves original line endings outside the edited span: $previous', ({ previous, next, expected }) => {
    expect(preserveExcelJSONRawLineEndings(previous, next)).toBe(expected)
  })

  it('escapes controls for display and distinguishes ordinary literal backslashes', () => {
    const controls = 'line\r\nname\tend'
    const literal = 'line\\r\\nname\\tend'
    expect(escapeExcelJSONRawName(controls)).toBe('"line\\r\\nname\\tend"')
    expect(escapeExcelJSONRawName(literal)).toBe('"line\\\\r\\\\nname\\\\tend"')
    expect(excelJSONRawTagLabel(controls)).toBe(JSON.stringify(controls))
    expect(excelJSONRawTagLabel(literal)).toBe(JSON.stringify(literal))
    expect(excelJSONRawTagLabel('\u200b')).toBe('"\\u200b"')
  })

  it.each([
    { code: ['same', 'same'] }, { code: ['same'], references: ['same'] },
    { code: ['same'], extended_summary: ['same'] }, { references: ['same'], extended_summary: ['same'] },
  ])('rejects duplicates within and across field groups: %j', groups => {
    expect(() => validateExcelJSONRawFields({ ...emptyGroups(), ...groups })).toThrow('jsonRawDuplicateField')
  })

  it.each(['', 'a/b', '𠮷'.repeat(129), '\ud800', '\udfff'])('rejects invalid code/reference names: %j', name => {
    expect(() => validateExcelJSONRawFields({ ...emptyGroups(), code: [name] })).toThrow('jsonRawInvalidField')
    expect(() => validateExcelJSONRawFields({ ...emptyGroups(), references: [name] })).toThrow('jsonRawInvalidField')
  })

  it('enforces 64 fields per group and strict list/object shapes', () => {
    const code = Array.from({ length: 64 }, (_, index) => `code${index}`)
    expect(validateExcelJSONRawFields({ ...emptyGroups(), code }).code).toEqual(code)
    expect(() => validateExcelJSONRawFields({ ...emptyGroups(), code: [...code, 'extra'] })).toThrow('jsonRawTooManyFields')
    for (const value of [null, [], { code: [] }, { ...emptyGroups(), extra: [] }, { ...emptyGroups(), methods: null }, { ...emptyGroups(), code: 'code' }, { ...emptyGroups(), methods: { Run: { code: [], references: [] } } }]) {
      expect(() => validateExcelJSONRawFields(value)).toThrow('jsonRawInvalidConfig')
    }
  })

  it('validates method names, case-insensitive uniqueness and 32 method bounds', () => {
    for (const name of ['', 'Run*', 'Run?', '𠮷'.repeat(129), '\ud800']) {
      expect(() => excelJSONRawFieldsFromDraft(emptyGroups(), [createExcelJSONRawMethodRow(name)])).toThrow('jsonRawInvalidMethod')
    }
    expect(() => excelJSONRawFieldsFromDraft(emptyGroups(), [createExcelJSONRawMethodRow('Excel.Run'), createExcelJSONRawMethodRow('EXCEL.RUN')])).toThrow('jsonRawDuplicateMethod')
    const methods = Object.fromEntries(Array.from({ length: 32 }, (_, index) => [`Method${index}`, emptyGroups()]))
    expect(Object.keys(validateExcelJSONRawFields({ ...emptyGroups(), methods }).methods)).toHaveLength(32)
    expect(() => validateExcelJSONRawFields({ ...emptyGroups(), methods: { ...methods, Extra: emptyGroups() } })).toThrow('jsonRawTooManyMethods')
  })

  it('limits compact UTF-8 configuration bytes and treats method ordering as unchanged', () => {
    const groups = { code: Array.from({ length: 64 }, (_, index) => `${index}${'界'.repeat(125)}`), references: [], extended_summary: [] }
    const methods = Object.fromEntries(Array.from({ length: 6 }, (_, index) => [`Method${index}`, groups]))
    expect(() => validateExcelJSONRawFields({ ...emptyGroups(), methods })).toThrow('jsonRawTooLarge')
    expect(excelJSONRawFieldsSnapshot({ ...emptyGroups(), methods: { B: groups, A: emptyGroups() } })).toBe(
      excelJSONRawFieldsSnapshot({ ...emptyGroups(), methods: { A: emptyGroups(), B: groups } }),
    )
  })
})
