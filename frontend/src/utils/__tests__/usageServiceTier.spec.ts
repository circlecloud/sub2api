import { describe, expect, it } from 'vitest'

import { formatUsageServiceTier, getUsageServiceTierLabel, normalizeUsageServiceTier } from '@/utils/usageServiceTier'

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
