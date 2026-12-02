import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import AccountStatsModal from '../AccountStatsModal.vue'
import type { Account, AccountUsageStatsResponse } from '@/types'

const { getStats } = vi.hoisted(() => ({
  getStats: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      getStats
    }
  }
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key })
  }
})

vi.mock('chart.js', () => ({
  Chart: { register: vi.fn() },
  CategoryScale: {},
  LinearScale: {},
  PointElement: {},
  LineElement: {},
  Title: {},
  Tooltip: {},
  Legend: {},
  Filler: {}
}))

vi.mock('vue-chartjs', () => ({
  Line: {
    props: ['data', 'options'],
    template: '<div class="chart-data">{{ JSON.stringify(data) }}</div>'
  }
}))

const account = {
  id: 1,
  name: 'account',
  platform: 'anthropic',
  type: 'oauth',
  status: 'active'
} as Account

const groups = [
  {
    group_id: 7,
    group_name: 'group-seven',
    requests: 3,
    total_tokens: 1200,
    cost: 34.56,
    actual_cost: 12.34,
    account_cost: 12.34
  }
]

const stats: AccountUsageStatsResponse = {
  history: [],
  summary: {
    days: 30,
    actual_days_used: 0,
    total_cost: 0,
    total_user_cost: 0,
    total_standard_cost: 0,
    total_requests: 0,
    total_tokens: 0,
    avg_daily_cost: 0,
    avg_daily_user_cost: 0,
    avg_daily_requests: 0,
    avg_daily_tokens: 0,
    avg_duration_ms: 0,
    today: null,
    highest_cost_day: null,
    highest_request_day: null
  },
  models: [],
  groups,
  endpoints: [],
  upstream_endpoints: []
}

const GroupDistributionChartStub = {
  name: 'GroupDistributionChart',
  props: {
    groupStats: Array,
    loading: Boolean,
    enableBreakdown: Boolean,
    startDate: String,
    endDate: String,
    filters: Object
  },
  template: '<div data-testid="group-distribution-chart" />'
}

const range = { start_date: '2026-08-01', end_date: '2026-08-30', timezone: 'America/New_York' }
const mountModal = () => mount(AccountStatsModal, {
  props: { show: true, account },
  global: { stubs: {
    BaseDialog: { template: '<section><slot /></section>' },
    LoadingSpinner: true, ModelDistributionChart: true,
    GroupDistributionChart: GroupDistributionChartStub, EndpointDistributionChart: true, Icon: true
  } }
})

const deferred = () => {
  let resolve!: (value: AccountUsageStatsResponse) => void
  let reject!: (error: Error) => void
  const promise = new Promise<AccountUsageStatsResponse>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

describe('admin AccountStatsModal', () => {
  it('传递服务端完整范围与账号费用口径', async () => {
    getStats.mockResolvedValue({ ...stats, ...range })
    const wrapper = mountModal()
    await flushPromises()
    expect(wrapper.getComponent(GroupDistributionChartStub).props()).toMatchObject({
      enableBreakdown: true, startDate: range.start_date, endDate: range.end_date,
      filters: { account_id: 1, timezone: range.timezone, cost_scope: 'account' }
    })
  })

  it.each(['start_date', 'end_date', 'timezone'] as const)('缺少 %s 时禁止下钻', async (field) => {
    getStats.mockResolvedValue({ ...stats, ...range, [field]: undefined })
    const wrapper = mountModal()
    await flushPromises()
    expect(wrapper.getComponent(GroupDistributionChartStub).props('enableBreakdown')).toBe(false)
  })

  it.each(['resolve', 'reject'] as const)('切账号隔离旧请求的 %s 和 loading', async (settle) => {
    const old = deferred()
    const current = deferred()
    getStats.mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise)
    const wrapper = mountModal()
    await wrapper.setProps({ account: { ...account, id: 2 } })
    if (settle === 'resolve') old.resolve({ ...stats, ...range })
    else old.reject(new Error('stale'))
    await flushPromises()
    expect(wrapper.findComponent(GroupDistributionChartStub).exists()).toBe(false)
    current.resolve({ ...stats, ...range, groups: [] })
    await flushPromises()
    expect(wrapper.getComponent(GroupDistributionChartStub).props('filters').account_id).toBe(2)
    expect(wrapper.getComponent(GroupDistributionChartStub).props('groupStats')).toEqual([])
  })

  it('已加载账号切换立即清除旧图表，晚到的重载不覆盖新账号', async () => {
    getStats.mockResolvedValueOnce({ ...stats, ...range })
    const wrapper = mountModal()
    await flushPromises()
    const old = deferred()
    const current = deferred()
    getStats.mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise)
    void (wrapper.vm as any).$.setupState.loadStats()
    await wrapper.setProps({ account: { ...account, id: 2 } })
    expect(wrapper.findComponent(GroupDistributionChartStub).exists()).toBe(false)
    current.resolve({ ...stats, ...range, groups: [] })
    await flushPromises()
    old.resolve({ ...stats, ...range })
    await flushPromises()
    expect(wrapper.getComponent(GroupDistributionChartStub).props('groupStats')).toEqual([])
    expect(wrapper.getComponent(GroupDistributionChartStub).props('filters').account_id).toBe(2)
  })

  it('重载清除旧图表且关闭后旧响应不能恢复统计', async () => {
    getStats.mockResolvedValueOnce({ ...stats, ...range })
    const wrapper = mountModal()
    await flushPromises()
    const pending = deferred()
    getStats.mockReturnValueOnce(pending.promise)
    void (wrapper.vm as any).$.setupState.loadStats()
    await flushPromises()
    expect(wrapper.findComponent(GroupDistributionChartStub).exists()).toBe(false)
    await wrapper.setProps({ show: false })
    pending.resolve({ ...stats, ...range })
    await flushPromises()
    expect(wrapper.findComponent(GroupDistributionChartStub).exists()).toBe(false)
  })

  beforeEach(() => {
    getStats.mockReset()
  })

  it('将接口分组统计原样传给不可展开的分组图表', async () => {
    getStats.mockResolvedValue(stats)
    const wrapper = mount(AccountStatsModal, {
      props: { show: false, account },
      global: {
        stubs: {
          BaseDialog: {
            props: ['show'],
            template: '<section v-if="show"><slot /><slot name="footer" /></section>'
          },
          LoadingSpinner: true,
          ModelDistributionChart: true,
          GroupDistributionChart: GroupDistributionChartStub,
          EndpointDistributionChart: true,
          Icon: true
        }
      }
    })

    await wrapper.setProps({ show: true })
    await flushPromises()

    const groupChart = wrapper.findComponent({ name: 'GroupDistributionChart' })

    expect(getStats).toHaveBeenCalledWith(1, 30)
    expect(groupChart.props('groupStats')).toEqual(groups)
    expect(groupChart.props('loading')).toBe(false)
    expect(groupChart.props('enableBreakdown')).toBe(false)
  })
})

function makeStats(withUpstreamErrors: boolean): AccountUsageStatsResponse {
  const errors = (value: number) => (withUpstreamErrors ? { upstream_errors: value } : {})
  return {
    history: [
      { date: '2026-11-10', label: '11/10', requests: 5, tokens: 100, cost: 1, actual_cost: 1, user_cost: 1, ...errors(0) },
      { date: '2026-11-11', label: '11/11', requests: 0, tokens: 0, cost: 0, actual_cost: 0, user_cost: 0, ...errors(4) },
      { date: '2026-11-12', label: '11/12', requests: 3, tokens: 50, cost: 1, actual_cost: 1, user_cost: 1, ...errors(2) }
    ],
    summary: {
      days: 30,
      actual_days_used: 2,
      total_cost: 2,
      total_user_cost: 2,
      total_standard_cost: 2,
      total_requests: 8,
      total_tokens: 150,
      avg_daily_cost: 1,
      avg_daily_user_cost: 1,
      avg_daily_requests: 4,
      avg_daily_tokens: 75,
      avg_duration_ms: 100,
      ...(withUpstreamErrors ? { total_upstream_errors: 6, today_upstream_errors: 2 } : {}),
      today: { date: '2026-11-12', cost: 1, user_cost: 1, requests: 3, tokens: 50 },
      highest_cost_day: null,
      highest_request_day: null
    },
    models: [],
    endpoints: [],
    upstream_endpoints: []
  } as AccountUsageStatsResponse
}

const mountUpstreamErrorsModal = async () => {
  const wrapper = mount(AccountStatsModal, {
    props: { show: false, account: { id: 1, name: 'acc', status: 'active' } as Account },
    global: {
      stubs: {
        BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' },
        ModelDistributionChart: true,
        GroupDistributionChart: GroupDistributionChartStub,
        EndpointDistributionChart: true,
        LoadingSpinner: true,
        Icon: true
      }
    }
  })
  await wrapper.setProps({ show: true })
  await flushPromises()
  return wrapper
}

describe('AccountStatsModal upstream errors', () => {
  beforeEach(() => {
    getStats.mockReset()
  })

  it('adds an upstream error trend line and summary rows when reported', async () => {
    getStats.mockResolvedValue(makeStats(true))
    const wrapper = await mountUpstreamErrorsModal()

    const chartData = JSON.parse(wrapper.get('.chart-data').text()) as {
      datasets: Array<{ label: string; data: number[]; yAxisID: string }>
    }
    const errorDataset = chartData.datasets.find((d) => d.label === 'admin.accounts.stats.upstreamErrors')
    expect(errorDataset).toBeDefined()
    expect(errorDataset!.data).toEqual([0, 4, 2])
    expect(errorDataset!.yAxisID).toBe('y1')

    expect(wrapper.get('[data-testid="today-upstream-errors"]').text()).toContain('2')
    expect(wrapper.get('[data-testid="total-upstream-errors"]').text()).toContain('6')
  })

  it('hides upstream errors when the backend omits them', async () => {
    getStats.mockResolvedValue(makeStats(false))
    const wrapper = await mountUpstreamErrorsModal()

    const chartData = JSON.parse(wrapper.get('.chart-data').text()) as {
      datasets: Array<{ label: string }>
    }
    expect(chartData.datasets.map((d) => d.label)).not.toContain('admin.accounts.stats.upstreamErrors')
    expect(wrapper.find('[data-testid="today-upstream-errors"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="total-upstream-errors"]').exists()).toBe(false)
  })
})
