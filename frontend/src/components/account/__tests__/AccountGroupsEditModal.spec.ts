import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import AccountGroupsEditModal from '../AccountGroupsEditModal.vue'
import GroupSelector from '@/components/common/GroupSelector.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import type { Account, Group } from '@/types'

const mocks = vi.hoisted(() => ({
  getAll: vi.fn(), update: vi.fn(), checkMixedChannelRisk: vi.fn(), showError: vi.fn(), showSuccess: vi.fn()
}))
const authState = vi.hoisted(() => ({ isSimpleMode: false }))
vi.mock('@/api/admin', () => ({ adminAPI: {
  groups: { getAll: mocks.getAll },
  accounts: { update: mocks.update, checkMixedChannelRisk: mocks.checkMixedChannelRisk },
  virtualGroups: { list: vi.fn().mockResolvedValue([]) }
} }))
vi.mock('@/stores/app', () => ({ useAppStore: () => mocks }))
vi.mock('@/stores', () => ({ useAuthStore: () => authState }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string, params?: unknown) => params ? `${key}:${JSON.stringify(params)}` : key }) }))
enableAutoUnmount(afterEach)

const group = (id: number, platform = 'openai', status = 'active') => ({
  id, name: `Group ${id}`, platform, status, subscription_type: 'standard', rate_multiplier: 1
}) as Group
const catalog = [group(1), group(2, 'anthropic'), group(3, 'gemini'), group(4, 'antigravity'), group(5, 'composite'), group(6, 'openai', 'inactive')]
const account = (overrides: Partial<Account> = {}) => ({
  id: 42, name: 'Account 42', platform: 'openai', type: 'oauth', group_ids: [1],
  ...overrides
}) as Account
const risk = { has_risk: true, details: { group_id: 2, group_name: 'Claude', current_platform: 'anthropic', other_platform: 'antigravity' } }

function mountModal(value = account(), catalogProps: Partial<Pick<InstanceType<typeof AccountGroupsEditModal>['$props'], 'groups' | 'loading' | 'loadError'>> = {}) {
  return mount(AccountGroupsEditModal, {
    props: { show: true, account: value, groups: catalog, loading: false, loadError: '', ...catalogProps },
    global: { stubs: {
      BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' },
      GroupBadge: { props: ['name'], template: '<span>{{ name }}</span>' },
      Icon: true
    } }
  })
}

beforeEach(() => {
  vi.clearAllMocks()
  authState.isSimpleMode = false
  mocks.update.mockReset().mockImplementation(async (id, payload) => account({ id, group_ids: payload.group_ids }))
  mocks.checkMixedChannelRisk.mockReset().mockResolvedValue({ has_risk: false })
})

describe('AccountGroupsEditModal', () => {
  it('uses the shared catalog and preserves assigned IDs missing from it', async () => {
    const assigned = group(6, 'openai', 'inactive')
    const wrapper = mountModal(account({ group_ids: [1, 6, 77], groups: [assigned] }), { groups: [group(1)] })

    expect(mocks.getAll).not.toHaveBeenCalled()
    expect(wrapper.getComponent(GroupSelector).props('groups')).toEqual([group(1), assigned])
    expect(wrapper.getComponent(GroupSelector).props('modelValue')).toEqual([1, 6, 77])
    await wrapper.get('[data-testid="account-groups-save"]').trigger('click')
    await flushPromises()
    expect(mocks.update).toHaveBeenCalledWith(42, { group_ids: [1, 6, 77] })
    expect(mocks.showSuccess).toHaveBeenCalledWith('admin.accounts.accountUpdated')
    expect(wrapper.emitted('updated')?.[0]?.[0]).toMatchObject({ id: 42, group_ids: [1, 6, 77] })
    expect(wrapper.emitted('close')).toHaveLength(1)
    expect(mocks.checkMixedChannelRisk).not.toHaveBeenCalled()
  })

  it('supports assigning an inactive group to an ungrouped account', async () => {
    const wrapper = mountModal(account({ group_ids: [] }))
    await flushPromises()
    await wrapper.get('input[value="6"]').setValue(true)
    await wrapper.get('[data-testid="account-groups-save"]').trigger('click')
    await flushPromises()
    expect(mocks.update).toHaveBeenCalledWith(42, { group_ids: [6] })
  })

  it('sends an explicit empty array when clearing all groups', async () => {
    const wrapper = mountModal(account({ group_ids: [1, 6] }))
    await flushPromises()
    await wrapper.get('input[value="1"]').setValue(false)
    await wrapper.get('input[value="6"]').setValue(false)
    await wrapper.get('[data-testid="account-groups-save"]').trigger('click')
    await flushPromises()
    expect(mocks.update).toHaveBeenCalledWith(42, { group_ids: [] })
  })

  it('passes the platform and mixed scheduling setting to the existing selector', async () => {
    const wrapper = mountModal(account({ platform: 'antigravity', extra: { mixed_scheduling: true }, group_ids: [2, 3, 4] }))
    await flushPromises()
    const selector = wrapper.getComponent(GroupSelector)
    expect(selector.props('platform')).toBe('antigravity')
    expect(selector.props('mixedScheduling')).toBe(true)
    expect(wrapper.find('input[value="2"]').exists()).toBe(true)
    expect(wrapper.find('input[value="3"]').exists()).toBe(true)
    expect(wrapper.find('input[value="1"]').exists()).toBe(false)
    await wrapper.setProps({ account: account({ id: 43, platform: 'antigravity', extra: { mixed_scheduling: false } }) })
    await flushPromises()
    expect(wrapper.getComponent(GroupSelector).props('mixedScheduling')).toBe(false)
    expect(wrapper.find('input[value="2"]').exists()).toBe(false)
  })

  it('uses normal visible groups in simple mode', async () => {
    authState.isSimpleMode = true
    const wrapper = mountModal(account({ group_ids: [1, 6] }))
    await flushPromises()
    expect(wrapper.find('input[value="5"]').exists()).toBe(false)
    expect(wrapper.getComponent(GroupSelector).props('modelValue')).toEqual([1, 6])
    await wrapper.get('[data-testid="account-groups-save"]').trigger('click')
    await flushPromises()
    expect(mocks.update).toHaveBeenCalledWith(42, { group_ids: [1, 6] })
  })

  it('blocks saving while the shared catalog loads and requests a retry on failure', async () => {
    const wrapper = mountModal(account(), { groups: [], loading: true })
    expect(wrapper.get('[role="status"]').text()).toBe('common.loading')
    expect(wrapper.get('[data-testid="account-groups-save"]').attributes('disabled')).toBeDefined()
    await wrapper.setProps({ loading: false, loadError: 'catalog unavailable' })
    expect(wrapper.get('[role="alert"]').text()).toBe('catalog unavailable')
    expect(wrapper.findComponent(GroupSelector).exists()).toBe(false)
    await wrapper.get('[data-testid="account-groups-save"]').trigger('click')
    expect(mocks.update).not.toHaveBeenCalled()
    await wrapper.findAll('button').find(button => button.text() === 'common.tryAgain')!.trigger('click')
    expect(wrapper.emitted('retry')).toHaveLength(1)
    expect(mocks.getAll).not.toHaveBeenCalled()
    await wrapper.setProps({ groups: catalog, loadError: '' })
    expect(wrapper.getComponent(GroupSelector).props('modelValue')).toEqual([1])
    expect(wrapper.get('[data-testid="account-groups-save"]').attributes('disabled')).toBeUndefined()
  })

  it('retains the selection and dialog after an update error', async () => {
    mocks.update.mockRejectedValueOnce({ message: 'update failed' })
    const wrapper = mountModal()
    await flushPromises()
    await wrapper.get('input[value="6"]').setValue(true)
    await wrapper.get('[data-testid="account-groups-save"]').trigger('click')
    await flushPromises()
    expect(mocks.showError).toHaveBeenCalledWith('update failed')
    expect(wrapper.getComponent(GroupSelector).props('modelValue')).toEqual([1, 6])
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(wrapper.get('[data-testid="account-groups-save"]').attributes('disabled')).toBeUndefined()
  })

  it.each(['anthropic', 'antigravity'] as const)('prechecks %s and waits for explicit risk confirmation', async (platform) => {
    mocks.checkMixedChannelRisk.mockResolvedValue(risk)
    const wrapper = mountModal(account({ platform, group_ids: [2] }))
    await flushPromises()
    await wrapper.get('[data-testid="account-groups-save"]').trigger('click')
    await flushPromises()
    expect(mocks.checkMixedChannelRisk).toHaveBeenCalledWith({ platform, group_ids: [2], account_id: 42 })
    expect(mocks.update).not.toHaveBeenCalled()
    const confirm = wrapper.getComponent(ConfirmDialog)
    expect(confirm.props('show')).toBe(true)
    expect(confirm.props('message')).toContain('admin.accounts.mixedChannelWarning:')
    confirm.vm.$emit('cancel')
    await flushPromises()
    expect(mocks.update).not.toHaveBeenCalled()
    expect(wrapper.getComponent(GroupSelector).props('modelValue')).toEqual([2])

    await wrapper.get('[data-testid="account-groups-save"]').trigger('click')
    await flushPromises()
    confirm.vm.$emit('confirm')
    await flushPromises()
    expect(mocks.update).toHaveBeenCalledWith(42, { group_ids: [2], confirm_mixed_channel_risk: true })
  })

  it('prechecks and saves without a confirmation flag when there is no risk', async () => {
    const wrapper = mountModal(account({ platform: 'anthropic', group_ids: [] }))
    await flushPromises()
    await wrapper.get('[data-testid="account-groups-save"]').trigger('click')
    await flushPromises()
    expect(mocks.checkMixedChannelRisk).toHaveBeenCalledWith({ platform: 'anthropic', group_ids: [], account_id: 42 })
    expect(mocks.update).toHaveBeenCalledWith(42, { group_ids: [] })
  })

  it('does not submit if risk prechecking fails', async () => {
    mocks.checkMixedChannelRisk.mockRejectedValueOnce({ message: 'risk check failed' })
    const wrapper = mountModal(account({ platform: 'anthropic', group_ids: [2] }))
    await flushPromises()
    await wrapper.get('[data-testid="account-groups-save"]').trigger('click')
    await flushPromises()
    expect(mocks.update).not.toHaveBeenCalled()
    expect(mocks.showError).toHaveBeenCalledWith('risk check failed')
    expect(wrapper.getComponent(GroupSelector).props('modelValue')).toEqual([2])
    expect(wrapper.emitted('close')).toBeUndefined()
  })

  it('handles a server-side mixed channel conflict through explicit confirmation and retry', async () => {
    mocks.update.mockRejectedValueOnce({ status: 409, error: 'mixed_channel_warning', message: 'server risk warning' })
    const wrapper = mountModal(account({ platform: 'anthropic', group_ids: [2] }))
    await flushPromises()
    await wrapper.get('[data-testid="account-groups-save"]').trigger('click')
    await flushPromises()
    const confirm = wrapper.getComponent(ConfirmDialog)
    expect(confirm.props('show')).toBe(true)
    expect(confirm.props('message')).toBe('server risk warning')
    expect(mocks.update).toHaveBeenCalledTimes(1)
    confirm.vm.$emit('confirm')
    await flushPromises()
    expect(mocks.update).toHaveBeenNthCalledWith(1, 42, { group_ids: [2] })
    expect(mocks.update).toHaveBeenNthCalledWith(2, 42, { group_ids: [2], confirm_mixed_channel_risk: true })
  })

  it('invalidates a pending confirmation when the selection changes', async () => {
    mocks.checkMixedChannelRisk.mockResolvedValue(risk)
    const wrapper = mountModal(account({ platform: 'anthropic', group_ids: [2] }))
    await flushPromises()
    await wrapper.get('[data-testid="account-groups-save"]').trigger('click')
    await flushPromises()
    wrapper.getComponent(GroupSelector).vm.$emit('update:modelValue', [5])
    await flushPromises()
    wrapper.getComponent(ConfirmDialog).vm.$emit('confirm')
    await flushPromises()
    expect(mocks.update).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="account-groups-save"]').trigger('click')
    await flushPromises()
    expect(mocks.checkMixedChannelRisk).toHaveBeenLastCalledWith({ platform: 'anthropic', group_ids: [5], account_id: 42 })
  })

  it('blocks repeated submits while the update is in flight', async () => {
    let resolveUpdate!: (value: Account) => void
    mocks.update.mockReturnValueOnce(new Promise<Account>((resolve) => { resolveUpdate = resolve }))
    const wrapper = mountModal()
    await flushPromises()
    const save = wrapper.get('[data-testid="account-groups-save"]')
    void save.trigger('click')
    void save.trigger('click')
    await wrapper.vm.$nextTick()
    expect(mocks.update).toHaveBeenCalledTimes(1)
    expect(save.attributes('disabled')).toBeDefined()
    expect(wrapper.get('fieldset').attributes('disabled')).toBeDefined()
    resolveUpdate(account())
    await flushPromises()
    expect(wrapper.emitted('updated')).toHaveLength(1)
  })

  it('uses the current account selection when the shared catalog finishes loading', async () => {
    const wrapper = mountModal(account(), { groups: [], loading: true })
    await wrapper.setProps({ account: account({ id: 43, group_ids: [6] }) })
    await wrapper.setProps({ groups: catalog, loading: false })
    expect(wrapper.getComponent(GroupSelector).props('groups')).toEqual(catalog)
    expect(wrapper.getComponent(GroupSelector).props('modelValue')).toEqual([6])

    await wrapper.get('input[value="1"]').setValue(true)
    await wrapper.setProps({ groups: [...catalog, group(7)] })
    expect(wrapper.getComponent(GroupSelector).props('modelValue')).toEqual([6, 1])
    expect(mocks.getAll).not.toHaveBeenCalled()
  })
})
