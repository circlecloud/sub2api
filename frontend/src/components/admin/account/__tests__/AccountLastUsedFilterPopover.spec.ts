import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { nextTick, ref } from 'vue'

import AccountLastUsedFilterPopover from '../AccountLastUsedFilterPopover.vue'

const messages: Record<string, string> = {
  'admin.accounts.lastUsedFilters.all': 'All Last Used',
  'admin.accounts.lastUsedFilters.used': 'Used',
  'admin.accounts.lastUsedFilters.unused': 'Unused',
  'admin.accounts.lastUsedFilters.range': 'Last Used Time',
  'dates.today': 'Today',
  'dates.yesterday': 'Yesterday',
  'dates.last24Hours': 'Last 24 Hours',
  'dates.last7Days': 'Last 7 Days',
  'dates.last14Days': 'Last 14 Days',
  'dates.last30Days': 'Last 30 Days',
  'dates.thisMonth': 'This Month',
  'dates.lastMonth': 'Last Month',
  'dates.startDate': 'Start Date',
  'dates.endDate': 'End Date',
  'dates.apply': 'Apply',
  'dates.selectDateRange': 'Select date range'
}

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => messages[key] ?? key,
    locale: ref('en')
  })
}))

const mountedWrappers: VueWrapper[] = []

const mountPopover = (filters: Record<string, string> = {}) => {
  const wrapper = mount(AccountLastUsedFilterPopover, {
    attachTo: document.body,
    props: {
      filters: {
        last_used_filter: '',
        last_used_start_date: '',
        last_used_end_date: '',
        ...filters
      }
    },
    global: {
      stubs: {
        Icon: true
      }
    }
  })
  mountedWrappers.push(wrapper)
  return wrapper
}

const lastPatch = (wrapper: VueWrapper) => {
  const events = wrapper.emitted('update:filters') ?? []
  return events[events.length - 1]?.[0] as Record<string, string>
}

const openModeDropdown = async (wrapper: VueWrapper) => {
  await wrapper.get('[data-test="account-last-used-filter-trigger"]').trigger('click')
}

const openRangePanel = async (wrapper: VueWrapper) => {
  await wrapper.get('[data-test="last-used-range-trigger"]').trigger('click')
}

describe('AccountLastUsedFilterPopover', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date(2026, 3, 30, 12, 0, 0))
  })

  afterEach(() => {
    for (const wrapper of mountedWrappers.splice(0)) {
      wrapper.unmount()
    }
    document.body.innerHTML = ''
    vi.useRealTimers()
  })

  it('selects the Used mode as a range with the default last 7 days when no dates exist', async () => {
    const wrapper = mountPopover()

    await openModeDropdown(wrapper)
    expect(wrapper.find('[data-test="last-used-mode-popover"]').exists()).toBe(true)
    await wrapper.get('[data-test="last-used-mode-used"]').trigger('click')

    expect(lastPatch(wrapper)).toEqual({
      last_used_filter: 'range',
      last_used_start_date: '2026-04-24',
      last_used_end_date: '2026-04-30'
    })
  })

  it('clears dates for All and Unused modes', async () => {
    const wrapper = mountPopover({
      last_used_filter: 'range',
      last_used_start_date: '2026-04-01',
      last_used_end_date: '2026-04-30'
    })

    await openModeDropdown(wrapper)
    await wrapper.get('[data-test="last-used-mode-unused"]').trigger('click')
    expect(lastPatch(wrapper)).toEqual({
      last_used_filter: 'unused',
      last_used_start_date: '',
      last_used_end_date: ''
    })

    await wrapper.setProps({
      filters: {
        last_used_filter: 'unused',
        last_used_start_date: '',
        last_used_end_date: ''
      }
    })
    await openModeDropdown(wrapper)
    await wrapper.get('[data-test="last-used-mode-all"]').trigger('click')
    expect(lastPatch(wrapper)).toEqual({
      last_used_filter: '',
      last_used_start_date: '',
      last_used_end_date: ''
    })
  })

  it('opens an inline date range panel from the right segment and submits one range patch on apply', async () => {
    const wrapper = mountPopover()

    await openRangePanel(wrapper)

    expect(wrapper.find('[data-test="last-used-range-popover"]').exists()).toBe(true)
    expect(wrapper.find('.date-picker-dropdown-inline').exists()).toBe(true)
    expect(wrapper.find('.date-picker-trigger').exists()).toBe(false)

    const inputs = wrapper.findAll('input[type="date"]')
    expect(inputs).toHaveLength(2)
    await inputs[0].setValue('2026-04-01')
    await inputs[1].setValue('2026-04-30')
    await wrapper.get('.date-picker-apply').trigger('click')

    expect(lastPatch(wrapper)).toEqual({
      last_used_filter: 'range',
      last_used_start_date: '2026-04-01',
      last_used_end_date: '2026-04-30'
    })
    expect(wrapper.emitted('update:filters')).toHaveLength(1)
  })

  it('summarizes range dates on the right segment and used mode on the left segment', () => {
    const wrapper = mountPopover({
      last_used_filter: 'range',
      last_used_start_date: '2026-04-01',
      last_used_end_date: '2026-04-30'
    })

    expect(wrapper.get('[data-test="account-last-used-filter-trigger"]').text()).toContain('Used')
    expect(wrapper.get('[data-test="last-used-range-trigger"]').text()).toContain('Apr 1')
    expect(wrapper.get('[data-test="last-used-range-trigger"]').text()).toContain('Apr 30')
  })

  it('closes mode and range popovers when clicking outside', async () => {
    const wrapper = mountPopover()

    await openModeDropdown(wrapper)
    expect(wrapper.find('[data-test="last-used-mode-popover"]').exists()).toBe(true)
    document.body.click()
    await nextTick()
    expect(wrapper.find('[data-test="last-used-mode-popover"]').exists()).toBe(false)

    await openRangePanel(wrapper)
    expect(wrapper.find('[data-test="last-used-range-popover"]').exists()).toBe(true)
    document.body.click()
    await nextTick()
    expect(wrapper.find('[data-test="last-used-range-popover"]').exists()).toBe(false)
  })
})
