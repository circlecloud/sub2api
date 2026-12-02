import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import GroupDistributionChart from '../GroupDistributionChart.vue'

const { getSummaryAPIKeys, getUserBreakdown } = vi.hoisted(() => ({
  getSummaryAPIKeys: vi.fn(),
  getUserBreakdown: vi.fn(),
}))

const deferred = <T>() => {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((resolvePromise) => {
    resolve = resolvePromise
  })
  return { promise, resolve }
}

const messages: Record<string, string> = {
  'admin.dashboard.groupDistribution': 'Group Distribution',
  'admin.dashboard.group': 'Group',
  'admin.dashboard.requestGroup': 'Request Group',
  'admin.dashboard.billingGroup': 'Billing Group',
  'admin.dashboard.noGroup': 'No Group',
  'admin.dashboard.requests': 'Requests',
  'admin.dashboard.metricRequests': 'By Requests',
  'admin.dashboard.tokens': 'Tokens',
  'admin.dashboard.actual': 'Actual',
  'admin.dashboard.accountCost': 'Account Cost',
  'admin.dashboard.standard': 'Standard',
  'admin.dashboard.metricTokens': 'By Tokens',
  'admin.dashboard.metricActualCost': 'By Actual Cost',
  'admin.dashboard.noDataAvailable': 'No data available',
  'usage.apiKeyName': 'API Key Name',
  'usage.apiKeyBreakdownTruncated': 'Breakdown truncated',
}

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => messages[key] ?? key,
    }),
  }
})

vi.mock('vue-chartjs', () => ({
  Doughnut: {
    props: ['data'],
    template: '<div class="chart-data">{{ JSON.stringify(data) }}</div>',
  },
}))

vi.mock('@/api/usage', () => ({ getSummaryAPIKeys }))
vi.mock('@/api/admin/dashboard', () => ({ getUserBreakdown }))

describe('GroupDistributionChart', () => {
  beforeEach(() => {
    getSummaryAPIKeys.mockReset()
    getUserBreakdown.mockReset()
  })

  const groupStats = [
    {
      group_id: 1,
      group_name: 'group-a',
      requests: 9,
      total_tokens: 1200,
      cost: 1.8,
      actual_cost: 0.1,
    },
    {
      group_id: 2,
      group_name: 'group-b',
      requests: 4,
      total_tokens: 600,
      cost: 0.7,
      actual_cost: 0.9,
    },
  ]

  it('默认隐藏来源开关并保留账户弹窗请求分组下钻参数', async () => {
    getUserBreakdown.mockResolvedValue({ users: [] })
    const wrapper = mount(GroupDistributionChart, { props: { groupStats } })
    expect(wrapper.props('source')).toBe('request')
    expect(wrapper.find('button[aria-pressed]').exists()).toBe(false)
    await wrapper.get('tbody tr').trigger('click')
    await flushPromises()
    expect(getUserBreakdown).toHaveBeenCalledWith(expect.objectContaining({ group_id: 1, group_source: 'request' }))
    expect(getUserBreakdown.mock.calls[0]![0]).not.toHaveProperty('group_dimension_id')
  })

  it('来源 Tag 默认请求分组，支持独立 emit 和 aria-pressed 状态', async () => {
    const wrapper = mount(GroupDistributionChart, {
      props: { groupStats, showSourceToggle: true, showMetricToggle: true },
    })
    const [request, billing] = wrapper.findAll('button[aria-pressed]')
    expect(request!.text()).toBe('Request Group')
    expect(billing!.text()).toBe('Billing Group')
    expect(request!.attributes('type')).toBe('button')
    expect(request!.attributes('aria-pressed')).toBe('true')
    expect(billing!.attributes('aria-pressed')).toBe('false')
    const header = wrapper.get('.distribution-header')
    expect(header.classes()).toContain('grid')
    expect(header.get('h3').classes()).toContain('whitespace-nowrap')
    expect(header.get('.distribution-source').classes()).toContain('distribution-toggle')
    expect(header.get('.distribution-metric').classes()).toContain('distribution-toggle')
    expect(header.findAll('button')).toHaveLength(5)
    await billing!.trigger('click')
    expect(wrapper.emitted('update:source')).toEqual([['billing']])
    expect(wrapper.emitted('update:metric')).toBeUndefined()
    await wrapper.setProps({ source: 'billing' })
    expect(request!.attributes('aria-pressed')).toBe('false')
    expect(billing!.attributes('aria-pressed')).toBe('true')
    const requestsMetric = wrapper.findAll('button').find(button => button.text() === 'By Requests')!
    await requestsMetric.trigger('click')
    expect(wrapper.emitted('update:metric')).toEqual([['requests']])
    expect(wrapper.props('source')).toBe('billing')
    await request!.trigger('click')
    expect(wrapper.emitted('update:source')).toEqual([['billing'], ['request']])
  })

  it.each([[true, false], [false, true], [false, false]])('头部来源和指标支持独立显示（来源：%s，指标：%s）', (showSourceToggle, showMetricToggle) => {
    const wrapper = mount(GroupDistributionChart, {
      props: { groupStats, showSourceToggle, showMetricToggle },
    })
    expect(wrapper.get('.distribution-header h3').text()).toBe('Group Distribution')
    expect(wrapper.find('.distribution-source').exists()).toBe(showSourceToggle)
    expect(wrapper.find('.distribution-metric').exists()).toBe(showMetricToggle)
  })

  it.each(['users', 'api_keys'] as const)('计费分组 %s 下钻使用独立维度且保留原筛选', async (breakdownMode) => {
    getUserBreakdown.mockResolvedValue({ users: [] })
    getSummaryAPIKeys.mockResolvedValue({ items: [], truncated: false })
    const filters = Object.freeze({ group_id: 7, subscription_group_id: 12, api_key_id: 3, billing_type: 1 })
    const wrapper = mount(GroupDistributionChart, {
      props: { groupStats, source: 'billing', showSourceToggle: true, breakdownMode, filters },
    })
    await wrapper.get('tbody tr').trigger('click')
    await flushPromises()
    const api = breakdownMode === 'users' ? getUserBreakdown : getSummaryAPIKeys
    expect(api).toHaveBeenCalledWith(expect.objectContaining({
      group_source: 'billing', group_dimension_id: 1,
      group_id: 7, subscription_group_id: 12, api_key_id: 3, billing_type: 1,
    }))
    expect(filters).toEqual({ group_id: 7, subscription_group_id: 12, api_key_id: 3, billing_type: 1 })
  })

  it('管理员分组下钻完整透传父过滤条件并独立限定点选维度', async () => {
    getUserBreakdown.mockResolvedValue({ users: [] })
    const filters = Object.freeze({
      admin_display_cost: true,
      start_date: '2026-08-01', end_date: '2026-08-02',
      user_id: 2, api_key_id: 3, account_id: 4, group_id: 0,
      subscription_group_id: 12, billing_type: 1, native_compaction_v2: false,
      model: 'gpt-5', upstream_model_mismatch: true, request_type: 'sync', stream: false,
    })
    const wrapper = mount(GroupDistributionChart, {
      props: {
        groupStats, source: 'billing', showSourceToggle: true, filters,
        startDate: filters.start_date, endDate: filters.end_date,
      },
    })
    await wrapper.get('tbody tr').trigger('click')
    await flushPromises()
    expect(getUserBreakdown).toHaveBeenCalledWith({ ...filters, group_source: 'billing', group_dimension_id: 1 })
    expect(filters.group_id).toBe(0)
    expect(filters).not.toHaveProperty('group_dimension_id')
  })

  it.each(['users', 'api_keys'] as const)('请求分组 %s 下钻默认使用请求来源和独立维度', async (breakdownMode) => {
    getUserBreakdown.mockResolvedValue({ users: [] })
    getSummaryAPIKeys.mockResolvedValue({ items: [], truncated: false })
    const wrapper = mount(GroupDistributionChart, {
      props: { groupStats, showSourceToggle: true, breakdownMode },
    })
    await wrapper.get('tbody tr').trigger('click')
    await flushPromises()
    const api = breakdownMode === 'users' ? getUserBreakdown : getSummaryAPIKeys
    expect(api).toHaveBeenCalledWith(expect.objectContaining({ group_source: 'request', group_dimension_id: 1 }))
    expect(api.mock.calls[0]![0]).not.toHaveProperty('group_id')
  })

  it.each(['users', 'api_keys'] as const)('来源变更关闭 %s 下钻并忽略旧响应', async (breakdownMode) => {
    const pending = deferred<any>()
    const api = breakdownMode === 'users' ? getUserBreakdown : getSummaryAPIKeys
    api.mockReturnValueOnce(pending.promise)
    const wrapper = mount(GroupDistributionChart, {
      props: { groupStats, showSourceToggle: true, breakdownMode },
    })
    await wrapper.get('tbody tr').trigger('click')
    await wrapper.setProps({ source: 'billing' })
    pending.resolve({ users: [{ email: 'stale-user' }], items: [{ api_key_name: 'stale-key' }], truncated: false })
    await flushPromises()
    const state = (wrapper.vm as any).$.setupState
    expect(state.expandedKey).toBeNull()
    expect(state.breakdownLoading).toBe(false)
    expect(state.breakdownItems).toEqual([])
    expect(state.apiKeyBreakdownItems).toEqual([])
    expect(wrapper.text()).not.toContain('stale-user')
    expect(wrapper.text()).not.toContain('stale-key')
  })

  it.each(['users', 'api_keys'] as const)('计费分组 %s 支持 0 桶下钻并区分未命名正 ID', async (breakdownMode) => {
    getUserBreakdown.mockResolvedValue({ users: [] })
    getSummaryAPIKeys.mockResolvedValue({ items: [], truncated: false })
    const wrapper = mount(GroupDistributionChart, {
      props: {
        groupStats: [{ ...groupStats[0]!, group_id: 0, group_name: '' }, { ...groupStats[1]!, group_name: '' }],
        showSourceToggle: true, source: 'billing', breakdownMode,
      },
    })
    expect(wrapper.get('tbody tr').text()).toContain('No Group')
    expect(wrapper.text()).toContain('#2')
    expect(JSON.parse(wrapper.get('.chart-data').text()).labels).toEqual(['No Group', '#2'])
    await wrapper.get('tbody tr').trigger('click')
    await flushPromises()
    const api = breakdownMode === 'users' ? getUserBreakdown : getSummaryAPIKeys
    expect(api).toHaveBeenCalledWith(expect.objectContaining({ group_source: 'billing', group_dimension_id: 0 }))
  })

  it('管理员分组列表将零倍率产生的零成本显示为两位小数', () => {
    const wrapper = mount(GroupDistributionChart, {
      props: {
        compactZeroGroupCost: true,
        groupStats: [{ ...groupStats[0]!, actual_cost: 0, account_cost: 0, cost: 0 }],
      },
    })
    expect(wrapper.findAll('tbody tr')[0]!.findAll('td').slice(3).map(cell => cell.text()))
      .toEqual(['$0.00', '$0.00', '$0.00'])
  })

  it('未启用时保留共享组件零成本的原有精度', () => {
    const wrapper = mount(GroupDistributionChart, {
      props: { groupStats: [{ ...groupStats[0]!, actual_cost: 0, account_cost: 0, cost: 0 }] },
    })
    expect(wrapper.findAll('tbody tr')[0]!.findAll('td').slice(3).map(cell => cell.text()))
      .toEqual(['$0.0000', '$0.0000', '$0.0000'])
  })

  it.each([
    [0.00001, '$0.0000'],
    [0.00123, '$0.0012'],
    [0.12345, '$0.123'],
    [1.2345, '$1.23'],
    [1234.5, '$1.23K'],
  ])('保留非零成本 %s 的显示精度', (cost, expected) => {
    const wrapper = mount(GroupDistributionChart, {
      props: {
        compactZeroGroupCost: true,
        groupStats: [{ ...groupStats[0]!, actual_cost: cost, account_cost: cost, cost }],
      },
    })
    expect(wrapper.findAll('tbody tr')[0]!.findAll('td').slice(3).map(cell => cell.text()))
      .toEqual([expected, expected, expected])
  })

  it('透传账号、服务端日期时区和账号费用口径', async () => {
    getUserBreakdown.mockResolvedValue({ users: [] })
    const wrapper = mount(GroupDistributionChart, {
      props: { groupStats, startDate: '2026-08-01', endDate: '2026-08-30',
        filters: { account_id: 42, timezone: 'America/New_York', cost_scope: 'account' } }
    })
    await wrapper.find('tbody tr').trigger('click')
    await flushPromises()
    expect(getUserBreakdown).toHaveBeenCalledWith({
      group_id: 1, account_id: 42, start_date: '2026-08-01', end_date: '2026-08-30',
      timezone: 'America/New_York', cost_scope: 'account', group_source: 'request'
    })
    expect(getSummaryAPIKeys).not.toHaveBeenCalled()
  })

  it.each(['collapse', 'row', 'filters'] as const)('用户下钻 %s 后忽略旧响应', async (change) => {
    const old = deferred<any>()
    const current = deferred<any>()
    getUserBreakdown.mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise)
    const wrapper = mount(GroupDistributionChart, {
      props: { groupStats, filters: { account_id: 1 } },
      global: { stubs: { UserBreakdownSubTable: {
        props: ['items', 'loading'], template: '<div class="users">{{ JSON.stringify(items) }} {{ loading }}</div>'
      } } }
    })
    await wrapper.find('tbody tr').trigger('click')
    if (change === 'filters') await wrapper.setProps({ filters: { account_id: 2 } })
    else await wrapper.findAll('table.distribution-table > tbody > tr')[change === 'row' ? 2 : 0].trigger('click')
    old.resolve({ users: [{ email: 'stale-user' }] })
    await flushPromises()
    expect(wrapper.text()).not.toContain('stale-user')
    if (change === 'row') {
      expect((wrapper.vm as any).$.setupState.breakdownLoading).toBe(true)
      current.resolve({ users: [{ email: 'current-user' }] })
      await flushPromises()
      expect((wrapper.vm as any).$.setupState.breakdownItems).toEqual([{ email: 'current-user' }])
    } else {
      expect((wrapper.vm as any).$.setupState.expandedKey).toBeNull()
      expect((wrapper.vm as any).$.setupState.breakdownItems).toEqual([])
    }
  })

  it('uses total_tokens and token ordering by default', () => {
    const wrapper = mount(GroupDistributionChart, {
      props: {
        groupStats,
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    expect(chartData.labels).toEqual(['group-a', 'group-b'])
    expect(chartData.datasets[0].data).toEqual([1200, 600])

    const rows = wrapper.findAll('tbody tr')
    expect(rows[0].text()).toContain('group-a')
    expect(rows[1].text()).toContain('group-b')

    const options = (wrapper.vm as any).$?.setupState.doughnutOptions
    const label = options.plugins.tooltip.callbacks.label({
      label: 'group-a',
      raw: 1200,
      dataset: { data: [1200, 600] },
    })
    expect(label).toBe('group-a: 1.20K (66.7%)')
  })

  it('uses actual_cost and reorders rows in actual cost mode', () => {
    const wrapper = mount(GroupDistributionChart, {
      props: {
        groupStats,
        metric: 'actual_cost',
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    expect(chartData.labels).toEqual(['group-b', 'group-a'])
    expect(chartData.datasets[0].data).toEqual([0.9, 0.1])

    const rows = wrapper.findAll('tbody tr')
    expect(rows[0].text()).toContain('group-b')
    expect(rows[1].text()).toContain('group-a')

    const options = (wrapper.vm as any).$?.setupState.doughnutOptions
    const label = options.plugins.tooltip.callbacks.label({
      label: 'group-b',
      raw: 0.9,
      dataset: { data: [0.9, 0.1] },
    })
    expect(label).toBe('group-b: $0.900 (90.0%)')
  })

  it('uses requests and request ordering in request mode', () => {
    const wrapper = mount(GroupDistributionChart, {
      props: { groupStats, metric: 'requests' },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    expect(chartData.labels).toEqual(['group-a', 'group-b'])
    expect(chartData.datasets[0].data).toEqual([9, 4])
  })

  it('emits all three metric choices from the chart toggle', async () => {
    const wrapper = mount(GroupDistributionChart, {
      props: { groupStats, showMetricToggle: true },
    })

    const buttons = wrapper.findAll('button')
    await buttons.find((button) => button.text() === 'By Tokens')!.trigger('click')
    await buttons.find((button) => button.text() === 'By Requests')!.trigger('click')
    await buttons.find((button) => button.text() === 'By Actual Cost')!.trigger('click')

    expect(wrapper.emitted('update:metric')).toEqual([
      ['tokens'],
      ['requests'],
      ['actual_cost'],
    ])
  })

  it('aligns the five-column user API-key breakdown and shows standard cost last', async () => {
    getSummaryAPIKeys.mockResolvedValue({
      items: [
        { group_id: 1, group_name: 'group-a', api_key_id: 1, api_key_name: 'user-key', requests: 2, total_tokens: 200, cost: 0.456, actual_cost: 0.123 },
      ],
      total: { requests: 2, total_tokens: 200, actual_cost: 0.123 },
      truncated: false,
    })
    const wrapper = mount(GroupDistributionChart, {
      props: {
        groupStats,
        showAccountCost: false,
        breakdownMode: 'api_keys',
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const outerTable = wrapper.get('table.distribution-table')
    await wrapper.find('tbody tr').trigger('click')
    await flushPromises()

    const outerRows = Array.from((outerTable.element as HTMLTableElement).tBodies[0].rows)
    const breakdownRow = wrapper.get('.api-key-breakdown-row')
    const breakdownCells = breakdownRow.findAll('td')

    expect(wrapper.text()).not.toContain('Account Cost')
    expect(outerTable.findAll('thead th')).toHaveLength(5)
    expect(outerRows[0].cells).toHaveLength(5)
    expect(outerRows[1].cells).toHaveLength(5)
    expect(breakdownCells).toHaveLength(5)
    expect(breakdownCells[4].text()).toBe('$0.456')
    expect(breakdownCells[4].classes()).toEqual(expect.arrayContaining(['text-right', 'text-gray-400', 'dark:text-gray-500']))
    expect(outerTable.classes()).toEqual(expect.arrayContaining(['w-max', 'table-auto', 'whitespace-nowrap']))
    expect(outerTable.element.parentElement?.classList).toContain('overflow-auto')
    expect(outerTable.findAll('tbody tr')[0].findAll('td').slice(1).every((cell) => cell.classes().includes('whitespace-nowrap'))).toBe(true)
    expect(breakdownRow.element.parentElement).toBe(outerTable.element.querySelector('tbody'))
    expect(outerTable.find('colgroup').exists()).toBe(false)
  })

  it.each([true, false])('keeps long names and large values in shared scrollable columns (account cost: %s)', async (showAccountCost) => {
    const groupName = '完整展示的分组名称-with-a-very-long-unbroken-suffix'
    const keyName = '完整展示的 API Key 名称-with-an-even-longer-unbroken-suffix'
    getSummaryAPIKeys.mockResolvedValue({
      items: [{ group_id: 1, group_name: groupName, api_key_id: 1, api_key_name: keyName, requests: 987654321, total_tokens: 1234567890, cost: 123456, actual_cost: 987654 }],
      truncated: false,
    })
    const wrapper = mount(GroupDistributionChart, {
      props: {
        groupStats: [{ ...groupStats[0], group_name: groupName, requests: 987654321, total_tokens: 1234567890, cost: 123456, actual_cost: 987654, account_cost: 654321 }],
        showAccountCost,
        breakdownMode: 'api_keys',
      },
      attrs: { style: 'width: 320px' },
    })
    const table = wrapper.get('.distribution-table')
    expect(wrapper.classes()).toContain('min-w-0')
    expect(table.element.parentElement?.classList.contains('overflow-auto')).toBe(true)
    expect(table.element.parentElement?.classList.contains('min-w-0')).toBe(true)
    expect(table.classes()).toEqual(expect.arrayContaining([
      'w-max', 'table-auto', 'whitespace-nowrap', '[&>thead>tr>th]:min-w-16',
      '[&>thead>tr>th:not(:first-child)]:pl-4', '[&>tbody>tr>td:not(:first-child)]:pl-4',
    ]))
    expect(table.classes()).not.toContain('table-fixed')
    await table.get('tbody tr').trigger('click')
    await flushPromises()

    const rows = table.findAll('tbody > tr')
    expect(rows).toHaveLength(2)
    for (const [index, name] of [groupName, keyName].entries()) {
      const cells = rows[index].findAll('td')
      expect(cells).toHaveLength(showAccountCost ? 6 : 5)
      expect(cells[0].text()).toBe(name)
      expect(cells[0].attributes('title')).toBe(name)
      expect(cells[0].classes()).toContain('whitespace-nowrap')
      expect(cells[0].classes()).not.toContain('truncate')
      expect(cells[1].text()).toBe((987654321).toLocaleString())
      expect(cells[2].text()).toBe('1.23B')
      expect(cells[3].text()).toBe('$987.65K')
    }
    expect(table.findAll('table')).toHaveLength(0)
  })

  it('lazily expands API keys with current filters and sorts by metric', async () => {
    getSummaryAPIKeys.mockResolvedValue({
      items: [
        { group_id: 1, group_name: 'group-a', api_key_id: 1, api_key_name: 'key-low', requests: 2, total_tokens: 200, cost: 0.4, actual_cost: 0.1 },
        { group_id: 1, group_name: 'group-a', api_key_id: 2, api_key_name: 'key-high', requests: 8, total_tokens: 100, cost: 0.8, actual_cost: 0.2 },
      ],
      total: { requests: 10, total_tokens: 300, actual_cost: 0.3 },
      truncated: false,
    })
    const wrapper = mount(GroupDistributionChart, {
      props: {
        groupStats,
        metric: 'requests',
        breakdownMode: 'api_keys',
        startDate: '2026-08-01',
        endDate: '2026-08-02',
        granularity: 'hour',
        filters: { model: 'gpt-5', request_type: 'sync', timezone: 'UTC' },
      },
    })

    await wrapper.find('tbody tr').trigger('click')
    await flushPromises()

    expect(getSummaryAPIKeys).toHaveBeenCalledWith(expect.objectContaining({
      start_date: '2026-08-01',
      end_date: '2026-08-02',
      granularity: 'hour',
      group_id: 1,
      model: 'gpt-5',
      request_type: 'sync',
      timezone: 'UTC',
    }))
    const text = wrapper.text()
    expect(text.indexOf('key-high')).toBeLessThan(text.indexOf('key-low'))

    const outerTable = wrapper.get('table.distribution-table')
    const breakdown = wrapper.get('.api-key-breakdown-row')
    expect(breakdown.classes()).toEqual(expect.arrayContaining(['bg-gray-50/50', 'dark:bg-dark-700/30']))
    const breakdownCells = breakdown.findAll('td')
    expect(breakdownCells).toHaveLength(6)
    expect(breakdownCells[0].classes()).toEqual(expect.arrayContaining(['py-1', 'pl-6']))
    expect(breakdownCells[4].text()).toBe('')
    expect(breakdownCells[5].text()).toBe('$0.800')
    expect(breakdown.element.parentElement).toBe(outerTable.element.querySelector('tbody'))
    expect(outerTable.classes()).toEqual(expect.arrayContaining(['w-max', 'table-auto', 'border-collapse', 'whitespace-nowrap']))
    expect(outerTable.element.parentElement?.classList).toContain('overflow-auto')
    expect(outerTable.findAll('tbody tr')[0].findAll('td').slice(1).every((cell) => cell.classes().includes('whitespace-nowrap'))).toBe(true)
    expect(outerTable.find('colgroup').exists()).toBe(false)

    const requestCells = wrapper.findAll('td.font-semibold')
    expect(requestCells.some((cell) => cell.text() === '8')).toBe(true)

    await wrapper.setProps({ metric: 'tokens' })
    expect(getSummaryAPIKeys).toHaveBeenCalledTimes(1)
    const tokenText = wrapper.text()
    expect(tokenText.indexOf('key-low')).toBeLessThan(tokenText.indexOf('key-high'))
    const tokenCells = wrapper.findAll('td.font-semibold')
    expect(tokenCells.some((cell) => cell.text() === '200')).toBe(true)
  })

  it('passes explicit group_id=0 when expanding ungrouped API-key usage', async () => {
    getSummaryAPIKeys.mockResolvedValue({
      items: [],
      total: { requests: 0, total_tokens: 0, actual_cost: 0 },
      truncated: false,
    })
    const wrapper = mount(GroupDistributionChart, {
      props: {
        groupStats: [{ ...groupStats[0], group_id: 0, group_name: '' }],
        breakdownMode: 'api_keys',
      },
    })

    await wrapper.find('tbody tr').trigger('click')
    await flushPromises()

    expect(getSummaryAPIKeys).toHaveBeenCalledWith(expect.objectContaining({ group_id: 0 }))
  })

  it('invalidates an API-key breakdown when filters change before it resolves', async () => {
    const pending = deferred<any>()
    getSummaryAPIKeys.mockReturnValueOnce(pending.promise)
    const wrapper = mount(GroupDistributionChart, {
      props: {
        groupStats,
        breakdownMode: 'api_keys',
        filters: { model: 'old-model' },
      },
    })

    await wrapper.find('tbody tr').trigger('click')
    await wrapper.setProps({ filters: { model: 'new-model' } })
    pending.resolve({
      items: [{ group_id: 1, group_name: 'group-a', api_key_id: 1, api_key_name: 'stale-key', requests: 1, total_tokens: 1, cost: 0.2, actual_cost: 0.1 }],
      total: { requests: 1, total_tokens: 1, actual_cost: 0.1 },
      truncated: false,
    })
    await flushPromises()

    expect(wrapper.text()).not.toContain('stale-key')
    expect(wrapper.findAll('tbody > tr')).toHaveLength(2)
  })

  it('keeps only the latest admin user breakdown during rapid group switching', async () => {
    const first = deferred<any>()
    const second = deferred<any>()
    getUserBreakdown.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    const wrapper = mount(GroupDistributionChart, {
      props: {
        groupStats,
        breakdownMode: 'users',
      },
    })

    await wrapper.findAll('tbody > tr')[0].trigger('click')
    const groupBRow = wrapper.findAll('tbody > tr').find((row) => row.text().includes('group-b'))
    await groupBRow!.trigger('click')

    second.resolve({
      users: [{ user_id: 2, email: 'latest@example.com', requests: 2, input_tokens: 1, output_tokens: 1, cache_tokens: 0, total_tokens: 2, cost: 0.2, actual_cost: 0.2, account_cost: 0.1 }],
    })
    await flushPromises()
    first.resolve({
      users: [{ user_id: 1, email: 'stale@example.com', requests: 1, input_tokens: 1, output_tokens: 0, cache_tokens: 0, total_tokens: 1, cost: 0.1, actual_cost: 0.1, account_cost: 0.05 }],
    })
    await flushPromises()

    expect(wrapper.text()).toContain('latest@example.com')
    expect(wrapper.text()).not.toContain('stale@example.com')
  })
})
