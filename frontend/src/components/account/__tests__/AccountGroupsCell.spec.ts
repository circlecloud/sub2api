import { enableAutoUnmount, mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import AccountGroupsCell from '../AccountGroupsCell.vue'
import type { Group } from '@/types'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})
enableAutoUnmount(afterEach)

const groups = Array.from({ length: 5 }, (_, index) => ({
  id: index + 1, name: `Group ${index + 1}`, platform: 'openai', subscription_type: 'standard', rate_multiplier: 1
})) as Group[]

const mountCell = (props: { groups: Group[]; editable?: boolean }) => mount(AccountGroupsCell, {
  props,
  global: {
    stubs: {
      GroupBadge: { props: ['name'], template: '<span>{{ name }}</span>' },
      Teleport: true
    }
  }
})

describe('AccountGroupsCell quick group editing', () => {
  it('keeps the default display and its overflow independent of editing', async () => {
    const wrapper = mountCell({ groups })
    expect(wrapper.findAll('button')).toHaveLength(1)
    await wrapper.get('button').trigger('click')
    expect(wrapper.text()).toContain('Group 5')
    expect(wrapper.emitted('edit')).toBeUndefined()
  })

  it('uses native labelled edit buttons while the overflow continues to show all groups', async () => {
    const wrapper = mountCell({ groups, editable: true })
    const editButtons = wrapper.findAll('button[aria-label="admin.accounts.editGroups"]')
    expect(editButtons).toHaveLength(3)
    expect(editButtons[0]!.attributes('type')).toBe('button')
    expect(editButtons[0]!.classes()).toContain('focus-visible:ring-2')
    expect(wrapper.find('button button').exists()).toBe(false)

    const overflow = wrapper.findAll('button').find(button => button.text() === '+2')!
    await overflow.trigger('click')
    expect(wrapper.text()).toContain('Group 5')
    expect(wrapper.emitted('edit')).toBeUndefined()
    const popoverGroup = wrapper.findAll('button[aria-label="admin.accounts.editGroups"]').find(button => button.text() === 'Group 5')!
    await popoverGroup.trigger('click')
    expect(wrapper.emitted('edit')).toHaveLength(1)
    expect(wrapper.text()).not.toContain('Group 5')
  })

  it('emits editing from the displayed group badge', async () => {
    const wrapper = mountCell({ groups: groups.slice(0, 1), editable: true })
    await wrapper.get('button').trigger('click')
    expect(wrapper.emitted('edit')).toHaveLength(1)
  })

  it('makes the empty placeholder editable only when enabled', async () => {
    const wrapper = mountCell({ groups: [] })
    expect(wrapper.text()).toBe('-')
    expect(wrapper.find('button').exists()).toBe(false)
    await wrapper.setProps({ editable: true })
    const button = wrapper.get('button')
    expect(button.attributes('aria-label')).toBe('admin.accounts.editGroups')
    await button.trigger('click')
    expect(wrapper.emitted('edit')).toHaveLength(1)
  })
})
