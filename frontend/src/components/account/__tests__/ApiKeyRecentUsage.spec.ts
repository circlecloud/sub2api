import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import ApiKeyRecentUsage from '../ApiKeyRecentUsage.vue'
import type { AccountUsageStatsResponse } from '@/types'

const { getStats } = vi.hoisted(() => ({ getStats: vi.fn() }))
vi.mock('@/api/admin', () => ({ adminAPI: { accounts: { getStats } } }))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key })
}))

function response(overrides: Partial<AccountUsageStatsResponse> = {}): AccountUsageStatsResponse {
  return {
    start_date: '2025-12-30', end_date: '2026-01-01', timezone: 'Asia/Shanghai',
    history: [{ date: '2025-12-31', requests: 12, tokens: 3456, cost: 999, actual_cost: 1.23, user_cost: 4.56 }],
    ...overrides
  } as AccountUsageStatsResponse
}
function deferred() {
  let resolve!: (value: AccountUsageStatsResponse) => void
  let reject!: (error: Error) => void
  const promise = new Promise<AccountUsageStatsResponse>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}
const wrappers: ReturnType<typeof mount>[] = []
function setup() {
  const wrapper = mount(ApiKeyRecentUsage, { props: { accountId: 42, refreshToken: 0 } })
  wrappers.push(wrapper)
  return wrapper
}
beforeEach(() => {
  getStats.mockReset()
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-01-11T18:00:00Z'))
})
afterEach(() => {
  wrappers.splice(0).forEach(wrapper => wrapper.unmount())
  vi.useRealTimers()
})

describe('APIKey recent daily usage', () => {
  it('uses a native keyboard-accessible summary button and keeps clicks inside the disclosure', async () => {
    getStats.mockResolvedValue(response())
    const wrapper = setup()
    const outerClick = vi.fn()
    wrapper.element.addEventListener('click', outerClick)
    const summary = wrapper.get('[data-testid="apikey-today-usage"]')
    expect(summary.element.tagName).toBe('BUTTON')
    expect(summary.attributes('type')).toBe('button')
    expect(summary.attributes('tabindex')).not.toBe('-1')
    expect(summary.text()).toContain('0 req')
    await summary.get('span').trigger('click')
    await flushPromises()
    expect(outerClick).not.toHaveBeenCalled()
    expect(wrapper.get(`#${summary.attributes('aria-controls')}`).exists()).toBe(true)
    await summary.trigger('click')
    expect(summary.attributes('aria-expanded')).toBe('false')
  })

  it('uses a themed keyboard focus outline inside both scrollable boundaries', async () => {
    getStats.mockResolvedValue(response())
    const wrapper = setup()
    const summary = wrapper.get('[data-testid="apikey-today-usage"]')
    await summary.trigger('click')
    await flushPromises()
    const history = wrapper.get('#apikey-recent-days-42')
    for (const target of [summary, history]) {
      expect(target.classes()).toEqual(expect.arrayContaining([
        'focus:outline-none', 'focus-visible:outline', 'focus-visible:outline-2',
        'focus-visible:-outline-offset-2', 'focus-visible:outline-primary-500'
      ]))
    }
    expect(history.attributes('tabindex')).toBe('0')
  })

  it('keeps long summary amounts on one line inside narrow account columns', async () => {
    const wrapper = setup()
    await wrapper.setProps({
      todayStats: { requests: 12500, tokens: 3456789, cost: 12345678.91, user_cost: 98765432.12 }
    })
    const summary = wrapper.get('[data-testid="apikey-today-usage"]')
    expect(summary.classes()).toContain('whitespace-nowrap')
    // The summary keeps its original inherited line-height and content-sized height.
    expect(summary.classes().some(name => name.startsWith('h-') || name.startsWith('leading-'))).toBe(false)
    summary.findAll('span').forEach(badge => {
      expect(badge.classes()).toEqual(expect.arrayContaining(['px-1.5', 'py-0.5']))
    })
    expect(summary.get('[title="usage.accountBilled"]').text()).toBe('A $12345678.91')
    expect(summary.get('[title="usage.userBilled"]').text()).toBe('U $98765432.12')
    expect(wrapper.classes()).toContain('overflow-x-auto')
  })

  it('loads eleven inclusive days lazily for ten historical days, deduplicates and caches results', async () => {
    const request = deferred()
    getStats.mockReturnValue(request.promise)
    const wrapper = setup()
    const toggle = wrapper.get('button')
    expect(toggle.attributes('aria-expanded')).toBe('false')
    expect(getStats).not.toHaveBeenCalled()
    await toggle.trigger('click')
    expect(getStats).toHaveBeenCalledWith(42, 11)
    expect(wrapper.find('[role="status"]').exists()).toBe(true)
    await toggle.trigger('click')
    await toggle.trigger('click')
    expect(getStats).toHaveBeenCalledTimes(1)
    await toggle.trigger('click')
    request.resolve(response())
    await flushPromises()
    expect(toggle.attributes('aria-expanded')).toBe('false')
    expect(wrapper.find('[data-testid="recent-usage-day"]').exists()).toBe(false)
    await toggle.trigger('click')
    expect(getStats).toHaveBeenCalledTimes(1)
    expect(wrapper.findAll('[data-testid="recent-usage-day"]')).toHaveLength(2)
  })

  it('uses server calendar dates across years, zero-fills missing days and distinguishes both costs', async () => {
    getStats.mockResolvedValue(response())
    const wrapper = setup()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    const rows = wrapper.findAll('[data-testid="recent-usage-day"]')
    expect(rows.map(row => row.get('time').attributes('datetime'))).toEqual(['2025-12-31', '2025-12-30'])
    expect(rows.map(row => row.get('time').text())).toEqual(['12/31', '12/30'])
    rows.forEach(row => expect(row.element.lastElementChild).toBe(row.get('time').element))
    expect(rows[1].findAll('span').map(span => span.text())).toEqual(['0 req', '0', 'A $0.00', 'U $0.00'])
    expect(rows[0].text()).toContain('12 req')
    expect(rows[0].text()).toContain('3.5K')
    expect(rows[0].text()).toContain('A $1.23')
    expect(rows[0].text()).toContain('U $4.56')
    expect(rows[0].text()).not.toContain('999')
    expect(wrapper.find('[title="Asia/Shanghai"]').exists()).toBe(true)
  })

  it('handles a leap-day boundary and entirely empty history', async () => {
    getStats.mockResolvedValue(response({ start_date: '2024-02-28', end_date: '2024-03-01', history: [] }))
    const wrapper = setup()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    const rows = wrapper.findAll('[data-testid="recent-usage-day"]')
    expect(rows.map(row => row.get('time').attributes('datetime'))).toEqual(['2024-02-29', '2024-02-28'])
    expect(rows.map(row => row.get('time').text())).toEqual(['02/29', '02/28'])
    rows.forEach(row => expect(row.findAll('span').map(span => span.text())).toEqual(['0 req', '0', 'A $0.00', 'U $0.00']))
  })

  it.each([true, false])('keeps ten descending days in a three-row viewport (server range: %s)', async withRange => {
    const history = Array.from({ length: 12 }, (_, i) => ({
      date: `2026-01-${String(i + 1).padStart(2, '0')}`,
      requests: i + 1, tokens: 0, cost: 0, actual_cost: 0, user_cost: 0
    }))
    getStats.mockResolvedValue(response({
      start_date: withRange ? '2026-01-01' : undefined,
      end_date: withRange ? '2026-01-12' : undefined,
      history
    }))
    const wrapper = setup()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    const rows = wrapper.findAll('[data-testid="recent-usage-day"]')
    expect(rows).toHaveLength(10)
    expect(rows.map(row => row.get('time').attributes('datetime'))).toEqual(history.slice(1, 11).reverse().map(day => day.date))
    const list = wrapper.get('#apikey-recent-days-42')
    // 3 × (inherited line-height + 0.25rem badge padding) + 2 × 0.25rem gaps.
    expect(list.classes()).toEqual(expect.arrayContaining(['max-h-[calc(3lh+1.25rem)]', 'grid', 'gap-y-1', 'overflow-y-auto', 'w-max', 'min-w-full', 'snap-y', 'snap-mandatory']))
    expect(list.classes().some(name => name.startsWith('leading-'))).toBe(false)
    expect(list.attributes('tabindex')).toBe('0')
    expect(list.attributes('role')).toBe('region')
    expect(list.attributes('aria-label')).toBe('dashboard.recentUsage')
    rows.forEach(row => {
      expect(row.classes()).toEqual(expect.arrayContaining(['snap-start', 'snap-always', 'whitespace-nowrap']))
      expect(row.classes().some(name => name.startsWith('h-') || name.startsWith('leading-'))).toBe(false)
      row.findAll('span, time').forEach(badge => {
        expect(badge.classes()).toEqual(expect.arrayContaining(['px-1.5', 'py-0.5']))
      })
    })
    expect(wrapper.get('button').classes().some(name => name.startsWith('h-') || name.startsWith('leading-'))).toBe(false)
    // Native scrolling remains available to wheel, touch and keyboard users.
    const wheel = new WheelEvent('wheel', { deltaY: 12, cancelable: true })
    list.element.dispatchEvent(wheel)
    expect(wheel.defaultPrevented).toBe(false)
    const key = new KeyboardEvent('keydown', { key: 'ArrowDown', cancelable: true })
    list.element.dispatchEvent(key)
    expect(key.defaultPrevented).toBe(false)
    expect(wrapper.classes()).toContain('overflow-x-auto')
  })

  it.each([
    ['Asia/Shanghai', '2026-01-11'],
    ['America/Los_Angeles', '2026-01-10']
  ])('excludes today using the reporting timezone %s for legacy responses', async (timezone, lastDay) => {
    getStats.mockResolvedValue(response({
      start_date: undefined, end_date: undefined, timezone,
      history: ['2026-01-10', '2026-01-11', '2026-01-12'].map(date => ({
        date, requests: 1, tokens: 0, cost: 0, actual_cost: 0, user_cost: 0
      }))
    }))
    const wrapper = setup()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('time').map(time => time.attributes('datetime')))
      .toEqual(lastDay === '2026-01-11' ? ['2026-01-11', '2026-01-10'] : ['2026-01-10'])
  })

  it.each([0, 1, 2, 3])('keeps a short history of %s days content-sized', async count => {
    getStats.mockResolvedValue(response({
      start_date: `2026-01-${String(12 - count).padStart(2, '0')}`, end_date: '2026-01-12',
      history: [{ date: '2026-01-12', requests: 999, tokens: 0, cost: 0, actual_cost: 0, user_cost: 0 }]
    }))
    const wrapper = setup()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('[data-testid="recent-usage-day"]')).toHaveLength(count)
    expect(wrapper.find('time[datetime="2026-01-12"]').exists()).toBe(false)
    const list = wrapper.get('#apikey-recent-days-42')
    expect(list.classes()).toContain('max-h-[calc(3lh+1.25rem)]')
    expect(list.classes().some(name => name.startsWith('h-') || name.startsWith('min-h-'))).toBe(false)
  })

  it('does not invent dates for a legacy empty response', async () => {
    getStats.mockResolvedValue(response({ start_date: undefined, end_date: undefined, history: [] }))
    const wrapper = setup()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('A $0.00')
    expect(wrapper.findAll('[data-testid="recent-usage-day"]')).toHaveLength(0)
  })

  it('shows failure and supports an explicit retry', async () => {
    getStats.mockRejectedValueOnce(new Error('unavailable')).mockResolvedValueOnce(response())
    const wrapper = setup()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('recentUsageLoadFailed')
    await wrapper.get('[role="alert"] button').trigger('click')
    await flushPromises()
    expect(getStats).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
  })

  it.each(['resolve', 'reject'] as const)('isolates an old account response (%s) after account changes', async outcome => {
    const old = deferred()
    const current = deferred()
    getStats.mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise)
    const wrapper = setup()
    await wrapper.get('button').trigger('click')
    await wrapper.setProps({ accountId: 99 })
    expect(wrapper.get('button').attributes('aria-expanded')).toBe('false')
    await wrapper.get('button').trigger('click')
    expect(getStats).toHaveBeenLastCalledWith(99, 11)
    if (outcome === 'resolve') old.resolve(response())
    else old.reject(new Error('old failure'))
    await flushPromises()
    expect(wrapper.find('[role="status"]').exists()).toBe(true)
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    current.resolve(response({ history: [] }))
    await flushPromises()
    expect(wrapper.text()).not.toContain('A $1.23')
    expect(wrapper.text()).toContain('A $0.00')
  })

  it.each(['resolve', 'reject'] as const)('ignores an old in-flight response (%s) arriving after manual refresh', async outcome => {
    const old = deferred()
    const current = deferred()
    getStats.mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise)
    const wrapper = setup()
    await wrapper.get('button').trigger('click')
    await wrapper.setProps({ refreshToken: 1 })
    expect(getStats).toHaveBeenCalledTimes(2)
    expect(getStats).toHaveBeenLastCalledWith(42, 11)
    current.resolve(response({ history: [] }))
    await flushPromises()
    expect(wrapper.get('button').attributes('aria-expanded')).toBe('true')
    expect(wrapper.text()).toContain('A $0.00')
    if (outcome === 'resolve') old.resolve(response())
    else old.reject(new Error('old failure'))
    await flushPromises()
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('A $1.23')
    expect(wrapper.text()).toContain('A $0.00')
    await wrapper.get('button').trigger('click')
    await wrapper.get('button').trigger('click')
    expect(getStats).toHaveBeenCalledTimes(2)
  })

  it('invalidates cached results on manual refresh and remains lazy while collapsed', async () => {
    getStats.mockResolvedValue(response())
    const wrapper = setup()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    await wrapper.setProps({ refreshToken: 1 })
    await flushPromises()
    expect(getStats).toHaveBeenCalledTimes(2)
    await wrapper.get('button').trigger('click')
    await wrapper.setProps({ refreshToken: 2 })
    expect(getStats).toHaveBeenCalledTimes(2)
    await wrapper.get('button').trigger('click')
    expect(getStats).toHaveBeenCalledTimes(3)
  })
})
