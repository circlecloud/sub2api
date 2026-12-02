import { describe, expect, it } from 'vitest'
import en from '../locales/en/admin/settings'
import zh from '../locales/zh/admin/settings'

const cases = [
  { locale: 'en', messages: en.settings.openaiExcel, scope: 'native Excel conversion', undeclared: 'undeclared', constraints: 'call constraints', exact: 'case-sensitively' },
  { locale: 'zh', messages: zh.settings.openaiExcel, scope: '原生 Excel 转换', undeclared: '未声明', constraints: '调用约束', exact: '区分大小写' },
]

describe('Excel tool filter locale contract', () => {
  it.each(cases)('labels modes and explains scope, undeclared tools and call constraints in $locale', ({ messages, scope, undeclared, constraints, exact }) => {
    for (const key of ['toolFilterTitle', 'toolFilterMode', 'toolFilterWhitelist', 'toolFilterBlacklist', 'toolFilterOff', 'toolFilterNames', 'toolFilterUnavailable', 'toolFilterInvalidConfig', 'toolFilterInvalidName', 'toolFilterNamesPlaceholder', 'toolFilterPendingName', 'toolFilterConfirmTitle'] as const) {
      expect(messages[key].length).toBeGreaterThan(0)
    }
    expect(messages.toolFilterHint).toContain(scope)
    expect(messages.toolFilterHint).toContain(undeclared)
    expect(messages.toolFilterHint).toContain(constraints)
    expect(messages.toolFilterNamesHint).toContain(exact)
  })

  it.each(cases)('describes expanded admission and retained constraints before saving in $locale', ({ messages, scope, undeclared, constraints }) => {
    for (const text of [messages.toolFilterConfirmOff, messages.toolFilterConfirmEmptyBlacklist]) {
      expect(text).toContain(scope)
      expect(text).toContain(undeclared)
      expect(text).toContain(constraints)
    }
    expect(en.settings.openaiExcel.toolFilterHint).toContain('cannot revoke declared tools')
    expect(zh.settings.openaiExcel.toolFilterHint).toContain('已声明工具不受名单撤销')
    expect(en.settings.openaiExcel.toolFilterConfirmOff).toContain('list is retained')
    expect(zh.settings.openaiExcel.toolFilterConfirmOff).toContain('名单将保留')
  })
})
