import type { UsageLog } from '@/types'
import { textInputTokens, textOutputTokens } from '@/utils/imageUsage'
import {
  calculateUsageBillingMultiplier,
  getUsageCacheCreationBasePrice,
  getUsageCacheCreationTokens,
  type UsageModelPricing,
} from '@/utils/usagePricing'

type UsageBillingRow = Partial<Pick<UsageLog,
  'service_tier' | 'long_context_billing_applied' | 'input_cost' | 'output_cost'
  | 'cache_creation_cost' | 'cache_read_cost' | 'input_tokens' | 'output_tokens'
  | 'image_input_tokens' | 'image_input_count' | 'image_size_breakdown' | 'image_output_tokens' | 'cache_creation_tokens' | 'cache_read_tokens'
  | 'cache_creation_5m_tokens' | 'cache_creation_1h_tokens' | 'cache_creation_30m_tokens' | 'cache_creation_12h_tokens'
>>

export interface UsageBillingMultipliers {
  input: number | null
  output: number | null
  cacheCreation: number | null
  cacheRead: number | null
}

export function getUsageBillingMultipliers(
  row: UsageBillingRow,
  pricing?: UsageModelPricing | null,
): UsageBillingMultipliers {
  if (normalizeUsageServiceTier(row.service_tier) !== 'ultrafast') {
    const input = getUsageInputBillingMultiplier(row.service_tier, row.long_context_billing_applied)
    return {
      input,
      output: getUsageOutputBillingMultiplier(row.service_tier, row.long_context_billing_applied),
      cacheCreation: input,
      cacheRead: input,
    }
  }
  const unavailable: UsageBillingMultipliers = { input: null, output: null, cacheCreation: null, cacheRead: null }
  if (!pricing) return unavailable
  const validCount = (value: number | undefined): boolean =>
    value == null || (Number.isFinite(value) && value >= 0)
  const inputTokens = validCount(row.input_tokens) && validCount(row.image_input_tokens)
    ? textInputTokens({ input_tokens: row.input_tokens ?? 0, image_input_tokens: row.image_input_tokens ?? 0 }) : null
  const outputTokens = validCount(row.output_tokens) && validCount(row.image_output_tokens)
    ? textOutputTokens({ output_tokens: row.output_tokens ?? 0, image_output_tokens: row.image_output_tokens ?? 0 }) : null
  const imageCacheReadTokens = row.image_size_breakdown?.image_cache_read_tokens
  const hasImageCacheInputs = !validCount(row.image_input_tokens) || !validCount(row.image_input_count) || !validCount(imageCacheReadTokens)
    || (row.image_input_tokens ?? 0) > 0 || (row.image_input_count ?? 0) > 0 || (imageCacheReadTokens ?? 0) > 0
  return {
    input: calculateUsageBillingMultiplier(row.input_cost, inputTokens, pricing.input_price),
    output: calculateUsageBillingMultiplier(row.output_cost, outputTokens, pricing.output_price),
    cacheCreation: calculateUsageBillingMultiplier(row.cache_creation_cost, getUsageCacheCreationTokens(row), getUsageCacheCreationBasePrice(row, pricing)),
    cacheRead: hasImageCacheInputs ? null : calculateUsageBillingMultiplier(row.cache_read_cost, row.cache_read_tokens, pricing.cache_read_price),
  }
}

export function normalizeUsageServiceTier(serviceTier?: string | null): string | null {
  const value = serviceTier?.trim().toLowerCase()
  if (!value) return null
  if (value === 'fast') return 'priority'
  if (value === 'default' || value === 'standard') return 'standard'
  if (value === 'priority' || value === 'flex' || value === 'ultrafast') return value
  return value
}

export function formatUsageServiceTier(serviceTier?: string | null): string {
  const normalized = normalizeUsageServiceTier(serviceTier)
  if (!normalized) return 'standard'
  return normalized
}

export function getUsageServiceTierInputBillingMultiplier(serviceTier?: string | null): number {
  return normalizeUsageServiceTier(serviceTier) === 'priority' ? 2 : 1
}

export function getUsageServiceTierOutputBillingMultiplier(serviceTier?: string | null): number {
  return normalizeUsageServiceTier(serviceTier) === 'priority' ? 2 : 1
}

export function getUsageLongContextInputBillingMultiplier(longContextBillingApplied?: boolean | null): number {
  return longContextBillingApplied === true ? 2 : 1
}

export function getUsageLongContextOutputBillingMultiplier(longContextBillingApplied?: boolean | null): number {
  return longContextBillingApplied === true ? 1.5 : 1
}

export function getUsageInputBillingMultiplier(
  serviceTier?: string | null,
  longContextBillingApplied?: boolean | null,
): number {
  return getUsageServiceTierInputBillingMultiplier(serviceTier)
    * getUsageLongContextInputBillingMultiplier(longContextBillingApplied)
}

export function getUsageOutputBillingMultiplier(
  serviceTier?: string | null,
  longContextBillingApplied?: boolean | null,
): number {
  return getUsageServiceTierOutputBillingMultiplier(serviceTier)
    * getUsageLongContextOutputBillingMultiplier(longContextBillingApplied)
}

/**
 * Returns the compact unified multiplier used by the usage list tag.
 * Tooltip details use the direction-specific input/output helpers above.
 */
export function getUsageBillingMultiplier(
  serviceTier?: string | null,
  longContextBillingApplied?: boolean | null,
): number | null {
  const multiplier = getUsageServiceTierInputBillingMultiplier(serviceTier)
    * getUsageLongContextInputBillingMultiplier(longContextBillingApplied)
  return multiplier === 1 ? null : multiplier
}

export function getUsageServiceTierLabel(
  serviceTier: string | null | undefined,
  translate: (key: string) => string,
): string {
  const tier = formatUsageServiceTier(serviceTier)
  if (tier === 'priority') return translate('usage.serviceTierPriority')
  if (tier === 'ultrafast') return translate('usage.serviceTierUltrafast')
  if (tier === 'flex') return translate('usage.serviceTierFlex')
  if (tier === 'standard') return translate('usage.serviceTierStandard')
  return tier
}

export function getUsageServiceTierTagLabel(
  serviceTier: string | null | undefined,
  translate: (key: string) => string,
): string | null {
  const tier = normalizeUsageServiceTier(serviceTier)
  if (!tier || tier === 'standard') return null
  return getUsageServiceTierLabel(tier, translate)
}
