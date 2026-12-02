import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

import type { AccountPlatform } from '@/types'
import PlatformTypeBadge from '../PlatformTypeBadge.vue'
import { buildPlanTypeOptions, planTypeDisplayLabel, readPlanType } from '@/components/account/credentialsBuilder'
import { normalizePlanType, openAIPlanTypeLabel } from '@/utils/planType'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key }),
  }
})

function mountPlan(platform: AccountPlatform, planType: string) {
  return mount(PlatformTypeBadge, {
    props: { platform, type: 'oauth', planType },
  })
}

describe('PlatformTypeBadge ChatGPT plan tiers', () => {
  it.each([
    ['pro', 'Pro'], ['chatgptpro', 'Pro'], ['chatgpt_pro', 'Pro'],
    ['promax', 'ProMax'], ['PROMAX', 'ProMax'], ['pro_max', 'ProMax'],
    ['prolite', 'ProLite'], ['chatgptprolite', 'ProLite'], ['Pro Lite', 'ProLite'],
    ['team', 'Team'], ['self_serve_business_prolite', 'Team ProLite'],
    ['self-serve-business-pro-lite', 'Team ProLite'],
    ['self_serve_business_pro', 'Team Pro'], ['selfservebusinesspro', 'Team Pro'],
    ['k12', 'K12'], ['free', 'Free'], ['basic', 'Free'], ['plus', 'Plus'],
    ['enterprise', 'Enterprise'], ['Enterprise', 'Enterprise'],
    ['edu', 'Edu'], ['Edu', 'Edu'], ['custom_plan', 'custom_plan']
  ])('uses the same label for list and form options: %s → %s', (raw, label) => {
    const credentials = { plan_type: raw }
    expect(mountPlan('openai', raw).get('[data-testid="plan-badge"]').text()).toBe(label)
    expect(planTypeDisplayLabel(raw)).toBe(label)
    expect(buildPlanTypeOptions(readPlanType(credentials), 'Clear')).toContainEqual({ value: raw, label })
    expect(credentials.plan_type).toBe(raw)
  })

  it('preserves the shared utility unknown-value contract', () => {
    expect(openAIPlanTypeLabel('custom_plan')).toBe('')
    expect(planTypeDisplayLabel(' custom_plan ')).toBe(' custom_plan ')
    expect(openAIPlanTypeLabel(null)).toBe('')
    expect(openAIPlanTypeLabel(undefined)).toBe('')
    expect(normalizePlanType(' CHATGPT_Pro ')).toBe('chatgptpro')
  })

  it('labels pro / chatgptpro as Pro with the Pro color', () => {
    for (const planType of ['pro', 'chatgptpro', 'PRO', ' chatgpt_pro ']) {
      const wrapper = mountPlan('openai', planType)

      expect(wrapper.get('[data-testid="plan-badge"]').text()).toBe('Pro')
      expect(wrapper.html()).toContain('bg-violet-100')
    }
  })

  it('labels prolite aliases as ProLite sharing the Pro color', () => {
    for (const planType of ['prolite', 'PROLITE', 'pro_lite']) {
      const wrapper = mountPlan('openai', planType)

      expect(wrapper.get('[data-testid="plan-badge"]').text()).toBe('ProLite')
      expect(wrapper.html()).toContain('bg-violet-100')
      expect(wrapper.text()).not.toContain('Pro 200')
    }
  })

  it('labels team aliases as Team with the Team color', () => {
    for (const planType of ['team', ' TEAM ']) {
      const wrapper = mountPlan('openai', planType)

      expect(wrapper.get('[data-testid="plan-badge"]').text()).toBe('Team')
      expect(wrapper.html()).toContain('bg-indigo-100')
    }
  })

  it('labels self_serve_business_prolite as Team ProLite sharing the Team color', () => {
    for (const planType of ['self_serve_business_prolite', 'selfservebusinessprolite']) {
      const wrapper = mountPlan('openai', planType)

      expect(wrapper.get('[data-testid="plan-badge"]').text()).toBe('Team ProLite')
      expect(wrapper.html()).toContain('bg-indigo-100')
      expect(wrapper.text()).not.toContain('self_serve_business_prolite')
    }
  })

  it.each([
    'self_serve_business_usage_based',
    'selfservebusinessusagebased',
    ' SELF-SERVE-BUSINESS-USAGE-BASED ',
    'Self Serve Business Usage Based'
  ])('labels %s as Team Credit with exactly the Free badge classes', (raw) => {
    const badge = mountPlan('openai', raw).get('[data-testid="plan-badge"]')
    const free = mountPlan('openai', 'free').get('[data-testid="plan-badge"]')
    expect(badge.text()).toBe('Team Credit')
    expect(badge.classes()).toEqual(free.classes())
  })

  it('keeps plus, free and abnormal labels unchanged', () => {
    const plus = mountPlan('openai', 'plus')
    expect(plus.text()).toContain('Plus')
    expect(plus.html()).toContain('bg-sky-100')

    const free = mountPlan('openai', 'free')
    expect(free.text()).toContain('Free')
    expect(free.html()).toContain('bg-gray-100')

    const abnormal = mountPlan('openai', 'abnormal')
    expect(abnormal.text()).toContain('admin.accounts.subscriptionAbnormal')
    expect(abnormal.html()).toContain('bg-red-100')
  })

  it('falls back to the raw value for unknown plans', () => {
    const wrapper = mountPlan('openai', 'future_sku')

    expect(wrapper.text()).toContain('future_sku')
    expect(wrapper.html()).not.toContain('bg-violet-100')
    expect(wrapper.html()).not.toContain('bg-indigo-100')
  })

  it('does not apply the ChatGPT tier naming to other platforms', () => {
    // Antigravity 的 Pro 与 Grok 的 pro 是各自产品线的档位，不能显示成 Pro 200。
    for (const platform of ['antigravity', 'grok'] as AccountPlatform[]) {
      const wrapper = mountPlan(platform, 'pro')

      expect(wrapper.text()).toContain('Pro')
      expect(wrapper.text()).not.toContain('Pro 200')
    }

    const antigravityTeam = mountPlan('antigravity', 'team')
    expect(antigravityTeam.text()).toContain('Team')
    expect(antigravityTeam.text()).not.toContain('Business')
  })
})

describe('new Codex subscription labels', () => {
  it.each([
    ['promax', 'ProMax', 'bg-violet-100'],
    [' PRO-MAX ', 'ProMax', 'bg-violet-100'],
    ['go', 'Go', ''],
    ['ent26', 'Enterprise', 'bg-indigo-100'],
    ['enterprise_cbp_automation', 'Enterprise (Automation)', 'bg-indigo-100'],
    ['self_serve_business_usage_based', 'Team Credit', 'bg-gray-100'],
    ['business', 'Enterprise', 'bg-indigo-100'],
    ['edu_plus', 'Edu Plus', 'bg-indigo-100'],
    ['edu_pro', 'Edu Pro', 'bg-indigo-100']
  ])('displays %s', (sku, label, color) => {
    const wrapper = mountPlan('openai', sku)
    expect(wrapper.text()).toContain(label)
    if (color) expect(wrapper.html()).toContain(color)
  })
})
