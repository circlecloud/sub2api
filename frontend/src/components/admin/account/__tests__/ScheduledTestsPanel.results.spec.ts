import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, shallowMount } from '@vue/test-utils'

vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key }),
}))
enableAutoUnmount(afterEach)

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

import ScheduledTestsPanel from '../ScheduledTestsPanel.vue'
const { listByAccount, listResults, create, update, deletePlan, showError, showSuccess } = vi.hoisted(() => ({
  listByAccount: vi.fn(), listResults: vi.fn(), create: vi.fn(), update: vi.fn(), deletePlan: vi.fn(), showError: vi.fn(), showSuccess: vi.fn(),
}))
vi.mock('@/api/admin', () => ({ adminAPI: { scheduledTests: { listByAccount, listResults, create, update, delete: deletePlan } } }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError, showSuccess }) }))

async function openPanel() {
  const wrapper = shallowMount(ScheduledTestsPanel, {
    props: { show: false, accountId: 1, modelOptions: [] },
    global: { stubs: { BaseDialog: { template: '<div><slot /></div>' } } },
  })
  await wrapper.setProps({ show: true })
  await flushPromises()
  return wrapper
}
const result = (id: number) => ({ id, latency_ms: id, status: 'success', started_at: '2026-10-03T00:00:00Z' })

describe('scheduled test result selection', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    listByAccount.mockImplementation(async accountId => [1, 2].map(id => ({ id: accountId === 1 ? id : accountId * 10 + id, account_id: accountId, model_id: `model-${id}`, cron_expression: '0 * * * *', max_results: 100, enabled: true })))
  })

  it.each(['resolve', 'reject'] as const)('isolates a late account plan list that %ss after switching accounts', async outcome => {
    const old = deferred<any[]>()
    listByAccount.mockReturnValueOnce(old.promise).mockResolvedValueOnce([{ id: 22, account_id: 2, model_id: 'model-b', enabled: true }])
    const wrapper = await openPanel()
    await wrapper.setProps({ accountId: 2 })
    await flushPromises()
    if (outcome === 'resolve') old.resolve([{ id: 11, account_id: 1, model_id: 'model-a', enabled: true }])
    else old.reject(new Error('obsolete error'))
    await flushPromises()
    expect((wrapper.vm as any).plans).toMatchObject([{ id: 22, account_id: 2 }])
    expect(wrapper.text()).not.toContain('model-a')
    expect(showError).not.toHaveBeenCalled()
    expect(listByAccount).toHaveBeenCalledWith(2)
  })

  it('isolates a list request after closing and reopening the same account', async () => {
    const old = deferred<any[]>()
    const latest = deferred<any[]>()
    listByAccount.mockReturnValueOnce(old.promise).mockReturnValueOnce(latest.promise)
    const wrapper = await openPanel()
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    old.resolve([{ id: 11, account_id: 1, model_id: 'old' }])
    await flushPromises()
    expect((wrapper.vm as any).plans).toEqual([])
    expect((wrapper.vm as any).loading).toBe(true)
    latest.resolve([{ id: 12, account_id: 1, model_id: 'new' }])
    await flushPromises()
    expect((wrapper.vm as any).plans).toMatchObject([{ id: 12 }])
    expect((wrapper.vm as any).loading).toBe(false)
  })

  it.each([['resolve', false], ['reject', false], ['resolve', true], ['reject', true]] as const)('keeps the new create draft while an old creation %ss (same account %s)', async (outcome, sameAccount) => {
    const old = deferred<any>()
    const latest = deferred<any>()
    create.mockReturnValueOnce(old.promise).mockReturnValueOnce(latest.promise)
    const wrapper = await openPanel()
    const state = wrapper.vm as any
    Object.assign(state.newPlan, { model_id: 'a-model', cron_expression: '0 * * * *' })
    const creatingA = state.handleCreate()
    if (sameAccount) {
      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true })
    } else await wrapper.setProps({ accountId: 2 })
    await flushPromises()
    Object.assign(state.newPlan, { model_id: 'b-model', cron_expression: '*/5 * * * *' })
    state.showAddForm = true
    const creatingB = state.handleCreate()
    if (outcome === 'resolve') old.resolve({ id: 11, account_id: 1 })
    else old.reject(new Error('A failed'))
    await creatingA
    await flushPromises()
    expect(state.newPlan).toMatchObject({ model_id: 'b-model', cron_expression: '*/5 * * * *' })
    expect(state.showAddForm).toBe(true)
    expect(state.creating).toBe(true)
    expect(showError).not.toHaveBeenCalled()
    expect(showSuccess).not.toHaveBeenCalled()
    latest.resolve({ id: 22, account_id: sameAccount ? 1 : 2 })
    await creatingB
    expect(create).toHaveBeenNthCalledWith(2, expect.objectContaining({ account_id: sameAccount ? 1 : 2, model_id: 'b-model' }))
    expect(state.creating).toBe(false)
    expect(state.showAddForm).toBe(false)
  })

  it('does not mutate a previous account’s plans from the current panel', async () => {
    const wrapper = await openPanel()
    const state = wrapper.vm as any
    const oldPlan = { ...state.plans[0] }
    state.confirmDeletePlan(oldPlan)
    state.startEdit(oldPlan)
    await wrapper.setProps({ accountId: 2 })
    await flushPromises()
    await state.handleToggleEnabled(oldPlan, false)
    state.startEdit(oldPlan)
    state.confirmDeletePlan(oldPlan)
    await state.handleDelete()
    await state.handleEdit()
    await state.toggleExpand(oldPlan.id)
    expect(state.editingPlanId).toBeNull()
    expect(state.showDeleteConfirm).toBe(false)
    expect(update).not.toHaveBeenCalled()
    expect(deletePlan).not.toHaveBeenCalled()
    expect(listResults).not.toHaveBeenCalled()
  })

  it.each(['toggle', 'edit', 'delete'] as const)('isolates a late %s mutation and results from the next account', async action => {
    const old = deferred<any>()
    update.mockReturnValueOnce(old.promise)
    deletePlan.mockReturnValueOnce(old.promise)
    const wrapper = await openPanel()
    const state = wrapper.vm as any
    const oldPlan = { ...state.plans[0] }
    let pending: Promise<void>
    if (action === 'toggle') pending = state.handleToggleEnabled(oldPlan, false)
    else if (action === 'edit') { state.startEdit(oldPlan); pending = state.handleEdit() }
    else { state.confirmDeletePlan(oldPlan); pending = state.handleDelete() }
    await wrapper.setProps({ accountId: 2 })
    await flushPromises()
    const currentPlan = state.plans[0]
    state.startEdit(currentPlan)
    state.confirmDeletePlan(currentPlan)
    Object.assign(state.editForm, { model_id: 'b-draft' })
    old.resolve({ ...oldPlan, enabled: false })
    await pending
    expect(state.plans[0].account_id).toBe(2)
    expect(state.editForm.model_id).toBe('b-draft')
    expect(state.editingPlanId).toBe(currentPlan.id)
    expect(state.deletingPlan.account_id).toBe(2)
    expect(state.showDeleteConfirm).toBe(true)
    expect(showSuccess).not.toHaveBeenCalled()
  })

  it.each(['resolve', 'reject'] as const)('ignores an old plan request that later %ss', async outcome => {
    const old = deferred<ReturnType<typeof result>[]>()
    listResults.mockReturnValueOnce(old.promise).mockResolvedValueOnce([result(22)])
    const wrapper = await openPanel()
    const headers = wrapper.findAll('.cursor-pointer')
    await headers[0].trigger('click')
    await headers[1].trigger('click')
    await flushPromises()
    const current = wrapper.html()
    if (outcome === 'resolve') old.resolve([result(11)])
    else old.reject(new Error('obsolete error'))
    await flushPromises()
    expect(wrapper.html()).toBe(current)
    expect(showError).not.toHaveBeenCalled()
  })

  it('keeps loading the current plan when the previous request completes', async () => {
    const old = deferred<ReturnType<typeof result>[]>()
    const current = deferred<ReturnType<typeof result>[]>()
    listResults.mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise)
    const wrapper = await openPanel()
    await wrapper.findAll('.cursor-pointer')[0].trigger('click')
    await wrapper.findAll('.cursor-pointer')[1].trigger('click')
    old.resolve([result(11)])
    await flushPromises()
    expect(wrapper.text()).toContain('common.loading')
    current.resolve([result(22)])
    await flushPromises()
    expect(wrapper.text()).not.toContain('common.loading')
  })

  it('invalidates a request when the same plan is collapsed and reopened', async () => {
    const old = deferred<ReturnType<typeof result>[]>()
    listResults.mockReturnValueOnce(old.promise).mockResolvedValueOnce([result(22)])
    const wrapper = await openPanel()
    const header = wrapper.findAll('.cursor-pointer')[0]
    await header.trigger('click')
    await header.trigger('click')
    await header.trigger('click')
    await flushPromises()
    const current = wrapper.html()
    old.resolve([result(11)])
    await flushPromises()
    expect(wrapper.html()).toBe(current)
  })
})
