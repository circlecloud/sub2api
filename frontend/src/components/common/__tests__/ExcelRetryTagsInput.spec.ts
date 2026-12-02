import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import ExcelRetryTagsInput, { normalizeExcelRetryTags, type ExcelRetryTagKind } from '../ExcelRetryTagsInput.vue'

describe('Excel retry tags', () => {
  it('preserves interval order and repetitions up to ten items', () => {
    const intervals = [1, 300, 1, 300, 1, 300, 1, 300, 1, 300]
    expect(normalizeExcelRetryTags(intervals, 'intervals')).toEqual(intervals)
    expect(normalizeExcelRetryTags(intervals, 'intervals')).not.toBe(intervals)
  })

  it('deduplicates HTTP codes and accepts twenty distinct codes and both boundaries', () => {
    const codes = [400, 599, ...Array.from({ length: 18 }, (_, i) => 401 + i)]
    expect(normalizeExcelRetryTags([...codes, 400], 'status')).toEqual(codes)
  })

  it('trims SSE codes without folding case or changing internal whitespace', () => {
    const codes = ['Code', 'code', 'internal space', 'x'.repeat(128), ...Array.from({ length: 16 }, (_, i) => `code_${i}`)]
    expect(normalizeExcelRetryTags([...codes.map(code => ` ${code} `), 'Code'], 'sse')).toEqual(codes)
    expect(normalizeExcelRetryTags(['界'.repeat(128)], 'sse')).toEqual(['界'.repeat(128)])
  })

  it.each<ExcelRetryTagKind>(['intervals', 'status', 'sse'])('accepts explicit empty %s but rejects non-arrays', kind => {
    expect(normalizeExcelRetryTags([], kind)).toEqual([])
    for (const value of [undefined, null, '', {}, 429]) {
      expect(() => normalizeExcelRetryTags(value, kind)).toThrow()
    }
  })

  it.each([
    ['intervals', [1, 0, 2]], ['intervals', [301]], ['intervals', [1.5]], ['intervals', ['1']],
    ['intervals', Array(11).fill(1)], ['status', [399]], ['status', [600]], ['status', [429, '503']],
    ['status', Array.from({ length: 21 }, (_, i) => 400 + i)],
    ['sse', ['valid', ' ', 'another']], ['sse', ['x'.repeat(129)]], ['sse', [429]],
    ['sse', Array.from({ length: 21 }, (_, i) => `code_${i}`)],
  ] as [ExcelRetryTagKind, unknown][])('rejects all invalid items for %s: %j', (kind, values) => {
    expect(() => normalizeExcelRetryTags(values, kind)).toThrow()
  })

  it('keeps malformed loaded values visible until explicitly removed', async () => {
    const wrapper = mount(ExcelRetryTagsInput, { props: { modelValue: [1, 0, 2], kind: 'intervals', errorMessage: 'Invalid intervals', inputAriaLabel: 'Intervals', removeAriaLabel: 'Remove' } })
    expect(wrapper.findAll('[data-testid="retry-tag-value"]').map(tag => tag.text())).toEqual(['1', '0', '2'])
    expect(wrapper.get('[role="alert"]').text()).toBe('Invalid intervals')
    await wrapper.findAll('button')[1]!.trigger('click')
    expect(wrapper.emitted('update:modelValue')).toEqual([[[1, 2]]])
    wrapper.unmount()
  })

  it('pastes newline-separated SSE codes without losing separators or case', async () => {
    const wrapper = mount(ExcelRetryTagsInput, { props: { modelValue: [], kind: 'sse', errorMessage: 'Invalid codes', inputAriaLabel: 'Codes', removeAriaLabel: 'Remove' } })
    await wrapper.get('input').trigger('paste', { clipboardData: { getData: () => ' Code \ncode\r\n internal space ' } })
    expect(wrapper.emitted('update:modelValue')).toEqual([[['Code', 'code', 'internal space']]])
    wrapper.unmount()
  })

  it('preserves the draft and rejects a mixed invalid paste atomically', async () => {
    const wrapper = mount(ExcelRetryTagsInput, { props: { modelValue: [], kind: 'status', errorMessage: 'Invalid codes', inputAriaLabel: 'Codes', removeAriaLabel: 'Remove' } })
    const input = wrapper.get('input')
    await input.setValue('429')
    input.element.setSelectionRange(3, 3)
    await input.trigger('paste', { clipboardData: { getData: () => ',399,503' } })
    expect(input.element.value).toBe('429,399,503')
    expect(wrapper.get('[role="alert"]').text()).toBe('Invalid codes')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
  })

  it('does not commit during IME composition and allows tab navigation', async () => {
    const wrapper = mount(ExcelRetryTagsInput, { props: { modelValue: [], kind: 'sse', errorMessage: 'Invalid codes', inputAriaLabel: 'Codes', removeAriaLabel: 'Remove' } })
    const input = wrapper.get('input')
    await input.setValue(' Custom_Code ')
    await input.trigger('keydown', { key: 'Enter', isComposing: true })
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    const tab = new KeyboardEvent('keydown', { key: 'Tab', cancelable: true })
    input.element.dispatchEvent(tab)
    expect(tab.defaultPrevented).toBe(false)
    expect(wrapper.emitted('update:modelValue')).toEqual([[['Custom_Code']]])
    wrapper.unmount()
  })
})
