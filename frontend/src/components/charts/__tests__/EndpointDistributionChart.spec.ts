import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'

import EndpointDistributionChart from '../EndpointDistributionChart.vue'

const messages: Record<string, string> = {
  'usage.endpointDistribution': 'Endpoint Distribution',
  'usage.inbound': 'Inbound',
  'usage.upstream': 'Upstream',
  'usage.path': 'Path',
  'usage.endpoint': 'Endpoint',
  'admin.dashboard.requests': 'Requests',
  'admin.dashboard.metricRequests': 'By Requests',
  'admin.dashboard.tokens': 'Tokens',
  'admin.dashboard.actual': 'Actual',
  'admin.dashboard.standard': 'Standard',
  'admin.dashboard.metricTokens': 'By Tokens',
  'admin.dashboard.metricActualCost': 'By Actual Cost',
  'admin.dashboard.noDataAvailable': 'No data available',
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

const endpointStats = [
  { endpoint: '/v1/a', requests: 3, total_tokens: 1200, cost: 1.5, actual_cost: 0.2 },
  { endpoint: '/v1/b', requests: 9, total_tokens: 400, cost: 0.8, actual_cost: 0.9 },
]

describe('EndpointDistributionChart', () => {
  it.each([
    ['tokens', ['/v1/a', '/v1/b'], [1200, 400], '/v1/a: 1.20K (75.0%)'],
    ['requests', ['/v1/b', '/v1/a'], [9, 3], '/v1/b: 9 (75.0%)'],
    ['actual_cost', ['/v1/b', '/v1/a'], [0.9, 0.2], '/v1/b: $0.900 (81.8%)'],
  ] as const)('sorts, charts, and formats the %s metric', (metric, labels, data, tooltip) => {
    const wrapper = mount(EndpointDistributionChart, {
      props: {
        endpointStats,
        metric,
        enableBreakdown: false,
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    expect(chartData.labels).toEqual(labels)
    expect(chartData.datasets[0].data).toEqual(data)
    expect(wrapper.findAll('tbody tr')[0].text()).toContain(labels[0])

    const options = (wrapper.vm as any).$?.setupState.doughnutOptions
    const label = options.plugins.tooltip.callbacks.label({
      label: labels[0],
      raw: data[0],
      dataset: { data },
    })
    expect(label).toBe(tooltip)
  })

  it('keeps source and metric controls in separate header grid slots and emits source changes independently', async () => {
    const wrapper = mount(EndpointDistributionChart, {
      props: { endpointStats, showSourceToggle: true, showMetricToggle: true, enableBreakdown: false },
    })
    const header = wrapper.get('.distribution-header')
    expect(wrapper.classes()).toContain('min-w-0')
    expect(header.classes()).toContain('grid')
    expect(header.get('h3').classes()).toContain('whitespace-nowrap')
    const sourceButtons = header.get('.distribution-source').findAll('button')
    expect(sourceButtons.map(button => button.text())).toEqual(['Inbound', 'Upstream', 'Path'])
    expect(header.get('.distribution-metric').findAll('button').map(button => button.text())).toEqual([
      'By Tokens', 'By Requests', 'By Actual Cost',
    ])

    for (const button of sourceButtons) await button.trigger('click')
    expect(wrapper.emitted('update:source')).toEqual([['inbound'], ['upstream'], ['path']])
    expect(wrapper.emitted('update:metric')).toBeUndefined()
    await wrapper.setProps({ source: 'path' })
    expect(sourceButtons[2]!.classes()).toContain('bg-white')
    expect(sourceButtons[0]!.classes()).not.toContain('bg-white')
    await header.get('.distribution-metric').findAll('button')[1]!.trigger('click')
    expect(wrapper.emitted('update:metric')).toEqual([['requests']])
    expect(wrapper.props('source')).toBe('path')
  })

  it.each([[true, false], [false, true], [false, false]])('keeps optional header controls independent (source: %s, metric: %s)', (showSourceToggle, showMetricToggle) => {
    const wrapper = mount(EndpointDistributionChart, {
      props: { endpointStats, showSourceToggle, showMetricToggle, enableBreakdown: false },
    })
    expect(wrapper.get('.distribution-header h3').text()).toBe('Endpoint Distribution')
    expect(wrapper.find('.distribution-source').exists()).toBe(showSourceToggle)
    expect(wrapper.find('.distribution-metric').exists()).toBe(showMetricToggle)
  })

  it('emits all three metric choices from the chart toggle', async () => {
    const wrapper = mount(EndpointDistributionChart, {
      props: {
        endpointStats,
        showMetricToggle: true,
        enableBreakdown: false,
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
})
