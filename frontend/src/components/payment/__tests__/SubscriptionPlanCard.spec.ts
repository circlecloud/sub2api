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
});

  return mount(SubscriptionPlanCard, {
    props: {
      plan: {
        ...defaultPlan,
        ...overrides,
      },
    },
    global: { plugins: [i18n, createPinia()] },
  });

describe("SubscriptionPlanCard", () => {
  it("does not show Antigravity model scopes for OpenAI plans", () => {
    const text = mountPlanCard("openai").text();

    expect(text).not.toContain("Claude");
    expect(text).not.toContain("Gemini");
    expect(text).not.toContain("Imagen");
  });

  it("shows model scopes for Antigravity plans", () => {
    const text = mountPlanCard("antigravity").text();

    expect(text).toContain("Claude");
    expect(text).toContain("Gemini");
    expect(text).toContain("Imagen");
  });

  // #4607：管理端保存的单位是复数（months/weeks），此前用户侧只匹配单数
  // 'month'，「1 个月」的套餐卡片被显示成「1天」。按上方测试消息渲染出的
  // 单位文案断言各分支。
  it("renders plural admin-form validity units instead of mislabeled days (#4607)", () => {
    expect(mountPlanCard("openai", { validity_days: 1, validity_unit: "months" }).text()).toContain("/ month");
    expect(mountPlanCard("openai", { validity_days: 3, validity_unit: "months" }).text()).toContain("/ 3months");
    expect(mountPlanCard("openai", { validity_days: 2, validity_unit: "weeks" }).text()).toContain("/ 2weeks");
    expect(mountPlanCard("openai", { validity_days: 30, validity_unit: "day" }).text()).toContain("/ 30days");
  });

  it("uses the configured currency symbol while preserving USD for legacy plans", () => {
    const cnyPlan = mountPlanCard("openai", { currency: "CNY", original_price: 20 }).text();

    expect(cnyPlan).toContain("¥10CNY");
    expect(cnyPlan).toContain("¥20CNY");
    expect(mountPlanCard("openai", { currency: "USD" }).text()).toContain("$10USD");
    expect(mountPlanCard("openai", { currency: "" }).text()).toContain("$10");
  });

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
