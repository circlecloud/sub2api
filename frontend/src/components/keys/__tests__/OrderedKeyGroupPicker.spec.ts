import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import type { Group } from '@/types'
import GroupBadge from '@/components/common/GroupBadge.vue'
import OrderedKeyGroupPicker from '../OrderedKeyGroupPicker.vue'

vi.mock('@/api', () => ({ userGroupsAPI: { getModels: vi.fn(async (groupId: number) => ({ group_id: groupId, models: [] })) } }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ cachedPublicSettings: {} }) }))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) => `${key}${params ? `:${Object.values(params).join(',')}` : ''}`
  })
}))

const group = (id: number, overrides: Partial<Group> = {}): Group => ({
  id, name: `Group ${id}`, description: null, platform: 'openai', status: 'active',
  rate_multiplier: 1, subscription_type: 'standard', ...overrides
}) as Group
const groups = [
  group(1),
  group(2, { platform: 'kimi', description: 'Fast reasoning' }),
  group(3, { platform: 'zhipu', name: 'GLM Coding' }),
  group(4, { platform: 'kimi', status: 'inactive' }),
  group(5, { platform: 'gemini' })
]
const DraggableStub = {
  name: 'VueDraggable', props: ['modelValue', 'disabled', 'handle'], emits: ['update:modelValue'],
  template: '<div><slot /></div>'
}
type PickerProps = InstanceType<typeof OrderedKeyGroupPicker>['$props']
const mountPicker = (props: Partial<PickerProps> = {}) => mount(OrderedKeyGroupPicker, {
  props: { modelValue: [], groups, provider: 'domestic', ...props },
  global: { stubs: { VueDraggable: DraggableStub, PlatformIcon: true, ModelIcon: true, Icon: true } }
})
const selectedIds = (wrapper: VueWrapper) => wrapper.get('[data-testid="key-group-selected"]').findAll('[data-group-id]').map((row) => Number(row.attributes('data-group-id')))
const candidateIds = (wrapper: VueWrapper) => wrapper.findAll('[data-testid="key-group-add"]').map((row) => Number(row.attributes('data-group-id')))
const applySelection = async (wrapper: VueWrapper) => {
  const updates = wrapper.emitted('update:modelValue')!
  await wrapper.setProps({ modelValue: updates[updates.length - 1][0] })
}

describe('OrderedKeyGroupPicker', () => {
  it('shows all authorized selectable platforms without duplicates and combines all with search', async () => {
    const wrapper = mountPicker({
      modelValue: [1, 88, 99], provider: null,
      groups: [...groups, groups[1], group(6, { subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [2] } } })],
      knownGroups: [group(88, { name: 'Historical only' })]
    })
    expect(candidateIds(wrapper)).toEqual([2, 3, 5])
    expect(wrapper.findAll('[data-platform]').map((section) => section.attributes('data-platform'))).toEqual(['kimi', 'zhipu', 'gemini'])
    await wrapper.get('[data-testid="key-group-search"]').setValue('REASONING')
    expect(candidateIds(wrapper)).toEqual([2])
    await wrapper.setProps({ provider: 'other' })
    expect(candidateIds(wrapper)).toEqual([])
    await wrapper.setProps({ provider: null })
    expect(candidateIds(wrapper)).toEqual([2])
    expect(selectedIds(wrapper)).toEqual([1, 88, 99])
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    await wrapper.get('[data-testid="key-group-search"]').setValue('')
    expect(candidateIds(wrapper)).toEqual([2, 3, 5])
    await wrapper.findAll('[data-testid="key-group-remove"]')[1].trigger('click')
    await applySelection(wrapper)
    expect(selectedIds(wrapper)).toEqual([1, 99])
    expect(candidateIds(wrapper)).toEqual([2, 3, 5])
    wrapper.unmount()
  })

  it('filters candidates by provider and name or description without changing selection', async () => {
    const wrapper = mountPicker({ modelValue: [1, 5] })
    expect(selectedIds(wrapper)).toEqual([1, 5])
    expect(candidateIds(wrapper)).toEqual([2, 3])
    expect(wrapper.findAll('[data-platform]').map((section) => section.attributes('data-platform'))).toEqual(['kimi', 'zhipu'])
    await wrapper.get('[data-testid="key-group-search"]').setValue('REASONING')
    expect(candidateIds(wrapper)).toEqual([2])
    await wrapper.get('[data-testid="key-group-search"]').setValue('Coding')
    expect(candidateIds(wrapper)).toEqual([3])
    await wrapper.setProps({ provider: 'other' })
    expect(candidateIds(wrapper)).toEqual([])
    expect(selectedIds(wrapper)).toEqual([1, 5])
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
  })

  it('appends candidates once and keeps the source array unchanged', async () => {
    const source = [1]
    const wrapper = mountPicker({ modelValue: source, groups: [...groups, groups[1]] })
    expect(candidateIds(wrapper)).toEqual([2, 3])
    await wrapper.get('[data-testid="key-group-add"][data-group-id="2"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')).toEqual([[[1, 2]]])
    await applySelection(wrapper)
    expect(candidateIds(wrapper)).toEqual([3])
    expect(selectedIds(wrapper)).toEqual([1, 2])
    expect(source).toEqual([1])
    wrapper.unmount()
  })

  it('supports button and drag ordering and allows an empty draft', async () => {
    const source = [1, 2, 99]
    const wrapper = mountPicker({ modelValue: source })
    expect(wrapper.findAll<HTMLButtonElement>('[data-testid="key-group-move-up"]')[0].element.disabled).toBe(true)
    expect(wrapper.findAll<HTMLButtonElement>('[data-testid="key-group-move-down"]')[2].element.disabled).toBe(true)
    await wrapper.findAll('[data-testid="key-group-move-down"]')[0].trigger('click')
    await applySelection(wrapper)
    expect(selectedIds(wrapper)).toEqual([2, 1, 99])
    expect(wrapper.find('[data-testid="key-group-default"]').exists()).toBe(false)
    const draggable = wrapper.findComponent(DraggableStub)
    expect(draggable.props('handle')).toBe('.key-group-drag-handle')
    draggable.vm.$emit('update:modelValue', [{ id: 99 }, { id: 2 }, { id: 1 }])
    await applySelection(wrapper)
    expect(selectedIds(wrapper)).toEqual([99, 2, 1])
    expect(wrapper.text()).not.toMatch(/默认计费|default billing|keys\.defaultBillingGroup/i)
    for (let i = 0; i < 3; i++) {
      await wrapper.findAll('[data-testid="key-group-remove"]')[0].trigger('click')
      await applySelection(wrapper)
    }
    expect(selectedIds(wrapper)).toEqual([])
    expect(wrapper.get('[data-testid="key-group-required"]').text()).toBe('keys.groupRequired')
    expect(source).toEqual([1, 2, 99])
    wrapper.unmount()
  })

  it('retains unavailable and unknown ids using snapshots and prefers current metadata', async () => {
    const wrapper = mountPicker({
      modelValue: [1, 4, 88, 99, 99],
      knownGroups: [group(1, { name: 'Old name' }), group(88, { name: 'Route snapshot' })]
    })
    expect(selectedIds(wrapper)).toEqual([1, 4, 88, 99])
    const selected = wrapper.get('[data-testid="key-group-selected"]')
    expect(selected.text()).toContain('Group 1')
    expect(selected.text()).not.toContain('Old name')
    expect(selected.text()).toContain('Route snapshot')
    expect(selected.text()).toContain('keys.unknownGroup:99')
    expect(selected.findAll('.sr-only').map(status => status.text())).toEqual(Array(3).fill('keys.unavailableGroup'))
    expect(selected.findAll('p').some(hint => hint.text() === 'keys.unavailableGroup')).toBe(false)
    for (const id of [4, 88, 99]) {
      const row = selected.get(`[data-group-id="${id}"]`)
      const badge = row.getComponent(GroupBadge)
      expect(badge.props('unavailable')).toBe(true)
      expect(badge.attributes('title')).toBe('keys.unavailableGroup')
      expect(badge.classes()).toEqual(expect.arrayContaining(['bg-red-100', 'text-red-800', 'dark:bg-red-900/30', 'dark:text-red-300']))
      expect(row.get('.sr-only').text()).toBe('keys.unavailableGroup')
    }
    expect(selected.get('[data-group-id="1"]').getComponent(GroupBadge).props('unavailable')).toBe(false)
    expect(selected.get('[data-group-id="99"]').getComponent(GroupBadge).props('name')).toBe('keys.unknownGroup:99')
    expect(selected.get('[data-group-id="99"]').getComponent(GroupBadge).props('platform')).toBeUndefined()
    expect(candidateIds(wrapper)).not.toContain(4)
    expect(wrapper.get('[data-testid="key-group-candidates"]').findAllComponents(GroupBadge).every(badge => !badge.props('unavailable'))).toBe(true)
    await wrapper.setProps({ groups: [] })
    expect(selectedIds(wrapper)).toEqual([1, 4, 88, 99])
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
  })

  it('excludes scoped subscription sources without self while preserving old selection', async () => {
    const wrapper = mountPicker({
      modelValue: [10], provider: null,
      groups: [
        group(10, { subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [11] } } }),
        group(11, { subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [11, 99] } } }),
        group(12, { subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [] } } }),
        group(13, { subscription_type: 'subscription' }),
        group(14, { subscription_type: 'standard', extra: { subscription: { usable_group_ids: [99] } } })
      ]
    })
    expect(selectedIds(wrapper)).toEqual([10])
    const selected = wrapper.get('[data-testid="key-group-selected"]')
    const badge = selected.getComponent(GroupBadge)
    expect(badge.props('unavailable')).toBe(true)
    expect(badge.props('subscriptionType')).toBe('subscription')
    expect(badge.attributes('title')).toBe('keys.unavailableGroup')
    expect(selected.get('.sr-only').text()).toBe('keys.unavailableGroup')
    expect(selected.find('p.text-amber-600').exists()).toBe(false)
    expect(candidateIds(wrapper)).toEqual([11, 12, 13, 14])
    await wrapper.get('[data-testid="key-group-remove"]').trigger('click')
    await applySelection(wrapper)
    expect(candidateIds(wrapper)).toEqual([11, 12, 13, 14])
    expect(selectedIds(wrapper)).toEqual([])
    wrapper.unmount()
  })

  it('keeps unavailable rows in order and preserves names and rates through button and drag reordering', async () => {
    const source = [4, 10, 88, 99, 1]
    const snapshot = group(88, { name: 'Historical subscription', subscription_type: 'subscription', rate_multiplier: 2 })
    const wrapper = mountPicker({
      modelValue: source,
      provider: null,
      groups: [...groups, group(10, { subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [1] } } })],
      knownGroups: [snapshot],
      userGroupRates: { 88: 0.6 }
    })
    const selected = wrapper.get('[data-testid="key-group-selected"]')
    expect(selectedIds(wrapper)).toEqual(source)
    expect(selected.findAllComponents(GroupBadge).map(badge => badge.props('unavailable'))).toEqual([true, true, true, true, false])
    const snapshotBadge = selected.get('[data-group-id="88"]').getComponent(GroupBadge)
    expect(snapshotBadge.props()).toMatchObject({ name: snapshot.name, rateMultiplier: 2, userRateMultiplier: 0.6 })
    expect(snapshotBadge.text()).toContain('0.6x')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    await selected.get('[data-group-id="99"] [data-testid="key-group-move-up"]').trigger('click')
    await applySelection(wrapper)
    expect(selectedIds(wrapper)).toEqual([4, 10, 99, 88, 1])
    wrapper.getComponent(DraggableStub).vm.$emit('update:modelValue', [{ id: 88 }, { id: 4 }, { id: 10 }, { id: 1 }, { id: 99 }])
    await applySelection(wrapper)
    expect(selectedIds(wrapper)).toEqual([88, 4, 10, 1, 99])
    await wrapper.get('[data-group-id="4"] [data-testid="key-group-remove"]').trigger('click')
    await applySelection(wrapper)
    expect(selectedIds(wrapper)).toEqual([88, 10, 1, 99])
    expect(source).toEqual([4, 10, 88, 99, 1])
    wrapper.unmount()
  })

  it('updates selected badge availability from current candidates without changing the queue', async () => {
    const wrapper = mountPicker({ modelValue: [4, 88], knownGroups: [group(88)] })
    expect(wrapper.get('[data-testid="key-group-selected"]').findAllComponents(GroupBadge).every(badge => badge.props('unavailable'))).toBe(true)
    await wrapper.setProps({ groups: [...groups.filter(item => item.id !== 4), group(4), group(88)] })
    const selected = wrapper.get('[data-testid="key-group-selected"]')
    expect(selected.findAllComponents(GroupBadge).every(badge => !badge.props('unavailable'))).toBe(true)
    expect(selected.find('.sr-only').exists()).toBe(false)
    expect(selected.findAllComponents(GroupBadge).every(badge => badge.attributes('title') === undefined)).toBe(true)
    expect(selectedIds(wrapper)).toEqual([4, 88])
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
  })

  it('appends to a one-group queue and exposes sorting as soon as another group is added', async () => {
    const wrapper = mountPicker({ modelValue: [1] })
    expect(wrapper.get<HTMLButtonElement>('[data-testid="key-group-move-up"]').element.disabled).toBe(true)
    expect(wrapper.get<HTMLButtonElement>('[data-testid="key-group-move-down"]').element.disabled).toBe(true)
    expect(wrapper.findComponent(DraggableStub).props('disabled')).toBe(true)
    await wrapper.get('[data-testid="key-group-add"][data-group-id="2"]').trigger('click')
    await applySelection(wrapper)
    expect(selectedIds(wrapper)).toEqual([1, 2])
    expect(wrapper.findComponent(DraggableStub).props('disabled')).toBe(false)
    await wrapper.findAll('[data-testid="key-group-remove"]')[0].trigger('click')
    await applySelection(wrapper)
    expect(selectedIds(wrapper)).toEqual([2])
    await wrapper.get('[data-testid="key-group-remove"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual([[]])
    wrapper.unmount()
  })

  it('locks search, add, remove, button sorting and drag updates while disabled', async () => {
    const wrapper = mountPicker({ modelValue: [1, 2], disabled: true })
    expect(wrapper.findAll<HTMLButtonElement>('button').every((button) => button.element.disabled)).toBe(true)
    expect(wrapper.get<HTMLInputElement>('input').element.disabled).toBe(true)
    const draggable = wrapper.findComponent(DraggableStub)
    expect(draggable.props('disabled')).toBe(true)
    draggable.vm.$emit('update:modelValue', [{ id: 2 }, { id: 1 }])
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
  })

  it('separates editable candidates from preview permissions and forwards an injected loader', async () => {
    const loader = vi.fn(async (id: number) => ({ group_id: id, models: [`target-${id}`] }))
    const wrapper = mountPicker({
      modelValue: [1, 2], provider: null, previewAvailableGroups: [groups[0]],
      modelLoader: loader, grantRequiredGroupIds: [2]
    })
    await flushPromises()
    expect(selectedIds(wrapper)).toEqual([1, 2])
    expect(loader).toHaveBeenCalledOnce()
    expect(loader).toHaveBeenCalledWith(1, { signal: expect.any(AbortSignal) })
    expect(wrapper.findAll('[data-testid="key-group-model-tag"]').map((tag) => tag.text())).toEqual(['target-1'])
    expect(wrapper.text()).toContain('keys.groupModelsAfterGrant')
    expect(candidateIds(wrapper)).toEqual([3, 5])
    wrapper.unmount()
  })

  it('forwards a shared model allowlist independently of the selected group queue', async () => {
    const loader = vi.fn(async (id: number) => ({ group_id: id, models: ['shared-model'] }))
    const source = { enabled: false, models: [] as string[] }
    const wrapper = mountPicker({ modelValue: [1, 2], modelLoader: loader, modelAllowlist: source })
    await flushPromises()
    expect(wrapper.find('button[aria-pressed][data-testid="key-group-model-tag"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="key-model-selection-toolbar"]').exists()).toBe(false)
    await wrapper.get('[data-testid="key-model-allowlist-toggle"]').trigger('click')
    expect(wrapper.emitted('update:modelAllowlist')).toEqual([[{ enabled: true, models: ['shared-model'] }]])
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    await wrapper.setProps({ modelAllowlist: { enabled: true, models: ['shared-model'] } })
    expect(wrapper.findAll('button[aria-pressed][data-testid="key-group-model-tag"]').every((option) => option.attributes('aria-pressed') === 'true')).toBe(true)
    await wrapper.findAll('[data-testid="key-group-remove"]')[0].trigger('click')
    await applySelection(wrapper)
    expect(wrapper.props('modelAllowlist')).toEqual({ enabled: true, models: ['shared-model'] })
    expect(wrapper.emitted('update:modelAllowlist')).toHaveLength(1)
    expect(source.models).toEqual([])
    wrapper.unmount()
  })

  it('keeps model search local and independent from group candidates and selection', async () => {
    const loader = vi.fn(async (id: number) => ({ group_id: id, models: ['Exact-Model', 'other'] }))
    const source = { enabled: true, models: ['Exact-Model'] }
    const wrapper = mountPicker({ modelValue: [1, 2], modelLoader: loader, modelAllowlist: source })
    await flushPromises()
    const originalCandidates = candidateIds(wrapper)
    await wrapper.get('[data-testid="key-model-search"]').setValue(' exact-model ')
    expect(wrapper.findAll('[data-testid="key-group-model-tag"]').map((tag) => tag.text())).toEqual(['Exact-Model', 'Exact-Model'])
    await wrapper.get('[data-testid="key-model-only-selected"]').setValue(true)
    expect(candidateIds(wrapper)).toEqual(originalCandidates)
    expect(selectedIds(wrapper)).toEqual([1, 2])
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(wrapper.emitted('update:modelAllowlist')).toBeUndefined()
    expect(loader).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('guards model allowlist updates while the picker is disabled', async () => {
    const wrapper = mountPicker({ modelValue: [1], disabled: true, modelAllowlist: { enabled: false, models: [] } })
    wrapper.getComponent({ name: 'SelectedKeyGroupModels' }).vm.$emit('update:modelAllowlist', { enabled: true, models: ['model'] })
    expect(wrapper.emitted('update:modelAllowlist')).toBeUndefined()
    wrapper.unmount()
  })

  it('reuses GroupBadge rates, user overrides and peak details for selected and available groups', () => {
    const rated = group(2, {
      subscription_type: 'subscription', rate_multiplier: 2,
      peak_rate_enabled: true, peak_start: '18:00', peak_end: '22:00', peak_rate_multiplier: 1.5
    })
    const wrapper = mountPicker({ modelValue: [1], groups: [group(1), rated], provider: 'openai', userGroupRates: { 1: 0.8, 2: 0.5 } })
    const badges = wrapper.findAllComponents(GroupBadge)
    expect(badges).toHaveLength(2)
    expect(badges[1].props()).toMatchObject({
      name: 'Group 2', rateMultiplier: 2, userRateMultiplier: 0.5, alwaysShowRate: true,
      peakRateEnabled: true, peakStart: '18:00', peakEnd: '22:00', peakRateMultiplier: 1.5
    })
    expect(wrapper.text()).toContain('0.8x')
    expect(wrapper.text()).toContain('0.5x')
    wrapper.unmount()
  })
})
