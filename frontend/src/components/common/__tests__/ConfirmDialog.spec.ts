import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'

import ConfirmDialog from '../ConfirmDialog.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

const wrappers: Array<{ unmount: () => void }> = []

function mountDialog(props: Record<string, unknown> = {}) {
  const wrapper = mount(ConfirmDialog, {
    props: {
      show: true,
      title: '确认操作',
      message: '确定执行吗？',
      ...props,
    },
    global: {
      stubs: {
        BaseDialog: {
          props: ['show', 'title', 'showCloseButton'],
          emits: ['close'],
          template: '<section v-if="show"><h2>{{ title }}</h2><button data-testid="dialog-close" @click="$emit(\'close\')">close</button><slot /><slot name="footer" /></section>',
        },
      },
    },
  })
  wrappers.push(wrapper)
  return wrapper
}

afterEach(() => {
  while (wrappers.length) wrappers.pop()?.unmount()
  document.body.innerHTML = ''
  document.body.className = ''
})

describe('ConfirmDialog', () => {
  it('preserves the existing enabled behavior by default', async () => {
    const wrapper = mountDialog()
    const buttons = wrapper.findAll('button')

    await buttons.at(-1)!.trigger('click')

    expect(wrapper.emitted('confirm')).toHaveLength(1)
    expect(buttons.at(-1)!.attributes('disabled')).toBeUndefined()
  })

  it('disables repeated confirm and cancel actions while loading and shows feedback', async () => {
    const wrapper = mountDialog({ loading: true, loadingText: '删除中...' })
    const buttons = wrapper.findAll('button')
    const cancel = buttons[1]
    const confirm = buttons[2]

    expect(confirm.attributes('disabled')).toBeDefined()
    expect(confirm.attributes('aria-busy')).toBe('true')
    expect(confirm.text()).toContain('删除中...')
    expect(confirm.find('.animate-spin').exists()).toBe(true)
    expect(cancel.attributes('disabled')).toBeDefined()

    await confirm.trigger('click')
    await cancel.trigger('click')
    await wrapper.get('[data-testid="dialog-close"]').trigger('click')

    expect(wrapper.emitted('confirm')).toBeUndefined()
    expect(wrapper.emitted('cancel')).toBeUndefined()
  })

  it('supports explicitly disabling the dialog actions without loading', async () => {
    const wrapper = mountDialog({ disabled: true })
    const buttons = wrapper.findAll('button')
    const cancel = buttons[1]
    const confirm = buttons[2]

    expect(confirm.attributes('disabled')).toBeDefined()
    expect(cancel.attributes('disabled')).toBeDefined()
    await confirm.trigger('click')
    await cancel.trigger('click')

    expect(wrapper.emitted('confirm')).toBeUndefined()
    expect(wrapper.emitted('cancel')).toBeUndefined()
  })
})
