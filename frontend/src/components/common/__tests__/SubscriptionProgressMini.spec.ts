import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'

import SubscriptionProgressMini from '../SubscriptionProgressMini.vue'
import { useSubscriptionStore } from '@/stores/subscriptions'
import type { UserSubscription } from '@/types'

const { getActiveSubscriptions } = vi.hoisted(() => ({
  getActiveSubscriptions: vi.fn(),
}))

vi.mock('@/api/subscriptions', () => ({
  default: {
    getActiveSubscriptions,
  },
}))

const messages: Record<string, string> = {
  'subscriptionProgress.title': '我的订阅',
  'subscriptionProgress.viewDetails': '查看订阅详情',
  'subscriptionProgress.activeCount': '{count} 个有效订阅',
  'subscriptionProgress.daily': '每日',
  'subscriptionProgress.weekly': '每周',
  'subscriptionProgress.monthly': '每月',
  'subscriptionProgress.daysRemaining': '剩余 {days} 天',
  'subscriptionProgress.remainingDuration': '剩余 {days} 天 {hours} 小时',
  'subscriptionProgress.remainingHoursMinutes': '剩余 {hours} 小时 {minutes} 分钟',
  'subscriptionProgress.remainingMinutes': '剩余 {minutes} 分钟',
  'subscriptionProgress.expired': '已过期',
  'subscriptionProgress.expiresToday': '今天到期',
  'subscriptionProgress.expiresTomorrow': '明天到期',
  'subscriptionProgress.viewAll': '查看全部订阅',
  'subscriptionProgress.unlimited': '无限制',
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

function subscriptionFixture(overrides: Partial<UserSubscription> = {}): UserSubscription {
  return {
    id: 1,
    user_id: 1,
    group_id: 10,
    status: 'active',
    daily_usage_usd: 0,
    weekly_usage_usd: 0,
    monthly_usage_usd: 0,
    daily_window_start: null,
    weekly_window_start: null,
    monthly_window_start: null,
    created_at: '2026-05-01T00:00:00Z',
    updated_at: '2026-05-01T00:00:00Z',
    expires_at: '2026-05-22T05:00:00Z',
    group: {
      id: 10,
      name: 'OpenAI Pro',
      description: 'OpenAI 套餐',
      platform: 'openai',
      daily_limit_usd: null,
      weekly_limit_usd: null,
      monthly_limit_usd: null,
      rpm_limit: null,
      rate_multiplier: 1,
      priority: 0,
      is_exclusive: false,
      created_at: '2026-05-01T00:00:00Z',
      updated_at: '2026-05-01T00:00:00Z',
    },
    ...overrides,
  }
}

describe('SubscriptionProgressMini', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-05-16T00:00:00Z'))
    setActivePinia(createPinia())
    getActiveSubscriptions.mockReset()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('shows days and hours for subscriptions expiring within 7 days', async () => {
    const subscription = subscriptionFixture()
    getActiveSubscriptions.mockResolvedValue([subscription])

    const store = useSubscriptionStore()
    store.activeSubscriptions = [subscription]

    const wrapper = mount(SubscriptionProgressMini, {
      global: {
        stubs: {
          Icon: true,
          RouterLink: {
            template: '<a><slot /></a>',
          },
        },
      },
    })

    await flushPromises()
    await wrapper.find('button').trigger('click')

    expect(wrapper.text()).toContain('剩余 6 天 5 小时')
    expect(wrapper.text()).not.toContain('剩余 7 天')
  })

  it('shows minutes for subscriptions expiring within 24 hours', async () => {
    const subscription = subscriptionFixture({ expires_at: '2026-05-16T05:30:00Z' })
    getActiveSubscriptions.mockResolvedValue([subscription])

    const store = useSubscriptionStore()
    store.activeSubscriptions = [subscription]

    const wrapper = mount(SubscriptionProgressMini, {
      global: {
        stubs: {
          Icon: true,
          RouterLink: {
            template: '<a><slot /></a>',
          },
        },
      },
    })

    await flushPromises()
    await wrapper.find('button').trigger('click')

    expect(wrapper.text()).toContain('剩余 5 小时 30 分钟')
    expect(wrapper.text()).not.toContain('剩余 0 天 5 小时')
  })
})
