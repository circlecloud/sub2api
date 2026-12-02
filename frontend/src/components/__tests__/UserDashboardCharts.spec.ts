import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'

import UserDashboardCharts from '@/components/user/dashboard/UserDashboardCharts.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
    }),
  }
})

const TokenUsageTrendStub = {
  props: ['metric'],
  emits: ['update:metric'],
  template: `
    <div data-test="token-usage-trend">
      <span class="metric">{{ metric }}</span>
      <button class="switch-metric" @click="$emit('update:metric', 'actual_cost')">switch</button>
    </div>
  `,
}

describe('UserDashboardCharts', () => {
  it('keeps the token usage trend metric in parent state', async () => {
    const wrapper = mount(UserDashboardCharts, {
      props: {
        loading: false,
        startDate: '2026-08-18',
        endDate: '2026-08-19',
        granularity: 'hour',
        trend: [],
        models: [],
      },
      global: {
        stubs: {
          DateRangePicker: true,
          Select: true,
          Doughnut: true,
          TokenUsageTrend: TokenUsageTrendStub,
        },
      },
    })

    const trend = wrapper.get('[data-test="token-usage-trend"]')
    expect(trend.get('.metric').text()).toBe('tokens')

    await trend.get('.switch-metric').trigger('click')

    expect(trend.get('.metric').text()).toBe('actual_cost')
  })
})
