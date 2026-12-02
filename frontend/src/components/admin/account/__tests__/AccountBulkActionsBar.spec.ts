import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { describe, expect, it, vi } from 'vitest'

import AccountBulkActionsBar from '../AccountBulkActionsBar.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string | number>) => params?.count ? `${key}:${params.count}` : key
    })
  }
})

const topLevelActionSelectors = [
  '[data-test="bulk-select-page"]',
  '[data-test="bulk-clear-selection"]',
  '[data-test="bulk-delete"]',
  '[data-test="bulk-reset-status"]',
  '[data-test="bulk-enable-scheduling"]',
  '[data-test="bulk-disable-scheduling"]',
  '[data-test="selected-bulk-operations-menu"]'
]

const dropdownActionSelectors = [
  '[data-test="bulk-edit-selected"]',
  '[data-test="bulk-test-selected"]',
  '[data-test="bulk-reauth-selected"]',
  '[data-test="bulk-refresh-token"]',
  '[data-test="bulk-probe-upstream-billing"]',
  '[data-test="bulk-refresh-usage-selected"]',
  '[data-test="bulk-set-privacy-selected"]'
]

type AccountBulkActionsBarProps = {
  selectedIds: number[]
  disabled: boolean
}

const mountBar = (props: Partial<AccountBulkActionsBarProps> = {}) => mount(AccountBulkActionsBar, {
  props: {
    selectedIds: [1, 2],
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

describe('AccountBulkActionsBar', () => {
  it('sizes the selected menu to its content and keeps the trigger on one line on mobile', async () => {
    vi.stubGlobal('innerWidth', 320)
    const measure = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      return (this.dataset.test === 'selected-bulk-operations-dropdown'
        ? { width: 188 }
        : { top: 80, bottom: 112, right: 300 }) as DOMRect
    })
    const wrapper = mountBar()
    try {
      const trigger = wrapper.get('[data-test="selected-bulk-operations-menu"]')
      expect(trigger.classes()).toEqual(expect.arrayContaining(['w-auto', 'whitespace-nowrap', 'shrink-0']))
      expect(trigger.get('icon-stub').classes()).toContain('shrink-0')
      await trigger.trigger('click')
      const menu = wrapper.get('[data-test="selected-bulk-operations-dropdown"]')
      const style = (menu.element as HTMLElement).style
      expect(style.width).toBe('max-content')
      expect(style.maxWidth).toBe('304px')
      expect(style.left).toBe('112px')
      expect(menu.classes()).toContain('break-words')
      expect(menu.classes()).not.toContain('whitespace-nowrap')
      expect(menu.findAll('button').every(button => !button.classes().includes('whitespace-nowrap'))).toBe(true)
    } finally {
      wrapper.unmount()
      measure.mockRestore()
      vi.unstubAllGlobals()
    }
  })

  it.each(['spark', 'excel'])('emits selected shadow creation and blocks disabled actions: %s', async kind => {
    const wrapper = mountBar()
    await wrapper.get('[data-test="selected-bulk-operations-menu"]').trigger('click')
    await wrapper.get(`[data-test="bulk-create-${kind}-shadow"]`).trigger('click')
    expect(wrapper.emitted(`create-${kind}-shadow`)).toHaveLength(1)
    await wrapper.setProps({ disabled: true })
    await wrapper.get('[data-test="selected-bulk-operations-menu"]').trigger('click')
    expect(wrapper.find('[data-test="selected-bulk-operations-dropdown"]').exists()).toBe(false)
    expect(wrapper.emitted(`create-${kind}-shadow`)).toHaveLength(1)
    wrapper.unmount()
  })

  it('stays hidden without a row selection and appears after selection without a select-all-results entry', async () => {
    const wrapper = mountBar({ selectedIds: [] })

    expect(wrapper.find('[data-test="account-bulk-actions-bar"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="bulk-select-all-results"]').exists()).toBe(false)

    await wrapper.setProps({ selectedIds: [1] })

    const bar = wrapper.get('[data-test="account-bulk-actions-bar"]')
    expect(bar.exists()).toBe(true)
    expect(bar.classes()).not.toContain('mb-4')
    expect(wrapper.get('[data-test="bulk-selection-summary"]').text()).toBe('admin.accounts.bulkActions.selected:1')
    expect(wrapper.find('[data-test="account-bulk-actions-buttons"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="bulk-select-all-results"]').exists()).toBe(false)
  })

  it('renders selected-only bulk controls in left and right sections and emits top-level operation events', async () => {
    const wrapper = mountBar()

    expect(wrapper.attributes('data-test')).toBe('account-bulk-actions-bar')
    expect(wrapper.classes()).toEqual(expect.arrayContaining([
      'rounded-lg',
      'bg-primary-50',
      'p-3',
      'lg:justify-between',
      'dark:bg-primary-900/20'
    ]))
    expect(wrapper.get('[data-test="account-bulk-actions-summary"]').text()).toContain('admin.accounts.bulkActions.selected:2')
    const buttons = wrapper.get('[data-test="account-bulk-actions-buttons"]')
    topLevelActionSelectors.forEach(selector => {
      expect(wrapper.find(selector).exists()).toBe(true)
    })
    dropdownActionSelectors.forEach(selector => {
      expect(wrapper.find(selector).exists()).toBe(false)
    })
    expect(wrapper.find('[data-test="edit-filtered"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="test-filtered"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="refresh-usage-filtered"]').exists()).toBe(false)

    await buttons.get('[data-test="bulk-delete"]').trigger('click')
    await buttons.get('[data-test="bulk-reset-status"]').trigger('click')
    await buttons.get('[data-test="bulk-enable-scheduling"]').trigger('click')
    await buttons.get('[data-test="bulk-disable-scheduling"]').trigger('click')
    await wrapper.get('[data-test="bulk-clear-selection"]').trigger('click')
    await wrapper.get('[data-test="bulk-select-page"]').trigger('click')

    expect(wrapper.emitted('delete')).toHaveLength(1)
    expect(wrapper.emitted('clear-selected')).toHaveLength(1)
    expect(wrapper.emitted('select-page')).toHaveLength(1)
    expect(wrapper.emitted('reset-status')).toHaveLength(1)
    expect(wrapper.emitted('toggle-schedulable')).toEqual([[true], [false]])
    expect(wrapper.emitted('edit-selected')).toBeUndefined()
    expect(wrapper.emitted('test-selected')).toBeUndefined()
    expect(wrapper.emitted('refresh-selected')).toBeUndefined()
    expect(wrapper.emitted('probe-upstream-billing')).toBeUndefined()
    expect(wrapper.emitted('refresh-usage-selected')).toBeUndefined()
    expect(wrapper.emitted('set-privacy')).toBeUndefined()
  })

  it('renders all six selected maintenance operations and emits their selected events', async () => {
    const wrapper = mountBar()

    const trigger = wrapper.get('[data-test="selected-bulk-operations-menu"]')
    expect(trigger.text()).toContain('admin.accounts.bulkActions.menu')
    expect(trigger.attributes('aria-haspopup')).toBe('menu')
    expect(trigger.attributes('aria-expanded')).toBe('false')
    expect(wrapper.find('[data-test="selected-bulk-operations-dropdown"]').exists()).toBe(false)
    dropdownActionSelectors.forEach(selector => {
      expect(wrapper.find(selector).exists()).toBe(false)
    })

    await trigger.trigger('click')

    const dropdown = wrapper.get('[data-test="selected-bulk-operations-dropdown"]')
    expect(trigger.attributes('aria-expanded')).toBe('true')
    expect(dropdown.attributes('role')).toBe('menu')
    expect(dropdown.findAll('button').map(item => item.text())).toEqual([
      'admin.accounts.bulkActions.editAccount',
      'admin.accounts.bulkActions.testConnection',
      'admin.accounts.reAuthorize',
      'admin.accounts.bulkActions.refreshToken',
      'admin.accounts.bulkActions.probeUpstreamBilling',
      'admin.accounts.bulkActions.refreshUsageWindow',
      'admin.accounts.createSparkShadow',
      'admin.accounts.createExcelShadow',
      'admin.accounts.bulkActions.setPrivacy'
    ])
    await wrapper.get('[data-test="bulk-edit-selected"]').trigger('click')
    await nextTick()
    expect(wrapper.emitted('edit-selected')).toHaveLength(1)
    expect(wrapper.find('[data-test="selected-bulk-operations-dropdown"]').exists()).toBe(false)

    await trigger.trigger('click')
    await wrapper.get('[data-test="bulk-test-selected"]').trigger('click')
    await nextTick()
    expect(wrapper.emitted('test-selected')).toHaveLength(1)
    expect(wrapper.find('[data-test="selected-bulk-operations-dropdown"]').exists()).toBe(false)

    await trigger.trigger('click')
    await wrapper.get('[data-test="bulk-reauth-selected"]').trigger('click')
    await nextTick()
    expect(wrapper.emitted('reauth-selected')).toHaveLength(1)
    expect(wrapper.find('[data-test="selected-bulk-operations-dropdown"]').exists()).toBe(false)

    await trigger.trigger('click')
    await wrapper.get('[data-test="bulk-refresh-token"]').trigger('click')
    await nextTick()
    expect(wrapper.emitted('refresh-selected')).toHaveLength(1)
    expect(wrapper.find('[data-test="selected-bulk-operations-dropdown"]').exists()).toBe(false)

    await trigger.trigger('click')
    await wrapper.get('[data-test="bulk-probe-upstream-billing"]').trigger('click')
    expect(wrapper.emitted('probe-upstream-billing')).toHaveLength(1)
    expect(wrapper.find('[data-test="selected-bulk-operations-dropdown"]').exists()).toBe(false)

    await trigger.trigger('click')
    await wrapper.get('[data-test="bulk-refresh-usage-selected"]').trigger('click')
    await nextTick()
    expect(wrapper.emitted('refresh-usage-selected')).toHaveLength(1)
    expect(wrapper.find('[data-test="selected-bulk-operations-dropdown"]').exists()).toBe(false)

    await trigger.trigger('click')
    await wrapper.get('[data-test="bulk-set-privacy-selected"]').trigger('click')
    await nextTick()
    expect(wrapper.emitted('set-privacy')).toHaveLength(1)
    expect(wrapper.find('[data-test="selected-bulk-operations-dropdown"]').exists()).toBe(false)
  })

  it('gates selected actions while disabled', async () => {
    const disabledWrapper = mountBar({ disabled: true })

    topLevelActionSelectors.forEach(selector => {
      expect(disabledWrapper.get(selector).attributes('disabled')).toBeDefined()
    })
    expect(disabledWrapper.find('[data-test="bulk-select-all-results"]').exists()).toBe(false)

    await disabledWrapper.get('[data-test="selected-bulk-operations-menu"]').trigger('click')

    expect(disabledWrapper.find('[data-test="selected-bulk-operations-dropdown"]').exists()).toBe(false)
  })
})
