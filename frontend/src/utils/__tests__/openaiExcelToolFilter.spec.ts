import { describe, expect, it } from 'vitest'
import { cloneExcelToolFilter, defaultExcelToolFilter, excelToolFilterFromDraft, excelToolFilterNeedsConfirmation, validateExcelToolFilter } from '../openaiExcelToolFilter'

describe('Excel extra tool filter', () => {
  it('creates isolated default and cloned lists', () => {
    const config = defaultExcelToolFilter()
    const clone = cloneExcelToolFilter(config)
    clone.names.push('private.compute')
    expect(config).toEqual({ mode: 'whitelist', names: [] })
    expect(defaultExcelToolFilter()).toEqual(config)
  })

  it.each(['whitelist', 'blacklist', 'off'])('normalizes one shared list for %s without folding case or namespaces', mode => {
    expect(validateExcelToolFilter({ mode, names: [' private.compute ', 'private.compute', 'Private.compute', '执行.计算', 'leaf-name'] }))
      .toEqual({ mode, names: ['private.compute', 'Private.compute', '执行.计算', 'leaf-name'] })
  })

  it.each(['whitelist', 'blacklist', 'off'] as const)('uses the complete Python 3.12 whitespace set in %s mode', mode => {
    const points = [0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x1c, 0x1d, 0x1e, 0x1f, 0x20, 0x85, 0xa0, 0x1680,
      0x2000, 0x2001, 0x2002, 0x2003, 0x2004, 0x2005, 0x2006, 0x2007, 0x2008, 0x2009, 0x200a,
      0x2028, 0x2029, 0x202f, 0x205f, 0x3000]
    const names = points.map((point, index) => `${String.fromCodePoint(point)}tool_${index}${String.fromCodePoint(point)}`)
    expect(validateExcelToolFilter({ mode, names }).names).toEqual(points.map((_, index) => `tool_${index}`))
    expect(excelToolFilterFromDraft(mode, '\u001c\u001dname\u001e\u001f\u0085\u00a0').names).toEqual(['name'])
  })

  it.each(['\ufeff', '\u180e', '\u200b'])('preserves non-stripped character %j for authoritative server validation', char => {
    const name = `${char}name${char}`
    for (const mode of ['whitelist', 'blacklist', 'off'] as const) {
      expect(validateExcelToolFilter({ mode, names: [` ${name} `] }).names).toEqual([name])
      expect(excelToolFilterFromDraft(mode, ` ${name} `).names).toEqual([name])
      expect(excelToolFilterFromDraft(mode, char).names).toEqual([char])
    }
  })

  it.each(['执行', '℘compute', '℮tool', 'a·b', 'a\u0387b', 'a\u1369b', 'a\u19dab', 'a\u0301', '𐐀tool', '\u1885tool', 'a\u200cb', 'a\u{31350}'])('defers Unicode identifier boundaries to the authoritative server: %s', name => {
    expect(validateExcelToolFilter({ mode: 'whitelist', names: [name] }).names).toEqual([name])
  })

  it.each([null, [], {}, { mode: 'OFF', names: [] }, { mode: 'off' }, { names: [] }, { mode: 'blacklist', names: null }, { mode: 'off', names: 'name' }])('rejects malformed complete replacements: %j', value => {
    expect(() => validateExcelToolFilter(value)).toThrow('toolFilterInvalidConfig')
  })

  it.each(['', ' ', '.', '-name', '1name', 'a*b', 'a?b', 'a/b', 'a b', '\ud800', 'a\udfff'])('helps reject definitely invalid name %j', name => {
    expect(() => validateExcelToolFilter({ mode: 'whitelist', names: [name] })).toThrow('toolFilterInvalidName')
  })

  it('rejects non-string entries in every mode', () => {
    for (const mode of ['whitelist', 'blacklist', 'off']) {
      expect(() => validateExcelToolFilter({ mode, names: ['valid', 1] })).toThrow('toolFilterInvalidName')
    }
  })

  it('accepts empty lists and parses line-separated drafts without changing exact names', () => {
    expect(excelToolFilterFromDraft('blacklist', '\n\r\n')).toEqual({ mode: 'blacklist', names: [] })
    expect(excelToolFilterFromDraft('whitelist', ' a.b\r\na.b\nA.b\n执行-tool ')).toEqual({ mode: 'whitelist', names: ['a.b', 'A.b', '执行-tool'] })
  })

  it('requires confirmation exactly when a submitted change enables all extra names', () => {
    expect(excelToolFilterNeedsConfirmation({ mode: 'off', names: ['retained'] })).toBe(true)
    expect(excelToolFilterNeedsConfirmation({ mode: 'blacklist', names: [] })).toBe(true)
    expect(excelToolFilterNeedsConfirmation({ mode: 'blacklist', names: ['blocked'] })).toBe(false)
    expect(excelToolFilterNeedsConfirmation(defaultExcelToolFilter())).toBe(false)
  })
})
