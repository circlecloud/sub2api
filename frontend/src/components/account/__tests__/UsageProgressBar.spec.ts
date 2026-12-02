import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import UsageProgressBar from '../UsageProgressBar.vue'
import { formatDateTime } from '@/utils/format'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key
    })
  }
})

describe('UsageProgressBar', () => {
  it.each([
    [0.021136, '0.02%'],
    [1.983255, '1.98%'],
    [0.000001, '<0.01%'],
    [0, '0%'],
    [100, '100%'],
  ])('preserves quota utilization %s with precisePercent', (utilization, expected) => {
    const wrapper = mount(UsageProgressBar, {
      props: { label: 'Claude', utilization, color: 'amber', precisePercent: true }
    })
    expect(wrapper.text()).toContain(expected)
    wrapper.unmount()
  })

  it('keeps default percentage rounding for other usage bars', () => {
    const wrapper = mount(UsageProgressBar, {
      props: { label: '5h', utilization: 0.021136, color: 'amber' }
    })
    expect(wrapper.text()).toContain('0%')
    wrapper.unmount()
  })

  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-03-17T00:00:00Z'))
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it.each([undefined, null, { requests: 0, tokens: 0, cost: 0 }, { requests: 0, tokens: 0, cost: 0, user_cost: 0 }])('显式启用时展示空统计 %j，默认保持隐藏', async windowStats => {
    const wrapper = mount(UsageProgressBar, {
      props: { label: '5h', utilization: 0, color: 'indigo', windowStats }
    })
    const badges = () => wrapper.findAll('[class~="gap-1.5"] > span').map(badge => badge.text())
    const original = JSON.stringify(windowStats)
    try {
      expect(wrapper.props('showEmptyStats')).toBe(false)
      expect(badges()).toEqual([])
      await wrapper.setProps({ showEmptyStats: true })
      expect(badges()).toEqual(['0 req', '0', 'A $0.00', 'U $0.00'])
      expect(JSON.stringify(windowStats)).toBe(original)
      expect(wrapper.props('windowStats')).toEqual(windowStats)
      await wrapper.setProps({ showEmptyStats: false })
      expect(badges()).toEqual([])
    } finally { wrapper.unmount() }
  })

  it.each([false, true])('有效统计保留原始数值 showEmptyStats=%s', async showEmptyStats => {
    const windowStats = { requests: 9, tokens: 900, cost: 1.23, user_cost: 4.56 }
    const wrapper = mount(UsageProgressBar, {
      props: { label: '7d', utilization: 20, color: 'emerald', windowStats, showEmptyStats }
    })
    const badges = () => wrapper.findAll('[class~="gap-1.5"] > span').map(badge => badge.text())
    try {
      expect(badges()).toEqual(['9 req', '900', 'A $1.23', 'U $4.56'])
      expect(wrapper.find('[data-testid="usage-stats-source"]').exists()).toBe(false)
      expect(wrapper.get('.mb-0\\.5').classes()).toEqual(['mb-0.5', 'flex', 'items-center'])
      expect(wrapper.get('[class~="gap-1.5"]').classes()).toEqual([
        'flex', 'items-center', 'gap-1.5', 'text-[9px]', 'text-gray-500', 'dark:text-gray-400'
      ])
      for (const badge of wrapper.findAll('[class~="gap-1.5"] > span')) {
        expect(badge.classes()).toEqual(['rounded', 'bg-gray-100', 'px-1.5', 'py-0.5', 'dark:bg-gray-800'])
      }
      expect(wrapper.get('span[title="usage.accountBilled"]').text()).toBe('A $1.23')
      expect(wrapper.get('span[title="usage.userBilled"]').text()).toBe('U $4.56')
      await wrapper.setProps({ windowStats: { requests: 9, tokens: 900, cost: 1.23 } })
      expect(badges()).toEqual(['9 req', '900', 'A $1.23', ...(showEmptyStats ? ['U $0.00'] : [])])
      expect(windowStats.user_cost).toBe(4.56)
    } finally { wrapper.unmount() }
  })

  it('倒计时悬停显示本地时区的完整重置时间并随窗口更新', async () => {
    const resetsAt = '2026-03-24T07:00:00+08:00'
    const wrapper = mount(UsageProgressBar, {
      props: { label: '7d', utilization: 12, resetsAt, color: 'emerald' }
    })
    const countdown = () => wrapper.get('.gap-1 > span:last-child')
    try {
      expect(countdown().text()).toBe('6d 23h')
      expect(countdown().attributes('title')).toBe(formatDateTime('2026-03-23T23:00:00Z'))
      await vi.advanceTimersByTimeAsync(60 * 60 * 1000)
      expect(countdown().text()).toBe('6d 22h')
      expect(countdown().attributes('title')).toBe(formatDateTime(resetsAt))
      await wrapper.setProps({ resetsAt: '2026-03-17T03:30:00Z' })
      expect(countdown().text()).toBe('2h 30m')
      expect(countdown().attributes('title')).toBe(formatDateTime('2026-03-17T03:30:00Z'))
    } finally { wrapper.unmount() }
  })

  it.each([undefined, null, '', 'invalid-date'])('缺失或无效重置时间不显示错误悬停时间：%s', resetsAt => {
    const wrapper = mount(UsageProgressBar, {
      props: { label: '7d', utilization: 0, resetsAt, showNowWhenIdle: true, color: 'emerald' }
    })
    try {
      const countdown = wrapper.get('.gap-1 > span:last-child')
      expect(countdown.attributes('title')).toBeUndefined()
      expect(countdown.text()).toBe(resetsAt ? '-' : 'usage.resetNow')
    } finally { wrapper.unmount() }
  })

  it('showNowWhenIdle=true 且利用率为 0 但有未来 resetsAt 时显示倒计时', () => {
    const wrapper = mount(UsageProgressBar, {
      props: {
        label: '5h',
        utilization: 0,
        resetsAt: '2026-03-17T02:30:00Z',
        showNowWhenIdle: true,
        color: 'indigo'
      }
    })

    expect(wrapper.text()).toContain('2h 30m')
    expect(wrapper.text()).not.toContain('usage.resetNow')
  })

  it('showNowWhenIdle=true 但利用率大于 0 时显示倒计时', () => {
    const wrapper = mount(UsageProgressBar, {
      props: {
        label: '7d',
        utilization: 12,
        resetsAt: '2026-03-17T02:30:00Z',
        showNowWhenIdle: true,
        color: 'emerald'
      }
    })

    expect(wrapper.text()).toContain('2h 30m')
    expect(wrapper.text()).not.toContain('usage.resetNow')
    expect(wrapper.text()).not.toContain('usage.resetPending')
  })

  it.each(['文生图', '更长的中文窗口名称'])('中文标签 %s 保持至少 44px 且可不换行扩容', label => {
    const wrapper = mount(UsageProgressBar, {
      props: {
        label,
        utilization: 20,
        resetsAt: '2026-03-17T02:30:00Z',
        color: 'indigo'
      }
    })

    try {
      const badge = wrapper.get('[data-testid="usage-progress-label"]')
      expect(badge.text()).toBe(label)
      expect(badge.classes()).toContain('whitespace-nowrap')
      expect(badge.classes()).toContain('min-w-[44px]')
      expect(badge.classes()).not.toContain('w-[44px]')
      expect(badge.classes()).not.toContain('truncate')
    } finally { wrapper.unmount() }
  })

  it('showNowWhenIdle=false 时保持原有倒计时行为', () => {
    const wrapper = mount(UsageProgressBar, {
      props: {
        label: '1d',
        utilization: 0,
        resetsAt: '2026-03-17T02:30:00Z',
        showNowWhenIdle: false,
        color: 'indigo'
      }
    })

    expect(wrapper.text()).toContain('2h 30m')
    expect(wrapper.text()).not.toContain('usage.resetNow')
  })

  it('refreshes an active window countdown when a background tab becomes visible', async () => {
    const wrapper = mount(UsageProgressBar, {
      props: {
        label: '5h',
        utilization: 12,
        resetsAt: '2026-03-17T02:30:00Z',
        color: 'indigo'
      }
    })

    expect(wrapper.text()).toContain('2h 30m')
    // Background tabs can throttle the periodic timer while time advances.
    vi.setSystemTime(new Date('2026-03-17T01:00:00Z'))
    document.dispatchEvent(new Event('visibilitychange'))
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).toContain('1h 30m')
    wrapper.unmount()
  })

  it('resetsAt 已过期且利用率大于 0 时显示「待刷新」', () => {
    const wrapper = mount(UsageProgressBar, {
      props: {
        label: '5h',
        utilization: 53,
        // 早于 fake system time 2026-03-17T00:00:00Z
        resetsAt: '2026-03-16T22:00:00Z',
        color: 'indigo'
      }
    })

    expect(wrapper.text()).toContain('usage.resetPending')
    expect(wrapper.text()).not.toContain('usage.resetNow')
  })

  it('resetsAt 已过期且利用率为 0 时仍显示「现在」', () => {
    const wrapper = mount(UsageProgressBar, {
      props: {
        label: '5h',
        utilization: 0,
        resetsAt: '2026-03-16T22:00:00Z',
        color: 'indigo'
      }
    })

    expect(wrapper.text()).toContain('usage.resetNow')
    expect(wrapper.text()).not.toContain('usage.resetPending')
  })

  it.each([[100, 'green'], [50, 'amber'], [20, 'red']] as const)('剩余容量 %s%% 保持 %s 配色和填充比例', (utilization, color) => {
    const wrapper = mount(UsageProgressBar, {
      props: {
        label: 'Req',
        utilization,
        remainingCapacity: true,
        color: 'indigo'
      }
    })

    try {
      expect(wrapper.text()).toContain(`${utilization}%`)
      expect(wrapper.get('.h-1\\.5 > div').attributes('style')).toContain(`width: ${utilization}%`)
      expect(wrapper.get('.h-1\\.5 > div').classes()).toContain(`bg-${color}-500`)
    } finally { wrapper.unmount() }
  })

  it('剩余容量模式在低量和耗尽时缩短并变红', async () => {
    const wrapper = mount(UsageProgressBar, {
      props: {
        label: 'Req',
        utilization: 15,
        remainingCapacity: true,
        color: 'indigo'
      }
    })

    expect(wrapper.text()).toContain('15%')
    expect(wrapper.get('.h-1\\.5 > div').attributes('style')).toContain('width: 15%')
    expect(wrapper.get('.h-1\\.5 > div').classes()).toContain('bg-red-500')

    await wrapper.setProps({ utilization: 0 })

    expect(wrapper.text()).toContain('0%')
    expect(wrapper.get('.h-1\\.5 > div').attributes('style')).toContain('width: 0%')
    expect(wrapper.get('.h-1\\.5 > div').classes()).toContain('bg-red-500')
  })

  it('默认利用率模式仍把超限显示为满格红色', () => {
    const wrapper = mount(UsageProgressBar, {
      props: {
        label: '5h',
        utilization: 120,
        color: 'indigo'
      }
    })

    expect(wrapper.text()).toContain('120%')
    expect(wrapper.get('.h-1\\.5 > div').attributes('style')).toContain('width: 100%')
    expect(wrapper.get('.h-1\\.5 > div').classes()).toContain('bg-red-500')
  })

  it('默认利用率模式按 75/90 阈值提前预警分级', () => {
    const mountAt = (utilization: number) =>
      mount(UsageProgressBar, {
        props: { label: '5h', utilization, color: 'indigo' }
      })

    // 条形配色：74 绿 / 75 与 89 黄 / 90 红
    expect(mountAt(74).get('.h-1\\.5 > div').classes()).toContain('bg-green-500')
    expect(mountAt(75).get('.h-1\\.5 > div').classes()).toContain('bg-amber-500')
    expect(mountAt(89).get('.h-1\\.5 > div').classes()).toContain('bg-amber-500')
    expect(mountAt(90).get('.h-1\\.5 > div').classes()).toContain('bg-red-500')

    // 百分比文本同步分级
    expect(mountAt(74).get('.h-1\\.5 + span').classes()).toContain('text-gray-600')
    expect(mountAt(75).get('.h-1\\.5 + span').classes()).toContain('text-amber-600')
    expect(mountAt(89).get('.h-1\\.5 + span').classes()).toContain('text-amber-600')
    expect(mountAt(90).get('.h-1\\.5 + span').classes()).toContain('text-red-600')
  })

  it.each([
    ['5h', 'indigo'],
    ['7d', 'emerald'],
    ['7d S', 'purple'],
    ['Claude', 'amber']
  ] as const)('固定标签 %s 保持原 %s 配色、至少 44px 标签、64px 轨道与 32px 百分比', (label, color) => {
    const wrapper = mount(UsageProgressBar, {
      props: { label, utilization: 30, color }
    })

    try {
      const badge = wrapper.get('[data-testid="usage-progress-label"]')
      expect(badge.text()).toBe(label)
      expect(badge.classes()).toEqual([
        'min-w-[44px]', 'shrink-0', 'whitespace-nowrap', 'rounded', 'px-1', 'text-center', 'text-[10px]', 'font-medium',
        `bg-${color}-100`, `text-${color}-700`, `dark:bg-${color}-900/40`, `dark:text-${color}-300`
      ])
      expect(badge.classes()).not.toContain('max-w-[72px]')
      expect(badge.classes()).not.toContain('w-[44px]')
      expect(wrapper.get('.gap-1').classes()).toEqual(['flex', 'items-center', 'gap-1'])
      expect(wrapper.get('.h-1\\.5').classes()).toEqual([
        'h-1.5', 'w-16', 'shrink-0', 'overflow-hidden', 'rounded-full', 'bg-gray-200', 'dark:bg-gray-700'
      ])

      const percent = wrapper.get('.h-1\\.5 + span')
      expect(percent.text()).toBe('30%')
      expect(percent.classes()).toEqual([
        'w-[32px]', 'shrink-0', 'text-right', 'text-[10px]', 'font-medium', 'text-gray-600', 'dark:text-gray-400'
      ])
    } finally { wrapper.unmount() }
  })

  it('触摸仅在有效轻点后的click选择，滑动与取消不选中，兼容鼠标事件不跳历史', () => {
    const wrapper = mount(UsageProgressBar, { props: { label: 'Claude', color: 'amber', utilization: 20,
      sourceSelectable: true, sourceLabel: 'Claude weekly' } })
    const root = wrapper.element
    const label = wrapper.get('[data-testid="usage-progress-label"]').element
    const fire = (type: string, x = 10) => root.dispatchEvent(Object.assign(
      new MouseEvent(type, { bubbles: true, clientX: x, clientY: 10, detail: type === 'click' ? 1 : 0 }),
      { pointerType: 'touch', pointerId: 1 }
    ))
    try {
      fire('pointerdown')
      expect(wrapper.emitted('source-select')).toBeUndefined()
      fire('pointerup')
      expect(wrapper.emitted('source-select')).toBeUndefined()
      fire('click')
      expect(wrapper.emitted('source-select')).toEqual([['touch']])
      label.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      root.dispatchEvent(new MouseEvent('click', { detail: 1, bubbles: true }))
      expect(wrapper.emitted('source-activate')).toBeUndefined()
      fire('pointerdown')
      fire('pointermove', 60)
      fire('pointerup', 60)
      fire('click', 60)
      fire('pointerdown')
      fire('pointercancel')
      fire('pointerup')
      fire('click')
      expect(wrapper.emitted('source-select')).toEqual([['touch']])
      label.dispatchEvent(Object.assign(new MouseEvent('pointerover', { bubbles: true }), { pointerType: 'mouse' }))
      label.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
      label.dispatchEvent(new MouseEvent('click', { detail: 1, bubbles: true }))
      expect(wrapper.emitted('source-select')).toEqual([['touch'], ['hover', expect.any(MouseEvent)]])
      expect(wrapper.emitted('source-activate')).toEqual([[label]])
    } finally { wrapper.unmount() }
  })

  it('labelWidth=auto 时标签限宽截断左对齐，百分比列保持不变', () => {
    const wrapper = mount(UsageProgressBar, {
      props: {
        label: 'Pro/7 天',
        utilization: 30,
        color: 'purple',
        labelWidth: 'auto'
      }
    })

    const label = wrapper.get('.gap-1 > span')
    expect(label.text()).toBe('Pro/7 天')
    expect(label.classes()).toEqual([
      'max-w-[72px]', 'shrink-0', 'truncate', 'rounded', 'px-1', 'text-left', 'text-[10px]', 'font-medium',
      'bg-purple-100', 'text-purple-700', 'dark:bg-purple-900/40', 'dark:text-purple-300'
    ])
    expect(label.classes()).not.toContain('w-[44px]')
    expect(label.classes()).not.toContain('min-w-[44px]')
    expect(label.classes()).not.toContain('text-center')
    expect(wrapper.get('.h-1\\.5').classes()).toContain('w-16')

    const percent = wrapper.get('.h-1\\.5 + span')
    expect(percent.classes()).toContain('w-[32px]')
    expect(percent.classes()).toContain('text-right')
    wrapper.unmount()
  })
})
