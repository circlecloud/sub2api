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
  Line: { template: '<div />' }
}))

const account = {
  id: 1,
  name: 'account',
  platform: 'anthropic',
  type: 'oauth',
  status: 'active'
} as Account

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

function makeStats(): AccountUsageStatsResponse {
  return {
    history: [
      {
        date: '2026-08-30',
        label: '08-30',
        requests: 3,
        tokens: 1200,
        cost: 34.56,
        actual_cost: 12.34,
        user_cost: 0
      }
    ],
    summary: {
      days: 30,
      actual_days_used: 1,
      total_cost: 12.34,
      total_user_cost: 0,
      total_standard_cost: 56.78,
      total_requests: 3,
      total_tokens: 1200,
      avg_daily_cost: 12.34,
      avg_daily_user_cost: 0,
      avg_daily_requests: 3,
      avg_daily_tokens: 1200,
      avg_duration_ms: 100,
      today: {
        date: '2026-08-30',
        cost: 12.34,
        user_cost: 0,
        requests: 3,
        tokens: 1200
      },
      highest_cost_day: {
        date: '2026-08-30',
        label: '08-30',
        cost: 12.34,
        user_cost: 0,
        requests: 3
      },
      highest_request_day: {
        date: '2026-08-30',
        label: '08-30',
        requests: 3,
        cost: 12.34,
        user_cost: 0
      }
    },
    models: [],
    groups: [
      {
        group_id: 7,
        group_name: 'group-seven',
        requests: 3,
        total_tokens: 1200,
        cost: 34.56,
        actual_cost: 12.34,
        account_cost: 12.34
      }
    ],
    endpoints: [],
    upstream_endpoints: []
  }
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

describe('AccountStatsModal', () => {
  it('传递服务端完整范围与账号费用口径', async () => {
    getStats.mockResolvedValue({ ...makeStats(), ...range })
    const wrapper = mountModal()
    await flushPromises()
    expect(wrapper.getComponent(GroupDistributionChartStub).props()).toMatchObject({
      enableBreakdown: true, startDate: range.start_date, endDate: range.end_date,
      filters: { account_id: 1, timezone: range.timezone, cost_scope: 'account' }
    })
  })

  it.each(['start_date', 'end_date', 'timezone'] as const)('缺少 %s 时禁止下钻', async (field) => {
    getStats.mockResolvedValue({ ...makeStats(), ...range, [field]: undefined })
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
    if (settle === 'resolve') old.resolve({ ...makeStats(), ...range })
    else old.reject(new Error('stale'))
    await flushPromises()
    expect(wrapper.findComponent(GroupDistributionChartStub).exists()).toBe(false)
    current.resolve({ ...makeStats(), ...range, groups: [] })
    await flushPromises()
    expect(wrapper.getComponent(GroupDistributionChartStub).props('filters').account_id).toBe(2)
    expect(wrapper.getComponent(GroupDistributionChartStub).props('groupStats')).toEqual([])
  })

  it('已加载账号切换立即清除旧图表，晚到的重载不覆盖新账号', async () => {
    getStats.mockResolvedValueOnce({ ...makeStats(), ...range })
    const wrapper = mountModal()
    await flushPromises()
    const old = deferred()
    const current = deferred()
    getStats.mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise)
    void (wrapper.vm as any).$.setupState.loadStats()
    await wrapper.setProps({ account: { ...account, id: 2 } })
    expect(wrapper.findComponent(GroupDistributionChartStub).exists()).toBe(false)
    current.resolve({ ...makeStats(), ...range, groups: [] })
    await flushPromises()
    old.resolve({ ...makeStats(), ...range })
    await flushPromises()
    expect(wrapper.getComponent(GroupDistributionChartStub).props('groupStats')).toEqual([])
    expect(wrapper.getComponent(GroupDistributionChartStub).props('filters').account_id).toBe(2)
  })

  it('重载清除旧图表且关闭后旧响应不能恢复统计', async () => {
    getStats.mockResolvedValueOnce({ ...makeStats(), ...range })
    const wrapper = mountModal()
    await flushPromises()
    const pending = deferred()
    getStats.mockReturnValueOnce(pending.promise)
    void (wrapper.vm as any).$.setupState.loadStats()
    await flushPromises()
    expect(wrapper.findComponent(GroupDistributionChartStub).exists()).toBe(false)
    await wrapper.setProps({ show: false })
    pending.resolve({ ...makeStats(), ...range })
    await flushPromises()
    expect(wrapper.findComponent(GroupDistributionChartStub).exists()).toBe(false)
  })

  beforeEach(() => {
    getStats.mockReset()
  })

  it('原样展示为 0 的 user_cost，不回退到 cost、standard_cost 或汇总值', async () => {
    getStats.mockResolvedValue(makeStats())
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

    const cards = wrapper.findAll('.card')
    const totalCard = cards.find((card) => card.text().includes('admin.accounts.stats.totalCost'))
    const averageCard = cards.find((card) => card.text().includes('admin.accounts.stats.avgDailyCost'))
    const todayCard = cards.find((card) => card.text().includes('admin.accounts.stats.todayOverview'))
    const todayUserCost = todayCard
      ?.findAll('div.flex.items-center.justify-between')
      .find((row) => row.text().includes('usage.userBilled'))

    const groupChart = wrapper.findComponent({ name: 'GroupDistributionChart' })

    expect(getStats).toHaveBeenCalledWith(1, 30)
    expect(groupChart.props('groupStats')).toEqual(makeStats().groups)
    expect(groupChart.props('loading')).toBe(false)
    expect(groupChart.props('enableBreakdown')).toBe(false)
    expect(totalCard?.text()).toContain('usage.userBilled: $0.0000')
    expect(totalCard?.text()).toContain('admin.accounts.stats.standardCost: $56.78')
    expect(averageCard?.text()).toContain('usage.userBilled: $0.0000')
    expect(todayUserCost?.text()).toBe('usage.userBilled$0.0000')
    expect(todayUserCost?.text()).not.toContain('12.34')
    expect(todayUserCost?.text()).not.toContain('56.78')
  })
})
