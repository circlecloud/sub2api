import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { DOMWrapper, flushPromises, mount } from '@vue/test-utils'
import { defineComponent, ref } from 'vue'

import UsageView from '../UsageView.vue'
import Pagination from '@/components/common/Pagination.vue'
import Select from '@/components/common/Select.vue'
import DateRangePicker from '@/components/common/DateRangePicker.vue'
import UsageCleanupDialog from '@/components/admin/usage/UsageCleanupDialog.vue'
import UserTokenRanking from '@/components/admin/usage/UserTokenRanking.vue'
import ModelDistributionChart from '@/components/charts/ModelDistributionChart.vue'
import GroupDistributionChart from '@/components/charts/GroupDistributionChart.vue'
import EndpointDistributionChart from '@/components/charts/EndpointDistributionChart.vue'

const {
  list,
  getStats,
  getSnapshotV2,
  getModelStats,
  getUserBreakdown,
  showError,
  getById,
  listErrorLogs,
  routeQuery,
  adminUsageList,
  aoaToSheet,
  sheetAddAoa,
  bookNew,
  bookAppendSheet,
  writeWorkbook,
  saveAsMock,
} = vi.hoisted(() => {
  vi.stubGlobal('localStorage', {
    getItem: vi.fn(() => null),
    setItem: vi.fn(),
    removeItem: vi.fn(),
  })

  return {
    list: vi.fn(),
    getStats: vi.fn(),
    getSnapshotV2: vi.fn(),
    getById: vi.fn(),
    getModelStats: vi.fn(),
    getUserBreakdown: vi.fn(),
    showError: vi.fn(),
    listErrorLogs: vi.fn(),
    routeQuery: {} as Record<string, string>,
    adminUsageList: vi.fn(),
    aoaToSheet: vi.fn(() => ({})),
    sheetAddAoa: vi.fn(),
    bookNew: vi.fn(() => ({})),
    bookAppendSheet: vi.fn(),
    writeWorkbook: vi.fn(() => new Uint8Array([1, 2, 3])),
    saveAsMock: vi.fn(),
  }
})

const messages: Record<string, string> = {
  'admin.dashboard.timeRange': 'Time Range',
  'admin.dashboard.day': 'Day',
  'admin.dashboard.hour': 'Hour',
  'admin.usage.failedToLoadUser': 'Failed to load user',
  'admin.usage.user': 'User',
  'admin.usage.username': 'Username',
  'admin.usage.requestId': 'Request ID',
  'admin.usage.upstreamRequestId': 'Upstream ID',
  'usage.requestedModel': 'Requested model',
  'usage.sentUpstreamModel': 'Sent upstream model',
  'usage.upstreamResponseModel': 'Upstream response model',
  'usage.upstreamModelMismatch': 'Upstream model mismatch',
  'usage.outputImageCount': 'Output Image Count',
  'usage.inputImageCount': 'Input Image Count',
  'usage.inputFileCount': 'Input File Count',
  'usage.firstToken': 'First Latency',
  'usage.sync': 'Sync',
  'usage.imageExecutionPaid': 'Paid',
  'common.yes': 'Yes',
  'common.no': 'No',
}

const formatLocalDate = (date: Date): string => {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

vi.mock('@/api/admin', () => ({
  adminAPI: {
    usage: {
      list,
      getStats,
    },
    dashboard: {
      getSnapshotV2,
      getModelStats,
    },
    users: {
      getById,
    },
  },
}))

vi.mock('@/api/admin/usage', () => ({
  adminUsageAPI: {
    list: adminUsageList,
  },
}))

vi.mock('@/api/admin/ops', () => ({
  listErrorLogs,
}))

vi.mock('@/api/admin/dashboard', () => ({ getUserBreakdown }))

vi.mock('xlsx', () => ({
  utils: {
    aoa_to_sheet: aoaToSheet,
    sheet_add_aoa: sheetAddAoa,
    book_new: bookNew,
    book_append_sheet: bookAppendSheet,
  },
  write: writeWorkbook,
}))

vi.mock('file-saver', () => ({
  saveAs: saveAsMock,
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showWarning: vi.fn(),
    showSuccess: vi.fn(),
    showInfo: vi.fn(),
  }),
}))

vi.mock('@/utils/format', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/utils/format')>(),
  formatReasoningEffort: (value: string | null | undefined) => value ?? '-',
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => messages[key] ?? key,
    }),
  }
})

vi.mock('vue-router', () => ({
  useRoute: () => ({
    query: routeQuery
  })
}))

const AppLayoutStub = { template: '<div><slot /></div>' }
const UsageFiltersStub = defineComponent({
  setup(_, { expose }) {
    const userKeyword = ref('')
    let userSearchRevision = 0
    const setUserKeyword = (email: string) => {
      userSearchRevision += 1
      userKeyword.value = email
    }
    expose({
      getUserSearchRevision: () => userSearchRevision,
      setUserKeyword,
      simulateUserInput: setUserKeyword,
    })
    return { userKeyword }
  },
  template: '<div><span data-test="user-filter-label">{{ userKeyword }}</span><slot name="after-reset" /></div>',
})
const UsageTableStub = {
  props: ['columns'],
  emits: ['userClick'],
  template: '<div data-test="usage-table"><button class="user-click" @click="$emit(\'userClick\', 2)">user</button></div>',
}
const UserTokenRankingStub = {
  emits: ['select-user'],
  template: '<div data-test="ranking"><button class="pick-user" @click="$emit(\'select-user\', 5, \'rank@test.com\')">pick</button></div>',
}
const ModelDistributionChartStub = {
  props: ['metric'],
  emits: ['update:metric'],
  template: `
    <div data-test="model-chart">
      <span class="metric">{{ metric }}</span>
      <button class="switch-metric" @click="$emit('update:metric', 'actual_cost')">switch</button>
    </div>
  `,
}
const GroupDistributionChartStub = {
  props: { metric: String, compactZeroGroupCost: Boolean, source: String, showSourceToggle: Boolean, loading: Boolean, groupStats: Array, filters: Object },
  emits: ['update:metric', 'update:source'],
  template: `
    <div data-test="group-chart">
      <span class="metric">{{ metric }}</span>
      <button class="switch-metric" @click="$emit('update:metric', 'actual_cost')">switch</button>
    </div>
  `,
}
const TokenUsageTrendStub = {
  props: ['metric'],
  emits: ['update:metric'],
  template: `
    <div data-test="trend-chart">
      <span class="metric">{{ metric }}</span>
      <button class="switch-metric" @click="$emit('update:metric', 'requests')">switch</button>
    </div>
  `,
}
const PaginationStub = {
  props: ['page', 'total', 'pageSize', 'pageSizeOptions', 'pageSizeStorageKey'],
  template: '<div data-test="usage-pagination" :data-options="(pageSizeOptions || []).join(\',\')"></div>',
}

const usageViewStubs = {
  AppLayout: AppLayoutStub,
  UsageStatsCards: true,
  UsageFilters: UsageFiltersStub,
  UsageTable: true,
  UsageExportProgress: true,
  UsageCleanupDialog: true,
  UserBalanceHistoryModal: true,
  Pagination: PaginationStub,
  Select: true,
  DateRangePicker: true,
  Icon: true,
  TokenUsageTrend: TokenUsageTrendStub,
  ModelDistributionChart: ModelDistributionChartStub,
  GroupDistributionChart: GroupDistributionChartStub,
}

const mountUsageView = (interactivePagination = false) => mount(UsageView, {
  global: {
    stubs: { ...usageViewStubs, Pagination: interactivePagination ? false : PaginationStub },
  },
})

const mountRouteFilteredUsageView = (realPicker = false) => mount(UsageView, {
  attachTo: realPicker ? document.body : undefined,
  global: { stubs: {
    Teleport: realPicker,
    AppLayout: AppLayoutStub, UsageStatsCards: true, UsageFilters: UsageFiltersStub,
    UsageTable: true, UsageExportProgress: true, UsageCleanupDialog: true,
    UserBalanceHistoryModal: true, Pagination: true, Select: true,
    DateRangePicker: !realPicker, Icon: true, TokenUsageTrend: true,
    ModelDistributionChart: true, GroupDistributionChart: true,
    EndpointDistributionChart: true, UserTokenRanking: true,
  } },
})

describe('admin UsageView exact time range', () => {
  let wrapper: ReturnType<typeof mountUsageView> | undefined
  const start = '2026-09-01T08:35'
  const end = '2026-09-01T09:15'
  const expectedRange = {
    start_time: new Date(start).toISOString(),
    end_time: new Date(end).toISOString(),
    start_date: '2026-09-01',
    end_date: '2026-09-01',
  }
  const state = () => (wrapper!.vm as any).$.setupState
  const selectRange = async (startDate = start, endDate = end, preset: string | null = null) => {
    wrapper!.findComponent(DateRangePicker).vm.$emit('change', { startDate, endDate, preset })
    await flushPromises()
  }

  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-09-03T13:27:59.999Z'))
    Object.keys(routeQuery).forEach(key => delete routeQuery[key])
    list.mockReset().mockResolvedValue({ items: [], total: 250 })
    getStats.mockReset().mockResolvedValue({ total_requests: 0 })
    getModelStats.mockReset().mockResolvedValue({ models: [] })
    getSnapshotV2.mockReset().mockResolvedValue({ trend: [], groups: [] })
    getUserBreakdown.mockReset().mockResolvedValue({ users: [] })
    listErrorLogs.mockReset().mockResolvedValue({ items: [], total: 0 })
    adminUsageList.mockReset()
    showError.mockReset()
    saveAsMock.mockClear()
  })
  afterEach(() => {
    wrapper?.unmount()
    wrapper = undefined
    Object.keys(routeQuery).forEach(key => delete routeQuery[key])
    vi.useRealTimers()
  })

  it('uses minute-aligned rolling 24 hours by default and restores it on reset', async () => {
    wrapper = mountRouteFilteredUsageView()
    vi.advanceTimersByTime(120)
    await flushPromises()
    const defaults = { start_time: '2026-09-02T13:27:00.000Z', end_time: '2026-09-03T13:27:00.000Z' }
    expect(wrapper.findComponent(DateRangePicker).props('showTime')).toBe(true)
    expect(list.mock.calls[0]![0]).toMatchObject(defaults)
    expect(getStats).toHaveBeenCalledWith(expect.objectContaining(defaults))
    expect(getModelStats).toHaveBeenCalledWith(expect.objectContaining(defaults))
    expect(getSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({ ...defaults, granularity: 'hour' }))
    await selectRange()
    state().filters.user_id = 12
    vi.setSystemTime(new Date('2026-09-03T13:40:45Z'))
    state().resetFilters()
    await flushPromises()
    expect(list.mock.calls.at(-1)![0]).toMatchObject({ start_time: '2026-09-02T13:40:00.000Z', end_time: '2026-09-03T13:40:00.000Z' })
    expect(list.mock.calls.at(-1)![0].user_id).toBeUndefined()
    expect(state().granularity).toBe('hour')
  })

  it('keeps one range through filters, pagination, ordering, statistics, source switches and granularity changes', async () => {
    wrapper = mountRouteFilteredUsageView()
    vi.advanceTimersByTime(120)
    await flushPromises()
    await selectRange()
    state().filters.model = 'gpt-5'
    state().filters.account_id = 7
    state().applyFilters()
    state().handlePageChange(3)
    state().handlePageSizeChange(50)
    state().handleSort('model', 'asc')
    state().granularity = 'day'
    await state().loadChartData()
    state().modelDistributionSource = 'mapping'
    state().groupDistributionSource = 'billing'
    await flushPromises()
    for (const request of [list.mock.calls.at(-1)![0], getStats.mock.calls.at(-1)![0], getModelStats.mock.calls.at(-1)![0], getSnapshotV2.mock.calls.at(-1)![0]]) {
      expect(request).toMatchObject({ ...expectedRange, model: 'gpt-5', account_id: 7 })
      expect(request.start_date).not.toContain('T')
      expect(request.end_date).not.toContain('T')
    }
    expect(state().buildUsageListParams(4, 100, true)).toMatchObject({ ...expectedRange, page: 4, exact_total: true })
    expect(getSnapshotV2.mock.calls.at(-1)![0].granularity).toBe('day')
    expect(getModelStats.mock.calls.at(-1)![0].model_source).toBe('mapping')
  })

  it('uses calendar preset boundaries unchanged and derives the range granularity', async () => {
    wrapper = mountRouteFilteredUsageView()
    await selectRange('2026-09-01T00:00', '2026-09-08T00:00', 'last7days')
    expect(list.mock.calls.at(-1)![0]).toMatchObject({ start_time: new Date('2026-09-01T00:00').toISOString(), end_time: new Date('2026-09-08T00:00').toISOString(), end_date: '2026-09-07' })
    expect(state().granularity).toBe('day')
    expect(wrapper.findComponent(UsageCleanupDialog).props('allowDatePrefill')).toBe(false)
  })

  it('restores legacy inclusive date links as an equivalent half-open local range', async () => {
    Object.assign(routeQuery, { start_date: '2026-09-01', end_date: '2026-09-02', user_id: '12' })
    wrapper = mountRouteFilteredUsageView()
    await flushPromises()
    expect(list.mock.calls[0]![0]).toMatchObject({ start_time: new Date('2026-09-01T00:00').toISOString(), end_time: new Date('2026-09-03T00:00').toISOString(), start_date: '2026-09-01', end_date: '2026-09-02', user_id: 12 })
    expect(wrapper.findComponent(DateRangePicker).props()).toMatchObject({ startDate: '2026-09-01T00:00', endDate: '2026-09-03T00:00' })
    expect(wrapper.findComponent(UsageCleanupDialog).props('allowDatePrefill')).toBe(true)
  })

  it('restores minute-aligned RFC3339 URL times ahead of legacy dates', async () => {
    Object.assign(routeQuery, { start_time: '2026-09-01T08:35:00+08:00', end_time: '2026-09-01T09:15:00.000+08:00', start_date: '2020-01-01', end_date: '2020-01-02' })
    wrapper = mountRouteFilteredUsageView()
    await flushPromises()
    expect(list.mock.calls[0]![0]).toMatchObject({ start_time: '2026-09-01T00:35:00.000Z', end_time: '2026-09-01T01:15:00.000Z' })
    expect(wrapper.findComponent(UsageCleanupDialog).props('allowDatePrefill')).toBe(false)
  })

  it.each(['start_time', 'end_time'])('rejects non-minute URL boundary %s explicitly without falling back', async (boundary) => {
    Object.assign(routeQuery, { start_time: '2026-09-01T08:35:00Z', end_time: '2026-09-01T09:15:00Z', start_date: '2026-09-01', end_date: '2026-09-02', [boundary]: boundary === 'start_time' ? '2026-09-01T08:35:12Z' : '2026-09-01T09:15:14Z' })
    wrapper = mountRouteFilteredUsageView()
    vi.advanceTimersByTime(120)
    await flushPromises()
    expect(list).not.toHaveBeenCalled()
    expect(getStats).not.toHaveBeenCalled()
    expect(getSnapshotV2).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.usage.minutePrecisionRequired')
  })

  it.runIf(Intl.DateTimeFormat().resolvedOptions().timeZone === 'America/New_York').each([
    { startTime: '2026-11-01T01:30:00-05:00', endTime: '2026-11-01T02:30:00-05:00', index: 1, edited: '2026-11-01T02:45', expectedStart: '2026-11-01T06:30:00.000Z', expectedEnd: '2026-11-01T07:45:00.000Z' },
    { startTime: '2026-11-01T00:30:00-04:00', endTime: '2026-11-01T01:30:00-05:00', index: 0, edited: '2026-11-01T00:45', expectedStart: '2026-11-01T04:45:00.000Z', expectedEnd: '2026-11-01T06:30:00.000Z' },
  ])('preserves the unchanged DST instant through real-picker v-model emissions when editing endpoint $index', async ({ startTime, endTime, index, edited, expectedStart, expectedEnd }) => {
    vi.setSystemTime(new Date('2026-11-02T12:00:00Z'))
    Object.assign(routeQuery, { start_time: startTime, end_time: endTime })
    wrapper = mountRouteFilteredUsageView(true)
    await flushPromises()
    expect(state().exactRangeDescription).toBe('admin.usage.exactTimeRange')
    await wrapper.get('.date-picker-trigger').trigger('click')
    const inputs = document.querySelectorAll<HTMLInputElement>('input[type="datetime-local"]')
    expect(inputs).toHaveLength(2)
    await new DOMWrapper(inputs[index]!).setValue(edited)
    const pickerState = (wrapper.findComponent(DateRangePicker).vm as any).$.setupState
    expect(index === 0 ? pickerState.localStartDate : pickerState.localEndDate).toBe(edited)
    const apply = new DOMWrapper(document.querySelector<HTMLButtonElement>('.date-picker-apply')!)
    expect(apply.attributes('disabled')).toBeUndefined()
    await apply.trigger('click')
    await flushPromises()
    expect(list.mock.calls.at(-1)![0]).toMatchObject({ start_time: expectedStart, end_time: expectedEnd })
  })

  it.runIf(Intl.DateTimeFormat().resolvedOptions().timeZone === 'America/New_York')('rejects a one-end edit that would reverse known DST instants and restores the applied controls', async () => {
    Object.assign(routeQuery, { start_time: '2026-11-01T01:30:00-05:00', end_time: '2026-11-01T02:30:00-05:00' })
    wrapper = mountRouteFilteredUsageView(true)
    await flushPromises()
    const calls = list.mock.calls.length
    await wrapper.get('.date-picker-trigger').trigger('click')
    await wrapper.findAll('input[type="datetime-local"]')[1]!.setValue('2026-11-01T01:45')
    await wrapper.get('.date-picker-apply').trigger('click')
    await flushPromises()
    expect(list).toHaveBeenCalledTimes(calls)
    expect(showError).toHaveBeenCalledWith('admin.usage.invalidTimeRange')
    expect(wrapper.findComponent(DateRangePicker).props()).toMatchObject({ startDate: '2026-11-01T01:30', endDate: '2026-11-01T02:30' })
  })

  it.runIf(Intl.DateTimeFormat().resolvedOptions().timeZone === 'America/New_York')('keeps real 24 hours when applying defaults and the rolling preset during the repeated DST hour', async () => {
    vi.setSystemTime(new Date('2026-11-01T01:30:45-05:00'))
    wrapper = mountRouteFilteredUsageView(true)
    await flushPromises()
    const expected = { start_time: '2026-10-31T06:30:00.000Z', end_time: '2026-11-01T06:30:00.000Z' }
    expect(list.mock.calls[0]![0]).toMatchObject(expected)
    await wrapper.get('.date-picker-trigger').trigger('click')
    await new DOMWrapper(document.querySelector<HTMLButtonElement>('.date-picker-apply')!).trigger('click')
    await flushPromises()
    expect(list.mock.calls.at(-1)![0]).toMatchObject(expected)
    await wrapper.get('.date-picker-trigger').trigger('click')
    const preset = Array.from(document.querySelectorAll<HTMLButtonElement>('.date-picker-preset')).find(button => button.textContent?.trim() === 'dates.last24Hours')!
    await new DOMWrapper(preset).trigger('click')
    await new DOMWrapper(document.querySelector<HTMLButtonElement>('.date-picker-apply')!).trigger('click')
    await flushPromises()
    expect(list.mock.calls.at(-1)![0]).toMatchObject(expected)
  })

  it.runIf(Intl.DateTimeFormat().resolvedOptions().timeZone === 'America/New_York')('preserves a known 25-hour URL on unchanged Apply but uses 24 hours after explicitly selecting the preset', async () => {
    vi.setSystemTime(new Date('2026-11-02T01:30:45-05:00'))
    Object.assign(routeQuery, { start_time: '2026-11-01T01:30:00-04:00', end_time: '2026-11-02T01:30:00-05:00' })
    wrapper = mountRouteFilteredUsageView(true)
    await flushPromises()
    const original = { start_time: '2026-11-01T05:30:00.000Z', end_time: '2026-11-02T06:30:00.000Z' }
    expect(list.mock.calls[0]![0]).toMatchObject(original)
    await wrapper.get('.date-picker-trigger').trigger('click')
    await wrapper.get('.date-picker-apply').trigger('click')
    await flushPromises()
    expect(list.mock.calls.at(-1)![0]).toMatchObject(original)
    await wrapper.get('.date-picker-trigger').trigger('click')
    const preset = wrapper.findAll('.date-picker-preset').find(button => button.text() === 'dates.last24Hours')!
    await preset.trigger('click')
    await wrapper.get('.date-picker-apply').trigger('click')
    await flushPromises()
    expect(list.mock.calls.at(-1)![0]).toMatchObject({ start_time: '2026-11-01T06:30:00.000Z', end_time: '2026-11-02T06:30:00.000Z' })
  })

  it.runIf(Intl.DateTimeFormat().resolvedOptions().timeZone === 'America/New_York').each([
    ['2026-11-01T01:50:00-04:00', '2026-11-01T01:10:00-05:00'],
    ['2026-11-01T01:30:00-04:00', '2026-11-01T01:30:00-05:00'],
  ])('rejects DST URL ranges that cannot be represented in the minute controls: %s / %s', async (start_time, end_time) => {
    Object.assign(routeQuery, { start_time, end_time })
    wrapper = mountRouteFilteredUsageView()
    await flushPromises()
    expect(list).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.usage.unrepresentableTimeRange')
  })

  it('reports incomplete exact URL ranges without falling back to a different query', async () => {
    Object.assign(routeQuery, { start_time: '2026-09-01T08:35:00Z', start_date: '2026-09-01', end_date: '2026-09-02' })
    wrapper = mountRouteFilteredUsageView()
    vi.advanceTimersByTime(120)
    await flushPromises()
    expect(list).not.toHaveBeenCalled()
    expect(getStats).not.toHaveBeenCalled()
    expect(getSnapshotV2).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.usage.invalidTimeRange')
    state().resetFilters()
    await flushPromises()
    expect(list).toHaveBeenCalledOnce()
  })

  it('passes exact ranges to real model/group/endpoint drill-down and ranking, including all source modes', async () => {
    wrapper = mount(UsageView, { global: { stubs: { ...usageViewStubs, ModelDistributionChart: false, GroupDistributionChart: false, EndpointDistributionChart: false, UserTokenRanking: false, Doughnut: true } } })
    await selectRange()
    let model = wrapper.findComponent(ModelDistributionChart)
    const group = wrapper.findComponent(GroupDistributionChart)
    let endpoint = wrapper.findComponent(EndpointDistributionChart)
    for (const source of ['requested', 'upstream', 'mapping']) {
      model.vm.$emit('update:source', source)
      await flushPromises()
      model = wrapper.findComponent(ModelDistributionChart)
      await (model.vm as any).$.setupState.toggleBreakdown('model', `gpt-${source}`)
      expect(getUserBreakdown).toHaveBeenLastCalledWith(expect.objectContaining({ ...expectedRange, model_source: source }))
    }
    for (const source of ['request', 'billing']) {
      group.vm.$emit('update:source', source)
      await flushPromises()
      await (group.vm as any).$.setupState.toggleBreakdown('group', source === 'request' ? 1 : 2)
      expect(getUserBreakdown).toHaveBeenLastCalledWith(expect.objectContaining({ ...expectedRange, group_source: source }))
    }
    for (const source of ['inbound', 'upstream', 'path']) {
      endpoint.vm.$emit('update:source', source)
      await flushPromises()
      endpoint = wrapper.findComponent(EndpointDistributionChart)
      await (endpoint.vm as any).$.setupState.toggleBreakdown(`/v1/${source}`)
      expect(getUserBreakdown).toHaveBeenLastCalledWith(expect.objectContaining({ ...expectedRange, endpoint_type: source }))
    }
    state().switchTab('ranking')
    await flushPromises()
    expect(wrapper.findComponent(UserTokenRanking).exists()).toBe(true)
    expect(getUserBreakdown).toHaveBeenLastCalledWith(expect.objectContaining({ ...expectedRange, sort_by: 'total_tokens' }))
    state().switchTab('errors')
    await flushPromises()
    expect(listErrorLogs).toHaveBeenLastCalledWith(expect.objectContaining({ start_time: expectedRange.start_time, end_time: expectedRange.end_time }))
    state().onErrPage(2)
    state().onErrSort('status_code', 'asc')
    await flushPromises()
    expect(listErrorLogs).toHaveBeenLastCalledWith(expect.objectContaining({ start_time: expectedRange.start_time, end_time: expectedRange.end_time, sort_by: 'status_code' }))
    await selectRange('2026-09-02T08:35', '2026-09-02T09:15')
    for (const chart of [ModelDistributionChart, GroupDistributionChart, EndpointDistributionChart]) {
      expect((wrapper.findComponent(chart).vm as any).$.setupState.expandedKey).toBeNull()
    }
  })

  it('ignores an old errors response after switching tabs and changing the range', async () => {
    wrapper = mountRouteFilteredUsageView()
    await selectRange()
    let resolveOld!: (value: object) => void
    listErrorLogs.mockImplementationOnce(() => new Promise(resolve => { resolveOld = resolve }))
    state().switchTab('errors')
    await flushPromises()
    state().switchTab('usage')
    await selectRange('2026-09-02T08:35', '2026-09-02T09:15')
    resolveOld({ items: [{ id: 999 }], total: 1 })
    await flushPromises()
    expect(state().errRows).toEqual([])
    expect(state().errTotal).toBe(0)
    state().switchTab('errors')
    await flushPromises()
    expect(listErrorLogs).toHaveBeenLastCalledWith(expect.objectContaining({ start_time: new Date('2026-09-02T08:35').toISOString(), end_time: new Date('2026-09-02T09:15').toISOString() }))
  })

  it('reports the errors tab 30-day limit without clipping the selected range', async () => {
    wrapper = mountRouteFilteredUsageView()
    await selectRange('2026-08-01T08:00', '2026-09-01T08:01')
    state().switchTab('errors')
    await flushPromises()
    expect(listErrorLogs).not.toHaveBeenCalled()
    expect(showError).toHaveBeenLastCalledWith('admin.usage.errorRangeLimit')
    expect(state().rangeQuery.end_time).toBe(new Date('2026-09-01T08:01').toISOString())
  })

  it('freezes the full filter, range and ordering snapshot for all export pages', async () => {
    wrapper = mountRouteFilteredUsageView()
    await selectRange()
    state().filters.model = 'gpt-original'
    state().filters.account_id = 4
    let resolveFirst!: (value: object) => void
    adminUsageList.mockImplementationOnce(() => new Promise(resolve => { resolveFirst = resolve }))
    adminUsageList.mockResolvedValueOnce({ items: [], total: 101 })
    const pending = state().exportToExcel()
    await flushPromises()
    expect(adminUsageList).toHaveBeenCalledOnce()
    await selectRange('2026-09-02T10:00', '2026-09-02T11:00')
    state().filters.model = 'gpt-changed'
    state().filters.account_id = 5
    state().sortState.sort_by = 'model'
    resolveFirst({ items: Array.from({ length: 100 }, () => ({ created_at: '', model: '', total_cost: 0, actual_cost: 0 })), total: 101 })
    await pending
    expect(adminUsageList).toHaveBeenCalledTimes(2)
    for (const [query] of adminUsageList.mock.calls) expect(query).toMatchObject({ ...expectedRange, model: 'gpt-original', account_id: 4, sort_by: 'created_at', sort_order: 'desc', exact_total: true })
    expect(adminUsageList.mock.calls[1]![0].page).toBe(2)
    expect(saveAsMock.mock.calls.at(-1)![1]).toContain(expectedRange.start_time.replace(/:/g, '-'))
  })
})

describe('admin UsageView route filters', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    Object.keys(routeQuery).forEach((key) => delete routeQuery[key])
    list.mockReset().mockResolvedValue({ items: [], total: 0, pages: 0 })
    getStats.mockReset().mockResolvedValue({
      total_requests: 0,
      total_input_tokens: 0,
      total_output_tokens: 0,
      total_cache_tokens: 0,
      total_tokens: 0,
      total_cost: 0,
      total_actual_cost: 0,
      average_duration_ms: 0,
    })
    getSnapshotV2.mockReset().mockResolvedValue({ trend: [], models: [], groups: [] })
    getModelStats.mockReset().mockResolvedValue({ models: [] })
    getById.mockReset()
  })

  afterEach(() => {
    Object.keys(routeQuery).forEach((key) => delete routeQuery[key])
    vi.useRealTimers()
  })

  it('keeps source and consumption filters aligned across list, stats, charts and export', async () => {
    const wrapper = mountRouteFilteredUsageView()
    await flushPromises()
    const state = (wrapper.vm as any).$?.setupState
    state.filters.group_id = 20
    state.filters.billing_type = 1
    state.filters.subscription_group_id = 10
    state.pagination.page = 4
    state.applyFilters()
    await flushPromises()
    const source = { group_id: 20, billing_type: 1, subscription_group_id: 10 }
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ ...source, page: 1 }), expect.anything())
    expect(getStats).toHaveBeenLastCalledWith(expect.objectContaining(source))
    expect(getModelStats).toHaveBeenLastCalledWith(expect.objectContaining(source))
    expect(getSnapshotV2).toHaveBeenLastCalledWith(expect.objectContaining(source))
    expect(state.breakdownFilters).toMatchObject(source)
    expect(state.buildUsageListParams(1, 100, true)).toMatchObject(source)
    adminUsageList.mockResolvedValueOnce({ items: [], total: 0, pages: 0 })
    await state.exportToExcel()
    expect(adminUsageList).toHaveBeenLastCalledWith(expect.objectContaining(source), expect.anything())
    const columns = state.allColumns.map((column: { key: string }) => column.key)
    expect(columns[columns.indexOf('billing_mode') + 1]).toBe('billing_source')
    state.openCleanupDialog()
    expect(state.cleanupDialogVisible).toBe(false)
    state.resetFilters()
    await flushPromises()
    expect(list.mock.calls.at(-1)?.[0].subscription_group_id).toBeUndefined()
    wrapper.unmount()
  })

  it('shows the routed user while applying user_id to usage requests', async () => {
    routeQuery.user_id = '42'
    getById.mockResolvedValue({ id: 42, email: 'route-user@test.com' })

    const wrapper = mountRouteFilteredUsageView()
    await flushPromises()

    expect(getById).toHaveBeenCalledWith(42, true)
    expect(list).toHaveBeenCalledWith(expect.objectContaining({ user_id: 42 }), expect.anything())
    expect(wrapper.find('[data-test="user-filter-label"]').text()).toBe('route-user@test.com')
  })

  it('does not apply a stale routed user label after user_id changes', async () => {
    routeQuery.user_id = '42'
    let resolveLookup!: (user: { id: number; email: string }) => void
    getById.mockReturnValue(new Promise((resolve) => { resolveLookup = resolve }))

    const wrapper = mountRouteFilteredUsageView()
    await wrapper.vm.$nextTick()
    ;(wrapper.vm as any).filters.user_id = 84
    ;(wrapper.findComponent(UsageFiltersStub).vm as any).setUserKeyword('current-user@test.com')

    resolveLookup({ id: 42, email: 'stale-user@test.com' })
    await flushPromises()

    expect(wrapper.find('[data-test="user-filter-label"]').text()).toBe('current-user@test.com')
  })

  it('does not overwrite newer user input when the routed user lookup succeeds', async () => {
    routeQuery.user_id = '42'
    let resolveLookup!: (user: { id: number; email: string }) => void
    getById.mockReturnValue(new Promise((resolve) => { resolveLookup = resolve }))

    const wrapper = mountRouteFilteredUsageView()
    await wrapper.vm.$nextTick()
    ;(wrapper.findComponent(UsageFiltersStub).vm as any).simulateUserInput('new-search@test.com')

    resolveLookup({ id: 42, email: 'route-user@test.com' })
    await flushPromises()

    expect((wrapper.vm as any).filters.user_id).toBe(42)
    expect(wrapper.find('[data-test="user-filter-label"]').text()).toBe('new-search@test.com')
  })

  it('does not overwrite newer user input when the routed user lookup fails', async () => {
    routeQuery.user_id = '42'
    let rejectLookup!: (error: Error) => void
    getById.mockReturnValue(new Promise((_, reject) => { rejectLookup = reject }))

    const wrapper = mountRouteFilteredUsageView()
    await wrapper.vm.$nextTick()
    ;(wrapper.findComponent(UsageFiltersStub).vm as any).simulateUserInput('new-search@test.com')

    rejectLookup(new Error('lookup failed'))
    await flushPromises()

    expect((wrapper.vm as any).filters.user_id).toBe(42)
    expect(wrapper.find('[data-test="user-filter-label"]').text()).toBe('new-search@test.com')
  })

  it('shows the routed user ID when its label lookup fails', async () => {
    routeQuery.user_id = '42'
    getById.mockRejectedValue(new Error('lookup failed'))

    const wrapper = mountRouteFilteredUsageView()
    await flushPromises()

    expect(list).toHaveBeenCalledWith(expect.objectContaining({ user_id: 42 }), expect.anything())
    expect(wrapper.find('[data-test="user-filter-label"]').text()).toBe('42')
  })
})

describe('admin UsageView native compaction filter', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    list.mockReset().mockResolvedValue({ items: [], total: 0, pages: 0 })
    getStats.mockReset().mockResolvedValue({
      total_requests: 0,
      total_input_tokens: 0,
      total_output_tokens: 0,
      total_cache_tokens: 0,
      total_tokens: 0,
      total_cost: 0,
      total_actual_cost: 0,
      average_duration_ms: 0,
    })
    getSnapshotV2.mockReset().mockResolvedValue({ trend: [], models: [], groups: [] })
    getModelStats.mockReset().mockResolvedValue({ models: [] })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('propagates the filter to list/stats/model/snapshot requests and clears it on reset', async () => {
    const wrapper = mountRouteFilteredUsageView()
    vi.advanceTimersByTime(120)
    await flushPromises()

    list.mockClear()
    getStats.mockClear()
    getModelStats.mockClear()
    getSnapshotV2.mockClear()

    ;(wrapper.vm as any).filters.native_compaction_v2 = true
    ;(wrapper.vm as any).applyFilters()
    await flushPromises()

    expect((wrapper.vm as any).breakdownFilters.native_compaction_v2).toBe(true)
    expect(list).toHaveBeenCalledWith(
      expect.objectContaining({ native_compaction_v2: true }),
      expect.anything()
    )
    expect(getStats).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: true }))
    expect(getModelStats).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: true }))
    expect(getSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: true }))

    list.mockClear()
    getStats.mockClear()
    getModelStats.mockClear()
    getSnapshotV2.mockClear()

    ;(wrapper.vm as any).resetFilters()
    await flushPromises()

    expect((wrapper.vm as any).filters.native_compaction_v2).toBeNull()
    expect((wrapper.vm as any).breakdownFilters).not.toHaveProperty('native_compaction_v2')
    expect(list).toHaveBeenCalledWith(
      expect.objectContaining({ native_compaction_v2: null }),
      expect.anything()
    )
    expect(getStats).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: null }))
    expect(getModelStats).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: null }))
    expect(getSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: null }))
  })
})

describe('admin UsageView distribution metric toggles', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    list.mockReset()
    getStats.mockReset()
    getSnapshotV2.mockReset()
    getModelStats.mockReset()
    getById.mockReset()
    adminUsageList.mockReset()
    aoaToSheet.mockReset()
    sheetAddAoa.mockReset()
    bookNew.mockReset()
    bookAppendSheet.mockReset()
    writeWorkbook.mockReset()
    saveAsMock.mockReset()
    vi.mocked(localStorage.getItem).mockReset()
    vi.mocked(localStorage.getItem).mockReturnValue(null)
    vi.mocked(localStorage.setItem).mockReset()
    vi.mocked(localStorage.removeItem).mockReset()

    list.mockResolvedValue({
      items: [],
      total: 0,
      pages: 0,
    })
    getStats.mockResolvedValue({
      total_requests: 0,
      total_input_tokens: 0,
      total_output_tokens: 0,
      total_cache_tokens: 0,
      total_tokens: 0,
      total_cost: 0,
      total_actual_cost: 0,
      average_duration_ms: 0,
    })
    getSnapshotV2.mockResolvedValue({
      trend: [],
      models: [],
      groups: [],
    })
    getModelStats.mockResolvedValue({
      models: [],
    })
    adminUsageList.mockResolvedValue({
      items: [],
      total: 0,
      pages: 0,
    })
    aoaToSheet.mockImplementation((rows: unknown[][]) => ({ rows: [...rows] }))
    sheetAddAoa.mockImplementation((ws: { rows: unknown[][] }, rows: unknown[][]) => {
      ws.rows.push(...rows)
      return ws
    })
    bookNew.mockImplementation(() => ({ sheets: [] }))
    bookAppendSheet.mockImplementation((wb: { sheets: unknown[] }, ws: unknown, name: string) => {
      wb.sheets.push({ ws, name })
    })
    writeWorkbook.mockReturnValue(new ArrayBuffer(8))
  })

  afterEach(() => {
    vi.useRealTimers()
    delete window.__APP_CONFIG__
  })

  it('keeps previous model stats visible during refresh until new data arrives', async () => {
    // 首次加载返回 A
    getModelStats.mockResolvedValueOnce({ models: [{ model: 'A', total_tokens: 10 }] })

    const wrapper = mount(UsageView, {
      global: { stubs: {
        AppLayout: AppLayoutStub, UsageStatsCards: true, UsageFilters: UsageFiltersStub,
        UsageTable: true, UsageExportProgress: true, UsageCleanupDialog: true,
        UserBalanceHistoryModal: true, AuditLogModal: true, Pagination: true, Select: true,
        DateRangePicker: true, Icon: true, TokenUsageTrend: true,
        ModelDistributionChart: ModelDistributionChartStub, GroupDistributionChart: GroupDistributionChartStub,
        EndpointDistributionChart: true, UserTokenRanking: true,
      } },
    })
    vi.advanceTimersByTime(120)
    await flushPromises()
    expect((wrapper.vm as any).requestedModelStats).toEqual([{ model: 'A', total_tokens: 10 }])
    expect(wrapper.findComponent(GroupDistributionChartStub).props('compactZeroGroupCost')).toBe(true)

    // 刷新:让第二次 getModelStats 处于 pending,断言旧数据 A 仍在(不被清空成 [])
    let resolveSecond: (v: any) => void = () => {}
    getModelStats.mockReturnValueOnce(new Promise((res) => { resolveSecond = res }))
    ;(wrapper.vm as any).refreshData()
    await flushPromises()
    expect((wrapper.vm as any).requestedModelStats).toEqual([{ model: 'A', total_tokens: 10 }])

    // 新数据到达后替换为 B
    resolveSecond({ models: [{ model: 'B', total_tokens: 20 }] })
    await flushPromises()
    expect((wrapper.vm as any).requestedModelStats).toEqual([{ model: 'B', total_tokens: 20 }])
  })

  it('keeps model and group metric toggles independent without refetching chart data', async () => {
    const wrapper = mountUsageView()

    vi.advanceTimersByTime(120)
    await flushPromises()

    expect(getSnapshotV2).toHaveBeenCalledTimes(1)
    const now = new Date()
    const yesterday = new Date(now.getTime() - 24 * 60 * 60 * 1000)
    expect(getSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({
      start_date: formatLocalDate(yesterday),
      end_date: formatLocalDate(now),
      granularity: 'hour',
      admin_display_cost: true,
      group_source: 'request',
      include_trend: true,
      include_group_stats: true,
    }))
    expect(getModelStats).toHaveBeenCalledWith(expect.objectContaining({ admin_display_cost: true }))

    const modelChart = wrapper.find('[data-test="model-chart"]')
    const groupChart = wrapper.find('[data-test="group-chart"]')

    expect(modelChart.find('.metric').text()).toBe('tokens')
    expect(groupChart.find('.metric').text()).toBe('tokens')

    await modelChart.find('.switch-metric').trigger('click')
    await flushPromises()

    expect(modelChart.find('.metric').text()).toBe('actual_cost')
    expect(groupChart.find('.metric').text()).toBe('tokens')
    expect(getSnapshotV2).toHaveBeenCalledTimes(1)

    await groupChart.find('.switch-metric').trigger('click')
    await flushPromises()

    expect(modelChart.find('.metric').text()).toBe('actual_cost')
    expect(groupChart.find('.metric').text()).toBe('actual_cost')
    expect(getSnapshotV2).toHaveBeenCalledTimes(1)
  })

  it('切换分组来源只重新加载分组并保持页面和模型来源筛选', async () => {
    const wrapper = mountUsageView()
    vi.advanceTimersByTime(120)
    await flushPromises()
    const state = (wrapper.vm as any).$.setupState
    state.filters = { ...state.filters, user_id: 2, api_key_id: 3, account_id: 4, group_id: 7, subscription_group_id: 12, billing_type: 1, model: 'gpt-5' }
    state.applyFilters()
    await flushPromises()
    expect(getSnapshotV2).toHaveBeenCalledTimes(2)
    expect(getSnapshotV2).toHaveBeenLastCalledWith(expect.objectContaining({ group_source: 'request', include_trend: true, include_group_stats: true }))
    const originalFilters = { ...state.filters }
    const chart = wrapper.findComponent(GroupDistributionChartStub)
    expect(chart.props('source')).toBe('request')
    expect(chart.props('showSourceToggle')).toBe(true)
    getSnapshotV2.mockClear()
    list.mockClear()
    getStats.mockClear()
    getModelStats.mockClear()

    chart.vm.$emit('update:source', 'billing')
    await flushPromises()

    expect(getSnapshotV2).toHaveBeenCalledTimes(1)
    expect(getSnapshotV2).toHaveBeenLastCalledWith(expect.objectContaining({
      user_id: 2, api_key_id: 3, account_id: 4, group_id: 7, subscription_group_id: 12, billing_type: 1, model: 'gpt-5',
      ...state.rangeQuery, granularity: state.granularity,
      group_source: 'billing', include_stats: false, include_trend: false,
      include_model_stats: false, include_group_stats: true, include_users_trend: false,
    }))
    expect(list).not.toHaveBeenCalled()
    expect(getStats).not.toHaveBeenCalled()
    expect(getModelStats).not.toHaveBeenCalled()
    expect(state.filters).toEqual(originalFilters)
    expect(state.modelDistributionSource).toBe('requested')
    await wrapper.get('[data-test="group-chart"] .switch-metric').trigger('click')
    expect(chart.props('source')).toBe('billing')
    expect(chart.props('metric')).toBe('actual_cost')
    expect(getSnapshotV2).toHaveBeenCalledTimes(1)
    getSnapshotV2.mockClear()
    state.refreshData()
    await flushPromises()
    expect(getSnapshotV2).toHaveBeenCalledTimes(1)
    expect(getSnapshotV2).toHaveBeenLastCalledWith(expect.objectContaining({ group_source: 'billing', include_trend: true, include_group_stats: true }))
    wrapper.unmount()
  })

  it.each([
    { requestType: undefined, stream: true, expectedStream: true },
    { requestType: undefined, stream: false, expectedStream: false },
    { requestType: 'sync', stream: true, expectedStream: false },
    { requestType: 'stream', stream: false, expectedStream: true },
    { requestType: 'cyber', stream: true, expectedStream: undefined },
  ])('分组下钻与 snapshot 保持相同过滤条件，request_type=$requestType stream=$stream', async ({ requestType, stream, expectedStream }) => {
    const wrapper = mountUsageView()
    vi.advanceTimersByTime(120)
    await flushPromises()
    const state = (wrapper.vm as any).$.setupState
    state.filters = {
      ...state.filters,
      user_id: 2, api_key_id: 3, account_id: 4, group_id: 0,
      subscription_group_id: 12, billing_type: 1, native_compaction_v2: false,
      model: 'gpt-5', upstream_model_mismatch: true, request_type: requestType, stream,
    }
    getSnapshotV2.mockClear()
    state.applyFilters()
    await flushPromises()

    const expectedFilters = {
      admin_display_cost: true,
      ...state.rangeQuery,
      user_id: 2, api_key_id: 3, account_id: 4, group_id: 0,
      subscription_group_id: 12, billing_type: 1, native_compaction_v2: false,
      model: 'gpt-5', upstream_model_mismatch: true, request_type: requestType, stream: expectedStream,
    }
    const chart = wrapper.findComponent(GroupDistributionChartStub)
    expect(chart.props('filters')).toEqual(expectedFilters)
    const groupRequest = getSnapshotV2.mock.calls.find(([params]) => params.include_group_stats)?.[0]
    expect(groupRequest).toEqual(expect.objectContaining(expectedFilters))
    expect(chart.props('filters')).not.toHaveProperty('group_dimension_id')
    expect(state.breakdownFilters).not.toHaveProperty('model')
    expect(state.breakdownFilters).not.toHaveProperty('upstream_model_mismatch')
    expect(state.breakdownFilters).not.toHaveProperty('stream')
    expect(state.breakdownFilters).not.toHaveProperty('admin_display_cost')
    expect(state.breakdownFilters).not.toHaveProperty('group_id')

    chart.vm.$emit('update:source', 'billing')
    await flushPromises()
    expect(chart.props('filters')).toEqual(expectedFilters)
    expect(getSnapshotV2).toHaveBeenLastCalledWith(expect.objectContaining({ ...expectedFilters, group_source: 'billing' }))
    wrapper.unmount()
  })

  it.each(['resolve', 'reject'] as const)('快切换来源时隔离全页与分组旧请求 %s 及 loading', async (outcome) => {
    getSnapshotV2.mockResolvedValueOnce({ groups: [{ group_id: 1, group_name: 'previous' }] })
    const wrapper = mountUsageView()
    vi.advanceTimersByTime(120)
    await flushPromises()
    let resolveOld!: (value: unknown) => void
    let rejectOld!: (reason: unknown) => void
    let resolveGroup!: (value: unknown) => void
    let rejectGroup!: (reason: unknown) => void
    let resolveCurrent!: (value: unknown) => void
    getSnapshotV2
      .mockReturnValueOnce(new Promise((resolve, reject) => { resolveOld = resolve; rejectOld = reject }))
      .mockReturnValueOnce(new Promise((resolve, reject) => { resolveGroup = resolve; rejectGroup = reject }))
      .mockReturnValueOnce(new Promise((resolve) => { resolveCurrent = resolve }))
    const chart = wrapper.findComponent(GroupDistributionChartStub)
    ;(wrapper.vm as any).refreshData()
    chart.vm.$emit('update:source', 'billing')
    await flushPromises()
    chart.vm.$emit('update:source', 'request')
    await flushPromises()
    if (outcome === 'resolve') resolveOld({ groups: [{ group_id: 99, group_name: 'stale' }] })
    else rejectOld(new Error('stale snapshot'))
    await flushPromises()
    expect(chart.props('loading')).toBe(true)
    expect(chart.props('groupStats')).toEqual([{ group_id: 1, group_name: 'previous' }])
    resolveCurrent({ groups: [{ group_id: 7, group_name: 'current' }] })
    await flushPromises()
    if (outcome === 'resolve') resolveGroup({ groups: [{ group_id: 98, group_name: 'stale group' }] })
    else rejectGroup(new Error('stale group'))
    await flushPromises()
    expect(chart.props('groupStats')).toEqual([{ group_id: 7, group_name: 'current' }])
    expect(chart.props('loading')).toBe(false)
    expect(getSnapshotV2.mock.calls.at(-1)?.[0].group_source).toBe('request')
    wrapper.unmount()
  })

  it('keeps the token usage trend metric controlled without refetching chart data', async () => {
    const wrapper = mountUsageView()

    vi.advanceTimersByTime(120)
    await flushPromises()

    const trendChart = wrapper.get('[data-test="trend-chart"]')
    expect(trendChart.get('.metric').text()).toBe('tokens')
    expect(getSnapshotV2).toHaveBeenCalledTimes(1)

    await trendChart.get('.switch-metric').trigger('click')
    await flushPromises()

    expect(trendChart.get('.metric').text()).toBe('requests')
    expect(getSnapshotV2).toHaveBeenCalledTimes(1)
  })

  it('uses safe usage log page size defaults and options', async () => {
    vi.mocked(localStorage.getItem).mockImplementation((key: string) => (
      key === 'table-page-size' ? '1000' : null
    ))
    list.mockResolvedValue({
      items: [],
      total: 120,
      pages: 6,
    })

    const wrapper = mountUsageView()
    await flushPromises()

    expect(list).toHaveBeenCalledWith(
      expect.objectContaining({ page: 1, page_size: 20 }),
      expect.any(Object)
    )
    expect(wrapper.getComponent(PaginationStub).props('pageSizeOptions')).toEqual([10, 20, 50, 100])
  })

  it.each([null, 'invalid', '1000'])('keeps admin usage defaults and legal options for scoped value %s', async (stored) => {
    window.__APP_CONFIG__ = {
      table_default_page_size: 1000,
      table_page_size_options: [1000],
    } as any
    vi.mocked(localStorage.getItem).mockImplementation((key: string) => {
      if (key === 'table-page-size') return '1000'
      if (key === 'admin-usage-page-size') return stored
      return null
    })
    list.mockResolvedValue({ items: [], total: 120, pages: 6 })
    const wrapper = mountUsageView()
    await flushPromises()

    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1, page_size: 20 }), expect.anything())
    expect(wrapper.getComponent(PaginationStub).props('pageSizeOptions')).toEqual([10, 20, 50, 100])
    expect(wrapper.getComponent(PaginationStub).props('pageSizeStorageKey')).toBe('admin-usage-page-size')
    expect(localStorage.setItem).not.toHaveBeenCalledWith('table-page-size', expect.anything())
    wrapper.unmount()
  })

  it('persists admin usage page size independently and restores it on remount', async () => {
    window.__APP_CONFIG__ = {
      table_default_page_size: 1000,
      table_page_size_options: [1000],
    } as any
    const storage = new Map([['table-page-size', '1000'], ['user-usage-page-size', '100']])
    vi.mocked(localStorage.getItem).mockImplementation((key: string) => storage.get(key) ?? null)
    vi.mocked(localStorage.setItem).mockImplementation((key: string, value: string) => { storage.set(key, value) })
    list.mockResolvedValue({ items: [], total: 500, pages: 25 })
    const wrapper = mountUsageView(true)
    await flushPromises()
    const state = (wrapper.vm as any).$.setupState
    const pagination = wrapper.getComponent(Pagination)
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1, page_size: 20 }), expect.anything())
    expect(pagination.props('pageSizeStorageKey')).toBe('admin-usage-page-size')
    state.pagination.page = 4
    state.filters = { ...state.filters, group_id: 7, model: 'gpt-5' }
    list.mockClear()
    vi.mocked(localStorage.setItem).mockClear()

    pagination.findComponent(Select).vm.$emit('update:modelValue', 50)
    await flushPromises()

    expect(list).toHaveBeenCalledOnce()
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1, page_size: 50, group_id: 7, model: 'gpt-5' }), expect.anything())
    expect(localStorage.setItem).toHaveBeenCalledOnce()
    expect(localStorage.setItem).toHaveBeenCalledWith('admin-usage-page-size', '50')
    expect(storage.get('table-page-size')).toBe('1000')
    expect(storage.get('user-usage-page-size')).toBe('100')
    state.pagination.page = 3
    state.applyFilters()
    await flushPromises()
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1, page_size: 50, group_id: 7 }), expect.anything())
    wrapper.unmount()

    storage.set('table-page-size', '20')
    list.mockClear()
    const restored = mountUsageView(true)
    await flushPromises()
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1, page_size: 50 }), expect.anything())
    expect(list.mock.calls.at(-1)?.[0].group_id).toBeUndefined()
    expect(restored.getComponent(Pagination).props('pageSize')).toBe(50)
    expect(storage.get('table-page-size')).toBe('20')
    expect(storage.get('user-usage-page-size')).toBe('100')
    restored.unmount()
  })

  it('exports requested and forwarded image quality with usage and account multipliers', async () => {
    adminUsageList.mockResolvedValueOnce({
      items: [
        {
          created_at: '2026-06-05T00:00:00Z',
          user: { email: 'user@example.com' },
          api_key: { name: 'key' },
          account: { name: 'account' },
          model: 'gpt-image-1',
          upstream_model: 'gpt-image-1',
          reasoning_effort: 'high',
          upstream_reasoning_effort: 'medium',
          billing_mode: 'image',
          group: { name: 'group' },
          inbound_endpoint: '/v1/images/generations',
          upstream_endpoint: '/v1/responses',
          request_type: 'sync',
          input_tokens: 1,
          output_tokens: 2,
          thinking_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          image_count: 2,
          image_input_count: 10,
          file_input_count: 3,
          input_cost: 0,
          output_cost: 0,
          cache_read_cost: 0,
          cache_creation_cost: 0,
          rate_multiplier: 0.031,
          account_rate_multiplier: 0.031,
          total_cost: 0.01,
          actual_cost: 0.00031,
          account_stats_cost: 0.01,
          first_token_ms: null,
          duration_ms: 10,
          request_id: 'req-export-rate',
          user_agent: 'vitest',
          ip_address: '127.0.0.1',
        },
      ],
      total: 1,
      pages: 1,
    })

    const wrapper = mountUsageView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    await setupState.exportToExcel()
    await flushPromises()

    expect(sheetAddAoa).toHaveBeenCalled()
    const headers = (aoaToSheet.mock.calls[0][0] as unknown[][])[0]
    const rows = sheetAddAoa.mock.calls[0][1] as unknown[][]
    const outputImageCountIndex = headers.indexOf('Output Image Count')
    expect(headers.slice(outputImageCountIndex, outputImageCountIndex + 3)).toEqual([
      'Output Image Count',
      'Input Image Count',
      'Input File Count',
    ])
    expect(rows[0].slice(outputImageCountIndex, outputImageCountIndex + 3)).toEqual([2, 10, 3])
    expect(rows[0][headers.indexOf('usage.requestedReasoningEffort')]).toBe('high')
    expect(rows[0][headers.indexOf('usage.reasoningEffort')]).toBe('medium')
    expect(rows[0][headers.indexOf('usage.type')]).toBe('Sync Paid')
    expect(rows[0][headers.indexOf('usage.rate')]).toBe('0.031')
    expect(rows[0][headers.indexOf('usage.accountMultiplier')]).toBe('0.031')
    expect(headers).toContain('First Latency')
    expect(saveAsMock).toHaveBeenCalled()
  })

  it('exports display actual cost first, including zero, and falls back to actual cost', async () => {
    const makeLog = (requestId: string, actualCost: number, displayActualCost?: number) => ({
      created_at: '2026-06-05T00:00:00Z',
      user: { email: 'user@example.com' },
      api_key: { name: 'key' },
      account: { name: 'account' },
      model: 'gpt-5.4',
      request_type: 'sync',
      input_tokens: 0,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_creation_tokens: 0,
      image_count: 0,
      image_input_count: 0,
      file_input_count: 0,
      input_cost: 0,
      output_cost: 0,
      cache_read_cost: 0,
      cache_creation_cost: 0,
      rate_multiplier: 1,
      account_rate_multiplier: 1,
      total_cost: actualCost,
      actual_cost: actualCost,
      ...(displayActualCost === undefined ? {} : { display_actual_cost: displayActualCost }),
      account_stats_cost: actualCost,
      duration_ms: 10,
      request_id: requestId,
    })
    adminUsageList.mockResolvedValueOnce({
      items: [
        makeLog('req-display-nonzero', 0.4, 0.1),
        makeLog('req-display-zero', 0.4, 0),
        makeLog('req-display-fallback', 0.25),
      ],
      total: 3,
      pages: 1,
    })

    const wrapper = mountUsageView()
    await flushPromises()

    const setupState = (wrapper.vm as any).$?.setupState
    await setupState.exportToExcel()
    await flushPromises()

    const headers = (aoaToSheet.mock.calls[0][0] as unknown[][])[0]
    const rows = sheetAddAoa.mock.calls[0][1] as unknown[][]
    const userBilledIndex = headers.indexOf('usage.userBilled')
    expect(rows.map((row) => row[userBilledIndex])).toEqual([
      '0.100000',
      '0.000000',
      '0.250000',
    ])
  })
})

describe('admin UsageView request ID column visibility', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.mocked(localStorage.getItem).mockReset().mockReturnValue(null)
    vi.mocked(localStorage.setItem).mockReset()
    list.mockReset().mockResolvedValue({ items: [], total: 0, pages: 0 })
    getStats.mockReset().mockResolvedValue({
      total_requests: 0, total_input_tokens: 0, total_output_tokens: 0,
      total_cache_tokens: 0, total_tokens: 0, total_cost: 0, total_actual_cost: 0, average_duration_ms: 0,
    })
    getSnapshotV2.mockReset().mockResolvedValue({ trend: [], models: [], groups: [] })
    getModelStats.mockReset().mockResolvedValue({ models: [] })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('keeps request ID hidden by default and allows enabling it from column settings', async () => {
    const wrapper = mount(UsageView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          UsageStatsCards: true,
          UsageFilters: UsageFiltersStub,
          UsageTable: UsageTableStub,
          UsageExportProgress: true,
          UsageCleanupDialog: true,
          UserBalanceHistoryModal: true,
          AuditLogModal: true,
          Pagination: true,
          Select: true,
          DateRangePicker: true,
          Icon: true,
          TokenUsageTrend: true,
          ModelDistributionChart: true,
          GroupDistributionChart: true,
          EndpointDistributionChart: true,
          UserTokenRanking: true,
        },
      },
    })
    await wrapper.vm.$nextTick()

    const usageTable = wrapper.findComponent(UsageTableStub)
    expect(usageTable.props('columns')).not.toEqual(
      expect.arrayContaining([expect.objectContaining({ key: 'request_id' })]),
    )

    await wrapper.get('button[title="admin.users.columnSettings"]').trigger('click')
    const requestIdToggle = wrapper.findAll('button').find((button) => button.text() === 'Request ID')
    expect(requestIdToggle).toBeDefined()
    await requestIdToggle!.trigger('click')

    expect(usageTable.props('columns')).toEqual(
      expect.arrayContaining([expect.objectContaining({ key: 'request_id', label: 'Request ID' })]),
    )
    expect(localStorage.setItem).toHaveBeenCalledWith(
      'usage-hidden-columns-version',
      'upstream-request-id-hidden-by-default',
    )
  })

  it('keeps upstream ID hidden by default and allows enabling it from column settings', async () => {
    const wrapper = mount(UsageView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          UsageStatsCards: true,
          UsageFilters: UsageFiltersStub,
          UsageTable: UsageTableStub,
          UsageExportProgress: true,
          UsageCleanupDialog: true,
          UserBalanceHistoryModal: true,
          AuditLogModal: true,
          Pagination: true,
          Select: true,
          DateRangePicker: true,
          Icon: true,
          TokenUsageTrend: true,
          ModelDistributionChart: true,
          GroupDistributionChart: true,
          EndpointDistributionChart: true,
          UserTokenRanking: true,
        },
      },
    })
    await wrapper.vm.$nextTick()

    const usageTable = wrapper.findComponent(UsageTableStub)
    expect(usageTable.props('columns')).not.toEqual(
      expect.arrayContaining([expect.objectContaining({ key: 'upstream_request_id' })]),
    )

    await wrapper.get('button[title="admin.users.columnSettings"]').trigger('click')
    const upstreamToggle = wrapper.findAll('button').find((button) => button.text() === 'Upstream ID')
    expect(upstreamToggle).toBeDefined()
    await upstreamToggle!.trigger('click')

    expect(usageTable.props('columns')).toEqual(
      expect.arrayContaining([expect.objectContaining({ key: 'upstream_request_id', label: 'Upstream ID' })]),
    )
  })

  it('shows username column by default and allows hiding it from column settings', async () => {
    const wrapper = mount(UsageView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          UsageStatsCards: true,
          UsageFilters: UsageFiltersStub,
          UsageTable: UsageTableStub,
          UsageExportProgress: true,
          UsageCleanupDialog: true,
          UserBalanceHistoryModal: true,
          AuditLogModal: true,
          Pagination: true,
          Select: true,
          DateRangePicker: true,
          Icon: true,
          TokenUsageTrend: true,
          ModelDistributionChart: true,
          GroupDistributionChart: true,
          EndpointDistributionChart: true,
          UserTokenRanking: true,
        },
      },
    })
    await wrapper.vm.$nextTick()

    const usageTable = wrapper.findComponent(UsageTableStub)
    expect(usageTable.props('columns')).toEqual(
      expect.arrayContaining([expect.objectContaining({ key: 'username', label: 'Username' })]),
    )

    await wrapper.get('button[title="admin.users.columnSettings"]').trigger('click')
    const usernameToggle = wrapper.get('[data-testid="usage-column-toggle-username"]')
    await usernameToggle.trigger('click')

    expect(usageTable.props('columns')).not.toEqual(
      expect.arrayContaining([expect.objectContaining({ key: 'username' })]),
    )
  })
})

describe('admin UsageView handleUserClick', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    list.mockReset()
    getStats.mockReset()
    getSnapshotV2.mockReset()
    getById.mockReset()

    list.mockResolvedValue({ items: [], total: 0, pages: 0 })
    getStats.mockResolvedValue({
      total_requests: 0, total_input_tokens: 0, total_output_tokens: 0,
      total_cache_tokens: 0, total_tokens: 0, total_cost: 0, total_actual_cost: 0, average_duration_ms: 0,
    })
    getSnapshotV2.mockResolvedValue({ trend: [], models: [], groups: [] })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('opens user via include_deleted when clicking a usage row user', async () => {
    getById.mockResolvedValue({ id: 2, email: 'd@test.com', deleted_at: '2026-05-28T00:00:00Z' })

    const wrapper = mount(UsageView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          UsageStatsCards: true,
          UsageFilters: UsageFiltersStub,
          UsageTable: UsageTableStub,
          UsageExportProgress: true,
          UsageCleanupDialog: true,
          UserBalanceHistoryModal: true,
          AuditLogModal: true,
          Pagination: true,
          Select: true,
          DateRangePicker: true,
          Icon: true,
          TokenUsageTrend: true,
          ModelDistributionChart: true,
          GroupDistributionChart: true,
          EndpointDistributionChart: true,
          UserTokenRanking: true,
        },
      },
    })

    vi.advanceTimersByTime(120)
    await flushPromises()

    await wrapper.find('[data-test="usage-table"] .user-click').trigger('click')
    await flushPromises()

    expect(getById).toHaveBeenCalledWith(2, true)
  })
})

describe('admin UsageView errors tab filter forwarding', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    list.mockReset()
    getStats.mockReset()
    getSnapshotV2.mockReset()
    getModelStats.mockReset()
    listErrorLogs.mockReset()

    list.mockResolvedValue({ items: [], total: 0, pages: 0 })
    getStats.mockResolvedValue({
      total_requests: 0, total_input_tokens: 0, total_output_tokens: 0,
      total_cache_tokens: 0, total_tokens: 0, total_cost: 0, total_actual_cost: 0, average_duration_ms: 0,
    })
    getSnapshotV2.mockResolvedValue({ trend: [], models: [], groups: [] })
    getModelStats.mockResolvedValue({ models: [] })
    listErrorLogs.mockResolvedValue({ items: [], total: 0, pages: 0 })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('forwards model/account_id/group_id to listErrorLogs on the errors tab', async () => {
    const wrapper = mount(UsageView, {
      global: { stubs: {
        AppLayout: AppLayoutStub, UsageStatsCards: true, UsageFilters: UsageFiltersStub,
        UsageTable: true, UsageExportProgress: true, UsageCleanupDialog: true,
        UserBalanceHistoryModal: true, AuditLogModal: true, Pagination: true, Select: true,
        DateRangePicker: true, Icon: true, TokenUsageTrend: true,
        ModelDistributionChart: true, GroupDistributionChart: true, EndpointDistributionChart: true,
        UserTokenRanking: true, OpsErrorLogTable: true, OpsErrorDetailModal: true,
      } },
    })
    vi.advanceTimersByTime(120)
    await flushPromises()

    // 模拟用户在过滤器里选择了模型/账户/分组
    const vm = wrapper.vm as any
    vm.filters.model = 'gpt-5.3-codex'
    vm.filters.account_id = 7
    vm.filters.group_id = 3
    await flushPromises()

    // 切换到「错误请求」标签（第二个 tab 按钮）触发 loadAdminErrors
    const tabs = wrapper.findAll('[data-testid="usage-detail-tab"]')
    await tabs[1].trigger('click')
    await flushPromises()

    expect(listErrorLogs).toHaveBeenCalledWith(expect.objectContaining({
      view: 'all',
      model: 'gpt-5.3-codex',
      account_id: 7,
      group_id: 3,
    }))
  })
})

describe('admin UsageView ranking tab', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    list.mockReset()
    getStats.mockReset()
    getSnapshotV2.mockReset()
    getModelStats.mockReset()

    list.mockResolvedValue({ items: [], total: 0, pages: 0 })
    getStats.mockResolvedValue({
      total_requests: 0, total_input_tokens: 0, total_output_tokens: 0,
      total_cache_tokens: 0, total_tokens: 0, total_cost: 0, total_actual_cost: 0, average_duration_ms: 0,
    })
    getSnapshotV2.mockResolvedValue({ trend: [], models: [], groups: [] })
    getModelStats.mockResolvedValue({ models: [] })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('mounts ranking lazily and drill-down sets user filter then jumps back to usage tab', async () => {
    const wrapper = mount(UsageView, {
      global: { stubs: {
        AppLayout: AppLayoutStub, UsageStatsCards: true, UsageFilters: UsageFiltersStub,
        UsageTable: true, UsageExportProgress: true, UsageCleanupDialog: true,
        UserBalanceHistoryModal: true, Pagination: true, Select: true,
        DateRangePicker: true, Icon: true, TokenUsageTrend: true,
        ModelDistributionChart: true, GroupDistributionChart: true, EndpointDistributionChart: true,
        UserTokenRanking: UserTokenRankingStub, OpsErrorLogTable: true, OpsErrorDetailModal: true,
      } },
    })
    vi.advanceTimersByTime(120)
    await flushPromises()

    // 懒挂载:切到排行 tab 前不渲染
    expect(wrapper.find('[data-test="ranking"]').exists()).toBe(false)

    const tabs = wrapper.findAll('[data-testid="usage-detail-tab"]')
    expect(tabs).toHaveLength(3)
    await tabs[2].trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="ranking"]').exists()).toBe(true)

    // 下钻:设置 user_id、切回用量明细 tab 并按新筛选重新拉取列表
    list.mockClear()
    await wrapper.find('[data-test="ranking"] .pick-user').trigger('click')
    await flushPromises()

    expect((wrapper.vm as any).activeTab).toBe('usage')
    expect((wrapper.vm as any).filters.user_id).toBe(5)
    expect(list).toHaveBeenCalledWith(expect.objectContaining({ user_id: 5 }), expect.anything())
  })
})

describe('admin UsageView Excel export', () => {
	beforeEach(() => {
		vi.useFakeTimers()
		list.mockReset().mockResolvedValue({ items: [], total: 0, pages: 0 })
		adminUsageList.mockReset().mockResolvedValue({
			items: [{
				id: 1,
				created_at: '2026-08-04T00:00:00Z',
				user: { id: 7, email: 'alice@test.com', username: 'Alice' },
				model: 'gpt-5.6-sol',
				upstream_model: 'gpt-5.5',
				upstream_response_model: 'gpt-5.4',
				upstream_model_mismatch: true,
				request_type: 'sync',
				input_tokens: 1,
				output_tokens: 1,
				cache_read_tokens: 0,
				cache_creation_tokens: 0,
				duration_ms: 10,
			}],
			total: 1,
			pages: 1,
		})
		getStats.mockReset().mockResolvedValue({
			total_requests: 0, total_input_tokens: 0, total_output_tokens: 0,
			total_cache_tokens: 0, total_tokens: 0, total_cost: 0, total_actual_cost: 0, average_duration_ms: 0,
		})
		getSnapshotV2.mockReset().mockResolvedValue({ trend: [], models: [], groups: [] })
		getModelStats.mockReset().mockResolvedValue({ models: [] })
		aoaToSheet.mockReset().mockImplementation((rows: unknown[][]) => ({ rows: [...rows] }))
		sheetAddAoa.mockReset()
		bookNew.mockReset().mockImplementation(() => ({}))
		bookAppendSheet.mockReset()
		writeWorkbook.mockReset().mockReturnValue(new Uint8Array([1, 2, 3]))
		saveAsMock.mockReset()
	})

	afterEach(() => {
		vi.useRealTimers()
	})

	it('exports requested, sent, response, and mismatch as separate admin columns', async () => {
		const wrapper = mountRouteFilteredUsageView()
		vi.advanceTimersByTime(120)
		await flushPromises()
		;(wrapper.vm as any).filters.native_compaction_v2 = true

		await (wrapper.vm as any).exportToExcel()
		await flushPromises()

		expect(adminUsageList).toHaveBeenCalledWith(
			expect.objectContaining({ native_compaction_v2: true }),
			expect.anything()
		)

		const headers = aoaToSheet.mock.calls[0][0][0]
		expect(headers.slice(1, 3)).toEqual(['User', 'Username'])
		expect(headers.slice(5, 9)).toEqual([
			'Requested model',
			'Sent upstream model',
			'Upstream response model',
			'Upstream model mismatch',
		])
		const row = sheetAddAoa.mock.calls[0][1][0]
		expect(row.slice(1, 3)).toEqual(['alice@test.com', 'Alice'])
		expect(row.slice(5, 9)).toEqual(['gpt-5.6-sol', 'gpt-5.5', 'gpt-5.4', 'Yes'])
		expect(saveAsMock).toHaveBeenCalledTimes(1)
	})

	it('exports numeric cost components for image and text-only requests', async () => {
		adminUsageList.mockResolvedValueOnce({
			items: [
				{ input_cost: 0.001, image_input_cost: 0.020, image_output_cost: 0.120, total_cost: 0.141 },
				{ output_cost: 0.003, cache_read_cost: 0.002, cache_creation_cost: 0.004, total_cost: 0.009 },
			],
			total: 2,
		})
		const wrapper = mountRouteFilteredUsageView()
		await (wrapper.vm as any).exportToExcel()

		const headers = aoaToSheet.mock.calls[0][0][0]
		const rows = sheetAddAoa.mock.calls[0][1]
		const costColumns = [
			'admin.usage.inputCost', 'admin.usage.outputCost', 'usage.imageInputCost',
			'usage.imageOutputCost', 'admin.usage.cacheReadCost', 'admin.usage.cacheCreationCost',
		].map(header => headers.indexOf(header))
		expect(rows.map(row => costColumns.map(column => row[column]))).toEqual([
			[0.001, 0, 0.020, 0.120, 0, 0],
			[0, 0.003, 0, 0, 0.002, 0.004],
		])
	})
})
