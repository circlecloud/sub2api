import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import AccountTodayStatsCell from '../AccountTodayStatsCell.vue'
import type { WindowStats } from '@/types'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key
    })
  }
})

const baseStats: WindowStats = {
  requests: 10,
  tokens: 1000,
  cost: 1,
  standard_cost: 1,
  user_cost: 1
}

const mountCell = (stats: WindowStats) => mount(AccountTodayStatsCell, { props: { stats } })

describe('AccountTodayStatsCell upstream errors', () => {
  it('highlights a non-zero upstream error count', () => {
    const row = mountCell({ ...baseStats, upstream_errors: 12 }).get('[data-testid="today-upstream-errors"]')
    expect(row.text()).toContain('admin.accounts.stats.upstreamErrors')
    expect(row.text()).toContain('12')
    expect(row.find('.text-red-600').exists()).toBe(true)
  })

  it('shows zero without highlighting', () => {
    const row = mountCell({ ...baseStats, upstream_errors: 0 }).get('[data-testid="today-upstream-errors"]')
    expect(row.text()).toContain('0')
    expect(row.find('.text-red-600').exists()).toBe(false)
  })

  it('hides the row when the backend omits the count', () => {
    expect(mountCell(baseStats).find('[data-testid="today-upstream-errors"]').exists()).toBe(false)
    expect(
      mountCell({ ...baseStats, upstream_errors: null }).find('[data-testid="today-upstream-errors"]').exists()
    ).toBe(false)
  })
})

describe('AccountTodayStatsCell', () => {
  it('账号成本和订阅展示费用独立，不误用标准费用', () => {
    const wrapper = mount(AccountTodayStatsCell, {
      props: { stats: { requests: 3, tokens: 1200, cost: 12.34, standard_cost: 56.78, user_cost: 3.21 } }
    })
    const rows = wrapper.findAll('div.flex.items-center.gap-1')
    expect(rows.find((row) => row.text().includes('usage.userBilled'))?.text()).toContain('$3.21')
    expect(rows.find((row) => row.text().includes('usage.accountBilled'))?.text()).toContain('$12.34')
    expect(wrapper.text()).not.toContain('$56.78')
  })

  it('原样展示为 0 的 user_cost，不回退到其他成本字段', () => {
    const wrapper = mount(AccountTodayStatsCell, {
      props: {
        stats: {
          requests: 3,
          tokens: 1200,
          cost: 12.34,
          standard_cost: 56.78,
          user_cost: 0
        }
      }
    })

    const userCostRow = wrapper
      .findAll('div.flex.items-center.gap-1')
      .find((row) => row.text().includes('usage.userBilled'))

    expect(userCostRow?.text()).toContain('$0.00')
    expect(userCostRow?.text()).not.toContain('$12.34')
    expect(userCostRow?.text()).not.toContain('$56.78')
  })
})
