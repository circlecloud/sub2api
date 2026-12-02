import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import SubscriptionsView from '../SubscriptionsView.vue'

const {
  getMySubscriptions,
  getResetOptions,
  resetQuota,
  showError,
  showSuccess,
  routerPush,
  formatDateTimeToMinute,
} = vi.hoisted(() => ({
  getMySubscriptions: vi.fn(),
  getResetOptions: vi.fn(),
  resetQuota: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
  routerPush: vi.fn(),
  formatDateTimeToMinute: vi.fn(),
}))

vi.mock('@/api/subscriptions', () => ({
  default: {
    getMySubscriptions,
  },
  getResetOptions,
  resetQuota,
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess,
  }),
}))

vi.mock('@/utils/format', () => ({
  formatDateTimeToMinute,
}))

vi.mock('vue-router', async () => {
  const actual = await vi.importActual<typeof import('vue-router')>('vue-router')
  return {
    ...actual,
    useRouter: () => ({
      push: routerPush,
    }),
  }
})

const messages: Record<string, string> = {
  'userSubscriptions.buyMoreSubscriptions': '购买更多订阅',
  'userSubscriptions.noActiveSubscriptions': '暂无活跃订阅',
  'userSubscriptions.noActiveSubscriptionsDesc': '购买订阅后会显示在这里',
  'userSubscriptions.status.active': '活跃',
  'userSubscriptions.status.expired': '已过期',
  'userSubscriptions.expires': '到期时间',
  'userSubscriptions.daily': '日限额',
  'userSubscriptions.weekly': '周限额',
  'userSubscriptions.monthly': '月限额',
  'userSubscriptions.resetQuota': '重置额度',
  'userSubscriptions.resetQuotaTitle': '重置额度',
  'userSubscriptions.resetQuotaDesc': '当任意限额用量达到 95% 后，可消耗订阅时长来重置用量限额',
  'userSubscriptions.daysRemaining': '剩余 {days} 天',
  'userSubscriptions.remainingDuration': '剩余 {days} 天 {hours} 小时',
  'userSubscriptions.remainingHours': '剩余 {hours} 小时',
  'userSubscriptions.remainingHoursMinutes': '剩余 {hours} 小时 {minutes} 分钟',
  'userSubscriptions.remainingMinutes': '剩余 {minutes} 分钟',
  'userSubscriptions.resetQuotaCost': '消耗 {days} 天',
  'userSubscriptions.resetDaily': '日限额',
  'userSubscriptions.resetWeekly': '周限额',
  'userSubscriptions.resetMonthly': '月限额',
  'userSubscriptions.resetQuotaWastefulBadge': '可能浪费',
  'userSubscriptions.resetQuotaWastefulWarning': '以下未达到 95% 的维度也会被重置：{dimensions}',
  'userSubscriptions.resetQuotaConfirm': '确认重置',
  'userSubscriptions.resetQuotaConfirmMsg': '确认消耗 {days} 天时长重置额度？重置维度：{resets}',
  'userSubscriptions.resetQuotaSuccessWithDates': '额度重置成功，已消耗 {days} 天，到期时间已从 {from} 调整为 {to}',
  'userSubscriptions.resetQuotaSuccess': '额度重置成功，消耗了 {days} 天时长',
  'userSubscriptions.resetQuotaFailed': '额度重置失败',
  'userSubscriptions.resetQuotaNoOptions': '当前没有可用的重置选项',
  'userSubscriptions.resetQuotaInsufficientDays': '剩余时长不足，至少需要剩余超过 {days} 天',
  'userSubscriptions.resetQuotaDisabledTip': '需要任意一个限额用量达到 95% 后才能重置',
  'userSubscriptions.resetIn': '{time} 后重置',
  'userSubscriptions.windowNotActive': '窗口未激活',
  'payment.renewNow': '立即续费',
  'common.cancel': '取消',
  'common.today': '今天',
  'common.tomorrow': '明天',
}

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => {
        const template = messages[key] ?? key
        return Object.entries(params ?? {}).reduce(
          (text, [name, value]) => text.replaceAll(`{${name}}`, String(value)),
          template,
        )
      },
    }),
  }
})

function expiredSubscriptionFixture() {
  return {
    id: 42,
    user_id: 7,
    group_id: 3,
    status: 'expired',
    daily_usage_usd: 0,
    weekly_usage_usd: 0,
    monthly_usage_usd: 0,
    daily_window_start: null,
    weekly_window_start: null,
    monthly_window_start: null,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    expires_at: '2025-01-01T00:00:00Z',
    group: {
      id: 3,
      name: 'OpenAI Pro',
      description: 'OpenAI 套餐',
      platform: 'openai',
      daily_limit_usd: null,
      weekly_limit_usd: null,
      monthly_limit_usd: null,
    },
  }
}

function nearlyResettableSubscriptionFixture() {
  return {
    id: 44,
    user_id: 7,
    group_id: 10,
    status: 'active',
    daily_usage_usd: 4.75,
    weekly_usage_usd: 0,
    monthly_usage_usd: 0,
    daily_window_start: '2026-05-11T00:00:00Z',
    weekly_window_start: null,
    monthly_window_start: null,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    expires_at: '2026-06-01T00:00:00Z',
    group: {
      id: 10,
      name: 'OpenAI Near Limit',
      description: 'OpenAI 套餐',
      platform: 'openai',
      daily_limit_usd: 5,
      weekly_limit_usd: null,
      monthly_limit_usd: null,
    },
  }
}

function resettableSubscriptionFixture() {
  return {
    id: 43,
    user_id: 7,
    group_id: 9,
    status: 'active',
    daily_usage_usd: 1,
    weekly_usage_usd: 2,
    monthly_usage_usd: 10,
    daily_window_start: '2026-05-11T00:00:00Z',
    weekly_window_start: '2026-05-11T00:00:00Z',
    monthly_window_start: '2026-05-01T00:00:00Z',
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    expires_at: '2026-06-01T00:00:00Z',
    group: {
      id: 9,
      name: 'OpenAI Pro',
      description: 'OpenAI 套餐',
      platform: 'openai',
      daily_limit_usd: 5,
      weekly_limit_usd: 20,
      monthly_limit_usd: 10,
    },
  }
}

const mountSubscriptionsView = () => mount(SubscriptionsView, {
  global: {
    stubs: {
      AppLayout: { template: '<div><slot /></div>' },
      Icon: true,
      HelpTooltip: { template: '<div><slot name="trigger" /></div>' },
      Teleport: { template: '<div><slot /></div>' },
    },
  },
})

describe('SubscriptionsView', () => {
  beforeEach(() => {
    getMySubscriptions.mockReset()
    getResetOptions.mockReset()
    resetQuota.mockReset()
    showError.mockReset()
    showSuccess.mockReset()
    routerPush.mockReset().mockResolvedValue(undefined)
    formatDateTimeToMinute.mockReset().mockImplementation((date: string | Date) => {
      const iso = typeof date === 'string' ? date : date.toISOString()
      return iso.replace('T', ' ').slice(0, 16)
    })
  })

  it('shows shared targets and unavailable IDs without falling back to the source group', async () => {
    getMySubscriptions.mockResolvedValue([{ ...expiredSubscriptionFixture(),
      usable_group_ids: [20, 21],
      usable_groups: [
        { id: 20, name: 'Target B', platform: 'openai', status: 'active' },
        { id: 21, name: 'Deleted target', platform: '', status: 'unavailable' },
      ],
    }])
    const wrapper = mountSubscriptionsView()
    await flushPromises()
    const scope = wrapper.get('[data-testid="subscription-usable-groups"]')
    expect(scope.text()).toContain('Target B')
    expect(scope.text()).toContain('Deleted target · payment.planCard.groupUnavailable')
    expect(scope.text()).toContain('payment.planCard.sharedQuota')
    expect(scope.text()).not.toContain('OpenAI Pro')
  })

  it('shows the source group for an empty shared scope', async () => {
    getMySubscriptions.mockResolvedValue([{ ...expiredSubscriptionFixture(), usable_group_ids: [], usable_groups: [] }])
    const wrapper = mountSubscriptionsView()
    await flushPromises()
    expect(wrapper.get('[data-testid="subscription-usable-groups"]').text()).toContain('OpenAI Pro')
  })

  it('shows a top buy-more-subscriptions button that opens the subscription purchase tab', async () => {
    getMySubscriptions.mockResolvedValue([expiredSubscriptionFixture()])

    const wrapper = mountSubscriptionsView()

    await flushPromises()

    const buttons = wrapper.findAll('button')
    expect(buttons[0].text()).toBe('购买更多订阅')

    await buttons[0].trigger('click')

    expect(routerPush).toHaveBeenCalledWith({ path: '/purchase', query: { tab: 'subscription' } })
  })

  it('enables quota reset once any usage reaches ninety-five percent', async () => {
    getMySubscriptions.mockResolvedValue([nearlyResettableSubscriptionFixture()])

    const wrapper = mountSubscriptionsView()
    await flushPromises()

    const resetButton = wrapper.findAll('button').find(button => button.text() === '重置额度')
    expect(resetButton?.attributes('disabled')).toBeUndefined()
  })

  it('shows a renew button for expired subscriptions', async () => {
    getMySubscriptions.mockResolvedValue([expiredSubscriptionFixture()])

    const wrapper = mountSubscriptionsView()

    await flushPromises()

    const renewButton = wrapper.findAll('button').find(button => button.text() === '立即续费')

    expect(renewButton?.exists()).toBe(true)
  })

  it('formats same-day subscription expiry as today with remaining hours and minute precision', async () => {
    vi.useFakeTimers()
    const expires = new Date(2026, 4, 11, 15, 30)
    vi.setSystemTime(new Date(2026, 4, 11, 10))
    formatDateTimeToMinute.mockReturnValue('2026-05-11 15:30')
    try {
      getMySubscriptions.mockResolvedValue([])
      const wrapper = mountSubscriptionsView()
      await flushPromises()

      const setupState = (wrapper.vm as any).$?.setupState
      expect(setupState.formatRemainingDuration(expires.toISOString())).toBe('剩余 5 小时 30 分钟')
      expect(setupState.formatExpirationDate(expires.toISOString())).toBe('2026-05-11 15:30 (今天)')
    } finally {
      vi.useRealTimers()
    }
  })

  it('formats next-calendar-day expiry as tomorrow even when less than twenty-four hours remain', async () => {
    vi.useFakeTimers()
    const expires = new Date(2026, 4, 12, 1, 30)
    vi.setSystemTime(new Date(2026, 4, 11, 20))
    formatDateTimeToMinute.mockReturnValue('2026-05-12 01:30')
    try {
      getMySubscriptions.mockResolvedValue([])
      const wrapper = mountSubscriptionsView()
      await flushPromises()

      const setupState = (wrapper.vm as any).$?.setupState
      expect(setupState.formatRemainingDuration(expires.toISOString())).toBe('剩余 5 小时 30 分钟')
      expect(setupState.formatExpirationDate(expires.toISOString())).toBe('2026-05-12 01:30 (明天)')
    } finally {
      vi.useRealTimers()
    }
  })

  it('formats quota countdowns from authoritative reset times across DST boundaries', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-03-07T12:00:00Z'))
    try {
      getMySubscriptions.mockResolvedValue([])
      const wrapper = mountSubscriptionsView()
      await flushPromises()

      const setupState = (wrapper.vm as any).$?.setupState
      const subscription = {
        ...resettableSubscriptionFixture(),
        weekly_window_start: '2026-03-07T05:00:00Z',
        weekly_reset_time: '2026-03-14T04:00:00Z',
      }

      expect(setupState.formatResetTime(subscription, 'weekly')).toBe('6d 16h')
    } finally {
      vi.useRealTimers()
    }
  })

  it('shows a wasteful badge and amber confirmation warning for WASTEFUL_RESET options', async () => {
    getMySubscriptions.mockResolvedValue([resettableSubscriptionFixture()])
    getResetOptions.mockResolvedValue({
      remaining_days: 30,
      expires_at: '2026-06-01T00:00:00Z',
      reached_limits: ['monthly'],
      options: [{
        plan_id: 1,
        plan_name: '全量重置',
        cost_days: 7,
        resets: ['daily', 'weekly', 'monthly'],
        available: true,
        warning: 'WASTEFUL_RESET',
      }],
    })

    const wrapper = mountSubscriptionsView()
    await flushPromises()

    await wrapper.findAll('button').find(button => button.text() === '重置额度')!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('可能浪费')

    await wrapper.findAll('.rounded-lg.border').find(card => card.text().includes('全量重置'))!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('以下未达到 95% 的维度也会被重置：日限额、周限额')
    expect(wrapper.find('.bg-amber-50').exists()).toBe(true)
  })

  it('shows the minimum remaining days required when reset option is unavailable', async () => {
    getMySubscriptions.mockResolvedValue([nearlyResettableSubscriptionFixture()])
    getResetOptions.mockResolvedValue({
      remaining_days: 1,
      expires_at: '2026-05-12T00:00:00Z',
      reached_limits: ['daily'],
      options: [{
        plan_id: 2,
        plan_name: '三天重置包',
        cost_days: 3,
        required_remaining_days: 4,
        resets: ['daily'],
        available: false,
      }],
    })

    const wrapper = mountSubscriptionsView()
    await flushPromises()

    await wrapper.findAll('button').find(button => button.text() === '重置额度')!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('剩余时长不足，至少需要剩余超过 4 天')
  })

  it('does not show a wasteful badge or warning when reset option has no warning', async () => {
    getMySubscriptions.mockResolvedValue([resettableSubscriptionFixture()])
    getResetOptions.mockResolvedValue({
      remaining_days: 30,
      expires_at: '2026-06-01T00:00:00Z',
      reached_limits: ['monthly'],
      options: [{
        plan_id: 1,
        plan_name: '月限额重置',
        cost_days: 3,
        resets: ['monthly'],
        available: true,
      }],
    })

    const wrapper = mountSubscriptionsView()
    await flushPromises()

    await wrapper.findAll('button').find(button => button.text() === '重置额度')!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).not.toContain('可能浪费')

    await wrapper.findAll('.rounded-lg.border').find(card => card.text().includes('月限额重置'))!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).not.toContain('以下未达到 95% 的维度也会被重置')
  })

  it('uses previous and new expiration dates in reset success toast', async () => {
    getMySubscriptions.mockResolvedValue([resettableSubscriptionFixture()])
    getResetOptions.mockResolvedValue({
      remaining_days: 30,
      expires_at: '2026-06-01T00:00:00Z',
      reached_limits: ['monthly'],
      options: [{
        plan_id: 1,
        plan_name: '月限额重置',
        cost_days: 7,
        resets: ['monthly'],
        available: true,
      }],
    })
    resetQuota.mockResolvedValue({
      subscription: resettableSubscriptionFixture(),
      days_consumed: 7,
      resets: ['monthly'],
      previous_expires_at: '2026-06-01T00:17:34Z',
      new_expires_at: '2026-05-25T12:45:59Z',
      note: 'quota reset',
    })

    const wrapper = mountSubscriptionsView()
    await flushPromises()

    await wrapper.findAll('button').find(button => button.text() === '重置额度')!.trigger('click')
    await flushPromises()
    await wrapper.findAll('.rounded-lg.border').find(card => card.text().includes('月限额重置'))!.trigger('click')
    await flushPromises()
    await wrapper.findAll('button').find(button => button.text() === '确认重置')!.trigger('click')
    await flushPromises()

    expect(formatDateTimeToMinute).toHaveBeenCalledWith('2026-06-01T00:17:34Z')
    expect(formatDateTimeToMinute).toHaveBeenCalledWith('2026-05-25T12:45:59Z')
    expect(showSuccess).toHaveBeenCalledWith(
      '额度重置成功，已消耗 7 天，到期时间已从 2026-06-01 00:17 调整为 2026-05-25 12:45',
    )
  })
})
