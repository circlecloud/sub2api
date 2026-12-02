import { describe, expect, it } from 'vitest'

import {
  formatUsageServiceTier,
  getUsageBillingMultiplier,
  getUsageBillingMultipliers,
  getUsageInputBillingMultiplier,
  getUsageOutputBillingMultiplier,
  getUsageServiceTierInputBillingMultiplier,
  getUsageServiceTierOutputBillingMultiplier,
  getUsageLongContextInputBillingMultiplier,
  getUsageLongContextOutputBillingMultiplier,
  getUsageServiceTierLabel,
  getUsageServiceTierTagLabel,
  normalizeUsageServiceTier,
} from '@/utils/usageServiceTier'
import { calculateUsageBillingMultiplier, formatUsageBillingMultiplier } from '@/utils/usagePricing'

describe('ultrafast recorded billing multipliers', () => {
  const pricing = { input_price: 2e-6, output_price: 10e-6, cache_write_price: 4e-6, cache_read_price: 0.5e-6 }
  const row = {
    service_tier: ' ULTRAFAST ', input_tokens: 800, image_input_tokens: 0,
    output_tokens: 200, image_output_tokens: 100, cache_creation_tokens: 100, cache_read_tokens: 400,
    input_cost: 0.0048, output_cost: 0.0045, cache_creation_cost: 0.0024, cache_read_cost: 0.0016,
  }

  it('derives each direction from its recorded costs and text tokens without repeating long-context factors', () => {
    for (const candidate of [row, { ...row, long_context_billing_applied: true }]) {
      const multipliers = getUsageBillingMultipliers(candidate, pricing)
      expect(Object.values(multipliers).map(formatUsageBillingMultiplier)).toEqual(['3', '4.5', '6', '8'])
      expect(multipliers.input).toBeCloseTo(3, 10)
    }
    const custom = getUsageBillingMultipliers({ ...row, input_cost: 0.0128, output_cost: 0.006 }, pricing)
    expect(custom.input).toBeCloseTo(8, 10)
    expect(custom.output).toBeCloseTo(6, 10)
    expect(getUsageBillingMultipliers({ ...row, input_cost: 0.0096 }, pricing).input).toBeCloseTo(6, 10)
  })

  it('keeps zero cost distinct from missing values and returns no evidence without prices', () => {
    expect(getUsageBillingMultipliers({ ...row, input_cost: 0 }, pricing).input).toBe(0)
    expect(getUsageBillingMultipliers({ ...row, input_cost: undefined }, pricing).input).toBeNull()
    expect(getUsageBillingMultipliers(row, null)).toEqual({ input: null, output: null, cacheCreation: null, cacheRead: null })
    const partial = getUsageBillingMultipliers(row, { ...pricing, cache_read_price: 0 })
    expect(partial.input).toBeCloseTo(3, 10)
    expect(partial.cacheRead).toBeNull()
    expect(getUsageBillingMultipliers({ ...row, image_input_tokens: -1 }, pricing).input).toBeNull()
  })

  it.each([
    [null, 100, 1e-6], [undefined, 100, 1e-6], [-1, 100, 1e-6], [NaN, 100, 1e-6], [Infinity, 100, 1e-6],
    [1, 0, 1e-6], [1, -1, 1e-6], [1, NaN, 1e-6], [1, Infinity, 1e-6],
    [1, 100, 0], [1, 100, -1], [1, 100, NaN], [1, 100, Infinity], [1, 100, undefined],
  ])('omits invalid evidence %s / %s / %s', (cost, tokens, basePrice) => {
    expect(calculateUsageBillingMultiplier(cost, tokens, basePrice)).toBeNull()
  })

  it('preserves mathematical ratios and formats near-integer display values consistently', () => {
    const nearThree = calculateUsageBillingMultiplier(0.000300000000003, 100, 1e-6)
    expect(nearThree).toBeGreaterThan(3)
    expect(formatUsageBillingMultiplier(nearThree)).toBe('3')
    expect(formatUsageBillingMultiplier(calculateUsageBillingMultiplier(0.000100000000003, 100, 1e-6))).toBe('1')
    expect(formatUsageBillingMultiplier(4.5)).toBe('4.5')
    expect(formatUsageBillingMultiplier(1.25)).toBe('1.25')
    expect(calculateUsageBillingMultiplier(0, 100, 1e-6)).toBe(0)
    expect(calculateUsageBillingMultiplier(Number.MAX_VALUE, 1, Number.MIN_VALUE)).toBeNull()
  })

  it.each([
    { image_input_tokens: 200, image_input_count: 0, image_size_breakdown: null },
    { image_input_tokens: 0, image_input_count: 1, image_size_breakdown: null },
    { image_input_tokens: 0, image_input_count: 0, image_size_breakdown: { image_cache_read_tokens: 50 } },
  ])('omits mixed image-cache estimates using existing image signals: %j', imageFields => {
    const mixed = getUsageBillingMultipliers({ ...row, ...imageFields, input_tokens: 800 + imageFields.image_input_tokens,
      cache_read_tokens: 100, cache_read_cost: 3 * (50 * 0.5e-6 + 50 * 1e-6) }, pricing)
    expect(mixed.input).toBeCloseTo(3, 10)
    expect(mixed.output).toBeCloseTo(4.5, 10)
    expect(mixed.cacheCreation).toBeCloseTo(6, 10)
    expect(mixed.cacheRead).toBeNull()
  })

  it('uses complete TTL composition and falls back to its sum when aggregate tokens are absent', () => {
    const ttlPricing = { ...pricing, cache_write_1h_price: 8e-6, cache_write_12h_price: 12e-6 }
    const ttlRow = { ...row, cache_creation_tokens: 0, cache_creation_5m_tokens: 100, cache_creation_1h_tokens: 100, cache_creation_cost: 0.0036 }
    expect(getUsageBillingMultipliers(ttlRow, ttlPricing).cacheCreation).toBeCloseTo(3, 10)
    expect(getUsageBillingMultipliers({ ...ttlRow, cache_creation_tokens: undefined }, ttlPricing).cacheCreation).toBeCloseTo(3, 10)
    expect(getUsageBillingMultipliers({ ...row, cache_creation_tokens: 200, cache_creation_30m_tokens: 100,
      cache_creation_12h_tokens: 100, cache_creation_cost: 0.0096 }, ttlPricing).cacheCreation).toBeCloseTo(6, 10)
    expect(getUsageBillingMultipliers({ ...ttlRow, cache_creation_cost: 0 }, ttlPricing).cacheCreation).toBe(0)
  })

  it('omits cache creation when TTL prices or token composition cannot be matched', () => {
    expect(getUsageBillingMultipliers({ ...row, cache_creation_1h_tokens: 100 }, pricing).cacheCreation).toBeNull()
    expect(getUsageBillingMultipliers({ ...row, cache_creation_12h_tokens: 100 }, pricing).cacheCreation).toBeNull()
    expect(getUsageBillingMultipliers({ ...row, cache_creation_5m_tokens: 50 }, pricing).cacheCreation).toBeNull()
    expect(getUsageBillingMultipliers({ ...row, cache_creation_5m_tokens: -1 }, pricing).cacheCreation).toBeNull()
    expect(getUsageBillingMultipliers({ ...row, cache_creation_5m_tokens: NaN }, pricing).cacheCreation).toBeNull()
    expect(getUsageBillingMultipliers({ ...row, cache_creation_tokens: 0 }, pricing).cacheCreation).toBeNull()
  })

  it('preserves the existing fast and other tier calculations independently of reference prices', () => {
    expect(getUsageBillingMultipliers({ ...row, service_tier: 'fast', long_context_billing_applied: true }, pricing))
      .toEqual({ input: 4, output: 3, cacheCreation: 4, cacheRead: 4 })
    expect(getUsageBillingMultipliers({ ...row, service_tier: 'standard' }, null))
      .toEqual({ input: 1, output: 1, cacheCreation: 1, cacheRead: 1 })
  })
})

describe('usageServiceTier utils', () => {
  it('normalizes legacy and default aliases', () => {
    expect(normalizeUsageServiceTier('fast')).toBe('priority')
    expect(normalizeUsageServiceTier(' default ')).toBe('standard')
    expect(normalizeUsageServiceTier('STANDARD')).toBe('standard')
  })

  it('preserves supported tiers', () => {
    expect(normalizeUsageServiceTier('priority')).toBe('priority')
    expect(normalizeUsageServiceTier('flex')).toBe('flex')
    expect(normalizeUsageServiceTier('ultrafast')).toBe('ultrafast')
  })

  it('formats empty values as standard', () => {
    expect(formatUsageServiceTier()).toBe('standard')
    expect(formatUsageServiceTier('')).toBe('standard')
  })

  it('passes through unknown non-empty tiers for display fallback', () => {
    expect(normalizeUsageServiceTier('custom-tier')).toBe('custom-tier')
    expect(formatUsageServiceTier('custom-tier')).toBe('custom-tier')
  })

  it('calculates direction-specific and compact display multipliers', () => {
    expect(getUsageServiceTierInputBillingMultiplier(null)).toBe(1)
    expect(getUsageServiceTierOutputBillingMultiplier(null)).toBe(1)
    expect(getUsageServiceTierInputBillingMultiplier('fast')).toBe(2)
    expect(getUsageServiceTierOutputBillingMultiplier('priority')).toBe(2)
    expect(getUsageLongContextInputBillingMultiplier(false)).toBe(1)
    expect(getUsageLongContextOutputBillingMultiplier(false)).toBe(1)
    expect(getUsageLongContextInputBillingMultiplier(true)).toBe(2)
    expect(getUsageLongContextOutputBillingMultiplier(true)).toBe(1.5)

    expect([getUsageInputBillingMultiplier(null, false), getUsageOutputBillingMultiplier(null, false)]).toEqual([1, 1])
    expect([getUsageInputBillingMultiplier('fast', false), getUsageOutputBillingMultiplier('fast', false)]).toEqual([2, 2])
    expect([getUsageInputBillingMultiplier(null, true), getUsageOutputBillingMultiplier(null, true)]).toEqual([2, 1.5])
    expect([getUsageInputBillingMultiplier('fast', true), getUsageOutputBillingMultiplier('fast', true)]).toEqual([4, 3])

    expect(getUsageBillingMultiplier(null, false)).toBeNull()
    expect(getUsageBillingMultiplier('fast', false)).toBe(2)
    expect(getUsageBillingMultiplier(null, true)).toBe(2)
    expect(getUsageBillingMultiplier('fast', true)).toBe(4)
    expect(getUsageBillingMultiplier('flex', false)).toBeNull()
    expect(getUsageBillingMultiplier('flex', true)).toBe(2)
  })

  it('maps tiers to translated labels', () => {
    const translate = (key: string) => ({
      'usage.serviceTierPriority': 'Fast',
      'usage.serviceTierUltrafast': 'Ultrafast',
      'usage.serviceTierFlex': 'Flex',
      'usage.serviceTierStandard': 'Standard',
    })[key] ?? key

    expect(getUsageServiceTierLabel('fast', translate)).toBe('Fast')
    expect(getUsageServiceTierLabel('ultrafast', translate)).toBe('Ultrafast')
    expect(getUsageServiceTierLabel('flex', translate)).toBe('Flex')
    expect(getUsageServiceTierLabel(undefined, translate)).toBe('Standard')
    expect(getUsageServiceTierLabel('custom-tier', translate)).toBe('custom-tier')
  })

  it('returns labels for visible service tier tags', () => {
    const translate = (key: string) => ({
      'usage.serviceTierPriority': 'Fast',
      'usage.serviceTierFlex': 'Flex',
      'usage.serviceTierStandard': 'Standard',
    })[key] ?? key

    expect(getUsageServiceTierTagLabel('standard', translate)).toBeNull()
    expect(getUsageServiceTierTagLabel('priority', translate)).toBe('Fast')
    expect(getUsageServiceTierTagLabel(' fast ', translate)).toBe('Fast')
    expect(getUsageServiceTierTagLabel('flex', translate)).toBe('Flex')
    expect(getUsageServiceTierTagLabel('future-tier', translate)).toBe('future-tier')
  })
})
