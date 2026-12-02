import { describe, expect, it } from 'vitest'
import en from '../locales/en/admin/settings'
import zh from '../locales/zh/admin/settings'

const cases = [
  {
    locale: 'en',
    messages: en.settings.openaiExcel,
    fieldsHint: 'Configure parameter field groups, with per-tool overrides.',
    methodsHint: 'Set dedicated groups by tool name to fully replace the default groups.',
    advancedInput: 'Advanced input',
  },
  {
    locale: 'zh',
    messages: zh.settings.openaiExcel,
    fieldsHint: '设置参数字段分组，可按工具单独覆盖。',
    methodsHint: '按工具名设置专用分组，完整替换默认分组。',
    advancedInput: '高级输入',
  },
]

describe('JSON RAW field routing guidance', () => {
  it.each(cases)('describes field grouping and per-tool overrides in $locale', ({ messages, fieldsHint }) => {
    expect(messages.jsonRawFieldsHint).toBe(fieldsHint)
  })

  it.each(cases)('explains method replacement and labels advanced input in $locale', ({ messages, methodsHint, advancedInput }) => {
    expect(messages.jsonRawMethodsHint).toBe(methodsHint)
    expect(messages.jsonRawEscapedInput).toBe(advancedInput)
  })
})
