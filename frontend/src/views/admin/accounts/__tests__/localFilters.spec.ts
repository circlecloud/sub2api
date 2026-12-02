import { describe, expect, it } from 'vitest'

import {
  getAccountOpenAIPlanType,
  normalizeOpenAIPlanType
} from '../localFilters'
import type { Account } from '@/types'

const account = (overrides: Partial<Account> & { credentials?: Record<string, unknown> } = {}) => ({
  id: 1,
  name: 'Account',
  platform: 'openai',
  type: 'oauth',
  status: 'active',
  credentials: {},
  extra: {},
  current_concurrency: 0,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
  ...overrides
}) as Account

describe('OpenAI plan type helpers', () => {
  it('normalizes OpenAI plan aliases used by older account data', () => {
    expect(normalizeOpenAIPlanType(' PRO ')).toBe('pro')
    expect(normalizeOpenAIPlanType('chatgptpro')).toBe('pro')
    expect(normalizeOpenAIPlanType('chatgptprolite')).toBe('prolite')
    expect(normalizeOpenAIPlanType(' SELF_SERVE_BUSINESS_PROLITE ')).toBe('self_serve_business_prolite')
    expect(normalizeOpenAIPlanType('self_serve_business_pro')).toBe('self_serve_business_pro')
    expect(normalizeOpenAIPlanType(undefined)).toBe('')
  })

  it('falls back to legacy and parent plan types when plan_type is missing or blank', () => {
    expect(getAccountOpenAIPlanType(account({ credentials: { chatgpt_plan_type: 'team' } }))).toBe('team')
    expect(getAccountOpenAIPlanType(account({ credentials: { plan_type: '', chatgpt_plan_type: 'prolite' } }))).toBe('prolite')
    expect(getAccountOpenAIPlanType(account({ parent_plan_type: 'plus' }))).toBe('plus')
  })

  it.each(['self_serve_business_prolite', 'self_serve_business_pro'])(
    'keeps the business plan %s distinct across direct and parent fallback values',
    (planType) => {
      expect(getAccountOpenAIPlanType(account({ credentials: { plan_type: planType } }))).toBe(planType)
      expect(getAccountOpenAIPlanType(account({ parent_plan_type: ` ${planType.toUpperCase()} ` }))).toBe(planType)
    }
  )

  it('keeps plan_type precedence over chatgpt_plan_type', () => {
    expect(getAccountOpenAIPlanType(account({ credentials: { plan_type: 'free', chatgpt_plan_type: 'team' } }))).toBe('free')
  })

  it.each(['web', 'oauth'] as const)('resolves real %s plans with existing precedence and fallbacks', (type) => {
    expect(getAccountOpenAIPlanType(account({ type, credentials: { plan_type: ' Free ', chatgpt_plan_type: 'team' }, parent_plan_type: 'plus' }))).toBe('free')
    expect(getAccountOpenAIPlanType(account({ type, credentials: { plan_type: '', chatgpt_plan_type: 'chatgptpro' }, parent_plan_type: 'plus' }))).toBe('pro')
    expect(getAccountOpenAIPlanType(account({ type, parent_plan_type: 'plus' }))).toBe('plus')
    expect(getAccountOpenAIPlanType(account({ type }))).toBe('')
    expect(getAccountOpenAIPlanType(account({ type, credentials: { plan_type: ' ', chatgpt_plan_type: null } }))).toBe('')
  })

  it('only resolves an effective plan for OpenAI OAuth and Web accounts', () => {
    expect(getAccountOpenAIPlanType(account({ type: 'apikey', credentials: { plan_type: 'pro' } }))).toBe('')
    expect(getAccountOpenAIPlanType(account({ platform: 'anthropic', credentials: { plan_type: 'pro' } }))).toBe('')
  })
})
