import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import SubscriptionsView from '../SubscriptionsView.vue'

const { list, bulkAction, bulkAssign, listUsers, showError } = vi.hoisted(() => ({
  list: vi.fn(), bulkAction: vi.fn(), bulkAssign: vi.fn(), listUsers: vi.fn(), showError: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    subscriptions: { list, bulkAction, bulkAssign },
    groups: { getAll: vi.fn().mockResolvedValue([]) },
    users: { list: listUsers }
  }
}))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError, showSuccess: vi.fn() }) }))
vi.mock('vue-i18n', async () => ({
  ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'),
  useI18n: () => ({ t: (key: string) => key })
}))

const rows = [
  { id: 1, user_id: 11, group_id: 1, status: 'active', user: { email: 'active@example.com' } },
  { id: 2, user_id: 22, group_id: 1, status: 'expired', user: { email: 'expired@example.com' } },
  { id: 3, user_id: 33, group_id: 1, status: 'revoked', user: { email: 'revoked@example.com' } },
  { id: 4, user_id: 44, group_id: 1, status: 'suspended', user: { email: 'suspended@example.com' } },
  { id: 5, user_id: 55, group_id: 1, status: 'unknown', user: { email: 'unknown@example.com' } }
]

function mountView() {
  return mount(SubscriptionsView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>' },
        DataTable: { name: 'DataTable', props: ['data', 'selectedKeys'], emits: ['update:selectedKeys', 'sort'], template: '<div />' },
        BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' },
        Pagination: true, Select: true, ConfirmDialog: true, Icon: true,
        GroupBadge: true, GroupOptionItem: true, EmptyState: true, Teleport: true, RouterLink: true
      }
    }
  })
}

let wrapper: ReturnType<typeof mountView>

beforeEach(async () => {
  vi.clearAllMocks()
  localStorage.clear()
  sessionStorage.clear()
  localStorage.setItem('auth_user', JSON.stringify({ id: 777 }))
  list.mockResolvedValue({ items: rows, total: 60, pages: 3 })
  wrapper = mountView()
  await flushPromises()
})
afterEach(() => {
  wrapper.unmount()
  vi.useRealTimers()
})

async function select(ids: number[]) {
  wrapper.getComponent({ name: 'DataTable' }).vm.$emit('update:selectedKeys', ids)
  await flushPromises()
}

describe('subscription bulk operations', () => {
  it('uses eligible selected rows and retains failures and untouched selections after a partial result', async () => {
    bulkAction.mockResolvedValue({ success_count: 1, failed_count: 1, results: [
      { subscription_id: 1, success: true },
      { subscription_id: 2, success: false, error: 'Cannot adjust this subscription' }
    ] })
    await select([1, 2, 3])
    await wrapper.get('[data-test="bulk-extend"]').trigger('click')
    const form = wrapper.get('#bulk-subscription-action-form')
    expect(form.text()).toContain('active@example.com')
    expect(form.text()).toContain('expired@example.com')
    expect(form.text()).not.toContain('revoked@example.com')
    await form.trigger('submit')
    await flushPromises()

    expect(bulkAction).toHaveBeenCalledWith({ subscription_ids: [1, 2], action: 'extend', days: 30 }, expect.any(String))
    expect(wrapper.getComponent({ name: 'DataTable' }).props('selectedKeys')).toEqual([2, 3])
    expect(form.text()).toContain('Cannot adjust this subscription')
    expect(list).toHaveBeenCalledTimes(2)
  })

  it.each([
    { action: 'extend', parameters: { days: 30 } },
    { action: 'reset_quota', parameters: { daily: true, weekly: true, monthly: true } },
    { action: 'revoke', parameters: {} }
  ])('submits suspended subscriptions for $action', async ({ action, parameters }) => {
    bulkAction.mockResolvedValue({ success_count: 1, failed_count: 0, results: [
      { subscription_id: 4, success: true }
    ] })
    await select([4])
    const button = wrapper.get(`[data-test="bulk-${action}"]`)
    expect(button.attributes('disabled')).toBeUndefined()
    expect(button.text()).toContain('(1)')
    expect(wrapper.get('[data-test="bulk-restore"]').attributes('disabled')).toBeDefined()
    await button.trigger('click')
    const form = wrapper.get('#bulk-subscription-action-form')
    expect(form.text()).toContain('suspended@example.com')
    await form.trigger('submit')
    await flushPromises()
    expect(bulkAction).toHaveBeenCalledTimes(1)
    expect(bulkAction).toHaveBeenCalledWith(
      { subscription_ids: [4], action, ...parameters }, expect.any(String)
    )
    expect(wrapper.getComponent({ name: 'DataTable' }).props('selectedKeys')).toEqual([])
  })

  it.each([
    { action: 'extend', ids: [1, 2, 4], parameters: { days: 30 } },
    { action: 'reset_quota', ids: [1, 4], parameters: { daily: true, weekly: true, monthly: true } },
    { action: 'revoke', ids: [1, 2, 4], parameters: {} },
    { action: 'restore', ids: [3], parameters: {} }
  ])('filters mixed statuses for $action before confirming and submitting', async ({ action, ids, parameters }) => {
    bulkAction.mockResolvedValue({ success_count: ids.length, failed_count: 0, results:
      ids.map(subscription_id => ({ subscription_id, success: true }))
    })
    await select([1, 2, 3, 4, 5])
    const button = wrapper.get(`[data-test="bulk-${action}"]`)
    expect(button.text()).toContain(`(${ids.length})`)
    await button.trigger('click')
    const form = wrapper.get('#bulk-subscription-action-form')
    for (const row of rows) {
      expect(form.text().includes(row.user.email)).toBe(ids.includes(row.id))
    }
    await form.trigger('submit')
    await flushPromises()
    expect(bulkAction).toHaveBeenCalledTimes(1)
    expect(bulkAction).toHaveBeenCalledWith(
      { subscription_ids: ids, action, ...parameters }, expect.any(String)
    )
    expect(wrapper.getComponent({ name: 'DataTable' }).props('selectedKeys')).toEqual(
      [1, 2, 3, 4, 5].filter(id => !ids.includes(id))
    )
  })

  it('keeps suspended and revoked filters available and restores a revoked filtered row', async () => {
    const statusFilter = wrapper.findAllComponents({ name: 'Select' })[0]!
    const options = statusFilter.props('options') as { value: string }[]
    expect(options.map(option => option.value)).toEqual(['', 'active', 'expired', 'suspended', 'revoked'])
    list.mockResolvedValue({ items: [rows[2]], total: 1, pages: 1 })
    statusFilter.vm.$emit('update:modelValue', 'revoked')
    statusFilter.vm.$emit('change')
    await flushPromises()
    expect(list).toHaveBeenLastCalledWith(expect.any(Number), expect.any(Number),
      expect.objectContaining({ status: 'revoked' }), expect.anything())
    await select([3])
    await wrapper.get('[data-test="bulk-restore"]').trigger('click')
    bulkAction.mockResolvedValue({ success_count: 1, failed_count: 0, results: [
      { subscription_id: 3, success: true }
    ] })
    await wrapper.get('#bulk-subscription-action-form').trigger('submit')
    await flushPromises()
    expect(bulkAction).toHaveBeenCalledTimes(1)
    expect(bulkAction).toHaveBeenCalledWith(
      { subscription_ids: [3], action: 'restore' }, expect.any(String)
    )
  })

  it.each([2, 5])('disables reset and restore for ineligible status row %s', async (id) => {
    await select([id])
    for (const action of id === 5 ? ['extend', 'reset_quota', 'revoke', 'restore'] : ['reset_quota', 'restore']) {
      expect(wrapper.get(`[data-test="bulk-${action}"]`).attributes('disabled')).toBeDefined()
    }
    expect(bulkAction).not.toHaveBeenCalled()
  })

  it('disables operations that do not apply to the selected status', async () => {
    await select([3])
    for (const action of ['extend', 'reset_quota', 'revoke']) {
      expect(wrapper.get(`[data-test="bulk-${action}"]`).attributes('disabled')).toBeDefined()
    }
    expect(wrapper.get('[data-test="bulk-restore"]').attributes('disabled')).toBeUndefined()
  })

  it('clears selection on pagination, sorting, and filters and rejects IDs outside the visible page', async () => {
    await select([1, 999])
    expect(wrapper.getComponent({ name: 'DataTable' }).props('selectedKeys')).toEqual([1])
    wrapper.getComponent({ name: 'Pagination' }).vm.$emit('update:page', 2)
    await flushPromises()
    expect(wrapper.getComponent({ name: 'DataTable' }).props('selectedKeys')).toEqual([])
    await select([2])
    wrapper.getComponent({ name: 'DataTable' }).vm.$emit('sort', 'status', 'asc')
    await flushPromises()
    expect(wrapper.getComponent({ name: 'DataTable' }).props('selectedKeys')).toEqual([])
    await select([3])
    wrapper.findAllComponents({ name: 'Select' })[0]!.vm.$emit('change')
    await flushPromises()
    expect(wrapper.getComponent({ name: 'DataTable' }).props('selectedKeys')).toEqual([])
  })

  it('assigns multiple users once and retries only failed users', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    await wrapper.findAll('button').find(button => button.text() === 'admin.subscriptions.assignSubscription')!.trigger('click')
    const form = wrapper.get('#assign-subscription-form')
    await form.get('input[type="checkbox"]').setValue(true)
    form.getComponent({ name: 'Select' }).vm.$emit('update:modelValue', 7)
    const search = form.get('[data-assign-user-search] input')
    for (const id of [11, 22]) {
      listUsers.mockResolvedValue({ items: [{ id, email: `user${id}@example.com` }] })
      await search.trigger('focus')
      await search.setValue(`user${id}`)
      await vi.advanceTimersByTimeAsync(300)
      await flushPromises()
      await form.get('[data-assign-user-search] button').trigger('click')
    }
    expect(form.get('[data-test="assign-users"]').text()).toContain('user11@example.com')
    expect(form.get('[data-test="assign-users"]').text()).toContain('user22@example.com')
    let resolveAssign!: (result: unknown) => void
    bulkAssign.mockReturnValueOnce(new Promise(resolve => { resolveAssign = resolve }))
    await form.trigger('submit')
    await form.trigger('submit')
    expect(bulkAssign).toHaveBeenCalledTimes(1)
    expect(bulkAssign).toHaveBeenCalledWith({ user_ids: [11, 22], group_id: 7, validity_days: 30 })
    resolveAssign({ success_count: 1, failed_count: 1, subscriptions: [{ user_id: 11 }], errors: ['User 22: conflict'] })
    await flushPromises()
    expect(form.get('[data-test="assign-users"]').text()).not.toContain('user11@example.com')
    expect(form.get('[data-test="assign-users"]').text()).toContain('user22@example.com')
    expect(form.get('[data-test="batch-assign-result"]').text()).toContain('User 22: conflict')
    bulkAssign.mockResolvedValueOnce({ success_count: 1, failed_count: 0, subscriptions: [{ user_id: 22 }], errors: [] })
    await form.trigger('submit')
    await flushPromises()
    expect(bulkAssign).toHaveBeenLastCalledWith({ user_ids: [22], group_id: 7, validity_days: 30 })
    expect(form.find('[data-test="assign-users"]').exists()).toBe(false)
  })
})
