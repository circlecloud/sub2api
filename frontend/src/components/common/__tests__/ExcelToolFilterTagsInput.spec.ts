import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import ExcelToolFilterTagsInput from '../ExcelToolFilterTagsInput.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

function mountTags(names: string[] = []) {
  const wrapper = mount(ExcelToolFilterTagsInput, {
    props: {
      modelValue: names.join('\n'), mode: 'whitelist', inputId: 'tools', inputAriaLabel: 'Tools',
      'onUpdate:modelValue': (value: string) => { void wrapper.setProps({ modelValue: value }) },
    },
  })
  return wrapper
}

const namesFor = (wrapper: ReturnType<typeof mountTags>) => wrapper.findAll('[data-testid="tool-filter-tag-value"]').map(tag => tag.text())

describe('Excel tool filter tags', () => {
  it('shows loaded names and adds, deduplicates and removes exact names using keyboard and buttons', async () => {
    const wrapper = mountTags(['private.compute', '执行'])
    const input = wrapper.get('input')
    expect(namesFor(wrapper)).toEqual(['private.compute', '执行'])
    expect(input.attributes('id')).toBe('tools')
    expect(input.attributes('aria-label')).toBe('Tools')
    expect(input.attributes('aria-describedby')).toBe(wrapper.get('[role="alert"]').attributes('id'))
    await input.setValue('\u0085Private.compute\u001c')
    await input.trigger('keydown', { key: 'Enter' })
    await input.setValue('private.compute')
    const tab = new KeyboardEvent('keydown', { key: 'Tab', cancelable: true })
    input.element.dispatchEvent(tab)
    await wrapper.vm.$nextTick()
    expect(tab.defaultPrevented).toBe(false)
    expect(namesFor(wrapper)).toEqual(['private.compute', '执行', 'Private.compute'])
    await input.setValue('℘计算')
    await wrapper.get('[data-testid="tool-filter-tag-add"]').trigger('click')
    expect(namesFor(wrapper)).toEqual(['private.compute', '执行', 'Private.compute', '℘计算'])
    await input.trigger('keydown', { key: 'Backspace' })
    await wrapper.get('[data-testid="tool-filter-tag-remove"]').trigger('click')
    expect(namesFor(wrapper)).toEqual(['执行', 'Private.compute'])
    expect(wrapper.get('[data-testid="tool-filter-tag-remove"]').attributes('aria-label')).toBe('common.delete 执行')
    expect(wrapper.vm.getDraft()).toBe('')
    wrapper.unmount()
  })

  it('pastes batches with existing helper whitespace, full-name and case semantics and no extra size limit', async () => {
    const wrapper = mountTags(Array.from({ length: 21 }, (_, i) => `tool_${i}`))
    await wrapper.get('input').trigger('paste', { clipboardData: { getData: () => `\u0085Private.compute\u001c,Private.compute\nprivate.compute\r\n℘计算，${'x'.repeat(150)}` } })
    expect(namesFor(wrapper)).toEqual([...Array.from({ length: 21 }, (_, i) => `tool_${i}`), 'Private.compute', 'private.compute', '℘计算', 'x'.repeat(150)])
    expect(wrapper.get('input').element.value).toBe('')
    wrapper.unmount()
  })

  it.each(['bad*name', 'tool space', '9tool', '.tool', '-tool', '\ud800'])('retains invalid input and blocks adding and saving: %j', async name => {
    const wrapper = mountTags(['stored'])
    const input = wrapper.get('input')
    await input.setValue(name)
    await input.trigger('keydown', { key: 'Enter' })
    expect(input.element.value).toBe(name)
    expect(input.attributes('aria-invalid')).toBe('true')
    expect(wrapper.get('[role="alert"]').text()).toContain('toolFilterInvalidName')
    expect(() => wrapper.vm.validate()).toThrow('toolFilterInvalidName')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(namesFor(wrapper)).toEqual(['stored'])
    wrapper.unmount()
  })

  it('keeps every pasted name visible when one is invalid and preserves selection while inserting', async () => {
    const wrapper = mountTags(['stored'])
    const input = wrapper.get('input')
    await input.setValue('replace')
    input.element.setSelectionRange(0, 7)
    await input.trigger('paste', { clipboardData: { getData: () => 'valid\nbad*name\r\nother' } })
    expect(input.element.value).toBe('valid,bad*name,other')
    expect(wrapper.get('[role="alert"]').text()).toContain('toolFilterInvalidName')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(namesFor(wrapper)).toEqual(['stored'])
    wrapper.unmount()
  })

  it('blocks pending saves without discarding drafts and tracks active composition', async () => {
    const wrapper = mountTags()
    const input = wrapper.get('input')
    await input.setValue('待添加')
    const draft = wrapper.vm.getDraft()
    expect(() => wrapper.vm.validate()).toThrow('toolFilterPendingName')
    expect(input.element.value).toBe('待添加')
    await input.trigger('compositionstart')
    expect(wrapper.vm.getDraft()).not.toBe(draft)
    await input.trigger('keydown', { key: 'Enter' })
    await input.trigger('keydown', { key: 'Tab' })
    await wrapper.get('[data-testid="tool-filter-tag-add"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(() => wrapper.vm.validate()).toThrow('toolFilterPendingName')
    await input.trigger('compositionend')
    await input.trigger('keydown', { key: 'Enter', isComposing: true })
    await input.trigger('keydown', { key: 'Enter', keyCode: 229 })
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    await input.trigger('keydown', { key: 'Enter' })
    expect(namesFor(wrapper)).toEqual(['待添加'])
    expect(() => wrapper.vm.validate()).not.toThrow()
    wrapper.unmount()
  })

  it('preserves tags and pending input while disabled and accepts server refill after re-enabling', async () => {
    const wrapper = mountTags(['stored'])
    const input = wrapper.get('input')
    await input.setValue('pending')
    await wrapper.setProps({ mode: 'off', disabled: true })
    expect(input.element.disabled).toBe(true)
    expect(wrapper.findAll<HTMLButtonElement>('button').every(button => button.element.disabled)).toBe(true)
    await input.trigger('keydown', { key: 'Enter' })
    await input.trigger('paste', { clipboardData: { getData: () => 'ignored' } })
    await wrapper.get('[data-testid="tool-filter-tag-remove"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(input.element.value).toBe('pending')
    expect(namesFor(wrapper)).toEqual(['stored'])
    expect(() => wrapper.vm.validate()).toThrow('toolFilterPendingName')
    await wrapper.setProps({ mode: 'blacklist', disabled: false })
    await input.trigger('keydown', { key: 'Tab' })
    expect(namesFor(wrapper)).toEqual(['stored', 'pending'])
    await wrapper.setProps({ modelValue: 'server.tool\n执行' })
    expect(namesFor(wrapper)).toEqual(['server.tool', '执行'])
    wrapper.unmount()
  })
})
