import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import DashboardView from '../DashboardView.vue'

const mocks = vi.hoisted(() => ({
  refreshUser: vi.fn(),
  getDashboardStats: vi.fn(),
  getDashboardActivity: vi.fn(),
  getDashboardTrend: vi.fn(),
  getDashboardModels: vi.fn(),
  getByDateRange: vi.fn(),
  getMyPlatformQuotas: vi.fn(),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    user: { balance: 25 },
    isSimpleMode: false,
    refreshUser: mocks.refreshUser,
  }),
}))

vi.mock('@/api/usage', () => ({
  usageAPI: {
    getDashboardStats: mocks.getDashboardStats,
    getDashboardActivity: mocks.getDashboardActivity,
    getDashboardTrend: mocks.getDashboardTrend,
    getDashboardModels: mocks.getDashboardModels,
    getByDateRange: mocks.getByDateRange,
  },
}))

vi.mock('@/api/user', () => ({
  getMyPlatformQuotas: mocks.getMyPlatformQuotas,
}))

vi.mock('@/utils/format', () => ({
  formatDateLocalInput: (date: Date) => {
    const year = date.getFullYear()
    const month = String(date.getMonth() + 1).padStart(2, '0')
    const day = String(date.getDate()).padStart(2, '0')
    return `${year}-${month}-${day}`
  },
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
    }),
  }
})

const stats = {
  total_api_keys: 0,
  active_api_keys: 0,
  total_requests: 0,
  total_input_tokens: 0,
  total_output_tokens: 0,
  total_cache_creation_tokens: 0,
  total_cache_read_tokens: 0,
  total_tokens: 0,
  total_cost: 0,
  total_actual_cost: 0,
  today_requests: 0,
  today_input_tokens: 0,
  today_output_tokens: 0,
  today_cache_creation_tokens: 0,
  today_cache_read_tokens: 0,
  today_tokens: 0,
  today_cost: 0,
  today_actual_cost: 0,
  average_duration_ms: 0,
  rpm: 0,
  tpm: 0,
}

const activity = {
  items: [],
  start_date: '2025-09-04',
  end_date: '2026-09-03',
  timezone: 'America/New_York',
}

const HeatmapStub = {
  props: ['data', 'loading', 'error'],
  template: `
    <section data-test="heatmap-stub">
      <span data-test="heatmap-end">{{ data?.end_date || 'empty' }}</span>
      <span data-test="heatmap-loading">{{ loading }}</span>
      <span data-test="heatmap-error">{{ error }}</span>
    </section>
  `,
}

const ChartsStub = {
  props: ['loading'],
  emits: ['refresh', 'dateRangeChange', 'granularityChange'],
  template: `
    <section data-test="charts-stub">
      <span data-test="charts-loading">{{ loading }}</span>
      <button data-test="refresh" @click="$emit('refresh')">refresh</button>
      <button data-test="date-range" @click="$emit('dateRangeChange')">date range</button>
      <button data-test="granularity" @click="$emit('granularityChange')">granularity</button>
    </section>
  `,
}

const requestResults = {
  refreshUser: undefined,
  getDashboardStats: stats,
  getDashboardActivity: activity,
  getDashboardTrend: { trend: [] },
  getDashboardModels: { models: [] },
  getByDateRange: { items: [] },
  getMyPlatformQuotas: { platform_quotas: [] },
}
const requestNames = Object.keys(requestResults) as (keyof typeof mocks)[]

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((resolvePromise, rejectPromise) => {
    resolve = resolvePromise
    reject = rejectPromise
  })
  return { promise, resolve, reject }
}

function expectInitialLoading(wrapper: ReturnType<typeof mountDashboard>) {
  expect(wrapper.find('[data-test="page-spinner"]').exists()).toBe(true)
  expect(wrapper.findAll('section')).toHaveLength(0)
}

function expectDashboardVisible(wrapper: ReturnType<typeof mountDashboard>) {
  expect(wrapper.find('[data-test="page-spinner"]').exists()).toBe(false)
  for (const name of ['stats', 'heatmap', 'charts', 'recent', 'quick-actions']) {
    expect(wrapper.find(`[data-test="${name}-stub"]`).exists()).toBe(true)
  }
}

function mountDashboard() {
  return mount(DashboardView, {
    global: {
      stubs: {
        AppLayout: { template: '<main><slot /></main>' },
        LoadingSpinner: { template: '<span data-test="page-spinner" />' },
        UserDashboardStats: { template: '<section data-test="stats-stub" />' },
        UserDashboardActivityHeatmap: HeatmapStub,
        UserDashboardCharts: ChartsStub,
        UserDashboardRecentUsage: { template: '<section data-test="recent-stub" />' },
        UserDashboardQuickActions: { template: '<section data-test="quick-actions-stub" />' },
      },
    },
  })
}

describe('user DashboardView activity integration', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    for (const name of requestNames) {
      mocks[name].mockResolvedValue(requestResults[name])
    }
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it.each(requestNames)('waits for %s before displaying any dashboard content', async (name) => {
    const pending = deferred<unknown>()
    mocks[name].mockReturnValueOnce(pending.promise)

    const wrapper = mountDashboard()
    expectInitialLoading(wrapper)
    await flushPromises()

    expectInitialLoading(wrapper)
    expect(mocks.getDashboardActivity).toHaveBeenCalledTimes(1)
    expect(mocks.getDashboardTrend).toHaveBeenCalledTimes(1)
    expect(mocks.getDashboardModels).toHaveBeenCalledTimes(1)
    expect(mocks.getByDateRange).toHaveBeenCalledTimes(1)
    expect(mocks.getMyPlatformQuotas).toHaveBeenCalledTimes(1)

    pending.resolve(requestResults[name])
    await flushPromises()

    expectDashboardVisible(wrapper)
    expect(wrapper.get('[data-test="heatmap-loading"]').text()).toBe('false')
    expect(wrapper.get('[data-test="charts-loading"]').text()).toBe('false')
    wrapper.unmount()
  })

  it.each(requestNames)('ends initial loading after %s fails', async (name) => {
    const pending = deferred<unknown>()
    mocks[name].mockReturnValueOnce(pending.promise)
    const wrapper = mountDashboard()
    await flushPromises()
    expectInitialLoading(wrapper)

    pending.reject(new Error(`${name} failed`))
    await flushPromises()

    expect(wrapper.find('[data-test="page-spinner"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="heatmap-stub"]').exists()).toBe(true)
    if (name !== 'refreshUser' && name !== 'getDashboardStats') {
      expectDashboardVisible(wrapper)
    }
    wrapper.unmount()
  })

  it.each([
    ['getDashboardTrend', 'getDashboardModels'],
    ['getDashboardModels', 'getDashboardTrend'],
  ] as const)('waits for %s to settle when %s fails first', async (pendingName, failedName) => {
    const pending = deferred<unknown>()
    mocks[pendingName].mockReturnValueOnce(pending.promise)
    mocks[failedName].mockRejectedValueOnce(new Error('chart failed'))
    const wrapper = mountDashboard()
    await flushPromises()

    expectInitialLoading(wrapper)
    pending.resolve(requestResults[pendingName])
    await flushPromises()

    expectDashboardVisible(wrapper)
    expect(wrapper.get('[data-test="charts-loading"]').text()).toBe('false')
    expect(console.error).toHaveBeenCalledWith('Failed to load charts:', expect.any(Error))
    wrapper.unmount()
  })

  it('waits for other initial requests after activity fails', async () => {
    const pending = deferred<unknown>()
    mocks.getMyPlatformQuotas.mockReturnValueOnce(pending.promise)
    mocks.getDashboardActivity.mockRejectedValueOnce(new Error('activity failed'))
    const wrapper = mountDashboard()
    await flushPromises()
    expectInitialLoading(wrapper)

    pending.resolve(requestResults.getMyPlatformQuotas)
    await flushPromises()

    expectDashboardVisible(wrapper)
    expect(wrapper.get('[data-test="heatmap-error"]').text()).toBe('dashboard.activity.loadFailed')
    wrapper.unmount()
  })

  it('loads activity on mount without explicit params and renders it between stats and charts', async () => {
    const wrapper = mountDashboard()
    await flushPromises()

    expect(mocks.getDashboardActivity).toHaveBeenCalledTimes(1)
    expect(mocks.getDashboardActivity).toHaveBeenCalledWith()

    const children = Array.from(wrapper.get('main > div').element.children)
    expect(children.map((element) => element.getAttribute('data-test'))).toEqual([
      'stats-stub',
      'heatmap-stub',
      'charts-stub',
      null,
    ])
  })

  it.each(['refresh', 'date-range', 'granularity'])('keeps the annual snapshot visible during %s', async (event) => {
    const wrapper = mountDashboard()
    await flushPromises()
    const pending = deferred<unknown>()
    mocks.getDashboardTrend.mockReturnValueOnce(pending.promise)

    await wrapper.get(`[data-test="${event}"]`).trigger('click')
    await flushPromises()

    expectDashboardVisible(wrapper)
    expect(wrapper.get('[data-test="charts-loading"]').text()).toBe('true')
    expect(wrapper.get('[data-test="heatmap-end"]').text()).toBe('2026-09-03')
    expect(wrapper.get('[data-test="heatmap-loading"]').text()).toBe('false')
    expect(mocks.getDashboardActivity).toHaveBeenCalledTimes(1)
    expect(mocks.getDashboardTrend).toHaveBeenCalledTimes(2)
    expect(mocks.getDashboardModels).toHaveBeenCalledTimes(2)

    pending.resolve(requestResults.getDashboardTrend)
    await flushPromises()

    expectDashboardVisible(wrapper)
    expect(wrapper.get('[data-test="charts-loading"]').text()).toBe('false')

    if (event === 'refresh') {
      await wrapper.get('[data-test="refresh"]').trigger('click')
      await flushPromises()
      expect(mocks.getDashboardStats).toHaveBeenCalledTimes(3)
      expect(mocks.getDashboardTrend).toHaveBeenCalledTimes(3)
      expect(mocks.getDashboardModels).toHaveBeenCalledTimes(3)
      expect(mocks.getByDateRange).toHaveBeenCalledTimes(3)
      expect(mocks.getMyPlatformQuotas).toHaveBeenCalledTimes(3)
    }
    expect(mocks.getDashboardActivity).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-test="heatmap-end"]').text()).toBe('2026-09-03')
    expect(wrapper.get('[data-test="heatmap-loading"]').text()).toBe('false')
    wrapper.unmount()
  })
})
