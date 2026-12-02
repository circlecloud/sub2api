import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'

import TokenUsageTrend from '../TokenUsageTrend.vue'

const messages: Record<string, string> = {
  'admin.dashboard.noDataAvailable': 'No data available',
  'admin.dashboard.metricTokens': 'By Tokens',
  'admin.dashboard.requests': 'Requests',
  'admin.dashboard.metricRequests': 'By Requests',
  'admin.dashboard.metricActualCost': 'By Actual Cost',
  'usage.trend.tokens.title': 'Token Usage Trend',
  'usage.trend.tokens.axis': 'Tokens',
  'usage.trend.tokens.input': 'Input',
  'usage.trend.tokens.output': 'Output',
  'usage.trend.tokens.cacheCreation': 'Cache Creation',
  'usage.trend.tokens.cacheRead': 'Cache Read',
  'usage.trend.tokens.cacheHitRate': 'Cache Hit Rate',
  'usage.trend.requests.title': 'Request Trend',
  'usage.trend.requests.axis': 'Requests',
  'usage.trend.requests.series': 'Requests',
  'usage.trend.actual_cost.title': 'Actual Spend Trend',
  'usage.trend.actual_cost.axis': 'Actual Spend (USD)',
  'usage.trend.actual_cost.series': 'Actual Spend',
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
  Line: {
    props: ['data', 'options'],
    template: '<div class="chart-data">{{ JSON.stringify(data) }}</div>',
  },
}))

describe('TokenUsageTrend', () => {
  it('calculates cache hit rate against all prompt tokens', () => {
    const wrapper = mount(TokenUsageTrend, {
      props: {
        trendData: [
          {
            date: '2026-05-08',
            requests: 1,
            input_tokens: 500,
            output_tokens: 100,
            cache_creation_tokens: 0,
            cache_read_tokens: 1500,
            cost: 0.01,
            actual_cost: 0.005,
          },
        ],
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    const hitRateDataset = chartData.datasets.find(
      (ds: any) => ds.label === 'Cache Hit Rate'
    )
    // Hit rate = 1500 / (500 + 1500 + 0) * 100 = 75%
    expect(hitRateDataset.data[0]).toBe(75)
  })

  it('returns 0 hit rate when all prompt tokens are zero', () => {
    const wrapper = mount(TokenUsageTrend, {
      props: {
        trendData: [
          {
            date: '2026-05-08',
            requests: 0,
            input_tokens: 0,
            output_tokens: 0,
            cache_creation_tokens: 0,
            cache_read_tokens: 0,
            cost: 0,
            actual_cost: 0,
          },
        ],
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    const hitRateDataset = chartData.datasets.find(
      (ds: any) => ds.label === 'Cache Hit Rate'
    )
    expect(hitRateDataset.data[0]).toBe(0)
  })

  it('includes cache_creation_tokens in denominator for Anthropic models', () => {
    const wrapper = mount(TokenUsageTrend, {
      props: {
        trendData: [
          {
            date: '2026-05-08',
            requests: 1,
            input_tokens: 200,
            output_tokens: 50,
            cache_creation_tokens: 300,
            cache_read_tokens: 500,
            total_tokens: 1050,
            cost: 0.02,
            actual_cost: 0.01,
          },
        ],
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    const hitRateDataset = chartData.datasets.find(
      (ds: any) => ds.label === 'Cache Hit Rate'
    )
    expect(hitRateDataset.data[0]).toBe(50)
  })

  it.each([
    ['requests', 'Request Trend', 'Requests', 7],
    ['actual_cost', 'Actual Spend Trend', 'Actual Spend', 1.25],
  ] as const)('renders a single %s series with matching title', (metric, title, label, value) => {
    const wrapper = mount(TokenUsageTrend, {
      props: {
        metric,
        trendData: [{
          date: '2026-05-08',
          requests: 7,
          input_tokens: 200,
          output_tokens: 50,
          cache_creation_tokens: 300,
          cache_read_tokens: 500,
          total_tokens: 1050,
          cost: 2,
          actual_cost: 1.25,
        }],
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    expect(wrapper.text()).toContain(title)
    expect(chartData.datasets).toHaveLength(1)
    expect(chartData.datasets[0].label).toBe(label)
    expect(chartData.datasets[0].data).toEqual([value])
  })

  it('emits all three metric choices from the chart toggle', async () => {
    const wrapper = mount(TokenUsageTrend, {
      props: { trendData: [] },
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
})
