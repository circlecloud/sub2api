import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { describe, expect, it, vi } from 'vitest'

import AccountBulkOperationsPanel from '../AccountBulkOperationsPanel.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string | number>) => params?.count ? `${key}:${params.count}` : key
    })
  }
})

const mountPanel = (props: Partial<{ filteredCount: number; disabled: boolean }> = {}) => mount(AccountBulkOperationsPanel, {
  props: {
    filteredCount: 25,
    disabled: false,
    ...props
  },
  global: {
    stubs: {
      Icon: true,
      Transition: true
    }
  }
})

describe('AccountBulkOperationsPanel', () => {
  it.each([120, 240, 400])('sizes content against a %i px trigger within the mobile viewport', async anchorWidth => {
    vi.stubGlobal('innerWidth', 320)
    const measure = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.dataset.test === 'account-bulk-operations-menu') {
        expect(this.style.minWidth).toBe(`${Math.min(anchorWidth, 304)}px`)
        return { width: Math.min(304, Math.max(172, parseFloat(this.style.minWidth))) } as DOMRect
      }
      return { top: 80, bottom: 112, right: 300, width: anchorWidth } as DOMRect
    })
    const wrapper = mountPanel()
    try {
      const trigger = wrapper.get('[data-test="bulk-operations-menu"]')
      expect(trigger.classes()).toEqual(expect.arrayContaining(['w-auto', 'whitespace-nowrap', 'shrink-0']))
      expect(trigger.get('icon-stub').classes()).toContain('shrink-0')
      await trigger.trigger('click')
      const menu = wrapper.get('[data-test="account-bulk-operations-menu"]')
      const style = (menu.element as HTMLElement).style
      expect(style.width).toBe('max-content')
      expect(style.maxWidth).toBe('304px')
      expect(style.minWidth).toBe(`${Math.min(anchorWidth, 304)}px`)
      expect(style.left).toBe(`${Math.max(8, 300 - Math.max(172, anchorWidth))}px`)
      expect(menu.classes()).toContain('break-words')
      expect(menu.classes()).not.toContain('whitespace-nowrap')
      expect(menu.findAll('button').every(button => !button.classes().includes('whitespace-nowrap'))).toBe(true)
    } finally {
      wrapper.unmount()
      measure.mockRestore()
      vi.unstubAllGlobals()
    }
  })

  it('opens the filtered bulk dropdown from the top action button without forcing a wider menu', async () => {
    const wrapper = mountPanel()

    expect(wrapper.get('[data-test="bulk-operations-menu"]').text()).toContain('admin.accounts.bulkActions.menuWithCount:25')
    expect(wrapper.find('[data-test="account-bulk-operations-menu"]').exists()).toBe(false)

    await wrapper.get('[data-test="bulk-operations-menu"]').trigger('click')

    const menu = wrapper.get('[data-test="account-bulk-operations-menu"]')
    expect(menu.exists()).toBe(true)
    expect(wrapper.find('[data-test="edit-filtered"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="delete-filtered"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="test-filtered"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="reauth-filtered"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="refresh-usage-filtered"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="enable-scheduling-filtered"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="disable-scheduling-filtered"]').exists()).toBe(true)
    expect(menu.findAll('button').at(-1)?.attributes('data-test')).toBe('delete-filtered')
  })

  it('emits each filtered bulk operation and closes after a menu item is clicked', async () => {
    const wrapper = mountPanel()

    await wrapper.get('[data-test="bulk-operations-menu"]').trigger('click')
    await wrapper.get('[data-test="edit-filtered"]').trigger('click')
    await nextTick()
    expect(wrapper.emitted('edit-filtered')).toHaveLength(1)
    expect(wrapper.find('[data-test="account-bulk-operations-menu"]').exists()).toBe(false)

    await wrapper.get('[data-test="bulk-operations-menu"]').trigger('click')
    await wrapper.get('[data-test="delete-filtered"]').trigger('click')
    await nextTick()
    expect(wrapper.emitted('delete-filtered')).toHaveLength(1)
    expect(wrapper.find('[data-test="account-bulk-operations-menu"]').exists()).toBe(false)

    await wrapper.get('[data-test="bulk-operations-menu"]').trigger('click')
    await wrapper.get('[data-test="test-filtered"]').trigger('click')
    await nextTick()
    expect(wrapper.emitted('test-filtered')).toHaveLength(1)
    expect(wrapper.find('[data-test="account-bulk-operations-menu"]').exists()).toBe(false)

    await wrapper.get('[data-test="bulk-operations-menu"]').trigger('click')
    await wrapper.get('[data-test="reauth-filtered"]').trigger('click')
    await nextTick()
    expect(wrapper.emitted('reauth-filtered')).toHaveLength(1)
    expect(wrapper.find('[data-test="account-bulk-operations-menu"]').exists()).toBe(false)

    await wrapper.get('[data-test="bulk-operations-menu"]').trigger('click')
    await wrapper.get('[data-test="refresh-usage-filtered"]').trigger('click')
    await nextTick()
    expect(wrapper.emitted('refresh-usage-filtered')).toHaveLength(1)
    expect(wrapper.find('[data-test="account-bulk-operations-menu"]').exists()).toBe(false)
  })

  it('does not expand when disabled', async () => {
    const wrapper = mountPanel({ disabled: true })

    expect(wrapper.get('[data-test="bulk-operations-menu"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-test="bulk-operations-menu"]').trigger('click')

    expect(wrapper.find('[data-test="account-bulk-operations-menu"]').exists()).toBe(false)
  })

  it('does not expand when there are no filtered accounts', async () => {
    const wrapper = mountPanel({ filteredCount: 0 })

    expect(wrapper.get('[data-test="bulk-operations-menu"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-test="bulk-operations-menu"]').trigger('click')

    expect(wrapper.find('[data-test="account-bulk-operations-menu"]').exists()).toBe(false)
  })
})
