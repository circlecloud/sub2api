import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'

import ModelDistributionChart from '../ModelDistributionChart.vue'

const messages: Record<string, string> = {
  'admin.dashboard.modelDistribution': 'Model Distribution',
  'usage.requestedModel': 'Requested',
  'usage.upstreamModel': 'Upstream',
  'usage.mapping': 'Mapping',
  'admin.dashboard.spendingRankingTitle': 'User Spending Ranking',
  'admin.dashboard.viewModelDistribution': 'Model Distribution',
  'admin.dashboard.viewSpendingRanking': 'User Spending Ranking',
  'admin.dashboard.spendingRankingUser': 'User',
  'admin.dashboard.spendingRankingRequests': 'Requests',
  'admin.dashboard.spendingRankingTokens': 'Tokens',
  'admin.dashboard.spendingRankingSpend': 'Spend',
  'admin.dashboard.spendingRankingOther': 'Others',
  'admin.dashboard.model': 'Model',
  'admin.dashboard.requests': 'Requests',
  'admin.dashboard.metricRequests': 'By Requests',
  'admin.dashboard.tokens': 'Tokens',
  'admin.dashboard.actual': 'Actual',
  'admin.dashboard.accountCost': 'Account Cost',
  'admin.dashboard.standard': 'Standard',
  'admin.dashboard.metricTokens': 'By Tokens',
  'admin.dashboard.metricActualCost': 'By Actual Cost',
  'admin.dashboard.noDataAvailable': 'No data available',
  'admin.redeem.userPrefix': 'User #{id}',
}

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => {
        const message = messages[key] ?? key
        return params
          ? message.replace(/\{(\w+)\}/g, (_, name: string) => String(params[name]))
          : message
      },
    }),
  }
})

vi.mock('vue-chartjs', () => ({
  Doughnut: {
    props: ['data'],
    template: '<div class="chart-data">{{ JSON.stringify(data) }}</div>',
  },
}))

vi.mock('@/api/admin/dashboard', () => ({
  getUserBreakdown: vi.fn().mockResolvedValue({ users: [] }),
}))

describe('ModelDistributionChart', () => {
  const modelStats = [
    {
      model: 'model-a',
      requests: 8,
      input_tokens: 100,
      output_tokens: 50,
      cache_creation_tokens: 0,
      cache_read_tokens: 0,
      total_tokens: 1000,
      cost: 1.5,
      actual_cost: 0.2,
    },
    {
      model: 'model-b',
      requests: 3,
      input_tokens: 40,
      output_tokens: 20,
      cache_creation_tokens: 0,
      cache_read_tokens: 0,
      total_tokens: 500,
      cost: 0.5,
      actual_cost: 1.4,
    },
  ]

  it('uses total_tokens and token ordering by default', () => {
    const wrapper = mount(ModelDistributionChart, {
      props: {
        modelStats,
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    expect(chartData.labels).toEqual(['model-a', 'model-b'])
    expect(chartData.datasets[0].data).toEqual([1000, 500])

    const rows = wrapper.findAll('tbody tr')
    expect(rows[0].text()).toContain('model-a')
    expect(rows[1].text()).toContain('model-b')

    const options = (wrapper.vm as any).$?.setupState.doughnutOptions
    const label = options.plugins.tooltip.callbacks.label({
      label: 'model-a',
      raw: 1000,
      dataset: { data: [1000, 500] },
    })
    expect(label).toBe('model-a: 1.00K (66.7%)')
  })

  it('falls back to request count for token distribution when image-only models have zero tokens', () => {
    const wrapper = mount(ModelDistributionChart, {
      props: {
        modelStats: [
          {
            model: 'gpt-image-2',
            requests: 3,
            input_tokens: 0,
            output_tokens: 0,
            cache_creation_tokens: 0,
            cache_read_tokens: 0,
            total_tokens: 0,
            cost: 0,
            actual_cost: 0.12,
          },
        ],
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    expect(wrapper.text()).toContain('gpt-image-2')
    expect(wrapper.text()).not.toContain('No data available')
    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    expect(chartData.labels).toEqual(['gpt-image-2'])
    expect(chartData.datasets[0].data).toEqual([3])
  })

  it('uses requests and reorders rows in request mode', () => {
    const wrapper = mount(ModelDistributionChart, {
      props: {
        modelStats,
        metric: 'requests',
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    expect(chartData.labels).toEqual(['model-a', 'model-b'])
    expect(chartData.datasets[0].data).toEqual([8, 3])

    const options = (wrapper.vm as any).$?.setupState.doughnutOptions
    const label = options.plugins.tooltip.callbacks.label({
      label: 'model-a',
      raw: 8,
      dataset: { data: [8, 3] },
    })
    expect(label).toBe('model-a: 8 (72.7%)')
  })

  it('emits all three metric choices from the chart toggle', async () => {
    const wrapper = mount(ModelDistributionChart, {
      props: {
        modelStats,
        showMetricToggle: true,
      },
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

  it('keeps source and metric controls in separate header grid slots and emits source changes independently', async () => {
    const wrapper = mount(ModelDistributionChart, {
      props: { modelStats, showSourceToggle: true, showMetricToggle: true },
    })
    const header = wrapper.get('.distribution-header')
    expect(header.classes()).toContain('grid')
    expect(header.get('h3').classes()).toContain('whitespace-nowrap')
    const sourceButtons = header.get('.distribution-source').findAll('button')
    expect(sourceButtons.map(button => button.text())).toEqual(['Requested', 'Upstream', 'Mapping'])
    expect(header.get('.distribution-metric').findAll('button').map(button => button.text())).toEqual([
      'By Tokens', 'By Requests', 'By Actual Cost',
    ])

    for (const button of sourceButtons) await button.trigger('click')
    expect(wrapper.emitted('update:source')).toEqual([['requested'], ['upstream'], ['mapping']])
    expect(wrapper.emitted('update:metric')).toBeUndefined()
    await wrapper.setProps({ source: 'mapping' })
    expect(sourceButtons[2]!.classes()).toContain('bg-white')
    expect(sourceButtons[0]!.classes()).not.toContain('bg-white')
    await header.get('.distribution-metric').findAll('button')[1]!.trigger('click')
    expect(wrapper.emitted('update:metric')).toEqual([['requests']])
    expect(wrapper.props('source')).toBe('mapping')
  })

  it.each([[true, false], [false, true], [false, false]])('keeps optional header controls independent (source: %s, metric: %s)', (showSourceToggle, showMetricToggle) => {
    const wrapper = mount(ModelDistributionChart, {
      props: { modelStats, showSourceToggle, showMetricToggle },
    })
    expect(wrapper.get('.distribution-header h3').text()).toBe('Model Distribution')
    expect(wrapper.find('.distribution-source').exists()).toBe(showSourceToggle)
    expect(wrapper.find('.distribution-metric').exists()).toBe(showMetricToggle)
  })

  it('uses actual_cost and reorders rows in actual cost mode', () => {
    const wrapper = mount(ModelDistributionChart, {
      props: {
        modelStats,
        metric: 'actual_cost',
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    expect(chartData.labels).toEqual(['model-b', 'model-a'])
    expect(chartData.datasets[0].data).toEqual([1.4, 0.2])

    const rows = wrapper.findAll('tbody tr')
    expect(rows[0].text()).toContain('model-b')
    expect(rows[1].text()).toContain('model-a')

    const options = (wrapper.vm as any).$?.setupState.doughnutOptions
    const label = options.plugins.tooltip.callbacks.label({
      label: 'model-b',
      raw: 1.4,
      dataset: { data: [1.4, 0.2] },
    })
    expect(label).toBe('model-b: $1.40 (87.5%)')
  })

  it.each([true, false])('keeps long model names and large values in scrollable columns (account cost: %s)', async (showAccountCost) => {
    const modelName = '完整展示的模型名称-with-a-very-long-unbroken-suffix'
    const wrapper = mount(ModelDistributionChart, {
      props: {
        modelStats: [{ ...modelStats[0], model: modelName, requests: 987654321, total_tokens: 1234567890, cost: 123456, actual_cost: 987654, account_cost: 654321 }],
        showAccountCost,
      },
      global: { stubs: { UserBreakdownSubTable: true } },
    })
    const table = wrapper.get('.distribution-table')
    expect(wrapper.classes()).toContain('min-w-0')
    expect(wrapper.get('.distribution-header').classes()).toContain('grid')
    expect(table.element.parentElement?.classList).toContain('overflow-auto')
    expect(table.element.parentElement?.classList).toContain('min-w-0')
    expect(table.classes()).toEqual(expect.arrayContaining([
      'w-max', 'table-auto', 'border-collapse', 'whitespace-nowrap', '[&>thead>tr>th]:min-w-16',
      '[&>thead>tr>th:not(:first-child)]:pl-4', '[&>tbody>tr>td:not(:first-child)]:pl-4',
    ]))

    const cells = table.get('tbody tr').findAll('td')
    expect(cells[0].attributes('title')).toBe(modelName)
    expect(cells[0].classes()).not.toContain('truncate')
    expect(cells[0].classes()).not.toContain('max-w-[100px]')
    expect(cells.map((cell) => cell.text())).toEqual([
      modelName, (987654321).toLocaleString(), '1.23B', '$987.65K',
      ...(showAccountCost ? ['$654.32K'] : []), '$123.46K',
    ])
    expect(table.findAll('thead th')).toHaveLength(showAccountCost ? 6 : 5)
    expect(table.findAll('thead th').some((header) => header.text() === 'Account Cost')).toBe(showAccountCost)

    await table.get('tbody tr').trigger('click')
    expect(table.get('td[colspan]').attributes('colspan')).toBe(showAccountCost ? '6' : '5')
  })

  it('can hide account cost for user usage stats without account_cost', () => {
    const wrapper = mount(ModelDistributionChart, {
      props: {
        modelStats,
        showAccountCost: false,
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    expect(wrapper.text()).not.toContain('Account Cost')
    expect(wrapper.findAll('thead th')).toHaveLength(5)
    expect(wrapper.findAll('tbody tr')[0].findAll('td')).toHaveLength(5)
  })

  it('uses the dashboard user label policy and renders Others with a dedicated chart color', async () => {
    const wrapper = mount(ModelDistributionChart, {
      props: {
        modelStats: [],
        enableRankingView: true,
        rankingItems: [
          { user_id: 1, email: 'alpha@example.com', username: 'alpha', actual_cost: 12, requests: 10, tokens: 1000 },
          { user_id: 2, email: 'beta@example.com', username: '   ', actual_cost: 8, requests: 6, tokens: 600 },
          { user_id: 3, email: '   ', username: '', actual_cost: 0, requests: 0, tokens: 0 },
        ],
        rankingTotalActualCost: 30,
        rankingTotalRequests: 20,
        rankingTotalTokens: 2000,
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const rankingButton = wrapper.findAll('button').find((button) => button.text() === 'User Spending Ranking')
    expect(rankingButton).toBeTruthy()
    await rankingButton!.trigger('click')

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    expect(chartData.labels).toEqual([
      '#1 alpha',
      '#2 beta@example.com',
      '#3 User #3',
      'Others',
    ])
    expect(chartData.datasets[0].data).toEqual([12, 8, 0, 10])
    expect(chartData.datasets[0].backgroundColor[0]).toBe('#3b82f6')
    expect(chartData.datasets[0].backgroundColor[3]).toBe('#94a3b8')
    expect(chartData.datasets[0].backgroundColor[3]).not.toBe(chartData.datasets[0].backgroundColor[0])

    const rows = wrapper.findAll('tbody tr')
    expect(rows).toHaveLength(4)
    expect(rows[0].text()).toContain('alpha')
    expect(rows[0].text()).not.toContain('alpha@example.com')
    expect(rows[1].text()).toContain('beta@example.com')
    expect(rows[2].text()).toContain('User #3')
    expect(rows[3].text()).toContain('Others')
    expect(rows[3].text()).toContain('4')
    expect(rows[3].text()).toContain('400')
    expect(rows[3].text()).toContain('$10.00')
  })
})
