import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import UsageCleanupDialog from '../UsageCleanupDialog.vue'
import Pagination from '@/components/common/Pagination.vue'
import DateRangePicker from '@/components/common/DateRangePicker.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import type { AdminUsageQueryParams } from '@/api/admin/usage'

const { listCleanupTasks, createCleanupTask, cancelCleanupTask, showError, showSuccess } = vi.hoisted(() => ({ listCleanupTasks: vi.fn(), createCleanupTask: vi.fn(), cancelCleanupTask: vi.fn(), showError: vi.fn(), showSuccess: vi.fn() }))
vi.mock('@/components/admin/usage/UsageFilters.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/api/admin/usage', () => ({ adminUsageAPI: { listCleanupTasks, createCleanupTask, cancelCleanupTask } }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError, showSuccess }) }))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string, params?: Record<string, string>) => params ? `${key} ${params.start} ${params.end}` : key }),
}))
enableAutoUnmount(afterEach)
beforeEach(() => { vi.clearAllMocks(); vi.spyOn(console, 'error').mockImplementation(() => {}) })
afterEach(() => { vi.restoreAllMocks() })
const page = (number: number) => ({ items: [{ id: number, status: 'succeeded', deleted_rows: number, filters: {} }], total: 15, page: number, page_size: 5 })
async function openDialog(filters: AdminUsageQueryParams = {}, allowDatePrefill?: boolean, realPicker = false) {
  listCleanupTasks.mockResolvedValueOnce(page(1))
  const wrapper = mount(UsageCleanupDialog, {
    props: { show: false, filters, allowDatePrefill, startDate: '2026-09-01', endDate: '2026-09-02' },
    global: { stubs: { BaseDialog: { template: '<div><slot/><slot name="footer"/></div>' }, UsageFilters: true, DateRangePicker: !realPicker, ConfirmDialog: true, Pagination: true } },
  })
  await wrapper.setProps({ show: true })
  await flushPromises()
  return wrapper
}

describe('cleanup date safety', () => {
  const preciseFilters = { start_time: '2026-09-01T08:35:00Z', end_time: '2026-09-01T09:15:00Z', user_id: 12, model: 'gpt-5', request_type: 'stream' as const }

  it('requires a fresh whole-day range for exact queries and confirms the submitted dates', async () => {
    const wrapper = await openDialog(preciseFilters)
    const picker = wrapper.findComponent(DateRangePicker)
    expect(picker.props()).toMatchObject({ inline: true, showTime: false, startDate: '', endDate: '' })
    expect(wrapper.get('button.btn-danger').attributes('disabled')).toBeDefined()
    expect(createCleanupTask).not.toHaveBeenCalled()
    picker.vm.$emit('update:startDate', '2026-09-03')
    picker.vm.$emit('update:endDate', '2026-09-04')
    picker.vm.$emit('change')
    await flushPromises()
    await wrapper.get('button.btn-danger').trigger('click')
    const confirm = wrapper.findAllComponents(ConfirmDialog)[0]!
    expect(confirm.props('show')).toBe(true)
    expect(confirm.props('message')).toContain('2026-09-03 2026-09-04')
    createCleanupTask.mockResolvedValueOnce({ id: 20 })
    listCleanupTasks.mockResolvedValueOnce(page(1))
    confirm.vm.$emit('confirm')
    await flushPromises()
    expect(createCleanupTask).toHaveBeenCalledOnce()
    expect(createCleanupTask).toHaveBeenCalledWith(expect.objectContaining({ start_date: '2026-09-03', end_date: '2026-09-04', user_id: 12, model: 'gpt-5', request_type: 'stream', stream: true }))
    expect(createCleanupTask.mock.calls[0]![0]).not.toHaveProperty('start_time')
    expect(createCleanupTask.mock.calls[0]![0]).not.toHaveProperty('end_time')
  })

  it.each([
    ['', '2026-09-03'],
    ['2026-02-30', '2026-09-03'],
    ['2026-09-04', '2026-09-03'],
    ['2026-09-03T08:00', '2026-09-04'],
  ])('blocks incomplete or invalid cleanup dates %s / %s', async (start, end) => {
    const wrapper = await openDialog(preciseFilters)
    const picker = wrapper.findComponent(DateRangePicker)
    picker.vm.$emit('update:startDate', start)
    picker.vm.$emit('update:endDate', end)
    picker.vm.$emit('change')
    await flushPromises()
    expect(wrapper.get('button.btn-danger').attributes('disabled')).toBeDefined()
    ;(wrapper.vm as any).$.setupState.openConfirm()
    await flushPromises()
    expect(wrapper.findAllComponents(ConfirmDialog)[0]!.props('show')).toBe(false)
    expect(createCleanupTask).not.toHaveBeenCalled()
  })

  it.each([false, true])('retains whole-day prefill for a legacy date source with converted times=%s', async (converted) => {
    const wrapper = await openDialog(converted ? preciseFilters : {}, converted ? true : undefined)
    expect(wrapper.findComponent(DateRangePicker).props()).toMatchObject({ startDate: '2026-09-01', endDate: '2026-09-02', showTime: false })
    expect(wrapper.get('button.btn-danger').attributes('disabled')).toBeUndefined()
  })

  it.each([false, true])('requires applying the current real-picker draft before submitting, exact source=%s', async (precise) => {
    const wrapper = await openDialog(precise ? preciseFilters : {}, undefined, true)
    const inputs = wrapper.findAll('input[type="date"]')
    expect(inputs).toHaveLength(2)
    await inputs[0]!.setValue('2026-09-03')
    await inputs[1]!.setValue('2026-09-04')
    expect(wrapper.get('button.btn-danger').attributes('disabled')).toBeDefined()
    expect(createCleanupTask).not.toHaveBeenCalled()
    await wrapper.get('.date-picker-apply').trigger('click')
    expect(wrapper.get('button.btn-danger').attributes('disabled')).toBeUndefined()
    await inputs[1]!.setValue('2026-09-05')
    expect(wrapper.get('button.btn-danger').attributes('disabled')).toBeDefined()
    await wrapper.get('.date-picker-apply').trigger('click')
    await wrapper.get('button.btn-danger').trigger('click')
    expect(wrapper.findAllComponents(ConfirmDialog)[0]!.props('message')).toContain('2026-09-03 2026-09-05')
    wrapper.findAllComponents(ConfirmDialog)[0]!.vm.$emit('cancel')
    await wrapper.get('.date-picker-preset').trigger('click')
    expect(wrapper.get('button.btn-danger').attributes('disabled')).toBeDefined()
    expect(createCleanupTask).not.toHaveBeenCalled()
  })

  it('keeps task cancellation available before selecting cleanup dates', async () => {
    const wrapper = await openDialog(preciseFilters)
    const state = (wrapper.vm as any).$.setupState
    state.tasks = [{ ...page(1).items[0], status: 'pending' }]
    await flushPromises()
    expect(wrapper.get('button.btn-danger').attributes('disabled')).toBeDefined()
    await wrapper.get('button.btn-xs').trigger('click')
    cancelCleanupTask.mockResolvedValueOnce({ id: 1, status: 'canceled' })
    listCleanupTasks.mockResolvedValueOnce(page(1))
    wrapper.findAllComponents(ConfirmDialog)[1]!.vm.$emit('confirm')
    await flushPromises()
    expect(cancelCleanupTask).toHaveBeenCalledWith(1)
    expect(createCleanupTask).not.toHaveBeenCalled()
  })

  it('freezes the confirmed deletion dates and filters while awaiting confirmation', async () => {
    const wrapper = await openDialog({ user_id: 1 })
    await wrapper.get('button.btn-danger').trigger('click')
    const picker = wrapper.findComponent(DateRangePicker)
    picker.vm.$emit('update:startDate', '2026-09-10')
    picker.vm.$emit('update:endDate', '2026-09-11')
    ;(wrapper.vm as any).$.setupState.localFilters.user_id = 2
    createCleanupTask.mockResolvedValueOnce({ id: 21 })
    listCleanupTasks.mockResolvedValueOnce(page(1))
    wrapper.findAllComponents(ConfirmDialog)[0]!.vm.$emit('confirm')
    await flushPromises()
    expect(createCleanupTask).toHaveBeenCalledWith(expect.objectContaining({ start_date: '2026-09-01', end_date: '2026-09-02', user_id: 1 }))
  })
})

describe('cleanup task pagination', () => {
  it.each(['success', 'failure'])('ignores an older page request that completes with %s', async (outcome) => {
    const wrapper = await openDialog()
    let resolve!: (value: object) => void
    let reject!: (error: Error) => void
    listCleanupTasks.mockImplementationOnce(() => new Promise((res, rej) => { resolve = res; reject = rej }))
    wrapper.findComponent(Pagination).vm.$emit('update:page', 2)
    await flushPromises()
    listCleanupTasks.mockResolvedValueOnce(page(3))
    wrapper.findComponent(Pagination).vm.$emit('update:page', 3)
    await flushPromises()
    if (outcome === 'success') resolve(page(2))
    else reject(new Error('old failure'))
    await flushPromises()
    expect(wrapper.findComponent(Pagination).props('page')).toBe(3)
    expect(wrapper.text()).toContain('#3')
    expect(showError).not.toHaveBeenCalled()
  })

  it('ignores a pending result after the dialog is closed and reopened', async () => {
    const wrapper = await openDialog()
    let resolve!: (value: object) => void
    listCleanupTasks.mockImplementationOnce(() => new Promise(res => { resolve = res }))
    wrapper.findComponent(Pagination).vm.$emit('update:page', 2)
    await flushPromises()
    await wrapper.setProps({ show: false })
    listCleanupTasks.mockResolvedValueOnce(page(1))
    await wrapper.setProps({ show: true })
    await flushPromises()
    resolve(page(2))
    await flushPromises()
    expect(wrapper.findComponent(Pagination).props('page')).toBe(1)
    expect(wrapper.text()).toContain('#1')
  })
})
