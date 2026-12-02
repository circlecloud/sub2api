import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import type { SubscriptionPlan } from '@/types/payment'
import SubscriptionPlanCard from '../SubscriptionPlanCard.vue'
import GroupBadge from '@/components/common/GroupBadge.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  fallbackWarn: false,
  missingWarn: false,
  messages: {
    en: {
      payment: {
        days: 'days',
        weeks: 'weeks',
        months: 'months',
        perMonth: 'month',
        models: 'Models',
        groupFallback: 'Group #{id}',
        planCard: {
          multiModel: 'Multi-model',
          usableGroups: 'Usable Groups',
          groupUnavailable: 'Unavailable',
          sharedQuota: 'All usable groups share this subscription’s quota',
          group: 'Group',
          dailyLimit: 'Daily',
          weeklyLimit: 'Weekly',
          monthlyLimit: 'Monthly',
          quota: 'Quota',
          rate: 'Rate',
          unlimited: 'Unlimited',
          models: 'Models',
        },
        admin: {
          resetEnabled: 'Reset Eligible',
          resetEnabledHint: 'Usable for quota reset',
        },
        subscribeNow: 'Subscribe now',
        renewNow: 'Renew',
      },
    },
  },
})

const mountPlanCard = (overrides: Partial<SubscriptionPlan> = {}) => {
  const defaultPlan: SubscriptionPlan = {
    id: 1,
    group_id: 2,
    group_platform: 'openai',
    name: '基础套餐',
    description: '适合日常使用',
    price: 10,
    validity_days: 30,
    validity_unit: 'day',
    features: [],
    for_sale: true,
    reset_enabled: false,
    sort_order: 1,
  }

  return mount(SubscriptionPlanCard, {
    props: {
      plan: {
        ...defaultPlan,
        ...overrides,
      },
    },
    global: { plugins: [i18n, createPinia()] },
  })
}

describe('SubscriptionPlanCard', () => {
  it('shows the original group only for empty shared scope', () => {
    const wrapper = mountPlanCard({ group_name: 'Source A', usable_group_ids: [], usable_groups: [] })
    expect(wrapper.get('[data-testid="plan-usable-groups"]').text()).toContain('Source A')
  })

  it('renders configured targets and preserves unavailable nonempty scope', () => {
    const wrapper = mountPlanCard({
      group_name: 'Source A',
      usable_group_ids: [20, 21],
      usable_groups: [{ id: 20, name: 'Target B', platform: 'openai', status: 'active' }],
    })
    const scope = wrapper.get('[data-testid="plan-usable-groups"]')
    expect(scope.text()).toContain('Target B')
    expect(scope.text()).toContain('Unavailable')
    expect(scope.text()).toContain('All usable groups share this subscription’s quota')
    expect(scope.text()).not.toContain('Source A')
  })

  it('uses the actual single target platform for the header and displays real prices and discount', () => {
    const wrapper = mountPlanCard({
      group_platform: 'composite',
      price: 59,
      original_price: 70,
      validity_days: 7,
      usable_group_ids: [20, 21],
      usable_groups: [
        { id: 20, name: 'Codex Official', platform: 'openai', status: 'active', rate_multiplier: 0.25 },
        { id: 21, name: 'Codex Azure', platform: 'openai', status: 'active', rate_multiplier: 2.5 },
      ],
    })
    expect(wrapper.get('[data-testid="plan-platform"]').text()).toBe('OpenAI')
    expect(wrapper.get('h3').classes()).toEqual(expect.arrayContaining(['text-gray-900', 'dark:text-white']))
    expect(wrapper.get('[data-testid="plan-price"] .text-2xl').classes()).toContain('text-emerald-600')
    const price = wrapper.get('[data-testid="plan-price"]')
    expect(price.text()).toContain('$59')
    expect(price.text()).toContain('/ 7days')
    expect(price.text()).toContain('$70')
    expect(price.text()).toContain('-16%')
    expect(wrapper.get('[data-testid="plan-usable-groups"]').text()).toContain('Codex Official · ×0.25')
    expect(wrapper.get('[data-testid="plan-usable-groups"]').text()).toContain('Codex Azure · ×2.5')
  })

  it('uses the multi-model header for multiple actual platforms and wraps full group labels', () => {
    const longName = 'Long configured target name '.repeat(8).trim()
    const wrapper = mountPlanCard({
      group_platform: 'openai',
      usable_group_ids: [20, 21],
      usable_groups: [
        { id: 20, name: longName, platform: 'anthropic', status: 'active', rate_multiplier: 1.4 },
        { id: 21, name: 'Gemini', platform: 'gemini', status: 'active', rate_multiplier: 0.3 },
      ],
    })
    expect(wrapper.get('[data-testid="plan-platform"]').text()).toBe('Multi-model')
    expect(wrapper.get('h3').classes()).toEqual(expect.arrayContaining(['text-gray-900', 'dark:text-white']))
    expect(wrapper.get('[data-testid="plan-price"] .text-2xl').classes()).toContain('text-cyan-700')
    const scope = wrapper.get('[data-testid="plan-usable-groups"]')
    expect(scope.classes()).toEqual(expect.arrayContaining(['rounded-lg', 'bg-gray-50', 'dark:bg-dark-700/50']))
    expect(scope.get('div').classes()).toEqual(expect.arrayContaining(['flex', 'flex-wrap', 'gap-1']))
    expect(scope.text()).toContain(`${longName} · ×1.4`)
    expect(scope.text()).toContain('All usable groups share this subscription’s quota')
    const badges = wrapper.findAllComponents(GroupBadge)
    expect(badges.every(badge => badge.props('truncate') === false && badge.classes().includes('max-w-full'))).toBe(true)
    expect(badges[0].classes()).toContain('bg-amber-50')
    expect(badges[1].classes()).toContain('bg-sky-50')
  })

  it('preserves zero rates, formats decimal rates and omits unknown or unavailable target rates', () => {
    const wrapper = mountPlanCard({
      usable_group_ids: [20, 21, 22, 23],
      usable_groups: [
        { id: 20, name: 'Zero', platform: 'openai', status: 'active', rate_multiplier: 0 },
        { id: 21, name: 'Decimal', platform: 'openai', status: 'active', rate_multiplier: 0.30000000000000004 },
        { id: 22, name: 'Unknown', platform: 'openai', status: 'active' },
        { id: 23, name: 'Unavailable', platform: 'gemini', status: 'unavailable', rate_multiplier: 9 },
      ],
    })
    expect(wrapper.findAllComponents(GroupBadge).map(badge => badge.props('name'))).toEqual([
      'Zero · ×0', 'Decimal · ×0.3', 'Unknown', 'Unavailable · Unavailable',
    ])
    expect(wrapper.get('[data-testid="plan-platform"]').text()).toBe('OpenAI')
    expect(mountPlanCard({ group_name: 'Original', rate_multiplier: 0.6 }).get('[data-testid="plan-usable-groups"]').text()).toContain('Original · ×0.6')
    expect(mountPlanCard({ group_name: 'Original', rate_multiplier: 0 }).get('[data-testid="plan-usable-groups"]').text()).toContain('Original · ×0')
    expect(mountPlanCard({ group_name: 'Original' }).findComponent(GroupBadge).props('name')).toBe('Original')
  })

  it('keeps quota layout, reset and model scopes, features, and purchase behavior independent of the new header', async () => {
    const wrapper = mountPlanCard({
      group_platform: 'antigravity',
      rate_multiplier: 1.25,
      daily_limit_usd: 0,
      weekly_limit_usd: 20,
      monthly_limit_usd: 60,
      reset_enabled: true,
      supported_model_scopes: ['claude', 'gemini_text'],
      features: ['Configured feature one', 'Configured feature two'],
    })
    const quotaPanel = wrapper.get('div.grid.grid-cols-2')
    expect(quotaPanel.classes()).toEqual(['mb-3', 'grid', 'grid-cols-2', 'gap-x-3', 'gap-y-1', 'rounded-lg', 'bg-gray-50', 'px-3', 'py-2', 'text-xs', 'dark:bg-dark-700/50'])
    expect(quotaPanel.text()).toContain('Daily$0')
    expect(quotaPanel.text()).toContain('Weekly$20')
    expect(quotaPanel.text()).toContain('Monthly$60')
    expect(quotaPanel.text()).toContain('Usable for quota reset')
    expect(quotaPanel.text()).toContain('Claude')
    expect(quotaPanel.text()).toContain('Gemini')
    expect(quotaPanel.text()).not.toContain('Unlimited')
    const quotaBefore = quotaPanel.html()
    const featuresBefore = wrapper.get('div.mb-3.space-y-1').html()
    const purchaseBefore = wrapper.get('button').html()
    await wrapper.setProps({ plan: { ...wrapper.props('plan'), usable_group_ids: [20, 21], usable_groups: [
      { id: 20, name: 'Claude', platform: 'anthropic', status: 'active', rate_multiplier: 0.25 },
      { id: 21, name: 'OpenAI', platform: 'openai', status: 'active', rate_multiplier: 0.5 },
    ] } })
    expect(wrapper.get('[data-testid="plan-platform"]').text()).toBe('Multi-model')
    expect(wrapper.get('div.grid.grid-cols-2').html()).toBe(quotaBefore)
    expect(wrapper.get('div.mb-3.space-y-1').html()).toBe(featuresBefore)
    expect(wrapper.get('button').html()).toBe(purchaseBefore)
    await wrapper.get('button').trigger('click')
    expect(wrapper.emitted('select')?.[0]).toEqual([wrapper.props('plan')])
    await wrapper.setProps({ activeSubscriptions: [{ group_id: 2, status: 'active' } as any] })
    expect(wrapper.get('button').text()).toBe('Renew')
    await wrapper.setProps({ plan: { ...wrapper.props('plan'), daily_limit_usd: null, weekly_limit_usd: null, monthly_limit_usd: null, reset_enabled: false, supported_model_scopes: [] } })
    expect(quotaPanel.text()).toContain('Unlimited')
    expect(quotaPanel.text()).not.toContain('Daily')
    expect(quotaPanel.text()).not.toContain('Usable for quota reset')
    expect(quotaPanel.text()).not.toContain('Models')
  })

  it('hides model scopes for OpenAI plans even when supported_model_scopes are provided', () => {
    const wrapper = mountPlanCard({
      group_platform: 'openai',
      supported_model_scopes: ['claude', 'gemini_text', 'gemini_image'],
    })

    expect(wrapper.text()).not.toContain('Models')
    expect(wrapper.text()).not.toContain('Claude')
    expect(wrapper.text()).not.toContain('Gemini')
    expect(wrapper.text()).not.toContain('Imagen')
  })

  it('shows model scopes for Antigravity plans', () => {
    const wrapper = mountPlanCard({
      group_platform: 'antigravity',
      supported_model_scopes: ['claude', 'gemini_text', 'gemini_image'],
    })

    expect(wrapper.text()).toContain('Models')
    expect(wrapper.text()).toContain('Claude')
    expect(wrapper.text()).toContain('Gemini')
    expect(wrapper.text()).toContain('Imagen')
  })

  // #4607：有效期展示必须与后端按 month/week/day 计费的语义一致；
  // year 与未知单位在后端按天处理，因此不能显示成 perYear。
  // 使用真实 i18n 消息断言展示文案，兼顾单复数和未知单位分支。
  it('renders singular, plural, and fallback validity units with shared helper semantics', () => {
    expect(mountPlanCard({ validity_days: 1, validity_unit: 'month' }).text()).toContain('/ month')
    expect(mountPlanCard({ validity_days: 1, validity_unit: 'months' }).text()).toContain('/ month')
    expect(mountPlanCard({ validity_days: 3, validity_unit: 'month' }).text()).toContain('/ 3months')
    expect(mountPlanCard({ validity_days: 3, validity_unit: 'months' }).text()).toContain('/ 3months')
    expect(mountPlanCard({ validity_days: 1, validity_unit: 'week' }).text()).toContain('/ 1weeks')
    expect(mountPlanCard({ validity_days: 2, validity_unit: 'weeks' }).text()).toContain('/ 2weeks')
    expect(mountPlanCard({ validity_days: 30, validity_unit: 'day' }).text()).toContain('/ 30days')
    expect(mountPlanCard({ validity_days: 30, validity_unit: 'days' }).text()).toContain('/ 30days')
    expect(mountPlanCard({ validity_days: 365, validity_unit: 'unknown' }).text()).toContain('/ 365days')
    expect(mountPlanCard({ validity_days: 1, validity_unit: 'year' }).text()).toContain('/ 1days')
  })

  it('uses the configured currency symbol while preserving USD for legacy plans', () => {
    const cnyPlan = mountPlanCard({ currency: 'CNY', original_price: 20 }).text()

    expect(cnyPlan).toContain('¥10CNY')
    expect(cnyPlan).toContain('¥20CNY')
    expect(mountPlanCard({ currency: 'USD' }).text()).toContain('$10USD')
    expect(mountPlanCard({ currency: '' }).text()).toContain('$10')
  })

  it.each([
    ['long Chinese', '企业全球加速专业订阅套餐（含高级模型与优先支持）'],
    ['long English', 'Enterprise Global Acceleration Subscription with Priority Support'],
    ['unbroken token', 'EnterpriseGlobalAccelerationSubscriptionWithPrioritySupport1234567890'],
  ])('keeps the full %s plan title accessible in a bounded two-line area', (_label, name) => {
    const wrapper = mountPlanCard({ name })
    const title = wrapper.get('h3')

    expect(title.text()).toBe(name)
    expect(title.attributes('title')).toBe(name)
    expect(title.classes()).toEqual(expect.arrayContaining([
      'min-w-0',
      'h-12',
      'break-words',
      'line-clamp-2',
      '[overflow-wrap:anywhere]',
    ]))
    expect(title.classes()).not.toContain('truncate')
  })

  it('keeps title, platform and description on the left with price and validity on the right', () => {
    const descriptionText = 'Includes advanced models and priority support.'
    const wrapper = mountPlanCard({
      name: 'Enterprise Global Acceleration Subscription with Priority Support',
      price: 123.45,
      currency: 'USD',
      description: descriptionText,
    })
    const title = wrapper.get('h3')
    const badge = wrapper.get('[data-testid="plan-platform"]')
    const price = wrapper.get('[data-testid="plan-price"]')
    const description = wrapper.findAll('p').find((node) => node.text() === descriptionText)

    expect(title.element.parentElement?.classList).toContain('min-w-0')
    expect(title.element.parentElement?.classList).toContain('flex-1')
    expect(badge.classes()).toContain('shrink-0')
    expect(badge.element.parentElement).toBe(title.element.parentElement)
    expect(description?.element.parentElement).toBe(title.element.parentElement)
    expect(price.classes()).toEqual(expect.arrayContaining(['shrink-0', 'text-right']))
    expect(price.text()).toContain('$123.45USD')
    expect(price.get('[data-testid="plan-validity"]').text()).toBe('/ 30days')
    expect(price.find('[data-testid="plan-platform"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="plan-usable-groups"]').text()).toContain('Group #2')
    expect(description?.text()).toBe(descriptionText)
    expect(wrapper.get('button').text()).toBe('Subscribe now')
  })

  it('keeps short plan titles compact and aligned', () => {
    const wrapper = mountPlanCard({ name: 'Pro', description: '' })
    const title = wrapper.get('h3')
    const badge = wrapper.get('[data-testid="plan-platform"]')

    expect(title.text()).toBe('Pro')
    expect(title.attributes('title')).toBe('Pro')
    expect(title.classes()).toEqual(expect.arrayContaining(['text-base', 'font-bold', 'h-12']))
    expect(badge.text()).toBe('OpenAI')
    expect(badge.element.parentElement).toBe(title.element.parentElement)
    expect(wrapper.get('[data-testid="plan-price"]').get('[data-testid="plan-validity"]').text()).toBe('/ 30days')
  })

  it('renders explicit CNY prices and the reset hint without forcing two decimals', () => {
    const text = mountPlanCard({
      currency: 'CNY',
      price: 12.5,
      original_price: 25,
      reset_enabled: true,
    }).text()

    expect(text).toContain('¥12.5')
    expect(text).toContain('¥25')
    expect(text).not.toContain('¥12.50')
    expect(text).not.toContain('¥25.00')
    expect(text).toContain('Reset Eligible')
    expect(text).toContain('Usable for quota reset')
  })

})
