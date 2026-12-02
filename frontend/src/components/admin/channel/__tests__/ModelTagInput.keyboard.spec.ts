import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import ModelTagInput from '../ModelTagInput.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
enableAutoUnmount(afterEach)

function pressTab(input: Element, shiftKey = false) {
  const event = new KeyboardEvent('keydown', { key: 'Tab', shiftKey, bubbles: true, cancelable: true })
  input.dispatchEvent(event)
  return event
}

describe('model tag keyboard navigation', () => {
  it.each(['Enter', 'Tab', 'Backspace'])('leaves composing %s to the input method', async (key) => {
    const wrapper = mount(ModelTagInput, { props: { models: ['existing'] } })
    const input = wrapper.get('input')
    if (key !== 'Backspace') await input.setValue('prefix')
    const event = new KeyboardEvent('keydown', { key, isComposing: true, bubbles: true, cancelable: true })
    input.element.dispatchEvent(event)
    expect(event.defaultPrevented).toBe(false)
    expect(wrapper.emitted('update:models')).toBeUndefined()
  })

  it('keeps tags on Delete and removes the last tag only on Backspace', async () => {
    const wrapper = mount(ModelTagInput, { props: { models: ['existing'] } })
    await wrapper.get('input').trigger('keydown', { key: 'Delete' })
    expect(wrapper.emitted('update:models')).toBeUndefined()
    await wrapper.get('input').trigger('keydown', { key: 'Backspace' })
    expect(wrapper.emitted('update:models')).toEqual([[[]]])
  })

  it('commits ordinary Enter input and prevents form submission', async () => {
    const wrapper = mount(ModelTagInput, { props: { models: [] } })
    const input = wrapper.get('input'); await input.setValue('new-model')
    const event = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
    input.element.dispatchEvent(event)
    expect(event.defaultPrevented).toBe(true)
    expect(wrapper.emitted('update:models')).toEqual([[['new-model']]])
  })

  it('keeps existing tags when Backspace edits pending text', async () => {
    const wrapper = mount(ModelTagInput, { props: { models: ['existing'] } })
    await wrapper.get('input').setValue('pending')
    await wrapper.get('input').trigger('keydown', { key: 'Backspace' })
    expect(wrapper.emitted('update:models')).toBeUndefined()
  })

  it.each([false, true])('allows leaving an empty input with Tab (shift: %s)', (shift) => {
    const wrapper = mount(ModelTagInput, { props: { models: ['gpt-4o'] } })
    expect(pressTab(wrapper.get('input').element, shift).defaultPrevented).toBe(false)
    expect(wrapper.emitted('update:models')).toBeUndefined()
  })

  it('allows leaving a whitespace-only input', async () => {
    const wrapper = mount(ModelTagInput, { props: { models: [] } })
    await wrapper.get('input').setValue('   ')
    expect(pressTab(wrapper.get('input').element).defaultPrevented).toBe(false)
    expect(wrapper.emitted('update:models')).toBeUndefined()
  })

  it.each([
    { name: 'empty candidates', suggestedModels: [], suggestionsLoading: false, value: 'pending' },
    { name: 'unavailable candidates', suggestedModels: undefined, suggestionsLoading: false, value: 'pending' },
    { name: 'loading candidates', suggestedModels: ['allowed'], suggestionsLoading: true, value: 'allowed' },
    { name: 'invalid model', suggestedModels: ['allowed'], suggestionsLoading: false, value: 'other' },
    { name: 'search prefix', suggestedModels: ['allowed'], suggestionsLoading: false, value: 'allow' },
  ])('allows Tab and Shift+Tab with $name', async ({ suggestedModels, suggestionsLoading, value }) => {
    const wrapper = mount(ModelTagInput, { props: { models: [], restrictToSuggestions: true, suggestedModels, suggestionsLoading } })
    const input = wrapper.get('input')
    await input.setValue(value)
    for (const shift of [false, true]) {
      expect(pressTab(input.element, shift).defaultPrevented).toBe(false)
    }
    expect(wrapper.emitted('update:models')).toBeUndefined()
  })

  it('commits an exact allowed candidate with Tab', async () => {
    const wrapper = mount(ModelTagInput, { props: { models: [], restrictToSuggestions: true, suggestedModels: ['allowed'] } })
    const input = wrapper.get('input')
    await input.setValue('allowed')
    expect(pressTab(input.element).defaultPrevented).toBe(true)
    await nextTick()
    expect(wrapper.emitted('update:models')).toEqual([[['allowed']]])
    expect(pressTab(input.element).defaultPrevented).toBe(false)
  })

  it('exposes pending drafts and commits them without requiring blur', async () => {
    const wrapper = mount(ModelTagInput, { props: { models: ['Model'], inputId: 'model-tags' } })
    const input = wrapper.get('input')
    expect(input.attributes('id')).toBe('model-tags')
    expect(wrapper.vm.getDraft()).toBe('')
    await input.setValue('model')
    expect(wrapper.vm.getDraft()).not.toBe('')
    expect(wrapper.vm.commitPending()).toBe(true)
    expect(wrapper.emitted('update:models')).toEqual([[['Model', 'model']]])
    expect(wrapper.vm.getDraft()).toBe('')
    await input.trigger('compositionstart')
    await input.setValue('unfinished')
    expect(wrapper.vm.commitPending()).toBe(false)
    expect((input.element as HTMLInputElement).value).toBe('unfinished')
    expect(wrapper.emitted('update:models')).toHaveLength(1)
    await input.trigger('compositionend')
    expect(wrapper.vm.commitPending()).toBe(true)
  })

  it('preserves exact whitespace only when requested while retaining default trimming', async () => {
    for (const preserveWhitespace of [false, true]) {
      const wrapper = mount(ModelTagInput, { props: { models: [], preserveWhitespace } })
      await wrapper.get('input').setValue(' model ')
      expect(wrapper.vm.commitPending()).toBe(true)
      expect(wrapper.emitted('update:models')).toEqual([[[preserveWhitespace ? ' model ' : 'model']]])
      await wrapper.get('input').trigger('paste', { clipboardData: { getData: () => ' first ,Second' } })
      expect(wrapper.emitted('update:models')?.[1]).toEqual([[preserveWhitespace ? ' first ' : 'first', 'Second']])
    }
  })

  it.each([
    { value: '', start: 0, end: 0, pasted: 'model,variant;suffix', expected: 'model,variant;suffix' },
    { value: 'prefix', start: 6, end: 6, pasted: '-suffix', expected: 'prefix-suffix' },
    { value: 'prefix-old-tail', start: 7, end: 10, pasted: 'new,variant;suffix', expected: 'prefix-new,variant;suffix-tail' },
  ])('lets native raw paste preserve punctuation, existing drafts and selection: $expected', async ({ value, start, end, pasted, expected }) => {
    const wrapper = mount(ModelTagInput, { props: { models: [], rawPaste: true, preserveWhitespace: true } })
    const input = wrapper.get<HTMLInputElement>('input')
    await input.setValue(value)
    input.element.setSelectionRange(start, end)
    const paste = new Event('paste', { bubbles: true, cancelable: true })
    Object.defineProperty(paste, 'clipboardData', { value: { getData: () => pasted } })
    input.element.dispatchEvent(paste)
    expect(paste.defaultPrevented).toBe(false)
    expect(input.element.value).toBe(value)
    expect(input.element.selectionStart).toBe(start)
    expect(input.element.selectionEnd).toBe(end)
    expect(wrapper.emitted('update:models')).toBeUndefined()
    // jsdom leaves native text insertion to the test after the unhandled paste event.
    input.element.setRangeText(pasted, start, end, 'end')
    await input.trigger('input')
    expect(wrapper.vm.commitPending()).toBe(true)
    expect(wrapper.emitted('update:models')).toEqual([[[expected]]])
    expect(wrapper.text()).toContain('admin.channels.form.modelsPlaceholder')
    expect(wrapper.text()).not.toContain('admin.channels.form.modelInputHint')
  })

  it('still commits a pending model with Tab, then allows the next Tab to leave', async () => {
    const wrapper = mount(ModelTagInput, { props: { models: ['gpt-4o'] } })
    const input = wrapper.get('input')
    await input.setValue('gpt-4.1')
    expect(pressTab(input.element).defaultPrevented).toBe(true)
    await nextTick()
    expect(wrapper.emitted('update:models')).toEqual([[['gpt-4o', 'gpt-4.1']]])
    expect((input.element as HTMLInputElement).value).toBe('')
    expect(pressTab(input.element).defaultPrevented).toBe(false)
  })
})
