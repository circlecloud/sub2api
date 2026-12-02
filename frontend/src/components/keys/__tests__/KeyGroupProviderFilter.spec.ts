import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import type { Group } from '@/types'
import KeyGroupProviderFilter from '../KeyGroupProviderFilter.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

const group = (id: number, platform: Group['platform'], status: Group['status'] = 'active') => ({
  id, platform, status, name: 'Same name'
}) as Group

const mountFilter = (groups: Group[], disabled = false) => mount(KeyGroupProviderFilter, {
  props: { modelValue: null, groups, disabled },
  global: { stubs: { PlatformIcon: true, Icon: true } }
})

describe('KeyGroupProviderFilter', () => {
  it('starts unfiltered and toggles platform-based provider buttons back to all groups', async () => {
    const groups = [group(1, 'anthropic'), group(2, 'openai'), group(3, 'kimi'), group(4, 'gemini')]
    const wrapper = mountFilter(groups)
    const buttons = wrapper.findAll('button[type="button"]')
    expect(buttons).toHaveLength(4)
    expect(buttons.every((button) => button.attributes('aria-pressed') === 'false')).toBe(true)
    expect(wrapper.text()).toContain('keys.providerHints.all')
    await wrapper.get('button[value="domestic"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')).toEqual([['domestic']])
    await wrapper.setProps({ modelValue: 'domestic' })
    expect(wrapper.get('button[value="domestic"]').attributes('aria-pressed')).toBe('true')
    expect(wrapper.text()).toContain('keys.providerHints.domestic')
    await wrapper.get('button[value="domestic"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')).toEqual([['domestic'], [null]])
    await wrapper.setProps({ modelValue: null })
    expect(wrapper.text()).toContain('keys.providerHints.all')
    expect(groups.map((item) => item.id)).toEqual([1, 2, 3, 4])
    wrapper.unmount()
  })

  it('disables categories that have no active candidates', async () => {
    const wrapper = mountFilter([group(1, 'openai'), group(2, 'kimi', 'inactive')])
    expect(wrapper.get<HTMLButtonElement>('button[value="openai"]').element.disabled).toBe(false)
    expect(wrapper.get<HTMLButtonElement>('button[value="anthropic"]').element.disabled).toBe(true)
    expect(wrapper.get<HTMLButtonElement>('button[value="domestic"]').element.disabled).toBe(true)
    expect(wrapper.get<HTMLButtonElement>('button[value="other"]').element.disabled).toBe(true)
    await wrapper.get('button[value="domestic"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
  })

  it('keeps a selected category cancellable when its available groups disappear', async () => {
    const wrapper = mountFilter([group(1, 'openai')])
    await wrapper.setProps({ modelValue: 'openai', groups: [] })
    const selected = wrapper.get<HTMLButtonElement>('button[value="openai"]')
    expect(selected.element.disabled).toBe(false)
    expect(selected.attributes('aria-pressed')).toBe('true')
    expect(selected.attributes('title')).toBe('common.noGroupsAvailable')
    await selected.trigger('click')
    expect(wrapper.emitted('update:modelValue')).toEqual([[null]])
    await wrapper.setProps({ modelValue: null })
    expect(selected.element.disabled).toBe(true)
    wrapper.unmount()
  })

  it('counts only directly selectable subscription sources', () => {
    const wrapper = mountFilter([
      { ...group(1, 'anthropic'), subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [99] } } },
      { ...group(2, 'openai'), subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [2, 99] } } },
      { ...group(3, 'kimi'), subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [] } } },
      { ...group(4, 'gemini'), subscription_type: 'standard', extra: { subscription: { usable_group_ids: [99] } } }
    ])
    expect(wrapper.get<HTMLButtonElement>('button[value="anthropic"]').element.disabled).toBe(true)
    expect(wrapper.get<HTMLButtonElement>('button[value="openai"]').element.disabled).toBe(false)
    expect(wrapper.get<HTMLButtonElement>('button[value="domestic"]').element.disabled).toBe(false)
    expect(wrapper.get<HTMLButtonElement>('button[value="other"]').element.disabled).toBe(false)
    wrapper.unmount()
  })

  it('shows the empty state and locks every category while pending', async () => {
    const wrapper = mountFilter([])
    expect(wrapper.text()).toContain('common.noGroupsAvailable')
    expect(wrapper.findAll<HTMLButtonElement>('button').every((button) => button.element.disabled)).toBe(true)
    await wrapper.setProps({ groups: [group(1, 'anthropic')], disabled: true })
    await wrapper.get('button[value="anthropic"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
  })
})
