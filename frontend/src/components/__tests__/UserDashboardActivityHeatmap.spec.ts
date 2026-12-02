import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createSSRApp } from 'vue'
import { renderToString } from 'vue/server-renderer'

import type { DashboardActivityResponse } from '@/api/usage'
import UserDashboardActivityHeatmap from '@/components/user/dashboard/UserDashboardActivityHeatmap.vue'
import heatmapSource from '@/components/user/dashboard/UserDashboardActivityHeatmap.vue?raw'
import {
  addLocalDays,
  buildDashboardActivityCalendar,
  formatLocalDateKey,
  getDashboardActivityLevel,
  parseLocalDate,
} from '@/utils/dashboardActivityHeatmap'

const translations: Record<string, string> = {
  'dashboard.activity.title': '活动 · 近一年',
  'dashboard.activity.activeDays': '{count} 个活跃日',
  'dashboard.activity.gridLabel': '近一年用量活动热力图',
  'dashboard.activity.less': '少',
  'dashboard.activity.more': '多',
  'dashboard.activity.tokens': '使用 Token',
  'dashboard.activity.requests': '请求次数',
  'dashboard.activity.requestUnit': '次',
  'dashboard.activity.cost': '使用金额',
  'dashboard.activity.calculating': '数据统计中',
  'dashboard.activity.loadFailed': '活动数据加载失败，请稍后重试',
}

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      locale: { value: 'zh-CN' },
      t: (key: string, params?: Record<string, unknown>) => {
        let value = translations[key] ?? key
        Object.entries(params ?? {}).forEach(([name, replacement]) => {
          value = value.replace(`{${name}}`, String(replacement))
        })
        return value
      },
    }),
  }
})

function makeResponse(
  overrides: Partial<Record<string, Partial<DashboardActivityResponse['items'][number]>>> = {},
  startDate = '2025-09-04',
  endDate = '2026-09-03',
): DashboardActivityResponse {
  const start = parseLocalDate(startDate)!
  const end = parseLocalDate(endDate)!
  const items: DashboardActivityResponse['items'] = []

  for (let date = start; date <= end; date = addLocalDays(date, 1)) {
    const key = formatLocalDateKey(date)
    items.push({
      date: key,
      requests: 0,
      total_tokens: 0,
      actual_cost: 0,
      ...overrides[key],
    })
  }

  return {
    items,
    start_date: startDate,
    end_date: endDate,
    timezone: 'Asia/Shanghai',
  }
}

function makeDistinctResponse(count: number, scale = 1): DashboardActivityResponse {
  const response = makeResponse({}, '2026-08-01', '2026-08-31')
  response.items.forEach((item, index) => {
    item.total_tokens = index < count ? (index + 1) * scale : 0
  })
  return response
}

let resizeObservers: MockResizeObserver[] = []
let animationFrames = new Map<number, FrameRequestCallback>()
let nextAnimationFrameId = 1

class MockResizeObserver implements ResizeObserver {
  readonly observe = vi.fn()
  readonly unobserve = vi.fn()
  readonly disconnect = vi.fn()

  constructor(private readonly callback: ResizeObserverCallback) {
    resizeObservers.push(this)
  }

  trigger(width: number): void {
    this.callback(
      [{ contentRect: { width } as DOMRectReadOnly } as ResizeObserverEntry],
      this,
    )
  }
}

function flushAnimationFrame(): void {
  const callbacks = [...animationFrames.values()]
  animationFrames.clear()
  callbacks.forEach((callback) => callback(0))
}

function mockRect(element: Element, rect: Pick<DOMRect, 'left' | 'top' | 'width' | 'height'>) {
  const fullRect = {
    x: rect.left,
    y: rect.top,
    left: rect.left,
    top: rect.top,
    width: rect.width,
    height: rect.height,
    right: rect.left + rect.width,
    bottom: rect.top + rect.height,
    toJSON: () => ({}),
  }
  return vi.spyOn(element, 'getBoundingClientRect').mockReturnValue(fullRect)
}

function setTooltipSize(width: number, height: number): HTMLElement {
  const tooltip = document.body.querySelector<HTMLElement>('[data-test="activity-tooltip"]')!
  Object.defineProperties(tooltip, {
    offsetWidth: { configurable: true, value: width },
    offsetHeight: { configurable: true, value: height },
  })
  return tooltip
}

function mountHeatmap(props: Partial<InstanceType<typeof UserDashboardActivityHeatmap>['$props']> = {}) {
  return mount(UserDashboardActivityHeatmap, {
    attachTo: document.body,
    props: {
      data: makeResponse(),
      loading: false,
      error: '',
      ...props,
    },
    global: {
      stubs: {
        LoadingSpinner: { template: '<span data-test="spinner" />' },
      },
    },
  })
}

function getCalendarVariables(wrapper: ReturnType<typeof mountHeatmap>): CSSStyleDeclaration {
  return (wrapper.get('[data-test="dashboard-activity-heatmap"]').element as HTMLElement).style
}

function getHeatmapStyleText(): string {
  return heatmapSource.match(/<style scoped>([\s\S]*?)<\/style>/)?.[1] ?? ''
}

function getRelativeLuminance(color: string): number {
  const channels = color.match(/\d+/g)?.map(Number) ?? []
  expect(channels).toHaveLength(3)
  const [red, green, blue] = channels.map((channel) => {
    const normalized = channel / 255
    return normalized <= 0.04045
      ? normalized / 12.92
      : ((normalized + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * red + 0.7152 * green + 0.0722 * blue
}

describe('UserDashboardActivityHeatmap', () => {
  beforeEach(() => {
    vi.useRealTimers()
    resizeObservers = []
    animationFrames = new Map()
    nextAnimationFrameId = 1
    vi.stubGlobal('ResizeObserver', MockResizeObserver)
    vi.stubGlobal(
      'requestAnimationFrame',
      vi.fn((callback: FrameRequestCallback) => {
        const id = nextAnimationFrameId++
        animationFrames.set(id, callback)
        return id
      }),
    )
    vi.stubGlobal(
      'cancelAnimationFrame',
      vi.fn((id: number) => {
        animationFrames.delete(id)
      }),
    )
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 800 })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: 600 })
  })

  afterEach(() => {
    document.body.innerHTML = ''
    vi.useRealTimers()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('renders all 365 local calendar days with month and weekday labels', () => {
    const wrapper = mountHeatmap()
    const cells = wrapper.findAll('.activity-cell[data-date]')

    expect(cells).toHaveLength(365)
    expect(cells[0].attributes('data-date')).toBe('2025-09-04')
    expect(cells[364].attributes('data-date')).toBe('2026-09-03')
    const weekdayLabels = wrapper.findAll('.weekday-labels span')
    expect(weekdayLabels.map((label) => label.text())).toEqual(['周一', '周三', '周五'])
    expect(weekdayLabels.map((label) => (label.element as HTMLElement).style.gridRow)).toEqual([
      '3',
      '5',
      '7',
    ])
    expect(wrapper.text()).toContain('9月')
    expect(wrapper.text()).toContain('1月')
    const activeDays = wrapper.get('[data-test="activity-active-days"]')
    expect(activeDays.text()).toBe('0 个活跃日')
    expect(activeDays.element.parentElement?.classList.contains('flex-wrap')).toBe(true)
    expect(activeDays.element.parentElement?.parentElement?.classList.contains('text-right')).toBe(true)
  })

  it('summarizes tokens, grouped requests, and actual cost for the displayed range', () => {
    const wrapper = mountHeatmap({
      data: makeResponse({
        '2026-09-02': { total_tokens: 30_000_000_000, requests: 600_000, actual_cost: 60000.1 },
        '2026-09-03': { total_tokens: 23_000_000, requests: 22_415, actual_cost: 1345.44 },
      }, '2026-09-02', '2026-09-03'),
    })

    expect(wrapper.get('[data-test="activity-active-days"]').text()).toBe('2 个活跃日')
    expect(wrapper.get('[data-test="activity-summary-tokens"]').text()).toBe('使用 Token 300.23亿')
    expect(wrapper.get('[data-test="activity-summary-requests"]').text()).toBe('请求次数 622,415 次')
    expect(wrapper.get('[data-test="activity-summary-cost"]').text()).toBe('使用金额 $61345.54')
  })

  it('formats ten-thousand token totals with two compact decimal places', () => {
    const wrapper = mountHeatmap({
      data: makeResponse({ '2026-09-03': { total_tokens: 12_345 } }, '2026-09-03', '2026-09-03'),
    })

    expect(wrapper.get('[data-test="activity-summary-tokens"]').text()).toBe('使用 Token 1.23万')
  })

  it.each([null, makeResponse({}, '2026-09-02', '2026-09-03')])('shows zero summary totals for empty activity %#', (data) => {
    const wrapper = mountHeatmap({ data })

    expect(wrapper.get('[data-test="activity-summary-tokens"]').text()).toBe('使用 Token 0')
    expect(wrapper.get('[data-test="activity-summary-requests"]').text()).toBe('请求次数 0 次')
    expect(wrapper.get('[data-test="activity-summary-cost"]').text()).toBe('使用金额 $0.00')
  })

  it('updates summary totals when the displayed activity data changes', async () => {
    const wrapper = mountHeatmap({ data: makeResponse({}, '2026-09-02', '2026-09-03') })
    await wrapper.setProps({
      data: makeResponse({
        '2026-09-03': { total_tokens: 12_345, requests: 1_234, actual_cost: 12.3456 },
      }, '2026-09-03', '2026-09-03'),
    })

    expect(wrapper.get('[data-test="activity-active-days"]').text()).toBe('1 个活跃日')
    expect(wrapper.get('[data-test="activity-summary-tokens"]').text()).toBe('使用 Token 1.23万')
    expect(wrapper.get('[data-test="activity-summary-requests"]').text()).toBe('请求次数 1,234 次')
    expect(wrapper.get('[data-test="activity-summary-cost"]').text()).toBe('使用金额 $12.35')
  })

  it('summarizes only cleaned calendar days with the latest duplicate date and missing days', () => {
    const response = makeResponse({
      '2026-09-01': { total_tokens: 999_999, requests: 999_999, actual_cost: 999_999 },
      '2026-09-02': { total_tokens: -100, requests: 7, actual_cost: -1 },
      '2026-09-03': { total_tokens: Number.NaN, requests: Number.NaN, actual_cost: 0.5 },
      '2026-09-04': {
        total_tokens: Number.POSITIVE_INFINITY,
        requests: Number.POSITIVE_INFINITY,
        actual_cost: Number.POSITIVE_INFINITY,
      },
    }, '2026-09-01', '2026-09-05')
    response.items = response.items.filter((item) => item.date !== '2026-09-05')
    response.items.push(
      { ...response.items[0], date: 'invalid' },
      { ...response.items[0], date: '2026-08-31' },
      { ...response.items[0], date: '2026-09-06' },
      { ...response.items[0], total_tokens: 12_345, requests: 22, actual_cost: 1.23 },
    )
    const wrapper = mountHeatmap({ data: response })

    expect(wrapper.get('[data-test="activity-active-days"]').text()).toBe('3 个活跃日')
    expect(wrapper.get('[data-test="activity-summary-tokens"]').text()).toBe('使用 Token 1.23万')
    expect(wrapper.get('[data-test="activity-summary-requests"]').text()).toBe('请求次数 29 次')
    expect(wrapper.get('[data-test="activity-summary-cost"]').text()).toBe('使用金额 $1.73')
    expect(wrapper.findAll('.activity-cell[data-date]')).toHaveLength(5)
  })

  it('keeps summary metrics individually nowrap inside a wrapping header and preserves errors', () => {
    const wrapper = mountHeatmap({ error: '活动数据加载失败，请稍后重试' })
    const activeDays = wrapper.get('[data-test="activity-active-days"]')
    const summary = activeDays.element.parentElement!
    expect(summary.classList.contains('flex-wrap')).toBe(true)
    expect(summary.classList.contains('justify-end')).toBe(true)
    for (const metric of ['tokens', 'requests', 'cost']) {
      expect(wrapper.get(`[data-test="activity-summary-${metric}"]`).classes()).toContain('whitespace-nowrap')
    }
    expect(summary.parentElement?.classList.contains('min-w-0')).toBe(true)
    expect(summary.parentElement?.classList.contains('max-w-full')).toBe(true)
    expect(wrapper.get('[role="status"]').text()).toBe('活动数据加载失败，请稍后重试')
  })

  it('places Sunday first and starts a new column at the Sunday week boundary', () => {
    const response = makeResponse({}, '2025-08-31', '2025-09-08')
    const calendar = buildDashboardActivityCalendar(response)

    expect(calendar.days.find((day) => day.date === '2025-08-31')).toMatchObject({
      weekIndex: 0,
      weekdayIndex: 0,
    })
    expect(calendar.days.find((day) => day.date === '2025-09-01')).toMatchObject({
      weekIndex: 0,
      weekdayIndex: 1,
    })
    expect(calendar.days.find((day) => day.date === '2025-09-07')).toMatchObject({
      weekIndex: 1,
      weekdayIndex: 0,
    })
    expect(calendar.days.find((day) => day.date === '2025-09-08')).toMatchObject({
      weekIndex: 1,
      weekdayIndex: 1,
    })

    const wrapper = mountHeatmap({ data: response })
    const firstSunday = wrapper.get('[data-date="2025-08-31"]')
    const firstMonday = wrapper.get('[data-date="2025-09-01"]')
    const nextSunday = wrapper.get('[data-date="2025-09-07"]')

    expect((firstSunday.element as HTMLElement).style.gridRow).toBe('2')
    expect((firstMonday.element as HTMLElement).style.gridRow).toBe('3')
    expect((firstSunday.element as HTMLElement).style.gridColumn).toBe('1')
    expect((firstMonday.element as HTMLElement).style.gridColumn).toBe('1')
    expect((nextSunday.element as HTMLElement).style.gridRow).toBe('2')
    expect((nextSunday.element as HTMLElement).style.gridColumn).toBe('2')
  })

  it('keeps leap-day ranges local and continuous across years', () => {
    const wrapper = mountHeatmap({
      data: makeResponse({}, '2023-03-02', '2024-02-29'),
    })
    const cells = wrapper.findAll('.activity-cell[data-date]')

    expect(cells).toHaveLength(365)
    expect(cells[0].attributes('data-date')).toBe('2023-03-02')
    expect(cells[364].attributes('data-date')).toBe('2024-02-29')
    expect(cells[364].attributes('aria-label')).toContain('2024-02-29 星期四')
  })

  it.each([[0, 3], [1, 3], [2, 3], [3, 4], [9, 10], [10, 10], [15, 10]])(
    'uses %s distinct positive values to produce %s total levels', (count, levelCount) => {
      const calendar = buildDashboardActivityCalendar(makeDistinctResponse(count))
      expect(calendar.levelCount).toBe(levelCount)
      expect(calendar.days.every((day) => day.level >= 0 && day.level < levelCount)).toBe(true)
      expect(calendar.days[count].level).toBe(0)
      if (count > 1) {
        expect(calendar.days[0].level).toBe(1)
        expect(calendar.days[count - 1].level).toBe(levelCount - 1)
      }
      if (count === 1) expect(calendar.days[0].level).toBe(2)
    },
  )

  it.each([2, 3, 4, 9, 10, 15])('preserves dynamic levels under proportional scaling for %s values', (count) => {
    const expected = buildDashboardActivityCalendar(makeDistinctResponse(count))
    for (const scale of [0.1, 100_000_000]) {
      const calendar = buildDashboardActivityCalendar(makeDistinctResponse(count, scale))
      expect(calendar.levelCount).toBe(expected.levelCount)
      expect(calendar.days.map((day) => day.level)).toEqual(expected.days.map((day) => day.level))
    }
  })

  it('counts only distinct cleaned positive values in the displayed range', () => {
    const response = makeDistinctResponse(3)
    response.items[3].total_tokens = 2
    response.items[4].total_tokens = -10
    response.items[5].total_tokens = Number.NaN
    response.items[6].total_tokens = Number.POSITIVE_INFINITY
    response.items.push(
      { ...response.items[0] },
      { ...response.items[0], date: 'invalid', total_tokens: 99 },
      { ...response.items[0], date: '2026-07-31', total_tokens: 0.1 },
      { ...response.items[0], date: '2026-09-01', total_tokens: 101 },
    )
    const calendar = buildDashboardActivityCalendar(response)
    expect(calendar.levelCount).toBe(4)
    expect(calendar.days.slice(0, 7).map((day) => day.level)).toEqual([1, 2, 3, 2, 0, 0, 0])
  })

  it('keeps all-zero and missing days at level zero', () => {
    const response = makeResponse()
    response.items = response.items.slice(0, 1)
    const wrapper = mountHeatmap({ data: response })

    expect(wrapper.findAll('.activity-cell[data-level="0"]')).toHaveLength(365)
  })

  it('uses level two for equal positive values and excludes empty days from the range', () => {
    const wrapper = mountHeatmap({
      data: makeResponse({
        '2026-09-02': { total_tokens: 100_000_000 },
        '2026-09-03': { total_tokens: 100_000_000 },
      }),
    })

    expect(wrapper.findAll('.activity-cell[data-level="2"]')).toHaveLength(2)
    expect(wrapper.findAll('.activity-cell[data-level="0"]')).toHaveLength(363)
  })

  it('maps invalid values and ranges to level zero', () => {
    for (const value of [0, -1, Number.NaN, Number.POSITIVE_INFINITY]) {
      expect(getDashboardActivityLevel(value, 100, 200, 3)).toBe(0)
    }
    expect(getDashboardActivityLevel(100, 0, 0, 3)).toBe(0)
    expect(getDashboardActivityLevel(100, Number.NaN, 200, 3)).toBe(0)
    expect(getDashboardActivityLevel(100, 100, Number.POSITIVE_INFINITY, 3)).toBe(0)
  })

  it.each([2, 3, 4, 9])('maps equal-width intervals to %s positive levels', (positiveLevelCount) => {
    const values = Array.from({ length: positiveLevelCount + 1 }, (_, index) => 100 + index * 100)
    expect(values.map((value) => getDashboardActivityLevel(
      value, 100, 100 + positiveLevelCount * 100, positiveLevelCount,
    ))).toEqual(Array.from({ length: positiveLevelCount + 1 }, (_, index) =>
      Math.min(index + 1, positiveLevelCount),
    ))
    expect(getDashboardActivityLevel(1, 100, 1000, positiveLevelCount)).toBe(1)
    expect(getDashboardActivityLevel(2000, 100, 1000, positiveLevelCount)).toBe(positiveLevelCount)
  })

  it('recalculates the positive range when activity data changes', async () => {
    const wrapper = mountHeatmap({
      data: makeResponse({
        '2026-09-01': { total_tokens: 100 },
        '2026-09-02': { total_tokens: 200 },
      }),
    })
    expect(wrapper.get('[data-date="2026-09-02"]').attributes('data-level')).toBe('2')
    expect(wrapper.findAll('.static-cell')).toHaveLength(3)

    await wrapper.setProps({
      data: makeResponse({
        '2026-09-01': { total_tokens: 100 },
        '2026-09-02': { total_tokens: 200 },
        '2026-09-03': { total_tokens: 500 },
      }),
    })

    expect(wrapper.get('[data-date="2026-09-01"]').attributes('data-level')).toBe('1')
    expect(wrapper.get('[data-date="2026-09-02"]').attributes('data-level')).toBe('1')
    expect(wrapper.get('[data-date="2026-09-03"]').attributes('data-level')).toBe('3')
    expect(wrapper.findAll('.static-cell')).toHaveLength(4)

    await wrapper.setProps({ data: makeDistinctResponse(9) })
    expect(wrapper.findAll('.static-cell')).toHaveLength(10)
    expect(wrapper.get('[data-date="2026-08-09"]').attributes('data-level')).toBe('9')

    await wrapper.setProps({ data: makeDistinctResponse(0) })
    expect(wrapper.findAll('.static-cell')).toHaveLength(3)
    expect(wrapper.find('.activity-level-9').exists()).toBe(false)
  })

  it('normalizes non-finite activity values to zero without invalid level classes', () => {
    const response = makeResponse({
      '2026-08-30': { total_tokens: -100 },
      '2026-08-31': { total_tokens: Number.POSITIVE_INFINITY },
      '2026-09-01': { requests: Number.POSITIVE_INFINITY, total_tokens: 100, actual_cost: 1 },
      '2026-09-02': { requests: 2, total_tokens: Number.NaN, actual_cost: 3 },
      '2026-09-03': { requests: 4, total_tokens: Number.NEGATIVE_INFINITY, actual_cost: Number.NaN },
    })
    const calendar = buildDashboardActivityCalendar(response)

    expect(calendar.days.find((day) => day.date === '2026-09-01')).toMatchObject({
      requests: 0,
      level: 2,
    })
    expect(calendar.days.filter((day) => day.level === 0)).toHaveLength(364)
    expect(calendar.days.find((day) => day.date === '2026-09-02')?.total_tokens).toBe(0)
    expect(calendar.days.find((day) => day.date === '2026-09-03')).toMatchObject({
      total_tokens: 0,
      actual_cost: 0,
      level: 0,
    })

    const wrapper = mountHeatmap({ data: response })
    expect(wrapper.find('.activity-level-NaN').exists()).toBe(false)
    expect(wrapper.find('[data-level="NaN"]').exists()).toBe(false)
  })

  it('keeps every visible natural month in the labels when two month starts share a week', () => {
    const response = makeResponse({}, '2025-01-31', '2025-03-02')
    const calendar = buildDashboardActivityCalendar(response)
    const visibleMonths = calendar.months.flatMap((label) =>
      label.dateValues.map((date) => date.getMonth()),
    )

    expect(visibleMonths).toEqual([0, 1, 2])
    expect(calendar.months[0].dateValues).toHaveLength(2)

    const wrapper = mountHeatmap({ data: response })
    expect(wrapper.text()).toContain('1月 / 2月')
    expect(wrapper.text()).toContain('3月')
    const monthLabels = wrapper.findAll('.month-label')
    expect(monthLabels.at(-1)?.classes()).toContain('month-label-last')
    expect(getHeatmapStyleText()).toMatch(
      /\.month-label-last\s*\{[^}]*justify-self:\s*end;/,
    )
  })

  it('keeps equal fixed gaps while growing wide-screen cells up to the size cap', async () => {
    const wrapper = mountHeatmap()
    const observer = resizeObservers[0]
    const weekCount = buildDashboardActivityCalendar(makeResponse()).weekCount

    observer.trigger(1000)
    await flushPromises()

    const style = getCalendarVariables(wrapper)
    const cell = Number.parseFloat(style.getPropertyValue('--activity-cell-size'))
    const columnGap = Number.parseFloat(style.getPropertyValue('--activity-column-gap'))
    const rowGap = Number.parseFloat(style.getPropertyValue('--activity-row-gap'))
    const rightGutter = Number.parseFloat(
      style.getPropertyValue('--activity-grid-right-gutter'),
    )
    expect(cell).toBeGreaterThan(14)
    expect(cell).toBeLessThanOrEqual(24)
    expect(columnGap).toBe(4)
    expect(rowGap).toBe(columnGap)
    expect(rightGutter).toBe(4)
    expect(
      34 + weekCount * cell + (weekCount - 1) * columnGap + rightGutter,
    ).toBeCloseTo(1000, 5)
    expect(style.getPropertyValue('--activity-label-width')).toBe('34px')
    expect(style.getPropertyValue('--activity-label-height')).toBe('16px')
    expect(getHeatmapStyleText()).toMatch(
      /\.activity-layout\s*\{[^}]*padding-right:\s*var\(--activity-grid-right-gutter\);/,
    )

    observer.trigger(1360)
    await flushPromises()

    const wideCell = Number.parseFloat(style.getPropertyValue('--activity-cell-size'))
    expect(wideCell).toBeGreaterThan(20)
    expect(wideCell).toBeLessThanOrEqual(24)
    expect(
      34 + weekCount * wideCell + (weekCount - 1) * columnGap + rightGutter,
    ).toBeCloseTo(1360, 5)

    observer.trigger(1600)
    await flushPromises()

    const cappedCell = Number.parseFloat(style.getPropertyValue('--activity-cell-size'))
    expect(cappedCell).toBe(24)
    expect(
      34 + weekCount * cappedCell + (weekCount - 1) * columnGap + rightGutter,
    ).toBeLessThan(1600)
  })

  it('keeps minimum cells on narrow screens and scrolls to the latest dates', async () => {
    const wrapper = mountHeatmap()
    const scroll = wrapper.get('[data-test="activity-scroll"]').element as HTMLElement
    Object.defineProperty(scroll, 'scrollWidth', { configurable: true, value: 900 })
    Object.defineProperty(scroll, 'clientWidth', { configurable: true, value: 300 })

    resizeObservers[0].trigger(300)
    await flushPromises()

    const style = getCalendarVariables(wrapper)
    expect(style.getPropertyValue('--activity-cell-size')).toBe('11px')
    expect(style.getPropertyValue('--activity-column-gap')).toBe('4px')
    expect(style.getPropertyValue('--activity-row-gap')).toBe('4px')
    expect(style.getPropertyValue('--activity-grid-right-gutter')).toBe('4px')
    expect(scroll.scrollLeft).toBe(600)
    expect(scroll.scrollWidth - scroll.clientWidth - scroll.scrollLeft).toBe(0)
  })

  it('scopes dark theme styles to the heatmap and calendar labels', () => {
    const styleText = getHeatmapStyleText()
    expect(styleText).toMatch(/:global\(\.dark \.activity-heatmap\)\s*\{/)
    expect(styleText).not.toMatch(/:global\(\.dark\) \.activity-heatmap/)
    expect(styleText).toMatch(/:global\(\.dark \.weekday-labels\)/)
    expect(styleText).toMatch(/:global\(\.dark \.month-label\)/)
  })

  it.each([3, 5, 10])('shares the full light and dark palette between cells and a %s-level legend', (levelCount) => {
    const wrapper = mountHeatmap({ data: makeDistinctResponse(levelCount - 1) })
    const variables = getCalendarVariables(wrapper)
    const styleText = getHeatmapStyleText()
    const legend = wrapper.findAll('.static-cell')
    expect(legend).toHaveLength(levelCount)
    legend.forEach((cell, level) => {
      expect(cell.classes()).toContain(`activity-level-${level}`)
      expect(styleText).toContain(`.activity-level-${level} {\n  background-color: var(--activity-level-${level}-color);\n}`)
    })
    wrapper.findAll('.activity-grid .activity-cell').forEach((cell) => {
      expect(cell.classes()).toContain(`activity-level-${cell.attributes('data-level')}`)
    })

    for (const theme of ['light', 'dark']) {
      expect(variables.getPropertyValue(`--activity-level-0-${theme}-color`)).toBe(
        theme === 'light' ? 'rgb(229 231 235)' : 'rgb(30 41 59)',
      )
      expect(variables.getPropertyValue(`--activity-level-1-${theme}-color`)).toBe(
        theme === 'light' ? 'rgb(204 251 241)' : 'rgb(48 73 96)',
      )
      expect(variables.getPropertyValue(`--activity-level-${levelCount - 1}-${theme}-color`)).toBe(
        theme === 'light' ? 'rgb(15 118 110)' : 'rgb(135 164 183)',
      )
      const colors = Array.from({ length: levelCount }, (_, level) =>
        variables.getPropertyValue(`--activity-level-${level}-${theme}-color`),
      )
      expect(new Set(colors).size).toBe(levelCount)
      for (let level = 0; level < levelCount; level++) {
        expect(colors[level]).not.toBe('')
        expect(styleText).toContain(`--activity-level-${level}-color: var(--activity-level-${level}-${theme}-color);`)
      }
    }
    if (levelCount === 5) {
      expect(variables.getPropertyValue('--activity-level-2-dark-color')).toBe('rgb(69 101 128)')
      expect(variables.getPropertyValue('--activity-level-3-dark-color')).toBe('rgb(99 131 154)')
    }
    if (levelCount === 10) {
      expect(variables.getPropertyValue('--activity-level-5-light-color')).toBe('rgb(57 209 189)')
      expect(variables.getPropertyValue('--activity-level-5-dark-color')).toBe('rgb(84 116 141)')
    }
  })

  it.each([3, 5, 10])('keeps dark levels perceptually separated and softly bounded in a %s-level palette', (levelCount) => {
    const wrapper = mountHeatmap({ data: makeDistinctResponse(levelCount - 1) })
    const variables = getCalendarVariables(wrapper)
    const luminances = Array.from({ length: levelCount - 1 }, (_, index) =>
      getRelativeLuminance(variables.getPropertyValue(`--activity-level-${index + 1}-dark-color`)),
    )
    const lightnesses = luminances.map((luminance) => luminance > 216 / 24389
      ? 116 * Math.cbrt(luminance) - 16
      : 24389 / 27 * luminance,
    )

    expect(luminances[luminances.length - 1]).toBeLessThanOrEqual(0.42)
    for (let index = 1; index < luminances.length; index++) {
      expect(luminances[index]).toBeGreaterThan(luminances[index - 1])
      expect(lightnesses[index] - lightnesses[index - 1]).toBeGreaterThanOrEqual(4)
    }
  })

  it('anchors a right-side tooltip to the cell using its actual size', async () => {
    const wrapper = mountHeatmap()
    const cell = wrapper.get('[data-date="2026-09-03"]')
    const tooltip = setTooltipSize(130, 80)
    mockRect(cell.element, { left: 760, top: 200, width: 16, height: 16 })

    await cell.trigger('pointerover', { clientX: 799, clientY: 599 })
    flushAnimationFrame()
    await flushPromises()

    expect(tooltip.style.left).toBe('662px')
    expect(tooltip.style.top).toBe('112px')
    expect(Number.parseInt(tooltip.style.top) + tooltip.offsetHeight + 8).toBe(200)
  })

  it('places the tooltip below the cell when there is not enough room above', async () => {
    const wrapper = mountHeatmap()
    const cell = wrapper.get('[data-date="2026-09-03"]')
    const tooltip = setTooltipSize(130, 60)
    mockRect(cell.element, { left: 300, top: 20, width: 16, height: 16 })

    await cell.trigger('pointerover', { clientX: 0, clientY: 0 })
    flushAnimationFrame()
    await flushPromises()

    expect(tooltip.style.left).toBe('243px')
    expect(tooltip.style.top).toBe('44px')
  })

  it('clamps the centered tooltip to the horizontal viewport boundary', async () => {
    const wrapper = mountHeatmap()
    const cell = wrapper.get('[data-date="2025-09-04"]')
    const tooltip = setTooltipSize(130, 60)
    mockRect(cell.element, { left: 2, top: 200, width: 16, height: 16 })

    await cell.trigger('pointerover', { clientX: 700, clientY: 500 })
    flushAnimationFrame()
    await flushPromises()

    expect(tooltip.style.left).toBe('8px')
    expect(tooltip.style.top).toBe('132px')
  })

  it('delegates rapid cell switches, keeps one tooltip, and uses the latest anchor', async () => {
    const wrapper = mountHeatmap({
      data: makeResponse({
        '2026-09-02': { requests: 1, total_tokens: 100, actual_cost: 1 },
        '2026-09-03': { requests: 9855, total_tokens: 2_080_000_000, actual_cost: 12345.6789 },
      }),
    })
    const firstCell = wrapper.get('[data-date="2026-09-02"]')
    const latestCell = wrapper.get('[data-date="2026-09-03"]')
    const tooltip = setTooltipSize(130, 80)
    mockRect(firstCell.element, { left: 100, top: 200, width: 16, height: 16 })
    mockRect(latestCell.element, { left: 500, top: 300, width: 16, height: 16 })

    await firstCell.trigger('pointerover', { clientX: 100, clientY: 100 })
    await latestCell.trigger('pointermove', { clientX: 795, clientY: 595 })

    const tooltips = document.body.querySelectorAll<HTMLElement>('[data-test="activity-tooltip"]')
    expect(tooltips).toHaveLength(1)
    expect(requestAnimationFrame).toHaveBeenCalledTimes(1)
    expect(tooltip.textContent).toContain('2026-09-03 星期四')
    expect(tooltip.textContent).toContain('使用 Token: 20.8 亿')
    expect(tooltip.textContent).toContain('请求次数: 9855 次')
    expect(tooltip.textContent).toContain('使用金额: $12345.6789')
    expect(tooltip.textContent).not.toContain('$12,345.6789')

    flushAnimationFrame()
    await flushPromises()

    expect(tooltip.style.display).not.toBe('none')
    expect(tooltip.style.left).toBe('443px')
    expect(tooltip.style.top).toBe('212px')
    expect(latestCell.element.tagName).toBe('SPAN')
    expect(latestCell.attributes('tabindex')).toBe('0')
    expect(latestCell.attributes('title')).toBeUndefined()
    expect(latestCell.attributes('aria-label')).toContain('2026-09-03 星期四')

    await wrapper.get('.activity-grid').trigger('pointerleave')
    expect(tooltip.style.display).toBe('none')
  })

  it('pins the tooltip on mobile click, switches cells, and toggles the same cell closed', async () => {
    const wrapper = mountHeatmap({
      data: makeResponse({
        '2026-09-02': { requests: 1, total_tokens: 100, actual_cost: 1 },
        '2026-09-03': { requests: 2, total_tokens: 200, actual_cost: 2 },
      }),
    })
    const firstCell = wrapper.get('[data-date="2026-09-02"]')
    const secondCell = wrapper.get('[data-date="2026-09-03"]')
    const tooltip = setTooltipSize(130, 80)
    mockRect(firstCell.element, { left: 100, top: 200, width: 16, height: 16 })
    mockRect(secondCell.element, { left: 140, top: 200, width: 16, height: 16 })

    await firstCell.trigger('pointerover', { pointerType: 'touch' })
    await firstCell.trigger('pointermove', { pointerType: 'touch' })
    expect(tooltip.style.display).toBe('none')

    await firstCell.trigger('pointerover', { pointerType: 'pen' })
    await firstCell.trigger('pointermove', { pointerType: 'pen' })
    expect(tooltip.style.display).toBe('none')

    await firstCell.trigger('pointerdown', { pointerType: 'touch' })
    await firstCell.trigger('pointerup', { pointerType: 'touch' })
    await firstCell.trigger('click')
    flushAnimationFrame()
    await flushPromises()
    expect(tooltip.style.display).not.toBe('none')
    expect(tooltip.textContent).toContain('2026-09-02 星期三')

    await wrapper.get('.activity-grid').trigger('pointerleave', { pointerType: 'mouse' })
    await secondCell.trigger('pointerover', { pointerType: 'mouse' })
    await secondCell.trigger('pointermove', { pointerType: 'mouse' })
    expect(tooltip.style.display).not.toBe('none')
    expect(tooltip.textContent).toContain('2026-09-02 星期三')

    await secondCell.trigger('pointerdown', { pointerType: 'touch' })
    await secondCell.trigger('pointerup', { pointerType: 'touch' })
    await secondCell.trigger('click')
    flushAnimationFrame()
    await flushPromises()
    expect(tooltip.textContent).toContain('2026-09-03 星期四')

    await secondCell.trigger('pointerdown', { pointerType: 'touch' })
    await secondCell.trigger('pointerup', { pointerType: 'touch' })
    await secondCell.trigger('click')
    expect(tooltip.style.display).toBe('none')
  })

  it('closes a pinned tooltip on outside pointerdown or Escape', async () => {
    const wrapper = mountHeatmap()
    const cell = wrapper.get('[data-date="2026-09-03"]')
    const tooltip = setTooltipSize(130, 80)
    mockRect(cell.element, { left: 300, top: 200, width: 16, height: 16 })

    await cell.trigger('pointerdown', { pointerType: 'touch' })
    await cell.trigger('pointerup', { pointerType: 'touch' })
    await cell.trigger('click')
    flushAnimationFrame()
    await flushPromises()
    expect(tooltip.style.display).not.toBe('none')

    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await flushPromises()
    expect(tooltip.style.display).toBe('none')

    await cell.trigger('pointerdown', { pointerType: 'touch' })
    await cell.trigger('pointerup', { pointerType: 'touch' })
    await cell.trigger('click')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(tooltip.style.display).toBe('none')
  })

  it('keeps desktop mouse hover switching and pointer-leave dismissal', async () => {
    const wrapper = mountHeatmap()
    const firstCell = wrapper.get('[data-date="2026-09-02"]')
    const secondCell = wrapper.get('[data-date="2026-09-03"]')
    const tooltip = setTooltipSize(130, 80)
    mockRect(firstCell.element, { left: 100, top: 200, width: 16, height: 16 })
    mockRect(secondCell.element, { left: 140, top: 200, width: 16, height: 16 })

    await firstCell.trigger('pointerover', { pointerType: 'mouse' })
    expect(tooltip.textContent).toContain('2026-09-02 星期三')

    await firstCell.trigger('pointerdown', { pointerType: 'mouse' })
    await firstCell.trigger('pointerup', { pointerType: 'mouse' })
    await firstCell.trigger('click')

    await secondCell.trigger('pointermove', { pointerType: 'mouse' })
    flushAnimationFrame()
    await flushPromises()
    expect(tooltip.style.display).not.toBe('none')
    expect(tooltip.textContent).toContain('2026-09-03 星期四')

    await wrapper.get('.activity-grid').trigger('pointerleave', { pointerType: 'mouse' })
    expect(tooltip.style.display).toBe('none')
  })

  it('supports keyboard focus, arrow navigation, and Enter toggling', async () => {
    const wrapper = mountHeatmap()
    const previousCell = wrapper.get('[data-date="2026-08-27"]')
    const latestCell = wrapper.get('[data-date="2026-09-03"]')
    const tooltip = setTooltipSize(130, 80)
    mockRect(previousCell.element, { left: 100, top: 200, width: 16, height: 16 })
    mockRect(latestCell.element, { left: 140, top: 200, width: 16, height: 16 })

    expect(latestCell.attributes('tabindex')).toBe('0')
    latestCell.element.focus()
    await flushPromises()
    expect(tooltip.style.display).not.toBe('none')

    await latestCell.trigger('keydown', { key: 'ArrowLeft' })
    await flushPromises()
    expect(document.activeElement).toBe(previousCell.element)
    expect(previousCell.attributes('tabindex')).toBe('0')

    await previousCell.trigger('keydown', { key: 'Enter' })
    await wrapper.get('.activity-grid').trigger('pointerleave', { pointerType: 'mouse' })
    expect(tooltip.style.display).not.toBe('none')

    await previousCell.trigger('keydown', { key: 'Enter' })
    expect(tooltip.style.display).toBe('none')
  })

  it('does not move the tooltip with the pointer while it remains in the same cell', async () => {
    const wrapper = mountHeatmap()
    const cell = wrapper.get('[data-date="2026-09-03"]')
    const tooltip = setTooltipSize(130, 80)
    mockRect(cell.element, { left: 300, top: 200, width: 16, height: 16 })

    await cell.trigger('pointerover', { clientX: 301, clientY: 201 })
    flushAnimationFrame()
    await flushPromises()
    const initialPosition = { left: tooltip.style.left, top: tooltip.style.top }

    await cell.trigger('pointermove', { clientX: 799, clientY: 599 })
    await flushPromises()

    expect(requestAnimationFrame).toHaveBeenCalledTimes(1)
    expect(animationFrames.size).toBe(0)
    expect({ left: tooltip.style.left, top: tooltip.style.top }).toEqual(initialPosition)
  })

  it('repositions a visible tooltip from the current cell after viewport or container resize', async () => {
    const wrapper = mountHeatmap()
    const cell = wrapper.get('[data-date="2026-09-03"]')
    const tooltip = setTooltipSize(130, 80)
    const rectSpy = mockRect(cell.element, { left: 300, top: 200, width: 16, height: 16 })

    await cell.trigger('pointerover')
    flushAnimationFrame()
    await flushPromises()
    expect(tooltip.style.left).toBe('243px')

    rectSpy.mockReturnValue({
      x: 500,
      y: 300,
      left: 500,
      top: 300,
      width: 16,
      height: 16,
      right: 516,
      bottom: 316,
      toJSON: () => ({}),
    })
    window.dispatchEvent(new Event('resize'))
    await flushPromises()
    flushAnimationFrame()
    await flushPromises()
    expect(tooltip.style.left).toBe('443px')
    expect(tooltip.style.top).toBe('212px')

    rectSpy.mockReturnValue({
      x: 200,
      y: 150,
      left: 200,
      top: 150,
      width: 16,
      height: 16,
      right: 216,
      bottom: 166,
      toJSON: () => ({}),
    })
    resizeObservers[0].trigger(600)
    await flushPromises()
    flushAnimationFrame()
    await flushPromises()
    expect(tooltip.style.left).toBe('143px')
    expect(tooltip.style.top).toBe('62px')
  })

  it('repositions a visible tooltip on heatmap and page scroll', async () => {
    const wrapper = mountHeatmap()
    const cell = wrapper.get('[data-date="2026-09-03"]')
    const scroll = wrapper.get('[data-test="activity-scroll"]')
    const tooltip = setTooltipSize(130, 80)
    const rectSpy = mockRect(cell.element, { left: 300, top: 200, width: 16, height: 16 })

    await cell.trigger('pointerover', { pointerType: 'mouse' })
    flushAnimationFrame()
    await flushPromises()
    expect(tooltip.style.left).toBe('243px')

    rectSpy.mockReturnValue({
      x: 400,
      y: 250,
      left: 400,
      top: 250,
      width: 16,
      height: 16,
      right: 416,
      bottom: 266,
      toJSON: () => ({}),
    })
    await scroll.trigger('scroll')
    await flushPromises()
    flushAnimationFrame()
    await flushPromises()
    expect(tooltip.style.left).toBe('343px')
    expect(tooltip.style.top).toBe('162px')

    rectSpy.mockReturnValue({
      x: 500,
      y: 300,
      left: 500,
      top: 300,
      width: 16,
      height: 16,
      right: 516,
      bottom: 316,
      toJSON: () => ({}),
    })
    window.dispatchEvent(new Event('scroll'))
    await flushPromises()
    flushAnimationFrame()
    await flushPromises()
    expect(tooltip.style.left).toBe('443px')
    expect(tooltip.style.top).toBe('212px')
  })

  it('hides stale tooltip statistics when activity data refreshes', async () => {
    const wrapper = mountHeatmap({
      data: makeResponse({
        '2026-09-03': { requests: 1, total_tokens: 100, actual_cost: 1 },
      }),
    })
    const cell = wrapper.get('[data-date="2026-09-03"]')
    const tooltip = setTooltipSize(130, 80)
    mockRect(cell.element, { left: 300, top: 200, width: 16, height: 16 })

    await cell.trigger('pointerdown', { pointerType: 'touch' })
    await cell.trigger('pointerup', { pointerType: 'touch' })
    await cell.trigger('click')
    flushAnimationFrame()
    await flushPromises()
    expect(tooltip.textContent).toContain('请求次数: 1 次')

    await wrapper.setProps({
      data: makeResponse({
        '2026-09-03': { requests: 9, total_tokens: 900, actual_cost: 9 },
      }),
    })
    await flushPromises()
    expect(tooltip.style.display).toBe('none')

    const updatedCell = wrapper.get('[data-date="2026-09-03"]')
    mockRect(updatedCell.element, { left: 300, top: 200, width: 16, height: 16 })
    await updatedCell.trigger('pointerover', { pointerType: 'mouse' })
    expect(tooltip.textContent).toContain('请求次数: 9 次')
    expect(tooltip.textContent).not.toContain('请求次数: 1 次')
  })

  it('restores the outward hover outline and coordinated outer shadow without transforms', () => {
    const wrapper = mountHeatmap()
    const cell = wrapper.get('.activity-cell[data-date]').element as HTMLElement
    const tooltip = document.body.querySelector<HTMLElement>('[data-test="activity-tooltip"]')!
    const hoverStyle = getHeatmapStyleText().match(
      /\.activity-grid \.activity-cell:hover,[\s\S]*?\.activity-grid \.activity-cell-active\s*\{([^}]*)\}/,
    )?.[1]

    expect(hoverStyle).toContain(
      'outline: 2px solid var(--activity-hover-outline-color);',
    )
    expect(hoverStyle).toContain('outline-offset: 1px;')
    expect(hoverStyle).toContain(
      'box-shadow: 0 0 0 1px var(--activity-hover-shadow-color);',
    )
    expect(hoverStyle).not.toContain('inset')
    expect(hoverStyle).not.toContain('transform:')
    expect(getHeatmapStyleText()).toContain('--activity-hover-shadow-color: rgb(255 255 255);')
    expect(getHeatmapStyleText()).toMatch(
      /:global\(\.dark \.activity-heatmap\)\s*\{[^}]*--activity-hover-shadow-color:\s*rgb\(30 41 59\);/,
    )
    expect(cell.style.transform).toBe('')
    expect(cell.style.transition).toBe('')
    expect(tooltip.style.pointerEvents).toBe('none')
  })

  it('does not schedule the loading overlay during SSR without window', async () => {
    vi.stubGlobal('window', undefined)

    await expect(
      renderToString(createSSRApp(UserDashboardActivityHeatmap, { data: null, loading: true })),
    ).resolves.not.toContain('data-test="activity-loading-overlay"')
  })

  it('delays the first-load overlay and never covers cached data during refresh', async () => {
    vi.useFakeTimers()
    const wrapper = mountHeatmap({ data: null, loading: true })

    expect(wrapper.findAll('.activity-cell[data-date]')).toHaveLength(365)
    expect(wrapper.find('[data-test="activity-loading-overlay"]').exists()).toBe(false)

    await vi.advanceTimersByTimeAsync(179)
    expect(wrapper.find('[data-test="activity-loading-overlay"]').exists()).toBe(false)

    await vi.advanceTimersByTimeAsync(1)
    expect(wrapper.find('[data-test="activity-loading-overlay"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('数据统计中')

    await wrapper.setProps({ data: makeResponse(), loading: true })
    await flushPromises()
    expect(wrapper.find('[data-test="activity-loading-overlay"]').exists()).toBe(false)
    expect(wrapper.findAll('.activity-cell[data-date]')).toHaveLength(365)
  })

  it('does not flash the overlay for a quick first response', async () => {
    vi.useFakeTimers()
    const wrapper = mountHeatmap({ data: null, loading: true })

    await wrapper.setProps({ data: makeResponse(), loading: false })
    await vi.advanceTimersByTimeAsync(250)

    expect(wrapper.find('[data-test="activity-loading-overlay"]').exists()).toBe(false)
  })

  it('scrolls a narrow viewport to the most recent dates when the range changes', async () => {
    const wrapper = mountHeatmap({
      data: makeResponse({}, '2024-01-01', '2024-12-30'),
    })
    const scroll = wrapper.get('[data-test="activity-scroll"]').element as HTMLElement
    Object.defineProperty(scroll, 'scrollWidth', { configurable: true, value: 900 })
    Object.defineProperty(scroll, 'clientWidth', { configurable: true, value: 300 })

    await wrapper.setProps({ data: makeResponse() })
    await flushPromises()

    expect(scroll.scrollLeft).toBe(600)
  })

  it('cleans listeners, animation work, and the loading timer before unmount', async () => {
    vi.useFakeTimers()
    const clearTimeoutSpy = vi.spyOn(window, 'clearTimeout')
    const removeWindowListenerSpy = vi.spyOn(window, 'removeEventListener')
    const wrapper = mountHeatmap({ data: null, loading: true })
    const observer = resizeObservers[0]
    const scroll = wrapper.get('[data-test="activity-scroll"]').element as HTMLElement
    const removeScrollListenerSpy = vi.spyOn(scroll, 'removeEventListener')
    const cell = wrapper.get('.activity-cell[data-date]')

    await cell.trigger('pointerover', { pointerType: 'mouse' })
    expect(animationFrames.size).toBe(1)

    wrapper.unmount()

    expect(observer.disconnect).toHaveBeenCalledTimes(1)
    expect(cancelAnimationFrame).toHaveBeenCalledTimes(1)
    expect(clearTimeoutSpy).toHaveBeenCalled()
    expect(removeWindowListenerSpy).toHaveBeenCalledWith('scroll', expect.any(Function))
    expect(removeScrollListenerSpy).toHaveBeenCalledWith('scroll', expect.any(Function))
    expect(animationFrames.size).toBe(0)
  })

  it('does not schedule a tooltip frame from queued nextTick work after unmount', async () => {
    const wrapper = mountHeatmap()
    const cell = wrapper.get('.activity-cell[data-date]')

    void cell.trigger('pointerover', { pointerType: 'mouse' })
    wrapper.unmount()
    await flushPromises()

    expect(requestAnimationFrame).not.toHaveBeenCalled()
    expect(animationFrames.size).toBe(0)
  })
})
