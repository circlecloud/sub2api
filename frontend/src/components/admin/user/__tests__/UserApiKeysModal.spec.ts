import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { adminAPI } from '@/api/admin'
import type { AdminUser, ApiKey, Group, PaginatedResponse } from '@/types'
import OrderedKeyGroupPicker from '@/components/keys/OrderedKeyGroupPicker.vue'
import KeyGroupProviderFilter from '@/components/keys/KeyGroupProviderFilter.vue'
import UserApiKeysModal from '../UserApiKeysModal.vue'

const { showSuccess, showError, clipboardCopy, userGetModels } = vi.hoisted(() => ({
  showSuccess: vi.fn(), showError: vi.fn(), clipboardCopy: vi.fn(), userGetModels: vi.fn()
}))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => `${key}${params ? `:${Object.values(params).join(',')}` : ''}` })
}))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess, showError, cachedPublicSettings: {} }) }))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard: clipboardCopy }) }))
vi.mock('@/api', () => ({ userGroupsAPI: { getModels: userGetModels } }))
vi.mock('@/api/admin', () => ({
  adminAPI: {
    users: { getUserApiKeys: vi.fn(), getAvailableGroups: vi.fn(), getGroupModels: vi.fn() },
    groups: { getAll: vi.fn() },
    apiKeys: { updateApiKeyGroup: vi.fn() }
  }
}))
vi.mock('@/utils/format', () => ({ formatDateTime: () => '2026-07-05 00:00:00' }))

const BaseDialogStub = defineComponent({
  props: ['show', 'title', 'showCloseButton', 'closeOnEscape'],
  emits: ['close'],
  template: '<div v-if="show" class="dialog-stub"><h3>{{ title }}</h3><slot /><slot name="footer" /></div>'
})
const DraggableStub = defineComponent({
  name: 'VueDraggable', props: ['modelValue', 'disabled'], emits: ['update:modelValue'], template: '<div><slot /></div>'
})
const GroupBadgeStub = defineComponent({
  props: ['name', 'userRateMultiplier'], template: '<span class="group-badge">{{ name }}</span>'
})
const IconStub = defineComponent({ props: ['name'], template: '<span :data-icon="name" />' })
const group = (id: number, overrides: Partial<Group> = {}): Group => ({
  id, name: `Group ${id}`, platform: 'anthropic', status: 'active', rate_multiplier: 1,
  subscription_type: 'standard', is_exclusive: false, ...overrides
}) as Group
const groups = [group(2), group(3, { platform: 'kiro' }), group(4, { platform: 'openai' })]
const user = { id: 7, email: 'u@example.com', username: 'u', group_rates: { 2: 0.7 } } as unknown as AdminUser
const key = (overrides: Partial<ApiKey> = {}): ApiKey => ({
  id: 10, user_id: 7, key: 'sk-abcdefghijklmnopqrstuvwxyz1234567890', name: 'Main', group_id: 2,
  group: groups[0], multi_group_routing_enabled: true, group_route: { group_ids: [2, 3], groups },
  status: 'active', created_at: '2026-07-05T00:00:00Z', ...overrides
}) as ApiKey
const response = (items: ApiKey[] = [key()]): PaginatedResponse<ApiKey> => ({ items, total: items.length, page: 1, page_size: 20, pages: 1 })
const deferred = <T>() => {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}
const wrappers: VueWrapper[] = []
const mountModal = (props: { show?: boolean; user?: AdminUser | null } = {}) => {
  const wrapper = mount(UserApiKeysModal, {
    props: { show: true, user, ...props },
    global: { stubs: {
      BaseDialog: BaseDialogStub, VueDraggable: DraggableStub, GroupBadge: GroupBadgeStub,
      Icon: IconStub, ModelIcon: true, PlatformIcon: true
    } }
  })
  wrappers.push(wrapper)
  return wrapper
}
const openEditor = async (wrapper: VueWrapper, id = 10) => {
  await flushPromises()
  await wrapper.get(`[data-testid="admin-api-key-group-${id}"]`).trigger('click')
  await flushPromises()
}
const selectedIds = (wrapper: VueWrapper) => wrapper.get('[data-testid="key-group-selected"]').findAll('[data-group-id]').map((row) => Number(row.attributes('data-group-id')))
const candidateIds = (wrapper: VueWrapper) => wrapper.findAll('[data-testid="key-group-add"]').map((row) => Number(row.attributes('data-group-id')))
const modelTags = (wrapper: VueWrapper) => wrapper.findAll('[data-testid="key-group-model-tag"]').map((tag) => tag.text())
const saveButton = (wrapper: VueWrapper) => wrapper.get<HTMLButtonElement>('[data-testid="admin-api-key-group-save"]')

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(adminAPI.users.getUserApiKeys).mockReset().mockResolvedValue(response())
  vi.mocked(adminAPI.users.getAvailableGroups).mockReset().mockResolvedValue(groups)
  vi.mocked(adminAPI.users.getGroupModels).mockReset().mockImplementation(async (_userId, id) => ({ group_id: id, models: [`model-${id}`] }))
  vi.mocked(adminAPI.groups.getAll).mockReset().mockResolvedValue(groups as any)
  vi.mocked(adminAPI.apiKeys.updateApiKeyGroup).mockReset().mockImplementation(async (_id, payload) => {
    const route = payload as { group_id: number; multi_group_routing_enabled: boolean; billing_group_ids: number[] }
    return { api_key: key({ group_id: route.group_id, multi_group_routing_enabled: route.multi_group_routing_enabled, group_route: { group_ids: route.billing_group_ids, groups } }), auto_granted_group_access: false }
  })
  clipboardCopy.mockReset().mockResolvedValue(true)
})
afterEach(() => {
  for (const wrapper of wrappers.splice(0)) wrapper.unmount()
})

describe('UserApiKeysModal group drafts', () => {
  it('summarizes the first route group and opens the full queue with cancellable admin requests', async () => {
    vi.mocked(adminAPI.users.getUserApiKeys).mockResolvedValue(response([key({ group_route: { group_ids: [3, 2], groups } })]))
    const wrapper = mountModal()
    await flushPromises()
    const summary = wrapper.get('[data-testid="admin-api-key-group-10"]')
    expect(summary.findAll('.group-badge').map((badge) => badge.text())).toEqual(['Group 3'])
    expect(summary.element.previousElementSibling?.classList.contains('shrink-0')).toBe(true)
    expect(summary.element.previousElementSibling?.classList.contains('whitespace-nowrap')).toBe(true)
    expect(wrapper.find('[role="switch"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="admin-api-key-route-toggle-10"]').exists()).toBe(false)
    expect(adminAPI.users.getUserApiKeys).toHaveBeenCalledWith(7, { signal: expect.any(AbortSignal) })
    expect(adminAPI.users.getAvailableGroups).toHaveBeenCalledWith(7, { signal: expect.any(AbortSignal) })
    expect(adminAPI.groups.getAll).toHaveBeenCalledWith({ signal: expect.any(AbortSignal) })
    expect(adminAPI.users.getGroupModels).not.toHaveBeenCalled()
    expect(adminAPI.apiKeys.updateApiKeyGroup).not.toHaveBeenCalled()
    await openEditor(wrapper)
    expect(selectedIds(wrapper)).toEqual([3, 2])
    expect(wrapper.findComponent(KeyGroupProviderFilter).props('modelValue')).toBeNull()
    expect(wrapper.findComponent(OrderedKeyGroupPicker).props('userGroupRates')).toEqual({ 2: 0.7 })
    expect(wrapper.text()).not.toMatch(/默认计费|default billing|multiGroupRoutingHint/)
    expect(userGetModels).not.toHaveBeenCalled()
  })

  it('keeps an unknown first route group as the summary placeholder and opens the full queue', async () => {
    vi.mocked(adminAPI.users.getUserApiKeys).mockResolvedValue(response([key({ group_route: { group_ids: [99, 3, 2], groups } })]))
    const wrapper = mountModal()
    await flushPromises()
    const summary = wrapper.get('[data-testid="admin-api-key-group-10"]')
    expect(summary.findAll('.group-badge')).toHaveLength(0)
    expect(summary.text()).toBe('keys.unknownGroup:99')
    await openEditor(wrapper)
    expect(selectedIds(wrapper)).toEqual([99, 3, 2])
    expect(wrapper.get('[data-testid="key-group-selected"]').text()).toContain('keys.unknownGroup:99')
    expect(adminAPI.apiKeys.updateApiKeyGroup).not.toHaveBeenCalled()
  })

  it.each<{
    name: string; overrides: Partial<ApiKey>; expectedIds: number[]; expectedBadges: string[]
  }>([
    {
      name: 'single-group key',
      overrides: { multi_group_routing_enabled: false, group_id: 4, group: groups[2] },
      expectedIds: [4], expectedBadges: ['Group 4']
    },
    {
      name: 'multi-group key with an empty route',
      overrides: { group_route: { group_ids: [], groups } },
      expectedIds: [2], expectedBadges: ['Group 2']
    },
    {
      name: 'unbound key',
      overrides: { multi_group_routing_enabled: false, group_id: null, group: undefined },
      expectedIds: [], expectedBadges: []
    }
  ])('preserves the group-id or none fallback for a $name', async ({ overrides, expectedIds, expectedBadges }) => {
    vi.mocked(adminAPI.users.getUserApiKeys).mockResolvedValue(response([key(overrides)]))
    const wrapper = mountModal()
    await flushPromises()
    const summary = wrapper.get('[data-testid="admin-api-key-group-10"]')
    expect(summary.findAll('.group-badge').map((badge) => badge.text())).toEqual(expectedBadges)
    if (expectedIds.length === 0) {
      expect(summary.get('.italic.text-gray-400').text()).toBe('admin.users.none')
    }
    await openEditor(wrapper)
    expect(selectedIds(wrapper)).toEqual(expectedIds)
    expect(adminAPI.apiKeys.updateApiKeyGroup).not.toHaveBeenCalled()
  })

  it('opens a legacy single-group draft and discards all changes on cancel', async () => {
    const original = key({ multi_group_routing_enabled: false })
    vi.mocked(adminAPI.users.getUserApiKeys).mockResolvedValue(response([original]))
    const wrapper = mountModal()
    await openEditor(wrapper)
    expect(selectedIds(wrapper)).toEqual([2])
    await wrapper.get('[data-testid="key-group-add"][data-group-id="4"]').trigger('click')
    await wrapper.findAll('[data-testid="key-group-move-up"]')[1].trigger('click')
    expect(selectedIds(wrapper)).toEqual([4, 2])
    await wrapper.get('[data-testid="admin-api-key-group-cancel"]').trigger('click')
    expect(wrapper.find('[data-testid="admin-api-key-group-dialog"]').exists()).toBe(false)
    expect(adminAPI.apiKeys.updateApiKeyGroup).not.toHaveBeenCalled()
    expect(original.group_route!.group_ids).toEqual([2, 3])
    await openEditor(wrapper)
    expect(selectedIds(wrapper)).toEqual([2])
    expect(wrapper.findComponent(KeyGroupProviderFilter).props('modelValue')).toBeNull()
  })

  it('keeps adding, sorting, dragging and previewing local until explicit ordered save', async () => {
    const original = key()
    vi.mocked(adminAPI.users.getUserApiKeys).mockResolvedValue(response([original]))
    const wrapper = mountModal()
    await openEditor(wrapper)
    await wrapper.get('[data-testid="key-group-add"][data-group-id="4"]').trigger('click')
    await wrapper.findAll('[data-testid="key-group-move-up"]')[2].trigger('click')
    expect(selectedIds(wrapper)).toEqual([2, 4, 3])
    wrapper.findComponent(DraggableStub).vm.$emit('update:modelValue', [{ id: 4 }, { id: 3 }, { id: 2 }])
    await flushPromises()
    expect(selectedIds(wrapper)).toEqual([4, 3, 2])
    expect(original.group_route!.group_ids).toEqual([2, 3])
    expect(wrapper.get('[data-testid="admin-api-key-group-10"]').findAll('.group-badge').map((badge) => badge.text())).toEqual(['Group 2'])
    expect(adminAPI.apiKeys.updateApiKeyGroup).not.toHaveBeenCalled()
    await saveButton(wrapper).trigger('click')
    await flushPromises()
    expect(adminAPI.apiKeys.updateApiKeyGroup).toHaveBeenCalledOnce()
    expect(adminAPI.apiKeys.updateApiKeyGroup).toHaveBeenCalledWith(10, {
      group_id: 4, multi_group_routing_enabled: true, billing_group_ids: [4, 3, 2]
    }, { signal: expect.any(AbortSignal) })
    expect(wrapper.find('[data-testid="admin-api-key-group-dialog"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="admin-api-key-group-10"]').findAll('.group-badge').map((badge) => badge.text())).toEqual(['Group 4'])
    expect(showSuccess).toHaveBeenCalledWith('admin.users.groupChangedSuccess')
  })

  it('saves even one selected group with multi-group routing enabled', async () => {
    vi.mocked(adminAPI.users.getUserApiKeys).mockResolvedValue(response([key({ multi_group_routing_enabled: false })]))
    const wrapper = mountModal()
    await openEditor(wrapper)
    await saveButton(wrapper).trigger('click')
    expect(adminAPI.apiKeys.updateApiKeyGroup).toHaveBeenCalledWith(10, {
      group_id: 2, multi_group_routing_enabled: true, billing_group_ids: [2]
    }, { signal: expect.any(AbortSignal) })
  })

  it('requires a nonempty save draft and offers explicit zero-id unbinding separately', async () => {
    const wrapper = mountModal()
    await openEditor(wrapper)
    await wrapper.findAll('[data-testid="key-group-remove"]')[0].trigger('click')
    await wrapper.get('[data-testid="key-group-remove"]').trigger('click')
    expect(selectedIds(wrapper)).toEqual([])
    expect(saveButton(wrapper).element.disabled).toBe(true)
    await saveButton(wrapper).trigger('click')
    expect(adminAPI.apiKeys.updateApiKeyGroup).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="admin-api-key-unbind"]').trigger('click')
    await flushPromises()
    expect(adminAPI.apiKeys.updateApiKeyGroup).toHaveBeenCalledWith(10, {
      group_id: 0, multi_group_routing_enabled: false, billing_group_ids: []
    }, { signal: expect.any(AbortSignal) })
  })

  it('offers target availability and active exclusive standard grants, preserving historical rows', async () => {
    const inactive = group(5, { name: 'Inactive historical', status: 'inactive', is_exclusive: true })
    const grantable = group(6, { name: 'Grantable exclusive', is_exclusive: true })
    const noSubscription = group(8, { subscription_type: 'subscription', is_exclusive: true })
    const source = group(9, { subscription_type: 'subscription', extra: { subscription: { usable_group_ids: [2] } } })
    const restrictedPublic = group(11)
    const subscribed = group(12, { subscription_type: 'subscription' })
    const scopedStandard = group(13)
    vi.mocked(adminAPI.groups.getAll).mockResolvedValue([...groups, inactive, grantable, noSubscription, source, restrictedPublic, subscribed, scopedStandard] as any)
    vi.mocked(adminAPI.users.getAvailableGroups).mockResolvedValue([...groups, subscribed, scopedStandard, source, inactive])
    vi.mocked(adminAPI.users.getUserApiKeys).mockResolvedValue(response([key({ group_route: { group_ids: [3, 5, 9, 99], groups: [groups[1], inactive, source] } })]))
    const wrapper = mountModal()
    await openEditor(wrapper)
    expect(selectedIds(wrapper)).toEqual([3, 5, 9, 99])
    expect(candidateIds(wrapper)).toEqual([6, 2, 12, 13, 4])
    expect(wrapper.get('[data-testid="key-group-selected"]').text()).toContain('Inactive historical')
    expect(wrapper.get('[data-testid="key-group-selected"]').text()).toContain('keys.unknownGroup:99')
    expect(candidateIds(wrapper)).not.toContain(8)
    expect(candidateIds(wrapper)).not.toContain(9)
    expect(candidateIds(wrapper)).not.toContain(11)
    await wrapper.findAll('[data-testid="key-group-remove"]')[1].trigger('click')
    expect(candidateIds(wrapper)).not.toContain(5)
    expect(adminAPI.apiKeys.updateApiKeyGroup).not.toHaveBeenCalled()
    expect(vi.mocked(adminAPI.users.getGroupModels).mock.calls.map((call) => call[1])).toEqual([3])
  })

  it('allows selecting and deselecting a provider without changing the draft or persisting', async () => {
    const wrapper = mountModal()
    await openEditor(wrapper)
    expect(candidateIds(wrapper)).toEqual([4])
    await wrapper.get('button[value="anthropic"]').trigger('click')
    expect(candidateIds(wrapper)).toEqual([])
    expect(selectedIds(wrapper)).toEqual([2, 3])
    await wrapper.get('button[value="anthropic"]').trigger('click')
    expect(wrapper.findComponent(KeyGroupProviderFilter).props('modelValue')).toBeNull()
    expect(candidateIds(wrapper)).toEqual([4])
    expect(adminAPI.apiKeys.updateApiKeyGroup).not.toHaveBeenCalled()
  })

  it('previews only target-permitted groups and refreshes availability after an explicit grant', async () => {
    const grantable = group(6, { name: 'Exclusive', is_exclusive: true })
    vi.mocked(adminAPI.groups.getAll).mockResolvedValue([...groups, grantable] as any)
    vi.mocked(adminAPI.users.getAvailableGroups).mockResolvedValueOnce(groups).mockResolvedValue([...groups, grantable])
    vi.mocked(adminAPI.apiKeys.updateApiKeyGroup).mockResolvedValue({
      api_key: key({ group_route: { group_ids: [2, 3, 6], groups: [...groups, grantable] } }),
      auto_granted_group_access: true, granted_group_id: 6, granted_group_name: 'Exclusive'
    })
    const wrapper = mountModal()
    await openEditor(wrapper)
    expect(modelTags(wrapper)).toEqual(['model-2', 'model-3'])
    expect(adminAPI.users.getGroupModels).toHaveBeenCalledWith(7, 2, { signal: expect.any(AbortSignal) })
    await wrapper.get('[data-testid="key-group-add"][data-group-id="6"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('keys.groupModelsAfterGrant')
    expect(vi.mocked(adminAPI.users.getGroupModels).mock.calls.some((call) => call[1] === 6)).toBe(false)
    expect(adminAPI.apiKeys.updateApiKeyGroup).not.toHaveBeenCalled()
    await saveButton(wrapper).trigger('click')
    await flushPromises()
    expect(showSuccess).toHaveBeenCalledWith('admin.users.groupChangedWithGrant:Exclusive')
    expect(adminAPI.users.getAvailableGroups).toHaveBeenCalledTimes(2)
    expect(vi.mocked(adminAPI.users.getAvailableGroups).mock.calls.every((call) => call[0] === 7)).toBe(true)
    await openEditor(wrapper)
    expect(modelTags(wrapper)).toEqual(['model-2', 'model-3', 'model-6'])
    expect(wrapper.text()).not.toContain('keys.groupModelsAfterGrant')
    expect(userGetModels).not.toHaveBeenCalled()
  })

  it('keeps a denied save draft intact for retry and never grants during a model failure', async () => {
    vi.mocked(adminAPI.users.getGroupModels).mockRejectedValueOnce({ response: { status: 404 } })
    vi.mocked(adminAPI.apiKeys.updateApiKeyGroup).mockRejectedValueOnce({ response: { data: { detail: 'Permission expired' } } })
    const wrapper = mountModal()
    await openEditor(wrapper)
    expect(wrapper.text()).toContain('keys.groupModelsError')
    await wrapper.get('[data-testid="key-group-model-retry"]').trigger('click')
    await flushPromises()
    expect(modelTags(wrapper)).toEqual(['model-2', 'model-3'])
    await wrapper.findAll('[data-testid="key-group-move-down"]')[0].trigger('click')
    expect(adminAPI.apiKeys.updateApiKeyGroup).not.toHaveBeenCalled()
    await saveButton(wrapper).trigger('click')
    await flushPromises()
    expect(selectedIds(wrapper)).toEqual([3, 2])
    expect(wrapper.text()).toContain('Permission expired')
    expect(showError).toHaveBeenCalledWith('Permission expired')
    expect(saveButton(wrapper).element.disabled).toBe(false)
    await saveButton(wrapper).trigger('click')
    await flushPromises()
    expect(adminAPI.apiKeys.updateApiKeyGroup).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="admin-api-key-group-dialog"]').exists()).toBe(false)
  })

  it('locks duplicate saves, closing and switching keys while the save is pending', async () => {
    const pending = deferred<Awaited<ReturnType<typeof adminAPI.apiKeys.updateApiKeyGroup>>>()
    vi.mocked(adminAPI.users.getUserApiKeys).mockResolvedValue(response([key(), key({ id: 11, name: 'Other' })]))
    vi.mocked(adminAPI.apiKeys.updateApiKeyGroup).mockReturnValue(pending.promise)
    const wrapper = mountModal()
    await openEditor(wrapper)
    await saveButton(wrapper).trigger('click')
    expect(saveButton(wrapper).element.disabled).toBe(true)
    expect(wrapper.findComponent(OrderedKeyGroupPicker).props('disabled')).toBe(true)
    expect(wrapper.findComponent(KeyGroupProviderFilter).props('disabled')).toBe(true)
    await wrapper.get('[data-testid="admin-api-key-group-cancel"]').trigger('click')
    await wrapper.get('[data-testid="admin-api-key-group-11"]').trigger('click')
    for (const dialog of wrapper.findAllComponents(BaseDialogStub)) dialog.vm.$emit('close')
    saveButton(wrapper).element.dispatchEvent(new MouseEvent('click'))
    await flushPromises()
    expect(adminAPI.apiKeys.updateApiKeyGroup).toHaveBeenCalledOnce()
    expect(wrapper.get('[data-testid="admin-api-key-group-dialog"]').text()).toContain('Main')
    expect(wrapper.emitted('close')).toBeUndefined()
    pending.resolve({ api_key: key(), auto_granted_group_access: false })
    await flushPromises()
    expect(wrapper.find('[data-testid="admin-api-key-group-dialog"]').exists()).toBe(false)
  })
})

describe('UserApiKeysModal request isolation', () => {
  it('aborts keys, groups and availability on user changes and ignores their late results', async () => {
    const oldKeys = deferred<PaginatedResponse<ApiKey>>()
    const oldGroups = deferred<any[]>()
    const oldAvailable = deferred<Group[]>()
    vi.mocked(adminAPI.users.getUserApiKeys).mockReturnValueOnce(oldKeys.promise).mockResolvedValue(response([key({ user_id: 8, name: 'Current user key' })]))
    vi.mocked(adminAPI.groups.getAll).mockReturnValueOnce(oldGroups.promise).mockResolvedValue([group(20)] as any)
    vi.mocked(adminAPI.users.getAvailableGroups).mockReturnValueOnce(oldAvailable.promise).mockResolvedValue([group(20)])
    const wrapper = mountModal()
    const keySignal = vi.mocked(adminAPI.users.getUserApiKeys).mock.calls[0][1]!.signal!
    const groupSignal = (vi.mocked(adminAPI.groups.getAll).mock.calls[0][0] as { signal: AbortSignal }).signal
    const availableSignal = vi.mocked(adminAPI.users.getAvailableGroups).mock.calls[0][1]!.signal!
    await wrapper.setProps({ user: { ...user, id: 8, email: 'next@example.com' } })
    await flushPromises()
    expect([keySignal.aborted, groupSignal.aborted, availableSignal.aborted]).toEqual([true, true, true])
    oldKeys.resolve(response([key({ name: 'Stale key' })]))
    oldGroups.resolve([group(80, { is_exclusive: true })])
    oldAvailable.resolve([group(90)])
    await flushPromises()
    expect(wrapper.text()).toContain('Current user key')
    expect(wrapper.text()).not.toContain('Stale key')
    await openEditor(wrapper)
    expect(candidateIds(wrapper)).toEqual([20])
    expect(adminAPI.users.getGroupModels).not.toHaveBeenCalled()
  })

  it('aborts previews on key changes and only displays inventories for the current user', async () => {
    const first = deferred<{ group_id: number; models: string[] }>()
    vi.mocked(adminAPI.users.getUserApiKeys).mockResolvedValue(response([key({ multi_group_routing_enabled: false }), key({ id: 11, group_id: 4, group: groups[2], multi_group_routing_enabled: false })]))
    vi.mocked(adminAPI.users.getGroupModels).mockReturnValueOnce(first.promise)
    const wrapper = mountModal()
    await openEditor(wrapper)
    const oldSignal = vi.mocked(adminAPI.users.getGroupModels).mock.calls[0][2]!.signal!
    await wrapper.get('[data-testid="admin-api-key-group-11"]').trigger('click')
    await flushPromises()
    expect(oldSignal.aborted).toBe(true)
    expect(modelTags(wrapper)).toEqual(['model-4'])
    first.resolve({ group_id: 2, models: ['stale-model'] })
    await flushPromises()
    expect(modelTags(wrapper)).toEqual(['model-4'])
    await wrapper.setProps({ user: { ...user, id: 8 } })
    await openEditor(wrapper, 11)
    expect(adminAPI.users.getGroupModels).toHaveBeenLastCalledWith(8, 4, { signal: expect.any(AbortSignal) })
  })

  it('ignores a late save and auto-grant refresh after the target user changes', async () => {
    const pending = deferred<Awaited<ReturnType<typeof adminAPI.apiKeys.updateApiKeyGroup>>>()
    vi.mocked(adminAPI.apiKeys.updateApiKeyGroup).mockReturnValue(pending.promise)
    const wrapper = mountModal()
    await openEditor(wrapper)
    await saveButton(wrapper).trigger('click')
    const signal = vi.mocked(adminAPI.apiKeys.updateApiKeyGroup).mock.calls[0][2]!.signal!
    vi.mocked(adminAPI.users.getUserApiKeys).mockResolvedValue(response([key({ user_id: 8, name: 'New target key' })]))
    await wrapper.setProps({ user: { ...user, id: 8 } })
    await flushPromises()
    expect(signal.aborted).toBe(true)
    pending.resolve({ api_key: key({ name: 'Stale update' }), auto_granted_group_access: true, granted_group_name: 'Stale grant' })
    await flushPromises()
    expect(wrapper.text()).toContain('New target key')
    expect(wrapper.text()).not.toContain('Stale update')
    expect(showSuccess).not.toHaveBeenCalled()
    expect(showError).not.toHaveBeenCalled()
    expect(vi.mocked(adminAPI.users.getAvailableGroups).mock.calls.map((call) => call[0])).toEqual([7, 8])
  })

  it('isolates a close and reopen of the same user from pending key and model requests', async () => {
    const oldModels = deferred<{ group_id: number; models: string[] }>()
    vi.mocked(adminAPI.users.getGroupModels).mockReturnValueOnce(oldModels.promise)
    const wrapper = mountModal()
    await openEditor(wrapper)
    const oldModelSignal = vi.mocked(adminAPI.users.getGroupModels).mock.calls[0][2]!.signal!
    const oldKeySignal = vi.mocked(adminAPI.users.getUserApiKeys).mock.calls[0][1]!.signal!
    await wrapper.setProps({ show: false })
    expect(oldModelSignal.aborted).toBe(true)
    expect(oldKeySignal.aborted).toBe(true)
    await wrapper.setProps({ show: true })
    await openEditor(wrapper)
    oldModels.reject(new Error('Late closed request'))
    await flushPromises()
    expect(modelTags(wrapper)).toEqual(['model-2', 'model-3'])
    expect(wrapper.text()).not.toContain('keys.groupModelsError')
    expect(adminAPI.users.getUserApiKeys).toHaveBeenCalledTimes(2)
  })

  it('keeps group read failures retryable and cannot save before permissions finish loading', async () => {
    const pending = deferred<Group[]>()
    vi.mocked(adminAPI.users.getAvailableGroups).mockReturnValueOnce(pending.promise).mockResolvedValue(groups)
    const wrapper = mountModal()
    await openEditor(wrapper)
    expect(saveButton(wrapper).element.disabled).toBe(true)
    expect(adminAPI.users.getGroupModels).not.toHaveBeenCalled()
    pending.reject(new Error('Availability failed'))
    await flushPromises()
    expect(wrapper.text()).toContain('admin.users.failedToLoadKeyGroups')
    expect(saveButton(wrapper).element.disabled).toBe(true)
    const retry = wrapper.findAll('button').find((button) => button.text() === 'common.tryAgain')!
    await retry.trigger('click')
    await flushPromises()
    expect(saveButton(wrapper).element.disabled).toBe(false)
    expect(selectedIds(wrapper)).toEqual([2, 3])
    expect(adminAPI.apiKeys.updateApiKeyGroup).not.toHaveBeenCalled()
  })
})

describe('UserApiKeysModal clipboard', () => {
  it('copies the complete key and only shows copied feedback after a true result', async () => {
    const wrapper = mountModal()
    await flushPromises()
    const text = wrapper.get('[data-testid="admin-api-key-text-10"]').text()
    expect(text).toBe('sk-abcdefghijklmnopq...34567890')
    const copy = wrapper.get('[data-testid="admin-api-key-copy-10"]')
    expect(copy.attributes('title')).toBe('keys.copyToClipboard')
    expect(copy.attributes('aria-label')).toBe('keys.copyToClipboard')
    await copy.trigger('click')
    await flushPromises()
    expect(clipboardCopy).toHaveBeenCalledWith(key().key, 'keys.copied')
    expect(copy.attributes('title')).toBe('keys.copied')
    expect(copy.get('[data-icon="check"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="admin-api-key-group-dialog"]').exists()).toBe(false)
    clipboardCopy.mockResolvedValueOnce(false)
    await copy.trigger('click')
    await flushPromises()
    expect(copy.attributes('title')).toBe('keys.copyToClipboard')
    expect(copy.find('[data-icon="check"]').exists()).toBe(false)
    expect(showSuccess).not.toHaveBeenCalled()
    expect(adminAPI.apiKeys.updateApiKeyGroup).not.toHaveBeenCalled()
  })

  it('renders and copies a short key without duplicate fragments', async () => {
    vi.mocked(adminAPI.users.getUserApiKeys).mockResolvedValue(response([key({ key: 'sk-short' })]))
    const wrapper = mountModal()
    await flushPromises()
    expect(wrapper.get('[data-testid="admin-api-key-text-10"]').text()).toBe('sk-short')
    await wrapper.get('[data-testid="admin-api-key-copy-10"]').trigger('click')
    expect(clipboardCopy).toHaveBeenCalledWith('sk-short', 'keys.copied')
  })
})
