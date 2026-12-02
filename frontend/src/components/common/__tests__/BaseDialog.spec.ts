import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import BaseDialog from '../BaseDialog.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key })
}))

describe('BaseDialog', () => {
  afterEach(() => {
    document.body.innerHTML = ''
    document.body.classList.remove('modal-open')
  })

  it('preserves mounted inputs only when opted in and releases focus and scroll while hidden', async () => {
    const opener = document.createElement('button')
    document.body.append(opener)
    opener.focus()
    const wrapper = mount(BaseDialog, {
      attachTo: document.body,
      props: { show: true, title: 'Progress', keepMounted: true },
      slots: { default: '<input aria-label="Code" />' },
      global: { stubs: { Icon: true, transition: true } }
    })
    await nextTick()
    const input = document.body.querySelector('input')!
    input.value = '123456'
    input.focus()
    await wrapper.setProps({ show: false })
    expect(document.body.querySelector('input')).toBe(input)
    expect(input.value).toBe('123456')
    const dialog = document.body.querySelector('[role="dialog"]')!
    expect(dialog.getAttribute('aria-hidden')).toBe('true')
    expect(dialog.hasAttribute('inert')).toBe(true)
    expect((dialog as HTMLElement).style.display).toBe('none')
    expect(document.activeElement).toBe(opener)
    expect(document.body.classList.contains('modal-open')).toBe(false)
    await wrapper.setProps({ show: true })
    expect(document.body.querySelector('input')).toBe(input)
    expect(document.body.querySelector('[role="dialog"]')!.hasAttribute('inert')).toBe(false)
    wrapper.unmount()
    const ordinary = mount(BaseDialog, { props: { show: true, title: 'Default' }, slots: { default: '<input />' }, global: { stubs: { transition: true } } })
    await ordinary.setProps({ show: false })
    expect(document.body.querySelector('input')).toBeNull()
    ordinary.unmount()
  })

  it('does not take focus after an opening is hidden before its next tick', async () => {
    const opener = document.createElement('button')
    document.body.append(opener)
    opener.focus()
    const wrapper = mount(BaseDialog, {
      props: { show: false, keepMounted: true, title: 'Progress' },
      slots: { default: '<input />' },
      global: { stubs: { Icon: true, transition: true } }
    })
    const focus = vi.spyOn(document.body.querySelector('input')!, 'focus')
    const opened = wrapper.setProps({ show: true })
    await Promise.resolve()
    const hidden = wrapper.setProps({ show: false })
    await Promise.all([opened, hidden])
    await nextTick()
    expect(focus).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(opener)
    expect(document.body.classList.contains('modal-open')).toBe(false)
    wrapper.unmount()
  })

  it('resets body scroll position when reopened', async () => {
    const wrapper = mount(BaseDialog, {
      attachTo: document.body,
      props: { show: false, title: 'Details' },
      slots: { default: '<div style="height: 2000px">content</div>' },
      global: { stubs: { Icon: true } }
    })

    await wrapper.setProps({ show: true })
    await nextTick()
    const body = document.body.querySelector<HTMLElement>('.modal-body')
    expect(body).not.toBeNull()
    body!.scrollTop = 480

    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await nextTick()

    expect(document.body.querySelector<HTMLElement>('.modal-body')?.scrollTop).toBe(0)
    wrapper.unmount()
  })
})
