import { mount } from '@vue/test-utils'
import { reactive } from 'vue'
import { describe, expect, it, vi } from 'vitest'
import { VueDraggable, type DraggableEvent, type UseDraggableReturn } from 'vue-draggable-plus'
import type { OpenAIExcelJSONRawFieldGroups } from '@/api/admin/settings'
import type { ExcelJSONRawFieldGroup } from '@/utils/openaiExcelJSONRawFields'
import JSONRawFieldTagsInput from '../JSONRawFieldTagsInput.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

function mountTags(group: ExcelJSONRawFieldGroup = 'code', initial: OpenAIExcelJSONRawFieldGroups = { code: [], references: [], extended_summary: [] }) {
  const groups = reactive(initial)
  const wrapper = mount(JSONRawFieldTagsInput, {
    props: {
      modelValue: groups[group], groups, group, inputId: 'fields', inputAriaLabel: 'Fields',
      'onUpdate:modelValue': (value: string[]) => { groups[group] = value; void wrapper.setProps({ modelValue: value }) },
    },
  })
  return { wrapper, groups }
}

type TagsWrapper = ReturnType<typeof mountTags>['wrapper']
function sortableFor(wrapper: TagsWrapper): Pick<UseDraggableReturn, 'option' | 'closest'> {
  const exposed = wrapper.getComponent(VueDraggable).vm.$.exposed
  if (!exposed || typeof exposed.option !== 'function' || typeof exposed.closest !== 'function') {
    throw new Error('VueDraggable must expose its Sortable option and closest APIs')
  }
  return { option: exposed.option, closest: exposed.closest }
}

async function applySortableUpdate(wrapper: TagsWrapper, oldIndex: number, newIndex: number) {
  const sortable = sortableFor(wrapper)
  const root = wrapper.getComponent(VueDraggable).element as HTMLElement
  const tags = Array.from(root.querySelectorAll<HTMLElement>('.json-raw-tag'))
  const item = tags[oldIndex]
  const event = { item, from: root, to: root, oldIndex, newIndex, oldDraggableIndex: oldIndex, newDraggableIndex: newIndex } as DraggableEvent<string>
  // Exercise the real Sortable callbacks and DOM restoration; jsdom has no browser drag layout.
  sortable.option('onStart')!(event)
  root.insertBefore(item, newIndex > oldIndex ? tags[newIndex].nextSibling : tags[newIndex])
  sortable.option('onUpdate')!(event)
  sortable.option('onEnd')!(event)
  await wrapper.vm.$nextTick()
}

describe('JSON RAW field tags', () => {
  it('emits a fresh ordered array through real Sortable updates without changing field contents or other groups', async () => {
    const values = ['Code', ' code ', 'line\r\nname\tend']
    const { wrapper, groups } = mountTags('code', { code: values, references: ['reference'], extended_summary: ['meta'] })
    const original = groups.code
    const firstTag = wrapper.findAll('.json-raw-tag')[0].element
    const references = groups.references
    const metadata = groups.extended_summary
    await applySortableUpdate(wrapper, 2, 0)
    const ordered = [values[2], values[0], values[1]]
    expect(wrapper.emitted('update:modelValue')).toEqual([[ordered]])
    expect(wrapper.emitted('update:modelValue')![0][0]).not.toBe(original)
    expect(groups.code).toEqual(ordered)
    expect(original).toEqual(values)
    expect(values).toEqual(['Code', ' code ', 'line\r\nname\tend'])
    expect(groups.references).toBe(references)
    expect(groups.references).toEqual(['reference'])
    expect(groups.extended_summary).toBe(metadata)
    expect(groups.extended_summary).toEqual(['meta'])
    expect(wrapper.findAll('[data-testid="json-raw-tag-value"]').map(tag => tag.text())).toEqual([JSON.stringify(values[2]), 'Code', JSON.stringify(values[1])])
    expect(wrapper.findAll('.json-raw-tag')[1].element).toBe(firstTag)
    wrapper.unmount()
  })

  it('retains unconfirmed drafts and IME state while reordering', async () => {
    const { wrapper, groups } = mountTags('references', { code: [], references: ['first', 'second'], extended_summary: [] })
    const input = wrapper.get<HTMLInputElement>('input')
    await input.setValue('pending')
    await input.trigger('compositionstart')
    const draft = wrapper.vm.getDraft()
    expect(() => wrapper.vm.validate()).toThrow('jsonRawPendingField')
    await applySortableUpdate(wrapper, 0, 1)
    expect(groups.references).toEqual(['second', 'first'])
    expect(wrapper.get('input').element).toBe(input.element)
    expect(input.element.value).toBe('pending')
    expect(wrapper.vm.getDraft()).toBe(draft)
    expect(() => wrapper.vm.validate()).toThrow('jsonRawPendingField')
    await input.trigger('keydown', { key: 'Enter' })
    expect(groups.references).toEqual(['second', 'first'])
    await input.trigger('compositionend')
    await input.trigger('keydown', { key: 'Enter' })
    expect(groups.references).toEqual(['second', 'first', 'pending'])
    wrapper.unmount()
  })

  it('disables sorting, input and tag actions and rejects late sorting updates', async () => {
    const { wrapper, groups } = mountTags('code', { code: ['first', 'second'], references: [], extended_summary: [] })
    const input = wrapper.get<HTMLInputElement>('input')
    await input.setValue('pending')
    await wrapper.setProps({ disabled: true })
    expect(sortableFor(wrapper).option('disabled')).toBe(true)
    expect(input.element.disabled).toBe(true)
    expect(wrapper.findAll<HTMLButtonElement>('button').every(button => button.element.disabled)).toBe(true)
    await applySortableUpdate(wrapper, 0, 1)
    await input.trigger('keydown', { key: 'Enter' })
    await input.trigger('keydown', { key: 'Backspace' })
    await wrapper.get('[data-testid="json-raw-tag-add"]').trigger('click')
    await wrapper.get('[data-testid="json-raw-tag-remove"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(groups.code).toEqual(['first', 'second'])
    expect(input.element.value).toBe('pending')
    wrapper.unmount()
  })

  it('restricts sortable items to tags and drag initiation to their handles without a shared group', async () => {
    const { wrapper } = mountTags('code', { code: ['first', 'second'], references: [], extended_summary: [] })
    const sortable = sortableFor(wrapper)
    const draggableSelector = sortable.option('draggable')!
    const handleSelector = sortable.option('handle')!
    expect(draggableSelector).toBe('.json-raw-tag')
    expect(handleSelector).toBe('.json-raw-tag-drag-handle')
    expect(wrapper.getComponent(VueDraggable).props('group')).toBeUndefined()
    expect(sortable.option('disabled')).toBe(false)
    expect(wrapper.findAll(draggableSelector)).toHaveLength(2)
    for (const tag of wrapper.findAll(draggableSelector)) {
      expect(tag.findAll(handleSelector)).toHaveLength(1)
      const handle = tag.get(handleSelector)
      expect(handle.attributes('title')).toBe('keys.dragGroup')
      expect(handle.classes()).toEqual(expect.arrayContaining(['flex', 'h-6', 'w-6', 'shrink-0', 'touch-none', 'select-none', 'items-center', 'justify-center']))
      expect(handle.get('svg').classes()).toEqual(expect.arrayContaining(['h-3', 'w-3']))
      expect(sortable.closest(handle.element as HTMLElement)).toBe(tag.element)
    }
    for (const control of wrapper.findAll('[data-testid="json-raw-tag-value"], input, button')) {
      expect(control.element.matches(draggableSelector)).toBe(false)
      expect(control.element.closest(handleSelector)).toBeNull()
      expect(control.element.closest('.touch-none, .select-none')).toBeNull()
    }
    expect(sortable.closest(wrapper.get('input').element as HTMLElement)).toBeNull()
    expect(sortable.closest(wrapper.get('[data-testid="json-raw-tag-add"]').element as HTMLElement)).toBeNull()
    await wrapper.setProps({ modelValue: ['first'] })
    expect(sortable.option('disabled')).toBe(true)
    wrapper.unmount()
  })

  it('adds exact case-sensitive names using Enter, Tab and Add and deletes tags with keyboard/buttons', async () => {
    const { wrapper, groups } = mountTags()
    const input = wrapper.get('input')
    expect(wrapper.findAll('[data-testid="json-raw-tag-value"]')).toHaveLength(0)
    expect(input.attributes('placeholder')).toBe('admin.settings.openaiExcel.jsonRawFieldPlaceholder')
    expect(input.attributes('aria-describedby')).toBe(wrapper.get('[data-testid="json-raw-tags-error"]').attributes('id'))
    expect(wrapper.get('[data-testid="json-raw-tag-add"]').element.matches(':disabled')).toBe(true)
    await input.setValue('Code')
    await input.trigger('keydown', { key: 'Enter' })
    await input.setValue('code')
    const tab = new KeyboardEvent('keydown', { key: 'Tab', cancelable: true })
    input.element.dispatchEvent(tab)
    expect(tab.defaultPrevented).toBe(false)
    await wrapper.vm.$nextTick()
    await input.setValue(' Original Case ')
    await wrapper.get('[data-testid="json-raw-tag-add"]').trigger('click')
    expect(groups.code).toEqual(['Code', 'code', ' Original Case '])
    expect(wrapper.findAll('[data-testid="json-raw-tag-value"]').map(tag => tag.element.textContent)).toEqual(['Code', 'code', '" Original Case "'])
    await input.trigger('keydown', { key: 'Backspace' })
    await wrapper.get('[data-testid="json-raw-tag-remove"]').trigger('click')
    await wrapper.get('[data-testid="json-raw-tag-remove"]').trigger('click')
    expect(groups.code).toEqual([])
    expect(wrapper.findAll('[data-testid="json-raw-tag-value"]')).toHaveLength(0)
    expect(input.element.value).toBe('')
    expect(wrapper.get('[data-testid="json-raw-tag-add"]').element.matches(':disabled')).toBe(true)
    expect(() => wrapper.vm.validate()).not.toThrow()
    wrapper.unmount()
  })

  it.each(['source', 'ref', 'meta'])('preserves duplicate input %s and rejects duplicates across all groups', async name => {
    const { wrapper, groups } = mountTags('code', { code: ['source'], references: ['ref'], extended_summary: ['meta'] })
    await wrapper.get('input').setValue(name)
    await wrapper.get('input').trigger('keydown', { key: 'Enter' })
    expect(wrapper.get<HTMLInputElement>('input').element.value).toBe(name)
    expect(wrapper.get('[data-testid="json-raw-tags-error"]').text()).toContain('jsonRawDuplicateField')
    expect(() => wrapper.vm.validate()).toThrow('jsonRawDuplicateField')
    expect(groups.code).toEqual(['source'])
    wrapper.unmount()
  })

  it('keeps valid unconfirmed input on blur and blocks saving until explicitly confirmed or cleared', async () => {
    const { wrapper, groups } = mountTags('references')
    await wrapper.get('input').setValue('Reference')
    await wrapper.get('input').trigger('blur')
    expect(groups.references).toEqual([])
    expect(() => wrapper.vm.validate()).toThrow('jsonRawPendingField')
    await wrapper.vm.$nextTick()
    expect(wrapper.get('[data-testid="json-raw-tags-error"]').text()).toContain('jsonRawPendingField')
    await wrapper.get('[data-testid="json-raw-tag-add"]').trigger('click')
    expect(groups.references).toEqual(['Reference'])
    expect(() => wrapper.vm.validate()).not.toThrow()
    await wrapper.get('input').setValue('next')
    wrapper.vm.resetDraft()
    await wrapper.vm.$nextTick()
    expect(wrapper.get<HTMLInputElement>('input').element.value).toBe('')
    expect(() => wrapper.vm.validate()).not.toThrow()
    wrapper.unmount()
  })

  it('preserves existing CR/LF/Tab names and adds literal backslashes or quotes through the ordinary input', async () => {
    const controls = 'line\r\nname\tend'
    const { wrapper, groups } = mountTags('code', { code: [controls], references: [], extended_summary: [] })
    const input = wrapper.get('input')
    expect(wrapper.find('details').exists()).toBe(false)
    expect(wrapper.find('input[type="checkbox"]').exists()).toBe(false)
    expect(() => wrapper.vm.validate()).not.toThrow()
    const literal = 'line\\r\\nname\\tend'
    await input.setValue(literal)
    expect(() => wrapper.vm.validate()).toThrow('jsonRawPendingField')
    await input.trigger('keydown', { key: 'Enter' })
    expect(groups.code).toEqual([controls, literal])
    expect(wrapper.findAll('[data-testid="json-raw-tag-value"]').map(tag => tag.text())).toEqual([JSON.stringify(controls), JSON.stringify(literal)])
    await input.setValue('"unfinished')
    await input.trigger('keydown', { key: 'Enter' })
    expect(() => wrapper.vm.validate()).not.toThrow()
    expect(groups.code).toEqual([controls, literal, '"unfinished'])
    expect(wrapper.get<HTMLInputElement>('input').element.value).toBe('')
    wrapper.unmount()
  })

  it('blocks saving during an unfinished IME composition even before a tag value is committed', async () => {
    const { wrapper } = mountTags()
    await wrapper.get('input').trigger('compositionstart')
    expect(() => wrapper.vm.validate()).toThrow('jsonRawPendingField')
    await wrapper.get('input').trigger('compositionend')
    expect(() => wrapper.vm.validate()).not.toThrow()
    wrapper.unmount()
  })

  it('validates slashes, Unicode lengths, 64-tag bounds and IME composition without losing input', async () => {
    const { wrapper, groups } = mountTags()
    const input = wrapper.get('input')
    for (const name of ['bad/name', '𠮷'.repeat(129)]) {
      await input.setValue(name)
      await input.trigger('keydown', { key: 'Enter' })
      expect(wrapper.get<HTMLInputElement>('input').element.value).toBe(name)
      expect(groups.code).toEqual([])
      expect(wrapper.get('[data-testid="json-raw-tags-error"]').text()).toContain('jsonRawInvalidField')
    }
    await input.setValue('𠮷'.repeat(128))
    await input.trigger('keydown', { key: 'Enter', isComposing: true })
    expect(groups.code).toEqual([])
    await input.trigger('keydown', { key: 'Enter' })
    expect(groups.code).toEqual(['𠮷'.repeat(128)])
    const full = Array.from({ length: 64 }, (_, index) => `field${index}`)
    groups.code = full
    await wrapper.setProps({ modelValue: full })
    await input.setValue('extra')
    await input.trigger('keydown', { key: 'Enter' })
    expect(wrapper.get('[data-testid="json-raw-tags-error"]').text()).toContain('jsonRawTooManyFields')
    expect(groups.code).toHaveLength(64)
    expect(wrapper.get<HTMLInputElement>('input').element.value).toBe('extra')
    wrapper.unmount()
    const metadata = mountTags('extended_summary')
    await metadata.wrapper.get('input').setValue('meta/path')
    await metadata.wrapper.get('input').trigger('keydown', { key: 'Enter' })
    expect(metadata.groups.extended_summary).toEqual(['meta/path'])
    metadata.wrapper.unmount()
  })
})
