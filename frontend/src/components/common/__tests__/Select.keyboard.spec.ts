import { mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, nextTick, ref } from 'vue'
import BaseDialog from '../BaseDialog.vue'
import Select from '../Select.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
let wrapper: ReturnType<typeof mount>
afterEach(() => { wrapper?.unmount(); document.body.innerHTML = '' })

async function press(key: string) {
  const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true })
  document.activeElement!.dispatchEvent(event)
  await nextTick()
  return event
}

async function settleTransition() {
  await new Promise<void>(resolve => window.requestAnimationFrame(() => window.requestAnimationFrame(() => resolve())))
  await nextTick()
}

async function open(searchable: boolean | 'auto' = 'auto') {
  wrapper = mount(Select, {
    attachTo: document.body,
    props: { modelValue: 'alpha', searchable, options: [
      { value: 'alpha', label: 'Alpha' },
      { value: 'disabled', label: 'Disabled', disabled: true },
      { value: 'beta', label: 'Beta' },
    ] },
  })
  wrapper.get<HTMLButtonElement>('button').element.focus()
  await press('ArrowDown')
  await nextTick()
}

describe('Select keyboard focus', () => {
  it.each([false, 'auto'] as const)('selects an enabled option without a search input (%s)', async (searchable) => {
    await open(searchable)
    expect(document.activeElement).toBe(document.querySelector('[role="listbox"]'))
    await press('ArrowDown')
    await press('Enter')
    expect(wrapper.emitted('update:modelValue')).toEqual([['beta']])
    expect(wrapper.get('button').attributes('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(wrapper.get('button').element)
  })

  it('allows Escape to close a non-searchable dropdown and restore trigger focus', async () => {
    await open(false)
    await press('Escape')
    expect(wrapper.get('button').attributes('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(wrapper.get('button').element)
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
  })

  it.each([false, true])('dismisses options before the containing dialog and keeps its draft (searchable=%s)', async searchable => {
    wrapper = mount(defineComponent({
      components: { BaseDialog, AppSelect: Select },
      setup: () => ({ show: ref(true), draft: ref('Saved name'), searchable }),
      template: `
        <BaseDialog :show="show" title="Edit account" @close="show = false">
          <input v-model="draft" aria-label="Account name" />
          <AppSelect model-value="alpha" :searchable="searchable" :options="[{ value: 'alpha', label: 'Alpha' }]" />
        </BaseDialog>
      `,
    }), { attachTo: document.body })
    await nextTick()
    const name = document.querySelector<HTMLInputElement>('input[aria-label="Account name"]')!
    name.value = 'Unsaved draft'
    name.dispatchEvent(new Event('input', { bubbles: true }))
    const trigger = document.querySelector<HTMLButtonElement>('.select-trigger')!
    trigger.focus()
    await press('ArrowDown')
    await nextTick()
    expect(document.activeElement).toBe(document.querySelector(searchable ? '.select-search-input' : '[role="listbox"]'))
    if (searchable) {
      const composing = new KeyboardEvent('keydown', { key: 'Escape', isComposing: true, bubbles: true, cancelable: true })
      document.activeElement!.dispatchEvent(composing)
      await nextTick()
      expect(composing.defaultPrevented).toBe(false)
      expect(trigger.getAttribute('aria-expanded')).toBe('true')
      expect(document.activeElement).toBe(document.querySelector('.select-search-input'))
      expect(wrapper.getComponent(BaseDialog).emitted('close')).toBeUndefined()
    }

    expect((await press('Escape')).defaultPrevented).toBe(true)
    await settleTransition()
    expect(document.querySelector('[role="listbox"]')).toBeNull()
    expect(document.querySelector('[aria-modal="true"]')).not.toBeNull()
    expect(name.value).toBe('Unsaved draft')
    expect(document.activeElement).toBe(trigger)
    expect(wrapper.getComponent(BaseDialog).emitted('close')).toBeUndefined()

    await press('Escape')
    await settleTransition()
    expect(wrapper.getComponent(BaseDialog).emitted('close')).toHaveLength(1)
    expect(document.querySelector('[aria-modal="true"]')).toBeNull()
  })

  it('closes options on Tab without preventing normal focus traversal', async () => {
    await open(true)
    expect((await press('Tab')).defaultPrevented).toBe(false)
    await settleTransition()
    expect(document.querySelector('[role="listbox"]')).toBeNull()
  })

  it('keeps focus in the search input when search is enabled', async () => {
    await open(true)
    expect(document.activeElement).toBe(document.querySelector('.select-search-input'))
    await press('ArrowDown')
    await press('Enter')
    expect(wrapper.emitted('update:modelValue')).toEqual([['beta']])
  })
})
