import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { nextTick } from 'vue'

import AccountGroupFilterPopover from '../AccountGroupFilterPopover.vue'
import type { AdminGroup } from '@/types'

const messages: Record<string, string> = {
  'admin.accounts.allGroups': 'All Groups',
  'admin.accounts.ungroupedGroup': 'Ungrouped',
  'admin.accounts.groupIncludeSectionLabel': 'Include groups',
  'admin.accounts.groupExcludeSectionLabel': 'Exclude groups',
  'admin.accounts.groupExcludeHint': 'Omit accounts in these groups',
  'admin.accounts.groupFilterHintDefault': 'Select groups to include',
  'admin.accounts.groupFilterContainsHint': 'Accounts in any selected group',
  'admin.accounts.groupFilterExactHint': 'Accounts exactly in selected groups',
  'admin.accounts.groupFilterUngroupedHint': 'Only accounts without groups',
  'admin.accounts.groupFilterExcludeOnlyHint': 'Exclude selected groups',
  'admin.accounts.groupFilterMetaDefault': 'Any',
  'admin.accounts.groupFilterMetaContains': 'Contains',
  'admin.accounts.groupFilterMetaExact': 'Exact',
  'common.reset': 'Reset',
  'common.noGroupsAvailable': 'No groups available'
}

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string | number>) => {
        if (key === 'admin.accounts.groupFilterSelectedSummary') {
          return `${params?.first ?? ''} +${params?.count ?? 0}`
        }
        if (key === 'admin.accounts.groupFilterMetaExcludeCount') {
          return `Exclude ${params?.count ?? 0}`
        }
        return messages[key] ?? key
      }
    })
  }
})

const groups = [
  { id: 3, name: 'Group 3' },
  { id: 1, name: 'Group 1' },
  { id: 5, name: 'Group 5' }
] as AdminGroup[]

const mountedWrappers: VueWrapper[] = []

const mountPopover = (filters: Record<string, string> = {}) => {
  const wrapper = mount(AccountGroupFilterPopover, {
    attachTo: document.body,
    props: {
      filters: {
        group: '',
        group_exclude: '',
        group_match: '',
        ...filters
      },
      groups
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

const applyLastPatch = async (wrapper: VueWrapper) => {
  await wrapper.setProps({
    filters: {
      ...(wrapper.props('filters') as Record<string, string>),
      ...lastPatch(wrapper)
    }
  })
}

const openPopover = async (wrapper: VueWrapper) => {
  await wrapper.get('[data-test="account-group-filter-trigger"]').trigger('click')
}

describe('AccountGroupFilterPopover', () => {
  afterEach(() => {
    for (const wrapper of mountedWrappers.splice(0)) {
      wrapper.unmount()
    }
    document.body.innerHTML = ''
  })

  it('uses the historical full-width popover shell with all-groups and ungrouped chips', async () => {
    const wrapper = mountPopover()

    expect(wrapper.classes()).toEqual(expect.arrayContaining(['relative', 'w-full', 'sm:w-72']))

    await openPopover(wrapper)

    expect(wrapper.find('[data-test="group-filter-popover"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="group-filter-all"]').text()).toContain('All Groups')
    expect(wrapper.find('[data-test="group-filter-ungrouped"]').text()).toContain('Ungrouped')
    expect(wrapper.text()).toContain('Include groups')
    expect(wrapper.text()).toContain('Exclude groups')
  })

  it('renders include and exclude checkboxes in the incoming group order', async () => {
    const wrapper = mountPopover()

    await openPopover(wrapper)

    expect(wrapper.findAll('input[data-test^="group-filter-include-"]').map(input => input.attributes('data-test'))).toEqual([
      'group-filter-include-3',
      'group-filter-include-1',
      'group-filter-include-5'
    ])
    expect(wrapper.findAll('input[data-test^="group-filter-exclude-"]').map(input => input.attributes('data-test'))).toEqual([
      'group-filter-exclude-3',
      'group-filter-exclude-1',
      'group-filter-exclude-5'
    ])
  })

  it('summarizes include selection as first incoming group plus count and puts exclude count in meta', () => {
    const wrapper = mountPopover({ group: '1,3', group_exclude: '5' })

    expect(wrapper.get('[data-test="account-group-filter-trigger"]').text()).toContain('Group 3 +1')
    expect(wrapper.get('[data-test="group-filter-match-toggle"]').text()).toContain('Exclude 1')
    expect(wrapper.get('[data-test="account-group-filter-trigger"]').text()).not.toContain('Group 1, Group 3')
  })

  it('emits sorted CSV include ids after multi-selecting groups', async () => {
    const wrapper = mountPopover()

    await openPopover(wrapper)
    await wrapper.get('[data-test="group-filter-include-3"]').setValue(true)
    await applyLastPatch(wrapper)
    await wrapper.get('[data-test="group-filter-include-1"]').setValue(true)

    expect(lastPatch(wrapper)).toEqual({
      group: '1,3',
      group_exclude: '',
      group_match: ''
    })
  })

  it('toggles exact matching from the right-side meta trigger and back to contains', async () => {
    const wrapper = mountPopover({ group: '1,3' })

    await wrapper.get('[data-test="group-filter-match-toggle"]').trigger('click')
    expect(lastPatch(wrapper)).toEqual({
      group: '1,3',
      group_exclude: '',
      group_match: 'exact'
    })

    await wrapper.setProps({ filters: { group: '1,3', group_exclude: '', group_match: 'exact' } })
    await wrapper.get('[data-test="group-filter-match-toggle"]').trigger('click')
    expect(lastPatch(wrapper)).toEqual({
      group: '1,3',
      group_exclude: '',
      group_match: ''
    })
  })

  it('emits exclude CSV ids independently from include filters', async () => {
    const wrapper = mountPopover()

    await openPopover(wrapper)
    await wrapper.get('[data-test="group-filter-exclude-5"]').setValue(true)

    expect(lastPatch(wrapper)).toEqual({
      group: '',
      group_exclude: '5',
      group_match: ''
    })
  })

  it('removes a group from exclude when that group is included', async () => {
    const wrapper = mountPopover({ group_exclude: '5' })

    await openPopover(wrapper)
    await wrapper.get('[data-test="group-filter-include-5"]').setValue(true)

    expect(lastPatch(wrapper)).toEqual({
      group: '5',
      group_exclude: '',
      group_match: ''
    })
  })

  it('emits ungrouped and clears exclude plus exact filters', async () => {
    const wrapper = mountPopover({ group: '1,3', group_exclude: '5', group_match: 'exact' })

    await openPopover(wrapper)
    await wrapper.get('[data-test="group-filter-ungrouped"]').trigger('click')

    expect(lastPatch(wrapper)).toEqual({
      group: 'ungrouped',
      group_exclude: '',
      group_match: ''
    })
  })

  it('resets all group filter fields', async () => {
    const wrapper = mountPopover({ group: '1,3', group_exclude: '5', group_match: 'exact' })

    await openPopover(wrapper)
    await wrapper.get('[data-test="group-filter-reset"]').trigger('click')

    expect(lastPatch(wrapper)).toEqual({
      group: '',
      group_exclude: '',
      group_match: ''
    })
  })

  it('closes when clicking outside the popover', async () => {
    const wrapper = mountPopover()

    await openPopover(wrapper)
    expect(wrapper.find('[data-test="group-filter-popover"]').exists()).toBe(true)

    document.body.click()
    await nextTick()

    expect(wrapper.find('[data-test="group-filter-popover"]').exists()).toBe(false)
  })
})
